package io.github.lewin671.remoteagent.core

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.*
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import io.github.lewin671.remoteagent.core.transport.*
import io.github.lewin671.remoteagent.core.transport.Link as DeviceLink
import io.github.lewin671.remoteagent.proto.*
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import okhttp3.OkHttpClient
import okhttp3.WebSocket
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong

/** Shared blob key templates for [CipherCache] implementations and [Remote]. */
object CacheBlobKeys {
    val usagePresets: List<UsageRangePreset> = listOf(
        UsageRangePreset.USAGE_RANGE_PRESET_TODAY,
        UsageRangePreset.USAGE_RANGE_PRESET_SEVEN_DAYS,
        UsageRangePreset.USAGE_RANGE_PRESET_THIRTY_DAYS,
    )

    fun snapshot(sessionId: String): String = "snapshot:$sessionId"
    fun schedule(machineId: String): String = "schedule:$machineId"
    fun usage(machineId: String, preset: UsageRangePreset): String = "usage:$machineId:${preset.number}"
    fun usageKeys(machineId: String): List<String> = usagePresets.map { usage(machineId, it) }
}

/** Where envelopes are cached between runs. Only ciphertext is stored. */
interface CipherCache {
    fun pinSessionOpen(sessionId: String) {}
    suspend fun setSessionOpen(sessionId: String, open: Boolean) {}
    fun close() {}
    suspend fun closeAndDrain() { close() }
    suspend fun machines(): List<ByteArray>
    suspend fun sessions(): List<ByteArray>
    suspend fun newestEvents(sessionId: String, limit: Int = CACHE_EVENT_PAGE): List<ByteArray>
    suspend fun eventPage(sessionId: String, afterSeq: Long, limit: Int = CACHE_EVENT_PAGE): List<ByteArray>
    suspend fun eventsBefore(sessionId: String, beforeSeq: Long, limit: Int = 200): List<ByteArray> = emptyList()
    suspend fun putMachine(id: String, raw: ByteArray)
    suspend fun putSession(sessionId: String, machineId: String, raw: ByteArray)
    suspend fun putEvents(sessionId: String, rows: List<Pair<Long, ByteArray>>)
    suspend fun dropEvents(sessionId: String)
    suspend fun dropMachineEventCaches(machineId: String) {}
    suspend fun removeMachine(id: String)
    suspend fun removeSession(id: String)
    suspend fun unlistSession(id: String)
    suspend fun keepOwner(sessionId: String, machineId: String) {}
    suspend fun image(key: String): ByteArray? = null
    suspend fun putImage(key: String, envelope: ByteArray) {}
    suspend fun blob(name: String): ByteArray? = null
    suspend fun putBlob(name: String, data: ByteArray) {}
    suspend fun removeBlob(name: String) {}
}

enum class TermConfirmKind { INPUT, RESTART }

interface TermListener {
    fun onFrame(frame: TerminalDeliveredFrame)
    fun onClose(reason: MessageText)
    fun onClose(reason: MessageText, closeReason: TerminalStateReason) = onClose(reason)
    fun onConfirmRebuild(kind: TermConfirmKind) {}
    fun onRebuildConfirmed() {}
    fun onRecovering() {}
    fun onReconciled() {}
    fun onUnsentInputDrafts(drafts: List<ByteArray>) {}
}

class TerminalOpenException(
    val reason: TerminalStateReason,
    display: MessageText,
) : MessageException(display)

class TermConn internal constructor(
    private val sendInputAction: (ByteArray) -> Unit,
    private val sendResizeAction: (cols: Int, rows: Int, fit: Boolean) -> Unit,
    private val sendHistoryAction: (requestId: String, cursor: String) -> Unit,
    private val closeLocal: () -> Unit,
) {
    internal var confirmRebuildAction: () -> Unit = {}
    fun sendInput(data: ByteArray) = sendInputAction(data)
    fun sendResize(cols: Int, rows: Int, fit: Boolean) = sendResizeAction(cols, rows, fit)
    fun sendHistory(requestId: String, cursor: String) = sendHistoryAction(requestId, cursor)
    fun close() = closeLocal()
    fun confirmRebuild() = confirmRebuildAction()
}

private const val STREAM_PING_SECONDS = 20L
private const val STREAM_FRAME_BYTES = 2 * 1024 * 1024
// Frames now wait for Core to process each one (so the direct-signal lane can overtake them), so
// a catch-up burst queues here: match the iOS budget so large histories do not overflow the leg.
private const val STREAM_QUEUE_BYTES = 32L * 1024 * 1024
private const val STREAM_SIGNAL_QUEUE_FRAMES = 64
private const val STREAM_SIGNAL_QUEUE_BYTES = 4L * 1024 * 1024
private const val POLICY_VIOLATION = 1008

