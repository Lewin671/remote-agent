package relay

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"github.com/Lewin671/remote-agent/internal/eventview"
	"github.com/Lewin671/remote-agent/internal/paths"
	"github.com/Lewin671/remote-agent/internal/protocol"
	"github.com/Lewin671/remote-agent/internal/transport"
	"github.com/Lewin671/remote-agent/internal/transport/direct"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/peerwire"
	"google.golang.org/protobuf/proto"
)

const (
	directEventMaxBatch           = 16
	directEventQueueMaxItems      = 32
	directEventQueueMaxBytes      = 256 << 10
	directResultQueueMaxItems     = 128
	directResultQueueMaxBytes     = 2 << 20
	directTermQueueMaxItems       = 128
	directTermQueueMaxBytes       = 2 << 20
	directLowMaxBuffered          = 16 << 10
	directMaintActiveInterval     = 25 * time.Millisecond
	directMaintIdleInterval       = time.Second
	directTailerReconcileInterval = time.Second
	directKeyCacheLimit           = 64
)

type cachedSessionKey struct {
	path    string
	info    os.FileInfo
	modTime time.Time
	size    int64
	key     []byte
}

type peerWriteItem struct {
	raw      []byte
	deadline time.Time
}

type directTailer struct {
	cancel context.CancelFunc
}

type directPeer struct {
	paths            [2]*direct.Path
	nextCapabilities uint64
	lastCapabilities *pb.MachineCapabilities
	lastCapAttempt   *pb.MachineCapabilities
	policyVersion    directPolicyVersion
	processValid     atomic.Bool
	initiated        bool
	session          *direct.Session
	peer             peerwire.Public // Initial member/bootstrap hint; authoritative Instance/Boot comes from session.Peer().
	binding          deviceauth.PeerBinding
	codec            *peerwire.Codec
	connection       []byte
	expires          uint64
	subSeq           atomic.Uint64
	subscribed       map[string]struct{} // guarded by directManager.mu

	writeMu            sync.Mutex
	activeWritePath    *direct.Path
	writeWake          chan struct{}
	highQueue          []peerWriteItem
	highBytes          int
	termQueue          []peerWriteItem
	termBytes          int
	lowQueue           []peerWriteItem
	lowBytes           int
	peerTerminalDirect atomic.Bool
}
type peerInput struct {
	peer string
	raw  []byte
}
type peerOutput struct {
	peer  string
	class int
	data  []byte
	out   direct.Outbound
	until time.Time
}
type directedUsage struct{ frames, bytes [2]int }
type directManager struct {
	authReservations map[string]peerReservation
	authCounts       map[string]int
	authLastSweep    time.Time
	inMu             sync.Mutex
	inClosed         bool
	inFlightPeers    map[string]struct{}
	onIncomingDone   func() // optional test hook called after finishIncoming
	inboundPeers     map[string]*peerRates
	inboundAccount   [2]linkcore.Tokens

	closeOnce sync.Once

	d                                       *dispatcher
	self                                    *direct.Identity
	policy                                  *directPolicyStore
	pool                                    *direct.Pool
	ctx                                     context.Context
	cancel                                  context.CancelFunc
	workers                                 sync.WaitGroup
	mu                                      sync.Mutex
	closed                                  bool
	sessions                                map[string]*directPeer
	active                                  map[string]*directPeer
	probeOwners                             map[string]*directPeer
	tailers                                 map[string]*directTailer
	incoming                                linkcore.FairQueue[*peerInput]
	outgoing                                [3]linkcore.FairQueue[*peerOutput]
	queued                                  map[string]*directedUsage
	queuedBytes                             [2]int
	tokens                                  [2]linkcore.Tokens
	readWake, writeWake, maintWake, capWake chan struct{}
	tailersDirty                            bool
	maintTicks                              atomic.Uint64
	keyCacheMu                              sync.Mutex
	keyCache                                map[string]cachedSessionKey
	keyReads                                atomic.Uint64
	path                                    transport.Path
	pathGeneration                          atomic.Uint64
	announced                               uint64
	stun                                    []string
	loopback                                bool
	clock                                   func() time.Time
	port                                    *direct.PortMux
	capabilities                            atomic.Pointer[pb.MachineCapabilities]
	startTail                               func(context.Context, string, uint64, bool)
	onPathReady                             func()
}

func newDirectManager(d *dispatcher) (*directManager, error) {
	if d.acct.Security == nil || len(d.acct.DeviceSeed) != 32 {
		return nil, devicesec.ErrUntrusted
	}
	box, err := ecdh.X25519().NewPrivateKey(d.acct.Security.XPrivate)
	if err != nil {
		return nil, err
	}
	sign := ed25519.NewKeyFromSeed(d.acct.DeviceSeed)
	_, head, id := d.security.endpoint.Snapshot()
	member, ok := head.Core.Member(id)
	if !ok || member.Kind != devicesec.Machine || !bytes.Equal(member.EdPublic[:], sign.Public().(ed25519.PublicKey)) || !bytes.Equal(member.XPublic[:], box.PublicKey().Bytes()) {
		return nil, devicesec.ErrUntrusted
	}
	policy, err := openDirectPolicy(filepath.Join(paths.Dir(), "direct-policy-"+id+".json"))
	if err != nil {
		return nil, err
	}
	instance, boot := make([]byte, 16), make([]byte, 32)
	_, _ = rand.Read(instance)
	_, _ = rand.Read(boot)
	ctx, cancel := context.WithCancel(d.ctx)
	m := &directManager{d: d, self: &direct.Identity{ID: []byte(id), Role: 2, Sign: sign, Box: box, Instance: instance, Boot: boot}, policy: policy, pool: direct.NewPool(8), ctx: ctx, cancel: cancel, inFlightPeers: map[string]struct{}{}, sessions: map[string]*directPeer{}, active: map[string]*directPeer{}, probeOwners: map[string]*directPeer{}, tailers: map[string]*directTailer{}, queued: map[string]*directedUsage{}, readWake: make(chan struct{}, 2), writeWake: make(chan struct{}, 1), maintWake: make(chan struct{}, 1), capWake: make(chan struct{}, 1), keyCache: map[string]cachedSessionKey{}}
	// STUN is optional: what the relay advertises in Ready (see stunServers),
	// unless this computer names its own; never a guess or a third party.
	if address := os.Getenv("REMOTE_AGENT_STUN_URL"); address != "" {
		m.stun = []string{address}
	}
	m.loopback = d.endpoint.r.directLoopback
	m.clock = d.endpoint.r.directClock
	if d.endpoint.r.directSTUN != nil {
		m.stun = append([]string{}, d.endpoint.r.directSTUN...)
	}
	// One fixed UDP port for host candidates (REMOTE_AGENT_DIRECT_PORT, 0 for
	// ephemeral ports), so a firewall can let in exactly that port.
	if port := directPort(os.Getenv("REMOTE_AGENT_DIRECT_PORT")); port > 0 && !m.loopback {
		m.port = direct.NewPortMux(port, false)
	}
	m.incoming = linkcore.FairQueue[*peerInput]{Entries: 256, Bytes: 4 << 20, PeerEntries: 64, PeerBytes: 1 << 20}
	for i := range m.outgoing {
		m.outgoing[i] = linkcore.FairQueue[*peerOutput]{Entries: 4096, Bytes: 32 << 20, PeerEntries: 512, PeerBytes: 4 << 20}
	}
	for range 2 {
		m.workers.Go(m.readLoop)
	}
	m.workers.Go(m.writeLoop)
	m.workers.Go(m.maintenance)
	m.workers.Go(m.capabilityLoop)
	if d != nil && d.endpoint != nil {
		d.endpoint.direct.Store(m)
		d.endpoint.r.directRef.Store(m)
	}
	return m, nil
}

