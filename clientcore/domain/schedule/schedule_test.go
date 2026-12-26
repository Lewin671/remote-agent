package schedule

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/text"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func testBounds() CalendarBounds {
	// 2026-10-10T00:00:00Z = 1791590400000 ms
	today := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC).UnixMilli()
	day := int64(86_400_000)
	return CalendarBounds{
		Cal: lists.Calendar{
			NowMs:            today + 12*3600*1000,
			TodayStartMs:     today,
			YesterdayStartMs: today - day,
			WeekStartMs:      today - 4*day,
			NowYear:          2026,
		},
		LocalTimezone:           "UTC",
		TomorrowStartMs:         today + day,
		DayAfterTomorrowStartMs: today + 2*day,
	}
}

func TestVisibilityAndGrouping(t *testing.T) {
	cases := []struct {
		name      string
		task      *Task
		hasNew    bool
		visible   bool
		group     TaskGroup
		inbox     InboxGroup
		targetMis bool
	}{
		{
			name:    "active task",
			task:    &Task{ID: "t1", Status: "active"},
			visible: true,
			group:   GroupActive,
			inbox:   InboxUpcoming,
		},
		{
			name:    "running",
			task:    &Task{ID: "t1", Status: "active", Active: &Run{ID: "r", Status: "running"}},
			visible: true,
			group:   GroupActive,
			inbox:   InboxRunning,
		},
		{
			name:    "running with an unread result stays with the results",
			task:    &Task{ID: "t1", Status: "active", Active: &Run{ID: "r", Status: "running"}},
			hasNew:  true,
			visible: true,
			group:   GroupActive,
			inbox:   InboxFresh,
		},
		{
			name:    "user paused",
			task:    &Task{ID: "t2", Status: "paused", Reason: "user_paused"},
			visible: true,
			group:   GroupPaused,
			inbox:   InboxUpcoming,
		},
		{
			name:    "system paused attention",
			task:    &Task{ID: "t3", Status: "paused", Reason: "relay_session_limit"},
			visible: true,
			group:   GroupAttention,
			inbox:   InboxAttention,
		},
		{
			name:    "user cancelled hidden",
			task:    &Task{ID: "t4", Status: "cancelled", Reason: "user_cancelled"},
			visible: false,
			group:   GroupEnded,
			inbox:   InboxEnded,
		},
		{
			name:    "system cancelled attention",
			task:    &Task{ID: "t5", Status: "cancelled", Reason: "agent_schedule_permissions_changed"},
			visible: true,
			group:   GroupAttention,
			inbox:   InboxAttention,
		},
		{
			name:    "completed no unread -> ended",
			task:    &Task{ID: "t6", Status: "completed"},
			visible: true,
			group:   GroupEnded,
			inbox:   InboxEnded,
		},
		{
			name:    "completed with unread -> fresh",
			task:    &Task{ID: "t7", Status: "completed"},
			hasNew:  true,
			visible: true,
			group:   GroupEnded,
			inbox:   InboxFresh,
		},
		{
			name:      "target missing detected across reasons",
			task:      &Task{ID: "t8", Status: "failed", Reason: "execution_session_exited", Spec: Spec{Target: Target{Type: "resume_session", Session: "s1"}}},
			visible:   true,
			group:     GroupAttention,
			inbox:     InboxAttention,
			targetMis: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Visible(tc.task); got != tc.visible {
				t.Fatalf("Visible = %v, want %v", got, tc.visible)
			}
			if got := GroupOf(tc.task); got != tc.group {
				t.Fatalf("GroupOf = %v, want %v", got, tc.group)
			}
			if got := InboxGroupOf(tc.task, tc.hasNew); got != tc.inbox {
				t.Fatalf("InboxGroupOf = %v, want %v", got, tc.inbox)
			}
			if got := TargetMissing(tc.task); got != tc.targetMis {
				t.Fatalf("TargetMissing = %v, want %v", got, tc.targetMis)
			}
		})
	}
}

func TestNameDerivationAndClipping(t *testing.T) {
	longMsg := strings.Repeat("你", 70) + "。后面一句"
	clipped := ClipName(longMsg)
	if len([]rune(clipped)) != TitleMaxRunes {
		t.Fatalf("rune len = %d, want %d", len([]rune(clipped)), TitleMaxRunes)
	}
	if got := NameInput(strings.Repeat("a", 65)); len([]rune(got)) != TitleMaxRunes {
		t.Fatalf("NameInput len = %d, want %d", len([]rune(got)), TitleMaxRunes)
	}
	if got := ResolveName("", "  Check  build\n\nNext line  "); got != "Check build" {
		t.Fatalf("ResolveName newline = %q, want %q", got, "Check build")
	}
	if got := ResolveName("", "第一句！第二句"); got != "第一句" {
		t.Fatalf("ResolveName Chinese punctuation = %q, want %q", got, "第一句")
	}
	if got := ResolveName("", "First sentence. Second sentence."); got != "First sentence" {
		t.Fatalf("ResolveName English punctuation = %q, want %q", got, "First sentence")
	}
	if got := ResolveName("", "   "); got != "" {
		t.Fatalf("ResolveName fallback = %q, want empty", got)
	}
}

func TestZonesAndTimingText(t *testing.T) {
	b := testBounds()
	if got := CanonicalZone("Asia/Chongqing"); got != "Asia/Shanghai" {
		t.Fatalf("CanonicalZone(Asia/Chongqing) = %q", got)
	}
	sameZone := TimingText(Trigger{
		Type:     "calendar",
		Time:     "08:00",
		Timezone: "UTC",
	}, b)
	if sameZone.GetKey() != text.KeyScheduleDailyAt {
		t.Fatalf("same zone key = %q, want %q", sameZone.GetKey(), text.KeyScheduleDailyAt)
	}

	jitter := TimingText(Trigger{Type: "calendar", Time: "10:10", Timezone: "UTC", JitterMinutes: 50}, b)
	if w := jitter.GetArgs()[0].GetTextValue(); w.GetKey() != text.KeyScheduleRandomWindow || w.GetArgs()[1].GetStrValue() != "11:00" {
		t.Fatalf("jitter window = %+v", jitter)
	}

	diffZone := TimingText(Trigger{
		Type:     "calendar",
		Time:     "08:00",
		Timezone: "Asia/Chongqing",
	}, b)
	if diffZone.GetKey() != text.KeyScheduleFrequencyInZone {
		t.Fatalf("diff zone key = %q, want %q", diffZone.GetKey(), text.KeyScheduleFrequencyInZone)
	}
	if len(diffZone.GetArgs()) != 2 || diffZone.GetArgs()[1].GetTextValue().GetKey() != text.KeyScheduleBeijingTime {
		t.Fatalf("diff zone args = %+v", diffZone.GetArgs())
	}
}

