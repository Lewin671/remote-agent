package app

import (
	"slices"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/termhistory"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

const (
	termUIResizedPrefix = "term-ui:resized:"
	termUIResizedMs     = 10_000
	termUIReopenPrefix  = "term-ui:reopen:"
	termUIStablePrefix  = "term-ui:stable:"
	termUIStableMs      = 5_000
	termUISeedPrefix    = "term-ui:seed:"
	termUISeedTimeoutMs = 15_000
	termUIOpenPrefix    = "term-ui:open:"
	termUIOpenTimeoutMs = 15_000
)

// Backoff base delays for automatic terminal reopen while the machine is reachable
// and the session is running: 1s -> 2s -> 5s -> 10s (with ±25% deterministic jitter
// and a 5s LIVE stability window before resetting attempts) before giving up into FAILED.
var termUIReopenDelaysMs = [...]int64{1_000, 2_000, 5_000, 10_000}

type terminalCloseClass uint8

const (
	closeClassRetryable terminalCloseClass = iota
	closeClassEnded
	closeClassNonRetryable
)

func (m *Model) ensureTermHistory(terminalID string) *termhistory.Machine {
	if m.termHistories == nil {
		m.termHistories = map[string]*termhistory.Machine{}
	}
	if m.termHistories[terminalID] == nil {
		m.termHistories[terminalID] = &termhistory.Machine{}
	}
	return m.termHistories[terminalID]
}

func (c *Core) handleTerminalHistoryEvent(ctx *sync.StepContext, ev *corev1.TerminalHistoryEvent) []*corev1.Effect {
	if ev == nil || ev.TerminalId == "" {
		return nil
	}
	tid := ev.TerminalId
	h := c.m.termHistories[tid]
	if ev.Kind == corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_OPEN {
		h = c.m.ensureTermHistory(tid)
	}
	if h == nil {
		return nil
	}
	nextID := func() string { return c.m.sync.NextID(ctx) }
	var tr termhistory.Transition
	switch ev.Kind {
	case corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_DISPOSED:
		tr = h.Close()
		if !h.HasUI {
			delete(c.m.termHistories, tid)
		}
	case corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_OPEN:
		tr = h.Open(nextID)
	case corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_LOAD_EARLIER:
		tr = h.LoadEarlier(nextID)
	case corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_RETRY:
		tr = h.Retry(nextID)
	case corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_CLOSE:
		tr = h.Close()
	case corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_DISCONNECTED:
		tr = h.Disconnected()
	case corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_PAGE_RECEIVED:
		var page v1.TerminalHistoryPage
		if len(ev.RawPage) > 0 && proto.Unmarshal(ev.RawPage, &page) == nil {
			tr = h.ReceivePage(&page)
		} else {
			tr = h.ReceivePage(nil)
		}
	default:
		return nil
	}
	return c.applyTermHistoryTransition(ctx, tid, h, tr)
}

func (c *Core) handleTerminalHistoryTimeout(ctx *sync.StepContext, terminalID string) []*corev1.Effect {
	if h := c.m.termHistories[terminalID]; h != nil {
		return c.applyTermHistoryTransition(ctx, terminalID, h, h.Timeout())
	}
	return nil
}

func (c *Core) applyTermHistoryTransition(ctx *sync.StepContext, tid string, h *termhistory.Machine, tr termhistory.Transition) []*corev1.Effect {
	if !tr.Changed {
		return nil
	}
	if tr.CancelTimer {
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_TERMINAL_HISTORY_TIMEOUT, tid)
	}
	if tr.StartTimer {
		c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_TERMINAL_HISTORY_TIMEOUT, tid, termhistory.TimeoutMs)
	}
	effects := make([]*corev1.Effect, 0, 2)
	if tr.SendRequest {
		effects = append(effects, transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_TerminalHistorySendRequest{
			TerminalHistorySendRequest: &corev1.TerminalHistorySendRequestEffect{TerminalId: tid, RequestId: tr.RequestID, Cursor: tr.Cursor},
		}}))
	}
	return append(effects, c.buildTermHistoryEffect(tid, h, tr.ResetPages, tr.AddedPage))
}

func resetTerminalUIState(h *termhistory.Machine) {
	h.HasUI = false
	h.SessionID = ""
	h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING
	h.FrameReceived = false
	h.Fitted = false
	h.FitConfirmed = false
	h.ResizedElsewhere = false
	h.DetailsOpen = false
	h.ConfirmRestart = false
	h.ReleasingFit = false
	h.Cols = 0
	h.Rows = 0
	h.FitLastC = 0
	h.FitLastR = 0
	h.FitReqC = 0
	h.FitReqR = 0
	h.CloseReason = corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNSPECIFIED
	h.ReasonKey = ""
	h.ReasonLit = ""
	h.DraftText = ""
	h.DraftBytes = 0
	h.ReopenAttempts = 0
	h.ReopenTimerActive = false
	h.StableTimerActive = false
	h.SeedTimerActive = false
	h.OpenTimerActive = false
	h.ReopenRecovery.Ready()
	h.NeedOpenOnReady = false
	h.RetryableFailure = false
	h.LastReachValid = false
	h.LastReachReady = false
	h.LastReachWaiting = false
	h.LastReachExited = false
	h.LastReachSeedPending = false
	h.LastReachMachineOffline = false
}

func jitteredBackoffMs(baseMs int64, unit float64) int64 {
	if unit < 0 {
		unit = 0
	} else if unit >= 1 {
		unit = 0.999999
	}
	delay := int64(float64(baseMs) * (0.75 + 0.5*unit))
	if delay < 1 {
		return 1
	}
	return delay
}

func connectingPhaseFor(h *termhistory.Machine) corev1.TerminalUiPhase {
	if h.FrameReceived {
		return corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING
	}
	return corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING
}

