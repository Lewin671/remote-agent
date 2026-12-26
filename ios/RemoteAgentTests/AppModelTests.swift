import Foundation
import Observation
@testable import RACore
import RAProto
import Security
import Testing
import os

@testable import RemoteAgent

/// Explicit completion signal counter for deterministic async waits without wall-clock polling.
final class SignalCounter: Sendable {
    private let state = OSAllocatedUnfairLock<(count: Int, waiters: [(id: UUID, target: Int, cont: CheckedContinuation<Void, Error>)])>(
        initialState: (0, [])
    )

    var count: Int { state.withLock { $0.count } }

    func signal() {
        let ready: [CheckedContinuation<Void, Error>] = state.withLock { s in
            s.count += 1
            var remaining: [(id: UUID, target: Int, cont: CheckedContinuation<Void, Error>)] = []
            var done: [CheckedContinuation<Void, Error>] = []
            for w in s.waiters {
                if s.count >= w.target { done.append(w.cont) }
                else { remaining.append(w) }
            }
            s.waiters = remaining
            return done
        }
        for c in ready { c.resume() }
    }

    func wait(atLeast target: Int) async throws {
        if count >= target { return }
        try Task.checkCancellation()
        let id = UUID()
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                let immediate: Result<Void, Error>? = state.withLock { s in
                    if s.count >= target { return .success(()) }
                    if Task.isCancelled { return .failure(CancellationError()) }
                    s.waiters.append((id, target, cont))
                    return nil
                }
                if let immediate { cont.resume(with: immediate) }
            }
        } onCancel: {
            let cancelled: CheckedContinuation<Void, Error>? = state.withLock { s in
                guard let idx = s.waiters.firstIndex(where: { $0.id == id }) else { return nil }
                return s.waiters.remove(at: idx).cont
            }
            cancelled?.resume(throwing: CancellationError())
        }
    }
}

/// Suspends on `@Observable` mutations until `condition()` holds, with no wall-clock polling.
/// Hang protection is delegated to Swift Testing `.timeLimit` and xcodebuild's test time allowance.
@MainActor
private func awaitObservation(_ condition: @MainActor () -> Bool) async throws {
    while !condition() {
        try Task.checkCancellation()
        let gate = OSAllocatedUnfairLock<CheckedContinuation<Void, Error>?>(initialState: nil)
        let resumeOnce: @Sendable (Result<Void, Error>) -> Void = { result in
            let cont = gate.withLock { c -> CheckedContinuation<Void, Error>? in
                let taken = c
                c = nil
                return taken
            }
            cont?.resume(with: result)
        }
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                let ready = OSAllocatedUnfairLock(initialState: false)
                let notify: @Sendable () -> Void = {
                    let first = ready.withLock { seen -> Bool in
                        guard !seen else { return false }
                        seen = true
                        return true
                    }
                    if first { resumeOnce(.success(())) }
                }
                gate.withLock { $0 = cont }
                withObservationTracking {
                    _ = condition()
                } onChange: {
                    notify()
                }
                if Task.isCancelled {
                    resumeOnce(.failure(CancellationError()))
                } else if condition() {
                    notify()
                }
            }
        } onCancel: {
            resumeOnce(.failure(CancellationError()))
        }
    }
}

/// Tracks the current phase of an async test so Swift Testing `.timeLimit`
/// cancellation immediately reports where the test stalled.
private final class PhaseTracker: Sendable {
    private let current = OSAllocatedUnfairLock<String>(initialState: "init")

    func enter(_ phase: String) {
        current.withLock { $0 = phase }
    }

    var phase: String {
        current.withLock { $0 }
    }
}

@MainActor
private func withPhaseDiagnostics(
    _ body: @MainActor (PhaseTracker) async throws -> Void
) async throws {
    let tracker = PhaseTracker()
    try await withTaskCancellationHandler {
        try await body(tracker)
    } onCancel: {
        Issue.record("timed out in phase: \(tracker.phase)")
    }
}

/// A network watcher that says only what the test tells it.
final class FakeNetwork: NetworkWatching, @unchecked Sendable {
    private let handler = OSAllocatedUnfairLock<(@Sendable (NetworkPath) -> Void)?>(initialState: nil)
    func start(_ onChange: @escaping @Sendable (NetworkPath) -> Void) {
        handler.withLock { $0 = onChange }
    }
    func emit(_ path: NetworkPath) {
        handler.withLock { $0 }?(path)
    }
    func stop() {
        handler.withLock { $0 = nil }
    }
}

/// Minimal `CoreHostExecutor` recording lifecycle & network events forwarded by `CoreHost`.
final class RecordingExecutor: CoreHostExecutor, @unchecked Sendable {
    let account: Account
    let remote: Remote
    private let lock = NSLock()
    private var log: [String] = []
    var onCacheWrite: (@Sendable (PBCoreCacheWriteEffect) async -> Void)?
    var onCacheRead: (@Sendable (PBCoreCacheReadEffect) async -> Void)?
    var onClose: (@Sendable () -> Void)?

    init(account: Account, cache: (any CipherCache)? = nil) throws {
        self.account = account
        self.remote = try Remote(account: account, http: HTTP(), cache: cache, allowPlainHttp: true)
    }

    var calls: [String] { lock.withLock { log } }
    private func note(_ s: String) { lock.withLock { log.append(s) } }
    func forget() { lock.withLock { log.removeAll() } }

    func installCoreHooks(_ hooks: Remote.CoreHooks) async { note("installHooks") }
    func openStream(legId: UInt64, helloFrame: Data, callbacks: Remote.StreamCallbacks) async { note("openStream") }
    func closeStream(legId: UInt64) async { note("closeStream") }
    func executeCacheRead(_ effect: PBCoreCacheReadEffect) async -> PBCoreEvent {
        await onCacheRead?(effect)
        switch effect.kind {
        case .bootstrap(let b):
            return .with { $0.lifecycle.cacheBootstrapLoaded = .with { $0.opID = b.opID } }
        case .events(let e):
            return .with { $0.lifecycle.cacheEventsLoaded = .with { $0.opID = e.opID; $0.sessionID = e.sessionID } }
        case nil:
            return PBCoreEvent()
        }
    }
    func pinSessionOpen(_ sessionId: String) {
        remote.pinSessionOpen(sessionId)
    }

    func executeCacheWrite(_ effect: PBCoreCacheWriteEffect) async {
        await onCacheWrite?(effect)
        await remote.executeCacheWrite(effect)
    }
    func executeCacheDelete(_ effect: PBCoreCacheDeleteEffect, onSessionRemoved: (@Sendable (String) async -> Void)?) async {}
    func close() async {
        onClose?()
        note("close")
        await remote.closeAsync()
    }
}

/// An AppModel on an isolated Keychain service, cache directory, and UserDefaults suite.
@MainActor
final class Harness {
    let root = FileManager.default.temporaryDirectory.appending(
        path: "ra-app-\(UUID().uuidString)", directoryHint: .isDirectory)
    let suite = "ra-app-\(UUID().uuidString)"
    let service = "io.github.lewin671.remoteagent.tests.\(UUID().uuidString)"
    let defaults: UserDefaults
    let settings: SettingsStore
    let vault: Vault
    let pending: PendingStore
    let account = Account(
        server: "http://127.0.0.1:1",
        deviceId: "00112233445566778899aabbccddeeff",
        accountId: "11111111111111111111111111111111")
    private(set) var executors: [RecordingExecutor] = []
    let clearedSignal = SignalCounter()
    let unregisteredPushSignal = SignalCounter()
    let upgradeNoticeDismissedSignal = SignalCounter()
    let network = FakeNetwork()
    var cleared: Int { clearedSignal.count }
    var unregisteredPush: Int { unregisteredPushSignal.count }
    var erase: (@Sendable (AccountStorage) throws -> Void)?
    var openCache: (@Sendable (_ root: URL, _ account: Account) throws -> CipherStore)?

    lazy var model: AppModel = makeModel()

    init(keychain: KeychainOps = .live) {
        defaults = UserDefaults(suiteName: suite)!
        settings = SettingsStore(defaults: defaults)
        let cacheRoot = root.appending(path: "cache")
        vault = Vault(
            service: service,
            onLegacyWipe: { try? CipherStore.eraseAll(root: cacheRoot) },
            keychain: keychain
        )
        pending = PendingStore(directory: root.appending(path: "pending"), vault: vault)
    }

    func makeModel() -> AppModel {
        var parts = AppModel.Parts()
        parts.storage = AccountStorage(
            vault: vault,
            cacheRoot: root.appending(path: "cache"),
            pending: pending,
            sharedFileRoot: root.appending(path: "shared-files"),
            connQualityFiles: ConnectionQualityFiles(directory: root.appending(path: "diagnostics", directoryHint: .isDirectory))
        )
        parts.sharedFileQueue = SharedFileStorageQueue()
        parts.draftStorageQueue = DraftStorageQueue()
        parts.discardLibraryVideos = {}
        let upgradeSignal = upgradeNoticeDismissedSignal
        parts.dismissUpgradeNotice = { vault in
            vault.dismissLegacyRepairNotice()
            upgradeSignal.signal()
        }
        parts.network = network
        parts.defaults = defaults
        parts.allowPlainHttp = true
        parts.makeExecutor = { [unowned self] account, _, _ in
            let exec = try RecordingExecutor(account: account)
            self.executors.append(exec)
            return (exec, exec.remote)
        }
        parts.deviceDescription = { "iOS 26.0 · iPhone" }
        parts.unregisterRemoteNotifications = { [unowned self] in self.unregisteredPushSignal.signal() }
        parts.clearNotifications = { [unowned self] in self.clearedSignal.signal() }
        if let erase { parts.erase = erase }
        if let openCache { parts.openCache = openCache }
        return AppModel(settings: settings, parts: parts)
    }

