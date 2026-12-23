import RACore
import RAProto
import SwiftUI
import UIKit

/// A computer's redesigned details and settings screen:
/// Header + Module 0 (`电脑状态`) + 4 core modules (`额度与用量`, `编程 CLI`, `运行与存储`, `管理`)
/// + bottom danger card (`DeviceManagementActions`).
struct MachineScreen: View {
    let id: String
    var initialDirect = false
    var initialCliAgent: String? = nil
    @Environment(AppModel.self) private var model
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav

    var body: some View {
        let host = context.coreHost
        let watchKey = "\(id):\(model.foreground)"
        let current = context.core.machineSettings
        let online = current.machineID == id ? current.online : false
        let actionSeq = current.machineID == id ? current.management.action.succeededSeq : 0
        let settingsKey = "\(id):\(online):\(current.appOnline)"
        contentView
            .onDeviceActionSucceeded(id: id, seq: actionSeq) { nav.back() }
            .task(id: settingsKey) { await host.openMachineSettings(machineID: id) }
            .task(id: watchKey) {
                guard model.foreground else { return }
                let token = await host.acquireMachineStatusWatch(id, mode: .overview)
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(3600))
                }
                await host.releaseMachineStatusWatch(token)
            }
    }

    private var contentView: some View {
        let current = context.core.machineSettings
        let vm = current.machineID == id ? current : PBMachineSettingsViewModel()
        let host = context.coreHost
        let refreshAction: (@MainActor @Sendable () async -> Void)? = if vm.editable {
            { @Sendable in await host.openMachineSettings(machineID: id) }
        } else {
            nil
        }
        return MachineScreenContent<DeviceManagementActions>(
            vm: vm,
            initialDirect: initialDirect,
            initialCliAgent: initialCliAgent,
            directDiagnostics: context.core.directDiagnostics,
            onOpenStatus: { nav.open(.machineStatus(id: id)) },
            onOpenQuota: { nav.open(.quota(machine: id)) },
            onOpenUsage: { nav.open(.usage(machine: id)) },
            onOpenStorage: { nav.open(.machineStorage(id: id)) },
            onOpenProjects: { nav.open(.machineProjects(id: id)) },
            onToggleDirect: { enabled in
                context.dispatch {
                    $0.settings.updateDirectPreference = .with {
                        $0.machineID = id
                        $0.enabled = enabled
                    }
                }
            },
            onRetryDirect: { Task { await host.retryDirectNow(machineID: id) } },
            onOpenDirectDiag: { context.watchDirectDiagnostics(machineID: id, open: true) },
            onCloseDirectDiag: { context.watchDirectDiagnostics(machineID: id, open: false) },
            onRetrySettings: { Task { await host.openMachineSettings(machineID: id) } },
            onRefresh: refreshAction,
            onSelectAgent: { agent in
                context.dispatch {
                    $0.settings.machineSettingsSelectAgent = .with {
                        $0.machineID = id
                        $0.agent = agent
                    }
                }
            },
            onToggleAgent: { agent, enabled in
                context.dispatch {
                    $0.settings.toggleMachineAgent = .with {
                        $0.machineID = id
                        $0.agent = agent
                        $0.enabled = enabled
                    }
                }
            },
            onUpdateAgentDefaults: { agent, modelID, effort, mode in
                context.dispatch {
                    $0.settings.updateMachineAgentDefaults = .with {
                        $0.machineID = id
                        $0.agent = agent
                        if let modelID { $0.model = modelID }
                        if let effort { $0.effort = effort }
                        if let mode { $0.mode = mode }
                    }
                }
            },
            onUpdateAgentOrchestrator: { agent, patch in
                context.dispatch {
                    $0.settings.updateMachineAgentDefaults = .with {
                        $0.machineID = id
                        $0.agent = agent
                        if let m = patch.model { $0.model = m }
                        if let e = patch.effort { $0.effort = e }
                        if let pm = patch.orchestratorPlannerModel { $0.orchestratorPlannerModel = pm }
                        if let pe = patch.orchestratorPlannerEffort { $0.orchestratorPlannerEffort = pe }
                        if let em = patch.orchestratorExecutorModel { $0.orchestratorExecutorModel = em }
                        if let ee = patch.orchestratorExecutorEffort { $0.orchestratorExecutorEffort = ee }
                    }
                }
            },
            onUpdateDaemonSettings: { timeoutSeconds, idleCloseMinutes, imageQuotaBytes, cleanImages in
                context.dispatch {
                    $0.settings.updateMachineDaemonSettings = .with {
                        $0.machineID = id
                        if let timeoutSeconds { $0.approvalTimeoutSeconds = timeoutSeconds }
                        if let idleCloseMinutes { $0.idleCloseMinutes = idleCloseMinutes }
                        if let imageQuotaBytes { $0.imageUploadQuotaBytes = imageQuotaBytes }
                        $0.cleanImages = cleanImages
                    }
                }
            },
            managementSection: { DeviceManagementActions(id: id, machine: true) }
        )
    }
}

