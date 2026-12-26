package sync

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/linkcore"
)

func (e *Engine) resetBuffersForLifecycle() {
	for _, b := range e.buffers {
		if b == nil {
			continue
		}
		b.loadingEarlier = false
		b.activeEarlierCacheOpID = 0
		b.activeEarlierFetchOpID = 0
	}
}

func (e *Engine) handleLifecycle(ctx *StepContext, act *corev1.SyncLifecycleAction) {
	if act == nil {
		return
	}
	switch act.Kind {
	case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START:
		if act.HomeScopeToken != "" {
			e.homeScopeToken = act.HomeScopeToken
		}
		if len(act.ScopeHmacKey) > 0 {
			e.scopeHMACKey = append([]byte(nil), act.ScopeHmacKey...)
		}
		e.cancelAllTimers(ctx)
		if e.legID > 0 {
			e.emitCloseStream(ctx, e.legID)
			e.legID = 0
		}
		e.running = true
		e.stopped = false
		e.foreground = true
		// A removed device stays removed across STOP/START (backgrounding); only
		// RETRY_LOGIN or a fresh security load clears it.
		e.onQualityStart()
		e.wasConnectedForPush = false
		e.selfDescribeAttempted = false
		e.selfDescribeActionID = 0
		clear(e.prunedUntrustedMachines)
		e.lifecycleGen++
		e.resetBuffersForLifecycle()
		if e.security.Loaded || e.everReady {
			e.networkGen++
		}
		if e.secEngine != nil {
			e.secEngine.SetForeground(true)
			e.setSecNetworkGen(ctx, e.networkGen)
		}
		e.connectGen++
		e.connecting = false
		e.w.LivePushConnected = false
		e.wantedConn = false
		e.activeTokenOpID = 0
		e.activeSecOpID = 0
		e.refreshOpID = 0
		e.refreshFailed = false
		e.pageOpID = 0
		e.prefsLoadOpID = 0
		if !e.w.LivePushConnected {
			e.w.World.Connection = lists.ConnConnecting
			e.connStartedAtMs = e.nowMs
			e.connStep = world.ConnectStepReadingLocalState
		}
		e.displayGraceUntilMs = 0
		if e.everReady && !e.removed && e.foreground && e.w.World.Connection != lists.ConnConnected {
			e.startDisplayGrace(ctx)
		}
		e.coldStartGraceUntilMs = 0
		e.coldStartGraceExpired = false
		e.coldStartFailed = false
		if !e.w.World.MachinesListed && !e.removed && e.foreground && e.networkAvailable {
			e.startColdStartGrace(ctx)
		}
		if !e.bootstrapped {
			if e.demoMode {
				e.bootstrapped = true
			} else {
				e.activeCacheBootID = e.allocOpID()
				ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_CacheRead{
					CacheRead: &corev1.CacheReadEffect{
						Kind: &corev1.CacheReadEffect_Bootstrap{
							Bootstrap: &corev1.CacheReadBootstrap{OpId: e.activeCacheBootID},
						},
					},
				}}),
				)
			}
		}
		if len(e.buffers) > 0 {
			e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_HISTORY_SWEEP, "", HistorySweepIntervalMs)
		}
		e.assertWatchedCacheOpenSessions(ctx)
		e.rescheduleTerminalOpenTimers(ctx)
		e.rescheduleDirectRpcTimers(ctx)
		e.rescheduleCommandRetryTimers(ctx)
		if len(e.prefsQueue) > 0 && e.prefsQueue[0].ActiveOpID == 0 && !e.prefsQueue[0].CryptoInFlight {
			e.startNextPrefsOp(ctx)
		}
		c := e.ensureTransportCoord()
		e.emitCoordEffects(ctx, c.SetLifecycle(e.nowMs, true))
		e.emitCoordEffects(ctx, c.SetMainLeg(e.nowMs, false))
		e.beginConnect(ctx)
		ctx.Dirty.MarkAll()

	case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP:
		e.running = false
		e.stopped = true
		e.pendingRecovery = pendingRecoveryState{}
		e.fgResumeMonoMs = 0
		e.wasConnectedForPush = false
		e.selfDescribeActionID = 0
		e.w.World.Connection = lists.ConnOffline
		e.displayGraceUntilMs = 0
		e.coldStartGraceUntilMs = 0
		e.coldStartGraceExpired = false
		e.coldStartFailed = false
		e.lifecycleGen++
		e.connectGen++
		e.resetBuffersForLifecycle()
		if e.legID > 0 {
			e.emitCloseStream(ctx, e.legID)
			e.legID = 0
		}
		e.w.LivePushConnected = false
		e.connecting = false
		e.wantedConn = false
		e.activeTokenOpID = 0
		e.activeSecOpID = 0
		e.activeCacheBootID = 0
		e.refreshOpID = 0
		e.refreshFailed = false
		e.pageOpID = 0
		e.w.World.LoadingMoreSessions = false
		e.devicesOpID = 0
		e.prefsLoadOpID = 0
		clear(e.directReady)
		clear(e.sessionByIDOps)
		clear(e.sessionByIDFailed)
		clear(e.sessionByIDErrors)
		e.devicesLoadFailed = false
		e.devicesError = world.Reason{}
		clear(e.lateDirectTickets)
		clear(e.lateDirectDeadline)
		for _, prep := range e.inFlightCmds {
			for _, l := range prep.ActiveLegs {
				if l != nil {
					l.TicketID = 0
				}
			}
		}
		e.updateLivePollers(ctx)
		e.releaseAllCacheOpenSessions(ctx)
		e.cancelAllEventsRetries(ctx)
		e.failAllDirectRpcs(ctx, "sync_stopped")
		e.cancelAllSyncRelayRpcs(ctx, false)
		e.settleStoppedRetryCommands(ctx)
		e.cancelAllTimers(ctx)
		e.closeAllActiveTerminals(ctx)
		if e.secEngine != nil {
			e.emitSecurityEffects(ctx, e.secEngine.CancelAuthToken())
		}
		c := e.ensureTransportCoord()
		c.ClearTickets()
		e.emitCoordEffects(ctx, c.SetMainLeg(e.nowMs, false))
		e.emitCoordEffects(ctx, c.SetLifecycle(e.nowMs, false))
		e.clearDirectPendingState()
		ctx.Dirty.MarkAll()

	case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND:
		wasForeground := e.foreground
		e.foreground = true
		e.onQualityForeground(ctx, wasForeground)
		if e.secEngine != nil {
			e.emitSecurityEffects(ctx, e.secEngine.HandleForeground(e.nowMs, true))
		}
		e.emitCoordEffects(ctx, e.ensureTransportCoord().SetLifecycle(e.nowMs, true))
		e.updateLivePollers(ctx)
		if !wasForeground && e.everReady && !e.removed && e.running && e.w.World.Connection != lists.ConnConnected {
			e.startDisplayGrace(ctx)
			ctx.Dirty.MarkAll()
		}
		if !wasForeground && !e.w.World.MachinesListed && !e.coldStartGraceExpired && !e.removed && e.running && e.networkAvailable {
			e.startColdStartGrace(ctx)
			ctx.Dirty.MarkAll()
		}
		if !wasForeground && e.running && !e.removed {
			if e.security.Loaded || e.everReady {
				e.networkGen++
			}
			if e.secEngine != nil {
				e.setSecNetworkGen(ctx, e.networkGen)
			}
			if !e.w.LivePushConnected && !e.connecting {
				if e.networkAvailable {
					e.beginConnect(ctx)
				}
			} else if !e.security.Loaded || e.security.VerifiedNetGen != e.networkGen {
				e.requestSyncSecurity(ctx, true)
			}
		} else if e.running && !e.removed && e.networkAvailable && !e.w.LivePushConnected && !e.connecting {
			e.beginConnect(ctx)
		}
		if e.running && !e.removed && e.w.World.Connection == lists.ConnConnected {
			watched := make([]string, 0, len(e.watchedSessions))
			for sid := range e.watchedSessions {
				watched = append(watched, sid)
			}
			slices.Sort(watched)
			for _, sid := range watched {
				e.reconcileCatchUp(ctx, sid)
			}
		}

	case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND:
		e.foreground = false
		if e.everReady && !e.removed {
			e.wasBackgrounded = true
		}
		e.fgResumeMonoMs = 0
		e.pendingRecovery = pendingRecoveryState{}
		if e.secEngine != nil {
			e.emitSecurityEffects(ctx, e.secEngine.HandleForeground(e.nowMs, false))
		}
		e.clearDisplayGrace(ctx)
		e.clearColdStartGrace(ctx)
		if len(e.directReady) > 0 {
			clear(e.directReady)
		}
		e.emitCoordEffects(ctx, e.ensureTransportCoord().SetLifecycle(e.nowMs, false))
		e.cancelAllEventsRetries(ctx)
		e.updateLivePollers(ctx)
		ctx.Dirty.MarkAll()

	case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_RECONNECT_NOW:
		if !e.running || e.removed {
			return
		}
		clear(e.sessionByIDFailed)
		clear(e.sessionByIDErrors)
		e.devicesLoadFailed = false
		e.devicesError = world.Reason{}
		e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_RECONNECT, "")
		e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_STREAM_OPEN, "")
		e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_LIVENESS, "")
		if e.legID > 0 {
			e.emitCloseStream(ctx, e.legID)
			e.legID = 0
		}
		e.connectGen++
		e.connecting = false
		e.w.LivePushConnected = false
		e.activeTokenOpID = 0
		e.recovery.Ready()
		if e.networkAvailable {
			e.beginConnect(ctx)
		}
		ctx.Dirty.MarkAll()

	case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_RETRY_LOGIN:
		if !e.running {
			return
		}
		e.removed = false
		e.clearDisplayGrace(ctx)
		e.clearColdStartGrace(ctx)
		e.coldStartFailed = false
		e.forceLogin = true
		if e.cachedToken != "" {
			e.clearAuthTokenViaPipe(ctx)
		}
		e.recovery.Ready()
		if e.networkAvailable {
			e.beginConnect(ctx)
		}
		ctx.Dirty.MarkAll()
	}
}