func TestRunGroupsAndQuietSpans(t *testing.T) {
	b := testBounds()
	base := b.Cal.TodayStartMs
	runs := []*Run{
		{ID: "r5", Status: "completed", Notified: false, FinalSummary: "ok5", EndedAt: FormatRFC3339Ms(base + 5*3600*1000)},
		{ID: "r4", Status: "completed", Notified: false, FinalSummary: "ok4", EndedAt: FormatRFC3339Ms(base + 4*3600*1000)},
		{ID: "r3", Status: "completed", Notified: false, InputPaused: true, FinalSummary: "paused", EndedAt: FormatRFC3339Ms(base + 3*3600*1000)},
		{ID: "r2", Status: "completed", Notified: false, FinalSummary: "ok2", EndedAt: FormatRFC3339Ms(base + 2*3600*1000)},
		{ID: "r1", Status: "completed", Notified: false, FinalSummary: "ok1", EndedAt: FormatRFC3339Ms(base - 2*3600*1000)},
	}
	groups := RunGroups(runs, b)
	// Expected: [r5, r4, r2] same-day quiet folded; [r3] individual (input_paused); [r1] prev day single quiet
	if len(groups) != 3 {
		t.Fatalf("RunGroups len = %d, want 3", len(groups))
	}
	if !groups[0].Quiet || len(groups[0].Runs) != 3 {
		t.Fatalf("groups[0] = %+v, want folded 3 same-day quiet runs", groups[0])
	}
	if groups[1].Quiet || groups[1].Runs[0].ID != "r3" {
		t.Fatalf("groups[1] = %+v, want non-quiet r3", groups[1])
	}
	if groups[2].Quiet || groups[2].Runs[0].ID != "r1" {
		t.Fatalf("groups[2] = %+v, want unfolded single r1", groups[2])
	}

	events := []*v1.Event{
		{Seq: 1, Time: timestamppbNow(base + 1000), Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "quiet prompt"}}, Origin: &v1.Origin{ScheduledTaskId: "t1", ScheduledRunId: "r-a"}},
		{Seq: 2, Time: timestamppbNow(base + 2000), Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{ScheduledTaskId: "t1", ScheduledRunId: "r-a", Outcome: v1.TurnOutcome_TURN_OUTCOME_COMPLETED}}},
		{Seq: 3, Time: timestamppbNow(base + 3000), Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "prompt"}}, Origin: &v1.Origin{ScheduledTaskId: "t1", ScheduledRunId: "r-b"}},
		{Seq: 4, Time: timestamppbNow(base + 4000), Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Phase: "final_answer", Text: "second answer"}}},
		{Seq: 5, Time: timestamppbNow(base + 5000), Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{ScheduledTaskId: "t1", ScheduledRunId: "r-b", ScheduledNotified: true, Outcome: v1.TurnOutcome_TURN_OUTCOME_COMPLETED}}},
	}
	if ans := FinalAnswer("r-b", events); ans != "second answer" {
		t.Fatalf("FinalAnswer(r-b) = %q, want %q", ans, "second answer")
	}
	spans := QuietSpans(events, nil)
	if len(spans) != 1 || spans[0].RunID != "r-a" {
		t.Fatalf("QuietSpans = %+v, want only r-a", spans)
	}

	// DST-exact DayBucketKey: summer PDT (-420) calendar inspecting a winter PST (-480) timestamp
	// at 23:30 PST (07:30 UTC next day -> 00:30 under fixed summer offset) must bucket on 2026-01-15.
	winter2330PST := time.Date(2026, time.January, 16, 7, 30, 0, 0, time.UTC).UnixMilli()
	summerNow := time.Date(2026, time.July, 15, 19, 0, 0, 0, time.UTC).UnixMilli()
	dstBounds := CalendarBounds{
		Cal: lists.Calendar{
			NowMs:            summerNow,
			TodayStartMs:     time.Date(2026, time.July, 15, 7, 0, 0, 0, time.UTC).UnixMilli(),
			YesterdayStartMs: time.Date(2026, time.July, 14, 7, 0, 0, 0, time.UTC).UnixMilli(),
			NowYear:          2026,
			UTCOffsetMinutes: -420,
			HasUTCOffset:     true,
			TZTransitions: []lists.TZTransition{
				{AtMs: time.Date(2025, time.November, 2, 9, 0, 0, 0, time.UTC).UnixMilli(), OffsetMinutes: -480},
				{AtMs: time.Date(2026, time.March, 8, 10, 0, 0, 0, time.UTC).UnixMilli(), OffsetMinutes: -420},
			},
		},
	}
	if got := dstBounds.DayBucketKey(winter2330PST); got != "2026-01-15" {
		t.Fatalf("DayBucketKey(23:30 PST under PDT cal) = %q, want 2026-01-15", got)
	}
}

