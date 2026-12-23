// A session: its navigation bar, the 聊天 / 终端 tabs, and under them the
// chat or the terminal, driven directly by Core's `PBSessionViewModel` and
// `CoreHost`.
import RACore
import RAMarkdownUI
import RAProto
import SwiftUI

private struct CoreSessionModifier: ViewModifier {
    let sessionID: String
    let refreshModels: Bool
    let window: PBSessionWindowRequest
    @Environment(AccountContext.self) private var context
    @State private var watchToken: UUID?

    func body(content: Content) -> some View {
        content
            .task(id: sessionID) {
                guard !sessionID.isEmpty else { return }
                await context.coreHost.openSession(sessionID, refreshModels: refreshModels)
                let token = await context.coreHost.acquireSessionWatch(sessionID, initialWindow: window)
                watchToken = token
                defer {
                    Task {
                        if watchToken == token { watchToken = nil }
                        await context.coreHost.releaseSessionWatch(token)
                    }
                }
                while !Task.isCancelled {
                    try? await Task.sleep(for: .seconds(3600))
                }
            }
            .onChange(of: refreshModels) { _, want in
                guard want, !sessionID.isEmpty else { return }
                Task { await context.coreHost.openSession(sessionID, refreshModels: true) }
            }
            .onChange(of: window) { _, next in
                guard let token = watchToken else { return }
                Task { await context.coreHost.updateSessionWindow(token: token, window: next) }
            }
    }
}

extension View {
    func followCoreSession(
        _ sessionID: String,
        refreshModels: Bool = false,
        window: PBSessionWindowRequest = PBSessionWindowRequest()
    ) -> some View {
        modifier(CoreSessionModifier(sessionID: sessionID, refreshModels: refreshModels, window: window))
    }
}

private enum SessionSheet: String, Identifiable {
    case mode, model
    var id: String { rawValue }
}

private struct VisibleSessionKey: Equatable {
    let id: String
    let active: Bool
}

private let sessionTabKey = "session-view.tab"

/// A session: its chat and its terminal. `terminal` opens it on the terminal.
struct SessionScreen: View {
    let id: String
    let terminal: Bool

