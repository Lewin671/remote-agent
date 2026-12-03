import CryptoKit
import Foundation
import RAProto
import SwiftProtobuf
import Testing

@testable import RACore

@Suite struct DirectExecutorTests {
    private final class FakeFrameStream: FrameStream, @unchecked Sendable {
        private let lock = NSLock()
        private var _sent: [Data] = []
        private var _canceled = false

        var sent: [Data] { lock.withLock { _sent } }
        var canceled: Bool { lock.withLock { _canceled } }

        func send(_ data: Data, done: @escaping @Sendable (Error?) -> Void) {
            lock.withLock { _sent.append(data) }
            done(nil)
        }
        func opened() async -> Bool { true }
        func receive() async throws -> Data { throw PathChanged() }
        func ended() async -> PathEnd { PathEnd(closeCode: nil, error: nil) }
        func cancel() { lock.withLock { _canceled = true } }
        func close() { cancel() }
    }

    private final class Recorder<T>: @unchecked Sendable {
        private let lock = NSLock()
        private let signal = AsyncSignal()
        private var list: [T] = []
        func append(_ item: T) {
            lock.withLock { list.append(item) }
            signal.signal()
        }
        var items: [T] { lock.withLock { list } }
        func wait(until predicate: @Sendable ([T]) -> Bool) async throws {
            while !predicate(items) {
                try Task.checkCancellation()
                await signal.wait(ms: 1_000)
            }
        }
    }