/// Pure presentation body for `PBMachineSettingsViewModel`, usable directly by golden snapshot tests.
struct MachineScreenContent<Management: View>: View {
    let vm: PBMachineSettingsViewModel
    var initialDirect = false
    var initialCliAgent: String? = nil
    var directDiagnostics = PBDirectDiagnosticsViewModel()
    let onOpenStatus: () -> Void
    let onOpenQuota: () -> Void
    var onOpenUsage: () -> Void = {}
    var onOpenStorage: () -> Void = {}
    var onOpenProjects: () -> Void = {}
    let onToggleDirect: (Bool) -> Void
    let onRetryDirect: () -> Void
    var onOpenDirectDiag: () -> Void = {}
    var onCloseDirectDiag: () -> Void = {}
    let onRetrySettings: () -> Void
    let onRefresh: (@MainActor @Sendable () async -> Void)?
    let onSelectAgent: (PBAgent) -> Void
    var onToggleAgent: (PBAgent, Bool) -> Void = { _, _ in }
    let onUpdateAgentDefaults: (PBAgent, _ model: String?, _ effort: String?, _ mode: PBApprovalMode?) -> Void
    var onUpdateAgentOrchestrator: (PBAgent, ModelSelectionPatch) -> Void = { _, _ in }
    let onUpdateDaemonSettings: (_ timeoutSeconds: Int32?, _ idleCloseMinutes: Int32?, _ imageQuotaBytes: Int64?, _ cleanImages: Bool) -> Void
    @ViewBuilder let managementSection: () -> Management

    @Environment(\.dynamicTypeSize) private var typeSize
    @State private var cliSheetAgent: CliSheetAgent?
    @State private var directSheetOpen = false
    @State private var daemonPick: DaemonPick?
    @State private var handledInitialDeepLink = false

    private struct CliSheetAgent: Identifiable, Hashable {
        let agent: PBAgent
        var id: Int { agent.rawValue }
    }

    private enum DaemonPick: Identifiable, Hashable {
        case timeout, idleClose
        var id: String {
            switch self {
            case .timeout: "timeout"
            case .idleClose: "idle-close"
            }
        }
    }

    var body: some View {
        let title = vm.found ? vm.name.or(vm.machineID) : L10n.settingsComputer()
        let subtitle: String? = if vm.found {
            vm.headerSubtitle.rendered().or(vm.online ? L10n.commonIosOnline() : L10n.commonIosOffline())
        } else {
            nil
        }
        let dotColor: Color? = if vm.found {
            vm.headerDot.color ?? (vm.online ? DS.green : DS.ink3)
        } else {
            nil
        }

        SettingsPage(refresh: onRefresh) {
            if vm.found {
                details(vm)
            } else {
                let done = vm.management.action.succeededText.rendered()
                if !done.isEmpty {
                    GroupBanner(done)
                } else {
                    let missing = vm.offlineOrMismatchBanner.rendered()
                    if !missing.isEmpty { PageNote(missing) }
                }
            }
        }
        .navBar(title, subtitle: subtitle, dot: dotColor)
        .onChange(of: vm.found, initial: true) { _, found in
            tryConsumeInitialDeepLink(found: found, cliVersions: vm.cliVersions)
        }
        .onChange(of: vm.cliVersions.count, initial: true) { _, _ in
            tryConsumeInitialDeepLink(found: vm.found, cliVersions: vm.cliVersions)
        }
        .sheet(item: $cliSheetAgent) { item in
            CliSettingsSheet(
                vm: vm,
                agent: item.agent,
                onSelectAgent: onSelectAgent,
                onToggleAgent: onToggleAgent,
                onUpdateDefaults: onUpdateAgentDefaults,
                onUpdateOrchestrator: onUpdateAgentOrchestrator,
                onRetrySettings: onRetrySettings,
                onClose: { cliSheetAgent = nil }
            )
        }
        .sheet(isPresented: $directSheetOpen) {
            DirectSettingsSheet(
                machineID: vm.machineID,
                view: vm.connection,
                diag: directDiagnostics,
                onToggle: onToggleDirect,
                onRetry: onRetryDirect,
                onOpenDiag: onOpenDirectDiag,
                onCloseDiag: onCloseDirectDiag,
                onClose: { directSheetOpen = false }
            )
        }
        .kitSheet(item: $daemonPick) { pick in
            daemonPickerSheet(pick)
        }
        .debugSignal("machine.timeout") {
            let choices = vm.approvalTimeoutChoices
            guard !choices.isEmpty else { return }
            let idx = choices.firstIndex(where: \.selected) ?? -1
            let next = choices[(idx + 1) % choices.count]
            onUpdateDaemonSettings(next.seconds, nil, nil, false)
        }
    }