func TestTimingDraftValidation(t *testing.T) {
	b := testBounds()
	nowMs := b.Cal.NowMs

	d := NewTimingDraft(nowMs, "UTC", b)
	if d.Kind != TimingDaily || d.Time != "08:00" || d.Count != "10" {
		t.Fatalf("unexpected default draft: %+v", d)
	}
	tr, errTxt := d.BuildTrigger(TimingBuildInput{NowMs: nowMs})
	if errTxt != nil || tr.Type != "calendar" || tr.Time != "08:00" {
		t.Fatalf("default BuildTrigger = (%+v, %v)", tr, errTxt)
	}

	// Overflow guard on interval
	badInt := d
	badInt.Kind = TimingInterval
	badInt.Unit = UnitDays
	badInt.Interval = "999999999999999"
	if _, errTxt := badInt.BuildTrigger(TimingBuildInput{NowMs: nowMs}); errTxt == nil || errTxt.GetKey() != text.KeyScheduleIosEnterAValidInterval {
		t.Fatalf("expected overflow error, got %v (max/day=%d)", errTxt, int64(math.MaxInt64/86400))
	}

	// Editing a jittered calendar task keeps its value, offers it among sorted options,
	// applies user edits, clears on non-calendar kinds, and clamps to the same local day.
	jDraft := TimingDraftFromTrigger(Trigger{Type: "calendar", Time: "10:10", Timezone: "UTC", JitterMinutes: 50}, nowMs, "UTC", b)
	if jDraft.JitterMinutes != 50 {
		t.Fatalf("TimingDraftFromTrigger jitter = %d, want 50", jDraft.JitterMinutes)
	}
	if opts := JitterOptionMinutes(jDraft.JitterMinutes); !slices.Equal(opts, []int64{0, 15, 30, 50, 60}) {
		t.Fatalf("JitterOptionMinutes(50) = %v, want [0 15 30 50 60]", opts)
	}
	if opts := JitterOptionMinutes(0); !slices.Equal(opts, []int64{0, 15, 30, 60}) {
		t.Fatalf("JitterOptionMinutes(0) = %v, want [0 15 30 60]", opts)
	}
	jDraft.Time = "23:30"
	if got, errTxt := jDraft.BuildTrigger(TimingBuildInput{NowMs: nowMs}); errTxt != nil || got.JitterMinutes != 29 {
		t.Fatalf("BuildTrigger clamped jitter = (%+v, %v)", got, errTxt)
	}
	jDraft.Time = "10:10"
	jDraft.JitterMinutes = 30
	if got, errTxt := jDraft.BuildTrigger(TimingBuildInput{NowMs: nowMs}); errTxt != nil || got.JitterMinutes != 30 {
		t.Fatalf("BuildTrigger updated jitter = (%+v, %v)", got, errTxt)
	}
	jDraft.JitterMinutes = 0
	if got, errTxt := jDraft.BuildTrigger(TimingBuildInput{NowMs: nowMs}); errTxt != nil || got.JitterMinutes != 0 {
		t.Fatalf("BuildTrigger cleared jitter = (%+v, %v)", got, errTxt)
	}
	jDraft.JitterMinutes = 50
	for _, kind := range []TimingKind{TimingOnce, TimingInterval} {
		switched := jDraft
		switched.Kind = kind
		switched.Date = "2026-10-12"
		if got, errTxt := switched.BuildTrigger(TimingBuildInput{NowMs: nowMs}); errTxt != nil || got.JitterMinutes != 0 {
			t.Fatalf("BuildTrigger kind=%v jitter = (%+v, %v), want 0", kind, got, errTxt)
		}
	}

	// Shell-provided DST gap flag (works consistently on WASM without tzdata)
	onceDraft := d
	onceDraft.Kind = TimingOnce
	onceDraft.Date = "2026-03-08"
	onceDraft.Time = "02:30"
	onceDraft.Zone = "America/New_York"
	if _, errTxt := onceDraft.BuildTrigger(TimingBuildInput{NowMs: nowMs, AtDSTGap: true}); errTxt == nil || errTxt.GetKey() != text.KeyScheduleDaylightSavingTimeSkipsThisTimeInTheSelected {
		t.Fatalf("expected DST gap error, got %v", errTxt)
	}
}

func TestSeenTrackerLifecycle(t *testing.T) {
	tr := NewSeenTracker()
	t1 := &Task{
		ID:     "t1",
		Status: "active",
		Runs: []Run{
			{ID: "r1", Status: "completed", Notified: true, SessionID: "s1", NotificationSessionID: "s1", NotificationSeq: 5},
			{ID: "r0", Status: "completed", Notified: true, SessionID: "s0", NotificationSessionID: "s0", NotificationSeq: 1},
		},
	}

	// Before seen baseline loads, do not flash false unread badges; once baseline loads, only unseen runs are unread.
	tr.Observe("m1", []*Task{t1}, true)
	if tr.HasNewResult("m1", t1) {
		t.Fatalf("expected false before seen loaded")
	}
	tr.LoadSeen("m1", []SeenToken{{TaskID: "t1", RunID: "r0"}}, true)
	if !tr.HasNewResult("m1", t1) {
		t.Fatalf("expected r1 unread after LoadSeen with only r0")
	}

	// Mark read emits Dismiss for task's notified runs; MarkUnread protects r1 against re-marking when polling same run.
	out := tr.MarkRead("m1", t1)
	if tr.HasNewResult("m1", t1) || len(out.Dismiss) != 2 || out.Dismiss[0].RunID != "r1" {
		t.Fatalf("expected read + dismiss r1/r0 after MarkRead, got (%v, %+v)", tr.HasNewResult("m1", t1), out)
	}
	tr.MarkUnread("m1", t1)
	if !tr.HasNewResult("m1", t1) {
		t.Fatalf("expected unread after MarkUnread")
	}
	tr.Observe("m1", []*Task{t1}, true)
	if !tr.HasNewResult("m1", t1) {
		t.Fatalf("unread guard broken on Observe")
	}

	// OpenTask captures entry unread and marks read; adding new notified run r2 emits Dismiss for r2.
	t1.Runs = append(t1.Runs, Run{ID: "r2", Status: "completed", Notified: true, SessionID: "s2", NotificationSessionID: "s2", NotificationSeq: 8})
	tr.Observe("m1", []*Task{t1}, true)
	tr.ShowList()
	out = tr.OpenTask("m1", "t1")
	if len(out.SaveMachines) != 1 || len(out.Dismiss) != 1 || out.Dismiss[0].RunID != "r2" {
		t.Fatalf("OpenTask outcome = %+v, want dismiss r2", out)
	}
	if !tr.DetailUnread("m1", "t1")["r1"] {
		t.Fatalf("expected entryUnread to preserve r1 during detail visit")
	}
	tr.CloseTask("m1", "t1")
	if tr.HasNewResult("m1", t1) {
		t.Fatalf("expected read after CloseTask")
	}

	// SetVisibleSessionPaused preserves manuallyUnread and unreadReturnSession guards across background/foreground,
	// while still marking unguarded runs read on resume; genuinely leaving the session clears the guards.
	tr.OpenTask("m1", "t1")
	tr.MarkUnread("m1", t1)
	tr.CloseTask("m1", "t1")
	// Returning to r2's session consumes unreadReturnSession but keeps manuallyUnread.
	tr.SetVisibleSession("s2")
	if !tr.HasNewResult("m1", t1) {
		t.Fatalf("expected r2 to stay unread after returning to its session")
	}
	tr.SetVisibleSessionPaused(true)
	// A new notified run arriving on s2 while paused must NOT be marked read yet.
	t1.Runs = append(t1.Runs, Run{ID: "r3", Status: "completed", Notified: true, SessionID: "s2", NotificationSessionID: "s2", NotificationSeq: 9})
	tr.Observe("m1", []*Task{t1}, true)
	if !tr.UnreadIDs("m1", t1)["r2"] || !tr.UnreadIDs("m1", t1)["r3"] {
		t.Fatalf("expected both r2 and r3 unread while paused, got %+v", tr.UnreadIDs("m1", t1))
	}
	// Resuming marks r3 read while preserving manually-unread r2.
	out = tr.SetVisibleSessionPaused(false)
	if !tr.UnreadIDs("m1", t1)["r2"] {
		t.Fatalf("expected manually-unread r2 to survive pause/resume, got %+v", tr.UnreadIDs("m1", t1))
	}
	if tr.UnreadIDs("m1", t1)["r3"] || len(out.SaveMachines) != 1 {
		t.Fatalf("expected unguarded r3 marked read on resume, unread=%+v out=%+v", tr.UnreadIDs("m1", t1), out)
	}
	// Genuinely leaving s2 clears manuallyUnread so re-opening s2 marks r2 read.
	tr.SetVisibleSession("")
	tr.SetVisibleSession("s2")
	if tr.HasNewResult("m1", t1) {
		t.Fatalf("expected r2 marked read after leaving and re-opening s2, got %+v", tr.UnreadIDs("m1", t1))
	}

	// Forget clears machine.
	tr.Forget("m1")
	if len(tr.TokensFor("m1")) != 0 {
		t.Fatalf("expected tokens cleared after Forget")
	}
}

