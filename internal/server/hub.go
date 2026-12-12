package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// heartbeatFrame is static and immutable; marshal once at startup instead of
// per-second per connected stream.
var heartbeatFrame = func() queuedFrame {
	b, err := proto.Marshal(&pb.ServerFrame{Kind: &pb.ServerFrame_Heartbeat{Heartbeat: &pb.Heartbeat{}}})
	if err != nil {
		panic(err)
	}
	return queuedFrame{data: b, size: int64(len(b))}
}()

// keyLocker provides refcounted per-key mutual exclusion without retaining
// idle locks in memory.
type keyLocker struct {
	mu    sync.Mutex
	locks map[string]*keyLock
}

type keyLock struct {
	mu   sync.Mutex
	refs int
}

func (kl *keyLocker) lock(key string) func() {
	kl.mu.Lock()
	if kl.locks == nil {
		kl.locks = make(map[string]*keyLock)
	}
	l := kl.locks[key]
	if l == nil {
		l = &keyLock{}
		kl.locks[key] = l
	}
	l.refs++
	kl.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		kl.mu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(kl.locks, key)
		}
		kl.mu.Unlock()
	}
}

// hub tracks stream connections: every connected client of an account
// receives the account's pushes, and each machine has at most one current
// connection, which carries forwarded commands. Requests reach it only
// through accountHub, which is bound to one account.
type hub struct {
	direct             directedHub
	directClients      map[string]*peer   // current directed receiver for each client device
	directClientStacks map[string][]*peer // connected sockets per client device, oldest to newest
	s                  *Server

	mu sync.Mutex
	// clients are the connected clients by account.
	clients map[string]map[*peer]bool
	// machines are keyed by machine ID, which is unique across accounts;
	// a lookup through accountHub also checks the account.
	machines map[string]*peer
	nextCall uint64
	calls    map[uint64]*call

	// changeLocks puts reading whether a machine is online and broadcasting
	// it in one step per account, so broadcasts within an account leave in
	// order without one account's SQLite write blocking others.
	changeLocks keyLocker
	onHeartbeat func() // optional test hook called after each heartbeat send

	queueMu           sync.Mutex
	queueBytes        int64
	accountQueueBytes map[string]int64
}

type peer struct {
	direct directedQueue
	dev    *device
	out    chan queuedFrame
	// queued is the bytes of the frames waiting in out or being written.
	queued atomic.Int64
	cancel context.CancelFunc
	closed bool // guarded by hub.queueMu
}

// queuedFrame holds immutable serialized bytes shared by broadcast recipients.
type queuedFrame struct {
	data []byte
	size int64
}

type call struct {
	peer  *peer
	reply chan *pb.ForwardReply // nil value: the machine went away
}

func newHub(s *Server) *hub {
	if s != nil && s.forwardAttempts == nil {
		s.forwardAttempts = newAttemptLedger()
	}
	return &hub{s: s, directClients: map[string]*peer{}, directClientStacks: map[string][]*peer{}, clients: map[string]map[*peer]bool{}, machines: map[string]*peer{}, calls: map[uint64]*call{}, accountQueueBytes: map[string]int64{}}
}

// accountHub is the hub as one account sees it.
type accountHub struct {
	h    *hub
	acct string
}

func (h *hub) account(acct string) accountHub { return accountHub{h: h, acct: acct} }

// machineLocked returns the account's connected machine.
func (a accountHub) machineLocked(machineID string) *peer {
	p := a.h.machines[machineID]
	if p == nil || p.dev.account != a.acct {
		return nil
	}
	return p
}

func (a accountHub) online(machineID string) bool {
	a.h.mu.Lock()
	defer a.h.mu.Unlock()
	return a.machineLocked(machineID) != nil
}

// stampSeen makes the current time the last-seen time of the clients with
// a stream open: they are in use now, whenever they connected.
func (a accountHub) stampSeen(ds ...*pb.Device) {
	now := nowMs()
	a.h.mu.Lock()
	defer a.h.mu.Unlock()
	for _, d := range ds {
		for p := range a.h.clients[a.acct] {
			if p.dev.id == d.Id {
				d.LastSeenMs = now
				break
			}
		}
	}
}

