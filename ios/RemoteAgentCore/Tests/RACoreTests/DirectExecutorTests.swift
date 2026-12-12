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
        let exec = DirectExecutor(emit: { ev in emitted.append(ev) })

        let rawPeerFrame = Data([0x0A, 0x06, 0xDE, 0xAD, 0xBE, 0xEF, 0x01, 0x02])
        let signalEff = PBCoreDirectSignalSendEffect.with {
            $0.rawPeerFrame = rawPeerFrame
        }
        #expect(!exec.signalSend(signalEff))
        let stream = FakeFrameStream()
        exec.attachLeg(stream)
        #expect(!exec.signalSend(PBCoreDirectSignalSendEffect()))
        #expect(exec.signalSend(signalEff))
        #expect(stream.sent == [rawPeerFrame])
        exec.detachLeg(stream)
        #expect(!exec.signalSend(signalEff))
    }

    @Test(.timeLimit(.minutes(1))) func peerConnectionLifecycleBytePipeAndStatsEvents() async throws {
        let net = FakeRtcNet()
        let factory = FakeRtcFactory(net: net)
        let emitted = Recorder<PBCoreEvent>()

        let exec = DirectExecutor(
            emit: { ev in emitted.append(ev) },
            factory: factory
        )
        defer { exec.close() }

        // Sending on an unknown PC immediately reports not_ready with handedOff = false.
        exec.dcSendMessage(.with { $0.pcID = 999; $0.sendID = 1; $0.payload = Data("nope".utf8) })
        #expect(emitted.items.contains {
            if case .directDcSendResult(let r)? = $0.transport.event {
                return r.pcID == 999 && r.sendID == 1 && !r.ok && !r.handedOff && r.error == "not_ready"
            }
            return false
        })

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

        // Send opaque bytes via dcSendMessage: emits DirectDcSendResult(ok=true, handedOff=true)
        // and peer 102 emits DirectDcMessageReceived with the exact bytes without decoding PBEnvelope.
        let reqPayload = Data("opaque-req-bytes".utf8)
        exec.dcSendMessage(.with { $0.pcID = 101; $0.sendID = 42; $0.payload = reqPayload })
        try await emitted.wait { items in
            items.contains {
                if case .directDcSendResult(let r)? = $0.transport.event {
                    return r.pcID == 101 && r.sendID == 42 && r.ok && r.handedOff
                }
                return false
            } && items.contains {
                if case .directDcMessageReceived(let m)? = $0.transport.event {
                    return m.pcID == 102 && m.rawEnvelope == reqPayload
                }
                return false
            }
        }

        // Sending opaque reply bytes from peer 102 back to 101 arrives verbatim as DirectDcMessageReceived.
        let pc102 = try #require(net.all.last)
        let replyBytes = Data("opaque-reply-bytes".utf8)
        var replyFrag = PBFragment()
        replyFrag.messageID = Data(repeating: 7, count: 16)
        replyFrag.index = 0
        replyFrag.count = 1
        replyFrag.ciphertextLength = UInt32(replyBytes.count)
        replyFrag.ciphertextSha256 = Data(SHA256.hash(data: replyBytes))
        replyFrag.pathGeneration = 1
        replyFrag.fragment = replyBytes
        _ = try #require(pc102.channels[0]).send(try replyFrag.serializedData())

        try await emitted.wait { items in
            items.contains {
                if case .directDcMessageReceived(let m)? = $0.transport.event {
                    return m.pcID == 101 && m.rawEnvelope == replyBytes
                }
                return false
            }
        }

        // dcReadStats
        await exec.dcReadStats(.with { $0.pcID = 101 })
        #expect(emitted.items.contains { if case .directDcStats(let s)? = $0.transport.event { return s.pcID == 101 }; return false })

        // Closing 101 by Core must NOT emit directPcClosed for 101; peer 102 reports
        // disconnected and failed states without locally closing, and only closes on closed.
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
            items.contains(where: {
                if case .directPcState(let s)? = $0.transport.event { return s.pcID == 102 && s.kind == .conn && s.value == "failed" }
                return false
            })
        }
        #expect(!emitted.items.contains { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 102 }; return false })
        pc102.listener.onConnectionStateChange(.closed)
        try await emitted.wait { items in
            items.contains(where: { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 102 }; return false })
        }
        let closedFor101 = emitted.items.filter { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 101 }; return false }.count
        let closedFor102 = emitted.items.filter { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 102 }; return false }.count
        #expect(closedFor101 == 0)
        #expect(closedFor102 == 1)
    }

    @Test(.timeLimit(.minutes(1))) func dcCancelSendAndPcCloseReportExactHandedOff() async throws {
        let net = FakeRtcNet()
        let factory = FakeRtcFactory(net: net)
        let emitted = Recorder<PBCoreEvent>()
        let exec = DirectExecutor(emit: { ev in emitted.append(ev) }, factory: factory, closeDispatch: { $0() })
        defer { exec.close() }

        exec.pcCreate(.with { $0.roundID = 11; $0.machineID = "m1"; $0.pcID = 601; $0.use = 0; $0.generation = 1 })
        exec.pcCreate(.with { $0.roundID = 12; $0.machineID = "m2"; $0.pcID = 602; $0.use = 0; $0.generation = 1 })
        await exec.pcDescribe(.with { $0.pcID = 601; $0.offer = true })
        let offerOpt = emitted.items.compactMap { e -> Data? in
            if case .directPcDescription(let d)? = e.transport.event, d.pcID == 601, d.ok { return d.sdp }
            return nil
        }.last
        let offer = try #require(offerOpt)
        await exec.pcSetRemote(.with { $0.pcID = 602; $0.offer = true; $0.sdp = offer })
        await exec.pcDescribe(.with { $0.pcID = 602; $0.offer = false })
        let answerOpt = emitted.items.compactMap { e -> Data? in
            if case .directPcDescription(let d)? = e.transport.event, d.pcID == 602, d.ok { return d.sdp }
            return nil
        }.last
        let answer = try #require(answerOpt)
        await exec.pcSetRemote(.with { $0.pcID = 601; $0.offer = false; $0.sdp = answer })
        exec.pcConfirm(.with { $0.pcID = 601; $0.machineID = "m1"; $0.use = 0 })
        exec.pcConfirm(.with { $0.pcID = 602; $0.machineID = "m2"; $0.use = 0 })
        try await emitted.wait { items in
            items.filter({ if case .directDcState(let s)? = $0.transport.event { return s.open }; return false }).count >= 2
        }

        let senderPc = try #require(net.all.first)
        let senderDc = try #require(senderPc.channels[0])

        // 1. dcCancelSend before handoff (blocked on bufferedAmount > 64 KiB):
        //    emits ok=false, handedOff=false, and sends zero bytes even after backpressure clears.
        senderDc.setBufferedAmount(128 << 10)
        exec.dcSendMessage(.with { $0.pcID = 601; $0.sendID = 10; $0.payload = Data("blocked-before-handoff".utf8) })
        exec.dcCancelSend(.with { $0.pcID = 601; $0.sendID = 10 })
        let cancelPreOpt = emitted.items.compactMap { e -> PBCoreDirectDcSendResultEvent? in
            if case .directDcSendResult(let r)? = e.transport.event, r.sendID == 10 { return r }
            return nil
        }.first
        let cancelPre = try #require(cancelPreOpt)
        #expect(!cancelPre.ok && !cancelPre.handedOff && cancelPre.error == "canceled")
        senderDc.setBufferedAmount(0)
        // Follow up with a real send to confirm the FIFO chain drained cleanly and zero bytes of send 10 went out.
        let sentinel = Data("after-cancel".utf8)
        exec.dcSendMessage(.with { $0.pcID = 601; $0.sendID = 11; $0.payload = sentinel })
        try await emitted.wait { items in
            items.contains {
                if case .directDcMessageReceived(let m)? = $0.transport.event {
                    return m.pcID == 602 && m.rawEnvelope == sentinel
                }
                return false
            }
        }
        #expect(senderDc.sentCount == 1)
        let resultsFor10 = emitted.items.filter {
            if case .directDcSendResult(let r)? = $0.transport.event { return r.sendID == 10 }
            return false
        }
        #expect(resultsFor10.count == 1)

        // 2. dcCancelSend AFTER fragment 0 handoff (multi-fragment write paused before fragment 1):
        //    must report handedOff=true, never handedOff=false.
        let frag0Sent = TestLatch()
        senderDc.onSend = { [weak senderDc] _ in
            senderDc?.setBufferedAmount(128 << 10)
            Task { await frag0Sent.open() }
        }
        let multiPayload = Data(repeating: 0xAB, count: 40_000)
        exec.dcSendMessage(.with { $0.pcID = 601; $0.sendID = 20; $0.payload = multiPayload })
        try await frag0Sent.wait()
        senderDc.onSend = nil
        exec.dcCancelSend(.with { $0.pcID = 601; $0.sendID = 20 })
        try await emitted.wait { items in
            items.contains {
                if case .directDcSendResult(let r)? = $0.transport.event { return r.sendID == 20 }
                return false
            }
        }
        let cancelPostOpt = emitted.items.compactMap { e -> PBCoreDirectDcSendResultEvent? in
            if case .directDcSendResult(let r)? = e.transport.event, r.sendID == 20 { return r }
            return nil
        }.first
        let cancelPost = try #require(cancelPostOpt)
        #expect(!cancelPost.ok && cancelPost.handedOff && cancelPost.error == "canceled")

        // 3. SDK-initiated PC close while a write is queued before handoff:
        //    flushes DirectDcSendResult(ok=false, handedOff=false) strictly BEFORE DirectPcClosedEvent.
        senderDc.setBufferedAmount(128 << 10)
        exec.dcSendMessage(.with { $0.pcID = 601; $0.sendID = 30; $0.payload = Data("queued-on-close".utf8) })
        senderPc.listener.onConnectionStateChange(.closed)
        try await emitted.wait { items in
            items.contains {
                if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 601 }
                return false
            }
        }
        let events = emitted.items
        let sendResultIdx = try #require(events.firstIndex {
            if case .directDcSendResult(let r)? = $0.transport.event { return r.sendID == 30 }
            return false
        })
        let pcClosedIdx = try #require(events.firstIndex {
            if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 601 }
            return false
        })
        #expect(sendResultIdx < pcClosedIdx)
        if case .directDcSendResult(let r)? = events[sendResultIdx].transport.event {
            #expect(!r.ok && !r.handedOff)
        } else {
            Issue.record("expected directDcSendResult at sendResultIdx")
        }
    }

    @Test(.timeLimit(.minutes(1))) func nativePcCloseWaitsForInFlightHandedOffSendResultBeforeDirectPcClosed() async throws {
        let net = FakeRtcNet()
        let factory = FakeRtcFactory(net: net)
        let emitted = Recorder<PBCoreEvent>()
        let sendEmitEntered = TestLatch()
        let releaseSendEmit = DispatchSemaphore(value: 0)
        let closeGate = TestLatch()
        let closeDone = TestLatch()

        let exec = DirectExecutor(
            emit: { ev in
                if case .directDcSendResult(let r)? = ev.transport.event, r.sendID == 77 {
                    Task { await sendEmitEntered.open() }
                    releaseSendEmit.wait()
                }
                emitted.append(ev)
            },
            factory: factory,
            closeDispatch: { $0() }
        )
        exec.setOnBeforeAwaitSendEmitForTesting { sendId in
            if sendId == 77 {
                Task { await closeGate.open() }
            }
        }
        defer {
            exec.setOnBeforeAwaitSendEmitForTesting(nil)
            releaseSendEmit.signal()
            exec.close()
        }

        exec.pcCreate(.with { $0.roundID = 31; $0.machineID = "m1"; $0.pcID = 701; $0.use = 0; $0.generation = 1 })
        exec.pcCreate(.with { $0.roundID = 32; $0.machineID = "m2"; $0.pcID = 702; $0.use = 0; $0.generation = 1 })
        await exec.pcDescribe(.with { $0.pcID = 701; $0.offer = true })
        let offerOpt = emitted.items.compactMap { e -> Data? in
            if case .directPcDescription(let d)? = e.transport.event, d.pcID == 701, d.ok { return d.sdp }
            return nil
        }.last
        let offer = try #require(offerOpt)
        await exec.pcSetRemote(.with { $0.pcID = 702; $0.offer = true; $0.sdp = offer })
        await exec.pcDescribe(.with { $0.pcID = 702; $0.offer = false })
        let answerOpt = emitted.items.compactMap { e -> Data? in
            if case .directPcDescription(let d)? = e.transport.event, d.pcID == 702, d.ok { return d.sdp }
            return nil
        }.last
        let answer = try #require(answerOpt)
        await exec.pcSetRemote(.with { $0.pcID = 701; $0.offer = false; $0.sdp = answer })
        exec.pcConfirm(.with { $0.pcID = 701; $0.machineID = "m1"; $0.use = 0 })
        exec.pcConfirm(.with { $0.pcID = 702; $0.machineID = "m2"; $0.use = 0 })
        try await emitted.wait { items in
            items.filter({ if case .directDcState(let s)? = $0.transport.event { return s.open }; return false }).count >= 2
        }

        let senderPc = try #require(net.all.first)

        // Send 77 hands off and completes writeNow, then pauses inside emit() after settleSend marked it settled.
        exec.dcSendMessage(.with { $0.pcID = 701; $0.sendID = 77; $0.payload = Data("handed-off-before-close".utf8) })
        try await sendEmitEntered.wait()

        // Trigger native PC close on a separate queue while send 77's DirectDcSendResultEvent is still in flight.
        let closeQueue = DispatchQueue(label: "test.native-pc-close-order")
        closeQueue.async {
            senderPc.listener.onConnectionStateChange(.closed)
            Task {
                await closeDone.open()
                await closeGate.open()
            }
        }

        // Wait until native close either enters the send-emission wait (fixed) or finishes early (buggy).
        try await closeGate.wait()
        let closedWhileSendInFlight = emitted.items.contains {
            if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 701 }
            return false
        }
        releaseSendEmit.signal()
        try await closeDone.wait()

        try await emitted.wait { items in
            let hasResult = items.contains {
                if case .directDcSendResult(let r)? = $0.transport.event { return r.sendID == 77 }
                return false
            }
            let hasClosed = items.contains {
                if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 701 }
                return false
            }
            return hasResult && hasClosed
        }

        #expect(!closedWhileSendInFlight, "DirectPcClosedEvent must wait until in-flight DirectDcSendResultEvent finishes emitting")
        let events = emitted.items
        let resultsFor77 = events.compactMap { e -> PBCoreDirectDcSendResultEvent? in
            if case .directDcSendResult(let r)? = e.transport.event, r.sendID == 77 { return r }
            return nil
        }
        #expect(resultsFor77.count == 1)
        let sendResultIdx = try #require(events.firstIndex {
            if case .directDcSendResult(let r)? = $0.transport.event { return r.sendID == 77 }
            return false
        })
        let pcClosedIdx = try #require(events.firstIndex {
            if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 701 }
            return false
        })
        #expect(sendResultIdx < pcClosedIdx, "DirectDcSendResultEvent must be emitted strictly before DirectPcClosedEvent")
        #expect(resultsFor77[0].ok && resultsFor77[0].handedOff)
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
        pc1.listener.onIceCandidate(RtcIceCandidate(candidate: "candidate:9 1 udp 1 192.0.2.9 9999 typ host", sdpMid: "0", sdpMLineIndex: 0))
        pc1.listener.onConnectionStateChange(.failed)
        pc1.channels[0]?.set(.closed)
        await Task.yield()

        let lateEvents = Array(emitted.items.dropFirst(beforeLate))
        #expect(lateEvents.isEmpty)

        // Successor pc2 still describes and reads stats normally.
        await exec.pcDescribe(.with { $0.pcID = 301; $0.offer = true })
        #expect(emitted.items.contains { if case .directPcDescription(let d)? = $0.transport.event { return d.pcID == 301 && d.ok }; return false })
    }

    @Test(.timeLimit(.minutes(1))) func dcSendMessageFireAndForgetPreservesStrictFifoOrderUnderRapidCalls() async throws {
        let net = FakeRtcNet()
        let factory = FakeRtcFactory(net: net)
        let emitted = Recorder<PBCoreEvent>()
        let receivedFrames = Recorder<Data>()

        let exec = DirectExecutor(
            emit: { ev in
                emitted.append(ev)
                if case .directDcMessageReceived(let msg)? = ev.transport.event, msg.pcID == 402 {
                    receivedFrames.append(msg.rawEnvelope)
                }
            },
            factory: factory
        )
        defer { exec.close() }

        // Create paired use=1 PCs: 401 sends via dcSendMessage(sendID: 0), 402 emits DirectDcMessageReceived.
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
        var expected: [Data] = []
        for seq in 1...totalFrames {
            // Mix single-fragment and multi-fragment (> 16 KiB) payloads to exercise fragmentation ordering too.
            let payloadSize = seq.isMultiple(of: 10) ? 20_000 : 32
            let raw = Data("seq-\(seq):".utf8) + Data(repeating: UInt8(truncatingIfNeeded: seq), count: payloadSize)
            expected.append(raw)
            exec.dcSendMessage(.with { $0.pcID = 401; $0.sendID = 0; $0.payload = raw })
        }

        // Release backpressure and verify every frame arrives strictly in FIFO call order
        // without emitting DirectDcSendResultEvent for fire-and-forget (sendID == 0).
        senderDc.setBufferedAmount(0)
        try await receivedFrames.wait { $0.count == totalFrames }
        #expect(receivedFrames.items == expected)
        let sendResults = emitted.items.filter {
            if case .directDcSendResult? = $0.transport.event { return true }
            return false
        }
        #expect(sendResults.isEmpty)
    }

    @Test(.timeLimit(.minutes(1))) func reportsFailedStateWithoutClosingAndHandlesMissingOrLateStats() async throws {
        let net = FakeRtcNet()
        let factory = FakeRtcFactory(net: net)
        let emitted = Recorder<PBCoreEvent>()

        let exec = DirectExecutor(
            emit: { ev in emitted.append(ev) },
            factory: factory,
            closeDispatch: { $0() }
        )
        defer { exec.close() }

        // Missing PC reports failed=true immediately so Core can end its failure-close wait.
        await exec.dcReadStats(.with { $0.pcID = 999 })
        #expect(emitted.items.contains {
            if case .directDcStats(let s)? = $0.transport.event { return s.pcID == 999 && s.failed }
            return false
        })

        // Disconnected and failed only emit DirectPcState(CONN, ...) without locally closing the PC.
        exec.pcCreate(.with {
            $0.roundID = 50; $0.machineID = "mac"; $0.pcID = 501; $0.use = 1; $0.generation = 1
        })
        let pc1 = try #require(net.all.last)
        let statsGate = TestLatch()
        let statsEntered = TestLatch()
        pc1.readStatsHandler = {
            await statsEntered.open()
            try? await statsGate.wait()
            return PBCoreDirectStatsReport.with { $0.dtlsState = "failed" }
        }
        try #require(pc1.channels[0]).set(.open)
        pc1.listener.onConnectionStateChange(.connected)
        exec.pcConfirm(.with { $0.pcID = 501; $0.machineID = "mac"; $0.use = 1 })

        pc1.listener.onConnectionStateChange(.disconnected)
        pc1.listener.onConnectionStateChange(.failed)
        #expect(emitted.items.contains {
            if case .directPcState(let s)? = $0.transport.event { return s.pcID == 501 && s.kind == .conn && s.value == "disconnected" }
            return false
        })
        #expect(emitted.items.contains {
            if case .directPcState(let s)? = $0.transport.event { return s.pcID == 501 && s.kind == .conn && s.value == "failed" }
            return false
        })
        #expect(!emitted.items.contains { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 501 }; return false })

        // Core-driven dcReadStats succeeds while PC is open, then Core pcClose closes cleanly.
        let statsTask = Task { await exec.dcReadStats(.with { $0.pcID = 501 }) }
        try await statsEntered.wait()
        await statsGate.open()
        await statsTask.value
        #expect(emitted.items.contains {
            if case .directDcStats(let s)? = $0.transport.event { return s.pcID == 501 && !s.failed && s.report.dtlsState == "failed" }
            return false
        })
        exec.pcClose(.with { $0.pcID = 501; $0.reason = "pc_failed" })
        #expect(!emitted.items.contains { if case .directPcClosed(let c)? = $0.transport.event { return c.pcID == 501 }; return false })

        // Late stats resolving after Core pcClose must be dropped.
        exec.pcCreate(.with {
            $0.roundID = 51; $0.machineID = "mac"; $0.pcID = 502; $0.use = 1; $0.generation = 1
        })
        let pc2 = try #require(net.all.last)
        let hungEntered = TestLatch()
        let hungGate = TestLatch()
        pc2.readStatsHandler = {
            await hungEntered.open()
            try? await hungGate.wait()
            return PBCoreDirectStatsReport.with { $0.dtlsState = "late-hung" }
        }
        let lateStatsTask = Task { await exec.dcReadStats(.with { $0.pcID = 502 }) }
        try await hungEntered.wait()
        exec.pcClose(.with { $0.pcID = 502; $0.reason = "pc_failed" })
        await hungGate.open()
        await lateStatsTask.value
        #expect(!emitted.items.contains { if case .directDcStats(let s)? = $0.transport.event { return s.pcID == 502 }; return false })

        // Stats timeout/failure (nil report) on an active PC reports failed=true so Core ends its wait early.
        exec.pcCreate(.with {
            $0.roundID = 52; $0.machineID = "mac"; $0.pcID = 503; $0.use = 1; $0.generation = 1
        })
        let pc3 = try #require(net.all.last)
        pc3.readStatsHandler = { nil }
        await exec.dcReadStats(.with { $0.pcID = 503 })
        #expect(emitted.items.contains {
            if case .directDcStats(let s)? = $0.transport.event { return s.pcID == 503 && s.failed }
            return false
        })

        // Local close propagates a non-empty close reason in DirectPcClosedEvent.
        try #require(pc3.channels[0]).set(.open)
        pc3.listener.onConnectionStateChange(.connected)
        exec.pcConfirm(.with { $0.pcID = 503; $0.machineID = "mac"; $0.use = 1 })
        try #require(pc3.channels[0]).set(.closed)
        #expect(emitted.items.contains {
            if case .directPcClosed(let c)? = $0.transport.event {
                return c.pcID == 503 && c.reason == "dc0_closed"
            }
            return false
        })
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
        let cleanupGates: () async -> Void = {
            await normalGate.open()
            await signalHoldGate.open()
        }
        do {
            // Push a normal frame that blocks processStream's consumer, followed by signaling frames.
            path.stream.push(heartbeatBytes)
            try await normalEntered.wait()

            path.stream.push(deliveryBytes)
            path.stream.push(resultBytes)

            try await deliveredSignals.wait { $0.count == 2 }
            #expect(deliveredSignals.items == [deliveryBytes, resultBytes])

            // Closing Remote must finish signalQueue and cancel signalTask just like closeStream.
            path.stream.push(deliveryBytes)
            try await signalHoldEntered.wait()
            remote.close()
            try await signalHoldCancelled.wait()

            // Opening a stream after close must be a no-op and must not spawn leaked signal/receive tasks.
            let postCloseClosed = Recorder<PBCoreStreamClosedEvent>()
            await remote.openStream(
                legId: 8,
                helloFrame: Data(),
                callbacks: Remote.StreamCallbacks(
                    onRawFrame: { _, _ in },
                    onClosed: { postCloseClosed.append($0) }
                )
            )
            #expect(postCloseClosed.items.isEmpty)
            await cleanupGates()
        } catch {
            await cleanupGates()
            throw error
        }
    }

    @Test(.timeLimit(.minutes(1))) func openStreamMapsPlatformCloseEventsToStructuredReason() async throws {
        final class CloseScriptedStream: FrameStream, @unchecked Sendable {
            private let frames: [Data]
            private var index = 0
            private let end: PathEnd
            private let lock = NSLock()

            init(frames: [Data] = [], end: PathEnd) {
                self.frames = frames
                self.end = end
            }

            func opened() async -> Bool { true }
            func receive() async throws -> Data {
                let next: Data? = lock.withLock {
                    guard index < frames.count else { return nil }
                    defer { index += 1 }
                    return frames[index]
                }
                if let next { return next }
                throw PathChanged()
            }
            func send(_ data: Data, done: @escaping @Sendable (Error?) -> Void) { done(nil) }
            func cancel() {}
            func close() {}
            func ended() async -> PathEnd { end }
        }

        final class CloseScriptedPath: Path, @unchecked Sendable {
            private let lock = NSLock()
            private var nextStream: any FrameStream = CloseScriptedStream(end: PathEnd(closeCode: nil, error: nil))
            func setNext(_ s: any FrameStream) { lock.withLock { nextStream = s } }
            func openStream(_ path: String, hello: Data) -> any FrameStream { lock.withLock { nextStream } }
            func openStream(_ path: String, hello: Data, pingMs: Int64) -> any FrameStream { lock.withLock { nextStream } }
        }

        let cases: [(name: String, stream: CloseScriptedStream, wantReason: PBCoreStreamCloseReason, wantCode: UInt32)] = [
            ("policy_1008", CloseScriptedStream(end: PathEnd(closeCode: 1008, error: nil)), .policyViolation, 1008),
            ("normal_1000", CloseScriptedStream(end: PathEnd(closeCode: 1000, error: nil)), .disconnected, 1000),
            ("dns_unresolved", CloseScriptedStream(end: PathEnd(closeCode: nil, error: URLError(.cannotFindHost))), .unresolvedHost, 0),
            ("timeout", CloseScriptedStream(end: PathEnd(closeCode: nil, error: URLError(.timedOut))), .timeout, 0),
            ("transport_error", CloseScriptedStream(end: PathEnd(closeCode: nil, error: URLError(.networkConnectionLost))), .transportError, 0),
            ("oversized_frame", CloseScriptedStream(frames: [Data(count: (2 << 20) + 1)], end: PathEnd(closeCode: nil, error: nil)), .backlogOverflow, 0),
        ]

        let path = CloseScriptedPath()
        let acct = Account(server: "https://example.com", deviceId: "dev-1", accountId: "acct-1")
        let remote = try Remote(account: acct, http: HTTP(), relayPath: path)
        defer { remote.close() }

        for (idx, tc) in cases.enumerated() {
            path.setNext(tc.stream)
            let closedRecorder = Recorder<PBCoreStreamClosedEvent>()
            await remote.openStream(
                legId: UInt64(idx + 1),
                helloFrame: Data([0x01]),
                callbacks: Remote.StreamCallbacks(
                    onRawFrame: { _, _ in },
                    onClosed: { ev in closedRecorder.append(ev) }
                )
            )
            try await closedRecorder.wait { $0.count == 1 }
            let ev = closedRecorder.items[0]
            #expect(ev.reason == tc.wantReason, "\(tc.name): got \(ev.reason)")
            #expect(ev.wsCloseCode == tc.wantCode, "\(tc.name): got code \(ev.wsCloseCode)")
        }
    }
}
