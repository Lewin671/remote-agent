import CryptoKit
import Foundation
import RAProto
import SwiftProtobuf
import os

@testable import RACore

struct FixtureRecord: Sendable {
    let version: Int
    let lease: Data
    let account: String
    let domain: Data
    let genesis: Data
    let member: String
    let xPrivate: Data
    let mlkemSeed: Data
    let mlkemPublic: Data
    let mldsaSeed: Data?
    let mldsaPublic: Data?
    let states: [Data]
    let proofs: [Data?]
}

func testEdPublicKey(_ seed: Data) throws -> Data {
    try Curve25519.Signing.PrivateKey(rawRepresentation: seed).publicKey.rawRepresentation
}

func testEdSign(_ seed: Data, _ msg: Data) throws -> Data {
    try Curve25519.Signing.PrivateKey(rawRepresentation: seed).signature(for: msg)
}

func testXPublicKey(_ priv: Data) throws -> Data {
    try Curve25519.KeyAgreement.PrivateKey(rawRepresentation: priv).publicKey.rawRepresentation
}

func testParseLeaseIssuedAt(_ lease: Data) -> Int64 {
    guard lease.count >= 86 else { return 0 }
    var bodyLen: UInt32 = 0
    for b in lease[0..<4] { bodyLen = (bodyLen << 8) | UInt32(b) }
    let offset = (bodyLen == 92 && lease.count >= 88) ? 80 : 78
    var v: UInt64 = 0
    for b in lease[offset..<(offset + 8)] {
        v = (v << 8) | UInt64(b)
    }
    return Int64(bitPattern: v)
}

private func appendU32BE(_ out: inout Data, _ val: UInt32) {
    var v = val.bigEndian
    withUnsafeBytes(of: &v) { out.append(contentsOf: $0) }
}

private func appendU64BE(_ out: inout Data, _ val: UInt64) {
    var v = val.bigEndian
    withUnsafeBytes(of: &v) { out.append(contentsOf: $0) }
}

private func appendLP(_ out: inout Data, _ data: Data) {
    appendU32BE(&out, UInt32(data.count))
    out.append(data)
}

private func appendLPStr(_ out: inout Data, _ str: String) {
    appendLP(&out, Data(str.utf8))
}

func encodeV4RecordBytes(
    account: String,
    domain: Data,
    genesis: Data,
    memberId: String,
    member: Bool = true,
    server: String = "https://ra.example.com",
    accountPublicKey: Data = Data(),
    states: [Data],
    proofs: [Data?] = [],
    lease: Data = Data(),
    floorMs: Int64? = nil,
    contentKeys: [(Int64, Data)] = [],
    needsRecoveryRotation: Bool = false,
    recoveryObjectsPending: Bool = false,
    deviceMLKemPub: Data = Data(),
    authorityMLDSAPub: Data = Data()
) throws -> Data {
    guard domain.count == keySize, genesis.count == keySize else {
        throw TestFailure("invalid domain or genesis size")
    }
    var out = Data("RA4REC\u{0}".utf8)
    appendU32BE(&out, 4)
    appendLPStr(&out, account)
    out.append(domain)
    out.append(genesis)
    appendLPStr(&out, memberId)
    out.append(member ? 1 : 0)
    appendLPStr(&out, server)
    appendLP(&out, accountPublicKey)
    appendU32BE(&out, UInt32(states.count))
    for i in states.indices {
        appendLP(&out, states[i])
        appendLP(&out, proofs.indices.contains(i) ? (proofs[i] ?? Data()) : Data())
    }
    appendLP(&out, lease)
    appendU64BE(&out, UInt64(bitPattern: floorMs ?? testParseLeaseIssuedAt(lease)))
    appendU32BE(&out, UInt32(contentKeys.count))
    for (ep, sec) in contentKeys {
        guard sec.count == keySize else { throw TestFailure("bad content key length") }
        appendU64BE(&out, UInt64(bitPattern: ep))
        out.append(sec)
    }
    out.append(needsRecoveryRotation ? 1 : 0)
    out.append(recoveryObjectsPending ? 1 : 0)
    if !deviceMLKemPub.isEmpty || !authorityMLDSAPub.isEmpty {
        appendU32BE(&out, 0) // pendingRemoveDeviceIDs
        out.append(1) // pq trailer version
        appendLP(&out, deviceMLKemPub)
        appendLP(&out, authorityMLDSAPub)
        appendU64BE(&out, 0)
        appendU64BE(&out, 0)
    }
    return out
}

func encodeV4NotifyRecordBytes(
    account: String,
    domain: Data,
    genesis: Data,
    headState: Data,
    purposeKey: Data
) throws -> Data {
    guard domain.count == keySize, genesis.count == keySize, purposeKey.count == keySize else {
        throw TestFailure("invalid notify record params")
    }
    var out = Data("RA4NTF\u{0}".utf8)
    appendU32BE(&out, 4)
    appendLPStr(&out, account)
    out.append(domain)
    out.append(genesis)
    appendLP(&out, headState)
    out.append(purposeKey)
    return out
}

