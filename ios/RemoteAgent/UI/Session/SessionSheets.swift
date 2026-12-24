// The sheets and the dialog of a session's ⋯ menu: 审批模式, 会话设置 (context,
// model and reasoning effort) and 重命名会话. Rendered from Core's
// `PBSessionViewModel.{header, actions}` and dispatched via Core semantic actions.
import RACore
import RAProto
import SwiftUI

/// 审批模式: the four modes; full access is confirmed first; only this session changes.
struct SessionModeSheet: View {
    let sessionID: String
    var startConfirm = false
    let onClose: () -> Void
    @Environment(AccountContext.self) private var context
    @State private var confirmFull = false
    @State private var initialSucceededSeq: UInt64?

    private var vm: PBSessionViewModel? { context.core.sessions[sessionID] }
    private var actions: PBSessionActionsView { vm?.actions ?? PBSessionActionsView() }

    private func set(_ mode: PBApprovalMode) {
        if initialSucceededSeq == nil { initialSucceededSeq = actions.setMode.succeededSeq }
        Task {
            await context.coreHost.setApprovalMode(sessionID: sessionID, mode: mode)
        }
    }

    var body: some View {
        let choices = actions.modeChoices
        let cmd = actions.setMode
        // One view and not a `Group`: what is put on a group goes on each of its parts.
        VStack(alignment: .leading, spacing: 0) {
            SheetHead(L10n.modesTitle())
            if actions.hasModeTerminalNotice {
                Text(actions.modeTerminalNotice.rendered()).font(.footnote).ink(DS.ink2).padding(.horizontal, DS.Space.sheetText).padding(.bottom, 8)
            }
            SheetGroup {
                ForEach(Array(choices.enumerated()), id: \.offset) { i, choice in
                    ListItem(
                        choice.label.rendered(),
                        desc: choice.note.rendered(),
                        checked: choice.selected,
                        enabled: choice.enabled,
                        danger: choice.danger,
                        last: i == choices.count - 1,
                        onTap: choice.enabled
                            ? {
                                if choice.confirmRequired {
                                    confirmFull = true
                                } else {
                                    set(choice.mode)
                                }
                            }
                            : nil
                    )
                }
            }
            if actions.hasModeFooterText {
                Hint(actions.modeFooterText.rendered())
            }
            if actions.hasModeErrorText {
                Hint(actions.modeErrorText.rendered(), color: DS.red)
            }
        }
        .confirm(
            isPresented: $confirmFull, title: L10n.modesFullTitle(), text: L10n.modesFullCurrentNote(),
            confirm: L10n.modesSwitch(), danger: true
        ) {
            set(.fullAccess)
        }
        .onAppear {
            if initialSucceededSeq == nil { initialSucceededSeq = cmd.succeededSeq }
        }
        .onChange(of: cmd.succeededSeq) { _, newSeq in
            if shouldCloseAfterCommandSuccess(baseline: initialSucceededSeq, current: newSeq) {
                initialSucceededSeq = newSeq
                onClose()
            }
        }
        .task {
            if startConfirm && choices.first(where: { $0.mode == .fullAccess })?.enabled == true {
                confirmFull = true
            }
        }
        .debugSignal("session.mode.pick") {
            let named: [String: PBApprovalMode] = [
                "ask": .ask, "auto": .auto, "plan": .plan, "full": .fullAccess,
            ]
            if let m = named[SessionDebug.text], choices.first(where: { $0.mode == m })?.enabled == true {
                set(m)
            }
        }
    }
}

/// 会话设置: context and 压缩, the model and its reasoning effort.
struct SessionModelSheet: View {
    let sessionID: String
    var onUsage: (() -> Void)? = nil
    let onClose: () -> Void
    @Environment(AccountContext.self) private var context
    @State private var all = false
    @State private var initialModelSeq: UInt64?
    @State private var initialCompactSeq: UInt64?

    private var vm: PBSessionViewModel? { context.core.sessions[sessionID] }
    private var header: PBSessionHeaderView { vm?.header ?? PBSessionHeaderView() }
    private var actions: PBSessionActionsView { vm?.actions ?? PBSessionActionsView() }

    private func setModel(_ slug: String, _ effort: String) {
        guard actions.canSwitchModel else { return }
        if initialModelSeq == nil { initialModelSeq = actions.setModel.succeededSeq }
        Task {
            await context.coreHost.setSessionModel(sessionID: sessionID, model: slug, effort: effort)
        }
    }

