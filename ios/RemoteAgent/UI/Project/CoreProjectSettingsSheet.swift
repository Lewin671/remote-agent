// 项目设置 backed directly by `PBCoreNewSessionViewModel` and `PBCoreNewSessionModelPanelView`
// for ProjectScreen, NewTaskScreen, and SessionScreen.
import RACore
import RAProto
import SwiftUI

enum ProjectSettingsPage: String, Sendable {
    case main, machine, model
}

/// The sheet as it was asked for: a page to open on, and a new one each time so that nothing of the last is left.
struct ProjectSettingsRequest: Identifiable {
    let id = UUID()
    var page = ProjectSettingsPage.main
}

struct CoreProjectSettingsSheet: View {
    let open: ProjectSettingsPage
    let onClose: () -> Void
    @Environment(AccountContext.self) private var context
    @State private var page: ProjectSettingsPage
    @State private var allModels = false
    @State private var orchRole: OrchestratorRole? = nil

    init(open: ProjectSettingsPage = .main, onClose: @escaping () -> Void) {
        self.open = open
        self.onClose = onClose
        _page = State(initialValue: open)
    }

    var body: some View {
        let vm = context.core.newSession
        let panel = vm.modelPanel
        let blocked: String? = vm.prefsBlocked ? vm.prefsBlockedReason.rendered() : nil
        let hasMachines = panel.machineChoices.count > 1
        let root = open == .main && !hasMachines ? ProjectSettingsPage.model : open
        let shown = page == .main ? root : page
        let back: (() -> Void)? = shown == root ? nil : { page = .main }

        Group {
            switch shown {
            case .main:
                mainPage(vm: vm, panel: panel, blocked: blocked)
            case .machine:
                machinesPage(vm: vm, panel: panel, blocked: blocked, back: back)
            case .model:
                modelPage(vm: vm, panel: panel, blocked: blocked, back: back)
            }
        }
        .debugSignal("settings.apply") {
            var nextModel: String?
            var nextEffort: String?
            var nextStandard: Bool?
            for word in (HomeLaunch.value("-settingsEdit") ?? "").split(separator: ",") {
                switch word {
                case "standard": nextStandard = true
                default:
                    if word.hasPrefix("effort=") { nextEffort = String(word.dropFirst(7)) }
                    if word.hasPrefix("model=") { nextModel = String(word.dropFirst(6)) }
                }
            }
            context.dispatch {
                $0.navigation.newSessionSelectModel = .with {
                    if let nextModel { $0.model = nextModel }
                    if let nextEffort { $0.effort = nextEffort }
                    if let nextStandard { $0.standardContext = nextStandard }
                }
            }
            onClose()
        }
    }

    @ViewBuilder private func mainPage(
        vm: PBCoreNewSessionViewModel,
        panel: PBCoreNewSessionModelPanelView,
        blocked: String?
    ) -> some View {
        SheetHead(L10n.projectsIosSettings(), action: L10n.commonDone(), onAction: onClose)
        if let blocked { Banner(blocked).padding(.bottom, 10) }
        if !vm.settled { Hint(L10n.newSessionReadingPrevious()) }
        saveErrorBanner(vm: vm)
        agentSelector(vm: vm, editable: blocked == nil && vm.settled)
        let sub = vm.orchestratorSummary.isEmpty ? vm.effortLabel : vm.orchestratorSummary
        let modelValue = sub.isEmpty
            ? vm.modelLabel.rendered()
            : "\(vm.modelLabel.rendered()) · \(sub)"
        SheetGroup(inset: 0) {
            if panel.machineChoices.count > 1 {
                GRow(L10n.commonMachine(), value: vm.machineName, chevron: true) { page = .machine }
                RowSeparator().padding(.horizontal, 16)
            }
            GRow(L10n.modelsTitle(), value: modelValue, chevron: true) { page = .model }
        }
    }

