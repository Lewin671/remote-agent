// A session's terminal (architecture §11, docs/transport.md §5):
// This shell is a stateless byte-pipe executor: it opens /v1/term sockets using
// Core's pre-built TermHello bytes, forwards raw inbound envelope bytes to Core
// (TerminalInboundBytesEvent), sends user input/resize/history actions to Core
// (TerminalInputAction), and delivers Core-decrypted output frames and lifecycle
// state transitions directly to the terminal UI.
import Foundation
import RAProto
import os

public enum TermConfirmKind: Equatable, Sendable {
    case input
    case restart
}

public protocol TermListener: Sendable {
    /// Called for each frame in order, one at a time.
    func onFrame(_ frame: PBTerminalDeliveredFrame)
    /// Called once, when the stream is over, unless this side closed it.
    func onClose(_ reason: String)
    /// Called when Core requires explicit user confirmation before rebuilding the stream.
    func onConfirmRebuild(_ kind: TermConfirmKind)
    /// Called after the user confirmed rebuild and Core closed the old stream.
    func onRebuildConfirmed()
    /// Called when both relay and direct legs drop on a Phase 3 stream and Core starts bounded recovery.
    func onRecovering()
    /// Called when bounded recovery succeeds and live delivery resumes.
    func onReconciled()
    /// Called when Core reports ordered plaintext terminal inputs guaranteed not to have been applied.
    func onUnsentInputDrafts(_ drafts: [Data])
}

public extension TermListener {
    func onConfirmRebuild(_ kind: TermConfirmKind) {}
    func onRebuildConfirmed() {}
    func onRecovering() {}
    func onReconciled() {}
    func onUnsentInputDrafts(_ drafts: [Data]) {}
}

private func terminalErrorCode(_ reason: PBTerminalStateReason) -> String {
    switch reason {
    case .closed: "closed"
    case .dropped: "dropped"
    case .socketError: "socket_error"
    case .timeout: "timeout"
    case .canceled: "canceled"
    case .notFound: "not_found"
    case .unavailable: "unavailable"
    case .unauthenticated: "unauthenticated"
    case .leaseExpired: "lease_expired"
    case .invalid: "invalid"
    case .conflict: "conflict"
    case .replayOverflow: "replay_overflow"
    case .outputBacklog: "output_backlog"
    case .inputBacklog: "input_backlog"
    case .inputFailStop: "input_fail_stop"
    case .instanceChanged: "instance_changed"
    case .rebuildConfirmed: "rebuild_confirmed"
    case .recovering: "recovering"
    case .reconciled: "reconciled"
    case .unspecified, .UNRECOGNIZED: "failed"
    }
}

/// Stateless lookup table mapping pending open op_ids and active logical terminal
/// stream IDs to their I/O callbacks.
final class ActiveTerminalRegistry: @unchecked Sendable {
    struct PendingOpen: Sendable {
        let onOpenSocket: @Sendable (PBTerminalOpenSocketEffect) -> Void
        let onStateChanged: @Sendable (PBTerminalStateChangedEffect) -> Void
    }

    struct Entry: Sendable {
        let onRelaySend: @Sendable (Data, Data) -> Void
        let onOpenSocket: @Sendable (PBTerminalOpenSocketEffect) -> Void
        let onCloseSocket: @Sendable (Data) -> Void
        let onDeliver: @Sendable (PBTerminalDeliverOutputEffect) -> Void
        let onStateChanged: @Sendable (PBTerminalStateChangedEffect) -> Void
    }

    private struct State {
        var pending: [UInt64: PendingOpen] = [:]
        var active: [String: Entry] = [:]
        var nextOpId: UInt64 = 1
    }

    private let state = OSAllocatedUnfairLock(initialState: State())

    var pendingCount: Int {
        state.withLock { $0.pending.count }
    }

    func allocateOpId() -> UInt64 {
        state.withLock { s in
            let id = s.nextOpId
            s.nextOpId &+= 1
            return id
        }
    }

    func registerPending(_ opId: UInt64, _ pending: PendingOpen) {
        state.withLock { $0.pending[opId] = pending }
    }

    func unregisterPending(_ opId: UInt64) {
        state.withLock { _ = $0.pending.removeValue(forKey: opId) }
    }

