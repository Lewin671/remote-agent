// What a task runs with, as the settings sheets show it (项目设置, 电脑与模型, 模型): one order, one look.
import RACore
import RAProto
import SwiftUI

/// 推理强度 or the two roles of an Orchestrator, the context window, the models with 全部模型 as their last row, and
/// under them why something is not offered.
struct ModelChoices: View {
    let enabled: Bool
    /// The sheet's own title is 模型: the list says it again only to stand apart from what is over it.
    let underItsTitle: Bool
    let orchestrator: PBCoreOrchestratorPanelView?
    let effortTitle: String
    let efforts: [String]
    let selectedEffort: String
    /// Whether the standard window is chosen; nil when there is none to choose.
    var standardContext: Bool?
    let defaultLabel: String
    let defaultChecked: Bool
    let models: [PBCoreModelOptionView]
    var notes: [String] = []
    let onOpenRole: (OrchestratorRole) -> Void
    let onPick: (ModelSelectionPatch) -> Void
    @State private var all = false

    var body: some View {
        if let orchestrator {
            OrchestratorCard(orch: orchestrator, enabled: enabled, onOpenRole: onOpenRole) { onPick(ModelSelectionPatch(model: $0)) }
        } else if !efforts.isEmpty {
            FieldLabel(effortTitle)
            LevelSegments(items: efforts, selected: efforts.firstIndex(of: selectedEffort), enabled: enabled) {
                onPick(ModelSelectionPatch(effort: efforts[$0]))
            }
        }
        if let standardContext {
            FieldLabel(L10n.modelsContextWindow())
            LevelSegments(items: [L10n.modelsExtendedWindow(), L10n.modelsStandardWindow()], selected: standardContext ? 1 : 0, enabled: enabled) {
                onPick(ModelSelectionPatch(standardContext: $0 == 1))
            }
        }
        if !underItsTitle || orchestrator != nil || !efforts.isEmpty || standardContext != nil { FieldLabel(L10n.modelsTitle()) }
        let shown = all ? models : models.filter { !$0.hiddenWhenFolded }
        let more = shown.count < models.count
        SheetGroup {
            ListItem(defaultLabel, checked: defaultChecked, enabled: enabled, last: shown.isEmpty && !more) { pick("") }
            ForEach(Array(shown.enumerated()), id: \.element.slug) { i, m in
                ListItem(
                    m.displayName.isEmpty ? m.slug : m.displayName, checked: m.checked, enabled: enabled,
                    small: m.checked ? "" : m.trailingHint, last: i == shown.count - 1 && !more
                ) { pick(m.slug) }
            }
            if more { AllModelsRow { all = true } }
        }
        ForEach(notes.filter { !$0.isEmpty }, id: \.self) { Hint($0) }
    }

    private func pick(_ slug: String) {
        Haptics.selection()
        onPick(ModelSelectionPatch(model: slug))
    }
}

/// An Orchestrator's two roles as rows that open them; or, where it only comes in ready-made pairs, those.
private struct OrchestratorCard: View {
    let orch: PBCoreOrchestratorPanelView
    let enabled: Bool
    let onOpenRole: (OrchestratorRole) -> Void
    let onPreset: (String) -> Void

    var body: some View {
        switch orch.mode {
        case .dualRole:
            SheetGroup {
                role(L10n.modelsOrchestratorPlanner(), .planner)
                RowSeparator().padding(.horizontal, DS.Space.card)
                role(L10n.modelsOrchestratorExecutor(), .executor)
            }
            let note = orch.sameModelNote.rendered()
            if !note.isEmpty { Hint(note) }
        case .legacyPresets where !orch.presets.isEmpty:
            FieldLabel(L10n.modelsOrchestratorPlannerModel())
            LevelSegments(
                items: orch.presets.map { $0.shortName.isEmpty ? $0.slug : $0.shortName },
                selected: orch.presets.firstIndex { $0.slug == orch.selectedPresetSlug }, enabled: enabled
            ) { onPreset(orch.presets[$0].slug) }
        default:
            EmptyView()
        }
    }

    private func role(_ label: String, _ role: OrchestratorRole) -> some View {
        GRow(label, value: orchestratorRoleValue(orch, role), chevron: true, enabled: enabled, valueLines: 1) { onOpenRole(role) }
    }
}