func deriveTestNotifyPurposeKey(
    contentSecret: Data,
    account: String,
    domain: Data,
    contentEpoch: UInt64
) -> Data {
    var info = Data("ra3/purpose-key\u{0}".utf8)
    appendLPStr(&info, account)
    info.append(domain)
    appendU64BE(&info, contentEpoch)
    appendU32BE(&info, 10)
    return hkdf(secret: contentSecret, salt: nil, info: info, size: keySize)
}

func testRequestIdentity(
    account: String,
    domain: Data,
    header: PBHeader,
    plaintext: Data
) -> (key: Data, payload: Data) {
    var req = Data("ra4/request-key\u{0}".utf8)
    appendLPStr(&req, account)
    req.append(domain)
    appendLPStr(&req, header.sender)
    appendU32BE(&req, UInt32(header.kind.rawValue))
    appendLPStr(&req, header.machineID)
    appendLPStr(&req, header.sessionID)
    appendLPStr(&req, header.requestID)
    appendU64BE(&req, header.seq)
    let keyHash = sha256(req)

    var pay = Data("ra4/authorized-payload\u{0}".utf8)
    appendLP(&pay, keyHash)
    appendU32BE(&pay, UInt32(header.kind.rawValue))
    appendU64BE(&pay, UInt64(bitPattern: header.deadlineMs))
    appendLP(&pay, plaintext)
    let payloadHash = sha256(pay)
    return (keyHash, payloadHash)
}

/// Separate Go process owning a synthetic authority chain for integration tests.
final class TestSecurity: @unchecked Sendable {
    private static let registry = OSAllocatedUnfairLock<[String: TestSecurity]>(initialState: [:])
    private static let built = GoServer.binary.map {
        $0.deletingLastPathComponent().appendingPathComponent("securityfixture")
    }
    private let lock = NSLock()
    private let process: Process
    private let exited = DispatchSemaphore(value: 0)
    private let input: FileHandle
    private let output: FileHandle
    private var buffer = Data()
    private let serverUrl: String
    private let stateLock = NSLock()
    private var stores: [String: MemorySecurityStoreV4] = [:]
    var deviceSeeds: [String: Data] = [:]
    var xPrivates: [String: Data] = [:]
    var mldsaSeeds: [String: Data] = [:]
    var accountRoots: [String: Data] = [:]
    var domains: [String: Data] = [:]

    private init(serverUrl: String) throws {
        self.serverUrl = serverUrl
        let process = Process()
        process.executableURL = try Self.built.get()
        let input = Pipe()
        let output = Pipe()
        process.standardInput = input
        process.standardOutput = output
        process.standardError = FileHandle.standardError
        let exited = self.exited
        process.terminationHandler = { _ in exited.signal() }
        try process.run()
        self.process = process
        self.input = input.fileHandleForWriting
        self.output = output.fileHandleForReading
    }

    func call(_ op: String, _ fields: [String: Any] = [:]) throws -> [String: Any] {
        lock.lock()
        defer { lock.unlock() }
        var request = fields
        request["Op"] = op
        let data = try JSONSerialization.data(withJSONObject: request) + Data([10])
        try input.write(contentsOf: data)
        while !buffer.contains(10) {
            let next = output.availableData
            guard !next.isEmpty else { throw TestFailure("synthetic security fixture exited") }
            buffer.append(next)
        }
        let end = buffer.firstIndex(of: 10)!
        let line = buffer[..<end]
        buffer.removeSubrange(...end)
        guard let reply = try JSONSerialization.jsonObject(with: Data(line)) as? [String: Any]
        else { throw TestFailure("malformed synthetic fixture response") }
        if let error = reply["Error"] as? String {
            throw TestFailure("synthetic security fixture: " + error)
        }
        return reply
    }

    func bytes(_ reply: [String: Any], _ key: String) throws -> Data {
        guard let s = reply[key] as? String, let data = Data(base64Encoded: s) else {
            throw TestFailure("missing synthetic fixture bytes")
        }
        return data
    }

    static func parseRecord(_ reply: [String: Any]) throws -> FixtureRecord {
        guard let o = reply["Record"] as? [String: Any],
              let version = o["version"] as? Int, version == 4,
              let account = o["account"] as? String,
              let member = o["member"] as? String,
              let xString = o["x"] as? String, let x = Data(base64Encoded: xString),
              let mlkemStr = o["mlkem"] as? String, let mlkem = Data(base64Encoded: mlkemStr),
              let mlkemPubStr = o["mlkem_pub"] as? String, let mlkemPub = Data(base64Encoded: mlkemPubStr),
              let domainString = o["domain"] as? String, let domain = Data(base64Encoded: domainString),
              let genesisString = o["genesis"] as? String, let genesis = Data(base64Encoded: genesisString),
              let leaseString = o["lease"] as? String, let lease = Data(base64Encoded: leaseString),
              let stateStrings = o["states"] as? [String],
              let proofEntries = o["proofs"] as? [Any],
              stateStrings.count == proofEntries.count
        else { throw TestFailure("malformed synthetic record") }
        let mldsa = (o["mldsa"] as? String).flatMap { Data(base64Encoded: $0) }
        let mldsaPub = (o["mldsa_pub"] as? String).flatMap { Data(base64Encoded: $0) }
        let states = try stateStrings.map { raw -> Data in
            guard let b = Data(base64Encoded: raw) else { throw TestFailure("bad state") }
            return b
        }
        let proofs = try proofEntries.map { entry -> Data? in
            guard let s = entry as? String else { return nil }
            guard let b = Data(base64Encoded: s) else { throw TestFailure("bad proof") }
            return b
        }
        return FixtureRecord(
            version: version, lease: lease, account: account, domain: domain, genesis: genesis,
            member: member, xPrivate: x, mlkemSeed: mlkem, mlkemPublic: mlkemPub,
            mldsaSeed: mldsa, mldsaPublic: mldsaPub, states: states, proofs: proofs
        )
    }

