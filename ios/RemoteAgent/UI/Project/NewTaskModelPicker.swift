// A model panel in the composer's hierarchy rendered directly from `PBCoreNewSessionModelPanelView`.
import RACore
import RAProto
import SwiftUI
import UIKit

struct NewTaskPanelAnchors: PreferenceKey {
    static let defaultValue: [String: Anchor<CGRect>] = [:]
    static func reduce(value: inout [String: Anchor<CGRect>], nextValue: () -> [String: Anchor<CGRect>]) {
        value.merge(nextValue(), uniquingKeysWith: { _, new in new })
    }
}

enum OrchestratorRole: Equatable {
    case planner, executor
}

struct ModelSelectionPatch: Equatable {
    var model: String? = nil
    var effort: String? = nil
    var standardContext: Bool? = nil
    var orchestratorPlannerModel: String? = nil
    var orchestratorPlannerEffort: String? = nil
    var orchestratorExecutorModel: String? = nil
    var orchestratorExecutorEffort: String? = nil
}

/// What an Orchestrator's role runs with, its model by the name the lists give it or, where two roles share a line, by the `short` one.
func orchestratorRoleValue(_ orch: PBCoreOrchestratorPanelView, _ role: OrchestratorRole, short: Bool = false) -> String {
    let (name, shortName, effort) =
        role == .planner ? (orch.plannerDisplayName, orch.plannerShortName, orch.plannerEffort) : (orch.executorDisplayName, orch.executorShortName, orch.executorEffort)
    return [short ? shortName : name, effort].filter { !$0.isEmpty }.joined(separator: " · ")
}

private var orchestratorTrackFill: Color { DS.soft }
private var orchestratorTileFill: Color { DS.segOn }
private var orchestratorTileRim: Color { DS.hair }

/// Orchestrator role controls rendered in model pickers (DUAL_ROLE / LEGACY_PRESETS / FIXED).
struct OrchestratorControlsView: View {
    let orch: PBCoreOrchestratorPanelView
    let enabled: Bool
    let onOpenRole: (OrchestratorRole) -> Void
    let onSelectPreset: (String) -> Void