// stunServers is this computer's override if set, else the relay's offer.
func (m *directManager) stunServers() []string {
	if m.stun != nil {
		return m.stun
	}
	if p := m.d.endpoint.relayStun.Load(); p != nil {
		return *p
	}
	return nil
}

func (m *directManager) nowTime() time.Time {
	if m.clock != nil {
		return m.clock()
	}
	return time.Now()
}

// directPort reads REMOTE_AGENT_DIRECT_PORT: empty is the default port, 0 or
// anything not a port turns the fixed port off.
func directPort(value string) int {
	if value == "" {
		return direct.DefaultPort
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 || n > 65535 {
		return 0
	}
	return n
}
func (m *directManager) close() {
	m.closeOnce.Do(func() {
		if m.d != nil && m.d.endpoint != nil {
			m.d.endpoint.direct.CompareAndSwap(m, nil)
		}
		m.inMu.Lock()
		m.inClosed = true
		m.inMu.Unlock()
		m.mu.Lock()
		m.closed = true
		m.cancel()
		for sid, tr := range m.tailers {
			tr.cancel()
			delete(m.tailers, sid)
		}
		var sessions []*direct.Session
		for _, p := range m.sessions {
			p.subscribed = nil
			p.clearWrites()
			p.session.Close()
			sessions = append(sessions, p.session)
		}
		clear(m.probeOwners)
		m.path = nil
		m.mu.Unlock()
		for _, s := range sessions {
			s.Wait()
		}
		m.workers.Wait()
		m.port.Close()
	})
}
func (m *directManager) attach(path transport.Path) (uint64, func()) {
	m.mu.Lock()
	generation := m.pathGeneration.Add(1)
	m.path = path
	m.mu.Unlock()
	notify(m.writeWake)
	notify(m.maintWake)
	return generation, func() {
		m.mu.Lock()
		if m.pathGeneration.Load() == generation {
			m.pathGeneration.Add(1)
			m.path = nil
		}
		m.mu.Unlock()
	}
}
func (m *directManager) receive(raw []byte) {
	f, err := peerwire.Parse(raw, 5)
	if err != nil || len(f) != 5 || !f[1].Bytes || len(f[1].B) != 32 || !bytes.Equal(f[2].B, m.self.ID) {
		return
	}
	peer := string(f[1].B)
	m.inMu.Lock()
	if !m.inClosed && !f[3].Bytes && m.allowIncoming(peer, int(f[3].U)-1, len(raw), m.nowTime()) {
		frame := &peerInput{peer, append([]byte(nil), raw...)}
		if m.incoming.Push(frame.peer, frame.peer, len(raw), frame) {
			notify(m.readWake)
		}
	}
	m.inMu.Unlock()
}
func (m *directManager) delivery(result *pb.PeerFrameResult, generation uint64) {
	if len(result.FrameId) != 16 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || generation != m.pathGeneration.Load() {
		return
	}
	owner := m.probeOwners[string(result.FrameId)]
	delete(m.probeOwners, string(result.FrameId))
	if result.Status == pb.PeerFrameResult_OFFLINE && owner != nil && owner.initiated && owner.session != nil && !owner.session.Established() {
		owner.subscribed = nil
		owner.clearWrites()
		owner.session.Close()
		if m.active[owner.binding.Peer.ID] == owner {
			delete(m.active, owner.binding.Peer.ID)
		}
		m.tailersDirty = true
		notify(m.maintWake)
		return
	}
	for _, p := range m.sessions {
		p.session.Delivery(result.FrameId, uint32(result.Status), uint64(result.RetryAfterMs), func() bool { return m.ctx.Err() == nil && m.pathGeneration.Load() == generation })
	}
}
func (m *directManager) scope(id string) (deviceauth.PeerBinding, *peerwire.Codec, peerwire.Public, bool) {
	pin, head, selfID := m.d.security.endpoint.Snapshot()
	self, own := head.Core.Member(selfID)
	peer, ok := head.Core.Member(id)
	hash, err := head.Hash()
	binding := deviceauth.PeerBinding{Self: self, Peer: peer, Head: hash}
	if err != nil || !own || !ok || peer.Kind != devicesec.Client || !m.d.security.directCurrent(self, peer, hash) {
		return binding, nil, peerwire.Public{}, false
	}
	codec, err := peerwire.NewCodec(pin.Account, pin.Domain, hash, head.Core.Epoch, protocol.PeerVersion)
	if err != nil {
		return binding, nil, peerwire.Public{}, false
	}
	return binding, codec, peerwire.Public{ID: []byte(peer.ID), Role: 1, Sign: append([]byte(nil), peer.EdPublic[:]...), Box: append([]byte(nil), peer.XPublic[:]...)}, true
}

type openCandidate struct {
	peer *directPeer
	pub  peerwire.Public
	conn []byte
}

func (m *directManager) popIncoming() (*peerInput, bool) {
	m.inMu.Lock()
	defer m.inMu.Unlock()
	input, ok := m.incoming.Pop(func(v *peerInput) bool {
		_, busy := m.inFlightPeers[v.peer]
		return !busy
	})
	if ok {
		if m.inFlightPeers == nil {
			m.inFlightPeers = map[string]struct{}{}
		}
		m.inFlightPeers[input.peer] = struct{}{}
		if m.incoming.Len() > 0 {
			notify(m.readWake)
		}
	}
	return input, ok
}

func (m *directManager) finishIncoming(peer string) {
	m.inMu.Lock()
	delete(m.inFlightPeers, peer)
	if m.incoming.Len() > 0 {
		notify(m.readWake)
	}
	onDone := m.onIncomingDone
	m.inMu.Unlock()
	if onDone != nil {
		onDone()
	}
}

func (m *directManager) readLoop() {
	for {
		input, ok := m.popIncoming()
		if !ok {
			select {
			case <-m.ctx.Done():
				return
			case <-m.readWake:
				continue
			}
		}
		if !m.processIncoming(input) {
			return
		}
	}
}

func (m *directManager) processIncoming(input *peerInput) bool {
	defer m.finishIncoming(input.peer)
	if m.ctx.Err() != nil {
		return false
	}
	binding, codec, peer, ok := m.scope(input.peer)
	if !ok {
		return true
	}
	nowTime := m.nowTime()
	now := uint64(nowTime.UnixMilli())

	// Snapshot candidate sessions for this peer without holding m.mu during crypto.
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return false
	}
	var candidates []openCandidate
	active := m.active[input.peer]
	if active != nil && active.binding == binding && active.session != nil {
		candidates = append(candidates, openCandidate{peer: active, pub: active.session.Peer(), conn: active.connection})
	}
	for _, p := range m.sessions {
		if p == active || p.binding != binding || p.session == nil {
			continue
		}
		candidates = append(candidates, openCandidate{peer: p, pub: p.session.Peer(), conn: p.connection})
	}
	m.mu.Unlock()

	var opened peerwire.Opened
	var matched *directPeer
	var isBootstrap bool
	var openedOK bool

	if len(candidates) == 0 {
		if o, err := m.self.Open(codec, input.raw, peer, now); err == nil && o.Context.Class == 1 && (o.Type == 1 || o.Type == 2) {
			opened = o
			isBootstrap = true
			openedOK = true
		}
	} else {
		for _, c := range candidates {
			o, err := m.self.Open(codec, input.raw, c.pub, now)
			if err != nil {
				continue
			}
			if o.Context.Class == 1 && (o.Type == 1 || o.Type == 2) {
				opened = o
				isBootstrap = true
				openedOK = true
				break
			}
			if bytes.Equal(o.Context.Connection, c.conn) {
				opened = o
				matched = c.peer
				openedOK = true
				break
			}
		}
	}
	if !openedOK {
		return true
	}
	if _, err := peerwire.KnownPayload(opened.Context.Class, opened.Type, opened.Payload); err != nil {
		return true
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return false
	}
	if !m.reserveAuthentication(input.peer, opened, nowTime) {
		m.mu.Unlock()
		return true
	}
	var target *directPeer
	if isBootstrap {
		target = m.sessions[string(opened.Context.Connection)]
		if target == nil && opened.Type == 1 {
			peer.Instance = append([]byte(nil), opened.Context.SenderInstance...)
			peer.Boot = append([]byte(nil), opened.Context.SenderBoot...)
			target = m.createLocked(binding, codec, peer, opened.Context.Connection, false, now, opened.Context.Deadline)
		}
	} else {
		target = matched
	}
	if target != nil && target.binding == binding && target.session != nil {
		target.session.Receive(input.raw)
	}
	m.mu.Unlock()
	return true
}
func (m *directManager) createLocked(binding deviceauth.PeerBinding, codec *peerwire.Codec, peer peerwire.Public, connection []byte, initiate bool, now, deadline uint64) *directPeer {
	deadline = min(deadline, now+10000)
	id := binding.Peer.ID
	if _, exists := m.active[id]; !exists && len(m.active) >= 8 {
		if initiate {
			return nil
		}
		var evictID string
		var evict *directPeer
		for aid, ap := range m.active {
			if ap != nil && ap.initiated && ap.session != nil && !ap.session.Established() {
				evictID = aid
				evict = ap
				break
			}
		}
		if evict == nil {
			return nil
		}
		evict.subscribed = nil
		evict.clearWrites()
		evict.session.Close()
		delete(m.active, evictID)
		m.tailersDirty = true
	}
	count := 0
	for _, p := range m.sessions {
		if p.binding.Peer.ID == id {
			count++
		}
	}
	if count >= 32 || len(m.sessions) >= 256 {
		return nil
	}
	// An explicit new peer process invalidates old connections for that peer.
	// Existing healthy sessions for the same process remain active until a
	// candidate round proves bootstrap and wins handoff.
	for _, existing := range m.sessions {
		existingBoot := existing.peer.Boot
		if existing.session != nil {
			if ep := existing.session.Peer(); len(ep.Boot) > 0 {
				existingBoot = ep.Boot
			}
		}
		if existing.binding.Peer.ID == id && len(existingBoot) > 0 && len(peer.Boot) > 0 && !bytes.Equal(existingBoot, peer.Boot) {
			existing.processValid.Store(false)
			existing.clearWrites()
			existing.session.Close()
			if m.active[id] == existing {
				delete(m.active, id)
			}
			m.tailersDirty = true
		}
	}
	p := &directPeer{policyVersion: m.policy.version(id), initiated: initiate, binding: binding, codec: codec, peer: peer, connection: append([]byte(nil), connection...), expires: now + 10000 + devicesec.MaxClockSkew, writeWake: make(chan struct{}, 1)}
	p.processValid.Store(true)
	allow := func() bool {
		return p.processValid.Load() && m.ctx.Err() == nil && m.d.security.directCurrent(binding.Self, binding.Peer, binding.Head)
	}
	allowReason := func() string {
		if !p.processValid.Load() {
			return "process_replaced"
		}
		if m.ctx.Err() != nil {
			return "owner_closed"
		}
		return m.d.security.directCurrentReason(binding.Self, binding.Peer, binding.Head)
	}
	_, head, _ := m.d.security.endpoint.Snapshot()
	authority := head.Core.AuthorityID
	s, err := direct.NewSession(m.ctx, direct.SessionConfig{Self: m.self, Peer: peer, Codec: codec, Connection: connection, Deadline: deadline, Pool: m.pool, Allow: allow, AllowReason: allowReason, Policy: func() bool { return m.policy.matches(id, p.policyVersion) }, STUN: m.stunServers(), LoopbackOnly: m.loopback, Port: m.port, Now: m.nowTime,
		Send:   func(out direct.Outbound) bool { return m.sendFor(id, p, out) },
		Chosen: func() { m.choose(p) }, BeforeOffer: func() { m.choose(p) },
		Control: func(o peerwire.Opened, now uint64) (uint64, []byte) {
			if o.Type == 9 {
				body, err := m.policy.apply(o, authority)
				if err == nil {
					return 13, body
				}
				return 0, nil
			}
			if o.Type == 1 || o.Type == 14 {
				if _, err := peerwire.CapabilityExpiry(o, now); err != nil {
					return 0, nil
				}
				if o.Type == 1 {
					var caps pb.Capabilities
					if proto.Unmarshal(o.Payload, &caps) == nil {
						const wantTermMask uint32 = (1 << 2) | (1 << 3) | (1 << 5) | (1 << 6) | (1 << 7) | (1 << 8) | (1 << 11) | (1 << 12)
						var mask uint32
						for _, ct := range caps.ControlTypes {
							if ct < 32 {
								mask |= 1 << ct
							}
						}
						if (mask & wantTermMask) == wantTermMask {
							p.peerTerminalDirect.Store(true)
						}
					}
				}
				return 4, peerwire.PB(peerwire.U(4, o.Context.Class), peerwire.U(5, o.Context.Seq), peerwire.B(6, o.Hash), peerwire.U(7, o.Context.Generation), peerwire.U(8, o.Context.Use))
			}
			if o.Type == 15 {
				var sub pb.DirectEventSubscription
				if proto.Unmarshal(o.Payload, &sub) != nil || len(sub.SessionIds) > 4 {
					return 0, nil
				}
				seen := make(map[string]struct{}, len(sub.SessionIds))
				for _, sid := range sub.SessionIds {
					if len(sid) == 0 || len(sid) > 128 {
						return 0, nil
					}
					seen[sid] = struct{}{}
				}
				if o.Context.Seq > p.subSeq.Load() {
					initialAfter := map[string]uint64{}
					if m.d.endpoint != nil && m.d.endpoint.r != nil && m.d.endpoint.r.backend != nil {
						for sid := range seen {
							if info, err := m.d.endpoint.r.backend.SessionInfo(sid); err == nil && info != nil {
								initialAfter[sid] = info.LastSeq
							}
						}
					}
					m.mu.Lock()
					if !m.closed && p.processValid.Load() && o.Context.Seq > p.subSeq.Load() {
						p.subSeq.Store(o.Context.Seq)
						p.subscribed = seen
						m.reconcileTailersLocked(initialAfter)
						notify(m.maintWake)
					}
					m.mu.Unlock()
				}
				return 4, peerwire.PB(peerwire.U(4, o.Context.Class), peerwire.U(5, o.Context.Seq), peerwire.B(6, o.Hash), peerwire.U(7, o.Context.Generation), peerwire.U(8, o.Context.Use))
			}
			if o.Type == 2 || o.Type == 3 || o.Type == 4 || o.Type == 5 || o.Type == 6 || o.Type == 8 {
				if m.d != nil && m.d.endpoint != nil {
					return m.d.endpoint.handleDirectTerminalControl(m, p, o, now)
				}
			}
			return 0, nil
		},
		Ready: func(use uint64, path *direct.Path) {
			m.mu.Lock()
			if m.closed || !p.session.Active() || !allow() || m.sessions[string(connection)] != p || m.active[id] != p {
				m.mu.Unlock()
				path.Close()
				return
			}
			p.paths[use-1] = path
			p.nextCapabilities = 0
			m.workers.Go(func() { m.readPath(p, use, path) })
			if use == 1 {
				p.writeMu.Lock()
				p.activeWritePath = path
				p.writeMu.Unlock()
				notify(p.writeWake)
				m.workers.Go(func() { m.writePath(p, path) })
				m.reconcileTailersLocked(nil)
			}
			onPathReady := m.onPathReady
			m.mu.Unlock()
			notify(m.maintWake)
			notify(m.capWake)
			if onPathReady != nil {
				onPathReady()
			}
		},
	}, initiate)
	if err != nil {
		return nil
	}
	p.session = s
	m.sessions[string(connection)] = p
	if current := m.active[id]; current == nil || !current.session.Active() {
		m.active[id] = p
		notify(m.capWake)
	}
	notify(m.maintWake)
	return p
}
func (m *directManager) peerAllowed(peer *directPeer) bool {
	if peer == nil || peer.session == nil {
		return false
	}
	fresh := m.d.security.directFresh.Load()
	return peer.processValid.Load() &&
		peer.session.Active() &&
		m.ctx.Err() == nil &&
		fresh != nil &&
		fresh.head == peer.binding.Head &&
		m.d.security.now() < min(fresh.until, fresh.leaseUntil) &&
		!m.d.security.blocked.Load() &&
		m.policy.matches(peer.binding.Peer.ID, peer.policyVersion)
}

