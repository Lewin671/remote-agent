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
        let busy = vm.mutation.busy, enabled = vm.editable && !busy && !vm.mutation.frozen
        if focus == .project || pickingProject {
            projectPickerView(enabled: enabled)
        } else {
            configBody(enabled: enabled, busy: busy)
                .confirm(isPresented: $confirmFullAccess, title: vm.fullAccessConfirmTitle.rendered(),
                         text: vm.fullAccessConfirmBody.rendered(),
                         confirm: vm.fullAccessConfirmAction.rendered(), danger: true) { submitForm(true) }
        }
    }

    private func configBody(enabled: Bool, busy: Bool) -> some View {
        let showOrchSubpage = orchRole != nil && vm.modelPanel.hasOrchestrator && vm.modelPanel.orchestrator.mode == .dualRole
        let title = showOrchSubpage ? "Orchestrator" : (focus == .mode ? L10n.newSessionPermissions() : focus == .target ? L10n.scheduleRunIn() : L10n.modelsTitle())
        return NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    if showOrchSubpage, let activeRole = orchRole {
                        OrchestratorRoleEditorView(
                            orch: vm.modelPanel.orchestrator,
                            role: activeRole,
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
                        if showSaveButton {
                            ScheduleMutationBanner(
                                mutation: vm.mutation,
                                onRetry: { context.dispatch { $0.schedules.scheduleRetryMutation = .with { $0.formKey = formKey } } },
                                onAbandon: { context.dispatch { $0.schedules.scheduleAbandonMutation = .with { $0.formKey = formKey } } }
                            )
                        }
                        if focus == .target {
                            GroupCard {
                                GRow(L10n.scheduleProject(), value: vm.hasProject_p ? vm.projectName.rendered() : L10n.newSessionIosChooseProject(), chevron: enabled) {
                                    if enabled { pickingProject = true }
                                }
                                ScheduleAgentRow(availableAgents: vm.availableAgents, selected: vm.agent, enabled: enabled) { agent in
                                    context.dispatch { $0.schedules.scheduleFormSelectAgent = .with { $0.formKey = formKey; $0.agent = agent } }
                                }
                            }
                        }
                        if (focus == .all || focus == .model) && !vm.lockMachine && vm.machineSelectable && vm.machineChoices.count > 1 {
                            GroupLabel(L10n.commonMachine())
                            GroupCard {
                                ForEach(vm.machineChoices, id: \.machineID) { m in
                                    let note = m.hasNote ? m.note.rendered() : ""
                                    ListItem(m.name, desc: note.isEmpty ? nil : note, checked: m.selected, enabled: enabled && m.supported) {
                                        context.dispatch { $0.schedules.scheduleFormSelectMachine = .with { $0.formKey = formKey; $0.value = m.machineID } }
                                    }
                                }
                            }
                        }
                        if focus == .mode || focus == .all {
                            GroupLabel(L10n.newSessionPermissions())
                            GroupCard {
                                ForEach(vm.modeChoices, id: \.mode.rawValue) { opt in
                                    let note = !opt.enabled && opt.hasDisabledReason ? opt.disabledReason.rendered() : ""
                                    ListItem(opt.label.rendered(), desc: note.isEmpty ? nil : note, checked: opt.selected,
                                             enabled: enabled && opt.enabled, danger: opt.isDanger) { selectModel(mode: opt.mode) }
                                }
                            }
                        }
                        if focus != .mode { modelSection(enabled: enabled) }
                    }
                }.padding(.horizontal, 16).padding(.vertical, 12)
            }
            .scrollContentBackground(.hidden)
            .background(DS.sheet.ignoresSafeArea())
            .environment(\.onSheetSurface, true)
            .navigationTitle(title).navigationBarTitleDisplayMode(.inline)
            .toolbarBackground(.hidden, for: .navigationBar)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    if showOrchSubpage {
                        Button { orchRole = nil } label: {
                            Label(L10n.modelsTitle(), systemImage: "chevron.left")
                        }
                    } else {
                        Button(L10n.commonCancel()) {
                            if showSaveButton { context.dispatch { $0.schedules.scheduleFormClose = .with { $0.formKey = formKey; $0.value = true } } }
                            onClose()
                        }.disabled(busy)
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    if showSaveButton {
                        Button(vm.submitLabel.rendered()) {
                            if vm.requiresFullAccessConfirm { confirmFullAccess = true } else { submitForm(false) }
                        }.fontWeight(.semibold).disabled(!vm.canSubmit)
                    } else { Button(L10n.commonDone(), action: onClose).fontWeight(.semibold) }
                }
            }
        }
    }

    @ViewBuilder private func modelSection(enabled: Bool) -> some View {
        let panel = vm.modelPanel, panelEnabled = enabled && panel.panelEnabled
        GroupLabel(L10n.modelsTitle())
        switch panel.panelState {
        case .error:
            Banner(panel.modelsError.rendered(), tone: .warn, action: L10n.commonRetry()) {
                context.dispatch { $0.schedules.scheduleFormRetryModels = .with { $0.formKey = formKey } }
            }
        case .loading:
            LoadingRow(panel.loadingText.rendered())
        case .ready, .unspecified, .UNRECOGNIZED:
            if panel.hasOrchestrator {
                OrchestratorControlsView(
                    orch: panel.orchestrator,
                    enabled: panelEnabled,
                    onOpenRole: { role in orchRole = role },
                    onSelectPreset: { slug in selectModel(model: slug) }
                )
            } else if panel.hasEffortNote {
                Hint(panel.effortNote.rendered())
            } else if !panel.effortChoices.isEmpty {
                ChoiceGrid(panel.effortChoices, selected: panel.selectedEffort, enabled: panelEnabled) { selectModel(effort: $0) }
            }
            let shown = showAllModels ? panel.models : panel.models.filter { !$0.hiddenWhenFolded }
            GroupCard {
                ListItem(panel.defaultModelLabel.rendered(),
                         checked: panel.defaultModelChecked, enabled: panelEnabled) { selectModel(model: "") }
                ForEach(shown, id: \.slug) { m in
                    let hint = !m.checked && !m.trailingHint.isEmpty ? m.trailingHint : nil
                    ListItem(m.displayName.isEmpty ? m.slug : m.displayName, checked: m.checked, enabled: panelEnabled, small: hint) { selectModel(model: m.slug) }
                }
                if !showAllModels && panel.hasMoreModels_p { GRow(L10n.modelsAll(), chevron: true) { showAllModels = true } }
            }
            if panel.hasModelsError {
                Banner(panel.modelsError.rendered(), tone: .warn, action: L10n.commonRetry()) {
                    context.dispatch { $0.schedules.scheduleFormRetryModels = .with { $0.formKey = formKey } }
                }
            }
        }
    }

    private func projectPickerView(enabled: Bool) -> some View {
        NavigationStack {
            Group {
                if browsingNewDir {
                    CoreDirPicker(pickerKey: "schedule-\(formKey)", machine: vm.lockMachine && !vm.machineID.isEmpty ? vm.machineID : nil, forNewTask: true) { mid, path in
                        context.dispatch { $0.schedules.scheduleFormSelectProject = .with { $0.formKey = formKey; $0.projectKey = path; $0.machineID = mid } }
                        finishProjectPick()
                    }
                } else {
                    CoreProjectPickList(
                        listing: context.core.manageProjects.listing,
                        onSearch: { q in context.dispatch { $0.navigation.projectSetSearch.query = q } },
                        onPick: { key in
                            guard enabled else { return }
                            context.dispatch { $0.schedules.scheduleFormSelectProject = .with { $0.formKey = formKey; $0.projectKey = key } }
                            finishProjectPick()
                        },
                        onNew: { browsingNewDir = true }
                    ).task { await context.coreHost.setManageActive(true) }.onDisappear { Task { await context.coreHost.setManageActive(false) } }
                }
            }
            .navigationTitle(browsingNewDir ? L10n.projectsNewChooseDirectory() : L10n.scheduleProject())
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .topBarLeading) { Button(L10n.commonCancel()) { if browsingNewDir { browsingNewDir = false } else { finishProjectPick() } } } }
        }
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
