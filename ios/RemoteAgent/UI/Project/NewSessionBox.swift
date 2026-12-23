// The new-session box at the bottom of a project's page (and inside NewTaskScreen):
// renders `PBCoreNewSessionViewModel` directly and dispatches `Event`s back to `CoreHost`.
import RACore
import RAProto
import SwiftUI

private let newSessionFieldID = "new-session-text"
private let newSessionSwarmID = "new-session-swarm"
private let newSessionStartID = "new-session-start"
private let modelAnchorName = "model"
private let composerAnchorName = "composer"
private let newTaskMachineID = "new-task-machine"
private let newTaskProjectID = "new-task-project"
private let newTaskCliID = "new-task-cli"

/// Chrome passed by `NewTaskScreen` or `WideEmpty` so `NewSessionBox` renders as a task sheet or wide inline composer.
struct NewTaskChrome {
    @Binding var modelOpen: Bool
    var wideInline = false
    var onMachine: () -> Void
    var onProject: () -> Void
    var onClose: () -> Void
}

struct NewSessionBox: View {
    let key: String
    let focus: Bool
    var focusTrigger = 0
    var unconsumedFocusTrigger = 0
    var onConsumeFocusTrigger: (Int) -> Void = { _ in }
    var onMachine: () -> Void = {}
    var onModel: () -> Void = {}
    var onMachineSettings: (String) -> Void = { _ in }
    var onEnableAgent: ((String, PBAgent) -> Void)? = nil
    var onMachineStatus: (String) -> Void = { _ in }
    var sheet: NewTaskChrome?

    @Environment(AccountContext.self) private var context
    @Environment(\.scenePhase) private var scenePhase
    @State private var textSync = DraftTextSync()
    @State private var textRelay = DraftTextRelay()

    private func updateText(scope: PBDraftScope, next: String) {
        guard textSync.applyLocalEdit(next) else { return }
        textRelay.send(scope: scope, text: next, host: context.coreHost)
    }

    var body: some View {
        let vm = context.core.newSession
        let projectKey = vm.projectKey.or(key)
        let scope = PBDraftScope.newSession(projectKey)
        let draft = vm.draft
        let images = ComposerAttachments(context: context, scope: scope, draft: draft)
        NewSessionContent(
            vm: vm,
            text: Binding(get: { textSync.text }, set: { updateText(scope: scope, next: $0) }),
            focus: focus,
            focusTrigger: focusTrigger,
            unconsumedFocusTrigger: unconsumedFocusTrigger,
            onConsumeFocusTrigger: onConsumeFocusTrigger,
            images: images,
            onPromptChanged: { prompt in
                updateText(scope: scope, next: prompt)
            },
            onSelectAgent: { agent in
                context.dispatch { $0.navigation.newSessionSelectAgent.agent = agent }
            },
            onSelectMachineChoice: { machine in
                context.dispatch { $0.navigation.newSessionSelectMachine.machineID = machine }
            },
            onRetryModels: {
                context.dispatch { $0.navigation.newSessionRetryModels.projectKey = vm.projectKey }
            },
            onRetrySaveConfig: {
                context.dispatch { $0.navigation.newSessionRetrySaveConfig.projectKey = vm.projectKey }
            },
            onAbandonStart: {
                context.dispatch { $0.navigation.newSessionAbandonStart.projectKey = vm.projectKey }
            },
            onReaddProject: {
                context.dispatch { $0.navigation.projectAdd.path = projectKey }
            },
            onSelectModel: { slug, effort, standardContext in
                context.dispatch {
                    $0.navigation.newSessionSelectModel = .with {
                        if let slug { $0.model = slug }
                        if let effort { $0.effort = effort }
                        if let standardContext { $0.standardContext = standardContext }
                    }
                }
            },
            onSelectOrchestrator: { patch in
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
            },
            onSetSwarm: { enabled in
                Task {
                    await context.coreHost.setNewSessionSwarm(projectKey: projectKey, enabled: enabled)
                }
            },
            onSubmit: {
                guard vm.canStart else { return }
                let promptText = textSync.text
                let autoModeSupported = vm.modelPanel.canSelectAutoMode
                Haptics.confirm()
                let host = context.coreHost
                textRelay.flushAndRun {
                    await host.setDraftText(scope: scope, text: promptText)
                    await host.submitNewSession(
                        projectKey: projectKey,
                        autoModeSupported: autoModeSupported
                    )
                }
            },
            onMachine: onMachine,
            onModel: onModel,
            onMachineSettings: onMachineSettings,
            onEnableAgent: onEnableAgent,
            onMachineStatus: onMachineStatus,
            sheet: sheet
        )
        .task(id: "\(projectKey):\(vm.config.machineID):\(scenePhase == .active)") {
            guard !projectKey.isEmpty, scenePhase == .active else { return }
            await context.coreHost.openDraft(scope: scope, machineID: vm.config.machineID)
        }
        .onAppear {
            let coreText = draft.text.isEmpty ? vm.prompt : draft.text
            textSync.seed(coreText: coreText, coreRevision: draft.textRevision)
        }
        .onChange(of: draft.textRevision) { _, _ in
            textSync.reconcile(coreText: draft.text, coreRevision: draft.textRevision)
        }
        .onChange(of: draft.text) { _, coreText in
            textSync.reconcile(coreText: coreText, coreRevision: draft.textRevision)
        }
        .onChange(of: vm.prompt) { _, serverPrompt in
            if draft.text == serverPrompt {
                textSync.reconcile(coreText: serverPrompt, coreRevision: draft.textRevision)
            }
        }
    }
}

