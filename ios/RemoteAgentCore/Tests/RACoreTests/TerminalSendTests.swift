import Foundation
import RAProto
import Testing
import os

@testable import RACore

@Suite(.timeLimit(.minutes(2))) struct TerminalPipeTests {
    @Test func terminalBacklogHonorsCoreInboundLimitsAndReleasesCredits() {
        let backlog = TerminalBacklog()
        backlog.configure(maxFrames: 4, maxBytes: 4096, maxFrameBytes: 2048)

        // Single frame > configured maxFrameBytes rejected immediately.
        #expect(!backlog.reserveInbound(bytes: 2049))

        // 4 small frames succeed; 5th fails until consumed credits are released.
        for _ in 0..<4 {
            #expect(backlog.reserveInbound(bytes: 512))
        }
        #expect(!backlog.reserveInbound(bytes: 512))
        backlog.releaseInbound(frames: 2, bytes: 1024)
        #expect(backlog.reserveInbound(bytes: 512))
        #expect(backlog.reserveInbound(bytes: 512))
        #expect(!backlog.reserveInbound(bytes: 512))
        backlog.releaseInbound(frames: 4, bytes: 2048)

        // Byte budget cap enforced across multi-frame bursts.
        #expect(backlog.reserveInbound(bytes: 2048))
        #expect(backlog.reserveInbound(bytes: 2048))
        #expect(!backlog.reserveInbound(bytes: 1))
        backlog.releaseInbound(frames: 1, bytes: 2048)
        #expect(backlog.reserveInbound(bytes: 2048))
    }

    @Test func activeTerminalRegistryRoutesPendingOpenDeliverRelayAndCloseByLeg() {
        let registry = ActiveTerminalRegistry()
        let opId = registry.allocateOpId()
        let openedStream = OSAllocatedUnfairLock<String>(initialState: "")
        let delivered = Mailbox<PBTerminalDeliverOutputEffect>()
        let states = Mailbox<PBTerminalStateChangedEffect>()
        let relaySends = Mailbox<(Data, Data)>()
        let closedLegs = Mailbox<Data>()

        registry.registerPending(opId, ActiveTerminalRegistry.PendingOpen(
            onOpenSocket: { eff in
                openedStream.withLock { $0 = eff.streamID }
                registry.unregisterPending(opId)
                registry.register(eff.streamID, ActiveTerminalRegistry.Entry(
                    onRelaySend: { leg, raw in relaySends.put((leg, raw)) },
                    onOpenSocket: { _ in },
                    onCloseSocket: { leg in closedLegs.put(leg) },
                    onDeliver: { delivered.put($0) },
                    onStateChanged: { states.put($0) }
                ))
            },
            onStateChanged: { states.put($0) }
        ))

        registry.handleOpenSocket(.with {
            $0.opID = opId
            $0.streamID = "term-1"
            $0.isInitial = true
        })
        #expect(openedStream.withLock { $0 } == "term-1")

        let legA = Data([0x01, 0x02])
        let payload = Data([0xDE, 0xAD])
        registry.handleRelaySend(.with {
            $0.streamID = "term-1"
            $0.legID = legA
            $0.sealedEnvelope = payload
        })
        #expect(relaySends.all.count == 1)
        #expect(relaySends.all[0].0 == legA && relaySends.all[0].1 == payload)

        let deliverEff = PBTerminalDeliverOutputEffect.with {
            $0.streamID = "term-1"
            $0.consumedFrames = 1
            $0.consumedBytes = 42
            $0.frames = [.with { $0.output = Data("hi".utf8) }]
        }
        registry.handleDeliverOutput(deliverEff)
        #expect(delivered.all == [deliverEff])

        let stateEff = PBTerminalStateChangedEffect.with {
            $0.opID = opId
            $0.streamID = "term-1"
            $0.state = .confirmRestart
        }
        registry.handleStateChanged(stateEff)
        #expect(states.all == [stateEff])

        registry.handleCloseSocket(.with { $0.streamID = "term-1"; $0.legID = legA })
        registry.handleCloseSocket(.with { $0.streamID = "term-1" })
        #expect(closedLegs.all == [legA, Data()])
    }

    @Test func sessionImageFetchMapsStatusAndWritesEncryptedCacheEnvelope() async throws {
        let cache = MemoryCache()
        let remote = try Remote(
            account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
            http: HTTP(),
            cache: cache,
            securityStore: MemorySecurityStoreV4()
        )
        defer { remote.close() }

        let nextEffect = OSAllocatedUnfairLock<PBSessionImageLoadedEffect>(initialState: PBSessionImageLoadedEffect())
        let seenCachedEnvelope = OSAllocatedUnfairLock<Data>(initialState: Data())
        await remote.installCoreHooks(Remote.CoreHooks(
            onRefresh: {},
            onRefreshDevices: {},
            onCoreEvent: { [weak remote] ev in
                switch ev.domain {
                case .security(let sec):
                    if case .securityAction(let req)? = sec.event {
                        remote?.securityClient.handleWorkflowResult(.with {
                            $0.actionID = req.actionID
                            $0.ok = true
                        })
                    }
                case .media(let media):
                    if case .sessionFetchImage(let req)? = media.event {
                        seenCachedEnvelope.withLock { $0 = req.cachedEnvelope }
                        var eff = nextEffect.withLock { $0 }
                        eff.opID = req.opID
                        eff.sessionID = req.sessionID
                        eff.imageID = req.imageID
                        remote?.handleSessionImageLoaded(eff)
                    }
                default:
                    break
                }
            }
        ))

        // 1. Freshly fetched OK image persists opaque cacheEnvelopeBytes.
        let png = Data([0x89, 0x50, 0x4E, 0x47])
        let envBytes = Data([0x0a, 0x0b, 0x0c])
        nextEffect.withLock {
            $0 = .with {
                $0.status = .ok
                $0.format = .png
                $0.width = 4
                $0.height = 3
                $0.data = png
                $0.cacheEnvelopeBytes = envBytes
            }
        }
        let okRes = try await remote.image("s1", imageId: "img1")
        guard case .loaded(let payload) = okRes else {
            Issue.record("expected .loaded, got \(okRes)")
            return
        }
        #expect(payload.data == png && payload.format == .png && payload.width == 4 && payload.height == 3)
        #expect(cache.images["s1/img1"] == envBytes)

        // 2. Subsequent call passes persisted cachedEnvelope bytes back to Core.
        nextEffect.withLock {
            $0 = .with {
                $0.status = .ok
                $0.format = .png
                $0.data = png
            }
        }
        _ = try await remote.image("s1", imageId: "img1")
        #expect(seenCachedEnvelope.withLock { $0 } == envBytes)

        // 3. Missing, expired, retiredHistory, and corrupt statuses map accurately.
        nextEffect.withLock { $0 = .with { $0.status = .missing } }
        #expect(try await remote.image("s1", imageId: "miss") == .missing)

        nextEffect.withLock { $0 = .with { $0.status = .expired } }
        #expect(try await remote.image("s1", imageId: "exp") == .expired)

        nextEffect.withLock { $0 = .with { $0.status = .bad; $0.retiredHistory = true } }
        #expect(try await remote.image("s1", imageId: "ret") == .retiredHistory)

        nextEffect.withLock {
            $0 = .with {
                $0.status = .bad
                $0.errorText = .with { $0.literal = "bad image bytes" }
            }
        }
        #expect(try await remote.image("s1", imageId: "bad") == .corrupt(why: "bad image bytes"))
    }

    private final class FakeFrameStream: FrameStream, @unchecked Sendable {
        let route: String
        let hello: Data
        let sent = Mailbox<Data>()
        let canceled = Counter()
        let closed = Counter()
        private let inboundStream: AsyncThrowingStream<Data, Error>
        private let inboundCont: AsyncThrowingStream<Data, Error>.Continuation
        private let endedLatch = TestLatch()
        let endedObserved = TestLatch()
        private let endValue = OSAllocatedUnfairLock<PathEnd>(initialState: PathEnd())
        private let openResult: Bool

        init(route: String, hello: Data, openResult: Bool = true) {
            self.route = route
            self.hello = hello
            self.openResult = openResult
            let (s, c) = AsyncThrowingStream<Data, Error>.makeStream()
            self.inboundStream = s
            self.inboundCont = c
        }

        func pushInbound(_ raw: Data) {
            inboundCont.yield(raw)
        }

        func finishInbound(end: PathEnd = PathEnd()) {
            endValue.withLock { $0 = end }
            inboundCont.finish()
            Task { await endedLatch.open() }
        }

        func opened() async -> Bool { openResult }

        func receive() async throws -> Data {
            var iter = inboundStream.makeAsyncIterator()
            guard let next = try await iter.next() else {
                throw URLError(.networkConnectionLost)
            }
            return next
        }

        func ended() async -> PathEnd {
            try? await endedLatch.wait(timeoutMs: 5_000, label: "fake stream ended")
            await endedObserved.open()
            return endValue.withLock { $0 }
        }

        func send(_ data: Data, done: @escaping @Sendable (Error?) -> Void) {
            sent.put(data)
            done(nil)
        }

        func cancel() {
            canceled.increment()
            finishInbound()
        }

        func close() {
            closed.increment()
            finishInbound()
        }
    }

    private final class FakePath: Path, @unchecked Sendable {
        private let lock = NSLock()
        private var created: [FakeFrameStream] = []
        private let openResult: Bool

        init(openResult: Bool = true) { self.openResult = openResult }

        var streams: [FakeFrameStream] { lock.withLock { created } }

        func openStream(_ route: String, hello: Data) -> any FrameStream {
            let s = FakeFrameStream(route: route, hello: hello, openResult: openResult)
            lock.withLock { created.append(s) }
            return s
        }
    }

    private final class RecordingListener: TermListener, @unchecked Sendable {
        let frames = Mailbox<PBTerminalDeliveredFrame>()
        let closes = Mailbox<String>()
        let recovering = Counter()
        let reconciled = Counter()
        func onFrame(_ frame: PBTerminalDeliveredFrame) { frames.put(frame) }
        func onClose(_ reason: String) { closes.put(reason) }
        func onRecovering() { recovering.increment() }
        func onReconciled() { reconciled.increment() }
    }

    /// Full byte-pipe round-trip test using `installCoreHooks` + a fake `FrameStream`:
    /// open -> OpenSocket -> FIFO inbound bytes -> DeliverOutput releases backlog credits ->
    /// FIFO TerminalInputAction (including >64 frames without shell outPendingFrames trap) ->
    /// CloseSocket & close() -> open failure settling.
    @Test func terminalPipeRoundTripPreservesOrderReleasesBacklogAndSettlesFailure() async throws {

        let fakePath = FakePath()
        let remote = try Remote(
            account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
            http: HTTP(),
            cache: MemoryCache(),
            securityStore: MemorySecurityStoreV4(),
            relayPath: fakePath
        )
        defer { remote.close() }

        let openEvents = Mailbox<PBTerminalOpenAction>()
        let socketEvents = Mailbox<PBTerminalSocketEvent>()
        let inboundEvents = Mailbox<PBTerminalInboundBytesEvent>()
        let inputEvents = Mailbox<PBTerminalInputAction>()
        let closeEvents = Mailbox<PBTerminalCloseAction>()
        let socketOpenedLatch = TestLatch()
        let streamID = "term-stream-42"
        let expectedHello = Data("hello-term-wire".utf8)
        let legBytes = Data([0xAA, 0xBB])

        await remote.installCoreHooks(Remote.CoreHooks(
            onRefresh: {},
            onRefreshDevices: {},
            onCoreEvent: { [weak remote] ev in
                switch ev.domain {
                case .security(let sec):
                    if case .securityAction(let req)? = sec.event {
                        remote?.securityClient.handleWorkflowResult(.with {
                            $0.actionID = req.actionID
                            $0.ok = true
                        })
                    }
                case .transport(let tr):
                    switch tr.event {
                    case .terminalOpen(let req)?:
                        openEvents.put(req)
                        remote?.handleTerminalOpenSocket(.with {
                            $0.opID = req.opID
                            $0.streamID = streamID
                            $0.legID = legBytes
                            $0.helloBytes = expectedHello
                            $0.isInitial = true
                            $0.maxInboundFrames = 128
                            $0.maxInboundBytes = 2 << 20
                            $0.maxInboundFrameBytes = 1 << 20
                        })
                    case .terminalSocket(let s)?:
                        socketEvents.put(s)
                        if s.opened {
                            Task { await socketOpenedLatch.open() }
                            remote?.handleTerminalStateChanged(.with {
                                $0.opID = openEvents.all.first?.opID ?? 0
                                $0.streamID = streamID
                                $0.openSettled = true
                                $0.openOk = true
                            })
                        }
                    case .terminalInboundBytes(let b)?:
                        // Yield so any unserialized Task {} scheduling immediately reorders frames.
                        await Task.yield()
                        inboundEvents.put(b)
                    case .terminalInput(let inp)?:
                        await Task.yield()
                        inputEvents.put(inp)
                    case .terminalClose(let c)?:
                        closeEvents.put(c)
                    default:
                        break
                    }
                default:
                    break
                }
            }
        ))

        // 1. Open -> TerminalOpenAction -> OpenSocket -> socket opened -> openTerminal resolves.
        let listener = RecordingListener()
        let conn = try await remote.openTerminal("sess-1", listener: listener, terminalId: "tid-9", machineId: "m-hint")
        try await socketOpenedLatch.wait(timeoutMs: 5_000, label: "terminal socket opened")
        #expect(openEvents.all.count == 1)
        #expect(openEvents.all[0].sessionID == "sess-1")
        #expect(openEvents.all[0].terminalID == "tid-9")
        #expect(openEvents.all[0].machineID == "m-hint")
        #expect(fakePath.streams.count == 1)
        #expect(fakePath.streams[0].route == "/v1/term")
        #expect(fakePath.streams[0].hello == expectedHello)
        let sock = fakePath.streams[0]

        // 2. Inbound bytes arrive in strict FIFO order and DeliverOutput delivers frames + releases backlog credits.
        // Push 100 frames (within 128 cap), verify strict order, release credits via DeliverOutput, then push 60 more
        // (160 total > 128 cap, proving credit release works without triggering backlog overflow).
        let wave1 = 100
        let wave2 = 60
        for i in 0..<wave1 {
            sock.pushInbound(Data("in-\(i)".utf8))
        }
        var collected1: [PBTerminalInboundBytesEvent] = []
        for _ in 0..<wave1 {
            collected1.append(try await inboundEvents.take())
        }
        #expect(collected1.map { String(decoding: $0.rawEnvelope, as: UTF8.self) } == (0..<wave1).map { "in-\($0)" })
        #expect(collected1.allSatisfy { $0.streamID == streamID })

        let wave1Bytes = UInt32(collected1.reduce(0) { $0 + $1.rawEnvelope.count })
        remote.handleTerminalDeliverOutput(.with {
            $0.streamID = streamID
            $0.consumedFrames = UInt32(wave1)
            $0.consumedBytes = wave1Bytes
            $0.frames = [
                .with { $0.output = Data("out-a".utf8) },
                .with { $0.output = Data("out-b".utf8) },
            ]
        })
        let d1 = try await listener.frames.take()
        let d2 = try await listener.frames.take()
        #expect(d1.output == Data("out-a".utf8))
        #expect(d2.output == Data("out-b".utf8))

        for i in wave1..<(wave1 + wave2) {
            sock.pushInbound(Data("in-\(i)".utf8))
        }
        var collected2: [PBTerminalInboundBytesEvent] = []
        for _ in 0..<wave2 {
            collected2.append(try await inboundEvents.take())
        }
        #expect(collected2.map { String(decoding: $0.rawEnvelope, as: UTF8.self) } == (wave1..<(wave1 + wave2)).map { "in-\($0)" })
        #expect(listener.closes.all.isEmpty)

        // 3. Rapid outbound inputs (>64 frames, with no shell outPendingFrames limit) plus typed resize/history
        // emit TerminalInputAction with exact streamID in strict FIFO order without tripping backlog.
        let outCount = 80
        for i in 0..<outCount {
            conn.sendInput(Data("k-\(i)".utf8))
        }
        conn.sendResize(cols: 90, rows: 30, fit: true)
        conn.sendHistory(requestId: "h-1", cursor: "cur-2")
        var gotInputs: [PBTerminalInputAction] = []
        for _ in 0..<outCount {
            gotInputs.append(try await inputEvents.take())
        }
        #expect(gotInputs.allSatisfy { $0.streamID == streamID })
        #expect(gotInputs.map { String(decoding: $0.input, as: UTF8.self) } == (0..<outCount).map { "k-\($0)" })
        let gotResize = try await inputEvents.take()
        #expect(gotResize.streamID == streamID && gotResize.resize.cols == 90 && gotResize.resize.rows == 30 && gotResize.resize.fit)
        let gotHistory = try await inputEvents.take()
        #expect(gotHistory.streamID == streamID && gotHistory.history.requestID == "h-1" && gotHistory.history.cursor == "cur-2")
        #expect(listener.closes.all.isEmpty)

        // 4. CloseSocket cancels underlying socket; conn.close() emits TerminalCloseAction.
        remote.handleTerminalCloseSocket(.with { $0.streamID = streamID })
        #expect(sock.canceled.value >= 1)
        conn.close()
        let closeAct = try await closeEvents.take()
        #expect(closeAct.streamID == streamID)

        // 5. Open failure settles awaiting openTerminal caller with Core's error instead of hanging.
        let failRemote = try Remote(
            account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
            http: HTTP(),
            cache: MemoryCache(),
            securityStore: MemorySecurityStoreV4(),
            relayPath: FakePath()
        )
        defer { failRemote.close() }
        await failRemote.installCoreHooks(Remote.CoreHooks(
            onRefresh: {},
            onRefreshDevices: {},
            onCoreEvent: { [weak failRemote] ev in
                switch ev.domain {
                case .security(let sec):
                    if case .securityAction(let req)? = sec.event {
                        failRemote?.securityClient.handleWorkflowResult(.with {
                            $0.actionID = req.actionID
                            $0.ok = true
                        })
                    }
                case .transport(let tr):
                    if case .terminalOpen(let req)? = tr.event {
                        failRemote?.handleTerminalStateChanged(.with {
                            $0.opID = req.opID
                            $0.openSettled = true
                            $0.openOk = false
                            $0.reason = .notFound
                            $0.openError = .with { $0.literal = "session missing" }
                        })
                    }
                default:
                    break
                }
            }
        ))
        do {
            _ = try await failRemote.openTerminal("missing-sess", listener: RecordingListener())
            Issue.record("expected openTerminal to throw on open failure")
        } catch let err as CommandError {
            #expect(err.code == "not_found")
            #expect(err.message == "session missing")
        }
    }

    /// Per-leg socket map: opening leg B does NOT self-close leg A; relay sends route strictly
    /// by leg_id; closing leg A leaves leg B alive and emits no stale close event; empty leg_id
    /// closes all sockets.
    @Test func terminalPipeRoutesSocketsAndRelaySendsByLegID() async throws {
        let fakePath = FakePath()
        let remote = try Remote(
            account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
            http: HTTP(),
            cache: MemoryCache(),
            securityStore: MemorySecurityStoreV4(),
            relayPath: fakePath
        )
        defer { remote.close() }

        let socketEvents = Mailbox<PBTerminalSocketEvent>()
        let streamID = "term-legs"
        let legA = Data([0x01, 0x0A])
        let legB = Data([0x02, 0x0B])
        let openedOp = OSAllocatedUnfairLock<UInt64>(initialState: 0)

        await remote.installCoreHooks(Remote.CoreHooks(
            onRefresh: {},
            onRefreshDevices: {},
            onCoreEvent: { [weak remote] ev in
                switch ev.domain {
                case .security(let sec):
                    if case .securityAction(let req)? = sec.event {
                        remote?.securityClient.handleWorkflowResult(.with {
                            $0.actionID = req.actionID
                            $0.ok = true
                        })
                    }
                case .transport(let tr):
                    switch tr.event {
                    case .terminalOpen(let req)?:
                        openedOp.withLock { $0 = req.opID }
                        remote?.handleTerminalOpenSocket(.with {
                            $0.opID = req.opID
                            $0.streamID = streamID
                            $0.legID = legA
                            $0.helloBytes = Data([0x01])
                            $0.isInitial = true
                        })
                    case .terminalSocket(let s)?:
                        socketEvents.put(s)
                        if s.opened && s.legID == legA {
                            remote?.handleTerminalStateChanged(.with {
                                $0.opID = openedOp.withLock { $0 }
                                $0.streamID = streamID
                                $0.openSettled = true
                                $0.openOk = true
                            })
                        }
                    default:
                        break
                    }
                default:
                    break
                }
            }
        ))

        let conn = try await remote.openTerminal("s-legs", listener: RecordingListener())
        let openA = try await socketEvents.take()
        #expect(openA.opened && openA.legID == legA)
        let sockA = fakePath.streams[0]

        // Opening leg B must NOT auto-close leg A.
        remote.handleTerminalOpenSocket(.with {
            $0.streamID = streamID
            $0.legID = legB
            $0.helloBytes = Data([0x02])
            $0.isInitial = false
        })
        let openB = try await socketEvents.take()
        #expect(openB.opened && openB.legID == legB)
        #expect(fakePath.streams.count == 2)
        let sockB = fakePath.streams[1]
        #expect(sockA.canceled.value == 0 && sockA.closed.value == 0)

        // Relay sends route strictly to the named leg.
        remote.handleTerminalRelaySend(.with {
            $0.streamID = streamID
            $0.legID = legA
            $0.sealedEnvelope = Data("for-A".utf8)
        })
        remote.handleTerminalRelaySend(.with {
            $0.streamID = streamID
            $0.legID = legB
            $0.sealedEnvelope = Data("for-B".utf8)
        })
        #expect(try await sockA.sent.take() == Data("for-A".utf8))
        #expect(try await sockB.sent.take() == Data("for-B".utf8))
        #expect(sockA.sent.all.isEmpty && sockB.sent.all.isEmpty)

        // Selective close of leg A cancels ONLY leg A; leg B stays open and usable.
        remote.handleTerminalCloseSocket(.with {
            $0.streamID = streamID
            $0.legID = legA
        })
        #expect(sockA.canceled.value == 1)
        #expect(sockB.canceled.value == 0)

        remote.handleTerminalRelaySend(.with {
            $0.streamID = streamID
            $0.legID = legA
            $0.sealedEnvelope = Data("dropped".utf8)
        })
        remote.handleTerminalRelaySend(.with {
            $0.streamID = streamID
            $0.legID = legB
            $0.sealedEnvelope = Data("still-B".utf8)
        })
        #expect(try await sockB.sent.take() == Data("still-B".utf8))
        #expect(sockA.sent.all.isEmpty)

        // Empty leg_id closes all remaining sockets.
        remote.handleTerminalCloseSocket(.with { $0.streamID = streamID })
        #expect(sockB.canceled.value == 1)
        conn.close()
        // Neither selective close nor close-all emitted a stale closed socket event.
        #expect(socketEvents.all.filter(\.closed).isEmpty)
    }

    /// Re-opening an already tracked leg_id cancels the old socket before overwriting and
    /// does not emit a stale closed event for the replaced socket.
    @Test func terminalPipeClosesExistingSocketBeforeOverwritingDuplicateLegID() async throws {
        let fakePath = FakePath()
        let remote = try Remote(
            account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
            http: HTTP(),
            cache: MemoryCache(),
            securityStore: MemorySecurityStoreV4(),
            relayPath: fakePath
        )
        defer { remote.close() }

        let socketEvents = Mailbox<PBTerminalSocketEvent>()
        let streamID = "term-dup"
        let dupLeg = Data([0x09, 0x08])
        let openedOp = OSAllocatedUnfairLock<UInt64>(initialState: 0)
        let settled = OSAllocatedUnfairLock(initialState: false)

        await remote.installCoreHooks(Remote.CoreHooks(
            onRefresh: {},
            onRefreshDevices: {},
            onCoreEvent: { [weak remote] ev in
                switch ev.domain {
                case .security(let sec):
                    if case .securityAction(let req)? = sec.event {
                        remote?.securityClient.handleWorkflowResult(.with {
                            $0.actionID = req.actionID
                            $0.ok = true
                        })
                    }
                case .transport(let tr):
                    switch tr.event {
                    case .terminalOpen(let req)?:
                        openedOp.withLock { $0 = req.opID }
                        remote?.handleTerminalOpenSocket(.with {
                            $0.opID = req.opID
                            $0.streamID = streamID
                            $0.legID = dupLeg
                            $0.helloBytes = Data([0x01])
                            $0.isInitial = true
                        })
                    case .terminalSocket(let s)?:
                        socketEvents.put(s)
                        if s.opened && settled.withLock({ v in
                            guard !v else { return false }
                            v = true
                            return true
                        }) {
                            remote?.handleTerminalStateChanged(.with {
                                $0.opID = openedOp.withLock { $0 }
                                $0.streamID = streamID
                                $0.openSettled = true
                                $0.openOk = true
                            })
                        }
                    default:
                        break
                    }
                default:
                    break
                }
            }
        ))

        let conn = try await remote.openTerminal("s-dup", listener: RecordingListener())
        _ = try await socketEvents.take()
        let sock1 = fakePath.streams[0]

        // Re-open the same leg_id -> sock1 is canceled before overwrite, no stale closed event.
        remote.handleTerminalOpenSocket(.with {
            $0.streamID = streamID
            $0.legID = dupLeg
            $0.helloBytes = Data([0x02])
            $0.isInitial = false
        })
        let reopenEv = try await socketEvents.take()
        #expect(reopenEv.opened && reopenEv.legID == dupLeg)
        #expect(fakePath.streams.count == 2)
        let sock2 = fakePath.streams[1]
        #expect(sock1.canceled.value == 1)
        #expect(socketEvents.all.filter(\.closed).isEmpty)

        remote.handleTerminalRelaySend(.with {
            $0.streamID = streamID
            $0.legID = dupLeg
            $0.sealedEnvelope = Data([0x99])
        })
        #expect(try await sock2.sent.take() == Data([0x99]))
        #expect(sock1.sent.all.isEmpty)
        conn.close()
    }

    /// Inbound backpressure limits come from TerminalOpenSocketEffect rather than shell constants.
    @Test func terminalPipeHonorsCoreInboundLimitsFromOpenSocketEffect() async throws {
        let fakePath = FakePath()
        let remote = try Remote(
            account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
            http: HTTP(),
            cache: MemoryCache(),
            securityStore: MemorySecurityStoreV4(),
            relayPath: fakePath
        )
        defer { remote.close() }

        let streamID = "term-limits"
        let leg = Data([0x05])
        let openedOp = OSAllocatedUnfairLock<UInt64>(initialState: 0)
        await remote.installCoreHooks(Remote.CoreHooks(
            onRefresh: {},
            onRefreshDevices: {},
            onCoreEvent: { [weak remote] ev in
                switch ev.domain {
                case .security(let sec):
                    if case .securityAction(let req)? = sec.event {
                        remote?.securityClient.handleWorkflowResult(.with {
                            $0.actionID = req.actionID
                            $0.ok = true
                        })
                    }
                case .transport(let tr):
                    switch tr.event {
                    case .terminalOpen(let req)?:
                        openedOp.withLock { $0 = req.opID }
                        remote?.handleTerminalOpenSocket(.with {
                            $0.opID = req.opID
                            $0.streamID = streamID
                            $0.legID = leg
                            $0.helloBytes = Data([0x01])
                            $0.isInitial = true
                            $0.maxInboundFrames = 2
                            $0.maxInboundBytes = 4096
                            $0.maxInboundFrameBytes = 1024
                        })
                    case .terminalSocket(let s)?:
                        if s.opened {
                            remote?.handleTerminalStateChanged(.with {
                                $0.opID = openedOp.withLock { $0 }
                                $0.streamID = streamID
                                $0.openSettled = true
                                $0.openOk = true
                            })
                        }
                    default:
                        break
                    }
                default:
                    break
                }
            }
        ))

        let listener = RecordingListener()
        let conn = try await remote.openTerminal("s-limits", listener: listener)
        defer { conn.close() }
        let sock = fakePath.streams[0]
        sock.pushInbound(Data("1".utf8))
        sock.pushInbound(Data("2".utf8))
        sock.pushInbound(Data("3".utf8))
        let closeReason = try await listener.closes.take()
        #expect(closeReason == L10n.errorsTerminalOutputBacklogReconnectForTheLatestDisplay())
    }

    /// Structured TerminalStateReason (no reason_code string matching) and RECOVERING/RECONCILED dispatch.
    @Test func terminalPipeDispatchesStructuredReasonAndRecoveringReconciled() async throws {
        let fakePath = FakePath()
        let remote = try Remote(
            account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
            http: HTTP(),
            cache: MemoryCache(),
            securityStore: MemorySecurityStoreV4(),
            relayPath: fakePath
        )
        defer { remote.close() }

        let streamID = "term-state"
        let leg = Data([0x07])
        let openedOp = OSAllocatedUnfairLock<UInt64>(initialState: 0)
        await remote.installCoreHooks(Remote.CoreHooks(
            onRefresh: {},
            onRefreshDevices: {},
            onCoreEvent: { [weak remote] ev in
                switch ev.domain {
                case .security(let sec):
                    if case .securityAction(let req)? = sec.event {
                        remote?.securityClient.handleWorkflowResult(.with {
                            $0.actionID = req.actionID
                            $0.ok = true
                        })
                    }
                case .transport(let tr):
                    switch tr.event {
                    case .terminalOpen(let req)?:
                        openedOp.withLock { $0 = req.opID }
                        remote?.handleTerminalOpenSocket(.with {
                            $0.opID = req.opID
                            $0.streamID = streamID
                            $0.legID = leg
                            $0.helloBytes = Data([0x01])
                            $0.isInitial = true
                        })
                    case .terminalSocket(let s)?:
                        if s.opened {
                            remote?.handleTerminalStateChanged(.with {
                                $0.opID = openedOp.withLock { $0 }
                                $0.streamID = streamID
                                $0.openSettled = true
                                $0.openOk = true
                            })
                        }
                    default:
                        break
                    }
                default:
                    break
                }
            }
        ))

        let listener = RecordingListener()
        let conn = try await remote.openTerminal("s-state", listener: listener)
        remote.handleTerminalStateChanged(.with {
            $0.streamID = streamID
            $0.state = .recovering
            $0.reason = .recovering
        })
        #expect(listener.recovering.value == 1)
        #expect(listener.closes.all.isEmpty)
        remote.handleTerminalStateChanged(.with {
            $0.streamID = streamID
            $0.state = .reconciled
            $0.reason = .reconciled
        })
        #expect(listener.reconciled.value == 1)
        #expect(listener.closes.all.isEmpty)
        conn.close()

        // Structured reason == .socketError / .closed renders Core's openError/reasonText when present,
        // and falls back to cannotConnectToTerminal / terminalConnectionClosed when Core omits text.
        for (reason, openError, reasonText, expected) in [
            (PBTerminalStateReason.socketError, "dial refused", "", "dial refused"),
            (PBTerminalStateReason.socketError, "", "socket dropped: reset", "socket dropped: reset"),
            (PBTerminalStateReason.closed, "daemon closed stream", "", "daemon closed stream"),
            (PBTerminalStateReason.closed, "", "stream closed cleanly", "stream closed cleanly"),
            (PBTerminalStateReason.socketError, "", "", L10n.errorsCannotConnectToTerminal()),
            (PBTerminalStateReason.closed, "", "", L10n.errorsTerminalConnectionClosed()),
        ] {
            let errRemote = try Remote(
                account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
                http: HTTP(),
                cache: MemoryCache(),
                securityStore: MemorySecurityStoreV4(),
                relayPath: FakePath()
            )
            defer { errRemote.close() }
            await errRemote.installCoreHooks(Remote.CoreHooks(
                onRefresh: {},
                onRefreshDevices: {},
                onCoreEvent: { [weak errRemote] ev in
                    switch ev.domain {
                    case .security(let sec):
                        if case .securityAction(let req)? = sec.event {
                            errRemote?.securityClient.handleWorkflowResult(.with {
                                $0.actionID = req.actionID
                                $0.ok = true
                            })
                        }
                    case .transport(let tr):
                        if case .terminalOpen(let req)? = tr.event {
                            errRemote?.handleTerminalStateChanged(.with {
                                $0.opID = req.opID
                                $0.openSettled = true
                                $0.openOk = false
                                $0.reason = reason
                                if !openError.isEmpty {
                                    $0.openError = .with { $0.literal = openError }
                                }
                                if !reasonText.isEmpty {
                                    $0.reasonText = .with { $0.literal = reasonText }
                                }
                            })
                        }
                    default:
                        break
                    }
                }
            ))
            do {
                _ = try await errRemote.openTerminal("s-err", listener: RecordingListener())
                Issue.record("expected openTerminal to fail for \(reason)")
            } catch {
                #expect(errorText(error) == expected)
            }
        }
    }

    private struct EmptyDiagnosticError: CoreDiagnosticError {
        var coreDiagnosticDetail: String { "" }
    }

    /// G5-2: socket EOF/close must serialize on `inboundChain` so it never overtakes trailing
    /// inbound frames (such as `TerminalFrame_Closed` or `input_fail_stop`).
    @Test func terminalSocketClosedSerializesBehindTrailingInboundFrames() async throws {
        let fakePath = FakePath()
        let remote = try Remote(
            account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
            http: HTTP(),
            cache: MemoryCache(),
            securityStore: MemorySecurityStoreV4(),
            relayPath: fakePath
        )
        defer { remote.close() }

        let streamID = "term-order"
        let leg = Data([0x0A, 0x0B])
        let openedOp = OSAllocatedUnfairLock<UInt64>(initialState: 0)
        let trace = OSAllocatedUnfairLock<[String]>(initialState: [])
        let closedArrived = TestLatch()
        let sockBox = OSAllocatedUnfairLock<FakeFrameStream?>(initialState: nil)

        await remote.installCoreHooks(Remote.CoreHooks(
            onRefresh: {},
            onRefreshDevices: {},
            onCoreEvent: { [weak remote] ev in
                switch ev.domain {
                case .security(let sec):
                    if case .securityAction(let req)? = sec.event {
                        remote?.securityClient.handleWorkflowResult(.with {
                            $0.actionID = req.actionID
                            $0.ok = true
                        })
                    }
                case .transport(let tr):
                    switch tr.event {
                    case .terminalOpen(let req)?:
                        openedOp.withLock { $0 = req.opID }
                        remote?.handleTerminalOpenSocket(.with {
                            $0.opID = req.opID
                            $0.streamID = streamID
                            $0.legID = leg
                            $0.helloBytes = Data([0x01])
                            $0.isInitial = true
                        })
                    case .terminalSocket(let s)?:
                        if s.opened {
                            remote?.handleTerminalStateChanged(.with {
                                $0.opID = openedOp.withLock { $0 }
                                $0.streamID = streamID
                                $0.openSettled = true
                                $0.openOk = true
                            })
                        } else if s.closed {
                            trace.withLock { $0.append("socket:closed") }
                            await closedArrived.open()
                        }
                    case .terminalInboundBytes(let b)?:
                        let tag = String(decoding: b.rawEnvelope, as: UTF8.self)
                        if tag == "tail-1" {
                            trace.withLock { $0.append("in:tail-1:start") }
                            if let sock = sockBox.withLock({ $0 }) {
                                try? await sock.endedObserved.wait(timeoutMs: 5_000, label: "ended observed")
                            }
                            for _ in 0..<8 {
                                await Task.yield()
                                await remote?.refreshDevices()
                            }
                            trace.withLock { $0.append("in:tail-1:end") }
                        } else {
                            trace.withLock { $0.append("in:\(tag)") }
                        }
                    default:
                        break
                    }
                default:
                    break
                }
            }
        ))

        let conn = try await remote.openTerminal("s-order", listener: RecordingListener())
        defer { conn.close() }
        let sock = try #require(fakePath.streams.first)
        sockBox.withLock { $0 = sock }

        sock.pushInbound(Data("tail-1".utf8))
        sock.pushInbound(Data("tail-2".utf8))
        sock.finishInbound()

        try await closedArrived.wait(timeoutMs: 5_000, label: "terminal socket closed")
        #expect(trace.withLock { $0 } == ["in:tail-1:start", "in:tail-1:end", "in:tail-2", "socket:closed"])
    }

    /// G5-9: an error closing an established socket must set `transportError = true` even if
    /// `coreErrorDetail` returns an empty string, while a clean EOF leaves `transportError == false`.
    @Test func terminalSocketErrorAfterOpenSetsTransportErrorEvenWithEmptyDetail() async throws {
        for (end, expectTransportErr) in [
            (PathEnd(error: EmptyDiagnosticError()), true),
            (PathEnd(error: nil), false),
        ] {
            let fakePath = FakePath()
            let remote = try Remote(
                account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
                http: HTTP(),
                cache: MemoryCache(),
                securityStore: MemorySecurityStoreV4(),
                relayPath: fakePath
            )
            defer { remote.close() }

            let streamID = "term-err-flag"
            let leg = Data([0x11])
            let openedOp = OSAllocatedUnfairLock<UInt64>(initialState: 0)
            let closedEvent = Mailbox<PBTerminalSocketEvent>()

            await remote.installCoreHooks(Remote.CoreHooks(
                onRefresh: {},
                onRefreshDevices: {},
                onCoreEvent: { [weak remote] ev in
                    switch ev.domain {
                    case .security(let sec):
                        if case .securityAction(let req)? = sec.event {
                            remote?.securityClient.handleWorkflowResult(.with {
                                $0.actionID = req.actionID
                                $0.ok = true
                            })
                        }
                    case .transport(let tr):
                        switch tr.event {
                        case .terminalOpen(let req)?:
                            openedOp.withLock { $0 = req.opID }
                            remote?.handleTerminalOpenSocket(.with {
                                $0.opID = req.opID
                                $0.streamID = streamID
                                $0.legID = leg
                                $0.helloBytes = Data([0x01])
                                $0.isInitial = true
                            })
                        case .terminalSocket(let s)?:
                            if s.opened {
                                remote?.handleTerminalStateChanged(.with {
                                    $0.opID = openedOp.withLock { $0 }
                                    $0.streamID = streamID
                                    $0.openSettled = true
                                    $0.openOk = true
                                })
                            } else if s.closed {
                                closedEvent.put(s)
                            }
                        default:
                            break
                        }
                    default:
                        break
                    }
                }
            ))

            let conn = try await remote.openTerminal("s-err-flag", listener: RecordingListener())
            defer { conn.close() }
            let sock = try #require(fakePath.streams.first)
            sock.finishInbound(end: end)

            let got = try await closedEvent.take()
            #expect(got.closed)
            #expect(got.error.isEmpty)
            #expect(got.transportError == expectTransportErr)
        }
    }

    /// G5-7: calling `openTerminal` on a closed `Remote` must reject immediately without
    /// leaking `activeTerminals.pending` entries or emitting `terminalOpen`.
    @Test func openTerminalOnClosedRemoteThrowsWithoutLeakingPendingEntry() async throws {
        let fakePath = FakePath()
        let remote = try Remote(
            account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
            http: HTTP(),
            cache: MemoryCache(),
            securityStore: MemorySecurityStoreV4(),
            relayPath: fakePath
        )
        let openEvents = Mailbox<PBTerminalOpenAction>()
        await remote.installCoreHooks(Remote.CoreHooks(
            onRefresh: {},
            onRefreshDevices: {},
            onCoreEvent: { ev in
                if case .transport(let tr)? = ev.domain, case .terminalOpen(let req)? = tr.event {
                    openEvents.put(req)
                }
            }
        ))

        remote.close()
        do {
            _ = try await remote.openTerminal("s-closed", listener: RecordingListener())
            Issue.record("expected openTerminal on closed Remote to throw")
        } catch {
            // Expected failure.
        }
        #expect(remote.activeTerminals.pendingCount == 0)
        #expect(openEvents.all.isEmpty)
    }

    /// G10-5: if `Remote.close()` runs as `fetchSessionImageViaCore` resolves, `Remote.image()`
    /// must not write the envelope to `cache.putImage`.
    @Test func sessionImageFetchSkipsPutImageWhenRemoteClosedBeforeWrite() async throws {
        let cache = MemoryCache()
        let remote = try Remote(
            account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
            http: HTTP(),
            cache: cache,
            securityStore: MemorySecurityStoreV4()
        )
        await remote.installCoreHooks(Remote.CoreHooks(
            onRefresh: {},
            onRefreshDevices: {},
            onCoreEvent: { [weak remote] ev in
                if case .media(let media)? = ev.domain, case .sessionFetchImage(let req)? = media.event {
                    remote?.handleSessionImageLoaded(.with {
                        $0.opID = req.opID
                        $0.sessionID = req.sessionID
                        $0.imageID = req.imageID
                        $0.status = .ok
                        $0.format = .png
                        $0.width = 2
                        $0.height = 2
                        $0.data = Data([1, 2])
                        $0.cacheEnvelopeBytes = Data([0xAA, 0xBB])
                    })
                    // Close synchronously before Remote.image() resumes on the actor to write cache.
                    remote?.close()
                }
            }
        ))

        _ = try? await remote.image("s1", imageId: "img-closing")
        #expect(cache.images["s1/img-closing"] == nil)
    }

    @Test func unsentInputDraftsDeliveredBeforeRebuildAndClosed() async throws {
        final class DraftListener: TermListener {
            let events = OSAllocatedUnfairLock<[String]>(initialState: [])
            let drafts = OSAllocatedUnfairLock<[[Data]]>(initialState: [])
            func onFrame(_ frame: PBTerminalDeliveredFrame) {}
            func onClose(_ reason: String) { events.withLock { $0.append("close") } }
            func onRebuildConfirmed() { events.withLock { $0.append("rebuild") } }
            func onUnsentInputDrafts(_ d: [Data]) {
                events.withLock { $0.append("drafts") }
                drafts.withLock { $0.append(d) }
            }
        }

        let fakePath = FakePath()
        let remote = try Remote(
            account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
            http: HTTP(),
            cache: MemoryCache(),
            securityStore: MemorySecurityStoreV4(),
            relayPath: fakePath
        )
        defer { remote.close() }

        let nextStreamNum = OSAllocatedUnfairLock(initialState: 0)
        await remote.installCoreHooks(Remote.CoreHooks(
            onRefresh: {},
            onRefreshDevices: {},
            onCoreEvent: { [weak remote] ev in
                if case .transport(let tr)? = ev.domain, case .terminalOpen(let req)? = tr.event {
                    let idx = nextStreamNum.withLock { n -> Int in n += 1; return n }
                    let sid = "st-draft-\(idx)"
                    remote?.handleTerminalOpenSocket(.with {
                        $0.opID = req.opID
                        $0.streamID = sid
                        $0.legID = Data([UInt8(idx)])
                        $0.helloBytes = Data([0x01])
                        $0.isInitial = true
                    })
                    remote?.handleTerminalStateChanged(.with {
                        $0.opID = req.opID
                        $0.streamID = sid
                        $0.openSettled = true
                        $0.openOk = true
                    })
                }
            }
        ))

        let listener1 = DraftListener()
        _ = try await remote.openTerminal("s-draft", listener: listener1)
        remote.handleTerminalStateChanged(.with {
            $0.streamID = "st-draft-1"
            $0.state = .rebuild
            $0.unsentInputDrafts = [Data("echo ".utf8), Data("hi\n".utf8)]
        })
        #expect(listener1.events.withLock { $0 } == ["drafts", "rebuild"])
        #expect(listener1.drafts.withLock { $0 } == [[Data("echo ".utf8), Data("hi\n".utf8)]])

        let listener2 = DraftListener()
        _ = try await remote.openTerminal("s-draft", listener: listener2)
        remote.handleTerminalStateChanged(.with {
            $0.streamID = "st-draft-2"
            $0.state = .closed
            $0.unsentInputDrafts = [Data("tail".utf8)]
        })
        #expect(listener2.events.withLock { $0 } == ["drafts", "close"])
        #expect(listener2.drafts.withLock { $0 } == [[Data("tail".utf8)]])
    }
}
