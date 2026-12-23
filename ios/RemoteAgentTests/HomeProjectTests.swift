#if DEBUG
import Foundation
import os
@testable import RACore
import RAProto
import SwiftProtobuf
import SwiftUI
import Testing
import UIKit

@testable import RemoteAgent

private final class NavRecorder: @unchecked Sendable {
    private let recorder = AsyncRecorder<PBCoreNavigateEffect>()

    func record(_ eff: PBCoreNavigateEffect) {
        recorder.append(eff)
    }

    func waitFor(
        label: String = "navigation",
        _ predicate: @escaping @Sendable ([PBCoreNavigateEffect]) -> Bool
    ) async throws {
        try await recorder.waitFor(label, predicate)
    }
}

@MainActor
private func waitForObservation(
    label: String,
    _ cond: @escaping @MainActor () -> Bool
) async throws {
    try await awaitObservable(label, cond)
}

private func makeHomeProjectDemoWorld(nowMs: Int64 = 1_791_000_000_100) -> DemoWorld {
    var world = DemoWorld()
    world.authorityDeviceId = Demo.account.deviceId
    world.machines["mac"] = .with {
        $0.machineID = "mac"
        $0.online = true
        $0.lastSeenMs = nowMs
        $0.metaRev = 1
        $0.meta = .with {
            $0.hostname = "MacBook-Pro"
            $0.home = "/Users/me"
            $0.os = "darwin"
            $0.protocolVersion = peerProtocolVersion
            $0.agents = [
                .with { $0.agent = .codex; $0.defaultMode = .ask; $0.defaultModeSource = .cliConfig },
                .with { $0.agent = .claude; $0.defaultMode = .ask; $0.defaultModeSource = .cliConfig },
            ]
            $0.projects = [
                .with { $0.path = "/Users/me/Code/foo"; $0.latestEndedMs = nowMs - 60_000 },
                .with { $0.path = "/Users/me/Code/bar"; $0.latestEndedMs = nowMs - 120_000 },
            ]
        }
    }
    world.sessions["s1"] = .with {
        $0.sessionID = "s1"
        $0.machineID = "mac"
        $0.metaRev = 1
        $0.updatedMs = nowMs
        $0.meta = .with {
            $0.id = "s1"
            $0.cwd = "/Users/me/Code/foo"
            $0.title = "Fix parser"
            $0.agent = .codex
            $0.status = .running
            $0.createdAt = .with { $0.seconds = 1_790_999_900 }
        }
    }
    world.prefs = .with {
        $0.revision = 1
        $0.prefs = .with { $0.schema = 1 }
    }
    return world
}

