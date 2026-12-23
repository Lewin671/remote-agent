// Wide window floating sidebar controls & empty main-area composer.
import RACore
import RAProto
import SwiftUI

/// 新任务 or 新定时 at the top of the sidebar, in place of the phone's floating button.
struct SidebarCreate {
    var enabled: Bool
    var primary = false
    var action: () -> Void
}

/// Controls the collapsible floating wide sidebar (`⌃⌘S` or `sidebar.left` button).
struct WideSidebarControl {
    var isCollapsed: Bool
    var toggle: () -> Void
}

extension EnvironmentValues {
    /// Set on a first-level page drawn as the sidebar.
    @Entry var sidebarCreate: SidebarCreate?
    /// Set across the wide split window so both the sidebar header and collapsed detail header can toggle it.
    @Entry var wideSidebarControl: WideSidebarControl?
}

/// 44 × 44 pt `sidebar.left` button: top-right of the floating sidebar when expanded,
/// top-left of the detail navigation bar (`44 pt` glass circle) when collapsed.
struct SidebarToggleButton: View {
    let isCollapsed: Bool
    let action: () -> Void
    @Environment(\.accessibilityReduceTransparency) private var opaque
    @Environment(\.colorScheme) private var scheme

    var spokenLabel: String { L10n.homeSidebar() }
    var spokenValue: String { isCollapsed ? L10n.projectsIosCollapsed() : L10n.projectsIosExpanded() }

    var body: some View {
        Button(action: action) {
            Image(systemName: "sidebar.left")
                .scaledFont(17, weight: .medium, relativeTo: .body)
                .foregroundStyle(DS.ink)
                .frame(width: DS.minHit, height: DS.minHit)
                .modifier(CollapsedToggleFallbackSurface(active: isCollapsed && !Glass.system, opaque: opaque, dark: scheme == .dark))
                .contentShape(Rectangle())
        }
        .buttonStyle(PressScale())
        .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spokenLabel)
        .accessibilityValue(spokenValue)
        .accessibilityAddTraits(.isButton)
        .accessibilityIdentifier("sidebar-toggle")
    }
}

private struct CollapsedToggleFallbackSurface: ViewModifier {
    let active: Bool
    let opaque: Bool
    let dark: Bool

    func body(content: Content) -> some View {
        if !active {
            content
        } else if opaque {
            content
                .background(DS.pop, in: Circle())
                .overlay { Circle().strokeBorder(DS.hair, lineWidth: 0.5) }
        } else {
            content
                .background(dark ? DS.soft : DS.glass, in: Circle())
                .specularRim(Circle())
        }
    }
}

/// The 34 pt icon circle button (`44 × 44` hit target) at the top-right of the wide sidebar:
/// `DS.soft` ground normally, `DS.pri` solid highlight when there are no sessions/tasks yet.
struct SidebarCreateButton: View {
    let create: SidebarCreate
    let schedules: Bool

    var body: some View {
        let label = schedules ? L10n.homeNewSchedule() : L10n.homeNewTask()
        let fg = create.primary ? DS.priInk : DS.ink
        let bg = create.primary ? DS.pri : DS.soft
        Button(action: create.action) {
            Group {
                if schedules {
                    Image(systemName: "plus")
                } else {
                    Image(systemName: "square.and.pencil")
                }
            }
            .scaledFont(15.5, weight: .semibold, relativeTo: .subheadline)
            .foregroundStyle(fg)
            .frame(width: 34, height: 34)
            .background(bg, in: Circle())
            .frame(width: DS.minHit, height: DS.minHit)
            .contentShape(Rectangle())
        }
        .buttonStyle(PressScale())
        .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
        .fixedSize()
        .disabled(!create.enabled)
        .opacity(create.enabled ? 1 : 0.4)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(label)
        .accessibilityAddTraits(.isButton)
        .accessibilityIdentifier(sidebarNewButtonID)
    }
}

