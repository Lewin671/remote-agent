// A session's terminal: SwiftTerm's emulator fed by the remote byte stream
// (architecture §11; Android's term/RemoteTerminal.kt). The emulator keeps
// the tmux window's size; the keyboard, rotation and the view's own size
// never change it. Only "fit" resizes the tmux window, and each connection
// fits once on its own. Non-hot-path UI state lives in clientcore.
//
// Nothing of the stream is logged: not its bytes, not what is typed.
import CoreGraphics
import Foundation
import Observation
import RACore
import RAProto
import UIKit
import UniformTypeIdentifiers
import os

struct TerminalUiState: Equatable, CustomStringConvertible {
    var hasUi = false, phase = PBCoreTerminalUiPhase.connecting, online = false, waiting = false, frameReceived = false
    var fitted = false, resizedElsewhere = false, actionEnabled = false, detailsOpen = false
    var toolbarText: PBCoreText? = nil, fitButtonLabel: PBCoreText? = nil
    var statusTitle: PBCoreText? = nil, statusMessage: PBCoreText? = nil
    var detailsText: PBCoreText? = nil, detailsToggleLabel: PBCoreText? = nil
    var unsentDraftNotice: PBCoreText? = nil, unsentDraftText = ""
    var description: String { String(describing: phase) }
}

/// Read-only history and non-hot-path UI state driven by clientcore (`PBCoreTerminalHistoryUpdatedEffect`).
struct TerminalHistoryState: Equatable {
    var phase: PBCoreTerminalHistoryPhase = .idle
    var status: PBCoreTerminalHistoryStatus = .none
    var statusText: PBCoreText? = nil
    var canRetry: Bool = false
    var canLoadEarlier: Bool = false
    var pages: [PBCoreTerminalHistoryParsedPage] = []
    var ui = TerminalUiState()

    var reading: Bool { phase != .idle }
    var open: Bool { phase == .open }
    var opening: Bool { phase == .opening || phase == .openingFailed }

    mutating func apply(_ upd: PBCoreTerminalHistoryUpdatedEffect) {
        if upd.resetPages { pages = [] }
        if upd.hasAddedPage { pages.insert(upd.addedPage, at: 0) }
        phase = upd.phase; status = upd.status
        statusText = upd.hasStatusText ? upd.statusText : nil
        canRetry = upd.canRetry; canLoadEarlier = upd.canLoadEarlier
        guard upd.hasUi else { return }
        let u = upd.ui
        ui = TerminalUiState(
            hasUi: true,
            phase: u.phase,
            online: u.online,
            waiting: u.waiting,
            frameReceived: u.frameReceived,
            fitted: u.fitted,
            resizedElsewhere: u.resizedElsewhere,
            actionEnabled: u.actionEnabled,
            detailsOpen: u.detailsOpen,
            toolbarText: u.hasToolbarText ? u.toolbarText : nil,
            fitButtonLabel: u.hasFitButtonLabel ? u.fitButtonLabel : nil,
            statusTitle: u.hasStatusTitle ? u.statusTitle : nil,
            statusMessage: u.hasStatusMessage ? u.statusMessage : nil,
            detailsText: u.hasDetailsText ? u.detailsText : nil,
            detailsToggleLabel: u.hasDetailsToggleLabel ? u.detailsToggleLabel : nil,
            unsentDraftNotice: u.hasUnsentDraftNotice ? u.unsentDraftNotice : nil,
            unsentDraftText: u.unsentDraftText
        )
    }
}

@MainActor
@Observable
final class RemoteTerminal {
    /// What the pane needs of the app: the session's stream, foreground state,
    /// and where open terminals are kept so that the background closes them (`AppModel.holdTerminal`).
    struct Link {
        var open: @Sendable (any TermListener) async throws -> TermConn
        var foreground: @MainActor () -> Bool = { true }
        var hold: @MainActor (TermConn) -> UUID
        var release: @MainActor (UUID) -> Void
        var reportStream: @MainActor (PBCoreTerminalStreamEvent) -> Void = { _ in }
        var subscribeReopen: @MainActor (String, @escaping @MainActor @Sendable () -> Void) -> () -> Void = { _, _ in {} }
        var sendHistory: @MainActor (String, PBCoreTerminalHistoryEventKind, Data?) -> Void = { _, _, _ in }
        var subscribeHistory: @MainActor (
            String,
            @escaping @MainActor @Sendable (PBCoreTerminalHistorySendRequestEffect) -> Void,
            @escaping @MainActor @Sendable (PBCoreTerminalHistoryUpdatedEffect) -> Void
        ) -> () -> Void = { _, _, _ in {} }
    }

