package schedules

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

// Start launches the schedule loop and returns a stop function that waits for
// all in-flight dispatches and flushes dirty cursors before returning.
func (m *Manager) Start(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); m.runLoop(ctx) }()
	return func() { cancel(); <-done }
}

func (m *Manager) runLoop(ctx context.Context) {
	cleaning := map[string]bool{}
	var cleaningMu sync.Mutex
	var dispatches sync.WaitGroup
	defer func() {
		dispatches.Wait()
		m.flushDirtyCursors()
	}()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			for _, task := range m.PrepareDispatches(ctx, now.UTC()) {
				dispatches.Go(func() { m.Dispatch(ctx, task, now.UTC()) })
			}
			for _, sid := range m.ScheduledClosureIDs() {
				cleaningMu.Lock()
				if !cleaning[sid] {
					cleaning[sid] = true
					dispatches.Go(func() {
						defer func() { cleaningMu.Lock(); delete(cleaning, sid); cleaningMu.Unlock() }()
						if err := m.sessions.CloseScheduledSession(ctx, sid); err != nil {
							slog.Warn("close scheduled CLI", "err", errClass(err))
						}
					})
				}
				cleaningMu.Unlock()
			}
		}
	}
}

// ScheduledClosureIDs returns session IDs eligible for automatic scheduled closure.
func (m *Manager) ScheduledClosureIDs() []string {
	return m.sessions.ScheduledClosures(m.closureOutcomes())
}

func (m *Manager) taskNeedsTickWorkLocked(t *schedule.Task, now time.Time) bool {
	if HasPendingFollowups(t) || HasPendingFinishNotifications(t) {
		return true
	}
	if t.Active != nil {
		return t.Active.Status != "uncertain" && t.Active.Status != "dispatching"
	}
	if t.ManualRequest != nil || m.lateRuns[t.ID] != "" {
		return true
	}
	if t.Terminal() {
		return false
	}
	if until := t.Spec.Trigger.Until; until != nil && (now.After(*until) || (t.NextRunAt != nil && t.NextRunAt.After(*until))) {
		return true
	}
	return t.Status == "scheduled" && t.NextRunAt != nil && !now.Before(*t.NextRunAt)
}

func (m *Manager) refreshDueObservations(ctx context.Context, now time.Time) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	m.mu.Lock()
	ids := map[string]bool{}
	for _, task := range m.tasks {
		if task.ScopedSession != "" && (task.ManualRequest != nil || task.Status == "scheduled" && task.NextRunAt != nil && !now.Before(*task.NextRunAt)) {
			ids[task.ScopedSession] = true
		}
	}
	m.mu.Unlock()
	for id := range ids {
		if ctx.Err() != nil {
			return
		}
		_ = m.sessions.RefreshSession(ctx, id, false, now)
	}
}

func (m *Manager) refreshPendingBackground(ctx context.Context, now time.Time) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	m.mu.Lock()
	ids := map[string]bool{}
	for _, task := range m.tasks {
		if run := task.Active; run != nil && run.SessionID != "" && run.Status != "uncertain" && run.Status != "dispatching" {
			ids[run.SessionID] = true
		}
	}
	m.mu.Unlock()
	for id := range ids {
		if ctx.Err() != nil {
			return
		}
		_ = m.sessions.RefreshSession(ctx, id, true, now)
	}
}

func addTickQuery(queries map[string]SessionTickQuery, id string, scanAfter *uint64) {
	if id == "" {
		return
	}
	cur, ok := queries[id]
	if !ok {
		var cp *uint64
		if scanAfter != nil {
			v := *scanAfter
			cp = &v
		}
		queries[id] = SessionTickQuery{ScanAfter: cp}
		return
	}
	if scanAfter != nil {
		if cur.ScanAfter == nil || *scanAfter < *cur.ScanAfter {
			v := *scanAfter
			cur.ScanAfter = &v
			queries[id] = cur
		}
	}
}

