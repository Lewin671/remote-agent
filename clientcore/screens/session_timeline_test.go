package screens

import (
	"slices"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestTimelineCacheReuseAndInvalidation(t *testing.T) {
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
	ls := &lists.Session{
		ID:        "s1",
		MachineID: "m1",
		Info:      &v1.Session{Id: "s1", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
	}
	events := []*v1.Event{
		{Seq: 1, SessionId: "s1", Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "hello"}}},
		{Seq: 2, SessionId: "s1", Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "world"}}},
	}
	in := world.SessionSnapshot{
		Found:    true,
		Session:  ls,
		Loaded:   true,
		EventRev: 1,
		Events:   events,
	}
	ui := NewSessionUIState()
	req := &corev1.SessionScreenRequest{SessionId: "s1", Window: &corev1.SessionWindowRequest{Limit: 80}}

	vm1 := BuildSessionView(in, st, req, ui)
	if len(vm1.Timeline.Items) != 2 || ui.timeline == nil {
		t.Fatalf("expected 2 timeline items and populated cache")
	}
	firstItemPtr := ui.timeline.rawItems[0]

	// Same EventRev and inputs must reuse cached rawItems without rebuilding.
	vm2 := BuildSessionView(in, st, req, ui)
	if ui.timeline.rawItems[0] != firstItemPtr || len(vm2.Timeline.Items) != 2 {
		t.Fatalf("expected cached rawItems pointer to be reused on unchanged EventRev")
	}

	// UnavailableCount change must invalidate cache even if EventRev were unchanged.
	inUnavail := in
	inUnavail.UnavailableCount = 1
	BuildSessionView(inUnavail, st, req, ui)
	if ui.timeline.rawItems[0] == firstItemPtr {
		t.Fatalf("expected UnavailableCount change to invalidate timeline cache")
	}

	// EventRev bump must invalidate cache and reflect updated events.
	firstItemPtr2 := ui.timeline.rawItems[0]
	inRev2 := in
	inRev2.EventRev = 2
	inRev2.Events = append(events, &v1.Event{Seq: 3, SessionId: "s1", Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "next"}}})
	vm3 := BuildSessionView(inRev2, st, req, ui)
	if ui.timeline.rawItems[0] == firstItemPtr2 || len(vm3.Timeline.Items) != 3 {
		t.Fatalf("expected EventRev bump to rebuild timeline items (len=%d)", len(vm3.Timeline.Items))
	}
}

func TestTimelineCacheForkedSessionReuseAndSourceRenameInvalidation(t *testing.T) {
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
	src := &lists.Session{
		ID:        "src-1",
		MachineID: "m1",
		Info:      &v1.Session{Id: "src-1", Title: "Original Source", Agent: v1.Agent_AGENT_CODEX},
	}
	forked := &lists.Session{
		ID:        "s-fork",
		MachineID: "m1",
		Info:      &v1.Session{Id: "s-fork", ForkedFrom: "src-1", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
	}
	st.World.Sessions = []*lists.Session{src, forked}

	events := []*v1.Event{
		{Seq: 1, SessionId: "s-fork", Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "before fork"}}},
		{Seq: 2, SessionId: "s-fork", Time: &timestamppb.Timestamp{Seconds: 1_700_000_000}, Kind: &v1.Event_SessionForked{
			SessionForked: &v1.SessionForked{SourceSessionId: "src-1", SourceTitle: "Fallback Title"},
		}},
		{Seq: 3, SessionId: "s-fork", Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "after fork"}}},
	}
	in := world.SessionSnapshot{
		Found:      true,
		Session:    forked,
		Loaded:     true,
		EventRev:   1,
		Events:     events,
		Projection: projection.Derive(events, v1.Agent_AGENT_CODEX),
	}
	ui := NewSessionUIState()
	req := &corev1.SessionScreenRequest{SessionId: "s-fork", Window: &corev1.SessionWindowRequest{Limit: 80}}

	vm1 := BuildSessionView(in, st, req, ui)
	if ui.timeline == nil || len(vm1.Timeline.Items) != 3 {
		t.Fatalf("expected 3 items and populated cache, got %d", len(vm1.Timeline.Items))
	}
	forkSourceLiteral := func(f *corev1.SessionForkItem) string {
		for _, a := range f.GetText().GetArgs() {
			if a.GetName() == "source" {
				return a.GetTextValue().GetLiteral()
			}
		}
		return ""
	}
	forkItem1 := vm1.Timeline.Items[1].GetForkMarker()
	if forkItem1 == nil || forkSourceLiteral(forkItem1) != "Original Source" {
		t.Fatalf("expected fork marker source title Original Source, got %+v", forkItem1)
	}
	firstPtr := ui.timeline.rawItems[0]

	// Second render with unchanged EventRev and unchanged source title MUST hit timelineCache.
	vm2 := BuildSessionView(in, st, req, ui)
	if ui.timeline.rawItems[0] != firstPtr {
		t.Fatal("expected forked session to hit timelineCache on unchanged inputs")
	}
	if forkSourceLiteral(vm2.Timeline.Items[1].GetForkMarker()) != "Original Source" {
		t.Fatalf("unexpected cached fork marker title: %+v", vm2.Timeline.Items[1].GetForkMarker())
	}

	// Renaming the source session must invalidate timelineCache even with the same EventRev.
	src.Info = &v1.Session{Id: "src-1", Title: "Renamed Source", Agent: v1.Agent_AGENT_CODEX}
	vm3 := BuildSessionView(in, st, req, ui)
	if ui.timeline.rawItems[0] == firstPtr {
		t.Fatal("expected source session rename to invalidate forked timelineCache")
	}
	if got := forkSourceLiteral(vm3.Timeline.Items[1].GetForkMarker()); got != "Renamed Source" {
		t.Fatalf("expected updated fork source title Renamed Source, got %q", got)
	}

	// Subsequent render with the renamed source hits cache again.
	renamedPtr := ui.timeline.rawItems[0]
	BuildSessionView(in, st, req, ui)
	if ui.timeline.rawItems[0] != renamedPtr {
		t.Fatal("expected forked session cache hit after rebuild")
	}
}

func BenchmarkBuildSessionTimelineForkedCached(b *testing.B) {
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
	src := &lists.Session{
		ID:        "src-1",
		MachineID: "m1",
		Info:      &v1.Session{Id: "src-1", Title: "Source Session", Agent: v1.Agent_AGENT_CODEX},
	}
	forked := &lists.Session{
		ID:        "s-fork",
		MachineID: "m1",
		Info:      &v1.Session{Id: "s-fork", ForkedFrom: "src-1", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
	}
	st.World.Sessions = []*lists.Session{src, forked}
	events := make([]*v1.Event, 0, 120)
	events = append(events, &v1.Event{
		Seq: 1, SessionId: "s-fork", Time: &timestamppb.Timestamp{Seconds: 1_700_000_000},
		Kind: &v1.Event_SessionForked{SessionForked: &v1.SessionForked{SourceSessionId: "src-1", SourceTitle: "Source"}},
	})
	for i := uint64(2); i <= 120; i++ {
		events = append(events, &v1.Event{
			Seq: i, SessionId: "s-fork",
			Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "Reply text"}},
		})
	}
	in := world.SessionSnapshot{
		Found:      true,
		Session:    forked,
		Loaded:     true,
		EventRev:   10,
		Events:     events,
		Projection: projection.Derive(events, v1.Agent_AGENT_CODEX),
	}
	ui := NewSessionUIState()
	req := &corev1.SessionScreenRequest{SessionId: "s-fork", Window: &corev1.SessionWindowRequest{Limit: 80}}
	_ = BuildSessionView(in, st, req, ui) // warm cache

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = BuildSessionView(in, st, req, ui)
	}
}

func TestBuildTimelineResolvesCompletedToolOnTailSlice(t *testing.T) {
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
	ls := &lists.Session{
		ID:        "s1",
		MachineID: "m1",
		Info:      &v1.Session{Id: "s1", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
	}
	// Tail-first slice starting at seq 501 (index 0 != seq-1): exercises binary search in findEventBySeq.
	events := []*v1.Event{
		{Seq: 501, SessionId: "s1", Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{CallId: "c1", Title: "rg"}}},
		{Seq: 502, SessionId: "s1", Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "mid"}}},
		{Seq: 503, SessionId: "s1", Kind: &v1.Event_ToolCall{ToolCall: &v1.ToolCall{CallId: "c1", Title: "rg", Output: "ok"}}},
	}
	in := world.SessionSnapshot{
		Found:         true,
		Session:       ls,
		TailRequested: true,
		EventRev:      1,
		Events:        events,
		Projection: &projection.State{
			CompletedAt: map[uint64]uint64{501: 503},
		},
	}
	vm := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, NewSessionUIState())
	items := vm.GetTimeline().GetItems()
	if len(items) != 2 {
		t.Fatalf("expected 2 items (completed tool placed at 501 + message 502), got %d", len(items))
	}
	if items[0].GetToolCall() == nil || items[0].GetToolCall().CallId != "c1" || items[0].Seq != 503 {
		t.Fatalf("expected completed tool c1 placed at start index, got %+v", items[0])
	}
}

func TestTimelineReportsOfflineForOfflineAndNoNetworkAndClearsCacheOnZeroRev(t *testing.T) {
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
	ls := &lists.Session{
		ID:        "s1",
		MachineID: "m1",
		Info:      &v1.Session{Id: "s1", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
	}
	events := []*v1.Event{
		{Seq: 1, SessionId: "s1", Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "hi"}}},
	}
	req := &corev1.SessionScreenRequest{SessionId: "s1"}
	ui := NewSessionUIState()

	for _, tc := range []struct {
		conn lists.ConnectionKind
		want corev1.SessionTimelineRevealState
	}{
		{lists.ConnOffline, corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_FULL},
		{lists.ConnNoNetwork, corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_FULL},
		{lists.ConnConnecting, corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_TAIL},
		{lists.ConnConnected, corev1.SessionTimelineRevealState_SESSION_TIMELINE_REVEAL_STATE_TAIL},
	} {
		vm := BuildSessionView(world.SessionSnapshot{
			Found:    true,
			Session:  ls,
			Conn:     tc.conn,
			HasGap:   true,
			EventRev: 1,
			Events:   events,
		}, st, req, ui)
		if got := vm.GetTimeline().GetRevealState(); got != tc.want {
			t.Fatalf("conn=%v: RevealState=%v, want %v", tc.conn, got, tc.want)
		}
	}
	if !ui.HasTimelineCache() {
		t.Fatalf("expected timeline cache populated for EventRev=1")
	}

	// EventRev == 0 (no active EventBuffer) must clear any stale retained timeline cache.
	BuildSessionView(world.SessionSnapshot{Found: true, Session: ls, EventRev: 0}, st, req, ui)
	if ui.HasTimelineCache() {
		t.Fatalf("expected EventRev=0 to release timeline cache")
	}
}

// Receipts of scheduled pushes: who wrote them decides what the line shows,
// and a push sent after the turn ended still sits before its 「本轮用时」.
func TestNotifyReceipts(t *testing.T) {
	const today = int64(1_700_000_000_000)
	ls := &lists.Session{
		ID:        "s1",
		MachineID: "m1",
		Info:      &v1.Session{Id: "s1", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_IDLE},
	}
	system := &v1.Origin{Kind: v1.OriginKind_ORIGIN_KIND_SYSTEM}
	at := func(ms int64) *timestamppb.Timestamp { return &timestamppb.Timestamp{Seconds: ms / 1000} }
	notice := func(seq uint64, origin *v1.Origin, ms int64, body string) *v1.Event {
		return &v1.Event{Seq: seq, TurnId: "t1", Origin: origin, Time: at(ms), Kind: &v1.Event_ScheduledNotification{
			ScheduledNotification: &v1.ScheduledNotification{RunId: "r1", Text: body},
		}}
	}
	turn := func(reply string, tail ...*v1.Event) []*v1.Event {
		evs := []*v1.Event{
			{Seq: 1, TurnId: "t1", Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "check"}}},
			{Seq: 2, TurnId: "t1", Kind: &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}},
		}
		if reply != "" {
			evs = append(evs, &v1.Event{Seq: 3, TurnId: "t1", Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: reply}}})
		}
		evs = append(evs, &v1.Event{Seq: 4, TurnId: "t1", Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{Outcome: v1.TurnOutcome_TURN_OUTCOME_COMPLETED, DurationMs: 90_000}}})
		return append(evs, tail...)
	}
	cjk20 := strings.Repeat("通", 20)
	reply := "## 结论\n\n- 最近 24 小时 **13 次**运行全部成功\n- 没有中途 `malformed`\n\n详见 [日志](https://example.com/log)。"
	for _, tc := range []struct {
		name                 string
		events               []*v1.Event
		preview, body        string
		expandable, withDate bool
	}{
		// The computer sends the reply's first 200 characters with the line breaks dropped.
		{name: "computer's copy of a Markdown reply shows only the time", events: turn(reply, notice(5, system, today, string([]rune(strings.ReplaceAll(reply, "\n", ""))[:30])))},
		{name: "computer's fixed sentence after a reply keeps its text", events: turn(reply, notice(5, system, today, "定时任务运行失败：execution_session_exited")), preview: "定时任务运行失败：execution_session_exited", body: "定时任务运行失败：execution_session_exited", expandable: true},
		{name: "computer's push for a turn without reply keeps its text", events: turn("", notice(5, system, today, "定时任务运行已中断。")), preview: "定时任务运行已中断。"},
		{name: "short single line is the whole text", events: turn(reply, notice(5, nil, today, cjk20)), preview: cjk20},
		{name: "over 40 columns can open", events: turn(reply, notice(5, nil, today, cjk20+"知")), preview: cjk20 + "知", body: cjk20 + "知", expandable: true},
		{name: "a line break can open and previews the first line", events: turn(reply, notice(5, nil, today, "2 runs hit malformed\nOne took 2h 40m.\n")), preview: "2 runs hit malformed", body: "2 runs hit malformed\nOne took 2h 40m.", expandable: true},
		{name: "not today writes the date", events: turn(reply, notice(5, system, today-2*86_400_000, "## 结论")), withDate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.Cal = lists.Calendar{NowMs: today + 60_000, TodayStartMs: today - 3_600_000, NowYear: 2023, UTCOffsetMinutes: 0}
			vm := BuildSessionView(world.SessionSnapshot{Found: true, Session: ls, Loaded: true, EventRev: 1, Events: tc.events},
				st, &corev1.SessionScreenRequest{SessionId: "s1"}, NewSessionUIState())
			items := vm.GetTimeline().GetItems()
			last := items[len(items)-1]
			if last.GetTurnEnd() == nil {
				t.Fatalf("last item = %v, want the turn's end line after the receipt", last.Kind)
			}
			r := items[len(items)-2].GetNotifyReceipt()
			if r == nil {
				t.Fatalf("item before the turn end = %v, want the receipt", items[len(items)-2].Kind)
			}
			if items[len(items)-2].Seq != last.Seq {
				t.Fatalf("receipt seq = %d, want the turn end's %d to keep paging in order", items[len(items)-2].Seq, last.Seq)
			}
			if r.Label.GetKey() != text.KeySessionNotifyReceipt || r.Preview != tc.preview || r.Body != tc.body || r.Expandable != tc.expandable || r.ScheduledRunId != "r1" {
				t.Fatalf("receipt = %+v, want preview %q body %q expandable %v", r, tc.preview, tc.body, tc.expandable)
			}
			style := corev1.TimestampStyle_TIMESTAMP_STYLE_TIME
			if tc.withDate {
				style = corev1.TimestampStyle_TIMESTAMP_STYLE_MONTH_DAY_TIME
			}
			if got := r.Time.GetTimestamp().GetStyle(); got != style {
				t.Fatalf("time style = %v, want %v", got, style)
			}
		})
	}
}

