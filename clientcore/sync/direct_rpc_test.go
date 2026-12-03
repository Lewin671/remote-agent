package sync

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/outcome"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func enableBytePipe(h *directSyncHarness) {
	h.t.Helper()
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
			TransportConfig: &corev1.TransportConfigEvent{
				Supported:        true,
				Account:          h.account,
				ProtocolVersion:  PeerVersion,
				ServerHost:       "127.0.0.1",
				PlatformAgent:    "TestBrowser/1.0",
				DirectDcBytePipe: true,
			},
		}}},
	})
}

func findDirectDcSend(effs []*corev1.Effect) *corev1.DirectDcSendMessageEffect {
	for _, eff := range effs {
		if s := eff.GetTransport().GetDirectDcSendMessage(); s != nil {
			return s
		}
	}
	return nil
}

func findDirectRpcTimer(effs []*corev1.Effect) *corev1.ScheduleTimerEffect {
	for _, eff := range effs {
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil &&
			st.Kind == corev1.TimerKind_TIMER_KIND_DIRECT_SESSION &&
			len(st.Key) > len(directRpcTimerPrefix) &&
			st.Key[:len(directRpcTimerPrefix)] == directRpcTimerPrefix {
			return st
		}
	}
	return nil
}

func findCancelDirectRpcTimer(effs []*corev1.Effect, key string) bool {
	for _, eff := range effs {
		if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil &&
			ct.Kind == corev1.TimerKind_TIMER_KIND_DIRECT_SESSION &&
			ct.Key == key {
			return true
		}
	}
	return false
}

// TestDirectBytePipeWireByteIdentity proves that DirectDcSendMessageEffect.Payload
// and DirectSignalSendEffect.RawPeerFrame are byte-for-byte identical to the
// legacy shell-assembled wire bytes (no wire protocol change).
func TestDirectBytePipeWireByteIdentity(t *testing.T) {
	// 1. DirectSignalSendEffect.RawPeerFrame vs shell-encoded v1.PeerFrame.
	hSig := newDirectSyncHarness(t)
	hSig.connectMainAndList("s-id")
	hSig.driveDirectHandshake()
	enableBytePipe(hSig)
	// Unwatching s-id triggers a DirectEventSubscription control signal (DirectSignalSendEffect).
	sigStep := hSig.step(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-id", Watched: false},
		}}},
	})
	sigEffs := hSig.drainCryptoEffects(sigStep.Effects)
	var sigSend *corev1.DirectSignalSendEffect
	for _, eff := range sigEffs {
		if s := eff.GetTransport().GetDirectSignalSend(); s != nil {
			sigSend = s
			break
		}
	}
	if sigSend == nil {
		t.Fatal("expected DirectSignalSendEffect during handshake")
	}
	wantPeerFrame := mustMarshal(&v1.PeerFrame{
		Kind: &v1.PeerFrame_DirectedPeerFrame{
			DirectedPeerFrame: &v1.DirectedPeerFrame{
				ToDevice:   sigSend.ToDevice,
				FrameClass: v1.FrameClass(sigSend.FrameClass),
				FrameId:    sigSend.FrameId,
				Sealed:     sigSend.Sealed,
			},
		},
	})
	if !bytes.Equal(sigSend.RawPeerFrame, wantPeerFrame) {
		t.Fatalf("RawPeerFrame bytes differ from legacy PeerFrame encoding: got %dB want %dB", len(sigSend.RawPeerFrame), len(wantPeerFrame))
	}

	// 2. DirectDcSendMessageEffect.Payload vs legacy DispatchCommandEffect.RawSealedEnvelope
	//    for the exact same sealed PreparedCommand must be byte-for-byte identical.
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-cmd")
	h.driveDirectHandshake()
	h.step(&corev1.Event{
		RandomIds:  []string{"fixed-req-1", "fixed-att-1", "fixed-att-2"},
		UnitFloats: []float64{0.5, 0.5},
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{RandomBytes: bytes.Repeat([]byte{0x33}, 128)},
		}}},
	})
	reqID, ok, legacyEffs := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		Command: &v1.Command{
			Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}},
		},
	})
	if !ok {
		t.Fatal("legacy submit failed")
	}
	var legacyBytes []byte
	for _, eff := range legacyEffs {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.RouteLeg == corev1.CommandRouteLeg_COMMAND_ROUTE_LEG_DIRECT {
			legacyBytes = dc.RawSealedEnvelope
		}
	}
	if len(legacyBytes) == 0 {
		t.Fatal("expected legacy direct DispatchCommandEffect.RawSealedEnvelope")
	}
	prep := h.eng.inFlightCmds[reqID]
	if prep == nil || prep.SealedEnvelope == nil {
		t.Fatal("expected sealed PreparedCommand")
	}
	enableBytePipe(h)
	resNew := h.eng.Run(func(ctx *StepContext) {
		h.eng.emitCommandLeg(ctx, prep, false, "att-byte-pipe", corev1.CommandRouteLeg_COMMAND_ROUTE_LEG_DIRECT, directRouteArg{
			pcID:      h.readPCID,
			timeoutMs: 3_000,
		})
	})
	for _, eff := range resNew.Effects {
		if eff.GetTransport().GetDispatchCommand() != nil {
			t.Fatal("byte-pipe mode must not emit DispatchCommandEffect")
		}
	}
	send := findDirectDcSend(resNew.Effects)
	if send == nil {
		t.Fatal("expected DirectDcSendMessageEffect in byte-pipe mode")
	}
	if !bytes.Equal(legacyBytes, send.Payload) {
		t.Fatalf("direct sealed envelope bytes differ: legacy=%dB new=%dB", len(legacyBytes), len(send.Payload))
	}
}

