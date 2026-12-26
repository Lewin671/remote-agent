import Foundation
import RAProto

private let frameBytes = 16 << 10
private let payloadBytes = frameBytes - 128

/// Wakes writers waiting for the DataChannel buffer to drain without losing signals.
final class AsyncSignal: @unchecked Sendable {
    private let lock = NSLock()
    private var waiters: [UUID: CheckedContinuation<Void, Never>] = [:]
    private var pending = false

    func signal() {
        lock.lock()
        let all = Array(waiters.values)
        waiters.removeAll()
        pending = all.isEmpty
        lock.unlock()
        for waiter in all { waiter.resume() }
    }

    func wait(ms: UInt64) async {
        let id = UUID()
        await withCheckedContinuation { (c: CheckedContinuation<Void, Never>) in
            lock.lock()
            if pending { pending = false; lock.unlock(); c.resume(); return }
            waiters[id] = c
            lock.unlock()
            Task { [weak self] in
                try? await Task.sleep(nanoseconds: ms * 1_000_000)
                self?.expire(id)
            }
        }
    }

    private func expire(_ id: UUID) {
        lock.lock(); let c = waiters.removeValue(forKey: id); lock.unlock(); c?.resume()
    }
}

/// Shared by both PC uses and replacement connections; hints never reset it.
final class DirectBudget: @unchecked Sendable {
    static let maxPeerBytes = 2 << 20
    static let maxPeerFrames = 128

    private struct Usage { var owner: String; var uses = Set<Int>(); var bytes = [0, 0]; var frames = [0, 0] }
    private let lock = NSLock()
    private var peers: [String: Usage] = [:]
    private var total = [0, 0]
    let maxPeers: Int

    init(maxPeers: Int = 4) { self.maxPeers = maxPeers }

    func acquire(_ peer: String, _ owner: String, _ use: Int) -> Bool {
        lock.lock(); defer { lock.unlock() }
        var current = peers[peer]
        if current == nil {
            if peers.count >= maxPeers { return false }
            current = Usage(owner: owner)
        }
        guard current!.owner == owner, !current!.uses.contains(use), current!.uses.count < 2 else { return false }
        current!.uses.insert(use); peers[peer] = current
        return true
    }

    func release(_ peer: String, _ use: Int) {
        lock.lock(); defer { lock.unlock() }
        if var current = peers[peer] {
            current.uses.remove(use); peers[peer] = current; prune(peer)
        }
    }

    func reserve(_ peer: String, _ owner: String, _ use: Int, _ direction: Int, _ bytes: Int, _ frames: Int) -> Bool {
        lock.lock(); defer { lock.unlock() }
        guard var current = peers[peer], current.owner == owner, current.uses.contains(use) else { return false }
        guard bytes >= 0, frames >= 0,
              current.bytes[direction] + bytes <= Self.maxPeerBytes,
              current.frames[direction] + frames <= Self.maxPeerFrames,
              total[direction] + bytes <= 16 << 20 else { return false }
        current.bytes[direction] += bytes; current.frames[direction] += frames; total[direction] += bytes
        peers[peer] = current
        return true
    }

    func free(_ peer: String, _ direction: Int, _ bytes: Int, _ frames: Int) {
        lock.lock(); defer { lock.unlock() }
        if var current = peers[peer] {
            current.bytes[direction] -= bytes; current.frames[direction] -= frames; total[direction] -= bytes
            peers[peer] = current; prune(peer)
        }
    }

    private func prune(_ peer: String) {
        guard let current = peers[peer] else { return }
        if current.uses.isEmpty && current.bytes == [0, 0] && current.frames == [0, 0] {
            peers.removeValue(forKey: peer)
        }
    }

    var isEmpty: Bool { lock.lock(); defer { lock.unlock() }; return peers.isEmpty && total == [0, 0] }
}

private func cleanup(_ steps: (() -> Void)...) {
    for step in steps { step() }
}

private func decodeStrictFragment(_ raw: Data) throws -> PBFragment {
    let frame = try PBFragment(serializedBytes: raw)
    guard frame.unknownFields.data.isEmpty else { throw PathChanged() }
    return frame
}

