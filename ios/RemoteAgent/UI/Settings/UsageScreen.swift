import RACore
import RAProto
import SwiftUI
import UIKit

/// 用量与速度 screen driven by Core's `PBCoreUsageViewModel`.
struct UsageScreen: View {
    let machineID: String
    var focusAgent: PBAgent = .unspecified
    var focusModel: String = ""
    @Environment(AccountContext.self) private var context

    var body: some View {
        let vm = context.core.usageView
        let effective = vm.machineID == machineID ? vm : loadingFallback(machineID)
        UsageScreenContent(
            vm: effective,
            onRefresh: {
                await context.coreHost.retryUsageScreen(machineID: machineID)
            },
            onSelectRange: { preset in
                Task { await context.coreHost.usageSelectRange(preset) }
            },
            onSelectCustomDates: { startMs, endMs in
                Task { await context.coreHost.usageSelectCustomDates(startMs: startMs, endMs: endMs) }
            },
            onSelectSort: { sortBy in
                Task { await context.coreHost.usageSelectSort(machineID: machineID, sortBy: sortBy) }
            },
            onSelectSeries: { key, toggle in
                Task { await context.coreHost.usageSelectSeries(machineID: machineID, seriesKey: key, toggle: toggle) }
            },
            onScrub: { idx, clear in
                Task { await context.coreHost.usageScrub(machineID: machineID, bucketIndex: idx, clear: clear) }
            },
            onRetry: {
                Task { await context.coreHost.retryUsageScreen(machineID: machineID) }
            }
        )
        .task(id: "\(machineID):\(focusAgent.rawValue):\(focusModel)") {
            await context.coreHost.openUsageScreen(
                machineID: machineID,
                focusAgent: focusAgent,
                focusModel: focusModel
            )
        }
        .onDisappear {
            let host = context.coreHost
            let id = machineID
            Task { await host.closeUsageScreen(machineID: id) }
        }
    }

    private func loadingFallback(_ id: String) -> PBCoreUsageViewModel {
        PBCoreUsageViewModel.with {
            $0.machineID = id
            $0.loading = true
            $0.supported = true
            $0.preset = .sevenDays
            $0.sortBy = .tokens
            $0.emptyKind = .loading
        }
    }
}

struct UsageScreenContent: View {
    let vm: PBCoreUsageViewModel
    var onRefresh: (@MainActor @Sendable () async -> Void)? = nil
    var onSelectRange: (PBUsageRangePreset) -> Void = { _ in }
    var onSelectCustomDates: (Int64, Int64) -> Void = { _, _ in }
    var onSelectSort: (PBCoreUsageSortColumn) -> Void = { _ in }
    var onSelectSeries: (String, Bool) -> Void = { _, _ in }
    var onScrub: (Int32, Bool) -> Void = { _, _ in }
    var onRetry: () -> Void = {}

    @State private var customSheetOpen = false
    @State private var draftStartDate = Date()
    @State private var draftEndDate = Date()

    private var preset: PBUsageRangePreset { vm.preset }

    var body: some View {
        let subtitle: String? = {
            guard vm.found, vm.hasSubtitle else { return nil }
            let text = vm.subtitle.rendered()
            return text.isEmpty ? nil : text
        }()

        Page(gray: false) {
            GeometryReader { geo in
                let isWide = geo.size.width >= 900
                Group {
                    if isWide && vm.found && vm.supported && vm.hasAnyUsage_p {
                        wideContent
                    } else {
                        narrowContent(isWide: isWide)
                    }
                }
                .toolbar {
                    if isWide {
                        ToolbarItem(placement: .topBarTrailing) {
                            HStack(spacing: 14) {
                                if preset == .custom {
                                    customRangeTrigger
                                }
                                rangeSegmented
                                    .frame(width: 290)
                            }
                        }
                    }
                }
            }
        }
        .navBar(L10n.usageTitle(), subtitle: subtitle)
        .kitSheet(isPresented: $customSheetOpen) {
            customRangeSheet
        }
    }

    // MARK: Narrow / Single-Column Layout

