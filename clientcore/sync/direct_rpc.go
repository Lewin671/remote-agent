package sync

import (
	"slices"
	"strconv"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

const (
	directRpcMaxPending       = 128
	directRpcDefaultTimeoutMs = 3_000
	directRpcMinTimeoutMs     = 1
	directRpcMaxTimeoutMs     = 30_000
	directRpcTimerPrefix      = "rpc:"

	// Unified inbound direct pushed-event gate (harmonized from iOS DirectEventQueueGate):
	// bounds in-flight pushed envelopes awaiting async decryption without affecting inline crypto.
	directEventMaxPerSession = 16
	directEventMaxTotalBytes = 512 * 1024
	directEventMinCostBytes  = 64
)

type directRpcKey struct {
	pcID      uint64
	requestID string
}

type pendingDirectRpc struct {
	sendID         uint64
	pcID           uint64
	machineID      string
	requestID      string
	attemptID      string
	ticketID       uint64
	startedMonoMs  int64
	deadlineMonoMs int64
	handedOff      bool
	sendDone       bool
	timedOut       bool
	timerKey       string
}

func (e *Engine) allocDirectSendID() uint64 {
	e.nextDirectSendSeq++
	return e.nextDirectSendSeq
}

func clampDirectRpcTimeoutMs(timeoutMs int64) int64 {
	if timeoutMs <= 0 {
		return directRpcDefaultTimeoutMs
	}
	if timeoutMs < directRpcMinTimeoutMs {
		return directRpcMinTimeoutMs
	}
	if timeoutMs > directRpcMaxTimeoutMs {
		return directRpcMaxTimeoutMs
	}
	return timeoutMs
}

func (e *Engine) directElapsedMs(startedMonoMs int64) float64 {
	elapsedMs := float64(max(int64(0), e.monoMs-startedMonoMs))
	if elapsedMs <= 0 {
		return 0.01
	}
	return elapsedMs
}

func (e *Engine) removeDirectRpc(ctx *StepContext, p *pendingDirectRpc, cancelTimer bool) {
	if p == nil {
		return
	}
	key := directRpcKey{pcID: p.pcID, requestID: p.requestID}
	if e.directPendingRpc[key] == p {
		delete(e.directPendingRpc, key)
	}
	if e.directPendingBySendID[p.sendID] == p {
		delete(e.directPendingBySendID, p.sendID)
	}
	if e.directPendingByAttempt[p.attemptID] == p {
		delete(e.directPendingByAttempt, p.attemptID)
	}
	if cancelTimer && ctx != nil && p.timerKey != "" {
		e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_DIRECT_SESSION, p.timerKey)
	}
}

func (e *Engine) prepareDirectRpcSend(prep *PreparedCommand, dec directRouteArg) ([]byte, string) {
	if prep.SealedEnvelope == nil || dec.pcID == 0 || e.transportCoord == nil {
		return nil, "direct_not_ready"
	}
	_, machineID, _, ok := e.transportCoord.InboundDCContext(e.nowMs, dec.pcID)
	if !ok || machineID != prep.MachineID {
		return nil, "direct_not_ready"
	}
	key := directRpcKey{pcID: dec.pcID, requestID: prep.RequestID}
	if len(e.directPendingRpc) >= directRpcMaxPending || e.directPendingRpc[key] != nil {
		return nil, "direct_rpc_limit"
	}
	rawSealed, err := proto.Marshal(prep.SealedEnvelope)
	if err != nil || len(rawSealed) == 0 {
		return nil, "marshal_failed"
	}
	return rawSealed, ""
}