func (e *Engine) handleNetworkChanged(ctx *StepContext, ev *corev1.NetworkChangedEvent) {
	if ev == nil {
		return
	}
	prevAvail := e.networkAvailable
	prevSig := e.networkSignature
	sigChanged := ev.Signature != "" && prevSig != "" && ev.Signature != prevSig
	availChanged := ev.Available != prevAvail
	if ev.Signature != "" {
		e.networkSignature = ev.Signature
	}
	e.networkAvailable = ev.Available

	if !ev.Available {
		e.pendingRecovery = pendingRecoveryState{}
		e.fgResumeMonoMs = 0
		if !availChanged && e.w.World.Connection == lists.ConnNoNetwork && e.legID == 0 && !e.connecting {
			return
		}
		ctx.NetworkChanged = true
		wasConnected := e.w.World.Connection == lists.ConnConnected
		e.connectGen++
		if e.legID > 0 {
			e.emitCloseStream(ctx, e.legID)
			e.legID = 0
		}
		e.w.LivePushConnected = false
		e.connecting = false
		e.activeTokenOpID = 0
		e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_STREAM_OPEN, "")
		e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_LIVENESS, "")
		e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_LINK_GRACE, "")
		e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_RECONNECT, "")
		e.cancelAllEventsRetries(ctx)
		e.w.World.Connection = lists.ConnNoNetwork
		if e.w.DisconnectedAtMs == 0 && e.nowMs > 0 {
			e.w.DisconnectedAtMs = e.nowMs
		}
		e.w.ConnectionReason = world.Reason{Kind: world.ReasonNoNetwork}
		if wasConnected && e.everReady && !e.removed && e.running && e.foreground {
			e.startDisplayGrace(ctx)
		}
		e.clearColdStartGrace(ctx)
		c := e.ensureTransportCoord()
		e.emitCoordEffects(ctx, c.SetMainLeg(e.nowMs, false))
		e.emitCoordEffects(ctx, c.SetNetworkChanged(e.nowMs))
		e.updateLivePollers(ctx)
		ctx.Dirty.MarkAll()
		return
	}

	if !availChanged && !sigChanged && e.w.World.Connection != lists.ConnNoNetwork {
		return
	}

	ctx.NetworkChanged = true
	if sigChanged || !prevAvail {
		e.networkGen++
		if e.secEngine != nil {
			e.setSecNetworkGen(ctx, e.networkGen)
		}
		e.emitCoordEffects(ctx, e.ensureTransportCoord().SetNetworkChanged(e.nowMs))
		if e.everReady && e.running && e.foreground && !e.removed {
			e.pendingRecovery = pendingRecoveryState{origin: recoveryNetwork, startedMono: e.monoMs}
			e.wasBackgrounded = false
			e.fgResumeMonoMs = 0
		}
	}

	if e.w.World.Connection == lists.ConnNoNetwork {
		if e.everReady {
			e.w.World.Connection = lists.ConnReconnecting
		} else {
			e.w.World.Connection = lists.ConnConnecting
			e.coldStartFailed = false
		}
		e.w.ConnectionReason = world.Reason{}
	}
	if !e.w.World.MachinesListed && !e.coldStartGraceExpired && e.running && !e.removed && e.foreground && e.coldStartGraceUntilMs == 0 {
		e.startColdStartGrace(ctx)
	}
	if sigChanged && e.w.LivePushConnected && e.legID > 0 {
		legID := e.legID
		e.emitCloseStream(ctx, legID)
		e.onLegDropped(ctx, legID, corev1.StreamCloseReason_STREAM_CLOSE_REASON_DISCONNECTED, 0, true, false)
		ctx.Dirty.MarkAll()
		return
	}
	if e.running && !e.removed && !e.w.LivePushConnected && !e.connecting {
		e.beginConnect(ctx)
	}
	ctx.Dirty.MarkAll()
}

