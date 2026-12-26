package app

import (
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

// handleTimerFired centralizes dispatch of all app-owned timers by TimerKind and key prefix.
func (c *Core) handleTimerFired(ctx *sync.StepContext, ev *corev1.TimerFiredEvent) []*corev1.Effect {
	if ev == nil || !c.m.sync.ConsumeAppTimer(ev) {
		return nil
	}
	switch ev.Kind {
	case corev1.TimerKind_TIMER_KIND_PUSH_RETRY:
		return c.handlePushRetryTimer(ctx)
	case corev1.TimerKind_TIMER_KIND_SHARED_FILE_RECONNECT:
		if ev.Key == "" {
			return nil
		}
		return c.handleSharedFileReconnectTimer(ctx, ev.Key)
	case corev1.TimerKind_TIMER_KIND_ATTACHMENT_UPLOAD_POLL:
		if ev.Key == "" {
			return nil
		}
		return c.handleUploadPollTimer(ctx, ev.Key)
	case corev1.TimerKind_TIMER_KIND_ATTACHMENT_UPLOAD_RECONNECT:
		if ev.Key == "" {
			return nil
		}
		return c.handleUploadReconnectTimer(ctx, ev.Key)
	case corev1.TimerKind_TIMER_KIND_DRAFT_EXPIRY:
		if ev.Key == "" {
			return nil
		}
		return c.handleDraftExpiryTimer(ctx, ev.Key)
	case corev1.TimerKind_TIMER_KIND_TERMINAL_HISTORY_TIMEOUT:
		if ev.Key == "" {
			return nil
		}
		return c.handleTerminalHistoryTimeout(ctx, ev.Key)
	case corev1.TimerKind_TIMER_KIND_UI_TRANSIENT:
		if ev.Key == "" {
			return nil
		}
		return c.handleUITransientTimer(ctx, ev.Key)
	case corev1.TimerKind_TIMER_KIND_SESSION_STEER_GRACE:
		if ev.Key == "" {
			return nil
		}
		return c.handleSessionSteerGraceTimer(ctx, ev.Key)
	default:
		return nil
	}
}

func (c *Core) handleSessionSteerGraceTimer(ctx *sync.StepContext, sid string) []*corev1.Effect {
	store := c.m.ensureSessionStore()
	ui := store.ensureUI(sid)
	nowMs := c.m.sync.NowMs()
	ui.SteerGraceNextTargetMs = 0
	for reqID, expMs := range ui.SteerVisibleAfterMs {
		if nowMs <= 0 || expMs <= nowMs {
			delete(ui.SteerVisibleAfterMs, reqID)
		}
	}
	for _, og := range ui.Outgoing {
		if og != nil && og.VisibleAfterMs > 0 && (nowMs <= 0 || og.VisibleAfterMs <= nowMs) {
			og.VisibleAfterMs = 0
		}
	}
	var earliest int64
	for _, expMs := range ui.SteerVisibleAfterMs {
		if nowMs > 0 && expMs > nowMs && (earliest == 0 || expMs < earliest) {
			earliest = expMs
		}
	}
	if earliest > 0 {
		ui.SteerGraceNextTargetMs = earliest
		c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_SESSION_STEER_GRACE, sid, earliest-nowMs)
	}
	store.pendingDirty = true
	return nil
}