func (e *Engine) emitCommandDirectLegViaPipe(
	ctx *StepContext,
	prep *PreparedCommand,
	attemptID string,
	dec directRouteArg,
) {
	rawSealed, failDetail := e.prepareDirectRpcSend(prep, dec)
	if failDetail != "" {
		e.handleCommandOutcomeInternal(ctx, &cmdOutcome{
			CommandOutcomeEvent: &corev1.CommandOutcomeEvent{
				RequestId:       prep.RequestID,
				AttemptId:       attemptID,
				Source:          corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
				NotForwarded:    true,
				TransportCode:   errCodePathChanged,
				TransportDetail: failDetail,
				RouteWasDirect:  true,
				ElapsedMs:       0.01,
			},
			DirectTicketID: dec.ticketID,
			HandedOff:      false,
		})
		return
	}
	if e.directPendingRpc == nil {
		e.directPendingRpc = make(map[directRpcKey]*pendingDirectRpc)
	}
	if e.directPendingBySendID == nil {
		e.directPendingBySendID = make(map[uint64]*pendingDirectRpc)
	}
	if e.directPendingByAttempt == nil {
		e.directPendingByAttempt = make(map[string]*pendingDirectRpc)
	}
	key := directRpcKey{pcID: dec.pcID, requestID: prep.RequestID}
	sendID := e.allocDirectSendID()
	timerKey := directRpcTimerPrefix + strconv.FormatUint(sendID, 10)
	timeoutMs := clampDirectRpcTimeoutMs(dec.timeoutMs)
	p := &pendingDirectRpc{
		sendID:         sendID,
		pcID:           dec.pcID,
		machineID:      prep.MachineID,
		requestID:      prep.RequestID,
		attemptID:      attemptID,
		ticketID:       dec.ticketID,
		startedMonoMs:  e.monoMs,
		deadlineMonoMs: e.monoMs + timeoutMs,
		timerKey:       timerKey,
	}
	e.directPendingRpc[key] = p
	e.directPendingBySendID[sendID] = p
	e.directPendingByAttempt[attemptID] = p
	e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_DIRECT_SESSION, timerKey, timeoutMs)
	ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_DirectDcSendMessage{
		DirectDcSendMessage: &corev1.DirectDcSendMessageEffect{
			PcId:    dec.pcID,
			SendId:  sendID,
			Payload: rawSealed,
		},
	}}),
	)
}

func (e *Engine) emitDirectDcCancelSend(ctx *StepContext, pcID, sendID uint64) {
	if ctx == nil || pcID == 0 || sendID == 0 {
		return
	}
	ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_DirectDcCancelSend{
		DirectDcCancelSend: &corev1.DirectDcCancelSendEffect{
			PcId:   pcID,
			SendId: sendID,
		},
	}}),
	)
}

func (e *Engine) cancelDirectRpcAttempt(ctx *StepContext, attemptID string) {
	if attemptID == "" {
		return
	}
	p := e.directPendingByAttempt[attemptID]
	if p == nil {
		return
	}
	if !p.sendDone {
		e.emitDirectDcCancelSend(ctx, p.pcID, p.sendID)
	}
	e.removeDirectRpc(ctx, p, true)
}

func (e *Engine) handleDirectDcSendResult(ctx *StepContext, ev *corev1.DirectDcSendResultEvent) {
	if ev == nil || ev.SendId == 0 {
		return
	}
	p := e.directPendingBySendID[ev.SendId]
	if p == nil || p.pcID != ev.PcId {
		return
	}
	p.sendDone = true
	if ev.Ok || ev.HandedOff {
		p.handedOff = true
	}
	if ev.Ok && !p.timedOut {
		return
	}
	e.removeDirectRpc(ctx, p, !p.timedOut)
	detail := ev.Error
	if detail == "" && p.timedOut {
		detail = "direct_rpc_timeout"
	}
	e.handleCommandOutcomeInternal(ctx, &cmdOutcome{
		CommandOutcomeEvent: &corev1.CommandOutcomeEvent{
			RequestId:       p.requestID,
			AttemptId:       p.attemptID,
			Source:          corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
			NotForwarded:    !p.handedOff,
			TransportCode:   errCodePathChanged,
			TransportDetail: detail,
			RouteWasDirect:  true,
			ElapsedMs:       e.directElapsedMs(p.startedMonoMs),
		},
		DirectTicketID: p.ticketID,
		HandedOff:      p.handedOff,
	})
}

func (e *Engine) onDirectRpcTimer(ctx *StepContext, key string) {
	rawID, ok := strings.CutPrefix(key, directRpcTimerPrefix)
	if !ok {
		return
	}
	sendID, err := strconv.ParseUint(rawID, 10, 64)
	if err != nil || sendID == 0 {
		return
	}
	p := e.directPendingBySendID[sendID]
	if p == nil || p.timedOut {
		return
	}
	if !p.sendDone {
		// The shell write may still be queued (e.g. bufferedAmount > 64 KiB) before handoff.
		// Request cancellation and settle once DirectDcSendResultEvent reports exact handed_off.
		p.timedOut = true
		e.emitDirectDcCancelSend(ctx, p.pcID, p.sendID)
		return
	}
	e.removeDirectRpc(ctx, p, false)
	e.handleCommandOutcomeInternal(ctx, &cmdOutcome{
		CommandOutcomeEvent: &corev1.CommandOutcomeEvent{
			RequestId:       p.requestID,
			AttemptId:       p.attemptID,
			Source:          corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
			NotForwarded:    !p.handedOff,
			TransportCode:   errCodePathChanged,
			TransportDetail: "direct_rpc_timeout",
			RouteWasDirect:  true,
			ElapsedMs:       e.directElapsedMs(p.startedMonoMs),
		},
		DirectTicketID: p.ticketID,
		HandedOff:      p.handedOff,
	})
}

