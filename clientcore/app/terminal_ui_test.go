package app

import (
	"bytes"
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

func findCancelUiTimer(batch *corev1.EffectBatch, key string) bool {
	for _, ef := range batch.GetEffects() {
		if t := ef.GetLifecycle().GetCancelTimer(); t != nil && t.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT && t.Key == key {
			return true
		}
	}
	return false
}

func findTerminalReopen(batch *corev1.EffectBatch, tid string) int {
	n := 0
	for _, ef := range batch.GetEffects() {
		if r := ef.GetTransport().GetTerminalReopen(); r != nil && r.TerminalId == tid {
			n++
		}
	}
	return n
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

func fireUiTimer(c *Core, tmr *corev1.ScheduleTimerEffect) *corev1.EffectBatch {
	testMonoMs += tmr.DelayMs
	return c.Dispatch(&corev1.Event{
		NowMs:  1_700_000_000_000 + testMonoMs,
		MonoMs: testMonoMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: tmr.TimerId, Kind: tmr.Kind, Key: tmr.Key},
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
	if !online {
		// Expire any display/cold-start grace timer so seedTermSession(..., false) reaches settled offline state.
		for _, ef := range out.Effects {
			if tmr := ef.GetLifecycle().GetScheduleTimer(); tmr != nil && tmr.Kind == corev1.TimerKind_TIMER_KIND_LINK_GRACE {
				testMonoMs += tmr.DelayMs + 1
				add(c.Dispatch(&corev1.Event{
					NowMs:  1_700_000_000_000 + testMonoMs,
					MonoMs: testMonoMs,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
						TimerFired: &corev1.TimerFiredEvent{TimerId: tmr.TimerId, Kind: tmr.Kind, Key: tmr.Key},
					}}},
				}))
			}
		}
	}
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
	if u == nil || u.ResizedElsewhere || u.Fitted || !u.FrameReceived || u.ToolbarText.GetKey() != text.KeyTerminalComputerDimensions || u.FitButtonLabel.GetKey() != text.KeyTerminalFit {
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

	b = fireUiTimer(c, tmr)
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
	if u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING || !u.Fitted || !u.FitConfirmed || u.ToolbarText != nil || u.FitButtonLabel != nil {
		t.Fatalf("recovering after frame must enter RECONNECTING, preserve fit state, and hide toolbar: %+v", u)
	}
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_CONNECTING,
	})).GetUi()
	if u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING || u.Fitted || u.FitConfirmed || u.ResizedElsewhere {
		t.Fatalf("new connecting attempt after frame must stay RECONNECTING and reset fit state: %+v", u)
	}
}