func TestJSONCodec(t *testing.T) {
	spec := Spec{
		Notify:  "agent_only",
		Title:   "Check \"build\" \n\t🚀",
		Message: "Line 1\nLine 2 \\ slash",
		Trigger: Trigger{
			Type:            "calendar",
			Time:            "09:30",
			Weekdays:        []int{1, 3, 5},
			Timezone:        "Asia/Shanghai",
			MaxRuns:         5,
			DelaySeconds:    10,
			IntervalSeconds: 60,
		},
		Target: Target{
			Type:   "new_session",
			Cwd:    "/Users/me/app",
			Agent:  "codex",
			Model:  "gpt-5.4",
			Effort: "high",
			Mode:   "auto",
		},
		LateSeconds: 120,
	}
	encoded, err := EncodeSpec(spec)
	if err != nil {
		t.Fatalf("EncodeSpec: %v", err)
	}
	var stdSpec Spec
	if err := json.Unmarshal(encoded, &stdSpec); err != nil {
		t.Fatalf("stdlib Unmarshal(EncodeSpec): %v", err)
	}
	if !reflect.DeepEqual(spec, stdSpec) {
		t.Fatalf("EncodeSpec roundtrip mismatch: got %+v, want %+v", stdSpec, spec)
	}

	rawList := []byte(`{
		"extra": {"nested": [1, -2.5e+3, true, false, null, "\u4f60\u597d\ud83d\ude80"]},
		"tasks": [
			{
				"id": "t1",
				"revision": 7,
				"status": "active",
				"source": "client",
				"takeover": {"session": "s-t", "via": "local"},
				"manual_request": {"retry_failed": true, "request_id": "mr-1", "requested_at": "2026-10-10T00:00:00Z"},
				"spec": {"title": "\u65e5\u62a5\ud83d\ude80", "message": "go", "trigger": {"type": "calendar", "time": "08:00", "weekdays": [1, 5], "timezone": "UTC"}, "target": {"type": "new_session", "cwd": "/Users/me/app"}},
				"runs": [{"id": "r1", "status": "completed", "notified": true, "notification_seq": 3, "start_seq": 1}],
				"active_run": null,
				"unknown_field": {"k": [1, 2]}
			}
		]
	}`)
	tasks, err := DecodeTaskList(rawList)
	if err != nil || len(tasks) != 1 || tasks[0].Spec.Title != "日报🚀" || tasks[0].Takeover.Via != "local" {
		t.Fatalf("DecodeTaskList = (%+v, %v)", tasks, err)
	}
	if _, err := DecodeTaskList(nil); err != errEmptyListResponse {
		t.Fatalf("DecodeTaskList(nil) err = %v, want %v", err, errEmptyListResponse)
	}
	if _, err := DecodeTaskList([]byte(`{"other":[]}`)); err != errMissingTasksField {
		t.Fatalf("expected errMissingTasksField on missing tasks field, got %v", err)
	}
	if empty, err := DecodeTaskList([]byte(`{"tasks":null}`)); err != nil || len(empty) != 0 {
		t.Fatalf("DecodeTaskList(null tasks) = (%+v, %v)", empty, err)
	}
	if _, err := DecodeTask([]byte(`{"id":"t1"}{"id":"t2"}`)); err != errTrailingTaskJSON {
		t.Fatalf("expected errTrailingTaskJSON on trailing JSON, got %v", err)
	}
	if got, err := DecodeTask([]byte(`null`)); err != nil || got != nil {
		t.Fatalf("DecodeTask(null) = (%+v, %v)", got, err)
	}
}

func timestamppbNow(ms int64) *timestamppb.Timestamp {
	return &timestamppb.Timestamp{Seconds: ms / 1000, Nanos: int32((ms % 1000) * 1_000_000)}
}

// testOracleResolveWall mimics the shell-side timezone resolver using Go's test-only
// time/tzdata oracle (matching internal/schedule.CalendarOn and pre-change native core):
// nonexistent spring-forward wall times report gap=true; repeated fall-back wall times
// pick the earlier occurrence.
func testOracleResolveWall(t *testing.T, dateStr, timeStr string, sec int, zone string) (zoneValid bool, ms *int64, dstGap bool) {
	t.Helper()
	z := strings.TrimSpace(zone)
	if z == "" || z == zoneLocal {
		return false, nil, false
	}
	loc, err := time.LoadLocation(CanonicalZone(z))
	if err != nil {
		return false, nil, false
	}
	y, mo, day, okDate := parseYMD(dateStr)
	hr, mn, okTime := parseHHMM(timeStr)
	if !okDate || !okTime {
		return true, nil, false
	}
	base := time.Date(y, mo, day, hr, mn, sec, 0, loc)
	if base.Year() != y || base.Month() != mo || base.Day() != day || base.Hour() != hr || base.Minute() != mn || base.Second() != sec {
		return true, nil, true
	}
	best := base
	for _, delta := range []time.Duration{time.Hour, 30 * time.Minute} {
		earlier := best.Add(-delta)
		if earlier.Year() == y && earlier.Month() == mo && earlier.Day() == day && earlier.Hour() == hr && earlier.Minute() == mn && earlier.Second() == sec && earlier.Before(best) {
			best = earlier
		}
	}
	v := best.UnixMilli()
	return true, &v, false
}