func (m *directManager) peerAuthorized(peer *directPeer) bool {
	return m.peerAllowed(peer) && m.d.security.endpoint.CheckPeer(peer.binding.Self, peer.binding.Peer, peer.binding.Head, m.d.security.now()) == nil
}

func (p *directPeer) enqueueHigh(raw []byte, deadline time.Time) bool {
	if len(raw) == 0 || len(raw) > (1<<20) {
		return false
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if len(p.highQueue) >= directResultQueueMaxItems || p.highBytes+len(raw) > directResultQueueMaxBytes {
		return false
	}
	p.highQueue = append(p.highQueue, peerWriteItem{raw: raw, deadline: deadline})
	p.highBytes += len(raw)
	notify(p.writeWake)
	return true
}

func (p *directPeer) enqueueTerm(raw []byte, deadline time.Time) bool {
	if len(raw) == 0 || len(raw) > (1<<20) {
		return false
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if len(p.termQueue) >= directTermQueueMaxItems || p.termBytes+len(raw) > directTermQueueMaxBytes {
		return false
	}
	p.termQueue = append(p.termQueue, peerWriteItem{raw: raw, deadline: deadline})
	p.termBytes += len(raw)
	notify(p.writeWake)
	return true
}

func (p *directPeer) enqueueLow(raw []byte) bool {
	if len(raw) == 0 || len(raw) > direct.MaxSingleFragmentBytes {
		return false
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if len(p.lowQueue) >= directEventQueueMaxItems || p.lowBytes+len(raw) > directEventQueueMaxBytes {
		return false
	}
	p.lowQueue = append(p.lowQueue, peerWriteItem{raw: raw})
	p.lowBytes += len(raw)
	notify(p.writeWake)
	return true
}

func (p *directPeer) clearWrites() {
	p.writeMu.Lock()
	p.highQueue = nil
	p.highBytes = 0
	p.termQueue = nil
	p.termBytes = 0
	p.lowQueue = nil
	p.lowBytes = 0
	p.activeWritePath = nil
	p.writeMu.Unlock()
}

func popQueueHead(q *[]peerWriteItem) peerWriteItem {
	s := *q
	item := s[0]
	n := len(s) - 1
	if n == 0 {
		s[0] = peerWriteItem{}
		*q = nil
		return item
	}
	copy(s[:n], s[1:])
	s[n] = peerWriteItem{}
	*q = s[:n]
	return item
}

func (p *directPeer) popWrite() (item peerWriteItem, isHigh, ok bool) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.popWriteLocked()
}

func (p *directPeer) popWriteFor(path *direct.Path) (item peerWriteItem, isHigh, ok, active bool) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	select {
	case <-path.Done():
		return peerWriteItem{}, false, false, false
	default:
	}
	if p.activeWritePath != nil && p.activeWritePath != path {
		return peerWriteItem{}, false, false, false
	}
	item, isHigh, ok = p.popWriteLocked()
	return item, isHigh, ok, true
}

func (p *directPeer) popWriteLocked() (item peerWriteItem, isHigh, ok bool) {
	if len(p.highQueue) > 0 {
		item = popQueueHead(&p.highQueue)
		p.highBytes -= len(item.raw)
		return item, true, true
	}
	if len(p.termQueue) > 0 {
		item = popQueueHead(&p.termQueue)
		p.termBytes -= len(item.raw)
		return item, true, true
	}
	if len(p.lowQueue) > 0 {
		item = popQueueHead(&p.lowQueue)
		p.lowBytes -= len(item.raw)
		return item, false, true
	}
	return peerWriteItem{}, false, false
}

func (m *directManager) activePeerFor(peerID string) (*directPeer, bool) {
	if m == nil || peerID == "" {
		return nil, false
	}
	m.mu.Lock()
	p := m.active[peerID]
	hasRead := p != nil && p.paths[0] != nil
	m.mu.Unlock()
	if !hasRead || !m.peerAuthorized(p) {
		return nil, false
	}
	return p, true
}

func (m *directManager) writePath(peer *directPeer, path *direct.Path) {
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-path.Done():
			return
		default:
		}
		item, isHigh, ok, active := peer.popWriteFor(path)
		if !active {
			return
		}
		if !ok {
			select {
			case <-m.ctx.Done():
				return
			case <-path.Done():
				return
			case <-peer.writeWake:
				continue
			}
		}
		if !m.peerAuthorized(peer) {
			continue
		}
		if isHigh {
			now := m.d.security.now()
			dl := item.deadline.UnixMilli()
			if dl <= 0 || uint64(dl) <= now {
				continue
			}
			remMs := uint64(dl) - now
			ctx, cancel := context.WithTimeout(m.ctx, time.Duration(remMs)*time.Millisecond)
			_ = path.Write(ctx, item.raw)
			cancel()
			continue
		}
		path.TryWriteLow(item.raw, directLowMaxBuffered)
	}
}

