package schedules

import (
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

func TestScheduleTickLeavesInertTerminalTasksUntouched(t *testing.T) {
	h := scheduleHarness(t)
	for _, status := range []string{"completed", "cancelled"} {
		// Cloning is unnecessary here; opaque text must not participate in detecting changes.
		h.d.scheduleTasksMap()[status] = &schedule.Task{ID: status, Revision: 1, Status: status, Spec: schedule.Spec{Title: "raw\xff"}}
	}
	h.d.syncStateDir = func(string) error { t.Error("idle terminal task caused a write"); return nil }
	h.d.tickSchedules(time.Now())
	for _, task := range h.d.scheduleTasksMap() {
		if task.Revision != 1 {
			t.Fatalf("idle task changed: %+v", task)
		}
	}
}

func TestScheduleTickPersistsLateCursorWithoutConfirmation(t *testing.T) {
	h := scheduleHarness(t)
	task := createTask(t, h, taskSpec(schedule.Trigger{Type: "interval", IntervalSeconds: 3600}), "")
	now := time.Now().UTC()
	h.d.tickSchedules(now.Add(time.Second))
	task = readTask(t, h.d, task.ID)
	request := task.Active.RequestID
	if err := h.s.emit(&pb.Event{Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: request, Status: pb.InputStatus_INPUT_STATUS_UNCONFIRMED}}}); err != nil {
		t.Fatal(err)
	}
	h.d.tickSchedules(now.Add(2 * time.Second))
	task = readTask(t, h.d, task.ID)
	if task.Active != nil || len(task.Runs) != 1 {
		t.Fatalf("not uncertain: %+v", task)
	}
	revision := task.Revision
	if err := h.s.emit(&pb.Event{Kind: &pb.Event_TurnStarted{TurnStarted: &pb.TurnStarted{}}}); err != nil {
		t.Fatal(err)
	}
	seq := h.s.log.LastSeq()
	h.d.tickSchedules(now.Add(3 * time.Second))
	task = readTask(t, h.d, task.ID)
	if task.Runs[0].AfterSeq != seq || task.Revision != revision {
		t.Fatalf("late cursor not saved: %+v", task)
	}
	h.d.tickSchedules(now.Add(4 * time.Second))
	if got := readTask(t, h.d, task.ID); got.Revision != task.Revision {
		t.Fatalf("idle late task changed: %+v", got)
	}
}

func TestPrepareDispatchesNoWriteStormOnModeObservationUnavailable(t *testing.T) {
	h := scheduleHarness(t)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	due := now.Add(-time.Second)
	task := &schedule.Task{
		ID:            "mcp-deferred",
		Revision:      1,
		Status:        "scheduled",
		SourceSession: h.s.meta.ID,
		ScopedSession: h.s.meta.ID,
		ScopedMode:    "auto",
		NextRunAt:     &due,
		Spec: schedule.Spec{
			Title:   "wait mode",
			Message: "ping",
			Trigger: schedule.Trigger{Type: "at", At: &due},
			Target:  schedule.Target{Type: "resume_session", Session: h.s.meta.ID},
		},
	}
	h.d.scheduleTasksMap()[task.ID] = task
	h.s.mu.Lock()
	h.s.observationStale = true
	h.s.mu.Unlock()

	writes := 0
	h.d.syncStateDir = func(string) error {
		writes++
		return nil
	}
	for i := range 5 {
		h.d.tickSchedules(now.Add(time.Duration(i) * 500 * time.Millisecond))
	}
	if writes != 0 {
		t.Fatalf("ErrModeObservationUnavailable caused %d schedules.json writes, want 0", writes)
	}
	got := h.d.scheduleTasksMap()[task.ID]
	if got.Status != "scheduled" || got.Active != nil || got.Revision != 1 {
		t.Fatalf("unexpected task mutation: %+v", got)
	}
}

func TestPrepareTaskFromPrefetchRetriesWhenOrchestratorChanges(t *testing.T) {
	h := scheduleHarness(t)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	cwd := t.TempDir()
	spec := schedule.Spec{
		Title:   "orch drift",
		Message: "check",
		Trigger: schedule.Trigger{Type: "interval", IntervalSeconds: 3600},
		Target:  schedule.Target{Type: "new_session"},
	}
	oldOrch := &pb.OrchestratorSelection{PlannerModel: "gemini-4-neon", PlannerEffort: "high", ExecutorModel: "gemini-4-hydrogen", ExecutorEffort: "medium"}
	newOrch := &pb.OrchestratorSelection{PlannerModel: "claude-opus-5-5", PlannerEffort: "high", ExecutorModel: "claude-sonnet-5-5", ExecutorEffort: "medium"}
	pf := &schedulePrefetch{
		sourceSnap: &SessionSnapshot{
			ID:        h.s.meta.ID,
			AgentID:   "codex",
			ExactMode: "auto",
			Info: &pb.Session{
				Id:           h.s.meta.ID,
				Cwd:          cwd,
				Model:        "gemini-pro-orchestrator",
				Orchestrator: oldOrch,
			},
		},
		hasStat:     true,
		statCwd:     cwd,
		statOK:      true,
		hasAgent:    true,
		agentName:   "codex",
		agentKind:   testAgentCodex,
		agentFindOK: true,
		agentModel:  "gemini-pro-orchestrator",
		agentMode:   pb.ApprovalMode_APPROVAL_MODE_AUTO,
		agentOrch:   oldOrch,
		agentInst:   true,
	}
	boundSnap := &SessionSnapshot{
		ID:        h.s.meta.ID,
		AgentID:   "codex",
		ExactMode: "auto",
		Info: &pb.Session{
			Id:           h.s.meta.ID,
			Cwd:          cwd,
			Model:        "gemini-pro-orchestrator",
			Orchestrator: newOrch,
		},
	}
	task := &schedule.Task{ID: "t-orch", SourceSession: h.s.meta.ID, Spec: spec}
	retry, err := h.d.schedules.prepareTaskFromPrefetch(task, now, pf, boundSnap, Policy{
		DefaultAgentID: "codex",
		AgentIDs:       []string{"codex"},
	})
	if err != nil {
		t.Fatalf("prepareTaskFromPrefetch unexpected err: %v", err)
	}
	if !retry {
		t.Fatal("expected retry=true when boundSnap orchestrator differs from pf.agentOrch")
	}
}
