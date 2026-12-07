package app

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

func findTermUiUpdated(batch *corev1.EffectBatch) *corev1.TerminalHistoryUpdatedEffect {
	var last *corev1.TerminalHistoryUpdatedEffect
	for _, ef := range batch.GetEffects() {
		if u := ef.GetTransport().GetTerminalHistoryUpdated(); u != nil && u.GetUi() != nil {
			last = u
		}
	}
	return last
}

func findUiTimer(batch *corev1.EffectBatch, key string) *corev1.ScheduleTimerEffect {
	for _, ef := range batch.GetEffects() {
		if t := ef.GetLifecycle().GetScheduleTimer(); t != nil && t.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT && t.Key == key {
			return t
		}
	}
	return nil
}

func dispatchTermUi(c *Core, ev *corev1.TerminalStreamEvent) *corev1.EffectBatch {
	return c.Dispatch(&corev1.Event{
		NowMs:  1_700_000_000_000,
		MonoMs: 1_000,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalStream{
			TerminalStream: ev,
		}}},
	})
}

var testMonoMs int64 = 1_000

func seedTermSession(c *Core, sid string, online bool, status v1.SessionStatus) *corev1.EffectBatch {
	testMonoMs += 10_000
	meta, _ := proto.Marshal(&v1.Session{Id: sid, Status: status})
	out := &corev1.EffectBatch{}
	add := func(b *corev1.EffectBatch) {
		if b == nil {
			return
		}
		out.Effects = append(out.Effects, b.Effects...)
		for _, ef := range b.Effects {
			if os := ef.GetTransport().GetOpenStream(); os != nil && online {
				r := c.Dispatch(&corev1.Event{
					NowMs:  1_700_000_000_000 + testMonoMs,
					MonoMs: testMonoMs,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
						StreamReady: &corev1.StreamReadyEvent{LegId: os.LegId, ServerTimeMs: 1_700_000_000_000 + testMonoMs},
					}}},
				})
				if r != nil {
					out.Effects = append(out.Effects, r.Effects...)
				}
			}
		}
	}
	add(c.Dispatch(&corev1.Event{
		NowMs:  1_700_000_000_000 + testMonoMs,
		MonoMs: testMonoMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				ReplaceMachines: true,
				ReplaceSessions: true,
				HoldConnecting:  proto.Bool(!online),
				Machines:        []*corev1.DemoMachine{{MachineId: "m-1", Online: online}},
				Sessions:        []*corev1.DemoSession{{SessionId: sid, MachineId: "m-1", RawMeta: meta}},
			},
		}}},
	}))
	add(c.Dispatch(&corev1.Event{
		NowMs:  1_700_000_000_000 + testMonoMs,
		MonoMs: testMonoMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
			NetworkChanged: &corev1.NetworkChangedEvent{Available: online},
		}}},
	}))
	if online {
		add(c.Dispatch(&corev1.Event{
			NowMs:  1_700_000_000_000 + testMonoMs,
			MonoMs: testMonoMs,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		}))
		if !c.m.sync.TerminalReach(sid).Ready {
			add(c.Dispatch(&corev1.Event{
				NowMs:  1_700_000_000_000 + testMonoMs,
				MonoMs: testMonoMs,
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
					SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_RECONNECT_NOW},
				}}},
			}))
		}
	}
	return out
}

