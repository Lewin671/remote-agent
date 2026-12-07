// The decision on an approval, on the dark card (design-system §6 「终端卡」),
// wherever an approval is drawn: the home page's card, the session's dock
// and the approval's own page. 不允许 asks for a reason in place; once
// decided the card shrinks to one status line of Core's `PBCoreSessionCommandState`
// (unless Core's `holdOpenCard` keeps the deny form open during delivery/failure).
import RACore
import RAProto
import SwiftUI

/// Shared lifecycle helpers for Core's `PBCoreSessionCommandState`.
extension PBCoreSessionCommandState {
    var isRunning: Bool { busy || status == .pending }
    var isFailed: Bool { failed }

    /// Localized failure/status copy for non-dock slots (mode/model/rename sheets).
    var renderedErrorText: String {
        if hasErrorText {
            let text = errorText.rendered()
            if !text.isEmpty { return text }
        }
        if !isRunning && hasStatusText {
            let text = statusText.rendered()
            if !text.isEmpty { return text }
        }
        return errorCode
    }
}

/// Pure rule: closes a sheet/dialog/screen when Core's command slot advances strictly past `baseline`.
func shouldCloseAfterCommandSuccess(baseline: UInt64?, current: UInt64) -> Bool {
    guard let baseline else { return false }
    return current > baseline
}

/// Pure rule: `QuestionScreen` dismisses only when the command succeeded past `baseline` AND this was the last step.
func shouldDismissQuestionScreen(baseline: UInt64?, current: UInt64, isLastStep: Bool) -> Bool {
    shouldCloseAfterCommandSuccess(baseline: baseline, current: current) && isLastStep
}

/// Approval metadata + Core command state needed to decide or render a submitted decision line.
struct ApprovalTarget {
    let isHome: Bool
    let sessionId: String
    let approvalId: String
    let head: String
    let truncated: Bool
    let isSkeleton: Bool
    let locked: Bool
    let denySubmitDisabled: Bool
    let commandState: PBCoreSessionCommandState?
    let canAlwaysAllow: Bool
    let alwaysLabel: String
    let denyPlaceholder: String
    let denyingOpen: Bool
    let holdOpenCard: Bool

    init(sessionId: String, dock: PBSessionDockView) {
        let a = dock.approval
        self.isHome = false
        self.sessionId = sessionId
        self.approvalId = a.approvalID
        self.head = a.commandPreview.isEmpty ? a.toolName : a.commandPreview
        self.truncated = a.bodyTruncated
        self.isSkeleton = dock.isSkeleton
        self.locked = dock.locked
        self.denySubmitDisabled = a.denySubmitDisabled
        self.commandState = dock.hasCommand ? dock.command : nil
        self.canAlwaysAllow = a.canAlwaysAllow
        self.alwaysLabel = a.alwaysLabel.rendered()
        self.denyPlaceholder = a.denyReasonPlaceholder.rendered()
        self.denyingOpen = a.denyingOpen
        self.holdOpenCard = a.holdOpenCard
    }

    init(card: PBCoreAttentionCardView) {
        self.isHome = true
        self.sessionId = card.sessionID
        self.approvalId = card.approvalID
        self.head = card.toolName.isEmpty ? card.kindText.rendered() : card.toolName
        self.truncated = card.truncated
        self.isSkeleton = card.isSkeleton
        self.locked = card.locked
        self.denySubmitDisabled = card.denySubmitDisabled
        self.commandState = card.hasCommand ? card.command : nil
        self.canAlwaysAllow = card.alwaysKind != .unspecified
        self.alwaysLabel = card.alwaysLabel.rendered()
        self.denyPlaceholder = card.denyReasonPlaceholder.rendered()
        self.denyingOpen = card.denyingOpen
        self.holdOpenCard = card.holdOpenCard
    }

    var isRunning: Bool { commandState?.busy == true }
    var isFailed: Bool { commandState?.failed == true }
    var isSubmitted: Bool { isRunning || isFailed }
    var showCompactSubmitted: Bool { isSubmitted && !holdOpenCard }
    var resultText: String { commandState?.resultText.rendered() ?? "" }

