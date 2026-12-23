#if DEBUG
import Foundation
import RACore
import RAProto
import SwiftUI
import Testing
import UIKit

@testable import RemoteAgent

@MainActor
@Suite struct SettingsGoldenTests {
    private func render<V: View>(_ view: V, width: CGFloat = 390) {
        let suite = "golden-\(UUID())"
        let defaults = UserDefaults(suiteName: suite)!
        defer { defaults.removePersistentDomain(forName: suite) }
        let settings = SettingsStore(defaults: defaults)
        let model = AppModel(settings: settings)
        let host = UIHostingController(
            rootView: view
                .environment(model)
                .environment(settings)
                .environment(Navigator())
        )
        let size = host.sizeThatFits(in: CGSize(width: width, height: 2400))
        #expect(size.width <= width + 0.5 && size.height > 0)
        host.view.frame = CGRect(x: 0, y: 0, width: width, height: 844)
        host.view.setNeedsLayout()
        host.view.layoutIfNeeded()
    }

    @Test func settingsOverviewGoldenCardsAndRowsRenderWithoutOverflow() {
        let settingsVMs = ScreenGoldens.settingsAll("settings_overview")
        let devicesVMs = ScreenGoldens.devicesAll("settings_overview")
        let clientVMs = ScreenGoldens.clientDetails("settings_overview")
        #expect(settingsVMs.count == 4)  // includes the connCheckBreakdown snapshot
        #expect(settingsVMs[2].connCheck.serverValueText.key.isEmpty)
        #expect(settingsVMs[2].connCheck.serverValueText.literal == "dial tcp: timeout")
        #expect(devicesVMs.count == 1)
        #expect(clientVMs.count == 2)

        for vm in settingsVMs {
            #expect(vm.machines.allSatisfy { !$0.machineID.isEmpty && $0.disambiguator.isEmpty })
            #expect(vm.connCheck.hasFooterText)
            render(SettingsPage {
                VStack(spacing: 10) {
                    ForEach(vm.machines, id: \.machineID) { m in
                        MachineCard(machine: m)
                    }
                }
                .padding(.horizontal, 16)
                HomeDiskReminders(reminders: vm.diskReminders)
            })
        }
        // Plan B edge states: online direct + disk alert + warn/exhausted quotas, duplicate disambiguator,
        // protocol mismatch, offline dimmed, and archived/removed with secondary note (no duplicate text).
        let edgeCards: [PBMachineListCardView] = [
            .with {
                $0.machineID = "11223344556674c7"
                $0.name = "MacBook"
                $0.disambiguator = "74c7"
                $0.disambiguatorA11Y = .with { $0.literal = "设备编号 74c7" }
                $0.online = true
                $0.member = true
                $0.directActive = true
                $0.appearance = .normal
                $0.metaSeparator = "·"
                $0.metaSegments = [
                    .with { $0.text = .with { $0.literal = "在线" } },
                    .with { $0.text = .with { $0.literal = "直连" }; $0.icon = .direct },
                ]
                $0.statusDot = .greenLive
                $0.statusText = .with { $0.literal = "在线" }
                $0.alerts = [
                    .with {
                        $0.kind = .diskLow
                        $0.text = .with { $0.literal = "磁盘剩 4.2 GB" }
                        $0.warn = true
                    },
                ]
                $0.quotaItems = [
                    .with {
                        $0.agent = .codex
                        $0.agentName = "Codex"
                        $0.remainingPercent = 12
                        $0.warn = true
                        $0.valueText = .with { $0.literal = "剩 12%" }
                    },
                    .with {
                        $0.agent = .claude
                        $0.agentName = "Claude Code"
                        $0.remainingPercent = 0
                        $0.exhausted = true
                        $0.warn = true
                        $0.valueText = .with { $0.literal = "已用尽" }
                    },
                ]
            },
            .with {
                $0.machineID = "112233445566a91e"
                $0.name = "MacBook"
                $0.disambiguator = "a91e"
                $0.disambiguatorA11Y = .with { $0.literal = "设备编号 a91e" }
                $0.online = true
                $0.member = true
                $0.appearance = .normal
                $0.metaSeparator = "·"
                $0.metaSegments = [
                    .with { $0.text = .with { $0.literal = "需更新" } },
                ]
                $0.statusDot = .orangeStatic
                $0.statusText = .with { $0.literal = "需更新" }
                $0.alerts = [
                    .with {
                        $0.kind = .protocolMismatch
                        $0.text = .with { $0.literal = "协议版本不一致，需更新此应用" }
                        $0.warn = true
                    },
                ]
            },
            .with {
                $0.machineID = "11223344556677889900aabbccddeeff"
                $0.name = "Old Studio"
                $0.online = false
                $0.member = false
                $0.dimmed = true
                $0.appearance = .removed
                $0.metaSeparator = "·"
                $0.metaSegments = [
                    .with { $0.text = .with { $0.literal = "已移除" } },
                    .with { $0.text = .with { $0.literal = "保留历史会话记录" } },
                ]
                $0.statusDot = .unspecified
                $0.statusText = .with { $0.literal = "已移除" }
                $0.secondaryNote = .with { $0.literal = "保留历史会话记录" }
            },
        ]
        render(SettingsPage {
            VStack(spacing: 10) {
                ForEach(edgeCards, id: \.machineID) { MachineCard(machine: $0) }
            }
            .padding(.horizontal, 16)
        })
        render(SettingsPage {
            VStack(spacing: 10) {
                ForEach(edgeCards, id: \.machineID) { MachineCard(machine: $0) }
            }
            .padding(.horizontal, 16)
        }.environment(\.dynamicTypeSize, .accessibility3))
        for d in devicesVMs {
            render(SettingsPage {
                GroupCard {
                    ForEach(d.clients, id: \.deviceID) { c in
                        ClientRow(client: c)
                    }
                    ForEach(d.unfinishedPairings, id: \.deviceID) { c in
                        ClientRow(client: c)
                    }
                }
            })
        }
    }