private let sidebarNewButtonID = "new-button"
private let sidebarSettingsID = "settings-button"

/// 会话 / 定时 segmented control (`34 pt`, with 7 pt unselected indicator dot) + bare `34 pt` gear icon
/// (no circular background or specular rim inside the glass sidebar)
/// at the bottom of the floating wide sidebar, plus an optional connection strip when offline.
struct SidebarFooter: View {
    @Binding var tab: MainTab
    var sessionsDot: PBCoreTabDotKind = .none
    var schedulesDot: PBCoreTabDotKind = .none
    var statusView: PBCoreConnectionStatusView = PBCoreConnectionStatusView()
    var connection: PBConnectionViewModel = PBConnectionViewModel()
    @Environment(Navigator.self) private var nav
    @Environment(\.colorScheme) private var scheme
    @Environment(\.accessibilityReduceMotion) private var still
    @Namespace private var slider
    @State private var details = false

    private var disconnectedBadge: String {
        guard statusView.state != .connected && statusView.state != .unspecified else { return "" }
        return statusView.sidebarBadgeText.rendered()
    }

    var body: some View {
        VStack(spacing: 6) {
            let badge = disconnectedBadge
            if !badge.isEmpty {
                Button {
                    details = true
                } label: {
                    HStack(spacing: 7) {
                        if statusView.state == .connecting || statusView.state == .reconnecting {
                            ProgressView().controlSize(.mini).tint(DS.ink2)
                        } else {
                            Image(systemName: "icloud.slash")
                                .scaledFont(12.5, weight: .medium, relativeTo: .caption)
                                .foregroundStyle(DS.ink2)
                                .accessibilityHidden(true)
                        }
                        Text(badge)
                            .scaledFont(12.5, weight: .medium, relativeTo: .caption)
                            .foregroundStyle(DS.ink)
                            .lineLimit(1)
                            .frame(maxWidth: .infinity, alignment: .leading)
                        Text(L10n.commonDetails())
                            .scaledFont(12.5, weight: .semibold, relativeTo: .caption)
                            .foregroundStyle(DS.link)
                            .lineLimit(1)
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 6)
                    .frame(minHeight: 32)
                    .background(DS.soft, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    .contentShape(Rectangle())
                }
                .buttonStyle(PressScale())
            }

            HStack(spacing: 6) {
                HStack(spacing: 0) {
                    segment(.home, label: L10n.homeSessionsTab(), dot: sessionsDot)
                    segment(.schedules, label: L10n.homeSchedulesTab(), dot: schedulesDot)
                }
                .padding(3)
                .frame(maxWidth: .infinity, minHeight: 34)
                .background(DS.soft, in: Capsule())

                Button {
                    nav.open(.settings)
                } label: {
                    Image(systemName: "gearshape")
                        .scaledFont(18, weight: .medium, relativeTo: .body)
                        .foregroundStyle(DS.ink)
                        .frame(minWidth: 34, minHeight: 34)
                        .frame(minWidth: DS.minHit, minHeight: DS.minHit)
                        .contentShape(Rectangle())
                }
                .buttonStyle(PressScale())
                .accessibilityLabel(L10n.commonSettings())
                .accessibilityIdentifier(sidebarSettingsID)
            }
        }
        .padding(.horizontal, 8)
        .padding(.top, 4)
        .padding(.bottom, 8)
        .kitSheet(isPresented: $details) {
            ServerDetails(connection: connection) { details = false }
        }
    }

    private func segment(_ which: MainTab, label: String, dot: PBCoreTabDotKind) -> some View {
        let on = tab == which
        return Button {
            guard !on else { return }
            Haptics.selection()
            withAnimation(still ? nil : Motion.enter()) {
                tab = which
                nav.path.removeAll()
            }
        } label: {
            HStack(spacing: 5) {
                Text(label)
                    .scaledFont(13, weight: .semibold, relativeTo: .footnote)
                if !on && dot != .none {
                    TabIndicatorDot(kind: dot)
                }
            }
            .foregroundStyle(on ? DS.ink : DS.ink2)
            .padding(.vertical, 4)
            .frame(maxWidth: .infinity, minHeight: 28)
            .background {
                if on {
                    Capsule()
                        .fill(DS.segOn)
                        .overlay {
                            if scheme == .dark {
                                Capsule().strokeBorder(Color.white.opacity(0.16), lineWidth: 0.5)
                            }
                        }
                        .shadow(color: DS.thumbShadow(dark: scheme == .dark), radius: 3, y: 1.5)
                        .matchedGeometryEffect(id: "sidebar-tab", in: slider)
                }
            }
            .contentShape(Capsule())
            .frame(minHeight: DS.minHit)
        }
        .buttonStyle(PressScale())
        .accessibilityAddTraits(on ? [.isButton, .isSelected] : .isButton)
        .accessibilityIdentifier("tab-" + which.rawValue)
    }
}

/// The main area on a wide window when nothing is pushed in the detail `NavigationStack`:
/// - On `.home` with an available project and online computer: inline new-task composer.
/// - Otherwise: clean centred empty state (`添加设备` / `选一个定时任务`).
struct WideEmpty: View {
    let tab: MainTab
    @Environment(Navigator.self) private var nav
    @Environment(AccountContext.self) private var context
    @Environment(\.wideSidebarControl) private var wideSidebarControl
    @State private var selectedKey = ""
    @State private var selectedMachine: String?
    @State private var modelOpen = false
    @State private var settings: ProjectSettingsRequest?
    @State private var picking = false
    @State private var browsing = false

