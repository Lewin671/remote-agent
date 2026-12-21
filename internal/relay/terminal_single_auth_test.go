package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"sync"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"google.golang.org/protobuf/proto"
)

type stubSingleAuthTerminal struct {
	mu      sync.Mutex
	inputs  []string
	resizes [][2]int
	outCh   chan []byte
	sizeCh  chan struct{}
	doneCh  chan struct{}
}

func newStubSingleAuthTerminal() *stubSingleAuthTerminal {
	return &stubSingleAuthTerminal{
		outCh:  make(chan []byte),
		sizeCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}
}

func (s *stubSingleAuthTerminal) Snapshot() (*pb.TerminalSnapshot, error) {
	return &pb.TerminalSnapshot{}, nil
}
func (s *stubSingleAuthTerminal) History(*pb.TerminalHistoryRequest) (*pb.TerminalHistoryPage, error) {
	return &pb.TerminalHistoryPage{}, nil
}
func (s *stubSingleAuthTerminal) Output() <-chan []byte        { return s.outCh }
func (s *stubSingleAuthTerminal) SizeChanged() <-chan struct{} { return s.sizeCh }
func (s *stubSingleAuthTerminal) Done() <-chan struct{}        { return s.doneCh }
func (s *stubSingleAuthTerminal) Reason() string               { return "" }
func (s *stubSingleAuthTerminal) Close() error                 { return nil }
func (s *stubSingleAuthTerminal) Input(b []byte) error {
	s.mu.Lock()
	s.inputs = append(s.inputs, string(b))
	s.mu.Unlock()
	return nil
}
func (s *stubSingleAuthTerminal) Resize(cols, rows int, _ bool) error {
	s.mu.Lock()
	s.resizes = append(s.resizes, [2]int{cols, rows})
	s.mu.Unlock()
	return nil
}

func newSingleAuthTestPair(t testing.TB) (machineEp, clientEp *deviceauth.Endpoint, machineID, clientID string) {
	t.Helper()
	now := uint64(time.Now().UnixMilli())
	mkMember := func(kind devicesec.Kind) (devicesec.Member, ed25519.PrivateKey, []byte, []byte, []byte) {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		xPriv, xPub, err := deviceauth.NewXKey()
		if err != nil {
			t.Fatal(err)
		}
		mlkemSeed, mlkemPub, err := deviceauth.NewMLKEM768Key()
		if err != nil {
			t.Fatal(err)
		}
		m, err := devicesec.NewMemberPQ(pub, xPub, mlkemPub, kind)
		if err != nil {
			t.Fatal(err)
		}
		return m, priv, xPriv, mlkemSeed, mlkemPub
	}
	client, clientEd, clientX, clientMLKemSeed, clientMLKemPub := mkMember(devicesec.Client)
	machine, machineEd, machineX, machineMLKemSeed, machineMLKemPub := mkMember(devicesec.Machine)
	clientMLDSASeed, clientMLDSAPub, err := deviceauth.NewMLDSA65Key()
	if err != nil {
		t.Fatal(err)
	}
	_, recPQPub, err := deviceauth.NewMLDSA65Key()
	if err != nil {
		t.Fatal(err)
	}
	recPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var recA [32]byte
	copy(recA[:], recPub)

	secret1 := bytes.Repeat([]byte{0x11}, 32)
	secret2 := bytes.Repeat([]byte{0x22}, 32)
	genesis, err := deviceauth.BuildGenesisPQ("0123456789abcdef0123456789abcdef", devicesec.Digest("test/domain", []byte("term-single-auth")), client, clientMLKemPub, recA, recPQPub, secret1, clientEd, clientMLDSASeed, clientMLDSAPub, now-2000)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := genesis.Pin()
	if err != nil {
		t.Fatal(err)
	}
	mlkemPubs := map[string][]byte{client.ID: clientMLKemPub, machine.ID: machineMLKemPub}
	added, err := deviceauth.BuildPairStatePQ(genesis, machine, mlkemPubs, secret1, secret2, clientEd, clientMLDSASeed, now-1000)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := deviceauth.BuildLeasePQ(added, clientEd, clientMLDSASeed, now-500)
	if err != nil {
		t.Fatal(err)
	}
	states := []devicesec.State{genesis, added}
	proofs := []*devicesec.RecoveryStatement{nil, nil}
	machineEp, err = deviceauth.InitEndpointPQ("", pin, states, proofs, machine.ID, machineEd.Seed(), machineX, machineMLKemSeed, lease)
	if err != nil {
		t.Fatal(err)
	}
	clientEp, err = deviceauth.InitEndpointPQ("", pin, states, proofs, client.ID, clientEd.Seed(), clientX, clientMLKemSeed, lease)
	if err != nil {
		t.Fatal(err)
	}
	return machineEp, clientEp, machine.ID, client.ID
}

