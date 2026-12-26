// 电脑状态 (ui-spec A3; 界面稿 v2 第 ② 部分): renders Core's `PBMachineStatusViewModel` directly.
import RACore
import RAProto
import SwiftUI

/// What the UI tests look for.
enum StatusID: String {
    case chart = "status-chart"
    case diskCard = "status-disk-card"
    case cpuCard = "status-cpu-card"
    case memoryCard = "status-memory-card"
    case loading = "status-loading"
}

private struct StatusWatchTaskKey: Equatable {
    let id: String
    let foreground: Bool
}

// MARK: Connected wrapper

struct MachineStatusScreen: View {
    let id: String
    @Environment(AppModel.self) private var model
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    /// The words that ask for a clean-up, the list of folders when there is no project yet to ask in, and the folder
    /// chosen there, whose 新任务 opens once that list has gone.
    @State private var cleanupPrompt = ""
    @State private var choosingFolder = false
    @State private var chosenFolder: NewTaskTarget?
    @State private var screenVisible = true

    private var displayedViewModel: PBMachineStatusViewModel {
        let current = context.core.machineStatus
        if current.machineID == id { return current }
        let m = context.core.settings.machines.first { $0.machineID == id }
        let shortID = id.unicodeScalars.count <= 8 ? id : "…" + String(id.unicodeScalars.suffix(8))
        return PBMachineStatusViewModel.with {
            $0.machineID = id
            $0.machineName = (m?.name ?? "").or(shortID).or(L10n.commonUnknownComputer())
            $0.found = m != nil
            $0.pollState = .loading
            $0.screenState = .loading
            $0.mainMetric = .cpu
        }
    }

    var body: some View {
        let vm = displayedViewModel
        MachineStatusScreenContent(
            vm: vm,
            onRetry: { context.dispatch { $0.settings.machineStatusRetry.machineID = id } },
            onSelectMain: { metric in context.dispatch { $0.settings.machineStatusMainMetric = .with { $0.machineID = id; $0.metric = metric } } },
            onScrub: { kind, index, clear in context.dispatch { $0.settings.machineStatusScrub = .with { $0.machineID = id; $0.kind = kind; $0.pointIndex = index; $0.clear = clear } } },
            onStepScrub: { kind, delta in context.dispatch { $0.settings.machineStatusScrub = .with { $0.machineID = id; $0.kind = kind; $0.stepDelta = delta } } },
            onSelectTab: { tab in context.dispatch { $0.settings.machineStatusTab = .with { $0.machineID = id; $0.tab = tab } } },
            onOpenStorage: { nav.open(.machineStorage(id: id)) },
            onCleanup: { context.dispatch { $0.settings.machineStatusCleanup.machineID = id } },
            onOpenSession: { sid in nav.open(.session(id: sid)) },
            onOpenUsage: { agent, model in nav.open(.usage(machine: id, agent: agent, model: model)) },
            visible: model.foreground && screenVisible
        )
        .onAppear { screenVisible = true }
        .onDisappear { screenVisible = false }
        .task(id: id) {
            if HomeLaunch.value("-machineMain") == "memory" {
                await context.coreHost.dispatch(PBCoreEvent.with {
                    $0.settings.machineStatusMainMetric = .with {
                        $0.machineID = id
                        $0.metric = .memory
                    }
                })
            }
            if HomeLaunch.value("-machineList") == "processes" {
                await context.coreHost.dispatch(PBCoreEvent.with {
                    $0.settings.machineStatusTab = .with {
                        $0.machineID = id
                        $0.tab = .processes
                    }
                })
            }
            if let f = HomeLaunch.value("-machineScrub").flatMap(Double.init) {
                await applyLaunchScrub(fraction: f)
            }
        }
        .task(id: StatusWatchTaskKey(id: id, foreground: model.foreground)) {
            guard model.foreground else { return }
            let host = context.coreHost
            let token = await host.acquireMachineStatusWatch(id, mode: .live)
            if Task.isCancelled {
                await host.releaseMachineStatusWatch(token)
                return
            }
            await waitUntilCancelled()
            await host.releaseMachineStatusWatch(token)
        }
        .onChange(of: context.core.pendingCleanup?.id) { _, _ in
            guard let pending = context.core.pendingCleanup, pending.effect.machineID == id else { return }
            context.core.consumeCleanup(pending.id)
            cleanupPrompt = pending.effect.promptText.rendered()
            if pending.effect.needsDirectoryPicker {
                choosingFolder = true
            } else {
                askForCleanup(in: NewTaskTarget(key: pending.effect.projectKey, machine: id))
            }
        }
        .kitSheet(isPresented: $choosingFolder, size: .large, onDismiss: {
            if let chosenFolder { askForCleanup(in: chosenFolder) }
            chosenFolder = nil
        }) {
            SheetHead(L10n.projectsNewChooseDirectory(), action: L10n.commonCancel()) { choosingFolder = false }
            CoreDirPicker(pickerKey: "machine-status-\(id)", machine: id) { machine, path in
                chosenFolder = NewTaskTarget(key: path, machine: machine)
                choosingFolder = false
            }
        }
    }