func TestTerminalUiAutoReopenBackoffAndExhaustion(t *testing.T) {
	for _, tc := range []struct {
		name         string
		hadFrame     bool
		wantRetryPh  corev1.TerminalUiPhase
		wantRetryMsg string
	}{
		{
			name:         "initial_open_no_frame",
			hadFrame:     false,
			wantRetryPh:  corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING,
			wantRetryMsg: text.KeyTerminalConnecting,
		},
		{
			name:         "reconnect_with_frame",
			hadFrame:     true,
			wantRetryPh:  corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING,
			wantRetryMsg: text.KeyTerminalReconnecting,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := New()
			defer c.Close()
			const tid = "term-backoff"
			seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
			dispatchTermUi(c, &corev1.TerminalStreamEvent{
				TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
			})
			if tc.hadFrame {
				dispatchTermUi(c, &corev1.TerminalStreamEvent{
					TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true,
				})
			}

			wantDelays := []int64{1_000, 2_000, 5_000, 10_000}
			for i, wantDelay := range wantDelays {
				b := dispatchTermUi(c, &corev1.TerminalStreamEvent{
					TerminalId:  tid,
					Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
					Opened:      tc.hadFrame,
					CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED,
					Reason:      "socket drop",
				})
				u := findTermUiUpdated(b).GetUi()
				if u == nil || u.Phase != tc.wantRetryPh || u.StatusMessage.GetKey() != tc.wantRetryMsg || u.FrameReceived != tc.hadFrame || u.ToolbarText != nil {
					t.Fatalf("attempt %d: unexpected UI state %+v", i, u)
				}
				if got := findTerminalReopen(b, tid); got != 0 {
					t.Fatalf("attempt %d: expected timer backoff before reopen, got %d immediate reopens", i, got)
				}
				tmr := findUiTimer(b, "term-ui:reopen:"+tid)
				if tmr == nil || tmr.DelayMs != wantDelay {
					t.Fatalf("attempt %d: expected reopen timer delay=%d, got %+v", i, wantDelay, tmr)
				}

				// Unrelated Dispatch must NOT reschedule the reopen timer.
				unrelated := c.Dispatch(&corev1.Event{
					NowMs:  1_700_000_000_100,
					MonoMs: 1_100,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
						ClockUpdated: &corev1.LocalCalendar{NowMs: 1_700_000_000_100},
					}}},
				})
				if findUiTimer(unrelated, "term-ui:reopen:"+tid) != nil {
					t.Fatalf("attempt %d: unrelated Dispatch must not reschedule reopen timer", i)
				}

				// Duplicate CLOSED while timer is active must not double-count or reschedule.
				dup := dispatchTermUi(c, &corev1.TerminalStreamEvent{
					TerminalId: tid,
					Kind:       corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
					Opened:     tc.hadFrame,
					Reason:     "duplicate eof",
				})
				if findUiTimer(dup, "term-ui:reopen:"+tid) != nil {
					t.Fatalf("attempt %d: duplicate CLOSED must not reschedule timer", i)
				}

				// Timer fires -> emits exactly one TerminalReopenEffect.
				fired := fireUiTimer(c, tmr)
				if got := findTerminalReopen(fired, tid); got != 1 {
					t.Fatalf("attempt %d: expected 1 TerminalReopenEffect on timer fire, got %d", i, got)
				}
			}

			// 5th consecutive close exhausts retry budget -> enters FAILED with no timer.
			bFail := dispatchTermUi(c, &corev1.TerminalStreamEvent{
				TerminalId:  tid,
				Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
				Opened:      tc.hadFrame,
				CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED,
				Reason:      "socket drop",
			})
			uFail := findTermUiUpdated(bFail).GetUi()
			if uFail == nil || uFail.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED ||
				uFail.StatusTitle.GetKey() != text.KeyTerminalFailedTitle ||
				uFail.StatusMessage.GetKey() != text.KeyTerminalFailedRetriesExhausted ||
				uFail.FrameReceived != tc.hadFrame ||
				!uFail.ActionEnabled ||
				uFail.DetailsText.GetLiteral() != "socket drop" ||
				uFail.DetailsToggleLabel.GetKey() != text.KeyTerminalDetails ||
				uFail.ToolbarText != nil {
				t.Fatalf("expected FAILED after retry exhaustion, got %+v", uFail)
			}
			if findUiTimer(bFail, "term-ui:reopen:"+tid) != nil {
				t.Fatalf("expected no reopen timer after exhaustion")
			}

			// Toggle details opens and closes details text.
			uDet := findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
				TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_TOGGLE_DETAILS,
			})).GetUi()
			if uDet == nil || !uDet.DetailsOpen || uDet.DetailsToggleLabel.GetKey() != text.KeyTerminalAndroidHideDetails {
				t.Fatalf("expected details open on toggle, got %+v", uDet)
			}

			// Manual retry resets backoff counter and immediately emits TerminalReopenEffect.
			bManual := dispatchTermUi(c, &corev1.TerminalStreamEvent{
				TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_MANUAL_RECONNECT,
			})
			if got := findTerminalReopen(bManual, tid); got != 1 {
				t.Fatalf("expected 1 TerminalReopenEffect on manual reconnect, got %d", got)
			}
			uManual := findTermUiUpdated(bManual).GetUi()
			if uManual == nil || uManual.Phase != tc.wantRetryPh || uManual.DetailsOpen {
				t.Fatalf("expected manual retry to enter %v and close details, got %+v", tc.wantRetryPh, uManual)
			}
			bAfterManual := dispatchTermUi(c, &corev1.TerminalStreamEvent{
				TerminalId:  tid,
				Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
				CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED,
			})
			tmrReset := findUiTimer(bAfterManual, "term-ui:reopen:"+tid)
			if tmrReset == nil || tmrReset.DelayMs != 1_000 {
				t.Fatalf("expected backoff reset to 1000ms after manual reconnect, got %+v", tmrReset)
			}
		})
	}
}

