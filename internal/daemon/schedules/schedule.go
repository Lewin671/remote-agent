package schedules

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/protocol"
	"github.com/Lewin671/remote-agent/internal/schedule"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/proto"
)

var errUnreadableTasks = errors.New("cannot load scheduled tasks; refusing to discard them")

// The schedule lock covers mutations, never session launch or input delivery. A durable
// dispatching record is written before any effect. After a crash there we
// report uncertainty instead of repeating an operation that may have run.
func (m *Manager) Load() error {
	path, syncFn := m.sessions.StateFile()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tasks = map[string]*schedule.Task{}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var state struct {
		Version  int                       `json:"version"`
		Revision uint64                    `json:"revision"`
		Tasks    map[string]*schedule.Task `json:"tasks"`
	}
	if json.Unmarshal(b, &state) != nil || state.Version != 1 {
		return errUnreadableTasks
	}
	repeats, err := afterTurnRepeats(b)
	if err != nil {
		return err
	}
	for id, t := range state.Tasks {
		if t == nil || t.ID != id || t.Revision == 0 {
			return errors.New("invalid scheduled task state")
		}
	}
	m.revision = state.Revision
	m.visible = VisibleSchedules(state.Tasks)
	m.cursorDirty = false
	m.cursorDirtySince = time.Time{}
	for id, t := range state.Tasks {
		m.tasks[id] = t
		now := time.Now().UTC()
		if t.Spec.Trigger.Type == "after_turn" {
			replaceAfterTurn(t, repeats[id], now)
			touchTask(t, now)
		}
		if t.Active != nil && t.Active.Status == "dispatching" {
			manual := t.Active.Manual
			m.endScheduledRun(t, now, "uncertain", "daemon_restarted_during_dispatch")
			if !manual {
				t.Status, t.Reason, t.NextRunAt = "uncertain", "daemon_restarted_during_dispatch", nil
			}
			touchTask(t, now)
		}
	}
	return m.saveLocked(path, syncFn)
}

func logSaveSchedulesErr(err error) {
	slog.Error("save scheduled tasks", "err", errClass(err))
}

func logSaveExecutionErr(taskID string, err error) {
	slog.Error("save scheduled execution", "task", taskID, "err", errClass(err))
}

func logSaveDisabledAgentPauseErr(taskID string, err error) {
	slog.Error("save disabled-agent scheduled pause", "task", taskID, "err", errClass(err))
}

func logSaveDispatchResultErr(taskID string, err error) {
	slog.Error("save scheduled dispatch result", "task", taskID, "err", errClass(err))
}

const (
	MaxNonTerminalTasks              = 100
	MaxScheduledTasks                = 1000     // creation admission only; includes terminal records
	maxScheduleDefinitionGrowthBytes = 64 << 10 // added serialized Spec bytes per request
)

var errScheduleRequestTooLarge = errors.New("task request is too large")

func scheduleAdmissionCapacityError() error {
	return outcome.FinalError(domainError(ErrorKindResourceExhausted, errScheduleRequestTooLarge))
}

// Only definition-changing requests pay this budget. Count normalized JSON
// bytes (including escaping), never history, execution state or the whole file.
// Existing oversized definitions may be reduced or edited within the same
// incremental allowance. Storage saves and startup must not call this helper.
func checkScheduleDefinitionGrowth(before *schedule.Spec, after schedule.Spec) error {
	next, err := json.Marshal(after)
	if err != nil {
		return err
	}
	previousBytes := 0
	if before != nil {
		previous, err := json.Marshal(before)
		if err != nil {
			return err
		}
		previousBytes = len(previous)
	}
	if len(next)-previousBytes > maxScheduleDefinitionGrowthBytes {
		return scheduleAdmissionCapacityError()
	}
	return nil
}

func (m *Manager) nonTerminalTasksLocked() int {
	count := 0
	for _, t := range m.tasks {
		if !t.Terminal() {
			count++
		}
	}
	return count
}

func scheduleCapacityError() error {
	return outcome.FinalError(domainError(ErrorKindResourceExhausted, errors.New("daemon has reached the 100 non-terminal scheduled task limit")))
}

func touchTask(t *schedule.Task, now time.Time) { t.Revision++; t.UpdatedAt = now }

func pauseTask(t *schedule.Task) {
	t.Status, t.Reason, t.ManualRequest = "paused", "user_paused", nil
}

