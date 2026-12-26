package io.github.lewin671.remoteagent.core

import com.google.protobuf.ByteString
import com.google.protobuf.UnsafeByteOperations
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

private val DEFAULT_SESSION_WINDOW: SessionWindowRequest = SessionWindowRequest.getDefaultInstance()
private const val INITIAL_ENTROPY_IDS = 32
private const val WORKER_BARRIER_TIMEOUT_SECONDS = 60L
private const val INITIAL_ENTROPY_FLOATS = 32
private const val INITIAL_ENTROPY_RANDOM_BYTES = 4096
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
    private val random: SecureRandom = SecureRandom(),
    internal val initialLocale: String = "zh-CN",
) : CoreHostStorageOps, CoreHostMediaOps, CoreHostTransportOps, CoreHostSecurityOps {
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

    private val timers = HashMap<Long, Job>()
    internal val machinePollTimers = HashMap<String, Job>()
    internal val liveMachineWatchers = LinkedHashMap<String, MutableSet<String>>()
    private var lazySubJob: Job? = null

    private class KeyedWatcher<V, K>(
        val flow: MutableStateFlow<V>,
        var meta: K,
        var refCount: Int = 0,
    )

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

    private val sessionWatchers = LinkedHashMap<String, KeyedWatcher<SessionViewModel, SessionWindowRequest>>()
    private val testSessionViews = HashMap<String, SessionViewModel>()
    private val scheduleStripWatchers = HashMap<String, KeyedWatcher<ScheduleSessionStripViewModel, Unit>>()
    private val testScheduleStripViews = HashMap<String, ScheduleSessionStripViewModel>()
    private val dirPickerWatchers = HashMap<String, KeyedWatcher<DirPickerView, Unit>>()
    private val draftWatchers = HashMap<String, KeyedWatcher<AttachmentDraftView, DraftScope>>()
    private val testDraftViews = HashMap<String, AttachmentDraftView>()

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

    private var calendarMonthHistory: Int = 0
    private var calendarDayHistory: Int = 0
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

    private class RestoreComposerSlot(
        val channel: Channel<SessionRestoreComposerEffect> = Channel(capacity = 4),
        var collectors: Int = 0,
        var pending: Int = 0,
    )

    private val restoreComposerLock = Any()
    private val restoreComposerSlots = LinkedHashMap<String, RestoreComposerSlot>()

    internal fun emitRestoreComposer(effect: SessionRestoreComposerEffect) {
        val sid = effect.sessionId
        if (sid.isEmpty()) return
        synchronized(restoreComposerLock) {
            if (closed.get()) return
            var slot = restoreComposerSlots[sid]
            if (slot == null) {
                if (restoreComposerSlots.size >= 64) {
                    val evictKey = restoreComposerSlots.entries.firstOrNull { it.value.collectors == 0 }?.key
                    if (evictKey != null) {
                        restoreComposerSlots.remove(evictKey)?.channel?.close()
                    }
                }
                slot = RestoreComposerSlot()
                restoreComposerSlots[sid] = slot
            }
            if (slot.channel.trySend(effect).isSuccess) {
                slot.pending++
            }
        }
    }

    fun restoreComposerEvents(sessionId: String): Flow<SessionRestoreComposerEffect> = flow {
        val slot = synchronized(restoreComposerLock) {
            if (closed.get()) return@flow
            restoreComposerSlots.getOrPut(sessionId) { RestoreComposerSlot() }.also { it.collectors++ }
        }
        try {
            for (ev in slot.channel) {
                synchronized(restoreComposerLock) {
                    if (slot.pending > 0) slot.pending--
                }
                emit(ev)
            }
        } finally {
            synchronized(restoreComposerLock) {
                slot.collectors--
                if (slot.collectors == 0 && slot.pending == 0 && restoreComposerSlots[sessionId] === slot) {
                    restoreComposerSlots.remove(sessionId)
                    slot.channel.close()
                }
            }
        }
    }

    internal fun clearRestoreComposerEvents() {
        val slots = synchronized(restoreComposerLock) {
            restoreComposerSlots.values.toList().also { restoreComposerSlots.clear() }
        }
        for (slot in slots) {
            slot.channel.close()
        }
    }

    init {
        if (!closed.get()) {
            mailbox.trySend {
                if (!closed.get()) {
                    dispatchOnWorker(
                        CoreEvent.newBuilder()
                            .setLifecycle(LifecycleEvent.newBuilder().setEntropyProvided(buildEntropyProvided(INITIAL_ENTROPY_IDS, INITIAL_ENTROPY_FLOATS, INITIAL_ENTROPY_RANDOM_BYTES)))
                            .build(),
                    )
                    val reqs = viewOnWorker(
                        Screen.newBuilder().setAppRoot(AppRootScreenRequest.getDefaultInstance()).build(),
                    )?.takeIf { it.viewCase == ViewModel.ViewCase.APP_ROOT }?.appRoot?.shellRequirements
                    calendarMonthHistory = reqs?.calendarMonthHistory ?: 0
                    calendarDayHistory = reqs?.calendarDayHistory ?: 0
                    val nowMs = clock()
                    val tz = zone()
                    dispatchOnWorker(
                        CoreEvent.newBuilder()
                            .setLifecycle(LifecycleEvent.newBuilder().setClockUpdated(buildLocalCalendar(nowMs, tz, calendarMonthHistory, calendarDayHistory)))
                            .build(),
                    )
                    dispatchOnWorker(CoreEvent.newBuilder().setSchedules(ScheduleEvent.newBuilder().setScheduleLocalContext(buildScheduleLocalContext(nowMs, tz))).build())
                    dispatchOnWorker(CoreEvent.newBuilder().setLifecycle(LifecycleEvent.newBuilder().setLocaleChanged(LocaleChangedEvent.newBuilder().setUiLocale(initialLocale))).build())
                    refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_HOME)
                    refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_PROJECT)
                    refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_NEW_SESSION)
                    refreshScreenOnWorker(ScreenTarget.SCREEN_TARGET_CONNECTION)
                }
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

    internal fun activeTimerCountForTest(): Int = synchronized(timers) { timers.size }

    internal fun activeMachinePollTimerCountForTest(): Int = synchronized(machinePollTimers) { machinePollTimers.size }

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

    private fun handleLifecycleEffect(effect: LifecycleEffect) {
        when (effect.effectCase) {
            LifecycleEffect.EffectCase.RENDER -> {
                val targets = effect.render.screensList.distinct()
                if (coalescingRenders) {
                    synchronized(pendingRenders) { pendingRenders.addAll(targets) }
                } else if (!testOverrideViews) {
                    for (target in targets) refreshScreenOnWorker(target, fromRender = true)
                }
            }
            LifecycleEffect.EffectCase.SCHEDULE_TIMER -> scheduleTimer(effect.scheduleTimer)
            LifecycleEffect.EffectCase.CANCEL_TIMER -> cancelTimer(effect.cancelTimer)
            LifecycleEffect.EffectCase.NAVIGATE -> {
                _navigationEvents.trySend(effect.navigate)
            }
            LifecycleEffect.EffectCase.REQUEST_ENTROPY -> {
                val req = effect.requestEntropy
                val ids = maxOf(req.minIds, INITIAL_ENTROPY_IDS / 2)
                val floats = maxOf(req.minFloats, INITIAL_ENTROPY_FLOATS / 2)
                dispatch(
                    CoreEvent.newBuilder()
                        .setLifecycle(LifecycleEvent.newBuilder().setEntropyProvided(buildEntropyProvided(ids, floats, req.minRandomBytes)))
                        .build(),
                )
            }
            LifecycleEffect.EffectCase.EFFECT_NOT_SET, null -> Unit
        }
    }

    private fun buildEntropyProvided(minIds: Int, minFloats: Int, minRandomBytes: Int = 0): EntropyProvided {
        val b = EntropyProvided.newBuilder()
        val idBytes = ByteArray(16)
        repeat(minIds.coerceAtLeast(0)) {
            random.nextBytes(idBytes)
            b.addRandomIds(idBytes.hex())
        }
        repeat(minFloats.coerceAtLeast(0)) {
            b.addUnitFloats(random.nextDouble())
        }
        if (minRandomBytes > 0) {
            val raw = ByteArray(maxOf(minRandomBytes, INITIAL_ENTROPY_RANDOM_BYTES))
            random.nextBytes(raw)
            b.setRandomBytes(UnsafeByteOperations.unsafeWrap(raw))
        }
        return b.build()
    }

    internal fun scheduleTimer(eff: ScheduleTimerEffect) {
        val id = eff.timerId
        val kind = eff.kind
        val key = eff.key
        val delayMs = eff.delayMs.coerceAtLeast(0L)
        lateinit var job: Job
        job = scope.launch(start = CoroutineStart.LAZY) {
            if (delayMs > 0L) delay(delayMs)
            if (!isActive || closed.get()) return@launch
            dispatchAction {
                val active = synchronized(timers) { (timers[id] === job).also { if (it) timers.remove(id) } }
                if (active) sendOnWorker { setLifecycle(LifecycleEvent.newBuilder().setTimerFired(TimerFiredEvent.newBuilder().setTimerId(id).setKind(kind).setKey(key))) }
            }
        }
        val shouldStart = synchronized(timers) {
            if (closed.get()) {
                false
            } else {
                timers.remove(id)?.cancel()
                timers[id] = job
                true
            }
        }
        if (shouldStart) {
            job.start()
        } else {
            job.cancel()
        }
    }

    private fun cancelTimer(eff: CancelTimerEffect) {
        synchronized(timers) { timers.remove(eff.timerId)?.cancel() }
    }

    fun refreshScreenOnWorker(target: ScreenTarget, fromRender: Boolean = false) {
        if (closed.get() || testOverrideViews || target in testOverriddenTargets) return
        when (target) {
            ScreenTarget.SCREEN_TARGET_SESSION -> refreshAllKeyed(sessionWatchers, ::refreshSessionOnWorker)
            ScreenTarget.SCREEN_TARGET_SCHEDULE_SESSION_STRIP -> refreshAllKeyed(scheduleStripWatchers, ::refreshScheduleStripOnWorker)
            ScreenTarget.SCREEN_TARGET_ATTACHMENT_DRAFT -> refreshAllKeyed(draftWatchers, ::refreshDraftOnWorker)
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
                refreshAllKeyed(dirPickerWatchers, ::refreshDirPickerOnWorker)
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

    private fun refreshDirPickerOnWorker(pickerKey: String) {
        if (pickerKey.isEmpty() || closed.get() || testOverrideViews) return
        val watcher = synchronized(dirPickerWatchers) { dirPickerWatchers[pickerKey] ?: return }
        val screen = Screen.newBuilder()
            .setProject(ProjectScreenRequest.newBuilder().setPickerKey(pickerKey))
            .build()
        val vm = viewOnWorker(screen) ?: return
        if (vm.viewCase == ViewModel.ViewCase.PROJECT && vm.project.hasManage()) {
            watcher.flow.value = vm.project.manage.dirPicker
        }
    }

    private fun <V, K> refreshAllKeyed(
        watchers: HashMap<String, KeyedWatcher<V, K>>,
        refresh: (String) -> Unit,
    ) {
        for (id in synchronized(watchers) { watchers.keys.toList() }) refresh(id)
    }

    private fun refreshScheduleStripOnWorker(sessionId: String) {
        if (sessionId.isEmpty() || closed.get() || testOverrideViews) return
        if (synchronized(scheduleStripWatchers) { sessionId in testScheduleStripViews }) return
        val watcher = synchronized(scheduleStripWatchers) { scheduleStripWatchers[sessionId] ?: return }
        val screen = Screen.newBuilder().setScheduleSessionStrip(ScheduleSessionStripScreenRequest.newBuilder().setSessionId(sessionId)).build()
        val vm = viewOnWorker(screen) ?: return
        if (vm.viewCase == ViewModel.ViewCase.SCHEDULE_SESSION_STRIP) watcher.flow.value = vm.scheduleSessionStrip
    }

    private fun refreshSessionOnWorker(sessionId: String) {
        if (sessionId.isEmpty() || closed.get() || testOverrideViews) return
        if (synchronized(sessionWatchers) { sessionId in testSessionViews }) return
        val (watcher, window) = synchronized(sessionWatchers) {
            val w = sessionWatchers[sessionId] ?: return
            w to w.meta
        }
        val screen = Screen.newBuilder()
            .setSession(SessionScreenRequest.newBuilder().setSessionId(sessionId).setWindow(window))
            .build()
        val vm = viewOnWorker(screen) ?: return
        if (vm.viewCase == ViewModel.ViewCase.SESSION) watcher.flow.value = vm.session
    }

    private fun refreshDraftOnWorker(scopeKey: String) {
        if (scopeKey.isEmpty() || closed.get() || testOverrideViews) return
        if (synchronized(draftWatchers) { scopeKey in testDraftViews }) return
        val (watcher, scope) = synchronized(draftWatchers) {
            val w = draftWatchers[scopeKey] ?: return
            w to w.meta
        }
        val screen = Screen.newBuilder()
            .setAttachmentDraft(AttachmentDraftScreenRequest.newBuilder().setScope(scope))
            .build()
        val vm = viewOnWorker(screen) ?: return
        if (vm.viewCase == ViewModel.ViewCase.ATTACHMENT_DRAFT) watcher.flow.value = vm.attachmentDraft.draft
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

    private class KeyedWatchFlow<V, K>(
        private val lock: Any,
        private val key: Any,
        private val acquire: () -> KeyedWatcher<V, K>,
        private val release: () -> Unit,
    ) : Flow<V> {
        override suspend fun collect(collector: FlowCollector<V>) {
            val watcher = acquire()
            try {
                watcher.flow.collect { collector.emit(it) }
            } finally {
                release()
            }
        }

        override fun equals(other: Any?): Boolean =
            other is KeyedWatchFlow<*, *> && lock === other.lock && key == other.key

        override fun hashCode(): Int = 31 * System.identityHashCode(lock) + key.hashCode()
    }

    fun watchSession(sessionId: String, initialWindow: SessionWindowRequest? = null): Flow<SessionViewModel> =
        KeyedWatchFlow(sessionWatchers, sessionId to initialWindow, { acquireSessionWatcher(sessionId, initialWindow) }) {
            releaseSessionWatcher(sessionId)
        }

    fun watchScheduleSessionStrip(sessionId: String): Flow<ScheduleSessionStripViewModel> =
        KeyedWatchFlow(scheduleStripWatchers, sessionId, { acquireScheduleStripWatcher(sessionId) }) {
            synchronized(scheduleStripWatchers) {
                val existing = scheduleStripWatchers[sessionId] ?: return@synchronized
                if (--existing.refCount <= 0) scheduleStripWatchers.remove(sessionId)
            }
        }

    fun watchDirPicker(pickerKey: String): Flow<DirPickerView> {
        require(pickerKey.isNotEmpty()) { "pickerKey must not be empty" }
        return KeyedWatchFlow(dirPickerWatchers, pickerKey, { acquireDirPickerWatcher(pickerKey) }) {
            synchronized(dirPickerWatchers) {
                val existing = dirPickerWatchers[pickerKey] ?: return@synchronized
                if (--existing.refCount <= 0) dirPickerWatchers.remove(pickerKey)
            }
        }
    }

    fun watchAttachmentDraft(scope: DraftScope): Flow<AttachmentDraftView> {
        val key = draftScopeStorageKey(scope)
        require(key.isNotEmpty()) { "draft scope must not be empty" }
        return KeyedWatchFlow(draftWatchers, key, { acquireDraftWatcher(key, scope) }) {
            synchronized(draftWatchers) {
                val existing = draftWatchers[key] ?: return@synchronized
                if (--existing.refCount <= 0) draftWatchers.remove(key)
            }
        }
    }

    fun snapshotAttachmentDraft(scope: DraftScope): AttachmentDraftView {
        val key = draftScopeStorageKey(scope)
        if (key.isEmpty() || closed.get()) return AttachmentDraftView.getDefaultInstance()
        synchronized(draftWatchers) {
            draftWatchers[key]?.flow?.value?.let { return it }
        }
        val vm = viewOnWorker(
            Screen.newBuilder()
                .setAttachmentDraft(AttachmentDraftScreenRequest.newBuilder().setScope(scope))
                .build(),
        )
        return if (vm != null && vm.viewCase == ViewModel.ViewCase.ATTACHMENT_DRAFT) vm.attachmentDraft.draft
        else AttachmentDraftView.getDefaultInstance()
    }

    fun updateSessionWindow(sessionId: String, window: SessionWindowRequest) {
        val updated = synchronized(sessionWatchers) {
            val w = sessionWatchers[sessionId] ?: return@synchronized false
            if (w.meta == window) return@synchronized false
            w.meta = window
            true
        }
        if (updated) dispatchAction { refreshSessionOnWorker(sessionId) }
    }

    fun cachedSessionView(sessionId: String): SessionViewModel? = synchronized(sessionWatchers) {
        sessionWatchers[sessionId]?.flow?.value ?: testSessionViews[sessionId]
    }

    fun currentSessionView(sessionId: String): SessionViewModel? =
        currentSessionView(sessionId, initialWindow = null)

    fun currentSessionView(sessionId: String, initialWindow: SessionWindowRequest?): SessionViewModel? {
        synchronized(sessionWatchers) {
            sessionWatchers[sessionId]?.flow?.value?.let { return it }
            testSessionViews[sessionId]?.let { return it }
        }
        return computeSessionView(sessionId, initialWindow)
    }

    private fun computeSessionView(sessionId: String, initialWindow: SessionWindowRequest?): SessionViewModel? {
        if (testOverrideViews || closed.get()) return null
        val screen = Screen.newBuilder()
            .setSession(
                SessionScreenRequest.newBuilder()
                    .setSessionId(sessionId)
                    .setWindow(initialWindow ?: DEFAULT_SESSION_WINDOW),
            )
            .build()
        val vm = viewOnWorker(screen) ?: return null
        return if (vm.viewCase == ViewModel.ViewCase.SESSION) vm.session else null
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

    private fun acquireSessionWatcher(sessionId: String, initialWindow: SessionWindowRequest?): KeyedWatcher<SessionViewModel, SessionWindowRequest> {
        var needsWindowRefresh = false
        val (watcher, becameActive) = synchronized(sessionWatchers) {
            val existing = sessionWatchers[sessionId]
            if (existing != null) {
                existing.refCount++
                if (initialWindow != null && existing.meta != initialWindow) {
                    existing.meta = initialWindow
                    needsWindowRefresh = true
                }
                existing to false
            } else {
                val created = KeyedWatcher(
                    MutableStateFlow(testSessionViews[sessionId] ?: SessionViewModel.getDefaultInstance()),
                    initialWindow ?: DEFAULT_SESSION_WINDOW,
                    refCount = 1,
                )
                sessionWatchers[sessionId] = created
                created to true
            }
        }
        if (becameActive) dispatchAction {
            sendOnWorker { setSession(SessionEvent.newBuilder().setSessionWatch(SessionWatchEvent.newBuilder().setSessionId(sessionId).setWatched(true))) }
            if (coalescingRenders) {
                synchronized(pendingRenders) { pendingRenders.add(ScreenTarget.SCREEN_TARGET_SESSION) }
            } else {
                refreshSessionOnWorker(sessionId)
            }
        } else if (needsWindowRefresh) dispatchAction {
            if (coalescingRenders) {
                synchronized(pendingRenders) { pendingRenders.add(ScreenTarget.SCREEN_TARGET_SESSION) }
            } else {
                refreshSessionOnWorker(sessionId)
            }
        }
        return watcher
    }

    private fun releaseSessionWatcher(sessionId: String) {
        val becameIdle = synchronized(sessionWatchers) {
            val existing = sessionWatchers[sessionId] ?: return
            existing.refCount--
            if (existing.refCount <= 0) {
                sessionWatchers.remove(sessionId)
                true
            } else false
        }
        if (becameIdle) send { setSession(SessionEvent.newBuilder().setSessionWatch(SessionWatchEvent.newBuilder().setSessionId(sessionId).setWatched(false))) }
    }

    private fun acquireScheduleStripWatcher(sessionId: String): KeyedWatcher<ScheduleSessionStripViewModel, Unit> {
        val (watcher, becameActive) = synchronized(scheduleStripWatchers) {
            val existing = scheduleStripWatchers[sessionId]
            if (existing != null) {
                existing.refCount++
                existing to false
            } else {
                val created = KeyedWatcher(
                    MutableStateFlow(testScheduleStripViews[sessionId] ?: ScheduleSessionStripViewModel.getDefaultInstance()),
                    Unit,
                    refCount = 1,
                )
                scheduleStripWatchers[sessionId] = created
                created to true
            }
        }
        if (becameActive) dispatchAction { refreshScheduleStripOnWorker(sessionId) }
        return watcher
    }

    private fun acquireDirPickerWatcher(pickerKey: String): KeyedWatcher<DirPickerView, Unit> {
        val (watcher, becameActive) = synchronized(dirPickerWatchers) {
            val existing = dirPickerWatchers[pickerKey]
            if (existing != null) {
                existing.refCount++
                existing to false
            } else {
                val created = KeyedWatcher(MutableStateFlow(DirPickerView.getDefaultInstance()), Unit, refCount = 1)
                dirPickerWatchers[pickerKey] = created
                created to true
            }
        }
        if (becameActive) dispatchAction { refreshDirPickerOnWorker(pickerKey) }
        return watcher
    }

    private fun acquireDraftWatcher(scopeKey: String, scope: DraftScope): KeyedWatcher<AttachmentDraftView, DraftScope> {
        val (watcher, becameActive) = synchronized(draftWatchers) {
            val existing = draftWatchers[scopeKey]
            if (existing != null) {
                existing.refCount++
                existing to false
            } else {
                val created = KeyedWatcher(
                    MutableStateFlow(testDraftViews[scopeKey] ?: AttachmentDraftView.getDefaultInstance()),
                    scope,
                    refCount = 1,
                )
                draftWatchers[scopeKey] = created
                created to true
            }
        }
        if (becameActive) dispatchAction {
            if (coalescingRenders) {
                synchronized(pendingRenders) { pendingRenders.add(ScreenTarget.SCREEN_TARGET_ATTACHMENT_DRAFT) }
            } else {
                refreshDraftOnWorker(scopeKey)
            }
        }
        return watcher
    }

    fun tickClock(nowMs: Long = clock()) = dispatchAction {
        val tz = zone()
        sendOnWorker {
            setLifecycle(LifecycleEvent.newBuilder().setClockUpdated(buildLocalCalendar(nowMs, tz, calendarMonthHistory, calendarDayHistory)))
        }
        sendOnWorker { setSchedules(ScheduleEvent.newBuilder().setScheduleLocalContext(buildScheduleLocalContext(nowMs, tz))) }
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
            if (scheduleStrips.isNotEmpty()) {
                synchronized(scheduleStripWatchers) {
                    testScheduleStripViews.putAll(scheduleStrips)
                    for ((sid, vm) in scheduleStrips) scheduleStripWatchers[sid]?.flow?.value = vm
                }
            }
            if (sessions.isNotEmpty()) {
                synchronized(sessionWatchers) {
                    testSessionViews.putAll(sessions)
                    for ((sid, vm) in sessions) sessionWatchers[sid]?.flow?.value = vm
                }
                synchronized(draftWatchers) {
                    for ((sid, vm) in sessions) {
                        if (vm.hasComposer() && vm.composer.hasDraft()) {
                            val sk = draftScopeStorageKey(sessionDraftScope(sid))
                            testDraftViews[sk] = vm.composer.draft
                            draftWatchers[sk]?.flow?.value = vm.composer.draft
                        }
                    }
                }
            }
        }
    }

    internal fun clearMachinePollTimers() {
        synchronized(machinePollTimers) {
            machinePollTimers.values.forEach { it.cancel() }
            machinePollTimers.clear()
        }
        synchronized(liveMachineWatchers) {
            liveMachineWatchers.clear()
            machineStatusId = ""
        }
    }

    fun close() {
        if (closed.compareAndSet(false, true)) {
            synchronized(timers) {
                timers.values.forEach { it.cancel() }
                timers.clear()
            }
            clearMachinePollTimers()
            for ((k, w) in pendingPushRpcs.entries.toList()) {
                if (pendingPushRpcs.remove(k, w)) w.completeExceptionally(IllegalStateException("core closed"))
            }
            for ((k, w) in pendingImageFetches.entries.toList()) {
                if (pendingImageFetches.remove(k, w)) {
                    w.completeExceptionally(CommandException("canceled", UiMessages.terminalAndroidClosed().messageText()))
                }
            }
            synchronized(appRootSettleWaiters) {
                appRootSettleWaiters.forEach { it.completeExceptionally(IllegalStateException("core closed")) }
                appRootSettleWaiters.clear()
            }
            synchronized(retryNowWaiters) {
                for (list in retryNowWaiters.values) list.forEach { it.complete(false) }
                retryNowWaiters.clear()
            }
            val pendingBarriers = synchronized(workerBarriers) {
                workerBarriers.toList().also { workerBarriers.clear() }
            }
            pendingBarriers.forEach { it.onAbort(IllegalStateException("CoreHost closed")) }
            _navigationEvents.close()
            _scheduleNavigationEvents.close()
            _prepareCleanupEvents.close()
            clearRestoreComposerEvents()
            terminalReopenListeners.clear()
            terminalHistoryRequestListeners.clear()
            terminalHistoryUpdatedListeners.clear()
            lazySubJob?.cancel()
            lazySubJob = null
            mailbox.close()
            if (ownsScope) scope.cancel()
            synchronized(coreLock) { core.close() }
        }
    }
}
