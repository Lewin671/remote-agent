package daemon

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
	"sync"
	"time"
	"unicode"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/contextio"
	"github.com/Lewin671/remote-agent/internal/outcome"
	"github.com/Lewin671/remote-agent/internal/protocol"
	"github.com/Lewin671/remote-agent/internal/schedule"
	"google.golang.org/protobuf/proto"
)

// The schedule lock covers mutations, never session launch or input delivery. A durable
// dispatching record is written before any effect. After a crash there we
// report uncertainty instead of repeating an operation that may have run.
func (d *Daemon) loadSchedules() error {
	d.scheduleMu.Lock()
	defer d.scheduleMu.Unlock()
	d.tasks = map[string]*schedule.Task{}
	b, err := os.ReadFile(filepath.Join(d.dir, "schedules.json"))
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
		return errors.New("cannot load scheduled tasks; refusing to discard them")
	}
	for id, t := range state.Tasks {
		if t == nil || t.ID != id || t.Revision == 0 {
			return errors.New("invalid scheduled task state")
		}
	}
	d.scheduleRevision = state.Revision
	d.scheduleVisible = visibleSchedules(state.Tasks)
	d.scheduleCursorDirty = false
	d.scheduleCursorDirtySince = time.Time{}
	for id, t := range state.Tasks {
		d.tasks[id] = t
		if t.Active != nil && t.Active.Status == "dispatching" {
			now := time.Now().UTC()
			manual := t.Active.Manual
			d.endScheduledRun(t, now, "uncertain", "daemon_restarted_during_dispatch")
			if !manual {
				t.Status, t.Reason, t.NextRunAt = "uncertain", "daemon_restarted_during_dispatch", nil
			}
			touchTask(t, now)
		}
	}
	return d.saveSchedulesLocked()
}

const defaultScheduleCursorFlushInterval = 20 * time.Second

func (d *Daemon) scheduleCursorFlushIntervalOrDefault() time.Duration {
	if d.scheduleCursorFlushInterval > 0 {
		return d.scheduleCursorFlushInterval
	}
	return defaultScheduleCursorFlushInterval
}

func (d *Daemon) saveSchedulesLocked() error {
	return d.saveSchedulesWithVisibilityLocked(true)
}

func (d *Daemon) saveSchedulesWithVisibilityLocked(recomputeVisible bool) error {
	visible := d.scheduleVisible
	revision := d.scheduleRevision
	if recomputeVisible {
		visible = visibleSchedules(d.tasks)
		if !bytes.Equal(visible, d.scheduleVisible) {
			revision++
		}
	}
	b, err := json.Marshal(struct {
		Version  int                       `json:"version"`
		Revision uint64                    `json:"revision"`
		Tasks    map[string]*schedule.Task `json:"tasks"`
	}{1, revision, d.tasks})
	if err != nil {
		return err
	}
	err = d.writeStateFile(filepath.Join(d.dir, "schedules.json"), b)
	if err == nil || fileReplaced(err) {
		d.scheduleRevision, d.scheduleVisible = revision, visible
		d.scheduleCursorDirty = false
		d.scheduleCursorDirtySince = time.Time{}
	}
	return err
}

func logSaveSchedulesError(err error) {
	slog.Error("save scheduled tasks", "err", errClass(err))
}

func (d *Daemon) flushDirtyScheduleCursors() {
	d.scheduleMu.Lock()
	defer d.scheduleMu.Unlock()
	if !d.scheduleCursorDirty {
		return
	}
	if err := d.saveSchedulesWithVisibilityLocked(false); err != nil {
		logSaveSchedulesError(err)
	}
}

const (
	maxNonTerminalTasks              = 100
	maxScheduledTasks                = 1000     // creation admission only; includes terminal records
	maxScheduleDefinitionGrowthBytes = 64 << 10 // added serialized Spec bytes per request
)

var errScheduleRequestTooLarge = errors.New("task request is too large")

func scheduleAdmissionCapacityError() error {
	return outcome.FinalError(connect.NewError(connect.CodeResourceExhausted, errScheduleRequestTooLarge))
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

func (d *Daemon) nonTerminalTasksLocked() int {
	count := 0
	for _, t := range d.tasks {
		if !t.Terminal() {
			count++
		}
	}
	return count
}

func scheduleCapacityError() error {
	return outcome.FinalError(connect.NewError(connect.CodeResourceExhausted, errors.New("daemon has reached the 100 non-terminal scheduled task limit")))
}

func touchTask(t *schedule.Task, now time.Time) { t.Revision++; t.UpdatedAt = now }
func appendRun(runs []schedule.Run, run schedule.Run) []schedule.Run {
	runs = append(runs, run)
	if len(runs) > 100 {
		runs = runs[len(runs)-100:]
	}
	return runs
}

func (h *handler) Schedule(ctx context.Context, req *connect.Request[pb.ScheduleRequest]) (*connect.Response[pb.ScheduleResponse], error) {
	origin := originOf(ctx)
	scope := req.Header().Get(schedule.MCPScopeHeader)
	b, err := h.d.scheduleCommandScopedContext(ctx, req.Msg, origin, scope)
	if err != nil {
		return nil, h.d.rpcErr(err)
	}
	return connect.NewResponse(&pb.ScheduleResponse{ResultJson: b}), nil
}

func (d *Daemon) scheduleCommand(q *pb.ScheduleRequest, origin *pb.Origin) ([]byte, error) {
	return d.scheduleCommandScoped(q, origin, "")
}

func (d *Daemon) scheduleCommandScoped(q *pb.ScheduleRequest, origin *pb.Origin, scope string) ([]byte, error) {
	return d.scheduleCommandScopedContext(context.Background(), q, origin, scope)
}

func requiresScheduleAdmission(operation string) bool {
	switch operation {
	case "create", "update", "resume", "run", "notify_user":
		return true
	default:
		return false
	}
}

func (d *Daemon) scheduleCommandScopedContext(ctx context.Context, q *pb.ScheduleRequest, origin *pb.Origin, scope string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if scope != "" && scope != q.SessionId {
		return nil, mcpScheduleDenied()
	}
	if q.Operation == "notify_user" && scope == "" {
		return nil, outcome.FinalError(errors.New("notify_user requires a bound session MCP"))
	}
	var bound *session
	if scope != "" {
		var err error
		bound, err = d.exact(scope)
		if err != nil {
			return nil, mcpScheduleDenied()
		}
	} else if q.SessionId != "" && requiresScheduleAdmission(q.Operation) {
		var err error
		bound, err = d.session(q.SessionId)
		if err != nil {
			return nil, err
		}
	}
	if q.Operation == "notify_user" {
		var result []byte
		err := bound.admitScheduledContext("notify_user", func() error {
			var err error
			result, err = d.notifyScheduled(q, bound)
			return err
		})
		return result, err
	}
	if q.Operation == "mcp_ready" {
		if scope == "" {
			return nil, outcome.FinalError(errors.New("mcp_ready requires a bound session MCP"))
		}
		bound.markMCPReady()
		return []byte("{}"), nil
	}
	if scope != "" && requiresScheduleAdmission(q.Operation) {
		if err := bound.refreshScheduleObservation(ctx); err != nil {
			return nil, err
		}
	}
	// Admission linearizes while holding both readMu and scheduleMu. Keep
	// scheduleMu through effects, so task controls cannot overtake the decision,
	// but release readMu before validation, filesystem I/O or durable saves.
	// Run blocking validation I/O (directory stat, CLI model listing, full log
	// scan for after_turn) outside scheduleMu first.
	prefetch := d.prefetchScheduleRequest(ctx, q, origin, scope)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	locked := false
	lockAndCheck := func() error {
		d.scheduleMu.Lock()
		locked = true
		if scope != "" && requiresScheduleAdmission(q.Operation) && d.sessionHasScheduledRunLocked(scope) {
			return outcome.FinalError(connect.NewError(connect.CodePermissionDenied, errors.New("MCP cannot create, update, resume or run tasks during a scheduled execution")))
		}
		return nil
	}
	var err error
	if bound != nil && requiresScheduleAdmission(q.Operation) {
		err = bound.admitScheduledContext(q.Operation, lockAndCheck)
	} else {
		err = lockAndCheck()
	}
	if locked {
		defer d.scheduleMu.Unlock()
	}
	if err != nil {
		return nil, err
	}
	return d.scheduleCommandAdmittedContext(ctx, q, origin, scope, prefetch)
}

type schedulePrefetch struct {
	hasStat bool
	statCwd string
	statOK  bool
	statErr error

	hasArgs          bool
	argsKind         pb.Agent
	argsModel        string
	argsEffort       string
	argsMode         pb.ApprovalMode
	argsOrchestrator *pb.OrchestratorSelection
	argsErr          error

	hasAnchor     bool
	anchorSession string
	anchorSeq     uint64
	anchorTurn    string
	anchorRunning bool
	anchorErr     error
}

func (d *Daemon) prefetchScheduleRequest(ctx context.Context, q *pb.ScheduleRequest, origin *pb.Origin, scope string) *schedulePrefetch {
	if ctx.Err() != nil {
		return nil
	}
	var spec schedule.Spec
	sourceSession := q.SessionId
	switch q.Operation {
	case "create":
		if len(q.SpecJson) > 64<<10 || len(q.RequestId) > 256 {
			return nil
		}
		decoded, err := schedule.DecodeSpec(q.SpecJson)
		if err != nil {
			return nil
		}
		if q.RequestId != "" {
			key := origin.DeviceId + ":" + q.RequestId
			if scope != "" {
				key = "mcp:" + scope + ":" + q.RequestId
			}
			d.scheduleMu.Lock()
			dup := false
			for _, t := range d.tasks {
				if t.CreationKey == key {
					dup = true
					break
				}
			}
			d.scheduleMu.Unlock()
			if dup {
				return nil
			}
		}
		spec = decoded
	case "update":
		if len(q.SpecJson) > 64<<10 {
			return nil
		}
		decoded, err := schedule.DecodeSpec(q.SpecJson)
		if err != nil {
			return nil
		}
		d.scheduleMu.Lock()
		existing := d.tasks[q.TaskId]
		var prevSpec schedule.Spec
		var prevSource string
		skip := existing == nil || existing.Active != nil
		if !skip {
			prevSpec = existing.Spec
			prevSource = existing.SourceSession
		}
		d.scheduleMu.Unlock()
		if skip || onlyScheduleTitleOrNotifyChanged(prevSpec, decoded) {
			return nil
		}
		spec = decoded
		if sourceSession == "" {
			sourceSession = prevSource
		}
	case "resume":
		d.scheduleMu.Lock()
		existing := d.tasks[q.TaskId]
		skip := existing == nil || existing.Spec.Trigger.Type != "after_turn" || existing.NextRunAt != nil || existing.Reason == "completed_while_paused"
		if !skip {
			spec = existing.Spec
			sourceSession = existing.SourceSession
		}
		d.scheduleMu.Unlock()
		if skip {
			return nil
		}
	default:
		return nil
	}
	return d.prefetchScheduleIO(ctx, spec, sourceSession)
}

func (d *Daemon) prefetchScheduleIO(ctx context.Context, spec schedule.Spec, sourceSession string) *schedulePrefetch {
	pf := &schedulePrefetch{}
	var source *session
	if sourceSession != "" {
		if s, err := d.session(sourceSession); err == nil {
			source = s
			sourceSession = s.info().Id
		}
	}
	target := spec.Target
	if target.Type == "new_session" {
		if source != nil {
			info := source.info()
			if target.Cwd == "" {
				target.Cwd = info.Cwd
			}
			sourceID := d.agentID(info.Agent)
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
				target.Mode = exactScheduleMode(info)
			}
		}
		if filepath.IsAbs(target.Cwd) {
			st, err := contextio.Stat(ctx, target.Cwd)
			pf.hasStat = true
			pf.statCwd = target.Cwd
			pf.statOK = err == nil && st.IsDir()
			pf.statErr = err
			if ctx.Err() != nil {
				return pf
			}
		}
		if target.Agent == "" {
			target.Agent = d.agentID(pb.Agent_AGENT_UNSPECIFIED)
		}
		if kind, err := scheduleAgent(target.Agent); err == nil {
			if ag, err := d.knownAgent(kind); err == nil && ag.Bin() != "" && !d.isAgentDisabled(kind) {
				if mode, err := scheduleMode(target.Mode); err == nil {
					if target.Orchestrator.IsEmpty() {
						target.Orchestrator = nil
					}
					orch := pbOrchFromSchedule(target.Orchestrator)
					_, argsErr := d.sessionArgsContext(ctx, ag, &pb.CreateSessionRequest{Model: target.Model, Effort: target.Effort, Mode: mode, Orchestrator: orch})
					pf.hasArgs = true
					pf.argsKind = kind
					pf.argsModel = target.Model
					pf.argsEffort = target.Effort
					pf.argsMode = mode
					pf.argsOrchestrator = orch
					pf.argsErr = argsErr
					if ctx.Err() != nil {
						return pf
					}
				}
			}
		}
	}
	if spec.Trigger.Type == "after_turn" {
		anchor := sourceSession
		if target.Type == "resume_session" {
			id := target.Session
			if id == "current" || id == "" {
				id = sourceSession
			}
			anchor = id
		}
		if anchor != "" {
			if s, err := d.session(anchor); err == nil {
				pf.hasAnchor = true
				pf.anchorSession = s.info().Id
				pf.anchorErr = s.log.Each(func(e *pb.Event) {
					pf.anchorSeq = e.Seq
					if e.GetTurnStarted() != nil {
						pf.anchorTurn = e.TurnId
						pf.anchorRunning = true
					}
					if e.GetTurnEnded() != nil {
						pf.anchorRunning = false
					}
				})
			}
		}
	}
	return pf
}

