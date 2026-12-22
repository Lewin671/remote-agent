package schedule

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

const (
	paramClock                = "clock"
	triggerTypeAt             = "at"
	triggerTypeCalendar       = "calendar"
	triggerTypeInterval       = "interval"
	statusFailed              = "failed"
	statusUncertain           = "uncertain"
	statusInterrupted         = "interrupted"
	statusSkipped             = "skipped"
	statusCancelled           = "cancelled"
	statusCompleted           = "completed"
	statusDispatching         = "dispatching"
	statusQueued              = "queued"
	statusRunning             = "running"
	dayToday                  = "today"
	notifSourceAgent          = "agent"
	notifSourceDaemon         = "daemon"
	notifSourceAgentDaemon    = "agent_and_daemon"
	notifSourceUndeliver      = "undeliverable"
	takeoverViaLocal          = "local"
	reasonExecMissing         = "execution_session_missing"
	reasonExecExited          = "execution_session_exited"
	reasonAgentPerms          = "agent_schedule_permissions_changed"
	reasonIntervalTooShort    = "agent_schedule_interval_below_minimum"
	reasonExecFailed          = "execution_failed"
	reasonExecInterrupted     = "execution_interrupted"
	reasonMsgCancelled        = "message_cancelled"
	reasonMsgDeliveryFailed   = "message_delivery_failed"
	reasonQueueFailed         = "could_not_queue_message"
	reasonInputPaused         = "execution_input_paused"
	reasonRelayLimit          = "relay_session_limit"
	reasonBackgroundTimeout   = "background_timeout"
	reasonRestartLegacy       = "restart_dispatching"
	reasonDaemonRestarted     = "daemon_restarted_during_dispatch"
	reasonMsgUnconfirmed      = "message_submission_unconfirmed"
	reasonNoCalendarNext      = "no_upcoming_calendar_occurrence"
	reasonStartSession        = "could_not_start_session"
	reasonStartSessionPrefix  = "could_not_start_session:"
	reasonPersistDispatch     = "could_not_persist_dispatch_result"
	reasonPersistExec         = "could_not_persist_execution"
	reasonAgentDisabledPrefix = "agent_disabled:"
	reasonCatchUpExpired      = "catch_up_window_expired"
	reasonUntilReached        = "until_reached"
	reasonRunLimitReached     = "run_limit_reached"
	reasonTaskPrefix          = "task_"
	reasonBeforeManualSuffix  = "_before_manual_dispatch"
	reasonTaskCompletedManual = "task_completed_before_manual_dispatch"
	reasonTaskCancelledManual = "task_cancelled_before_manual_dispatch"
	reasonQueuedRecordFailed  = "message queued, but event recording failed; do not send another copy"
	reasonCompletedPaused     = "completed_while_paused"
	reasonUserPaused          = "user_paused"
	reasonUserCancelled       = "user_cancelled"
	fallbackAgentCLI          = "CLI"
	agentAliasAntigravity     = "antigravity"
	agentIDAgy                = "agy"
)

// CalendarBounds carries LocalCalendar plus optional local timezone and future-day boundaries from the shell.
type CalendarBounds struct {
	Cal                     lists.Calendar
	LocalTimezone           string
	TomorrowStartMs         int64
	DayAfterTomorrowStartMs int64
}

func (b CalendarBounds) bounds() (today, yesterday, week, tomorrow, dayAfter int64) {
	today = b.Cal.TodayStartMs
	yesterday = b.Cal.YesterdayStartMs
	week = b.Cal.WeekStartMs
	if today == 0 && b.Cal.NowMs > 0 {
		off := b.EffectiveOffsetMinutes()
		localSec := b.Cal.NowMs/1000 + int64(off)*60
		days := localSec / 86400
		if localSec%86400 < 0 {
			days--
		}
		today = (days*86400 - int64(off)*60) * 1000
	}
	if yesterday == 0 && today > 0 {
		yesterday = today - 86_400_000
	}
	if week == 0 && today > 0 {
		week = today - 6*86_400_000
	}
	tomorrow = b.TomorrowStartMs
	if tomorrow == 0 && today > 0 {
		tomorrow = today + 86_400_000
	}
	dayAfter = b.DayAfterTomorrowStartMs
	if dayAfter == 0 && tomorrow > 0 {
		dayAfter = tomorrow + 86_400_000
	}
	return today, yesterday, week, tomorrow, dayAfter
}

