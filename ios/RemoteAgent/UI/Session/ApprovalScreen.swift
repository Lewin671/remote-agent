import RACore
import RAProto
import SwiftUI

private let approvalPageScrollSpaceID = "approvalPageScroll"
private let approvalPageBottomAnchorID = "approvalPageBottom"

/// 审批详情: an approval on a page of its own, as opened from a link, rendered
/// from Core's `PBSessionViewModel.dock` and decided via Core semantic actions.
struct ApprovalScreen: View {
    let session: String
    let approval: String

    @Environment(AccountContext.self) private var context
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var visibleHeight: CGFloat = 0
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
                isHome: false,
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
        let titleText = header.flatMap { $0.found ? $0.title.rendered() : nil } ?? L10n.approvalDetails()
        let urgent = matchingDock?.urgent == true
        let leftText = matchingDock.flatMap { $0.hasTimeLeftPlain ? $0.timeLeftPlain.rendered() : nil } ?? ""
        let subtitle = header?.found == true
            ? titleText + (leftText.isEmpty ? "" : " · \(leftText)")
            : nil
        Page {
            VStack(spacing: 0) {
                ConnectionBar()
                if let dock = matchingDock {
                    if dock.isSkeleton {
                        PageNote(L10n.sessionSkeleton())
                    } else {
                        let target = ApprovalTarget(sessionId: session, dock: dock, isPage: true)
                        let actions = target.actions
                        let bodyVersion = actions.bodyVersion
                        ScrollViewReader { proxy in
                            pageScrollView(dock: dock, target: target, actions: actions, bodyVersion: bodyVersion, proxy: proxy)
                        }
                        .onChange(of: bodyVersion) { _, _ in
                            lastReport = ""
                        }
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
                } else if header?.absentStage == .missing {
                    PageNote(header?.absentTitle.rendered() ?? L10n.commonCannotFindThisSession())
                } else if vm?.timeline.loaded == true || (dock != nil && vm?.timeline.loading == false) {
                    handled
                } else {
                    PageNote(L10n.projectsReadingDirectory())
                }
            }
        }
        .environment(\.sessionAgent, header.flatMap { $0.agent != .unspecified ? $0.agent : nil } ?? defaultAgent)
        .navBar(
            L10n.approvalDetails(),
            subtitle: subtitle,
            subtitleColor: urgent ? DS.waitInk : nil
        )
        .followCoreSession(session)
        .sessionSamples(session)
    }

    @ViewBuilder
    private func pageScrollView(
        dock: PBSessionDockView,
        target: ApprovalTarget,
        actions: PBCoreApprovalActionsView,
        bodyVersion: String,
        proxy: ScrollViewProxy
    ) -> some View {
        let base = ScrollView {
            VStack(spacing: 0) {
                Group {
                    if actions.showSubmitted {
                        ApprovalSubmitted(target: target)
                    } else {
                        WaitingCard {
                            WaitingCardHead(kind: dock.title.rendered())
                            ApprovalContent(approval: dock.approval, isSkeleton: dock.isSkeleton, denying: actions.showDenyForm)
                                .textSelection(.enabled)
                                .padding(.top, 14)
                            ApprovalDecision(
                                target: target,
                                onScrollToBottom: {
                                    withAnimation(reduceMotion ? nil : Motion.enter()) {
                                        proxy.scrollTo(approvalPageBottomAnchorID, anchor: .bottom)
                                    }
                                }
                            )
                            .padding(.top, 16)
                        }
                    }
                }
                .padding(.horizontal, DS.Space.card).padding(.vertical, 12)
                .readableColumn()
                Color.clear.frame(height: 1).id(approvalPageBottomAnchorID)
            }
            .onGeometryChange(for: CGRect.self) { g in
                g.frame(in: .named(approvalPageScrollSpaceID))
            } action: { rect in
                guard visibleHeight > 0 else { return }
                let state = DockScrollState.fromContentFrame(rect, visibleHeight: visibleHeight)
                if state.measured {
                    reportLayout(bodyVersion: bodyVersion, measured: true, overflows: state.needsScroll, atBottom: state.isAtBottom)
                }
            }
        }
        .coordinateSpace(name: approvalPageScrollSpaceID)
        .scrollDismissesKeyboard(.interactively)
        .onGeometryChange(for: CGFloat.self) { g in
            g.size.height
        } action: { h in
            visibleHeight = h
        }

        if #available(iOS 18, *) {
            base.onScrollGeometryChange(for: DockScrollState.self) { g in
                DockScrollState.fromScrollGeometry(
                    contentHeight: g.contentSize.height,
                    visibleHeight: g.containerSize.height,
                    offsetY: g.contentOffset.y,
                    topInset: g.contentInsets.top,
                    bottomInset: g.contentInsets.bottom
                )
            } action: { _, state in
                if state.measured {
                    reportLayout(bodyVersion: bodyVersion, measured: true, overflows: state.needsScroll, atBottom: state.isAtBottom)
                }
            }
        } else {
            base
        }
    }

    @ViewBuilder private var handled: some View {
        let kept = context.sessionStore.reason(approval)
        VStack(spacing: 0) {
            Text(L10n.sessionApprovalResolved()).font(.subheadline).ink(DS.ink2).multilineTextAlignment(.center)
            if !kept.isEmpty {
                // What was being typed is the user's: kept to be copied, not sent anywhere.
                Code(kept).textSelection(.enabled).padding(.top, 16)
                TextAction(L10n.commonCopy(), alignment: .center) { UIPasteboard.general.string = kept }
            }
        }
        .frame(maxWidth: .infinity)
        .padding(24)
        .readableColumn()
    }
}