// AppendRun appends run to runs, keeping at most the 100 most recent entries.
func AppendRun(runs []schedule.Run, run schedule.Run) []schedule.Run {
	runs = append(runs, run)
	if len(runs) > 100 {
		runs = runs[len(runs)-100:]
	}
	return runs
}

func isKnownTaskMutationOp(op string) bool {
	switch op {
	case "update", "pause", "cancel", "resume", "run":
		return true
	default:
		return false
	}
}

func requiresScheduleAdmission(operation string) bool {
	switch operation {
	case "create", "update", "resume", "run", "notify_user":
		return true
	default:
		return false
	}
}

func revisionConflict() error {
	return outcome.FinalError(domainError(ErrorKindAborted, &protocol.RevisionConflictError{Message: "scheduled task changed; reload before editing"}))
}

func isTakeoverScheduleOp(op string) bool {
	return op == "resume" || op == "run" || op == "update"
}

func clearsLateRunOp(op string) bool {
	return op != "pause" && op != "run"
}

type executeRetry uint8

const (
	retryNone executeRetry = iota
	retryTaskRevision
	retryStaleAdmission
)

func (m *Manager) admitBound(q *pb.ScheduleRequest, scope string) (*SessionSnapshot, func() bool, error) {
	if scope != "" {
		if requiresScheduleAdmission(q.Operation) {
			snap, valid, err := m.sessions.AdmitSession(q.Operation, scope, true)
			if errors.Is(err, agent.ErrNotFound) {
				return nil, nil, mcpScheduleDenied()
			}
			return snap, valid, err
		}
		snap, unpin, err := m.sessions.PinSession(scope, true)
		if err != nil {
			return nil, nil, mcpScheduleDenied()
		}
		unpin()
		return snap, nil, nil
	}
	if q.SessionId != "" && requiresScheduleAdmission(q.Operation) {
		return m.sessions.AdmitSession(q.Operation, q.SessionId, false)
	}
	return nil, nil, nil
}

// Execute handles one Schedule RPC operation.
func (m *Manager) Execute(ctx context.Context, q *pb.ScheduleRequest, origin *pb.Origin, scope string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if scope != "" && scope != q.SessionId {
		return nil, mcpScheduleDenied()
	}
	if q.Operation == "notify_user" {
		if scope == "" {
			return nil, outcome.FinalError(errors.New("notify_user requires a bound session MCP"))
		}
		return m.notifyScheduled(q, scope)
	}
	if q.Operation == "mcp_ready" {
		if scope == "" {
			return nil, outcome.FinalError(errors.New("mcp_ready requires a bound session MCP"))
		}
		if err := m.sessions.MarkMCPReady(scope); err != nil {
			return nil, mcpScheduleDenied()
		}
		return []byte("{}"), nil
	}
	// Verify bound session existence early (before slow validation I/O), and
	// refresh native mode observation for admission-gated MCP operations.
	var hintSnap *SessionSnapshot
	if scope != "" {
		if requiresScheduleAdmission(q.Operation) {
			if err := m.sessions.RefreshSession(ctx, scope, false, time.Now()); err != nil {
				if errors.Is(err, agent.ErrNotFound) {
					return nil, mcpScheduleDenied()
				}
				return nil, err
			}
		}
		snap, unpin, err := m.sessions.PinSession(scope, true)
		if err != nil {
			return nil, mcpScheduleDenied()
		}
		unpin()
		hintSnap = snap
	} else if q.SessionId != "" && requiresScheduleAdmission(q.Operation) {
		snap, unpin, err := m.sessions.PinSession(q.SessionId, false)
		if err != nil {
			return nil, err
		}
		unpin()
		hintSnap = snap
	}

	path, syncFn := m.sessions.StateFile()
	policy := m.sessions.Policy()
	var lastRetry executeRetry
	for attempt := 0; attempt < 3; attempt++ {
		// Slow validation I/O (directory Stat, CLI model/arg validation) runs outside m.mu and BEFORE admission so the admitted
		// snapshot reflects the freshest session state at commit time.
		pf, releasePins := m.prefetchRequest(ctx, q, origin, scope, hintSnap, policy)
		if err := ctx.Err(); err != nil {
			releasePins()
			return nil, err
		}
		boundSnap, boundValid, err := m.admitBound(q, scope)
		if err != nil {
			releasePins()
			return nil, err
		}
		res, retry, err := m.executeAdmitted(q, origin, scope, boundSnap, boundValid, pf, path, syncFn, policy)
		releasePins()
		if retry == retryNone {
			return res, err
		}
		lastRetry = retry
		if boundSnap != nil {
			hintSnap = boundSnap
		}
	}
	if lastRetry == retryStaleAdmission {
		return nil, domainError(ErrorKindUnavailable, ErrModeObservationUnavailable)
	}
	return nil, revisionConflict()
}

