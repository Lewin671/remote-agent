package schedules

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

// Notification admission errors shared with the session host implementation so
// error text lives in one place inside schedules.
var (
	ErrNotifyOrdinaryTurn      = errors.New("notify_user is only available during a scheduled task's turn; ordinary turns already notify on completion")
	ErrNotifyLimitReached      = connect.NewError(connect.CodeResourceExhausted, errors.New("notify_user is limited to 3 notifications per scheduled run"))
	ErrNotifySourceUnavailable = errors.New("scheduled execution source is unavailable for the notification title")
	ErrNotifyNoTargetType      = errors.New("scheduled execution has no recorded target type for the notification title")
)

// notifiedWithoutDevices is the notify_user result while no device can get
// it, so the agent does not tell the user they were notified. The relay
// counts devices when it takes a notification, so this is one behind.
const notifiedWithoutDevices = `{"notified":true,"warning":"Recorded, but at the last notification none of the user's devices was registered for push, so most likely nothing pops up and they will see it only when they open the app. Say so in your final message, and that notifications can be turned on in the app under Settings > Notifications."}`

func (m *Manager) sessionHasScheduledRunLocked(snap *SessionSnapshot) bool {
	if snap == nil {
		return false
	}
	if snap.ActiveTaskID != "" {
		return true
	}
	for _, task := range m.tasks {
		if run := task.Active; task.ID == snap.CreationTaskID && run != nil && run.ID == snap.CreationRunID && run.SessionID == snap.ID && (!run.MessageSeen || run.AfterSeq > snap.LastSeq) && snap.HumanSeq <= run.StartSeq {
			return true
		}
	}
	return false
}

// notifyScheduled validates a notify_user request, resolves the immutable
// dispatch source under m.mu, releases m.mu, and asks Sessions to append the
// notification event under the session's transcript/state locks.
func (m *Manager) notifyScheduled(q *pb.ScheduleRequest, scope string) ([]byte, error) {
	snap, _, err := m.sessions.AdmitSession("notify_user", scope, true)
	if err != nil {
		return nil, err
	}
	var in struct {
		Text string `json:"text"`
	}
	decoder := json.NewDecoder(bytes.NewReader(q.SpecJson))
	decoder.DisallowUnknownFields()
	var extra any
	if len(q.SpecJson) > 4096 || decoder.Decode(&in) != nil || decoder.Decode(&extra) != io.EOF || strings.TrimSpace(in.Text) == "" || !utf8.ValidString(in.Text) || utf8.RuneCountInString(in.Text) > 200 {
		return nil, errors.New("notify_user accepts only text (1-200 characters); title is no longer accepted, the notification title is always the task name")
	}
	for range 2 {
		spec := UserNotificationSpec{
			SessionID:      scope,
			ExpectedTaskID: snap.ActiveTaskID,
			ExpectedRunID:  snap.ActiveRunID,
			Text:           in.Text,
		}
		if snap.ActiveTaskID != "" && snap.ActiveRunID != "" {
			m.mu.Lock()
			var source schedule.Run
			if task := m.tasks[snap.ActiveTaskID]; task != nil {
				if task.Active != nil && task.Active.ID == snap.ActiveRunID {
					source = *task.Active
				} else {
					for _, run := range task.Runs {
						if run.ID == snap.ActiveRunID {
							source = run
							break
						}
					}
				}
			}
			m.mu.Unlock()
			if source.ID == snap.ActiveRunID {
				spec.HasRunSource = true
				spec.SourceSessionID = source.SessionID
				spec.SourceTargetType = source.TargetType
				spec.Title = ScheduledNotificationTitle(&source)
			}
		}
		retry, err := m.sessions.AppendUserNotification(spec)
		if !retry {
			if err != nil {
				return nil, err
			}
			if m.noPushDevices.Load() {
				return []byte(notifiedWithoutDevices), nil
			}
			return []byte(`{"notified":true}`), nil
		}
		snap, _, err = m.sessions.AdmitSession("notify_user", scope, true)
		if err != nil {
			return nil, err
		}
	}
	return nil, ErrNotifyOrdinaryTurn
}

// RunKey identifies a scheduled run by immutable creation provenance.
type RunKey struct {
	TaskID, RunID string
}

// ClosureOutcomes is the snapshot of scheduled run outcomes that drive automatic
// CLI closure for task-owned sessions.
type ClosureOutcomes struct {
	Ended     map[RunKey]string
	Rejected  map[RunKey]string
	TimedOut  map[RunKey]string
	Uncertain map[RunKey]string
}