// Only these fields remain visible to the original MCP after user takeover.
type takenOverScheduleView struct {
	ID          string             `json:"id"`
	Title       string             `json:"title"`
	Status      string             `json:"status"`
	NextRunAt   *time.Time         `json:"next_run_at,omitempty"`
	Takeover    *schedule.Takeover `json:"takeover"`
	MCPReadOnly bool               `json:"mcp_read_only"`
}

// Caller holds scheduleMu, but never the transcript read lock.
func (d *Daemon) scheduleCommandAdmittedContext(ctx context.Context, q *pb.ScheduleRequest, origin *pb.Origin, scope string, prefetch *schedulePrefetch) ([]byte, error) {
	if d.tasks == nil {
		d.tasks = map[string]*schedule.Task{}
	}
	now := time.Now().UTC()
	if q.Operation == "list" {
		tasks := make([]*schedule.Task, 0, len(d.tasks))
		for _, t := range d.tasks {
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
		sort.Slice(tasks, func(i, j int) bool {
			if tasks[i].CreatedAt.Equal(tasks[j].CreatedAt) {
				return tasks[i].ID < tasks[j].ID
			}
			return tasks[i].CreatedAt.Before(tasks[j].CreatedAt)
		})
		// A taken-over task is visible only as an ownership receipt. Build
		// an allowlisted response instead of redacting the current definition.
		views := make([]any, 0, len(tasks))
		for _, task := range tasks {
			if scope != "" && task.Takeover != nil && task.Takeover.Session == scope {
				views = append(views, takenOverScheduleView{
					ID: task.ID, Title: task.Spec.Title, Status: task.Status,
					NextRunAt: task.NextRunAt, Takeover: task.Takeover, MCPReadOnly: true,
				})
			} else {
				views = append(views, task)
			}
		}
		return json.Marshal(struct {
			Tasks []any `json:"tasks"`
		}{views})
	}
	if q.Operation == "create" {
		if len(q.SpecJson) > 64<<10 || len(q.RequestId) > 256 {
			return nil, outcome.FinalError(errScheduleRequestTooLarge)
		}
		spec, err := schedule.DecodeSpec(q.SpecJson)
		if err != nil {
			return nil, outcome.FinalError(err)
		}
		// Hash the unnormalized input and its context so retries do not inherit
		// changed session settings. Device origins namespace creation keys.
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
			for _, t := range d.tasks {
				if t.CreationKey == key {
					if scope != "" && (t.ScopedSession != scope || t.SourceSession != scope) {
						return nil, mcpTaskAccessDenied(t, scope)
					}
					if t.CreationHash != hash {
						return nil, outcome.FinalError(errors.New("creation key already belongs to a different task"))
					}
					return json.Marshal(t)
				}
			}
		}
		var evicted []*schedule.Task
		restoreEvicted := func() {
			for _, old := range evicted {
				d.tasks[old.ID] = old
			}
		}
		if len(d.tasks) >= maxScheduledTasks {
			evicted = d.evictExpiredTerminalTasksLocked(now, len(d.tasks)-maxScheduledTasks+1)
		}
		if len(d.tasks) >= maxScheduledTasks {
			restoreEvicted()
			return nil, scheduleAdmissionCapacityError()
		}
		if d.nonTerminalTasksLocked() >= maxNonTerminalTasks {
			restoreEvicted()
			return nil, scheduleCapacityError()
		}
		t := &schedule.Task{ID: newID(16), Revision: 1, Spec: spec, CreatedAt: now, UpdatedAt: now, SourceSession: q.SessionId, Source: "local", CreationKey: key, CreationHash: hash}
		if scope != "" {
			t.Source, t.ScopedSession = "agent", scope
			if err := d.restrictMCPTask(t, true); err != nil {
				restoreEvicted()
				return nil, err
			}
		}
		if origin.Kind == pb.OriginKind_ORIGIN_KIND_CLIENT {
			t.Source = "client"
		}
		if err := d.prepareScheduleWithPrefetch(ctx, t, now, prefetch); err != nil {
			restoreEvicted()
			return nil, err
		}
		if err := checkScheduleDefinitionGrowth(nil, t.Spec); err != nil {
			restoreEvicted()
			return nil, err
		}
		d.tasks[t.ID] = t
		if err := d.saveSchedulesLocked(); err != nil {
			if !fileReplaced(err) {
				delete(d.tasks, t.ID)
				restoreEvicted()
			}
			return nil, fmt.Errorf("could not persist scheduled task: %w", err)
		}
		return json.Marshal(t)
	}
	t, ok := d.tasks[q.TaskId]
	if !ok {
		return nil, outcome.FinalError(errNotFound)
	}
	if scope != "" && (t.ScopedSession != scope || t.SourceSession != scope) {
		return nil, mcpTaskAccessDenied(t, scope)
	}
	if q.Operation == "get" {
		return json.Marshal(t)
	}
	if q.ExpectedRevision != 0 && q.ExpectedRevision != t.Revision {
		return nil, outcome.FinalError(connect.NewError(connect.CodeAborted, &protocol.RevisionConflictError{Message: "scheduled task changed; reload before editing"}))
	}
	var updateSpec schedule.Spec
	if q.Operation == "update" {
		if len(q.SpecJson) > 64<<10 {
			return nil, outcome.FinalError(errScheduleRequestTooLarge)
		}
		var err error
		updateSpec, err = schedule.DecodeSpec(q.SpecJson)
		if err != nil {
			return nil, outcome.FinalError(err)
		}
		// Title/notification edits do not reconcile, replace an active run,
		// or prepare a new automatic plan. Notification edits still transfer
		// delegated tasks to the human owner, unlike a title-only rename.
		if onlyScheduleTitleOrNotifyChanged(t.Spec, updateSpec) {
			if err := validateScheduleTitle(updateSpec.Title); err != nil {
				return nil, err
			}
			if err := validateScheduleNotify(updateSpec.Notify); err != nil {
				return nil, err
			}
			if scope != "" {
				if err := d.restrictMCPTask(schedule.Clone(t), true); err != nil {
					return nil, err
				}
			}
			if err := checkScheduleDefinitionGrowth(&t.Spec, updateSpec); err != nil {
				return nil, err
			}
			prev := schedule.Clone(t)
			notifyChanged := effectiveNotify(t.Spec.Notify) != effectiveNotify(updateSpec.Notify)
			t.Spec.Title, t.Spec.Notify = updateSpec.Title, updateSpec.Notify
			if scope == "" && notifyChanged {
				takeOverScheduledTask(t, origin)
			}
			touchTask(t, now)
			if err := d.saveSchedulesLocked(); err != nil {
				if !fileReplaced(err) {
					d.tasks[t.ID] = prev
				}
				return nil, fmt.Errorf("could not persist scheduled task: %w", err)
			}
			return json.Marshal(t)
		}
	}
	// An execution that was confirmed late is taken up first: no operation
	// moves on from an execution that is in fact under way.
	lateRun := d.lateRuns[t.ID]
	if before := schedule.Clone(t); q.Operation != "run" && d.reconfirmScheduledRun(t, now) {
		touchTask(t, now)
		if err := d.saveSchedulesLocked(); err != nil {
			if !fileReplaced(err) {
				d.tasks[t.ID] = before
				d.lateRuns[t.ID] = lateRun
			}
			return nil, fmt.Errorf("could not persist scheduled task: %w", err)
		}
	}
	prev := schedule.Clone(t)
	switch q.Operation {
	case "update":
		if t.Active != nil {
			return nil, outcome.FinalError(errors.New("wait for the active execution before replacing the task definition"))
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
			if err := d.restrictMCPTask(t, true); err != nil {
				d.tasks[t.ID] = prev
				return nil, err
			}
		}
		if err := d.prepareScheduleWithPrefetch(ctx, t, now, prefetch); err != nil {
			d.tasks[t.ID] = prev
			return nil, err
		}
		if err := checkScheduleDefinitionGrowth(&prev.Spec, t.Spec); err != nil {
			d.tasks[t.ID] = prev
			return nil, err
		}
		if t.Spec.Trigger.Type == "interval" {
			at := nextInterval(t, now)
			t.NextRunAt = &at
			d.expireSchedule(t, now)
		}
	case "pause":
		if t.Status == "cancelled" {
			return nil, outcome.FinalError(errors.New("cancelled tasks cannot be paused"))
		}
		t.Status = "paused"
		t.Reason = "user_paused"
		t.ManualRequest = nil
	case "cancel":
		t.Status = "cancelled"
		t.Reason = "user_cancelled"
		t.ManualRequest = nil
		t.NextRunAt = nil
	case "resume":
		if scope != "" {
			if err := d.restrictMCPTask(t, false); err != nil {
				return nil, err
			}
		}
		if t.Status != "paused" && t.Status != "failed" && t.Status != "uncertain" {
			return nil, outcome.FinalError(errors.New("only paused, failed or uncertain tasks can be resumed"))
		}
		if t.Status == "failed" && oneShotTrigger(t.Spec.Trigger) {
			return nil, outcome.FinalError(connect.NewError(connect.CodeFailedPrecondition, errors.New("failed one-shot tasks cannot be resumed; use run (立即运行一次) for an extra execution, or update the definition to retry the plan")))
		}
		if t.Active != nil && !t.Active.Manual && t.Active.InputPaused {
			return nil, outcome.FinalError(errors.New("execution input is paused; use resume-input or cancel that input first"))
		}
		t.Reason = ""
		if t.Active != nil && !t.Active.Manual {
			t.Status = t.Active.Status
		} else if t.Spec.Trigger.Type == "interval" || t.Spec.Trigger.Type == "calendar" {
			d.nextSchedule(t, now)
		} else if t.NextRunAt != nil {
			t.Status = "scheduled"
		} else if t.Spec.Trigger.Type == "after_turn" && prev.Reason != "completed_while_paused" {
			if err := d.prepareScheduleWithPrefetch(ctx, t, now, prefetch); err != nil {
				d.tasks[t.ID] = prev
				return nil, err
			}
		} else {
			t.Status = "completed"
		}
	case "run":
		if until := t.Spec.Trigger.Until; until != nil && now.After(*until) {
			return nil, outcome.FinalError(errors.New("task deadline has passed; update until before running"))
		}
		if scope != "" {
			if err := d.restrictMCPTask(t, false); err != nil {
				return nil, err
			}
		}
		if t.Status == "uncertain" || t.Status == "failed" && !oneShotTrigger(t.Spec.Trigger) || t.Terminal() || d.lateRuns[t.ID] != "" || t.Active != nil && t.Active.Status == "uncertain" {
			return nil, outcome.FinalError(fmt.Errorf("cannot run task in %s state; resume or update its definition first", t.Status))
		}
		if t.ManualRequest != nil {
			return nil, outcome.FinalError(errors.New("a manual execution is already requested"))
		}
		t.ManualRequest = &schedule.ManualRequest{RequestID: "schedule-" + newID(16), RequestedAt: now, RetryFailed: t.Status == "failed"}
	default:
		return nil, outcome.FinalError(errors.New("unknown schedule operation"))
	}
	if prev.Terminal() && !t.Terminal() && d.nonTerminalTasksLocked() > maxNonTerminalTasks {
		d.tasks[t.ID] = prev
		return nil, scheduleCapacityError()
	}
	// A machine-level request takes an agent's task over as the user's own.
	if scope == "" && (q.Operation == "resume" || q.Operation == "run" || q.Operation == "update") {
		takeOverScheduledTask(t, origin)
	}
	touchTask(t, now)
	if err := d.saveSchedulesLocked(); err != nil {
		if !fileReplaced(err) {
			d.tasks[t.ID] = prev
		}
		return nil, fmt.Errorf("could not persist scheduled task: %w", err)
	}
	// Pausing waits for the uncertain execution's late record; anything
	// else moves on from it.
	if q.Operation != "pause" && q.Operation != "run" {
		delete(d.lateRuns, t.ID)
	}
	return json.Marshal(t)
}

