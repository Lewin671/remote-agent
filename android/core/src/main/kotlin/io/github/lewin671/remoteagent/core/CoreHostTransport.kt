package io.github.lewin671.remoteagent.core

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.*
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import io.github.lewin671.remoteagent.proto.Agent
import io.github.lewin671.remoteagent.proto.ApprovalMode
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

private inline val CoreHostTransportOps.host: CoreHost get() = this as CoreHost

sealed interface CoreHostTransportOps {
    // --- Snapshots for Machine & Direct Transport Screens ---

    fun snapshotMachineStatusView(machineId: String): MachineStatusViewModel = host.snapshotSlot(
        ScreenTarget.SCREEN_TARGET_MACHINE_STATUS,
        host.machineStatusSlot,
        matches = { machineId.isNotEmpty() && it.machineId == machineId },
        screen = { Screen.newBuilder().setMachineStatus(MachineStatusScreenRequest.newBuilder().setMachineId(machineId)).build() },
        extract = { if (it.viewCase == ViewModel.ViewCase.MACHINE_STATUS) it.machineStatus else null },
    )

    fun snapshotMachineSettingsView(machineId: String): MachineSettingsViewModel = host.snapshotSlot(
        ScreenTarget.SCREEN_TARGET_MACHINE_SETTINGS,
        host.machineSettingsSlot,
        matches = { machineId.isNotEmpty() && it.machineId == machineId },
        screen = { Screen.newBuilder().setMachineSettings(MachineSettingsScreenRequest.newBuilder().setMachineId(machineId)).build() },
        extract = { if (it.viewCase == ViewModel.ViewCase.MACHINE_SETTINGS) it.machineSettings else null },
    )

    fun snapshotDirectDiagnosticsView(machineId: String): DirectDiagnosticsViewModel = host.snapshotSlot(
        ScreenTarget.SCREEN_TARGET_DIRECT_DIAGNOSTICS,
        host.directDiagnosticsSlot,
        matches = { machineId.isNotEmpty() && it.machineId == machineId },
        screen = { Screen.newBuilder().setDirectDiagnostics(DirectDiagnosticsScreenRequest.newBuilder().setMachineId(machineId)).build() },
        extract = { if (it.viewCase == ViewModel.ViewCase.DIRECT_DIAGNOSTICS) it.directDiagnostics else null },
    )

    // --- Sync Lifecycle, Stream & Terminal Pipe Actions ---

    fun syncLifecycle(kind: SyncLifecycleKind, homeScopeToken: String = "", scopeHmacKey: ByteArray? = null) = host.send {
        val act = SyncLifecycleAction.newBuilder().setKind(kind)
        if (homeScopeToken.isNotEmpty()) act.setHomeScopeToken(homeScopeToken)
        if (scopeHmacKey != null && scopeHmacKey.isNotEmpty()) act.setScopeHmacKey(ByteString.copyFrom(scopeHmacKey))
        setLifecycle(LifecycleEvent.newBuilder().setSyncLifecycle(act))
    }

    fun networkChanged(available: Boolean, signature: String) =
        host.send { setLifecycle(LifecycleEvent.newBuilder().setNetworkChanged(NetworkChangedEvent.newBuilder().setAvailable(available).setSignature(signature))) }

    fun setUiLocale(uiLocale: String) =
        host.send { setLifecycle(LifecycleEvent.newBuilder().setLocaleChanged(LocaleChangedEvent.newBuilder().setUiLocale(uiLocale))) }

    suspend fun dispatchStreamRawFrame(legId: Long, raw: ByteArray) {
        if (host.closed.get()) return
        val done = CompletableDeferred<Unit>()
        host.dispatch(
            CoreEvent.newBuilder()
                .setTransport(TransportEvent.newBuilder().setStreamRawFrame(
                    StreamRawFrameEvent.newBuilder()
                        .setLegId(legId)
                        .setRawServerFrame(ByteString.copyFrom(raw)),
                ))
                .build(),
            onProcessed = { done.complete(Unit) },
        )
        done.await()
    }

    fun terminalOpen(opId: Long, sessionId: String, machineId: String = "", terminalId: String = "") = host.send {
        setTransport(TransportEvent.newBuilder().setTerminalOpen(
            TerminalOpenAction.newBuilder()
                .setOpId(opId)
                .setSessionId(sessionId)
                .setMachineId(machineId)
                .setTerminalId(terminalId),
        ))
    }

