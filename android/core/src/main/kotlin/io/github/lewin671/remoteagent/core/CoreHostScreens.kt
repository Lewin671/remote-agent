package io.github.lewin671.remoteagent.core

import io.github.lewin671.remoteagent.core.proto.*
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.merge
import kotlinx.coroutines.launch
import java.util.Collections
import java.util.concurrent.atomic.AtomicBoolean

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

internal class CoreHostScreenState(private val host: CoreHost) {
    val screenSlots = LinkedHashMap<ScreenTarget, ScreenSlot<*>>()
    val pendingRenders = LinkedHashSet<ScreenTarget>()
    var coalescingRenders = false
    @Volatile var testOverrideViews = false
    val testOverriddenTargets: MutableSet<ScreenTarget> = Collections.synchronizedSet(HashSet())
    val appRootSettleWaiters = mutableListOf<CompletableDeferred<AppRootViewModel>>()
    var lazySubJob: Job? = null

    private fun <V> registerScreen(
        target: ScreenTarget,
        initial: V,
        build: () -> Screen?,
        extract: (ViewModel) -> V?,
    ): ScreenSlot<V> = ScreenSlot(initial, build, extract, lazy = target in LAZY_SUBSCREENS).also { screenSlots[target] = it }

    val homeSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_HOME, HomeViewModel.getDefaultInstance(),
        { Screen.newBuilder().setHome(HomeScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.HOME) it.home else null },
    )

    val projectSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_PROJECT, ProjectViewModel.getDefaultInstance(),
        { Screen.newBuilder().setProject(ProjectScreenRequest.newBuilder().setMachineId(host.projectMachineId)).build() },
        { if (it.viewCase == ViewModel.ViewCase.PROJECT) it.project else null },
    )

    val newSessionSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_NEW_SESSION, NewSessionViewModel.getDefaultInstance(),
        { Screen.newBuilder().setNewSession(NewSessionScreenRequest.newBuilder().setProjectKey(host.newSessionProjectKey)).build() },
        { if (it.viewCase == ViewModel.ViewCase.NEW_SESSION) it.newSession else null },
    )

    val connectionSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_CONNECTION, ConnectionViewModel.getDefaultInstance(),
        { Screen.newBuilder().setConnection(ConnectionScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.CONNECTION) it.connection else null },
    )

    val settingsSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_SETTINGS, SettingsViewModel.getDefaultInstance(),
        { Screen.newBuilder().setSettings(SettingsScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.SETTINGS) it.settings else null },
    )

    val machineStatusSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_MACHINE_STATUS, MachineStatusViewModel.getDefaultInstance(),
        { host.machineStatusId.takeIf { it.isNotEmpty() }?.let { Screen.newBuilder().setMachineStatus(MachineStatusScreenRequest.newBuilder().setMachineId(it)).build() } },
        { if (it.viewCase == ViewModel.ViewCase.MACHINE_STATUS) it.machineStatus else null },
    )

    val machineSettingsSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_MACHINE_SETTINGS, MachineSettingsViewModel.getDefaultInstance(),
        { host.machineSettingsId.takeIf { it.isNotEmpty() }?.let { Screen.newBuilder().setMachineSettings(MachineSettingsScreenRequest.newBuilder().setMachineId(it)).build() } },
        { if (it.viewCase == ViewModel.ViewCase.MACHINE_SETTINGS) it.machineSettings else null },
    )

    val directDiagnosticsSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_DIRECT_DIAGNOSTICS, DirectDiagnosticsViewModel.getDefaultInstance(),
        { host.directDiagnosticsId.takeIf { it.isNotEmpty() }?.let { Screen.newBuilder().setDirectDiagnostics(DirectDiagnosticsScreenRequest.newBuilder().setMachineId(it)).build() } },
        { if (it.viewCase == ViewModel.ViewCase.DIRECT_DIAGNOSTICS) it.directDiagnostics else null },
    )

    val quotaSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_QUOTA, QuotaViewModel.getDefaultInstance(),
        { Screen.newBuilder().setQuota(QuotaScreenRequest.newBuilder().setMachineId(host.quotaMachineId).setFilterAgent(host.quotaFilterAgent)).build() },
        { if (it.viewCase == ViewModel.ViewCase.QUOTA) it.quota else null },
    )

    val devicesSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_DEVICES, DevicesViewModel.getDefaultInstance(),
        { Screen.newBuilder().setDevices(DevicesScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.DEVICES) it.devices else null },
    )

    val clientDetailSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_CLIENT_DETAIL, ClientDetailViewModel.getDefaultInstance(),
        { host.clientDetailId.takeIf { it.isNotEmpty() }?.let { Screen.newBuilder().setClientDetail(ClientDetailScreenRequest.newBuilder().setDeviceId(it)).build() } },
        { if (it.viewCase == ViewModel.ViewCase.CLIENT_DETAIL) it.clientDetail else null },
    )

    val usageSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_USAGE, UsageViewModel.getDefaultInstance(),
        {
            host.usageMachineId.takeIf { it.isNotEmpty() }?.let { mid ->
                Screen.newBuilder().setUsage(
                    UsageScreenRequest.newBuilder()
                        .setMachineId(mid)
                        .setFocusAgent(host.usageFocusAgent)
                        .setFocusModel(host.usageFocusModel)
                        .setPreset(host.usagePreset)
                        .setCustomStartMs(host.usageCustomStartMs)
                        .setCustomEndMs(host.usageCustomEndMs),
                ).build()
            }
        },
        { if (it.viewCase == ViewModel.ViewCase.USAGE) it.usage else null },
    )

    val schedulesSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_SCHEDULES, SchedulesViewModel.getDefaultInstance(),
        { Screen.newBuilder().setSchedules(SchedulesScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.SCHEDULES) it.schedules else null },
    )

    val scheduleDetailSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_SCHEDULE_DETAIL, ScheduleDetailViewModel.getDefaultInstance(),
        {
            if (host.scheduleDetailMachineId.isEmpty() || host.scheduleDetailTaskId.isEmpty()) null
            else Screen.newBuilder().setScheduleDetail(
                ScheduleDetailScreenRequest.newBuilder()
                    .setMachineId(host.scheduleDetailMachineId)
                    .setTaskId(host.scheduleDetailTaskId),
            ).build()
        },
        { if (it.viewCase == ViewModel.ViewCase.SCHEDULE_DETAIL) it.scheduleDetail else null },
    )

    val scheduleFormSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_SCHEDULE_FORM, ScheduleFormViewModel.getDefaultInstance(),
        { Screen.newBuilder().setScheduleForm(ScheduleFormScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.SCHEDULE_FORM) it.scheduleForm else null },
    )

    val appRootSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_APP_ROOT, AppRootViewModel.getDefaultInstance(),
        { Screen.newBuilder().setAppRoot(AppRootScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.APP_ROOT) it.appRoot else null },
    )

    val onboardingSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_ONBOARDING, OnboardingViewModel.getDefaultInstance(),
        { Screen.newBuilder().setOnboarding(OnboardingScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.ONBOARDING) it.onboarding else null },
    )

    val addDeviceSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_ADD_DEVICE, AddDeviceViewModel.getDefaultInstance(),
        { Screen.newBuilder().setAddDevice(AddDeviceScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.ADD_DEVICE) it.addDevice else null },
    )

    val accountSecuritySlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_ACCOUNT_SECURITY, AccountSecurityViewModel.getDefaultInstance(),
        { Screen.newBuilder().setAccountSecurity(AccountSecurityScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.ACCOUNT_SECURITY) it.accountSecurity else null },
    )

    val handoffSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_HANDOFF, HandoffViewModel.getDefaultInstance(),
        { Screen.newBuilder().setHandoff(HandoffScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.HANDOFF) it.handoff else null },
    )

    val exitConfirmSlot = registerScreen(
        ScreenTarget.SCREEN_TARGET_EXIT_CONFIRM, ExitConfirmView.getDefaultInstance(),
        { Screen.newBuilder().setExitConfirm(ExitConfirmScreenRequest.getDefaultInstance()).build() },
        { if (it.viewCase == ViewModel.ViewCase.EXIT_CONFIRM) it.exitConfirm else null },
    )

    fun <V> overrideSlot(target: ScreenTarget, slot: ScreenSlot<V>, v: V?) {
        if (v == null) return
        testOverriddenTargets.add(target)
        slot.flow.value = v
    }

    fun cancelLazySubscriptions() {
        lazySubJob?.cancel()
        lazySubJob = null
    }
}

