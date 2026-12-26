package app

import (
	"slices"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

// ---- Exit Flow (Two-Phase Storage Re-Read Risk Check + Push Unregister + In-Place Reset) ----

func (c *Core) classifyExitRisk(advice *security.ExitAdvice, status *corev1.SecurityWorkflowStatus, checkFailed bool, intent corev1.ExitIntentKind) screens.ExitRisk {
	if checkFailed && intent == corev1.ExitIntentKind_EXIT_INTENT_KIND_SETUP_RESET {
		return screens.ExitRiskCorruptForceReset
	}
	if status != nil && status.Bootstrap == corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_PENDING_REGISTRATION {
		return screens.ExitRiskUnfinishedJoin
	}
	if advice != nil {
		if advice.Unresolved {
			return screens.ExitRiskUnresolvedSecurityOp
		}
		if advice.Authority {
			return screens.ExitRiskOnlyManager
		}
	}
	return screens.ExitRiskOrdinaryMember
}

func (c *Core) handleExitRequest(ctx *sync.StepContext, act *corev1.ExitRequestAction) []*corev1.Effect {
	if act == nil || act.Intent == corev1.ExitIntentKind_EXIT_INTENT_KIND_NONE {
		return nil
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	if ui.DeleteAccountBusy || ui.Exit.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CHECKING || ui.Exit.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING {
		return nil
	}
	srv := strings.TrimSpace(act.Server)
	if srv == "" {
		srv = c.m.sync.SecurityEngine().EffectiveServer()
	}
	if srv == "" && ui.Status != nil {
		srv = ui.Status.Server
	}
	if srv == "" {
		srv = ui.RetainedServer
	}
	ui.Exit = screens.SecurityExitState{
		Intent:         act.Intent,
		Step:           corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CHECKING,
		Server:         srv,
		PreserveServer: srv,
	}
	sc.dirty.ExitConfirm = true
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowCheckExitAdvice},
		func(ctx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
			if ui.DeleteAccountBusy || ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CHECKING {
				return nil
			}
			sc.dirty.ExitConfirm = true
			if !res.Ok && ui.Exit.Intent != corev1.ExitIntentKind_EXIT_INTENT_KIND_SETUP_RESET {
				ui.Exit.Step, ui.Exit.ErrorText = corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED, errTxt
				return nil
			}
			risk := c.classifyExitRisk(res.ExitAdvice, ui.Status, !res.Ok, ui.Exit.Intent)
			ui.Exit.Risk = risk
			if res.ExitAdvice != nil {
				ui.Exit.AdviceMessage = res.ExitAdvice.MessageText
			}
			if ui.Exit.Intent == corev1.ExitIntentKind_EXIT_INTENT_KIND_REJOIN_PAIRING && risk == screens.ExitRiskOrdinaryMember {
				return c.beginExitExecution(ctx)
			}
			ui.Exit.Step = corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM
			return nil
		})
	return nil
}