func (m *directManager) readPath(peer *directPeer, use uint64, path *direct.Path) {
	defer func() {
		path.Close()
		path.Wait()
		if use == 1 {
			m.mu.Lock()
			wasActive := peer.paths[0] == path
			if wasActive {
				peer.paths[0] = nil
				peer.writeMu.Lock()
				if peer.activeWritePath == path {
					peer.activeWritePath = nil
				}
				peer.writeMu.Unlock()
				m.reconcileTailersLocked(nil)
				notify(m.maintWake)
			}
			cur := m.active[peer.binding.Peer.ID]
			notifyClosed := wasActive && (cur == nil || cur == peer)
			m.mu.Unlock()
			// N-L: only notify terminal hub if the closed path was still the active use=1 path
			// and this session has not been superseded by a newer active session for the peer.
			if notifyClosed && m.d != nil && m.d.endpoint != nil {
				m.d.endpoint.onDirectPeerPathClosed(peer.binding.Peer.ID)
			}
		}
	}()
	// This local gate has no endpoint lock: AcceptOptions invokes it while the
	// endpoint atomically checks the full peer binding under its admission lock.
	allow := func() bool { return m.peerAllowed(peer) }
	for {
		raw, err := path.Read(m.ctx)
		if err != nil {
			return
		}
		env := &pb.Envelope{}
		if proto.Unmarshal(raw, env) != nil {
			continue
		}
		wire, err := deviceauth.FromEnvelope(env)
		if err != nil {
			continue
		}
		header, err := devicesec.ParseHeader(wire.Header)
		if err != nil || header.Sender != peer.binding.Peer.ID || header.Machine != m.d.acct.DeviceID {
			continue
		}
		if use == 1 && header.Purpose.Control() && header.Purpose != devicesec.Command {
			if m.peerAuthorized(peer) && m.d != nil && m.d.endpoint != nil {
				m.d.endpoint.handleDirectTerminalInput(peer.binding.Peer.ID, header.Request, raw)
			}
			continue
		}
		if header.Purpose != devicesec.Command {
			continue
		}
		deadline := time.UnixMilli(int64(header.Deadline))
		m.d.endpoint.dispatchDirect(m.ctx, peer.binding, use, allow, env, func(reply *pb.ForwardReply) {
			if reply.Result == nil || !m.peerAuthorized(peer) {
				return
			}
			raw, err := proto.Marshal(reply.Result)
			if err != nil {
				return
			}
			if use == 1 {
				peer.enqueueHigh(raw, deadline)
				return
			}
			path.TryWrite(raw, deadline)
		})
	}
}
func (m *directManager) send(peer string, out direct.Outbound) bool {
	return m.sendFor(peer, nil, out)
}