struct DirectChannelOptions: Sendable {
    var peer: String
    var roundId: UInt64
    var use: Int
    var generation: UInt64
    var budget: DirectBudget
    var valid: @Sendable () -> Bool
    var stun: [String]
    var factory: any RtcFactory
    var candidate: @Sendable (RtcIceCandidate?) -> Void
    var state: @Sendable (PBCoreDirectStateKind, String) -> Void
    var dcState: (@Sendable (Bool) -> Void)? = nil
    var stunError: (@Sendable (Int, String) -> Void)? = nil
    var frame: @Sendable (Data) -> Void
    var closed: @Sendable (String) -> Void
    var probeReply: (@Sendable (Data) -> Void)? = nil
    var monotonic: @Sendable () -> Double = { Double(DispatchTime.now().uptimeNanoseconds) / 1e6 }
    var autoTick: Bool = true
    var autoConsume: Bool = true
    var maxInboundBytes: Int = DirectBudget.maxPeerBytes
    var maxInboundFrames: Int = DirectBudget.maxPeerFrames
    var closeDispatch: @Sendable (@escaping @Sendable () -> Void) -> Void = { block in
        DispatchQueue.global(qos: .default).async(execute: block)
    }
}

/// Framed WebRTC DataChannel pair (id 0 reliable data, id 1 unreliable probe); signaling, state machine,
/// and routing policy live in Go Core.
final class DirectChannel: @unchecked Sendable {
    private struct Partial {
        var count: Int, length: Int, hash: Data
        var parts: [Int: Data] = [:]
        var bytes = 0
        var until: Double
    }

    private let options: DirectChannelOptions
    private let owner: String
    private let lock = NSLock()
    private let wake = AsyncSignal()
    private let writes = SerialChain()
    private var initialized = false
    private var pendingInitEvents: [@Sendable () -> Void] = []
    private var confirmed = false, ended = false, reservationReleased = false
    private var connectionState: RtcPeerState = .new
    private var writers = 0
    private var inboundQueuedFrames = 0
    private var inboundQueuedBytes = 0
    private var partial: [String: Partial] = [:]
    private var waiting: [Data] = []
    private var pc: (any RtcPeerConnection)?
    private var data: (any RtcDataChannel)?
    private var probe: (any RtcDataChannel)?
    private let incoming: AsyncStream<Data>.Continuation
    private var pausedStream: AsyncStream<Data>?
    private var consumer: Task<Void, Never>?
    private var tick: Task<Void, Never>?

    init(_ options: DirectChannelOptions) throws {
        self.options = options
        self.owner = String(options.roundId)
        guard options.valid(), options.stun.count <= 2,
              options.stun.allSatisfy({ $0.hasPrefix("stun:") && (!$0.contains("?") || $0.hasSuffix("?transport=udp")) }),
              options.budget.acquire(options.peer, owner, options.use) else { throw PathChanged() }
        let (stream, continuation) = AsyncStream<Data>.makeStream(
            bufferingPolicy: .bufferingOldest(max(1, options.maxInboundFrames))
        )
        incoming = continuation
        var created: (any RtcPeerConnection)?
        let createdData: any RtcDataChannel
        let createdProbe: any RtcDataChannel
        do {
            let conn = try options.factory.create(stun: options.stun, listener: PeerEvents(owner: self))
            created = conn
            createdData = try conn.createDataChannel(id: 0, ordered: true, maxRetransmits: nil, listener: DataEvents(owner: self))
            createdProbe = try conn.createDataChannel(id: 1, ordered: false, maxRetransmits: 0, listener: ProbeEvents(owner: self))
        } catch {
            lock.withLock {
                ended = true
                pendingInitEvents.removeAll()
            }
            created?.close(); continuation.finish()
            options.budget.release(options.peer, options.use)
            throw PathChanged()
        }
        let deferred: [@Sendable () -> Void] = lock.withLock {
            pc = created
            data = createdData
            probe = createdProbe
            initialized = true
            let queued = pendingInitEvents
            pendingInitEvents.removeAll()
            return queued
        }
        if options.autoConsume {
            // Reassembly and SHA-256 verification stay off caller actors without utility-QoS starvation.
            consumer = Task.detached { [weak self] in
                for await raw in stream {
                    guard let self else { break }
                    self.decrementInboundQueue(bytes: raw.count)
                    guard self.valid() else { break }
                    do { try self.receive(raw) } catch { self.close("receive_error"); break }
                }
            }
        } else {
            lock.withLock { pausedStream = stream }
        }
        if options.autoTick {
            tick = Task.detached { [weak self] in
                while !Task.isCancelled {
                    try? await Task.sleep(nanoseconds: 100_000_000)
                    guard let self, !self.isEnded else { return }
                    self.tickOnce()
                }
            }
        }
        for event in deferred {
            event()
        }
    }