func (c *Core) handleExitConfirm(ctx *sync.StepContext, act *corev1.ExitConfirmAction) []*corev1.Effect {
	if act == nil {
		return nil
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	if ui.DeleteAccountBusy {
		return nil
	}
	if !act.Confirm {
		if ui.Exit.Step == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING {
			return nil
		}
		if ui.Exit.SecurityCleared {
			return c.executeInPlaceExitReset(ctx, ui.Exit.Intent, ui.Exit.PreserveServer)
		}
		ui.Exit = screens.SecurityExitState{Step: corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CLOSED}
		sc.dirty.ExitConfirm = true
		return nil
	}
	fromStep := ui.Exit.Step
	if fromStep != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM &&
		fromStep != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED {
		return nil
	}
	if ui.Exit.SecurityCleared {
		ui.Exit.Step, ui.Exit.ErrorText, sc.dirty.ExitConfirm = corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING, nil, true
		return c.emitExitClearAccountCaches()
	}
	if ui.Exit.Intent == corev1.ExitIntentKind_EXIT_INTENT_KIND_SETUP_RESET {
		if fromStep == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED && !ui.Exit.Confirmed {
			ui.Exit.ErrorText, ui.Exit.Step, sc.dirty.ExitConfirm = nil, corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM, true
			return nil
		}
		return c.beginExitExecution(ctx)
	}
	ui.Exit.Step, ui.Exit.ErrorText, sc.dirty.ExitConfirm = corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CHECKING, nil, true
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowCheckExitAdvice},
		func(ctx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
			if ui.DeleteAccountBusy || ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CHECKING {
				return nil
			}
			sc.dirty.ExitConfirm = true
			if !res.Ok {
				ui.Exit.Step, ui.Exit.ErrorText = corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED, errTxt
				return nil
			}
			nextRisk := c.classifyExitRisk(res.ExitAdvice, ui.Status, false, ui.Exit.Intent)
			if res.ExitAdvice != nil {
				ui.Exit.AdviceMessage = res.ExitAdvice.MessageText
			}
			if (fromStep == corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED && !ui.Exit.Confirmed) || nextRisk != ui.Exit.Risk {
				ui.Exit.Risk, ui.Exit.Confirmed, ui.Exit.Step = nextRisk, false, corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_AWAITING_CONFIRM
				return nil
			}
			return c.beginExitExecution(ctx)
		})
	return nil
}

func unregisterPushEffect(opID uint64) []*corev1.Effect {
	return []*corev1.Effect{{
		Domain: &corev1.Effect_Security{Security: &corev1.SecurityEffect{Effect: &corev1.SecurityEffect_UnregisterPushOnExit{
			UnregisterPushOnExit: &corev1.UnregisterPushOnExitEffect{
				OpId: opID,
			},
		}}},
	}}
}

func (c *Core) exitPushUnregisterMode() corev1.ExitPushUnregisterMode {
	if c.clientCfg == nil {
		return corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_LOCAL_ONLY
	}
	return c.clientCfg.exitPushUnregisterMode
}

func (c *Core) exitPushNeedsRelayRPC() bool {
	mode := c.exitPushUnregisterMode()
	return mode == corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_WEB_PUSH ||
		mode == corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_FCM
}

func (c *Core) emitExitPushRelayRPC(ctx *sync.StepContext, srv, tok string) {
	if tok == "" {
		return
	}
	ui := &c.m.ensureSec().ui
	switch c.exitPushUnregisterMode() {
	case corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_WEB_PUSH:
		reqBytes, _ := proto.Marshal(&v1.SetPushSubscriptionRequest{})
		ui.Exit.PushRpcOpID = c.m.sync.StartExitPushUnregister(
			ctx, srv, tok,
			corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_SUBSCRIPTION,
			reqBytes,
			exitPushUnregisterTimeoutMs,
		)
	case corev1.ExitPushUnregisterMode_EXIT_PUSH_UNREGISTER_MODE_FCM:
		reqBytes, _ := proto.Marshal(&v1.SetPushTargetRequest{Type: v1.PushType_PUSH_TYPE_FCM})
		ui.Exit.PushRpcOpID = c.m.sync.StartExitPushUnregister(
			ctx, srv, tok,
			corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_TARGET,
			reqBytes,
			exitPushUnregisterTimeoutMs,
		)
	}
}