// EffectiveOffsetMinutes returns the configured UTC offset or infers it from TodayStartMs.
func (b CalendarBounds) EffectiveOffsetMinutes() int32 {
	if b.Cal.UTCOffsetMinutes != 0 {
		return b.Cal.UTCOffsetMinutes
	}
	if b.Cal.TodayStartMs > 0 {
		rem := ((b.Cal.TodayStartMs/1000)%86400 + 86400) % 86400
		if rem > 43200 {
			rem -= 86400
		}
		return int32(-rem / 60)
	}
	return 0
}

func (b CalendarBounds) sameYear(ms int64) bool {
	if b.Cal.NowYear == 0 {
		return true
	}
	if yr, _, ok := lists.MonthFor(ms, b.Cal); ok {
		return yr == b.Cal.NowYear
	}
	yr, _, _, _, _, _ := lists.CivilFromUnixMs(ms, b.EffectiveOffsetMinutes())
	return int32(yr) == b.Cal.NowYear
}

// DayBucketKey returns a stable local-calendar day key for grouping runs.
func (b CalendarBounds) DayBucketKey(ms int64) string {
	if ms <= 0 {
		return "unknown"
	}
	today, yesterday, _, tomorrow, dayAfter := b.bounds()
	if today > 0 {
		if ms >= today && ms < tomorrow {
			return dayToday
		}
		if ms >= yesterday && ms < today {
			return "yesterday"
		}
		if ms >= tomorrow && ms < dayAfter {
			return "tomorrow"
		}
	}
	yr, mo, day, _, _, _ := lists.CivilFromUnixMs(ms, b.EffectiveOffsetMinutes())
	return formatYMD(yr, mo, day)
}

// RowTimeText formats a schedule row timestamp (time today, Yesterday, Weekday within 6d, MonthDay same year, else Date).
func RowTimeText(ms int64, b CalendarBounds) *corev1.Text {
	if ms <= 0 {
		return nil
	}
	today, yesterday, week, tomorrow, _ := b.bounds()
	if today > 0 {
		if ms >= today && ms < tomorrow {
			return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME)
		}
		if ms >= yesterday && ms < today {
			return text.Msg(text.KeyTimeYesterday)
		}
		if ms >= week && ms < yesterday {
			return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_WEEKDAY)
		}
	}
	if b.sameYear(ms) {
		return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_MONTH_DAY)
	}
	return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE)
}

// DayText formats a calendar day (Today, Tomorrow, Yesterday, MonthDay, or Date).
func DayText(ms int64, b CalendarBounds) *corev1.Text {
	if ms <= 0 {
		return nil
	}
	today, yesterday, _, tomorrow, dayAfter := b.bounds()
	if today > 0 {
		if ms >= today && ms < tomorrow {
			return text.Msg(text.KeyTimeToday)
		}
		if ms >= tomorrow && ms < dayAfter {
			return text.Msg(text.KeyTimeTomorrow)
		}
		if ms >= yesterday && ms < today {
			return text.Msg(text.KeyTimeYesterday)
		}
	}
	if b.sameYear(ms) {
		return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_MONTH_DAY)
	}
	return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE)
}

// WhenText formats a moment with day + clock (Today 08:00, Tomorrow 08:00, Yesterday 08:00, MonthDayTime, or DateTime).
func WhenText(ms int64, b CalendarBounds) *corev1.Text {
	if ms <= 0 {
		return nil
	}
	today, yesterday, _, tomorrow, dayAfter := b.bounds()
	if today > 0 {
		if ms >= today && ms < tomorrow {
			return text.Msg(text.KeyTimeDayClock, text.ArgText("day", text.Msg(text.KeyTimeToday)), text.ArgTimestamp(paramClock, ms, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME))
		}
		if ms >= tomorrow && ms < dayAfter {
			return text.Msg(text.KeyTimeDayClock, text.ArgText("day", text.Msg(text.KeyTimeTomorrow)), text.ArgTimestamp(paramClock, ms, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME))
		}
		if ms >= yesterday && ms < today {
			return text.Msg(text.KeyTimeDayClock, text.ArgText("day", text.Msg(text.KeyTimeYesterday)), text.ArgTimestamp(paramClock, ms, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME))
		}
	}
	if b.sameYear(ms) {
		return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_MONTH_DAY_TIME)
	}
	return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE_TIME)
}

