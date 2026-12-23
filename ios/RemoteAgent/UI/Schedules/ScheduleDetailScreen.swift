import RACore
import RAProto
import SwiftUI

private enum ScheduleDetailEditor: String, Identifiable { case message, timing, target, mode, rename; var id: String { rawValue } }

struct ScheduleDetailScreen: View {
    let machine: String
    let id: String
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @Environment(\.page) private var page
    @State private var editor: ScheduleDetailEditor?
    @State private var delete = false
    @State private var menu = false

    private var taskRef: PBScheduleTaskRef { .with { $0.machineID = machine; $0.taskID = id } }
    private func operate(_ op: PBScheduleOperationKind) {
        context.dispatch { $0.schedules.scheduleOperate = .with { $0.machineID = machine; $0.taskID = id; $0.operation = op } }
    }
    private func openEdit(_ kind: ScheduleDetailEditor, mode: PBScheduleFormMode) {
        editor = kind; Task { await context.coreHost.openScheduleForm(mode: mode, machineID: machine, taskID: id) }
    }
    private func closeForm(_ formKey: String) {
        context.dispatch { $0.schedules.scheduleFormClose = .with { $0.formKey = formKey; $0.value = true } }
    }
    private func formEditor(_ form: PBScheduleFormViewModel) -> ScheduleDetailEditor? {
        guard form.open, form.machineID == machine, form.taskID == id else { return nil }
        switch form.mode {
        case .editMessage: return .message
        case .editTiming: return .timing
        case .editTarget: return .target
        case .editMode: return .mode
        case .editRename: return .rename
        case .createNew, .createForSession, .unspecified, .UNRECOGNIZED: return nil
        }
    }
    private func openSession(_ sid: String, runID: String = "", seq: UInt64 = 0) {
        guard !sid.isEmpty else { return }
        if seq > 0 || !runID.isEmpty { context.sessionStore.jumpToScheduledRun(sid, runID: runID, seq: seq) }
        nav.open(.session(id: sid))
    }
    private func markUnreadAndBack() {
        guard nav.showing(page) else { return }
        context.dispatch { $0.schedules.scheduleMarkUnread = .with { $0.machineID = machine; $0.taskID = id; $0.value = true } }
        nav.back(from: page)
    }