func TestTerminalUiNonRetryableReasonsAndEnded(t *testing.T) {
	cases := []struct {
		name        string
		exited      bool
		closeReason corev1.TerminalStateReason
		reason      string
		reasonIsKey bool
		wantPhase   corev1.TerminalUiPhase
		wantMsgKey  string
	}{
		{
			name:        "session_exited_reach",
			exited:      true,
			closeReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED,
			wantPhase:   corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED,
			wantMsgKey:  text.KeyTerminalSessionEnded,
		},
		{
			name:        "session_exited_enum",
			closeReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_SESSION_EXITED,
			wantPhase:   corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED,
			wantMsgKey:  text.KeyTerminalSessionEnded,
		},
		{
			name:       "daemon_session_ended_string",
			reason:     "the session ended",
			wantPhase:  corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED,
			wantMsgKey: text.KeyTerminalSessionEnded,
		},
		{
			name:       "daemon_terminal_closed_string",
			reason:     "the terminal closed",
			wantPhase:  corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED,
			wantMsgKey: text.KeyErrorsTerminalConnectionClosed,
		},
		{
			name:        "unauthenticated",
			closeReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNAUTHENTICATED,
			wantPhase:   corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED,
			wantMsgKey:  text.KeyErrorsTheServerDoesNotRecognizeThisDeviceItMay,
		},
		{
			name:        "lease_expired",
			closeReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_LEASE_EXPIRED,
			wantPhase:   corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED,
			wantMsgKey:  text.KeyErrorsRemoteControlExpiredSavingChangesSessionControlAndNew,
		},
		{
			name:        "invalid_crypto",
			closeReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_INVALID,
			wantPhase:   corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED,
			wantMsgKey:  text.KeyErrorsInvalidCiphertextSignatureKeyOrContentVerificationFailed,
		},
		{
			name:        "not_found",
			closeReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_NOT_FOUND,
			wantPhase:   corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED,
			wantMsgKey:  text.KeyCommonCannotFindThisSession,
		},
		{
			name:        "protocol_mismatch",
			closeReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_PROTOCOL_MISMATCH,
			wantPhase:   corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED,
			wantMsgKey:  text.KeyTerminalProtocolMismatch,
		},
		{
			name:        "canceled",
			closeReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_CANCELED,
			wantPhase:   corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED,
			wantMsgKey:  text.KeyErrorsTerminalConnectionCanceled,
		},
		{
			name:        "conflict",
			closeReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_CONFLICT,
			wantPhase:   corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED,
			wantMsgKey:  text.KeyErrorsTerminalFramesAreOutOfOrder,
		},
		{
			name:        "input_backlog",
			closeReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_BACKLOG,
			wantPhase:   corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED,
			wantMsgKey:  text.KeyErrorsTerminalInputBacklogReconnect,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := New()
			defer c.Close()
			const tid = "term-nonretry"
			status := v1.SessionStatus_SESSION_STATUS_RUNNING
			if tc.exited {
				status = v1.SessionStatus_SESSION_STATUS_EXITED
			}
			seedTermSession(c, "s-1", true, status)
			dispatchTermUi(c, &corev1.TerminalStreamEvent{
				TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
			})
			b := dispatchTermUi(c, &corev1.TerminalStreamEvent{
				TerminalId:  tid,
				Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
				CloseReason: tc.closeReason,
				Reason:      tc.reason,
				ReasonIsKey: tc.reasonIsKey,
			})
			u := findTermUiUpdated(b).GetUi()
			if u == nil || u.Phase != tc.wantPhase || u.StatusMessage.GetKey() != tc.wantMsgKey {
				t.Fatalf("got phase=%v msg=%+v, want phase=%v msgKey=%q", u.GetPhase(), u.GetStatusMessage(), tc.wantPhase, tc.wantMsgKey)
			}
			if findUiTimer(b, "term-ui:reopen:"+tid) != nil {
				t.Fatalf("non-retryable close must not schedule reopen timer")
			}
			if findTerminalReopen(b, tid) != 0 {
				t.Fatalf("non-retryable close must not emit TerminalReopenEffect")
			}
		})
	}
}