func TestDirectBytePipeRpcHappyPathAndEarlyReply(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-1")
	h.driveDirectHandshake()
	enableBytePipe(h)

	// Happy path: DirectDcSendResult(ok=true) then DirectDcMessageReceived.
	reqID, ok, effs := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
	})
	if !ok {
		t.Fatal("expected submit ok")
	}
	send := findDirectDcSend(effs)
	timer := findDirectRpcTimer(effs)
	if send == nil || timer == nil {
		t.Fatalf("expected DirectDcSendMessageEffect and rpc timer, got send=%v timer=%v", send, timer)
	}
	if send.PcId != h.readPCID || send.SendId == 0 {
		t.Fatalf("unexpected send effect: %+v", send)
	}

	// Shell reports write ok + handed_off=true.
	ackRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcSendResult{
			DirectDcSendResult: &corev1.DirectDcSendResultEvent{PcId: send.PcId, SendId: send.SendId, Ok: true, HandedOff: true},
		}}},
	})
	if len(ackRes.Settled) != 0 {
		t.Fatalf("expected no settlement on send ok, got %+v", ackRes.Settled)
	}

	// Daemon replies on DC with sealed CommandResult.
	h.now += 25
	replyEnv := h.sealCommandResult(reqID, "", "executed", "completed")
	replyRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        send.PcId,
				RawEnvelope: mustMarshal(replyEnv),
			},
		}}},
	})
	if len(replyRes.Settled) != 1 || replyRes.Settled[0].Category != outcome.Executed || !replyRes.Settled[0].RouteWasDirect {
		t.Fatalf("expected direct executed settlement, got %+v", replyRes.Settled)
	}
	if !findCancelDirectRpcTimer(replyRes.Effects, timer.Key) {
		t.Fatalf("expected rpc timer %q to be canceled on reply", timer.Key)
	}

	// Early reply arriving BEFORE DirectDcSendResult(ok=true) settles cleanly, and late send result is a no-op.
	reqID2, ok2, effs2 := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
	})
	if !ok2 {
		t.Fatal("expected second submit ok")
	}
	send2 := findDirectDcSend(effs2)
	if send2 == nil {
		t.Fatal("expected second DirectDcSendMessageEffect")
	}
	replyEnv2 := h.sealCommandResult(reqID2, "", "executed", "completed")
	replyRes2 := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{PcId: send2.PcId, RawEnvelope: mustMarshal(replyEnv2)},
		}}},
	})
	if len(replyRes2.Settled) != 1 || replyRes2.Settled[0].Category != outcome.Executed {
		t.Fatalf("expected immediate settlement on early reply, got %+v", replyRes2.Settled)
	}
	lateAck := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcSendResult{
			DirectDcSendResult: &corev1.DirectDcSendResultEvent{PcId: send2.PcId, SendId: send2.SendId, Ok: true, HandedOff: true},
		}}},
	})
	if len(lateAck.Settled) != 0 || len(lateAck.Effects) != 0 {
		t.Fatalf("expected late send result to be no-op, got settled=%d effects=%d", len(lateAck.Settled), len(lateAck.Effects))
	}
}

func TestDirectBytePipeSendFailureHandedOffAttribution(t *testing.T) {
	runCase := func(handedOff bool) bool {
		h := newDirectSyncHarness(t)
		h.connectMainAndList("s-1")
		h.driveDirectHandshake()
		enableBytePipe(h)
		h.eng.relayEpoch = "ep-1"

		reqID, ok, effs := h.submitAndDrain(SubmitCommandParams{
			MachineID: h.daemon.id,
			Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
		})
		if !ok {
			t.Fatal("submit failed")
		}
		send := findDirectDcSend(effs)
		if send == nil {
			t.Fatal("expected DirectDcSendMessageEffect")
		}
		failRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcSendResult{
				DirectDcSendResult: &corev1.DirectDcSendResultEvent{
					PcId:      send.PcId,
					SendId:    send.SendId,
					Ok:        false,
					HandedOff: handedOff,
					Error:     "dc_write_failed",
				},
			}}},
		})
		var fwd *corev1.RelayRpcEffect
		for _, eff := range failRes.Effects {
			if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
				fwd = r
			}
		}
		if fwd == nil {
			t.Fatalf("expected relay FORWARD fallback after direct send failure (handedOff=%v)", handedOff)
		}
		prep := h.eng.inFlightCmds[reqID]
		if prep == nil {
			t.Fatal("expected inFlightCmds entry during relay fallback")
		}
		return prep.Dispatch.PriorUnknown
	}

	if got := runCase(false); got {
		t.Fatalf("send failure before handoff must NOT mark PriorUnknown=true")
	}
	if got := runCase(true); !got {
		t.Fatalf("send failure after handoff MUST mark PriorUnknown=true")
	}
}