    private func tryConsumeInitialDeepLink(found: Bool, cliVersions: [PBCliVersionView]) {
        guard found, !handledInitialDeepLink else { return }
        if initialDirect {
            if vm.member && vm.hasConnection && vm.connection.toggleVisible {
                handledInitialDeepLink = true
                directSheetOpen = true
            }
            return
        }
        if let target = Self.parseAgentSlug(initialCliAgent) {
            guard !cliVersions.isEmpty else { return }
            handledInitialDeepLink = true
            if cliVersions.contains(where: { $0.agent == target }) {
                onSelectAgent(target)
                cliSheetAgent = CliSheetAgent(agent: target)
            }
            return
        }
        handledInitialDeepLink = true
    }

    static func parseAgentSlug(_ slug: String?) -> PBAgent? {
        guard let slug = slug?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(), !slug.isEmpty else {
            return nil
        }
        switch slug {
        case "codex": return .codex
        case "claude", "claude_code", "claudecode": return .claude
        case "antigravity": return .antigravity
        default:
            if let raw = Int(slug), let agent = PBAgent(rawValue: raw), agent != .unspecified {
                return agent
            }
            return nil
        }
    }

    static func agentSlug(_ agent: PBAgent) -> String? {
        switch agent {
        case .codex: "codex"
        case .claude: "claude"
        case .antigravity: "antigravity"
        default: nil
        }
    }

    // MARK: Sections

    @ViewBuilder private func details(_ vm: PBMachineSettingsViewModel) -> some View {
        let name = vm.name.or(vm.machineID)
        let removed = vm.removedBanner.rendered()
        let banner = vm.offlineOrMismatchBanner.rendered()
        if !removed.isEmpty {
            GroupBanner(removed, tone: .error)
        } else if !banner.isEmpty {
            GroupBanner(banner, tone: vm.protocolMismatch != 0 ? .warn : .plain)
        }

        // Module 0: 电脑状态 overview card
        if vm.showStatusEntry {
            let cardOnline = vm.online && vm.member && vm.protocolMismatch == 0
            MachineRingsCard(
                rings: vm.statusRings,
                online: cardOnline,
                showHeader: true,
                statusDot: vm.statusCardDot,
                statusBadge: vm.statusCardBadge.rendered(),
                statusWarn: vm.statusCardWarn,
                onOpen: onOpenStatus
            )
        }

        // Module 1: 额度与用量
        quotaAndUsageModule(vm)

        // Module 2: 编程 CLI
        codingCliModule(vm)

        // Module 3: 运行与存储
        runtimeAndStorageModule(vm, name: name)

        // Module 4: 管理 + Bottom Danger
        managementModule(vm)
        managementSection()
    }

    @ViewBuilder private func quotaAndUsageModule(_ vm: PBMachineSettingsViewModel) -> some View {
        if !vm.quotaRows.isEmpty || vm.showUsageEntry {
            GroupLabel(L10n.settingsSectionQuotaAndUsage())
            GroupCard(separatorLeading: 46) {
                ForEach(Array(vm.quotaRows.enumerated()), id: \.offset) { _, sec in
                    quotaRow(sec)
                }
                if vm.showUsageEntry {
                    GRow(
                        L10n.settingsUsageAndSpeed(),
                        value: usageEntrySummary(vm),
                        chevron: true,
                        valueLines: 1
                    ) {
                        onOpenUsage()
                    }
                    .lead {
                        SymbolImage("speedometer", size: 20, color: DS.ink2)
                            .frame(width: 22, alignment: .center)
                    }
                }
            }
        }
    }

    @ViewBuilder private func quotaRow(_ sec: PBQuotaCliSection) -> some View {
        let rem = sec.summaryPrimaryText.rendered()
        let win = sec.summaryWindowText.rendered()
        let warn = sec.summaryPrimaryWarn

        if !rem.isEmpty && !win.isEmpty {
            GRow(sec.agentName, value: "· " + win, chevron: true, valueLines: 1) {
                onOpenQuota()
            }
            .lead {
                AgentMark(sec.agent, style: .body, named: true)
                    .frame(width: 22, alignment: .center)
            }
            .valueLead {
                Text(rem)
                    .font(.subheadline)
                    .fontWeight(warn ? .semibold : .regular)
                    .ink(warn ? DS.waitInk : DS.ink2)
                    .lineLimit(typeSize.isAccessibilitySize ? nil : 1)
            }
        } else {
            GRow(
                sec.agentName,
                value: rem,
                chevron: true,
                valueColor: (!rem.isEmpty && warn) ? DS.waitInk : DS.ink2,
                valueLines: 1
            ) {
                onOpenQuota()
            }
            .lead {
                AgentMark(sec.agent, style: .body, named: true)
                    .frame(width: 22, alignment: .center)
            }
        }
    }

    private func usageEntrySummary(_ vm: PBMachineSettingsViewModel) -> String {
        vm.usageSummaryText.rendered().or(vm.usageEmptyText.rendered()).or(L10n.settingsUsageSummaryEmpty())
    }

