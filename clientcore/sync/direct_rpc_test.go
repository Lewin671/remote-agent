package sync

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/proto"
)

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
// and DirectSignalSendEffect.RawPeerFrame carry canonical v1.Envelope / v1.PeerFrame wire bytes.
func TestDirectBytePipeWireByteIdentity(t *testing.T) {
	// 1. DirectSignalSendEffect.RawPeerFrame decodes cleanly as v1.PeerFrame{DirectedPeerFrame}.
	hSig := newDirectSyncHarness(t)
	hSig.connectMainAndList("s-id")
	hSig.driveDirectHandshake()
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
	if sigSend == nil || len(sigSend.RawPeerFrame) == 0 {
		t.Fatal("expected DirectSignalSendEffect with RawPeerFrame")
	}
	var pf v1.PeerFrame
	if err := proto.Unmarshal(sigSend.RawPeerFrame, &pf); err != nil {
		t.Fatalf("unmarshal RawPeerFrame: %v", err)
	}
	dpf := pf.GetDirectedPeerFrame()
	if dpf == nil || !bytes.Equal(dpf.ToDevice, []byte(hSig.daemon.id)) || len(dpf.FrameId) == 0 || len(dpf.Sealed) == 0 {
		t.Fatalf("unexpected DirectedPeerFrame in RawPeerFrame: %+v", dpf)
	}

	// 2. DirectDcSendMessageEffect.Payload matches the sealed PreparedCommand Envelope bytes.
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
	reqID, ok, effs := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		Command: &v1.Command{
			Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}},
		},
	})
	if !ok {
		t.Fatal("submit failed")
	}
	for _, eff := range effs {
		if eff.GetTransport().GetDispatchCommand() != nil {
			t.Fatal("production direct command must not emit DispatchCommandEffect")
		}
	}
	send := findDirectDcSend(effs)
	if send == nil {
		t.Fatal("expected DirectDcSendMessageEffect")
	}
	prep := h.eng.inFlightCmds[reqID]
	if prep == nil || prep.SealedEnvelope == nil {
		t.Fatal("expected sealed PreparedCommand")
	}
	wantBytes := mustMarshal(prep.SealedEnvelope)
	if !bytes.Equal(wantBytes, send.Payload) {
		t.Fatalf("direct sealed envelope bytes differ: want=%dB got=%dB", len(wantBytes), len(send.Payload))
	}
}

func TestDirectBytePipeRpcHappyPathAndEarlyReply(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-1")
	h.driveDirectHandshake()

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

	h.step(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-ev", Watched: true},
		}}},
	})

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

// F2: Watching >= 2 (and > 4) sessions on one machine must produce deterministic
// Control 15 subscriptions and must not resend on repeated syncDirectWatched calls.
func TestSyncDirectWatchedDeterministicNoSpuriousControl15(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-1")
	h.driveDirectHandshake()
	for i := 2; i <= 6; i++ {
		sid := fmt.Sprintf("s-%d", i)
		h.eng.sessions[sid] = &SessionEntry{Session: lists.Session{ID: sid, MachineID: h.daemon.id}}
		h.eng.watchedSessions[sid] = true
	}
	// First sync establishes the deterministic sorted top-4 set.
	firstRes := h.eng.Run(func(ctx *StepContext) {
		h.eng.syncDirectWatched(ctx)
	})
	_ = h.drainCryptoEffects(firstRes.Effects)

	// Repeated syncDirectWatched calls with unchanged watchedSessions must emit
	// zero DirectSignalSendEffect (Control 15) frames.
	for iter := 0; iter < 50; iter++ {
		res := h.eng.Run(func(ctx *StepContext) {
			h.eng.syncDirectWatched(ctx)
		})
		effs := h.drainCryptoEffects(res.Effects)
		for _, eff := range effs {
			if eff.GetTransport().GetDirectSignalSend() != nil {
				t.Fatalf("iter %d: spurious DirectSignalSendEffect (Control 15) emitted on unchanged watchedSessions", iter)
			}
		}
	}
}