func (e *Engine) failDirectRpcsForPC(ctx *StepContext, pcID uint64, reason string) {
	if pcID == 0 || len(e.directPendingRpc) == 0 {
		return
	}
	var matched []*pendingDirectRpc
	for _, p := range e.directPendingRpc {
		if p != nil && p.pcID == pcID {
			matched = append(matched, p)
		}
	}
	if len(matched) == 0 {
		return
	}
	slices.SortFunc(matched, func(a, b *pendingDirectRpc) int {
		if a.sendID < b.sendID {
			return -1
		}
		if a.sendID > b.sendID {
			return 1
		}
		return 0
	})
	for _, p := range matched {
		e.removeDirectRpc(ctx, p, true)
		handedOff := p.handedOff || !p.sendDone
		e.handleCommandOutcomeInternal(ctx, &cmdOutcome{
			CommandOutcomeEvent: &corev1.CommandOutcomeEvent{
				RequestId:       p.requestID,
				AttemptId:       p.attemptID,
				Source:          corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
				NotForwarded:    !handedOff,
				TransportCode:   errCodePathChanged,
				TransportDetail: reason,
				RouteWasDirect:  true,
				ElapsedMs:       e.directElapsedMs(p.startedMonoMs),
			},
			DirectTicketID: p.ticketID,
			HandedOff:      handedOff,
		})
	}
}

func (e *Engine) failAllDirectRpcs(ctx *StepContext, reason string) {
	if len(e.directPendingRpc) == 0 {
		return
	}
	matched := make([]*pendingDirectRpc, 0, len(e.directPendingRpc))
	for _, p := range e.directPendingRpc {
		if p != nil {
			matched = append(matched, p)
		}
	}
	slices.SortFunc(matched, func(a, b *pendingDirectRpc) int {
		if a.sendID < b.sendID {
			return -1
		}
		if a.sendID > b.sendID {
			return 1
		}
		return 0
	})
	for _, p := range matched {
		if !p.sendDone {
			e.emitDirectDcCancelSend(ctx, p.pcID, p.sendID)
		}
		e.removeDirectRpc(ctx, p, true)
		handedOff := p.handedOff || !p.sendDone
		e.handleCommandOutcomeInternal(ctx, &cmdOutcome{
			CommandOutcomeEvent: &corev1.CommandOutcomeEvent{
				RequestId:       p.requestID,
				AttemptId:       p.attemptID,
				Source:          corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
				NotForwarded:    !handedOff,
				TransportCode:   errCodePathChanged,
				TransportDetail: reason,
				RouteWasDirect:  true,
				ElapsedMs:       e.directElapsedMs(p.startedMonoMs),
			},
			DirectTicketID: 0,
			HandedOff:      handedOff,
		})
	}
}

func (e *Engine) rescheduleDirectRpcTimers(ctx *StepContext) {
	if len(e.directPendingBySendID) == 0 {
		return
	}
	list := make([]*pendingDirectRpc, 0, len(e.directPendingBySendID))
	for _, p := range e.directPendingBySendID {
		if p != nil && !p.timedOut && p.timerKey != "" {
			list = append(list, p)
		}
	}
	slices.SortFunc(list, func(a, b *pendingDirectRpc) int {
		if a.sendID < b.sendID {
			return -1
		}
		if a.sendID > b.sendID {
			return 1
		}
		return 0
	})
	for _, p := range list {
		if e.directPendingBySendID[p.sendID] != p || p.timedOut {
			continue
		}
		rem := p.deadlineMonoMs - e.monoMs
		if rem <= 0 {
			e.onDirectRpcTimer(ctx, p.timerKey)
			continue
		}
		e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_DIRECT_SESSION, p.timerKey, rem)
	}
}

func (e *Engine) clearDirectPendingState() {
	clear(e.directPendingRpc)
	clear(e.directPendingBySendID)
	clear(e.directPendingByAttempt)
	clear(e.directEventInFlightCount)
	e.directEventInFlightBytes = 0
	e.directEventGateGen++
}

func (e *Engine) admitDirectEvent(sid string, rawBytes int) (int, uint64, bool) {
	cost := max(rawBytes, directEventMinCostBytes)
	if e.directEventInFlightCount == nil {
		e.directEventInFlightCount = make(map[string]int)
	}
	if e.directEventInFlightCount[sid] >= directEventMaxPerSession ||
		e.directEventInFlightBytes+cost > directEventMaxTotalBytes {
		return 0, 0, false
	}
	e.directEventInFlightCount[sid]++
	e.directEventInFlightBytes += cost
	return cost, e.directEventGateGen, true
}