    fun terminalClose(streamId: String, opId: Long = 0L) = host.send {
        setTransport(TransportEvent.newBuilder().setTerminalClose(TerminalCloseAction.newBuilder().setStreamId(streamId).setOpId(opId)))
    }

    fun terminalSocket(
        streamId: String,
        legId: ByteArray,
        opened: Boolean = false,
        closed: Boolean = false,
        policyViolation: Boolean = false,
        error: String = "",
        transportError: Boolean = false,
    ) = host.send {
        setTransport(TransportEvent.newBuilder().setTerminalSocket(
            TerminalSocketEvent.newBuilder()
                .setStreamId(streamId)
                .setLegId(ByteString.copyFrom(legId))
                .setOpened(opened)
                .setClosed(closed)
                .setPolicyViolation(policyViolation)
                .setError(error)
                .setTransportError(transportError),
        ))
    }

    fun terminalInboundBytes(streamId: String, rawEnvelope: ByteArray) = host.send {
        setTransport(TransportEvent.newBuilder().setTerminalInboundBytes(
            TerminalInboundBytesEvent.newBuilder()
                .setStreamId(streamId)
                .setRawEnvelope(ByteString.copyFrom(rawEnvelope)),
        ))
    }

    fun terminalInput(block: TerminalInputAction.Builder.() -> Unit) = host.send {
        setTransport(TransportEvent.newBuilder().setTerminalInput(TerminalInputAction.newBuilder().apply(block)))
    }

    fun terminalConfirmRebuild(streamId: String) = host.send {
        setTransport(TransportEvent.newBuilder().setTerminalConfirmRebuild(TerminalConfirmRebuildAction.newBuilder().setStreamId(streamId)))
    }

    fun sendTerminalStream(
        terminalId: String,
        kind: TerminalStreamEventKind,
        opened: Boolean,
        uiOp: TerminalUiOp = TerminalUiOp.TERMINAL_UI_OP_UNSPECIFIED,
        sessionId: String = "",
        reason: String = "",
        reasonIsKey: Boolean = false,
        closeReason: TerminalStateReason = TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED,
        frameReceived: Boolean = false,
        cols: Int = 0,
        rows: Int = 0,
        unsentDrafts: List<ByteArray> = emptyList(),
    ) {
        if (terminalId.isEmpty() || host.closed.get()) return
        host.send {
            val b = TerminalStreamEvent.newBuilder()
                .setTerminalId(terminalId)
                .setKind(kind)
                .setOpened(opened)
            if (uiOp != TerminalUiOp.TERMINAL_UI_OP_UNSPECIFIED) b.setUiOp(uiOp)
            if (sessionId.isNotEmpty()) b.setSessionId(sessionId)
            if (reason.isNotEmpty()) b.setReason(reason)
            if (reasonIsKey) b.setReasonIsKey(true)
            if (closeReason != TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED) b.setCloseReason(closeReason)
            if (frameReceived) b.setFrameReceived(true)
            if (cols != 0) b.setCols(cols)
            if (rows != 0) b.setRows(rows)
            for (d in unsentDrafts) b.addUnsentDrafts(ByteString.copyFrom(d))
            setTransport(TransportEvent.newBuilder().setTerminalStream(b))
        }
    }

    fun onTerminalReopen(terminalId: String, listener: () -> Unit): () -> Unit {
        host.terminalReopenListeners[terminalId] = listener
        return { host.terminalReopenListeners.remove(terminalId, listener) }
    }

    fun sendTerminalHistory(
        terminalId: String,
        kind: TerminalHistoryEventKind,
        rawPage: ByteArray? = null,
        onProcessed: (() -> Unit)? = null,
    ) {
        if (terminalId.isEmpty() || host.closed.get()) {
            onProcessed?.invoke()
            return
        }
        val b = TerminalHistoryEvent.newBuilder()
            .setTerminalId(terminalId)
            .setKind(kind)
        if (rawPage != null && rawPage.isNotEmpty()) b.setRawPage(ByteString.copyFrom(rawPage))
        host.dispatch(CoreEvent.newBuilder().setTransport(TransportEvent.newBuilder().setTerminalHistory(b)).build(), onProcessed)
    }

    fun onTerminalHistorySendRequest(
        terminalId: String,
        listener: (TerminalHistorySendRequestEffect) -> Unit,
    ): () -> Unit {
        host.terminalHistoryRequestListeners[terminalId] = listener
        return { host.terminalHistoryRequestListeners.remove(terminalId, listener) }
    }