    func editDeny(host: CoreHost, open: Bool) async {
        if isHome {
            await host.homeEditApprovalDeny(sessionID: sessionId, approvalID: approvalId, denyingOpen: open)
        } else {
            await host.editApprovalDeny(sessionID: sessionId, approvalID: approvalId, denyingOpen: open)
        }
    }

    func resolve(host: CoreHost, allow: Bool, always: Bool = false, denyReason: String = "") async {
        if isHome {
            await host.homeResolveApproval(sessionID: sessionId, approvalID: approvalId, allow: allow, always: always, denyReason: denyReason)
        } else {
            await host.resolveApproval(sessionID: sessionId, approvalID: approvalId, allow: allow, always: always, denyReason: denyReason)
        }
    }

    func retry(host: CoreHost) async {
        if isHome {
            await host.homeRetryAttention(sessionID: sessionId, itemID: approvalId)
        } else if let slot = commandState?.slotKey, !slot.isEmpty {
            await host.retrySessionCommand(sessionID: sessionId, slotKey: slot)
        }
    }

    func abandon(host: CoreHost) async {
        if isHome {
            await host.homeAbandonAttention(sessionID: sessionId, itemID: approvalId)
        } else if let slot = commandState?.slotKey, !slot.isEmpty {
            await host.abandonSessionCommand(sessionID: sessionId, slotKey: slot)
        }
    }
}

/// The reason field while refusing, the two buttons, and under them the "always allow" action when offered.
struct ApprovalDecision: View {
    let target: ApprovalTarget
    /// The command is not shown whole: 看完整命令 stands where 允许 would.
    var cut = false
    var onFull: () -> Void = {}
    /// Not known yet to be whole (not laid out): 允许 waits.
    var measured = true
    /// Docked command overflows its scroll area and has not been scrolled to the end yet.
    var scrollToBottomNeeded = false
    var onScrollToBottom: () -> Void = {}
    /// Debug override to start with the deny form open.
    var forceDenying = false
    /// The debug signals that press 允许 and 不允许 here.
    var signals = ("session.allow", "session.deny")
    @Environment(AccountContext.self) private var context
    @FocusState private var reasonFocus: Bool

    var body: some View {
        let denying = target.denyingOpen || forceDenying
        let locked = target.locked
        let sendingDeny = denying && target.isRunning
        let failedDeny = denying && target.isFailed
        VStack(alignment: .leading, spacing: 0) {
            if denying {
                TextField(target.denyPlaceholder, text: reason, axis: .vertical)
                    .lineLimit(1...4)
                    .font(.body)
                    .foregroundStyle(sendingDeny ? DS.ink2 : DS.ink)
                    .disabled(sendingDeny)
                    .focused($reasonFocus)
                    .padding(.horizontal, 14).padding(.vertical, 13)
                    .background(Color.white.opacity(0.1), in: RoundedRectangle(cornerRadius: DS.Radius.command, style: .continuous))
                    .padding(.bottom, 12)
                    .accessibilityLabel(L10n.approvalDenialReason())
                    .onAppear { reasonFocus = true }
            }
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 8) { row(denying: denying, locked: locked, blocked: target.truncated || !measured, sendingDeny: sendingDeny, failedDeny: failedDeny) }
                VStack(spacing: 8) { row(denying: denying, locked: locked, blocked: target.truncated || !measured, sendingDeny: sendingDeny, failedDeny: failedDeny) }
            }
            if failedDeny && !target.resultText.isEmpty {
                Text(target.resultText)
                    .font(.footnote)
                    .foregroundStyle(DS.red)
                    .padding(.top, 10)
            }
            if target.canAlwaysAllow && !denying && !cut && !scrollToBottomNeeded && measured && !target.truncated && !locked {
                LinkButton(target.alwaysLabel) { decide(true, always: true) }
                    .font(.subheadline)
                    .frame(maxWidth: .infinity)
                    .padding(.bottom, -8)
            }
        }
        // On a wide screen the row does not stretch past 480 (design-system §6 「终端卡」).
        .frame(maxWidth: 480, alignment: .leading)
        .frame(maxWidth: .infinity, alignment: .leading)
        .debugSignal(signals.0) { decide(true) }
        .debugSignal(signals.1) { decide(false, message: SessionDebug.text.trimmingCharacters(in: .whitespacesAndNewlines)) }
    }

    @ViewBuilder private func row(denying: Bool, locked: Bool, blocked: Bool, sendingDeny: Bool, failedDeny: Bool) -> some View {
        if denying {
            let denyLabel = sendingDeny ? L10n.approvalDenying() : (failedDeny ? L10n.approvalRetryDeny() : L10n.approvalDeny())
            Button(L10n.commonCancel()) { setDenying(false) }
                .buttonStyle(.darkCard())
                .disabled(sendingDeny)
            Button(denyLabel) { decide(false, message: context.sessionStore.reason(target.approvalId)) }
                .buttonStyle(.darkCard(primary: true))
                .disabled(target.denySubmitDisabled)
        } else {
            Button(L10n.approvalDeny()) { setDenying(true) }.buttonStyle(.darkCard()).disabled(locked)
            if cut {
                Button(L10n.approvalFullCommand(), action: onFull).buttonStyle(.darkCard(primary: true))
            } else if scrollToBottomNeeded {
                Button(L10n.approvalScrollToView(), action: onScrollToBottom)
                    .buttonStyle(.darkCard(primary: true))
                    .disabled(locked)
            } else {
                Button(L10n.approvalAllow()) { decide(true) }.buttonStyle(.darkCard(primary: true)).disabled(locked || blocked)
            }
        }
    }

    private var reason: Binding<String> {
        let store = context.sessionStore
        let id = target.approvalId
        return Binding(get: { store.reason(id) }, set: { store.setReason(id, $0) })
    }

    private func setDenying(_ open: Bool) {
        let host = context.coreHost
        let target = target
        Task { await target.editDeny(host: host, open: open) }
    }

    private func decide(_ allow: Bool, message: String = "", always: Bool = false) {
        guard !target.isSkeleton, !allow || (!target.truncated && measured && !scrollToBottomNeeded) else { return }
        SessionHaptics.tap()
        let host = context.coreHost
        let target = target
        Task { await target.resolve(host: host, allow: allow, always: always, denyReason: message) }
    }
}