    private var isEnded: Bool { lock.withLock { ended } }
    private var peerConnection: (any RtcPeerConnection)? { lock.withLock { pc } }
    private var dataChannel: (any RtcDataChannel)? { lock.withLock { data } }
    private var probeChannel: (any RtcDataChannel)? { lock.withLock { probe } }
    private func valid() -> Bool { lock.withLock { initialized && !ended } && options.valid() }
    var ready: Bool {
        let (isReadyState, dc) = lock.withLock { () -> (Bool, (any RtcDataChannel)?) in
            let failedOrClosed = connectionState == .failed || connectionState == .closed
            return (initialized && !ended && confirmed && !failedOrClosed, data)
        }
        return isReadyState && options.valid() && dc?.state == .open
    }
    var isClosed: Bool { isEnded }

    private func runOrDefer(_ action: @escaping @Sendable () -> Void) {
        let shouldRunNow: Bool = lock.withLock {
            if ended { return false }
            if !initialized {
                pendingInitEvents.append(action)
                return false
            }
            return true
        }
        if shouldRunNow {
            action()
        }
    }

    private func decrementInboundQueue(bytes: Int) {
        lock.withLock {
            inboundQueuedFrames = max(0, inboundQueuedFrames - 1)
            inboundQueuedBytes = max(0, inboundQueuedBytes - bytes)
        }
    }

    // MARK: SDK events
    fileprivate func peerCandidate(_ candidate: RtcIceCandidate) {
        runOrDefer { [self] in
            if valid() { options.candidate(candidate) }
        }
    }
    fileprivate func peerGathered() {
        runOrDefer { [self] in
            if valid() { options.candidate(nil) }
        }
    }
    fileprivate func peerState(_ state: RtcPeerState) {
        runOrDefer { [self] in
            guard valid() else { return }
            lock.withLock { connectionState = state }
            let stateToken = switch state {
            case .new: "new"
            case .connecting: "connecting"
            case .connected: "connected"
            case .disconnected: "disconnected"
            case .failed: "failed"
            case .closed: "closed"
            }
            options.state(.conn, stateToken)
            if state == .closed { close("pc_closed") }
        }
    }
    fileprivate func unexpectedDataChannel() {
        runOrDefer { [self] in
            close("unexpected_dc")
        }
    }
    fileprivate func iceConnState(_ state: String) {
        runOrDefer { [self] in
            if valid() && !state.isEmpty { options.state(.ice, state) }
        }
    }
    fileprivate func iceGatherState(_ state: String) {
        runOrDefer { [self] in
            if valid() && !state.isEmpty { options.state(.gather, state) }
        }
    }
    fileprivate func iceCandidateError(code: Int, address: String) {
        runOrDefer { [self] in
            if valid() { options.stunError?(code, address) }
        }
    }
    fileprivate func dataChanged() {
        runOrDefer { [self] in
            guard valid(), let dc = dataChannel else { return }
            if dc.state == .open {
                wake.signal()
                options.dcState?(true)
            } else if dc.state == .closed {
                options.dcState?(false)
                close("dc0_closed")
            }
        }
    }
    fileprivate func dataDrained() {
        runOrDefer { [self] in
            if let dc = dataChannel, dc.bufferedAmount <= 32 << 10 { wake.signal() }
        }
    }
    fileprivate func dataMessage(_ raw: Data) {
        runOrDefer { [self] in
            guard valid() else { return }
            if raw.count > frameBytes { close("frame_oversize"); return }
            let overflow: Bool = lock.withLock {
                if ended { return false }
                if inboundQueuedFrames + 1 > options.maxInboundFrames
                    || inboundQueuedBytes + raw.count > options.maxInboundBytes {
                    return true
                }
                inboundQueuedFrames += 1
                inboundQueuedBytes += raw.count
                return false
            }
            if overflow {
                close("receive_backlog")
                return
            }
            switch incoming.yield(raw) {
            case .enqueued:
                break
            case .dropped:
                decrementInboundQueue(bytes: raw.count)
                close("receive_backlog")
            case .terminated:
                decrementInboundQueue(bytes: raw.count)
            @unknown default:
                break
            }
        }
    }
    fileprivate func probeChanged() {
        runOrDefer { [self] in
            if valid(), probeChannel?.state == .closed { close("dc1_closed") }
        }
    }
    fileprivate func probeMessage(_ raw: Data) {
        runOrDefer { [self] in
            guard ready, let probeDC = probeChannel, raw.count == 17 else { return }
            let bytes = [UInt8](raw)
            if bytes[0] == 0 {
                var reply = bytes; reply[0] = 1
                _ = probeDC.send(Data(reply))
            } else if bytes[0] == 1 {
                options.probeReply?(raw)
            }
        }
    }