func TestDirectBytePipeTimeoutPcCloseAndCancel(t *testing.T) {
	findCancelSend := func(effs []*corev1.Effect) *corev1.DirectDcCancelSendEffect {
		for _, eff := range effs {
			if c := eff.GetTransport().GetDirectDcCancelSend(); c != nil {
				return c
			}
		}
		return nil
	}
	hasRelayForward := func(effs []*corev1.Effect) bool {
		for _, eff := range effs {
			if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
				return true
			}
		}
		return false
	}

	// 1a. Timeout AFTER shell reported send ok -> immediately marks PriorUnknown=true and falls back to relay.
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-1")
	h.driveDirectHandshake()
	enableBytePipe(h)
	h.eng.relayEpoch = "ep-1"

	reqID1, ok, effs := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
	})
	if !ok {
		t.Fatal("submit failed")
	}
	send1 := findDirectDcSend(effs)
	timer := findDirectRpcTimer(effs)
	if send1 == nil || timer == nil {
		t.Fatal("expected send1 and rpc timer")
	}
	if timer.DelayMs < directRpcMinTimeoutMs || timer.DelayMs > directRpcMaxTimeoutMs {
		t.Fatalf("unexpected rpc timer delay: %d", timer.DelayMs)
	}
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcSendResult{
			DirectDcSendResult: &corev1.DirectDcSendResultEvent{PcId: send1.PcId, SendId: send1.SendId, Ok: true, HandedOff: true},
		}}},
	})
	h.now += timer.DelayMs
	toRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: timer.TimerId, Kind: timer.Kind, Key: timer.Key},
		}}},
	})
	if findCancelSend(toRes.Effects) != nil {
		t.Fatal("must not emit DirectDcCancelSendEffect after send already finished")
	}
	if !hasRelayForward(toRes.Effects) {
		t.Fatal("expected relay fallback when direct rpc timer fires after send ok")
	}
	if prep1 := h.eng.inFlightCmds[reqID1]; prep1 == nil || !prep1.Dispatch.PriorUnknown {
		t.Fatalf("expected PriorUnknown=true after post-handoff timeout, prep=%+v", prep1)
	}

	// 1b. Timeout WHILE write is still queued in shell -> emits DirectDcCancelSendEffect and settles
	// according to exact handed_off reported in DirectDcSendResultEvent.
	for _, handedOff := range []bool{false, true} {
		ht := newDirectSyncHarness(t)
		ht.connectMainAndList("s-q")
		ht.driveDirectHandshake()
		enableBytePipe(ht)
		ht.eng.relayEpoch = "ep-1"

		reqID, ok, effsQ := ht.submitAndDrain(SubmitCommandParams{
			MachineID: ht.daemon.id,
			Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
		})
		if !ok {
			t.Fatal("submit failed")
		}
		sendQ := findDirectDcSend(effsQ)
		timerQ := findDirectRpcTimer(effsQ)
		if sendQ == nil || timerQ == nil {
			t.Fatal("expected sendQ and timerQ")
		}
		ht.now += timerQ.DelayMs
		toQ := ht.step(&corev1.Event{
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{TimerId: timerQ.TimerId, Kind: timerQ.Kind, Key: timerQ.Key},
			}}},
		})
		cancelEff := findCancelSend(toQ.Effects)
		if cancelEff == nil || cancelEff.PcId != sendQ.PcId || cancelEff.SendId != sendQ.SendId {
			t.Fatalf("expected DirectDcCancelSendEffect for queued timeout, got %+v", cancelEff)
		}
		if hasRelayForward(toQ.Effects) {
			t.Fatal("must wait for DirectDcSendResultEvent before deciding PriorUnknown")
		}
		ackRes := ht.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcSendResult{
				DirectDcSendResult: &corev1.DirectDcSendResultEvent{
					PcId:      sendQ.PcId,
					SendId:    sendQ.SendId,
					Ok:        handedOff, // simulate abort before handoff (ok=false,handedOff=false) vs finished right before cancel (ok=true,handedOff=true)
					HandedOff: handedOff,
					Error:     "canceled",
				},
			}}},
		})
		if !hasRelayForward(ackRes.Effects) {
			t.Fatalf("handedOff=%v: expected relay fallback after DirectDcSendResultEvent", handedOff)
		}
		prep := ht.eng.inFlightCmds[reqID]
		if prep == nil || prep.Dispatch.PriorUnknown != handedOff {
			t.Fatalf("handedOff=%v: PriorUnknown=%v, want %v", handedOff, prep != nil && prep.Dispatch.PriorUnknown, handedOff)
		}
	}

	// 2. CancelCommand while write is still queued emits DirectDcCancelSendEffect & cancels timer
	// WITHOUT CancelDispatchEffect or relay fallback.
	h2 := newDirectSyncHarness(t)
	h2.connectMainAndList("s-2")
	h2.driveDirectHandshake()
	enableBytePipe(h2)
	h2.eng.relayEpoch = "ep-1"

	reqID, ok, effs2 := h2.submitAndDrain(SubmitCommandParams{
		MachineID: h2.daemon.id,
		Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
	})
	if !ok {
		t.Fatal("submit failed")
	}
	send2 := findDirectDcSend(effs2)
	timer2 := findDirectRpcTimer(effs2)
	if send2 == nil || timer2 == nil {
		t.Fatal("expected send2 and rpc timer")
	}
	cancelRes := h2.eng.Run(func(ctx *StepContext) {
		h2.eng.CancelCommand(ctx, reqID)
	})
	if !findCancelDirectRpcTimer(cancelRes.Effects, timer2.Key) {
		t.Fatal("expected CancelCommand to cancel rpc timer")
	}
	if cancelEff := findCancelSend(cancelRes.Effects); cancelEff == nil || cancelEff.PcId != send2.PcId || cancelEff.SendId != send2.SendId {
		t.Fatalf("expected CancelCommand to emit DirectDcCancelSendEffect while write is queued, got %+v", cancelEff)
	}
	for _, eff := range cancelRes.Effects {
		if eff.GetTransport().GetCancelDispatch() != nil {
			t.Fatal("byte-pipe CancelCommand must not emit legacy CancelDispatchEffect")
		}
		if eff.GetTransport().GetRelayRpc() != nil {
			t.Fatal("CancelCommand must not fold into PathChanged relay fallback")
		}
	}
	if len(h2.eng.directPendingRpc) != 0 {
		t.Fatalf("expected directPendingRpc empty after cancel, got %d", len(h2.eng.directPendingRpc))
	}

	// 3. DirectPcClosedEvent fails pending direct RPCs cleanly.
	reqID3, ok, effs3 := h2.submitAndDrain(SubmitCommandParams{
		MachineID: h2.daemon.id,
		Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
	})
	if !ok {
		t.Fatal("submit3 failed")
	}
	send3 := findDirectDcSend(effs3)
	if send3 == nil {
		t.Fatal("expected send3")
	}
	closeRes := h2.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcClosed{
			DirectPcClosed: &corev1.DirectPcClosedEvent{PcId: send3.PcId, Reason: "pc_closed"},
		}}},
	})
	var fwd3 bool
	for _, eff := range closeRes.Effects {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			fwd3 = true
		}
	}
	if !fwd3 || h2.eng.inFlightCmds[reqID3] == nil {
		t.Fatalf("expected pc close to fall back pending direct rpc %s to relay", reqID3)
	}
	if len(h2.eng.directPendingRpc) != 0 {
		t.Fatalf("expected directPendingRpc empty after pc close, got %d", len(h2.eng.directPendingRpc))
	}
}

