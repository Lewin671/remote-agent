#if DEBUG
import Foundation
import os
import RACore
import RAProto
import SwiftUI
import Testing
import UIKit

@testable import RemoteAgent

private struct ComposerWrapper: View {
    let sessionID: String
    let vm: PBSessionViewModel
    @FocusState private var focused: Bool

    var body: some View {
        SessionComposer(
            sessionID: sessionID,
            header: vm.header,
            composer: vm.composer,
            actions: vm.actions,
            focus: $focused
        )
    }
}

@MainActor
@Observable
private final class ApprovalDockHarnessState {
    var dock: PBSessionDockView
    var open = true
    var measured = false
    var scrollToBottomNeeded = false

    init(dock: PBSessionDockView) { self.dock = dock }
}

private struct ApprovalDockHarnessView: View {
    @Bindable var state: ApprovalDockHarnessState

    var body: some View {
        ApprovalDock(
            sessionID: "s-gate",
            dock: state.dock,
            open: $state.open,
            onOpen: {},
            onGateChangeForTest: { measured, needed in
                state.measured = measured
                state.scrollToBottomNeeded = needed
            }
        )
        .environment(\.chatHeight, 400)
        .frame(maxHeight: .infinity, alignment: .bottom)
    }
}

@MainActor
@Suite(.timeLimit(.minutes(1))) struct SessionViewTests {
    nonisolated private static let goldenNames = [
        "session_long_window",
        "session_approval_flow",
        "session_question_plan",
        "session_queue_retry",
        "session_scheduled_fold",
        "session_cli_error_turn",
    ]

    private func render<V: View>(_ view: V, width: CGFloat = 390) {
        let host = UIHostingController(rootView: view)
        let size = host.sizeThatFits(in: CGSize(width: width, height: 1200))
        #expect(size.width <= width + 0.5)
        host.view.frame = CGRect(x: 0, y: 0, width: width, height: 844)
        host.view.setNeedsLayout()
        host.view.layoutIfNeeded()
    }

    @Test(arguments: SessionViewTests.goldenNames)
    func goldenSessionViewModelsRenderAllPanelsCleanly(name: String) async {
        let steps = ScreenGoldens.sessions(name)
        #expect(!steps.isEmpty)

        let remote = Demo.remote()
        let suite = "session-golden-" + UUID().uuidString
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let settings = SettingsStore(defaults: defaults)
        let model = AppModel(settings: settings)
        let world = Demo.world(.everyday, now: 1_791_000_000_000)
        model.showDemo(account: Demo.account, remote: remote, world: world, events: [:])
        await withAsyncCleanup({ await model.closeAsyncForTest() }) {
            guard let context = model.context else { Issue.record("missing context"); return }
            let nav = Navigator()

            for vm in steps {
                context.core.sessions[vm.sessionID] = vm

                render(
                    ChatPane(
                        sessionID: vm.sessionID,
                        vm: vm,
                        onTerminal: {},
                        onLoadEarlier: { _, _ in },
                        onToggleGroup: { _ in }
                    )
                    .environment(model)
                    .environment(context)
                    .environment(nav)
                )

                render(
                    ComposerWrapper(sessionID: vm.sessionID, vm: vm)
                        .environment(model)
                        .environment(context)
                        .environment(nav)
                )

                if vm.hasDock, vm.dock.hasItem_p {
                    switch vm.dock.kind {
                    case .approval:
                        render(
                            ApprovalDock(
                                sessionID: vm.sessionID,
                                dock: vm.dock,
                                open: .constant(true),
                                onOpen: {}
                            )
                            .environment(model)
                            .environment(context)
                            .environment(nav)
                        )
                        render(
                            ApprovalScreen(session: vm.sessionID, approval: vm.dock.approval.approvalID)
                                .environment(model)
                                .environment(context)
                                .environment(nav)
                        )
                    case .question:
                        render(
                            QuestionDock(
                                sessionID: vm.sessionID,
                                dock: vm.dock,
                                open: .constant(true),
                                onOpen: {},
                                onTerminal: {},
                                onLong: {}
                            )
                            .environment(model)
                            .environment(context)
                            .environment(nav)
                        )
                        render(
                            QuestionScreen(session: vm.sessionID, question: vm.dock.question.questionID)
                                .environment(model)
                                .environment(context)
                                .environment(nav)
                        )
                    case .plan:
                        render(
                            PlanDock(
                                sessionID: vm.sessionID,
                                dock: vm.dock,
                                open: .constant(true),
                                onOpen: {},
                                onFull: {}
                            )
                            .environment(model)
                            .environment(context)
                            .environment(nav)
                        )
                        render(
                            PlanScreen(session: vm.sessionID)
                                .environment(model)
                                .environment(context)
                                .environment(nav)
                        )
                    case .terminalPopup:
                        render(
                            PopupDock(
                                dock: vm.dock,
                                open: .constant(true),
                                onOpen: {},
                                onTerminal: {}
                            )
                            .environment(model)
                            .environment(context)
                            .environment(nav)
                        )
                    case .unspecified, .UNRECOGNIZED:
                        break
                    }
                }

                if !vm.actions.modeChoices.isEmpty {
                    render(
                        SessionModeSheet(sessionID: vm.sessionID, onClose: {})
                            .environment(model)
                            .environment(context)
                            .environment(nav)
                    )
                }
                if !vm.actions.modelChoices.isEmpty {
                    render(
                        SessionModelSheet(sessionID: vm.sessionID, onClose: {})
                            .environment(model)
                            .environment(context)
                            .environment(nav)
                    )
                }
            }
            await model.logout()
        }
    }

    @Test func goldenSessionContentsCaptureWindowDockRetryFoldAndErrorStates() {
        let longWin = ScreenGoldens.session("session_long_window")
        #expect(longWin.timeline.totalItems > Int32(longWin.timeline.items.count))
        #expect(longWin.timeline.canLoadEarlier)

        let approvals = ScreenGoldens.sessions("session_approval_flow")
        #expect(approvals.contains { $0.dock.kind == .approval })

        let qp = ScreenGoldens.sessions("session_question_plan")
        #expect(qp.contains { $0.dock.kind == .question })
        #expect(qp.contains { $0.dock.kind == .plan })

        let queueRetry = ScreenGoldens.sessions("session_queue_retry")
        #expect(queueRetry.contains { $0.composer.pendingTray.totalCount > 0 })

        let folded = ScreenGoldens.sessions("session_scheduled_fold")
        #expect(folded.contains { vm in
            vm.timeline.items.contains {
                if case .quietScheduledGroup = $0.kind { return true }
                return false
            }
        })

        let err = ScreenGoldens.sessions("session_cli_error_turn")
        #expect(err.contains { vm in
            vm.timeline.items.contains {
                if case .errorLine = $0.kind { return true }
                return false
            }
        })
    }

    @Test func refCountedSessionWatchesMergeWindowsAndCoreSessionCommandsDispatch() async throws {
        let remote = Demo.remote()
        let world = Demo.world(.everyday, now: 1_791_000_000_000)
        let defaults = UserDefaults(suiteName: "session-watch-" + UUID().uuidString)!
        let model = AppModel(settings: SettingsStore(defaults: defaults))
        model.showDemo(account: Demo.account, remote: remote, world: world, events: Demo.events(.everyday, now: 1_791_000_000_000))
        defer { ImageCenter.remove(remote) }
        let context = try #require(model.context)
        let sid = try #require(world.sessions.keys.sorted().first)

        // Two simultaneous watchers (e.g. SessionScreen + ScheduleResultCard) share one Core watch
        // and merge limit / expanded groups / revealRunID cleanly.
        let t1 = await context.coreHost.acquireSessionWatch(sid, initialWindow: .with {
            $0.limit = 80
            $0.expandedGroupIds = ["g1"]
        })
        let t2 = await context.coreHost.acquireSessionWatch(sid, initialWindow: .with {
            $0.limit = 160
            $0.revealRunID = "run-9"
            $0.expandedGroupIds = ["g2"]
        })
        try await awaitObservable("core renders initial watched session") {
            context.core.sessions[sid] != nil
        }

        await context.coreHost.openSession(sid, refreshModels: false)
        await context.coreHost.loadEarlierSessionHistory(sid)

        // Release first watcher: second still keeps the session live.
        await context.coreHost.releaseSessionWatch(t1)
        #expect(context.core.sessions[sid] != nil)

        // Dispatch semantic actions via CoreHost in demo mode and assert the exact Core events emitted.
        let captured = OSAllocatedUnfairLock(initialState: [PBCoreEvent]())
        await context.coreHost.setDebugEventObserver { ev in
            captured.withLock { $0.append(ev) }
        }
        await withAsyncCleanup({ await context.coreHost.setDebugEventObserver(nil) }) {
            await context.coreHost.setDraftText(scope: .session(sid), text: "ping")
            await context.coreHost.sendSessionDraft(sessionID: sid, mode: .steer)
            await context.coreHost.renameSession(sessionID: sid, title: "Renamed in test")
            await context.coreHost.setApprovalMode(sessionID: sid, mode: .auto)
            await context.coreHost.sessionSimpleCommand(sessionID: sid, kind: .interrupt)

            let events = captured.withLock { $0 }
            #expect(events.contains {
                if case .sessionRename(let r)? = $0.session.event { return r.sessionID == sid && r.title == "Renamed in test" }
                return false
            })
            #expect(events.contains {
                if case .sessionSetApprovalMode(let m)? = $0.session.event { return m.sessionID == sid && m.mode == .auto }
                return false
            })
            #expect(events.contains {
                if case .sessionSimpleCommand(let s)? = $0.session.event { return s.sessionID == sid && s.kind == .interrupt }
                return false
            })
        }

        await context.coreHost.releaseSessionWatch(t2)
        await model.logout()
    }

    @Test func semanticActionsDispatchExactCoreEventsAndFields() async throws {
        let remote = Demo.remote()
        let defaults = UserDefaults(suiteName: "session-semantic-dispatch-" + UUID().uuidString)!
        let model = AppModel(settings: SettingsStore(defaults: defaults))
        model.showDemo(account: Demo.account, remote: remote, world: Demo.world(.everyday, now: 1_791_000_000_000), events: [:])
        defer { ImageCenter.remove(remote) }
        let context = try #require(model.context)
        let host = context.coreHost

        let captured = OSAllocatedUnfairLock(initialState: [PBCoreEvent]())
        await host.setDebugEventObserver { ev in
            captured.withLock { $0.append(ev) }
        }

        await host.editApprovalDeny(sessionID: "s1", approvalID: "a1", denyingOpen: true)
        await host.resolveApproval(sessionID: "s1", approvalID: "a1", allow: false, always: false, denyReason: "no thanks")
        await host.toggleQuestionOption(sessionID: "s1", questionID: "q1", optionNum: 2)
        await host.answerQuestion(sessionID: "s1", questionID: "q1", optionNum: 1)
        await host.answerQuestion(sessionID: "s1", questionID: "q2", optionNums: [1, 3])
        await host.answerPlan(sessionID: "s1", choice: .clearAndImplement)
        await host.sessionSimpleCommand(sessionID: "s1", kind: .compact)
        await host.renameSession(sessionID: "s1", title: "New Title")
        await host.setApprovalMode(sessionID: "s1", mode: .fullAccess)
        await host.setSessionModel(sessionID: "s1", model: "claude-sonnet-5-5", effort: "high")
        await host.retrySessionCommand(sessionID: "s1", slotKey: "question:s1:q1#0")
        await host.homeEditApprovalDeny(sessionID: "s2", approvalID: "a2", denyingOpen: true)
        await host.homeResolveApproval(sessionID: "s2", approvalID: "a2", allow: true, always: true, denyReason: "")
        await host.homeAnswerQuestion(sessionID: "s2", questionID: "q3", optionNum: 2)
        await host.homeRetryAttention(sessionID: "s2", itemID: "q3")
        await host.homeAbandonAttention(sessionID: "s2", itemID: "a2")

        // ApprovalTarget routes session vs home actions without duplicating call-site branches.
        let sessionDock = PBSessionDockView.with {
            $0.hasItem_p = true
            $0.kind = .approval
            $0.approval = .with { $0.approvalID = "a-sess" }
            $0.command = .with { $0.slotKey = "approval:s3:a-sess" }
        }
        let sessionTarget = ApprovalTarget(sessionId: "s3", dock: sessionDock)
        await sessionTarget.editDeny(host: host, open: true)
        await sessionTarget.resolve(host: host, allow: true, always: false, denyReason: "")
        await sessionTarget.retry(host: host)
        await sessionTarget.abandon(host: host)

        let homeCard = PBCoreAttentionCardView.with {
            $0.sessionID = "s4"
            $0.approvalID = "a-home"
        }
        let homeTarget = ApprovalTarget(card: homeCard)
        await homeTarget.editDeny(host: host, open: false)
        await homeTarget.resolve(host: host, allow: false, always: false, denyReason: "stop")
        await homeTarget.retry(host: host)
        await homeTarget.abandon(host: host)

        await host.setDebugEventObserver(nil)
        let evs = captured.withLock { $0 }

        #expect(evs.contains {
            if case .sessionEditApprovalDeny(let a)? = $0.session.event { return a.sessionID == "s1" && a.approvalID == "a1" && a.denyingOpen }
            return false
        })
        #expect(evs.contains {
            if case .sessionResolveApproval(let a)? = $0.session.event {
                return a.sessionID == "s1" && a.approvalID == "a1" && !a.allow && !a.always && a.denyReason == "no thanks"
            }
            return false
        })
        #expect(evs.contains {
            if case .sessionToggleQuestionOption(let q)? = $0.session.event { return q.sessionID == "s1" && q.questionID == "q1" && q.optionNum == 2 }
            return false
        })
        #expect(evs.contains {
            if case .sessionAnswerQuestion(let q)? = $0.session.event { return q.sessionID == "s1" && q.questionID == "q1" && q.optionNum == 1 && q.optionNums.isEmpty }
            return false
        })
        #expect(evs.contains {
            if case .sessionAnswerQuestion(let q)? = $0.session.event { return q.sessionID == "s1" && q.questionID == "q2" && q.optionNum == 0 && q.optionNums == [1, 3] }
            return false
        })
        #expect(evs.contains {
            if case .sessionAnswerPlan(let p)? = $0.session.event { return p.sessionID == "s1" && p.choice == .clearAndImplement }
            return false
        })
        #expect(evs.contains {
            if case .sessionSimpleCommand(let s)? = $0.session.event { return s.sessionID == "s1" && s.kind == .compact }
            return false
        })
        #expect(evs.contains {
            if case .sessionRename(let r)? = $0.session.event { return r.sessionID == "s1" && r.title == "New Title" }
            return false
        })
        #expect(evs.contains {
            if case .sessionSetApprovalMode(let m)? = $0.session.event { return m.sessionID == "s1" && m.mode == .fullAccess }
            return false
        })
        #expect(evs.contains {
            if case .sessionSetModel(let m)? = $0.session.event { return m.sessionID == "s1" && m.model == "claude-sonnet-5-5" && m.effort == "high" }
            return false
        })
        #expect(evs.contains {
            if case .sessionRetryCommand(let r)? = $0.session.event { return r.sessionID == "s1" && r.slotKey == "question:s1:q1#0" }
            return false
        })
        #expect(evs.contains {
            if case .homeEditApprovalDeny(let h)? = $0.navigation.event { return h.sessionID == "s2" && h.approvalID == "a2" && h.denyingOpen }
            return false
        })
        #expect(evs.contains {
            if case .homeResolveApproval(let h)? = $0.navigation.event { return h.sessionID == "s2" && h.approvalID == "a2" && h.allow && h.always }
            return false
        })
        #expect(evs.contains {
            if case .homeAnswerQuestion(let h)? = $0.navigation.event { return h.sessionID == "s2" && h.questionID == "q3" && h.optionNum == 2 }
            return false
        })
        #expect(evs.contains {
            if case .homeRetryAttention(let h)? = $0.navigation.event { return h.sessionID == "s2" && h.itemID == "q3" }
            return false
        })
        #expect(evs.contains {
            if case .homeAbandonAttention(let h)? = $0.navigation.event { return h.sessionID == "s2" && h.itemID == "a2" }
            return false
        })
        // ApprovalTarget session vs home routing
        #expect(evs.contains {
            if case .sessionRetryCommand(let r)? = $0.session.event { return r.sessionID == "s3" && r.slotKey == "approval:s3:a-sess" }
            return false
        })
        #expect(evs.contains {
            if case .sessionAbandonCommand(let a)? = $0.session.event { return a.sessionID == "s3" && a.slotKey == "approval:s3:a-sess" }
            return false
        })
        #expect(evs.contains {
            if case .homeResolveApproval(let h)? = $0.navigation.event { return h.sessionID == "s4" && h.approvalID == "a-home" && !h.allow && h.denyReason == "stop" }
            return false
        })
        #expect(evs.contains {
            if case .homeRetryAttention(let h)? = $0.navigation.event { return h.sessionID == "s4" && h.itemID == "a-home" }
            return false
        })
        #expect(evs.contains {
            if case .homeAbandonAttention(let h)? = $0.navigation.event { return h.sessionID == "s4" && h.itemID == "a-home" }
            return false
        })

        await model.logout()
    }

    @Test func commandCloseDismissAndMultiSelectGuardRules() {
        // Sheet / dialog / plan close rule: strict advancement past baseline.
        #expect(!shouldCloseAfterCommandSuccess(baseline: nil, current: 1))
        #expect(!shouldCloseAfterCommandSuccess(baseline: 0, current: 0))
        #expect(!shouldCloseAfterCommandSuccess(baseline: 5, current: 5))
        #expect(!shouldCloseAfterCommandSuccess(baseline: 5, current: 4))
        #expect(shouldCloseAfterCommandSuccess(baseline: 5, current: 6))

        // QuestionScreen dismiss rule: requires both seq advancement AND isLastStep.
        #expect(!shouldDismissQuestionScreen(baseline: nil, current: 2, isLastStep: true))
        #expect(!shouldDismissQuestionScreen(baseline: 1, current: 1, isLastStep: true))
        #expect(!shouldDismissQuestionScreen(baseline: 1, current: 2, isLastStep: false))
        #expect(shouldDismissQuestionScreen(baseline: 1, current: 2, isLastStep: true))

        // Shared command error text prefers the actual reason (errorText), then Core's generic
        // statusText, then errorCode, matching the web.
        let errorFirst = PBCoreSessionCommandState.with {
            $0.status = .unknown
            $0.frozen = true
            $0.statusText = .with { $0.literal = "expired status copy" }
            $0.errorText = .with { $0.literal = "raw transport error" }
            $0.errorCode = "ERR_NET"
        }
        #expect(errorFirst.renderedErrorText == "raw transport error")

        let statusFallback = PBCoreSessionCommandState.with {
            $0.status = .unknown
            $0.frozen = true
            $0.statusText = .with { $0.literal = "expired status copy" }
            $0.errorCode = "ERR_NET"
        }
        #expect(statusFallback.renderedErrorText == "expired status copy")

        let errorFallback = PBCoreSessionCommandState.with {
            $0.status = .failed
            $0.errorText = .with { $0.literal = "server rejected" }
            $0.errorCode = "ERR_500"
        }
        #expect(errorFallback.renderedErrorText == "server rejected")

        let codeFallback = PBCoreSessionCommandState.with {
            $0.status = .failed
            $0.errorCode = "ERR_OFFLINE"
        }
        #expect(codeFallback.renderedErrorText == "ERR_OFFLINE")
    }

    @Test func homeFocusCardsRenderAllPhasesCleanly() async throws {
        let remote = Demo.remote()
        let defaults = UserDefaults(suiteName: "home-focus-cards-" + UUID().uuidString)!
        let model = AppModel(settings: SettingsStore(defaults: defaults))
        model.showDemo(account: Demo.account, remote: remote, world: Demo.world(.everyday, now: 1_791_000_000_000), events: [:])
        defer { ImageCenter.remove(remote) }
        let context = try #require(model.context)
        let nav = Navigator()

        let baseQuestion = PBCoreHomeQuestionCardView.with {
            $0.sessionID = "s-q"
            $0.questionID = "q-1"
            $0.badgeText = .with { $0.literal = "在问你" }
            $0.timeText = .with { $0.literal = "刚刚" }
            $0.title = .with { $0.literal = "Question Session" }
            $0.where = .with { $0.literal = "Mac · repo" }
            $0.header = "Choice"
            $0.questionText = "Which target should run?"
            $0.canAnswer = true
            $0.options = [
                .with { $0.optionNum = 1; $0.label = "Unit"; $0.description_p = "Fast"; $0.recommended = true },
                .with { $0.optionNum = 2; $0.label = "All"; $0.description_p = "Full suite" },
            ]
        }
        for phase in [PBCoreHomeFocusPhase.idle, .submitting, .failed, .resolvedThisClient, .resolvedElsewhere] {
            var q = baseQuestion
            q.phase = phase
            q.pickedOptionNum = phase == .submitting || phase == .failed ? 1 : 0
            q.highlightedOptionNum = phase == .submitting || phase == .failed ? 1 : 0
            q.canRetry = phase == .failed
            q.errorText = .with { $0.literal = phase == .failed ? "network error" : "" }
            q.resolutionText = .with { $0.literal = "已回答" }
            render(
                HomeQuestionCard(question: q)
                    .environment(model)
                    .environment(context)
                    .environment(nav)
            )
        }

        let baseCard = PBCoreAttentionCardView.with {
            $0.sessionID = "s-a"
            $0.approvalID = "a-1"
            $0.kindText = .with { $0.literal = "审批" }
            $0.title = .with { $0.literal = "Approval Session" }
            $0.where = .with { $0.literal = "Mac · repo" }
            $0.body = "echo hi"
            $0.description_p = "Run test echo"
        }
        for phase in [PBCoreHomeFocusPhase.idle, .resolvedThisClient, .resolvedElsewhere] {
            var c = baseCard
            c.phase = phase
            c.denyingOpen = phase == .idle
            c.resolutionText = .with { $0.literal = "已允许" }
            render(
                HomeApprovalCard(card: c)
                    .environment(model)
                    .environment(context)
                    .environment(nav)
            )
        }
        await model.logout()
    }

    @Test func approvalDockScrollGateBlocksAllowUntilScrolledToBottomAndLatches() {
        // Unmeasured: allow must remain blocked until geometry is measured.
        let unmeasured = approvalDockScrollGate(denying: false, truncated: false, scroll: DockScrollState(), seenBottom: false)
        #expect(!unmeasured.measured)
        #expect(!unmeasured.scrollToBottomNeeded)

        // Short command fits inside visible height: immediately at bottom, no scroll gate.
        let shortScroll = DockScrollState.fromScrollGeometry(
            contentHeight: 120, visibleHeight: 240, offsetY: 0, topInset: 0, bottomInset: 0
        )
        #expect(!shortScroll.needsScroll)
        #expect(shortScroll.isAtBottom)
        let shortGate = approvalDockScrollGate(denying: false, truncated: false, scroll: shortScroll, seenBottom: true)
        #expect(shortGate.measured && !shortGate.scrollToBottomNeeded)

        // Long command at top: requires scrolling to bottom before Allow / Always Allow.
        let topScroll = DockScrollState.fromScrollGeometry(
            contentHeight: 600, visibleHeight: 240, offsetY: 0, topInset: 0, bottomInset: 0
        )
        #expect(topScroll.needsScroll)
        #expect(!topScroll.isAtBottom)
        let blockedGate = approvalDockScrollGate(denying: false, truncated: false, scroll: topScroll, seenBottom: false)
        #expect(blockedGate.measured && blockedGate.scrollToBottomNeeded)

        // Denying or truncated bypasses the scroll-to-bottom button (deny is always allowed; truncated disables allow).
        let denyGate = approvalDockScrollGate(denying: true, truncated: false, scroll: topScroll, seenBottom: false)
        #expect(denyGate.measured && !denyGate.scrollToBottomNeeded)
        let truncGate = approvalDockScrollGate(denying: false, truncated: true, scroll: topScroll, seenBottom: false)
        #expect(truncGate.measured && !truncGate.scrollToBottomNeeded)

        // Scrolled to bottom (within 8pt tolerance): isAtBottom latches seenBottom.
        let bottomScroll = DockScrollState.fromScrollGeometry(
            contentHeight: 600, visibleHeight: 240, offsetY: 356, topInset: 0, bottomInset: 0
        )
        #expect(bottomScroll.isAtBottom)

        // Once seenBottom is latched, scrolling back up keeps Allow unlocked.
        let latchedGate = approvalDockScrollGate(denying: false, truncated: false, scroll: topScroll, seenBottom: true)
        #expect(latchedGate.measured && !latchedGate.scrollToBottomNeeded)

        // iOS 17 content-frame fallback matches the same bottom threshold.
        let frameTop = DockScrollState.fromContentFrame(CGRect(x: 0, y: 0, width: 320, height: 600), visibleHeight: 240)
        #expect(frameTop.needsScroll && !frameTop.isAtBottom)
        let frameBottom = DockScrollState.fromContentFrame(CGRect(x: 0, y: -360, width: 320, height: 600), visibleHeight: 240)
        #expect(frameBottom.isAtBottom)
    }

    @Test func approvalDockScrollTrackerResetsAcrossEqualHeightApprovalsAndIgnoresSkeleton() {
        var tracker = ApprovalDockScrollTracker()
        let short = DockScrollState.fromScrollGeometry(contentHeight: 80, visibleHeight: 80, offsetY: 0, topInset: 0, bottomInset: 0)
        let longTop = DockScrollState.fromScrollGeometry(contentHeight: 600, visibleHeight: 240, offsetY: 0, topInset: 0, bottomInset: 0)

        // Approval A (short) latches bottom and unlocks immediately.
        tracker.sync(approvalID: "a1", isSkeleton: false, isOpen: true)
        tracker.record(short, approvalID: "a1", isSkeleton: false)
        let gateA = tracker.gate(approvalID: "a1", isSkeleton: false, denying: false, truncated: false)
        #expect(gateA.measured && !gateA.scrollToBottomNeeded)

        // Switching to Approval B starts unmeasured (never inherits A), then equal-height measurement unlocks B.
        let gateBBeforeSync = tracker.gate(approvalID: "a2", isSkeleton: false, denying: false, truncated: false)
        #expect(!gateBBeforeSync.measured)
        tracker.sync(approvalID: "a2", isSkeleton: false, isOpen: true)
        tracker.record(short, approvalID: "a2", isSkeleton: false)
        let gateB = tracker.gate(approvalID: "a2", isSkeleton: false, denying: false, truncated: false)
        #expect(gateB.measured && !gateB.scrollToBottomNeeded)

        // Skeleton approval with short placeholder must never latch its approvalID.
        tracker.sync(approvalID: "a3", isSkeleton: true, isOpen: true)
        tracker.record(short, approvalID: "a3", isSkeleton: true)
        #expect(!tracker.seenBottomIDs.contains("a3"))
        tracker.sync(approvalID: "a3", isSkeleton: false, isOpen: true)
        tracker.record(longTop, approvalID: "a3", isSkeleton: false)
        let gateReal = tracker.gate(approvalID: "a3", isSkeleton: false, denying: false, truncated: false)
        #expect(gateReal.measured && gateReal.scrollToBottomNeeded)

        // Folding clears scrollState; re-opening and receiving the same longTop geometry re-engages the gate.
        tracker.sync(approvalID: "a3", isSkeleton: false, isOpen: false)
        #expect(!tracker.gate(approvalID: "a3", isSkeleton: false, denying: false, truncated: false).measured)
        tracker.sync(approvalID: "a3", isSkeleton: false, isOpen: true)
        tracker.record(longTop, approvalID: "a3", isSkeleton: false)
        let gateReopened = tracker.gate(approvalID: "a3", isSkeleton: false, denying: false, truncated: false)
        #expect(gateReopened.measured && gateReopened.scrollToBottomNeeded)
    }

    @Test func approvalDockLiveViewReMeasuresEqualHeightApprovalFoldAndSkeletonTransition() async throws {
        await WindowTestGate.shared.acquire()
        defer { WindowTestGate.shared.release() }

        func makeDock(id: String, body: String, isSkeleton: Bool = false) -> PBSessionDockView {
            PBSessionDockView.with {
                $0.hasItem_p = true
                $0.kind = .approval
                $0.itemID = id
                $0.foldKey = "s-gate|approval|\(id)"
                $0.isSkeleton = isSkeleton
                $0.title = .with { $0.literal = "审批" }
                $0.summary = .with { $0.literal = "Bash" }
                $0.approval = .with {
                    $0.approvalID = id
                    $0.toolName = "Bash"
                    $0.commandPreview = "echo test"
                    $0.body = body
                    $0.denyReasonPlaceholder = .with { $0.literal = "原因" }
                }
            }
        }

        let remote = Demo.remote()
        let suite = "approval-gate-" + UUID().uuidString
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let settings = SettingsStore(defaults: defaults)
        let model = AppModel(settings: settings)
        let world = Demo.world(.everyday, now: 1_791_000_000_000)
        model.showDemo(account: Demo.account, remote: remote, world: world, events: [:])
        try await withAsyncCleanup({ await model.closeAsyncForTest() }) {
            let context = try #require(model.context)
            let nav = Navigator()

            let harness = ApprovalDockHarnessState(dock: makeDock(id: "a1", body: "echo one"))
            let host = UIHostingController(
                rootView: ApprovalDockHarnessView(state: harness)
                    .environment(model)
                    .environment(context)
                    .environment(nav)
            )
            let scene = try #require(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
            let window = UIWindow(windowScene: scene)
            window.frame = CGRect(x: 0, y: 0, width: 390, height: 700)
            window.rootViewController = host
            window.isHidden = false
            defer { window.isHidden = true }

            // 1. Short approval A measures and allows immediately.
            try await waitForLayout {
                host.view.layoutIfNeeded()
                return harness.measured && !harness.scrollToBottomNeeded
            }

            // 2. Next approval B has identical height: must still re-measure and allow immediately (not stuck unmeasured).
            harness.dock = makeDock(id: "a2", body: "echo two")
            try await waitForDisplayFrames(3)
            try await waitForLayout {
                host.view.layoutIfNeeded()
                return harness.measured && !harness.scrollToBottomNeeded
            }

            // 3. Long approval C requires scrolling; folding and reopening must re-measure back to scroll-gated.
            let longBody = (1...40).map { "echo line-\($0) && ls -la /tmp/dir-\($0)" }.joined(separator: "\n")
            harness.dock = makeDock(id: "a3", body: longBody)
            try await waitForLayout {
                host.view.layoutIfNeeded()
                return harness.measured && harness.scrollToBottomNeeded
            }
            harness.open = false
            try await waitForLayout {
                host.view.layoutIfNeeded()
                return !harness.measured
            }
            harness.open = true
            try await waitForLayout {
                host.view.layoutIfNeeded()
                return harness.measured && harness.scrollToBottomNeeded
            }

            // 4. Skeleton placeholder for a4 must NOT latch bottom; replacing a4 with long real body must still gate.
            harness.dock = makeDock(id: "a4", body: "", isSkeleton: true)
            var skelFrames = 0
            try await waitForLayout {
                host.view.layoutIfNeeded()
                skelFrames += 1
                return skelFrames >= 3 && !harness.measured
            }
            harness.dock = makeDock(id: "a4", body: longBody, isSkeleton: false)
            try await waitForLayout {
                host.view.layoutIfNeeded()
                return harness.measured && harness.scrollToBottomNeeded
            }

            await model.logout()
        }
    }
}
#endif