    var body: some View {
        let vm = context.core.scheduleDetail, form = context.core.scheduleForm
        let displayed = (vm.machineID == machine && vm.taskID == id) ? vm : PBScheduleDetailViewModel()
        ScheduleDetailContent(
            vm: displayed, connectionBar: { ConnectionBar() },
            onRetryMachine: { context.dispatch { $0.schedules.scheduleRefresh.value = machine } },
            onRecover: { operate(.recover) },
            onEnableCli: { agent in
                nav.open(.machine(id: machine, initialCliAgent: MachineScreenContent<EmptyView>.agentSlug(agent)))
            },
            onRetryMutation: { context.dispatch { $0.schedules.scheduleRetryMutation = .with { $0.machineID = machine; $0.taskID = id } } },
            onAbandonMutation: { context.dispatch { $0.schedules.scheduleAbandonMutation = .with { $0.machineID = machine; $0.taskID = id } } },
            onShowLatestResult: { context.dispatch { $0.schedules.scheduleDetailShowLatestResult = taskRef } },
            onOpenSession: { sid, runID, seq in
                if !runID.isEmpty || seq > 0 { context.dispatch { $0.schedules.scheduleDetailOpenRun = .with { $0.machineID = machine; $0.taskID = id; $0.value = runID } } }
                openSession(sid, runID: runID, seq: seq)
            },
            onToggleQuietGroup: { key in context.dispatch { $0.schedules.scheduleDetailToggleQuietGroup = .with { $0.machineID = machine; $0.taskID = id; $0.value = key } } },
            onShowAllRuns: { context.dispatch { $0.schedules.scheduleDetailShowAllRuns = .with { $0.machineID = machine; $0.taskID = id; $0.value = true } } },
            onEditMessage: { openEdit(.message, mode: .editMessage) },
            onEditTiming: { openEdit(.timing, mode: .editTiming) },
            onSetNotify: { on in context.dispatch { $0.schedules.scheduleSetNotify = .with { $0.machineID = machine; $0.taskID = id; $0.value = on } } },
            onEditTarget: { openEdit(.target, mode: .editTarget) },
            onEditMode: { openEdit(.mode, mode: .editMode) },
            onRename: { openEdit(.rename, mode: .editRename) }
        )
        .navBar(displayed.found ? displayed.title : L10n.scheduleIosTaskDetails(),
                subtitle: displayed.found ? displayed.subtitle.rendered() : nil, onMore: displayed.found ? { menu = true } : nil)
        .menuSheet(isPresented: $menu, groups: menuGroups(displayed)) {
            if displayed.found {
                VStack(alignment: .leading, spacing: 4) {
                    Text(displayed.title).font(.body.weight(.semibold)).ink(DS.ink)
                    Text(displayed.menuSubtitle.rendered()).font(.footnote).ink(DS.ink2)
                }
            }
        }
        .kitSheet(item: Binding(get: { (editor == .timing || editor == .target || editor == .mode) ? editor : nil }, set: { if $0 == nil { editor = nil } }),
                  size: .large, onDismiss: { closeForm(form.formKey) }) { which in
            switch which {
            case .timing: ScheduleTimingSheet(onClose: { editor = nil })
            case .target: ScheduleConfigSheet(focus: .target, showSaveButton: true, onClose: { editor = nil })
            case .mode: ScheduleConfigSheet(focus: .mode, showSaveButton: true, onClose: { editor = nil })
            case .message, .rename: EmptyView()
            }
        }
        .fullScreenCover(isPresented: Binding(get: { editor == .message }, set: { if !$0 { editor = nil } }), onDismiss: { closeForm(form.formKey) }) {
            ScheduleMessageEditor(onClose: { editor = nil })
        }
        .modifier(ScheduleRenameDialog(
            isPresented: Binding(get: { editor == .rename && form.open && form.mode == .editRename }, set: { if !$0 && editor == .rename { editor = nil; closeForm(form.formKey) } }),
            form: form,
            onSetTitle: { t in context.dispatch { $0.schedules.scheduleFormSetTitle = .with { $0.formKey = form.formKey; $0.value = t } } },
            onSave: { context.dispatch { $0.schedules.scheduleFormSubmit = .with { $0.formKey = form.formKey; $0.value = false } } }
        ))
        .confirm(isPresented: $delete, title: L10n.scheduleIosDeleteThisTask(),
                 text: L10n.scheduleIosStopsFutureAutomaticRunsMessagesAlreadySentAndConversations(),
                 confirm: L10n.scheduleDelete(), danger: true) { operate(.cancel) }
        .onChange(of: formEditor(form), initial: true) { oldEditor, newEditor in
            if let newEditor {
                editor = newEditor
            } else if oldEditor != nil {
                if editor == .rename && !form.mutation.hasError { Haptics.confirm() }
                editor = nil
            }
        }
        .debugSignal("schedule.more") { menu = true }
        .debugSignal("schedule.result.latest") { context.dispatch { $0.schedules.scheduleDetailShowLatestResult = taskRef } }
        .debugSignal("schedule.mark-unread") { markUnreadAndBack() }
        .debugSignal("schedule.history.all") { context.dispatch { $0.schedules.scheduleDetailShowAllRuns = .with { $0.machineID = machine; $0.taskID = id; $0.value = true } } }
        .debugSignal("schedule.edit-message") { if displayed.found { openEdit(.message, mode: .editMessage) } }
        .debugSignal("schedule.edit-target") { if displayed.found { openEdit(.target, mode: .editTarget) } }
        .debugSignal("schedule.open-run") {
            if let r = displayed.earlierGroups.lazy.flatMap(\.runs).first(where: { $0.canOpenSession && !$0.sessionID.isEmpty }) {
                openSession(r.sessionID, runID: r.runID, seq: r.firstSeq)
            } else if displayed.resultCard.showConversationAction && !displayed.resultCard.sessionID.isEmpty {
                openSession(displayed.resultCard.sessionID, runID: displayed.resultCard.runID, seq: displayed.resultCard.firstSeq)
            }
        }
        .debugSignal("schedule.pause") { operate(.pause) }
        .debugSignal("schedule.run") { operate(.run) }
        .task(id: "\(machine)/\(id)") {
            await context.coreHost.openScheduleDetail(machineID: machine, taskID: id)
            #if DEBUG
            if HomeLaunch.value("-schedulePanel") == "editor" { openEdit(.message, mode: .editMessage) }
            else if HomeLaunch.value("-schedulePanel")?.hasPrefix("timing-") == true { openEdit(.timing, mode: .editTiming) }
            #endif
        }
        .onDisappear {
            let popped = !nav.path.contains(.schedule(machine: machine, id: id))
            Task { if popped { await context.coreHost.closeScheduleDetail(machineID: machine, taskID: id) } else { await context.coreHost.hideScheduleDetail(machineID: machine, taskID: id) } }
        }
    }