    fun onTerminalHistoryUpdated(
        terminalId: String,
        listener: (TerminalHistoryUpdatedEffect) -> Unit,
    ): () -> Unit {
        host.terminalHistoryUpdatedListeners[terminalId] = listener
        return { host.terminalHistoryUpdatedListeners.remove(terminalId, listener) }
    }

    // --- Machine Status, Machine Settings & ConnCheck Actions ---

    /**
     * Reports whether the screen identified by [watcherId] is watching [machineId] at [mode].
     * Core merges active watchers per machine (`LIVE > OVERVIEW > OFF`) and deduplicates unchanged
     * effective subscriptions.
     */
    fun watchMachineStatus(watcherId: String, machineId: String, visible: Boolean, mode: MachinePollMode) = host.dispatchAction {
        if (machineId.isEmpty() || watcherId.isEmpty()) return@dispatchAction
        if (mode == MachinePollMode.MACHINE_POLL_MODE_LIVE) {
            synchronized(host.liveMachineWatchers) {
                if (visible) {
                    host.liveMachineWatchers.getOrPut(machineId) { HashSet() }.add(watcherId)
                    host.machineStatusId = machineId
                } else {
                    val watchers = host.liveMachineWatchers[machineId]
                    if (watchers != null) {
                        watchers.remove(watcherId)
                        if (watchers.isEmpty()) host.liveMachineWatchers.remove(machineId)
                    }
                    if (host.machineStatusId == machineId && !host.liveMachineWatchers.containsKey(machineId)) {
                        host.machineStatusId = host.liveMachineWatchers.keys.lastOrNull() ?: ""
                    }
                }
            }
        }
        host.sendOnWorker {
            setSettings(SettingsEvent.newBuilder().setMachineStatusWatch(
                MachineStatusWatchEvent.newBuilder()
                    .setMachineId(machineId)
                    .setVisible(visible)
                    .setMode(mode)
                    .setWatcherId(watcherId),
            ))
        }
        if (visible && mode == MachinePollMode.MACHINE_POLL_MODE_LIVE) {
            host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_MACHINE_STATUS)
        }
    }

    fun retryMachineStatus(machineId: String) =
        host.send { setSettings(SettingsEvent.newBuilder().setMachineStatusRetry(MachineStatusRetryEvent.newBuilder().setMachineId(machineId))) }

    fun selectMachineStatusTab(machineId: String, tab: MachineUsageTab) =
        host.send { setSettings(SettingsEvent.newBuilder().setMachineStatusTab(MachineStatusTabEvent.newBuilder().setMachineId(machineId).setTab(tab))) }

    fun selectMachineStatusMainMetric(machineId: String, metric: MachineChartKind) =
        host.send { setSettings(SettingsEvent.newBuilder().setMachineStatusMainMetric(MachineStatusMainMetricEvent.newBuilder().setMachineId(machineId).setMetric(metric))) }

    fun scrubMachineStatus(machineId: String, kind: MachineChartKind, pointIndex: Int = 0, clear: Boolean = false) =
        host.send { setSettings(SettingsEvent.newBuilder().setMachineStatusScrub(MachineStatusScrubEvent.newBuilder().setMachineId(machineId).setKind(kind).setPointIndex(pointIndex).setClear(clear))) }

    fun stepMachineStatusScrub(machineId: String, kind: MachineChartKind, delta: Int) =
        host.send { setSettings(SettingsEvent.newBuilder().setMachineStatusScrub(MachineStatusScrubEvent.newBuilder().setMachineId(machineId).setKind(kind).setStepDelta(delta))) }

    fun prepareCleanupSession(machineId: String) =
        host.send { setSettings(SettingsEvent.newBuilder().setMachineStatusCleanup(MachineStatusCleanupEvent.newBuilder().setMachineId(machineId))) }

    fun openMachineSettings(machineId: String) = host.dispatchAction {
        host.machineSettingsId = machineId
        host.sendOnWorker { setSettings(SettingsEvent.newBuilder().setMachineSettingsOpen(MachineSettingsOpenEvent.newBuilder().setMachineId(machineId))) }
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_MACHINE_SETTINGS)
    }

    fun toggleMachineAgent(machineId: String, agent: Agent, enabled: Boolean) = host.send {
        setSettings(SettingsEvent.newBuilder().setToggleMachineAgent(
            ToggleMachineAgentEvent.newBuilder()
                .setMachineId(machineId)
                .setAgent(agent)
                .setEnabled(enabled),
        ))
    }

    fun selectMachineSettingsAgent(machineId: String, agent: Agent) = host.send {
        setSettings(SettingsEvent.newBuilder().setMachineSettingsSelectAgent(
            MachineSettingsSelectAgentEvent.newBuilder()
                .setMachineId(machineId)
                .setAgent(agent),
        ))
    }

    fun updateMachineAgentDefaults(
        machineId: String,
        agent: Agent,
        model: String? = null,
        effort: String? = null,
        mode: ApprovalMode? = null,
        orchestratorPlannerModel: String? = null,
        orchestratorPlannerEffort: String? = null,
        orchestratorExecutorModel: String? = null,
        orchestratorExecutorEffort: String? = null,
    ) = host.send {
        val b = UpdateMachineAgentDefaultsEvent.newBuilder()
            .setMachineId(machineId)
            .setAgent(agent)
        model?.let { b.setModel(it) }
        effort?.let { b.setEffort(it) }
        mode?.let { b.setMode(it) }
        orchestratorPlannerModel?.let { b.setOrchestratorPlannerModel(it) }
        orchestratorPlannerEffort?.let { b.setOrchestratorPlannerEffort(it) }
        orchestratorExecutorModel?.let { b.setOrchestratorExecutorModel(it) }
        orchestratorExecutorEffort?.let { b.setOrchestratorExecutorEffort(it) }
        setSettings(SettingsEvent.newBuilder().setUpdateMachineAgentDefaults(b))
    }

    fun updateMachineDaemonSettings(
        machineId: String,
        approvalTimeoutSeconds: Int? = null,
        idleCloseMinutes: Int? = null,
        imageUploadQuotaBytes: Long? = null,
        cleanImages: Boolean = false,
    ) = host.send {
        val b = UpdateMachineDaemonSettingsEvent.newBuilder().setMachineId(machineId)
        approvalTimeoutSeconds?.let { b.setApprovalTimeoutSeconds(it) }
        idleCloseMinutes?.let { b.setIdleCloseMinutes(it) }
        imageUploadQuotaBytes?.let { b.setImageUploadQuotaBytes(it) }
        if (cleanImages) b.setCleanImages(true)
        setSettings(SettingsEvent.newBuilder().setUpdateMachineDaemonSettings(b))
    }

    fun startConnCheck() = host.send {
        setSettings(SettingsEvent.newBuilder().setConnCheckStart(ConnCheckStartEvent.getDefaultInstance()))
    }

    fun stopConnCheck() = host.send {
        setSettings(SettingsEvent.newBuilder().setConnCheckStop(ConnCheckStopEvent.getDefaultInstance()))
    }

    fun resetConnectionQuality() = host.send {
        setSettings(SettingsEvent.newBuilder().setConnectionQualityReset(ConnectionQualityResetAction.getDefaultInstance()))
    }

    // --- WebRTC Direct Transport Actions ---

    fun updateDirectPreference(machineId: String, enabled: Boolean) = host.send {
        setSettings(SettingsEvent.newBuilder().setUpdateDirectPreference(
            UpdateDirectPreferenceEvent.newBuilder()
                .setMachineId(machineId)
                .setEnabled(enabled),
        ))
    }

    fun openDirectDiagnostics(machineId: String) = host.dispatchAction {
        host.directDiagnosticsId = machineId
        if (machineId.isNotEmpty()) {
            host.sendOnWorker {
                setTransport(TransportEvent.newBuilder().setDirectDiagnosticsWatch(
                    DirectDiagnosticsWatchEvent.newBuilder().setMachineId(machineId).setOpen(true),
                ))
            }
            host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_DIRECT_DIAGNOSTICS)
        }
    }

    fun closeDirectDiagnostics(machineId: String) = host.dispatchAction {
        if (host.directDiagnosticsId == machineId) host.directDiagnosticsId = ""
        if (machineId.isNotEmpty()) {
            host.sendOnWorker {
                setTransport(TransportEvent.newBuilder().setDirectDiagnosticsWatch(
                    DirectDiagnosticsWatchEvent.newBuilder().setMachineId(machineId).setOpen(false),
                ))
            }
        }
    }

    suspend fun retryDirectNow(machineId: String): Boolean {
        if (machineId.isEmpty() || host.closed.get()) return false
        val waiter = CompletableDeferred<Boolean>()
        val registered = synchronized(host.retryNowWaiters) {
            if (host.closed.get()) {
                false
            } else {
                host.retryNowWaiters.getOrPut(machineId) { ArrayList() }.add(waiter)
                true
            }
        }
        if (!registered) return false
        host.send { setTransport(TransportEvent.newBuilder().setDirectRetryNow(DirectRetryNowAction.newBuilder().setMachineId(machineId))) }
        return try {
            waiter.await()
        } catch (e: CancellationException) {
            synchronized(host.retryNowWaiters) {
                host.retryNowWaiters[machineId]?.remove(waiter)
                if (host.retryNowWaiters[machineId]?.isEmpty() == true) host.retryNowWaiters.remove(machineId)
            }
            throw e
        }
    }

    fun sendTransportConfig(
        supported: Boolean,
        account: String,
        protocolVersion: Int,
        serverHost: String,
        configuredStun: String,
        platformAgent: String = "android",
    ) = host.send {
        setTransport(TransportEvent.newBuilder().setTransportConfig(
            TransportConfigEvent.newBuilder()
                .setSupported(supported)
                .setAccount(account)
                .setProtocolVersion(protocolVersion)
                .setServerHost(serverHost)
                .setConfiguredStun(configuredStun)
                .setPlatformAgent(platformAgent),
        ))
    }

    fun sendDirectPreferencesLoaded(entries: Map<String, Boolean>) = host.send {
        val b = DirectPreferencesLoadedEvent.newBuilder()
        for ((id, enabled) in entries) {
            b.addEntries(DirectPreferenceEntry.newBuilder().setMachineId(id).setEnabled(enabled))
        }
        setTransport(TransportEvent.newBuilder().setDirectPreferencesLoaded(b))
    }
}

