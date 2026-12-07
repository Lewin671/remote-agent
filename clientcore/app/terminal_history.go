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
	h.ReasonKey = ""
	h.ReasonLit = ""
	h.DraftText = ""
	h.DraftBytes = 0
	h.LastReachValid = false
	h.LastReachReady = false
	h.LastReachWaiting = false
	h.LastReachExited = false
}

func (c *Core) handleTerminalStreamUI(ctx *sync.StepContext, ev *corev1.TerminalStreamEvent) []*corev1.Effect {
	if ev == nil || ev.TerminalId == "" {
		return nil
	}
	tid := ev.TerminalId
	if ev.Kind == corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_DISPOSED {
		if h := c.m.termHistories[tid]; h != nil {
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
		h.HasUI = true
		h.SessionID = ev.SessionId
		return []*corev1.Effect{c.buildTermHistoryEffect(tid, h, false, nil)}
	}
	if h == nil || !h.HasUI {
		return nil
	}

	cancelResized := false
	switch ev.Kind {
	case corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_MANUAL_RECONNECT:
		h.DraftText = ""
		h.DraftBytes = 0
	case corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE:
		h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_LIVE
		h.ReasonKey = ""
		h.ReasonLit = ""
		h.ConfirmRestart = false
		h.DetailsOpen = false
	case corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED:
		wasClosed := h.UIPhase == corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CLOSED
		h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CLOSED
		if !wasClosed {
			h.DetailsOpen = false
		}
		if ev.Reason != "" && (!wasClosed || (h.ReasonKey == "" && h.ReasonLit == "")) {
			if ev.ReasonIsKey {
				h.ReasonKey = ev.Reason
				h.ReasonLit = ""
			} else {
				h.ReasonKey = ""
				h.ReasonLit = ev.Reason
			}
		}
	case corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_UNSPECIFIED:
		switch ev.UiOp {
		case corev1.TerminalUiOp_TERMINAL_UI_OP_CONNECTING:
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING
			cancelResized = h.ResizedElsewhere
			h.Fitted = false
			h.FitConfirmed = false
			h.ResizedElsewhere = false
			h.DetailsOpen = false
			h.ConfirmRestart = false
			h.ReleasingFit = false
			h.ReasonKey = ""
			h.ReasonLit = ""
			h.FitLastC = 0
			h.FitLastR = 0
			h.FitReqC = 0
			h.FitReqR = 0
		case corev1.TerminalUiOp_TERMINAL_UI_OP_RECOVERING:
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING
		case corev1.TerminalUiOp_TERMINAL_UI_OP_CONFIRM_INPUT:
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONFIRM_REBUILD
			h.ConfirmRestart = false
			h.DetailsOpen = false
		case corev1.TerminalUiOp_TERMINAL_UI_OP_CONFIRM_RESTART:
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONFIRM_REBUILD
			h.ConfirmRestart = true
			h.DetailsOpen = false
		case corev1.TerminalUiOp_TERMINAL_UI_OP_PAUSED:
			h.UIPhase = corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CLOSED
			h.ReasonKey = text.KeyTerminalAndroidPaused
			h.ReasonLit = ""
			h.DetailsOpen = false
		case corev1.TerminalUiOp_TERMINAL_UI_OP_SNAPSHOT_DIMS:
			cols, rows := ev.Cols, ev.Rows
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
			if h.UIPhase == corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CLOSED && (h.ReasonKey != "" || h.ReasonLit != "") {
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
	return []*corev1.Effect{c.buildTermHistoryEffect(tid, h, false, nil)}
}

func reachMatches(h *termhistory.Machine, r sync.TerminalReachability) bool {
	return h.LastReachValid &&
		h.LastReachReady == r.Ready &&
		h.LastReachWaiting == r.Waiting &&
		h.LastReachExited == r.Exited
}

func (c *Core) refreshTerminalUIs(effects *[]*corev1.Effect) {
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
		*effects = append(*effects, c.buildTermHistoryEffect(tid, c.m.termHistories[tid], false, nil))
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

func buildTerminalUiState(h *termhistory.Machine, reach sync.TerminalReachability, historyPhase corev1.TerminalHistoryPhase) *corev1.TerminalUiState {
	h.LastReachValid = true
	h.LastReachReady = reach.Ready
	h.LastReachWaiting = reach.Waiting
	h.LastReachExited = reach.Exited

	ui := &corev1.TerminalUiState{
		Phase:            h.UIPhase,
		Online:           reach.Ready,
		Waiting:          reach.Waiting,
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

	// Toolbar text & Fit button label.
	if historyPhase == corev1.TerminalHistoryPhase_TERMINAL_HISTORY_PHASE_OPEN {
		ui.ToolbarText = &corev1.Text{Key: text.KeyTerminalReadonly}
	} else {
		switch h.UIPhase {
		case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING:
			ui.ToolbarText = &corev1.Text{Key: text.KeyTerminalConnecting}
		case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONFIRM_REBUILD,
			corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CLOSED:
			ui.ToolbarText = &corev1.Text{Key: text.KeyTerminalDisconnected}
		case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_LIVE:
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
	}

	// Card title, body, action availability, and close details.
	switch h.UIPhase {
	case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONNECTING:
		ui.CardBody = &corev1.Text{Key: text.KeyTerminalConnecting}
	case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CONFIRM_REBUILD:
		ui.CardActionEnabled = reach.Ready
		ui.CardTitle = &corev1.Text{Key: text.KeyTerminalConfirmRebuildTitle}
		if h.ConfirmRestart {
			ui.CardBody = &corev1.Text{Key: text.KeyTerminalConfirmRebuildRestartBody}
		} else {
			ui.CardBody = &corev1.Text{Key: text.KeyTerminalConfirmRebuildInputBody}
		}
	case corev1.TerminalUiPhase_TERMINAL_UI_PHASE_CLOSED:
		ui.CardActionEnabled = reach.Ready
		ui.CardTitle = &corev1.Text{Key: text.KeyTerminalClosed}
		switch {
		case !reach.Ready:
			ui.CardBody = &corev1.Text{Key: text.KeyTerminalAndroidReconnectNote}
		case reach.Exited:
			ui.CardBody = &corev1.Text{Key: text.KeyTerminalClosedEndedNote}
		default:
			ui.CardBody = &corev1.Text{Key: text.KeyTerminalClosedRunningNote}
		}
		if h.ReasonKey != "" || h.ReasonLit != "" {
			if h.ReasonKey != "" {
				ui.DetailsText = &corev1.Text{Key: h.ReasonKey}
			} else {
				ui.DetailsText = &corev1.Text{Literal: h.ReasonLit}
			}
			if h.DetailsOpen {
				ui.DetailsToggleLabel = &corev1.Text{Key: text.KeyTerminalAndroidHideDetails}
			} else {
				ui.DetailsToggleLabel = &corev1.Text{Key: text.KeyTerminalViewDetails}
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
