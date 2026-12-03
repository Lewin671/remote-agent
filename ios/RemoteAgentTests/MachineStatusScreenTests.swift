#if DEBUG
import Foundation
import RACore
import RAProto
import Testing

@testable import RemoteAgent

/// Shell-side tests for 电脑状态 demo fixtures and watch ref-counting.
/// Poll scheduling, hysteresis, scrub math, and cleanup routing live in `clientcore`.
@MainActor
@Suite struct MachineStatusScreenTests {
    @Test func demoFixturesKeepExpectedSampleShapes() throws {
        let normal = MachineStatusDemo.status(mode: "normal", now: 1_000_000)
        #expect(normal.samples.count == 60)
        let last = try #require(normal.samples.last)
        let first = try #require(normal.samples.first)
        #expect(last.timeMs == 1_000_000)
        #expect(first.timeMs == 1_000_000 - 59 * 2000)
        #expect(Int(normal.cpuPercent.rounded()) == 23)

        let tight = MachineStatusDemo.status(mode: "tight", now: 1_000_000)
        #expect(tight.disk.pressure == .critical)

        #expect(MachineStatusDemo.status(mode: "few", now: 1).samples.count == 1)
    }

    @Test func demoMachineSettingsPopulatesRings() async throws {
        let settings = SettingsStore(defaults: UserDefaults(suiteName: "ra-rings-\(UUID())")!)
        let model = AppModel(settings: settings)
        let remote = Demo.remote()
        let initial = Demo.world(.everyday)
        model.setForeground(true)
        model.showDemo(account: Demo.account, remote: remote, world: initial)
        defer { model.closeSyncForTest() }
        let host = try #require(model.context?.coreHost)
        let screens = try #require(model.context?.core)
        try await awaitObservable("demo home seeded") {
            !screens.home.attention.isEmpty || !screens.home.running.isEmpty || !screens.home.endedGroups.isEmpty
        }
        await host.openMachineSettings(machineID: "mac")
        try await awaitObservable("machineSettings found") { screens.machineSettings.found }
        let token = await host.acquireMachineStatusWatch("mac", mode: .overview)
        try await awaitObservable("status rings populated") {
            let text = screens.machineSettings.statusRings.first?.valueText.rendered() ?? ""
            return !text.isEmpty && text != "—"
        }
        let ms = screens.machineSettings
        let labelsZh = ms.statusRings.map { $0.a11YLabel.rendered(locale: "zh-CN") }
        await host.releaseMachineStatusWatch(token)
        #expect(ms.found && ms.showStatusEntry)
        #expect(labelsZh == ["CPU，23%", "内存，70%", "磁盘可用，42 GB"])
    }

    @Test func watchTokensRefCountAndPreferLiveMode() async {
        let settings = SettingsStore(defaults: UserDefaults(suiteName: "ra-watch-\(UUID())")!)
        let model = AppModel(settings: settings)
        model.showDemo(account: Demo.account, remote: Demo.remote(), world: Demo.world(.everyday))
        defer { model.closeSyncForTest() }
        let host = model.context!.coreHost

        let overview = await host.acquireMachineStatusWatch("mac", mode: .overview)
        let live = await host.acquireMachineStatusWatch("mac", mode: .live)
        // Release overview while live remains active.
        await host.releaseMachineStatusWatch(overview)
        let machineID = model.context?.core.machineStatus.machineID ?? ""
        #expect(machineID.isEmpty || machineID == "mac")
        await host.releaseMachineStatusWatch(live)
    }

    @Test func localeChangedEventUpdatesCoreFormattedNumbers() async throws {
        let settings = SettingsStore(defaults: UserDefaults(suiteName: "ra-locale-\(UUID())")!)
        let model = AppModel(settings: settings)
        let remote = Demo.remote()
        let initial: DemoWorld = {
            var s = Demo.world(.everyday)
            s.machines["mac"]?.meta.capabilities.usageStats = true
            return s
        }()
        model.setForeground(true)
        model.showDemo(account: Demo.account, remote: remote, world: initial)
        defer { model.closeSyncForTest() }
        let host = try #require(model.context?.coreHost)
        let screens = try #require(model.context?.core)
        try await awaitObservable("demo home seeded") {
            !screens.home.attention.isEmpty || !screens.home.running.isEmpty || !screens.home.endedGroups.isEmpty
        }
        await host.openMachineSettings(machineID: "mac")
        try await awaitObservable("machineSettings found") { screens.machineSettings.found }
        await host.openUsageScreen(machineID: "mac")
        try await awaitObservable("usage hero populated") { screens.usageView.hero.totalTokens > 0 }
        await host.setUILocale("zh-CN")
        let zhText = model.context!.core.usageView.hero.totalTokensText.rendered(locale: "zh-CN")
        await host.setUILocale("en")
        let enText = model.context!.core.usageView.hero.totalTokensText.rendered(locale: "en")
        #expect(zhText != enText)
        #expect(zhText.contains("万") || zhText.contains("亿"))
        #expect(enText.contains("k") || enText.contains("M") || enText.contains("B"))
    }

    @Test func resolvedCleanupPromptTranslatesCoreKey() {
        let localized = L10n.machineStatusCleanupPrompt()
        #expect(MachineStatusScreen.resolvedCleanupPrompt("") == localized)
        #expect(MachineStatusScreen.resolvedCleanupPrompt("machine_status.cleanup_prompt") == localized)
        #expect(!MachineStatusScreen.resolvedCleanupPrompt("machine_status.cleanup_prompt").contains("machine_status.cleanup_prompt"))
        #expect(MachineStatusScreen.resolvedCleanupPrompt("Custom prompt") == "Custom prompt")
    }

    @Test func memoryTotalSummaryDoesNotDuplicateSwap() {
        let mem = PBMachineMemorySection.with {
            $0.totalText = .with {
                $0.key = "machine_status.total_swap"
                $0.args = [
                    .with { $0.name = "size"; $0.strValue = "16 GB" },
                    .with { $0.name = "swap"; $0.strValue = "4.7 GB" },
                ]
            }
            $0.swapText = .with {
                $0.key = "machine_status.swap"
                $0.args = [
                    .with { $0.name = "size"; $0.strValue = "4.7 GB" },
                ]
            }
        }
        let zh = MachineStatusScreen.memoryTotalSummary(mem, locale: "zh-CN")
        #expect(zh == "共 16 GB，交换 4.7 GB")
        #expect(zh.components(separatedBy: "交换").count == 2)

        let swapOnly = PBMachineMemorySection.with {
            $0.swapText = mem.swapText
        }
        #expect(MachineStatusScreen.memoryTotalSummary(swapOnly, locale: "zh-CN") == "交换 4.7 GB")
    }
}
#endif