    /// 新任务 in that project, with the words that ask for the clean-up in its draft.
    private func askForCleanup(in target: NewTaskTarget) {
        Task {
            await context.coreHost.appendDraftText(scope: .newSession(target.key), text: cleanupPrompt, machineID: id)
            nav.openNewTask(target)
        }
    }

    private func applyLaunchScrub(fraction: Double) async {
        #if DEBUG
        for _ in 0..<200 {
            let ms = context.core.machineStatus
            let isMem = ms.mainMetric == .memory
            let chart = isMem ? ms.memory.chart : ms.cpu.chart
            if ms.machineID == id, !chart.points.isEmpty {
                let i = min(max(Int((Double(chart.points.count - 1) * fraction).rounded()), 0), chart.points.count - 1)
                await context.coreHost.dispatch(PBCoreEvent.with {
                    $0.settings.machineStatusScrub = .with {
                        $0.machineID = id
                        $0.kind = isMem ? .memory : .cpu
                        $0.pointIndex = Int32(i)
                        $0.clear = false
                    }
                })
                return
            }
            try? await Task.sleep(for: .milliseconds(20))
        }
        #endif
    }
}

// MARK: Pure presentation view

struct MachineStatusScreenContent: View {
    let vm: PBMachineStatusViewModel
    let onRetry: () -> Void
    let onSelectMain: (PBMachineChartKind) -> Void
    let onScrub: (PBMachineChartKind, Int32, Bool) -> Void
    let onStepScrub: (PBMachineChartKind, Int32) -> Void
    let onSelectTab: (PBMachineUsageTab) -> Void
    let onOpenStorage: () -> Void
    let onCleanup: () -> Void
    let onOpenSession: (String) -> Void
    var onOpenUsage: (PBAgent, String) -> Void = { _, _ in }
    var visible: Bool = true

    @Environment(\.accessibilityReduceMotion) private var reduce
    @Environment(\.dynamicTypeSize) private var typeSize
    @State private var position = 0.0
    @State private var linear = 1.0
    @State private var headingGone = false
    @State private var swapping = false
    @State private var swapGen = 0

    private struct SwapTrigger: Equatable {
        let main: StatusMetric
        let ready: Bool
    }

    private var main: StatusMetric {
        vm.mainMetric == .memory ? .memory : .cpu
    }

    var body: some View {
        let name = vm.machineName.or(vm.machineID)
        ZStack {
            PageWall(kind: .read)
            content(name: name)
        }
        .scrollContentBackground(.hidden)
        .navigationBarTitleDisplayMode(.inline)
        .toolbarBackground(.hidden, for: .navigationBar)
        .navigationTitle(name)
        .toolbar { ToolbarItem(placement: .principal) { BarTitle(title: name, shown: headingGone) } }
        .onAppear {
            position = main == .memory ? 1 : 0
            applyDebugSwapLaunch()
        }
        .onChange(of: SwapTrigger(main: main, ready: vm.screenState == .ready)) { old, new in
            guard old.main != new.main else { return }
            animateSwap(to: new.main, animate: old.ready && new.ready)
        }
    }