    @Environment(AppModel.self) private var model
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @Environment(\.page) private var page
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.horizontalSizeClass) private var width
    @Environment(\.scenePhase) private var scenePhase
    @State private var tab: Int
    @State private var menu = false
    @State private var sheet: SessionSheet?
    @State private var scheduleSending = false
    @State private var rename = false
    @State private var projectSettings: ProjectSettingsRequest?
    @State private var confirmStop = false
    @State private var directPopoverOpen = false
    @State private var expandedGroups: [String] = []
    @State private var focusComposerTrigger = 0

    init(id: String, terminal: Bool) {
        self.id = id
        self.terminal = terminal
        let saved = UserDefaults.standard.integer(forKey: sessionTabKey)
        _tab = State(initialValue: terminal ? 1 : (1...2).contains(saved) ? saved : 0)
    }

    private func pick(_ newTab: Int) {
        tab = newTab
        UserDefaults.standard.set(newTab, forKey: sessionTabKey)
    }

    private var windowRequest: PBSessionWindowRequest {
        let jump = context.sessionStore.scheduledJump(id)
        return PBSessionWindowRequest.with {
            if let jump {
                if !jump.runID.isEmpty { $0.revealRunID = jump.runID }
                if jump.seq > 0 { $0.revealSeq = jump.seq }
            }
            $0.expandedGroupIds = expandedGroups
        }
    }

    var body: some View {
        let vm = context.core.sessions[id]
        let header = vm?.header ?? PBSessionHeaderView()
        Group {
            if let vm, header.found {
                sessionBody(vm: vm, header: header)
            } else {
                SessionAbsent(header: header) {
                    Task {
                        await context.coreHost.retryLoadSession(id)
                    }
                }
                .navBar(L10n.homeSessionsTab())
            }
        }
        .followCoreSession(id, refreshModels: menu || sheet == .model, window: windowRequest)
        .task(id: VisibleSessionKey(id: id, active: scenePhase == .active)) {
            guard scenePhase == .active, !id.isEmpty else { return }
            let token = await context.coreHost.enterVisibleSession(id)
            defer {
                Task { await context.coreHost.leaveVisibleSession(token) }
            }
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(3600))
            }
        }
        .sessionSamples(id)
        .task(id: "\(id):\(header.machineID):\(scenePhase == .active)") {
            guard !id.isEmpty, scenePhase == .active else { return }
            await context.coreHost.openDraft(scope: .session(id), machineID: header.machineID)
        }
        .onChange(of: context.core.pendingComposerRestores, initial: true) { _, restores in
            let matching = restores.filter { $0.effect.sessionID == id }
            guard !matching.isEmpty else { return }
            context.core.consumeComposerRestores(Set(matching.map(\.id)))
            focusComposerTrigger += 1
        }
    }

    @ViewBuilder private func sessionBody(vm: PBSessionViewModel, header: PBSessionHeaderView) -> some View {
        let actions = vm.actions
        let hasTerminal = header.capabilities.terminalAvailable
        let wide = width == .regular
        let both = wide && tab == 2 && hasTerminal
        let term = tab == 1 && hasTerminal
        // Wide: 聊天 / 并排 / 终端 (the tab numbers stay: 1 terminal, 2 split).
        let views = wide ? [L10n.sessionChat(), L10n.sessionSplit(), L10n.sessionTerminal()] : [L10n.sessionChat(), L10n.sessionTerminal()]
        let view = Binding(
            get: { wide ? (both ? 1 : term ? 2 : 0) : (term ? 1 : 0) },
            set: { pick(wide ? [0, 2, 1][$0] : $0) }
        )
        let titleText = header.title.rendered()
        let statusText = header.statusText.rendered()
        // An ended session says 已结束 and nothing after it: what mode it had is no longer a setting.
        let modeText = header.hasApprovalModeLabel && header.status != .ended ? header.approvalModeLabel.rendered() : ""
        let modeDanger = header.approvalMode == .fullAccess
        let high = header.highContextWarning
        let popup = header.status == .popup
        let machineID = header.machineID
        let actionError: String = {
            let cmd = actions.end
            guard !cmd.isRunning else { return "" }
            let s = cmd.hasErrorText ? cmd.errorText.rendered() : ""
            if !s.isEmpty { return s }
            return cmd.errorCode
        }()

        let wideTermShape = RoundedRectangle(cornerRadius: 16, style: .continuous)
        let phoneTermShape = UnevenRoundedRectangle(
            topLeadingRadius: DS.Radius.card,
            bottomLeadingRadius: 0,
            bottomTrailingRadius: 0,
            topTrailingRadius: DS.Radius.card,
            style: .continuous
        )

        Group {
            if both {
                HStack(spacing: 0) {
                    chatPane(vm: vm)
                    TerminalPane(sessionId: id)
                        .clipShape(wideTermShape)
                        .overlay {
                            wideTermShape.strokeBorder(Color.white.opacity(0.14), lineWidth: 0.5).allowsHitTesting(false)
                        }
                        .floatShadow(in: wideTermShape)
                        .padding(.trailing, 8)
                        .padding(.bottom, 8)
                }
            } else if term && wide {
                TerminalPane(sessionId: id)
                    .clipShape(wideTermShape)
                    .overlay {
                        wideTermShape.strokeBorder(Color.white.opacity(0.14), lineWidth: 0.5).allowsHitTesting(false)
                    }
                    .floatShadow(in: wideTermShape)
                    .padding(.horizontal, 8)
                    .padding(.bottom, 8)
            } else if term {
                TerminalPane(sessionId: id, phoneFlushBottom: true)
                    .clipShape(phoneTermShape)
                    .background {
                        phoneTermShape
                            .fill(TermColors.bg)
                            .overlay {
                                phoneTermShape
                                    .strokeBorder(Color.white.opacity(0.14), lineWidth: 0.5)
                                    .allowsHitTesting(false)
                            }
                            .floatShadow(in: phoneTermShape)
                            .ignoresSafeArea(.container, edges: .bottom)
                    }
            } else {
                chatPane(vm: vm)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
        .markdownTheme(DS.markdown(wide: wide))
        .floatingBar(.top) {
            VStack(spacing: 8) {
                if !wide {
                    GlassSegmented(items: views, selected: view, enabled: { $0 == 0 || hasTerminal }, dot: popup ? 1 : nil)
                        .accessibilityIdentifier("session-view")
                }
                ConnectionStrip()
                if header.protocolMismatch {
                    GlassStrip(text: header.protocolMismatchText.rendered(), symbol: nil, tone: .attention)
                }
                if !actionError.isEmpty { GlassStrip(text: actionError, symbol: "xmark", tone: .error) }
                if let notice = SharedFileCenter.of(context).notice {
                    GlassStrip(text: notice.text, symbol: notice.symbol, tone: notice.failed ? .error : .plain)
                        .transition(Motion.appear(rise: -Motion.bubbleRise))
                }
                SessionScheduleBar(sessionID: id)
            }
            .padding(.horizontal, DS.Space.m)
            .padding(.top, 4).padding(.bottom, 8)
            .frame(maxWidth: DS.column)
        }
        .background {
            PageWall(kind: .read)
        }
        .tint(DS.link)
        .task(id: header.scheduledTaskID) {
            // Going back leads to the task, or to the list when the run was opened there. A wide window
            // keeps the list beside it, so back always leads to the task.
            guard header.taskOwned, !header.scheduledTaskID.isEmpty, nav.wide || !(nav.tab == .schedules && nav.path.count == 1),
                  nav.path.last == page, !nav.path.dropLast().contains(.schedule(machine: machineID, id: header.scheduledTaskID)) else { return }
            nav.path.insert(.schedule(machine: machineID, id: header.scheduledTaskID), at: max(0, nav.path.count - 1))
        }
        .animation(Motion.enter(), value: SharedFileCenter.of(context).notice)
        .navigationBarTitleDisplayMode(.inline)
        .navigationTitle(titleText)
        .toolbarRole(wide ? .editor : .navigationStack)
        .onChange(of: term || !(header.hasDirectChip && header.directChip.canKeepPopoverOpen)) { _, shouldClose in
            if shouldClose { directPopoverOpen = false }
        }
        .toolbar {
            ToolbarItem(placement: .principal) {
                let demoChip: PBSessionDirectChipView? = {
                    #if DEBUG
                    if model.isDemo && SessionDebug.shows("direct") {
                        let computer = header.hasComputerName ? header.computerName.rendered() : L10n.commonUnknownComputer()
                        return PBSessionDirectChipView.with {
                            $0.visible = true
                            $0.active = true
                            $0.readDirect = true
                            $0.fileDirect = true
                            $0.canKeepPopoverOpen = true
                            $0.labelText = PBCoreText.with { $0.literal = L10n.transportDirect() }
                            $0.popoverTitle = PBCoreText.with { $0.literal = L10n.transportPopoverDirectTitle(name: computer) }
                            $0.popoverBody = PBCoreText.with { $0.literal = L10n.transportPopoverDirectBody() }
                            $0.popoverFoot = PBCoreText.with { $0.literal = L10n.transportPopoverStable() }
                        }
                    }
                    #endif
                    return nil
                }()
                let chip = demoChip ?? (header.hasDirectChip ? header.directChip : nil)
                let showDirectChip = !term && (chip?.visible == true || directPopoverOpen)
                let chipLabel = chip?.hasLabelText == true ? chip!.labelText.rendered() : ""
                let titleView = SessionTitle(
                    title: titleText,
                    status: statusText,
                    mode: modeText,
                    danger: modeDanger,
                    wide: wide,
                    showDirect: showDirectChip,
                    directLabel: chipLabel
                )
                if showDirectChip, let chip {
                    Button {
                        directPopoverOpen.toggle()
                    } label: {
                        titleView
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(L10n.transportPopoverA11Y())
                    .popover(isPresented: $directPopoverOpen, attachmentAnchor: .rect(.bounds), arrowEdge: .top) {
                        SessionDirectPopover(
                            chip: chip,
                            onSettings: {
                                directPopoverOpen = false
                                nav.open(.machine(id: machineID, initialDirect: true))
                            }
                        )
                        .presentationCompactAdaptation(.popover)
                    }
                } else {
                    titleView
                }
            }
            if wide {
                ToolbarItem(placement: .topBarTrailing) {
                    GlassSegmented(items: views, selected: view, enabled: { $0 == 0 || hasTerminal }, dot: popup ? 1 : nil)
                        .accessibilityIdentifier("session-view")
                }
            }
            ToolbarItem(placement: .topBarTrailing) {
                Button { menu = true } label: {
                    Image(systemName: "ellipsis")
                        .foregroundStyle(DS.ink)
                        .overlay(alignment: .topTrailing) {
                            if high { Circle().fill(DS.waitB).frame(width: 7, height: 7).offset(x: 5, y: -5) }
                        }
                }
                .accessibilityLabel(L10n.commonIosMore())
                .accessibilityValue(high ? L10n.commonIosAttention() : "")
            }
        }
        .toolbarBackground(.hidden, for: .navigationBar)
        .menuSheet(isPresented: $menu, groups: groups(actions: actions)) {
            let computerText = header.hasComputerName ? header.computerName.rendered() : L10n.commonUnknownComputer()
            let projectText = header.hasProjectName ? header.projectName.rendered() : projectName(header.projectKey)
            let parts = [header.agentName.isEmpty ? agentName(header.agent) : header.agentName, projectText]
                + (header.multipleMachines ? [computerText] : [])
            VStack(alignment: .leading, spacing: 2) {
                HStack(alignment: .firstTextBaseline, spacing: 0) {
                    AgentMark(header.agent, style: .headline, named: true)
                    Text(parts.filter { !$0.isEmpty }.joined(separator: " · "))
                }
                .font(.headline).foregroundStyle(DS.ink)
                if !header.shortPath.isEmpty {
                    Text(header.shortPath).font(.footnote.monospaced()).foregroundStyle(DS.ink2)
                }
            }
        }
        .onChange(of: actions.fork.succeededSeq) { old, new in
            if shouldCloseAfterCommandSuccess(baseline: old, current: new) {
                menu = false
            }
        }
        .kitSheet(item: $sheet) { which in
            switch which {
            case .mode: SessionModeSheet(sessionID: id, startConfirm: SessionDebug.shows("confirmFull")) { sheet = nil }
            case .model:
                SessionModelSheet(sessionID: id, onUsage: {
                    sheet = nil
                    nav.open(.usage(machine: header.machineID, agent: header.agent, model: header.model))
                }) { sheet = nil }
            }
        }
        .kitSheet(item: $projectSettings) { request in
            let key = header.projectKey
            if !key.isEmpty {
                CoreProjectSettingsSheet(open: request.page) { projectSettings = nil }
                    .task(id: key) {
                        await context.coreHost.showNewSession(projectKey: key)
                    }
                    .onDisappear {
                        Task { await context.coreHost.hideNewSession(projectKey: key) }
                    }
            }
        }
        .sheet(isPresented: $scheduleSending) {
            NavigationStack {
                NewScheduleScreen(sessionID: id, onClose: { scheduleSending = false })
            }
            .onAppear { context.dismissNewSchedule = { scheduleSending = false } }
            .onDisappear { context.dismissNewSchedule = nil }
            .sheetSurface()
            .presentationDetents([.large])
        }
        .sessionRename(isPresented: $rename, sessionID: id)
        .confirm(
            isPresented: $confirmStop,
            title: L10n.sessionEndTitle(),
            text: actions.hasEndConfirmNote ? actions.endConfirmNote.rendered() : L10n.sessionEndNote(agent: header.agentName, name: header.computerName.rendered()),
            confirm: L10n.sessionEnd(),
            danger: true
        ) {
            Task {
                await context.coreHost.sessionSimpleCommand(sessionID: id, kind: .stop)
            }
        }
        .task {
            #if DEBUG
            if model.isDemo, HomeLaunch.value("-schedulePanel") == "session-schedule" { scheduleSending = true }
            #endif
        }
        .debugSignal("session.schedule") {
            if header.computerOnline && !header.computerUnlinked && header.capabilities.supportsSchedule {
                scheduleSending = true
            }
        }
        .debugSignal("session.menu") { menu = true }
        .debugSignal("session.mode") { sheet = .mode }
        .debugSignal("session.model") { sheet = .model }
        .debugSignal("session.rename") { rename = true }
        .debugSignal("session.project") { projectSettings = ProjectSettingsRequest() }
        .debugSignal("session.close") {
            menu = false
            sheet = nil
            rename = false
            projectSettings = nil
        }
        .task(id: id) {
            guard SessionDebug.shown != nil else { return }
            try? await Task.sleep(for: .milliseconds(220))
            switch SessionDebug.shown {
            case "menu": menu = true
            case "mode", "confirmFull": sheet = .mode
            case "model": sheet = .model
            case "rename": rename = true
            case "project": projectSettings = ProjectSettingsRequest()
            case "stop": confirmStop = true
            default: break
            }
        }
    }

    @ViewBuilder private func chatPane(vm: PBSessionViewModel) -> some View {
        ChatPane(
            sessionID: id,
            vm: vm,
            focusComposerTrigger: focusComposerTrigger,
            onTerminal: { pick(1) },
            onLoadEarlier: { auto, firstSeq in
                Task { await context.coreHost.loadEarlierSessionHistory(id, auto: auto, windowFirstSeq: firstSeq) }
            },
            onToggleGroup: { groupID in
                if let idx = expandedGroups.firstIndex(of: groupID) {
                    expandedGroups.remove(at: idx)
                } else {
                    expandedGroups.append(groupID)
                }
            }
        )
    }

    private func groups(actions: PBSessionActionsView) -> [[SheetAction]] {
        (0...2).map { grp in
            actions.menuItems
                .filter { $0.group == Int32(grp) }
                .map { item in
                    let labelText = item.label.rendered()
                    let renderedValue = item.hasValueText ? item.valueText.rendered() : ""
                    let value: String? = !renderedValue.isEmpty ? renderedValue : (item.kind == .model ? "" : nil)
                    let noteText = item.hasNoteText ? item.noteText.rendered() : ""
                    return SheetAction(
                        labelText,
                        value: value,
                        danger: item.danger,
                        warn: item.warn,
                        enabled: item.enabled,
                        note: noteText,
                        noteError: item.noteError,
                        busy: item.busy,
                        keepOpen: item.keepMenuOpen
                    ) {
                        switch item.kind {
                        case .mode:
                            sheet = .mode
                        case .model, .context:
                            sheet = .model
                        case .projectSettings:
                            projectSettings = ProjectSettingsRequest()
                        case .schedule:
                            scheduleSending = true
                        case .rename:
                            rename = true
                        case .fork:
                            Task { await context.coreHost.sessionSimpleCommand(sessionID: id, kind: .fork) }
                        case .abandonFork:
                            let slotKey = actions.fork.slotKey
                            if !slotKey.isEmpty {
                                Task { await context.coreHost.abandonSessionCommand(sessionID: id, slotKey: slotKey) }
                            }
                        case .interrupt:
                            Task { await context.coreHost.sessionSimpleCommand(sessionID: id, kind: .interrupt) }
                        case .endSession:
                            confirmStop = true
                        case .goTerminal:
                            pick(1)
                        case .unspecified, .UNRECOGNIZED:
                            break
                        }
                    }
                }
        }
    }
}

/// Shown while a session is loading or missing from Core.
private struct SessionAbsent: View {
    let header: PBSessionHeaderView
    let onRetry: () -> Void
    @Environment(Navigator.self) private var nav

    var body: some View {
        Page {
            VStack(spacing: 0) {
                ConnectionBar()
                Spacer(minLength: 24)
                switch header.absentStage {
                case .missing, .lookupFailed:
                    Text(header.absentTitle.rendered()).font(.headline).ink(DS.ink).multilineTextAlignment(.center).accessibilityAddTraits(.isHeader)
                    if header.hasAbsentBody {
                        Text(header.absentBody.rendered()).font(.subheadline).ink(DS.ink2).multilineTextAlignment(.center).padding(.top, 8)
                    }
                    if header.absentCanRetry {
                        TextAction(L10n.commonRetry(), alignment: .center, action: onRetry)
                    }
                    TextAction(L10n.commonBack(), alignment: .center) { nav.back() }
                case .placeholder:
                    Mark(Mark.progress, color: DS.ink2, size: 22, relativeTo: .body)
                    if header.hasAbsentBody {
                        Text(header.absentBody.rendered()).font(.subheadline).ink(DS.ink2).padding(.top, 12)
                            .multilineTextAlignment(.center)
                    }
                case .slow:
                    Text(header.absentBody.rendered()).font(.subheadline).ink(DS.ink2).multilineTextAlignment(.center)
                    TextAction(L10n.commonRetry(), alignment: .center, action: onRetry)
                    TextAction(L10n.commonBack(), alignment: .center) { nav.back() }
                default:
                    EmptyView()
                }
                Spacer(minLength: 24)
            }
            .padding(.horizontal, 24)
        }
    }
}

private let directChipSymbol = "bolt.horizontal"

struct SessionTitle: View {
    let title: String
    let status: String
    let mode: String
    let danger: Bool
    var wide: Bool = false
    var showDirect: Bool = false
    var directLabel: String = ""

    var modePrefix: String {
        !status.isEmpty && !mode.isEmpty ? " · " : ""
    }

    var subtitlePlainText: String {
        status + modePrefix + mode
    }

    var body: some View {
        let composedSub = Text(status).foregroundStyle(DS.ink2)
            + Text(modePrefix).foregroundStyle(DS.ink2)
            + Text(mode).foregroundStyle(danger ? DS.red : DS.ink2)
        let subLine = HStack(spacing: 4) {
            composedSub
                .scaledFont(13, relativeTo: .footnote)
                .lineLimit(1)
            if showDirect {
                HStack(spacing: 3) {
                    Text("·").foregroundStyle(DS.ink2)
                    SymbolImage(directChipSymbol, style: .caption2, color: DS.ink2)
                    Text(directLabel).foregroundStyle(DS.ink2)
                }
                .scaledFont(12, relativeTo: .caption)
                .lineLimit(1)
            }
        }

        Group {
            if wide {
                HStack(alignment: .firstTextBaseline, spacing: 10) {
                    Text(title)
                        .scaledFont(16, weight: .semibold, relativeTo: .headline)
                        .foregroundStyle(DS.ink)
                        .lineLimit(1)
                    subLine
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            } else {
                VStack(alignment: .center, spacing: 1) {
                    Text(title)
                        .scaledFont(17, weight: .semibold, relativeTo: .body)
                        .foregroundStyle(DS.ink)
                        .lineLimit(1)
                    subLine
                }
            }
        }
        .dynamicTypeSize(...DynamicTypeSize.accessibility1)
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.isHeader)
    }
}

private struct SessionDirectPopover: View {
    let chip: PBSessionDirectChipView
    let onSettings: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                Dot(chip.active ? DS.green : DS.ink3, size: 8)
                Text(chip.popoverTitle.rendered())
                    .font(.subheadline.weight(.semibold))
                    .foregroundStyle(DS.ink)
                    .monospacedDigit()
            }
            Text(chip.popoverBody.rendered())
                .font(.footnote)
                .foregroundStyle(DS.ink2)
                .fixedSize(horizontal: false, vertical: true)
            Rectangle()
                .fill(DS.hair)
                .frame(height: 0.5)
                .accessibilityHidden(true)
            HStack(spacing: 10) {
                Text(chip.popoverFoot.rendered())
                    .font(.footnote)
                    .foregroundStyle(DS.ink2)
                Spacer(minLength: 8)
                Button(action: onSettings) {
                    ArrowText(L10n.transportPopoverSettings(), style: .footnote)
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 14)
        .frame(width: 300)
        .background(DS.pop)
        .presentationBackground(DS.pop)
    }
}