internal val CoreHost.projectSlot: ScreenSlot<ProjectViewModel> get() = screens.projectSlot
internal val CoreHost.newSessionSlot: ScreenSlot<NewSessionViewModel> get() = screens.newSessionSlot
internal val CoreHost.settingsSlot: ScreenSlot<SettingsViewModel> get() = screens.settingsSlot
internal val CoreHost.machineStatusSlot: ScreenSlot<MachineStatusViewModel> get() = screens.machineStatusSlot
internal val CoreHost.machineSettingsSlot: ScreenSlot<MachineSettingsViewModel> get() = screens.machineSettingsSlot
internal val CoreHost.directDiagnosticsSlot: ScreenSlot<DirectDiagnosticsViewModel> get() = screens.directDiagnosticsSlot
internal val CoreHost.quotaSlot: ScreenSlot<QuotaViewModel> get() = screens.quotaSlot
internal val CoreHost.devicesSlot: ScreenSlot<DevicesViewModel> get() = screens.devicesSlot
internal val CoreHost.clientDetailSlot: ScreenSlot<ClientDetailViewModel> get() = screens.clientDetailSlot
internal val CoreHost.usageSlot: ScreenSlot<UsageViewModel> get() = screens.usageSlot
internal val CoreHost.scheduleDetailSlot: ScreenSlot<ScheduleDetailViewModel> get() = screens.scheduleDetailSlot
internal val CoreHost.appRootSettleWaiters: MutableList<CompletableDeferred<AppRootViewModel>> get() = screens.appRootSettleWaiters
internal val CoreHost.isTestOverrideViews: Boolean get() = screens.testOverrideViews