// effectiveNotify compares notification behavior without rewriting the stored
// definition: omission and an explicit "finish" select the same policy.
func effectiveNotify(notify string) string {
	if notify == "" {
		return "finish"
	}
	return notify
}

// Compare the complete public definition, so new Spec fields cannot silently
// become lightweight-update exceptions. JSON matches the public definition.
func onlyScheduleTitleOrNotifyChanged(before, after schedule.Spec) bool {
	// Keep identical updates on the definition/replan path. A different
	// spelling of the default is a lightweight edit, just like a title edit.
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

// Caller holds scheduleMu. Keep first takeover provenance across later edits.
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

func oneShotTrigger(tr schedule.Trigger) bool {
	return tr.Type == "at" || tr.Type == "after_turn" && !tr.Repeat
}

func recurringTrigger(tr schedule.Trigger) bool {
	return tr.Type == "interval" || tr.Type == "calendar" || tr.Type == "after_turn" && tr.Repeat
}

func scheduleAgent(name string) (pb.Agent, error) {
	if a, ok := FindAgent(name); ok {
		return a.Kind, nil
	}
	return 0, fmt.Errorf("agent must be %s", strings.Join(AgentIDs(), " or "))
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

// Preparation validates a candidate and reads its source; no task is committed
// and no native CLI is started here. Cancellation retains its unknown status.
func (d *Daemon) prepareSchedule(ctx context.Context, t *schedule.Task, now time.Time) error {
	return d.prepareScheduleWithPrefetch(ctx, t, now, nil)
}

func (d *Daemon) prepareScheduleWithPrefetch(ctx context.Context, t *schedule.Task, now time.Time, prefetch *schedulePrefetch) (resultErr error) {
	defer func() {
		if resultErr != nil && !errors.Is(resultErr, context.Canceled) && !errors.Is(resultErr, context.DeadlineExceeded) {
			resultErr = outcome.FinalError(resultErr)
		}
	}()

	spec := &t.Spec
	if err := validateScheduleNotify(spec.Notify); err != nil {
		return err
	}
	tr := &spec.Trigger
	target := &spec.Target
	if err := validateScheduleTitle(spec.Title); err != nil {
		return err
	}
	if strings.TrimSpace(spec.Message) == "" || len(spec.Message) > 32<<10 || strings.ContainsRune(spec.Message, 0) {
		return errors.New("message is required and must fit in 32768 bytes without NUL")
	}
	const maxSeconds = int64(10 * 365 * 24 * 60 * 60)
	if tr.DelaySeconds < 0 || tr.DelaySeconds > maxSeconds || tr.IntervalSeconds < 0 || tr.IntervalSeconds > maxSeconds || spec.LateSeconds < 0 || spec.LateSeconds > maxSeconds || tr.MaxRuns < 0 {
		return errors.New("invalid time interval or run limit")
	}
	if tr.At != nil && (tr.At.Before(now.Add(-time.Duration(maxSeconds)*time.Second)) || tr.At.After(now.Add(time.Duration(maxSeconds)*time.Second))) {
		return errors.New("timestamp must be within ten years of now")
	}
	if err := tr.ValidateCalendar(); err != nil {
		return err
	}
	if tr.Until != nil && tr.Type != "interval" && tr.Type != "calendar" && !(tr.Type == "after_turn" && tr.Repeat) {
		return errors.New("until requires a recurring trigger")
	}
	if tr.Until != nil && now.After(*tr.Until) {
		return errors.New("until must not be in the past")
	}
	var source *session
	if t.SourceSession != "" {
		var err error
		source, err = d.session(t.SourceSession)
		if err != nil {
			return err
		}
		t.SourceSession = source.info().Id
	}
	switch target.Type {
	case "resume_session":
		id := target.Session
		if id == "current" || id == "" {
			id = t.SourceSession
		}
		s, err := d.session(id)
		if err != nil {
			return err
		}
		target.Session = s.info().Id
		if target.Cwd != "" || target.Agent != "" || target.Model != "" || target.Effort != "" || target.Mode != "" || !target.Orchestrator.IsEmpty() {
			return errors.New("resume_session only accepts session; it preserves that conversation's settings")
		}
	case "new_session":
		if target.Session != "" {
			return errors.New("new_session does not accept session")
		}
		if source != nil {
			info := source.info()
			if target.Cwd == "" {
				target.Cwd = info.Cwd
			}
			sourceID := d.agentID(info.Agent)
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
			// The client-facing label is not enough to inherit from: ASK also
			// covers a read-only sandbox, which starting a new session in
			// "ask" would widen. An unknown/nonstandard mode cannot be
			// silently replaced by defaults either.
			if target.Mode == "" {
				target.Mode = exactScheduleMode(info)
			}
			if target.Mode == "" {
				return errors.New("set an explicit mode for a new session when the source mode is unknown or nonstandard")
			}
		}
		if !filepath.IsAbs(target.Cwd) {
			return errors.New("new_session needs an absolute cwd or a creating session")
		}
		var statOK bool
		var statErr error
		if prefetch != nil && prefetch.hasStat && prefetch.statCwd == target.Cwd {
			statOK, statErr = prefetch.statOK, prefetch.statErr
		} else {
			st, err := contextio.Stat(ctx, target.Cwd)
			statOK, statErr = err == nil && st.IsDir(), err
		}
		if statErr != nil || !statOK {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("new_session cwd is not a directory")
		}
		if target.Agent == "" {
			target.Agent = d.agentID(pb.Agent_AGENT_UNSPECIFIED)
		}
		kind, err := scheduleAgent(target.Agent)
		if err != nil {
			return err
		}
		ag, err := d.knownAgent(kind)
		if err != nil {
			return err
		}
		if ag.Bin() == "" {
			return errors.New("requested Agent is not installed")
		}
		if d.isAgentDisabled(kind) {
			return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("%w (%s)", errAgentDisabled, ag.Name()))
		}
		mode, err := scheduleMode(target.Mode)
		if err != nil {
			return err
		}
		if target.Orchestrator.IsEmpty() {
			target.Orchestrator = nil
		}
		orch := pbOrchFromSchedule(target.Orchestrator)
		var argsErr error
		if prefetch != nil && prefetch.hasArgs && prefetch.argsKind == kind && prefetch.argsModel == target.Model && prefetch.argsEffort == target.Effort && prefetch.argsMode == mode && proto.Equal(prefetch.argsOrchestrator, orch) {
			argsErr = prefetch.argsErr
		} else {
			_, argsErr = d.sessionArgsContext(ctx, ag, &pb.CreateSessionRequest{Model: target.Model, Effort: target.Effort, Mode: mode, Orchestrator: orch})
		}
		if argsErr != nil {
			return argsErr
		}
	default:
		return errors.New("target type must be resume_session or new_session")
	}
	t.AnchorSession = ""
	t.AnchorSeq = 0
	t.AnchorTurn = ""
	t.Reason = ""
	t.NextRunAt = nil
	t.ManualRequest = nil
	if tr.Type != "interval" {
		t.IntervalPhase = nil
	}
	switch tr.Type {
	case "calendar":
		at := nextCalendar(t, now)
		if at.IsZero() {
			t.NextRunAt = nil
			t.Status, t.Reason = "paused", "no_upcoming_calendar_occurrence"
		} else {
			t.NextRunAt, t.Status = &at, "scheduled"
		}
	case "at":
		if tr.At == nil || tr.At.IsZero() || tr.Repeat || tr.IntervalSeconds != 0 || tr.DelaySeconds != 0 {
			return errors.New("at requires a timestamp and no recurrence or delay")
		}
		at := tr.At.UTC()
		t.NextRunAt = &at
		t.Status = "scheduled"
	case "interval":
		if tr.IntervalSeconds < 1 || tr.Repeat {
			return errors.New("interval requires interval_seconds >= 1; repeat is only for after_turn")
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
	case "after_turn":
		if tr.At != nil || tr.IntervalSeconds != 0 {
			return errors.New("after_turn only accepts delay_seconds, repeat and max_runs")
		}
		anchor := t.SourceSession
		if target.Type == "resume_session" {
			anchor = target.Session
		}
		s, err := d.session(anchor)
		if err != nil {
			return errors.New("after_turn needs a source session")
		}
		t.AnchorSession = s.info().Id
		s.mu.Lock()
		exited := s.meta.Exited
		s.mu.Unlock()
		running := false
		if prefetch != nil && prefetch.hasAnchor && prefetch.anchorSession == t.AnchorSession && prefetch.anchorErr == nil {
			t.AnchorSeq = prefetch.anchorSeq
			t.AnchorTurn = prefetch.anchorTurn
			running = prefetch.anchorRunning
			if s.log.LastSeq() > t.AnchorSeq {
				if _, err := s.log.EachSince(t.AnchorSeq, func(e *pb.Event) error {
					t.AnchorSeq = e.Seq
					if e.GetTurnStarted() != nil {
						t.AnchorTurn = e.TurnId
						running = true
					}
					if e.GetTurnEnded() != nil {
						running = false
					}
					return nil
				}); err != nil {
					return fmt.Errorf("read source session events: %w", err)
				}
			}
		} else if err := s.log.Each(func(e *pb.Event) {
			t.AnchorSeq = e.Seq
			if e.GetTurnStarted() != nil {
				t.AnchorTurn = e.TurnId
				running = true
			}
			if e.GetTurnEnded() != nil {
				running = false
			}
		}); err != nil {
			return fmt.Errorf("read source session events: %w", err)
		}
		if running && !exited {
			t.Status = "waiting_turn"
		} else {
			at := now.Add(time.Duration(tr.DelaySeconds) * time.Second)
			t.NextRunAt = &at
			t.Status = "scheduled"
		}
	default:
		return errors.New("trigger type must be at, interval, calendar or after_turn")
	}
	d.expireSchedule(t, now)
	return nil
}

// startScheduleLoop gives Run ownership of every dispatch until it returns.
func (d *Daemon) startScheduleLoop(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); d.scheduleLoop(ctx) }()
	return func() { cancel(); <-done }
}

