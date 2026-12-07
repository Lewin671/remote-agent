package app

import (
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
	termOpAttach, termOpConnecting, termOpConfirm, termOpPaused, termOpSnapshotDims, termOpFit, termOpDrafts, termOpToggleDetails = 1, 2, 3, 4, 5, 6, 7, 8
	termPhaseConnecting, termPhaseLive, termPhaseConfirm, termPhaseClosed                                                         = 0, 1, 2, 3
	termFlagHasUI, termFlagOnline, termFlagWaiting, termFlagFitted, termFlagFitConf, termFlagResized, termFlagCardAct, termFlagDetailsOpen = 1 << 2, 1 << 3, 1 << 4, 1 << 5, 1 << 6, 1 << 7, 1 << 8, 1 << 9
	termFlagRestart, termFlagReleasing, termPublicFlags = 1 << 10, 1 << 11, termFlagHasUI | termFlagFitted | termFlagFitConf | termFlagResized | termFlagDetailsOpen
)

var (
	termHistStatusKeys = [...]string{
		1: text.KeyTerminalReading, 2: text.KeyTerminalReadFailed, 3: text.KeyTerminalEarlier,
		4: text.KeyTerminalReadFailed, 5: text.KeyTerminalHistoryExpired,
		6: text.KeyTerminalHistoryClosed, 7: text.KeyTerminalHistoryStart,
	}
	termUIKeys = [...]string{
		text.KeyTerminalConnecting, "", text.KeyTerminalDisconnected, text.KeyTerminalDisconnected,
		text.KeyTerminalComputerDimensions, text.KeyTerminalAndroidSizeChanged, text.KeyTerminalFittedSize,
		text.KeyTerminalFit, text.KeyTerminalFitShort, text.KeyTerminalRestore,
		"", "", text.KeyTerminalConfirmRebuildTitle, text.KeyTerminalClosed,
		text.KeyTerminalConfirmRebuildInputBody, text.KeyTerminalConfirmRebuildRestartBody,
		text.KeyTerminalClosedRunningNote, text.KeyTerminalClosedEndedNote, text.KeyTerminalAndroidReconnectNote,
		text.KeyTerminalViewDetails, text.KeyTerminalAndroidHideDetails,
	}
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
		if tr = h.Close(); h.UIFlags&termFlagHasUI == 0 {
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

func (c *Core) handleTerminalStreamUI(ctx *sync.StepContext, ev *corev1.TerminalStreamEvent) []*corev1.Effect {
	if ev == nil || ev.TerminalId == "" {
		return nil
	}
	tid, op, sub := ev.TerminalId, ev.UiArg&0xf, ev.UiArg&16 != 0
	if ev.Kind == corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_DISPOSED {
		if h := c.m.termHistories[tid]; h != nil {
			if h.UIFlags = 0; h.Phase == 0 {
				delete(c.m.termHistories, tid)
			}
		}
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUIResizedPrefix+tid)
		return nil
	}
	h := c.m.termHistories[tid]
	if ev.Kind == 0 && op == termOpAttach {
		h = c.m.ensureTermHistory(tid)
		h.UIFlags, h.SessionID = h.UIFlags|termFlagHasUI, ev.UiStr
		return []*corev1.Effect{c.buildTermHistoryEffect(tid, h, false, nil)}
	}
	if h == nil || h.UIFlags&termFlagHasUI == 0 {
		return nil
	}
	cancelResized, cols, rows, code := false, int32((ev.UiArg>>16)&0xfff), int32((ev.UiArg>>4)&0xfff), uint32(ev.Kind)<<4
	if code == 0 {
		code = op
	}
	switch code {
	case uint32(corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_MANUAL_RECONNECT) << 4:
		h.DraftText, h.DraftBytes = "", 0
	case uint32(corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_LIVE) << 4:
		h.UIPhase, h.ReasonKey, h.ReasonLit, h.UIFlags = termPhaseLive, "", "", h.UIFlags&^(termFlagRestart|termFlagDetailsOpen)
	case uint32(corev1.TerminalStreamEventKind_TERMINAL_STREAM_EVENT_KIND_CLOSED) << 4:
		wasClosed := h.UIPhase == termPhaseClosed
		if h.UIPhase = termPhaseClosed; !wasClosed {
			h.UIFlags &^= termFlagDetailsOpen
		}
		if ev.UiStr != "" && (!wasClosed || h.ReasonKey+h.ReasonLit == "") {
			if ev.UiArg == 1 {
				h.ReasonKey, h.ReasonLit = ev.UiStr, ""
			} else {
				h.ReasonKey, h.ReasonLit = "", ev.UiStr
			}
		}
	case termOpConnecting:
		h.UIPhase = termPhaseConnecting
		if !sub {
			cancelResized, h.UIFlags, h.ReasonKey, h.ReasonLit = h.UIFlags&termFlagResized != 0, termFlagHasUI, "", ""
			h.FitLastC, h.FitLastR, h.FitReqC, h.FitReqR = 0, 0, 0, 0
		}
	case termOpConfirm:
		h.UIPhase, h.UIFlags = termPhaseConfirm, (h.UIFlags&^(termFlagDetailsOpen|termFlagRestart))|((ev.UiArg&16)<<6)
	case termOpPaused:
		h.UIPhase, h.ReasonKey, h.ReasonLit, h.UIFlags = termPhaseClosed, text.KeyTerminalAndroidPaused, "", h.UIFlags&^termFlagDetailsOpen
	case termOpSnapshotDims:
		changed := h.FitLastC > 0 && (cols != h.FitLastC || rows != h.FitLastR)
		h.FitLastC, h.FitLastR, h.Cols, h.Rows = cols, rows, cols, rows
		if h.FitReqC > 0 && cols == h.FitReqC && rows == h.FitReqR {
			h.UIFlags |= termFlagFitConf
		} else if h.FitReqC == 0 && h.UIFlags&termFlagReleasing != 0 {
			if changed {
				h.UIFlags &^= termFlagReleasing
			}
		} else if (h.FitReqC > 0 && h.UIFlags&termFlagFitConf != 0) || (h.FitReqC == 0 && changed) {
			h.FitReqC, h.FitReqR, h.UIFlags = 0, 0, (h.UIFlags&^(termFlagFitted|termFlagFitConf))|termFlagResized
			c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUIResizedPrefix+tid, termUIResizedMs)
		}
	case termOpFit:
		if (cols >= 20 && rows >= 5) || (cols == 0 && rows == 0) {
			cancelResized, h.FitReqC, h.FitReqR = h.UIFlags&termFlagResized != 0, cols, rows
			h.UIFlags &^= termFlagFitted | termFlagFitConf | termFlagReleasing
			if cols == 0 {
				h.UIFlags |= termFlagReleasing
			} else if h.UIFlags |= termFlagFitted; h.FitLastC == cols && h.FitLastR == rows {
				h.UIFlags |= termFlagFitConf
			}
		}
	case termOpDrafts:
		var raw []byte
		for _, ch := range ev.UiDrafts {
			raw = append(raw, ch...)
		}
		var sb strings.Builder
		for _, r := range string(raw) {
			sb.WriteRune(r)
		}
		h.DraftText, h.DraftBytes = sb.String(), len(raw)
	case termOpToggleDetails:
		if h.UIPhase == termPhaseClosed && h.ReasonKey+h.ReasonLit != "" {
			h.UIFlags ^= termFlagDetailsOpen
		}
	default:
		return nil
	}
	if cancelResized {
		h.UIFlags &^= termFlagResized
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, termUIResizedPrefix+tid)
	}
	return []*corev1.Effect{c.buildTermHistoryEffect(tid, h, false, nil)}
}