    @ViewBuilder private func codingCliModule(_ vm: PBMachineSettingsViewModel) -> some View {
        if !vm.cliVersions.isEmpty {
            GroupLabel(L10n.settingsSectionCodingClis())
            let conflictBanner = vm.cliSwitchesConflictBanner.rendered()
            if !conflictBanner.isEmpty {
                GroupBanner(conflictBanner, tone: .warn)
            }
            let disabledReason = vm.cliSwitchesDisabledReason.rendered()
            if !disabledReason.isEmpty {
                GroupBanner(disabledReason, tone: .warn)
            }

            GroupCard(separatorLeading: 46) {
                ForEach(Array(vm.cliVersions.enumerated()), id: \.offset) { _, a in
                    cliRow(a)
                }
            }

            let switchesFooter = vm.cliSwitchesFooter.rendered()
            if !switchesFooter.isEmpty {
                GroupNote(switchesFooter)
            }
        }
    }

    @ViewBuilder private func cliRow(_ a: PBCliVersionView) -> some View {
        let unverifiedWord = L10n.settingsCliUnverifiedShort()
        let modelLabel = a.defaultModelLabel.rendered()
        let modeLabel = a.defaultModeLabel.rendered()
        let disabledLabel = a.disabledLabel.rendered().or(L10n.settingsCliDisabled())

        let (leadValue, trailingValue, trailingColor): (String?, String?, Color) = {
            if !a.enabled {
                return (nil, disabledLabel, DS.ink2)
            }
            if !modelLabel.isEmpty && !modeLabel.isEmpty {
                // The dot goes with the model: the gap to the mode is the row's own, the same on both sides of it.
                return (modelLabel + " ·", modeLabel, a.defaultModeDanger ? DS.red : DS.ink2)
            }
            if !modeLabel.isEmpty {
                return (nil, modeLabel, a.defaultModeDanger ? DS.red : DS.ink2)
            }
            return (nil, modelLabel.isEmpty ? nil : modelLabel, DS.ink2)
        }()

        GRow(
            a.name.or(agentName(a.agent)),
            value: trailingValue,
            chevron: true,
            valueColor: trailingColor,
            valueLines: 1
        ) {
            onSelectAgent(a.agent)
            cliSheetAgent = CliSheetAgent(agent: a.agent)
        }
        .lead {
            AgentMark(a.agent, style: .body, named: true)
                .frame(width: 22, alignment: .center)
                .opacity(a.enabled ? 1 : 0.45)
        }
        .subView {
            if !a.verified {
                // No version read: only the unverified word, not "· unknown".
                let verSuffix = a.version.isEmpty ? "" : " · " + a.version
                let line = Text(unverifiedWord).foregroundStyle(DS.ink2).fontWeight(.semibold)
                    + Text(verSuffix).foregroundStyle(DS.ink2)
                line
            }
        }
        .valueLead {
            if let leadValue {
                Text(leadValue)
                    .font(.subheadline)
                    .foregroundStyle(DS.ink2)
                    .lineLimit(1)
                    .truncationMode(.tail)
            }
        }
    }

    @ViewBuilder private func runtimeAndStorageModule(_ vm: PBMachineSettingsViewModel, name: String) -> some View {
        let busy = vm.savePending || !vm.editable
        let readError = vm.settingsError.rendered()
        let saveErr = vm.saveError.rendered()
        let showDirect = vm.member && vm.hasConnection && vm.connection.toggleVisible
        let showStorage = vm.hasAttachmentStorage
        let showDaemonPickers = vm.editable && !vm.settingsLoading && !vm.approvalTimeoutChoices.isEmpty

        if showDirect || showStorage || vm.editable || !vm.online || vm.unlinked {
            GroupLabel(L10n.settingsSectionRuntimeAndStorage())
            GroupCard {
                if showDirect {
                    let sub = vm.connection.rowSubtitleText.rendered()
                    GRow(
                        L10n.transportDirect(),
                        sub: sub.isEmpty ? nil : sub,
                        value: vm.connection.rowValueText.rendered(),
                        chevron: true,
                        valueLines: 1
                    ) {
                        directSheetOpen = true
                    }
                    .valueLead {
                        if vm.connection.rowSpinning {
                            ProgressView().controlSize(.small)
                        } else {
                            machineStatusDotView(vm.connection.rowDot, size: 8)
                        }
                    }
                }
                if showDaemonPickers {
                    let timeoutValue = vm.approvalTimeoutChoices.first(where: \.selected)?.label.rendered()
                        ?? L10n.quotaMin(count: Int(vm.selectedApprovalTimeoutSeconds / 60))
                    let idleValue = vm.idleCloseChoices.first(where: \.selected)?.label.rendered() ?? ""
                    GRow(L10n.settingsApprovalTimeout(), value: timeoutValue, chevron: true, enabled: !busy) {
                        daemonPick = .timeout
                    }
                    GRow(L10n.settingsIdleCloseShort(), value: idleValue, chevron: true, enabled: !busy) {
                        daemonPick = .idleClose
                    }
                }
                if showStorage {
                    let s = vm.attachmentStorage
                    GRow(
                        L10n.settingsAttachmentStorage(),
                        value: s.summaryText.rendered().or("—"),
                        chevron: true,
                        valueColor: (s.loaded && s.summaryWarn) ? DS.waitInk : DS.ink2,
                        valueLines: 1
                    ) {
                        onOpenStorage()
                    }
                }
            }

            if !vm.editable {
                if vm.protocolMismatch == 0 && !vm.online {
                    GroupNote(L10n.settingsIosIsOfflineConnectToReadAndEditNewSession(value: name))
                } else if vm.protocolMismatch == 0 && vm.unlinked {
                    GroupNote(L10n.settingsIosConnectToTheServerToReadAndEditNew())
                }
            } else if vm.settingsLoading {
                LoadingRow(inset: 30).padding(.bottom, 4)
            } else {
                if vm.savePending {
                    LoadingRow(L10n.settingsIosSaving(), inset: 30).padding(.bottom, 4)
                }
                if vm.saveUnknown && !saveErr.isEmpty {
                    GroupBanner(
                        saveErr,
                        tone: .warn,
                        action: L10n.settingsIosReload(),
                        onAction: onRetrySettings
                    )
                } else if !saveErr.isEmpty {
                    GroupBanner(saveErr, tone: .error)
                }
                if !readError.isEmpty {
                    GroupBanner(readError, tone: .error, action: L10n.commonRetry(), onAction: onRetrySettings)
                }
            }
        }
    }