func TestBuildSessionMenuInterruptReachabilityUnknown(t *testing.T) {
	hasInterrupt := func(items []*corev1.SessionMenuItemView) bool {
		for _, it := range items {
			if it != nil && it.Kind == corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_INTERRUPT {
				return true
			}
		}
		return false
	}

	// Reachability UNKNOWN (e.g. during cold-start / reconnect grace) must keep INTERRUPT menu item visible.
	unknownItems := buildSessionMenuItems(
		&corev1.SessionHeaderView{
			Exited:               false,
			ComputerOnline:       false,
			ComputerUnlinked:     true,
			ComputerReachability: corev1.ComputerReachability_COMPUTER_REACHABILITY_UNKNOWN,
		},
		&corev1.SessionActionsView{CanInterrupt: false},
		sessionActionMenuGate{
			found:               true,
			computerUnlinked:    true,
			reachabilityUnknown: true,
		},
		"", false,
	)
	if !hasInterrupt(unknownItems) {
		t.Fatalf("expected INTERRUPT menu item when ComputerReachability == UNKNOWN")
	}

	// An idle session has nothing to interrupt.
	idleItems := buildSessionMenuItems(
		&corev1.SessionHeaderView{
			ComputerOnline:       true,
			ComputerReachability: corev1.ComputerReachability_COMPUTER_REACHABILITY_ONLINE,
			Status:               corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_IDLE,
		},
		&corev1.SessionActionsView{CanInterrupt: false},
		sessionActionMenuGate{
			found:          true,
			computerOnline: true,
			displayStatus:  corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_IDLE,
		},
		"", false,
	)
	if hasInterrupt(idleItems) {
		t.Fatalf("expected no INTERRUPT menu item in an idle session")
	}

	// Confirmed OFFLINE must hide INTERRUPT menu item.
	offlineItems := buildSessionMenuItems(
		&corev1.SessionHeaderView{
			Exited:               false,
			ComputerOnline:       false,
			ComputerUnlinked:     false,
			ComputerReachability: corev1.ComputerReachability_COMPUTER_REACHABILITY_OFFLINE,
		},
		&corev1.SessionActionsView{CanInterrupt: false},
		sessionActionMenuGate{
			found: true,
		},
		"", false,
	)
	if hasInterrupt(offlineItems) {
		t.Fatalf("expected INTERRUPT menu item omitted when ComputerReachability == OFFLINE")
	}

	// Exited session must hide INTERRUPT menu item even when reachability is UNKNOWN.
	exitedItems := buildSessionMenuItems(
		&corev1.SessionHeaderView{
			Exited:               true,
			ComputerOnline:       false,
			ComputerReachability: corev1.ComputerReachability_COMPUTER_REACHABILITY_UNKNOWN,
		},
		&corev1.SessionActionsView{CanInterrupt: false},
		sessionActionMenuGate{
			found:               true,
			exited:              true,
			reachabilityUnknown: true,
		},
		"", false,
	)
	if hasInterrupt(exitedItems) {
		t.Fatalf("expected INTERRUPT menu item omitted for exited session")
	}
}

// The message template already carries the percent sign; passing "2%" as the
// argument rendered "2%%" in every client.
func TestCompactedNotePercentArgsAreBareNumbers(t *testing.T) {
	before, after := int32(2), int32(0)
	note := buildSettingsChangedNote(
		&v1.Event{},
		&v1.SettingsChanged{Compacted: true},
		&projection.ContextCompaction{BeforePercent: &before, AfterPercent: &after},
		NewState(nil), nil, "", "",
	)
	if note == nil || note.Text == nil || note.Text.Key != text.KeySessionAndroidCompactedUsage {
		t.Fatalf("note text = %+v, want key %q", note, text.KeySessionAndroidCompactedUsage)
	}
	got := map[string]string{}
	for _, a := range note.Text.Args {
		if s, ok := a.Value.(*corev1.TextArg_StrValue); ok {
			got[a.Name] = s.StrValue
		}
	}
	if got["before"] != "2" || got["after"] != "0" {
		t.Fatalf("args = %v, want before=2 after=0", got)
	}
}

func TestBuildTimelineToolCallStatusAndFolding(t *testing.T) {
	exit0 := int32(0)
	exit2 := int32(2)
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
	ls := &lists.Session{
		ID:        "s1",
		MachineID: "m1",
		Info:      &v1.Session{Id: "s1", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_IDLE},
	}
	events := []*v1.Event{
		{Seq: 1, SessionId: "s1", Kind: &v1.Event_ToolCall{ToolCall: &v1.ToolCall{CallId: "c1", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "true", Status: "completed", ExitCode: &exit0}}},
		{Seq: 2, SessionId: "s1", Kind: &v1.Event_ToolCall{ToolCall: &v1.ToolCall{CallId: "c2", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "echo ok", Status: "completed", ExitCode: &exit0}}},
		{Seq: 3, SessionId: "s1", Kind: &v1.Event_ToolCall{ToolCall: &v1.ToolCall{CallId: "c3", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "exit 2", Status: "failed", ExitCode: &exit2}}},
		{Seq: 4, SessionId: "s1", Kind: &v1.Event_ToolCall{ToolCall: &v1.ToolCall{CallId: "c4", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "echo unknown", Status: "unknown"}}},
		{Seq: 5, SessionId: "s1", Kind: &v1.Event_ToolCall{ToolCall: &v1.ToolCall{CallId: "c5", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "sleep 10", Status: "in_progress"}}},
	}
	vm := BuildSessionView(world.SessionSnapshot{
		Found:      true,
		Session:    ls,
		Loaded:     true,
		EventRev:   1,
		Events:     events,
		Projection: projection.Derive(events, v1.Agent_AGENT_CODEX),
	}, st, &corev1.SessionScreenRequest{SessionId: "s1"}, NewSessionUIState())

	items := vm.GetTimeline().GetItems()
	if len(items) != 4 {
		t.Fatalf("expected 4 timeline items (1 group + failed + unknown + in_progress), got %d", len(items))
	}
	if grp := items[0].GetToolGroup(); grp == nil || len(grp.GetCalls()) != 2 {
		t.Fatalf("item[0] = %+v, want 2-call completed ToolGroup", items[0])
	}
	failed := items[1].GetToolCall()
	if failed == nil || failed.Status != corev1.SessionToolStatus_SESSION_TOOL_STATUS_ERROR || failed.GetMeta().GetKey() != text.KeyToolsExitCode {
		t.Fatalf("item[1] = %+v, want ERROR with exit code 2", items[1])
	}
	for i, wantID := range []string{"c4", "c5"} {
		it := items[i+2].GetToolCall()
		if it == nil || it.CallId != wantID || it.Status != corev1.SessionToolStatus_SESSION_TOOL_STATUS_UNCONFIRMED {
			t.Fatalf("item[%d] = %+v, want UNCONFIRMED for %s", i+2, items[i+2], wantID)
		}
		if it.GetMeta().GetKey() != text.KeyToolsStatusUnknown {
			t.Fatalf("item[%d] Meta = %+v, want key %q", i+2, it.GetMeta(), text.KeyToolsStatusUnknown)
		}
	}
}

func TestUnendedToolMeta(t *testing.T) {
	const unconfirmed, background = corev1.SessionToolStatus_SESSION_TOOL_STATUS_UNCONFIRMED, corev1.SessionToolStatus_SESSION_TOOL_STATUS_BACKGROUND
	cases := []struct {
		name     string
		build    func() *corev1.SessionToolCallItem
		status   corev1.SessionToolStatus
		wantKey  string
		wantNote string
	}{
		{
			name: "unfinished running tool gets waiting_sync",
			build: func() *corev1.SessionToolCallItem {
				ev := &v1.Event{Seq: 10}
				rt := &projection.RunningTool{CallId: "r1", Title: "go test", Kind: v1.ToolKind_TOOL_KIND_COMMAND, SinceMs: 1000}
				return buildRunningToolView(ev, rt, "", "", true)
			},
			status:  unconfirmed,
			wantKey: text.KeyToolsWaitingSync,
		},
		{
			name: "tool call with noResult gets waiting_sync",
			build: func() *corev1.SessionToolCallItem {
				ev := &v1.Event{Seq: 11}
				tc := &v1.ToolCall{CallId: "c1", Title: "go test", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Status: "completed"}
				return buildToolCallView(ev, tc, "", "", true, false, nil)
			},
			status:  unconfirmed,
			wantKey: text.KeyToolsWaitingSync,
		},
		{
			name: "tool call with unknown status gets status_unknown",
			build: func() *corev1.SessionToolCallItem {
				ev := &v1.Event{Seq: 12}
				tc := &v1.ToolCall{CallId: "c2", Title: "false", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Status: "unknown"}
				return buildToolCallView(ev, tc, "", "", false, false, nil)
			},
			status:  unconfirmed,
			wantKey: text.KeyToolsStatusUnknown,
		},
		{
			name: "tool call with in_progress status gets status_unknown",
			build: func() *corev1.SessionToolCallItem {
				ev := &v1.Event{Seq: 13}
				tc := &v1.ToolCall{CallId: "c3", Title: "sleep 10", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Status: "in_progress"}
				return buildToolCallView(ev, tc, "", "", false, false, nil)
			},
			status:  unconfirmed,
			wantKey: text.KeyToolsStatusUnknown,
		},
		{
			name: "tool call with noResult and unknown status prioritizes waiting_sync",
			build: func() *corev1.SessionToolCallItem {
				ev := &v1.Event{Seq: 14}
				tc := &v1.ToolCall{CallId: "c4", Title: "make", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Status: "unknown"}
				return buildToolCallView(ev, tc, "", "", true, false, nil)
			},
			status:  unconfirmed,
			wantKey: text.KeyToolsWaitingSync,
		},
		{
			// Why it is there says more than the line has room for.
			name: "background call says so on its line and why under the command",
			build: func() *corev1.SessionToolCallItem {
				ev := &v1.Event{Seq: 15}
				tc := &v1.ToolCall{CallId: "c5", Title: "npm run dev", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Status: "completed", Background: v1.ToolBackground_TOOL_BACKGROUND_REQUESTED}
				return buildToolCallView(ev, tc, "", "", false, true, nil)
			},
			status:   background,
			wantKey:  text.KeyToolsBackground,
			wantNote: text.KeyToolsBackgroundAgent,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.build()
			if got.Status != tc.status || got.GetMeta().GetKey() != tc.wantKey || got.GetNote().GetKey() != tc.wantNote {
				t.Fatalf("got %v, meta %+v, note %+v; want %v, %q, %q", got.Status, got.GetMeta(), got.GetNote(), tc.status, tc.wantKey, tc.wantNote)
			}
		})
	}
}