// serve handles one stream connection.
func (h *hub) serve(w http.ResponseWriter, r *http.Request) {
	releaseHello, ok := h.s.acquireStreamHello(w)
	if !ok {
		return
	}
	defer releaseHello()
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: h.s.originPatterns()})
	if err != nil {
		// Accept has written the response.
		slog.Info("stream upgrade refused", "proto", r.Proto, "method", r.Method, "err", err)
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(maxStreamHelloBytes)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	token, err := h.hello(ctx, conn)
	var dev *device
	if err == nil {
		var release context.CancelFunc
		ctx, dev, release, err = h.s.beginStream(ctx, token)
		if release != nil {
			defer release()
		}
	}
	releaseHello()
	if err != nil {
		slog.Info("stream hello refused", "err", err)
		conn.Close(websocket.StatusPolicyViolation, "authentication failed")
		return
	}
	conn.SetReadLimit(maxFrameBytes)
	p := &peer{dev: dev, out: make(chan queuedFrame, sendQueue), cancel: cancel}
	h.initDirected(p)
	// Ready must be the first frame: peers drop a stream that starts with
	// anything else. Queue it before the peer can be sent broadcasts,
	// forwarded commands or heartbeats. If backpressure rejects Ready, abort
	// before h.add so a healthy existing machine connection is not evicted.
	if !h.send(p, &pb.ServerFrame{Kind: &pb.ServerFrame_Ready{Ready: &pb.Ready{ServerTimeMs: nowMs(), StunUrls: h.s.cfg.StunURLs}}}) {
		h.closeDirected(p)
		h.closeQueue(p)
		return
	}
	h.add(p)
	defer h.remove(p)

	var workers sync.WaitGroup
	workers.Add(4)
	go func() { defer workers.Done(); h.heartbeat(ctx, p) }()
	go func() { defer workers.Done(); h.probe(ctx, conn, p) }()
	go func() { defer workers.Done(); h.read(ctx, conn, p) }()
	go func() { defer workers.Done(); h.directedExpiryLoop(ctx, p) }()
	defer func() { cancel(); conn.CloseNow(); workers.Wait() }()
	writePush := func(q queuedFrame) error {
		wctx, wcancel := context.WithTimeout(ctx, 30*time.Second)
		err := conn.Write(wctx, websocket.MessageBinary, q.data)
		wcancel()
		h.releaseFrame(p, q.size)
		return err
	}
	next := 0
	for {
		if ctx.Err() != nil {
			return
		}
		// Existing application pushes always get the first opportunity.
		select {
		case q := <-p.out:
			if writePush(q) != nil {
				return
			}
			continue
		default:
		}
		if q, ok := h.nextDirected(p, &next); ok {
			if h.writeDirected(ctx, conn, p, q) != nil {
				return
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case q := <-p.out:
			if writePush(q) != nil {
				return
			}
		case <-p.direct.wake:
		}
	}
}

// hello reads the first frame and authenticates it.
func (h *hub) hello(ctx context.Context, conn *websocket.Conn) (string, error) {
	hctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	typ, b, err := conn.Read(hctx)
	if err != nil {
		return "", err
	}
	f := &pb.PeerFrame{}
	if typ != websocket.MessageBinary || proto.Unmarshal(b, f) != nil || f.GetHello() == nil {
		return "", errors.New("expected hello")
	}
	return f.GetHello().Token, nil
}

// heartbeat sends a visible heartbeat every PingInterval. Browsers cannot
// observe control-frame Ping/Pong, so clients judge liveness from these.
func (h *hub) heartbeat(ctx context.Context, p *peer) {
	t := time.NewTicker(h.s.cfg.PingInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.sendFrame(p, heartbeatFrame)
			if h.onHeartbeat != nil {
				h.onHeartbeat()
			}
		}
	}
}

// probe drops the connection when a Ping stays unanswered for PongTimeout.
// It runs apart from heartbeat: on a lossy, high-RTT path one Pong can take
// several seconds, and waiting for it must not pause the heartbeat. Dropping
// a dead peer therefore takes up to PongTimeout; until then a Forward to it
// waits for ForwardTimeout.
func (h *hub) probe(ctx context.Context, conn *websocket.Conn, p *peer) {
	t := time.NewTimer(h.s.cfg.PingInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		pctx, cancel := context.WithTimeout(ctx, h.s.cfg.PongTimeout)
		err := conn.Ping(pctx)
		cancel()
		if err != nil {
			p.cancel()
			return
		}
		t.Reset(h.s.cfg.PingInterval)
	}
}

func consumeMinimalVarint(b []byte) (uint64, int, bool) {
	v, n := protowire.ConsumeVarint(b)
	if n <= 0 || protowire.SizeVarint(v) != n {
		return 0, 0, false
	}
	return v, n, true
}

