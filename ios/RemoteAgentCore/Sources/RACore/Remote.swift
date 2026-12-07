// Transport & Security Gate executor for iOS.
// Sync state (connection machine, directory/paging, event buffers/LRU, live polling,
// prefs CAS, command retries/outcome classification, login/token refresh) lives in Go `clientcore`.
// `Remote` provides WebSocket stream frames, DirectExecutor bypass, CipherCache I/O,
// and SecurityExecutor unary byte-pipe execution.
import Foundation
import RAProto
import SwiftProtobuf
import os

public let projectPrefsID = "project-prefs"

private let streamFrameBytes = 2 << 20

public struct SavedLogin: Codable, Equatable, Sendable, CustomStringConvertible, CustomDebugStringConvertible, CustomReflectable {
    public var token: String
    public var expiresMs: Int64
    public init(token: String, expiresMs: Int64) {
        self.token = token
        self.expiresMs = expiresMs
    }
    public var description: String { "SavedLogin(expiresMs=\(expiresMs))" }
    public var debugDescription: String { description }
    public var customMirror: Mirror { Mirror(self, children: ["expiresMs": expiresMs]) }
}

/// A step that took longer than it was given.
struct TimedOut: Error {}

/// Runs `body`, giving up after `ms`: it is cancelled then, and `TimedOut` thrown.
func withTimeout<T: Sendable>(
    _ ms: Int64, sleep: @escaping Sleeper, _ body: @escaping @Sendable () async throws -> T
) async throws -> T {
    try await withThrowingTaskGroup(of: T.self) { group in
        group.addTask { try await body() }
        group.addTask {
            try await sleep(ms)
            throw TimedOut()
        }
        defer { group.cancelAll() }
        return try await group.next()!
    }
}

