import Foundation
import RAProto

private func decodeStrictUTF8(_ bytes: Data) -> String? {
    String(data: bytes, encoding: .utf8)
}

/// Returns true when `raw` is a bounded `ServerFrame` carrying only direct-signaling
/// field 11 (`directed_peer_frame`) or field 12 (`peer_frame_result`), without re-encoding.
func isDirectSignalServerFrame(_ raw: Data) -> Bool {
    guard !raw.isEmpty, raw.count <= 65_540 else { return false }
    let tag = raw[raw.startIndex]
    guard tag == ((11 << 3) | 2) || tag == ((12 << 3) | 2) else { return false }
    var length = 0
    var shift = 0
    let limit = min(raw.count, 5)
    for at in 1..<limit {
        let v = Int(raw[raw.startIndex + at])
        length |= (v & 0x7f) << shift
        if (v & 0x80) == 0 {
            if at > 1 && v == 0 { return false }
            return length <= 65_536 && length == raw.count - at - 1
        }
        shift += 7
    }
    return false
}

/// Thin platform I/O executor for Core's direct-path coordinator: owns WebRTC PCs
/// and raw byte send/receive without parsing v1.PeerFrame or v1.Envelope payloads.
final class DirectExecutor: @unchecked Sendable {
    private final class PcEntry: @unchecked Sendable {
        let machineId: String
        let use: Int
        var confirmed = false
        var closedByCore = false
        var channel: DirectChannel?

        init(machineId: String, use: Int) {
            self.machineId = machineId
            self.use = use
        }
    }

    private final class EmitLatch: @unchecked Sendable {
        private let cond = NSCondition()
        private var done = false

        func open() {
            cond.lock()
            guard !done else {
                cond.unlock()
                return
            }
            done = true
            cond.broadcast()
            cond.unlock()
        }

        func wait() {
            cond.lock()
            while !done {
                cond.wait()
            }
            cond.unlock()
        }
    }

    private final class ActiveSend: @unchecked Sendable {
        let pcId: UInt64
        let sendId: UInt64
        let entry: PcEntry
        var task: Task<Error?, Never>?
        var canceled = false
        var handedOff = false
        var settled = false
        var emitThread: pthread_t?
        let emitted = EmitLatch()

        init(pcId: UInt64, sendId: UInt64, entry: PcEntry) {
            self.pcId = pcId
            self.sendId = sendId
            self.entry = entry
        }
    }

    private let emit: @Sendable (PBCoreEvent) -> Void
    private let factory: (any RtcFactory)?
    private let monotonic: @Sendable () -> Double
    private let closeDispatch: @Sendable (@escaping @Sendable () -> Void) -> Void

    let budget = DirectBudget()
    private let lock = NSLock()
    private var pcs: [UInt64: PcEntry] = [:]
    private var activeSends: [UInt64: ActiveSend] = [:]
    private var leg: (any FrameStream)?
    private var closed = false
    #if DEBUG
    private var onBeforeAwaitSendEmit: (@Sendable (UInt64) -> Void)?
    func setOnBeforeAwaitSendEmitForTesting(_ hook: (@Sendable (UInt64) -> Void)?) {
        lock.withLock { onBeforeAwaitSendEmit = hook }
    }
    #endif

    init(
        emit: @escaping @Sendable (PBCoreEvent) -> Void,
        factory: (any RtcFactory)? = nil,
        monotonic: @escaping @Sendable () -> Double = { Double(DispatchTime.now().uptimeNanoseconds) / 1e6 },
        closeDispatch: @escaping @Sendable (@escaping @Sendable () -> Void) -> Void = { block in
            DispatchQueue.global(qos: .default).async(execute: block)
        }
    ) {
        self.emit = emit
        self.factory = factory
        self.monotonic = monotonic
        self.closeDispatch = closeDispatch
    }

    private func emitEvent(_ build: (inout PBCoreEvent) -> Void) {
        if lock.withLock({ closed }) { return }
        var ev = PBCoreEvent()
        build(&ev)
        emit(ev)
    }

    func attachLeg(_ stream: any FrameStream) {
        lock.withLock { leg = stream }
    }

    func detachLeg(_ stream: any FrameStream) {
        lock.withLock {
            if leg === stream { leg = nil }
        }
    }

    func detachAll() {
        lock.withLock { leg = nil }
    }

    @discardableResult
    func signalSend(_ eff: PBCoreDirectSignalSendEffect) -> Bool {
        let stream: (any FrameStream)? = lock.withLock { closed ? nil : leg }
        guard let stream, !eff.rawPeerFrame.isEmpty else { return false }
        stream.send(eff.rawPeerFrame)
        return true
    }