/// Pure presentation body for `NewSessionBox` and `NewTaskScreen`, driven solely by `PBCoreNewSessionViewModel`.
struct NewSessionContent: View {
    let vm: PBCoreNewSessionViewModel
    @Binding var text: String
    var focus = false
    var focusTrigger = 0
    var unconsumedFocusTrigger = 0
    var onConsumeFocusTrigger: (Int) -> Void = { _ in }
    var images: ComposerAttachments? = nil
    var onPromptChanged: (String) -> Void = { _ in }
    var onSelectAgent: (PBAgent) -> Void = { _ in }
    var onSelectMachineChoice: (String) -> Void = { _ in }
    var onRetryModels: () -> Void = {}
    var onRetrySaveConfig: () -> Void = {}
    var onAbandonStart: () -> Void = {}
    var onReaddProject: () -> Void = {}
    var onSelectModel: (_ slug: String?, _ effort: String?, _ standardContext: Bool?) -> Void = { _, _, _ in }
    var onSelectOrchestrator: (ModelSelectionPatch) -> Void = { _ in }
    var onSetSwarm: (Bool) -> Void = { _ in }
    var onSubmit: () -> Void = {}
    var onMachine: () -> Void = {}
    var onModel: () -> Void = {}
    var onMachineSettings: (String) -> Void = { _ in }
    var onEnableAgent: ((String, PBAgent) -> Void)? = nil
    var onMachineStatus: (String) -> Void = { _ in }
    var sheet: NewTaskChrome?

    @FocusState private var focused: Bool
    @State private var cliViewport: CGFloat?
    @State private var keyboardVisible = false
    @State private var modelPanelHeight: CGFloat = 0

    var body: some View {
        let canSend = vm.canStart
        Group {
            if let sheet {
                taskPage(sheet, canSend: canSend)
            } else {
                box(canSend: canSend)
            }
        }
        .onChange(of: text) { _, next in
            onPromptChanged(next)
        }
        .background {
            Button(L10n.newSessionIosStart(), action: onSubmit)
                .keyboardShortcut(.return, modifiers: .command)
                .disabled(!canSend)
                .opacity(0)
                .accessibilityHidden(true)
        }
        .debugSignal("project.start") { onSubmit() }
        .debugSignal("project.agent") {
            let agents = vm.availableAgents.map(\.agent)
            guard !agents.isEmpty else { return }
            let idx = agents.firstIndex(of: vm.config.agent) ?? -1
            onSelectAgent(agents[(idx + 1) % agents.count])
        }
        .task {
            #if DEBUG
            if let prefill = HomeLaunch.value("-projectDraft"), text.isEmpty {
                text = prefill
                onPromptChanged(prefill)
            }
            #endif
            guard focus else {
                if unconsumedFocusTrigger > 0 {
                    onConsumeFocusTrigger(unconsumedFocusTrigger)
                    try? await Task.sleep(for: .milliseconds(60))
                    focused = true
                }
                return
            }
            try? await Task.sleep(for: .milliseconds(450))
            focused = true
        }
        .onChange(of: focusTrigger) { _, next in
            guard next > 0 else { return }
            onConsumeFocusTrigger(next)
            focused = true
        }
    }

