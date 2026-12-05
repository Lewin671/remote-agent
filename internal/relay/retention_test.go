package relay

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
)

func TestRelaySessionSyncedConvergenceAndProtection(t *testing.T) {
	r := New(nil)
	info := &pb.Session{
		Id:      "s1",
		Agent:   pb.Agent_AGENT_CLAUDE,
		Title:   "original",
		Status:  pb.SessionStatus_SESSION_STATUS_EXITED,
		LastSeq: 5,
	}

	if r.SessionSynced(info) {
		t.Fatal("expected false before syncLoop begins")
	}

	r.syncTrack.beginLoop()
	if r.SessionSynced(info) {
		t.Fatal("expected false before session converges")
	}

	r.syncTrack.setRunning("s1")
	if r.SessionSynced(info) {
		t.Fatal("expected false while sync worker is running")
	}

	r.syncTrack.setSynced("s1", 5, syncMeta(info))
	if !r.SessionSynced(info) {
		t.Fatal("expected true once events and metadata converged")
	}

	newerEvent := &pb.Session{
		Id:      "s1",
		Agent:   pb.Agent_AGENT_CLAUDE,
		Title:   "original",
		Status:  pb.SessionStatus_SESSION_STATUS_EXITED,
		LastSeq: 6,
	}
	if r.SessionSynced(newerEvent) {
		t.Fatal("expected false when local LastSeq exceeds synced sequence")
	}

	renamed := &pb.Session{
		Id:      "s1",
		Agent:   pb.Agent_AGENT_CLAUDE,
		Title:   "renamed",
		Status:  pb.SessionStatus_SESSION_STATUS_EXITED,
		LastSeq: 5,
	}
	if r.SessionSynced(renamed) {
		t.Fatal("expected false when metadata changed after sync")
	}

	r.oweNotify("s1", []*pb.Event{{Seq: 5}})
	if r.SessionSynced(info) {
		t.Fatal("expected false while push notifications are owed")
	}
	r.takeOwedNotify("s1")
	if !r.SessionSynced(info) {
		t.Fatal("expected true after owed notifications clear")
	}

	r.syncTrack.setDirty("s1", true)
	if r.SessionSynced(info) {
		t.Fatal("expected false while session checkpoint is dirty")
	}
	r.syncTrack.setDirty("s1", false)
	r.syncTrack.setPublishDone(false)
	if !r.SessionSynced(info) {
		t.Fatal("expected true after checkpoint publication clears")
	}

	r.syncTrack.setPublishActive(true)
	if r.SessionSynced(info) {
		t.Fatal("expected false while checkpoint republish is running")
	}
	r.syncTrack.setPublishDone(false)

	r.syncTrack.setBlocked("s1")
	if r.SessionSynced(info) {
		t.Fatal("expected false for blocked session")
	}

	r.syncTrack.setSynced("s1", 5, syncMeta(info))
	r.syncTrack.endLoop()
	if r.SessionSynced(info) {
		t.Fatal("expected false after syncLoop ends")
	}
}

type retentionSyncBackend struct {
	Backend
	mu     sync.Mutex
	dir    string
	ids    []string
	events []*pb.Event
	title  string
}

func (b *retentionSyncBackend) MachineMeta() *pb.MachineMeta { return &pb.MachineMeta{Hostname: "host"} }
func (b *retentionSyncBackend) SessionDir(string) string     { return b.dir }
func (b *retentionSyncBackend) SessionIDs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, len(b.ids))
	copy(out, b.ids)
	return out
}
func (b *retentionSyncBackend) SessionInfo(id string) (*pb.Session, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return &pb.Session{
		Id:      id,
		Agent:   pb.Agent_AGENT_CLAUDE,
		Title:   b.title,
		Status:  pb.SessionStatus_SESSION_STATUS_EXITED,
		LastSeq: uint64(len(b.events)),
	}, nil
}
func (b *retentionSyncBackend) EachEvents(_ string, after uint64, fn func(*pb.Event) error) (<-chan struct{}, error) {
	b.mu.Lock()
	evs := append([]*pb.Event(nil), b.events...)
	b.mu.Unlock()
	for _, e := range evs {
		if e.Seq > after {
			if err := fn(e); err != nil {
				return nil, err
			}
		}
	}
	return make(chan struct{}), nil
}
func (b *retentionSyncBackend) EachEventsBackward(_ string, _ uint64, _ func(*pb.Event) error) error {
	return nil
}