func (e *Engine) beginConnect(ctx *StepContext) {
	if !e.running || e.removed || !e.networkAvailable || e.connecting || e.w.LivePushConnected || e.isTimerActive(corev1.TimerKind_TIMER_KIND_RECONNECT, "") {
		return
	}
	wait := e.recovery.DelayMs(e.monoMs, &e.budget)
	if wait > 0 || !e.recovery.Take(e.monoMs, &e.budget) {
		if wait <= 0 {
			wait = 1
		}
		e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_RECONNECT, "", wait)
		return
	}
	e.connectGen++
	e.connecting = true
	e.wantedConn = false
	if !e.w.LivePushConnected {
		if e.everReady && e.w.World.Connection != lists.ConnOffline {
			e.w.World.Connection = lists.ConnReconnecting
		} else if !e.everReady && e.w.World.Connection != lists.ConnOffline {
			e.w.World.Connection = lists.ConnConnecting
		}
		e.connStartedAtMs = e.nowMs
		e.connStep = world.ConnectStepSigningIn
	}
	timeout := StreamOpenTimeoutMs
	if e.everReady || e.networkGen > 0 {
		timeout = min(StreamOpenTimeoutMs, TokenFastTimeoutMs)
	}
	if e.tokenExpiresMs > 0 && e.nowMs > 0 && e.nowMs >= e.tokenExpiresMs {
		e.cachedToken = ""
		e.tokenExpiresMs = 0
		e.forceLogin = true
	}
	e.activeTokenOpID = e.allocOpID()
	if e.demoMode {
		if e.removed {
			e.handleTokenResult(ctx, tokenResult{OpID: e.activeTokenOpID, Removed: true})
		} else {
			tok := e.cachedToken
			if tok == "" {
				tok = "demo-token"
			}
			exp := e.tokenExpiresMs
			if exp == 0 {
				exp = e.nowMs + 86_400_000
			}
			e.handleTokenResult(ctx, tokenResult{OpID: e.activeTokenOpID, Token: tok, ExpiresMs: exp})
		}
	} else if e.secEngine != nil {
		e.startConnectAuthToken(ctx, e.activeTokenOpID, e.forceLogin, timeout)
	}
	if e.secEngine != nil && e.secEngine.HasWorkflowBootstrapped() && e.cachedToken != "" &&
		e.activeSecOpID == 0 &&
		(!e.security.Loaded || e.security.VerifiedNetGen != e.networkGen) {
		e.requestSyncSecurity(ctx, true)
	}
	ctx.Dirty.Add(true, true, true)
}