    private func box(canSend: Bool) -> some View {
        VStack(spacing: 0) {
            if !vm.notices.isEmpty {
                VStack(spacing: 6) {
                    ForEach(Array(vm.notices.enumerated()), id: \.offset) { _, n in
                        noticeView(n, canSend: canSend)
                    }
                }
                .padding(.horizontal, 12).padding(.top, 6).padding(.bottom, 2)
            }
            let agents = vm.availableAgents
            if agents.count > 1 {
                SegPick(
                    agents.map(\.displayName),
                    marks: agents.map(\.agent),
                    selected: Binding(
                        get: { agents.firstIndex(where: { $0.selected }) ?? 0 },
                        set: { idx in
                            if agents.indices.contains(idx) { onSelectAgent(agents[idx].agent) }
                        }
                    )
                )
                .accessibilityLabel(L10n.newSessionIosCliLabel())
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, DS.Space.l)
            }
            let boxPlaceholder = vm.hasPromptPlaceholder ? vm.promptPlaceholder.rendered() : L10n.newSessionIosDescribe()
            MessageCapsule(
                text: $text,
                placeholder: boxPlaceholder,
                label: L10n.newSessionIosDescribe(),
                identifier: "new-session-text",
                focus: $focused
            ) {
                if let images { images.strip(focus: $focused) }
            } plus: {
                if let images {
                    Button { images.pick() } label: { PlusCircle(dimmed: !images.canAttach) }
                        .buttonStyle(.plain)
                        .disabled(images.restoring)
                        .accessibilityLabel(L10n.newSessionIosAttach())
                }
            } trailing: {
                HStack(spacing: 6) {
                    if vm.supportsSwarm {
                        SwarmTogglePill(
                            isOn: vm.swarmEnabled,
                            label: vm.hasSwarmLabel ? vm.swarmLabel.rendered() : L10n.composerSwarmLabel(),
                            a11yLabel: vm.hasSwarmA11YLabel ? vm.swarmA11YLabel.rendered() : L10n.composerSwarmA11Y(),
                            enabled: !vm.busy
                        ) {
                            onSetSwarm(!vm.swarmEnabled)
                        }
                        .accessibilityIdentifier("new-session-swarm")
                    }
                    Button {
                        focused = false
                        onSubmit()
                    } label: { InkCircle(symbol: "arrow.up", enabled: canSend) }
                        .buttonStyle(.plain)
                        .disabled(!canSend)
                        .accessibilityLabel(L10n.newSessionIosStart())
                        .accessibilityIdentifier("new-session-start")
                }
            }
        }
        .readableColumn()
    }

    private func taskPage(_ sheet: NewTaskChrome, canSend: Bool) -> some View {
        let modelOpen = sheet.modelOpen
        let agents = vm.availableAgents
        let summary = NewTaskModelSummary(vm: vm)
        let wideInline = sheet.wideInline
        let hasAttachmentStrip: Bool = {
            guard let draft = images?.draft else { return false }
            let banner = draft.hasBannerText ? draft.bannerText.rendered() : ""
            return !draft.thumbs.isEmpty || !draft.fileChips.isEmpty || draft.fileCount > 0 || !banner.isEmpty
        }()
        return GeometryReader { viewport in
            Group {
                if wideInline {
                ScrollViewReader { scrollProxy in
                    ScrollView {
                        VStack(spacing: 0) {
                            Spacer(minLength: 24)
                            VStack(alignment: .leading, spacing: 0) {
                                WideNewTaskSentence(
                                    vm: vm,
                                    onMachine: {
                                        sheet.modelOpen = false
                                        sheet.onMachine()
                                    },
                                    onProject: {
                                        sheet.modelOpen = false
                                        sheet.onProject()
                                    },
                                    onSelectAgent: { agent in
                                        sheet.modelOpen = false
                                        onSelectAgent(agent)
                                    }
                                )
                                .padding(.leading, 16)
                                .padding(.trailing, 12)
                                .padding(.bottom, 10)

                                if !vm.notices.isEmpty {
                                    VStack(spacing: 6) {
                                        ForEach(Array(vm.notices.enumerated()), id: \.offset) { _, n in
                                            noticeView(n, canSend: canSend)
                                        }
                                    }
                                    .padding(.horizontal, DS.Space.m)
                                    .padding(.bottom, 8)
                                }

                                let taskPlaceholder = vm.hasPromptPlaceholder ? vm.promptPlaceholder.rendered() : L10n.newSessionPrompt()
                                MessageCard(
                                    text: $text,
                                    placeholder: taskPlaceholder,
                                    label: L10n.newSessionIosPromptLabel(),
                                    identifier: newSessionFieldID,
                                    minTextHeight: hasAttachmentStrip ? 0 : 52,
                                    focus: $focused
                                ) {
                                    if let images { images.strip(focus: $focused) }
                                } accessories: {
                                    if let images { AttachMenu(images: images) }
                                    NewTaskModel(summary: summary, active: modelOpen, plain: wideInline) {
                                        sheet.modelOpen.toggle()
                                    }
                                    .anchorPreference(key: NewTaskPanelAnchors.self, value: .bounds) { [modelAnchorName: $0] }
                                    .layoutPriority(1)
                                    if vm.supportsSwarm {
                                        SwarmTogglePill(
                                            isOn: vm.swarmEnabled,
                                            label: vm.hasSwarmLabel ? vm.swarmLabel.rendered() : L10n.composerSwarmLabel(),
                                            a11yLabel: vm.hasSwarmA11YLabel ? vm.swarmA11YLabel.rendered() : L10n.composerSwarmA11Y(),
                                            enabled: !vm.busy
                                        ) {
                                            onSetSwarm(!vm.swarmEnabled)
                                        }
                                        .accessibilityIdentifier(newSessionSwarmID)
                                    }
                                    Spacer(minLength: 0)
                                    Button {
                                        focused = false
                                        onSubmit()
                                    } label: { InkCircle(symbol: "arrow.up", enabled: canSend) }
                                        .buttonStyle(.plain)
                                        .disabled(!canSend)
                                        .accessibilityLabel(L10n.newSessionIosStart())
                                        .accessibilityIdentifier(newSessionStartID)
                                }
                                .id("wide-new-task-composer")
                                .transformAnchorPreference(key: NewTaskPanelAnchors.self, value: .bounds) { $0[composerAnchorName] = $1 }
                            }
                            .frame(maxWidth: 704)
                            .padding(.horizontal, 24)
                            Spacer(minLength: 24)
                        }
                        .frame(maxWidth: .infinity, minHeight: max(1, viewport.size.height))
                    }
                    .scrollBounceBehavior(.basedOnSize)
                    .scrollDismissesKeyboard(.interactively)
                    .onChange(of: text) { _, _ in
                        guard focused else { return }
                        scrollProxy.scrollTo("wide-new-task-composer", anchor: .bottom)
                    }
                    .onChange(of: focused) { _, isFocused in
                        guard isFocused else { return }
                        Task { @MainActor in
                            try? await Task.sleep(for: .milliseconds(80))
                            scrollProxy.scrollTo("wide-new-task-composer", anchor: .bottom)
                        }
                    }
                }
            } else {
                VStack(spacing: 0) {
                    ScrollView {
                        VStack(spacing: 6) {
                            ForEach(Array(vm.notices.enumerated()), id: \.offset) { _, n in
                                noticeView(n, canSend: canSend)
                            }
                        }
                        .padding(.horizontal, DS.Space.l).padding(.top, 8)
                    }
                    .scrollDismissesKeyboard(.interactively)
                    let taskPlaceholder = vm.hasPromptPlaceholder ? vm.promptPlaceholder.rendered() : L10n.newSessionPrompt()
                    MessageCard(
                        text: $text,
                        placeholder: taskPlaceholder,
                        label: L10n.newSessionIosPromptLabel(),
                        identifier: "new-session-text",
                        focus: $focused
                    ) {
                        if let images { images.strip(focus: $focused) }
                    } accessories: {
                        if let images { AttachMenu(images: images) }
                        NewTaskToolsLayout {
                            if agents.count > 1 {
                                NewTaskCli(agents: agents.map(\.agent), agent: vm.config.agent) {
                                    onSelectAgent($0)
                                }
                                .anchorPreference(key: NewTaskPanelAnchors.self, value: .bounds) { ["cli": $0] }
                            }
                            NewTaskModel(summary: summary, active: modelOpen, plain: wideInline) {
                                sheet.modelOpen.toggle()
                            }
                            .anchorPreference(key: NewTaskPanelAnchors.self, value: .bounds) { ["model": $0] }
                        }
                        .layoutPriority(1)
                        if vm.supportsSwarm {
                            SwarmTogglePill(
                                isOn: vm.swarmEnabled,
                                label: vm.hasSwarmLabel ? vm.swarmLabel.rendered() : L10n.composerSwarmLabel(),
                                a11yLabel: vm.hasSwarmA11YLabel ? vm.swarmA11YLabel.rendered() : L10n.composerSwarmA11Y(),
                                enabled: !vm.busy
                            ) {
                                onSetSwarm(!vm.swarmEnabled)
                            }
                            .accessibilityIdentifier("new-session-swarm")
                        }
                        Spacer(minLength: 0)
                        Button {
                            focused = false
                            onSubmit()
                        } label: { InkCircle(symbol: "arrow.up", enabled: canSend) }
                            .buttonStyle(.plain)
                            .disabled(!canSend)
                            .accessibilityLabel(L10n.newSessionIosStart())
                            .accessibilityIdentifier("new-session-start")
                    }
                    .readableColumn()
                    .transformAnchorPreference(key: NewTaskPanelAnchors.self, value: .bounds) { $0["composer"] = $1 }
                }
            }
            }
            .frame(maxWidth: .infinity)
            .frame(height: min(cliViewport ?? viewport.size.height, viewport.size.height))
            .frame(maxHeight: .infinity, alignment: .top)
            .background(wideInline ? Color.clear : DS.sheet)
            .overlayPreferenceValue(NewTaskPanelAnchors.self) { anchors in
                GeometryReader { geometry in
                    if let composer = anchors["composer"], let chip = anchors["model"] {
                        let box = geometry[composer]
                        let height = min(600, max(0, box.minY - 8))
                        let width = min(420, max(0, box.width - 24))
                        let rect = CGRect(x: box.minX + 12, y: box.minY - 8 - height, width: width, height: height)
                        let panelRect = CGRect(x: rect.minX, y: rect.maxY - modelPanelHeight, width: width, height: modelPanelHeight)
                        NewTaskOutsideTouches(
                            panel: modelOpen ? panelRect : nil,
                            chip: geometry[chip],
                            cli: anchors["cli"].map { geometry[$0] },
                            onCLI: { if keyboardVisible { cliViewport = viewport.size.height } },
                            onClose: { sheet.modelOpen = false }
                        )
                        .allowsHitTesting(false)
                        if modelOpen {
                            NewTaskModelPanel(
                                vm: vm,
                                blocked: vm.prefsBlocked ? vm.prefsBlockedReason.rendered() : nil,
                                onRetryModels: onRetryModels,
                                onSelectModel: onSelectModel,
                                onSelectOrchestrator: onSelectOrchestrator,
                                onClose: { sheet.modelOpen = false }
                            )
                            .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { modelPanelHeight = $0 }
                            .frame(width: width, height: height, alignment: .bottom)
                            .position(x: rect.midX, y: rect.midY)
                            .transition(.opacity)
                        }
                    }
                }
                .animation(Motion.enter(Motion.fast), value: modelOpen)
            }
            .onChange(of: viewport.size.height) { _, height in
                if let held = cliViewport, height <= held { cliViewport = nil }
            }
            .onChange(of: viewport.size.width) { _, _ in cliViewport = nil }
        }
        .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillShowNotification)) { _ in keyboardVisible = true }
        .onReceive(NotificationCenter.default.publisher(for: UIResponder.keyboardWillHideNotification)) { _ in
            keyboardVisible = false
            cliViewport = nil
        }
        .onChange(of: focused) { _, f in if !f { cliViewport = nil } }
        .onDisappear { sheet.modelOpen = false }
        .onChange(of: text) { _, _ in sheet.modelOpen = false }
        .toolbar {
            if !wideInline {
                ToolbarItem(placement: .topBarLeading) {
                    Button {
                        sheet.modelOpen = false
                        sheet.onClose()
                    } label: { Image(systemName: "xmark") }
                        .tint(DS.ink)
                        .accessibilityLabel(L10n.commonClose())
                }
                ToolbarItem(placement: .principal) {
                    NewTaskWhere(
                        key: vm.projectKey,
                        name: vm.projectName.rendered(),
                        machine: vm.machineSelectable ? vm.machineName : "",
                        onProject: {
                            sheet.modelOpen = false
                            sheet.onProject()
                        },
                        onMachine: {
                            sheet.modelOpen = false
                            sheet.onMachine()
                        }
                    )
                }
            }
        }
    }

    @ViewBuilder private func noticeView(_ n: PBCoreNewSessionNoticeView, canSend: Bool) -> some View {
        let message = n.text.rendered()
        if n.hasDraftChoices_p {
            VStack(alignment: .leading, spacing: 0) {
                Text(n.draftTitle.rendered()).font(.subheadline).ink(DS.waitInk)
                Text(n.draftSubtitle.rendered()).font(.footnote).ink(DS.ink2)
                ForEach(n.draftChoices, id: \.machineID) { choice in
                    Button {
                        Haptics.selection()
                        onSelectMachineChoice(choice.machineID)
                    } label: {
                        HStack(spacing: 8) {
                            VStack(alignment: .leading, spacing: 0) {
                                Text(choice.title.rendered()).font(.body.weight(.semibold)).ink(DS.ink)
                                Text(choice.note.rendered()).font(.footnote).ink(DS.ink2)
                            }
                            .frame(maxWidth: .infinity, alignment: .leading)
                            Arrow(DS.ink2, style: .body)
                        }
                        .padding(.vertical, 4)
                        .frame(minHeight: DS.minHit)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(PressStyle())
                }
                let noneText = n.draftNoneText.rendered()
                if !noneText.isEmpty { Text(noneText).font(.footnote).ink(DS.ink2) }
            }
            .padding(.horizontal, 12).padding(.vertical, 9)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background { CardGround(shape: RoundedRectangle(cornerRadius: DS.Radius.group, style: .continuous)) }
        } else if n.kind == .readingPrevious {
            EarlierTail(message, retry: false)
                .padding(.horizontal, 4)
                .accessibilityIdentifier("settings-unread")
        } else if n.kind == .starting {
            Banner(message, icon: Mark.progress)
        } else if n.kind == .diskFull {
            LaunchFailedCard(
                onUsage: { onMachineStatus(n.targetMachineID.or(vm.config.machineID)) },
                onRetry: n.action == .retryStart && canSend ? onSubmit : nil
            )
        } else {
            let tone: BannerTone = n.severity == .error ? .error : n.severity == .warn ? .warn : .plain
            let actionLabel = n.actionLabel.rendered()
            Banner(message, tone: tone, action: actionLabel.isEmpty ? nil : actionLabel) {
                runNoticeAction(n)
            }
        }
    }

    private func runNoticeAction(_ n: PBCoreNewSessionNoticeView) {
        let targetMachine = n.targetMachineID.or(vm.config.machineID)
        switch n.action {
        case .retryStart: onSubmit()
        case .abandonStart: onAbandonStart()
        case .changeMachine: onMachine()
        case .changeModel:
            if let sheet { sheet.modelOpen = true } else { onModel() }
        case .openMachineSettings: onMachineSettings(targetMachine)
        case .retrySaveConfig: onRetrySaveConfig()
        case .readdProject: onReaddProject()
        case .openDiskUsage: onMachineStatus(targetMachine)
        case .retryReadSettings: onRetryModels()
        case .enableAgent:
            if let onEnableAgent { onEnableAgent(targetMachine, n.targetAgent) }
            else { onMachineSettings(targetMachine) }
        case .unspecified, .UNRECOGNIZED: break
        }
    }
}

