import Observation
import Foundation
import RACore
import RAProto
import SwiftUI
import Testing
import UIKit
@testable import RemoteAgent

@MainActor @Suite(.timeLimit(.minutes(1))) struct SchedulesTests {
    @Test func goldenViewModelsRenderSchedulesInboxDetailFormAndStrip() throws {
        let inbox = ScreenGoldens.schedules("schedules_inbox_detail", index: 0)
        #expect(!inbox.tiles.isEmpty || !inbox.attention.isEmpty)
        render(
            SchedulesContent(vm: inbox, connectionBar: { EmptyView() })
                .environment(Navigator())
        )

        let details = ScreenGoldens.scheduleDetails("schedules_inbox_detail")
        #expect(!details.isEmpty)
        for vm in details {
            render(ScheduleDetailContent(vm: vm, connectionBar: { EmptyView() }))
        }

        let forms = ScreenGoldens.scheduleForms("schedules_form_lifecycle")
        #expect(!forms.isEmpty)
        for form in forms {
            render(NewScheduleContent(vm: form))
            if form.hasTiming {
                render(
                    ScheduleTimingContent(
                        draft: form.timing,
                        mutation: form.mutation,
                        enabled: form.editable,
                        onUpdate: { _ in },
                        onApply: { _ in }
                    )
                )
            }
        }

        let strips = ScreenGoldens.scheduleStrips("schedules_form_lifecycle")
        for strip in strips {
            render(SessionScheduleStripContent(vm: strip) { _ in })
        }
    }

    @Test func coreHostSchedulesFlowsWithDemoSeedAndSeenScoping() async throws {
        let defaults = UserDefaults(suiteName: "schedules-host-" + UUID().uuidString)!
        let model = AppModel(settings: SettingsStore(defaults: defaults))
        let remote = Demo.remote()
        let now: Int64 = 1_791_000_000_000
        let world = Demo.world(.everyday, now: now)
        let samples = Demo.schedules(.everyday, now: now)

        model.showDemo(
            account: Demo.account,
            remote: remote,
            world: world,
            events: Demo.events(.everyday, now: now),
            schedules: samples.schedules,
            scheduleSeen: samples.seen
        )
        defer { ImageCenter.remove(remote) }
        let context = try #require(model.context)

        try await awaitObservable("schedules list renders from demo seed") {
            !context.core.schedules.fresh.isEmpty && !context.core.schedules.attention.isEmpty
        }

        await context.coreHost.openScheduleDetail(machineID: "mac", taskID: "ci")
        try await awaitObservable("detail view renders selected task") {
            context.core.scheduleDetail.found && context.core.scheduleDetail.taskID == "ci"
        }

        await context.coreHost.openScheduleForm(mode: .createNew)
        try await awaitObservable("create schedule form opens") {
            context.core.scheduleForm.open && !context.core.scheduleForm.formKey.isEmpty
        }

        // A `kitSheet` scrolls its content. One without a height of its own (a `NavigationStack`, a `List`) comes up
        // blank there, as every choice of this form once did: only the 50 pt around the content were left.
        for (name, sheet) in [
            ("timing", AnyView(ScheduleTimingSheet(onClose: {}))),
            ("project", AnyView(ScheduleConfigSheet(focus: .project, onClose: {}))),
            ("mode", AnyView(ScheduleConfigSheet(focus: .mode, onClose: {}))),
            ("model", AnyView(ScheduleConfigSheet(focus: .model, onClose: {}))),
            ("target", AnyView(ScheduleConfigSheet(focus: .target, showSaveButton: true, onClose: {}))),
        ] {
            let host = UIHostingController(rootView: SheetBody(size: .fit, content: sheet.environment(context)))
            let window = UIWindow(frame: CGRect(x: 0, y: 0, width: 390, height: 844))
            window.rootViewController = host
            window.isHidden = false
            host.view.layoutIfNeeded()
            let scroll = try #require(outerScrollView(in: host.view), "\(name)")
            #expect(scroll.contentSize.height > 100, "\(name): \(scroll.contentSize.height)")
            window.isHidden = true
        }

        await context.coreHost.closeScheduleDetail(machineID: "mac", taskID: "ci")
    }

    @Test func recoveringSystemCancelledOneShotTaskOpensTimingForm() async throws {
        let defaults = UserDefaults(suiteName: "schedules-recover-" + UUID().uuidString)!
        let model = AppModel(settings: SettingsStore(defaults: defaults))
        let remote = Demo.remote()
        let now: Int64 = 1_791_000_000_000
        let world = Demo.world(.everyday, now: now)
        let listJSON = Data("""
        {"tasks":[{"id":"oneshot","revision":2,"status":"cancelled","reason":"missed_window","source":"user",\
        "created_at":"2026-10-01T00:00:00Z","updated_at":"2026-10-01T01:00:00Z",\
        "spec":{"title":"Deploy check","message":"Check deploy","trigger":{"type":"at","at":"2026-10-01T02:00:00Z"},\
        "target":{"type":"new_session","cwd":"/tmp/demo","agent":"codex","mode":"ask"},"notify":"agent"},"runs":[]}]}
        """.utf8)
        model.showDemo(
            account: Demo.account,
            remote: remote,
            world: world,
            events: [:],
            schedules: ["mac": listJSON],
            scheduleSeen: [:]
        )
        defer { ImageCenter.remove(remote) }
        let context = try #require(model.context)

        var navRoutes: [PBScheduleNavigateRoute] = []
        await context.coreHost.setScheduleNavigateHandler { eff in
            navRoutes.append(eff.route)
        }
        await context.coreHost.openScheduleDetail(machineID: "mac", taskID: "oneshot")
        try await awaitObservable("detail view loads cancelled one-shot task") {
            context.core.scheduleDetail.found && context.core.scheduleDetail.taskID == "oneshot"
        }

        context.dispatch {
            $0.schedules.scheduleOperate = .with {
                $0.machineID = "mac"
                $0.taskID = "oneshot"
                $0.operation = .recover
            }
        }
        try await awaitObservable("recover opens timing form in core host") {
            context.core.scheduleForm.open
                && context.core.scheduleForm.mode == .editTiming
                && context.core.scheduleForm.machineID == "mac"
                && context.core.scheduleForm.taskID == "oneshot"
        }
        #expect(navRoutes.contains(.formTiming))

        let formKey = context.core.scheduleForm.formKey
        context.dispatch {
            $0.schedules.scheduleFormClose = .with {
                $0.formKey = formKey
                $0.value = true
            }
        }
        try await awaitObservable("closing timing form updates scheduleForm state") {
            !context.core.scheduleForm.open
        }
    }

    @Test func seenStoreScopesKeysAcrossAccountScopeAndMachine() {
        let defaults = UserDefaults(suiteName: "schedules-seen-" + UUID().uuidString)!
        let a = ScopeDefaults(defaults, scope: ["https://s1.example", "dev-1"])
        let b = ScopeDefaults(defaults, scope: ["https://s2.example", "dev-1"])
        let tok: [PBScheduleSeenToken] = [.with { $0.taskID = "t1"; $0.runID = "r1" }]
        a.saveScheduleSeen(machineID: "m1", tokens: tok)

        #expect(a.loadScheduleSeen(machineID: "m1") == tok)
        #expect(b.loadScheduleSeen(machineID: "m1") == nil)
        #expect(a.loadScheduleSeen(machineID: "m2") == nil)

        a.deleteScheduleSeen(machineID: "m1")
        #expect(a.loadScheduleSeen(machineID: "m1") == nil)
    }

    @Test func tabBadgeResolvesUnselectedDotKindsAndWholeBlocksFitWithoutClipping() {
        let conversation = TabBadge(count: 100, dotKind: .wait)
        let schedules = TabBadge(count: 3, dotKind: .wait, unit: .tasks)
        let newResult = TabBadge(dotKind: .link, unit: .tasks)
        let coreNone = TabBadge(count: 0, dotKind: .none, unit: .tasks)
        #expect(conversation.resolvedDot == .wait && conversation.spoken == L10n.homeIosBadgeSessions(count: 100))
        #expect(schedules.resolvedDot == .wait && schedules.spoken == L10n.homeIosBadgeTasks(count: 3))
        #expect(newResult.resolvedDot == .link && newResult.spoken == L10n.homeIosNewResults())
        #expect(coreNone.resolvedDot == .none && coreNone.spoken.isEmpty)
        #expect(TabBadge().resolvedDot == .none && TabBadge().spoken.isEmpty)
        #expect(scheduleResultBlockCount([24, 48, 96], budget: 192) == 2)
        #expect(scheduleResultBlockCount([240], budget: 192) == 1)
        #expect(scheduleResultBlockCount([193, 193], budget: 192) == 1) // Still show the first block before measurement.
        #expect(scheduleResultBlockCount([24, 48], budget: 192) == 2)
        #expect(scheduleResultBlockCount([], budget: 192) == 0)
    }

    @Test func aLongDescriptionKeepsHistoryWithinTheFirstScreen() async throws {
        await WindowTestGate.shared.acquire(); defer { WindowTestGate.shared.release() }
        let scene = try #require(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let text = (1...40).map { "\($0). 检查构建并保留原文换行。" }.joined(separator: "\n")
        let host = UIHostingController(rootView: ScheduleMessageText(text: text).environment(\.dynamicTypeSize, .large))
        host.safeAreaRegions = []
        let window = UIWindow(windowScene: scene); window.frame = CGRect(x: 0, y: 0, width: 320, height: 600)
        window.rootViewController = host; window.isHidden = false; defer { window.isHidden = true }
        var lastHeight: CGFloat = -1
        var stableFrames = 0
        try await waitForLayout {
            host.view.layoutIfNeeded()
            let h = host.sizeThatFits(in: CGSize(width: 288, height: 4000)).height
            if h > 0 && abs(h - lastHeight) < 0.5 {
                stableFrames += 1
            } else {
                lastHeight = h
                stableFrames = 0
            }
            return stableFrames >= 2
        }
        let size = host.sizeThatFits(in: CGSize(width: 288, height: 4000))
        #expect(size.height < 230, "six lines and the disclosure must not lay out all 40 lines")
        #expect(size.height > 100, "the preview must keep the text visible")
    }

    @Test func cliIsANativeInlineSegmentAndDisappearsWithOnlyOneInstalledAgent() async throws {
        await WindowTestGate.shared.acquire()
        defer { WindowTestGate.shared.release() }
        let scene = try #require(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        for agents in [[PBAgent.codex, .claude, .antigravity], [PBAgent.codex, .claude], [.claude]] {
            let picked = AsyncRecorder<PBAgent>()
            let options = agents.map { ag in
                PBCoreAgentOptionView.with {
                    $0.agent = ag
                    $0.displayName = agentName(ag)
                    $0.selected = ag == .claude
                }
            }
            let row = ScheduleAgentRow(availableAgents: options, selected: .claude) { picked.append($0) }
            let host = UIHostingController(rootView: row)
            let window = UIWindow(windowScene: scene); window.frame = CGRect(x: 0, y: 0, width: 320, height: 200)
            window.rootViewController = host; window.isHidden = false
            func segments(_ view: UIView) -> [UISegmentedControl] { (view as? UISegmentedControl).map { [$0] } ?? view.subviews.flatMap(segments) }
            if agents.count > 1 {
                try await waitForLayout {
                    host.view.layoutIfNeeded()
                    return !segments(host.view).isEmpty
                }
            } else {
                var frames = 0
                try await waitForLayout {
                    host.view.layoutIfNeeded()
                    frames += 1
                    return frames >= 2
                }
            }
            host.view.layoutIfNeeded()
            let controls = segments(host.view)
            #expect(controls.count == (agents.count > 1 ? 1 : 0))
            if let control = controls.first {
                #expect(control.numberOfSegments == agents.count)
                #expect(control.titleForSegment(at: 0) == "Codex" && control.titleForSegment(at: 1) == "Claude Code")
                if agents.count > 2 { #expect(control.titleForSegment(at: 2) == "Antigravity") }
                #expect(control.selectedSegmentIndex == 1)
                #expect(control.selectedSegmentTintColor?.resolvedColor(with: control.traitCollection) == UIColor(DS.segOn).resolvedColor(with: control.traitCollection))
                let normal = control.titleTextAttributes(for: .normal)?[.foregroundColor] as? UIColor
                let selected = control.titleTextAttributes(for: .selected)?[.foregroundColor] as? UIColor
                #expect(normal?.resolvedColor(with: control.traitCollection) == UIColor(DS.ink).resolvedColor(with: control.traitCollection))
                #expect(selected?.resolvedColor(with: control.traitCollection) == UIColor(DS.ink).resolvedColor(with: control.traitCollection))
                control.selectedSegmentIndex = 0; control.sendActions(for: .valueChanged)
                try await picked.waitFor("selects codex") { $0.last == .codex }
                #expect(picked.items.last == .codex)
                if agents.count == 2 {
                    let swapped = [PBAgent.codex, .antigravity].map { ag in
                        PBCoreAgentOptionView.with {
                            $0.agent = ag
                            $0.displayName = agentName(ag)
                        }
                    }
                    host.rootView = ScheduleAgentRow(availableAgents: swapped, selected: .codex) { picked.append($0) }
                    try await waitForLayout {
                        host.view.layoutIfNeeded()
                        return control.titleForSegment(at: 1) == "Antigravity"
                    }
                    control.selectedSegmentIndex = 1; control.sendActions(for: .valueChanged)
                    try await picked.waitFor("selects the replacement CLI") { $0.last == .antigravity }
                }
            }
            window.isHidden = true
        }
    }

    private func outerScrollView(in view: UIView) -> UIScrollView? {
        (view as? UIScrollView) ?? view.subviews.lazy.compactMap { self.outerScrollView(in: $0) }.first
    }

    private func render<V: View>(_ view: V) {
        let host = UIHostingController(rootView: view)
        host.view.frame = CGRect(x: 0, y: 0, width: 390, height: 844)
        host.view.setNeedsLayout()
        host.view.layoutIfNeeded()
    }

    @Test func keepDateAndTimeTogetherUsesStaticNonBreakingSpaceAndDetailButtonsMeet44Pt() {
        #expect(keepDateAndTimeTogether("创建于 2026-10-01 09:30") == "创建于 2026-10-01\u{00A0}09:30")
        #expect(keepDateAndTimeTogether("2026-10-01   7:05 运行") == "2026-10-01\u{00A0}7:05 运行")

        for button in [
            ScheduleHeaderActionButton(title: L10n.toolsIosEdit(), action: {}),
            ScheduleHeaderActionButton(title: L10n.homeIosNewResults(), action: {}),
            ScheduleHeaderActionButton(title: L10n.scheduleMarkAllAsRead(), fontSize: 12, weight: .medium, textStyle: .caption, action: {}),
        ] {
            let size = UIHostingController(rootView: button).sizeThatFits(in: CGSize(width: 300, height: 200))
            #expect(size.width >= 43.5 && size.height >= 43.5)
        }

        let detail = PBScheduleDetailViewModel.with {
            $0.found = true
            $0.title = "每日回归"
            $0.message = "跑全量回归测试"
            $0.actions = .with { $0.canEditDefinition = true }
            $0.resultCard = .with {
                $0.hasResult_p = true
                $0.hasNewerResult_p = true
                $0.runID = "r1"
            }
        }
        render(ScheduleDetailContent(vm: detail, connectionBar: { EmptyView() }))

        // Render SchedulesContent with both `canMarkRead` and `canMarkUnread` on full tiles and ended rows.
        let listVM = PBSchedulesViewModel.with {
            $0.canMarkAllRead = true
            $0.tiles = [
                .with {
                    $0.machineID = "mac"; $0.taskID = "t-read"; $0.span = .full; $0.kind = .newResult
                    $0.title = "未读任务"; $0.actions = .with { $0.canMarkRead = true }
                },
                .with {
                    $0.machineID = "mac"; $0.taskID = "t-unread"; $0.span = .full; $0.kind = .stopped
                    $0.title = "已读任务"; $0.actions = .with { $0.canMarkUnread = true }
                },
            ]
            $0.endedGroups = [
                .with {
                    $0.groupKey = "today"
                    $0.label = .with { $0.literal = "今天" }
                    $0.items = [
                        .with {
                            $0.machineID = "mac"; $0.taskID = "e-unread"; $0.title = "已结束任务"
                            $0.actions = .with { $0.canMarkUnread = true }
                        },
                    ]
                },
            ]
        }
        render(SchedulesContent(vm: listVM, connectionBar: { EmptyView() }).environment(Navigator()))
    }

    @Test func scheduleRowsSplitVerticalPaddingEvenlyForCenteredSwipeAndSpeakRepeatsInSidebar() async throws {
        await WindowTestGate.shared.acquire()
        defer { WindowTestGate.shared.release() }
        let scene = try #require(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)

        // Repeating tasks in wide sidebar rows & ended rows include `L10n.scheduleRepeats()` in VoiceOver label.
        let repeatWord = L10n.scheduleRepeats()
        let sidebarItem = PBScheduleTaskItemView.with {
            $0.machineID = "mac"
            $0.taskID = "ci"
            $0.title = "每天早上看 CI"
            $0.repeats = true
            $0.lead = .with { $0.literal = "有新结果" }
            $0.timeText = .with { $0.literal = "08:00" }
        }
        let endedItem = PBScheduleEndedRowView.with {
            $0.machineID = "mac"
            $0.taskID = "rel"
            $0.title = "发布前检查"
            $0.repeats = true
            $0.timeText = .with { $0.literal = "昨天" }
        }
        let sidebarRowView = SidebarScheduleRow(item: sidebarItem, tone: .idle, onOpen: {}, onMenuAction: { _ in })
        let sidebarEndedView = SidebarScheduleEndedRow(row: endedItem, onOpen: {}, onMenuAction: { _ in })
        #expect(sidebarRowView.spokenLabel.contains("每天早上看 CI") && sidebarRowView.spokenLabel.contains(repeatWord))
        #expect(sidebarEndedView.spokenLabel.contains("发布前检查") && sidebarEndedView.spokenLabel.contains(repeatWord))

        var nonRepeatingSidebar = sidebarItem
        nonRepeatingSidebar.repeats = false
        #expect(!SidebarScheduleRow(item: nonRepeatingSidebar, tone: .idle, onOpen: {}, onMenuAction: { _ in }).spokenLabel.contains(repeatWord))

        let sidebarRowHost = UIHostingController(
            rootView: VStack {
                sidebarRowView
                sidebarEndedView
            }
        )
        let window = UIWindow(windowScene: scene)
        window.frame = CGRect(x: 0, y: 0, width: 390, height: 844)
        window.rootViewController = sidebarRowHost
        window.isHidden = false
        defer {
            window.rootViewController = nil
            window.isHidden = true
        }
        sidebarRowHost.view.layoutIfNeeded()

        let listVM = PBSchedulesViewModel.with {
            $0.tiles = [
                .with {
                    $0.machineID = "mac"
                    $0.taskID = "t-sym"
                    $0.span = .full
                    $0.kind = .newResult
                    $0.repeats = true
                    $0.title = "每天早上看 CI"
                    $0.statusText = .with { $0.literal = "有新结果" }
                    $0.bodyText = .with { $0.literal = "2 个失败" }
                    $0.actions = .with { $0.canMarkRead = true }
                },
            ]
        }
        let listHost = UIHostingController(
            rootView: SchedulesContent(vm: listVM, connectionBar: { EmptyView() })
                .environment(Navigator())
        )
        window.rootViewController = listHost
        func findFirstListCell(_ view: UIView) -> UICollectionViewCell? {
            if let cell = view as? UICollectionViewCell { return cell }
            for sub in view.subviews {
                if let cell = findFirstListCell(sub) { return cell }
            }
            return nil
        }
        var foundCell: UICollectionViewCell?
        try await waitForLayout {
            listHost.view.layoutIfNeeded()
            foundCell = findFirstListCell(listHost.view)
            return (foundCell?.bounds.height ?? 0) > 80
        }
        let cell = try #require(foundCell)
        func findButtonFrameInCell(_ view: UIView, cell: UIView) -> CGRect? {
            let cls = NSStringFromClass(type(of: view))
            if (view is UIControl || cls.contains("DrawingView") || cls.contains("PlatformView")),
               view.bounds.width > 200, view.bounds.height > 70, view.bounds.height < cell.bounds.height {
                return view.convert(view.bounds, to: cell)
            }
            for sub in view.subviews {
                if let rect = findButtonFrameInCell(sub, cell: cell) { return rect }
            }
            return nil
        }
        if let tileRect = findButtonFrameInCell(cell.contentView, cell: cell) {
            let topGap = tileRect.minY
            let bottomGap = cell.bounds.height - tileRect.maxY
            #expect(abs(topGap - bottomGap) <= 1.0, "Tile vertical margins in List cell must be symmetric (top=\(topGap), bottom=\(bottomGap)) so swipe actions center vertically")
        }

        // Disconnected running schedule tile uses translucent non-running surface + `.idle` grey CLI circle,
        // and wide sidebar disconnected running row renders `.idle` grey circle with "未连接".
        let disconnectedTile = PBScheduleTileView.with {
            $0.machineID = "mac"
            $0.taskID = "t-disc"
            $0.span = .full
            $0.kind = .disconnected
            $0.title = "巡检任务"
            $0.statusText = .with { $0.literal = "未连接" }
            $0.timeText = .with { $0.literal = "14:05 开始" }
        }
        let disconnectedBtn = ScheduleTileButton(tile: disconnectedTile, onOpen: {}, onMenuAction: { _ in })
        #expect(disconnectedBtn.circleTone == .idle)
        #expect(!disconnectedBtn.isRunningSurface)

        let runningTile = PBScheduleTileView.with {
            $0.machineID = "mac"
            $0.taskID = "t-run"
            $0.span = .full
            $0.kind = .running
            $0.title = "巡检任务"
        }
        let runningBtn = ScheduleTileButton(tile: runningTile, onOpen: {}, onMenuAction: { _ in })
        #expect(runningBtn.circleTone == .running)
        #expect(runningBtn.isRunningSurface)

        let wideDiscVM = PBSchedulesViewModel.with {
            $0.running = [
                .with {
                    $0.machineID = "mac"
                    $0.taskID = "t-disc"
                    $0.title = "巡检任务"
                    $0.disconnected = true
                    $0.preview = .with { $0.literal = "未连接" }
                    $0.timeText = .with { $0.literal = "14:05 开始" }
                },
            ]
        }
        render(
            SchedulesContent(vm: wideDiscVM, connectionBar: { EmptyView() })
                .environment(\.sidebarCreate, SidebarCreate(enabled: true, action: {}))
                .environment(Navigator())
        )
    }
}