    @discardableResult
    func seedMemberStore(
        _ rec: FixtureRecord,
        edSeed: Data,
        store existing: MemorySecurityStoreV4? = nil
    ) throws -> MemorySecurityStoreV4 {
        let edPub = try testEdPublicKey(edSeed)
        let xPub = try testXPublicKey(rec.xPrivate)
        let rootSeed = stateLock.withLock { () -> Data? in
            deviceSeeds[rec.member] = edSeed
            xPrivates[rec.member] = rec.xPrivate
            if let mldsaSeed = rec.mldsaSeed {
                mldsaSeeds[rec.member] = mldsaSeed
            }
            domains[rec.account] = rec.domain
            return accountRoots[rec.account]
        }
        let accPub = try rootSeed.map { try testEdPublicKey($0) } ?? Data()
        let recBytes = try encodeV4RecordBytes(
            account: rec.account,
            domain: rec.domain,
            genesis: rec.genesis,
            memberId: rec.member,
            member: true,
            server: serverUrl,
            accountPublicKey: accPub,
            states: rec.states,
            proofs: rec.proofs,
            lease: rec.lease,
            deviceMLKemPub: rec.mlkemPublic,
            authorityMLDSAPub: rec.mldsaPublic ?? Data()
        )
        let target: MemorySecurityStoreV4 = stateLock.withLock {
            let s = existing ?? stores[rec.member] ?? MemorySecurityStoreV4()
            stores[rec.member] = s
            return s
        }
        try target.seedTestRecord(
            edPrivate: edSeed,
            edPublic: edPub,
            xPrivate: rec.xPrivate,
            xPublic: xPub,
            recordBytes: recBytes,
            mlkemPrivate: rec.mlkemSeed,
            mlkemPublic: rec.mlkemPublic,
            mldsaPrivate: rec.mldsaSeed,
            mldsaPublic: rec.mldsaPublic
        )
        return target
    }

    func enroll(seed: Data, kind: PBDeviceKind) throws -> (FixtureRecord, Data) {
        let reply = try call("enroll", ["Seed": seed.base64EncodedString(), "Kind": kind.rawValue])
        return try (Self.parseRecord(reply), bytes(reply, "State"))
    }

    func record(member: String) throws -> FixtureRecord {
        try Self.parseRecord(call("record", ["Member": member]))
    }

    func syncStoresForAll() {
        let snapshot = stateLock.withLock { (Array(stores), deviceSeeds) }
        for (memberId, store) in snapshot.0 {
            guard let seed = snapshot.1[memberId], let rec = try? record(member: memberId) else { continue }
            _ = try? seedMemberStore(rec, edSeed: seed, store: store)
        }
    }

    func remove(targets: [String]) throws -> Data {
        let reply = try call("remove", ["Targets": targets])
        return try bytes(reply, "State")
    }

    func seal(_ account: Account, _ header: PBHeader, _ plain: Data, seed: Data? = nil) throws -> PBEnvelope {
        let reply = try call(
            "seal",
            [
                "Member": account.deviceId,
                "Header": try header.serializedData().base64EncodedString(),
                "Plain": plain.base64EncodedString(),
                "SessionSeed": (seed ?? Data()).base64EncodedString(),
            ]
        )
        return try PBEnvelope(serializedBytes: bytes(reply, "Envelope"))
    }

    func seal<M: SwiftProtobuf.Message>(_ account: Account, _ header: PBHeader, _ message: M, seed: Data? = nil) throws -> PBEnvelope {
        try seal(account, header, try message.serializedData(), seed: seed)
    }

    func open(_ account: Account, _ envelope: PBEnvelope, seed: Data? = nil) throws -> (PBHeader, Data) {
        let reply = try call(
            "open",
            [
                "Member": account.deviceId,
                "Envelope": try envelope.serializedData().base64EncodedString(),
                "SessionSeed": (seed ?? Data()).base64EncodedString(),
            ]
        )
        return try (PBHeader(serializedBytes: bytes(reply, "Header")), bytes(reply, "Plain"))
    }

    func store(_ id: String) -> MemorySecurityStoreV4? {
        stateLock.withLock { stores[id] }
    }