func (m *directManager) sendFor(peer string, owner *directPeer, out direct.Outbound) bool {
	f, err := peerwire.Parse(out.Raw, 5)
	if err != nil || len(f) != 5 {
		return false
	}
	class := int(f[3].U) - 1
	if class < 0 || class > 1 {
		return false
	}
	data, err := proto.Marshal(&pb.PeerFrame{Kind: &pb.PeerFrame_DirectedPeerFrame{DirectedPeerFrame: &pb.DirectedPeerFrame{ToDevice: f[2].B, FrameClass: pb.FrameClass(f[3].U), FrameId: f[4].B, Sealed: f[5].B}}})
	if err != nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.path == nil {
		return false
	}
	usage := m.queued[peer]
	if usage == nil {
		usage = &directedUsage{}
	}
	frames, maxBytes := 256, 4<<20
	if class == 1 {
		frames, maxBytes = 512, 1<<20
	}
	if usage.frames[class] >= frames || usage.bytes[class]+len(data) > maxBytes || m.queuedBytes[0]+m.queuedBytes[1]+len(data) > 32<<20 || class == 0 && m.queuedBytes[0]+len(data) > 24<<20 {
		return false
	}
	queue := 1
	if class == 1 {
		queue = 0
	} else if !out.Critical {
		queue = 2
	}
	now := m.nowTime()
	until := minTime(now.Add(time.Second), time.UnixMilli(int64(out.Deadline)))
	if !now.Before(until) {
		return false
	}
	q := &peerOutput{peer, class, data, out, until}
	if !m.outgoing[queue].Push(peer, peer, len(data), q) {
		return false
	}
	if class == 0 && owner != nil && owner.initiated && owner.session != nil && !owner.session.Established() && len(f[4].B) == 16 {
		if m.probeOwners == nil {
			m.probeOwners = map[string]*directPeer{}
		}
		m.probeOwners[string(f[4].B)] = owner
	}
	usage.frames[class]++
	usage.bytes[class] += len(data)
	m.queued[peer] = usage
	m.queuedBytes[class] += len(data)
	notify(m.writeWake)
	notify(m.maintWake)
	return true
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
func (m *directManager) reserveRate(class, n int, now time.Time) bool {
	fps, bps, burst := 256.0, float64(4<<20), 256.0
	if class == 1 {
		fps, bps, burst = 512, 512<<10, 1024
	}
	b, ok := m.tokens[class].Take(transport.MonotonicMs(now), n, fps, bps, burst)
	m.tokens[class] = b
	return ok
}
func (m *directManager) releaseOutput(q *peerOutput) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releaseOutputLocked(q)
}
func (m *directManager) releaseOutputLocked(q *peerOutput) {
	u := m.queued[q.peer]
	u.frames[q.class]--
	u.bytes[q.class] -= len(q.data)
	m.queuedBytes[q.class] -= len(q.data)
	if u.frames == [2]int{} {
		delete(m.queued, q.peer)
	}
}
func (m *directManager) writeLoop() {
	for {
		m.mu.Lock()
		var q *peerOutput
		found := false
		anyPending := false
		expired := false
		path := m.path
		now := m.nowTime()
		var blockedClass [2]bool
		for i := range m.outgoing {
			if m.outgoing[i].Len() == 0 {
				continue
			}
			anyPending = true
			class := 0
			if i == 0 {
				class = 1
			}
			if blockedClass[class] {
				continue
			}
			cand, ok := m.outgoing[i].Pop(func(*peerOutput) bool { return true })
			if !ok {
				continue
			}
			if !now.Before(cand.until) {
				q = cand
				found = true
				expired = true
				break
			}
			if m.reserveRate(cand.class, len(cand.data), now) {
				q = cand
				found = true
				break
			}
			blockedClass[class] = true
			m.outgoing[i].Push(cand.peer, cand.peer, len(cand.data), cand)
		}
		m.mu.Unlock()
		if m.ctx.Err() != nil {
			return
		}
		if !anyPending {
			select {
			case <-m.ctx.Done():
				return
			case <-m.writeWake:
				continue
			}
		}
		if !found {
			timer := time.NewTimer(2 * time.Millisecond)
			select {
			case <-m.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		if !expired && path != nil && m.nowTime().Before(q.until) && q.out.Valid != nil && q.out.Valid() {
			// Optional signaling uses the shared main WebSocket's normal write
			// timeout; residence expiry only decides whether to drop before write.
			ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
			_ = path.Write(ctx, q.data)
			cancel()
		}
		m.releaseOutput(q)
	}
}
func (m *directManager) maintenance() {
	timer := time.NewTimer(directMaintActiveInterval)
	defer timer.Stop()
	var lastReconcile time.Time
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-timer.C:
		case <-m.maintWake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
		if m.ctx.Err() != nil {
			return
		}
		active := m.maintenanceTick(&lastReconcile)
		interval := directMaintIdleInterval
		if active {
			interval = directMaintActiveInterval
		}
		timer.Reset(interval)
	}
}

func (m *directManager) maintenanceTick(lastReconcile *time.Time) bool {
	m.maintTicks.Add(1)
	capabilities := m.capabilities.Load()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return false
	}
	nowTime := m.nowTime()
	now := uint64(nowTime.UnixMilli())
	for key, p := range m.sessions {
		select {
		case <-p.session.Done():
			if len(p.subscribed) > 0 || m.active[p.binding.Peer.ID] == p {
				m.tailersDirty = true
			}
			p.subscribed = nil
			p.clearWrites()
			for fid, owner := range m.probeOwners {
				if owner == p {
					delete(m.probeOwners, fid)
				}
			}
			if m.active[p.binding.Peer.ID] == p {
				delete(m.active, p.binding.Peer.ID)
			}
		default:
		}
		if now > p.session.RetainUntil() {
			select {
			case <-p.session.Done():
				if len(p.subscribed) > 0 || m.active[p.binding.Peer.ID] == p {
					m.tailersDirty = true
				}
				p.subscribed = nil
				p.clearWrites()
				delete(m.sessions, key)
				if m.active[p.binding.Peer.ID] == p {
					delete(m.active, p.binding.Peer.ID)
				}
			default:
			}
		}
	}
	if m.tailersDirty || ((len(m.tailers) > 0 || len(m.active) > 0) && (lastReconcile.IsZero() || nowTime.Sub(*lastReconcile) >= directTailerReconcileInterval)) {
		m.reconcileTailersLocked(nil)
		m.tailersDirty = false
		*lastReconcile = nowTime
	}
	for i := range m.outgoing {
		for {
			q, ok := m.outgoing[i].Pop(func(q *peerOutput) bool { return !nowTime.Before(q.until) })
			if !ok {
				break
			}
			m.releaseOutputLocked(q)
		}
	}
	for _, p := range m.active {
		if p != nil && p.session != nil && p.session.Established() && p.session.Active() {
			m.refreshPeerCapabilitiesLocked(p, capabilities, now, p.session.SendControl)
		}
	}
	pathGeneration := m.pathGeneration.Load()
	announce := m.path != nil && m.announced != pathGeneration
	active := m.hasActiveMaintenanceWorkLocked(announce)
	m.mu.Unlock()
	if !announce || m.d.security.directFresh.Load() == nil {
		return active
	}
	_, head, _ := m.d.security.endpoint.Snapshot()
	allScoped := true
	aborted := false
	for _, member := range head.Core.Members {
		if member.Kind != devicesec.Client {
			continue
		}
		binding, codec, peer, ok := m.scope(member.ID)
		if !ok {
			allScoped = false
			continue
		}
		m.mu.Lock()
		if m.closed || m.pathGeneration.Load() != pathGeneration || m.path == nil {
			aborted = true
			m.mu.Unlock()
			break
		}
		if m.active[member.ID] == nil && len(m.active) < 8 {
			connection := make([]byte, 16)
			_, _ = rand.Read(connection)
			m.createLocked(binding, codec, peer, connection, true, now, now+10000)
		} else if activePeer := m.active[member.ID]; activePeer != nil {
			activePeer.session.Discovered()
		}
		m.mu.Unlock()
	}
	m.mu.Lock()
	if !aborted && allScoped && m.pathGeneration.Load() == pathGeneration {
		m.announced = pathGeneration
	}
	active = m.hasActiveMaintenanceWorkLocked(m.path != nil && m.announced != m.pathGeneration.Load())
	m.mu.Unlock()
	return active
}