func (e *Engine) setSecNetworkGen(ctx *StepContext, gen uint64) {
	if e.secEngine == nil {
		return
	}
	e.secEngine.SetNetworkGeneration(gen)
	e.emitSecurityEffects(ctx, e.secEngine.DrainEffects())
}

func (e *Engine) requestSyncSecurity(ctx *StepContext, touch bool) bool {
	if e.secEngine == nil {
		return false
	}
	e.setSecNetworkGen(ctx, e.networkGen)
	if !e.secEngine.HasWorkflowBootstrapped() {
		return false
	}
	e.activeSecOpID = e.allocOpID()
	tag := e.allocSecOp(&pendingSecOp{kind: secOpSyncStates, opID: e.activeSecOpID})
	effs := e.secEngine.SyncStatesTag(e.nowMs, touch, e.cachedToken, tag)
	e.emitSecurityEffects(ctx, effs)
	e.maybeRequestEntropy(ctx)
	return true
}

// RetrySecuritySyncIfStale re-issues GetSecurityStates when an earlier sync left recovery status stale.
func (e *Engine) RetrySecuritySyncIfStale(ctx *StepContext) {
	if !e.running || !e.w.LivePushConnected || e.demoMode || !e.security.RecoveryStatusStale || e.activeSecOpID != 0 {
		return
	}
	e.requestSyncSecurity(ctx, true)
}

