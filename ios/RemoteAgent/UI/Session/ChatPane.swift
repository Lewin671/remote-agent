// The chat of a session: renders Core's `PBSessionViewModel.{timeline, dock, composer, actions}`
// into UIKit `ChatCollection` with scroll tracking, incremental Markdown parsing cache, the
// messages still waiting at its end, and `SessionComposer` / `SessionEndCard`.
import RACore
import RAMarkdown
import RAMarkdownUI
import RAProto
import SwiftUI
import UIKit

// MARK: Where the end of the list is

@MainActor
final class ChatScrollWork {
    private let diagnosticEntity = ChatDiagnosticRing.shared.identity()
    private let sleep: @MainActor () async throws -> Void
    private var task: Task<Void, Never>?
    private var action: (() -> Void)?
    private var generation: UInt64 = 0

    init(sleep: @escaping @MainActor () async throws -> Void = { try await Task.sleep(for: .milliseconds(16)) }) {
        self.sleep = sleep
    }

    func schedule(_ action: @escaping () -> Void) {
        ChatDiagnosticRing.shared.record(.workSchedule, entity: diagnosticEntity)
        self.action = action
        guard task == nil else { return }
        generation &+= 1
        let gen = generation
        let sleep = self.sleep
        task = Task { [weak self] in
            do { try await sleep() }
            catch {
                if let self, self.generation == gen {
                    self.task = nil
                    self.action = nil
                }
                return
            }
            guard let self, !Task.isCancelled, self.generation == gen else { return }
            let action = self.action
            self.action = nil
            self.task = nil
            ChatDiagnosticRing.shared.record(.workExecute, entity: diagnosticEntity)
            action?()
        }
    }

    func cancel() {
        ChatDiagnosticRing.shared.record(.workCancel, entity: diagnosticEntity)
        generation &+= 1
        task?.cancel()
        task = nil
        action = nil
    }

    #if DEBUG
    var currentTask: Task<Void, Never>? { task }
    #endif
}

@MainActor
@Observable
final class ChatScrollTracker {
    @ObservationIgnored let diagnosticEntity = ChatDiagnosticRing.shared.identity()
    private(set) var fresh = 0
    private(set) var away = false

    @ObservationIgnored private(set) var scroll = ChatScroll()
    @ObservationIgnored private(set) var dragging = false
    @ObservationIgnored private var requestedRow: String?
    @ObservationIgnored weak var controller: ChatCollectionController? {
        didSet {
            if let controller, let requestedRow {
                self.requestedRow = nil
                controller.toRow(requestedRow)
            }
        }
    }

    @ObservationIgnored private var contentHeight: CGFloat = 0
    @ObservationIgnored private var endY: CGFloat = 0
    @ObservationIgnored private var floorY: CGFloat = 0
    @ObservationIgnored private var rows = 0
    @ObservationIgnored private var measured = false
    @ObservationIgnored private let followWork: ChatScrollWork

    init(followWork: ChatScrollWork = ChatScrollWork()) {
        self.followWork = followWork
    }

    static let slack: CGFloat = 28

    private var atBottom: Bool { !measured || endY <= floorY + Self.slack }
    private var needsScroll: Bool { measured && endY > floorY + 0.5 }

    func toRow(_ id: String) {
        if let controller { controller.toRow(id) }
        else { requestedRow = id }
    }

    func follow(_ action: @escaping () -> Void) {
        ChatDiagnosticRing.shared.record(.followRequest, entity: diagnosticEntity, Double(endY), Double(floorY), scroll.following ? 1 : 0, dragging ? 1 : 0)
        followWork.schedule { [weak self] in
            guard let self, !self.dragging, !self.keeping, self.scroll.following, self.needsScroll else { return }
            ChatDiagnosticRing.shared.record(.followExecute, entity: self.diagnosticEntity)
            action()
        }
    }

    func cancelFollow() { followWork.cancel() }

    private func publish() {
        let f = scroll.fresh(rows: rows)
        if f != fresh { ChatDiagnosticRing.shared.record(.fresh, entity: diagnosticEntity, Double(f)); fresh = f }
        let a = measured && endY > floorY + 240
        if a != away { ChatDiagnosticRing.shared.record(.away, entity: diagnosticEntity, a ? 1 : 0); away = a }
    }