// Only these fields remain visible to the original MCP after user takeover.
type TakenOverScheduleView struct {
	ID          string             `json:"id"`
	Title       string             `json:"title"`
	Status      string             `json:"status"`
	NextRunAt   *time.Time         `json:"next_run_at,omitempty"`
	Takeover    *schedule.Takeover `json:"takeover"`
	MCPReadOnly bool               `json:"mcp_read_only"`
}

func (m *Manager) executeAdmitted(q *pb.ScheduleRequest, origin *pb.Origin, scope string, boundSnap *SessionSnapshot, boundValid func() bool, pf *schedulePrefetch, path string, syncFn func(string) error, policy Policy) ([]byte, executeRetry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tasks == nil {
		m.tasks = map[string]*schedule.Task{}
	}
	if requiresScheduleAdmission(q.Operation) && boundValid != nil && !boundValid() {
		return nil, retryStaleAdmission, nil
	}
	if scope != "" && requiresScheduleAdmission(q.Operation) && m.sessionHasScheduledRunLocked(boundSnap) {
		return nil, retryNone, outcome.FinalError(domainError(ErrorKindPermissionDenied, errors.New("MCP cannot create, update, resume or run tasks during a scheduled execution")))
	}
	now := time.Now().UTC()
	if q.Operation == "list" {
		tasks := make([]*schedule.Task, 0, len(m.tasks))
		for _, t := range m.tasks {
			if q.TaskId != "" && t.ID != q.TaskId {
				continue
			}
			if scope != "" {
				if t.Takeover != nil && t.Takeover.Session == scope {
					tasks = append(tasks, t)
					continue
				}
				if t.ScopedSession != scope || t.SourceSession != scope {
					continue
				}
			}
			tasks = append(tasks, t)
		}
		if q.TaskId != "" && len(tasks) == 0 {
			return nil, retryNone, outcome.FinalError(agent.ErrNotFound)
		}
		sort.Slice(tasks, func(i, j int) bool {
			if tasks[i].CreatedAt.Equal(tasks[j].CreatedAt) {
				return tasks[i].ID < tasks[j].ID
			}
			return tasks[i].CreatedAt.Before(tasks[j].CreatedAt)
		})
		views := make([]any, 0, len(tasks))
		for _, task := range tasks {
			if scope != "" && task.Takeover != nil && task.Takeover.Session == scope {
				views = append(views, TakenOverScheduleView{
					ID: task.ID, Title: task.Spec.Title, Status: task.Status,
					NextRunAt: task.NextRunAt, Takeover: task.Takeover, MCPReadOnly: true,
				})
			} else {
				views = append(views, task)
			}
		}
		b, err := json.Marshal(struct {
			Tasks []any `json:"tasks"`
		}{views})
		return b, retryNone, err
	}
	if q.Operation == "create" {
		if len(q.SpecJson) > 64<<10 || len(q.RequestId) > 256 {
			return nil, retryNone, outcome.FinalError(errScheduleRequestTooLarge)
		}
		spec, err := schedule.DecodeSpec(q.SpecJson)
		if err != nil {
			return nil, retryNone, outcome.FinalError(err)
		}
		b, _ := json.Marshal(spec)
		sum := sha256.Sum256(append(append(b, 0), []byte(q.SessionId)...))
		hash := hex.EncodeToString(sum[:])
		key := ""
		if q.RequestId != "" {
			key = origin.DeviceId + ":" + q.RequestId
			if scope != "" {
				key = "mcp:" + scope + ":" + q.RequestId
			}
		}
		if key != "" {
			for _, t := range m.tasks {
				if t.CreationKey == key {
					if scope != "" && (t.ScopedSession != scope || t.SourceSession != scope) {
						return nil, retryNone, mcpTaskAccessDenied(t, scope)
					}
					if t.CreationHash != hash {
						return nil, retryNone, outcome.FinalError(errors.New("creation key already belongs to a different task"))
					}
					raw, err := json.Marshal(t)
					return raw, retryNone, err
				}
			}
		}
		t := &schedule.Task{ID: newID(16), Revision: 1, Spec: spec, CreatedAt: now, UpdatedAt: now, SourceSession: q.SessionId, Source: "local", CreationKey: key, CreationHash: hash}
		if scope != "" {
			t.Source, t.ScopedSession = "agent", scope
			if err := restrictMCPTaskWithSnapshot(t, boundSnap, true); err != nil {
				return nil, retryNone, err
			}
		}
		if origin.Kind == pb.OriginKind_ORIGIN_KIND_CLIENT {
			t.Source = "client"
		}
		if retry, err := m.prepareTaskFromPrefetch(t, now, pf, boundSnap, policy); retry {
			return nil, retryStaleAdmission, nil
		} else if err != nil {
			return nil, retryNone, err
		}
		if scope != "" {
			// Before the capacity checks: a retry adds nothing.
			if same := m.sameUnfinishedTaskLocked(t); same != nil {
				raw, err := json.Marshal(same)
				return raw, retryNone, err
			}
		}
		var evicted []*schedule.Task
		restoreEvicted := func() {
			for _, old := range evicted {
				m.tasks[old.ID] = old
			}
		}
		if len(m.tasks) >= MaxScheduledTasks {
			evicted = m.evictExpiredTerminalTasksLocked(now, policy.RetentionAge, len(m.tasks)-MaxScheduledTasks+1)
		}
		if len(m.tasks) >= MaxScheduledTasks {
			restoreEvicted()
			return nil, retryNone, scheduleAdmissionCapacityError()
		}
		if m.nonTerminalTasksLocked() >= MaxNonTerminalTasks {
			restoreEvicted()
			return nil, retryNone, scheduleCapacityError()
		}
		if err := checkScheduleDefinitionGrowth(nil, t.Spec); err != nil {
			restoreEvicted()
			return nil, retryNone, err
		}
		m.tasks[t.ID] = t
		if err := m.saveLocked(path, syncFn); err != nil {
			if !fileReplaced(err) {
				delete(m.tasks, t.ID)
				restoreEvicted()
			}
			return nil, retryNone, fmt.Errorf("could not persist scheduled task: %w", err)
		}
		raw, err := json.Marshal(t)
		return raw, retryNone, err
	}
	t, ok := m.tasks[q.TaskId]
	if !ok {
		return nil, retryNone, outcome.FinalError(agent.ErrNotFound)
	}
	if scope != "" && (t.ScopedSession != scope || t.SourceSession != scope) {
		return nil, retryNone, mcpTaskAccessDenied(t, scope)
	}
	if q.Operation == "get" {
		raw, err := json.Marshal(t)
		return raw, retryNone, err
	}
	if t.Status == "cancelled" && (q.Operation == "pause" || q.Pause) {
		return nil, retryNone, outcome.FinalError(errors.New("cancelled tasks cannot be paused"))
	}
	if q.ExpectedRevision != 0 && q.ExpectedRevision != t.Revision {
		return nil, retryNone, revisionConflict()
	}
	var updateSpec schedule.Spec
	if q.Operation == "update" {
		if len(q.SpecJson) > 64<<10 {
			return nil, retryNone, outcome.FinalError(errScheduleRequestTooLarge)
		}
		var err error
		updateSpec, err = schedule.DecodeSpec(q.SpecJson)
		if err != nil {
			return nil, retryNone, outcome.FinalError(err)
		}
		if onlyScheduleTitleOrNotifyChanged(t.Spec, updateSpec) {
			if err := validateScheduleTitle(updateSpec.Title); err != nil {
				return nil, retryNone, err
			}
			if err := validateScheduleNotify(updateSpec.Notify); err != nil {
				return nil, retryNone, err
			}
			if scope != "" {
				if err := restrictMCPTaskWithSnapshot(schedule.Clone(t), boundSnap, true); err != nil {
					return nil, retryNone, err
				}
			}
			if err := checkScheduleDefinitionGrowth(&t.Spec, updateSpec); err != nil {
				return nil, retryNone, err
			}
			prev := schedule.Clone(t)
			notifyChanged := effectiveNotify(t.Spec.Notify) != effectiveNotify(updateSpec.Notify)
			t.Spec.Title, t.Spec.Notify = updateSpec.Title, updateSpec.Notify
			if q.Pause {
				pauseTask(t)
				if prev.Terminal() && m.nonTerminalTasksLocked() > MaxNonTerminalTasks {
					m.tasks[t.ID] = prev
					return nil, retryNone, scheduleCapacityError()
				}
			}
			if scope == "" && (notifyChanged || q.Pause) {
				takeOverScheduledTask(t, origin)
			}
			touchTask(t, now)
			if err := m.saveLocked(path, syncFn); err != nil {
				if !fileReplaced(err) {
					m.tasks[t.ID] = prev
				}
				return nil, retryNone, fmt.Errorf("could not persist scheduled task: %w", err)
			}
			raw, err := json.Marshal(t)
			return raw, retryNone, err
		}
	}
	// If another operation modified this task or its lateRun between prefetch
	// and locking m.mu, re-run prefetch once against the latest state.
	if isKnownTaskMutationOp(q.Operation) && q.Operation != "run" && pf != nil && (pf.revision != t.Revision || pf.lateRunID != m.lateRuns[t.ID]) {
		return nil, retryTaskRevision, nil
	}
	lateRun := m.lateRuns[t.ID]
	var lateStates map[string]SessionTickState
	if pf != nil {
		lateStates = pf.lateStates
	}
	if before := schedule.Clone(t); isKnownTaskMutationOp(q.Operation) && q.Operation != "run" && m.reconfirmRunWithStates(t, now, policy.BackgroundTimeout, lateStates) {
		touchTask(t, now)
		if err := m.saveLocked(path, syncFn); err != nil {
			if !fileReplaced(err) {
				m.tasks[t.ID] = before
				m.lateRuns[t.ID] = lateRun
			}
			return nil, retryNone, fmt.Errorf("could not persist scheduled task: %w", err)
		}
	}
	prev := schedule.Clone(t)
	switch q.Operation {
	case "update":
		if t.Active != nil {
			return nil, retryNone, outcome.FinalError(errors.New("wait for the active execution before replacing the task definition"))
		}
		spec := updateSpec
		if !sameIntervalTiming(t.Spec.Trigger, spec.Trigger) {
			t.IntervalPhase = nil
		} else if t.Spec.Trigger.Type == "interval" && t.IntervalPhase == nil {
			phase := intervalPhase(t)
			t.IntervalPhase = &phase
		}
		t.Spec = spec
		if q.SessionId != "" {
			t.SourceSession = q.SessionId
		}
		if scope != "" {
			if err := restrictMCPTaskWithSnapshot(t, boundSnap, true); err != nil {
				m.tasks[t.ID] = prev
				return nil, retryNone, err
			}
		}
		if retry, err := m.prepareTaskFromPrefetch(t, now, pf, boundSnap, policy); retry {
			m.tasks[t.ID] = prev
			return nil, retryStaleAdmission, nil
		} else if err != nil {
			m.tasks[t.ID] = prev
			return nil, retryNone, err
		}
		if err := checkScheduleDefinitionGrowth(&prev.Spec, t.Spec); err != nil {
			m.tasks[t.ID] = prev
			return nil, retryNone, err
		}
		if t.Spec.Trigger.Type == "interval" {
			at := nextInterval(t, now)
			t.NextRunAt = &at
			expireSchedule(t, now)
		}
		// Through MCP an update carries only what changes, so editing a paused
		// task must not start it again; resuming is its own operation.
		if scope != "" && prev.Status == "paused" && t.Status == "scheduled" && prev.Reason != "no_upcoming_calendar_occurrence" {
			t.Status, t.Reason = "paused", "user_paused"
		}
		if q.Pause {
			pauseTask(t)
		}
	case "pause":
		pauseTask(t)
	case "cancel":
		t.Status = "cancelled"
		t.Reason = "user_cancelled"
		t.ManualRequest = nil
		t.NextRunAt = nil
	case "resume":
		if scope != "" {
			if err := restrictMCPTaskWithSnapshot(t, boundSnap, false); err != nil {
				return nil, retryNone, err
			}
		}
		if t.Status != "paused" && t.Status != "failed" && t.Status != "uncertain" {
			return nil, retryNone, outcome.FinalError(errors.New("only paused, failed or uncertain tasks can be resumed"))
		}
		if t.Status == "failed" && OneShotTrigger(t.Spec.Trigger) {
			return nil, retryNone, outcome.FinalError(domainError(ErrorKindFailedPrecondition, errors.New("failed one-shot tasks cannot be resumed; use run (立即运行一次) for an extra execution, or update the definition to retry the plan")))
		}
		if t.Active != nil && !t.Active.Manual && t.Active.InputPaused {
			return nil, retryNone, outcome.FinalError(errors.New("execution input is paused; use resume-input or cancel that input first"))
		}
		t.Reason = ""
		if t.Active != nil && !t.Active.Manual {
			t.Status = t.Active.Status
		} else if t.Spec.Trigger.Type == "interval" || t.Spec.Trigger.Type == "calendar" {
			NextSchedule(t, now)
		} else if t.NextRunAt != nil {
			t.Status = "scheduled"
		} else {
			t.Status = "completed"
		}
	case "run":
		if until := t.Spec.Trigger.Until; until != nil && now.After(*until) {
			return nil, retryNone, outcome.FinalError(errors.New("task deadline has passed; update until before running"))
		}
		if scope != "" {
			if err := restrictMCPTaskWithSnapshot(t, boundSnap, false); err != nil {
				return nil, retryNone, err
			}
		}
		if t.Status == "uncertain" || t.Status == "failed" && !OneShotTrigger(t.Spec.Trigger) || t.Terminal() || m.lateRuns[t.ID] != "" || t.Active != nil && t.Active.Status == "uncertain" {
			return nil, retryNone, outcome.FinalError(fmt.Errorf("cannot run task in %s state; resume or update its definition first", t.Status))
		}
		if t.ManualRequest != nil {
			return nil, retryNone, outcome.FinalError(errors.New("a manual execution is already requested"))
		}
		t.ManualRequest = &schedule.ManualRequest{RequestID: "schedule-" + newID(16), RequestedAt: now, RetryFailed: t.Status == "failed"}
	default:
		return nil, retryNone, outcome.FinalError(errors.New("unknown schedule operation"))
	}
	if prev.Terminal() && !t.Terminal() && m.nonTerminalTasksLocked() > MaxNonTerminalTasks {
		m.tasks[t.ID] = prev
		return nil, retryNone, scheduleCapacityError()
	}
	if scope == "" && isTakeoverScheduleOp(q.Operation) {
		takeOverScheduledTask(t, origin)
	}
	touchTask(t, now)
	if err := m.saveLocked(path, syncFn); err != nil {
		if !fileReplaced(err) {
			m.tasks[t.ID] = prev
		}
		return nil, retryNone, fmt.Errorf("could not persist scheduled task: %w", err)
	}
	if clearsLateRunOp(q.Operation) {
		delete(m.lateRuns, t.ID)
	}
	raw, err := json.Marshal(t)
	return raw, retryNone, err
}

