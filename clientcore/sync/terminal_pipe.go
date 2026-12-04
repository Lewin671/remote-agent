package sync

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"errors"
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/outcome"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

// DeliveredTermHistoryPage carries a decrypted TerminalHistoryPage from Core's
// terminal stream directly into app's termhistory.Machine without shell parsing.
type DeliveredTermHistoryPage struct {
	TerminalID string
	Page       *v1.TerminalHistoryPage
}

const (
	// Unified terminal pipe limits (single source of truth across Core and all
	// shells; inbound caps are also delivered on TerminalOpenSocketEffect).
	TerminalMaxInboundFrameBytes   = 1 * 1024 * 1024
	TerminalMaxInboundQueueFrames  = 512
	TerminalMaxInboundQueueBytes   = 2 * 1024 * 1024
	maxTerminalOpenBatchFrames     = 64
	TerminalMaxOutboundFrameBytes = 64 * 1024
	// Chunk terminal input at 8 KiB so each sealed frame fits comfortably inside
	// linkcore's 64 KiB TermInputCacheMaxBytes (charge = len(RawEnvelope) +
	// len(PlainBytes) + 128): with ~8.6 KiB actual Coordinator charge (~16.8 KiB
	// worst-case if PlainBytes were also populated), 7 frames (~56 KiB) stay in
	// flight concurrently (3 even under worst-case charge), each frame fits in a
	// single 16 KiB WebRTC fragment, and Web keeps AEAD inline (<= 16 KiB).
	TerminalMaxOutboundInputChunkBytes = 8 * 1024
	TerminalMaxOutboundQueueFrames     = 64
	TerminalMaxOutboundQueueBytes      = 4 * 1024 * 1024
	// Conservative upper bound on sealed v1.Envelope overhead over TerminalFrame
	// plaintext (Header + AEAD tag + nonce + Ed25519 signature + proto framing).
	terminalSealOverheadBoundBytes = 1024
	TerminalOpenTimeoutMs          = 20_000

	termControlNone    uint8 = 0
	termControlResize  uint8 = 1
	termControlHistory uint8 = 2
)

// TerminalReasonFromCode maps an internal terminal reason string to its structured
// TerminalStateReason enum.
func TerminalReasonFromCode(code string) corev1.TerminalStateReason {
	switch code {
	case "closed":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_CLOSED
	case "relay_closed", "no_leg", "reconnect_timeout", "output_gap_timeout":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED
	case "socket_error", "connect_error":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_SOCKET_ERROR
	case "timeout", "deadline_exceeded":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_TIMEOUT
	case "canceled":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_CANCELED
	case "not_found":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_NOT_FOUND
	case "unavailable":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNAVAILABLE
	case "unauthenticated", "permission_denied":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNAUTHENTICATED
	case "lease":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_LEASE_EXPIRED
	case "invalid", "untrusted":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_INVALID
	case "conflict":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_CONFLICT
	case "replay_overflow":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_REPLAY_OVERFLOW
	case "backlog":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_OUTPUT_BACKLOG
	case "input_backlog", "input_cache_full", "frame_too_large":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_BACKLOG
	case "input_fail_stop", "stream_failed", "reconcile_confirm":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_FAIL_STOP
	case "attach_unsupported", "barrier_timeout", "barrier_final", "daemon_unavailable", "barrier_entropy":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_INSTANCE_CHANGED
	case "rebuild_confirmed":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_REBUILD_CONFIRMED
	case "reconnecting":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_RECOVERING
	case "reconciled":
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_RECONCILED
	default:
		return corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED
	}
}

type activeTerminal struct {
	opID                   uint64
	streamID               string
	sessionID              string
	machineID              string
	terminalID             string
	initialLegID           []byte
	requestedLegs          map[string]bool
	initialLegOpened       bool
	openReqID              string
	openConfirmed          bool
	hasOpenTimer           bool
	openDeadlineMonoMs     int64
	reconnecting           bool
	needsConfirm           bool
	confirmNotified        bool
	confirmState           corev1.TerminalLifecycleState
	confirmReason          corev1.TerminalStateReason
	closed                 bool
	lastSocketErr          string
	lastSocketTransportErr bool
	legTokens              map[string]string

	nextOutSeq        uint64
	sendInFlight      bool
	inFlightSendOp    *pendingSecOp
	sendPumping       bool
	sendPendingFrames int
	sendPendingBytes  int
	waitingEntropy    bool
	waitingInputCache bool
	entropyRetried    bool
	sendQueue         []*pendingTermSend
	pendingResize       []byte
	pendingHistory      []byte
	pendingHistoryReqID string
	cachedInputPlain    map[uint64][]byte

	openInFlight          bool
	openPumping           bool
	openPendingFrames     int
	openPendingBytes      int
	pendingConsumedFrames int
	pendingConsumedBytes  int
	openQueue             []*pendingTermOpen
}

type pendingTermSend struct {
	purpose    devicesec.Purpose
	isInput    bool
	frameBytes []byte
	inputData  []byte
	inputOff   int
	inputEmpty bool
}

type pendingTermOpen struct {
	env        *v1.Envelope
	rawBytes   int
	fromDirect bool
	pcID       uint64
}

func (e *Engine) handleTerminalOpen(ctx *StepContext, act *corev1.TerminalOpenAction) {
	if act == nil || act.OpId == 0 {
		return
	}
	if e.demoMode {
		e.emitTerminalStateChanged(ctx, &corev1.TerminalStateChangedEffect{
			OpId:        act.OpId,
			State:       corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED,
			Reason:      corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNAVAILABLE,
			OpenSettled: true,
			OpenOk:      false,
		})
		return
	}
	machineID := ""
	if sess := e.sessions[act.SessionId]; sess != nil && sess.MachineID != "" {
		machineID = sess.MachineID
	} else {
		machineID = act.MachineId
	}
	if act.SessionId == "" || machineID == "" || e.secEngine == nil {
		e.emitTerminalStateChanged(ctx, &corev1.TerminalStateChangedEffect{
			OpId:        act.OpId,
			State:       corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED,
			Reason:      corev1.TerminalStateReason_TERMINAL_STATE_REASON_NOT_FOUND,
			OpenSettled: true,
			OpenOk:      false,
		})
		return
	}
	if _, ok := e.secEngine.SessionSeed(act.SessionId); !ok {
		e.emitTerminalStateChanged(ctx, &corev1.TerminalStateChangedEffect{
			OpId:        act.OpId,
			State:       corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED,
			Reason:      corev1.TerminalStateReason_TERMINAL_STATE_REASON_NOT_FOUND,
			OpenSettled: true,
			OpenOk:      false,
		})
		return
	}
	streamID := e.nextID(ctx)
	legID := []byte(streamID)
	ts := &activeTerminal{
		opID:          act.OpId,
		streamID:      streamID,
		sessionID:     act.SessionId,
		machineID:     machineID,
		terminalID:    act.TerminalId,
		initialLegID:  legID,
		requestedLegs: make(map[string]bool),
		legTokens:     make(map[string]string),
	}
	if e.activeTerminals == nil {
		e.activeTerminals = make(map[string]*activeTerminal)
	}
	e.activeTerminals[streamID] = ts
	ts.hasOpenTimer = true
	ts.openDeadlineMonoMs = e.monoMs + TerminalOpenTimeoutMs
	e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_TERMINAL_OPEN, ts.streamID, TerminalOpenTimeoutMs)

	if e.needsTerminalAuthRefresh() && e.running && !e.removed {
		forceLogin := e.cachedToken != ""
		if forceLogin {
			e.cachedToken = ""
			e.tokenExpiresMs = 0
		}
		tag := e.allocSecOp(&pendingSecOp{kind: secOpTerminalAuth, streamID: streamID})
		effs := e.secEngine.EnsureAuthTokenTag(e.nowMs, forceLogin, relayRpcDefaultTimeoutMs, tag)
		e.emitSecurityEffects(ctx, effs)
		e.maybeRequestEntropy(ctx)
		return
	}
	e.emitTerminalInitialSocket(ctx, ts, e.cachedToken)
}