    private nonisolated static let frameInterval = 0.033

    private(set) var history = TerminalHistoryState()
    var ui: TerminalUiState { history.ui }
    /// Output has arrived since reading began; kept local so live streaming never crosses into Core.
    private(set) var hasNewOutput = false
    /// How far the screen was pulled when reading was asked for: where the reader opens.
    private(set) var entryPull: CGFloat = 0

    /// How far the live screen has to be pulled before the record is read.
    static let readPull: CGFloat = 12

    private var isLive: Bool { conn != nil && pictured && !recovering && !confirming && liveNotified }

    private func sendStream(_ configure: (inout PBCoreTerminalStreamEvent) -> Void) {
        var ev = PBCoreTerminalStreamEvent()
        ev.terminalID = terminalId
        configure(&ev)
        link?.reportStream(ev)
    }

    private func sendUi(_ op: PBCoreTerminalUiOp, _ configure: (inout PBCoreTerminalStreamEvent) -> Void = { _ in }) {
        sendStream {
            $0.uiOp = op
            configure(&$0)
        }
    }

    func readUp(_ distance: CGFloat) {
        guard distance >= Self.readPull, isLive else { return }
        if history.phase == .opening {
            entryPull = max(entryPull, distance)
            return
        }
        if history.phase == .openingFailed {
            entryPull = max(0, distance)
            hasNewOutput = false
            link?.sendHistory(terminalId, .retry, nil)
            return
        }
        guard history.phase == .idle else { return }
        host.hideKeyboard()
        entryPull = max(0, distance)
        hasNewOutput = false
        link?.sendHistory(terminalId, .open, nil)
    }

    func loadEarlier() {
        guard isLive else { return }
        link?.sendHistory(terminalId, .loadEarlier, nil)
    }

    func retryHistory() {
        guard isLive else { return }
        link?.sendHistory(terminalId, .retry, nil)
    }

    func leaveReading() {
        hasNewOutput = false
        entryPull = 0
        link?.sendHistory(terminalId, .close, nil)
    }

    private func historyRequest(_ id: String, _ cursor: String) {
        conn?.sendHistory(requestId: id, cursor: cursor)
    }

    /// The tmux window's size, from the latest snapshot.
    private(set) var size = TerminalSize(0, 0)
    /// The phone's keyboard is up.
    private(set) var keyboard = false

    /// The screen, made when first shown.
    @ObservationIgnored private(set) lazy var host: TerminalHostView = {
        let host = TerminalHostView()
        host.onInput = { [weak self] in self?.send($0) }
        host.onCapacity = { [weak self] in self?.roomChanged($0) }
        host.onKeyboard = { [weak self] in self?.keyboard = $0 }
        host.onReadUp = { [weak self] in self?.readUp($0) }
        return host
    }()

    let terminalId = UUID().uuidString
    @ObservationIgnored private var link: Link?
    @ObservationIgnored private var fitSize = TerminalSize(0, 0)
    @ObservationIgnored private var conn: TermConn?
    @ObservationIgnored private var pictured = false
    @ObservationIgnored private var frameSeen = false
    @ObservationIgnored private var streamCloseReason = OSAllocatedUnfairLock<PBTerminalStateReason>(initialState: .unspecified)
    @ObservationIgnored private var recovering = false
    @ObservationIgnored private var confirming = false
    @ObservationIgnored private var held: UUID?
    @ObservationIgnored private var job: Task<Void, Never>?
    @ObservationIgnored private var jobGen = 0
    @ObservationIgnored private var generation = 0
    @ObservationIgnored private var active = false
    @ObservationIgnored private var liveNotified = false
    @ObservationIgnored private var reopenCancel: (() -> Void)?
    @ObservationIgnored private var historyCancel: (() -> Void)?
    @ObservationIgnored private var autoFit = false
    @ObservationIgnored private var released = false
    @ObservationIgnored private var frames = TerminalFrames()

