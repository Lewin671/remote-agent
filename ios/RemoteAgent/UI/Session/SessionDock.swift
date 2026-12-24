// What waits for the user, docked above the message box: an approval, a
// question, a plan, or a terminal popup, rendered directly from Core's
// `PBSessionDockView`. Commands submit via Core semantic actions and
// command status comes from `PBSessionDockView.command`.
import RACore
import RAMarkdown
import RAMarkdownUI
import RAProto
import SwiftUI
import UIKit

/// The taps of the session screens (docs: iOS-native polish). A decision
/// ticks when it is made; the success tick waits for the computer's answer.
@MainActor
enum SessionHaptics {
    static func tap() { UIImpactFeedbackGenerator(style: .light).impactOccurred() }
}

extension EnvironmentValues {
    /// How tall the chat pane is that the dock sits in: an open item's body takes up to about 60% of it.
    @Entry var chatHeight: CGFloat = 0
}

extension DynamicTypeSize {
    /// At the largest text sizes a waiting card does not fit above the message box: it is one line, and everything that asks whether it is open (the box, the chat's plan line, the send button) hears that it is not.
    var dockStaysLine: Bool { self >= .accessibility4 }
}

/// When the head of an open card offers 展开全文 ›, the same thing on a page of its own.
enum DockFullLink { case always, whenCut, never }

