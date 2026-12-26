package schedules

import (
	"context"
	"path/filepath"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/contextio"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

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

	hasStat bool
	statCwd string
	statOK  bool
	statErr error

	hasAgent     bool
	agentName    string
	agentKind    pb.Agent
	agentFindOK  bool
	agentModel   string
	agentEffort  string
	agentMode    pb.ApprovalMode
	agentOrch    *pb.OrchestratorSelection
	agentInst    bool
	agentErr     error
	hasCheckArgs bool
}

func applyScopePrefetchDefaults(spec *schedule.Spec, scope string, boundSnap *SessionSnapshot) {
	if scope == "" || boundSnap == nil || boundSnap.ScheduleInfo == nil {
		return
	}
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

func (m *Manager) lateRunTargetLocked(existing *schedule.Task) (lateID, sessionID string, after uint64) {
	if existing == nil {
		return "", "", 0
	}
	lateID = m.lateRuns[existing.ID]
	if lateID == "" {
		return "", "", 0
	}
	for i := range existing.Runs {
		if existing.Runs[i].ID == lateID {
			return lateID, existing.Runs[i].SessionID, existing.Runs[i].AfterSeq
		}
	}
	return lateID, "", 0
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
		applyScopePrefetchDefaults(&spec, scope, boundSnap)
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
		var prevSource, lateSession string
		var lateAfter uint64
		if existing != nil {
			pf.revision = existing.Revision
			pf.lateRunID, lateSession, lateAfter = m.lateRunTargetLocked(existing)
			prevSpec, prevSource = existing.Spec, existing.SourceSession
		}
		hasActive := existing != nil && existing.Active != nil
		m.mu.Unlock()
		if existing == nil || onlyScheduleTitleOrNotifyChanged(prevSpec, decoded) {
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
		applyScopePrefetchDefaults(&spec, scope, boundSnap)
		needSpecIO = true
	case "pause", "cancel", "resume":
		m.mu.Lock()
		existing := m.tasks[q.TaskId]
		var lateSession string
		var lateAfter uint64
		if existing != nil {
			pf.revision = existing.Revision
			pf.lateRunID, lateSession, lateAfter = m.lateRunTargetLocked(existing)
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
	pin := func(id string) (*SessionSnapshot, error) {
		snap, unpin, err := m.sessions.PinSession(id, false)
		if err != nil {
			return nil, err
		}
		*unpins = append(*unpins, unpin)
		return snap, nil
	}

	var source *SessionSnapshot
	if sourceSession != "" {
		pf.sourceQuery = sourceSession
		snap, err := pin(sourceSession)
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
			pf.targetSnap, pf.targetErr = pin(id)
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
}
