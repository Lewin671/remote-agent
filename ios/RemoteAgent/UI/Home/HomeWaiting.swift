// What waits for you on the home page (design-system §6 「等你的事」「终端卡」):
// the most urgent approval as the dark card, decided right there, and the
// rest one to a row of the grey list, which open the session where its dock
// handles them.
import RACore
import RAProto
import SwiftUI

/// One row of the grey list: a question, a plan, a popup, or an approval after the first.
struct HomePendingRow: View {
    let row: PBCoreAttentionRowView
    var first = true
    var last = true
    @Environment(Navigator.self) private var nav

    var body: some View {
        let title = row.title.rendered()
        let kind = row.kindText.rendered()
        // The summary repeats the kind for most rows; it is only the line when neither is given.
        let detail = row.detail.rendered()
        let summary = kind.isEmpty && detail.isEmpty ? row.summary.rendered() : detail
        let spoken = [title, kind, summary].filter { !$0.isEmpty }.joined(separator: L10n.commonIosSpokenSeparator())
        Button {
            nav.open(.session(id: row.sessionID))
        } label: {
            PendingRowLayout(title: title, kind: kind, summary: summary, first: first, last: last)
        }
        .buttonStyle(RowHighlight())
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spoken)
        .accessibilityAddTraits(.isButton)
    }
}

/// Compact confirmation strip shown briefly after a home approval or question resolves.
struct HomeResolvedLine: View {
    let text: String
    let checked: Bool

    var body: some View {
        HStack(spacing: 8) {
            if checked {
                Image(systemName: "checkmark")
                    .font(.footnote.weight(.semibold))
                    .foregroundStyle(DS.ink2)
                    .accessibilityHidden(true)
            }
            Text(text)
                .font(.footnote)
                .foregroundStyle(DS.ink2)
                .lineLimit(2)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 12)
        .frame(minHeight: 48, alignment: .leading)
        .waitingCardGround(RoundedRectangle(cornerRadius: 24, style: .continuous))
        .accessibilityElement(children: .combine)
    }
}

/// Shared title header for home dark cards (`HomeApprovalCard` and `HomeQuestionCard`).
private struct HomeCardTitle: View {
    let sessionID: String
    let titleText: String
    let placeText: String
    @Environment(Navigator.self) private var nav

    var body: some View {
        let spoken = [
            titleText,
            placeText.replacingOccurrences(of: " · ", with: L10n.commonIosSpokenSeparator()),
        ].filter { !$0.isEmpty }.joined(separator: L10n.commonIosSpokenSeparator())
        Button {
            nav.open(.session(id: sessionID))
        } label: {
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 4) {
                    Text(titleText).font(.title3.bold()).foregroundStyle(DS.ink).lineLimit(2)
                    Image(systemName: "chevron.right").font(.subheadline.weight(.semibold)).foregroundStyle(DS.ink3)
                }
                if !placeText.isEmpty {
                    Text(placeText).font(.footnote).foregroundStyle(DS.ink2).lineLimit(1)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .cardText()
        .padding(.top, 12)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spoken)
        .accessibilityHint(L10n.homeIosOpenSession())
        .accessibilityAddTraits(.isButton)
    }
}

/// The most urgent approval as the dark card, rendered purely from Core's `PBCoreAttentionCardView`.
struct HomeApprovalCard: View {
    let card: PBCoreAttentionCardView
    @Environment(AccountContext.self) private var context
    @State private var more = 0
    @State private var total = 0
    @State private var lastReport = ""

    /// Whole lines of the command before 看完整命令.
    static let lines = 5

    private func reportLayout(
        bodyVersion: String,
        measured: Bool,
        overflows: Bool,
        atBottom: Bool,
        setExpanded: Bool = false,
        expanded: Bool = false
    ) {
        guard !card.sessionID.isEmpty, !card.approvalID.isEmpty, !bodyVersion.isEmpty, bodyVersion != "skeleton" else { return }
        let key = "\(card.approvalID)|\(bodyVersion)|\(measured)|\(overflows)|\(atBottom)|\(setExpanded)|\(expanded)"
        guard key != lastReport else { return }
        lastReport = key
        let host = context.coreHost
        let sid = card.sessionID
        let aid = card.approvalID
        let seq = host.nextApprovalLayoutSeq()
        Task {
            await host.reportApprovalLayout(
                sessionID: sid,
                approvalID: aid,
                isHome: true,
                isPage: false,
                bodyVersion: bodyVersion,
                measured: measured,
                overflows: overflows,
                atBottom: atBottom,
                setExpanded: setExpanded,
                expanded: expanded,
                reportSeq: seq
            )
        }
    }

