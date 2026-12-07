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
		if u := ef.GetTransport().GetTerminalHistoryUpdated(); u != nil && u.UiFlags&termFlagHasUI != 0 {
			last = u
		}
	}
	return last
}

func hasFlag(u *corev1.TerminalHistoryUpdatedEffect, bit uint32) bool {
	return u != nil && u.UiFlags&bit != 0
}

func uiPhase(u *corev1.TerminalHistoryUpdatedEffect) uint32 {
	if u == nil {
		return 0
	}
	return u.UiFlags & 3
}

func uiText(u *corev1.TerminalHistoryUpdatedEffect, slot int) *corev1.Text {
	if u == nil || slot >= len(u.UiTexts) {
		return nil
	}
	return u.UiTexts[slot]
}

func packOp(op uint32, cols, rows int32) uint32 {
	return uint32(cols&0xfff)<<16 | uint32(rows&0xfff)<<4 | (op & 0xf)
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
		if c.m.sync.TerminalReach(sid)&1 == 0 {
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

	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: termOpAttach, UiStr: "s-1"})
	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true})

	u := findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: packOp(termOpSnapshotDims, 120, 40)}))
	if u == nil || hasFlag(u, termFlagResized) || hasFlag(u, termFlagFitted) || uiText(u, 0).GetKey() != text.KeyTerminalComputerDimensions || uiText(u, 1).GetKey() != text.KeyTerminalFit {
		t.Fatalf("unexpected initial snapshot view: %+v", u)
	}

	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: packOp(termOpFit, 42, 30)}))
	if u == nil || !hasFlag(u, termFlagFitted) || hasFlag(u, termFlagFitConf) || uiText(u, 0).GetKey() != text.KeyTerminalFittedSize || uiText(u, 1).GetKey() != text.KeyTerminalRestore {
		t.Fatalf("unexpected fit requested view: %+v", u)
	}
	b := dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: packOp(termOpSnapshotDims, 120, 40)})
	if u2 := findTermUiUpdated(b); u2 != nil && (hasFlag(u2, termFlagResized) || hasFlag(u2, termFlagFitConf) || !hasFlag(u2, termFlagFitted)) {
		t.Fatalf("in-flight stale snapshot must not confirm or trigger resizedElsewhere: %+v", u2)
	}

	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: packOp(termOpSnapshotDims, 42, 30)}))
	if u == nil || !hasFlag(u, termFlagFitted) || !hasFlag(u, termFlagFitConf) || hasFlag(u, termFlagResized) {
		t.Fatalf("expected confirmed fit, got %+v", u)
	}

	b = dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: packOp(termOpSnapshotDims, 80, 30)})
	u = findTermUiUpdated(b)
	if u == nil || hasFlag(u, termFlagFitted) || !hasFlag(u, termFlagResized) || uiText(u, 0).GetKey() != text.KeyTerminalAndroidSizeChanged || uiText(u, 1).GetKey() != text.KeyTerminalFitShort {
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
	u = findTermUiUpdated(b)
	if u == nil || hasFlag(u, termFlagResized) || uiText(u, 0).GetKey() != text.KeyTerminalComputerDimensions || uiText(u, 1).GetKey() != text.KeyTerminalFit {
		t.Fatalf("expected resized_elsewhere cleared on timer, got %+v", u)
	}

	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: packOp(termOpFit, 80, 30)}))
	if u == nil || !hasFlag(u, termFlagFitted) || !hasFlag(u, termFlagFitConf) {
		t.Fatalf("same-size fit should confirm immediately: %+v", u)
	}
	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: termOpFit})
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: packOp(termOpSnapshotDims, 120, 40)}))
	if u == nil || hasFlag(u, termFlagResized) {
		t.Fatalf("release's own size change must not set resized_elsewhere: %+v", u)
	}
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: packOp(termOpSnapshotDims, 100, 40)}))
	if u == nil || !hasFlag(u, termFlagResized) {
		t.Fatalf("subsequent remote change after release must set resized_elsewhere: %+v", u)
	}

	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: packOp(termOpFit, 100, 40)})
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: termOpConnecting | 16}))
	if u == nil || uiPhase(u) != termPhaseConnecting || !hasFlag(u, termFlagFitted) || !hasFlag(u, termFlagFitConf) {
		t.Fatalf("recovering must preserve fit state: %+v", u)
	}
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: termOpConnecting}))
	if u == nil || hasFlag(u, termFlagFitted) || hasFlag(u, termFlagFitConf) || hasFlag(u, termFlagResized) {
		t.Fatalf("new connecting attempt must reset fit state: %+v", u)
	}
}