func (e *Engine) needsTerminalAuthRefresh() bool {
	if e.cachedToken == "" {
		return true
	}
	return e.tokenExpiresMs > 0 && e.nowMs > 0 && e.nowMs >= e.tokenExpiresMs
}

func (e *Engine) finishTerminalAuth(ctx *StepContext, streamID string, res security.AuthTokenResult) {
	ts := e.activeTerminals[streamID]
	if ts == nil || ts.closed {
		return
	}
	if e.exitingAccount || res.Error != "" || res.Token == "" {
		var errText *corev1.Text
		if res.Error != "" {
			errText = &corev1.Text{Literal: res.Error}
		}
		code := res.ErrorCode
		if code == "" {
			code = errCodeUnauthenticated
		}
		e.failTerminalOpen(ctx, ts, code, errText)
		return
	}
	e.cachedToken = res.Token
	e.tokenExpiresMs = res.ExpiresMs
	e.emitTerminalInitialSocket(ctx, ts, res.Token)
}

func (e *Engine) onTerminalOpenTimer(ctx *StepContext, streamID string) {
	if streamID == "" {
		return
	}
	ts := e.activeTerminals[streamID]
	if ts == nil || ts.closed || ts.openConfirmed {
		return
	}
	ts.hasOpenTimer = false
	ts.openDeadlineMonoMs = 0
	e.failTerminalOpenWithReason(ctx, ts, corev1.TerminalStateReason_TERMINAL_STATE_REASON_TIMEOUT, nil)
}

func (e *Engine) rescheduleTerminalOpenTimers(ctx *StepContext) {
	if len(e.activeTerminals) == 0 {
		return
	}
	list := make([]*activeTerminal, 0, len(e.activeTerminals))
	for _, ts := range e.activeTerminals {
		if ts != nil && !ts.closed && !ts.openConfirmed && ts.hasOpenTimer {
			list = append(list, ts)
		}
	}
	slices.SortFunc(list, func(a, b *activeTerminal) int { return cmp.Compare(a.streamID, b.streamID) })
	for _, ts := range list {
		if ts.closed || ts.openConfirmed || !ts.hasOpenTimer {
			continue
		}
		rem := ts.openDeadlineMonoMs - e.monoMs
		if rem <= 0 {
			e.onTerminalOpenTimer(ctx, ts.streamID)
			continue
		}
		e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_TERMINAL_OPEN, ts.streamID, rem)
	}
}

func (e *Engine) emitTerminalInitialSocket(ctx *StepContext, ts *activeTerminal, token string) {
	if ts.legTokens == nil {
		ts.legTokens = make(map[string]string)
	}
	if ts.requestedLegs == nil {
		ts.requestedLegs = make(map[string]bool)
	}
	ts.legTokens[string(ts.initialLegID)] = token
	ts.requestedLegs[string(ts.initialLegID)] = true
	helloBytes := mustMarshal((&v1.TermHello{
		Token:     token,
		StreamId:  ts.streamID,
		MachineId: ts.machineID,
	}))
	ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_TerminalOpenSocket{
		TerminalOpenSocket: &corev1.TerminalOpenSocketEffect{
			OpId:                 ts.opID,
			StreamId:             ts.streamID,
			LegId:                bytes.Clone(ts.initialLegID),
			HelloBytes:           helloBytes,
			IsInitial:            true,
			MaxInboundFrames:     TerminalMaxInboundQueueFrames,
			MaxInboundBytes:      TerminalMaxInboundQueueBytes,
			MaxInboundFrameBytes: TerminalMaxInboundFrameBytes,
		},
	}}),
	)
}

func (e *Engine) emitTerminalCloseLeg(ctx *StepContext, streamID string, legID []byte) {
	ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_TerminalCloseSocket{
		TerminalCloseSocket: &corev1.TerminalCloseSocketEffect{
			StreamId: streamID,
			LegId:    bytes.Clone(legID),
		},
	}}),
	)
}

