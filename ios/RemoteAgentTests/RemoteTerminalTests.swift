import Foundation
import RAProto
import Testing
import UIKit

@testable import RACore
@testable import RemoteAgent

/// The terminal's connection, with a stream whose opening command answers
/// when the test says, if at all: what its listener hears is what drives the
/// screen (Android has no test of this).
@MainActor
@Suite(.timeLimit(.minutes(1))) struct RemoteTerminalTests {
    /// Deterministic main-actor scheduler replacing the 33 ms GCD batch timer in tests.
    private final class TestMainScheduler: @unchecked Sendable {
        private let lock = NSLock()
        private var pending: [@MainActor @Sendable () -> Void] = []

        func schedule(_ delay: TimeInterval, _ work: @escaping @MainActor @Sendable () -> Void) {
            _ = delay
            lock.withLock { pending.append(work) }
        }

        @MainActor
        func drain() {
            while true {
                let batch = lock.withLock { () -> [@MainActor @Sendable () -> Void] in
                    let current = pending
                    pending.removeAll()
                    return current
                }
                guard !batch.isEmpty else { return }
                for work in batch { work() }
            }
        }
    }

    private enum SentAction: Equatable, Sendable {
        case input(Data)
        case resize(cols: Int32, rows: Int32, fit: Bool)
        case history(requestId: String, cursor: String)

        var inputData: Data? {
            if case .input(let d) = self { return d }
            return nil
        }

        var resizeFit: Bool? {
            if case .resize(_, _, let fit) = self { return fit }
            return nil
        }

        var historyRequest: (requestId: String, cursor: String)? {
            if case .history(let id, let cursor) = self { return (id, cursor) }
            return nil
        }
    }

    /// The streams asked for, each with the listener it was given, and what was sent on those that opened.
    private final class Streams: @unchecked Sendable {
        private let lock = NSLock()
        private var heard: [any TermListener] = []
        private var answered: [Int: TermConn] = [:]
        private var openWaiters: [Int: [CheckedContinuation<TermConn, Error>]] = [:]
        private var countWaiters: [(target: Int, cont: CheckedContinuation<Void, Error>)] = []
        private var sentWaiters: [(predicate: @Sendable ([SentAction]) -> Bool, cont: CheckedContinuation<Void, Error>)] = []
        private var typed: [SentAction] = []
        private var closedConnCount = 0
        private var confirmRebuildCount = 0
        private var historyDeliverer: (@MainActor (PBTerminalHistoryPage) -> Void)?
        /// Whether a stream's opening command answers at once, or when `answer` says.
        private let answers: Bool
        init(answers: Bool = true) { self.answers = answers }
        var count: Int { lock.withLock { heard.count } }
        var sent: [SentAction] { lock.withLock { typed } }
        var closedConns: Int { lock.withLock { closedConnCount } }
        var confirmRebuilds: Int { lock.withLock { confirmRebuildCount } }
        func listener(_ i: Int) -> any TermListener { lock.withLock { heard[i] } }
        @MainActor func setHistoryDeliverer(_ fn: @escaping @MainActor (PBTerminalHistoryPage) -> Void) {
            historyDeliverer = fn
        }
        @MainActor func deliverHistory(_ page: PBTerminalHistoryPage) {
            historyDeliverer?(page)
        }
        func add(_ l: any TermListener) -> Int {
            let (i, readyCountWaiters): (Int, [CheckedContinuation<Void, Error>]) = lock.withLock {
                heard.append(l)
                let idx = heard.count - 1
                var remaining: [(target: Int, cont: CheckedContinuation<Void, Error>)] = []
                var ready: [CheckedContinuation<Void, Error>] = []
                for w in countWaiters {
                    if heard.count >= w.target { ready.append(w.cont) } else { remaining.append(w) }
                }
                countWaiters = remaining
                return (idx, ready)
            }
            for cont in readyCountWaiters { cont.resume() }
            if answers { answer(i) }
            return i
        }

        func waitForAnswer(_ i: Int) async throws -> TermConn {
            try Task.checkCancellation()
            return try await withTaskCancellationHandler {
                try await withCheckedThrowingContinuation { (cont: CheckedContinuation<TermConn, Error>) in
                    let immediate: TermConn? = lock.withLock {
                        if let conn = answered[i] { return conn }
                        if Task.isCancelled { return nil }
                        openWaiters[i, default: []].append(cont)
                        return nil
                    }
                    if let immediate {
                        cont.resume(returning: immediate)
                    } else if Task.isCancelled {
                        let taken = lock.withLock { openWaiters.removeValue(forKey: i) ?? [] }
                        for c in taken { c.resume(throwing: CancellationError()) }
                    }
                }
            } onCancel: {
                let taken = lock.withLock { openWaiters.removeValue(forKey: i) ?? [] }
                for c in taken { c.resume(throwing: CancellationError()) }
            }
        }

        func waitForCount(_ target: Int) async throws {
            try Task.checkCancellation()
            if count >= target { return }
            try await withTaskCancellationHandler {
                try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                    let immediate: Bool = lock.withLock {
                        if heard.count >= target { return true }
                        countWaiters.append((target, cont))
                        return false
                    }
                    if immediate { cont.resume() }
                }
            } onCancel: {
                let taken = lock.withLock { () -> [CheckedContinuation<Void, Error>] in
                    let all = countWaiters.map(\.cont)
                    countWaiters.removeAll()
                    return all
                }
                for c in taken { c.resume(throwing: CancellationError()) }
            }
        }

        func waitForSent(_ predicate: @escaping @Sendable ([SentAction]) -> Bool) async throws {
            try Task.checkCancellation()
            if predicate(sent) { return }
            try await withTaskCancellationHandler {
                try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                    let immediate: Bool = lock.withLock {
                        if predicate(typed) { return true }
                        sentWaiters.append((predicate, cont))
                        return false
                    }
                    if immediate { cont.resume() }
                }
            } onCancel: {
                let taken = lock.withLock { () -> [CheckedContinuation<Void, Error>] in
                    let all = sentWaiters.map(\.cont)
                    sentWaiters.removeAll()
                    return all
                }
                for c in taken { c.resume(throwing: CancellationError()) }
            }
        }

        private func recordSent(_ action: SentAction) {
            let ready: [CheckedContinuation<Void, Error>] = lock.withLock {
                typed.append(action)
                var remaining: [(predicate: @Sendable ([SentAction]) -> Bool, cont: CheckedContinuation<Void, Error>)] = []
                var woken: [CheckedContinuation<Void, Error>] = []
                for w in sentWaiters {
                    if w.predicate(typed) { woken.append(w.cont) } else { remaining.append(w) }
                }
                sentWaiters = remaining
                return woken
            }
            for cont in ready { cont.resume() }
        }

        /// The opening command of stream `i` answers; typed actions are captured directly in memory.
        func answer(_ i: Int) {
            let conn = TermConn(
                sendInput: { [self] data in recordSent(.input(data)) },
                sendResize: { [self] cols, rows, fit in recordSent(.resize(cols: cols, rows: rows, fit: fit)) },
                sendHistory: { [self] reqId, cursor in recordSent(.history(requestId: reqId, cursor: cursor)) },
                closeLocal: { [self] in lock.withLock { closedConnCount += 1 } },
                confirmRebuild: { [self] in lock.withLock { confirmRebuildCount += 1 } }
            )
            let waiters: [CheckedContinuation<TermConn, Error>] = lock.withLock {
                answered[i] = conn
                return openWaiters.removeValue(forKey: i) ?? []
            }
            for cont in waiters { cont.resume(returning: conn) }
        }
    }

    private struct RecordedEvent: Equatable, Sendable {
        let kind: PBCoreTerminalStreamEventKind
        let opened: Bool
        let uiOp: PBCoreTerminalUiOp
    }

    private final class CoreRecorder: @unchecked Sendable {
        private let lock = NSLock()
        private var events: [RecordedEvent] = []
        private var waiters: [(predicate: @Sendable ([RecordedEvent]) -> Bool, cont: CheckedContinuation<Void, Error>)] = []
        private var reopenHandler: (@MainActor @Sendable () -> Void)?

        var recorded: [RecordedEvent] {
            lock.withLock { events }
        }

        func append(_ kind: PBCoreTerminalStreamEventKind, _ opened: Bool, _ uiOp: PBCoreTerminalUiOp = .unspecified) {
            let woken: [CheckedContinuation<Void, Error>] = lock.withLock {
                events.append(RecordedEvent(kind: kind, opened: opened, uiOp: uiOp))
                var remaining: [(predicate: @Sendable ([RecordedEvent]) -> Bool, cont: CheckedContinuation<Void, Error>)] = []
                var ready: [CheckedContinuation<Void, Error>] = []
                for w in waiters {
                    if w.predicate(events) { ready.append(w.cont) } else { remaining.append(w) }
                }
                waiters = remaining
                return ready
            }
            for cont in woken { cont.resume() }
        }

        func waitFor(_ predicate: @escaping @Sendable ([RecordedEvent]) -> Bool) async throws {
            try Task.checkCancellation()
            if predicate(recorded) { return }
            try await withTaskCancellationHandler {
                try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                    let immediate: Bool = lock.withLock {
                        if predicate(events) { return true }
                        waiters.append((predicate, cont))
                        return false
                    }
                    if immediate { cont.resume() }
                }
            } onCancel: {
                let taken = lock.withLock { () -> [CheckedContinuation<Void, Error>] in
                    let all = waiters.map(\.cont)
                    waiters.removeAll()
                    return all
                }
                for c in taken { c.resume(throwing: CancellationError()) }
            }
        }

        func setReopen(_ handler: @escaping @MainActor @Sendable () -> Void) {
            lock.withLock { reopenHandler = handler }
        }

        func clearReopen() {
            lock.withLock { reopenHandler = nil }
        }

        @MainActor func triggerReopen() {
            let h = lock.withLock { reopenHandler }
            h?()
        }
    }

    @MainActor
    private final class CoreHistoryDriver {
        private let core = try! CoreClient()
        private var reqHandler: (@MainActor @Sendable (PBCoreTerminalHistorySendRequestEffect) -> Void)?
        private var updHandler: (@MainActor @Sendable (PBCoreTerminalHistoryUpdatedEffect) -> Void)?
        private var reopenHandler: (@MainActor @Sendable () -> Void)?
        private var activeTimers: [String: (id: UInt64, kind: PBCoreTimerKind, key: String)] = [:]
        private var seq = 0
        private var monoMs: Int64 = 10_000

        func subscribe(
            onRequest: @escaping @MainActor @Sendable (PBCoreTerminalHistorySendRequestEffect) -> Void,
            onUpdated: @escaping @MainActor @Sendable (PBCoreTerminalHistoryUpdatedEffect) -> Void
        ) -> () -> Void {
            reqHandler = onRequest
            updHandler = onUpdated
            return { [weak self] in
                self?.reqHandler = nil
                self?.updHandler = nil
            }
        }

        func subscribeReopen(_ handler: @escaping @MainActor @Sendable () -> Void) -> () -> Void {
            reopenHandler = handler
            return { [weak self] in
                self?.reopenHandler = nil
            }
        }

        func fireReopenTimer() {
            guard let entry = activeTimers.values.first(where: {
                $0.kind == .uiTransient && $0.key.hasPrefix("term-ui:reopen:")
            }) else { return }
            activeTimers = activeTimers.filter { $0.value.id != entry.id }
            monoMs += 15_000
            run {
                $0.lifecycle.timerFired = .with {
                    $0.timerID = entry.id
                    $0.kind = entry.kind
                    $0.key = entry.key
                }
            }
        }

        private func run(_ build: (inout PBCoreEvent) -> Void) {
            seq += 1
            var ev = PBCoreEvent()
            ev.nowMs = 1_700_000_000_000 + monoMs
            ev.monoMs = monoMs
            ev.randomIds = ["req-\(seq)", "req-\(seq)-b"]
            build(&ev)
            let batch = try! core.dispatch(ev)
            for eff in batch.effects {
                if case .lifecycle(let lf)? = eff.domain {
                    switch lf.effect {
                    case .scheduleTimer(let t)?:
                        activeTimers["\(t.kind.rawValue):\(t.key)"] = (t.timerID, t.kind, t.key)
                    case .cancelTimer(let c)?:
                        activeTimers = activeTimers.filter { $0.value.id != c.timerID }
                    default: break
                    }
                }
                if case .transport(let tr)? = eff.domain {
                    switch tr.effect {
                    case .terminalHistorySendRequest(let req)?: reqHandler?(req)
                    case .terminalHistoryUpdated(let upd)?: updHandler?(upd)
                    case .terminalReopen?: reopenHandler?()
                    default: break
                    }
                }
            }
        }

        func setReachability(sessionID: String = "s-1", online: Bool, waiting: Bool = false, exited: Bool = false) {
            monoMs += 60_000
            let meta = (try? PBSession.with {
                $0.id = sessionID
                $0.status = exited ? .exited : .running
            }.serializedData()) ?? Data()
            run { $0.lifecycle.syncLifecycle = .with { $0.kind = .stop } }
            run {
                $0.security.seedDemoWorld = .with {
                    $0.replaceMachines = true
                    $0.replaceSessions = true
                    $0.holdConnecting = !online
                    $0.machines = [.with { $0.machineID = "m-1"; $0.online = online || waiting }]
                    $0.sessions = [.with { $0.sessionID = sessionID; $0.machineID = "m-1"; $0.rawMeta = meta }]
                    $0.security = .with {
                        $0.isMember = true; $0.selfDeviceID = "c-1"; $0.authorityDeviceID = "c-1"
                        $0.trustedMachineIds = ["m-1"]; $0.headEpoch = 1; $0.leaseEndMs = 1_900_000_000_000
                    }
                }
            }
            run { $0.lifecycle.networkChanged = .with { $0.available = online || waiting; $0.signature = "sig-\(seq)" } }
            run { $0.lifecycle.syncLifecycle = .with { $0.kind = .start } }
            if !online && !waiting {
                monoMs += 20_000
                for key in ["display", "cold-start"] {
                    if let t = activeTimers["\(PBCoreTimerKind.linkGrace.rawValue):\(key)"] {
                        run { $0.lifecycle.timerFired = .with { $0.timerID = t.id; $0.kind = t.kind; $0.key = key } }
                    }
                }
            }
        }

        func setForeground(_ front: Bool) {
            monoMs += 10
            run { $0.lifecycle.syncLifecycle = .with { $0.kind = front ? .foreground : .background } }
        }

        func send(terminalID: String, kind: PBCoreTerminalHistoryEventKind, rawPage: Data?) {
            run {
                $0.transport.terminalHistory = .with {
                    $0.terminalID = terminalID
                    $0.kind = kind
                    if let rawPage, !rawPage.isEmpty { $0.rawPage = rawPage }
                }
            }
        }

        func sendStream(_ event: PBCoreTerminalStreamEvent) {
            run { $0.transport.terminalStream = event }
        }
    }

    private func plainLines(_ page: PBCoreTerminalHistoryParsedPage?) -> [String]? {
        page?.lines.map { $0.runs.map(\.text).joined() }
    }

    private func terminal(
        _ streams: Streams,
        scheduler: TestMainScheduler = TestMainScheduler(),
        online: Bool = true,
        waiting: Bool = false,
        exited: Bool = false,
        fail: String? = nil,
        recorder: CoreRecorder = CoreRecorder(),
        autoReopenOnClosed: Bool = false
    ) -> (RemoteTerminal, CoreHistoryDriver) {
        let terminal = RemoteTerminal(scheduleMain: { delay, work in
            scheduler.schedule(delay, work)
        })
        let driver = CoreHistoryDriver()
        driver.setReachability(sessionID: "s-1", online: online, waiting: waiting, exited: exited)
        streams.setHistoryDeliverer { page in
            driver.send(terminalID: terminal.terminalId, kind: .pageReceived, rawPage: (try? page.serializedData()) ?? Data())
        }
        terminal.host.frame = CGRect(x: 0, y: 0, width: 400, height: 500)
        terminal.host.layoutIfNeeded()
        terminal.use(
            RemoteTerminal.Link(
                open: { listener in
                    let i = streams.add(listener)
                    if let fail { throw UserError(fail) }
                    return try await streams.waitForAnswer(i)
                },
                hold: { _ in UUID() },
                release: { _ in },
                reportStream: { event in
                    if event.kind != .unspecified || event.uiOp == .paused {
                        recorder.append(event.kind, event.opened, event.uiOp)
                    }
                    driver.sendStream(event)
                    if autoReopenOnClosed && event.kind == .closed && event.opened {
                        scheduler.schedule(0) { driver.fireReopenTimer() }
                    }
                },
                subscribeReopen: { _, handler in
                    recorder.setReopen(handler)
                    let unsubDriver = driver.subscribeReopen(handler)
                    return {
                        recorder.clearReopen()
                        unsubDriver()
                    }
                },
                sendHistory: { id, kind, rawPage in
                    driver.send(terminalID: id, kind: kind, rawPage: rawPage)
                },
                subscribeHistory: { _, onRequest, onUpdated in
                    driver.subscribe(onRequest: onRequest, onUpdated: onUpdated)
                }),
            sessionId: "s-1")
        return (terminal, driver)
    }

    private func snapshot(_ text: String, cols: Int32 = 80, rows: Int32 = 24) -> PBTerminalDeliveredFrame {
        .with {
            $0.snapshot = .with {
                $0.cols = cols
                $0.rows = rows
                $0.data = Data(text.utf8)
            }
        }
    }

    private func output(_ text: String) -> PBTerminalDeliveredFrame { .with { $0.output = Data(text.utf8) } }

    @Test func relayRecoveryKeepsHealthyTerminalAndDoesNotRetypeAfterRealLegLoss() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let (terminal, driver) = terminal(streams, scheduler: scheduler, autoReopenOnClosed: true)
        defer { terminal.dispose() }
        terminal.connect()
        try await streams.waitForCount(1)
        await terminal.openTask?.value
        streams.listener(0).onFrame(snapshot("retained"))
        scheduler.drain()
        #expect(terminal.ui.phase == .live)
        terminal.send(Data("once".utf8))
        #expect(streams.sent.contains { $0.inputData == Data("once".utf8) })
        driver.setReachability(online: false); terminal.connectIfNeeded()
        #expect(terminal.ui.phase == .live && streams.count == 1)
        streams.listener(0).onFrame(output(" screen"))
        scheduler.drain()
        #expect(terminal.host.screenText == "retained screen")
        driver.setReachability(online: true); terminal.connectIfNeeded()
        #expect(streams.count == 1)
        streams.listener(0).onClose("closed")
        scheduler.drain()
        try await streams.waitForCount(2)
        await terminal.openTask?.value
        #expect(terminal.host.screenText == "retained screen")
        streams.listener(1).onFrame(snapshot("latest"))
        scheduler.drain()
        #expect(terminal.ui.phase == .live)
        #expect(streams.sent.filter { $0.inputData == Data("once".utf8) }.count == 1)
    }

    @Test func aPullReadsTheRecordApartFromTheLiveScreenAndAKeyLeavesIt() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let (t, _) = terminal(streams, scheduler: scheduler)
        defer { t.dispose() }
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("live"))
        scheduler.drain()
        #expect(t.ui.phase == .live)

        t.readUp(40)
        #expect(t.history.phase == .opening && t.entryPull == 40)
        t.readUp(65)
        #expect(t.entryPull == 65)
        try await streams.waitForSent { $0.last?.historyRequest?.requestId.isEmpty == false }
        let request = try #require(streams.sent.last?.historyRequest)
        #expect(!request.requestId.isEmpty && request.cursor.isEmpty)

        streams.deliverHistory(
            .with {
                $0.requestID = request.requestId
                $0.lines = ["older"]
                $0.nextCursor = "capture:200"
            })
        streams.listener(0).onFrame(output(" output"))
        scheduler.drain()
        try await awaitObservable("history ready and new output noted") { t.history.open && t.hasNewOutput }
        #expect(t.history.open && plainLines(t.history.pages.first) == ["older"])
        t.readUp(90)
        #expect(t.entryPull == 65)
        #expect(t.hasNewOutput)
        #expect(t.host.screenText == "live output")
        #expect(t.ui.phase == .live)

        t.send(Data("input".utf8))
        #expect(t.history.phase == .idle)
        try await streams.waitForSent { $0.last?.inputData == Data("input".utf8) }
        #expect(streams.sent.last?.inputData == Data("input".utf8))
    }

    @Test func aPullWithoutALiveStreamDoesNothing() {
        let streams = Streams()
        let (t, _) = terminal(streams)
        defer { t.dispose() }
        t.readUp(40)
        #expect(t.history.phase == .idle && streams.sent.isEmpty)
    }

    @Test func aSmallPullIsNotAWishToRead() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let (t, _) = terminal(streams, scheduler: scheduler)
        defer { t.dispose() }
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("live"))
        scheduler.drain()
        #expect(t.ui.phase == .live)
        try await streams.waitForSent { $0.contains { $0.resizeFit == true } }
        let before = streams.sent.count
        t.readUp(RemoteTerminal.readPull - 1)
        #expect(t.history.phase == .idle && streams.sent.count == before)
        t.readUp(RemoteTerminal.readPull)
        try await streams.waitForSent { $0.count == before + 1 }
        #expect(t.history.phase == .opening && streams.sent.count == before + 1)
    }

    @Test func aFailedFirstPageStaysLiveAndAKeyOrAnotherPullClearsIt() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let (t, _) = terminal(streams, scheduler: scheduler)
        defer { t.dispose() }
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("live"))
        scheduler.drain()
        #expect(t.ui.phase == .live)

        t.readUp(40)
        try await streams.waitForSent { $0.last?.historyRequest?.requestId.isEmpty == false }
        let first = try #require(streams.sent.last?.historyRequest)
        streams.deliverHistory(
            .with {
                $0.requestID = first.requestId
                $0.error = "cannot capture terminal history; retry"
            })
        try await awaitObservable("openingFailed") { t.history.phase == .openingFailed }
        #expect(!t.history.open && t.history.opening && t.history.canRetry && t.ui.phase == .live)
        #expect(t.host.screenText == "live")

        t.send(Data("x".utf8))
        #expect(t.history.phase == .idle && !t.history.opening)
        try await streams.waitForSent { $0.last?.inputData == Data("x".utf8) }
        #expect(streams.sent.last?.inputData == Data("x".utf8))

        t.readUp(40)
        try await streams.waitForSent { $0.last?.historyRequest?.requestId.isEmpty == false }
        let asked = try #require(streams.sent.last?.historyRequest)
        streams.deliverHistory(
            .with {
                $0.requestID = asked.requestId
                $0.error = "cannot capture terminal history; retry"
            })
        try await awaitObservable("openingFailed retry") { t.history.phase == .openingFailed }
        t.leaveReading()
        #expect(t.history.phase == .idle)

        let before = streams.sent.count
        t.readUp(40)
        try await streams.waitForSent { $0.count == before + 1 }
        #expect(t.history.phase == .opening && streams.sent.count == before + 1)
        let second = try #require(streams.sent.last?.historyRequest)
        #expect(second.cursor.isEmpty && second.requestId != first.requestId)
        streams.deliverHistory(
            .with {
                $0.requestID = second.requestId
                $0.lines = ["older"]
                $0.nextCursor = "capture:200"
            })
        try await awaitObservable("history open") { t.history.open }
        #expect(plainLines(t.history.pages.first) == ["older"])
    }

    @Test func aSnapshotThenOutputIsTheScreen() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let (t, driver) = terminal(streams, scheduler: scheduler)
        defer { t.dispose() }
        #expect(t.ui.phase == .connecting)
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("one"))
        streams.listener(0).onFrame(output("\r\ntwo"))
        scheduler.drain()
        #expect(t.ui.phase == .live)
        #expect(t.size == TerminalSize(80, 24))
        #expect(t.host.screenText == "one\ntwo")
        driver.setReachability(online: false)
        streams.listener(0).onClose(L10n.errorsTerminalConnectionDropped())
        scheduler.drain()
        #expect(t.ui.phase == .waitingMachine)
        #expect(t.ui.statusMessage?.key == "terminal.waiting_connection")
        #expect(t.host.screenText == "one\ntwo")
    }

    @Test func aBacklogReopensTheStreamInsteadOfSkippingBytes() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let (t, _) = terminal(streams, scheduler: scheduler, autoReopenOnClosed: true)
        defer { t.dispose() }
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        let old = streams.listener(0)
        old.onFrame(snapshot("before"))
        scheduler.drain()
        #expect(t.ui.phase == .live)
        let chunk = PBTerminalDeliveredFrame.with { $0.output = Data(repeating: 0x78, count: 64 * 1024) }
        for _ in 0..<40 { old.onFrame(chunk) }
        scheduler.drain()
        try await streams.waitForCount(2)
        await t.openTask?.value
        #expect(streams.count == 2)
        #expect(t.ui.phase == .reconnecting)
        old.onFrame(snapshot("stale"))
        old.onClose("late")
        scheduler.drain()
        #expect(t.ui.phase == .reconnecting)
        #expect(!t.host.screenText.contains("stale"))
        streams.listener(1).onFrame(snapshot("fresh"))
        scheduler.drain()
        #expect(t.ui.phase == .live)
        #expect(t.host.screenText == "fresh")
        #expect(streams.count == 2)
    }

    @Test func closingStopsListeningAndOfflineReopenDoesNotReportPaused() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let (t, driver) = terminal(streams, scheduler: scheduler)
        defer { t.dispose() }
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("shown"))
        scheduler.drain()
        #expect(t.ui.phase == .live)
        t.close()
        #expect(t.ui.phase == .paused)
        streams.listener(0).onFrame(output(" more"))
        streams.listener(0).onClose("late")
        scheduler.drain()
        #expect(t.ui.phase == .paused)
        #expect(t.host.screenText == "shown")
        // Exited session shows ended note when reconnecting online.
        driver.setReachability(online: true, exited: true)
        t.connect()
        #expect(t.ui.phase == .ended)
        #expect(t.ui.statusMessage?.key == "terminal.session_ended")
        // Offline reopen must NOT open a stream and must report waiting-machine copy, not paused.
        driver.setReachability(online: false)
        t.connect()
        scheduler.drain()
        #expect(streams.count == 1)
        #expect(t.ui.phase == .waitingMachine)
        #expect(t.ui.statusMessage?.key == "terminal.waiting_connection")
        #expect(!t.ui.actionEnabled)
    }

    @Test func aStreamThatCannotOpenSaysWhy() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let (t, driver) = terminal(streams, scheduler: scheduler, fail: "连不上终端")
        defer { t.dispose() }
        t.connect()
        await t.openTask?.value
        scheduler.drain()
        #expect(t.ui.phase == .connecting)
        for _ in 0..<4 {
            driver.fireReopenTimer()
            await t.openTask?.value
            scheduler.drain()
        }
        #expect(t.ui.phase == .failed)
        #expect(t.ui.statusMessage?.key == "terminal.failed_retries_exhausted")
        #expect(renderCoreText(t.ui.detailsText) == L10n.errorsCannotConnectToTerminal())
    }

    @Test func theTerminalIsLiveOnceItHasAPictureAndCanSend() async throws {
        let streams = Streams(answers: false), scheduler = TestMainScheduler()
        let (t, _) = terminal(streams, scheduler: scheduler)
        defer { t.dispose() }
        t.connect()
        try await streams.waitForCount(1)
        streams.listener(0).onFrame(snapshot("x"))
        scheduler.drain()
        #expect(t.host.screenText == "x")
        #expect(t.ui.phase == .connecting)
        t.send(Data("ls".utf8))
        t.toggleFit()
        #expect(!t.ui.fitted && streams.sent.isEmpty)
        streams.answer(0)
        await t.openTask?.value
        scheduler.drain()
        #expect(t.ui.phase == .live)
        try await streams.waitForSent { !$0.isEmpty }
        #expect(t.ui.fitted && streams.sent.compactMap(\.resizeFit) == [true])
        t.send(Data("ls".utf8))
        try await streams.waitForSent { $0.last?.inputData == Data("ls".utf8) }
        #expect(streams.sent.last?.inputData == Data("ls".utf8))
    }

    @Test func anOpenStreamWithoutAPictureIsNotLiveYet() async throws {
        let streams = Streams(answers: false), scheduler = TestMainScheduler()
        let (t, _) = terminal(streams, scheduler: scheduler)
        defer { t.dispose() }
        t.connect()
        try await streams.waitForCount(1)
        streams.answer(0)
        await t.openTask?.value
        scheduler.drain()
        #expect(t.ui.phase == .connecting)
        streams.listener(0).onFrame(snapshot("x"))
        scheduler.drain()
        #expect(t.ui.phase == .live && t.ui.fitted)
    }

    @Test func theDaemonsReasonForClosingStays() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let (t, _) = terminal(streams, scheduler: scheduler)
        defer { t.dispose() }
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("x"))
        streams.listener(0).onClose("cannot read the screen", closeReason: .conflict)
        streams.listener(0).onClose(L10n.errorsTerminalConnectionDropped())
        scheduler.drain()
        #expect(t.ui.phase == .failed && renderCoreText(t.ui.detailsText) == "cannot read the screen")
        t.connect()
        try await streams.waitForCount(2)
        await t.openTask?.value
        streams.listener(1).onClose(L10n.errorsTerminalConnectionDropped(), closeReason: .protocolMismatch)
        scheduler.drain()
        #expect(t.ui.phase == .failed && renderCoreText(t.ui.detailsText) == L10n.errorsTerminalConnectionDropped())
    }

    @Test func terminalEmitsCoreStreamEventsAndReopensOnlyWhenActiveAndOnline() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let recorder = CoreRecorder()
        let (t, driver) = terminal(streams, scheduler: scheduler, recorder: recorder)
        defer { t.dispose() }

        t.connect()
        #expect(recorder.recorded.contains { $0.kind == .manualReconnect })
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("s0"))
        scheduler.drain()
        #expect(t.ui.phase == .live)
        #expect(recorder.recorded.last == RecordedEvent(kind: .live, opened: true, uiOp: .unspecified))

        streams.listener(0).onClose("c0")
        scheduler.drain()
        try await recorder.waitFor { $0.last?.kind == .closed && $0.last?.opened == true }
        #expect(t.ui.phase == .reconnecting)
        #expect(streams.count == 1)

        driver.fireReopenTimer()
        try await streams.waitForCount(2)
        await t.openTask?.value
        streams.listener(1).onFrame(snapshot("s1"))
        scheduler.drain()
        #expect(t.ui.phase == .live)

        t.close()
        #expect(recorder.recorded.last == RecordedEvent(kind: .unspecified, opened: false, uiOp: .paused))
        recorder.triggerReopen()
        scheduler.drain()
        #expect(streams.count == 2)

        t.connectIfNeeded()
        try await streams.waitForCount(3)
    }

    @Test func openFailureReportsUnopenedCloseAndDoesNotAutoSpin() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let recorder = CoreRecorder()
        let (t, driver) = terminal(streams, scheduler: scheduler, fail: "连不上终端", recorder: recorder)
        defer { t.dispose() }

        t.connect()
        await t.openTask?.value
        scheduler.drain()
        #expect(t.ui.phase == .connecting)
        #expect(recorder.recorded.contains { $0.kind == .manualReconnect })
        #expect(recorder.recorded.last?.kind == .closed && recorder.recorded.last?.opened == false)
        #expect(streams.count == 1)

        for _ in 0..<4 {
            driver.fireReopenTimer()
            await t.openTask?.value
            scheduler.drain()
        }
        #expect(t.ui.phase == .failed)
        #expect(streams.count == 5)

        t.connectIfNeeded()
        scheduler.drain()
        #expect(streams.count == 5)
    }

    @Test func offlineReopenSignalDeactivatesWithoutReportingPausedAndAllowsConnectIfNeededWhenOnline() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let recorder = CoreRecorder()
        let (t, driver) = terminal(streams, scheduler: scheduler, recorder: recorder)
        defer { t.dispose() }

        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("s0"))
        scheduler.drain()
        #expect(t.ui.phase == .live)

        driver.setReachability(online: false)
        streams.listener(0).onClose("c0")
        scheduler.drain()
        #expect(t.ui.phase == .waitingMachine)

        recorder.triggerReopen()
        scheduler.drain()
        #expect(t.ui.phase == .waitingMachine)

        driver.setReachability(online: true)
        try await streams.waitForCount(2)
    }

    @Test func recoveringShowsConnectingBlocksInputAndReconciledRestoresLiveOnSameStream() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let (t, driver) = terminal(streams, scheduler: scheduler)
        defer { t.dispose() }

        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("ready"))
        scheduler.drain()
        #expect(t.ui.phase == .live)
        try await streams.waitForSent { $0.contains { $0.resizeFit == true } }
        let before = streams.sent.count

        streams.listener(0).onRecovering()
        scheduler.drain()
        #expect(t.ui.phase == .reconnecting)
        #expect(streams.count == 1)
        t.send(Data("blocked".utf8))
        t.readUp(40)
        t.toggleFit()
        #expect(t.history.phase == .idle)
        #expect(streams.sent.count == before)

        streams.listener(0).onReconciled()
        scheduler.drain()
        #expect(t.ui.phase == .live)
        #expect(streams.count == 1)
        t.send(Data("ok".utf8))
        try await streams.waitForSent { $0.last?.inputData == Data("ok".utf8) }
        #expect(streams.sent.last?.inputData == Data("ok".utf8))

        driver.setReachability(online: false, waiting: true)
        streams.listener(0).onRecovering()
        scheduler.drain()
        #expect(t.ui.phase == .reconnecting)
        #expect(streams.count == 1)
        streams.listener(0).onReconciled()
        scheduler.drain()
        #expect(t.ui.phase == .live)

        driver.setReachability(online: false, waiting: false)
        streams.listener(0).onRecovering()
        scheduler.drain()
        #expect(t.ui.phase == .waitingMachine && t.ui.statusMessage?.key == "terminal.waiting_connection")
        #expect(streams.count == 1)
    }

    @Test func recoveringBeforeOpenSettleHoldsConnectingUntilReconciled() async throws {
        let streams = Streams(answers: false), scheduler = TestMainScheduler()
        let (t, _) = terminal(streams, scheduler: scheduler)
        defer { t.dispose() }

        t.connect()
        try await streams.waitForCount(1)
        streams.listener(0).onFrame(snapshot("snap"))
        streams.listener(0).onRecovering()
        scheduler.drain()
        streams.answer(0)
        await t.openTask?.value
        scheduler.drain()
        #expect(t.ui.phase == .connecting)
        t.send(Data("blocked".utf8))
        #expect(streams.sent.isEmpty)

        streams.listener(0).onReconciled()
        scheduler.drain()
        #expect(t.ui.phase == .live)
        t.send(Data("after".utf8))
        try await streams.waitForSent { $0.last?.inputData == Data("after".utf8) }
    }

    @Test func offlineDisconnectPreservesConfirmRebuildCardUntilUserActs() async throws {
        for kind in [TermConfirmKind.input, .restart] {
            let streams = Streams(), scheduler = TestMainScheduler()
            let recorder = CoreRecorder()
            let (t, driver) = terminal(streams, scheduler: scheduler, recorder: recorder)
            defer { t.dispose() }

            t.connect()
            try await streams.waitForCount(1)
            await t.openTask?.value
            streams.listener(0).onFrame(snapshot("ready"))
            scheduler.drain()
            #expect(t.ui.phase == .live)

            streams.listener(0).onConfirmRebuild(kind)
            scheduler.drain()
            #expect(t.ui.phase == .confirmRebuild)

            let eventsBefore = recorder.recorded
            driver.setReachability(online: false, waiting: false)
            t.handleOffline()
            scheduler.drain()

            #expect(t.ui.phase == .confirmRebuild && !t.ui.actionEnabled)
            #expect(streams.closedConns == 0)
            #expect(recorder.recorded == eventsBefore)

            driver.setReachability(online: true)
            t.connectIfNeeded()
            scheduler.drain()
            #expect(t.ui.phase == .confirmRebuild && t.ui.actionEnabled)
            #expect(streams.count == 1)

            t.confirmRebuild()
            #expect(streams.confirmRebuilds == 1)

            t.closeFromConfirm()
            #expect(t.ui.phase == .failed && t.ui.detailsText?.key == "errors.terminal_connection_canceled")
            #expect(streams.closedConns == 1)
            #expect(recorder.recorded.last == RecordedEvent(kind: .closed, opened: true, uiOp: .unspecified))
        }
    }

    @Test func terminalFramesOverflowReportsBacklogReason() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let (t, _) = terminal(streams, scheduler: scheduler, autoReopenOnClosed: false)
        defer { t.dispose() }

        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("before"))
        scheduler.drain()
        #expect(t.ui.phase == .live)

        let chunk = PBTerminalDeliveredFrame.with { $0.output = Data(repeating: 0x78, count: 64 * 1024) }
        for _ in 0..<40 { streams.listener(0).onFrame(chunk) }
        scheduler.drain()
        #expect(t.ui.phase == .reconnecting)
    }

    @Test func unsentInputDraftsSurviveRebuildAndBackgroundPauseAndClearOnDismissOrReconnect() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let (t, _) = terminal(streams, scheduler: scheduler, autoReopenOnClosed: false)
        defer { t.dispose() }

        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("ready"))
        scheduler.drain()
        #expect(t.ui.phase == .live)

        let full = "echo 你好\n"
        let raw = Data(full.utf8)
        let chunk1 = raw.prefix(6)
        let chunk2 = raw.dropFirst(6)

        streams.listener(0).onUnsentInputDrafts([Data(chunk1), Data(chunk2)])
        streams.listener(0).onRebuildConfirmed()
        scheduler.drain()
        try await streams.waitForCount(2)
        await t.openTask?.value

        #expect(t.ui.unsentDraftText == full)
        #expect(t.ui.unsentDraftNotice?.key == "terminal.unsent_input_notice")
        #expect(!t.ui.description.contains("你好"))

        // Backgrounding (`close()`) must preserve unsent input drafts so the user can recover them.
        t.close()
        #expect(t.ui.unsentDraftText == full)
        #expect(t.ui.unsentDraftNotice?.key == "terminal.unsent_input_notice")

        let pb = UIPasteboard.withUniqueName()
        #expect(t.copyUnsentDraft(to: pb))
        #expect(pb.string == full)

        t.dismissUnsentDraft()
        #expect(t.ui.unsentDraftText.isEmpty)

        t.connect()
        try await streams.waitForCount(3)
        await t.openTask?.value
        streams.listener(2).onUnsentInputDrafts([Data("tail\n".utf8)])
        streams.listener(2).onClose("dropped")
        scheduler.drain()
        #expect(t.ui.unsentDraftText == "tail\n")

        t.connect()
        #expect(t.ui.unsentDraftText.isEmpty)
    }

    @Test func snapshotWhileReadingMarksHasNewOutput() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let (t, _) = terminal(streams, scheduler: scheduler)
        defer { t.dispose() }
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("live"))
        scheduler.drain()
        #expect(t.ui.phase == .live)

        t.readUp(40)
        try await streams.waitForSent { $0.last?.historyRequest?.requestId.isEmpty == false }
        let request = try #require(streams.sent.last?.historyRequest)
        streams.deliverHistory(
            .with {
                $0.requestID = request.requestId
                $0.lines = ["older"]
                $0.nextCursor = "capture:200"
            })
        try await awaitObservable("history open") { t.history.open }
        #expect(!t.hasNewOutput)

        streams.listener(0).onFrame(snapshot("refreshed"))
        scheduler.drain()
        #expect(t.hasNewOutput)
    }

    @Test func closedFrameDuringInFlightOpenClearsJobAndAllowsCoreReopen() async throws {
        let streams = Streams(answers: false), scheduler = TestMainScheduler()
        let (t, driver) = terminal(streams, scheduler: scheduler, autoReopenOnClosed: false)
        defer { t.dispose() }

        t.connect()
        try await streams.waitForCount(1)
        let firstTask = try #require(t.openTask)

        // CLOSED arrives while `link.open` is still suspended: job must be cancelled/cleared
        // so Core's subsequent TerminalReopenEffect is NOT blocked by a stale `job != nil`.
        streams.listener(0).onClose("early close")
        scheduler.drain()
        #expect(t.openTask == nil)
        #expect(firstTask.isCancelled)

        // Complete the stale open task; whether it cancelled or returned a stale conn, job stays nil.
        streams.answer(0)
        await firstTask.value
        #expect(t.openTask == nil)

        // Core's backoff timer fires -> TerminalReopenEffect opens stream #2 cleanly.
        driver.fireReopenTimer()
        try await streams.waitForCount(2)
        streams.answer(1)
        await t.openTask?.value
        streams.listener(1).onFrame(snapshot("recovered"))
        scheduler.drain()
        #expect(t.ui.phase == .live)
    }

    @Test func backgroundCreatedTerminalPausesAndResumesOnForeground() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let t = RemoteTerminal(scheduleMain: { delay, work in
            scheduler.schedule(delay, work)
        })
        defer { t.dispose() }
        let driver = CoreHistoryDriver()
        driver.setReachability(sessionID: "s-1", online: true, waiting: false, exited: false)
        driver.setForeground(false)
        @MainActor final class Flag { var value = false }
        let isForeground = Flag()
        t.use(
            RemoteTerminal.Link(
                open: { listener in
                    let i = streams.add(listener)
                    return try await streams.waitForAnswer(i)
                },
                foreground: { isForeground.value },
                hold: { _ in UUID() },
                release: { _ in },
                reportStream: { event in driver.sendStream(event) },
                subscribeReopen: { _, handler in driver.subscribeReopen(handler) },
                sendHistory: { id, kind, rawPage in driver.send(terminalID: id, kind: kind, rawPage: rawPage) },
                subscribeHistory: { _, onRequest, onUpdated in driver.subscribe(onRequest: onRequest, onUpdated: onUpdated) }),
            sessionId: "s-1",
            autoStart: true)

        // Created while Core is backgrounded: Core pauses without emitting reopen.
        #expect(t.ui.phase == .paused)
        #expect(streams.count == 0)

        // Returning to foreground drives Core's FOREGROUND lifecycle -> Core resumes
        // the background-attached terminal and emits TerminalReopenEffect automatically.
        isForeground.value = true
        driver.setForeground(true)
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("fg-live"))
        scheduler.drain()
        #expect(t.ui.phase == .live)
    }

    @Test func disposeReleasesLinkAndBreaksRetainCycle() {
        final class Token: Sendable {}
        weak var weakTerminal: RemoteTerminal?
        weak var weakToken: Token?
        do {
            let token = Token()
            weakToken = token
            let t = RemoteTerminal()
            weakTerminal = t
            let driver = CoreHistoryDriver()
            t.use(
                RemoteTerminal.Link(
                    open: { _ in
                        _ = token
                        throw CancellationError()
                    },
                    foreground: { false },
                    hold: { _ in UUID() },
                    release: { _ in },
                    reportStream: { event in driver.sendStream(event) },
                    subscribeReopen: { _, handler in driver.subscribeReopen(handler) },
                    sendHistory: { id, kind, rawPage in driver.send(terminalID: id, kind: kind, rawPage: rawPage) },
                    subscribeHistory: { _, onRequest, onUpdated in driver.subscribe(onRequest: onRequest, onUpdated: onUpdated) }
                ),
                sessionId: "s-dispose",
                autoStart: false
            )
            t.dispose()
        }
        #expect(weakTerminal == nil)
        #expect(weakToken == nil)
    }
}
