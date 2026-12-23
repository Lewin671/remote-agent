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

func orchestratorRoleValue(shortName: String, displayName: String, model: String, effort: String) -> String {
    let name = !shortName.isEmpty ? shortName : (!displayName.isEmpty ? displayName : model)
    return effort.isEmpty ? name : "\(name) · \(effort)"
}

private let orchestratorTrackFill = Color(uiColor: UIColor { traits in
    traits.userInterfaceStyle == .dark
        ? UIColor(white: 0, alpha: 0.28)
        : UIColor(white: 0, alpha: 0.055)
})

private let orchestratorTileFill = Color(uiColor: UIColor { traits in
    traits.userInterfaceStyle == .dark
        ? UIColor(red: 0x3A / 255.0, green: 0x3A / 255.0, blue: 0x40 / 255.0, alpha: 1)
        : UIColor.white
})

private let orchestratorTileRim = Color(uiColor: UIColor { traits in
    traits.userInterfaceStyle == .dark
        ? UIColor(white: 1, alpha: 0.08)
        : UIColor(white: 0, alpha: 0.06)
})

/// Orchestrator role controls rendered in model pickers (DUAL_ROLE / LEGACY_PRESETS / FIXED).
struct OrchestratorControlsView: View {
    let orch: PBCoreOrchestratorPanelView
    let enabled: Bool
    let onOpenRole: (OrchestratorRole) -> Void
    let onSelectPreset: (String) -> Void

