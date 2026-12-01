import Foundation
import RACore
import RAProto

struct DemoMachine: Equatable, Sendable {
    var machineID = ""
    var online = false
    var lastSeenMs: Int64 = 0
    var meta = PBMachineMeta()
    var metaRev: UInt64 = 0
    static func with(_ build: (inout Self) -> Void) -> Self { var s = Self(); build(&s); return s }
}

struct DemoSession: Equatable, Sendable {
    var sessionID = ""
    var machineID = ""
    var lastSeq: UInt64 = 0
    var updatedMs: Int64 = 0
    var listedEndedMs: Int64 = 0
    var meta = PBSession()
    var metaRev: UInt64 = 0
    var hasMeta: Bool { !meta.id.isEmpty || !meta.title.isEmpty || !meta.cwd.isEmpty }
    static func with(_ build: (inout Self) -> Void) -> Self { var s = Self(); build(&s); return s }
}

struct DemoDevice: Equatable, Sendable {
    var deviceID = ""
    var kind: PBDeviceKind = .unspecified
    var createdMs: Int64 = 0
    var lastSeenMs: Int64 = 0
    var meta = PBDeviceMeta()
    var metaRev: UInt64 = 0
    static func with(_ build: (inout Self) -> Void) -> Self { var s = Self(); build(&s); return s }
}

struct DemoAccountPrefs: Equatable, Sendable {
    var revision: UInt64 = 0
    var prefs = PBProjectPrefs()
    var hasPrefs: Bool { revision > 0 || prefs.schema > 0 }
    static func with(_ build: (inout Self) -> Void) -> Self { var s = Self(); build(&s); return s }
}

/// In-memory demo snapshot for `-demo` / preview launches (encoded to unsigned wire envelopes for Core).
struct DemoWorld: Equatable, Sendable {
    var machines: [String: DemoMachine] = [:]
    var sessions: [String: DemoSession] = [:]
    var devices: [String: DemoDevice] = [:]
    var prefs: DemoAccountPrefs = .with { $0.prefs.schema = 1 }
    var connection: PBCoreConnState = .connected
    var error = ""
    var removed = false
    var authorityDeviceId = ""
    var leaseEndMs: Int64 = 0
    var recoveryPending = false
    var recoveryReadyMs: Int64 = 0
    var clockSkewed = false
    var archivedMachineIds: Set<String> = []
    var directMachineIds: Set<String> = []
}

