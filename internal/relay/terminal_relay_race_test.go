package relay

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/protocol"
	"github.com/Lewin671/remote-agent/internal/transport"
	"github.com/Lewin671/remote-agent/internal/transport/direct"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/peerwire"
	"google.golang.org/protobuf/proto"
)

// raceSpyPath is a deterministic transport.Path that fails loudly (both via
// atomic overlap detection and an intentionally unsynchronized slice mutated
// inside Write so -race catches any concurrent caller) if two goroutines ever
// invoke Write concurrently.
type raceSpyPath struct {
	inWrite         atomic.Int32
	concurrentWrite atomic.Bool
	unsyncedSeqs    []uint64 // mutated only inside Write without a lock to trigger -race on overlap

	mu       sync.Mutex
	seqs     []uint64
	parseErr error
	onWrite  func(seq uint64) error

	readEntered   chan struct{}
	readOnce      sync.Once
	readCanceled  chan struct{}
	cancelOnce    sync.Once
	allowReadExit chan struct{}
	readExited    atomic.Bool

	closedCh  chan struct{}
	closeOnce sync.Once
	writeCh   chan uint64
}

func newRaceSpyPath() *raceSpyPath {
	return &raceSpyPath{
		readEntered:  make(chan struct{}),
		readCanceled: make(chan struct{}),
		closedCh:     make(chan struct{}),
		writeCh:      make(chan uint64, 64),
	}
}

func (p *raceSpyPath) setOnWrite(fn func(seq uint64) error) {
	p.mu.Lock()
	p.onWrite = fn
	p.mu.Unlock()
}

func (p *raceSpyPath) Read(ctx context.Context) ([]byte, error) {
	p.readOnce.Do(func() { close(p.readEntered) })
	select {
	case <-ctx.Done():
	case <-p.closedCh:
	}
	p.cancelOnce.Do(func() { close(p.readCanceled) })
	if p.allowReadExit != nil {
		<-p.allowReadExit
	}
	p.readExited.Store(true)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, errors.New("spy path closed")
}

func (p *raceSpyPath) Write(ctx context.Context, raw []byte) error {
	if p.inWrite.Add(1) != 1 {
		p.concurrentWrite.Store(true)
	}
	defer p.inWrite.Add(-1)

	if ctx.Err() != nil {
		return ctx.Err()
	}
	select {
	case <-p.closedCh:
		return errors.New("spy path closed")
	default:
	}

	seq, err := parseSealedOutputSeq(raw)
	if err != nil {
		p.mu.Lock()
		if p.parseErr == nil {
			p.parseErr = err
		}
		p.mu.Unlock()
		return err
	}

	// Unsynchronized mutation: safe iff callers strictly serialize Write.
	p.unsyncedSeqs = append(p.unsyncedSeqs, seq)

	p.mu.Lock()
	fn := p.onWrite
	p.mu.Unlock()
	if fn != nil {
		if err := fn(seq); err != nil {
			return err
		}
	}

	p.mu.Lock()
	p.seqs = append(p.seqs, seq)
	p.mu.Unlock()
	select {
	case p.writeCh <- seq:
	default:
	}
	return nil
}

func (p *raceSpyPath) Close() {
	p.closeOnce.Do(func() { close(p.closedCh) })
}

func (p *raceSpyPath) Finish() {
	if p.inWrite.Add(1) != 1 {
		p.concurrentWrite.Store(true)
	}
	defer p.inWrite.Add(-1)
	p.Close()
}

func (p *raceSpyPath) writtenSeqs() []uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.seqs)
}

func parseSealedOutputSeq(raw []byte) (uint64, error) {
	env := &pb.Envelope{}
	if err := proto.Unmarshal(raw, env); err != nil {
		return 0, err
	}
	wire, err := deviceauth.FromEnvelope(env)
	if err != nil {
		return 0, err
	}
	h, err := devicesec.ParseHeader(wire.Header)
	if err != nil {
		return 0, err
	}
	return h.Seq, nil
}