func emitTerminalReopenEffect(tid string) *corev1.Effect {
	return transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_TerminalReopen{
		TerminalReopen: &corev1.TerminalReopenEffect{TerminalId: tid},
	}})
}

func (c *Core) cancelTermUIReopen(ctx *sync.StepContext, tid string, h *termhistory.Machine) {
	if h != nil && h.ReopenTimerActive {
		h.ReopenTimerActive = false
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUIReopenPrefix+tid)
	}
}

func (c *Core) scheduleTermUIReopen(ctx *sync.StepContext, tid string, h *termhistory.Machine, delayMs int64) {
	if delayMs < 1 {
		delayMs = 1
	}
	h.ReopenTimerActive = true
	c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUIReopenPrefix+tid, delayMs)
}

func (c *Core) cancelTermUIStable(ctx *sync.StepContext, tid string, h *termhistory.Machine) {
	if h != nil && h.StableTimerActive {
		h.StableTimerActive = false
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUIStablePrefix+tid)
	}
}

func (c *Core) scheduleTermUIStable(ctx *sync.StepContext, tid string, h *termhistory.Machine) {
	if h == nil || h.StableTimerActive {
		return
	}
	h.StableTimerActive = true
	c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUIStablePrefix+tid, termUIStableMs)
}

func (c *Core) cancelTermUISeed(ctx *sync.StepContext, tid string, h *termhistory.Machine) {
	if h != nil && h.SeedTimerActive {
		h.SeedTimerActive = false
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUISeedPrefix+tid)
	}
}

func (c *Core) ensureTermUISeedTimer(ctx *sync.StepContext, tid string, h *termhistory.Machine) {
	if h == nil || h.SeedTimerActive {
		return
	}
	h.SeedTimerActive = true
	c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUISeedPrefix+tid, termUISeedTimeoutMs)
}

func (c *Core) cancelTermUIOpen(ctx *sync.StepContext, tid string, h *termhistory.Machine) {
	if h != nil && h.OpenTimerActive {
		h.OpenTimerActive = false
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUIOpenPrefix+tid)
	}
}

func (c *Core) scheduleTermUIOpen(ctx *sync.StepContext, tid string, h *termhistory.Machine) {
	if h == nil {
		return
	}
	h.OpenTimerActive = true
	c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUIOpenPrefix+tid, termUIOpenTimeoutMs)
}

func (c *Core) scheduleRetryableBackoffOrFail(ctx *sync.StepContext, tid string, h *termhistory.Machine) {
	c.cancelTermUISeed(ctx, tid, h)
	c.cancelTermUIOpen(ctx, tid, h)
	if h.ReopenAttempts < len(termUIReopenDelaysMs) {
		baseDelay := termUIReopenDelaysMs[h.ReopenAttempts]
		delay := jitteredBackoffMs(baseDelay, c.m.sync.TakeUnitFloat())
		if bd := h.ReopenRecovery.DelayMs(c.m.sync.MonoMs(), c.m.sync.TerminalReopenBudget()); bd > delay {
			delay = bd
		}
		h.ReopenAttempts++
		h.NeedOpenOnReady = false
		h.UIPhase = connectingPhaseFor(h)
		c.scheduleTermUIReopen(ctx, tid, h, delay)
		return
	}
	c.cancelTermUIReopen(ctx, tid, h)
	h.NeedOpenOnReady = false
	h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED
}

func (c *Core) tryEmitTerminalReopen(ctx *sync.StepContext, tid string, h *termhistory.Machine, out *[]*corev1.Effect) {
	now := c.m.sync.MonoMs()
	budget := c.m.sync.TerminalReopenBudget()
	if h.ReopenRecovery.Take(now, budget) {
		c.scheduleTermUIOpen(ctx, tid, h)
		*out = append(*out, emitTerminalReopenEffect(tid))
		return
	}
	c.cancelTermUIOpen(ctx, tid, h)
	delay := max(int64(1), h.ReopenRecovery.DelayMs(now, budget))
	delay += int64(c.m.sync.TakeUnitFloat() * 150)
	c.scheduleTermUIReopen(ctx, tid, h, delay)
}

func classifyTerminalClose(
	reach sync.TerminalReachability,
	closeReason corev1.TerminalStateReason,
	reason string,
	reasonIsKey bool,
) terminalCloseClass {
	if reach.Exited || closeReason == corev1.TerminalStateReason_TERMINAL_STATE_REASON_SESSION_EXITED {
		return closeClassEnded
	}
	if !reasonIsKey && reason != "" {
		lower := strings.ToLower(strings.TrimSpace(reason))
		if lower == "the session ended" || strings.Contains(lower, "session has exited") {
			return closeClassEnded
		}
	}
	// While the session's initial SessionSeed has not arrived yet, an early NOT_FOUND
	// must wait for SessionSeed (bounded by termUISeedTimeoutMs) rather than failing immediately.
	if reach.SeedPending &&
		(closeReason == corev1.TerminalStateReason_TERMINAL_STATE_REASON_NOT_FOUND ||
			(reasonIsKey && reason == text.KeyCommonCannotFindThisSession)) {
		return closeClassRetryable
	}
	switch closeReason {
	case corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNAUTHENTICATED,
		corev1.TerminalStateReason_TERMINAL_STATE_REASON_LEASE_EXPIRED,
		corev1.TerminalStateReason_TERMINAL_STATE_REASON_INVALID,
		corev1.TerminalStateReason_TERMINAL_STATE_REASON_NOT_FOUND,
		corev1.TerminalStateReason_TERMINAL_STATE_REASON_CANCELED,
		corev1.TerminalStateReason_TERMINAL_STATE_REASON_CONFLICT,
		corev1.TerminalStateReason_TERMINAL_STATE_REASON_PROTOCOL_MISMATCH,
		corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_BACKLOG,
		corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_FAIL_STOP,
		corev1.TerminalStateReason_TERMINAL_STATE_REASON_INSTANCE_CHANGED:
		return closeClassNonRetryable
	}
	if reasonIsKey {
		switch reason {
		case text.KeyErrorsTerminalInputBacklogReconnect,
			text.KeyErrorsTerminalConnectionCanceled,
			text.KeyErrorsRemoteControlExpiredSavingChangesSessionControlAndNew,
			text.KeyErrorsInvalidCiphertextSignatureKeyOrContentVerificationFailed,
			text.KeyErrorsTheServerDoesNotRecognizeThisDeviceItMay,
			text.KeyErrorsTerminalFramesAreOutOfOrder,
			text.KeyCommonCannotFindThisSession,
			text.KeyTerminalProtocolMismatch:
			return closeClassNonRetryable
		}
	}
	return closeClassRetryable
}