func TestDirectBytePipePendingLimit128(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-1")
	h.driveDirectHandshake()
	enableBytePipe(h)
	h.eng.relayEpoch = "ep-1"

	// Preload enough entropy and fill 128 pending direct RPC slots.
	h.eng.directPendingRpc = make(map[directRpcKey]*pendingDirectRpc, directRpcMaxPending)
	h.eng.directPendingBySendID = make(map[uint64]*pendingDirectRpc, directRpcMaxPending)
	h.eng.directPendingByAttempt = make(map[string]*pendingDirectRpc, directRpcMaxPending)
	for i := 0; i < directRpcMaxPending; i++ {
		sid := uint64(i + 1)
		p := &pendingDirectRpc{
			sendID:    sid,
			pcID:      h.readPCID,
			machineID: h.daemon.id,
			requestID: fmt.Sprintf("pre-req-%d", i),
			attemptID: fmt.Sprintf("pre-att-%d", i),
		}
		h.eng.directPendingRpc[directRpcKey{pcID: h.readPCID, requestID: p.requestID}] = p
		h.eng.directPendingBySendID[sid] = p
		h.eng.directPendingByAttempt[p.attemptID] = p
	}
	// 129th must NOT emit DirectDcSendMessageEffect and must immediately fall back to relay (not_forwarded).
	req129, ok, effs129 := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
	})
	if !ok {
		t.Fatal("129th submit failed")
	}
	if findDirectDcSend(effs129) != nil {
		t.Fatal("129th command must not emit DirectDcSendMessageEffect when 128 pending")
	}
	if prep := h.eng.inFlightCmds[req129]; prep == nil || prep.Dispatch.PriorUnknown {
		t.Fatalf("129th command rejected before send must not mark PriorUnknown=true: %+v", prep)
	}
}