internal fun CoreHost.scheduleMachinePoll(eff: ScheduleMachinePollEffect) {
    val id = eff.machineId
    if (eff.cancel || id.isEmpty()) {
        synchronized(machinePollTimers) {
            machinePollTimers.remove(id)?.cancel()
        }
        return
    }
    val gen = eff.generation
    val delayMs = eff.delayMs.coerceAtLeast(0L)
    lateinit var job: Job
    job = scope.launch(start = CoroutineStart.LAZY) {
        if (delayMs > 0L) delay(delayMs)
        if (!isActive || closed.get()) return@launch
        dispatchAction {
            val active = synchronized(machinePollTimers) {
                (machinePollTimers[id] === job).also { if (it) machinePollTimers.remove(id) }
            }
            if (active) {
                sendOnWorker {
                    setSettings(SettingsEvent.newBuilder().setMachineStatusPollTick(
                        MachineStatusPollTickEvent.newBuilder()
                            .setMachineId(id)
                            .setGeneration(gen),
                    ))
                }
            }
        }
    }
    val shouldStart = synchronized(machinePollTimers) {
        if (closed.get()) {
            false
        } else {
            machinePollTimers.remove(id)?.cancel()
            machinePollTimers[id] = job
            true
        }
    }
    if (shouldStart) {
        job.start()
    } else {
        job.cancel()
    }
}