/// Submitted: one line rendered directly from Core's `PBCoreSessionCommandState.resultText`,
/// with Retry / Cancel delegated to Core semantic actions.
struct ApprovalSubmitted: View {
    let target: ApprovalTarget
    /// Docked over the chat, with the shadow of what floats; on the home page it is in the list.
    var floating = true
    @Environment(AccountContext.self) private var context

    var body: some View {
        let st = target.commandState
        let failed = target.isFailed
        DarkCard(floating: floating) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                StatusMark(.waiting)
                Text(target.head).fontWeight(.semibold).foregroundStyle(DS.orange).lineLimit(1).layoutPriority(1)
                Text(target.resultText)
                    .foregroundStyle(failed ? DS.red : DS.ink2)
                    .frame(maxWidth: .infinity, alignment: .trailing)
                    .multilineTextAlignment(.trailing)
                if failed && st?.canRetry == true {
                    LinkButton(L10n.commonRetry()) {
                        let host = context.coreHost
                        let target = target
                        Task { await target.retry(host: host) }
                    }
                    .fontWeight(.semibold)
                }
                if failed && st?.canAbandon == true {
                    LinkButton(L10n.commonCancel()) {
                        let host = context.coreHost
                        let target = target
                        Task { await target.abandon(host: host) }
                    }
                }
            }
            .font(.footnote)
            .accessibilityElement(children: .combine)
        }
    }
}

/// What an approval would run, whole, and why: the dock's and the page's content, rendered from Core's `PBSessionApprovalDockView`.
struct ApprovalContent: View {
    let approval: PBSessionApprovalDockView
    var isSkeleton = false
    var denying = false

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            if isSkeleton {
                Text(L10n.sessionSkeleton()).font(.subheadline).foregroundStyle(DS.ink2)
            } else {
                CommandBlock(approval.body).accessibilityLabel(L10n.listStateIosCommandLabel(command: approval.body))
                if approval.bodyTruncated {
                    Text(L10n.approvalTruncated()).font(.footnote).foregroundStyle(DS.red).padding(.top, 8)
                }
                if !denying && !approval.description_p.isEmpty {
                    Text(approval.description_p).font(.subheadline).foregroundStyle(DS.ink2).padding(.top, 12)
                }
            }
        }
    }
}