    typealias MainScheduler = @Sendable (_ delay: TimeInterval, _ work: @escaping @MainActor @Sendable () -> Void) -> Void

    @ObservationIgnored private let scheduleMain: MainScheduler

    init(
        scheduleMain: @escaping MainScheduler = { delay, work in
            DispatchQueue.main.asyncAfter(deadline: .now() + delay) { MainActor.assumeIsolated(work) }
        }
    ) {
        self.scheduleMain = scheduleMain
    }

    #if DEBUG
    var openTask: Task<Void, Never>? { job }
    #endif

    func use(_ link: Link, sessionId: String = "", autoStart: Bool = false) {
        reopenCancel?()
        historyCancel?()
        self.link = link
        self.active = autoStart
        reopenCancel = link.subscribeReopen(terminalId) { [weak self] in
            guard let self, self.active, self.conn == nil else { return }
            self.openAttempt()
        }
        historyCancel = link.subscribeHistory(
            terminalId,
            { [weak self] req in self?.historyRequest(req.requestID, req.cursor) },
            { [weak self] upd in
                guard let self else { return }
                self.history.apply(upd)
                if self.history.phase == .idle {
                    self.entryPull = 0
                    self.hasNewOutput = false
                }
            })
        sendUi(.attach) { $0.sessionID = sessionId }
        if !autoStart && !link.foreground() {
            sendUi(.paused)
        }
    }

    private func isTerminalClosedPhase(_ phase: PBCoreTerminalUiPhase) -> Bool {
        phase == .failed || phase == .ended || phase == .waitingMachine || phase == .paused
    }

    /// Resumes from background `.paused` by delegating to Core (`.resume`).
    /// Never self-opens during `.connecting`/`.reconnecting`/`.waitingMachine` so Core
    /// remains the single authority for reopen backoff, stability window, and budget.
    func connectIfNeeded() {
        guard !confirming, ui.phase == .paused else { return }
        guard conn == nil && job == nil else { return }
        active = true
        sendUi(.resume)
    }

    func receiveUnsentInputDrafts(_ drafts: [Data]) {
        guard drafts.contains(where: { !$0.isEmpty }) else { return }
        sendUi(.drafts) { $0.unsentDrafts = drafts }
    }

    @discardableResult
    func copyUnsentDraft(to pasteboard: UIPasteboard = .general) -> Bool {
        let text = ui.unsentDraftText
        guard !text.isEmpty else { return false }
        pasteboard.setItems([[UTType.plainText.identifier: text]], options: [.localOnly: true])
        return true
    }

    func dismissUnsentDraft() {
        sendUi(.drafts)
    }

    func toggleDetails() {
        sendUi(.toggleDetails)
    }

    func connect() {
        active = true
        recovering = false
        confirming = false
        liveNotified = false
        generation += 1
        frames.close()
        job?.cancel()
        job = nil
        drop()
        sendStream { $0.kind = .manualReconnect }
    }

