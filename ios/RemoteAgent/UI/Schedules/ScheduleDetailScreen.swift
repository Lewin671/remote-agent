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
    @Environment(\.horizontalSizeClass) private var sizeClass
    @State private var editor: ScheduleDetailEditor?
    @State private var delete = false
    @State private var menu = false
    @State private var headingGone = false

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
        let barTitle = displayed.found ? displayed.title : L10n.scheduleIosTaskDetails()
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
            onRename: { openEdit(.rename, mode: .editRename) },
            headingGone: $headingGone
        )
        .navigationTitle(barTitle)
        .navigationBarTitleDisplayMode(.inline)
        .toolbarBackground(.hidden, for: .navigationBar)
        .toolbar {
            ToolbarItem(placement: .principal) {
                if sizeClass == .regular { ScheduleWideBarTitle(vm: displayed) } else { BarTitle(title: barTitle, shown: headingGone || !displayed.found) }
            }
            if displayed.found {
                ToolbarItem(placement: .topBarTrailing) {
                    MoreButton(action: { menu = true })
                }
            }
        }
        .menuSheet(isPresented: $menu, groups: menuGroups(displayed)) {
            if displayed.found {
                VStack(alignment: .leading, spacing: 4) {
                    Text(displayed.title).font(.body.weight(.semibold)).ink(DS.ink)
                    Text(displayed.menuSubtitle.rendered()).font(.footnote).ink(DS.ink2)
                }
            }
        }
        .kitSheet(item: Binding(get: { (editor == .timing || editor == .target || editor == .mode) ? editor : nil }, set: { if $0 == nil { editor = nil } }),
                  onDismiss: { closeForm(form.formKey) }) { which in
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
            if let panel = HomeLaunch.value("-schedulePanel") {
                // The form opens on the task, so the task has to be there first.
                for _ in 0..<50 where !context.core.scheduleDetail.found { try? await Task.sleep(for: .milliseconds(100)) }
                switch panel {
                case "editor": openEdit(.message, mode: .editMessage)
                case "target": openEdit(.target, mode: .editTarget)
                case "mode": openEdit(.mode, mode: .editMode)
                default: if panel.hasPrefix("timing-") { openEdit(.timing, mode: .editTiming) }
                }
            }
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
    var headingGone: Binding<Bool> = .constant(false)
    @Environment(\.horizontalSizeClass) private var sizeClass
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        Page(gray: true) {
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
            .pageScroll { connectionBar() }
        }
    }

    @ViewBuilder private var taskBody: some View {
        let a = vm.actions
        let wide = sizeClass == .regular
        VStack(alignment: .leading, spacing: 0) {
            if !wide {
                phoneDetailHeading
            }
            if vm.hasMachineError {
                GroupBanner(vm.machineError.rendered(), tone: .error, action: vm.canRetryMachineList ? L10n.commonRetry() : nil,
                            onAction: vm.canRetryMachineList ? onRetryMachine : nil)
            }
            if vm.readOnly && vm.hasReadOnlyNotice { GroupBanner(vm.readOnlyNotice.rendered()) }
            ScheduleMutationBanner(mutation: vm.mutation, onRetry: onRetryMutation, onAbandon: onAbandonMutation)
                .padding(.horizontal, 16).padding(.bottom, 12)
            if vm.attention.show {
                let recover = vm.attention.showPrimaryAction ? vm.attention.primaryActionLabel.rendered() : nil
                let enableCli = vm.attention.showEnableCliAction ? L10n.scheduleEnableCli() : nil
                let openCli = { onEnableCli(vm.attention.disabledAgent) }
                ScheduleRecoveryNotice(
                    text: vm.attention.message.rendered(),
                    action: recover ?? enableCli, enabled: recover == nil || vm.attention.primaryActionEnabled,
                    onAction: recover == nil ? openCli : onRecover,
                    second: recover == nil ? nil : enableCli, onSecond: openCli
                )
            }
            if vm.activeRun.hasActive_p {
                HStack(spacing: 8) {
                    StatusMark(vm.activeRun.waiting ? .waiting : .running)
                    Text(vm.activeRun.statusText.rendered())
                        .scaledFont(14, relativeTo: .subheadline)
                        .ink(DS.ink)
                        .lineLimit(typeSize.isAccessibilitySize ? nil : 2)
                    Spacer(minLength: 0)
                    if vm.activeRun.canOpenSession && !vm.activeRun.sessionID.isEmpty {
                        ScheduleConversationLink { onOpenSession(vm.activeRun.sessionID, vm.activeRun.runID, vm.activeRun.firstSeq) }
                    }
                }
                .frame(minHeight: 24)
                .padding(.horizontal, 16).padding(.vertical, 14)
                .background { PageCardGround() }
                .padding(.horizontal, 16).padding(.bottom, 12)
            }
            if vm.resultCard.hasResult_p {
                GroupLabel(vm.latestResultTitle.rendered(), action: vm.resultCard.hasNewerResult_p ? L10n.homeNewResults() : nil, onAction: onShowLatestResult)
                ScheduleResultCard(card: vm.resultCard) {
                    onOpenSession(vm.resultCard.sessionID, vm.resultCard.runID, vm.resultCard.firstSeq)
                }
                .id(vm.resultCard.runID)
            }
            if !vm.earlierGroups.isEmpty || vm.emptyHistory {
                GroupLabel(vm.earlierTitle.rendered(), trailing: vm.earlierCountText.rendered())
                if vm.emptyHistory {
                    Text(vm.emptyHistoryText.rendered()).scaledFont(15, relativeTo: .subheadline).ink(DS.ink2)
                        .padding(.horizontal, DS.Space.page).padding(.top, 4).padding(.bottom, 12)
                } else {
                    historySection
                }
            }
            GroupLabel(L10n.scheduleWhatShouldTheAgentDo(), action: L10n.toolsIosEdit(), actionEnabled: a.canEditDefinition, onAction: onEditMessage)
            GroupCard {
                ScheduleMessageText(text: vm.message)
                    .padding(.horizontal, 16)
                    .padding(.vertical, 14)
            }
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
            let takeover = vm.takeover.hasTakeover_p ? vm.takeover.label.rendered() : ""
            GroupNote([
                vm.hasCreationFooter ? keepDateAndTimeTogether(vm.creationFooter.rendered()) : "",
                vm.takeover.sessionID.isEmpty ? takeover : "",
            ])
            if !takeover.isEmpty && !vm.takeover.sessionID.isEmpty {
                TextAction(takeover) { onOpenSession(vm.takeover.sessionID, "", 0) }
                    .padding(.horizontal, DS.Space.page).padding(.top, -14).padding(.bottom, 16)
            }
        }
    }

    private var phoneDetailHeading: some View {
        VStack(alignment: .leading, spacing: 4) {
            markedTitle(vm.title, repeats: vm.repeats, mark: .subheadline.weight(.semibold), color: DS.ink2)
                .scaledFont(23, weight: .bold, relativeTo: .title2)
                .foregroundStyle(DS.ink)
                .lineLimit(typeSize.isAccessibilitySize ? nil : 2)
                .multilineTextAlignment(.leading)
                .accessibilityLabel(vm.repeats ? [vm.title, L10n.scheduleRepeats()].joined(separator: L10n.commonIosSpokenSeparator()) : vm.title)
                .accessibilityAddTraits(.isHeader)
            scheduleDetailSubtitleText(vm: vm)
                .scaledFont(14.5, relativeTo: .subheadline)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, DS.Space.page)
        .padding(.top, 8)
        .padding(.bottom, 10)
        .pageHeading(gone: headingGone)
    }

    /// Plain-text rows directly on the wall on both phone and wide:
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
                                Text(group.foldedTitle.rendered()).scaledFont(14.5, relativeTo: .subheadline).ink(DS.ink2)
                                if group.hasFoldedSummary {
                                    Text(group.foldedSummary.rendered()).scaledFont(13.5, relativeTo: .footnote).ink(DS.ink2)
                                }
                            }
                            Spacer(minLength: 8)
                            Arrow(DS.ink3, direction: group.expanded ? .up : .down)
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
        .padding(.bottom, 8)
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
                            if run.unreadOnEntry { UnreadDot(label: L10n.scheduleUnreadOnEntry()) }
                            Text(run.timeText.rendered())
                                .scaledFont(13.5, relativeTo: .footnote)
                                .ink(DS.ink2)
                                .fixedSize()
                        }
                        Spacer(minLength: 8)
                        Text(run.summaryText.rendered())
                            .scaledFont(14.5, relativeTo: .subheadline)
                            .ink(DS.ink)
                            .lineLimit(1)
                            .multilineTextAlignment(.trailing)
                        if canOpen { Arrow(DS.ink3) }
                    }
                } else {
                    VStack(alignment: .leading, spacing: 3) {
                        HStack(spacing: 6) {
                            if run.unreadOnEntry { UnreadDot(label: L10n.scheduleUnreadOnEntry()) }
                            Text(run.timeText.rendered())
                                .scaledFont(13.5, relativeTo: .footnote)
                                .ink(DS.ink2)
                            Spacer(minLength: 8)
                            if canOpen { Arrow(DS.ink3) }
                        }
                        Text(run.summaryText.rendered())
                            .scaledFont(15, relativeTo: .subheadline)
                            .ink(DS.ink)
                            .lineLimit(typeSize.isAccessibilitySize ? nil : 2)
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

@MainActor
private func scheduleDetailSubtitleText(vm: PBScheduleDetailViewModel) -> Text {
    let lead = vm.stopped ? vm.stoppedLead.rendered() : ""
    let rest = vm.hasDetailSubtitleRest ? vm.detailSubtitleRest.rendered() : vm.subtitle.rendered()
    if !lead.isEmpty {
        let sep = rest.isEmpty ? "" : " · "
        return Text(lead).fontWeight(.semibold).foregroundStyle(DS.waitInk)
            + Text(sep + rest).foregroundStyle(DS.ink2)
    }
    return Text(rest).foregroundStyle(DS.ink2)
}

private struct ScheduleWideBarTitle: View {
    let vm: PBScheduleDetailViewModel

    var body: some View {
        let titleText = vm.found ? vm.title : L10n.scheduleIosTaskDetails()
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Text(titleText)
                .scaledFont(16, weight: .semibold, relativeTo: .headline)
                .foregroundStyle(DS.ink)
                .lineLimit(1)
            if vm.found && vm.repeats {
                Image(systemName: "repeat")
                    .scaledFont(13, weight: .semibold, relativeTo: .footnote)
                    .foregroundStyle(DS.ink2)
                    .accessibilityLabel(L10n.scheduleRepeats())
            }
            if vm.found {
                scheduleDetailSubtitleText(vm: vm)
                    .scaledFont(13, relativeTo: .footnote)
                    .lineLimit(1)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .dynamicTypeSize(...DynamicTypeSize.accessibility1)
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.isHeader)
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
            InputDialogCard(
                title: L10n.scheduleRenameTask(), note: L10n.scheduleSavingBlankUsesTheMessageSFirstSentence(),
                errorText: hasError ? L10n.commonIosSaveFailed(reason: form.mutation.error.rendered()) : ""
            ) {
                InputField(text: $value, placeholder: L10n.scheduleTaskName(), focusOnAppear: true, onSubmit: { if form.canSubmit { onSave() } })
                    .disabled(!form.editable)
                    .onChange(of: value) { _, new in
                        let s = titleInput(new)
                        if s != new { value = s; return }
                        if s != form.title { onSetTitle(s) }
                    }
            } buttons: {
                Btn(L10n.commonCancel(), enabled: !busy) { isPresented = false }
                Btn(form.submitLabel.rendered(), kind: .primary, enabled: form.canSubmit, action: onSave)
            }
        })
        .onChange(of: isPresented) { _, open in if open { value = form.title } }
    }
}

