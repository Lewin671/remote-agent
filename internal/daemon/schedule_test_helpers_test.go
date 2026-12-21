package daemon

import (
	"context"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/daemon/schedules"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

type takenOverScheduleView = schedules.TakenOverScheduleView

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

func (d *Daemon) loadSchedules() error { return d.schedulesMgr().Load() }

func (d *Daemon) startScheduleLoop(ctx context.Context) func() { return d.schedulesMgr().Start(ctx) }

func (d *Daemon) publishedScheduleRevision() uint64 { return d.schedulesMgr().PublishedRevision() }

func (d *Daemon) scheduleCommand(q *pb.ScheduleRequest, origin *pb.Origin) ([]byte, error) {
	return d.schedulesMgr().Execute(context.Background(), q, origin, "")
}

func (d *Daemon) scheduleCommandScoped(q *pb.ScheduleRequest, origin *pb.Origin, scope string) ([]byte, error) {
	return d.schedulesMgr().Execute(context.Background(), q, origin, scope)
}

func (d *Daemon) scheduleCommandScopedContext(ctx context.Context, q *pb.ScheduleRequest, origin *pb.Origin, scope string) ([]byte, error) {
	return d.schedulesMgr().Execute(ctx, q, origin, scope)
}

func (d *Daemon) prepareScheduledDispatches(now time.Time) []*schedule.Task {
	return d.schedulesMgr().PrepareDispatches(context.Background(), now)
}

func (d *Daemon) prepareScheduledDispatchesContext(ctx context.Context, now time.Time) []*schedule.Task {
	return d.schedulesMgr().PrepareDispatches(ctx, now)
}

func (d *Daemon) dispatchScheduled(ctx context.Context, snapshot *schedule.Task, now time.Time) {
	d.schedulesMgr().Dispatch(ctx, snapshot, now)
}

func (d *Daemon) queueScheduledSession(ctx context.Context, snapshot *schedule.Task, now time.Time, s *session) {
	d.schedulesMgr().QueueSession(ctx, snapshot, now, s.meta.ID)
}

func (d *Daemon) scheduledClosures() []*session {
	ids := d.schedulesMgr().ScheduledClosureIDs()
	out := make([]*session, 0, len(ids))
	for _, id := range ids {
		if s, err := d.exact(id); err == nil {
			out = append(out, s)
		}
	}
	return out
}

func (d *Daemon) pruneTerminalTasks(ctx context.Context) int {
	return d.schedulesMgr().PruneTerminalTasks(ctx, d.retentionNowTime())
}

func (d *Daemon) nextSchedule(t *schedule.Task, now time.Time) { schedules.NextSchedule(t, now) }

func (d *Daemon) endScheduledRun(t *schedule.Task, now time.Time, status, reason string) {
	d.schedulesMgr().EndRun(t, now, status, reason)
}

func (d *Daemon) saveSchedulesLocked() error { return d.schedulesMgr().Save() }

func (d *Daemon) saveSchedulesWithVisibilityLocked(recomputeVisible bool) error {
	return d.schedulesMgr().SaveWithVisibility(recomputeVisible)
}

func (d *Daemon) restrictMCPTask(t *schedule.Task, freeze bool) error {
	return d.schedulesMgr().RestrictMCPTask(t, freeze)
}

func (d *Daemon) prepareSchedule(ctx context.Context, t *schedule.Task, now time.Time) error {
	return d.schedulesMgr().PrepareSchedule(ctx, t, now)
}

func (d *Daemon) watchScheduledRun(t *schedule.Task, now time.Time) bool {
	return d.schedulesMgr().WatchRun(t, now)
}

func (d *Daemon) reconfirmScheduledRun(t *schedule.Task, now time.Time) bool {
	return d.schedulesMgr().ReconfirmRun(t, now)
}

func (d *Daemon) finishScheduledNotification(taskID string, run *schedule.Run) bool {
	return d.schedulesMgr().FinishNotification(taskID, run)
}

func (d *Daemon) scheduleTasksMap() map[string]*schedule.Task {
	var out map[string]*schedule.Task
	d.schedulesMgr().Edit(func(tasks map[string]*schedule.Task, _ map[string]string) {
		out = tasks
	})
	return out
}

func (d *Daemon) scheduleLateRunsMap() map[string]string {
	var out map[string]string
	d.schedulesMgr().Edit(func(_ map[string]*schedule.Task, lateRuns map[string]string) {
		out = lateRuns
	})
	return out
}

func (d *Daemon) sessionHasScheduledRun(id string) bool {
	snap, unpin, err := (scheduleSessions{d: d}).PinSession(id, false, false)
	if err != nil {
		return false
	}
	unpin()
	return d.schedulesMgr().SessionHasScheduledRun(snap)
}

func (d *Daemon) finishScheduledDispatch(ctx context.Context, snapshot *schedule.Task, now time.Time, reason string, deliveryErr error) {
	d.schedulesMgr().FinishDispatch(ctx, snapshot, now, reason, deliveryErr)
}

func (d *Daemon) scheduleLoop(ctx context.Context) {
	d.schedulesMgr().RunLoop(ctx)
}

func (d *Daemon) launchScheduledSession(ctx context.Context, snapshot *schedule.Task) (*session, error) {
	id, err := d.schedulesMgr().LaunchTask(ctx, snapshot)
	if err != nil {
		return nil, err
	}
	return d.exact(id)
}