    private func openAttempt() {
        leaveReading()
        guard let link else { return }
        guard link.foreground() else {
            close()
            return
        }
        if ui.hasUi && (!ui.online || ui.phase == .ended) {
            return
        }
        job?.cancel()
        job = nil
        drop()
        generation += 1
        let gen = generation
        frames.close()
        let queue = TerminalFrames()
        frames = queue
        pictured = false
        let closeReasonBox = OSAllocatedUnfairLock<PBTerminalStateReason>(initialState: .unspecified)
        streamCloseReason = closeReasonBox
        recovering = false
        confirming = false
        liveNotified = false
        autoFit = !released
        sendUi(.connecting)
        let schedule = self.scheduleMain
        let listener = Listener(
            queue: queue,
            wake: { [weak self] offer in
                switch offer {
                case .schedule: schedule(Self.frameInterval) { self?.flush(gen, queue) }
                case .overflow: schedule(0) {
                    if let self, gen == self.generation {
                        self.closeDisconnected(
                            reason: "errors.terminal_output_backlog_reconnect_for_the_latest_display",
                            isKey: true,
                            closeReason: .outputBacklog
                        )
                    }
                }
                case .queued, .closed: break
                }
            },
            onCloseReason: { cr in
                if cr != .unspecified {
                    closeReasonBox.withLock { $0 = cr }
                }
            },
            onConfirm: { [weak self] kind in
                schedule(0) {
                    if let self, gen == self.generation, !self.isTerminalClosedPhase(self.ui.phase) {
                        self.recovering = false
                        self.confirming = true
                        self.sendUi(kind == .restart ? .confirmRestart : .confirmInput)
                    }
                }
            },
            onRebuild: { [weak self] in
                schedule(0) {
                    if let self, gen == self.generation, self.active {
                        self.confirming = false
                        self.openAttempt()
                    }
                }
            },
            onRecovering: { [weak self] in
                schedule(0) {
                    guard let self, gen == self.generation, !self.confirming, !self.isTerminalClosedPhase(self.ui.phase) else { return }
                    self.recovering = true
                    if !self.ui.online && !self.ui.waiting {
                        self.closeDisconnected()
                    } else if self.ui.phase == .live || self.liveNotified {
                        self.sendUi(.recovering)
                    }
                }
            },
            onReconciled: { [weak self] in
                schedule(0) {
                    guard let self, gen == self.generation, !self.confirming, !self.isTerminalClosedPhase(self.ui.phase) else { return }
                    self.recovering = false
                    self.liveNotified = false
                    self.goLive()
                }
            },
            onUnsentDrafts: { [weak self] drafts in
                schedule(0) {
                    if let self, gen == self.generation {
                        self.receiveUnsentInputDrafts(drafts)
                    }
                }
            }
        )
        jobGen = gen
        job = Task { [weak self] in
            do {
                let opened = try await link.open(listener)
                guard let self, gen == self.generation else {
                    if let self, self.jobGen == gen { self.job = nil }
                    opened.close()
                    return
                }
                self.job = nil
                self.conn = opened
                self.held = link.hold(opened)
                self.goLive()
            } catch {
                guard let self, gen == self.generation else {
                    if let self, self.jobGen == gen { self.job = nil }
                    return
                }
                self.job = nil
                let cr = (error as? TerminalOpenError)?.reason ?? .unspecified
                let framed = self.frameSeen || self.pictured
                self.sendStream {
                    $0.kind = .closed
                    $0.reason = errorText(error)
                    $0.closeReason = cr
                    $0.frameReceived = framed
                }
            }
        }
    }

    private func flush(_ gen: Int, _ queue: TerminalFrames) {
        guard gen == generation else { return }
        let (batch, more) = queue.drain()
        for step in terminalSteps(batch) {
            guard gen == generation else { break }
            apply(step)
        }
        if more && gen == generation { scheduleMain(Self.frameInterval) { [weak self] in self?.flush(gen, queue) } }
    }

    private func apply(_ step: TerminalStep) {
        switch step {
        case .snapshot(let cols, let rows, let data):
            recovering = false
            if history.reading { hasNewOutput = true }
            host.snapshot(cols: cols, rows: rows, data: data)
            size = TerminalSize(cols, rows)
            sendUi(.snapshotDims) { $0.cols = Int32(cols); $0.rows = Int32(rows) }
            pictured = true
            frameSeen = true
            goLive()
        case .output(let data):
            if history.reading { hasNewOutput = true }
            host.append(data)
        case .closed(let reason):
            recovering = false
            link?.sendHistory(terminalId, .disconnected, nil)
            if isTerminalClosedPhase(ui.phase) { return }
            let opened = conn != nil || liveNotified
            let framed = frameSeen || pictured
            let cr = streamCloseReason.withLock { $0 }
            liveNotified = false
            generation += 1
            frames.close()
            job?.cancel()
            job = nil
            drop()
            let isKey = reason.isEmpty
            let str = isKey ? "terminal.android_closed" : reason
            if opened && ui.online {
                let gen = generation
                scheduleMain(0) { [weak self] in
                    guard let self, gen == self.generation else { return }
                    self.sendStream {
                        $0.kind = .closed
                        $0.opened = true
                        $0.reason = str
                        $0.reasonIsKey = isKey
                        $0.closeReason = cr
                        $0.frameReceived = framed
                    }
                }
            } else {
                sendStream {
                    $0.kind = .closed
                    $0.opened = opened
                    $0.reason = str
                    $0.reasonIsKey = isKey
                    $0.closeReason = cr
                    $0.frameReceived = framed
                }
            }
        }
    }

    private func goLive() {
        guard pictured, conn != nil, !recovering, !confirming else { return }
        if !liveNotified {
            liveNotified = true
            sendStream { $0.kind = .live; $0.opened = true; $0.frameReceived = true }
        }
        fitOnOpen()
    }

