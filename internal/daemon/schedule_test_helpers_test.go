package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/daemon/schedules"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

const (
	maxNonTerminalTasks              = schedules.MaxNonTerminalTasks
	maxScheduledTasks                = schedules.MaxScheduledTasks
	scheduledBackgroundTimeoutReason = schedules.ScheduledBackgroundTimeoutReason
)

var (
	appendRun                     = schedules.AppendRun
	calendarDate                  = schedules.CalendarDate
	finalRunSummary               = schedules.FinalRunSummary
	hasPendingFinishNotifications = schedules.HasPendingFinishNotifications
	hasPendingScheduledFollowups  = schedules.HasPendingFollowups
	nextCalendar                  = schedules.NextCalendar
	oneShotTrigger                = schedules.OneShotTrigger
	pendingFinishNotification     = schedules.PendingFinishNotification
	recordRunNotification         = schedules.RecordRunNotification
	visibleSchedules              = schedules.VisibleSchedules
)

func (d *Daemon) loadSchedules() error { return d.schedules.Load() }

func (d *Daemon) startScheduleLoop(ctx context.Context) func() { return d.schedules.Start(ctx) }

func (d *Daemon) publishedScheduleRevision() uint64 { return d.schedules.PublishedRevision() }

func (d *Daemon) scheduleCommand(q *pb.ScheduleRequest, origin *pb.Origin) ([]byte, error) {
	return d.scheduleCommandScopedContext(context.Background(), q, origin, "")
}

func (d *Daemon) scheduleCommandScoped(q *pb.ScheduleRequest, origin *pb.Origin, scope string) ([]byte, error) {
	return d.scheduleCommandScopedContext(context.Background(), q, origin, scope)
}

func (d *Daemon) scheduleCommandScopedContext(ctx context.Context, q *pb.ScheduleRequest, origin *pb.Origin, scope string) ([]byte, error) {
	b, err := d.executeSchedule(ctx, q, origin, scope)
	if err != nil {
		return nil, d.rpcErr(err)
	}
	return b, nil
}

func (d *Daemon) prepareScheduledDispatches(now time.Time) []*schedule.Task {
	return d.schedules.PrepareDispatches(context.Background(), now)
}

func (d *Daemon) prepareScheduledDispatchesContext(ctx context.Context, now time.Time) []*schedule.Task {
	return d.schedules.PrepareDispatches(ctx, now)
}

func (d *Daemon) dispatchScheduled(ctx context.Context, snapshot *schedule.Task, now time.Time) {
	d.schedules.Dispatch(ctx, snapshot, now)
}

func (d *Daemon) queueScheduledSession(ctx context.Context, snapshot *schedule.Task, now time.Time, s *session) {
	d.schedules.QueueSession(ctx, snapshot, now, s.meta.ID)
}

func (d *Daemon) scheduledClosures() []*session {
	ids := d.schedules.ScheduledClosureIDs()
	out := make([]*session, 0, len(ids))
	for _, id := range ids {
		if s, err := d.exact(id); err == nil {
			out = append(out, s)
		}
	}
	return out
}

func (d *Daemon) pruneTerminalTasks(ctx context.Context) int {
	return d.schedules.PruneTerminalTasks(ctx, d.retentionNowTime())
}

func (d *Daemon) launchScheduledSession(ctx context.Context, snapshot *schedule.Task) (*session, error) {
	var kind pb.Agent
	if snapshot.Spec.Target.Agent != "" {
		if spec, ok := FindAgent(snapshot.Spec.Target.Agent); ok {
			kind = spec.Kind
		}
	}
	var mode pb.ApprovalMode
	switch snapshot.Spec.Target.Mode {
	case "ask":
		mode = pb.ApprovalMode_APPROVAL_MODE_ASK
	case "auto":
		mode = pb.ApprovalMode_APPROVAL_MODE_AUTO
	case "full":
		mode = pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS
	}
	var orch *pb.OrchestratorSelection
	if o := snapshot.Spec.Target.Orchestrator; o != nil {
		orch = &pb.OrchestratorSelection{
			PlannerModel:   o.PlannerModel,
			PlannerEffort:  o.PlannerEffort,
			ExecutorModel:  o.ExecutorModel,
			ExecutorEffort: o.ExecutorEffort,
		}
	}
	runID := ""
	if snapshot.Active != nil {
		runID = snapshot.Active.ID
	}
	id, err := (scheduleSessions{d: d}).LaunchSession(ctx, schedules.LaunchRequest{
		TaskID:        snapshot.ID,
		RunID:         runID,
		SourceSession: snapshot.SourceSession,
		Target:        snapshot.Spec.Target,
		Agent:         kind,
		Mode:          mode,
		Orchestrator:  orch,
	})
	if err != nil {
		return nil, err
	}
	return d.exact(id)
}

type schedulesDiskFile struct {
	Version  int                       `json:"version"`
	Revision uint64                    `json:"revision"`
	Tasks    map[string]*schedule.Task `json:"tasks"`
}

func readSchedulesDisk(t *testing.T, d *Daemon) schedulesDiskFile {
	t.Helper()
	state := schedulesDiskFile{Version: 1, Tasks: map[string]*schedule.Task{}}
	b, err := os.ReadFile(filepath.Join(d.dir, "schedules.json"))
	if os.IsNotExist(err) {
		return state
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &state); err != nil {
		t.Fatal(err)
	}
	if state.Tasks == nil {
		state.Tasks = map[string]*schedule.Task{}
	}
	return state
}

func writeRawSchedulesDisk(t *testing.T, d *Daemon, fn func(tasks map[string]*schedule.Task)) {
	t.Helper()
	state := readSchedulesDisk(t, d)
	fn(state.Tasks)
	state.Revision++
	b, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(filepath.Join(d.dir, "schedules.json"), b); err != nil {
		t.Fatal(err)
	}
}

func editSchedulesDisk(t *testing.T, d *Daemon, fn func(tasks map[string]*schedule.Task)) {
	t.Helper()
	writeRawSchedulesDisk(t, d, fn)
	if err := d.schedules.Load(); err != nil {
		t.Fatal(err)
	}
}

func listScheduleTasks(t *testing.T, d *Daemon) map[string]*schedule.Task {
	t.Helper()
	raw, err := d.scheduleCommand(&pb.ScheduleRequest{Operation: "list"}, originLocal)
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Tasks []*schedule.Task `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	out := make(map[string]*schedule.Task, len(resp.Tasks))
	for _, task := range resp.Tasks {
		out[task.ID] = task
	}
	return out
}

func automaticPlan(t *schedule.Task) string {
	b, _ := json.Marshal([]any{t.Status, t.Reason, t.NextRunAt, t.Dispatches, t.LastCalendarDate})
	return string(b)
}

func requestManual(t *testing.T, h *harness, id string) {
	t.Helper()
	if _, err := h.d.scheduleCommand(&pb.ScheduleRequest{Operation: "run", TaskId: id}, originLocal); err != nil {
		t.Fatal(err)
	}
}
