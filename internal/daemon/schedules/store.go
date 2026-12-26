package schedules

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"time"

	"github.com/Lewin671/remote-agent/internal/schedule"
)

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

func (m *Manager) flushDirtyCursors() {
	path, syncFn := m.sessions.StateFile()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.cursorDirty {
		return
	}
	if err := m.saveWithVisibilityLocked(path, syncFn, false); err != nil {
		logSaveSchedulesErr(err)
	}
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
			logSaveSchedulesErr(err)
			return 0
		}
		logSaveSchedulesErr(err)
	}
	slog.Info("pruned old terminal scheduled tasks", "count", len(evicted))
	return len(evicted)
}

func visibleTask(t *schedule.Task) []byte {
	t = schedule.Clone(t)
	t.Revision = 0
	t.UpdatedAt = time.Time{}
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
