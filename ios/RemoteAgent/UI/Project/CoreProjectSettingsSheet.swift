// 项目设置 backed directly by `PBCoreNewSessionViewModel` and `PBCoreNewSessionModelPanelView`
// for ProjectScreen, NewTaskScreen, and SessionScreen.
import RACore
import RAProto
import SwiftUI

enum ProjectSettingsPage: String, Sendable {
    case main, machine, model
}

/// The sheet as it was asked for: a page to open on, and a new one each time so that nothing of the last is left.
struct ProjectSettingsRequest: Identifiable {
    let id = UUID()
    var page = ProjectSettingsPage.main
}

struct CoreProjectSettingsSheet: View {
    let open: ProjectSettingsPage
    let onClose: () -> Void
    @Environment(AccountContext.self) private var context
    @State private var page: ProjectSettingsPage
    @State private var allModels = false
    @State private var orchRole: OrchestratorRole? = nil

    init(open: ProjectSettingsPage = .main, onClose: @escaping () -> Void) {
        self.open = open
        self.onClose = onClose
        _page = State(initialValue: open)
    }

    var body: some View {
        let vm = context.core.newSession
        let panel = vm.modelPanel
        let blocked: String? = vm.prefsBlocked ? vm.prefsBlockedReason.rendered() : nil
        let hasMachines = panel.machineChoices.count > 1
        let root = open == .main && !hasMachines ? ProjectSettingsPage.model : open
        let shown = page == .main ? root : page
        let back: (() -> Void)? = shown == root ? nil : { page = .main }

        Group {
            switch shown {
            case .main:
                mainPage(vm: vm, panel: panel, blocked: blocked)
            case .machine:
                machinesPage(vm: vm, panel: panel, blocked: blocked, back: back)
            case .model:
                modelPage(vm: vm, panel: panel, blocked: blocked, back: back)
            }
        }
        .debugSignal("settings.apply") {
            var nextModel: String?
            var nextEffort: String?
            var nextStandard: Bool?
            for word in (HomeLaunch.value("-settingsEdit") ?? "").split(separator: ",") {
                switch word {
                case "standard": nextStandard = true
                default:
                    if word.hasPrefix("effort=") { nextEffort = String(word.dropFirst(7)) }
                    if word.hasPrefix("model=") { nextModel = String(word.dropFirst(6)) }
                }
            }
            context.dispatch {
                $0.navigation.newSessionSelectModel = .with {
                    if let nextModel { $0.model = nextModel }
                    if let nextEffort { $0.effort = nextEffort }
                    if let nextStandard { $0.standardContext = nextStandard }
                }
            }
            onClose()
        }
    }

    @ViewBuilder private func mainPage(
        vm: PBCoreNewSessionViewModel,
        panel: PBCoreNewSessionModelPanelView,
        blocked: String?
    ) -> some View {
        SheetHead(L10n.projectsIosSettings(), action: L10n.commonDone(), onAction: onClose)
        if let blocked { Banner(blocked).padding(.bottom, 10) }
        if !vm.settled { Hint(L10n.newSessionReadingPrevious()) }
        saveErrorBanner(vm: vm)
        agentSelector(vm: vm, editable: blocked == nil && vm.settled)
        let sub = vm.orchestratorSummary.isEmpty ? vm.effortLabel : vm.orchestratorSummary
        let modelValue = sub.isEmpty
            ? vm.modelLabel.rendered()
            : "\(vm.modelLabel.rendered()) · \(sub)"
        SheetGroup(inset: 0) {
            if panel.machineChoices.count > 1 {
                GRow(L10n.commonMachine(), value: vm.machineName, chevron: true) { page = .machine }
                RowSeparator().padding(.leading, 14)
            }
            GRow(L10n.modelsTitle(), value: modelValue, chevron: true) { page = .model }
        }
    }