// parseCanonicalDirectedPeerFrame parses and strictly validates a canonical
// PeerFrame{DirectedPeerFrame} in a single pass, matching peerwire.Parse and
// peerwire.NormalizeMessage("DirectedPeerFrame") without extra allocations or
// re-encoding.
func parseCanonicalDirectedPeerFrame(b []byte) (*pb.DirectedPeerFrame, bool) {
	if len(b) < 2 || len(b) > 65536 || b[0] != 3<<3|2 {
		return nil, false
	}
	size, n, ok := consumeMinimalVarint(b[1:])
	if !ok || size != uint64(len(b)-1-n) {
		return nil, false
	}
	rem := b[1+n:]
	d := &pb.DirectedPeerFrame{}
	var last uint64
	for len(rem) > 0 {
		tag, tn, ok := consumeMinimalVarint(rem)
		if !ok {
			return nil, false
		}
		rem = rem[tn:]
		fieldNum, wire := tag>>3, tag&7
		if fieldNum <= last || fieldNum > 4 {
			return nil, false
		}
		last = fieldNum
		switch fieldNum {
		case 1, 3, 4:
			if wire != 2 {
				return nil, false
			}
			l, ln, ok := consumeMinimalVarint(rem)
			if !ok || l > uint64(len(rem)-ln) {
				return nil, false
			}
			rem = rem[ln:]
			val := rem[:l]
			rem = rem[l:]
			switch fieldNum {
			case 1:
				d.ToDevice = val
			case 3:
				d.FrameId = val
			case 4:
				d.Sealed = val
			}
		case 2:
			if wire != 0 {
				return nil, false
			}
			v, vn, ok := consumeMinimalVarint(rem)
			if !ok || v > 2 {
				return nil, false
			}
			rem = rem[vn:]
			d.FrameClass = pb.FrameClass(v)
		}
	}
	return d, true
}

func (h *hub) read(ctx context.Context, conn *websocket.Conn, p *peer) {
	defer p.cancel()
	for {
		typ, b, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageBinary {
			return
		}
		if directed, ok := parseCanonicalDirectedPeerFrame(b); ok {
			h.directed(p, directed, time.Now())
			continue
		}
		f := &pb.PeerFrame{}
		if proto.Unmarshal(b, f) != nil {
			return
		}
		if f.GetDirectedPeerFrame() != nil {
			// Non-canonical DirectedPeerFrame: drop without disconnecting.
			continue
		}
		if r := f.GetForwardReply(); r != nil && p.dev.kind == pb.DeviceKind_DEVICE_KIND_MACHINE {
			h.mu.Lock()
			c := h.calls[r.CallId]
			if c != nil && c.peer == p {
				delete(h.calls, r.CallId)
			} else {
				c = nil
			}
			h.mu.Unlock()
			if c != nil {
				c.reply <- r
			}
		}
	}
}

func (h *hub) add(p *peer) {
	if p.dev.kind != pb.DeviceKind_DEVICE_KIND_MACHINE && h.s != nil {
		// Record last_seen before exposing p to concurrent broadcasts; otherwise
		// SQLite contention here can fill p.out and cancel p before serve()
		// enters its write loop to flush Ready.
		_ = h.s.store.tenant(p.dev.account).touchDevice(h.s.ctx, p.dev.id)
	}
	h.mu.Lock()
	var old *peer
	if p.dev.kind == pb.DeviceKind_DEVICE_KIND_MACHINE {
		old = h.machines[p.dev.id]
		h.machines[p.dev.id] = p
	} else {
		if h.clients[p.dev.account] == nil {
			h.clients[p.dev.account] = map[*peer]bool{}
		}
		h.clients[p.dev.account][p] = true
		h.directClientStacks[p.dev.id] = append(h.directClientStacks[p.dev.id], p)
		h.directClients[p.dev.id] = p
	}
	h.mu.Unlock()
	if old != nil {
		old.cancel()
	}
	if p.dev.kind == pb.DeviceKind_DEVICE_KIND_MACHINE {
		slog.Info("machine connected", "machine", p.dev.id)
		h.account(p.dev.account).machineChanged(p.dev.id)
	}
}

