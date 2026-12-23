package screens

import (
	"strings"
	"testing"
	"time"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// flatText names what a Text says without the catalog: message keys with their
// arguments, timestamps by style.
func flatText(tx *corev1.Text) string {
	if tx == nil {
		return ""
	}
	if len(tx.Join) > 0 {
		var parts []string
		for _, p := range tx.Join {
			parts = append(parts, flatText(p))
		}
		return strings.Join(parts, tx.SeparatorLiteral)
	}
	if ts := tx.GetTimestamp(); ts != nil {
		return strings.TrimPrefix(ts.Style.String(), "TIMESTAMP_STYLE_")
	}
	if tx.Key == "" {
		return tx.Literal
	}
	out := strings.TrimPrefix(tx.Key, "schedule.")
	for _, a := range tx.Args {
		switch v := a.Value.(type) {
		case *corev1.TextArg_TextValue:
			out += "|" + flatText(v.TextValue)
		case *corev1.TextArg_StrValue:
			out += "|" + v.StrValue
		case *corev1.TextArg_TimestampValue:
			out += "|" + strings.TrimPrefix(v.TimestampValue.Style.String(), "TIMESTAMP_STYLE_")
		}
	}
	return out
}

func scheduleListState(t *testing.T, tasks string) *State {
	t.Helper()
	list, err := schedule.DecodeTaskList([]byte(`{"tasks":[` + tasks + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	today := time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC).UnixMilli() // a Wednesday
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: today + 12*3600_000, TodayStartMs: today, NowYear: 2026}
	st.World.MachinesListed = true
	st.World.Machines = []*lists.Machine{{ID: "m1", Online: true, Meta: &v1.MachineMeta{Hostname: "dev-box", Capabilities: &v1.MachineCapabilities{ScheduledTasks: true}}}}
	st.World.Sessions = []*lists.Session{
		{ID: "s-run", MachineID: "m1", Info: &v1.Session{Id: "s-run", Title: "Digest", Preview: "Reading the feed", TaskOwned: true, ScheduledTaskId: "run"}},
		{ID: "s-chat", MachineID: "m1", Info: &v1.Session{Id: "s-chat", Title: "Release notes"}},
		{ID: "s-ask", MachineID: "m1", Info: &v1.Session{Id: "s-ask", Status: v1.SessionStatus_SESSION_STATUS_BLOCKED, TaskOwned: true, ScheduledTaskId: "ask"}},
	}
	ss := ensureScheduleState(st)
	ss.Machines["m1"] = &ScheduleMachineSnapshot{Tasks: list, HasFetchedOnce: true, Live: true}
	ss.Seen.LoadSeen("m1", nil, true)
	return st
}

func TestScheduleListRows(t *testing.T) {
	const daily = `"revision":1,"source":"local","created_at":"2026-10-01T00:00:00Z","updated_at":"2026-10-01T00:00:00Z"`
	const spec = `"message":"M","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/w/app","agent":"claude"}`
	const intoChat = `"message":"M","trigger":{"type":"at","at":"2026-10-14T23:00:00Z"},"target":{"type":"resume_session","session":"s-chat"}`
	run := func(id, status, rest string) string {
		return `{"id":"` + id + `","scheduled_at":"2026-10-14T08:00:00Z","started_at":"2026-10-14T08:00:00Z","status":"` + status + `"` + rest + `}`
	}
	st := scheduleListState(t, strings.Join([]string{
		`{"id":"paused",` + daily + `,"status":"paused","reason":"user_paused","next_run_at":"2026-10-14T13:00:00Z","spec":{"title":"P",` + spec + `}}`,
		`{"id":"sat",` + daily + `,"status":"scheduled","next_run_at":"2026-10-17T08:30:00Z","spec":{"title":"S",` + spec + `},"runs":[` + run("s1", "failed", `,"ended_at":"2026-10-14T08:20:00Z","reason":"background_timeout"`) + `]}`,
		`{"id":"tonight",` + daily + `,"status":"scheduled","next_run_at":"2026-10-14T23:00:00Z","spec":{"title":"T",` + intoChat + `}}`,
		`{"id":"far",` + daily + `,"status":"scheduled","next_run_at":"2026-10-21T08:30:00Z","spec":{"title":"F",` + spec + `}}`,
		`{"id":"run",` + daily + `,"status":"scheduled","next_run_at":"2026-10-14T18:00:00Z","spec":{"title":"R",` + spec + `},"active_run":` + run("a1", "running", `,"session_id":"s-run","after_seq":4`) + `}`,
		`{"id":"queued",` + daily + `,"status":"scheduled","spec":{"title":"Q",` + intoChat + `},"active_run":{"id":"a2","session_id":"s-chat","scheduled_at":"2026-10-14T07:00:00Z","status":"queued"}}`,
		`{"id":"ask",` + daily + `,"status":"scheduled","spec":{"title":"A",` + spec + `},"active_run":{"id":"a4","session_id":"s-ask","target_type":"new_session","scheduled_at":"2026-10-14T06:00:00Z","status":"queued"}}`,
		`{"id":"new",` + daily + `,"status":"scheduled","next_run_at":"2026-10-15T08:00:00Z","spec":{"title":"N",` + spec + `},"active_run":` + run("a3", "running", "") + `,"runs":[` + run("n1", "completed", `,"notified":true,"ended_at":"2026-10-14T08:05:00Z","final_summary":"All good"`) + `]}`,
		`{"id":"stopped",` + daily + `,"status":"paused","reason":"execution_failed","spec":{"title":"X",` + spec + `},"runs":[` + run("x1", "failed", `,"ended_at":"2026-10-13T08:05:00Z"`) + `]}`,
		`{"id":"over",` + daily + `,"status":"completed","spec":{"title":"O",` + intoChat + `}}`,
	}, ","))

	vm := BuildSchedules(st, 0)
	var got []string
	for _, group := range [][]*corev1.ScheduleTaskItemView{vm.Attention, vm.Running, vm.Fresh, vm.Upcoming} {
		for _, it := range group {
			got = append(got, strings.Join([]string{it.TaskId, flatText(it.TimeText), flatText(it.Lead), flatText(it.Preview), flatText(it.Metadata)}, " / "))
		}
	}
	want := []string{
		"stopped / time.yesterday / stopped / execution_failed / ",
		"run / started_at|TIME /  / Reading the feed / ",
		"queued /  /  / waiting_for_the_current_turn_to_end / ",
		"ask /  /  / list_state.popup / ",
		"new / TIME /  / All good / running",
		"tonight / time.day_clock|time.today|TIME /  / sends_to_conversation|Release notes / ",
		"sat / time.day_clock|WEEKDAY|TIME / last_run_unfinished / background_timeout_compact / ",
		"far / MONTH_DAY_TIME /  / opens_new_conversation / ",
		"paused / queue.paused /  / opens_new_conversation / ",
	}
	if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
		t.Fatalf("rows:\n%s\nwant:\n%s", g, w)
	}
	if len(vm.EndedGroups) != 1 || len(vm.EndedGroups[0].Items) != 1 || vm.EndedGroups[0].Items[0].TaskId != "over" {
		t.Fatalf("ended groups = %+v", vm.EndedGroups)
	}
	if vm.Attention[0].Paused || !vm.Upcoming[3].Paused {
		t.Fatal("only a paused task under what is next is drawn muted")
	}
	if vm.Upcoming[0].Repeats || !vm.Upcoming[1].Repeats {
		t.Fatal("a task that runs once must not look like a repeating one")
	}
	if r := vm.Running[0].ActiveRun; !r.CanOpenSession || r.SessionId != "s-run" || r.RunId != "a1" || r.FirstSeq != 5 {
		t.Fatalf("running row opens %+v", r)
	}
	// The settings of a task whose run has its own conversation are reached from there.
	if strip := BuildScheduleSessionStrip(st, "s-run"); !strip.Visible || len(strip.Tasks) != 1 || strip.Tasks[0].TaskId != "run" {
		t.Fatalf("strip of a run's own conversation: %+v", strip)
	}
}