func (e *Engine) handleTerminalSocket(ctx *StepContext, ev *corev1.TerminalSocketEvent) {
	if ev == nil || ev.StreamId == "" {
		return
	}
	ts := e.activeTerminals[ev.StreamId]
	if ev.PolicyViolation {
		if ts != nil {
			if tok := ts.legTokens[string(ev.LegId)]; tok != "" {
				e.invalidateCachedToken(ctx, tok)
			}
		}
	}
	if ts == nil || ts.closed {
		return
	}
	isInitialLeg := bytes.Equal(ev.LegId, ts.initialLegID)
	if ev.Opened {
		if isInitialLeg && !ts.initialLegOpened {
			ts.initialLegOpened = true
			// M6: register in Coordinator before submitting OpenTerminal so early frames are buffered.
			e.emitCoordEffects(ctx, e.ensureTransportCoord().TerminalDirectOpen(
				e.nowMs, ts.streamID, ts.machineID, ts.sessionID, ts.initialLegID,
			))
			if ts.closed {
				return
			}
			reqID, dispatched := e.SubmitCommand(ctx, SubmitCommandParams{
				MachineID: ts.machineID,
				SessionID: ts.sessionID,
				Command: &v1.Command{
					Kind: &v1.Command_OpenTerminal{
						OpenTerminal: &v1.OpenTerminalRequest{
							SessionId: ts.sessionID,
							StreamId:  ts.streamID,
						},
					},
				},
				SkipConnectivityPreflight: true,
			})
			if !dispatched || reqID == "" {
				e.failTerminalOpen(ctx, ts, errCodeUnavailable, nil)
				return
			}
			ts.openReqID = reqID
			if e.terminalOpenByReqID == nil {
				e.terminalOpenByReqID = make(map[string]string)
			}
			e.terminalOpenByReqID[reqID] = ts.streamID
			return
		}
		if !ts.openConfirmed {
			if !isInitialLeg && len(ev.LegId) > 0 {
				e.emitTerminalCloseLeg(ctx, ts.streamID, ev.LegId)
			}
			return
		}
		legKey := string(ev.LegId)
		if len(ev.LegId) > 0 {
			if ts.requestedLegs != nil && !ts.requestedLegs[legKey] {
				e.emitTerminalCloseLeg(ctx, ts.streamID, ev.LegId)
				return
			}
			var superseded []string
			for k := range ts.requestedLegs {
				if k != legKey {
					superseded = append(superseded, k)
				}
			}
			slices.Sort(superseded)
			for _, old := range superseded {
				delete(ts.requestedLegs, old)
				e.emitTerminalCloseLeg(ctx, ts.streamID, []byte(old))
			}
			if ts.requestedLegs == nil {
				ts.requestedLegs = make(map[string]bool)
			}
			ts.requestedLegs[legKey] = true
		}
		ts.lastSocketErr = ""
		ts.lastSocketTransportErr = false
		e.emitCoordEffects(ctx, e.ensureTransportCoord().TerminalDirectLeg(
			e.nowMs, ts.streamID, ev.LegId, false, true, 0,
		))
		return
	}
	if ev.Closed {
		wasRequested := ts.requestedLegs == nil || ts.requestedLegs[string(ev.LegId)]
		delete(ts.requestedLegs, string(ev.LegId))
		if !ts.openConfirmed {
			if isInitialLeg {
				var errText *corev1.Text
				reason := corev1.TerminalStateReason_TERMINAL_STATE_REASON_CLOSED
				if ev.Error != "" {
					reason = corev1.TerminalStateReason_TERMINAL_STATE_REASON_SOCKET_ERROR
					errText = &corev1.Text{Literal: ev.Error}
				} else if ev.TransportError {
					reason = corev1.TerminalStateReason_TERMINAL_STATE_REASON_SOCKET_ERROR
				}
				e.failTerminalOpenWithReason(ctx, ts, reason, errText)
			}
			return
		}
		if !wasRequested {
			return
		}
		if ev.Error != "" {
			ts.lastSocketErr = ev.Error
		} else if ev.TransportError {
			ts.lastSocketTransportErr = true
		}
		e.emitCoordEffects(ctx, e.ensureTransportCoord().TerminalDirectLeg(
			e.nowMs, ts.streamID, ev.LegId, false, false, 0,
		))
	}
}

func (e *Engine) onTerminalOpenCmdSettled(
	ctx *StepContext,
	reqID string,
	cat outcome.Category,
	errCode string,
	errReason world.Reason,
) {
	streamID := e.terminalOpenByReqID[reqID]
	delete(e.terminalOpenByReqID, reqID)
	ts := e.activeTerminals[streamID]
	if ts == nil || ts.closed {
		return
	}
	ts.openReqID = ""
	if cat == outcome.Executed && errCode == "" {
		ts.openConfirmed = true
		ts.hasOpenTimer = false
		ts.openDeadlineMonoMs = 0
		e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_TERMINAL_OPEN, ts.streamID)
		// H-B: signal Coordinator that daemon confirmed OpenTerminal so direct AttachPath fires now.
		e.emitCoordEffects(ctx, e.ensureTransportCoord().TerminalDirectLeg(
			e.nowMs, ts.streamID, ts.initialLegID, false, true, 0,
		))
		e.emitTerminalStateChanged(ctx, &corev1.TerminalStateChangedEffect{
			OpId:        ts.opID,
			StreamId:    ts.streamID,
			OpenSettled: true,
			OpenOk:      true,
		})
		return
	}
	var errText *corev1.Text
	if errReason.Kind == world.ReasonPlain && errReason.Param != "" {
		errText = &corev1.Text{Literal: errReason.Param}
	}
	code := errCode
	if code == "" {
		code = "open_failed"
	}
	e.failTerminalOpen(ctx, ts, code, errText)
}

func clearTerminalQueues(ts *activeTerminal) {
	ts.sendQueue = nil
	ts.pendingResize = nil
	ts.pendingHistory = nil
	ts.pendingHistoryReqID = ""
	ts.inFlightSendOp = nil
	for _, plain := range ts.cachedInputPlain {
		clear(plain)
	}
	ts.cachedInputPlain = nil
	ts.sendPendingFrames = 0
	ts.sendPendingBytes = 0
	ts.sendInFlight = false
	ts.waitingEntropy = false
	ts.waitingInputCache = false
	ts.openQueue = nil
	ts.openPendingFrames = 0
	ts.openPendingBytes = 0
	ts.openInFlight = false
}

func (e *Engine) pruneCachedTerminalInputs(ts *activeTerminal) {
	if ts == nil || len(ts.cachedInputPlain) == 0 {
		return
	}
	coord := e.ensureTransportCoord()
	for seq, plain := range ts.cachedInputPlain {
		if !coord.TerminalInputCacheHas(ts.streamID, seq) {
			clear(plain)
			delete(ts.cachedInputPlain, seq)
		}
	}
	if len(ts.cachedInputPlain) == 0 {
		ts.cachedInputPlain = nil
	}
}

func collectUnsentInputDrafts(ts *activeTerminal, unsentSeqs []uint64) [][]byte {
	if ts == nil {
		return nil
	}
	var drafts [][]byte
	for _, seq := range unsentSeqs {
		if plain := ts.cachedInputPlain[seq]; len(plain) > 0 {
			drafts = append(drafts, bytes.Clone(plain))
		}
	}
	if ts.inFlightSendOp != nil {
		requeuePendingTermSend(ts, ts.inFlightSendOp)
		ts.inFlightSendOp = nil
	}
	for _, item := range ts.sendQueue {
		if item == nil || !item.isInput || item.inputEmpty || item.inputOff >= len(item.inputData) {
			continue
		}
		drafts = append(drafts, bytes.Clone(item.inputData[item.inputOff:]))
	}
	return drafts
}

func (e *Engine) cleanupClosedTerminal(ctx *StepContext, ts *activeTerminal, notifyCoord bool) {
	ts.closed = true
	ts.requestedLegs = nil
	ts.hasOpenTimer = false
	ts.openDeadlineMonoMs = 0
	e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_TERMINAL_OPEN, ts.streamID)
	clearTerminalQueues(ts)
	if ts.openReqID != "" {
		delete(e.terminalOpenByReqID, ts.openReqID)
		e.CancelCommand(ctx, ts.openReqID)
		ts.openReqID = ""
	}
	delete(e.activeTerminals, ts.streamID)
	if notifyCoord && ts.initialLegOpened {
		e.emitCoordEffects(ctx, e.ensureTransportCoord().TerminalDirectClose(e.nowMs, ts.streamID))
	}
	e.emitTerminalCloseLeg(ctx, ts.streamID, nil)
}

func (e *Engine) failTerminalOpen(ctx *StepContext, ts *activeTerminal, reasonCode string, errText *corev1.Text) {
	e.failTerminalOpenWithReason(ctx, ts, TerminalReasonFromCode(reasonCode), errText)
}

