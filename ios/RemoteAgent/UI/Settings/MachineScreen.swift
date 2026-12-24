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
        .kitSheet(item: $cliSheetAgent) { item in
            CliSettingsSheet(
                vm: vm,
                agent: item.agent,
                onSelectAgent: onSelectAgent,
                onToggleAgent: onToggleAgent,
                onUpdateDefaults: onUpdateAgentDefaults,
                onUpdateOrchestrator: onUpdateAgentOrchestrator,
                onClose: { cliSheetAgent = nil }
            )
        }
        .kitSheet(isPresented: $directSheetOpen) {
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
            if vm.member && vm.hasConnection {
                handledInitialDeepLink = true
                directSheetOpen = true
            }
            return
        }
        if let target = Self.parseAgentSlug(initialCliAgent) {
            guard !cliVersions.isEmpty else { return }
            handledInitialDeepLink = true
            if cliVersions.contains(where: { $0.agent == target }) {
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
        MachineStateBanner(vm: vm)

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
        runtimeAndStorageModule(vm)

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
                    .font(.callout)
                    .fontWeight(warn ? .semibold : .regular)
                    .ink(warn ? DS.waitInk : DS.ink2)
                    .fixedSize(horizontal: !typeSize.isAccessibilitySize, vertical: true)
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
            let changed = vm.cliSwitchesBanner.rendered()
            if !changed.isEmpty { GroupBanner(changed, tone: vm.cliSwitchesBannerIsError ? .error : .plain) }
            GroupCard(separatorLeading: 46) {
                ForEach(Array(vm.cliVersions.enumerated()), id: \.offset) { _, a in
                    cliRow(a)
                }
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
                    .font(.callout)
                    .foregroundStyle(DS.ink2)
                    .lineLimit(1)
                    .truncationMode(.tail)
            }
        }
    }

    /// Where the computer has not said what a row is set to, the row says 「—」 and cannot be opened.
    @ViewBuilder private func runtimeAndStorageModule(_ vm: PBMachineSettingsViewModel) -> some View {
        let enabled = vm.editable && !vm.savePending
        let storage = vm.attachmentStorage
        MachineSettingsBanners(vm: vm, onRetry: onRetrySettings)
        GroupLabel(L10n.settingsSectionRuntimeAndStorage())
        GroupCard {
            if vm.member && vm.hasConnection {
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
                        Mark(Mark.progress, color: DS.ink2, size: 13, relativeTo: .callout)
                    } else {
                        machineStatusDotView(vm.connection.rowDot, size: 8)
                    }
                }
            }
            GRow(
                L10n.settingsApprovalTimeout(),
                value: vm.approvalTimeoutChoices.first(where: \.selected)?.label.rendered() ?? "—",
                chevron: true,
                enabled: enabled && !vm.approvalTimeoutChoices.isEmpty
            ) {
                daemonPick = .timeout
            }
            GRow(
                L10n.settingsIdleCloseShort(),
                value: vm.idleCloseChoices.first(where: \.selected)?.label.rendered() ?? "—",
                chevron: true,
                enabled: enabled && !vm.idleCloseChoices.isEmpty
            ) {
                daemonPick = .idleClose
            }
            GRow(
                L10n.settingsAttachmentStorage(),
                value: storage.summaryText.rendered().or("—"),
                chevron: true,
                enabled: vm.member && vm.protocolMismatch == 0,
                valueColor: storage.loaded && storage.summaryWarn ? DS.waitInk : DS.ink2,
                valueLines: 1
            ) {
                onOpenStorage()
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
                        .font(.callout.monospaced())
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
            Hint(L10n.settingsSessionsEndAutomaticallyAfterThisMuchInactivityNotRunning())
        }
    }
}