    private func menuGroups(_ vm: PBScheduleDetailViewModel) -> [[SheetAction]] {
        guard vm.found else { return [] }
        var groups: [[SheetAction]] = []
        var lastGroup: Int32?
        for item in vm.actions.menuItems {
            if lastGroup != item.group { groups.append([]); lastGroup = item.group }
            groups[groups.count - 1].append(
                SheetAction(item.label.rendered(), danger: item.kind == .delete, enabled: item.enabled, note: item.hasNoteText ? item.noteText.rendered() : "") {
                    switch item.kind {
                    case .runNow: operate(.run)
                    case .markRead: context.dispatch { $0.schedules.scheduleMarkRead = .with { $0.tasks = [taskRef] } }
                    case .markUnread: afterMenu { markUnreadAndBack() }
                    case .pause: operate(.pause)
                    case .resume: afterMenu { operate(.recover) }
                    case .delete: afterMenu { delete = true }
                    case .unspecified, .UNRECOGNIZED: break
                    }
                }
            )
        }
        return groups
    }
    private func afterMenu(_ action: @escaping @MainActor () -> Void) { Task { try? await Task.sleep(for: .milliseconds(220)); action() } }
}

/// Pure presentation body for `ScheduleDetailScreen`, driven solely by `PBScheduleDetailViewModel`.
struct ScheduleDetailContent<ConnectionView: View>: View {
    let vm: PBScheduleDetailViewModel
    @ViewBuilder var connectionBar: () -> ConnectionView
    var onRetryMachine: () -> Void = {}
    var onRecover: () -> Void = {}
    var onEnableCli: (PBAgent) -> Void = { _ in }
    var onRetryMutation: () -> Void = {}
    var onAbandonMutation: () -> Void = {}
    var onShowLatestResult: () -> Void = {}
    var onOpenSession: (String, String, UInt64) -> Void = { _, _, _ in }
    var onToggleQuietGroup: (String) -> Void = { _ in }
    var onShowAllRuns: () -> Void = {}
    var onEditMessage: () -> Void = {}
    var onEditTiming: () -> Void = {}
    var onSetNotify: (Bool) -> Void = { _ in }
    var onEditTarget: () -> Void = {}
    var onEditMode: () -> Void = {}
    var onRename: () -> Void = {}
    @Environment(\.horizontalSizeClass) private var sizeClass

