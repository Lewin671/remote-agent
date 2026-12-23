// What waits for the user, docked above the message box: an approval, a
// question, a plan, or a terminal popup, rendered directly from Core's
// `PBSessionDockView`. Commands submit via Core semantic actions and
// command status comes from `PBSessionDockView.command`.
import RACore
import RAProto
import SwiftUI
import UIKit

/// The taps of the session screens (docs: iOS-native polish). A decision
/// ticks when it is made; the success tick waits for the computer's answer.
@MainActor
enum SessionHaptics {
    static func tap() { UIImpactFeedbackGenerator(style: .light).impactOccurred() }
}

/// What an open dock item says after its type, in place of the summary.
struct DockNote: Equatable {
    var text = ""
    var urgent = false
}

extension EnvironmentValues {
    /// How tall the chat pane is that the dock sits in: an open item's body takes up to about 60% of it.
    @Entry var chatHeight: CGFloat = 0
}

/// Scroll-gate measurements for a docked card body.
struct DockScrollState: Equatable, Sendable {
    var measured = false
    var contentHeight: CGFloat = 0
    var visibleHeight: CGFloat = 0
    var contentMaxY: CGFloat = 0

    var needsScroll: Bool {
        measured && contentHeight > visibleHeight + 4
    }

    var isAtBottom: Bool {
        guard measured else { return false }
        return !needsScroll || contentMaxY <= visibleHeight + 8
    }

    static func fromScrollGeometry(
        contentHeight: CGFloat,
        visibleHeight: CGFloat,
        offsetY: CGFloat,
        topInset: CGFloat,
        bottomInset: CGFloat
    ) -> DockScrollState {
        guard contentHeight > 0, visibleHeight > 0 else { return DockScrollState() }
        let contentMaxY = contentHeight + bottomInset - (offsetY + topInset)
        return DockScrollState(
            measured: true,
            contentHeight: contentHeight,
            visibleHeight: visibleHeight,
            contentMaxY: contentMaxY
        )
    }

    static func fromContentFrame(_ rect: CGRect, visibleHeight: CGFloat) -> DockScrollState {
        guard rect.height > 0, visibleHeight > 0 else { return DockScrollState() }
        return DockScrollState(
            measured: true,
            contentHeight: rect.height,
            visibleHeight: visibleHeight,
            contentMaxY: rect.maxY
        )
    }
}

extension DynamicTypeSize {
    /// At the largest text sizes a waiting card does not fit above the message box: it is one line, and everything that asks whether it is open (the box, the chat's plan line, the send button) hears that it is not.
    var dockStaysLine: Bool { self >= .accessibility4 }
}

private let pendingDockScrollSpaceID = "pendingDockScroll"
private let pendingDockBottomAnchorID = "pendingDockBottom"

