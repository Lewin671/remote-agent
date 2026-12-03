package sync

import (
	"bytes"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

func TestTerminalPipeG5_DirectDcSendMessageAndTransitionalMode(t *testing.T) {
	payload := []byte("sealed-terminal-input-envelope")
	legID := []byte("leg-0001")

	t.Run("migrated_leg_pipe_dual_send_and_direct_only", func(t *testing.T) {
		e := NewEngine()
		e.HandleEvent(&corev1.Event{
			NowMs:  10_000,
			MonoMs: 1_000,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
				TransportConfig: &corev1.TransportConfigEvent{
					Supported:       true,
					TerminalLegPipe: true,
				},
			}}},
		})

		// Dual-send: emits TerminalRelaySendEffect (with exact leg_id) AND
		// DirectDcSendMessageEffect (send_id=0 fire-and-forget) with identical bytes,
		// and ZERO TerminalDirectSendEffect.
		prev, ctx := e.BeginStep()
		e.emitCoordEffects(ctx, []transport.CoordEffect{
			transport.CoordTerminalSend{
				StreamID:       "stream-1",
				SendRelay:      true,
				RelayLegID:     legID,
				DirectPCID:     42,
				SealedEnvelope: payload,
			},
		})
		res := e.EndStep(prev, ctx)

		var relaySend *corev1.TerminalRelaySendEffect
		var dcSend *corev1.DirectDcSendMessageEffect
		for _, eff := range res.Effects {
			if eff.GetTransport().GetTerminalDirectSend() != nil {
				t.Fatalf("migrated terminal_leg_pipe must not emit TerminalDirectSendEffect: %+v", eff)
			}
			if r := eff.GetTransport().GetTerminalRelaySend(); r != nil {
				relaySend = r
			}
			if d := eff.GetTransport().GetDirectDcSendMessage(); d != nil {
				dcSend = d
			}
		}
		if relaySend == nil || relaySend.StreamId != "stream-1" || !bytes.Equal(relaySend.LegId, legID) || !bytes.Equal(relaySend.SealedEnvelope, payload) {
			t.Fatalf("unexpected TerminalRelaySendEffect: %+v", relaySend)
		}
		if dcSend == nil || dcSend.PcId != 42 || dcSend.SendId != 0 || !bytes.Equal(dcSend.Payload, payload) {
			t.Fatalf("unexpected DirectDcSendMessageEffect: %+v", dcSend)
		}

		// Direct-only (relay leg down): emits ONLY DirectDcSendMessageEffect(send_id=0).
		prev2, ctx2 := e.BeginStep()
		e.emitCoordEffects(ctx2, []transport.CoordEffect{
			transport.CoordTerminalSend{
				StreamID:       "stream-1",
				SendRelay:      false,
				DirectPCID:     42,
				SealedEnvelope: payload,
			},
		})
		res2 := e.EndStep(prev2, ctx2)

		var relaySend2 *corev1.TerminalRelaySendEffect
		var dcSend2 *corev1.DirectDcSendMessageEffect
		for _, eff := range res2.Effects {
			if eff.GetTransport().GetTerminalDirectSend() != nil {
				t.Fatalf("migrated terminal_leg_pipe must not emit TerminalDirectSendEffect: %+v", eff)
			}
			if r := eff.GetTransport().GetTerminalRelaySend(); r != nil {
				relaySend2 = r
			}
			if d := eff.GetTransport().GetDirectDcSendMessage(); d != nil {
				dcSend2 = d
			}
		}
		if relaySend2 != nil {
			t.Fatalf("direct-only send must not emit TerminalRelaySendEffect: %+v", relaySend2)
		}
		if dcSend2 == nil || dcSend2.PcId != 42 || dcSend2.SendId != 0 || !bytes.Equal(dcSend2.Payload, payload) {
			t.Fatalf("unexpected direct-only DirectDcSendMessageEffect: %+v", dcSend2)
		}
	})

	t.Run("transitional_android_ios_keeps_terminal_direct_send", func(t *testing.T) {
		e := NewEngine()
		// Default TerminalLegPipe=false preserves TerminalDirectSendEffect so Android/iOS
		// outPendingFrames keeps decrementing until those shells migrate.
		prev, ctx := e.BeginStep()
		e.emitCoordEffects(ctx, []transport.CoordEffect{
			transport.CoordTerminalSend{
				StreamID:       "stream-legacy",
				SendRelay:      false,
				DirectPCID:     77,
				SealedEnvelope: payload,
			},
		})
		res := e.EndStep(prev, ctx)

		var legacy *corev1.TerminalDirectSendEffect
		for _, eff := range res.Effects {
			if eff.GetTransport().GetTerminalRelaySend() != nil || eff.GetTransport().GetDirectDcSendMessage() != nil {
				t.Fatalf("transitional mode must not emit split terminal send effects: %+v", eff)
			}
			if s := eff.GetTransport().GetTerminalDirectSend(); s != nil {
				legacy = s
			}
		}
		if legacy == nil || legacy.StreamId != "stream-legacy" || legacy.DirectPcId != 77 || !bytes.Equal(legacy.SealedEnvelope, payload) {
			t.Fatalf("expected transitional TerminalDirectSendEffect, got %+v", legacy)
		}
	})
}