// forEachTaskTickQueryLocked visits every session query required to advance t.
// Returning false stops iteration early and returns false.
func (m *Manager) forEachTaskTickQueryLocked(t *schedule.Task, fn func(id string, scanAfter *uint64) bool) bool {
	for i := range t.Runs {
		if pendingScheduledFollowup(&t.Runs[i]) {
			seq := t.Runs[i].AfterSeq
			if !fn(t.Runs[i].SessionID, &seq) {
				return false
			}
		}
	}
	if t.Active != nil && t.Active.Status != "uncertain" && t.Active.Status != "dispatching" {
		seq := t.Active.AfterSeq
		if !fn(t.Active.SessionID, &seq) {
			return false
		}
	} else if lateID := m.lateRuns[t.ID]; lateID != "" {
		for i := range t.Runs {
			if t.Runs[i].ID == lateID {
				seq := t.Runs[i].AfterSeq
				if !fn(t.Runs[i].SessionID, &seq) {
					return false
				}
				break
			}
		}
	}
	if t.ScopedSession != "" && (t.ManualRequest != nil || t.Status == "scheduled") {
		if !fn(t.ScopedSession, nil) {
			return false
		}
	}
	return true
}

func (m *Manager) taskTickQueriesCoveredLocked(t *schedule.Task, queries map[string]SessionTickQuery) bool {
	return m.forEachTaskTickQueryLocked(t, func(id string, scanAfter *uint64) bool {
		if id == "" {
			return true
		}
		q, ok := queries[id]
		if !ok {
			return false
		}
		return scanAfter == nil || (q.ScanAfter != nil && *q.ScanAfter <= *scanAfter)
	})
}