    var body: some View {
        let modelCmd = actions.setModel
        let compactCmd = actions.compact
        VStack(alignment: .leading, spacing: 0) {
            SheetHead(L10n.sessionSettings())
            if header.hasContext_p {
                ContextBox(
                    percent: Int(header.contextPercent),
                    warn: header.highContextWarning,
                    detail: header.contextText.rendered(),
                    action: compactCmd.isRunning ? L10n.sessionCompacting() : L10n.sessionCompact(),
                    enabled: actions.canCompact
                ) {
                    if initialCompactSeq == nil { initialCompactSeq = compactCmd.succeededSeq }
                    Task {
                        await context.coreHost.sessionSimpleCommand(sessionID: sessionID, kind: .compact)
                    }
                }
                if actions.hasCompactNoteText {
                    Hint(actions.compactNoteText.rendered())
                }
                if actions.hasCompactErrorText {
                    Hint(actions.compactErrorText.rendered(), color: DS.red)
                }
            }
            if actions.modelSheetState == .locked {
                locked.padding(.top, header.hasContext_p ? 12 : 0)
            } else {
                if actions.hasModelsError {
                    Banner(actions.modelsError.rendered(), tone: .error, action: L10n.commonRetry()) {
                        Task { await context.coreHost.openSession(sessionID, refreshModels: true) }
                    }
                    .padding(.top, header.hasContext_p ? 12 : 0)
                }
                if actions.modelSheetState == .loading {
                    LoadingRow(L10n.sessionReadingModels())
                } else if actions.modelSheetState != .error {
                    choices
                }
            }
            if actions.hasModelFooterText {
                Hint(actions.modelFooterText.rendered())
            }
            if actions.hasModelSwitchingText {
                Hint(actions.modelSwitchingText.rendered())
            }
            if actions.hasModelErrorText {
                Hint(actions.modelErrorText.rendered(), color: DS.red)
            }
            if actions.hasUsageEntry && actions.usageEntry.visible {
                usage(actions.usageEntry)
            }
        }
        .onAppear {
            if initialModelSeq == nil { initialModelSeq = modelCmd.succeededSeq }
            if initialCompactSeq == nil { initialCompactSeq = compactCmd.succeededSeq }
        }
        .onChange(of: modelCmd.succeededSeq) { _, newSeq in
            if shouldCloseAfterCommandSuccess(baseline: initialModelSeq, current: newSeq) {
                initialModelSeq = newSeq
                onClose()
            }
        }
        .onChange(of: compactCmd.succeededSeq) { _, newSeq in
            if shouldCloseAfterCommandSuccess(baseline: initialCompactSeq, current: newSeq) {
                initialCompactSeq = newSeq
                onClose()
            }
        }
        .task {
            await context.coreHost.openSession(sessionID, refreshModels: true)
        }
    }

    /// What the session runs with where its CLI cannot change it: read, not chosen.
    private var locked: some View {
        let rows = [(L10n.modelsTitle(), actions.lockedModelLabel)]
            + (actions.hasLockedOrchestrator_p
                ? [(L10n.modelsOrchestratorPlanner(), actions.lockedOrchestratorPlanner), (L10n.modelsOrchestratorExecutor(), actions.lockedOrchestratorExecutor)]
                : [(L10n.modelsEffort(), actions.lockedEffortLabel)])
        return SheetGroup {
            ForEach(rows.indices, id: \.self) { i in
                if i > 0 { RowSeparator().padding(.horizontal, DS.Space.card) }
                GRow(rows[i].0, value: rows[i].1.rendered())
            }
        }
    }

    @ViewBuilder private var choices: some View {
        let enabled = actions.canSwitchModel
        let efforts = actions.effortChoices
        if !efforts.isEmpty {
            FieldLabel(L10n.modelsEffort())
            LevelSegments(items: efforts.map { $0.label.rendered() }, selected: efforts.firstIndex(where: \.selected), enabled: enabled) {
                setModel("", efforts[$0].id)
            }
        }
        let offered = actions.modelChoices
        let folded = actions.foldedModelChoices
        let shown = (all || folded.isEmpty) ? offered : folded
        let more = !all && actions.hasMoreModels_p
        FieldLabel(L10n.modelsTitle())
        SheetGroup {
            ForEach(Array(shown.enumerated()), id: \.element.slug) { i, m in
                ListItem(m.displayName, checked: m.selected, enabled: enabled, small: m.note.rendered(), last: i == shown.count - 1 && !more) {
                    if !m.selected { setModel(m.slug, "") }
                }
            }
            if more { AllModelsRow { all = true } }
        }
        if efforts.isEmpty, actions.hasEffortNote { Hint(actions.effortNote.rendered()) }
    }

