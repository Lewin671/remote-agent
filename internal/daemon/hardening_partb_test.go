package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/daemon/settings"
	"github.com/Lewin671/remote-agent/internal/usagestats"
	"github.com/Lewin671/remote-agent/shared/outcome"
)

func TestPrunedSessionRejectsConcurrentOperationsAndClosesWatch(t *testing.T) {
	h := newHarness(t, Config{})
	h.d.mu.Lock()
	h.d.sessions[h.s.meta.ID] = h.s
	h.d.mu.Unlock()
	now := time.Now().UTC()
	h.s.mu.Lock()
	h.s.meta.Exited = true
	h.s.meta.CreatedAt = now.Add(-60 * 24 * time.Hour)
	h.s.status = pb.SessionStatus_SESSION_STATUS_EXITED
	h.s.lastEventAt = now.Add(-60 * 24 * time.Hour)
	h.s.mu.Unlock()

	detached, id, _ := h.d.tryDetachPrunedSession(h.s, now, 30*24*time.Hour, false, nil)
	if !detached || id != h.s.meta.ID {
		t.Fatalf("tryDetachPrunedSession = (%v, %q), want true", detached, id)
	}

	if _, err := h.s.enqueueInput("hi", "req-pruned-1", nil, nil, originLocal, pb.SendMode_SEND_MODE_STEER, nil, nil); !errors.Is(err, errNotFound) || !outcome.IsFinalError(err) {
		t.Fatalf("enqueueInput on pruned session = %v, want final errNotFound", err)
	}
	if err := h.s.renameUsing("renamed", func(*meta, string) error {
		t.Fatal("renameUsing must not save on pruned session")
		return nil
	}); !errors.Is(err, errNotFound) || !outcome.IsFinalError(err) {
		t.Fatalf("renameUsing on pruned session = %v, want final errNotFound", err)
	}
	h.s.lifecycleMu.Lock()
	_, err := h.d.resumeSessionLifetimeLocked(context.Background(), h.s, originLocal, false)
	h.s.lifecycleMu.Unlock()
	if !errors.Is(err, errNotFound) || !outcome.IsFinalError(err) {
		t.Fatalf("resumeSessionLifetimeLocked on pruned session = %v, want final errNotFound", err)
	}
	// WatchEvents on a session pruned mid-watch must return CodeNotFound.
	h2 := newHarness(t, Config{})
	if err := h2.s.emit(&pb.Event{Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{Status: pb.SessionStatus_SESSION_STATUS_EXITED}}}); err != nil {
		t.Fatal(err)
	}
	h2.d.mu.Lock()
	h2.d.sessions[h2.s.meta.ID] = h2.s
	h2.d.mu.Unlock()
	h2.s.mu.Lock()
	h2.s.meta.Exited = true
	h2.s.meta.CreatedAt = now.Add(-60 * 24 * time.Hour)
	h2.s.status = pb.SessionStatus_SESSION_STATUS_EXITED
	h2.s.ordering.endedAt = nil
	h2.s.lastEventAt = now.Add(-60 * 24 * time.Hour)
	h2.s.mu.Unlock()

	mux := http.NewServeMux()
	path, hdl := remoteagentv1connect.NewLocalServiceHandler(&handler{d: h2.d})
	mux.Handle(path, hdl)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	client := remoteagentv1connect.NewLocalServiceClient(srv.Client(), srv.URL)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := client.WatchEvents(ctx, connect.NewRequest(&pb.WatchEventsRequest{
		SessionId: h2.s.meta.ID,
		Follow:    true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Receive() {
		t.Fatalf("expected initial event before prune, err=%v", stream.Err())
	}
	// Prune the watched session asynchronously so WatchEvents wakes from s.log.Close().
	go func() {
		time.Sleep(30 * time.Millisecond)
		detached, _, _ := h2.d.tryDetachPrunedSession(h2.s, now, 30*24*time.Hour, false, nil)
		if !detached {
			t.Errorf("background tryDetachPrunedSession did not detach watched session")
		}
	}()
	for stream.Receive() {
	}
	if connect.CodeOf(stream.Err()) != connect.CodeNotFound {
		t.Fatalf("WatchEvents err after prune = %v, want CodeNotFound", stream.Err())
	}
}

func TestCancelStaleApprovalsRaceFreeWithRetention(t *testing.T) {
	h := newHarness(t, Config{})
	defer h.s.log.Close()

	h.s.mu.Lock()
	h.s.staleApprovals = []string{"a1", "a2", "a3", "a4"}
	h.s.mu.Unlock()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		h.s.cancelStaleApprovals()
	}()
	go func() {
		defer wg.Done()
		now := time.Now().UTC()
		for range 50 {
			h.s.mu.Lock()
			_, _ = h.s.retentionCandidateLocked(now, time.Hour)
			h.s.mu.Unlock()
		}
	}()
	wg.Wait()

	h.s.mu.Lock()
	left := len(h.s.staleApprovals)
	h.s.mu.Unlock()
	if left != 0 {
		t.Fatalf("staleApprovals remaining = %d, want 0", left)
	}
}

func TestStaleRecentAndUnprovenExpireWhileIdle(t *testing.T) {
	h := idleHarness(t)
	base := time.Now()
	now := base
	h.s.mu.Lock()
	h.s.now = func() time.Time { return now }
	h.s.rememberLocked(input{Text: "/compact", RequestID: "slash-1"})
	h.s.markUnprovenLocked("slash-1", base)
	h.s.activeAt = base.Add(-7 * time.Hour)
	h.s.mu.Unlock()

	if reason := h.d.updateBusyReason(); reason == "" {
		t.Fatal("fresh unmatched input did not block update")
	}
	// Advance past recentInputTTL while idle: stale slash command must expire.
	now = base.Add(recentInputTTL + time.Second)
	if reason := h.d.updateBusyReason(); reason != "" {
		t.Fatalf("expired recent/unproven still blocked update: %s", reason)
	}
	h.s.mu.Lock()
	h.s.activeAt = now.Add(-7 * time.Hour)
	h.s.mu.Unlock()
	if got := h.d.idleClosures(context.Background()); len(got) != 1 || got[0] != h.s {
		t.Fatalf("expired recent/unproven still blocked idle-close: %v", got)
	}
}

func TestIdleCloseAllowsFinishedScheduledHumanSessionButGuardsLateRuns(t *testing.T) {
	h := idleHarness(t)
	h.s.mu.Lock()
	h.s.meta.TaskOwned = false
	h.s.scheduledTask = "finished-task"
	h.s.scheduledRun = "finished-run"
	h.s.activeAt = time.Now().Add(-7 * time.Hour)
	h.s.mu.Unlock()

	// Finished scheduled run on a human session must not block idle-close.
	if got := h.d.idleClosures(context.Background()); len(got) != 1 || got[0] != h.s {
		t.Fatalf("finished scheduledTask on human session blocked idle-close: %v", got)
	}

	// A live lateRun referencing this session MUST block both idleClosures and killFor(exitIdle).
	unconfirmedTask(t, h, time.Now().Add(time.Second))

	age(h, 7*time.Hour)
	if got := h.d.idleClosures(context.Background()); len(got) != 0 {
		t.Fatalf("lateRun did not block idleClosures: %v", got)
	}
	age(h, 7*time.Hour)
	if err := h.s.killFor(context.Background(), exitIdle, 6*time.Hour); err != nil {
		t.Fatal(err)
	}
	if h.s.meta.Exited {
		t.Fatal("lateRun did not block killFor(exitIdle)")
	}
}

func TestLazyUsageCollectorStartsAndClosesCleanly(t *testing.T) {
	dir := t.TempDir()
	var built atomic.Int32
	u := &usageService{
		build: func() *usagestats.Collector {
			if built.Add(1) == 1 {
				return nil // Simulate startup failure.
			}
			c, err := usagestats.New(usagestats.Config{StateDir: dir})
			if err != nil {
				t.Errorf("usagestats.New: %v", err)
				return nil
			}
			return c
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	u.bind(ctx, &wg)

	if uc := u.ensure(); uc != nil {
		t.Fatal("first ensure expected nil")
	}
	uc := u.ensure()
	if uc == nil {
		t.Fatal("second lazy ensure returned nil")
	}
	u.mu.Lock()
	running := u.running
	u.mu.Unlock()
	if !running {
		t.Fatal("lazily created usage collector did not start Run(ctx)")
	}

	cancel()
	u.stop()
	wg.Wait()
	if err := u.close(); err != nil {
		t.Fatalf("usage close: %v", err)
	}
	if u.ensure() != nil {
		t.Fatal("ensure returned collector after stop/close")
	}
}

func TestHeldSweepCancelledOnSessionExit(t *testing.T) {
	h := newHarness(t, Config{})
	defer h.s.log.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.s.start(ctx)
	h.s.mu.Lock()
	h.s.queue.Held = []input{{Text: "held", RequestID: "held-1"}}
	h.s.mu.Unlock()

	h.s.afterTurn()

	// Cancel session generation; sessionWorkers.Wait must return promptly without waiting 10s.
	cancel()
	done := make(chan struct{})
	go func() {
		h.d.sessionWorkers.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("heldSweep goroutine did not cancel promptly on shutdown")
	}
}

func TestReconcileEnabledAgentsSerializesWithSettingsCommit(t *testing.T) {
	h := newHarness(t, Config{Agents: testEchoCodexConfig()})
	defer h.s.log.Close()

	// Disable the sole installed agent directly on disk, then reconcile concurrently with UpdateSettings.
	st := h.d.settings()
	st.DisabledAgents = []pb.Agent{h.s.ag.Kind()}
	writeTestSettings(t, h.d, st)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		h.d.settingsStore.ReconcileEnabledAgents()
	}()
	go func() {
		defer wg.Done()
		_, _ = h.d.settingsStore.UpdateSettings(&pb.DaemonSettings{IdleCloseMinutes: 120})
	}()
	wg.Wait()

	got := h.d.settings()
	if settings.EnabledCount(got.DisabledAgents, settings.InstalledKinds(h.d.adapterList())) == 0 {
		t.Fatalf("reconcileEnabledAgents left 0 enabled agents: %+v", got.DisabledAgents)
	}
}

type blockingCommitOrchAdapter struct {
	agent.Adapter
	arm     atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (a *blockingCommitOrchAdapter) Models(context.Context) (*pb.ListModelsResponse, error) {
	return &pb.ListModelsResponse{}, nil
}

func (a *blockingCommitOrchAdapter) IsOrchestratorModel(string) bool { return true }

func (a *blockingCommitOrchAdapter) ValidateOrchestratorSelection(*pb.OrchestratorSelection) error {
	if a.arm.Load() {
		select {
		case <-a.entered:
		default:
			close(a.entered)
		}
		<-a.release
	}
	return nil
}

func (a *blockingCommitOrchAdapter) NormalizeOrchestrator(model string, req, def *pb.OrchestratorSelection) (string, *pb.OrchestratorSelection, *pb.OrchestratorSelection, error) {
	return model, req, def, nil
}

func TestMachineMetaReadOnlyDoesNotBlockOnSettingsCommit(t *testing.T) {
	h := newHarness(t, Config{
		Agents: map[pb.Agent]AgentConfig{
			pb.Agent_AGENT_CODEX:       {Bin: "/usr/bin/true"},
			pb.Agent_AGENT_ANTIGRAVITY: {Bin: "/usr/bin/true"},
		},
	})
	defer h.s.log.Close()

	// Wrap antigravity adapter so a ToggleAgent commit holds settings.commitMu
	// while inside ValidateOrchestratorSelection.
	orig := h.d.agents[pb.Agent_AGENT_ANTIGRAVITY]
	blocker := &blockingCommitOrchAdapter{
		Adapter: orig,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	h.d.agents[pb.Agent_AGENT_ANTIGRAVITY] = blocker

	// First verify MachineMeta does not mutate settings.json even if all
	// installed agents are marked disabled on disk.
	writeTestSettings(t, h.d, &pb.DaemonSettings{
		DisabledAgents: []pb.Agent{pb.Agent_AGENT_CODEX, pb.Agent_AGENT_ANTIGRAVITY},
		Revision:       7,
		Antigravity: &pb.AgentDefaults{
			Orchestrator: &pb.OrchestratorSelection{PlannerModel: "gemini-4-neon"},
		},
	})
	metaBefore := h.d.MachineMeta()
	if metaBefore.SettingsRevision != 7 || len(metaBefore.DisabledAgents) != 2 {
		t.Fatalf("MachineMeta mutated settings: rev=%d disabled=%v", metaBefore.SettingsRevision, metaBefore.DisabledAgents)
	}
	if st := h.d.settings(); st.Revision != 7 || len(st.DisabledAgents) != 2 {
		t.Fatalf("MachineMeta persisted settings change: %+v", st)
	}

	// Now arm the blocker and start a ToggleAgent update that holds commitMu.
	blocker.arm.Store(true)
	ag := pb.Agent_AGENT_CODEX
	enable := true
	updateDone := make(chan error, 1)
	go func() {
		_, err := h.d.settingsStore.Update(&pb.UpdateSettingsRequest{
			ToggleAgent:   &ag,
			ToggleEnabled: &enable,
		})
		updateDone <- err
	}()
	<-blocker.entered

	// MachineMeta must complete promptly without waiting for settings.commitMu.
	metaDone := make(chan *pb.MachineMeta, 1)
	go func() {
		metaDone <- h.d.MachineMeta()
	}()
	select {
	case m := <-metaDone:
		if m == nil {
			t.Fatal("MachineMeta returned nil")
		}
	case <-time.After(2 * time.Second):
		close(blocker.release)
		<-updateDone
		t.Fatal("MachineMeta blocked while settings.commitMu was held")
	}

	close(blocker.release)
	if err := <-updateDone; err != nil {
		t.Fatalf("Update failed: %v", err)
	}
}

func TestLearnCLIReconcilesEnabledAgentsWhenDiscovered(t *testing.T) {
	h := newHarness(t, Config{
		Agents: map[pb.Agent]AgentConfig{},
	})
	defer h.s.log.Close()

	// Start with no installed binaries and Claude disabled on disk.
	for _, a := range h.d.adapterList() {
		a.SetBin("")
	}
	writeTestSettings(t, h.d, &pb.DaemonSettings{
		DisabledAgents: []pb.Agent{pb.Agent_AGENT_CLAUDE},
		Revision:       3,
	})

	// Discovering Claude via learnCLI must trigger ReconcileEnabledAgents.
	h.d.learnCLI(pb.Agent_AGENT_CLAUDE, "/usr/bin/true")
	st := h.d.settings()
	if len(st.DisabledAgents) != 0 || st.Revision != 4 {
		t.Fatalf("learnCLI did not reconcile enabled agents: %+v", st)
	}
}