// PrepareDispatches advances active runs, followups,
// finish notifications, and due automatic/manual dispatches without holding
// m.mu across any call to Sessions.
func (m *Manager) PrepareDispatches(ctx context.Context, now time.Time) []*schedule.Task {
	m.refreshDueObservations(ctx, now)
	if ctx.Err() != nil {
		return nil
	}
	m.refreshPendingBackground(ctx, now)
	if ctx.Err() != nil {
		return nil
	}

	path, syncFn := m.sessions.StateFile()
	bgTimeout := m.sessions.Policy().BackgroundTimeout

	// Phase A: collect session inspection queries under m.mu.
	queries := map[string]SessionTickQuery{}
	m.mu.Lock()
	for _, t := range m.tasks {
		if !m.taskNeedsTickWorkLocked(t, now) {
			continue
		}
		m.forEachTaskTickQueryLocked(t, func(id string, scanAfter *uint64) bool {
			addTickQuery(queries, id, scanAfter)
			return true
		})
	}
	m.mu.Unlock()

	// Phase B: inspect sessions outside m.mu.
	var states map[string]SessionTickState
	if len(queries) > 0 {
		states = m.sessions.InspectSessions(queries)
	}

	// Phase C: advance task state under m.mu and batch-save.
	type pendingTaskSave struct {
		id       string
		prev     *schedule.Task
		late     string
		hadLate  bool
		dispatch bool
	}
	var dispatches []*schedule.Task
	var pending []pendingTaskSave
	var finishSpecs []FinishNotificationSpec
	visibleChanged := false
	anyCursorChanged := false

	m.mu.Lock()
	for _, t := range m.tasks {
		if !m.taskNeedsTickWorkLocked(t, now) {
			continue
		}
		if !m.taskTickQueriesCoveredLocked(t, queries) {
			continue
		}
		var prev *schedule.Task
		ensurePrev := func() {
			if prev == nil {
				prev = schedule.Clone(t)
			}
		}
		semantic, cursor, dispatch := false, false, false
		late, hadLate := m.lateRuns[t.ID]

		s1, c1 := m.watchFollowupsDetailed(t, ensurePrev, states)
		semantic = semantic || s1
		cursor = cursor || c1

		if t.Active != nil {
			s2, c2 := m.watchRunDetailed(t, now, bgTimeout, ensurePrev, states)
			semantic = semantic || s2
			cursor = cursor || c2
		} else {
			s2, c2 := m.reconfirmRunDetailed(t, now, bgTimeout, ensurePrev, states)
			semantic = semantic || s2
			cursor = cursor || c2
		}
		if t.Active == nil && !t.Terminal() {
			if until := t.Spec.Trigger.Until; until != nil && (now.After(*until) || t.NextRunAt != nil && t.NextRunAt.After(*until)) {
				ensurePrev()
				if expireSchedule(t, now) {
					semantic = true
				}
			}
		}
		if t.Active == nil && t.ManualRequest != nil {
			if m.lateRuns[t.ID] == "" && t.Status != "uncertain" {
				ensurePrev()
				var manualChanged bool
				dispatch, manualChanged = m.prepareManualDispatch(t, now, states)
				semantic = semantic || manualChanged
			}
		}
		if t.Status == "scheduled" && t.Active == nil && t.NextRunAt != nil && !now.Before(*t.NextRunAt) {
			ensurePrev()
			advanced := false
			lateSec := t.Spec.LateSeconds
			if lateSec == 0 {
				lateSec = 86400
			}
			if tr := t.Spec.Trigger; tr.Type == "interval" {
				interval := time.Duration(tr.IntervalSeconds) * time.Second
				latest := t.NextRunAt.Add(now.Sub(*t.NextRunAt) / interval * interval)
				if !latest.Equal(*t.NextRunAt) {
					t.NextRunAt = &latest
					advanced = true
				}
			}
			if tr := t.Spec.Trigger; tr.Type == "calendar" {
				latest := tr.LatestCalendar(now)
				if !latest.IsZero() && latest.After(*t.NextRunAt) {
					t.NextRunAt = &latest
					advanced = true
				}
			}
			if last := lastAutomaticRun(t); recurringTrigger(t.Spec.Trigger) && last != nil && last.ScheduledAt.Equal(*t.NextRunAt) {
				NextSchedule(t, now)
				semantic = true
			} else if now.Sub(*t.NextRunAt) > time.Duration(lateSec)*time.Second {
				run := schedule.Run{ID: newID(8), ScheduledAt: *t.NextRunAt, StartedAt: now, EndedAt: &now, Status: "skipped", Reason: "catch_up_window_expired"}
				t.Runs = AppendRun(t.Runs, run)
				NextSchedule(t, now)
				semantic = true
			} else if tr := t.Spec.Trigger; tr.Type == "calendar" && t.LastCalendarDate == CalendarDate(tr, *t.NextRunAt) {
				NextSchedule(t, now)
				semantic = true
			} else if t.Spec.Trigger.MaxRuns > 0 && t.Dispatches >= t.Spec.Trigger.MaxRuns {
				t.Status = "completed"
				t.NextRunAt = nil
				t.Reason = "run_limit_reached"
				semantic = true
			} else {
				var scopedSnap *SessionSnapshot
				if t.ScopedSession != "" {
					scopedSnap = states[t.ScopedSession].Snapshot
				}
				if err := restrictMCPTaskWithSnapshot(t, scopedSnap, false); t.ScopedSession != "" && err != nil {
					if !errors.Is(err, ErrModeObservationUnavailable) {
						t.Status, t.Reason = "paused", "agent_schedule_permissions_changed"
						if errors.Is(err, ErrMCPMinimumInterval) {
							t.Reason = "agent_schedule_interval_below_minimum"
						}
						semantic = true
					} else if advanced {
						semantic = true
					}
				} else {
					t.Active = &schedule.Run{ID: newID(8), RequestID: "schedule-" + newID(16), ScheduledAt: *t.NextRunAt, StartedAt: now, Status: "dispatching", TargetType: t.Spec.Target.Type, TaskTitle: t.Spec.Title, NotifyOnFinish: effectiveNotify(t.Spec.Notify) == "finish", NotificationSessionID: scheduleNotificationSession(t)}
					t.Status = "dispatching"
					t.Dispatches++
					if t.Spec.Trigger.Type == "calendar" {
						t.LastCalendarDate = CalendarDate(t.Spec.Trigger, t.Active.ScheduledAt)
					}
					dispatch = true
					semantic = true
				}
			}
		}
		for i := range t.Runs {
			if spec, ok := finishNotificationSpec(t.ID, &t.Runs[i]); ok {
				finishSpecs = append(finishSpecs, spec)
			}
		}
		if semantic {
			if prev == nil || !bytes.Equal(visibleTask(prev), visibleTask(t)) {
				touchTask(t, now)
				visibleChanged = true
			}
			pending = append(pending, pendingTaskSave{
				id:       t.ID,
				prev:     prev,
				late:     late,
				hadLate:  hadLate,
				dispatch: dispatch,
			})
		} else if cursor {
			anyCursorChanged = true
		}
	}

	saveFailed := false
	if len(pending) > 0 {
		if err := m.saveWithVisibilityLocked(path, syncFn, visibleChanged); err != nil {
			saveFailed = true
			if !fileReplaced(err) {
				for _, p := range pending {
					if p.prev != nil {
						m.tasks[p.id] = p.prev
					}
					if p.hadLate {
						m.lateRuns[p.id] = p.late
					} else {
						delete(m.lateRuns, p.id)
					}
				}
			} else {
				for _, p := range pending {
					if !p.dispatch {
						continue
					}
					if cur := m.tasks[p.id]; cur != nil && cur.Active != nil && cur.Active.Status == "dispatching" {
						m.uncertainDispatchLocked(cur, "could_not_persist_dispatch_result")
					}
				}
			}
			if anyCursorChanged && !m.cursorDirty {
				m.cursorDirty = true
				m.cursorDirtySince = now
			}
			logSaveSchedulesErr(err)
		} else {
			for _, p := range pending {
				if p.dispatch {
					dispatches = append(dispatches, schedule.Clone(m.tasks[p.id]))
				}
			}
		}
	} else {
		if anyCursorChanged && !m.cursorDirty {
			m.cursorDirty = true
			m.cursorDirtySince = now
		}
		if m.cursorDirty && !now.Before(m.cursorDirtySince.Add(m.cursorFlushIntervalOrDefault())) {
			if err := m.saveWithVisibilityLocked(path, syncFn, false); err != nil {
				logSaveSchedulesErr(err)
			}
		}
	}
	m.mu.Unlock()

	if saveFailed {
		return nil
	}
	// Phase D & E: deliver completion notices outside m.mu, then persist outcomes.
	if len(finishSpecs) > 0 {
		type appliedFinish struct {
			spec FinishNotificationSpec
			out  FinishNotificationOutcome
		}
		var outcomes []appliedFinish
		for _, spec := range finishSpecs {
			if out := m.sessions.EnsureFinishNotification(spec); out.Changed {
				outcomes = append(outcomes, appliedFinish{spec: spec, out: out})
			}
		}
		if len(outcomes) > 0 {
			m.mu.Lock()
			var finishPending []pendingTaskSave
			finishVisible := false
			for _, item := range outcomes {
				t := m.tasks[item.spec.TaskID]
				if t == nil {
					continue
				}
				for i := range t.Runs {
					if t.Runs[i].ID != item.spec.RunID {
						continue
					}
					prev := schedule.Clone(t)
					if applyFinishNotificationOutcome(&t.Runs[i], item.out) {
						if !bytes.Equal(visibleTask(prev), visibleTask(t)) {
							touchTask(t, now)
							finishVisible = true
						}
						finishPending = append(finishPending, pendingTaskSave{id: t.ID, prev: prev})
					}
					break
				}
			}
			if len(finishPending) > 0 {
				if err := m.saveWithVisibilityLocked(path, syncFn, finishVisible); err != nil {
					if !fileReplaced(err) {
						for _, p := range finishPending {
							if p.prev != nil {
								m.tasks[p.id] = p.prev
							}
						}
					}
					logSaveSchedulesErr(err)
				}
			}
			m.mu.Unlock()
		}
	}
	return dispatches
}

