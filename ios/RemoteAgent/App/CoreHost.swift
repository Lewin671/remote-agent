// Pure M2 Executor & bridge between SwiftUI screens (`CoreScreens`) and Go `CoreClient`.
// Owns CoreClient, host clock/calendar, entropy, single-shot timers, stream & RPC
// task execution, and sequential CipherCache persistence. Zero sync rules live here.
import Foundation
import Observation
import RACore
import RAProto
import Security
import os

/// Main-actor observable snapshots published by `CoreHost` for the migrated screens.
@MainActor
@Observable
final class CoreScreens {
    struct RestoredComposer: Identifiable, Equatable, Sendable {
        let id = UUID()
        let effect: PBSessionRestoreComposerEffect
    }

    struct PendingCleanup: Identifiable, Equatable, Sendable {
        let id = UUID()
        let effect: PBPrepareCleanupSessionEffect
    }

    var home = PBCoreHomeViewModel()
    var connection = PBConnectionViewModel()
    var appRoot = PBAppRootViewModel()
    var onboarding = PBOnboardingViewModel()
    var addDevice = PBAddDeviceViewModel()
    var accountSecurity = PBAccountSecurityViewModel()
    var handoff = PBHandoffViewModel()
    var exitConfirm = PBExitConfirmView()
    /// Monotonic edit sequence settled back from Core for onboarding fields (pairing code/server).
    var settledOnboardingEditSeq: UInt64 = 0
    var projectDetail = PBCoreProjectDetailView()
    var manageProjects = PBCoreManageProjectsView()
    var dirPickers: [String: PBCoreDirPickerView] = [:]
    var newSession = PBCoreNewSessionViewModel()
    var sessions: [String: PBSessionViewModel] = [:]
    var homeSessionMenus: [String: PBSessionViewModel] = [:]
    var sessionDrafts: [String: PBAttachmentDraftView] = [:]
    var schedules = PBSchedulesViewModel()
    var scheduleDetail = PBScheduleDetailViewModel()
    var scheduleForm = PBScheduleFormViewModel()
    var scheduleStrips: [String: PBScheduleSessionStripViewModel] = [:]
    var settings = PBSettingsViewModel()
    var machineStatus = PBMachineStatusViewModel()
    var machineSettings = PBMachineSettingsViewModel()
    var usageView = PBCoreUsageViewModel()
    var quota = PBQuotaViewModel()
    var devices = PBDevicesViewModel()
    var clientDetail = PBClientDetailViewModel()
    var directDiagnostics = PBDirectDiagnosticsViewModel()
    var pendingComposerRestores: [RestoredComposer] = []
    var pendingCleanup: PendingCleanup?

    enum RenderSlot: Hashable, Sendable {
        case home
        case connection
        case appRoot
        case onboarding
        case addDevice
        case accountSecurity
        case handoff
        case exitConfirm
        case projectDetail
        case manageProjects
        case dirPicker(String)
        case newSession
        case schedules
        case scheduleDetail
        case scheduleForm
        case settings
        case machineStatus
        case machineSettings
        case quota
        case usageView
        case devices
        case clientDetail
        case directDiagnostics
        case session(String)
        case homeSessionMenu
        case sessionDraft(String)
        case scheduleStrip(String)

        var isAccountScoped: Bool {
            switch self {
            case .appRoot, .onboarding, .exitConfirm:
                return false
            case .home, .connection, .addDevice, .accountSecurity, .handoff,
                 .projectDetail, .manageProjects, .dirPicker, .newSession,
                 .schedules, .scheduleDetail, .scheduleForm, .settings,
                 .machineStatus, .machineSettings, .quota, .usageView,
                 .devices, .clientDetail, .directDiagnostics,
                 .session, .homeSessionMenu, .sessionDraft, .scheduleStrip:
                return true
            }
        }
    }

    @ObservationIgnored private var appliedRenderSeq: [RenderSlot: UInt64] = [:]
    @ObservationIgnored private var accountRenderFloorSeq: UInt64 = 0

    /// Rejects stale snapshots that resumed after a newer CoreHost render or account reset already published.
    func acceptRender(_ slot: RenderSlot, seq: UInt64) -> Bool {
        if slot.isAccountScoped && seq < accountRenderFloorSeq {
            return false
        }
        if let prev = appliedRenderSeq[slot], seq < prev {
            return false
        }
        appliedRenderSeq[slot] = seq
        return true
    }

    func resetAccountViews(floorSeq: UInt64 = 0) {
        if floorSeq > accountRenderFloorSeq {
            accountRenderFloorSeq = floorSeq
        }
        if floorSeq > 0 {
            appliedRenderSeq = appliedRenderSeq.filter { slot, seq in
                !slot.isAccountScoped || seq >= accountRenderFloorSeq
            }
        }
        home = PBCoreHomeViewModel()
        connection = PBConnectionViewModel()
        addDevice = PBAddDeviceViewModel()
        accountSecurity = PBAccountSecurityViewModel()
        handoff = PBHandoffViewModel()
        projectDetail = PBCoreProjectDetailView()
        manageProjects = PBCoreManageProjectsView()
        dirPickers.removeAll()
        newSession = PBCoreNewSessionViewModel()
        sessions.removeAll()
        homeSessionMenus.removeAll()
        sessionDrafts.removeAll()
        schedules = PBSchedulesViewModel()
        scheduleDetail = PBScheduleDetailViewModel()
        scheduleForm = PBScheduleFormViewModel()
        scheduleStrips.removeAll()
        settings = PBSettingsViewModel()
        machineStatus = PBMachineStatusViewModel()
        machineSettings = PBMachineSettingsViewModel()
        usageView = PBCoreUsageViewModel()
        quota = PBQuotaViewModel()
        devices = PBDevicesViewModel()
        clientDetail = PBClientDetailViewModel()
        directDiagnostics = PBDirectDiagnosticsViewModel()
        pendingComposerRestores.removeAll()
        pendingCleanup = nil
    }

    func consumeComposerRestores(_ ids: Set<UUID>) {
        guard !ids.isEmpty else { return }
        pendingComposerRestores.removeAll { ids.contains($0.id) }
    }

    func consumeCleanup(_ id: UUID) {
        if pendingCleanup?.id == id {
            pendingCleanup = nil
        }
    }
}

private let monotonicOrigin = ContinuousClock.now
func hostMonoMs() -> Int64 {
    let parts = monotonicOrigin.duration(to: .now).components
    return parts.seconds * 1000 + parts.attoseconds / 1_000_000_000_000_000
}

/// Owns `CoreClient`, feeds system/UI/transport events into Core, and executes every
/// `Effect` emitted by Core across the transport, media, storage, and security subdomains.
struct CoreHostDemoOptions: Sendable {
    #if DEBUG
    var directories: DirectorySource? = nil
    var models: [String: PBListModelsResponse] = [:]
    var mode: Bool = false
    #endif
    static let none = CoreHostDemoOptions()
}