    @ViewBuilder private func usage(_ entry: PBSessionUsageEntryView) -> some View {
        let value = entry.valueText.rendered(), foot = entry.footnote.rendered()
        SheetGroup {
            if entry.loading {
                GRow(L10n.sessionUsageEntryTitle()).trailing { Spinner(color: DS.ink2).frame(width: 15, height: 15).accessibilityLabel(L10n.commonIosLoading()) }
            } else {
                GRow(
                    L10n.sessionUsageEntryTitle(), sub: entry.subtitle.rendered(), value: value.isEmpty ? nil : value, chevron: true,
                    enabled: entry.supported && onUsage != nil, onTap: onUsage)
            }
        }
        .padding(.top, 20)
        if !foot.isEmpty { Hint(foot) }
    }
}

// MARK: Renaming

struct SessionRenameDialogState: Equatable {
    let initialTitle: String
    let limit: Int
    let canSubmit: Bool

    init(vm: PBSessionViewModel?, fallbackTitle: String) {
        let found = vm?.header.found == true
        let maxLen = Int(vm?.actions.renameMaxCodePoints ?? 0)
        let baseTitle = found
            ? vm!.header.title.rendered().trimmingCharacters(in: .whitespacesAndNewlines)
            : fallbackTitle.trimmingCharacters(in: .whitespacesAndNewlines)
        self.limit = maxLen
        self.initialTitle = titleInput(baseTitle, limit: maxLen)
        self.canSubmit = found
    }

    func filter(_ typed: String) -> String {
        let filtered = titleInput(typed, limit: limit)
        if limit > 0, filtered.count > limit {
            return String(filtered.prefix(limit))
        }
        return filtered
    }
}

private struct SessionRename: ViewModifier {
    @Binding var isPresented: Bool
    let sessionID: String
    let fallbackTitle: String
    let watchSession: Bool
    @Environment(AccountContext.self) private var context
    @State private var initialSucceededSeq: UInt64?

    func body(content: Content) -> some View {
        let vm = context.core.sessions[sessionID]
        let state = SessionRenameDialogState(vm: vm, fallbackTitle: fallbackTitle)
        let actions = vm?.actions
        let cmd = actions?.rename ?? PBCoreSessionCommandState()
        let running = cmd.isRunning
        let errorText = actions?.hasRenameErrorText == true ? actions!.renameErrorText.rendered() : ""
        content
            .inputAlert(
                isPresented: $isPresented,
                title: L10n.sessionRenameTitle(),
                initial: state.initialTitle,
                placeholder: L10n.sessionTitleLabel(),
                text: L10n.sessionAutoTitleHint(),
                limit: state.limit,
                filter: { state.filter($0) },
                debugSignal: "session.rename.save",
                debugText: { SessionDebug.text },
                running: running,
                canSubmit: state.canSubmit,
                error: errorText
            ) { title in
                if initialSucceededSeq == nil { initialSucceededSeq = cmd.succeededSeq }
                let host = context.coreHost
                let sid = sessionID
                Task { await host.renameSession(sessionID: sid, title: title) }
            }
            .task(id: isPresented && watchSession ? sessionID : "") {
                guard isPresented, watchSession, !sessionID.isEmpty else { return }
                await context.coreHost.openSession(sessionID, refreshModels: false)
                let token = await context.coreHost.acquireSessionWatch(sessionID)
                defer {
                    let host = context.coreHost
                    Task { await host.releaseSessionWatch(token) }
                }
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(3600))
                }
            }
            .onChange(of: isPresented) { _, shown in
                initialSucceededSeq = shown ? cmd.succeededSeq : nil
            }
            .onChange(of: cmd.succeededSeq) { _, newSeq in
                guard isPresented, shouldCloseAfterCommandSuccess(baseline: initialSucceededSeq, current: newSeq) else { return }
                initialSucceededSeq = newSeq
                Haptics.confirm()
                isPresented = false
            }
    }
}

extension View {
    /// 重命名会话 over this view.
    func sessionRename(
        isPresented: Binding<Bool>,
        sessionID: String,
        fallbackTitle: String = "",
        watchSession: Bool = false
    ) -> some View {
        modifier(SessionRename(
            isPresented: isPresented,
            sessionID: sessionID,
            fallbackTitle: fallbackTitle,
            watchSession: watchSession
        ))
    }
}