    @ViewBuilder private func machinesPage(
        vm: PBCoreNewSessionViewModel,
        panel: PBCoreNewSessionModelPanelView,
        blocked: String?,
        back: (() -> Void)?
    ) -> some View {
        SheetHead(
            L10n.commonMachine(),
            action: L10n.commonDone(),
            onAction: onClose,
            onBack: back
        )
        if let blocked { Banner(blocked).padding(.bottom, 10) }
        ScrollView {
            SheetGroup {
                ForEach(Array(panel.machineChoices.enumerated()), id: \.element.machineID) { idx, choice in
                    let note = choice.note.rendered()
                    ListItem(
                        choice.name,
                        desc: note.isEmpty ? nil : note,
                        checked: choice.selected,
                        enabled: choice.online && blocked == nil && vm.settled,
                        small: choice.disambiguator.isEmpty ? nil : choice.disambiguator,
                        last: idx == panel.machineChoices.count - 1
                    ) {
                        Haptics.selection()
                        context.dispatch { $0.navigation.newSessionSelectMachine.machineID = choice.machineID }
                        if let back { back() } else { onClose() }
                    }
                }
            }
        }
    }

    @ViewBuilder private func modelPage(
        vm: PBCoreNewSessionViewModel,
        panel: PBCoreNewSessionModelPanelView,
        blocked: String?,
        back: (() -> Void)?
    ) -> some View {
        let controlsDisabled = !panel.panelEnabled || blocked != nil
        if let activeRole = orchRole, panel.hasOrchestrator, panel.orchestrator.mode == .dualRole {
            SheetHead(
                "Orchestrator",
                action: L10n.commonDone(),
                onAction: onClose,
                onBack: { orchRole = nil }
            )
            if let blocked { Banner(blocked).padding(.bottom, 10) }
            saveErrorBanner(vm: vm)
            ScrollView {
                OrchestratorRoleEditorView(
                    orch: panel.orchestrator,
                    role: activeRole,
                    onRoleChange: { orchRole = $0 },
                    enabled: !controlsDisabled
                ) { patch in
                    dispatchModelPatch(patch)
                }
                .padding(.bottom, 8)
            }
        } else {
            SheetHead(
                L10n.modelsTitle(),
                action: L10n.commonDone(),
                onAction: onClose,
                onBack: back
            )
            if let blocked { Banner(blocked).padding(.bottom, 10) }
            saveErrorBanner(vm: vm)
            if back == nil {
                agentSelector(vm: vm, editable: blocked == nil && vm.settled)
            }
            let errText = panel.modelsError.rendered()
            if !errText.isEmpty {
                Banner(
                    errText,
                    tone: .warn,
                    action: L10n.commonRetry(),
                    onAction: { context.dispatch { $0.navigation.newSessionRetryModels.projectKey = vm.projectKey } }
                )
            }
            if panel.panelState == .loading {
                LoadingRow(panel.loadingText.rendered(), inset: 0)
            } else if panel.panelState != .error {
                ScrollView {
                    VStack(alignment: .leading, spacing: 8) {
                        if panel.hasOrchestrator {
                            OrchestratorControlsView(
                                orch: panel.orchestrator,
                                enabled: !controlsDisabled,
                                onOpenRole: { role in orchRole = role },
                                onSelectPreset: { slug in pickModel(slug: slug) }
                            )
                        } else if panel.hasEffortNote {
                            Text(panel.effortNote.rendered())
                                .font(.footnote)
                                .ink(DS.ink2)
                        } else if !panel.effortChoices.isEmpty {
                            FieldLabel(panel.effortTitle.rendered())
                            HStack(spacing: 8) {
                                ForEach(panel.effortChoices, id: \.self) { effort in
                                    Button {
                                        Haptics.selection()
                                        context.dispatch {
                                            $0.navigation.newSessionSelectModel = .with {
                                                $0.effort = effort
                                            }
                                        }
                                    } label: {
                                        Text(effort)
                                            .font(.subheadline)
                                            .padding(.horizontal, 12)
                                            .padding(.vertical, 6)
                                            .foregroundStyle(effort == panel.selectedEffort ? DS.ink : DS.ink2)
                                            .background(effort == panel.selectedEffort ? DS.segOn : DS.soft, in: Capsule())
                                    }
                                    .buttonStyle(.plain)
                                }
                            }
                        }
                        if panel.supportsContextWindow {
                            let note = panel.contextNote.rendered()
                            if panel.contextFixed {
                                if !note.isEmpty { Text(note).font(.footnote).ink(DS.ink2) }
                            } else {
                                FieldLabel(L10n.modelsContextWindow())
                                HStack(spacing: 8) {
                                    ForEach([false, true], id: \.self) { std in
                                        Button {
                                            Haptics.selection()
                                            context.dispatch {
                                                $0.navigation.newSessionSelectModel = .with {
                                                    $0.standardContext = std
                                                }
                                            }
                                        } label: {
                                            Text(std ? L10n.modelsStandardWindow() : L10n.modelsExtendedWindow())
                                                .font(.subheadline)
                                                .padding(.horizontal, 12)
                                                .padding(.vertical, 6)
                                                .foregroundStyle(panel.standardContext == std ? DS.ink : DS.ink2)
                                                .background(panel.standardContext == std ? DS.segOn : DS.soft, in: Capsule())
                                        }
                                        .buttonStyle(.plain)
                                    }
                                }
                            }
                        }
                        modelRow(panel.defaultModelLabel.rendered(), checked: panel.defaultModelChecked) {
                            pickModel(slug: "")
                        }
                        let shown = allModels ? panel.models : panel.models.filter { !$0.hiddenWhenFolded }
                        ForEach(shown, id: \.slug) { m in
                            modelRow(m.displayName.isEmpty ? m.slug : m.displayName, checked: m.checked, trailingHint: m.trailingHint) {
                                pickModel(slug: m.slug)
                            }
                        }
                        if !allModels && shown.count < panel.models.count {
                            LinkButton(L10n.modelsAll(), chevron: true) { allModels = true }
                        }
                    }
                    .disabled(controlsDisabled)
                }
            }
        }
    }

