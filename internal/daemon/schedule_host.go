package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/daemon/schedules"
)

// scheduleSessions adapts Daemon's session core to schedules.Sessions.
type scheduleSessions struct{ d *Daemon }

func (h scheduleSessions) StateFile() (string, func(string) error) {
	return filepath.Join(h.d.dir, "schedules.json"), h.d.syncStateDir
}

func (h scheduleSessions) Policy() schedules.Policy {
	return schedules.Policy{
		RetentionAge:      h.d.retentionAgeOrDefault(),
		BackgroundTimeout: h.d.scheduledBackgroundTimeout(),
		DefaultAgentID:    h.d.agentID(pb.Agent_AGENT_UNSPECIFIED),
		AgentIDs:          AgentIDs(),
	}
}

func (h scheduleSessions) FindAgent(name string) (pb.Agent, bool) {
	spec, ok := FindAgent(name)
	return spec.Kind, ok
}

func (h scheduleSessions) ValidateAgent(ctx context.Context, kind pb.Agent, model, effort string, mode pb.ApprovalMode, orch *pb.OrchestratorSelection, checkArgs bool) (bool, error) {
	ag, err := h.d.knownAgent(kind)
	if err != nil {
		return false, err
	}
	if ag.Bin() == "" {
		return false, nil
	}
	if h.d.settingsStore.IsAgentDisabled(kind) {
		return true, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("%w (%s)", errAgentDisabled, ag.Name()))
	}
	if !checkArgs {
		return true, nil
	}
	_, err = h.d.sessionArgsContext(ctx, ag, &pb.CreateSessionRequest{Model: model, Effort: effort, Mode: mode, Orchestrator: orch})
	return true, err
}

func (h scheduleSessions) MarkMCPReady(exactSessionID string) error {
	s, err := h.d.exact(exactSessionID)
	if err != nil {
		return err
	}
	s.markMCPReady()
	return nil
}

func (h scheduleSessions) RefreshSession(ctx context.Context, exactSessionID string, backgroundOnly bool, now time.Time) error {
	s, err := h.d.exact(exactSessionID)
	if err != nil {
		return err
	}
	if backgroundOnly {
		if s.needsBackgroundScreenCheck() {
			s.checkBackgroundScreen(ctx, now)
		}
		return nil
	}
	return s.refreshScheduleObservation(ctx)
}

func (h scheduleSessions) snapshotSessionWithGen(s *session) (*schedules.SessionSnapshot, uint64) {
	stale := s.scheduleObservationStale()
	s.mu.Lock()
	info := s.infoLocked()
	sinfo := info
	if s.ag.Capabilities().ConversationIdentity && s.meta.Exited && !s.identityPending && !s.identityFailed && s.meta.CodexSessionID != "" && s.meta.ExpectedConversation == "" && s.context != nil {
		sinfo = s.scheduleInfoLocked()
	}
	exact := exactScheduleMode(info)
	sExact := exact
	if sinfo != info {
		sExact = exactScheduleMode(sinfo)
	}
	gen := s.admissionGen.Load()
	snap := &schedules.SessionSnapshot{
		ID:                 s.meta.ID,
		Info:               info,
		ExactMode:          exact,
		ScheduleInfo:       sinfo,
		ScheduleExactMode:  sExact,
		AgentID:            h.d.agentID(info.Agent),
		ObservationStale:   stale,
		Exited:             s.meta.Exited,
		Running:            s.running,
		BackgroundPossible: s.backgroundPossible,
		ActiveTaskID:       s.scheduledTask,
		ActiveRunID:        s.scheduledRun,
		CreationTaskID:     s.meta.ScheduledTaskID,
		CreationRunID:      s.meta.ScheduledRunID,
		HumanSeq:           s.scheduledHumanSeq,
		LastSeq:            s.log.LastSeq(),
	}
	s.mu.Unlock()
	return snap, gen
}