func (c *Core) beginExitExecution(ctx *sync.StepContext) []*corev1.Effect {
	sc := c.m.ensureSec()
	ui := &sc.ui
	ui.Exit.Confirmed, ui.Exit.Step, ui.Exit.ErrorText, sc.dirty.ExitConfirm = true, corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING, nil, true
	c.m.sync.SetDeviceMetaUpdatesPaused(true)

	srv := ui.Exit.Server
	if srv == "" {
		srv = c.m.sync.SecurityEngine().EffectiveServer()
	}
	if srv != "" {
		pushOpID := c.allocSecEffectOpID()
		ui.Exit.PushOpID = pushOpID
		ui.Exit.PushRpcOpID = 0
		ui.Exit.PushSyncOpID = 0
		c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, exitPushUnregisterTimerKey, exitPushUnregisterTimeoutMs)
		if c.exitPushNeedsRelayRPC() {
			tok := c.m.sync.SecurityEngine().CachedAuthToken()
			if tok == "" && ui.Status != nil && ui.Status.DeviceId != "" {
				ui.Exit.PushSyncOpID = pushOpID
				c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowSyncNow},
					func(cbCtx *sync.StepContext, _ *security.WorkflowResult, _ *corev1.Text) []*corev1.Effect {
						if ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING || ui.Exit.PushSyncOpID != pushOpID {
							return nil
						}
						ui.Exit.PushSyncOpID = 0
						c.emitExitPushRelayRPC(cbCtx, srv, c.m.sync.SecurityEngine().CachedAuthToken())
						c.maybeFinishExitPushUnregister(cbCtx)
						return nil
					})
			} else {
				c.emitExitPushRelayRPC(ctx, srv, tok)
			}
		}
		// Always emit local push unregistration immediately so offline SyncNow
		// timeouts never leave local browser/FCM push subscriptions registered.
		return unregisterPushEffect(pushOpID)
	}
	c.proceedExitClearSecurity(ctx)
	return nil
}

func (c *Core) maybeFinishExitPushUnregister(ctx *sync.StepContext) {
	ui := &c.m.ensureSec().ui
	if ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING {
		return
	}
	if ui.Exit.PushOpID != 0 || ui.Exit.PushRpcOpID != 0 || ui.Exit.PushSyncOpID != 0 {
		return
	}
	c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, exitPushUnregisterTimerKey)
	if ui.Exit.SkipClearSecurity {
		if ui.Exit.CacheOpID == 0 {
			ctx.Raw = append(ctx.Raw, c.executeInPlaceExitReset(ctx, ui.Exit.Intent, ui.Exit.PreserveServer)...)
		}
		return
	}
	c.proceedExitClearSecurity(ctx)
}

func (c *Core) handlePushUnregistered(ctx *sync.StepContext, ev *corev1.PushUnregisteredEvent) []*corev1.Effect {
	ui := &c.m.ensureSec().ui
	if ev == nil || ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING || ui.Exit.PushOpID == 0 || ui.Exit.PushOpID != ev.OpId {
		return nil
	}
	ui.Exit.PushOpID = 0
	c.maybeFinishExitPushUnregister(ctx)
	return nil
}

func (c *Core) handleExitPushRpcDone(ctx *sync.StepContext, opID uint64) {
	ui := &c.m.ensureSec().ui
	if opID == 0 || ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING || ui.Exit.PushRpcOpID == 0 || ui.Exit.PushRpcOpID != opID {
		return
	}
	ui.Exit.PushRpcOpID = 0
	c.maybeFinishExitPushUnregister(ctx)
}

func (c *Core) handleExitPushUnregisterTimeout(ctx *sync.StepContext) []*corev1.Effect {
	ui := &c.m.ensureSec().ui
	if ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING || (ui.Exit.PushOpID == 0 && ui.Exit.PushRpcOpID == 0 && ui.Exit.PushSyncOpID == 0) {
		return nil
	}
	if ui.Exit.PushRpcOpID != 0 {
		c.m.sync.CancelExitPushUnregister(ctx, ui.Exit.PushRpcOpID)
		ui.Exit.PushRpcOpID = 0
	}
	ui.Exit.PushOpID = 0
	ui.Exit.PushSyncOpID = 0
	if ui.Exit.SkipClearSecurity {
		if ui.Exit.CacheOpID == 0 {
			return c.executeInPlaceExitReset(ctx, ui.Exit.Intent, ui.Exit.PreserveServer)
		}
		return nil
	}
	c.proceedExitClearSecurity(ctx)
	return nil
}