    @discardableResult
    func sendProbe(_ raw: Data) -> Bool {
        guard ready, let probeDC = probeChannel, probeDC.state == .open, raw.count == 17 else { return false }
        if !probeDC.send(raw) {
            close("probe_send_failed")
            return false
        }
        return true
    }

    func tickOnce() {
        guard valid() else { close("core_close"); return }
        let (isConfirmed, dc, probeDC) = lock.withLock { (confirmed, data, probe) }
        if isConfirmed && (dc?.state == .closed || probeDC?.state == .closed) {
            close(dc?.state == .closed ? "dc0_closed" : "dc1_closed")
            return
        }
        let now = options.monotonic()
        var expired: [Partial] = []
        lock.lock()
        for (key, part) in partial where now >= part.until { expired.append(part); partial.removeValue(forKey: key) }
        lock.unlock()
        for part in expired { options.budget.free(options.peer, 1, part.bytes, part.parts.count) }
    }

    // MARK: negotiation
    func description(offer: Bool, restart: Bool = false) async throws -> Data {
        guard valid(), let pc = peerConnection else { throw PathChanged() }
        let sdp = offer ? try await pc.createOffer(iceRestart: restart) : try await pc.createAnswer()
        guard valid(), !sdp.isEmpty else { throw PathChanged() }
        try await pc.setLocalDescription(offer: offer, sdp: sdp)
        guard valid() else { throw PathChanged() }
        return Data(sdp.utf8)
    }

    func remote(_ raw: Data, offer: Bool) async throws {
        guard valid(), let pc = peerConnection, !raw.isEmpty, let text = String(data: raw, encoding: .utf8) else { throw PathChanged() }
        try await pc.setRemoteDescription(offer: offer, sdp: text)
        guard valid() else { throw PathChanged() }
    }

    func addCandidateLine(_ line: String, mid: String, mlineIndex: Int, ufrag: String) async throws {
        guard valid(), let pc = peerConnection else { throw PathChanged() }
        let normalizedMid = mid.isEmpty ? "0" : mid
        try await pc.addIceCandidate(line, sdpMid: normalizedMid, sdpMLineIndex: mlineIndex, usernameFragment: ufrag)
        guard valid() else { throw PathChanged() }
    }

    func confirm(_ beforeDeliver: () -> Void = {}) {
        lock.lock()
        guard initialized, !ended, options.valid() else { lock.unlock(); return }
        confirmed = true
        let queued = waiting
        waiting = []
        lock.unlock()
        beforeDeliver()
        for raw in queued { deliver(raw) }
    }

    func readStats() async -> PBCoreDirectStatsReport? {
        guard valid(), let pc = peerConnection else { return nil }
        return await pc.readStats()
    }

    func wakeWriters() {
        wake.signal()
    }