@MainActor
@Suite(.serialized, .timeLimit(.minutes(2))) struct HomeProjectTests {
    @Test func coreHostDrivesRealCoreAndPublishesObservableScreens() async throws {
        let screens = CoreScreens()
        let navRecorder = NavRecorder()
        let createdRequests = AsyncRecorder<PBCreateSessionRequest>()
        let suiteName = "corehost-test-" + UUID().uuidString
        let defaults = UserDefaults(suiteName: suiteName)!
        defaults.removePersistentDomain(forName: suiteName)
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let account = Demo.account
        let key = scopeHmacKey(localKey: account.localKey)
        let sharedFileRoot = FileManager.default.temporaryDirectory
            .appending(path: "ra-home-sf-\(UUID().uuidString)", directoryHint: .isDirectory)
        defer { try? FileManager.default.removeItem(at: sharedFileRoot) }

        let models = PBListModelsResponse.with {
            $0.defaultModel = "gpt-5"
            $0.models = [
                .with {
                    $0.slug = "gpt-5"
                    $0.displayName = "GPT-5"
                    $0.efforts = ["low", "medium", "high"]
                    $0.defaultEffort = "medium"
                }
            ]
        }
        let host = try CoreHost.singleCore(
            store: MemorySecurityStoreV4(),
            http: HTTP(),
            allowPlainHttp: true,
            screens: screens,
            defaults: defaults,
            sharedFileStore: SharedFileStore(root: sharedFileRoot),
            sharedFileQueue: SharedFileStorageQueue(),
            draftStorageQueue: DraftStorageQueue(),
            demoModels: ["mac/\(PBAgent.codex.rawValue)": models],
            demoMode: true,
            scopeHmacKey: key,
            sleep: { _ in },
            onNavigate: { eff in navRecorder.record(eff) }
        )
        try await withAsyncCleanup({ await host.closeAsync() }) {
            await host.setDemoCommandResponder { eff, cmd in
                if case .createSession(let req)? = cmd.kind {
                    createdRequests.append(req)
                    return .respond(CoreHost.demoExecutedOutcome(for: eff) {
                        $0.createSession = .with { $0.session.id = "sess-created" }
                    })
                }
                return nil
            }

            await host.seedDemo(world: makeHomeProjectDemoWorld())
            await host.showHome()

            try await waitForObservation(label: "home populated") {
                screens.home.canStart && screens.home.running.count == 1 && screens.home.scopeMenu.count >= 2
            }

            await host.dispatch(PBCoreEvent.with { $0.navigation.homeSetScope.scopeKey = "/Users/me/Code/foo" })
            let expectedToken = "project:" + hmacSha256(key: key, Data("/Users/me/Code/foo".utf8)).hex
            try await waitForObservation(label: "homeScopeToken saved") {
                screens.home.scopeKey == "/Users/me/Code/foo"
                    && defaults.string(forKey: AccountDefaults.key("homeScopeToken")) == expectedToken
            }
            #expect(screens.home.scopeKey == "/Users/me/Code/foo")

            await host.setManageActive(true)
            await host.dispatch(PBCoreEvent.with { $0.navigation.projectTogglePin.projectKey = "/Users/me/Code/foo" })
            try await waitForObservation(label: "project pinned in ManageProjectsViewModel") {
                screens.manageProjects.listing.pinned.contains { $0.key == "/Users/me/Code/foo" }
            }

            await host.showNewSession(projectKey: "/Users/me/Code/foo")
            try await waitForObservation(label: "newSession models loaded") { !screens.newSession.modelPanel.models.isEmpty }
            #expect(screens.newSession.modelPanel.models.first?.slug == "gpt-5")

            await host.setDraftText(scope: .newSession("/Users/me/Code/foo"), text: "Run checks")
            try await waitForObservation(label: "draft ready to send") {
                screens.newSession.draft.text == "Run checks"
                    && screens.newSession.draft.canSend
                    && !screens.newSession.draft.restoring
            }
            await host.submitNewSession(
                projectKey: "/Users/me/Code/foo",
                autoModeSupported: false
            )
            try await createdRequests.waitFor("createSession request") { requests in
                requests.contains { $0.prompt == "Run checks" && $0.cwd == "/Users/me/Code/foo" }
            }
            try await navRecorder.waitFor(label: "navigate to sess-created") { nav in
                nav.contains { $0.route == .session && $0.sessionID == "sess-created" }
            }
        }
    }

    @Test func coreHostSmokeLifecycleConnectListsDisconnectAndReconnectCatchUp() async throws {
        let screens = CoreScreens()
        let suiteName = "corehost-smoke-" + UUID().uuidString
        let defaults = UserDefaults(suiteName: suiteName)!
        defaults.removePersistentDomain(forName: suiteName)
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let sharedFileRoot = FileManager.default.temporaryDirectory
            .appending(path: "ra-smoke-sf-\(UUID().uuidString)", directoryHint: .isDirectory)
        defer { try? FileManager.default.removeItem(at: sharedFileRoot) }

        let host = try CoreHost.singleCore(
            store: MemorySecurityStoreV4(),
            http: HTTP(),
            allowPlainHttp: true,
            screens: screens,
            defaults: defaults,
            sharedFileStore: SharedFileStore(root: sharedFileRoot),
            sharedFileQueue: SharedFileStorageQueue(),
            draftStorageQueue: DraftStorageQueue(),
            demoMode: true,
            sleep: { _ in }
        )

        try await withAsyncCleanup({ await host.closeAsync() }) {
            await host.seedDemo(world: makeHomeProjectDemoWorld())
            await host.showHome()
            try await waitForObservation(label: "connected and s1 listed") {
                screens.connection.state == .connected
                    && screens.connection.connected
                    && screens.home.running.contains { $0.sessionID == "s1" }
            }

            // Disconnect (streamClosed) -> state reflects offline/reconnecting.
            await host.dispatch(PBCoreEvent.with {
                $0.security.seedDemoWorld = .with { $0.holdConnecting = true }
            })
            await host.dispatch(PBCoreEvent.with {
                $0.transport.streamClosed = .with {
                    $0.legID = 0
                    $0.reason = .disconnected
                }
            })
            try await waitForObservation(label: "disconnected") {
                screens.connection.state != .connected && !screens.connection.connected
            }

            // Reconnect -> catch-up delivers newly added session s3.
            let s3Meta = try PBSession.with {
                $0.id = "s3"
                $0.cwd = "/Users/me/Code/foo"
                $0.title = "Catch-up task"
                $0.agent = .claude
                $0.status = .idle
                $0.createdAt = .with { $0.seconds = 1_790_990_000 }
            }.serializedData()
            await host.dispatch(PBCoreEvent.with {
                $0.security.seedDemoWorld = .with {
                    $0.holdConnecting = false
                    $0.sessions = [
                        .with {
                            $0.sessionID = "s3"
                            $0.machineID = "mac"
                            $0.updatedMs = 1_791_000_001_000
                            $0.rawMeta = s3Meta
                        }
                    ]
                }
            })
            await host.dispatch(PBCoreEvent.with {
                $0.lifecycle.syncLifecycle = .with { $0.kind = .reconnectNow }
            })
            try await waitForObservation(label: "reconnected and s3 caught up") {
                screens.connection.state == .connected
                    && screens.home.running.contains { $0.sessionID == "s3" }
            }
        }
    }

    @Test func goldenViewModelsRenderHomeProjectManageAndNewSessionCleanly() async throws {
        let context = AccountContext(account: Demo.account, remote: Demo.remote())
        try await withAsyncCleanup({ await context.coreHost.closeAsync() }) {
            let suiteName = "home-golden-" + UUID().uuidString
            let defaults = UserDefaults(suiteName: suiteName)!
            defer { defaults.removePersistentDomain(forName: suiteName) }
            let settings = SettingsStore(defaults: defaults)
            let model = AppModel(settings: settings)
            let nav = Navigator()

            let home = ScreenGoldens.home("home_timeline", index: 0)
            #expect(!home.attention.isEmpty)
            #expect(!home.running.isEmpty)
            #expect(!home.endedGroups.isEmpty)
            #expect(!home.headline.title.rendered().isEmpty)

            var filter = ""
            render(
                HomeContent(
                    home: home,
                    filterText: Binding(get: { filter }, set: { filter = $0 })
                )
                .environment(context)
                .environment(model)
                .environment(nav)
            )

            let emptyHome = ScreenGoldens.home("home_empty_errors", index: 0)
            render(
                HomeContent(
                    home: emptyHome,
                    filterText: .constant("")
                )
                .environment(context)
                .environment(model)
                .environment(nav)
            )

            // Dynamic Type 200% single-column Home tiles & wide sidebar Home render without overflow.
            render(
                HomeContent(
                    home: home,
                    filterText: .constant("")
                )
                .environment(\.dynamicTypeSize, .accessibility2)
                .environment(context)
                .environment(model)
                .environment(nav)
            )
            render(
                HomeContent(
                    home: home,
                    activeSessionID: home.tiles.first?.sessionID,
                    filterText: .constant("")
                )
                .environment(\.sidebarCreate, SidebarCreate(enabled: true, action: {}))
                .environment(context)
                .environment(model)
                .environment(nav)
            )

            let manage = ScreenGoldens.manageProjects("project_manage_detail")
            #expect(!manage.listing.pinned.isEmpty || !manage.listing.others.isEmpty)
            render(
                ManageProjectsContent(manage: manage)
                    .environment(context)
                    .environment(model)
                    .environment(nav)
            )

            let detail = ScreenGoldens.projectDetail("project_manage_detail")
            #expect(!detail.key.isEmpty)
            let ns = ScreenGoldens.newSession("new_session_lifecycle")
            #expect(!ns.projectKey.isEmpty)
            var showEnded = false
            var folded = false
            var text = ns.prompt
            render(
                ProjectDetailContent(
                    detail: detail,
                    newSession: ns,
                    showEnded: Binding(get: { showEnded }, set: { showEnded = $0 }),
                    scrolledAway: Binding(get: { folded }, set: { folded = $0 })
                ) {
                    NewSessionContent(vm: ns, text: Binding(get: { text }, set: { text = $0 }))
                }
                .environment(context)
                .environment(model)
                .environment(nav)
            )

            render(
                NewTaskModelPanel(
                    vm: ns,
                    blocked: nil,
                    onRetryModels: {},
                    onSelectModel: { _, _, _ in },
                    onClose: {}
                )
                .environment(context)
                .environment(model)
                .environment(nav)
            )
        }
    }

    @Test func concurrentDirPickersStayIsolatedByPickerKey() async throws {
        let suiteName = "ra-dirpicker-\(UUID())"
        let defaults = UserDefaults(suiteName: suiteName)!
        defer { defaults.removePersistentDomain(forName: suiteName) }
        let settings = SettingsStore(defaults: defaults)
        let model = AppModel(settings: settings)
        let remote = Demo.remote()
        let initial = Demo.world(.everyday)
        model.setForeground(true)
        model.showDemo(account: Demo.account, remote: remote, world: initial)
        try await withAsyncCleanup({ await model.closeAsyncForTest() }) {
            let host = try #require(model.context?.coreHost)
            let core = try #require(model.context?.core)
            try await waitForObservation(label: "demo home hydrated") { !core.home.headline.title.rendered().isEmpty }
            let t1 = await host.acquireDirPicker(key: "manage")
            let t2 = await host.acquireDirPicker(key: "schedule-form")
            await host.dispatch(PBCoreEvent.with {
                $0.navigation.projectOpenDirPicker = .with { $0.machineID = "mac"; $0.path = "/Users/me/Code"; $0.pickerKey = "manage" }
            })
            await host.dispatch(PBCoreEvent.with {
                $0.navigation.projectOpenDirPicker = .with { $0.machineID = "mac"; $0.path = "/Users/me/Docs"; $0.pickerKey = "schedule-form" }
            })
            try await waitForObservation(label: "concurrent dirPickers hydrated") {
                !(core.dirPickers["manage"]?.currentPath ?? "").isEmpty
                    && !(core.dirPickers["schedule-form"]?.currentPath ?? "").isEmpty
            }
            #expect(core.dirPickers["manage"]?.pickerKey == "manage")
            #expect(core.dirPickers["schedule-form"]?.pickerKey == "schedule-form")
            #expect(core.dirPickers["manage"]?.currentPath != core.dirPickers["schedule-form"]?.currentPath)
            await host.dispatch(PBCoreEvent.with { $0.navigation.projectCloseDirPicker = .with { $0.pickerKey = "manage" } })
            await host.releaseDirPicker(t1)
            #expect(core.dirPickers["manage"] == nil)
            #expect(core.dirPickers["schedule-form"]?.currentPath == "/Users/me/Docs")
            await host.dispatch(PBCoreEvent.with { $0.navigation.projectCloseDirPicker = .with { $0.pickerKey = "schedule-form" } })
            await host.releaseDirPicker(t2)
        }
    }

    @Test func scopeDefaultsStoresUsageCacheAsOpaqueBytes() {
        let suite = "ra-opaque-usage-test-\(UUID().uuidString)"
        let ud = UserDefaults(suiteName: suite)!
        defer { ud.removePersistentDomain(forName: suite) }
        let defaults = ScopeDefaults(ud, scope: ["https://example.com", "dev-1"])
        let raw7 = Data([0xff, 0x00, 0xca, 0xfe])
        let raw30 = Data([0xaa, 0xbb, 0xcc])
        defaults.saveUsageCache(machineID: "m1", preset: .sevenDays, raw: raw7)
        defaults.saveUsageCache(machineID: "m1", preset: .thirtyDays, raw: raw30)
        // Custom preset is never cached on disk.
        defaults.saveUsageCache(machineID: "m1", preset: .custom, raw: Data([1, 2, 3]))
        let loaded = defaults.loadUsageCache(machineID: "m1")
        #expect(loaded.count == 2)
        #expect(loaded.first(where: { $0.preset == .sevenDays })?.raw == raw7)
        #expect(loaded.first(where: { $0.preset == .thirtyDays })?.raw == raw30)
        defaults.deleteUsageCache(machineID: "m1")
        #expect(defaults.loadUsageCache(machineID: "m1").isEmpty)
    }

    @Test func orchestratorDualRolePanelAndSummaryRenderCleanly() {
        var orch = PBCoreOrchestratorPanelView()
        orch.mode = .dualRole
        orch.plannerModel = "claude-opus-5-5"
        orch.plannerDisplayName = "Claude Opus 5.5"
        orch.plannerShortName = "Opus 5.5"
        orch.plannerEffort = "high"
        orch.plannerEffortChoices = ["low", "medium", "high", "max"]
        orch.plannerModels = [
            .with { $0.slug = "gemini-4-neon"; $0.displayName = "Gemini 4 Neon"; $0.shortName = "Neon" },
            .with { $0.slug = "claude-opus-5-5"; $0.displayName = "Claude Opus 5.5"; $0.shortName = "Opus 5.5"; $0.checked = true },
        ]
        orch.executorModel = "gemini-4-hydrogen"
        orch.executorDisplayName = "Gemini 4 Hydrogen"
        orch.executorShortName = "Hydrogen"
        orch.executorEffort = "high"
        orch.executorEffortChoices = ["low", "medium", "high"]
        orch.executorModels = [
            .with { $0.slug = "gemini-4-hydrogen"; $0.displayName = "Gemini 4 Hydrogen"; $0.shortName = "Hydrogen"; $0.checked = true },
            .with { $0.slug = "claude-sonnet-5-5"; $0.displayName = "Claude Sonnet 5.5"; $0.shortName = "Sonnet 5.5" },
        ]

        var vm = PBCoreNewSessionViewModel()
        vm.modelLabel = .with { $0.literal = "Orchestrator" }
        vm.orchestratorSummary = "Opus 5.5 / Hydrogen"
        vm.modelSummaryA11Y = .with { $0.literal = "模型：Orchestrator，规划 Claude Opus 5.5 (high)，执行 Gemini 4 Hydrogen (high)" }
        vm.modelPanel = .with {
            $0.panelState = .ready
            $0.panelEnabled = true
            $0.defaultModelLabel = .with { $0.literal = "默认" }
            $0.models = [
                .with { $0.slug = "gemini-pro-orchestrator-neon"; $0.displayName = "Orchestrator"; $0.checked = true },
                .with { $0.slug = "gemini-4-neon"; $0.displayName = "Gemini 4 Neon" },
            ]
            $0.orchestrator = orch
        }

        let summary = NewTaskModelSummary(vm: vm)
        #expect(summary.orchestratorSummary == "Opus 5.5 / Hydrogen")
        #expect(summary.accessibilityLabel.contains("Claude Opus 5.5"))

        render(NewTaskModel(summary: summary, active: false, action: {}))
        render(
            NewTaskModelPanel(
                vm: vm,
                blocked: nil,
                onRetryModels: {},
                onSelectModel: { _, _, _ in },
                onSelectOrchestrator: { _ in },
                onClose: {}
            )
        )
        render(
            OrchestratorRoleEditorView(
                orch: orch,
                role: .planner,
                onRoleChange: { _ in },
                enabled: true,
                onSelect: { _ in }
            )
        )
    }

    @Test func phoneHomeOnlyLoadsSecondEndedPageAfterScrollingToEnd() async throws {
        await WindowTestGate.shared.acquire()
        defer { WindowTestGate.shared.release() }
        let scene = try #require(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)

        let suiteName = "home-lazy-tail-" + UUID().uuidString
        let defaults = UserDefaults(suiteName: suiteName)!
        defer { defaults.removePersistentDomain(forName: suiteName) }
        let model = AppModel(settings: SettingsStore(defaults: defaults))
        let remote = Demo.remote()
        model.showDemo(account: Demo.account, remote: remote, world: Demo.world(.everyday))
        try await withAsyncCleanup({
            await model.closeAsyncForTest()
            ImageCenter.remove(remote)
        }) {
            let context = try #require(model.context)
            let nav = Navigator()

            var home = ScreenGoldens.home("home_timeline", index: 0)
            home.endedGroups = [
                .with { grp in
                    grp.groupKey = "today"
                    grp.label = .with { $0.literal = "今天" }
                    grp.items = (0..<28).map { i in
                        .with { row in
                            row.sessionID = "ended-\(i)"
                            row.title = .with { $0.literal = "历史会话 #\(i)" }
                            row.right = .with { $0.literal = "10:\(String(format: "%02d", i))" }
                        }
                    }
                },
            ]
            home.endedTail = .with {
                $0.kind = .moreOnServer
                $0.canLoadMore = true
                $0.autoLoadToken = "page-2"
                $0.text = .with { $0.literal = "继续加载" }
            }

            let loadMoreCalls = AsyncRecorder<Int>()
            let host = UIHostingController(
                rootView: HomeContent(
                    home: home,
                    filterText: .constant(""),
                    onLoadMoreEnded: { loadMoreCalls.append(1) }
                )
                .environment(context)
                .environment(model)
                .environment(nav)
            )
            let window = UIWindow(windowScene: scene)
            window.frame = CGRect(x: 0, y: 0, width: 390, height: 844)
            window.rootViewController = host
            window.isHidden = false
            defer {
                window.rootViewController = nil
                window.isHidden = true
            }

            func findScrollView(_ view: UIView) -> UIScrollView? {
                if let sv = view as? UIScrollView { return sv }
                for sub in view.subviews {
                    if let sv = findScrollView(sub) { return sv }
                }
                return nil
            }

            var scrollView: UIScrollView?
            var settledFrames = 0
            try await waitForLayout {
                host.view.layoutIfNeeded()
                scrollView = findScrollView(host.view)
                if let sv = scrollView, sv.contentSize.height > 844 {
                    settledFrames += 1
                }
                return settledFrames >= 3
            }
            #expect(loadMoreCalls.items.isEmpty, "Opening Home must keep off-screen tail lazy and not drain ended pages")

            let sv = try #require(scrollView)
            sv.setContentOffset(CGPoint(x: 0, y: max(0, sv.contentSize.height - sv.bounds.height)), animated: false)
            host.view.setNeedsLayout()
            host.view.layoutIfNeeded()
            try await loadMoreCalls.waitFor("scrolling to bottom triggers next ended page") { !$0.isEmpty }
            #expect(loadMoreCalls.items.count == 1)
        }
    }

    @Test func homeTileRenamePreservesFallbackTitleAndTypedTextWhileSessionArrivesLate() async throws {
        await WindowTestGate.shared.acquire()
        defer { WindowTestGate.shared.release() }
        let scene = try #require(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)

        // Before `PBSessionViewModel` arrives (`vm == nil`), fallback tile title must be preserved,
        // `canSubmit` must stay false, and `limit == 0` must not truncate typed input to empty.
        let pendingState = SessionRenameDialogState(vm: nil, fallbackTitle: "  重构 API 层  ")
        #expect(pendingState.initialTitle == "重构 API 层")
        #expect(pendingState.limit == 0)
        #expect(!pendingState.canSubmit)
        #expect(pendingState.filter("重构 API 层 v2") == "重构 API 层 v2")

        let suiteName = "home-rename-late-" + UUID().uuidString
        let defaults = UserDefaults(suiteName: suiteName)!
        defer { defaults.removePersistentDomain(forName: suiteName) }
        let model = AppModel(settings: SettingsStore(defaults: defaults))
        let remote = Demo.remote()
        model.showDemo(account: Demo.account, remote: remote, world: Demo.world(.everyday))
        try await withAsyncCleanup({
            await model.closeAsyncForTest()
            ImageCenter.remove(remote)
        }) {
            let context = try #require(model.context)

            struct Probe: View {
                @State private var open = true
                var body: some View {
                    Color.clear
                        .sessionRename(
                            isPresented: $open,
                            sessionID: "unloaded-session-id",
                            fallbackTitle: "重构 API 层",
                            watchSession: false
                        )
                }
            }

            let host = UIHostingController(rootView: Probe().environment(context))
            let window = UIWindow(windowScene: scene)
            window.frame = CGRect(x: 0, y: 0, width: 390, height: 844)
            window.rootViewController = host
            window.isHidden = false
            defer {
                host.presentedViewController?.dismiss(animated: false)
                window.rootViewController = nil
                window.isHidden = true
            }

            func findTextViews(_ root: UIView) -> [UITextView] {
                var out: [UITextView] = []
                if let tv = root as? UITextView { out.append(tv) }
                for sub in root.subviews { out += findTextViews(sub) }
                return out
            }
            func findTextFields(_ root: UIView) -> [UITextField] {
                var out: [UITextField] = []
                if let tf = root as? UITextField { out.append(tf) }
                for sub in root.subviews { out += findTextFields(sub) }
                return out
            }

            var presentedRoot: UIView?
            try await waitForLayout {
                host.view.layoutIfNeeded()
                presentedRoot = host.presentedViewController?.view
                guard let root = presentedRoot else { return false }
                root.layoutIfNeeded()
                return !findTextFields(root).isEmpty || !findTextViews(root).isEmpty
            }

            let dialogView = try #require(presentedRoot)
            if let tf = findTextFields(dialogView).first {
                #expect(tf.text == "重构 API 层")
                tf.text = "重构 API 层 v2"
                tf.sendActions(for: .editingChanged)
                dialogView.layoutIfNeeded()
                #expect(tf.text == "重构 API 层 v2")
            } else if let tv = findTextViews(dialogView).first {
                #expect(tv.text == "重构 API 层")
                tv.text = "重构 API 层 v2"
                tv.delegate?.textViewDidChange?(tv)
                dialogView.layoutIfNeeded()
                #expect(tv.text == "重构 API 层 v2")
            }
        }

        // Once session data arrives, `canSubmit` turns true and the real code-point cap applies.
        let arrivedVM = PBSessionViewModel.with {
            $0.header = .with {
                $0.found = true
                $0.title = .with { $0.literal = "重构 API 层" }
            }
            $0.actions = .with {
                $0.renameMaxCodePoints = 10
            }
        }
        let readyState = SessionRenameDialogState(vm: arrivedVM, fallbackTitle: "重构 API 层")
        #expect(readyState.canSubmit)
        #expect(readyState.limit == 10)
        #expect(readyState.filter("1234567890ABC") == "1234567890")
    }

    @Test func wideSidebarCollapsePersistsAndWideHomeKeepsNoticesAndOfflineComposer() async throws {
        await WindowTestGate.shared.acquire()
        defer { WindowTestGate.shared.release() }
        let scene = try #require(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)

        let suiteName = "wide-sidebar-persist-" + UUID().uuidString
        let defaults = UserDefaults(suiteName: suiteName)!
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let store1 = SettingsStore(defaults: defaults)
        #expect(!store1.settings.wideSidebarCollapsed)
        store1.setWideSidebarCollapsed(true)
        #expect(store1.settings.wideSidebarCollapsed)

        let store2 = SettingsStore(defaults: defaults)
        #expect(store2.settings.wideSidebarCollapsed, "Collapsed sidebar preference must persist across launches")
        store2.setWideSidebarCollapsed(false)
        #expect(!SettingsStore(defaults: defaults).settings.wideSidebarCollapsed)

        let toggleSize = UIHostingController(rootView: SidebarToggleButton(isCollapsed: false, action: {}))
            .sizeThatFits(in: CGSize(width: 200, height: 200))
        #expect(toggleSize.width >= 43.5 && toggleSize.height >= 43.5)

        // Wide sidebar must keep banners even when `showInSidebar` is false (e.g. prefs load failed retry),
        // and `WideEmpty` must keep `NewSessionBox` visible when a project exists even while computers are offline.
        let model = AppModel(settings: store2)
        let remote = Demo.remote()
        model.showDemo(account: Demo.account, remote: remote, world: Demo.world(.everyday))
        try await withAsyncCleanup({
            await model.closeAsyncForTest()
            ImageCenter.remove(remote)
        }) {
            let context = try #require(model.context)
            let nav = Navigator()
            var home = PBCoreHomeViewModel()
            home.canStart = false
            home.scopeKey = "/Users/me/Code/foo"
            home.scopeTitle = .with { $0.literal = "foo" }
            home.banners = [
                .with {
                    $0.kind = "prefs_load_failed"
                    $0.errorTone = true
                    $0.showInSidebar = false
                    $0.text = .with { $0.literal = "项目读取失败" }
                    $0.actionLabel = .with { $0.literal = "重试" }
                    $0.action = .retryLoad
                },
            ]
            var settings = PBSettingsViewModel()
            settings.diskReminders = [
                .with {
                    $0.machineID = "mac"
                    $0.title = .with { $0.literal = "MacBook 磁盘仅剩 8 GB" }
                    $0.detail = .with { $0.literal = "查看占用" }
                },
            ]
            context.core.home = home
            context.core.settings = settings

            #expect(HomeContent.sidebarVisibleBanners(home).map(\.kind) == ["prefs_load_failed"])
            #expect(WideEmpty.showsInlineNewSession(tab: .home, resolvedProjectKey: home.scopeKey))
            #expect(!WideEmpty.showsInlineNewSession(tab: .home, resolvedProjectKey: ""))
            #expect(!WideEmpty.showsInlineNewSession(tab: .schedules, resolvedProjectKey: home.scopeKey))

            let sidebarHost = UIHostingController(
                rootView: HomeContent(
                    home: home,
                    settings: settings,
                    filterText: .constant("")
                )
                .environment(\.sidebarCreate, SidebarCreate(enabled: false, action: {}))
                .environment(\.wideSidebarControl, WideSidebarControl(isCollapsed: false, toggle: {}))
                .environment(context)
                .environment(model)
                .environment(nav)
            )
            sidebarHost.view.frame = CGRect(x: 0, y: 0, width: 292, height: 768)
            sidebarHost.view.setNeedsLayout()
            sidebarHost.view.layoutIfNeeded()

            let wideEmptyHost = UIHostingController(
                rootView: WideEmpty(tab: .home)
                    .environment(\.horizontalSizeClass, .regular)
                    .environment(\.wideSidebarControl, WideSidebarControl(isCollapsed: true, toggle: {}))
                    .environment(context)
                    .environment(model)
                    .environment(nav)
            )
            let window = UIWindow(windowScene: scene)
            window.frame = CGRect(x: 0, y: 0, width: 1024, height: 768)
            window.rootViewController = wideEmptyHost
            window.isHidden = false
            defer {
                window.rootViewController = nil
                window.isHidden = true
            }

            func hasComposerInput(_ view: UIView) -> Bool {
                if view is UITextField || view is UITextView { return true }
                return view.subviews.contains(where: hasComposerInput)
            }
            try await waitForLayout {
                wideEmptyHost.view.layoutIfNeeded()
                return hasComposerInput(wideEmptyHost.view)
            }
            #expect(hasComposerInput(wideEmptyHost.view))
        }
    }

    @Test func wideNewTaskSentenceClamps60CharProjectNameWithinNarrowSplitWidth() {
        let longName = String(repeating: "超长项目名测试", count: 10) // 70 chars (> 60)
        let vm = PBCoreNewSessionViewModel.with {
            $0.projectKey = "/Users/me/Code/" + longName
            $0.projectName = .with { $0.literal = longName }
            $0.machineSelectable = true
            $0.machineName = "MacBook-Pro"
            $0.config.agent = .codex
            $0.availableAgents = [
                .with { $0.agent = .codex; $0.displayName = "Codex"; $0.selected = true },
                .with { $0.agent = .claude; $0.displayName = "Claude Code" },
            ]
        }
        let host = UIHostingController(
            rootView: WideNewTaskSentence(
                vm: vm,
                onMachine: {},
                onProject: {},
                onSelectAgent: { _ in }
            )
            .frame(width: 320)
        )
        let fitted = host.sizeThatFits(in: CGSize(width: 320, height: 600))
        #expect(fitted.width <= 320.5, "60+ char project name must truncate within row width instead of overflowing")
        #expect(fitted.height > 40)
    }

    private func render<V: View>(_ view: V) {
        let host = UIHostingController(rootView: view)
        let size = host.sizeThatFits(in: CGSize(width: 390, height: 1200))
        #expect(size.width <= 390.5)
        host.view.frame = CGRect(x: 0, y: 0, width: 390, height: 844)
        host.view.setNeedsLayout()
        host.view.layoutIfNeeded()
    }
}
#endif