func (h *hub) remove(p *peer) {
	var disconnected []*call
	h.closeDirected(p)
	h.closeQueue(p)
	h.mu.Lock()
	gone := false
	if p.dev.kind == pb.DeviceKind_DEVICE_KIND_MACHINE {
		if h.machines[p.dev.id] == p {
			delete(h.machines, p.dev.id)
			gone = true
		}
		for id, c := range h.calls {
			if c.peer == p {
				delete(h.calls, id)
				disconnected = append(disconnected, c)
			}
		}
	} else {
		delete(h.clients[p.dev.account], p)
		stack := h.directClientStacks[p.dev.id]
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i] == p {
				copy(stack[i:], stack[i+1:])
				stack[len(stack)-1] = nil
				stack = stack[:len(stack)-1]
				break
			}
		}
		if len(stack) == 0 {
			delete(h.directClientStacks, p.dev.id)
			if h.directClients[p.dev.id] == p {
				delete(h.directClients, p.dev.id)
			}
		} else {
			h.directClientStacks[p.dev.id] = stack
			if h.directClients[p.dev.id] == p {
				h.directClients[p.dev.id] = stack[len(stack)-1]
			}
		}
		if len(h.clients[p.dev.account]) == 0 {
			delete(h.clients, p.dev.account)
		}
	}
	h.mu.Unlock()
	for _, c := range disconnected {
		c.reply <- nil
	} // One terminal result per buffered call; no hub lock held.
	if p.dev.kind != pb.DeviceKind_DEVICE_KIND_MACHINE {
		_ = h.s.store.tenant(p.dev.account).touchDevice(h.s.ctx, p.dev.id)
	}
	if gone {
		slog.Info("machine disconnected", "machine", p.dev.id)
		h.account(p.dev.account).machineChanged(p.dev.id)
	}
}

// send queues f for p, dropping the connection if p is too slow: too many
// frames are waiting for it, or too many bytes.
func (h *hub) send(p *peer, f *pb.ServerFrame) bool {
	q, err := marshalFrame(f)
	if err != nil {
		return false
	}
	return h.sendFrame(p, q)
}

func marshalFrame(f *pb.ServerFrame) (queuedFrame, error) {
	b, err := proto.Marshal(f)
	if err != nil {
		slog.Error("marshal frame", "err", err)
	}
	return queuedFrame{data: b, size: int64(len(b))}, err
}

func (h *hub) sendFrame(p *peer, q queuedFrame) bool {
	h.queueMu.Lock()
	if p.closed {
		h.queueMu.Unlock()
		return false
	}
	acct := p.dev.account
	if p.queued.Load()+q.size <= sendQueueBytes && h.accountQueueBytes[acct]+q.size <= accountSendQueueBytes && h.queueBytes+q.size <= relaySendQueueBytes {
		p.queued.Add(q.size)
		h.queueBytes += q.size
		h.accountQueueBytes[acct] += q.size
		select {
		case p.out <- q:
			h.queueMu.Unlock()
			return true
		default:
			h.releaseFrameLocked(p, q.size)
		}
	}
	h.queueMu.Unlock()
	slog.Warn("stream peer too slow; disconnecting", "device", p.dev.id)
	p.cancel()
	return false
}

// releaseFrame retains the reservation through a blocked socket write.
func (h *hub) releaseFrame(p *peer, size int64) {
	h.queueMu.Lock()
	defer h.queueMu.Unlock()
	if !p.closed {
		h.releaseFrameLocked(p, size)
	}
}

func (h *hub) releaseFrameLocked(p *peer, size int64) {
	p.queued.Add(-size)
	h.queueBytes -= size
	acct := p.dev.account
	h.accountQueueBytes[acct] -= size
	if h.accountQueueBytes[acct] == 0 {
		delete(h.accountQueueBytes, acct)
	}
}

// closeQueue prevents producers from reserving more after disconnect and
// drops references to unwritten bytes. A racing write releases nothing twice.
func (h *hub) closeQueue(p *peer) {
	h.queueMu.Lock()
	defer h.queueMu.Unlock()
	if p.closed {
		return
	}
	h.releaseFrameLocked(p, p.queued.Load())
	p.closed = true
	for {
		select {
		case <-p.out:
		default:
			return
		}
	}
}

// broadcast pushes f to every client of the account, after the change is
// stored.
func (a accountHub) broadcast(f *pb.ServerFrame) {
	if ev := f.GetEventsAppended(); ev != nil {
		for _, part := range splitEvents(ev) {
			a.broadcastFrame(&pb.ServerFrame{Kind: &pb.ServerFrame_EventsAppended{EventsAppended: part}})
		}
		return
	}
	a.broadcastFrame(f)
}

func (a accountHub) broadcastFrame(f *pb.ServerFrame) {
	q, err := marshalFrame(f)
	if err != nil {
		return
	}
	a.h.mu.Lock()
	clients := a.h.clients[a.acct]
	peers := make([]*peer, 0, len(clients))
	for p := range clients {
		peers = append(peers, p)
	}
	a.h.mu.Unlock()
	for _, p := range peers {
		a.h.sendFrame(p, q)
	}
}

