package schedules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

func TestScheduleBatchFileReplacedOnlyUncertainsDispatchingTask(t *testing.T) {
	h := scheduleHarness(t)
	defer h.s.log.Close()

	// Task A is already running and receives a new final_answer event in this tick.
	specA := taskSpec(schedule.Trigger{Type: "interval", IntervalSeconds: 3600})
	specA.Title = "Running task"
	taskA := createTask(t, h, specA, "task-a")
	now := time.Now().UTC()
	ta := h.d.schedules.tasks[taskA.ID]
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

	// Inject directory sync failure so saveWithVisibilityLocked returns fileReplaced(err).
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
	cur := h.d.schedules.tasks[task.ID]
	cur.LastCalendarDate = ""
	cur.NextRunAt = &wantSat
	cur.Status = "scheduled"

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
	nextRun := h.d.schedules.tasks[task.ID].NextRunAt
	wantSun := time.Date(2026, 3, 29, 23, 30, 0, 0, loc)
	if nextRun == nil || !nextRun.Equal(wantSun) {
		t.Fatalf("next run after midnight spring-forward = %v, want %s", nextRun, wantSun)
	}

	// Guard zero time: corrupted timezone pauses cleanly instead of scheduling year 0001.
	broken := h.d.schedules.tasks[task.ID]
	broken.Spec.Trigger.Timezone = "Invalid/Timezone"
	h.d.nextSchedule(broken, wantSat)
	if broken.Status != "paused" || broken.NextRunAt != nil {
		t.Fatalf("zero nextCalendar did not pause task cleanly: status=%q next=%v", broken.Status, broken.NextRunAt)
	}
}

func TestTerminalTasksEvictedAtCapacityAndRetention(t *testing.T) {
	h := scheduleHarness(t)
	defer h.s.log.Close()

	now := time.Now().UTC()
	oldTime := now.Add(-60 * 24 * time.Hour)
	for i := range maxScheduledTasks {
		id := fmt.Sprintf("old-term-%04d", i)
		h.d.schedules.tasks[id] = &schedule.Task{
			ID:        id,
			Revision:  1,
			Status:    "completed",
			CreatedAt: oldTime.Add(time.Duration(i) * time.Second),
			UpdatedAt: oldTime.Add(time.Duration(i) * time.Second),
			Spec:      taskSpec(schedule.Trigger{Type: "interval", IntervalSeconds: 3600}),
		}
	}

	// Creating a new task at maxScheduledTasks evicts the oldest expired terminal task.
	spec := taskSpec(schedule.Trigger{Type: "interval", IntervalSeconds: 3600})
	created := createTask(t, h, spec, "fresh-after-evict")
	if created.ID == "" {
		t.Fatal("expected creation to succeed after evicting expired terminal task")
	}
	if _, oldestStillPresent := h.d.schedules.tasks["old-term-0000"]; oldestStillPresent {
		t.Fatal("oldest expired terminal task was not evicted")
	}

	// Retention pass cleans all remaining expired terminal tasks while keeping the active one.
	pruned := h.d.pruneTerminalTasks(context.Background())
	if pruned != maxScheduledTasks-1 {
		t.Fatalf("pruneTerminalTasks = %d, want %d", pruned, maxScheduledTasks-1)
	}
	remaining := len(h.d.schedules.tasks)
	_, createdPresent := h.d.schedules.tasks[created.ID]
	if remaining != 1 || !createdPresent {
		t.Fatalf("unexpected tasks after retention prune: count=%d createdPresent=%v", remaining, createdPresent)
	}
}

func TestScheduleDiscoveryRevisionCoalesces(t *testing.T) {
	h := scheduleHarness(t)
	defer h.s.log.Close()
	createTask(t, h, taskSpec(schedule.Trigger{Type: "after_turn"}), "")
	before := h.d.publishedScheduleRevision()
	createTask(t, h, taskSpec(schedule.Trigger{Type: "after_turn"}), "")
	if h.d.publishedScheduleRevision() != before {
		t.Fatal("changes not coalesced")
	}
	h.d.schedules.publishAt = time.Time{}
	after := h.d.publishedScheduleRevision()
	if after <= before {
		t.Fatal("revision not published")
	}
	restartSession(t, h)
	h.d.schedules.publishAt = time.Time{}
	if h.d.publishedScheduleRevision() < after {
		t.Fatal("revision regressed on restart")
	}
}

