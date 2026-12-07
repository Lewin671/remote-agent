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
	testMonoMs += 10
	return c.Dispatch(&corev1.Event{
		NowMs:  1_700_000_000_000 + testMonoMs,
		MonoMs: testMonoMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalStream{
			TerminalStream: ev,
		}}},
	})
}

func dispatchTermUiWithUnit(c *Core, ev *corev1.TerminalStreamEvent, unit float64) *corev1.EffectBatch {
	return c.Dispatch(&corev1.Event{
		NowMs:      1_700_000_000_000 + testMonoMs,
		MonoMs:     testMonoMs,
		UnitFloats: []float64{unit},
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
				b := dispatchTermUiWithUnit(c, &corev1.TerminalStreamEvent{
					TerminalId:  tid,
					Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
					Opened:      tc.hadFrame,
					CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED,
					Reason:      "socket drop",
				}, 0.5)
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
			bAfterManual := dispatchTermUiWithUnit(c, &corev1.TerminalStreamEvent{
				TerminalId:  tid,
				Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
				CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED,
			}, 0.5)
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

	// Mount while relay disconnected -> WAITING_MACHINE with waiting_connection copy (no frame, no button, no reopen timer).
	seedTermSession(c, "s-1", false, v1.SessionStatus_SESSION_STATUS_RUNNING)
	bAttach := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
	})
	u := findTermUiUpdated(bAttach).GetUi()
	if u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE ||
		u.StatusMessage.GetKey() != text.KeyTerminalWaitingConnection ||
		u.FrameReceived || u.ActionEnabled || u.ToolbarText != nil {
		t.Fatalf("expected WAITING_MACHINE with waiting_connection copy on relay-offline mount, got %+v", u)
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

	// Client/relay disconnect (not computer offline) past display grace -> WAITING_MACHINE with waiting_connection copy.
	cLink, legLink := setupNonDemoSeedPendingCore(t, "s-link")
	cLink.m.sync.SecurityEngine().SeedSessionKey("s-link", bytes.Repeat([]byte{0x42}, 32))
	dispatchTermUi(cLink, &corev1.TerminalStreamEvent{
		TerminalId: "t-link", UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-link",
	})
	dispatchTermUi(cLink, &corev1.TerminalStreamEvent{
		TerminalId: "t-link", Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true,
	})
	testMonoMs += 1_000
	bStreamClosed := cLink.Dispatch(&corev1.Event{
		NowMs: 1_700_000_000_000 + testMonoMs, MonoMs: testMonoMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
			StreamClosed: &corev1.StreamClosedEvent{LegId: legLink, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_DISCONNECTED, DiagnosticDetail: "drop"},
		}}},
	})
	for _, ef := range bStreamClosed.GetEffects() {
		if tmr := ef.GetLifecycle().GetScheduleTimer(); tmr != nil && tmr.Kind == corev1.TimerKind_TIMER_KIND_LINK_GRACE {
			fireUiTimer(cLink, tmr)
		}
	}
	testMonoMs += 20_000
	bNetOff := dispatchTermUi(cLink, &corev1.TerminalStreamEvent{
		TerminalId:  "t-link",
		Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
		Opened:      true,
		CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED,
	})
	uNetOff := findTermUiUpdated(bNetOff).GetUi()
	if uNetOff == nil || uNetOff.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE ||
		uNetOff.StatusMessage.GetKey() != text.KeyTerminalWaitingConnection {
		t.Fatalf("expected waiting_connection copy when client/relay is down (not computer offline), got %+v", uNetOff)
	}

	// Relay stays connected while the computer itself goes offline: must enter WAITING_MACHINE with waiting_machine copy.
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
	if uMachineOff == nil || uMachineOff.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE ||
		uMachineOff.StatusMessage.GetKey() != text.KeyTerminalWaitingMachine || uMachineOff.Online {
		t.Fatalf("expected WAITING_MACHINE with waiting_machine copy when computer is offline, got %+v", uMachineOff)
	}
	if findUiTimer(bMachineOff, termUIReopenPrefix+tid) != nil {
		t.Fatalf("must not schedule backoff retry timer while machine is offline")
	}
	bMachineBack := seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	if got := findTerminalReopen(bMachineBack, tid); got != 1 {
		t.Fatalf("expected immediate TerminalReopenEffect when offline machine returns online, got %d", got)
	}
}

