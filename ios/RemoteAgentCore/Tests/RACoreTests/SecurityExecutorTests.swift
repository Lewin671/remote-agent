import CryptoKit
import Foundation
import os
import RAProto
import SwiftProtobuf
import Testing

@testable import RACore

/// Per-host-keyed stalled URLProtocol so concurrent tests never collide on static state.
private final class StalledRPCProtocol: URLProtocol, @unchecked Sendable {
    private struct Slot {
        let started: TestLatch
        let stopped: TestLatch
    }
    private static let slots = OSAllocatedUnfairLock<[String: Slot]>(initialState: [:])

    static func register(host: String, started: TestLatch, stopped: TestLatch) {
        slots.withLock { $0[host] = Slot(started: started, stopped: stopped) }
    }

    static func unregister(host: String) {
        slots.withLock { _ = $0.removeValue(forKey: host) }
    }

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func startLoading() {
        guard let host = request.url?.host else { return }
        let started = Self.slots.withLock { $0[host]?.started }
        if let started { Task { await started.open() } }
    }
    override func stopLoading() {
        guard let host = request.url?.host else { return }
        let stopped = Self.slots.withLock { $0[host]?.stopped }
        if let stopped { Task { await stopped.open() } }
    }
}

private final class ScriptedErrorRPCProtocol: URLProtocol, @unchecked Sendable {
    private static let errors = OSAllocatedUnfairLock<[String: NSError]>(initialState: [:])

    static func register(host: String, code: URLError.Code) {
        errors.withLock { $0[host] = URLError(code) as NSError }
    }

    static func register(host: String, error: NSError) {
        errors.withLock { $0[host] = error }
    }

    static func unregister(host: String) {
        errors.withLock { _ = $0.removeValue(forKey: host) }
    }

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func startLoading() {
        let error = request.url?.host.flatMap { host in Self.errors.withLock { $0[host] } } ?? (URLError(.timedOut) as NSError)
        client?.urlProtocol(self, didFailWithError: error)
    }
    override func stopLoading() {}
}

private final class TimeoutInspectRPCProtocol: URLProtocol, @unchecked Sendable {
    private static let captured = OSAllocatedUnfairLock<[String: TimeInterval]>(initialState: [:])

    static func takeTimeout(forHost host: String) -> TimeInterval? {
        captured.withLock { $0.removeValue(forKey: host) }
    }

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func startLoading() {
        if let host = request.url?.host {
            Self.captured.withLock { $0[host] = request.timeoutInterval }
        }
        let response = HTTPURLResponse(
            url: request.url!,
            statusCode: 200,
            httpVersion: "HTTP/1.1",
            headerFields: ["Content-Type": "application/proto"]
        )!
        client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        client?.urlProtocol(self, didLoad: Data())
        client?.urlProtocolDidFinishLoading(self)
    }
    override func stopLoading() {}
}

