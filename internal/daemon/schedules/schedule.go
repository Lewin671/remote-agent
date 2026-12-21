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
	"sync"
	"time"
	"unicode"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/contextio"
	"github.com/Lewin671/remote-agent/internal/outcome"
	"github.com/Lewin671/remote-agent/internal/protocol"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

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
		return errors.New("cannot load scheduled tasks; refusing to discard them")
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
		if t.Active != nil && t.Active.Status == "dispatching" {
			now := time.Now().UTC()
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

const defaultScheduleCursorFlushInterval = 20 * time.Second

func (m *Manager) cursorFlushIntervalOrDefault() time.Duration {
	if m.cursorFlushInterval > 0 {
		return m.cursorFlushInterval
	}
	return defaultScheduleCursorFlushInterval
}

func (m *Manager) saveLocked(path string, syncFn func(string) error) error {
	return m.saveWithVisibilityLocked(path, syncFn, true)
}

func (m *Manager) saveWithVisibilityLocked(path string, syncFn func(string) error, recomputeVisible bool) error {
	visible := m.visible
	revision := m.revision
	if recomputeVisible {
		visible = VisibleSchedules(m.tasks)
		if !bytes.Equal(visible, m.visible) {
			revision++
		}
	}
	b, err := json.Marshal(struct {
		Version  int                       `json:"version"`
		Revision uint64                    `json:"revision"`
		Tasks    map[string]*schedule.Task `json:"tasks"`
	}{1, revision, m.tasks})
	if err != nil {
		return err
	}
	err = writeFileSyncDir(path, b, syncFn)
	if err == nil || fileReplaced(err) {
		m.revision, m.visible = revision, visible
		m.cursorDirty = false
		m.cursorDirtySince = time.Time{}
	}
	return err
}

func logSaveSchedulesError(err error) {
	slog.Error("save scheduled tasks", "err", errClass(err))
}

func (m *Manager) flushDirtyCursors() {
	path, syncFn := m.sessions.StateFile()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.cursorDirty {
		return
	}
	if err := m.saveWithVisibilityLocked(path, syncFn, false); err != nil {
		logSaveSchedulesError(err)
	}
}

const (
	MaxNonTerminalTasks              = 100
	MaxScheduledTasks                = 1000     // creation admission only; includes terminal records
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
	return outcome.FinalError(connect.NewError(connect.CodeResourceExhausted, errors.New("daemon has reached the 100 non-terminal scheduled task limit")))
}

func touchTask(t *schedule.Task, now time.Time) { t.Revision++; t.UpdatedAt = now }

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
	return outcome.FinalError(connect.NewError(connect.CodeAborted, &protocol.RevisionConflictError{Message: "scheduled task changed; reload before editing"}))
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
		snap, unpin, err := m.sessions.PinSession(scope, true, false)
		if err != nil {
			return nil, mcpScheduleDenied()
		}
		unpin()
		hintSnap = snap
	} else if q.SessionId != "" && requiresScheduleAdmission(q.Operation) {
		snap, unpin, err := m.sessions.PinSession(q.SessionId, false, false)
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
		// Slow validation I/O (directory Stat, CLI model/arg validation, after_turn
		// event scan) runs outside m.mu and BEFORE admission so the admitted
		// snapshot reflects the freshest session state at commit time.
		pf, releasePins := m.prefetchRequest(ctx, q, origin, scope, hintSnap, policy)
		if err := ctx.Err(); err != nil {
			releasePins()
			return nil, err
		}
		var boundSnap *SessionSnapshot
		var boundValid func() bool
		if scope != "" {
			if requiresScheduleAdmission(q.Operation) {
				var err error
				boundSnap, boundValid, err = m.sessions.AdmitSession(q.Operation, scope, true)
				if err != nil {
					releasePins()
					if errors.Is(err, agent.ErrNotFound) {
						return nil, mcpScheduleDenied()
					}
					return nil, err
				}
			} else {
				snap, unpin, err := m.sessions.PinSession(scope, true, false)
				if err != nil {
					releasePins()
					return nil, mcpScheduleDenied()
				}
				unpin()
				boundSnap = snap
			}
		} else if q.SessionId != "" && requiresScheduleAdmission(q.Operation) {
			var err error
			boundSnap, boundValid, err = m.sessions.AdmitSession(q.Operation, q.SessionId, false)
			if err != nil {
				releasePins()
				return nil, err
			}
		}
		res, retry, err := m.executeAdmitted(q, origin, scope, boundSnap, boundValid, pf, path, syncFn, policy, attempt < 2)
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
		return nil, connect.NewError(connect.CodeUnavailable, ErrModeObservationUnavailable)
	}
	return nil, revisionConflict()
}

type schedulePrefetch struct {
	revision   uint64
	lateRunID  string
	lateStates map[string]SessionTickState

	sourceQuery string
	sourceSnap  *SessionSnapshot
	sourceErr   error

	targetQuery string
	targetSnap  *SessionSnapshot
	targetErr   error

	anchorQuery string
	anchorSnap  *SessionSnapshot
	anchorErr   error

	hasStat bool
	statCwd string
	statOK  bool
	statErr error

	hasAgent      bool
	agentName     string
	agentKind     pb.Agent
	agentFindOK   bool
	agentModel    string
	agentEffort   string
	agentMode     pb.ApprovalMode
	agentOrch     *pb.OrchestratorSelection
	agentInst     bool
	agentErr      error
	hasCheckArgs  bool
}