    func awaitLoaded(_ target: AppModel? = nil) async throws {
        let m = target ?? model
        try await awaitObservation {
            let stage = m.screens.appRoot.stage
            return stage != .unspecified && stage != .loading && (stage != .ready || m.context != nil)
        }
    }

    var executor: RecordingExecutor { executors.last! }

    /// Activates an account on the single CoreHost by emitting `AccountRuntimeChangedEffect`
    /// and waits until `handleAccountRuntimeChanged` completes `host.startAsync()` on the FIFO chain.
    func activateSyntheticAccount() async throws {
        model.setForeground(true)
        try await awaitLoaded()
        let host = model.coreHost
        await host.lifecycleIdleForTesting()
        let started = OSAllocatedUnfairLock(initialState: false)
        await host.setDebugEventObserver { ev in
            if case .syncLifecycle(let lc)? = ev.lifecycle.event, lc.kind == .start {
                started.withLock { $0 = true }
            }
        }
        await host.processEffectBatchForTesting([
            PBCoreEffect.with {
                $0.security.accountRuntimeChanged = .with {
                    $0.active = true
                    $0.removed = false
                    $0.server = account.server
                    $0.deviceID = account.deviceId
                    $0.accountID = account.accountId
                }
            }
        ])
        try await awaitObservation { self.model.context != nil }
        await host.lifecycleIdleForTesting()
        #expect(started.withLock { $0 })
        await host.setDebugEventObserver(nil)
    }

    func cleanUp() async {
        await model.closeAsyncForTest()
        try? vault.clear()
        try? FileManager.default.removeItem(at: root)
        defaults.removePersistentDomain(forName: suite)
    }
}

@MainActor
func withHarness<T>(
    keychain: KeychainOps = .live,
    _ body: @MainActor (Harness) async throws -> T
) async rethrows -> T {
    let h = Harness(keychain: keychain)
    return try await withAsyncCleanup({ await h.cleanUp() }) {
        try await body(h)
    }
}