// QuantityText formats an integer count safely even when val > math.MaxInt32.
func QuantityText(val int64, normalKey, largeKey string) *corev1.Text {
	if val >= 0 && val <= math.MaxInt32 {
		return text.Msg(normalKey, text.Int("count", val))
	}
	return text.Msg(largeKey, text.Int("count", 2), text.Str("total", strconv.FormatInt(val, 10)))
}

var weekdayKeys = [8]string{
	"",
	text.KeyScheduleMon,
	text.KeyScheduleTue,
	text.KeyScheduleWed,
	text.KeyScheduleThu,
	text.KeyScheduleFri,
	text.KeyScheduleSat,
	text.KeyScheduleSun,
}

// FrequencyText formats the human description of a trigger's cadence without timezone suffix.
func FrequencyText(tr Trigger, b CalendarBounds) *corev1.Text {
	switch tr.Type {
	case triggerTypeAt:
		if ms := ParseRFC3339Ms(tr.At); ms > 0 {
			return text.Msg(text.KeyScheduleOnceAt, text.ArgText("time", WhenText(ms, b)))
		}
		return text.Msg(text.KeyScheduleOnceSchedules)
	case triggerTypeCalendar:
		days := slices.Clone(tr.Weekdays)
		slices.Sort(days)
		clock := text.Str("time", tr.Time)
		if hr, mn, ok := parseHHMM(tr.Time); ok && tr.JitterMinutes > 0 {
			end := min(hr*60+mn+int(tr.JitterMinutes), 23*60+59)
			clock = text.ArgText("time", text.Msg(text.KeyScheduleRandomWindow, text.Str("start", tr.Time), text.Str("end", twoDigits(end/60)+":"+twoDigits(end%60))))
		}
		if len(days) == 0 || len(days) == 7 {
			return text.Msg(text.KeyScheduleDailyAt, clock)
		}
		if slices.Equal(days, []int{1, 2, 3, 4, 5}) {
			return text.Msg(text.KeyScheduleWorkdaysAt, clock)
		}
		dayTexts := make([]*corev1.Text, 0, len(days))
		for _, d := range days {
			if d >= 1 && d <= 7 {
				dayTexts = append(dayTexts, text.Msg(weekdayKeys[d]))
			} else {
				dayTexts = append(dayTexts, text.Plain("?"))
			}
		}
		joinedDays := text.Join(text.KeyCommonListSeparator, dayTexts...)
		return text.Msg(text.KeyScheduleWeeklyAt, text.ArgText("days", joinedDays), clock)
	case triggerTypeInterval:
		s := tr.IntervalSeconds
		switch {
		case s == 3600:
			return text.Msg(text.KeyScheduleHourly)
		case s > 0 && s%86400 == 0:
			return QuantityText(s/86400, text.KeyScheduleEveryDays, text.KeyScheduleAndroidLargeEveryDays)
		case s > 0 && s%3600 == 0:
			return QuantityText(s/3600, text.KeyScheduleEveryHr, text.KeyScheduleAndroidLargeEveryHours)
		case s > 0 && s%60 == 0:
			return QuantityText(s/60, text.KeyScheduleEveryMin, text.KeyScheduleAndroidLargeEveryMinutes)
		default:
			return QuantityText(s, text.KeyScheduleEverySec, text.KeyScheduleAndroidLargeEverySeconds)
		}
	default:
		return text.Msg(text.KeyScheduleAndroidUnknownTime)
	}
}

// TimingText formats the frequency and appends the trigger's zone label when it differs from localZone.
func TimingText(tr Trigger, b CalendarBounds) *corev1.Text {
	freq := FrequencyText(tr, b)
	if tr.Type != triggerTypeCalendar || tr.Timezone == "" {
		return freq
	}
	canonTrig := CanonicalZone(tr.Timezone)
	canonLocal := CanonicalZone(b.LocalTimezone)
	if canonLocal != "" && canonTrig == canonLocal {
		return freq
	}
	if canonLocal == "" {
		// When shell hasn't reported local timezone yet, avoid showing redundant zone labels unless clear.
		return freq
	}
	zt := ZoneTimeText(canonTrig)
	if text.IsEmpty(zt) {
		return freq
	}
	return text.Msg(text.KeyScheduleFrequencyInZone, text.ArgText("frequency", freq), text.ArgText("zone", zt))
}

