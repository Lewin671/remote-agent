package io.github.lewin671.remoteagent.core

import io.github.lewin671.remoteagent.core.proto.*
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import io.github.lewin671.remoteagent.corebind.Core
import io.github.lewin671.remoteagent.corebind.Corebind
import io.github.lewin671.remoteagent.proto.Agent
import io.github.lewin671.remoteagent.proto.UsageRangePreset
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.*
import java.security.SecureRandom
import java.time.ZoneId
import java.util.concurrent.CompletableFuture
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.ExecutionException
import java.util.concurrent.TimeUnit
import java.util.concurrent.TimeoutException
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong

private const val WORKER_BARRIER_TIMEOUT_SECONDS = 60L

fun uiMessage(key: String, args: Map<String, Any> = emptyMap()): UiMessage = UiMessage(key, args)

internal inline fun CoreHost.send(block: CoreEvent.Builder.() -> Unit) =
    dispatch(CoreEvent.newBuilder().apply(block).build())

internal inline fun CoreHost.sendOnWorker(block: CoreEvent.Builder.() -> Unit) {
    val b = CoreEvent.newBuilder().apply(block)
    if (b.nowMs <= 0L) b.setNowMs(clock())
    if (b.monoMs <= 0L) b.setMonoMs(monotonic())
    dispatchOnWorker(b.build())
}

internal inline fun CoreHost.dispatchAction(crossinline block: () -> Unit) {
    if (closed.get()) return
    mailbox.trySend {
        if (!closed.get()) block()
    }
}

/**
 * Single-threaded host around the shared Go client core (`Corebind.new_()`).
 * Serializes all `Dispatch` and `View` calls on [workerDispatcher], routes
 * Effects to subdomain handlers (`CoreHostLifecycle`, `CoreHostStorage`,
 * `CoreHostMedia`, `CoreHostTransport`, `CoreHostSecurity`), and exposes
 * reactive screen snapshots (`CoreHostScreens`, `CoreHostWatchers`).
 */