func TestDirectBytePipeInboundEventSeqAndRateGate(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-ev")
	h.driveDirectHandshake()
	enableBytePipe(h)

	// Confirm byte-pipe mode suppresses WatchedSessionsEffect.
	watchRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-ev", Watched: true},
		}}},
	})
	for _, eff := range watchRes.Effects {
		if eff.GetTransport().GetWatchedSessions() != nil {
			t.Fatal("byte-pipe mode must not emit WatchedSessionsEffect")
		}
	}

	// Ensure event buffer is ready at seq 1 (so next expected is 2).
	buf := newEventBuffer("s-ev", v1.Agent_AGENT_CODEX, h.now)
	buf.windowStartSeq = 1
	buf.events = []*v1.Event{{Seq: 1, SessionId: "s-ev"}}
	buf.loaded = true
	h.eng.buffers["s-ev"] = buf

	// 1. header.seq == 0 must be rejected before opening.
	zeroEnv := &v1.Envelope{
		Header: mustMarshal(&v1.Header{
			Version:   1,
			Kind:      v1.PayloadKind_PAYLOAD_KIND_EVENT,
			MachineId: h.daemon.id,
			SessionId: "s-ev",
			Sender:    h.daemon.id,
			Seq:       0,
		}),
	}
	resZero := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{PcId: h.readPCID, RawEnvelope: mustMarshal(zeroEnv)},
		}}},
	})
	if len(resZero.Effects) != 0 {
		t.Fatalf("expected seq=0 pushed event rejected, got %d effects", len(resZero.Effects))
	}

	// 2. Valid seq=2 pushed event delivers cleanly to buffer.
	ev2 := h.sealDirectEvent("s-ev", 2, h.daemon)
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{PcId: h.readPCID, RawEnvelope: mustMarshal(ev2)},
		}}},
	})
	if got := h.eng.buffers["s-ev"].expectedNextSeq(); got != 3 {
		t.Fatalf("expected seq=2 ingested via DirectDcMessageReceived (expectedNextSeq=3), got %d", got)
	}

	// 3. Rate gate under async CryptoBatch (inlineCrypto=false, >16 KiB payload triggers offload):
	//    16 admitted per session; 17th dropped; once batch completes, next event is admitted again.
	h.step(&corev1.Event{
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      h.account,
				DeviceId:     h.client.id,
				InlineCrypto: false,
				Server:       "https://relay.example.com",
				Foreground:   true,
			},
		}}},
	})
	seed := h.ensureSessionSeed("s-ev")
	s1, err := devicesec.ParseState(h.statesRaw[len(h.statesRaw)-1])
	if err != nil {
		t.Fatal(err)
	}
	sec := bytes.Repeat([]byte{0x22}, 32)
	daemonActor := syncTestActor{
		id: h.daemon.id, ed: h.daemon.signPriv, edP: h.daemon.signPub[:], x: h.daemon.xPriv, xPub: h.daemon.xPub,
	}
	makeLargeEvent := func(seq uint64, textLen int) []byte {
		evRaw := mustMarshal(&v1.Event{
			Seq:       seq,
			SessionId: "s-ev",
			Kind:      &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: string(bytes.Repeat([]byte{'a'}, textLen))}},
		})
		return mustMarshal(sealWireObj(t, daemonActor, h.domain, s1, sec, seed, evRaw, devicesec.Event, h.daemon.id, "s-ev", "", seq))
	}
	var batches []*corev1.SecurityCryptoBatchEffect
	for i := uint64(0); i < directEventMaxPerSession; i++ {
		res := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
				DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
					PcId:        h.readPCID,
					RawEnvelope: makeLargeEvent(3+i, 18*1024),
				},
			}}},
		})
		var found *corev1.SecurityCryptoBatchEffect
		for _, eff := range res.Effects {
			if cb := eff.GetSecurity().GetSecurityCryptoBatch(); cb != nil {
				found = cb
			}
		}
		if found == nil {
			t.Fatalf("event %d (<16) should be admitted to async CryptoBatch", i)
		}
		batches = append(batches, found)
	}
	// 17th event for same session must be dropped by DirectEventQueueGate.
	res17 := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        h.readPCID,
				RawEnvelope: makeLargeEvent(3+directEventMaxPerSession, 18*1024),
			},
		}}},
	})
	for _, eff := range res17.Effects {
		if eff.GetSecurity().GetSecurityCryptoBatch() != nil {
			t.Fatal("17th in-flight direct event for same session must be dropped by rate gate")
		}
	}
	// Complete first async batch -> releases slot so another event is admitted.
	cb0 := batches[0]
	results := make([]*corev1.SecurityCryptoBatchResult, len(cb0.Items))
	for i, item := range cb0.Items {
		switch k := item.Kind.(type) {
		case *corev1.SecurityCryptoBatchItem_Verify:
			ok := ed25519.Verify(k.Verify.PublicKey, k.Verify.Message, k.Verify.Signature)
			results[i] = &corev1.SecurityCryptoBatchResult{Ok: ok}
		case *corev1.SecurityCryptoBatchItem_AeadOpen:
			blk, _ := aes.NewCipher(k.AeadOpen.Key)
			gcm, _ := cipher.NewGCM(blk)
			pt, err := gcm.Open(nil, k.AeadOpen.Nonce, k.AeadOpen.Ciphertext, k.AeadOpen.Aad)
			results[i] = &corev1.SecurityCryptoBatchResult{Ok: err == nil, Data: pt}
		}
	}
	h.step(&corev1.Event{
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityCryptoBatchDone{
			SecurityCryptoBatchDone: &corev1.SecurityCryptoBatchDoneEvent{OpId: cb0.OpId, Results: results},
		}}},
	})
	resAfter := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        h.readPCID,
				RawEnvelope: makeLargeEvent(3+directEventMaxPerSession+1, 18*1024),
			},
		}}},
	})
	var admittedAfter bool
	for _, eff := range resAfter.Effects {
		if eff.GetSecurity().GetSecurityCryptoBatch() != nil {
			admittedAfter = true
		}
	}
	if !admittedAfter {
		t.Fatal("expected slot released after CryptoBatchDone so subsequent direct event is admitted")
	}

	// Generation guard across STOP: a stale pre-STOP direct event completion MUST NOT
	// decrement or delete post-STOP rate-gate accounting for the same session.
	staleCost, staleGen, okAdmit1 := h.eng.admitDirectEvent("s-gen", 1024)
	if !okAdmit1 || staleCost != 1024 {
		t.Fatalf("expected pre-STOP admit, ok=%v cost=%d", okAdmit1, staleCost)
	}
	h.eng.clearDirectPendingState()
	newCost, newGen, okAdmit2 := h.eng.admitDirectEvent("s-gen", 2048)
	if !okAdmit2 || newGen == staleGen {
		t.Fatalf("expected post-STOP admit with bumped generation: staleGen=%d newGen=%d", staleGen, newGen)
	}
	// Stale pre-STOP release must be ignored.
	h.eng.releaseDirectEvent("s-gen", staleCost, staleGen)
	if h.eng.directEventInFlightCount["s-gen"] != 1 || h.eng.directEventInFlightBytes != newCost {
		t.Fatalf("stale release drifted post-STOP gate: count=%d bytes=%d (want 1, %d)",
			h.eng.directEventInFlightCount["s-gen"], h.eng.directEventInFlightBytes, newCost)
	}
	// Matching generation release decrements cleanly to 0.
	h.eng.releaseDirectEvent("s-gen", newCost, newGen)
	if h.eng.directEventInFlightCount["s-gen"] != 0 || h.eng.directEventInFlightBytes != 0 {
		t.Fatalf("matching release did not clear gate: count=%d bytes=%d",
			h.eng.directEventInFlightCount["s-gen"], h.eng.directEventInFlightBytes)
	}
}