// LimitsText formats max_runs and/or until limits for a recurring trigger, or nil if unlimited.
func LimitsText(tr Trigger, b CalendarBounds) *corev1.Text {
	untilMs := ParseRFC3339Ms(tr.Until)
	if tr.MaxRuns > 0 && untilMs > 0 {
		// schedule.limits_both handles normal counts; for > MaxInt32 fallback to join.
		if tr.MaxRuns <= math.MaxInt32 {
			return text.Msg(text.KeyScheduleLimitsBoth, text.Int("count", tr.MaxRuns), text.ArgText("time", WhenText(untilMs, b)))
		}
		runsTxt := QuantityText(tr.MaxRuns, text.KeyScheduleRunsTotal, text.KeyScheduleAndroidLargeRunsTotal)
		untilTxt := text.Msg(text.KeyScheduleUntil, text.ArgText("value", WhenText(untilMs, b)))
		return text.Join(text.KeyCommonListSeparator, runsTxt, untilTxt)
	}
	if tr.MaxRuns > 0 {
		return QuantityText(tr.MaxRuns, text.KeyScheduleRunsTotal, text.KeyScheduleAndroidLargeRunsTotal)
	}
	if untilMs > 0 {
		return text.Msg(text.KeyScheduleUntil, text.ArgText("value", WhenText(untilMs, b)))
	}
	return nil
}

// NextText returns the task's next-run status text.
func NextText(t *Task, b CalendarBounds) *corev1.Text {
	if t == nil {
		return nil
	}
	if t.Active != nil && IsInProgressStatus(t.Active.Status) {
		return text.Msg(text.KeyListStateRunning)
	}
	switch GroupOf(t) {
	case GroupAttention:
		return text.Msg(text.KeyScheduleStopped)
	case GroupPaused:
		return text.Msg(text.KeyQueuePaused)
	case GroupEnded:
		return text.Msg(text.KeyListStateEnded)
	}
	if ms := ParseRFC3339Ms(t.NextRunAt); ms > 0 {
		return text.Msg(text.KeyScheduleNext, text.ArgText("value", WhenText(ms, b)))
	}
	return text.Msg(text.KeyScheduleNextRunPending)
}