func TestToolCallDerivedFields(t *testing.T) {
	t.Run("command_text", func(t *testing.T) {
		cases := []struct {
			name     string
			kind     v1.ToolKind
			title    string
			rawInput string
			want     string
		}{
			{"json_command", v1.ToolKind_TOOL_KIND_COMMAND, "preview", `{"command":"cat <<'EOF'\n/work/file\nEOF\n"}`, "cat <<'EOF'\n/work/file\nEOF\n"},
			{"json_CommandLine", v1.ToolKind_TOOL_KIND_COMMAND, "preview", `{"CommandLine":"echo hi"}`, "echo hi"},
			{"json_cmd", v1.ToolKind_TOOL_KIND_COMMAND, "preview", `{"cmd":"ls -la"}`, "ls -la"},
			{"empty_input", v1.ToolKind_TOOL_KIND_COMMAND, "exec", "", "exec"},
			{"same_as_title", v1.ToolKind_TOOL_KIND_COMMAND, `"printf"`, `"printf"`, `"printf"`},
			{"unknown_json_object", v1.ToolKind_TOOL_KIND_COMMAND, "original", `{}`, "original"},
			{"json_string_scalar", v1.ToolKind_TOOL_KIND_COMMAND, "preview", `"printf"`, `"printf"`},
			{"json_bool_scalar", v1.ToolKind_TOOL_KIND_COMMAND, "preview", `true`, "true"},
			{"json_array", v1.ToolKind_TOOL_KIND_COMMAND, "preview", `["a","b"]`, `["a","b"]`},
			{"json_null", v1.ToolKind_TOOL_KIND_COMMAND, "preview", `null`, "null"},
			{"plain_multiline", v1.ToolKind_TOOL_KIND_COMMAND, "preview", "echo /work/file\nnext", "echo /work/file\nnext"},
			{"file_change_keeps_title", v1.ToolKind_TOOL_KIND_FILE_CHANGE, "/work/full/path", `{"command":"ignored"}`, "/work/full/path"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := extractToolCommandText(tc.kind, tc.title, tc.rawInput); got != tc.want {
					t.Fatalf("extractToolCommandText() = %q, want %q", got, tc.want)
				}
			})
		}
	})

	t.Run("line", func(t *testing.T) {
		cases := []struct {
			name    string
			rt      *projection.RunningTool
			wantLit string
			wantKey string
		}{
			{"multiline_command_takes_first_line", &projection.RunningTool{CallId: "1", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "exec", ItemType: "exec", Input: `{"command":"sleep 20\necho done"}`}, "sleep 20", ""},
			{"commandline_key_supported", &projection.RunningTool{CallId: "2", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "run_command", ItemType: "run_command", Input: `{"CommandLine":"echo hello"}`}, "echo hello", ""},
			{"summary_title_wins_over_raw_command", &projection.RunningTool{CallId: "5", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "List files", ItemType: "run_command", Input: `{"CommandLine":"ls -la /very/long/path"}`}, "List files", ""},
			{"empty_command_fallback", &projection.RunningTool{CallId: "3", Kind: v1.ToolKind_TOOL_KIND_COMMAND}, "", text.KeyToolsCommand},
			{"empty_tool_fallback", &projection.RunningTool{CallId: "4", Kind: v1.ToolKind_TOOL_KIND_OTHER}, "", text.KeyToolsTool},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := buildRunningToolView(&v1.Event{Seq: 1}, tc.rt, "", "", false)
				if got.GetLine().GetLiteral() != tc.wantLit || got.GetLine().GetKey() != tc.wantKey {
					t.Fatalf("Line = %+v, want lit=%q key=%q", got.GetLine(), tc.wantLit, tc.wantKey)
				}
			})
		}
	})

	t.Run("ended_meta", func(t *testing.T) {
		ec1 := int32(1)
		ec0 := int32(0)
		cases := []struct {
			name      string
			tc        *v1.ToolCall
			decision  *corev1.Text
			wantLit   string
			wantKey   string
			wantParts int
		}{
			{"ok_with_elapsed", &v1.ToolCall{CallId: "1", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "go test", Status: "completed", DurationMs: 3500}, nil, "3s", "", 0},
			{"ok_sub_second_empty", &v1.ToolCall{CallId: "2", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "ls", Status: "completed", DurationMs: 900}, nil, "", "", 0},
			{"error_nonzero_exit", &v1.ToolCall{CallId: "3", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "false", Status: "failed", ExitCode: &ec1, DurationMs: 2000}, nil, "", text.KeyToolsExitCode, 0},
			{"error_zero_exit_omitted", &v1.ToolCall{CallId: "4", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "cmd", Status: "failed", ExitCode: &ec0}, nil, "", "", 0},
			{"error_exit_and_decision_joined", &v1.ToolCall{CallId: "5", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "rm", Status: "failed", ExitCode: &ec1}, text.Plain("已拒绝"), "", "", 2},
			{"ok_decision_overrides_elapsed", &v1.ToolCall{CallId: "6", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "ls", Status: "completed", DurationMs: 4000}, text.Plain("已允许"), "已允许", "", 0},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				item := buildToolCallView(&v1.Event{Seq: 1}, tc.tc, "", "", false, false, nil)
				if tc.decision != nil {
					item.Meta = endedToolMeta(item.Status, tc.tc.ExitCode, tc.decision, tc.tc.DurationMs)
				}
				meta := item.GetMeta()
				if tc.wantParts > 0 {
					if len(meta.GetJoin()) != tc.wantParts || meta.GetSeparatorLiteral() != " · " {
						t.Fatalf("Meta = %+v, want %d joined parts", meta, tc.wantParts)
					}
					return
				}
				if meta.GetLiteral() != tc.wantLit || meta.GetKey() != tc.wantKey {
					t.Fatalf("Meta = %+v, want lit=%q key=%q", meta, tc.wantLit, tc.wantKey)
				}
			})
		}
	})
}

// Folded to one line, the card says what the plan is about, and that it has not been read only while that is so.
// Until the history is read, a plan has only the terminal's screen to show, so its card waits.
func TestDockPlanSummary(t *testing.T) {
	for plan, want := range map[string]string{
		"## Plan\n| A | B |\n|---|---|\n| 1 | `x` |": "Plan A、B 1、x",
		"": text.KeyDockPlanUnread,
	} {
		in := world.SessionSnapshot{
			Found:      true,
			LiveLoaded: true,
			Session:    &lists.Session{ID: "s1", MachineID: "m1", Info: &v1.Session{Id: "s1", Agent: v1.Agent_AGENT_CLAUDE, Status: v1.SessionStatus_SESSION_STATUS_RUNNING}},
			Projection: &projection.State{Plan: &v1.PlanProposed{Text: plan}},
		}
		dock := func() *corev1.SessionDockView {
			return BuildSessionView(in, NewState(nil), &corev1.SessionScreenRequest{SessionId: "s1"}, NewSessionUIState()).GetDock()
		}
		if d := dock(); d.GetHasItem() {
			t.Errorf("plan %q shows before the history is read: %+v", plan, d)
		}
		in.Loaded = true
		if got := dock().GetSummary(); got.GetLiteral()+got.GetKey() != want {
			t.Errorf("plan %q: summary = %+v, want %q", plan, got, want)
		}
	}
}