extension CoreHost {
    #if DEBUG
    enum DemoCommandAction: Sendable {
        case hold
        case respond(PBCoreCommandOutcomeEvent)
        case asyncRespond(@Sendable () async -> PBCoreCommandOutcomeEvent)
    }
    #endif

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
        case .relayRpc, .relayRpcCancel:
            guard !demoMode else { return true }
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
        if let cmd = try? PBCommand(serializedBytes: c.commandBytes) {
            #if DEBUG
            if demoMode, let action = demoCommandResponder?(c, cmd) {
                switch action {
                case .hold:
                    return
                case .respond(let outcome):
                    await dispatch { $0.transport.commandOutcome = outcome }
                    return
                case .asyncRespond(let make):
                    spawnIO { host in
                        let outcome = await make()
                        await host.dispatch { $0.transport.commandOutcome = outcome }
                    }
                    return
                }
            }
            #endif
            if demoMode, case .listModels(let req)? = cmd.kind {
                let key = "\(c.machineID)/\(req.agent.rawValue)"
                let models = demoModels[key] ?? demoModels.first(where: { $0.key.hasSuffix("/\(req.agent.rawValue)") })?.value ?? PBListModelsResponse()
                let outcome = Self.demoExecutedOutcome(for: c) { $0.listModels = models }
                await dispatch { $0.transport.commandOutcome = outcome }
                return
            }
            if let demoDirectories, case .listDirectories(let req)? = cmd.kind {
                spawnIO { host in
                    do {
                        let list = try await demoDirectories.list(c.machineID, req.path)
                        let outcome = Self.demoExecutedOutcome(for: c) { $0.listDirectories = list }
                        await host.dispatch { $0.transport.commandOutcome = outcome }
                    } catch {
                        await host.dispatch {
                            $0.transport.commandOutcome = .with {
                                $0.requestID = c.requestID; $0.attemptID = c.attemptID
                                $0.source = .local; $0.notForwarded = true
                                $0.transportCode = "unavailable"; $0.transportDetail = errorText(error)
                            }
                        }
                    }
                }
                return
            }
            if demoMode, case .schedule(let req)? = cmd.kind, req.operation == "list" {
                let json = demoSchedules[c.machineID] ?? Data("{\"tasks\":[]}".utf8)
                let outcome = Self.demoExecutedOutcome(for: c) { $0.schedule.resultJson = json }
                await dispatch { $0.transport.commandOutcome = outcome }
                return
            }
            #if DEBUG
            if demoMode, case .probeLatency(let req)? = cmd.kind {
                if SettingsDemo.state == "machineDown", c.machineID == "vps" {
                    await dispatch {
                        $0.transport.commandOutcome = .with {
                            $0.requestID = c.requestID; $0.attemptID = c.attemptID
                            $0.source = .local; $0.notForwarded = true
                            $0.transportCode = CommandError.unavailable
                            $0.transportDetail = L10n.errorsTheComputerIsOfflineTheCommandWasNotSent()
                        }
                    }
                    return
                }
                let slow = c.machineID == "vps"
                let outcome = Self.demoExecutedOutcome(for: c) {
                    $0.probeLatency = req.work
                        ? .with { $0.processUs = slow ? 1_790_000 : 21_000; $0.queueUs = slow ? 20_000 : 2_000; $0.executeUs = slow ? 1_770_000 : 19_000 }
                        : .with { $0.processUs = 1_000 }
                }
                await dispatch { $0.transport.commandOutcome = outcome }
                return
            }
            if demoMode, case .getMachineStatus? = cmd.kind {
                let mode = await MachineStatusDemo.mode
                if mode == "loading" { return }
                demoMachineStatusCalls += 1
                if mode == "failed" || (mode == "stale" && demoMachineStatusCalls > 2) {
                    await dispatch {
                        $0.transport.commandOutcome = .with {
                            $0.requestID = c.requestID; $0.attemptID = c.attemptID
                            $0.source = .local; $0.notForwarded = true
                            $0.transportCode = CommandError.unavailable
                            $0.transportDetail = L10n.machineStatusUnavailable()
                        }
                    }
                    return
                }
                let status = MachineStatusDemo.status(mode: mode, now: self.clock())
                let outcome = Self.demoExecutedOutcome(for: c) { $0.machineStatus = status }
                await dispatch { $0.transport.commandOutcome = outcome }
                return
            }
            if demoMode, case .getSettings? = cmd.kind {
                let demoState = SettingsDemo.state
                if demoState == "loading" { return }
                if demoState == "failed" {
                    await dispatch {
                        $0.transport.commandOutcome = .with {
                            $0.requestID = c.requestID; $0.attemptID = c.attemptID
                            $0.source = .local; $0.notForwarded = true
                            $0.transportCode = CommandError.unavailable
                            $0.transportDetail = L10n.errorsTheComputerIsOfflineTheCommandWasNotSent()
                        }
                    }
                    return
                }
                let settings = self.demoDaemonSettings ?? SettingsDemo.daemonSettings
                let storage = SettingsDemo.imageStorage
                let outcome = Self.demoExecutedOutcome(for: c) {
                    $0.getSettings = .with { $0.settings = settings; $0.imageStorage = storage }
                }
                await dispatch { $0.transport.commandOutcome = outcome }
                return
            }
            if demoMode, case .updateSettings(let req)? = cmd.kind {
                let demoState = SettingsDemo.state
                if demoState == "saveFailed" {
                    await dispatch {
                        $0.transport.commandOutcome = .with {
                            $0.requestID = c.requestID; $0.attemptID = c.attemptID
                            $0.source = .local; $0.notForwarded = true
                            $0.transportCode = CommandError.unavailable
                            $0.transportDetail = L10n.errorsTheComputerIsOfflineTheCommandWasNotSent()
                        }
                    }
                    return
                }
                if demoState == "saveUnknown" {
                    await dispatch {
                        $0.transport.commandOutcome = .with {
                            $0.requestID = c.requestID; $0.attemptID = c.attemptID
                            $0.source = .daemon; $0.attemptBound = true
                            $0.outerOutcome = "unknown"; $0.outerReason = "timeout"
                        }
                    }
                    return
                }
                self.demoDaemonSettings = req.settings
                let storage = SettingsDemo.imageStorage
                let outcome = Self.demoExecutedOutcome(for: c) {
                    $0.updateSettings = .with { $0.settings = req.settings; $0.imageStorage = storage }
                }
                await dispatch { $0.transport.commandOutcome = outcome }
                return
            }
            if demoMode, case .getUsageStats(let req)? = cmd.kind {
                let demoState = SettingsDemo.state
                if demoState == "usageLoading" { return }
                if demoState == "usageFailed" {
                    await dispatch {
                        $0.transport.commandOutcome = .with {
                            $0.requestID = c.requestID; $0.attemptID = c.attemptID
                            $0.source = .local; $0.notForwarded = true
                            $0.transportCode = CommandError.unavailable
                            $0.transportDetail = L10n.errorsTheComputerIsOfflineTheCommandWasNotSent()
                        }
                    }
                    return
                }
                let stats = SettingsDemo.usageStats(request: req, machineID: c.machineID, now: self.clock())
                let outcome = Self.demoExecutedOutcome(for: c) { $0.usageStats = stats }
                await dispatch { $0.transport.commandOutcome = outcome }
                return
            }
            #endif
            if demoMode {
                await dispatch { $0.transport.commandOutcome = Self.demoExecutedOutcome(for: c) }
                return
            }
        }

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