func (m *Manager) closureOutcomes() ClosureOutcomes {
	out := ClosureOutcomes{
		Ended:     map[RunKey]string{},
		Rejected:  map[RunKey]string{},
		TimedOut:  map[RunKey]string{},
		Uncertain: map[RunKey]string{},
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, task := range m.tasks {
		for _, run := range task.Runs {
			key := RunKey{task.ID, run.ID}
			if run.Status == "failed" && run.Reason == "relay_session_limit" {
				out.Rejected[key] = run.SessionID
			}
			if run.Status == "failed" && run.Reason == ScheduledBackgroundTimeoutReason {
				out.TimedOut[key] = run.SessionID
			}
			if run.Status == "uncertain" {
				out.Uncertain[key] = run.SessionID
			}
			if run.SessionID != "" && (run.Status == "completed" || run.Status == "failed" || run.Status == "interrupted" || run.Status == "cancelled") {
				out.Ended[key] = run.SessionID
			}
		}
		if task.Active != nil && task.Active.SessionID != "" && task.Active.Status == "uncertain" {
			out.Uncertain[RunKey{task.ID, task.Active.ID}] = task.Active.SessionID
		}
	}
	return out
}

// PublishedRevision returns the 2-second coalesced schedule revision for MachineMeta.
func (m *Manager) PublishedRevision() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !time.Now().Before(m.publishAt) && m.published != m.revision {
		m.published = m.revision
		m.publishAt = time.Now().Add(2 * time.Second)
	}
	return m.published
}

func humanOrigin(origin *pb.Origin) bool {
	return origin.GetKind() == pb.OriginKind_ORIGIN_KIND_CLIENT || origin.GetKind() == pb.OriginKind_ORIGIN_KIND_LOCAL
}

// ScheduledNotificationTitle returns the dispatch-time task name truncated to 60 runes.
func ScheduledNotificationTitle(run *schedule.Run) string {
	title := run.TaskTitle
	return string([]rune(title)[:min(60, utf8.RuneCountInString(title))])
}

// RecordRunNotification updates run with a scheduled notification event.
func RecordRunNotification(run *schedule.Run, e *pb.Event) bool {
	if e.Seq <= run.NotificationSeq {
		return false
	}
	n := e.GetScheduledNotification()
	run.Notified, run.NotificationText = true, n.Text
	run.NotificationCount++
	run.NotificationSeq = e.Seq
	source := "agent"
	if e.Origin.GetKind() == pb.OriginKind_ORIGIN_KIND_SYSTEM {
		source = "daemon"
	}
	if run.NotificationSource == "agent_and_daemon" || run.NotificationSource == "agent" && source == "daemon" || run.NotificationSource == "daemon" && source == "agent" {
		source = "agent_and_daemon"
	}
	run.NotificationSource = source
	return true
}

func scheduleNotificationSession(t *schedule.Task) string {
	if t.Spec.Target.Type == "resume_session" {
		return t.Spec.Target.Session
	}
	return t.SourceSession
}

// PendingFinishNotification reports whether run still needs a daemon finish notice.
func PendingFinishNotification(run *schedule.Run) bool {
	if !run.NotifyOnFinish || run.Notified || run.NotificationSource == "undeliverable" || run.EndedAt == nil {
		return false
	}
	switch run.Status {
	case "completed", "failed", "interrupted", "cancelled":
		return true
	}
	return false
}

// HasPendingFinishNotifications reports whether any run of t awaits a finish notice.
func HasPendingFinishNotifications(t *schedule.Task) bool {
	for i := range t.Runs {
		if PendingFinishNotification(&t.Runs[i]) {
			return true
		}
	}
	return false
}

func finishNotificationSpec(taskID string, run *schedule.Run) (FinishNotificationSpec, bool) {
	if !PendingFinishNotification(run) {
		return FinishNotificationSpec{}, false
	}
	if run.TargetType != "new_session" && run.TargetType != "resume_session" {
		// Preserve exact existing behavior: missing session still resolves to
		// undeliverable, while an existing session with invalid target type
		// skips appending without marking notified.
	}
	text := run.FinalSummary
	switch run.Status {
	case "failed":
		text = "定时任务运行失败：" + run.Reason
	case "interrupted":
		text = "定时任务运行已中断。"
	case "cancelled":
		text = "定时任务运行已取消。"
	default:
		if text == "" {
			text = "定时任务运行完成。"
		}
	}
	text = string([]rune(text)[:min(200, utf8.RuneCountInString(text))])
	return FinishNotificationSpec{
		TaskID:                taskID,
		RunID:                 run.ID,
		SessionID:             run.SessionID,
		NotificationSessionID: run.NotificationSessionID,
		Reason:                run.Reason,
		StartSeq:              run.StartSeq,
		TargetType:            run.TargetType,
		Title:                 ScheduledNotificationTitle(run),
		Text:                  text,
		TurnID:                run.TurnID,
	}, true
}

func applyFinishNotificationOutcome(run *schedule.Run, out FinishNotificationOutcome) bool {
	if !out.Changed {
		return false
	}
	if out.Undeliverable {
		run.NotificationSource = "undeliverable"
		return true
	}
	changed := false
	for _, e := range out.Events {
		if out.UsedExecutionSession {
			if RecordRunNotification(run, e) {
				changed = true
			}
		} else if !run.Notified {
			// Source-log sequence numbers must not advance the execution-log
			// cursor, or a later agent notice in that log could be discarded.
			run.Notified, run.NotificationText = true, e.GetScheduledNotification().Text
			run.NotificationCount++
			run.NotificationSource = "daemon"
			changed = true
		}
	}
	return changed
}