@OptIn(ExperimentalCoroutinesApi::class)
class Remote(
    val account: Account,
    private val http: OkHttpClient,
    private val cache: CipherCache? = null,
    private val log: (String) -> Unit = {},
    private val clock: () -> Long = System::currentTimeMillis,
    private val frameQueue: Int = 1024,
    internal val securityStore: SecurityStoreV4 = MemorySecurityStoreV4(),
    private val scheduleSeenStore: ScheduleSeenStore? = null,
    private val connectionQualityStore: ConnectionQualityStore? = null,
    private val onDismissScheduleNotifications: (List<ScheduleNotificationRef>) -> Unit = {},
    dispatcher: kotlinx.coroutines.CoroutineDispatcher? = null,
    private val socketFactory: WebSocket.Factory? = null,
    private val onSessionRemoved: suspend (String) -> Unit = {},
    private val monotonic: () -> Long = { System.nanoTime() / 1_000_000 },
    private val rtcFactory: RtcFactory? = null,
    internal val directPrefs: DirectPreferenceStore = InMemoryDirectPreferenceStore(),
    private val stunUrls: List<String>? = null,
    private val devicePlatform: String = "",
    private val deviceDescription: String = "",
    sharedCoreHost: CoreHost? = null,
    private val directLog: (String) -> Unit = {},
) {
    private val dispatcher = dispatcher ?: Dispatchers.IO.limitedParallelism(1)
    private val bulkCpuDispatcher =
        if (dispatcher == null) io.github.lewin671.remoteagent.core.transport.CpuLanes.bulk else this.dispatcher
    private val directDispatcher =
        if (dispatcher == null || dispatcher === Dispatchers.Unconfined) Dispatchers.IO.limitedParallelism(1)
        else this.dispatcher

    init {
        Secret.checkServer(account.server, allowPlainHttp = true)
    }

    private val directServerHost: String =
        if (stunUrls != null) "" else runCatching { java.net.URI(account.server).host.orEmpty() }.getOrDefault("")
    private val directConfiguredStun: String = stunUrls?.joinToString(",") ?: ""
    private val scope = CoroutineScope(SupervisorJob() + this.dispatcher)
    private val usageHydratedMachines = ConcurrentHashMap.newKeySet<String>()

    private suspend fun removeUsageBlobs(machineId: String) {
        usageHydratedMachines.remove(machineId)
        for (key in CacheBlobKeys.usageKeys(machineId)) {
            cache?.removeBlob(key)
        }
    }

    // --- Token & stream runtime state ---

    @Volatile internal var cachedToken: LoginToken? = null
    @Volatile private var running = false
    @Volatile private var closed = false

    private class ActiveStreamLeg(val legId: Long) {
        @Volatile var socket: FrameStream? = null
        @Volatile var job: Job? = null
        var detached: Boolean = false
    }

    private val streamLock = Any()
    private var activeLeg: ActiveStreamLeg? = null

    private sealed interface CacheWritePayload {
        class MachineWrite(val machineId: String, val raw: ByteArray) : CacheWritePayload
        class SessionWrite(val sessionId: String, val machineId: String, val raw: ByteArray) : CacheWritePayload
        class KeepOwnerWrite(val sessionId: String, val machineId: String) : CacheWritePayload
        class EventsWrite(val sessionId: String, val rows: List<Pair<Long, ByteArray>>, val rawSnapshot: ByteArray? = null) : CacheWritePayload
        class PrefsWrite(val raw: ByteArray) : CacheWritePayload
        class SessionOpenWrite(val sessionId: String, val open: Boolean) : CacheWritePayload
    }

    private class CacheOp(
        val run: suspend () -> Unit,
        val onDrop: (() -> Unit)? = null,
    )

    private val pendingCacheOps = ArrayDeque<CacheOp>()
    private var cacheWriterJob: Job? = null
    private var cacheClosed = false

    private fun enqueueCacheOp(onDrop: (() -> Unit)? = null, op: suspend () -> Unit) {
        var dropped = false
        val toStart = synchronized(pendingCacheOps) {
            if (cacheClosed) {
                dropped = true
                null
            } else {
                pendingCacheOps.addLast(CacheOp(op, onDrop))
                if (cacheWriterJob != null) {
                    null
                } else {
                    lateinit var job: Job
                    job = scope.launch(start = CoroutineStart.LAZY) {
                        try {
                            while (true) {
                                val next = synchronized(pendingCacheOps) {
                                    if (cacheClosed || pendingCacheOps.isEmpty()) {
                                        if (cacheWriterJob === job) cacheWriterJob = null
                                        null
                                    } else {
                                        pendingCacheOps.removeFirst()
                                    }
                                } ?: break
                                try {
                                    next.run()
                                } catch (e: Exception) {
                                    if (e is CancellationException) throw e
                                    report(e)
                                }
                            }
                        } finally {
                            synchronized(pendingCacheOps) {
                                if (cacheWriterJob === job) cacheWriterJob = null
                            }
                        }
                    }
                    cacheWriterJob = job
                    job
                }
            }
        }
        if (dropped) {
            onDrop?.invoke()
            return
        }
        toStart?.start()
    }

    // --- Direct peer executor & Security ---

    private val securityConfigured = AtomicBoolean(false)
    @Volatile private var securityBootstrapped = false
    @Volatile private var foregroundActive = true
    private val securityBootstrapMutex = Mutex()
    @Volatile private var securityBootstrapJob: Deferred<Unit>? = null

    // Only allocated when a standalone Remote creates its own CoreHost (unit tests);
    // production RaApp always passes its lazy singleton CoreHost with SecurityExecutor already wired.
    private val standaloneSecurityExecutor: SecurityExecutor? = if (sharedCoreHost == null) {
        SecurityExecutor(
            store = securityStore,
            http = http,
            emit = { ev -> coreHost.dispatch(ev) },
            parentScope = scope,
            dispatcher = if (dispatcher == null || dispatcher === Dispatchers.Unconfined) Dispatchers.IO else this.dispatcher,
            defaultServer = account.server,
            defaultDeviceId = account.deviceId,
        )
    } else null

    private class PendingTerminalOpen(
        val onOpenSocket: (TerminalOpenSocketEffect) -> Unit,
        val onStateChanged: (TerminalStateChangedEffect) -> Unit,
    )

    private class ActiveTerminalStream(
        val onRelaySend: (TerminalRelaySendEffect) -> Unit,
        val onOpenSocket: (TerminalOpenSocketEffect) -> Unit,
        val onCloseSocket: (TerminalCloseSocketEffect) -> Unit,
        val onDeliver: (TerminalDeliverOutputEffect) -> Unit,
        val onStateChanged: (TerminalStateChangedEffect) -> Unit,
    )

    private val nextTerminalOpId = AtomicLong(1L)
    private val pendingTerminalOpens = ConcurrentHashMap<Long, PendingTerminalOpen>()
    private val activeTerminals = ConcurrentHashMap<String, ActiveTerminalStream>()

    internal val directExecutor: DirectExecutor = DirectExecutor(
        emit = { ev -> coreHost.dispatch(ev) },
        factory = rtcFactory,
        clock = clock,
        monotonic = monotonic,
        dispatcher = directDispatcher,
        bulkReceiveDispatcher = bulkCpuDispatcher,
        directLog = directLog,
    )

    internal var deviceLink = DeviceLink(RelayPath(sockets = { socketFactory ?: streamHttp }))

    private fun ensureSecurityConfigured() {
        if (closed) return
        if (securityConfigured.compareAndSet(false, true)) {
            coreHost.sendSecurityConfig(
                account = account.accountId,
                deviceId = account.deviceId,
                server = account.server,
                inlineCrypto = true,
                foreground = foregroundActive,
                platform = devicePlatform,
                deviceDescription = deviceDescription,
            )
        }
    }

    internal suspend fun ensureSecurityBootstrapped() {
        if (closed || securityBootstrapped) return
        ensureSecurityConfigured()
        val deferred = securityBootstrapMutex.withLock {
            if (securityBootstrapped || closed) null
            else securityBootstrapJob ?: scope.async {
                try {
                    val existing = coreHost.securityClient.status.value
                    val st = if (existing != null &&
                        (existing.bootstrap == SecurityBootstrapKind.SECURITY_BOOTSTRAP_KIND_READY ||
                            existing.bootstrap == SecurityBootstrapKind.SECURITY_BOOTSTRAP_KIND_REMOVED)
                    ) {
                        existing
                    } else {
                        coreHost.securityClient.getStatus().takeIf {
                            it.bootstrap == SecurityBootstrapKind.SECURITY_BOOTSTRAP_KIND_READY ||
                                it.bootstrap == SecurityBootstrapKind.SECURITY_BOOTSTRAP_KIND_REMOVED
                        } ?: coreHost.securityClient.bootstrap()
                    }
                    applySecurityStatusSnapshotAndPrune(st)
                    securityBootstrapped = true
                } catch (t: Throwable) {
                    securityBootstrapMutex.withLock {
                        securityBootstrapJob = null
                    }
                    if (t is CancellationException) throw t
                    throw t
                }
            }.also { securityBootstrapJob = it }
        }
        deferred?.await()
    }

    private val streamHttp by lazy {
        http.newBuilder()
            .pingInterval(STREAM_PING_SECONDS, TimeUnit.SECONDS)
            .readTimeout(0, TimeUnit.MILLISECONDS)
            .build()
    }

    private var authorityJob = SupervisorJob(scope.coroutineContext[Job])

    @Volatile var homeScopeStore: HomeScopeStore? = null
    @Volatile var uiMessageResolver: MessageResolver = { it.key }
        set(value) {
            field = value
            coreHost.resolveUiMessage = value
        }

    private val _bootstrapped = MutableStateFlow(cache == null)
    /** True once the initial encrypted cache bootstrap has been loaded and rendered into Core views. */
    val bootstrapped: StateFlow<Boolean> = _bootstrapped.asStateFlow()

    val coreHost = sharedCoreHost ?: CoreHost(
        workerDispatcher = if (dispatcher != null) this.dispatcher else null,
        clock = clock,
        monotonic = monotonic,
    )
    val homeView: StateFlow<HomeViewModel> get() = coreHost.homeView
    val projectView: StateFlow<ProjectViewModel> get() = coreHost.projectView
    val newSessionView: StateFlow<NewSessionViewModel> get() = coreHost.newSessionView
    val settingsView: StateFlow<SettingsViewModel> get() = coreHost.settingsView
    val machineStatusView: StateFlow<MachineStatusViewModel> get() = coreHost.machineStatusView
    val machineSettingsView: StateFlow<MachineSettingsViewModel> get() = coreHost.machineSettingsView
    val directDiagnosticsView: StateFlow<DirectDiagnosticsViewModel> get() = coreHost.directDiagnosticsView
    val quotaView: StateFlow<QuotaViewModel> get() = coreHost.quotaView
    val devicesView: StateFlow<DevicesViewModel> get() = coreHost.devicesView
    val clientDetailView: StateFlow<ClientDetailViewModel> get() = coreHost.clientDetailView
    val usageView: StateFlow<UsageViewModel> get() = coreHost.usageView
    val schedulesView: StateFlow<SchedulesViewModel> get() = coreHost.schedulesView
    val scheduleDetailView: StateFlow<ScheduleDetailViewModel> get() = coreHost.scheduleDetailView
    val scheduleFormView: StateFlow<ScheduleFormViewModel> get() = coreHost.scheduleFormView
    val coreNavigation: Flow<NavigateEffect> get() = coreHost.navigationEvents
    val scheduleNavigationEvents: Flow<ScheduleNavigateEffect> get() = coreHost.scheduleNavigationEvents
    fun restoreComposerEvents(sessionId: String): Flow<SessionRestoreComposerEffect> = coreHost.restoreComposerEvents(sessionId)
    val connectionView: StateFlow<ConnectionViewModel> get() = coreHost.connectionView
    val securityClient: SecurityClient get() = coreHost.securityClient
    val securityStatus: StateFlow<SecurityWorkflowStatus?> get() = coreHost.securityClient.status

    fun watchSession(sid: String, initialWindow: SessionWindowRequest? = null): Flow<SessionViewModel> = coreHost.watchSession(sid, initialWindow)
    fun currentSessionView(sid: String): SessionViewModel? = coreHost.currentSessionView(sid)
    fun updateSessionWindow(sid: String, window: SessionWindowRequest) = coreHost.updateSessionWindow(sid, window)
    fun openSession(sid: String, refreshModels: Boolean = false, refreshSettings: Boolean = false) = coreHost.openSession(sid, refreshModels, refreshSettings)
    fun abandonSessionCommand(sid: String, slotKey: String) = coreHost.abandonSessionCommand(sid, slotKey)
    fun cancelTrayItem(sid: String, requestId: String) = coreHost.cancelTrayItem(sid, requestId)
    fun ignoreTrayItem(sid: String, requestId: String) = coreHost.ignoreTrayItem(sid, requestId)
    fun promoteTrayItem(sid: String, requestId: String) = coreHost.promoteTrayItem(sid, requestId)
    fun restoreTrayItem(sid: String, requestId: String) = coreHost.restoreTrayItem(sid, requestId)
    fun retryTrayItem(sid: String, requestId: String) = coreHost.retryTrayItem(sid, requestId)
    fun resumeTrayItem(sid: String, requestId: String) = coreHost.resumeTrayItem(sid, requestId)
    fun cancelAllPaused(sid: String) = coreHost.cancelAllPaused(sid)
    fun undoCancel(sid: String) = coreHost.undoCancel(sid)
    fun setSessionQuestionIndex(sid: String, questionId: String, index: Int) = coreHost.setSessionQuestionIndex(sid, questionId, index)
    fun loadEarlierSessionHistory(sid: String, auto: Boolean = false, windowFirstSeq: Long = 0L) = coreHost.loadEarlierSessionHistory(sid, auto, windowFirstSeq)
    fun homeResolveApproval(sid: String, approvalId: String, allow: Boolean, always: Boolean = false, denyReason: String = "") = coreHost.homeResolveApproval(sid, approvalId, allow, always, denyReason)
    fun homeEditApprovalDeny(sid: String, approvalId: String, denyingOpen: Boolean) = coreHost.homeEditApprovalDeny(sid, approvalId, denyingOpen)
    fun homeAnswerQuestion(sid: String, questionId: String, optionNum: Int) = coreHost.homeAnswerQuestion(sid, questionId, optionNum)
    fun homeRetryAttention(sid: String, itemId: String) = coreHost.homeRetryAttention(sid, itemId)
    fun homeAbandonAttention(sid: String, itemId: String) = coreHost.homeAbandonAttention(sid, itemId)
    fun editApprovalDeny(sid: String, approvalId: String, denyingOpen: Boolean) = coreHost.editApprovalDeny(sid, approvalId, denyingOpen)
    fun reportApprovalLayout(
        sid: String,
        approvalId: String,
        isHome: Boolean,
        isPage: Boolean,
        bodyVersion: String,
        measured: Boolean,
        overflows: Boolean,
        atBottom: Boolean,
        setExpanded: Boolean = false,
        expanded: Boolean = false,
    ) = coreHost.reportApprovalLayout(sid, approvalId, isHome, isPage, bodyVersion, measured, overflows, atBottom, setExpanded, expanded)
    fun setSessionDockFold(sid: String, foldKey: String, folded: Boolean) = coreHost.setSessionDockFold(sid, foldKey, folded)
    fun resolveApproval(sid: String, approvalId: String, allow: Boolean, always: Boolean = false, denyReason: String = "", observedEventSeq: Long = 0L, fromPage: Boolean = false, fromNotification: Boolean = false) = coreHost.resolveApproval(sid, approvalId, allow, always, denyReason, observedEventSeq, fromPage, fromNotification)
    fun toggleQuestionOption(sid: String, questionId: String, optionNum: Int) = coreHost.toggleQuestionOption(sid, questionId, optionNum)
    fun answerQuestion(sid: String, questionId: String, optionNum: Int = 0, optionNums: List<Int> = emptyList()) = coreHost.answerQuestion(sid, questionId, optionNum, optionNums)
    fun answerPlan(sid: String, choice: PlanChoice) = coreHost.answerPlan(sid, choice)
    fun sessionSimpleCommand(sid: String, kind: SessionSimpleCommandKind) = coreHost.sessionSimpleCommand(sid, kind)
    fun renameSession(sid: String, title: String) = coreHost.renameSession(sid, title)
    fun setApprovalMode(sid: String, mode: ApprovalMode) = coreHost.setApprovalMode(sid, mode)
    fun setSessionModel(sid: String, model: String, effort: String = "") = coreHost.setSessionModel(sid, model, effort)
    fun retrySessionCommand(sid: String, slotKey: String) = coreHost.retrySessionCommand(sid, slotKey)

    init {
        wireCoreHost()
    }

    // --- M2 Effect executors ---

    private fun wireCoreHost() {
        coreHost.onDirectPreference = { eff ->
            directPrefs.setEnabled(account.server, account.deviceId, eff.machineId, eff.enabled)
        }
        coreHost.resolveUiMessage = { uiMessageResolver(it) }
        standaloneSecurityExecutor?.let { exec ->
            coreHost.onDismissUpgradeNotice = { securityStore.dismissUpgradeNotice() }
            coreHost.onSecurityEffect = exec::handleEffect
        }
        coreHost.onSecurityTokenUpdated = ::handleSecurityTokenUpdated
        coreHost.onSecurityStatusChanged = { eff ->
            if (eff.hasStatus()) {
                applySecurityStatusSnapshot(eff.status)
            }
        }
        coreHost.onDirectSignalSend = { eff -> directExecutor.signalSend(eff) }
        coreHost.onDirectPcCreate = { eff -> scope.launch(directDispatcher) { directExecutor.pcCreate(eff) } }
        coreHost.onDirectPcDescribe = { eff -> scope.launch(directDispatcher) { directExecutor.pcDescribe(eff) } }
        coreHost.onDirectPcSetRemote = { eff -> scope.launch(directDispatcher) { directExecutor.pcSetRemote(eff) } }
        coreHost.onDirectPcAddCandidates = { eff -> scope.launch(directDispatcher) { directExecutor.pcAddCandidates(eff) } }
        coreHost.onDirectPcConfirm = { eff -> scope.launch(directDispatcher) { directExecutor.pcConfirm(eff) } }
        coreHost.onDirectPcClose = { eff -> scope.launch(directDispatcher) { directExecutor.pcClose(eff) } }
        coreHost.onDirectPcSendProbe = { eff -> scope.launch(directDispatcher) { directExecutor.pcSendProbe(eff) } }
        coreHost.onDirectDcReadStats = { eff -> scope.launch(directDispatcher) { directExecutor.dcReadStats(eff) } }
        coreHost.onDirectDcSendMessage = { eff -> scope.launch(directDispatcher) { directExecutor.dcSendMessage(eff) } }
        coreHost.onDirectDcCancelSend = { eff -> scope.launch(directDispatcher) { directExecutor.dcCancelSend(eff) } }
        coreHost.onTerminalRelaySend = { eff ->
            activeTerminals[eff.streamId]?.onRelaySend?.invoke(eff)
        }
        coreHost.onTerminalOpenSocket = { eff ->
            val active = activeTerminals[eff.streamId]
            if (active != null) active.onOpenSocket(eff)
            else pendingTerminalOpens[eff.opId]?.onOpenSocket?.invoke(eff)
        }
        coreHost.onTerminalCloseSocket = { eff ->
            activeTerminals[eff.streamId]?.onCloseSocket?.invoke(eff)
        }
        coreHost.onTerminalDeliverOutput = { eff ->
            activeTerminals[eff.streamId]?.onDeliver?.invoke(eff)
        }
        coreHost.onTerminalStateChanged = { eff ->
            val active = activeTerminals[eff.streamId]
            if (active != null) active.onStateChanged(eff)
            else pendingTerminalOpens[eff.opId]?.onStateChanged?.invoke(eff)
        }
        coreHost.onSaveHomeScope = { eff ->
            homeScopeStore?.writeToken(eff.scopeToken.ifEmpty { encodeHomeScopeToken(account.localKey, eff.scopeKey) })
        }
        coreHost.onOpenStream = { eff ->
            if (eff.token.isNotEmpty() && cachedToken == null) {
                cachedToken = LoginToken(eff.token, 0L)
            }
            scope.launch { openStreamLeg(eff.legId, eff.helloFrame.toByteArray()) }
        }
        coreHost.onCloseStream = { eff -> scope.launch { closeStreamLeg(eff.legId) } }
        coreHost.onCacheRead = { eff ->
            if (cache == null) {
                if (!closed) scope.launch { executeCacheRead(eff) }
                else replySkippedCacheRead(eff)
            } else {
                enqueueCacheOp(onDrop = { replySkippedCacheRead(eff) }) { executeCacheRead(eff) }
            }
        }
        coreHost.onCacheWrite = { eff ->
            extractCacheWrite(eff)?.let { payload ->
                if (payload is CacheWritePayload.SessionOpenWrite && payload.open && !closed) {
                    cache?.pinSessionOpen(payload.sessionId)
                }
                enqueueCacheOp { writeCachePayload(payload) }
            }
        }
        coreHost.onCacheDelete = { eff ->
            if (cache != null || eff.kindCase == CacheDeleteEffect.KindCase.REMOVE_SESSION_ID || eff.kindCase == CacheDeleteEffect.KindCase.REMOVE_MACHINE_ID) {
                enqueueCacheOp { executeCacheDelete(eff) }
            }
        }
        coreHost.onScheduleReadCache = { eff ->
            enqueueCacheOp(onDrop = { coreHost.deliverScheduleCacheLoaded(eff.opId, eff.machineId) }) {
                try {
                    val rawBlob = cache?.blob(CacheBlobKeys.schedule(eff.machineId)) ?: ByteArray(0)
                    coreHost.deliverScheduleCacheLoaded(eff.opId, eff.machineId, rawBlob = rawBlob)
                } catch (e: Exception) {
                    if (e is CancellationException) throw e
                    coreHost.deliverScheduleCacheLoaded(
                        eff.opId,
                        eff.machineId,
                        error = e.message ?: e.javaClass.simpleName,
                    )
                }
            }
        }
        coreHost.onScheduleWriteCache = { eff ->
            enqueueCacheOp {
                try {
                    if (eff.machineId.isNotEmpty() && !eff.blob.isEmpty) {
                        cache?.putBlob(CacheBlobKeys.schedule(eff.machineId), eff.blob.toByteArray())
                    }
                } finally {
                    coreHost.deliverScheduleCacheWritten(eff.machineId)
                }
            }
        }
        coreHost.onScheduleDeleteCache = { eff ->
            enqueueCacheOp {
                cache?.removeBlob(CacheBlobKeys.schedule(eff.machineId))
                scheduleSeenStore?.delete(eff.machineId)
            }
        }
        coreHost.onScheduleLoadSeen = { eff ->
            enqueueCacheOp {
                if (closed) return@enqueueCacheOp
                val (tokens, err) = try {
                    scheduleSeenStore?.load(eff.machineId) to ""
                } catch (e: Exception) {
                    if (e is CancellationException) throw e
                    null to (e.message ?: e.javaClass.simpleName)
                }
                if (!closed) {
                    coreHost.deliverScheduleSeenLoaded(
                        eff.machineId,
                        tokens ?: emptyList(),
                        found = tokens != null && err.isEmpty(),
                        error = err,
                        opId = eff.opId,
                    )
                }
            }
        }
        coreHost.onScheduleSaveSeen = { eff ->
            enqueueCacheOp { scheduleSeenStore?.save(eff.machineId, eff.tokensList) }
        }
        coreHost.onScheduleDismissNotifications = { eff ->
            onDismissScheduleNotifications(eff.runsList)
        }
        coreHost.onUsageCacheWrite = { eff ->
            val mid = eff.machineId
            enqueueCacheOp {
                try {
                    if (mid.isNotEmpty() && !eff.rawSnapshot.isEmpty && eff.preset in CacheBlobKeys.usagePresets) {
                        cache?.putBlob(CacheBlobKeys.usage(mid, eff.preset), eff.rawSnapshot.toByteArray())
                    }
                } finally {
                    if (mid.isNotEmpty()) coreHost.deliverUsageCacheWritten(mid)
                }
            }
        }
        coreHost.onUsageCacheRequest = { eff ->
            val mid = eff.machineId
            if (mid.isNotEmpty()) {
                if (eff.deleteCache) {
                    usageHydratedMachines.remove(mid)
                    enqueueCacheOp { removeUsageBlobs(mid) }
                } else {
                    coreHost.hydrateUsageCache(mid)
                }
            }
        }
        coreHost.onHydrateUsageCache = { mid ->
            if (mid.isNotEmpty() && cache != null && usageHydratedMachines.add(mid)) {
                enqueueCacheOp {
                    for (preset in CacheBlobKeys.usagePresets) {
                        val bytes = runCatchingCancellable { cache?.blob(CacheBlobKeys.usage(mid, preset)) }.getOrNull() ?: continue
                        if (bytes.isNotEmpty()) {
                            coreHost.deliverUsageCacheLoadedRaw(mid, preset, bytes)
                        }
                    }
                }
            }
        }
        coreHost.onConnectionQualityStore = { eff ->
            when (eff.op) {
                1 -> {
                    val store = connectionQualityStore
                    if (store == null) {
                        coreHost.deliverConnectionQualityLoaded(ByteArray(0))
                    } else {
                        enqueueCacheOp(onDrop = { coreHost.deliverConnectionQualityLoaded(ByteArray(0)) }) {
                            val payload = try {
                                store.load() ?: ByteArray(0)
                            } catch (e: Exception) {
                                if (e is CancellationException) throw e
                                ByteArray(0)
                            }
                            coreHost.deliverConnectionQualityLoaded(payload)
                        }
                    }
                }
                2 -> {
                    val store = connectionQualityStore
                    if (store != null && !eff.payload.isEmpty) {
                        val bytes = eff.payload.toByteArray()
                        enqueueCacheOp { store.save(bytes) }
                    }
                }
                3 -> {
                    val store = connectionQualityStore
                    if (store != null) {
                        enqueueCacheOp { store.delete() }
                    }
                }
            }
        }
    }

    // --- Security Status & Workflow Hooks ---

    private fun handleSecurityTokenUpdated(eff: SecurityTokenUpdatedEffect) {
        if (closed) return
        if (eff.cleared) {
            cachedToken = null
            scope.launch { runCatchingCancellable { securityStore.clearLoginToken(account.server, account.deviceId) } }
            return
        }
        val tok = LoginToken(eff.token, eff.expiresMs)
        cachedToken = tok
        scope.launch { runCatchingCancellable { securityStore.saveLoginToken(account.server, account.deviceId, tok) } }
    }

    private fun applySecurityStatusSnapshot(status: SecurityWorkflowStatus) {
        if (status.removed) {
            cachedToken = null
            scope.launch { runCatchingCancellable { securityStore.clearLoginToken(account.server, account.deviceId) } }
        }
    }

    internal suspend fun applySecurityStatusSnapshotAndPrune(status: SecurityWorkflowStatus) {
        if (status.removed) {
            cachedToken = null
            runCatchingCancellable { securityStore.clearLoginToken(account.server, account.deviceId) }
        }
        coreHost.dispatchAndWait(CoreEvent.getDefaultInstance())
    }

    // --- Stream Driver ---

    internal suspend fun openStreamLeg(
        legId: Long,
        helloFrame: ByteArray,
        onRawFrame: suspend (Long, ByteArray) -> Unit = { id, raw -> coreHost.dispatchStreamRawFrame(id, raw) },
        onClosed: (StreamClosedEvent) -> Unit = { ev -> sendEvent { setTransport(TransportEvent.newBuilder().setStreamClosed(ev)) } },
    ) {
        if (this.closed) return
        if (helloFrame.isEmpty()) {
            closeStreamLeg(0L)
            onClosed(
                StreamClosedEvent.newBuilder()
                    .setLegId(legId)
                    .setReason(StreamCloseReason.STREAM_CLOSE_REASON_TRANSPORT_ERROR)
                    .setDiagnosticDetail("missing_hello_frame")
                    .build(),
            )
            return
        }
        val url = account.server.replaceFirst(Regex("^http"), "ws") + "/v1/stream"
        val queuedBytes = AtomicLong()
        val frames = Channel<ByteArray>(frameQueue, onUndeliveredElement = { queuedBytes.addAndGet(-it.size.toLong()) })
        val signalQueuedBytes = AtomicLong()
        val signalFrames = Channel<ByteArray>(STREAM_SIGNAL_QUEUE_FRAMES, onUndeliveredElement = { signalQueuedBytes.addAndGet(-it.size.toLong()) })
        val leg = ActiveStreamLeg(legId)
        val overflowed = AtomicBoolean(false)
        val closeCode = AtomicInteger(0)
        val streamError = java.util.concurrent.atomic.AtomicReference<Throwable?>(null)

        val prevLeg = synchronized(streamLock) {
            if (this.closed) return
            val prev = activeLeg
            if (prev != null) {
                prev.detached = true
                prev.socket?.let { directExecutor.detachLeg(it) }
            }
            activeLeg = leg
            prev
        }
        prevLeg?.let { old ->
            old.job?.cancel()
            old.socket?.cancel()
        }

        val listener = object : FrameListener() {
            override fun onOpen(stream: FrameStream) {
                val valid = synchronized(streamLock) {
                    if (this@Remote.closed || leg.detached || activeLeg !== leg) {
                        false
                    } else if (leg.socket != null && leg.socket !== stream) {
                        false
                    } else {
                        if (leg.socket == null) leg.socket = stream
                        true
                    }
                }
                if (!valid) {
                    stream.cancel()
                    return
                }
                if (helloFrame.isEmpty()) {
                    streamError.compareAndSet(null, IllegalStateException("missing_hello_frame"))
                    cleanup({ stream.cancel() }, { frames.close() }, { signalFrames.close() })
                    return
                }
                stream.send(helloFrame)
                val attached = synchronized(streamLock) {
                    if (!this@Remote.closed && !leg.detached && activeLeg === leg && leg.socket === stream) {
                        directExecutor.attachLeg(stream)
                        true
                    } else {
                        directExecutor.detachLeg(stream)
                        false
                    }
                }
                if (!attached) {
                    stream.cancel()
                }
            }

            override fun onFrame(stream: FrameStream, bytes: ByteArray) {
                if (isDirectSignalServerFrame(bytes)) {
                    if (signalQueuedBytes.addAndGet(bytes.size.toLong()) <= STREAM_SIGNAL_QUEUE_BYTES) {
                        if (signalFrames.trySend(bytes).isFailure) {
                            signalQueuedBytes.addAndGet(-bytes.size.toLong())
                        }
                    } else {
                        signalQueuedBytes.addAndGet(-bytes.size.toLong())
                    }
                    return
                }
                fun dropStream() {
                    overflowed.set(true)
                    cleanup({ stream.cancel() }, { frames.close() }, { signalFrames.close() })
                }
                if (bytes.size > STREAM_FRAME_BYTES) {
                    dropStream()
                    return
                }
                if (queuedBytes.addAndGet(bytes.size.toLong()) > STREAM_QUEUE_BYTES) {
                    queuedBytes.addAndGet(-bytes.size.toLong())
                    dropStream()
                    return
                }
                if (frames.trySend(bytes).isFailure) {
                    queuedBytes.addAndGet(-bytes.size.toLong())
                    dropStream()
                }
            }

            override fun onClosing(stream: FrameStream, code: Int) {
                closeCode.compareAndSet(0, code)
                cleanup({ stream.close() }, { frames.close() }, { signalFrames.close() })
            }

            override fun onEnd(stream: FrameStream, code: Int) {
                closeCode.compareAndSet(0, code)
                cleanup({ frames.close() }, { signalFrames.close() })
            }

            override fun onFailure(stream: FrameStream, error: Throwable) {
                streamError.compareAndSet(null, error)
                cleanup({ frames.close() }, { signalFrames.close() })
            }
        }

        val socket = deviceLink.path.openStream(url, listener)
        // Registered as the active leg before it runs: a stream that fails at once
        // must still find itself current and report its close to Core.
        val legJob = scope.launch(start = CoroutineStart.LAZY) {
            var notifyClose = true
            val signalJob = launch(directDispatcher) {
                for (raw in signalFrames) {
                    ensureActive()
                    signalQueuedBytes.addAndGet(-raw.size.toLong())
                    onRawFrame(legId, raw)
                }
            }
            try {
                for (raw in frames) {
                    ensureActive()
                    queuedBytes.addAndGet(-raw.size.toLong())
                    if (overflowed.get()) break
                    onRawFrame(legId, raw)
                }
            } catch (e: CancellationException) {
                notifyClose = false
                throw e
            } catch (e: Exception) {
                streamError.compareAndSet(null, e)
            } finally {
                cleanup({ signalJob.cancel() }, { signalFrames.cancel() })
                val wasCurrent = synchronized(streamLock) {
                    leg.detached = true
                    directExecutor.detachLeg(socket)
                    if (activeLeg === leg) {
                        activeLeg = null
                        true
                    } else {
                        false
                    }
                }
                cleanup({ socket.cancel() }, { frames.cancel() })
                if (notifyClose && wasCurrent) {
                    val code = closeCode.get()
                    val err = streamError.get()
                    val reason = when {
                        overflowed.get() -> StreamCloseReason.STREAM_CLOSE_REASON_BACKLOG_OVERFLOW
                        code == POLICY_VIOLATION -> StreamCloseReason.STREAM_CLOSE_REASON_POLICY_VIOLATION
                        err != null && unresolvedHost(err) -> StreamCloseReason.STREAM_CLOSE_REASON_UNRESOLVED_HOST
                        err is java.io.InterruptedIOException -> StreamCloseReason.STREAM_CLOSE_REASON_TIMEOUT
                        err != null -> StreamCloseReason.STREAM_CLOSE_REASON_TRANSPORT_ERROR
                        else -> StreamCloseReason.STREAM_CLOSE_REASON_DISCONNECTED
                    }
                    val detail = when {
                        overflowed.get() -> "stream_overflow"
                        err != null -> err.javaClass.simpleName + (err.message?.takeIf { it.isNotEmpty() }?.let { ": $it" } ?: "")
                        else -> ""
                    }
                    onClosed(
                        StreamClosedEvent.newBuilder()
                            .setLegId(legId)
                            .setReason(reason)
                            .setWsCloseCode(if (code > 0) code else 0)
                            .setDiagnosticDetail(detail)
                            .build(),
                    )
                }
            }
        }

        val stillActive = synchronized(streamLock) {
            if (this.closed || leg.detached || activeLeg !== leg) {
                false
            } else {
                leg.socket = socket
                leg.job = legJob
                true
            }
        }
        if (!stillActive) {
            directExecutor.detachLeg(socket)
            legJob.cancel()
            socket.cancel()
            cleanup({ frames.cancel() }, { signalFrames.cancel() })
            return
        }
        legJob.start()
    }

    private fun closeStreamLeg(legId: Long) {
        val toClose = synchronized(streamLock) {
            val cur = activeLeg
            if (cur != null && (legId == 0L || cur.legId == legId)) {
                cur.detached = true
                activeLeg = null
                cur.socket?.let { directExecutor.detachLeg(it) }
                cur
            } else {
                null
            }
        }
        toClose?.let {
            it.job?.cancel()
            it.socket?.cancel()
        }
    }

    // --- Security Gate: Opening wire & cached objects ---

    private fun sessionMachineId(sessionId: String): String =
        coreHost.currentSessionView(sessionId)?.header?.machineId.orEmpty()

    // --- Storage Executor ---

    private fun replySkippedCacheRead(eff: CacheReadEffect) {
        when (eff.kindCase) {
            CacheReadEffect.KindCase.BOOTSTRAP -> {
                sendEvent {
                    setLifecycle(
                        LifecycleEvent.newBuilder().setCacheBootstrapLoaded(
                            CacheBootstrapLoadedEvent.newBuilder()
                                .setOpId(eff.bootstrap.opId)
                                .setError("cache_cleared"),
                        ),
                    )
                }
                _bootstrapped.value = true
            }
            CacheReadEffect.KindCase.EVENTS -> {
                val req = eff.events
                sendEvent {
                    setLifecycle(
                        LifecycleEvent.newBuilder().setCacheEventsLoaded(
                            CacheEventsLoadedEvent.newBuilder()
                                .setOpId(req.opId)
                                .setSessionId(req.sessionId),
                        ),
                    )
                }
            }
            else -> {}
        }
    }

    private suspend fun executeCacheRead(eff: CacheReadEffect) {
        when (eff.kindCase) {
            CacheReadEffect.KindCase.BOOTSTRAP -> {
                val b = CacheBootstrapLoadedEvent.newBuilder().setOpId(eff.bootstrap.opId)
                try {
                    ensureSecurityBootstrapped()
                    b.addAllRawMachines(cache?.machines().orEmpty().map { ByteString.copyFrom(it) })
                        .addAllRawSessions(cache?.sessions().orEmpty().map { ByteString.copyFrom(it) })
                    cache?.blob(PROJECT_PREFS)?.let { b.setRawPrefs(ByteString.copyFrom(it)) }
                    homeScopeStore?.readToken()?.takeIf { it.isNotEmpty() }?.let { b.setHomeScopeToken(it) }
                    deriveScopeKey(account.localKey, "home-scope").takeIf { it.isNotEmpty() }?.let { b.setScopeHmacKey(ByteString.copyFrom(it)) }
                } catch (e: Exception) {
                    if (e is CancellationException) throw e
                    report(e)
                    b.setError(e.message ?: e.javaClass.simpleName)
                }
                try {
                    coreHost.dispatchAndWait(CoreEvent.newBuilder().setLifecycle(LifecycleEvent.newBuilder().setCacheBootstrapLoaded(b)).build())
                } finally {
                    _bootstrapped.value = true
                }
            }
            CacheReadEffect.KindCase.EVENTS -> {
                val req = eff.events
                val sid = req.sessionId
                val b = CacheEventsLoadedEvent.newBuilder().setOpId(req.opId).setSessionId(sid)
                try {
                    val raw = if (req.beforeSeq != 0L) {
                        cache?.eventsBefore(sid, req.beforeSeq, if (req.limit > 0) req.limit else 200).orEmpty()
                    } else if (req.newest) {
                        cache?.newestEvents(sid, if (req.limit > 0) req.limit else CACHE_EVENT_PAGE).orEmpty()
                    } else {
                        cache?.eventPage(sid, req.afterSeq, if (req.limit > 0) req.limit else CACHE_EVENT_PAGE).orEmpty()
                    }
                    b.addAllRawEvents(raw.map { ByteString.copyFrom(it) })
                    if (req.includeSnapshot) {
                        cache?.blob(CacheBlobKeys.snapshot(sid))?.takeIf { it.isNotEmpty() }?.let {
                            b.setRawSnapshot(ByteString.copyFrom(it))
                        }
                    }
                } catch (e: Exception) {
                    if (e is CancellationException) throw e
                    report(e)
                    b.setError(e.message ?: e.javaClass.simpleName)
                }
                sendEvent { setLifecycle(LifecycleEvent.newBuilder().setCacheEventsLoaded(b)) }
            }
            else -> {}
        }
    }

    private fun extractCacheWrite(eff: CacheWriteEffect): CacheWritePayload? {
        if (cache == null) return null
        return when (eff.kindCase) {
            CacheWriteEffect.KindCase.PUT_MACHINE -> {
                val m = eff.putMachine
                if (m.machineId.isNotEmpty() && !m.raw.isEmpty) {
                    CacheWritePayload.MachineWrite(m.machineId, m.raw.toByteArray())
                } else null
            }
            CacheWriteEffect.KindCase.PUT_SESSION -> {
                val s = eff.putSession
                if (s.sessionId.isNotEmpty() && !s.raw.isEmpty) {
                    CacheWritePayload.SessionWrite(s.sessionId, s.machineId, s.raw.toByteArray())
                } else null
            }
            CacheWriteEffect.KindCase.KEEP_OWNER -> {
                val k = eff.keepOwner
                if (k.sessionId.isNotEmpty() && k.machineId.isNotEmpty()) {
                    CacheWritePayload.KeepOwnerWrite(k.sessionId, k.machineId)
                } else null
            }
            CacheWriteEffect.KindCase.WRITE_STORED_EVENTS -> {
                val we = eff.writeStoredEvents
                val rows = we.rowsList.mapNotNull { row ->
                    if (row.seq == 0L || row.raw.isEmpty) null else row.seq to row.raw.toByteArray()
                }
                val rawSnap = we.rawSnapshot.takeIf { !it.isEmpty }?.toByteArray()
                if (we.sessionId.isNotEmpty() && (rows.isNotEmpty() || rawSnap != null)) {
                    CacheWritePayload.EventsWrite(we.sessionId, rows, rawSnap)
                } else null
            }
            CacheWriteEffect.KindCase.RAW_WRITE_PREFS -> {
                if (!eff.rawWritePrefs.isEmpty) CacheWritePayload.PrefsWrite(eff.rawWritePrefs.toByteArray()) else null
            }
            CacheWriteEffect.KindCase.SET_SESSION_OPEN -> {
                CacheWritePayload.SessionOpenWrite(eff.setSessionOpen.sessionId, eff.setSessionOpen.open)
            }
            else -> null
        }
    }

    private suspend fun writeCachePayload(payload: CacheWritePayload) {
        when (payload) {
            is CacheWritePayload.MachineWrite -> cache?.putMachine(payload.machineId, payload.raw)
            is CacheWritePayload.SessionWrite -> cache?.putSession(payload.sessionId, payload.machineId, payload.raw)
            is CacheWritePayload.KeepOwnerWrite -> cache?.keepOwner(payload.sessionId, payload.machineId)
            is CacheWritePayload.EventsWrite -> {
                if (payload.rows.isNotEmpty()) cache?.putEvents(payload.sessionId, payload.rows)
                if (payload.rawSnapshot != null) cache?.putBlob(CacheBlobKeys.snapshot(payload.sessionId), payload.rawSnapshot)
            }
            is CacheWritePayload.PrefsWrite -> cache?.putBlob(PROJECT_PREFS, payload.raw)
            is CacheWritePayload.SessionOpenWrite -> cache?.setSessionOpen(payload.sessionId, payload.open)
        }
    }

    private suspend fun executeCacheDelete(eff: CacheDeleteEffect) {
        try {
            when (eff.kindCase) {
                CacheDeleteEffect.KindCase.DROP_EVENTS_SESSION_ID ->
                    cache?.dropEvents(eff.dropEventsSessionId)
                CacheDeleteEffect.KindCase.REMOVE_SESSION_ID -> {
                    val sid = eff.removeSessionId
                    cache?.removeSession(sid)
                    runCatchingCancellable { onSessionRemoved(sid) }
                }
                CacheDeleteEffect.KindCase.UNLIST_SESSION_ID ->
                    cache?.unlistSession(eff.unlistSessionId)
                CacheDeleteEffect.KindCase.REMOVE_MACHINE_ID -> {
                    val mid = eff.removeMachineId
                    usageHydratedMachines.remove(mid)
                    cache?.removeMachine(mid)
                }
                CacheDeleteEffect.KindCase.DROP_MACHINE_EVENT_CACHES_ID ->
                    cache?.dropMachineEventCaches(eff.dropMachineEventCachesId)
                else -> {}
            }
        } catch (e: Exception) {
            if (e is CancellationException) throw e
            report(e)
        }
    }

    private inline fun sendEvent(
        block: CoreEvent.Builder.() -> Unit,
    ) = coreHost.dispatch(CoreEvent.newBuilder().apply(block).build())

    // --- Lifecycle ---

    fun start() {
        running = true
        if (!authorityJob.isActive) authorityJob = SupervisorJob(scope.coroutineContext[Job])
        if (rtcFactory != null) {
            scope.launch(Dispatchers.Default) { runCatchingCancellable { rtcFactory.prewarm() } }
        }
        coreHost.sendTransportConfig(
            supported = rtcFactory != null,
            account = account.accountId,
            protocolVersion = PEER_PROTOCOL_VERSION,
            serverHost = directServerHost,
            configuredStun = directConfiguredStun,
            platformAgent = "android",
        )
        coreHost.sendDirectPreferencesLoaded(
            runCatching { directPrefs.allEnabled(account.server, account.deviceId) }.getOrDefault(emptyMap()),
        )
        ensureSecurityConfigured()
        val token = homeScopeStore?.readToken().orEmpty()
        val hmacKey = deriveScopeKey(account.localKey, "home-scope")
        scope.launch {
            runCatchingCancellable {
                ensureSecurityBootstrapped()
                if (!running || closed) return@launch
                coreHost.syncLifecycle(SyncLifecycleKind.SYNC_LIFECYCLE_KIND_START, token, hmacKey)
            }.onFailure {
                if (running && !closed) {
                    coreHost.syncLifecycle(SyncLifecycleKind.SYNC_LIFECYCLE_KIND_START, token, hmacKey)
                }
            }
        }
    }

    fun stop() {
        running = false
        authorityJob.cancel()
        directExecutor.detachAll()
        closeStreamLeg(0L)
        coreHost.securityClient.rejectAll()
        coreHost.syncLifecycle(SyncLifecycleKind.SYNC_LIFECYCLE_KIND_STOP)
        scope.launch { if (!running) closeStreamLeg(0L) }
    }

    fun foregroundChanged(foreground: Boolean) {
        foregroundActive = foreground
        coreHost.sendSecurityForeground(foreground)
        coreHost.syncLifecycle(
            if (foreground) SyncLifecycleKind.SYNC_LIFECYCLE_KIND_FOREGROUND
            else SyncLifecycleKind.SYNC_LIFECYCLE_KIND_BACKGROUND,
        )
    }

    fun networkChanged(signature: String, available: Boolean) = coreHost.networkChanged(available, signature)
    suspend fun retryDirect(machineId: String): Boolean = coreHost.retryDirectNow(machineId)
    fun reconnectNow() = coreHost.syncLifecycle(SyncLifecycleKind.SYNC_LIFECYCLE_KIND_RECONNECT_NOW)
    fun retryLogin() = coreHost.syncLifecycle(SyncLifecycleKind.SYNC_LIFECYCLE_KIND_RETRY_LOGIN)
    fun retrySessionLoad(sid: String) = coreHost.retrySessionLoad(sid)
    fun startSharedFileDownload(sessionId: String, fileId: String, autoOpenIfStaying: Boolean = true) = coreHost.startSharedFileDownload(sessionId, fileId, autoOpenIfStaying)
    fun pauseSharedFileDownload(sessionId: String, fileId: String) = coreHost.pauseSharedFileDownload(sessionId, fileId)
    fun cancelSharedFileDownload(sessionId: String, fileId: String) = coreHost.cancelSharedFileDownload(sessionId, fileId)
    fun deleteSharedFileLocal(sessionId: String, fileId: String) = coreHost.deleteSharedFileLocal(sessionId, fileId)
    fun setVisibleSession(ownerId: String, sessionId: String) = coreHost.setVisibleSession(ownerId, sessionId)
    fun forgetSharedFileSession(sessionId: String) = coreHost.forgetSharedFileSession(sessionId)
    fun clearAllSharedFiles() = coreHost.clearAllSharedFiles()
    suspend fun clearAllSharedFilesAndWait() = coreHost.clearAllSharedFilesAndWait()
    fun reportSharedFileDurationProbed(sessionId: String, fileId: String, durationMs: Long) = coreHost.reportSharedFileDurationProbed(sessionId, fileId, durationMs)
    fun reportSharedFileLocalMissing(sessionId: String, fileId: String) = coreHost.reportSharedFileLocalMissing(sessionId, fileId)
    fun openDraft(scope: DraftScope, machineId: String = "") = coreHost.openDraft(scope, machineId)
    fun setDraftText(scope: DraftScope, text: String) = coreHost.setDraftText(scope, text)
    fun reserveDraftSlots(scope: DraftScope, reservationId: String, imageSlots: Int, fileSlots: Int) = coreHost.reserveDraftSlots(scope, reservationId, imageSlots, fileSlots)
    fun releaseDraftSlots(scope: DraftScope, reservationId: String) = coreHost.releaseDraftSlots(scope, reservationId)
    fun addDraftItems(scope: DraftScope, items: List<DraftPickedItem>, reservationId: String = "") = coreHost.addDraftItems(scope, items, reservationId)
    fun removeDraftItem(scope: DraftScope, itemId: String) = coreHost.removeDraftItem(scope, itemId)
    fun retryDraftItem(scope: DraftScope, itemId: String) = coreHost.retryDraftItem(scope, itemId)
    fun setDraftOriginal(scope: DraftScope, original: Boolean) = coreHost.setDraftOriginal(scope, original)
    fun forgetDraftSession(sessionId: String) = coreHost.forgetDraftSession(sessionId)
    fun clearAllDrafts() = coreHost.clearAllDrafts()
    suspend fun clearAllDraftsAndWait() = coreHost.clearAllDraftsAndWait()
    fun showDraftNotice(scope: DraftScope, text: String) = coreHost.showDraftNotice(scope, text)
    fun pauseAttachmentUpload(scope: DraftScope, itemId: String) = coreHost.pauseAttachmentUpload(scope, itemId)
    fun resumeAttachmentUpload(scope: DraftScope, itemId: String) = coreHost.resumeAttachmentUpload(scope, itemId)
    fun sendDraftSession(sessionId: String, mode: SendMode = SendMode.SEND_MODE_STEER) = coreHost.sendDraftSession(sessionId, mode)
    fun putBackDraftInput(sessionId: String, requestId: String) = coreHost.putBackDraftInput(sessionId, requestId)
    fun openDraftImageViewer(scope: DraftScope, index: Int) = coreHost.openDraftImageViewer(scope, index)
    fun navigateDraftImageViewer(scope: DraftScope, delta: Int = 0, setIndex: Boolean = false, index: Int = 0) = coreHost.navigateDraftImageViewer(scope, delta, setIndex, index)
    fun closeDraftImageViewer(scope: DraftScope) = coreHost.closeDraftImageViewer(scope)
    fun openSessionImageViewer(sid: String, seq: Long = 0L, imageIndex: Int = 0, viewerIndex: Int = 0) = coreHost.openSessionImageViewer(sid, seq, imageIndex, viewerIndex)
    fun navigateSessionImageViewer(sid: String, delta: Int = 0, setIndex: Boolean = false, index: Int = 0) = coreHost.navigateSessionImageViewer(sid, delta, setIndex, index)
    fun closeSessionImageViewer(sid: String) = coreHost.closeSessionImageViewer(sid)

    private fun detachAndStop(): Job? {
        closed = true
        running = false
        val (writerJob, dropped) = synchronized(pendingCacheOps) {
            cacheClosed = true
            val pending = pendingCacheOps.toList()
            pendingCacheOps.clear()
            cacheWriterJob to pending
        }
        for (op in dropped) {
            runCatching { op.onDrop?.invoke() }
        }
        cleanup(
            { authorityJob.cancel() },
            { securityBootstrapJob?.cancel() },
            { closeStreamLeg(0L) },
            { directExecutor.close() },
            { deviceLink.closeStreams() },
            { standaloneSecurityExecutor?.close() },
            {
                if (standaloneSecurityExecutor != null) coreHost.securityClient.rejectAll()
                else coreHost.clearRemoteCallbacks()
            },
        )
        return writerJob
    }

    fun close() {
        detachAndStop()
        cleanup(
            { cache?.close() },
            {
                scope.launch {
                    try {
                        closeStreamLeg(0L)
                    } finally {
                        try {
                            if (standaloneSecurityExecutor != null) coreHost.close()
                        } finally {
                            scope.cancel()
                        }
                    }
                }
            },
        )
    }

    /**
     * Detaches from [coreHost], discards queued unstarted cache operations, and waits for any
     * in-flight cache operation and cache maintenance job to finish before returning. Callers
     * clearing shared local tables (e.g. logout) must await this before `clearAllTables()`.
     */
    suspend fun closeAndDrainCache() {
        val writerJob = detachAndStop()
        try {
            writerJob?.join()
        } finally {
            withContext(NonCancellable) {
                try {
                    cache?.closeAndDrain()
                } finally {
                    try {
                        closeStreamLeg(0L)
                    } finally {
                        try {
                            if (standaloneSecurityExecutor != null) coreHost.close()
                        } finally {
                            scope.cancel()
                        }
                    }
                }
            }
        }
    }

    internal fun prepareForTest(sessions: Map<String, SessionViewModel> = emptyMap()) {
        check(!running) { "showForTest on a started Remote" }
        _bootstrapped.value = true
        coreHost.runOnWorkerBlocking {
            coreHost.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setTransport(TransportEvent.newBuilder().setTransportConfig(
                        TransportConfigEvent.newBuilder()
                            .setSupported(rtcFactory != null)
                            .setAccount(account.accountId)
                            .setProtocolVersion(PEER_PROTOCOL_VERSION)
                            .setServerHost(directServerHost)
                            .setConfiguredStun(directConfiguredStun)
                            .setPlatformAgent("android"),
                    ))
                    .build(),
            )
            coreHost.dispatchOnWorker(
                CoreEvent.newBuilder()
                    .setTransport(TransportEvent.newBuilder().setDirectPreferencesLoaded(
                        DirectPreferencesLoadedEvent.newBuilder().apply {
                            for ((id, en) in runCatching { directPrefs.allEnabled(account.server, account.deviceId) }.getOrDefault(emptyMap())) {
                                addEntries(DirectPreferenceEntry.newBuilder().setMachineId(id).setEnabled(en))
                            }
                        },
                    ))
                    .build(),
            )
            coreHost.showViewsForTest(sessions = sessions)
        }
    }

    // --- S6 Security Management & Recovery (delegated to Core SecurityClient) ---

    private suspend inline fun <T> withSecurity(block: suspend SecurityClient.() -> T): T {
        ensureSecurityBootstrapped()
        return coreHost.securityClient.block()
    }

    suspend fun refreshDevices() {
        ensureSecurityConfigured()
        coreHost.refreshDevices()
    }

    suspend fun setPushTarget(type: PushType, target: String, kinds: List<NotifyKind>): SetPushTargetResponse {
        ensureSecurityConfigured()
        val res = coreHost.pushRpc {
            setTarget = true
            pushType = type.number
            this.target = target
            addAllKinds(kinds)
        }
        if (!res.ok) throw PushRpcException(res.error.ifEmpty { "push rpc failed" }, res.retryable)
        return SetPushTargetResponse.newBuilder().setEnabled(res.enabled).build()
    }

    fun renewLeaseIfNeeded() = renewLease(force = false)

    private fun renewLease(force: Boolean): Job =
        scope.launch {
            try {
                withContext(authorityJob) {
                    applySecurityStatusSnapshot(withSecurity { renewLease(force) })
                }
            } catch (e: Exception) {
                if (e is CancellationException) throw e
                report(e)
            }
        }

    // --- Media & Terminal ---

    sealed interface ImageResult {
        class Loaded(val payload: ImagePayload) : ImageResult
        data class Unavailable(val note: MessageText, val canRetry: Boolean) : ImageResult
    }

    suspend fun image(sid: String, imageId: String): ImageResult = withContext(dispatcher) {
        ensureSecurityConfigured()
        val cacheKey = "$sid/$imageId"
        val cachedBytes = runCatchingCancellable { cache?.image(cacheKey) }.getOrNull()
        val res = coreHost.fetchSessionImage(
            sessionId = sid,
            imageId = imageId,
            cachedEnvelope = cachedBytes,
            machineId = sessionMachineId(sid),
        )
        if (res.status == SessionImageLoadStatus.SESSION_IMAGE_LOAD_STATUS_OK) {
            if (!closed && !res.cacheEnvelopeBytes.isEmpty) {
                val envBytes = res.cacheEnvelopeBytes.toByteArray()
                enqueueCacheOp { runCatchingCancellable { cache?.putImage(cacheKey, envBytes) } }
            }
            ImageResult.Loaded(
                ImagePayload.newBuilder()
                    .setFormat(res.format)
                    .setWidth(res.width)
                    .setHeight(res.height)
                    .setData(res.data)
                    .build(),
            )
        } else {
            ImageResult.Unavailable(coreTextToMessageText(res.noteText), res.canRetry)
        }
    }

    suspend fun reportImageFetchFailure(
        sid: String,
        imageId: String,
        online: Boolean,
        reason: String,
    ): ImageResult.Unavailable = withContext(dispatcher) {
        val res = coreHost.fetchSessionImage(
            sessionId = sid,
            imageId = imageId,
            machineId = sessionMachineId(sid),
            shellStatus = SessionImageLoadStatus.SESSION_IMAGE_LOAD_STATUS_ERROR,
            shellErrorCode = if (online) "" else "offline",
            shellErrorReason = if (online) reason else "",
        )
        ImageResult.Unavailable(coreTextToMessageText(res.noteText), res.canRetry)
    }

    suspend fun openTerminal(sid: String, listener: TermListener, terminalId: String = ""): TermConn {
        if (this.closed) throw MessageException(UiMessages.terminalAndroidClosed().messageText())
        ensureSecurityConfigured()
        if (this.closed) throw MessageException(UiMessages.terminalAndroidClosed().messageText())
        val sessionMachineId = sessionMachineId(sid)
        val opId = nextTerminalOpId.getAndIncrement()
        val opened = CompletableDeferred<Unit>()
        val closed = AtomicBoolean(false)
        val streamIdRef = java.util.concurrent.atomic.AtomicReference("")
        class LegEntry {
            @Volatile var stream: FrameStream? = null
            @Volatile var onReportClose: ((String, Boolean, Boolean) -> Unit)? = null
            val ended = AtomicBoolean(false)
            fun closeNow() {
                if (ended.compareAndSet(false, true)) {
                    stream?.cancel()
                }
            }
        }
        val sockets = ConcurrentHashMap<ByteString, LegEntry>()
        val url = account.server.replaceFirst(Regex("^http"), "ws") + "/v1/term"
        val inPendingFrames = java.util.concurrent.atomic.AtomicInteger(0)
        val inPendingBytes = AtomicLong(0L)
        val maxInboundFrames = java.util.concurrent.atomic.AtomicInteger(512)
        val maxInboundBytes = AtomicLong(2L shl 20)
        val maxInboundFrameBytes = java.util.concurrent.atomic.AtomicInteger(1 shl 20)

        fun closeSocket(legId: ByteString) {
            if (legId.isEmpty) {
                for (key in sockets.keys.toList()) {
                    sockets.remove(key)?.let { entry -> runCatching { entry.closeNow() } }
                }
                return
            }
            sockets.remove(legId)?.let { entry -> runCatching { entry.closeNow() } }
        }

        val closeReasonRef = java.util.concurrent.atomic.AtomicReference(TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED)
        val stream = deviceLink.openStream(stop = { reason ->
            if (closed.compareAndSet(false, true)) {
                pendingTerminalOpens.remove(opId)
                val sidStr = streamIdRef.get()
                if (sidStr.isNotEmpty()) activeTerminals.remove(sidStr)
                coreHost.terminalClose(sidStr, opId)
                val remaining = ArrayList<LegEntry>()
                for (key in sockets.keys.toList()) {
                    sockets.remove(key)?.let { remaining.add(it) }
                }
                val actions = ArrayList<() -> Unit>(remaining.size + 1)
                for (entry in remaining) actions.add { entry.closeNow() }
                actions.add {
                    opened.completeExceptionally(MessageException(reason ?: UiMessages.terminalAndroidClosed().messageText()))
                }
                cleanup(*actions.toTypedArray())
            }
        }, onClose = { reason -> listener.onClose(reason, closeReasonRef.get()) })
        fun finish(reason: MessageText? = null, closeReason: TerminalStateReason = TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED) {
            if (closeReason != TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED) {
                closeReasonRef.set(closeReason)
            }
            stream.end(reason)
        }
        fun reserveInbound(size: Int): Boolean {
            if (size > maxInboundFrameBytes.get() ||
                inPendingFrames.incrementAndGet() > maxInboundFrames.get() ||
                inPendingBytes.addAndGet(size.toLong()) > maxInboundBytes.get()
            ) {
                finish(UiMessages.errorsTerminalOutputBacklogReconnectForTheLatestDisplay().messageText(), TerminalStateReason.TERMINAL_STATE_REASON_OUTPUT_BACKLOG)
                return false
            }
            return true
        }

        fun openSocket(eff: TerminalOpenSocketEffect) {
            if (closed.get()) return
            if (eff.maxInboundFrames > 0) maxInboundFrames.set(eff.maxInboundFrames)
            if (eff.maxInboundBytes > 0) maxInboundBytes.set(eff.maxInboundBytes.toLong())
            if (eff.maxInboundFrameBytes > 0) maxInboundFrameBytes.set(eff.maxInboundFrameBytes)
            val sidStr = eff.streamId
            val legId = eff.legId
            val legBytes = legId.toByteArray()
            val helloBytes = eff.helloBytes.toByteArray()
            val entry = LegEntry()
            sockets.put(legId, entry)?.let { prev -> runCatching { prev.closeNow() } }
            if (closed.get()) {
                if (sockets.remove(legId, entry)) runCatching { entry.closeNow() }
                return
            }
            fun reportClose(error: String = "", transportError: Boolean = false, policyViolation: Boolean = false) {
                if (!sockets.remove(legId, entry)) return
                entry.ended.set(true)
                if (closed.get()) return
                coreHost.terminalSocket(
                    streamId = sidStr,
                    legId = legBytes,
                    closed = true,
                    policyViolation = policyViolation,
                    error = error,
                    transportError = transportError,
                )
            }
            entry.onReportClose = ::reportClose
            val nextWs = try {
                deviceLink.path.openStream(
                    url,
                    object : FrameListener() {
                        override fun onOpen(stream: FrameStream) {
                            if (closed.get() || sockets[legId] !== entry) {
                                runCatching { stream.cancel() }
                                return
                            }
                            entry.stream = stream
                            try {
                                stream.send(helloBytes)
                                coreHost.terminalSocket(sidStr, legBytes, opened = true)
                            } catch (e: Throwable) {
                                runCatching { stream.cancel() }
                                reportClose(error = e.message.orEmpty(), transportError = true)
                            }
                        }
                        override fun onFrame(stream: FrameStream, bytes: ByteArray) {
                            if (closed.get() || sockets[legId] !== entry) return
                            if (!reserveInbound(bytes.size)) return
                            coreHost.terminalInboundBytes(sidStr, bytes)
                        }
                        override fun onClosing(stream: FrameStream, code: Int) {
                            if (sockets[legId] !== entry) return
                            runCatching { stream.close() }
                            reportClose(policyViolation = code == POLICY_VIOLATION)
                        }
                        override fun onEnd(stream: FrameStream, code: Int) {
                            reportClose(policyViolation = code == POLICY_VIOLATION)
                        }
                        override fun onFailure(stream: FrameStream, error: Throwable) {
                            reportClose(error = error.message.orEmpty(), transportError = true)
                        }
                    },
                )
            } catch (e: Throwable) {
                reportClose(error = e.message.orEmpty(), transportError = true)
                return
            }
            entry.stream = nextWs
            if (closed.get() || entry.ended.get() || sockets[legId] !== entry) {
                sockets.remove(legId, entry)
                runCatching { nextWs.cancel() }
            }
        }

        fun onDeliver(eff: TerminalDeliverOutputEffect) {
            if (closed.get()) return
            try {
                for (f in eff.framesList) {
                    if (closed.get()) break
                    if (f.kindCase != TerminalDeliveredFrame.KindCase.KIND_NOT_SET) {
                        listener.onFrame(f)
                    }
                }
            } finally {
                if (eff.consumedFrames > 0) inPendingFrames.updateAndGet { maxOf(0, it - eff.consumedFrames) }
                if (eff.consumedBytes > 0) inPendingBytes.updateAndGet { maxOf(0L, it - eff.consumedBytes.toLong()) }
            }
        }

        fun onStateChanged(eff: TerminalStateChangedEffect) {
            if (closed.get()) return
            if (eff.unsentInputDraftsCount > 0) {
                val drafts = eff.unsentInputDraftsList.mapNotNull { bs ->
                    if (bs.isEmpty) null else bs.toByteArray()
                }
                if (drafts.isNotEmpty()) {
                    listener.onUnsentInputDrafts(drafts)
                }
            }
            if (eff.openSettled && !opened.isCompleted) {
                if (eff.openOk) {
                    opened.complete(Unit)
                    return
                }
                val msg = if (eff.hasOpenError()) coreTextToMessageText(eff.openError)
                else if (eff.hasReasonText()) coreTextToMessageText(eff.reasonText)
                else UiMessages.errorsTerminalConnectionClosed().messageText()
                opened.completeExceptionally(TerminalOpenException(eff.reason, msg))
                finish()
                return
            }
            when (eff.state) {
                TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_CONFIRM_INPUT ->
                    listener.onConfirmRebuild(TermConfirmKind.INPUT)
                TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_CONFIRM_RESTART ->
                    listener.onConfirmRebuild(TermConfirmKind.RESTART)
                TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_REBUILD -> {
                    finish()
                    listener.onRebuildConfirmed()
                }
                TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_CLOSED -> {
                    val msg = if (eff.hasReasonText()) coreTextToMessageText(eff.reasonText)
                    else UiMessages.errorsTerminalConnectionDropped().messageText()
                    finish(msg, eff.reason)
                }
                TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_RECOVERING ->
                    listener.onRecovering()
                TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_RECONCILED ->
                    listener.onReconciled()
                else -> {}
            }
        }

        if (closed.get() || this.closed) {
            finish(UiMessages.terminalAndroidClosed().messageText())
            throw MessageException(UiMessages.terminalAndroidClosed().messageText())
        }
        pendingTerminalOpens[opId] = PendingTerminalOpen(
            onOpenSocket = { eff ->
                if (!closed.get()) {
                    streamIdRef.set(eff.streamId)
                    pendingTerminalOpens.remove(opId)
                    activeTerminals[eff.streamId] = ActiveTerminalStream(
                        onRelaySend = { sendEff ->
                            if (!closed.get()) {
                                val entry = sockets[sendEff.legId]
                                val ws = entry?.stream
                                if (entry != null && ws != null) {
                                    try {
                                        ws.send(sendEff.sealedEnvelope.toByteArray())
                                    } catch (e: Throwable) {
                                        runCatching { entry.closeNow() }
                                        entry.onReportClose?.invoke(e.message.orEmpty(), true, false)
                                    }
                                }
                            }
                        },
                        onOpenSocket = ::openSocket,
                        onCloseSocket = { closeEff -> closeSocket(closeEff.legId) },
                        onDeliver = ::onDeliver,
                        onStateChanged = ::onStateChanged,
                    )
                    openSocket(eff)
                }
            },
            onStateChanged = ::onStateChanged,
        )
        if (closed.get() || this.closed) {
            pendingTerminalOpens.remove(opId)
            finish(UiMessages.terminalAndroidClosed().messageText())
            throw MessageException(UiMessages.terminalAndroidClosed().messageText())
        }

        try {
            coreHost.terminalOpen(opId, sid, sessionMachineId, terminalId)
            opened.await()
            kotlinx.coroutines.currentCoroutineContext().ensureActive()
            if (closed.get()) throw MessageException(UiMessages.terminalAndroidClosed().messageText())
            val sidStr = streamIdRef.get()
            return TermConn(
                sendInputAction = { data ->
                    if (!closed.get() && sidStr.isNotEmpty()) {
                        coreHost.terminalInput { streamId = sidStr; input = ByteString.copyFrom(data) }
                    }
                },
                sendResizeAction = { cols, rows, fit ->
                    if (!closed.get() && sidStr.isNotEmpty()) {
                        coreHost.terminalInput {
                            streamId = sidStr
                            resize = TerminalResizeInput.newBuilder().setCols(cols).setRows(rows).setFit(fit).build()
                        }
                    }
                },
                sendHistoryAction = { requestId, cursor ->
                    if (!closed.get() && sidStr.isNotEmpty()) {
                        coreHost.terminalInput {
                            streamId = sidStr
                            history = TerminalHistoryInput.newBuilder().setRequestId(requestId).setCursor(cursor).build()
                        }
                    }
                },
                closeLocal = { finish() },
            ).apply {
                confirmRebuildAction = { if (!closed.get() && sidStr.isNotEmpty()) coreHost.terminalConfirmRebuild(sidStr) }
            }
        } catch (e: Throwable) {
            finish()
            throw e
        }
    }

    private fun report(e: Throwable) {
        log("remote-agent: " + e.javaClass.simpleName)
        if (System.getenv("RA_DEBUG_STACK") != null) e.printStackTrace()
    }
}

class PushRpcException(message: String, val retryable: Boolean) : Exception(message)

/** Cancellation-preserving equivalent of [runCatching] for use inside coroutines and `suspend` calls. */
internal inline fun <T> runCatchingCancellable(block: () -> T): Result<T> =
    try {
        Result.success(block())
    } catch (e: CancellationException) {
        throw e
    } catch (e: Throwable) {
        Result.failure(e)
    }
