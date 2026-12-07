import Foundation
import RACore
import RAProto

extension CoreHost {
    // MARK: - Direct Transport, Terminal & Machine Status Actions

    func openDirectDiagnostics(machineID: String) async {
        guard !closed, !machineID.isEmpty else { return }
        activeDirectDiagnosticsID = machineID
        if !demoMode {
            await dispatch {
                $0.transport.directDiagnosticsWatch = .with {
                    $0.machineID = machineID
                    $0.open = true
                }
            }
        }
        await renderTargets([.directDiagnostics])
    }

    func closeDirectDiagnostics(machineID: String) async {
        guard !machineID.isEmpty else { return }
        let isCurrent = activeDirectDiagnosticsID == machineID
        if isCurrent {
            activeDirectDiagnosticsID = ""
        }
        if !closed, !demoMode {
            await dispatch {
                $0.transport.directDiagnosticsWatch = .with {
                    $0.machineID = machineID
                    $0.open = false
                }
            }
        }
        if isCurrent {
            let seq = nextRenderSeq()
            await MainActor.run { [screens, seq] in
                if screens.acceptRender(.directDiagnostics, seq: seq) {
                    screens.directDiagnostics = PBDirectDiagnosticsViewModel()
                }
            }
        }
    }

    @discardableResult
    func retryDirectNow(machineID: String) async -> Bool {
        guard !closed, !demoMode, !machineID.isEmpty else { return false }
        return await withCheckedContinuation { continuation in
            retryNowWaiters[machineID, default: []].append(continuation)
            Task { await self.sendDirectRetryNow(machineID: machineID) }
        }
    }

    func sendDirectRetryNow(machineID: String) async {
        guard !closed, !demoMode else {
            resumeRetryNowWaiters(machineID: machineID, started: false)
            return
        }
        await dispatch { $0.transport.directRetryNow = .with { $0.machineID = machineID } }
    }

    func resumeRetryNowWaiters(machineID: String, started: Bool) {
        guard let list = retryNowWaiters.removeValue(forKey: machineID) else { return }
        for continuation in list {
            continuation.resume(returning: started)
        }
    }

    func sendTerminalStream(
        terminalID: String,
        kind: PBCoreTerminalStreamEventKind,
        opened: Bool,
        uiArg: UInt32 = 0,
        uiStr: String = "",
        uiDrafts: [Data] = []
    ) async {
        guard !closed, !terminalID.isEmpty else { return }
        await dispatch {
            $0.transport.terminalStream = .with {
                $0.terminalID = terminalID
                $0.kind = kind
                $0.opened = opened
                if uiArg != 0 { $0.uiArg = uiArg }
                if !uiStr.isEmpty { $0.uiStr = uiStr }
                if !uiDrafts.isEmpty { $0.uiDrafts = uiDrafts }
            }
        }
    }

    func registerTerminalReopen(
        terminalID: String,
        token: UUID = UUID(),
        handler: @escaping @MainActor @Sendable () -> Void
    ) {
        guard !closed, !terminalID.isEmpty else { return }
        terminalReopenListeners[terminalID] = (token: token, handler: handler)
    }

    func unregisterTerminalReopen(terminalID: String, token: UUID? = nil) {
        guard !terminalID.isEmpty else { return }
        if let token, let existing = terminalReopenListeners[terminalID], existing.token != token {
            return
        }
        terminalReopenListeners.removeValue(forKey: terminalID)
    }

    func sendTerminalHistory(
        terminalID: String,
        kind: PBCoreTerminalHistoryEventKind,
        rawPage: Data? = nil
    ) async {
        guard !closed, !terminalID.isEmpty else { return }
        await dispatch {
            $0.transport.terminalHistory = .with {
                $0.terminalID = terminalID
                $0.kind = kind
                if let rawPage, !rawPage.isEmpty { $0.rawPage = rawPage }
            }
        }
    }

    func registerTerminalHistory(
        terminalID: String,
        token: UUID = UUID(),
        onRequest: @escaping @MainActor @Sendable (PBCoreTerminalHistorySendRequestEffect) -> Void,
        onUpdated: @escaping @MainActor @Sendable (PBCoreTerminalHistoryUpdatedEffect) -> Void
    ) {
        guard !closed, !terminalID.isEmpty else { return }
        terminalHistoryRequestListeners[terminalID] = (token: token, handler: onRequest)
        terminalHistoryUpdatedListeners[terminalID] = (token: token, handler: onUpdated)
    }