    var body: some View {
        let forceDeny = HomeLaunch.value("-homeCard") == "deny"
        let target = ApprovalTarget(card: card)
        let actions = target.actions
        let bodyVersion = actions.bodyVersion
        let commandBody = card.body.trimmingCharacters(in: .whitespacesAndNewlines)
        let desc = card.description_p.trimmingCharacters(in: .whitespacesAndNewlines)
        Group {
            if card.phase == .resolvedThisClient || card.phase == .resolvedElsewhere {
                HomeResolvedLine(
                    text: card.resolutionText.rendered(),
                    checked: card.phase == .resolvedThisClient
                )
                .padding(.horizontal, DS.Space.card)
            } else if card.isSkeleton {
                WaitingCard {
                    WaitingCardHead(kind: card.kindText.rendered())
                    Text(L10n.sessionSkeleton())
                        .font(.subheadline)
                        .foregroundStyle(DS.ink2)
                        .cardText()
                        .padding(.top, 12)
                }
                .padding(.horizontal, DS.Space.card)
            } else if actions.showSubmitted {
                ApprovalSubmitted(target: target)
                    .padding(.horizontal, DS.Space.card)
            } else {
                WaitingCard {
                    WaitingCardHead(kind: card.kindText.rendered(), right: card.time.rendered(), hot: card.hot)
                    HomeCardTitle(
                        sessionID: card.sessionID,
                        titleText: card.title.rendered(),
                        placeText: card.`where`.rendered()
                    )
                    if !commandBody.isEmpty {
                        command(actions: actions, bodyVersion: bodyVersion)
                    }
                    if !(actions.showDenyForm || forceDeny) && !desc.isEmpty {
                        Text(desc)
                            .font(.subheadline)
                            .foregroundStyle(DS.ink2)
                            .cardText()
                            .padding(.top, 12)
                    }
                    ApprovalDecision(
                        target: target,
                        onFull: {
                            withAnimation(Motion.enter()) {
                                reportLayout(
                                    bodyVersion: bodyVersion,
                                    measured: true,
                                    overflows: total > Self.lines,
                                    atBottom: true,
                                    setExpanded: true,
                                    expanded: true
                                )
                            }
                        },
                        forceDenying: forceDeny,
                        signals: ("home.allow", "home.deny")
                    )
                    .padding(.top, 16)
                }
                .padding(.horizontal, DS.Space.card)
            }
        }
        .onChange(of: total, initial: true) { _, newTotal in
            guard !commandBody.isEmpty, newTotal > 0 else { return }
            let overflows = newTotal > Self.lines
            let launchFull = HomeLaunch.value("-homeCard") == "full"
            reportLayout(
                bodyVersion: bodyVersion,
                measured: true,
                overflows: overflows,
                atBottom: !overflows || launchFull,
                setExpanded: launchFull,
                expanded: launchFull
            )
        }
        .onChange(of: bodyVersion) { _, _ in
            lastReport = ""
            total = 0
            more = 0
        }
        .onDisappear {
            lastReport = ""
            reportLayout(bodyVersion: bodyVersion, measured: false, overflows: false, atBottom: false)
        }
    }

    @ViewBuilder private func command(actions: PBCoreApprovalActionsView, bodyVersion: String) -> some View {
        CommandBlock(card.body, lines: actions.showCollapse ? nil : Self.lines, more: $more, total: $total)
            .id("\(card.approvalID)|\(bodyVersion)")
            .padding(.top, 14)
            .accessibilityLabel(L10n.listStateIosCommandLabel(command: card.body))
        if actions.showExpand && more > 0 {
            Text(L10n.markdownIosHiddenLines(count: more)).font(.footnote).foregroundStyle(DS.ink2).cardText().padding(.top, 8)
        } else if actions.showCollapse && total > Self.lines {
            HStack(spacing: 4) {
                Text(L10n.markdownLineCount(count: total)).font(.footnote).foregroundStyle(DS.ink2)
                LinkButton(L10n.markdownCollapse()) {
                    withAnimation(Motion.enter()) {
                        reportLayout(
                            bodyVersion: bodyVersion,
                            measured: true,
                            overflows: total > Self.lines,
                            atBottom: false,
                            setExpanded: true,
                            expanded: false
                        )
                    }
                }.font(.footnote)
            }
            .cardText().padding(.vertical, -8).padding(.top, 8)
        }
        if card.truncated {
            Text(L10n.approvalTruncated()).font(.footnote).foregroundStyle(DS.red).cardText().padding(.top, 8)
        }
    }
}

/// Home's inline single-select question dark card, rendered purely from Core's `PBCoreHomeQuestionCardView`.
struct HomeQuestionCard: View {
    let question: PBCoreHomeQuestionCardView
    @Environment(Navigator.self) private var nav
    @Environment(AccountContext.self) private var context
    @State private var showSpinner = false

    private var sending: Bool { question.phase == .submitting }