// splitEvents keeps pushed frames below the frame limit.
func splitEvents(ev *pb.EventsAppended) []*pb.EventsAppended {
	var out []*pb.EventsAppended
	cur := &pb.EventsAppended{MachineId: ev.MachineId, SessionId: ev.SessionId}
	size := 0
	for _, e := range ev.Events {
		n := proto.Size(e)
		if len(cur.Events) > 0 && size+n > maxFrameBytes/2 {
			out = append(out, cur)
			cur = &pb.EventsAppended{MachineId: ev.MachineId, SessionId: ev.SessionId}
			size = 0
		}
		cur.Events = append(cur.Events, e)
		size += n
	}
	if len(cur.Events) > 0 {
		out = append(out, cur)
	}
	return out
}

// machineChanged tells the clients about a machine as it is now. Every
// connect and disconnect is followed by a call, and calls do not overlap:
// the last broadcast is the machine's last state. Clients take the online
// flag as it comes, so a stale one would stay until the next change.
func (a accountHub) machineChanged(id string) {
	if err := a.updateMachine(a.h.s.ctx, id, nil, 0); err != nil && !errors.Is(err, errNoRows) {
		slog.Error("load machine", "machine", id, "err", err)
	}
}

func (a accountHub) updateMachine(ctx context.Context, id string, meta []byte, revision uint64) error {
	unlock := a.h.changeLocks.lock(a.acct)
	defer unlock()
	m, err := a.h.s.store.tenant(a.acct).updateMachine(ctx, id, meta, revision)
	if err != nil {
		return err
	}
	m.Online = a.online(id)
	a.broadcast(&pb.ServerFrame{Kind: &pb.ServerFrame_MachineUpdated{MachineUpdated: &pb.MachineUpdated{Machine: m}}})
	return nil
}

// errUnknown is returned when a command reached the daemon, or may have,
// but no result came back. Retrying with the same request ID is safe.
func errUnknown(why string) error {
	return connect.NewError(connect.CodeDeadlineExceeded,
		errors.New(why+"; the command may or may not have run, retry with the same request ID"))
}

// forward sends a sealed command to a machine and waits for the result.
func (a accountHub) forward(ctx context.Context, machineID string, fc *pb.ForwardCall) (*pb.ForwardReply, error) {
	h := a.h
	permit, ok := ctx.Value(attemptPermitKey{}).(*attemptPermit)
	if !ok || permit.id != fc.AttemptId {
		return nil, attemptUnknown("attempt_unsealed")
	}
	h.mu.Lock()
	p := a.machineLocked(machineID)
	if p == nil {
		h.mu.Unlock()
		return nil, permit.refuse(connect.NewError(connect.CodeUnavailable, errors.New("machine is offline")), "machine_offline")
	}
	h.nextCall++
	id := h.nextCall
	c := &call{peer: p, reply: make(chan *pb.ForwardReply, 1)}
	h.calls[id] = c
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.calls, id)
		h.mu.Unlock()
	}()
	fc = proto.CloneOf(fc)
	fc.CallId = id
	if err := permit.enqueue(ctx, func() bool { return h.send(p, &pb.ServerFrame{Kind: &pb.ServerFrame_ForwardCall{ForwardCall: fc}}) }); err != nil {
		return nil, err
	}
	timer := time.NewTimer(h.s.cfg.ForwardTimeout)
	defer timer.Stop()
	select {
	case r := <-c.reply:
		switch {
		case r == nil:
			return nil, errUnknown("the machine disconnected")
		case r.EntryFailure:
			return nil, connect.NewError(connect.CodeAborted, devicesec.ErrInvalid)
		case r.Result == nil:
			return nil, errUnknown("the machine sent no result")
		}
		if r.AttemptId != fc.AttemptId {
			return nil, errUnknown("result attempt mismatch")
		}
		if _, err := checkEnvelope(r.Result, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_COMMAND_RESULT, MachineId: machineID}); err != nil {
			return nil, errUnknown("the machine sent a malformed result")
		}
		return r, nil
	case <-timer.C:
		return nil, errUnknown("no reply from the machine in time")
	case <-ctx.Done():
		return nil, errUnknown("request canceled")
	}
}

// drop disconnects a machine, e.g. after it was removed.
func (a accountHub) drop(machineID string) {
	a.h.mu.Lock()
	p := a.machineLocked(machineID)
	a.h.mu.Unlock()
	if p != nil {
		p.cancel()
	}
}