@MainActor
@Suite(.serialized, .timeLimit(.minutes(1))) struct AppModelTests {
    @Test func withoutAnAccountOnboardingIsShownAndNoExecutorIsCreated() async throws {
        try await withHarness { h in
            #expect(h.model.screens.appRoot.stage == .unspecified)
            h.model.setForeground(true)
            try await h.awaitLoaded()
            #expect(h.model.screens.appRoot.stage == .onboarding)
            #expect(h.model.screens.onboarding.mode == .entry)
            #expect(h.model.context == nil)
            #expect(h.executors.isEmpty)
        }
    }

    @Test func nothingIsReadInTheBackground() async {
        await withHarness { h in
            h.model.setForeground(false)
            await Task.yield()
            #expect(!h.model.hasCoreHostForTest)
            #expect(h.model.screens.appRoot.stage == .unspecified)
            #expect(h.executors.isEmpty)
        }
    }

    @Test func theStoredAccountIsReadAndItsEngineStarted() async throws {
        struct GoFixture: Decodable {
            let server: String
            let accountId: String
            let clientId: String
            let clientEdSeed: Data
            let clientEdPub: Data
            let clientXPriv: Data
            let clientXPub: Data
            let clientMLKemSeed: Data
            let clientMLKemPub: Data
            let clientMLDSASeed: Data
            let clientMLDSAPub: Data
            let clientRecord: Data
        }
        try await withHarness { h in
            let fixtureURL = URL(fileURLWithPath: #filePath)
                .deletingLastPathComponent()
                .deletingLastPathComponent()
                .appending(path: "testdata/home-project-v4.json")
            let fix = try JSONDecoder().decode(GoFixture.self, from: Data(contentsOf: fixtureURL))
            try h.vault.seedTestRecord(
                edPrivate: fix.clientEdSeed,
                edPublic: fix.clientEdPub,
                xPrivate: fix.clientXPriv,
                xPublic: fix.clientXPub,
                recordBytes: fix.clientRecord,
                mlkemPrivate: fix.clientMLKemSeed,
                mlkemPublic: fix.clientMLKemPub,
                mldsaPrivate: fix.clientMLDSASeed,
                mldsaPublic: fix.clientMLDSAPub
            )

            h.model.setForeground(true)
            try await h.awaitLoaded()
            #expect(h.model.screens.appRoot.stage == .ready)
            #expect(h.model.account?.deviceId == fix.clientId)
            #expect(h.model.account?.accountId == fix.accountId)
            let ctx = try #require(h.model.context)
            #expect(ctx.remote === h.executor.remote)
            // Media centers must already be installed the instant `context` is published (no inert fallback).
            #expect(ImageCenter.of(ctx).live)
            #expect(!ctx.isUnloaded)
            _ = SharedFileCenter.of(ctx)
            let key = CipherStore.accountKey(server: fix.server, deviceId: fix.clientId)
            #expect(FileManager.default.fileExists(atPath: h.root.appending(path: "cache/\(key)/cache.sqlite").path))
        }
    }

    @Test func theBackgroundStopsTheStreamAndTheForegroundStartsItAgain() async throws {
        try await withHarness { h in
            try await h.activateSyntheticAccount()
            let host = h.model.coreHost
            await host.lifecycleIdleForTesting()
            let events = OSAllocatedUnfairLock<[PBCoreEvent]>(initialState: [])
            await host.setDebugEventObserver { ev in events.withLock { $0.append(ev) } }
            await withAsyncCleanup({ await host.setDebugEventObserver(nil) }) {
                h.model.scenePhase(.background)
                #expect(!h.model.foreground)
                await host.lifecycleIdleForTesting()
                #expect(events.withLock { list in
                    list.contains { if case .syncLifecycle(let lc)? = $0.lifecycle.event { return lc.kind == .stop } else { return false } }
                })
                // Inactive stays in the foreground: the app switcher does not drop the stream.
                events.withLock { $0.removeAll() }
                h.model.scenePhase(.inactive)
                h.model.scenePhase(.active)
                #expect(h.model.foreground)
                await host.lifecycleIdleForTesting()
                #expect(events.withLock { list in
                    list.contains { if case .syncLifecycle(let lc)? = $0.lifecycle.event { return lc.kind == .start } else { return false } }
                })
                #expect(h.executors.count == 1)
            }
        }
    }

    @Test func aNetworkThatComesOrChangesIsForwardedToCore() async throws {
        try await withHarness { h in
            try await h.activateSyntheticAccount()
            let host = h.model.coreHost
            await host.lifecycleIdleForTesting()
            let netEvents = OSAllocatedUnfairLock<[(Bool, String)]>(initialState: [])
            await host.setDebugEventObserver { ev in
                if case .networkChanged(let n)? = ev.lifecycle.event {
                    netEvents.withLock { $0.append((n.available, n.signature)) }
                }
            }
            await withAsyncCleanup({ await host.setDebugEventObserver(nil) }) {
                let wifi = NetworkPath(available: true, interface: "en0")
                let none = NetworkPath(available: false, interface: "")
                let cell = NetworkPath(available: true, interface: "pdp_ip0")
                h.model.networkChanged(wifi)
                h.model.networkChanged(wifi) // forwarded to Core; clientcore/sync/connection.go deduplicates signatures
                h.model.networkChanged(none)
                h.model.networkChanged(cell)
                h.model.networkChanged(wifi)
                await host.lifecycleIdleForTesting()
                let recorded = netEvents.withLock { $0 }
                #expect(recorded.map(\.0) == [true, true, false, true, true])
                #expect(recorded.map(\.1) == [wifi.signature, wifi.signature, none.signature, cell.signature, wifi.signature])
            }
        }
    }

    @Test func engineReceivesTheNetworkObservedBeforeAccountLoading() async throws {
        try await withHarness { h in
            let wifi = NetworkPath(available: true, interface: "en0")
            let cell = NetworkPath(available: true, interface: "pdp_ip0")
            h.model.networkChanged(wifi)
            h.model.setForeground(true)
            try await h.awaitLoaded()
            let host = h.model.coreHost
            await host.lifecycleIdleForTesting()
            let trace = OSAllocatedUnfairLock<[String]>(initialState: [])
            await host.setDebugEventObserver { ev in
                switch ev.lifecycle.event {
                case .networkChanged(let n)?:
                    trace.withLock { $0.append("net:\(n.available):\(n.signature)") }
                case .syncLifecycle(let lc)? where lc.kind == .start:
                    trace.withLock { $0.append("start") }
                default:
                    break
                }
            }
            try await withAsyncCleanup({ await host.setDebugEventObserver(nil) }) {
                await host.processEffectBatchForTesting([
                    PBCoreEffect.with {
                        $0.security.accountRuntimeChanged = .with {
                            $0.active = true
                            $0.server = h.account.server
                            $0.deviceID = h.account.deviceId
                            $0.accountID = h.account.accountId
                        }
                    }
                ])
                try await awaitObservation { h.model.context != nil }
                await host.lifecycleIdleForTesting()
                // Pre-load wifi must arrive strictly before syncLifecycle(.start).
                let afterAttach = trace.withLock { $0 }
                let wifiIdx = try #require(afterAttach.firstIndex(of: "net:true:\(wifi.signature)"))
                let startIdx = try #require(afterAttach.firstIndex(of: "start"))
                #expect(wifiIdx < startIdx)

                h.model.networkChanged(cell)
                await host.lifecycleIdleForTesting()
                #expect(trace.withLock { $0 }.contains("net:true:\(cell.signature)"))
            }
        }
    }

    @Test func firstObservationAfterEngineAttachmentIsForwardedAsItsBaseline() async throws {
        try await withHarness { h in
            try await h.activateSyntheticAccount()
            let host = h.model.coreHost
            await host.lifecycleIdleForTesting()
            let netEvents = OSAllocatedUnfairLock<[(Bool, String)]>(initialState: [])
            await host.setDebugEventObserver { ev in
                if case .networkChanged(let n)? = ev.lifecycle.event {
                    netEvents.withLock { $0.append((n.available, n.signature)) }
                }
            }
            await withAsyncCleanup({ await host.setDebugEventObserver(nil) }) {
                let wifi = NetworkPath(available: true, interface: "en0")
                let cell = NetworkPath(available: true, interface: "pdp_ip0")
                h.model.networkChanged(wifi)
                await host.lifecycleIdleForTesting()
                #expect(netEvents.withLock { $0.count == 1 && $0[0] == (true, wifi.signature) })
                h.model.networkChanged(cell)
                await host.lifecycleIdleForTesting()
                #expect(netEvents.withLock { $0.count == 2 && $0[1] == (true, cell.signature) })
            }
        }
    }

    @Test func aDeviceTheServerTurnedAwayKeepsLocalKeysAndCanRetryLogin() async throws {
        try await withHarness { h in
            try await h.activateSyntheticAccount()
            let host = h.model.coreHost
            await host.lifecycleIdleForTesting()
            let events = OSAllocatedUnfairLock<[PBCoreEvent]>(initialState: [])
            await host.setDebugEventObserver { ev in events.withLock { $0.append(ev) } }
            await withAsyncCleanup({ await host.setDebugEventObserver(nil) }) {
                h.model.screens.appRoot = .with {
                    $0.stage = .removed
                    $0.removed = .with { $0.canRetryLogin = true; $0.server = h.account.server }
                }
                #expect(h.model.screens.appRoot.stage == .removed)
                h.model.retryLogin()
                await host.lifecycleIdleForTesting()
                #expect(events.withLock { list in
                    list.contains { if case .syncLifecycle(let lc)? = $0.lifecycle.event { return lc.kind == .retryLogin } else { return false } }
                })
            }
        }
    }

    @Test func corruptRegistrationIntentSurfacesBootstrapErrorAndSetupResetRecoversInPlace() async throws {
        try await withPhaseDiagnostics { phase in
            try await withHarness { h in
                phase.enter("seedCorruptIntent")
                let seed = h.vault.executeStorage(.with {
                    $0.op = .writeCas
                    $0.bucket = .registrationIntent
                    $0.key = "intent"
                    $0.createOnly = true
                    $0.nextRevision = "r1"
                    $0.data = Data("synthetic-invalid-receipt".utf8)
                })
                #expect(seed.error.isEmpty && !seed.conflict)
                phase.enter("awaitBootstrapError")
                h.model.setForeground(true)
                try await h.awaitLoaded()
                #expect(h.model.screens.appRoot.stage == .bootstrapError)
                #expect(h.model.screens.appRoot.bootstrapError.canReset)
                #expect(h.vault.hasPersistedState())

                phase.enter("exitRequest")
                await h.model.coreHost.exitRequest(intent: .setupReset)
                phase.enter("awaitAwaitingConfirm")
                try await awaitObservation { h.model.screens.exitConfirm.step == .awaitingConfirm }
                phase.enter("exitConfirm")
                await h.model.coreHost.exitConfirm(true)
                phase.enter("waitUnregisteredPush")
                try await h.unregisteredPushSignal.wait(atLeast: 1)
                phase.enter("waitCleared")
                try await h.clearedSignal.wait(atLeast: 1)
                phase.enter("awaitOnboarding")
                try await awaitObservation { h.model.screens.appRoot.stage == .onboarding }

                phase.enter("verifyCleared")
                #expect(!h.vault.hasPersistedState())
                #expect(h.unregisteredPush == 1)
                #expect(h.cleared == 1)
                phase.enter("done")
            }
        }
    }

    @Test func corruptRecordSurfacesBootstrapErrorAndSetupResetClearsState() async throws {
        try await withPhaseDiagnostics { phase in
            try await withHarness { h in
                phase.enter("seedCorruptRecord")
                let seed = h.vault.executeStorage(.with {
                    $0.op = .writeCas
                    $0.bucket = .record
                    $0.key = "record"
                    $0.createOnly = true
                    $0.nextRevision = "r1"
                    $0.data = Data([1, 2, 3, 4])
                })
                #expect(seed.error.isEmpty && !seed.conflict)
                phase.enter("awaitBootstrapError")
                h.model.setForeground(true)
                try await h.awaitLoaded()
                #expect(h.model.screens.appRoot.stage == .bootstrapError)
                #expect(h.model.screens.appRoot.bootstrapError.canReset)

                phase.enter("exitRequest")
                await h.model.coreHost.exitRequest(intent: .setupReset)
                phase.enter("awaitAwaitingConfirm")
                try await awaitObservation { h.model.screens.exitConfirm.step == .awaitingConfirm }
                phase.enter("exitConfirm")
                await h.model.coreHost.exitConfirm(true)
                phase.enter("waitUnregisteredPush")
                try await h.unregisteredPushSignal.wait(atLeast: 1)
                phase.enter("waitCleared")
                try await h.clearedSignal.wait(atLeast: 1)
                phase.enter("awaitOnboarding")
                try await awaitObservation { h.model.screens.appRoot.stage == .onboarding }
                phase.enter("verifyCleared")
                #expect(h.unregisteredPush == 1)
                #expect(!h.vault.hasPersistedState())
                phase.enter("done")
            }
        }
    }

    @Test func lockedKeychainDisablesResetAndAutoRetriesOnForegroundResume() async throws {
        let locked = OSAllocatedUnfairLock(initialState: true)
        let ops = KeychainOps(
            copyMatching: { query, out in
                if locked.withLock({ $0 }) { return errSecInteractionNotAllowed }
                return KeychainOps.live.copyMatching(query, out)
            },
            add: { query, out in
                if locked.withLock({ $0 }) { return errSecInteractionNotAllowed }
                return KeychainOps.live.add(query, out)
            },
            update: { query, attrs in
                if locked.withLock({ $0 }) { return errSecInteractionNotAllowed }
                return KeychainOps.live.update(query, attrs)
            },
            delete: { query in
                if locked.withLock({ $0 }) { return errSecInteractionNotAllowed }
                return KeychainOps.live.delete(query)
            }
        )
        let h = Harness(keychain: ops)
        try await withAsyncCleanup({
            locked.withLock { $0 = false }
            await h.cleanUp()
        }) {
            h.model.setForeground(true)
            try await h.awaitLoaded()
            #expect(h.model.screens.appRoot.stage == .bootstrapError)
            #expect(!h.model.screens.appRoot.bootstrapError.canReset)
            #expect(h.model.screens.appRoot.bootstrapError.canRetry)

            // Unlock device and resume foreground: AppModel automatically retries bootstrap.
            locked.withLock { $0 = false }
            h.model.setForeground(false)
            h.model.setForeground(true)
            try await awaitObservation { h.model.screens.appRoot.stage == .onboarding }
        }
    }

    @Test func legacyV3WipeClearsCipherCachePreservesPendingKeyAndPersistsRepairNoticeAcrossColdRestart() async throws {
        try await withHarness { h in
            try h.vault.writeRawKeychainItemForTest(account: "account", data: Data("v3-acct".utf8))
            try h.vault.writeRawKeychainItemForTest(account: "security-v3", data: Data("v3-sec".utf8))
            try h.vault.write(.pendingKey, Data(repeating: 9, count: 32))
            let cache = try CipherStore.open(root: h.root.appending(path: "cache"), account: "legacy")
            await cache.putBlob(name: "stale", data: Data([1]))
            try cache.close()

            h.model.setForeground(true)
            try await h.awaitLoaded()
            #expect(h.model.screens.appRoot.stage == .onboarding)
            #expect(h.model.screens.onboarding.showLegacyRepairBanner)
            #expect(try h.vault.read(.pendingKey) == Data(repeating: 9, count: 32))
            #expect(!FileManager.default.fileExists(atPath: h.root.appending(path: "cache").path))

            // Cold restart still sees the banner until dismissed through Core.
            let second = h.makeModel()
            try await withAsyncCleanup({ await second.closeAsyncForTest() }) {
                second.setForeground(true)
                try await h.awaitLoaded(second)
                #expect(second.screens.appRoot.stage == .onboarding)
                #expect(second.screens.onboarding.showLegacyRepairBanner)

                await second.coreHost.appRootDismissUpgradeNotice()
                try await awaitObservation { !second.screens.onboarding.showLegacyRepairBanner }
                try await h.upgradeNoticeDismissedSignal.wait(atLeast: 1)
                #expect(!h.vault.hasUpgradeNotice())
            }
        }
    }

    @Test func accountRuntimeChangedAttachesToSingleCoreAndOpensCipherCache() async throws {
        try await withHarness { h in
            try await h.activateSyntheticAccount()
            #expect(h.model.account == h.account)
            #expect(h.model.context?.coreHost === h.model.coreHost)
            #expect(h.model.context?.core === h.model.screens)
            let key = CipherStore.accountKey(server: h.account.server, deviceId: h.account.deviceId)
            #expect(FileManager.default.fileExists(atPath: h.root.appending(path: "cache/\(key)/cache.sqlite").path))
        }
    }

    @Test func clearAccountCachesWipesStorageAndResetsContext() async throws {
        try await withPhaseDiagnostics { phase in
            try await withHarness { h in
                phase.enter("activateSyntheticAccount")
                try await h.activateSyntheticAccount()
                phase.enter("seedLocalState")
                try h.vault.writeRawKeychainItemForTest(account: "security-v4-notify", data: Data(repeating: 3, count: 32), afterFirstUnlock: true)
                #expect(h.pending.write(opID: 1, bucket: .draft, key: "draft:session:s", data: Data([1, 2, 3])).ok)
                h.settings.update { $0.theme = .dark }
                h.defaults.set("x", forKey: AccountDefaults.key("home-scope"))
                h.defaults.set("kept", forKey: "other")
                let oldContext = try #require(h.model.context)
                let oldExecutor = h.executor
                let cache = h.root.appending(path: "cache")
                #expect(FileManager.default.fileExists(atPath: cache.path))
                let qualityFiles = ConnectionQualityFiles(directory: h.root.appending(path: "diagnostics", directoryHint: .isDirectory))
                try qualityFiles.save(Data("{\"v\":1,\"days\":[]}".utf8))
                #expect(FileManager.default.fileExists(atPath: qualityFiles.fileURL.path))

                phase.enter("resetLocalAccountAndLogout")
                await h.model.resetLocalAccountAndLogout()

                phase.enter("verifyWiped")
                #expect(h.model.context == nil)
                #expect(h.model.account == nil)
                #expect(h.model.lastServer == h.account.server)
                #expect(oldExecutor.calls.contains("close"))
                #expect(!h.vault.hasPersistedState())
                #expect(h.vault.readNotifyBlob() == nil)
                #expect(try h.vault.read(.pendingKey) == nil)
                #expect(!FileManager.default.fileExists(atPath: cache.path))
                #expect(!FileManager.default.fileExists(atPath: h.root.appending(path: "pending").path))
                #expect(!FileManager.default.fileExists(atPath: qualityFiles.fileURL.path))
                #expect(h.settings.settings == LocalSettings())
                #expect(h.defaults.object(forKey: AccountDefaults.key("home-scope")) == nil)
                #expect(h.defaults.string(forKey: "other") == "kept")
                #expect(h.unregisteredPush == 1)
                #expect(h.cleared == 1)

                // Re-attaching an account yields a fresh AccountContext with clean memory on the same CoreHost.
                phase.enter("reattachProcessEffectBatch")
                let host = h.model.coreHost
                await host.processEffectBatchForTesting([
                    PBCoreEffect.with {
                        $0.security.accountRuntimeChanged = .with {
                            $0.active = true
                            $0.server = h.account.server
                            $0.deviceID = h.account.deviceId
                            $0.accountID = h.account.accountId
                        }
                    }
                ])
                phase.enter("awaitReattachContext")
                try await awaitObservation { h.model.context != nil }
                let next = try #require(h.model.context)
                #expect(next !== oldContext)
                #expect(next.coreHost === host)
                phase.enter("done")
            }
        }
    }

    @Test func pendingCreateResumesInOnboardingAndSetupResetClearsIt() async throws {
        try await withPhaseDiagnostics { phase in
            try await withHarness { h in
                phase.enter("awaitInitialOnboarding")
                h.model.setForeground(true)
                try await h.awaitLoaded()
                #expect(h.model.screens.appRoot.stage == .onboarding)

                phase.enter("onboardingCreateSubmit")
                await h.model.coreHost.onboardingSetMode(.create)
                await h.model.coreHost.onboardingCreateSubmit(serverInput: "https://relay.example.com")
                phase.enter("awaitRecoveryCode")
                try await awaitObservation { !h.model.screens.onboarding.create.recoveryCode.isEmpty }
                #expect(h.vault.hasPersistedState())

                // Cold restart resumes directly in onboarding create mode with pending create.
                phase.enter("coldRestartAwaitLoaded")
                let second = h.makeModel()
                try await withAsyncCleanup({ await second.closeAsyncForTest() }) {
                    second.setForeground(true)
                    try await h.awaitLoaded(second)
                    #expect(second.screens.appRoot.stage == .onboarding)
                    #expect(second.screens.onboarding.mode == .create)

                    phase.enter("exitRequest")
                    await second.coreHost.exitRequest(intent: .setupReset)
                    phase.enter("awaitAwaitingConfirm")
                    try await awaitObservation { second.screens.exitConfirm.step == .awaitingConfirm }
                    phase.enter("exitConfirm")
                    await second.coreHost.exitConfirm(true)
                    phase.enter("waitUnregisteredPush")
                    try await h.unregisteredPushSignal.wait(atLeast: 1)
                    phase.enter("waitCleared")
                    try await h.clearedSignal.wait(atLeast: 1)
                    phase.enter("awaitOnboardingEntry")
                    try await awaitObservation {
                        second.screens.appRoot.stage == .onboarding && second.screens.onboarding.mode == .entry
                    }
                    phase.enter("verifyCleared")
                    #expect(!h.vault.hasPersistedState())
                    phase.enter("done")
                }
            }
        }
    }

    @Test func rapidNetworkChangesPreserveExactFifoOrder() async throws {
        try await withHarness { h in
            try await h.activateSyntheticAccount()
            let host = h.model.coreHost
            await host.lifecycleIdleForTesting()
            let netEvents = OSAllocatedUnfairLock<[(Bool, String)]>(initialState: [])
            await host.setDebugEventObserver { ev in
                if case .networkChanged(let n)? = ev.lifecycle.event {
                    netEvents.withLock { $0.append((n.available, n.signature)) }
                }
            }
            await withAsyncCleanup({ await host.setDebugEventObserver(nil) }) {
                let sequence = [
                    NetworkPath(available: true, interface: "en0"),
                    NetworkPath(available: false, interface: ""),
                    NetworkPath(available: true, interface: "pdp_ip0"),
                    NetworkPath(available: true, interface: "en0"),
                ]
                var expected: [(Bool, String)] = []
                for round in 0..<5 {
                    for item in sequence {
                        var p = item
                        if round % 2 == 1 { p.ipv6 = true }
                        h.model.networkChanged(p)
                        expected.append((p.available, p.signature))
                    }
                }
                await host.lifecycleIdleForTesting()
                let recorded = netEvents.withLock { $0 }
                #expect(recorded.map(\.0) == expected.map(\.0))
                #expect(recorded.map(\.1) == expected.map(\.1))
            }
        }
    }

    @Test func coldStartAndForegroundTogglesPreserveLifecycleOrder() async throws {
        await withHarness { h in
            let host = h.model.ensureCoreHost()
            await host.lifecycleIdleForTesting()
            let log = OSAllocatedUnfairLock<[String]>(initialState: [])
            await host.setDebugEventObserver { ev in
                switch ev.security.event {
                case .clientInit?:
                    log.withLock { $0.append("clientInit") }
                case .securityForeground(let fg)?:
                    log.withLock { $0.append("fg:\(fg.foreground)") }
                default:
                    break
                }
            }
            await withAsyncCleanup({ await host.setDebugEventObserver(nil) }) {
                h.model.setForeground(true)
                h.model.setForeground(false)
                h.model.setForeground(true)
                await host.lifecycleIdleForTesting()
                #expect(log.withLock { $0 } == ["clientInit", "fg:true", "fg:false", "fg:true"])
            }
        }
    }

    @Test func startupBeforeFirstNetworkObservationSendsEmptySignature() async throws {
        try await withHarness { h in
            h.model.setForeground(true)
            try await h.awaitLoaded()
            let host = h.model.coreHost
            await host.lifecycleIdleForTesting()
            let netEvents = OSAllocatedUnfairLock<[(Bool, String)]>(initialState: [])
            await host.setDebugEventObserver { ev in
                if case .networkChanged(let n)? = ev.lifecycle.event {
                    netEvents.withLock { $0.append((n.available, n.signature)) }
                }
            }
            try await withAsyncCleanup({ await host.setDebugEventObserver(nil) }) {
                await host.processEffectBatchForTesting([
                    PBCoreEffect.with {
                        $0.security.accountRuntimeChanged = .with {
                            $0.active = true
                            $0.server = h.account.server
                            $0.deviceID = h.account.deviceId
                            $0.accountID = h.account.accountId
                        }
                    }
                ])
                try await awaitObservation { h.model.context != nil }
                await host.lifecycleIdleForTesting()
                // Before any real NWPathMonitor observation, signature must be empty (never fabricated "up"/"down").
                let initial = netEvents.withLock { $0 }
                #expect(initial.count == 1)
                #expect(initial[0].0 == true)
                #expect(initial[0].1 == "")
            }
        }
    }

    @Test func backgroundNetworkMonitorCallbacksPreserveFifoOrder() async throws {
        try await withHarness { h in
            try await h.activateSyntheticAccount()
            let host = h.model.coreHost
            await host.lifecycleIdleForTesting()
            let netEvents = OSAllocatedUnfairLock<[(Bool, String)]>(initialState: [])
            let delivered = SignalCounter()
            await host.setDebugEventObserver { ev in
                if case .networkChanged(let n)? = ev.lifecycle.event {
                    netEvents.withLock { $0.append((n.available, n.signature)) }
                    delivered.signal()
                }
            }
            try await withAsyncCleanup({ await host.setDebugEventObserver(nil) }) {
                let sequence = [
                    NetworkPath(available: true, interface: "en0"),
                    NetworkPath(available: false, interface: ""),
                    NetworkPath(available: true, interface: "pdp_ip0"),
                    NetworkPath(available: true, interface: "en0", ipv6: true),
                    NetworkPath(available: false, interface: ""),
                    NetworkPath(available: true, interface: "en0", ipv6: false),
                ]
                // Emit from a background serial queue (matching NWPathMonitor's ra.network queue).
                let bgQueue = DispatchQueue(label: "test.ra.network")
                bgQueue.sync {
                    for path in sequence {
                        h.network.emit(path)
                    }
                }
                try await delivered.wait(atLeast: sequence.count)
                await host.lifecycleIdleForTesting()
                let recorded = netEvents.withLock { $0 }
                #expect(recorded.map(\.0) == sequence.map(\.available))
                #expect(recorded.map(\.1) == sequence.map(\.signature))
            }
        }
    }

    @Test func demoLogoutUnloadsContextAndAllowsInertMediaCenterLookup() async throws {
        try await withHarness { h in
            h.model.showDemo(account: Demo.account, remote: Demo.remote(), world: Demo.world(.everyday))
            let ctx = try #require(h.model.context)
            #expect(!ctx.isUnloaded)

            await h.model.logout()

            // Require unloaded state before calling ImageCenter.of/SharedFileCenter.of so a
            // regression fails cleanly here instead of tripping assertionFailure and crashing the host.
            try #require(ctx.isUnloaded)
            #expect(h.model.context == nil)
            _ = ImageCenter.of(ctx)
            _ = SharedFileCenter.of(ctx)
        }
    }

    @Test func cacheReadSerializesBehindCacheWriteAndClearAccountCachesDrainsInFlightCacheOp() async throws {
        let trace = OSAllocatedUnfairLock<[String]>(initialState: [])
        let erasedSignal = SignalCounter()
        try await withHarness { h in
            h.erase = { _ in
                trace.withLock { $0.append("erase") }
                erasedSignal.signal()
            }
            try await h.activateSyntheticAccount()
            let host = h.model.coreHost
            await host.lifecycleIdleForTesting()
            let exec = h.executor

            // Part 1: cacheRead is serialized behind an in-flight cacheWrite on cacheChain.
            let write1Started = SignalCounter()
            let releaseWrite1 = SignalCounter()
            defer { releaseWrite1.signal() }
            let read1Done = SignalCounter()
            exec.onCacheWrite = { eff in
                if case .putMachine(let m)? = eff.kind, m.machineID == "w1" {
                    trace.withLock { $0.append("write1:start") }
                    write1Started.signal()
                    try? await releaseWrite1.wait(atLeast: 1)
                    trace.withLock { $0.append("write1:end") }
                }
            }
            exec.onCacheRead = { eff in
                if case .events(let ev)? = eff.kind, ev.opID == 701 {
                    trace.withLock { $0.append("read1") }
                    read1Done.signal()
                }
            }

            await host.processEffectBatchForTesting([
                PBCoreEffect.with { $0.storage.cacheWrite.putMachine = .with { $0.machineID = "w1"; $0.raw = Data("m1".utf8) } },
                PBCoreEffect.with {
                    $0.storage.cacheRead.events = .with {
                        $0.opID = 701
                        $0.sessionID = "s1"
                    }
                },
            ])
            try await write1Started.wait(atLeast: 1)
            #expect(read1Done.count == 0)
            #expect(trace.withLock { $0 } == ["write1:start"])

            releaseWrite1.signal()
            try await read1Done.wait(atLeast: 1)
            #expect(trace.withLock { $0 } == ["write1:start", "write1:end", "read1"])

            // Part 2: ClearAccountCachesEffect / detachAccount drains the in-flight cache op
            // before closing the executor or erasing storage, while dropping queued cache writes.
            trace.withLock { $0.removeAll() }
            let write2Started = SignalCounter()
            let releaseWrite2 = SignalCounter()
            defer { releaseWrite2.signal() }
            let drainWaiting = SignalCounter()
            host.cacheChain.setOnDrainWaitForTesting { drainWaiting.signal() }
            defer { host.cacheChain.setOnDrainWaitForTesting(nil) }
            exec.onCacheWrite = { eff in
                if case .writeStoredEvents(let batch)? = eff.kind {
                    let tag = batch.sessionID
                    trace.withLock { $0.append("\(tag):start") }
                    if tag == "w2" {
                        write2Started.signal()
                        try? await releaseWrite2.wait(atLeast: 1)
                    }
                    trace.withLock { $0.append("\(tag):end") }
                }
            }
            exec.onClose = {
                trace.withLock { $0.append("exec:close") }
            }

            await host.processEffectBatchForTesting([
                PBCoreEffect.with {
                    $0.storage.cacheWrite.writeStoredEvents = .with {
                        $0.sessionID = "w2"
                        $0.rows = [.with { $0.seq = 1; $0.raw = Data("ev".utf8) }]
                    }
                },
                PBCoreEffect.with {
                    $0.storage.cacheWrite.writeStoredEvents = .with {
                        $0.sessionID = "w3-dropped"
                        $0.rows = [.with { $0.seq = 2; $0.raw = Data("ev".utf8) }]
                    }
                },
            ])
            try await write2Started.wait(atLeast: 1)

            let clearTask = Task {
                await host.processEffectBatchForTesting([
                    PBCoreEffect.with {
                        $0.security.clearAccountCaches_p = .with { $0.opID = 801 }
                    },
                ])
            }

            // Wait until detachAccount has cancelled queued cache work and is draining the in-flight write.
            try await drainWaiting.wait(atLeast: 1)
            #expect(h.model.context == nil)
            #expect(erasedSignal.count == 0)
            #expect(trace.withLock { $0 } == ["w2:start"])

            releaseWrite2.signal()
            await clearTask.value
            try await erasedSignal.wait(atLeast: 1)
            #expect(trace.withLock { $0 } == ["w2:start", "w2:end", "exec:close", "erase"])
        }
    }

    @Test func detachAccountRepliesToSkippedCacheReadsSoCoreNeverHangs() async throws {
        try await withHarness { h in
            try await h.activateSyntheticAccount()
            let host = h.model.coreHost
            await host.lifecycleIdleForTesting()
            let exec = h.executor

            let writeStarted = SignalCounter()
            let releaseWrite = SignalCounter()
            defer { releaseWrite.signal() }
            exec.onCacheWrite = { eff in
                if case .putMachine(let m)? = eff.kind, m.machineID == "m-block" {
                    writeStarted.signal()
                    try? await releaseWrite.wait(atLeast: 1)
                }
            }

            let bootReplies = OSAllocatedUnfairLock<[(UInt64, String)]>(initialState: [])
            let eventReplies = OSAllocatedUnfairLock<[(UInt64, String)]>(initialState: [])
            let schedReplies = OSAllocatedUnfairLock<[(UInt64, String)]>(initialState: [])
            let repliesDone = SignalCounter()
            await host.setDebugEventObserver { ev in
                switch ev.domain {
                case .lifecycle(let lc):
                    switch lc.event {
                    case .cacheBootstrapLoaded(let b)?:
                        bootReplies.withLock { $0.append((b.opID, b.error)) }
                        repliesDone.signal()
                    case .cacheEventsLoaded(let e)?:
                        eventReplies.withLock { $0.append((e.opID, e.sessionID)) }
                        repliesDone.signal()
                    default:
                        break
                    }
                case .schedules(let sc):
                    if case .scheduleCacheLoaded(let s)? = sc.event {
                        schedReplies.withLock { $0.append((s.opID, s.machineID)) }
                        repliesDone.signal()
                    }
                default:
                    break
                }
            }

            try await withAsyncCleanup({ await host.setDebugEventObserver(nil) }) {
                await host.processEffectBatchForTesting([
                    PBCoreEffect.with { $0.storage.cacheWrite.putMachine = .with { $0.machineID = "m-block"; $0.raw = Data([1]) } },
                    PBCoreEffect.with { $0.storage.cacheRead.bootstrap = .with { $0.opID = 101 } },
                    PBCoreEffect.with { $0.storage.cacheRead.events = .with { $0.opID = 202; $0.sessionID = "s-drop" } },
                    PBCoreEffect.with { $0.storage.scheduleReadCache = .with { $0.opID = 303; $0.machineID = "m-drop" } },
                ])
                try await writeStarted.wait(atLeast: 1)

                let drainWaiting = SignalCounter()
                host.cacheChain.setOnDrainWaitForTesting { drainWaiting.signal() }
                defer { host.cacheChain.setOnDrainWaitForTesting(nil) }

                let detachTask = Task { await host.detachAccount() }
                try await drainWaiting.wait(atLeast: 1)
                releaseWrite.signal()
                await detachTask.value

                // Also issue a read while detached (executor == nil): Core must still get a reply.
                await host.processEffectBatchForTesting([
                    PBCoreEffect.with { $0.storage.cacheRead.events = .with { $0.opID = 404; $0.sessionID = "s-detached" } },
                ])

                try await repliesDone.wait(atLeast: 4)
                #expect(bootReplies.withLock { $0.map(\.0) } == [101])
                #expect(bootReplies.withLock { $0.first?.1 } == "cache_cleared")
                #expect(eventReplies.withLock { $0.map(\.0) }.sorted() == [202, 404])
                #expect(schedReplies.withLock { $0.map(\.0) } == [303])
            }
        }
    }

    /// G10-2: logout (both `ClearAccountCachesEffect` and `resetLocalAccountAndLogout`) must clear
    /// all account-scoped UserDefaults keys (`homeScopeToken`, `usageCache`, `scheduleSeen`,
    /// `directPreferences`, and `SettingsStore`) while preserving device-only UI preferences.
    @Test func logoutClearsAllAccountScopedUserDefaultsKeysIncludingScheduleSeenAndDirectPrefs() async throws {
        for useResetPath in [false, true] {
            try await withHarness { h in
                try await h.activateSyntheticAccount()
                let host = h.model.coreHost
                await host.lifecycleIdleForTesting()

                let acct = h.account
                let scope = ScopeDefaults(h.defaults, scope: [acct.server, acct.deviceId])
                let directPrefs = UserDefaultsDirectPreferences(h.defaults)

                scope.setHomeScopeToken("scope-tok-1")
                scope.saveScheduleSeen(machineID: "m1", tokens: [.with { $0.taskID = "t1"; $0.runID = "r1" }])
                scope.saveUsageCache(machineID: "m1", preset: .sevenDays, raw: Data("usage-snap".utf8))
                try directPrefs.setEnabled(server: acct.server, deviceId: acct.deviceId, machineId: "m1", enabled: false)
                h.settings.update {
                    $0.theme = .dark
                }
                h.defaults.set(16, forKey: TerminalFont.key)

                #expect(!scope.homeScopeToken().isEmpty)
                #expect(scope.loadScheduleSeen(machineID: "m1")?.count == 1)
                #expect(scope.loadUsageCache(machineID: "m1").count == 1)
                #expect(directPrefs.allEnabled(server: acct.server, deviceId: acct.deviceId)["m1"] == false)

                if useResetPath {
                    await h.model.resetLocalAccountAndLogout()
                } else {
                    let clearedDone = SignalCounter()
                    await host.setDebugEventObserver { ev in
                        if case .accountCachesCleared(let c)? = ev.security.event, c.opID == 901 {
                            clearedDone.signal()
                        }
                    }
                    try await withAsyncCleanup({ await host.setDebugEventObserver(nil) }) {
                        await host.processEffectBatchForTesting([
                            PBCoreEffect.with {
                                $0.security.clearAccountCaches_p = .with { $0.opID = 901 }
                            },
                        ])
                        try await clearedDone.wait(atLeast: 1)
                    }
                }

                #expect(scope.homeScopeToken().isEmpty)
                #expect(scope.loadScheduleSeen(machineID: "m1") == nil)
                #expect(scope.loadUsageCache(machineID: "m1").isEmpty)
                #expect(directPrefs.allEnabled(server: acct.server, deviceId: acct.deviceId).isEmpty)
                #expect(h.settings.settings == LocalSettings())

                let remainingKeys = Array(h.defaults.dictionaryRepresentation().keys)
                #expect(!remainingKeys.contains { $0.hasPrefix(AccountDefaults.prefix) })
                #expect(!remainingKeys.contains { $0.hasPrefix("ra-schedule-seen:") })
                #expect(!remainingKeys.contains { $0.hasPrefix("remote-agent-direct:") })
                #expect(!remainingKeys.contains { $0.contains(acct.deviceId) })
                #expect(h.defaults.integer(forKey: TerminalFont.key) == 16)
            }
        }
    }

    /// G10-6: a queued `setSessionOpen(sid, true)` waiting behind an earlier `cacheChain` op
    /// must pin `sid` synchronously so background LRU `trim` cannot evict the opening session.
    @Test func queuedSetSessionOpenProtectsSessionFromConcurrentLruTrim() async throws {
        try await withHarness { h in
            let clock = TestClock(Date(timeIntervalSince1970: 1_800_000_000))
            let store = try CipherStore.open(
                root: h.root.appending(path: "g10-6-cache"),
                account: CipherStore.accountKey(server: h.account.server, deviceId: h.account.deviceId),
                eventLimit: 150,
                trimDelayMs: 60_000,
                now: { clock.now }
            )
            defer { try? store.close() }

            let payload100 = Data(repeating: 0xEF, count: 100)
            await store.putSession(id: "s1", machineId: "m1", raw: Data("sess-s1".utf8))
            await store.putSession(id: "s2", machineId: "m1", raw: Data("sess-s2".utf8))
            await store.putEvents(sessionId: "s1", rows: [CachedEventRow(seq: 1, raw: payload100)])
            await store.putBlob(name: "snapshot/s1", data: Data("snap-s1".utf8))
            await store.putEvents(sessionId: "s2", rows: [CachedEventRow(seq: 1, raw: payload100)])
            await store.putBlob(name: "snapshot/s2", data: Data("snap-s2".utf8))
            // Touch s2 later than s1 so s1 is the oldest LRU victim unless pinned.
            _ = try await store.newestEvents(sessionId: "s1")
            clock.advance(10)
            _ = try await store.newestEvents(sessionId: "s2")

            let exec = try RecordingExecutor(account: h.account, cache: store)
            let blockerStarted = SignalCounter()
            let releaseBlocker = SignalCounter()
            defer { releaseBlocker.signal() }
            exec.onCacheWrite = { eff in
                if case .putMachine(let m)? = eff.kind, m.machineID == "blocker" {
                    blockerStarted.signal()
                    try? await releaseBlocker.wait(atLeast: 1)
                }
            }

            let host = try CoreHost.singleCore(
                store: MemorySecurityStoreV4(),
                http: HTTP(),
                allowPlainHttp: true,
                screens: CoreScreens(),
                defaults: h.defaults
            )
            try await withAsyncCleanup({
                releaseBlocker.signal()
                await host.closeAsync()
            }) {
                await host.attachAccount(
                    executor: exec,
                    account: h.account,
                    defaults: ScopeDefaults(h.defaults, scope: [h.account.server, h.account.deviceId]),
                    pendingStore: h.pending.scoped(),
                    sharedFileStore: SharedFileStore(root: h.root.appending(path: "sf"))
                )

                // Enqueue a blocking cache write followed by setSessionOpen("s1", open: true).
                await host.processEffectBatchForTesting([
                    PBCoreEffect.with { $0.storage.cacheWrite.putMachine = .with { $0.machineID = "blocker"; $0.raw = Data("m".utf8) } },
                    PBCoreEffect.with { $0.storage.cacheWrite.setSessionOpen = .with { $0.sessionID = "s1"; $0.open = true } },
                ])
                try await blockerStarted.wait(atLeast: 1)

                // While setSessionOpen("s1", true) is still queued on cacheChain, run LRU trim.
                await store.trimEventsNow()

                // s1 MUST be protected; s2 (closed) is evicted to bring total under 150.
                #expect(try await store.eventPage(sessionId: "s1", afterSeq: 0) == [payload100])
                #expect(try await store.blob(name: "snapshot/s1") == Data("snap-s1".utf8))
                #expect(try await store.eventPage(sessionId: "s2", afterSeq: 0).isEmpty)

                // Unblock cacheChain so setSessionOpen("s1", true) commits, then verify closing s1 allows eviction.
                releaseBlocker.signal()
                await host.cacheChain.drain()

                await host.processEffectBatchForTesting([
                    PBCoreEffect.with { $0.storage.cacheWrite.setSessionOpen = .with { $0.sessionID = "s1"; $0.open = false } },
                ])
                await host.cacheChain.drain()
                clock.advance(10)
                await store.putEvents(sessionId: "s3", rows: [CachedEventRow(seq: 1, raw: payload100)])
                _ = try await store.newestEvents(sessionId: "s3")
                await store.trimEventsNow()
                #expect(try await store.eventPage(sessionId: "s1", afterSeq: 0).isEmpty)
                #expect(try await store.eventPage(sessionId: "s3", afterSeq: 0) == [payload100])
            }
        }
    }

    @Test func securityLifecycleCallbacksExecuteInStrictFIFOOrder() async throws {
        let screens = await MainActor.run { CoreScreens() }
        let firstStarted = SignalCounter()
        let releaseFirst = SignalCounter()
        let order = OSAllocatedUnfairLock<[String]>(initialState: [])

        let host = try CoreHost.singleCore(
            store: MemorySecurityStoreV4(),
            http: HTTP(),
            allowPlainHttp: true,
            screens: screens,
            callbacks: CoreHost.SecurityHostCallbacks(
                onUnregisterPushOnExit: { _ in
                    order.withLock { $0.append("unregister") }
                },
                onClearAccountCaches: { _ in
                    order.withLock { $0.append("clear") }
                },
                onAccountRuntimeChanged: { _ in
                    order.withLock { $0.append("runtime") }
                },
                onPersistLastServer: { _ in
                    order.withLock { $0.append("persist:start") }
                    firstStarted.signal()
                    try? await releaseFirst.wait(atLeast: 1)
                    order.withLock { $0.append("persist:end") }
                }
            )
        )
        try await withAsyncCleanup({ await host.closeAsync() }) {
            await host.processEffectBatchForTesting([
                PBCoreEffect.with { $0.security.persistLastServer.server = "https://example.com" },
                PBCoreEffect.with { $0.security.unregisterPushOnExit.opID = 1 },
                PBCoreEffect.with { $0.security.clearAccountCaches_p.opID = 2 },
                PBCoreEffect.with { $0.security.accountRuntimeChanged.active = false },
            ])
            try await firstStarted.wait(atLeast: 1)
            // Later callbacks must wait until the earlier callback finishes.
            #expect(order.withLock { $0 } == ["persist:start"])
            releaseFirst.signal()
            await host.securityCallbacksIdleForTesting()
            #expect(order.withLock { $0 } == ["persist:start", "persist:end", "unregister", "clear", "runtime"])
        }
    }

    @Test func detachAccountAndCloseReleaseNavigationHandlers() async throws {
        final class Sentinel: Sendable {}
        let screens = await MainActor.run { CoreScreens() }
        let host = try CoreHost.singleCore(
            store: MemorySecurityStoreV4(),
            http: HTTP(),
            allowPlainHttp: true,
            screens: screens
        )
        await withAsyncCleanup({ await host.closeAsync() }) {
            weak var weakNav1: Sentinel?
            weak var weakSched1: Sentinel?
            do {
                let s1 = Sentinel()
                let s2 = Sentinel()
                weakNav1 = s1
                weakSched1 = s2
                await host.setNavigateHandler { _ in _ = s1 }
                await host.setScheduleNavigateHandler { _ in _ = s2 }
            }
            #expect(weakNav1 != nil)
            #expect(weakSched1 != nil)

            await host.detachAccount()
            #expect(weakNav1 == nil)
            #expect(weakSched1 == nil)

            weak var weakNav2: Sentinel?
            weak var weakSched2: Sentinel?
            do {
                let s1 = Sentinel()
                let s2 = Sentinel()
                weakNav2 = s1
                weakSched2 = s2
                await host.setNavigateHandler { _ in _ = s1 }
                await host.setScheduleNavigateHandler { _ in _ = s2 }
            }
            #expect(weakNav2 != nil)
            #expect(weakSched2 != nil)

            await host.closeAsync()
            #expect(weakNav2 == nil)
            #expect(weakSched2 == nil)
        }
    }

    @Test func persistClientPrefsLeavesUnspecifiedFieldsAsTheyAre() async throws {
        defer { DS.setPalette(.defaultPalette) }
        try await withHarness { h in
            try await h.activateSyntheticAccount()
            h.settings.update {
                $0.theme = .dark
                $0.palette = .green
                $0.runningSend = .queue
            }
            #expect(h.settings.settings == LocalSettings(theme: .dark, palette: .green, runningSend: .queue))

            await h.model.coreHost.processEffectBatchForTesting([
                PBCoreEffect.with {
                    $0.storage.persistClientPrefs = .with {
                        $0.theme = .unspecified
                        $0.palette = .unspecified
                        $0.runningSendMode = .unspecified
                    }
                },
            ])
            #expect(h.settings.settings == LocalSettings(theme: .dark, palette: .green, runningSend: .queue))

            await h.model.coreHost.processEffectBatchForTesting([
                PBCoreEffect.with {
                    $0.storage.persistClientPrefs = .with {
                        $0.theme = .light
                    }
                },
            ])
            #expect(h.settings.settings == LocalSettings(theme: .light, palette: .green, runningSend: .queue))

            await h.model.coreHost.processEffectBatchForTesting([
                PBCoreEffect.with {
                    $0.storage.persistClientPrefs = .with {
                        $0.palette = .wine
                    }
                },
            ])
            #expect(h.settings.settings == LocalSettings(theme: .light, palette: .wine, runningSend: .queue))
            #expect(DS.palette == .wine)

            await h.model.coreHost.processEffectBatchForTesting([
                PBCoreEffect.with { $0.storage.persistClientPrefs.runningSendMode = .steer },
            ])
            #expect(h.settings.settings == LocalSettings(theme: .light, palette: .wine, runningSend: .steer))
        }
    }

    @Test func logoutSerializesBehindInFlightOpenCacheAndLeavesNoLeakedFiles() async throws {
        try await withHarness { h in
            let trace = OSAllocatedUnfairLock<[String]>(initialState: [])
            let openEntered = SignalCounter()
            let releaseOpen = DispatchSemaphore(value: 0)
            let cacheRoot = h.root.appending(path: "cache")

            h.openCache = { root, acct in
                trace.withLock { $0.append("openCache:enter") }
                openEntered.signal()
                releaseOpen.wait()
                let store = try CipherStore.open(
                    root: root,
                    account: CipherStore.accountKey(server: acct.server, deviceId: acct.deviceId)
                )
                trace.withLock { $0.append("openCache:exit") }
                return store
            }
            h.erase = { storage in
                trace.withLock { $0.append("erase:start") }
                try LocalAccountData.erase(
                    vault: storage.vault,
                    cacheRoot: storage.cacheRoot,
                    sharedFiles: storage.sharedFileRoot,
                    pending: storage.pending,
                    connQualityFiles: storage.connQualityFiles
                )
                trace.withLock { $0.append("erase:done") }
            }

            let model = h.makeModel()
            try await withAsyncCleanup({ await model.closeAsyncForTest() }) {
                model.setForeground(true)
                try await h.awaitLoaded(model)
                let host = model.coreHost
                await host.lifecycleIdleForTesting()

                // Start account activation, which blocks inside openCache.
                await host.processEffectBatchForTesting([
                    PBCoreEffect.with {
                        $0.security.accountRuntimeChanged = .with {
                            $0.active = true
                            $0.removed = false
                            $0.server = h.account.server
                            $0.deviceID = h.account.deviceId
                            $0.accountID = h.account.accountId
                        }
                    }
                ])
                try await openEntered.wait(atLeast: 1)

                // Invoke logout concurrently while openCache is suspended.
                let logoutTask = Task { @MainActor in
                    await model.logout()
                }
                await Task.yield()
                // erase must NOT start before openCache finishes and runtime work exits.
                #expect(!trace.withLock { $0.contains("erase:start") })

                releaseOpen.signal()
                await logoutTask.value

                let events = trace.withLock { $0 }
                #expect(events == ["openCache:enter", "openCache:exit", "erase:start", "erase:done"])
                #expect(model.context == nil)
                #expect(model.imageCache == nil)
                #expect(!FileManager.default.fileExists(atPath: cacheRoot.path))
            }
        }
    }

    @Test func coreHostClockTickerDoesNotRetainHostAcrossSleep() async throws {
        let sleeperEntered = SignalCounter()
        let releaseSleeper = SignalCounter()
        let sleeper: Sleeper = { _ in
            sleeperEntered.signal()
            try? await releaseSleeper.wait(atLeast: 1)
        }

        let screens = await MainActor.run { CoreScreens() }
        let suite = "ra-clock-weak-\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }

        weak var weakHost: CoreHost?
        do {
            let host = try CoreHost.singleCore(
                store: MemorySecurityStoreV4(),
                http: HTTP(),
                allowPlainHttp: true,
                screens: screens,
                defaults: defaults,
                sleep: sleeper
            )
            weakHost = host
            await host.startClockTicker()
            try await sleeperEntered.wait(atLeast: 1)
        }

        // Once the external strong reference drops, CoreHost deallocates even while sleeper is suspended.
        #expect(weakHost == nil)
        releaseSleeper.signal()
    }

    @Test func closedScreensDoNotFetchCoreViewsOnSubsequentRenders() async throws {
        let screens = CoreScreens()
        let suite = "ra-screen-close-\(UUID().uuidString)"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }

        let host = try CoreHost.singleCore(
            store: MemorySecurityStoreV4(),
            http: HTTP(),
            allowPlainHttp: true,
            screens: screens,
            defaults: defaults
        )
        try await withAsyncCleanup({ await host.closeAsync() }) {
            // Open every tracked screen once.
            await host.showNewSession(projectKey: "proj-1")
            await host.openMachineSettings(machineID: "m1")
            await host.openQuota(machineID: "m1")
            await host.openUsageScreen(machineID: "m1")
            await host.openDevices()
            _ = await host.openClientDetail(deviceID: "dev-1")
            await host.handoffAction(.open)
            await host.openScheduleList(true)

            // Close every screen cleanly.
            await host.hideNewSession(projectKey: "proj-1")
            await host.closeMachineSettings(machineID: "m1")
            await host.closeQuota(machineID: "m1")
            await host.closeUsageScreen(machineID: "m1")
            await host.closeDevices()
            await host.closeClientDetail(deviceID: "dev-1")
            await host.closeHandoff()
            await host.openScheduleList(false)

            // Reset fetch counters and fire a broadcast render for all lazy/active targets.
            await host.resetViewFetchCountsForTesting()
            await host.renderTargets([
                .newSession, .attachmentDraft, .machineSettings, .quota,
                .usage, .devices, .clientDetail, .handoff, .schedules,
            ], fromRender: true)

            #expect(await host.viewFetchCountForTesting(.newSession) == 0)
            #expect(await host.viewFetchCountForTesting(.machineSettings) == 0)
            #expect(await host.viewFetchCountForTesting(.quota) == 0)
            #expect(await host.viewFetchCountForTesting(.usageView) == 0)
            #expect(await host.viewFetchCountForTesting(.devices) == 0)
            #expect(await host.viewFetchCountForTesting(.clientDetail) == 0)
            #expect(await host.viewFetchCountForTesting(.handoff) == 0)
            #expect(await host.viewFetchCountForTesting(.schedules) == 0)
        }
    }

    @Test func coreScreensKeyedObservationIsolatesSessionsByKey() {
        let screens = CoreScreens()
        let invalidations = OSAllocatedUnfairLock<Int>(initialState: 0)
        let draftInvalidations = OSAllocatedUnfairLock<Int>(initialState: 0)

        withObservationTracking {
            _ = screens.sessions["A"]
        } onChange: {
            invalidations.withLock { $0 += 1 }
        }
        withObservationTracking {
            _ = screens.sessionDrafts["A"]
        } onChange: {
            draftInvalidations.withLock { $0 += 1 }
        }

        // Updating session "B" must NOT invalidate observers of session "A".
        screens.sessions["B"] = .with { $0.sessionID = "B" }
        screens.sessionDrafts["B"] = .with { $0.text = "hello B" }
        #expect(invalidations.withLock { $0 } == 0)
        #expect(draftInvalidations.withLock { $0 } == 0)

        // Updating session "A" MUST invalidate observers of session "A".
        screens.sessions["A"] = .with { $0.sessionID = "A" }
        screens.sessionDrafts["A"] = .with { $0.text = "hello A" }
        #expect(invalidations.withLock { $0 } == 1)
        #expect(draftInvalidations.withLock { $0 } == 1)
    }

    @Test func usageCachePersistsInCipherStoreAndMigratesLegacyUserDefaultsOnce() async throws {
        let root = FileManager.default.temporaryDirectory.appending(path: "ra-usage-cache-\(UUID().uuidString)", directoryHint: .isDirectory)
        let suite = "ra-usage-cache-\(UUID().uuidString)"
        let ud = UserDefaults(suiteName: suite)!
        defer {
            try? FileManager.default.removeItem(at: root)
            ud.removePersistentDomain(forName: suite)
        }

        let account = Account(server: "http://127.0.0.1:1", deviceId: "dev-usage-1", accountId: "acct-usage-1")
        let cache = try CipherStore.open(
            root: root,
            account: CipherStore.accountKey(server: account.server, deviceId: account.deviceId)
        )
        let remote = try Remote(account: account, http: HTTP(), cache: cache, allowPlainHttp: true)
        let screens = CoreScreens()
        let scopeDefaults = ScopeDefaults(ud, scope: [account.server, account.deviceId])
        let legacyRaw = Data([0xde, 0xad, 0xbe, 0xef])
        scopeDefaults.saveUsageCache(machineID: "m1", preset: .sevenDays, raw: legacyRaw)
        #expect(scopeDefaults.loadUsageCache(machineID: "m1").count == 1)

        let host = try CoreHost.singleCore(
            store: MemorySecurityStoreV4(),
            http: HTTP(),
            allowPlainHttp: true,
            screens: screens,
            defaults: ud
        )
        try await withAsyncCleanup({
            await host.closeAsync()
            try? cache.close()
        }) {
            await host.attachAccount(
                executor: remote,
                account: account,
                defaults: scopeDefaults,
                pendingStore: PendingStore.ephemeral().scoped(),
                sharedFileStore: SharedFileStore(root: root.appending(path: "sf"))
            )

            let loaded = OSAllocatedUnfairLock<[(PBUsageRangePreset, Data)]>(initialState: [])
            await host.setDebugEventObserver { ev in
                if case .settings(let s)? = ev.domain, case .usageCacheLoaded(let u)? = s.event {
                    loaded.withLock { $0.append((u.preset, u.rawSnapshot)) }
                }
            }
            defer { Task { await host.setDebugEventObserver(nil) } }

            // 1. Hydrating migrates legacy UserDefaults entry into CipherStore and deletes legacy key.
            await host.processEffectBatchForTesting([
                .with {
                    $0.storage.usageCacheRequest = .with {
                        $0.machineID = "m1"
                        $0.deleteCache = false
                    }
                }
            ])
            await host.cacheChain.drain()

            #expect(scopeDefaults.loadUsageCache(machineID: "m1").isEmpty)
            let migrated = try await remote.readUsageCacheBlobs("m1")
            #expect(migrated.count == 1 && migrated[0].preset == .sevenDays && migrated[0].raw == legacyRaw)
            #expect(loaded.withLock { $0.count == 1 && $0[0].0 == .sevenDays && $0[0].1 == legacyRaw })

            // 2. Writing a new preset stores ONLY in CipherStore, never in UserDefaults.
            let fresh30 = Data([0x11, 0x22, 0x33])
            await host.processEffectBatchForTesting([
                .with {
                    $0.storage.usageCacheWrite = .with {
                        $0.machineID = "m1"
                        $0.preset = .thirtyDays
                        $0.rawSnapshot = fresh30
                    }
                }
            ])
            await host.cacheChain.drain()

            #expect(scopeDefaults.loadUsageCache(machineID: "m1").isEmpty)
            let allBlobs = try await remote.readUsageCacheBlobs("m1")
            #expect(allBlobs.count == 2)
            #expect(allBlobs.first(where: { $0.preset == .thirtyDays })?.raw == fresh30)

            // 3. Removing machine from CipherStore deletes usage cache blobs as well.
            await cache.removeMachine(id: "m1")
            #expect(try await remote.readUsageCacheBlobs("m1").isEmpty)
        }
    }
}

