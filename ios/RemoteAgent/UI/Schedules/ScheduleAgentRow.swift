import RACore
import RAProto
import SwiftUI

/// The CLI, picked where it stands: shared by a new task and by where an existing one runs. A computer with only one names it.
struct ScheduleAgentRow: View {
    let availableAgents: [PBCoreAgentOptionView]
    let selected: PBAgent
    var enabled = true
    let onSelect: (PBAgent) -> Void

    var body: some View {
        if availableAgents.count > 1 {
            SegRow(L10n.newSessionCliPickerLabel(), availableAgents.map(\.displayName), selected: Binding(
                get: { availableAgents.firstIndex { $0.agent == selected } ?? 0 },
                set: { onSelect(availableAgents[$0].agent) }
            ), enabled: enabled)
        } else if let only = availableAgents.first {
            GRow(L10n.newSessionCliPickerLabel(), value: only.displayName)
        }
    }
}
