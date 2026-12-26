package schedules

import (
	"strings"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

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
	return id != "" && m.ActiveRunSessions()[id]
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
	return id != "" && m.ProtectedSessions()[id]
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