func (e *Engine) failTerminalOpenWithReason(
	ctx *StepContext,
	ts *activeTerminal,
	reason corev1.TerminalStateReason,
	errText *corev1.Text,
) {
	if ts == nil || ts.closed {
		return
	}
	e.cleanupClosedTerminal(ctx, ts, true)
	e.emitTerminalStateChanged(ctx, &corev1.TerminalStateChangedEffect{
		OpId:        ts.opID,
		StreamId:    ts.streamID,
		State:       corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED,
		Reason:      reason,
		ReasonText:  errText,
		OpenSettled: !ts.openConfirmed,
		OpenOk:      false,
		OpenError:   errText,
	})
}

func (e *Engine) handleTerminalClose(ctx *StepContext, act *corev1.TerminalCloseAction) {
	if act == nil {
		return
	}
	var ts *activeTerminal
	if act.StreamId != "" {
		ts = e.activeTerminals[act.StreamId]
	} else if act.OpId != 0 {
		for _, cand := range e.activeTerminals {
			if cand.opID == act.OpId {
				ts = cand
				break
			}
		}
	}
	if ts == nil || ts.closed {
		return
	}
	wasConfirmed := ts.openConfirmed
	e.cleanupClosedTerminal(ctx, ts, true)
	if !wasConfirmed {
		e.emitTerminalStateChanged(ctx, &corev1.TerminalStateChangedEffect{
			OpId:        ts.opID,
			StreamId:    ts.streamID,
			State:       corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED,
			Reason:      corev1.TerminalStateReason_TERMINAL_STATE_REASON_CANCELED,
			OpenSettled: true,
			OpenOk:      false,
		})
	}
}

func (e *Engine) closeAllActiveTerminals(ctx *StepContext) {
	if len(e.activeTerminals) == 0 {
		return
	}
	list := make([]*activeTerminal, 0, len(e.activeTerminals))
	for _, ts := range e.activeTerminals {
		list = append(list, ts)
	}
	slices.SortFunc(list, func(a, b *activeTerminal) int { return cmp.Compare(a.streamID, b.streamID) })
	for _, ts := range list {
		e.failTerminalOpenWithReason(ctx, ts, corev1.TerminalStateReason_TERMINAL_STATE_REASON_CLOSED, nil)
	}
}

func failTerminalHistoryRequest(ctx *StepContext, ts *activeTerminal, reqID string) {
	if ts == nil || ts.terminalID == "" || reqID == "" {
		return
	}
	ctx.DeliveredTermHistoryPages = append(ctx.DeliveredTermHistoryPages, DeliveredTermHistoryPage{
		TerminalID: ts.terminalID,
		Page: &v1.TerminalHistoryPage{
			RequestId: reqID,
			ErrorCode: v1.TerminalHistoryErrorCode_TERMINAL_HISTORY_ERROR_CODE_FAILED,
		},
	})
}

func appendConfirmDraftInput(ts *activeTerminal, data []byte) {
	if ts == nil || len(data) == 0 {
		return
	}
	if ts.sendPendingBytes+len(data) > TerminalMaxOutboundQueueBytes {
		return
	}
	if n := len(ts.sendQueue); n > 0 {
		last := ts.sendQueue[n-1]
		if last != nil && last.isInput && last.frameBytes == nil && last.inputOff == 0 && !last.inputEmpty &&
			(ts.inFlightSendOp == nil || ts.inFlightSendOp.termItem != last) {
			last.inputData = append(last.inputData, data...)
			ts.sendPendingBytes += len(data)
			return
		}
	}
	ts.sendPendingFrames++
	ts.sendPendingBytes += len(data)
	ts.sendQueue = append(ts.sendQueue, &pendingTermSend{
		purpose:   devicesec.TerminalInput,
		isInput:   true,
		inputData: bytes.Clone(data),
	})
}

func (e *Engine) handleTerminalInput(ctx *StepContext, act *corev1.TerminalInputAction) {
	if act == nil || act.StreamId == "" {
		return
	}
	ts := e.activeTerminals[act.StreamId]
	if ts == nil || ts.closed || e.secEngine == nil {
		return
	}
	if ts.needsConfirm {
		switch k := act.Kind.(type) {
		case *corev1.TerminalInputAction_Input:
			appendConfirmDraftInput(ts, k.Input)
			if !ts.confirmNotified {
				state := ts.confirmState
				reason := ts.confirmReason
				if state == corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_UNSPECIFIED {
					state = corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CONFIRM_INPUT
					reason = corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_FAIL_STOP
				}
				ts.confirmNotified = true
				e.emitTerminalStateChanged(ctx, &corev1.TerminalStateChangedEffect{
					OpId:     ts.opID,
					StreamId: ts.streamID,
					State:    state,
					Reason:   reason,
				})
			}
		case *corev1.TerminalInputAction_History:
			if k.History != nil {
				failTerminalHistoryRequest(ctx, ts, k.History.RequestId)
			}
		}
		return
	}
	switch k := act.Kind.(type) {
	case *corev1.TerminalInputAction_Input:
		data := k.Input
		if ts.sendPendingFrames >= TerminalMaxOutboundQueueFrames || ts.sendPendingBytes+len(data) > TerminalMaxOutboundQueueBytes {
			e.failTerminalOpenWithReason(ctx, ts, corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_BACKLOG, nil)
			return
		}
		ts.sendPendingFrames++
		ts.sendPendingBytes += len(data)
		ts.sendQueue = append(ts.sendQueue, &pendingTermSend{
			purpose:    devicesec.TerminalInput,
			isInput:    true,
			inputData:  bytes.Clone(data),
			inputEmpty: len(data) == 0,
		})
		e.pumpTerminalSendQueue(ctx, ts)
		return
	case *corev1.TerminalInputAction_Resize:
		if k.Resize == nil {
			return
		}
		frame := v1.TerminalFrame{
			Kind: &v1.TerminalFrame_Resize{
				Resize: &v1.TerminalResize{
					Cols: k.Resize.Cols,
					Rows: k.Resize.Rows,
					Fit:  k.Resize.Fit,
				},
			},
		}
		if proto.Size(&frame) > TerminalMaxOutboundFrameBytes {
			e.failTerminalOpenWithReason(ctx, ts, corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_BACKLOG, nil)
			return
		}
		// Coalesce pending resizes (latest-wins) outside the 64-action Input cap so
		// rapid window/keyboard resizes during backpressure never trigger false INPUT_BACKLOG.
		ts.pendingResize = mustMarshal(&frame)
		ts.waitingInputCache = false
		e.pumpTerminalSendQueue(ctx, ts)
		return
	case *corev1.TerminalInputAction_History:
		if k.History == nil {
			return
		}
		frame := v1.TerminalFrame{
			Kind: &v1.TerminalFrame_HistoryRequest{
				HistoryRequest: &v1.TerminalHistoryRequest{
					RequestId: k.History.RequestId,
					Cursor:    k.History.Cursor,
				},
			},
		}
		if proto.Size(&frame) > TerminalMaxOutboundFrameBytes {
			e.failTerminalOpenWithReason(ctx, ts, corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_BACKLOG, nil)
			return
		}
		// termhistory.Machine is strictly single-in-flight by RequestId; keep only the latest
		// pending history request outside the 64-action Input cap so retries during backpressure
		// never trigger false INPUT_BACKLOG.
		ts.pendingHistory = mustMarshal(&frame)
		ts.pendingHistoryReqID = k.History.RequestId
		ts.waitingInputCache = false
		e.pumpTerminalSendQueue(ctx, ts)
		return
	default:
		return
	}
}