    func pcCreate(_ eff: PBCoreDirectPcCreateEffect) {
        guard let rtc = factory, !lock.withLock({ closed }) else {
            emitEvent {
                $0.transport.directPcCreated = .with { $0.pcID = eff.pcID; $0.ok = false }
            }
            return
        }
        let prev: PcEntry? = lock.withLock {
            let p = pcs.removeValue(forKey: eff.pcID)
            p?.closedByCore = true
            return p
        }
        if let prev {
            failActiveSends(for: prev, error: "pc_replaced")
            prev.channel?.close("pc_replaced")
        }
        let entry = PcEntry(machineId: eff.machineID, use: Int(eff.use))
        // Register before constructing DirectChannel so synchronous SDK callbacks never miss the entry.
        lock.withLock { pcs[eff.pcID] = entry }
        do {
            let pcID = eff.pcID
            let ch = try DirectChannel(DirectChannelOptions(
                peer: eff.machineID,
                roundId: eff.roundID,
                use: Int(eff.use),
                generation: eff.generation,
                budget: budget,
                valid: { [weak self, weak entry] in
                    guard let self, let entry else { return false }
                    return self.lock.withLock { !self.closed && self.pcs[pcID] === entry }
                },
                stun: eff.stunServers,
                factory: rtc,
                candidate: { [weak self, weak entry] cand in
                    guard let self, let entry, self.lock.withLock({ !self.closed && self.pcs[pcID] === entry }) else { return }
                    self.emitEvent {
                        $0.transport.directPcLocalCandidate = .with {
                            $0.pcID = pcID
                            if let cand {
                                $0.candidate = cand.candidate
                            } else {
                                $0.endOfCandidates = true
                            }
                        }
                    }
                },
                state: { [weak self, weak entry] kind, value in
                    guard let self, let entry, self.lock.withLock({ !self.closed && self.pcs[pcID] === entry }) else { return }
                    self.emitEvent {
                        $0.transport.directPcState = .with {
                            $0.pcID = pcID
                            $0.kind = kind
                            $0.value = value
                        }
                    }
                },
                dcState: { [weak self, weak entry] open in
                    guard let self, let entry, self.lock.withLock({ !self.closed && self.pcs[pcID] === entry }) else { return }
                    self.emitEvent {
                        $0.transport.directDcState = .with {
                            $0.pcID = pcID
                            $0.open = open
                        }
                    }
                },
                stunError: { [weak self, weak entry] code, address in
                    guard let self, let entry, self.lock.withLock({ !self.closed && self.pcs[pcID] === entry }) else { return }
                    self.emitEvent {
                        $0.transport.directPcStunError = .with {
                            $0.pcID = pcID
                            $0.code = Int32(code)
                            $0.address = address
                        }
                    }
                },
                frame: { [weak self, weak entry] raw in
                    guard let entry else { return }
                    self?.handleDcFrame(pcId: pcID, entry: entry, raw: raw)
                },
                closed: { [weak self, weak entry] reason in
                    guard let self, let entry else { return }
                    let closedByCore = self.lock.withLock { () -> Bool in
                        if self.pcs[pcID] === entry { self.pcs.removeValue(forKey: pcID) }
                        return entry.closedByCore
                    }
                    let effectiveReason = reason.isEmpty ? "pc_closed" : reason
                    // Flush active writes with exact handedOff state BEFORE emitting DirectPcClosedEvent.
                    self.failActiveSends(for: entry, error: effectiveReason, awaitEmitted: !closedByCore)
                    if !closedByCore {
                        self.emitEvent {
                            $0.transport.directPcClosed = .with {
                                $0.pcID = pcID
                                $0.reason = effectiveReason
                            }
                        }
                    }
                },
                probeReply: { [weak self, weak entry] raw in
                    guard let self, let entry, self.lock.withLock({ !self.closed && self.pcs[pcID] === entry }) else { return }
                    self.emitEvent {
                        $0.transport.directPcProbeReceived = .with {
                            $0.pcID = pcID
                            $0.raw = raw
                        }
                    }
                },
                monotonic: monotonic,
                closeDispatch: closeDispatch
            ))
            let stillActive = lock.withLock { () -> Bool in
                guard !closed, pcs[eff.pcID] === entry else { return false }
                entry.channel = ch
                return true
            }
            guard stillActive else {
                entry.closedByCore = true
                ch.close()
                emitEvent { $0.transport.directPcCreated = .with { $0.pcID = eff.pcID; $0.ok = false } }
                return
            }
            emitEvent {
                $0.transport.directPcCreated = .with { $0.pcID = eff.pcID; $0.ok = true }
            }
        } catch {
            lock.withLock {
                if pcs[eff.pcID] === entry { pcs.removeValue(forKey: eff.pcID) }
            }
            emitEvent {
                $0.transport.directPcCreated = .with { $0.pcID = eff.pcID; $0.ok = false }
            }
        }
    }