    var body: some View {
        Page(gray: true) {
            VStack(spacing: 0) {
                connectionBar()
                ScrollViewReader { proxy in
                    ScrollView {
                        if vm.found { taskBody }
                        else if vm.loading { Text(L10n.scheduleIosLoadingTasks()).font(.body).ink(DS.ink2).padding(32) }
                        else {
                            VStack(spacing: 12) {
                                Text(vm.hasNotFoundText ? vm.notFoundText.rendered() : L10n.scheduleIosTaskNotFound()).font(.body).ink(DS.ink2)
                                if vm.canRetryMachineList {
                                    Btn(L10n.commonRetry(), action: onRetryMachine)
                                }
                            }
                            .padding(32)
                        }
                        Color.clear.frame(height: 1).id("schedule-detail-end")
                    }
                    .debugSignal("schedule.detail.end") { proxy.scrollTo("schedule-detail-end", anchor: .bottom) }
                }
            }
        }
    }

    @ViewBuilder private var taskBody: some View {
        let a = vm.actions
        VStack(alignment: .leading, spacing: 0) {
            if vm.hasMachineError {
                Banner(vm.machineError.rendered(), tone: .error, action: vm.canRetryMachineList ? L10n.commonRetry() : nil,
                       onAction: vm.canRetryMachineList ? onRetryMachine : nil).padding(.horizontal, 16).padding(.top, 12)
            }
            if vm.readOnly && vm.hasReadOnlyNotice { Banner(vm.readOnlyNotice.rendered()).padding(.horizontal, 16).padding(.top, 12) }
            if vm.attention.show {
                ScheduleRecoveryNotice(
                    text: vm.attention.message.rendered(),
                    recovery: vm.attention.showPrimaryAction ? vm.attention.primaryActionLabel.rendered() : nil,
                    enabled: vm.attention.primaryActionEnabled,
                    action: onRecover,
                    enableCli: vm.attention.showEnableCliAction ? L10n.scheduleEnableCli() : nil,
                    onEnableCli: { onEnableCli(vm.attention.disabledAgent) }
                )
            }
            ScheduleMutationBanner(mutation: vm.mutation, onRetry: onRetryMutation, onAbandon: onAbandonMutation).padding(.horizontal, 16).padding(.top, 12)
            if vm.resultCard.hasResult_p && vm.resultCard.hasNewerResult_p { TextAction(L10n.homeIosNewResults(), action: onShowLatestResult).padding(.horizontal, 16) }
            if vm.activeRun.hasActive_p {
                HStack(spacing: 6) {
                    SymbolImage(Mark.progress, style: .subheadline, color: DS.link)
                    Text(vm.activeRun.statusText.rendered()).font(.subheadline).ink(DS.link)
                    Spacer(minLength: 0)
                    if vm.activeRun.canOpenSession && !vm.activeRun.sessionID.isEmpty {
                        TextAction(L10n.scheduleConversation(), arrow: true) { onOpenSession(vm.activeRun.sessionID, vm.activeRun.runID, vm.activeRun.firstSeq) }
                    }
                }.padding(16).background { CardGround(shape: RoundedRectangle(cornerRadius: DS.Radius.card)) }.padding(.horizontal, 16).padding(.top, 16)
            }
            if vm.resultCard.hasResult_p {
                ScheduleResultCard(card: vm.resultCard) { onOpenSession(vm.resultCard.sessionID, vm.resultCard.runID, vm.resultCard.firstSeq) }.id(vm.resultCard.runID)
            }
            if !vm.earlierGroups.isEmpty {
                GroupLabel(L10n.scheduleEarlier(), trailing: vm.earlierCountText.rendered())
                historySection
            } else if vm.emptyHistory {
                GroupCard { GRow(vm.hasEmptyHistoryText ? vm.emptyHistoryText.rendered() : L10n.scheduleHasNotRunYet()) }.padding(.top, 16)
            }
            GroupCard {
                VStack(alignment: .leading, spacing: 0) {
                    HStack {
                        Text(L10n.scheduleWhatShouldTheAgentDo()).font(.subheadline.weight(.semibold)).ink(DS.ink); Spacer()
                        TextAction(L10n.toolsIosEdit(), enabled: a.canEditDefinition, action: onEditMessage)
                    }
                    .padding(.horizontal, 16)
                    .frame(minHeight: 46)
                    Rectangle()
                        .fill(DS.hair)
                        .frame(height: 0.5)
                        .padding(.horizontal, 16)
                        .accessibilityHidden(true)
                    ScheduleMessageText(text: vm.message).padding(16)
                }
            }.padding(.top, 16).padding(.bottom, 16)
            GroupLabel(L10n.commonSettings())
            GroupCard {
                GRow(L10n.scheduleWhen(), value: vm.timingText.rendered(), chevron: a.canEditDefinition, onTap: a.canEditDefinition ? onEditTiming : nil)
                ToggleRow(L10n.scheduleNotifyOnCompletion(), isOn: Binding(get: { vm.notifyOnFinish }, set: { onSetNotify($0) })).disabled(!a.canToggleNotify)
                if vm.hasLimits_p { GRow(L10n.sessionEnd(), value: vm.limitsText.rendered(), chevron: a.canEditDefinition, onTap: a.canEditDefinition ? onEditTiming : nil) }
                let targetEditable = vm.targetType == .newSession ? a.canEditDefinition : (vm.canOpenTargetSession && !vm.targetSessionID.isEmpty)
                GRow(vm.targetLabel.rendered(), value: vm.targetValue.rendered(), chevron: targetEditable, onTap: targetEditable ? {
                    if vm.targetType == .newSession { onEditTarget() } else { onOpenSession(vm.targetSessionID, "", 0) }
                } : nil)
                GRow(L10n.newSessionPermissions(), value: vm.permissionsText.rendered(), chevron: vm.canEditPermissions,
                     valueColor: vm.permissionsIsDanger ? DS.red : nil, onTap: vm.canEditPermissions ? onEditMode : nil)
                GRow(L10n.scheduleTaskName(), value: vm.taskName, chevron: a.canRename, valueLines: 1, onTap: a.canRename ? onRename : nil)
            }
            if vm.hasCreationFooter { Hint(keepDateAndTimeTogether(vm.creationFooter.rendered())).padding(.horizontal, DS.Space.page).padding(.bottom, 8) }
            if vm.hasRunOnceFooter { Hint(keepDateAndTimeTogether(vm.runOnceFooter.rendered())).padding(.horizontal, DS.Space.page).padding(.bottom, vm.takeover.hasTakeover_p ? 8 : 16) }
            if vm.takeover.hasTakeover_p {
                let label = vm.takeover.label.rendered()
                if !vm.takeover.sessionID.isEmpty {
                    TextAction(label) { onOpenSession(vm.takeover.sessionID, "", 0) }.padding(.horizontal, DS.Space.page).padding(.bottom, 16)
                } else {
                    Hint(label).padding(.horizontal, DS.Space.page).padding(.bottom, 16)
                }
            }
        }
    }

