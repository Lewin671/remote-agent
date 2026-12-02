package relay

import (
	"context"
	"fmt"
	"testing"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
)

type snapEvictBackend struct {
	Backend
	dir    string
	status pb.SessionStatus
	events []*pb.Event
}

func (b *snapEvictBackend) SessionDir(string) string { return b.dir }
func (b *snapEvictBackend) SessionInfo(id string) (*pb.Session, error) {
	return &pb.Session{
		Id:      id,
		Agent:   pb.Agent_AGENT_CLAUDE,
		Title:   "test",
		LastSeq: uint64(len(b.events)),
		Status:  b.status,
	}, nil
}
func (b *snapEvictBackend) EachEvents(_ string, after uint64, fn func(*pb.Event) error) (<-chan struct{}, error) {
	for _, e := range b.events {
		if e.Seq > after {
			if err := fn(e); err != nil {
				return nil, err
			}
		}
	}
	return make(chan struct{}), nil
}
func (b *snapEvictBackend) EachEventsBackward(_ string, _ uint64, _ func(*pb.Event) error) error {
	return nil
}

type snapEvictMachine struct {
	remoteagentv1connect.MachineServiceClient
	snapshots []*pb.Envelope
	lastSeq   uint64
}

func (m *snapEvictMachine) PutSession(context.Context, *connect.Request[pb.PutSessionRequest]) (*connect.Response[pb.PutSessionResponse], error) {
	return connect.NewResponse(&pb.PutSessionResponse{}), nil
}
func (m *snapEvictMachine) UploadEvents(_ context.Context, req *connect.Request[pb.UploadEventsRequest]) (*connect.Response[pb.UploadEventsResponse], error) {
	if req.Msg.SessionSnapshot != nil {
		m.snapshots = append(m.snapshots, req.Msg.SessionSnapshot)
	}
	if n := len(req.Msg.Events); n > 0 {
		m.lastSeq = req.Msg.Events[n-1].Seq
	}
	return connect.NewResponse(&pb.UploadEventsResponse{LastSeq: m.lastSeq}), nil
}

func TestRelaySnapStatesEvictsExitedAndRebuildsOnResume(t *testing.T) {
	t.Setenv("REMOTE_AGENT_HOME", t.TempDir())
	b := &snapEvictBackend{
		dir:    t.TempDir(),
		status: pb.SessionStatus_SESSION_STATUS_EXITED,
	}
	for seq := uint64(1); seq <= snapshotMinSeq; seq++ {
		b.events = append(b.events, &pb.Event{
			Seq:       seq,
			SessionId: "s-exit",
			Kind:      &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Text: fmt.Sprintf("msg-%d", seq)}},
		})
	}
	m := &snapEvictMachine{}
	r := New(b)
	c := &conn{r: r, acct: &Account{DeviceID: "machine", Server: "https://example.test"}, machine: m}
	initializeTestSecurity(t, c)

	after, info, skipped, err := c.syncSession(context.Background(), "s-exit", nil, nil)
	if err != nil || skipped || info == nil || after != snapshotMinSeq {
		t.Fatalf("first sync failed: after=%d skipped=%v err=%v", after, skipped, err)
	}
	if len(m.snapshots) == 0 {
		t.Fatal("expected initial snapshot to be uploaded")
	}

	r.mu.Lock()
	_, stillCached := r.snapStates["s-exit"]
	r.mu.Unlock()
	if stillCached {
		t.Fatal("snapStates leaked exited session after final sync")
	}

	// Simulate the session resuming, producing another stride of events, and exiting again.
	// Snapshot state was evicted, so advanceSnapshotState must rebuild cleanly from local events.
	for seq := uint64(snapshotMinSeq + 1); seq <= snapshotMinSeq+snapshotEventStride; seq++ {
		b.events = append(b.events, &pb.Event{
			Seq:       seq,
			SessionId: "s-exit",
			Kind:      &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Text: fmt.Sprintf("msg-%d", seq)}},
		})
	}
	prevSnaps := len(m.snapshots)
	after2, _, skipped2, err := c.syncSession(context.Background(), "s-exit", &pb.SessionHead{LastSeq: snapshotMinSeq}, nil)
	if err != nil || skipped2 || after2 != snapshotMinSeq+snapshotEventStride {
		t.Fatalf("second sync failed: after=%d skipped=%v err=%v", after2, skipped2, err)
	}
	if len(m.snapshots) <= prevSnaps {
		t.Fatal("expected rebuilt snapshot after eviction and resume")
	}
	r.mu.Lock()
	_, stillCached = r.snapStates["s-exit"]
	r.mu.Unlock()
	if stillCached {
		t.Fatal("snapStates leaked exited session after second sync")
	}
}

func TestRelaySnapStatesLRUCap(t *testing.T) {
	b := &snapEvictBackend{dir: t.TempDir()}
	for seq := uint64(1); seq <= snapshotMinSeq; seq++ {
		b.events = append(b.events, &pb.Event{
			Seq:       seq,
			SessionId: "s-1",
			Kind:      &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Text: fmt.Sprintf("msg-%d", seq)}},
		})
	}
	r := New(b)
	r.maxSnapStates = 3

	s0 := r.snapshotState("s-0", pb.Agent_AGENT_CLAUDE)
	_ = r.snapshotState("s-1", pb.Agent_AGENT_CLAUDE)
	_ = r.snapshotState("s-2", pb.Agent_AGENT_CLAUDE)
	// Touch s-0 so s-1 becomes least recently used.
	if got := r.snapshotState("s-0", pb.Agent_AGENT_CLAUDE); got != s0 {
		t.Fatal("expected cached snapshot state for s-0")
	}
	// Adding s-3 must evict s-1, keeping {s-0, s-2, s-3}.
	_ = r.snapshotState("s-3", pb.Agent_AGENT_CLAUDE)

	r.mu.Lock()
	count := len(r.snapStates)
	_, has0 := r.snapStates["s-0"]
	_, has1 := r.snapStates["s-1"]
	_, has2 := r.snapStates["s-2"]
	_, has3 := r.snapStates["s-3"]
	r.mu.Unlock()

	if count != 3 || !has0 || has1 || !has2 || !has3 {
		t.Fatalf("unexpected LRU set: count=%d has0=%v has1=%v has2=%v has3=%v", count, has0, has1, has2, has3)
	}

	// Re-fetching evicted s-1 and advancing at snapshotMinSeq rebuilds cleanly from EachEvents.
	c := &conn{r: r, acct: &Account{DeviceID: "machine"}}
	initializeTestSecurity(t, c)
	st := r.snapshotState("s-1", pb.Agent_AGENT_CLAUDE)
	c.advanceSnapshotState("s-1", st, b.events[len(b.events)-1])
	if st.reducedThrough != snapshotMinSeq {
		t.Fatalf("expected rebuilt reducedThrough=%d, got %d", snapshotMinSeq, st.reducedThrough)
	}
	env, seq := c.maybeBuildSessionSnapshot(make([]byte, 32), "s-1", st, snapshotMinSeq)
	if env == nil || seq != snapshotMinSeq {
		t.Fatalf("expected valid snapshot after LRU eviction rebuild, got env=%v seq=%d", env != nil, seq)
	}
}