func (e *Engine) applyDeviceRemoved(ctx *StepContext) {
	if e.exitingAccount {
		return
	}
	e.removed = true
	e.pendingRecovery, e.wasBackgrounded, e.fgResumeMonoMs = pendingRecoveryState{}, false, 0
	e.wasConnectedForPush = false
	e.clearDisplayGrace(ctx)
	e.clearColdStartGrace(ctx)
	e.connecting = false
	e.w.LivePushConnected = false
	e.cachedToken = ""
	e.tokenExpiresMs = 0
	if e.secEngine != nil {
		e.secEngine.SetAuthToken("", 0)
	}
	e.forceLogin = false
	e.w.World.Connection = lists.ConnOffline
	if e.w.DisconnectedAtMs == 0 && e.nowMs > 0 {
		e.w.DisconnectedAtMs = e.nowMs
	}
	e.connStep = world.ConnectStepNone
	e.w.ConnectionReason = world.Reason{Kind: world.ReasonDeviceUnrecognized}
	e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_LINK_GRACE, "")
	e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_RECONNECT, "")
	e.pruneUntrustedCaches(ctx)
	e.updateLivePollers(ctx)
	ctx.Dirty.MarkAll()
}

func (e *Engine) handleTokenResult(ctx *StepContext, ev tokenResult) {
	if ev.OpID != e.activeTokenOpID || !e.running || e.exitingAccount {
		return
	}
	e.activeTokenOpID = 0
	if ev.Removed {
		e.applyDeviceRemoved(ctx)
		return
	}
	if ev.Error != "" || ev.Token == "" {
		e.connecting = false
		e.onConnectFailure(ctx, classifyConnectError(ev.UnresolvedHost, ev.ErrorCode, ev.Error))
		ctx.Dirty.MarkAll()
		return
	}
	e.cachedToken = ev.Token
	e.tokenExpiresMs = ev.ExpiresMs
	if e.secEngine != nil {
		e.secEngine.SetAuthToken(ev.Token, ev.ExpiresMs)
		if e.secEngine.HasWorkflowBootstrapped() && e.activeSecOpID == 0 &&
			(!e.security.Loaded || e.security.VerifiedNetGen != e.networkGen) {
			e.requestSyncSecurity(ctx, true)
		}
	}
	e.forceLogin = false
	e.connStep = world.ConnectStepEstablishingPush
	legID := e.allocLegID()
	e.legID = legID
	if e.demoMode {
		if e.demoHoldConnecting {
			ctx.Dirty.Add(true, false, false)
			return
		}
		e.handleStreamReady(ctx, &corev1.StreamReadyEvent{
			LegId:        legID,
			ServerTimeMs: e.nowMs,
		})
		return
	}
	helloFrame := mustMarshal((&v1.PeerFrame{
		Kind: &v1.PeerFrame_Hello{
			Hello: &v1.StreamHello{Token: ev.Token},
		},
	}))
	ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_OpenStream{
		OpenStream: &corev1.OpenStreamEffect{
			LegId:      legID,
			Token:      ev.Token,
			TimeoutMs:  StreamOpenTimeoutMs,
			HelloFrame: helloFrame,
		},
	}}),
	)
	e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_STREAM_OPEN, "", StreamOpenTimeoutMs)
	ctx.Dirty.Add(true, false, false)
}