    // MARK: writing
    /// Synchronously reserves send budget and appends the write to the FIFO `writes` chain before
    /// returning so rapid non-async callers (e.g. terminal frames) always hit the wire in call order.
    @discardableResult
    func enqueueWrite(
        _ raw: Data,
        handoff: @escaping @Sendable () throws -> Void = {},
        onComplete: (@Sendable (Error?) -> Void)? = nil
    ) -> Task<Error?, Never>? {
        let count = (raw.count + payloadBytes - 1) / payloadBytes
        guard ready, !raw.isEmpty, raw.count <= 1 << 20,
              options.budget.reserve(options.peer, owner, options.use, 0, raw.count, count) else { return nil }
        lock.withLock { writers += 1 }
        return writes.run { [self] () -> Error? in
            defer { endWriter(raw.count, count) }
            let failure: Error?
            do { try await writeNow(raw, handoff); failure = nil } catch { failure = error }
            onComplete?(failure)
            return failure
        }
    }

    func write(_ raw: Data, handoff: @escaping @Sendable () throws -> Void) async throws {
        guard let job = enqueueWrite(raw, handoff: handoff) else { throw PathChanged() }
        let failure = await withTaskCancellationHandler { await job.value } onCancel: { [wake] in job.cancel(); wake.signal() }
        if let failure { throw failure }
        try Task.checkCancellation()
    }

    private func endWriter(_ bytes: Int, _ frames: Int) {
        options.budget.free(options.peer, 0, bytes, frames)
        lock.withLock { writers -= 1 }
        releaseReservation()
    }

    private func writeNow(_ raw: Data, _ handoff: () throws -> Void) async throws {
        try Task.checkCancellation()
        if isEnded { throw PathChanged() }
        guard let pc = peerConnection, let dc = dataChannel else { throw PathChanged() }
        let hash = sha256(raw)
        let id = randomBytes(16)
        let count = (raw.count + payloadBytes - 1) / payloadBytes
        for index in 0..<count {
            while valid() && (!ready || dc.bufferedAmount > 64 << 10) {
                try Task.checkCancellation()
                if isEnded { throw PathChanged() }
                await wake.wait(ms: 50)
            }
            try Task.checkCancellation()
            guard ready else { throw PathChanged() }
            var fragment = PBFragment()
            fragment.messageID = id
            fragment.index = UInt32(index)
            fragment.count = UInt32(count)
            fragment.ciphertextLength = UInt32(raw.count)
            fragment.ciphertextSha256 = hash
            fragment.pathGeneration = options.generation
            fragment.fragment = raw.subdata(in: (index * payloadBytes)..<min(raw.count, (index + 1) * payloadBytes))
            let frame = try fragment.serializedData()
            let maximum = pc.maxMessageSize ?? frameBytes
            guard frame.count <= frameBytes, maximum <= 0 || frame.count <= maximum else { throw PathChanged() }
            if index == 0 { try handoff() }
            if !dc.send(frame) { close("dc_send_failed"); throw PathChanged() }
        }
    }

    // MARK: receiving
    private func receive(_ raw: Data) throws {
        guard valid() else { return }
        let frame = try decodeStrictFragment(raw)
        guard frame.messageID.count == 16,
              frame.ciphertextSha256.count == 32,
              frame.pathGeneration == options.generation,
              frame.count > 0, frame.count <= 128,
              frame.index < frame.count,
              frame.ciphertextLength > 0, frame.ciphertextLength <= 1 << 20,
              !frame.fragment.isEmpty else { return }
        let key = frame.messageID.hex
        let piece = frame.fragment
        let hash = frame.ciphertextSha256
        var complete: Data?
        lock.lock()
        if ended { lock.unlock(); return }
        var part = partial[key] ?? Partial(count: Int(frame.count), length: Int(frame.ciphertextLength), hash: hash, until: options.monotonic() + 5000)
        if part.count != Int(frame.count) || part.length != Int(frame.ciphertextLength) || part.hash != hash { lock.unlock(); return }
        if let old = part.parts[Int(frame.index)] {
            lock.unlock()
            if old != piece { close("frame_conflict") }
            return
        }
        if part.bytes + piece.count > part.length || !options.budget.reserve(options.peer, owner, options.use, 1, piece.count, 1) {
            lock.unlock()
            return
        }
        part.parts[Int(frame.index)] = piece; part.bytes += piece.count; partial[key] = part
        if part.parts.count == part.count {
            partial.removeValue(forKey: key)
            if part.bytes != part.length {
                options.budget.free(options.peer, 1, part.bytes, part.parts.count)
            } else {
                var joined = Data(); joined.reserveCapacity(part.length)
                for index in 0..<part.count { joined.append(part.parts[index]!) }
                // Transfer the fragments' already-reserved bytes directly to the assembled message
                // and release only the extra (part.parts.count - 1) frame slots to avoid a 2x byte
                // spike or a 128+1 frame-count rejection during reassembly.
                if part.parts.count > 1 {
                    options.budget.free(options.peer, 1, 0, part.parts.count - 1)
                }
                complete = joined
            }
        }
        lock.unlock()
        guard let joined = complete else { return }
        guard sha256(joined) == hash, valid() else {
            options.budget.free(options.peer, 1, joined.count, 1)
            return
        }
        lock.lock()
        if ended {
            lock.unlock()
            options.budget.free(options.peer, 1, joined.count, 1)
            return
        }
        let now = confirmed
        if !now { waiting.append(joined) }
        lock.unlock()
        if now { deliver(joined) }
    }