func (c *Core) emitExitClearAccountCaches() []*corev1.Effect {
	ui := &c.m.ensureSec().ui
	cacheOpID := c.allocSecEffectOpID()
	ui.Exit.CacheOpID = cacheOpID
	var out []*corev1.Effect
	if ui.Exit.PreserveServer != "" {
		out = append(out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_PersistLastServer{PersistLastServer: &corev1.PersistLastServerEffect{Server: ui.Exit.PreserveServer}}}))
	}
	return append(out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_ClearAccountCaches{ClearAccountCaches: &corev1.ClearAccountCachesEffect{OpId: cacheOpID, PreserveServer: ui.Exit.PreserveServer}}}))
}

func (c *Core) proceedExitClearSecurity(ctx *sync.StepContext) {
	sc := c.m.ensureSec()
	ui := &sc.ui
	c.m.sync.InvalidateAccountAuthForExit(ctx)
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowClearSecurity},
		func(_ *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
			sc.dirty.ExitConfirm = true
			if !res.Ok {
				c.m.sync.ResumeAccountAuthAfterFailedExit()
				ui.Exit.Step, ui.Exit.ErrorText = corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED, errTxt
				return nil
			}
			ui.Exit.SecurityCleared = true
			return c.emitExitClearAccountCaches()
		})
}