func (m *Manager) prefetchRequest(ctx context.Context, q *pb.ScheduleRequest, origin *pb.Origin, scope string, boundSnap *SessionSnapshot, policy Policy) (*schedulePrefetch, func()) {
	var unpins []func()
	release := func() {
		for i := len(unpins) - 1; i >= 0; i-- {
			unpins[i]()
		}
	}
	if ctx.Err() != nil {
		return nil, release
	}
	pf := &schedulePrefetch{}
	var spec schedule.Spec
	sourceSession := q.SessionId
	needSpecIO := false

	switch q.Operation {
	case "create":
		if len(q.SpecJson) > 64<<10 || len(q.RequestId) > 256 {
			return pf, release
		}
		decoded, err := schedule.DecodeSpec(q.SpecJson)
		if err != nil {
			return pf, release
		}
		if q.RequestId != "" {
			key := origin.DeviceId + ":" + q.RequestId
			if scope != "" {
				key = "mcp:" + scope + ":" + q.RequestId
			}
			m.mu.Lock()
			dup := false
			for _, t := range m.tasks {
				if t.CreationKey == key {
					dup = true
					break
				}
			}
			m.mu.Unlock()
			if dup {
				return pf, release
			}
		}
		spec = decoded
		if scope != "" && boundSnap != nil && boundSnap.ScheduleInfo != nil {
			// Apply freeze defaults for MCP create so prefetch resolves the exact target.
			info := boundSnap.ScheduleInfo
			if spec.Target.Type == "resume_session" && (spec.Target.Session == "current" || spec.Target.Session == "") {
				spec.Target.Session = info.Id
			} else if spec.Target.Type == "new_session" {
				if spec.Target.Mode == "" {
					spec.Target.Mode = boundSnap.ScheduleExactMode
				}
				if spec.Target.Agent == "" {
					spec.Target.Agent = boundSnap.AgentID
				}
				if spec.Target.Cwd == "" {
					spec.Target.Cwd = info.Cwd
				}
			}
		}
		needSpecIO = true
	case "update":
		if len(q.SpecJson) > 64<<10 {
			return pf, release
		}
		decoded, err := schedule.DecodeSpec(q.SpecJson)
		if err != nil {
			return pf, release
		}
		m.mu.Lock()
		existing := m.tasks[q.TaskId]
		var prevSpec schedule.Spec
		var prevSource string
		var lateSession string
		var lateAfter uint64
		skip := existing == nil
		if !skip {
			pf.revision = existing.Revision
			pf.lateRunID = m.lateRuns[q.TaskId]
			prevSpec = existing.Spec
			prevSource = existing.SourceSession
			if pf.lateRunID != "" {
				for i := range existing.Runs {
					if existing.Runs[i].ID == pf.lateRunID {
						lateSession = existing.Runs[i].SessionID
						lateAfter = existing.Runs[i].AfterSeq
						break
					}
				}
			}
		}
		hasActive := existing != nil && existing.Active != nil
		m.mu.Unlock()
		if skip || onlyScheduleTitleOrNotifyChanged(prevSpec, decoded) {
			return pf, release
		}
		if lateSession != "" {
			after := lateAfter
			pf.lateStates = m.sessions.InspectSessions(map[string]SessionTickQuery{lateSession: {ScanAfter: &after}})
		}
		if hasActive {
			return pf, release
		}
		spec = decoded
		if sourceSession == "" {
			sourceSession = prevSource
		}
		if scope != "" && boundSnap != nil && boundSnap.ScheduleInfo != nil {
			info := boundSnap.ScheduleInfo
			if spec.Target.Type == "resume_session" && (spec.Target.Session == "current" || spec.Target.Session == "") {
				spec.Target.Session = info.Id
			} else if spec.Target.Type == "new_session" {
				if spec.Target.Mode == "" {
					spec.Target.Mode = boundSnap.ScheduleExactMode
				}
				if spec.Target.Agent == "" {
					spec.Target.Agent = boundSnap.AgentID
				}
				if spec.Target.Cwd == "" {
					spec.Target.Cwd = info.Cwd
				}
			}
		}
		needSpecIO = true
	case "pause", "cancel", "resume":
		m.mu.Lock()
		existing := m.tasks[q.TaskId]
		var lateSession string
		var lateAfter uint64
		if existing != nil {
			pf.revision = existing.Revision
			pf.lateRunID = m.lateRuns[q.TaskId]
			if pf.lateRunID != "" {
				for i := range existing.Runs {
					if existing.Runs[i].ID == pf.lateRunID {
						lateSession = existing.Runs[i].SessionID
						lateAfter = existing.Runs[i].AfterSeq
						break
					}
				}
			}
			if q.Operation == "resume" && existing.Spec.Trigger.Type == "after_turn" && existing.NextRunAt == nil && existing.Reason != "completed_while_paused" {
				spec = existing.Spec
				sourceSession = existing.SourceSession
				needSpecIO = true
			}
		}
		m.mu.Unlock()
		if lateSession != "" {
			after := lateAfter
			pf.lateStates = m.sessions.InspectSessions(map[string]SessionTickQuery{lateSession: {ScanAfter: &after}})
		}
	default:
		return pf, release
	}

	if !needSpecIO {
		return pf, release
	}
	m.prefetchSpecIO(ctx, pf, spec, sourceSession, policy, &unpins)
	return pf, release
}