func testOracleFormatDate(t *testing.T, ms int64, zone string) string {
	t.Helper()
	loc, err := time.LoadLocation(CanonicalZone(zone))
	if err != nil {
		t.Fatalf("LoadLocation(%q): %v", zone, err)
	}
	return time.UnixMilli(ms).In(loc).Format("2006-01-02")
}

func TestShellDelegatedTimingResolutionInZoneAndDST(t *testing.T) {
	b := testBounds()
	nowMs := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	boolPtr := func(v bool) *bool { return &v }
	int64Ptr := func(v int64) *int64 { return &v }

	t.Run("BuildTrigger_DST_and_zone_table", func(t *testing.T) {
		cases := []struct {
			name        string
			draft       TimingDraft
			useOracle   bool
			explicitIn  *TimingBuildInput
			wantErrKey  string
			wantAt      string
			wantUntil   string
			wantZoneOut string
		}{
			{
				name:       "spring_forward_gap_once_NY",
				draft:      TimingDraft{Kind: TimingOnce, Date: "2026-03-08", Time: "02:30", Zone: "America/New_York"},
				useOracle:  true,
				wantErrKey: text.KeyScheduleDaylightSavingTimeSkipsThisTimeInTheSelected,
			},
			{
				name:       "spring_forward_gap_once_LA",
				draft:      TimingDraft{Kind: TimingOnce, Date: "2027-03-14", Time: "02:30", Zone: "America/Los_Angeles"},
				useOracle:  true,
				wantErrKey: text.KeyScheduleDaylightSavingTimeSkipsThisTimeInTheSelected,
			},
			{
				name:       "spring_forward_gap_once_Berlin",
				draft:      TimingDraft{Kind: TimingOnce, Date: "2026-03-29", Time: "02:30", Zone: "Europe/Berlin"},
				useOracle:  true,
				wantErrKey: text.KeyScheduleDaylightSavingTimeSkipsThisTimeInTheSelected,
			},
			{
				name:       "spring_forward_30m_gap_Lord_Howe",
				draft:      TimingDraft{Kind: TimingOnce, Date: "2026-10-04", Time: "02:15", Zone: "Australia/Lord_Howe"},
				useOracle:  true,
				wantErrKey: text.KeyScheduleDaylightSavingTimeSkipsThisTimeInTheSelected,
			},
			{
				name:      "fall_back_fold_picks_earlier_NY",
				draft:     TimingDraft{Kind: TimingOnce, Date: "2026-11-01", Time: "01:30", Zone: "America/New_York"},
				useOracle: true,
				wantAt:    "2026-11-01T05:30:00Z", // EDT (-04:00), earlier occurrence
			},
			{
				name:      "fall_back_fold_picks_earlier_Berlin",
				draft:     TimingDraft{Kind: TimingOnce, Date: "2027-10-31", Time: "02:30", Zone: "Europe/Berlin"},
				useOracle: true,
				wantAt:    "2027-10-31T00:30:00Z", // CEST (+02:00), earlier occurrence
			},
			{
				name:      "fall_back_30m_fold_picks_earlier_Lord_Howe",
				draft:     TimingDraft{Kind: TimingOnce, Date: "2026-04-05", Time: "01:45", Zone: "Australia/Lord_Howe"},
				useOracle: true,
				wantAt:    "2026-04-04T14:45:00Z", // LHDT (+11:00), earlier occurrence
			},
			{
				name:        "cross_zone_daily_with_end_date_LA_PDT",
				draft:       TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "America/Los_Angeles", End: EndDate, UntilDate: "2026-10-10"},
				useOracle:   true,
				wantUntil:   "2026-10-11T06:59:59Z",
				wantZoneOut: "America/Los_Angeles",
			},
			{
				name:        "cross_zone_daily_with_end_date_Shanghai",
				draft:       TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "Asia/Shanghai", End: EndDate, UntilDate: "2026-10-10"},
				useOracle:   true,
				wantUntil:   "2026-10-10T15:59:59Z",
				wantZoneOut: "Asia/Shanghai",
			},
			{
				name:        "dst_before_spring_forward_end_date_LA",
				draft:       TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "America/Los_Angeles", End: EndDate, UntilDate: "2027-03-13"},
				useOracle:   true,
				wantUntil:   "2027-03-14T07:59:59Z", // PST (-08:00)
				wantZoneOut: "America/Los_Angeles",
			},
			{
				name:        "dst_spring_forward_day_end_date_LA",
				draft:       TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "America/Los_Angeles", End: EndDate, UntilDate: "2027-03-14"},
				useOracle:   true,
				wantUntil:   "2027-03-15T06:59:59Z", // PDT (-07:00), not fixed PST offset
				wantZoneOut: "America/Los_Angeles",
			},
			{
				name:        "dst_before_fall_back_end_date_LA",
				draft:       TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "America/Los_Angeles", End: EndDate, UntilDate: "2027-11-06"},
				useOracle:   true,
				wantUntil:   "2027-11-07T06:59:59Z", // PDT (-07:00)
				wantZoneOut: "America/Los_Angeles",
			},
			{
				name:        "dst_fall_back_day_end_date_LA",
				draft:       TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "America/Los_Angeles", End: EndDate, UntilDate: "2027-11-07"},
				useOracle:   true,
				wantUntil:   "2027-11-08T07:59:59Z", // PST (-08:00), not fixed PDT offset
				wantZoneOut: "America/Los_Angeles",
			},
			{
				name:        "dst_fall_back_fold_at_23_59_59_Santiago",
				draft:       TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "America/Santiago", End: EndDate, UntilDate: "2026-04-04"},
				useOracle:   true,
				wantUntil:   "2026-04-05T02:59:59Z", // CLST (-03:00), earlier occurrence of repeated 23:59:59
				wantZoneOut: "America/Santiago",
			},
			{
				name:       "dst_spring_forward_end_date_without_shell_until_ms_refuses_fixed_offset",
				draft:      TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "America/Los_Angeles", End: EndDate, UntilDate: "2027-03-14"},
				explicitIn: &TimingBuildInput{NowMs: nowMs, ZoneValid: boolPtr(true)},
				wantErrKey: text.KeyScheduleChooseAValidDateAndTime,
			},
			{
				name:       "until_dst_gap_rejected",
				draft:      TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "America/Los_Angeles", End: EndDate, UntilDate: "2027-03-14"},
				explicitIn: &TimingBuildInput{NowMs: nowMs, ZoneValid: boolPtr(true), UntilDSTGap: true},
				wantErrKey: text.KeyScheduleDaylightSavingTimeSkipsThisTimeInTheSelected,
			},
			{
				name:       "invalid_iana_zone_with_slash_rejected_by_shell",
				draft:      TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "Asia/NoSuchCity"},
				useOracle:  true,
				wantErrKey: text.KeyScheduleIosChooseAValidIanaTimeZone,
			},
			{
				name:       "invalid_local_zone_rejected_even_if_shell_omits_zone_valid",
				draft:      TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "Local"},
				explicitIn: &TimingBuildInput{NowMs: nowMs},
				wantErrKey: text.KeyScheduleIosChooseAValidIanaTimeZone,
			},
			{
				name:       "invalid_empty_zone_rejected",
				draft:      TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "   "},
				explicitIn: &TimingBuildInput{NowMs: nowMs},
				wantErrKey: text.KeyScheduleIosChooseAValidIanaTimeZone,
			},
			{
				name:       "invalid_non_slash_zone_rejected_without_shell_hint",
				draft:      TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "GMT+8"},
				explicitIn: &TimingBuildInput{NowMs: nowMs},
				wantErrKey: text.KeyScheduleIosChooseAValidIanaTimeZone,
			},
			{
				name:       "non_utc_once_without_shell_at_ms_errors_cleanly",
				draft:      TimingDraft{Kind: TimingOnce, Date: "2026-10-10", Time: "08:00", Zone: "America/New_York"},
				explicitIn: &TimingBuildInput{NowMs: nowMs, ZoneValid: boolPtr(true)},
				wantErrKey: text.KeyScheduleChooseAValidDateAndTime,
			},
			{
				name:       "non_utc_end_date_without_shell_until_ms_errors_cleanly",
				draft:      TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "America/New_York", End: EndDate, UntilDate: "2026-10-10"},
				explicitIn: &TimingBuildInput{NowMs: nowMs, ZoneValid: boolPtr(true)},
				wantErrKey: text.KeyScheduleChooseAValidDateAndTime,
			},
			{
				name:       "utc_once_resolves_without_shell_at_ms",
				draft:      TimingDraft{Kind: TimingOnce, Date: "2026-10-10", Time: "08:00", Zone: "UTC"},
				explicitIn: &TimingBuildInput{NowMs: nowMs},
				wantAt:     "2026-10-10T08:00:00Z",
			},
			{
				name:        "utc_end_date_resolves_without_shell_until_ms",
				draft:       TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "Etc/GMT", End: EndDate, UntilDate: "2026-10-10"},
				explicitIn:  &TimingBuildInput{NowMs: nowMs},
				wantUntil:   "2026-10-10T23:59:59Z",
				wantZoneOut: "Etc/GMT",
			},
			{
				name:       "past_at_ms_rejected",
				draft:      TimingDraft{Kind: TimingOnce, Date: "2025-12-31", Time: "23:00", Zone: "America/New_York"},
				explicitIn: &TimingBuildInput{NowMs: nowMs, ZoneValid: boolPtr(true), AtMs: int64Ptr(nowMs - 3600_000)},
				wantErrKey: text.KeyScheduleSelectAFutureTime,
			},
			{
				name:       "past_until_ms_rejected",
				draft:      TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "America/New_York", End: EndDate, UntilDate: "2025-12-31"},
				explicitIn: &TimingBuildInput{NowMs: nowMs, ZoneValid: boolPtr(true), UntilMs: int64Ptr(nowMs - 1000)},
				wantErrKey: text.KeyScheduleAndroidTheEndDateIsInThePast,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var in TimingBuildInput
				if tc.explicitIn != nil {
					in = *tc.explicitIn
				} else if tc.useOracle {
					in.NowMs = nowMs
					if tc.draft.Kind == TimingOnce {
						zv, ms, gap := testOracleResolveWall(t, tc.draft.Date, tc.draft.Time, 0, tc.draft.Zone)
						in.ZoneValid = &zv
						in.AtMs = ms
						in.AtDSTGap = gap
					} else if tc.draft.End == EndDate {
						defTime, defSec := tc.draft.DefaultUntilWall()
						zv, ms, gap := testOracleResolveWall(t, tc.draft.UntilDate, defTime, int(defSec), tc.draft.Zone)
						in.ZoneValid = &zv
						in.UntilMs = ms
						in.UntilDSTGap = gap
					} else {
						zv, _, _ := testOracleResolveWall(t, "2026-10-10", "08:00", 0, tc.draft.Zone)
						in.ZoneValid = &zv
					}
				}
				tr, errTxt := tc.draft.BuildTrigger(in)
				if tc.wantErrKey != "" {
					if errTxt == nil || errTxt.GetKey() != tc.wantErrKey {
						t.Fatalf("BuildTrigger = (%+v, %+v), want err %q", tr, errTxt, tc.wantErrKey)
					}
					return
				}
				if errTxt != nil {
					t.Fatalf("unexpected error: %+v", errTxt)
				}
				if tc.wantAt != "" && tr.At != tc.wantAt {
					t.Fatalf("At = %q, want %q", tr.At, tc.wantAt)
				}
				if tc.wantUntil != "" && tr.Until != tc.wantUntil {
					t.Fatalf("Until = %q, want %q", tr.Until, tc.wantUntil)
				}
				if tc.wantZoneOut != "" && tr.Timezone != tc.wantZoneOut {
					t.Fatalf("Timezone = %q, want %q", tr.Timezone, tc.wantZoneOut)
				}
			})
		}
	})

	t.Run("InZone_preserves_cutoff_instant_across_zones", func(t *testing.T) {
		// Shell resolves old zone's default UntilDate (2026-10-10 23:59:59 America/Los_Angeles)
		// to 2026-10-11T06:59:59Z and formats it in Asia/Tokyo -> 2026-10-11.
		_, laMs, gap := testOracleResolveWall(t, "2026-10-10", "23:59", 59, "America/Los_Angeles")
		if laMs == nil || gap {
			t.Fatalf("expected LA cutoff resolved")
		}
		tokyoDate := testOracleFormatDate(t, *laMs, "Asia/Tokyo")
		d := TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "America/Los_Angeles", End: EndDate, UntilDate: "2026-10-10"}
		moved := d.InZone("Asia/Tokyo", tokyoDate, *laMs, b)
		if moved.UntilMs != *laMs || moved.UntilDate != "2026-10-11" || moved.Zone != "Asia/Tokyo" {
			t.Fatalf("InZone moved = (Zone=%q, UntilMs=%d, UntilDate=%q), want (Asia/Tokyo, %d, 2026-10-11)", moved.Zone, moved.UntilMs, moved.UntilDate, *laMs)
		}

		// Moving from a non-UTC zone to UTC computes UTC date natively even if shell omits resolvedUntilDate.
		toUTC := moved.InZone("UTC", "", 0, b)
		if toUTC.UntilMs != *laMs || toUTC.UntilDate != "2026-10-11" {
			t.Fatalf("InZone to UTC = (UntilMs=%d, UntilDate=%q), want (%d, 2026-10-11)", toUTC.UntilMs, toUTC.UntilDate, *laMs)
		}

		// Moving from UTC with UntilMs=0 captures UTC 23:59:59 before switching.
		utcDraft := TimingDraft{Kind: TimingDaily, Time: "08:00", Zone: "UTC", End: EndDate, UntilDate: "2026-10-10"}
		nyDate := testOracleFormatDate(t, time.Date(2026, 10, 10, 23, 59, 59, 0, time.UTC).UnixMilli(), "America/New_York")
		movedNY := utcDraft.InZone("America/New_York", nyDate, 0, b)
		wantUTCMs := time.Date(2026, 10, 10, 23, 59, 59, 0, time.UTC).UnixMilli()
		if movedNY.UntilMs != wantUTCMs || movedNY.UntilDate != "2026-10-10" {
			t.Fatalf("InZone UTC->NY = (UntilMs=%d, UntilDate=%q), want (%d, 2026-10-10)", movedNY.UntilMs, movedNY.UntilDate, wantUTCMs)
		}
	})

	t.Run("Editing_cross_DST_once_and_cross_zone_until_defers_civil_formatting_and_preserves_at", func(t *testing.T) {
		// Device in America/Los_Angeles during winter PST (-480), editing a summer PDT one-shot task.
		winterNowMs := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC).UnixMilli()
		pstBounds := CalendarBounds{
			Cal:           lists.Calendar{NowMs: winterNowMs, UTCOffsetMinutes: -480, NowYear: 2026},
			LocalTimezone: "America/Los_Angeles",
		}
		summerAt := "2027-07-01T16:00:00Z" // 09:00 PDT (-07:00), NOT 08:00 PST (-08:00)
		summerAtMs := ParseRFC3339Ms(summerAt)
		onceDraft := TimingDraftFromTrigger(Trigger{Type: "at", At: summerAt}, winterNowMs, "America/Los_Angeles", pstBounds)
		if onceDraft.AtMs != summerAtMs || onceDraft.Zone != "America/Los_Angeles" {
			t.Fatalf("onceDraft = (AtMs=%d, Zone=%q), want (%d, America/Los_Angeles)", onceDraft.AtMs, onceDraft.Zone, summerAtMs)
		}
		if onceDraft.Date != "" || onceDraft.Time != "" {
			t.Fatalf("non-UTC onceDraft must defer civil formatting to shell, got Date=%q Time=%q", onceDraft.Date, onceDraft.Time)
		}
		// Double-safety: untouched date/time/zone preserves original tr.At even if caller omits or shifts AtMs.
		wrongShiftedMs := summerAtMs - 3600_000
		tr, errTxt := onceDraft.BuildTrigger(TimingBuildInput{NowMs: winterNowMs, ZoneValid: boolPtr(true), AtMs: &wrongShiftedMs})
		if errTxt != nil || tr.Type != "at" || tr.At != summerAt {
			t.Fatalf("untouched cross-DST BuildTrigger = (%+v, %+v), want At=%q", tr, errTxt, summerAt)
		}

		// Device in Asia/Shanghai (+480), editing a calendar task in America/Los_Angeles with until=2027-10-11T06:59:59Z (2027-10-10 in LA).
		shanghaiBounds := CalendarBounds{
			Cal:           lists.Calendar{NowMs: winterNowMs, UTCOffsetMinutes: 480, NowYear: 2026},
			LocalTimezone: "Asia/Shanghai",
		}
		laUntil := "2027-10-11T06:59:59Z"
		laUntilMs := ParseRFC3339Ms(laUntil)
		calDraft := TimingDraftFromTrigger(
			Trigger{Type: "calendar", Time: "08:00", Timezone: "America/Los_Angeles", Until: laUntil},
			winterNowMs, "Asia/Shanghai", shanghaiBounds,
		)
		if calDraft.UntilMs != laUntilMs {
			t.Fatalf("calDraft.UntilMs = %d, want %d", calDraft.UntilMs, laUntilMs)
		}
		if calDraft.UntilDate != "" {
			t.Fatalf("non-UTC calDraft must not compute UntilDate from local offset, got %q", calDraft.UntilDate)
		}

		// UTC triggers still format Date/Time/UntilDate directly in core.
		utcOnce := TimingDraftFromTrigger(Trigger{Type: "at", At: summerAt}, winterNowMs, "UTC", pstBounds)
		if utcOnce.Date != "2027-07-01" || utcOnce.Time != "16:00" || utcOnce.AtMs != summerAtMs {
			t.Fatalf("utcOnce = (%q, %q, %d), want (2027-07-01, 16:00, %d)", utcOnce.Date, utcOnce.Time, utcOnce.AtMs, summerAtMs)
		}
		utcCal := TimingDraftFromTrigger(Trigger{Type: "calendar", Time: "08:00", Timezone: "UTC", Until: laUntil}, winterNowMs, "Asia/Shanghai", shanghaiBounds)
		if utcCal.UntilDate != "2027-10-11" || utcCal.UntilMs != laUntilMs {
			t.Fatalf("utcCal = (%q, %d), want (2027-10-11, %d)", utcCal.UntilDate, utcCal.UntilMs, laUntilMs)
		}
	})
	t.Run("DefaultUntilWall_returns_cutoff_only_for_recurrence_end_date", func(t *testing.T) {
		cases := []struct {
			name     string
			draft    TimingDraft
			wantTime string
			wantSec  int32
		}{
			{"daily_end_date", TimingDraft{Kind: TimingDaily, End: EndDate, UntilDate: "2027-03-14"}, "23:59", 59},
			{"weekly_end_date", TimingDraft{Kind: TimingWeekly, End: EndDate, UntilDate: "2027-11-07"}, "23:59", 59},
			{"interval_end_date", TimingDraft{Kind: TimingInterval, End: EndDate, UntilDate: "2026-04-04"}, "23:59", 59},
			{"daily_never", TimingDraft{Kind: TimingDaily, End: EndNever, UntilDate: "2027-03-14"}, "", 0},
			{"daily_count", TimingDraft{Kind: TimingDaily, End: EndCount, UntilDate: "2027-03-14"}, "", 0},
			{"once_ignores_end_date", TimingDraft{Kind: TimingOnce, End: EndDate, UntilDate: "2027-03-14"}, "", 0},
		}
		for _, tc := range cases {
			gotTime, gotSec := tc.draft.DefaultUntilWall()
			if gotTime != tc.wantTime || gotSec != tc.wantSec {
				t.Errorf("%s: DefaultUntilWall() = (%q, %d), want (%q, %d)", tc.name, gotTime, gotSec, tc.wantTime, tc.wantSec)
			}
		}
	})
}

