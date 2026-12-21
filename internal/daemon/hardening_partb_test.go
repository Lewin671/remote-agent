package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/gen/remoteagent/v1/remoteagentv1connect"
	"github.com/Lewin671/remote-agent/internal/daemon/settings"
	"github.com/Lewin671/remote-agent/internal/outcome"
	"github.com/Lewin671/remote-agent/internal/schedule"
	"github.com/Lewin671/remote-agent/internal/usagestats"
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

func TestScheduleBatchFileReplacedOnlyUncertainsDispatchingTask(t *testing.T) {
	h := scheduleHarness(t)
	defer h.s.log.Close()

	// Task A is already running and receives a new final_answer event in this tick.
	specA := taskSpec(schedule.Trigger{Type: "interval", IntervalSeconds: 3600})
	specA.Title = "Running task"
	taskA := createTask(t, h, specA, "task-a")
	now := time.Now().UTC()
	h.d.schedulesMgr().Edit(func(tasks map[string]*schedule.Task, _ map[string]string) {
		ta := tasks[taskA.ID]
		ta.Status = "running"
		ta.NextRunAt = nil
		ta.Active = &schedule.Run{
			ID:          "run-a",
			RequestID:   "req-a",
			SessionID:   h.s.meta.ID,
			Status:      "running",
			MessageSeen: true,
			TurnID:      "turn-a",
		}
	})
	if err := h.s.emit(&pb.Event{
		TurnId: "turn-a",
		Kind:   &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Text: "working update", Phase: "final_answer"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Task B is scheduled and due now (enters dispatch boundary in the same batch).
	due := now.Add(-time.Second)
	specB := taskSpec(schedule.Trigger{Type: "at", At: &due})
	specB.Title = "Due task"
	taskB := createTask(t, h, specB, "task-b")

	// Inject directory sync failure so saveSchedulesWithVisibilityLocked returns fileReplaced(err).
	h.d.syncStateDir = func(string) error { return errors.New("injected dir sync error") }

	dispatches := h.d.prepareScheduledDispatches(now)
	if len(dispatches) != 0 {
		t.Fatalf("expected 0 dispatches on persistence error, got %d", len(dispatches))
	}

	gotA := readTask(t, h.d, taskA.ID)
	if gotA.Status != "running" || gotA.Active == nil || gotA.Active.Status != "running" {
		t.Fatalf("already-running task A was corrupted by batch fileReplaced: status=%s active=%+v", gotA.Status, gotA.Active)
	}
	gotB := readTask(t, h.d, taskB.ID)
	if gotB.Status != "uncertain" || gotB.Active == nil || gotB.Active.Status != "uncertain" {
		t.Fatalf("dispatching task B was not marked uncertain: status=%s active=%+v", gotB.Status, gotB.Active)
	}
}

func TestScheduleCalendarMidnightSpringForwardAndZeroTimeGuard(t *testing.T) {
	h := scheduleHarness(t)
	defer h.s.log.Close()

	loc, err := time.LoadLocation("America/Nuuk")
	if err != nil {
		t.Fatal(err)
	}
	spec := taskSpec(schedule.Trigger{Type: "calendar", Time: "23:30", Timezone: "America/Nuuk"})
	task := createTask(t, h, spec, "nuuk-dst")

	// Position task just before 2026-03-28 23:30 spring-forward (2026-03-29 01:00 UTC).
	wantSat := time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC)
	h.d.schedulesMgr().Edit(func(tasks map[string]*schedule.Task, _ map[string]string) {
		cur := tasks[task.ID]
		cur.LastCalendarDate = ""
		cur.NextRunAt = &wantSat
		cur.Status = "scheduled"
	})

	dispatches := h.d.prepareScheduledDispatches(wantSat.Add(time.Minute))
	if len(dispatches) != 1 {
		t.Fatalf("expected 1 dispatch at spring-forward, got %d", len(dispatches))
	}
	got := readTask(t, h.d, task.ID)
	if got.LastCalendarDate != "2026-03-28" {
		t.Fatalf("LastCalendarDate = %q, want %q", got.LastCalendarDate, "2026-03-28")
	}

	// Finish Saturday's run; Sunday 2026-03-29 23:30 -0100 must be scheduled next (not skipped).
	h.d.endScheduledRun(h.d.scheduleTasksMap()[task.ID], wantSat.Add(5*time.Minute), "completed", "")
	var nextRun *time.Time
	h.d.schedulesMgr().Edit(func(tasks map[string]*schedule.Task, _ map[string]string) {
		nextRun = tasks[task.ID].NextRunAt
	})
	wantSun := time.Date(2026, 3, 29, 23, 30, 0, 0, loc)
	if nextRun == nil || !nextRun.Equal(wantSun) {
		t.Fatalf("next run after midnight spring-forward = %v, want %s", nextRun, wantSun)
	}

	// Guard zero time: corrupted timezone pauses cleanly instead of scheduling year 0001.
	var brokenStatus string
	var brokenNext *time.Time
	h.d.schedulesMgr().Edit(func(tasks map[string]*schedule.Task, _ map[string]string) {
		broken := tasks[task.ID]
		broken.Spec.Trigger.Timezone = "Invalid/Timezone"
		h.d.nextSchedule(broken, wantSat)
		brokenStatus, brokenNext = broken.Status, broken.NextRunAt
	})
	if brokenStatus != "paused" || brokenNext != nil {
		t.Fatalf("zero nextCalendar did not pause task cleanly: status=%q next=%v", brokenStatus, brokenNext)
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

	// A live lateRun referencing this session MUST block both idleClosures and claimIdleClose.
	h.d.schedulesMgr().Edit(func(tasks map[string]*schedule.Task, lateRuns map[string]string) {
		tasks["late-task"] = &schedule.Task{
			ID:       "late-task",
			Revision: 1,
			Status:   "uncertain",
			Runs:     []schedule.Run{{ID: "late-run", SessionID: h.s.meta.ID, Status: "uncertain"}},
		}
		lateRuns["late-task"] = "late-run"
	})

	age(h, 7*time.Hour)
	if got := h.d.idleClosures(context.Background()); len(got) != 0 {
		t.Fatalf("lateRun did not block idleClosures: %v", got)
	}
	age(h, 7*time.Hour)
	if h.s.claimIdleClose(context.Background(), 6*time.Hour) {
		t.Fatal("lateRun did not block claimIdleClose")
	}
}

func TestTerminalTasksEvictedAtCapacityAndRetention(t *testing.T) {
	h := scheduleHarness(t)
	defer h.s.log.Close()

	now := time.Now().UTC()
	oldTime := now.Add(-60 * 24 * time.Hour)
	h.d.schedulesMgr().Edit(func(tasks map[string]*schedule.Task, _ map[string]string) {
		for i := range maxScheduledTasks {
			id := fmt.Sprintf("old-term-%04d", i)
			tasks[id] = &schedule.Task{
				ID:        id,
				Revision:  1,
				Status:    "completed",
				CreatedAt: oldTime.Add(time.Duration(i) * time.Second),
				UpdatedAt: oldTime.Add(time.Duration(i) * time.Second),
				Spec:      taskSpec(schedule.Trigger{Type: "interval", IntervalSeconds: 3600}),
			}
		}
	})

	// Creating a new task at maxScheduledTasks evicts the oldest expired terminal task.
	spec := taskSpec(schedule.Trigger{Type: "interval", IntervalSeconds: 3600})
	created := createTask(t, h, spec, "fresh-after-evict")
	if created.ID == "" {
		t.Fatal("expected creation to succeed after evicting expired terminal task")
	}
	var oldestStillPresent bool
	h.d.schedulesMgr().Edit(func(tasks map[string]*schedule.Task, _ map[string]string) {
		_, oldestStillPresent = tasks["old-term-0000"]
	})
	if oldestStillPresent {
		t.Fatal("oldest expired terminal task was not evicted")
	}

	// Retention pass cleans all remaining expired terminal tasks while keeping the active one.
	pruned := h.d.pruneTerminalTasks(context.Background())
	if pruned != maxScheduledTasks-1 {
		t.Fatalf("pruneTerminalTasks = %d, want %d", pruned, maxScheduledTasks-1)
	}
	var remaining int
	var createdPresent bool
	h.d.schedulesMgr().Edit(func(tasks map[string]*schedule.Task, _ map[string]string) {
		remaining = len(tasks)
		_, createdPresent = tasks[created.ID]
	})
	if remaining != 1 || !createdPresent {
		t.Fatalf("unexpected tasks after retention prune: count=%d createdPresent=%v", remaining, createdPresent)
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

	// Disable the sole installed agent directly on disk, then reconcile concurrently with updateSettings.
	st := h.d.settings()
	st.DisabledAgents = []pb.Agent{h.s.ag.Kind()}
	if _, err := h.d.saveSettings(st, writeFileAtomic); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		h.d.reconcileEnabledAgents()
	}()
	go func() {
		defer wg.Done()
		_, _ = h.d.updateSettings(&pb.DaemonSettings{IdleCloseMinutes: 120})
	}()
	wg.Wait()

	got := h.d.settings()
	if settings.EnabledCount(got.DisabledAgents, h.d.installedKinds()) == 0 {
		t.Fatalf("reconcileEnabledAgents left 0 enabled agents: %+v", got.DisabledAgents)
	}
}