    private func deliver(_ raw: Data) {
        options.budget.free(options.peer, 1, raw.count, 1)
        if valid() && lock.withLock({ confirmed }) { options.frame(raw) }
    }

    func close(_ reason: String = "core_close") {
        var parts: [Partial] = [], held: [Data] = []
        var peerConn: (any RtcPeerConnection)?
        var consumerTask: Task<Void, Never>?
        var tickTask: Task<Void, Never>?
        lock.lock()
        if ended { lock.unlock(); return }
        ended = true
        pendingInitEvents.removeAll()
        inboundQueuedFrames = 0
        inboundQueuedBytes = 0
        parts = Array(partial.values); partial = [:]
        held = waiting; waiting = []
        peerConn = pc
        pausedStream = nil
        consumerTask = consumer; consumer = nil
        tickTask = tick; tick = nil
        lock.unlock()
        for part in parts { options.budget.free(options.peer, 1, part.bytes, part.parts.count) }
        for raw in held { options.budget.free(options.peer, 1, raw.count, 1) }
        incoming.finish(); consumerTask?.cancel(); tickTask?.cancel()
        cleanup({ [options] in options.closed(reason) }, { [wake] in wake.signal() }, { [self] in releaseReservation() })
        // PeerConnection.close() can block inside libwebrtc locks; never stall callers or Swift's cooperative pool.
        let conn = peerConn
        options.closeDispatch { conn?.close() }
    }

    private func releaseReservation() {
        lock.lock()
        let release = ended && writers == 0 && !reservationReleased
        if release { reservationReleased = true }
        lock.unlock()
        if release { options.budget.release(options.peer, options.use) }
    }

    private struct PeerEvents: RtcPeerListener {
        weak var owner: DirectChannel?
        func onIceCandidate(_ c: RtcIceCandidate) { owner?.peerCandidate(c) }
        func onIceGatheringComplete() { owner?.peerGathered() }
        func onConnectionStateChange(_ s: RtcPeerState) { owner?.peerState(s) }
        func onUnexpectedDataChannel() { owner?.unexpectedDataChannel() }
        func onIceConnectionStateChange(_ state: String) { owner?.iceConnState(state) }
        func onIceGatheringStateChange(_ state: String) { owner?.iceGatherState(state) }
        func onIceCandidateError(code: Int, address: String) { owner?.iceCandidateError(code: code, address: address) }
    }
    private struct DataEvents: RtcDataChannelListener {
        weak var owner: DirectChannel?
        func onStateChange() { owner?.dataChanged() }
        func onBufferedAmountChange() { owner?.dataDrained() }
        func onMessage(_ d: Data) { owner?.dataMessage(d) }
    }
    private struct ProbeEvents: RtcDataChannelListener {
        weak var owner: DirectChannel?
        func onStateChange() { owner?.probeChanged() }
        func onBufferedAmountChange() {}
        func onMessage(_ d: Data) { owner?.probeMessage(d) }
    }
}
