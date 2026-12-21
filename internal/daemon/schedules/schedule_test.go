package schedules

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/outcome"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

type fakeSessions struct {
	statePath      string
	syncDir        func(string) error
	snaps          map[string]*SessionSnapshot
	mgr            *Manager
	locked         bool
	onInspect      func(map[string]SessionTickQuery)
	onValidate     func()
	onAdmit        func(op, id string) (*SessionSnapshot, func() bool, error)
}

func (f *fakeSessions) assertUnlocked() {
	if f.mgr == nil {
		return
	}
	if !f.mgr.TryLock() {
		f.locked = true
		return
	}
	f.mgr.Unlock()
}

func (f *fakeSessions) StateFile() (string, func(string) error) {
	f.assertUnlocked()
	return f.statePath, f.syncDir
}

func (f *fakeSessions) Policy() Policy {
	f.assertUnlocked()
	return Policy{
		RetentionAge:      30 * 24 * time.Hour,
		BackgroundTimeout: 30 * time.Minute,
		DefaultAgentID:    "codex",
		AgentIDs:          []string{"codex"},
	}
}

func (f *fakeSessions) FindAgent(name string) (pb.Agent, bool) {
	f.assertUnlocked()
	return pb.Agent_AGENT_UNSPECIFIED, name == "codex"
}

func (f *fakeSessions) ValidateAgent(context.Context, pb.Agent, string, string, pb.ApprovalMode, *pb.OrchestratorSelection, bool) (bool, error) {
	f.assertUnlocked()
	if f.onValidate != nil {
		f.onValidate()
	}
	return true, nil
}

func (f *fakeSessions) MarkMCPReady(string) error { f.assertUnlocked(); return nil }
func (f *fakeSessions) RefreshSession(context.Context, string, bool, time.Time) error {
	f.assertUnlocked()
	return nil
}

func (f *fakeSessions) AdmitSession(op string, id string, _ bool) (*SessionSnapshot, func() bool, error) {
	f.assertUnlocked()
	if f.onAdmit != nil {
		return f.onAdmit(op, id)
	}
	return f.snaps[id], func() bool { return true }, nil
}

func (f *fakeSessions) PinSession(id string, _, _ bool) (*SessionSnapshot, func(), error) {
	f.assertUnlocked()
	return f.snaps[id], func() {}, nil
}

func (f *fakeSessions) InspectSessions(queries map[string]SessionTickQuery) map[string]SessionTickState {
	f.assertUnlocked()
	if f.onInspect != nil {
		f.onInspect(queries)
	}
	out := make(map[string]SessionTickState, len(queries))
	for id := range queries {
		if snap := f.snaps[id]; snap != nil {
			out[id] = SessionTickState{Snapshot: snap}
		}
	}
	return out
}

func (f *fakeSessions) AppendUserNotification(UserNotificationSpec) (bool, error) {
	f.assertUnlocked()
	return false, nil
}

func (f *fakeSessions) EnsureFinishNotification(FinishNotificationSpec) FinishNotificationOutcome {
	f.assertUnlocked()
	return FinishNotificationOutcome{}
}

func (f *fakeSessions) LaunchSession(context.Context, LaunchRequest) (string, error) {
	f.assertUnlocked()
	return "sess-1", nil
}

func (f *fakeSessions) PrepareDispatch(context.Context, string, bool) (uint64, func(), error) {
	f.assertUnlocked()
	return 1, func() {}, nil
}

func (f *fakeSessions) EnqueueInput(string, string, string, *pb.Origin) (bool, bool, error) {
	f.assertUnlocked()
	return true, false, nil
}

func (f *fakeSessions) ScheduledClosures(ClosureOutcomes) []string { f.assertUnlocked(); return nil }
func (f *fakeSessions) CloseScheduledSession(context.Context, string) error {
	f.assertUnlocked()
	return nil
}

func TestFinalRunSummaryAndCalendarHelpers(t *testing.T) {
	t.Parallel()
	got := FinalRunSummary("# Heading\n\n- **Done** [report](https://example.com) with `ok`\n")
	if got != "Heading Done report with ok" {
		t.Fatalf("FinalRunSummary = %q, want %q", got, "Heading Done report with ok")
	}

	loc, err := time.LoadLocation("America/Nuuk")
	if err != nil {
		t.Fatal(err)
	}
	tr := schedule.Trigger{Type: "calendar", Time: "23:30", Timezone: "America/Nuuk"}
	sat := time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC)
	if gotDate := CalendarDate(tr, sat); gotDate != "2026-03-28" {
		t.Fatalf("CalendarDate = %q, want 2026-03-28", gotDate)
	}
	next := NextCalendar(&schedule.Task{ID: "cal-1", Spec: schedule.Spec{Trigger: tr}}, sat.Add(5*time.Minute))
	wantSun := time.Date(2026, 3, 29, 23, 30, 0, 0, loc)
	if !next.Equal(wantSun) {
		t.Fatalf("NextCalendar = %v, want %v", next, wantSun)
	}
	broken := &schedule.Task{
		Status: "scheduled",
		Spec:   schedule.Spec{Trigger: schedule.Trigger{Type: "calendar", Time: "09:00", Timezone: "Invalid/Zone"}},
	}
	NextSchedule(broken, sat)
	if broken.Status != "paused" || broken.NextRunAt != nil {
		t.Fatalf("invalid timezone did not pause cleanly: status=%q next=%v", broken.Status, broken.NextRunAt)
	}
}