func (c *Core) handleTermUIReopenTimer(ctx *sync.StepContext, tid string) []*corev1.Effect {
	h := c.m.termHistories[tid]
	if h == nil || !h.HasUI || !h.ReopenTimerActive {
		return nil
	}
	h.ReopenTimerActive = false
	if h.UIPhase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING &&
		h.UIPhase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING {
		return nil
	}
	reach := c.m.sync.TerminalReach(h.SessionID)
	if reach.Exited {
		c.cancelTermUISeed(ctx, tid, h)
		c.cancelTermUIOpen(ctx, tid, h)
		h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED
		h.NeedOpenOnReady = false
		return []*corev1.Effect{c.buildTermHistoryEffect(tid, h, false, nil)}
	}
	if !reach.Ready && !reach.Waiting {
		c.cancelTermUISeed(ctx, tid, h)
		c.cancelTermUIOpen(ctx, tid, h)
		h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE
		h.NeedOpenOnReady = true
		return []*corev1.Effect{c.buildTermHistoryEffect(tid, h, false, nil)}
	}
	if reach.Waiting || reach.SeedPending {
		c.cancelTermUIOpen(ctx, tid, h)
		h.NeedOpenOnReady = true
		if reach.Ready && reach.SeedPending {
			c.ensureTermUISeedTimer(ctx, tid, h)
		} else {
			c.cancelTermUISeed(ctx, tid, h)
		}
		return []*corev1.Effect{c.buildTermHistoryEffect(tid, h, false, nil)}
	}
	var out []*corev1.Effect
	c.tryEmitTerminalReopen(ctx, tid, h, &out)
	return out
}

func (c *Core) handleTermUIStableTimer(tid string) []*corev1.Effect {
	h := c.m.termHistories[tid]
	if h == nil || !h.HasUI || !h.StableTimerActive {
		return nil
	}
	h.StableTimerActive = false
	if h.UIPhase == corev1.TerminalUiPhase_TERMINAL_UI_PHASE_LIVE {
		h.ReopenAttempts = 0
		h.ReopenRecovery.Ready()
	}
	return nil
}

func (c *Core) handleTermUISeedTimer(ctx *sync.StepContext, tid string) []*corev1.Effect {
	h := c.m.termHistories[tid]
	if h == nil || !h.HasUI || !h.SeedTimerActive {
		return nil
	}
	h.SeedTimerActive = false
	if h.UIPhase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING &&
		h.UIPhase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING {
		return nil
	}
	reach := c.m.sync.TerminalReach(h.SessionID)
	if reach.Exited {
		c.cancelTermUIReopen(ctx, tid, h)
		c.cancelTermUIOpen(ctx, tid, h)
		h.NeedOpenOnReady = false
		h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED
		return []*corev1.Effect{c.buildTermHistoryEffect(tid, h, false, nil)}
	}
	if !reach.Ready {
		c.cancelTermUIReopen(ctx, tid, h)
		c.cancelTermUIOpen(ctx, tid, h)
		h.NeedOpenOnReady = true
		if !reach.Waiting {
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE
		}
		return []*corev1.Effect{c.buildTermHistoryEffect(tid, h, false, nil)}
	}
	if !reach.SeedPending {
		return nil
	}
	c.cancelTermUIReopen(ctx, tid, h)
	c.cancelTermUIOpen(ctx, tid, h)
	h.NeedOpenOnReady = false
	h.RetryableFailure = false
	h.CloseReason = corev1.TerminalStateReason_TERMINAL_STATE_REASON_NOT_FOUND
	h.ReasonKey = text.KeyCommonCannotFindThisSession
	h.ReasonLit = ""
	h.DetailsOpen = false
	h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED
	return []*corev1.Effect{c.buildTermHistoryEffect(tid, h, false, nil)}
}

func (c *Core) handleTermUIOpenTimer(ctx *sync.StepContext, tid string) []*corev1.Effect {
	h := c.m.termHistories[tid]
	if h == nil || !h.HasUI || !h.OpenTimerActive {
		return nil
	}
	h.OpenTimerActive = false
	if h.UIPhase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING &&
		h.UIPhase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING {
		return nil
	}
	reach := c.m.sync.TerminalReach(h.SessionID)
	switch {
	case reach.Exited:
		c.cancelTermUIReopen(ctx, tid, h)
		c.cancelTermUISeed(ctx, tid, h)
		h.NeedOpenOnReady = false
		h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED
	case !reach.Ready && !reach.Waiting:
		c.cancelTermUIReopen(ctx, tid, h)
		c.cancelTermUISeed(ctx, tid, h)
		h.NeedOpenOnReady = true
		h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE
	case reach.Waiting || reach.SeedPending:
		c.cancelTermUIReopen(ctx, tid, h)
		h.NeedOpenOnReady = true
		if reach.Ready && reach.SeedPending {
			c.ensureTermUISeedTimer(ctx, tid, h)
		} else {
			c.cancelTermUISeed(ctx, tid, h)
		}
	default:
		h.RetryableFailure = true
		h.CloseReason = corev1.TerminalStateReason_TERMINAL_STATE_REASON_TIMEOUT
		h.ReasonKey = text.KeyErrorsConnectionTimedOut
		h.ReasonLit = ""
		h.DetailsOpen = false
		c.scheduleRetryableBackoffOrFail(ctx, tid, h)
	}
	return []*corev1.Effect{c.buildTermHistoryEffect(tid, h, false, nil)}
}