    /// Plain-text rows directly on the wall on both phone and wide (`answers.md` #5; `more.html` `.eli`):
    /// no card wrapper, no "已读" label, and a `7pt DS.link` dot only on unread runs.
    private var historySection: some View {
        let wide = sizeClass == .regular
        return VStack(alignment: .leading, spacing: 0) {
            ForEach(vm.earlierGroups, id: \.groupKey) { group in
                if group.foldedQuiet && group.runs.count > 1 {
                    Button {
                        onToggleQuietGroup(group.groupKey)
                    } label: {
                        HStack(spacing: 8) {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(group.foldedTitle.rendered()).font(.system(size: 14.5)).ink(DS.ink2)
                                if group.hasFoldedSummary {
                                    Text(group.foldedSummary.rendered()).font(.system(size: 13.5)).ink(DS.ink2)
                                }
                            }
                            Spacer(minLength: 8)
                            Arrow(DS.ink2, direction: group.expanded ? .up : .down)
                        }
                        .padding(.horizontal, DS.Space.page)
                        .padding(.vertical, 8)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(RowPressStyle())
                    if group.expanded {
                        ForEach(group.runs, id: \.runID) { runRow($0, wide: wide) }
                    }
                } else {
                    ForEach(group.runs, id: \.runID) { runRow($0, wide: wide) }
                }
            }
            if !vm.showAllRuns && vm.hasMoreEarlierRuns_p {
                TextAction(
                    vm.hasViewAllText ? vm.viewAllText.rendered() : L10n.scheduleViewAllRuns(count: Int(vm.totalEarlierRuns)),
                    action: onShowAllRuns
                )
                .padding(.horizontal, DS.Space.page)
                .padding(.top, 2)
            }
        }
        .padding(.bottom, 4)
    }