    @Test func machineSettingsGoldenViewsRenderEveryStep() {
        let vms = ScreenGoldens.machineSettingsAll("machine_settings_edit")
        #expect(vms.count == 4)
        for vm in vms {
            render(MachineScreenContent(
                vm: vm,
                onOpenStatus: {},
                onOpenQuota: {},
                onOpenUsage: {},
                onOpenStorage: {},
                onOpenProjects: {},
                onToggleDirect: { _ in },
                onRetryDirect: {},
                onRetrySettings: {},
                onRefresh: nil,
                onSelectAgent: { _ in },
                onToggleAgent: { _, _ in },
                onUpdateAgentDefaults: { _, _, _, _ in },
                onUpdateDaemonSettings: { _, _, _, _ in },
                managementSection: { EmptyView() }
            ))
            if vm.hasAttachmentStorage && vm.attachmentStorage.loaded {
                render(MachineStorageContent(
                    vm: vm,
                    onRefresh: nil,
                    onRetry: {},
                    onSelectQuota: { _ in },
                    onClear: {}
                ))
            }
        }
    }

    @Test func demoUsageStatsSurvivesEmptyBuckets() {
        // 空 bounds 时演示数据按最近 7 天补齐区间；上一周期的请求数不能因无符号减法下溢而崩溃
        let stats = SettingsDemo.usageStats(request: PBGetUsageStatsRequest(), machineID: "m", now: 1_760_000_000_000)
        #expect(!stats.series.isEmpty)
        #expect(stats.series.allSatisfy { $0.previous.usageRequestCount >= 3 })
    }