func TestManagerNeverHoldsLockAcrossSessionsAndTracksProtection(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fake := &fakeSessions{
		statePath: filepath.Join(dir, "schedules.json"),
		snaps: map[string]*SessionSnapshot{
			"sess-1": {
				ID:           "sess-1",
				Info:         &pb.Session{Id: "sess-1", Cwd: dir, Mode: pb.ApprovalMode_APPROVAL_MODE_AUTO},
				ExactMode:    "auto",
				ScheduleInfo: &pb.Session{Id: "sess-1", Cwd: dir, Mode: pb.ApprovalMode_APPROVAL_MODE_AUTO},
				AgentID:      "codex",
			},
		},
	}
	mgr := New(fake)
	fake.mgr = mgr

	if err := mgr.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	at := time.Now().UTC().Add(time.Hour)
	spec := schedule.Spec{
		Title:   "Check",
		Message: "Run check",
		Trigger: schedule.Trigger{Type: "at", At: &at},
		Target:  schedule.Target{Type: "resume_session", Session: "sess-1"},
	}
	rawSpec, _ := json.Marshal(spec)
	res, err := mgr.Execute(context.Background(), &pb.ScheduleRequest{
		Operation: "create",
		SessionId: "sess-1",
		SpecJson:  rawSpec,
	}, &pb.Origin{Kind: pb.OriginKind_ORIGIN_KIND_LOCAL}, "")
	if err != nil {
		t.Fatalf("Execute create: %v", err)
	}
	var created schedule.Task
	if err := json.Unmarshal(res, &created); err != nil {
		t.Fatalf("unmarshal task: %v", err)
	}
	if !mgr.ReferencesSession("sess-1") || !mgr.ProtectedSessions()["sess-1"] {
		t.Fatal("created task did not protect target session")
	}

	visBefore := VisibleSchedules(map[string]*schedule.Task{created.ID: &created})
	mgr.PrepareDispatches(context.Background(), time.Now().UTC())
	if fake.locked {
		t.Fatal("Manager called Sessions while holding Manager.mu")
	}
	visAfter := VisibleSchedules(map[string]*schedule.Task{created.ID: &created})
	if !bytes.Equal(visBefore, visAfter) {
		t.Fatal("VisibleSchedules is not deterministic")
	}
}