func (e *Engine) handleStreamReady(ctx *StepContext, ev *corev1.StreamReadyEvent) {
	if ev == nil || !e.running {
		return
	}
	legID := ev.LegId
	if e.demoMode && legID == 0 {
		legID = e.legID
	}
	if legID == 0 || legID != e.legID {
		return
	}
	e.onQualityStreamReady(ctx)
	e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_STREAM_OPEN, "")
	e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_LINK_GRACE, "")
	e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_RECONNECT, "")
	e.clearDisplayGrace(ctx)

	e.connecting = false
	e.w.LivePushConnected = true
	e.everReady = true
	e.coldStartFailed = false
	e.wantedConn = false
	e.recovery.Ready()
	l := linkcore.NewLiveness(e.monoMs)
	e.liveness = &l
	if !e.demoMode {
		e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_LIVENESS, "", LivenessTickMs)
	}

	e.serverAhead = ev.ServerTimeMs > 0 && e.nowMs > 0 && (e.nowMs-ev.ServerTimeMs > MaxClockSkewMs)
	e.w.World.Connection = lists.ConnConnected
	e.w.DisconnectedAtMs = 0
	e.connStep = world.ConnectStepNone
	e.w.ConnectionReason = world.Reason{}

	e.startRefresh(ctx)
	if !e.prefs.Loaded {
		e.startLoadPrefs(ctx)
	}
	e.updateLivePollers(ctx)
	bufSids := make([]string, 0, len(e.buffers))
	for sid := range e.buffers {
		bufSids = append(bufSids, sid)
	}
	slices.Sort(bufSids)
	for _, sid := range bufSids {
		buf := e.buffers[sid]
		if e.watchedSessions[sid] || !buf.loaded {
			e.startFetchEvents(ctx, sid)
		}
	}
	watchSids := make([]string, 0, len(e.watchedSessions))
	for sid := range e.watchedSessions {
		watchSids = append(watchSids, sid)
	}
	slices.Sort(watchSids)
	for _, sid := range watchSids {
		if e.buffers[sid] == nil && e.sessions[sid] != nil {
			e.startLoadEvents(ctx, sid)
		}
	}
	e.emitCoordEffects(ctx, e.ensureTransportCoord().SetMainLeg(e.nowMs, true))
	if !e.removed && !e.wasConnectedForPush {
		e.wasConnectedForPush = true
		ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_SyncPushSubscription{
			SyncPushSubscription: &corev1.SyncPushSubscriptionEffect{},
		}}),
		)
	}
	e.selfDescribeAttempted = false
	e.maybeDescribeSelf(ctx)
	ctx.Dirty.MarkAll()
}

func (e *Engine) handleStreamClosed(ctx *StepContext, ev *corev1.StreamClosedEvent) {
	if ev == nil {
		return
	}
	legID := ev.LegId
	if e.demoMode && legID == 0 {
		legID = e.legID
	}
	e.onLegDropped(ctx, legID, ev.Reason, ev.WsCloseCode, false, false)
}

func (e *Engine) onLegDropped(ctx *StepContext, legID uint64, closeReason corev1.StreamCloseReason, wsCloseCode uint32, planned bool, livenessSuspect bool) {
	if legID == 0 || legID != e.legID {
		return
	}
	e.onQualityLegDropped(ctx, closeReason, planned, livenessSuspect)
	e.legID = 0
	e.w.LivePushConnected = false
	e.connecting = false
	e.liveness = nil
	e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_STREAM_OPEN, "")
	e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_LIVENESS, "")
	e.cancelAllEventsRetries(ctx)
	e.emitCoordEffects(ctx, e.ensureTransportCoord().SetMainLeg(e.nowMs, false))

	forceLogin, reason := classifyStreamClose(closeReason, wsCloseCode)
	if forceLogin {
		e.forceLogin = true
		if e.cachedToken != "" {
			e.clearAuthTokenViaPipe(ctx)
		}
	}

	if !e.running {
		return
	}
	e.onConnectFailure(ctx, reason)
	e.updateLivePollers(ctx)
	ctx.Dirty.MarkAll()
}