// F3: CancelCommand on a direct read-only command must release the direct ticket
// immediately instead of deferring it to lateDirectTickets after removing directPending*.
func TestCancelCommandReleasesDirectTicketImmediately(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-cancel")
	h.driveDirectHandshake()
	basePending := h.eng.transportCoord.PendingTicketCount()

	reqID, ok, effs := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
	})
	if !ok {
		t.Fatal("submit failed")
	}
	if findDirectDcSend(effs) == nil {
		t.Fatal("expected DirectDcSendMessageEffect")
	}
	if got := h.eng.transportCoord.PendingTicketCount(); got != basePending+1 {
		t.Fatalf("expected PendingTicketCount=%d while in-flight, got %d", basePending+1, got)
	}

	h.eng.Run(func(ctx *StepContext) {
		h.eng.CancelCommand(ctx, reqID)
	})

	if got := len(h.eng.lateDirectTickets); got != 0 {
		t.Fatalf("CancelCommand leaked %d ticket(s) into lateDirectTickets: %+v", got, h.eng.lateDirectTickets)
	}
	if got := h.eng.transportCoord.PendingTicketCount(); got != basePending {
		t.Fatalf("CancelCommand leaked coordinator ticket: PendingTicketCount=%d want=%d", got, basePending)
	}
}

// F4: Single-leg direct NotForwarded + !HandedOff + errCodePathChanged when stopped
// or past DeadlineMs must settle as NotSent (not Unknown/expired) and must not
// relax DeadlineMs to RecoveryDeadlineMs to send an expired command over relay.
func TestSingleLegDirectNotForwardedWhenStoppedOrPastDeadline(t *testing.T) {
	t.Run("past_deadline_never_forwards_over_relay_and_settles_notsent", func(t *testing.T) {
		h := newDirectSyncHarness(t)
		h.connectMainAndList("s-f4-exp")
		h.driveDirectHandshake()

		// GetSettings is single-leg direct (non-dual).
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
		prep := h.eng.inFlightCmds[reqID]
		if prep == nil || prep.DualMode {
			t.Fatalf("expected single-leg direct prep, got %+v", prep)
		}
		// Advance clock past DeadlineMs, but BEFORE RecoveryDeadlineMs.
		h.now = prep.DeadlineMs + 500
		if h.now >= prep.RecoveryDeadlineMs {
			t.Fatalf("test setup error: now=%d should be < RecoveryDeadlineMs=%d", h.now, prep.RecoveryDeadlineMs)
		}

		res := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcSendResult{
				DirectDcSendResult: &corev1.DirectDcSendResultEvent{
					PcId:      send.PcId,
					SendId:    send.SendId,
					Ok:        false,
					HandedOff: false,
					Error:     "not_ready",
				},
			}}},
		})
		for _, eff := range res.Effects {
			if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
				t.Fatalf("expired never-forwarded command must NOT be sent over relay: %+v", r)
			}
		}
		if len(res.Settled) != 1 {
			t.Fatalf("expected 1 settled command, got %+v", res.Settled)
		}
		if res.Settled[0].Category != outcome.NotSent || res.Settled[0].ErrorCode != errCodeExpired || res.Settled[0].Expired {
			t.Fatalf("expected NotSent/deadline_exceeded/expired=false, got %+v", res.Settled[0])
		}
	})

	t.Run("stopped_not_forwarded_settles_notsent_not_unknown_or_expired", func(t *testing.T) {
		h := newDirectSyncHarness(t)
		h.connectMainAndList("s-f4-stop")
		h.driveDirectHandshake()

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
		if h.eng.inFlightCmds[reqID] == nil {
			t.Fatal("expected in-flight command")
		}
		// Simulate stopped engine while DirectDcSendResult(ok=false, handed_off=false) arrives.
		h.eng.running = false
		res := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcSendResult{
				DirectDcSendResult: &corev1.DirectDcSendResultEvent{
					PcId:      send.PcId,
					SendId:    send.SendId,
					Ok:        false,
					HandedOff: false,
					Error:     "not_ready",
				},
			}}},
		})
		if len(res.Settled) != 1 {
			t.Fatalf("expected 1 settled command, got %+v", res.Settled)
		}
		if res.Settled[0].Category != outcome.NotSent || res.Settled[0].Expired {
			t.Fatalf("expected NotSent with expired=false when stopped before handoff, got %+v", res.Settled[0])
		}
		// Transfers treat only known transient codes as "wait for reconnect".
		if res.Settled[0].ErrorCode != errCodeUnavailable || res.Settled[0].ErrorReason.Kind != world.ReasonNotConnected {
			t.Fatalf("expected unavailable/not-connected when stopped before handoff, got %q %+v", res.Settled[0].ErrorCode, res.Settled[0].ErrorReason)
		}
	})
}