    @ViewBuilder private func saveErrorBanner(vm: PBCoreNewSessionViewModel) -> some View {
        if let err = vm.notices.first(where: { $0.kind == .configSaveError }) {
            let text = err.text.rendered()
            if !text.isEmpty {
                let act = err.actionLabel.rendered()
                Banner(
                    text,
                    tone: .warn,
                    action: act.isEmpty ? nil : act,
                    onAction: act.isEmpty ? nil : {
                        context.dispatch { $0.navigation.newSessionRetrySaveConfig.projectKey = vm.projectKey }
                    }
                )
                .padding(.bottom, 10)
            }
        }
    }

    @ViewBuilder private func agentSelector(vm: PBCoreNewSessionViewModel, editable: Bool) -> some View {
        if vm.availableAgents.count > 1 {
            Picker(
                L10n.newSessionCliPickerLabel(),
                selection: Binding(
                    get: { vm.config.agent },
                    set: { next in
                        guard next != vm.config.agent else { return }
                        Haptics.selection()
                        allModels = false
                        orchRole = nil
                        context.dispatch { $0.navigation.newSessionSelectAgent.agent = next }
                    }
                )
            ) {
                ForEach(vm.availableAgents, id: \.agent.rawValue) { opt in
                    Text(opt.displayName.isEmpty ? agentName(opt.agent) : opt.displayName)
                        .tag(opt.agent)
                }
            }
            .pickerStyle(.segmented)
            .disabled(!editable)
            .padding(.bottom, 10)
        }
    }

    private func pickModel(slug: String) {
        Haptics.selection()
        context.dispatch {
            $0.navigation.newSessionSelectModel = .with {
                $0.model = slug
            }
        }
    }

    private func dispatchModelPatch(_ patch: ModelSelectionPatch) {
        context.dispatch {
            $0.navigation.newSessionSelectModel = .with {
                if let m = patch.model { $0.model = m }
                if let e = patch.effort { $0.effort = e }
                if let s = patch.standardContext { $0.standardContext = s }
                if let pm = patch.orchestratorPlannerModel { $0.orchestratorPlannerModel = pm }
                if let pe = patch.orchestratorPlannerEffort { $0.orchestratorPlannerEffort = pe }
                if let em = patch.orchestratorExecutorModel { $0.orchestratorExecutorModel = em }
                if let ee = patch.orchestratorExecutorEffort { $0.orchestratorExecutorEffort = ee }
            }
        }
    }

    private func modelRow(_ title: String, checked: Bool, trailingHint: String = "", action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack(spacing: 8) {
                Text(title).lineLimit(1).ink(DS.ink)
                Spacer(minLength: 8)
                if checked {
                    Image(systemName: "checkmark").foregroundStyle(DS.link)
                } else if !trailingHint.isEmpty {
                    Text(trailingHint).font(.caption).ink(DS.ink2).lineLimit(1).truncationMode(.tail)
                }
            }
            .frame(height: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(checked ? .isSelected : [])
    }
}