func TestSessionDockRulesAndOutcomeProjection(t *testing.T) {
	nowMs := int64(1_791_078_060_000)
	onlineSnap := func(proj *projection.State, agent v1.Agent) (world.SessionSnapshot, *State) {
		st := NewState(nil)
		st.Cal = lists.Calendar{NowMs: nowMs}
		reach := true
		mac := &lists.Machine{ID: "m1", Online: true, Reachable: &reach, Meta: &v1.MachineMeta{}}
		sess := &lists.Session{ID: "s1", MachineID: "m1", Info: &v1.Session{Id: "s1", Agent: agent, Status: v1.SessionStatus_SESSION_STATUS_RUNNING}}
		st.World.Machines = []*lists.Machine{mac}
		st.World.Sessions = []*lists.Session{sess}
		in := world.SessionSnapshot{
			Found:      true,
			Loaded:     true,
			LiveLoaded: true,
			Conn:       lists.ConnConnected,
			Session:    sess,
			Machine:    mac,
			Projection: proj,
		}
		return in, st
	}

	t.Run("approval_expired_outcome_preserves_decision_and_never_falls_back_to_allow", func(t *testing.T) {
		cases := []struct {
			name        string
			rec         *SessionCommandRecord
			wantKey     string
			wantDecKey  string
			wantLocked  bool
			wantDenyDis bool
		}{
			{
				name: "expired_deny",
				rec: &SessionCommandRecord{
					Status:  corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN,
					Frozen:  true,
					Expired: true,
					Command: &v1.Command{Kind: &v1.Command_ResolveApproval{ResolveApproval: &v1.ResolveApprovalRequest{Allow: false}}},
				},
				wantKey:     text.KeyApprovalAndroidReplyExpired,
				wantDecKey:  text.KeyApprovalDeny,
				wantLocked:  true,
				wantDenyDis: true,
			},
			{
				name: "expired_allow",
				rec: &SessionCommandRecord{
					Status:  corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN,
					Frozen:  true,
					Expired: true,
					Command: &v1.Command{Kind: &v1.Command_ResolveApproval{ResolveApproval: &v1.ResolveApprovalRequest{Allow: true}}},
				},
				wantKey:     text.KeyApprovalAndroidReplyExpired,
				wantDecKey:  text.KeyApprovalAllow,
				wantLocked:  true,
				wantDenyDis: true,
			},
			{
				name: "expired_unknown_decision_does_not_claim_allow",
				rec: &SessionCommandRecord{
					Status:  corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN,
					Frozen:  true,
					Expired: true,
				},
				wantKey:     text.KeyApprovalAndroidUnknownResult,
				wantLocked:  true,
				wantDenyDis: true,
			},
			{
				name: "frozen_not_expired_locks_main_but_allows_deny_retry",
				rec: &SessionCommandRecord{
					Status:    corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN,
					Frozen:    true,
					ErrorText: text.Plain("timeout"),
					Command:   &v1.Command{Kind: &v1.Command_ResolveApproval{ResolveApproval: &v1.ResolveApprovalRequest{Allow: false}}},
				},
				wantKey:     text.KeyApprovalDeliveryFailed,
				wantLocked:  true,
				wantDenyDis: false,
			},
			{
				name: "failed_retryable_keeps_buttons_unlocked",
				rec: &SessionCommandRecord{
					Status:    corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED,
					ErrorText: text.Plain("conflict"),
				},
				wantKey:     text.KeyApprovalDeliveryFailed,
				wantLocked:  false,
				wantDenyDis: false,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				in, st := onlineSnap(&projection.State{
					Approvals: []*projection.PendingApproval{{
						ApprovalId: "ap1",
						Request:    &v1.ApprovalRequested{ApprovalId: "ap1", Command: "rm -rf tmp", Deadline: &timestamppb.Timestamp{Seconds: (nowMs + 60_000) / 1000}},
					}},
				}, v1.Agent_AGENT_CODEX)
				ui := NewSessionUIState()
				ui.Commands["approval:s1:ap1"] = tc.rec
				dock := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, ui).GetDock()
				if !dock.GetCommand().GetFailed() {
					t.Fatalf("expected command.failed=true, got %+v", dock.GetCommand())
				}
				res := dock.GetCommand().GetResultText()
				if res.GetKey() != tc.wantKey {
					t.Fatalf("result_text.key = %q, want %q (%+v)", res.GetKey(), tc.wantKey, res)
				}
				if tc.wantDecKey != "" {
					if len(res.GetArgs()) != 1 || res.GetArgs()[0].GetTextValue().GetKey() != tc.wantDecKey {
						t.Fatalf("decision arg = %+v, want key %q", res.GetArgs(), tc.wantDecKey)
					}
				}
				if dock.GetLocked() != tc.wantLocked || !dock.GetApproval().GetDockActions().GetDenySubmitEnabled() != tc.wantDenyDis {
					t.Fatalf("locked=%v denyDis=%v, want %v %v", dock.GetLocked(), !dock.GetApproval().GetDockActions().GetDenySubmitEnabled(), tc.wantLocked, tc.wantDenyDis)
				}
			})
		}
	})

	t.Run("approval_names_its_tool_only_over_that_tools_input", func(t *testing.T) {
		for _, tc := range []struct {
			req  *v1.ApprovalRequested
			want string
		}{
			{&v1.ApprovalRequested{ToolName: "Bash", Command: "ls", ToolInputJson: `{"command":"ls"}`}, ""},
			{&v1.ApprovalRequested{ToolName: "Write", ToolInputJson: `{"file_path":"a.txt"}`}, "Write"},
			{&v1.ApprovalRequested{ToolName: "mcp__remote_agent__send_file", ToolInputJson: `{"path":"a.txt"}`}, "remote_agent.send_file"},
			{&v1.ApprovalRequested{ToolName: "mcp__notes__list"}, ""}, // the slot itself reads notes.list
		} {
			tc.req.ApprovalId = "ap1"
			in, st := onlineSnap(&projection.State{Approvals: []*projection.PendingApproval{{ApprovalId: "ap1", Request: tc.req}}}, v1.Agent_AGENT_CLAUDE)
			dock := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, NewSessionUIState()).GetDock()
			if got := dock.GetMeta().GetLiteral(); got != tc.want {
				t.Fatalf("%s: head says %q, want %q", tc.req.ToolName, got, tc.want)
			}
			if tc.req.ToolInputJson == "" && dock.GetApproval().GetBody() != "notes.list" {
				t.Fatalf("body = %q", dock.GetApproval().GetBody())
			}
		}
	})

	t.Run("approval_deadline_and_offline_lock", func(t *testing.T) {
		in, st := onlineSnap(&projection.State{
			Approvals: []*projection.PendingApproval{{
				ApprovalId: "ap-dl",
				Request:    &v1.ApprovalRequested{ApprovalId: "ap-dl", Command: "ls", Deadline: &timestamppb.Timestamp{Seconds: nowMs / 1000}},
			}},
		}, v1.Agent_AGENT_CODEX)
		dock := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, NewSessionUIState()).GetDock()
		if !dock.GetLocked() || dock.GetApproval().GetDockActions().GetDenySubmitEnabled() {
			t.Fatalf("deadline reached must lock dock and deny submit: %+v", dock)
		}
		in.Conn = lists.ConnOffline
		in.Projection.Approvals[0].Request.Deadline = &timestamppb.Timestamp{Seconds: (nowMs + 60_000) / 1000}
		dockOff := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, NewSessionUIState()).GetDock()
		if !dockOff.GetLocked() {
			t.Fatalf("offline must lock dock")
		}
	})

	t.Run("plan_choice_order_busy_label_and_fold_key", func(t *testing.T) {
		in, st := onlineSnap(&projection.State{Plan: &v1.PlanProposed{Text: "plan v1"}}, v1.Agent_AGENT_CODEX)
		ui := NewSessionUIState()
		dock1 := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, ui).GetDock()
		choices := dock1.GetPlan().GetChoices()
		if len(choices) != 3 ||
			choices[0].Choice != v1.PlanChoice_PLAN_CHOICE_KEEP_PLANNING || choices[0].FullOnly ||
			choices[1].Choice != v1.PlanChoice_PLAN_CHOICE_IMPLEMENT || !choices[1].Recommended || choices[1].FullOnly ||
			choices[2].Choice != v1.PlanChoice_PLAN_CHOICE_CLEAR_AND_IMPLEMENT || !choices[2].FullOnly {
			t.Fatalf("unexpected plan choices order/flags: %+v", choices)
		}
		ui.Commands["plan:s1"] = &SessionCommandRecord{
			Busy:                true,
			Status:              corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_PENDING,
			SubmittedPlanChoice: v1.PlanChoice_PLAN_CHOICE_KEEP_PLANNING,
			SubmittedSummary:    PlanChoiceLabel(v1.PlanChoice_PLAN_CHOICE_KEEP_PLANNING),
		}
		dockBusy := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, ui).GetDock()
		if !dockBusy.GetLocked() ||
			dockBusy.GetPlan().GetChoices()[0].GetLabel().GetKey() != text.KeyDockSubmitting ||
			dockBusy.GetCommand().GetResultText().GetKey() != text.KeyDockSubmitting {
			t.Fatalf("expected locked busy plan with submitting label and result_text, got %+v", dockBusy)
		}
		ui.Commands["plan:s1"] = &SessionCommandRecord{
			Busy:                true,
			Frozen:              true,
			Status:              corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_PENDING,
			SubmittedPlanChoice: v1.PlanChoice_PLAN_CHOICE_KEEP_PLANNING,
			SubmittedSummary:    PlanChoiceLabel(v1.PlanChoice_PLAN_CHOICE_KEEP_PLANNING),
		}
		dockRetryFrozen := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, ui).GetDock()
		if !dockRetryFrozen.GetLocked() || !dockRetryFrozen.GetCommand().GetBusy() ||
			dockRetryFrozen.GetCommand().GetFrozen() || dockRetryFrozen.GetCommand().GetFailed() ||
			dockRetryFrozen.GetCommand().GetResultText().GetKey() != text.KeyDockSubmitting {
			t.Fatalf("retrying frozen plan must prioritize busy over frozen/failed: %+v", dockRetryFrozen.GetCommand())
		}
		ui.Commands["plan:s1"] = &SessionCommandRecord{
			Status:              corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN,
			Frozen:              true,
			ErrorText:           text.Msg(text.KeyErrorsConnectionTimedOut),
			SubmittedPlanChoice: v1.PlanChoice_PLAN_CHOICE_IMPLEMENT,
		}
		dockFrozenErr := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, ui).GetDock()
		if !dockFrozenErr.GetCommand().GetFailed() || !dockFrozenErr.GetCommand().GetFrozen() ||
			dockFrozenErr.GetCommand().GetResultText().GetKey() != text.KeyErrorsConnectionTimedOut {
			t.Fatalf("frozen plan with ErrorText must surface specific reason, got %+v", dockFrozenErr.GetCommand())
		}
		ui.Commands["plan:s1"] = &SessionCommandRecord{
			Status:              corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN,
			Frozen:              true,
			SubmittedPlanChoice: v1.PlanChoice_PLAN_CHOICE_IMPLEMENT,
		}
		dockFrozenFallback := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, ui).GetDock()
		if dockFrozenFallback.GetCommand().GetResultText().GetKey() != text.KeyDockAndroidPlanUnknown {
			t.Fatalf("frozen plan without ErrorText must fall back to android_plan_unknown, got %+v", dockFrozenFallback.GetCommand())
		}
		in.Projection.Plan.Text = "plan v2"
		dock2 := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, NewSessionUIState()).GetDock()
		if dock1.GetFoldKey() == "" || dock1.GetFoldKey() == dock2.GetFoldKey() {
			t.Fatalf("plan update must change fold_key: %q vs %q", dock1.GetFoldKey(), dock2.GetFoldKey())
		}
	})

	t.Run("question_busy_and_frozen_unknown_result_text", func(t *testing.T) {
		in, st := onlineSnap(&projection.State{
			Questions: []*projection.PendingQuestion{{
				QuestionId: "q1",
				Request: &v1.QuestionAsked{
					QuestionId: "q1",
					Questions: []*v1.Question{{
						Header: "Scope",
						Text:   "Which package?",
						Options: []*v1.QuestionOption{
							{Label: "Core", Description: "Shared core"},
							{Label: "UI", Description: "Shell UI"},
						},
					}},
				},
			}},
		}, v1.Agent_AGENT_CLAUDE)
		ui := NewSessionUIState()
		ui.Commands["question:s1:q1#0"] = &SessionCommandRecord{
			Busy:                true,
			Status:              corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_PENDING,
			SubmittedOptionNums: []int32{1},
			SubmittedSummary:    text.Plain("Core"),
		}
		dockBusy := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, ui).GetDock()
		if !dockBusy.GetLocked() || !dockBusy.GetCommand().GetBusy() ||
			dockBusy.GetCommand().GetResultText().GetKey() != text.KeyDockSubmitting {
			t.Fatalf("busy single-select question must use dock.submitting, got %+v", dockBusy.GetCommand())
		}
		ui.Commands["question:s1:q1#0"] = &SessionCommandRecord{
			Status:              corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN,
			Frozen:              true,
			ErrorText:           text.Plain("连接超时"),
			SubmittedOptionNums: []int32{1},
			SubmittedSummary:    text.Plain("Core"),
		}
		dockFrozenErr := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, ui).GetDock()
		if !dockFrozenErr.GetCommand().GetFailed() || !dockFrozenErr.GetCommand().GetFrozen() ||
			dockFrozenErr.GetCommand().GetResultText().GetLiteral() != "连接超时" {
			t.Fatalf("frozen question with ErrorText must surface specific reason, got %+v", dockFrozenErr.GetCommand())
		}
		ui.Commands["question:s1:q1#0"] = &SessionCommandRecord{
			Status:              corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN,
			Frozen:              true,
			SubmittedOptionNums: []int32{1},
			SubmittedSummary:    text.Plain("Core"),
		}
		dockFrozenFallback := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, ui).GetDock()
		if dockFrozenFallback.GetCommand().GetResultText().GetKey() != text.KeyDockAndroidAnswerUnknown {
			t.Fatalf("frozen question without ErrorText must fall back to android_answer_unknown, got %+v", dockFrozenFallback.GetCommand())
		}
	})

}

func TestSessionBottomCardProjection(t *testing.T) {
	nowMs := int64(1_791_078_060_000)
	endedAtMs := nowMs - 120_000

	bodyKeys := func(txt *corev1.Text) []string {
		if txt == nil {
			return nil
		}
		if len(txt.Join) > 0 {
			out := make([]string, 0, len(txt.Join))
			for _, p := range txt.Join {
				out = append(out, p.Key)
			}
			return out
		}
		return []string{txt.Key}
	}

	cases := []struct {
		name         string
		exited       bool
		endedMs      int64
		online       bool
		unlinked     bool
		unknown      bool
		conn         lists.ConnectionKind
		controlLost  bool
		daemonOld    bool
		resumeRec    *SessionCommandRecord
		wantVisible  bool
		wantRunning  bool
		wantTitle    string
		wantBodyKeys []string
		wantAction   bool
		wantLabel    string
		wantPrimary  bool
		wantErrKey   string
	}{
		{
			name:        "live_online_hidden",
			online:      true,
			conn:        lists.ConnConnected,
			wantVisible: false,
		},
		{
			name:        "live_offline_connected_keeps_composer",
			online:      false,
			conn:        lists.ConnConnected,
			wantVisible: false,
		},
		{
			name:        "live_reachability_unknown_hidden",
			online:      false,
			unlinked:    true,
			unknown:     true,
			conn:        lists.ConnReconnecting,
			wantVisible: false,
		},
		{
			name:         "live_unlinked_disconnected_last_online",
			online:       true,
			unlinked:     true,
			conn:         lists.ConnOffline,
			wantVisible:  true,
			wantTitle:    text.KeyComposerIosConnectSend,
			wantBodyKeys: []string{text.KeySessionCutOffNote},
		},
		{
			name:         "live_unlinked_control_lost_computer_offline",
			online:       false,
			unlinked:     true,
			conn:         lists.ConnConnected,
			controlLost:  true,
			wantVisible:  true,
			wantTitle:    text.KeyErrorsRemoteControlExpiredControlAndNewUploadsArePaused,
			wantBodyKeys: []string{text.KeySessionCutOffNote},
		},
		{
			name:         "live_connected_but_the_computers_could_not_be_listed",
			online:       false,
			unlinked:     true,
			conn:         lists.ConnConnected,
			wantVisible:  true,
			wantTitle:    text.KeyComposerIosConnectSend,
			wantBodyKeys: []string{text.KeySessionCutOffNote},
		},
		{
			name:         "live_unlinked_says_nothing_of_the_computer",
			online:       false,
			unlinked:     true,
			conn:         lists.ConnOffline,
			wantVisible:  true,
			wantTitle:    text.KeyComposerIosConnectSend,
			wantBodyKeys: []string{text.KeySessionCutOffNote},
		},
		{
			name:         "ended_online_idle_with_time_includes_resume_note",
			exited:       true,
			endedMs:      endedAtMs,
			online:       true,
			conn:         lists.ConnConnected,
			wantVisible:  true,
			wantTitle:    text.KeySessionEnded,
			wantBodyKeys: []string{text.KeySessionResumeNote},
			wantAction:   true,
			wantLabel:    text.KeySessionResume,
			wantPrimary:  true,
		},
		{
			name:         "ended_online_idle_without_time_avoids_duplicate_ended",
			exited:       true,
			online:       true,
			conn:         lists.ConnConnected,
			wantVisible:  true,
			wantTitle:    text.KeySessionEnded,
			wantBodyKeys: []string{text.KeySessionResumeNote},
			wantAction:   true,
			wantLabel:    text.KeySessionResume,
			wantPrimary:  true,
		},
		{
			name:         "ended_offline_explains_offline_resume",
			exited:       true,
			endedMs:      endedAtMs,
			online:       false,
			conn:         lists.ConnConnected,
			wantVisible:  true,
			wantTitle:    text.KeySessionEnded,
			wantBodyKeys: []string{text.KeySessionOfflineResume},
		},
		{
			name:         "ended_unlinked_explains_connect_resume",
			exited:       true,
			endedMs:      endedAtMs,
			online:       true,
			unlinked:     true,
			conn:         lists.ConnOffline,
			wantVisible:  true,
			wantTitle:    text.KeySessionEnded,
			wantBodyKeys: []string{text.KeySessionConnectResume},
		},
		{
			name:         "ended_protocol_mismatch_explains_update",
			exited:       true,
			endedMs:      endedAtMs,
			online:       true,
			conn:         lists.ConnConnected,
			daemonOld:    true,
			wantVisible:  true,
			wantTitle:    text.KeySessionEnded,
			wantBodyKeys: []string{text.KeySessionUpdateComputer},
		},
		{
			name:         "ended_control_lost_explains_expired",
			exited:       true,
			endedMs:      endedAtMs,
			online:       true,
			conn:         lists.ConnConnected,
			controlLost:  true,
			wantVisible:  true,
			wantTitle:    text.KeySessionEnded,
			wantBodyKeys: []string{text.KeyErrorsRemoteControlExpiredControlAndNewUploadsArePaused},
		},
		{
			name:         "ended_resuming_pending_hides_action_and_error",
			exited:       true,
			endedMs:      endedAtMs,
			online:       true,
			conn:         lists.ConnConnected,
			resumeRec:    &SessionCommandRecord{Status: corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_PENDING, ErrorText: text.Plain("stale")},
			wantVisible:  true,
			wantRunning:  true,
			wantTitle:    text.KeySessionResuming,
			wantBodyKeys: []string{text.KeySessionReopenAgent},
		},
		{
			name:         "ended_resume_failed_online_shows_retry_secondary_and_error",
			exited:       true,
			endedMs:      endedAtMs,
			online:       true,
			conn:         lists.ConnConnected,
			resumeRec:    &SessionCommandRecord{Status: corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED, ErrorText: text.Plain("tmux error")},
			wantVisible:  true,
			wantTitle:    text.KeySessionEnded,
			wantBodyKeys: []string{text.KeySessionResumeNote},
			wantAction:   true,
			wantLabel:    text.KeySessionTryAgain,
			wantPrimary:  false,
			wantErrKey:   text.KeySessionResumeFailed,
		},
		{
			name:         "ended_resume_failed_offline_hides_button_keeps_error_and_offline_note",
			exited:       true,
			endedMs:      endedAtMs,
			online:       false,
			conn:         lists.ConnConnected,
			resumeRec:    &SessionCommandRecord{Status: corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED, ErrorCode: "failed"},
			wantVisible:  true,
			wantTitle:    text.KeySessionEnded,
			wantBodyKeys: []string{text.KeySessionOfflineResume},
			wantErrKey:   text.KeySessionResumeFailed,
		},
		{
			name:         "ended_resume_expired_blocks_button_surfaces_error",
			exited:       true,
			endedMs:      endedAtMs,
			online:       true,
			conn:         lists.ConnConnected,
			resumeRec:    &SessionCommandRecord{Status: corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN, Expired: true, ErrorText: text.Plain("expired")},
			wantVisible:  true,
			wantTitle:    text.KeySessionEnded,
			wantBodyKeys: []string{text.KeySessionResumeNote},
			wantErrKey:   text.KeySessionResumeFailed,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.Cal.NowMs = nowMs
			status := v1.SessionStatus_SESSION_STATUS_IDLE
			if tc.exited {
				status = v1.SessionStatus_SESSION_STATUS_EXITED
			}
			reach := tc.online
			unlinked := tc.unlinked
			m := &lists.Machine{
				ID:                  "m1",
				Online:              tc.online,
				Reachable:           &reach,
				Unlinked:            &unlinked,
				ReachabilityUnknown: tc.unknown,
				DaemonOutOfDate:     tc.daemonOld,
				Meta:                &v1.MachineMeta{Hostname: "Mac"},
			}
			var endedAt *timestamppb.Timestamp
			if tc.endedMs > 0 {
				endedAt = &timestamppb.Timestamp{Seconds: tc.endedMs / 1000, Nanos: int32((tc.endedMs % 1000) * 1_000_000)}
			}
			s := &lists.Session{
				ID:        "s1",
				MachineID: "m1",
				Info: &v1.Session{
					Id:      "s1",
					Cwd:     "/repo",
					Agent:   v1.Agent_AGENT_CLAUDE,
					Status:  status,
					EndedAt: endedAt,
				},
			}
			st.World.Machines = []*lists.Machine{m}
			st.World.Sessions = []*lists.Session{s}
			ui := &SessionUIState{Commands: map[string]*SessionCommandRecord{}}
			if tc.resumeRec != nil {
				ui.Commands["resume:s1"] = tc.resumeRec
			}
			vm := BuildSessionView(world.SessionSnapshot{
				Found:               true,
				LiveLoaded:          true,
				Conn:                tc.conn,
				Unlinked:            tc.unlinked,
				ReachabilityUnknown: tc.unknown,
				AccountControlLost:  tc.controlLost,
				Session:             s,
				Machine:             m,
			}, st, &corev1.SessionScreenRequest{SessionId: "s1"}, ui)

			card := vm.GetBottomCard()
			if card.GetVisible() != tc.wantVisible {
				t.Fatalf("visible = %v, want %v (card=%+v)", card.GetVisible(), tc.wantVisible, card)
			}
			if !tc.wantVisible {
				return
			}
			if card.GetRunning() != tc.wantRunning {
				t.Fatalf("running = %v, want %v", card.GetRunning(), tc.wantRunning)
			}
			if card.GetTitle().GetKey() != tc.wantTitle {
				t.Fatalf("title key = %q, want %q", card.GetTitle().GetKey(), tc.wantTitle)
			}
			gotBody := bodyKeys(card.GetBody())
			if len(gotBody) != len(tc.wantBodyKeys) {
				t.Fatalf("body keys = %v, want %v", gotBody, tc.wantBodyKeys)
			}
			for i := range gotBody {
				if gotBody[i] != tc.wantBodyKeys[i] {
					t.Fatalf("body keys[%d] = %q, want %q (all=%v)", i, gotBody[i], tc.wantBodyKeys[i], gotBody)
				}
			}
			if card.GetShowResumeAction() != tc.wantAction || card.GetResumeLabel().GetKey() != tc.wantLabel || card.GetResumePrimary() != tc.wantPrimary {
				t.Fatalf("action = (show=%v label=%q primary=%v), want (%v %q %v)",
					card.GetShowResumeAction(), card.GetResumeLabel().GetKey(), card.GetResumePrimary(),
					tc.wantAction, tc.wantLabel, tc.wantPrimary)
			}
			if card.GetErrorText().GetKey() != tc.wantErrKey {
				t.Fatalf("error key = %q, want %q", card.GetErrorText().GetKey(), tc.wantErrKey)
			}
		})
	}
}