func (d *Daemon) scheduleLoop(ctx context.Context) {
	cleaning := map[string]bool{}
	var cleaningMu sync.Mutex
	var dispatches sync.WaitGroup
	defer func() {
		dispatches.Wait()
		d.flushDirtyScheduleCursors()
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
			for _, task := range d.prepareScheduledDispatchesContext(ctx, now.UTC()) {
				dispatches.Go(func() { d.dispatchScheduled(ctx, task, now.UTC()) })
			}
			// Closing a CLI can block; lifecycle work shares dispatch ownership,
			// never the schedule lock, and at most one closer per session.
			for _, s := range d.scheduledClosures() {
				cleaningMu.Lock()
				if !cleaning[s.meta.ID] {
					cleaning[s.meta.ID] = true
					dispatches.Go(func() {
						defer func() { cleaningMu.Lock(); delete(cleaning, s.meta.ID); cleaningMu.Unlock() }()
						if err := s.killIf(ctx, true); err != nil {
							slog.Warn("close scheduled CLI", "err", errClass(err))
						}
					})
				}
				cleaningMu.Unlock()
			}
		}
	}
}
func (d *Daemon) prepareScheduledDispatches(now time.Time) []*schedule.Task {
	return d.prepareScheduledDispatchesContext(context.Background(), now)
}

