#if DEBUG
import Foundation
import RACore
import RAProto
import Testing

@testable import RemoteAgent

/// Shell-side tests for 电脑状态 demo fixtures and chart rendering.
/// Poll scheduling, watch ref-counting/mode merge, hysteresis, scrub math, and cleanup routing live in `clientcore`.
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

    @Test func releasingLiveMachineStatusWatchClearsActiveMachineStatusID() async throws {
        let settings = SettingsStore(defaults: UserDefaults(suiteName: "ra-live-watch-\(UUID())")!)
        let model = AppModel(settings: settings)
        let remote = Demo.remote()
        model.setForeground(true)
        model.showDemo(account: Demo.account, remote: remote, world: Demo.world(.everyday))
        defer { model.closeSyncForTest() }
        let host = try #require(model.context?.coreHost)

        let t1 = await host.acquireMachineStatusWatch("mac", mode: .live)
        let t2 = await host.acquireMachineStatusWatch("mac", mode: .live)
        #expect(await host.activeMachineStatusID == "mac")

        await host.releaseMachineStatusWatch(t1)
        #expect(await host.activeMachineStatusID == "mac")

        await host.releaseMachineStatusWatch(t2)
        #expect(await host.activeMachineStatusID == "")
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

    private func chartPoint(_ timeMs: Int64, _ value: Double) -> PBMachineChartPoint {
        PBMachineChartPoint.with {
            $0.timeMs = timeMs
            $0.value = value
        }
    }

    @Test func chartTimelineTableCoversPlaybackRules() {
        struct Step {
            let nowMs: Double
            let firstMs: Int64
            let latestMs: Int64
            var moving: Bool = true
            var offsetMs: Int64? = 2_800
            let expected: Double
            var tolerance: Double = 1e-6
        }
        struct Case {
            let name: String
            let steps: [Step]
        }

        let steadyT0: Double = 218_400
        let steadySteps: [Step] = [Step(nowMs: steadyT0, firstMs: 100_000, latestMs: 218_000, offsetMs: 2_800, expected: steadyT0 - 2_800)]
            + (1...60).map { i in
                let t = steadyT0 + Double(i) * 16.0
                return Step(nowMs: t, firstMs: 100_000, latestMs: 218_000, offsetMs: 2_800, expected: t - 2_800)
            }

        let cases: [Case] = [
            Case(name: "steady 1x advance with history", steps: steadySteps),
            Case(
                name: "clamps safely at latest when samples arrive late (no extrapolation)",
                steps: [
                    Step(nowMs: 100_400, firstMs: 90_000, latestMs: 100_000, offsetMs: 2_500, expected: 97_900),
                    Step(nowMs: 102_000, firstMs: 90_000, latestMs: 100_000, offsetMs: 2_500, expected: 99_500),
                    Step(nowMs: 104_500, firstMs: 90_000, latestMs: 100_000, offsetMs: 2_500, expected: 100_000),
                    Step(nowMs: 106_000, firstMs: 90_000, latestMs: 100_000, offsetMs: 2_500, expected: 100_000),
                ]
            ),
            Case(
                name: "sequence reset (latest < end) snaps immediately",
                steps: [
                    Step(nowMs: 220_400, firstMs: 100_000, latestMs: 220_000, offsetMs: 2_800, expected: 217_600),
                    Step(nowMs: 220_500, firstMs: 150_000, latestMs: 160_000, offsetMs: 2_800, expected: 160_000),
                    Step(nowMs: 160_400, firstMs: 150_000, latestMs: 160_000, offsetMs: 2_800, expected: 160_000),
                ]
            ),
            Case(
                name: "sequence reset below end aligns to target within new range",
                steps: [
                    Step(nowMs: 220_400, firstMs: 100_000, latestMs: 220_000, offsetMs: 2_800, expected: 217_600),
                    Step(nowMs: 180_400, firstMs: 150_000, latestMs: 180_000, offsetMs: 2_800, expected: 177_600),
                ]
            ),
            Case(
                name: "frame gap > 5s snaps directly to target",
                steps: [
                    Step(nowMs: 220_400, firstMs: 100_000, latestMs: 220_000, offsetMs: 2_800, expected: 217_600),
                    Step(nowMs: 226_000, firstMs: 100_000, latestMs: 226_000, offsetMs: 2_800, expected: 223_200),
                ]
            ),
            Case(
                name: "reduced motion / paused stops at latest and re-aligns on resume",
                steps: [
                    Step(nowMs: 220_400, firstMs: 100_000, latestMs: 220_000, moving: true, offsetMs: 2_800, expected: 217_600),
                    Step(nowMs: 220_500, firstMs: 100_000, latestMs: 220_000, moving: false, offsetMs: 2_800, expected: 220_000),
                    Step(nowMs: 222_500, firstMs: 100_000, latestMs: 222_000, moving: false, offsetMs: 2_800, expected: 222_000),
                    Step(nowMs: 222_600, firstMs: 100_000, latestMs: 222_000, moving: true, offsetMs: 2_800, expected: 219_800),
                ]
            ),
            Case(
                name: "fallback without playback offset starts at latest - 2000 and advances at 1x",
                steps: [
                    Step(nowMs: 220_400, firstMs: 100_000, latestMs: 220_000, offsetMs: nil, expected: 218_000),
                    Step(nowMs: 220_900, firstMs: 100_000, latestMs: 220_000, offsetMs: nil, expected: 218_500),
                    Step(nowMs: 223_000, firstMs: 100_000, latestMs: 220_000, offsetMs: nil, expected: 220_000),
                ]
            ),
            Case(
                name: "single point stays at right edge then grows smoothly on second sample",
                steps: [
                    Step(nowMs: 100_400, firstMs: 100_000, latestMs: 100_000, offsetMs: 2_700, expected: 100_000),
                    Step(nowMs: 101_400, firstMs: 100_000, latestMs: 100_000, offsetMs: 2_700, expected: 100_000),
                    // dt = 1020ms, target = 102420 - 2700 = 99720, err = 99720 - 101020 = -1300 -> rate = 0.9 -> 100000 + 918
                    Step(nowMs: 102_420, firstMs: 100_000, latestMs: 102_000, offsetMs: 2_700, expected: 100_918),
                ]
            ),
            Case(
                name: "empty latestMs returns 0",
                steps: [
                    Step(nowMs: 100_000, firstMs: 0, latestMs: 0, offsetMs: 2_800, expected: 0),
                ]
            ),
        ]

        for tc in cases {
            let tl = ChartTimeline()
            for (idx, s) in tc.steps.enumerated() {
                let actual = tl.advance(
                    nowMs: s.nowMs,
                    firstMs: s.firstMs,
                    latestMs: s.latestMs,
                    moving: s.moving,
                    playbackOffsetMs: s.offsetMs
                )
                #expect(abs(actual - s.expected) <= s.tolerance, "\(tc.name) step \(idx): got \(actual), expected \(s.expected)")
            }
        }
    }

    @Test func chartTimelineConvergesSmoothlyWithinBoundedRateWhenOffsetChanges() {
        let tl = ChartTimeline()
        let first: Int64 = 100_000
        var latest: Int64 = 220_000
        var now: Int64 = 220_400
        var prev = tl.advance(nowMs: Double(now), firstMs: first, latestMs: latest, moving: true, playbackOffsetMs: 2_800)

        // Offset widens by +600ms: slows to >= 0.9x, never reverses.
        for _ in 0..<600 {
            now += 20
            if now % 2_000 == 400 { latest += 2_000 }
            let cur = tl.advance(nowMs: Double(now), firstMs: first, latestMs: latest, moving: true, playbackOffsetMs: 3_400)
            let rate = (cur - prev) / 20.0
            #expect(rate >= 0.9 - 1e-9)
            #expect(rate <= 1.1 + 1e-9)
            #expect(cur >= prev)
            prev = cur
        }
        #expect(abs(prev - Double(now - 3_400)) < 10.0)

        // Offset shrinks by -600ms: speeds up to <= 1.1x, no lunge, never exceeds latest.
        for _ in 0..<600 {
            now += 20
            if now % 2_000 == 400 { latest += 2_000 }
            let cur = tl.advance(nowMs: Double(now), firstMs: first, latestMs: latest, moving: true, playbackOffsetMs: 2_800)
            let rate = (cur - prev) / 20.0
            #expect(rate >= 0.9 - 1e-9)
            #expect(rate <= 1.1 + 1e-9)
            #expect(cur <= Double(latest))
            prev = cur
        }
        #expect(abs(prev - Double(now - 2_800)) < 10.0)
    }

    @Test func chartFallbacksMatchArchitectureDefaults() {
        let emptyChart = PBMachineChartView()
        #expect(chartWindowMs(emptyChart) == 116_000)
        #expect(chartGapThresholdMs(emptyChart) == 10_000)

        let customChart = PBMachineChartView.with {
            $0.windowStartMs = 10_000
            $0.windowEndMs = 70_000
            $0.gapThresholdMs = 8_000
        }
        #expect(chartWindowMs(customChart) == 60_000)
        #expect(chartGapThresholdMs(customChart) == 8_000)
    }

    @Test func chartGeometryInterpolatesHeadBreaksGapsAndClipsLeftEdge() throws {
        let windowMs: Int64 = 116_000
        let gapMs: Int64 = 10_000
        let width: CGFloat = 232
        let height: CGFloat = 100

        // 1. Right-edge linear interpolation between two samples within gapThresholdMs.
        let interpPts = [chartPoint(100_000, 20), chartPoint(102_000, 60)]
        let interp = chartGeometry(
            points: interpPts,
            endMs: 101_000,
            windowMs: windowMs,
            gapThresholdMs: gapMs,
            ceiling: 100,
            plotWidth: width,
            height: height,
            padY: 0
        )
        #expect(interp.runs.count == 1)
        #expect(interp.runs[0].count == 2)
        let head = try #require(interp.head)
        #expect(abs(head.x - width) < 1e-3)
        // Interpolated value = 40.0 on ceiling 100.0 -> y = (1 - 0.4) * 100 = 60.
        #expect(abs(head.y - 60) < 1e-3)

        // 2. Gap > gapThresholdMs breaks runs; endMs inside gap does not interpolate across it.
        let gappedPts = [
            chartPoint(100_000, 20),
            chartPoint(102_000, 40),
            chartPoint(115_000, 80),
            chartPoint(117_000, 90),
        ]
        let split = chartGeometry(
            points: gappedPts,
            endMs: 117_000,
            windowMs: windowMs,
            gapThresholdMs: gapMs,
            ceiling: 100,
            plotWidth: width,
            height: height,
            padY: 0
        )
        #expect(split.runs.count == 2)
        #expect(split.runs[0].count == 2)
        #expect(split.runs[1].count == 2)
        let splitHead = try #require(split.head)
        #expect(abs(splitHead.x - width) < 1e-3)
        #expect(abs(splitHead.y - 10) < 1e-3)

        let midGap = chartGeometry(
            points: gappedPts,
            endMs: 108_000,
            windowMs: windowMs,
            gapThresholdMs: gapMs,
            ceiling: 100,
            plotWidth: width,
            height: height,
            padY: 0
        )
        #expect(midGap.runs.count == 1)
        #expect(midGap.runs[0].count == 2)
        let midHead = try #require(midGap.head)
        let expectedX = chartX(timeMs: 102_000, endMs: 108_000, windowMs: windowMs, plotWidth: width)
        #expect(abs(midHead.x - expectedX) < 1e-3)
        #expect(abs(midHead.y - 60) < 1e-3)

        // 3. Points just older than windowStart keep negative x (no clamping pile-up), older than window + gap dropped.
        let scrollPts = [
            chartPoint(0, 10),
            chartPoint(100_000, 50),
            chartPoint(110_000, 50),
            chartPoint(220_000, 50),
        ]
        let scrolled = chartGeometry(
            points: scrollPts,
            endMs: 220_000,
            windowMs: windowMs,
            gapThresholdMs: gapMs,
            ceiling: 100,
            plotWidth: width,
            height: height,
            padY: 0
        )
        let firstRunPoint = try #require(scrolled.runs.first?.first)
        #expect(firstRunPoint.x < 0)
        #expect(scrolled.runs.reduce(0) { $0 + $1.count } == 3)

        // 4. Empty points produce empty geometry and nil head.
        let empty = chartGeometry(
            points: [],
            endMs: 100_000,
            windowMs: windowMs,
            gapThresholdMs: gapMs,
            ceiling: 100,
            plotWidth: width,
            height: height,
            padY: 0
        )
        #expect(empty.runs.isEmpty)
        #expect(empty.head == nil)
    }

    @Test func nearestSampleIndexInvertsPlaybackWindowAndSkipsBufferedFuture() {
        let pts = [
            chartPoint(100_000, 10),
            chartPoint(158_000, 50),
            chartPoint(216_000, 80),
            chartPoint(218_000, 90),
        ]
        // Live playback end = 216_000, window = 116_000 -> [100_000, 216_000]; 218_000 is in jitter buffer.
        #expect(nearestSampleIndex(points: pts, endMs: 216_000, windowMs: 116_000, fracX: 0) == 0)
        #expect(nearestSampleIndex(points: pts, endMs: 216_000, windowMs: 116_000, fracX: 0.5) == 1)
        #expect(nearestSampleIndex(points: pts, endMs: 216_000, windowMs: 116_000, fracX: 1) == 2)
        // Scrub/paused end = latest 218_000 -> right edge hits 218_000 (index 3).
        #expect(nearestSampleIndex(points: pts, endMs: 218_000, windowMs: 116_000, fracX: 1) == 3)
        #expect(nearestSampleIndex(points: [], endMs: 218_000, windowMs: 116_000, fracX: 0.5) == -1)
    }
}
#endif