    func register(_ streamId: String, _ entry: Entry) {
        state.withLock { $0.active[streamId] = entry }
    }

    func unregister(_ streamId: String) {
        state.withLock { _ = $0.active.removeValue(forKey: streamId) }
    }

    func handleOpenSocket(_ eff: PBTerminalOpenSocketEffect) {
        let pending = state.withLock { $0.pending[eff.opID] }
        if let pending {
            pending.onOpenSocket(eff)
            return
        }
        let active = state.withLock { $0.active[eff.streamID] }
        active?.onOpenSocket(eff)
    }

    func handleCloseSocket(_ eff: PBTerminalCloseSocketEffect) {
        let active = state.withLock { $0.active[eff.streamID] }
        active?.onCloseSocket(eff.legID)
    }

    func handleDeliverOutput(_ eff: PBTerminalDeliverOutputEffect) {
        let active = state.withLock { $0.active[eff.streamID] }
        active?.onDeliver(eff)
    }

    func handleStateChanged(_ eff: PBTerminalStateChangedEffect) {
        let target: (@Sendable (PBTerminalStateChangedEffect) -> Void)? = state.withLock { s in
            if !eff.streamID.isEmpty, let active = s.active[eff.streamID] {
                return active.onStateChanged
            }
            if eff.opID != 0, let pending = s.pending[eff.opID] {
                return pending.onStateChanged
            }
            return nil
        }
        target?(eff)
    }

    func handleRelaySend(_ eff: PBTerminalRelaySendEffect) {
        let active = state.withLock { $0.active[eff.streamID] }
        active?.onRelaySend(eff.legID, eff.sealedEnvelope)
    }
}

public final class TermConn: Sendable {
    private let sendInputAction: @Sendable (Data) -> Void
    private let sendResizeAction: @Sendable (Int32, Int32, Bool) -> Void
    private let sendHistoryAction: @Sendable (String, String) -> Void
    private let closeLocal: @Sendable () -> Void
    private let confirmRebuildAction: @Sendable () -> Void

    init(
        sendInput: @escaping @Sendable (Data) -> Void,
        sendResize: @escaping @Sendable (Int32, Int32, Bool) -> Void,
        sendHistory: @escaping @Sendable (String, String) -> Void,
        closeLocal: @escaping @Sendable () -> Void,
        confirmRebuild: @escaping @Sendable () -> Void = {}
    ) {
        self.sendInputAction = sendInput
        self.sendResizeAction = sendResize
        self.sendHistoryAction = sendHistory
        self.closeLocal = closeLocal
        self.confirmRebuildAction = confirmRebuild
    }

    public func sendInput(_ data: Data) {
        sendInputAction(data)
    }

    public func sendResize(cols: Int32, rows: Int32, fit: Bool) {
        sendResizeAction(cols, rows, fit)
    }

    public func sendHistory(requestId: String, cursor: String) {
        sendHistoryAction(requestId, cursor)
    }

    public func close() {
        closeLocal()
    }

    public func confirmRebuild() {
        confirmRebuildAction()
    }
}

/// Thread-safe inbound terminal backlog tracker enforcing Core-configured memory limits
/// before inbound frames cross into Go clientcore.
final class TerminalBacklog: Sendable {
    private struct State {
        var inFrames = 0
        var inBytes = 0
        var maxFrames = 512
        var maxBytes = 2 << 20
        var maxFrameBytes = 1 << 20
    }

    private let state = OSAllocatedUnfairLock(initialState: State())

    func configure(maxFrames: UInt32, maxBytes: UInt32, maxFrameBytes: UInt32) {
        state.withLock { s in
            if maxFrames > 0 { s.maxFrames = Int(maxFrames) }
            if maxBytes > 0 { s.maxBytes = Int(maxBytes) }
            if maxFrameBytes > 0 { s.maxFrameBytes = Int(maxFrameBytes) }
        }
    }

    func reserveInbound(bytes: Int) -> Bool {
        state.withLock { s in
            if bytes > s.maxFrameBytes
                || s.inFrames + 1 > s.maxFrames
                || s.inBytes + bytes > s.maxBytes
            {
                return false
            }
            s.inFrames += 1
            s.inBytes += bytes
            return true
        }
    }