/// Open from the start, until the user folds it: one line then, 「● 类型 ·
/// 摘要 · 处理」.
struct PendingDock<Content: View, Actions: View>: View {
    private let summaryLabel: String
    private let summaryBrief: String
    private let more: Int
    private let note: DockNote
    @Binding private var wanted: Bool
    /// At the largest text sizes a card does not fit above the box: it stays one line, and a tap goes to its page.
    private var tooLarge: Bool { typeSize.dockStaysLine }
    private var open: Bool { wanted && !tooLarge }
    private let onPage: (() -> Void)?
    private let onOpen: () -> Void
    private let extra: AnyView?
    private let scrollResetID: String?
    private let scrollToBottomToken: Int
    private let onScrollStateChange: ((DockScrollState) -> Void)?
    private let content: Content
    private let actions: Actions
    @State private var bodyHeight: CGFloat = 0
    @State private var contentRect: CGRect = .zero
    @ScaledMetric(relativeTo: .footnote) private var least: CGFloat = 240
    @Environment(\.chatHeight) private var chatHeight
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.verticalSizeClass) private var vertical
    @Environment(\.horizontalSizeClass) private var width
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.sessionAgent) private var sessionAgent

    init(
        label: String, brief: String, more: Int, note: DockNote = DockNote(),
        open: Binding<Bool>, onOpen: @escaping () -> Void, onPage: (() -> Void)? = nil, extra: AnyView? = nil,
        scrollResetID: String? = nil, scrollToBottomToken: Int = 0,
        onScrollStateChange: ((DockScrollState) -> Void)? = nil,
        @ViewBuilder content: () -> Content, @ViewBuilder actions: () -> Actions
    ) {
        self.summaryLabel = label
        self.summaryBrief = brief
        self.more = more
        self.note = note
        _wanted = open
        self.onPage = onPage
        self.onOpen = onOpen
        self.extra = extra
        self.scrollResetID = scrollResetID
        self.scrollToBottomToken = scrollToBottomToken
        self.onScrollStateChange = onScrollStateChange
        self.content = content()
        self.actions = actions()
    }

    private var openHasRest: Bool {
        more > 0 || !note.text.isEmpty
    }

    private var openRestText: Text {
        let count = more > 0 ? L10n.dockMore(count: Int(more)) : ""
        let gap = !count.isEmpty && !note.text.isEmpty ? " · " : ""
        return Text(count + gap).foregroundStyle(DS.ink2)
            + Text(note.text).foregroundStyle(note.urgent ? DS.waitInk : DS.ink2)
    }

    @ViewBuilder private var rest: some View {
        Group {
            if open {
                openRestText
                    .font(.footnote)
                    .fixedSize(horizontal: false, vertical: true)
            } else {
                HStack(spacing: 0) {
                    Text(summaryBrief).font(.footnote).foregroundStyle(DS.ink2).lineLimit(1).frame(idealWidth: 0)
                    if more > 0 {
                        Text((summaryBrief.isEmpty ? "" : " · ") + L10n.dockMore(count: Int(more))).font(.footnote).foregroundStyle(DS.ink2).lineLimit(1).fixedSize()
                    }
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func head(withToggle: Bool = true) -> some View {
        let circleSize: CGFloat = open ? 26 : 22
        let glyphSize: CGFloat = open ? 15 : 13
        let badge = TileCliCircle(agent: sessionAgent, tone: .waiting, size: circleSize, glyphSize: glyphSize)
        let label = Text(summaryLabel)
            .scaledFont(open ? 15 : 14, weight: .semibold, relativeTo: .subheadline)
            .foregroundStyle(DS.ink)
        let toggle = Group { if withToggle { toggleText } }
        return ViewThatFits(in: .horizontal) {
            if open {
                HStack(spacing: 6) {
                    HStack(spacing: 8) {
                        badge
                        label.lineLimit(1).fixedSize()
                    }
                    Spacer(minLength: 0)
                    if openHasRest {
                        openRestText.font(.footnote).lineLimit(1).fixedSize()
                    }
                    toggle
                }
            } else {
                HStack(spacing: 9) {
                    badge
                    label.lineLimit(1).fixedSize()
                    rest
                    toggle
                }
            }
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 9) {
                    badge
                    label.lineLimit(2).fixedSize(horizontal: false, vertical: true)
                }
                ViewThatFits(in: .horizontal) {
                    HStack(spacing: 6) {
                        rest
                        toggle
                    }
                    VStack(alignment: .trailing, spacing: 0) {
                        rest
                        toggle
                    }
                }
            }
            .padding(.vertical, 6)
        }
    }

    private var room: CGFloat {
        if vertical == .compact { return 96 }
        if typeSize.isAccessibilitySize { return max(160, chatHeight * 0.35) }
        return max(least, chatHeight * 0.6)
    }

    private var toggleText: some View {
        HStack(spacing: 2) {
            Text(open ? L10n.markdownCollapse() : L10n.dockHandle())
            Image(systemName: open ? "chevron.up" : "chevron.down").imageScale(.small)
        }
        .font(.footnote)
        .foregroundStyle(DS.link)
        .fixedSize()
    }

    private func toggle() {
        if tooLarge, let onPage { onPage(); return }
        if !open { onOpen() }
        withAnimation(reduceMotion ? nil : Motion.enter()) { wanted.toggle() }
    }

    var body: some View {
        Group {
            if open {
                WaitingCard { card }
                    .transition(Motion.roomy())
            } else {
                card
                    .padding(.horizontal, 16)
                    .waitingCardGround(Capsule())
                    .transition(Motion.roomy())
            }
        }
        .padding(.horizontal, DS.Space.m)
        .padding(.bottom, 8)
        .onChange(of: scrollResetID) { _, _ in
            bodyHeight = 0
            contentRect = .zero
        }
        .onChange(of: open) { _, isOpen in
            if !isOpen {
                bodyHeight = 0
                contentRect = .zero
            }
        }
        .onChange(of: room) { _, newRoom in
            guard open, onScrollStateChange != nil, bodyHeight > 0, contentRect.height > 0 else { return }
            let visible = min(max(bodyHeight, 1), newRoom)
            onScrollStateChange?(DockScrollState.fromContentFrame(contentRect, visibleHeight: visible))
        }
    }

    private var card: some View {
        VStack(spacing: 0) {
            if open, let extra {
                HStack(spacing: 12) {
                    Button(action: toggle) {
                        head(withToggle: false)
                            .cardText()
                            .frame(minHeight: DS.minHit)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityElement(children: .combine)
                    .accessibilityHint(L10n.markdownCollapse())
                    extra
                    Button(action: toggle) {
                        toggleText.frame(minHeight: DS.minHit).contentShape(Rectangle())
                    }
                    .buttonStyle(PressStyle())
                    .accessibilityHidden(true)
                }
            } else {
                Button(action: toggle) {
                    head()
                        .padding(.horizontal, open ? 2 : 0)
                        .frame(minHeight: DS.minHit)
                        .contentShape(Rectangle())
                }
                .buttonStyle(PressStyle())
                .accessibilityElement(children: .combine)
                .accessibilityHint(open ? L10n.markdownCollapse() : L10n.dockHandle())
            }
            if open {
                VStack(spacing: 0) {
                    ScrollViewReader { proxy in
                        dockScrollView
                            .id(scrollResetID)
                            .onChange(of: scrollToBottomToken) { _, _ in
                                withAnimation(reduceMotion ? nil : Motion.enter()) {
                                    proxy.scrollTo(pendingDockBottomAnchorID, anchor: .bottom)
                                }
                            }
                    }
                    VStack(alignment: .leading, spacing: 0) { actions }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.top, 4).padding(.bottom, 4)
                }
                .transition(.opacity)
            }
        }
    }

    @ViewBuilder private var dockScrollView: some View {
        let base = ScrollView {
            VStack(alignment: .leading, spacing: 0) {
                VStack(alignment: .leading, spacing: 0) { content }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.bottom, 6)
                Color.clear.frame(height: 1).id(pendingDockBottomAnchorID)
            }
            .onGeometryChange(for: CGRect.self) { g in
                let rect = g.frame(in: .named(pendingDockScrollSpaceID))
                _ = ChatDiagnosticRing.shared.measure(.dockBody) { rect.height }
                return rect
            } action: { rect in
                guard open else { return }
                ChatDiagnosticRing.shared.record(.dockBody, Double(rect.height))
                bodyHeight = rect.height
                contentRect = rect
                if onScrollStateChange != nil {
                    let visible = min(max(rect.height, 1), room)
                    onScrollStateChange?(DockScrollState.fromContentFrame(rect, visibleHeight: visible))
                }
            }
        }
        .coordinateSpace(name: pendingDockScrollSpaceID)
        .scrollBounceBehavior(.basedOnSize)
        .scrollEdgeFades()
        .frame(height: min(max(bodyHeight, 1), room))

        if #available(iOS 18, *), onScrollStateChange != nil {
            base.onScrollGeometryChange(for: DockScrollState.self) { g in
                let contentH = g.contentSize.height
                let visibleH = min(max(contentH, 1), room)
                guard contentH > 0, g.containerSize.height >= visibleH - 1 else { return DockScrollState() }
                return DockScrollState.fromScrollGeometry(
                    contentHeight: contentH,
                    visibleHeight: g.containerSize.height,
                    offsetY: g.contentOffset.y,
                    topInset: g.contentInsets.top,
                    bottomInset: g.contentInsets.bottom
                )
            } action: { _, state in
                if open, state.measured {
                    onScrollStateChange?(state)
                }
            }
        } else {
            base
        }
    }
}