func TestTerminalUiFitTrackerRaceAndResizedTimer(t *testing.T) {
	c := New()
	defer c.Close()
	seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	const tid = "term-fit"

	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1"})
	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true})

	u := findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_SNAPSHOT_DIMS, Cols: 120, Rows: 40,
	})).GetUi()
	if u == nil || u.ResizedElsewhere || u.Fitted || u.ToolbarText.GetKey() != text.KeyTerminalComputerDimensions || u.FitButtonLabel.GetKey() != text.KeyTerminalFit {
		t.Fatalf("unexpected initial snapshot view: %+v", u)
	}

	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_FIT, Cols: 42, Rows: 30,
	})).GetUi()
	if u == nil || !u.Fitted || u.FitConfirmed || u.ToolbarText.GetKey() != text.KeyTerminalFittedSize || u.FitButtonLabel.GetKey() != text.KeyTerminalRestore {
		t.Fatalf("unexpected fit requested view: %+v", u)
	}
	b := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_SNAPSHOT_DIMS, Cols: 120, Rows: 40,
	})
	if u2 := findTermUiUpdated(b).GetUi(); u2 != nil && (u2.ResizedElsewhere || u2.FitConfirmed || !u2.Fitted) {
		t.Fatalf("in-flight stale snapshot must not confirm or trigger resizedElsewhere: %+v", u2)
	}

	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_SNAPSHOT_DIMS, Cols: 42, Rows: 30,
	})).GetUi()
	if u == nil || !u.Fitted || !u.FitConfirmed || u.ResizedElsewhere {
		t.Fatalf("expected confirmed fit, got %+v", u)
	}

	b = dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_SNAPSHOT_DIMS, Cols: 80, Rows: 30,
	})
	u = findTermUiUpdated(b).GetUi()
	if u == nil || u.Fitted || !u.ResizedElsewhere || u.ToolbarText.GetKey() != text.KeyTerminalAndroidSizeChanged || u.FitButtonLabel.GetKey() != text.KeyTerminalFitShort {
		t.Fatalf("expected resized_elsewhere state, got %+v", u)
	}
	tmr := findUiTimer(b, "term-ui:resized:"+tid)
	if tmr == nil || tmr.DelayMs != 10_000 {
		t.Fatalf("expected 10s UI timer, got %+v", tmr)
	}

	b = c.Dispatch(&corev1.Event{
		NowMs:  1_700_000_010_000,
		MonoMs: 11_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: tmr.TimerId, Kind: tmr.Kind, Key: tmr.Key},
		}}},
	})
	u = findTermUiUpdated(b).GetUi()
	if u == nil || u.ResizedElsewhere || u.ToolbarText.GetKey() != text.KeyTerminalComputerDimensions || u.FitButtonLabel.GetKey() != text.KeyTerminalFit {
		t.Fatalf("expected resized_elsewhere cleared on timer, got %+v", u)
	}

	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_FIT, Cols: 80, Rows: 30,
	})).GetUi()
	if u == nil || !u.Fitted || !u.FitConfirmed {
		t.Fatalf("same-size fit should confirm immediately: %+v", u)
	}
	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_FIT})
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_SNAPSHOT_DIMS, Cols: 120, Rows: 40,
	})).GetUi()
	if u == nil || u.ResizedElsewhere {
		t.Fatalf("release's own size change must not set resized_elsewhere: %+v", u)
	}
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_SNAPSHOT_DIMS, Cols: 100, Rows: 40,
	})).GetUi()
	if u == nil || !u.ResizedElsewhere {
		t.Fatalf("subsequent remote change after release must set resized_elsewhere: %+v", u)
	}

	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_FIT, Cols: 100, Rows: 40,
	})
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_RECOVERING,
	})).GetUi()
	if u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING || !u.Fitted || !u.FitConfirmed {
		t.Fatalf("recovering must preserve fit state: %+v", u)
	}
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_CONNECTING,
	})).GetUi()
	if u == nil || u.Fitted || u.FitConfirmed || u.ResizedElsewhere {
		t.Fatalf("new connecting attempt must reset fit state: %+v", u)
	}
}