type raceFakeTerminal struct {
	outCh     chan []byte
	sizeCh    chan struct{}
	doneCh    chan struct{}
	closedCh  chan struct{}
	closeOnce sync.Once
}

func newRaceFakeTerminal() *raceFakeTerminal {
	return &raceFakeTerminal{
		outCh:    make(chan []byte, 32),
		sizeCh:   make(chan struct{}, 1),
		doneCh:   make(chan struct{}),
		closedCh: make(chan struct{}),
	}
}

func (f *raceFakeTerminal) Snapshot() (*pb.TerminalSnapshot, error) {
	return &pb.TerminalSnapshot{Cols: 80, Rows: 24}, nil
}
func (f *raceFakeTerminal) History(*pb.TerminalHistoryRequest) (*pb.TerminalHistoryPage, error) {
	return &pb.TerminalHistoryPage{RequestId: "h1"}, nil
}
func (f *raceFakeTerminal) Output() <-chan []byte        { return f.outCh }
func (f *raceFakeTerminal) SizeChanged() <-chan struct{} { return f.sizeCh }
func (f *raceFakeTerminal) Done() <-chan struct{}        { return f.doneCh }
func (f *raceFakeTerminal) Reason() string               { return "closed" }
func (f *raceFakeTerminal) Input([]byte) error           { return nil }
func (f *raceFakeTerminal) Resize(int, int, bool) error  { return nil }
func (f *raceFakeTerminal) Close() error {
	f.closeOnce.Do(func() {
		close(f.doneCh)
		close(f.closedCh)
	})
	return nil
}

type raceTermBackend struct {
	Backend
	next func() Terminal
}

func (b *raceTermBackend) OpenTerminal(string) (Terminal, error) {
	return b.next(), nil
}

func (b *raceTermBackend) MachineMeta() *pb.MachineMeta { return nil }

type termRaceFixture struct {
	c        *conn
	d        *dispatcher
	m        *directManager
	nowMs    *atomic.Uint64
	peerID   string
	peer     *directPeer
	session  string
	streamID string
	term     *raceFakeTerminal
	initPath *raceSpyPath
	lt       *liveTerminal

	routeMu sync.Mutex
	routes  map[string]transport.Path
}