    private func closeDisconnected(
        reason: String = "errors.terminal_connection_dropped",
        isKey: Bool = true,
        closeReason: PBTerminalStateReason = .dropped,
        force: Bool = false
    ) {
        guard force || (!confirming && ui.phase != .confirmRebuild) else { return }
        if isTerminalClosedPhase(ui.phase) && conn == nil && job == nil { return }
        let wasOpened = conn != nil || liveNotified
        let framed = frameSeen || pictured
        recovering = false
        liveNotified = false
        generation += 1
        frames.close()
        job?.cancel()
        job = nil
        link?.sendHistory(terminalId, .disconnected, nil)
        drop()
        sendStream {
            $0.kind = .closed
            $0.opened = wasOpened
            $0.reason = reason
            $0.reasonIsKey = isKey
            $0.closeReason = closeReason
            $0.frameReceived = framed
        }
    }

    func send(_ data: Data) {
        guard isLive, let conn else { return }
        leaveReading()
        conn.sendInput(data)
    }

    func send(_ key: TerminalKey) {
        send(Data(terminalKeySequence(key, appCursor: host.appCursor).utf8))
    }

    func toggleFit() {
        guard isLive, let conn else { return }
        if ui.fitted {
            conn.sendResize(cols: 0, rows: 0, fit: false)
            sendUi(.fit)
            released = true
        } else {
            released = false
            fitToScreen()
        }
    }

    func setFont(_ points: Int) {
        host.preferred = points
        if ui.fitted { fitToScreen() }
    }

    private func roomChanged(_ room: TerminalSize) {
        fitSize = room
        if autoFit { Task { self.fitOnOpen() } }
    }

    private func fitOnOpen() {
        if autoFit && fitToScreen() { autoFit = false }
    }

    @discardableResult
    private func fitToScreen() -> Bool {
        guard isLive, let conn else { return false }
        if fitSize.cols < 20 || fitSize.rows < 5 { return false }
        conn.sendResize(cols: Int32(fitSize.cols), rows: Int32(fitSize.rows), fit: true)
        sendUi(.fit) { $0.cols = Int32(fitSize.cols); $0.rows = Int32(fitSize.rows) }
        return true
    }

    func confirmRebuild() {
        confirming = false
        dismissUnsentDraft()
        conn?.confirmRebuild()
    }

    func closeFromConfirm() {
        confirming = false
        dismissUnsentDraft()
        closeDisconnected(
            reason: "errors.terminal_connection_canceled",
            isKey: true,
            closeReason: .canceled,
            force: true
        )
    }

    func handleOffline() {
        closeDisconnected()
    }

    private func stopTransport() {
        active = false
        recovering = false
        confirming = false
        liveNotified = false
        generation += 1
        frames.close()
        job?.cancel()
        job = nil
        drop()
    }

    /// Backgrounding / pause: preserves unsent input draft and reports paused state to Core.
    func close() {
        stopTransport()
        link?.sendHistory(terminalId, .disconnected, nil)
        sendUi(.paused)
    }

    /// Leaving the terminal pane permanently: disposes Core terminal state and cancels listeners.
    func dispose() {
        stopTransport()
        hasNewOutput = false
        entryPull = 0
        reopenCancel?(); reopenCancel = nil
        historyCancel?(); historyCancel = nil
        link?.sendHistory(terminalId, .disposed, nil)
        sendStream { $0.kind = .disposed }
        history = TerminalHistoryState()
    }

    private func drop() {
        if let held { link?.release(held) }
        held = nil
        conn?.close()
        conn = nil
    }

    #if DEBUG
    func show(cols: Int, rows: Int, data: Data, fitted: Bool = true) {
        host.snapshot(cols: cols, rows: rows, data: data)
        size = TerminalSize(cols, rows)
        sendUi(.snapshotDims) { $0.cols = Int32(cols); $0.rows = Int32(rows) }
        if fitted { sendUi(.fit) { $0.cols = Int32(cols); $0.rows = Int32(rows) } }
        sendStream { $0.kind = .live; $0.opened = true }
    }

