package app

import (
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

// ---- Security Completion & Effect Routing ----

func (c *Core) processSecurityEffects(
	effects []*corev1.Effect,
	_ map[uint64]security.WorkflowMeta,
	bootErr security.BootstrapErrorMeta,
	nowMs int64,
	secOut *sync.StepResult,
) []*corev1.Effect {
	if c.m.sec == nil {
		if secEng := c.m.sync.SecurityEngine(); secEng != nil && secEng.HasWorkflowResults() {
			secEng.DrainWorkflowResults()
		}
		return effects
	}

	out := make([]*corev1.Effect, 0, len(effects))
	queue := effects
	for pass := 0; pass < 16 && (len(queue) > 0 || c.m.sync.SecurityEngine().HasWorkflowResults() || (c.m.sec != nil && c.m.sec.refreshDevicesRequested)); pass++ {
		if c.m.sec != nil && c.m.sec.refreshDevicesRequested {
			c.m.sec.refreshDevicesRequested = false
			prev, stepCtx := c.m.sync.BeginStep()
			c.m.sync.RefreshDevices(stepCtx, true)
			stepRes := c.m.sync.EndStep(prev, stepCtx)
			if secOut != nil {
				secOut.Merge(sync.StepResult{
					Dirty:                stepRes.Dirty,
					Settled:              stepRes.Settled,
					RemovedSessions:      stepRes.RemovedSessions,
					RemovedMachines:      stepRes.RemovedMachines,
					DemoSessionsReplaced: stepRes.DemoSessionsReplaced,
					DemoMachinesReplaced: stepRes.DemoMachinesReplaced,
				})
			}
			if len(stepRes.Effects) > 0 {
				c.decorateEffects(stepRes.Effects, stepRes.SecurityWorkflowMeta, stepRes.SecurityNotifyOutcomes, stepRes.SecurityBootstrapError, nowMs)
				queue = append(queue, stepRes.Effects...)
			}
		}

		var nextQueue []*corev1.Effect
		for _, res := range c.m.sync.SecurityEngine().DrainWorkflowResults() {
			sc := c.m.sec
			if sc == nil {
				continue
			}
			onDone, ok := sc.pendingActions[res.ID]
			if !ok {
				continue
			}
			delete(sc.pendingActions, res.ID)
			curBootErr := c.m.sync.SecurityEngine().BootstrapError()
			if curBootErr.Reason == security.WorkflowReasonNone && curBootErr.Raw == "" {
				curBootErr = bootErr
			}
			errTxt := screens.DecorateWorkflowResult(&res, curBootErr, nowMs)
			if res.Status != nil {
				sc.ui.Status = res.Status
			}
			prev, stepCtx := c.m.sync.BeginStep()
			extra := onDone(stepCtx, &res, errTxt)
			stepRes := c.m.sync.EndStep(prev, stepCtx)
			if secOut != nil {
				secOut.Merge(sync.StepResult{
					Dirty:                stepRes.Dirty,
					Settled:              stepRes.Settled,
					RemovedSessions:      stepRes.RemovedSessions,
					RemovedMachines:      stepRes.RemovedMachines,
					DemoSessionsReplaced: stepRes.DemoSessionsReplaced,
					DemoMachinesReplaced: stepRes.DemoMachinesReplaced,
				})
			}
			if len(stepRes.Effects) > 0 {
				c.decorateEffects(stepRes.Effects, stepRes.SecurityWorkflowMeta, stepRes.SecurityNotifyOutcomes, stepRes.SecurityBootstrapError, nowMs)
				nextQueue = append(nextQueue, stepRes.Effects...)
			}
			if len(extra) > 0 {
				c.decorateEffects(extra, stepRes.SecurityWorkflowMeta, stepRes.SecurityNotifyOutcomes, stepRes.SecurityBootstrapError, nowMs)
				nextQueue = append(nextQueue, extra...)
			}
		}

		for _, eff := range queue {
			if eff == nil {
				continue
			}
			switch k := eff.GetSecurity().GetEffect().(type) {
			case *corev1.SecurityEffect_SecurityStatusChanged:
				if k.SecurityStatusChanged != nil && k.SecurityStatusChanged.Status != nil {
					c.onSecurityStatusUpdated(k.SecurityStatusChanged.Status, &nextQueue)
				}
			case *corev1.SecurityEffect_SecurityWorkflowResult:
				if res := k.SecurityWorkflowResult; res != nil && res.Status != nil {
					c.onSecurityStatusUpdated(res.Status, &nextQueue)
				}
			}
			out = append(out, eff)
		}
		queue = nextQueue
	}
	if len(queue) > 0 {
		out = append(out, queue...)
	}
	if secEng := c.m.sync.SecurityEngine(); secEng != nil && secEng.HasWorkflowResults() {
		secEng.DrainWorkflowResults()
	}

	if sc := c.m.sec; sc != nil && c.reconcileAppRootFromSync(&out) {
		sc.dirty.AppRoot = true
	}
	return out
}

func (c *Core) onSecurityStatusUpdated(st *corev1.SecurityWorkflowStatus, emit *[]*corev1.Effect) {
	if st == nil {
		return
	}
	sc := c.m.ensureSec()
	ui := &sc.ui
	ui.Status = st
	if ui.Stage == corev1.AppRootStage_APP_ROOT_STAGE_READY && (st.Removed || st.Bootstrap == corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_REMOVED) {
		ui.Stage, ui.RemovalVerified = corev1.AppRootStage_APP_ROOT_STAGE_REMOVED, true
		c.emitRuntimeChangedIfNeeded(emit, false, true, st.Server, st.DeviceId, st.AccountId, false)
	}
	sc.dirty.AppRoot, sc.dirty.Onboarding, sc.dirty.AccountSecurity, sc.dirty.Handoff = true, true, true, true
	if ui.AddOpen {
		sc.dirty.AddDevice = true
	}
}

func (c *Core) buildDemoAppRoot() *corev1.AppRootViewModel {
	snap := c.m.sync.SecuritySnapshot()
	removed := c.m.sync.SyncRemoved()
	server := "https://ra.example.com"
	vm := &corev1.AppRootViewModel{
		Stage:             corev1.AppRootStage_APP_ROOT_STAGE_READY,
		Server:            server,
		DeviceId:          snap.SelfDeviceID,
		AccountId:         snap.SelfDeviceID,
		IsManager:         snap.IsManager,
		ShellRequirements: screens.CoreShellRequirements(),
	}
	if removed {
		vm.Stage = corev1.AppRootStage_APP_ROOT_STAGE_REMOVED
		vm.Removed = screens.BuildRemovedDeviceView(true, server, false, false, nil)
	}
	return vm
}

func (c *Core) reconcileAppRootFromSync(emit *[]*corev1.Effect) bool {
	sc := c.m.ensureSec()
	ui := &sc.ui
	if !ui.Initialized {
		return false
	}
	syncRemoved := c.m.sync.SyncRemoved()
	if ui.Stage == corev1.AppRootStage_APP_ROOT_STAGE_READY && syncRemoved {
		ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_REMOVED
		if ui.Status != nil && ui.Status.Removed {
			ui.RemovalVerified = true
		}
		var srv, devID, accID string
		if ui.Status != nil {
			srv, devID, accID = ui.Status.Server, ui.Status.DeviceId, ui.Status.AccountId
		}
		c.emitRuntimeChangedIfNeeded(emit, false, true, srv, devID, accID, false)
		return true
	}
	if ui.Stage == corev1.AppRootStage_APP_ROOT_STAGE_REMOVED && !ui.RemovalVerified && !syncRemoved {
		ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_READY
		var srv, devID, accID string
		var needsRot bool
		if ui.Status != nil {
			srv, devID, accID, needsRot = ui.Status.Server, ui.Status.DeviceId, ui.Status.AccountId, ui.Status.NeedsRecoveryCodeRotation
		}
		c.emitRuntimeChangedIfNeeded(emit, true, false, srv, devID, accID, needsRot)
		return true
	}
	return false
}

func (c *Core) emitRuntimeChangedIfNeeded(emit *[]*corev1.Effect, active, removed bool, server, deviceID, accountID string, needsRotation bool) {
	sc := c.m.ensureSec()
	if sc.lastRuntimeEmitted &&
		sc.lastRuntimeActive == active &&
		sc.lastRuntimeRemoved == removed &&
		sc.lastRuntimeDeviceID == deviceID &&
		sc.lastRuntimeServer == server {
		return
	}
	sc.lastRuntimeEmitted, sc.lastRuntimeActive, sc.lastRuntimeRemoved = true, active, removed
	sc.lastRuntimeDeviceID, sc.lastRuntimeServer = deviceID, server
	*emit = append(*emit, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_AccountRuntimeChanged{
		AccountRuntimeChanged: &corev1.AccountRuntimeChangedEffect{
			Active:                active,
			Removed:               removed,
			Server:                server,
			DeviceId:              deviceID,
			AccountId:             accountID,
			NeedsRecoveryRotation: needsRotation,
		},
	}}),
	)
}