// ReasonText maps daemon schedule/run reason codes to localized Text.
func ReasonText(reason string, compact bool) *corev1.Text {
	if compact {
		switch reason {
		case reasonAgentPerms:
			return text.Msg(text.KeyScheduleTaskCreationPermissionsChanged)
		case reasonIntervalTooShort:
			return text.Msg(text.KeyScheduleTheAgentCreatedTaskIntervalIsTooShort)
		case reasonExecFailed:
			return text.Msg(text.KeyScheduleExecutionFailed)
		case reasonExecInterrupted:
			return text.Msg(text.KeyScheduleExecutionInterrupted)
		case reasonMsgCancelled:
			return text.Msg(text.KeyScheduleTheScheduledMessageWasCanceledBeforeDelivery)
		case reasonBackgroundTimeout:
			return text.Msg(text.KeyScheduleBackgroundTimeoutCompact)
		case reasonPersistDispatch, reasonPersistExec:
			return text.Msg(text.KeyScheduleCouldNotPersistExecutionCompact)
		}
		if reason == reasonStartSession || strings.HasPrefix(reason, reasonStartSessionPrefix) {
			return text.Msg(text.KeyScheduleCouldNotStartSessionCompact)
		}
	}
	switch reason {
	case reasonRelayLimit:
		return text.Msg(text.KeyScheduleTheRelaySSessionLimitHasBeenReached)
	case reasonBackgroundTimeout:
		return text.Msg(text.KeyScheduleBackgroundTimeout)
	case reasonExecFailed:
		return text.Msg(text.KeyScheduleExecutionFailedTheTaskStopped)
	case reasonExecInterrupted:
		return text.Msg(text.KeyScheduleExecutionInterruptedTheTaskStopped)
	case reasonExecExited:
		return text.Msg(text.KeyScheduleTheRunningConversationEnded)
	case reasonExecMissing:
		return text.Msg(text.KeyScheduleTheRunningConversationCouldNotBeFound)
	case reasonMsgDeliveryFailed:
		return text.Msg(text.KeyScheduleTheMessageWasNotDeliveredToTheCli)
	case reasonQueueFailed:
		return text.Msg(text.KeyScheduleTheMessageCouldNotBeQueued)
	case reasonMsgCancelled:
		return text.Msg(text.KeyScheduleTheScheduledMessageWasCanceledBeforeDeliveryTheTask)
	case reasonInputPaused:
		return text.Msg(text.KeyScheduleTheScheduledMessageIsPausedResumeOrCancelIt)
	case reasonRestartLegacy, reasonDaemonRestarted:
		return text.Msg(text.KeyScheduleDeliveryBeforeTheComputerRestartedCouldNotBeConfirmed)
	case reasonMsgUnconfirmed:
		return text.Msg(text.KeyScheduleMessageSubmissionUnconfirmed)
	case reasonNoCalendarNext:
		return text.Msg(text.KeyScheduleNoUpcomingCalendarOccurrence)
	case reasonPersistDispatch, reasonPersistExec:
		return text.Msg(text.KeyScheduleCouldNotPersistExecution)
	case reasonAgentPerms:
		return text.Msg(text.KeyScheduleTaskCreationPermissionsChangedTheTaskStopped)
	case reasonIntervalTooShort:
		return text.Msg(text.KeyScheduleTheAgentCreatedTaskIntervalIsTooShortThe)
	case reasonCatchUpExpired:
		return text.Msg(text.KeyScheduleTheCatchUpWindowExpiredThisRunWasSkipped)
	case reasonUntilReached:
		return text.Msg(text.KeyScheduleUntilReached)
	case reasonRunLimitReached:
		return text.Msg(text.KeyScheduleRunLimitReached)
	case reasonTaskCompletedManual, reasonTaskCancelledManual:
		return text.Msg(text.KeyScheduleTaskEndedBeforeManualDispatch)
	case reasonQueuedRecordFailed:
		return text.Msg(text.KeyScheduleQueuedEventRecordingFailed)
	case reasonCompletedPaused:
		return text.Msg(text.KeySchedulePausedTheScheduleExpiredInTheMeantime)
	case reasonUserPaused:
		return text.Msg(text.KeyQueuePaused)
	case reasonUserCancelled:
		return text.Msg(text.KeyScheduleDeleted)
	case "":
		return text.Msg(text.KeyScheduleExecutionOutcomeIsUnconfirmed)
	default:
		if reason == reasonStartSession || strings.HasPrefix(reason, reasonStartSessionPrefix) {
			return text.Msg(text.KeyScheduleCouldNotStartSession)
		}
		if strings.HasPrefix(reason, reasonTaskPrefix) && strings.HasSuffix(reason, reasonBeforeManualSuffix) {
			return text.Msg(text.KeyScheduleTaskStoppedBeforeManualDispatch)
		}
		if strings.HasPrefix(reason, reasonAgentDisabledPrefix) {
			id := strings.TrimSpace(strings.TrimPrefix(reason, reasonAgentDisabledPrefix))
			lookupID := id
			if lookupID == agentAliasAntigravity {
				lookupID = agentIDAgy
			}
			agName := lists.AgentByID(lookupID).Name
			if agName == "" {
				agName = id
			}
			if agName == "" {
				agName = fallbackAgentCLI
			}
			return text.Msg(text.KeyScheduleAgentDisabledReason, text.Str("agent", agName))
		}
		return text.Msg(text.KeyScheduleReasonReturnedByTheComputer, text.Str("value", reason))
	}
}

// RunResultText formats the outcome badge/status label for one Run.
func RunResultText(r *Run) *corev1.Text {
	if r == nil {
		return nil
	}
	switch r.Status {
	case statusFailed:
		return text.Msg(text.KeyAttachmentFailed)
	case statusUncertain:
		return text.Msg(text.KeyScheduleUnconfirmed)
	case statusInterrupted:
		return text.Msg(text.KeySessionInterrupted)
	case statusSkipped:
		return text.Msg(text.KeyScheduleSkipped)
	case statusCancelled:
		return text.Msg(text.KeyQueueCanceled)
	}
	if r.Notified {
		return text.Msg(text.KeyScheduleNotifiedYou)
	}
	switch r.Status {
	case statusCompleted:
		return text.Msg(text.KeyScheduleNoNotification)
	case statusDispatching:
		return text.Msg(text.KeyScheduleStarting)
	case statusQueued:
		return text.Msg(text.KeyScheduleWaitingForTheCurrentTurnToEnd)
	case statusRunning:
		return text.Msg(text.KeyScheduleRunning)
	default:
		return text.Msg(text.KeyScheduleWaitingForResults)
	}
}