    // MARK: - Demo World Helpers & Seeding

    private func adjustedDemoSession(_ s: DemoSession) -> DemoSession {
        var copy = s
        copy.lastSeq = max(s.lastSeq, demoEvents[s.sessionID]?.last?.seq ?? 0)
        return copy
    }

    private static func demoMachineProto(_ m: DemoMachine) -> PBDemoMachine {
        PBDemoMachine.with {
            $0.machineID = m.machineID
            $0.online = m.online
            $0.lastSeenMs = m.lastSeenMs
            if let data = try? m.meta.serializedData(), !data.isEmpty {
                $0.rawMeta = data
            }
        }
    }

    private func demoSessionProto(_ raw: DemoSession) -> PBDemoSession {
        let s = adjustedDemoSession(raw)
        var meta = s.meta
        meta.id = s.sessionID
        meta.lastSeq = s.lastSeq
        var rawCheckpoint = Data()
        let evs = demoEvents[s.sessionID] ?? []
        if !evs.isEmpty || meta.planOpen {
            var resolved = Set<String>()
            var answered = Set<String>()
            var planEv: PBEvent?
            for e in evs {
                switch e.kind {
                case .approvalResolved(let a): resolved.insert(a.approvalID)
                case .questionAnswered(let q): answered.insert(q.questionID)
                case .planProposed: planEv = e
                case .planAnswered: planEv = nil
                default: break
                }
            }
            let actions: [PBEvent] = evs.compactMap { e in
                var copy = e
                if copy.sessionID.isEmpty { copy.sessionID = s.sessionID }
                switch copy.kind {
                case .approvalRequested(let a) where !resolved.contains(a.approvalID): return copy
                case .questionAsked(let q) where !q.async && !answered.contains(q.questionID): return copy
                case .inputState: return copy
                default: return nil
                }
            }
            let planText: String
            if case .planProposed(let p)? = planEv?.kind { planText = p.text } else { planText = "" }
            let cp = PBLiveSnapshot.with {
                $0.session = meta
                $0.running = meta.status == .running || meta.status == .starting
                $0.actions = actions
                $0.planEventSeq = planEv?.seq ?? 0
                $0.planScreen = meta.planOpen ? planText : ""
                $0.planScreenHash = meta.planOpen ? Data(repeating: 1, count: 32) : Data()
            }
            rawCheckpoint = (try? cp.serializedData()) ?? Data()
        }
        return PBDemoSession.with {
            $0.sessionID = s.sessionID
            $0.machineID = s.machineID
            $0.lastSeq = s.lastSeq
            $0.updatedMs = s.updatedMs
            $0.listedEndedMs = s.listedEndedMs
            $0.rawMeta = (try? meta.serializedData()) ?? Data()
            $0.rawCheckpoint = rawCheckpoint
        }
    }