func TestScheduleDispatchReconcilesByExecutionID(t *testing.T) {
	h := scheduleHarness(t)
	task := createTask(t, h, taskSpec(schedule.Trigger{Type: "interval", IntervalSeconds: 3600}), "")
	now := time.Now().Add(time.Second)
	jobs := h.d.prepareScheduledDispatches(now)
	h.d.scheduleTasksMap()[task.ID].Active.ID = "replacement"
	h.d.schedules.Dispatch(context.Background(), jobs[0], now)
	if len(h.s.queue.Queue) != 0 || readTask(t, h.d, task.ID).Active.ID != "replacement" {
		t.Fatal("stale execution injected or replaced current execution")
	}
}

func TestScheduledFinishNotification(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, policy, status, body string
		agent, manual              bool
	}{
		{name: "default", status: "completed", body: strings.Repeat("字", 200)},
		{name: "explicit", policy: "finish", status: "completed", body: strings.Repeat("字", 200)},
		{name: "manual", status: "completed", body: strings.Repeat("字", 200), manual: true},
		{name: "agent", status: "completed", agent: true},
		{name: "disabled", policy: "agent_only", status: "completed"},
		{name: "disabled-agent", policy: "agent_only", status: "completed", agent: true},
		{name: "failed", status: "failed", body: "定时任务运行失败：execution_failed"},
		{name: "interrupted", status: "interrupted", body: "定时任务运行已中断。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := scheduleHarness(t)
			defer func() { h.s.log.Close() }()
			task := startScheduledTurn(t, h)
			run := h.d.scheduleTasksMap()[task.ID].Active
			run.NotifyOnFinish = tc.policy != "agent_only"
			run.Manual = tc.manual
			if tc.agent {
				if err := notifyTest(t, h, "Agent result"); err != nil {
					t.Fatal(err)
				}
			}
			if err := h.s.emit(&pb.Event{TurnId: "timed", Kind: &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Phase: "final_answer", Text: "# " + strings.Repeat("字", 230)}}}); err != nil {
				t.Fatal(err)
			}
			if tc.status == "failed" {
				h.d.watchScheduledRun(h.d.scheduleTasksMap()[task.ID], time.Now())
				h.d.endScheduledRun(h.d.scheduleTasksMap()[task.ID], time.Now(), "failed", "execution_failed")
			} else {
				outcome := pb.TurnOutcome_TURN_OUTCOME_COMPLETED
				if tc.status == "interrupted" {
					outcome = pb.TurnOutcome_TURN_OUTCOME_ABORTED
				}
				endTimed(t, h, outcome)
			}
			h.d.tickSchedules(time.Now())
			got := readTask(t, h.d, task.ID).Runs[0]
			count := 0
			for _, e := range h.events() {
				if n := e.GetScheduledNotification(); n != nil {
					count++
					if !tc.agent && (n.Text != tc.body || n.Title != task.Spec.Title || e.Origin.GetKind() != pb.OriginKind_ORIGIN_KIND_SYSTEM) {
						t.Fatalf("fallback: %v", e)
					}
				}
			}
			want := 1
			if tc.policy == "agent_only" && !tc.agent {
				want = 0
			}
			if count != want || got.NotificationCount != want || got.Notified != (want > 0) {
				t.Fatalf("event/run mismatch: count=%d run=%+v", count, got)
			}
			source := "daemon"
			if tc.agent {
				source = "agent"
			}
			if want == 0 {
				source = ""
			}
			if got.NotificationSource != source {
				t.Fatalf("wrong source: %+v", got)
			}
			// A restart and repeated ticks must not duplicate the persistent event.
			restartSession(t, h)
			h.d.tickSchedules(time.Now())
			h.d.tickSchedules(time.Now())
			if after := readTask(t, h.d, task.ID).Runs[0]; after.NotificationCount != want {
				t.Fatalf("duplicate after replay: %+v", after)
			}
		})
	}
}