// RunResultTitle returns a distinct heading only when the agent authored a notification different from final_summary.
func RunResultTitle(r *Run) string {
	if r == nil {
		return ""
	}
	if r.NotificationSource != "agent" && r.NotificationSource != "agent_and_daemon" {
		return ""
	}
	nt := collapseSpaces(r.NotificationText)
	fs := collapseSpaces(r.FinalSummary)
	if nt == "" || nt == fs {
		return ""
	}
	return nt
}

// RunSummaryText formats the human summary of a run (or its reason if stopped).
func RunSummaryText(r *Run) *corev1.Text {
	if r == nil {
		return nil
	}
	if IsStoppedRun(r.Status) {
		return ReasonText(r.Reason, false)
	}
	if r.NotificationText != "" {
		return text.Plain(r.NotificationText)
	}
	if r.FinalSummary != "" {
		return text.Plain(r.FinalSummary)
	}
	if r.Reason != "" {
		return ReasonText(r.Reason, false)
	}
	return nil
}

// RunHistoryRowText formats a run row's summary with fallback to RunResultText (or schedule.no_notification for quiet).
func RunHistoryRowText(r *Run) *corev1.Text {
	if s := RunSummaryText(r); !text.IsEmpty(s) {
		return s
	}
	if rr := RunResultText(r); !text.IsEmpty(rr) {
		return rr
	}
	return text.Msg(text.KeyScheduleNoNotification)
}

// NotificationSourceText returns a label describing who sent the notification.
func NotificationSourceText(source string) *corev1.Text {
	switch source {
	case notifSourceAgent:
		return text.Msg(text.KeyScheduleAndroidAgentNotification)
	case notifSourceDaemon:
		return text.Msg(text.KeyScheduleNotifyOnCompletion)
	case notifSourceAgentDaemon:
		return text.Msg(text.KeyScheduleAndroidAgentNotificationCompletionNotification)
	case notifSourceUndeliver:
		return text.Msg(text.KeyScheduleAndroidCannotRequestNotification)
	default:
		return nil
	}
}

// LastResultText describes how t's last finished run went. lead is set when it
// did not finish or did not run, and preview then holds the reason. Both are
// nil when no run has finished.
func LastResultText(t *Task, b CalendarBounds) (lead, preview *corev1.Text) {
	runs := slices.DeleteFunc(AllRuns(t), func(r *Run) bool { return IsInProgressStatus(r.Status) })
	if len(runs) == 0 {
		return nil, nil
	}
	last := runs[0]
	if IsStoppedRun(last.Status) {
		return StoppedRunText(last)
	}
	if ln := LatestNotification(t); ln != nil && !IsStoppedRun(ln.Status) {
		return nil, RunHistoryRowText(ln)
	}
	today := 0
	for _, r := range runs {
		if b.DayBucketKey(RunTimeMs(r)) != dayToday {
			break
		}
		if !IsQuietRun(r) {
			today = 0
			break
		}
		today++
	}
	if today > 1 {
		return nil, text.Msg(text.KeyScheduleRunsTodayNoneNotifiedYou, text.Int("count", int64(today)))
	}
	return nil, text.Msg(text.KeyScheduleLastResult, text.ArgText("result", RunResultText(last)), text.ArgText("time", WhenText(RunTimeMs(last), b)))
}

// StoppedRunText says that a run did not finish, or did not run at all, and why.
func StoppedRunText(r *Run) (lead, reason *corev1.Text) {
	lead = text.Msg(text.KeyScheduleLastRunUnfinished)
	if r.Status == statusSkipped || r.Status == statusCancelled {
		lead = text.Msg(text.KeyScheduleLastRunSkipped)
	}
	return lead, ReasonText(r.Reason, true)
}

// NextRowText says when an upcoming task runs next, or that it is paused.
func NextRowText(t *Task, b CalendarBounds) *corev1.Text {
	if GroupOf(t) == GroupPaused {
		return text.Msg(text.KeyQueuePaused)
	}
	ms := ParseRFC3339Ms(t.NextRunAt)
	if ms <= 0 {
		return text.Msg(text.KeyScheduleNextRunPending)
	}
	return NextTimeText(ms, b)
}

// NextTimeText formats a coming moment; a weekday stands in for the date within
// a week.
func NextTimeText(ms int64, b CalendarBounds) *corev1.Text {
	if _, _, _, _, dayAfter := b.bounds(); dayAfter > 0 && ms >= dayAfter && ms < dayAfter+5*86_400_000 {
		return text.Msg(text.KeyTimeDayClock, text.ArgText("day", text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_WEEKDAY)), text.ArgTimestamp(paramClock, ms, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME))
	}
	return WhenText(ms, b)
}