@OptIn(ExperimentalCoroutinesApi::class)
class CoreHost(
    workerDispatcher: CoroutineDispatcher? = null,
    externalScope: CoroutineScope? = null,
    internal val clock: () -> Long = System::currentTimeMillis,
    internal val monotonic: () -> Long = { System.nanoTime() / 1_000_000L },
    internal val zone: () -> ZoneId = ZoneId::systemDefault,
    internal val random: SecureRandom = SecureRandom(),
    internal val initialLocale: String = "zh-CN",
) : CoreHostLifecycleOps,
    CoreHostScreenOps,
    CoreHostWatcherOps,
    CoreHostStorageOps,
    CoreHostMediaOps,
    CoreHostTransportOps,
    CoreHostSecurityOps {
    private val ownsScope = externalScope == null
    private val dispatcher: CoroutineDispatcher = workerDispatcher ?: Dispatchers.IO.limitedParallelism(1)
    internal val scope: CoroutineScope = externalScope ?: CoroutineScope(SupervisorJob() + dispatcher)
    private val core: Core = Corebind.new_()
    private val coreLock = Any()
    internal val closed = AtomicBoolean(false)
    internal val mailbox = Channel<() -> Unit>(Channel.UNLIMITED)
    private class WorkerBarrier(val onAbort: (Throwable) -> Unit)

    @Volatile private var workerThread: Thread? = null
    private var mailboxExited = false
    private val workerBarriers = LinkedHashSet<WorkerBarrier>()

    internal val timers = HashMap<Long, Job>()
    internal val machinePollTimers = HashMap<String, Job>()
    internal val liveMachineWatchers = LinkedHashMap<String, MutableSet<String>>()

    @Volatile var onOpenStream: (OpenStreamEffect) -> Unit = {}
    @Volatile var onCloseStream: (CloseStreamEffect) -> Unit = {}
    @Volatile var onCacheRead: (CacheReadEffect) -> Unit = {}
    @Volatile var onCacheWrite: (CacheWriteEffect) -> Unit = {}
    @Volatile var onCacheDelete: (CacheDeleteEffect) -> Unit = {}
    @Volatile var onDispatchCommand: ((DispatchCommandEffect) -> Unit)? = null
    @Volatile var onSaveHomeScope: (SaveHomeScopeEffect) -> Unit = {}
    @Volatile var onDirectPreference: (DirectPreferenceEffect) -> Unit = {}
    @Volatile var onSecurityEffect: (Effect) -> Boolean = { false }
    @Volatile var onSecurityTokenUpdated: (SecurityTokenUpdatedEffect) -> Unit = {}
    @Volatile var onSecurityStatusChanged: (SecurityStatusChangedEffect) -> Unit = {}
    @Volatile var onDismissUpgradeNotice: () -> Unit = {}
    @Volatile var onRequestStoragePersist: (RequestStoragePersistEffect) -> Unit = {}
    @Volatile var onUnregisterPushOnExit: (UnregisterPushOnExitEffect) -> Unit = {}
    @Volatile var onClearAccountCaches: (ClearAccountCachesEffect) -> Unit = {}
    @Volatile var onAccountRuntimeChanged: (AccountRuntimeChangedEffect) -> Unit = {}
    @Volatile var onPersistLastServer: (PersistLastServerEffect) -> Unit = {}
    @Volatile var resolveUiMessage: MessageResolver = { it.key }
    val securityClient: SecurityClient by lazy {
        SecurityClient(
            dispatchEvent = ::dispatch,
            isClosedFn = { closed.get() },
            messageResolver = { resolveUiMessage(it) },
        )
    }
    @Volatile var onDirectSignalSend: (DirectSignalSendEffect) -> Unit = {}
    @Volatile var onDirectPcCreate: (DirectPcCreateEffect) -> Unit = {}
    @Volatile var onDirectPcDescribe: (DirectPcDescribeEffect) -> Unit = {}
    @Volatile var onDirectPcSetRemote: (DirectPcSetRemoteEffect) -> Unit = {}
    @Volatile var onDirectPcAddCandidates: (DirectPcAddCandidatesEffect) -> Unit = {}
    @Volatile var onDirectPcConfirm: (DirectPcConfirmEffect) -> Unit = {}
    @Volatile var onDirectPcClose: (DirectPcCloseEffect) -> Unit = {}
    @Volatile var onDirectPcSendProbe: (DirectPcSendProbeEffect) -> Unit = {}
    @Volatile var onDirectDcReadStats: (DirectDcReadStatsEffect) -> Unit = {}
    @Volatile var onDirectDcSendMessage: (DirectDcSendMessageEffect) -> Unit = {}
    @Volatile var onDirectDcCancelSend: (DirectDcCancelSendEffect) -> Unit = {}
    @Volatile var onTerminalRelaySend: (TerminalRelaySendEffect) -> Unit = {}
    @Volatile var onCheckUpdates: (CheckUpdatesEffect) -> Unit = {}
    @Volatile var onPersistClientPrefs: (PersistClientPrefsEffect) -> Unit = {}
    @Volatile var onSyncPushSubscription: () -> Unit = {}
    @Volatile var onUsageCacheRequest: (UsageCacheRequestEffect) -> Unit = {}
    @Volatile var onScheduleReadCache: (ScheduleReadCacheEffect) -> Unit = {}
    @Volatile var onScheduleWriteCache: (ScheduleWriteCacheEffect) -> Unit = {}
    @Volatile var onScheduleDeleteCache: (ScheduleDeleteCacheEffect) -> Unit = {}
    @Volatile var onScheduleLoadSeen: (ScheduleLoadSeenEffect) -> Unit = {}
    @Volatile var onScheduleSaveSeen: (ScheduleSaveSeenEffect) -> Unit = {}
    @Volatile var onScheduleDismissNotifications: (ScheduleDismissNotificationsEffect) -> Unit = {}
    @Volatile var onUsageCacheWrite: (UsageCacheWriteEffect) -> Unit = {}
    @Volatile var onHydrateUsageCache: (String) -> Unit = {}
    @Volatile var onConnectionQualityStore: ((ConnectionQualityStoreEffect) -> Unit)? = null
    @Volatile var onSharedFileScanLocal: (SharedFileScanLocalEffect) -> Unit = {}
    @Volatile var onSharedFileInspectDisk: (SharedFileInspectDiskEffect) -> Unit = {}
    @Volatile var onSharedFileWriteChunk: (SharedFileWriteChunkEffect) -> Unit = {}
    @Volatile var onSharedFileVerifyAndCommit: (SharedFileVerifyAndCommitEffect) -> Unit = {}
    @Volatile var onSharedFileDeletePartial: (SharedFileDeletePartialEffect) -> Unit = {}
    @Volatile var onSharedFileDeleteLocal: (SharedFileDeleteLocalEffect) -> Unit = {}
    @Volatile var onSharedFileDeleteSession: (SharedFileDeleteSessionEffect) -> Unit = {}
    @Volatile var onSharedFileClearAll: (SharedFileClearAllEffect) -> Unit = {}
    @Volatile var onSharedFileCompleted: (SharedFileCompletedEffect) -> Unit = {}
    @Volatile var onDraftStorageList: (DraftStorageListEffect) -> Unit = {}
    @Volatile var onDraftStorageRead: (DraftStorageReadEffect) -> Unit = {}
    @Volatile var onDraftStorageWrite: (DraftStorageWriteEffect) -> Unit = {}
    @Volatile var onDraftStorageDelete: (DraftStorageDeleteEffect) -> Unit = {}
    @Volatile var onDraftStorageClearAll: (DraftStorageClearAllEffect) -> Unit = {}
    @Volatile var onAttachmentPrepareImage: (AttachmentPrepareImageEffect) -> Unit = {}
    @Volatile var onAttachmentHashFile: (AttachmentHashFileEffect) -> Unit = {}
    @Volatile var onAttachmentReadChunk: (AttachmentReadChunkEffect) -> Unit = {}
    @Volatile var onAttachmentReleaseLocal: (AttachmentReleaseLocalEffect) -> Unit = {}
    @Volatile var onTerminalOpenSocket: (TerminalOpenSocketEffect) -> Unit = {}
    @Volatile var onTerminalCloseSocket: (TerminalCloseSocketEffect) -> Unit = {}
    @Volatile var onTerminalDeliverOutput: (TerminalDeliverOutputEffect) -> Unit = {}
    @Volatile var onTerminalStateChanged: (TerminalStateChangedEffect) -> Unit = {}

    internal val nextPushRpcOpId = AtomicLong(1L)
    internal val nextImageFetchOpId = AtomicLong(1L)
    internal val nextApprovalLayoutSeq = AtomicLong(0L)
    internal val nextOnboardingEditSeq = AtomicLong(0L)
    internal val processedOnboardingEditSeq = AtomicLong(0L)
    private val _settledOnboardingEditSeq = MutableStateFlow(0L)
    val settledOnboardingEditSeq: StateFlow<Long> = _settledOnboardingEditSeq.asStateFlow()
    internal val pendingPushRpcs = ConcurrentHashMap<Long, CompletableDeferred<PushRpcResultEffect>>()
    internal val pendingImageFetches = ConcurrentHashMap<Long, CompletableDeferred<SessionImageLoadedEffect>>()
    internal val retryNowWaiters = ConcurrentHashMap<String, MutableList<CompletableDeferred<Boolean>>>()
    internal val terminalReopenListeners = ConcurrentHashMap<String, () -> Unit>()
    internal val terminalHistoryRequestListeners = ConcurrentHashMap<String, (TerminalHistorySendRequestEffect) -> Unit>()
    internal val terminalHistoryUpdatedListeners = ConcurrentHashMap<String, (TerminalHistoryUpdatedEffect) -> Unit>()

    internal var calendarMonthHistory: Int = 0
    internal var calendarDayHistory: Int = 0
    @Volatile internal var projectMachineId: String = ""
    @Volatile internal var newSessionProjectKey: String = ""
    @Volatile internal var machineStatusId: String = ""
    @Volatile internal var machineSettingsId: String = ""
    @Volatile internal var directDiagnosticsId: String = ""
    @Volatile internal var quotaMachineId: String = ""
    @Volatile internal var quotaFilterAgent: Agent = Agent.AGENT_UNSPECIFIED
    @Volatile internal var clientDetailId: String = ""
    @Volatile internal var usageMachineId: String = ""
    @Volatile internal var usageFocusAgent: Agent = Agent.AGENT_UNSPECIFIED
    @Volatile internal var usageFocusModel: String = ""
    @Volatile internal var usagePreset: UsageRangePreset = UsageRangePreset.USAGE_RANGE_PRESET_UNSPECIFIED
    @Volatile internal var usageCustomStartMs: Long = 0L
    @Volatile internal var usageCustomEndMs: Long = 0L
    @Volatile internal var scheduleDetailMachineId: String = ""
    @Volatile internal var scheduleDetailTaskId: String = ""

    internal val _navigationEvents = Channel<NavigateEffect>(capacity = 16)
    val navigationEvents: Flow<NavigateEffect> = _navigationEvents.receiveAsFlow()

    internal val _scheduleNavigationEvents = Channel<ScheduleNavigateEffect>(capacity = 16)
    val scheduleNavigationEvents: Flow<ScheduleNavigateEffect> = _scheduleNavigationEvents.receiveAsFlow()

    internal val _prepareCleanupEvents = Channel<PrepareCleanupSessionEffect>(capacity = 8)
    val prepareCleanupEvents: Flow<PrepareCleanupSessionEffect> = _prepareCleanupEvents.receiveAsFlow()

    @Volatile internal var debugEventObserverForTest: ((CoreEvent) -> Unit)? = null
    @Volatile internal var onViewCallForTest: ((Screen, Thread) -> Unit)? = null

    internal val screens = CoreHostScreenState(this)
    internal val watchers = CoreHostWatcherState()

    init {
        if (!closed.get()) {
            mailbox.trySend {
                if (!closed.get()) bootstrapOnWorker()
            }
            scope.launch(dispatcher) {
                var failure: Throwable? = null
                try {
                    for (item in mailbox) {
                        if (closed.get()) break
                        workerThread = Thread.currentThread()
                        screens.coalescingRenders = true
                        try {
                            item()
                            while (!closed.get()) {
                                val next = mailbox.tryReceive().getOrNull() ?: break
                                next()
                            }
                        } finally {
                            flushPendingRenders()
                            val settled = processedOnboardingEditSeq.get()
                            if (_settledOnboardingEditSeq.value != settled) {
                                _settledOnboardingEditSeq.value = settled
                            }
                            screens.coalescingRenders = false
                            workerThread = null
                        }
                    }
                } catch (t: Throwable) {
                    failure = t
                    throw t
                } finally {
                    val err = failure ?: IllegalStateException("CoreHost mailbox loop stopped")
                    val pending = synchronized(workerBarriers) {
                        mailboxExited = true
                        workerBarriers.toList().also { workerBarriers.clear() }
                    }
                    pending.forEach { it.onAbort(err) }
                }
            }
            startLazyScreenSubscriptions()
        }
    }

    fun dispatch(event: CoreEvent, onProcessed: (() -> Unit)? = null) {
        if (closed.get()) {
            onProcessed?.invoke()
            return
        }
        val res = mailbox.trySend {
            try {
                dispatchOnWorker(event)
            } finally {
                onProcessed?.invoke()
            }
        }
        if (res.isFailure) onProcessed?.invoke()
    }

    suspend fun dispatchAndWait(event: CoreEvent): EffectBatch {
        if (closed.get()) return EffectBatch.getDefaultInstance()
        val deferred = CompletableDeferred<EffectBatch>()
        val barrier = WorkerBarrier { err -> deferred.completeExceptionally(err) }
        synchronized(workerBarriers) {
            if (closed.get() || mailboxExited) return EffectBatch.getDefaultInstance()
            workerBarriers.add(barrier)
        }
        val result = mailbox.trySend {
            val removed = synchronized(workerBarriers) { workerBarriers.remove(barrier) }
            if (!removed || deferred.isCompleted) return@trySend
            if (closed.get()) {
                deferred.completeExceptionally(IllegalStateException("CoreHost closed"))
            } else {
                try {
                    val batch = dispatchOnWorker(event)
                    flushPendingRenders()
                    deferred.complete(batch)
                } catch (t: Throwable) {
                    deferred.completeExceptionally(t)
                }
            }
        }
        if (result.isFailure) {
            synchronized(workerBarriers) { workerBarriers.remove(barrier) }
            return EffectBatch.getDefaultInstance()
        }
        return try {
            deferred.await()
        } finally {
            synchronized(workerBarriers) { workerBarriers.remove(barrier) }
        }
    }

    internal fun pendingWorkerBarriersForTest(): Int = synchronized(workerBarriers) { workerBarriers.size }

    internal fun abortWorkerBarriers(err: Throwable) {
        val pending = synchronized(workerBarriers) {
            workerBarriers.toList().also { workerBarriers.clear() }
        }
        pending.forEach { it.onAbort(err) }
    }

    internal fun closeCoreAndMailbox() {
        mailbox.close()
        if (ownsScope) scope.cancel()
        synchronized(coreLock) { core.close() }
    }

    internal fun <T> runOnWorkerBlocking(block: () -> T): T {
        if (Thread.currentThread() === workerThread) return block()
        val future = CompletableFuture<T>()
        val barrier = WorkerBarrier { err -> future.completeExceptionally(err) }
        synchronized(workerBarriers) {
            if (closed.get() || mailboxExited) throw IllegalStateException("CoreHost closed")
            workerBarriers.add(barrier)
        }
        val sent = mailbox.trySend {
            val removed = synchronized(workerBarriers) { workerBarriers.remove(barrier) }
            if (future.isDone || !removed) return@trySend
            if (closed.get()) {
                future.completeExceptionally(IllegalStateException("CoreHost closed"))
                return@trySend
            }
            try {
                val value = block()
                flushPendingRenders()
                future.complete(value)
            } catch (t: Throwable) {
                future.completeExceptionally(t)
            }
        }
        if (sent.isFailure) {
            synchronized(workerBarriers) { workerBarriers.remove(barrier) }
            throw IllegalStateException("CoreHost mailbox closed")
        }
        return try {
            future.get(WORKER_BARRIER_TIMEOUT_SECONDS, TimeUnit.SECONDS)
        } catch (e: TimeoutException) {
            future.cancel(false)
            synchronized(workerBarriers) { workerBarriers.remove(barrier) }
            throw IllegalStateException(
                "CoreHost.runOnWorkerBlocking timed out after ${WORKER_BARRIER_TIMEOUT_SECONDS}s " +
                    "(worker dispatcher may be paused or deadlocked)",
                e,
            )
        } catch (e: InterruptedException) {
            future.cancel(false)
            synchronized(workerBarriers) { workerBarriers.remove(barrier) }
            Thread.currentThread().interrupt()
            throw IllegalStateException("CoreHost.runOnWorkerBlocking interrupted", e)
        } catch (e: ExecutionException) {
            throw e.cause ?: e
        }
    }

    internal fun flushMailboxBlocking() {
        if (closed.get()) return
        try {
            runOnWorkerBlocking { Unit }
        } catch (e: IllegalStateException) {
            if (closed.get()) return
            throw e
        }
    }

    fun dispatchOnWorker(event: CoreEvent): EffectBatch {
        debugEventObserverForTest?.invoke(event)
        val stamped = if (event.nowMs > 0L && event.monoMs > 0L) {
            event
        } else {
            val b = event.toBuilder()
            if (b.nowMs <= 0L) b.setNowMs(clock())
            if (b.monoMs <= 0L) b.setMonoMs(monotonic())
            b.build()
        }
        val rawEvent = stamped.toByteArray()
        val rawEffects: ByteArray? = synchronized(coreLock) {
            if (closed.get()) return EffectBatch.getDefaultInstance()
            callCore { core.dispatch(rawEvent) }
        }
        val batch = if (rawEffects == null || rawEffects.isEmpty()) EffectBatch.getDefaultInstance()
        else EffectBatch.parseFrom(rawEffects)
        for (effect in batch.effectsList) {
            handleEffectOnWorker(effect)
        }
        return batch
    }

    internal fun viewOnWorker(screen: Screen): ViewModel? {
        if (closed.get() || screens.testOverrideViews) return null
        onViewCallForTest?.invoke(screen, Thread.currentThread())
        val rawScreen = screen.toByteArray()
        val rawVm: ByteArray? = synchronized(coreLock) {
            if (closed.get() || screens.testOverrideViews) return null
            callCore { core.view(rawScreen) }
        }
        if (rawVm == null || rawVm.isEmpty()) return null
        return ViewModel.parseFrom(rawVm)
    }

    /**
     * Returns null when the core rejects a call: thrown on, its error would end the mailbox loop
     * and the app with it. Only the core's own call is covered, not what the shell does with the result.
     */
    private inline fun callCore(call: () -> ByteArray?): ByteArray? = try {
        call()
    } catch (_: Exception) {
        null
    }

    private fun handleEffectOnWorker(effect: Effect) {
        when (effect.domainCase) {
            Effect.DomainCase.LIFECYCLE -> handleLifecycleEffect(effect.lifecycle)
            Effect.DomainCase.STORAGE -> handleStorageEffect(effect.storage)
            Effect.DomainCase.MEDIA -> handleMediaEffect(effect.media)
            Effect.DomainCase.TRANSPORT -> handleTransportEffect(effect)
            Effect.DomainCase.SECURITY -> handleSecurityEffect(effect)
            Effect.DomainCase.DOMAIN_NOT_SET, null -> Unit
        }
    }
}