    private func defaultProjectKey(from home: PBCoreHomeViewModel) -> String {
        if !home.scopeKey.isEmpty { return home.scopeKey }
        if let pinned = home.sidebarProjects.pinned.first?.key, !pinned.isEmpty { return pinned }
        if let other = home.sidebarProjects.others.first?.key, !other.isEmpty { return other }
        if let menu = home.scopeMenu.first(where: { !$0.allProjects && !$0.key.isEmpty })?.key { return menu }
        return ""
    }

    static func showsInlineNewSession(tab: MainTab, resolvedProjectKey: String) -> Bool {
        tab == .home && !resolvedProjectKey.isEmpty
    }

    var body: some View {
        let home = context.core.home
        let resolvedKey = selectedKey.isEmpty ? defaultProjectKey(from: home) : selectedKey
        Group {
            if tab == .schedules {
                Text(L10n.homeIosChooseTask())
                    .font(.subheadline)
                    .foregroundStyle(DS.ink2)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if Self.showsInlineNewSession(tab: tab, resolvedProjectKey: resolvedKey) {
                NewSessionBox(
                    key: resolvedKey,
                    focus: false,
                    focusTrigger: nav.wideNewTaskFocusTrigger,
                    unconsumedFocusTrigger: nav.unconsumedWideNewTaskFocusTrigger,
                    onConsumeFocusTrigger: { nav.consumeWideNewTaskFocus($0) },
                    onMachine: { settings = ProjectSettingsRequest(page: .machine) },
                    onMachineSettings: { id in nav.open(.machine(id: id)) },
                    onEnableAgent: { id, agent in
                        nav.open(.machine(id: id, initialCliAgent: MachineScreenContent<EmptyView>.agentSlug(agent)))
                    },
                    onMachineStatus: { id in nav.open(.machineStatus(id: id)) },
                    sheet: NewTaskChrome(
                        modelOpen: $modelOpen,
                        wideInline: true,
                        onMachine: { settings = ProjectSettingsRequest(page: .machine) },
                        onProject: { picking = true },
                        onClose: {}
                    )
                )
                .task(id: "\(resolvedKey):\(selectedMachine ?? "")") {
                    await context.coreHost.showNewSession(projectKey: resolvedKey)
                    if let selectedMachine, !selectedMachine.isEmpty {
                        await context.coreHost.dispatch(PBCoreEvent.with {
                            $0.navigation.newSessionSelectMachine.machineID = selectedMachine
                        })
                    }
                }
            } else {
                wideFallbackEmpty(home: home)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background { ClearNavigationBackground() }
        .navigationBarTitleDisplayMode(.inline)
        .toolbarBackground(.hidden, for: .navigationBar)
        .toolbar {
            if let ctrl = wideSidebarControl, ctrl.isCollapsed {
                ToolbarItem(placement: .topBarLeading) {
                    SidebarToggleButton(isCollapsed: true, action: ctrl.toggle)
                }
            }
        }
        .onChange(of: home.scopeKey) { _, next in
            if !next.isEmpty {
                selectedKey = next
                selectedMachine = nil
            }
        }
        .kitSheet(item: $settings) { request in
            CoreProjectSettingsSheet(open: request.page) { settings = nil }
        }
        .kitSheet(isPresented: $picking, size: .large, onDismiss: { browsing = false }) {
            Group {
                if browsing {
                    SheetHead(L10n.projectsNewChooseDirectory(), onBack: { browsing = false })
                    CoreDirPicker(pickerKey: "wide-new-task", forNewTask: true) { pickedMachine, path in
                        choose(path, on: pickedMachine)
                    }
                } else {
                    SheetHead(L10n.newSessionIosWhere(), action: L10n.commonCancel(), onAction: { picking = false })
                    CoreProjectPickList(
                        listing: context.core.manageProjects.listing,
                        onSearch: { q in context.dispatch { $0.navigation.projectSetSearch.query = q } },
                        onPick: { choose($0, on: nil) },
                        onNew: { browsing = true }
                    )
                }
            }
            .task { await context.coreHost.setManageActive(true) }
            .onDisappear { Task { await context.coreHost.setManageActive(false) } }
        }
    }

    @ViewBuilder
    private func wideFallbackEmpty(home: PBCoreHomeViewModel) -> some View {
        let empty = home.empty
        if empty.kind == .loading {
            ProgressView().tint(DS.ink2)
        } else if empty.kind != .none && empty.kind != .unspecified {
            VStack(spacing: 0) {
                Text(home.headline.title.rendered())
                    .scaledFont(24, weight: .semibold, relativeTo: .title2)
                    .foregroundStyle(DS.ink)
                    .multilineTextAlignment(.center)
                let msg = empty.message.rendered()
                if !msg.isEmpty {
                    Text(msg)
                        .scaledFont(16.5, relativeTo: .body)
                        .lineSpacing(4)
                        .foregroundStyle(DS.ink2)
                        .multilineTextAlignment(.center)
                        .padding(.top, 8)
                }
                if empty.canAddDevice {
                    Btn(L10n.homeAddDevice(), kind: .primary, fill: false) {
                        nav.open(.addDevice())
                    }
                    .padding(.top, 20)
                } else if empty.canRetry {
                    Btn(L10n.commonRetry(), kind: .secondary, fill: false) {
                        context.dispatch { $0.navigation.homeRetryLoad = PBCoreHomeRetryLoadAction() }
                    }
                    .padding(.top, 20)
                }
            }
            .frame(maxWidth: 460)
            .padding(32)
        } else {
            Text(L10n.homeIosChooseSession())
                .font(.subheadline)
                .foregroundStyle(DS.ink2)
        }
    }

    private func choose(_ next: String, on nextMachine: String?) {
        picking = false
        browsing = false
        selectedKey = next
        selectedMachine = nextMachine
        Task {
            await context.coreHost.dispatch(PBCoreEvent.with {
                $0.navigation.newSessionSelectProject.projectKey = next
            })
            if let nextMachine, !nextMachine.isEmpty {
                await context.coreHost.dispatch(PBCoreEvent.with {
                    $0.navigation.newSessionSelectMachine.machineID = nextMachine
                })
            }
        }
    }
}