    @Test func localCalendarPopulatesRequirementsAndAgentSlugsMapCleanly() throws {
        let nowMs: Int64 = 1_760_000_000_000
        let tz = try #require(TimeZone(identifier: "America/Los_Angeles"))
        let cal = CoreHost.makeLocalCalendar(nowMs: nowMs, monthHistory: 36, dayHistory: 180, timeZone: tz)
        #expect(cal.months.count == 36)
        #expect(cal.dayStartsMs.count == 181)
        #expect(cal.timezone == "America/Los_Angeles")
        #expect(cal.hasTzOffset_p)
        #expect(cal.dayStartsMs[179] == cal.todayStartMs)
        #expect(cal.weekStartMs == cal.dayStartsMs[173])

        #expect(MachineScreenContent<EmptyView>.parseAgentSlug("claude") == .claude)
        #expect(MachineScreenContent<EmptyView>.parseAgentSlug("codex") == .codex)
        #expect(MachineScreenContent<EmptyView>.agentSlug(.claude) == "claude")
    }

    @Test func usageScreenRendersAllFourMetricsAndEmptyStates() {
        let strip = PBCoreUsageMetricStripView.with {
            $0.hasValue_p = true
            $0.currentValue = 0.94
            $0.currentValueText = .with { $0.literal = "94%" }
            $0.hasRange_p = true
            $0.showRange = true
            $0.minValue = 0.90
            $0.maxValue = 0.97
            $0.minValueText = .with { $0.literal = "90%" }
            $0.maxValueText = .with { $0.literal = "97%" }
            $0.scaleMin = 0.88
            $0.scaleMax = 0.99
            $0.lastValidIndex = 1
            $0.allPoints = [
                .with { $0.hasValue_p = true; $0.value = 0.91 },
                .with { $0.hasValue_p = true; $0.value = 0.96 },
            ]
        }
        let vm = PBCoreUsageViewModel.with {
            $0.machineID = "mac"
            $0.machineName = "Workstation"
            $0.subtitle = .with { $0.literal = "Workstation" }
            $0.found = true
            $0.supported = true
            $0.online = true
            $0.preset = .today
            $0.rangeDays = 1
            $0.sortBy = .tokens
            $0.hasAnyUsage_p = true
            $0.emptyKind = .none
            $0.chartsA11YLabel = .with { $0.literal = "Workstation usage" }
            $0.hero = .with {
                $0.totalModelCount = 2
                $0.totalTokens = 720_000_000
                $0.totalTokensText = .with { $0.literal = "7.2亿" }
                $0.scopeText = .with { $0.literal = "全部 2 个模型" }
                $0.sublineText = .with { $0.literal = "862 次请求 · ▼72%" }
                $0.requestCount = 862
                $0.hasTokensDelta_p = true
                $0.tokensDeltaPercent = -72
                $0.periodCompositionRows = 5
                $0.composition = .with {
                    $0.uncachedInputTokens = 42_260_000
                    $0.cacheReadTokens = 670_000_000
                    $0.cacheWriteTokens = 4_400_000
                    $0.outputTokens = 3_240_000
                    $0.reasoningOutputTokens = 1_360_000
                    $0.uncachedInputText = .with { $0.literal = "4,226万" }
                    $0.cacheReadText = .with { $0.literal = "6.7亿" }
                    $0.cacheWriteText = .with { $0.literal = "440万" }
                    $0.outputText = .with { $0.literal = "324万" }
                    $0.reasoningOutputText = .with { $0.literal = "136万" }
                }
            }
            $0.barChart = .with {
                $0.yMax = 100_000_000
                $0.yMid = 50_000_000
                $0.yMaxText = .with { $0.literal = "1亿" }
                $0.yMidText = .with { $0.literal = "5,000万" }
                $0.buckets = [
                    .with {
                        $0.allTokens = 45_000_000
                        $0.hasData_p = true
                    },
                    .with {
                        $0.allTokens = 85_000_000
                        $0.hasData_p = true
                    },
                ]
            }
            $0.cacheHitStrip = strip
            $0.outputSpeedStrip = strip
            $0.ttftStrip = strip
            $0.rows = [
                .with {
                    $0.agent = .codex
                    $0.agentName = "Codex"
                    $0.model = "gpt-6-astra"
                    $0.seriesKey = "1:gpt-6-astra"
                    $0.shareRatio = 1
                    $0.totalTokens = 380_000_000
                    $0.totalTokensText = .with { $0.literal = "3.8亿" }
                    $0.hasCacheHit_p = true
                    $0.cacheHitRate = 0.96
                    $0.cacheHitText = .with { $0.literal = "96%" }
                    $0.hasSpeed_p = true
                    $0.speedP50 = 118
                    $0.speedText = .with { $0.literal = "118" }
                    $0.hasTtft_p = true
                    $0.ttftP50Ms = 400
                    $0.ttftText = .with { $0.literal = "0.4s" }
                },
                .with {
                    $0.agent = .claude
                    $0.agentName = "Claude Code"
                    $0.model = "claude-sonnet-4-6"
                    $0.seriesKey = "2:claude-sonnet-4-6"
                    $0.shareRatio = 0.05
                    $0.totalTokens = 18_000_000
                    $0.totalTokensText = .with { $0.literal = "1,800万" }
                },
            ]
        }
        render(UsageScreenContent(vm: vm))
        render(UsageScreenContent(vm: PBCoreUsageViewModel.with {
            $0.machineID = "mac"
            $0.machineName = "Workstation"
            $0.found = true
            $0.supported = true
            $0.online = true
            $0.preset = .today
            $0.hasAnyUsage_p = false
            $0.emptyKind = .noRecords
        }))
        render(UsageScreenContent(vm: PBCoreUsageViewModel.with {
            $0.machineID = "mac"
            $0.machineName = "Workstation"
            $0.found = true
            $0.supported = false
            $0.emptyKind = .unsupported
            $0.emptyTitle = .with { $0.literal = "Unsupported" }
            $0.emptyBody = .with { $0.literal = "Update daemon" }
        }))
    }