    @ObservationIgnored private(set) var keeping = false

    func keep() {
        cancelFollow()
        ChatDiagnosticRing.shared.record(.keep, entity: diagnosticEntity)
        keeping = true
    }

    func kept() {
        guard keeping else { return }
        ChatDiagnosticRing.shared.record(.kept, entity: diagnosticEntity)
        keeping = false
    }

    func interaction(_ active: Bool) -> Bool {
        let ended = dragging && !active
        ChatDiagnosticRing.shared.record(.dragging, entity: diagnosticEntity, active ? 1 : 0)
        dragging = active
        if active {
            requestedRow = nil
            cancelFollow()
            kept()
        }
        return ended && !keeping && scroll.following && needsScroll
    }

    func viewport(height: CGFloat, offset: CGFloat, floor: CGFloat, count: Int) -> Bool {
        ChatDiagnosticRing.shared.record(.content, entity: diagnosticEntity, Double(height), Double(height - offset))
        ChatDiagnosticRing.shared.record(.floor, entity: diagnosticEntity, Double(floor))
        ChatDiagnosticRing.shared.record(.count, entity: diagnosticEntity, Double(count))
        let changed = abs(height - contentHeight) > 0.5 || abs(floor - floorY) > 0.5 || count != rows
        contentHeight = height
        endY = height - offset
        floorY = floor
        rows = count
        measured = true
        return settle(changed: changed)
    }

    private func settle(changed: Bool) -> Bool {
        if keeping { return false }
        if dragging || !changed {
            scroll.observe(userDragging: dragging, atBottom: atBottom, rows: rows)
        }
        let go = changed && scroll.contentChanged(rows: rows)
        publish()
        return go && !dragging && needsScroll
    }

    func leave() {
        cancelFollow()
        ChatDiagnosticRing.shared.record(.leave, entity: diagnosticEntity)
        keeping = false
        scroll.observe(userDragging: true, atBottom: false, rows: rows)
        publish()
    }

    func prepended(_ n: Int) {
        ChatDiagnosticRing.shared.record(.prepend, entity: diagnosticEntity, Double(n))
        scroll.prepended(n)
    }

    func jump() {
        cancelFollow()
        ChatDiagnosticRing.shared.record(.jump, entity: diagnosticEntity)
        keeping = false
        scroll.jumpToEnd(rows: rows)
        publish()
    }
}

// MARK: The keyboard under the bar

@MainActor
@Observable
final class KeyboardTrack {
    fileprivate(set) var overlap: CGFloat = 0
    fileprivate(set) var base: CGFloat = 0
    var inset: CGFloat = 0

    var lag: CGFloat {
        guard inset > base + 1 else {
            ChatDiagnosticRing.shared.record(.keyboardLag, 0)
            return 0
        }
        let value = max(0, inset - max(overlap, base))
        ChatDiagnosticRing.shared.record(.keyboardLag, Double(value))
        return value
    }
}

private struct KeyboardProbe: UIViewRepresentable {
    let track: KeyboardTrack

    func makeUIView(context: Context) -> ProbeView { ProbeView(track: track) }
    func updateUIView(_ view: ProbeView, context: Context) {}

    final class ProbeView: UIView {
        private let track: KeyboardTrack
        private var canvas: Canvas?

        init(track: KeyboardTrack) {
            self.track = track
            super.init(frame: .zero)
            isUserInteractionEnabled = false
            isHidden = true
        }

        @available(*, unavailable)
        required init?(coder: NSCoder) { fatalError("not from a nib") }

        override func didMoveToWindow() {
            super.didMoveToWindow()
            canvas?.removeFromSuperview()
            canvas = nil
            guard let window else { return }
            let canvas = Canvas(track: track)
            window.insertSubview(canvas, at: 0)
            canvas.pin(to: window)
            self.canvas = canvas
        }
    }

    final class Canvas: UIView {
        private let track: KeyboardTrack
        private let line = UIView()

