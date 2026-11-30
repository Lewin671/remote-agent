package io.github.lewin671.remoteagent.core

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.*
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import io.github.lewin671.remoteagent.proto.Agent
import io.github.lewin671.remoteagent.proto.ApprovalMode
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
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
        setSyncLifecycle(act)
    }

    fun networkChanged(available: Boolean, signature: String) =
        host.send { setNetworkChanged(NetworkChangedEvent.newBuilder().setAvailable(available).setSignature(signature)) }

    fun setUiLocale(uiLocale: String) =
        host.send { setLocaleChanged(LocaleChangedEvent.newBuilder().setUiLocale(uiLocale)) }

    fun dispatchStreamRawFrame(legId: Long, raw: ByteArray) = host.send {
        setStreamRawFrame(
            StreamRawFrameEvent.newBuilder()
                .setLegId(legId)
                .setRawServerFrame(ByteString.copyFrom(raw)),
        )
    }

    fun terminalOpen(opId: Long, sessionId: String, machineId: String = "", terminalId: String = "") = host.send {
        setTerminalOpen(
            TerminalOpenAction.newBuilder()
                .setOpId(opId)
                .setSessionId(sessionId)
                .setMachineId(machineId)
                .setTerminalId(terminalId),
        )
    }

    fun terminalClose(streamId: String, opId: Long = 0L) = host.send {
        setTerminalClose(TerminalCloseAction.newBuilder().setStreamId(streamId).setOpId(opId))
    }

    fun terminalSocket(
        streamId: String,
        legId: ByteArray,
        opened: Boolean = false,
        closed: Boolean = false,
        policyViolation: Boolean = false,
        error: String = "",
    ) = host.send {
        setTerminalSocket(
            TerminalSocketEvent.newBuilder()
                .setStreamId(streamId)
                .setLegId(ByteString.copyFrom(legId))
                .setOpened(opened)
                .setClosed(closed)
                .setPolicyViolation(policyViolation)
                .setError(error),
        )
    }

    fun terminalInboundBytes(streamId: String, rawEnvelope: ByteArray, fromDirect: Boolean = false, pcId: Long = 0L) = host.send {
        setTerminalInboundBytes(
            TerminalInboundBytesEvent.newBuilder()
                .setStreamId(streamId)
                .setRawEnvelope(ByteString.copyFrom(rawEnvelope))
                .setFromDirect(fromDirect)
                .setPcId(pcId),
        )
    }

    fun terminalInput(block: TerminalInputAction.Builder.() -> Unit) = host.send {
        setTerminalInput(TerminalInputAction.newBuilder().apply(block))
    }

    fun terminalConfirmRebuild(streamId: String) = host.send {
        setTerminalConfirmRebuild(TerminalConfirmRebuildAction.newBuilder().setStreamId(streamId))
    }

    fun sendTerminalStream(terminalId: String, kind: TerminalStreamEventKind, opened: Boolean) {
        if (terminalId.isEmpty() || host.closed.get()) return
        host.send {
            setTerminalStream(
                TerminalStreamEvent.newBuilder()
                    .setTerminalId(terminalId)
                    .setKind(kind)
                    .setOpened(opened),
            )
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
        host.dispatch(CoreEvent.newBuilder().setTerminalHistory(b).build(), onProcessed)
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

    fun watchMachineStatus(machineId: String, visible: Boolean, mode: MachinePollMode) = host.dispatchAction {
        if (visible && mode == MachinePollMode.MACHINE_POLL_MODE_LIVE && machineId.isNotEmpty()) {
            host.machineStatusId = machineId
        }
        host.sendOnWorker {
            setMachineStatusWatch(
                MachineStatusWatchEvent.newBuilder()
                    .setMachineId(machineId)
                    .setVisible(visible)
                    .setMode(mode),
            )
        }
        if (visible && mode == MachinePollMode.MACHINE_POLL_MODE_LIVE && machineId.isNotEmpty()) {
            host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_MACHINE_STATUS)
        }
    }

    fun retryMachineStatus(machineId: String) =
        host.send { setMachineStatusRetry(MachineStatusRetryEvent.newBuilder().setMachineId(machineId)) }

    fun selectMachineStatusTab(machineId: String, tab: MachineUsageTab) =
        host.send { setMachineStatusTab(MachineStatusTabEvent.newBuilder().setMachineId(machineId).setTab(tab)) }

    fun scrubMachineStatus(machineId: String, kind: MachineChartKind, pointIndex: Int = 0, clear: Boolean = false) = host.send {
        setMachineStatusScrub(
            MachineStatusScrubEvent.newBuilder()
                .setMachineId(machineId)
                .setKind(kind)
                .setPointIndex(pointIndex)
                .setClear(clear),
        )
    }

    fun prepareCleanupSession(machineId: String) =
        host.send { setMachineStatusCleanup(MachineStatusCleanupEvent.newBuilder().setMachineId(machineId)) }

    fun openMachineSettings(machineId: String) = host.dispatchAction {
        host.machineSettingsId = machineId
        host.sendOnWorker { setMachineSettingsOpen(MachineSettingsOpenEvent.newBuilder().setMachineId(machineId)) }
        host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_MACHINE_SETTINGS)
    }

    fun toggleMachineAgent(machineId: String, agent: Agent, enabled: Boolean) = host.send {
        setToggleMachineAgent(
            ToggleMachineAgentEvent.newBuilder()
                .setMachineId(machineId)
                .setAgent(agent)
                .setEnabled(enabled),
        )
    }

    fun selectMachineSettingsAgent(machineId: String, agent: Agent) = host.send {
        setMachineSettingsSelectAgent(
            MachineSettingsSelectAgentEvent.newBuilder()
                .setMachineId(machineId)
                .setAgent(agent),
        )
    }

    fun updateMachineAgentDefaults(
        machineId: String,
        agent: Agent,
        model: String? = null,
        effort: String? = null,
        mode: ApprovalMode? = null,
    ) = host.send {
        val b = UpdateMachineAgentDefaultsEvent.newBuilder()
            .setMachineId(machineId)
            .setAgent(agent)
        model?.let { b.setModel(it) }
        effort?.let { b.setEffort(it) }
        mode?.let { b.setMode(it) }
        setUpdateMachineAgentDefaults(b)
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
        setUpdateMachineDaemonSettings(b)
    }

    fun reportConnCheckStatus(serverState: ConnProbeState, latencyMs: Int = 0, lastFailure: String = "") = host.send {
        setConnCheckStatus(
            ConnCheckStatusEvent.newBuilder()
                .setServerState(serverState)
                .setLatencyMs(latencyMs)
                .setLastFailure(lastFailure),
        )
    }

    fun startConnCheck() = host.send {
        setConnCheckStart(ConnCheckStartEvent.getDefaultInstance())
    }

    fun stopConnCheck() = host.send {
        setConnCheckStop(ConnCheckStopEvent.getDefaultInstance())
    }

    // --- WebRTC Direct Transport Actions ---

    fun updateDirectPreference(machineId: String, enabled: Boolean) = host.send {
        setUpdateDirectPreference(
            UpdateDirectPreferenceEvent.newBuilder()
                .setMachineId(machineId)
                .setEnabled(enabled),
        )
    }

    fun openDirectDiagnostics(machineId: String) = host.dispatchAction {
        host.directDiagnosticsId = machineId
        if (machineId.isNotEmpty()) {
            host.sendOnWorker {
                setDirectRefreshDiagnostics(DirectRefreshDiagnosticsAction.newBuilder().setMachineId(machineId))
            }
            host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_DIRECT_DIAGNOSTICS)
        }
    }

    fun closeDirectDiagnostics(machineId: String) = host.dispatchAction {
        if (host.directDiagnosticsId == machineId) host.directDiagnosticsId = ""
    }

    fun refreshDirectDiagnostics(machineId: String) {
        if (machineId.isEmpty() || host.closed.get()) return
        host.dispatchAction {
            host.directDiagnosticsId = machineId
            host.sendOnWorker {
                setDirectRefreshDiagnostics(DirectRefreshDiagnosticsAction.newBuilder().setMachineId(machineId))
            }
            host.refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_DIRECT_DIAGNOSTICS)
        }
    }

    suspend fun retryDirectNow(machineId: String): Boolean {
        if (machineId.isEmpty() || host.closed.get()) return false
        val waiter = CompletableDeferred<Boolean>()
        synchronized(host.retryNowWaiters) {
            host.retryNowWaiters.getOrPut(machineId) { ArrayList() }.add(waiter)
        }
        host.send { setDirectRetryNow(DirectRetryNowAction.newBuilder().setMachineId(machineId)) }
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
        setTransportConfig(
            TransportConfigEvent.newBuilder()
                .setSupported(supported)
                .setAccount(account)
                .setProtocolVersion(protocolVersion)
                .setServerHost(serverHost)
                .setConfiguredStun(configuredStun)
                .setPlatformAgent(platformAgent),
        )
    }

    fun sendDirectPreferencesLoaded(entries: Map<String, Boolean>) = host.send {
        val b = DirectPreferencesLoadedEvent.newBuilder()
        for ((id, enabled) in entries) {
            b.addEntries(DirectPreferenceEntry.newBuilder().setMachineId(id).setEnabled(enabled))
        }
        setDirectPreferencesLoaded(b)
    }

    fun dispatchDirectSignal(raw: ByteArray) {
        if (raw.isEmpty() || host.closed.get()) return
        host.send { setDirectSignalReceived(DirectSignalReceivedEvent.newBuilder().setRaw(ByteString.copyFrom(raw))) }
    }

    fun dispatchDirectSignalDelivery(frameId: ByteArray, status: Int, retryAfterMs: Long) {
        if (frameId.isEmpty() || host.closed.get()) return
        host.send {
            setDirectSignalDelivery(
                DirectSignalDeliveryEvent.newBuilder()
                    .setFrameId(ByteString.copyFrom(frameId))
                    .setStatus(status)
                    .setRetryAfterMs(maxOf(0L, retryAfterMs)),
            )
        }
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
    job = scope.launch {
        if (delayMs > 0L) delay(delayMs)
        if (!isActive || closed.get()) return@launch
        dispatchAction {
            val active = synchronized(machinePollTimers) {
                (machinePollTimers[id] === job).also { if (it) machinePollTimers.remove(id) }
            }
            if (active) {
                sendOnWorker {
                    setMachineStatusPollTick(
                        MachineStatusPollTickEvent.newBuilder()
                            .setMachineId(id)
                            .setGeneration(gen),
                    )
                }
            }
        }
    }
    synchronized(machinePollTimers) {
        machinePollTimers.remove(id)?.cancel()
        machinePollTimers[id] = job
    }
}

