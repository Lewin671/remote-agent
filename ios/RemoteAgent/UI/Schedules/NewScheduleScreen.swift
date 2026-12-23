import RACore
import RAProto
import SwiftUI

private enum NewScheduleSheet: String, Identifiable { case timing, project, mode, model, machineAll; var id: String { rawValue } }

struct NewScheduleScreen: View {
    let sessionID: String
    var onClose: (() -> Void)? = nil
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @Environment(\.page) private var page
    @State private var sheet: NewScheduleSheet?
    @State private var confirmFullAccess = false

    private var vm: PBScheduleFormViewModel { context.core.scheduleForm }
    private var formKey: String { vm.formKey }
    private func close() {
        context.dispatch { $0.schedules.scheduleFormClose = .with { $0.formKey = formKey; $0.value = true } }
        if let onClose { onClose() } else { nav.back(from: page) }
    }

    var body: some View {
        NewScheduleContent(
            vm: vm,
            onSetMessage: { t in context.dispatch { $0.schedules.scheduleFormSetMessage = .with { $0.formKey = formKey; $0.value = t } } },
            onSetTitle: { t in context.dispatch { $0.schedules.scheduleFormSetTitle = .with { $0.formKey = formKey; $0.value = t } } },
            onSetNotify: { on in context.dispatch { $0.schedules.scheduleFormSetNotify = .with { $0.formKey = formKey; $0.value = on } } },
            onSelectAgent: { ag in context.dispatch { $0.schedules.scheduleFormSelectAgent = .with { $0.formKey = formKey; $0.agent = ag } } },
            onOpenTiming: { sheet = .timing }, onOpenProject: { sheet = .project },
            onOpenMode: { sheet = .mode }, onOpenModels: { sheet = vm.machineChoices.count > 1 ? .machineAll : .model },
            onRetryMutation: { context.dispatch { $0.schedules.scheduleRetryMutation = .with { $0.formKey = formKey } } },
            onAbandonMutation: { context.dispatch { $0.schedules.scheduleAbandonMutation = .with { $0.formKey = formKey } } },
            onClose: close,
            onCreate: {
                if vm.requiresFullAccessConfirm { confirmFullAccess = true }
                else { context.dispatch { $0.schedules.scheduleFormSubmit = .with { $0.formKey = formKey; $0.value = false } } }
            }
        )
        .confirm(isPresented: $confirmFullAccess, title: vm.fullAccessConfirmTitle.rendered(),
                 text: vm.fullAccessConfirmBody.rendered(),
                 confirm: vm.fullAccessConfirmAction.rendered(), danger: true) {
            context.dispatch { $0.schedules.scheduleFormSubmit = .with { $0.formKey = formKey; $0.value = true } }
        }
        .kitSheet(item: $sheet, onDismiss: {
            // A timing left without 完成 goes back to the one in the form.
            context.dispatch { $0.schedules.scheduleFormUpdateTiming = .with { $0.formKey = formKey; $0.resetDraft = true } }
        }) { which in
            switch which {
            case .timing: ScheduleTimingSheet(onClose: { sheet = nil })
            case .project: ScheduleConfigSheet(focus: .project, showSaveButton: false, onClose: { sheet = nil })
            case .mode: ScheduleConfigSheet(focus: .mode, showSaveButton: false, onClose: { sheet = nil })
            case .model: ScheduleConfigSheet(focus: .model, showSaveButton: false, onClose: { sheet = nil })
            case .machineAll: ScheduleConfigSheet(focus: .all, showSaveButton: false, onClose: { sheet = nil })
            }
        }
        .task(id: sessionID) {
            await context.coreHost.openScheduleForm(mode: sessionID.isEmpty ? .createNew : .createForSession, sessionID: sessionID)
            #if DEBUG
            if let panel = HomeLaunch.value("-schedulePanel") {
                let kinds: [String: PBScheduleTimingKind] = ["timing-once": .once, "timing-daily": .daily, "timing-weekly": .weekly, "timing-interval": .interval]
                if let kind = kinds[panel] {
                    let key = context.core.scheduleForm.formKey
                    await context.coreHost.dispatch { @Sendable ev in ev.schedules.scheduleFormUpdateTiming = .with { $0.formKey = key; $0.kind = kind } }
                    sheet = .timing
                } else {
                    sheet = NewScheduleSheet(rawValue: panel)
                }
            }
            if URL(string: context.account.server)?.host == "127.0.0.1", let cwd = HomeLaunch.value("-scheduleCwd") {
                let targetKey = context.core.scheduleForm.formKey
                let machineID = context.core.scheduleForm.machineID.isEmpty ? (context.core.scheduleForm.machineChoices.first?.machineID ?? "") : context.core.scheduleForm.machineID
                await context.coreHost.dispatch { @Sendable ev in ev.schedules.scheduleFormSelectProject = .with { $0.formKey = targetKey; $0.projectKey = cwd; if !machineID.isEmpty { $0.machineID = machineID } } }
                if let agentStr = HomeLaunch.value("-scheduleAgent") {
                    let ag: PBAgent = agentStr == "codex" ? .codex : agentStr == "antigravity" ? .antigravity : .claude
                    await context.coreHost.dispatch { @Sendable ev in ev.schedules.scheduleFormSelectAgent = .with { $0.formKey = targetKey; $0.agent = ag } }
                }
                let m = HomeLaunch.value("-scheduleModel") ?? context.core.scheduleForm.model
                let modeStr = HomeLaunch.value("-scheduleMode")
                let modeVal: PBApprovalMode? = modeStr == "full" ? .fullAccess : modeStr == "auto" ? .auto : modeStr == "ask" ? .ask : nil
                if HomeLaunch.value("-scheduleModel") != nil || modeVal != nil {
                    await context.coreHost.dispatch { @Sendable ev in ev.schedules.scheduleFormSelectModel = .with { $0.formKey = targetKey; $0.model = m; if let modeVal { $0.mode = modeVal } } }
                }
            }
            #endif
        }
        .debugSignal("schedule.create") {
            #if DEBUG
            let targetKey = context.core.scheduleForm.formKey
            let fallbackMachine = context.core.scheduleForm.machineID.isEmpty ? (context.core.scheduleForm.machineChoices.first?.machineID ?? "") : ""
            let message = HomeLaunch.value("-scheduleMessage"), name = HomeLaunch.value("-scheduleName")
            let atTiming: (date: String, time: String, zone: String, ms: Int64)? = HomeLaunch.value("-scheduleAt").flatMap { raw in
                guard let parsed = ISO8601DateFormatter().date(from: raw) else { return nil }
                let tz = TimeZone.current, df = DateFormatter(), tf = DateFormatter()
                df.locale = Locale(identifier: "en_US_POSIX"); df.timeZone = tz; df.dateFormat = "yyyy-MM-dd"
                tf.locale = Locale(identifier: "en_US_POSIX"); tf.timeZone = tz; tf.dateFormat = "HH:mm"
                return (df.string(from: parsed), tf.string(from: parsed), tz.identifier, Int64((parsed.timeIntervalSince1970 * 1000).rounded()))
            }
            let host = context.coreHost
            Task {
                if !fallbackMachine.isEmpty { await host.dispatch { @Sendable ev in ev.schedules.scheduleFormSelectMachine = .with { $0.formKey = targetKey; $0.value = fallbackMachine } } }
                if let message { await host.dispatch { @Sendable ev in ev.schedules.scheduleFormSetMessage = .with { $0.formKey = targetKey; $0.value = message } } }
                if let name { await host.dispatch { @Sendable ev in ev.schedules.scheduleFormSetTitle = .with { $0.formKey = targetKey; $0.value = name } } }
                if let atTiming {
                    await host.dispatch { @Sendable ev in
                        ev.schedules.scheduleFormUpdateTiming = .with {
                            $0.formKey = targetKey; $0.kind = .once
                            $0.date = atTiming.date; $0.time = atTiming.time; $0.zone = atTiming.zone
                            $0.zoneValid = true; $0.atMs = atTiming.ms; $0.atDstGap = false
                            $0.apply = true
                        }
                    }
                }
                await host.dispatch { @Sendable ev in ev.schedules.scheduleFormSubmit = .with { $0.formKey = targetKey; $0.value = true } }
            }
            #endif
        }
    }
}