func (c *Core) handleTerminalStreamUI(ctx *sync.StepContext, ev *corev1.TerminalStreamEvent) []*corev1.Effect {
	if ev == nil || ev.TerminalId == "" {
		return nil
	}
	tid := ev.TerminalId
	if ev.Kind == corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_DISPOSED {
		if h := c.m.termHistories[tid]; h != nil {
			c.cancelTermUIReopen(ctx, tid, h)
			c.cancelTermUIStable(ctx, tid, h)
			c.cancelTermUISeed(ctx, tid, h)
			c.cancelTermUIOpen(ctx, tid, h)
			resetTerminalUIState(h)
			if h.Phase == corev1.TerminalHistoryPhase_TERMINAL_HISTORY_PHASE_IDLE {
				delete(c.m.termHistories, tid)
			}
		}
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUIResizedPrefix+tid)
		return nil
	}
	h := c.m.termHistories[tid]
	if ev.Kind == corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_UNSPECIFIED &&
		ev.UiOp == corev1.TerminalUiOp_TERMINAL_UI_OP_ATTACH {
		h = c.m.ensureTermHistory(tid)
		c.cancelTermUIReopen(ctx, tid, h)
		c.cancelTermUIStable(ctx, tid, h)
		c.cancelTermUISeed(ctx, tid, h)
		c.cancelTermUIOpen(ctx, tid, h)
		if h.ResizedElsewhere {
			c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUIResizedPrefix+tid)
		}
		resetTerminalUIState(h)
		h.HasUI = true
		h.SessionID = ev.SessionId
		reach := c.m.sync.TerminalReach(h.SessionID)
		var reopenEffects []*corev1.Effect
		switch {
		case reach.Exited:
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED
		case !c.m.sync.Foreground():
			// Attached while backgrounded: pause without spending budget or opening
			// until foreground resume arrives.
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_PAUSED
		case !reach.Ready && !reach.Waiting:
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE
			h.NeedOpenOnReady = true
		case reach.Waiting || reach.SeedPending:
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING
			h.NeedOpenOnReady = true
			if reach.Ready && reach.SeedPending {
				c.ensureTermUISeedTimer(ctx, tid, h)
			}
		default:
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING
			c.tryEmitTerminalReopen(ctx, tid, h, &reopenEffects)
		}
		out := make([]*corev1.Effect, 0, 1+len(reopenEffects))
		out = append(out, c.buildTermHistoryEffect(tid, h, false, nil))
		out = append(out, reopenEffects...)
		return out
	}
	if h == nil || !h.HasUI {
		return nil
	}

	cancelResized := false
	var extraEffects []*corev1.Effect
	switch ev.Kind {
	case corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_MANUAL_RECONNECT:
		c.cancelTermUIReopen(ctx, tid, h)
		c.cancelTermUIStable(ctx, tid, h)
		c.cancelTermUISeed(ctx, tid, h)
		c.cancelTermUIOpen(ctx, tid, h)
		h.DraftText = ""
		h.DraftBytes = 0
		h.DetailsOpen = false
		h.CloseReason = corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNSPECIFIED
		h.ReasonKey = ""
		h.ReasonLit = ""
		h.ReopenAttempts = 0
		h.ReopenRecovery.Ready()
		h.RetryableFailure = false
		h.NeedOpenOnReady = false
		reach := c.m.sync.TerminalReach(h.SessionID)
		switch {
		case reach.Exited:
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED
		case !reach.Ready && !reach.Waiting:
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE
			h.NeedOpenOnReady = true
		case reach.Waiting || reach.SeedPending:
			h.UIPhase = connectingPhaseFor(h)
			h.NeedOpenOnReady = true
			if reach.Ready && reach.SeedPending {
				c.ensureTermUISeedTimer(ctx, tid, h)
			}
		default:
			h.UIPhase = connectingPhaseFor(h)
			c.scheduleTermUIOpen(ctx, tid, h)
			extraEffects = append(extraEffects, emitTerminalReopenEffect(tid))
		}
	case corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE:
		c.cancelTermUIReopen(ctx, tid, h)
		c.cancelTermUISeed(ctx, tid, h)
		c.cancelTermUIOpen(ctx, tid, h)
		h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_LIVE
		h.FrameReceived = true
		if h.ReopenAttempts > 0 {
			c.scheduleTermUIStable(ctx, tid, h)
		} else {
			c.cancelTermUIStable(ctx, tid, h)
		}
		h.NeedOpenOnReady = false
		h.RetryableFailure = false
		h.CloseReason = corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNSPECIFIED
		h.ReasonKey = ""
		h.ReasonLit = ""
		h.ConfirmRestart = false
		h.DetailsOpen = false
	case corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED:
		if ev.FrameReceived {
			h.FrameReceived = true
		}
		c.cancelTermUIStable(ctx, tid, h)
		c.cancelTermUIOpen(ctx, tid, h)
		// Ignore duplicate close callbacks while a backoff timer is already active.
		if h.ReopenTimerActive {
			return nil
		}
		if h.UIPhase == corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED ||
			h.UIPhase == corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED {
			if ev.Reason != "" && h.ReasonKey == "" && h.ReasonLit == "" {
				if ev.ReasonIsKey {
					h.ReasonKey = ev.Reason
				} else {
					h.ReasonLit = ev.Reason
				}
			}
			if ev.CloseReason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNSPECIFIED &&
				h.CloseReason == corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNSPECIFIED {
				h.CloseReason = ev.CloseReason
			}
			return []*corev1.Effect{c.buildTermHistoryEffect(tid, h, false, nil)}
		}
		h.CloseReason = ev.CloseReason
		if ev.Reason != "" {
			if ev.ReasonIsKey {
				h.ReasonKey = ev.Reason
				h.ReasonLit = ""
			} else {
				h.ReasonKey = ""
				h.ReasonLit = ev.Reason
			}
		}
		h.DetailsOpen = false
		reach := c.m.sync.TerminalReach(h.SessionID)
		switch classifyTerminalClose(reach, ev.CloseReason, ev.Reason, ev.ReasonIsKey) {
		case closeClassEnded:
			c.cancelTermUIReopen(ctx, tid, h)
			c.cancelTermUISeed(ctx, tid, h)
			h.NeedOpenOnReady = false
			h.RetryableFailure = false
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED
		case closeClassNonRetryable:
			c.cancelTermUIReopen(ctx, tid, h)
			c.cancelTermUISeed(ctx, tid, h)
			h.NeedOpenOnReady = false
			h.RetryableFailure = false
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED
		default:
			h.RetryableFailure = true
			switch {
			case !reach.Ready && !reach.Waiting:
				c.cancelTermUIReopen(ctx, tid, h)
				c.cancelTermUISeed(ctx, tid, h)
				h.NeedOpenOnReady = true
				h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE
			case reach.Waiting || reach.SeedPending:
				c.cancelTermUIReopen(ctx, tid, h)
				h.NeedOpenOnReady = true
				h.UIPhase = connectingPhaseFor(h)
				if reach.Ready && reach.SeedPending {
					c.ensureTermUISeedTimer(ctx, tid, h)
				} else {
					c.cancelTermUISeed(ctx, tid, h)
				}
			default:
				c.scheduleRetryableBackoffOrFail(ctx, tid, h)
			}
		}
	case corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_UNSPECIFIED:
		switch ev.UiOp {
		case corev1.TerminalUiOp_TERMINAL_UI_OP_CONNECTING:
			c.cancelTermUIReopen(ctx, tid, h)
			c.cancelTermUIStable(ctx, tid, h)
			c.scheduleTermUIOpen(ctx, tid, h)
			h.UIPhase = connectingPhaseFor(h)
			cancelResized = h.ResizedElsewhere
			h.Fitted = false
			h.FitConfirmed = false
			h.ResizedElsewhere = false
			h.DetailsOpen = false
			h.ConfirmRestart = false
			h.ReleasingFit = false
			h.CloseReason = corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNSPECIFIED
			h.ReasonKey = ""
			h.ReasonLit = ""
			h.FitLastC = 0
			h.FitLastR = 0
			h.FitReqC = 0
			h.FitReqR = 0
		case corev1.TerminalUiOp_TERMINAL_UI_OP_RESUME:
			if h.UIPhase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_PAUSED {
				return nil
			}
			c.cancelTermUIReopen(ctx, tid, h)
			c.cancelTermUIStable(ctx, tid, h)
			c.cancelTermUISeed(ctx, tid, h)
			c.cancelTermUIOpen(ctx, tid, h)
			reach := c.m.sync.TerminalReach(h.SessionID)
			switch {
			case reach.Exited:
				h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED
				h.NeedOpenOnReady = false
			case !reach.Ready && !reach.Waiting:
				h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE
				h.NeedOpenOnReady = true
			case reach.Waiting || reach.SeedPending:
				h.UIPhase = connectingPhaseFor(h)
				h.NeedOpenOnReady = true
				if reach.Ready && reach.SeedPending {
					c.ensureTermUISeedTimer(ctx, tid, h)
				}
			default:
				h.UIPhase = connectingPhaseFor(h)
				h.NeedOpenOnReady = false
				c.tryEmitTerminalReopen(ctx, tid, h, &extraEffects)
			}
		case corev1.TerminalUiOp_TERMINAL_UI_OP_RECOVERING:
			c.cancelTermUIReopen(ctx, tid, h)
			c.cancelTermUIStable(ctx, tid, h)
			c.cancelTermUIOpen(ctx, tid, h)
			h.UIPhase = connectingPhaseFor(h)
		case corev1.TerminalUiOp_TERMINAL_UI_OP_CONFIRM_INPUT:
			c.cancelTermUIReopen(ctx, tid, h)
			c.cancelTermUIStable(ctx, tid, h)
			c.cancelTermUISeed(ctx, tid, h)
			c.cancelTermUIOpen(ctx, tid, h)
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONFIRM_REBUILD
			h.ConfirmRestart = false
			h.DetailsOpen = false
			h.NeedOpenOnReady = false
		case corev1.TerminalUiOp_TERMINAL_UI_OP_CONFIRM_RESTART:
			c.cancelTermUIReopen(ctx, tid, h)
			c.cancelTermUIStable(ctx, tid, h)
			c.cancelTermUISeed(ctx, tid, h)
			c.cancelTermUIOpen(ctx, tid, h)
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONFIRM_REBUILD
			h.ConfirmRestart = true
			h.DetailsOpen = false
			h.NeedOpenOnReady = false
		case corev1.TerminalUiOp_TERMINAL_UI_OP_PAUSED:
			c.cancelTermUIReopen(ctx, tid, h)
			c.cancelTermUIStable(ctx, tid, h)
			c.cancelTermUISeed(ctx, tid, h)
			c.cancelTermUIOpen(ctx, tid, h)
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_PAUSED
			h.NeedOpenOnReady = false
			h.DetailsOpen = false
		case corev1.TerminalUiOp_TERMINAL_UI_OP_SNAPSHOT_DIMS:
			cols, rows := ev.Cols, ev.Rows
			if cols > 0 && rows > 0 {
				h.FrameReceived = true
			}
			changed := h.FitLastC > 0 && (cols != h.FitLastC || rows != h.FitLastR)
			h.FitLastC, h.FitLastR = cols, rows
			h.Cols, h.Rows = cols, rows
			if h.FitReqC > 0 && cols == h.FitReqC && rows == h.FitReqR {
				h.FitConfirmed = true
			} else if h.FitReqC == 0 && h.ReleasingFit {
				if changed {
					h.ReleasingFit = false
				}
			} else if (h.FitReqC > 0 && h.FitConfirmed) || (h.FitReqC == 0 && changed) {
				h.FitReqC, h.FitReqR = 0, 0
				h.Fitted = false
				h.FitConfirmed = false
				h.ResizedElsewhere = true
				c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUIResizedPrefix+tid, termUIResizedMs)
			}
		case corev1.TerminalUiOp_TERMINAL_UI_OP_FIT:
			cols, rows := ev.Cols, ev.Rows
			if (cols >= 20 && rows >= 5) || (cols == 0 && rows == 0) {
				cancelResized = h.ResizedElsewhere
				h.FitReqC, h.FitReqR = cols, rows
				h.Fitted = false
				h.FitConfirmed = false
				h.ReleasingFit = false
				if cols == 0 {
					h.ReleasingFit = true
				} else {
					h.Fitted = true
					if h.FitLastC == cols && h.FitLastR == rows {
						h.FitConfirmed = true
					}
				}
			}
		case corev1.TerminalUiOp_TERMINAL_UI_OP_DRAFTS:
			var raw []byte
			for _, ch := range ev.UnsentDrafts {
				raw = append(raw, ch...)
			}
			var sb strings.Builder
			for _, r := range string(raw) {
				sb.WriteRune(r)
			}
			h.DraftText = sb.String()
			h.DraftBytes = len(raw)
		case corev1.TerminalUiOp_TERMINAL_UI_OP_TOGGLE_DETAILS:
			if h.UIPhase == corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED && (h.ReasonKey != "" || h.ReasonLit != "") {
				h.DetailsOpen = !h.DetailsOpen
			}
		default:
			return nil
		}
	default:
		return nil
	}

	if cancelResized {
		h.ResizedElsewhere = false
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUIResizedPrefix+tid)
	}
	out := make([]*corev1.Effect, 0, 1+len(extraEffects))
	out = append(out, c.buildTermHistoryEffect(tid, h, false, nil))
	out = append(out, extraEffects...)
	return out
}

