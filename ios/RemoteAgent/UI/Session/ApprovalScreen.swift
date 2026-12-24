import RACore
import RAProto
import SwiftUI

/// 审批详情: an approval on a page of its own, as opened from a link, rendered
/// from Core's `PBSessionViewModel.dock` and decided via Core semantic actions.
struct ApprovalScreen: View {
    let session: String
    let approval: String

    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @Environment(\.page) private var page
    /// Answered here, it goes back to the session, as a question's page does. Handled elsewhere or out of time, it stays and says so.
    @State private var decided = false
    @State private var lastReport = ""

    private func reportLayout(bodyVersion: String, measured: Bool, overflows: Bool, atBottom: Bool) {
        guard !approval.isEmpty, !bodyVersion.isEmpty, bodyVersion != "skeleton" else { return }
        let key = "\(approval)|\(bodyVersion)|\(measured)|\(overflows)|\(atBottom)"
        guard key != lastReport else { return }
        lastReport = key
        let host = context.coreHost
        let sid = session
        let aid = approval
        let seq = host.nextApprovalLayoutSeq()
        Task {
            await host.reportApprovalLayout(
                sessionID: sid,
                approvalID: aid,
                isPage: true,
                bodyVersion: bodyVersion,
                measured: measured,
                overflows: overflows,
                atBottom: atBottom,
                reportSeq: seq
            )
        }
    }

    var body: some View {
        let vm = context.core.sessions[session]
        let header = vm?.header
        let dock = vm?.dock
        let matchingDock = dock.flatMap { $0.hasItem_p && $0.kind == .approval && $0.approval.approvalID == approval ? $0 : nil }
        Page {
            VStack(spacing: 0) {
                ConnectionBar()
                if let dock = matchingDock {
                    if dock.isSkeleton { PageNote(L10n.sessionSkeleton()) } else { card(dock) }
                } else if header?.absentStage == .missing {
                    PageNote(header?.absentTitle.rendered() ?? L10n.commonCannotFindThisSession())
                } else if vm?.timeline.loaded == true || (dock != nil && vm?.timeline.loading == false) {
                    if !decided { handled }
                } else {
                    PageNote(L10n.projectsReadingDirectory())
                }
            }
        }
        .environment(\.sessionAgent, header.flatMap { $0.agent != .unspecified ? $0.agent : nil } ?? defaultAgent)
        .navBar(
            L10n.approvalDetails(),
            subtitle: header.flatMap { $0.found ? $0.title.rendered() : nil }
        )
        .followCoreSession(session)
        .sessionSamples(session)
        .onChange(of: matchingDock == nil) { _, gone in
            if gone, decided { nav.back(from: page) }
        }
    }

    @ViewBuilder private func card(_ dock: PBSessionDockView) -> some View {
        let target = ApprovalTarget(sessionId: session, dock: dock, isPage: true)
        let actions = target.actions
        let bodyVersion = actions.bodyVersion
        if actions.showSubmitted {
            ApprovalSubmitted(target: target)
                .padding(.horizontal, DS.Space.card).padding(.top, 8)
                .readableColumn()
        } else {
            WaitingPageCard(
                head: WaitingCardHead(
                    kind: dock.title.rendered(), right: dock.meta.rendered(),
                    note: DockNote(text: dock.timeLeftPlain.rendered(), urgent: dock.urgent)
                ),
                onRead: { reportLayout(bodyVersion: bodyVersion, measured: true, overflows: $0.overflows, atBottom: $0.atBottom) }
            ) {
                ApprovalContent(approval: dock.approval, denying: actions.showDenyForm).textSelection(.enabled)
            } actions: { toEnd in
                ApprovalDecision(target: target, onScrollToBottom: toEnd, onDecided: { decided = true })
            }
            .id(bodyVersion)
            .onDisappear {
                lastReport = ""
                reportLayout(bodyVersion: bodyVersion, measured: false, overflows: false, atBottom: false)
            }
            .onAppear {
                if SessionDebug.shows("reason") && !actions.showDenyForm {
                    Task {
                        await context.coreHost.editApprovalDeny(sessionID: session, approvalID: approval, denyingOpen: true)
                    }
                }
            }
        }
    }

    @ViewBuilder private var handled: some View {
        let kept = context.sessionStore.reason(approval)
        PageNote(L10n.sessionApprovalResolved())
        if !kept.isEmpty {
            // What was being typed is the user's: kept to be copied, not sent anywhere.
            VStack(spacing: 0) {
                Code(kept).textSelection(.enabled)
                TextAction(L10n.commonCopy(), alignment: .center) { UIPasteboard.general.string = kept }
            }
            .padding(.horizontal, DS.Space.card)
            .readableColumn()
        }
    }
}