@Suite(.timeLimit(.minutes(2))) struct SecurityExecutorTests {
    @Test func keySignAndKeyAgreeDelegateToStoreAndValidateInputs() async throws {
        let store = MemorySecurityStoreV4()
        let edPub = try store.generateKey(kind: .deviceEd, slot: "", persist: true)
        let xPub = try store.generateKey(kind: .deviceX, slot: "", persist: true)
        let peerXPriv = Curve25519.KeyAgreement.PrivateKey()
        let peerXPub = peerXPriv.publicKey.rawRepresentation

        let mailbox = Mailbox<PBCoreEvent>()
        let exec = SecurityExecutor(store: store, http: HTTP()) { ev in
            mailbox.put(ev)
        }
        defer { exec.close() }

        let msg = Data("sign-this-transcript".utf8)
        exec.keySign(.with { $0.opID = 11; $0.keyKind = .deviceEd; $0.message = msg })
        let signed = try await mailbox.take().security.securityKeySigned
        #expect(signed.opID == 11 && signed.error.isEmpty)
        let edKey = try Curve25519.Signing.PublicKey(rawRepresentation: edPub)
        #expect(edKey.isValidSignature(signed.signature, for: msg))

        exec.keyAgree(.with { $0.opID = 22; $0.keyKind = .deviceX; $0.peerPublic = peerXPub })
        let agreed = try await mailbox.take().security.securityKeyAgreed
        #expect(agreed.opID == 22 && agreed.error.isEmpty)
        let ourXKey = try Curve25519.KeyAgreement.PublicKey(rawRepresentation: xPub)
        let expectedShared = try peerXPriv.sharedSecretFromKeyAgreement(with: ourXKey).withUnsafeBytes { Data($0) }
        #expect(agreed.shared == expectedShared)

        exec.keySign(.with { $0.opID = 1; $0.keyKind = .deviceEd; $0.message = Data() })
        let emptySign = try await mailbox.take().security.securityKeySigned
        #expect(emptySign.opID == 1 && !emptySign.error.isEmpty)

        exec.keyAgree(.with { $0.opID = 2; $0.keyKind = .deviceX; $0.peerPublic = Data([1, 2, 3]) })
        let shortPeer = try await mailbox.take().security.securityKeyAgreed
        #expect(shortPeer.opID == 2 && !shortPeer.error.isEmpty)
    }

    @Test func missingStoreKeysFailCleanly() async throws {
        let empty = MemorySecurityStoreV4()
        let mailbox = Mailbox<PBCoreEvent>()
        let exec = SecurityExecutor(store: empty, http: HTTP()) { ev in
            mailbox.put(ev)
        }
        defer { exec.close() }

        exec.keySign(.with { $0.opID = 4; $0.keyKind = .deviceEd; $0.message = Data("ok".utf8) })
        let signRes = try await mailbox.take().security.securityKeySigned
        #expect(signRes.opID == 4 && !signRes.error.isEmpty)

        exec.keyAgree(.with { $0.opID = 5; $0.keyKind = .deviceX; $0.peerPublic = Curve25519.KeyAgreement.PrivateKey().publicKey.rawRepresentation })
        let agreeRes = try await mailbox.take().security.securityKeyAgreed
        #expect(agreeRes.opID == 5 && !agreeRes.error.isEmpty)
    }

    @Test func securityStoreAndExecutorSendNonLocalizedDiagnosticErrorsToCore() async throws {
        final class FailingBackend: SecurityStoreV4Backend, @unchecked Sendable {
            let err = NSError(
                domain: "TestKeychain",
                code: -25308,
                userInfo: [NSLocalizedDescriptionKey: "localized keychain message"]
            )
            func readBuckets() throws -> [SecurityStoreBucketKey: SecurityStoreStoredBucket] { throw err }
            func writeBuckets(_ buckets: [SecurityStoreBucketKey: SecurityStoreStoredBucket]) throws { throw err }
            func readKeys() throws -> [SecurityStoreKeyId: SecurityStoreStoredKey] { throw err }
            func writeKeys(_ keys: [SecurityStoreKeyId: SecurityStoreStoredKey]) throws { throw err }
            func readNotify() throws -> Data? { throw err }
            func writeNotify(_ data: Data) throws { throw err }
            func deleteNotify() throws { throw err }
            func readLoginTokenRaw() throws -> Data? { throw err }
            func writeLoginTokenRaw(_ data: Data) throws { throw err }
            func deleteLoginToken() throws { throw err }
            func hasUpgradeNotice() throws -> Bool { throw err }
            func setUpgradeNotice(_ on: Bool) throws { throw err }
            func detectAndClearLegacy() throws -> Bool { throw err }
            func clearAllBacking() throws { throw err }
        }
        struct FailingStore: SecurityStoreV4Proxy {
            let securityCore: SecurityStoreV4Core
        }
        let store = FailingStore(securityCore: SecurityStoreV4Core(lock: NSRecursiveLock(), backend: FailingBackend()))
        let storageRes = store.executeStorage(.with { $0.opID = 10; $0.op = .readBootstrap })
        #expect(storageRes.error == "TestKeychain:-25308")

        let mailbox = Mailbox<PBCoreEvent>()
        let exec = SecurityExecutor(store: store, http: HTTP()) { mailbox.put($0) }
        defer { exec.close() }
        exec.keyGenerate(.with { $0.opID = 11; $0.keyKind = .deviceEd; $0.persist = true })
        let genRes = try await mailbox.take().security.securityKeyGenerated
        #expect(genRes.error == "TestKeychain:-25308")
        exec.keySign(.with { $0.opID = 12; $0.keyKind = .deviceEd; $0.message = Data([1]) })
        let signRes = try await mailbox.take().security.securityKeySigned
        #expect(signRes.error == "TestKeychain:-25308")
    }

    @Test func securityClientAndExecutorAbortPromptlyOnCancellationAndTimeout() async throws {
        // 1. SecurityClient cancelled while waiting on a silent dispatcher throws CancellationError immediately.
        let dispatched = TestLatch()
        let client = SecurityClient(
            dispatchEvent: { _ in Task { await dispatched.open() } },
            isClosedFn: { false }
        )
        let waiter = Task { try await client.bootstrap() }
        try await dispatched.wait(timeoutMs: 5_000, label: "bootstrap dispatch")
        waiter.cancel()
        await #expect(throws: CancellationError.self) {
            _ = try await waiter.value
        }

        // 2. Closing executor cancels in-flight HTTP request and stops URLSession loading promptly.
        let started = TestLatch()
        let stopped = TestLatch()
        let stallHost = "stall-sec-\(UUID().uuidString.lowercased()).example.com"
        StalledRPCProtocol.register(host: stallHost, started: started, stopped: stopped)
        defer { StalledRPCProtocol.unregister(host: stallHost) }

        let stalledCfg = HTTP.defaultConfiguration()
        stalledCfg.protocolClasses = [StalledRPCProtocol.self]
        let stalledExec = SecurityExecutor(
            store: MemorySecurityStoreV4(),
            http: HTTP(configuration: stalledCfg),
            allowPlainHttp: true,
            emit: { _ in }
        )
        stalledExec.relayRpc(.with {
            $0.opID = 77
            $0.method = .getSecurityStates
            $0.path = "/remoteagent.v1.ClientService/GetSecurityStates"
            $0.server = "https://\(stallHost)"
        })
        try await started.wait(timeoutMs: 5_000, label: "stalled security rpc start")
        stalledExec.close()
        try await stopped.wait(timeoutMs: 5_000, label: "stalled security rpc cancel")

        // 3. Structured transportErrorKind mapping (timeout, dnsUnresolved, network, invalidInput) without shell connectCode.
        let errCfg = HTTP.defaultConfiguration()
        errCfg.protocolClasses = [ScriptedErrorRPCProtocol.self]
        let timeoutHost = "timeout-\(UUID().uuidString.lowercased()).example.com"
        let dnsHost = "dns-\(UUID().uuidString.lowercased()).example.com"
        let netHost = "net-\(UUID().uuidString.lowercased()).example.com"
        ScriptedErrorRPCProtocol.register(host: timeoutHost, code: .timedOut)
        ScriptedErrorRPCProtocol.register(host: dnsHost, code: .cannotFindHost)
        ScriptedErrorRPCProtocol.register(host: netHost, code: .cannotConnectToHost)
        defer {
            ScriptedErrorRPCProtocol.unregister(host: timeoutHost)
            ScriptedErrorRPCProtocol.unregister(host: dnsHost)
            ScriptedErrorRPCProtocol.unregister(host: netHost)
        }
        let mailbox = Mailbox<PBCoreEvent>()
        let exec = SecurityExecutor(
            store: MemorySecurityStoreV4(),
            http: HTTP(configuration: errCfg),
            allowPlainHttp: true,
            emit: { mailbox.put($0) }
        )
        defer { exec.close() }

        exec.relayRpc(.with {
            $0.opID = 78
            $0.method = .getSecurityStates
            $0.path = "/remoteagent.v1.ClientService/GetSecurityStates"
            $0.server = "https://\(timeoutHost)"
            $0.timeoutMs = 5_000
        })
        let timeoutRes = try await mailbox.take().transport.relayRpcResult
        #expect(timeoutRes.opID == 78)
        #expect(timeoutRes.transportErrorKind == .timeout)

        exec.relayRpc(.with {
            $0.opID = 79
            $0.method = .getSecurityStates
            $0.path = "/remoteagent.v1.ClientService/GetSecurityStates"
            $0.server = "https://\(dnsHost)"
            $0.timeoutMs = 5_000
        })
        let dnsRes = try await mailbox.take().transport.relayRpcResult
        #expect(dnsRes.opID == 79)
        #expect(dnsRes.transportErrorKind == .dnsUnresolved)

        exec.relayRpc(.with {
            $0.opID = 80
            $0.method = .getSecurityStates
            $0.path = "/remoteagent.v1.ClientService/GetSecurityStates"
            $0.server = "https://\(netHost)"
            $0.timeoutMs = 5_000
        })
        let netRes = try await mailbox.take().transport.relayRpcResult
        #expect(netRes.opID == 80)
        #expect(netRes.transportErrorKind == .network)

        exec.relayRpc(.with {
            $0.opID = 81
            $0.method = .getSecurityStates
            $0.path = ""
            $0.server = "https://\(netHost)"
        })
        let invalidRes = try await mailbox.take().transport.relayRpcResult
        #expect(invalidRes.opID == 81)
        #expect(invalidRes.transportErrorKind == .invalidInput)

        // Core-provided timeoutMs enforces deadline on a stalled socket.
        let stallTimeoutStarted = TestLatch()
        let stallTimeoutStopped = TestLatch()
        let stallTimeoutHost = "stall-to-\(UUID().uuidString.lowercased()).example.com"
        StalledRPCProtocol.register(host: stallTimeoutHost, started: stallTimeoutStarted, stopped: stallTimeoutStopped)
        defer { StalledRPCProtocol.unregister(host: stallTimeoutHost) }
        let stallTimeoutCfg = HTTP.defaultConfiguration()
        stallTimeoutCfg.protocolClasses = [StalledRPCProtocol.self]
        let stallTimeoutMailbox = Mailbox<PBCoreEvent>()
        let stallTimeoutExec = SecurityExecutor(
            store: MemorySecurityStoreV4(),
            http: HTTP(configuration: stallTimeoutCfg),
            allowPlainHttp: true,
            emit: { stallTimeoutMailbox.put($0) }
        )
        defer { stallTimeoutExec.close() }
        stallTimeoutExec.relayRpc(.with {
            $0.opID = 82
            $0.method = .getSecurityStates
            $0.path = "/remoteagent.v1.ClientService/GetSecurityStates"
            $0.server = "https://\(stallTimeoutHost)"
            $0.timeoutMs = 20
        })
        let timedOutRes = try await stallTimeoutMailbox.take().transport.relayRpcResult
        #expect(timedOutRes.opID == 82)
        #expect(timedOutRes.transportErrorKind == .timeout)
        try await stallTimeoutStopped.wait(timeoutMs: 5_000, label: "timed out relay rpc cancelled")
    }

    @Test func relayRpcTimeoutPosixDnsAndInvalidUrlSemantics() async throws {
        // 1. timeout_ms > 45s is not truncated; timeout_ms <= 0 falls back to 45s like Web and Android.
        let inspectCfg = HTTP.defaultConfiguration()
        inspectCfg.protocolClasses = [TimeoutInspectRPCProtocol.self]
        let inspectMailbox = Mailbox<PBCoreEvent>()
        let inspectExec = SecurityExecutor(
            store: MemorySecurityStoreV4(),
            http: HTTP(configuration: inspectCfg),
            allowPlainHttp: false,
            emit: { inspectMailbox.put($0) }
        )
        defer { inspectExec.close() }

        let longHost = "long-to-\(UUID().uuidString.lowercased()).example.com"
        inspectExec.relayRpc(.with {
            $0.opID = 101
            $0.method = .forward
            $0.path = "/remoteagent.v1.ClientService/Forward"
            $0.server = "https://\(longHost)"
            $0.timeoutMs = 90_000
        })
        let longRes = try await inspectMailbox.take().transport.relayRpcResult
        #expect(longRes.opID == 101 && longRes.transportErrorKind == .none)
        #expect(TimeoutInspectRPCProtocol.takeTimeout(forHost: longHost) == 90.0)

        let unlimitedHost = "no-to-\(UUID().uuidString.lowercased()).example.com"
        inspectExec.relayRpc(.with {
            $0.opID = 102
            $0.method = .forward
            $0.path = "/remoteagent.v1.ClientService/Forward"
            $0.server = "https://\(unlimitedHost)"
            $0.timeoutMs = 0
        })
        let unlimitedRes = try await inspectMailbox.take().transport.relayRpcResult
        #expect(unlimitedRes.opID == 102 && unlimitedRes.transportErrorKind == .none)
        #expect(TimeoutInspectRPCProtocol.takeTimeout(forHost: unlimitedHost) == 45.0)

        // 2. Invalid server URL classifies as INVALID_INPUT with non-localized ASCII detail.
        inspectExec.relayRpc(.with {
            $0.opID = 103
            $0.method = .getSecurityStates
            $0.path = "/remoteagent.v1.ClientService/GetSecurityStates"
            $0.server = "http://relay.example.com"
            $0.timeoutMs = 5_000
        })
        let badSchemeRes = try await inspectMailbox.take().transport.relayRpcResult
        #expect(badSchemeRes.opID == 103)
        #expect(badSchemeRes.transportErrorKind == .invalidInput)
        #expect(badSchemeRes.diagnosticMessage == "invalid server url")

        // 3. POSIX ETIMEDOUT -> TIMEOUT; only true DNS failures -> DNS_UNRESOLVED;
        //    local offline errors -> NETWORK with non-localized ASCII detail.
        let errCfg = HTTP.defaultConfiguration()
        errCfg.protocolClasses = [ScriptedErrorRPCProtocol.self]
        let posixHost = "posix-to-\(UUID().uuidString.lowercased()).example.com"
        let dnsLookupHost = "dns-lookup-\(UUID().uuidString.lowercased()).example.com"
        let offlineHost = "offline-\(UUID().uuidString.lowercased()).example.com"
        let dataNotAllowedHost = "nodata-\(UUID().uuidString.lowercased()).example.com"
        let roamingHost = "roaming-\(UUID().uuidString.lowercased()).example.com"
        ScriptedErrorRPCProtocol.register(
            host: posixHost,
            error: NSError(domain: NSPOSIXErrorDomain, code: Int(ETIMEDOUT))
        )
        ScriptedErrorRPCProtocol.register(host: dnsLookupHost, code: .dnsLookupFailed)
        ScriptedErrorRPCProtocol.register(host: offlineHost, code: .notConnectedToInternet)
        ScriptedErrorRPCProtocol.register(host: dataNotAllowedHost, code: .dataNotAllowed)
        ScriptedErrorRPCProtocol.register(host: roamingHost, code: .internationalRoamingOff)
        defer {
            ScriptedErrorRPCProtocol.unregister(host: posixHost)
            ScriptedErrorRPCProtocol.unregister(host: dnsLookupHost)
            ScriptedErrorRPCProtocol.unregister(host: offlineHost)
            ScriptedErrorRPCProtocol.unregister(host: dataNotAllowedHost)
            ScriptedErrorRPCProtocol.unregister(host: roamingHost)
        }

        let errMailbox = Mailbox<PBCoreEvent>()
        let errExec = SecurityExecutor(
            store: MemorySecurityStoreV4(),
            http: HTTP(configuration: errCfg),
            allowPlainHttp: true,
            emit: { errMailbox.put($0) }
        )
        defer { errExec.close() }

        let cases: [(UInt64, String, PBRelayTransportErrorKind)] = [
            (201, posixHost, .timeout),
            (202, dnsLookupHost, .dnsUnresolved),
            (203, offlineHost, .network),
            (204, dataNotAllowedHost, .network),
            (205, roamingHost, .network),
        ]
        for (opID, host, expectedKind) in cases {
            errExec.relayRpc(.with {
                $0.opID = opID
                $0.method = .getSecurityStates
                $0.path = "/remoteagent.v1.ClientService/GetSecurityStates"
                $0.server = "https://\(host)"
                $0.timeoutMs = 5_000
            })
            let res = try await errMailbox.take().transport.relayRpcResult
            #expect(res.opID == opID)
            #expect(res.transportErrorKind == expectedKind, "host=\(host)")
            if expectedKind != .timeout {
                #expect(res.diagnosticMessage.hasPrefix("\(NSURLErrorDomain):"))
            }
        }
    }

    @Test func relayRpcRoundTripHeadersErrorDetailsCancelAndBootstrapToken() async throws {
        // 1. POST unary round-trip carries Authorization, Attempt, Connect-Protocol-Version, and returns body + relayEpoch.
        let listener = try Listener()
        defer { listener.close() }
        let captured = OSAllocatedUnfairLock<String>(initialState: "")
        let reqBody = try PBGetChallengeRequest.with { $0.deviceID = "dev-42" }.serializedData()
        let respBody = try PBLoginResponse.with { $0.token = "resp-tok" }.serializedData()

        var detail = PBNotForwarded()
        detail.reason = "machine_offline"
        let detailBytes = try detail.serializedData()
        let detailB64 = detailBytes.base64EncodedString().replacingOccurrences(of: "=", with: "")
        let errJson = Data("""
        {"code":"unavailable","message":"offline","details":[{"type":"remoteagent.v1.NotForwarded","value":"\(detailB64)"}]}
        """.utf8)

        listener.serve { fd in
            guard let headLines = readHead(fd) else { return }
            let head = headLines.joined(separator: "\r\n")
            captured.withLock { $0 = head }
            if head.hasPrefix("GET /healthz ") {
                let res = "HTTP/1.1 200 OK\r\nRemote-Agent-Relay-Epoch: 99\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok"
                writeAll(fd, Data(res.utf8))
            } else if head.contains("/Forward ") {
                let header = "HTTP/1.1 503 Service Unavailable\r\nContent-Type: application/json\r\nRemote-Agent-Relay-Epoch: 77\r\nContent-Length: \(errJson.count)\r\nConnection: close\r\n\r\n"
                writeAll(fd, Data(header.utf8) + errJson)
            } else {
                let header = "HTTP/1.1 200 OK\r\nContent-Type: application/proto\r\nRemote-Agent-Relay-Epoch: 55\r\nContent-Length: \(respBody.count)\r\nConnection: close\r\n\r\n"
                writeAll(fd, Data(header.utf8) + respBody)
            }
        }

        let mailbox = Mailbox<PBCoreEvent>()
        let store = MemorySecurityStoreV4()
        let serverURL = "http://127.0.0.1:\(listener.port)"
        store.writeBuckets([
            SecurityStoreBucketKey(bucket: 1, key: ""): SecurityStoreStoredBucket(bucket: 1, key: "", revision: "1", data: Data([1]))
        ])
        store.saveLoginToken(SavedLogin(token: "saved-tok", expiresMs: 9_876_543), server: serverURL, deviceId: "dev-42")
        let exec = SecurityExecutor(
            store: store,
            http: HTTP(),
            allowPlainHttp: true,
            defaultServer: serverURL,
            defaultDeviceId: "dev-42",
            emit: { mailbox.put($0) }
        )
        defer { exec.close() }

        // ReadBootstrap hydrates persisted login token for defaultDeviceId.
        exec.storage(.with { $0.opID = 10; $0.op = .readBootstrap })
        let bootRes = try await mailbox.take().security.securityStorageResult
        #expect(bootRes.opID == 10)
        #expect(bootRes.loginToken == "saved-tok")
        #expect(bootRes.loginTokenExpiresMs == 9_876_543)

        // POST round-trip.
        exec.relayRpc(.with {
            $0.opID = 11
            $0.method = .getChallenge
            $0.path = "/remoteagent.v1.AuthService/GetChallenge"
            $0.authToken = "tok-abc"
            $0.attemptHeader = "att-7"
            $0.requestBytes = reqBody
        })
        let postRes = try await mailbox.take().transport.relayRpcResult
        #expect(postRes.opID == 11)
        #expect(postRes.transportErrorKind == .none)
        #expect(postRes.responseBytes == respBody)
        #expect(postRes.relayEpoch == "55")
        let lastHead = captured.withLock { $0 }
        #expect(lastHead.contains("Authorization: Bearer tok-abc"))
        #expect(lastHead.contains("Remote-Agent-Attempt: att-7"))
        #expect(lastHead.contains("Connect-Protocol-Version: 1"))

        // GET /healthz round-trip.
        exec.relayRpc(.with {
            $0.opID = 12
            $0.method = .healthz
            $0.path = "/healthz"
        })
        let healthRes = try await mailbox.take().transport.relayRpcResult
        #expect(healthRes.opID == 12)
        #expect(healthRes.transportErrorKind == .none)
        #expect(healthRes.relayEpoch == "99")

        // Raw HTTP 503 + Content-Type + error JSON body + relayEpoch passthrough to Core.
        exec.relayRpc(.with {
            $0.opID = 13
            $0.method = .forward
            $0.path = "/remoteagent.v1.ClientService/Forward"
            $0.authToken = "tok-abc"
            $0.requestBytes = Data([1, 2])
        })
        let errRes = try await mailbox.take().transport.relayRpcResult
        #expect(errRes.opID == 13)
        #expect(errRes.httpStatus == 503)
        #expect(errRes.contentType == "application/json")
        #expect(errRes.rawErrorBody == errJson)
        #expect(errRes.relayEpoch == "77")

        // Cancel effect aborts an in-flight stalled request without emitting RelayRpcResultEvent.
        let started = TestLatch()
        let stopped = TestLatch()
        let stallHost = "stall-relay-\(UUID().uuidString.lowercased()).example.com"
        StalledRPCProtocol.register(host: stallHost, started: started, stopped: stopped)
        defer { StalledRPCProtocol.unregister(host: stallHost) }

        let stalledCfg = HTTP.defaultConfiguration()
        stalledCfg.protocolClasses = [StalledRPCProtocol.self]
        let cancelMailbox = Mailbox<PBCoreEvent>()
        let cancelExec = SecurityExecutor(
            store: MemorySecurityStoreV4(),
            http: HTTP(configuration: stalledCfg),
            allowPlainHttp: true,
            defaultServer: "https://\(stallHost)",
            emit: { cancelMailbox.put($0) }
        )
        defer { cancelExec.close() }
        cancelExec.relayRpc(.with {
            $0.opID = 99
            $0.method = .listMachines
            $0.path = "/remoteagent.v1.ClientService/ListMachines"
        })
        try await started.wait(timeoutMs: 5_000, label: "stalled relay rpc start")
        cancelExec.cancelRelayRpc(.with { $0.opID = 99 })
        try await stopped.wait(timeoutMs: 5_000, label: "stalled relay rpc cancel")
        #expect(cancelMailbox.all.isEmpty)
    }

    @Test func opaqueScheduleCacheBlobRoundTripAndMachineDeletion() async throws {
        let cache = MemoryCache()
        let remote = try Remote(
            account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
            http: HTTP(),
            cache: cache,
            securityStore: MemorySecurityStoreV4()
        )
        defer { remote.close() }

        let opaque = Data([0xde, 0xad, 0xbe, 0xef, 0x01, 0x02])
        await remote.writeScheduleCacheBlob("m1", blob: opaque)
        #expect(try await remote.readScheduleCacheBlob("m1") == opaque)

        await remote.executeCacheDelete(.with { $0.removeMachineID = "m1" })
        #expect(try await remote.readScheduleCacheBlob("m1") == nil)

        await remote.writeScheduleCacheBlob("m2", blob: opaque)
        await remote.deleteScheduleCache("m2")
        #expect(try await remote.readScheduleCacheBlob("m2") == nil)
    }

    @Test func structuredCacheEffectsPassOpaquePayloadsAndForwardSetSessionOpen() async throws {
        let cache = MemoryCache()
        let remote = try Remote(
            account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
            http: HTTP(),
            cache: cache,
            securityStore: MemorySecurityStoreV4()
        )
        defer { remote.close() }

        // Opaque non-protobuf payloads prove RemoteRpc performs zero v1 wire decoding.
        let m1Raw = Data("opaque-machine-1".utf8)
        let s1Raw = Data("opaque-session-1".utf8)
        let e1Raw = Data("opaque-event-1".utf8)
        let e5Raw = Data("opaque-event-5".utf8)
        let snapRaw = Data("opaque-snap-1".utf8)
        let prefsRaw = Data("opaque-prefs".utf8)

        await remote.executeCacheWrite(.with { $0.putMachine = .with { $0.machineID = "m1"; $0.raw = m1Raw } })
        await remote.executeCacheWrite(.with { $0.putSession = .with { $0.sessionID = "s1"; $0.machineID = "m1"; $0.raw = s1Raw } })
        await remote.executeCacheWrite(.with { $0.keepOwner = .with { $0.sessionID = "s-owner"; $0.machineID = "m1" } })
        await remote.executeCacheWrite(.with { $0.rawWritePrefs = prefsRaw })
        await remote.executeCacheWrite(.with {
            $0.writeStoredEvents = .with {
                $0.sessionID = "s1"
                $0.rows = [
                    .with { $0.seq = 1; $0.raw = e1Raw },
                    .with { $0.seq = 5; $0.raw = e5Raw },
                ]
                $0.rawSnapshot = snapRaw
            }
        })
        await remote.executeCacheWrite(.with {
            $0.writeStoredEvents = .with {
                $0.sessionID = "s-owner"
                $0.rows = [.with { $0.seq = 1; $0.raw = e1Raw }]
            }
        })

        // Bootstrap returns only listed sessions and opaque machine/prefs bytes.
        let boot = await remote.executeCacheRead(.with { $0.bootstrap = .with { $0.opID = 10 } }).lifecycle.cacheBootstrapLoaded
        #expect(boot.opID == 10)
        #expect(boot.rawMachines == [m1Raw])
        #expect(boot.rawSessions == [s1Raw])
        #expect(boot.rawPrefs == prefsRaw)

        // Pure range read returns gapped events verbatim with no shell-side gap truncation.
        let before = await remote.executeCacheRead(.with {
            $0.events = .with { $0.opID = 11; $0.sessionID = "s1"; $0.beforeSeq = 6; $0.limit = 10; $0.includeSnapshot = true }
        }).lifecycle.cacheEventsLoaded
        #expect(before.rawEvents == [e1Raw, e5Raw])
        #expect(before.rawSnapshot == snapRaw)

        // Newest read honors caller limit directly (takes the newest 1, not prefix(1)).
        let newest1 = await remote.executeCacheRead(.with {
            $0.events = .with { $0.opID = 12; $0.sessionID = "s1"; $0.newest = true; $0.limit = 1 }
        }).lifecycle.cacheEventsLoaded
        #expect(newest1.rawEvents == [e5Raw])

        // setSessionOpen forwards open/close state to the cache.
        await remote.executeCacheWrite(.with { $0.setSessionOpen = .with { $0.sessionID = "s1"; $0.open = true } })
        #expect(cache.openSessionIDs == ["s1"])
        await remote.executeCacheWrite(.with { $0.setSessionOpen = .with { $0.sessionID = "s1"; $0.open = false } })
        #expect(cache.openSessionIDs.isEmpty)

        // unlistSession hides the session from bootstrap while keeping events & snapshot.
        await remote.executeCacheDelete(.with { $0.unlistSessionID = "s1" })
        let bootAfterUnlist = await remote.executeCacheRead(.with { $0.bootstrap = .with { $0.opID = 13 } }).lifecycle.cacheBootstrapLoaded
        #expect(bootAfterUnlist.rawSessions.isEmpty)
        let afterUnlist = await remote.executeCacheRead(.with {
            $0.events = .with { $0.opID = 14; $0.sessionID = "s1"; $0.newest = true; $0.limit = 10; $0.includeSnapshot = true }
        }).lifecycle.cacheEventsLoaded
        #expect(afterUnlist.rawEvents == [e1Raw, e5Raw])
        #expect(afterUnlist.rawSnapshot == snapRaw)

        // dropMachineEventCaches clears both unlisted and keepOwner sessions for the machine.
        await remote.executeCacheDelete(.with { $0.dropMachineEventCachesID = "m1" })
        #expect(cache.allEvents(sessionId: "s1").isEmpty)
        #expect(cache.allEvents(sessionId: "s-owner").isEmpty)
        #expect(await cache.blob(name: "snapshot/s1") == nil)
    }

    /// §1.4: `executeCacheDelete` delegates atomic snapshot/schedule cleanup to `CipherCache`
    /// without issuing redundant `removeBlob` or `dropMachineEventCaches` write transactions.
    @Test func executeCacheDeleteAvoidsRedundantWriteTransactions() async throws {
        final class RecordingDeleteCache: CipherCache, @unchecked Sendable {
            private let lock = NSLock()
            private var ops: [String] = []
            var recorded: [String] { lock.withLock { ops } }
            private func record(_ op: String) { lock.withLock { ops.append(op) } }

            func machines() async throws -> [Data] { [] }
            func sessions() async throws -> [Data] { [] }
            func eventPage(sessionId: String, afterSeq: UInt64, limit: Int) async throws -> [Data] { [] }
            func newestEvents(sessionId: String, limit: Int) async throws -> [Data] { [] }
            func putMachine(id: String, raw: Data) async {}
            func putSession(id: String, machineId: String, raw: Data) async {}
            func putEvents(sessionId: String, rows: [CachedEventRow]) async {}
            func dropEvents(sessionId: String) async { record("dropEvents:\(sessionId)") }
            func dropMachineEventCaches(machineId: String) async { record("dropMachineEventCaches:\(machineId)") }
            func removeMachine(id: String) async { record("removeMachine:\(id)") }
            func removeSession(id: String) async { record("removeSession:\(id)") }
            func unlistSession(id: String) async { record("unlistSession:\(id)") }
            func removeBlob(name: String) async { record("removeBlob:\(name)") }
        }

        let spy = RecordingDeleteCache()
        let remote = try Remote(
            account: Account(server: "https://example.com", deviceId: "dev-1", accountId: "acc-1"),
            http: HTTP(),
            cache: spy,
            securityStore: MemorySecurityStoreV4()
        )
        defer { remote.close() }

        await remote.executeCacheDelete(.with { $0.dropEventsSessionID = "s1" })
        await remote.executeCacheDelete(.with { $0.removeSessionID = "s2" })
        await remote.executeCacheDelete(.with { $0.removeMachineID = "m1" })

        #expect(spy.recorded == [
            "dropEvents:s1",
            "removeSession:s2",
            "removeMachine:m1",
        ])
    }
}