func reachMatches(h *termhistory.Machine, r sync.TerminalReachability) bool {
	return h.LastReachValid &&
		h.LastReachReady == r.Ready &&
		h.LastReachWaiting == r.Waiting &&
		h.LastReachExited == r.Exited &&
		h.LastReachSeedPending == r.SeedPending &&
		h.LastReachMachineOffline == r.MachineOffline
}

func (c *Core) refreshTerminalUIs(ctx *sync.StepContext, effects *[]*corev1.Effect) {
	var ids []string
	for tid, h := range c.m.termHistories {
		if h.HasUI && !reachMatches(h, c.m.sync.TerminalReach(h.SessionID)) {
			ids = append(ids, tid)
		}
	}
	if len(ids) == 0 {
		return
	}
	slices.Sort(ids)
	for _, tid := range ids {
		h := c.m.termHistories[tid]
		reach := c.m.sync.TerminalReach(h.SessionID)
		var reopenEffects []*corev1.Effect
		switch {
		case reach.Exited:
			if h.UIPhase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_LIVE &&
				h.UIPhase != corev1.TerminalUiPhase_TERMINAL_UI_PHASE_PAUSED {
				c.cancelTermUIReopen(ctx, tid, h)
				c.cancelTermUIStable(ctx, tid, h)
				c.cancelTermUISeed(ctx, tid, h)
				c.cancelTermUIOpen(ctx, tid, h)
				h.NeedOpenOnReady = false
				h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED
			}
		case h.UIPhase == corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED && h.LastReachExited:
			// Resumed session reuses the same session ID (Exited flipped true -> false):
			// leave ENDED and reconnect through the shared reopen budget (no tight loop).
			c.cancelTermUIReopen(ctx, tid, h)
			c.cancelTermUIStable(ctx, tid, h)
			c.cancelTermUIOpen(ctx, tid, h)
			h.ReopenAttempts = 0
			h.RetryableFailure = false
			h.CloseReason = corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNSPECIFIED
			h.ReasonKey = ""
			h.ReasonLit = ""
			h.DetailsOpen = false
			switch {
			case !reach.Ready && !reach.Waiting:
				c.cancelTermUISeed(ctx, tid, h)
				h.NeedOpenOnReady = true
				h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE
			case reach.Waiting || reach.SeedPending:
				h.NeedOpenOnReady = true
				h.UIPhase = connectingPhaseFor(h)
				if reach.Ready && reach.SeedPending {
					c.ensureTermUISeedTimer(ctx, tid, h)
				} else {
					c.cancelTermUISeed(ctx, tid, h)
				}
			default:
				c.cancelTermUISeed(ctx, tid, h)
				h.NeedOpenOnReady = false
				h.UIPhase = connectingPhaseFor(h)
				c.tryEmitTerminalReopen(ctx, tid, h, &reopenEffects)
			}
		case !reach.Ready && !reach.Waiting:
			c.cancelTermUISeed(ctx, tid, h)
			c.cancelTermUIOpen(ctx, tid, h)
			switch h.UIPhase {
			case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING,
				corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING:
				c.cancelTermUIReopen(ctx, tid, h)
				c.cancelTermUIStable(ctx, tid, h)
				h.NeedOpenOnReady = true
				h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE
			case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED:
				if h.RetryableFailure {
					c.cancelTermUIReopen(ctx, tid, h)
					c.cancelTermUIStable(ctx, tid, h)
					h.NeedOpenOnReady = true
					h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE
				}
			}
		case reach.Ready && !reach.SeedPending:
			c.cancelTermUISeed(ctx, tid, h)
			if h.UIPhase == corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE ||
				(h.NeedOpenOnReady && (h.UIPhase == corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING ||
					h.UIPhase == corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING)) {
				c.cancelTermUIReopen(ctx, tid, h)
				h.NeedOpenOnReady = false
				h.ReopenAttempts = 0
				h.CloseReason = corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNSPECIFIED
				h.ReasonKey = ""
				h.ReasonLit = ""
				h.DetailsOpen = false
				h.UIPhase = connectingPhaseFor(h)
				c.tryEmitTerminalReopen(ctx, tid, h, &reopenEffects)
			}
		case !reach.Ready && reach.Waiting:
			c.cancelTermUISeed(ctx, tid, h)
			c.cancelTermUIOpen(ctx, tid, h)
			switch h.UIPhase {
			case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING,
				corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING:
				c.cancelTermUIReopen(ctx, tid, h)
				h.NeedOpenOnReady = true
			}
		case reach.SeedPending:
			// Relay is ready (not offline and not waiting) while SessionSeed is pending.
			switch h.UIPhase {
			case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE,
				corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING,
				corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING:
				c.cancelTermUIReopen(ctx, tid, h)
				c.cancelTermUIOpen(ctx, tid, h)
				h.NeedOpenOnReady = true
				h.UIPhase = connectingPhaseFor(h)
				c.ensureTermUISeedTimer(ctx, tid, h)
			}
		}
		*effects = append(*effects, c.buildTermHistoryEffect(tid, h, false, nil))
		*effects = append(*effects, reopenEffects...)
	}
}