    @ViewBuilder private func machinesPage(
        vm: PBCoreNewSessionViewModel,
        panel: PBCoreNewSessionModelPanelView,
        blocked: String?,
        back: (() -> Void)?
    ) -> some View {
        SheetHead(
            L10n.commonMachine(),
            action: L10n.commonDone(),
            onAction: onClose,
            onBack: back
        )
        if let blocked { Banner(blocked).padding(.bottom, 10) }
        SheetGroup {
            ForEach(Array(panel.machineChoices.enumerated()), id: \.element.machineID) { idx, choice in
                let note = choice.note.rendered()
                ListItem(
                    choice.name,
                    desc: note.isEmpty ? nil : note,
                    checked: choice.selected,
                    enabled: choice.online && blocked == nil && vm.settled,
                    small: choice.disambiguator.isEmpty ? nil : choice.disambiguator,
                    last: idx == panel.machineChoices.count - 1
                ) {
                    Haptics.selection()
                    context.dispatch { $0.navigation.newSessionSelectMachine.machineID = choice.machineID }
                    if let back { back() } else { onClose() }
                }
            }
        }
    }

    @ViewBuilder private func modelPage(
        vm: PBCoreNewSessionViewModel,
        panel: PBCoreNewSessionModelPanelView,
        blocked: String?,
        back: (() -> Void)?
    ) -> some View {
        let controlsDisabled = !panel.panelEnabled || blocked != nil
        if let activeRole = orchRole, panel.hasOrchestrator, panel.orchestrator.mode == .dualRole {
            SheetHead(
                "Orchestrator",
                action: L10n.commonDone(),
                onAction: onClose,
                onBack: { orchRole = nil }
            )
            if let blocked { Banner(blocked).padding(.bottom, 10) }
            saveErrorBanner(vm: vm)
            ScrollView {
                OrchestratorRoleEditorView(
                    orch: panel.orchestrator,
                    role: activeRole,
                    onRoleChange: { orchRole = $0 },
                    enabled: !controlsDisabled
                ) { patch in
                    dispatchModelPatch(patch)
                }
                .padding(.bottom, 8)
            }
        } else {
            SheetHead(
                L10n.modelsTitle(),
                action: L10n.commonDone(),
                onAction: onClose,
                onBack: back
            )
            if let blocked { Banner(blocked).padding(.bottom, 10) }
            saveErrorBanner(vm: vm)
            if back == nil {
                agentSelector(vm: vm, editable: blocked == nil && vm.settled)
            }
            let errText = panel.modelsError.rendered()
            if !errText.isEmpty {
                Banner(
                    errText,
                    tone: .warn,
                    action: L10n.commonRetry(),
                    onAction: { context.dispatch { $0.navigation.newSessionRetryModels.projectKey = vm.projectKey } }
                )
            }
            if panel.panelState == .loading {
                LoadingRow(panel.loadingText.rendered(), inset: 0)
            } else if panel.panelState != .error {
                choices(panel, enabled: !controlsDisabled)
            }
        }
    }

