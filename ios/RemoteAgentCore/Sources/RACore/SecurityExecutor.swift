import Foundation
import RAProto
import SwiftProtobuf

/// Executes host-side key generation/agreement/signing, v4 storage transactions, and universal
/// unary Connect/HTTP byte-pipe RPC calls requested by Go `clientcore`.
public final class SecurityExecutor: @unchecked Sendable {
    public typealias RelayRpcOverride = @Sendable (PBRelayRpcEffect) async -> PBRelayRpcResultEvent?

    public let store: any SecurityStoreV4
    private let http: HTTP?
    private let emit: @Sendable (PBCoreEvent) async -> Void
    private let relayRpcOverride: RelayRpcOverride?
    private let allowPlainHttp: Bool
    private let lock = NSLock()
    private var defaultServer: String
    private var defaultDeviceId: String
    private var closed = false
    private var inFlightTasks: [UUID: Task<Void, Never>] = [:]
    private var activeRelayTasks: [UInt64: (id: UUID, task: Task<Void, Never>)] = [:]

    public init(
        store: any SecurityStoreV4,
        http: HTTP? = nil,
        allowPlainHttp: Bool = false,
        defaultServer: String = "",
        defaultDeviceId: String = "",
        relayRpcOverride: RelayRpcOverride? = nil,
        emit: @escaping @Sendable (PBCoreEvent) async -> Void
    ) {
        self.store = store
        self.http = http
        self.allowPlainHttp = allowPlainHttp
        self.defaultServer = defaultServer
        self.defaultDeviceId = defaultDeviceId
        self.relayRpcOverride = relayRpcOverride
        self.emit = emit
    }

    public func setDefaultAccount(server: String, deviceId: String) {
        lock.withLock {
            defaultServer = server
            defaultDeviceId = deviceId
        }
    }

    public func close() {
        let tasks = lock.withLock { () -> [Task<Void, Never>] in
            guard !closed else { return [] }
            closed = true
            let list = Array(inFlightTasks.values) + activeRelayTasks.values.map(\.task)
            inFlightTasks.removeAll()
            activeRelayTasks.removeAll()
            return list
        }
        for t in tasks { t.cancel() }
    }

    public func handleEffect(_ eff: PBCoreEffect) -> Bool {
        switch eff.domain {
        case .security(let sec):
            switch sec.effect {
            case .securityKeyGenerate(let k): keyGenerate(k)
            case .securityKeySign(let s): keySign(s)
            case .securityKeyAgree(let a): keyAgree(a)
            case .securityKeyEncapsulate(let e): keyEncapsulate(e)
            case .securityKeyDiscard(let d): keyDiscard(d)
            case .securityStorage(let s): storage(s)
            default: return false
            }
            return true
        case .transport(let tr):
            switch tr.effect {
            case .relayRpc(let r): relayRpc(r)
            case .relayRpcCancel(let c): cancelRelayRpc(c)
            default: return false
            }
            return true
        default:
            return false
        }
    }

    private func enqueueOp(_ work: @escaping @Sendable () async -> PBCoreEvent) {
        spawnAsync { [self] in await sendEvent(await work()) }
    }

    public func keyGenerate(_ eff: PBSecurityKeyGenerateEffect) {
        enqueueOp { [self] in
            var ev = PBSecurityKeyGeneratedEvent(); ev.opID = eff.opID
            do { ev.publicKey = try store.generateKey(kind: eff.keyKind, slot: eff.slot, persist: eff.persist) }
            catch { ev.error = coreErrorDetail(error) }
            return PBCoreEvent.with { $0.security.securityKeyGenerated = ev }
        }
    }

    public func keySign(_ eff: PBSecurityKeySignEffect) {
        enqueueOp { [self] in
            var ev = PBSecurityKeySignedEvent(); ev.opID = eff.opID
            if eff.message.isEmpty { ev.error = "empty message to sign" }
            else {
                do { ev.signature = try store.signKey(kind: eff.keyKind == .unspecified ? .deviceEd : eff.keyKind, slot: eff.slot, message: eff.message) }
                catch { ev.error = coreErrorDetail(error) }
            }
            return PBCoreEvent.with { $0.security.securityKeySigned = ev }
        }
    }