    var body: some View {
        switch orch.mode {
        case .dualRole:
            let plannerValue = orchestratorRoleValue(
                shortName: orch.plannerShortName,
                displayName: orch.plannerDisplayName,
                model: orch.plannerModel,
                effort: orch.plannerEffort
            )
            let executorValue = orchestratorRoleValue(
                shortName: orch.executorShortName,
                displayName: orch.executorDisplayName,
                model: orch.executorModel,
                effort: orch.executorEffort
            )
            VStack(alignment: .leading, spacing: 6) {
                VStack(spacing: 0) {
                    pairRow(
                        label: L10n.modelsOrchestratorPlanner(),
                        value: plannerValue,
                        id: "orch-pair-planner"
                    ) { onOpenRole(.planner) }
                    Rectangle()
                        .fill(DS.hair)
                        .frame(height: 0.5)
                        .padding(.leading, 12)
                    pairRow(
                        label: L10n.modelsOrchestratorExecutor(),
                        value: executorValue,
                        id: "orch-pair-executor"
                    ) { onOpenRole(.executor) }
                }
                .background(DS.soft, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                .accessibilityIdentifier("orch-pair-card")
                if orch.hasSameModelNote {
                    let note = orch.sameModelNote.rendered()
                    if !note.isEmpty {
                        Text(note)
                            .font(.caption)
                            .ink(DS.ink2)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }
            }
            .padding(.bottom, 4)

        case .legacyPresets:
            if !orch.presets.isEmpty {
                let labels = Dictionary(
                    orch.presets.map { ($0.slug, $0.shortName.isEmpty ? $0.slug : $0.shortName) },
                    uniquingKeysWith: { first, _ in first }
                )
                VStack(alignment: .leading, spacing: 4) {
                    Text(L10n.modelsOrchestratorPlannerModel()).font(.caption).ink(DS.ink2)
                    NewTaskModelSegments(
                        items: orch.presets.map(\.slug),
                        selected: orch.selectedPresetSlug,
                        label: { labels[$0] ?? $0 }
                    ) { slug in
                        if enabled { onSelectPreset(slug) }
                    }
                    .disabled(!enabled)
                }
                .padding(.bottom, 4)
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
                    .ink(DS.ink2)
                Spacer(minLength: 8)
                Text(value)
                    .font(.subheadline.weight(.medium))
                    .ink(DS.ink)
                    .lineLimit(1)
                    .truncationMode(.tail)
                Image(systemName: "chevron.right")
                    .font(.caption2.weight(.semibold))
                    .foregroundStyle(DS.ink3)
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

    var body: some View {
        let isPlanner = role == .planner
        let plannerValue = orchestratorRoleValue(
            shortName: orch.plannerShortName,
            displayName: orch.plannerDisplayName,
            model: orch.plannerModel,
            effort: orch.plannerEffort
        )
        let executorValue = orchestratorRoleValue(
            shortName: orch.executorShortName,
            displayName: orch.executorDisplayName,
            model: orch.executorModel,
            effort: orch.executorEffort
        )
        let options = isPlanner ? orch.plannerModels : orch.executorModels
        let efforts = isPlanner ? orch.plannerEffortChoices : orch.executorEffortChoices
        let selectedEffort = isPlanner ? orch.plannerEffort : orch.executorEffort

        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 3) {
                roleTile(
                    title: L10n.modelsOrchestratorPlanner(),
                    value: plannerValue,
                    active: isPlanner,
                    id: "orch-role-planner"
                ) { onRoleChange(.planner) }
                roleTile(
                    title: L10n.modelsOrchestratorExecutor(),
                    value: executorValue,
                    active: !isPlanner,
                    id: "orch-role-executor"
                ) { onRoleChange(.executor) }
            }
            .padding(3)
            .background(orchestratorTrackFill, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            .accessibilityElement(children: .contain)
            .accessibilityLabel(L10n.modelsOrchestratorRolesLabel())

            Text(isPlanner ? L10n.modelsOrchestratorPlannerDesc() : L10n.modelsOrchestratorExecutorDesc())
                .font(.caption)
                .ink(DS.ink2)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.top, 2)

            VStack(spacing: 0) {
                ForEach(options, id: \.slug) { opt in
                    Button {
                        Haptics.selection()
                        if isPlanner {
                            onSelect(ModelSelectionPatch(orchestratorPlannerModel: opt.slug))
                        } else {
                            onSelect(ModelSelectionPatch(orchestratorExecutorModel: opt.slug))
                        }
                    } label: {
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

            if !efforts.isEmpty {
                Rectangle()
                    .fill(DS.hair)
                    .frame(height: 0.5)
                    .padding(.vertical, 2)
                Text(L10n.modelsEffort()).font(.caption).ink(DS.ink2)
                NewTaskModelSegments(items: efforts, selected: selectedEffort) { eff in
                    if isPlanner {
                        onSelect(ModelSelectionPatch(orchestratorPlannerEffort: eff))
                    } else {
                        onSelect(ModelSelectionPatch(orchestratorExecutorEffort: eff))
                    }
                }
                .disabled(!enabled)
            }

            if orch.hasSameModelNote {
                let note = orch.sameModelNote.rendered()
                if !note.isEmpty {
                    Text(note)
                        .font(.caption)
                        .ink(DS.ink2)
                        .fixedSize(horizontal: false, vertical: true)
                        .padding(.top, 2)
                }
            }
        }
        .accessibilityIdentifier("orch-role-editor")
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
                    .font(.caption.weight(.semibold))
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
                            color: colorScheme == .light ? Color.black.opacity(0.08) : .clear,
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
    let onClose: () -> Void

    private enum PanelPage: Hashable {
        case main, all, orch
    }

    @State private var page: PanelPage = .main
    @State private var orchRole: OrchestratorRole = .planner
    @State private var controlsHeight: CGFloat = 0
    @AccessibilityFocusState private var announced: Bool

    var body: some View {
        let panel = vm.modelPanel
        let errorText = panel.modelsError.rendered()
        let controlsDisabled = !panel.panelEnabled || blocked != nil
        let showOrchPage = page == .orch && panel.hasOrchestrator && panel.orchestrator.mode == .dualRole
        let showAllPage = page == .all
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
                    Banner(errorText, tone: .warn, action: L10n.commonRetry(), onAction: onRetryModels)
                        .padding(.bottom, panel.panelState == .ready ? 8 : 0)
                }
            }
            if panel.panelState == .loading {
                LoadingRow(panel.loadingText.rendered(), inset: 0)
                    .frame(height: 120, alignment: .top)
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
                        .padding(.bottom, 4)
                    }
                    .id(PanelPage.orch)
                    .scrollBounceBehavior(.basedOnSize)
                    .scrollDismissesKeyboard(.never)
                    .frame(idealHeight: 330)
                    .accessibilityIdentifier("new-model-orch")
                } else {
                    let shown = showAllPage ? panel.models : panel.models.filter { !$0.hiddenWhenFolded }
                    let more = !showAllPage && shown.count < panel.models.count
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
                    }
                    .id(showAllPage ? PanelPage.all : PanelPage.main)
                    .scrollBounceBehavior(.basedOnSize)
                    .scrollDismissesKeyboard(.never)
                    .frame(idealHeight: CGFloat(shown.count + 1 + (more ? 1 : 0)) * 44 + (showAllPage ? 0 : controlsHeight))
                    .accessibilityIdentifier("new-model-list")
                }
            }
        }
        .padding(12)
        .clipShape(RoundedRectangle(cornerRadius: 14))
        .background { RoundedRectangle(cornerRadius: 14).fill(DS.pop).floatShadow() }
        .specularRim(RoundedRectangle(cornerRadius: 14))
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
            }
            if more {
                Button { page = .all } label: {
                    HStack {
                        Text(L10n.modelsAll())
                        Spacer()
                        Image(systemName: "chevron.right")
                    }.foregroundStyle(DS.ink2).frame(height: 44).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityIdentifier("new-model-show-all")
            }
        }
        .font(.subheadline)
    }