// sameUnfinishedTaskLocked finds the task a session would duplicate by creating
// t: an agent that repeats a create whose reply it lost gets the first one back.
func (m *Manager) sameUnfinishedTaskLocked(t *schedule.Task) *schedule.Task {
	spec, err := json.Marshal(t.Spec)
	if err != nil {
		return nil
	}
	var same *schedule.Task
	for _, old := range m.tasks {
		if old.ScopedSession != t.ScopedSession || old.Terminal() || same != nil && !old.CreatedAt.Before(same.CreatedAt) {
			continue
		}
		if b, err := json.Marshal(old.Spec); err == nil && bytes.Equal(b, spec) {
			same = old
		}
	}
	return same
}

func effectiveNotify(notify string) string {
	if notify == "" {
		return "finish"
	}
	return notify
}

func onlyScheduleTitleOrNotifyChanged(before, after schedule.Spec) bool {
	if before.Title == after.Title && before.Notify == after.Notify {
		return false
	}
	before.Title, before.Notify = after.Title, after.Notify
	a, err := json.Marshal(before)
	if err != nil {
		return false
	}
	b, err := json.Marshal(after)
	return err == nil && bytes.Equal(a, b)
}

func takeOverScheduledTask(t *schedule.Task, origin *pb.Origin) {
	via := "local"
	if origin.GetKind() == pb.OriginKind_ORIGIN_KIND_CLIENT {
		via = "client"
	}
	if t.ScopedSession != "" {
		t.Takeover = &schedule.Takeover{Session: t.ScopedSession, Via: via}
	}
	t.ScopedSession, t.ScopedMode, t.Source = "", "", via
}