func termHistoryStatusKey(st corev1.TerminalHistoryStatus) string {
	switch st {
	case corev1.TerminalHistoryStatus_TERMINAL_HISTORY_STATUS_OPENING:
		return text.KeyTerminalReading
	case corev1.TerminalHistoryStatus_TERMINAL_HISTORY_STATUS_OPENING_FAILED,
		corev1.TerminalHistoryStatus_TERMINAL_HISTORY_STATUS_FAILED:
		return text.KeyTerminalReadFailed
	case corev1.TerminalHistoryStatus_TERMINAL_HISTORY_STATUS_LOADING_EARLIER:
		return text.KeyTerminalEarlier
	case corev1.TerminalHistoryStatus_TERMINAL_HISTORY_STATUS_EXPIRED:
		return text.KeyTerminalHistoryExpired
	case corev1.TerminalHistoryStatus_TERMINAL_HISTORY_STATUS_DISCONNECTED:
		return text.KeyTerminalHistoryClosed
	case corev1.TerminalHistoryStatus_TERMINAL_HISTORY_STATUS_START:
		return text.KeyTerminalHistoryStart
	default:
		return ""
	}
}

func failedSummaryText(h *termhistory.Machine) *corev1.Text {
	if h.RetryableFailure && h.ReopenAttempts >= len(termUIReopenDelaysMs) {
		return &corev1.Text{Key: text.KeyTerminalFailedRetriesExhausted}
	}
	switch h.CloseReason {
	case corev1.TerminalStateReason_TERMINAL_STATE_REASON_PROTOCOL_MISMATCH:
		return &corev1.Text{Key: text.KeyTerminalProtocolMismatch}
	case corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNAUTHENTICATED:
		return &corev1.Text{Key: text.KeyErrorsTheServerDoesNotRecognizeThisDeviceItMay}
	case corev1.TerminalStateReason_TERMINAL_STATE_REASON_LEASE_EXPIRED:
		return &corev1.Text{Key: text.KeyErrorsRemoteControlExpiredSavingChangesSessionControlAndNew}
	case corev1.TerminalStateReason_TERMINAL_STATE_REASON_INVALID:
		return &corev1.Text{Key: text.KeyErrorsInvalidCiphertextSignatureKeyOrContentVerificationFailed}
	case corev1.TerminalStateReason_TERMINAL_STATE_REASON_NOT_FOUND:
		return &corev1.Text{Key: text.KeyCommonCannotFindThisSession}
	case corev1.TerminalStateReason_TERMINAL_STATE_REASON_CANCELED:
		return &corev1.Text{Key: text.KeyErrorsTerminalConnectionCanceled}
	case corev1.TerminalStateReason_TERMINAL_STATE_REASON_CONFLICT:
		return &corev1.Text{Key: text.KeyErrorsTerminalFramesAreOutOfOrder}
	case corev1.TerminalStateReason_TERMINAL_STATE_REASON_OUTPUT_BACKLOG:
		return &corev1.Text{Key: text.KeyErrorsTerminalOutputBacklogReconnectForTheLatestDisplay}
	case corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_BACKLOG:
		return &corev1.Text{Key: text.KeyErrorsTerminalInputBacklogReconnect}
	case corev1.TerminalStateReason_TERMINAL_STATE_REASON_TERMINAL_CLOSED:
		return &corev1.Text{Key: text.KeyErrorsTerminalConnectionClosed}
	case corev1.TerminalStateReason_TERMINAL_STATE_REASON_TIMEOUT:
		return &corev1.Text{Key: text.KeyErrorsConnectionTimedOut}
	}
	if h.ReasonKey != "" {
		return &corev1.Text{Key: h.ReasonKey}
	}
	if h.ReasonLit != "" {
		switch strings.ToLower(strings.TrimSpace(h.ReasonLit)) {
		case "the terminal closed":
			return &corev1.Text{Key: text.KeyErrorsTerminalConnectionClosed}
		case "output is not being read fast enough":
			return &corev1.Text{Key: text.KeyErrorsTerminalOutputBacklogReconnectForTheLatestDisplay}
		}
		return &corev1.Text{Literal: h.ReasonLit}
	}
	return &corev1.Text{Key: text.KeyErrorsTerminalConnectionDropped}
}