func newTermRaceFixture(t *testing.T, streamID string) *termRaceFixture {
	t.Helper()
	t.Setenv("REMOTE_AGENT_HOME", t.TempDir())
	c := &conn{}
	keys := initializeTestSecurityKeys(t, c)
	nowMs := &atomic.Uint64{}
	nowMs.Store(uint64(time.Now().UnixMilli()))
	c.security.clock = nowMs.Load

	_, head, selfID := c.security.endpoint.Snapshot()
	hash, err := head.Hash()
	if err != nil {
		t.Fatal(err)
	}
	c.security.directFresh.Store(&directFreshness{
		head:       hash,
		until:      nowMs.Load() + 20_000,
		leaseUntil: c.security.endpoint.LeaseExpiration(),
	})

	term := newRaceFakeTerminal()
	ctx, cancel := context.WithCancel(context.Background())
	link := transport.NewLink(ctx)
	c.acct.Security = &SecurityConfig{XPrivate: keys.x, MLKemSeed: keys.mlkemSeed}
	c.r = &Relay{
		backend:        &raceTermBackend{next: func() Terminal { return term }},
		directLoopback: true,
		directClock:    func() time.Time { return time.UnixMilli(int64(nowMs.Load())) },
	}
	sessKey := bytes.Repeat([]byte{0x42}, 32)
	ep := &endpoint{
		r:          c.r,
		acct:       c.acct,
		security:   c.security,
		lifetime:   link.Context(),
		link:       link,
		sessionKey: func(string, bool) ([]byte, error) { return sessKey, nil },
	}
	ep.admissionOwner()
	d := &dispatcher{ctx: ctx, cancel: cancel, link: link, endpoint: ep, security: c.security, acct: c.acct}

	pin, _, _ := c.security.endpoint.Snapshot()
	psk, err := c.security.endpoint.PeerPSK()
	if err != nil {
		t.Fatal(err)
	}
	codec, err := peerwire.NewCodec(pin.Account, pin.Domain, hash, head.Core.Epoch, protocol.PeerVersion, psk)
	if err != nil {
		t.Fatal(err)
	}
	selfBox, err := ecdh.X25519().NewPrivateKey(keys.x)
	if err != nil {
		t.Fatal(err)
	}
	self, _ := head.Core.Member(selfID)
	peerMem, _ := head.Core.Member(head.Core.AuthorityID)
	peerBox, err := ecdh.X25519().NewPublicKey(peerMem.XPublic[:])
	if err != nil {
		t.Fatal(err)
	}
	selfIdent := &direct.Identity{
		ID:       []byte(self.ID),
		Role:     2,
		Sign:     ed25519.NewKeyFromSeed(c.acct.DeviceSeed),
		Box:      selfBox,
		Instance: bytes.Repeat([]byte{0x11}, 16),
		Boot:     bytes.Repeat([]byte{0x22}, 32),
	}
	peerPub := peerwire.Public{
		ID:   []byte(peerMem.ID),
		Role: 1,
		Sign: peerMem.EdPublic[:],
		Box:  peerBox.Bytes(),
	}
	connID := make([]byte, 16)
	_, _ = rand.Read(connID)
	sess, err := direct.NewSession(ctx, direct.SessionConfig{
		Self:         selfIdent,
		Peer:         peerPub,
		Codec:        codec,
		Connection:   connID,
		Deadline:     nowMs.Load() + 9_000,
		Pool:         direct.NewPool(4),
		Allow:        func() bool { return true },
		LoopbackOnly: true,
		Now:          func() time.Time { return time.UnixMilli(int64(nowMs.Load())) },
		Send:         func(direct.Outbound) bool { return true },
	}, false)
	if err != nil {
		t.Fatal(err)
	}

	binding := deviceauth.PeerBinding{Self: self, Peer: peerMem, Head: hash}
	dp := &directPeer{
		binding:   binding,
		session:   sess,
		writeWake: make(chan struct{}, 1),
	}
	dp.paths[0] = &direct.Path{}
	dp.processValid.Store(true)
	dp.peerTerminalDirect.Store(true)

	policy, err := openDirectPolicy(t.TempDir() + "/policy.json")
	if err != nil {
		t.Fatal(err)
	}
	m := &directManager{
		ctx:    ctx,
		d:      d,
		policy: policy,
		active: map[string]*directPeer{peerMem.ID: dp},
	}
	if !m.peerAuthorized(dp) {
		t.Fatalf("peerAuthorized=false: active=%v allowed=%v checkPeer=%v",
			dp.session.Active(), m.peerAllowed(dp),
			d.security.endpoint.CheckPeer(dp.binding.Self, dp.binding.Peer, dp.binding.Head, d.security.now()))
	}
	ep.direct.Store(m)
	t.Cleanup(func() {
		sess.Close()
		sess.Wait()
		ep.admission.close()
		link.Close()
		cancel()
	})

	initPath := newRaceSpyPath()
	fx := &termRaceFixture{
		c:        c,
		d:        d,
		m:        m,
		nowMs:    nowMs,
		peerID:   peerMem.ID,
		peer:     dp,
		session:  "race-terminal-session-01",
		streamID: streamID,
		term:     term,
		initPath: initPath,
		routes:   map[string]transport.Path{streamID: initPath},
	}

	detachRouter := d.link.Router.Attach(func(ctx context.Context, route transport.StreamRoute) (transport.Path, error) {
		fx.routeMu.Lock()
		p := fx.routes[route.ID]
		fx.routeMu.Unlock()
		if p == nil {
			return nil, fmt.Errorf("unexpected stream route %q", route.ID)
		}
		return p, nil
	})
	t.Cleanup(detachRouter)

	originCtx := agent.WithOrigin(ctx, &pb.Origin{
		Kind:     pb.OriginKind_ORIGIN_KIND_CLIENT,
		DeviceId: peerMem.ID,
	})
	if err := ep.openTerminal(originCtx, fx.session, streamID); err != nil {
		t.Fatalf("openTerminal: %v", err)
	}
	fx.lt = ep.terminalHubOwner().getLive(streamID)
	if fx.lt == nil {
		t.Fatal("liveTerminal not registered")
	}

	// Wait for initial snapshot (seq=1) to be written on initPath and reader started.
	select {
	case seq := <-initPath.writeCh:
		if seq != 1 {
			t.Fatalf("expected initial snapshot seq=1, got %d", seq)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial snapshot on initPath")
	}
	select {
	case <-initPath.readEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial readRelayLeg to start")
	}

	// Attach direct leg so stream is Phase 3 eligible.
	fx.attachDirect(t, "d:00000000000001", 1)
	return fx
}

func (fx *termRaceFixture) registerRoute(legRaw []byte, p transport.Path) {
	fx.routeMu.Lock()
	fx.routes[hex.EncodeToString(legRaw)] = p
	fx.routeMu.Unlock()
}

func (fx *termRaceFixture) attachDirect(t *testing.T, legID string, gen uint64) {
	t.Helper()
	payload := linkcore.EncodeAttachPath(linkcore.AttachPathMsg{
		Stream:         fx.streamID,
		Session:        fx.session,
		Sender:         fx.peerID,
		LegID:          legID,
		PathGeneration: gen,
	})
	typ, _ := fx.d.endpoint.handleDirectTerminalControl(fx.m, fx.peer, peerwire.Opened{
		Type:    linkcore.ControlAttachPath,
		Payload: payload,
	}, fx.nowMs.Load())
	if typ != 4 {
		t.Fatalf("attachDirect returned typ=%d want 4", typ)
	}
}

func (fx *termRaceFixture) attachRelay(legRaw []byte, gen, clientRendered uint64) uint64 {
	payload := linkcore.EncodeAttachPath(linkcore.AttachPathMsg{
		Stream:         fx.streamID,
		Session:        fx.session,
		Sender:         fx.peerID,
		LegID:          string(legRaw),
		PathGeneration: gen,
		State: linkcore.TermFlowState{
			ToClient: linkcore.TermWatermark{Processed: clientRendered},
		},
	})
	typ, _ := fx.d.endpoint.handleDirectTerminalControl(fx.m, fx.peer, peerwire.Opened{
		Type:    linkcore.ControlAttachPath,
		Payload: payload,
	}, fx.nowMs.Load())
	return typ
}

func waitForCondition(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

// TestTerminalAttachPathReplayStrictlyOrderedBeforeConcurrentSendOutput verifies:
//  1. ControlAttachPath flushes all replayFrames[clientRendered+1..replayTo] onto
//     newPath before any concurrent sendOutput with seq > replayTo writes to newPath.
//  2. No two goroutines ever invoke newPath.Write concurrently (checked both via
//     atomic overlap counter and -race on an unsynchronized slice inside Write).
//  3. No duplicate frames are written when sendOutput races with AttachPath replay.
func TestTerminalAttachPathReplayStrictlyOrderedBeforeConcurrentSendOutput(t *testing.T) {
	fx := newTermRaceFixture(t, "a1000000000000000000000000000001")
	defer fx.lt.cancel()

	// Emit seqs 2, 3, 4 as direct-only (incompressible >4 KiB so ShouldMirrorOutput is false).
	big := make([]byte, 8*1024)
	_, _ = rand.Read(big)
	for i := 2; i <= 4; i++ {
		if err := fx.lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Output{Output: big}}); err != nil {
			t.Fatalf("sendOutput seq=%d: %v", i, err)
		}
	}
	if got := fx.initPath.writtenSeqs(); !slices.Equal(got, []uint64{1}) {
		t.Fatalf("expected only snapshot seq=1 on initPath before attach, got %v", got)
	}

	newPath := newRaceSpyPath()
	replayStarted := make(chan struct{})
	releaseReplay := make(chan struct{})
	var startOnce sync.Once
	newPath.setOnWrite(func(seq uint64) error {
		if seq == 2 {
			startOnce.Do(func() { close(replayStarted) })
			<-releaseReplay
		}
		return nil
	})
	leg2Raw := bytes.Repeat([]byte{0x22}, 16)
	fx.registerRoute(leg2Raw, newPath)

	// Trigger ControlAttachPath(gen=2, clientRendered=1) -> must replay [2, 3, 4].
	if typ := fx.attachRelay(leg2Raw, 2, 1); typ != 4 {
		t.Fatalf("attachRelay returned typ=%d want 4", typ)
	}

	select {
	case <-replayStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ControlAttachPath to start writing replay seq=2")
	}

	// While AttachPath is paused mid-replay on seq=2, fire concurrent live sendOutput calls
	// for seq=5, 6, 7 (small frames so ShouldMirrorOutput is true and they MUST write to relay).
	var sendWG sync.WaitGroup
	sendErrs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		msg := []byte(fmt.Sprintf("live-%d", i))
		sendWG.Add(1)
		go func() {
			defer sendWG.Done()
			sendErrs <- fx.lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Output{Output: msg}})
		}()
	}

	// Wait until at least one concurrent sendOutput has recorded outSeq >= 5 and is blocked on relayWriteMu.
	waitForCondition(t, "concurrent sendOutput to record seq >= 5", func() bool {
		fx.lt.mu.Lock()
		defer fx.lt.mu.Unlock()
		return fx.lt.outSeq >= 5
	})

	// No frame with seq > 4 may have been written to newPath before replay finishes!
	if got := newPath.writtenSeqs(); len(got) != 0 {
		t.Fatalf("unexpected writes completed on newPath before replay seq=2 unblocked: %v", got)
	}

	// Unblock replay and wait for all live writes to complete.
	close(releaseReplay)
	sendWG.Wait()
	close(sendErrs)
	for err := range sendErrs {
		if err != nil {
			t.Fatalf("concurrent sendOutput failed: %v", err)
		}
	}

	waitForCondition(t, "newPath to receive all 6 frames [2..7]", func() bool {
		return len(newPath.writtenSeqs()) >= 6
	})

	if newPath.concurrentWrite.Load() {
		t.Fatal("detected concurrent Write calls on newPath")
	}
	want := []uint64{2, 3, 4, 5, 6, 7}
	got := newPath.writtenSeqs()
	if !slices.Equal(got, want) {
		t.Fatalf("newPath seq order mismatch: got %v, want %v", got, want)
	}
}