    @ViewBuilder private func managementModule(_ vm: PBMachineSettingsViewModel) -> some View {
        let rawCount = vm.projectCountText.rendered()
        let countNum = Int(vm.projectCount)
        let showProjects = countNum > 0 || !rawCount.isEmpty
        let projectCount = rawCount.or("\(countNum)")
        let shortIdText = vm.shortID

        GroupLabel(L10n.settingsSectionManagement())
        GroupCard {
            if showProjects {
                GRow(L10n.settingsProjectsRow(), value: projectCount, chevron: true, valueLines: 1) {
                    onOpenProjects()
                }
            }
            GRow(L10n.settingsDeviceId()) {}
                .trailing {
                    Text(shortIdText)
                        .font(.subheadline.monospaced())
                        .foregroundStyle(DS.ink2)
                }
                .contextMenu {
                    Button(L10n.settingsIosCopyDeviceId()) {
                        UIPasteboard.general.string = vm.machineID
                    }
                }
        }
    }

    @ViewBuilder private func daemonPickerSheet(_ pick: DaemonPick) -> some View {
        switch pick {
        case .timeout:
            SheetHead(L10n.settingsApprovalTimeout())
            SheetGroup {
                ForEach(Array(vm.approvalTimeoutChoices.enumerated()), id: \.offset) { idx, c in
                    ListItem(
                        c.label.rendered(),
                        checked: c.selected,
                        last: idx == vm.approvalTimeoutChoices.count - 1
                    ) {
                        daemonPick = nil
                        onUpdateDaemonSettings(c.seconds, nil, nil, false)
                    }
                }
            }
            Hint(L10n.settingsTimeoutFooter())

        case .idleClose:
            SheetHead(L10n.settingsIdleCloseShort())
            SheetGroup {
                ForEach(Array(vm.idleCloseChoices.enumerated()), id: \.offset) { idx, c in
                    ListItem(
                        c.label.rendered(),
                        checked: c.selected,
                        last: idx == vm.idleCloseChoices.count - 1
                    ) {
                        daemonPick = nil
                        onUpdateDaemonSettings(nil, c.minutes, nil, false)
                    }
                }
            }
            Hint(L10n.settingsIosSessionsEndAutomaticallyAfterThisMuchInactivityNotRunning())
        }
    }
}

// MARK: - CLI Settings Sheet

private struct CliSettingsSheet: View {
    let vm: PBMachineSettingsViewModel
    let agent: PBAgent
    let onSelectAgent: (PBAgent) -> Void
    let onToggleAgent: (PBAgent, Bool) -> Void
    let onUpdateDefaults: (PBAgent, String?, String?, PBApprovalMode?) -> Void
    var onUpdateOrchestrator: (PBAgent, ModelSelectionPatch) -> Void = { _, _ in }
    let onRetrySettings: () -> Void
    let onClose: () -> Void

    @Environment(\.horizontalSizeClass) private var sizeClass
    @State private var subpage: Subpage = .root
    @State private var orchRole: OrchestratorRole = .planner

    private enum Subpage: Equatable {
        case root, model, effort, mode, orchRole, orchPreset
    }

    private var cli: PBCliVersionView? {
        vm.cliVersions.first { $0.agent == agent }
    }

    private var defaultsView: PBMachineAgentDefaultsView? {
        if let cli, cli.hasDefaults {
            return cli.defaults
        }
        if vm.hasAgentDefaults && vm.agentDefaults.agent == agent {
            return vm.agentDefaults
        }
        return nil
    }