    var body: some View {
        switch orch.mode {
        case .dualRole:
            VStack(alignment: .leading, spacing: 0) {
                VStack(spacing: 0) {
                    pairRow(
                        label: L10n.modelsOrchestratorPlanner(),
                        value: orchestratorRoleValue(orch, .planner),
                        id: "orch-pair-planner"
                    ) { onOpenRole(.planner) }
                    RowSeparator().padding(.horizontal, 12)
                    pairRow(
                        label: L10n.modelsOrchestratorExecutor(),
                        value: orchestratorRoleValue(orch, .executor),
                        id: "orch-pair-executor"
                    ) { onOpenRole(.executor) }
                }
                .background(DS.soft, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                .accessibilityIdentifier("orch-pair-card")
                let note = orch.sameModelNote.rendered()
                if !note.isEmpty { Hint(note) }
            }

        case .legacyPresets:
            if !orch.presets.isEmpty {
                NewTaskPanelLabel(L10n.modelsOrchestratorPlannerModel())
                LevelSegments(
                    items: orch.presets.map { $0.shortName.isEmpty ? $0.slug : $0.shortName },
                    selected: orch.presets.firstIndex { $0.slug == orch.selectedPresetSlug }, enabled: enabled
                ) { onSelectPreset(orch.presets[$0].slug) }
            }

        case .fixed:
            if orch.hasFixedNote {
                let note = orch.fixedNote.rendered()
                if !note.isEmpty {
                    Text(note)
                        .font(.footnote)
                        .ink(DS.ink2)
                        .fixedSize(horizontal: false, vertical: true)
                        .padding(.vertical, 4)
                }
            }

        case .unspecified, .UNRECOGNIZED:
            EmptyView()
        }
    }

    private func pairRow(label: String, value: String, id: String, action: @escaping () -> Void) -> some View {
        Button {
            Haptics.selection()
            action()
        } label: {
            HStack(spacing: 8) {
                Text(label)
                    .font(.subheadline)
                    .ink(DS.ink)
                Spacer(minLength: 8)
                Text(value)
                    .font(.subheadline)
                    .ink(DS.ink2)
                    .lineLimit(1)
                    .truncationMode(.tail)
                Arrow(DS.ink3)
            }
            .padding(.horizontal, 12)
            .frame(minHeight: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(!enabled)
        .accessibilityIdentifier(id)
    }
}

/// Dual-role editor subpage: 2-column recessed switcher + role description + model list + effort bar.
struct OrchestratorRoleEditorView: View {
    let orch: PBCoreOrchestratorPanelView
    let role: OrchestratorRole
    let onRoleChange: (OrchestratorRole) -> Void
    let enabled: Bool
    let onSelect: (ModelSelectionPatch) -> Void

    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.onSheetSurface) private var onSheet

    var body: some View {
        let isPlanner = role == .planner
        let options = isPlanner ? orch.plannerModels : orch.executorModels
        let efforts = isPlanner ? orch.plannerEffortChoices : orch.executorEffortChoices
        let selectedEffort = isPlanner ? orch.plannerEffort : orch.executorEffort

        let note = orch.sameModelNote.rendered()

        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 3) {
                roleTile(
                    title: L10n.modelsOrchestratorPlanner(),
                    value: orchestratorRoleValue(orch, .planner, short: true),
                    active: isPlanner,
                    id: "orch-role-planner"
                ) { onRoleChange(.planner) }
                roleTile(
                    title: L10n.modelsOrchestratorExecutor(),
                    value: orchestratorRoleValue(orch, .executor, short: true),
                    active: !isPlanner,
                    id: "orch-role-executor"
                ) { onRoleChange(.executor) }
            }
            .padding(3)
            .background(orchestratorTrackFill, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            .accessibilityElement(children: .contain)
            .accessibilityLabel(L10n.modelsOrchestratorRolesLabel())
            Hint(isPlanner ? L10n.modelsOrchestratorPlannerDesc() : L10n.modelsOrchestratorExecutorDesc())
            if !efforts.isEmpty {
                Group { if onSheet { FieldLabel(L10n.modelsEffort()) } else { NewTaskPanelLabel(L10n.modelsEffort()).padding(.top, 12) } }
                LevelSegments(items: efforts, selected: efforts.firstIndex(of: selectedEffort), enabled: enabled) { i in
                    onSelect(isPlanner ? ModelSelectionPatch(orchestratorPlannerEffort: efforts[i]) : ModelSelectionPatch(orchestratorExecutorEffort: efforts[i]))
                }
            }
            if onSheet {
                FieldLabel(L10n.modelsTitle())
                SheetGroup {
                    ForEach(Array(options.enumerated()), id: \.element.slug) { i, opt in
                        ListItem(opt.displayName.isEmpty ? opt.slug : opt.displayName, checked: opt.checked, enabled: enabled, last: i == options.count - 1) { pick(opt.slug) }
                    }
                }
            } else {
                VStack(spacing: 0) {
                    ForEach(options, id: \.slug) { opt in
                        Button { pick(opt.slug) } label: {
                            HStack(spacing: 8) {
                                Text(opt.displayName.isEmpty ? opt.slug : opt.displayName)
                                    .font(.subheadline)
                                    .ink(DS.ink)
                                    .lineLimit(1)
                                Spacer(minLength: 8)
                                if opt.checked {
                                    Image(systemName: "checkmark").foregroundStyle(DS.link)
                                }
                            }
                            .frame(height: 44)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .disabled(!enabled)
                        .accessibilityAddTraits(opt.checked ? .isSelected : [])
                    }
                }
                .padding(.top, 8)
            }
            if !note.isEmpty { Hint(note) }
        }
        .accessibilityIdentifier("orch-role-editor")
    }

    private func pick(_ slug: String) {
        Haptics.selection()
        onSelect(role == .planner ? ModelSelectionPatch(orchestratorPlannerModel: slug) : ModelSelectionPatch(orchestratorExecutorModel: slug))
    }

    private func roleTile(
        title: String,
        value: String,
        active: Bool,
        id: String,
        action: @escaping () -> Void
    ) -> some View {
        Button {
            Haptics.selection()
            action()
        } label: {
            VStack(alignment: .leading, spacing: 2) {
                Text(title)
                    .font(.footnote.weight(.semibold))
                    .foregroundStyle(active ? DS.ink : DS.ink2)
                    .lineLimit(1)
                Text(value)
                    .font(.caption)
                    .foregroundStyle(active ? DS.ink : DS.ink2)
                    .lineLimit(1)
                    .truncationMode(.tail)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 7)
            .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
            .background {
                if active {
                    RoundedRectangle(cornerRadius: 9, style: .continuous)
                        .fill(orchestratorTileFill)
                        .overlay {
                            RoundedRectangle(cornerRadius: 9, style: .continuous)
                                .strokeBorder(orchestratorTileRim, lineWidth: 0.5)
                        }
                        .shadow(
                            color: DS.thumbShadow(dark: colorScheme == .dark),
                            radius: 2,
                            y: 1
                        )
                }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(active ? .isSelected : [])
        .accessibilityIdentifier(id)
    }
}

/// Core-rendered composer model panel (`PBCoreNewSessionModelPanelView`).
struct NewTaskModelPanel: View {
    let vm: PBCoreNewSessionViewModel
    let blocked: String?
    let onRetryModels: () -> Void
    let onSelectModel: (_ slug: String?, _ effort: String?, _ standardContext: Bool?) -> Void
    var onSelectOrchestrator: (ModelSelectionPatch) -> Void = { _ in }
    /// It has too little height to show two models under their controls.
    var onCramped: () -> Void = {}
    let onClose: () -> Void

    private enum PanelPage: Hashable {
        case main, all, orch
    }

    @State private var page: PanelPage = .main
    @State private var orchRole: OrchestratorRole = .planner
    @State private var controlsHeight: CGFloat = 0
    @State private var bodyHeight: CGFloat = 0
    @AccessibilityFocusState private var announced: Bool
    @Environment(\.horizontalSizeClass) private var sizeClass

    var body: some View {
        let panel = vm.modelPanel
        let errorText = panel.modelsError.rendered()
        let controlsDisabled = !panel.panelEnabled || blocked != nil
        let showOrchPage = page == .orch && panel.hasOrchestrator && panel.orchestrator.mode == .dualRole
        let showAllPage = page == .all
        // The lists run to the panel's edges, so that the scroll bar is clear of the ticks.
        let inset: CGFloat = sizeClass == .regular ? 12 : 14
        NewTaskPanelLayout {
            VStack(alignment: .leading, spacing: 0) {
                HStack {
                    if showAllPage {
                        Button { page = .main } label: {
                            Label(L10n.modelsAll(), systemImage: "chevron.left").font(.headline)
                        }
                        .buttonStyle(.plain).tint(DS.link)
                        .accessibilityIdentifier("new-model-back")
                    } else if showOrchPage {
                        Button { page = .main } label: {
                            Label("Orchestrator", systemImage: "chevron.left").font(.headline)
                        }
                        .buttonStyle(.plain).tint(DS.link)
                        .accessibilityIdentifier("new-model-back")
                    } else {
                        Text(L10n.modelsTitle()).font(.headline).ink(DS.ink)
                    }
                    Spacer()
                    Button(L10n.commonDone(), action: onClose).tint(DS.link)
                        .frame(minWidth: 44, minHeight: 44)
                }
                .frame(minHeight: 44)
                .accessibilityFocused($announced)
                if let blocked { Banner(blocked).padding(.bottom, 8) }
                if !errorText.isEmpty {
                    Banner(errorText, tone: .error, action: L10n.commonRetry(), onAction: onRetryModels)
                        .padding(.bottom, panel.panelState == .ready ? 8 : 0)
                }
            }
            .padding(.horizontal, inset)
            if panel.panelState == .loading {
                LoadingRow(panel.loadingText.rendered(), inset: 0)
                    .frame(height: 120, alignment: .top)
                    .padding(.horizontal, inset)
            } else if panel.panelState != .error {
                if showOrchPage {
                    ScrollView {
                        OrchestratorRoleEditorView(
                            orch: panel.orchestrator,
                            role: orchRole,
                            onRoleChange: { orchRole = $0 },
                            enabled: !controlsDisabled,
                            onSelect: onSelectOrchestrator
                        )
                        .padding(.horizontal, inset).padding(.bottom, 4)
                    }
                    .id(PanelPage.orch)
                    .scrollEdgeFades()
                    .scrollIndicatorsFlash(onAppear: true)
                    .scrollBounceBehavior(.basedOnSize)
                    .scrollDismissesKeyboard(.never)
                    .frame(idealHeight: 330)
                    .accessibilityIdentifier("new-model-orch")
                } else {
                    let shown = showAllPage ? panel.models : panel.models.filter { !$0.hiddenWhenFolded }
                    let more = !showAllPage && shown.count < panel.models.count
                    let ideal = CGFloat(shown.count + 1 + (more ? 1 : 0)) * 44 + (showAllPage ? 0 : controlsHeight)
                    let roomy = showAllPage || shouldPinModelControls(bodyHeight: bodyHeight, controlsHeight: controlsHeight)
                    ScrollViewReader { list in
                        ScrollView {
                            VStack(spacing: 0) {
                                if !showAllPage {
                                    controls(panel, enabled: !controlsDisabled)
                                        .frame(maxWidth: .infinity, alignment: .leading)
                                        .disabled(controlsDisabled)
                                        .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { controlsHeight = $0 }
                                        .background(DS.pop)
                                        .visualEffect { effect, geometry in
                                            let pinned = shouldPinModelControls(
                                                bodyHeight: geometry.bounds(of: .scrollView)?.height ?? 0,
                                                controlsHeight: geometry.size.height
                                            )
                                            return effect.offset(y: pinned ? max(0, -geometry.frame(in: .scrollView).minY) : 0)
                                        }
                                        .zIndex(1)
                                }
                                modelRows(panel, shown: shown, more: more)
                                    .disabled(controlsDisabled)
                            }
                            .padding(.horizontal, inset)
                        }
                        .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { bodyHeight = $0 }
                        .onChange(of: !roomy && bodyHeight > 0 && bodyHeight < ideal) { _, cramped in if cramped { onCramped() } }
                        .task(id: roomy) {
                            // Two or three rows show over the keyboard: it opens on the chosen one, clear of the fade.
                            if roomy, let chosen = shown.first(where: \.checked) { list.scrollTo(chosen.slug, anchor: UnitPoint(x: 0.5, y: 0.88)) }
                        }
                    }
                    .id(showAllPage ? PanelPage.all : PanelPage.main)
                    .scrollEdgeFades(top: showAllPage)
                    .scrollIndicatorsFlash(onAppear: true)
                    .scrollBounceBehavior(.basedOnSize)
                    .scrollDismissesKeyboard(.never)
                    .frame(idealHeight: ideal)
                    .accessibilityIdentifier("new-model-list")
                }
            }
        }
        .padding(.vertical, inset)
        .environment(\.onWhiteSurface, true)
        .clipShape(RoundedRectangle(cornerRadius: DS.Radius.page(sizeClass), style: .continuous))
        .background {
            RoundedRectangle(cornerRadius: DS.Radius.page(sizeClass), style: .continuous)
                .fill(DS.pop)
        }
        .floatShadow(in: RoundedRectangle(cornerRadius: DS.Radius.page(sizeClass), style: .continuous))
        .specularRim(RoundedRectangle(cornerRadius: DS.Radius.page(sizeClass), style: .continuous))
        .accessibilityElement(children: .contain)
        .accessibilityLabel(L10n.modelsIosPicker())
        .accessibilityIdentifier("new-model-popover")
        .accessibilityAction(.escape, onClose)
        .onAppear { announced = true }
        .onChange(of: panel.hasOrchestrator) { _, has in
            if !has && page == .orch { page = .main }
        }
    }

    private func modelRows(_ panel: PBCoreNewSessionModelPanelView, shown: [PBCoreModelOptionView], more: Bool) -> some View {
        VStack(spacing: 0) {
            row(panel.defaultModelLabel.rendered(), checked: panel.defaultModelChecked) {
                Haptics.selection()
                onSelectModel("", nil, nil)
                page = .main
            }
            ForEach(shown, id: \.slug) { m in
                row(m.displayName.isEmpty ? m.slug : m.displayName, checked: m.checked, trailingHint: m.trailingHint) {
                    Haptics.selection()
                    onSelectModel(m.slug, nil, nil)
                    page = .main
                }
                .id(m.slug)
            }
            if more {
                Button { page = .all } label: {
                    HStack {
                        Text(L10n.modelsAll()).ink(DS.link)
                        Spacer()
                        Arrow(DS.ink3)
                    }.frame(height: 44).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("new-model-show-all")
            }
        }
        .font(.subheadline)
    }

    @ViewBuilder private func controls(_ panel: PBCoreNewSessionModelPanelView, enabled: Bool) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            if panel.hasOrchestrator {
                OrchestratorControlsView(
                    orch: panel.orchestrator,
                    enabled: enabled,
                    onOpenRole: { role in
                        orchRole = role
                        page = .orch
                    },
                    onSelectPreset: { slug in
                        onSelectModel(slug, nil, nil)
                    }
                )
            } else if panel.hasEffortNote {
                Text(panel.effortNote.rendered()).font(.footnote).ink(DS.ink2).padding(.vertical, 4)
            } else if !panel.effortChoices.isEmpty {
                let efforts = panel.effortChoices
                NewTaskPanelLabel(panel.effortTitle.rendered())
                LevelSegments(items: efforts, selected: efforts.firstIndex(of: panel.selectedEffort), enabled: enabled) { onSelectModel(nil, efforts[$0], nil) }
            }
            if panel.supportsContextWindow {
                let contextText = panel.contextNote.rendered()
                if panel.contextFixed {
                    if !contextText.isEmpty {
                        Text(contextText).font(.footnote).ink(DS.ink2).padding(.vertical, 4)
                    }
                } else {
                    NewTaskPanelLabel(L10n.modelsContextWindow()).padding(.top, 12)
                    LevelSegments(items: [L10n.modelsExtendedWindow(), L10n.modelsStandardWindow()], selected: panel.standardContext ? 1 : 0, enabled: enabled) {
                        onSelectModel(nil, nil, $0 == 1)
                    }
                }
            }
        }
        .padding(.bottom, 8)
        .accessibilityIdentifier("new-model-controls")
    }

    private func row(_ title: String, checked: Bool, trailingHint: String = "", action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack(spacing: 8) {
                Text(title).lineLimit(1).ink(DS.ink)
                Spacer(minLength: 8)
                if checked {
                    Image(systemName: "checkmark").foregroundStyle(DS.link)
                } else if !trailingHint.isEmpty {
                    Text(trailingHint)
                        .font(.footnote)
                        .ink(DS.ink2)
                        .lineLimit(1)
                        .truncationMode(.tail)
                }
            }.frame(height: 44).contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(checked ? .isSelected : [])
    }
}

/// What a choice in the panel is of: as `FieldLabel` in a sheet.
private struct NewTaskPanelLabel: View {
    private let text: String
    init(_ text: String) { self.text = text }

    var body: some View {
        Text(text).font(.footnote.weight(.semibold)).ink(DS.ink2).padding(.bottom, 6).accessibilityAddTraits(.isHeader)
    }
}

func shouldPinModelControls(bodyHeight: CGFloat, controlsHeight: CGFloat, rowHeight: CGFloat = 44) -> Bool {
    rowHeight > 0 && bodyHeight - controlsHeight >= rowHeight * 2 + 8
}

/// Pin the header, give the scrolling body the remaining height, and wrap short content.
struct NewTaskPanelLayout: Layout {
    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let width = proposal.width ?? 320
        let natural = subviews.map { $0.sizeThatFits(.init(width: width, height: nil)).height }.reduce(0, +)
        return CGSize(width: width, height: min(natural, proposal.height ?? natural))
    }
    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        var y = bounds.minY
        for (index, view) in subviews.enumerated() {
            let height = index == subviews.count - 1 ? max(0, bounds.maxY - y) : view.sizeThatFits(.init(width: bounds.width, height: nil)).height
            view.place(at: CGPoint(x: bounds.minX, y: y), anchor: .topLeading, proposal: .init(width: bounds.width, height: height))
            y += height
        }
    }
}

struct NewTaskModelSummary: Equatable {
    var model: String
    var effort = ""
    var orchestratorSummary = ""
    var explicitA11yLabel = ""
    var prefix = ""
    var accessibilityLabel: String {
        if !explicitA11yLabel.isEmpty { return explicitA11yLabel }
        if !orchestratorSummary.isEmpty { return "\(model) · \(orchestratorSummary)" }
        return effort.isEmpty
            ? L10n.modelsSummaryLabel(model: model)
            : L10n.modelsSummaryEffortLabel(effort: effort, model: model)
    }