        init(track: KeyboardTrack) {
            self.track = track
            super.init(frame: .zero)
            isUserInteractionEnabled = false
            isHidden = true
            translatesAutoresizingMaskIntoConstraints = false
            line.translatesAutoresizingMaskIntoConstraints = false
            addSubview(line)
            keyboardLayoutGuide.usesBottomSafeArea = false
            NSLayoutConstraint.activate([
                line.topAnchor.constraint(equalTo: keyboardLayoutGuide.topAnchor),
                line.leadingAnchor.constraint(equalTo: leadingAnchor),
                line.widthAnchor.constraint(equalToConstant: 1),
                line.heightAnchor.constraint(equalToConstant: 1),
            ])
        }

        @available(*, unavailable)
        required init?(coder: NSCoder) { fatalError("not from a nib") }

        func pin(to window: UIWindow) {
            NSLayoutConstraint.activate([
                topAnchor.constraint(equalTo: window.topAnchor),
                bottomAnchor.constraint(equalTo: window.bottomAnchor),
                leadingAnchor.constraint(equalTo: window.leadingAnchor),
                trailingAnchor.constraint(equalTo: window.trailingAnchor),
            ])
        }

        override func layoutSubviews() {
            let pass = ChatDiagnosticRing.shared.beginLayout(.keyboardLayout)
            defer { ChatDiagnosticRing.shared.endLayout(pass) }
            super.layoutSubviews()
            let overlap = max(0, bounds.maxY - line.frame.minY)
            let base = window?.safeAreaInsets.bottom ?? 0
            guard abs(overlap - track.overlap) > 0.5 || abs(base - track.base) > 0.5 else { return }
            ChatDiagnosticRing.shared.record(.keyboardGuide, Double(overlap), Double(base))
            let animated = UIView.inheritedAnimationDuration > 0
            let track = track
            if animated {
                withAnimation(.easeOut(duration: 0.25)) {
                    track.overlap = overlap
                    track.base = base
                }
            } else {
                track.overlap = overlap
                track.base = base
            }
        }
    }
}

// MARK: Timeline Rows

private func buildTimelineRows(items: [PBSessionTimelineItem]) -> [ChatTimelineRow] {
    var rows = items.map { ChatTimelineRow(item: $0) }
    for i in rows.indices {
        guard case .notifyReceipt? = rows[i].item.kind else { continue }
        if i > 0, case .notifyReceipt? = rows[i - 1].item.kind { rows[i].receiptBefore = true }
        if i + 1 < rows.count, case .notifyReceipt? = rows[i + 1].item.kind { rows[i].receiptAfter = true }
    }
    return rows
}

// MARK: The pane

private struct SelectedText: Identifiable {
    let text: String
    var id: String { text }
}

