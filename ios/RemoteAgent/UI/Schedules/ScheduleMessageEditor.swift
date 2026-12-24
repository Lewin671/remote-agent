import RACore
import RAProto
import SwiftUI

struct ScheduleMessageEditor: View {
    let onClose: () -> Void
    @Environment(AccountContext.self) private var context
    var body: some View {
        let vm = context.core.scheduleForm
        ScheduleMessageEditorContent(
            vm: vm,
            onSetMessage: { text in context.dispatch { $0.schedules.scheduleFormSetMessage = .with { $0.formKey = vm.formKey; $0.value = text } } },
            onSave: { context.dispatch { $0.schedules.scheduleFormSubmit = .with { $0.formKey = vm.formKey; $0.value = false } } },
            onRetryMutation: { context.dispatch { $0.schedules.scheduleRetryMutation = .with { $0.formKey = vm.formKey } } },
            onAbandonMutation: { context.dispatch { $0.schedules.scheduleAbandonMutation = .with { $0.formKey = vm.formKey } } },
            onClose: { context.dispatch { $0.schedules.scheduleFormClose = .with { $0.formKey = vm.formKey; $0.value = true } }; onClose() }
        )
    }
}

/// Measures the unabridged text at the same width and Dynamic Type size.
struct ScheduleMessageText: View {
    let text: String
    @State private var expanded = false
    @State private var long = false

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            FoldingText(text: text, open: expanded, long: $long).font(.body).ink(DS.ink)
                .frame(maxWidth: .infinity, alignment: .leading)
                .textSelection(.enabled)
            if long {
                Button { expanded.toggle() } label: {
                    ArrowText(expanded ? L10n.markdownCollapse() : L10n.markdownExpand(), color: DS.link, style: .footnote.weight(.semibold), direction: expanded ? .up : .down)
                        .frame(minHeight: 44)
                }.buttonStyle(PressStyle())
            }
        }
        .onChange(of: text) { _, _ in expanded = false }
        .debugSignal("schedule.description.toggle") { expanded.toggle() }
    }
}

struct ScheduleMessageEditorContent: View {
    let vm: PBScheduleFormViewModel
    let onSetMessage: (String) -> Void
    let onSave: () -> Void
    let onRetryMutation: () -> Void
    let onAbandonMutation: () -> Void
    let onClose: () -> Void

    @State private var text = ""
    @State private var capturedFormKey = ""
    @FocusState private var focused: Bool
    @State private var discard = false

    var body: some View {
        let busy = vm.mutation.busy
        NavigationStack {
            VStack(alignment: .leading, spacing: 0) {
                TextEditor(text: $text).font(.body).ink(DS.ink).scrollContentBackground(.hidden)
                    // The editor keeps 5 at either side of its words itself, which puts them 24 in.
                    .contentMargins(.horizontal, 19, for: .scrollContent).contentMargins(.top, 8, for: .scrollContent).focused($focused)
                    .disabled(busy || !vm.editable)
                    .onChange(of: text) { _, new in if new != vm.message { onSetMessage(new) } }
                    .pageScroll {
                        ScheduleMutationBanner(mutation: vm.mutation, onRetry: onRetryMutation, onAbandon: onAbandonMutation)
                            .padding(.horizontal, 16).padding(.top, 8)
                    }
                if vm.messageTooLong && vm.hasMessageError { Prose(vm.messageError.rendered(), color: DS.red) }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background { Wall(.read) }
            .navigationBarTitleDisplayMode(.inline)
            .toolbarBackground(.hidden, for: .navigationBar)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) { Button(L10n.commonCancel()) { if vm.hasUnsavedChanges_p || text != vm.message { discard = true } else { onClose() } }.tint(DS.link).disabled(busy) }
                ToolbarItem(placement: .principal) { Text(L10n.scheduleWhatShouldTheAgentDo()).font(.headline).ink(DS.ink) }
                ToolbarItem(placement: .topBarTrailing) { Button(vm.submitLabel.rendered(), action: onSave).tint(DS.link).disabled(!vm.canSubmit) }
            }
            .confirmDiscard(isPresented: $discard, onConfirm: onClose)
            .onChange(of: vm.formKey, initial: true) { _, key in
                if !key.isEmpty && key != capturedFormKey { capturedFormKey = key; text = vm.message }
            }
            // The message comes a moment after the page, and what is still disabled takes no focus.
            .task(id: vm.editable) { if vm.editable { focused = true } }
        }
    }
}
