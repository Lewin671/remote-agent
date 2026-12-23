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
        Group {
            SheetHead(L10n.modesTitle())
            if actions.hasModeTerminalNotice {
                Text(actions.modeTerminalNotice.rendered()).font(.footnote).ink(DS.ink2).padding(.horizontal, DS.Space.sheetText).padding(.bottom, 4)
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
            if actions.hasModePermissionNotice {
                Hint(actions.modePermissionNotice.rendered())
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
        Group {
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
            FieldLabel(L10n.modelsTitle())
            if actions.modelSheetState == .locked {
                SheetGroup { ListItem(actions.lockedModelLabel.rendered(), desc: L10n.sessionModelLocked(), enabled: false, last: true) }
                if actions.hasLockedOrchestrator_p {
                    FieldLabel(L10n.modelsOrchestratorPairTitle())
                    let lines = [
                        actions.hasLockedOrchestratorPlanner ? actions.lockedOrchestratorPlanner.rendered() : "",
                        actions.hasLockedOrchestratorExecutor ? actions.lockedOrchestratorExecutor.rendered() : "",
                    ].filter { !$0.isEmpty }.joined(separator: "\n")
                    SheetGroup { ListItem(lines, desc: L10n.sessionEffortLocked(), enabled: false, last: true) }
                } else {
                    FieldLabel(L10n.modelsEffort())
                    SheetGroup { ListItem(actions.lockedEffortLabel.rendered(), desc: L10n.sessionEffortLocked(), enabled: false, last: true) }
                }
            } else {
                if actions.hasModelsError {
                    Banner(actions.modelsError.rendered(), tone: .error, action: L10n.commonRetry()) {
                        Task { await context.coreHost.openSession(sessionID, refreshModels: true) }
                    }
                }
                if actions.modelSheetState == .loading {
                    LoadingRow(L10n.sessionReadingModels(), inset: 0)
                } else if actions.modelSheetState != .error {
                    list()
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
                usageEntrySection(actions.usageEntry)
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

    @ViewBuilder private func usageEntrySection(_ entry: PBSessionUsageEntryView) -> some View {
        FieldLabel(L10n.usageTitle())
        if entry.loading {
            LoadingRow(inset: 0)
        } else {
            let valueStr = entry.hasValueText ? entry.valueText.rendered() : ""
            let descStr = entry.hasSubtitle ? entry.subtitle.rendered() : ""
            SheetGroup {
                ListItem(
                    L10n.usageTitle(),
                    desc: descStr,
                    enabled: entry.supported && onUsage != nil,
                    small: valueStr.isEmpty ? nil : valueStr,
                    last: true,
                    onTap: entry.supported ? onUsage : nil
                )
            }
            if entry.hasFootnote {
                let foot = entry.footnote.rendered()
                if !foot.isEmpty { Hint(foot) }
            }
        }
    }

    @ViewBuilder private func list() -> some View {
        let enabled = actions.canSwitchModel
        let offered = actions.modelChoices
        let folded = actions.foldedModelChoices
        let shown = (all || folded.isEmpty) ? offered : folded
        let hasMore = !all && actions.hasMoreModels_p
        SheetGroup {
            ForEach(Array(shown.enumerated()), id: \.element.slug) { i, m in
                let note = m.hasNote ? m.note.rendered() : ""
                ListItem(
                    m.displayName,
                    checked: m.selected,
                    enabled: enabled,
                    small: note.isEmpty ? nil : note,
                    last: i == shown.count - 1
                ) {
                    if !m.selected {
                        setModel(m.slug, "")
                    }
                }
            }
        }
        if hasMore { TextAction(L10n.modelsAll(), style: .body, arrow: true) { all = true }.padding(.leading, DS.Space.sheetText) }
        let efforts = actions.effortChoices
        if !efforts.isEmpty {
            FieldLabel(L10n.modelsEffort())
            let labels = Dictionary(efforts.map { ($0.id, $0.label.rendered()) }, uniquingKeysWith: { first, _ in first })
            ChoiceGrid(
                efforts.map(\.id),
                selected: efforts.first(where: \.selected)?.id,
                enabled: enabled,
                label: { labels[$0] ?? $0 }
            ) { setModel("", $0) }
        } else if actions.hasEffortNote {
            FieldLabel(L10n.modelsEffort())
            Hint(actions.effortNote.rendered())
        }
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
                placeholder: L10n.sessionIosTitleField(),
                text: L10n.sessionAutoTitleHint(),
                limit: state.limit,
                lines: 1...1,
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