func (m *Manager) prefetchSpecIO(ctx context.Context, pf *schedulePrefetch, spec schedule.Spec, sourceSession string, policy Policy, unpins *[]func()) {
	pin := func(id string, scanAnchor bool) (*SessionSnapshot, error) {
		snap, unpin, err := m.sessions.PinSession(id, false, scanAnchor)
		if err != nil {
			return nil, err
		}
		*unpins = append(*unpins, unpin)
		return snap, nil
	}

	var source *SessionSnapshot
	if sourceSession != "" {
		pf.sourceQuery = sourceSession
		snap, err := pin(sourceSession, false)
		pf.sourceSnap, pf.sourceErr = snap, err
		if err == nil && snap != nil {
			source = snap
			sourceSession = snap.ID
		}
	}

	target := spec.Target
	switch target.Type {
	case "resume_session":
		id := target.Session
		if id == "current" || id == "" {
			id = sourceSession
		}
		pf.targetQuery = id
		if id == sourceSession && source != nil {
			pf.targetSnap = source
		} else {
			pf.targetSnap, pf.targetErr = pin(id, false)
		}
	case "new_session":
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
		}
		if filepath.IsAbs(target.Cwd) {
			st, err := contextio.Stat(ctx, target.Cwd)
			pf.hasStat = true
			pf.statCwd = target.Cwd
			pf.statOK = err == nil && st.IsDir()
			pf.statErr = err
			if ctx.Err() != nil {
				return
			}
		}
		if target.Agent == "" {
			target.Agent = policy.DefaultAgentID
		}
		kind, ok := m.sessions.FindAgent(target.Agent)
		pf.hasAgent = true
		pf.agentName = target.Agent
		pf.agentKind = kind
		pf.agentFindOK = ok
		if ok {
			mode, modeErr := scheduleMode(target.Mode)
			checkArgs := modeErr == nil
			if target.Orchestrator.IsEmpty() {
				target.Orchestrator = nil
			}
			orch := pbOrchFromSchedule(target.Orchestrator)
			inst, err := m.sessions.ValidateAgent(ctx, kind, target.Model, target.Effort, mode, orch, checkArgs)
			pf.agentModel = target.Model
			pf.agentEffort = target.Effort
			pf.agentMode = mode
			pf.agentOrch = orch
			pf.agentInst = inst
			pf.agentErr = err
			pf.hasCheckArgs = checkArgs
			if ctx.Err() != nil {
				return
			}
		}
	}

	if spec.Trigger.Type == "after_turn" {
		anchor := sourceSession
		if target.Type == "resume_session" {
			if pf.targetSnap != nil {
				anchor = pf.targetSnap.ID
			} else {
				id := target.Session
				if id == "current" || id == "" {
					id = sourceSession
				}
				anchor = id
			}
		}
		pf.anchorQuery = anchor
		if anchor != "" {
			pf.anchorSnap, pf.anchorErr = pin(anchor, true)
		}
	}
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

