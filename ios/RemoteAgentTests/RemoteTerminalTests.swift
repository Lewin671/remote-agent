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

    private final class Flag: @unchecked Sendable {
        private let lock = NSLock()
        private var value: Bool
        init(_ initial: Bool = true) { self.value = initial }
        var on: Bool {
            get { lock.withLock { value } }
            set { lock.withLock { value = newValue } }
        }
    }

    private struct RecordedEvent: Equatable, Sendable {
        let kind: PBCoreTerminalStreamEventKind
        let opened: Bool
    }

    private final class CoreRecorder: @unchecked Sendable {
        private let lock = NSLock()
        private var events: [RecordedEvent] = []
        private var waiters: [(predicate: @Sendable ([RecordedEvent]) -> Bool, cont: CheckedContinuation<Void, Error>)] = []
        private var reopenHandler: (@MainActor @Sendable () -> Void)?

        var recorded: [RecordedEvent] {
            lock.withLock { events }
        }

        func append(_ kind: PBCoreTerminalStreamEventKind, _ opened: Bool) {
            let woken: [CheckedContinuation<Void, Error>] = lock.withLock {
                events.append(RecordedEvent(kind: kind, opened: opened))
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
        private var seq = 0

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

        func send(terminalID: String, kind: PBCoreTerminalHistoryEventKind, rawPage: Data?) {
            seq += 1
            let batch = try! core.dispatch(
                .with {
                    $0.randomIds = ["req-\(seq)", "req-\(seq)-b"]
                    $0.transport.terminalHistory = .with {
                        $0.terminalID = terminalID
                        $0.kind = kind
                        if let rawPage, !rawPage.isEmpty { $0.rawPage = rawPage }
                    }
                })
            for eff in batch.effects {
                switch eff.transport.effect {
                case .terminalHistorySendRequest(let req)?:
                    reqHandler?(req)
                case .terminalHistoryUpdated(let upd)?:
                    updHandler?(upd)
                default:
                    break
                }
            }
        }
    }

    private func plainLines(_ page: PBCoreTerminalHistoryParsedPage?) -> [String]? {
        page?.lines.map { $0.runs.map(\.text).joined() }
    }

    private func terminal(
        _ streams: Streams,
        scheduler: TestMainScheduler = TestMainScheduler(),
        online: Flag = Flag(),
        waiting: Flag = Flag(false),
        fail: String? = nil,
        recorder: CoreRecorder = CoreRecorder(),
        autoReopenOnClosed: Bool = false
    ) -> RemoteTerminal {
        let terminal = RemoteTerminal(scheduleMain: { delay, work in
            scheduler.schedule(delay, work)
        })
        let historyDriver = CoreHistoryDriver()
        streams.setHistoryDeliverer { page in
            historyDriver.send(terminalID: terminal.terminalId, kind: .pageReceived, rawPage: (try? page.serializedData()) ?? Data())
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
                online: { online.on },
                waiting: { waiting.on },
                hold: { _ in UUID() },
                release: { _ in },
                reportStream: { _, kind, opened in
                    recorder.append(kind, opened)
                    if autoReopenOnClosed && kind == .closed && opened {
                        scheduler.schedule(0) { recorder.triggerReopen() }
                    }
                },
                subscribeReopen: { _, handler in
                    recorder.setReopen(handler)
                    return { recorder.clearReopen() }
                },
                sendHistory: { id, kind, rawPage in
                    historyDriver.send(terminalID: id, kind: kind, rawPage: rawPage)
                },
                subscribeHistory: { _, onRequest, onUpdated in
                    historyDriver.subscribe(onRequest: onRequest, onUpdated: onUpdated)
                }))
        return terminal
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
        let streams = Streams(), scheduler = TestMainScheduler(), online = Flag()
        let terminal = terminal(streams, scheduler: scheduler, online: online, autoReopenOnClosed: true)
        defer { terminal.close() }
        terminal.connect()
        try await streams.waitForCount(1)
        await terminal.openTask?.value
        streams.listener(0).onFrame(snapshot("retained"))
        scheduler.drain()
        #expect(terminal.state == .live)
        terminal.send(Data("once".utf8))
        #expect(streams.sent.contains { $0.inputData == Data("once".utf8) })
        online.on = false; terminal.connectIfNeeded()
        #expect(terminal.state == .live && streams.count == 1)
        streams.listener(0).onFrame(output(" screen"))
        scheduler.drain()
        #expect(terminal.host.screenText == "retained screen")
        online.on = true; terminal.connectIfNeeded()
        #expect(streams.count == 1)
        streams.listener(0).onClose("closed")
        scheduler.drain()
        try await streams.waitForCount(2)
        await terminal.openTask?.value
        #expect(terminal.host.screenText == "retained screen")
        streams.listener(1).onFrame(snapshot("latest"))
        scheduler.drain()
        #expect(terminal.state == .live)
        #expect(streams.sent.filter { $0.inputData == Data("once".utf8) }.count == 1)
    }

    /// A pull down reads the record; the live screen keeps being written to behind the
    /// reader and never moves it, and a key leaves reading before it is sent
    /// (architecture §11 「回看历史」).
    @Test func aPullReadsTheRecordApartFromTheLiveScreenAndAKeyLeavesIt() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let t = terminal(streams, scheduler: scheduler)
        defer { t.close() }
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("live"))
        scheduler.drain()
        #expect(t.state == .live)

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
        // Output arrived while reading: the pill says so, and the live screen behind has it.
        #expect(t.hasNewOutput)
        #expect(t.host.screenText == "live output")
        #expect(t.state == .live)

        // A key leaves reading first, and then goes as it always did.
        t.send(Data("input".utf8))
        #expect(t.history.phase == .idle)
        try await streams.waitForSent { $0.last?.inputData == Data("input".utf8) }
        #expect(streams.sent.last?.inputData == Data("input".utf8))
    }

    /// Reading the record needs a live stream: before one there is nothing to capture.
    @Test func aPullWithoutALiveStreamDoesNothing() {
        let streams = Streams()
        let t = terminal(streams)
        t.readUp(40)
        #expect(t.history.phase == .idle && streams.sent.isEmpty)
    }

    /// A pull has to be worth something: an accidental small drag asks for nothing
    /// (client-v40 · 终端 · 「往上滑不会变成方向键发给 CLI」).
    @Test func aSmallPullIsNotAWishToRead() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let t = terminal(streams, scheduler: scheduler)
        defer { t.close() }
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("live"))
        scheduler.drain()
        #expect(t.state == .live)
        try await streams.waitForSent { $0.contains { $0.resizeFit == true } }
        let before = streams.sent.count
        t.readUp(RemoteTerminal.readPull - 1)
        #expect(t.history.phase == .idle && streams.sent.count == before)
        t.readUp(RemoteTerminal.readPull)
        try await streams.waitForSent { $0.count == before + 1 }
        #expect(t.history.phase == .opening && streams.sent.count == before + 1)
    }

    /// A first page that failed does not open the reader: the live screen and its toolbar
    /// stay, a key clears it before going, and the next pull up is the retry.
    @Test func aFailedFirstPageStaysLiveAndAKeyOrAnotherPullClearsIt() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let t = terminal(streams, scheduler: scheduler)
        defer { t.close() }
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("live"))
        scheduler.drain()
        #expect(t.state == .live)

        t.readUp(40)
        try await streams.waitForSent { $0.last?.historyRequest?.requestId.isEmpty == false }
        let first = try #require(streams.sent.last?.historyRequest)
        streams.deliverHistory(
            .with {
                $0.requestID = first.requestId
                $0.error = "cannot capture terminal history; retry"
            })
        try await awaitObservable("openingFailed") { t.history.phase == .openingFailed }
        #expect(
            !t.history.open && t.history.opening && t.history.canRetry
                && t.state == .live)
        // The live screen behind the line is untouched.
        #expect(t.host.screenText == "live")

        // A key-bar key clears it first, and then goes as it always did.
        t.send(Data("x".utf8))
        #expect(t.history.phase == .idle && !t.history.opening)
        try await streams.waitForSent { $0.last?.inputData == Data("x".utf8) }
        #expect(streams.sent.last?.inputData == Data("x".utf8))

        // The 键盘 key does the same before it acts.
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

        // Another pull up asks for the capture again, with no cursor.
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
        let streams = Streams(), scheduler = TestMainScheduler(), online = Flag()
        let t = terminal(streams, scheduler: scheduler, online: online)
        defer { t.close() }
        #expect(t.state == .connecting)
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("one"))
        streams.listener(0).onFrame(output("\r\ntwo"))
        scheduler.drain()
        #expect(t.state == .live)
        #expect(t.size == TerminalSize(80, 24))
        #expect(t.host.screenText == "one\ntwo")
        online.on = false
        streams.listener(0).onClose("终端连接断开")
        scheduler.drain()
        #expect(t.state == .closed(L10n.errorsTerminalConnectionDropped()))
        // The last picture stays under the notice.
        #expect(t.host.screenText == "one\ntwo")
    }

    /// architecture §11 「积压」: more than the screen keeps up with ends the stream, and Core's reopen opens another from a snapshot.
    @Test func aBacklogReopensTheStreamInsteadOfSkippingBytes() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let t = terminal(streams, scheduler: scheduler, autoReopenOnClosed: true)
        defer { t.close() }
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        let old = streams.listener(0)
        old.onFrame(snapshot("before"))
        scheduler.drain()
        #expect(t.state == .live)
        // All at once, before the main thread gets to look.
        let chunk = PBTerminalDeliveredFrame.with { $0.output = Data(repeating: 0x78, count: 64 * 1024) }
        for _ in 0..<40 { old.onFrame(chunk) }
        scheduler.drain()
        try await streams.waitForCount(2)
        await t.openTask?.value
        #expect(streams.count == 2)
        #expect(t.state == .connecting)
        // What the old stream still delivers changes nothing.
        old.onFrame(snapshot("stale"))
        old.onClose("late")
        scheduler.drain()
        #expect(t.state == .connecting)
        #expect(!t.host.screenText.contains("stale"))
        streams.listener(1).onFrame(snapshot("fresh"))
        scheduler.drain()
        #expect(t.state == .live)
        #expect(t.host.screenText == "fresh")
        #expect(streams.count == 2)
    }

    @Test func closingStopsListeningAndWithoutTheServerNothingOpens() async throws {
        let streams = Streams(), scheduler = TestMainScheduler(), online = Flag()
        let t = terminal(streams, scheduler: scheduler, online: online)
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("shown"))
        scheduler.drain()
        #expect(t.state == .live)
        t.close()
        #expect(t.state == .closed(RemoteTerminal.paused))
        streams.listener(0).onFrame(output(" more"))
        streams.listener(0).onClose("late")
        scheduler.drain()
        #expect(t.state == .closed(RemoteTerminal.paused))
        #expect(t.host.screenText == "shown")
        online.on = false
        t.connect()
        scheduler.drain()
        #expect(streams.count == 1)
        #expect(t.state == .closed(RemoteTerminal.paused))
    }

    @Test func aStreamThatCannotOpenSaysWhy() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let t = terminal(streams, scheduler: scheduler, fail: "连不上终端")
        t.connect()
        await t.openTask?.value
        scheduler.drain()
        #expect(t.state == .closed(L10n.errorsCannotConnectToTerminal()))
    }

    /// A picture can come before the opening command answers: it is shown, but the terminal is not live, so
    /// the pane offers no keys that would go nowhere, and no fit is claimed.
    @Test func theTerminalIsLiveOnceItHasAPictureAndCanSend() async throws {
        let streams = Streams(answers: false), scheduler = TestMainScheduler()
        let t = terminal(streams, scheduler: scheduler)
        defer { t.close() }
        t.connect()
        try await streams.waitForCount(1)
        streams.listener(0).onFrame(snapshot("x"))
        scheduler.drain()
        #expect(t.host.screenText == "x")
        #expect(t.state == .connecting)
        t.send(Data("ls".utf8))
        t.toggleFit()
        #expect(!t.fitted && streams.sent.isEmpty)
        // The command answered: live, fitted on its own, and what is typed goes out.
        streams.answer(0)
        await t.openTask?.value
        scheduler.drain()
        #expect(t.state == .live)
        try await streams.waitForSent { !$0.isEmpty }
        #expect(t.fitted && streams.sent.compactMap(\.resizeFit) == [true])
        t.send(Data("ls".utf8))
        try await streams.waitForSent { $0.last?.inputData == Data("ls".utf8) }
        #expect(streams.sent.last?.inputData == Data("ls".utf8))
    }

    /// The other order: the command answers first, and nothing is typed into a screen that shows nothing yet.
    @Test func anOpenStreamWithoutAPictureIsNotLiveYet() async throws {
        let streams = Streams(answers: false), scheduler = TestMainScheduler()
        let t = terminal(streams, scheduler: scheduler)
        defer { t.close() }
        t.connect()
        try await streams.waitForCount(1)
        streams.answer(0)
        await t.openTask?.value
        scheduler.drain()
        #expect(t.state == .connecting)
        streams.listener(0).onFrame(snapshot("x"))
        scheduler.drain()
        #expect(t.state == .live && t.fitted)
    }

    /// The daemon says why it ends a stream and then hangs up: what the connection's end says does not replace it.
    @Test func theDaemonsReasonForClosingStays() async throws {
        let streams = Streams(), scheduler = TestMainScheduler(), online = Flag()
        let t = terminal(streams, scheduler: scheduler, online: online)
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("x"))
        online.on = false
        streams.listener(0).onFrame(.with { $0.closed = "cannot read the screen" })
        streams.listener(0).onClose("终端连接断开")
        scheduler.drain()
        #expect(t.state == .closed("cannot read the screen"))
        // A stream that just ends says what the connection says.
        online.on = true
        t.connect()
        try await streams.waitForCount(2)
        await t.openTask?.value
        online.on = false
        streams.listener(1).onClose("终端连接断开")
        scheduler.drain()
        #expect(t.state == .closed(L10n.errorsTerminalConnectionDropped()))
    }

    @Test func terminalEmitsCoreStreamEventsAndReopensOnlyWhenActiveAndOnline() async throws {
        let streams = Streams(), scheduler = TestMainScheduler(), online = Flag()
        let recorder = CoreRecorder()
        let t = terminal(streams, scheduler: scheduler, online: online, recorder: recorder)

        t.connect()
        #expect(recorder.recorded.last == RecordedEvent(kind: .manualReconnect, opened: false))
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("s0"))
        scheduler.drain()
        #expect(t.state == .live)
        #expect(recorder.recorded.last == RecordedEvent(kind: .live, opened: true))

        // A close on a previously live stream emits `.closed(opened: true)` and waits for Core's reopen signal.
        streams.listener(0).onClose("c0")
        scheduler.drain()
        try await recorder.waitFor { $0.last == RecordedEvent(kind: .closed, opened: true) }
        #expect(streams.count == 1)

        // Core's reopen callback opens a new stream while active and online.
        recorder.triggerReopen()
        try await streams.waitForCount(2)
        await t.openTask?.value
        streams.listener(1).onFrame(snapshot("s1"))
        scheduler.drain()
        #expect(t.state == .live)

        // Explicit close emits `.disposed` and suppresses later Core reopen signals until connect/connectIfNeeded.
        t.close()
        #expect(recorder.recorded.last == RecordedEvent(kind: .disposed, opened: false))
        recorder.triggerReopen()
        scheduler.drain()
        #expect(streams.count == 2)

        // Coming back online calls `connectIfNeeded`, reactivating and opening a fresh stream.
        t.connectIfNeeded()
        try await streams.waitForCount(3)
        t.close()
    }

    @Test func openFailureReportsUnopenedCloseAndDoesNotAutoSpin() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let recorder = CoreRecorder()
        let t = terminal(streams, scheduler: scheduler, fail: "连不上终端", recorder: recorder)

        t.connect()
        await t.openTask?.value
        scheduler.drain()
        #expect(t.state != .connecting)
        #expect(recorder.recorded.contains { $0 == RecordedEvent(kind: .manualReconnect, opened: false) })
        #expect(recorder.recorded.last == RecordedEvent(kind: .closed, opened: false))

        // Calling connectIfNeeded while still active and in `.closed` waits for Core rather than re-opening immediately.
        t.connectIfNeeded()
        scheduler.drain()
        #expect(streams.count == 1)
    }

    @Test func offlineReopenSignalDeactivatesAndAllowsConnectIfNeededWhenOnline() async throws {
        let streams = Streams(), scheduler = TestMainScheduler(), online = Flag()
        let recorder = CoreRecorder()
        let t = terminal(streams, scheduler: scheduler, online: online, recorder: recorder)

        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("s0"))
        scheduler.drain()
        #expect(t.state == .live)

        online.on = false
        streams.listener(0).onClose("c0")
        scheduler.drain()
        #expect(t.state.isClosed)

        // A reopen signal arriving before peer readiness must transition to disposed/inactive so `connectIfNeeded` works later.
        recorder.triggerReopen()
        scheduler.drain()
        try await recorder.waitFor { $0.last == RecordedEvent(kind: .disposed, opened: false) }

        online.on = true
        t.connectIfNeeded()
        try await streams.waitForCount(2)
        t.close()
    }

    /// RECOVERING keeps the open stream in `.connecting` and blocks input; RECONCILED restores `.live`
    /// on the same stream. When neither online nor waiting, RECOVERING closes the stream.
    @Test func recoveringShowsConnectingBlocksInputAndReconciledRestoresLiveOnSameStream() async throws {
        let streams = Streams(), scheduler = TestMainScheduler(), online = Flag(), waiting = Flag(false)
        let t = terminal(streams, scheduler: scheduler, online: online, waiting: waiting)
        defer { t.close() }

        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("ready"))
        scheduler.drain()
        #expect(t.state == .live)
        try await streams.waitForSent { $0.contains { $0.resizeFit == true } }
        let before = streams.sent.count

        // Entering RECOVERING while online keeps the stream, switches to `.connecting`, and blocks input/history/fit.
        streams.listener(0).onRecovering()
        scheduler.drain()
        #expect(t.state == .connecting)
        #expect(streams.count == 1)
        t.send(Data("blocked".utf8))
        t.readUp(40)
        t.toggleFit()
        #expect(t.history.phase == .idle)
        #expect(streams.sent.count == before)

        // RECONCILED restores `.live` on the same stream and re-enables input.
        streams.listener(0).onReconciled()
        scheduler.drain()
        #expect(t.state == .live)
        #expect(streams.count == 1)
        t.send(Data("ok".utf8))
        try await streams.waitForSent { $0.last?.inputData == Data("ok".utf8) }
        #expect(streams.sent.last?.inputData == Data("ok".utf8))

        // RECOVERING during grace (`!online && waiting`) also keeps the stream in `.connecting`.
        online.on = false
        waiting.on = true
        streams.listener(0).onRecovering()
        scheduler.drain()
        #expect(t.state == .connecting)
        #expect(streams.count == 1)
        streams.listener(0).onReconciled()
        scheduler.drain()
        #expect(t.state == .live)

        // RECOVERING when offline and outside grace (`!online && !waiting`) closes the stream.
        online.on = false
        waiting.on = false
        streams.listener(0).onRecovering()
        scheduler.drain()
        #expect(t.state == .closed(L10n.errorsTerminalConnectionDropped()))
        #expect(streams.count == 1)
    }

    @Test func recoveringBeforeOpenSettleHoldsConnectingUntilReconciled() async throws {
        let streams = Streams(answers: false), scheduler = TestMainScheduler()
        let t = terminal(streams, scheduler: scheduler)
        defer { t.close() }

        t.connect()
        try await streams.waitForCount(1)
        streams.listener(0).onFrame(snapshot("snap"))
        streams.listener(0).onRecovering()
        scheduler.drain()
        streams.answer(0)
        await t.openTask?.value
        scheduler.drain()
        #expect(t.state == .connecting)
        t.send(Data("blocked".utf8))
        #expect(streams.sent.isEmpty)

        streams.listener(0).onReconciled()
        scheduler.drain()
        #expect(t.state == .live)
        t.send(Data("after".utf8))
        try await streams.waitForSent { $0.last?.inputData == Data("after".utf8) }
    }

    /// Going offline (`!online && !waiting`) must preserve `.confirmRebuild` without closing the
    /// underlying stream or emitting `.disposed`, and coming back online must keep the card until
    /// the user confirms rebuild or explicitly closes it.
    @Test func offlineDisconnectPreservesConfirmRebuildCardUntilUserActs() async throws {
        for kind in [TermConfirmKind.input, .restart] {
            let streams = Streams(), scheduler = TestMainScheduler(), online = Flag(), waiting = Flag(false)
            let recorder = CoreRecorder()
            let t = terminal(streams, scheduler: scheduler, online: online, waiting: waiting, recorder: recorder)
            defer { t.close() }

            t.connect()
            try await streams.waitForCount(1)
            await t.openTask?.value
            streams.listener(0).onFrame(snapshot("ready"))
            scheduler.drain()
            #expect(t.state == .live)

            streams.listener(0).onConfirmRebuild(kind)
            scheduler.drain()
            #expect(t.state == .confirmRebuild(kind))

            let eventsBefore = recorder.recorded
            online.on = false
            waiting.on = false
            t.handleOffline()
            scheduler.drain()

            #expect(t.state == .confirmRebuild(kind))
            #expect(streams.closedConns == 0)
            #expect(recorder.recorded == eventsBefore)

            // Returning online must keep the confirm card intact and allow confirmRebuild to reach Core.
            online.on = true
            t.connectIfNeeded()
            scheduler.drain()
            #expect(t.state == .confirmRebuild(kind))
            #expect(streams.count == 1)

            t.confirmRebuild()
            #expect(streams.confirmRebuilds == 1)

            // Explicit close from confirm does dispose the stream.
            t.closeFromConfirm()
            #expect(t.state == .closed(RemoteTerminal.paused))
            #expect(streams.closedConns == 1)
            #expect(recorder.recorded.last == RecordedEvent(kind: .disposed, opened: false))
        }
    }

    /// Secondary UI queue overflow reports the backlog overflow message rather than generic dropped.
    @Test func terminalFramesOverflowReportsBacklogReason() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let t = terminal(streams, scheduler: scheduler, autoReopenOnClosed: false)
        defer { t.close() }

        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("before"))
        scheduler.drain()
        #expect(t.state == .live)

        let chunk = PBTerminalDeliveredFrame.with { $0.output = Data(repeating: 0x78, count: 64 * 1024) }
        for _ in 0..<40 { streams.listener(0).onFrame(chunk) }
        scheduler.drain()
        #expect(t.state == .closed(L10n.errorsTerminalOutputBacklogReconnectForTheLatestDisplay()))
    }

    @Test func unsentInputDraftsSurviveRebuildConcatenateUTF8AndClearOnDismissOrLeave() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let t = terminal(streams, scheduler: scheduler, autoReopenOnClosed: false)
        defer { t.close() }

        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("ready"))
        scheduler.drain()
        #expect(t.state == .live)

        // Split multi-byte UTF-8 character '你' across two chunks to verify byte concatenation before decoding.
        let full = "echo 你好\n"
        let raw = Data(full.utf8)
        let chunk1 = raw.prefix(6)
        let chunk2 = raw.dropFirst(6)

        // Drafts delivered with rebuild must survive the automatic replacement stream open.
        streams.listener(0).onUnsentInputDrafts([Data(chunk1), Data(chunk2)])
        streams.listener(0).onRebuildConfirmed()
        scheduler.drain()
        try await streams.waitForCount(2)
        await t.openTask?.value

        let draft = try #require(t.unsentDraft)
        #expect(draft.byteCount == raw.count)
        #expect(draft.text == full)
        #expect(!draft.description.contains("你好"))

        // Copy places the concatenated UTF-8 text on the pasteboard.
        let pb = UIPasteboard.withUniqueName()
        #expect(t.copyUnsentDraft(to: pb))
        #expect(pb.string == full)

        // Dismissing hides the draft.
        t.dismissUnsentDraft()
        #expect(t.unsentDraft == nil)

        // Drafts delivered on close remain visible until user reconnects or leaves.
        streams.listener(1).onUnsentInputDrafts([Data("tail\n".utf8)])
        streams.listener(1).onClose("dropped")
        scheduler.drain()
        #expect(t.unsentDraft?.text == "tail\n")
        #expect(t.unsentDraft?.byteCount == 5)

        t.connect()
        #expect(t.unsentDraft == nil)
    }

    @Test func snapshotWhileReadingMarksHasNewOutput() async throws {
        let streams = Streams(), scheduler = TestMainScheduler()
        let t = terminal(streams, scheduler: scheduler)
        defer { t.close() }
        t.connect()
        try await streams.waitForCount(1)
        await t.openTask?.value
        streams.listener(0).onFrame(snapshot("live"))
        scheduler.drain()
        #expect(t.state == .live)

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
}
