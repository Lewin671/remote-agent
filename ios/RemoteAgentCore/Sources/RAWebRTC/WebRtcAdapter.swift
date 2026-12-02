import Foundation
import RACore
import RAProto
import WebRTC

/// DataChannel-only use of the WebRTC SDK (docs/transport.md §2): no media track is ever created,
/// so neither the microphone nor the camera is touched and no permission is asked; STUN is only
/// the relay host's own server, never TURN or a third party. SDP and candidate strings go to and
/// come from the SDK directly; Core validates them.
public final class WebRtcFactory: RtcFactory, @unchecked Sendable {
    private final class Sdk: @unchecked Sendable {
        let factory: RTCPeerConnectionFactory
        init() {
            RTCInitializeSSL()
            RTCSetMinDebugLogLevel(.none)     // the SDK never logs addresses, SDP or credentials
            factory = RTCPeerConnectionFactory()
        }
    }
    private static let sdk = Sdk()
    public init() {}

    public func create(stun: [String], listener: any RtcPeerListener) throws -> any RtcPeerConnection {
        let config = RTCConfiguration()
        config.iceServers = stun.isEmpty ? [] : [RTCIceServer(urlStrings: stun)]
        config.sdpSemantics = .unifiedPlan
        let observer = PeerObserver(listener: listener)
        guard let pc = Self.sdk.factory.peerConnection(with: config, constraints: RTCMediaConstraints(mandatoryConstraints: nil, optionalConstraints: nil), delegate: observer) else { throw SdkFailure.create }
        observer.pc = pc
        return PeerConnection(pc: pc, observer: observer)
    }
}

enum SdkFailure: Error, Equatable { case create, channel, description, closed }

/// Appends `ufrag <usernameFragment>` when the candidate SDP does not already carry a `ufrag` token.
func normalizeCandidateSdp(_ candidate: String, usernameFragment: String) -> String {
    let ufrag = usernameFragment.trimmingCharacters(in: .whitespacesAndNewlines)
    if ufrag.isEmpty || ufrag.contains(where: \.isWhitespace) { return candidate }
    var trimmed = candidate[...]
    while let last = trimmed.last, last.isWhitespace {
        trimmed = trimmed.dropLast()
    }
    if trimmed.isEmpty { return candidate }
    let tokens = trimmed.split(whereSeparator: \.isWhitespace)
    if tokens.contains("ufrag") { return candidate }
    return "\(trimmed) ufrag \(ufrag)"
}

/// Checks whether the candidate SDP contains adjacent `typ` and `srflx` whitespace-delimited tokens.
func isSrflxCandidateSdp(_ sdp: String) -> Bool {
    let tokens = sdp.split(whereSeparator: \.isWhitespace)
    guard tokens.count >= 2 else { return false }
    for idx in 1..<tokens.count {
        if tokens[idx - 1] == "typ" && tokens[idx] == "srflx" {
            return true
        }
    }
    return false
}

/// Lock-protected registry of pending one-shot continuations for async ObjC WebRTC callbacks.
/// Guarantees every registered continuation is resumed at most once across completion, `close()`,
/// task cancellation, and bounded stats timeouts.
final class PendingContinuationRegistry: @unchecked Sendable {
    private final class Slot<T: Sendable, E: Error>: @unchecked Sendable {
        private enum State {
            case waiting
            case installed(CheckedContinuation<T, E>)
            case settledBeforeInstall(Result<T, E>)
            case done
        }

        private let lock = NSLock()
        private var state: State = .waiting
        private var onSettled: (@Sendable () -> Void)?

        func attachCleanup(_ cleanup: @escaping @Sendable () -> Void) {
            lock.withLock {
                onSettled = cleanup
            }
        }

        /// Installs `continuation` and returns `true` iff the slot was not already settled
        /// (meaning the caller should start the underlying SDK callback).
        func install(_ continuation: CheckedContinuation<T, E>) -> Bool {
            let ready: Result<T, E>? = lock.withLock {
                switch state {
                case .waiting:
                    state = .installed(continuation)
                    return nil
                case .settledBeforeInstall(let result):
                    state = .done
                    return result
                case .installed, .done:
                    return nil
                }
            }
            if let ready {
                continuation.resume(with: ready)
                return false
            }
            return true
        }