    func pcDescribe(_ eff: PBCoreDirectPcDescribeEffect) async {
        let ch = lock.withLock { pcs[eff.pcID]?.channel }
        guard let ch else {
            emitEvent {
                $0.transport.directPcDescription = .with { $0.pcID = eff.pcID; $0.ok = false }
            }
            return
        }
        do {
            let sdp = try await ch.description(offer: eff.offer, restart: eff.iceRestart)
            emitEvent {
                $0.transport.directPcDescription = .with {
                    $0.pcID = eff.pcID
                    $0.sdp = sdp
                    $0.ok = true
                }
            }
        } catch is CancellationError {
        } catch {
            emitEvent {
                $0.transport.directPcDescription = .with { $0.pcID = eff.pcID; $0.ok = false }
            }
        }
    }

    func pcSetRemote(_ eff: PBCoreDirectPcSetRemoteEffect) async {
        let ch = lock.withLock { pcs[eff.pcID]?.channel }
        guard let ch else {
            emitEvent {
                $0.transport.directPcRemoteSet = .with { $0.pcID = eff.pcID; $0.ok = false; $0.error = "closed" }
            }
            return
        }
        do {
            try await ch.remote(eff.sdp, offer: eff.offer)
            emitEvent {
                $0.transport.directPcRemoteSet = .with { $0.pcID = eff.pcID; $0.ok = true }
            }
        } catch is CancellationError {
        } catch {
            emitEvent {
                $0.transport.directPcRemoteSet = .with {
                    $0.pcID = eff.pcID
                    $0.ok = false
                    $0.error = String(describing: type(of: error))
                }
            }
        }
    }

    func pcAddCandidates(_ eff: PBCoreDirectPcAddCandidatesEffect) async {
        let ch = lock.withLock { pcs[eff.pcID]?.channel }
        guard let ch else {
            emitEvent {
                $0.transport.directPcCandidatesAdded = .with { $0.pcID = eff.pcID; $0.ok = false; $0.error = "closed" }
            }
            return
        }
        do {
            for c in eff.candidates {
                guard let line = decodeStrictUTF8(c.line),
                      let ufrag = c.ufrag.isEmpty ? "" : decodeStrictUTF8(c.ufrag),
                      let mid = c.mid.isEmpty ? "" : decodeStrictUTF8(c.mid) else {
                    throw PathChanged()
                }
                try await ch.addCandidateLine(line, mid: mid, mlineIndex: Int(c.mlineIndex), ufrag: ufrag)
            }
            emitEvent {
                $0.transport.directPcCandidatesAdded = .with { $0.pcID = eff.pcID; $0.ok = true }
            }
        } catch is CancellationError {
        } catch {
            emitEvent {
                $0.transport.directPcCandidatesAdded = .with {
                    $0.pcID = eff.pcID
                    $0.ok = false
                    $0.error = String(describing: type(of: error))
                }
            }
        }
    }

    func pcConfirm(_ eff: PBCoreDirectPcConfirmEffect) {
        let ch: DirectChannel? = lock.withLock {
            guard let entry = pcs[eff.pcID],
                  entry.machineId == eff.machineID,
                  entry.use == Int(eff.use) else { return nil }
            entry.confirmed = true
            return entry.channel
        }
        ch?.confirm()
    }

    func pcClose(_ eff: PBCoreDirectPcCloseEffect) {
        let entry: PcEntry? = lock.withLock {
            let removed = pcs.removeValue(forKey: eff.pcID)
            removed?.closedByCore = true
            return removed
        }
        if let entry {
            let reason = eff.reason.isEmpty ? "pc_closed" : eff.reason
            failActiveSends(for: entry, error: reason)
            entry.channel?.close(reason)
        }
    }

    func pcSendProbe(_ eff: PBCoreDirectPcSendProbeEffect) {
        let ch = lock.withLock { pcs[eff.pcID]?.channel }
        _ = ch?.sendProbe(eff.raw)
    }