func (e *Engine) releaseDirectEvent(sid string, cost int, gen uint64) {
	if cost <= 0 || gen != e.directEventGateGen {
		return
	}
	e.directEventInFlightBytes = max(0, e.directEventInFlightBytes-cost)
	if c := e.directEventInFlightCount[sid]; c <= 1 {
		delete(e.directEventInFlightCount, sid)
	} else {
		e.directEventInFlightCount[sid] = c - 1
	}
}

func (e *Engine) handleDirectDcMessageReceived(ctx *StepContext, ev *corev1.DirectDcMessageReceivedEvent) {
	if ev == nil || ev.PcId == 0 || len(ev.RawEnvelope) == 0 || e.transportCoord == nil || e.secEngine == nil {
		return
	}
	roundID, machineID, use, ok := e.transportCoord.InboundDCContext(e.nowMs, ev.PcId)
	if !ok || machineID == "" {
		return
	}
	var env v1.Envelope
	if err := proto.Unmarshal(ev.RawEnvelope, &env); err != nil {
		return
	}
	var header v1.Header
	if err := proto.Unmarshal(env.Header, &header); err != nil {
		return
	}
	rawLen := len(ev.RawEnvelope)

	if use == transport.UseRead && header.Kind == v1.PayloadKind_PAYLOAD_KIND_EVENT {
		if !e.running || !e.foreground {
			return
		}
		if header.MachineId != machineID || header.Sender != machineID {
			return
		}
		if !e.transportCoord.PushedEventAllowed(e.nowMs, roundID, use, header.MachineId, header.Sender) {
			return
		}
		sid := header.SessionId
		if sid == "" || header.Seq == 0 || !e.watchedSessions[sid] {
			return
		}
		s := e.sessions[sid]
		if s == nil || s.MachineID != machineID {
			return
		}
		b := e.buffers[sid]
		if b == nil || b.tailRequested {
			return
		}
		if e.security.Loaded && !e.security.TrustedMachines[machineID] {
			return
		}
		cost, gen, admitted := e.admitDirectEvent(sid, rawLen)
		if !admitted {
			return
		}
		e.transportCoord.RecordDCRx(e.nowMs, ev.PcId, 1, int64(rawLen))
		op := &pendingSecOp{
			kind:            secOpDirectEvents,
			sid:             sid,
			machineID:       machineID,
			b:               b,
			pcID:            ev.PcId,
			directEventCost: cost,
			directEventGen:  gen,
		}
		tag := e.allocSecOp(op)
		effs := e.secEngine.OpenBatchTag(e.nowMs, []security.OpenItem{{
			Env:             &env,
			ExpectedPurpose: devicesec.Event,
			MachineID:       machineID,
			SessionID:       sid,
			History:         false,
		}}, tag)
		e.emitRawEffects(ctx, effs)
		return
	}

	if use == transport.UseRead && header.Kind == v1.PayloadKind_PAYLOAD_KIND_TERMINAL_OUTPUT {
		if header.MachineId != machineID || header.Sender != machineID || header.RequestId == "" {
			return
		}
		ts := e.activeTerminals[header.RequestId]
		if ts == nil || ts.closed || ts.machineID != machineID {
			return
		}
		e.handleTerminalInboundEnvelope(ctx, ts, &env, rawLen, true, ev.PcId)
		return
	}

	if header.Kind != v1.PayloadKind_PAYLOAD_KIND_COMMAND_RESULT || header.RequestId == "" || header.MachineId != machineID || header.Sender != machineID {
		return
	}
	p := e.directPendingRpc[directRpcKey{pcID: ev.PcId, requestID: header.RequestId}]
	if p == nil || p.machineID != machineID {
		return
	}
	e.removeDirectRpc(ctx, p, true)
	e.transportCoord.RecordDCRx(e.nowMs, ev.PcId, 1, int64(rawLen))
	e.handleCommandOutcomeInternal(ctx, &cmdOutcome{
		CommandOutcomeEvent: &corev1.CommandOutcomeEvent{
			RequestId:      p.requestID,
			AttemptId:      p.attemptID,
			Source:         corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
			AttemptBound:   true,
			RouteWasDirect: true,
			ElapsedMs:      e.directElapsedMs(p.startedMonoMs),
		},
		DirectTicketID: p.ticketID,
		HandedOff:      true,
		SealedResult:   &env,
	})
}