func TestTerminalPipeG5_LegSwitchExplicitlyClosesOldLegAndTracksNewLeg(t *testing.T) {
	leg1 := []byte("leg-initial-0001")
	leg2 := []byte("leg-replace-0002")
	staleLeg := []byte("leg-stale-999999")

	t.Run("migrated_leg_pipe_closes_old_leg_and_stale_leg", func(t *testing.T) {
		e := NewEngine()
		e.nowMs = 10_000
		e.terminalLegPipe = true
		ts := &activeTerminal{
			opID:             1,
			streamID:         "stream-leg",
			sessionID:        "sess-1",
			machineID:        "mac-1",
			initialLegID:     bytes.Clone(leg1),
			requestedLegs:    map[string]bool{string(leg1): true},
			initialLegOpened: true,
			openConfirmed:    true,
			legTokens:        map[string]string{string(leg1): "tok-1"},
		}
		e.activeTerminals = map[string]*activeTerminal{"stream-leg": ts}
		_ = e.ensureTransportCoord().TerminalDirectOpen(e.nowMs, ts.streamID, ts.machineID, ts.sessionID, leg1)
		_ = e.ensureTransportCoord().TerminalDirectLeg(e.nowMs, ts.streamID, leg1, false, true, 0)

		// Core opens replacement leg2 while leg1 is still present in openLegs.
		prev1, ctx1 := e.BeginStep()
		e.emitTerminalAttachSocket(ctx1, ts, leg2, ts.machineID, "tok-1")
		openRes := e.EndStep(prev1, ctx1)
		var openEff *corev1.TerminalOpenSocketEffect
		for _, eff := range openRes.Effects {
			if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
				openEff = os
			}
		}
		if openEff == nil || !bytes.Equal(openEff.LegId, leg2) ||
			openEff.MaxInboundFrames != TerminalMaxInboundQueueFrames ||
			openEff.MaxInboundBytes != TerminalMaxInboundQueueBytes ||
			openEff.MaxInboundFrameBytes != TerminalMaxInboundFrameBytes {
			t.Fatalf("unexpected attach TerminalOpenSocketEffect: %+v", openEff)
		}

		// leg2 opens -> Core must explicitly close leg1 (non-empty LegId == leg1).
		_, resOpen2 := e.HandleEvent(&corev1.Event{
			NowMs:  10_050,
			MonoMs: 1_050,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{
					StreamId: ts.streamID,
					LegId:    leg2,
					Opened:   true,
				},
			}}},
		})
		var closedLeg []byte
		for _, eff := range resOpen2.Effects {
			if cs := eff.GetTransport().GetTerminalCloseSocket(); cs != nil {
				closedLeg = cs.LegId
			}
		}
		if !bytes.Equal(closedLeg, leg1) {
			t.Fatalf("expected explicit TerminalCloseSocketEffect for old leg %q, got %q", leg1, closedLeg)
		}
		if ts.requestedLegs[string(leg1)] || !ts.requestedLegs[string(leg2)] {
			t.Fatalf("requestedLegs = %v, want only %q", ts.requestedLegs, leg2)
		}

		// Sending input after leg switch must target leg2 on TerminalRelaySendEffect.
		prevSend, ctxSend := e.BeginStep()
		e.emitCoordEffects(ctxSend, e.ensureTransportCoord().TerminalDirectInput(
			10_060, ts.streamID, 1, true, 0, []byte("env-on-leg2"), bytes.Repeat([]byte{1}, 32),
		))
		sendRes := e.EndStep(prevSend, ctxSend)
		var relaySend *corev1.TerminalRelaySendEffect
		for _, eff := range sendRes.Effects {
			if r := eff.GetTransport().GetTerminalRelaySend(); r != nil {
				relaySend = r
			}
		}
		if relaySend == nil || !bytes.Equal(relaySend.LegId, leg2) {
			t.Fatalf("expected TerminalRelaySendEffect on new leg %q, got %+v", leg2, relaySend)
		}

		// A stale/unknown leg reporting opened must be closed explicitly without switching activeLegID.
		_, resStale := e.HandleEvent(&corev1.Event{
			NowMs:  10_070,
			MonoMs: 1_070,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{
					StreamId: ts.streamID,
					LegId:    staleLeg,
					Opened:   true,
				},
			}}},
		})
		var closedStale []byte
		for _, eff := range resStale.Effects {
			if cs := eff.GetTransport().GetTerminalCloseSocket(); cs != nil {
				closedStale = cs.LegId
			}
		}
		if !bytes.Equal(closedStale, staleLeg) {
			t.Fatalf("expected stale leg %q to be explicitly closed, got %q", staleLeg, closedStale)
		}
		if !ts.requestedLegs[string(leg2)] || ts.requestedLegs[string(staleLeg)] {
			t.Fatalf("stale leg open must not alter requestedLegs, got %v", ts.requestedLegs)
		}
	})

	t.Run("transitional_mode_does_not_emit_per_leg_close_for_android_ios", func(t *testing.T) {
		e := NewEngine()
		e.nowMs = 10_000
		e.terminalLegPipe = false
		ts := &activeTerminal{
			opID:             1,
			streamID:         "stream-legacy-leg",
			sessionID:        "sess-1",
			machineID:        "mac-1",
			initialLegID:     bytes.Clone(leg1),
			requestedLegs:    map[string]bool{string(leg1): true, string(leg2): true},
			initialLegOpened: true,
			openConfirmed:    true,
			legTokens:        map[string]string{string(leg1): "tok-1"},
		}
		e.activeTerminals = map[string]*activeTerminal{"stream-legacy-leg": ts}
		_ = e.ensureTransportCoord().TerminalDirectOpen(e.nowMs, ts.streamID, ts.machineID, ts.sessionID, leg1)
		_ = e.ensureTransportCoord().TerminalDirectLeg(e.nowMs, ts.streamID, leg1, false, true, 0)

		_, res := e.HandleEvent(&corev1.Event{
			NowMs:  10_050,
			MonoMs: 1_050,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{
					StreamId: ts.streamID,
					LegId:    leg2,
					Opened:   true,
				},
			}}},
		})
		for _, eff := range res.Effects {
			if cs := eff.GetTransport().GetTerminalCloseSocket(); cs != nil {
				t.Fatalf("transitional mode must not emit per-leg TerminalCloseSocketEffect (Android/iOS ignore leg_id and close all): %+v", cs)
			}
		}
	})
}