    func domain(account: String) -> Data? {
        stateLock.withLock { domains[account] }
    }

    static func find(_ server: String) -> TestSecurity? { registry.withLock { $0[server] } }
    static func get(_ server: String) throws -> TestSecurity {
        guard let fixture = find(server) else { throw TestFailure("synthetic authority missing") }
        return fixture
    }

    static func initialize(_ account: Account, edSeed: Data, rootSeed: Data? = nil, recovery: Data? = nil) throws -> (TestSecurity, Data) {
        let fixture = try TestSecurity(serverUrl: account.server)
        let accountId: String
        if !account.accountId.isEmpty {
            accountId = account.accountId
        } else if let rootSeed {
            accountId = deviceId(publicKey: try testEdPublicKey(rootSeed))
        } else {
            accountId = account.deviceId
        }
        if let rootSeed {
            fixture.stateLock.withLock { fixture.accountRoots[accountId] = rootSeed }
        }
        let response = try fixture.call(
            "init",
            [
                "Account": accountId,
                "Seed": edSeed.base64EncodedString(),
                "Recovery": (recovery ?? Data()).base64EncodedString(),
            ]
        )
        let rec = try parseRecord(response)
        try fixture.seedMemberStore(rec, edSeed: edSeed)
        registry.withLock { $0[account.server] = fixture }
        return try (fixture, fixture.bytes(response, "Genesis"))
    }

    static func remove(_ server: String) {
        let removed = registry.withLock { $0.removeValue(forKey: server) }
        removed?.close()
    }

    private func close() {
        lock.lock()
        defer { lock.unlock() }
        try? input.close()
        if exited.wait(timeout: .now() + 5) == .timedOut, process.isRunning {
            kill(process.processIdentifier, SIGKILL)
            exited.wait()
        }
        try? output.close()
        stateLock.withLock {
            stores.removeAll()
            deviceSeeds.removeAll()
            xPrivates.removeAll()
            accountRoots.removeAll()
            domains.removeAll()
        }
    }
}

func fixtureRemote(
    account: Account,
    http: HTTP,
    cache: (any CipherCache)? = nil,
    log: @escaping @Sendable (String) -> Void = { _ in },
    clock: @escaping @Sendable () -> Int64 = { Int64(Date().timeIntervalSince1970 * 1000) },
    sleep: @escaping Sleeper = realSleep,
    frameQueue: Int = 1024,
    frameQueueBytes: Int = 32 << 20,
    securityStore: (any SecurityStoreV4)? = nil
) throws -> Remote {
    let remote = try Remote(
        account: account,
        http: http,
        cache: cache,
        sleep: sleep,
        frameQueue: frameQueue,
        frameQueueBytes: frameQueueBytes,
        securityStore: securityStore
            ?? TestSecurity.find(account.server)?.store(account.deviceId)
            ?? MemorySecurityStoreV4(),
        allowPlainHttp: true
    )
    return remote
}

/// Test-only Go `CoreClient` + `SecurityExecutor` event-loop driver for `RACoreTests`.
final class TestCoreDriver: @unchecked Sendable {
    private let core: CoreClient
    private let executor: SecurityExecutor
    private let client: SecurityClient
    private let clock: @Sendable () -> Int64
    private let sleep: Sleeper
    private let onStatusSnapshot: (@Sendable (PBSecurityWorkflowStatus) -> Void)?
    private let onTokenUpdated: (@Sendable (PBSecurityTokenUpdatedEffect) -> Void)?
    private let onTerminalEffect: (@Sendable (PBCoreEffect) -> Void)?
    private let onSessionImageLoaded: (@Sendable (PBSessionImageLoadedEffect) -> Void)?
    private let queue = DispatchQueue(label: "ra.tests.core.driver")
    private let lock = NSLock()
    private var closed = false
    private var timers: [String: (id: UInt64, task: Task<Void, Never>)] = [:]
    private var batchEpoch: UInt64 = 0
    private var batchWaiters: [(afterEpoch: UInt64, cont: CheckedContinuation<Void, Error>)] = []

    init(
        executor: SecurityExecutor,
        client: SecurityClient,
        clock: @escaping @Sendable () -> Int64 = { Int64(Date().timeIntervalSince1970 * 1000) },
        sleep: @escaping Sleeper = realSleep,
        onStatusSnapshot: (@Sendable (PBSecurityWorkflowStatus) -> Void)? = nil,
        onTokenUpdated: (@Sendable (PBSecurityTokenUpdatedEffect) -> Void)? = nil,
        onTerminalEffect: (@Sendable (PBCoreEffect) -> Void)? = nil,
        onSessionImageLoaded: (@Sendable (PBSessionImageLoadedEffect) -> Void)? = nil
    ) throws {
        self.core = try CoreClient()
        self.executor = executor
        self.client = client
        self.clock = clock
        self.sleep = sleep
        self.onStatusSnapshot = onStatusSnapshot
        self.onTokenUpdated = onTokenUpdated
        self.onTerminalEffect = onTerminalEffect
        self.onSessionImageLoaded = onSessionImageLoaded
        enqueueEvent(PBCoreEvent.with {
            $0.lifecycle.entropyProvided = Self.buildEntropy(minIds: 16, minFloats: 16, minRandomBytes: 4096)
        })
    }