    func unregisterTerminalHistory(terminalID: String, token: UUID? = nil) {
        guard !terminalID.isEmpty else { return }
        if let token {
            if let existing = terminalHistoryRequestListeners[terminalID], existing.token == token {
                terminalHistoryRequestListeners.removeValue(forKey: terminalID)
            }
            if let existing = terminalHistoryUpdatedListeners[terminalID], existing.token == token {
                terminalHistoryUpdatedListeners.removeValue(forKey: terminalID)
            }
            return
        }
        terminalHistoryRequestListeners.removeValue(forKey: terminalID)
        terminalHistoryUpdatedListeners.removeValue(forKey: terminalID)
    }

    func acquireMachineStatusWatch(_ machineID: String, mode: PBMachinePollMode) async -> UUID? {
        guard !closed, !machineID.isEmpty, mode != .off, mode != .unspecified else { return nil }
        let token = UUID()
        if mode == .live {
            liveMachineWatchers.append((token: token, machineID: machineID))
            activeMachineStatusID = machineID
        }
        await dispatch {
            $0.settings.machineStatusWatch = .with {
                $0.machineID = machineID
                $0.visible = true
                $0.mode = mode
                $0.watcherID = token.uuidString
            }
        }
        if mode == .live {
            await renderTargets([.machineStatus])
        }
        return token
    }

    func releaseMachineStatusWatch(_ token: UUID?) async {
        guard let token, !closed else { return }
        if let idx = liveMachineWatchers.firstIndex(where: { $0.token == token }) {
            liveMachineWatchers.remove(at: idx)
            activeMachineStatusID = liveMachineWatchers.last?.machineID ?? ""
        }
        await dispatch {
            $0.settings.machineStatusWatch = .with {
                $0.visible = false
                $0.mode = .off
                $0.watcherID = token.uuidString
            }
        }
    }

    func scheduleMachinePoll(_ eff: PBScheduleMachinePollEffect) {
        let id = eff.machineID
        if eff.cancel || id.isEmpty {
            machinePollTimers.removeValue(forKey: id)?.task.cancel()
            return
        }
        machinePollTimers.removeValue(forKey: id)?.task.cancel()
        let gen = eff.generation
        let delayMs = max(0, eff.delayMs)
        let sleep = self.sleep
        let task = Task { [weak self] in
            if delayMs > 0 {
                try? await sleep(delayMs)
            }
            guard let self, !Task.isCancelled else { return }
            await self.handleMachinePollFired(machineID: id, generation: gen)
        }
        machinePollTimers[id] = ScheduledTimer(id: gen, task: task)
    }

    func handleMachinePollFired(machineID: String, generation: UInt64) async {
        guard let existing = machinePollTimers[machineID], existing.id == generation else { return }
        machinePollTimers.removeValue(forKey: machineID)
        guard !closed else { return }
        await dispatch {
            $0.settings.machineStatusPollTick = .with {
                $0.machineID = machineID
                $0.generation = generation
            }
        }
    }

    func cancelAllMachinePollTimers() {
        for entry in machinePollTimers.values {
            entry.task.cancel()
        }
        machinePollTimers.removeAll()
    }

    // MARK: - Transport, Stream, Command, Direct & Terminal Effect Handler