@MainActor @Observable private final class ScheduledJumpProbe {
    var loaded = false
    var jump = SessionStore.ScheduledJump(runID: "run", seq: 5)
    var attempts = 0
}

@MainActor @Suite(.timeLimit(.minutes(1))) struct ScheduleJumpObserverTests {
    @Test func retriesWhenLoadingFinishesWithoutChangingAnyRowID() async throws {
        await WindowTestGate.shared.acquire(); defer { WindowTestGate.shared.release() }
        let scene = try #require(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)
        let probe = ScheduledJumpProbe()
        struct Host: View {
            let probe: ScheduledJumpProbe
            var body: some View {
                Text("history").modifier(
                    ScheduledJumpObserver(rowIDs: ["e5"], loaded: probe.loaded, jump: probe.jump, anchorID: "") {
                        probe.attempts += 1
                    }
                )
            }
        }
        let host = UIHostingController(rootView: Host(probe: probe))
        let window = UIWindow(windowScene: scene); window.frame = CGRect(x: 0, y: 0, width: 320, height: 200); window.rootViewController = host; window.isHidden = false
        defer { window.isHidden = true }
        try await awaitObservable("initial jump observation") { probe.attempts == 1 }
        probe.loaded = true
        try await awaitObservable("loaded history retries jump") { probe.attempts == 2 }
        probe.jump = .init(runID: "another", seq: 8)
        try await awaitObservable("another requested run") { probe.attempts == 3 }
        #expect(probe.attempts == 3)
    }
}