    func dcReadStats(_ eff: PBCoreDirectDcReadStatsEffect) async {
        let (entry, ch) = lock.withLock { () -> (PcEntry?, DirectChannel?) in
            guard !closed, let e = pcs[eff.pcID] else { return (nil, nil) }
            return (e, e.channel)
        }
        guard let entry, let ch else {
            emitEvent {
                $0.transport.directDcStats = .with {
                    $0.pcID = eff.pcID
                    $0.failed = true
                }
            }
            return
        }
        let report = await ch.readStats()
        let stillActive = lock.withLock { !closed && pcs[eff.pcID] === entry }
        if stillActive {
            emitEvent {
                $0.transport.directDcStats = .with {
                    $0.pcID = eff.pcID
                    if let report {
                        $0.report = report
                    } else {
                        $0.failed = true
                    }
                }
            }
        }
    }

    func dcSendMessage(_ eff: PBCoreDirectDcSendMessageEffect) {
        let target = lock.withLock { () -> (PcEntry, DirectChannel)? in
            guard !closed, let entry = pcs[eff.pcID], entry.confirmed, let ch = entry.channel else {
                return nil
            }
            return (entry, ch)
        }
        guard let (entry, ch) = target, ch.ready else {
            if eff.sendID > 0 {
                emitEvent {
                    $0.transport.directDcSendResult = .with {
                        $0.pcID = eff.pcID
                        $0.sendID = eff.sendID
                        $0.ok = false
                        $0.handedOff = false
                        $0.error = "not_ready"
                    }
                }
            }
            return
        }
        if eff.sendID == 0 {
            _ = ch.enqueueWrite(eff.payload)
            return
        }
        let send = ActiveSend(pcId: eff.pcID, sendId: eff.sendID, entry: entry)
        let registered = lock.withLock { () -> Bool in
            guard !closed, pcs[eff.pcID] === entry else { return false }
            activeSends[eff.sendID] = send
            return true
        }
        guard registered else {
            emitEvent {
                $0.transport.directDcSendResult = .with {
                    $0.pcID = eff.pcID
                    $0.sendID = eff.sendID
                    $0.ok = false
                    $0.handedOff = false
                    $0.error = "not_ready"
                }
            }
            return
        }
        guard let job = ch.enqueueWrite(
            eff.payload,
            handoff: { [weak self] in
                guard let self else { throw CancellationError() }
                let allowed = self.lock.withLock { () -> Bool in
                    if self.closed || send.canceled || send.settled {
                        return false
                    }
                    send.handedOff = true
                    return true
                }
                if !allowed {
                    throw CancellationError()
                }
            },
            onComplete: { [weak self] err in
                guard let self else { return }
                if err == nil {
                    self.settleSend(send, ok: true, error: "")
                } else {
                    let wasCanceled = self.lock.withLock { send.canceled }
                    self.settleSend(send, ok: false, error: wasCanceled ? "canceled" : "write_failed")
                }
            }
        ) else {
            settleSend(send, ok: false, error: "write_failed")
            return
        }
        let cancelNow = lock.withLock { () -> Bool in
            if send.canceled {
                return true
            }
            if !send.settled {
                send.task = job
            }
            return false
        }
        if cancelNow {
            job.cancel()
            ch.wakeWriters()
        }
    }

    func dcCancelSend(_ eff: PBCoreDirectDcCancelSendEffect) {
        let currentThread = pthread_self()
        let action = lock.withLock { () -> (send: ActiveSend, task: Task<Error?, Never>?, channel: DirectChannel?, emitNow: Bool)? in
            guard let send = activeSends[eff.sendID], send.pcId == eff.pcID else { return nil }
            send.canceled = true
            let task = send.task
            let ch = send.entry.channel
            if !send.handedOff && !send.settled {
                send.settled = true
                send.task = nil
                send.emitThread = currentThread
                return (send, task, ch, true)
            }
            return (send, task, ch, false)
        }
        guard let action else { return }
        action.task?.cancel()
        action.channel?.wakeWriters()
        if action.emitNow {
            defer {
                lock.withLock {
                    action.send.emitThread = nil
                    if activeSends[action.send.sendId] === action.send {
                        activeSends.removeValue(forKey: action.send.sendId)
                    }
                }
                action.send.emitted.open()
            }
            emitEvent {
                $0.transport.directDcSendResult = .with {
                    $0.pcID = eff.pcID
                    $0.sendID = eff.sendID
                    $0.ok = false
                    $0.handedOff = false
                    $0.error = "canceled"
                }
            }
        }
    }