// StartedRowText formats when a run started; one still waiting to start has no
// time to show.
func StartedRowText(r *Run, b CalendarBounds) *corev1.Text {
	ms := ParseRFC3339Ms(r.StartedAt)
	if ms <= 0 {
		return nil
	}
	when := WhenText(ms, b)
	if b.DayBucketKey(ms) == dayToday {
		when = RowTimeText(ms, b)
	}
	return text.Msg(text.KeyScheduleStartedAt, text.ArgText("time", when))
}

// AttentionLeadText returns the leading status word ("Could not run" vs "Stopped").
func AttentionLeadText(t *Task) *corev1.Text {
	if t != nil && t.Status == statusFailed && OneShot(t) {
		return text.Msg(text.KeyScheduleCouldNotRun)
	}
	return text.Msg(text.KeyScheduleStopped)
}

// AttentionBannerText builds the full detail recovery banner message for a stopped task.
func AttentionBannerText(t *Task, b CalendarBounds) *corev1.Text {
	if t == nil {
		return nil
	}
	if TargetMissing(t) {
		reasonTxt := ReasonText(reasonExecMissing, false)
		var failedMs int64
		for _, r := range AllRuns(t) {
			if r.Status == statusFailed && r.Reason == t.Reason {
				failedMs = RunTimeMs(r)
				break
			}
		}
		if failedMs == 0 {
			for _, r := range AllRuns(t) {
				if r.Status == statusFailed {
					failedMs = RunTimeMs(r)
					break
				}
			}
		}
		if failedMs > 0 {
			return text.Msg(text.KeyScheduleMissingTargetRun, text.ArgText("reason", reasonTxt), text.ArgText("time", WhenText(failedMs, b)))
		}
		return text.Msg(text.KeyScheduleMissingTarget, text.ArgText("reason", reasonTxt))
	}
	reasonTxt := ReasonText(t.Reason, false)
	var notice *corev1.Text
	switch {
	case t.Status == statusUncertain:
		notice = text.Msg(text.KeyScheduleAttentionUncertain, text.ArgText("reason", reasonTxt))
	case FailedOnce(t):
		notice = text.Msg(text.KeyScheduleIosAttentionOnce, text.ArgText("reason", reasonTxt))
	default:
		notice = text.Msg(text.KeyScheduleAttentionResume, text.ArgText("reason", reasonTxt))
	}
	if t.Reason == reasonAgentPerms {
		return text.Msg(text.KeyScheduleIosTakeoverNotice, text.ArgText("notice", notice))
	}
	return notice
}

// TakeoverText returns a localized takeover label when the task was taken over from an agent delegation.
func TakeoverText(t *Task) *corev1.Text {
	if t == nil || t.Takeover == nil {
		return nil
	}
	if t.Takeover.Via == takeoverViaLocal {
		return text.Msg(text.KeyScheduleTakeoverViaLocal)
	}
	return text.Msg(text.KeyScheduleTakeoverViaClient)
}

// CreationFooterText builds the detail footer describing execution mode, creator, and creation timestamp.
func CreationFooterText(t *Task, b CalendarBounds) *corev1.Text {
	if t == nil {
		return nil
	}
	var kind *corev1.Text
	if t.Spec.Target.Type == "resume_session" {
		kind = text.Msg(text.KeyScheduleMessagesGoToTheCurrentConversationAndWaitFor)
	} else {
		kind = text.Msg(text.KeyScheduleEachRunOpensANewConversationGroupedUnderThis)
	}
	var owner *corev1.Text
	if t.Source == "agent" {
		owner = text.Msg(text.KeyScheduleCreatedByTheAgentInAConversation)
	} else {
		owner = text.Msg(text.KeyScheduleCreatedByYou)
	}
	if ms := ParseRFC3339Ms(t.CreatedAt); ms > 0 {
		return text.Msg(text.KeyScheduleCreationSummaryAt,
			text.ArgText("kind", kind),
			text.ArgText("owner", owner),
			text.ArgText("time", WhenText(ms, b)),
		)
	}
	return text.Msg(text.KeyScheduleCreationSummary,
		text.ArgText("kind", kind),
		text.ArgText("owner", owner),
	)
}