func TestScheduleTilesOrderSpanPurePreviewAndSubtitles(t *testing.T) {
	const daily = `"revision":1,"source":"local","created_at":"2026-10-01T00:00:00Z","updated_at":"2026-10-01T00:00:00Z"`
	const claudeSpec = `"message":"M","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/w/app","agent":"claude"}`
	const agySpec = `"message":"M","trigger":{"type":"calendar","time":"02:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/w/app","agent":"agy"}`
	const intoChat = `"message":"M","trigger":{"type":"at","at":"2026-10-14T23:00:00Z"},"target":{"type":"resume_session","session":"s-chat"}`
	run := func(id, status, rest string) string {
		return `{"id":"` + id + `","scheduled_at":"2026-10-14T08:00:00Z","started_at":"2026-10-14T08:00:00Z","status":"` + status + `"` + rest + `}`
	}
	st := scheduleListState(t, strings.Join([]string{
		`{"id":"paused",` + daily + `,"status":"paused","reason":"user_paused","next_run_at":"2026-10-14T13:00:00Z","spec":{"title":"P",` + claudeSpec + `}}`,
		`{"id":"tonight",` + daily + `,"status":"scheduled","next_run_at":"2026-10-14T23:00:00Z","spec":{"title":"T",` + intoChat + `}}`,
		`{"id":"sat",` + daily + `,"status":"scheduled","next_run_at":"2026-10-17T08:30:00Z","spec":{"title":"S",` + agySpec + `},"runs":[` + run("s1", "failed", `,"ended_at":"2026-10-14T08:20:00Z","reason":"background_timeout"`) + `]}`,
		`{"id":"far",` + daily + `,"status":"scheduled","next_run_at":"2026-10-21T08:30:00Z","spec":{"title":"F",` + claudeSpec + `}}`,
		`{"id":"run",` + daily + `,"status":"scheduled","next_run_at":"2026-10-14T18:00:00Z","spec":{"title":"R",` + claudeSpec + `},"active_run":` + run("a1", "running", `,"session_id":"s-run","after_seq":4`) + `}`,
		`{"id":"new",` + daily + `,"status":"scheduled","next_run_at":"2026-10-15T08:00:00Z","spec":{"title":"N",` + claudeSpec + `},"runs":[` + run("n1", "completed", `,"notified":true,"ended_at":"2026-10-14T08:05:00Z","final_summary":"All good"`) + `]}`,
		`{"id":"stopped",` + daily + `,"status":"paused","reason":"agent_schedule_permissions_changed","spec":{"title":"X",` + claudeSpec + `},"runs":[` + run("x1", "failed", `,"ended_at":"2026-10-13T08:05:00Z"`) + `]}`,
		`{"id":"ended-today",` + daily + `,"status":"completed","spec":{"title":"ET",` + intoChat + `},"runs":[` + run("e1", "completed", `,"ended_at":"2026-10-14T09:15:00Z"`) + `]}`,
		`{"id":"ended-oct",` + daily + `,"status":"completed","spec":{"title":"EO",` + intoChat + `},"runs":[` + run("e2", "completed", `,"ended_at":"2026-10-02T09:15:00Z"`) + `]}`,
	}, ","))
	// Mark s-run's preview as TOOL_RUNNING: the running tile must strip "Running " and keep only the command/content.
	st.World.Connection = lists.ConnConnected
	st.World.Sessions[0].Info.Preview = "go test ./internal/billing/..."
	st.World.Sessions[0].Info.PreviewKind = v1.SessionPreviewKind_SESSION_PREVIEW_KIND_TOOL_RUNNING
	st.World.Sessions[1].Info.Agent = v1.Agent_AGENT_CODEX

	vm := BuildSchedules(st, 0)
	if vm.NewSchedulePrimary {
		t.Fatal("expected NewSchedulePrimary=false when active tiles exist")
	}
	if sub := flatText(vm.Subtitle); sub != "status_stopped_and_new" {
		t.Fatalf("subtitle = %q, want status_stopped_and_new", sub)
	}

	var gotTiles []string
	for _, tv := range vm.Tiles {
		span := strings.TrimPrefix(tv.Span.String(), "SCHEDULE_TILE_SPAN_")
		kind := strings.TrimPrefix(tv.Kind.String(), "SCHEDULE_TILE_KIND_")
		cli := strings.TrimPrefix(tv.Cli.String(), "AGENT_")
		gotTiles = append(gotTiles, strings.Join([]string{
			tv.TaskId,
			span,
			kind,
			cli,
			flatText(tv.StatusText),
			flatText(tv.TimeText),
			flatText(tv.BodyText),
		}, " / "))
	}
	// All FULL tiles (including upcoming LAST_UNFINISHED "sat") precede HALF tiles so a 2-column grid never leaves a half-row hole.
	wantTiles := []string{
		"stopped / FULL / STOPPED / CLAUDE / stopped / time.yesterday / task_creation_permissions_changed",
		"run / FULL / RUNNING / CLAUDE / go test ./internal/billing/... / started_at|TIME / ",
		"new / FULL / NEW_RESULT / CLAUDE / has_new_result / TIME / All good",
		"sat / FULL / LAST_UNFINISHED / ANTIGRAVITY / time.day_clock|WEEKDAY|TIME / last_run_unfinished / background_timeout_compact",
		"tonight / HALF / UPCOMING / CODEX / time.day_clock|time.today|TIME /  / ",
		"far / HALF / UPCOMING / CLAUDE / MONTH_DAY_TIME /  / ",
		"paused / HALF / UPCOMING / CLAUDE / queue.paused /  / ",
	}
	if g, w := strings.Join(gotTiles, "\n"), strings.Join(wantTiles, "\n"); g != w {
		t.Fatalf("tiles:\n%s\nwant:\n%s", g, w)
	}
	if !vm.Tiles[2].ShowUnreadDot || vm.Tiles[0].ShowUnreadDot {
		t.Fatal("only NEW_RESULT tile carries ShowUnreadDot on row 1")
	}
	if flatText(vm.Tiles[0].A11YLabel) == "" || !strings.HasPrefix(vm.Tiles[0].A11YLabel.Key, "home.tile_a11y_waiting") {
		t.Fatalf("stopped tile a11y should use waiting template, got %+v", vm.Tiles[0].A11YLabel)
	}
	if vm.Attention[0].Cli != v1.Agent_AGENT_CLAUDE {
		t.Fatalf("wide sidebar ScheduleTaskItemView.Cli = %v, want AGENT_CLAUDE", vm.Attention[0].Cli)
	}

	// Date-grouped ended tasks: Today uses clock time, older same-year month uses MONTH_DAY.
	if len(vm.EndedGroups) != 2 {
		t.Fatalf("ended_groups count = %d, want 2: %+v", len(vm.EndedGroups), vm.EndedGroups)
	}
	if g0 := vm.EndedGroups[0]; flatText(g0.Label) != "time.today" || len(g0.Items) != 1 || flatText(g0.Items[0].TimeText) != "TIME" {
		t.Fatalf("ended_groups[0] = %+v (label=%q)", g0, flatText(g0.Label))
	}
	if g1 := vm.EndedGroups[1]; flatText(g1.Label) != "time.month_group" || len(g1.Items) != 1 || flatText(g1.Items[0].TimeText) != "MONTH_DAY" {
		t.Fatalf("ended_groups[1] = %+v (label=%q)", g1, flatText(g1.Label))
	}

	// Detail ViewModel exposes Repeats, Stopped, StoppedLead, DetailSubtitleRest, Cli, and earlier runs without "read" text.
	detail := BuildScheduleDetail(st, "m1", "stopped", 0)
	if !detail.Repeats || !detail.Stopped || flatText(detail.StoppedLead) != "stopped" || flatText(detail.DetailSubtitleRest) != "daily_at|08:00 · dev-box" || detail.Cli != v1.Agent_AGENT_CLAUDE {
		t.Fatalf("stopped detail header fields: repeats=%v stopped=%v lead=%q rest=%q cli=%v",
			detail.Repeats, detail.Stopped, flatText(detail.StoppedLead), flatText(detail.DetailSubtitleRest), detail.Cli)
	}

	// Subtitle ladder & empty state primary button (empty connected schedules omit duplicate subtitle).
	emptySt := scheduleListState(t, "")
	emptySt.World.Connection = lists.ConnConnected
	emptyVM := BuildSchedules(emptySt, 0)
	if !emptyVM.NewSchedulePrimary || emptyVM.Subtitle != nil {
		t.Fatalf("empty schedules: primary=%v subtitle=%v", emptyVM.NewSchedulePrimary, emptyVM.Subtitle)
	}

	nextOnlySt := scheduleListState(t, `{"id":"far",`+daily+`,"status":"scheduled","next_run_at":"2026-10-15T09:00:00Z","spec":{"title":"F",`+claudeSpec+`}}`)
	nextOnlySt.World.Connection = lists.ConnConnected
	nextOnlyVM := BuildSchedules(nextOnlySt, 0)
	if flatText(nextOnlyVM.Subtitle) != "status_next_at|time.day_clock|time.tomorrow|TIME" {
		t.Fatalf("next-only subtitle = %q", flatText(nextOnlyVM.Subtitle))
	}

	// Disconnected schedules reuse connection status phrasing and drop primary highlight.
	nextOnlySt.World.Connection = lists.ConnReconnecting
	nextOnlySt.World.LiveLoaded = true
	discVM := BuildSchedules(nextOnlySt, 0)
	if discVM.NewSchedulePrimary || flatText(discVM.Subtitle) != "connection.reconnecting_previous" || !discVM.SubtitleIsConnecting {
		t.Fatalf("reconnecting schedules: primary=%v subtitle=%q connecting=%v",
			discVM.NewSchedulePrimary, flatText(discVM.Subtitle), discVM.SubtitleIsConnecting)
	}
	emptySt.World.Connection = lists.ConnReconnecting
	emptySt.World.LiveLoaded = true
	discEmptyVM := BuildSchedules(emptySt, 0)
	if discEmptyVM.NewSchedulePrimary || flatText(discEmptyVM.Subtitle) != "connection.reconnecting" || !discEmptyVM.SubtitleIsConnecting {
		t.Fatalf("reconnecting empty schedules: primary=%v subtitle=%q connecting=%v",
			discEmptyVM.NewSchedulePrimary, flatText(discEmptyVM.Subtitle), discEmptyVM.SubtitleIsConnecting)
	}
}