func setupNonDemoSeedPendingCore(t *testing.T, sid string) (*Core, uint64) {
	t.Helper()
	c := New()
	t.Cleanup(c.Close)
	testMonoMs += 10_000
	now := 1_700_000_000_000 + testMonoMs
	c.m.sync.SecurityEngine().SetAuthToken("tok-seed", now+7*86_400_000)
	prev, ctx := c.m.sync.BeginStep()
	c.m.sync.SeedSession(ctx, "m-1", &v1.Session{Id: sid, Status: v1.SessionStatus_SESSION_STATUS_STARTING})
	c.m.sync.EndStep(prev, ctx)
	c.Dispatch(&corev1.Event{
		NowMs: now, MonoMs: testMonoMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
			NetworkChanged: &corev1.NetworkChangedEvent{Available: true},
		}}},
	})
	bStart := c.Dispatch(&corev1.Event{
		NowMs: now, MonoMs: testMonoMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	var legID uint64
	for _, ef := range bStart.GetEffects() {
		if os := ef.GetTransport().GetOpenStream(); os != nil {
			legID = os.LegId
			c.Dispatch(&corev1.Event{
				NowMs: now + 10, MonoMs: testMonoMs + 10,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
					StreamReady: &corev1.StreamReadyEvent{LegId: os.LegId, ServerTimeMs: now + 10},
				}}},
			})
		}
	}
	if legID == 0 {
		t.Fatalf("expected OpenStream effect when starting non-demo Core")
	}
	return c, legID
}

func TestTerminalUiSeedPendingWaitsThenAutoOpensOnSessionKey(t *testing.T) {
	const tid = "term-new-session"
	const sid = "s-brand-new"
	c, legID := setupNonDemoSeedPendingCore(t, sid)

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
				Session: &v1.RemoteSession{SessionId: sid, MachineId: "m-1", UpdatedMs: 1_700_000_000_050 + testMonoMs},
			},
		},
	})
	testMonoMs += 50
	bRefresh := c.Dispatch(&corev1.Event{
		NowMs: 1_700_000_000_000 + testMonoMs, MonoMs: testMonoMs,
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
	if !findCancelUiTimer(bRefresh, termUISeedPrefix+tid) {
		t.Fatalf("expected SeedPending timeout timer to be cancelled once SessionSeed arrives")
	}
}

func TestTerminalUiSeedPendingNotFoundProtectedAndBoundedTimeout(t *testing.T) {
	const tid = "term-seed-timeout"
	const sid = "s-never-seeded"
	c, _ := setupNonDemoSeedPendingCore(t, sid)

	bAttach := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: sid,
	})
	seedTmr := findUiTimer(bAttach, termUISeedPrefix+tid)
	if seedTmr == nil || seedTmr.DelayMs != termUISeedTimeoutMs {
		t.Fatalf("expected bounded %dms SeedPending timer on attach, got %+v", termUISeedTimeoutMs, seedTmr)
	}

	// Explicit protection: an early NOT_FOUND during SeedPending must NOT enter FAILED.
	bEarlyNF := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId:  tid,
		Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
		CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_NOT_FOUND,
		Reason:      text.KeyCommonCannotFindThisSession,
		ReasonIsKey: true,
	})
	uEarlyNF := findTermUiUpdated(bEarlyNF).GetUi()
	if uEarlyNF == nil || uEarlyNF.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING {
		t.Fatalf("early NOT_FOUND during SeedPending must stay CONNECTING, got %+v", uEarlyNF)
	}

	// When SeedPending timer expires without SessionSeed arriving, transition to FAILED (with Retry enabled).
	bTimeout := fireUiTimer(c, seedTmr)
	uTimeout := findTermUiUpdated(bTimeout).GetUi()
	if uTimeout == nil || uTimeout.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED ||
		!uTimeout.ActionEnabled || uTimeout.StatusMessage.GetKey() != text.KeyCommonCannotFindThisSession {
		t.Fatalf("expected FAILED with Retry enabled on SeedPending timeout, got %+v", uTimeout)
	}

	// Manual retry re-enters CONNECTING with a fresh bounded SeedPending timer.
	bRetry := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_MANUAL_RECONNECT,
	})
	uRetry := findTermUiUpdated(bRetry).GetUi()
	if uRetry == nil || uRetry.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING {
		t.Fatalf("expected CONNECTING after manual retry, got %+v", uRetry)
	}
	if findUiTimer(bRetry, termUISeedPrefix+tid) == nil {
		t.Fatalf("expected fresh SeedPending timer after manual retry")
	}
}