/// The new-session settings as a button that opens the project's settings.
struct ProjectSummaryChip: View {
    let summary: String
    let action: () -> Void
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        Button(action: action) {
            HStack(spacing: 6) {
                Text(summary)
                    .font(.subheadline).ink(DS.ink).lineLimit(typeSize.isAccessibilitySize ? 4 : 2).multilineTextAlignment(.leading)
                    .fixedSize(horizontal: false, vertical: true)
                Arrow(DS.ink3)
            }
            .padding(.horizontal, 12).padding(.vertical, 6)
            .frame(minHeight: 36)
            .background(DS.soft, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
            .padding(.vertical, 6).contentShape(Rectangle()).padding(.vertical, -6)
        }
        .buttonStyle(PressStyle())
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(L10n.newSessionIosSettingsLabel(summary: summary))
        .accessibilityHint(L10n.projectsIosSettings())
        .accessibilityAddTraits(.isButton)
        .accessibilityIdentifier("project-settings-summary")
    }
}

/// The start that failed because the computer's disk is full.
private struct LaunchFailedCard: View {
    let onUsage: () -> Void
    let onRetry: (() -> Void)?

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            VStack(alignment: .leading, spacing: 3) {
                Text(L10n.machineStatusDiskFull()).font(.headline).foregroundStyle(DS.ink)
                Text(L10n.machineStatusLaunchFailedBody()).font(.subheadline).foregroundStyle(DS.ink2)
            }
            .padding(.horizontal, 16).padding(.top, 16).padding(.bottom, 14)
            .frame(maxWidth: .infinity, alignment: .leading)
            .accessibilityElement(children: .combine)
            Rectangle().fill(DS.hair).frame(height: 0.5)
            HStack(spacing: 0) {
                button(L10n.machineStatusViewUsage(), weight: .regular, action: onUsage)
                if let onRetry {
                    Rectangle().fill(DS.hair).frame(width: 0.5)
                    button(L10n.commonRetry(), weight: .semibold, action: onRetry)
                }
            }
            .fixedSize(horizontal: false, vertical: true)
        }
        .background { CardGround(shape: RoundedRectangle(cornerRadius: DS.Radius.group, style: .continuous)) }
        .accessibilityIdentifier("launch-failed-disk-full")
    }

    private func button(_ title: String, weight: Font.Weight, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(title).font(.body.weight(weight)).foregroundStyle(DS.link).multilineTextAlignment(.center)
                .frame(maxWidth: .infinity, minHeight: 46).padding(.horizontal, 8).contentShape(Rectangle())
        }
        .buttonStyle(RowPressStyle())
    }
}