    private func settleSend(_ send: ActiveSend, ok: Bool, error: String) {
        let currentThread = pthread_self()
        let result = lock.withLock { () -> (handedOff: Bool, claimed: Bool, shouldEmit: Bool) in
            guard !send.settled else { return (false, false, false) }
            send.settled = true
            send.task = nil
            if send.sendId > 0 {
                send.emitThread = currentThread
                return (send.handedOff, true, true)
            }
            if activeSends[send.sendId] === send {
                activeSends.removeValue(forKey: send.sendId)
            }
            return (send.handedOff, true, false)
        }
        guard result.shouldEmit else {
            if result.claimed { send.emitted.open() }
            return
        }
        defer {
            lock.withLock {
                send.emitThread = nil
                if activeSends[send.sendId] === send {
                    activeSends.removeValue(forKey: send.sendId)
                }
            }
            send.emitted.open()
        }
        emitEvent {
            $0.transport.directDcSendResult = .with {
                $0.pcID = send.pcId
                $0.sendID = send.sendId
                $0.ok = ok
                $0.handedOff = result.handedOff
                $0.error = error
            }
        }
    }

    private func failActiveSends(for entry: PcEntry, error: String, awaitEmitted: Bool = false) {
        let currentThread = pthread_self()
        let (pending, inFlight) = lock.withLock { () -> ([(send: ActiveSend, handedOff: Bool, task: Task<Error?, Never>?)], [ActiveSend]) in
            var matched: [(send: ActiveSend, handedOff: Bool, task: Task<Error?, Never>?)] = []
            var emitting: [ActiveSend] = []
            for (_, send) in activeSends where send.entry === entry {
                send.canceled = true
                if !send.settled {
                    send.settled = true
                    let task = send.task
                    send.task = nil
                    send.emitThread = currentThread
                    matched.append((send, send.handedOff, task))
                } else if awaitEmitted {
                    if let owner = send.emitThread, pthread_equal(owner, currentThread) != 0 {
                        // Already emitting on this thread (re-entrant close); avoid self-deadlock.
                    } else {
                        emitting.append(send)
                    }
                }
            }
            matched.sort { $0.send.sendId < $1.send.sendId }
            return (matched, emitting)
        }
        if !pending.isEmpty {
            for item in pending {
                item.task?.cancel()
            }
            entry.channel?.wakeWriters()
            for item in pending {
                defer {
                    lock.withLock {
                        item.send.emitThread = nil
                        if activeSends[item.send.sendId] === item.send {
                            activeSends.removeValue(forKey: item.send.sendId)
                        }
                    }
                    item.send.emitted.open()
                }
                if item.send.sendId > 0 {
                    emitEvent {
                        $0.transport.directDcSendResult = .with {
                            $0.pcID = item.send.pcId
                            $0.sendID = item.send.sendId
                            $0.ok = false
                            $0.handedOff = item.handedOff
                            $0.error = error
                        }
                    }
                }
            }
        }
        for send in inFlight {
            #if DEBUG
            let hook = lock.withLock { onBeforeAwaitSendEmit }
            hook?(send.sendId)
            #endif
            send.emitted.wait()
        }
    }

    private func handleDcFrame(pcId: UInt64, entry: PcEntry, raw: Data) {
        let active = lock.withLock { !closed && pcs[pcId] === entry }
        guard active else { return }
        emitEvent {
            $0.transport.directDcMessageReceived = .with {
                $0.pcID = pcId
                $0.rawEnvelope = raw
            }
        }
    }

    func close() {
        let (channels, tasks, claimedSends) = lock.withLock { () -> ([PcEntry], [Task<Error?, Never>], [ActiveSend]) in
            if closed { return ([], [], []) }
            closed = true
            leg = nil
            let c = Array(pcs.values)
            pcs.removeAll()
            for entry in c {
                entry.closedByCore = true
            }
            var ts: [Task<Error?, Never>] = []
            var claimed: [ActiveSend] = []
            for send in activeSends.values {
                send.canceled = true
                if !send.settled {
                    send.settled = true
                    claimed.append(send)
                }
                if let task = send.task {
                    ts.append(task)
                    send.task = nil
                }
            }
            activeSends.removeAll()
            return (c, ts, claimed)
        }
        for send in claimedSends { send.emitted.open() }
        for task in tasks { task.cancel() }
        for entry in channels {
            entry.channel?.wakeWriters()
            entry.channel?.close("executor_closed")
        }
    }
}