func TestTerminalUiFlapLoopStableWindowBudgetAndJitter(t *testing.T) {
	c := New()
	defer c.Close()
	seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)

	// 1. CLOSED -> LIVE -> (<5s) CLOSED flapping loop must escalate backoff and enter FAILED.
	const flapTid = "term-flap"
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: flapTid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
	})
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: flapTid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true,
	})

	var prevDelay int64
	for i := 0; i < len(termUIReopenDelaysMs); i++ {
		bClose := dispatchTermUiWithUnit(c, &corev1.TerminalStreamEvent{
			TerminalId:  flapTid,
			Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
			Opened:      true,
			CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED,
		}, 0.5)
		tmr := findUiTimer(bClose, termUIReopenPrefix+flapTid)
		if tmr == nil {
			t.Fatalf("flap %d: expected reopen timer", i)
		}
		if tmr.DelayMs <= prevDelay {
			t.Fatalf("flap %d: expected strictly increasing delay > %d, got %d", i, prevDelay, tmr.DelayMs)
		}
		prevDelay = tmr.DelayMs
		fired := fireUiTimer(c, tmr)
		if findTerminalReopen(fired, flapTid) != 1 {
			t.Fatalf("flap %d: expected TerminalReopenEffect", i)
		}
		// Immediately goes LIVE, which must arm the 5s stable timer instead of resetting attempts.
		bLive := dispatchTermUi(c, &corev1.TerminalStreamEvent{
			TerminalId: flapTid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true,
		})
		if st := findUiTimer(bLive, termUIStablePrefix+flapTid); st == nil || st.DelayMs != termUIStableMs {
			t.Fatalf("flap %d: expected %dms stable timer on LIVE, got %+v", i, termUIStableMs, st)
		}
		// Close again before 5s elapses (do NOT fire stable timer).
	}
	// 5th rapid close must exhaust attempts and enter FAILED.
	bExhaust := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId:  flapTid,
		Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
		Opened:      true,
		CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED,
	})
	if u := findTermUiUpdated(bExhaust).GetUi(); u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED {
		t.Fatalf("expected FAILED after rapid LIVE/CLOSED flap loop, got %+v", u)
	}

	// Staying LIVE past the 5s stability window resets attempts back to 0.
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: flapTid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_MANUAL_RECONNECT,
	})
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: flapTid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED, Opened: true,
	})
	bLiveAgain := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: flapTid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true,
	})
	stableTmr := findUiTimer(bLiveAgain, termUIStablePrefix+flapTid)
	if stableTmr == nil {
		t.Fatalf("expected stable timer after reconnect LIVE")
	}
	fireUiTimer(c, stableTmr)
	bAfterStable := dispatchTermUiWithUnit(c, &corev1.TerminalStreamEvent{
		TerminalId:  flapTid,
		Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
		Opened:      true,
		CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED,
	}, 0.5)
	if tmr := findUiTimer(bAfterStable, termUIReopenPrefix+flapTid); tmr == nil || tmr.DelayMs != 1_000 {
		t.Fatalf("expected backoff reset to ~1000ms after 5s stability window, got %+v", tmr)
	}

	// 2. Two terminals closing simultaneously with different injected jitter units must NOT fire together.
	c2 := New()
	defer c2.Close()
	seedTermSession(c2, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	dispatchTermUi(c2, &corev1.TerminalStreamEvent{TerminalId: "t-a", UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1"})
	dispatchTermUi(c2, &corev1.TerminalStreamEvent{TerminalId: "t-b", UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1"})
	bA := dispatchTermUiWithUnit(c2, &corev1.TerminalStreamEvent{TerminalId: "t-a", Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED}, 0.1)
	bB := dispatchTermUiWithUnit(c2, &corev1.TerminalStreamEvent{TerminalId: "t-b", Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED}, 0.9)
	tA := findUiTimer(bA, termUIReopenPrefix+"t-a")
	tB := findUiTimer(bB, termUIReopenPrefix+"t-b")
	if tA == nil || tB == nil || tA.DelayMs == tB.DelayMs {
		t.Fatalf("expected distinct jittered reopen delays for simultaneous closes, got tA=%+v tB=%+v", tA, tB)
	}

	// 3. Cross-terminal shared budget paces a burst of simultaneous attaches (>4 tokens),
	// and firing the deferred timers in order eventually opens every terminal.
	c3 := New()
	defer c3.Close()
	seedTermSession(c3, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	type pendingTimer struct {
		fireAt int64
		tid    string
		tmr    *corev1.ScheduleTimerEffect
	}
	openedCount := map[string]int{}
	var queue []pendingTimer
	immediate := 0
	deferred := 0
	var burstIDs []string
	for i := 0; i < 6; i++ {
		tid := "burst-" + string(rune('a'+i))
		burstIDs = append(burstIDs, tid)
		b := dispatchTermUiWithUnit(c3, &corev1.TerminalStreamEvent{
			TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
		}, float64(i)*0.15)
		if n := findTerminalReopen(b, tid); n > 0 {
			immediate += n
			openedCount[tid] += n
		}
		if tmr := findUiTimer(b, termUIReopenPrefix+tid); tmr != nil {
			deferred++
			queue = append(queue, pendingTimer{fireAt: testMonoMs + tmr.DelayMs, tid: tid, tmr: tmr})
		}
	}
	if immediate == 0 || deferred == 0 {
		t.Fatalf("expected shared cross-terminal budget to pace burst: immediate=%d deferred=%d", immediate, deferred)
	}
	for steps := 0; len(queue) > 0 && steps < 40; steps++ {
		best := 0
		for i := 1; i < len(queue); i++ {
			if queue[i].fireAt < queue[best].fireAt {
				best = i
			}
		}
		cur := queue[best]
		queue = append(queue[:best], queue[best+1:]...)
		if cur.fireAt > testMonoMs {
			testMonoMs = cur.fireAt
		}
		b := c3.Dispatch(&corev1.Event{
			NowMs:      1_700_000_000_000 + testMonoMs,
			MonoMs:     testMonoMs,
			UnitFloats: []float64{0.25},
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{TimerId: cur.tmr.TimerId, Kind: cur.tmr.Kind, Key: cur.tmr.Key},
			}}},
		})
		if n := findTerminalReopen(b, cur.tid); n > 0 {
			openedCount[cur.tid] += n
		}
		if next := findUiTimer(b, termUIReopenPrefix+cur.tid); next != nil {
			queue = append(queue, pendingTimer{fireAt: testMonoMs + next.DelayMs, tid: cur.tid, tmr: next})
		}
	}
	for _, tid := range burstIDs {
		if openedCount[tid] != 1 {
			t.Fatalf("expected deferred terminal %s to eventually open once, got %d (remaining queue=%d)", tid, openedCount[tid], len(queue))
		}
	}
}

func TestTerminalUiTerminalClosedRetriesAndExitsToEnded(t *testing.T) {
	c := New()
	defer c.Close()
	const tid = "term-eof"
	seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
	})
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true,
	})

	// Daemon "the terminal closed" (tmux control EOF) must retry with backoff instead of immediately failing.
	bEOF := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId:  tid,
		Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
		Opened:      true,
		CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_TERMINAL_CLOSED,
		Reason:      "the terminal closed",
	})
	uEOF := findTermUiUpdated(bEOF).GetUi()
	if uEOF == nil || uEOF.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING {
		t.Fatalf("expected RECONNECTING on 'the terminal closed', got %+v", uEOF)
	}
	if findUiTimer(bEOF, termUIReopenPrefix+tid) == nil {
		t.Fatalf("expected reopen backoff timer on 'the terminal closed'")
	}

	// If the session genuinely exits while retrying, refreshTerminalUIs cancels retry and moves to ENDED.
	bExited := seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_EXITED)
	uExited := findTermUiUpdated(bExited).GetUi()
	if uExited == nil || uExited.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED {
		t.Fatalf("expected ENDED once session exits, got %+v", uExited)
	}
	if !findCancelUiTimer(bExited, termUIReopenPrefix+tid) {
		t.Fatalf("expected reopen timer cancelled on ENDED")
	}
}