    init(vm: PBCoreNewSessionViewModel) {
        self.model = vm.modelLabel.rendered()
        self.effort = vm.effortLabel
        self.orchestratorSummary = vm.orchestratorSummary
        self.explicitA11yLabel = vm.hasModelSummaryA11Y ? vm.modelSummaryA11Y.rendered() : ""
        let singleAgent = vm.availableAgents.count <= 1
        self.prefix = singleAgent && !vm.agentName.isEmpty ? vm.agentName + " · " : ""
    }
}

/// Closes the model panel when a tap falls outside it, letting the original touch pass through.
struct NewTaskOutsideTouches: UIViewRepresentable {
    var panel: CGRect?
    var chip: CGRect
    var cli: CGRect?
    var onCLI: () -> Void
    var onClose: () -> Void

    func makeUIView(context: Context) -> Observer { Observer() }

    func updateUIView(_ view: Observer, context: Context) {
        view.panel = panel
        view.chip = chip
        view.cli = cli
        view.onCLI = onCLI
        view.onClose = onClose
    }

    static func dismantleUIView(_ view: Observer, coordinator: ()) { view.detach() }

    final class Observer: UIView {
        var panel: CGRect?
        var chip = CGRect.zero
        var cli: CGRect?
        var onCLI: (() -> Void)?
        var onClose: (() -> Void)?
        private var observer: TouchObserver?

