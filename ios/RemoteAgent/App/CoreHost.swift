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
    /// Monotonic edit sequences settled back from Core for onboarding fields (pairing code/server).
    var settledOnboardingEditSeq: UInt64 = 0
    var settledOnboardingCodeEditSeq: UInt64 = 0
    var settledOnboardingServerEditSeq: UInt64 = 0
    var manageProjects = PBCoreManageProjectsView()
    @ObservationIgnored let dirPickers = KeyedObservableMap<String, PBCoreDirPickerView>()
    var newSession = PBCoreNewSessionViewModel()
    @ObservationIgnored let sessions = KeyedObservableMap<String, PBSessionViewModel>()
    @ObservationIgnored let sessionDrafts = KeyedObservableMap<String, PBAttachmentDraftView>()
    var schedules = PBSchedulesViewModel()
    var scheduleDetail = PBScheduleDetailViewModel()
    var scheduleForm = PBScheduleFormViewModel()
    @ObservationIgnored let scheduleStrips = KeyedObservableMap<String, PBScheduleSessionStripViewModel>()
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
        case sessionDraft(String)
        case scheduleStrip(String)

        var isAccountScoped: Bool {
            switch self {
            case .appRoot, .onboarding, .exitConfirm:
                return false
            case .home, .connection, .addDevice, .accountSecurity, .handoff,
                 .manageProjects, .dirPicker, .newSession,
                 .schedules, .scheduleDetail, .scheduleForm, .settings,
                 .machineStatus, .machineSettings, .quota, .usageView,
                 .devices, .clientDetail, .directDiagnostics,
                 .session, .sessionDraft, .scheduleStrip:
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
        manageProjects = PBCoreManageProjectsView()
        dirPickers.removeAll()
        newSession = PBCoreNewSessionViewModel()
        sessions.removeAll()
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

    func sessionRevisionIfPresent(for sid: String) -> UInt64? {
        sessions.revisionIfPresent(for: sid)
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
    typealias TimerKey = CoreHostTimerScheduler.TimerKey
    typealias ScheduledTimer = CoreHostTimerScheduler.ScheduledTimer
    typealias SessionWatchEntry = ScreenRegistry.SessionWatchEntry

    final class WeakHost: @unchecked Sendable {
        weak var host: CoreHost?
    }

    struct Config: Sendable {
        var sharedSecurityExecutor: SecurityExecutor? = nil
        var closedFlag: OSAllocatedUnfairLock<Bool> = OSAllocatedUnfairLock<Bool>(initialState: false)
        var securityCallbacks: SecurityHostCallbacks = SecurityHostCallbacks()
        var defaults: ScopeDefaults = ScopeDefaults()
        var scopeHmacKey: Data = Data()
        var sharedFileStore: SharedFileStore = SharedFileStore(root: SharedFileCenter.defaultRoot)
        var sharedFileQueue: SharedFileStorageQueue = .shared
        var pendingStore: PendingScope = PendingStore.ephemeral().scoped()
        var draftStorageQueue: DraftStorageQueue = .shared
        var connQualityFiles: ConnectionQualityFiles = ConnectionQualityFiles()
        var clock: @Sendable () -> Int64 = { Int64(Date().timeIntervalSince1970 * 1000) }
        var monoClock: @Sendable () -> Int64 = hostMonoMs
        var sleep: Sleeper = realSleep
        var demo: CoreHostDemoOptions = .none
        var onNavigate: @MainActor @Sendable (PBCoreNavigateEffect) -> Void = { _ in }
        var onScheduleNavigate: @MainActor @Sendable (PBScheduleNavigateEffect) -> Void = { _ in }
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
    var lastOnboardingEditSeq: UInt64 = 0
    var lastOnboardingCodeEditSeq: UInt64 = 0
    var lastOnboardingServerEditSeq: UInt64 = 0
    let screens: CoreScreens
    var defaults: ScopeDefaults
    var scopeHmacKey: Data
    var sharedFileStore: SharedFileStore
    let sharedFileQueue: SharedFileStorageQueue
    var sharedFileHandlers: SharedFileHandlers?
    var pendingStore: PendingScope
    let draftStorageQueue: DraftStorageQueue
    nonisolated let cacheBridge: CoreHostCacheBridge
    nonisolated var cacheChain: SerialChain { cacheBridge.cacheChain }
    nonisolated var connQualityFiles: ConnectionQualityFiles { cacheBridge.connQualityFiles }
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

    var closed = false
    var started = false
    var foregrounded = false

    var screenRegistry = ScreenRegistry()
    var activeMachineStatusID: String { screenRegistry.activeMachineStatusID }
    var usageHydratedMachines: Set<String> = []
    let calendarMonthHistory: Int
    let calendarDayHistory: Int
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
    private var viewFetchCountsForTesting: [CoreScreens.RenderSlot: Int] = [:]
    #endif

    var randomIdPool: [String] = []
    var unitFloatPool: [Double] = []
    var timerScheduler = CoreHostTimerScheduler()
    var mediaRunner = CoreHostMediaRunner()
    var accountGeneration: UInt64 = 0
    var renderSeq: UInt64 = 0
    var publishedViewBytes: [CoreScreens.RenderSlot: Data] = [:]
    var publishedSessionDrafts: [String: PBAttachmentDraftView] = [:]
    var publishedRawAttachmentDraftBytes: [String: Data] = [:]

    func nextRenderSeq() -> UInt64 {
        renderSeq &+= 1
        return renderSeq
    }

    nonisolated var account: Account { accountBox.withLock { $0 } }

    init(
        client: CoreClient,
        executor: (any CoreHostExecutor)?,
        screens: CoreScreens,
        config: Config = Config()
    ) {
        self.client = client
        let shellReqs = (try? client.view(PBCoreScreen.with { $0.appRoot = PBAppRootScreenRequest() }).appRoot)?.shellRequirements
        self.calendarMonthHistory = Int(shellReqs?.calendarMonthHistory ?? 0)
        self.calendarDayHistory = Int(shellReqs?.calendarDayHistory ?? 0)
        self.executor = executor
        self.accountBox = OSAllocatedUnfairLock(initialState: executor?.account ?? Account(server: "", deviceId: "", accountId: ""))
        self.sharedSecurityExecutor = config.sharedSecurityExecutor
        self.closedFlag = config.closedFlag
        self.securityCallbacks = config.securityCallbacks
        self.screens = screens
        self.defaults = config.defaults
        self.scopeHmacKey = config.scopeHmacKey
        self.sharedFileStore = config.sharedFileStore
        self.sharedFileQueue = config.sharedFileQueue
        self.pendingStore = config.pendingStore
        self.draftStorageQueue = config.draftStorageQueue
        self.cacheBridge = CoreHostCacheBridge(connQualityFiles: config.connQualityFiles)
        self.clock = config.clock
        self.monoClock = config.monoClock
        self.sleep = config.sleep
        #if DEBUG
        self.demoDirectories = config.demo.directories
        self.demoModels = config.demo.models
        self.demoMode = config.demo.mode
        #endif
        self.onNavigate = config.onNavigate
        self.onScheduleNavigate = config.onScheduleNavigate
        self.randomIdPool = (0..<16).map { _ in newRequestId() }
        self.unitFloatPool = (0..<16).map { _ in Double.random(in: 0..<1) }
    }

    deinit {
        timerScheduler.stopClockTicker()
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
        bumpAccountGeneration()
        let leavingExecutor = executor
        executor = nil
        accountBox.withLock { $0 = Account(server: "", deviceId: "", accountId: "") }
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
        usageHydratedMachines.removeAll()
        screenRegistry.reset()
        publishedViewBytes = publishedViewBytes.filter { !$0.key.isAccountScoped }
        publishedSessionDrafts.removeAll()
        publishedRawAttachmentDraftBytes.removeAll()
        pendingRenderTargets.removeAll()
        terminalReopenListeners.removeAll()
        terminalHistoryRequestListeners.removeAll()
        terminalHistoryUpdatedListeners.removeAll()
        let pendingRetry = retryNowWaiters
        retryNowWaiters.removeAll()
        for list in pendingRetry.values {
            for continuation in list { continuation.resume(returning: false) }
        }
        await sharedFileQueue.drain()
        await draftStorageQueue.drain()
        await cacheBridge.connQualityChain.drain()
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
        timerScheduler.cancelAll()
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
        guard !closed, !demoMode else { return }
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
        timerScheduler.cancelAll()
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
        await cacheBridge.connQualityChain.drain()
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

    func drainConnectionQualityForTesting() async {
        await cacheBridge.connQualityChain.drain()
    }

    func resetViewFetchCountsForTesting() {
        viewFetchCountsForTesting.removeAll()
    }

    func viewFetchCountForTesting(_ slot: CoreScreens.RenderSlot) -> Int {
        viewFetchCountsForTesting[slot, default: 0]
    }

    var scheduleStripWatchCountForTesting: Int {
        screenRegistry.scheduleStripWatches.count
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
            screenRegistry.activeSubscreens.remove(.scheduleForm)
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
        screenRegistry.shouldRenderLazy(target, active: active, fromRender: fromRender)
    }

    private func fetchView<T>(
        _ slot: CoreScreens.RenderSlot,
        _ build: (inout PBCoreScreen) -> Void,
        extract: (PBCoreViewModel) -> T?
    ) -> T? {
        var req = PBCoreScreen()
        build(&req)
        #if DEBUG
        viewFetchCountsForTesting[slot, default: 0] += 1
        #endif
        guard let raw = try? client.viewBytes(req) else { return nil }
        if publishedViewBytes[slot] == raw {
            return nil
        }
        guard let view = raw.isEmpty ? PBCoreViewModel() : (try? PBCoreViewModel(serializedBytes: raw)),
              let extracted = extract(view)
        else { return nil }
        publishedViewBytes[slot] = raw
        return extracted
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
        var sessionDraftVMs: [String: PBAttachmentDraftView] = [:]
        var scheduleStripVMs: [String: PBScheduleSessionStripViewModel] = [:]

        if targets.contains(.home) {
            homeVM = fetchView(.home, { $0.home = PBCoreHomeScreenRequest() }) { $0.home }
        }
        if targets.contains(.project) {
            if screenRegistry.manageSubscribers > 0 {
                let mid = screenRegistry.activeManageMachineID
                projectVM = fetchView(.manageProjects, { $0.project.machineID = mid }) { $0.project }
            }
            for pickerKey in Set(screenRegistry.activeDirPickers.values) {
                let mid = screenRegistry.activeManageMachineID
                if let vm = fetchView(.dirPicker(pickerKey), {
                    $0.project = .with {
                        $0.machineID = mid; $0.pickerKey = pickerKey
                    }
                }, extract: { $0.project.hasManage ? $0.project.manage.dirPicker : nil }) {
                    dirPickerVMs[pickerKey] = vm
                }
            }
        }
        if targets.contains(.newSession) || (targets.contains(.attachmentDraft) && !screenRegistry.activeNewSessionProjectKey.isEmpty) {
            let key = screenRegistry.activeNewSessionProjectKey
            if shouldRenderLazy(.newSession, active: !key.isEmpty, fromRender: fromRender) {
                newSessionVM = fetchView(.newSession, {
                    $0.newSession = .with { $0.projectKey = key }
                }) { $0.newSession }
            }
        }
        if targets.contains(.schedules) {
            if shouldRenderLazy(.schedules, active: screenRegistry.scheduleListOpen, fromRender: fromRender) {
                schedulesVM = fetchView(.schedules, { $0.schedules = PBSchedulesScreenRequest() }) { $0.schedules }
            }
        }
        if targets.contains(.scheduleDetail), let active = screenRegistry.activeScheduleDetail {
            scheduleDetailVM = fetchView(.scheduleDetail, {
                $0.scheduleDetail = .with { $0.machineID = active.machineID; $0.taskID = active.taskID }
            }) { $0.scheduleDetail }
        }
        if targets.contains(.scheduleForm) {
            if shouldRenderLazy(.scheduleForm, active: screenRegistry.activeSubscreens.contains(.scheduleForm), fromRender: fromRender) {
                scheduleFormVM = fetchView(.scheduleForm, {
                    $0.scheduleForm = PBScheduleFormScreenRequest()
                }) { $0.scheduleForm }
            }
        }
        if targets.contains(.scheduleSessionStrip) {
            for sid in Set(screenRegistry.scheduleStripWatches.values) {
                if let vm = fetchView(.scheduleStrip(sid), {
                    $0.scheduleSessionStrip = .with { $0.sessionID = sid }
                }, extract: { $0.scheduleSessionStrip }) {
                    scheduleStripVMs[sid] = vm
                }
            }
        }
        if targets.contains(.connection) {
            connectionVM = fetchView(.connection, { $0.connection = PBConnectionScreenRequest() }) { $0.connection }
        }
        if targets.contains(.appRoot) {
            appRootVM = fetchView(.appRoot, { $0.appRoot = PBAppRootScreenRequest() }) { $0.appRoot }
        }
        if targets.contains(.onboarding) {
            onboardingVM = fetchView(.onboarding, { $0.onboarding = PBOnboardingScreenRequest() }) { $0.onboarding }
        }
        if targets.contains(.addDevice) {
            if shouldRenderLazy(.addDevice, active: screenRegistry.activeSubscreens.contains(.addDevice), fromRender: fromRender) {
                addDeviceVM = fetchView(.addDevice, { $0.addDevice = PBAddDeviceScreenRequest() }) { $0.addDevice }
            }
        }
        if targets.contains(.accountSecurity) {
            if shouldRenderLazy(.accountSecurity, active: screenRegistry.activeSubscreens.contains(.accountSecurity) || screenRegistry.accountDeletionOpen, fromRender: fromRender) {
                accountSecurityVM = fetchView(.accountSecurity, { $0.accountSecurity = PBAccountSecurityScreenRequest() }) { $0.accountSecurity }
            }
        }
        if targets.contains(.handoff) {
            if shouldRenderLazy(.handoff, active: screenRegistry.activeSubscreens.contains(.handoff), fromRender: fromRender) {
                handoffVM = fetchView(.handoff, { $0.handoff = PBHandoffScreenRequest() }) { $0.handoff }
            }
        }
        if targets.contains(.exitConfirm) {
            exitConfirmVM = fetchView(.exitConfirm, { $0.exitConfirm = PBExitConfirmScreenRequest() }) { $0.exitConfirm }
        }
        if targets.contains(.settings) {
            settingsVM = fetchView(.settings, { $0.settings = PBSettingsScreenRequest() }) { $0.settings }
        }
        if targets.contains(.devices) {
            if shouldRenderLazy(.devices, active: screenRegistry.activeSubscreens.contains(.devices), fromRender: fromRender) {
                devicesVM = fetchView(.devices, { $0.devices = PBDevicesScreenRequest() }) { $0.devices }
            }
        }
        if targets.contains(.machineStatus), !screenRegistry.activeMachineStatusID.isEmpty {
            let mid = screenRegistry.activeMachineStatusID
            machineStatusVM = fetchView(.machineStatus, {
                $0.machineStatus = .with { $0.machineID = mid }
            }) { $0.machineStatus }
        }
        if targets.contains(.machineSettings), !screenRegistry.activeMachineSettingsID.isEmpty {
            let mid = screenRegistry.activeMachineSettingsID
            machineSettingsVM = fetchView(.machineSettings, {
                $0.machineSettings = .with { $0.machineID = mid }
            }) { $0.machineSettings }
        }
        if targets.contains(.quota), !screenRegistry.activeQuotaMachineID.isEmpty {
            let mid = screenRegistry.activeQuotaMachineID
            let agent = screenRegistry.activeQuotaFilterAgent
            quotaVM = fetchView(.quota, {
                $0.quota = .with { $0.machineID = mid; $0.filterAgent = agent }
            }) { $0.quota }
        }
        if targets.contains(.usage), !screenRegistry.usageMachineID.isEmpty {
            let mid = screenRegistry.usageMachineID
            let fAgent = screenRegistry.usageFocusAgent
            let fModel = screenRegistry.usageFocusModel
            usageVM = fetchView(.usageView, {
                $0.usage = .with {
                    $0.machineID = mid; $0.focusAgent = fAgent; $0.focusModel = fModel
                }
            }) { $0.usage }
        }
        if targets.contains(.clientDetail), !screenRegistry.activeClientDetailID.isEmpty {
            let did = screenRegistry.activeClientDetailID
            clientDetailVM = fetchView(.clientDetail, {
                $0.clientDetail = .with { $0.deviceID = did }
            }) { $0.clientDetail }
        }
        if targets.contains(.directDiagnostics), !screenRegistry.activeDirectDiagnosticsID.isEmpty {
            let mid = screenRegistry.activeDirectDiagnosticsID
            directDiagnosticsVM = fetchView(.directDiagnostics, {
                $0.directDiagnostics = .with { $0.machineID = mid }
            }) { $0.directDiagnostics }
        }
        if targets.contains(.session) {
            let watchedIDs = Set(screenRegistry.sessionWatches.values.map(\.sessionID))
            for sid in watchedIDs {
                guard let window = effectiveSessionWindow(for: sid) else { continue }
                if let vm = fetchView(.session(sid), {
                    $0.session = .with { $0.sessionID = sid; $0.window = window }
                }, extract: { !$0.session.sessionID.isEmpty ? $0.session : nil }) {
                    sessionVMs[sid] = vm
                    if vm.composer.hasDraft {
                        let draft = vm.composer.draft
                        if publishedSessionDrafts[sid] != draft {
                            publishedSessionDrafts[sid] = draft
                            publishedRawAttachmentDraftBytes.removeValue(forKey: sid)
                            sessionDraftVMs[sid] = draft
                        }
                    }
                }
            }
        }
        if targets.contains(.attachmentDraft), !screenRegistry.sessionWatches.isEmpty {
            let watchedIDs = Set(screenRegistry.sessionWatches.values.map(\.sessionID))
            for sid in watchedIDs where sessionDraftVMs[sid] == nil {
                var req = PBCoreScreen()
                req.attachmentDraft = .with { $0.scope = .session(sid) }
                #if DEBUG
                viewFetchCountsForTesting[.sessionDraft(sid), default: 0] += 1
                #endif
                guard let raw = try? client.viewBytes(req) else { continue }
                if publishedRawAttachmentDraftBytes[sid] == raw { continue }
                guard let view = raw.isEmpty ? PBCoreViewModel() : (try? PBCoreViewModel(serializedBytes: raw)),
                      view.attachmentDraft.hasDraft
                else { continue }
                publishedRawAttachmentDraftBytes[sid] = raw
                let draft = view.attachmentDraft.draft
                if publishedSessionDrafts[sid] != draft {
                    publishedSessionDrafts[sid] = draft
                    sessionDraftVMs[sid] = draft
                }
            }
        }

        let hasAnyUpdate = appRootVM != nil || onboardingVM != nil || exitConfirmVM != nil
            || homeVM != nil || connectionVM != nil || addDeviceVM != nil
            || accountSecurityVM != nil || handoffVM != nil || projectVM != nil
            || !dirPickerVMs.isEmpty || newSessionVM != nil || schedulesVM != nil
            || scheduleDetailVM != nil || scheduleFormVM != nil || settingsVM != nil
            || machineStatusVM != nil || machineSettingsVM != nil || quotaVM != nil
            || usageVM != nil || devicesVM != nil || clientDetailVM != nil
            || directDiagnosticsVM != nil || !sessionVMs.isEmpty
            || !sessionDraftVMs.isEmpty || !scheduleStripVMs.isEmpty
        guard hasAnyUpdate, !closed, accountGeneration == gen else { return }
        let seq = nextRenderSeq()

        await MainActor.run { [
            screens, seq, gen, accountGenLock, homeVM, connectionVM, appRootVM, onboardingVM, addDeviceVM,
            accountSecurityVM, handoffVM, exitConfirmVM, projectVM, dirPickerVMs, newSessionVM,
            schedulesVM, scheduleDetailVM, scheduleFormVM,
            settingsVM, machineStatusVM, machineSettingsVM, quotaVM, usageVM, devicesVM, clientDetailVM,
            directDiagnosticsVM, sessionVMs, sessionDraftVMs, scheduleStripVMs
        ] in
            if let appRootVM, screens.acceptRender(.appRoot, seq: seq) { screens.appRoot = appRootVM }
            if let onboardingVM, screens.acceptRender(.onboarding, seq: seq) { screens.onboarding = onboardingVM }
            if let exitConfirmVM, screens.acceptRender(.exitConfirm, seq: seq) { screens.exitConfirm = exitConfirmVM }
            guard accountGenLock.withLock({ $0 == gen }) else { return }
            if let homeVM, screens.acceptRender(.home, seq: seq) { screens.home = homeVM }
            if let connectionVM, screens.acceptRender(.connection, seq: seq) { screens.connection = connectionVM }
            if let addDeviceVM, screens.acceptRender(.addDevice, seq: seq) { screens.addDevice = addDeviceVM }
            if let accountSecurityVM, screens.acceptRender(.accountSecurity, seq: seq) { screens.accountSecurity = accountSecurityVM }
            if let handoffVM, screens.acceptRender(.handoff, seq: seq) { screens.handoff = handoffVM }
            if let projectVM, screens.acceptRender(.manageProjects, seq: seq) { screens.manageProjects = projectVM.manage }
            for (pk, vm) in dirPickerVMs where screens.acceptRender(.dirPicker(pk), seq: seq) {
                screens.dirPickers[pk] = vm
            }
            if let newSessionVM, screens.acceptRender(.newSession, seq: seq) { screens.newSession = newSessionVM }
            if let schedulesVM, screens.acceptRender(.schedules, seq: seq) { screens.schedules = schedulesVM }
            if let scheduleDetailVM, screens.acceptRender(.scheduleDetail, seq: seq) { screens.scheduleDetail = scheduleDetailVM }
            if let scheduleFormVM, screens.acceptRender(.scheduleForm, seq: seq) { screens.scheduleForm = scheduleFormVM }
            if let settingsVM, screens.acceptRender(.settings, seq: seq) { screens.settings = settingsVM }
            if let machineStatusVM, screens.acceptRender(.machineStatus, seq: seq) { screens.machineStatus = machineStatusVM }
            if let machineSettingsVM, screens.acceptRender(.machineSettings, seq: seq) { screens.machineSettings = machineSettingsVM }
            if let quotaVM, screens.acceptRender(.quota, seq: seq) { screens.quota = quotaVM }
            if let usageVM, screens.acceptRender(.usageView, seq: seq) { screens.usageView = usageVM }
            if let devicesVM, screens.acceptRender(.devices, seq: seq) { screens.devices = devicesVM }
            if let clientDetailVM, screens.acceptRender(.clientDetail, seq: seq) { screens.clientDetail = clientDetailVM }
            if let directDiagnosticsVM, screens.acceptRender(.directDiagnostics, seq: seq) { screens.directDiagnostics = directDiagnosticsVM }
            for (sid, vm) in sessionVMs where screens.acceptRender(.session(sid), seq: seq) {
                screens.sessions[sid] = vm
            }
            for (sid, vm) in sessionDraftVMs where screens.acceptRender(.sessionDraft(sid), seq: seq) {
                screens.sessionDrafts[sid] = vm
            }
            for (sid, vm) in scheduleStripVMs where screens.acceptRender(.scheduleStrip(sid), seq: seq) {
                screens.scheduleStrips[sid] = vm
            }
        }
    }

    func effectiveSessionWindow(for sid: String) -> PBSessionWindowRequest? {
        screenRegistry.effectiveSessionWindow(for: sid)
    }

    func refreshSessionViews(for sessionIDs: Set<String>) async {
        guard !closed else { return }
        let gen = accountGeneration
        var updates: [String: PBSessionViewModel] = [:]
        var draftUpdates: [String: PBAttachmentDraftView] = [:]
        for sid in sessionIDs {
            guard let window = effectiveSessionWindow(for: sid) else { continue }
            if let vm = fetchView(.session(sid), {
                $0.session = .with { $0.sessionID = sid; $0.window = window }
            }, extract: { !$0.session.sessionID.isEmpty ? $0.session : nil }) {
                updates[sid] = vm
                if vm.composer.hasDraft {
                    let draft = vm.composer.draft
                    if publishedSessionDrafts[sid] != draft {
                        publishedSessionDrafts[sid] = draft
                        publishedRawAttachmentDraftBytes.removeValue(forKey: sid)
                        draftUpdates[sid] = draft
                    }
                }
            }
        }
        guard (!updates.isEmpty || !draftUpdates.isEmpty), !closed, accountGeneration == gen else { return }
        let seq = nextRenderSeq()
        await MainActor.run { [screens, seq, gen, accountGenLock, updates, draftUpdates] in
            guard accountGenLock.withLock({ $0 == gen }) else { return }
            for (sid, vm) in updates where screens.acceptRender(.session(sid), seq: seq) {
                screens.sessions[sid] = vm
            }
            for (sid, draft) in draftUpdates where screens.acceptRender(.sessionDraft(sid), seq: seq) {
                screens.sessionDrafts[sid] = draft
            }
        }
    }

    // MARK: - Clock, Timers, Entropy, Task Tracking

    func startClockTicker() {
        timerScheduler.startClockTicker(sleep: sleep) { [weak self] in
            guard let self else { return false }
            await self.dispatchClockUpdated()
            return true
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
        timerScheduler.scheduleTimer(timerId: timerId, kind: kind, key: key, delayMs: delayMs, sleep: sleep) { [weak self] in
            guard let self else { return }
            await self.handleTimerFired(timerId: timerId, kind: kind, key: key)
        }
    }

    func cancelTimer(timerId: UInt64, kind: PBCoreTimerKind, key: String) {
        timerScheduler.cancelTimer(timerId: timerId, kind: kind, key: key)
    }

    func handleTimerFired(timerId: UInt64, kind: PBCoreTimerKind, key: String) async {
        guard timerScheduler.consumeTimerFire(timerId: timerId, kind: kind, key: key) else { return }
        guard !closed else { return }
        await dispatch {
            $0.lifecycle.timerFired = .with { $0.timerID = timerId; $0.kind = kind; $0.key = key }
        }
    }

    func cancelAllTimers() {
        timerScheduler.cancelAllTimers()
    }

    func spawnIO(_ work: @escaping @Sendable (CoreHost) async -> Void) {
        let id = UUID()
        let task = Task { [weak self] in
            guard let self else { return }
            await work(self)
            await self.finishIOTask(id)
        }
        mediaRunner.register(id: id, task: task)
    }

    func finishIOTask(_ id: UUID) {
        mediaRunner.finish(id)
    }

    func cancelIOTasks() {
        mediaRunner.cancelAll()
    }
}