func TestTerminalUiCardsReachabilityDetailsAndDrafts(t *testing.T) {
	c := New()
	defer c.Close()
	const tid = "term-cards"

	seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: termOpAttach, UiStr: "s-1"})
	u := findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED}))
	if u == nil || uiText(u, 2).GetKey() != text.KeyTerminalClosed || uiText(u, 3).GetKey() != text.KeyTerminalClosedRunningNote || !hasFlag(u, termFlagCardAct) || uiText(u, 4).GetKey() != "" || uiText(u, 4).GetLiteral() != "" || uiText(u, 5).GetKey() != "" {
		t.Fatalf("unexpected online running closed card: %+v", u)
	}

	b := seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_EXITED)
	u = findTermUiUpdated(b)
	if u == nil || uiText(u, 3).GetKey() != text.KeyTerminalClosedEndedNote || !hasFlag(u, termFlagCardAct) {
		t.Fatalf("expected ended closed note when session exited, got %+v", u)
	}

	b = seedTermSession(c, "s-1", false, v1.SessionStatus_SESSION_STATUS_RUNNING)
	u = findTermUiUpdated(b)
	if u == nil || hasFlag(u, termFlagOnline) || uiText(u, 3).GetKey() != text.KeyTerminalAndroidReconnectNote || hasFlag(u, termFlagCardAct) {
		t.Fatalf("expected offline closed card disabling reconnect, got %+v", u)
	}
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: termOpConfirm | 16}))
	if u == nil || uiPhase(u) != termPhaseConfirm || uiText(u, 3).GetKey() != text.KeyTerminalConfirmRebuildRestartBody || hasFlag(u, termFlagCardAct) {
		t.Fatalf("expected offline confirm rebuild disabled, got %+v", u)
	}
	b = seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	u = findTermUiUpdated(b)
	if u == nil || !hasFlag(u, termFlagCardAct) {
		t.Fatalf("expected confirm rebuild enabled when back online, got %+v", u)
	}

	raw := []byte("echo 你好\n")
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiArg: termOpDrafts, UiDrafts: [][]byte{raw[:6], raw[6:]},
	}))
	if u == nil || uiText(u, 7).GetLiteral() != "echo 你好\n" || uiText(u, 6).GetKey() != text.KeyTerminalUnsentInputNotice {
		t.Fatalf("expected decoded unsent draft, got %+v", u)
	}
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: termOpPaused}))
	if u == nil || uiPhase(u) != termPhaseClosed || uiText(u, 4).GetKey() != text.KeyTerminalAndroidPaused || uiText(u, 7).GetLiteral() != "echo 你好\n" {
		t.Fatalf("PAUSED must preserve unsent draft and set paused reason: %+v", u)
	}

	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: termOpToggleDetails}))
	if u == nil || !hasFlag(u, termFlagDetailsOpen) || uiText(u, 5).GetKey() != text.KeyTerminalAndroidHideDetails {
		t.Fatalf("expected details open, got %+v", u)
	}
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: termOpConnecting}))
	if u == nil || hasFlag(u, termFlagDetailsOpen) || uiText(u, 4).GetKey() != "" || uiText(u, 7).GetLiteral() != "echo 你好\n" {
		t.Fatalf("CONNECTING must reset details while preserving draft: %+v", u)
	}
	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED, UiStr: "daemon reason"})
	b = dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED, UiStr: "generic close"})
	if u2 := findTermUiUpdated(b); u2 != nil && uiText(u2, 4).GetLiteral() != "daemon reason" {
		t.Fatalf("subsequent close must not overwrite daemon reason: %+v", u2)
	}

	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: termOpDrafts}))
	if u == nil || uiText(u, 7).GetLiteral() != "" || uiText(u, 6).GetKey() != "" {
		t.Fatalf("expected draft cleared, got %+v", u)
	}
}

func TestTerminalUiToolbarFollowsHistoryPhase(t *testing.T) {
	c := New()
	defer c.Close()
	seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	const tid = "term-hist"

	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: termOpAttach, UiStr: "s-1"})
	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true})
	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiArg: packOp(termOpSnapshotDims, 80, 24)})

	b := c.Dispatch(&corev1.Event{
		RandomIds: []string{"req-1"},
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalHistory{
			TerminalHistory: &corev1.TerminalHistoryEvent{TerminalId: tid, Kind: corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_OPEN},
		}}},
	})
	if u := findTermUiUpdated(b); u != nil && uiText(u, 0).GetKey() == text.KeyTerminalReadonly {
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
	u := findTermUiUpdated(b)
	if u == nil || uiText(u, 0).GetKey() != text.KeyTerminalReadonly || uiText(u, 1).GetKey() != "" {
		t.Fatalf("expected readonly toolbar and hidden fit button when history open, got %+v", u)
	}

	b = c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalHistory{
			TerminalHistory: &corev1.TerminalHistoryEvent{TerminalId: tid, Kind: corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_CLOSE},
		}}},
	})
	u = findTermUiUpdated(b)
	if u == nil || uiText(u, 0).GetKey() != text.KeyTerminalComputerDimensions || uiText(u, 1).GetKey() == "" {
		t.Fatalf("expected live toolbar restored on history close, got %+v", u)
	}
}