    @Test(.timeLimit(.minutes(1))) func signalFraming() throws {
        let emitted = Recorder<PBCoreEvent>()

        let exec = DirectExecutor(
            emit: { ev in emitted.append(ev) },
            onPushedEvent: { _, _, _, _, _ in }
        )

        // Signal send over attached leg
        let signalEff = PBCoreDirectSignalSendEffect.with {
            $0.toDevice = Data("dev-m1".utf8)
            $0.frameClass = UInt32(PBFrameClass.signal.rawValue)
            $0.frameID = Data([0xAA, 0xBB])
            $0.sealed = Data("opaque-sealed".utf8)
        }
        #expect(!exec.signalSend(signalEff))
        let stream = FakeFrameStream()
        exec.attachLeg(stream)
        #expect(exec.signalSend(signalEff))
        let frame = try PBPeerFrame(serializedBytes: try #require(stream.sent.first))
        #expect(frame.directedPeerFrame.toDevice == Data("dev-m1".utf8))
        #expect(frame.directedPeerFrame.frameID == Data([0xAA, 0xBB]))
        exec.detachLeg(stream)
        #expect(!exec.signalSend(signalEff))
    }

    @Test(.timeLimit(.minutes(1))) func peerConnectionLifecycleRpcAndStatsEvents() async throws {
        let net = FakeRtcNet()
        let factory = FakeRtcFactory(net: net)
        let emitted = Recorder<PBCoreEvent>()
        let pushed = Recorder<(String, UInt64, UInt64)>()

        let exec = DirectExecutor(
            emit: { ev in emitted.append(ev) },
            onPushedEvent: { mid, pcId, _, hdr, _ in
                pushed.append((mid, pcId, hdr.seq))
            },
            factory: factory
        )
        defer { exec.close() }

        exec.pcCreate(.with {
            $0.roundID = 10; $0.machineID = "m1"; $0.pcID = 101; $0.use = 0; $0.generation = 1; $0.stunServers = ["stun:127.0.0.1:3478"]
        })
        exec.pcCreate(.with {
            $0.roundID = 10; $0.machineID = "m1"; $0.pcID = 102; $0.use = 1; $0.generation = 1; $0.stunServers = ["stun:127.0.0.1:3478"]
        })
        let createdIds = emitted.items.compactMap { e -> UInt64? in
            if case .directPcCreated(let c)? = e.transport.event, c.ok { return c.pcID }
            return nil
        }
        #expect(createdIds == [101, 102])

        await exec.pcDescribe(.with { $0.pcID = 101; $0.offer = true })
        let offerOpt = emitted.items.compactMap { e -> Data? in
            if case .directPcDescription(let d)? = e.transport.event, d.pcID == 101, d.ok { return d.sdp }
            return nil
        }.last
        let offer = try #require(offerOpt)
        await exec.pcSetRemote(.with { $0.pcID = 102; $0.offer = true; $0.sdp = offer })
        await exec.pcDescribe(.with { $0.pcID = 102; $0.offer = false })
        let answerOpt = emitted.items.compactMap { e -> Data? in
            if case .directPcDescription(let d)? = e.transport.event, d.pcID == 102, d.ok { return d.sdp }
            return nil
        }.last
        let answer = try #require(answerOpt)
        await exec.pcSetRemote(.with { $0.pcID = 101; $0.offer = false; $0.sdp = answer })

        exec.pcConfirm(.with { $0.pcID = 101; $0.machineID = "m1"; $0.use = 0 })
        exec.pcConfirm(.with { $0.pcID = 102; $0.machineID = "m1"; $0.use = 1 })

        try await emitted.wait { items in
            items.filter({ if case .directDcState(let s)? = $0.transport.event { return s.open }; return false }).count >= 2
        }

        let pc102 = try #require(net.all.last)
        let reqID = "req-1"
        let rpcSent = AsyncSignal()
        let rpcSentFlag = Recorder<Bool>()
        // Anti-hang upper bound only (DirectExecutor caps at 30 s); reply is injected
        // deterministically as soon as sendRpc invokes handoff after installing pendingRpc.
        async let rpcReply = exec.sendRpc(pcId: 101, requestId: reqID, sealedBytes: Data("req".utf8), timeoutMs: 30_000) {
            rpcSentFlag.append(true)
            rpcSent.signal()
        }
        while rpcSentFlag.items.isEmpty {
            try Task.checkCancellation()
            await rpcSent.wait(ms: 1_000)
        }

        let replyEnv = try PBEnvelope.with { env in
            env.header = try PBHeader.with {
                $0.kind = .commandResult
                $0.machineID = "m1"
                $0.sender = "m1"
                $0.requestID = reqID
            }.serializedData()
            env.ciphertext = Data("ok".utf8)
        }
        var replyFrag = PBFragment()
        let replyBytes = try replyEnv.serializedData()
        replyFrag.messageID = Data(repeating: 7, count: 16)
        replyFrag.index = 0
        replyFrag.count = 1
        replyFrag.ciphertextLength = UInt32(replyBytes.count)
        replyFrag.ciphertextSha256 = Data(SHA256.hash(data: replyBytes))
        replyFrag.pathGeneration = 1
        replyFrag.fragment = replyBytes
        _ = try #require(pc102.channels[0]).send(try replyFrag.serializedData())

        let resolved = try await rpcReply
        #expect(resolved.ciphertext == Data("ok".utf8))

        // dcReadStats
        await exec.dcReadStats(.with { $0.pcID = 101 })
        #expect(emitted.items.contains { if case .directDcStats(let s)? = $0.transport.event { return s.pcID == 101 }; return false })

        // Closing 101 by Core must NOT emit directPcClosed for 101; peer 102 sees transient
        // disconnected without prematurely closing, then closes when it transitions to failed.
        exec.pcClose(.with { $0.pcID = 101; $0.reason = "done" })
        try await emitted.wait { items in
            items.contains(where: {
                if case .directPcState(let s)? = $0.transport.event { return s.pcID == 102 && s.kind == .conn && s.value == "disconnected" }
                return false
            })
        }
        #expect(!emitted.items.contains { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 102 }; return false })
        pc102.listener.onConnectionStateChange(.failed)
        try await emitted.wait { items in
            items.contains(where: { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 102 }; return false })
        }
        let closedFor101 = emitted.items.filter { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 101 }; return false }.count
        let closedFor102 = emitted.items.filter { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 102 }; return false }.count
        #expect(closedFor101 == 0)
        #expect(closedFor102 == 1)
    }

    @Test(.timeLimit(.minutes(1))) func blockingPcCloseDoesNotBlockExecutor() async throws {
        let net = FakeRtcNet()
        let netSignal = AsyncSignal()
        net.onEvent = { netSignal.signal() }
        let factory = FakeRtcFactory(net: net)
        let emitted = Recorder<PBCoreEvent>()
        let scheduledCloses = Recorder<@Sendable () -> Void>()
        let exec = DirectExecutor(
            emit: { ev in emitted.append(ev) },
            onPushedEvent: { _, _, _, _, _ in },
            factory: factory,
            closeDispatch: { block in scheduledCloses.append(block) }
        )
        defer { net.releaseClose(); exec.close() }

        exec.pcCreate(.with {
            $0.roundID = 20; $0.machineID = "m1"; $0.pcID = 201; $0.use = 0; $0.generation = 1; $0.stunServers = ["stun:127.0.0.1:3478"]
        })
        net.holdClose()
        exec.pcClose(.with { $0.pcID = 201; $0.reason = "done" })

        // pcClose must return synchronously by handing pc.close() to closeDispatch without running it inline.
        #expect(scheduledCloses.items.count == 1)
        #expect(net.closeEntered == 0)
        #expect(net.closeFinished == 0)

        // Drive the recorded close block on a dedicated test queue so it blocks on net.holdClose()
        // without depending on global GCD pool scheduling.
        let closeBlock = try #require(scheduledCloses.items.first)
        let closeQueue = DispatchQueue(label: "test.blocking-pc-close")
        closeQueue.async(execute: closeBlock)

        while net.closeEntered == 0 {
            try Task.checkCancellation()
            await netSignal.wait(ms: 1_000)
        }
        #expect(net.closeFinished == 0)

        // While pc 201's close is blocked inside libwebrtc, DirectExecutor remains unblocked for new work.
        exec.pcCreate(.with {
            $0.roundID = 21; $0.machineID = "m1"; $0.pcID = 202; $0.use = 0; $0.generation = 2; $0.stunServers = ["stun:127.0.0.1:3478"]
        })
        #expect(emitted.items.contains { if case .directPcCreated(let c)? = $0.transport.event { return c.pcID == 202 && c.ok }; return false })

        net.releaseClose()
        while net.closeFinished == 0 {
            try Task.checkCancellation()
            await netSignal.wait(ms: 1_000)
        }
    }

    @Test(.timeLimit(.minutes(1))) func replacedPcLateCallbacksDoNotTouchSuccessor() async throws {
        let net = FakeRtcNet()
        let factory = FakeRtcFactory(net: net)
        let emitted = Recorder<PBCoreEvent>()
        let exec = DirectExecutor(
            emit: { ev in emitted.append(ev) },
            onPushedEvent: { _, _, _, _, _ in },
            factory: factory
        )
        defer { exec.close() }

        exec.pcCreate(.with {
            $0.roundID = 30; $0.machineID = "m1"; $0.pcID = 301; $0.use = 0; $0.generation = 1; $0.stunServers = ["stun:127.0.0.1:3478"]
        })
        let pc1 = try #require(net.all.first)

        // Replace pcID 301 with a fresh PC; pc1 becomes stale.
        exec.pcCreate(.with {
            $0.roundID = 31; $0.machineID = "m1"; $0.pcID = 301; $0.use = 0; $0.generation = 2; $0.stunServers = ["stun:127.0.0.1:3478"]
        })
        let pc2 = try #require(net.all.last)
        #expect(pc1 !== pc2)
        let beforeLate = emitted.items.count

        // Late SDK callbacks from pc1 must be suppressed and must not close pc2.
        pc1.listener.onIceCandidate(RtcIceCandidate(candidate: "candidate:9 1 udp 1 192.0.2.9 9999 typ host", sdpMid: "0", sdpMLineIndex: 0, isSrflx: false))
        pc1.listener.onConnectionStateChange(.failed)
        pc1.channels[0]?.set(.closed)
        await Task.yield()

        let lateEvents = Array(emitted.items.dropFirst(beforeLate))
        #expect(lateEvents.isEmpty)

        // Successor pc2 still describes and reads stats normally.
        await exec.pcDescribe(.with { $0.pcID = 301; $0.offer = true })
        #expect(emitted.items.contains { if case .directPcDescription(let d)? = $0.transport.event { return d.pcID == 301 && d.ok }; return false })
    }

    @Test(.timeLimit(.minutes(1))) func sendTerminalFramePreservesStrictFifoOrderUnderRapidCalls() async throws {
        let net = FakeRtcNet()
        let factory = FakeRtcFactory(net: net)
        let emitted = Recorder<PBCoreEvent>()
        let receivedSeqs = Recorder<UInt64>()

        let exec = DirectExecutor(
            emit: { ev in emitted.append(ev) },
            onPushedEvent: { _, _, _, _, _ in },
            onTerminalOutput: { _, _, _, hdr, _ in
                receivedSeqs.append(hdr.seq)
            },
            factory: factory
        )
        defer { exec.close() }

        // Create paired use=1 PCs: 401 sends via sendTerminalFrame, 402 receives via onTerminalOutput.
        exec.pcCreate(.with {
            $0.roundID = 40; $0.machineID = "m1"; $0.pcID = 401; $0.use = 1; $0.generation = 1; $0.stunServers = ["stun:127.0.0.1:3478"]
        })
        exec.pcCreate(.with {
            $0.roundID = 41; $0.machineID = "m2"; $0.pcID = 402; $0.use = 1; $0.generation = 1; $0.stunServers = ["stun:127.0.0.1:3478"]
        })

        await exec.pcDescribe(.with { $0.pcID = 401; $0.offer = true })
        let offerOpt = emitted.items.compactMap { e -> Data? in
            if case .directPcDescription(let d)? = e.transport.event, d.pcID == 401, d.ok { return d.sdp }
            return nil
        }.last
        let offer = try #require(offerOpt)
        await exec.pcSetRemote(.with { $0.pcID = 402; $0.offer = true; $0.sdp = offer })
        await exec.pcDescribe(.with { $0.pcID = 402; $0.offer = false })
        let answerOpt = emitted.items.compactMap { e -> Data? in
            if case .directPcDescription(let d)? = e.transport.event, d.pcID == 402, d.ok { return d.sdp }
            return nil
        }.last
        let answer = try #require(answerOpt)
        await exec.pcSetRemote(.with { $0.pcID = 401; $0.offer = false; $0.sdp = answer })

        exec.pcConfirm(.with { $0.pcID = 401; $0.machineID = "m1"; $0.use = 1 })
        exec.pcConfirm(.with { $0.pcID = 402; $0.machineID = "m2"; $0.use = 1 })

        try await emitted.wait { items in
            items.filter({ if case .directDcState(let s)? = $0.transport.event { return s.open }; return false }).count >= 2
        }

        // Stall outgoing data channel on backpressure so all rapidly enqueued frames queue before draining.
        let senderPc = try #require(net.all.first)
        let senderDc = try #require(senderPc.channels[0])
        senderDc.setBufferedAmount(128 << 10)

        let totalFrames = 50
        let expected: [UInt64] = (1...UInt64(totalFrames)).map { $0 }
        for seq in expected {
            // Mix single-fragment and multi-fragment (> 16 KiB) payloads to exercise fragmentation ordering too.
            let payloadSize = seq.isMultiple(of: 10) ? 20_000 : 32
            let env = try PBEnvelope.with { env in
                env.header = try PBHeader.with {
                    $0.kind = .terminalOutput
                    $0.machineID = "m2"
                    $0.sender = "m2"
                    $0.seq = seq
                }.serializedData()
                env.ciphertext = Data(repeating: UInt8(truncatingIfNeeded: seq), count: payloadSize)
            }
            exec.sendTerminalFrame(pcId: 401, raw: try env.serializedData())
        }

        // Release backpressure and verify every frame arrives strictly in FIFO call order.
        senderDc.setBufferedAmount(0)
        try await receivedSeqs.wait { $0.count == totalFrames }
        #expect(receivedSeqs.items == expected)
    }

    @Test(.timeLimit(.minutes(1))) func preservesStatsBeforeClosingFailedPcAndEnforcesBoundedTimeout() async throws {
        let net = FakeRtcNet()
        let factory = FakeRtcFactory(net: net)
        let emitted = Recorder<PBCoreEvent>()
        let timeoutGate = TestLatch()
        let timeoutEntered = TestLatch()

        let exec = DirectExecutor(
            emit: { ev in emitted.append(ev) },
            onPushedEvent: { _, _, _, _, _ in },
            factory: factory,
            sleep: { _ in
                await timeoutEntered.open()
                try await timeoutGate.wait()
            },
            failedStatsTimeoutMs: 300,
            closeDispatch: { $0() }
        )
        defer {
            Task { await timeoutGate.open() }
            exec.close()
        }

        // Case 1: disconnected does NOT close PC; failed waits for readStats and emits directDcStats before directPcClosed.
        exec.pcCreate(.with {
            $0.roundID = 50; $0.machineID = "mac"; $0.pcID = 501; $0.use = 1; $0.generation = 1
        })
        let pc1 = try #require(net.all.last)
        let statsGate1 = TestLatch()
        let statsEntered1 = TestLatch()
        pc1.readStatsHandler = {
            await statsEntered1.open()
            try? await statsGate1.wait()
            return PBCoreDirectStatsReport.with { $0.iceState = "failed" }
        }
        try #require(pc1.channels[0]).set(.open)
        pc1.listener.onConnectionStateChange(.connected)
        exec.pcConfirm(.with { $0.pcID = 501; $0.machineID = "mac"; $0.use = 1 })

        pc1.listener.onConnectionStateChange(.disconnected)
        #expect(!emitted.items.contains { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 501 }; return false })

        pc1.listener.onConnectionStateChange(.failed)
        try await statsEntered1.wait(timeoutMs: 2_000, label: "stats entered on pc1 failure")
        // Still not closed while stats is in flight and timeout hasn't fired.
        #expect(!emitted.items.contains { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 501 }; return false })

        // Release stats: directDcStats must arrive before directPcClosed.
        await statsGate1.open()
        try await emitted.wait { items in
            items.contains { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 501 }; return false }
        }
        let statsIdx = try #require(emitted.items.firstIndex {
            if case .directDcStats(let s)? = $0.transport.event { return s.pcID == 501 && s.report.iceState == "failed" }
            return false
        })
        let closedIdx = try #require(emitted.items.firstIndex {
            if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 501 }
            return false
        })
        #expect(statsIdx < closedIdx)

        // Case 2: hung readStats is bounded by failedStatsTimeoutMs; late stats resolution is abandoned.
        let timeoutGate2 = TestLatch()
        let timeoutEntered2 = TestLatch()
        let emitted2 = Recorder<PBCoreEvent>()
        let exec2 = DirectExecutor(
            emit: { ev in emitted2.append(ev) },
            onPushedEvent: { _, _, _, _, _ in },
            factory: factory,
            sleep: { _ in
                await timeoutEntered2.open()
                try await timeoutGate2.wait()
            },
            failedStatsTimeoutMs: 300,
            closeDispatch: { $0() }
        )
        defer {
            Task { await timeoutGate2.open() }
            exec2.close()
        }

        exec2.pcCreate(.with {
            $0.roundID = 51; $0.machineID = "mac"; $0.pcID = 502; $0.use = 1; $0.generation = 1
        })
        let pc2 = try #require(net.all.last)
        let hungStatsGate = TestLatch()
        pc2.readStatsHandler = {
            try? await hungStatsGate.wait()
            return PBCoreDirectStatsReport.with { $0.iceState = "late-hung" }
        }
        try #require(pc2.channels[0]).set(.open)
        pc2.listener.onConnectionStateChange(.connected)
        exec2.pcConfirm(.with { $0.pcID = 502; $0.machineID = "mac"; $0.use = 1 })

        pc2.listener.onConnectionStateChange(.failed)
        try await timeoutEntered2.wait(timeoutMs: 2_000, label: "failure timeout armed")
        #expect(!emitted2.items.contains { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 502 }; return false })

        // Fire the bounded timeout: PC closes without waiting for hung stats.
        await timeoutGate2.open()
        try await emitted2.wait { items in
            items.contains { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 502 }; return false }
        }

        // Now release hung stats and verify late directDcStats is abandoned.
        await hungStatsGate.open()
        await Task.yield()
        #expect(!emitted2.items.contains { if case .directDcStats(let s)? = $0.transport.event { return s.pcID == 502 }; return false })
    }

    @Test(.timeLimit(.minutes(1))) func directSignalFramesBypassBlockedMainStreamQueue() async throws {
        // Wire helper classification checks (fields 11 and 12 vs non-signaling frames).
        var deliveryFrame = PBServerFrame()
        deliveryFrame.peerFrameDelivery.fromDevice = Data("dev-mac".utf8)
        deliveryFrame.peerFrameDelivery.frameID = Data([1, 2, 3])
        deliveryFrame.peerFrameDelivery.sealed = Data("sig-payload".utf8)
        let deliveryBytes = try deliveryFrame.serializedData()
        #expect(isDirectSignalServerFrame(deliveryBytes))

        var resultFrame = PBServerFrame()
        resultFrame.peerFrameResult.frameID = Data([4, 5, 6])
        resultFrame.peerFrameResult.status = .delivered
        let resultBytes = try resultFrame.serializedData()
        #expect(isDirectSignalServerFrame(resultBytes))

        var heartbeatFrame = PBServerFrame()
        heartbeatFrame.heartbeat = PBHeartbeat()
        let heartbeatBytes = try heartbeatFrame.serializedData()
        #expect(!isDirectSignalServerFrame(heartbeatBytes))
        #expect(!isDirectSignalServerFrame(Data()))

        // Stream-level fast-path: block normal frame processing on a latch, then deliver
        // both field 11 and field 12 signaling frames and verify they arrive immediately.
        final class ScriptedStream: FrameStream, @unchecked Sendable {
            private let queue: AsyncStream<Data>.Continuation
            private var iterator: AsyncStream<Data>.Iterator
            private let lock = NSLock()
            private var endCont: CheckedContinuation<PathEnd, Never>?
            private var finished = false

            init() {
                var cont: AsyncStream<Data>.Continuation!
                let stream = AsyncStream<Data> { cont = $0 }
                self.queue = cont
                self.iterator = stream.makeAsyncIterator()
            }
            func push(_ data: Data) { queue.yield(data) }
            func opened() async -> Bool { true }
            func receive() async throws -> Data {
                if let next = await iterator.next() { return next }
                throw PathChanged()
            }
            func send(_ data: Data, done: @escaping @Sendable (Error?) -> Void) { done(nil) }
            func cancel() {
                queue.finish()
                let c: CheckedContinuation<PathEnd, Never>? = lock.withLock {
                    finished = true
                    defer { endCont = nil }
                    return endCont
                }
                c?.resume(returning: PathEnd(closeCode: nil, error: nil))
            }
            func close() { cancel() }
            func ended() async -> PathEnd {
                await withCheckedContinuation { c in
                    let done = lock.withLock { () -> Bool in
                        if finished { return true }
                        endCont = c
                        return false
                    }
                    if done { c.resume(returning: PathEnd(closeCode: nil, error: nil)) }
                }
            }
        }

        final class ScriptedPath: Path, @unchecked Sendable {
            let stream = ScriptedStream()
            func openStream(_ path: String, hello: Data) -> any FrameStream { stream }
            func openStream(_ path: String, hello: Data, pingMs: Int64) -> any FrameStream { stream }
        }

        let path = ScriptedPath()
        let acct = Account(server: "https://example.com", deviceId: "dev-1", accountId: "acct-1")
        let remote = try Remote(account: acct, http: HTTP(), relayPath: path)
        defer { remote.close() }

        let normalEntered = TestLatch()
        let normalGate = TestLatch()
        let signalHoldEntered = TestLatch()
        let signalHoldCancelled = TestLatch()
        let signalHoldGate = TestLatch()
        let deliveredSignals = Recorder<Data>()

        await remote.openStream(
            legId: 7,
            helloFrame: Data([0x01]),
            callbacks: Remote.StreamCallbacks(
                onRawFrame: { _, raw in
                    if isDirectSignalServerFrame(raw) {
                        deliveredSignals.append(raw)
                        if deliveredSignals.items.count == 3 {
                            await signalHoldEntered.open()
                            await withTaskCancellationHandler {
                                try? await signalHoldGate.wait()
                            } onCancel: {
                                Task { await signalHoldCancelled.open() }
                            }
                        }
                        return
                    }
                    await normalEntered.open()
                    try? await normalGate.wait()
                },
                onClosed: { _ in }
            )
        )
        defer {
            Task { await normalGate.open() }
            Task { await signalHoldGate.open() }
        }

        // Push a normal frame that blocks processStream's consumer, followed by signaling frames.
        path.stream.push(heartbeatBytes)
        try await normalEntered.wait(timeoutMs: 2_000, label: "normal frame entered")

        path.stream.push(deliveryBytes)
        path.stream.push(resultBytes)

        try await deliveredSignals.wait { $0.count == 2 }
        #expect(deliveredSignals.items == [deliveryBytes, resultBytes])

        // Closing Remote must finish signalQueue and cancel signalTask just like closeStream.
        path.stream.push(deliveryBytes)
        try await signalHoldEntered.wait(timeoutMs: 2_000, label: "third signal entered")
        remote.close()
        try await signalHoldCancelled.wait(timeoutMs: 2_000, label: "signalTask cancelled by remote.close")
    }
}