/// The grey line under a dock's buttons.
struct DockFoot: View {
    private let left: String
    private let link: String
    private let arrow: Bool
    private let onLink: () -> Void
    @Environment(\.dynamicTypeSize) private var typeSize

    init(_ left: String, link: String, arrow: Bool = false, onLink: @escaping () -> Void) {
        self.left = left
        self.link = link
        self.arrow = arrow
        self.onLink = onLink
    }

    var body: some View {
        ViewThatFits(in: .horizontal) {
            if !typeSize.isAccessibilitySize {
                HStack(spacing: 8) {
                    if !left.isEmpty {
                        Text(left).font(.footnote).ink(DS.ink2).fixedSize()
                        Spacer(minLength: 0)
                    }
                    TextAction(link, style: .footnote.weight(.semibold), arrow: arrow, action: onLink)
                    if left.isEmpty { Spacer(minLength: 0) }
                }
            }
            VStack(alignment: .trailing, spacing: 0) {
                if !left.isEmpty { Text(left).font(.footnote).ink(DS.ink2).frame(maxWidth: .infinity, alignment: .leading) }
                Button(action: onLink) {
                    Group {
                        if arrow { ArrowText(link, style: .footnote.weight(.semibold)) } else { Text(link).font(.footnote.weight(.semibold)).ink(DS.link) }
                    }
                    .multilineTextAlignment(.trailing).fixedSize(horizontal: false, vertical: true)
                    .hitTarget(alignment: .trailing)
                }
                .buttonStyle(PressStyle())
            }
        }
        // The row is 44 to the finger but not to the eye: its air is the card's own.
        .padding(.vertical, -6)
        .cardText()
    }
}