    @ViewBuilder private func controls(_ panel: PBCoreNewSessionModelPanelView, enabled: Bool) -> some View {
        VStack(alignment: .leading, spacing: 4) {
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
                Text(panel.effortTitle.rendered()).font(.caption).ink(DS.ink2)
                NewTaskModelSegments(items: panel.effortChoices, selected: panel.selectedEffort) { effort in
                    onSelectModel(nil, effort, nil)
                }
            }
            if panel.supportsContextWindow {
                let contextText = panel.contextNote.rendered()
                if panel.contextFixed {
                    if !contextText.isEmpty {
                        Text(contextText).font(.footnote).ink(DS.ink2).padding(.vertical, 4)
                    }
                } else {
                    Text(L10n.modelsContextWindow()).font(.caption).ink(DS.ink2)
                    NewTaskModelSegments(
                        items: [false, true],
                        selected: panel.standardContext,
                        label: { $0 ? L10n.modelsStandardWindow() : L10n.modelsExtendedWindow() }
                    ) { standard in
                        onSelectModel(nil, nil, standard)
                    }
                }
            }
        }.accessibilityIdentifier("new-model-controls")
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
                        .font(.caption)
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

struct NewTaskModelSegments<Item: Hashable>: View {
    let items: [Item]
    let selected: Item
    let label: (Item) -> String
    let onPick: (Item) -> Void
    var body: some View {
        HStack(spacing: 0) {
            ForEach(items, id: \.self) { item in
                Button { Haptics.selection(); onPick(item) } label: {
                    Text(label(item)).font(.footnote.weight(item == selected ? .semibold : .regular)).lineLimit(1).minimumScaleFactor(0.75)
                        .frame(maxWidth: .infinity, minHeight: 40)
                        .foregroundStyle(item == selected ? DS.ink : DS.ink2)
                        .background(item == selected ? DS.segOn : .clear, in: RoundedRectangle(cornerRadius: 12))
                        .padding(2).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityAddTraits(item == selected ? .isSelected : [])
            }
        }.background(DS.soft, in: RoundedRectangle(cornerRadius: 14))
    }
}

extension NewTaskModelSegments where Item == String {
    init(items: [String], selected: String, onPick: @escaping (String) -> Void) {
        self.init(items: items, selected: selected, label: { $0 }, onPick: onPick)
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
