import RACore
import RAProto
import SwiftUI

enum ScheduleConfigFocus: Sendable { case project, mode, model, target, all }

struct ScheduleConfigSheet: View {
    let focus: ScheduleConfigFocus
    var showSaveButton: Bool = false
    let onClose: () -> Void
    @Environment(AccountContext.self) private var context
    @State private var browsingNewDir = false
    @State private var pickingProject = false
    @State private var showAllModels = false
    @State private var orchRole: OrchestratorRole? = nil
    @State private var confirmFullAccess = false

    private var vm: PBScheduleFormViewModel { context.core.scheduleForm }
    private var formKey: String { vm.formKey }

    var body: some View {
        let enabled = vm.editable && !vm.mutation.busy && !vm.mutation.frozen
        if focus == .project || pickingProject {
            projectPicker(enabled: enabled)
        } else {
            VStack(alignment: .leading, spacing: 0) { config(enabled: enabled) }
                .confirm(isPresented: $confirmFullAccess, title: vm.fullAccessConfirmTitle.rendered(),
                         text: vm.fullAccessConfirmBody.rendered(),
                         confirm: vm.fullAccessConfirmAction.rendered(), danger: true) { submitForm(true) }
        }
    }

    @ViewBuilder private func config(enabled: Bool) -> some View {
        if let role = orchRole, vm.modelPanel.hasOrchestrator, vm.modelPanel.orchestrator.mode == .dualRole {
            SheetHead("Orchestrator", onBack: { orchRole = nil })
            OrchestratorRoleEditorView(
                orch: vm.modelPanel.orchestrator,
                role: role,
                onRoleChange: { orchRole = $0 },
                enabled: enabled && vm.modelPanel.panelEnabled
            ) { patch in
                selectModel(
                    model: patch.model,
                    effort: patch.effort,
                    orchestratorPlannerModel: patch.orchestratorPlannerModel,
                    orchestratorPlannerEffort: patch.orchestratorPlannerEffort,
                    orchestratorExecutorModel: patch.orchestratorExecutorModel,
                    orchestratorExecutorEffort: patch.orchestratorExecutorEffort
                )
            }
        } else {
            let title = switch focus {
            case .mode: L10n.newSessionPermissions()
            case .target: L10n.scheduleRunIn()
            case .all: L10n.scheduleComputerAndModel()
            case .project, .model: L10n.modelsTitle()
            }
            if showSaveButton {
                SheetHead(title, action: vm.submitLabel.rendered(), actionEnabled: vm.canSubmit) {
                    if vm.requiresFullAccessConfirm { confirmFullAccess = true } else { submitForm(false) }
                }
                ScheduleMutationBanner(
                    mutation: vm.mutation,
                    onRetry: { context.dispatch { $0.schedules.scheduleRetryMutation = .with { $0.formKey = formKey } } },
                    onAbandon: { context.dispatch { $0.schedules.scheduleAbandonMutation = .with { $0.formKey = formKey } } }
                )
                .padding(.bottom, 12)
            } else {
                SheetHead(title, action: L10n.commonDone(), onAction: onClose)
            }
            if focus == .target {
                SheetGroup(inset: 0) {
                    GRow(L10n.scheduleProject(), value: vm.hasProject_p ? vm.projectName.rendered() : L10n.newSessionIosChooseProject(), chevron: true, enabled: enabled) {
                        pickingProject = true
                    }
                    RowSeparator().padding(.horizontal, 16)
                    ScheduleAgentRow(availableAgents: vm.availableAgents, selected: vm.agent, enabled: enabled) { agent in
                        context.dispatch { $0.schedules.scheduleFormSelectAgent = .with { $0.formKey = formKey; $0.agent = agent } }
                    }
                }
            }
            if (focus == .all || focus == .model) && !vm.lockMachine && vm.machineSelectable && vm.machineChoices.count > 1 {
                FieldLabel(L10n.commonMachine())
                SheetGroup {
                    ForEach(Array(vm.machineChoices.enumerated()), id: \.element.machineID) { i, m in
                        let note = m.hasNote ? m.note.rendered() : ""
                        ListItem(m.name, desc: note.isEmpty ? nil : note, checked: m.selected, enabled: enabled && m.supported, last: i == vm.machineChoices.count - 1) {
                            context.dispatch { $0.schedules.scheduleFormSelectMachine = .with { $0.formKey = formKey; $0.value = m.machineID } }
                        }
                    }
                }
            }
            if focus == .mode || focus == .all {
                if focus == .all { FieldLabel(L10n.newSessionPermissions()) }
                SheetGroup {
                    ForEach(Array(vm.modeChoices.enumerated()), id: \.element.mode.rawValue) { i, opt in
                        let note = !opt.enabled && opt.hasDisabledReason ? opt.disabledReason.rendered() : ""
                        ListItem(opt.label.rendered(), desc: note.isEmpty ? nil : note, checked: opt.selected,
                                 enabled: enabled && opt.enabled, danger: opt.isDanger, last: i == vm.modeChoices.count - 1) { selectModel(mode: opt.mode) }
                    }
                }
            }
            if focus != .mode { modelSection(enabled: enabled) }
        }
    }