    func startSync() {
        enqueueEvent(PBCoreEvent.with {
            $0.transport.transportConfig = .with {
                $0.supported = false
                $0.protocolVersion = UInt32(peerProtocolVersion)
                $0.platformAgent = "ios"
            }
        })
        enqueueEvent(PBCoreEvent.with {
            $0.lifecycle.syncLifecycle = .with {
                $0.kind = .start
            }
        })
    }

    private func isClosed() -> Bool { lock.withLock { closed } }

    func enqueueEvent(_ ev: PBCoreEvent) {
        guard !isClosed() else { return }
        var stamped = ev
        if stamped.nowMs == 0 { stamped.nowMs = clock() }
        if stamped.monoMs == 0 { stamped.monoMs = stamped.nowMs }
        let finalEvent = stamped
        queue.async { [weak self] in
            self?.dispatchOnWorker(finalEvent)
        }
    }

    func viewHome() -> PBCoreHomeViewModel? {
        queue.sync {
            guard !isClosed() else { return nil }
            let screen = PBCoreScreen.with { $0.home = PBCoreHomeScreenRequest() }
            return try? core.view(screen).home
        }
    }

    func currentBatchEpoch() -> UInt64 {
        lock.withLock { batchEpoch }
    }

    func waitForBatch(after epoch: UInt64) async throws {
        try Task.checkCancellation()
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                let result: Result<Void, Error>? = lock.withLock {
                    if batchEpoch > epoch { return .success(()) }
                    if closed || Task.isCancelled { return .failure(CancellationError()) }
                    batchWaiters.append((epoch, cont))
                    return nil
                }
                if let result { cont.resume(with: result) }
            }
        } onCancel: {
            let waiters = lock.withLock { () -> [CheckedContinuation<Void, Error>] in
                let all = batchWaiters.map(\.cont)
                batchWaiters.removeAll()
                return all
            }
            for cont in waiters { cont.resume(throwing: CancellationError()) }
        }
    }

    private func dispatchOnWorker(_ initial: PBCoreEvent) {
        var queueEvents = [initial]
        var idx = 0
        while idx < queueEvents.count && !isClosed() {
            let ev = queueEvents[idx]
            idx += 1
            guard let batch = try? core.dispatch(ev) else { continue }
            for eff in batch.effects {
                if isClosed() { return }
                handleEffect(eff, inlineQueue: &queueEvents)
            }
        }
        let woken: [CheckedContinuation<Void, Error>] = lock.withLock {
            batchEpoch &+= 1
            var remaining: [(afterEpoch: UInt64, cont: CheckedContinuation<Void, Error>)] = []
            var ready: [CheckedContinuation<Void, Error>] = []
            for w in batchWaiters {
                if batchEpoch > w.afterEpoch { ready.append(w.cont) } else { remaining.append(w) }
            }
            batchWaiters = remaining
            return ready
        }
        for cont in woken { cont.resume() }
    }

    private func handleEffect(_ eff: PBCoreEffect, inlineQueue: inout [PBCoreEvent]) {
        switch eff.domain {
        case .lifecycle(let lc):
            switch lc.effect {
            case .requestEntropy(let req):
                let ids = max(Int(req.minIds), 16)
                let floats = max(Int(req.minFloats), 16)
                let rbytes = req.minRandomBytes > 0 ? max(Int(req.minRandomBytes), 4096) : 0
                inlineQueue.append(PBCoreEvent.with {
                    $0.nowMs = clock()
                    $0.monoMs = clock()
                    $0.lifecycle.entropyProvided = Self.buildEntropy(minIds: ids, minFloats: floats, minRandomBytes: rbytes)
                })
            case .scheduleTimer(let st):
                let tk = "\(st.kind.rawValue):\(st.key)"
                let delayMs = max(0, st.delayMs)
                let sleep = self.sleep
                let previous = lock.withLock { () -> Task<Void, Never>? in
                    let prev = timers.removeValue(forKey: tk)?.task
                    guard !closed else { return prev }
                    let task = Task { [weak self] in
                        if delayMs > 0 { try? await sleep(delayMs) }
                        guard let self, !Task.isCancelled, !self.isClosed() else { return }
                        let matches = self.lock.withLock { () -> Bool in
                            guard !self.closed, let cur = self.timers[tk], cur.id == st.timerID else { return false }
                            self.timers.removeValue(forKey: tk)
                            return true
                        }
                        guard matches else { return }
                        self.enqueueEvent(PBCoreEvent.with {
                            $0.lifecycle.timerFired = .with {
                                $0.timerID = st.timerID
                                $0.kind = st.kind
                                $0.key = st.key
                            }
                        })
                    }
                    timers[tk] = (st.timerID, task)
                    return prev
                }
                previous?.cancel()
            case .cancelTimer(let ct):
                let tk = "\(ct.kind.rawValue):\(ct.key)"
                let task = lock.withLock { () -> Task<Void, Never>? in
                    guard let cur = timers[tk], ct.timerID == 0 || cur.id == ct.timerID else { return nil }
                    return timers.removeValue(forKey: tk)?.task
                }
                task?.cancel()
            default:
                break
            }

        case .security(let sec):
            switch sec.effect {
            case .securityKeyGenerate, .securityKeySign, .securityKeyAgree,
                 .securityKeyEncapsulate, .securityKeyDiscard, .securityStorage:
                _ = executor.handleEffect(eff)
            case .securityWorkflowResult(let r):
                client.handleWorkflowResult(r)
                if r.hasStatus { onStatusSnapshot?(r.status) }
            case .securityStatusChanged(let s):
                if s.hasStatus {
                    onStatusSnapshot?(s.status)
                }
            case .securityTokenUpdated(let t):
                onTokenUpdated?(t)
            default:
                break
            }

        case .storage(let st):
            if case .cacheRead(let r)? = st.effect {
                var reply = PBCoreEvent()
                reply.nowMs = clock()
                reply.monoMs = clock()
                switch r.kind {
                case .bootstrap(let b)?:
                    reply.lifecycle.cacheBootstrapLoaded = .with { $0.opID = b.opID }
                case .events(let e)?:
                    reply.lifecycle.cacheEventsLoaded = .with { $0.opID = e.opID; $0.sessionID = e.sessionID }
                case nil:
                    break
                }
                inlineQueue.append(reply)
            }

        case .media(let media):
            if case .sessionImageLoaded(let res)? = media.effect {
                onSessionImageLoaded?(res)
            }

        case .transport(let tr):
            switch tr.effect {
            case .relayRpc, .relayRpcCancel:
                _ = executor.handleEffect(eff)
            case .openStream(let s):
                inlineQueue.append(PBCoreEvent.with {
                    $0.nowMs = clock()
                    $0.monoMs = clock()
                    $0.transport.streamReady = .with {
                        $0.legID = s.legID
                        $0.serverTimeMs = clock()
                    }
                })
            case .directDcSendMessage, .directDcCancelSend,
                 .terminalRelaySend, .terminalOpenSocket, .terminalCloseSocket, .terminalDeliverOutput, .terminalStateChanged:
                onTerminalEffect?(eff)
            default:
                break
            }

        case nil:
            break
        }
    }

    func close() {
        let (pendingTimers, pendingWaiters) = lock.withLock { () -> ([Task<Void, Never>], [CheckedContinuation<Void, Error>]) in
            guard !closed else { return ([], []) }
            closed = true
            let ts = timers.values.map(\.task)
            timers.removeAll()
            let ws = batchWaiters.map(\.cont)
            batchWaiters.removeAll()
            return (ts, ws)
        }
        for t in pendingTimers { t.cancel() }
        for w in pendingWaiters { w.resume(throwing: CancellationError()) }
        queue.sync {
            core.close()
        }
    }

    private static func buildEntropy(minIds: Int, minFloats: Int, minRandomBytes: Int) -> PBCoreEntropyProvided {
        PBCoreEntropyProvided.with {
            $0.randomIds = (0..<minIds).map { _ in newRequestId() }
            $0.unitFloats = (0..<minFloats).map { _ in Double.random(in: 0..<1) }
            if minRandomBytes > 0 {
                var bytes = Data(count: minRandomBytes)
                _ = bytes.withUnsafeMutableBytes { buf in
                    guard let base = buf.baseAddress else { return errSecParam }
                    return SecRandomCopyBytes(kSecRandomDefault, minRandomBytes, base)
                }
                $0.randomBytes = bytes
            }
        }
    }
}