    func showConnecting() { sendUi(.connecting) }
    func showClosed(_ reason: String, closeReason: PBTerminalStateReason = .terminalClosed, frameReceived: Bool = false) {
        sendStream {
            $0.kind = .closed
            $0.reason = reason
            $0.closeReason = closeReason
            $0.frameReceived = frameReceived
        }
    }
    func showUnsentDraft(_ drafts: [Data]) { receiveUnsentInputDrafts(drafts) }

    func showHistory(_ lines: [String]) {
        hasNewOutput = false
        entryPull = 60
        guard let core = try? CoreClient() else { return }
        defer { core.close() }
        let sampleID = "sample"
        let openBatch = try? core.dispatch(.with {
            $0.randomIds = ["sample"]
            $0.transport.terminalHistory = .with { $0.terminalID = sampleID; $0.kind = .open }
        })
        let reqID = openBatch?.effects.compactMap { eff -> String? in
            if case .transport(let tr)? = eff.domain, case .terminalHistorySendRequest(let r)? = tr.effect { return r.requestID }
            return nil
        }.first ?? "sample"
        let samplePageBytes = (try? PBTerminalHistoryPage.with { $0.requestID = reqID; $0.lines = lines }.serializedData()) ?? Data()
        let pageBatch = try? core.dispatch(.with {
            $0.transport.terminalHistory = .with { $0.terminalID = sampleID; $0.kind = .pageReceived; $0.rawPage = samplePageBytes }
        })
        for eff in pageBatch?.effects ?? [] {
            if case .transport(let tr)? = eff.domain, case .terminalHistoryUpdated(let upd)? = tr.effect { history.apply(upd) }
        }
    }

    func showOpening(failed: Bool) {
        hasNewOutput = false
        entryPull = 0
        history.phase = failed ? .openingFailed : .opening
        history.status = failed ? .openingFailed : .opening
        history.statusText = PBCoreText.with { $0.key = failed ? "terminal.read_failed" : "terminal.reading" }
        history.canRetry = failed
        history.canLoadEarlier = false
    }
    #endif
}

private final class Listener: TermListener {
    private let queue: TerminalFrames
    private let wake: @Sendable (TerminalFrames.Offer) -> Void
    private let onCloseReasonHandler: @Sendable (PBTerminalStateReason) -> Void
    private let onConfirm: @Sendable (TermConfirmKind) -> Void
    private let onRebuild: @Sendable () -> Void
    private let onRecoveringHandler: @Sendable () -> Void
    private let onReconciledHandler: @Sendable () -> Void
    private let onUnsentDraftsHandler: @Sendable ([Data]) -> Void

    init(
        queue: TerminalFrames,
        wake: @escaping @Sendable (TerminalFrames.Offer) -> Void,
        onCloseReason: @escaping @Sendable (PBTerminalStateReason) -> Void = { _ in },
        onConfirm: @escaping @Sendable (TermConfirmKind) -> Void = { _ in },
        onRebuild: @escaping @Sendable () -> Void = {},
        onRecovering: @escaping @Sendable () -> Void = {},
        onReconciled: @escaping @Sendable () -> Void = {},
        onUnsentDrafts: @escaping @Sendable ([Data]) -> Void = { _ in }
    ) {
        self.queue = queue
        self.wake = wake
        self.onCloseReasonHandler = onCloseReason
        self.onConfirm = onConfirm
        self.onRebuild = onRebuild
        self.onRecoveringHandler = onRecovering
        self.onReconciledHandler = onReconciled
        self.onUnsentDraftsHandler = onUnsentDrafts
    }

    func onFrame(_ frame: PBTerminalDeliveredFrame) { wake(queue.offer(frame)) }
    func onClose(_ reason: String) {
        onClose(reason, closeReason: .unspecified)
    }
    func onClose(_ reason: String, closeReason: PBTerminalStateReason) {
        if closeReason != .unspecified { onCloseReasonHandler(closeReason) }
        var frame = PBTerminalDeliveredFrame()
        frame.closed = reason
        wake(queue.offer(frame))
    }
    func onConfirmRebuild(_ kind: TermConfirmKind) { onConfirm(kind) }
    func onRebuildConfirmed() { onRebuild() }
    func onRecovering() { onRecoveringHandler() }
    func onReconciled() { onReconciledHandler() }
    func onUnsentInputDrafts(_ drafts: [Data]) { onUnsentDraftsHandler(drafts) }
}