    private static func demoDeviceProto(_ d: DemoDevice) -> PBDemoDevice {
        PBDemoDevice.with {
            $0.deviceID = d.deviceID
            $0.kind = d.kind
            $0.createdMs = d.createdMs
            $0.lastSeenMs = d.lastSeenMs
            if let data = try? d.meta.serializedData(), !data.isEmpty {
                $0.rawMeta = data
            }
        }
    }

    private static func demoSessionEventsProto(_ sessionID: String, _ list: [PBEvent], replace: Bool) -> PBDemoSessionEvents {
        PBDemoSessionEvents.with {
            $0.sessionID = sessionID
            $0.replace = replace
            $0.rawEvents = list.compactMap { ev in
                var copy = ev
                if copy.sessionID.isEmpty { copy.sessionID = sessionID }
                return try? copy.serializedData()
            }
        }
    }

    nonisolated static func demoExecutedOutcome(
        for c: PBCoreDispatchCommandEffect,
        fill: (inout PBCommandResult) -> Void = { _ in }
    ) -> PBCoreCommandOutcomeEvent {
        var result = PBCommandResult()
        result.outcome = "executed"; result.reason = "ok"; result.resultAvailable = true
        fill(&result)
        return .with {
            $0.requestID = c.requestID; $0.attemptID = c.attemptID
            $0.source = .daemon; $0.attemptBound = true
            $0.hashesMatch = true; $0.outerMatchesInner = true; $0.signed = true
            $0.outerOutcome = "executed"; $0.outerReason = "ok"
            $0.rawResult = (try? result.serializedData()) ?? Data()
        }
    }

    #if DEBUG
    func currentDemoWorld() -> DemoWorld { demoWorld }
    func isDemoSeeded() -> Bool { demoSeeded }

    private func stepDemo(_ build: (inout PBCoreEvent) -> Void) async -> [PBCoreEffect] {
        guard !closed else { return [] }
        var envelope = PBCoreEvent()
        build(&envelope)
        envelope.nowMs = clock(); envelope.monoMs = monoClock()
        if envelope.randomIds.isEmpty && !randomIdPool.isEmpty {
            envelope.randomIds = randomIdPool; randomIdPool.removeAll(keepingCapacity: true)
        }
        if envelope.unitFloats.isEmpty && !unitFloatPool.isEmpty {
            envelope.unitFloats = unitFloatPool; unitFloatPool.removeAll(keepingCapacity: true)
        }
        replenishEntropy(minIds: 8, minFloats: 8)
        guard let batch = try? client.dispatch(envelope) else { return [] }
        enqueueSharedFileStorageEffects(batch.effects)
        enqueueDraftStorageEffects(batch.effects)
        await handleEffects(batch.effects)
        return batch.effects
    }