func (m *Manager) prepareManualDispatch(t *schedule.Task, now time.Time, states map[string]SessionTickState) (bool, bool) {
	if m.lateRuns[t.ID] != "" || t.Status == "uncertain" {
		return false, false
	}
	request := t.ManualRequest
	t.ManualRequest = nil
	run := schedule.Run{ID: newID(8), RequestID: request.RequestID, ScheduledAt: request.RequestedAt, StartedAt: now, Manual: true, RetryFailed: request.RetryFailed, Status: "dispatching", TargetType: t.Spec.Target.Type, TaskTitle: t.Spec.Title, NotifyOnFinish: effectiveNotify(t.Spec.Notify) == "finish", NotificationSessionID: scheduleNotificationSession(t)}
	late := t.Spec.LateSeconds
	if late == 0 {
		late = 86400
	}
	switch {
	case t.Status == "failed" && !(request.RetryFailed && OneShotTrigger(t.Spec.Trigger)) || t.Terminal():
		run.Status, run.Reason = "skipped", "task_"+t.Status+"_before_manual_dispatch"
	case now.Sub(request.RequestedAt) > time.Duration(late)*time.Second:
		run.Status, run.Reason = "skipped", "catch_up_window_expired"
	case t.Spec.Trigger.Until != nil && now.After(*t.Spec.Trigger.Until):
		run.Status, run.Reason = "skipped", "until_reached"
	default:
		if t.ScopedSession != "" {
			if err := restrictMCPTaskWithSnapshot(t, states[t.ScopedSession].Snapshot, false); err != nil {
				if errors.Is(err, ErrModeObservationUnavailable) {
					t.ManualRequest = request
					return false, false
				}
				run.Status, run.Reason = "failed", "agent_schedule_permissions_changed"
				if errors.Is(err, ErrMCPMinimumInterval) {
					run.Reason = "agent_schedule_interval_below_minimum"
				}
			}
		}
	}
	if run.Status != "dispatching" {
		run.EndedAt = &now
		t.Runs = AppendRun(t.Runs, run)
		return false, true
	}
	t.Active = &run
	return true, true
}