func (h scheduleSessions) AdmitSession(operation, sessionID string, exact bool) (*schedules.SessionSnapshot, func() bool, error) {
	s, err := h.d.exact(sessionID)
	if !exact {
		s, err = h.d.session(sessionID)
	}
	if err != nil {
		return nil, nil, err
	}
	var snap *schedules.SessionSnapshot
	var gen uint64
	if err := s.admitScheduledContext(operation, func() error {
		snap, gen = h.snapshotSessionWithGen(s)
		return nil
	}); err != nil {
		return nil, nil, err
	}
	return snap, func() bool { return s.admissionGen.Load() == gen }, nil
}

func (h scheduleSessions) PinSession(sessionID string, exact bool) (*schedules.SessionSnapshot, func(), error) {
	s, err := h.d.exact(sessionID)
	if !exact {
		s, err = h.d.session(sessionID)
	}
	if err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	if s.pruned {
		s.mu.Unlock()
		return nil, nil, agent.ErrNotFound
	}
	s.schedulePins++
	s.mu.Unlock()
	unpin := func() {
		s.mu.Lock()
		s.schedulePins--
		s.schedulePinGen++
		s.mu.Unlock()
	}
	snap, _ := h.snapshotSessionWithGen(s)
	return snap, unpin, nil
}

func (h scheduleSessions) InspectSessions(queries map[string]schedules.SessionTickQuery) map[string]schedules.SessionTickState {
	out := make(map[string]schedules.SessionTickState, len(queries))
	for id, q := range queries {
		s, err := h.d.exact(id)
		if err != nil {
			continue
		}
		snap, _ := h.snapshotSessionWithGen(s)
		state := schedules.SessionTickState{Snapshot: snap}
		if q.ScanAfter != nil && s.log.LastSeq() > *q.ScanAfter {
			state.ScanErr = scanEventsSince(s.log, *q.ScanAfter, func(e *pb.Event) bool {
				state.Events = append(state.Events, e)
				return true
			})
			// Re-read liveness after scanning events so Exited/Running/BackgroundPossible
			// are at least as fresh as the last scanned event.
			state.Snapshot, _ = h.snapshotSessionWithGen(s)
		}
		out[id] = state
	}
	return out
}

func (h scheduleSessions) AppendUserNotification(spec schedules.UserNotificationSpec) (bool, error) {
	s, err := h.d.exact(spec.SessionID)
	if err != nil {
		return false, err
	}
	var retry bool
	err = s.admitScheduledContext("notify_user", func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.running || s.meta.Exited || s.scheduledTask == "" || s.scheduledRun == "" {
			return schedules.ErrNotifyOrdinaryTurn
		}
		if s.scheduledTask != spec.ExpectedTaskID || s.scheduledRun != spec.ExpectedRunID {
			retry = true
			return nil
		}
		if s.scheduledNotifications >= 3 {
			return schedules.ErrNotifyLimitReached
		}
		if !spec.HasRunSource || spec.SourceSessionID != s.meta.ID {
			return schedules.ErrNotifySourceUnavailable
		}
		if spec.SourceTargetType != "new_session" && spec.SourceTargetType != "resume_session" {
			return schedules.ErrNotifyNoTargetType
		}
		e := &pb.Event{TurnId: s.turnID, Kind: &pb.Event_ScheduledNotification{ScheduledNotification: &pb.ScheduledNotification{TaskId: s.scheduledTask, RunId: s.scheduledRun, Title: spec.Title, Text: spec.Text}}}
		return s.appendLocked([]*pb.Event{e}, "", 0)
	})
	return retry, err
}

func (h scheduleSessions) finishNotificationSession(id string) (*session, bool) {
	if id == "" {
		return nil, true
	}
	if s, err := h.d.exact(id); err == nil {
		return s, false
	}
	for _, name := range []string{"session.json", "events.jsonl"} {
		if _, err := os.Stat(filepath.Join(h.d.sessionDir(id), name)); err != nil {
			return nil, os.IsNotExist(err)
		}
	}
	return nil, false
}