func (m *directManager) hasActiveMaintenanceWorkLocked(pendingAnnounce bool) bool {
	return len(m.sessions) > 0 ||
		len(m.active) > 0 ||
		len(m.tailers) > 0 ||
		m.outgoing[0].Len() > 0 ||
		m.outgoing[1].Len() > 0 ||
		m.outgoing[2].Len() > 0 ||
		m.tailersDirty ||
		pendingAnnounce
}

func (m *directManager) refreshPeerCapabilitiesLocked(p *directPeer, capabilities *pb.MachineCapabilities, now uint64, sendControl func(uint64, []byte) bool) {
	changed := capabilities != nil && !proto.Equal(p.lastCapabilities, capabilities)
	newAttempt := changed && !proto.Equal(p.lastCapAttempt, capabilities)
	if now < p.nextCapabilities && !newAttempt {
		return
	}
	var id [16]byte
	_, _ = rand.Read(id[:])
	var snapshot []byte
	if capabilities != nil {
		var err error
		snapshot, err = proto.Marshal(&pb.CapabilitySnapshot{CapabilityId: id[:], Capabilities: capabilities, ExpiresAtMs: int64(now + 60000)})
		if err != nil {
			p.nextCapabilities = now + 1000
			p.lastCapAttempt = proto.Clone(capabilities).(*pb.MachineCapabilities)
			return
		}
	}
	body := peerwire.PB(
		peerwire.B(1, id[:]),
		peerwire.U(2, 1), peerwire.U(2, 2), peerwire.U(2, 3), peerwire.U(2, 4), peerwire.U(2, 5), peerwire.U(2, 6), peerwire.U(2, 7), peerwire.U(2, 8), peerwire.U(2, 9), peerwire.U(2, 10), peerwire.U(2, 11), peerwire.U(2, 12), peerwire.U(2, 13), peerwire.U(2, 14), peerwire.U(2, 15),
		peerwire.U(3, 1), peerwire.U(3, 2), peerwire.U(3, 3), peerwire.U(3, 4), peerwire.U(3, 5), peerwire.U(3, 6), peerwire.U(3, 7), peerwire.U(3, 8), peerwire.U(3, 9),
		peerwire.U(4, now+60000), peerwire.U(5, 1), peerwire.U(6, 1<<20),
	)
	var cloned *pb.MachineCapabilities
	if capabilities != nil {
		cloned = proto.Clone(capabilities).(*pb.MachineCapabilities)
		p.lastCapAttempt = cloned
	}
	ok := sendControl(1, body)
	if ok && capabilities != nil {
		ok = sendControl(14, snapshot)
	}
	if ok {
		p.nextCapabilities = now + 55000
		if cloned != nil {
			p.lastCapabilities = cloned
		}
	} else {
		p.nextCapabilities = now + 1000
	}
}