/// Measured text baseline coordinate for a token inside `WideNewTaskSentence`, used by layout regression tests.
struct WideSentenceTokenMetric: Equatable, Sendable {
    let id: Int
    let label: String
    let selectable: Bool
    let frameInSentence: CGRect
    let baselineY: CGFloat
}

private struct WideSentenceTokenMetricsKey: PreferenceKey {
    static let defaultValue: [WideSentenceTokenMetric] = []
    static func reduce(value: inout [WideSentenceTokenMetric], nextValue: () -> [WideSentenceTokenMetric]) {
        value.append(contentsOf: nextValue())
    }
}

private let wideSentenceCoordinateSpace = "wide-new-task-sentence"

/// Wide empty-home header sentence:
/// `在 <MacBook ⌄> 的 <foo ⌄> 用 <Codex ⌄>` (`28 pt semibold`, localized via `L10n.newSessionLocation*`),
/// wrapping cleanly across lines with true `firstTextBaseline` alignment (`<= 0.5 pt`) across selectable
/// and non-selectable tokens, narrow windows, long names, and 200% Dynamic Type.
struct WideNewTaskSentence: View {
    let vm: PBCoreNewSessionViewModel
    var projectSelectable = true
    let onMachine: () -> Void
    let onProject: () -> Void
    let onSelectAgent: (PBAgent) -> Void
    var onMeasuredTokens: (([WideSentenceTokenMetric]) -> Void)? = nil