// F9: Inbound direct frames matching RequestId but with wrong PayloadKind or wrong
// Sender must be ignored and must not consume the pending direct RPC slot.
func TestDirectDcMessageReceivedRejectsWrongKindOrSender(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-f9")
	h.driveDirectHandshake()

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
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcSendResult{
			DirectDcSendResult: &corev1.DirectDcSendResultEvent{PcId: send.PcId, SendId: send.SendId, Ok: true, HandedOff: true},
		}}},
	})

	// 1) Wrong PayloadKind (COMMAND instead of COMMAND_RESULT) with matching RequestId/MachineId/Sender.
	wrongKindEnv := &v1.Envelope{
		Header: mustMarshal(&v1.Header{
			Kind:      v1.PayloadKind_PAYLOAD_KIND_COMMAND,
			MachineId: h.daemon.id,
			Sender:    h.daemon.id,
			RequestId: reqID,
		}),
	}
	r1 := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{PcId: send.PcId, RawEnvelope: mustMarshal(wrongKindEnv)},
		}}},
	})
	if len(r1.Settled) != 0 {
		t.Fatalf("wrong PayloadKind must not settle RPC, got %+v", r1.Settled)
	}
	if h.eng.directPendingRpc[directRpcKey{pcID: send.PcId, requestID: reqID}] == nil {
		t.Fatal("wrong PayloadKind consumed pending direct RPC slot")
	}

	// 2) Wrong Sender (client ID instead of machineID) with matching RequestId/Kind/MachineId.
	wrongSenderEnv := &v1.Envelope{
		Header: mustMarshal(&v1.Header{
			Kind:      v1.PayloadKind_PAYLOAD_KIND_COMMAND_RESULT,
			MachineId: h.daemon.id,
			Sender:    h.client.id,
			RequestId: reqID,
		}),
	}
	r2 := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{PcId: send.PcId, RawEnvelope: mustMarshal(wrongSenderEnv)},
		}}},
	})
	if len(r2.Settled) != 0 {
		t.Fatalf("wrong Sender must not settle RPC, got %+v", r2.Settled)
	}
	if h.eng.directPendingRpc[directRpcKey{pcID: send.PcId, requestID: reqID}] == nil {
		t.Fatal("wrong Sender consumed pending direct RPC slot")
	}

	// 3) Genuine COMMAND_RESULT from daemon still completes the RPC cleanly.
	r3 := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        send.PcId,
				RawEnvelope: mustMarshal(h.sealCommandResult(reqID, "", "executed", "ok")),
			},
		}}},
	})
	if len(r3.Settled) != 1 || r3.Settled[0].Category != outcome.Executed {
		t.Fatalf("expected genuine reply to execute cleanly, got %+v", r3.Settled)
	}
}

// F12: a command that never got to the server settles as not sent. That the server was not reached is all a transport
// error tells: whether this device has a network is for the platform to say.
func TestTransportErrorReportsNoServer(t *testing.T) {
	for _, tc := range []struct {
		name     string
		kind     corev1.RelayTransportErrorKind
		wantCode string
	}{
		{"host not resolved", corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_DNS_UNRESOLVED, errCodeUnresolvedHost},
		{"connection refused", corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK, errCodeNetwork},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newDirectSyncHarness(t)
			h.connectMainAndList("s-dns")
			h.driveDirectHandshake()
			// Clear relayEpoch and force relay so Forward must probe /healthz first; its failure produces
			// OUTCOME_SOURCE_TRANSPORT + NotForwarded=true.
			h.eng.relayEpoch = ""
			reqID, ok, effs := h.submitAndDrain(SubmitCommandParams{
				MachineID:  h.daemon.id,
				ForceRelay: true,
				Command:    &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
			})
			if !ok {
				t.Fatal("submit failed")
			}
			var rpcEff *corev1.RelayRpcEffect
			for _, eff := range effs {
				if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_HEALTHZ {
					rpcEff = r
					break
				}
			}
			if rpcEff == nil {
				t.Fatal("expected RelayRpcEffect(HEALTHZ)")
			}
			res := h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
					RelayRpcResult: &corev1.RelayRpcResultEvent{
						OpId:               rpcEff.OpId,
						TransportErrorKind: tc.kind,
						DiagnosticMessage:  tc.name,
					},
				}}},
			})
			if len(res.Settled) != 1 {
				t.Fatalf("expected 1 settled command for %s, got %+v", reqID, res.Settled)
			}
			got := res.Settled[0]
			if got.Category != outcome.NotSent || got.ErrorCode != tc.wantCode || got.ErrorReason.Kind != world.ReasonNoServer {
				t.Fatalf("expected NotSent/%s/ReasonNoServer, got %+v", tc.wantCode, got)
			}
		})
	}
}