func (c *Core) handleUITransientTimer(ctx *sync.StepContext, key string) []*corev1.Effect {
	switch key {
	case exitPushUnregisterTimerKey:
		return c.handleExitPushUnregisterTimeout(ctx)
	case connDisconnectTickKey:
		c.m.connTickDirty = true
		return nil
	case connCheckElapsedTickKey:
		c.m.settingsDirty.Settings = true
		return nil
	case usageSkeletonTimerKey:
		c.m.usageSkeletonVisible = true
		c.m.usageDirty = true
		return nil
	case connQualityFlushTimerKey:
		return c.handleConnQuality(connQualityOpSave, nil)
	case notifTapTimerKey:
		return c.handleNotifTapTimeout()
	}

	draftKey, isDraftWrite := strings.CutPrefix(key, draftWriteDebounceTimerPrefix)
	if !isDraftWrite {
		draftKey, isDraftWrite = strings.CutPrefix(key, draftWriteMaxWaitTimerPrefix)
	}
	if isDraftWrite {
		if c.m.attachments == nil || draftKey == "" {
			return nil
		}
		if d := c.m.attachments.drafts[draftKey]; d != nil {
			var effects []*corev1.Effect
			c.settleDraftDebounce(ctx, d, true, &effects)
			return effects
		}
		return nil
	}
	if draftKey, ok := strings.CutPrefix(key, draftNoticeTimerPrefix); ok {
		if c.m.attachments != nil {
			if d := c.m.attachments.drafts[draftKey]; d != nil && d.notice != nil {
				d.notice = nil
				c.markDraftDirty(ctx, d.scope)
			}
		}
		return nil
	}
	if strings.HasPrefix(key, connCheckTimerPrefix) {
		return c.handleConnCheckTimer(ctx, key)
	}
	if id, ok := strings.CutPrefix(key, machineStaleTickPrefix); ok {
		if c.m.settings != nil && c.m.settings.PollFeeds[id] != nil {
			c.m.settingsDirty.MachineStatus = true
		}
		return nil
	}
	if tid, ok := strings.CutPrefix(key, termUIResizedPrefix); ok {
		if h := c.m.termHistories[tid]; h != nil && h.ResizedElsewhere {
			h.ResizedElsewhere = false
			return []*corev1.Effect{c.buildTermHistoryEffect(tid, h, false, nil)}
		}
		return nil
	}
	if tid, ok := strings.CutPrefix(key, termUIReopenPrefix); ok {
		return c.handleTermUIReopenTimer(ctx, tid)
	}
	if tid, ok := strings.CutPrefix(key, termUIStablePrefix); ok {
		return c.handleTermUIStableTimer(tid)
	}
	if tid, ok := strings.CutPrefix(key, termUISeedPrefix); ok {
		return c.handleTermUISeedTimer(ctx, tid)
	}
	if strings.HasPrefix(key, "direct:") {
		if c.m.settings != nil {
			var id string
			var me *screens.MachineSettingsExtra
			if rest, ok := strings.CutPrefix(key, directTryingPrefix); ok {
				if id, me = rest, c.m.settings.Machines[rest]; me != nil {
					me.DirectTrying = false
				}
			} else if rest, ok := strings.CutPrefix(key, directCooldownPrefix); ok {
				if id, me = rest, c.m.settings.Machines[rest]; me != nil {
					me.DirectCooldown = false
				}
			} else if rest, ok := strings.CutPrefix(key, directPollPrefix); ok {
				if id, me = rest, c.m.settings.Machines[rest]; me != nil {
					if me.DirectPoll = false; me.DirectOpen {
						c.m.sync.RefreshDirectDiagnostics(ctx, id)
					}
				}
			}
			if me != nil {
				c.reconcileOneDirectSheet(ctx, id, me)
				c.m.stateDirty |= domDirectSheet
			}
		}
		return nil
	}

	store := c.m.ensureSessionStore()
	if strings.HasPrefix(key, sessionApprovalDeadlinePrefix) || strings.HasPrefix(key, sessionApprovalUrgentPrefix) {
		if sid, ok := strings.CutPrefix(key, sessionApprovalDeadlinePrefix); ok {
			if ui := store.uiBySession[sid]; ui != nil {
				ui.ApprovalDeadlineTargetMs = 0
			}
			store.pendingDirty = true
		} else if sid, ok := strings.CutPrefix(key, sessionApprovalUrgentPrefix); ok {
			if ui := store.uiBySession[sid]; ui != nil {
				ui.ApprovalUrgentTargetMs = 0
			}
			store.pendingDirty = true
		}
		c.reconcileApprovalDeadlines(ctx)
		return nil
	}
	if sid, ok := strings.CutPrefix(key, sessionToolTickPrefix); ok {
		c.m.toolTickDirty = true
		if c.effectiveVisibleSessionID() == sid {
			store.pendingDirty = true
		}
		return nil
	}
	if sid, ok := strings.CutPrefix(key, sessionOpeningTimerPrefix); ok {
		if ui := store.uiBySession[sid]; ui != nil && ui.OpeningWaiting && store.isActive(sid) {
			switch ui.OpeningStage {
			case corev1.SessionOpeningStage_SESSION_OPENING_STAGE_HIDDEN:
				ui.OpeningStage = corev1.SessionOpeningStage_SESSION_OPENING_STAGE_PLACEHOLDER
				c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, key, sessionOpeningSlowMs-sessionOpeningPlaceholderMs)
				store.pendingDirty = true
			case corev1.SessionOpeningStage_SESSION_OPENING_STAGE_PLACEHOLDER:
				ui.OpeningStage = corev1.SessionOpeningStage_SESSION_OPENING_STAGE_SLOW
				store.pendingDirty = true
			}
		}
		return nil
	}
	if sid, ok := strings.CutPrefix(key, sessionExtTimerKeyPrefix); ok {
		if ui := store.uiBySession[sid]; ui != nil && ui.ExternalResolution != nil {
			ui.ExternalResolution = nil
			store.pendingDirty = true
		}
	}
	return nil
}