/// Attaches a `TestCoreDriver` to a headless `Remote` used in `RACoreTests` without a `CoreHost`.
func attachTestCoreDriver(
    to remote: Remote,
    clock: @escaping @Sendable () -> Int64 = { Int64(Date().timeIntervalSince1970 * 1000) },
    sleep: @escaping Sleeper = realSleep
) async throws {
    let client = SecurityClient(
        dispatchEvent: { [weak remote] ev in
            guard let remote else { return }
            Task { await remote.emitCoreEvent(ev) }
        },
        isClosedFn: { [weak remote] in remote?.isClosedFlag ?? true }
    )
    let driver = try TestCoreDriver(
        executor: remote.securityExecutor,
        client: client,
        clock: clock,
        sleep: sleep,
        onStatusSnapshot: { [weak remote] st in
            Task { await remote?.applySecurityStatusSnapshot(st) }
        },
        onTokenUpdated: { [weak remote] eff in
            Task { await remote?.applySecurityTokenUpdated(eff) }
        },
        onTerminalEffect: { [weak remote] eff in
            guard let remote else { return }
            switch eff.transport.effect {
            case .directDcSendMessage(let e)?: remote.handleDirectDcSendMessage(e)
            case .directDcCancelSend(let e)?: remote.handleDirectDcCancelSend(e)
            case .terminalRelaySend(let e)?: remote.handleTerminalRelaySend(e)
            case .terminalOpenSocket(let e)?: remote.handleTerminalOpenSocket(e)
            case .terminalCloseSocket(let e)?: remote.handleTerminalCloseSocket(e)
            case .terminalDeliverOutput(let e)?: remote.handleTerminalDeliverOutput(e)
            case .terminalStateChanged(let e)?: remote.handleTerminalStateChanged(e)
            default: break
            }
        },
        onSessionImageLoaded: { [weak remote] eff in
            remote?.handleSessionImageLoaded(eff)
        }
    )
    TestCoreDriverRegistry.register(remote: remote, driver: driver, client: client)
    await remote.installCoreHooks(.init(
        onRefreshDevices: {},
        onCoreEvent: { ev in
            driver.enqueueEvent(ev)
        },
        onClose: {
            TestCoreDriverRegistry.unregister(remote: remote)
            client.rejectAll()
            driver.close()
        }
    ))
    driver.startSync()
}