func TestTimingDraftEqualDraftIgnoresHiddenFields(t *testing.T) {
	base := TimingDraft{
		Kind:          TimingDaily,
		Date:          "2026-10-01",
		Time:          "09:00",
		Zone:          "Asia/Shanghai",
		Workdays:      false,
		Weekdays:      []int{1, 3},
		Interval:      "2",
		Unit:          UnitHours,
		End:           EndNever,
		Count:         "5",
		UntilDate:     "2026-12-01",
		JitterMinutes: 15,
	}

	cases := []struct {
		name      string
		setup     func(a, b *TimingDraft)
		wantEqual bool
	}{
		{
			name: "daily_ignores_hidden_weekdays_interval_date_count_until",
			setup: func(a, b *TimingDraft) {
				b.Weekdays = []int{2, 4, 5}
				b.Interval = "9"
				b.Unit = UnitDays
				b.Date = "2027-01-01"
				b.Count = "99"
				b.UntilDate = "2027-06-01"
			},
			wantEqual: true,
		},
		{
			name: "daily_detects_active_workdays_or_time_change",
			setup: func(a, b *TimingDraft) {
				b.Workdays = true
			},
			wantEqual: false,
		},
		{
			name: "weekly_ignores_hidden_workdays_interval_date_until_when_end_count",
			setup: func(a, b *TimingDraft) {
				a.Kind, b.Kind = TimingWeekly, TimingWeekly
				a.End, b.End = EndCount, EndCount
				b.Workdays = true
				b.Interval = "12"
				b.Date = "2027-02-02"
				b.UntilDate = "2027-09-09"
			},
			wantEqual: true,
		},
		{
			name: "weekly_detects_active_weekdays_and_count",
			setup: func(a, b *TimingDraft) {
				a.Kind, b.Kind = TimingWeekly, TimingWeekly
				a.End, b.End = EndCount, EndCount
				b.Weekdays = []int{1, 5}
			},
			wantEqual: false,
		},
		{
			name: "interval_never_ignores_hidden_zone_weekdays_time_jitter_count",
			setup: func(a, b *TimingDraft) {
				a.Kind, b.Kind = TimingInterval, TimingInterval
				a.End, b.End = EndNever, EndNever
				b.Zone = "America/Los_Angeles"
				b.Weekdays = []int{6}
				b.Workdays = true
				b.Time = "23:59"
				b.JitterMinutes = 60
				b.Count = "42"
				b.UntilDate = "2028-01-01"
			},
			wantEqual: true,
		},
		{
			name: "interval_end_date_detects_zone_change",
			setup: func(a, b *TimingDraft) {
				a.Kind, b.Kind = TimingInterval, TimingInterval
				a.End, b.End = EndDate, EndDate
				b.Zone = "UTC"
			},
			wantEqual: false,
		},
		{
			name: "once_ignores_hidden_recurrence_and_jitter_fields",
			setup: func(a, b *TimingDraft) {
				a.Kind, b.Kind = TimingOnce, TimingOnce
				b.Weekdays = []int{7}
				b.Workdays = true
				b.Interval = "10"
				b.End = EndCount
				b.Count = "3"
				b.UntilDate = "2028-01-01"
				b.JitterMinutes = 30
			},
			wantEqual: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, b := base.Clone(), base.Clone()
			tc.setup(&a, &b)
			if got := a.EqualDraft(b); got != tc.wantEqual {
				t.Fatalf("EqualDraft() = %v, want %v (a=%+v b=%+v)", got, tc.wantEqual, a, b)
			}
		})
	}
}