func (e *Engine) resumeEntropyWaitingTerminals(ctx *StepContext) {
	if len(e.activeTerminals) == 0 {
		return
	}
	list := make([]*activeTerminal, 0, len(e.activeTerminals))
	for _, ts := range e.activeTerminals {
		if ts != nil && !ts.closed && ts.waitingEntropy {
			list = append(list, ts)
		}
	}
	slices.SortFunc(list, func(a, b *activeTerminal) int { return cmp.Compare(a.streamID, b.streamID) })
	for _, ts := range list {
		if !ts.closed && ts.waitingEntropy {
			ts.waitingEntropy = false
			e.pumpTerminalSendQueue(ctx, ts)
		}
	}
}

func (e *Engine) pumpTerminalSendQueue(ctx *StepContext, ts *activeTerminal) {
	if ts.sendPumping {
		return
	}
	ts.sendPumping = true
	defer func() { ts.sendPumping = false }()
	for !ts.closed && !ts.needsConfirm && !ts.sendInFlight && !ts.waitingEntropy && !ts.waitingInputCache &&
		(len(ts.sendQueue) > 0 || ts.pendingResize != nil || ts.pendingHistory != nil) {
		var (
			purpose      devicesec.Purpose
			isInput      bool
			controlKind  uint8
			historyReqID string
			frameBytes   []byte
			plainInput   []byte
			item         *pendingTermSend
			prevOff      int
			chunkBytes   int
			popItem      bool
			selected     bool
		)
		coord := e.ensureTransportCoord()
		if len(ts.sendQueue) > 0 {
			cand := ts.sendQueue[0]
			var fb []byte
			var pi []byte
			var po int
			var cb int
			var pop bool
			if cand.frameBytes != nil {
				fb = cand.frameBytes
				pop = true
			} else if cand.inputEmpty {
				fb = mustMarshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Input{Input: nil}})
				pop = true
			} else {
				po = cand.inputOff
				end := min(po+TerminalMaxOutboundInputChunkBytes, len(cand.inputData))
				chunk := cand.inputData[po:end]
				cb = len(chunk)
				pi = bytes.Clone(chunk)
				fb = mustMarshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Input{Input: chunk}})
				pop = end >= len(cand.inputData)
			}
			estCharge := len(fb) + terminalSealOverheadBoundBytes + 128
			if coord.TerminalInputCanAccept(e.nowMs, ts.streamID, cand.isInput, estCharge) {
				if pop {
					ts.sendQueue[0] = nil
					ts.sendQueue = ts.sendQueue[1:]
					if len(ts.sendQueue) == 0 {
						ts.sendQueue = nil
					}
				} else {
					cand.inputOff = po + cb
				}
				purpose = cand.purpose
				isInput = cand.isInput
				frameBytes = fb
				plainInput = pi
				item = cand
				prevOff = po
				chunkBytes = cb
				popItem = pop
				selected = true
			}
		}
		if !selected && ts.pendingResize != nil {
			estCharge := len(ts.pendingResize) + terminalSealOverheadBoundBytes + 128
			if coord.TerminalInputCanAccept(e.nowMs, ts.streamID, false, estCharge) {
				purpose = devicesec.TerminalResize
				isInput = false
				controlKind = termControlResize
				frameBytes = ts.pendingResize
				ts.pendingResize = nil
				selected = true
			}
		}
		if !selected && ts.pendingHistory != nil {
			estCharge := len(ts.pendingHistory) + terminalSealOverheadBoundBytes + 128
			if coord.TerminalInputCanAccept(e.nowMs, ts.streamID, false, estCharge) {
				purpose = devicesec.TerminalHistory
				isInput = false
				controlKind = termControlHistory
				historyReqID = ts.pendingHistoryReqID
				frameBytes = ts.pendingHistory
				ts.pendingHistory = nil
				ts.pendingHistoryReqID = ""
				selected = true
			}
		}
		if !selected {
			ts.waitingInputCache = true
			break
		}
		ts.nextOutSeq++
		seq := ts.nextOutSeq
		ts.sendInFlight = true
		deadline := uint64(max(int64(0), e.nowMs+CommandTTLMs))
		op := &pendingSecOp{
			kind:             secOpTerminalSeal,
			streamID:         ts.streamID,
			termSeq:          seq,
			termDeadlineMs:   deadline,
			termIsInput:      isInput,
			termFrameBytes:   frameBytes,
			termPlainInput:   plainInput,
			termControlKind:  controlKind,
			termHistoryReqID: historyReqID,
			termItem:         item,
			termPrevOff:      prevOff,
			termItemPopped:   popItem,
			termChunkBytes:   chunkBytes,
		}
		ts.inFlightSendOp = op
		tag := e.allocSecOp(op)
		effs := e.secEngine.SealEnvelopeTag(
			e.nowMs,
			purpose,
			ts.machineID,
			ts.sessionID,
			ts.streamID,
			seq,
			deadline,
			frameBytes,
			true,
			nil,
			tag,
		)
		e.emitRawEffects(ctx, effs)
	}
}

func requeuePendingTermSend(ts *activeTerminal, op *pendingSecOp) {
	if ts.nextOutSeq > 0 {
		ts.nextOutSeq--
	}
	switch op.termControlKind {
	case termControlResize:
		if ts.pendingResize == nil {
			ts.pendingResize = op.termFrameBytes
		}
		return
	case termControlHistory:
		if ts.pendingHistory == nil {
			ts.pendingHistory = op.termFrameBytes
			ts.pendingHistoryReqID = op.termHistoryReqID
		}
		return
	}
	if op.termItem == nil {
		return
	}
	op.termItem.inputOff = op.termPrevOff
	if op.termItemPopped {
		ts.sendQueue = append([]*pendingTermSend{op.termItem}, ts.sendQueue...)
	}
}