    @ScaledMetric(relativeTo: .title) private var fontSize: CGFloat = 28
    @ScaledMetric(relativeTo: .subheadline) private var chevronSize: CGFloat = 15

    private static let verticalHitPad: CGFloat = 6

    private enum Piece: Identifiable {
        case text(Int, String)
        case machine(Int)
        case project(Int)
        case cli(Int)

        var id: Int {
            switch self {
            case .text(let i, _), .machine(let i), .project(let i), .cli(let i): i
            }
        }
    }

    private var pieces: [Piece] {
        let hasMachine = !vm.machineName.isEmpty
        let hasCLI = !vm.availableAgents.isEmpty || vm.config.agent != .unspecified
        let mTok: Character = "\u{E000}"
        let pTok: Character = "\u{E001}"
        let cTok: Character = "\u{E002}"
        let raw: String = switch (hasMachine, hasCLI) {
        case (true, true):
            L10n.newSessionLocationMachineCli(cli: String(cTok), machine: String(mTok), project: String(pTok))
        case (true, false):
            L10n.newSessionLocationMachine(machine: String(mTok), project: String(pTok))
        case (false, true):
            L10n.newSessionLocationCli(cli: String(cTok), project: String(pTok))
        case (false, false):
            L10n.newSessionLocation(project: String(pTok))
        }

        var result: [Piece] = []
        var buffer = ""
        var index = 0
        func flush() {
            let trimmed = buffer.trimmingCharacters(in: .whitespaces)
            if !trimmed.isEmpty {
                result.append(.text(index, trimmed))
                index += 1
            }
            buffer = ""
        }
        for ch in raw {
            switch ch {
            case mTok:
                flush()
                result.append(.machine(index))
                index += 1
            case pTok:
                flush()
                result.append(.project(index))
                index += 1
            case cTok:
                flush()
                result.append(.cli(index))
                index += 1
            default:
                buffer.append(ch)
            }
        }
        flush()
        return result
    }