// Dispatch launches/locates the target session and queues the scheduled message.
func (m *Manager) Dispatch(ctx context.Context, snapshot *schedule.Task, now time.Time) {
	if err := ctx.Err(); err != nil {
		return
	}
	target := snapshot.Spec.Target
	var kind pb.Agent
	var mode pb.ApprovalMode
	if target.Type != "resume_session" {
		kind, _ = m.sessions.FindAgent(target.Agent)
		mode, _ = scheduleMode(target.Mode)
	}
	sessionID, err := m.sessions.LaunchSession(ctx, LaunchRequest{
		TaskID:        snapshot.ID,
		RunID:         snapshot.Active.ID,
		SourceSession: snapshot.SourceSession,
		Target:        target,
		Agent:         kind,
		Mode:          mode,
		Orchestrator:  pbOrchFromSchedule(target.Orchestrator),
	})
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		if isAgentDisabled(err) {
			m.pauseDisabledAgentDispatch(ctx, snapshot, now)
			return
		}
		m.finishDispatch(ctx, snapshot, now, "could_not_start_session: "+err.Error(), nil)
		return
	}
	m.QueueSession(ctx, snapshot, now, sessionID)
}

// QueueSession resumes (if needed), persists session identity before queueing,
// and delivers the scheduled input without holding session locks across m.mu.
func (m *Manager) QueueSession(ctx context.Context, snapshot *schedule.Task, now time.Time, sessionID string) {
	if ctx.Err() != nil {
		return
	}
	after, releaseDispatch, err := m.sessions.PrepareDispatch(ctx, sessionID, snapshot.Spec.Target.Type == "resume_session")
	if ctx.Err() != nil {
		if releaseDispatch != nil {
			releaseDispatch()
		}
		return
	}
	if err != nil {
		m.finishDispatch(ctx, snapshot, now, "could_not_start_session: "+err.Error(), nil)
		return
	}
	defer releaseDispatch()

	path, syncFn := m.sessions.StateFile()
	m.mu.Lock()
	t := m.dispatchingTaskLocked(snapshot)
	if t == nil || ctx.Err() != nil {
		m.mu.Unlock()
		return
	}
	t.Active.SessionID, t.Active.AfterSeq, t.Active.StartSeq = sessionID, after, after
	touchTask(t, now)
	if err := m.saveLocked(path, syncFn); err != nil {
		m.uncertainDispatchLocked(t, "could_not_persist_execution")
		m.mu.Unlock()
		logSaveExecutionErr(snapshot.ID, err)
		return
	}
	m.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	origin := &pb.Origin{
		Kind:            pb.OriginKind_ORIGIN_KIND_SYSTEM,
		RequestId:       snapshot.Active.RequestID,
		ScheduledTaskId: snapshot.ID,
		ScheduledRunId:  snapshot.Active.ID,
	}
	accepted, aborted, err := m.sessions.EnqueueInput(sessionID, snapshot.Spec.Message, snapshot.Active.RequestID, origin)
	if aborted {
		return
	}
	reason := ""
	if !accepted {
		reason = "could_not_queue_message"
	}
	m.finishDispatch(ctx, snapshot, now, reason, err)
}