func TestPrepareDispatchesSkipsTasksChangedBetweenInspectAndAdvance(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Now().UTC()
	future := now.Add(time.Hour)
	snap := func(id string) *SessionSnapshot {
		return &SessionSnapshot{
			ID:                id,
			Info:              &pb.Session{Id: id, Cwd: dir, Mode: pb.ApprovalMode_APPROVAL_MODE_AUTO},
			ExactMode:         "auto",
			ScheduleInfo:      &pb.Session{Id: id, Cwd: dir, Mode: pb.ApprovalMode_APPROVAL_MODE_AUTO},
			ScheduleExactMode: "auto",
			AgentID:           "codex",
		}
	}
	fake := &fakeSessions{
		statePath: filepath.Join(dir, "schedules.json"),
		snaps: map[string]*SessionSnapshot{
			"sess-existing": snap("sess-existing"),
			"sess-waiting":  snap("sess-waiting"),
			"sess-queued":   snap("sess-queued"),
			"sess-manual":   snap("sess-manual"),
		},
	}
	mgr := New(fake)
	fake.mgr = mgr

	// Seed one existing waiting task so Phase A runs InspectSessions for sess-existing,
	// plus a dispatching task and an idle MCP-scoped task that won't be queried in Phase A.
	mgr.mu.Lock()
	mgr.tasks["t-existing"] = &schedule.Task{
		ID: "t-existing", Revision: 1, Status: "waiting_turn",
		AnchorSession: "sess-existing", AnchorSeq: 1,
		Spec: schedule.Spec{Title: "Existing", Message: "hi", Trigger: schedule.Trigger{Type: "after_turn"}, Target: schedule.Target{Type: "resume_session", Session: "sess-existing"}},
	}
	mgr.tasks["t-dispatching"] = &schedule.Task{
		ID: "t-dispatching", Revision: 1, Status: "dispatching",
		Active: &schedule.Run{ID: "r1", Status: "dispatching", SessionID: "sess-queued", AfterSeq: 1},
		Spec:   schedule.Spec{Title: "Disp", Message: "hi", Trigger: schedule.Trigger{Type: "at", At: &future}, Target: schedule.Target{Type: "resume_session", Session: "sess-queued"}},
	}
	mgr.tasks["t-mcp"] = &schedule.Task{
		ID: "t-mcp", Revision: 1, Status: "scheduled", NextRunAt: &future,
		SourceSession: "sess-manual", ScopedSession: "sess-manual", ScopedMode: "auto",
		Spec: schedule.Spec{Title: "MCP", Message: "hi", Trigger: schedule.Trigger{Type: "at", At: &future}, Target: schedule.Target{Type: "resume_session", Session: "sess-manual"}},
	}
	mgr.mu.Unlock()

	injected := false
	fake.onInspect = func(queries map[string]SessionTickQuery) {
		if injected {
			return
		}
		injected = true
		// Simulate concurrent changes between Phase A and Phase C:
		// 1) A brand-new waiting_turn task appears for sess-waiting (not in queries).
		// 2) t-dispatching finishes dispatch and becomes queued on sess-queued (not in queries).
		// 3) t-mcp receives a manual run request for sess-manual (not in queries).
		mgr.mu.Lock()
		mgr.tasks["t-new-waiting"] = &schedule.Task{
			ID: "t-new-waiting", Revision: 1, Status: "waiting_turn",
			AnchorSession: "sess-waiting", AnchorSeq: 2,
			Spec: schedule.Spec{Title: "NewWait", Message: "hi", Trigger: schedule.Trigger{Type: "after_turn"}, Target: schedule.Target{Type: "resume_session", Session: "sess-waiting"}},
		}
		mgr.tasks["t-dispatching"].Status = "queued"
		mgr.tasks["t-dispatching"].Active.Status = "queued"
		mgr.tasks["t-mcp"].ManualRequest = &schedule.ManualRequest{RequestID: "m1", RequestedAt: now}
		mgr.mu.Unlock()
	}

	mgr.PrepareDispatches(context.Background(), now)

	mgr.mu.Lock()
	if got := mgr.tasks["t-new-waiting"]; got.Status != "waiting_turn" || got.Reason != "" {
		mgr.mu.Unlock()
		t.Fatalf("new waiting_turn task failed/changed when unqueried: status=%q reason=%q", got.Status, got.Reason)
	}
	if got := mgr.tasks["t-dispatching"]; got.Active == nil || got.Active.Status != "queued" {
		mgr.mu.Unlock()
		t.Fatalf("newly queued run failed when unqueried: status=%q active=%+v runs=%+v", got.Status, got.Active, got.Runs)
	}
	if got := mgr.tasks["t-mcp"]; got.Status != "scheduled" || got.ManualRequest == nil {
		mgr.mu.Unlock()
		t.Fatalf("MCP manual task was wrongly rejected when unqueried: status=%q reason=%q manual=%+v", got.Status, got.Reason, got.ManualRequest)
	}
	mgr.mu.Unlock()

	// Next tick queries all three sessions and dispatches t-mcp cleanly.
	dispatches := mgr.PrepareDispatches(context.Background(), now)
	if len(dispatches) != 1 || dispatches[0].ID != "t-mcp" {
		t.Fatalf("expected t-mcp manual dispatch on next tick, got %d", len(dispatches))
	}
}