func (d *Daemon) taskNeedsTickWorkLocked(t *schedule.Task, now time.Time) bool {
	if hasPendingScheduledFollowups(t) || hasPendingFinishNotifications(t) || t.Status == "waiting_turn" {
		return true
	}
	if t.Active != nil {
		return t.Active.Status != "uncertain" && t.Active.Status != "dispatching"
	}
	if t.ManualRequest != nil || d.lateRuns[t.ID] != "" {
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

func (d *Daemon) prepareScheduledDispatchesContext(ctx context.Context, now time.Time) []*schedule.Task {
	d.refreshDueScheduleObservations(ctx, now)
	if ctx.Err() != nil {
		return nil
	}
	d.refreshPendingScheduledBackground(ctx, now)
	if ctx.Err() != nil {
		return nil
	}
	type pendingTaskSave struct {
		id       string
		prev     *schedule.Task
		late     string
		hadLate  bool
		dispatch bool
	}
	var dispatches []*schedule.Task
	var pending []pendingTaskSave
	visibleChanged := false
	anyCursorChanged := false

	d.scheduleMu.Lock()
	defer d.scheduleMu.Unlock()
	for _, t := range d.tasks {
		if !d.taskNeedsTickWorkLocked(t, now) {
			continue
		}
		var prev *schedule.Task
		ensurePrev := func() {
			if prev == nil {
				prev = schedule.Clone(t)
			}
		}
		semantic, cursor, dispatch := false, false, false
		late, hadLate := d.lateRuns[t.ID]

		s1, c1 := d.watchScheduledFollowupsDetailed(t, ensurePrev)
		semantic = semantic || s1
		cursor = cursor || c1

		if t.Active != nil {
			s2, c2 := d.watchScheduledRunDetailed(t, now, ensurePrev)
			semantic = semantic || s2
			cursor = cursor || c2
		} else {
			s2, c2 := d.reconfirmScheduledRunDetailed(t, now, ensurePrev)
			semantic = semantic || s2
			cursor = cursor || c2
		}
		for i := range t.Runs {
			if pendingFinishNotification(&t.Runs[i]) {
				ensurePrev()
				if d.finishScheduledNotification(t.ID, &t.Runs[i]) {
					semantic = true
				}
			}
		}
		if t.Status == "waiting_turn" {
			s, err := d.exact(t.AnchorSession)
			if err != nil {
				ensurePrev()
				t.Status = "failed"
				t.Reason = "source_session_missing"
				semantic = true
			} else {
				startAnchor := t.AnchorSeq
				if s.log.LastSeq() > startAnchor {
					err := scanEventsSince(s.log, startAnchor, func(e *pb.Event) bool {
						if end := e.GetTurnEnded(); end != nil && (t.AnchorTurn == "" || e.TurnId == "" || e.TurnId == t.AnchorTurn) {
							saved := t.AnchorSeq
							t.AnchorSeq = startAnchor
							ensurePrev()
							t.AnchorSeq = saved
							t.AnchorSeq = e.Seq
							semantic = true
							if end.Outcome == pb.TurnOutcome_TURN_OUTCOME_ABORTED {
								t.Status = "paused"
								t.Reason = "source_turn_interrupted"
							} else {
								at := now
								if e.Time != nil {
									at = e.Time.AsTime()
								}
								at = at.Add(time.Duration(t.Spec.Trigger.DelaySeconds) * time.Second)
								t.NextRunAt = &at
								t.Status = "scheduled"
							}
							return false
						}
						t.AnchorSeq = e.Seq
						cursor = true
						return true
					})
					if err != nil {
						slog.Warn("scan scheduled source events", "session", t.AnchorSession, "err", errClass(err))
					}
				}
				s.mu.Lock()
				exited := s.meta.Exited
				s.mu.Unlock()
				if exited && t.Status == "waiting_turn" {
					saved := t.AnchorSeq
					t.AnchorSeq = startAnchor
					ensurePrev()
					t.AnchorSeq = saved
					t.Status = "paused"
					t.Reason = "source_exited_before_turn_end"
					semantic = true
				}
			}
		}
		if t.Active == nil && !t.Terminal() {
			if until := t.Spec.Trigger.Until; until != nil && (now.After(*until) || t.NextRunAt != nil && t.NextRunAt.After(*until)) {
				ensurePrev()
				if d.expireSchedule(t, now) {
					semantic = true
				}
			}
		}
		if t.Active == nil && t.ManualRequest != nil {
			if d.lateRuns[t.ID] == "" && t.Status != "uncertain" {
				ensurePrev()
				var manualChanged bool
				dispatch, manualChanged = d.prepareManualDispatch(t, now)
				semantic = semantic || manualChanged
			}
		}
		if t.Status == "scheduled" && t.Active == nil && t.NextRunAt != nil && !now.Before(*t.NextRunAt) {
			ensurePrev()
			semantic = true
			late := t.Spec.LateSeconds
			if late == 0 {
				late = 86400
			}
			// Of an interval's occurrences missed while the machine slept
			// or the daemon was down, only the most recent is caught up,
			// and it is the one the time allowed for that is measured from.
			if tr := t.Spec.Trigger; tr.Type == "interval" {
				interval := time.Duration(tr.IntervalSeconds) * time.Second
				latest := t.NextRunAt.Add(now.Sub(*t.NextRunAt) / interval * interval)
				t.NextRunAt = &latest
			}
			if tr := t.Spec.Trigger; tr.Type == "calendar" {
				latest := tr.LatestCalendar(now)
				if !latest.IsZero() && latest.After(*t.NextRunAt) {
					t.NextRunAt = &latest
				}
			}
			if last := lastAutomaticRun(t); recurringTrigger(t.Spec.Trigger) && last != nil && last.ScheduledAt.Equal(*t.NextRunAt) {
				d.nextSchedule(t, now)
			} else if now.Sub(*t.NextRunAt) > time.Duration(late)*time.Second {
				run := schedule.Run{ID: newID(8), ScheduledAt: *t.NextRunAt, StartedAt: now, EndedAt: &now, Status: "skipped", Reason: "catch_up_window_expired"}
				t.Runs = appendRun(t.Runs, run)
				d.nextSchedule(t, now)
			} else if tr := t.Spec.Trigger; tr.Type == "calendar" && t.LastCalendarDate == calendarDate(tr, *t.NextRunAt) {
				d.nextSchedule(t, now)
			} else if t.Spec.Trigger.MaxRuns > 0 && t.Dispatches >= t.Spec.Trigger.MaxRuns {
				t.Status = "completed"
				t.NextRunAt = nil
				t.Reason = "run_limit_reached"
			} else {
				if err := d.restrictMCPTask(t, false); t.ScopedSession != "" && err != nil {
					if !errors.Is(err, errMCPModeObservation) {
						t.Status, t.Reason = "paused", "agent_schedule_permissions_changed"
						if errors.Is(err, errMCPMinimumInterval) {
							t.Reason = "agent_schedule_interval_below_minimum"
						}
					}
				} else {
					t.Active = &schedule.Run{ID: newID(8), RequestID: "schedule-" + newID(16), ScheduledAt: *t.NextRunAt, StartedAt: now, Status: "dispatching", TargetType: t.Spec.Target.Type, TaskTitle: t.Spec.Title, NotifyOnFinish: effectiveNotify(t.Spec.Notify) == "finish", NotificationSessionID: scheduleNotificationSession(t)}
					t.Status = "dispatching"
					t.Dispatches++
					if t.Spec.Trigger.Type == "calendar" {
						t.LastCalendarDate = calendarDate(t.Spec.Trigger, t.Active.ScheduledAt)
					}
					dispatch = true
				}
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

	if len(pending) > 0 {
		if err := d.saveSchedulesWithVisibilityLocked(visibleChanged); err != nil {
			if !fileReplaced(err) {
				for _, p := range pending {
					if p.prev != nil {
						d.tasks[p.id] = p.prev
					}
					if p.hadLate {
						d.lateRuns[p.id] = p.late
					} else {
						delete(d.lateRuns, p.id)
					}
				}
			} else {
				for _, p := range pending {
					if !p.dispatch {
						continue
					}
					if cur := d.tasks[p.id]; cur != nil && cur.Active != nil && cur.Active.Status == "dispatching" {
						d.uncertainDispatchLocked(cur, "could_not_persist_dispatch_result")
					}
				}
			}
			if anyCursorChanged && !d.scheduleCursorDirty {
				d.scheduleCursorDirty = true
				d.scheduleCursorDirtySince = now
			}
			logSaveSchedulesError(err)
			return nil
		}
		for _, p := range pending {
			if p.dispatch {
				dispatches = append(dispatches, schedule.Clone(d.tasks[p.id]))
			}
		}
		return dispatches
	}

	if anyCursorChanged && !d.scheduleCursorDirty {
		d.scheduleCursorDirty = true
		d.scheduleCursorDirtySince = now
	}
	if d.scheduleCursorDirty && !now.Before(d.scheduleCursorDirtySince.Add(d.scheduleCursorFlushIntervalOrDefault())) {
		if err := d.saveSchedulesWithVisibilityLocked(false); err != nil {
			logSaveSchedulesError(err)
		}
	}
	return dispatches
}

// Manual admission and its result never touch the automatic plan.
func (d *Daemon) prepareManualDispatch(t *schedule.Task, now time.Time) (bool, bool) {
	if d.lateRuns[t.ID] != "" || t.Status == "uncertain" {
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
	case t.Status == "failed" && !(request.RetryFailed && oneShotTrigger(t.Spec.Trigger)) || t.Terminal():
		run.Status, run.Reason = "skipped", "task_"+t.Status+"_before_manual_dispatch"
	case now.Sub(request.RequestedAt) > time.Duration(late)*time.Second:
		run.Status, run.Reason = "skipped", "catch_up_window_expired"
	case t.Spec.Trigger.Until != nil && now.After(*t.Spec.Trigger.Until):
		run.Status, run.Reason = "skipped", "until_reached"
	default:
		if t.ScopedSession != "" {
			if err := d.restrictMCPTask(t, false); err != nil {
				if errors.Is(err, errMCPModeObservation) {
					t.ManualRequest = request
					return false, false
				}
				run.Status, run.Reason = "failed", "agent_schedule_permissions_changed"
				if errors.Is(err, errMCPMinimumInterval) {
					run.Reason = "agent_schedule_interval_below_minimum"
				}
			}
		}
	}
	if run.Status != "dispatching" {
		run.EndedAt = &now
		t.Runs = appendRun(t.Runs, run)
		return false, true
	}
	t.Active = &run
	return true, true
}

// launchScheduledSession only reads its detached task snapshot.
func (d *Daemon) launchScheduledSession(ctx context.Context, t *schedule.Task) (*session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var s *session
	var err error
	target := t.Spec.Target
	if target.Type == "resume_session" {
		s, err = d.exact(target.Session)

	} else {
		kind, _ := scheduleAgent(target.Agent)
		mode, _ := scheduleMode(target.Mode)
		// Without a source, use the same login-shell launch as client creation.
		// A run continues its source session's way: one that started
		// through the login shell does so again (its environment is
		// computed then), any other keeps the saved environment. A run
		// derived from a terminal is terminal-origin even when its saved
		// environment cannot be read: it must not fall back to the
		// daemon's CLI.
		var env map[string]string
		shell := t.SourceSession == ""
		if t.SourceSession != "" {
			if m, err := loadMeta(d.sessionDir(t.SourceSession)); err == nil {
				shell = m.Shell
			}
			env, _ = readEnvFile(filepath.Join(d.sessionDir(t.SourceSession), "env.json"))
		}
		terminal := t.SourceSession != "" && !shell
		// No prompt here: the scheduled input uses its own stable request ID.
		s, err = d.createByContext(ctx, &pb.CreateSessionRequest{Cwd: target.Cwd, Agent: kind, Model: target.Model, Effort: target.Effort, Mode: mode, Env: env, Orchestrator: pbOrchFromSchedule(target.Orchestrator)}, &pb.Origin{Kind: pb.OriginKind_ORIGIN_KIND_SYSTEM, ScheduledTaskId: t.ID, ScheduledRunId: t.Active.ID}, shell, terminal, "the session's saved PATH")
	}
	return s, err
}

func (d *Daemon) dispatchScheduled(ctx context.Context, snapshot *schedule.Task, now time.Time) {
	s, err := d.launchScheduledSession(ctx, snapshot)
	// Shutdown leaves the durable dispatching boundary for restart recovery,
	// even when launch or delivery concurrently returns another error.
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		if errors.Is(err, errAgentDisabled) {
			d.pauseDisabledAgentScheduledDispatch(ctx, snapshot, now)
			return
		}
		d.finishScheduledDispatch(ctx, snapshot, now, "could_not_start_session: "+err.Error(), nil)
		return
	}
	d.queueScheduledSession(ctx, snapshot, now, s)
}

func (d *Daemon) queueScheduledSession(ctx context.Context, snapshot *schedule.Task, now time.Time, s *session) {
	// Publication refusal and admission have one order, including the gap
	// between persisting the session identity and accepting its input.
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if snapshot.Spec.Target.Type == "resume_session" {
		s.mu.Lock()
		exited := s.meta.Exited
		s.mu.Unlock()
		if exited {
			_, err := d.resumeSessionLocked(ctx, s, originSystem)
			if errors.Is(err, errRunning) {
				s.mu.Lock()
				alive := !s.meta.Exited
				s.mu.Unlock()
				if alive {
					err = nil
				}
			}
			if err != nil {
				d.finishScheduledDispatch(ctx, snapshot, now, "could_not_start_session: "+err.Error(), nil)
				return
			}
		}
	}
	sessionID, after := s.info().Id, s.log.LastSeq()
	d.scheduleMu.Lock()
	t := d.dispatchingTaskLocked(snapshot)
	if t == nil || ctx.Err() != nil {
		d.scheduleMu.Unlock()
		return
	}
	t.Active.SessionID, t.Active.AfterSeq, t.Active.StartSeq = sessionID, after, after
	touchTask(t, now)
	// The session identity must be durable before input is accepted.
	if err := d.saveSchedulesLocked(); err != nil {
		d.uncertainDispatchLocked(t, "could_not_persist_execution")
		d.scheduleMu.Unlock()
		slog.Error("save scheduled execution", "task", snapshot.ID, "err", errClass(err))
		return
	}
	d.scheduleMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	origin := proto.Clone(originSystem).(*pb.Origin)
	origin.RequestId = snapshot.Active.RequestID
	origin.ScheduledTaskId, origin.ScheduledRunId = snapshot.ID, snapshot.Active.ID
	_, err := s.enqueueMode(snapshot.Spec.Message, snapshot.Active.RequestID, nil, origin, pb.SendMode_SEND_MODE_QUEUE)
	reason := ""
	if !queueAccepted(err) {
		reason = "could_not_queue_message"
	}
	d.finishScheduledDispatch(ctx, snapshot, now, reason, err)
}

func (d *Daemon) dispatchingTaskLocked(snapshot *schedule.Task) *schedule.Task {
	t := d.tasks[snapshot.ID]
	if t == nil || t.Active == nil || t.Active.ID != snapshot.Active.ID || t.Active.Status != "dispatching" {
		return nil
	}
	return t
}

func (d *Daemon) uncertainDispatchLocked(t *schedule.Task, reason string) {
	if t.Active.Manual {
		d.endScheduledRun(t, time.Now().UTC(), "uncertain", reason)
		return
	}
	t.Active.Status = "uncertain"
	t.Active.Reason = reason
	t.NextRunAt = nil
	if t.Status != "paused" && t.Status != "cancelled" {
		t.Status, t.Reason = "uncertain", reason
	}
}

func (d *Daemon) pauseDisabledAgentScheduledDispatch(ctx context.Context, snapshot *schedule.Task, now time.Time) {
	d.scheduleMu.Lock()
	defer d.scheduleMu.Unlock()
	t := d.dispatchingTaskLocked(snapshot)
	if t == nil || ctx.Err() != nil {
		return
	}
	reason := "agent_disabled:" + t.Spec.Target.Agent
	d.endScheduledRun(t, now, "skipped", reason)
	if t.Status != "cancelled" {
		t.Status = "paused"
		t.Reason = reason
		t.NextRunAt = nil
	}
	touchTask(t, now)
	if err := d.saveSchedulesLocked(); err != nil {
		if t.Active != nil {
			d.uncertainDispatchLocked(t, "could_not_persist_dispatch_result")
		}
		slog.Error("save disabled-agent scheduled pause", "task", t.ID, "err", errClass(err))
	}
}

func (d *Daemon) finishScheduledDispatch(ctx context.Context, snapshot *schedule.Task, now time.Time, reason string, deliveryErr error) {
	d.scheduleMu.Lock()
	defer d.scheduleMu.Unlock()
	t := d.dispatchingTaskLocked(snapshot)
	if t == nil || ctx.Err() != nil {
		return
	}
	run := t.Active
	if reason != "" {
		d.endScheduledRun(t, now, "failed", reason)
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
	if err := d.saveSchedulesLocked(); err != nil {
		// Effects may already have happened. Never restore a dispatchable task.
		if t.Active != nil {
			d.uncertainDispatchLocked(t, "could_not_persist_dispatch_result")
		}
		slog.Error("save scheduled dispatch result", "task", t.ID, "err", errClass(err))
	}
}

const scheduledBackgroundTimeoutReason = "background_timeout"

func (d *Daemon) watchScheduledRun(t *schedule.Task, now time.Time) bool {
	semantic, cursor := d.watchScheduledRunDetailed(t, now, nil)
	return semantic || cursor
}

func (d *Daemon) watchScheduledRunDetailed(t *schedule.Task, now time.Time, beforeSemantic func()) (semantic, cursor bool) {
	run := t.Active
	if run.Status == "uncertain" || run.Status == "dispatching" {
		return false, false
	}
	startAfter := run.AfterSeq
	captureSemantic := func() {
		if !semantic {
			if beforeSemantic != nil {
				saved := run.AfterSeq
				run.AfterSeq = startAfter
				beforeSemantic()
				run.AfterSeq = saved
			}
			semantic = true
		}
	}
	s, err := d.exact(run.SessionID)
	if err != nil {
		captureSemantic()
		d.endScheduledRun(t, now, "failed", "execution_session_missing")
		return true, false
	}
	var priorEnd struct {
		turnID  string
		status  string
		reason  string
		endedAt *time.Time
	}
	if s.log.LastSeq() > startAfter {
		err = scanEventsSince(s.log, startAfter, func(e *pb.Event) bool {
			run.AfterSeq = e.Seq
			cursor = true
			if in := e.GetInputState(); in != nil && in.RequestId == run.RequestID {
				if run.InputPaused != in.Paused {
					captureSemantic()
					run.InputPaused = in.Paused
				}
				switch in.Status {
				case pb.InputStatus_INPUT_STATUS_SUBMITTED:
					if run.Status == "queued" {
						captureSemantic()
						run.Status = "submitted"
					}
				case pb.InputStatus_INPUT_STATUS_UNCONFIRMED:
					captureSemantic()
					if d.lateRuns == nil {
						d.lateRuns = map[string]string{}
					}
					if !run.Manual {
						d.lateRuns[t.ID] = run.ID
					}
					d.endScheduledRun(t, now, "uncertain", unconfirmedRun)
					return false
				case pb.InputStatus_INPUT_STATUS_CANCELED:
					captureSemantic()
					d.endScheduledRun(t, now, "cancelled", "message_cancelled")
					return false
				case pb.InputStatus_INPUT_STATUS_FAILED, pb.InputStatus_INPUT_STATUS_NEEDS_TERMINAL:
					captureSemantic()
					d.endScheduledRun(t, now, "failed", "message_delivery_failed")
					return false
				}
			}
			if msg := e.GetUserMessage(); msg != nil && msg.RequestId == run.RequestID {
				captureSemantic()
				run.MessageSeen = true
				run.TurnID = e.TurnId
				run.Status = "running"
			} else if run.MessageSeen {
				human := humanOrigin(e.Origin) && (e.GetUserMessage() != nil || e.GetSessionState() != nil && e.GetSessionState().Detail == "resumed")
				otherScheduled := e.GetUserMessage() != nil && e.Origin.GetScheduledRunId() != "" && e.Origin.GetScheduledRunId() != run.ID
				if human || otherScheduled {
					captureSemantic()
					run.FollowupsClosed = true
					if run.PendingStatus != "" {
						endedAt := now
						if run.PendingEndedAt != nil {
							endedAt = *run.PendingEndedAt
						}
						d.endScheduledRun(t, endedAt, run.PendingStatus, run.PendingReason)
						return false
					}
					if priorEnd.status != "" && (e.TurnId == "" || priorEnd.turnID == "" || e.TurnId == priorEnd.turnID) {
						endedAt := now
						if priorEnd.endedAt != nil {
							endedAt = *priorEnd.endedAt
						}
						d.endScheduledRun(t, endedAt, priorEnd.status, priorEnd.reason)
						return false
					}
					run.HumanTakenOver = true
				}
			}
			if e.GetTurnStarted() != nil && run.MessageSeen && !run.HumanTakenOver {
				if run.PendingStatus != "" {
					priorEnd.turnID = e.TurnId
					priorEnd.status = run.PendingStatus
					priorEnd.reason = run.PendingReason
					priorEnd.endedAt = run.PendingEndedAt
				}
				if (e.TurnId != "" && run.TurnID != e.TurnId) || run.PendingStatus != "" || run.PendingReason != "" || run.PendingEndedAt != nil || run.BackgroundWaitSince != nil {
					captureSemantic()
				}
				if e.TurnId != "" {
					run.TurnID = e.TurnId
				}
				run.PendingStatus = ""
				run.PendingReason = ""
				run.PendingEndedAt = nil
				run.BackgroundWaitSince = nil
			} else if e.GetTurnContext() == nil {
				priorEnd.status = ""
			}
			if notice := e.GetScheduledNotification(); notice != nil && notice.RunId == run.ID && e.Seq > run.NotificationSeq {
				captureSemantic()
				recordRunNotification(run, e)
			}
			if msg := e.GetAgentMessage(); msg != nil && run.MessageSeen && !run.HumanTakenOver && (run.TurnID == "" || e.TurnId == "" || e.TurnId == run.TurnID) && msg.Phase == "final_answer" {
				if next := finalRunSummary(msg.Text); run.FinalSummary != next {
					captureSemantic()
					run.FinalSummary = next
				}
			}
			if end := e.GetTurnEnded(); end != nil && run.MessageSeen && (run.TurnID == "" || e.TurnId == "" || e.TurnId == run.TurnID) {
				captureSemantic()
				status := "completed"
				reason := ""
				if end.Outcome == pb.TurnOutcome_TURN_OUTCOME_ABORTED {
					status = "interrupted"
					reason = "execution_interrupted"
				}
				endedAt := now
				if e.Time != nil {
					endedAt = e.Time.AsTime()
				}
				run.PendingStatus = status
				run.PendingReason = reason
				run.PendingEndedAt = &endedAt
				waitSince := endedAt
				run.BackgroundWaitSince = &waitSince
			}
			return true
		})
		if err != nil {
			slog.Warn("scan scheduled execution events", "session", run.SessionID, "err", errClass(err))
		}
	}
	if t.Active != run {
		return true, cursor
	}
	if !run.Manual {
		nextStatus, nextReason := t.Status, t.Reason
		// Cursor and message/turn identity are persisted together. Replaying after
		// restart cannot mistake an unrelated earlier turn for this execution.
		if run.InputPaused && nextStatus != "cancelled" && (nextStatus != "paused" || nextReason == "execution_input_paused") {
			nextStatus = "paused"
			nextReason = "execution_input_paused"
		} else if !run.InputPaused && nextStatus == "paused" && nextReason == "execution_input_paused" {
			nextStatus = run.Status
			nextReason = ""
		}
		if nextStatus != "paused" && nextStatus != "cancelled" {
			nextStatus = run.Status
		}
		if nextStatus != t.Status || nextReason != t.Reason {
			captureSemantic()
			t.Status, t.Reason = nextStatus, nextReason
		}
	}
	s.mu.Lock()
	exited := s.meta.Exited
	running := s.running
	backgroundPossible := s.backgroundPossible
	s.mu.Unlock()
	if run.PendingStatus != "" && (run.HumanTakenOver || (!running && !backgroundPossible)) {
		captureSemantic()
		endedAt := now
		if run.PendingEndedAt != nil {
			endedAt = *run.PendingEndedAt
		}
		d.endScheduledRun(t, endedAt, run.PendingStatus, run.PendingReason)
		return true, cursor
	}
	if exited {
		captureSemantic()
		d.endScheduledRun(t, now, "failed", "execution_session_exited")
		return true, cursor
	}
	if run.PendingStatus != "" && !running && backgroundPossible && run.BackgroundWaitSince != nil && !now.Before(run.BackgroundWaitSince.Add(d.scheduledBackgroundTimeout())) {
		captureSemantic()
		d.endScheduledRun(t, now, "failed", scheduledBackgroundTimeoutReason)
		return true, cursor
	}
	return semantic, cursor
}

// unconfirmedRun is why an execution ended uncertain when its message was
// reported UNCONFIRMED.
const unconfirmedRun = "message_submission_unconfirmed"

// reconfirmScheduledRun takes up again the execution of a task that ended
// uncertain because its message was reported UNCONFIRMED, once the CLI's
// record confirms the message after all (inject.go, confirmLate), and
// reports whether any state (including the scan cursor) changed. Until then, and for good if no record comes, the
// task stays uncertain; the message is never sent again. A task paused
// meanwhile stays paused: its execution is followed to the end all the
// same, as one that was running when the task was paused. Any other
// operation on the task moves on from that execution (scheduleCommand).
func (d *Daemon) reconfirmScheduledRun(t *schedule.Task, now time.Time) bool {
	semantic, _ := d.reconfirmScheduledRunDetailed(t, now, nil)
	return semantic
}

func (d *Daemon) reconfirmScheduledRunDetailed(t *schedule.Task, now time.Time, beforeSemantic func()) (semantic, cursor bool) {
	id, ok := d.lateRuns[t.ID]
	paused := t.Status == "paused"
	if t.Active != nil || !ok || !paused && (t.Status != "uncertain" || t.Reason != unconfirmedRun) || len(t.Runs) == 0 {
		return false, false
	}
	index := -1
	for i := range t.Runs {
		if t.Runs[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return false, false
	}
	last := &t.Runs[index]
	if last.Status != "uncertain" || last.Reason != unconfirmedRun {
		return false, false
	}
	s, err := d.exact(last.SessionID)
	if err != nil {
		return false, false
	}
	startAfter := last.AfterSeq
	if s.log.LastSeq() <= startAfter {
		return false, false
	}
	err = scanEventsSince(s.log, startAfter, func(e *pb.Event) bool {
		if in := e.GetInputState(); in != nil && in.RequestId == last.RequestID && in.Status == pb.InputStatus_INPUT_STATUS_SUBMITTED {
			if beforeSemantic != nil {
				saved := last.AfterSeq
				last.AfterSeq = startAfter
				beforeSemantic()
				last.AfterSeq = saved
			}
			last.AfterSeq = e.Seq
			semantic = true
			run := *last
			run.Status, run.Reason, run.EndedAt = "submitted", "", nil
			t.Runs = append(t.Runs[:index], t.Runs[index+1:]...)
			t.Active = &run
			if !paused {
				t.Status, t.Reason = run.Status, ""
			}
			delete(d.lateRuns, t.ID)
			d.watchScheduledRunDetailed(t, now, nil)
			return false
		}
		last.AfterSeq = e.Seq
		cursor = true
		return true
	})
	if err != nil {
		slog.Warn("scan uncertain scheduled execution events", "session", last.SessionID, "err", errClass(err))
	}
	return semantic, cursor
}
func (d *Daemon) endScheduledRun(t *schedule.Task, now time.Time, status, reason string) {
	manual := t.Active.Manual
	retryFailed := t.Active.RetryFailed
	t.Active.PendingStatus = ""
	t.Active.PendingReason = ""
	t.Active.PendingEndedAt = nil
	t.Active.BackgroundWaitSince = nil
	t.Active.HumanTakenOver = false
	t.Active.Status = status
	t.Active.Reason = reason
	t.Active.EndedAt = &now
	t.Runs = appendRun(t.Runs, *t.Active)
	t.Active = nil
	if manual {
		if retryFailed && oneShotTrigger(t.Spec.Trigger) && t.Status == "failed" && status == "completed" {
			t.Status, t.Reason, t.NextRunAt = "completed", "explicit_retry_succeeded", nil
		}
		return
	}
	if t.Status == "cancelled" {
		return
	}
	if t.Status == "paused" {
		if status == "completed" {
			pausedReason := t.Reason
			d.nextSchedule(t, now)
			if t.Status == "completed" && (pausedReason == "user_paused" || pausedReason == "execution_input_paused" || pausedReason == "") {
				t.Reason = "completed_while_paused"
			} else {
				t.Reason = pausedReason
			}
			t.Status = "paused"
		}
		return
	}
	if status != "completed" {
		if status == "interrupted" {
			status = "paused"
		}
		t.Status = status
		t.Reason = reason
		t.NextRunAt = nil
		return
	}
	d.nextSchedule(t, now)
}

func (d *Daemon) nextSchedule(t *schedule.Task, now time.Time) {
	defer d.expireSchedule(t, now)
	tr := t.Spec.Trigger
	t.Reason = ""
	if tr.MaxRuns > 0 && t.Dispatches >= tr.MaxRuns {
		t.Status = "completed"
		t.NextRunAt = nil
		t.Reason = "run_limit_reached"
		return
	}
	switch {
	case tr.Type == "interval":
		next := nextInterval(t, now)
		t.NextRunAt = &next
		t.Status = "scheduled"
	case tr.Type == "calendar":
		next := nextCalendar(t, now)
		if next.IsZero() {
			t.NextRunAt = nil
			t.Status, t.Reason = "paused", "no_upcoming_calendar_occurrence"
		} else {
			t.NextRunAt, t.Status = &next, "scheduled"
		}
	case tr.Type == "after_turn" && tr.Repeat:
		next := now.Add(time.Duration(tr.DelaySeconds) * time.Second)
		t.NextRunAt = &next
		t.Status = "scheduled"
	default:
		t.Status = "completed"
		t.NextRunAt = nil
	}
}

// Preserve an unconsumed future cursor. Otherwise round up on the initial
// phase, ignoring manual results, and never repeat a consumed occurrence.
func nextInterval(t *schedule.Task, now time.Time) time.Time {
	last := lastAutomaticRun(t)
	if t.NextRunAt != nil && t.NextRunAt.After(now) && (last == nil || t.NextRunAt.After(last.ScheduledAt)) {
		return *t.NextRunAt
	}
	threshold := now
	if last != nil && !threshold.After(last.ScheduledAt) {
		threshold = last.ScheduledAt.Add(time.Nanosecond)
	}
	next := intervalPhase(t)
	interval := time.Duration(t.Spec.Trigger.IntervalSeconds) * time.Second
	if next.Before(threshold) {
		next = next.Add(threshold.Sub(next) / interval * interval)
		if next.Before(threshold) {
			next = next.Add(interval)
		}
	}
	return next
}

func intervalPhase(t *schedule.Task) time.Time {
	if t.IntervalPhase != nil {
		return *t.IntervalPhase
	}
	if t.Spec.Trigger.At != nil {
		return *t.Spec.Trigger.At
	}
	return t.CreatedAt.Add(time.Duration(t.Spec.Trigger.DelaySeconds) * time.Second)
}

func sameIntervalTiming(a, b schedule.Trigger) bool {
	if a.Type != "interval" || b.Type != "interval" || a.IntervalSeconds != b.IntervalSeconds || a.DelaySeconds != b.DelaySeconds {
		return false
	}
	if a.At == nil || b.At == nil {
		return a.At == nil && b.At == nil
	}
	return a.At.Equal(*b.At)
}

func lastAutomaticRun(t *schedule.Task) *schedule.Run {
	for i := len(t.Runs) - 1; i >= 0; i-- {
		run := &t.Runs[i]
		if run.Manual || run.Status == "skipped" {
			continue
		}
		return run
	}
	return nil
}

// expireSchedule also bounds a future cursor. Active executions finish normally.
func (d *Daemon) expireSchedule(t *schedule.Task, now time.Time) bool {
	until := t.Spec.Trigger.Until
	if until == nil || t.Active != nil || t.Terminal() {
		return false
	}
	if now.After(*until) || t.NextRunAt != nil && t.NextRunAt.After(*until) {
		t.Status, t.Reason, t.NextRunAt = "completed", "until_reached", nil
		return true
	}
	return false
}

func calendarDate(tr schedule.Trigger, at time.Time) string {
	return tr.CalendarDateFor(at)
}

// Only dates durably reserved by actual automatic dispatches are occupied;
// skipped occurrences and their bookkeeping times are irrelevant.
func nextCalendar(t *schedule.Task, now time.Time) time.Time {
	return t.Spec.Trigger.NextCalendarAfter(now, t.LastCalendarDate).At
}

func (d *Daemon) isEvictableTerminalTaskLocked(t *schedule.Task, now time.Time, minAge time.Duration) bool {
	if t == nil || !t.Terminal() {
		return false
	}
	if t.Active != nil || d.lateRuns[t.ID] != "" || t.ManualRequest != nil {
		return false
	}
	if hasPendingFinishNotifications(t) || hasPendingScheduledFollowups(t) {
		return false
	}
	lastAt := t.UpdatedAt
	if lastAt.IsZero() {
		lastAt = t.CreatedAt
	}
	if lastAt.IsZero() || now.Sub(lastAt) < minAge {
		return false
	}
	return true
}

func (d *Daemon) evictExpiredTerminalTasksLocked(now time.Time, maxCount int) []*schedule.Task {
	minAge := d.retentionAgeOrDefault()
	type candidate struct {
		t      *schedule.Task
		lastAt time.Time
	}
	var cands []candidate
	for _, t := range d.tasks {
		if !d.isEvictableTerminalTaskLocked(t, now, minAge) {
			continue
		}
		lastAt := t.UpdatedAt
		if lastAt.IsZero() {
			lastAt = t.CreatedAt
		}
		cands = append(cands, candidate{t: t, lastAt: lastAt})
	}
	sort.Slice(cands, func(i, j int) bool {
		if !cands[i].lastAt.Equal(cands[j].lastAt) {
			return cands[i].lastAt.Before(cands[j].lastAt)
		}
		return cands[i].t.ID < cands[j].t.ID
	})
	if maxCount > 0 && len(cands) > maxCount {
		cands = cands[:maxCount]
	}
	evicted := make([]*schedule.Task, 0, len(cands))
	for _, c := range cands {
		delete(d.tasks, c.t.ID)
		evicted = append(evicted, c.t)
	}
	return evicted
}

// pruneTerminalTasks removes old terminal scheduled tasks past retention age
// that have no active runs, late runs, pending notifications, or follow-ups.
func (d *Daemon) pruneTerminalTasks(ctx context.Context) int {
	if ctx.Err() != nil {
		return 0
	}
	now := d.retentionNowTime().UTC()
	d.scheduleMu.Lock()
	defer d.scheduleMu.Unlock()
	evicted := d.evictExpiredTerminalTasksLocked(now, 0)
	if len(evicted) == 0 {
		return 0
	}
	if err := d.saveSchedulesLocked(); err != nil {
		if !fileReplaced(err) {
			for _, old := range evicted {
				d.tasks[old.ID] = old
			}
			logSaveSchedulesError(err)
			return 0
		}
		logSaveSchedulesError(err)
	}
	slog.Info("pruned old terminal scheduled tasks", "count", len(evicted))
	return len(evicted)
}

// Cursors are durable recovery bookkeeping, not client-visible changes.
func visibleTask(t *schedule.Task) []byte {
	t = schedule.Clone(t)
	t.Revision = 0
	t.UpdatedAt = time.Time{}
	t.AnchorSeq = 0
	t.IntervalPhase = nil
	if t.Active != nil {
		t.Active.AfterSeq = 0
		t.Active.PendingStatus = ""
		t.Active.PendingReason = ""
		t.Active.PendingEndedAt = nil
		t.Active.BackgroundWaitSince = nil
		t.Active.HumanTakenOver = false
	}
	for i := range t.Runs {
		t.Runs[i].AfterSeq = 0
		t.Runs[i].FollowupsClosed = false
		t.Runs[i].NotificationSeq = 0
	}
	b, _ := json.Marshal(t)
	return b
}
func visibleSchedules(tasks map[string]*schedule.Task) []byte {
	out := map[string]json.RawMessage{}
	for id, t := range tasks {
		out[id] = visibleTask(t)
	}
	b, _ := json.Marshal(out)
	return b
}

// finalRunSummary is the reply as one line of plain text, for the run
// list and the completion notification: Markdown marks would show there
// as they are, so headings, quotes, list and table marks, fences, emphasis,
// inline code and link targets go.
func finalRunSummary(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = plainLine(strings.TrimSpace(line))
	}
	text = strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
	runes := []rune(text)
	if len(runes) > 200 {
		runes = runes[:200]
	}
	return string(runes)
}

func plainLine(line string) string {
	if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") || tableRule(line) {
		return ""
	}
	for strings.HasPrefix(line, ">") {
		line = strings.TrimSpace(line[1:])
	}
	n := 0
	for n < len(line) && line[n] == '#' {
		n++
	}
	if n > 0 && n <= 6 && n < len(line) && unicode.IsSpace(rune(line[n])) {
		line = strings.TrimSpace(line[n:])
	}
	if len(line) > 1 && strings.ContainsRune("-*+", rune(line[0])) && unicode.IsSpace(rune(line[1])) {
		line = strings.TrimSpace(line[1:])
	}
	if strings.HasPrefix(line, "[ ] ") || strings.HasPrefix(line, "[x] ") || strings.HasPrefix(line, "[X] ") {
		line = line[4:]
	}
	if strings.HasPrefix(line, "|") {
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for j, c := range cells {
			cells[j] = strings.TrimSpace(c)
		}
		line = strings.Join(cells, " ")
	}
	line = strings.NewReplacer("**", "", "~~", "", "`", "").Replace(line)
	return plainLinks(line)
}

// tableRule says whether line is the rule under a table's header, like
// "|---|:--:|".
func tableRule(line string) bool {
	if !strings.Contains(line, "-") || !strings.Contains(line, "|") {
		return false
	}
	return strings.Trim(line, "|-: ") == ""
}

// plainLinks keeps the text of [text](target) links and images.
func plainLinks(line string) string {
	var b strings.Builder
	for {
		open := strings.Index(line, "[")
		if open < 0 {
			break
		}
		mid := strings.Index(line[open:], "](")
		if mid < 0 {
			break
		}
		mid += open
		end := strings.Index(line[mid:], ")")
		if end < 0 {
			break
		}
		end += mid
		start := open
		if start > 0 && line[start-1] == '!' {
			start--
		}
		b.WriteString(line[:start])
		b.WriteString(line[open+1 : mid])
		line = line[end+1:]
	}
	b.WriteString(line)
	return b.String()
}

func (d *Daemon) watchScheduledFollowupsDetailed(t *schedule.Task, beforeSemantic func()) (semantic, cursor bool) {
	for i := range t.Runs {
		s, c := d.watchScheduledFollowupDetailed(&t.Runs[i], beforeSemantic)
		semantic = semantic || s
		cursor = cursor || c
	}
	return semantic, cursor
}

func hasPendingScheduledFollowups(t *schedule.Task) bool {
	for _, run := range t.Runs {
		if pendingScheduledFollowup(&run) {
			return true
		}
	}
	return false
}

func pendingScheduledFollowup(run *schedule.Run) bool {
	// Before message receipt, the delivery watcher owns the event cursor.
	return run.MessageSeen && !run.FollowupsClosed && run.SessionID != ""
}

func (d *Daemon) watchScheduledFollowupDetailed(run *schedule.Run, beforeSemantic func()) (semantic, cursor bool) {
	if !pendingScheduledFollowup(run) {
		return false, false
	}
	s, err := d.exact(run.SessionID)
	if err != nil {
		return false, false
	}
	startAfter := run.AfterSeq
	if s.log.LastSeq() <= startAfter {
		return false, false
	}
	captureSemantic := func() {
		if !semantic {
			if beforeSemantic != nil {
				saved := run.AfterSeq
				run.AfterSeq = startAfter
				beforeSemantic()
				run.AfterSeq = saved
			}
			semantic = true
		}
	}
	_ = scanEventsSince(s.log, startAfter, func(e *pb.Event) bool {
		run.AfterSeq = e.Seq
		cursor = true
		human := humanOrigin(e.Origin) && (e.GetUserMessage() != nil || e.GetSessionState() != nil && e.GetSessionState().Detail == "resumed")
		if e.GetSessionState() != nil && e.GetSessionState().Status == pb.SessionStatus_SESSION_STATUS_EXITED {
			captureSemantic()
			run.FollowupsClosed = true
			return false
		}
		if human || e.GetUserMessage() != nil && e.Origin.GetScheduledRunId() != "" && e.Origin.GetScheduledRunId() != run.ID {
			captureSemantic()
			run.FollowupsClosed = true
			return false
		}
		if n := e.GetScheduledNotification(); n != nil && n.RunId == run.ID && e.Seq > run.NotificationSeq {
			captureSemantic()
			recordRunNotification(run, e)
		}
		if m := e.GetAgentMessage(); m != nil && m.Phase == "final_answer" {
			if next := finalRunSummary(m.Text); run.FinalSummary != next {
				captureSemantic()
				run.FinalSummary = next
			}
		}
		return true
	})
	return semantic, cursor
}

func scheduleOrchFromPB(o *pb.OrchestratorSelection) *schedule.OrchestratorSelection {
	if isEmptyOrchestratorSelection(o) {
		return nil
	}
	return &schedule.OrchestratorSelection{
		PlannerModel:   o.PlannerModel,
		PlannerEffort:  o.PlannerEffort,
		ExecutorModel:  o.ExecutorModel,
		ExecutorEffort: o.ExecutorEffort,
	}
}

func pbOrchFromSchedule(o *schedule.OrchestratorSelection) *pb.OrchestratorSelection {
	if o.IsEmpty() {
		return nil
	}
	return &pb.OrchestratorSelection{
		PlannerModel:   o.PlannerModel,
		PlannerEffort:  o.PlannerEffort,
		ExecutorModel:  o.ExecutorModel,
		ExecutorEffort: o.ExecutorEffort,
	}
}