    @ViewBuilder private func modelSection(enabled: Bool) -> some View {
        let panel = vm.modelPanel, panelEnabled = enabled && panel.panelEnabled
        switch panel.panelState {
        case .error:
            Banner(panel.modelsError.rendered(), tone: .warn, action: L10n.commonRetry()) {
                context.dispatch { $0.schedules.scheduleFormRetryModels = .with { $0.formKey = formKey } }
            }
        case .loading:
            LoadingRow(panel.loadingText.rendered(), inset: 0)
        case .ready, .unspecified, .UNRECOGNIZED:
            if panel.hasOrchestrator {
                OrchestratorControlsView(
                    orch: panel.orchestrator,
                    enabled: panelEnabled,
                    onOpenRole: { role in orchRole = role },
                    onSelectPreset: { slug in selectModel(model: slug) }
                )
                .padding(.bottom, 8)
            } else if panel.hasEffortNote {
                Hint(panel.effortNote.rendered()).padding(.bottom, 12)
            } else if !panel.effortChoices.isEmpty {
                FieldLabel(L10n.modelsEffort())
                ChoiceGrid(panel.effortChoices, selected: panel.selectedEffort, enabled: panelEnabled) { selectModel(effort: $0) }
                    .padding(.bottom, 12)
            }
            // The sheet's own title names the models already when it holds nothing else.
            if focus != .model { FieldLabel(L10n.modelsTitle()) }
            let shown = showAllModels ? panel.models : panel.models.filter { !$0.hiddenWhenFolded }
            SheetGroup {
                ListItem(panel.defaultModelLabel.rendered(),
                         checked: panel.defaultModelChecked, enabled: panelEnabled, last: shown.isEmpty) { selectModel(model: "") }
                ForEach(Array(shown.enumerated()), id: \.element.slug) { i, m in
                    let hint = !m.checked && !m.trailingHint.isEmpty ? m.trailingHint : nil
                    ListItem(m.displayName.isEmpty ? m.slug : m.displayName, checked: m.checked, enabled: panelEnabled, small: hint, last: i == shown.count - 1) {
                        selectModel(model: m.slug)
                    }
                }
            }
            if !showAllModels && panel.hasMoreModels_p { TextAction(L10n.modelsAll(), style: .body, arrow: true) { showAllModels = true }.padding(.leading, DS.Space.sheetText) }
            if panel.hasModelsError {
                Banner(panel.modelsError.rendered(), tone: .warn, action: L10n.commonRetry()) {
                    context.dispatch { $0.schedules.scheduleFormRetryModels = .with { $0.formKey = formKey } }
                }
            }
        }
    }

    private func projectPicker(enabled: Bool) -> some View {
        Group {
            if browsingNewDir {
                SheetHead(L10n.projectsNewChooseDirectory(), onBack: { browsingNewDir = false })
                CoreDirPicker(pickerKey: "schedule-\(formKey)", machine: vm.lockMachine && !vm.machineID.isEmpty ? vm.machineID : nil, forNewTask: true) { mid, path in
                    context.dispatch { $0.schedules.scheduleFormSelectProject = .with { $0.formKey = formKey; $0.projectKey = path; $0.machineID = mid } }
                    finishProjectPick()
                }
            } else {
                // Opened from the task's other settings, the list goes back to them.
                if focus == .project {
                    SheetHead(L10n.scheduleProject(), action: L10n.commonCancel(), onAction: { finishProjectPick() })
                } else {
                    SheetHead(L10n.scheduleProject(), onBack: { finishProjectPick() })
                }
                CoreProjectPickList(
                    listing: context.core.manageProjects.listing,
                    onSearch: { q in context.dispatch { $0.navigation.projectSetSearch.query = q } },
                    onPick: { key in
                        guard enabled else { return }
                        context.dispatch { $0.schedules.scheduleFormSelectProject = .with { $0.formKey = formKey; $0.projectKey = key } }
                        finishProjectPick()
                    },
                    onNew: { browsingNewDir = true }
                )
            }
        }
        .task { await context.coreHost.setManageActive(true) }
        .onDisappear { Task { await context.coreHost.setManageActive(false) } }
    }

    private func finishProjectPick() { browsingNewDir = false; if focus == .project { onClose() } else { pickingProject = false } }
    private func selectModel(
        model: String? = nil,
        effort: String? = nil,
        mode: PBApprovalMode? = nil,
        orchestratorPlannerModel: String? = nil,
        orchestratorPlannerEffort: String? = nil,
        orchestratorExecutorModel: String? = nil,
        orchestratorExecutorEffort: String? = nil
    ) {
        context.dispatch {
            $0.schedules.scheduleFormSelectModel = .with {
                $0.formKey = formKey
                if let model { $0.model = model }
                if let effort { $0.effort = effort }
                if let mode { $0.mode = mode }
                if let orchestratorPlannerModel { $0.orchestratorPlannerModel = orchestratorPlannerModel }
                if let orchestratorPlannerEffort { $0.orchestratorPlannerEffort = orchestratorPlannerEffort }
                if let orchestratorExecutorModel { $0.orchestratorExecutorModel = orchestratorExecutorModel }
                if let orchestratorExecutorEffort { $0.orchestratorExecutorEffort = orchestratorExecutorEffort }
            }
        }
    }
    private func submitForm(_ confirmedFullAccess: Bool) {
        context.dispatch { $0.schedules.scheduleFormSubmit = .with { $0.formKey = formKey; $0.value = confirmedFullAccess } }
    }
}
