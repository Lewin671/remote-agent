import CryptoKit
import Foundation
import RAProto
import Testing

@testable import RACore

@Suite struct DirectChannelTests {
    @Test(.timeLimit(.minutes(1))) func validateMinimalSDPRules() throws {
        let valid = "v=0\r\nm=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\na=fingerprint:sha-256 00:11\r\n"
        #expect(try validateMinimalSDP(Data(valid.utf8)) == valid)

        #expect(throws: PathChanged.self) { _ = try validateMinimalSDP(Data()) }
        #expect(throws: PathChanged.self) {
            _ = try validateMinimalSDP(Data([0xEF, 0xBB, 0xBF]) + Data(valid.utf8))
        }
        #expect(throws: PathChanged.self) {
            _ = try validateMinimalSDP(Data("v=0\nm=application 9\na=fingerprint:sha-256 00\r\n".utf8))
        }
        #expect(throws: PathChanged.self) {
            _ = try validateMinimalSDP(Data("v=0\r\nm=application 9 UDP/DTLS/SCTP\r\n".utf8))
        }
    }

    @Test(.timeLimit(.minutes(1))) func fragmentRoundTripAndUnknownFieldRejection() async throws {
        let net = FakeRtcNet()
        let factory = FakeRtcFactory(net: net)
        let budgetA = DirectBudget()
        let budgetB = DirectBudget()
        let deliveredB = Box<[Data]>([])
        let deliveredSignal = AsyncSignal()
        let closedA = Box(false)
        let closedB = Box(false)
        let closedBSignal = AsyncSignal()
        let virtualNow = Box<Double>(1_000)
        let pendingCloses = Box<[@Sendable () -> Void]>([])

        let chA = try DirectChannel(DirectChannelOptions(
            peer: "m1",
            roundId: 1,
            use: 0,
            generation: 7,
            budget: budgetA,
            valid: { true },
            stun: ["stun:127.0.0.1:3478"],
            factory: factory,
            candidate: { _ in },
            state: { _, _ in },
            frame: { _ in },
            closed: { _ in closedA.withValue { $0 = true } },
            monotonic: { virtualNow.get() },
            autoTick: false,
            closeDispatch: { block in pendingCloses.withValue { $0.append(block) } }
        ))
        let chB = try DirectChannel(DirectChannelOptions(
            peer: "m1",
            roundId: 2,
            use: 0,
            generation: 7,
            budget: budgetB,
            valid: { true },
            stun: ["stun:127.0.0.1:3478"],
            factory: factory,
            candidate: { _ in },
            state: { _, _ in },
            frame: { data in
                deliveredB.withValue { $0.append(data) }
                deliveredSignal.signal()
            },
            closed: { _ in
                closedB.withValue { $0 = true }
                closedBSignal.signal()
            },
            monotonic: { virtualNow.get() },
            autoTick: false,
            closeDispatch: { block in pendingCloses.withValue { $0.append(block) } }
        ))
        defer {
            chA.close()
            chB.close()
            let blocks = pendingCloses.withValue { list -> [@Sendable () -> Void] in
                defer { list.removeAll() }
                return list
            }
            for block in blocks { block() }
        }

        let offer = try await chA.description(offer: true)
        try await chB.remote(offer, offer: true)
        let answer = try await chB.description(offer: false)
        try await chA.remote(answer, offer: false)
        chA.confirm()
        chB.confirm()

        #expect(chA.ready && chB.ready)

        // Multi-fragment write (40 KiB > 16 KiB frame limit).
        let payload = Data((0..<40_000).map { UInt8(truncatingIfNeeded: $0 &* 13 &+ 5) })
        let handoffCount = Box(0)
        try await chA.write(payload) { handoffCount.withValue { $0 += 1 } }
        #expect(handoffCount.get() == 1)

        while deliveredB.get().isEmpty {
            try Task.checkCancellation()
            await deliveredSignal.wait(ms: 1_000)
        }
        #expect(deliveredB.get() == [payload])

        // Injecting an unknown protobuf field into the fragment stream must close the receiving channel.
        let pcA = try #require(net.all.first)
        var bogus = Data()
        bogus.append(contentsOf: [0xF8, 0x01, 0x01]) // field 31, varint = 1
        _ = try #require(pcA.channels[0]).send(bogus)

        while !closedB.get() {
            try Task.checkCancellation()
            await closedBSignal.wait(ms: 1_000)
        }
        #expect(closedB.get())

        chA.close()
        chB.close()
        #expect(closedA.get())
        #expect(budgetA.isEmpty && budgetB.isEmpty)
    }

    @Test(.timeLimit(.minutes(1))) func silentDataChannelCloseDetectedOnTick() async throws {
        let net = FakeRtcNet()
        let factory = FakeRtcFactory(net: net)
        let budgetA = DirectBudget()
        let budgetB = DirectBudget()
        let closedA = Box(false)
        let virtualNow = Box<Double>(1_000)

        let chA = try DirectChannel(DirectChannelOptions(
            peer: "m1",
            roundId: 3,
            use: 0,
            generation: 1,
            budget: budgetA,
            valid: { true },
            stun: ["stun:127.0.0.1:3478"],
            factory: factory,
            candidate: { _ in },
            state: { _, _ in },
            frame: { _ in },
            closed: { _ in closedA.withValue { $0 = true } },
            monotonic: { virtualNow.get() },
            autoTick: false
        ))
        let chB = try DirectChannel(DirectChannelOptions(
            peer: "m1",
            roundId: 4,
            use: 0,
            generation: 1,
            budget: budgetB,
            valid: { true },
            stun: ["stun:127.0.0.1:3478"],
            factory: factory,
            candidate: { _ in },
            state: { _, _ in },
            frame: { _ in },
            closed: { _ in },
            monotonic: { virtualNow.get() },
            autoTick: false
        ))
        defer { chA.close(); chB.close() }

        let offer = try await chA.description(offer: true)
        try await chB.remote(offer, offer: true)
        let answer = try await chB.description(offer: false)
        try await chA.remote(answer, offer: false)
        chA.confirm()
        chB.confirm()

        #expect(chA.ready && chB.ready)

        // SDK transitions DataChannel state to .closed without emitting onStateChange().
        let pcA = try #require(net.all.first)
        try #require(pcA.channels[0]).setSilent(.closed)
        #expect(!closedA.get())

        chA.tickOnce()
        #expect(closedA.get())
    }

    @Test(.timeLimit(.minutes(1))) func keepsPcOpenOnTransientDisconnectedAndDefersCloseOnFailed() async throws {
        let net = FakeRtcNet()
        let factory = FakeRtcFactory(net: net)
        let budget = DirectBudget()
        let closedCount = Box(0)
        let states = Box<[(PBCoreDirectStateKind, String)]>([])

        let ch = try DirectChannel(DirectChannelOptions(
            peer: "m1",
            roundId: 10,
            use: 1,
            generation: 1,
            budget: budget,
            valid: { true },
            stun: [],
            factory: factory,
            candidate: { _ in },
            state: { k, v in states.withValue { $0.append((k, v)) } },
            frame: { _ in },
            closed: { _ in closedCount.withValue { $0 += 1 } },
            autoTick: false,
            closeDispatch: { $0() }
        ))
        defer { ch.close() }

        let pc = try #require(net.all.first)
        try #require(pc.channels[0]).set(.open)
        pc.listener.onConnectionStateChange(.connected)
        ch.confirm()
        #expect(ch.ready)

        // Transient disconnected must not close the PC and must allow self-healing.
        pc.listener.onConnectionStateChange(.disconnected)
        #expect(closedCount.get() == 0)
        #expect(!ch.isClosed)
        pc.listener.onConnectionStateChange(.connected)
        #expect(ch.ready)
        #expect(closedCount.get() == 0)

        // Terminal failed marks channel unready without synchronously closing PC.
        pc.listener.onConnectionStateChange(.failed)
        #expect(!ch.ready)
        #expect(closedCount.get() == 0)
        #expect(!ch.isClosed)

        // SDK-initiated closed cleans up synchronously.
        pc.listener.onConnectionStateChange(.closed)
        #expect(closedCount.get() == 1)
        #expect(ch.isClosed)
    }

    @Test(.timeLimit(.minutes(1))) func reassemblyTransfersFragmentBudgetWithoutDoubleCharging() async throws {
        let net = FakeRtcNet()
        let factory = FakeRtcFactory(net: net)
        let budget = DirectBudget()
        let received = Box<[Data]>([])
        let delivered = TestLatch()

        let ch = try DirectChannel(DirectChannelOptions(
            peer: "m1",
            roundId: 60,
            use: 2,
            generation: 1,
            budget: budget,
            valid: { true },
            stun: [],
            factory: factory,
            candidate: { _ in },
            state: { _, _ in },
            frame: { raw in
                let count = received.withValue { list -> Int in
                    list.append(raw)
                    return list.count
                }
                if count == 1 { Task { await delivered.open() } }
            },
            closed: { _ in },
            autoTick: false,
            closeDispatch: { $0() }
        ))
        defer { ch.close() }

        let pc = try #require(net.all.first)
        let dc = try #require(pc.channels[0])
        dc.set(.open)
        ch.confirm()

        // Pre-reserve 768 KiB. Sending a 768 KiB message totals 1.5 MiB (< 2 MiB),
        // whereas a 2x reassembly double-charge would peak at 2.25 MiB (> 2 MiB) and drop it.
        let preReserved = 768 << 10
        #expect(budget.reserve("m1", "60", 2, 1, preReserved, 1))
        defer { budget.free("m1", 1, preReserved, 1) }

        let payload = Data((0..<(768 << 10)).map { UInt8(truncatingIfNeeded: $0 &* 31) })
        let digest = Data(SHA256.hash(data: payload))
        let chunkSize = (16 << 10) - 128
        let count = (payload.count + chunkSize - 1) / chunkSize
        #expect(count == 49)
        let msgId = Data(repeating: 0x61, count: 16)
        for index in 0..<count {
            let start = index * chunkSize
            let end = min(payload.count, start + chunkSize)
            var frag = PBFragment()
            frag.messageID = msgId
            frag.index = UInt32(index)
            frag.count = UInt32(count)
            frag.ciphertextLength = UInt32(payload.count)
            frag.ciphertextSha256 = digest
            frag.pathGeneration = 1
            frag.fragment = payload.subdata(in: start..<end)
            dc.listener.onMessage(try frag.serializedData())
        }

        try await delivered.wait(timeoutMs: 5_000, label: "768 KiB reassembly")
        #expect(received.get().count == 1)
        #expect(received.get()[0] == payload)

        // Also verify a 128-fragment message (the exact per-peer frame limit) does not fail 128+1.
        let delivered128 = TestLatch()
        let budget128 = DirectBudget()
        let received128 = Box<[Data]>([])
        let ch128 = try DirectChannel(DirectChannelOptions(
            peer: "m2",
            roundId: 61,
            use: 2,
            generation: 1,
            budget: budget128,
            valid: { true },
            stun: [],
            factory: factory,
            candidate: { _ in },
            state: { _, _ in },
            frame: { raw in
                received128.withValue { $0.append(raw) }
                Task { await delivered128.open() }
            },
            closed: { _ in },
            autoTick: false,
            closeDispatch: { $0() }
        ))
        defer { ch128.close() }

        let pc128 = try #require(net.all.last)
        let dc128 = try #require(pc128.channels[0])
        dc128.set(.open)
        ch128.confirm()

        let count128 = 128
        let chunk128 = 64
        let payload128 = Data((0..<(count128 * chunk128)).map { UInt8($0 % 251) })
        let digest128 = Data(SHA256.hash(data: payload128))
        let msgId128 = Data(repeating: 0x62, count: 16)
        for index in 0..<count128 {
            let start = index * chunk128
            var frag = PBFragment()
            frag.messageID = msgId128
            frag.index = UInt32(index)
            frag.count = UInt32(count128)
            frag.ciphertextLength = UInt32(payload128.count)
            frag.ciphertextSha256 = digest128
            frag.pathGeneration = 1
            frag.fragment = payload128.subdata(in: start..<(start + chunk128))
            dc128.listener.onMessage(try frag.serializedData())
        }
        try await delivered128.wait(timeoutMs: 5_000, label: "128-fragment reassembly")
        #expect(received128.get() == [payload128])
        #expect(budget128.reserve("m2", "61", 2, 1, 2 << 20, 128))
        budget128.free("m2", 1, 2 << 20, 128)
    }
}

private final class Box<T>: @unchecked Sendable {
    private let lock = NSLock()
    private var value: T
    init(_ value: T) { self.value = value }
    func get() -> T { lock.withLock { value } }
    func withValue<R>(_ body: (inout T) -> R) -> R { lock.withLock { body(&value) } }
}