private inline val CoreHostScreenOps.host: CoreHost get() = this as CoreHost

sealed interface CoreHostScreenOps {
    val homeView: StateFlow<HomeViewModel> get() = host.screens.homeSlot.view
    val projectView: StateFlow<ProjectViewModel> get() = host.screens.projectSlot.view
    val newSessionView: StateFlow<NewSessionViewModel> get() = host.screens.newSessionSlot.view
    val connectionView: StateFlow<ConnectionViewModel> get() = host.screens.connectionSlot.view
    val settingsView: StateFlow<SettingsViewModel> get() = host.screens.settingsSlot.view
    val machineStatusView: StateFlow<MachineStatusViewModel> get() = host.screens.machineStatusSlot.view
    val machineSettingsView: StateFlow<MachineSettingsViewModel> get() = host.screens.machineSettingsSlot.view
    val directDiagnosticsView: StateFlow<DirectDiagnosticsViewModel> get() = host.screens.directDiagnosticsSlot.view
    val quotaView: StateFlow<QuotaViewModel> get() = host.screens.quotaSlot.view
    val devicesView: StateFlow<DevicesViewModel> get() = host.screens.devicesSlot.view
    val clientDetailView: StateFlow<ClientDetailViewModel> get() = host.screens.clientDetailSlot.view
    val usageView: StateFlow<UsageViewModel> get() = host.screens.usageSlot.view
    val schedulesView: StateFlow<SchedulesViewModel> get() = host.screens.schedulesSlot.view
    val scheduleDetailView: StateFlow<ScheduleDetailViewModel> get() = host.screens.scheduleDetailSlot.view
    val scheduleFormView: StateFlow<ScheduleFormViewModel> get() = host.screens.scheduleFormSlot.view
    val appRootView: StateFlow<AppRootViewModel> get() = host.screens.appRootSlot.view
    val onboardingView: StateFlow<OnboardingViewModel> get() = host.screens.onboardingSlot.view
    val addDeviceView: StateFlow<AddDeviceViewModel> get() = host.screens.addDeviceSlot.view
    val accountSecurityView: StateFlow<AccountSecurityViewModel> get() = host.screens.accountSecuritySlot.view
    val handoffView: StateFlow<HandoffViewModel> get() = host.screens.handoffSlot.view
    val exitConfirmView: StateFlow<ExitConfirmView> get() = host.screens.exitConfirmSlot.view

    fun refreshScreenOnWorker(target: ScreenTarget, fromRender: Boolean = false) {
        val h = host
        val s = h.screens
        if (h.closed.get() || s.testOverrideViews || target in s.testOverriddenTargets) return
        when (target) {
            ScreenTarget.SCREEN_TARGET_SESSION -> h.refreshSessionsOnWorker()
            ScreenTarget.SCREEN_TARGET_SCHEDULE_SESSION_STRIP -> h.refreshScheduleStripsOnWorker()
            ScreenTarget.SCREEN_TARGET_ATTACHMENT_DRAFT -> h.refreshDraftsOnWorker()
            ScreenTarget.SCREEN_TARGET_PROJECT -> {
                h.refreshSlotOnWorker(target, fromRender)
                h.refreshDirPickersOnWorker()
            }
            else -> {
                val vm = h.refreshSlotOnWorker(target, fromRender) ?: return
                if (target == ScreenTarget.SCREEN_TARGET_APP_ROOT && vm.viewCase == ViewModel.ViewCase.APP_ROOT) {
                    val ar = vm.appRoot
                    if (ar.stage != AppRootStage.APP_ROOT_STAGE_LOADING && ar.stage != AppRootStage.APP_ROOT_STAGE_UNSPECIFIED) {
                        val waiters = synchronized(s.appRootSettleWaiters) {
                            s.appRootSettleWaiters.toList().also { s.appRootSettleWaiters.clear() }
                        }
                        waiters.forEach { it.complete(ar) }
                    }
                }
            }
        }
    }