func TestTerminalUiCardsReachabilityDetailsAndDrafts(t *testing.T) {
	c := New()
	defer c.Close()
	const tid = "term-cards"

	seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1"})
	u := findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
	})).GetUi()
	if u == nil || u.CardTitle.GetKey() != text.KeyTerminalClosed || u.CardBody.GetKey() != text.KeyTerminalClosedRunningNote || !u.CardActionEnabled || u.DetailsText != nil || u.DetailsToggleLabel != nil {
		t.Fatalf("unexpected online running closed card: %+v", u)
	}

	b := seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_EXITED)
	u = findTermUiUpdated(b).GetUi()
	if u == nil || u.CardBody.GetKey() != text.KeyTerminalClosedEndedNote || !u.CardActionEnabled {
		t.Fatalf("expected ended closed note when session exited, got %+v", u)
	}

	b = seedTermSession(c, "s-1", false, v1.SessionStatus_SESSION_STATUS_RUNNING)
	u = findTermUiUpdated(b).GetUi()
	if u == nil || u.Online || u.CardBody.GetKey() != text.KeyTerminalAndroidReconnectNote || u.CardActionEnabled {
		t.Fatalf("expected offline closed card disabling reconnect, got %+v", u)
	}
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_CONFIRM_RESTART,
	})).GetUi()
	if u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONFIRM_REBUILD || u.CardBody.GetKey() != text.KeyTerminalConfirmRebuildRestartBody || u.CardActionEnabled {
		t.Fatalf("expected offline confirm rebuild disabled, got %+v", u)
	}
	b = seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	u = findTermUiUpdated(b).GetUi()
	if u == nil || !u.CardActionEnabled {
		t.Fatalf("expected confirm rebuild enabled when back online, got %+v", u)
	}

	raw := []byte("echo 你好\n")
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_DRAFTS, UnsentDrafts: [][]byte{raw[:6], raw[6:]},
	})).GetUi()
	if u == nil || u.UnsentDraftText != "echo 你好\n" || u.UnsentDraftNotice.GetKey() != text.KeyTerminalUnsentInputNotice {
		t.Fatalf("expected decoded unsent draft, got %+v", u)
	}
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_PAUSED,
	})).GetUi()
	if u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CLOSED || u.DetailsText.GetKey() != text.KeyTerminalAndroidPaused || u.UnsentDraftText != "echo 你好\n" {
		t.Fatalf("PAUSED must preserve unsent draft and set paused reason: %+v", u)
	}

	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_TOGGLE_DETAILS,
	})).GetUi()
	if u == nil || !u.DetailsOpen || u.DetailsToggleLabel.GetKey() != text.KeyTerminalAndroidHideDetails {
		t.Fatalf("expected details open, got %+v", u)
	}
	// Returning to foreground (CONNECTING -> LIVE without MANUAL_RECONNECT) must reset details and preserve unsent draft.
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_CONNECTING,
	})).GetUi()
	if u == nil || u.DetailsOpen || u.DetailsText != nil || u.UnsentDraftText != "echo 你好\n" {
		t.Fatalf("CONNECTING must reset details while preserving draft: %+v", u)
	}
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true,
	})).GetUi()
	if u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_LIVE || u.UnsentDraftText != "echo 你好\n" {
		t.Fatalf("foreground LIVE after PAUSED must preserve unsent draft: %+v", u)
	}

	// Only explicit user MANUAL_RECONNECT clears unsent drafts.
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_MANUAL_RECONNECT,
	})).GetUi()
	if u == nil || u.UnsentDraftText != "" || u.UnsentDraftNotice != nil {
		t.Fatalf("MANUAL_RECONNECT must clear unsent draft: %+v", u)
	}

	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED, Reason: "daemon reason",
	})
	b = dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED, Reason: "generic close",
	})
	if u2 := findTermUiUpdated(b).GetUi(); u2 != nil && u2.DetailsText.GetLiteral() != "daemon reason" {
		t.Fatalf("subsequent close must not overwrite daemon reason: %+v", u2)
	}

	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_DRAFTS, UnsentDrafts: [][]byte{[]byte("again")},
	})
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_DRAFTS,
	})).GetUi()
	if u == nil || u.UnsentDraftText != "" || u.UnsentDraftNotice != nil {
		t.Fatalf("expected draft cleared on empty DRAFTS op, got %+v", u)
	}
}