    public func keyAgree(_ eff: PBSecurityKeyAgreeEffect) {
        enqueueOp { [self] in
            var ev = PBSecurityKeyAgreedEvent(); ev.opID = eff.opID
            do { ev.shared = try store.agreeKey(kind: eff.keyKind == .unspecified ? .deviceX : eff.keyKind, slot: eff.slot, peerPublic: eff.peerPublic) }
            catch { ev.error = coreErrorDetail(error) }
            return PBCoreEvent.with { $0.security.securityKeyAgreed = ev }
        }
    }

    public func keyEncapsulate(_ eff: PBSecurityKeyEncapsulateEffect) {
        enqueueOp { [self] in
            var ev = PBSecurityKeyEncapsulatedEvent(); ev.opID = eff.opID
            do { ev.pairs = try store.encapsulate(recipients: eff.recipients) }
            catch { ev.error = coreErrorDetail(error) }
            return PBCoreEvent.with { $0.security.securityKeyEncapsulated = ev }
        }
    }

    public func keyDiscard(_ eff: PBSecurityKeyDiscardEffect) {
        spawnAsync { [self] in store.discardKey(kind: eff.keyKind, slot: eff.slot) }
    }

    public func storage(_ eff: PBSecurityStorageEffect) {
        enqueueOp { [self] in
            var res = store.executeStorage(eff)
            if eff.op == .readBootstrap && res.loginToken.isEmpty {
                let (server, deviceId) = lock.withLock { (defaultServer, defaultDeviceId) }
                if !server.isEmpty && !deviceId.isEmpty,
                   let saved = store.loadLoginToken(server: server, deviceId: deviceId),
                   !saved.token.isEmpty
                {
                    res.loginToken = saved.token
                    res.loginTokenExpiresMs = saved.expiresMs
                }
            }
            return PBCoreEvent.with { $0.security.securityStorageResult = res }
        }
    }

    public func relayRpc(_ eff: PBRelayRpcEffect) {
        let opID = eff.opID
        let token = UUID()
        let oldTask: Task<Void, Never>? = lock.withLock {
            guard !closed else { return nil }
            let prev = activeRelayTasks[opID]?.task
            let task = Task { [weak self] in
                guard let self else { return }
                defer {
                    self.lock.withLock {
                        if self.activeRelayTasks[opID]?.id == token {
                            self.activeRelayTasks.removeValue(forKey: opID)
                        }
                    }
                }
                let result = await self.executeRelayUnary(eff)
                guard let result, !Task.isCancelled else { return }
                await self.sendEvent(PBCoreEvent.with { $0.transport.relayRpcResult = result })
            }
            activeRelayTasks[opID] = (token, task)
            return prev
        }
        oldTask?.cancel()
    }

    /// Cancels an in-flight relay RPC without emitting a redundant `RelayRpcResultEvent`:
    /// Core removes `relayRpcOps[opID]` / `tasks[opID]` synchronously before emitting
    /// `RelayRpcCancelEffect`, so any late canceled event would be dropped by Core.
    public func cancelRelayRpc(_ eff: PBRelayRpcCancelEffect) {
        let task = lock.withLock { activeRelayTasks.removeValue(forKey: eff.opID)?.task }
        task?.cancel()
    }

    private func executeRelayUnary(_ eff: PBRelayRpcEffect) async -> PBRelayRpcResultEvent? {
        if let relayRpcOverride {
            return await relayRpcOverride(eff)
        }
        let fallbackServer = lock.withLock { defaultServer }
        let server = eff.server.isEmpty ? fallbackServer : eff.server
        return await Self.executeRelayRpcUnary(
            http: http,
            path: eff.path,
            server: server,
            authToken: eff.authToken,
            timeoutMs: eff.timeoutMs,
            attemptHeader: eff.attemptHeader,
            requestBytes: eff.requestBytes,
            allowPlainHttp: allowPlainHttp,
            opID: eff.opID
        )
    }