    @Test func machineStatusGoldenViewsRenderEveryStep() {
        let vms = ScreenGoldens.machineStatuses("machine_status_lifecycle")
        #expect(vms.count == 5)
        for vm in vms {
            render(MachineStatusScreenContent(
                vm: vm,
                onRetry: {},
                onSelectMain: { _ in },
                onScrub: { _, _, _ in },
                onStepScrub: { _, _ in },
                onSelectTab: { _ in },
                onOpenStorage: {},
                onCleanup: {},
                onOpenSession: { _ in }
            ))
        }
    }

    @Test func machineQuotaGoldenViewsRenderEveryStep() {
        let vms = ScreenGoldens.quotas("machine_quota")
        #expect(vms.count == 2)
        for vm in vms {
            render(QuotaScreenContent(vm: vm))
        }
    }

    @Test func paletteSwatchRowFollowsFivePaletteOrderAndSwitchesIndependently() throws {
        let emptyAppearance = PBAppearanceView()
        #expect(PaletteSwatchRow.items(from: emptyAppearance).isEmpty)

        let goldenVMs = ScreenGoldens.settingsAll("settings_overview")
        let first = try #require(goldenVMs.first)
        let coreItems = PaletteSwatchRow.items(from: first.appearance)
        #expect(coreItems.map(\.id) == [.blue, .teal, .green, .gray, .wine])
        #expect(coreItems.allSatisfy { !$0.label.isEmpty })

        for pal in PaletteId.allCases {
            render(
                GroupCard {
                    PaletteSwatchRow(
                        appearance: first.appearance,
                        selectedPalette: pal,
                        onSelect: { _ in }
                    )
                },
                width: 390
            )
            render(
                GroupCard {
                    PaletteSwatchRow(
                        appearance: first.appearance,
                        selectedPalette: pal,
                        onSelect: { _ in }
                    )
                }
                .environment(\.horizontalSizeClass, .regular),
                width: 640
            )
        }
    }