func TestTerminalUiEndedExitsWhenSessionResumesSameID(t *testing.T) {
	c := New()
	defer c.Close()
	const tid = "term-resume"
	seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_EXITED)
	bAttach := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
	})
	if u := findTermUiUpdated(bAttach).GetUi(); u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED {
		t.Fatalf("expected ENDED on exited session, got %+v", u)
	}

	// Session resumes reusing the same session ID -> leaves ENDED and emits TerminalReopenEffect.
	bResumed := seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	uResumed := findTermUiUpdated(bResumed).GetUi()
	if uResumed == nil || uResumed.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING {
		t.Fatalf("expected CONNECTING when resumed session reuses same ID, got %+v", uResumed)
	}
	if got := findTerminalReopen(bResumed, tid); got != 1 {
		t.Fatalf("expected 1 TerminalReopenEffect when session resumes, got %d", got)
	}
}

func TestTerminalUiPauseAndResumePreservesDraftAndBackoff(t *testing.T) {
	c := New()
	defer c.Close()
	const tid = "term-pause"
	seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
	})
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_DRAFTS, UnsentDrafts: [][]byte{[]byte("keep me")},
	})
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
	})
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_PAUSED,
	})

	bResume := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_RESUME,
	})
	uResume := findTermUiUpdated(bResume).GetUi()
	if uResume == nil || uResume.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING || uResume.UnsentDraftText != "keep me" {
		t.Fatalf("expected RESUME to preserve draft and enter CONNECTING, got %+v", uResume)
	}
	if got := findTerminalReopen(bResume, tid); got != 1 {
		t.Fatalf("expected 1 TerminalReopenEffect on RESUME, got %d", got)
	}
	// Backoff attempt count must not be reset by pause/resume (next close uses attempt 2 = 2000ms).
	bNextClose := dispatchTermUiWithUnit(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
	}, 0.5)
	if tmr := findUiTimer(bNextClose, termUIReopenPrefix+tid); tmr == nil || tmr.DelayMs != 2_000 {
		t.Fatalf("expected pause/resume not to reset backoff (want 2000ms), got %+v", tmr)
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
		meta, _ := proto.Marshal(&v1.Session{Id: "s-1", Status: status})
		testMonoMs += 10_000
		b := c.Dispatch(&corev1.Event{
			NowMs:  1_700_000_000_000 + testMonoMs,
			MonoMs: testMonoMs,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
				SeedDemoWorld: &corev1.SeedDemoWorldEvent{
					ReplaceMachines: true,
					ReplaceSessions: true,
					HoldConnecting:  proto.Bool(false),
					Machines:        []*corev1.DemoMachine{{MachineId: "m-1", Online: true}},
					Sessions:        []*corev1.DemoSession{{SessionId: "s-1", MachineId: "m-1", RawMeta: meta}},
				},
			}}},
		})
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