func (e *Engine) finishTerminalSeal(stepCtx *StepContext, op *pendingSecOp, sr security.SealResult) {
	ts := e.activeTerminals[op.streamID]
	if ts == nil {
		return
	}
	ts.sendInFlight = false
	if ts.inFlightSendOp == op {
		ts.inFlightSendOp = nil
	}
	if ts.closed {
		return
	}
	if ts.needsConfirm {
		if op.termControlKind == termControlHistory {
			failTerminalHistoryRequest(stepCtx, ts, op.termHistoryReqID)
			return
		}
		requeuePendingTermSend(ts, op)
		return
	}
	if sr.Err != nil {
		if errors.Is(sr.Err, security.ErrNeedEntropy) {
			e.maybeRequestEntropy(stepCtx)
			if !ts.entropyRetried && (op.termItem != nil || op.termControlKind != termControlNone) {
				// Re-queue this frame at the head, unwind its unused seq, and resume once OS entropy arrives.
				requeuePendingTermSend(ts, op)
				ts.waitingEntropy = true
				ts.entropyRetried = true
				return
			}
		}
		if op.termChunkBytes > 0 {
			ts.sendPendingBytes = max(0, ts.sendPendingBytes-op.termChunkBytes)
		}
		if op.termItemPopped && ts.sendPendingFrames > 0 {
			ts.sendPendingFrames--
		}
		e.failTerminalOpen(stepCtx, ts, sessionImageOpenErrorCode(sr.Err), nil)
		return
	}
	ts.entropyRetried = false
	sealedBytes := mustMarshal(sr.Envelope)
	sum := sha256.Sum256(op.termFrameBytes)
	coordEffs := e.ensureTransportCoord().TerminalDirectInput(
		e.nowMs, ts.streamID, op.termSeq, op.termIsInput, op.termDeadlineMs, sealedBytes, sum[:],
	)
	var blocked bool
	for _, eff := range coordEffs {
		if _, ok := eff.(transport.CoordTerminalInputBlocked); ok {
			blocked = true
			break
		}
	}
	if blocked {
		requeuePendingTermSend(ts, op)
		ts.waitingInputCache = true
		e.emitCoordEffects(stepCtx, coordEffs)
		return
	}
	if op.termIsInput && len(op.termPlainInput) > 0 && e.ensureTransportCoord().TerminalInputCacheHas(ts.streamID, op.termSeq) {
		if ts.cachedInputPlain == nil {
			ts.cachedInputPlain = make(map[uint64][]byte)
		}
		ts.cachedInputPlain[op.termSeq] = op.termPlainInput
	}
	e.pruneCachedTerminalInputs(ts)
	if op.termChunkBytes > 0 {
		ts.sendPendingBytes = max(0, ts.sendPendingBytes-op.termChunkBytes)
	}
	if op.termItemPopped && ts.sendPendingFrames > 0 {
		ts.sendPendingFrames--
	}
	e.emitCoordEffects(stepCtx, coordEffs)
	e.pumpTerminalSendQueue(stepCtx, ts)
}

func (e *Engine) handleTerminalInboundBytes(ctx *StepContext, ev *corev1.TerminalInboundBytesEvent) {
	if ev == nil || ev.StreamId == "" || e.secEngine == nil {
		return
	}
	ts := e.activeTerminals[ev.StreamId]
	if ts == nil || ts.closed {
		return
	}
	rawLen := len(ev.RawEnvelope)
	if rawLen > TerminalMaxInboundFrameBytes {
		e.failTerminalOpenWithReason(ctx, ts, corev1.TerminalStateReason_TERMINAL_STATE_REASON_OUTPUT_BACKLOG, nil)
		return
	}
	var env v1.Envelope
	if err := proto.Unmarshal(ev.RawEnvelope, &env); err != nil {
		e.failTerminalOpenWithReason(ctx, ts, corev1.TerminalStateReason_TERMINAL_STATE_REASON_INVALID, nil)
		return
	}
	e.handleTerminalInboundEnvelope(ctx, ts, &env, rawLen, false, 0)
}

func (e *Engine) handleTerminalInboundEnvelope(
	ctx *StepContext,
	ts *activeTerminal,
	env *v1.Envelope,
	rawLen int,
	fromDirect bool,
	pcID uint64,
) {
	if ts == nil || ts.closed || env == nil || e.secEngine == nil {
		return
	}
	if fromDirect && pcID != 0 && rawLen > 0 && e.transportCoord != nil {
		e.transportCoord.RecordDCRx(e.nowMs, pcID, 1, int64(rawLen))
	}
	if rawLen > TerminalMaxInboundFrameBytes {
		if !fromDirect {
			e.failTerminalOpenWithReason(ctx, ts, corev1.TerminalStateReason_TERMINAL_STATE_REASON_OUTPUT_BACKLOG, nil)
		}
		return
	}
	if ts.openPendingFrames >= TerminalMaxInboundQueueFrames || ts.openPendingBytes+rawLen > TerminalMaxInboundQueueBytes {
		e.failTerminalOpenWithReason(ctx, ts, corev1.TerminalStateReason_TERMINAL_STATE_REASON_OUTPUT_BACKLOG, nil)
		return
	}
	if devicesec.HasUnknownFields(env) {
		if !fromDirect {
			e.failTerminalOpenWithReason(ctx, ts, corev1.TerminalStateReason_TERMINAL_STATE_REASON_INVALID, nil)
		}
		return
	}
	ts.openPendingFrames++
	ts.openPendingBytes += rawLen
	ts.openQueue = append(ts.openQueue, &pendingTermOpen{
		env:        env,
		rawBytes:   rawLen,
		fromDirect: fromDirect,
		pcID:       pcID,
	})
	e.pumpTerminalOpenQueue(ctx, ts)
}

func (e *Engine) emitTerminalConsumedAck(ctx *StepContext, streamID string, frames, rawBytes int) {
	if frames <= 0 && rawBytes <= 0 {
		return
	}
	ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_TerminalDeliverOutput{
		TerminalDeliverOutput: &corev1.TerminalDeliverOutputEffect{
			StreamId:       streamID,
			ConsumedFrames: uint32(max(frames, 0)),
			ConsumedBytes:  uint32(max(rawBytes, 0)),
		},
	}}),
	)
}

func (e *Engine) pumpTerminalOpenQueue(ctx *StepContext, ts *activeTerminal) {
	if ts.openPumping {
		return
	}
	ts.openPumping = true
	defer func() { ts.openPumping = false }()
	for !ts.closed && !ts.openInFlight && len(ts.openQueue) > 0 {
		first := ts.openQueue[0]
		n := 1
		limit := min(len(ts.openQueue), maxTerminalOpenBatchFrames)
		for n < limit && ts.openQueue[n].fromDirect == first.fromDirect {
			n++
		}
		batch := make([]*pendingTermOpen, n)
		copy(batch, ts.openQueue[:n])
		clear(ts.openQueue[:n])
		ts.openQueue = ts.openQueue[n:]
		if len(ts.openQueue) == 0 {
			ts.openQueue = nil
		}
		openItems := make([]security.OpenItem, n)
		totalRawBytes := 0
		for i, item := range batch {
			totalRawBytes += item.rawBytes
			openItems[i] = security.OpenItem{
				Env:             item.env,
				ExpectedPurpose: devicesec.TerminalOutput,
				MachineID:       ts.machineID,
				SessionID:       ts.sessionID,
				RequestID:       ts.streamID,
				History:         false,
			}
		}
		ts.openInFlight = true
		tag := e.allocSecOp(&pendingSecOp{
			kind:          secOpTerminalOpen,
			streamID:      ts.streamID,
			fromDirect:    first.fromDirect,
			pcID:          first.pcID,
			termRawBytes:  totalRawBytes,
			termOpenBatch: batch,
		})
		effs := e.secEngine.OpenBatchTag(e.nowMs, openItems, tag)
		e.emitRawEffects(ctx, effs)
	}
}