func (c *Core) handleDeleteAccount(ctx *sync.StepContext, act *corev1.DeleteAccountAction) []*corev1.Effect {
	if act == nil {
		return nil
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	if act.ClearError {
		if !ui.DeleteAccountBusy && ui.DeleteAccountError != nil {
			ui.DeleteAccountError = nil
			sc.dirty.AccountSecurity = true
		}
		return nil
	}
	if c.isExitOrDeleteInProgress() || ui.SecBusy || ui.HandoffBusy || ui.AddBusy {
		return nil
	}
	if extra := c.m.settings; extra != nil && (extra.DeviceAction.IsBusy() || extra.RenameSaving) {
		return nil
	}
	if c.m.sync.IsDemoMode() {
		ui.DeleteAccountError = text.Msg(text.KeyErrorsThisDeviceSSecurityStateCouldNotBeVerified)
		sc.dirty.AccountSecurity = true
		return nil
	}
	if ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CLOSED {
		ui.Exit = screens.SecurityExitState{Step: corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_CLOSED}
		sc.dirty.ExitConfirm = true
	}
	srv := c.m.sync.SecurityEngine().EffectiveServer()
	if srv == "" && ui.Status != nil {
		srv = ui.Status.Server
	}
	ui.DeleteAccountBusy = true
	ui.DeleteAccountError = nil
	c.m.sync.SetDeviceMetaUpdatesPaused(true)
	sc.dirty.AccountSecurity = true
	c.runSecOp(ctx, security.WorkflowRequest{Kind: security.WorkflowDeleteAccount},
		func(cbCtx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
			sc.dirty.AccountSecurity = true
			if !res.Ok {
				ui.DeleteAccountBusy = false
				ui.DeleteAccountError = errTxt
				c.m.sync.SetDeviceMetaUpdatesPaused(false)
				return nil
			}
			// WorkflowDeleteAccount has already deleted the relay account and cleared local
			// security storage; stop sync, live streams, timers, and machine polls FIRST so
			// nothing can write back old-account caches during the push-unregister window,
			// then emit ClearAccountCachesEffect in parallel with local push unregistration.
			// Both must settle before executeInPlaceExitReset runs.
			c.stopConnCheck(cbCtx, true)
			pollCancels := c.cancelActiveMachinePolls()
			c.m.sync.StopAllForLogout(cbCtx)
			c.m.visibleSessionStack = nil
			c.m.visibleSessionID = ""
			ui.Exit = screens.SecurityExitState{
				Intent:            corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT,
				Step:              corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING,
				Server:            srv,
				PreserveServer:    srv,
				SkipClearSecurity: true,
			}
			out := make([]*corev1.Effect, 0, len(pollCancels)+3)
			out = append(out, pollCancels...)
			out = append(out, c.emitExitClearAccountCaches()...)
			if srv != "" {
				pushOpID := c.allocSecEffectOpID()
				ui.Exit.PushOpID = pushOpID
				c.m.sync.ScheduleAppTimer(cbCtx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, exitPushUnregisterTimerKey, exitPushUnregisterTimeoutMs)
				out = append(out, unregisterPushEffect(pushOpID)...)
			}
			return out
		})
	return nil
}

func (c *Core) handleAccountCachesCleared(ctx *sync.StepContext, ev *corev1.AccountCachesClearedEvent) []*corev1.Effect {
	sc := c.m.ensureSec()
	ui := &sc.ui
	if ev == nil || ui.Exit.Step != corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_EXECUTING || ui.Exit.CacheOpID == 0 || ui.Exit.CacheOpID != ev.OpId {
		return nil
	}
	ui.Exit.CacheOpID = 0
	// On the DeleteAccount path (SkipClearSecurity=true), the server account is already
	// permanently deleted and local security keys are already cleared, so retrying local
	// cache cleanup has no recovery value; intentionally proceed with in-place reset even
	// when ev.Error is non-empty.
	if ev.Error != "" && !ui.Exit.SkipClearSecurity {
		ui.Exit.Step, ui.Exit.ErrorText, sc.dirty.ExitConfirm = corev1.ExitConfirmStep_EXIT_CONFIRM_STEP_FAILED, text.Msg(text.KeyErrorsCommandFailed), true
		return nil
	}
	if ui.Exit.SkipClearSecurity && (ui.Exit.PushOpID != 0 || ui.Exit.PushRpcOpID != 0 || ui.Exit.PushSyncOpID != 0) {
		return nil
	}
	return c.executeInPlaceExitReset(ctx, ui.Exit.Intent, ui.Exit.PreserveServer)
}

func (c *Core) handleExternalLogout(ctx *sync.StepContext) []*corev1.Effect {
	return c.executeInPlaceExitReset(ctx, corev1.ExitIntentKind_EXIT_INTENT_KIND_LEAVE_ACCOUNT, "")
}

// executeInPlaceExitReset stops sync, cancels every active timer/stream/direct route,
// discards the old Model completely while preserving monotonic op_id counters, and
// re-initializes Core in place into ONBOARDING with non-account client config preserved.
func (c *Core) executeInPlaceExitReset(ctx *sync.StepContext, intent corev1.ExitIntentKind, preserveServer string) []*corev1.Effect {
	c.stopConnCheck(ctx, true)
	pollCancels := c.cancelActiveMachinePolls()
	c.m.sync.StopAllForLogout(ctx)
	stopEffects := make([]*corev1.Effect, 0, len(ctx.Raw)+len(pollCancels))
	stopEffects = append(stopEffects, ctx.Raw...)
	stopEffects = append(stopEffects, pollCancels...)
	ctx.Raw = nil
	ctx.Settled = nil

	nowMs := c.m.sync.NowMs()
	monoMs := c.m.sync.MonoMs()
	cal := c.m.sync.Calendar()
	uiLocale := c.m.state.UILocale
	fg := c.m.sync.SecurityEngine().IsForeground()
	netAvail, netSig := c.m.sync.NetworkState()
	c.nextSyncOpSeq = max(c.nextSyncOpSeq, c.m.sync.NextOpSeq())
	c.nextRelayOpSeq = max(c.nextRelayOpSeq, c.m.sync.NextRelayOpSeq())
	c.nextLegSeq = max(c.nextLegSeq, c.m.sync.NextLegSeq())
	c.nextSecOpID = max(c.nextSecOpID, c.m.sync.SecurityEngine().NextOpID())
	c.nextTimerSeq = max(c.nextTimerSeq, c.m.sync.NextTimerSeq())
	c.nextDirectSendSeq = max(c.nextDirectSendSeq, c.m.sync.NextDirectSendSeq())
	tc := c.m.sync.TransportCounters()
	c.nextPCID = max(c.nextPCID, tc.NextPCID)
	c.nextTransportAgreeOp = max(c.nextTransportAgreeOp, tc.NextAgreeOp)
	c.nextTransportSignOp = max(c.nextTransportSignOp, tc.NextSignOp)
	c.nextTicketID = max(c.nextTicketID, tc.NextTicketID)
	c.nextTransportRound = max(c.nextTransportRound, tc.NextRound)
	c.nextScheduleCacheOpID = max(c.nextScheduleCacheOpID, c.m.nextScheduleCacheOpID)
	if c.m.attachments != nil {
		c.nextAttOpID = max(c.nextAttOpID, c.m.attachments.nextOpID)
	}
	if c.m.sharedFiles != nil {
		c.nextSFOpID = max(c.nextSFOpID, c.m.sharedFiles.nextOpID)
	}
	if c.m.settings != nil {
		c.nextPushApplyOpID = max(c.nextPushApplyOpID, c.m.settings.NextPushApplyOpID)
		c.nextDirectPrefOpID = max(c.nextDirectPrefOpID, c.m.settings.NextDirectPrefOpID)
	}

	c.initModel()
	if nowMs > 0 || monoMs > 0 {
		months := make([]*corev1.MonthStart, 0, len(cal.Months))
		for _, m := range cal.Months {
			months = append(months, &corev1.MonthStart{Year: m.Year, Month: m.Month, StartMs: m.StartMs})
		}
		tzAtMs := make([]int64, len(cal.TZTransitions))
		tzOffsets := make([]int32, len(cal.TZTransitions))
		for i, tr := range cal.TZTransitions {
			tzAtMs[i], tzOffsets[i] = tr.AtMs, tr.OffsetMinutes
		}
		c.m.sync.HandleEvent(&corev1.Event{
			NowMs:  nowMs,
			MonoMs: monoMs,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
				ClockUpdated: &corev1.LocalCalendar{
					NowMs:                     nowMs,
					TodayStartMs:              cal.TodayStartMs,
					YesterdayStartMs:          cal.YesterdayStartMs,
					WeekStartMs:               cal.WeekStartMs,
					NowYear:                   int32(cal.NowYear),
					Months:                    months,
					Timezone:                  cal.Timezone,
					TzOffsetMinutes:           cal.UTCOffsetMinutes,
					HasTzOffset:               cal.HasUTCOffset,
					DayStartsMs:               slices.Clone(cal.DayStartsMs),
					TzTransitionAtMs:          tzAtMs,
					TzTransitionOffsetMinutes: tzOffsets,
				},
			}}},
		})
	}
	c.applyRuntimeConfigToModel(uiLocale, fg, netAvail, netSig)

	sc := c.m.ensureSec()
	ui := &sc.ui
	ui.Initialized = true
	ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING
	defaultSrv := preserveServer
	if defaultSrv == "" && c.clientCfg != nil {
		defaultSrv = c.clientCfg.defaultServer
	}
	ui.EntryDefaultServer, ui.CreateServerInput, ui.JoinServerInput, ui.RecServerInput = defaultSrv, defaultSrv, defaultSrv, defaultSrv
	if intent == corev1.ExitIntentKind_EXIT_INTENT_KIND_REJOIN_PAIRING {
		ui.Mode = corev1.OnboardingMode_ONBOARDING_MODE_JOIN
	} else {
		ui.Mode = corev1.OnboardingMode_ONBOARDING_MODE_ENTRY
	}
	sc.lastRuntimeEmitted, sc.lastRuntimeActive, sc.lastRuntimeRemoved = true, false, false
	sc.dirty.markAll()

	out := make([]*corev1.Effect, 0, len(stopEffects)+2)
	out = append(out, stopEffects...)
	out = append(out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_AccountRuntimeChanged{
		AccountRuntimeChanged: &corev1.AccountRuntimeChangedEffect{Server: defaultSrv},
	}}),
	)
	return out
}