        override func didMoveToWindow() {
            super.didMoveToWindow()
            detach()
            guard let window else { return }
            let observer = TouchObserver { [weak self] point in
                guard let self else { return }
                let local = self.convert(point, from: self.window)
                guard self.bounds.contains(local) else { return }
                if self.cli?.contains(local) == true { self.onCLI?() }
                if let panel = self.panel, !panel.contains(local), !self.chip.contains(local) { self.onClose?() }
            }
            window.addGestureRecognizer(observer)
            self.observer = observer
        }

        func detach() {
            if let observer { observer.view?.removeGestureRecognizer(observer) }
            observer = nil
        }
    }

    /// Fails immediately, so it cannot cancel or delay any native recognizer.
    final class TouchObserver: UIGestureRecognizer {
        let touched: (CGPoint) -> Void

        init(touched: @escaping (CGPoint) -> Void) {
            self.touched = touched
            super.init(target: nil, action: nil)
            cancelsTouchesInView = false
            delaysTouchesBegan = false
            delaysTouchesEnded = false
        }

        override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent) {
            if let touch = touches.first { touched(touch.location(in: view)) }
            state = .failed
        }

        override func canPrevent(_ preventedGestureRecognizer: UIGestureRecognizer) -> Bool { false }
        override func canBePrevented(by preventingGestureRecognizer: UIGestureRecognizer) -> Bool { false }
    }
}