func TestTerminalProcessInboundUsesSingleAuthPath(t *testing.T) {
	machineEp, clientEp, machineID, clientID := newSingleAuthTestPair(t)
	defer machineEp.Close()
	defer clientEp.Close()

	const (
		sessionID = "sess-single-auth"
		streamID  = "stream-0123456789abcdef"
	)
	seed := bytes.Repeat([]byte{0x55}, 32)
	term := newStubSingleAuthTerminal()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hub := &terminalHub{
		registry:      linkcore.NewTerminalRegistry(termMaxActiveStreams, termMaxRetiredStreams),
		dedup:         linkcore.NewCipherDedup(),
		live:          map[string]*liveTerminal{},
		pendingDirect: map[string]pendingDirectAttach{},
		snapshots:     map[string]frozenStatusCache{},
		instance:      machineID,
	}
	sec := &securitySession{endpoint: machineEp}
	ep := &endpoint{
		acct:     &Account{DeviceID: machineID},
		security: sec,
	}
	lt := &liveTerminal{
		ep:        ep,
		hub:       hub,
		stream:    linkcore.NewTerminalStream(streamID, sessionID, clientID, machineID, uint64(time.Now().UnixMilli())),
		t:         term,
		key:       seed,
		sessionID: sessionID,
		streamID:  streamID,
		ownerPeer: clientID,
		ctx:       ctx,
		cancel:    cancel,
	}

	seal := func(seq uint64, purpose devicesec.Purpose, frame *pb.TerminalFrame, deadlineMs uint64) []byte {
		plain, err := proto.Marshal(frame)
		if err != nil {
			t.Fatal(err)
		}
		w, err := clientEp.Prepare(devicesec.Header{
			Kind:     uint32(purpose.Kind()),
			Purpose:  purpose,
			Machine:  machineID,
			Session:  sessionID,
			Request:  streamID,
			Seq:      seq,
			Deadline: deadlineMs,
		}, seed, plain)
		if err != nil {
			t.Fatal(err)
		}
		env, err := deviceauth.Envelope(w)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := proto.Marshal(env)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	nowMs := uint64(time.Now().UnixMilli())
	raw1 := seal(1, devicesec.TerminalInput, &pb.TerminalFrame{Kind: &pb.TerminalFrame_Input{Input: []byte("first")}}, nowMs+60_000)
	raw2 := seal(2, devicesec.TerminalInput, &pb.TerminalFrame{Kind: &pb.TerminalFrame_Input{Input: []byte("second")}}, nowMs+60_000)
	raw3 := seal(3, devicesec.TerminalResize, &pb.TerminalFrame{Kind: &pb.TerminalFrame_Resize{Resize: &pb.TerminalResize{Cols: 120, Rows: 40}}}, nowMs+60_000)

	// Send seq 2 out-of-order first: must buffer with Auth attached and RawEnvelope nil (zero re-auth on drain).
	if !lt.processInbound(raw2, false) {
		t.Fatal("processInbound(seq=2) returned false")
	}
	term.mu.Lock()
	if len(term.inputs) != 0 {
		term.mu.Unlock()
		t.Fatalf("out-of-order seq=2 executed early: %v", term.inputs)
	}
	term.mu.Unlock()

	// Send seq 1: must execute seq 1 AND immediately drain buffered seq 2 via acceptAndApplyAuthenticated.
	if !lt.processInbound(raw1, false) {
		t.Fatal("processInbound(seq=1) returned false")
	}
	// Send duplicate of seq 1: must be ACKed without re-executing.
	if !lt.processInbound(raw1, false) {
		t.Fatal("processInbound(dup seq=1) returned false")
	}
	// Send seq 3 resize: must apply resize via single-auth path.
	if !lt.processInbound(raw3, false) {
		t.Fatal("processInbound(seq=3 resize) returned false")
	}

	term.mu.Lock()
	defer term.mu.Unlock()
	if len(term.inputs) != 2 || term.inputs[0] != "first" || term.inputs[1] != "second" {
		t.Fatalf("inputs=%v, want [first second]", term.inputs)
	}
	if len(term.resizes) != 1 || term.resizes[0] != [2]int{120, 40} {
		t.Fatalf("resizes=%v, want [[120 40]]", term.resizes)
	}
	wm := lt.stream.CurrentInputWatermark()
	if wm.Processed != 3 || wm.InputSuccess != 2 || wm.FailedInputSeq != 0 {
		t.Fatalf("unexpected watermark: %+v", wm)
	}
}

func BenchmarkLiveTerminalProcessInbound(b *testing.B) {
	machineEp, clientEp, machineID, clientID := newSingleAuthTestPair(b)
	defer machineEp.Close()
	defer clientEp.Close()

	const (
		sessionID = "sess-bench-term"
		streamID  = "stream-0123456789abcdef"
	)
	seed := bytes.Repeat([]byte{0x66}, 32)
	term := newStubSingleAuthTerminal()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hub := &terminalHub{
		registry:      linkcore.NewTerminalRegistry(termMaxActiveStreams, termMaxRetiredStreams),
		dedup:         linkcore.NewCipherDedup(),
		live:          map[string]*liveTerminal{},
		pendingDirect: map[string]pendingDirectAttach{},
		snapshots:     map[string]frozenStatusCache{},
		instance:      machineID,
	}
	lt := &liveTerminal{
		ep:        &endpoint{acct: &Account{DeviceID: machineID}, security: &securitySession{endpoint: machineEp}},
		hub:       hub,
		stream:    linkcore.NewTerminalStream(streamID, sessionID, clientID, machineID, uint64(time.Now().UnixMilli())),
		t:         term,
		key:       seed,
		sessionID: sessionID,
		streamID:  streamID,
		ownerPeer: clientID,
		ctx:       ctx,
		cancel:    cancel,
	}

	nowMs := uint64(time.Now().UnixMilli())
	plain, _ := proto.Marshal(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Input{Input: []byte("a")}})
	// Pre-generate frames outside the timed loop.
	frames := make([][]byte, b.N)
	for i := range b.N {
		w, err := clientEp.Prepare(devicesec.Header{
			Kind:     uint32(devicesec.TerminalInput.Kind()),
			Purpose:  devicesec.TerminalInput,
			Machine:  machineID,
			Session:  sessionID,
			Request:  streamID,
			Seq:      uint64(i + 1),
			Deadline: nowMs + 600_000,
		}, seed, plain)
		if err != nil {
			b.Fatal(err)
		}
		env, _ := deviceauth.Envelope(w)
		frames[i], _ = proto.Marshal(env)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		if !lt.processInbound(frames[i], false) {
			b.Fatalf("processInbound failed at %d", i)
		}
	}
}