// 2.4-1 extra coverage: direct RPC timer fires while send is still queued (p.timedOut=true),
// and a valid reply arrives before DirectDcSendResultEvent.
func TestDirectRpcTimeoutAwaitingSendResultStillAcceptsReply(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-to-reply")
	h.driveDirectHandshake()

	reqID, ok, effs := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
	})
	if !ok {
		t.Fatal("submit failed")
	}
	send := findDirectDcSend(effs)
	timer := findDirectRpcTimer(effs)
	if send == nil || timer == nil {
		t.Fatalf("expected direct send & timer, got send=%v timer=%v", send, timer)
	}

	// Timer fires before DirectDcSendResultEvent -> emits DirectDcCancelSendEffect and waits.
	h.now += timer.DelayMs
	tRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: timer.TimerId, Kind: timer.Kind, Key: timer.Key},
		}}},
	})
	var sawCancel bool
	for _, eff := range tRes.Effects {
		if c := eff.GetTransport().GetDirectDcCancelSend(); c != nil && c.SendId == send.SendId {
			sawCancel = true
		}
	}
	if !sawCancel || len(tRes.Settled) != 0 {
		t.Fatalf("expected DirectDcCancelSendEffect and unsettled RPC, sawCancel=%v settled=%+v", sawCancel, tRes.Settled)
	}

	// Reply arrives over DC before DirectDcSendResultEvent -> must still settle as Executed.
	rRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        send.PcId,
				RawEnvelope: mustMarshal(h.sealCommandResult(reqID, "", "executed", "ok")),
			},
		}}},
	})
	if len(rRes.Settled) != 1 || rRes.Settled[0].Category != outcome.Executed {
		t.Fatalf("expected Executed reply while awaiting cancel send result, got %+v", rRes.Settled)
	}
}

// 2.4-1 extra coverage: DirectDcStateEvent(open=false) fails in-flight direct RPC and falls back to relay.
func TestDirectDcStateClosedFailsInFlightDirectRpc(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-dc-close")
	h.driveDirectHandshake()

	_, ok, effs := h.submitAndDrain(SubmitCommandParams{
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

	dcRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcState{
			DirectDcState: &corev1.DirectDcStateEvent{PcId: send.PcId, Open: false},
		}}},
	})
	var sawRelay bool
	for _, eff := range dcRes.Effects {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			sawRelay = true
		}
	}
	if !sawRelay {
		t.Fatal("expected relay fallback after DirectDcState(open=false)")
	}
	if len(h.eng.directPendingRpc) != 0 {
		t.Fatalf("expected directPendingRpc cleared after DC close, got %d", len(h.eng.directPendingRpc))
	}
}