public final actor Remote {
    // MARK: - Types

    final class StreamLeg: @unchecked Sendable {
        let legId: UInt64
        let socket: any FrameStream
        var receiveTask: Task<Void, Never>?
        var processTask: Task<Void, Never>?
        var signalTask: Task<Void, Never>?
        var queue: AsyncStream<Data>.Continuation?
        var signalQueue: AsyncStream<Data>.Continuation?
        private let flags = OSAllocatedUnfairLock(initialState: (closed: false, overflowed: false))
        var closed: Bool {
            get { flags.withLock { $0.closed } }
            set { flags.withLock { $0.closed = newValue } }
        }
        var overflowed: Bool {
            get { flags.withLock { $0.overflowed } }
            set { flags.withLock { $0.overflowed = newValue } }
        }
        init(legId: UInt64, socket: any FrameStream) {
            self.legId = legId
            self.socket = socket
        }

        func stop() {
            closed = true
            queue?.finish()
            queue = nil
            signalQueue?.finish()
            signalQueue = nil
            receiveTask?.cancel()
            receiveTask = nil
            processTask?.cancel()
            processTask = nil
            signalTask?.cancel()
            signalTask = nil
            socket.cancel()
        }
    }

    public struct StreamCallbacks: Sendable {
        public let onRawFrame: @Sendable (UInt64, Data) async -> Void
        public let onClosed: @Sendable (PBCoreStreamClosedEvent) async -> Void
        public init(
            onRawFrame: @escaping @Sendable (UInt64, Data) async -> Void,
            onClosed: @escaping @Sendable (PBCoreStreamClosedEvent) async -> Void
        ) {
            self.onRawFrame = onRawFrame
            self.onClosed = onClosed
        }
    }

    // MARK: - Properties

    public nonisolated let account: Account
    nonisolated let cache: (any CipherCache)?
    public nonisolated let securityStore: any SecurityStoreV4
    public nonisolated let securityExecutor: SecurityExecutor
    private nonisolated let closedLock = OSAllocatedUnfairLock(initialState: false)
    nonisolated var isClosedFlag: Bool { closedLock.withLock { $0 } }
    nonisolated let directPreferences: any DirectPreferenceStore
    public nonisolated let directServerHost: String
    public nonisolated let directConfiguredStun: String
    public nonisolated let directSupported: Bool
    nonisolated let directExecutor: DirectExecutor
    nonisolated let activeTerminals = ActiveTerminalRegistry()
    private nonisolated let imageWaiters = OSAllocatedUnfairLock<(waiters: [UInt64: ContinuationWaiter<PBSessionImageLoadedEffect>], nextOpId: UInt64)>(initialState: ([:], 1))

    nonisolated let deviceLink: Link

    private let frameQueue: Int
    private let frameQueueBytes: Int

    var closed = false

    // Stream executor state (keyed by Core's leg_id)
    private var streamLegs: [UInt64: StreamLeg] = [:]

    // Hooks installed by CoreHost so Core receives executor events and drives direct transport.
    var hostHooks: CoreHooks?
    public struct CoreHooks: Sendable {
        public var onRefreshDevices: @Sendable () async -> Void
        public var onCoreEvent: @Sendable (PBCoreEvent) async -> Void
        public var onClose: (@Sendable () -> Void)?
        public init(
            onRefreshDevices: @escaping @Sendable () async -> Void,
            onCoreEvent: @escaping @Sendable (PBCoreEvent) async -> Void = { _ in },
            onClose: (@Sendable () -> Void)? = nil
        ) {
            self.onRefreshDevices = onRefreshDevices
            self.onCoreEvent = onCoreEvent
            self.onClose = onClose
        }
    }

    // MARK: - Init

    public init(
        account: Account,
        http: HTTP,
        cache: (any CipherCache)? = nil,
        sleep: @escaping Sleeper = realSleep,
        frameQueue: Int = 1024,
        frameQueueBytes: Int = 32 << 20,
        securityStore: (any SecurityStoreV4)? = nil,
        securityExecutor: SecurityExecutor? = nil,
        allowPlainHttp: Bool = false,
        monotonic: (@Sendable () -> Int64)? = nil,
        rtc: (any RtcFactory)? = nil,
        directPreferences: any DirectPreferenceStore = UserDefaultsDirectPreferences(),
        directStun: [String]? = nil
    ) throws {
        try self.init(
            account: account,
            http: http,
            cache: cache,
            sleep: sleep,
            frameQueue: frameQueue,
            frameQueueBytes: frameQueueBytes,
            securityStore: securityStore,
            securityExecutor: securityExecutor,
            allowPlainHttp: allowPlainHttp,
            monotonic: monotonic,
            rtc: rtc,
            directPreferences: directPreferences,
            directStun: directStun,
            relayPath: nil
        )
    }

    init(
        account: Account,
        http: HTTP,
        cache: (any CipherCache)? = nil,
        sleep: @escaping Sleeper = realSleep,
        frameQueue: Int = 1024,
        frameQueueBytes: Int = 32 << 20,
        securityStore: (any SecurityStoreV4)? = nil,
        securityExecutor: SecurityExecutor? = nil,
        allowPlainHttp: Bool = false,
        monotonic: (@Sendable () -> Int64)? = nil,
        rtc: (any RtcFactory)? = nil,
        directPreferences: any DirectPreferenceStore = UserDefaultsDirectPreferences(),
        directStun: [String]? = nil,
        relayPath: (any Path)?
    ) throws {
        self.account = account
        self.directPreferences = directPreferences
        if let overrideStun = directStun {
            self.directServerHost = ""
            self.directConfiguredStun = overrideStun.joined(separator: ",")
        } else {
            self.directServerHost = URL(string: account.server)?.host ?? ""
            self.directConfiguredStun = ""
        }
        self.directSupported = rtc != nil
        let store = securityStore ?? MemorySecurityStoreV4()
        self.securityStore = store
        self.cache = cache
        self.frameQueue = frameQueue
        self.frameQueueBytes = frameQueueBytes
        let builtOrigin = try RelayOrigin(server: account.server)
        let holder = WeakRemote()
        let eventChain = SerialChain()
        self.securityExecutor = securityExecutor ?? SecurityExecutor(
            store: store,
            http: http,
            allowPlainHttp: allowPlainHttp,
            defaultServer: builtOrigin.server,
            defaultDeviceId: account.deviceId,
            emit: { ev in
                await holder.remote?.emitCoreEvent(ev)
            }
        )
        directExecutor = DirectExecutor(
            emit: { ev in
                eventChain.run {
                    await holder.remote?.emitCoreEvent(ev)
                }
            },
            factory: rtc,
            monotonic: {
                if let monotonic {
                    return Double(monotonic())
                }
                return Double(DispatchTime.now().uptimeNanoseconds) / 1e6
            }
        )
        deviceLink = Link(relay: relayPath ?? RelayPath(origin: builtOrigin, http: http, sleep: sleep))
        holder.remote = self
    }

    // MARK: - Wiring with CoreHost

    public func installCoreHooks(_ hooks: CoreHooks) {
        self.hostHooks = hooks
    }

    func emitCoreEvent(_ ev: PBCoreEvent) async {
        guard !closed else { return }
        if let onCore = hostHooks?.onCoreEvent {
            await onCore(ev)
        }
    }

    // MARK: - Stream Executor (OpenStreamEffect / CloseStreamEffect)

    public func openStream(legId: UInt64, helloFrame: Data, callbacks: StreamCallbacks) {
        closeStream(legId: legId)
        guard !closed, !isClosedFlag else { return }
        guard !helloFrame.isEmpty else {
            Task {
                var closed = PBCoreStreamClosedEvent()
                closed.legID = legId
                closed.reason = .transportError
                closed.diagnosticDetail = "missing_hello_frame"
                await callbacks.onClosed(closed)
            }
            return
        }
        let socket = deviceLink.relay.openStream("/v1/stream", hello: helloFrame)
        let leg = StreamLeg(legId: legId, socket: socket)
        streamLegs[legId] = leg

        let (frames, queue) = AsyncStream<Data>.makeStream(
            bufferingPolicy: .bufferingOldest(max(frameQueue, 1)))
        leg.queue = queue
        let budget = StreamByteBudget(limit: frameQueueBytes)

        let (signalFrames, signalQueue) = AsyncStream<Data>.makeStream(
            bufferingPolicy: .bufferingOldest(64))
        leg.signalQueue = signalQueue
        let signalBudget = StreamByteBudget(limit: 4 << 20)

        leg.receiveTask = Task.detached {
            while let bytes = try? await socket.receive() {
                if isDirectSignalServerFrame(bytes) {
                    if signalBudget.reserve(bytes.count) {
                        if case .dropped = signalQueue.yield(bytes) {
                            signalBudget.release(bytes.count)
                        }
                    }
                    continue
                }
                guard bytes.count <= streamFrameBytes, budget.reserve(bytes.count) else {
                    leg.overflowed = true
                    socket.cancel()
                    break
                }
                if case .dropped = queue.yield(bytes) {
                    budget.release(bytes.count)
                    leg.overflowed = true
                    socket.cancel()
                    break
                }
            }
            queue.finish()
            signalQueue.finish()
        }

        let closedFlag = self.closedLock
        leg.signalTask = Task.detached {
            for await bytes in signalFrames {
                defer { signalBudget.release(bytes.count) }
                guard !closedFlag.withLock({ $0 }), !leg.closed else { break }
                await callbacks.onRawFrame(legId, bytes)
            }
        }

        leg.processTask = Task { [weak self] in
            guard let self else { return }
            await self.processStream(
                legId: legId,
                frames: frames,
                budget: budget,
                callbacks: callbacks
            )
        }
    }

    public func closeStream(legId: UInt64) {
        guard let leg = streamLegs.removeValue(forKey: legId) else { return }
        directExecutor.detachLeg(leg.socket)
        leg.stop()
    }

    private func processStream(
        legId: UInt64,
        frames: AsyncStream<Data>,
        budget: StreamByteBudget,
        callbacks: StreamCallbacks
    ) async {
        guard let leg = streamLegs[legId] else { return }
        if await leg.socket.opened(), !closed, !leg.closed, streamLegs[legId] === leg {
            directExecutor.attachLeg(leg.socket)
        }
        for await bytes in frames {
            defer { budget.release(bytes.count) }
            guard !closed, !leg.closed, !leg.overflowed, streamLegs[legId] === leg else { break }
            await callbacks.onRawFrame(legId, bytes)
        }
        leg.signalQueue?.finish()
        leg.signalQueue = nil
        leg.signalTask?.cancel()
        leg.signalTask = nil
        leg.socket.cancel()
        directExecutor.detachLeg(leg.socket)
        guard streamLegs[legId] === leg else { return }
        streamLegs.removeValue(forKey: legId)
        let end = await leg.socket.ended()
        guard !closed && !leg.closed else { return }
        var closedEvent = PBCoreStreamClosedEvent()
        closedEvent.legID = legId
        if let code = end.closeCode, code > 0 {
            closedEvent.wsCloseCode = UInt32(code)
        }
        if leg.overflowed {
            closedEvent.reason = .backlogOverflow
            closedEvent.diagnosticDetail = "stream_overflow"
        } else if end.closeCode == policyViolation {
            closedEvent.reason = .policyViolation
        } else if let err = end.error {
            switch networkFailure(err) {
            case .unresolved?:
                closedEvent.reason = .unresolvedHost
            case .timedOut?:
                closedEvent.reason = .timeout
            default:
                closedEvent.reason = .transportError
            }
            closedEvent.diagnosticDetail = coreErrorDetail(err)
        } else {
            closedEvent.reason = .disconnected
        }
        await callbacks.onClosed(closedEvent)
    }

    public nonisolated func handleSessionImageLoaded(_ eff: PBSessionImageLoadedEffect) {
        let waiter = imageWaiters.withLock { $0.waiters.removeValue(forKey: eff.opID) }
        waiter?.resolve(.success(eff))
    }

    func fetchSessionImageViaCore(
        sessionId: String,
        imageId: String,
        cachedEnvelope: Data?,
        machineId: String,
        shellStatus: PBSessionImageLoadStatus = .unspecified,
        shellErrorCode: String = "",
        shellErrorReason: String = ""
    ) async throws -> PBSessionImageLoadedEffect {
        let waiter = ContinuationWaiter<PBSessionImageLoadedEffect>()
        let opId = imageWaiters.withLock { s -> UInt64 in
            let id = s.nextOpId
            s.nextOpId &+= 1
            s.waiters[id] = waiter
            return id
        }
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { cont in
                guard waiter.install(cont) else { return }
                if closedLock.withLock({ $0 }) {
                    _ = imageWaiters.withLock { $0.waiters.removeValue(forKey: opId) }
                    waiter.resolve(.failure(CancellationError()))
                    return
                }
                Task { [weak self] in
                    guard let self else { return }
                    await self.emitCoreEvent(PBCoreEvent.with {
                        $0.media.sessionFetchImage = .with {
                            $0.opID = opId
                            $0.sessionID = sessionId
                            $0.imageID = imageId
                            $0.machineID = machineId
                            if let cachedEnvelope, !cachedEnvelope.isEmpty {
                                $0.cachedEnvelope = cachedEnvelope
                            }
                            if shellStatus != .unspecified {
                                $0.shellStatus = shellStatus
                                $0.shellErrorCode = shellErrorCode
                                $0.shellErrorReason = shellErrorReason
                            }
                        }
                    })
                }
            }
        } onCancel: {
            let w = imageWaiters.withLock { $0.waiters.removeValue(forKey: opId) }
            w?.resolve(.failure(CancellationError()))
        }
    }

    private nonisolated func closeSyncPart() {
        closedLock.withLock { $0 = true }
        let pendingImages = imageWaiters.withLock { s -> [ContinuationWaiter<PBSessionImageLoadedEffect>] in
            let list = Array(s.waiters.values)
            s.waiters.removeAll()
            return list
        }
        for w in pendingImages { w.resolve(.failure(CancellationError())) }
        deviceLink.closeStreams()
        directExecutor.close()
    }

    public nonisolated func close() {
        closeSyncPart()
        Task { await self.closeActor() }
    }

    public func closeAsync() async {
        closeSyncPart()
        closeActor()
    }

    private func closeActor() {
        guard !closed else { return }
        closed = true
        for leg in streamLegs.values {
            leg.stop()
        }
        streamLegs.removeAll()
        deviceLink.closeStreams()
        directExecutor.close()
        let closeHook = hostHooks?.onClose
        hostHooks = nil
        closeHook?()
    }

    public func refreshDevices() async {
        await hostHooks?.onRefreshDevices()
    }
}

/// Lock-protected one-shot bridge between a `CheckedContinuation` and async completion or task cancellation.
final class ContinuationWaiter<T: Sendable>: @unchecked Sendable {
    private let lock = NSLock()
    private var continuation: CheckedContinuation<T, Error>?
    private var earlyResult: Result<T, Error>?
    private var settled = false

    @discardableResult
    func install(_ cont: CheckedContinuation<T, Error>) -> Bool {
        let immediate: Result<T, Error>? = lock.withLock {
            if let early = earlyResult {
                earlyResult = nil
                return early
            }
            continuation = cont
            return nil
        }
        if let immediate {
            cont.resume(with: immediate)
            return false
        }
        return true
    }

    func resolve(_ result: Result<T, Error>) {
        let cont: CheckedContinuation<T, Error>? = lock.withLock {
            guard !settled else { return nil }
            settled = true
            if let c = continuation {
                continuation = nil
                return c
            }
            earlyResult = result
            return nil
        }
        cont?.resume(with: result)
    }
}