func TestTerminalUiOfflineAndSeedPendingCombination(t *testing.T) {
	const tid = "term-off-seed"
	const sid = "s-off-seed"
	c, legID := setupNonDemoSeedPendingCore(t, sid)

	// Expire cold-start grace first so subsequent StreamClosed settles cleanly to offline.
	testMonoMs += 20_000
	bAttach := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: sid,
	})
	seedTmr := findUiTimer(bAttach, termUISeedPrefix+tid)
	if seedTmr == nil {
		t.Fatalf("expected seed timer on online SeedPending attach")
	}

	// Relay disconnects while SeedPending is still true -> refreshTerminalUIs must
	// transition to WAITING_MACHINE (waiting_connection) and cancel seed timer.
	testMonoMs += 1_000
	bClose := c.Dispatch(&corev1.Event{
		NowMs: 1_700_000_000_000 + testMonoMs, MonoMs: testMonoMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
			StreamClosed: &corev1.StreamClosedEvent{LegId: legID, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_DISCONNECTED, DiagnosticDetail: "net down"},
		}}},
	})
	seedCancelled := findCancelUiTimer(bClose, termUISeedPrefix+tid)
	var bSettled *corev1.EffectBatch
	for _, ef := range bClose.GetEffects() {
		if tmr := ef.GetLifecycle().GetScheduleTimer(); tmr != nil && tmr.Kind == corev1.TimerKind_TIMER_KIND_LINK_GRACE {
			b := fireUiTimer(c, tmr)
			if findCancelUiTimer(b, termUISeedPrefix+tid) {
				seedCancelled = true
			}
			if findTermUiUpdated(b) != nil {
				bSettled = b
			}
		}
	}
	if bSettled == nil {
		bSettled = bClose
	}
	uOff := findTermUiUpdated(bSettled).GetUi()
	if uOff == nil || uOff.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE ||
		uOff.StatusMessage.GetKey() != text.KeyTerminalWaitingConnection || uOff.Waiting {
		t.Fatalf("offline + SeedPending must enter WAITING_MACHINE (waiting_connection, waiting=false), got %+v", uOff)
	}
	if !seedCancelled {
		t.Fatalf("expected seed timer cancelled when going offline during SeedPending")
	}

	// Direct handleTermUISeedTimer while !Ready must transition to WAITING_MACHINE, never FAILED.
	c2, leg2 := setupNonDemoSeedPendingCore(t, sid)
	bAtt2 := dispatchTermUi(c2, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: sid,
	})
	if findUiTimer(bAtt2, termUISeedPrefix+tid) == nil {
		t.Fatal("expected seed timer on c2")
	}
	// Disconnect relay, expire grace, and simulate seed timer still active (e.g. race) firing while offline.
	testMonoMs += 1_000
	bDrop2 := c2.Dispatch(&corev1.Event{
		NowMs: 1_700_000_000_000 + testMonoMs, MonoMs: testMonoMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
			StreamClosed: &corev1.StreamClosedEvent{LegId: leg2, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_DISCONNECTED},
		}}},
	})
	for _, ef := range bDrop2.GetEffects() {
		if tmr := ef.GetLifecycle().GetScheduleTimer(); tmr != nil && tmr.Kind == corev1.TimerKind_TIMER_KIND_LINK_GRACE {
			fireUiTimer(c2, tmr)
		}
	}
	// Exercise handleTermUISeedTimer directly while offline + SeedPending (e.g. timer fires
	// before cancellation settles): must enter WAITING_MACHINE, never FAILED.
	testMonoMs += 20_000
	h2 := c2.m.termHistories[tid]
	h2.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING
	h2.SeedTimerActive = true
	prev2, ctx2 := c2.m.sync.BeginStep()
	effs := c2.handleTermUISeedTimer(ctx2, tid)
	c2.m.sync.EndStep(prev2, ctx2)
	uSeedOff := findTermUiUpdated(&corev1.EffectBatch{Effects: effs}).GetUi()
	if uSeedOff == nil || uSeedOff.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE ||
		uSeedOff.StatusMessage.GetKey() != text.KeyTerminalWaitingConnection {
		t.Fatalf("seed timer firing while offline must enter WAITING_MACHINE (not FAILED), got %+v", uSeedOff)
	}

	// Recover relay while SeedPending is still true -> WAITING_MACHINE returns to CONNECTING with fresh seed timer.
	testMonoMs += 1_000
	bReconn := c.Dispatch(&corev1.Event{
		NowMs: 1_700_000_000_000 + testMonoMs, MonoMs: testMonoMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_RECONNECT_NOW},
		}}},
	})
	var newLeg uint64
	for _, ef := range bReconn.GetEffects() {
		if os := ef.GetTransport().GetOpenStream(); os != nil {
			newLeg = os.LegId
		}
	}
	if newLeg == 0 {
		t.Fatal("expected OpenStream on RECONNECT_NOW")
	}
	testMonoMs += 10
	bBack := c.Dispatch(&corev1.Event{
		NowMs: 1_700_000_000_000 + testMonoMs, MonoMs: testMonoMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: newLeg, ServerTimeMs: 1_700_000_000_000 + testMonoMs},
		}}},
	})
	uBack := findTermUiUpdated(bBack).GetUi()
	if uBack == nil || uBack.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING || !uBack.Waiting {
		t.Fatalf("expected CONNECTING (waiting for seed) when relay recovers while SeedPending, got %+v", uBack)
	}
	if findUiTimer(bBack, termUISeedPrefix+tid) == nil {
		t.Fatalf("expected fresh seed timer when relay recovers while SeedPending")
	}
}

