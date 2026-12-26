package schedule

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// Visible reports whether t should appear in schedule lists.
// User-cancelled tasks are hidden; system-cancelled tasks with an error reason stay visible for attention.
func Visible(t *Task) bool {
	if t == nil || t.ID == "" {
		return false
	}
	return t.Status != "cancelled" || (t.Reason != "" && t.Reason != "user_cancelled")
}

// GroupOf classifies a task's execution state into Attention, Active, Paused, or Ended.
func GroupOf(t *Task) TaskGroup {
	if t == nil {
		return GroupEnded
	}
	if t.Status == "cancelled" && t.Reason != "" && t.Reason != "user_cancelled" {
		return GroupAttention
	}
	if t.Status == "failed" || t.Status == "uncertain" {
		return GroupAttention
	}
	if t.Status == "paused" {
		if t.Reason != "" && t.Reason != "user_paused" && t.Reason != "completed_while_paused" {
			return GroupAttention
		}
		return GroupPaused
	}
	if t.Status == "completed" || t.Status == "cancelled" {
		return GroupEnded
	}
	return GroupActive
}

// InboxGroupOf places a visible task in the list. A running task with an
// unread result stays with the results, so the result is not lost from view.
func InboxGroupOf(t *Task, hasNew bool) InboxGroup {
	g := GroupOf(t)
	switch {
	case g == GroupAttention:
		return InboxAttention
	case hasNew:
		return InboxFresh
	case ActiveRun(t) != nil:
		return InboxRunning
	case g == GroupEnded:
		return InboxEnded
	}
	return InboxUpcoming
}

// OneShot reports whether t executes only once.
func OneShot(t *Task) bool {
	return t != nil && t.Spec.Trigger.Type == "at"
}

// FailedOnce reports whether t is a failed one-shot task (recovers via explicit retry run rather than resume).
func FailedOnce(t *Task) bool {
	return t != nil && t.Status == "failed" && OneShot(t)
}

// Resumes reports whether t sends its messages to an existing conversation.
func (t Target) Resumes() bool { return t.Type == "resume_session" }

// TargetMissing reports whether t is a resume_session task stopped because its destination conversation is gone.
func TargetMissing(t *Task) bool {
	if t == nil || !t.Spec.Target.Resumes() {
		return false
	}
	return t.Reason == "execution_session_missing" ||
		t.Reason == "execution_session_exited"
}

// IsStoppedRun reports whether a run status is terminal-abnormal or skipped.
func IsStoppedRun(status string) bool {
	switch status {
	case "failed", "uncertain", "interrupted", "skipped", "cancelled":
		return true
	}
	return false
}

// IsInProgressStatus reports whether a run status is currently executing or waiting in queue.
func IsInProgressStatus(status string) bool {
	return status == "dispatching" || status == "queued" || status == "running"
}

// ActiveRun returns t's dispatching, queued or running execution, or nil.
func ActiveRun(t *Task) *Run {
	if t == nil {
		return nil
	}
	if t.Active != nil && IsInProgressStatus(t.Active.Status) {
		return t.Active
	}
	for i := range t.Runs {
		if IsInProgressStatus(t.Runs[i].Status) {
			return &t.Runs[i]
		}
	}
	return nil
}

// IsQuietRun reports whether r is a silent completed run eligible for same-day folding.
func IsQuietRun(r *Run) bool {
	return r != nil && r.Status == "completed" && !r.Notified && !r.InputPaused
}

// RunTimeMs returns the run's execution start timestamp (fallback scheduled_at) in Unix ms.
func RunTimeMs(r *Run) int64 {
	if r == nil {
		return 0
	}
	if ms := ParseRFC3339Ms(r.StartedAt); ms > 0 {
		return ms
	}
	return ParseRFC3339Ms(r.ScheduledAt)
}

// NotificationTimeMs returns the run's notification/display timestamp (ended_at, else started_at, else scheduled_at).
func NotificationTimeMs(r *Run) int64 {
	if r == nil {
		return 0
	}
	if ms := ParseRFC3339Ms(r.EndedAt); ms > 0 {
		return ms
	}
	return RunTimeMs(r)
}

func compareRunsByTimeDesc(a, b *Run) int {
	if c := cmp.Compare(RunTimeMs(b), RunTimeMs(a)); c != 0 {
		return c
	}
	return cmp.Compare(b.ID, a.ID)
}