func (h scheduleSessions) EnsureFinishNotification(spec schedules.FinishNotificationSpec) schedules.FinishNotificationOutcome {
	sid := spec.SessionID
	scanAfter := spec.StartSeq
	if sid == "" || spec.Reason == "relay_session_limit" {
		sid = spec.NotificationSessionID
		if spec.Reason == "relay_session_limit" && sid == spec.SessionID {
			sid = ""
		}
		scanAfter = 0
	}
	s, missing := h.finishNotificationSession(sid)
	if s == nil && missing && sid == spec.SessionID && spec.Reason != "relay_session_limit" {
		sid, scanAfter = spec.NotificationSessionID, 0
		s, missing = h.finishNotificationSession(sid)
	}
	if s == nil {
		if !missing {
			return schedules.FinishNotificationOutcome{}
		}
		return schedules.FinishNotificationOutcome{Changed: true, Undeliverable: true}
	}
	out := schedules.FinishNotificationOutcome{UsedExecutionSession: sid == spec.SessionID}
	// Run the initial scan outside s.mu so cold events.jsonl replay never blocks
	// session RPCs or screen pollers; re-scan only the tail after taking s.mu.
	var scannedTo uint64
	if err := scanEventsSince(s.log, scanAfter, func(e *pb.Event) bool {
		if e.Seq > scannedTo {
			scannedTo = e.Seq
		}
		if n := e.GetScheduledNotification(); n != nil && n.TaskId == spec.TaskID && n.RunId == spec.RunID {
			out.Events = append(out.Events, e)
		}
		return true
	}); err != nil {
		return schedules.FinishNotificationOutcome{}
	}
	if len(out.Events) > 0 {
		out.Changed = true
		return out
	}
	tailAfter := max(scanAfter, scannedTo)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := scanEventsSince(s.log, tailAfter, func(e *pb.Event) bool {
		if n := e.GetScheduledNotification(); n != nil && n.TaskId == spec.TaskID && n.RunId == spec.RunID {
			out.Events = append(out.Events, e)
		}
		return true
	}); err != nil {
		return schedules.FinishNotificationOutcome{}
	}
	if len(out.Events) > 0 {
		out.Changed = true
		return out
	}
	if spec.TargetType != "new_session" && spec.TargetType != "resume_session" {
		return schedules.FinishNotificationOutcome{}
	}
	turnID := spec.TurnID
	if sid != spec.SessionID {
		turnID = ""
	}
	e := &pb.Event{TurnId: turnID, Origin: originSystem, Kind: &pb.Event_ScheduledNotification{ScheduledNotification: &pb.ScheduledNotification{TaskId: spec.TaskID, RunId: spec.RunID, Title: spec.Title, Text: spec.Text}}}
	if err := s.appendLocked([]*pb.Event{e}, "", 0); err != nil {
		return schedules.FinishNotificationOutcome{}
	}
	out.Changed = true
	out.Events = []*pb.Event{e}
	return out
}

func (h scheduleSessions) LaunchSession(ctx context.Context, req schedules.LaunchRequest) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if req.Target.Type == "resume_session" {
		s, err := h.d.exact(req.Target.Session)
		if err != nil {
			return "", err
		}
		return s.meta.ID, nil
	}
	var env map[string]string
	shell := req.SourceSession == ""
	if req.SourceSession != "" {
		if m, err := loadMeta(h.d.sessionDir(req.SourceSession)); err == nil {
			shell = m.Shell
		}
		env, _ = readEnvFile(filepath.Join(h.d.sessionDir(req.SourceSession), "env.json"))
	}
	terminal := req.SourceSession != "" && !shell
	s, err := h.d.createByContext(ctx, &pb.CreateSessionRequest{
		Cwd:          req.Target.Cwd,
		Agent:        req.Agent,
		Model:        req.Target.Model,
		Effort:       req.Target.Effort,
		Mode:         req.Mode,
		Env:          env,
		Orchestrator: req.Orchestrator,
	}, &pb.Origin{
		Kind:            pb.OriginKind_ORIGIN_KIND_SYSTEM,
		ScheduledTaskId: req.TaskID,
		ScheduledRunId:  req.RunID,
	}, shell, terminal, "the session's saved PATH")
	if err != nil {
		return "", err
	}
	return s.meta.ID, nil
}

