package schedules

import (
	"log/slog"
	"strings"
	"time"
	"unicode"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/schedule"
)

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