func (c *Core) enterReadyAccount(ctx *sync.StepContext, st *corev1.SecurityWorkflowStatus, adopted *security.AccountAdopted) []*corev1.Effect {
	sc := c.m.ensureSec()
	ui := &sc.ui
	if st == nil && adopted != nil {
		st = c.m.sync.SecurityEngine().BuildWorkflowStatus()
		if st == nil {
			st = &corev1.SecurityWorkflowStatus{Bootstrap: corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_READY}
		}
	}
	var srv, devID, accID string
	var needsRot bool
	if st != nil {
		srv, devID, accID, needsRot = st.Server, st.DeviceId, st.AccountId, st.NeedsRecoveryCodeRotation
	}
	if adopted != nil {
		if adopted.Server != "" {
			srv = adopted.Server
		}
		if adopted.DeviceId != "" {
			devID = adopted.DeviceId
		}
		if adopted.AccountId != "" {
			accID = adopted.AccountId
		}
		needsRot = needsRot || adopted.NeedsRecoveryRotation
		if st != nil {
			st.Server, st.DeviceId, st.AccountId, st.NeedsRecoveryCodeRotation = srv, devID, accID, needsRot
		}
	}
	if st != nil {
		ui.Status = st
	}
	ui.Stage, ui.RemovalVerified = corev1.AppRootStage_APP_ROOT_STAGE_READY, false
	ui.CreateBusy, ui.CreateRecoveryCode, ui.CreateMissingCodeAck = false, "", false
	ui.JoinBusy, ui.JoinPendingRegistration, ui.JoinRegistering, ui.JoinPairingID = false, false, false, ""
	ui.RecBusy, ui.RecNewCode = false, ""
	sc.dirty.markAll()

	if st != nil && st.PendingOp != nil && st.PendingOp.HasDelivery && c.m.sync.SecurityEngine().IsForeground() {
		c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StartInitiatorDeliveryPoll(c.m.sync.NowMs(), st.PendingOp.DeliveryPairingId))
	}
	var out []*corev1.Effect
	if st != nil {
		out = append(out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_SecurityStatusChanged{SecurityStatusChanged: &corev1.SecurityStatusChangedEffect{Status: st}}}))
	}
	if srv != "" {
		out = append(out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_PersistLastServer{PersistLastServer: &corev1.PersistLastServerEffect{Server: srv}}}))
	}
	c.emitRuntimeChangedIfNeeded(&out, true, false, srv, devID, accID, needsRot)
	return out
}