func buildTerminalUiState(h *termhistory.Machine, reach sync.TerminalReachability, historyPhase corev1.TerminalHistoryPhase) *corev1.TerminalUiState {
	h.LastReachValid = true
	h.LastReachReady = reach.Ready
	h.LastReachWaiting = reach.Waiting
	h.LastReachExited = reach.Exited
	h.LastReachSeedPending = reach.SeedPending
	h.LastReachMachineOffline = reach.MachineOffline

	ui := &corev1.TerminalUiState{
		Phase:            h.UIPhase,
		Online:           reach.Ready && !reach.SeedPending,
		Waiting:          (reach.Waiting || (reach.Ready && reach.SeedPending)) && !reach.Exited,
		FrameReceived:    h.FrameReceived,
		Fitted:           h.Fitted,
		FitConfirmed:     h.FitConfirmed,
		ResizedElsewhere: h.ResizedElsewhere,
		DetailsOpen:      h.DetailsOpen,
		UnsentDraftText:  h.DraftText,
	}

	dimArgs := []*corev1.TextArg{
		{Name: "cols", Value: &corev1.TextArg_IntValue{IntValue: int64(h.Cols)}},
		{Name: "rows", Value: &corev1.TextArg_IntValue{IntValue: int64(h.Rows)}},
	}

	// Toolbar is shown ONLY in LIVE or while the history reader is OPEN.
	if historyPhase == corev1.TerminalHistoryPhase_TERMINAL_HISTORY_PHASE_OPEN {
		ui.ToolbarText = &corev1.Text{Key: text.KeyTerminalReadonly}
	} else if h.UIPhase == corev1.TerminalUiPhase_TERMINAL_UI_PHASE_LIVE {
		hasDims := h.Cols > 0 && h.Rows > 0
		switch {
		case h.Fitted:
			if hasDims {
				ui.ToolbarText = &corev1.Text{Key: text.KeyTerminalFittedSize, Args: dimArgs}
			}
			ui.FitButtonLabel = &corev1.Text{Key: text.KeyTerminalRestore}
		case h.ResizedElsewhere:
			if hasDims {
				ui.ToolbarText = &corev1.Text{Key: text.KeyTerminalAndroidSizeChanged, Args: dimArgs}
			}
			ui.FitButtonLabel = &corev1.Text{Key: text.KeyTerminalFitShort}
		default:
			if hasDims {
				ui.ToolbarText = &corev1.Text{Key: text.KeyTerminalComputerDimensions, Args: dimArgs}
			}
			ui.FitButtonLabel = &corev1.Text{Key: text.KeyTerminalFit}
		}
	}

	switch h.UIPhase {
	case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING:
		ui.StatusMessage = &corev1.Text{Key: text.KeyTerminalConnecting}
	case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_WAITING_MACHINE:
		if reach.MachineOffline {
			ui.StatusMessage = &corev1.Text{Key: text.KeyTerminalWaitingMachine}
		} else {
			ui.StatusMessage = &corev1.Text{Key: text.KeyTerminalWaitingConnection}
		}
	case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_RECONNECTING:
		ui.StatusMessage = &corev1.Text{Key: text.KeyTerminalReconnecting}
	case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_ENDED:
		ui.StatusMessage = &corev1.Text{Key: text.KeyTerminalSessionEnded}
	case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_PAUSED:
		// Quietly paused while backgrounded; auto-resumes on foreground without a card.
	case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONFIRM_REBUILD:
		ui.ActionEnabled = reach.Ready
		ui.StatusTitle = &corev1.Text{Key: text.KeyTerminalConfirmRebuildTitle}
		if h.ConfirmRestart {
			ui.StatusMessage = &corev1.Text{Key: text.KeyTerminalConfirmRebuildRestartBody}
		} else {
			ui.StatusMessage = &corev1.Text{Key: text.KeyTerminalConfirmRebuildInputBody}
		}
	case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_FAILED:
		ui.ActionEnabled = reach.Ready
		ui.StatusTitle = &corev1.Text{Key: text.KeyTerminalFailedTitle}
		ui.StatusMessage = failedSummaryText(h)
		if h.ReasonKey != "" || h.ReasonLit != "" {
			if h.ReasonKey != "" {
				ui.DetailsText = &corev1.Text{Key: h.ReasonKey}
			} else {
				ui.DetailsText = &corev1.Text{Literal: h.ReasonLit}
			}
			if h.DetailsOpen {
				ui.DetailsToggleLabel = &corev1.Text{Key: text.KeyTerminalAndroidHideDetails}
			} else {
				ui.DetailsToggleLabel = &corev1.Text{Key: text.KeyTerminalDetails}
			}
		}
	}

	if h.DraftText != "" {
		ui.UnsentDraftNotice = &corev1.Text{
			Key:  text.KeyTerminalUnsentInputNotice,
			Args: []*corev1.TextArg{{Name: "count", Value: &corev1.TextArg_IntValue{IntValue: int64(h.DraftBytes)}}},
		}
	}
	return ui
}

func (c *Core) buildTermHistoryEffect(tid string, h *termhistory.Machine, resetPages bool, addedPage *corev1.TerminalHistoryParsedPage) *corev1.Effect {
	upd := &corev1.TerminalHistoryUpdatedEffect{
		TerminalId: tid,
		ResetPages: resetPages,
		AddedPage:  addedPage,
	}
	if h != nil {
		st := h.Status()
		upd.Phase = h.Phase
		upd.Status = st
		if key := termHistoryStatusKey(st); key != "" {
			upd.StatusText = &corev1.Text{Key: key}
		}
		upd.CanRetry = h.CanRetry()
		upd.CanLoadEarlier = h.CanLoadEarlier()
		upd.HasMore = h.Cursor != ""
		upd.Pending = h.Pending != ""
		upd.MaxCells = h.MaxCells
		if h.HasUI {
			upd.Ui = buildTerminalUiState(h, c.m.sync.TerminalReach(h.SessionID), upd.Phase)
		}
	}
	return transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_TerminalHistoryUpdated{
		TerminalHistoryUpdated: upd,
	}})
}
