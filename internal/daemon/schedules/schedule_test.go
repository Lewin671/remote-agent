package schedules

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

type fakeSessions struct {
	statePath string
	syncDir   func(string) error
	snaps     map[string]*SessionSnapshot
	mgr       *Manager
	locked    bool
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
	return true, nil
}

func (f *fakeSessions) MarkMCPReady(string) error { f.assertUnlocked(); return nil }
func (f *fakeSessions) RefreshSession(context.Context, string, bool, time.Time) error {
	f.assertUnlocked()
	return nil
}

func (f *fakeSessions) AdmitSession(_ string, id string, _ bool) (*SessionSnapshot, error) {
	f.assertUnlocked()
	return f.snaps[id], nil
}

func (f *fakeSessions) PinSession(id string, _, _ bool) (*SessionSnapshot, func(), error) {
	f.assertUnlocked()
	return f.snaps[id], func() {}, nil
}

func (f *fakeSessions) InspectSessions(queries map[string]SessionTickQuery) map[string]SessionTickState {
	f.assertUnlocked()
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

func (f *fakeSessions) EnqueueInput(string, string, string, *pb.Origin) (bool, error) {
	f.assertUnlocked()
	return true, nil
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