/// Open from the start, until the user folds it: one line then, 「● 类型 ·
/// 摘要 · 处理」.
struct PendingDock<Content: View, Actions: View>: View {
    private let summaryLabel: String
    private let summaryBrief: String
    private let more: Int
    /// The tool whose input the card shows.
    private let lead: String
    private let note: DockNote
    @Binding private var wanted: Bool
    /// At the largest text sizes a card does not fit above the box: it stays one line, and a tap goes to its page.
    private var tooLarge: Bool { typeSize.dockStaysLine }
    private var open: Bool { wanted && !tooLarge }
    private let onPage: () -> Void
    private let full: DockFullLink
    private let onOpen: () -> Void
    private let resetID: String
    private let onRead: ((WaitingReading) -> Void)?
    private let content: Content
    private let actions: (_ toEnd: @escaping () -> Void) -> Actions
    @State private var overflows = false
    @ScaledMetric(relativeTo: .footnote) private var least: CGFloat = 240
    @Environment(\.chatHeight) private var chatHeight
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.verticalSizeClass) private var vertical
    @Environment(\.horizontalSizeClass) private var width
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.sessionAgent) private var sessionAgent

    init(
        label: String, brief: String, more: Int, lead: String = "", note: DockNote = DockNote(),
        open: Binding<Bool>, onOpen: @escaping () -> Void, onPage: @escaping () -> Void, full: DockFullLink,
        resetID: String = "", onRead: ((WaitingReading) -> Void)? = nil,
        @ViewBuilder content: () -> Content, @ViewBuilder actions: @escaping (_ toEnd: @escaping () -> Void) -> Actions
    ) {
        self.summaryLabel = label
        self.summaryBrief = brief
        self.more = more
        self.lead = lead
        self.note = note
        _wanted = open
        self.onPage = onPage
        self.full = full
        self.onOpen = onOpen
        self.resetID = resetID
        self.onRead = onRead
        self.content = content()
        self.actions = actions
    }

    /// What makes the 26 pt head 44 to the finger, taken out of the card's own air.
    private let headAir: CGFloat = 9

    private var openHasRest: Bool {
        !lead.isEmpty || more > 0 || !note.text.isEmpty
    }

    private var openRestText: Text {
        note.after([lead, more > 0 ? L10n.dockMore(count: Int(more)) : ""].filter { !$0.isEmpty }.joined(separator: " · "))
    }

    private var foldedRest: some View {
        HStack(spacing: 0) {
            Text(summaryBrief).font(.footnote).foregroundStyle(DS.ink2).lineLimit(1).frame(idealWidth: 0)
            if more > 0 {
                Text((summaryBrief.isEmpty ? "" : " · ") + L10n.dockMore(count: Int(more))).font(.footnote).foregroundStyle(DS.ink2).lineLimit(1).fixedSize()
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private var showsFull: Bool {
        switch full {
        case .always: true
        case .whenCut: overflows
        case .never: false
        }
    }

    /// What waits, and at the end of its line whose input is shown and the time left. Those go under it, past the
    /// circle, when they do not fit; the actions keep their corner.
    private var openHead: some View {
        let badge = TileCliCircle(agent: sessionAgent, tone: .waiting, size: 26, glyphSize: 15)
        let label = Text(summaryLabel)
            .scaledFont(width == .regular ? 15 : 16, weight: .semibold, relativeTo: .headline)
            .foregroundStyle(DS.ink)
        return ViewThatFits(in: .horizontal) {
            HStack(spacing: 9) {
                badge
                label.lineLimit(1).fixedSize()
                Spacer(minLength: 0)
                if openHasRest { openRestText.font(.footnote).lineLimit(1).fixedSize() }
            }
            .padding(.vertical, headAir)
            HStack(alignment: .top, spacing: 9) {
                badge
                VStack(alignment: .leading, spacing: 1) {
                    label.fixedSize(horizontal: false, vertical: true)
                        .frame(maxWidth: .infinity, minHeight: 26, alignment: .leading)
                    if openHasRest { openRestText.font(.footnote).fixedSize(horizontal: false, vertical: true) }
                }
            }
            .padding(.vertical, headAir)
        }
    }

    private var foldedHead: some View {
        let badge = TileCliCircle(agent: sessionAgent, tone: .waiting, size: 22, glyphSize: 13)
        let label = Text(summaryLabel)
            .scaledFont(14, weight: .semibold, relativeTo: .subheadline)
            .foregroundStyle(DS.ink)
        return ViewThatFits(in: .horizontal) {
            HStack(spacing: 9) {
                badge
                label.lineLimit(1).fixedSize()
                foldedRest
                toggleText
            }
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 9) {
                    badge
                    label.lineLimit(2).fixedSize(horizontal: false, vertical: true)
                }
                ViewThatFits(in: .horizontal) {
                    HStack(spacing: 6) {
                        foldedRest
                        toggleText
                    }
                    VStack(alignment: .trailing, spacing: 0) {
                        foldedRest
                        toggleText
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
        if tooLarge { onPage(); return }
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
    }

    private var card: some View {
        VStack(spacing: 0) {
            if !open {
                Button(action: toggle) {
                    foldedHead.frame(minHeight: DS.minHit).contentShape(Rectangle())
                }
                .buttonStyle(PressStyle())
                .accessibilityElement(children: .combine)
                .accessibilityHint(L10n.dockHandle())
            } else {
                HStack(alignment: .top, spacing: 12) {
                    Button(action: toggle) {
                        openHead.frame(minHeight: DS.minHit).contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityElement(children: .combine)
                    .accessibilityHint(L10n.markdownCollapse())
                    if showsFull {
                        TextAction(L10n.markdownExpand(), style: .footnote, alignment: .trailing, arrow: true, action: onPage)
                            .frame(minHeight: DS.minHit)
                    }
                    Button(action: toggle) {
                        toggleText.frame(minHeight: DS.minHit).contentShape(Rectangle())
                    }
                    .buttonStyle(PressStyle())
                    .accessibilityHidden(true)
                }
                .cardText()
                .padding(.vertical, -headAir)
                WaitingBody(most: room, resetID: resetID, onRead: read) { content } actions: { actions($0) }
                    .transition(.opacity)
            }
        }
    }

    private func read(_ reading: WaitingReading) {
        // The card fading out as it folds is not what the user is reading.
        guard open else { return }
        overflows = reading.overflows
        onRead?(reading)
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
                    lead: dock.meta.rendered(),
                    note: DockNote(text: timeText, urgent: dock.urgent),
                    open: $open,
                    onOpen: onOpen,
                    onPage: { nav.open(.approval(session: sessionID, approval: approval.approvalID)) },
                    full: actions.showExpand ? .always : .never,
                    resetID: resetKey,
                    onRead: {
                        reportLayout(
                            approvalID: approval.approvalID, bodyVersion: bodyVersion,
                            measured: true, overflows: $0.overflows, atBottom: $0.atBottom
                        )
                    }
                ) {
                    ApprovalContent(approval: approval, isSkeleton: dock.isSkeleton, denying: actions.showDenyForm)
                } actions: { toEnd in
                    if !dock.isSkeleton { ApprovalDecision(target: target, onScrollToBottom: toEnd) }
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
    var onTerminal: () -> Void = {}
    var onAnswered: () -> Void = {}
    @Environment(AccountContext.self) private var context
    @Environment(\.horizontalSizeClass) private var width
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
        let selectedNums = Set(qDock.selectedOptionNums)
        Text(cur.questionText)
            .scaledFont(width == .regular ? 15 : 17, relativeTo: .body)
            .lineSpacing(2)
            .foregroundStyle(DS.ink)
            .padding(.top, 4)
            .cardText()
            .accessibilityAddTraits(.isHeader)
        OptionGroup {
            ForEach(Array(cur.options.enumerated()), id: \.offset) { i, option in
                let num = option.optionNum > 0 ? option.optionNum : Int32(i + 1)
                let selected = selectedNums.contains(num)
                let submittingText = (selected && cmd.busy && !cur.multiSelect) ? cmd.resultText.rendered() : ""
                VStack(spacing: 0) {
                    if i > 0 { OptionDivider() }
                    QuestionOptionRow(option: option, multi: cur.multiSelect, selected: selected, submittingText: submittingText) {
                        if cur.multiSelect { toggleOption(num) } else { submitSingle(num) }
                    }
                    .disabled(dock.locked)
                }
            }
        }
        .padding(.top, 12)
        if qDock.answered && qDock.hasAnsweredText {
            Text(qDock.answeredText.rendered()).font(.footnote).foregroundStyle(DS.ink2).padding(.top, 10).cardText()
        }
    }

    private func button(_ label: String, primary: Bool = true, enabled: Bool = true, action: @escaping () -> Void) -> some View {
        Button(label, action: action).buttonStyle(.waitingCard(primary: primary)).disabled(!enabled)
    }

    /// With the buttons, not after the options: a long list scrolls it out of sight.
    @ViewBuilder private var failureNote: some View {
        let msg = cmd.failed && !qDock.answered ? cmd.resultText.rendered() : ""
        if !msg.isEmpty {
            CardNote(
                text: msg,
                action: (cmd.canAbandon && !cmd.slotKey.isEmpty) ? L10n.newSessionAndroidAbandon() : nil,
                onAction: {
                    Task { await context.coreHost.abandonSessionCommand(sessionID: sessionID, slotKey: cmd.slotKey) }
                }
            )
            .padding(.top, 6)
        }
    }

    @ViewBuilder private var actions: some View {
        let submits = cur.multiSelect && !(cmd.failed && cmd.frozen)
        let retries = cmd.failed && cmd.canRetry && !cmd.slotKey.isEmpty
        failureNote
        if submits || retries {
            DockActionsFlow {
                if submits {
                    button(qDock.submitButtonLabel.rendered(), primary: !retries, enabled: qDock.canSubmitMulti) {
                        submitMulti(qDock.draftedOptionNums)
                    }
                }
                if retries {
                    button(L10n.commonRetry()) {
                        Task { await context.coreHost.retrySessionCommand(sessionID: sessionID, slotKey: cmd.slotKey) }
                    }
                }
            }
            .padding(.top, 6)
        }
        DockFoot(L10n.dockNoneFit(), link: L10n.dockOtherTerminal(), arrow: true, onLink: onTerminal)
    }
}

private struct QuestionOptionRow: View {
    let option: PBSessionQuestionOptionView
    let multi: Bool
    let selected: Bool
    let submittingText: String
    let onTap: () -> Void
    @Environment(\.horizontalSizeClass) private var width

    var body: some View {
        // A chosen single answer is in the main button's colours; a ticked multi-choice row is `sel` with a `pri` circle.
        let filled = selected && !multi
        let ink = filled ? DS.priInk : DS.ink
        let second = filled ? DS.priInk.opacity(0.65) : DS.ink2
        Button(action: onTap) {
            HStack(spacing: 10) {
                if multi { CheckCircle(checked: selected) }
                VStack(alignment: .leading, spacing: 1) {
                    Text(option.label).scaledFont(width == .regular ? 15 : 17, relativeTo: .body).foregroundStyle(ink)
                    if !option.description_p.isEmpty { Text(option.description_p).font(.footnote).foregroundStyle(second) }
                    if !submittingText.isEmpty { Text(submittingText).font(.footnote).foregroundStyle(second) }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                if option.recommended {
                    Text(L10n.dockRecommended()).font(.caption.weight(.semibold))
                        .foregroundStyle(second)
                        .padding(.horizontal, 8).padding(.vertical, 2)
                        .background(filled ? DS.priInk.opacity(0.16) : DS.sel, in: Capsule())
                }
                if filled { Image(systemName: "checkmark").font(.subheadline.weight(.semibold)).foregroundStyle(ink) }
            }
            .multilineTextAlignment(.leading)
            .padding(.horizontal, 14).padding(.vertical, 10)
            .frame(maxWidth: .infinity, minHeight: 48, alignment: .leading)
            .background(filled ? DS.pri : (selected ? DS.sel : Color.clear))
            .contentShape(Rectangle())
        }
        .buttonStyle(PressStyle())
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
    let onFull: () -> Void

    var body: some View {
        let progress = dock.question.hasProgressText ? dock.question.progressText.rendered() : ""
        PendingDock(
            label: dock.title.rendered(),
            brief: dock.summary.rendered(),
            more: Int(dock.moreCount),
            note: DockNote(text: progress),
            open: $open,
            onOpen: onOpen,
            onPage: onFull,
            full: .whenCut,
            // The next question starts at its top.
            resetID: "\(dock.question.questionID)|\(dock.question.activeIndex)"
        ) {
            QuestionBody(sessionID: sessionID, dock: dock, part: .content)
        } actions: { _ in
            QuestionBody(sessionID: sessionID, dock: dock, part: .actions, onTerminal: onTerminal)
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
                label: dock.title.rendered(),
                brief: dock.summary.rendered(),
                more: Int(dock.moreCount),
                open: $open,
                onOpen: onOpen,
                onPage: onFull,
                full: .always
            ) {
                Group {
                    if plan.markdown.isEmpty {
                        Text(dock.summary.rendered()).font(.subheadline).foregroundStyle(DS.ink2)
                    } else {
                        MarkdownView(Markdown.resolved(plan.document, hasDocument: plan.hasDocument, fallback: plan.markdown))
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .cardText()
                .padding(.top, 4).padding(.bottom, 4)
            } actions: { _ in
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
        // An answer of which nobody knows whether it arrived: until it is sent again or given up, there is no other choice.
        let choices = locked && plan.recoveryLayout == .actionRow ? [] : plan.choices
        let mainChoices = choices.filter { !$0.fullOnly }
        let fullChoices = full ? choices.filter { $0.fullOnly } : []
        if !mainChoices.isEmpty {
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
            if !msg.isEmpty { failure(msg) }
        case .inlineAction:
            if !msg.isEmpty {
                let actionTitle = plan.showRetry ? L10n.commonRetry() : L10n.newSessionAndroidAbandon()
                let actionEnabled = plan.showRetry ? plan.retryEnabled : plan.abandonEnabled
                failure(msg, action: actionTitle, enabled: actionEnabled) {
                    if plan.showRetry {
                        Task { await context.coreHost.retrySessionCommand(sessionID: sessionID, slotKey: cmd.slotKey) }
                    } else if plan.showAbandon {
                        Task { await context.coreHost.abandonSessionCommand(sessionID: sessionID, slotKey: cmd.slotKey) }
                    }
                }
            }
        case .actionRow:
            if !msg.isEmpty { failure(msg) }
            if full {
                HStack(spacing: 8) {
                    if plan.showAbandon {
                        Btn(L10n.newSessionAndroidAbandon(), enabled: plan.abandonEnabled) {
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
                        Button(L10n.newSessionAndroidAbandon()) {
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

    /// On the page there is no card under it, so it brings its own.
    @ViewBuilder private func failure(_ text: String, action: String? = nil, enabled: Bool = true, onAction: @escaping () -> Void = {}) -> some View {
        Group {
            if full {
                Banner(text, tone: .error, action: action, actionEnabled: enabled, onAction: onAction)
            } else {
                CardNote(text: text, action: action, actionEnabled: enabled, onAction: onAction)
            }
        }
        .padding(.top, 8)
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
            label: dock.title.rendered(),
            brief: "",
            more: Int(dock.moreCount),
            note: DockNote(text: dock.hasMeta ? dock.meta.rendered() : ""),
            open: $open,
            onOpen: onOpen,
            onPage: onTerminal,
            full: .never
        ) {
            let ht = popup.hasHint ? popup.hint.rendered() : ""
            if !ht.isEmpty { Text(ht).font(.footnote).foregroundStyle(DS.ink2).cardText() }
        } actions: { _ in
            DockActionsFlow {
                Button(L10n.dockHandleTerminal(), action: onTerminal)
                    .buttonStyle(.waitingCard(primary: true))
                    .disabled(!popup.canGoTerminal)
            }
        }
    }
}