    func handleTransportEffect(_ outer: PBCoreEffect) async -> Bool {
        switch outer.transport.effect {
        case .relayRpc(let eff):
            if demoMode {
                handleDemoRelayRpc(eff)
                return true
            }
            _ = sharedSecurityExecutor?.handleEffect(outer)
            return true

        case .relayRpcCancel(let eff):
            if demoMode {
                cancelDemoRelayRpc(eff)
                return true
            }
            _ = sharedSecurityExecutor?.handleEffect(outer)
            return true

        case .pushRpcResult:
            return true

        case .openStream(let s):
            guard !demoMode, let executor else { return true }
            let legId = s.legID
            let hello = s.helloFrame
            await executor.openStream(
                legId: legId,
                helloFrame: hello,
                callbacks: Remote.StreamCallbacks(
                    onRawFrame: { [weak self] id, raw in
                        await self?.dispatch {
                            $0.transport.streamRawFrame = .with {
                                $0.legID = id
                                $0.rawServerFrame = raw
                            }
                        }
                    },
                    onClosed: { [weak self] closedEvent in
                        await self?.dispatch { $0.transport.streamClosed = closedEvent }
                    }
                )
            )
            return true

        case .closeStream(let s):
            guard !demoMode, let executor else { return true }
            await executor.closeStream(legId: s.legID)
            return true

        case .dispatchCommand(let c):
            if !(await handleDemoDispatchCommand(c)) {
                await dispatch {
                    $0.transport.commandOutcome = .with {
                        $0.requestID = c.requestID
                        $0.attemptID = c.attemptID
                        $0.source = .local
                        $0.notForwarded = true
                        $0.transportCode = "failed_precondition"
                        $0.transportDetail = "missing command executor"
                    }
                }
            }
            return true

        case .scheduleMachinePoll(let eff):
            scheduleMachinePoll(eff)
            return true

        case .prepareCleanupSession(let eff):
            await MainActor.run { [screens, eff] in
                screens.pendingCleanup = CoreScreens.PendingCleanup(effect: eff)
            }
            return true

        case .directPreference(let eff):
            var ok = true
            var errMsg = ""
            do {
                try executor?.persistDirectPreference(eff.machineID, enabled: eff.enabled)
            } catch {
                ok = false
                errMsg = error.localizedDescription
            }
            if eff.opID != 0 {
                await dispatch {
                    $0.settings.updateDirectPreference = .with {
                        $0.machineID = eff.machineID
                        $0.enabled = eff.enabled
                        $0.persistOpID = eff.opID
                        $0.persistOk = ok
                        $0.persistError = errMsg
                    }
                }
            }
            return true

        case .directSignalSend(let eff):
            _ = executor?.handleDirectSignalSend(eff)
            return true

        case .directPcCreate(let eff):
            executor?.handleDirectPcCreate(eff)
            return true

        case .directPcDescribe(let eff):
            if let exec = executor {
                spawnIO { _ in await exec.handleDirectPcDescribe(eff) }
            }
            return true

        case .directPcSetRemote(let eff):
            if let exec = executor {
                spawnIO { _ in await exec.handleDirectPcSetRemote(eff) }
            }
            return true

        case .directPcAddCandidates(let eff):
            if let exec = executor {
                spawnIO { _ in await exec.handleDirectPcAddCandidates(eff) }
            }
            return true

        case .directPcConfirm(let eff):
            executor?.handleDirectPcConfirm(eff)
            return true

        case .directPcClose(let eff):
            executor?.handleDirectPcClose(eff)
            return true

        case .directPcSendProbe(let eff):
            executor?.handleDirectPcSendProbe(eff)
            return true

        case .directDcReadStats(let eff):
            if let exec = executor {
                spawnIO { _ in await exec.handleDirectDcReadStats(eff) }
            }
            return true

        case .directDcSendMessage(let eff):
            executor?.handleDirectDcSendMessage(eff)
            return true

        case .directDcCancelSend(let eff):
            executor?.handleDirectDcCancelSend(eff)
            return true

        case .directRetryNowResult(let eff):
            resumeRetryNowWaiters(machineID: eff.machineID, started: eff.started)
            return true

        case .terminalRelaySend(let eff):
            executor?.handleTerminalRelaySend(eff)
            return true

        case .terminalOpenSocket(let eff):
            executor?.handleTerminalOpenSocket(eff)
            return true

        case .terminalCloseSocket(let eff):
            executor?.handleTerminalCloseSocket(eff)
            return true

        case .terminalDeliverOutput(let eff):
            executor?.handleTerminalDeliverOutput(eff)
            return true

        case .terminalStateChanged(let eff):
            executor?.handleTerminalStateChanged(eff)
            return true

        case .terminalReopen(let eff):
            if let entry = terminalReopenListeners[eff.terminalID] {
                let cb = entry.handler
                await MainActor.run { cb() }
            }
            return true

        case .terminalHistorySendRequest(let eff):
            if let entry = terminalHistoryRequestListeners[eff.terminalID] {
                let cb = entry.handler
                await MainActor.run { cb(eff) }
            }
            return true

        case .terminalHistoryUpdated(let eff):
            if let entry = terminalHistoryUpdatedListeners[eff.terminalID] {
                let cb = entry.handler
                await MainActor.run { cb(eff) }
            }
            return true

        default:
            return false
        }
    }
}