internal fun CoreHost.handleTransportEffect(effect: Effect): Boolean {
    when (effect.effectCase) {
        Effect.EffectCase.OPEN_STREAM -> onOpenStream(effect.openStream)
        Effect.EffectCase.CLOSE_STREAM -> onCloseStream(effect.closeStream)
        Effect.EffectCase.DISPATCH_COMMAND -> onDispatchCommand(effect.dispatchCommand)
        Effect.EffectCase.CANCEL_DISPATCH -> onCancelDispatch(effect.cancelDispatch)
        Effect.EffectCase.WATCHED_SESSIONS -> onWatchedSessions(effect.watchedSessions)
        Effect.EffectCase.SCHEDULE_MACHINE_POLL -> scheduleMachinePoll(effect.scheduleMachinePoll)
        Effect.EffectCase.PREPARE_CLEANUP_SESSION -> {
            _prepareCleanupEvents.tryEmit(effect.prepareCleanupSession)
            onPrepareCleanupSession(effect.prepareCleanupSession)
        }
        Effect.EffectCase.DIRECT_PREFERENCE -> onDirectPreference(effect.directPreference)
        Effect.EffectCase.DIRECT_SIGNAL_SEND -> onDirectSignalSend(effect.directSignalSend)
        Effect.EffectCase.DIRECT_PC_CREATE -> onDirectPcCreate(effect.directPcCreate)
        Effect.EffectCase.DIRECT_PC_DESCRIBE -> onDirectPcDescribe(effect.directPcDescribe)
        Effect.EffectCase.DIRECT_PC_SET_REMOTE -> onDirectPcSetRemote(effect.directPcSetRemote)
        Effect.EffectCase.DIRECT_PC_ADD_CANDIDATES -> onDirectPcAddCandidates(effect.directPcAddCandidates)
        Effect.EffectCase.DIRECT_PC_CONFIRM -> onDirectPcConfirm(effect.directPcConfirm)
        Effect.EffectCase.DIRECT_PC_CLOSE -> onDirectPcClose(effect.directPcClose)
        Effect.EffectCase.DIRECT_PC_SEND_PROBE -> onDirectPcSendProbe(effect.directPcSendProbe)
        Effect.EffectCase.DIRECT_DC_READ_STATS -> onDirectDcReadStats(effect.directDcReadStats)
        Effect.EffectCase.DIRECT_RETRY_NOW_RESULT -> {
            val res = effect.directRetryNowResult
            val list = synchronized(retryNowWaiters) { retryNowWaiters.remove(res.machineId) }
            list?.forEach { it.complete(res.started) }
        }
        Effect.EffectCase.TERMINAL_REOPEN -> {
            val tid = effect.terminalReopen.terminalId
            terminalReopenListeners[tid]?.invoke()
        }
        Effect.EffectCase.TERMINAL_HISTORY_SEND_REQUEST -> {
            val eff = effect.terminalHistorySendRequest
            terminalHistoryRequestListeners[eff.terminalId]?.invoke(eff)
        }
        Effect.EffectCase.TERMINAL_HISTORY_UPDATED -> {
            val eff = effect.terminalHistoryUpdated
            terminalHistoryUpdatedListeners[eff.terminalId]?.invoke(eff)
        }
        Effect.EffectCase.TERMINAL_DIRECT_SEND -> onTerminalDirectSend(effect.terminalDirectSend)
        Effect.EffectCase.TERMINAL_OPEN_SOCKET -> onTerminalOpenSocket(effect.terminalOpenSocket)
        Effect.EffectCase.TERMINAL_CLOSE_SOCKET -> onTerminalCloseSocket(effect.terminalCloseSocket)
        Effect.EffectCase.TERMINAL_DELIVER_OUTPUT -> onTerminalDeliverOutput(effect.terminalDeliverOutput)
        Effect.EffectCase.TERMINAL_STATE_CHANGED -> onTerminalStateChanged(effect.terminalStateChanged)
        else -> return false
    }
    return true
}