    private func runRow(_ run: PBScheduleRunRowView, wide: Bool) -> some View {
        let canOpen = run.canOpenSession && !run.sessionID.isEmpty
        return Button {
            if canOpen { onOpenSession(run.sessionID, run.runID, run.firstSeq) }
        } label: {
            Group {
                if wide {
                    HStack(alignment: .firstTextBaseline, spacing: 16) {
                        HStack(spacing: 6) {
                            if run.unreadOnEntry {
                                Circle()
                                    .fill(DS.link)
                                    .frame(width: 7, height: 7)
                                    .accessibilityLabel(L10n.scheduleUnreadOnEntry())
                            }
                            Text(run.timeText.rendered())
                                .font(.system(size: 13.5))
                                .ink(DS.ink2)
                                .fixedSize()
                        }
                        Spacer(minLength: 8)
                        Text(run.summaryText.rendered())
                            .font(.system(size: 14.5))
                            .ink(DS.ink)
                            .lineLimit(1)
                            .multilineTextAlignment(.trailing)
                        if canOpen { Arrow(DS.ink2) }
                    }
                } else {
                    VStack(alignment: .leading, spacing: 3) {
                        HStack(spacing: 6) {
                            if run.unreadOnEntry {
                                Circle()
                                    .fill(DS.link)
                                    .frame(width: 7, height: 7)
                                    .accessibilityLabel(L10n.scheduleUnreadOnEntry())
                            }
                            Text(run.timeText.rendered())
                                .font(.system(size: 13.5))
                                .ink(DS.ink2)
                            Spacer(minLength: 8)
                            if canOpen { Arrow(DS.ink2) }
                        }
                        Text(run.summaryText.rendered())
                            .font(.system(size: 15))
                            .ink(DS.ink)
                            .lineLimit(2)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                }
            }
            .padding(.horizontal, DS.Space.page)
            .padding(.vertical, 7)
            .contentShape(Rectangle())
        }
        .buttonStyle(RowPressStyle())
        .disabled(!canOpen)
        .accessibilityElement(children: .combine)
    }
}

private struct ScheduleRenameDialog: ViewModifier {
    @Binding var isPresented: Bool
    let form: PBScheduleFormViewModel
    let onSetTitle: (String) -> Void
    let onSave: () -> Void
    @State private var value = ""

