package screens

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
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

	st.World.Connection = lists.ConnConnected
	vm := BuildSchedules(st, 0)
	var got []string
	for _, group := range [][]*corev1.ScheduleTaskItemView{vm.Attention, vm.Running, vm.Fresh, vm.Upcoming} {
		for _, it := range group {
			got = append(got, strings.Join([]string{it.TaskId, flatText(it.TimeText), flatText(it.Lead), flatText(it.Preview), flatText(it.Metadata)}, " / "))
		}
	}
	want := []string{
		"stopped / time.yesterday / stopped / execution_failed / ",
		"ask /  /  / list_state.popup / ",
		"run / started_at|TIME /  / Reading the feed / ",
		"queued /  /  / waiting_for_the_current_turn_to_end / ",
		"new / running /  / All good / running",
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
	if r := vm.Running[0].ActiveRun; !r.CanOpenSession || r.SessionId != "s-run" || r.RunId != "a1" || r.FirstSeq != 5 || r.Waiting {
		t.Fatalf("running row opens %+v", r)
	}
	// A run that waits for the user is their turn, not a task at work: in the rows, the tiles and the line at the top.
	if ask := vm.Attention[1]; ask.Group != corev1.ScheduleDisplayGroup_SCHEDULE_DISPLAY_GROUP_ATTENTION ||
		!ask.ActiveRun.Waiting || !ask.ActiveRun.CanOpenSession || flatText(ask.ActiveRun.StatusText) != "list_state.popup" {
		t.Fatalf("row of a waiting run: %+v", ask)
	}
	if tile := vm.Tiles[1]; tile.TaskId != "ask" || tile.Kind != corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_STOPPED || !tile.ActiveRun.CanOpenSession {
		t.Fatalf("tile of a waiting run: %+v", tile)
	}
	if got := flatText(vm.Subtitle); got != "home.status_waiting_and_running" {
		t.Fatalf("subtitle = %q", got)
	}
	// The note that a run was asked for goes once that run shows.
	st.Schedules.Mutations["op:m1/run"] = &ScheduleMutationState{NoticeText: text.Msg(text.KeyScheduleRequestedARunNowTheAutomaticScheduleIsUnchanged)}
	if d := BuildScheduleDetail(st, "m1", "run", 0); !d.ActiveRun.HasActive || d.Mutation.Notice != nil {
		t.Fatalf("detail of a started run: %+v, notice %v", d.ActiveRun, d.Mutation.Notice)
	}
	// Past runs are only 更早 next to something newer.
	if a, b := flatText(BuildScheduleDetail(st, "m1", "run", 0).EarlierTitle), flatText(BuildScheduleDetail(st, "m1", "sat", 0).EarlierTitle); a != "earlier" || b != "run_history" {
		t.Fatalf("titles over past runs = %q, %q", a, b)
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
	if g1 := vm.EndedGroups[1]; flatText(g1.Label) != "time.month_group|oct" || len(g1.Items) != 1 || flatText(g1.Items[0].TimeText) != "MONTH_DAY" {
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

func TestScheduleDisconnectedRunningAndFreshActiveRun(t *testing.T) {
	const daily = `"revision":1,"source":"local","created_at":"2026-10-01T00:00:00Z","updated_at":"2026-10-01T00:00:00Z"`
	const claudeSpec = `"message":"M","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/w/app","agent":"claude"}`
	run := func(id, status, rest string) string {
		return `{"id":"` + id + `","scheduled_at":"2026-10-14T08:00:00Z","started_at":"2026-10-14T08:00:00Z","status":"` + status + `"` + rest + `}`
	}
	st := scheduleListState(t, strings.Join([]string{
		`{"id":"stopped",` + daily + `,"status":"paused","reason":"execution_failed","spec":{"title":"X",` + claudeSpec + `},"runs":[` + run("x1", "failed", `,"ended_at":"2026-10-13T08:05:00Z"`) + `]}`,
		`{"id":"run",` + daily + `,"status":"scheduled","next_run_at":"2026-10-14T18:00:00Z","spec":{"title":"R",` + claudeSpec + `},"active_run":` + run("a1", "running", `,"session_id":"s-run","after_seq":4`) + `}`,
		`{"id":"fresh-active",` + daily + `,"status":"scheduled","next_run_at":"2026-10-15T08:00:00Z","spec":{"title":"FA",` + claudeSpec + `},"active_run":` + run("a2", "running", "") + `,"runs":[` + run("n1", "completed", `,"notified":true,"ended_at":"2026-10-14T08:05:00Z","final_summary":"Summary while running"`) + `]}`,
		`{"id":"fresh-idle",` + daily + `,"status":"scheduled","next_run_at":"2026-10-15T08:00:00Z","spec":{"title":"FI",` + claudeSpec + `},"runs":[` + run("n2", "completed", `,"notified":true,"ended_at":"2026-10-14T07:05:00Z","final_summary":"Summary idle"`) + `]}`,
		`{"id":"upcoming",` + daily + `,"status":"scheduled","next_run_at":"2026-10-21T08:30:00Z","spec":{"title":"U",` + claudeSpec + `}}`,
	}, ","))
	st.World.Connection = lists.ConnConnected

	// Online: fresh task with ActiveRun replaces top-right time_text with schedule.running on both tile and sidebar row.
	onlineVM := BuildSchedules(st, 0)
	tileByID := make(map[string]*corev1.ScheduleTileView)
	for _, tv := range onlineVM.Tiles {
		tileByID[tv.TaskId] = tv
	}
	if got := flatText(tileByID["fresh-active"].GetTimeText()); got != "running" {
		t.Fatalf("online fresh-active tile TimeText = %q, want running", got)
	}
	if got := flatText(tileByID["fresh-idle"].GetTimeText()); got != "TIME" {
		t.Fatalf("online fresh-idle tile TimeText = %q, want TIME", got)
	}
	if got := flatText(onlineVM.Fresh[0].GetTimeText()); got != "running" {
		t.Fatalf("online fresh-active row TimeText = %q, want running", got)
	}
	if got := flatText(onlineVM.Fresh[1].GetTimeText()); got != "TIME" {
		t.Fatalf("online fresh-idle row TimeText = %q, want TIME", got)
	}
	if tileByID["run"].GetKind() != corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_RUNNING || onlineVM.Running[0].GetDisconnected() {
		t.Fatalf("online running task should be RUNNING / disconnected=false, got tile=%v row.disconnected=%v",
			tileByID["run"].GetKind(), onlineVM.Running[0].GetDisconnected())
	}

	// Offline machine: running task becomes SCHEDULE_TILE_KIND_DISCONNECTED with list_state.unlinked,
	// preserves started_at|TIME and includes unlinked in A11YLabel; wide sidebar row sets Disconnected=true
	// and second-line Preview=list_state.unlinked; other groups (stopped, fresh, upcoming) do not change kind or disconnected.
	st.World.Machines[0].Online = false
	offVM := BuildSchedules(st, 0)
	offTileByID := make(map[string]*corev1.ScheduleTileView)
	for _, tv := range offVM.Tiles {
		offTileByID[tv.TaskId] = tv
	}
	runTile := offTileByID["run"]
	if runTile.GetKind() != corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_DISCONNECTED {
		t.Fatalf("offline running tile kind = %v, want SCHEDULE_TILE_KIND_DISCONNECTED", runTile.GetKind())
	}
	if got := flatText(runTile.GetStatusText()); got != "list_state.unlinked" {
		t.Fatalf("offline running tile StatusText = %q, want list_state.unlinked", got)
	}
	if got := flatText(runTile.GetTimeText()); got != "started_at|TIME" {
		t.Fatalf("offline running tile TimeText = %q, want started_at|TIME", got)
	}
	if got := flatText(runTile.GetA11YLabel()); got != "home.tile_a11y|R|list_state.unlinked · started_at|TIME · repeats" {
		t.Fatalf("offline running tile A11YLabel = %q, want home.tile_a11y|R|list_state.unlinked · started_at|TIME · repeats", got)
	}
	if len(offVM.Running) != 1 || !offVM.Running[0].GetDisconnected() ||
		flatText(offVM.Running[0].GetPreview()) != "list_state.unlinked" ||
		flatText(offVM.Running[0].GetTimeText()) != "started_at|TIME" {
		t.Fatalf("offline running sidebar row = %+v (preview=%q time=%q)",
			offVM.Running[0], flatText(offVM.Running[0].GetPreview()), flatText(offVM.Running[0].GetTimeText()))
	}

	if offTileByID["stopped"].GetKind() != corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_STOPPED || offVM.Attention[0].GetDisconnected() {
		t.Fatalf("offline stopped task must keep STOPPED and disconnected=false, got tile=%v row.disconnected=%v",
			offTileByID["stopped"].GetKind(), offVM.Attention[0].GetDisconnected())
	}
	if offTileByID["fresh-active"].GetKind() != corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_NEW_RESULT || offVM.Fresh[0].GetDisconnected() {
		t.Fatalf("offline fresh task must keep NEW_RESULT and disconnected=false, got tile=%v row.disconnected=%v",
			offTileByID["fresh-active"].GetKind(), offVM.Fresh[0].GetDisconnected())
	}
	if offTileByID["upcoming"].GetKind() != corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_UPCOMING || offVM.Upcoming[0].GetDisconnected() {
		t.Fatalf("offline upcoming task must keep UPCOMING and disconnected=false, got tile=%v row.disconnected=%v",
			offTileByID["upcoming"].GetKind(), offVM.Upcoming[0].GetDisconnected())
	}
}

// While only this client's own connection is coming up, no page says that the computer is away.
func TestSchedulesSayAComputerIsAwayOnlyOnceKnown(t *testing.T) {
	away, linked := false, false
	for _, tc := range []struct {
		name string
		set  func(st *State, m *lists.Machine)
		want bool
	}{
		{"away", func(_ *State, m *lists.Machine) { m.Online = false }, true},
		{"just started", func(st *State, m *lists.Machine) { m.Online, st.ReachabilityUnknown = false, true }, false},
		{"back in the app", func(st *State, m *lists.Machine) { m.Reachable, m.Unlinked, st.DisplayGrace = &away, &linked, true }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := scheduleListState(t, `{"id":"run","revision":1,"source":"local","created_at":"2026-10-01T00:00:00Z","updated_at":"2026-10-01T00:00:00Z",`+
				`"status":"scheduled","next_run_at":"2026-10-15T08:00:00Z","spec":{"title":"D","message":"M","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},`+
				`"target":{"type":"new_session","cwd":"/w/app","agent":"claude"}}}`)
			st.World.Connection = lists.ConnConnected
			ensureScheduleState(st).Forms["f"] = &ScheduleFormState{FormKey: "f", Mode: corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION, SessionID: "s-chat"}
			tc.set(st, st.World.Machines[0])

			for place, got := range map[string]bool{
				"list":   BuildSchedules(st, 0).OfflineNotice != nil,
				"detail": BuildScheduleDetail(st, "m1", "run", 0).ReadOnlyNotice != nil,
				"form": slices.ContainsFunc(BuildScheduleForm(st, "f").Notices, func(n *corev1.ScheduleFormNoticeView) bool {
					return n.Text.GetKey() == text.KeyScheduleTheComputerIsOfflineConnectToCreateTasks
				}),
				"strip": strings.Contains(flatText(BuildScheduleSessionStrip(st, "s-run").SummaryText), "not_connected"),
			} {
				if got != tc.want {
					t.Errorf("%s says the computer is away = %v, want %v", place, got, tc.want)
				}
			}
		})
	}
}

// That there are no tasks, or not the one asked for, is said only once the computer has told which it has: a list kept
// from an earlier run says the former, as it would show its tasks, but not that a task made since does not exist.
func TestSchedulesSayNothingIsThereOnlyOnceRead(t *testing.T) {
	for _, tc := range []struct {
		name          string
		online        bool
		connecting    bool
		snap          ScheduleMachineSnapshot
		none, missing bool
		outOfReach    string // why no list can be read, which the page says, and the page of a task while none was
	}{
		{"connecting", false, true, ScheduleMachineSnapshot{CacheRestored: true}, false, false, ""},
		{"connecting, read by an earlier run", false, true, ScheduleMachineSnapshot{CacheRestored: true, Cached: true}, true, false, ""},
		{"being read", true, false, ScheduleMachineSnapshot{Loading: true}, false, false, ""},
		{"being read again", true, false, ScheduleMachineSnapshot{Loading: true, HasFetchedOnce: true, Live: true}, true, false, ""},
		{"read", true, false, ScheduleMachineSnapshot{HasFetchedOnce: true, Live: true}, true, true, ""},
		{"computer away", false, false, ScheduleMachineSnapshot{CacheRestored: true}, true, true, ""},
		{"cut off, never read", false, false, ScheduleMachineSnapshot{CacheRestored: true}, false, false, text.KeyConnectionNoServer},
		{"cut off, read by an earlier run", false, false, ScheduleMachineSnapshot{CacheRestored: true, Cached: true}, true, true, text.KeyConnectionNoServer},
		{"connected but nothing listed, never read", false, false, ScheduleMachineSnapshot{CacheRestored: true}, false, false, text.KeyErrorsConnectionTimedOut},
		{"connected but nothing listed, read by an earlier run", false, false, ScheduleMachineSnapshot{CacheRestored: true, Cached: true}, true, true, text.KeyErrorsConnectionTimedOut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := scheduleListState(t, "")
			st.World.Connection = lists.ConnConnected
			switch tc.outOfReach {
			case text.KeyConnectionNoServer:
				st.World.Connection = lists.ConnOffline
			case text.KeyErrorsConnectionTimedOut:
				listingTimedOut(st)
			}
			st.World.Machines[0].Online, st.ReachabilityUnknown = tc.online, tc.connecting
			ensureScheduleState(st).Machines["m1"] = &tc.snap

			list, detail := BuildSchedules(st, 0), BuildScheduleDetail(st, "m1", "t1", 0)
			if reading := !tc.none && tc.outOfReach == ""; list.ShowEmptyHint != tc.none || list.Loading != reading {
				t.Errorf("list: no tasks = %v, reading = %v, want %v, %v", list.ShowEmptyHint, list.Loading, tc.none, reading)
			}
			want := text.KeyScheduleReadingTasks
			if tc.missing {
				want = text.KeyScheduleThisTaskCouldNotBeFoundIfTheComputer
			} else if tc.outOfReach != "" {
				want = tc.outOfReach
			}
			if got := list.Subtitle.GetKey() + list.OfflineNotice.GetKey(); tc.outOfReach != "" && got != tc.outOfReach {
				t.Errorf("list: says %q, want %q", got, tc.outOfReach)
			}
			if got := detail.NotFoundText.GetKey(); got != want || detail.Loading != (want == text.KeyScheduleReadingTasks) {
				t.Errorf("detail: %s, reading = %v, want %s", got, detail.Loading, want)
			}
		})
	}
	// Nor does a client that was never told of a computer.
	for want, set := range map[string]func(*State){
		text.KeyConnectionNoServer:       func(st *State) { st.World.Connection = lists.ConnOffline },
		text.KeyErrorsConnectionTimedOut: listingTimedOut,
	} {
		st := NewState(nil)
		st.World.Connection = lists.ConnConnected
		set(st)
		if list, detail := BuildSchedules(st, 0), BuildScheduleDetail(st, "m1", "t1", 0); list.ShowEmptyHint || list.Loading || list.Subtitle.GetKey()+list.OfflineNotice.GetKey() != want || detail.NotFoundText.GetKey() != want {
			t.Errorf("no computer listed: no tasks = %v, reading = %v, says %v %v, detail = %v, want %s", list.ShowEmptyHint, list.Loading, list.Subtitle, list.OfflineNotice, detail.NotFoundText, want)
		}
	}
}

// listingTimedOut leaves a client that is connected without the lists it asked for since it started, and without word
// from the computers it knows from before.
func listingTimedOut(st *State) {
	st.World.MachinesListed, st.World.SessionListError = false, "timeout"
	st.SessionListError = world.Reason{Kind: world.ReasonConnectionTimedOut}
	unlinked := true
	for _, m := range st.World.Machines {
		m.Unlinked = &unlinked
	}
}
