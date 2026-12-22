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
	for _, group := range [][]*corev1.ScheduleTaskItemView{vm.Attention, vm.Running, vm.Fresh, vm.Upcoming, vm.Ended} {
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
		"over / MONTH_DAY /  /  / ",
	}
	if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
		t.Fatalf("rows:\n%s\nwant:\n%s", g, w)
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
	if sub := flatText(vm.Headline.Sub); sub != "more_new_results" {
		t.Fatalf("headline sub = %q", sub)
	}
	// The settings of a task whose run has its own conversation are reached from there.
	if strip := BuildScheduleSessionStrip(st, "s-run"); !strip.Visible || len(strip.Tasks) != 1 || strip.Tasks[0].TaskId != "run" {
		t.Fatalf("strip of a run's own conversation: %+v", strip)
	}
}