    func body(content: Content) -> some View {
        let busy = form.mutation.busy, hasError = form.mutation.hasError
        content.modifier(OverlayCover(isPresented: $isPresented, alignment: .center, canDismiss: { !busy }) {
            DialogCard {
                Text(L10n.scheduleRenameTask()).font(.headline).ink(DS.ink).multilineTextAlignment(.center).padding(.bottom, 12).accessibilityAddTraits(.isHeader)
                InputField(text: $value, placeholder: L10n.scheduleLeaveBlankToUseTheMessageSFirstSentence(), lines: 1...1, focusOnAppear: true, onSubmit: { if form.canSubmit { onSave() } })
                    .disabled(!form.editable)
                    .onChange(of: value) { _, new in
                        let s = titleInput(new)
                        if s != new { value = s; return }
                        if s != form.title { onSetTitle(s) }
                    }
                    .padding(.bottom, 8)
                if hasError {
                    Text(L10n.commonIosSaveFailed(reason: form.mutation.error.rendered())).font(.subheadline).ink(DS.red).multilineTextAlignment(.center).padding(.bottom, 8)
                } else {
                    Text(L10n.scheduleSavingBlankUsesTheMessageSFirstSentence()).font(.subheadline).ink(DS.ink2).multilineTextAlignment(.center).padding(.bottom, 8)
                }
                Btns {
                    Btn(L10n.commonCancel(), enabled: !busy) { isPresented = false }
                    Btn(form.submitLabel.rendered(), kind: .primary, enabled: form.canSubmit, action: onSave)
                }.padding(.top, 6)
            }
        })
        .onChange(of: isPresented) { _, open in if open { value = form.title } }
    }
}

/// Prevents line breaks inside `date HH:MM` segments in schedule creation footers (`answers.md` #23).
private func keepDateAndTimeTogether(_ text: String) -> String {
    guard let regex = try? NSRegularExpression(pattern: #"(\S)\s+(\d{1,2}:\d{2})"#) else { return text }
    let range = NSRange(text.startIndex..<text.endIndex, in: text)
    return regex.stringByReplacingMatches(in: text, options: [], range: range, withTemplate: "$1\u{00A0}$2")
}

struct ScheduleRecoveryNotice: View {
    let text: String
    let recovery: String?
    let enabled: Bool
    let action: () -> Void
    var enableCli: String? = nil
    var onEnableCli: () -> Void = {}
    @Environment(\.horizontalSizeClass) private var sizeClass

    var body: some View {
        let wide = sizeClass == .regular
        let shape = RoundedRectangle(cornerRadius: wide ? DS.Radius.wide : DS.Radius.notice, style: .continuous)
        VStack(alignment: .leading, spacing: 12) {
            if wide {
                HStack(alignment: .center, spacing: 14) {
                    ZStack {
                        Circle().fill(DS.waitGradient)
                        Image(systemName: "exclamationmark").font(.system(size: 13, weight: .bold)).foregroundStyle(.white)
                    }
                    .frame(width: 28, height: 28)
                    .accessibilityHidden(true)
                    Text(text).font(.system(size: 14.5)).ink(DS.ink).frame(maxWidth: .infinity, alignment: .leading)
                    if let recovery {
                        Button(action: action) {
                            Text(recovery)
                                .font(.system(size: 13.5, weight: .semibold))
                                .foregroundStyle(DS.priInk)
                                .lineLimit(1)
                                .padding(.horizontal, 16)
                                .frame(height: 34)
                                .background(DS.pri, in: Capsule())
                                .frame(minHeight: DS.minHit)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(PressScale())
                        .disabled(!enabled)
                        .opacity(enabled ? 1 : 0.4)
                    }
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 12)
                .background { CardGround(shape: shape) }
            } else {
                VStack(alignment: .leading, spacing: 12) {
                    HStack(alignment: .top, spacing: 11) {
                        ZStack {
                            Circle().fill(DS.waitGradient)
                            Image(systemName: "exclamationmark").font(.system(size: 13, weight: .bold)).foregroundStyle(.white)
                        }
                        .frame(width: 28, height: 28)
                        .padding(.top, 1)
                        .accessibilityHidden(true)
                        Text(text)
                            .font(.system(size: 14.5))
                            .lineSpacing(2)
                            .ink(DS.ink)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                    if let recovery {
                        Button(action: action) {
                            Text(recovery)
                                .font(.system(size: 15.5, weight: .semibold))
                                .foregroundStyle(DS.priInk)
                                .frame(maxWidth: .infinity, minHeight: 44)
                                .background(DS.pri, in: Capsule())
                                .contentShape(Capsule())
                        }
                        .buttonStyle(PressScale())
                        .disabled(!enabled)
                        .opacity(enabled ? 1 : 0.4)
                    }
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 14)
                .background { CardGround(shape: shape) }
            }
            if let enableCli { Btn(enableCli, kind: recovery == nil ? .primary : .secondary, action: onEnableCli) }
        }
        .padding(.horizontal, 16)
        .padding(.top, 14)
        .padding(.bottom, 10)
    }
}
