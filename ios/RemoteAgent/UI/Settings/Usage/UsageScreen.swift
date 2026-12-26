import RACore
import RAProto
import SwiftUI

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
            if let bounds = UsageCustomRangeSheet.dateBounds(minDayMs: vm.minDayMs, maxDayMs: vm.maxDayMs) {
                UsageCustomRangeSheet(
                    bounds: bounds,
                    startDate: $draftStartDate,
                    endDate: $draftEndDate,
                    onDone: { startMs, endMs in
                        customSheetOpen = false
                        onSelectCustomDates(startMs, endMs)
                    }
                )
            }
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

    @discardableResult
    private func syncDraftCustomDates() -> Bool {
        guard let bounds = UsageCustomRangeSheet.dateBounds(minDayMs: vm.minDayMs, maxDayMs: vm.maxDayMs) else {
            return false
        }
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