func TestInputStateTimelineItems(t *testing.T) {
	cases := []struct {
		name            string
		status          v1.InputStatus
		reason          string
		preview         string
		wantNil         bool
		wantTone        corev1.SessionTrayTone
		wantCanRestore  bool
		wantCanTerminal bool
		wantSaid        []string // that it did not go, then why
	}{
		{
			name:    "canceled_non_exited_omitted",
			status:  v1.InputStatus_INPUT_STATUS_CANCELED,
			reason:  "user_canceled",
			preview: "never show me",
			wantNil: true,
		},
		{
			name:           "canceled_on_exit_with_preview",
			status:         v1.InputStatus_INPUT_STATUS_CANCELED,
			reason:         "exited",
			preview:        "unsent prompt",
			wantTone:       corev1.SessionTrayTone_SESSION_TRAY_TONE_RED,
			wantCanRestore: true,
			wantSaid:       []string{text.KeyQueueGroupFailed, text.KeySessionEnded},
		},
		{
			name:     "canceled_on_exit_without_preview",
			status:   v1.InputStatus_INPUT_STATUS_CANCELED,
			reason:   "exited",
			wantTone: corev1.SessionTrayTone_SESSION_TRAY_TONE_RED,
			wantSaid: []string{text.KeyQueueGroupFailed, text.KeySessionEnded},
		},
		{
			name:            "needs_terminal_with_reason_and_preview",
			status:          v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL,
			reason:          "write_failed",
			preview:         "rerun ci",
			wantTone:        corev1.SessionTrayTone_SESSION_TRAY_TONE_ORANGE,
			wantCanRestore:  true,
			wantCanTerminal: true,
			wantSaid:        []string{text.KeyQueueGroupUnsure, text.KeyComposerWriteFailed},
		},
		{
			name:            "needs_terminal_without_reason_or_preview",
			status:          v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL,
			wantTone:        corev1.SessionTrayTone_SESSION_TRAY_TONE_ORANGE,
			wantCanTerminal: true,
			wantSaid:        []string{text.KeyQueueGroupUnsure, text.KeyComposerNotWritten},
		},
		{
			name:           "failed_with_reason_and_preview",
			status:         v1.InputStatus_INPUT_STATUS_FAILED,
			reason:         "input_changed",
			preview:        "fix tests",
			wantTone:       corev1.SessionTrayTone_SESSION_TRAY_TONE_RED,
			wantCanRestore: true,
			wantSaid:       []string{text.KeyQueueGroupFailed, text.KeyComposerNotWritten},
		},
		{
			name:     "failed_without_reason_or_preview",
			status:   v1.InputStatus_INPUT_STATUS_FAILED,
			wantTone: corev1.SessionTrayTone_SESSION_TRAY_TONE_RED,
			wantSaid: []string{text.KeyQueueGroupFailed, text.KeySessionEnded},
		},
		{
			name:     "unconfirmed",
			status:   v1.InputStatus_INPUT_STATUS_UNCONFIRMED,
			preview:  "maybe sent",
			wantTone: corev1.SessionTrayTone_SESSION_TRAY_TONE_ORANGE,
			wantSaid: []string{text.KeyQueueGroupUnsure, text.KeyQueueUnconfirmedReason},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ip := &projection.InputProjection{
				RequestId: "req-" + tc.name,
				Status:    tc.status,
				Detail: &v1.InputState{
					RequestId: "req-" + tc.name,
					Status:    tc.status,
					Reason:    tc.reason,
					Text:      tc.preview,
				},
			}
			it := buildInputStateTimelineItem(ip, 10, "Claude Code")
			if tc.wantNil {
				if it != nil {
					t.Fatalf("expected nil item for %s, got %+v", tc.name, it)
				}
				return
			}
			got := it.GetInputState()
			if got == nil {
				t.Fatalf("expected non-nil input state item for %s", tc.name)
			}
			if got.Tone != tc.wantTone || got.CanRestore != tc.wantCanRestore || got.CanOpenTerminal != tc.wantCanTerminal {
				t.Fatalf("got tone %v, restore %v, terminal %v", got.Tone, got.CanRestore, got.CanOpenTerminal)
			}
			var said []string
			for _, part := range got.GetStatusText().GetJoin() {
				said = append(said, part.GetKey())
			}
			if !slices.Equal(said, tc.wantSaid) {
				t.Fatalf("it says %v, want %v", said, tc.wantSaid)
			}
		})
	}

	t.Run("unsent_on_exit_timeline_entry_sets_actions", func(t *testing.T) {
		st := NewState(nil)
		st.Cal.NowMs = 1_791_000_000_000
		reach := true
		m := &lists.Machine{ID: "m1", Online: true, Reachable: &reach}
		s := &lists.Session{
			ID:        "s1",
			MachineID: "m1",
			Info: &v1.Session{
				Id:     "s1",
				Cwd:    "/repo",
				Agent:  v1.Agent_AGENT_CLAUDE,
				Status: v1.SessionStatus_SESSION_STATUS_EXITED,
			},
		}
		st.World.Machines = []*lists.Machine{m}
		st.World.Sessions = []*lists.Session{s}
		events := []*v1.Event{
			{Seq: 1, Kind: &v1.Event_InputState{InputState: &v1.InputState{RequestId: "r-unsent", Status: v1.InputStatus_INPUT_STATUS_CANCELED, Reason: "exited", Text: "follow up"}}},
			{Seq: 2, Kind: &v1.Event_InputState{InputState: &v1.InputState{RequestId: "r-canceled", Status: v1.InputStatus_INPUT_STATUS_CANCELED, Text: "dropped"}}},
		}
		proj := &projection.State{
			Unsent: []*projection.UnsentInput{{Seq: 1, RequestId: "r-unsent"}},
			Inputs: []*projection.InputProjection{
				{
					RequestId: "r-unsent",
					LastSeq:   1,
					Status:    v1.InputStatus_INPUT_STATUS_CANCELED,
					Detail:    &v1.InputState{RequestId: "r-unsent", Status: v1.InputStatus_INPUT_STATUS_CANCELED, Reason: "exited", Text: "follow up"},
				},
				{
					RequestId: "r-canceled",
					LastSeq:   2,
					Status:    v1.InputStatus_INPUT_STATUS_CANCELED,
					Detail:    &v1.InputState{RequestId: "r-canceled", Status: v1.InputStatus_INPUT_STATUS_CANCELED, Text: "dropped"},
				},
			},
		}
		vm := BuildSessionView(world.SessionSnapshot{
			Found:      true,
			LiveLoaded: true,
			Conn:       lists.ConnConnected,
			Session:    s,
			Machine:    m,
			Events:     events,
			Projection: proj,
		}, st, &corev1.SessionScreenRequest{SessionId: "s1"}, nil)

		var notices []*corev1.SessionInputStateItem
		for _, it := range vm.GetTimeline().GetItems() {
			if stItem := it.GetInputState(); stItem != nil {
				notices = append(notices, stItem)
			}
		}
		if len(notices) != 1 {
			t.Fatalf("expected exactly 1 input state notice (non-exited canceled omitted), got %d: %+v", len(notices), notices)
		}
		if notices[0].Tone != corev1.SessionTrayTone_SESSION_TRAY_TONE_RED || !notices[0].CanRestore || notices[0].CanOpenTerminal || notices[0].Preview != "follow up" {
			t.Fatalf("unexpected unsent notice: %+v", notices[0])
		}
	})
}