func TestSeenTrackerSetVisibleSessionDeterministicOrder(t *testing.T) {
	newTracker := func() *SeenTracker {
		tr := NewSeenTracker()
		for _, mid := range []string{"m-c", "m-a", "m-b"} {
			tr.LoadSeen(mid, nil, true)
			tr.Observe(mid, []*Task{{
				ID:     "t-" + mid,
				Status: "active",
				Runs: []Run{{
					ID:              "r-" + mid,
					Notified:        true,
					SessionID:       "sess-1",
					NotificationSeq: 7,
				}},
			}}, true)
		}
		return tr
	}

	wantMachines := []string{"m-a", "m-b", "m-c"}
	for iter := 0; iter < 10; iter++ {
		tr := newTracker()
		out := tr.SetVisibleSession("sess-1")
		if !slices.Equal(out.SaveMachines, wantMachines) {
			t.Fatalf("iter %d SetVisibleSession SaveMachines=%v, want %v", iter, out.SaveMachines, wantMachines)
		}
		gotDismiss := make([]string, len(out.Dismiss))
		for i, d := range out.Dismiss {
			gotDismiss[i] = d.MachineID
		}
		if !slices.Equal(gotDismiss, wantMachines) {
			t.Fatalf("iter %d SetVisibleSession Dismiss=%v, want %v", iter, gotDismiss, wantMachines)
		}

		tr2 := newTracker()
		tr2.SetVisibleSessionPaused(true)
		tr2.SetVisibleSession("sess-1")
		out2 := tr2.SetVisibleSessionPaused(false)
		if !slices.Equal(out2.SaveMachines, wantMachines) {
			t.Fatalf("iter %d SetVisibleSessionPaused SaveMachines=%v, want %v", iter, out2.SaveMachines, wantMachines)
		}
	}
}