struct ChatPane: View {
    let sessionID: String
    let vm: PBSessionViewModel?
    var focusComposerTrigger: Int = 0
    let onTerminal: @MainActor @Sendable () -> Void
    let onLoadEarlier: (Bool, UInt64) -> Void
    let onToggleGroup: @MainActor @Sendable (String) -> Void

    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.dynamicTypeSize) private var typeSize
    @State private var open = ChatOpen()
    @State private var tracker = ChatScrollTracker()
    @State private var keyboard = KeyboardTrack()
    @State private var selecting: SelectedText?
    /// The waiting message to take back into the box, while the box still has words of its own.
    @State private var conflicting: String?
    @State private var announcer = LiveAnnouncer()
    @State private var appliedScheduledJump: String?
    @State private var announced = false
    @State private var lastWindowFirstSeq: UInt64 = 0
    @State private var lastRowIDs: [String] = []
    @State private var joins = 0
    @State private var prepended = 0
    @State private var pendingDockFold: (key: String, folded: Bool, gen: Int)?
    @State private var dockFoldGen = 0
    @State private var dockFoldTask: Task<Void, Never>?
    @FocusState private var typing: Bool

    private func selectMessage(_ text: String) {
        typing = false
        selecting = SelectedText(text: text)
    }

    private func toEnd() { tracker.controller?.toEnd() }

    /// Takes a waiting message back into the box, asking first when that is not empty.
    private func edit(_ id: String) {
        let draft = context.core.sessionDrafts[sessionID] ?? vm?.composer.draft ?? PBAttachmentDraftView()
        if draft.hasUnsavedContent_p { conflicting = id } else { takeBack(id, false) }
    }

    private func takeBack(_ id: String, _ replaceDraft: Bool) {
        Task { await context.coreHost.restoreTrayItem(sessionID: sessionID, requestID: id, replaceDraft: replaceDraft) }
    }

    private func applyScheduledJump(rows: [ChatTimelineRow], tl: PBSessionTimelineView, jump: SessionStore.ScheduledJump?) {
        guard let jump, appliedScheduledJump != jump.runID, tl.loaded, !rows.isEmpty else { return }
        tracker.leave()
        let anchor: ChatTimelineRow? = tl.anchorItemID.isEmpty ? nil : rows.first { $0.id == tl.anchorItemID }
        let exact: ChatTimelineRow? = rows.first {
            if case .userMessage(let u)? = $0.item.kind { return u.scheduledRunID == jump.runID }
            return false
        }
        let fallback: ChatTimelineRow? = rows.first { $0.item.seq >= jump.seq }
        let target: ChatTimelineRow? = anchor ?? exact ?? fallback
        if let target {
            ChatDiagnosticRing.shared.record(.proxyScheduled, entity: tracker.diagnosticEntity)
            tracker.toRow(target.id)
            appliedScheduledJump = jump.runID
        }
    }

    private func followEnd() {
        tracker.jump()
        toEnd()
    }

    var body: some View {
        // Read from the place it is given, which a tall dock card cannot push apart: the card's own height follows from it.
        GeometryReader { place in
            pane(height: place.size.height)
                .frame(width: place.size.width, height: place.size.height, alignment: .bottom)
        }
    }

    private func pane(height: CGFloat) -> some View {
        let header = vm?.header ?? PBSessionHeaderView()
        let tl = vm?.timeline ?? PBSessionTimelineView()
        let composer = vm?.composer ?? PBSessionComposerView()
        let actions = vm?.actions ?? PBSessionActionsView()
        let dock = vm?.dock
        let rows = buildTimelineRows(items: tl.items)
        let env = ChatEnv(
            agent: header.agent != .unspecified ? header.agent : defaultAgent,
            session: sessionID
        )
        let jump = context.sessionStore.scheduledJump(sessionID)
        let ready = vm != nil && (!tl.loading || tl.loaded || !rows.isEmpty)
        let openTerminal: (@MainActor @Sendable () -> Void)? = header.capabilities.terminalAvailable ? onTerminal : nil
        let rowIDs = rows.map(\.id)
        let pending = composer.trayVisible ? composer.pendingTray : PBSessionPendingTrayView()
        let revision = vm != nil ? context.core.sessionRevisionIfPresent(for: sessionID) : nil
        let hasTerminalAction = !header.exited && openTerminal != nil
        return ChatCollection(
            items: listItems(tl: tl, rows: rows, env: env, pending: pending, onTerminal: header.exited ? nil : openTerminal),
            env: env,
            tracker: tracker,
            ready: ready,
            joins: joins,
            prepended: prepended,
            count: rows.count,
            revision: revision,
            hasTerminal: hasTerminalAction,
            interaction: { _ in },
            onNearTop: {
                if tl.canAutoLoadEarlier {
                    onLoadEarlier(true, tl.windowFirstSeq)
                }
            }
        )
        .edgeFadeMask(.bottom)
        .safeAreaInset(edge: .bottom, spacing: 0) {
            ChatBottomInsetView(keyboard: keyboard, tracker: tracker, onFollowEnd: { followEnd() }) {
                bottom(
                    header: header,
                    dock: dock,
                    composer: composer,
                    actions: actions,
                    bottomCard: vm?.bottomCard ?? PBSessionBottomCardView(),
                    height: height
                )
            }
        }
        .onChange(of: rowIDs, initial: true) { oldIDs, newIDs in
            let newFirstSeq = tl.windowFirstSeq
            if lastWindowFirstSeq > 0, newFirstSeq > 0, newFirstSeq < lastWindowFirstSeq, let oldFirst = oldIDs.first ?? lastRowIDs.first {
                let idx = newIDs.firstIndex(of: oldFirst) ?? 0
                if idx > 0 {
                    prepended = idx
                    joins += 1
                }
            }
            if newFirstSeq > 0 { lastWindowFirstSeq = newFirstSeq }
            lastRowIDs = newIDs
        }
        .onChange(of: focusComposerTrigger) { _, _ in
            typing = true
        }
        .modifier(ScheduledJumpObserver(rowIDs: rowIDs, loaded: tl.loaded, jump: jump, anchorID: tl.anchorItemID) {
            applyScheduledJump(rows: rows, tl: tl, jump: jump)
        })
        .debugSignal("session.end") { followEnd() }
        .debugSignal("session.top") {
            tracker.leave()
            if let first = rows.first { ChatDiagnosticRing.shared.record(.proxyTop, entity: tracker.diagnosticEntity); tracker.toRow(first.id) }
        }
        .debugSignal("session.back") {
            tracker.leave()
            if let row = rows.dropFirst(rows.count * 3 / 4).first {
                ChatDiagnosticRing.shared.record(.proxyBack, entity: tracker.diagnosticEntity)
                tracker.toRow(row.id)
            }
        }
        .onAppear { ChatDiagnosticRing.shared.record(.chatEnter) }
        .onDisappear {
            ChatDiagnosticRing.shared.record(.chatLeave)
            tracker.cancelFollow()
            context.sessionStore.clearScheduledJump(sessionID)
        }
        .background { KeyboardProbe(track: keyboard).frame(width: 0, height: 0) }
        .onGeometryChange(for: CGFloat.self) { g in
            ChatDiagnosticRing.shared.measure(.keyboardInset) { g.safeAreaInsets.bottom }
        } action: {
            ChatDiagnosticRing.shared.record(.keyboardInset, Double($0))
            keyboard.inset = $0
        }
        .onChange(of: height, initial: true) { ChatDiagnosticRing.shared.record(.paneHeight, Double(height)) }
        .environment(\.chatHeight, height)
        .environment(\.sessionAgent, env.agent)
        .environment(open)
        .environment(
            \.chatActions,
            ChatActions(
                image: { seq, index in nav.open(.image(session: sessionID, seq: seq, index: index)) },
                session: { nav.open(.session(id: $0)) },
                putBack: { requestId in
                    Task {
                        await context.coreHost.putBackInput(sessionID: sessionID, requestID: requestId)
                    }
                },
                terminal: openTerminal,
                toggleGroup: onToggleGroup,
                select: selectMessage
            )
        )
        .sheet(item: $selecting) { picked in
            MessageTextSelection(text: picked.text) { selecting = nil }
        }
        .modifier(TakeBackQuestion(sessionID: sessionID, waiting: pending.orderedItems, asking: $conflicting, onChoose: takeBack))
        .onChange(of: rows.last?.id, initial: true) { _, _ in announce(rows.last?.item, dock, header: header, ready: ready) }
        .onChange(of: dock?.itemID ?? "") { _, _ in announce(rows.last?.item, dock, header: header, ready: ready) }
        .debugSignal("session.focus") { typing = true }
        .debugSignal("session.blur") { typing = false }
        .debugSignal("session.select") {
            for row in rows.reversed() {
                if case .agentMessage(let reply)? = row.item.kind {
                    selectMessage(reply.markdown)
                    break
                }
            }
        }
    }

    private func errorStrip(_ banner: PBSessionTimelineBannerView) -> some View {
        Banner(
            banner.text.rendered(),
            tone: .error,
            action: banner.canRetry ? banner.retryLabel.rendered() : nil,
            onAction: banner.canRetry ? { Task { await context.coreHost.retryLoadSession(sessionID) } } : nil
        )
        .padding(.horizontal, chatMargin).padding(.vertical, 8)
    }

    private func slowStrip(_ text: String) -> some View {
        Banner(text, action: L10n.commonRetry()) {
            Task { await context.coreHost.retryLoadSession(sessionID) }
        }
        .padding(.horizontal, chatMargin).padding(.vertical, 8)
    }

    private func listItems(
        tl: PBSessionTimelineView,
        rows: [ChatTimelineRow],
        env: ChatEnv,
        pending: PBSessionPendingTrayView,
        onTerminal: (@MainActor @Sendable () -> Void)?
    ) -> [ChatCollectionItem] {
        var items = [ChatCollectionItem("chat-top") { Color.clear.frame(height: 6) }]
        if tl.loadingEarlier {
            items.append(ChatCollectionItem("chat-earlier-loading") {
                ChatNote(tl.loadingEarlierLabel.rendered())
            })
        } else if tl.hasTopBanner {
            items.append(ChatCollectionItem("chat-earlier-error") { errorStrip(tl.topBanner) })
        } else if tl.canLoadEarlier {
            items.append(ChatCollectionItem("chat-earlier") {
                TextAction(tl.loadEarlierLabel.rendered(), style: .footnote, alignment: .center) {
                    onLoadEarlier(false, 0)
                }
                .frame(maxWidth: .infinity).padding(.horizontal, chatMargin)
            })
        }
        if tl.openingStage == .placeholder {
            items.append(ChatCollectionItem("chat-loading") { Skeleton(inset: chatMargin) })
        } else if tl.openingStage == .slow {
            items.append(ChatCollectionItem("chat-slow") { slowStrip(tl.openingSlowText.rendered()) })
        }
        if tl.hasHistoryNotice {
            items.append(ChatCollectionItem("chat-history") {
                ChatNote(tl.historyNotice.rendered())
            })
        }
        items += rows.map { row in
            ChatCollectionItem(row.id, row: row) { ChatRowView(row: row, env: env).equatable() }
        }
        if tl.hasBottomBanner {
            items.append(ChatCollectionItem("chat-fetch-error") { errorStrip(tl.bottomBanner) })
        }
        for group in pending.groups {
            if group.hasTitle {
                items.append(ChatCollectionItem("pending-rule-\(group.kind.rawValue)") { PendingRule(sessionID: sessionID, group: group) })
            }
            items += group.items.map { item in
                ChatCollectionItem("pending-\(item.requestID)") {
                    PendingBubble(sessionID: sessionID, item: item, onTerminal: onTerminal) { edit(item.requestID) }
                }
            }
        }
        items.append(ChatCollectionItem("chat-end") { Color.clear.frame(height: 28) })
        return items
    }

    private func announce(_ last: PBSessionTimelineItem?, _ dock: PBSessionDockView?, header: PBSessionHeaderView, ready: Bool) {
        let initial = !announced || !ready
        if ready { announced = true }
        let word = announcer.announce(
            last: last, dock: dock, agent: header.agentName.isEmpty ? agentName(header.agent) : header.agentName,
            now: nowMs(), initial: initial
        )
        if let word, UIAccessibility.isVoiceOverRunning {
            AccessibilityNotification.Announcement(word).post()
        }
    }

    /// The dock's card is showing in full, not folded to its single line.
    private func isDockOpen(_ dock: PBSessionDockView, height: CGFloat) -> Bool {
        guard dock.hasItem_p else { return false }
        let folded = (pendingDockFold?.key == dock.foldKey) ? pendingDockFold!.folded : dock.folded
        // Over the keyboard of a small phone the card would take the chat and squeeze the box being typed in: it is one line until the keyboard is down.
        let givesWay = typing && height > 0 && height < 430
        return !folded && !SessionDebug.shows("fold") && !typeSize.dockStaysLine && !givesWay
    }

    @ViewBuilder private func bottom(
        header: PBSessionHeaderView,
        dock: PBSessionDockView?,
        composer: PBSessionComposerView,
        actions: PBSessionActionsView,
        bottomCard: PBSessionBottomCardView,
        height: CGFloat
    ) -> some View {
        let taskOwned = header.taskOwned
        if bottomCard.visible {
            VStack(spacing: 0) {
                if taskOwned { Text(L10n.sessionReplyMoves()).font(.footnote).foregroundStyle(DS.ink2).padding(8) }
                SessionEndCard(card: bottomCard) {
                    Task { await context.coreHost.sessionSimpleCommand(sessionID: sessionID, kind: .resume) }
                }
                .debugSignal("session.restore") {
                    if bottomCard.showResumeAction {
                        Task { await context.coreHost.sessionSimpleCommand(sessionID: sessionID, kind: .resume) }
                    }
                }
            }
        } else {
            let externalNotice = (dock?.hasExternalResolution == true && dock?.externalResolution.hasText == true)
                ? dock!.externalResolution.text.rendered()
                : ""
            VStack(spacing: 0) {
                if !externalNotice.isEmpty {
                    ExternalResolutionLine(text: externalNotice)
                        .transition(Motion.roomy(rise: Motion.dockRise))
                }
                if let dock, dock.hasItem_p {
                    let hide = { typing = false }
                    let key = dock.foldKey
                    let isOpen = isDockOpen(dock, height: height)
                    let openBinding = Binding(
                        get: { isOpen },
                        set: { next in
                            let targetFolded = !next
                            guard targetFolded != !isOpen else { return }
                            dockFoldGen &+= 1
                            let gen = dockFoldGen
                            pendingDockFold = (key: key, folded: targetFolded, gen: gen)
                            let host = context.coreHost
                            let sid = sessionID
                            let prevTask = dockFoldTask
                            dockFoldTask = Task {
                                await prevTask?.value
                                guard pendingDockFold?.gen == gen else { return }
                                await host.setSessionDockFold(sessionID: sid, foldKey: key, folded: targetFolded)
                                if pendingDockFold?.gen == gen {
                                    pendingDockFold = nil
                                }
                            }
                        }
                    )
                    Group {
                        switch dock.kind {
                        case .approval:
                            ApprovalDock(
                                sessionID: sessionID,
                                dock: dock,
                                open: openBinding,
                                startReason: SessionDebug.shows("reason"),
                                onOpen: hide
                            )
                        case .question:
                            QuestionDock(
                                sessionID: sessionID,
                                dock: dock,
                                open: openBinding,
                                onOpen: hide,
                                onTerminal: onTerminal
                            ) { nav.open(.question(session: sessionID, question: dock.question.questionID)) }
                        case .plan:
                            PlanDock(
                                sessionID: sessionID,
                                dock: dock,
                                open: openBinding,
                                onOpen: hide
                            ) { nav.open(.plan(session: sessionID)) }
                        case .terminalPopup:
                            PopupDock(
                                dock: dock,
                                open: openBinding,
                                onOpen: hide,
                                onTerminal: onTerminal
                            )
                        case .unspecified, .UNRECOGNIZED:
                            EmptyView()
                        }
                    }
                    .id(dock.foldKey)
                    .animation(reduceMotion ? nil : Motion.enter(), value: isOpen)
                    .transition(Motion.roomy(rise: Motion.dockRise))
                }
                if taskOwned { Text(L10n.sessionReplyMoves()).font(.footnote).foregroundStyle(DS.ink2).padding(8) }
                // Writing why not: the reason box is the only box on the screen (design-system §6 「等待卡」), not two over the keyboard.
                let writingReason = dock.map { $0.hasItem_p && $0.kind == .approval && isDockOpen($0, height: height) && ApprovalTarget(sessionId: sessionID, dock: $0).actions.showDenyForm } ?? false
                if !writingReason {
                    SessionComposer(
                        sessionID: sessionID,
                        header: header,
                        composer: composer,
                        actions: actions,
                        focus: $typing,
                        dockOpen: dock.map { isDockOpen($0, height: height) } ?? false,
                        onSent: followEnd
                    )
                    // The card gets what the box leaves, not half of it all.
                    .layoutPriority(1)
                }
            }
            .animation(dock?.hasItem_p != true ? Motion.exit() : Motion.enter(), value: dock?.itemID ?? "")
        }
    }
}