func TestScheduledNotificationPolicySnapshot(t *testing.T) {
	t.Parallel()
	for _, policy := range []string{"", "finish", "agent_only", "invalid"} {
		t.Run(policy, func(t *testing.T) {
			t.Parallel()
			h := scheduleHarness(t)
			defer h.s.log.Close()
			spec := taskSpec(schedule.Trigger{Type: "after_turn"})
			spec.Notify = policy
			raw, _ := json.Marshal(spec)
			data, err := h.d.scheduleCommand(&pb.ScheduleRequest{Operation: "create", SessionId: h.s.meta.ID, SpecJson: raw}, originLocal)
			if policy == "invalid" {
				if err == nil {
					t.Fatal("accepted unknown notification policy")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var task schedule.Task
			if err = json.Unmarshal(data, &task); err != nil {
				t.Fatal(err)
			}
			pending := h.d.prepareScheduledDispatches(time.Now().Add(time.Second))
			if len(pending) != 1 || pending[0].Active.NotifyOnFinish != (policy != "agent_only") {
				t.Fatal("policy not captured at dispatch")
			}
			// Change the live definition to the opposite policy, then complete
			// the actual reserved/queued execution. Only event outcomes count.
			current := h.d.scheduleTasksMap()[task.ID]
			updated := current.Spec
			updated.Notify = "agent_only"
			if policy == "agent_only" {
				updated.Notify = "finish"
			}
			if _, err := titleUpdateRequest(t, h, schedule.Clone(current), updated, originLocal, ""); err != nil {
				t.Fatal(err)
			}
			h.d.queueScheduledSession(t.Context(), pending[0], time.Now(), h.s)
			completeTask(h, pending[0].Active, time.Now())
			h.d.tickSchedules(time.Now())
			got := readTask(t, h.d, task.ID).Runs[0]
			want := 1
			if policy == "agent_only" {
				want = 0
			}
			count := 0
			for _, e := range h.events() {
				if e.GetScheduledNotification() != nil {
					count++
				}
			}
			if got.Status != "completed" || got.Notified != (want > 0) || got.NotificationCount != want || count != want {
				t.Fatalf("completion followed mutable spec instead of dispatch policy: policy=%q current=%q events=%d run=%+v", policy, current.Spec.Notify, count, got)
			}
		})
	}
}

func TestScheduledFinishLaunchFailureUsesSourceSnapshot(t *testing.T) {
	h := scheduleHarness(t)
	defer h.s.log.Close()
	spec := taskSpec(schedule.Trigger{Type: "after_turn"})
	task := createTask(t, h, spec, "")
	h.d.scheduleTasksMap()[task.ID].Spec.Target.Type = "new_session"
	pending := h.d.prepareScheduledDispatches(time.Now().Add(time.Second))
	if len(pending) != 1 {
		t.Fatal("no reservation")
	}
	active := h.d.scheduleTasksMap()[task.ID]
	// No execution session could be created; the source still owns a log.
	active.SourceSession = "different-source"
	active.Spec.Title = "later title"
	h.d.endScheduledRun(active, time.Now(), "failed", "could_not_start_session")
	h.d.tickSchedules(time.Now())
	got := readTask(t, h.d, task.ID).Runs[0]
	if !got.Notified || got.SessionID != "" || got.NotificationSource != "daemon" || got.NotificationText != "定时任务运行失败：could_not_start_session" {
		t.Fatalf("missing launch failure notification: %+v", got)
	}
	events := h.events()
	notice := events[len(events)-1].GetScheduledNotification()
	if notice == nil || notice.Title != spec.Title {
		t.Fatalf("wrong failure event title: %v", notice)
	}
}

func TestScheduledFinishUndeliverableStopsRetrying(t *testing.T) {
	for _, name := range []string{"no-source", "deleted-source"} {
		t.Run(name, func(t *testing.T) {
			h := scheduleHarness(t)
			defer h.s.log.Close()
			source := ""
			if name == "deleted-source" {
				source = h.s.meta.ID
			}
			spec := taskSpec(schedule.Trigger{Type: "after_turn"})
			task := createTask(t, h, spec, "")
			current := h.d.scheduleTasksMap()[task.ID]
			current.SourceSession = source
			current.Spec.Target.Type = "new_session"
			pending := h.d.prepareScheduledDispatches(time.Now().Add(time.Second))
			if len(pending) != 1 {
				t.Fatal("no reserved execution")
			}
			if current.Active.NotificationSessionID != source || current.SourceSession != source {
				t.Fatal("source snapshot differs")
			}
			h.d.endScheduledRun(current, time.Now(), "failed", "could_not_start_session")
			if source != "" {
				delete(h.d.sessions, source)
				if err := os.RemoveAll(h.d.sessionDir(source)); err != nil {
					t.Fatal(err)
				}
			}
			h.d.tickSchedules(time.Now())
			got := readTask(t, h.d, task.ID)
			run := got.Runs[0]
			if run.NotificationSource != "undeliverable" || run.Notified || run.NotificationCount != 0 || hasPendingFinishNotifications(got) {
				t.Fatalf("not settled as undeliverable: %+v", run)
			}
			rev := got.Revision
			for i := 0; i < 3; i++ {
				h.d.tickSchedules(time.Now())
			}
			if h.d.finishScheduledNotification(task.ID, &h.d.scheduleTasksMap()[task.ID].Runs[0]) || readTask(t, h.d, task.ID).Revision != rev {
				t.Fatal("undeliverable notice retried")
			}
			restartSession(t, h)
			h.d.tickSchedules(time.Now())
			if got := readTask(t, h.d, task.ID); got.Runs[0].NotificationSource != "undeliverable" || hasPendingFinishNotifications(got) {
				t.Fatal("restart lost undeliverable state")
			}
			for _, e := range h.events() {
				if e.GetScheduledNotification() != nil {
					t.Fatal("undeliverable run emitted a notification")
				}
			}
		})
	}
}

func TestAgentNoticeAfterUndeliverableIsNotDaemonNotice(t *testing.T) {
	run := schedule.Run{ID: "run", NotificationSource: "undeliverable"}
	recordRunNotification(&run, &pb.Event{Seq: 1, Kind: &pb.Event_ScheduledNotification{ScheduledNotification: &pb.ScheduledNotification{RunId: "run", Text: "agent result"}}})
	if run.NotificationSource != "agent" || !run.Notified {
		t.Fatalf("wrong notification history: %+v", run)
	}
}

func TestRefreshSessionRunsWithoutManagerLockAndCreationIdentityGuard(t *testing.T) {
	t.Parallel()
	h := scheduleHarness(t)
	now := time.Now().UTC()
	h.d.schedules.tasks["t-stale"] = &schedule.Task{
		ID:            "t-stale",
		Revision:      1,
		Status:        "scheduled",
		ScopedSession: h.s.meta.ID,
		SourceSession: h.s.meta.ID,
		ScopedMode:    "auto",
		NextRunAt:     &now,
		Spec:          taskSpec(schedule.Trigger{Type: "interval", IntervalSeconds: 300}),
	}
	// Mark snapshot observation stale via RefreshSession lock check: harnessSessions.RefreshSession
	// asserts m.mu.TryLock() succeeds (panics if Manager.mu is held).
	h.d.prepareScheduledDispatches(now)

	// Verify sessionHasScheduledRunLocked uses creation task/run identity independently of mutable target.
	h.d.schedules.mu.Lock()
	h.d.schedules.tasks["t-create"] = &schedule.Task{
		ID:       "t-create",
		Revision: 1,
		Status:   "queued",
		Active:   &schedule.Run{ID: "run-create", Status: "queued", SessionID: "new-sess"},
		Spec:     taskSpec(schedule.Trigger{Type: "interval", IntervalSeconds: 300}),
	}
	match := &SessionSnapshot{ID: "new-sess", CreationTaskID: "t-create", CreationRunID: "run-create"}
	wrongRun := &SessionSnapshot{ID: "new-sess", CreationTaskID: "t-create", CreationRunID: "different-run"}
	wrongTask := &SessionSnapshot{ID: "new-sess", CreationTaskID: "different-task", CreationRunID: "run-create"}
	if !h.d.schedules.sessionHasScheduledRunLocked(match) {
		h.d.schedules.mu.Unlock()
		t.Fatal("creation restriction depends on mutable task target")
	}
	if h.d.schedules.sessionHasScheduledRunLocked(wrongRun) {
		h.d.schedules.mu.Unlock()
		t.Fatal("unrelated creation run restricted session")
	}
	if h.d.schedules.sessionHasScheduledRunLocked(wrongTask) {
		h.d.schedules.mu.Unlock()
		t.Fatal("unrelated creation task restricted session")
	}
	h.d.schedules.mu.Unlock()
}