func (c *Core) refreshTerminalUIs(effects *[]*corev1.Effect) {
	for tid, h := range c.m.termHistories {
		if h.UIFlags&termFlagHasUI != 0 && c.m.sync.TerminalReach(h.SessionID) != h.LastReach {
			*effects = append(*effects, c.buildTermHistoryEffect(tid, h, false, nil))
		}
	}
}

func (c *Core) buildTermHistoryEffect(tid string, h *termhistory.Machine, resetPages bool, addedPage *corev1.TerminalHistoryParsedPage) *corev1.Effect {
	upd := &corev1.TerminalHistoryUpdatedEffect{TerminalId: tid, ResetPages: resetPages, AddedPage: addedPage}
	if h != nil {
		st := h.Status()
		upd.Phase, upd.Status = h.Phase, st
		if int(st) < len(termHistStatusKeys) && termHistStatusKeys[st] != "" {
			upd.StatusText = &corev1.Text{Key: termHistStatusKeys[st]}
		}
		upd.CanRetry, upd.CanLoadEarlier, upd.HasMore, upd.Pending, upd.MaxCells = h.CanRetry(), h.CanLoadEarlier(), h.Cursor != "", h.Pending != "", h.MaxCells
		if h.UIFlags&termFlagHasUI != 0 {
			reach := c.m.sync.TerminalReach(h.SessionID)
			h.LastReach, upd.UiFlags = reach, h.UIPhase|(h.UIFlags&termPublicFlags)|uint32(reach&3)<<3
			if reach&1 != 0 && h.UIPhase >= termPhaseConfirm {
				upd.UiFlags |= termFlagCardAct
			}
			var keys [8]string
			dims := false
			if upd.Phase == corev1.TerminalHistoryPhase_TERMINAL_HISTORY_PHASE_OPEN {
				keys[0] = text.KeyTerminalReadonly
			} else if h.UIPhase != termPhaseLive {
				keys[0] = termUIKeys[h.UIPhase&3]
			} else {
				fi := min(2, int((h.UIFlags>>7)&1)+int((h.UIFlags>>4)&2))
				if dims, keys[1] = h.Cols > 0 && h.Rows > 0, termUIKeys[7+fi]; dims {
					keys[0] = termUIKeys[4+fi]
				}
			}
			keys[2] = termUIKeys[10+(h.UIPhase&3)]
			switch h.UIPhase {
			case termPhaseConnecting:
				keys[3] = text.KeyTerminalConnecting
			case termPhaseConfirm:
				keys[3] = termUIKeys[14+((h.UIFlags>>10)&1)]
			case termPhaseClosed:
				keys[3] = termUIKeys[16+min(2, int((reach>>2)&1)+2*int((^reach)&1))]
				if h.ReasonKey+h.ReasonLit != "" {
					keys[4], keys[5] = h.ReasonKey, termUIKeys[19+((h.UIFlags>>9)&1)]
				}
			}
			upd.UiTexts = make([]*corev1.Text, 8)
			for i, k := range keys {
				upd.UiTexts[i] = &corev1.Text{Key: k}
			}
			if dims {
				upd.UiTexts[0].Args = []*corev1.TextArg{{Name: "cols", Value: &corev1.TextArg_IntValue{IntValue: int64(h.Cols)}}, {Name: "rows", Value: &corev1.TextArg_IntValue{IntValue: int64(h.Rows)}}}
			}
			if h.UIPhase == termPhaseClosed && h.ReasonKey == "" {
				upd.UiTexts[4].Literal = h.ReasonLit
			}
			if h.DraftBytes > 0 {
				upd.UiTexts[6].Key, upd.UiTexts[6].Args = text.KeyTerminalUnsentInputNotice, []*corev1.TextArg{{Name: "count", Value: &corev1.TextArg_IntValue{IntValue: int64(h.DraftBytes)}}}
			}
			upd.UiTexts[7].Literal = h.DraftText
		}
	}
	return transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_TerminalHistoryUpdated{TerminalHistoryUpdated: upd}})
}