    var body: some View {
        let name = cli?.name.or(agentName(agent)) ?? agentName(agent)
        let busy = vm.savePending || !vm.editable
        ScrollView {
            VStack(alignment: .leading, spacing: 0) {
                if subpage == .root {
                    SheetHead(name, action: L10n.commonDone(), onAction: onClose).padding(.horizontal, 16)
                    rootBody(cli: cli, busy: busy)
                } else {
                    VStack(alignment: .leading, spacing: 0) { choices(name: name, busy: busy) }.padding(.horizontal, 16)
                }
            }
            // The cards, labels and notes of the first page keep their own distance from the sides.
            .padding(.top, 26).padding(.bottom, 24)
        }
        .scrollBounceBehavior(.basedOnSize)
        .sheetSurface()
        .tint(DS.link)
        .adaptiveModalPresentation(sizeClass: sizeClass)
        .onAppear { onSelectAgent(agent) }
    }

    @ViewBuilder private func choices(name: String, busy: Bool) -> some View {
        switch subpage {
        case .root:
            EmptyView()
        case .model:
            SheetHead(L10n.settingsIosDefaultModelForNewSessions(value: name), onBack: { subpage = .root })
            modelPicker
        case .effort:
            SheetHead(L10n.modelsEffort(), onBack: { subpage = .root })
            effortPicker
        case .mode:
            SheetHead(L10n.settingsDefaultApprovalMode(), onBack: { subpage = .root })
            modePicker
        case .orchRole:
            SheetHead("Orchestrator", action: L10n.commonDone(), onAction: onClose, onBack: { subpage = .root })
            orchRolePicker(busy: busy)
        case .orchPreset:
            SheetHead(L10n.modelsOrchestratorPlannerModel(), onBack: { subpage = .root })
            orchPresetPicker
        }
    }

    @ViewBuilder private func rootBody(cli: PBCliVersionView?, busy: Bool) -> some View {
        let ver = cli?.version.or(L10n.settingsIosUnknown()) ?? L10n.settingsIosUnknown()
        let verified = cli?.verified ?? true
        let enabled = cli?.enabled ?? true
        let locked = cli?.lockedLastEnabled ?? false
        let saving = cli?.saving ?? false
        let showSwitch = cli?.showToggle ?? false
        let canToggle = cli?.canToggle ?? false
        let conflictBanner = vm.cliSwitchesConflictBanner.rendered()
        let disabledReason = vm.cliSwitchesDisabledReason.rendered()
        let switchesFooter = vm.cliSwitchesFooter.rendered()
        let readError = vm.settingsError.rendered()

        if showSwitch && !conflictBanner.isEmpty {
            GroupBanner(conflictBanner, tone: .warn)
        }
        if showSwitch && !disabledReason.isEmpty {
            GroupBanner(disabledReason, tone: .warn)
        }

        GroupCard {
            if showSwitch {
                HStack(spacing: 10) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(L10n.settingsCliEnableOnComputer())
                            .font(.body)
                            .foregroundStyle(DS.ink)
                        if locked {
                            Text(L10n.settingsCliSwitchesKeepOne())
                                .font(.footnote)
                                .foregroundStyle(DS.ink2)
                        }
                    }
                    Spacer(minLength: 8)
                    if saving {
                        ProgressView().controlSize(.small)
                    }
                    Toggle("", isOn: Binding(
                        get: { enabled },
                        set: { onToggleAgent(agent, $0) }
                    ))
                    .labelsHidden()
                    .tint(locked ? DS.green.opacity(0.4) : DS.green)
                    .disabled(!canToggle)
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 10)
                .frame(minHeight: DS.minHit)
            }