actor CoreHost {
    struct TimerKey: Hashable {
        let kind: PBCoreTimerKind
        let key: String
    }

    struct ScheduledTimer {
        let id: UInt64
        let task: Task<Void, Never>
    }

    final class WeakHost: @unchecked Sendable {
        weak var host: CoreHost?
    }

    struct SessionWatchEntry {
        let token: UUID
        let sessionID: String
        var window: PBSessionWindowRequest
    }

    let client: CoreClient
    var executor: (any CoreHostExecutor)?
    let accountBox: OSAllocatedUnfairLock<Account>
    nonisolated let sharedSecurityExecutor: SecurityExecutor?
    var securityCallbacks = SecurityHostCallbacks()
    let closedFlag: OSAllocatedUnfairLock<Bool>
    let lifecycleChain = SerialChain()
    nonisolated let securityCallbackChain = SerialChain()
    let accountGenLock = OSAllocatedUnfairLock<UInt64>(initialState: 0)
    let onboardingEditSeqLock = OSAllocatedUnfairLock<UInt64>(initialState: 0)
    let screens: CoreScreens
    var defaults: ScopeDefaults
    var scopeHmacKey: Data
    var sharedFileStore: SharedFileStore
    let sharedFileQueue: SharedFileStorageQueue
    var sharedFileHandlers: SharedFileHandlers?
    var pendingStore: PendingScope
    let draftStorageQueue: DraftStorageQueue
    let connQualityFiles: ConnectionQualityFiles
    var attachmentHandlers: AttachmentHandlers?
    var attachmentConfigured = false
    var lastDraftClearError: (any Error)?
    let clock: @Sendable () -> Int64
    let monoClock: @Sendable () -> Int64
    let sleep: Sleeper
    #if DEBUG
    var demoDirectories: DirectorySource?
    var demoModels: [String: PBListModelsResponse]
    var demoWorld = DemoWorld()
    var demoEvents: [String: [PBEvent]] = [:]
    var demoSchedules: [String: Data] = [:]
    var demoScheduleSeen: [String: [PBScheduleSeenToken]] = [:]
    var demoSeeded = false
    var demoMode: Bool
    var demoRelayRpcTasks: [UInt64: Task<Void, Never>] = [:]
    #else
    let demoMode = false
    #endif
    var onNavigate: @MainActor @Sendable (PBCoreNavigateEffect) -> Void
    var onScheduleNavigate: @MainActor @Sendable (PBScheduleNavigateEffect) -> Void
    var onSessionRemoved: (@Sendable (String) async -> Void)?
    var lastHomeMenuSessionIDs: Set<String> = []

    var closed = false
    var started = false
    var foregrounded = false

    var activeProjectKey = ""
    var activeNewSessionProjectKey = ""
    var activeManageMachineID = ""
    var manageSubscribers = 0
    var activeMachineStatusID = ""
    var liveMachineWatchers: [(token: UUID, machineID: String)] = []
    var activeMachineSettingsID = ""
    var activeQuotaMachineID = ""
    var activeQuotaFilterAgent: PBAgent = .unspecified
    var activeClientDetailID = ""
    var usageMachineID = ""
    var usageFocusAgent: PBAgent = .unspecified
    var usageFocusModel = ""
    var usageHydratedMachines: Set<String> = []
    let calendarMonthHistory: Int
    let calendarDayHistory: Int
    var sessionWatches: [UUID: SessionWatchEntry] = [:]
    var sessionWatchOrder: [UUID] = []
    var activeScheduleDetail: (machineID: String, taskID: String)?
    var scheduleStripWatches: [UUID: String] = [:]
    var activeDirPickers: [UUID: String] = [:]
    var activeDirectDiagnosticsID = ""
    var activeSubscreens: Set<PBCoreScreenTarget> = []
    var accountDeletionOpen = false
    var pendingRenderTargets: Set<PBCoreScreenTarget> = []
    var renderInFlight = false
    var renderWaiters: [CheckedContinuation<Void, Never>] = []
    var hooksInstalled = false
    private let approvalLayoutSeqLock = OSAllocatedUnfairLock<UInt64>(initialState: 0)

    nonisolated func nextApprovalLayoutSeq() -> UInt64 {
        approvalLayoutSeqLock.withLock { seq in
            seq &+= 1
            return seq
        }
    }
    var retryNowWaiters: [String: [CheckedContinuation<Bool, Never>]] = [:]
    var terminalReopenListeners: [String: (token: UUID, handler: @MainActor @Sendable () -> Void)] = [:]
    var terminalHistoryRequestListeners: [String: (token: UUID, handler: @MainActor @Sendable (PBCoreTerminalHistorySendRequestEffect) -> Void)] = [:]
    var terminalHistoryUpdatedListeners: [String: (token: UUID, handler: @MainActor @Sendable (PBCoreTerminalHistoryUpdatedEffect) -> Void)] = [:]
    var onPersistClientPrefs: (@MainActor @Sendable (PBPersistClientPrefsEffect) -> Void)?
    #if DEBUG
    var demoCommandResponder: (@Sendable (PBCoreDispatchCommandEffect, PBCommand) -> DemoCommandAction?)?
    var demoDaemonSettings: PBDaemonSettings?
    var demoMachineStatusCalls = 0
    private var debugEventObserver: (@Sendable (PBCoreEvent) -> Void)?
    private var navigateSuspendHookForTesting: (@Sendable () async -> Void)?
    #endif

    var randomIdPool: [String] = []
    var unitFloatPool: [Double] = []
    var timers: [TimerKey: ScheduledTimer] = [:]
    var machinePollTimers: [String: ScheduledTimer] = [:]
    var ioTasks: [UUID: Task<Void, Never>] = [:]
    nonisolated let cacheChain = SerialChain()
    var accountGeneration: UInt64 = 0
    var clockTask: Task<Void, Never>?
    var renderSeq: UInt64 = 0

    func nextRenderSeq() -> UInt64 {
        renderSeq &+= 1
        return renderSeq
    }

    nonisolated var account: Account { accountBox.withLock { $0 } }

    #if DEBUG
    init(
        client: CoreClient,
        executor: (any CoreHostExecutor)?,
        sharedSecurityExecutor: SecurityExecutor? = nil,
        closedFlag: OSAllocatedUnfairLock<Bool> = OSAllocatedUnfairLock<Bool>(initialState: false),
        securityCallbacks: SecurityHostCallbacks = SecurityHostCallbacks(),
        screens: CoreScreens,
        defaults: ScopeDefaults = ScopeDefaults(),
        scopeHmacKey: Data = Data(),
        sharedFileStore: SharedFileStore = SharedFileStore(root: SharedFileCenter.defaultRoot),
        sharedFileQueue: SharedFileStorageQueue = .shared,
        pendingStore: PendingScope = PendingStore.ephemeral().scoped(),
        draftStorageQueue: DraftStorageQueue = .shared,
        connQualityFiles: ConnectionQualityFiles = ConnectionQualityFiles(),
        clock: @escaping @Sendable () -> Int64 = { Int64(Date().timeIntervalSince1970 * 1000) },
        monoClock: @escaping @Sendable () -> Int64 = hostMonoMs,
        sleep: @escaping Sleeper = realSleep,
        demoDirectories: DirectorySource? = nil,
        demoModels: [String: PBListModelsResponse] = [:],
        demoMode: Bool = false,
        onNavigate: @escaping @MainActor @Sendable (PBCoreNavigateEffect) -> Void = { _ in },
        onScheduleNavigate: @escaping @MainActor @Sendable (PBScheduleNavigateEffect) -> Void = { _ in }
    ) {
        self.init(
            client: client,
            executor: executor,
            sharedSecurityExecutor: sharedSecurityExecutor,
            closedFlag: closedFlag,
            securityCallbacks: securityCallbacks,
            screens: screens,
            defaults: defaults,
            scopeHmacKey: scopeHmacKey,
            sharedFileStore: sharedFileStore,
            sharedFileQueue: sharedFileQueue,
            pendingStore: pendingStore,
            draftStorageQueue: draftStorageQueue,
            connQualityFiles: connQualityFiles,
            clock: clock,
            monoClock: monoClock,
            sleep: sleep,
            demo: CoreHostDemoOptions(directories: demoDirectories, models: demoModels, mode: demoMode),
            onNavigate: onNavigate,
            onScheduleNavigate: onScheduleNavigate
        )
    }
    #else
    init(
        client: CoreClient,
        executor: (any CoreHostExecutor)?,
        sharedSecurityExecutor: SecurityExecutor? = nil,
        closedFlag: OSAllocatedUnfairLock<Bool> = OSAllocatedUnfairLock<Bool>(initialState: false),
        securityCallbacks: SecurityHostCallbacks = SecurityHostCallbacks(),
        screens: CoreScreens,
        defaults: ScopeDefaults = ScopeDefaults(),
        scopeHmacKey: Data = Data(),
        sharedFileStore: SharedFileStore = SharedFileStore(root: SharedFileCenter.defaultRoot),
        sharedFileQueue: SharedFileStorageQueue = .shared,
        pendingStore: PendingScope = PendingStore.ephemeral().scoped(),
        draftStorageQueue: DraftStorageQueue = .shared,
        connQualityFiles: ConnectionQualityFiles = ConnectionQualityFiles(),
        clock: @escaping @Sendable () -> Int64 = { Int64(Date().timeIntervalSince1970 * 1000) },
        monoClock: @escaping @Sendable () -> Int64 = hostMonoMs,
        sleep: @escaping Sleeper = realSleep,
        onNavigate: @escaping @MainActor @Sendable (PBCoreNavigateEffect) -> Void = { _ in },
        onScheduleNavigate: @escaping @MainActor @Sendable (PBScheduleNavigateEffect) -> Void = { _ in }
    ) {
        self.init(
            client: client,
            executor: executor,
            sharedSecurityExecutor: sharedSecurityExecutor,
            closedFlag: closedFlag,
            securityCallbacks: securityCallbacks,
            screens: screens,
            defaults: defaults,
            scopeHmacKey: scopeHmacKey,
            sharedFileStore: sharedFileStore,
            sharedFileQueue: sharedFileQueue,
            pendingStore: pendingStore,
            draftStorageQueue: draftStorageQueue,
            connQualityFiles: connQualityFiles,
            clock: clock,
            monoClock: monoClock,
            sleep: sleep,
            demo: .none,
            onNavigate: onNavigate,
            onScheduleNavigate: onScheduleNavigate
        )
    }
    #endif

    init(
        client: CoreClient,
        executor: (any CoreHostExecutor)?,
        sharedSecurityExecutor: SecurityExecutor? = nil,
        closedFlag: OSAllocatedUnfairLock<Bool> = OSAllocatedUnfairLock<Bool>(initialState: false),
        securityCallbacks: SecurityHostCallbacks = SecurityHostCallbacks(),
        screens: CoreScreens,
        defaults: ScopeDefaults = ScopeDefaults(),
        scopeHmacKey: Data = Data(),
        sharedFileStore: SharedFileStore = SharedFileStore(root: SharedFileCenter.defaultRoot),
        sharedFileQueue: SharedFileStorageQueue = .shared,
        pendingStore: PendingScope = PendingStore.ephemeral().scoped(),
        draftStorageQueue: DraftStorageQueue = .shared,
        connQualityFiles: ConnectionQualityFiles = ConnectionQualityFiles(),
        clock: @escaping @Sendable () -> Int64 = { Int64(Date().timeIntervalSince1970 * 1000) },
        monoClock: @escaping @Sendable () -> Int64 = hostMonoMs,
        sleep: @escaping Sleeper = realSleep,
        demo: CoreHostDemoOptions,
        onNavigate: @escaping @MainActor @Sendable (PBCoreNavigateEffect) -> Void = { _ in },
        onScheduleNavigate: @escaping @MainActor @Sendable (PBScheduleNavigateEffect) -> Void = { _ in }
    ) {
        self.client = client
        let shellReqs = (try? client.view(PBCoreScreen.with { $0.appRoot = PBAppRootScreenRequest() }).appRoot)?.shellRequirements
        self.calendarMonthHistory = Int(shellReqs?.calendarMonthHistory ?? 0)
        self.calendarDayHistory = Int(shellReqs?.calendarDayHistory ?? 0)
        self.executor = executor
        self.accountBox = OSAllocatedUnfairLock(initialState: executor?.account ?? Account(server: "", deviceId: "", accountId: ""))
        self.sharedSecurityExecutor = sharedSecurityExecutor
        self.closedFlag = closedFlag
        self.securityCallbacks = securityCallbacks
        self.screens = screens
        self.defaults = defaults
        self.scopeHmacKey = scopeHmacKey
        self.sharedFileStore = sharedFileStore
        self.sharedFileQueue = sharedFileQueue
        self.pendingStore = pendingStore
        self.draftStorageQueue = draftStorageQueue
        self.connQualityFiles = connQualityFiles
        self.clock = clock
        self.monoClock = monoClock
        self.sleep = sleep
        #if DEBUG
        self.demoDirectories = demo.directories
        self.demoModels = demo.models
        self.demoMode = demo.mode
        #endif
        self.onNavigate = onNavigate
        self.onScheduleNavigate = onScheduleNavigate
        self.randomIdPool = (0..<16).map { _ in newRequestId() }
        self.unitFloatPool = (0..<16).map { _ in Double.random(in: 0..<1) }
    }

    @discardableResult
    private func bumpAccountGeneration() -> UInt64 {
        accountGeneration &+= 1
        let next = accountGeneration
        accountGenLock.withLock { $0 = next }
        return next
    }

    func attachAccount(
        executor: any CoreHostExecutor,
        account: Account,
        defaults: ScopeDefaults,
        pendingStore: PendingScope,
        sharedFileStore: SharedFileStore
    ) async {
        guard !closed else { return }
        bumpAccountGeneration()
        self.executor = executor
        self.accountBox.withLock { $0 = account }
        self.defaults = defaults
        self.scopeHmacKey = RACore.scopeHmacKey(localKey: account.localKey)
        self.pendingStore = pendingStore
        self.sharedFileStore = sharedFileStore
        self.attachmentConfigured = false
        self.hooksInstalled = false
        self.usageHydratedMachines.removeAll()
        await wireExecutorHooks()
    }

    func detachAccount() async {
        started = false
        hooksInstalled = false
        attachmentConfigured = false
        accountDeletionOpen = false
        bumpAccountGeneration()
        let leavingExecutor = executor
        executor = nil
        accountBox.withLock { $0 = Account(server: "", deviceId: "", accountId: "") }
        cancelAllMachinePollTimers()
        #if DEBUG
        cancelAllDemoRelayRpcTasks()
        #endif
        sharedFileHandlers = nil
        attachmentHandlers = nil
        onSessionRemoved = nil
        onPersistClientPrefs = nil
        onNavigate = { _ in }
        onScheduleNavigate = { _ in }
        usageHydratedMachines.removeAll()
        sessionWatches.removeAll()
        sessionWatchOrder.removeAll()
        scheduleStripWatches.removeAll()
        activeDirPickers.removeAll()
        activeProjectKey = ""
        activeNewSessionProjectKey = ""
        activeManageMachineID = ""
        manageSubscribers = 0
        activeMachineStatusID = ""
        liveMachineWatchers.removeAll()
        activeMachineSettingsID = ""
        activeQuotaMachineID = ""
        activeClientDetailID = ""
        usageMachineID = ""
        activeScheduleDetail = nil
        activeDirectDiagnosticsID = ""
        activeSubscreens.removeAll()
        pendingRenderTargets.removeAll()
        terminalReopenListeners.removeAll()
        terminalHistoryRequestListeners.removeAll()
        terminalHistoryUpdatedListeners.removeAll()
        let pendingRetry = retryNowWaiters
        retryNowWaiters.removeAll()
        for list in pendingRetry.values {
            for continuation in list { continuation.resume(returning: false) }
        }
        await cacheChain.cancelPendingAndDrain()
        if let old = leavingExecutor {
            old.detachDirectStreams()
            await old.close()
        }
        let floorSeq = nextRenderSeq()
        await MainActor.run { [screens, floorSeq] in
            screens.resetAccountViews(floorSeq: floorSeq)
        }
    }

    func wireExecutorHooks() async {
        guard !hooksInstalled, let executor else { return }
        hooksInstalled = true
        await executor.installCoreHooks(Remote.CoreHooks(
            onRefreshDevices: { [weak self] in
                await self?.dispatch { $0.transport.refreshDevices = PBRefreshDevicesAction() }
            },
            onCoreEvent: { [weak self] ev in
                await self?.dispatch(ev)
            }
        ))
    }

    // MARK: - Lifecycle

    @discardableResult
    nonisolated func enqueueLifecycle(_ op: @escaping @Sendable (CoreHost) async -> Void) -> Task<Void, Never> {
        guard !closedFlag.withLock({ $0 }) else { return Task {} }
        return lifecycleChain.run { [weak self] in
            guard let self, !self.closedFlag.withLock({ $0 }) else { return }
            await op(self)
        }
    }

    #if DEBUG
    nonisolated func lifecycleIdleForTesting() async {
        await lifecycleChain.drain()
    }

    nonisolated func securityCallbacksIdleForTesting() async {
        await securityCallbackChain.drain()
    }
    #endif

    nonisolated func start() { enqueueLifecycle { await $0.startAsync() } }
    nonisolated func stop() { enqueueLifecycle { await $0.stopAsync() } }

    nonisolated func setNetwork(_ available: Bool) {
        enqueueLifecycle { await $0.handleNetworkChange(signature: "", available: available) }
    }

    nonisolated func networkChanged(_ signature: String, available: Bool) {
        enqueueLifecycle { await $0.handleNetworkChange(signature: signature, available: available) }
    }

    nonisolated func reconnectNow() { enqueueLifecycle { await $0.reconnectNowAsync() } }
    nonisolated func retryLogin() { enqueueLifecycle { await $0.retryLoginAsync() } }

    nonisolated func close() {
        closedFlag.withLock { $0 = true }
        lifecycleChain.cancelPending()
        securityCallbackChain.cancelPending()
        Task { await self.closeAsync() }
    }

    func setNavigateHandler(_ handler: @escaping @MainActor @Sendable (PBCoreNavigateEffect) -> Void) {
        onNavigate = handler
    }

    func setScheduleNavigateHandler(_ handler: @escaping @MainActor @Sendable (PBScheduleNavigateEffect) -> Void) {
        onScheduleNavigate = handler
    }

    func setSessionRemovedHandler(_ handler: @escaping @Sendable (String) async -> Void) {
        onSessionRemoved = handler
    }

    func startAsync() async {
        guard !closed, executor != nil || demoMode else { return }
        await wireExecutorHooks()
        started = true
        foregrounded = true
        startClockTicker()
        replenishEntropy(minIds: 16, minFloats: 16)
        let initIds = randomIdPool
        let initFloats = unitFloatPool
        randomIdPool.removeAll(keepingCapacity: true)
        unitFloatPool.removeAll(keepingCapacity: true)
        await dispatch {
            $0.lifecycle.entropyProvided = .with {
                $0.randomIds = initIds
                $0.unitFloats = initFloats
                $0.randomBytes = Self.randomBytes(4096)
            }
        }
        if !demoMode, let executor {
            let acct = executor.account
            let supported = executor.directSupported
            let serverHost = executor.directServerHost
            let configuredStun = executor.directConfiguredStun
            await dispatch {
                $0.transport.transportConfig = .with {
                    $0.supported = supported
                    $0.account = acct.accountId
                    $0.protocolVersion = UInt32(peerProtocolVersion)
                    $0.serverHost = serverHost
                    $0.configuredStun = configuredStun
                    $0.platformAgent = "ios"
                }
            }
            let prefs = executor.loadDirectPreferences()
            if !prefs.isEmpty {
                await dispatch {
                    $0.transport.directPreferencesLoaded = .with {
                        $0.entries = prefs.map { key, value in
                            PBCoreDirectPreferenceEntry.with { $0.machineID = key; $0.enabled = value }
                        }
                    }
                }
            }
        }
        let savedScope = defaults.homeScopeToken()
        await dispatch { [scopeHmacKey] ev in
            ev.lifecycle.syncLifecycle = .with {
                $0.kind = .start
                $0.homeScopeToken = savedScope
                $0.scopeHmacKey = scopeHmacKey
            }
        }
        if !demoMode {
            await configureAttachments(persistDrafts: true, persistOutbox: true, scanStorage: true)
            await dispatch {
                $0.media.sharedFileConfig = .with {
                    $0.localCacheMaxBytes = 0
                    $0.storageFullKind = .phoneStorageFull
                    $0.scanLocal = true
                }
            }
        }
        await setUILocale(MessageLocale.current)
        await dispatchClockUpdated()
    }

    func setUILocale(_ uiLocale: String) async {
        guard !closed else { return }
        await dispatch { $0.lifecycle.localeChanged = .with { $0.uiLocale = uiLocale } }
    }

    func stopAsync() async {
        guard !closed else { return }
        started = false
        foregrounded = false
        clockTask?.cancel()
        clockTask = nil
        cancelAllTimers()
        cancelAllMachinePollTimers()
        #if DEBUG
        cancelAllDemoRelayRpcTasks()
        #endif
        cancelIOTasks()
        executor?.detachDirectStreams()
        await dispatch { $0.security.securityForeground = .with { $0.foreground = false } }
        if executor != nil || demoMode {
            await dispatch { $0.lifecycle.syncLifecycle.kind = .stop }
        }
    }

    func setForeground(_ foreground: Bool) async {
        guard !closed else { return }
        foregrounded = foreground
        if foreground {
            await dispatchClockUpdated()
        }
        await dispatch { $0.security.securityForeground = .with { $0.foreground = foreground } }
        if started && (executor != nil || demoMode) {
            await dispatch { $0.lifecycle.syncLifecycle.kind = foreground ? .foreground : .background }
        }
    }

    func reconnectNowAsync() async {
        guard !closed, started else { return }
        await dispatch { $0.lifecycle.syncLifecycle.kind = .reconnectNow }
    }

    func retryLoginAsync() async {
        guard !closed, started else { return }
        await dispatch { $0.lifecycle.syncLifecycle.kind = .retryLogin }
    }

    func handleNetworkChange(signature: String, available: Bool) async {
        guard !closed else { return }
        await dispatch {
            $0.lifecycle.networkChanged = .with { $0.available = available; $0.signature = signature }
        }
    }

    func closeAsync() async {
        guard !closed else { return }
        closed = true
        closedFlag.withLock { $0 = true }
        securityCallbackChain.cancelPending()
        started = false
        bumpAccountGeneration()
        let leavingExecutor = executor
        executor = nil
        clockTask?.cancel()
        clockTask = nil
        cancelAllTimers()
        cancelAllMachinePollTimers()
        #if DEBUG
        cancelAllDemoRelayRpcTasks()
        #endif
        cancelIOTasks()
        sharedFileHandlers = nil
        attachmentHandlers = nil
        onSessionRemoved = nil
        onPersistClientPrefs = nil
        onNavigate = { _ in }
        onScheduleNavigate = { _ in }
        let pendingRetry = retryNowWaiters
        retryNowWaiters.removeAll()
        for list in pendingRetry.values {
            for continuation in list {
                continuation.resume(returning: false)
            }
        }
        pendingRenderTargets.removeAll()
        let pendingRenders = renderWaiters
        renderWaiters.removeAll()
        for continuation in pendingRenders {
            continuation.resume()
        }
        terminalReopenListeners.removeAll()
        terminalHistoryRequestListeners.removeAll()
        terminalHistoryUpdatedListeners.removeAll()
        await cacheChain.cancelPendingAndDrain()
        leavingExecutor?.detachDirectStreams()
        await leavingExecutor?.close()
        sharedSecurityExecutor?.close()
        client.close()
    }

    // MARK: - Dispatch & Top-Level Effect Router

    func dispatch(_ build: (inout PBCoreEvent) -> Void) async {
        var ev = PBCoreEvent()
        build(&ev)
        await dispatch(ev)
    }

    private func dispatchDeferredRender(_ build: (inout PBCoreEvent) -> Void) async {
        var ev = PBCoreEvent()
        build(&ev)
        await dispatch(ev, flushRenders: false)
    }

    #if DEBUG
    func setDebugEventObserver(_ observer: (@Sendable (PBCoreEvent) -> Void)?) {
        debugEventObserver = observer
    }

    func setNavigateSuspendHookForTesting(_ hook: (@Sendable () async -> Void)?) {
        navigateSuspendHookForTesting = hook
    }

    func processEffectBatchForTesting(_ effects: [PBCoreEffect]) async {
        guard !closed else { return }
        enqueueSharedFileStorageEffects(effects)
        enqueueDraftStorageEffects(effects)
        await handleEffects(effects)
    }
    #endif

    func dispatch(_ event: PBCoreEvent) async {
        await dispatch(event, flushRenders: true)
    }

    func dispatchCoreEnvelope(_ event: PBCoreEvent) throws -> PBCoreEffectBatch {
        var envelope = event
        envelope.nowMs = clock()
        envelope.monoMs = monoClock()
        if envelope.randomIds.isEmpty && !randomIdPool.isEmpty {
            envelope.randomIds = randomIdPool
            randomIdPool.removeAll(keepingCapacity: true)
        }
        if envelope.unitFloats.isEmpty && !unitFloatPool.isEmpty {
            envelope.unitFloats = unitFloatPool
            unitFloatPool.removeAll(keepingCapacity: true)
        }
        replenishEntropy(minIds: 8, minFloats: 8)
        return try client.dispatch(envelope)
    }

    private func dispatch(_ event: PBCoreEvent, flushRenders: Bool) async {
        guard !closed else { return }
        let isScheduleFormClose: Bool = if case .schedules(let sched)? = event.domain, case .scheduleFormClose? = sched.event {
            true
        } else {
            false
        }
        #if DEBUG
        debugEventObserver?(event)
        #endif
        do {
            let batch = try dispatchCoreEnvelope(event)
            enqueueSharedFileStorageEffects(batch.effects)
            enqueueDraftStorageEffects(batch.effects)
            await handleEffects(batch.effects, flushRenders: flushRenders)
        } catch {
            // Core rejects malformed events; keep host loop alive.
        }
        if isScheduleFormClose {
            activeSubscreens.remove(.scheduleForm)
        }
    }

    func handleEffects(_ effects: [PBCoreEffect], flushRenders: Bool = true) async {
        var restoredComposers: [PBSessionRestoreComposerEffect] = []
        var completedSharedFiles: [PBSharedFileCompletedEffect] = []
        var demoReplies: [PBCoreEvent] = []
        for eff in effects {
            guard !closed else { return }
            switch eff.domain {
            case .lifecycle(let lifecycle):
                switch lifecycle.effect {
                case .render(let r):
                    pendingRenderTargets.formUnion(r.screens)

                case .scheduleTimer(let t):
                    guard !demoMode || Self.isDemoAllowedTimer(t.kind) else { continue }
                    scheduleTimer(timerId: t.timerID, kind: t.kind, key: t.key, delayMs: t.delayMs)

                case .cancelTimer(let t):
                    guard !demoMode || Self.isDemoAllowedTimer(t.kind) else { continue }
                    cancelTimer(timerId: t.timerID, kind: t.kind, key: t.key)

                case .navigate(let n):
                    let handler = onNavigate
                    await MainActor.run { handler(n) }
                    #if DEBUG
                    if let hook = navigateSuspendHookForTesting {
                        await hook()
                    }
                    #endif

                case .requestEntropy(let req):
                    replenishEntropy(minIds: max(Int(req.minIds), 8), minFloats: max(Int(req.minFloats), 8))
                    let ids = randomIdPool
                    let floats = unitFloatPool
                    randomIdPool.removeAll(keepingCapacity: true)
                    unitFloatPool.removeAll(keepingCapacity: true)
                    let randomBytes = req.minRandomBytes > 0 ? Self.randomBytes(max(Int(req.minRandomBytes), 4096)) : Data()
                    await dispatchDeferredRender {
                        $0.lifecycle.entropyProvided = .with {
                            $0.randomIds = ids
                            $0.unitFloats = floats
                            if !randomBytes.isEmpty { $0.randomBytes = randomBytes }
                        }
                    }

                case nil:
                    break
                }

            case .storage(let storage):
                _ = await handleStorageEffect(storage, demoReplies: &demoReplies)

            case .media(let media):
                _ = handleMediaEffect(media, restoredComposers: &restoredComposers, completedSharedFiles: &completedSharedFiles)

            case .transport:
                _ = await handleTransportEffect(eff)

            case .security:
                _ = await handleSecurityEffect(eff)

            case nil:
                break
            }
        }
        if !restoredComposers.isEmpty {
            await MainActor.run { [screens, restoredComposers] in
                for r in restoredComposers {
                    screens.pendingComposerRestores.append(CoreScreens.RestoredComposer(effect: r))
                }
            }
        }
        for reply in demoReplies {
            guard !closed else { return }
            await dispatch(reply, flushRenders: false)
        }
        if flushRenders && !pendingRenderTargets.isEmpty {
            await flushPendingRenders()
        }
        if !completedSharedFiles.isEmpty, let onCompleted = self.sharedFileHandlers?.onCompleted {
            await MainActor.run {
                for eff in completedSharedFiles {
                    onCompleted(eff)
                }
            }
        }
    }

    private func flushPendingRenders() async {
        guard !closed else { return }
        if renderInFlight {
            await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
                renderWaiters.append(continuation)
            }
            return
        }
        renderInFlight = true
        defer {
            renderInFlight = false
            let waiters = renderWaiters
            renderWaiters.removeAll(keepingCapacity: true)
            for continuation in waiters {
                continuation.resume()
            }
        }
        while !pendingRenderTargets.isEmpty && !closed {
            let batch = pendingRenderTargets
            pendingRenderTargets.removeAll(keepingCapacity: true)
            await renderTargets(batch, fromRender: true)
        }
    }

    private func shouldRenderLazy(_ target: PBCoreScreenTarget, active: Bool, fromRender: Bool) -> Bool {
        !(fromRender && !active)
    }

    private static func isDemoAllowedTimer(_ kind: PBCoreTimerKind) -> Bool {
        switch kind {
        case .sharedFileReconnect,
             .attachmentUploadPoll,
             .attachmentUploadReconnect,
             .draftExpiry,
             .terminalHistoryTimeout,
             .uiTransient:
            return true
        default:
            return false
        }
    }

    // MARK: - Render & Screen View Fetching

    func renderTargets(_ targets: Set<PBCoreScreenTarget>, fromRender: Bool = false) async {
        guard !closed else { return }
        let gen = accountGeneration
        var homeVM: PBCoreHomeViewModel?
        var projectVM: PBCoreProjectViewModel?
        var newSessionVM: PBCoreNewSessionViewModel?
        var connectionVM: PBConnectionViewModel?
        var appRootVM: PBAppRootViewModel?
        var onboardingVM: PBOnboardingViewModel?
        var addDeviceVM: PBAddDeviceViewModel?
        var accountSecurityVM: PBAccountSecurityViewModel?
        var handoffVM: PBHandoffViewModel?
        var exitConfirmVM: PBExitConfirmView?
        var schedulesVM: PBSchedulesViewModel?
        var scheduleDetailVM: PBScheduleDetailViewModel?
        var scheduleFormVM: PBScheduleFormViewModel?
        var settingsVM: PBSettingsViewModel?
        var machineStatusVM: PBMachineStatusViewModel?
        var machineSettingsVM: PBMachineSettingsViewModel?
        var quotaVM: PBQuotaViewModel?
        var usageVM: PBCoreUsageViewModel?
        var devicesVM: PBDevicesViewModel?
        var clientDetailVM: PBClientDetailViewModel?
        var directDiagnosticsVM: PBDirectDiagnosticsViewModel?
        var dirPickerVMs: [String: PBCoreDirPickerView] = [:]
        var sessionVMs: [String: PBSessionViewModel] = [:]
        var homeMenuVMs: [String: PBSessionViewModel]? = nil
        var sessionDraftVMs: [String: PBAttachmentDraftView] = [:]
        var scheduleStripVMs: [String: PBScheduleSessionStripViewModel] = [:]

        if targets.contains(.home) {
            homeVM = try? client.view(PBCoreScreen.with { $0.home = PBCoreHomeScreenRequest() }).home
            if let homeVM {
                var ids = Set(homeVM.tiles.map(\.sessionID))
                ids.formUnion(homeVM.attention.map(\.sessionID))
                ids.formUnion(homeVM.running.map(\.sessionID))
                lastHomeMenuSessionIDs = ids.filter { !$0.isEmpty }
            }
        }
        if (targets.contains(.home) || targets.contains(.session) || targets.contains(.connection)), !lastHomeMenuSessionIDs.isEmpty {
            var menus: [String: PBSessionViewModel] = [:]
            for sid in lastHomeMenuSessionIDs {
                if let vm = try? client.view(PBCoreScreen.with {
                    $0.session = .with { $0.sessionID = sid }
                }).session, !vm.sessionID.isEmpty {
                    menus[sid] = vm
                }
            }
            homeMenuVMs = menus
        }
        if targets.contains(.project) {
            let key = activeProjectKey
            let manage = manageSubscribers > 0
            if !key.isEmpty || manage {
                projectVM = try? client.view(PBCoreScreen.with {
                    $0.project = .with {
                        $0.projectKey = key; $0.manage = manage; $0.machineID = activeManageMachineID
                    }
                }).project
            }
            for pickerKey in Set(activeDirPickers.values) {
                if let vm = try? client.view(PBCoreScreen.with {
                    $0.project = .with {
                        $0.manage = true; $0.machineID = activeManageMachineID; $0.pickerKey = pickerKey
                    }
                }).project, vm.hasManage {
                    dirPickerVMs[pickerKey] = vm.manage.dirPicker
                }
            }
        }
        if targets.contains(.newSession) || (targets.contains(.attachmentDraft) && !activeNewSessionProjectKey.isEmpty) {
            if shouldRenderLazy(.newSession, active: !activeNewSessionProjectKey.isEmpty, fromRender: fromRender) {
                newSessionVM = try? client.view(PBCoreScreen.with {
                    $0.newSession = .with { $0.projectKey = activeNewSessionProjectKey }
                }).newSession
            }
        }
        if targets.contains(.schedules) {
            schedulesVM = try? client.view(PBCoreScreen.with { $0.schedules = PBSchedulesScreenRequest() }).schedules
        }
        if targets.contains(.scheduleDetail), let active = activeScheduleDetail {
            scheduleDetailVM = try? client.view(PBCoreScreen.with {
                $0.scheduleDetail = .with { $0.machineID = active.machineID; $0.taskID = active.taskID }
            }).scheduleDetail
        }
        if targets.contains(.scheduleForm) {
            if shouldRenderLazy(.scheduleForm, active: activeSubscreens.contains(.scheduleForm), fromRender: fromRender) {
                scheduleFormVM = try? client.view(PBCoreScreen.with {
                    $0.scheduleForm = PBScheduleFormScreenRequest()
                }).scheduleForm
            }
        }
        if targets.contains(.scheduleSessionStrip) {
            for sid in Set(scheduleStripWatches.values) {
                if let vm = try? client.view(PBCoreScreen.with {
                    $0.scheduleSessionStrip = .with { $0.sessionID = sid }
                }).scheduleSessionStrip {
                    scheduleStripVMs[sid] = vm
                }
            }
        }
        if targets.contains(.connection) {
            connectionVM = try? client.view(PBCoreScreen.with { $0.connection = PBConnectionScreenRequest() }).connection
        }
        if targets.contains(.appRoot) {
            appRootVM = try? client.view(PBCoreScreen.with { $0.appRoot = PBAppRootScreenRequest() }).appRoot
        }
        if targets.contains(.onboarding) {
            onboardingVM = try? client.view(PBCoreScreen.with { $0.onboarding = PBOnboardingScreenRequest() }).onboarding
        }
        if targets.contains(.addDevice) {
            if shouldRenderLazy(.addDevice, active: activeSubscreens.contains(.addDevice), fromRender: fromRender) {
                addDeviceVM = try? client.view(PBCoreScreen.with { $0.addDevice = PBAddDeviceScreenRequest() }).addDevice
            }
        }
        if targets.contains(.accountSecurity) {
            if shouldRenderLazy(.accountSecurity, active: activeSubscreens.contains(.accountSecurity) || accountDeletionOpen, fromRender: fromRender) {
                accountSecurityVM = try? client.view(PBCoreScreen.with { $0.accountSecurity = PBAccountSecurityScreenRequest() }).accountSecurity
            }
        }
        if targets.contains(.handoff) {
            if shouldRenderLazy(.handoff, active: activeSubscreens.contains(.handoff), fromRender: fromRender) {
                handoffVM = try? client.view(PBCoreScreen.with { $0.handoff = PBHandoffScreenRequest() }).handoff
            }
        }
        if targets.contains(.exitConfirm) {
            exitConfirmVM = try? client.view(PBCoreScreen.with { $0.exitConfirm = PBExitConfirmScreenRequest() }).exitConfirm
        }
        if targets.contains(.settings) {
            settingsVM = try? client.view(PBCoreScreen.with { $0.settings = PBSettingsScreenRequest() }).settings
        }
        if targets.contains(.devices) {
            if shouldRenderLazy(.devices, active: activeSubscreens.contains(.devices), fromRender: fromRender) {
                devicesVM = try? client.view(PBCoreScreen.with { $0.devices = PBDevicesScreenRequest() }).devices
            }
        }
        if targets.contains(.machineStatus), !activeMachineStatusID.isEmpty {
            machineStatusVM = try? client.view(PBCoreScreen.with {
                $0.machineStatus = .with { $0.machineID = activeMachineStatusID }
            }).machineStatus
        }
        if targets.contains(.machineSettings), !activeMachineSettingsID.isEmpty {
            machineSettingsVM = try? client.view(PBCoreScreen.with {
                $0.machineSettings = .with { $0.machineID = activeMachineSettingsID }
            }).machineSettings
        }
        if targets.contains(.quota), !activeQuotaMachineID.isEmpty {
            quotaVM = try? client.view(PBCoreScreen.with {
                $0.quota = .with { $0.machineID = activeQuotaMachineID; $0.filterAgent = activeQuotaFilterAgent }
            }).quota
        }
        if targets.contains(.usage), !usageMachineID.isEmpty {
            usageVM = try? client.view(PBCoreScreen.with {
                $0.usage = .with {
                    $0.machineID = usageMachineID; $0.focusAgent = usageFocusAgent; $0.focusModel = usageFocusModel
                }
            }).usage
        }
        if targets.contains(.clientDetail), !activeClientDetailID.isEmpty {
            clientDetailVM = try? client.view(PBCoreScreen.with {
                $0.clientDetail = .with { $0.deviceID = activeClientDetailID }
            }).clientDetail
        }
        if targets.contains(.directDiagnostics), !activeDirectDiagnosticsID.isEmpty {
            directDiagnosticsVM = try? client.view(PBCoreScreen.with {
                $0.directDiagnostics = .with { $0.machineID = activeDirectDiagnosticsID }
            }).directDiagnostics
        }
        if targets.contains(.session) {
            let watchedIDs = Set(sessionWatches.values.map(\.sessionID))
            for sid in watchedIDs {
                guard let window = effectiveSessionWindow(for: sid) else { continue }
                if let vm = try? client.view(PBCoreScreen.with {
                    $0.session = .with { $0.sessionID = sid; $0.window = window }
                }).session, !vm.sessionID.isEmpty {
                    sessionVMs[sid] = vm
                    if vm.composer.hasDraft {
                        sessionDraftVMs[sid] = vm.composer.draft
                    }
                }
            }
        }
        if targets.contains(.attachmentDraft), !sessionWatches.isEmpty {
            let watchedIDs = Set(sessionWatches.values.map(\.sessionID))
            for sid in watchedIDs where sessionDraftVMs[sid] == nil {
                if let vm = try? client.view(PBCoreScreen.with {
                    $0.attachmentDraft = .with { $0.scope = .session(sid) }
                }).attachmentDraft, vm.hasDraft {
                    sessionDraftVMs[sid] = vm.draft
                }
            }
        }

        guard !closed, accountGeneration == gen else { return }
        let seq = nextRenderSeq()

        await MainActor.run { [
            screens, seq, gen, accountGenLock, homeVM, connectionVM, appRootVM, onboardingVM, addDeviceVM,
            accountSecurityVM, handoffVM, exitConfirmVM, projectVM, dirPickerVMs, newSessionVM,
            schedulesVM, scheduleDetailVM, scheduleFormVM,
            settingsVM, machineStatusVM, machineSettingsVM, quotaVM, usageVM, devicesVM, clientDetailVM,
            directDiagnosticsVM, sessionVMs, homeMenuVMs, sessionDraftVMs, scheduleStripVMs
        ] in
            if let appRootVM, screens.acceptRender(.appRoot, seq: seq), screens.appRoot != appRootVM { screens.appRoot = appRootVM }
            if let onboardingVM, screens.acceptRender(.onboarding, seq: seq), screens.onboarding != onboardingVM { screens.onboarding = onboardingVM }
            if let exitConfirmVM, screens.acceptRender(.exitConfirm, seq: seq), screens.exitConfirm != exitConfirmVM { screens.exitConfirm = exitConfirmVM }
            guard accountGenLock.withLock({ $0 == gen }) else { return }
            if let homeVM, screens.acceptRender(.home, seq: seq), screens.home != homeVM { screens.home = homeVM }
            if let connectionVM, screens.acceptRender(.connection, seq: seq), screens.connection != connectionVM { screens.connection = connectionVM }
            if let addDeviceVM, screens.acceptRender(.addDevice, seq: seq), screens.addDevice != addDeviceVM { screens.addDevice = addDeviceVM }
            if let accountSecurityVM, screens.acceptRender(.accountSecurity, seq: seq), screens.accountSecurity != accountSecurityVM { screens.accountSecurity = accountSecurityVM }
            if let handoffVM, screens.acceptRender(.handoff, seq: seq), screens.handoff != handoffVM { screens.handoff = handoffVM }
            if let projectVM {
                if projectVM.hasDetail, screens.acceptRender(.projectDetail, seq: seq), screens.projectDetail != projectVM.detail { screens.projectDetail = projectVM.detail }
                if projectVM.hasManage, screens.acceptRender(.manageProjects, seq: seq), screens.manageProjects != projectVM.manage { screens.manageProjects = projectVM.manage }
            }
            for (pk, vm) in dirPickerVMs where screens.acceptRender(.dirPicker(pk), seq: seq) {
                if screens.dirPickers[pk] != vm { screens.dirPickers[pk] = vm }
            }
            if let newSessionVM, screens.acceptRender(.newSession, seq: seq), screens.newSession != newSessionVM { screens.newSession = newSessionVM }
            if let schedulesVM, screens.acceptRender(.schedules, seq: seq), screens.schedules != schedulesVM { screens.schedules = schedulesVM }
            if let scheduleDetailVM, screens.acceptRender(.scheduleDetail, seq: seq), screens.scheduleDetail != scheduleDetailVM { screens.scheduleDetail = scheduleDetailVM }
            if let scheduleFormVM, screens.acceptRender(.scheduleForm, seq: seq), screens.scheduleForm != scheduleFormVM { screens.scheduleForm = scheduleFormVM }
            if let settingsVM, screens.acceptRender(.settings, seq: seq), screens.settings != settingsVM { screens.settings = settingsVM }
            if let machineStatusVM, screens.acceptRender(.machineStatus, seq: seq), screens.machineStatus != machineStatusVM { screens.machineStatus = machineStatusVM }
            if let machineSettingsVM, screens.acceptRender(.machineSettings, seq: seq), screens.machineSettings != machineSettingsVM { screens.machineSettings = machineSettingsVM }
            if let quotaVM, screens.acceptRender(.quota, seq: seq), screens.quota != quotaVM { screens.quota = quotaVM }
            if let usageVM, screens.acceptRender(.usageView, seq: seq), screens.usageView != usageVM { screens.usageView = usageVM }
            if let devicesVM, screens.acceptRender(.devices, seq: seq), screens.devices != devicesVM { screens.devices = devicesVM }
            if let clientDetailVM, screens.acceptRender(.clientDetail, seq: seq), screens.clientDetail != clientDetailVM { screens.clientDetail = clientDetailVM }
            if let directDiagnosticsVM, screens.acceptRender(.directDiagnostics, seq: seq), screens.directDiagnostics != directDiagnosticsVM { screens.directDiagnostics = directDiagnosticsVM }
            for (sid, vm) in sessionVMs where screens.acceptRender(.session(sid), seq: seq) {
                if screens.sessions[sid] != vm { screens.sessions[sid] = vm }
            }
            if let homeMenuVMs, screens.acceptRender(.homeSessionMenu, seq: seq), screens.homeSessionMenus != homeMenuVMs {
                screens.homeSessionMenus = homeMenuVMs
            }
            for (sid, vm) in sessionDraftVMs where screens.acceptRender(.sessionDraft(sid), seq: seq) {
                if screens.sessionDrafts[sid] != vm { screens.sessionDrafts[sid] = vm }
            }
            for (sid, vm) in scheduleStripVMs where screens.acceptRender(.scheduleStrip(sid), seq: seq) {
                if screens.scheduleStrips[sid] != vm { screens.scheduleStrips[sid] = vm }
            }
        }
    }

    func effectiveSessionWindow(for sid: String) -> PBSessionWindowRequest? {
        let entries = sessionWatchOrder.compactMap { sessionWatches[$0] }.filter { $0.sessionID == sid }
        guard !entries.isEmpty else { return nil }
        var merged = PBSessionWindowRequest()
        var maxLimit: Int32 = 0
        var expanded: [String] = []
        var seenExpanded = Set<String>()
        for entry in entries {
            let w = entry.window
            if w.limit > maxLimit { maxLimit = w.limit }
            if w.beforeSeq > 0 { merged.beforeSeq = w.beforeSeq }
            if w.aroundSeq > 0 { merged.aroundSeq = w.aroundSeq }
            if w.revealSeq > 0 { merged.revealSeq = w.revealSeq }
            if !w.revealRunID.isEmpty { merged.revealRunID = w.revealRunID }
            for gid in w.expandedGroupIds where seenExpanded.insert(gid).inserted {
                expanded.append(gid)
            }
        }
        merged.limit = maxLimit
        merged.expandedGroupIds = expanded
        return merged
    }

    func refreshSessionViews(for sessionIDs: Set<String>) async {
        guard !closed else { return }
        let gen = accountGeneration
        var updates: [String: PBSessionViewModel] = [:]
        for sid in sessionIDs {
            guard let window = effectiveSessionWindow(for: sid) else { continue }
            if let vm = try? client.view(PBCoreScreen.with {
                $0.session = .with { $0.sessionID = sid; $0.window = window }
            }).session, !vm.sessionID.isEmpty {
                updates[sid] = vm
            }
        }
        guard !updates.isEmpty, !closed, accountGeneration == gen else { return }
        let seq = nextRenderSeq()
        await MainActor.run { [screens, seq, gen, accountGenLock, updates] in
            guard accountGenLock.withLock({ $0 == gen }) else { return }
            for (sid, vm) in updates where screens.acceptRender(.session(sid), seq: seq) {
                if screens.sessions[sid] != vm { screens.sessions[sid] = vm }
                if vm.composer.hasDraft, screens.acceptRender(.sessionDraft(sid), seq: seq), screens.sessionDrafts[sid] != vm.composer.draft {
                    screens.sessionDrafts[sid] = vm.composer.draft
                }
            }
        }
    }

    // MARK: - Clock, Timers, Entropy, Task Tracking

    func startClockTicker() {
        clockTask?.cancel()
        clockTask = Task { [weak self] in
            while let self, !Task.isCancelled {
                try? await self.sleep(60_000)
                guard !Task.isCancelled else { return }
                await self.dispatchClockUpdated()
            }
        }
    }

    func dispatchClockUpdated() async {
        let nowMs = clock()
        let cal = Self.makeLocalCalendar(
            nowMs: nowMs,
            monthHistory: calendarMonthHistory,
            dayHistory: calendarDayHistory
        )
        let sched = Self.makeScheduleLocalContext(nowMs: nowMs)
        // Two events: `lifecycle` and `schedules` are distinct branches of `Event.domain`,
        // so dispatch the first with deferred render so both coalesce into a single render pass.
        await dispatchDeferredRender { $0.lifecycle.clockUpdated = cal }
        await dispatch { $0.schedules.scheduleLocalContext = sched }
    }

    static func randomBytes(_ count: Int) -> Data {
        let n = max(count, 1)
        var data = Data(count: n)
        let rc = data.withUnsafeMutableBytes { buf in
            SecRandomCopyBytes(kSecRandomDefault, n, buf.baseAddress!)
        }
        if rc == errSecSuccess {
            return data
        }
        var rng = SystemRandomNumberGenerator()
        return Data((0..<n).map { _ in UInt8.random(in: UInt8.min...UInt8.max, using: &rng) })
    }

    func replenishEntropy(minIds: Int, minFloats: Int) {
        while randomIdPool.count < minIds {
            randomIdPool.append(newRequestId())
        }
        while unitFloatPool.count < minFloats {
            unitFloatPool.append(Double.random(in: 0..<1))
        }
    }

    func scheduleTimer(timerId: UInt64, kind: PBCoreTimerKind, key: String, delayMs: Int64) {
        let mapKey = TimerKey(kind: kind, key: key)
        if let existing = timers[mapKey] {
            existing.task.cancel()
        }
        let sleep = self.sleep
        let task = Task { [weak self] in
            if delayMs > 0 {
                try? await sleep(delayMs)
            }
            guard let self, !Task.isCancelled else { return }
            await self.handleTimerFired(timerId: timerId, kind: kind, key: key)
        }
        timers[mapKey] = ScheduledTimer(id: timerId, task: task)
    }

    func cancelTimer(timerId: UInt64, kind: PBCoreTimerKind, key: String) {
        let mapKey = TimerKey(kind: kind, key: key)
        guard let existing = timers[mapKey] else { return }
        if timerId == 0 || existing.id == timerId {
            existing.task.cancel()
            timers.removeValue(forKey: mapKey)
        }
    }

    func handleTimerFired(timerId: UInt64, kind: PBCoreTimerKind, key: String) async {
        let mapKey = TimerKey(kind: kind, key: key)
        guard let existing = timers[mapKey], existing.id == timerId else { return }
        timers.removeValue(forKey: mapKey)
        guard !closed else { return }
        await dispatch {
            $0.lifecycle.timerFired = .with { $0.timerID = timerId; $0.kind = kind; $0.key = key }
        }
    }

    func cancelAllTimers() {
        for entry in timers.values {
            entry.task.cancel()
        }
        timers.removeAll()
    }

    func spawnIO(_ work: @escaping @Sendable (CoreHost) async -> Void) {
        let id = UUID()
        let task = Task { [weak self] in
            guard let self else { return }
            await work(self)
            await self.finishIOTask(id)
        }
        ioTasks[id] = task
    }

    func finishIOTask(_ id: UUID) {
        ioTasks.removeValue(forKey: id)
    }

    func cancelIOTasks() {
        for task in ioTasks.values {
            task.cancel()
        }
        ioTasks.removeAll()
    }
}