func TestTerminalPipeG5_StructuredRecoveringAndReconciledStates(t *testing.T) {
	e := NewEngine()
	e.nowMs = 10_000
	ts := &activeTerminal{
		opID:             9,
		streamID:         "stream-rec",
		sessionID:        "sess-1",
		machineID:        "mac-1",
		initialLegID:     []byte("leg-rec-1"),
		initialLegOpened: true,
		openConfirmed:    true,
	}
	e.activeTerminals = map[string]*activeTerminal{"stream-rec": ts}

	// Reconnecting -> structured RECOVERING state + reason.
	prev1, ctx1 := e.BeginStep()
	e.handleTerminalCoordState(ctx1, transport.CoordTerminalState{
		StreamID: ts.streamID,
		State:    transport.TermStateReconnecting,
		Reason:   "relay_closed",
	})
	res1 := e.EndStep(prev1, ctx1)
	var st1 *corev1.TerminalStateChangedEffect
	for _, eff := range res1.Effects {
		if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
			st1 = s
		}
	}
	if st1 == nil ||
		st1.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_RECOVERING ||
		st1.Reason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_RECOVERING {
		t.Fatalf("expected structured RECOVERING state/reason, got %+v", st1)
	}

	// Duplicate reconnecting while already recovering is suppressed.
	prevDup, ctxDup := e.BeginStep()
	e.handleTerminalCoordState(ctxDup, transport.CoordTerminalState{
		StreamID: ts.streamID,
		State:    transport.TermStateReconnecting,
		Reason:   "no_leg",
	})
	if resDup := e.EndStep(prevDup, ctxDup); len(resDup.Effects) != 0 {
		t.Fatalf("duplicate reconnecting must not re-emit state effect, got %+v", resDup.Effects)
	}

	// Live after recovering -> structured RECONCILED state + reason.
	prev2, ctx2 := e.BeginStep()
	e.handleTerminalCoordState(ctx2, transport.CoordTerminalState{
		StreamID: ts.streamID,
		State:    transport.TermStateLive,
		Reason:   "reconciled",
	})
	res2 := e.EndStep(prev2, ctx2)
	var st2 *corev1.TerminalStateChangedEffect
	for _, eff := range res2.Effects {
		if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
			st2 = s
		}
	}
	if st2 == nil ||
		st2.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_RECONCILED ||
		st2.Reason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_RECONCILED {
		t.Fatalf("expected structured RECONCILED state/reason, got %+v", st2)
	}
}

