package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"
)

// Terminal streams: a client and a daemon each connect to /v1/term with the
// same stream ID and the server joins them. Frames are sealed; the server
// passes them along without storing them. A side that cannot keep up ends
// the stream, and the client reconnects for a fresh snapshot.
const (
	termFrameBytes = 512 << 10
	termJoinWait   = 20 * time.Second
	termWriteWait  = 10 * time.Second
)

type termEnd struct {
	conn    *websocket.Conn
	dev     *device
	machine string // for clients: the machine that must join
	joined  chan *termEnd
	ctx     context.Context
	cancel  context.CancelFunc
}

// A waiting side does not read until joined, so frames it is sent early
// stay in its connection's buffers.

type termHub struct {
	s               *Server
	mu              sync.Mutex
	waiting         map[string]*termEnd
	joinWait        time.Duration // test override; 0 uses termJoinWait
	testBeforeLeave func()        // test-only hook invoked just before leave()
}

func newTermHub(s *Server) *termHub { return &termHub{s: s, waiting: map[string]*termEnd{}} }

func (t *termHub) serve(w http.ResponseWriter, r *http.Request) {
	releaseHello, ok := t.s.acquireStreamHello(w)
	if !ok {
		return
	}
	defer releaseHello()
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: t.s.originPatterns()})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(maxStreamHelloBytes)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	hctx, hcancel := context.WithTimeout(ctx, 10*time.Second)
	typ, b, err := conn.Read(hctx)
	hcancel()
	hello := &pb.TermHello{}
	if err != nil || typ != websocket.MessageBinary || proto.Unmarshal(b, hello) != nil || len(hello.StreamId) < 16 {
		conn.Close(websocket.StatusPolicyViolation, "bad hello")
		return
	}
	ctx, dev, release, err := t.s.beginStream(ctx, hello.Token)
	releaseHello()
	if err != nil {
		conn.Close(websocket.StatusPolicyViolation, "authentication failed")
		return
	}
	defer release()
	conn.SetReadLimit(termFrameBytes)
	me := &termEnd{conn: conn, dev: dev, machine: hello.MachineId, joined: make(chan *termEnd, 1), ctx: ctx, cancel: cancel}
	if dev.kind == pb.DeviceKind_DEVICE_KIND_CLIENT && hello.MachineId == "" {
		conn.Close(websocket.StatusPolicyViolation, "no machine")
		return
	}

	// Streams are named by their account as well: a client cannot take the
	// place of another account's waiting side by guessing its stream ID.
	key := dev.account + "/" + hello.StreamId
	peer, err := t.join(key, me)
	if err != nil {
		conn.Close(websocket.StatusPolicyViolation, err.Error())
		return
	}
	if peer == nil {
		wait := t.joinWait
		if wait <= 0 {
			wait = termJoinWait
		}
		// Wait for the other side.
		timer := time.NewTimer(wait)
		select {
		case peer = <-me.joined:
			timer.Stop()
		case <-timer.C:
			if t.testBeforeLeave != nil {
				t.testBeforeLeave()
			}
			if !t.leave(key, me) {
				peer = <-me.joined
				peer.conn.Close(websocket.StatusNormalClosure, "the other side left")
				peer.cancel()
			}
			conn.Close(websocket.StatusTryAgainLater, "the other side did not join")
			return
		case <-ctx.Done():
			timer.Stop()
			if t.testBeforeLeave != nil {
				t.testBeforeLeave()
			}
			if !t.leave(key, me) {
				peer = <-me.joined
				peer.conn.Close(websocket.StatusNormalClosure, "the other side left")
				peer.cancel()
			}
			return
		}
	}
	slog.Info("terminal stream joined", "stream", hello.StreamId[:8])
	// Each side pumps what it reads to the other; either ending ends both.
	// Ping/Pong liveness probing starts alongside pump because coder/websocket's
	// Conn.Ping requires a concurrent Read loop to receive Pong frames (while
	// pre-join waiting is already bounded by termJoinWait).
	defer peer.cancel()
	var workers sync.WaitGroup
	workers.Add(1)
	go func() {
		defer workers.Done()
		t.probe(ctx, conn, cancel)
	}()
	defer func() {
		cancel()
		conn.CloseNow()
		workers.Wait()
	}()
	t.pump(me, peer)
}

// join pairs me with the side already waiting, or registers me as waiting
// and returns nil.
func (t *termHub) join(id string, me *termEnd) (*termEnd, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	other, ok := t.waiting[id]
	if !ok {
		t.waiting[id] = me
		return nil, nil
	}
	client, machine := me, other
	if me.dev.kind == pb.DeviceKind_DEVICE_KIND_MACHINE {
		client, machine = other, me
	}
	if client.dev.kind != pb.DeviceKind_DEVICE_KIND_CLIENT || machine.dev.kind != pb.DeviceKind_DEVICE_KIND_MACHINE || client.machine != machine.dev.id ||
		client.dev.account != machine.dev.account {
		return nil, errors.New("stream belongs to someone else")
	}
	delete(t.waiting, id)
	other.joined <- me
	return other, nil
}

// leave removes me from t.waiting if it has not been paired yet. It reports
// whether me was removed; false means join concurrently paired me and sent the
// peer on me.joined.
func (t *termHub) leave(id string, me *termEnd) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.waiting[id] == me {
		delete(t.waiting, id)
		return true
	}
	return false
}

// probe drops the terminal connection when a WebSocket Ping stays unanswered
// for PongTimeout, matching hub.probe.
func (t *termHub) probe(ctx context.Context, conn *websocket.Conn, cancel context.CancelFunc) {
	if t.s == nil || t.s.cfg.PingInterval <= 0 || t.s.cfg.PongTimeout <= 0 {
		return
	}
	timer := time.NewTimer(t.s.cfg.PingInterval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		pctx, pcancel := context.WithTimeout(ctx, t.s.cfg.PongTimeout)
		err := conn.Ping(pctx)
		pcancel()
		if err != nil {
			cancel()
			return
		}
		timer.Reset(t.s.cfg.PingInterval)
	}
}

// pump copies messages from me to peer until either side ends.
func (t *termHub) pump(me, peer *termEnd) {
	for {
		typ, b, err := me.conn.Read(me.ctx)
		if err != nil || typ != websocket.MessageBinary {
			peer.conn.Close(websocket.StatusNormalClosure, "the other side left")
			return
		}
		wctx, cancel := context.WithTimeout(peer.ctx, termWriteWait)
		err = peer.conn.Write(wctx, websocket.MessageBinary, b)
		cancel()
		if err != nil {
			me.conn.Close(websocket.StatusTryAgainLater, "the other side is too slow")
			return
		}
	}
}