    var body: some View {
        Group {
            if question.phase == .resolvedThisClient || question.phase == .resolvedElsewhere {
                HomeResolvedLine(
                    text: question.resolutionText.rendered(),
                    checked: question.phase == .resolvedThisClient
                )
                .padding(.horizontal, DS.Space.card)
            } else {
                WaitingCard {
                    WaitingCardHead(kind: question.badgeText.rendered(), right: question.timeText.rendered())
                    HomeCardTitle(
                        sessionID: question.sessionID,
                        titleText: question.title.rendered(),
                        placeText: question.`where`.rendered()
                    )
                    if !question.header.isEmpty {
                        Text(question.header)
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(DS.ink2)
                            .cardText()
                            .padding(.top, 12)
                    }
                    Text(question.questionText)
                        .font(.body.weight(.semibold))
                        .foregroundStyle(DS.ink)
                        .cardText()
                        .padding(.top, question.header.isEmpty ? 12 : 4)
                        .accessibilityAddTraits(.isHeader)
                    optionsList
                    failureNote
                    offlineNote
                    DockFoot(L10n.dockNoneFit(), link: L10n.homeQuestionAnswerInTerminal(), arrow: true) {
                        nav.open(.session(id: question.sessionID, terminal: true))
                    }
                }
                .padding(.horizontal, DS.Space.card)
                .task(id: "\(sending):\(question.sessionID):\(question.questionID):\(question.pickedOptionNum)") {
                    showSpinner = false
                    guard sending else { return }
                    try? await Task.sleep(for: .milliseconds(150))
                    if !Task.isCancelled { showSpinner = true }
                }
            }
        }
    }

    private var optionsList: some View {
        let recWord = L10n.dockRecommended()
        return OptionGroup {
            ForEach(Array(question.options.enumerated()), id: \.element.optionNum) { index, opt in
                if index > 0 { OptionDivider() }
                let isPicked = question.highlightedOptionNum == opt.optionNum
                let dimmed = sending && !isPicked
                let enabled = question.canAnswer && !sending
                let shape = Rectangle()
                let ink: Color = isPicked ? DS.priInk : DS.ink
                let subInk: Color = isPicked ? DS.priInk.opacity(0.65) : DS.ink2
                Button {
                    SessionHaptics.tap()
                    let host = context.coreHost
                    let sid = question.sessionID
                    let qid = question.questionID
                    let num = opt.optionNum
                    Task {
                        await host.homeAnswerQuestion(sessionID: sid, questionID: qid, optionNum: num)
                    }
                } label: {
                    HStack(alignment: .center, spacing: 10) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(opt.label)
                                .font(.body.weight(.semibold))
                                .foregroundStyle(ink)
                            if !opt.description_p.isEmpty {
                                Text(opt.description_p)
                                    .font(.footnote)
                                    .foregroundStyle(subInk)
                            }
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                        if opt.recommended && !recWord.isEmpty {
                            Text(recWord)
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(isPicked ? DS.priInk.opacity(0.7) : DS.ink2)
                                .padding(.horizontal, 8).padding(.vertical, 2)
                                .background(isPicked ? DS.priInk.opacity(0.14) : DS.sel, in: Capsule())
                        }
                        if sending && isPicked && showSpinner {
                            ProgressView()
                                .controlSize(.small)
                                .tint(DS.priInk)
                        }
                    }
                    .multilineTextAlignment(.leading)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 11)
                    .frame(maxWidth: .infinity, minHeight: DS.minHit, alignment: .leading)
                    .background(isPicked ? DS.pri : Color.clear, in: shape)
                    .contentShape(Rectangle())
                }
                .buttonStyle(PressStyle())
                .opacity(dimmed ? 0.45 : 1)
                .disabled(!enabled)
                .accessibilityElement(children: .combine)
                .accessibilityAddTraits(isPicked ? .isSelected : [])
            }
        }
        .padding(.top, 14)
    }

    @ViewBuilder private var failureNote: some View {
        let errMsg = question.errorText.rendered()
        if !errMsg.isEmpty {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Text(errMsg)
                    .font(.footnote)
                    .foregroundStyle(DS.red)
                    .cardText()
                    .frame(maxWidth: .infinity, alignment: .leading)
                if question.canRetry {
                    LinkButton(L10n.commonRetry()) {
                        SessionHaptics.tap()
                        let host = context.coreHost
                        let sid = question.sessionID
                        let qid = question.questionID
                        Task {
                            await host.homeRetryAttention(sessionID: sid, itemID: qid)
                        }
                    }
                    .font(.footnote.weight(.semibold))
                }
            }
            .padding(.top, 10)
        }
    }

    @ViewBuilder private var offlineNote: some View {
        if !question.canAnswer && question.hasOfflineNote {
            let text = question.offlineNote.rendered()
            if !text.isEmpty {
                Text(text)
                    .font(.footnote)
                    .foregroundStyle(DS.ink2)
                    .cardText()
                    .padding(.top, 8)
            }
        }
    }
}

/// How a row answers a touch: its ground darkens under the finger, as a system list row's does.
struct RowHighlight: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .opacity(configuration.isPressed ? 0.6 : 1)
            .animation(Motion.enter(Motion.fast), value: configuration.isPressed)
    }
}