        /// Settles the slot at most once. Returns `true` iff this call won the one-shot race.
        @discardableResult
        func resolve(_ result: Result<T, E>) -> Bool {
            let action: (won: Bool, continuation: CheckedContinuation<T, E>?, cleanup: (@Sendable () -> Void)?) = lock.withLock {
                switch state {
                case .waiting:
                    state = .settledBeforeInstall(result)
                    let cleanup = onSettled
                    onSettled = nil
                    return (true, nil, cleanup)
                case .installed(let continuation):
                    state = .done
                    let cleanup = onSettled
                    onSettled = nil
                    return (true, continuation, cleanup)
                case .settledBeforeInstall, .done:
                    return (false, nil, nil)
                }
            }
            action.cleanup?()
            action.continuation?.resume(with: result)
            return action.won
        }
    }

    private let lock = NSLock()
    private var closed = false
    private var nextId: UInt64 = 0
    private var pending: [UInt64: @Sendable () -> Void] = [:]

    var isClosed: Bool { lock.withLock { closed } }
    var pendingCount: Int { lock.withLock { pending.count } }

    private func remove(_ id: UInt64) {
        lock.withLock {
            _ = pending.removeValue(forKey: id)
        }
    }

    func awaitThrowing<T: Sendable>(
        _ start: (_ resolve: @escaping @Sendable (Result<T, Error>) -> Void) -> Void
    ) async throws -> T {
        if Task.isCancelled { throw CancellationError() }
        let slot = Slot<T, Error>()
        let registered: Bool = lock.withLock {
            guard !closed else { return false }
            nextId &+= 1
            let id = nextId
            slot.attachCleanup { [weak self] in self?.remove(id) }
            pending[id] = { _ = slot.resolve(.failure(SdkFailure.closed)) }
            return true
        }
        guard registered else { throw SdkFailure.closed }

        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<T, Error>) in
                if slot.install(continuation) {
                    start { result in
                        _ = slot.resolve(result)
                    }
                }
            }
        } onCancel: {
            _ = slot.resolve(.failure(CancellationError()))
        }
    }

    func awaitWithTimeout<T: Sendable>(
        timeoutMs: UInt64,
        fallback: @escaping @Sendable () -> T,
        onClose: (@Sendable () -> T)? = nil,
        _ start: (_ resolve: @escaping @Sendable (T) -> Void) -> Void
    ) async -> T {
        let closeValue = onClose ?? fallback
        if Task.isCancelled { return fallback() }
        if timeoutMs == 0 {
            return isClosed ? closeValue() : fallback()
        }
        let slot = Slot<T, Never>()
        let registered: Bool = lock.withLock {
            guard !closed else { return false }
            nextId &+= 1
            let id = nextId
            slot.attachCleanup { [weak self] in self?.remove(id) }
            pending[id] = { _ = slot.resolve(.success(closeValue())) }
            return true
        }
        guard registered else { return closeValue() }

        let (nanos, overflow) = timeoutMs.multipliedReportingOverflow(by: 1_000_000)
        let sleepNanos = overflow ? UInt64.max : nanos
        let timeoutTask = Task {
            do {
                try await Task.sleep(nanoseconds: sleepNanos)
            } catch {
                return
            }
            _ = slot.resolve(.success(fallback()))
        }
        defer { timeoutTask.cancel() }

        return await withTaskCancellationHandler {
            await withCheckedContinuation { (continuation: CheckedContinuation<T, Never>) in
                if slot.install(continuation) {
                    start { value in
                        _ = slot.resolve(.success(value))
                    }
                }
            }
        } onCancel: {
            timeoutTask.cancel()
            _ = slot.resolve(.success(fallback()))
        }
    }

    func close() {
        let closers = lock.withLock { () -> [@Sendable () -> Void] in
            if closed { return [] }
            closed = true
            let list = Array(pending.values)
            pending.removeAll()
            return list
        }
        for closer in closers {
            closer()
        }
    }
}

private func iceConnString(_ state: RTCIceConnectionState) -> String {
    switch state {
    case .new: "new"
    case .checking: "checking"
    case .connected: "connected"
    case .completed: "completed"
    case .failed: "failed"
    case .disconnected: "disconnected"
    case .closed: "closed"
    case .count: "count"
    @unknown default: ""
    }
}

