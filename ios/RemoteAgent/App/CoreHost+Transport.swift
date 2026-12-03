import Foundation
import RACore
import RAProto

extension CoreHost {
    // MARK: - Direct Transport, Terminal & Machine Status Actions

    func openDirectDiagnostics(machineID: String) async {
        guard !closed, !machineID.isEmpty else { return }
        activeDirectDiagnosticsID = machineID
        if !demoMode {
            await dispatch { $0.transport.directRefreshDiagnostics = .with { $0.machineID = machineID } }
        }
        await renderTargets([.directDiagnostics])
    }

    func closeDirectDiagnostics() async {
        activeDirectDiagnosticsID = ""
        let seq = nextRenderSeq()
        await MainActor.run { [screens, seq] in
            if screens.acceptRender(.directDiagnostics, seq: seq) {
                screens.directDiagnostics = PBDirectDiagnosticsViewModel()
            }
        }
    }

    func refreshDirectDiagnostics() async {
        guard !closed, !activeDirectDiagnosticsID.isEmpty else { return }
        let machineID = activeDirectDiagnosticsID
        if !demoMode {
            await dispatch { $0.transport.directRefreshDiagnostics = .with { $0.machineID = machineID } }
        }
        await renderTargets([.directDiagnostics])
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

    func sendTerminalStream(terminalID: String, kind: PBCoreTerminalStreamEventKind, opened: Bool) async {
        guard !closed, !demoMode, !terminalID.isEmpty else { return }
        await dispatch {
            $0.transport.terminalStream = .with {
                $0.terminalID = terminalID
                $0.kind = kind
                $0.opened = opened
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
        guard !closed, !machineID.isEmpty else { return nil }
        let token = UUID()
        machineStatusWatches[token] = MachineStatusWatchEntry(token: token, machineID: machineID, mode: mode)
        if mode == .live {
            activeMachineStatusID = machineID
        }
        await syncMachineStatusWatch(machineID: machineID)
        if mode == .live {
            await renderTargets([.machineStatus])
        }
        return token
    }

    func releaseMachineStatusWatch(_ token: UUID?) async {
        guard let token, let entry = machineStatusWatches.removeValue(forKey: token) else { return }
        guard !closed else { return }
        await syncMachineStatusWatch(machineID: entry.machineID)
    }

    func syncMachineStatusWatch(machineID: String) async {
        let active = machineStatusWatches.values.filter { $0.machineID == machineID }
        let visible = !active.isEmpty
        let mode: PBMachinePollMode = active.contains(where: { $0.mode == .live }) ? .live : .overview
        await dispatch {
            $0.settings.machineStatusWatch = .with {
                $0.machineID = machineID
                $0.visible = visible
                $0.mode = mode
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
            await handleDispatchCommand(c)
            return true

        case .cancelDispatch(let eff):
            cancelInFlightDispatches(requestID: eff.requestID)
            return true

        case .watchedSessions(let eff):
            await executor?.setWatchedSessions(eff.sessions)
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
            executor?.persistDirectPreference(eff.machineID, enabled: eff.enabled)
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

        case .directRetryNowResult(let eff):
            resumeRetryNowWaiters(machineID: eff.machineID, started: eff.started)
            return true

        case .terminalDirectSend(let eff):
            executor?.handleTerminalDirectSend(eff)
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

    func handleDispatchCommand(_ c: PBCoreDispatchCommandEffect) async {
        if await handleDemoDispatchCommand(c) { return }

        guard let exec = executor else { return }
        let requestID = c.requestID
        let attemptID = c.attemptID
        let task = Task { [weak self] in
            guard let self else { return }
            let outcome = await exec.dispatchCommandAttempt(c)
            let shouldEmit = await self.finishInFlightDispatch(requestID: requestID, attemptID: attemptID)
            if shouldEmit && !Task.isCancelled {
                await self.dispatch { $0.transport.commandOutcome = outcome }
            }
        }
        inFlightDispatches[requestID, default: [:]][attemptID] = task
    }

    func finishInFlightDispatch(requestID: String, attemptID: String) -> Bool {
        guard var byAttempt = inFlightDispatches[requestID], byAttempt.removeValue(forKey: attemptID) != nil else {
            return false
        }
        if byAttempt.isEmpty {
            inFlightDispatches.removeValue(forKey: requestID)
        } else {
            inFlightDispatches[requestID] = byAttempt
        }
        return !closed
    }

    func cancelInFlightDispatches(requestID: String) {
        guard !requestID.isEmpty, let byAttempt = inFlightDispatches.removeValue(forKey: requestID) else { return }
        for task in byAttempt.values {
            task.cancel()
        }
    }

    func cancelAllInFlightDispatches() {
        let all = inFlightDispatches
        inFlightDispatches.removeAll()
        for byAttempt in all.values {
            for task in byAttempt.values {
                task.cancel()
            }
        }
    }
}