// Only the fixed Offerer may create an offer. Once its first PC reserves the
// pair, both uses belong to that connection. The other role follows a verified
// Offer; concurrent bootstraps therefore cannot steal one PC use each.
func (m *directManager) choose(chosen *directPeer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || chosen.session == nil || !chosen.session.Active() || !chosen.processValid.Load() || m.sessions[string(chosen.connection)] != chosen {
		return
	}
	for _, p := range m.sessions {
		if p != chosen && p.binding.Peer.ID == chosen.binding.Peer.ID {
			p.subscribed = nil
			p.session.Retire()
		}
	}
	m.active[chosen.binding.Peer.ID] = chosen
	m.reconcileTailersLocked(nil)
	notify(m.maintWake)
	notify(m.capWake)
}

func (m *directManager) reconcileTailersLocked(initialAfter map[string]uint64) {
	if m.closed {
		return
	}
	wanted := map[string]struct{}{}
	for _, p := range m.active {
		if p == nil || p.session == nil || !p.session.Active() || !p.processValid.Load() || p.paths[0] == nil {
			continue
		}
		for sid := range p.subscribed {
			wanted[sid] = struct{}{}
		}
	}
	for sid, tr := range m.tailers {
		if _, ok := wanted[sid]; !ok {
			tr.cancel()
			delete(m.tailers, sid)
			m.invalidateSessionKeyCache(sid)
		}
	}
	for sid := range wanted {
		if _, ok := m.tailers[sid]; !ok {
			subCtx, subCancel := context.WithCancel(m.ctx)
			m.tailers[sid] = &directTailer{cancel: subCancel}
			startAfter, hasInitial := initialAfter[sid]
			start := m.startTail
			if start == nil {
				start = m.tailSession
			}
			m.workers.Go(func() { start(subCtx, sid, startAfter, hasInitial) })
		}
	}
}