func TestTerminalUiOpenTimeoutBackoffAndCancellation(t *testing.T) {
	c := New()
	defer c.Close()
	const tid = "term-open-to"
	seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)

	bAttach := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
	})
	if findTerminalReopen(bAttach, tid) != 1 {
		t.Fatalf("expected initial TerminalReopenEffect on attach")
	}
	openTmr := findUiTimer(bAttach, termUIOpenPrefix+tid)
	if openTmr == nil || openTmr.DelayMs != termUIOpenTimeoutMs {
		t.Fatalf("expected %dms opening timeout timer on attach, got %+v", termUIOpenTimeoutMs, openTmr)
	}

	// Each hung open attempt times out, counts as a retryable failure into backoff,
	// and eventually exhausts into FAILED with timeout details.
	var prevDelay int64
	for i := 0; i < len(termUIReopenDelaysMs); i++ {
		testMonoMs += openTmr.DelayMs
		bTO := c.Dispatch(&corev1.Event{
			NowMs:      1_700_000_000_000 + testMonoMs,
			MonoMs:     testMonoMs,
			UnitFloats: []float64{0.5},
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{TimerId: openTmr.TimerId, Kind: openTmr.Kind, Key: openTmr.Key},
			}}},
		})
		reopenTmr := findUiTimer(bTO, termUIReopenPrefix+tid)
		if reopenTmr == nil || reopenTmr.DelayMs <= prevDelay {
			t.Fatalf("attempt %d: expected escalating reopen timer > %d, got %+v", i, prevDelay, reopenTmr)
		}
		prevDelay = reopenTmr.DelayMs
		bReopen := fireUiTimer(c, reopenTmr)
		if findTerminalReopen(bReopen, tid) != 1 {
			t.Fatalf("attempt %d: expected TerminalReopenEffect after backoff", i)
		}
		openTmr = findUiTimer(bReopen, termUIOpenPrefix+tid)
		if openTmr == nil || openTmr.DelayMs != termUIOpenTimeoutMs {
			t.Fatalf("attempt %d: expected fresh open timeout timer after reopen, got %+v", i, openTmr)
		}
	}
	// Final (5th) hung open attempt exhausts attempts -> FAILED.
	bFinal := fireUiTimer(c, openTmr)
	uFinal := findTermUiUpdated(bFinal).GetUi()
	if uFinal == nil || uFinal.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED ||
		uFinal.StatusMessage.GetKey() != text.KeyTerminalFailedRetriesExhausted ||
		uFinal.DetailsText.GetKey() != text.KeyErrorsConnectionTimedOut {
		t.Fatalf("expected FAILED (retries exhausted, timeout details), got %+v", uFinal)
	}

	// LIVE cancels active open timer.
	bManual := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_MANUAL_RECONNECT,
	})
	liveOpenTmr := findUiTimer(bManual, termUIOpenPrefix+tid)
	if liveOpenTmr == nil {
		t.Fatal("expected open timer on manual reconnect")
	}
	bLive := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true,
	})
	if !findCancelUiTimer(bLive, termUIOpenPrefix+tid) {
		t.Fatalf("expected LIVE to cancel open timer")
	}
	if bStale := fireUiTimer(c, liveOpenTmr); findTermUiUpdated(bStale) != nil {
		t.Fatalf("stale open timer after LIVE must be ignored")
	}
}

func TestTerminalUiBackgroundAttachPausesUntilForegroundResume(t *testing.T) {
	c := New()
	defer c.Close()
	const tid = "term-bg-attach"
	seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)

	// Move Core into background before attaching terminal pane.
	testMonoMs += 10
	c.Dispatch(&corev1.Event{
		NowMs: 1_700_000_000_000 + testMonoMs, MonoMs: testMonoMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND},
		}}},
	})
	bAttach := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
	})
	uAttach := findTermUiUpdated(bAttach).GetUi()
	if uAttach == nil || uAttach.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_PAUSED {
		t.Fatalf("expected PAUSED when attaching while backgrounded, got %+v", uAttach)
	}
	if findTerminalReopen(bAttach, tid) != 0 {
		t.Fatalf("must not emit TerminalReopenEffect while backgrounded")
	}
	if findUiTimer(bAttach, termUIOpenPrefix+tid) != nil {
		t.Fatalf("must not start opening timeout timer while backgrounded")
	}

	// Return to foreground and resume -> Core emits TerminalReopenEffect and enters CONNECTING.
	testMonoMs += 10
	c.Dispatch(&corev1.Event{
		NowMs: 1_700_000_000_000 + testMonoMs, MonoMs: testMonoMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND},
		}}},
	})
	bResume := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_RESUME,
	})
	uResume := findTermUiUpdated(bResume).GetUi()
	if uResume == nil || uResume.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING {
		t.Fatalf("expected CONNECTING after foreground resume, got %+v", uResume)
	}
	if findTerminalReopen(bResume, tid) != 1 {
		t.Fatalf("expected 1 TerminalReopenEffect after foreground resume")
	}
}