    /// 推理强度, the context window and the models, laid out as in a session's own settings.
    @ViewBuilder private func choices(_ panel: PBCoreNewSessionModelPanelView, enabled: Bool) -> some View {
        if panel.hasOrchestrator {
            OrchestratorControlsView(
                orch: panel.orchestrator,
                enabled: enabled,
                onOpenRole: { role in orchRole = role },
                onSelectPreset: { slug in pickModel(slug: slug) }
            )
            .padding(.bottom, 8)
        } else if panel.hasEffortNote {
            Hint(panel.effortNote.rendered()).padding(.bottom, 12)
        } else if !panel.effortChoices.isEmpty {
            FieldLabel(panel.effortTitle.rendered())
            ChoiceGrid(panel.effortChoices, selected: panel.selectedEffort, enabled: enabled) { effort in
                Haptics.selection()
                dispatchModelPatch(ModelSelectionPatch(effort: effort))
            }
            .padding(.bottom, 12)
        }
        if panel.supportsContextWindow {
            let note = panel.contextNote.rendered()
            if !panel.contextFixed {
                FieldLabel(L10n.modelsContextWindow())
                GlassSegmented(
                    items: [L10n.modelsExtendedWindow(), L10n.modelsStandardWindow()],
                    selected: Binding(
                        get: { panel.standardContext ? 1 : 0 },
                        set: { index in
                            Haptics.selection()
                            dispatchModelPatch(ModelSelectionPatch(standardContext: index == 1))
                        }
                    ),
                    enabled: { _ in enabled },
                    fullWidth: true
                )
                .padding(.bottom, 12)
            } else if !note.isEmpty {
                Hint(note).padding(.bottom, 12)
            }
        }
        let shown = allModels ? panel.models : panel.models.filter { !$0.hiddenWhenFolded }
        SheetGroup {
            ListItem(panel.defaultModelLabel.rendered(), checked: panel.defaultModelChecked, enabled: enabled, last: shown.isEmpty) {
                pickModel(slug: "")
            }
            ForEach(Array(shown.enumerated()), id: \.element.slug) { idx, m in
                let hint = !m.checked && !m.trailingHint.isEmpty ? m.trailingHint : nil
                ListItem(m.displayName.isEmpty ? m.slug : m.displayName, checked: m.checked, enabled: enabled, small: hint, last: idx == shown.count - 1) {
                    pickModel(slug: m.slug)
                }
            }
        }
        if !allModels && shown.count < panel.models.count {
            TextAction(L10n.modelsAll(), style: .body, arrow: true) { allModels = true }.padding(.leading, DS.Space.sheetText)
        }
    }

    @ViewBuilder private func saveErrorBanner(vm: PBCoreNewSessionViewModel) -> some View {
        if let err = vm.notices.first(where: { $0.kind == .configSaveError }) {
            let text = err.text.rendered()
            if !text.isEmpty {
                let act = err.actionLabel.rendered()
                Banner(
                    text,
                    tone: .warn,
                    action: act.isEmpty ? nil : act,
                    onAction: act.isEmpty ? nil : {
                        context.dispatch { $0.navigation.newSessionRetrySaveConfig.projectKey = vm.projectKey }
                    }
                )
                .padding(.bottom, 10)
            }
        }
    }

    @ViewBuilder private func agentSelector(vm: PBCoreNewSessionViewModel, editable: Bool) -> some View {
        let agents = vm.availableAgents
        if agents.count > 1 {
            GlassSegmented(
                items: agents.map { $0.displayName.isEmpty ? agentName($0.agent) : $0.displayName },
                selected: Binding(
                    get: { agents.firstIndex { $0.agent == vm.config.agent } ?? -1 },
                    set: { index in
                        Haptics.selection()
                        allModels = false
                        orchRole = nil
                        context.dispatch { $0.navigation.newSessionSelectAgent.agent = agents[index].agent }
                    }
                ),
                enabled: { _ in editable },
                fullWidth: true
            )
            .accessibilityElement(children: .contain)
            .accessibilityLabel(L10n.newSessionCliPickerLabel())
            .padding(.bottom, 8)
        }
    }

    private func pickModel(slug: String) {
        Haptics.selection()
        context.dispatch {
            $0.navigation.newSessionSelectModel = .with {
                $0.model = slug
            }
        }
    }

    private func dispatchModelPatch(_ patch: ModelSelectionPatch) {
        context.dispatch {
            $0.navigation.newSessionSelectModel = .with {
                if let m = patch.model { $0.model = m }
                if let e = patch.effort { $0.effort = e }
                if let s = patch.standardContext { $0.standardContext = s }
                if let pm = patch.orchestratorPlannerModel { $0.orchestratorPlannerModel = pm }
                if let pe = patch.orchestratorPlannerEffort { $0.orchestratorPlannerEffort = pe }
                if let em = patch.orchestratorExecutorModel { $0.orchestratorExecutorModel = em }
                if let ee = patch.orchestratorExecutorEffort { $0.orchestratorExecutorEffort = ee }
            }
        }
    }
}