// MARK: External Resolution Notice

/// Brief confirmation line when a docked item was handled in the terminal or on another device.
struct ExternalResolutionLine: View {
    let text: String
    @Environment(\.sessionAgent) private var sessionAgent

    var body: some View {
        WaitingCard {
            HStack(spacing: 9) {
                TileCliCircle(agent: sessionAgent, tone: .waiting, size: 22, glyphSize: 13)
                Text(text)
                    .font(.footnote)
                    .foregroundStyle(DS.ink2)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .accessibilityElement(children: .combine)
        }
        .padding(.horizontal, DS.Space.m)
        .padding(.bottom, 8)
    }
}

// MARK: Approvals

let actionsWidth: CGFloat = 480

/// An approval, docked: rendered from Core's `PBSessionDockView`.
struct ApprovalDock: View {
    let sessionID: String
    let dock: PBSessionDockView
    @Binding var open: Bool
    var startReason = false
    let onOpen: () -> Void
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @State private var scrollToBottomToken = 0
    @State private var lastReport = ""

    private func reportLayout(approvalID: String, bodyVersion: String, measured: Bool, overflows: Bool, atBottom: Bool) {
        guard !approvalID.isEmpty, !bodyVersion.isEmpty, bodyVersion != "skeleton" else { return }
        let key = "\(approvalID)|\(bodyVersion)|\(measured)|\(overflows)|\(atBottom)"
        guard key != lastReport else { return }
        lastReport = key
        let host = context.coreHost
        let sid = sessionID
        let seq = host.nextApprovalLayoutSeq()
        Task {
            await host.reportApprovalLayout(
                sessionID: sid,
                approvalID: approvalID,
                isPage: false,
                bodyVersion: bodyVersion,
                measured: measured,
                overflows: overflows,
                atBottom: atBottom,
                reportSeq: seq
            )
        }
    }

    var body: some View {
        let approval = dock.approval
        let target = ApprovalTarget(sessionId: sessionID, dock: dock)
        let actions = target.actions
        let compact = actions.showSubmitted
        let bodyVersion = actions.bodyVersion
        let resetKey = "\(approval.approvalID)|\(bodyVersion)"
        Group {
            if compact {
                ApprovalSubmitted(target: target)
                    .padding(.horizontal, DS.Space.m).padding(.bottom, 8)
                    .transition(Motion.roomy())
            } else {
                let timeText = dock.hasTimeLeftPlain ? dock.timeLeftPlain.rendered() : ""
                PendingDock(
                    label: dock.title.rendered(),
                    brief: dock.summary.rendered(),
                    more: Int(dock.moreCount),
                    note: DockNote(text: timeText, urgent: dock.urgent),
                    open: $open,
                    onOpen: onOpen,
                    onPage: { nav.open(.approval(session: sessionID, approval: approval.approvalID)) },
                    scrollResetID: resetKey,
                    scrollToBottomToken: scrollToBottomToken,
                    onScrollStateChange: (dock.isSkeleton || !open || bodyVersion.isEmpty || bodyVersion == "skeleton") ? nil : { state in
                        guard state.measured else { return }
                        reportLayout(
                            approvalID: approval.approvalID,
                            bodyVersion: bodyVersion,
                            measured: true,
                            overflows: state.needsScroll,
                            atBottom: state.isAtBottom
                        )
                    }
                ) {
                    ApprovalContent(approval: approval, isSkeleton: dock.isSkeleton, denying: actions.showDenyForm)
                } actions: {
                    if !dock.isSkeleton {
                        ApprovalDecision(
                            target: target,
                            onScrollToBottom: { scrollToBottomToken += 1 }
                        )
                    }
                }
                .transition(Motion.roomy())
            }
        }
        .animation(Motion.enter(), value: compact)
        .onChange(of: resetKey) { _, _ in
            lastReport = ""
        }
        .onChange(of: open) { _, isOpen in
            if !isOpen {
                lastReport = ""
                reportLayout(approvalID: approval.approvalID, bodyVersion: bodyVersion, measured: false, overflows: false, atBottom: false)
            }
        }
        .onDisappear {
            lastReport = ""
            reportLayout(approvalID: approval.approvalID, bodyVersion: bodyVersion, measured: false, overflows: false, atBottom: false)
        }
        .onAppear {
            if startReason && !actions.showDenyForm {
                Task {
                    await context.coreHost.editApprovalDeny(sessionID: sessionID, approvalID: approval.approvalID, denyingOpen: true)
                }
            }
        }
    }
}

// MARK: Questions

struct QuestionBody: View {
    enum Part { case content, actions }