// TestTerminalDirectCloseFallbackReplaySerializedWithSendOutput verifies that
// onDirectPeerPathClosed fallback replay writes are strictly serialized with
// concurrent sendOutput (no concurrent Write under -race, strict monotonic seq
// ordering, and zero duplicate writes regardless of lock acquisition order).
func TestTerminalDirectCloseFallbackReplaySerializedWithSendOutput(t *testing.T) {
	t.Run("replay_in_flight_serializes_concurrent_sendOutput", func(t *testing.T) {
		fx := newTermRaceFixture(t, "b2000000000000000000000000000001")
		defer fx.lt.cancel()

		// Produce direct-only frames seq=2, 3, 4 (incompressible >4 KiB, never written to initPath).
		big := make([]byte, 8*1024)
		_, _ = rand.Read(big)
		for i := 2; i <= 4; i++ {
			if err := fx.lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Output{Output: big}}); err != nil {
				t.Fatalf("sendOutput seq=%d: %v", i, err)
			}
		}
		if got := fx.initPath.writtenSeqs(); !slices.Equal(got, []uint64{1}) {
			t.Fatalf("expected only snapshot seq=1 on initPath before direct drop, got %v", got)
		}

		// Pause fallback replay inside Write(seq=2).
		replayStarted := make(chan struct{})
		releaseReplay := make(chan struct{})
		var startOnce sync.Once
		fx.initPath.setOnWrite(func(seq uint64) error {
			if seq == 2 {
				startOnce.Do(func() { close(replayStarted) })
				<-releaseReplay
			}
			return nil
		})

		// Simulate direct peer disconnect.
		fx.m.mu.Lock()
		delete(fx.m.active, fx.peerID)
		fx.m.mu.Unlock()
		fx.d.endpoint.onDirectPeerPathClosed(fx.peerID)

		select {
		case <-replayStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for fallback replay seq=2")
		}

		// Fire concurrent sendOutput calls (seq=5, 6, 7) while fallback replay is active.
		var sendWG sync.WaitGroup
		sendErrs := make(chan error, 3)
		for i := 0; i < 3; i++ {
			msg := []byte(fmt.Sprintf("post-drop-%d", i))
			sendWG.Add(1)
			go func() {
				defer sendWG.Done()
				sendErrs <- fx.lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Output{Output: msg}})
			}()
		}

		waitForCondition(t, "sendOutput to record seq >= 5 during fallback replay", func() bool {
			fx.lt.mu.Lock()
			defer fx.lt.mu.Unlock()
			return fx.lt.outSeq >= 5
		})
		if got := fx.initPath.writtenSeqs(); !slices.Equal(got, []uint64{1}) {
			t.Fatalf("live sendOutput bypassed in-flight fallback replay: %v", got)
		}

		close(releaseReplay)
		sendWG.Wait()
		close(sendErrs)
		for err := range sendErrs {
			if err != nil {
				t.Fatalf("sendOutput after direct drop failed: %v", err)
			}
		}

		waitForCondition(t, "initPath to receive all frames [1..7]", func() bool {
			return len(fx.initPath.writtenSeqs()) >= 7
		})

		if fx.initPath.concurrentWrite.Load() {
			t.Fatal("detected concurrent Write calls on initPath during fallback replay")
		}
		want := []uint64{1, 2, 3, 4, 5, 6, 7}
		if got := fx.initPath.writtenSeqs(); !slices.Equal(got, want) {
			t.Fatalf("initPath seq order mismatch: got %v, want %v", got, want)
		}
	})

	t.Run("sendOutput_wins_lock_before_fallback_worker_no_reorder_or_dup", func(t *testing.T) {
		fx := newTermRaceFixture(t, "b2000000000000000000000000000002")
		defer fx.lt.cancel()

		big := make([]byte, 8*1024)
		_, _ = rand.Read(big)
		for i := 2; i <= 4; i++ {
			if err := fx.lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Output{Output: big}}); err != nil {
				t.Fatalf("sendOutput seq=%d: %v", i, err)
			}
		}
		if got := fx.initPath.writtenSeqs(); !slices.Equal(got, []uint64{1}) {
			t.Fatalf("expected only snapshot seq=1 on initPath before direct drop, got %v", got)
		}

		// Hold relayWriteMu so flushFallbackReplay cannot run before sendOutput contends.
		fx.lt.relayWriteMu.Lock()
		fx.m.mu.Lock()
		delete(fx.m.active, fx.peerID)
		fx.m.mu.Unlock()
		fx.d.endpoint.onDirectPeerPathClosed(fx.peerID)

		// Start sendOutput(5) while relayWriteMu is still held.
		done5 := make(chan error, 1)
		go func() {
			done5 <- fx.lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Output{Output: []byte("five")}})
		}()
		waitForCondition(t, "sendOutput(5) to record outSeq=5", func() bool {
			fx.lt.mu.Lock()
			defer fx.lt.mu.Unlock()
			return fx.lt.outSeq == 5
		})

		// Release relayWriteMu so sendOutput(5) and flushFallbackReplay race for it.
		fx.lt.relayWriteMu.Unlock()

		if err := <-done5; err != nil {
			t.Fatalf("sendOutput(5): %v", err)
		}
		if err := fx.lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Output{Output: []byte("six")}}); err != nil {
			t.Fatalf("sendOutput(6): %v", err)
		}

		waitForCondition(t, "initPath to receive [1..6]", func() bool {
			return len(fx.initPath.writtenSeqs()) >= 6
		})

		if fx.initPath.concurrentWrite.Load() {
			t.Fatal("detected concurrent Write calls on initPath")
		}
		want := []uint64{1, 2, 3, 4, 5, 6}
		if got := fx.initPath.writtenSeqs(); !slices.Equal(got, want) {
			t.Fatalf("initPath seq order mismatch: got %v, want %v", got, want)
		}
	})
}