func (h scheduleSessions) PrepareDispatch(ctx context.Context, sessionID string, resumeIfExited bool) (uint64, func(), error) {
	s, err := h.d.exact(sessionID)
	if err != nil {
		return 0, nil, err
	}
	if resumeIfExited {
		s.mu.Lock()
		exited := s.meta.Exited
		s.mu.Unlock()
		if exited {
			prewarmModels(ctx, s.ag)
			if err := ctx.Err(); err != nil {
				return 0, nil, err
			}
		}
	}
	if err := s.lifecycleMu.LockContext(ctx); err != nil {
		return 0, nil, err
	}
	defer s.lifecycleMu.Unlock()
	if ctx.Err() != nil {
		return 0, nil, ctx.Err()
	}
	if resumeIfExited {
		s.mu.Lock()
		exited := s.meta.Exited
		s.mu.Unlock()
		if exited {
			_, err := h.d.resumeSessionLocked(ctx, s, originSystem)
			if errors.Is(err, errRunning) {
				s.mu.Lock()
				alive := !s.meta.Exited
				s.mu.Unlock()
				if alive {
					err = nil
				}
			}
			if err != nil {
				return 0, nil, err
			}
		}
	}
	s.mu.Lock()
	if s.pruned {
		s.mu.Unlock()
		return 0, nil, agent.ErrNotFound
	}
	s.scheduledDispatching++
	after := s.log.LastSeq()
	s.mu.Unlock()
	release := func() {
		s.mu.Lock()
		s.scheduledDispatching--
		s.schedulePinGen++
		s.mu.Unlock()
	}
	return after, release, nil
}

func (h scheduleSessions) EnqueueInput(sessionID, text, requestID string, origin *pb.Origin) (bool, bool, error) {
	s, err := h.d.exact(sessionID)
	if err != nil {
		return false, false, err
	}
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	s.mu.Lock()
	rejected := origin.GetScheduledRunId() != "" && s.rejectedRunID == origin.GetScheduledRunId()
	s.mu.Unlock()
	if rejected {
		return false, true, nil
	}
	_, err = s.enqueueMode(text, requestID, nil, origin, pb.SendMode_SEND_MODE_QUEUE)
	return queueAccepted(err), false, err
}

func (h scheduleSessions) ScheduledClosures(outcomes schedules.ClosureOutcomes) []string {
	h.d.mu.Lock()
	sessions := make([]*session, 0, len(h.d.sessions))
	for _, s := range h.d.sessions {
		sessions = append(sessions, s)
	}
	h.d.mu.Unlock()
	var out []string
	for _, s := range sessions {
		s.mu.Lock()
		key := schedules.RunKey{TaskID: s.meta.ScheduledTaskID, RunID: s.meta.ScheduledRunID}
		if outcomes.Ended[key] == s.meta.ID {
			s.scheduledClose = true
		}
		s.scheduledCloseRejected = outcomes.Rejected[key] == s.meta.ID
		s.scheduledCloseTimedOut = outcomes.TimedOut[key] == s.meta.ID
		ready := outcomes.Uncertain[key] != s.meta.ID && s.scheduledCloseEligibleLocked() && !time.Now().Before(s.scheduledCloseAfter)
		id := s.meta.ID
		s.mu.Unlock()
		if ready {
			out = append(out, id)
		}
	}
	return out
}

func (h scheduleSessions) CloseScheduledSession(ctx context.Context, sessionID string) error {
	s, err := h.d.exact(sessionID)
	if err != nil {
		return nil
	}
	return s.killIf(ctx, true)
}