func TestTerminalUiWaitingMachineAndImmediateRecovery(t *testing.T) {
	c := New()
	defer c.Close()
	const tid = "term-offline"

	// Mount while offline -> WAITING_MACHINE (no frame, no button, no reopen timer).
	seedTermSession(c, "s-1", false, v1.SessionStatus_SESSION_STATUS_RUNNING)
	bAttach := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
	})
	u := findTermUiUpdated(bAttach).GetUi()
	if u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE ||
		u.StatusMessage.GetKey() != text.KeyTerminalWaitingMachine ||
		u.FrameReceived || u.ActionEnabled || u.ToolbarText != nil {
		t.Fatalf("expected WAITING_MACHINE on offline mount, got %+v", u)
	}

	// Reachability becomes ready -> immediately transitions to CONNECTING and emits TerminalReopenEffect.
	bOnline := seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	uOnline := findTermUiUpdated(bOnline).GetUi()
	if uOnline == nil || uOnline.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING || !uOnline.Online {
		t.Fatalf("expected CONNECTING when machine becomes reachable, got %+v", uOnline)
	}
	if got := findTerminalReopen(bOnline, tid); got != 1 {
		t.Fatalf("expected 1 immediate TerminalReopenEffect on reachability recovery, got %d", got)
	}

	// Go LIVE (frame received), then go offline and stream closes -> WAITING_MACHINE with FrameReceived=true.
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true,
	})
	seedTermSession(c, "s-1", false, v1.SessionStatus_SESSION_STATUS_RUNNING)
	bDrop := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId:  tid,
		Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
		Opened:      true,
		CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED,
	})
	uDrop := findTermUiUpdated(bDrop).GetUi()
	if uDrop == nil || uDrop.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE || !uDrop.FrameReceived || uDrop.ActionEnabled {
		t.Fatalf("expected WAITING_MACHINE with frame_received=true, got %+v", uDrop)
	}

	// Recover online -> RECONNECTING (preserving frame_received=true) + immediate TerminalReopenEffect.
	bOnline2 := seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	uOnline2 := findTermUiUpdated(bOnline2).GetUi()
	if uOnline2 == nil || uOnline2.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING || !uOnline2.FrameReceived {
		t.Fatalf("expected RECONNECTING with frame_received=true on recovery, got %+v", uOnline2)
	}
	if got := findTerminalReopen(bOnline2, tid); got != 1 {
		t.Fatalf("expected 1 TerminalReopenEffect on recovery with frame, got %d", got)
	}

	// Relay stays connected while the computer itself goes offline: must enter WAITING_MACHINE immediately on close, not spin RECONNECTING.
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true,
	})
	meta, _ := proto.Marshal(&v1.Session{Id: "s-1", Status: v1.SessionStatus_SESSION_STATUS_RUNNING})
	c.Dispatch(&corev1.Event{
		NowMs: 1_700_000_090_000, MonoMs: 90_000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				ReplaceMachines: true,
				ReplaceSessions: true,
				HoldConnecting:  proto.Bool(false),
				Machines:        []*corev1.DemoMachine{{MachineId: "m-1", Online: false}},
				Sessions:        []*corev1.DemoSession{{SessionId: "s-1", MachineId: "m-1", RawMeta: meta}},
			},
		}}},
	})
	bMachineOff := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId:  tid,
		Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
		Opened:      true,
		CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED,
	})
	uMachineOff := findTermUiUpdated(bMachineOff).GetUi()
	if uMachineOff == nil || uMachineOff.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE || uMachineOff.Online {
		t.Fatalf("expected WAITING_MACHINE when relay is up but machine is offline, got %+v", uMachineOff)
	}
	if findUiTimer(bMachineOff, termUIReopenPrefix+tid) != nil {
		t.Fatalf("must not schedule backoff retry timer while machine is offline")
	}
	bMachineBack := seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	if got := findTerminalReopen(bMachineBack, tid); got != 1 {
		t.Fatalf("expected immediate TerminalReopenEffect when offline machine returns online, got %d", got)
	}
}