func TestTerminalUiMachineOfflineRequiresRelayConnected(t *testing.T) {
	const tid = "term-mach-off"
	const sid = "s-mach-off"
	c, legID := setupNonDemoSeedPendingCore(t, sid)
	c.m.sync.SecurityEngine().SeedSessionKey(sid, bytes.Repeat([]byte{0x42}, 32))

	// Put machine m-1 offline while relay IS connected -> waiting_machine copy.
	rawOff, _ := proto.Marshal(&v1.ServerFrame{
		Kind: &v1.ServerFrame_MachineUpdated{
			MachineUpdated: &v1.MachineUpdated{Machine: &v1.Machine{Id: "m-1", Online: false}},
		},
	})
	testMonoMs += 10
	c.Dispatch(&corev1.Event{
		NowMs: 1_700_000_000_000 + testMonoMs, MonoMs: testMonoMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
			StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: legID, RawServerFrame: rawOff},
		}}},
	})
	bAttach := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: sid,
	})
	uOff := findTermUiUpdated(bAttach).GetUi()
	if uOff == nil || uOff.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE ||
		uOff.StatusMessage.GetKey() != text.KeyTerminalWaitingMachine {
		t.Fatalf("expected waiting_machine when relay is connected and machine is offline, got %+v", uOff)
	}

	// Now disconnect relay while machine m-1's stale Online=false remains -> must switch to waiting_connection.
	testMonoMs += 1_000
	bDrop := c.Dispatch(&corev1.Event{
		NowMs: 1_700_000_000_000 + testMonoMs, MonoMs: testMonoMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
			StreamClosed: &corev1.StreamClosedEvent{LegId: legID, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_DISCONNECTED},
		}}},
	})
	var bAfter *corev1.EffectBatch
	for _, ef := range bDrop.GetEffects() {
		if tmr := ef.GetLifecycle().GetScheduleTimer(); tmr != nil && tmr.Kind == corev1.TimerKind_TIMER_KIND_LINK_GRACE {
			bAfter = fireUiTimer(c, tmr)
		}
	}
	if bAfter == nil {
		bAfter = bDrop
	}
	uRelayOff := findTermUiUpdated(bAfter).GetUi()
	if uRelayOff == nil {
		uRelayOff = findTermUiUpdated(bDrop).GetUi()
	}
	if uRelayOff == nil || uRelayOff.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE ||
		uRelayOff.StatusMessage.GetKey() != text.KeyTerminalWaitingConnection {
		t.Fatalf("expected waiting_connection when relay disconnects (even with stale Machine.Online=false), got %+v", uRelayOff)
	}
}

func TestTerminalUiEndedFlipDoesNotTightLoop(t *testing.T) {
	c := New()
	defer c.Close()
	const tid = "term-end-flip"
	seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId: tid, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1",
	})

	// 1. CLOSED(SESSION_EXITED) before SessionUpdated marks Exited=true: unrelated reachability
	// flicker (without Exited flipping true->false) must stay ENDED and emit 0 reopens.
	bEnd := dispatchTermUi(c, &corev1.TerminalStreamEvent{
		TerminalId:  tid,
		Kind:        corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED,
		CloseReason: corev1.TerminalStateReason_TERMINAL_STATE_REASON_SESSION_EXITED,
	})
	if u := findTermUiUpdated(bEnd).GetUi(); u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED {
		t.Fatalf("expected ENDED on SESSION_EXITED close, got %+v", u)
	}
	bOff := seedTermSession(c, "s-1", false, v1.SessionStatus_SESSION_STATUS_RUNNING)
	bOn := seedTermSession(c, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	if findTerminalReopen(bOff, tid) != 0 || findTerminalReopen(bOn, tid) != 0 {
		t.Fatalf("unrelated reachability flicker after SESSION_EXITED close must not leave ENDED")
	}
	if u := findTermUiUpdated(bOn).GetUi(); u == nil || u.Phase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED {
		t.Fatalf("expected phase to remain ENDED without true->false Exited flip, got %+v", u)
	}

	// 2. Rapid EXITED <-> RUNNING flips at the same timestamp must be throttled by shared reopen budget.
	immediateReopens := 0
	deferredTimers := 0
	for i := 0; i < 10; i++ {
		for _, status := range []v1.SessionStatus{v1.SessionStatus_SESSION_STATUS_EXITED, v1.SessionStatus_SESSION_STATUS_RUNNING} {
			meta, _ := proto.Marshal(&v1.Session{Id: "s-1", Status: status})
			b := c.Dispatch(&corev1.Event{
				NowMs: 1_700_000_000_000 + testMonoMs, MonoMs: testMonoMs,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
					SeedDemoWorld: &corev1.SeedDemoWorldEvent{
						ReplaceMachines: true,
						ReplaceSessions: true,
						HoldConnecting:  proto.Bool(false),
						Machines:        []*corev1.DemoMachine{{MachineId: "m-1", Online: true}},
						Sessions:        []*corev1.DemoSession{{SessionId: "s-1", MachineId: "m-1", RawMeta: meta}},
					},
				}}},
			})
			immediateReopens += findTerminalReopen(b, tid)
			if findUiTimer(b, termUIReopenPrefix+tid) != nil {
				deferredTimers++
			}
		}
	}
	if immediateReopens == 0 || immediateReopens >= 10 || deferredTimers == 0 {
		t.Fatalf("rapid ENDED<->RUNNING flips must be throttled by reopen budget: immediate=%d deferred=%d", immediateReopens, deferredTimers)
	}
}