func (m *Manager) dispatchingTaskLocked(snapshot *schedule.Task) *schedule.Task {
	t := m.tasks[snapshot.ID]
	if t == nil || t.Active == nil || t.Active.ID != snapshot.Active.ID || t.Active.Status != "dispatching" {
		return nil
	}
	return t
}

func (m *Manager) uncertainDispatchLocked(t *schedule.Task, reason string) {
	if t.Active.Manual {
		m.endScheduledRun(t, time.Now().UTC(), "uncertain", reason)
		return
	}
	t.Active.Status = "uncertain"
	t.Active.Reason = reason
	t.NextRunAt = nil
	if t.Status != "paused" && t.Status != "cancelled" {
		t.Status, t.Reason = "uncertain", reason
	}
}

func (m *Manager) pauseDisabledAgentDispatch(ctx context.Context, snapshot *schedule.Task, now time.Time) {
	path, syncFn := m.sessions.StateFile()
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.dispatchingTaskLocked(snapshot)
	if t == nil || ctx.Err() != nil {
		return
	}
	reason := "agent_disabled:" + t.Spec.Target.Agent
	m.endScheduledRun(t, now, "skipped", reason)
	if t.Status != "cancelled" {
		t.Status = "paused"
		t.Reason = reason
		t.NextRunAt = nil
	}
	touchTask(t, now)
	if err := m.saveLocked(path, syncFn); err != nil {
		if t.Active != nil {
			m.uncertainDispatchLocked(t, "could_not_persist_dispatch_result")
		}
		logSaveDisabledAgentPauseErr(t.ID, err)
	}
}

func (m *Manager) finishDispatch(ctx context.Context, snapshot *schedule.Task, now time.Time, reason string, deliveryErr error) {
	path, syncFn := m.sessions.StateFile()
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.dispatchingTaskLocked(snapshot)
	if t == nil || ctx.Err() != nil {
		return
	}
	run := t.Active
	if reason != "" {
		m.endScheduledRun(t, now, "failed", reason)
	} else {
		run.Status, run.Reason = "queued", ""
		if deliveryErr != nil {
			run.Reason = "message queued, but event recording failed; do not send another copy"
		}
		if !run.Manual && t.Status != "paused" && t.Status != "cancelled" {
			t.Status, t.Reason = run.Status, run.Reason
		}
	}
	if !run.Manual {
		t.NextRunAt = nil
	}
	touchTask(t, now)
	if err := m.saveLocked(path, syncFn); err != nil {
		if t.Active != nil {
			m.uncertainDispatchLocked(t, "could_not_persist_dispatch_result")
		}
		logSaveDispatchResultErr(t.ID, err)
	}
}

// FailSessionPublication translates an unpublishable scheduled conversation
// into a durable execution failure. Called outside session locks.
func (m *Manager) FailSessionPublication(sessionID, taskID, runID, reason string) error {
	path, syncFn := m.sessions.StateFile()
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tasks[taskID]
	if t == nil || runID == "" {
		return nil
	}
	now := time.Now().UTC()
	if run := t.Active; run != nil && run.ID == runID && (run.SessionID == "" || run.SessionID == sessionID) {
		run.SessionID = sessionID
		m.endScheduledRun(t, now, "failed", reason)
		touchTask(t, now)
		return m.saveLocked(path, syncFn)
	}
	for i := range t.Runs {
		run := &t.Runs[i]
		if run.ID != runID || run.SessionID != "" && run.SessionID != sessionID {
			continue
		}
		if run.SessionID != sessionID || run.Status != "failed" || run.Reason != reason {
			run.SessionID = sessionID
			run.Status, run.Reason = "failed", reason
			if run.EndedAt == nil {
				run.EndedAt = &now
			}
			if !run.Manual && t.Status != "cancelled" {
				t.Status, t.Reason, t.NextRunAt = "failed", reason, nil
				if t.Active != nil {
					t.Status = "paused"
				}
			}
			touchTask(t, now)
		}
		return m.saveLocked(path, syncFn)
	}
	return nil
}
