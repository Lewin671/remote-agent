import RACore
import RAProto
import SwiftUI

enum ScheduleConfigFocus: Sendable { case mode, model, target, all }

/// 选项目 for the task whose form is open: a sheet of its own, or a step behind the settings that `onBack` returns to.
struct ScheduleProjectPicker: View {
    var onBack: (() -> Void)?
    let onClose: () -> Void
    @Environment(AccountContext.self) private var context
    @State private var browsing = false

    var body: some View {
        let vm = context.core.scheduleForm
        PickProjectSheet(pickerKey: "schedule-\(vm.formKey)", machine: vm.lockMachine && !vm.machineID.isEmpty ? vm.machineID : nil,
                         browsing: $browsing, onBack: onBack, onClose: onClose) { target in
            guard vm.editable, !vm.mutation.busy, !vm.mutation.frozen else { return }
            context.dispatch { $0.schedules.scheduleFormSelectProject = .with { $0.formKey = vm.formKey; $0.projectKey = target.key; $0.machineID = target.machine ?? "" } }
            onClose()
        }
    }
}

struct ScheduleConfigSheet: View {
    let focus: ScheduleConfigFocus
    var showSaveButton: Bool = false
    let onClose: () -> Void
    @Environment(AccountContext.self) private var context
    @State private var pickingProject = false
    @State private var orchRole: OrchestratorRole? = nil
    @State private var confirmFullAccess = false

    private var vm: PBScheduleFormViewModel { context.core.scheduleForm }
    private var formKey: String { vm.formKey }

    var body: some View {
        let enabled = vm.editable && !vm.mutation.busy && !vm.mutation.frozen
        if pickingProject {
            ScheduleProjectPicker(onBack: { pickingProject = false }, onClose: { pickingProject = false })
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
            case .model: L10n.modelsTitle()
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
                SheetGroup {
                    GRow(L10n.scheduleProject(), value: vm.projectName.rendered(), chevron: true, enabled: enabled) {
                        pickingProject = true
                    }
                    RowSeparator().padding(.horizontal, 16)
                    ScheduleAgentRow(availableAgents: vm.availableAgents, selected: vm.agent, enabled: enabled) { agent in
                        context.dispatch { $0.schedules.scheduleFormSelectAgent = .with { $0.formKey = formKey; $0.agent = agent } }
                    }
                }
            }
            if focus == .all && !vm.lockMachine && vm.machineSelectable && vm.machineChoices.count > 1 {
                FieldLabel(L10n.commonMachine())
                SheetGroup {
                    ForEach(Array(vm.machineChoices.enumerated()), id: \.element.machineID) { i, m in
                        ListItem(m.name, desc: m.note.rendered(), checked: m.selected, enabled: enabled && m.supported, last: i == vm.machineChoices.count - 1) {
                            context.dispatch { $0.schedules.scheduleFormSelectMachine = .with { $0.formKey = formKey; $0.value = m.machineID } }
                        }
                    }
                }
            }
            if focus == .mode {
                SheetGroup {
                    ForEach(Array(vm.modeChoices.enumerated()), id: \.element.mode.rawValue) { i, opt in
                        ListItem(opt.label.rendered(), desc: opt.enabled ? "" : opt.disabledReason.rendered(), checked: opt.selected,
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
            Banner(panel.modelsError.rendered(), tone: .error, action: L10n.commonRetry()) {
                context.dispatch { $0.schedules.scheduleFormRetryModels = .with { $0.formKey = formKey } }
            }
        case .loading:
            LoadingRow(panel.loadingText.rendered())
        case .ready, .unspecified, .UNRECOGNIZED:
            VStack(alignment: .leading, spacing: 0) {
                ModelChoices(
                    enabled: panelEnabled, underItsTitle: focus == .model,
                    orchestrator: panel.hasOrchestrator ? panel.orchestrator : nil,
                    effortTitle: panel.effortTitle.rendered(), efforts: panel.effortChoices, selectedEffort: panel.selectedEffort,
                    defaultLabel: panel.defaultModelLabel.rendered(), defaultChecked: panel.defaultModelChecked, models: panel.models,
                    notes: [panel.hasOrchestrator ? panel.orchestrator.fixedNote.rendered() : panel.effortNote.rendered()],
                    onOpenRole: { orchRole = $0 },
                    onPick: { selectModel(model: $0.model, effort: $0.effort) }
                )
            }
            // The two roles follow a list here; everything else that comes first has a label of its own.
            .padding(.top, panel.hasOrchestrator && focus != .model ? 12 : 0)
            if panel.hasModelsError {
                Banner(panel.modelsError.rendered(), tone: .error, action: L10n.commonRetry()) {
                    context.dispatch { $0.schedules.scheduleFormRetryModels = .with { $0.formKey = formKey } }
                }
                .padding(.top, 12)
            }
        }
    }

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