func TestDirectBytePipeMissingSealedEnvelopeSettlesImmediately(t *testing.T) {
	// Migrated byte-pipe shell with unlocked/nil secEngine must settle immediately as
	// NotSent(failed_precondition) rather than falling back to legacy DispatchCommandEffect.
	for _, priorUnknown := range []bool{false, true} {
		h := newDirectSyncHarness(t)
		h.connectMainAndList("s-missing")
		h.driveDirectHandshake()
		enableBytePipe(h)
		// Detach security engine to simulate missing/unlocked security domain when command is emitted.
		h.eng.secEngine = nil

		var reqID string
		var res StepResult
		res = h.eng.Run(func(ctx *StepContext) {
			id, ok := h.eng.SubmitCommand(ctx, SubmitCommandParams{
				MachineID: h.daemon.id,
				Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
			})
			if !ok {
				t.Fatal("expected SubmitCommand to be accepted")
			}
			reqID = id
		})
		if priorUnknown {
			// Exercise the priorUnknown branch directly via emitCommandAttempt.
			prep := &PreparedCommand{
				RequestID: "req-prior-unknown",
				MachineID: h.daemon.id,
				Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
			}
			prep.Dispatch.PriorUnknown = true
			res = h.eng.Run(func(ctx *StepContext) {
				h.eng.emitCommandAttempt(ctx, prep, true)
			})
			reqID = prep.RequestID
		}
		for _, eff := range res.Effects {
			if eff.GetTransport().GetDispatchCommand() != nil {
				t.Fatal("migrated byte-pipe shell must NOT receive legacy DispatchCommandEffect when SealedEnvelope is nil")
			}
			if eff.GetTransport().GetDirectDcSendMessage() != nil || eff.GetTransport().GetRelayRpc() != nil {
				t.Fatal("unsealed command must not emit transport send effects")
			}
		}
		if len(res.Settled) != 1 || res.Settled[0].RequestID != reqID {
			t.Fatalf("expected 1 settled command for %q, got %+v", reqID, res.Settled)
		}
		if priorUnknown {
			if res.Settled[0].Category != outcome.Unknown {
				t.Fatalf("priorUnknown=true category = %v, want Unknown", res.Settled[0].Category)
			}
		} else {
			if res.Settled[0].Category != outcome.NotSent || res.Settled[0].ErrorCode != errCodeFailedPrecond {
				t.Fatalf("priorUnknown=false settled = %+v, want NotSent/failed_precondition", res.Settled[0])
			}
		}
	}
}

func TestDirectBytePipeDualSendSyncFailureEmitsSingleRelayForward(t *testing.T) {
	t.Run("128 pending cap reached", func(t *testing.T) {
		h := newDirectSyncHarness(t)
		h.connectMainAndList("s-dual")
		h.driveDirectHandshake()
		enableBytePipe(h)
		h.eng.relayEpoch = "ep-1"
		h.eng.cachedToken = "tok-1"
		h.eng.tokenExpiresMs = h.now + 60_000

		h.eng.directPendingRpc = make(map[directRpcKey]*pendingDirectRpc, directRpcMaxPending)
		for i := 0; i < directRpcMaxPending; i++ {
			k := directRpcKey{pcID: h.readPCID, requestID: fmt.Sprintf("fill-%d", i)}
			h.eng.directPendingRpc[k] = &pendingDirectRpc{pcID: h.readPCID, requestID: k.requestID, sendID: uint64(i + 1)}
		}

		reqID, ok, effs := h.submitAndDrain(SubmitCommandParams{
			MachineID: h.daemon.id,
			SessionID: "s-dual",
			Command: &v1.Command{Kind: &v1.Command_Send{
				Send: &v1.SendRequest{SessionId: "s-dual", Text: "hello"},
			}},
		})
		if !ok {
			t.Fatal("submit failed")
		}
		var forwardCount, directSendCount int
		for _, eff := range effs {
			if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
				forwardCount++
			}
			if eff.GetTransport().GetDirectDcSendMessage() != nil {
				directSendCount++
			}
		}
		if directSendCount != 0 {
			t.Fatalf("expected 0 DirectDcSendMessageEffect when 128 cap reached, got %d", directSendCount)
		}
		if forwardCount != 1 {
			t.Fatalf("expected exactly 1 RelayRpcEffect(FORWARD) (no nested double-forward), got %d", forwardCount)
		}
		prep := h.eng.inFlightCmds[reqID]
		if prep == nil || prep.DualMode || len(prep.ActiveLegs) != 1 {
			t.Fatalf("expected single relay leg in flight, prep=%+v", prep)
		}
	})

	t.Run("duplicate pcID+requestID key", func(t *testing.T) {
		h := newDirectSyncHarness(t)
		h.connectMainAndList("s-dual")
		h.driveDirectHandshake()
		enableBytePipe(h)
		h.eng.relayEpoch = "ep-1"
		h.eng.cachedToken = "tok-1"
		h.eng.tokenExpiresMs = h.now + 60_000

		// Submit a Send command and seed a colliding directRpcKey before re-emitting an attempt.
		reqID, ok, effs := h.submitAndDrain(SubmitCommandParams{
			MachineID: h.daemon.id,
			SessionID: "s-dual",
			Command: &v1.Command{Kind: &v1.Command_Send{
				Send: &v1.SendRequest{SessionId: "s-dual", Text: "dup"},
			}},
		})
		if !ok || findDirectDcSend(effs) == nil {
			t.Fatal("expected initial dual-send direct leg")
		}
		prep := h.eng.inFlightCmds[reqID]
		if prep == nil {
			t.Fatal("missing in-flight prep")
		}
		// Keep the existing directPendingRpc entry for (readPCID, reqID) and invoke emitCommandAttempt again.
		prep.ForceRelay = false
		res := h.eng.Run(func(ctx *StepContext) {
			h.eng.emitCommandAttempt(ctx, prep, true)
		})
		var forwardCount, directSendCount int
		for _, eff := range res.Effects {
			if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
				forwardCount++
			}
			if eff.GetTransport().GetDirectDcSendMessage() != nil {
				directSendCount++
			}
		}
		if directSendCount != 0 {
			t.Fatalf("expected 0 DirectDcSendMessageEffect on duplicate key, got %d", directSendCount)
		}
		if forwardCount != 1 {
			t.Fatalf("expected exactly 1 RelayRpcEffect(FORWARD) on duplicate key, got %d", forwardCount)
		}
		if prep.DualMode || len(prep.ActiveLegs) != 1 {
			t.Fatalf("expected single relay leg after duplicate key preflight failure, DualMode=%v legs=%d", prep.DualMode, len(prep.ActiveLegs))
		}
	})
}