func (e *Engine) finishTerminalOpen(stepCtx *StepContext, op *pendingSecOp, results []security.OpenResult) {
	ts := e.activeTerminals[op.streamID]
	if ts == nil {
		return
	}
	ts.openInFlight = false
	batch := op.termOpenBatch
	if len(batch) == 0 {
		batch = []*pendingTermOpen{{
			rawBytes:   op.termRawBytes,
			fromDirect: op.fromDirect,
			pcID:       op.pcID,
		}}
	}
	batchBytes := 0
	for _, item := range batch {
		if item != nil {
			batchBytes += item.rawBytes
		}
	}
	ts.openPendingFrames = max(0, ts.openPendingFrames-len(batch))
	ts.openPendingBytes = max(0, ts.openPendingBytes-batchBytes)
	if ts.closed {
		return
	}
	for i, item := range batch {
		if ts.closed {
			return
		}
		if item == nil {
			continue
		}
		if i >= len(results) || results[i].Err != nil {
			var err error
			if i < len(results) {
				err = results[i].Err
			}
			if !item.fromDirect {
				e.failTerminalOpen(stepCtx, ts, sessionImageOpenErrorCode(err), nil)
				return
			}
			continue
		}
		r := results[i]
		sum := sha256.Sum256(r.Plain)
		if !item.fromDirect {
			ts.pendingConsumedFrames++
			ts.pendingConsumedBytes += item.rawBytes
		}
		e.emitCoordEffects(stepCtx, e.ensureTransportCoord().TerminalDirectOutput(
			e.nowMs, ts.streamID, r.Header.Seq, sum[:], r.Plain, item.fromDirect, item.pcID,
		))
		if !ts.closed && (ts.pendingConsumedFrames > 0 || ts.pendingConsumedBytes > 0) {
			cf, cb := ts.pendingConsumedFrames, ts.pendingConsumedBytes
			ts.pendingConsumedFrames = 0
			ts.pendingConsumedBytes = 0
			e.emitTerminalConsumedAck(stepCtx, ts.streamID, cf, cb)
		}
	}
	e.pumpTerminalOpenQueue(stepCtx, ts)
}

func (e *Engine) handleTerminalConfirmRebuild(ctx *StepContext, act *corev1.TerminalConfirmRebuildAction) {
	if act == nil || act.StreamId == "" {
		return
	}
	e.emitCoordEffects(ctx, e.ensureTransportCoord().TerminalDirectConfirmRebuild(e.nowMs, act.StreamId))
}

func (e *Engine) handleTerminalCoordDeliver(ctx *StepContext, eff transport.CoordTerminalDeliver) bool {
	ts := e.activeTerminals[eff.StreamID]
	if ts == nil {
		return false
	}
	if ts.closed {
		return true
	}
	var frames []*corev1.TerminalDeliveredFrame
	for _, raw := range eff.Payloads {
		var tf v1.TerminalFrame
		if err := proto.Unmarshal(raw, &tf); err != nil {
			continue
		}
		switch k := tf.Kind.(type) {
		case *v1.TerminalFrame_Output:
			frames = append(frames, &corev1.TerminalDeliveredFrame{
				Kind: &corev1.TerminalDeliveredFrame_Output{Output: k.Output},
			})
		case *v1.TerminalFrame_Snapshot:
			if k.Snapshot != nil {
				frames = append(frames, &corev1.TerminalDeliveredFrame{
					Kind: &corev1.TerminalDeliveredFrame_Snapshot{
						Snapshot: &corev1.TerminalSnapshotFrame{
							Cols: k.Snapshot.Cols,
							Rows: k.Snapshot.Rows,
							Data: k.Snapshot.Data,
						},
					},
				})
			}
		case *v1.TerminalFrame_Closed:
			frames = append(frames, &corev1.TerminalDeliveredFrame{
				Kind: &corev1.TerminalDeliveredFrame_Closed{Closed: k.Closed},
			})
		case *v1.TerminalFrame_HistoryPage:
			if k.HistoryPage != nil && ts.terminalID != "" {
				ctx.DeliveredTermHistoryPages = append(ctx.DeliveredTermHistoryPages, DeliveredTermHistoryPage{
					TerminalID: ts.terminalID,
					Page:       k.HistoryPage,
				})
			}
		}
	}
	if len(frames) > 0 {
		cf, cb := ts.pendingConsumedFrames, ts.pendingConsumedBytes
		ts.pendingConsumedFrames = 0
		ts.pendingConsumedBytes = 0
		// Hot path: emit directly without setting any DirtyFlags (zero RenderEffect / zero VM recompute).
		ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_TerminalDeliverOutput{
			TerminalDeliverOutput: &corev1.TerminalDeliverOutputEffect{
				StreamId:       eff.StreamID,
				Frames:         frames,
				ConsumedFrames: uint32(max(cf, 0)),
				ConsumedBytes:  uint32(max(cb, 0)),
			},
		}}),
		)
	}
	return true
}

func (e *Engine) handleTerminalCoordAttachRelay(ctx *StepContext, eff transport.CoordTerminalAttachRelay) bool {
	ts := e.activeTerminals[eff.StreamID]
	if ts == nil {
		return false
	}
	if ts.closed || e.demoMode {
		return true
	}
	if e.needsTerminalAuthRefresh() {
		if e.secEngine != nil && e.running && !e.removed {
			forceLogin := e.cachedToken != ""
			if forceLogin {
				e.cachedToken = ""
				e.tokenExpiresMs = 0
			}
			tag := e.allocSecOp(&pendingSecOp{
				kind:          secOpTerminalAttachAuth,
				streamID:      eff.StreamID,
				machineID:     eff.MachineID,
				termAttachLeg: bytes.Clone(eff.LegID),
			})
			effs := e.secEngine.EnsureAuthTokenTag(e.nowMs, forceLogin, relayRpcDefaultTimeoutMs, tag)
			e.emitSecurityEffects(ctx, effs)
			e.maybeRequestEntropy(ctx)
			return true
		}
		e.emitCoordEffects(ctx, e.ensureTransportCoord().TerminalDirectLeg(
			e.nowMs, ts.streamID, eff.LegID, false, false, 0,
		))
		return true
	}
	e.emitTerminalAttachSocket(ctx, ts, eff.LegID, eff.MachineID, e.cachedToken)
	return true
}