func TestTerminalUiToolbarFollowsHistoryPhase(t *testing.T) {
	c := New()
	defer c.Close()
	seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	const tid = "term-hist"

	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1"})
	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true})
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_SNAPSHOT_DIMS, Cols: 80, Rows: 24,
	})

	b := c.Dispatch(&corev1.Event{
		RandomIds: []string{"req-1"},
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalHistory{
			TerminalHistory: &corev1.TerminalHistoryEvent{TerminalId: tid, Kind: corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_OPEN},
		}}},
	})
	if u := findTermUiUpdated(b).GetUi(); u != nil && u.ToolbarText.GetKey() == text.KeyTerminalReadonly {
		t.Fatalf("opening history must not switch toolbar to readonly yet: %+v", u)
	}

	rawPage, _ := proto.Marshal(&v1.TerminalHistoryPage{RequestId: "req-1", Lines: []string{"old"}})
	b = c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalHistory{
			TerminalHistory: &corev1.TerminalHistoryEvent{
				TerminalId: tid,
				Kind:       corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_PAGE_RECEIVED,
				RawPage:    rawPage,
			},
		}}},
	})
	u := findTermUiUpdated(b).GetUi()
	if u == nil || u.ToolbarText.GetKey() != text.KeyTerminalReadonly || u.FitButtonLabel != nil {
		t.Fatalf("expected readonly toolbar and hidden fit button when history open, got %+v", u)
	}

	b = c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalHistory{
			TerminalHistory: &corev1.TerminalHistoryEvent{TerminalId: tid, Kind: corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_CLOSE},
		}}},
	})
	u = findTermUiUpdated(b).GetUi()
	if u == nil || u.ToolbarText.GetKey() != text.KeyTerminalComputerDimensions || u.FitButtonLabel == nil {
		t.Fatalf("expected live toolbar restored on history close, got %+v", u)
	}
}

func TestTerminalUiDisposedClearsDraftWhileHistoryOpen(t *testing.T) {
	c := New()
	defer c.Close()
	seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	const tid = "term-dispose"

	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1"})
	// Keep history machine non-idle so stream DISPOSED does not delete the map entry.
	c.Dispatch(&corev1.Event{
		RandomIds: []string{"req-disp-1"},
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalHistory{
			TerminalHistory: &corev1.TerminalHistoryEvent{TerminalId: tid, Kind: corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_OPEN},
		}}},
	})
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_DRAFTS, UnsentDrafts: [][]byte{[]byte("secret draft")},
	})
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_DISPOSED,
	})
	u := findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
	})).GetUi()
	if u == nil || u.UnsentDraftText != "" || u.UnsentDraftNotice != nil {
		t.Fatalf("DISPOSED must clear DraftText even when history entry remains: %+v", u)
	}
}

func TestTerminalUiRefreshEmitsDeterministicOrder(t *testing.T) {
	c := New()
	defer c.Close()
	seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	ids := []string{"t-f", "t-a", "t-d", "t-b", "t-e", "t-c"}
	want := []string{"t-a", "t-b", "t-c", "t-d", "t-e", "t-f"}
	for _, id := range ids {
		dispatchTermUi(c, &corev1.TerminalStreamEvent{
			TerminalId: id, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
		})
	}
	for iter := range 10 {
		status := v1.SessionStatus_SESSION_STATUS_EXITED
		if iter%2 == 1 {
			status = v1.SessionStatus_SESSION_STATUS_RUNNING
		}
		b := seedTermSession(c, "s-1", true, status)
		var got []string
		for _, ef := range b.GetEffects() {
			if u := ef.GetTransport().GetTerminalHistoryUpdated(); u != nil && u.GetUi() != nil {
				got = append(got, u.TerminalId)
			}
		}
		if len(got) != len(want) {
			t.Fatalf("iter %d: got %v, want %v", iter, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("iter %d: non-deterministic order got %v, want %v", iter, got, want)
			}
		}
	}
}