    @ViewBuilder private func content(name: String) -> some View {
        switch vm.screenState {
        case .loading, .unspecified:
            ScrollView {
                skeleton(name: name)
                    .padding(.horizontal, 16)
                    .padding(.bottom, 30)
                    .readableColumn()
            }
            .pageScroll()
        case .unavailable:
            VStack(alignment: .leading, spacing: 0) {
                header(name: name, badge: vm.statusBadge.rendered(), dot: vm.statusDot)
                Spacer()
                VStack(spacing: 2) {
                    Text(vm.unavailableTitle.rendered())
                        .font(.body)
                        .foregroundStyle(DS.ink2)
                        .multilineTextAlignment(.center)
                    if vm.showRetry {
                        LinkButton(L10n.commonRetry(), action: onRetry).font(.body)
                    }
                }
                .frame(maxWidth: .infinity)
                Spacer()
            }
            .padding(.horizontal, 16)
            .readableColumn()
        default:
            ScrollView {
                page(vm, name: name)
                    .padding(.horizontal, 16)
                    .padding(.bottom, 30)
                    .readableColumn()
            }
            .frame(maxWidth: .infinity)
            .startAtEndForScreenshots()
            .pageScroll()
        }
    }

    private func header(name: String, badge: String, dot: PBMachineStatusDot) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(name)
                .font(.largeTitle.bold())
                .foregroundStyle(DS.ink)
                .lineLimit(2)
                .fixedSize(horizontal: false, vertical: true)
                .accessibilityAddTraits(.isHeader)
            if !badge.isEmpty {
                LiveLine(dot: dot, text: badge)
            }
        }
        .padding(.horizontal, DS.Space.page - DS.Space.card).padding(.top, 6)
        .frame(maxWidth: .infinity, alignment: .leading)
        .pageHeading(gone: $headingGone)
    }

    private func skeleton(name: String) -> some View {
        let other: StatusMetric = main == .cpu ? .memory : .cpu
        return VStack(alignment: .leading, spacing: 0) {
            header(name: name, badge: L10n.machineStatusLoading(), dot: .grayStatic)
            VStack(alignment: .leading, spacing: 0) {
                Kick(symbol: main == .cpu ? .cpu : .memory, label: main == .cpu ? L10n.machineStatusCpu() : L10n.machineStatusMemory(), color: DS.ink2)
                Text("—").figure(52, style: .largeTitle, limit: 1.6).foregroundStyle(DS.ink3).padding(.top, 4)
                axis.padding(.top, 8 + 104)
            }
            .padding(.top, 16).padding(.horizontal, 18).frame(maxWidth: .infinity, alignment: .leading)
            .statusCard().padding(.top, 18)
            HStack(alignment: .top, spacing: 12) {
                tileSkeleton(symbol: other == .memory ? .memory : .cpu, label: other == .memory ? L10n.machineStatusMemory() : L10n.machineStatusCpu())
                tileSkeleton(symbol: .disk, label: L10n.machineStatusDisk())
            }
            .padding(.top, 12)
        }
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier(StatusID.loading.rawValue)
    }

    private func tileSkeleton(symbol: StatusSymbol, label: String) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            Kick(symbol: symbol, label: label, color: DS.ink2)
            Text("—").figure(34, style: .title, limit: 1.6).foregroundStyle(DS.ink3).padding(.top, 6)
            Spacer(minLength: 0)
        }
        .padding(.init(top: 14, leading: 16, bottom: 15, trailing: 16))
        .frame(maxWidth: .infinity, minHeight: 168, alignment: .topLeading)
        .statusCard()
    }

    private var axis: some View {
        HStack {
            Text(L10n.machineStatusAxis2Min())
            Spacer(minLength: 4)
            Text(L10n.machineStatusAxis1Min())
            Spacer(minLength: 4)
            Text(L10n.machineStatusAxisNow())
        }
        .font(.caption2).foregroundStyle(DS.ink3).lineLimit(1).minimumScaleFactor(0.8)
        .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
        .padding(.top, 6).padding(.bottom, 13)
    }

    private func page(_ vm: PBMachineStatusViewModel, name: String) -> some View {
        let footParts = [vm.uptimeText.rendered(), vm.batteryText.rendered()].filter { !$0.isEmpty }
        return VStack(alignment: .leading, spacing: 0) {
            header(name: name, badge: vm.statusBadge.rendered(), dot: vm.statusDot)
            swapGrid(vm).padding(.top, 18)
            if vm.disk.showActions {
                diskActions(vm.disk).padding(.top, 12)
            }
            usageHeader(vm.topUsage).padding(.top, 26)
            usageList(vm.topUsage, dim: vm.dim)
            if vm.hasModelUsage && (vm.modelUsage.supported || vm.modelUsage.hasUnsupportedFootnote) {
                modelUsageSection(vm.modelUsage, dim: vm.dim).padding(.top, 26)
            }
            if !footParts.isEmpty {
                Text(footParts.joined(separator: " · "))
                    .font(.footnote)
                    .foregroundStyle(DS.ink3)
                    .multilineTextAlignment(.center)
                    .frame(maxWidth: .infinity)
                    .padding(.top, 22)
            }
        }
    }

    private func swapGrid(_ vm: PBMachineStatusViewModel) -> some View {
        let moving = vm.pollState == .live && visible && !vm.dim && !reduce && !HomeLaunch.flag("-machineFrozen")
        return SwapLayout(t: position, stacked: typeSize.isAccessibilitySize) {
            ForEach([StatusMetric.cpu, .memory], id: \.self) { m in
                PageCardGround().layoutValue(key: SwapRoleKey.self, value: .bg(m))
                tileContent(m, hero: true, vm: vm, moving: moving)
                    .modifier(SwapFade(t: linear, isNew: main == m))
                    .allowsHitTesting(main == m)
                    .accessibilityHidden(main != m)
                    .layoutValue(key: SwapRoleKey.self, value: .hero(m))
                tileContent(m, hero: false, vm: vm, moving: moving)
                    .modifier(SwapFade(t: linear, isNew: main != m))
                    .allowsHitTesting(main != m)
                    .accessibilityHidden(main == m)
                    .layoutValue(key: SwapRoleKey.self, value: .small(m))
            }
            DiskTile(disk: vm.disk, dim: vm.dim, onTap: onOpenStorage)
                .layoutValue(key: SwapRoleKey.self, value: .disk)
        }
    }

    @ViewBuilder private func tileContent(_ m: StatusMetric, hero: Bool, vm: PBMachineStatusViewModel, moving: Bool) -> some View {
        if hero {
            let chartKind: PBMachineChartKind = m == .cpu ? .cpu : .memory
            HeroContent(
                machineID: vm.machineID,
                metric: m,
                cpu: vm.cpu,
                mem: vm.memory,
                dim: vm.dim,
                chartOn: m == main || swapping,
                moving: moving,
                onScrub: { idx, clear in onScrub(chartKind, idx, clear) },
                onStep: { delta in onStepScrub(chartKind, Int32(delta)) }
            )
        } else {
            SmallTile(metric: m, cpu: vm.cpu, mem: vm.memory, dim: vm.dim) {
                onSelectMain(m == .cpu ? .cpu : .memory)
            }
        }
    }

    private func animateSwap(to next: StatusMetric, animate: Bool) {
        let target = next == .cpu ? 0.0 : 1.0
        swapGen &+= 1
        let gen = swapGen
        if reduce || !animate {
            swapping = false
            position = target
            return
        }
        swapping = true
        var instant = Transaction()
        instant.disablesAnimations = true
        withTransaction(instant) { linear = 0 }
        withAnimation(.timingCurve(0.2, 0.8, 0.2, 1, duration: machineStatusSwapMs / 1000)) { position = target }
        DispatchQueue.main.async {
            guard swapGen == gen else { return }
            withAnimation(.linear(duration: machineStatusSwapMs / 1000)) { linear = 1 }
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + machineStatusSwapMs / 1000 + 0.05) {
            if swapGen == gen {
                swapping = false
            }
        }
    }

    private func diskActions(_ disk: PBMachineDiskSection) -> some View {
        VStack(spacing: 0) {
            Button(action: onCleanup) {
                HStack {
                    Text(disk.cleanupActionLabel.rendered())
                        .font(.body)
                        .foregroundStyle(DS.link)
                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 16).padding(.vertical, 11).frame(minHeight: 48)
                .contentShape(Rectangle())
            }
            .buttonStyle(RowPressStyle())
            RowSeparator().padding(.horizontal, 16)
            Button(action: onOpenStorage) {
                HStack(spacing: 8) {
                    Text(disk.agentUsageLabel.rendered())
                        .font(.body)
                        .foregroundStyle(DS.ink)
                    Spacer(minLength: 8)
                    let val = disk.agentUsageValue.rendered()
                    if !val.isEmpty {
                        Text(val).figure(17, .regular, style: .body, limit: 1.6).foregroundStyle(DS.ink2)
                    }
                    Arrow(DS.ink3)
                }
                .padding(.horizontal, 16).padding(.vertical, 11).frame(minHeight: 48)
                .contentShape(Rectangle())
            }
            .buttonStyle(RowPressStyle())
        }
        .statusCard()
    }

    private func usageHeader(_ top: PBMachineTopUsageSection) -> some View {
        let isProcesses = top.selectedTab == .processes
        let title = Text(L10n.machineStatusTopUsage())
            .font(.title3.bold())
            .foregroundStyle(DS.ink)
            .accessibilityAddTraits(.isHeader)
        let toggle = Button {
            onSelectTab(isProcesses ? .sessions : .processes)
        } label: {
            Text(isProcesses ? L10n.machineStatusShowSessions() : L10n.machineStatusShowProcesses())
                .font(.subheadline)
                .foregroundStyle(DS.link)
                .multilineTextAlignment(.leading)
                .frame(minHeight: DS.minHit)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)

        return ViewThatFits(in: .horizontal) {
            HStack(alignment: .firstTextBaseline) {
                title
                Spacer(minLength: 8)
                toggle
            }
            VStack(alignment: .leading, spacing: 0) {
                title.fixedSize(horizontal: false, vertical: true)
                toggle
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.horizontal, DS.Space.page - DS.Space.card).padding(.bottom, -2)
    }

    private func usageList(_ top: PBMachineTopUsageSection, dim: Bool) -> some View {
        let rows = top.rows
        return VStack(spacing: 0) {
            if rows.isEmpty {
                Text(top.emptyText.rendered())
                    .font(.footnote)
                    .foregroundStyle(DS.ink2)
                    .multilineTextAlignment(.center)
                    .frame(maxWidth: .infinity)
                    .padding(16)
            }
            ForEach(Array(rows.enumerated()), id: \.element.id) { i, row in
                UsageRowView(
                    row: row,
                    primary: row.valueText.rendered(),
                    bar: row.barFraction,
                    top: i == 0,
                    last: i == rows.count - 1,
                    dim: dim
                ) {
                    if !row.sessionID.isEmpty { onOpenSession(row.sessionID) }
                }
            }
        }
        .padding(.vertical, 2)
        .frame(maxWidth: .infinity)
        .animation(reduce ? nil : .timingCurve(0.2, 0.8, 0.2, 1, duration: 0.3), value: rows.map(\.id))
        .statusCard()
    }

    private func modelUsageSection(_ preview: PBMachineModelUsagePreview, dim: Bool) -> some View {
        let windowText = preview.hasWindowLabel ? preview.windowLabel.rendered() : ""
        return VStack(alignment: .leading, spacing: 0) {
            HStack(alignment: .firstTextBaseline) {
                Text(L10n.usageTitle())
                    .font(.title3.bold())
                    .foregroundStyle(DS.ink)
                    .accessibilityAddTraits(.isHeader)
                Spacer(minLength: 8)
                if preview.supported {
                    Button {
                        onOpenUsage(.unspecified, "")
                    } label: {
                        HStack(spacing: 4) {
                            if !windowText.isEmpty {
                                Text(windowText)
                                    .font(.subheadline)
                                    .foregroundStyle(DS.ink2)
                            }
                            Arrow(DS.ink3)
                        }
                        .frame(minHeight: DS.minHit)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                } else if !windowText.isEmpty {
                    Text(windowText)
                        .font(.subheadline)
                        .foregroundStyle(DS.ink2)
                }
            }
            .padding(.horizontal, DS.Space.page - DS.Space.card)
            .padding(.bottom, 6)

            VStack(spacing: 0) {
                if preview.loading && preview.rows.isEmpty {
                    LoadingRow(inset: 16)
                } else if !preview.rows.isEmpty {
                    ForEach(Array(preview.rows.enumerated()), id: \.offset) { idx, row in
                        let title = row.hasTitleText ? row.titleText.rendered() : row.model
                        let tokens = row.hasTotalTokensText ? row.totalTokensText.rendered() : ""
                        let meta = row.hasMetaText ? row.metaText.rendered() : ""
                        Button {
                            onOpenUsage(row.agent, row.model)
                        } label: {
                            HStack(alignment: .center, spacing: 10) {
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(title)
                                        .font(.callout.weight(.medium))
                                        .foregroundStyle(dim ? DS.ink3 : DS.ink)
                                        .lineLimit(1)
                                        .truncationMode(.middle)
                                    if !meta.isEmpty {
                                        Text(meta)
                                            .font(.footnote)
                                            .foregroundStyle(dim ? DS.ink3 : DS.ink2)
                                            .lineLimit(1)
                                    }
                                }
                                .frame(maxWidth: .infinity, alignment: .leading)
                                if !tokens.isEmpty {
                                    Text(tokens)
                                        .font(.callout.weight(.semibold))
                                        .monospacedDigit()
                                        .foregroundStyle(dim ? DS.ink3 : DS.ink)
                                        .lineLimit(1)
                                }
                                Arrow(DS.ink3)
                            }
                            .padding(.horizontal, 16)
                            .padding(.vertical, 11)
                            .contentShape(Rectangle())
                            .overlay(alignment: .bottom) {
                                if idx < preview.rows.count - 1 {
                                    RowSeparator().padding(.horizontal, 16)
                                }
                            }
                        }
                        .buttonStyle(RowPressStyle())
                    }
                } else if preview.hasEmptyText {
                    Text(preview.emptyText.rendered())
                        .font(.footnote)
                        .foregroundStyle(DS.ink2)
                        .multilineTextAlignment(.center)
                        .frame(maxWidth: .infinity)
                        .padding(16)
                }
            }
            .padding(.vertical, 2)
            .frame(maxWidth: .infinity)
            .statusCard()

            if preview.hasUnsupportedFootnote {
                let footnote = preview.unsupportedFootnote.rendered()
                if !footnote.isEmpty {
                    Text(footnote)
                        .font(.footnote)
                        .foregroundStyle(DS.ink2)
                        .padding(.horizontal, DS.Space.page - DS.Space.card)
                        .padding(.top, 8)
                }
            }
        }
    }

    private func applyDebugSwapLaunch() {
        #if DEBUG
        if let ms = HomeLaunch.value("-machineSwap").flatMap(Double.init) {
            swapping = true
            let t = min(max(ms / machineStatusSwapMs, 0), 1)
            linear = t
            position = UnitCurve.bezier(
                startControlPoint: UnitPoint(x: 0.2, y: 0.8),
                endControlPoint: UnitPoint(x: 0.2, y: 1)
            ).value(at: t)
        }
        #endif
    }
}