    private var uiFont: UIFont {
        UIFont.systemFont(ofSize: max(1, fontSize), weight: .semibold)
    }

    var body: some View {
        let projLabel = vm.projectName.rendered().or(projectName(vm.projectKey))
        let agents = vm.availableAgents.map(\.agent)
        let currentAgent = vm.config.agent
        let cliLabel = vm.agentName.isEmpty ? agentName(currentAgent) : vm.agentName
        let cliSelectable = agents.count > 1
        let baselineOffset = Self.verticalHitPad + uiFont.ascender

        FlowRowLayout(spacing: 9, lineSpacing: 4, baselineAligned: true) {
            ForEach(pieces) { piece in
                switch piece {
                case .text(let id, let word):
                    plainWord(id: id, word, color: DS.ink2, selectable: false)
                        .alignmentGuide(.firstTextBaseline) { _ in baselineOffset }
                case .machine(let id):
                    if vm.machineSelectable {
                        Button(action: onMachine) {
                            pickerToken(id: id, vm.machineName, selectable: true)
                        }
                        .buttonStyle(PressScale())
                        .alignmentGuide(.firstTextBaseline) { _ in baselineOffset }
                        .accessibilityLabel(L10n.newSessionIosComputerLabel(name: vm.machineName))
                        .accessibilityHint(L10n.newSessionIosChangeComputer())
                        .accessibilityIdentifier(newTaskMachineID)
                    } else {
                        plainWord(id: id, vm.machineName, color: DS.ink, selectable: false)
                            .alignmentGuide(.firstTextBaseline) { _ in baselineOffset }
                            .accessibilityIdentifier(newTaskMachineID)
                    }
                case .project(let id):
                    if projectSelectable {
                        Button(action: onProject) {
                            pickerToken(id: id, projLabel, selectable: true)
                        }
                        .buttonStyle(PressScale())
                        .alignmentGuide(.firstTextBaseline) { _ in baselineOffset }
                        .accessibilityLabel(L10n.newSessionProjectLabel(name: projLabel))
                        .accessibilityHint(L10n.newSessionIosChangeProject())
                        .accessibilityIdentifier(newTaskProjectID)
                    } else {
                        plainWord(id: id, projLabel, color: DS.ink, selectable: false)
                            .alignmentGuide(.firstTextBaseline) { _ in baselineOffset }
                            .accessibilityIdentifier(newTaskProjectID)
                    }
                case .cli(let id):
                    if cliSelectable {
                        pickerToken(id: id, cliLabel, selectable: true)
                            .overlay {
                                Menu {
                                    ForEach(agents, id: \.self) { a in
                                        Button {
                                            Haptics.selection()
                                            onSelectAgent(a)
                                        } label: {
                                            if a == currentAgent {
                                                Label(agentName(a), systemImage: "checkmark")
                                            } else {
                                                Text(agentName(a))
                                            }
                                        }
                                    }
                                } label: {
                                    Color.clear
                                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                                        .contentShape(Rectangle())
                                }
                                .accessibilityLabel(L10n.newSessionIosCliNamed(name: cliLabel))
                                .accessibilityIdentifier(newTaskCliID)
                            }
                            .alignmentGuide(.firstTextBaseline) { _ in baselineOffset }
                    } else {
                        plainWord(id: id, cliLabel, color: DS.ink, selectable: false)
                            .alignmentGuide(.firstTextBaseline) { _ in baselineOffset }
                            .accessibilityIdentifier(newTaskCliID)
                    }
                }
            }
        }
        .coordinateSpace(name: wideSentenceCoordinateSpace)
        .onPreferenceChange(WideSentenceTokenMetricsKey.self) { metrics in
            onMeasuredTokens?(metrics.sorted { $0.id < $1.id })
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func measuredSentenceText(id: Int, label: String, color: Color, selectable: Bool) -> some View {
        let ascender = uiFont.ascender
        return Text(label)
            .font(.system(size: max(1, fontSize), weight: .semibold))
            .foregroundStyle(color)
            .lineLimit(1)
            .background {
                GeometryReader { geo in
                    let frame = geo.frame(in: .named(wideSentenceCoordinateSpace))
                    Color.clear.preference(
                        key: WideSentenceTokenMetricsKey.self,
                        value: [
                            WideSentenceTokenMetric(
                                id: id,
                                label: label,
                                selectable: selectable,
                                frameInSentence: frame,
                                baselineY: frame.minY + ascender
                            ),
                        ]
                    )
                }
            }
    }

    private func plainWord(id: Int, _ label: String, color: Color, selectable: Bool) -> some View {
        measuredSentenceText(id: id, label: label, color: color, selectable: selectable)
            .padding(.vertical, Self.verticalHitPad)
    }

    private func pickerToken(id: Int, _ label: String, selectable: Bool) -> some View {
        let chevronBaselineOffset = fontSize * 0.22
        return HStack(alignment: .firstTextBaseline, spacing: 5) {
            measuredSentenceText(id: id, label: label, color: DS.ink, selectable: selectable)
            Image(systemName: "chevron.down")
                .font(.system(size: max(1, chevronSize), weight: .bold))
                .foregroundStyle(DS.ink.opacity(0.7))
                .alignmentGuide(.firstTextBaseline) { d in
                    d[VerticalAlignment.center] + chevronBaselineOffset
                }
        }
        .padding(.vertical, Self.verticalHitPad)
        .contentShape(Rectangle())
    }
}