// nextRunOrder ranks upcoming tasks: soonest first, then those with no time
// yet, then paused ones.
func nextRunOrder(t *Task) int64 {
	if GroupOf(t) == GroupPaused {
		return math.MaxInt64
	}
	if ms := ParseRFC3339Ms(t.NextRunAt); ms > 0 {
		return ms
	}
	return math.MaxInt64 - 1
}

func compareInboxEntries(group InboxGroup, a, b TaskEntry) int {
	var c int
	switch group {
	case InboxAttention, InboxEnded:
		c = cmp.Compare(LastActivityMs(b.Task), LastActivityMs(a.Task))
	case InboxRunning:
		c = cmp.Compare(RunTimeMs(ActiveRun(b.Task)), RunTimeMs(ActiveRun(a.Task)))
	case InboxFresh:
		c = cmp.Compare(NotificationTimeMs(LatestNotification(b.Task)), NotificationTimeMs(LatestNotification(a.Task)))
	case InboxUpcoming:
		c = cmp.Compare(nextRunOrder(a.Task), nextRunOrder(b.Task))
	}
	if c != 0 {
		return c
	}
	if c := cmp.Compare(a.MachineID, b.MachineID); c != 0 {
		return c
	}
	return cmp.Compare(a.Task.ID, b.Task.ID)
}

func compareRunsByNotifyDesc(a, b *Run) int {
	if c := cmp.Compare(NotificationTimeMs(b), NotificationTimeMs(a)); c != 0 {
		return c
	}
	return cmp.Compare(b.ID, a.ID)
}

func isScheduleTrimRune(r rune) bool {
	return r == ',' || r == '，' || r == ':' || r == '：' || r == ';' || r == '；' || isScheduleSpace(r)
}

func scheduleToolOK(tc *v1.ToolCall) bool {
	return tc != nil && tc.Status != "failed" && tc.Status != "unknown" && tc.Status != "in_progress" && (tc.ExitCode == nil || *tc.ExitCode == 0)
}

func isCLIErrorTurnReason(reason string) bool {
	r := strings.TrimSpace(reason)
	if r == "" {
		return false
	}
	switch strings.ToLower(r) {
	case "interrupted", "cancelled", "canceled", "user_cancelled", "user_canceled", "no end recorded", "new input after unfinished turn":
		return false
	default:
		return true
	}
}

// AllRuns returns active + historical runs deduplicated by ID (active wins) and sorted newest first.
func AllRuns(t *Task) []*Run {
	if t == nil {
		return nil
	}
	byID := make(map[string]*Run, len(t.Runs)+1)
	for i := range t.Runs {
		r := t.Runs[i]
		if r.ID != "" {
			cp := r
			byID[r.ID] = &cp
		}
	}
	if t.Active != nil && t.Active.ID != "" {
		cp := *t.Active
		byID[cp.ID] = &cp
	}
	out := make([]*Run, 0, len(byID))
	for _, r := range byID {
		out = append(out, r)
	}
	slices.SortFunc(out, compareRunsByTimeDesc)
	return out
}

// LatestNotification returns the newest notified run by NotificationTimeMs (tie-break ID desc).
func LatestNotification(t *Task) *Run {
	var best *Run
	var bestMs int64
	for _, r := range AllRuns(t) {
		if !r.Notified {
			continue
		}
		ms := NotificationTimeMs(r)
		if best == nil || ms > bestMs || (ms == bestMs && r.ID > best.ID) {
			best = r
			bestMs = ms
		}
	}
	return best
}

// LastActivityMs returns when a stopped or ended task last ran, or last changed
// if it never did.
func LastActivityMs(t *Task) int64 {
	if t == nil {
		return 0
	}
	runs := AllRuns(t)
	if len(runs) > 0 {
		if ms := NotificationTimeMs(runs[0]); ms > 0 {
			return ms
		}
	}
	if ms := ParseRFC3339Ms(t.UpdatedAt); ms > 0 {
		return ms
	}
	return ParseRFC3339Ms(t.CreatedAt)
}

// SortInbox filters and sorts visible tasks belonging to group.
func SortInbox(entries []TaskEntry, group InboxGroup, seen *SeenTracker) []TaskEntry {
	out := make([]TaskEntry, 0, len(entries))
	for _, e := range entries {
		if e.Task == nil || !Visible(e.Task) {
			continue
		}
		if InboxGroupOf(e.Task, seen != nil && seen.HasNewResult(e.MachineID, e.Task)) == group {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b TaskEntry) int {
		return compareInboxEntries(group, a, b)
	})
	return out
}