func TestTerminalUiSeedPendingWaitsThenAutoOpensOnSessionKey(t *testing.T) {
	c := New()
	defer c.Close()
	const tid = "term-new-session"
	const sid = "s-brand-new"

	// Non-demo Core with a connected relay and a freshly seeded session (before SessionKey arrives).
	prev, ctx := c.m.sync.BeginStep()
	c.m.sync.SeedSession(ctx, "m-1", &v1.Session{Id: sid, Status: v1.SessionStatus_SESSION_STATUS_STARTING})
	c.m.sync.EndStep(prev, ctx)
	// Connect relay via StreamReady in non-demo mode.
	bStart := c.Dispatch(&corev1.Event{
		NowMs: 1_700_000_000_000, MonoMs: 1_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	var legID uint64
	for _, ef := range bStart.GetEffects() {
		if os := ef.GetTransport().GetOpenStream(); os != nil {
			legID = os.LegId
			c.Dispatch(&corev1.Event{
				NowMs: 1_700_000_000_010, MonoMs: 1_010,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
					StreamReady: &corev1.StreamReadyEvent{LegId: os.LegId, ServerTimeMs: 1_700_000_000_010},
				}}},
			})
		}
	}

	// Attaching terminal before SessionSeed arrives must stay in CONNECTING (Waiting=true, Online=false), NOT FAILED.
	bAttach := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: sid,
	})
	uAttach := findTermUiUpdated(bAttach).GetUi()
	if uAttach == nil || uAttach.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING || uAttach.Online || !uAttach.Waiting {
		t.Fatalf("expected CONNECTING waiting for session seed, got %+v", uAttach)
	}

	// Once SessionSeed arrives and a SessionUpdated stream frame lands, Core must immediately emit TerminalReopenEffect.
	c.m.sync.SecurityEngine().SeedSessionKey(sid, bytes.Repeat([]byte{0x42}, 32))
	rawFrame, _ := proto.Marshal(&v1.ServerFrame{
		Kind: &v1.ServerFrame_SessionUpdated{
			SessionUpdated: &v1.SessionUpdated{
				Session: &v1.RemoteSession{SessionId: sid, MachineId: "m-1", UpdatedMs: 1_700_000_000_050},
			},
		},
	})
	bRefresh := c.Dispatch(&corev1.Event{
		NowMs: 1_700_000_000_050, MonoMs: 1_050,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
			StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: legID, RawServerFrame: rawFrame},
		}}},
	})
	uReady := findTermUiUpdated(bRefresh).GetUi()
	if uReady == nil || uReady.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING || !uReady.Online || uReady.Waiting {
		t.Fatalf("expected Online=true Waiting=false once SessionSeed arrives, got %+v", uReady)
	}
	if got := findTerminalReopen(bRefresh, tid); got != 1 {
		t.Fatalf("expected 1 TerminalReopenEffect once SessionSeed arrives, got %d", got)
	}
}