func (m *directManager) invalidateSessionKeyCache(id string) {
	m.keyCacheMu.Lock()
	delete(m.keyCache, id)
	m.keyCacheMu.Unlock()
}

func (m *directManager) readSessionKey(id string) ([]byte, bool) {
	if m.d.endpoint == nil || m.d.endpoint.r == nil || m.d.endpoint.r.backend == nil {
		return nil, false
	}
	dir := m.d.endpoint.r.backend.SessionDir(id)
	if dir == "" {
		return nil, false
	}
	path := filepath.Join(dir, "relay.key")
	st, err := os.Stat(path)
	if err != nil || st.Size() != e2e.KeySize {
		m.invalidateSessionKeyCache(id)
		return nil, false
	}
	m.keyCacheMu.Lock()
	if cached, ok := m.keyCache[id]; ok &&
		cached.path == path &&
		cached.size == st.Size() &&
		cached.modTime.Equal(st.ModTime()) &&
		os.SameFile(cached.info, st) &&
		len(cached.key) == e2e.KeySize {
		key := cached.key
		m.keyCacheMu.Unlock()
		return key, true
	}
	m.keyCacheMu.Unlock()

	m.d.endpoint.r.keyMu.Lock()
	f, err := os.Open(path)
	if err != nil {
		m.d.endpoint.r.keyMu.Unlock()
		m.invalidateSessionKeyCache(id)
		return nil, false
	}
	fst, statErr := f.Stat()
	b, readErr := io.ReadAll(io.LimitReader(f, e2e.KeySize+1))
	_ = f.Close()
	m.d.endpoint.r.keyMu.Unlock()
	m.keyReads.Add(1)
	if statErr != nil || readErr != nil || len(b) != e2e.KeySize {
		m.invalidateSessionKeyCache(id)
		return nil, false
	}
	m.keyCacheMu.Lock()
	if m.keyCache == nil {
		m.keyCache = make(map[string]cachedSessionKey)
	} else if len(m.keyCache) >= directKeyCacheLimit {
		clear(m.keyCache)
	}
	m.keyCache[id] = cachedSessionKey{
		path:    path,
		info:    fst,
		modTime: fst.ModTime(),
		size:    fst.Size(),
		key:     b,
	}
	m.keyCacheMu.Unlock()
	return b, true
}

func (m *directManager) tailSession(ctx context.Context, sid string, after uint64, hasInitial bool) {
	if m.d.endpoint == nil || m.d.endpoint.r == nil || m.d.endpoint.r.backend == nil {
		return
	}
	backend := m.d.endpoint.r.backend
	if !hasInitial {
		for {
			info, err := backend.SessionInfo(sid)
			if err == nil {
				if info != nil {
					after = info.LastSeq
				}
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	for {
		if ctx.Err() != nil {
			return
		}
		key, hasKey := m.readSessionKey(sid)
		if !hasKey {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}
		var batch []*pb.Event
		nextAfter := after
		changed, err := backend.EachEvents(sid, after, func(e *pb.Event) error {
			if e.Seq > nextAfter {
				nextAfter = e.Seq
			}
			if len(batch) <= directEventMaxBatch {
				batch = append(batch, e)
			}
			return nil
		})
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}
		after = nextAfter
		if len(batch) > 0 && len(batch) <= directEventMaxBatch {
			for _, e := range batch {
				m.pushDirectEvent(ctx, key, sid, e, backend)
			}
		}
		if r := m.d.endpoint.r; r != nil && r.onDirectTail != nil {
			r.onDirectTail(sid, after)
		}
		if changed == nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		} else {
			select {
			case <-ctx.Done():
				return
			case <-changed:
			}
		}
	}
}

func (m *directManager) pushDirectEvent(ctx context.Context, key []byte, sid string, e *pb.Event, backend Backend) {
	if ctx.Err() != nil || e == nil {
		return
	}
	for _, ref := range agent.EventImages(e) {
		if ref.Sync == pb.ImageSync_IMAGE_SYNC_SYNCED {
			st := backend.Image(sid, ref.ImageId)
			if !st.Done && !st.Failed {
				return
			}
		}
	}
	fitted := eventview.Fit(withImageStatesWith(e, func(imageID string) ImageUpload {
		return backend.Image(sid, imageID)
	}))
	env, err := m.d.security.sealMessage(&pb.Header{
		Kind:      pb.PayloadKind_PAYLOAD_KIND_EVENT,
		MachineId: m.d.acct.DeviceID,
		SessionId: sid,
		Seq:       fitted.Seq,
		Sender:    m.d.acct.DeviceID,
	}, devicesec.Event, key, fitted)
	if err != nil {
		return
	}
	raw, err := proto.Marshal(env)
	if err != nil || len(raw) > direct.MaxSingleFragmentBytes {
		return
	}
	m.mu.Lock()
	var targets []*directPeer
	for _, p := range m.active {
		if p == nil || p.paths[0] == nil {
			continue
		}
		if _, ok := p.subscribed[sid]; ok {
			targets = append(targets, p)
		}
	}
	m.mu.Unlock()
	for _, p := range targets {
		if m.peerAuthorized(p) {
			p.enqueueLow(raw)
		}
	}
}

func (m *directManager) hasActivePeers() bool {
	m.mu.Lock()
	has := len(m.active) > 0
	m.mu.Unlock()
	return has
}

// Metadata reads are isolated from receipt expiry and membership refresh. A
// backend stalled in publication cannot delay either transport deadline.
func (m *directManager) capabilityLoop() {
	for {
		if !m.hasActivePeers() {
			select {
			case <-m.ctx.Done():
				return
			case <-m.capWake:
				continue
			}
		}
		if m.d.endpoint != nil && m.d.endpoint.r != nil && m.d.endpoint.r.backend != nil {
			meta := m.d.endpoint.r.backend.MachineMeta()
			if caps := meta.GetCapabilities(); caps != nil {
				prev := m.capabilities.Load()
				if !proto.Equal(prev, caps) {
					m.capabilities.Store(proto.Clone(caps).(*pb.MachineCapabilities))
					notify(m.maintWake)
				}
			}
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-m.ctx.Done():
			timer.Stop()
			return
		case <-m.capWake:
			timer.Stop()
		case <-timer.C:
		}
	}
}