// 2.4-1 extra coverage: dual-send with direct pre-handoff cancel (handed_off=false)
// and relay server NotForwarded settles as NotSent (never Unknown).
func TestDualSendDirectPreHandoffCancelAndRelayNotForwardedSettlesNotSent(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-dual-ns")
	h.driveDirectHandshake()
	// Clear relayEpoch so the relay leg probes /healthz first, allowing a clean
	// NotForwarded=true transport failure on the relay leg.
	h.eng.relayEpoch = ""

	_, ok, effs := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		SessionID: "s-dual-ns",
		Command:   &v1.Command{Kind: &v1.Command_Send{Send: &v1.SendRequest{SessionId: "s-dual-ns", Text: "hi"}}},
	})
	if !ok {
		t.Fatal("submit failed")
	}
	send := findDirectDcSend(effs)
	var relayEff *corev1.RelayRpcEffect
	for _, eff := range effs {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_HEALTHZ {
			relayEff = r
			break
		}
	}
	if send == nil || relayEff == nil {
		t.Fatalf("expected dual-send direct & relay healthz legs, got send=%v relay=%v", send, relayEff)
	}

	// Direct fails pre-handoff.
	h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcSendResult{
			DirectDcSendResult: &corev1.DirectDcSendResultEvent{PcId: send.PcId, SendId: send.SendId, Ok: false, HandedOff: false, Error: "canceled"},
		}}},
	})
	// Relay /healthz returns NotForwarded (network failure before Forward ever sent).
	res := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:               relayEff.OpId,
				TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
				DiagnosticMessage:  "offline",
			},
		}}},
	})
	if len(res.Settled) != 1 || res.Settled[0].Category != outcome.NotSent {
		t.Fatalf("expected NotSent when direct was pre-handoff canceled and relay NotForwarded, got %+v", res.Settled)
	}
}

func TestCancelAllTimersDeterministicOrder(t *testing.T) {
	runOnce := func() []uint64 {
		e := NewEngine()
		var ids []uint64
		e.Run(func(ctx *StepContext) {
			for i := 0; i < 12; i++ {
				e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_DIRECT_SESSION, fmt.Sprintf("k-%02d", i), 1000)
			}
		})
		res := e.Run(func(ctx *StepContext) {
			e.cancelAllTimers(ctx)
		})
		for _, eff := range res.Effects {
			if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil {
				ids = append(ids, ct.TimerId)
			}
		}
		return ids
	}
	want := runOnce()
	if len(want) != 12 {
		t.Fatalf("expected 12 cancel timer effects, got %d", len(want))
	}
	for i := 0; i < 20; i++ {
		got := runOnce()
		if len(got) != len(want) {
			t.Fatalf("run %d: len mismatch %d vs %d", i, len(got), len(want))
		}
		for j := range want {
			if got[j] != want[j] {
				t.Fatalf("run %d: non-deterministic cancelAllTimers order: got=%v want=%v", i, got, want)
			}
		}
	}
}

// 2.3.2: Outside demoMode, shells must not be able to inject raw CommandOutcomeEvent
// to bypass sealed direct/relay verification.
func TestHandleCommandOutcomeIgnoredOutsideDemoMode(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-gate")
	h.driveDirectHandshake()

	reqID, ok, effs := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
	})
	if !ok || findDirectDcSend(effs) == nil {
		t.Fatal("expected in-flight direct command")
	}
	prep := h.eng.inFlightCmds[reqID]
	var attemptID string
	for aid := range prep.PendingAttempts {
		attemptID = aid
		break
	}
	res := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:         reqID,
				AttemptId:         attemptID,
				Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
				Signed:            true,
				HashesMatch:       true,
				AttemptBound:      true,
				OuterMatchesInner: true,
				OuterOutcome:      "executed",
				RawResult:         mustMarshal(&v1.CommandResult{Outcome: "executed", ResultAvailable: true}),
			},
		}}},
	})
	if len(res.Settled) != 0 {
		t.Fatalf("non-demo engine must ignore shell CommandOutcomeEvent, got settled=%+v", res.Settled)
	}
	if h.eng.inFlightCmds[reqID] == nil {
		t.Fatal("non-demo engine must keep command in-flight after ignored CommandOutcomeEvent")
	}
}