func (e *Engine) onConnectFailure(ctx *StepContext, reason world.Reason) {
	wasConnected := e.w.World.Connection == lists.ConnConnected
	e.wasConnectedForPush = false
	e.coldStartFailed = true
	e.connStep = world.ConnectStepNone
	e.w.ConnectionReason = reason
	if !e.networkAvailable {
		e.w.World.Connection = lists.ConnNoNetwork
		if e.w.DisconnectedAtMs == 0 && e.nowMs > 0 {
			e.w.DisconnectedAtMs = e.nowMs
		}
		if wasConnected && e.everReady && !e.removed && e.running && e.foreground {
			e.startDisplayGrace(ctx)
		}
		return
	}
	if e.everReady && !e.isTimerActive(corev1.TimerKind_TIMER_KIND_LINK_GRACE, "") {
		if e.w.World.Connection == lists.ConnConnected || e.w.World.Connection == lists.ConnReconnecting {
			e.w.World.Connection = lists.ConnReconnecting
			e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_LINK_GRACE, "", LinkGraceMs)
		}
	} else if !e.everReady {
		if e.coldStartGraceActive() && e.w.World.Connection != lists.ConnOffline {
			e.w.World.Connection = lists.ConnConnecting
		} else {
			e.w.World.Connection = lists.ConnOffline
			if e.w.DisconnectedAtMs == 0 && e.nowMs > 0 {
				e.w.DisconnectedAtMs = e.nowMs
			}
		}
	}
	e.recovery.Failed(e.monoMs, e.nextFloat(ctx))
	e.beginConnect(ctx)
	if wasConnected && e.everReady && !e.removed && e.running && e.foreground {
		e.startDisplayGrace(ctx)
	}
}

func (e *Engine) displayGraceActive() bool {
	if !e.everReady || e.removed || e.w.World.Connection == lists.ConnConnected {
		return false
	}
	if !e.running || !e.foreground {
		return true
	}
	return e.displayGraceUntilMs > 0 && e.monoMs < e.displayGraceUntilMs
}

func (e *Engine) startDisplayGrace(ctx *StepContext) {
	if !e.everReady || e.removed || e.w.World.Connection == lists.ConnConnected || !e.running || !e.foreground {
		return
	}
	until := e.monoMs + DisplayGraceMs
	if until > e.displayGraceUntilMs {
		e.displayGraceUntilMs = until
	}
	e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_LINK_GRACE, displayGraceTimerKey, DisplayGraceMs)
}

func (e *Engine) clearDisplayGrace(ctx *StepContext) {
	e.displayGraceUntilMs = 0
	e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_LINK_GRACE, displayGraceTimerKey)
}

func (e *Engine) expireDisplayGraceOnClock(ctx *StepContext) {
	dirty := false
	if e.displayGraceUntilMs > 0 && e.monoMs >= e.displayGraceUntilMs {
		e.clearDisplayGrace(ctx)
		dirty = true
	}
	if e.coldStartGraceUntilMs > 0 && e.monoMs >= e.coldStartGraceUntilMs {
		e.coldStartGraceExpired = true
		e.clearColdStartGrace(ctx)
		e.maybeFinishColdStartOffline()
		dirty = true
	}
	if dirty {
		ctx.Dirty.MarkAll()
	}
}

func (e *Engine) maybeFinishColdStartOffline() {
	if !e.everReady && e.coldStartFailed && e.running && !e.w.LivePushConnected && e.networkAvailable {
		e.w.World.Connection = lists.ConnOffline
		if e.w.DisconnectedAtMs == 0 && e.nowMs > 0 {
			e.w.DisconnectedAtMs = e.nowMs
		}
	}
}