    let sessionID: String
    let dock: PBSessionDockView
    let part: Part
    let full: Bool
    var onTerminal: () -> Void = {}
    var onLong: () -> Void = {}
    var onAnswered: () -> Void = {}
    @Environment(AccountContext.self) private var context
    @State private var initialSucceededSeq: UInt64?

    private var qDock: PBSessionQuestionDockView { dock.question }
    private var qid: String { qDock.questionID }
    private var cur: PBSessionQuestionStepView { qDock.question }
    private var cmd: PBCoreSessionCommandState { dock.command }

    private func toggleOption(_ optionNum: Int32) {
        Haptics.selection()
        Task {
            await context.coreHost.toggleQuestionOption(sessionID: sessionID, questionID: qid, optionNum: optionNum)
        }
    }

    private func submitSingle(_ optionNum: Int32) {
        if initialSucceededSeq == nil { initialSucceededSeq = cmd.succeededSeq }
        SessionHaptics.tap()
        Task {
            await context.coreHost.answerQuestion(sessionID: sessionID, questionID: qid, optionNum: optionNum)
        }
    }

    private func submitMulti(_ optionNums: [Int32]) {
        guard !optionNums.isEmpty else { return }
        if initialSucceededSeq == nil { initialSucceededSeq = cmd.succeededSeq }
        SessionHaptics.tap()
        Task {
            await context.coreHost.answerQuestion(sessionID: sessionID, questionID: qid, optionNums: optionNums)
        }
    }

    var body: some View {
        if dock.isSkeleton {
            if part == .content { Text(L10n.sessionSkeleton()).font(.subheadline).ink(DS.ink2) }
        } else {
            Group {
                switch part {
                case .content: content
                case .actions: actions
                }
            }
            .onAppear {
                if initialSucceededSeq == nil { initialSucceededSeq = cmd.succeededSeq }
            }
            .onChange(of: cmd.succeededSeq) { _, newSeq in
                if shouldDismissQuestionScreen(baseline: initialSucceededSeq, current: newSeq, isLastStep: qDock.isLastStep) {
                    initialSucceededSeq = newSeq
                    onAnswered()
                }
            }
        }
    }

    @ViewBuilder private var content: some View {
        let progress = qDock.hasProgressText ? qDock.progressText.rendered() : ""
        let selectedNums = Set(qDock.selectedOptionNums)
        let answered = qDock.answered
        if full {
            if !progress.isEmpty { Text(progress).font(.footnote).ink(DS.ink2).padding(.top, 12) }
        }
        Text(cur.questionText).font(full ? .headline : .body.weight(.semibold)).ink(DS.ink).lineLimit(full ? nil : 4)
            .padding(.horizontal, full ? 0 : 4)
            .padding(.top, full ? 8 : 4).padding(.bottom, full ? 12 : 6)
            .accessibilityAddTraits(.isHeader)
        if !full && cur.isLong {
            Button(action: onLong) {
                ArrowText(L10n.markdownExpand(), style: .subheadline.weight(.semibold)).padding(.bottom, 4)
                    .padding(.vertical, 12).contentShape(Rectangle()).padding(.vertical, -12)
            }
            .buttonStyle(PressStyle())
        }
        optionList(selectedNums: selectedNums)
        if answered && qDock.hasAnsweredText {
            let text = qDock.answeredText.rendered()
            if !text.isEmpty {
                Text(text).font(.footnote).ink(DS.ink2).padding(.top, 6).padding(.horizontal, full ? 0 : 4)
            }
        }
    }