// 2.3.2: Local direct_rpc_limit (128 pending cap) during dual-send preflight
// must release the direct ticket instead of calling FailTicket and penalizing
// the peer's direct health score.
func TestDirectRpcLimitDoesNotPenalizePeerHealth(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-limit-health")
	h.driveDirectHandshake()
	h.eng.relayEpoch = "ep-1"
	h.eng.cachedToken = "tok-1"
	h.eng.tokenExpiresMs = h.now + 60_000
	basePending := h.eng.transportCoord.PendingTicketCount()

	// Fill local directPendingRpc cap (128).
	h.eng.directPendingRpc = make(map[directRpcKey]*pendingDirectRpc, directRpcMaxPending)
	for i := 0; i < directRpcMaxPending; i++ {
		k := directRpcKey{pcID: h.readPCID, requestID: fmt.Sprintf("cap-%d", i)}
		h.eng.directPendingRpc[k] = &pendingDirectRpc{pcID: h.readPCID, requestID: k.requestID, sendID: uint64(i + 1)}
	}

	// Submit non-interactive read commands hitting the local 128 cap: on single-leg
	// direct attempts (t.interactive=false), calling FailTicket would trip the peer's
	// direct routing backoff/circuit breaker even though the peer is healthy.
	for i := 0; i < 6; i++ {
		_, ok, _ := h.submitAndDrain(SubmitCommandParams{
			MachineID: h.daemon.id,
			Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
		})
		if !ok {
			t.Fatalf("submit %d failed", i)
		}
	}
	// After local cap hits, PrepareAttempt must still prefer UseDirect=true (peer
	// direct routing health was not penalized) and all direct tickets were released.
	dec := h.eng.transportCoord.PrepareAttempt(h.now, h.daemon.id, transport.Hint{Use: transport.UseRead}, h.now+10_000, false)
	if dec.TicketID != 0 {
		h.eng.transportCoord.ReleaseTicket(dec.TicketID)
	}
	if !dec.UseDirect {
		t.Fatal("local direct_rpc_limit penalized peer direct routing health (PrepareAttempt fell back to relay)")
	}
	if got := h.eng.transportCoord.PendingTicketCount(); got != basePending {
		t.Fatalf("expected direct tickets cleanly released on local cap, got pending=%d want=%d", got, basePending)
	}
}