func TestTerminalPipeG5_ClosedSupersededLegDoesNotPolluteLastSocketErr(t *testing.T) {
	leg1 := []byte("leg-old-00000001")
	leg2 := []byte("leg-new-00000002")

	e := NewEngine()
	e.nowMs = 10_000
	e.terminalLegPipe = true
	ts := &activeTerminal{
		opID:             10,
		streamID:         "stream-stale-err",
		sessionID:        "sess-1",
		machineID:        "mac-1",
		initialLegID:     bytes.Clone(leg1),
		requestedLegs:    map[string]bool{string(leg1): true},
		initialLegOpened: true,
		openConfirmed:    true,
		legTokens:        map[string]string{string(leg1): "tok-1"},
	}
	e.activeTerminals = map[string]*activeTerminal{"stream-stale-err": ts}
	_ = e.ensureTransportCoord().TerminalDirectOpen(e.nowMs, ts.streamID, ts.machineID, ts.sessionID, leg1)
	_ = e.ensureTransportCoord().TerminalDirectLeg(e.nowMs, ts.streamID, leg1, false, true, 0)

	// Core requests replacement leg2, then leg2 opens -> Core actively closes leg1.
	prev, ctx := e.BeginStep()
	e.emitTerminalAttachSocket(ctx, ts, leg2, ts.machineID, "tok-1")
	_ = e.EndStep(prev, ctx)
	_, _ = e.HandleEvent(&corev1.Event{
		NowMs:  10_020,
		MonoMs: 1_020,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
			TerminalSocket: &corev1.TerminalSocketEvent{StreamId: ts.streamID, LegId: leg2, Opened: true},
		}}},
	})

	// Superseded leg1 later reports Closed + Error -> must NOT pollute lastSocketErr!
	_, _ = e.HandleEvent(&corev1.Event{
		NowMs:  10_030,
		MonoMs: 1_030,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
			TerminalSocket: &corev1.TerminalSocketEvent{
				StreamId: ts.streamID,
				LegId:    leg1,
				Closed:   true,
				Error:    "stale-old-leg-error",
			},
		}}},
	})

	// Active leg2 closes cleanly without error -> final state must NOT carry stale-old-leg-error.
	_, resClose := e.HandleEvent(&corev1.Event{
		NowMs:  10_040,
		MonoMs: 1_040,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
			TerminalSocket: &corev1.TerminalSocketEvent{
				StreamId: ts.streamID,
				LegId:    leg2,
				Closed:   true,
			},
		}}},
	})
	var finalState *corev1.TerminalStateChangedEffect
	for _, eff := range resClose.Effects {
		if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
			finalState = s
		}
	}
	if finalState == nil || finalState.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED {
		t.Fatalf("expected CLOSED state when active leg2 closes, got %+v", finalState)
	}
	if finalState.Reason == corev1.TerminalStateReason_TERMINAL_STATE_REASON_SOCKET_ERROR ||
		finalState.GetReasonText().GetLiteral() == "stale-old-leg-error" {
		t.Fatalf("superseded leg error polluted final terminal state: %+v", finalState)
	}
}
