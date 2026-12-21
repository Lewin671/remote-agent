package daemon

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/daemon/schedules"
	"github.com/Lewin671/remote-agent/internal/eventlog"
	"google.golang.org/protobuf/proto"
)

// annotateScheduled runs before append and never changes projected state.
// The same annotations survive relay catch-up, task history pruning and restart.
func (s *session) annotateScheduled(batches []eventlog.Batch) {
	task, run, count := s.scheduledTask, s.scheduledRun, s.scheduledNotifications
	for _, batch := range batches {
		for _, e := range batch.Events {
			if st := e.GetSessionState(); st != nil && st.Detail == "resumed" && humanOrigin(e.Origin) {
				task, run, count = "", "", 0
			}
			if m := e.GetUserMessage(); m != nil {
				if e.Origin.GetScheduledTaskId() == "" && m.RequestId != "" {
					for _, in := range append(append([]input{}, s.queue.Queue...), s.recent...) {
						if in.RequestID == m.RequestId && in.Origin != nil && in.Origin.ScheduledTaskID != "" {
							e.Origin = in.Origin.pb()
							break
						}
					}
				}
				if humanOrigin(e.Origin) {
					task, run, count = "", "", 0
				}
				if e.Origin.GetScheduledTaskId() != "" {
					task, run, count = e.Origin.ScheduledTaskId, e.Origin.ScheduledRunId, 0
				}
			}
			if n := e.GetScheduledNotification(); n != nil && n.RunId == run {
				count++
			}
			if end := e.GetTurnEnded(); end != nil {
				e.Kind = &pb.Event_TurnEnded{TurnEnded: proto.CloneOf(end)}
				end = e.GetTurnEnded()
				end.ScheduledTaskId, end.ScheduledRunId, end.ScheduledNotified = task, run, count > 0
			}
		}
	}
}

func (s *session) observeScheduled(e *pb.Event) {
	s.scheduledCloseAfter = time.Time{}
	if humanOrigin(e.Origin) && (e.GetUserMessage() != nil || e.GetSessionState() != nil && e.GetSessionState().Detail == "resumed") {
		s.scheduledHumanSeq = e.Seq
	}
	if in := e.GetInputState(); in != nil && in.Status == pb.InputStatus_INPUT_STATUS_QUEUED && humanOrigin(e.Origin) {
		s.claimOwnershipLocked()
	}
	if st := e.GetSessionState(); st != nil && st.Detail == "resumed" && humanOrigin(e.Origin) {
		s.takeOverLocked()
	}
	if m := e.GetUserMessage(); m != nil {
		if humanOrigin(e.Origin) {
			s.scheduledTask, s.scheduledRun, s.scheduledNotifications = "", "", 0
		}
		if e.Origin.GetScheduledTaskId() != "" {
			s.scheduledTask, s.scheduledRun, s.scheduledNotifications = e.Origin.ScheduledTaskId, e.Origin.ScheduledRunId, 0
		} else if humanOrigin(e.Origin) {
			if s.meta.TaskOwned {
				s.takeOverLocked()
			}
		}
	}
	if n := e.GetScheduledNotification(); n != nil && n.RunId == s.scheduledRun {
		s.scheduledNotifications++
	}
	if end := e.GetTurnEnded(); end != nil {
		if end.ScheduledTaskId != "" {
			s.scheduledClose = true
		}
	}
}

// admitScheduledContext drains and commits the live transcript under readMu
// before evaluating scheduled context. Never called while schedules.Manager.mu
// or s.mu is held.
func (s *session) admitScheduledContext(operation string, decide func() error) error {
	defer s.flushPostReadAttachments()
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if !s.readRolloutLocked() {
		return connect.NewError(connect.CodeUnavailable, errors.New("could not read and commit current transcript; retry "+operation))
	}
	return decide()
}

// Safety controls refresh when possible, but a read fault must not disable
// interrupting, approving or opening the CLI. readRolloutLocked logs the fault.
func (s *session) withLatestOrCachedContext(operation string, decide func() error) error {
	defer s.flushPostReadAttachments()
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if !s.readRolloutLocked() {
		slog.Warn("transcript unavailable; using cached state", "operation", operation)
	}
	return decide()
}

// Rejected new sessions have no published conversation to finish. They use
// the same closure owner, transcript read, takeover check and retry policy.
func (s *session) scheduledCloseEligibleLocked() bool {
	return s.meta.TaskOwned && !s.meta.TaskCLIClosed && !s.meta.Exited && s.scheduledClose && s.scheduledDispatching == 0 &&
		(s.scheduledCloseRejected || !s.running && (!s.backgroundPossible || s.scheduledCloseTimedOut) && len(s.queue.Queue) == 0 && len(s.queue.Held) == 0)
}

func humanOrigin(origin *pb.Origin) bool {
	return origin.GetKind() == pb.OriginKind_ORIGIN_KIND_CLIENT || origin.GetKind() == pb.OriginKind_ORIGIN_KIND_LOCAL
}

func (s *session) takeOverLocked() {
	s.scheduledTask, s.scheduledRun, s.scheduledNotifications = "", "", 0
	s.admissionGen.Add(1)
	s.claimOwnershipLocked()
}

func (s *session) claimOwnershipLocked() {
	if s.meta.TaskOwned {
		s.meta.TaskOwned = false
		s.admissionGen.Add(1)
		s.noteStorageLocked(s.meta.save(s.dir))
	}
}

// Canonical accepted input is the ownership authority, even if its QUEUED
// event could not be appended. This does not clear the current model turn.
func (s *session) claimQueuedHumanOwnershipLocked() {
	if !s.meta.TaskOwned {
		return
	}
	for _, pending := range [][]input{s.queue.Queue, s.queue.Held} {
		for _, in := range pending {
			if humanOrigin(in.Origin.pb()) {
				s.claimOwnershipLocked()
				return
			}
		}
	}
}

func (s *session) scheduleObservationStale() bool {
	if _, ok := s.ag.(agent.StatusRefresher); !ok {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.meta.Exited && (s.statusLineAt.IsZero() || time.Since(s.statusLineAt) > 5*time.Second)
}

func (s *session) scheduleInfoLocked() *pb.Session {
	info := s.infoLocked()
	if s.ag.Capabilities().ConversationIdentity && s.meta.Exited && !s.identityPending && !s.identityFailed && s.meta.CodexSessionID != "" && s.meta.ExpectedConversation == "" && s.context != nil {
		info.Mode = s.ag.Mode(s.context)
		info.PermissionMode = s.context.PermissionMode
	}
	return info
}

func (s *session) scheduleInfo() *pb.Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scheduleInfoLocked()
}

func (s *session) refreshScheduleObservation(parent context.Context) error {
	if !s.scheduleObservationStale() {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	if err := s.refreshNativeStatus(ctx); err != nil {
		return connect.NewError(connect.CodeUnavailable, schedules.ErrModeObservationUnavailable)
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for s.scheduleObservationStale() {
		select {
		case <-ctx.Done():
			return connect.NewError(connect.CodeUnavailable, schedules.ErrModeObservationUnavailable)
		case <-ticker.C:
		}
	}
	return nil
}

func exactScheduleMode(info *pb.Session) string {
	if info.Mode == pb.ApprovalMode_APPROVAL_MODE_PLAN || info.CollaborationMode == "plan" {
		return ""
	}
	ag := adapterForKind(info.Agent)
	if ag != nil {
		return ag.ExactScheduleMode(info)
	}
	return ""
}