func TestToolGroupStatusAndRunningToolMeta(t *testing.T) {
	t.Run("tool_group_status", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			statuses []corev1.SessionToolStatus
			want     corev1.SessionToolStatus
		}{
			{"all_ok", []corev1.SessionToolStatus{corev1.SessionToolStatus_SESSION_TOOL_STATUS_OK, corev1.SessionToolStatus_SESSION_TOOL_STATUS_OK}, corev1.SessionToolStatus_SESSION_TOOL_STATUS_OK},
			{"with_error", []corev1.SessionToolStatus{corev1.SessionToolStatus_SESSION_TOOL_STATUS_OK, corev1.SessionToolStatus_SESSION_TOOL_STATUS_ERROR}, corev1.SessionToolStatus_SESSION_TOOL_STATUS_ERROR},
			{"with_denied", []corev1.SessionToolStatus{corev1.SessionToolStatus_SESSION_TOOL_STATUS_OK, corev1.SessionToolStatus_SESSION_TOOL_STATUS_DENIED}, corev1.SessionToolStatus_SESSION_TOOL_STATUS_ERROR},
			{"with_unconfirmed", []corev1.SessionToolStatus{corev1.SessionToolStatus_SESSION_TOOL_STATUS_OK, corev1.SessionToolStatus_SESSION_TOOL_STATUS_UNCONFIRMED}, corev1.SessionToolStatus_SESSION_TOOL_STATUS_RUNNING},
			{"error_beats_running", []corev1.SessionToolStatus{corev1.SessionToolStatus_SESSION_TOOL_STATUS_BACKGROUND, corev1.SessionToolStatus_SESSION_TOOL_STATUS_ERROR}, corev1.SessionToolStatus_SESSION_TOOL_STATUS_ERROR},
		} {
			calls := make([]*corev1.SessionToolCallItem, len(tc.statuses))
			for i, s := range tc.statuses {
				calls[i] = &corev1.SessionToolCallItem{CallId: "c", Status: s}
			}
			grp := buildToolGroupItem(calls)
			if grp.GetStatus() != tc.want {
				t.Fatalf("%s: group status = %v, want %v", tc.name, grp.GetStatus(), tc.want)
			}
		}
	})

	t.Run("decided_call_still_running_is_one_row", func(t *testing.T) {
		// The same command must not also stand as a decision note, and a denied
		// one must not keep spinning until the CLI reports it back.
		for _, tc := range []struct {
			name     string
			decision v1.ApprovalDecision
			digest   string
			before   []*v1.Event // what the session holds ahead of the running call
			items    int
			status   corev1.SessionToolStatus
		}{
			{"allowed", v1.ApprovalDecision_APPROVAL_DECISION_ALLOW, "d1", nil, 1, corev1.SessionToolStatus_SESSION_TOOL_STATUS_RUNNING},
			{"denied", v1.ApprovalDecision_APPROVAL_DECISION_DENY, "d1", nil, 1, corev1.SessionToolStatus_SESSION_TOOL_STATUS_DENIED},
			{"timed_out", v1.ApprovalDecision_APPROVAL_DECISION_TIMEOUT, "d1", nil, 1, corev1.SessionToolStatus_SESSION_TOOL_STATUS_DENIED},
			{"another_call", v1.ApprovalDecision_APPROVAL_DECISION_DENY, "d2", nil, 2, corev1.SessionToolStatus_SESSION_TOOL_STATUS_RUNNING},
			// Allowed once and finished, asked again and denied: the newest request is the one.
			{"same_command_again", v1.ApprovalDecision_APPROVAL_DECISION_DENY, "d1", []*v1.Event{
				{Seq: 1, Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "old", ToolName: "Bash", Command: "touch a", InputDigest: "d1"}}},
				{Seq: 2, Kind: &v1.Event_ToolCall{ToolCall: &v1.ToolCall{CallId: "c0", Title: "touch a", ItemType: "Bash", InputDigest: "d1"}}},
			}, 3, corev1.SessionToolStatus_SESSION_TOOL_STATUS_DENIED},
		} {
			s := &lists.Session{ID: "s1", MachineID: "m1", Info: &v1.Session{Id: "s1", Agent: v1.Agent_AGENT_CLAUDE, Status: v1.SessionStatus_SESSION_STATUS_RUNNING}}
			m := &lists.Machine{ID: "m1", Online: true}
			st := NewState(&world.State{World: lists.World{Connection: lists.ConnConnected, Machines: []*lists.Machine{m}, Sessions: []*lists.Session{s}}})
			vm := BuildSessionView(world.SessionSnapshot{
				Found: true, LiveLoaded: true, Conn: lists.ConnConnected, Session: s, Machine: m,
				Events: append(tc.before,
					&v1.Event{Seq: 11, Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{CallId: "c1", Title: "touch a", ItemType: "Bash", InputDigest: "d1"}}},
					&v1.Event{Seq: 12, Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "ap1", ToolName: "Bash", Command: "touch a", InputDigest: tc.digest}}},
				),
				Projection: &projection.State{
					Running: true,
					Tools:   []*projection.RunningTool{{Seq: 11, CallId: "c1", Title: "touch a", ItemType: "Bash", InputDigest: "d1"}},
					Resolved: map[string]*projection.ResolvedApproval{
						"ap1": {Decision: tc.decision, Message: "no"},
						"old": {Decision: v1.ApprovalDecision_APPROVAL_DECISION_ALLOW},
					},
				},
			}, st, &corev1.SessionScreenRequest{SessionId: "s1"}, nil)
			items := vm.GetTimeline().GetItems()
			if len(items) != tc.items {
				t.Fatalf("%s: %d items, want %d: %v", tc.name, len(items), tc.items, items)
			}
			var call *corev1.SessionToolCallItem
			for _, it := range items {
				if c := it.GetToolCall(); c.GetCallId() == "c1" {
					call = c
				}
			}
			if call.GetStatus() != tc.status {
				t.Fatalf("%s: status = %v, want %v", tc.name, call.GetStatus(), tc.status)
			}
			if denied := tc.status == corev1.SessionToolStatus_SESSION_TOOL_STATUS_DENIED; denied != (call.GetMeta() != nil) {
				t.Fatalf("%s: meta = %v", tc.name, call.GetMeta())
			}
			// A reason stands in full under the command. Nobody gave one when time ran out.
			if tc.name == "denied" && !proto.Equal(call.GetNote(), call.GetMeta()) {
				t.Fatalf("denied: note = %v, want the whole decision", call.GetNote())
			}
			if tc.name == "timed_out" && (call.GetMeta().GetKey() != text.KeyApprovalTimedOut || call.GetNote() != nil) {
				t.Fatalf("timed out: meta = %v, note = %v", call.GetMeta(), call.GetNote())
			}
		}
	})

	t.Run("an_earlier_turns_denial_stays_with_its_turn", func(t *testing.T) {
		// Denied last turn, now running without a question: it runs, and the
		// old note stays where it was.
		s := &lists.Session{ID: "s1", MachineID: "m1", Info: &v1.Session{Id: "s1", Agent: v1.Agent_AGENT_CLAUDE, Status: v1.SessionStatus_SESSION_STATUS_RUNNING}}
		m := &lists.Machine{ID: "m1", Online: true}
		st := NewState(&world.State{World: lists.World{Connection: lists.ConnConnected, Machines: []*lists.Machine{m}, Sessions: []*lists.Session{s}}})
		vm := BuildSessionView(world.SessionSnapshot{
			Found: true, LiveLoaded: true, Conn: lists.ConnConnected, Session: s, Machine: m,
			Events: []*v1.Event{
				{Seq: 1, Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "old", ToolName: "Bash", Command: "touch a", InputDigest: "d1"}}},
				{Seq: 2, Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{}}},
				{Seq: 3, Kind: &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}},
				{Seq: 4, Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{CallId: "c1", Title: "touch a", ItemType: "Bash", InputDigest: "d1"}}},
			},
			Projection: &projection.State{
				Running:  true,
				Tools:    []*projection.RunningTool{{Seq: 4, CallId: "c1", Title: "touch a", ItemType: "Bash", InputDigest: "d1"}},
				Resolved: map[string]*projection.ResolvedApproval{"old": {Decision: v1.ApprovalDecision_APPROVAL_DECISION_DENY}},
			},
		}, st, &corev1.SessionScreenRequest{SessionId: "s1"}, nil)
		var notes int
		for _, it := range vm.GetTimeline().GetItems() {
			if it.GetNote().GetKind() == corev1.SessionNoteKind_SESSION_NOTE_KIND_APPROVAL {
				notes++
			}
			if c := it.GetToolCall(); c != nil && c.GetStatus() != corev1.SessionToolStatus_SESSION_TOOL_STATUS_RUNNING {
				t.Fatalf("the running call reads as %v", c.GetStatus())
			}
		}
		if notes != 1 {
			t.Fatalf("%d approval notes, want the old one", notes)
		}
	})

	t.Run("running_tool_meta_and_frozen", func(t *testing.T) {
		base := int64(1_791_078_060_000)
		buildRunning := func(nowMs int64, online bool, offlineSinceMs int64, sinceMs int64, hasApproval bool) *corev1.SessionToolCallItem {
			s := &lists.Session{ID: "s1", MachineID: "m1", Info: &v1.Session{Id: "s1", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING}}
			m := &lists.Machine{ID: "m1", Online: online, LastSeenMs: offlineSinceMs}
			st := NewState(&world.State{
				World: lists.World{Connection: lists.ConnConnected, Machines: []*lists.Machine{m}, Sessions: []*lists.Session{s}},
				Cal:   lists.Calendar{NowMs: nowMs},
			})
			proj := &projection.State{
				Running: true,
				Tools:   []*projection.RunningTool{{Seq: 1, CallId: "c1", Kind: v1.ToolKind_TOOL_KIND_COMMAND, Title: "sleep 10", SinceMs: sinceMs}},
			}
			if hasApproval {
				proj.Approvals = []*projection.PendingApproval{{ApprovalId: "ap1", Request: &v1.ApprovalRequested{ApprovalId: "ap1", Command: "sleep 10"}}}
			}
			vm := BuildSessionView(world.SessionSnapshot{
				Found:      true,
				LiveLoaded: true,
				Conn:       lists.ConnConnected,
				Session:    s,
				Machine:    m,
				Events:     []*v1.Event{{Seq: 1, Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{CallId: "c1", Title: "sleep 10"}}}},
				Projection: proj,
			}, st, &corev1.SessionScreenRequest{SessionId: "s1"}, nil)
			for _, it := range vm.GetTimeline().GetItems() {
				if tc := it.GetToolCall(); tc != nil {
					return tc
				}
			}
			t.Fatalf("expected running tool item")
			return nil
		}

		// 0s & 2s must NOT hide (<3s iOS bug fixed) and must format with tools.elapsed.
		tc0 := buildRunning(base, true, 0, base, false)
		if tc0.GetRunningFrozen() || tc0.GetMeta().GetKey() != text.KeyToolsElapsed || tc0.GetMeta().GetArgs()[0].GetStrValue() != "0:00" {
			t.Fatalf("0s running tool = frozen:%v meta:%+v", tc0.GetRunningFrozen(), tc0.GetMeta())
		}
		tc2 := buildRunning(base+2_000, true, 0, base, false)
		if tc2.GetMeta().GetArgs()[0].GetStrValue() != "0:02" {
			t.Fatalf("2s running tool = %+v", tc2.GetMeta())
		}
		tcHr := buildRunning(base+3_723_000, true, 0, base, false)
		if tcHr.GetMeta().GetArgs()[0].GetStrValue() != "1:02:03" {
			t.Fatalf("1h02m03s running tool = %+v", tcHr.GetMeta())
		}
		// Awaiting approval replaces timer with list_state.approval.
		tcAp := buildRunning(base+5_000, true, 0, base, true)
		if tcAp.GetRunningFrozen() || tcAp.GetMeta().GetKey() != text.KeyListStateApproval {
			t.Fatalf("awaiting approval tool = frozen:%v meta:%+v", tcAp.GetRunningFrozen(), tcAp.GetMeta())
		}
		// Offline freezes elapsed at offlineSinceMs and wraps with tools.elapsed_sync.
		tcFrz := buildRunning(base+50_000, false, base+5_000, base, false)
		if !tcFrz.GetRunningFrozen() || tcFrz.GetMeta().GetKey() != text.KeyToolsElapsedSync {
			t.Fatalf("offline frozen tool = frozen:%v meta:%+v", tcFrz.GetRunningFrozen(), tcFrz.GetMeta())
		}
		// Offline with no sinceMs uses tools.waiting_sync.
		tcNoSince := buildRunning(base+50_000, false, base+5_000, 0, false)
		if !tcNoSince.GetRunningFrozen() || tcNoSince.GetMeta().GetKey() != text.KeyToolsWaitingSync {
			t.Fatalf("offline no-since tool = frozen:%v meta:%+v", tcNoSince.GetRunningFrozen(), tcNoSince.GetMeta())
		}
	})
}