func TestExecuteRunsSlowIOBeforeAdmissionAndRejectsStaleAdmission(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Now().UTC().Add(time.Hour)
	snapAsk := &SessionSnapshot{
		ID:                "sess-1",
		Info:              &pb.Session{Id: "sess-1", Cwd: dir, Mode: pb.ApprovalMode_APPROVAL_MODE_ASK},
		ExactMode:         "ask",
		ScheduleInfo:      &pb.Session{Id: "sess-1", Cwd: dir, Mode: pb.ApprovalMode_APPROVAL_MODE_ASK},
		ScheduleExactMode: "ask",
		AgentID:           "codex",
	}
	snapAuto := &SessionSnapshot{
		ID:                "sess-1",
		Info:              &pb.Session{Id: "sess-1", Cwd: dir, Mode: pb.ApprovalMode_APPROVAL_MODE_AUTO},
		ExactMode:         "auto",
		ScheduleInfo:      &pb.Session{Id: "sess-1", Cwd: dir, Mode: pb.ApprovalMode_APPROVAL_MODE_AUTO},
		ScheduleExactMode: "auto",
		AgentID:           "codex",
	}
	var order []string
	fake := &fakeSessions{
		statePath: filepath.Join(dir, "schedules.json"),
		snaps:     map[string]*SessionSnapshot{"sess-1": snapAsk},
	}
	fake.onValidate = func() {
		order = append(order, "validate")
		// Mode changes during slow validation I/O; AdmitSession must observe the new mode.
		fake.snaps["sess-1"] = snapAuto
	}
	fake.onAdmit = func(_, id string) (*SessionSnapshot, func() bool, error) {
		order = append(order, "admit")
		return fake.snaps[id], func() bool { return true }, nil
	}
	mgr := New(fake)
	fake.mgr = mgr

	spec := schedule.Spec{
		Title:   "NewSess",
		Message: "hi",
		Trigger: schedule.Trigger{Type: "at", At: &now},
		Target:  schedule.Target{Type: "new_session"},
	}
	raw, _ := json.Marshal(spec)
	res, err := mgr.Execute(context.Background(), &pb.ScheduleRequest{
		Operation: "create", SessionId: "sess-1", SpecJson: raw,
	}, &pb.Origin{Kind: pb.OriginKind_ORIGIN_KIND_LOCAL}, "sess-1")
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	if len(order) < 2 || order[0] != "validate" || order[1] != "admit" {
		t.Fatalf("expected validate before admit, got order=%v", order)
	}
	var task schedule.Task
	if err := json.Unmarshal(res, &task); err != nil {
		t.Fatal(err)
	}
	if task.ScopedMode != "auto" || task.Spec.Target.Mode != "auto" {
		t.Fatalf("expected post-IO admitted mode=auto, got scoped=%q target=%q", task.ScopedMode, task.Spec.Target.Mode)
	}

	// Now simulate a concurrent scheduled run starting right after AdmitSession:
	// first admission snapshot reports valid() == false, forcing re-admission which
	// observes ActiveTaskID != "" and denies the MCP create.
	admitCount := 0
	fake.onValidate = nil
	fake.onAdmit = func(_, _ string) (*SessionSnapshot, func() bool, error) {
		admitCount++
		if admitCount == 1 {
			return snapAuto, func() bool { return false }, nil
		}
		busy := *snapAuto
		busy.ActiveTaskID = "other-task"
		busy.ActiveRunID = "other-run"
		return &busy, func() bool { return true }, nil
	}
	_, err = mgr.Execute(context.Background(), &pb.ScheduleRequest{
		Operation: "create", SessionId: "sess-1", SpecJson: raw,
	}, &pb.Origin{Kind: pb.OriginKind_ORIGIN_KIND_LOCAL}, "sess-1")
	if connect.CodeOf(err) != connect.CodePermissionDenied || admitCount != 2 {
		t.Fatalf("expected re-admission permission denied after stale snapshot, got err=%v admitCount=%d", err, admitCount)
	}
}

func TestUnknownScheduleOperationOnExistingTaskReturnsFinalError(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	at := time.Now().UTC().Add(time.Hour)
	fake := &fakeSessions{
		statePath: filepath.Join(dir, "schedules.json"),
		snaps: map[string]*SessionSnapshot{
			"sess-1": {
				ID:           "sess-1",
				Info:         &pb.Session{Id: "sess-1", Cwd: dir, Mode: pb.ApprovalMode_APPROVAL_MODE_AUTO},
				ExactMode:    "auto",
				ScheduleInfo: &pb.Session{Id: "sess-1", Cwd: dir, Mode: pb.ApprovalMode_APPROVAL_MODE_AUTO},
				AgentID:      "codex",
			},
		},
	}
	mgr := New(fake)
	fake.mgr = mgr
	raw, _ := json.Marshal(schedule.Spec{
		Title:   "Existing",
		Message: "hi",
		Trigger: schedule.Trigger{Type: "at", At: &at},
		Target:  schedule.Target{Type: "resume_session", Session: "sess-1"},
	})
	res, err := mgr.Execute(context.Background(), &pb.ScheduleRequest{
		Operation: "create", SessionId: "sess-1", SpecJson: raw,
	}, &pb.Origin{Kind: pb.OriginKind_ORIGIN_KIND_LOCAL}, "")
	if err != nil {
		t.Fatal(err)
	}
	var task schedule.Task
	if err := json.Unmarshal(res, &task); err != nil {
		t.Fatal(err)
	}
	_, err = mgr.Execute(context.Background(), &pb.ScheduleRequest{
		Operation: "bogus_op", TaskId: task.ID,
	}, &pb.Origin{Kind: pb.OriginKind_ORIGIN_KIND_LOCAL}, "")
	if err == nil || connect.CodeOf(err) == connect.CodeAborted || !outcome.IsFinalError(err) {
		t.Fatalf("expected final unknown-operation error (not CodeAborted), got %v", err)
	}
}