    @ViewBuilder private func optionList(selectedNums: Set<Int32>) -> some View {
        let rows = ForEach(Array(cur.options.enumerated()), id: \.offset) { i, option in
            let num = option.optionNum > 0 ? option.optionNum : Int32(i + 1)
            let selected = selectedNums.contains(num)
            let submittingText = (selected && cmd.busy && !cur.multiSelect) ? cmd.resultText.rendered() : ""
            VStack(spacing: 0) {
                if i > 0 && !full { OptionDivider() }
                QuestionOptionRow(
                    option: option, multi: cur.multiSelect, selected: selected, submittingText: submittingText,
                    dark: !full
                ) {
                    if cur.multiSelect {
                        toggleOption(num)
                    } else {
                        submitSingle(num)
                    }
                }
                .disabled(dock.locked)
            }
        }
        if full { rows } else { OptionGroup { rows } }
    }

    @ViewBuilder private func primaryActionButton(_ label: String, enabled: Bool = true, action: @escaping () -> Void) -> some View {
        if full {
            Btn(label, kind: .primary, enabled: enabled, action: action)
        } else {
            Button(label, action: action)
                .buttonStyle(.waitingCard(primary: true))
                .disabled(!enabled)
        }
    }

    /// With the buttons, not after the options: a long list scrolls it out of sight.
    @ViewBuilder private var failureNote: some View {
        let msg = cmd.failed && !qDock.answered ? cmd.resultText.rendered() : ""
        if !msg.isEmpty {
            Banner(
                msg,
                tone: .error,
                action: (cmd.canAbandon && !cmd.slotKey.isEmpty) ? L10n.newSessionIosAbandon() : nil,
                onAction: {
                    Task { await context.coreHost.abandonSessionCommand(sessionID: sessionID, slotKey: cmd.slotKey) }
                }
            )
            .padding(.top, 6)
        }
    }

    @ViewBuilder private var actions: some View {
        let picked = qDock.draftedOptionNums
        failureNote
        if cur.multiSelect && !(cmd.failed && cmd.frozen) {
            if full {
                primaryActionButton(qDock.submitButtonLabel.rendered(), enabled: qDock.canSubmitMulti) { submitMulti(picked) }
                    .padding(.top, 6)
            } else {
                DockActionsFlow {
                    primaryActionButton(qDock.submitButtonLabel.rendered(), enabled: qDock.canSubmitMulti) { submitMulti(picked) }
                }
                .padding(.top, 6)
            }
        }
        if cmd.failed && cmd.canRetry && !cmd.slotKey.isEmpty {
            if full {
                primaryActionButton(L10n.commonRetry()) {
                    Task { await context.coreHost.retrySessionCommand(sessionID: sessionID, slotKey: cmd.slotKey) }
                }
                .padding(.top, 6)
            } else {
                DockActionsFlow {
                    primaryActionButton(L10n.commonRetry()) {
                        Task { await context.coreHost.retrySessionCommand(sessionID: sessionID, slotKey: cmd.slotKey) }
                    }
                }
                .padding(.top, 6)
            }
        }
        DockFoot(
            cur.multiSelect ? (picked.isEmpty ? "" : L10n.dockSelected(count: picked.count)) : L10n.dockNoneFit(),
            link: L10n.dockOtherTerminal(),
            arrow: true,
            onLink: onTerminal
        )
    }
}

private struct QuestionOptionRow: View {
    let option: PBSessionQuestionOptionView
    let multi: Bool
    let selected: Bool
    let submittingText: String
    var dark = false
    let onTap: () -> Void

    var body: some View {
        let shape = dark ? RoundedRectangle(cornerRadius: 0) : RoundedRectangle(cornerRadius: DS.Radius.small, style: .continuous)
        // On the card a chosen single answer is the main button's colours; a ticked multi-choice row is `fill2` with a `btn` box.
        let filled = dark && selected && !multi
        let ink: Color = filled ? DS.priInk : DS.ink
        let second: Color = filled ? DS.priInk.opacity(0.65) : DS.ink2
        Button(action: onTap) {
            HStack(alignment: .top, spacing: 8) {
                if multi {
                    CheckCircle(checked: selected)
                        .padding(.top, 1)
                } else if selected {
                    Image(systemName: "checkmark").font(.footnote.weight(.semibold)).foregroundStyle(dark ? ink : DS.link).padding(.top, 3)
                }
                VStack(alignment: .leading, spacing: 1) {
                    Text(option.label).font(dark ? .body : .footnote).foregroundStyle(ink)
                    if !option.description_p.isEmpty { Text(option.description_p).font(dark ? .footnote : .caption).foregroundStyle(second) }
                    if !submittingText.isEmpty { Text(submittingText).font(.caption).foregroundStyle(second) }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                if option.recommended {
                    Text(L10n.dockRecommended()).font(.caption.weight(.semibold))
                        .foregroundStyle(filled ? DS.priInk.opacity(0.7) : DS.ink2)
                        .padding(.horizontal, 8).padding(.vertical, 2)
                        .background(filled ? DS.priInk.opacity(0.14) : DS.sel, in: Capsule())
                }
            }
            .multilineTextAlignment(.leading)
            .padding(.horizontal, dark ? 14 : 11).padding(.vertical, dark ? 11 : 8)
            .frame(maxWidth: .infinity, minHeight: DS.minHit, alignment: .leading)
            .background(dark ? (filled ? DS.pri : (selected ? DS.sel : Color.clear)) : (selected ? DS.soft : Color.clear), in: shape)
            .overlay { if !dark { shape.strokeBorder(selected ? DS.link : DS.hair, lineWidth: 1) } }
            .contentShape(Rectangle())
        }
        .buttonStyle(PressStyle())
        .padding(.vertical, dark ? 0 : 3)
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(selected ? .isSelected : [])
    }
}

struct QuestionDock: View {
    let sessionID: String
    let dock: PBSessionDockView
    @Binding var open: Bool
    let onOpen: () -> Void
    let onTerminal: () -> Void
    let onLong: () -> Void