func TestTimelineAllSharedFilesIncludesQuietScheduledGroup(t *testing.T) {
	baseSec := int64(1_791_076_200)
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: (baseSec + 600) * 1000, TodayStartMs: baseSec * 1000}
	m := &lists.Machine{
		ID:     "m1",
		Online: true,
		Meta:   &v1.MachineMeta{Capabilities: &v1.MachineCapabilities{SharedFiles: true}},
	}
	ls := &lists.Session{
		ID:        "s1",
		MachineID: "m1",
		Info: &v1.Session{
			Id:              "s1",
			Agent:           v1.Agent_AGENT_CODEX,
			Status:          v1.SessionStatus_SESSION_STATUS_RUNNING,
			ScheduledTaskId: "task-1",
		},
	}
	st.World.Machines = []*lists.Machine{m}
	st.World.Sessions = []*lists.Session{ls}

	quietOrigin := func(runID string) *v1.Origin {
		return &v1.Origin{Kind: v1.OriginKind_ORIGIN_KIND_SYSTEM, ScheduledTaskId: "task-1", ScheduledRunId: runID}
	}
	events := []*v1.Event{
		// Quiet run 1 with a shared file.
		{Seq: 1, SessionId: "s1", Origin: quietOrigin("run-1"), Time: &timestamppb.Timestamp{Seconds: baseSec + 10}, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "check 1"}}},
		{Seq: 2, SessionId: "s1", Time: &timestamppb.Timestamp{Seconds: baseSec + 12}, Kind: &v1.Event_ToolCall{ToolCall: &v1.ToolCall{
			CallId: "c1", Title: "share",
			SharedFiles: []*v1.SharedFile{{FileId: "sf-quiet", Name: "report.pdf", SizeBytes: 1200}},
		}}},
		{Seq: 3, SessionId: "s1", Time: &timestamppb.Timestamp{Seconds: baseSec + 15}, Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{Outcome: v1.TurnOutcome_TURN_OUTCOME_COMPLETED, ScheduledTaskId: "task-1", ScheduledRunId: "run-1"}}},
		// Quiet run 2 (two contiguous quiet runs fold into a quiet_scheduled_group).
		{Seq: 4, SessionId: "s1", Origin: quietOrigin("run-2"), Time: &timestamppb.Timestamp{Seconds: baseSec + 60}, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "check 2"}}},
		{Seq: 5, SessionId: "s1", Time: &timestamppb.Timestamp{Seconds: baseSec + 65}, Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{Outcome: v1.TurnOutcome_TURN_OUTCOME_COMPLETED, ScheduledTaskId: "task-1", ScheduledRunId: "run-2"}}},
		// Normal turn with a top-level shared file.
		{Seq: 6, SessionId: "s1", Time: &timestamppb.Timestamp{Seconds: baseSec + 120}, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "normal"}}},
		{Seq: 7, SessionId: "s1", Time: &timestamppb.Timestamp{Seconds: baseSec + 125}, Kind: &v1.Event_ToolCall{ToolCall: &v1.ToolCall{
			CallId: "c2", Title: "share2",
			SharedFiles: []*v1.SharedFile{{FileId: "sf-top", Name: "notes.txt", SizeBytes: 42}},
		}}},
	}
	in := world.SessionSnapshot{
		Found:      true,
		LiveLoaded: true,
		Conn:       lists.ConnConnected,
		Session:    ls,
		Machine:    m,
		Loaded:     true,
		EventRev:   1,
		Events:     events,
		Projection: projection.Derive(events, v1.Agent_AGENT_CODEX),
	}
	ui := NewSessionUIState()
	req := &corev1.SessionScreenRequest{SessionId: "s1", Window: &corev1.SessionWindowRequest{Limit: 80}}

	// Verify both cold build and cached build populate all_shared_files including collapsed quiet_scheduled_group.
	for pass := 1; pass <= 2; pass++ {
		vm := BuildSessionView(in, st, req, ui)
		var sawCollapsedGroup bool
		for _, it := range vm.GetTimeline().GetItems() {
			if q := it.GetQuietScheduledGroup(); q != nil && !q.GetExpanded() {
				sawCollapsedGroup = true
			}
		}
		if !sawCollapsedGroup {
			t.Fatalf("pass %d: expected a collapsed quiet_scheduled_group in timeline items", pass)
		}
		all := vm.GetTimeline().GetAllSharedFiles()
		if len(all) != 2 || all[0].GetFileId() != "sf-quiet" || all[1].GetFileId() != "sf-top" {
			t.Fatalf("pass %d: expected all_shared_files=[sf-quiet, sf-top], got %+v", pass, all)
		}
	}
}

func TestPlanRecoveryLayout(t *testing.T) {
	cases := []struct {
		name          string
		online        bool
		rec           *SessionCommandRecord
		wantLayout    corev1.PlanRecoveryLayout
		wantShowRetry bool
		wantRetryEn   bool
		wantShowAband bool
		wantAbandEn   bool
	}{
		{
			name:       "idle_not_failed",
			online:     true,
			wantLayout: corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_UNSPECIFIED,
		},
		{
			name:   "pending_busy",
			online: true,
			rec: &SessionCommandRecord{
				Status: corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_PENDING,
				Busy:   true,
			},
			wantLayout: corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_UNSPECIFIED,
		},
		{
			name:   "failed_retry_only_online_inline",
			online: true,
			rec: &SessionCommandRecord{
				Status:    corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED,
				ErrorCode: "network_error",
			},
			wantLayout:    corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_INLINE_ACTION,
			wantShowRetry: true,
			wantRetryEn:   true,
		},
		{
			name:   "failed_retry_only_offline_inline_disabled",
			online: false,
			rec: &SessionCommandRecord{
				Status:    corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED,
				ErrorCode: "network_error",
			},
			wantLayout:    corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_INLINE_ACTION,
			wantShowRetry: true,
			wantRetryEn:   false,
		},
		{
			name:   "failed_expired_abandon_only_inline",
			online: false,
			rec: &SessionCommandRecord{
				Status:  corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN,
				Frozen:  true,
				Expired: true,
			},
			wantLayout:    corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_INLINE_ACTION,
			wantShowAband: true,
			wantAbandEn:   true,
		},
		{
			name:   "failed_unknown_both_online_action_row",
			online: true,
			rec: &SessionCommandRecord{
				Status: corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN,
				Frozen: true,
			},
			wantLayout:    corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_ACTION_ROW,
			wantShowRetry: true,
			wantRetryEn:   true,
			wantShowAband: true,
			wantAbandEn:   true,
		},
		{
			name:   "failed_unknown_both_offline_retry_disabled",
			online: false,
			rec: &SessionCommandRecord{
				Status: corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN,
				Frozen: true,
			},
			wantLayout:    corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_ACTION_ROW,
			wantShowRetry: true,
			wantRetryEn:   false,
			wantShowAband: true,
			wantAbandEn:   true,
		},
		{
			name:   "failed_banner_only_no_actions",
			online: true,
			rec: &SessionCommandRecord{
				Status:    corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_IDLE,
				Frozen:    true,
				ErrorCode: "rejected",
			},
			wantLayout: corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_BANNER_ONLY,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			m := &lists.Machine{ID: "m1", Online: tc.online, Meta: &v1.MachineMeta{Hostname: "Mac"}}
			ls := &lists.Session{
				ID:        "s-plan",
				MachineID: "m1",
				Info: &v1.Session{
					Id:     "s-plan",
					Agent:  v1.Agent_AGENT_CLAUDE,
					Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
				},
			}
			st.World.Machines = []*lists.Machine{m}
			st.World.Sessions = []*lists.Session{ls}
			events := []*v1.Event{
				{Seq: 1, SessionId: "s-plan", Kind: &v1.Event_PlanProposed{PlanProposed: &v1.PlanProposed{Text: "# Plan\n1. Do work"}}},
			}
			conn := lists.ConnConnected
			if !tc.online {
				conn = lists.ConnOffline
			}
			in := world.SessionSnapshot{
				Found:      true,
				LiveLoaded: true,
				Conn:       conn,
				Session:    ls,
				Machine:    m,
				Loaded:     true,
				EventRev:   1,
				Events:     events,
				Projection: projection.Derive(events, v1.Agent_AGENT_CLAUDE),
			}
			ui := NewSessionUIState()
			if tc.rec != nil {
				ui.Commands["plan:s-plan"] = tc.rec
			}
			vm := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s-plan"}, ui)
			plan := vm.GetDock().GetPlan()
			if plan == nil {
				t.Fatal("expected plan dock")
			}
			if plan.RecoveryLayout != tc.wantLayout ||
				plan.ShowRetry != tc.wantShowRetry ||
				plan.RetryEnabled != tc.wantRetryEn ||
				plan.ShowAbandon != tc.wantShowAband ||
				plan.AbandonEnabled != tc.wantAbandEn {
				t.Fatalf("got layout=%v retry=(%v,%v) abandon=(%v,%v); want layout=%v retry=(%v,%v) abandon=(%v,%v)",
					plan.RecoveryLayout, plan.ShowRetry, plan.RetryEnabled, plan.ShowAbandon, plan.AbandonEnabled,
					tc.wantLayout, tc.wantShowRetry, tc.wantRetryEn, tc.wantShowAband, tc.wantAbandEn)
			}
		})
	}

	// Direct edge cases for applyPlanRecovery (empty message / empty slotKey).
	edgeCases := []struct {
		name          string
		cmd           *corev1.SessionCommandState
		canSend       bool
		wantLayout    corev1.PlanRecoveryLayout
		wantShowRetry bool
		wantRetryEn   bool
		wantShowAband bool
		wantAbandEn   bool
	}{
		{
			name:          "no_message_retry_only_uses_action_row",
			cmd:           &corev1.SessionCommandState{Failed: true, SlotKey: "plan:s1", CanRetry: true},
			canSend:       true,
			wantLayout:    corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_ACTION_ROW,
			wantShowRetry: true,
			wantRetryEn:   true,
		},
		{
			name:       "no_message_no_actions_unspecified",
			cmd:        &corev1.SessionCommandState{Failed: true, SlotKey: "plan:s1"},
			canSend:    true,
			wantLayout: corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_UNSPECIFIED,
		},
		{
			name:       "empty_slot_key_blocks_actions_keeps_banner",
			cmd:        &corev1.SessionCommandState{Failed: true, CanRetry: true, CanAbandon: true, ResultText: &corev1.Text{Literal: "err"}},
			canSend:    true,
			wantLayout: corev1.PlanRecoveryLayout_PLAN_RECOVERY_LAYOUT_BANNER_ONLY,
		},
	}
	for _, tc := range edgeCases {
		t.Run(tc.name, func(t *testing.T) {
			var p corev1.SessionPlanDockView
			applyPlanRecovery(&p, tc.cmd, tc.canSend)
			if p.RecoveryLayout != tc.wantLayout ||
				p.ShowRetry != tc.wantShowRetry ||
				p.RetryEnabled != tc.wantRetryEn ||
				p.ShowAbandon != tc.wantShowAband ||
				p.AbandonEnabled != tc.wantAbandEn {
				t.Fatalf("got layout=%v retry=(%v,%v) abandon=(%v,%v); want layout=%v retry=(%v,%v) abandon=(%v,%v)",
					p.RecoveryLayout, p.ShowRetry, p.RetryEnabled, p.ShowAbandon, p.AbandonEnabled,
					tc.wantLayout, tc.wantShowRetry, tc.wantRetryEn, tc.wantShowAband, tc.wantAbandEn)
			}
		})
	}
}

func TestTimelineCacheViewerImagesHeaderKeyAndSliceIsolation(t *testing.T) {
	baseSec := int64(1_760_000_000)
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: (baseSec + 30) * 1000, TodayStartMs: baseSec * 1000}
	m := &lists.Machine{ID: "m1", Online: true, Meta: &v1.MachineMeta{Capabilities: &v1.MachineCapabilities{SharedFiles: true}}}
	ls := &lists.Session{
		ID:        "s1",
		MachineID: "m1",
		Info: &v1.Session{
			Id:     "s1",
			Title:  "Alpha",
			Agent:  v1.Agent_AGENT_CODEX,
			Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
		},
	}
	st.World.Machines = []*lists.Machine{m}
	st.World.Sessions = []*lists.Session{ls}
	events := []*v1.Event{
		{Seq: 1, SessionId: "s1", Time: &timestamppb.Timestamp{Seconds: baseSec + 10}, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{
			Text:   "hi",
			Images: []*v1.ImageRef{{ImageId: "img-1", Path: "/tmp/a.png", Format: v1.ImageFormat_IMAGE_FORMAT_PNG, Sync: v1.ImageSync_IMAGE_SYNC_SYNCED}},
		}}},
		{Seq: 2, SessionId: "s1", Time: &timestamppb.Timestamp{Seconds: baseSec + 12}, Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{
			CallId: "c1", Title: "ls", Kind: v1.ToolKind_TOOL_KIND_COMMAND,
		}}},
		{Seq: 3, SessionId: "s1", Time: &timestamppb.Timestamp{Seconds: baseSec + 13}, Kind: &v1.Event_ToolCall{ToolCall: &v1.ToolCall{
			CallId: "c2", Title: "share",
			SharedFiles: []*v1.SharedFile{{FileId: "sf-1", Name: "out.txt", SizeBytes: 10}},
		}}},
	}
	in := world.SessionSnapshot{
		Found:      true,
		LiveLoaded: true,
		Conn:       lists.ConnConnected,
		Session:    ls,
		Machine:    m,
		Loaded:     true,
		EventRev:   1,
		Events:     events,
		Projection: projection.Derive(events, v1.Agent_AGENT_CODEX),
	}
	ui := NewSessionUIState()
	req := &corev1.SessionScreenRequest{SessionId: "s1", Window: &corev1.SessionWindowRequest{Limit: 80}}

	vm1 := BuildSessionView(in, st, req, ui)
	if ui.timeline == nil || !ui.timeline.viewerImagesValid || len(ui.timeline.allSharedFiles) != 1 {
		t.Fatalf("expected timelineCache populated with viewerImages and allSharedFiles")
	}
	// Cached rawItems must not be mutated by populateRunningToolMeta.
	for _, raw := range ui.timeline.rawItems {
		if tc := raw.GetToolCall(); tc.GetStatus() == corev1.SessionToolStatus_SESSION_TOOL_STATUS_RUNNING && tc.GetMeta() != nil {
			t.Fatalf("rawItems tool call mutated in place: %+v", tc.GetMeta())
		}
	}
	img1 := vm1.GetTimeline().GetViewerImages()[0]

	// Cache hit with same title reuses cached viewerImages slice element, and updates running clock cleanly.
	st.Cal.NowMs = (baseSec + 90) * 1000
	vm2 := BuildSessionView(in, st, req, ui)
	if vm2.GetTimeline().GetViewerImages()[0] != img1 {
		t.Fatalf("expected cached viewerImages reuse when header title unchanged")
	}
	for _, raw := range ui.timeline.rawItems {
		if tc := raw.GetToolCall(); tc.GetStatus() == corev1.SessionToolStatus_SESSION_TOOL_STATUS_RUNNING && tc.GetMeta() != nil {
			t.Fatalf("rawItems mutated on cache hit: %+v", tc.GetMeta())
		}
	}

	// Changing header title invalidates viewerImages cache even when timelineCacheKey matches.
	ls.Info.Title = "Beta"
	vm3 := BuildSessionView(in, st, req, ui)
	img3 := vm3.GetTimeline().GetViewerImages()[0]
	if img3 == img1 {
		t.Fatalf("expected viewerImages recomputed when header title changed")
	}
	if !strings.Contains(img3.GetMetaText().String(), "Beta") {
		t.Fatalf("expected updated header title 'Beta' in viewer image MetaText, got %+v", img3.GetMetaText())
	}
}