struct SessionEndCard: View {
    let card: PBSessionBottomCardView
    let onResume: () -> Void
    @Environment(\.horizontalSizeClass) private var width

    var body: some View {
        let wide = width == .regular
        let radius: CGFloat = wide ? DS.Radius.wide : DS.Radius.card
        let bodyText = card.hasBody ? card.body.rendered() : ""
        let errText = card.hasErrorText ? card.errorText.rendered() : ""
        VStack(alignment: .leading, spacing: 0) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                StatusMark(card.running ? .running : .off)
                Text(card.title.rendered()).font(.headline).foregroundStyle(DS.ink)
            }
            .accessibilityElement(children: .combine)
            .accessibilityAddTraits(.isHeader)
            if !bodyText.isEmpty {
                Text(bodyText).font(.subheadline).foregroundStyle(DS.ink2).padding(.top, 4)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            if card.showResumeAction || !errText.isEmpty {
                VStack(alignment: .leading, spacing: 0) {
                    if card.showResumeAction {
                        Btn(card.resumeLabel.rendered(), kind: card.resumePrimary ? .primary : .secondary, action: onResume)
                    }
                    if !errText.isEmpty {
                        Text(errText).font(.footnote).foregroundStyle(DS.red).padding(.top, 8)
                    }
                }
                .padding(.top, 12)
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .padding(.horizontal, DS.Space.l).padding(.vertical, DS.Space.l)
        .background { CardGround(shape: RoundedRectangle(cornerRadius: radius, style: .continuous)) }
        .padding(.horizontal, DS.Space.m).padding(.top, 4).padding(.bottom, 8)
    }
}

struct ScheduledJumpObserver: ViewModifier {
    let rowIDs: [String]
    let loaded: Bool
    let jump: SessionStore.ScheduledJump?
    let anchorID: String
    let apply: () -> Void
    private struct Input: Equatable {
        let rowIDs: [String]
        let loaded: Bool
        let jump: SessionStore.ScheduledJump?
        let anchorID: String
    }
    func body(content: Content) -> some View {
        content.onChange(of: Input(rowIDs: rowIDs, loaded: loaded, jump: jump, anchorID: anchorID), initial: true) { _, _ in apply() }
    }
}

/// Isolates `@Observable` reads of `keyboard.lag`, `tracker.fresh`, and `tracker.away`
/// so interactive keyboard drags and jump-to-bottom pill changes never re-evaluate `ChatPane.body`.
private struct ChatBottomInsetView<Content: View>: View {
    let keyboard: KeyboardTrack
    let tracker: ChatScrollTracker
    let onFollowEnd: () -> Void
    @ViewBuilder let content: () -> Content