private func iceGatherString(_ state: RTCIceGatheringState) -> String {
    switch state {
    case .new: "new"
    case .gathering: "gathering"
    case .complete: "complete"
    @unknown default: ""
    }
}

private func statsCandType(_ value: Any?) -> PBCoreDirectCandType {
    switch value as? String {
    case "host": .host
    case "srflx": .srflx
    case "prflx": .prflx
    case "relay": .relay
    case nil: .unspecified
    default: .other
    }
}

private let ipv4Regex = try! NSRegularExpression(pattern: #"^\d{1,3}(?:\.\d{1,3}){3}$"#)
private let v4MappedRegex = try! NSRegularExpression(pattern: #"^::ffff:\d{1,3}(?:\.\d{1,3}){3}$"#)

private func statsCandFamily(_ value: Any?) -> PBCoreDirectCandFamily {
    guard let s = (value as? String)?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(),
          !s.isEmpty else { return .unspecified }
    let base = String(s.split(separator: "%", maxSplits: 1, omittingEmptySubsequences: false).first ?? "")
    if base.isEmpty || base.hasSuffix(".local") { return .unspecified }
    let range = NSRange(base.startIndex..<base.endIndex, in: base)
    if ipv4Regex.firstMatch(in: base, range: range) != nil || v4MappedRegex.firstMatch(in: base, range: range) != nil {
        return .v4
    }
    return base.contains(":") ? .v6 : .unspecified
}

private func statsInt(_ value: Any?) -> Int32 {
    (value as? NSNumber)?.int32Value ?? 0
}

private final class PeerObserver: NSObject, RTCPeerConnectionDelegate, @unchecked Sendable {
    let listener: any RtcPeerListener
    weak var pc: RTCPeerConnection?
    init(listener: any RtcPeerListener) { self.listener = listener }
    func peerConnection(_ p: RTCPeerConnection, didChange stateChanged: RTCSignalingState) {}
    func peerConnection(_ p: RTCPeerConnection, didAdd stream: RTCMediaStream) {}
    func peerConnection(_ p: RTCPeerConnection, didRemove stream: RTCMediaStream) {}
    func peerConnectionShouldNegotiate(_ p: RTCPeerConnection) {}
    func peerConnection(_ p: RTCPeerConnection, didChange newState: RTCIceConnectionState) {
        let s = iceConnString(newState)
        if !s.isEmpty { listener.onIceConnectionStateChange(s) }
    }
    func peerConnection(_ p: RTCPeerConnection, didChange newState: RTCIceGatheringState) {
        let s = iceGatherString(newState)
        if !s.isEmpty { listener.onIceGatheringStateChange(s) }
        if newState == .complete { listener.onIceGatheringComplete() }
    }
    func peerConnection(_ p: RTCPeerConnection, didGenerate candidate: RTCIceCandidate) {
        listener.onIceCandidate(RtcIceCandidate(
            candidate: candidate.sdp,
            sdpMid: candidate.sdpMid ?? "",
            sdpMLineIndex: Int(candidate.sdpMLineIndex),
            isSrflx: isSrflxCandidateSdp(candidate.sdp)
        ))
    }
    func peerConnection(_ p: RTCPeerConnection, didFailToGatherIceCandidate event: RTCIceCandidateErrorEvent) {
        listener.onIceCandidateError(code: Int(event.errorCode), address: event.address)
    }
    func peerConnection(_ p: RTCPeerConnection, didRemove candidates: [RTCIceCandidate]) {}
    func peerConnection(_ p: RTCPeerConnection, didOpen dataChannel: RTCDataChannel) { dataChannel.close(); listener.onUnexpectedDataChannel() }
    func peerConnection(_ p: RTCPeerConnection, didChange newState: RTCPeerConnectionState) {
        switch newState {
        case .new: listener.onConnectionStateChange(.new)
        case .connecting: listener.onConnectionStateChange(.connecting)
        case .connected: listener.onConnectionStateChange(.connected)
        case .disconnected: listener.onConnectionStateChange(.disconnected)
        case .failed: listener.onConnectionStateChange(.failed)
        case .closed: listener.onConnectionStateChange(.closed)
        @unknown default: break
        }
    }
}

private final class ChannelObserver: NSObject, RTCDataChannelDelegate, @unchecked Sendable {
    let listener: any RtcDataChannelListener
    init(listener: any RtcDataChannelListener) { self.listener = listener }
    func dataChannelDidChangeState(_ dataChannel: RTCDataChannel) { listener.onStateChange() }
    func dataChannel(_ dataChannel: RTCDataChannel, didReceiveMessageWith buffer: RTCDataBuffer) { listener.onMessage(buffer.data) }
    func dataChannel(_ dataChannel: RTCDataChannel, didChangeBufferedAmount amount: UInt64) { listener.onBufferedAmountChange() }
}

private final class Channel: RtcDataChannel, @unchecked Sendable {
    let channel: RTCDataChannel, observer: ChannelObserver
    init(channel: RTCDataChannel, observer: ChannelObserver) { self.channel = channel; self.observer = observer }
    var state: RtcChannelState {
        switch channel.readyState {
        case .connecting: .connecting
        case .open: .open
        case .closing: .closing
        case .closed: .closed
        @unknown default: .closed
        }
    }
    var bufferedAmount: Int { Int(min(channel.bufferedAmount, UInt64(Int.max))) }
    func send(_ data: Data) -> Bool { channel.sendData(RTCDataBuffer(data: data, isBinary: true)) }
    func close() { channel.close() }
}

private final class PeerConnection: RtcPeerConnection, @unchecked Sendable {
    static let defaultStatsTimeoutMs: UInt64 = 3_000

    let pc: RTCPeerConnection, observer: PeerObserver
    private let lock = NSLock()
    private let pending = PendingContinuationRegistry()
    private let statsTimeoutMs: UInt64
    private var channels: [Channel] = []
    private var closed = false
    init(pc: RTCPeerConnection, observer: PeerObserver, statsTimeoutMs: UInt64 = PeerConnection.defaultStatsTimeoutMs) {
        self.pc = pc
        self.observer = observer
        self.statsTimeoutMs = statsTimeoutMs
    }
    var maxMessageSize: Int? { nil }

    func createDataChannel(id: Int, ordered: Bool, maxRetransmits: Int?, listener: any RtcDataChannelListener) throws -> any RtcDataChannel {
        if lock.withLock({ closed }) { throw SdkFailure.closed }
        let config = RTCDataChannelConfiguration()
        config.isNegotiated = true; config.channelId = Int32(id); config.isOrdered = ordered
        if let maxRetransmits { config.maxRetransmits = Int32(maxRetransmits) }
        guard let dc = pc.dataChannel(forLabel: "remote-agent", configuration: config) else { throw SdkFailure.channel }
        let observer = ChannelObserver(listener: listener)
        dc.delegate = observer
        let channel = Channel(channel: dc, observer: observer)
        let added = lock.withLock { () -> Bool in
            guard !closed else { return false }
            channels.append(channel)
            return true
        }
        guard added else {
            dc.delegate = nil
            dc.close()
            throw SdkFailure.closed
        }
        return channel
    }
    private func description(answer: Bool, restart: Bool) async throws -> String {
        let constraints = RTCMediaConstraints(mandatoryConstraints: restart ? ["IceRestart": "true"] : nil, optionalConstraints: nil)
        return try await pending.awaitThrowing { resolve in
            let done: @Sendable (RTCSessionDescription?, Error?) -> Void = { s, e in
                if let e {
                    resolve(.failure(e))
                } else if let s {
                    resolve(.success(s.sdp))
                } else {
                    resolve(.failure(SdkFailure.description))
                }
            }
            if answer { pc.answer(for: constraints, completionHandler: done) } else { pc.offer(for: constraints, completionHandler: done) }
        }
    }
    func createOffer(iceRestart: Bool) async throws -> String { try await description(answer: false, restart: iceRestart) }
    func createAnswer() async throws -> String { try await description(answer: true, restart: false) }
    func setLocalDescription(offer: Bool, sdp: String) async throws {
        try await pending.awaitThrowing { (resolve: @escaping @Sendable (Result<Void, Error>) -> Void) in
            pc.setLocalDescription(RTCSessionDescription(type: offer ? .offer : .answer, sdp: sdp)) { e in
                if let e { resolve(.failure(e)) } else { resolve(.success(())) }
            }
        }
    }
    func setRemoteDescription(offer: Bool, sdp: String) async throws {
        try await pending.awaitThrowing { (resolve: @escaping @Sendable (Result<Void, Error>) -> Void) in
            pc.setRemoteDescription(RTCSessionDescription(type: offer ? .offer : .answer, sdp: sdp)) { e in
                if let e { resolve(.failure(e)) } else { resolve(.success(())) }
            }
        }
    }
    func addIceCandidate(_ candidate: String, sdpMid: String, sdpMLineIndex: Int, usernameFragment: String) async throws {
        let normalized = normalizeCandidateSdp(candidate, usernameFragment: usernameFragment)
        try await pending.awaitThrowing { (resolve: @escaping @Sendable (Result<Void, Error>) -> Void) in
            pc.add(RTCIceCandidate(sdp: normalized, sdpMLineIndex: Int32(sdpMLineIndex), sdpMid: sdpMid)) { e in
                if let e { resolve(.failure(e)) } else { resolve(.success(())) }
            }
        }
    }
    func readStats() async -> PBCoreDirectStatsReport {
        if pending.isClosed {
            return PBCoreDirectStatsReport()
        }
        let iceState = iceConnString(pc.iceConnectionState)
        let timeoutFallback: @Sendable () -> PBCoreDirectStatsReport = {
            PBCoreDirectStatsReport.with { $0.iceState = iceState }
        }
        return await pending.awaitWithTimeout(
            timeoutMs: statsTimeoutMs,
            fallback: timeoutFallback,
            onClose: { PBCoreDirectStatsReport() }
        ) { resolve in
            pc.statistics { report in
                var dtlsState = ""
                var dcState = ""
                var locals: [String: (PBCoreDirectCandType, PBCoreDirectCandFamily)] = [:]
                var remotes: [String: (PBCoreDirectCandType, PBCoreDirectCandFamily)] = [:]
                var rawPairs: [RTCStatistics] = []
                for s in report.statistics.values {
                    let m = s.values
                    switch s.type {
                    case "local-candidate", "remote-candidate":
                        let address = m["address"] ?? m["ip"]
                        let info = (statsCandType(m["candidateType"]), statsCandFamily(address))
                        if s.type == "local-candidate" { locals[s.id] = info } else { remotes[s.id] = info }
                    case "candidate-pair":
                        rawPairs.append(s)
                    case "transport":
                        if let st = m["dtlsState"] as? String, !st.isEmpty { dtlsState = st }
                    case "data-channel":
                        let dcId = (m["dataChannelIdentifier"] as? NSNumber)?.intValue
                        if let st = m["state"] as? String, !st.isEmpty, dcId == nil || dcId == 0 {
                            dcState = st
                        }
                    default:
                        break
                    }
                }
                var out = PBCoreDirectStatsReport()
                out.iceState = iceState
                out.dtlsState = dtlsState
                out.dcState = dcState
                out.pairs = rawPairs.map { p in
                    let m = p.values
                    let localInfo = (m["localCandidateId"] as? String).flatMap { locals[$0] } ?? (.unspecified, .unspecified)
                    let remoteInfo = (m["remoteCandidateId"] as? String).flatMap { remotes[$0] } ?? (.unspecified, .unspecified)
                    let rtt = (m["currentRoundTripTime"] as? NSNumber)?.doubleValue
                    var pair = PBCoreDirectStatsPair()
                    pair.localType = localInfo.0
                    pair.localFamily = localInfo.1
                    pair.remoteType = remoteInfo.0
                    pair.remoteFamily = remoteInfo.1
                    pair.nominated = (m["nominated"] as? NSNumber)?.boolValue ?? false
                    pair.state = (m["state"] as? String) ?? ""
                    pair.requestsSent = statsInt(m["requestsSent"])
                    pair.responsesReceived = statsInt(m["responsesReceived"])
                    if let rtt, rtt.isFinite {
                        pair.hasCurrentRtt_p = true
                        pair.currentRttSeconds = rtt
                    }
                    return pair
                }
                resolve(out)
            }
        }
    }
    func close() {
        let all = lock.withLock { () -> [Channel]? in
            if closed { return nil }
            closed = true
            let c = channels
            channels = []
            return c
        }
        guard let all else { return }
        pending.close()
        for c in all { c.channel.delegate = nil; c.channel.close() }
        pc.delegate = nil
        pc.close()
    }
}