    @ViewBuilder private func narrowContent(isWide: Bool) -> some View {
        ScrollViewReader { proxy in
            let scroll = ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    Color.clear.frame(height: 0).id("usage-top")
                    ConnectionBar()

                    VStack(alignment: .leading, spacing: 0) {
                        if !isWide {
                            rangeSegmented
                                .padding(.horizontal, 16)
                                .padding(.top, 10)
                            if preset == .custom {
                                customRangeTrigger
                                    .frame(maxWidth: .infinity)
                                    .padding(.top, 8)
                            }
                        }

                        bannersSection

                        stateOrContent(
                            isWide: false,
                            onRowTap: { row in
                                let selecting = !row.selected
                                onSelectSeries(row.seriesKey, true)
                                if selecting {
                                    withAnimation(.easeOut(duration: 0.28)) {
                                        proxy.scrollTo("usage-top", anchor: .top)
                                    }
                                }
                            }
                        )
                    }
                }
                .frame(maxWidth: 560, alignment: .leading)
                .frame(maxWidth: .infinity, alignment: .center)
                .padding(.bottom, 24)
            }
            Group {
                if let onRefresh { scroll.refreshable { await onRefresh() } } else { scroll }
            }
            .pageScroll()
        }
    }

    // MARK: Wide Two-Column Layout (≥900pt)

    @ViewBuilder private var wideContent: some View {
        VStack(alignment: .leading, spacing: 0) {
            ConnectionBar()
            bannersSection
                .padding(.horizontal, 12)

            HStack(alignment: .top, spacing: 48) {
                ScrollView {
                    VStack(alignment: .leading, spacing: 16) {
                        UsageHeroBlock(
                            vm: vm,
                            isWide: true,
                            onClearSeries: { onSelectSeries("", false) }
                        )
                        UsageChartsStack(
                            vm: vm,
                            isWide: true,
                            onScrub: onScrub
                        )
                    }
                    .padding(.bottom, 22)
                }
                .scrollEdgeFades()
                .frame(maxWidth: 600)
                .layoutPriority(1)

                ScrollView {
                    UsageModelTable(
                        vm: vm,
                        isWide: true,
                        onSelectSort: onSelectSort,
                        onSelectRow: { row in
                            onSelectSeries(row.seriesKey, true)
                        }
                    )
                    .padding(.top, 20)
                    .padding(.bottom, 22)
                }
                .scrollEdgeFades()
                .frame(minWidth: 260, maxWidth: .infinity)
            }
            .padding(.horizontal, 28)
            .padding(.top, 6)
            .frame(maxWidth: 1120, alignment: .leading)
            .frame(maxWidth: .infinity, alignment: .center)
        }
    }

    // MARK: State Machine

    @ViewBuilder private func stateOrContent(
        isWide: Bool,
        onRowTap: @escaping (PBCoreUsageModelRowView) -> Void
    ) -> some View {
        switch vm.emptyKind {
        case .loading:
            if vm.showSkeleton { skeletonCard.padding(.horizontal, 16) }
        case .notFound:
            PageNote(vm.emptyTitle.rendered())
                .padding(.horizontal, 16)
        case .unsupported, .offlineEmpty, .loadError, .allSourcesUnavailable:
            edgeCard(
                title: vm.emptyTitle.rendered(),
                body: vm.emptyBody.rendered(),
                actionTitle: vm.emptyCanRetry ? L10n.commonRetry() : nil,
                action: vm.emptyCanRetry ? onRetry : nil
            )
        case .noRecords:
            UsageEmptyRecordsBlock(vm: vm, isWide: isWide)
                .padding(.horizontal, 16)
        case .none, .unspecified, .UNRECOGNIZED:
            if vm.hasAnyUsage_p {
                UsageHeroBlock(
                    vm: vm,
                    isWide: isWide,
                    onClearSeries: { onSelectSeries("", false) }
                )
                .padding(.horizontal, 16)

                UsageChartsStack(
                    vm: vm,
                    isWide: isWide,
                    onScrub: onScrub
                )
                .padding(.top, 16)
                .padding(.horizontal, 16)

                UsageModelTable(
                    vm: vm,
                    isWide: isWide,
                    onSelectSort: onSelectSort,
                    onSelectRow: onRowTap
                )
                .padding(.top, 22)
            }
        }
    }

    // MARK: Controls & Banners

    private var rangeSegmented: some View {
        let ranges: [(PBUsageRangePreset, String)] = [
            (.today, L10n.usageRangeToday()),
            (.sevenDays, L10n.usageRange7D()),
            (.thirtyDays, L10n.usageRange30D()),
            (.custom, L10n.usageRangeCustom()),
        ]
        let selectedIndex = Binding<Int>(
            get: {
                ranges.firstIndex { $0.0 == preset } ?? 1
            },
            set: { idx in
                guard ranges.indices.contains(idx) else { return }
                let picked = ranges[idx].0
                if picked == .custom {
                    if preset != .custom {
                        onSelectRange(.custom)
                    }
                    if syncDraftCustomDates() {
                        customSheetOpen = true
                    }
                } else {
                    onSelectRange(picked)
                }
            }
        )
        return GlassSegmented(items: ranges.map(\.1), selected: selectedIndex, fullWidth: true)
    }

    @ViewBuilder private var customRangeTrigger: some View {
        Button {
            if syncDraftCustomDates() {
                customSheetOpen = true
            }
        } label: {
            HStack(spacing: 4) {
                Text(vm.customRangeText.rendered())
                    .scaledFont(13, weight: .medium, relativeTo: .footnote)
                    .monospacedDigit()
                Image(systemName: "chevron.down")
                    .scaledFont(11, weight: .semibold, relativeTo: .caption2)
            }
            .foregroundStyle(DS.link)
            .frame(minHeight: 32)
            .padding(.horizontal, 8)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    @ViewBuilder private var bannersSection: some View {
        if !vm.banners.isEmpty {
            VStack(spacing: 8) {
                ForEach(Array(vm.banners.enumerated()), id: \.offset) { _, b in
                    let tone: BannerTone = b.isError ? .error : .plain
                    GroupBanner(
                        b.text.rendered(),
                        tone: tone,
                        action: b.canRetry ? L10n.commonRetry() : nil,
                        onAction: b.canRetry ? onRetry : nil
                    )
                }
            }
            .padding(.top, 8)
        }
    }

    @ViewBuilder private var skeletonCard: some View {
        PageCardGround()
            .frame(height: 260)
            .padding(.top, 16)
            .accessibilityLabel(L10n.commonIosLoading())
    }

    @ViewBuilder private func edgeCard(
        title: String,
        body: String,
        actionTitle: String? = nil,
        action: (() -> Void)? = nil
    ) -> some View {
        GroupCard {
            VStack(alignment: .leading, spacing: 6) {
                Text(title).font(.body.weight(.semibold)).foregroundStyle(DS.ink)
                Text(body).font(.subheadline).foregroundStyle(DS.ink2)
                if let actionTitle, let action {
                    Btn(actionTitle, kind: .primary, action: action)
                        .padding(.top, 8)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(16)
        }
        .padding(.top, 12)
    }

    @ViewBuilder private var customRangeSheet: some View {
        if let bounds = customPickerDateBounds() {
            SheetHead(L10n.usageRangeCustom(), action: L10n.commonDone()) {
                customSheetOpen = false
                let sMs = Int64(Calendar.current.startOfDay(for: draftStartDate).timeIntervalSince1970 * 1000)
                let eMs = Int64(Calendar.current.startOfDay(for: draftEndDate).timeIntervalSince1970 * 1000)
                onSelectCustomDates(sMs, eMs)
            }
            SheetGroup {
                SheetField {
                    DatePicker(
                        L10n.usageCustomStartLabel(),
                        selection: $draftStartDate,
                        in: bounds.min...bounds.max,
                        displayedComponents: .date
                    )
                    .onChange(of: draftStartDate) { _, newStart in
                        if draftEndDate < newStart { draftEndDate = newStart }
                    }
                }
                RowSeparator().padding(.horizontal, 16)
                SheetField {
                    DatePicker(
                        L10n.usageCustomEndLabel(),
                        selection: $draftEndDate,
                        in: min(draftStartDate, bounds.max)...bounds.max,
                        displayedComponents: .date
                    )
                }
            }
            Hint(L10n.usageCustomRangeLimitHint())
        }
    }

    private func customPickerDateBounds() -> (min: Date, max: Date)? {
        guard vm.minDayMs > 0, vm.maxDayMs >= vm.minDayMs else { return nil }
        return (
            Date(timeIntervalSince1970: Double(vm.minDayMs) / 1000.0),
            Date(timeIntervalSince1970: Double(vm.maxDayMs) / 1000.0)
        )
    }

    @discardableResult
    private func syncDraftCustomDates() -> Bool {
        guard let bounds = customPickerDateBounds() else { return false }
        let start = vm.customStartMs != 0 ? Date(timeIntervalSince1970: Double(vm.customStartMs) / 1000.0) : bounds.min
        let end = vm.customEndMs != 0 ? Date(timeIntervalSince1970: Double(vm.customEndMs) / 1000.0) : bounds.max
        draftStartDate = min(max(start, bounds.min), bounds.max)
        draftEndDate = min(max(end, draftStartDate), bounds.max)
        return true
    }
}

// MARK: - Hero + 5-Row Composition

private struct UsageHeroBlock: View {
    let vm: PBCoreUsageViewModel
    let isWide: Bool
    let onClearSeries: () -> Void

    @Environment(\.dynamicTypeSize) private var typeSize
    /// How much larger than at the standard text size the small text is: the column of five numbers grows with it.
    @ScaledMetric(relativeTo: .caption) private var textScale: CGFloat = 1

    private var hero: PBCoreUsageHeroView {
        vm.hasHero ? vm.hero : PBCoreUsageHeroView()
    }

    /// What it took, and how that compares with the period before: under it when both do not fit on one line.
    private var subline: some View {
        let parts = [hero.sublineText.rendered(), hero.deltaText.rendered()].filter { !$0.isEmpty }
        return ViewThatFits(in: .horizontal) {
            Text(parts.joined(separator: " · "))
            VStack(alignment: .leading, spacing: 0) {
                ForEach(parts, id: \.self) { Text($0) }
            }
        }
    }

    var body: some View {
        let compRowH: CGFloat = isWide ? 18 : 17
        let minCompH = (CGFloat(max(0, Int(hero.periodCompositionRows))) * compRowH) * textScale + 5
        let topGap: CGFloat = isWide ? 14 : 18
        let compW = (isWide ? 168 : 132) * textScale
        let bigSize: CGFloat = isWide ? 52 : 44
        // From this size on the total and the five numbers no longer fit beside each other.
        let stacked = typeSize >= .xxLarge
        let sides = stacked ? AnyLayout(VStackLayout(alignment: .leading, spacing: 4)) : AnyLayout(HStackLayout(alignment: .top, spacing: 12))

        VStack(alignment: .leading, spacing: 2) {
            scopeLine
                .frame(minHeight: 18)
                .padding(.top, topGap)

            sides {
                VStack(alignment: .leading, spacing: 3) {
                    HStack(alignment: .firstTextBaseline, spacing: 5) {
                        Text(hero.hasTotalTokensText ? hero.totalTokensText.rendered() : "0")
                            .scaledFont(bigSize, weight: .bold, design: .rounded, relativeTo: .largeTitle)
                            .tracking(-0.8)
                            .monospacedDigit()
                            .foregroundStyle(DS.ink)
                            .lineLimit(1)
                            .minimumScaleFactor(0.75)
                        Text(L10n.usageKpiUnitTokens())
                            .scaledFont(13, weight: .medium, relativeTo: .footnote)
                            .foregroundStyle(DS.ink2)
                    }

                    subline
                        .scaledFont(12, relativeTo: .caption)
                        .monospacedDigit()
                        .foregroundStyle(DS.ink2)
                        .lineLimit(1)
                        .frame(minHeight: 17 * textScale, alignment: .topLeading)
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                compositionColumn(lineHeight: compRowH * textScale, minHeight: minCompH)
                    .frame(width: stacked ? nil : compW)
            }
        }
    }

    @ViewBuilder private var scopeLine: some View {
        HStack(spacing: 5) {
            if hero.scrubbing {
                Text(hero.scopeText.rendered())
                .scaledFont(12, weight: .medium, relativeTo: .caption)
                .monospacedDigit()
                .foregroundStyle(DS.ink)
                .lineLimit(1)

                if hero.hasSelectedModel_p {
                    let dotModel = "· " + hero.selectedModel
                    Text(dotModel)
                        .scaledFont(12, relativeTo: .caption)
                        .foregroundStyle(DS.ink2)
                        .lineLimit(1)
                        .truncationMode(.middle)
                }
            } else if hero.hasSelectedModel_p {
                if let glyph = AgentGlyph(hero.selectedAgent) {
                    AgentMarkShape(glyph: glyph)
                        .fill(DS.ink2)
                        .frame(width: 13, height: 13)
                        .accessibilityLabel(hero.selectedAgentName.or(agentName(hero.selectedAgent)))
                }
                Text(hero.hasScopeText ? hero.scopeText.rendered() : hero.selectedModel)
                    .scaledFont(12, weight: .medium, relativeTo: .caption)
                    .foregroundStyle(DS.ink)
                    .lineLimit(1)
                    .truncationMode(.middle)

                Button(action: onClearSeries) {
                    ZStack {
                        Circle()
                            .fill(DS.sel)
                            .frame(width: 18, height: 18)
                        Image(systemName: "xmark")
                            .scaledFont(9, weight: .bold, relativeTo: .caption2)
                            .foregroundStyle(DS.ink)
                    }
                    .frame(width: DS.minHit, height: DS.minHit)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .padding(-(DS.minHit - 18) / 2)
                .accessibilityLabel(L10n.usageScopeClearA11Y())
            } else {
                Text(hero.hasScopeText ? hero.scopeText.rendered() : L10n.usageScopeAllModels(count: Int(hero.totalModelCount)))
                    .scaledFont(12, relativeTo: .caption)
                    .foregroundStyle(DS.ink2)
                    .lineLimit(1)
            }
            Spacer(minLength: 0)
        }
    }

    @ViewBuilder private func compositionColumn(lineHeight: CGFloat, minHeight: CGFloat) -> some View {
        let comp = hero.hasComposition ? hero.composition : PBCoreUsageCompositionView()
        let items: [(String, String, Bool)] = [
            comp.hasUncachedInputText ? (L10n.usageCompUncached(), comp.uncachedInputText.rendered(), false) : nil,
            comp.hasCacheReadText ? (L10n.usageCompCacheRead(), comp.cacheReadText.rendered(), false) : nil,
            comp.hasCacheWriteText ? (L10n.usageCompCacheWrite(), comp.cacheWriteText.rendered(), false) : nil,
            comp.hasOutputText ? (L10n.usageCompOutput(), comp.outputText.rendered(), false) : nil,
            comp.hasReasoningOutputText ? (L10n.usageCompReasoningLabel(), comp.reasoningOutputText.rendered(), true) : nil,
        ].compactMap { $0 }
        let fontSize: CGFloat = isWide ? 12.5 : 12

        VStack(alignment: .leading, spacing: 0) {
            ForEach(Array(items.enumerated()), id: \.offset) { _, it in
                HStack(spacing: 4) {
                    Text(it.0)
                        .scaledFont(fontSize, relativeTo: .caption)
                        .foregroundStyle(DS.ink2)
                        .padding(.leading, it.2 ? 10 : 0)
                        .lineLimit(1)
                    Spacer(minLength: 4)
                    Text(it.1)
                        .scaledFont(fontSize, weight: it.2 ? .regular : .medium, relativeTo: .caption)
                        .monospacedDigit()
                        .foregroundStyle(it.2 ? DS.ink2 : DS.ink)
                        .lineLimit(1)
                }
                .frame(minHeight: lineHeight)
            }
        }
        .padding(.top, 5)
        .frame(minHeight: minHeight, alignment: .topLeading)
    }
}

// MARK: - Minimal Empty State (s7)

private struct UsageEmptyRecordsBlock: View {
    let vm: PBCoreUsageViewModel
    let isWide: Bool

    var body: some View {
        let barH: CGFloat = isWide ? 150 : 108
        let bigSize: CGFloat = isWide ? 52 : 44
        let ticks = vm.hasBarChart ? vm.barChart.ticks : []

        let totalText = vm.hero.totalTokensText.rendered()
        let scopeText = vm.hero.scopeText.rendered()
        let emptyText = vm.emptyTitle.rendered()

        var zeroAttr = AttributedString(totalText)
        zeroAttr.font = .system(size: bigSize, weight: .bold, design: .rounded)
        zeroAttr.foregroundColor = DS.ink3
        var unitAttr = AttributedString(" \(L10n.usageKpiUnitTokens())")
        unitAttr.font = .system(size: 13, weight: .medium)
        unitAttr.foregroundColor = DS.ink2
        zeroAttr.append(unitAttr)

        return VStack(alignment: .leading, spacing: 0) {
            Text(scopeText)
                .scaledFont(12, relativeTo: .caption)
                .foregroundStyle(DS.ink2)
                .frame(minHeight: 18, alignment: .leading)
                .padding(.top, isWide ? 14 : 18)

            Text(zeroAttr)
                .padding(.top, 2)

            Color.clear.frame(height: 20)

            VStack(spacing: 4) {
                ZStack(alignment: .bottom) {
                    Text(emptyText)
                        .scaledFont(13, relativeTo: .footnote)
                        .foregroundStyle(DS.ink2)
                        .frame(maxWidth: .infinity)
                        .frame(height: barH)
                    Rectangle()
                        .fill(DS.faint)
                        .frame(height: 1)
                }
                UsageAxisView(ticks: ticks)
            }
            .padding(.top, 16)
        }
    }
}

// MARK: - 4 Stacked Charts + Shared X-Axis + Hold/Drag Scrub

private struct UsageChartsStack: View {
    let vm: PBCoreUsageViewModel
    let isWide: Bool
    let onScrub: (Int32, Bool) -> Void

    @State private var lastBucket: Int?
    private let haptic = UISelectionFeedbackGenerator()

    var body: some View {
        let barH: CGFloat = isWide ? 150 : 108
        let stripH: CGFloat = isWide ? 34 : 26
        let barChart = vm.hasBarChart ? vm.barChart : PBCoreUsageBarChartView()
        let buckets = barChart.buckets
        let n = buckets.count
        let hero = vm.hasHero ? vm.hero : PBCoreUsageHeroView()
        let scrubbing = hero.scrubbing && n > 0
        let scrubIdx = Int(hero.scrubBucketIndex)
        let hasSelected = hero.hasSelectedModel_p

        let ticks = barChart.ticks

        VStack(alignment: .leading, spacing: 4) {
            ZStack(alignment: .topLeading) {
                VStack(alignment: .leading, spacing: 12) {
                    UsageBarChartCanvas(
                        barChart: barChart,
                        hasSelected: hasSelected,
                        scrubbing: scrubbing,
                        scrubIdx: scrubIdx,
                        height: barH
                    )

                    UsageStripBlock(
                        label: L10n.usageStripCacheHit(),
                        unit: nil,
                        strip: vm.hasCacheHitStrip ? vm.cacheHitStrip : PBCoreUsageMetricStripView(),
                        scrubbing: scrubbing,
                        scrubIdx: scrubIdx,
                        height: stripH
                    )

                    UsageStripBlock(
                        label: L10n.usageStripSpeed(),
                        unit: L10n.usageKpiUnitToks(),
                        strip: vm.hasOutputSpeedStrip ? vm.outputSpeedStrip : PBCoreUsageMetricStripView(),
                        scrubbing: scrubbing,
                        scrubIdx: scrubIdx,
                        height: stripH
                    )

                    UsageStripBlock(
                        label: L10n.usageStripTtft(),
                        unit: nil,
                        strip: vm.hasTtftStrip ? vm.ttftStrip : PBCoreUsageMetricStripView(),
                        scrubbing: scrubbing,
                        scrubIdx: scrubIdx,
                        height: stripH
                    )
                }

                if scrubbing && scrubIdx >= 0 && scrubIdx < n {
                    Canvas { ctx, size in
                        let cx = (CGFloat(scrubIdx) + 0.5) / CGFloat(n) * size.width
                        var path = Path()
                        path.move(to: CGPoint(x: cx, y: 0))
                        path.addLine(to: CGPoint(x: cx, y: size.height))
                        ctx.stroke(path, with: .color(DS.ink2), lineWidth: 1)
                    }
                    .allowsHitTesting(false)
                }
            }
            .overlay {
                ChartHold { share in
                    guard n > 0 else { return }
                    let bucket = max(0, min(n - 1, Int(share * CGFloat(n))))
                    guard bucket != lastBucket else { return }
                    lastBucket = bucket
                    haptic.selectionChanged()
                    onScrub(Int32(bucket), false)
                } onEnd: {
                    lastBucket = nil
                    onScrub(0, true)
                }
            }

            UsageAxisView(ticks: ticks)
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(vm.hasChartsA11YLabel ? vm.chartsA11YLabel.rendered() : "")
    }
}

/// Reads the charts under a finger held still for 0.15 s and then moved: where it is, as a share of the width.
/// A finger that moves sooner scrolls the page. A SwiftUI long press sequenced before a drag cannot say this: it keeps
/// the scroll view under it from moving at all.
private struct ChartHold: UIViewRepresentable {
    let onMove: (CGFloat) -> Void
    let onEnd: () -> Void

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    func makeUIView(context: Context) -> UIView {
        let view = UIView()
        let hold = UILongPressGestureRecognizer(target: context.coordinator, action: #selector(Coordinator.held))
        hold.minimumPressDuration = 0.15
        hold.allowableMovement = 10
        view.addGestureRecognizer(hold)
        return view
    }

    func updateUIView(_ view: UIView, context: Context) { context.coordinator.hold = self }

    @MainActor final class Coordinator: NSObject {
        var hold: ChartHold

        init(_ hold: ChartHold) { self.hold = hold }

        @objc func held(_ press: UILongPressGestureRecognizer) {
            guard let view = press.view, view.bounds.width > 0 else { return }
            switch press.state {
            case .began, .changed: hold.onMove(press.location(in: view).x / view.bounds.width)
            case .ended, .cancelled, .failed: hold.onEnd()
            default: break
            }
        }
    }
}

private struct UsageBarChartCanvas: View {
    let barChart: PBCoreUsageBarChartView
    let hasSelected: Bool
    let scrubbing: Bool
    let scrubIdx: Int
    let height: CGFloat

    var body: some View {
        let buckets = barChart.buckets
        let n = buckets.count
        let topPad: CGFloat = 12
        let midY = topPad + (height - topPad) / 2

        Canvas { ctx, size in
            let w = size.width
            let innerH = max(1, size.height - topPad)

            var gTop = Path()
            gTop.move(to: CGPoint(x: 0, y: topPad))
            gTop.addLine(to: CGPoint(x: w, y: topPad))
            ctx.stroke(gTop, with: .color(DS.hair), lineWidth: 0.5)

            var gMid = Path()
            gMid.move(to: CGPoint(x: 0, y: midY))
            gMid.addLine(to: CGPoint(x: w, y: midY))
            ctx.stroke(gMid, with: .color(DS.hair), lineWidth: 0.5)

            let yMax = Double(barChart.yMax)
            if yMax > 0 && n > 0 {
                let bw = w / CGFloat(n)
                let gap: CGFloat = n > 26 ? 2 : 3
                let barW = max(1, bw - gap)

                for (i, b) in buckets.enumerated() {
                    func bar(_ tokens: UInt64, _ color: Color) {
                        guard tokens > 0 else { return }
                        let h = min(innerH, max(1.5, CGFloat(Double(tokens) / yMax) * innerH))
                        let rect = CGRect(x: CGFloat(i) * bw + gap / 2, y: size.height - h, width: barW, height: h)
                        ctx.fill(Path(roundedRect: rect, cornerRadius: 1.5), with: .color(color))
                    }
                    // One model in front of all of them together.
                    if hasSelected { bar(b.allTokens, DS.soft) }
                    bar(hasSelected ? b.selectedTokens : b.allTokens, scrubbing && scrubIdx == i ? DS.ink : DS.data)
                }

                if barChart.hasYMaxText {
                    drawHaloLabel(ctx, text: barChart.yMaxText.rendered(), x: w, bottomY: topPad - 2)
                }
            }

            var base = Path()
            base.move(to: CGPoint(x: 0, y: size.height - 0.5))
            base.addLine(to: CGPoint(x: w, y: size.height - 0.5))
            ctx.stroke(base, with: .color(DS.faint), lineWidth: 1)
        }
        .frame(height: height)
    }

    private func drawHaloLabel(_ ctx: GraphicsContext, text: String, x: CGFloat, bottomY: CGFloat) {
        let halo = ctx.resolve(Text(text).font(.system(size: 10.5)).monospacedDigit().foregroundStyle(DS.base))
        let ink = ctx.resolve(Text(text).font(.system(size: 10.5)).monospacedDigit().foregroundStyle(DS.ink2))
        let anchor = CGPoint(x: x, y: bottomY)
        for r in [1.3, 2.5] as [CGFloat] {
            for k in 0..<12 {
                let angle = Double(k) * (.pi / 6.0)
                let dx = CGFloat(cos(angle)) * r
                let dy = CGFloat(sin(angle)) * r
                ctx.draw(halo, at: CGPoint(x: anchor.x + dx, y: anchor.y + dy), anchor: .bottomTrailing)
            }
        }
        ctx.draw(ink, at: anchor, anchor: .bottomTrailing)
    }
}

private struct UsageStripBlock: View {
    let label: String
    let unit: String?
    let strip: PBCoreUsageMetricStripView
    let scrubbing: Bool
    let scrubIdx: Int
    let height: CGFloat

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            if !strip.hasRange_p {
                HStack(spacing: 6) {
                    Text(label).scaledFont(12, relativeTo: .caption).foregroundStyle(DS.ink2)
                    Text("–")
                        .scaledFont(13.5, weight: .semibold, relativeTo: .footnote)
                        .foregroundStyle(DS.ink3)
                        .accessibilityLabel(L10n.usageNoSampleA11Y())
                }
                .frame(minHeight: 17)
                Color.clear.frame(height: height)
            } else {
                let curStr = strip.hasCurrentValueText ? strip.currentValueText.rendered() : "–"
                let minStr = strip.hasMinValueText ? strip.minValueText.rendered() : ""
                let maxStr = strip.hasMaxValueText ? strip.maxValueText.rendered() : ""

                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(label).scaledFont(12, relativeTo: .caption).foregroundStyle(DS.ink2)
                    Text(curStr)
                        .scaledFont(13.5, weight: .semibold, relativeTo: .footnote)
                        .monospacedDigit()
                        .foregroundStyle(strip.hasValue_p ? DS.ink : DS.ink3)
                    if strip.hasValue_p, let unit {
                        Text(unit).scaledFont(12, relativeTo: .caption).foregroundStyle(DS.ink2)
                    }
                    Spacer()
                    if strip.showRange {
                        let rangeText = [minStr, maxStr].joined(separator: " – ")
                        Text(rangeText)
                            .scaledFont(11, relativeTo: .caption2)
                            .monospacedDigit()
                            .foregroundStyle(DS.ink2)
                    }
                }
                .frame(minHeight: 17)

                Canvas { ctx, size in
                    let w = size.width
                    let h = size.height
                    let pad: CGFloat = 3
                    let innerH = max(1, h - pad * 2)
                    let span = max(strip.scaleMax - strip.scaleMin, 1e-9)

                    func coord(_ pts: [PBCoreUsageStripPointView], _ i: Int) -> CGPoint? {
                        guard i >= 0, i < pts.count, pts[i].hasValue_p else { return nil }
                        let n = pts.count
                        let x = (CGFloat(i) + 0.5) / CGFloat(n) * w
                        let y = h - pad - CGFloat((pts[i].value - strip.scaleMin) / span) * innerH
                        return CGPoint(x: x, y: y)
                    }

                    func drawSeries(_ pts: [PBCoreUsageStripPointView], color: Color, width: CGFloat, drawDots: Bool) {
                        var path = Path()
                        var pen = false
                        for i in 0..<pts.count {
                            guard let pt = coord(pts, i) else {
                                pen = false
                                continue
                            }
                            let prev = coord(pts, i - 1)
                            let next = coord(pts, i + 1)
                            if prev == nil && next == nil {
                                if drawDots {
                                    ctx.fill(
                                        Path(ellipseIn: CGRect(x: pt.x - 1.8, y: pt.y - 1.8, width: 3.6, height: 3.6)),
                                        with: .color(color)
                                    )
                                }
                                pen = false
                                continue
                            }
                            if !pen { path.move(to: pt) } else { path.addLine(to: pt) }
                            pen = true
                        }
                        if !path.isEmpty {
                            ctx.stroke(
                                path,
                                with: .color(color),
                                style: StrokeStyle(lineWidth: width, lineCap: .round, lineJoin: .round)
                            )
                        }
                    }

                    let hasSel = !strip.selectedPoints.isEmpty
                    let frontPts = hasSel ? strip.selectedPoints : strip.allPoints
                    if hasSel { drawSeries(strip.allPoints, color: DS.faint, width: 1.2, drawDots: false) }
                    drawSeries(frontPts, color: DS.ink2, width: 1.6, drawDots: true)

                    let mark = scrubbing
                        ? coord(frontPts, scrubIdx)
                        : coord(frontPts, Int(strip.lastValidIndex))
                    if let mark {
                        if scrubbing {
                            let ringRect = CGRect(x: mark.x - 3, y: mark.y - 3, width: 6, height: 6)
                            ctx.fill(Path(ellipseIn: ringRect), with: .color(DS.base))
                            ctx.stroke(Path(ellipseIn: ringRect), with: .color(DS.ink), lineWidth: 1.6)
                        } else {
                            let dotRect = CGRect(x: mark.x - 2.2, y: mark.y - 2.2, width: 4.4, height: 4.4)
                            ctx.fill(Path(ellipseIn: dotRect), with: .color(DS.ink2))
                        }
                    }
                }
                .frame(height: height)
            }
        }
    }
}

private struct UsageAxisView: View {
    let ticks: [PBCoreUsageAxisTickView]

    var body: some View {
        GeometryReader { geo in
            let w = geo.size.width
            ZStack(alignment: .topLeading) {
                ForEach(Array(ticks.enumerated()), id: \.offset) { _, tick in
                    let anchorX = CGFloat(tick.pct) / 100 * w
                    let alignment: Alignment = tick.align < 0 ? .topLeading : (tick.align > 0 ? .topTrailing : .top)
                    let posX: CGFloat = tick.align < 0 ? 0 : (tick.align > 0 ? w : anchorX)
                    Text(tick.label.rendered())
                        .scaledFont(10.5, relativeTo: .caption2)
                        .monospacedDigit()
                        .foregroundStyle(DS.ink2)
                        .lineLimit(1)
                        .fixedSize()
                        .position(x: posX, y: 11)
                        .frame(width: 0, alignment: alignment)
                }
            }
        }
        .frame(height: 20)
    }
}

// MARK: - 2-Line Sortable Model Table

struct UsageModelTable: View {
    let vm: PBCoreUsageViewModel
    let isWide: Bool
    let onSelectSort: (PBCoreUsageSortColumn) -> Void
    let onSelectRow: (PBCoreUsageModelRowView) -> Void

    @Environment(\.horizontalSizeClass) private var width

    private var sortBy: PBCoreUsageSortColumn { vm.sortBy }

    /// From the card's edge to a row's selected ground, and from there to its words: 16 together, as in any card.
    private static let cardPad: CGFloat = 6
    private static let rowPad: CGFloat = 10

    var body: some View {
        let margin: CGFloat = isWide ? 0 : 16
        let sortCols: [(PBCoreUsageSortColumn, CGFloat)] = [
            (.tokens, 62),
            (.cacheHit, 42),
            (.speed, 46),
            (.ttft, 44),
        ]
        VStack(alignment: .leading, spacing: 0) {
            VStack(alignment: .leading, spacing: 0) {
                HStack(spacing: 8) {
                    Text(L10n.usageColModel())
                        .scaledFont(11.5, relativeTo: .caption)
                        .foregroundStyle(DS.ink2)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    ForEach(Array(sortCols.enumerated()), id: \.offset) { idx, col in
                        let headerText = idx < vm.sortHeaderTexts.count ? vm.sortHeaderTexts[idx].rendered() : ""
                        sortHeader(headerText, column: col.0, width: col.1)
                    }
                }
                .padding(.horizontal, Self.cardPad + Self.rowPad)
                .padding(.bottom, 4)

                VStack(spacing: 0) {
                    ForEach(Array(vm.rows.enumerated()), id: \.element.seriesKey) { idx, row in
                        let prevSel = idx > 0 && vm.rows[idx - 1].selected
                        if idx > 0 && !row.selected && !prevSel {
                            Rectangle()
                                .fill(DS.hair)
                                .frame(height: 0.5)
                                .padding(.horizontal, Self.rowPad)
                        }
                        modelRow(row)
                    }
                }
                .padding(Self.cardPad)
                .background { PageCardGround() }
            }
            .dynamicTypeSize(...DynamicTypeSize.xxxLarge)

            Group {
                Hint(L10n.usageFooterNote())
                if vm.hasUnsupportedFootnote {
                    let extra = vm.unsupportedFootnote.rendered()
                    if !extra.isEmpty { Hint(extra) }
                }
            }
            .padding(.horizontal, 8)
        }
        .padding(.horizontal, margin)
    }

    @ViewBuilder private func sortHeader(
        _ headerText: String,
        column: PBCoreUsageSortColumn,
        width: CGFloat
    ) -> some View {
        let active = sortBy == column
        Button {
            onSelectSort(column)
        } label: {
            Text(headerText)
                .scaledFont(11.5, weight: active ? .semibold : .regular, relativeTo: .caption)
                .foregroundStyle(active ? DS.ink : DS.ink2)
                .lineLimit(1)
                .frame(minWidth: width, minHeight: DS.minHit, alignment: .trailing)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .padding(.vertical, -(DS.minHit - 24) / 2)
    }

    @ViewBuilder private func modelRow(_ row: PBCoreUsageModelRowView) -> some View {
        let deltaStr = row.hasDeltaText ? row.deltaText.rendered() : ""
        let shape = RoundedRectangle(cornerRadius: DS.Radius.page(width) - Self.cardPad, style: .continuous)

        Button {
            onSelectRow(row)
        } label: {
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    if let glyph = AgentGlyph(row.agent) {
                        AgentMarkShape(glyph: glyph)
                            .fill(DS.ink2)
                            .frame(width: 13, height: 13)
                            .accessibilityLabel(row.agentName)
                    }
                    Text(row.model)
                        .scaledFont(13.5, weight: .medium, relativeTo: .footnote)
                        .foregroundStyle(DS.ink)
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    if !deltaStr.isEmpty {
                        Text(deltaStr)
                            .scaledFont(11.5, relativeTo: .caption)
                            .monospacedDigit()
                            .foregroundStyle(DS.ink2)
                    }
                }
                .frame(minHeight: 18)

                HStack(spacing: 8) {
                    GeometryReader { g in
                        let w = max(2, g.size.width * CGFloat(max(0, min(1, row.shareRatio))))
                        ZStack(alignment: .leading) {
                            Capsule().fill(DS.soft).frame(height: 3)
                            Capsule()
                                .fill(row.selected ? DS.ink : DS.data)
                                .frame(width: w, height: 3)
                        }
                    }
                    .frame(height: 3)
                    .frame(maxWidth: .infinity)

                    Text(row.hasTotalTokensText ? row.totalTokensText.rendered() : "0")
                        .scaledFont(13, weight: .semibold, relativeTo: .footnote)
                        .monospacedDigit()
                        .foregroundStyle(DS.ink)
                        .lineLimit(1)
                        .frame(minWidth: 62, alignment: .trailing)

                    metricCell(row.hasCacheHitText ? row.cacheHitText.rendered() : nil, width: 42)
                    metricCell(row.hasSpeedText ? row.speedText.rendered() : nil, width: 46)
                    metricCell(row.hasTtftText ? row.ttftText.rendered() : nil, width: 44)
                }
                .frame(minHeight: 17)
            }
            .padding(.horizontal, Self.rowPad)
            .padding(.top, 9)
            .padding(.bottom, 10)
            .background(row.selected ? DS.sel : Color.clear, in: shape)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    @ViewBuilder private func metricCell(_ text: String?, width: CGFloat) -> some View {
        Text(text ?? "–")
            .scaledFont(13, relativeTo: .footnote)
            .monospacedDigit()
            .foregroundStyle(text == nil ? DS.ink3 : DS.ink)
            .lineLimit(1)
            .frame(minWidth: width, alignment: .trailing)
            .accessibilityLabel(text ?? L10n.usageNoSampleA11Y())
    }
}