            GRow(L10n.settingsCliInstalledVersion(), value: ver)
                .valueLead {
                    if !verified {
                        Text(L10n.settingsCliUnverifiedBadge())
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(DS.waitInk)
                            .padding(.trailing, 2)
                    }
                }
        }

        if !verified {
            GroupNote(L10n.settingsIosForUnverifiedVersionsRunRemoteAgentDoctorOnThe())
        }
        if showSwitch && !switchesFooter.isEmpty {
            GroupNote(switchesFooter)
        }

        if !enabled {
            GroupNote(L10n.settingsCliDisabledExplanation())
        } else if let d = defaultsView, cli?.hasDefaults != false {
            let modelValue = d.selectedModelLabel.rendered().or(d.selectedModel).or(L10n.modelsDefault())
            let selectedEffort = d.effortChoices.first(where: \.selected)
            let effortValue = selectedEffort?.label.rendered().or(d.selectedEffort) ?? d.selectedEffort.or(L10n.modelsDefault())
            let modeValue = d.modeChoices.first(where: \.selected)?.label.rendered() ?? ""

            GroupLabel(L10n.settingsNewProjectDefaults())
            GroupCard {
                GRow(L10n.settingsCliSheetModel(), value: modelValue, chevron: true, enabled: !busy) {
                    subpage = .model
                }
                if d.hasOrchestrator {
                    let orch = d.orchestrator
                    if orch.mode == .dualRole {
                        let plannerVal = orchestratorRoleValue(
                            shortName: orch.plannerShortName,
                            displayName: orch.plannerDisplayName,
                            model: orch.plannerModel,
                            effort: orch.plannerEffort
                        )
                        let executorVal = orchestratorRoleValue(
                            shortName: orch.executorShortName,
                            displayName: orch.executorDisplayName,
                            model: orch.executorModel,
                            effort: orch.executorEffort
                        )
                        GRow(L10n.modelsOrchestratorPlannerModel(), value: plannerVal, chevron: true, enabled: !busy) {
                            orchRole = .planner
                            subpage = .orchRole
                        }
                        GRow(L10n.modelsOrchestratorExecutorModel(), value: executorVal, chevron: true, enabled: !busy) {
                            orchRole = .executor
                            subpage = .orchRole
                        }
                    } else if orch.mode == .legacyPresets && !orch.presets.isEmpty {
                        let selPreset = orch.presets.first(where: \.checked)?.shortName
                            ?? orch.presets.first?.shortName ?? ""
                        GRow(L10n.modelsOrchestratorPlannerModel(), value: selPreset, chevron: true, enabled: !busy) {
                            subpage = .orchPreset
                        }
                    }
                } else if d.effortChoices.count > 1 {
                    GRow(L10n.settingsCliSheetEffort(), value: effortValue, chevron: true, enabled: !busy) {
                        subpage = .effort
                    }
                }
                GRow(
                    L10n.settingsCliSheetMode(),
                    value: modeValue,
                    chevron: true,
                    enabled: !busy,
                    valueColor: d.selectedMode == .fullAccess ? DS.red : nil
                ) {
                    subpage = .mode
                }
            }
            if d.hasOrchestrator {
                if d.orchestrator.mode == .dualRole && d.orchestrator.hasSameModelNote {
                    let note = d.orchestrator.sameModelNote.rendered()
                    if !note.isEmpty { GroupNote(note) }
                } else if d.orchestrator.mode == .fixed && d.orchestrator.hasFixedNote {
                    let note = d.orchestrator.fixedNote.rendered()
                    if !note.isEmpty { GroupNote(note) }
                }
            }
            GroupNote(L10n.settingsCliNewProjectDefaultsFooter())
        } else if !readError.isEmpty {
            GroupBanner(readError, tone: .error, action: L10n.commonRetry(), onAction: onRetrySettings)
        }
    }

    @ViewBuilder private var modelPicker: some View {
        if let d = defaultsView {
            SheetGroup {
                ForEach(Array(d.modelChoices.enumerated()), id: \.offset) { idx, c in
                    ListItem(
                        c.label.rendered().or(c.id),
                        checked: c.selected,
                        small: c.desc.isEmpty ? nil : c.desc,
                        last: idx == d.modelChoices.count - 1
                    ) {
                        onUpdateDefaults(agent, c.id, nil, nil)
                        subpage = .root
                    }
                }
            }
            let footer = d.footerText.rendered()
            if !footer.isEmpty { Hint(footer) }
        }
    }

    @ViewBuilder private var effortPicker: some View {
        if let d = defaultsView {
            SheetGroup {
                ForEach(Array(d.effortChoices.enumerated()), id: \.offset) { idx, c in
                    ListItem(
                        c.label.rendered().or(c.id),
                        checked: c.selected,
                        last: idx == d.effortChoices.count - 1
                    ) {
                        onUpdateDefaults(agent, nil, c.id, nil)
                        subpage = .root
                    }
                }
            }
        }
    }

    @ViewBuilder private var modePicker: some View {
        if let d = defaultsView {
            SheetGroup {
                ForEach(Array(d.modeChoices.enumerated()), id: \.offset) { idx, c in
                    let disabledReason = c.disabledReason.rendered()
                    ListItem(
                        c.label.rendered(),
                        checked: c.selected,
                        enabled: !c.disabled,
                        danger: c.danger,
                        small: disabledReason.isEmpty ? nil : disabledReason,
                        last: idx == d.modeChoices.count - 1
                    ) {
                        onUpdateDefaults(agent, nil, nil, c.mode)
                        subpage = .root
                    }
                }
            }
            let notice = d.autoUnavailableNotice.rendered()
            if !notice.isEmpty { Hint(notice) }
        }
    }

    @ViewBuilder private func orchRolePicker(busy: Bool) -> some View {
        if let d = defaultsView, d.hasOrchestrator, d.orchestrator.mode == .dualRole {
            OrchestratorRoleEditorView(
                orch: d.orchestrator,
                role: orchRole,
                onRoleChange: { orchRole = $0 },
                enabled: !busy
            ) { patch in
                onUpdateOrchestrator(agent, patch)
            }
        }
    }

    @ViewBuilder private var orchPresetPicker: some View {
        if let d = defaultsView, d.hasOrchestrator {
            SheetGroup {
                ForEach(Array(d.orchestrator.presets.enumerated()), id: \.element.slug) { idx, p in
                    ListItem(
                        p.shortName.isEmpty ? p.slug : p.shortName,
                        checked: p.checked,
                        last: idx == d.orchestrator.presets.count - 1
                    ) {
                        onUpdateDefaults(agent, p.slug, nil, nil)
                        subpage = .root
                    }
                }
            }
        }
    }
}