func (m *Manager) executeAdmitted(q *pb.ScheduleRequest, origin *pb.Origin, scope string, boundSnap *SessionSnapshot, boundValid func() bool, pf *schedulePrefetch, path string, syncFn func(string) error, policy Policy, canRetry bool) ([]byte, executeRetry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tasks == nil {
		m.tasks = map[string]*schedule.Task{}
	}
	if requiresScheduleAdmission(q.Operation) && boundValid != nil && !boundValid() {
		return nil, retryStaleAdmission, nil
	}
	if scope != "" && requiresScheduleAdmission(q.Operation) && m.sessionHasScheduledRunLocked(boundSnap) {
		return nil, retryNone, outcome.FinalError(connect.NewError(connect.CodePermissionDenied, errors.New("MCP cannot create, update, resume or run tasks during a scheduled execution")))
	}
	now := time.Now().UTC()
	if q.Operation == "list" {
		tasks := make([]*schedule.Task, 0, len(m.tasks))
		for _, t := range m.tasks {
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
		t := &schedule.Task{ID: newID(16), Revision: 1, Spec: spec, CreatedAt: now, UpdatedAt: now, SourceSession: q.SessionId, Source: "local", CreationKey: key, CreationHash: hash}
		if scope != "" {
			t.Source, t.ScopedSession = "agent", scope
			if err := restrictMCPTaskWithSnapshot(t, boundSnap, true); err != nil {
				restoreEvicted()
				return nil, retryNone, err
			}
		}
		if origin.Kind == pb.OriginKind_ORIGIN_KIND_CLIENT {
			t.Source = "client"
		}
		if retry, err := m.prepareTaskFromPrefetch(t, now, pf, boundSnap, policy, canRetry); retry {
			restoreEvicted()
			return nil, retryStaleAdmission, nil
		} else if err != nil {
			restoreEvicted()
			return nil, retryNone, err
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
			if scope == "" && notifyChanged {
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
		if retry, err := m.prepareTaskFromPrefetch(t, now, pf, boundSnap, policy, canRetry); retry {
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
	case "pause":
		if t.Status == "cancelled" {
			return nil, retryNone, outcome.FinalError(errors.New("cancelled tasks cannot be paused"))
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
			if err := restrictMCPTaskWithSnapshot(t, boundSnap, false); err != nil {
				return nil, retryNone, err
			}
		}
		if t.Status != "paused" && t.Status != "failed" && t.Status != "uncertain" {
			return nil, retryNone, outcome.FinalError(errors.New("only paused, failed or uncertain tasks can be resumed"))
		}
		if t.Status == "failed" && OneShotTrigger(t.Spec.Trigger) {
			return nil, retryNone, outcome.FinalError(connect.NewError(connect.CodeFailedPrecondition, errors.New("failed one-shot tasks cannot be resumed; use run (立即运行一次) for an extra execution, or update the definition to retry the plan")))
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
		} else if t.Spec.Trigger.Type == "after_turn" && prev.Reason != "completed_while_paused" {
			if retry, err := m.prepareTaskFromPrefetch(t, now, pf, boundSnap, policy, canRetry); retry {
				m.tasks[t.ID] = prev
				return nil, retryStaleAdmission, nil
			} else if err != nil {
				m.tasks[t.ID] = prev
				return nil, retryNone, err
			}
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
	return tr.Type == "at" || tr.Type == "after_turn" && !tr.Repeat
}

func recurringTrigger(tr schedule.Trigger) bool {
	return tr.Type == "interval" || tr.Type == "calendar" || tr.Type == "after_turn" && tr.Repeat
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

// PrepareSchedule validates and normalizes a candidate task outside Manager.mu.
func (m *Manager) PrepareSchedule(ctx context.Context, t *schedule.Task, now time.Time) error {
	policy := m.sessions.Policy()
	pf := &schedulePrefetch{}
	var unpins []func()
	defer func() {
		for i := len(unpins) - 1; i >= 0; i-- {
			unpins[i]()
		}
	}()
	m.prefetchSpecIO(ctx, pf, t.Spec, t.SourceSession, policy, &unpins)
	_, err := m.prepareTaskFromPrefetch(t, now, pf, nil, policy, false)
	return err
}

func (m *Manager) prepareTaskFromPrefetch(t *schedule.Task, now time.Time, pf *schedulePrefetch, boundSnap *SessionSnapshot, policy Policy, canRetry bool) (retry bool, resultErr error) {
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
	if tr.Until != nil && tr.Type != "interval" && tr.Type != "calendar" && !(tr.Type == "after_turn" && tr.Repeat) {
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
		if canRetry && pf != nil && pf.hasStat && pf.statCwd != target.Cwd {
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
		if canRetry && pf != nil && pf.hasAgent && (pf.agentName != target.Agent || (err == nil && (pf.agentModel != target.Model || pf.agentEffort != target.Effort || pf.agentMode != mode))) {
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
		at := NextCalendar(t, now)
		if at.IsZero() {
			t.NextRunAt = nil
			t.Status, t.Reason = "paused", "no_upcoming_calendar_occurrence"
		} else {
			t.NextRunAt, t.Status = &at, "scheduled"
		}
	case "at":
		if tr.At == nil || tr.At.IsZero() || tr.Repeat || tr.IntervalSeconds != 0 || tr.DelaySeconds != 0 {
			return false, errors.New("at requires a timestamp and no recurrence or delay")
		}
		at := tr.At.UTC()
		t.NextRunAt = &at
		t.Status = "scheduled"
	case "interval":
		if tr.IntervalSeconds < 1 || tr.Repeat {
			return false, errors.New("interval requires interval_seconds >= 1; repeat is only for after_turn")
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
			return false, errors.New("after_turn only accepts delay_seconds, repeat and max_runs")
		}
		if pf == nil || pf.anchorErr != nil || pf.anchorSnap == nil {
			return false, errors.New("after_turn needs a source session")
		}
		if pf.anchorSnap.AnchorErr != nil {
			return false, fmt.Errorf("read source session events: %w", pf.anchorSnap.AnchorErr)
		}
		if canRetry && boundSnap != nil && boundSnap.ID == pf.anchorSnap.ID && boundSnap.LastSeq > pf.anchorSnap.AnchorSeq {
			return true, nil
		}
		t.AnchorSession = pf.anchorSnap.ID
		t.AnchorSeq = pf.anchorSnap.AnchorSeq
		t.AnchorTurn = pf.anchorSnap.AnchorTurn
		if pf.anchorSnap.AnchorRunning && !pf.anchorSnap.Exited {
			t.Status = "waiting_turn"
		} else {
			at := now.Add(time.Duration(tr.DelaySeconds) * time.Second)
			t.NextRunAt = &at
			t.Status = "scheduled"
		}
	default:
		return false, errors.New("trigger type must be at, interval, calendar or after_turn")
	}
	expireSchedule(t, now)
	return false, nil
}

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
	if HasPendingFollowups(t) || HasPendingFinishNotifications(t) || t.Status == "waiting_turn" {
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
		if task.ScopedSession != "" && (task.ManualRequest != nil || task.Status == "waiting_turn" || task.Status == "scheduled" && task.NextRunAt != nil && !now.Before(*task.NextRunAt)) {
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

func (m *Manager) taskTickQueriesCoveredLocked(t *schedule.Task, queries map[string]SessionTickQuery) bool {
	coveredScan := func(id string, seq uint64) bool {
		if id == "" {
			return true
		}
		q, ok := queries[id]
		return ok && q.ScanAfter != nil && *q.ScanAfter <= seq
	}
	coveredSnap := func(id string) bool {
		if id == "" {
			return true
		}
		_, ok := queries[id]
		return ok
	}
	for i := range t.Runs {
		if pendingScheduledFollowup(&t.Runs[i]) && !coveredScan(t.Runs[i].SessionID, t.Runs[i].AfterSeq) {
			return false
		}
	}
	if t.Active != nil && t.Active.Status != "uncertain" && t.Active.Status != "dispatching" {
		if !coveredScan(t.Active.SessionID, t.Active.AfterSeq) {
			return false
		}
	} else if lateID := m.lateRuns[t.ID]; lateID != "" {
		for i := range t.Runs {
			if t.Runs[i].ID == lateID {
				if !coveredScan(t.Runs[i].SessionID, t.Runs[i].AfterSeq) {
					return false
				}
				break
			}
		}
	}
	if t.Status == "waiting_turn" && !coveredScan(t.AnchorSession, t.AnchorSeq) {
		return false
	}
	if t.ScopedSession != "" && (t.ManualRequest != nil || t.Status == "scheduled" || t.Status == "waiting_turn") && !coveredSnap(t.ScopedSession) {
		return false
	}
	return true
}

// PrepareDispatches advances active runs, followups, waiting_turn anchors,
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
		for i := range t.Runs {
			if pendingScheduledFollowup(&t.Runs[i]) {
				seq := t.Runs[i].AfterSeq
				addTickQuery(queries, t.Runs[i].SessionID, &seq)
			}
		}
		if t.Active != nil && t.Active.Status != "uncertain" && t.Active.Status != "dispatching" {
			seq := t.Active.AfterSeq
			addTickQuery(queries, t.Active.SessionID, &seq)
		} else if lateID := m.lateRuns[t.ID]; lateID != "" {
			for i := range t.Runs {
				if t.Runs[i].ID == lateID {
					seq := t.Runs[i].AfterSeq
					addTickQuery(queries, t.Runs[i].SessionID, &seq)
					break
				}
			}
		}
		if t.Status == "waiting_turn" {
			seq := t.AnchorSeq
			addTickQuery(queries, t.AnchorSession, &seq)
		}
		if t.ScopedSession != "" && (t.ManualRequest != nil || t.Status == "scheduled" || t.Status == "waiting_turn") {
			addTickQuery(queries, t.ScopedSession, nil)
		}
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
		if t.Status == "waiting_turn" {
			st := states[t.AnchorSession]
			if st.Snapshot == nil {
				ensurePrev()
				t.Status = "failed"
				t.Reason = "source_session_missing"
				semantic = true
			} else {
				startAnchor := t.AnchorSeq
				if st.ScanErr != nil {
					slog.Warn("scan scheduled source events", "session", t.AnchorSession, "err", errClass(st.ScanErr))
				} else {
					for _, e := range st.Events {
						if e.Seq <= startAnchor {
							continue
						}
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
							break
						}
						t.AnchorSeq = e.Seq
						cursor = true
					}
				}
				if st.Snapshot.Exited && t.Status == "waiting_turn" {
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
			semantic = true
			lateSec := t.Spec.LateSeconds
			if lateSec == 0 {
				lateSec = 86400
			}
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
				NextSchedule(t, now)
			} else if now.Sub(*t.NextRunAt) > time.Duration(lateSec)*time.Second {
				run := schedule.Run{ID: newID(8), ScheduledAt: *t.NextRunAt, StartedAt: now, EndedAt: &now, Status: "skipped", Reason: "catch_up_window_expired"}
				t.Runs = AppendRun(t.Runs, run)
				NextSchedule(t, now)
			} else if tr := t.Spec.Trigger; tr.Type == "calendar" && t.LastCalendarDate == CalendarDate(tr, *t.NextRunAt) {
				NextSchedule(t, now)
			} else if t.Spec.Trigger.MaxRuns > 0 && t.Dispatches >= t.Spec.Trigger.MaxRuns {
				t.Status = "completed"
				t.NextRunAt = nil
				t.Reason = "run_limit_reached"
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
					}
				} else {
					t.Active = &schedule.Run{ID: newID(8), RequestID: "schedule-" + newID(16), ScheduledAt: *t.NextRunAt, StartedAt: now, Status: "dispatching", TargetType: t.Spec.Target.Type, TaskTitle: t.Spec.Title, NotifyOnFinish: effectiveNotify(t.Spec.Notify) == "finish", NotificationSessionID: scheduleNotificationSession(t)}
					t.Status = "dispatching"
					t.Dispatches++
					if t.Spec.Trigger.Type == "calendar" {
						t.LastCalendarDate = CalendarDate(t.Spec.Trigger, t.Active.ScheduledAt)
					}
					dispatch = true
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
			logSaveSchedulesError(err)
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
				logSaveSchedulesError(err)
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
					logSaveSchedulesError(err)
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
		slog.Error("save scheduled execution", "task", snapshot.ID, "err", errClass(err))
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
		slog.Error("save disabled-agent scheduled pause", "task", t.ID, "err", errClass(err))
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
		slog.Error("save scheduled dispatch result", "task", t.ID, "err", errClass(err))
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

const ScheduledBackgroundTimeoutReason = "background_timeout"

func (m *Manager) watchRunDetailed(t *schedule.Task, now time.Time, bgTimeout time.Duration, beforeSemantic func(), states map[string]SessionTickState) (semantic, cursor bool) {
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
	st := states[run.SessionID]
	if st.Snapshot == nil {
		captureSemantic()
		m.endScheduledRun(t, now, "failed", "execution_session_missing")
		return true, false
	}
	var priorEnd struct {
		turnID  string
		status  string
		reason  string
		endedAt *time.Time
	}
	if st.ScanErr != nil {
		slog.Warn("scan scheduled execution events", "session", run.SessionID, "err", errClass(st.ScanErr))
	} else {
		for _, e := range st.Events {
			if e.Seq <= startAfter {
				continue
			}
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
					if m.lateRuns == nil {
						m.lateRuns = map[string]string{}
					}
					if !run.Manual {
						m.lateRuns[t.ID] = run.ID
					}
					m.endScheduledRun(t, now, "uncertain", unconfirmedRun)
					return true, cursor
				case pb.InputStatus_INPUT_STATUS_CANCELED:
					captureSemantic()
					m.endScheduledRun(t, now, "cancelled", "message_cancelled")
					return true, cursor
				case pb.InputStatus_INPUT_STATUS_FAILED, pb.InputStatus_INPUT_STATUS_NEEDS_TERMINAL:
					captureSemantic()
					m.endScheduledRun(t, now, "failed", "message_delivery_failed")
					return true, cursor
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
						m.endScheduledRun(t, endedAt, run.PendingStatus, run.PendingReason)
						return true, cursor
					}
					if priorEnd.status != "" && (e.TurnId == "" || priorEnd.turnID == "" || e.TurnId == priorEnd.turnID) {
						endedAt := now
						if priorEnd.endedAt != nil {
							endedAt = *priorEnd.endedAt
						}
						m.endScheduledRun(t, endedAt, priorEnd.status, priorEnd.reason)
						return true, cursor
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
				RecordRunNotification(run, e)
			}
			if msg := e.GetAgentMessage(); msg != nil && run.MessageSeen && !run.HumanTakenOver && (run.TurnID == "" || e.TurnId == "" || e.TurnId == run.TurnID) && msg.Phase == "final_answer" {
				if next := FinalRunSummary(msg.Text); run.FinalSummary != next {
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
		}
	}
	if t.Active != run {
		return true, cursor
	}
	if !run.Manual {
		nextStatus, nextReason := t.Status, t.Reason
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
	exited := st.Snapshot.Exited
	running := st.Snapshot.Running
	backgroundPossible := st.Snapshot.BackgroundPossible
	if run.PendingStatus != "" && (run.HumanTakenOver || (!running && !backgroundPossible)) {
		captureSemantic()
		endedAt := now
		if run.PendingEndedAt != nil {
			endedAt = *run.PendingEndedAt
		}
		m.endScheduledRun(t, endedAt, run.PendingStatus, run.PendingReason)
		return true, cursor
	}
	if exited {
		captureSemantic()
		m.endScheduledRun(t, now, "failed", "execution_session_exited")
		return true, cursor
	}
	if run.PendingStatus != "" && !running && backgroundPossible && run.BackgroundWaitSince != nil && !now.Before(run.BackgroundWaitSince.Add(bgTimeout)) {
		captureSemantic()
		m.endScheduledRun(t, now, "failed", ScheduledBackgroundTimeoutReason)
		return true, cursor
	}
	return semantic, cursor
}

const unconfirmedRun = "message_submission_unconfirmed"

func (m *Manager) reconfirmRunWithStates(t *schedule.Task, now time.Time, bgTimeout time.Duration, states map[string]SessionTickState) bool {
	semantic, _ := m.reconfirmRunDetailed(t, now, bgTimeout, nil, states)
	return semantic
}

func (m *Manager) reconfirmRunDetailed(t *schedule.Task, now time.Time, bgTimeout time.Duration, beforeSemantic func(), states map[string]SessionTickState) (semantic, cursor bool) {
	id, ok := m.lateRuns[t.ID]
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
	st := states[last.SessionID]
	if st.Snapshot == nil {
		return false, false
	}
	startAfter := last.AfterSeq
	if st.ScanErr != nil {
		slog.Warn("scan uncertain scheduled execution events", "session", last.SessionID, "err", errClass(st.ScanErr))
		return false, false
	}
	for _, e := range st.Events {
		if e.Seq <= startAfter {
			continue
		}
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
			delete(m.lateRuns, t.ID)
			m.watchRunDetailed(t, now, bgTimeout, nil, states)
			return semantic, cursor
		}
		last.AfterSeq = e.Seq
		cursor = true
	}
	return semantic, cursor
}

func (m *Manager) endScheduledRun(t *schedule.Task, now time.Time, status, reason string) {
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
	t.Runs = AppendRun(t.Runs, *t.Active)
	t.Active = nil
	if manual {
		if retryFailed && OneShotTrigger(t.Spec.Trigger) && t.Status == "failed" && status == "completed" {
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
			NextSchedule(t, now)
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
	NextSchedule(t, now)
}

// NextSchedule computes the next automatic run time or completes t.
func NextSchedule(t *schedule.Task, now time.Time) {
	defer expireSchedule(t, now)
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
		next := NextCalendar(t, now)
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

func expireSchedule(t *schedule.Task, now time.Time) bool {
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

// CalendarDate returns the local YYYY-MM-DD date string for at under tr's timezone.
func CalendarDate(tr schedule.Trigger, at time.Time) string {
	return tr.CalendarDateFor(at)
}

// NextCalendar returns the next eligible automatic calendar occurrence after now.
func NextCalendar(t *schedule.Task, now time.Time) time.Time {
	return t.Spec.Trigger.NextCalendarAfter(now, t.LastCalendarDate).At
}

func (m *Manager) isEvictableTerminalTaskLocked(t *schedule.Task, now time.Time, minAge time.Duration) bool {
	if t == nil || !t.Terminal() {
		return false
	}
	if t.Active != nil || m.lateRuns[t.ID] != "" || t.ManualRequest != nil {
		return false
	}
	if HasPendingFinishNotifications(t) || HasPendingFollowups(t) {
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

func (m *Manager) evictExpiredTerminalTasksLocked(now time.Time, minAge time.Duration, maxCount int) []*schedule.Task {
	type candidate struct {
		t      *schedule.Task
		lastAt time.Time
	}
	var cands []candidate
	for _, t := range m.tasks {
		if !m.isEvictableTerminalTaskLocked(t, now, minAge) {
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
		delete(m.tasks, c.t.ID)
		evicted = append(evicted, c.t)
	}
	return evicted
}

// PruneTerminalTasks removes old terminal scheduled tasks past retention age.
func (m *Manager) PruneTerminalTasks(ctx context.Context, now time.Time) int {
	if ctx.Err() != nil {
		return 0
	}
	path, syncFn := m.sessions.StateFile()
	minAge := m.sessions.Policy().RetentionAge
	m.mu.Lock()
	defer m.mu.Unlock()
	evicted := m.evictExpiredTerminalTasksLocked(now.UTC(), minAge, 0)
	if len(evicted) == 0 {
		return 0
	}
	if err := m.saveLocked(path, syncFn); err != nil {
		if !fileReplaced(err) {
			for _, old := range evicted {
				m.tasks[old.ID] = old
			}
			logSaveSchedulesError(err)
			return 0
		}
		logSaveSchedulesError(err)
	}
	slog.Info("pruned old terminal scheduled tasks", "count", len(evicted))
	return len(evicted)
}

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

// VisibleSchedules serializes the client-visible projection of tasks.
func VisibleSchedules(tasks map[string]*schedule.Task) []byte {
	out := map[string]json.RawMessage{}
	for id, t := range tasks {
		out[id] = visibleTask(t)
	}
	b, _ := json.Marshal(out)
	return b
}

// FinalRunSummary formats a reply as one plain-text line of at most 200 runes.
func FinalRunSummary(text string) string {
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

func tableRule(line string) bool {
	if !strings.Contains(line, "-") || !strings.Contains(line, "|") {
		return false
	}
	return strings.Trim(line, "|-: ") == ""
}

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

func (m *Manager) watchFollowupsDetailed(t *schedule.Task, beforeSemantic func(), states map[string]SessionTickState) (semantic, cursor bool) {
	for i := range t.Runs {
		s, c := m.watchFollowupDetailed(&t.Runs[i], beforeSemantic, states)
		semantic = semantic || s
		cursor = cursor || c
	}
	return semantic, cursor
}

// HasPendingFollowups reports whether any completed/ended run of t is still watching followups.
func HasPendingFollowups(t *schedule.Task) bool {
	for _, run := range t.Runs {
		if pendingScheduledFollowup(&run) {
			return true
		}
	}
	return false
}

func pendingScheduledFollowup(run *schedule.Run) bool {
	return run.MessageSeen && !run.FollowupsClosed && run.SessionID != ""
}

func (m *Manager) watchFollowupDetailed(run *schedule.Run, beforeSemantic func(), states map[string]SessionTickState) (semantic, cursor bool) {
	if !pendingScheduledFollowup(run) {
		return false, false
	}
	st := states[run.SessionID]
	if st.Snapshot == nil || st.ScanErr != nil {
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
	for _, e := range st.Events {
		if e.Seq <= startAfter {
			continue
		}
		run.AfterSeq = e.Seq
		cursor = true
		human := humanOrigin(e.Origin) && (e.GetUserMessage() != nil || e.GetSessionState() != nil && e.GetSessionState().Detail == "resumed")
		if e.GetSessionState() != nil && e.GetSessionState().Status == pb.SessionStatus_SESSION_STATUS_EXITED {
			captureSemantic()
			run.FollowupsClosed = true
			return semantic, cursor
		}
		if human || e.GetUserMessage() != nil && e.Origin.GetScheduledRunId() != "" && e.Origin.GetScheduledRunId() != run.ID {
			captureSemantic()
			run.FollowupsClosed = true
			return semantic, cursor
		}
		if n := e.GetScheduledNotification(); n != nil && n.RunId == run.ID && e.Seq > run.NotificationSeq {
			captureSemantic()
			RecordRunNotification(run, e)
		}
		if msg := e.GetAgentMessage(); msg != nil && msg.Phase == "final_answer" {
			if next := FinalRunSummary(msg.Text); run.FinalSummary != next {
				captureSemantic()
				run.FinalSummary = next
			}
		}
	}
	return semantic, cursor
}

func scheduleOrchFromPB(o *pb.OrchestratorSelection) *schedule.OrchestratorSelection {
	if o == nil || (strings.TrimSpace(o.PlannerModel) == "" && strings.TrimSpace(o.PlannerEffort) == "" && strings.TrimSpace(o.ExecutorModel) == "" && strings.TrimSpace(o.ExecutorEffort) == "") {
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

// --- Read-only cross-module queries (lock & unlock m.mu only) ---

// HasActiveWork reports whether any scheduled run is active or awaiting late confirmation.
func (m *Manager) HasActiveWork() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.lateRuns) > 0 {
		return true
	}
	for _, t := range m.tasks {
		if t.Active != nil {
			return true
		}
	}
	return false
}

// ActiveRunSessions returns the set of session IDs currently hosting an active or late run.
func (m *Manager) ActiveRunSessions() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]bool{}
	for _, t := range m.tasks {
		if t.Active != nil && t.Active.SessionID != "" {
			out[t.Active.SessionID] = true
		}
		if lateID := m.lateRuns[t.ID]; lateID != "" {
			for i := range t.Runs {
				if t.Runs[i].ID == lateID && t.Runs[i].SessionID != "" {
					out[t.Runs[i].SessionID] = true
				}
			}
		}
	}
	return out
}

// HasActiveRunOnSession reports whether id hosts an active or late scheduled run.
func (m *Manager) HasActiveRunOnSession(id string) bool {
	if id == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if t.Active != nil && t.Active.SessionID == id {
			return true
		}
		if lateID := m.lateRuns[t.ID]; lateID != "" {
			for i := range t.Runs {
				if t.Runs[i].ID == lateID && t.Runs[i].SessionID == id {
					return true
				}
			}
		}
	}
	return false
}

// ProtectedSessions returns every session ID referenced by a non-terminal task,
// active execution, pending finish notification, pending followup, or late run.
func (m *Manager) ProtectedSessions() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]bool{}
	for _, t := range m.tasks {
		collectTaskProtectedSessions(t, m.lateRuns[t.ID], out)
	}
	return out
}

// ReferencesSession reports whether any scheduled task protects session id from pruning.
func (m *Manager) ReferencesSession(id string) bool {
	if id == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if taskReferencesSession(t, m.lateRuns[t.ID], id) {
			return true
		}
	}
	return false
}

func collectTaskProtectedSessions(t *schedule.Task, lateRunID string, out map[string]bool) {
	if t == nil {
		return
	}
	add := func(id string) {
		if id != "" {
			out[id] = true
		}
	}
	if !t.Terminal() {
		add(t.SourceSession)
		add(t.ScopedSession)
		add(t.AnchorSession)
		if t.Spec.Target.Type == "resume_session" {
			add(t.Spec.Target.Session)
		}
	}
	if t.Active != nil {
		add(t.Active.SessionID)
		add(t.Active.NotificationSessionID)
	}
	for i := range t.Runs {
		run := &t.Runs[i]
		if PendingFinishNotification(run) {
			add(run.SessionID)
			add(run.NotificationSessionID)
		}
		if pendingScheduledFollowup(run) {
			add(run.SessionID)
		}
		if lateRunID != "" && run.ID == lateRunID {
			add(run.SessionID)
		}
	}
}

func taskReferencesSession(t *schedule.Task, lateRunID, id string) bool {
	if t == nil || id == "" {
		return false
	}
	if !t.Terminal() {
		if t.SourceSession == id || t.ScopedSession == id || t.AnchorSession == id {
			return true
		}
		if t.Spec.Target.Type == "resume_session" && t.Spec.Target.Session == id {
			return true
		}
	}
	if t.Active != nil && (t.Active.SessionID == id || t.Active.NotificationSessionID == id) {
		return true
	}
	for i := range t.Runs {
		run := &t.Runs[i]
		if PendingFinishNotification(run) && (run.SessionID == id || run.NotificationSessionID == id) {
			return true
		}
		if pendingScheduledFollowup(run) && run.SessionID == id {
			return true
		}
		if lateRunID != "" && run.ID == lateRunID && run.SessionID == id {
			return true
		}
	}
	return false
}

// --- Test inspection & fixture helpers (safe synchronized access) ---

func (m *Manager) TryLock() bool { return m.mu.TryLock() }
func (m *Manager) Unlock()       { m.mu.Unlock() }

func (m *Manager) Edit(fn func(tasks map[string]*schedule.Task, lateRuns map[string]string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tasks == nil {
		m.tasks = map[string]*schedule.Task{}
	}
	if m.lateRuns == nil {
		m.lateRuns = map[string]string{}
	}
	fn(m.tasks, m.lateRuns)
}

func (m *Manager) Save() error {
	path, syncFn := m.sessions.StateFile()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveLocked(path, syncFn)
}

func (m *Manager) SaveWithVisibility(recomputeVisible bool) error {
	path, syncFn := m.sessions.StateFile()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveWithVisibilityLocked(path, syncFn, recomputeVisible)
}

func (m *Manager) Revision() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.revision
}

func (m *Manager) CursorDirty() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cursorDirty
}

func (m *Manager) SetCursorFlushInterval(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cursorFlushInterval = d
}

func (m *Manager) ResetPublishWindow() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishAt = time.Time{}
}

func (m *Manager) EndRun(t *schedule.Task, now time.Time, status, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.endScheduledRun(t, now, status, reason)
}

func (m *Manager) RestrictMCPTask(t *schedule.Task, freeze bool) error {
	var snap *SessionSnapshot
	if t.ScopedSession != "" {
		s, unpin, err := m.sessions.PinSession(t.ScopedSession, true, false)
		if err == nil {
			unpin()
			snap = s
		}
	}
	return restrictMCPTaskWithSnapshot(t, snap, freeze)
}

func (m *Manager) WatchRun(t *schedule.Task, now time.Time) bool {
	if t.Active == nil {
		return false
	}
	bgTimeout := m.sessions.Policy().BackgroundTimeout
	seq := t.Active.AfterSeq
	states := m.sessions.InspectSessions(map[string]SessionTickQuery{t.Active.SessionID: {ScanAfter: &seq}})
	m.mu.Lock()
	defer m.mu.Unlock()
	s, c := m.watchRunDetailed(t, now, bgTimeout, nil, states)
	return s || c
}

func (m *Manager) ReconfirmRun(t *schedule.Task, now time.Time) bool {
	bgTimeout := m.sessions.Policy().BackgroundTimeout
	m.mu.Lock()
	lateID := m.lateRuns[t.ID]
	var sid string
	var seq uint64
	for i := range t.Runs {
		if t.Runs[i].ID == lateID {
			sid = t.Runs[i].SessionID
			seq = t.Runs[i].AfterSeq
			break
		}
	}
	m.mu.Unlock()
	var states map[string]SessionTickState
	if sid != "" {
		states = m.sessions.InspectSessions(map[string]SessionTickQuery{sid: {ScanAfter: &seq}})
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reconfirmRunWithStates(t, now, bgTimeout, states)
}

func (m *Manager) FinishNotification(taskID string, run *schedule.Run) bool {
	spec, ok := finishNotificationSpec(taskID, run)
	if !ok {
		return false
	}
	out := m.sessions.EnsureFinishNotification(spec)
	return applyFinishNotificationOutcome(run, out)
}

func (m *Manager) SessionHasScheduledRun(snap *SessionSnapshot) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessionHasScheduledRunLocked(snap)
}

func (m *Manager) FinishDispatch(ctx context.Context, snapshot *schedule.Task, now time.Time, reason string, deliveryErr error) {
	m.finishDispatch(ctx, snapshot, now, reason, deliveryErr)
}

func (m *Manager) RunLoop(ctx context.Context) {
	m.runLoop(ctx)
}

func (m *Manager) LaunchTask(ctx context.Context, snapshot *schedule.Task) (string, error) {
	target := snapshot.Spec.Target
	var kind pb.Agent
	var mode pb.ApprovalMode
	if target.Type != "resume_session" {
		kind, _ = m.sessions.FindAgent(target.Agent)
		mode, _ = scheduleMode(target.Mode)
	}
	var runID string
	if snapshot.Active != nil {
		runID = snapshot.Active.ID
	}
	return m.sessions.LaunchSession(ctx, LaunchRequest{
		TaskID:        snapshot.ID,
		RunID:         runID,
		SourceSession: snapshot.SourceSession,
		Target:        target,
		Agent:         kind,
		Mode:          mode,
		Orchestrator:  pbOrchFromSchedule(target.Orchestrator),
	})
}