func TestDirectBytePipeInboundTerminalOutput(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-term")
	h.driveDirectHandshake()
	enableBytePipe(h)
	h.ensureSessionSeed("s-term")

	// Open terminal stream via Core terminal pipe.
	openRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{
			TerminalOpen: &corev1.TerminalOpenAction{OpId: 1, SessionId: "s-term", MachineId: h.daemon.id},
		}}},
	})
	var openSock *corev1.TerminalOpenSocketEffect
	for _, eff := range openRes.Effects {
		if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
			openSock = os
		}
	}
	if openSock == nil {
		t.Fatal("expected TerminalOpenSocketEffect")
	}
	streamID := openSock.StreamId

	// Mark initial socket opened so transport coordinator tracks the stream.
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
			TerminalSocket: &corev1.TerminalSocketEvent{StreamId: streamID, LegId: openSock.LegId, Opened: true},
		}}},
	})

	// Seal a TERMINAL_OUTPUT envelope from daemon and inject via DirectDcMessageReceivedEvent.
	seed := h.ensureSessionSeed("s-term")
	s1, err := devicesec.ParseState(h.statesRaw[len(h.statesRaw)-1])
	if err != nil {
		t.Fatal(err)
	}
	sec := bytes.Repeat([]byte{0x22}, 32)
	daemonActor := syncTestActor{
		id: h.daemon.id, ed: h.daemon.signPriv, edP: h.daemon.signPub[:], x: h.daemon.xPriv, xPub: h.daemon.xPub,
	}
	tfRaw := mustMarshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Output{Output: []byte("hello-direct-pty")}})
	termEnv := sealWireObj(t, daemonActor, h.domain, s1, sec, seed, tfRaw, devicesec.TerminalOutput, h.daemon.id, "s-term", streamID, 1)

	delRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        h.readPCID,
				RawEnvelope: mustMarshal(termEnv),
			},
		}}},
	})
	var delivered *corev1.TerminalDeliverOutputEffect
	for _, eff := range delRes.Effects {
		if d := eff.GetTransport().GetTerminalDeliverOutput(); d != nil {
			delivered = d
		}
	}
	if delivered == nil || len(delivered.Frames) != 1 || string(delivered.Frames[0].GetOutput()) != "hello-direct-pty" {
		t.Fatalf("expected direct terminal output delivered, got %+v", delivered)
	}
	if delivered.ConsumedFrames != 0 || delivered.ConsumedBytes != 0 {
		t.Fatalf("direct byte-pipe terminal frames must not subtract from relay WS backpressure: frames=%d bytes=%d", delivered.ConsumedFrames, delivered.ConsumedBytes)
	}
}

// Benchmarks comparing legacy shell-decoded direct path vs new DirectDc byte-pipe path.
func BenchmarkDirectPushedEvents1000(b *testing.B) {
	run := func(b *testing.B, useBytePipe bool) {
		t := &testing.T{}
		h := newDirectSyncHarness(t)
		h.connectMainAndList("s-bench")
		h.driveDirectHandshake()
		if useBytePipe {
			enableBytePipe(h)
		}
		const nEvents = 1000
		rawEnvs := make([][]byte, nEvents)
		for i := 0; i < nEvents; i++ {
			rawEnvs[i] = mustMarshal(h.sealDirectEvent("s-bench", uint64(i+1), h.daemon))
		}
		var totalBytes int64
		for _, r := range rawEnvs {
			totalBytes += int64(len(r))
		}
		b.SetBytes(totalBytes)
		b.ResetTimer()
		for iter := 0; iter < b.N; iter++ {
			buf := newEventBuffer("s-bench", v1.Agent_AGENT_CODEX, h.now)
			buf.loaded = true
			h.eng.buffers["s-bench"] = buf
			for _, raw := range rawEnvs {
				if useBytePipe {
					// New path: shell forwards raw DC bytes directly without parsing or re-encoding.
					h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
							DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{PcId: h.readPCID, RawEnvelope: raw},
						}}},
					})
				} else {
					// Legacy path: shell decodes Envelope + Header, then re-marshals Envelope into DirectEventsReceivedEvent.
					var env v1.Envelope
					if err := proto.Unmarshal(raw, &env); err != nil {
						b.Fatal(err)
					}
					var hdr v1.Header
					if err := proto.Unmarshal(env.Header, &hdr); err != nil {
						b.Fatal(err)
					}
					reencoded := mustMarshal(&env)
					h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectEventsReceived{
							DirectEventsReceived: &corev1.DirectEventsReceivedEvent{
								MachineId:    h.daemon.id,
								SessionId:    hdr.SessionId,
								PcId:         h.readPCID,
								Sender:       h.daemon.id,
								RawEnvelopes: [][]byte{reencoded},
							},
						}}},
					})
				}
			}
		}
	}
	b.Run("LegacyShellDecoded", func(b *testing.B) { run(b, false) })
	b.Run("NewBytePipe", func(b *testing.B) { run(b, true) })
}