// MARK: - Unified Direct Connection Sheet

private struct DirectSettingsSheet: View {
    let machineID: String
    let view: PBConnectionGroupView
    let diag: PBDirectDiagnosticsViewModel
    let onToggle: (Bool) -> Void
    let onRetry: () -> Void
    let onOpenDiag: () -> Void
    let onCloseDiag: () -> Void
    let onClose: () -> Void

    @Environment(\.horizontalSizeClass) private var sizeClass
    @State private var copied = false

    var body: some View {
        let supported = view.toggleVisible
        let status = view.statusText.rendered()
        let detail = view.detailText.rendered()
        let metric = view.metricText.rendered()
        let matchingDiag = diag.machineID.isEmpty || diag.machineID == machineID
        let prefError = matchingDiag ? diag.prefError.rendered() : ""
        let explanation = matchingDiag ? diag.bodyText.rendered() : ""
        let footer = (matchingDiag && diag.hasEffectiveFooterText ? diag.effectiveFooterText : view.footerText).rendered()

        ScrollView {
            VStack(alignment: .leading, spacing: 0) {
                SheetHead(L10n.transportDirect(), action: L10n.commonDone(), onAction: onClose).padding(.horizontal, 16)

                if !prefError.isEmpty {
                    GroupBanner(prefError, tone: .error)
                }

                GroupCard {
                    ToggleRow(
                        L10n.transportRowAllowDirect(),
                        isOn: Binding(
                            get: { supported && view.toggleChecked },
                            set: { onToggle($0) }
                        )
                    )
                    .disabled(!view.toggleEnabled)
                    .opacity(supported ? 1 : 0.4)

                    if view.showStatus {
                        DirectStatusRow(stage: view.stage, tone: view.tone, status: status, detail: detail, metric: metric)
                    }
                }

                if matchingDiag && diag.showDiagnostics {
                    GroupLabel(L10n.transportDiagSectionAuto())
                    if !explanation.isEmpty {
                        Text(explanation)
                            .font(.subheadline)
                            .foregroundStyle(DS.ink2)
                            .padding(.horizontal, DS.Space.page)
                            .padding(.bottom, 10)
                    }
                    if !diag.checks.isEmpty {
                        GroupCard(separatorLeading: 34) {
                            ForEach(Array(diag.checks.enumerated()), id: \.offset) { _, row in
                                let detailText = row.detailText.rendered()
                                HStack(alignment: .center, spacing: 10) {
                                    if row.mark == .run {
                                        Mark(Mark.progress, color: DS.ink, size: 13, relativeTo: .body)
                                    } else {
                                        Dot(row.mark == .online ? DS.green : DS.ink3, size: 8)
                                    }
                                    VStack(alignment: .leading, spacing: 2) {
                                        Text(row.labelText.rendered()).font(.body).foregroundStyle(DS.ink)
                                        if !detailText.isEmpty {
                                            Text(detailText).font(.footnote).foregroundStyle(DS.ink2)
                                        }
                                    }
                                    Spacer(minLength: 8)
                                    Text(row.statusText.rendered()).font(.subheadline).foregroundStyle(DS.ink2)
                                }
                                .padding(.horizontal, 16)
                                .padding(.vertical, 10)
                                .frame(minHeight: DS.minHit)
                            }
                        }
                    }

                    VStack(spacing: 10) {
                        Btn(
                            diag.retryLabel.rendered(),
                            kind: .primary,
                            enabled: diag.canRetry,
                            busy: diag.trying,
                            action: onRetry
                        )
                        Btn(
                            copied ? L10n.transportRowDiagCopied() : L10n.transportRowDiagCopySupport(),
                            kind: .secondary
                        ) {
                            UIPasteboard.general.string = diag.reportText.rendered()
                            copied = true
                        }
                    }
                    .padding(.horizontal, 16)
                    .padding(.bottom, 12)
                }

                if !footer.isEmpty {
                    GroupNote(footer)
                }
            }
            // The cards, labels and notes keep their own distance from the sides.
            .padding(.top, 26).padding(.bottom, 24)
        }
        .scrollBounceBehavior(.basedOnSize)
        .sheetSurface()
        .tint(DS.link)
        .adaptiveModalPresentation(sizeClass: sizeClass)
        .task(id: machineID) {
            onOpenDiag()
        }
        .task(id: copied) {
            guard copied else { return }
            try? await Task.sleep(for: .seconds(1.5))
            if !Task.isCancelled { copied = false }
        }
        .onDisappear {
            onCloseDiag()
        }
    }
}

private extension View {
    @ViewBuilder func adaptiveModalPresentation(sizeClass: UserInterfaceSizeClass?) -> some View {
        if sizeClass == .regular {
            if #available(iOS 18.0, *) {
                self.presentationSizing(.form)
            } else {
                self
            }
        } else {
            self.presentationDetents([.medium, .large])
        }
    }
}
