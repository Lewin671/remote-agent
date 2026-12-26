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
private val LAZY_SUBSCREENS = setOf(
    ScreenTarget.SCREEN_TARGET_PROJECT,
    ScreenTarget.SCREEN_TARGET_MACHINE_STATUS,
    ScreenTarget.SCREEN_TARGET_CLIENT_DETAIL,
    ScreenTarget.SCREEN_TARGET_DEVICES,
    ScreenTarget.SCREEN_TARGET_QUOTA,
    ScreenTarget.SCREEN_TARGET_USAGE,
    ScreenTarget.SCREEN_TARGET_DIRECT_DIAGNOSTICS,
    ScreenTarget.SCREEN_TARGET_SCHEDULES,
    ScreenTarget.SCREEN_TARGET_SCHEDULE_DETAIL,
    ScreenTarget.SCREEN_TARGET_SCHEDULE_FORM,
    ScreenTarget.SCREEN_TARGET_ADD_DEVICE,
    ScreenTarget.SCREEN_TARGET_ACCOUNT_SECURITY,
    ScreenTarget.SCREEN_TARGET_HANDOFF,
)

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
 * Serializes all `Dispatch` and `View` calls on [workerDispatcher], owns timer
 * scheduling and entropy replenishment, routes Effects to subdomain handlers
 * (`CoreHostStorage`, `CoreHostMedia`, `CoreHostTransport`, `CoreHostSecurity`),
 * and exposes screen snapshots as reactive `StateFlow`s.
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
) : CoreHostLifecycleOps, CoreHostWatcherOps, CoreHostStorageOps, CoreHostMediaOps, CoreHostTransportOps, CoreHostSecurityOps {
    private val ownsScope = externalScope == null
    private val dispatcher: CoroutineDispatcher = workerDispatcher ?: Dispatchers.IO.limitedParallelism(1)
    internal val scope: CoroutineScope = externalScope ?: CoroutineScope(SupervisorJob() + dispatcher)
    private val core: Core = Corebind.new_()
    private val coreLock = Any()
    internal val closed = AtomicBoolean(false)
    internal val mailbox = Channel<() -> Unit>(Channel.UNLIMITED)
    private val pendingRenders = LinkedHashSet<ScreenTarget>()
    private var coalescingRenders = false
    private class WorkerBarrier(val onAbort: (Throwable) -> Unit)

    @Volatile private var workerThread: Thread? = null
    private var mailboxExited = false
    private val workerBarriers = LinkedHashSet<WorkerBarrier>()

    internal val timers = HashMap<Long, Job>()
    internal val machinePollTimers = HashMap<String, Job>()
    internal val liveMachineWatchers = LinkedHashMap<String, MutableSet<String>>()
    private var lazySubJob: Job? = null

    internal class ScreenSlot<V>(
        initial: V,
        val build: () -> Screen?,
        private val extract: (ViewModel) -> V?,
        lazy: Boolean = false,
    ) {
        val flow = MutableStateFlow(initial)
        private val dirty = AtomicBoolean(lazy)
        val view: StateFlow<V> = flow.asStateFlow()
        fun isDirty(): Boolean = dirty.get()
        fun markDirty() { dirty.set(true) }
        fun clearDirty() { dirty.set(false) }
        fun consumeDirty(): Boolean = dirty.getAndSet(false)
        fun update(vm: ViewModel) { extract(vm)?.let { flow.value = it } }
    }

    private val screenSlots = LinkedHashMap<ScreenTarget, ScreenSlot<*>>()
    private fun <V> registerScreen(
        target: ScreenTarget,
        initial: V,
        build: () -> Screen?,
        extract: (ViewModel) -> V?,
    ): ScreenSlot<V> = ScreenSlot(initial, build, extract, lazy = target in LAZY_SUBSCREENS).also { screenSlots[target] = it }

    internal val watchers = CoreHostWatcherState()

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
    @Volatile private var testOverrideViews = false
    internal val isTestOverrideViews: Boolean get() = testOverrideViews
    private val testOverriddenTargets = java.util.Collections.synchronizedSet(HashSet<ScreenTarget>())

    private val homeSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_HOME, HomeViewModel.getDefaultInstance(),
        { Screen.newBuilder().setHome(HomeScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.HOME) it.home else null },
    )
    val homeView: StateFlow<HomeViewModel> = homeSlot.flow.asStateFlow()

    internal val projectSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_PROJECT, ProjectViewModel.getDefaultInstance(),
        { Screen.newBuilder().setProject(ProjectScreenRequest.newBuilder().setMachineId(projectMachineId)).build() },
        { if (it.viewCase == ViewModel.ViewCase.PROJECT) it.project else null },
    )
    val projectView: StateFlow<ProjectViewModel> = projectSlot.flow.asStateFlow()

    internal val newSessionSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_NEW_SESSION, NewSessionViewModel.getDefaultInstance(),
        { Screen.newBuilder().setNewSession(NewSessionScreenRequest.newBuilder().setProjectKey(newSessionProjectKey)).build() },
        { if (it.viewCase == ViewModel.ViewCase.NEW_SESSION) it.newSession else null },
    )
    val newSessionView: StateFlow<NewSessionViewModel> = newSessionSlot.flow.asStateFlow()

    private val connectionSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_CONNECTION, ConnectionViewModel.getDefaultInstance(),
        { Screen.newBuilder().setConnection(ConnectionScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.CONNECTION) it.connection else null },
    )
    val connectionView: StateFlow<ConnectionViewModel> = connectionSlot.flow.asStateFlow()

    internal val settingsSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_SETTINGS, SettingsViewModel.getDefaultInstance(),
        { Screen.newBuilder().setSettings(SettingsScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.SETTINGS) it.settings else null },
    )
    val settingsView: StateFlow<SettingsViewModel> = settingsSlot.flow.asStateFlow()

    internal val machineStatusSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_MACHINE_STATUS, MachineStatusViewModel.getDefaultInstance(),
        { machineStatusId.takeIf { it.isNotEmpty() }?.let { Screen.newBuilder().setMachineStatus(MachineStatusScreenRequest.newBuilder().setMachineId(it)).build() } },
        { if (it.viewCase == ViewModel.ViewCase.MACHINE_STATUS) it.machineStatus else null },
    )
    val machineStatusView: StateFlow<MachineStatusViewModel> = machineStatusSlot.flow.asStateFlow()

    internal val machineSettingsSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_MACHINE_SETTINGS, MachineSettingsViewModel.getDefaultInstance(),
        { machineSettingsId.takeIf { it.isNotEmpty() }?.let { Screen.newBuilder().setMachineSettings(MachineSettingsScreenRequest.newBuilder().setMachineId(it)).build() } },
        { if (it.viewCase == ViewModel.ViewCase.MACHINE_SETTINGS) it.machineSettings else null },
    )
    val machineSettingsView: StateFlow<MachineSettingsViewModel> = machineSettingsSlot.flow.asStateFlow()

    internal val directDiagnosticsSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_DIRECT_DIAGNOSTICS, DirectDiagnosticsViewModel.getDefaultInstance(),
        { directDiagnosticsId.takeIf { it.isNotEmpty() }?.let { Screen.newBuilder().setDirectDiagnostics(DirectDiagnosticsScreenRequest.newBuilder().setMachineId(it)).build() } },
        { if (it.viewCase == ViewModel.ViewCase.DIRECT_DIAGNOSTICS) it.directDiagnostics else null },
    )
    val directDiagnosticsView: StateFlow<DirectDiagnosticsViewModel> = directDiagnosticsSlot.view

    internal val quotaSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_QUOTA, QuotaViewModel.getDefaultInstance(),
        { Screen.newBuilder().setQuota(QuotaScreenRequest.newBuilder().setMachineId(quotaMachineId).setFilterAgent(quotaFilterAgent)).build() },
        { if (it.viewCase == ViewModel.ViewCase.QUOTA) it.quota else null },
    )
    val quotaView: StateFlow<QuotaViewModel> = quotaSlot.view

    internal val devicesSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_DEVICES, DevicesViewModel.getDefaultInstance(),
        { Screen.newBuilder().setDevices(DevicesScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.DEVICES) it.devices else null },
    )
    val devicesView: StateFlow<DevicesViewModel> = devicesSlot.view

    internal val clientDetailSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_CLIENT_DETAIL, ClientDetailViewModel.getDefaultInstance(),
        { clientDetailId.takeIf { it.isNotEmpty() }?.let { Screen.newBuilder().setClientDetail(ClientDetailScreenRequest.newBuilder().setDeviceId(it)).build() } },
        { if (it.viewCase == ViewModel.ViewCase.CLIENT_DETAIL) it.clientDetail else null },
    )
    val clientDetailView: StateFlow<ClientDetailViewModel> = clientDetailSlot.view

    internal val usageSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_USAGE, UsageViewModel.getDefaultInstance(),
        {
            usageMachineId.takeIf { it.isNotEmpty() }?.let { mid ->
                Screen.newBuilder().setUsage(
                    UsageScreenRequest.newBuilder()
                        .setMachineId(mid)
                        .setFocusAgent(usageFocusAgent)
                        .setFocusModel(usageFocusModel)
                        .setPreset(usagePreset)
                        .setCustomStartMs(usageCustomStartMs)
                        .setCustomEndMs(usageCustomEndMs),
                ).build()
            }
        },
        { if (it.viewCase == ViewModel.ViewCase.USAGE) it.usage else null },
    )
    val usageView: StateFlow<UsageViewModel> = usageSlot.view

    private val schedulesSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_SCHEDULES, SchedulesViewModel.getDefaultInstance(),
        { Screen.newBuilder().setSchedules(SchedulesScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.SCHEDULES) it.schedules else null },
    )
    val schedulesView: StateFlow<SchedulesViewModel> = schedulesSlot.view

    internal val scheduleDetailSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_SCHEDULE_DETAIL, ScheduleDetailViewModel.getDefaultInstance(),
        {
            if (scheduleDetailMachineId.isEmpty() || scheduleDetailTaskId.isEmpty()) null
            else Screen.newBuilder().setScheduleDetail(
                ScheduleDetailScreenRequest.newBuilder().setMachineId(scheduleDetailMachineId).setTaskId(scheduleDetailTaskId),
            ).build()
        },
        { if (it.viewCase == ViewModel.ViewCase.SCHEDULE_DETAIL) it.scheduleDetail else null },
    )
    val scheduleDetailView: StateFlow<ScheduleDetailViewModel> = scheduleDetailSlot.view

    private val scheduleFormSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_SCHEDULE_FORM, ScheduleFormViewModel.getDefaultInstance(),
        { Screen.newBuilder().setScheduleForm(ScheduleFormScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.SCHEDULE_FORM) it.scheduleForm else null },
    )
    val scheduleFormView: StateFlow<ScheduleFormViewModel> = scheduleFormSlot.view

    internal val appRootSettleWaiters = mutableListOf<CompletableDeferred<AppRootViewModel>>()
    private val appRootSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_APP_ROOT, AppRootViewModel.getDefaultInstance(),
        { Screen.newBuilder().setAppRoot(AppRootScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.APP_ROOT) it.appRoot else null },
    )
    val appRootView: StateFlow<AppRootViewModel> = appRootSlot.view

    private val onboardingSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_ONBOARDING, OnboardingViewModel.getDefaultInstance(),
        { Screen.newBuilder().setOnboarding(OnboardingScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.ONBOARDING) it.onboarding else null },
    )
    val onboardingView: StateFlow<OnboardingViewModel> = onboardingSlot.view

    private val addDeviceSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_ADD_DEVICE, AddDeviceViewModel.getDefaultInstance(),
        { Screen.newBuilder().setAddDevice(AddDeviceScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.ADD_DEVICE) it.addDevice else null },
    )
    val addDeviceView: StateFlow<AddDeviceViewModel> = addDeviceSlot.view

    private val accountSecuritySlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_ACCOUNT_SECURITY, AccountSecurityViewModel.getDefaultInstance(),
        { Screen.newBuilder().setAccountSecurity(AccountSecurityScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.ACCOUNT_SECURITY) it.accountSecurity else null },
    )
    val accountSecurityView: StateFlow<AccountSecurityViewModel> = accountSecuritySlot.view

    private val handoffSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_HANDOFF, HandoffViewModel.getDefaultInstance(),
        { Screen.newBuilder().setHandoff(HandoffScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.HANDOFF) it.handoff else null },
    )
    val handoffView: StateFlow<HandoffViewModel> = handoffSlot.view

    private val exitConfirmSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_EXIT_CONFIRM, ExitConfirmView.getDefaultInstance(),
        { Screen.newBuilder().setExitConfirm(ExitConfirmScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.EXIT_CONFIRM) it.exitConfirm else null },
    )
    val exitConfirmView: StateFlow<ExitConfirmView> = exitConfirmSlot.flow.asStateFlow()

    internal val _navigationEvents = Channel<NavigateEffect>(capacity = 16)
    val navigationEvents: Flow<NavigateEffect> = _navigationEvents.receiveAsFlow()

    internal val _scheduleNavigationEvents = Channel<ScheduleNavigateEffect>(capacity = 16)
    val scheduleNavigationEvents: Flow<ScheduleNavigateEffect> = _scheduleNavigationEvents.receiveAsFlow()

    internal val _prepareCleanupEvents = Channel<PrepareCleanupSessionEffect>(capacity = 8)
    val prepareCleanupEvents: Flow<PrepareCleanupSessionEffect> = _prepareCleanupEvents.receiveAsFlow()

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
                        coalescingRenders = true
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
                            coalescingRenders = false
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
            val lazySubCounts = LAZY_SUBSCREENS.mapNotNull { target ->
                screenSlots[target]?.let { slot ->
                    slot.flow.subscriptionCount.map { count -> target to count }
                }
            }
            if (lazySubCounts.isNotEmpty()) {
                lazySubJob = scope.launch(Dispatchers.Unconfined) {
                    merge(*lazySubCounts.toTypedArray()).collect { (target, count) ->
                        if (count > 0 && screenSlots[target]?.consumeDirty() == true) {
                            dispatchAction { refreshScreenOnWorker(target) }
                        }
                    }
                }
            }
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

    internal fun cancelLazySubscriptions() {
        lazySubJob?.cancel()
        lazySubJob = null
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

    @Volatile internal var debugEventObserverForTest: ((CoreEvent) -> Unit)? = null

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
            core.dispatch(rawEvent)
        }
        val batch = if (rawEffects == null || rawEffects.isEmpty()) EffectBatch.getDefaultInstance()
        else EffectBatch.parseFrom(rawEffects)
        for (effect in batch.effectsList) {
            handleEffectOnWorker(effect)
        }
        return batch
    }

    private fun flushPendingRenders() {
        val targets = synchronized(pendingRenders) {
            if (pendingRenders.isEmpty() || closed.get()) {
                pendingRenders.clear()
                return
            }
            pendingRenders.toList().also { pendingRenders.clear() }
        }
        if (!testOverrideViews) {
            for (target in targets) refreshScreenOnWorker(target, fromRender = true)
        }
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

    internal fun renderScreensOnWorker(targets: List<ScreenTarget>) {
        if (coalescingRenders) {
            synchronized(pendingRenders) { pendingRenders.addAll(targets) }
        } else if (!testOverrideViews) {
            for (target in targets) refreshScreenOnWorker(target, fromRender = true)
        }
    }

    internal fun enqueueRenderOrRun(target: ScreenTarget, immediate: () -> Unit) {
        if (coalescingRenders) {
            synchronized(pendingRenders) { pendingRenders.add(target) }
        } else {
            immediate()
        }
    }

    fun refreshScreenOnWorker(target: ScreenTarget, fromRender: Boolean = false) {
        if (closed.get() || testOverrideViews || target in testOverriddenTargets) return
        when (target) {
            ScreenTarget.SCREEN_TARGET_SESSION -> refreshSessionsOnWorker()
            ScreenTarget.SCREEN_TARGET_SCHEDULE_SESSION_STRIP -> refreshScheduleStripsOnWorker()
            ScreenTarget.SCREEN_TARGET_ATTACHMENT_DRAFT -> refreshDraftsOnWorker()
            ScreenTarget.SCREEN_TARGET_PROJECT -> {
                val slot = screenSlots[target]
                if (slot != null) {
                    if (fromRender && slot.flow.subscriptionCount.value == 0) {
                        slot.markDirty()
                    } else {
                        val screen = slot.build()
                        val vm = screen?.let(::viewOnWorker)
                        if (vm != null) {
                            slot.clearDirty()
                            slot.update(vm)
                        }
                    }
                }
                refreshDirPickersOnWorker()
            }
            else -> {
                val slot = screenSlots[target] ?: return
                if (fromRender && target in LAZY_SUBSCREENS && slot.flow.subscriptionCount.value == 0) {
                    slot.markDirty()
                    return
                }
                val screen = slot.build() ?: return
                val vm = viewOnWorker(screen) ?: return
                slot.clearDirty()
                slot.update(vm)
                if (target == ScreenTarget.SCREEN_TARGET_APP_ROOT && vm.viewCase == ViewModel.ViewCase.APP_ROOT) {
                    val ar = vm.appRoot
                    if (ar.stage != AppRootStage.APP_ROOT_STAGE_LOADING && ar.stage != AppRootStage.APP_ROOT_STAGE_UNSPECIFIED) {
                        val waiters = synchronized(appRootSettleWaiters) {
                            appRootSettleWaiters.toList().also { appRootSettleWaiters.clear() }
                        }
                        waiters.forEach { it.complete(ar) }
                    }
                }
            }
        }
    }

    @Volatile internal var onViewCallForTest: ((Screen, Thread) -> Unit)? = null

    internal fun viewOnWorker(screen: Screen): ViewModel? {
        if (closed.get() || testOverrideViews) return null
        onViewCallForTest?.invoke(screen, Thread.currentThread())
        val rawScreen = screen.toByteArray()
        val rawVm: ByteArray? = synchronized(coreLock) {
            if (closed.get() || testOverrideViews) return null
            core.view(rawScreen)
        }
        if (rawVm == null || rawVm.isEmpty()) return null
        return ViewModel.parseFrom(rawVm)
    }

    fun refreshScreenAsync(target: ScreenTarget) {
        dispatchAction { refreshScreenOnWorker(target) }
    }

    internal fun <V> snapshotSlot(
        target: ScreenTarget,
        slot: ScreenSlot<V>,
        matches: (V) -> Boolean = { false },
        screen: () -> Screen,
        extract: (ViewModel) -> V?,
    ): V {
        val current = slot.flow.value
        if (testOverrideViews || target in testOverriddenTargets || (!slot.isDirty() && matches(current))) return current
        val vm = viewOnWorker(screen()) ?: return current
        val res = extract(vm) ?: return current
        if (matches(res)) {
            slot.clearDirty()
            slot.flow.value = res
        }
        return res
    }

    private fun <V> overrideSlot(target: ScreenTarget, slot: ScreenSlot<V>, v: V?) {
        if (v == null) return
        testOverriddenTargets.add(target)
        slot.flow.value = v
    }

    fun showViewsForTest(
        home: HomeViewModel? = null,
        project: ProjectViewModel? = null,
        newSession: NewSessionViewModel? = null,
        connection: ConnectionViewModel? = null,
        settings: SettingsViewModel? = null,
        machineStatus: MachineStatusViewModel? = null,
        machineSettings: MachineSettingsViewModel? = null,
        quota: QuotaViewModel? = null,
        devices: DevicesViewModel? = null,
        clientDetail: ClientDetailViewModel? = null,
        directDiagnostics: DirectDiagnosticsViewModel? = null,
        schedules: SchedulesViewModel? = null,
        scheduleDetail: ScheduleDetailViewModel? = null,
        scheduleForm: ScheduleFormViewModel? = null,
        scheduleStrips: Map<String, ScheduleSessionStripViewModel> = emptyMap(),
        sessions: Map<String, SessionViewModel> = emptyMap(),
        usage: UsageViewModel? = null,
        appRoot: AppRootViewModel? = null,
        onboarding: OnboardingViewModel? = null,
        addDevice: AddDeviceViewModel? = null,
        accountSecurity: AccountSecurityViewModel? = null,
        handoff: HandoffViewModel? = null,
        exitConfirm: ExitConfirmView? = null,
    ) {
        if (closed.get()) return
        runOnWorkerBlocking {
            if (home != null || project != null || newSession != null || connection != null) {
                testOverrideViews = true
            }
            overrideSlot(ScreenTarget.SCREEN_TARGET_SCHEDULES, schedulesSlot, schedules)
            overrideSlot(ScreenTarget.SCREEN_TARGET_SCHEDULE_DETAIL, scheduleDetailSlot, scheduleDetail)
            overrideSlot(ScreenTarget.SCREEN_TARGET_SCHEDULE_FORM, scheduleFormSlot, scheduleForm)
            overrideSlot(ScreenTarget.SCREEN_TARGET_DIRECT_DIAGNOSTICS, directDiagnosticsSlot, directDiagnostics)
            overrideSlot(ScreenTarget.SCREEN_TARGET_APP_ROOT, appRootSlot, appRoot)
            overrideSlot(ScreenTarget.SCREEN_TARGET_ONBOARDING, onboardingSlot, onboarding)
            overrideSlot(ScreenTarget.SCREEN_TARGET_ADD_DEVICE, addDeviceSlot, addDevice)
            overrideSlot(ScreenTarget.SCREEN_TARGET_ACCOUNT_SECURITY, accountSecuritySlot, accountSecurity)
            overrideSlot(ScreenTarget.SCREEN_TARGET_HANDOFF, handoffSlot, handoff)
            overrideSlot(ScreenTarget.SCREEN_TARGET_EXIT_CONFIRM, exitConfirmSlot, exitConfirm)
            home?.let { homeSlot.flow.value = it }
            project?.let { projectSlot.flow.value = it }
            newSession?.let { newSessionSlot.flow.value = it }
            connection?.let { connectionSlot.flow.value = it }
            settings?.let { settingsSlot.flow.value = it }
            machineStatus?.let { machineStatusSlot.flow.value = it }
            machineSettings?.let { machineSettingsSlot.flow.value = it }
            overrideSlot(ScreenTarget.SCREEN_TARGET_QUOTA, quotaSlot, quota)
            overrideSlot(ScreenTarget.SCREEN_TARGET_DEVICES, devicesSlot, devices)
            clientDetail?.let { clientDetailSlot.flow.value = it }
            usage?.let { overrideSlot(ScreenTarget.SCREEN_TARGET_USAGE, usageSlot, it) }
            watchers.overrideTestViews(scheduleStrips, sessions)
        }
    }
}