type retentionSyncMachine struct {
	remoteagentv1connect.MachineServiceClient
	mu      sync.Mutex
	lastSeq uint64
}

func (m *retentionSyncMachine) ListSessionHeads(context.Context, *connect.Request[pb.ListSessionHeadsRequest]) (*connect.Response[pb.ListSessionHeadsResponse], error) {
	return connect.NewResponse(&pb.ListSessionHeadsResponse{}), nil
}
func (m *retentionSyncMachine) PutMachine(context.Context, *connect.Request[pb.PutMachineRequest]) (*connect.Response[pb.PutMachineResponse], error) {
	return connect.NewResponse(&pb.PutMachineResponse{}), nil
}
func (m *retentionSyncMachine) PutSession(context.Context, *connect.Request[pb.PutSessionRequest]) (*connect.Response[pb.PutSessionResponse], error) {
	return connect.NewResponse(&pb.PutSessionResponse{}), nil
}
func (m *retentionSyncMachine) UploadEvents(_ context.Context, req *connect.Request[pb.UploadEventsRequest]) (*connect.Response[pb.UploadEventsResponse], error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if n := len(req.Msg.Events); n > 0 {
		m.lastSeq = req.Msg.Events[n-1].Seq
	}
	return connect.NewResponse(&pb.UploadEventsResponse{LastSeq: m.lastSeq}), nil
}

func TestRelaySyncLoopTracksConvergenceAndForgetsPrunedSession(t *testing.T) {
	t.Setenv("REMOTE_AGENT_HOME", t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		b := &retentionSyncBackend{
			dir:   t.TempDir(),
			ids:   []string{"s-old"},
			title: "old",
			events: []*pb.Event{
				{Seq: 1, SessionId: "s-old", Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{Status: pb.SessionStatus_SESSION_STATUS_EXITED}}},
			},
		}
		r := New(b)
		r.syncInterval = 100 * time.Millisecond
		c := &conn{
			r:          r,
			acct:       &Account{DeviceID: "machine", Server: "https://example.test"},
			machine:    &retentionSyncMachine{},
			publishNow: make(chan struct{}),
		}
		initializeTestSecurity(t, c)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- c.syncLoop(ctx, b.MachineMeta())
		}()

		synctest.Wait()
		info1, _ := b.SessionInfo("s-old")
		if !r.SessionSynced(info1) {
			t.Fatal("expected initial convergence")
		}

		// Appending a new event immediately invalidates SessionSynced until uploaded.
		b.mu.Lock()
		b.events = append(b.events, &pb.Event{
			Seq:       2,
			SessionId: "s-old",
			Kind:      &pb.Event_ScheduledNotification{ScheduledNotification: &pb.ScheduledNotification{Title: "t", Text: "done"}},
		})
		b.mu.Unlock()
		info2, _ := b.SessionInfo("s-old")
		if r.SessionSynced(info2) {
			t.Fatal("expected SessionSynced=false before seq 2 uploads")
		}
		time.Sleep(r.syncInterval)
		synctest.Wait()
		if !r.SessionSynced(info2) {
			t.Fatal("expected seq 2 convergence")
		}

		// Removing the pruned session from backend drops relay bookkeeping.
		b.mu.Lock()
		b.ids = nil
		b.mu.Unlock()
		time.Sleep(r.syncInterval)
		synctest.Wait()
		r.mu.Lock()
		_, hasSent := r.sentMeta["s-old"]
		r.mu.Unlock()
		if hasSent || r.SessionSynced(info2) {
			t.Fatalf("expected pruned session bookkeeping cleared, hasSent=%v synced=%v", hasSent, r.SessionSynced(info2))
		}

		cancel()
		synctest.Wait()
		<-done
	})
}