    var body: some View {
        let progress = dock.question.hasProgressText ? dock.question.progressText.rendered() : ""
        PendingDock(
            label: dock.title.rendered(),
            brief: dock.summary.rendered(),
            more: Int(dock.moreCount),
            note: DockNote(text: progress),
            open: $open,
            onOpen: onOpen,
            onPage: onLong
        ) {
            QuestionBody(sessionID: sessionID, dock: dock, part: .content, full: false, onLong: onLong)
        } actions: {
            QuestionBody(sessionID: sessionID, dock: dock, part: .actions, full: false, onTerminal: onTerminal)
        }
    }
}

// MARK: Plans

struct PlanDock: View {
    let sessionID: String
    let dock: PBSessionDockView
    @Binding var open: Bool
    let onOpen: () -> Void
    let onFull: () -> Void

    var body: some View {
        let plan = dock.plan
        if dock.isSkeleton {
            Text(L10n.sessionSkeleton()).font(.subheadline).ink(DS.ink2)
        } else {
            PendingDock(
                label: L10n.listStatePlan(),
                brief: dock.summary.rendered(),
                more: Int(dock.moreCount),
                open: $open,
                onOpen: onOpen,
                onPage: onFull,
                extra: AnyView(TextAction(L10n.markdownExpand(), style: .footnote, alignment: .trailing, arrow: true, action: onFull))
            ) {
                Text(plan.plainPreview).font(.subheadline).lineSpacing(3).foregroundStyle(DS.ink)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .cardText()
                    .padding(.top, 4).padding(.bottom, 4)
            } actions: {
                PlanButtons(sessionID: sessionID, dock: dock, full: false)
            }
        }
    }
}

struct PlanButtons: View {
    let sessionID: String
    let dock: PBSessionDockView
    let full: Bool
    var onDone: () -> Void = {}
    @Environment(AccountContext.self) private var context
    @State private var initialSucceededSeq: UInt64?

    private var plan: PBSessionPlanDockView { dock.plan }
    private var cmd: PBCoreSessionCommandState { dock.command }

    private func answer(_ choice: PBPlanChoice) {
        guard !plan.markdown.isEmpty else { return }
        if initialSucceededSeq == nil { initialSucceededSeq = cmd.succeededSeq }
        SessionHaptics.tap()
        Task {
            await context.coreHost.answerPlan(sessionID: sessionID, choice: choice)
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            choices
        }
        .frame(maxWidth: full ? actionsWidth : .infinity, alignment: .leading)
        .frame(maxWidth: .infinity, alignment: .leading)
        .onAppear {
            if initialSucceededSeq == nil { initialSucceededSeq = cmd.succeededSeq }
        }
        .onChange(of: cmd.succeededSeq) { _, newSeq in
            if shouldCloseAfterCommandSuccess(baseline: initialSucceededSeq, current: newSeq) {
                initialSucceededSeq = newSeq
                onDone()
            }
        }
    }