    private func mergeDemo(world shown: DemoWorld, events: [String: [PBEvent]]) {
        demoWorld.connection = shown.connection
        demoWorld.removed = shown.removed
        demoWorld.recoveryPending = shown.recoveryPending
        demoWorld.recoveryReadyMs = shown.recoveryReadyMs
        demoWorld.leaseEndMs = shown.leaseEndMs
        demoWorld.clockSkewed = shown.clockSkewed
        if !shown.authorityDeviceId.isEmpty { demoWorld.authorityDeviceId = shown.authorityDeviceId }
        if !shown.error.isEmpty { demoWorld.error = shown.error }
        if shown.prefs.revision > 0 || shown.prefs.hasPrefs { demoWorld.prefs = shown.prefs }
        for (id, m) in shown.machines { demoWorld.machines[id] = m }
        for (id, s) in shown.sessions { demoWorld.sessions[id] = s }
        for (id, d) in shown.devices { demoWorld.devices[id] = d }
        for (sid, list) in events { demoEvents[sid] = list }
    }

    private func demoSecuritySeed() -> PBDemoSecurity {
        .with {
            $0.isMember = !demoWorld.removed
            $0.removed = demoWorld.removed
            $0.authorityDeviceID = demoWorld.authorityDeviceId
            $0.trustedMachineIds = demoWorld.machines.keys.filter { !demoWorld.archivedMachineIds.contains($0) }.sorted()
            $0.trustedClientIds = demoWorld.devices.values.filter { $0.kind == .client }.map(\.deviceID)
            $0.archiveMachineIds = demoWorld.machines.keys.sorted()
            $0.headEpoch = 1
            $0.leaseEndMs = demoWorld.leaseEndMs
            $0.recoveryPending = demoWorld.recoveryPending
            $0.recoveryReadyMs = demoWorld.recoveryReadyMs
            $0.recoveryObjectsPending = false
            $0.clockSkewed = demoWorld.clockSkewed
            $0.selfDeviceID = self.account.deviceId
        }
    }