// MessageValid reports whether message is non-blank and within the 32 KiB UTF-8 limit.
func MessageValid(msg string) bool {
	return strings.TrimSpace(msg) != "" && len(msg) <= MessageMaxBytes
}

func isScheduleSpace(r rune) bool {
	return unicode.IsSpace(r) || r == '\uFEFF'
}

func collapseSpaces(s string) string {
	var b strings.Builder
	inSpace := false
	for _, r := range s {
		if isScheduleSpace(r) {
			if b.Len() > 0 && !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// ClipName truncates s to at most TitleMaxRunes Unicode code points.
func ClipName(s string) string {
	count := 0
	for i := range s {
		if count == TitleMaxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

// NameInput sanitizes interactive title typing: collapses whitespace, trims leading space, clips to 60 runes.
func NameInput(s string) string {
	var b strings.Builder
	inSpace := false
	for _, r := range s {
		if isScheduleSpace(r) {
			if b.Len() > 0 && !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		b.WriteRune(r)
	}
	return ClipName(b.String())
}

// ResolveName returns the clipped explicit name, or derives a 60-rune title from message's first sentence.
func ResolveName(name, message string) string {
	explicit := collapseSpaces(name)
	if explicit != "" {
		return ClipName(explicit)
	}
	trimmed := strings.TrimFunc(message, isScheduleSpace)
	if trimmed == "" {
		return ""
	}
	var line string
	for _, l := range strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n") {
		if strings.TrimFunc(l, isScheduleSpace) != "" {
			line = l
			break
		}
	}
	if line == "" {
		line = trimmed
	}
	// Cut at the first sentence terminator (Chinese punctuation, !, ?, or '.' followed by space/EOL).
	end := len(line)
	for i, r := range line {
		if r == '。' || r == '！' || r == '？' || r == '!' || r == '?' {
			end = i
			break
		}
		if r == '.' {
			nextIdx := i + 1
			if nextIdx >= len(line) {
				end = i
				break
			}
			nr, _ := utf8.DecodeRuneInString(line[nextIdx:])
			if unicode.IsSpace(nr) {
				end = i
				break
			}
		}
	}
	first := line[:end]
	if collapseSpaces(first) == "" {
		first = line
	}
	cleaned := collapseSpaces(first)
	cleaned = strings.TrimRightFunc(cleaned, isScheduleTrimRune)
	return ClipName(cleaned)
}

// RenamedSpec returns an updated Spec if the resolved title differs from task.Spec.Title.
func RenamedSpec(t *Task, name string) (Spec, bool) {
	if t == nil {
		return Spec{}, false
	}
	resolved := ResolveName(name, t.Spec.Message)
	if resolved == t.Spec.Title {
		return t.Spec, false
	}
	next := t.Spec
	next.Title = resolved
	return next, true
}

// Supported reports whether m advertises scheduled_tasks and has matching protocol version.
func Supported(m *lists.Machine, clientVersion uint32) bool {
	if m == nil || m.Meta == nil || m.Meta.Capabilities == nil {
		return false
	}
	if !m.Meta.Capabilities.ScheduledTasks {
		return false
	}
	return lists.ProtocolMismatchDirection(m, clientVersion) == 0
}

// Writable reports whether machineID is reachable, schedule-supported, and account control is valid.
func Writable(w *lists.World, machineID string) bool {
	if w == nil || machineID == "" || w.AccountControlLost || w.AccountClockSkewed {
		return false
	}
	for _, m := range w.Machines {
		if m != nil && m.ID == machineID {
			return lists.MachineReachable(m) && Supported(m, w.ClientVersion)
		}
	}
	return false
}

// Access describes allowed actions for one task given connectivity and mutation state.
type Access struct {
	Writable          bool
	CanRename         bool
	CanToggleNotify   bool
	CanEditDefinition bool
	CanRunNow         bool
	ShowToggleAction  bool
	IsResumeAction    bool
	CanToggle         bool
	CanDelete         bool
	ShowAttention     bool
	TargetMissing     bool
	FailedOnce        bool
	SystemCancelled   bool
}

// EditAccess computes task action permissions matching Android/iOS ScheduleEditAccess.
func EditAccess(t *Task, writable, busy, frozen bool) Access {
	if t == nil {
		return Access{}
	}
	g := GroupOf(t)
	failedOnce := FailedOnce(t)
	targetMissing := TargetMissing(t)
	sysCancelled := t.Status == "cancelled" && Visible(t)
	base := writable && !busy && !frozen
	def := base && t.Active == nil
	showToggle := g != GroupEnded && !failedOnce
	isResume := g == GroupPaused || g == GroupAttention
	canRun := def && t.ManualRequest == nil && ((g != GroupEnded && g != GroupAttention) || failedOnce)
	return Access{
		Writable:          writable,
		CanRename:         base,
		CanToggleNotify:   base,
		CanEditDefinition: def,
		CanRunNow:         canRun,
		ShowToggleAction:  showToggle,
		IsResumeAction:    isResume,
		CanToggle:         base && showToggle,
		CanDelete:         base,
		ShowAttention:     g == GroupAttention,
		TargetMissing:     targetMissing,
		FailedOnce:        failedOnce,
		SystemCancelled:   sysCancelled,
	}
}

// RunGroups groups runs ordered by notificationTime desc, folding same-local-day quiet runs.
func RunGroups(runs []*Run, bounds CalendarBounds) []RunGroup {
	ordered := slices.Clone(runs)
	slices.SortFunc(ordered, compareRunsByNotifyDesc)

	groups := make([]RunGroup, 0, len(ordered))
	quietByDay := make(map[string]*RunGroup)
	for _, r := range ordered {
		if r == nil {
			continue
		}
		ms := NotificationTimeMs(r)
		day := bounds.DayBucketKey(ms)
		if IsQuietRun(r) {
			if existing, ok := quietByDay[day]; ok {
				existing.Runs = append(existing.Runs, r)
				continue
			}
			g := RunGroup{
				Key:   "quiet-" + day,
				Day:   day,
				Runs:  []*Run{r},
				Quiet: true,
			}
			groups = append(groups, g)
			quietByDay[day] = &groups[len(groups)-1]
			continue
		}
		groups = append(groups, RunGroup{
			Key:   r.ID,
			Day:   day,
			Runs:  []*Run{r},
			Quiet: false,
		})
	}
	// If a quiet group only ended up with 1 run, preserve its run ID key for stable expansion keys.
	for i := range groups {
		if groups[i].Quiet && len(groups[i].Runs) == 1 {
			groups[i].Key = groups[i].Runs[0].ID
			groups[i].Quiet = false
		}
	}
	return groups
}

// FinalAnswer extracts the last final_answer agent message belonging to runID from a contiguous event prefix.
// Matches the daemon's scheduled follow-up boundary and returns "" on skeleton/gap/missing run.
func FinalAnswer(runID string, events []*v1.Event) string {
	if runID == "" || len(events) == 0 {
		return ""
	}
	ordered := slices.Clone(events)
	slices.SortFunc(ordered, func(a, b *v1.Event) int {
		return cmp.Compare(a.GetSeq(), b.GetSeq())
	})
	start := -1
	for i, e := range ordered {
		if e != nil && e.GetUserMessage() != nil && e.GetOrigin().GetScheduledRunId() == runID {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	prevSeq := ordered[start].GetSeq()
	answer := ""
	for _, e := range ordered[start+1:] {
		if e == nil || e.GetSeq() != prevSeq+1 {
			return ""
		}
		prevSeq = e.GetSeq()
		if e.Kind == nil || projection.IsSkeleton(e) {
			return ""
		}
		orig := e.GetOrigin()
		human := orig != nil && (orig.Kind == v1.OriginKind_ORIGIN_KIND_CLIENT || orig.Kind == v1.OriginKind_ORIGIN_KIND_LOCAL)
		if e.GetUserMessage() != nil {
			if human || (orig != nil && orig.ScheduledRunId != "" && orig.ScheduledRunId != runID) {
				break
			}
		}
		if ss := e.GetSessionState(); ss != nil {
			if ss.Status == v1.SessionStatus_SESSION_STATUS_EXITED || (human && ss.Detail == "resumed") {
				break
			}
		}
		if am := e.GetAgentMessage(); am != nil && am.Phase == "final_answer" {
			if strings.TrimSpace(am.Text) != "" {
				answer = am.Text
			}
		}
	}
	return answer
}

// QuietSpans identifies individual completed, silent scheduled turns in a
// session transcript eligible for same-day folding. When p is nil, projection
// state is derived from events automatically.
func QuietSpans(events []*v1.Event, p *projection.State) []QuietSpan {
	if len(events) == 0 {
		return nil
	}
	var starts []int
	hasScheduled := false
	for i, e := range events {
		if e != nil && e.GetUserMessage() != nil {
			starts = append(starts, i)
			if e.Origin != nil && e.Origin.ScheduledTaskId != "" && e.Origin.ScheduledRunId != "" {
				hasScheduled = true
			}
		}
	}
	if !hasScheduled {
		return nil
	}
	if p == nil {
		p = projection.Derive(events, v1.Agent_AGENT_UNSPECIFIED)
	}
	var out []QuietSpan
	for idx, start := range starts {
		first := events[start]
		if first.Origin == nil || first.Origin.ScheduledTaskId == "" || first.Origin.ScheduledRunId == "" {
			continue
		}
		task := first.Origin.ScheduledTaskId
		run := first.Origin.ScheduledRunId
		end := len(events)
		if idx+1 < len(starts) {
			nextUser := starts[idx+1]
			end = nextUser
			beforeNext := events[start:nextUser]
			lastStarted, lastEnded := -1, -1
			for bi, be := range beforeNext {
				if be.GetTurnStarted() != nil {
					lastStarted = bi
				}
				if be.GetTurnEnded() != nil {
					lastEnded = bi
				}
			}
			if lastEnded >= 0 && lastStarted > lastEnded {
				end = start + lastStarted
			}
		}
		body := events[start:end]
		var ended []*v1.Event
		lastStartedIdx, lastEndedIdx := -1, -1
		quiet := true
		for bi, be := range body {
			if projection.IsSkeleton(be) {
				quiet = false
				break
			}
			switch k := be.Kind.(type) {
			case *v1.Event_TurnStarted:
				lastStartedIdx = bi
			case *v1.Event_TurnEnded:
				lastEndedIdx = bi
				ended = append(ended, be)
			case *v1.Event_ToolCall:
				if !scheduleToolOK(k.ToolCall) || (k.ToolCall != nil && k.ToolCall.Background != v1.ToolBackground_TOOL_BACKGROUND_UNSPECIFIED) {
					quiet = false
				}
			case *v1.Event_ToolStarted:
				// handled after loop once ended seq is known
			case *v1.Event_TurnContext:
				if p != nil && p.TerminalChanges[be.Seq] != nil && len(p.TerminalChanges[be.Seq].Changes) > 0 {
					quiet = false
				}
			case *v1.Event_SettingsChanged,
				*v1.Event_QuestionAnswered,
				*v1.Event_ImageGenerated,
				*v1.Event_SessionForked,
				*v1.Event_ScheduledNotification,
				*v1.Event_ApprovalRequested,
				*v1.Event_QuestionAsked,
				*v1.Event_PlanProposed:
				quiet = false
			}
			if !quiet {
				break
			}
		}
		if !quiet || len(ended) != 1 || lastStartedIdx > lastEndedIdx {
			continue
		}
		te := ended[0].GetTurnEnded()
		if te == nil ||
			te.ScheduledTaskId != task ||
			te.ScheduledRunId != run ||
			te.ScheduledNotified ||
			te.Outcome != v1.TurnOutcome_TURN_OUTCOME_COMPLETED ||
			isCLIErrorTurnReason(te.Reason) {
			continue
		}
		endSeq := ended[0].Seq
		for _, be := range body {
			if be.GetToolStarted() != nil {
				var compSeq uint64
				var ok bool
				if p != nil {
					compSeq, ok = p.CompletedAt[be.Seq]
				}
				if !ok || compSeq > endSeq {
					quiet = false
					break
				}
			}
		}
		if !quiet {
			continue
		}
		for _, ae := range body[lastEndedIdx+1:] {
			if ae.GetAgentMessage() != nil || ae.GetReasoning() != nil || ae.GetToolStarted() != nil || ae.GetToolCall() != nil {
				quiet = false
				break
			}
		}
		if !quiet {
			continue
		}
		out = append(out, QuietSpan{
			TaskID:  task,
			RunID:   run,
			FromSeq: first.Seq,
			EndSeq:  endSeq,
			TimeMs:  projection.EventTimeMs(first),
		})
	}
	return out
}