func TestTerminalUiReopenTimerCancelledOnAbortPaths(t *testing.T) {
	abortOps := []struct {
		name      string
		abort     func(c *Core, tid string) *corev1.EffectBatch
		wantPhase corev1.TerminalUiPhase
		disposed  bool
	}{
		{
			name: "disposed",
			abort: func(c *Core, tid string) *corev1.EffectBatch {
				return dispatchTermUi(c, &corev1.TerminalStreamEvent{
					TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_DISPOSED,
				})
			},
			disposed: true,
		},
		{
			name: "paused",
			abort: func(c *Core, tid string) *corev1.EffectBatch {
				return dispatchTermUi(c, &corev1.TerminalStreamEvent{
					TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_PAUSED,
				})
			},
			wantPhase: corev1.TerminalUiPhase_TERMINAL_UI_PHASE_PAUSED,
		},
		{
			name: "live",
			abort: func(c *Core, tid string) *corev1.EffectBatch {
				return dispatchTermUi(c, &corev1.TerminalStreamEvent{
					TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true,
				})
			},
			wantPhase: corev1.TerminalUiPhase_TERMINAL_UI_PHASE_LIVE,
		},
		{
			name: "session_exited",
			abort: func(c *Core, tid string) *corev1.EffectBatch {
				return seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_EXITED)
			},
			wantPhase: corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED,
		},
		{
			name: "offline",
			abort: func(c *Core, tid string) *corev1.EffectBatch {
				return seedTermSession(c, "s-1", false, v1.SessionStatus_SESSION_STATUS_RUNNING)
			},
			wantPhase: corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE,
		},
		{
			name: "confirm_rebuild",
			abort: func(c *Core, tid string) *corev1.EffectBatch {
				return dispatchTermUi(c, &corev1.TerminalStreamEvent{
					TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_CONFIRM_INPUT,
				})
			},
			wantPhase: corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONFIRM_REBUILD,
		},
	}

	for _, tc := range abortOps {
		t.Run(tc.name, func(t *testing.T) {
			c := New()
			defer c.Close()
			const tid = "term-cancel"
			seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
			dispatchTermUi(c, &corev1.TerminalStreamEvent{
				TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
			})
			bClose := dispatchTermUi(c, &corev1.TerminalStreamEvent{
				TerminalId:  tid,
				Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
				CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED,
			})
			tmr := findUiTimer(bClose, "term-ui:reopen:"+tid)
			if tmr == nil {
				t.Fatal("expected pending reopen timer")
			}

			bAbort := tc.abort(c, tid)
			if !findCancelUiTimer(bAbort, "term-ui:reopen:"+tid) {
				t.Fatalf("expected reopen timer canceled on %s", tc.name)
			}
			if !tc.disposed {
				if u := findTermUiUpdated(bAbort).GetUi(); u == nil || u.Phase != tc.wantPhase {
					t.Fatalf("expected phase=%v after %s, got %+v", tc.wantPhase, tc.name, u)
				}
			}

			// Firing stale timer must NOT emit TerminalReopenEffect.
			bStale := fireUiTimer(c, tmr)
			if got := findTerminalReopen(bStale, tid); got != 0 {
				t.Fatalf("stale timer after %s must not reopen, got %d", tc.name, got)
			}
		})
	}
}

func TestTerminalUiPausedConfirmAndDrafts(t *testing.T) {
	c := New()
	defer c.Close()
	const tid = "term-cards"

	seedTermSession(c, "s-1", false, v1.SessionStatus_SESSION_STATUS_RUNNING)
	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1"})
	u := findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_CONFIRM_RESTART,
	})).GetUi()
	if u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONFIRM_REBUILD || u.StatusMessage.GetKey() != text.KeyTerminalConfirmRebuildRestartBody || u.ActionEnabled || u.ToolbarText != nil {
		t.Fatalf("expected offline confirm rebuild disabled, got %+v", u)
	}
	b := seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	u = findTermUiUpdated(b).GetUi()
	if u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONFIRM_REBUILD || !u.ActionEnabled {
		t.Fatalf("expected confirm rebuild enabled when back online, got %+v", u)
	}

	// Go live so FrameReceived=true, then deliver unsent drafts and pause.
	dispatchTermUi(c, &corev1.TerminalStreamEvent{TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true})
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
	if u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_PAUSED || u.StatusTitle != nil || u.StatusMessage != nil || u.ToolbarText != nil || u.UnsentDraftText != "echo 你好\n" || !u.FrameReceived {
		t.Fatalf("PAUSED must hide cards/toolbar while preserving draft and frame_received: %+v", u)
	}

	// Returning to foreground (CONNECTING -> LIVE without MANUAL_RECONNECT) preserves unsent draft.
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_CONNECTING,
	})).GetUi()
	if u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING || u.UnsentDraftText != "echo 你好\n" {
		t.Fatalf("foreground CONNECTING after PAUSED with frame must enter RECONNECTING and preserve draft: %+v", u)
	}
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true,
	})).GetUi()
	if u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_LIVE || u.UnsentDraftText != "echo 你好\n" {
		t.Fatalf("foreground LIVE after PAUSED must preserve unsent draft: %+v", u)
	}

	// Explicit MANUAL_RECONNECT clears unsent drafts.
	u = findTermUiUpdated(dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_MANUAL_RECONNECT,
	})).GetUi()
	if u == nil || u.UnsentDraftText != "" || u.UnsentDraftNotice != nil {
		t.Fatalf("MANUAL_RECONNECT must clear unsent draft: %+v", u)
	}

	// Subsequent close must not overwrite an already captured non-retryable daemon reason.
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED, Reason: "the terminal closed",
	})
	b = dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED, Reason: "generic close",
	})
	if u2 := findTermUiUpdated(b).GetUi(); u2 != nil && u2.DetailsText.GetLiteral() != "the terminal closed" {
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