    @ViewBuilder private var choices: some View {
        let locked = dock.locked
        let mainChoices = plan.choices.filter { !$0.fullOnly }
        let fullChoices = full ? plan.choices.filter { $0.fullOnly } : []
        if full {
            Btns {
                ForEach(mainChoices, id: \.choice) { opt in
                    Btn(opt.label.rendered(), kind: opt.recommended ? .primary : .secondary, enabled: !locked) { answer(opt.choice) }
                }
            }
        } else {
            DockActionsFlow {
                darkChoices(mainChoices, locked: locked)
            }
        }
        if plan.hasNote {
            let note = plan.note.rendered()
            if !note.isEmpty { Text(note).font(.footnote).ink(DS.ink2).padding(.top, 7).padding(.horizontal, full ? 0 : 4) }
        }
        ForEach(fullChoices, id: \.choice) { opt in
            DockFoot("", link: opt.label.rendered()) { answer(opt.choice) }
                .disabled(locked)
        }
        let msg = cmd.resultText.rendered()
        switch plan.recoveryLayout {
        case .bannerOnly:
            if !msg.isEmpty {
                Banner(msg, tone: .error).padding(.top, 8)
            }
        case .inlineAction:
            if !msg.isEmpty {
                let actionTitle = plan.showRetry ? L10n.commonRetry() : L10n.newSessionIosAbandon()
                let actionEnabled = plan.showRetry ? plan.retryEnabled : plan.abandonEnabled
                Banner(
                    msg,
                    tone: .error,
                    action: actionTitle,
                    actionEnabled: actionEnabled,
                    onAction: {
                        if plan.showRetry {
                            Task { await context.coreHost.retrySessionCommand(sessionID: sessionID, slotKey: cmd.slotKey) }
                        } else if plan.showAbandon {
                            Task { await context.coreHost.abandonSessionCommand(sessionID: sessionID, slotKey: cmd.slotKey) }
                        }
                    }
                )
                .padding(.top, 8)
            }
        case .actionRow:
            if !msg.isEmpty {
                Banner(msg, tone: .error).padding(.top, 8)
            }
            if full {
                HStack(spacing: 8) {
                    if plan.showAbandon {
                        Btn(L10n.newSessionIosAbandon(), enabled: plan.abandonEnabled) {
                            Task { await context.coreHost.abandonSessionCommand(sessionID: sessionID, slotKey: cmd.slotKey) }
                        }
                    }
                    if plan.showRetry {
                        Btn(L10n.commonRetry(), kind: .primary, enabled: plan.retryEnabled) {
                            Task { await context.coreHost.retrySessionCommand(sessionID: sessionID, slotKey: cmd.slotKey) }
                        }
                    }
                }
                .padding(.top, 8)
            } else {
                DockActionsFlow {
                    if plan.showAbandon {
                        Button(L10n.newSessionIosAbandon()) {
                            Task { await context.coreHost.abandonSessionCommand(sessionID: sessionID, slotKey: cmd.slotKey) }
                        }
                        .buttonStyle(.waitingCard())
                        .disabled(!plan.abandonEnabled)
                    }
                    if plan.showRetry {
                        Button(L10n.commonRetry()) {
                            Task { await context.coreHost.retrySessionCommand(sessionID: sessionID, slotKey: cmd.slotKey) }
                        }
                        .buttonStyle(.waitingCard(primary: true))
                        .disabled(!plan.retryEnabled)
                    }
                }
                .padding(.top, 8)
            }
        default:
            EmptyView()
        }
    }

    @ViewBuilder private func darkChoices(_ items: [PBSessionPlanChoiceOptionView], locked: Bool) -> some View {
        ForEach(items, id: \.choice) { opt in
            Button(opt.label.rendered()) { answer(opt.choice) }
                .buttonStyle(.waitingCard(primary: opt.recommended))
                .disabled(locked)
        }
    }
}

// MARK: Popups in the terminal

struct PopupDock: View {
    let dock: PBSessionDockView
    @Binding var open: Bool
    let onOpen: () -> Void
    let onTerminal: () -> Void

    var body: some View {
        let popup = dock.terminalPopup
        // As the web: the header says what waits, once; the core's title and summary say the same words, so neither is written again. The body is only the hint, when there is one.
        PendingDock(
            label: L10n.listStatePopup(),
            brief: "",
            more: Int(dock.moreCount),
            note: DockNote(text: dock.hasMeta ? dock.meta.rendered() : ""),
            open: $open,
            onOpen: onOpen,
            onPage: onTerminal
        ) {
            let ht = popup.hasHint ? popup.hint.rendered() : ""
            if !ht.isEmpty { Text(ht).font(.footnote).foregroundStyle(DS.ink2).cardText() }
        } actions: {
            DockActionsFlow {
                Button(L10n.dockHandleTerminal(), action: onTerminal)
                    .buttonStyle(.waitingCard(primary: true))
                    .disabled(!popup.canGoTerminal)
            }
        }
    }
}
