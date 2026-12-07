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

enum TermUiPhase: UInt32, Equatable { case connecting = 0, live = 1, confirm = 2, closed = 3 }

enum TermUiOp {
    static let attach: UInt32 = 1, connecting: UInt32 = 2, recovering: UInt32 = 18
    static let confirmInput: UInt32 = 3, confirmRestart: UInt32 = 19, paused: UInt32 = 4
    static let snapshotDims: UInt32 = 5, fit: UInt32 = 6, drafts: UInt32 = 7, toggleDetails: UInt32 = 8
    static func pack(_ op: UInt32, _ cols: Int, _ rows: Int) -> UInt32 {
        (UInt32(cols & 0xfff) << 16) | (UInt32(rows & 0xfff) << 4) | (op & 0xf)
    }
}

struct TerminalUiState: Equatable, CustomStringConvertible {
    var hasUi = false, phase = TermUiPhase.connecting, online = false, waiting = false
    var fitted = false, resizedElsewhere = false, cardActionEnabled = false, detailsOpen = false
    var toolbarText: PBCoreText? = nil, fitButtonLabel: PBCoreText? = nil
    var cardTitle: PBCoreText? = nil, cardBody: PBCoreText? = nil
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
        let f = upd.uiFlags
        guard (f & 4) != 0 else { return }
        let t = upd.uiTexts
        func slot(_ i: Int) -> PBCoreText? { i < t.count && (!t[i].key.isEmpty || !t[i].literal.isEmpty) ? t[i] : nil }
        ui = TerminalUiState(
            hasUi: true, phase: TermUiPhase(rawValue: f & 3) ?? .connecting,
            online: (f & 8) != 0, waiting: (f & 16) != 0, fitted: (f & 32) != 0,
            resizedElsewhere: (f & 128) != 0, cardActionEnabled: (f & 256) != 0, detailsOpen: (f & 512) != 0,
            toolbarText: slot(0), fitButtonLabel: slot(1), cardTitle: slot(2), cardBody: slot(3),
            detailsText: slot(4), detailsToggleLabel: slot(5), unsentDraftNotice: slot(6),
            unsentDraftText: t.count > 7 ? t[7].literal : ""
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
        var reportStream: @MainActor (String, PBCoreTerminalStreamEventKind, Bool, UInt32, String, [Data]) -> Void = { _, _, _, _, _, _ in }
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

    private func sendUi(_ op: UInt32, str: String = "", drafts: [Data] = []) {
        link?.reportStream(terminalId, .unspecified, false, op, str, drafts)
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
    @ObservationIgnored private var recovering = false
    @ObservationIgnored private var confirming = false
    @ObservationIgnored private var held: UUID?
    @ObservationIgnored private var job: Task<Void, Never>?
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

    func use(_ link: Link, sessionId: String = "") {
        reopenCancel?()
        historyCancel?()
        self.link = link
        reopenCancel = link.subscribeReopen(terminalId) { [weak self] in
            guard let self, self.active else { return }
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
        sendUi(TermUiOp.attach, str: sessionId)
    }

    func connectIfNeeded() {
        guard !confirming, ui.phase != .confirm else { return }
        guard conn == nil && job == nil && (!active || ui.phase != .closed) else { return }
        active = true
        openAttempt()
    }

    func receiveUnsentInputDrafts(_ drafts: [Data]) {
        guard drafts.contains(where: { !$0.isEmpty }) else { return }
        sendUi(TermUiOp.drafts, drafts: drafts)
    }

    @discardableResult
    func copyUnsentDraft(to pasteboard: UIPasteboard = .general) -> Bool {
        let text = ui.unsentDraftText
        guard !text.isEmpty else { return false }
        pasteboard.setItems([[UTType.plainText.identifier: text]], options: [.localOnly: true])
        return true
    }

    func dismissUnsentDraft() {
        sendUi(TermUiOp.drafts)
    }

    func toggleDetails() {
        sendUi(TermUiOp.toggleDetails)
    }

    func connect() {
        active = true
        link?.reportStream(terminalId, .manualReconnect, false, 0, "", [])
        openAttempt()
    }

    private func openAttempt() {
        leaveReading()
        guard let link else { return }
        guard link.foreground() else {
            close()
            return
        }
        if ui.hasUi && !ui.online {
            if ui.waiting {
                sendUi(TermUiOp.connecting)
            } else {
                active = false
                closeDisconnected()
            }
            return
        }
        job?.cancel()
        drop()
        generation += 1
        let gen = generation
        frames.close()
        let queue = TerminalFrames()
        frames = queue
        pictured = false
        recovering = false
        confirming = false
        liveNotified = false
        autoFit = !released
        sendUi(TermUiOp.connecting)
        let schedule = self.scheduleMain
        let listener = Listener(
            queue: queue,
            wake: { [weak self] offer in
                switch offer {
                case .schedule: schedule(Self.frameInterval) { self?.flush(gen, queue) }
                case .overflow: schedule(0) {
                    if let self, gen == self.generation {
                        self.closeDisconnected(reason: "errors.terminal_output_backlog_reconnect_for_the_latest_display", isKey: true)
                    }
                }
                case .queued, .closed: break
                }
            },
            onConfirm: { [weak self] kind in
                schedule(0) {
                    if let self, gen == self.generation, self.ui.phase != .closed {
                        self.recovering = false
                        self.confirming = true
                        self.sendUi(kind == .restart ? TermUiOp.confirmRestart : TermUiOp.confirmInput)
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
                    guard let self, gen == self.generation, !self.confirming, self.ui.phase != .closed else { return }
                    self.recovering = true
                    if !self.ui.online && !self.ui.waiting {
                        self.closeDisconnected()
                    } else if self.ui.phase == .live || self.liveNotified {
                        self.sendUi(TermUiOp.recovering)
                    }
                }
            },
            onReconciled: { [weak self] in
                schedule(0) {
                    guard let self, gen == self.generation, !self.confirming, self.ui.phase != .closed else { return }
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
        job = Task { [weak self] in
            do {
                let opened = try await link.open(listener)
                guard let self, gen == self.generation else {
                    opened.close()
                    return
                }
                self.job = nil
                self.conn = opened
                self.held = link.hold(opened)
                self.goLive()
            } catch {
                guard let self, gen == self.generation else { return }
                self.job = nil
                link.reportStream(self.terminalId, .closed, false, 0, errorText(error), [])
            }
        }
    }

    private func flush(_ gen: Int, _ queue: TerminalFrames) {
        guard gen == generation else { return }
        let (batch, more) = queue.drain()
        for step in terminalSteps(batch) { apply(step) }
        if more { scheduleMain(Self.frameInterval) { [weak self] in self?.flush(gen, queue) } }
    }

    private func apply(_ step: TerminalStep) {
        switch step {
        case .snapshot(let cols, let rows, let data):
            recovering = false
            if history.reading { hasNewOutput = true }
            host.snapshot(cols: cols, rows: rows, data: data)
            size = TerminalSize(cols, rows)
            sendUi(TermUiOp.pack(TermUiOp.snapshotDims, cols, rows))
            pictured = true
            goLive()
        case .output(let data):
            if history.reading { hasNewOutput = true }
            host.append(data)
        case .closed(let reason):
            recovering = false
            link?.sendHistory(terminalId, .disconnected, nil)
            if ui.phase == .closed { return }
            let opened = conn != nil || liveNotified
            liveNotified = false
            let arg: UInt32 = reason.isEmpty ? 1 : 0
            let str = reason.isEmpty ? "terminal.android_closed" : reason
            if opened && ui.online {
                let gen = generation
                scheduleMain(0) { [weak self] in
                    guard let self, gen == self.generation else { return }
                    self.link?.reportStream(self.terminalId, .closed, true, arg, str, [])
                }
            } else {
                link?.reportStream(terminalId, .closed, opened, arg, str, [])
            }
        }
    }

    private func goLive() {
        guard pictured, conn != nil, !recovering, !confirming else { return }
        if !liveNotified {
            liveNotified = true
            link?.reportStream(terminalId, .live, true, 0, "", [])
        }
        fitOnOpen()
    }

    private func closeDisconnected(reason: String = "errors.terminal_connection_dropped", isKey: Bool = true) {
        guard !confirming, ui.phase != .confirm else { return }
        if ui.phase == .closed && conn == nil && job == nil { return }
        let wasOpened = conn != nil || liveNotified
        recovering = false
        liveNotified = false
        generation += 1
        frames.close()
        job?.cancel()
        job = nil
        link?.sendHistory(terminalId, .disconnected, nil)
        drop()
        link?.reportStream(terminalId, .closed, wasOpened, isKey ? 1 : 0, reason, [])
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
            sendUi(TermUiOp.fit)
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
        sendUi(TermUiOp.pack(TermUiOp.fit, fitSize.cols, fitSize.rows))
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
        close()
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
        sendUi(TermUiOp.paused)
    }

    /// Leaving the terminal pane permanently: disposes Core terminal state and cancels listeners.
    func dispose() {
        stopTransport()
        hasNewOutput = false
        entryPull = 0
        reopenCancel?(); reopenCancel = nil
        historyCancel?(); historyCancel = nil
        link?.sendHistory(terminalId, .disposed, nil)
        link?.reportStream(terminalId, .disposed, false, 0, "", [])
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
        sendUi(TermUiOp.pack(TermUiOp.snapshotDims, cols, rows))
        if fitted { sendUi(TermUiOp.pack(TermUiOp.fit, cols, rows)) }
        link?.reportStream(terminalId, .live, true, 0, "", [])
    }

    func showConnecting() { sendUi(TermUiOp.connecting) }
    func showClosed(_ reason: String) { link?.reportStream(terminalId, .closed, false, 0, reason, []) }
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
    private let onConfirm: @Sendable (TermConfirmKind) -> Void
    private let onRebuild: @Sendable () -> Void
    private let onRecoveringHandler: @Sendable () -> Void
    private let onReconciledHandler: @Sendable () -> Void
    private let onUnsentDraftsHandler: @Sendable ([Data]) -> Void

    init(
        queue: TerminalFrames,
        wake: @escaping @Sendable (TerminalFrames.Offer) -> Void,
        onConfirm: @escaping @Sendable (TermConfirmKind) -> Void = { _ in },
        onRebuild: @escaping @Sendable () -> Void = {},
        onRecovering: @escaping @Sendable () -> Void = {},
        onReconciled: @escaping @Sendable () -> Void = {},
        onUnsentDrafts: @escaping @Sendable ([Data]) -> Void = { _ in }
    ) {
        self.queue = queue
        self.wake = wake
        self.onConfirm = onConfirm
        self.onRebuild = onRebuild
        self.onRecoveringHandler = onRecovering
        self.onReconciledHandler = onReconciled
        self.onUnsentDraftsHandler = onUnsentDrafts
    }

    func onFrame(_ frame: PBTerminalDeliveredFrame) { wake(queue.offer(frame)) }
    func onClose(_ reason: String) {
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