/// Pure presentation body for `NewScheduleScreen`, driven solely by `PBScheduleFormViewModel`.
struct NewScheduleContent: View {
    let vm: PBScheduleFormViewModel
    var onSetMessage: (String) -> Void = { _ in }
    var onSetTitle: (String) -> Void = { _ in }
    var onSetNotify: (Bool) -> Void = { _ in }
    var onSelectAgent: (PBAgent) -> Void = { _ in }
    var onOpenTiming: () -> Void = {}
    var onOpenProject: () -> Void = {}
    var onOpenMode: () -> Void = {}
    var onOpenModels: () -> Void = {}
    var onRetryMutation: () -> Void = {}
    var onAbandonMutation: () -> Void = {}
    var onClose: () -> Void = {}
    var onCreate: () -> Void = {}
    @State private var messageText = ""
    @State private var titleText = ""
    @State private var syncedFormKey = ""

    var body: some View {
        let busy = vm.mutation.busy
        Page(gray: true) {
            ScrollView {
                // The web's order: what to do, the name, the settings, then what the page has to say about them in grey words (13, `ink2`, no card).
                // GroupCard keeps its own 16 from the edge, so every card has the same margins.
                VStack(alignment: .leading, spacing: 0) {
                    ForEach(Array(vm.notices.enumerated()), id: \.offset) { _, notice in
                        if notice.severity != .info {
                            Banner(notice.text.rendered(), tone: notice.severity == .error ? .error : .warn)
                                .padding(.horizontal, 16).padding(.bottom, 12)
                        }
                    }
                    ScheduleMutationBanner(mutation: vm.mutation, onRetry: onRetryMutation, onAbandon: onAbandonMutation)
                        .padding(.horizontal, 16)
                    GroupCard {
                        // Each box says what it is in a small title above the words (as the web does); the placeholder is only a hint.
                        VStack(alignment: .leading, spacing: 4) {
                            Text(L10n.scheduleWhatShouldTheAgentDo()).font(.footnote).foregroundStyle(DS.ink2)
                            TextField("", text: $messageText, axis: .vertical)
                                .accessibilityLabel(L10n.scheduleWhatShouldTheAgentDo())
                                .lineLimit(3...8).disabled(!vm.editable || busy)
                                .onChange(of: messageText) { _, new in if new != vm.message { onSetMessage(new) } }
                        }
                        .padding(.horizontal, 16).padding(.vertical, 12)
                    }
                    if vm.messageTooLong && vm.hasMessageError { Hint(vm.messageError.rendered(), page: true).padding(.bottom, 12) }
                    GroupCard {
                        let ph = vm.hasTitlePlaceholder ? vm.titlePlaceholder.rendered() : (vm.autoTitle.isEmpty ? L10n.scheduleTaskName() : vm.autoTitle)
                        VStack(alignment: .leading, spacing: 4) {
                            Text(L10n.scheduleTaskName()).font(.footnote).foregroundStyle(DS.ink2)
                            TextField(ph, text: $titleText).disabled(!vm.editable || busy)
                                .accessibilityLabel(L10n.scheduleTaskName())
                                .onChange(of: titleText) { _, new in let f = titleInput(new); if f != new { titleText = f; return }; if f != vm.title { onSetTitle(f) } }
                        }
                        .padding(.horizontal, 16).padding(.vertical, 12)
                    }
                    GroupCard {
                        GRow(L10n.scheduleWhen(), value: vm.timingSummary.rendered(), chevron: true) { if vm.editable && !busy { onOpenTiming() } }
                        ToggleRow(L10n.scheduleNotifyOnCompletion(), isOn: Binding(get: { vm.notifyOnFinish }, set: { onSetNotify($0) })).disabled(!vm.editable || busy)
                    }
                    if vm.mode == .createNew {
                        GroupCard {
                            GRow(L10n.scheduleProject(), value: vm.hasProject_p ? vm.projectName.rendered() : L10n.newSessionIosChooseProject(), chevron: true) {
                                if vm.editable && !busy { onOpenProject() }
                            }
                            if vm.hasProject_p {
                                ScheduleAgentRow(availableAgents: vm.availableAgents, selected: vm.agent, enabled: vm.editable && !busy, onSelect: onSelectAgent)
                                GRow(L10n.newSessionPermissions(), value: vm.hasApprovalModeLabel ? vm.approvalModeLabel.rendered() : L10n.newSessionFollowCli(),
                                     chevron: true, valueColor: vm.approvalModeIsDanger ? DS.red : nil) { if vm.editable && !busy { onOpenMode() } }
                                let modelSub = vm.orchestratorSummary.isEmpty ? vm.effortLabel : vm.orchestratorSummary
                                let modelValue = [vm.machineChoices.count > 1 ? vm.machineName : "", vm.hasModelLabel ? vm.modelLabel.rendered() : "", modelSub]
                                    .filter { !$0.isEmpty }.joined(separator: " · ")
                                GRow(vm.machineChoices.count > 1 ? L10n.scheduleComputerAndModel() : L10n.modelsTitle(), value: modelValue, chevron: true) {
                                    if vm.editable && !busy { onOpenModels() }
                                }
                            }
                        }
                    }
                    if vm.hasLocationText { Hint(vm.locationText.rendered(), page: true) }
                    ForEach(Array(vm.notices.enumerated()), id: \.offset) { _, notice in
                        if notice.severity == .info { Hint(notice.text.rendered(), page: true) }
                    }
                }.padding(.vertical, 12)
            }
        }
        .navigationTitle(L10n.homeNewSchedule())
        .navigationBarTitleDisplayMode(.inline)
        .navigationBarBackButtonHidden(true)
        .toolbar {
            ToolbarItem(placement: .topBarLeading) {
                Button(action: onClose) { Image(systemName: "xmark") }.tint(DS.ink).accessibilityLabel(L10n.commonClose())
            }
            ToolbarItem(placement: .topBarTrailing) {
                Button(action: onCreate) {
                    Text(vm.submitLabel.rendered())
                        .font(.body.weight(.semibold))
                }.buttonStyle(.borderedProminent).tint(DS.pri).foregroundStyle(DS.priInk).disabled(!vm.canSubmit)
            }
        }
        .onChange(of: vm.formKey, initial: true) { _, key in
            if !key.isEmpty && key != syncedFormKey { syncedFormKey = key; messageText = vm.message; titleText = vm.title }
        }
        .onChange(of: vm.message) { _, new in if messageText != new { messageText = new } }
        .onChange(of: vm.title) { _, new in if titleText != new { titleText = new } }
    }
}