func TestBuildSessionHeaderPrefersProjectionForkSourceTitle(t *testing.T) {
	st := NewState(nil)
	m := &lists.Machine{ID: "m1", Online: true, Meta: &v1.MachineMeta{}}
	ls := &lists.Session{
		ID:        "s2",
		MachineID: "m1",
		Info: &v1.Session{
			Id:         "s2",
			Agent:      v1.Agent_AGENT_CODEX,
			ForkedFrom: "s1",
		},
	}
	st.World.Machines = []*lists.Machine{m}
	st.World.Sessions = []*lists.Session{ls}
	in := world.SessionSnapshot{
		Found:   true,
		Session: ls,
		Machine: m,
		Projection: &projection.State{
			ForkSourceTitles: map[string]string{"s1": "From Projection"},
		},
		Events: []*v1.Event{
			{Seq: 1, Kind: &v1.Event_SessionForked{SessionForked: &v1.SessionForked{SourceSessionId: "s1", SourceTitle: "From Event"}}},
		},
	}
	vm := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s2"}, NewSessionUIState())
	if vm.GetHeader().GetForkedFromTitle().GetLiteral() != "From Projection" {
		t.Fatalf("expected ForkedFromTitle from Projection, got %q", vm.GetHeader().GetForkedFromTitle().GetLiteral())
	}
}

func TestCompareStripTasksRFC3339Offsets(t *testing.T) {
	earlyUTC := schedule.TaskEntry{MachineID: "m1", Task: &schedule.Task{ID: "t-early", NextRunAt: "2026-12-12T08:00:00+08:00"}} // 00:00Z
	laterUTC := schedule.TaskEntry{MachineID: "m1", Task: &schedule.Task{ID: "t-later", NextRunAt: "2026-12-12T01:00:00Z"}}      // 01:00Z
	empty := schedule.TaskEntry{MachineID: "m1", Task: &schedule.Task{ID: "t-empty", NextRunAt: ""}}

	if compareStripTasks(earlyUTC, laterUTC) >= 0 {
		t.Fatalf("expected 08:00+08:00 (00:00Z) to sort before 01:00Z")
	}
	if compareStripTasks(laterUTC, empty) >= 0 {
		t.Fatalf("expected scheduled NextRunAt to sort before empty NextRunAt")
	}
}

func TestDSTExactQuietFoldingAndCalendarDayFormatting(t *testing.T) {
	// America/Los_Angeles:
	//   Nov 2, 2025 09:00 UTC -> PST (-480) = 1762074000000
	//   Mar 8, 2026 10:00 UTC -> PDT (-420) = 1772964000000
	//   Jul 15, 2026 19:00 UTC (summer PDT NowMs) = 1784142000000
	//   Jan 15, 2026 22:00 PST = Jan 16 06:00 UTC = 1768543200000
	//   Jan 15, 2026 23:30 PST = Jan 16 07:30 UTC = 1768548600000 (00:30 Jan 16 under buggy -420)
	const (
		novTransitionMs int64 = 1762074000000
		marTransitionMs int64 = 1772964000000
		summerNowMs     int64 = 1784142000000
		winter2200PST   int64 = 1768543200000
		winter2330PST   int64 = 1768548600000
	)
	cal := lists.Calendar{
		NowMs:            summerNowMs,
		NowYear:          2026,
		UTCOffsetMinutes: -420,
		HasUTCOffset:     true,
		TZTransitions: []lists.TZTransition{
			{AtMs: novTransitionMs, OffsetMinutes: -480},
			{AtMs: marTransitionMs, OffsetMinutes: -420},
		},
	}

	// 1. formatCalendarDay must format 2026-01-15 23:30 PST as Jan 15 (not Jan 16).
	gotDay := formatCalendarDay(winter2330PST, cal)
	if gotDay == nil || gotDay.Key != text.KeyTimeMonthDay {
		t.Fatalf("formatCalendarDay = %+v, want KeyTimeMonthDay", gotDay)
	}
	var monthArg, dayArg int64
	for _, a := range gotDay.Args {
		switch a.Name {
		case "month":
			monthArg = a.GetIntValue()
		case "day":
			dayArg = a.GetIntValue()
		}
	}
	if monthArg != 1 || dayArg != 15 {
		t.Fatalf("formatCalendarDay args = month=%d day=%d, want 1/15", monthArg, dayArg)
	}

	// 2. Two winter quiet scheduled turns at 22:00 PST and 23:30 PST viewed during summer PDT
	//    must fold into a single QuietScheduledGroup because both occurred on Jan 15 local time.
	st := NewState(nil)
	st.Cal = cal
	ls := &lists.Session{
		ID:        "s-dst",
		MachineID: "m1",
		Info:      &v1.Session{Id: "s-dst", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_IDLE},
	}
	events := []*v1.Event{
		{Seq: 1, SessionId: "s-dst", Time: &timestamppb.Timestamp{Seconds: winter2200PST / 1000}, Origin: &v1.Origin{ScheduledTaskId: "t1", ScheduledRunId: "r1"}, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "check 1"}}},
		{Seq: 2, SessionId: "s-dst", Time: &timestamppb.Timestamp{Seconds: winter2200PST/1000 + 5}, Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "ok 1"}}},
		{Seq: 3, SessionId: "s-dst", Time: &timestamppb.Timestamp{Seconds: winter2200PST/1000 + 10}, Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{ScheduledTaskId: "t1", ScheduledRunId: "r1", Outcome: v1.TurnOutcome_TURN_OUTCOME_COMPLETED}}},
		{Seq: 4, SessionId: "s-dst", Time: &timestamppb.Timestamp{Seconds: winter2330PST / 1000}, Origin: &v1.Origin{ScheduledTaskId: "t1", ScheduledRunId: "r2"}, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "check 2"}}},
		{Seq: 5, SessionId: "s-dst", Time: &timestamppb.Timestamp{Seconds: winter2330PST/1000 + 5}, Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "ok 2"}}},
		{Seq: 6, SessionId: "s-dst", Time: &timestamppb.Timestamp{Seconds: winter2330PST/1000 + 10}, Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{ScheduledTaskId: "t1", ScheduledRunId: "r2", Outcome: v1.TurnOutcome_TURN_OUTCOME_COMPLETED}}},
	}
	in := world.SessionSnapshot{
		Found:      true,
		LiveLoaded: true,
		EventRev:   1,
		Session:    ls,
		Events:     events,
		Projection: projection.Derive(events, v1.Agent_AGENT_CODEX),
	}
	vm := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s-dst"}, NewSessionUIState())
	items := vm.GetTimeline().GetItems()
	if len(items) != 1 || items[0].GetQuietScheduledGroup() == nil || items[0].GetQuietScheduledGroup().GetRunCount() != 2 {
		t.Fatalf("expected 1 folded QuietScheduledGroup with 2 runs across DST, got %+v", items)
	}
}

func TestBuildSessionPendingTrayPreservesManagedWindowAndMatchesFullView(t *testing.T) {
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
	m := &lists.Machine{ID: "m1", Online: true, LastSeenMs: st.Cal.NowMs, Meta: &v1.MachineMeta{Hostname: "Mac"}}
	ls := &lists.Session{
		ID:        "s-tray-light",
		MachineID: "m1",
		Info:      &v1.Session{Id: "s-tray-light", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_IDLE},
	}
	st.World.Machines = []*lists.Machine{m}
	st.World.Sessions = []*lists.Session{ls}

	in := world.SessionSnapshot{
		Found:      true,
		LiveLoaded: true,
		Conn:       lists.ConnConnected,
		EventRev:   5,
		Session:    ls,
		Machine:    m,
		Events: []*v1.Event{
			{Seq: 1, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "hi"}}},
			{Seq: 2, Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "**bold**"}}},
		},
		Projection: &projection.State{
			PendingInputs: []*projection.PendingInput{
				{RequestId: "req-1", Text: "queued", Mode: v1.SendMode_SEND_MODE_QUEUE},
			},
		},
	}

	ui := NewSessionUIState()
	ui.ManagedValid = true
	ui.ManagedEventRev = 99
	ui.ManagedFirstSeq = 42
	ui.ManagedTotalItems = 123
	ui.ManagedHasLocalEarlier = true

	lightTray := BuildSessionPendingTray(in, st, "s-tray-light", ui)
	if ui.ManagedEventRev != 99 || ui.ManagedFirstSeq != 42 || ui.ManagedTotalItems != 123 || !ui.ManagedHasLocalEarlier {
		t.Fatalf("BuildSessionPendingTray mutated ui.Managed*: rev=%d first=%d total=%d earlier=%v",
			ui.ManagedEventRev, ui.ManagedFirstSeq, ui.ManagedTotalItems, ui.ManagedHasLocalEarlier)
	}
	if ui.timeline != nil {
		t.Fatal("BuildSessionPendingTray must not populate timeline cache")
	}

	fullVM := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s-tray-light"}, NewSessionUIState())
	if !proto.Equal(lightTray, fullVM.GetComposer().GetPendingTray()) {
		t.Fatalf("lightweight tray differs from full BuildSessionView tray:\ngot:  %v\nwant: %v", lightTray, fullVM.GetComposer().GetPendingTray())
	}
}

func TestCollapsedQuietGroupSkipsMarkdownAndKeepsViewerImages(t *testing.T) {
	st := NewState(nil)
	baseSec := int64(1_770_000_000)
	st.Cal = lists.Calendar{NowMs: baseSec * 1000}
	ls := &lists.Session{
		ID:        "s-quiet-md",
		MachineID: "m1",
		Info:      &v1.Session{Id: "s-quiet-md", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_IDLE},
	}
	events := []*v1.Event{
		{Seq: 1, SessionId: "s-quiet-md", Time: &timestamppb.Timestamp{Seconds: baseSec}, Origin: &v1.Origin{ScheduledTaskId: "t1", ScheduledRunId: "r1"}, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "check 1", Images: []*v1.ImageRef{{ImageId: "img-1", Path: "/tmp/a.png", Format: v1.ImageFormat_IMAGE_FORMAT_PNG, Sync: v1.ImageSync_IMAGE_SYNC_SYNCED}}}}},
		{Seq: 2, SessionId: "s-quiet-md", Time: &timestamppb.Timestamp{Seconds: baseSec + 5}, Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "**quiet answer 1**"}}},
		{Seq: 3, SessionId: "s-quiet-md", Time: &timestamppb.Timestamp{Seconds: baseSec + 10}, Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{ScheduledTaskId: "t1", ScheduledRunId: "r1", Outcome: v1.TurnOutcome_TURN_OUTCOME_COMPLETED}}},
		{Seq: 4, SessionId: "s-quiet-md", Time: &timestamppb.Timestamp{Seconds: baseSec + 60}, Origin: &v1.Origin{ScheduledTaskId: "t1", ScheduledRunId: "r2"}, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "check 2"}}},
		{Seq: 5, SessionId: "s-quiet-md", Time: &timestamppb.Timestamp{Seconds: baseSec + 65}, Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "**quiet answer 2**"}}},
		{Seq: 6, SessionId: "s-quiet-md", Time: &timestamppb.Timestamp{Seconds: baseSec + 70}, Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{ScheduledTaskId: "t1", ScheduledRunId: "r2", Outcome: v1.TurnOutcome_TURN_OUTCOME_COMPLETED}}},
	}
	in := world.SessionSnapshot{
		Found:      true,
		LiveLoaded: true,
		EventRev:   1,
		Session:    ls,
		Events:     events,
		Projection: projection.Derive(events, v1.Agent_AGENT_CODEX),
	}
	ui := NewSessionUIState()

	// Collapsed: child AgentMessage.Document must remain nil, while ViewerImages retains img-1.
	collapsedVM := BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s-quiet-md"}, ui)
	grp := collapsedVM.GetTimeline().GetItems()[0].GetQuietScheduledGroup()
	if grp == nil || grp.Expanded {
		t.Fatalf("expected collapsed QuietScheduledGroup, got %+v", grp)
	}
	foundAgent := false
	for _, sub := range grp.Items {
		if am := sub.GetAgentMessage(); am != nil {
			foundAgent = true
			if am.Document != nil {
				t.Fatalf("collapsed QuietScheduledGroup child should skip Markdown parsing, got Document=%+v", am.Document)
			}
		}
	}
	if !foundAgent {
		t.Fatal("expected AgentMessage inside QuietScheduledGroup")
	}
	if len(collapsedVM.GetTimeline().GetViewerImages()) != 1 || collapsedVM.GetTimeline().GetViewerImages()[0].GetImageId() != "img-1" {
		t.Fatalf("expected ViewerImages to preserve img-1 inside collapsed group, got %+v", collapsedVM.GetTimeline().GetViewerImages())
	}

	// Expanded: child AgentMessage.Document must be parsed.
	expandedVM := BuildSessionView(in, st, &corev1.SessionScreenRequest{
		SessionId: "s-quiet-md",
		Window:    &corev1.SessionWindowRequest{ExpandedGroupIds: []string{grp.GroupId}},
	}, ui)
	expGrp := expandedVM.GetTimeline().GetItems()[0].GetQuietScheduledGroup()
	if expGrp == nil || !expGrp.Expanded {
		t.Fatalf("expected expanded QuietScheduledGroup, got %+v", expGrp)
	}
	for _, sub := range expGrp.Items {
		if am := sub.GetAgentMessage(); am != nil && am.Document == nil {
			t.Fatalf("expanded QuietScheduledGroup child missing Markdown Document: %+v", am)
		}
	}
}