    @Test func checkRowExposesToggleRepresentationAndUsageModelTableCapsAccessibilityScaling() async throws {
        await WindowTestGate.shared.acquire()
        defer { WindowTestGate.shared.release() }
        let scene = try #require(UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first)

        // #166: Unchecked and checked `CheckRow` expose `Toggle` (`UISwitch` / `0` or `1` accessibilityValue / `.toggleButton`) accessibility representation.
        let toggleBit = UIAccessibilityTraits(rawValue: 0x0000_0000_0020_0000) // UIAccessibilityTraitToggleButton / switchButton
        for checked in [false, true] {
            let expectedVal = checked ? "1" : "0"
            let host = UIHostingController(rootView: CheckRow("已离线保存恢复码", isOn: .constant(checked)))
            let window = UIWindow(windowScene: scene)
            window.frame = CGRect(x: 0, y: 0, width: 390, height: 120)
            window.rootViewController = host
            window.isHidden = false
            defer {
                window.rootViewController = nil
                window.isHidden = true
            }
            host.view.layoutIfNeeded()

            func hasToggleTraitOrSwitchValue(_ root: UIView) -> Bool {
                if root is UISwitch { return true }
                if !root.accessibilityTraits.intersection(toggleBit).isEmpty { return true }
                if root.accessibilityValue == expectedVal { return true }
                if let els = root.accessibilityElements {
                    for case let obj as NSObject in els {
                        if !obj.accessibilityTraits.intersection(toggleBit).isEmpty || obj.accessibilityValue == expectedVal {
                            return true
                        }
                    }
                }
                return root.subviews.contains(where: hasToggleTraitOrSwitchValue)
            }
            #expect(hasToggleTraitOrSwitchValue(host.view), "CheckRow(checked: \(checked)) must expose Toggle accessibility semantics")
        }

        // #167: `UsageModelTable` caps Dynamic Type at `.xxxLarge` so 200% (`.accessibility2`) does not blow up and truncate numeric columns.
        var usageVM = PBCoreUsageViewModel()
        usageVM.found = true
        usageVM.supported = true
        usageVM.hasAnyUsage_p = true
        usageVM.sortBy = .tokens
        usageVM.sortHeaderTexts = [
            .with { $0.literal = "用量" },
            .with { $0.literal = "命中" },
            .with { $0.literal = "速度" },
            .with { $0.literal = "首字" },
        ]
        usageVM.rows = [
            .with {
                $0.agent = .codex
                $0.agentName = "Codex"
                $0.model = "gpt-6-astra"
                $0.seriesKey = "1:gpt-6-astra"
                $0.shareRatio = 1
                $0.totalTokens = 380_000_000
                $0.totalTokensText = .with { $0.literal = "3.8亿" }
                $0.hasCacheHit_p = true
                $0.cacheHitRate = 0.96
                $0.cacheHitText = .with { $0.literal = "96%" }
                $0.hasSpeed_p = true
                $0.speedP50 = 118
                $0.speedText = .with { $0.literal = "118" }
                $0.hasTtft_p = true
                $0.ttftP50Ms = 400
                $0.ttftText = .with { $0.literal = "0.4s" }
            },
        ]
        let cappedTable = UIHostingController(
            rootView: UsageModelTable(vm: usageVM, isWide: false, onSelectSort: { _ in }, onSelectRow: { _ in })
                .environment(\.dynamicTypeSize, .xxxLarge)
        )
        let a11yTable = UIHostingController(
            rootView: UsageModelTable(vm: usageVM, isWide: false, onSelectSort: { _ in }, onSelectRow: { _ in })
                .environment(\.dynamicTypeSize, .accessibility2)
        )
        let h1 = cappedTable.sizeThatFits(in: CGSize(width: 390, height: 2400)).height
        let h2 = a11yTable.sizeThatFits(in: CGSize(width: 390, height: 2400)).height
        #expect(h1 > 40 && abs(h2 - h1) <= 1.0, "UsageModelTable must clamp Dynamic Type at .xxxLarge (h1=\(h1), h2=\(h2))")
    }
}
#endif
