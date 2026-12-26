package io.github.lewin671.remoteagent.core

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.*
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import io.github.lewin671.remoteagent.core.transport.*
import io.github.lewin671.remoteagent.core.transport.Link as DeviceLink
import io.github.lewin671.remoteagent.proto.*
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import okhttp3.OkHttpClient
import okhttp3.WebSocket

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

@OptIn(ExperimentalCoroutinesApi::class)
class Remote(
    val account: Account,
    private val http: OkHttpClient,
    internal val cache: CipherCache? = null,
    private val log: (String) -> Unit = {},
    private val clock: () -> Long = System::currentTimeMillis,
    internal val frameQueue: Int = 1024,
    internal val securityStore: SecurityStoreV4 = MemorySecurityStoreV4(),
    private val scheduleSeenStore: ScheduleSeenStore? = null,
    private val connectionQualityStore: ConnectionQualityStore? = null,
    private val onDismissScheduleNotifications: (List<ScheduleNotificationRef>) -> Unit = {},
    dispatcher: CoroutineDispatcher? = null,
    private val socketFactory: WebSocket.Factory? = null,
    internal val onSessionRemoved: suspend (String) -> Unit = {},
    private val monotonic: () -> Long = { System.nanoTime() / 1_000_000 },
    private val rtcFactory: RtcFactory? = null,
    internal val directPrefs: DirectPreferenceStore = InMemoryDirectPreferenceStore(),
    private val stunUrls: List<String>? = null,
    private val devicePlatform: String = "",
    private val deviceDescription: String = "",
    sharedCoreHost: CoreHost? = null,
    private val directLog: (String) -> Unit = {},
) {
    internal val dispatcher = dispatcher ?: Dispatchers.IO.limitedParallelism(1)
    private val bulkCpuDispatcher =
        if (dispatcher == null) CpuLanes.bulk else this.dispatcher
    internal val directDispatcher =
        if (dispatcher == null || dispatcher === Dispatchers.Unconfined) Dispatchers.IO.limitedParallelism(1)
        else this.dispatcher

    init {
        Secret.checkServer(account.server, allowPlainHttp = true)
    }

    private val directServerHost: String =
        if (stunUrls != null) "" else runCatching { java.net.URI(account.server).host.orEmpty() }.getOrDefault("")
    private val directConfiguredStun: String = stunUrls?.joinToString(",") ?: ""
    internal val scope = CoroutineScope(SupervisorJob() + this.dispatcher)
    internal val usageHydratedMachines = ConcurrentHashMap.newKeySet<String>()

    // --- Token & stream runtime state ---

    @Volatile internal var cachedToken: LoginToken? = null
    @Volatile private var running = false
    @Volatile internal var closed = false

    internal val streamLock = Any()
    internal var activeLeg: ActiveStreamLeg? = null

    internal val pendingCacheOps = ArrayDeque<CacheOp>()
    internal var cacheWriterJob: Job? = null
    internal var cacheClosed = false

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

    internal val nextTerminalOpId = AtomicLong(1L)
    internal val pendingTerminalOpens = ConcurrentHashMap<Long, PendingTerminalOpen>()
    internal val activeTerminals = ConcurrentHashMap<String, ActiveTerminalStream>()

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

    internal fun ensureSecurityConfigured() {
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

    internal val _bootstrapped = MutableStateFlow(cache == null)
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

    fun watchSession(sid: String, initialWindow: SessionWindowRequest? = null): Flow<SessionViewModel> = coreHost.watchSession(sid, initialWindow)
    fun currentSessionView(sid: String): SessionViewModel? = coreHost.currentSessionView(sid)
    fun updateSessionWindow(sid: String, window: SessionWindowRequest) = coreHost.updateSessionWindow(sid, window)
    fun openSession(sid: String, refreshModels: Boolean = false) = coreHost.openSession(sid, refreshModels)
    fun abandonSessionCommand(sid: String, slotKey: String) = coreHost.abandonSessionCommand(sid, slotKey)
    fun cancelTrayItem(sid: String, requestId: String) = coreHost.cancelTrayItem(sid, requestId)
    fun ignoreTrayItem(sid: String, requestId: String) = coreHost.ignoreTrayItem(sid, requestId)
    fun promoteTrayItem(sid: String, requestId: String) = coreHost.promoteTrayItem(sid, requestId)
    fun restoreTrayItem(sid: String, requestId: String, replaceDraft: Boolean = false) = coreHost.restoreTrayItem(sid, requestId, replaceDraft)
    fun retryTrayItem(sid: String, requestId: String) = coreHost.retryTrayItem(sid, requestId)
    fun resumeTrayItem(sid: String, requestId: String) = coreHost.resumeTrayItem(sid, requestId)
    fun cancelAllPaused(sid: String) = coreHost.cancelAllPaused(sid)
    fun loadEarlierSessionHistory(sid: String, auto: Boolean = false, windowFirstSeq: Long = 0L) = coreHost.loadEarlierSessionHistory(sid, auto, windowFirstSeq)
    fun editApprovalDeny(sid: String, approvalId: String, denyingOpen: Boolean) = coreHost.editApprovalDeny(sid, approvalId, denyingOpen)
    fun reportApprovalLayout(
        sid: String,
        approvalId: String,
        isPage: Boolean,
        bodyVersion: String,
        measured: Boolean,
        overflows: Boolean,
        atBottom: Boolean,
    ) = coreHost.reportApprovalLayout(sid, approvalId, isPage, bodyVersion, measured, overflows, atBottom)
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

    // --- Effect Executors ---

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
                        val bytes = runCatchingCancellable { cache.blob(CacheBlobKeys.usage(mid, preset)) }.getOrNull() ?: continue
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

    internal suspend fun openStreamLeg(
        legId: Long,
        helloFrame: ByteArray,
        onRawFrame: suspend (Long, ByteArray) -> Unit = { id, raw -> coreHost.dispatchStreamRawFrame(id, raw) },
        onClosed: (StreamClosedEvent) -> Unit = { ev -> sendEvent { setTransport(TransportEvent.newBuilder().setStreamClosed(ev)) } },
    ) = openStreamLegInternal(legId, helloFrame, onRawFrame, onClosed)

    internal fun sessionMachineId(sessionId: String): String =
        coreHost.currentSessionView(sessionId)?.header?.machineId.orEmpty()

    internal inline fun sendEvent(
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
    suspend fun clearAllDraftsAndWait() = coreHost.clearAllDraftsAndWait()
    fun showDraftNotice(scope: DraftScope, text: String) = coreHost.showDraftNotice(scope, text)
    fun pauseAttachmentUpload(scope: DraftScope, itemId: String) = coreHost.pauseAttachmentUpload(scope, itemId)
    fun resumeAttachmentUpload(scope: DraftScope, itemId: String) = coreHost.resumeAttachmentUpload(scope, itemId)
    fun sendDraftSession(sessionId: String, mode: SendMode = SendMode.SEND_MODE_STEER) = coreHost.sendDraftSession(sessionId, mode)
    fun setSessionSwarm(sessionId: String, enabled: Boolean) = coreHost.setSessionSwarm(sessionId, enabled)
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

    // --- Security Management & Recovery (delegated to Core SecurityClient) ---

    private suspend inline fun <T> withSecurity(block: suspend SecurityClient.() -> T): T {
        ensureSecurityBootstrapped()
        return coreHost.securityClient.block()
    }

    fun refreshDevices() {
        ensureSecurityConfigured()
        coreHost.refreshDevices()
    }

    suspend fun setPushTarget(type: PushType, target: String, kinds: List<NotifyKind>): Boolean {
        ensureSecurityConfigured()
        val res = coreHost.pushRpc {
            setTarget = true
            pushType = type.number
            this.target = target
            addAllKinds(kinds)
        }
        if (!res.ok) throw PushRpcException(res.error.ifEmpty { "push rpc failed" }, res.retryable)
        return res.enabled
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
        class Loaded(
            val data: ByteString,
            val format: ImageFormat,
            val width: Int,
            val height: Int,
        ) : ImageResult
        data class Unavailable(val note: MessageText, val canRetry: Boolean) : ImageResult
    }

    suspend fun image(sid: String, imageId: String): ImageResult = fetchImageInternal(sid, imageId)

    suspend fun reportImageFetchFailure(
        sid: String,
        imageId: String,
        online: Boolean,
        reason: String,
    ): ImageResult.Unavailable = reportImageFetchFailureInternal(sid, imageId, online, reason)

    suspend fun openTerminal(sid: String, listener: TermListener, terminalId: String = ""): TermConn =
        openTerminalInternal(sid, listener, terminalId)

    internal fun report(e: Throwable) {
        log("remote-agent: " + e.javaClass.simpleName)
        if (System.getenv("RA_DEBUG_STACK") != null) e.printStackTrace()
    }
}

class PushRpcException(message: String, val retryable: Boolean) : Exception(message)

internal const val CACHE_CLEARED_ERROR = "cache_cleared"

/** Cancellation-preserving equivalent of [runCatching] for use inside coroutines and `suspend` calls. */
internal inline fun <T> runCatchingCancellable(block: () -> T): Result<T> =
    try {
        Result.success(block())
    } catch (e: CancellationException) {
        throw e
    } catch (e: Throwable) {
        Result.failure(e)
    }