    fun refreshScreenAsync(target: ScreenTarget) {
        host.dispatchAction { host.refreshScreenOnWorker(target) }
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
        val h = host
        if (h.closed.get()) return
        val s = h.screens
        h.runOnWorkerBlocking {
            if (home != null || project != null || newSession != null || connection != null) {
                s.testOverrideViews = true
            }
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_SCHEDULES, s.schedulesSlot, schedules)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_SCHEDULE_DETAIL, s.scheduleDetailSlot, scheduleDetail)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_SCHEDULE_FORM, s.scheduleFormSlot, scheduleForm)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_DIRECT_DIAGNOSTICS, s.directDiagnosticsSlot, directDiagnostics)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_APP_ROOT, s.appRootSlot, appRoot)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_ONBOARDING, s.onboardingSlot, onboarding)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_ADD_DEVICE, s.addDeviceSlot, addDevice)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_ACCOUNT_SECURITY, s.accountSecuritySlot, accountSecurity)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_HANDOFF, s.handoffSlot, handoff)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_EXIT_CONFIRM, s.exitConfirmSlot, exitConfirm)
            home?.let { s.homeSlot.flow.value = it }
            project?.let { s.projectSlot.flow.value = it }
            newSession?.let { s.newSessionSlot.flow.value = it }
            connection?.let { s.connectionSlot.flow.value = it }
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_SETTINGS, s.settingsSlot, settings)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_MACHINE_STATUS, s.machineStatusSlot, machineStatus)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_MACHINE_SETTINGS, s.machineSettingsSlot, machineSettings)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_QUOTA, s.quotaSlot, quota)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_DEVICES, s.devicesSlot, devices)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_CLIENT_DETAIL, s.clientDetailSlot, clientDetail)
            s.overrideSlot(ScreenTarget.SCREEN_TARGET_USAGE, s.usageSlot, usage)
            h.watchers.overrideTestViews(scheduleStrips, sessions)
        }
    }
}

internal fun CoreHost.startLazyScreenSubscriptions() {
    val lazySubCounts = LAZY_SUBSCREENS.mapNotNull { target ->
        screens.screenSlots[target]?.let { slot ->
            slot.flow.subscriptionCount.map { count -> target to count }
        }
    }
    if (lazySubCounts.isNotEmpty()) {
        screens.lazySubJob = scope.launch(Dispatchers.Unconfined) {
            merge(*lazySubCounts.toTypedArray()).collect { (target, count) ->
                if (count > 0 && screens.screenSlots[target]?.consumeDirty() == true) {
                    dispatchAction { refreshScreenOnWorker(target) }
                }
            }
        }
    }
}

internal fun CoreHost.cancelLazySubscriptions() {
    screens.cancelLazySubscriptions()
}

internal fun CoreHost.flushPendingRenders() {
    val s = screens
    val targets = synchronized(s.pendingRenders) {
        if (s.pendingRenders.isEmpty() || closed.get()) {
            s.pendingRenders.clear()
            return
        }
        s.pendingRenders.toList().also { s.pendingRenders.clear() }
    }
    if (!s.testOverrideViews) {
        for (target in targets) refreshScreenOnWorker(target, fromRender = true)
    }
}

internal fun CoreHost.renderScreensOnWorker(targets: List<ScreenTarget>) {
    val s = screens
    if (s.coalescingRenders) {
        synchronized(s.pendingRenders) { s.pendingRenders.addAll(targets) }
    } else if (!s.testOverrideViews) {
        for (target in targets) refreshScreenOnWorker(target, fromRender = true)
    }
}

internal fun CoreHost.enqueueRenderOrRun(target: ScreenTarget, immediate: () -> Unit) {
    val s = screens
    if (s.coalescingRenders) {
        synchronized(s.pendingRenders) { s.pendingRenders.add(target) }
    } else {
        immediate()
    }
}

internal fun <V> CoreHost.snapshotSlot(
    target: ScreenTarget,
    slot: ScreenSlot<V>,
    matches: (V) -> Boolean = { false },
    screen: () -> Screen,
    extract: (ViewModel) -> V?,
): V {
    val current = slot.flow.value
    val s = screens
    if (s.testOverrideViews || target in s.testOverriddenTargets || (!slot.isDirty() && matches(current))) return current
    val vm = viewOnWorker(screen()) ?: return current
    val res = extract(vm) ?: return current
    if (matches(res)) {
        slot.clearDirty()
        slot.flow.value = res
    }
    return res
}

private fun CoreHost.refreshSlotOnWorker(target: ScreenTarget, fromRender: Boolean): ViewModel? {
    val slot = screens.screenSlots[target] ?: return null
    if (fromRender && target in LAZY_SUBSCREENS && slot.flow.subscriptionCount.value == 0) {
        slot.markDirty()
        return null
    }
    val screen = slot.build() ?: return null
    val vm = viewOnWorker(screen) ?: return null
    slot.clearDirty()
    slot.update(vm)
    return vm
}