func validateScheduleNotify(notify string) error {
	if notify != "" && notify != "finish" && notify != "agent_only" {
		return outcome.FinalError(errors.New("notify must be finish or agent_only"))
	}
	return nil
}

func validateScheduleTitle(title string) error {
	if strings.TrimSpace(title) == "" || len(title) > 512 {
		return outcome.FinalError(errors.New("title is required and must fit in 512 bytes"))
	}
	return nil
}

// OneShotTrigger reports whether tr executes only once automatically.
func OneShotTrigger(tr schedule.Trigger) bool {
	return tr.Type == "at"
}

func recurringTrigger(tr schedule.Trigger) bool {
	return tr.Type == "interval" || tr.Type == "calendar"
}

func scheduleMode(name string) (pb.ApprovalMode, error) {
	switch name {
	case "":
		return 0, nil
	case "ask":
		return pb.ApprovalMode_APPROVAL_MODE_ASK, nil
	case "auto":
		return pb.ApprovalMode_APPROVAL_MODE_AUTO, nil
	case "full":
		return pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS, nil
	case "plan":
		return pb.ApprovalMode_APPROVAL_MODE_PLAN, nil
	}
	return 0, outcome.FinalError(errors.New("mode must be ask, auto, full or plan"))
}

func (m *Manager) prepareTaskFromPrefetch(t *schedule.Task, now time.Time, pf *schedulePrefetch, boundSnap *SessionSnapshot, policy Policy) (retry bool, resultErr error) {
	defer func() {
		if resultErr != nil && !errors.Is(resultErr, context.Canceled) && !errors.Is(resultErr, context.DeadlineExceeded) {
			resultErr = outcome.FinalError(resultErr)
		}
	}()

	spec := &t.Spec
	if err := validateScheduleNotify(spec.Notify); err != nil {
		return false, err
	}
	tr := &spec.Trigger
	target := &spec.Target
	if err := validateScheduleTitle(spec.Title); err != nil {
		return false, err
	}
	if strings.TrimSpace(spec.Message) == "" || len(spec.Message) > 32<<10 || strings.ContainsRune(spec.Message, 0) {
		return false, errors.New("message is required and must fit in 32768 bytes without NUL")
	}
	const maxSeconds = int64(10 * 365 * 24 * 60 * 60)
	if tr.DelaySeconds < 0 || tr.DelaySeconds > maxSeconds || tr.IntervalSeconds < 0 || tr.IntervalSeconds > maxSeconds || spec.LateSeconds < 0 || spec.LateSeconds > maxSeconds || tr.MaxRuns < 0 {
		return false, errors.New("invalid time interval or run limit")
	}
	if tr.At != nil && (tr.At.Before(now.Add(-time.Duration(maxSeconds)*time.Second)) || tr.At.After(now.Add(time.Duration(maxSeconds)*time.Second))) {
		return false, errors.New("timestamp must be within ten years of now")
	}
	if err := tr.ValidateCalendar(); err != nil {
		return false, err
	}
	if tr.Until != nil && !recurringTrigger(*tr) {
		return false, errors.New("until requires a recurring trigger")
	}
	if tr.Until != nil && now.After(*tr.Until) {
		return false, errors.New("until must not be in the past")
	}
	var source *SessionSnapshot
	if t.SourceSession != "" {
		if pf == nil || pf.sourceErr != nil || pf.sourceSnap == nil {
			if pf != nil && pf.sourceErr != nil {
				return false, pf.sourceErr
			}
			return false, agent.ErrNotFound
		}
		source = pf.sourceSnap
		if boundSnap != nil && boundSnap.ID == source.ID {
			source = boundSnap
		}
		t.SourceSession = source.ID
	}
	switch target.Type {
	case "resume_session":
		id := target.Session
		if id == "current" || id == "" {
			id = t.SourceSession
		}
		if pf == nil || pf.targetErr != nil || pf.targetSnap == nil {
			if pf != nil && pf.targetErr != nil {
				return false, pf.targetErr
			}
			return false, agent.ErrNotFound
		}
		target.Session = pf.targetSnap.ID
		if target.Cwd != "" || target.Agent != "" || target.Model != "" || target.Effort != "" || target.Mode != "" || !target.Orchestrator.IsEmpty() {
			return false, errors.New("resume_session only accepts session; it preserves that conversation's settings")
		}
	case "new_session":
		if target.Session != "" {
			return false, errors.New("new_session does not accept session")
		}
		if source != nil && source.Info != nil {
			info := source.Info
			if target.Cwd == "" {
				target.Cwd = info.Cwd
			}
			sourceID := source.AgentID
			if target.Agent == "" {
				target.Agent = sourceID
			}
			if target.Agent == sourceID {
				inheritedModel := false
				if target.Model == "" {
					target.Model = info.Model
					inheritedModel = true
				}
				if target.Effort == "" {
					target.Effort = info.Effort
				}
				if target.Orchestrator.IsEmpty() && info.Orchestrator != nil && (inheritedModel || target.Model == info.Model) {
					target.Orchestrator = scheduleOrchFromPB(info.Orchestrator)
				}
			}
			if target.Mode == "" {
				target.Mode = source.ExactMode
			}
			if target.Mode == "" {
				return false, errors.New("set an explicit mode for a new session when the source mode is unknown or nonstandard")
			}
		}
		if !filepath.IsAbs(target.Cwd) {
			return false, errors.New("new_session needs an absolute cwd or a creating session")
		}
		if pf != nil && pf.hasStat && pf.statCwd != target.Cwd {
			return true, nil
		}
		if pf == nil || !pf.hasStat || pf.statCwd != target.Cwd || pf.statErr != nil || !pf.statOK {
			if pf != nil && (errors.Is(pf.statErr, context.Canceled) || errors.Is(pf.statErr, context.DeadlineExceeded)) {
				return false, pf.statErr
			}
			return false, errors.New("new_session cwd is not a directory")
		}
		if target.Agent == "" {
			target.Agent = policy.DefaultAgentID
		}
		mode, err := scheduleMode(target.Mode)
		if pf != nil && pf.hasAgent && (pf.agentName != target.Agent || (err == nil && (pf.agentModel != target.Model || pf.agentEffort != target.Effort || pf.agentMode != mode || !proto.Equal(pf.agentOrch, pbOrchFromSchedule(target.Orchestrator))))) {
			return true, nil
		}
		if pf == nil || !pf.hasAgent || pf.agentName != target.Agent || !pf.agentFindOK {
			return false, fmt.Errorf("agent must be %s", strings.Join(policy.AgentIDs, " or "))
		}
		if !pf.agentInst && pf.agentErr == nil {
			return false, errors.New("requested Agent is not installed")
		}
		if err != nil {
			if pf.agentErr != nil && !pf.hasCheckArgs {
				return false, pf.agentErr
			}
			return false, err
		}
		if target.Orchestrator.IsEmpty() {
			target.Orchestrator = nil
		}
		_ = mode
		if pf.agentErr != nil {
			return false, pf.agentErr
		}
	default:
		return false, errors.New("target type must be resume_session or new_session")
	}
	t.Reason = ""
	t.NextRunAt = nil
	t.ManualRequest = nil
	if tr.Type != "interval" {
		t.IntervalPhase = nil
	}
	switch tr.Type {
	case "calendar":
		at := NextCalendar(t, now)
		if at.IsZero() {
			t.NextRunAt = nil
			t.Status, t.Reason = "paused", "no_upcoming_calendar_occurrence"
		} else {
			t.NextRunAt, t.Status = &at, "scheduled"
		}
	case "at":
		if tr.At == nil || tr.At.IsZero() || tr.IntervalSeconds != 0 || tr.DelaySeconds != 0 {
			return false, errors.New("at requires a timestamp and no recurrence or delay")
		}
		at := tr.At.UTC()
		t.NextRunAt = &at
		t.Status = "scheduled"
	case "interval":
		if tr.IntervalSeconds < 1 {
			return false, errors.New("interval requires interval_seconds >= 1")
		}
		at := now.Add(time.Duration(tr.DelaySeconds) * time.Second)
		if tr.At != nil {
			at = tr.At.UTC()
		}
		if t.IntervalPhase == nil {
			t.IntervalPhase = &at
		}
		at = *t.IntervalPhase
		t.NextRunAt = &at
		t.Status = "scheduled"
	default:
		return false, errors.New("trigger type must be at, interval or calendar")
	}
	expireSchedule(t, now)
	return false, nil
}