    /// Populates Core directly from an in-memory `DemoWorld` for `-demo` / preview launches.
    func seedDemo(
        world shown: DemoWorld,
        events: [String: [PBEvent]] = [:],
        schedules: [String: Data] = [:],
        scheduleSeen: [String: [PBScheduleSeenToken]] = [:]
    ) async {
        guard !closed else { return }
        demoMode = true; started = true; foregrounded = true
        demoWorld = shown
        for (sid, list) in events { demoEvents[sid] = list }
        for (mid, data) in schedules { demoSchedules[mid] = data }
        for (mid, tokens) in scheduleSeen { demoScheduleSeen[mid] = tokens }
        _ = await stepDemo {
            $0.lifecycle.entropyProvided = .with {
                $0.randomIds = (0..<16).map { _ in newRequestId() }
                $0.unitFloats = (0..<16).map { _ in Double.random(in: 0..<1) }
                $0.randomBytes = Self.randomBytes(4096)
            }
        }
        _ = await stepDemo {
            $0.transport.transportConfig = .with {
                $0.supported = false
                $0.account = account.accountId
                $0.protocolVersion = UInt32(peerProtocolVersion)
                $0.platformAgent = "ios"
            }
        }
        let secSeed = demoSecuritySeed()
        let directReports: [PBDemoDirectReport] = demoWorld.directMachineIds.sorted().map { id in
            .with {
                $0.machineID = id
                $0.enabled = true
                $0.report = .with {
                    $0.enabled = true
                    $0.capable = true
                    $0.state = .connected
                    $0.readRoute = .direct
                    $0.fileRoute = .direct
                    $0.hasActiveRttMs_p = true
                    $0.activeRttMs = 12
                }
            }
        }
        let demoMachines = demoWorld.machines.values.map(Self.demoMachineProto)
        let demoSessions = demoWorld.sessions.values.map(demoSessionProto)
        let demoDevices = demoWorld.devices.values.map(Self.demoDeviceProto)
        let demoPrefsData = (demoWorld.prefs.revision > 0 || demoWorld.prefs.hasPrefs)
            ? ((try? demoWorld.prefs.prefs.serializedData()) ?? Data())
            : Data()
        let demoPrefsRev = demoWorld.prefs.revision
        let demoSessionEvents = demoEvents.map { Self.demoSessionEventsProto($0.key, $0.value, replace: true) }
        _ = await stepDemo {
            $0.security.seedDemoWorld = .with {
                $0.security = secSeed
                $0.clearDirectReports_p = true
                $0.directReports = directReports
                $0.replaceMachines = true
                $0.machines = demoMachines
                $0.replaceSessions = true
                $0.sessions = demoSessions
                $0.replaceDevices = true
                $0.devices = demoDevices
                $0.rawPrefs = demoPrefsData
                $0.prefsRevision = demoPrefsRev
                $0.sessionEvents = demoSessionEvents
            }
        }
        _ = await stepDemo { $0.lifecycle.syncLifecycle = .with { $0.kind = .start; $0.scopeHmacKey = self.scopeHmacKey } }
        if !attachmentConfigured {
            attachmentConfigured = true
            _ = await stepDemo {
                $0.media.attachmentConfig = .with {
                    $0.persistDrafts = false
                    $0.persistOutbox = false
                    $0.scanStorage = false
                    $0.maxChunkBytes = 0
                    $0.hasPersistedPreparedImages_p = true
                }
            }
        }
        _ = await stepDemo {
            $0.media.sharedFileConfig = .with {
                $0.localCacheMaxBytes = 0
                $0.storageFullKind = .phoneStorageFull
                $0.scanLocal = SharedFileDebug.fake
            }
        }
        _ = await stepDemo { $0.lifecycle.clockUpdated = Self.makeLocalCalendar(nowMs: clock()) }
        _ = await stepDemo { $0.schedules.scheduleLocalContext = Self.makeScheduleLocalContext(nowMs: clock()) }
        _ = await stepDemo { $0.lifecycle.localeChanged = .with { $0.uiLocale = MessageLocale.current } }
        _ = await stepDemo { $0.lifecycle.networkChanged = .with { $0.signature = "demo-wifi"; $0.available = true } }
        demoSeeded = true
        switch demoWorld.connection {
        case .noNetwork:
            _ = await stepDemo { $0.lifecycle.networkChanged = .with { $0.signature = "none"; $0.available = false } }
        case .offline:
            _ = await stepDemo { $0.security.seedDemoWorld = .with { $0.holdConnecting = true } }
            let dropEffs = await stepDemo { $0.transport.streamClosed = .with { $0.unresolvedHost = true; $0.error = self.demoWorld.error } }
            for eff in dropEffs {
                if case .scheduleTimer(let t)? = eff.lifecycle.effect, t.kind == .linkGrace {
                    _ = await stepDemo { $0.lifecycle.timerFired = .with { $0.timerID = t.timerID; $0.kind = t.kind; $0.key = t.key } }
                }
            }
        case .connecting, .reconnecting:
            _ = await stepDemo { $0.security.seedDemoWorld = .with { $0.holdConnecting = true } }
            _ = await stepDemo { $0.transport.streamClosed = PBCoreStreamClosedEvent() }
        case .connected, .unspecified, .UNRECOGNIZED:
            break
        }
        await renderTargets([.connection, .home, .project, .newSession, .session, .schedules, .settings, .devices, .machineSettings, .quota, .clientDetail])
        let demoRoot = PBAppRootViewModel.with {
            $0.stage = demoWorld.removed ? .removed : .ready
            $0.server = self.account.server
            $0.deviceID = self.account.deviceId
            $0.accountID = self.account.accountId
            $0.isManager = self.demoWorld.authorityDeviceId == self.account.deviceId
            if demoWorld.removed {
                $0.removed = .with {
                    $0.removalVerified = true
                    $0.server = self.account.server
                    $0.canRetryLogin = true
                }
            }
        }
        let demoSeq = nextRenderSeq()
        await MainActor.run { [screens, demoRoot, demoSeq] in
            if screens.acceptRender(.appRoot, seq: demoSeq) {
                screens.appRoot = demoRoot
            }
        }
        if !activeMachineSettingsID.isEmpty {
            await openMachineSettings(machineID: activeMachineSettingsID)
        }
    }

