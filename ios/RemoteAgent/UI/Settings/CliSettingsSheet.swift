import RACore
import RAProto
import SwiftUI

/// One coding CLI on one computer: whether it is offered there, its version, and what a new project starts with.
struct CliSettingsSheet: View {
    let vm: PBMachineSettingsViewModel
    let agent: PBAgent
    let onSelectAgent: (PBAgent) -> Void
    let onToggleAgent: (PBAgent, Bool) -> Void
    let onUpdateDefaults: (PBAgent, _ model: String?, _ effort: String?, _ mode: PBApprovalMode?) -> Void
    let onUpdateOrchestrator: (PBAgent, ModelSelectionPatch) -> Void
    let onClose: () -> Void

    @State private var page = Page.root
    @State private var role = OrchestratorRole.planner

    private enum Page { case root, model, effort, mode, role, preset }

    /// A row of the defaults: what it sets, what that is now, and where it is chosen.
    private struct Default {
        let title: String
        let value: String
        var color: Color?
        let open: () -> Void
    }

    private var cli: PBCliVersionView { vm.cliVersions.first { $0.agent == agent } ?? PBCliVersionView() }
    private var enabled: Bool { vm.editable && !vm.savePending }

    var body: some View {
        let d = cli.defaults
        VStack(alignment: .leading, spacing: 0) {
            switch page {
            case .root:
                root(d)
            case .model:
                second(L10n.settingsCliSheetModel())
                choices(d.modelChoices, title: { $0.label.rendered() }, checked: \.selected) { onUpdateDefaults(agent, $0.id, nil, nil) }
            case .effort:
                second(L10n.settingsCliSheetEffort())
                choices(d.effortChoices, title: { $0.label.rendered() }, checked: \.selected) { onUpdateDefaults(agent, nil, $0.id, nil) }
            case .mode:
                second(L10n.settingsCliSheetMode())
                SheetGroup {
                    ForEach(Array(d.modeChoices.enumerated()), id: \.offset) { i, c in
                        ListItem(
                            c.label.rendered(), desc: c.disabledReason.rendered(), checked: c.selected, enabled: !c.disabled, danger: c.danger,
                            last: i == d.modeChoices.count - 1
                        ) {
                            pick { onUpdateDefaults(agent, nil, nil, c.mode) }
                        }
                    }
                }
            case .role:
                second("Orchestrator")
                OrchestratorRoleEditorView(orch: d.orchestrator, role: role, onRoleChange: { role = $0 }, enabled: enabled) { onUpdateOrchestrator(agent, $0) }
            case .preset:
                second(L10n.modelsOrchestratorPlannerModel())
                choices(d.orchestrator.presets, title: \.shortName, checked: \.checked) { onUpdateDefaults(agent, $0.slug, nil, nil) }
            }
        }
        .onAppear { onSelectAgent(agent) }
    }

    private func second(_ title: String) -> some View {
        SheetHead(title, onBack: { page = .root })
    }

    private func pick(_ change: () -> Void) {
        change()
        page = .root
    }

    private func choices<Choice>(_ all: [Choice], title: @escaping (Choice) -> String, checked: @escaping (Choice) -> Bool, onPick: @escaping (Choice) -> Void) -> some View {
        SheetGroup {
            ForEach(Array(all.enumerated()), id: \.offset) { i, c in
                ListItem(title(c), checked: checked(c), last: i == all.count - 1) { pick { onPick(c) } }
            }
        }
    }

    // MARK: The first page

    @ViewBuilder private func root(_ d: PBMachineAgentDefaultsView) -> some View {
        SheetHead(cli.name, action: L10n.commonDone(), onAction: onClose)
        if cli.showToggle {
            let changed = vm.cliSwitchesBanner.rendered(), frozen = vm.cliSwitchesDisabledReason.rendered()
            if !changed.isEmpty { Banner(changed, tone: vm.cliSwitchesBannerIsError ? .error : .plain).padding(.bottom, 12) }
            if !frozen.isEmpty { Banner(frozen).padding(.bottom, 12) }
        }
        SheetGroup {
            if cli.showToggle {
                ToggleRow(
                    L10n.settingsCliEnableOnComputer(), sub: cli.lockedLastEnabled ? L10n.settingsCliSwitchesKeepOne() : "",
                    isOn: Binding(get: { cli.enabled }, set: { onToggleAgent(agent, $0) }), busy: cli.saving
                )
                .disabled(!cli.canToggle)
                RowSeparator().padding(.horizontal, DS.Space.card)
            }
            GRow(L10n.settingsCliInstalledVersion(), value: (cli.verified ? "" : L10n.settingsCliUnverifiedShort() + " · ") + cli.version.or("—"))
        }
        if !cli.verified { Hint(L10n.settingsVersionUnverifiedRunRemoteAgentDoctorOnThisComputer()) }
        if cli.showToggle && vm.hasCliSwitchesFooter { Hint(vm.cliSwitchesFooter.rendered()) }
        if cli.enabled {
            FieldLabel(L10n.settingsNewProjectDefaults())
            let rows = defaults(d)
            SheetGroup {
                ForEach(rows.indices, id: \.self) { i in
                    if i > 0 { RowSeparator().padding(.horizontal, DS.Space.card) }
                    GRow(rows[i].title, value: rows[i].value, chevron: true, enabled: enabled, valueColor: rows[i].color, valueLines: 1, onTap: rows[i].open)
                }
            }
            let note = d.orchestrator.mode == .dualRole ? d.orchestrator.sameModelNote.rendered() : d.orchestrator.fixedNote.rendered()
            if !note.isEmpty { Hint(note) }
            Hint(L10n.settingsCliNewProjectDefaultsFooter())
        }
    }

    private func defaults(_ d: PBMachineAgentDefaultsView) -> [Default] {
        let orch = d.orchestrator
        var rows = [Default(title: L10n.settingsCliSheetModel(), value: d.selectedModelLabel.rendered()) { page = .model }]
        switch orch.mode {
        case .dualRole:
            rows.append(Default(title: L10n.modelsOrchestratorPlannerModel(), value: orchestratorRoleValue(orch, .planner)) { role = .planner; page = .role })
            rows.append(Default(title: L10n.modelsOrchestratorExecutorModel(), value: orchestratorRoleValue(orch, .executor)) { role = .executor; page = .role })
        case .legacyPresets where !orch.presets.isEmpty:
            rows.append(Default(title: L10n.modelsOrchestratorPlannerModel(), value: orch.presets.first(where: \.checked)?.shortName ?? orch.presets[0].shortName) { page = .preset })
        case .fixed:
            break
        default:
            if d.effortChoices.count > 1 {
                rows.append(Default(title: L10n.settingsCliSheetEffort(), value: d.effortChoices.first(where: \.selected)?.label.rendered() ?? "") { page = .effort })
            }
        }
        let mode = d.modeChoices.first(where: \.selected)
        rows.append(Default(title: L10n.settingsCliSheetMode(), value: mode?.label.rendered() ?? "", color: mode?.danger == true ? DS.red : nil) { page = .mode })
        return rows
    }
}