func BenchmarkDirect50MiBDownload(b *testing.B) {
	const (
		chunkSize = 64 * 1024
		numChunks = 800 // 800 * 64 KiB = 50 MiB
	)
	payload := bytes.Repeat([]byte{0xab}, chunkSize)
	run := func(b *testing.B, useBytePipe bool) {
		t := &testing.T{}
		h := newDirectSyncHarness(t)
		h.connectMainAndList("s-dl")
		h.driveDirectHandshake()
		if useBytePipe {
			enableBytePipe(h)
		}
		s1, err := devicesec.ParseState(h.statesRaw[len(h.statesRaw)-1])
		if err != nil {
			b.Fatal(err)
		}
		sec := bytes.Repeat([]byte{0x22}, 32)
		daemonActor := syncTestActor{
			id: h.daemon.id, ed: h.daemon.signPriv, edP: h.daemon.signPub[:], x: h.daemon.xPriv, xPub: h.daemon.xPub,
		}
		b.SetBytes(int64(chunkSize * numChunks))
		b.ResetTimer()
		for iter := 0; iter < b.N; iter++ {
			for i := 0; i < numChunks; i++ {
				if i%16 == 0 {
					h.step(&corev1.Event{
						Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
							EntropyProvided: &corev1.EntropyProvided{RandomBytes: bytes.Repeat([]byte{0x44}, 2048)},
						}}},
					})
				}
				reqID, ok, effs := h.submitAndDrain(SubmitCommandParams{
					MachineID: h.daemon.id,
					SessionID: "s-dl",
					Command: &v1.Command{
						Kind: &v1.Command_ReadBlobChunk{
							ReadBlobChunk: &v1.ReadBlobChunkRequest{
								Source: &v1.BlobReadSource{Source: &v1.BlobReadSource_SharedFile{
									SharedFile: &v1.SharedFileSource{SessionId: "s-dl", FileId: "f-50m"},
								}},
								Offset: int64(i * chunkSize),
							},
						},
					},
					BulkFileKey: "s-dl/f-50m",
					BulkBytes:   int64(chunkSize),
				})
				if !ok {
					b.Fatal("submit chunk failed")
				}
				prep := h.eng.inFlightCmds[reqID]
				if prep == nil {
					b.Fatalf("chunk %d: missing prep for %q (effs=%d)", i, reqID, len(effs))
				}
				totalBytes := uint64(chunkSize * numChunks)
				resRaw := mustMarshal(&v1.CommandResult{
					Outcome:         "executed",
					Reason:          "completed",
					RequestKeyHash:  prep.RequestKeyHash,
					PayloadHash:     prep.PayloadHash,
					ResultAvailable: true,
					Kind: &v1.CommandResult_ReadBlobChunk{
						ReadBlobChunk: &v1.ReadBlobChunkResponse{Data: payload, TotalBytes: &totalBytes},
					},
				})
				replyEnv := sealWireObj(t, daemonActor, h.domain, s1, sec, nil, resRaw, devicesec.Result, h.daemon.id, "s-dl", reqID, 0)
				replyBytes := mustMarshal(replyEnv)
				// Handle the 1-in-8 relay control sample if routing selected relay for this chunk.
				var relayFwd *corev1.RelayRpcEffect
				for _, eff := range effs {
					if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
						relayFwd = r
					}
				}
				if relayFwd != nil {
					var fwdReq v1.ForwardRequest
					_ = proto.Unmarshal(relayFwd.RequestBytes, &fwdReq)
					fwdResp := mustMarshal(&v1.ForwardResponse{
						AttemptId: fwdReq.AttemptId,
						Outcome:   "executed",
						Reason:    "completed",
						Result:    replyEnv,
					})
					res := h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
							RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: relayFwd.OpId, ResponseBytes: fwdResp},
						}}},
					})
					if len(res.Settled) != 1 || res.Settled[0].Category != outcome.Executed {
						b.Fatalf("relay sample chunk %d failed: %+v", i, res.Settled)
					}
					continue
				}
				if useBytePipe {
					send := findDirectDcSend(effs)
					if send == nil {
						b.Fatal("expected DirectDcSendMessageEffect")
					}
					h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcSendResult{
							DirectDcSendResult: &corev1.DirectDcSendResultEvent{PcId: send.PcId, SendId: send.SendId, Ok: true, HandedOff: true},
						}}},
					})
					res := h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
							DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{PcId: send.PcId, RawEnvelope: replyBytes},
						}}},
					})
					if len(res.Settled) != 1 || res.Settled[0].Category != outcome.Executed {
						b.Fatalf("chunk %d failed: %+v", i, res.Settled)
					}
				} else {
					var dc *corev1.DispatchCommandEffect
					for _, eff := range effs {
						if d := eff.GetTransport().GetDispatchCommand(); d != nil {
							dc = d
						}
					}
					if dc == nil {
						b.Fatal("expected DispatchCommandEffect")
					}
					// Legacy shell path: decode Envelope + Header, then re-marshal Envelope into CommandOutcomeEvent.
					var env v1.Envelope
					_ = proto.Unmarshal(replyBytes, &env)
					var hdr v1.Header
					_ = proto.Unmarshal(env.Header, &hdr)
					_ = hdr.RequestId
					reencoded := mustMarshal(&env)
					res := h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
							CommandOutcome: &corev1.CommandOutcomeEvent{
								RequestId:       dc.RequestId,
								AttemptId:       dc.AttemptId,
								DirectTicketId:  dc.DirectTicketId,
								Source:          corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
								AttemptBound:    true,
								HandedOff:       true,
								RouteWasDirect:  true,
								ElapsedMs:       1,
								RawSealedResult: reencoded,
							},
						}}},
					})
					if len(res.Settled) != 1 || res.Settled[0].Category != outcome.Executed {
						b.Fatalf("legacy chunk %d failed: %+v", i, res.Settled)
					}
				}
			}
		}
	}
	b.Run("LegacyShellDecoded", func(b *testing.B) { run(b, false) })
	b.Run("NewBytePipe", func(b *testing.B) { run(b, true) })
}

// Ensure sha256 import stays unused-free if needed.
var _ = sha256.Size