extension ServerTests {
    @Suite(.serialized, .timeLimit(.minutes(2))) struct NotifyCoreOpeningTests {
        @Test func openNotifyEnvelopeAndMachineDiskNoticeWorkEndToEnd() async throws {
            try await World.run(setUp: { w in
                try await w.daemon.putMachine("notify-mac")
            }) { w in
                let adminStore = try #require(TestSecurity.find(w.server.url)?.store(w.phone.account.deviceId))
                let admin = try await w.remote(w.phone.account)
                _ = try await admin.testSyncSecurity()
                _ = try await admin.testRenewLease(force: true)
                let notifyBlob = try #require(adminStore.readNotifyBlob())

                let daemon = w.daemon
                let security = try TestSecurity.get(w.server.url)
                var content = PBNotifyContent()
                content.kind = .machineDisk
                content.machineID = daemon.id
                content.machineName = "Notify Mac"
                content.diskStatus.observedMs = 1
                content.diskStatus.availableBytes = 1_500_000_000
                content.diskStatus.pressure = .critical
                var header = PBHeader()
                header.kind = .notify
                header.machineID = daemon.id
                header.requestID = "disk:1:\(PBResourcePressure.critical.rawValue)"
                let envData = try security.seal(daemon.account, header, content).serializedData()
                let expectedTag = "\(daemon.id)/NOTIFY_KIND_MACHINE_DISK"
                let noticeEn = try receiveMachineDiskNotification(
                    envelope: envData,
                    notifyRecord: notifyBlob,
                    machineID: daemon.id,
                    tag: expectedTag,
                    showContent: true,
                    locked: false,
                    locale: "en"
                )
                #expect(noticeEn?.machineID == daemon.id)
                #expect(noticeEn?.tag == expectedTag)
                #expect(noticeEn?.body == "Clean up now or sessions may not start.")
                let noticeZh = try receiveMachineDiskNotification(
                    envelope: envData,
                    notifyRecord: notifyBlob,
                    machineID: daemon.id,
                    tag: expectedTag,
                    showContent: true,
                    locked: false,
                    locale: "zh-CN"
                )
                #expect(noticeZh?.title == "Notify Mac 磁盘快满了，只剩 1.5 GB")

                // Locked state must redact detail to full_generic_body.
                let lockedNotice = try receiveMachineDiskNotification(
                    envelope: envData,
                    notifyRecord: notifyBlob,
                    machineID: daemon.id,
                    tag: expectedTag,
                    showContent: true,
                    locked: true,
                    locale: "en"
                )
                #expect(lockedNotice?.title == "")
                #expect(lockedNotice?.body == L10n.machineStatusHomeWarning(locale: "en"))

                // Fail-closed when outer tag or machineID does not match.
                let wrongTag = try receiveMachineDiskNotification(
                    envelope: envData,
                    notifyRecord: notifyBlob,
                    machineID: daemon.id,
                    tag: "wrong-tag",
                    showContent: true,
                    locked: false,
                    locale: "en"
                )
                #expect(wrongTag == nil)

                var tampered = try PBEnvelope(serializedBytes: envData)
                tampered.signature[0] ^= 0xff
                #expect(throws: SecurityWorkflowError.self) {
                    _ = try receiveMachineDiskNotification(
                        envelope: try tampered.serializedData(),
                        notifyRecord: notifyBlob,
                        machineID: daemon.id,
                        tag: expectedTag,
                        showContent: true,
                        locked: false,
                        locale: "en"
                    )
                }
            }
        }
    }
}