// TestTerminalShutdownWaitsForReplacementReadRelayLeg verifies that replacement
// readRelayLeg goroutines started by ControlAttachPath are tracked by lt.workers
// and joined before serve() finishes shutdown (and that concurrent AttachPath vs
// shutdown never races WaitGroup.Add with WaitGroup.Wait).
func TestTerminalShutdownWaitsForReplacementReadRelayLeg(t *testing.T) {
	t.Run("shutdown_joins_replacement_reader", func(t *testing.T) {
		fx := newTermRaceFixture(t, "c3000000000000000000000000000001")

		replPath := newRaceSpyPath()
		replPath.allowReadExit = make(chan struct{})
		leg2Raw := bytes.Repeat([]byte{0x33}, 16)
		fx.registerRoute(leg2Raw, replPath)

		if typ := fx.attachRelay(leg2Raw, 2, 1); typ != 4 {
			t.Fatalf("attachRelay returned typ=%d want 4", typ)
		}

		// Wait for replacement readRelayLeg to enter replPath.Read.
		select {
		case <-replPath.readEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for replacement readRelayLeg to start")
		}

		// Trigger terminal shutdown; serve() cancels legCtx and closes replPath,
		// then must wait inside lt.workers.Wait() until replacement readRelayLeg exits
		// before calling lt.t.Close().
		fx.lt.cancel()

		select {
		case <-replPath.readCanceled:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for replacement readRelayLeg to observe shutdown cancel")
		}

		// While allowReadExit is blocked, serve() must NOT have called lt.t.Close() yet.
		select {
		case <-fx.term.closedCh:
			t.Fatal("serve() completed shutdown before replacement readRelayLeg exited")
		case <-time.After(50 * time.Millisecond):
		}

		// Let replacement readRelayLeg exit; serve() must then finish cleanly.
		close(replPath.allowReadExit)
		select {
		case <-fx.term.closedCh:
		case <-time.After(3 * time.Second):
			t.Fatal("serve() did not finish after replacement readRelayLeg exited")
		}
		if !replPath.readExited.Load() {
			t.Fatal("expected replacement readRelayLeg to have exited before serve() returned")
		}
	})

	t.Run("concurrent_attach_vs_shutdown_no_waitgroup_race", func(t *testing.T) {
		for i := range 20 {
			streamID := fmt.Sprintf("c4%030x", i+1)
			fx := newTermRaceFixture(t, streamID)

			replPath := newRaceSpyPath()
			leg2Raw := bytes.Repeat([]byte{byte(0x40 + i)}, 16)
			fx.registerRoute(leg2Raw, replPath)

			start := make(chan struct{})
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				_ = fx.attachRelay(leg2Raw, 2, 1)
			}()
			go func() {
				defer wg.Done()
				<-start
				fx.lt.cancel()
			}()
			close(start)
			wg.Wait()

			select {
			case <-fx.term.closedCh:
			case <-time.After(3 * time.Second):
				t.Fatalf("iter %d: serve() did not finish shutdown", i)
			}
			fx.d.link.DrainCalls()
		}
	})
}