internal fun CoreHost.handleTransportEffect(outer: Effect): Boolean {
    val effect = outer.transport
    when (effect.effectCase) {
        TransportEffect.EffectCase.OPEN_STREAM -> onOpenStream(effect.openStream)
        TransportEffect.EffectCase.CLOSE_STREAM -> onCloseStream(effect.closeStream)
        TransportEffect.EffectCase.DISPATCH_COMMAND -> {
            val handler = onDispatchCommand
            if (handler != null) {
                handler(effect.dispatchCommand)
            } else {
                val cmd = effect.dispatchCommand
                dispatch(
                    CoreEvent.newBuilder()
                        .setTransport(
                            TransportEvent.newBuilder().setCommandOutcome(
                                CommandOutcomeEvent.newBuilder()
                                    .setRequestId(cmd.requestId)
                                    .setAttemptId(cmd.attemptId)
                                    .setSource(OutcomeSource.OUTCOME_SOURCE_LOCAL)
                                    .setNotForwarded(true)
                                    .setTransportCode("failed_precondition")
                                    .setTransportDetail("missing command executor"),
                            ),
                        )
                        .build(),
                )
            }
        }
        TransportEffect.EffectCase.RELAY_RPC,
        TransportEffect.EffectCase.RELAY_RPC_CANCEL -> {
            onSecurityEffect(outer)
        }
        TransportEffect.EffectCase.PUSH_RPC_RESULT -> {
            val res = effect.pushRpcResult
            pendingPushRpcs.remove(res.opId)?.complete(res)
        }
        TransportEffect.EffectCase.SCHEDULE_MACHINE_POLL -> scheduleMachinePoll(effect.scheduleMachinePoll)
        TransportEffect.EffectCase.PREPARE_CLEANUP_SESSION -> {
            _prepareCleanupEvents.trySend(effect.prepareCleanupSession)
        }
        TransportEffect.EffectCase.DIRECT_PREFERENCE -> {
            val eff = effect.directPreference
            val res = runCatching { onDirectPreference(eff) }
            if (eff.opId != 0L) {
                send {
                    setSettings(SettingsEvent.newBuilder().setUpdateDirectPreference(
                        UpdateDirectPreferenceEvent.newBuilder()
                            .setMachineId(eff.machineId)
                            .setEnabled(eff.enabled)
                            .setPersistOpId(eff.opId)
                            .setPersistOk(res.isSuccess)
                            .setPersistError(res.exceptionOrNull()?.message.orEmpty()),
                    ))
                }
            }
        }
        TransportEffect.EffectCase.DIRECT_SIGNAL_SEND -> onDirectSignalSend(effect.directSignalSend)
        TransportEffect.EffectCase.DIRECT_PC_CREATE -> onDirectPcCreate(effect.directPcCreate)
        TransportEffect.EffectCase.DIRECT_PC_DESCRIBE -> onDirectPcDescribe(effect.directPcDescribe)
        TransportEffect.EffectCase.DIRECT_PC_SET_REMOTE -> onDirectPcSetRemote(effect.directPcSetRemote)
        TransportEffect.EffectCase.DIRECT_PC_ADD_CANDIDATES -> onDirectPcAddCandidates(effect.directPcAddCandidates)
        TransportEffect.EffectCase.DIRECT_PC_CONFIRM -> onDirectPcConfirm(effect.directPcConfirm)
        TransportEffect.EffectCase.DIRECT_PC_CLOSE -> onDirectPcClose(effect.directPcClose)
        TransportEffect.EffectCase.DIRECT_PC_SEND_PROBE -> onDirectPcSendProbe(effect.directPcSendProbe)
        TransportEffect.EffectCase.DIRECT_DC_READ_STATS -> onDirectDcReadStats(effect.directDcReadStats)
        TransportEffect.EffectCase.DIRECT_DC_SEND_MESSAGE -> onDirectDcSendMessage(effect.directDcSendMessage)
        TransportEffect.EffectCase.DIRECT_DC_CANCEL_SEND -> onDirectDcCancelSend(effect.directDcCancelSend)
        TransportEffect.EffectCase.DIRECT_RETRY_NOW_RESULT -> {
            val res = effect.directRetryNowResult
            val list = synchronized(retryNowWaiters) { retryNowWaiters.remove(res.machineId) }
            list?.forEach { it.complete(res.started) }
        }
        TransportEffect.EffectCase.TERMINAL_REOPEN -> {
            val tid = effect.terminalReopen.terminalId
            terminalReopenListeners[tid]?.invoke()
        }
        TransportEffect.EffectCase.TERMINAL_HISTORY_SEND_REQUEST -> {
            val eff = effect.terminalHistorySendRequest
            terminalHistoryRequestListeners[eff.terminalId]?.invoke(eff)
        }
        TransportEffect.EffectCase.TERMINAL_HISTORY_UPDATED -> {
            val eff = effect.terminalHistoryUpdated
            terminalHistoryUpdatedListeners[eff.terminalId]?.invoke(eff)
        }
        TransportEffect.EffectCase.TERMINAL_RELAY_SEND -> onTerminalRelaySend(effect.terminalRelaySend)
        TransportEffect.EffectCase.TERMINAL_OPEN_SOCKET -> onTerminalOpenSocket(effect.terminalOpenSocket)
        TransportEffect.EffectCase.TERMINAL_CLOSE_SOCKET -> onTerminalCloseSocket(effect.terminalCloseSocket)
        TransportEffect.EffectCase.TERMINAL_DELIVER_OUTPUT -> onTerminalDeliverOutput(effect.terminalDeliverOutput)
        TransportEffect.EffectCase.TERMINAL_STATE_CHANGED -> onTerminalStateChanged(effect.terminalStateChanged)
        TransportEffect.EffectCase.EFFECT_NOT_SET, null -> return false
    }
    return true
}