    /// Executes a single unary ConnectRPC/HTTP byte-pipe call. Returns `nil` when cancelled via Swift Task cancellation.
    public static func executeRelayRpcUnary(
        http: HTTP?,
        path: String,
        server: String,
        authToken: String = "",
        timeoutMs: Int64 = 0,
        attemptHeader: String = "",
        requestBytes: Data = Data(),
        allowPlainHttp: Bool = false,
        opID: UInt64 = 0
    ) async -> PBRelayRpcResultEvent? {
        var out = PBRelayRpcResultEvent()
        out.opID = opID
        guard !path.isEmpty else {
            out.transportErrorKind = .invalidInput
            out.diagnosticMessage = "missing relay rpc path"
            return out
        }
        guard let http else {
            out.transportErrorKind = .network
            out.diagnosticMessage = "http unavailable"
            return out
        }
        guard !server.isEmpty else {
            out.transportErrorKind = .invalidInput
            out.diagnosticMessage = "missing relay server"
            return out
        }
        let base: String
        do {
            base = try checkedServerURL(server, allowPlainHttp: allowPlainHttp)
        } catch {
            out.transportErrorKind = .invalidInput
            out.diagnosticMessage = "invalid server url"
            return out
        }
        guard let url = URL(string: base + path) else {
            out.transportErrorKind = .invalidInput
            out.diagnosticMessage = "invalid server url"
            return out
        }
        do {
            var req = URLRequest(url: url)
            req.timeoutInterval = timeoutMs > 0
                ? TimeInterval(timeoutMs) / 1000.0
                : TimeInterval(Int32.max)
            if path == "/healthz" {
                req.httpMethod = "GET"
                req.setValue("no-store", forHTTPHeaderField: "Cache-Control")
            } else {
                req.httpMethod = "POST"
                req.httpBody = requestBytes
                req.setValue("application/proto", forHTTPHeaderField: "Content-Type")
                req.setValue("1", forHTTPHeaderField: "Connect-Protocol-Version")
                if !authToken.isEmpty {
                    req.setValue("Bearer \(authToken)", forHTTPHeaderField: "Authorization")
                }
                if !attemptHeader.isEmpty {
                    req.setValue(attemptHeader, forHTTPHeaderField: "Remote-Agent-Attempt")
                }
            }
            let finalReq = req
            let (data, response): (Data, HTTPURLResponse)
            if timeoutMs > 0 {
                (data, response) = try await withTimeout(timeoutMs, sleep: realSleep) {
                    try await http.data(for: finalReq)
                }
            } else {
                (data, response) = try await http.data(for: finalReq)
            }
            if let epoch = response.value(forHTTPHeaderField: "Remote-Agent-Relay-Epoch"), !epoch.isEmpty {
                out.relayEpoch = epoch
            }
            if (200..<300).contains(response.statusCode) {
                out.responseBytes = data
                return out
            }
            out.httpStatus = Int32(response.statusCode)
            if let ct = response.value(forHTTPHeaderField: "Content-Type"), !ct.isEmpty {
                out.contentType = ct
            }
            out.rawErrorBody = data
            return out
        } catch is CancellationError {
            return nil
        } catch is TimedOut {
            out.transportErrorKind = .timeout
            return out
        } catch let e as URLError where e.code == .cancelled {
            if Task.isCancelled { return nil }
            out.transportErrorKind = .canceled
            return out
        } catch {
            if Task.isCancelled { return nil }
            if Self.isRelayTimeoutError(error) {
                out.transportErrorKind = .timeout
                return out
            }
            out.transportErrorKind = Self.isRelayDnsUnresolvedError(error) ? .dnsUnresolved : .network
            out.diagnosticMessage = coreErrorDetail(error)
            return out
        }
    }

    /// True for URLSession or POSIX socket timeouts (including wrapped underlying errors).
    static func isRelayTimeoutError(_ error: Error) -> Bool {
        var current: Error? = error
        var depth = 0
        while let err = current, depth < 8 {
            if err is TimedOut { return true }
            let ns = err as NSError
            if ns.domain == NSURLErrorDomain, ns.code == NSURLErrorTimedOut { return true }
            if ns.domain == NSPOSIXErrorDomain, Int32(ns.code) == ETIMEDOUT { return true }
            current = ns.userInfo[NSUnderlyingErrorKey] as? Error
            depth += 1
        }
        return false
    }