    func setDemoCommandResponder(
        _ responder: (@Sendable (PBCoreDispatchCommandEffect, PBCommand) -> DemoCommandAction?)?
    ) {
        demoCommandResponder = responder
    }

    func appendDemoSessionData(
        world shown: DemoWorld = DemoWorld(),
        events: [String: [PBEvent]] = [:],
        modelLists: [(machineId: String, agent: PBAgent, models: PBListModelsResponse)] = []
    ) async {
        guard !closed else { return }
        demoMode = true
        for m in modelLists {
            demoModels["\(m.machineId)/\(m.agent.rawValue)"] = m.models
        }
        let previousEvents = demoEvents
        mergeDemo(world: shown, events: events)
        guard demoSeeded else { return }
        let secSeed = demoSecuritySeed()
        let directReports: [PBDemoDirectReport] = demoWorld.directMachineIds.sorted().map { id in
            .with {
                $0.machineID = id
                $0.enabled = true
                $0.report = .with {
                    $0.enabled = true
                    $0.capable = true
                    $0.state = .connected
                    $0.readRoute = .direct
                    $0.fileRoute = .direct
                    $0.hasActiveRttMs_p = true
                    $0.activeRttMs = 12
                }
            }
        }
        let addedMachines = shown.machines.values.map(Self.demoMachineProto)
        let addedSessions = shown.sessions.values.map(demoSessionProto)
        let addedDevices = shown.devices.values.map(Self.demoDeviceProto)
        let addedPrefsData = shown.prefs.revision > 0 ? ((try? shown.prefs.prefs.serializedData()) ?? Data()) : Data()
        let addedPrefsRev = shown.prefs.revision
        var addedSessionEvents: [PBDemoSessionEvents] = []
        for (sid, list) in events where !list.isEmpty {
            let prevMax = previousEvents[sid]?.last?.seq ?? 0
            let added = list.filter { $0.seq > prevMax }
            if !added.isEmpty {
                addedSessionEvents.append(Self.demoSessionEventsProto(sid, added, replace: false))
            }
        }
        _ = await stepDemo {
            $0.security.seedDemoWorld = .with {
                $0.security = secSeed
                $0.clearDirectReports_p = true
                $0.directReports = directReports
                $0.machines = addedMachines
                $0.sessions = addedSessions
                $0.devices = addedDevices
                $0.rawPrefs = addedPrefsData
                $0.prefsRevision = addedPrefsRev
                $0.sessionEvents = addedSessionEvents
            }
        }
        await renderTargets([.connection, .home, .project, .newSession, .session, .schedules, .settings, .devices, .machineSettings, .quota, .clientDetail])
        let demoRoot = PBAppRootViewModel.with {
            $0.stage = demoWorld.removed ? .removed : .ready
            $0.server = self.account.server
            $0.deviceID = self.account.deviceId
            $0.accountID = self.account.accountId
            $0.isManager = self.demoWorld.authorityDeviceId == self.account.deviceId
            if demoWorld.removed {
                $0.removed = .with {
                    $0.removalVerified = true
                    $0.server = self.account.server
                    $0.canRetryLogin = true
                }
            }
        }
        let demoSeq = nextRenderSeq()
        await MainActor.run { [screens, demoRoot, demoSeq] in
            if screens.acceptRender(.appRoot, seq: demoSeq) {
                screens.appRoot = demoRoot
            }
        }
        if !activeMachineSettingsID.isEmpty {
            await openMachineSettings(machineID: activeMachineSettingsID)
        }
    }
    #endif
}