func TestDirectSlowComputeTimeoutAndLiveProbeTimeoutPreservesDirectRead(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-live-probe")
	h.driveDirectHandshake()
	h.eng.relayEpoch = "ep-1"
	h.eng.cachedToken = "tok-1"
	h.eng.tokenExpiresMs = h.now + 60_000

	// 1. Slow-compute read commands (ListModels, GetUsageStats) get the 15s direct
	// timeout instead of 3s so cold daemon probes don't trip false direct timeouts.
	_, ok, listEffs := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		Command:   &v1.Command{Kind: &v1.Command_ListModels{ListModels: &v1.ListModelsRequest{Agent: v1.Agent_AGENT_ANTIGRAVITY}}},
	})
	if !ok {
		t.Fatal("submit ListModels failed")
	}
	listTimer := findDirectRpcTimer(listEffs)
	if listTimer == nil || listTimer.DelayMs != 15_000 {
		t.Fatalf("expected 15000ms direct RPC timer for ListModels, got %+v", listTimer)
	}

	// 2. When the direct PC has a fresh liveness probe echo (Missed == 0), a single
	// 3s direct_rpc_timeout retries over relay without exiling UseRead to 60s backoff.
	fireDirectSession := func() StepResult {
		tk := timerKey{kind: corev1.TimerKind_TIMER_KIND_DIRECT_SESSION}
		return h.step(&corev1.Event{
			NowMs: h.now,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{
					TimerId: h.eng.timers[tk].id,
					Kind:    corev1.TimerKind_TIMER_KIND_DIRECT_SESSION,
				},
			}}},
		})
	}
	_, ok, readEffs := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
	})
	if !ok {
		t.Fatal("submit GetSettings failed")
	}
	sendEff := findDirectDcSend(readEffs)
	rpcTimer := findDirectRpcTimer(readEffs)
	if sendEff == nil || rpcTimer == nil || rpcTimer.DelayMs != 3_000 {
		t.Fatalf("expected 3000ms direct send/timer for GetSettings, send=%+v timer=%+v", sendEff, rpcTimer)
	}
	// Mark DC send handed off, then send and echo a fresh liveness probe shortly before the 3s timeout.
	h.step(&corev1.Event{
		NowMs: h.now + 10,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcSendResult{
			DirectDcSendResult: &corev1.DirectDcSendResultEvent{PcId: sendEff.PcId, SendId: sendEff.SendId, Ok: true, HandedOff: true},
		}}},
	})
	h.now += 2_000
	h.eng.monoMs = h.now
	probeEffs := fireDirectSession()
	var probeRaw []byte
	for _, eff := range probeEffs.Effects {
		if sp := eff.GetTransport().GetDirectPcSendProbe(); sp != nil && sp.PcId == h.readPCID {
			probeRaw = sp.Raw
			break
		}
	}
	if len(probeRaw) == 0 {
		t.Fatal("expected liveness probe send on read PC")
	}
	probeReply := append([]byte(nil), probeRaw...)
	probeReply[0] = 1
	h.step(&corev1.Event{
		NowMs: h.now + 120,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcProbeReceived{
			DirectPcProbeReceived: &corev1.DirectPcProbeReceivedEvent{PcId: h.readPCID, Raw: probeReply},
		}}},
	})
	h.now += 1_000
	h.eng.monoMs = h.now
	timeoutEffs := h.step(&corev1.Event{
		NowMs: h.now,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: rpcTimer.TimerId, Kind: corev1.TimerKind_TIMER_KIND_DIRECT_SESSION, Key: rpcTimer.Key},
		}}},
	})
	// The timed-out command must fall back to relay...
	sawRelayRetry := false
	for _, eff := range timeoutEffs.Effects {
		if rr := eff.GetTransport().GetRelayRpc(); rr != nil && rr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			sawRelayRetry = true
		}
	}
	if !sawRelayRetry {
		t.Fatalf("expected timed-out direct read to fall back to relay, got %+v", timeoutEffs)
	}
	// ...while UseRead stays Direct because liveness probes are actively echoing.
	st := h.eng.transportCoord.Status(h.now, h.daemon.id)
	if st.Read != transport.Direct || st.ReadSlow {
		t.Fatalf("expected UseRead to stay Direct when liveness probe is healthy, got %+v", st)
	}

	// 3. Conversely, once liveness echoes go stale (>2.5s without echo), a direct_rpc_timeout
	// DOES penalize UseRead into Relay fallback.
	_, ok, readEffs2 := h.submitAndDrain(SubmitCommandParams{
		MachineID: h.daemon.id,
		Command:   &v1.Command{Kind: &v1.Command_GetSettings{GetSettings: &v1.GetSettingsRequest{}}},
	})
	if !ok {
		t.Fatal("submit 2nd GetSettings failed")
	}
	sendEff2 := findDirectDcSend(readEffs2)
	rpcTimer2 := findDirectRpcTimer(readEffs2)
	if sendEff2 == nil || rpcTimer2 == nil {
		t.Fatalf("expected direct send/timer for 2nd GetSettings, send=%+v timer=%+v", sendEff2, rpcTimer2)
	}
	h.step(&corev1.Event{
		NowMs: h.now + 10,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcSendResult{
			DirectDcSendResult: &corev1.DirectDcSendResultEvent{PcId: sendEff2.PcId, SendId: sendEff2.SendId, Ok: true, HandedOff: true},
		}}},
	})
	h.now += 3_000
	h.eng.monoMs = h.now
	h.step(&corev1.Event{
		NowMs: h.now,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: rpcTimer2.TimerId, Kind: corev1.TimerKind_TIMER_KIND_DIRECT_SESSION, Key: rpcTimer2.Key},
		}}},
	})
	st2 := h.eng.transportCoord.Status(h.now, h.daemon.id)
	if st2.Read != transport.Relay || !st2.ReadSlow {
		t.Fatalf("expected UseRead to fall back to Relay when probe echoes are stale, got %+v", st2)
	}
}

// Benchmarks for the DirectDc byte-pipe path.
func BenchmarkDirectPushedEvents1000(b *testing.B) {
	t := &testing.T{}
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-bench")
	h.driveDirectHandshake()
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
			h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
					DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{PcId: h.readPCID, RawEnvelope: raw},
				}}},
			})
		}
	}
}

func BenchmarkDirect50MiBDownload(b *testing.B) {
	const (
		chunkSize = 64 * 1024
		numChunks = 800 // 800 * 64 KiB = 50 MiB
	)
	payload := bytes.Repeat([]byte{0xab}, chunkSize)
	t := &testing.T{}
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-dl")
	h.driveDirectHandshake()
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
		}
	}
}

// Ensure sha256 import stays unused-free if needed.
var _ = sha256.Size