private enum TestCoreDriverRegistry {
    private static let lock = NSLock()
    private nonisolated(unsafe) static var drivers: [ObjectIdentifier: (driver: TestCoreDriver, client: SecurityClient)] = [:]

    static func register(remote: Remote, driver: TestCoreDriver, client: SecurityClient) {
        lock.withLock { drivers[ObjectIdentifier(remote)] = (driver, client) }
    }

    static func unregister(remote: Remote) {
        lock.withLock { _ = drivers.removeValue(forKey: ObjectIdentifier(remote)) }
    }

    static func driver(for remote: Remote) -> TestCoreDriver? {
        lock.withLock { drivers[ObjectIdentifier(remote)]?.driver }
    }

    static func client(for remote: Remote) -> SecurityClient? {
        lock.withLock { drivers[ObjectIdentifier(remote)]?.client }
    }
}

extension Remote {
    var securityClient: SecurityClient {
        TestCoreDriverRegistry.client(for: self)!
    }
}

struct SecurityWorkflowError: Error, LocalizedError, Equatable, Sendable {
    let message: String
    let code: PBSecurityErrorCode
    let retryable: Bool
    let uncertain: Bool
    let errorAction: String

    init(
        message: String,
        code: PBSecurityErrorCode = .unspecified,
        retryable: Bool = true,
        uncertain: Bool = false,
        errorAction: String = ""
    ) {
        self.message = message
        self.code = code
        self.retryable = retryable
        self.uncertain = uncertain
        self.errorAction = errorAction
    }

    var errorDescription: String? { message }
}

func translateSecurityErrorMessage(_ res: PBSecurityWorkflowResultEffect) -> String {
    if res.hasErrorText {
        let rendered = renderCoreText(res.errorText)
        if !rendered.isEmpty { return rendered }
    }
    return res.structuredErrorCode != .unspecified ? String(describing: res.structuredErrorCode) : ""
}

final class SecurityClient: @unchecked Sendable {
    private let lock = NSLock()
    private let dispatchEvent: @Sendable (PBCoreEvent) -> Void
    private let isClosedFn: @Sendable () -> Bool
    private var nextActionID: UInt64 = 1
    private var waiters: [UInt64: ContinuationWaiter<PBSecurityWorkflowResultEffect>] = [:]

    init(
        dispatchEvent: @escaping @Sendable (PBCoreEvent) -> Void,
        isClosedFn: @escaping @Sendable () -> Bool
    ) {
        self.dispatchEvent = dispatchEvent
        self.isClosedFn = isClosedFn
    }

    func handleWorkflowResult(_ res: PBSecurityWorkflowResultEffect) {
        let waiter = lock.withLock { waiters.removeValue(forKey: res.actionID) }
        guard let waiter else { return }
        if !res.ok {
            waiter.resolve(.failure(SecurityWorkflowError(
                message: translateSecurityErrorMessage(res),
                code: res.structuredErrorCode,
                retryable: res.retryable,
                uncertain: res.uncertain,
                errorAction: res.errorAction
            )))
        } else {
            waiter.resolve(.success(res))
        }
    }

    func rejectAll(reason: String = "security client closed") {
        let pending = lock.withLock { () -> [ContinuationWaiter<PBSecurityWorkflowResultEffect>] in
            let all = Array(waiters.values)
            waiters.removeAll()
            return all
        }
        let err = SecurityWorkflowError(message: reason, code: .canceled, retryable: false)
        for waiter in pending { waiter.resolve(.failure(err)) }
    }

    private static let closedErr = SecurityWorkflowError(message: "security client closed", code: .canceled, retryable: false)