func (e *Engine) finishTerminalAttachAuth(ctx *StepContext, op *pendingSecOp, res security.AuthTokenResult) {
	ts := e.activeTerminals[op.streamID]
	if ts == nil || ts.closed {
		return
	}
	if e.exitingAccount || res.Error != "" || res.Token == "" {
		if res.Error != "" {
			ts.lastSocketErr = res.Error
		}
		if !e.exitingAccount {
			e.emitCoordEffects(ctx, e.ensureTransportCoord().TerminalDirectLeg(
				e.nowMs, ts.streamID, op.termAttachLeg, false, false, 0,
			))
		}
		return
	}
	e.cachedToken = res.Token
	e.tokenExpiresMs = res.ExpiresMs
	e.emitTerminalAttachSocket(ctx, ts, op.termAttachLeg, op.machineID, res.Token)
}

func (e *Engine) emitTerminalAttachSocket(ctx *StepContext, ts *activeTerminal, legID []byte, machineID, token string) {
	if ts.legTokens == nil {
		ts.legTokens = make(map[string]string)
	}
	if ts.requestedLegs == nil {
		ts.requestedLegs = make(map[string]bool)
	}
	ts.legTokens[string(legID)] = token
	ts.requestedLegs[string(legID)] = true
	helloBytes := mustMarshal((&v1.TermHello{
		Token:     token,
		StreamId:  string(legID),
		MachineId: machineID,
	}))
	ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_TerminalOpenSocket{
		TerminalOpenSocket: &corev1.TerminalOpenSocketEffect{
			OpId:                 ts.opID,
			StreamId:             ts.streamID,
			LegId:                bytes.Clone(legID),
			HelloBytes:           helloBytes,
			IsInitial:            false,
			MaxInboundFrames:     TerminalMaxInboundQueueFrames,
			MaxInboundBytes:      TerminalMaxInboundQueueBytes,
			MaxInboundFrameBytes: TerminalMaxInboundFrameBytes,
		},
	}}),
	)
}

func (e *Engine) handleTerminalCoordState(ctx *StepContext, eff transport.CoordTerminalState) bool {
	ts := e.activeTerminals[eff.StreamID]
	if ts == nil {
		return false
	}
	if ts.closed {
		return true
	}
	if eff.NeedsConfirmation {
		e.pruneCachedTerminalInputs(ts)
		ts.reconnecting = false
		if ts.pendingHistory != nil {
			reqID := ts.pendingHistoryReqID
			ts.pendingHistory = nil
			ts.pendingHistoryReqID = ""
			failTerminalHistoryRequest(ctx, ts, reqID)
		}
		if ts.inFlightSendOp != nil && ts.inFlightSendOp.termControlKind == termControlHistory && ts.inFlightSendOp.termHistoryReqID != "" {
			reqID := ts.inFlightSendOp.termHistoryReqID
			ts.inFlightSendOp.termHistoryReqID = ""
			failTerminalHistoryRequest(ctx, ts, reqID)
		}
		wasNotified := ts.confirmNotified
		prevState := ts.confirmState
		prevReason := ts.confirmReason
		ts.needsConfirm = true
		nextState := corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CONFIRM_INPUT
		nextReason := corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_FAIL_STOP
		if eff.State == transport.TermStateInstanceChange {
			nextState = corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CONFIRM_RESTART
			nextReason = corev1.TerminalStateReason_TERMINAL_STATE_REASON_INSTANCE_CHANGED
		}
		ts.confirmState = nextState
		ts.confirmReason = nextReason
		if !wasNotified || prevState != nextState || prevReason != nextReason {
			ts.confirmNotified = true
			e.emitTerminalStateChanged(ctx, &corev1.TerminalStateChangedEffect{
				OpId:     ts.opID,
				StreamId: eff.StreamID,
				State:    nextState,
				Reason:   nextReason,
			})
		}
		return true
	}
	if eff.State == transport.TermStateReconnecting {
		if ts.openConfirmed && !ts.reconnecting {
			ts.reconnecting = true
			e.emitTerminalStateChanged(ctx, &corev1.TerminalStateChangedEffect{
				OpId:     ts.opID,
				StreamId: eff.StreamID,
				State:    corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_RECOVERING,
				Reason:   corev1.TerminalStateReason_TERMINAL_STATE_REASON_RECOVERING,
			})
		}
		return true
	}
	if eff.State == transport.TermStateLive {
		ts.lastSocketErr = ""
		ts.lastSocketTransportErr = false
		if ts.reconnecting {
			ts.reconnecting = false
			e.emitTerminalStateChanged(ctx, &corev1.TerminalStateChangedEffect{
				OpId:     ts.opID,
				StreamId: eff.StreamID,
				State:    corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_RECONCILED,
				Reason:   corev1.TerminalStateReason_TERMINAL_STATE_REASON_RECONCILED,
			})
		}
		return true
	}
	if eff.State == transport.TermStateClosed && eff.Reason == "rebuild_confirmed" {
		drafts := collectUnsentInputDrafts(ts, eff.UnsentSeqs)
		e.cleanupClosedTerminal(ctx, ts, false)
		e.emitTerminalStateChanged(ctx, &corev1.TerminalStateChangedEffect{
			OpId:              ts.opID,
			StreamId:          eff.StreamID,
			State:             corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_REBUILD,
			Reason:            corev1.TerminalStateReason_TERMINAL_STATE_REASON_REBUILD_CONFIRMED,
			UnsentInputDrafts: drafts,
		})
		return true
	}
	if eff.State == transport.TermStateClosed {
		drafts := collectUnsentInputDrafts(ts, nil)
		e.cleanupClosedTerminal(ctx, ts, false)
		reason := TerminalReasonFromCode(eff.Reason)
		var reasonText *corev1.Text
		if eff.Reason != "conflict" && eff.Reason != "replay_overflow" && eff.Reason != "input_backlog" && eff.Reason != "input_cache_full" && eff.Reason != "backlog" {
			if ts.lastSocketErr != "" {
				reason = corev1.TerminalStateReason_TERMINAL_STATE_REASON_SOCKET_ERROR
				reasonText = &corev1.Text{Literal: ts.lastSocketErr}
			} else if ts.lastSocketTransportErr {
				reason = corev1.TerminalStateReason_TERMINAL_STATE_REASON_SOCKET_ERROR
			}
		}
		e.emitTerminalStateChanged(ctx, &corev1.TerminalStateChangedEffect{
			OpId:              ts.opID,
			StreamId:          eff.StreamID,
			State:             corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED,
			Reason:            reason,
			ReasonText:        reasonText,
			OpenSettled:       !ts.openConfirmed,
			OpenOk:            false,
			OpenError:         reasonText,
			UnsentInputDrafts: drafts,
		})
		return true
	}
	return true
}

func (e *Engine) emitTerminalStateChanged(ctx *StepContext, st *corev1.TerminalStateChangedEffect) {
	ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_TerminalStateChanged{
		TerminalStateChanged: st,
	}}),
	)
}