    var body: some View {
        content()
            .frame(maxWidth: 720)
            .frame(maxWidth: .infinity)
            .overlay(alignment: .top) {
                pill
                    .alignmentGuide(.top) { $0[.bottom] + 8 }
                    .animation(Motion.enter(), value: tracker.fresh > 0)
                    .animation(Motion.enter(), value: tracker.away)
            }
            .offset(y: keyboard.lag)
    }

    @ViewBuilder private var pill: some View {
        if tracker.fresh > 0 {
            Button(action: onFollowEnd) {
                Label(L10n.sessionNewMessages(count: Int(tracker.fresh)), systemImage: "arrow.down")
                    .font(.footnote.weight(.semibold))
                    .foregroundStyle(DS.ink)
                    .padding(.horizontal, 14)
                    .frame(minHeight: 36)
                    .glass(Capsule())
                    .frame(minHeight: DS.minHit)
            }
            .buttonStyle(.plain)
            .transition(Motion.appear(rise: Motion.bubbleRise))
        } else if tracker.away {
            Button(action: onFollowEnd) {
                Image(systemName: "arrow.down")
                    // A fixed size: it sits on a 36 circle, and the text size must not grow it past its glass.
                    .font(.system(size: 17, weight: .semibold))
                    .foregroundStyle(DS.ink)
                    .frame(width: 36, height: 36)
                    .glass(Circle())
                    .frame(minWidth: DS.minHit, minHeight: DS.minHit)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(L10n.sessionLatest())
            .transition(Motion.appear(rise: Motion.bubbleRise))
        }
    }
}