    func releaseInbound(frames: UInt32, bytes: UInt32) {
        state.withLock { s in
            s.inFrames = max(0, s.inFrames - Int(frames))
            s.inBytes = max(0, s.inBytes - Int(bytes))
        }
    }
}

extension Remote {
    /// Joins a session's terminal stream using Core's unified byte-pipe
    /// (`TerminalOpenAction` / `TerminalOpenSocketEffect` / `TerminalInboundBytesEvent` /
    /// `TerminalInputAction` / `TerminalDeliverOutputEffect` / `TerminalStateChangedEffect`).
    public func openTerminal(
        _ sid: String,
        listener: any TermListener,
        terminalId: String = "",
        machineId: String = ""
    ) async throws -> TermConn {
        guard !self.closed, !isClosedFlag else {
            throw UserError(L10nMessage.errorsIosTerminalClosed())
        }
        let opId = activeTerminals.allocateOpId()
        let openedWaiter = ContinuationWaiter<Void>()
        let openedSettled = OSAllocatedUnfairLock(initialState: false)
        let closed = OSAllocatedUnfairLock(initialState: false)
        let streamIdBox = OSAllocatedUnfairLock<String>(initialState: "")
        let sockets = OSAllocatedUnfairLock<[Data: any FrameStream]>(initialState: [:])
        let backlog = TerminalBacklog()
        let inboundChain = SerialChain()
        let outboundChain = SerialChain()
        let terminals = activeTerminals

        let settleOpen: @Sendable (Result<Void, Error>) -> Void = { result in
            let first = openedSettled.withLock { s -> Bool in
                guard !s else { return false }
                s = true
                return true
            }
            if first { openedWaiter.resolve(result) }
        }

        let closeSocket: @Sendable (Data) -> Void = { legId in
            let toCancel: [any FrameStream] = sockets.withLock { map in
                if legId.isEmpty {
                    let all = Array(map.values)
                    map.removeAll()
                    return all
                }
                if let existing = map.removeValue(forKey: legId) {
                    return [existing]
                }
                return []
            }
            for ws in toCancel { ws.cancel() }
        }

        let stream = deviceLink.openStream(stop: { [weak self] _ in
            let first = closed.withLock { c -> Bool in
                guard !c else { return false }
                c = true
                return true
            }
            guard first else { return }
            terminals.unregisterPending(opId)
            let sidStr = streamIdBox.withLock { $0 }
            if !sidStr.isEmpty {
                terminals.unregister(sidStr)
            }
            closeSocket(Data())
            settleOpen(.failure(UserError(L10nMessage.errorsIosTerminalClosed())))
            Task { [weak self] in
                await self?.emitCoreEvent(PBCoreEvent.with {
                    $0.transport.terminalClose = .with {
                        $0.streamID = sidStr
                        $0.opID = opId
                    }
                })
            }
        }, onClose: listener.onClose)

        let finish: @Sendable (String) -> Void = { reason in stream.end(reason) }

        let sendInbound: @Sendable (String, Data) -> Void = { [weak self] sidStr, raw in
            guard let self, !closed.withLock({ $0 }) else { return }
            guard backlog.reserveInbound(bytes: raw.count) else {
                finish(L10n.errorsTerminalOutputBacklogReconnectForTheLatestDisplay())
                return
            }
            inboundChain.run { [weak self] in
                guard let self, !closed.withLock({ $0 }) else { return }
                await self.emitCoreEvent(PBCoreEvent.with {
                    $0.transport.terminalInboundBytes = .with {
                        $0.streamID = sidStr
                        $0.rawEnvelope = raw
                    }
                })
            }
        }

        let openSocket: @Sendable (PBTerminalOpenSocketEffect) -> Void = { [weak self] eff in
            guard let self, !closed.withLock({ $0 }) else { return }
            backlog.configure(
                maxFrames: eff.maxInboundFrames,
                maxBytes: eff.maxInboundBytes,
                maxFrameBytes: eff.maxInboundFrameBytes
            )
            let sidStr = eff.streamID
            let legBytes = eff.legID
            let nextSock = self.deviceLink.relay.openStream("/v1/term", hello: eff.helloBytes)
            let (added, prev): (Bool, (any FrameStream)?) = sockets.withLock { map in
                guard !closed.withLock({ $0 }) else { return (false, nil) }
                let old = map[legBytes]
                map[legBytes] = nextSock
                return (true, old)
            }
            prev?.cancel()
            guard added else {
                nextSock.cancel()
                return
            }

            Task.detached { [weak self] in
                guard let self else { return }
                let isOpen = await nextSock.opened()
                guard isOpen else {
                    nextSock.cancel()
                    let wasCurrent = sockets.withLock { map -> Bool in
                        guard map[legBytes] as AnyObject? === nextSock as AnyObject else { return false }
                        map.removeValue(forKey: legBytes)
                        return true
                    }
                    guard wasCurrent, !closed.withLock({ $0 }) else { return }
                    let end = await nextSock.ended()
                    await self.emitCoreEvent(PBCoreEvent.with {
                        $0.transport.terminalSocket = .with {
                            $0.streamID = sidStr
                            $0.legID = legBytes
                            $0.closed = true
                            $0.policyViolation = end.closeCode == policyViolation
                            $0.transportError = true
                            if let err = end.error {
                                $0.error = coreErrorDetail(err)
                            }
                        }
                    })
                    return
                }

                let stillCurrent = sockets.withLock { map in
                    !closed.withLock({ $0 }) && map[legBytes] as AnyObject? === nextSock as AnyObject
                }
                guard stillCurrent else {
                    nextSock.cancel()
                    return
                }

                await self.emitCoreEvent(PBCoreEvent.with {
                    $0.transport.terminalSocket = .with {
                        $0.streamID = sidStr
                        $0.legID = legBytes
                        $0.opened = true
                    }
                })

                while let bytes = try? await nextSock.receive() {
                    if closed.withLock({ $0 }) { break }
                    let isCurrent = sockets.withLock { $0[legBytes] as AnyObject? === nextSock as AnyObject }
                    guard isCurrent else { break }
                    sendInbound(sidStr, bytes)
                }

                let wasCurrent = sockets.withLock { map -> Bool in
                    guard map[legBytes] as AnyObject? === nextSock as AnyObject else { return false }
                    map.removeValue(forKey: legBytes)
                    return true
                }
                guard wasCurrent, !closed.withLock({ $0 }) else { return }
                let end = await nextSock.ended()
                inboundChain.run { [weak self] in
                    guard let self, !closed.withLock({ $0 }) else { return }
                    await self.emitCoreEvent(PBCoreEvent.with {
                        $0.transport.terminalSocket = .with {
                            $0.streamID = sidStr
                            $0.legID = legBytes
                            $0.closed = true
                            $0.policyViolation = end.closeCode == policyViolation
                            if let err = end.error {
                                $0.error = coreErrorDetail(err)
                                $0.transportError = true
                            }
                        }
                    })
                }
            }
        }

        let onDeliver: @Sendable (PBTerminalDeliverOutputEffect) -> Void = { eff in
            guard !closed.withLock({ $0 }) else { return }
            defer {
                if eff.consumedFrames > 0 || eff.consumedBytes > 0 {
                    backlog.releaseInbound(frames: eff.consumedFrames, bytes: eff.consumedBytes)
                }
            }
            for f in eff.frames {
                if closed.withLock({ $0 }) { break }
                guard f.kind != nil else { continue }
                listener.onFrame(f)
            }
        }

        let onStateChanged: @Sendable (PBTerminalStateChangedEffect) -> Void = { eff in
            guard !closed.withLock({ $0 }) else { return }
            if !eff.unsentInputDrafts.isEmpty {
                let drafts = eff.unsentInputDrafts.filter { !$0.isEmpty }
                if !drafts.isEmpty {
                    listener.onUnsentInputDrafts(drafts)
                }
            }
            if eff.openSettled && !openedSettled.withLock({ $0 }) {
                if eff.openOk {
                    settleOpen(.success(()))
                    return
                }
                let rendered = eff.hasOpenError
                    ? renderCoreText(eff.openError)
                    : (eff.hasReasonText ? renderCoreText(eff.reasonText) : "")
                let err: Error
                if eff.reason == .socketError || eff.reason == .closed {
                    let fallback = eff.reason == .socketError
                        ? L10nMessage.errorsCannotConnectToTerminal()
                        : L10nMessage.errorsTerminalConnectionClosed()
                    err = UserError(rendered.isEmpty ? fallback : LocalizedMessage(raw: rendered))
                } else {
                    err = CommandError(
                        terminalErrorCode(eff.reason),
                        rendered.isEmpty ? L10nMessage.errorsTerminalConnectionClosed() : LocalizedMessage(raw: rendered)
                    )
                }
                settleOpen(.failure(err))
                stream.end()
                return
            }
            switch eff.state {
            case .confirmInput:
                listener.onConfirmRebuild(.input)
            case .confirmRestart:
                listener.onConfirmRebuild(.restart)
            case .rebuild:
                stream.end(cancelPath: true)
                listener.onRebuildConfirmed()
            case .recovering:
                listener.onRecovering()
            case .reconciled:
                listener.onReconciled()
            case .closed:
                let rendered = eff.hasReasonText ? renderCoreText(eff.reasonText) : ""
                finish(rendered.isEmpty ? L10n.errorsTerminalConnectionDropped() : rendered)
            default:
                break
            }
        }

        terminals.registerPending(opId, ActiveTerminalRegistry.PendingOpen(
            onOpenSocket: { eff in
                guard !closed.withLock({ $0 }) else { return }
                streamIdBox.withLock { $0 = eff.streamID }
                terminals.unregisterPending(opId)
                terminals.register(eff.streamID, ActiveTerminalRegistry.Entry(
                    onRelaySend: { legId, raw in
                        guard !closed.withLock({ $0 }) else { return }
                        let sock = sockets.withLock { $0[legId] }
                        sock?.send(raw) { _ in }
                    },
                    onOpenSocket: openSocket,
                    onCloseSocket: closeSocket,
                    onDeliver: onDeliver,
                    onStateChanged: onStateChanged
                ))
                openSocket(eff)
            },
            onStateChanged: onStateChanged
        ))
        if closed.withLock({ $0 }) {
            terminals.unregisterPending(opId)
            throw UserError(L10nMessage.errorsIosTerminalClosed())
        }

        do {
            await emitCoreEvent(PBCoreEvent.with {
                $0.transport.terminalOpen = .with {
                    $0.opID = opId
                    $0.sessionID = sid
                    $0.terminalID = terminalId
                    $0.machineID = machineId
                }
            })
            try await withTaskCancellationHandler {
                try await withCheckedThrowingContinuation { cont in
                    _ = openedWaiter.install(cont)
                }
            } onCancel: {
                settleOpen(.failure(CancellationError()))
            }
            if closed.withLock({ $0 }) {
                throw UserError(L10nMessage.errorsIosTerminalClosed())
            }
        } catch {
            stream.end()
            throw error
        }

        let sidStr = streamIdBox.withLock { $0 }
        let sendAction: @Sendable (PBTerminalInputAction) -> Void = { [weak self] action in
            guard let self, !closed.withLock({ $0 }) else { return }
            outboundChain.run { [weak self] in
                await self?.emitCoreEvent(PBCoreEvent.with { $0.transport.terminalInput = action })
            }
        }
        return TermConn(
            sendInput: { data in
                sendAction(.with {
                    $0.streamID = sidStr
                    $0.input = data
                })
            },
            sendResize: { cols, rows, fit in
                sendAction(.with {
                    $0.streamID = sidStr
                    $0.resize = .with {
                        $0.cols = cols
                        $0.rows = rows
                        $0.fit = fit
                    }
                })
            },
            sendHistory: { requestId, cursor in
                sendAction(.with {
                    $0.streamID = sidStr
                    $0.history = .with {
                        $0.requestID = requestId
                        $0.cursor = cursor
                    }
                })
            },
            closeLocal: { stream.end(cancelPath: false) },
            confirmRebuild: { [weak self] in
                guard let self, !closed.withLock({ $0 }), !sidStr.isEmpty else { return }
                Task { [weak self] in
                    await self?.emitCoreEvent(PBCoreEvent.with {
                        $0.transport.terminalConfirmRebuild = .with { $0.streamID = sidStr }
                    })
                }
            }
        )
    }
}