// coldStartGraceActive reports that nothing has been heard of the computers since the app started. A first connection
// may take its time: only one that has failed says something of them, and the grace keeps a failure that comes at once
// from showing before the next attempt had its chance.
func (e *Engine) coldStartGraceActive() bool {
	if e.w.World.MachinesListed || e.removed || !e.foreground || !e.networkAvailable {
		return false
	}
	if !e.running {
		// A client shows the lists it kept from last time before it starts connecting.
		return !e.stopped
	}
	return !e.coldStartFailed || e.coldStartGraceUntilMs > 0 && e.monoMs < e.coldStartGraceUntilMs
}

func (e *Engine) startColdStartGrace(ctx *StepContext) {
	if e.w.World.MachinesListed || e.coldStartGraceExpired || e.removed || !e.running || !e.foreground || !e.networkAvailable {
		return
	}
	until := e.monoMs + DisplayGraceMs
	if until > e.coldStartGraceUntilMs {
		e.coldStartGraceUntilMs = until
	}
	e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_LINK_GRACE, coldStartGraceTimerKey, DisplayGraceMs)
}

func (e *Engine) clearColdStartGrace(ctx *StepContext) {
	e.coldStartGraceUntilMs = 0
	e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_LINK_GRACE, coldStartGraceTimerKey)
}

const wsClosePolicyViolation uint32 = 1008

func classifyStreamClose(reason corev1.StreamCloseReason, wsCloseCode uint32) (forceLogin bool, r world.Reason) {
	if reason == corev1.StreamCloseReason_STREAM_CLOSE_REASON_POLICY_VIOLATION || wsCloseCode == wsClosePolicyViolation {
		return true, world.Reason{Kind: world.ReasonDeviceUnrecognized}
	}
	switch reason {
	case corev1.StreamCloseReason_STREAM_CLOSE_REASON_UNRESOLVED_HOST:
		return false, world.Reason{Kind: world.ReasonNoServer}
	case corev1.StreamCloseReason_STREAM_CLOSE_REASON_TIMEOUT:
		return false, world.Reason{Kind: world.ReasonConnectionTimedOutReconnecting}
	case corev1.StreamCloseReason_STREAM_CLOSE_REASON_BACKLOG_OVERFLOW:
		return false, world.Reason{Kind: world.ReasonPushBacklogReconnecting}
	case corev1.StreamCloseReason_STREAM_CLOSE_REASON_DISCONNECTED,
		corev1.StreamCloseReason_STREAM_CLOSE_REASON_TRANSPORT_ERROR,
		corev1.StreamCloseReason_STREAM_CLOSE_REASON_UNSPECIFIED:
		return false, world.Reason{Kind: world.ReasonDisconnectedFromServer}
	default:
		return false, world.Reason{Kind: world.ReasonDisconnectedFromServer}
	}
}

func classifyConnectError(unresolvedHost bool, errCode, errMsg string) world.Reason {
	if unresolvedHost {
		return world.Reason{Kind: world.ReasonNoServer}
	}
	switch errCode {
	case "unauthenticated", "permission_denied":
		return world.Reason{Kind: world.ReasonDeviceUnrecognized}
	case "deadline_exceeded", "timeout":
		return world.Reason{Kind: world.ReasonConnectionTimedOutReconnecting}
	}
	if errMsg != "" {
		return world.Reason{Kind: world.ReasonServerReturned, Param: errMsg}
	}
	return world.Reason{Kind: world.ReasonDisconnectedFromServer}
}

func (e *Engine) checkLeaseClock(ctx *StepContext) {
	if e.security.Loaded && e.security.LeaseEndMs > 0 && e.nowMs >= e.security.LeaseEndMs {
		e.updateLivePollers(ctx)
		ctx.Dirty.MarkAll()
	}
}

func (e *Engine) emitCloseStream(ctx *StepContext, legID uint64) {
	if legID == 0 || e.demoMode {
		return
	}
	ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_CloseStream{
		CloseStream: &corev1.CloseStreamEffect{LegId: legID},
	}}),
	)
}

func toStringSet(items []string) map[string]bool {
	if len(items) == 0 {
		return nil
	}
	m := make(map[string]bool, len(items))
	for _, s := range items {
		if s != "" {
			m[s] = true
		}
	}
	return m
}