private let scheduleDateAndTimeRegex: NSRegularExpression = {
    try! NSRegularExpression(pattern: #"([0-9年月日/.,\-]+)\s+(\d{1,2}:\d{2})"#)
}()

/// Prevents line breaks inside `date HH:MM` segments in schedule creation footers: a non-breaking space between the
/// two, and word joiners inside a date like 12月14日, which a line may otherwise end in the middle of.
func keepDateAndTimeTogether(_ text: String) -> String {
    let whole = NSRange(text.startIndex..<text.endIndex, in: text)
    var out = text
    for match in scheduleDateAndTimeRegex.matches(in: text, range: whole).reversed() {
        guard let all = Range(match.range, in: text), let date = Range(match.range(at: 1), in: text), let time = Range(match.range(at: 2), in: text) else { continue }
        out.replaceSubrange(all, with: text[date].map(String.init).joined(separator: "\u{2060}") + "\u{00A0}" + text[time])
    }
    return out
}

/// Why a task stopped and what brings it back: `action` fills the card on a phone and ends its line in a wide window;
/// `second` is what may have to be done first.
struct ScheduleRecoveryNotice: View {
    let text: String
    var action: String? = nil
    var enabled = true
    var onAction: () -> Void = {}
    var second: String? = nil
    var onSecond: () -> Void = {}
    @Environment(\.horizontalSizeClass) private var sizeClass

    var body: some View {
        let wide = sizeClass == .regular
        let words = Text(text).scaledFont(14.5, relativeTo: .subheadline).ink(DS.ink).frame(maxWidth: .infinity, alignment: .leading)
        Group {
            if wide {
                HStack(spacing: 14) {
                    WaitAlertBadge()
                    words
                    if let second { TextAction(second, action: onSecond) }
                    if let action {
                        Button(action: onAction) {
                            Text(action)
                                .scaledFont(13.5, weight: .semibold, relativeTo: .footnote)
                                .foregroundStyle(DS.priInk)
                                .lineLimit(1)
                                .padding(.horizontal, 16)
                                .padding(.vertical, 6)
                                .frame(minHeight: 34)
                                .background(DS.pri, in: Capsule())
                                .frame(minHeight: DS.minHit)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(PressScale())
                        .disabled(!enabled)
                        .opacity(enabled ? 1 : 0.4)
                    }
                }
                .padding(.vertical, 12)
            } else {
                VStack(spacing: 0) {
                    HStack(alignment: .top, spacing: 11) {
                        WaitAlertBadge().padding(.top, 1)
                        words.lineSpacing(2)
                    }
                    if let action { Btn(action, kind: .primary, enabled: enabled, action: onAction).padding(.top, 12) }
                    if let second { TextAction(second, alignment: .center, action: onSecond).padding(.bottom, -10) }
                }
                .padding(.vertical, 14)
            }
        }
        .padding(.horizontal, 16)
        .background { CardGround(shape: RoundedRectangle(cornerRadius: wide ? DS.Radius.wide : DS.Radius.notice, style: .continuous)) }
        .padding(.horizontal, 16)
        .padding(.bottom, 12)
    }
}