    /// True only for genuine DNS resolution failures; local offline states
    /// (`notConnectedToInternet`, `dataNotAllowed`, `internationalRoamingOff`) classify as `.network`.
    static func isRelayDnsUnresolvedError(_ error: Error) -> Bool {
        var current: Error? = error
        var depth = 0
        while let err = current, depth < 8 {
            let ns = err as NSError
            if ns.domain == NSURLErrorDomain,
               ns.code == NSURLErrorCannotFindHost || ns.code == NSURLErrorDNSLookupFailed
            {
                return true
            }
            current = ns.userInfo[NSUnderlyingErrorKey] as? Error
            depth += 1
        }
        return false
    }

    private func spawnAsync(_ work: @escaping @Sendable () async -> Void) {
        let isClosed = lock.withLock { closed }
        if isClosed { return }
        let id = UUID()
        let task = Task { [weak self] in
            await work()
            _ = self?.lock.withLock { self?.inFlightTasks.removeValue(forKey: id) }
        }
        lock.withLock {
            if closed {
                task.cancel()
            } else {
                inFlightTasks[id] = task
            }
        }
    }

    private func sendEvent(_ ev: PBCoreEvent) async {
        let isClosed = lock.withLock { closed }
        guard !isClosed else { return }
        await emit(ev)
    }

    static func checkedServerURL(_ raw: String, allowPlainHttp: Bool) throws -> String {
        do {
            return try Secret.checkServer(raw)
        } catch {
            if allowPlainHttp, let u = URLComponents(string: raw.trimmingCharacters(in: .whitespacesAndNewlines)),
               u.scheme?.lowercased() == "http", let host = u.host?.lowercased(), !host.isEmpty,
               u.user == nil, u.password == nil
            {
                let shown = host.contains(":") && !host.hasPrefix("[") ? "[\(host)]" : host
                return "http://\(shown)" + (u.port.map { ":\($0)" } ?? "")
            }
            throw error
        }
    }
}

/// Decodes, verifies, and projects a push notification `PBEnvelope` using Go `clientcore` (`notify_blob`)
/// in a short-lived sandboxed `CoreClient` without needing unlocked device private keys.
/// Fail-closed: returns `nil` whenever `expectedKind` is unspecified or Core marks `display.valid == false`.
public func openNotifyDisplayViaCore(
    notifyBlob: Data,
    rawEnvelope: Data,
    expectedKind: PBNotifyKind,
    nowMs: Int64 = Int64(Date().timeIntervalSince1970 * 1000),
    machineId: String = "",
    sessionId: String = "",
    tag: String = "",
    eventKey: String = "",
    fallbackBody: String? = nil
) throws -> PBSecurityNotifyDisplay? {
    guard expectedKind != .unspecified, !rawEnvelope.isEmpty else { return nil }
    let core = try CoreClient()
    defer { core.close() }
    let batch = try core.dispatch(PBCoreEvent.with {
        $0.nowMs = nowMs
        $0.monoMs = nowMs
        $0.security.securityConfig = .with { $0.inlineCrypto = true }
        $0.security.securityOpenNotify = .with {
            $0.opID = 1
            $0.notifyBlob = notifyBlob
            $0.rawEnvelope = rawEnvelope
            $0.nowMs = nowMs
            $0.expectedKind = expectedKind
            $0.machineID = machineId
            $0.sessionID = sessionId
            $0.tag = tag
            $0.eventKey = eventKey
            if let fallbackBody {
                $0.fallbackBody = fallbackBody
            }
        }
    })
    for eff in batch.effects {
        if case .security(let sec)? = eff.domain,
           case .securityNotifyOpened(let res)? = sec.effect,
           res.opID == 1
        {
            if !res.error.isEmpty {
                throw SecurityWorkflowError(message: res.error, code: .invalid, retryable: false, uncertain: false, errorAction: "")
            }
            guard res.hasDisplay, res.display.valid else { return nil }
            return res.display
        }
    }
    return nil
}