func (c *Core) landInEmptyOnboarding(ctx *sync.StepContext, existingRepair bool, existingServer string) {
	sc := c.m.ensureSec()
	ui := &sc.ui
	ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_ONBOARDING
	ui.JoinExistingRepair, ui.JoinExistingServer = existingRepair, existingServer
	if p := sc.initialPair; p != nil {
		sc.initialPair = nil
		ui.Mode = corev1.OnboardingMode_ONBOARDING_MODE_JOIN
		applyParsedPairLink(ui, p)
		c.startJoinPairing(ctx)
		return
	}
	if existingRepair && existingServer != "" {
		ui.Mode, ui.JoinServerInput = corev1.OnboardingMode_ONBOARDING_MODE_JOIN, existingServer
		return
	}
	ui.Mode = corev1.OnboardingMode_ONBOARDING_MODE_ENTRY
}

func (c *Core) syncRecoveryPhase(ctx *sync.StepContext, res *security.WorkflowResult) {
	ui := &c.m.ensureSec().ui
	var po *corev1.SecurityPendingOpSummary
	if res.Status != nil {
		po = res.Status.PendingOp
	}
	if res.Recovery != nil && res.Recovery.ReadyMs > 0 {
		ui.RecReadyMs = res.Recovery.ReadyMs
	} else if po != nil && po.RecoveryReadyMs > 0 {
		ui.RecReadyMs = po.RecoveryReadyMs
	}
	phase := screens.DeriveRecoveryPhase(res.Recovery, po)
	ui.RecPhase = phase
	switch phase {
	case corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_READY_TO_COMPLETE,
		corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_REJECTED:
		c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StopManagedPoll(security.PollRecoveryWindow))
	case corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_SUBMITTED_WAITING:
		if res.Recovery != nil || (po != nil && po.RecoveryId != "") {
			c.m.sync.EmitSecurityEffects(ctx, c.m.sync.SecurityEngine().StartRecoveryWindowPoll(c.m.sync.NowMs(), ui.RecReadyMs))
		}
	}
}