    @discardableResult
    func runAction(_ build: @Sendable (inout PBSecurityWorkflowActionEvent) -> Void) async throws -> PBSecurityWorkflowResultEffect {
        let waiter = ContinuationWaiter<PBSecurityWorkflowResultEffect>()
        let id = try lock.withLock { () -> UInt64 in
            guard !isClosedFn() else { throw Self.closedErr }
            try Task.checkCancellation()
            let id = nextActionID
            nextActionID &+= 1
            waiters[id] = waiter
            return id
        }
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { continuation in
                guard waiter.install(continuation) else { return }
                if isClosedFn() {
                    lock.withLock { waiters.removeValue(forKey: id) }?.resolve(.failure(Self.closedErr))
                    return
                }
                var action = PBSecurityWorkflowActionEvent()
                action.actionID = id
                build(&action)
                dispatchEvent(PBCoreEvent.with { $0.security.securityAction = action })
                if isClosedFn() {
                    lock.withLock { waiters.removeValue(forKey: id) }?.resolve(.failure(Self.closedErr))
                }
            }
        } onCancel: {
            lock.withLock { waiters.removeValue(forKey: id) }?.resolve(.failure(CancellationError()))
        }
    }
}

func deviceId(publicKey: Data) -> String { sha256(publicKey).prefix(16).hex }

func loginMessage(_ challenge: Data) -> Data { Data("remote-agent/v1/login\u{0}".utf8) + challenge }

extension SecurityClient {
    @discardableResult
    func bootstrap() async throws -> PBSecurityWorkflowStatus {
        try await runAction { $0.bootstrap = PBSecurityActionEmpty() }.status
    }
}

extension Remote {
    func hydrateCoreSessions() async throws -> [String] {
        guard let driver = TestCoreDriverRegistry.driver(for: self) else {
            throw CoreClientError.unavailable
        }
        driver.enqueueEvent(PBCoreEvent.with { $0.lifecycle.syncLifecycle.kind = .reconnectNow })
        while true {
            try Task.checkCancellation()
            let epoch = driver.currentBatchEpoch()
            if let home = driver.viewHome() {
                let ids = home.attention.map(\.sessionID)
                    + home.running.map(\.sessionID)
                    + home.endedGroups.flatMap { $0.items.map(\.sessionID) }
                if !ids.isEmpty {
                    return ids
                }
            }
            try await driver.waitForBatch(after: epoch)
        }
    }
}

/// Test-only standalone Go `CoreClient` + `SecurityExecutor` harness for `RACoreTests`.
final class TestSecurityNode: @unchecked Sendable {
    private final class Box: @unchecked Sendable {
        let lock = NSLock()
        var driver: TestCoreDriver?
        var closed = false
    }

    private let box = Box()
    private let executor: SecurityExecutor
    private let driver: TestCoreDriver
    nonisolated let client: SecurityClient

    init(
        store: any SecurityStoreV4,
        http: HTTP? = nil,
        allowPlainHttp: Bool = false,
        clock: @escaping @Sendable () -> Int64 = { Int64(Date().timeIntervalSince1970 * 1000) },
        sleep: @escaping Sleeper = realSleep,
        relayRpcOverride: SecurityExecutor.RelayRpcOverride? = nil
    ) throws {
        let box = self.box
        let executor = SecurityExecutor(
            store: store,
            http: http,
            allowPlainHttp: allowPlainHttp,
            relayRpcOverride: relayRpcOverride,
            emit: { ev in
                let drv = box.lock.withLock { box.closed ? nil : box.driver }
                drv?.enqueueEvent(ev)
            }
        )
        let client = SecurityClient(
            dispatchEvent: { ev in
                let drv = box.lock.withLock { box.closed ? nil : box.driver }
                drv?.enqueueEvent(ev)
            },
            isClosedFn: { box.lock.withLock { box.closed } }
        )
        let driver = try TestCoreDriver(
            executor: executor,
            client: client,
            clock: clock,
            sleep: sleep
        )
        box.lock.withLock { box.driver = driver }
        driver.enqueueEvent(PBCoreEvent.with {
            $0.security.securityConfig = .with {
                $0.inlineCrypto = true
                $0.foreground = true
            }
        })
        self.executor = executor
        self.client = client
        self.driver = driver
    }

    func close() {
        box.lock.withLock {
            box.closed = true
            box.driver = nil
        }
        executor.close()
        client.rejectAll()
        driver.close()
    }
}

extension Remote {
    func testBootstrapSecurity() async throws {
        _ = try await securityClient.bootstrap()
    }

    @discardableResult
    func testSyncSecurity(touch: Bool = false) async throws -> PBSecurityWorkflowStatus {
        _ = try await securityClient.bootstrap()
        let res = try await securityClient.runAction {
            $0.syncNow = .with { $0.touch = touch }
        }
        return res.status
    }

    @discardableResult
    func testRenewLease(force: Bool = false) async throws -> PBSecurityWorkflowStatus {
        _ = try await securityClient.bootstrap()
        let res = try await securityClient.runAction {
            $0.renewLease = .with { $0.flag = force }
        }
        return res.status
    }
}

extension SecurityClient {
    func testDismissUpgradeNotice(store: any SecurityStoreV4) async throws -> PBSecurityWorkflowStatus {
        store.dismissLegacyRepairNotice()
        let res = try await runAction {
            $0.dismissUpgradeNotice = PBSecurityActionEmpty()
        }
        return res.status
    }
}