@Suite(.timeLimit(.minutes(1))) struct StorageQueuePriorityTests {
    private func verifyDrainEscalation(
        enqueue: @escaping @Sendable (@escaping @Sendable () async -> Void) -> Void,
        drain: @escaping @Sendable () async -> Void,
        setOnDrainWait: @escaping @Sendable ((@Sendable () -> Void)?) -> Void
    ) async throws {
        let recorded = OSAllocatedUnfairLock<[(name: String, priority: TaskPriority)]>(initialState: [])

        // 1. Without a drainer, operations run at .utility.
        let op0Done = SignalCounter()
        enqueue {
            recorded.withLock { $0.append(("op0", Task.currentPriority)) }
            op0Done.signal()
        }
        try await op0Done.wait(atLeast: 1)
        // Wait for op0's post-op bookkeeping to mark the queue idle before starting the next phase.
        await Task.detached(priority: .utility) { await drain() }.value

        // 2. While a .high caller waits in drain(), remaining queued operations and follow-up
        //    operations enqueued during completion run at the escalated priority in strict FIFO order.
        let op1Started = SignalCounter()
        let releaseOp1 = SignalCounter()
        enqueue {
            recorded.withLock { $0.append(("op1", Task.currentPriority)) }
            op1Started.signal()
            try? await releaseOp1.wait(atLeast: 1)
        }
        try await op1Started.wait(atLeast: 1)

        enqueue {
            recorded.withLock { $0.append(("op2", Task.currentPriority)) }
            enqueue {
                recorded.withLock { $0.append(("op3", Task.currentPriority)) }
            }
        }

        setOnDrainWait { releaseOp1.signal() }
        defer { setOnDrainWait(nil) }
        let drainTask = Task.detached(priority: .high) {
            await drain()
        }
        await drainTask.value
        setOnDrainWait(nil)

        // 3. Once idle and drain() has returned, subsequent work restores .utility priority.
        let op4Done = SignalCounter()
        enqueue {
            recorded.withLock { $0.append(("op4", Task.currentPriority)) }
            op4Done.signal()
        }
        try await op4Done.wait(atLeast: 1)
        await Task.detached(priority: .utility) { await drain() }.value

        let entries = recorded.withLock { $0 }
        #expect(entries.map(\.name) == ["op0", "op1", "op2", "op3", "op4"])
        #expect(entries[0].priority == .utility)
        #expect(entries[1].priority == .utility)
        #expect(entries[2].priority >= .high)
        #expect(entries[3].priority >= .high)
        #expect(entries[4].priority == .utility)
    }

    @Test func draftStorageQueueEscalatesRemainingWorkWhileDrainWaitsAndRestoresUtilityWhenIdle() async throws {
        let queue = DraftStorageQueue()
        try await verifyDrainEscalation(
            enqueue: { queue.enqueue($0) },
            drain: { await queue.drain() },
            setOnDrainWait: { queue.setOnDrainWaitForTesting($0) }
        )
    }

    @Test func sharedFileStorageQueueEscalatesRemainingWorkWhileDrainWaitsAndRestoresUtilityWhenIdle() async throws {
        let queue = SharedFileStorageQueue()
        try await verifyDrainEscalation(
            enqueue: { queue.enqueue($0) },
            drain: { await queue.drain() },
            setOnDrainWait: { queue.setOnDrainWaitForTesting($0) }
        )
    }

    @Test func drainEscalatesCurrentlyRunningOperation() async throws {
        guard #available(iOS 26.0, *) else {
            return
        }
        let queue = PriorityEscalatingSerialQueue()
        let opStarted = SignalCounter()
        let escalated = SignalCounter()
        let recorded = OSAllocatedUnfairLock<(before: TaskPriority?, callbackNew: TaskPriority?, after: TaskPriority?)>(
            initialState: (nil, nil, nil)
        )

        queue.enqueue {
            let before = Task.currentPriority
            recorded.withLock { $0.before = before }
            try? await withTaskPriorityEscalationHandler {
                opStarted.signal()
                try await escalated.wait(atLeast: 1)
                let after = Task.currentPriority
                recorded.withLock { $0.after = after }
            } onPriorityEscalated: { _, newPriority in
                if newPriority >= .high {
                    recorded.withLock { $0.callbackNew = newPriority }
                    escalated.signal()
                }
            }
        }

        try await opStarted.wait(atLeast: 1)
        let drainTask = Task.detached(priority: .high) {
            await queue.drain()
        }
        await drainTask.value

        let result = recorded.withLock { $0 }
        #expect(result.before == .utility)
        #expect((result.callbackNew ?? .background) >= .high)
        #expect((result.after ?? .background) >= .high)
    }

    @Test func concurrentDrainersUseHighestCallerPriorityAndRestoreUtilityWhenIdle() async throws {
        let queue = PriorityEscalatingSerialQueue()
        let op1Started = SignalCounter()
        let releaseOp1 = SignalCounter()
        let drainersRegistered = SignalCounter()
        let recorded = OSAllocatedUnfairLock<[(name: String, priority: TaskPriority)]>(initialState: [])

        queue.enqueue {
            recorded.withLock { $0.append(("op1", Task.currentPriority)) }
            op1Started.signal()
            try? await releaseOp1.wait(atLeast: 1)
        }
        try await op1Started.wait(atLeast: 1)

        queue.enqueue {
            recorded.withLock { $0.append(("op2", Task.currentPriority)) }
        }

        queue.setOnDrainWaitForTesting { drainersRegistered.signal() }
        defer { queue.setOnDrainWaitForTesting(nil) }

        let mediumDrain = Task.detached(priority: .medium) { await queue.drain() }
        let highDrain = Task.detached(priority: .high) { await queue.drain() }
        try await drainersRegistered.wait(atLeast: 2)
        releaseOp1.signal()

        await mediumDrain.value
        await highDrain.value
        queue.setOnDrainWaitForTesting(nil)

        let op3Done = SignalCounter()
        queue.enqueue {
            recorded.withLock { $0.append(("op3", Task.currentPriority)) }
            op3Done.signal()
        }
        try await op3Done.wait(atLeast: 1)
        await Task.detached(priority: .utility) { await queue.drain() }.value

        let entries = recorded.withLock { $0 }
        #expect(entries.map(\.name) == ["op1", "op2", "op3"])
        #expect(entries[0].priority == .utility)
        #expect(entries[1].priority >= .high)
        #expect(entries[2].priority == .utility)
    }
}