func TestTerminalUiDisposedCancelsStableSeedAndOpenTimers(t *testing.T) {
	// 1. DISPOSED cancels active stable timer.
	c1 := New()
	defer c1.Close()
	const tid1 = "term-disp-stable"
	seedTermSession(c1, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	dispatchTermUi(c1, &corev1.TerminalStreamEvent{TerminalId: tid1, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1"})
	dispatchTermUi(c1, &corev1.TerminalStreamEvent{TerminalId: tid1, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED})
	bLive := dispatchTermUi(c1, &corev1.TerminalStreamEvent{TerminalId: tid1, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE, Opened: true})
	stableTmr := findUiTimer(bLive, termUIStablePrefix+tid1)
	if stableTmr == nil {
		t.Fatal("expected active stable timer on LIVE after reconnect")
	}
	bDisp1 := dispatchTermUi(c1, &corev1.TerminalStreamEvent{TerminalId: tid1, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_DISPOSED})
	if !findCancelUiTimer(bDisp1, termUIStablePrefix+tid1) {
		t.Fatalf("expected DISPOSED to cancel stable timer")
	}
	if bStale := fireUiTimer(c1, stableTmr); len(bStale.GetEffects()) != 0 {
		t.Fatalf("stale stable timer after DISPOSED must emit 0 effects, got %d", len(bStale.GetEffects()))
	}

	// 2. DISPOSED cancels active seed timer.
	const tid2 = "term-disp-seed"
	const sid2 = "s-disp-seed"
	c2, _ := setupNonDemoSeedPendingCore(t, sid2)
	bAtt2 := dispatchTermUi(c2, &corev1.TerminalStreamEvent{TerminalId: tid2, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: sid2})
	seedTmr := findUiTimer(bAtt2, termUISeedPrefix+tid2)
	if seedTmr == nil {
		t.Fatal("expected active seed timer on SeedPending attach")
	}
	bDisp2 := dispatchTermUi(c2, &corev1.TerminalStreamEvent{TerminalId: tid2, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_DISPOSED})
	if !findCancelUiTimer(bDisp2, termUISeedPrefix+tid2) {
		t.Fatalf("expected DISPOSED to cancel seed timer")
	}
	if bStale := fireUiTimer(c2, seedTmr); findTermUiUpdated(bStale) != nil || findTerminalReopen(bStale, tid2) != 0 {
		t.Fatalf("stale seed timer after DISPOSED must emit 0 terminal effects, got %+v", bStale.GetEffects())
	}

	// 3. DISPOSED cancels active open timer.
	c3 := New()
	defer c3.Close()
	const tid3 = "term-disp-open"
	seedTermSession(c3, "s-1", true, v1.SessionStatus_SESSION_STATUS_RUNNING)
	bAtt3 := dispatchTermUi(c3, &corev1.TerminalStreamEvent{TerminalId: tid3, UiOp: corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH, SessionId: "s-1"})
	openTmr := findUiTimer(bAtt3, termUIOpenPrefix+tid3)
	if openTmr == nil {
		t.Fatal("expected active open timer on attach")
	}
	bDisp3 := dispatchTermUi(c3, &corev1.TerminalStreamEvent{TerminalId: tid3, Kind: corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_DISPOSED})
	if !findCancelUiTimer(bDisp3, termUIOpenPrefix+tid3) {
		t.Fatalf("expected DISPOSED to cancel open timer")
	}
	if bStale := fireUiTimer(c3, openTmr); len(bStale.GetEffects()) != 0 {
		t.Fatalf("stale open timer after DISPOSED must emit 0 effects, got %d", len(bStale.GetEffects()))
	}
}
