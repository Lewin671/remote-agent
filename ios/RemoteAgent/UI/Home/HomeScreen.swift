// 会话主页 (`design.md` §3, §4, §5; `home.html`):
// - Phone: scope title + downward chevron, settings gear round button, one-sentence status subtitle,
//   optional notice cards (radius 22), optional filter pill (>8 sessions), two-column equal-size tiles
//   (collapsing to 1 column at Dynamic Type ≥150%), plain-text ended date groups, and centred empty state.
// - Wide sidebar: 44 pt header with scope picker, inline search button, 新任务 pill, waiting/running
//   52 pt rows with 28 pt CLI circles, and 34 pt ended date-group rows.
import RACore
import RAProto
import SwiftUI

private let scopeChevronSymbol = "chevron.down"
private let manageChevronSymbol = "chevron.right"
private let searchOpenSymbol = "xmark"
private let searchClosedSymbol = "magnifyingglass"

private struct EndSessionTarget: Equatable {
    let id: String
    let title: String
}

struct HomeScreen: View {
    var onStartFirst: () -> Void = {}
    @Environment(Navigator.self) private var nav
    @Environment(AccountContext.self) private var context
    @State private var menu = ["scope", "browse"].contains(HomeLaunch.value("-homeSheet"))
    @State private var browsing = HomeLaunch.value("-homeSheet") == "browse"
    @State private var allAttention = HomeLaunch.flag("-homeExpand")
    @State private var allRunning = HomeLaunch.flag("-homeExpand")
    @State private var filterText = HomeLaunch.value("-homeFilter") ?? ""
    @State private var renameSessionID: String?
    @State private var endTarget: EndSessionTarget?

    private var activeRouteSessionID: String? {
        if case .session(let sid, _)? = nav.path.first {
            return sid
        }
        return nil
    }

    var body: some View {
        let home = context.core.home
        let settings = context.core.settings
        let sessionActions = HomeSessionContextActions(
            onOpenTerminal: { sid in
                nav.open(.session(id: sid, terminal: true))
            },
            onRename: { sid in
                Task { await context.coreHost.openSession(sid, refreshModels: false) }
                renameSessionID = sid
            },
            onInterrupt: { sid in
                Task { await context.coreHost.sessionSimpleCommand(sessionID: sid, kind: .interrupt) }
            },
            onFork: { sid in
                Task { await context.coreHost.sessionSimpleCommand(sessionID: sid, kind: .fork) }
            },
            onAbandonFork: { sid, slotKey in
                Task { await context.coreHost.abandonSessionCommand(sessionID: sid, slotKey: slotKey) }
            },
            onEnd: { sid, title in
                Task { await context.coreHost.openSession(sid, refreshModels: false) }
                endTarget = EndSessionTarget(id: sid, title: title)
            }
        )

        HomeContent(
            home: home,
            settings: settings,
            connection: context.core.connection,
            sessionMenus: context.core.homeSessionMenus,
            activeSessionID: activeRouteSessionID,
            allAttention: $allAttention,
            allRunning: $allRunning,
            filterText: $filterText,
            sessionActions: sessionActions,
            onOpenScope: { menu = true },
            onRetryLoad: { context.dispatch { $0.navigation.homeRetryLoad = PBCoreHomeRetryLoadAction() } },
            onLoadMoreEnded: { context.dispatch { $0.navigation.homeLoadMoreEnded = PBCoreHomeLoadMoreEndedAction() } },
            onOpenAddDevice: { nav.open(.addDevice()) },
            onStartFirst: onStartFirst,
            onOpenSecurity: { nav.open(.accountSecurity) }
        )
        .onChange(of: home.scopeKey) { _, _ in
            if filterText != home.filterQuery {
                filterText = home.filterQuery
            }
        }
        .onChange(of: filterText, initial: true) { _, query in
            if query != home.filterQuery {
                context.dispatch { $0.navigation.homeSetFilter.query = query }
            }
        }
        .task {
            await context.coreHost.showHome()
        }
        .kitSheet(isPresented: $menu, size: browsing || home.sidebarProjects.canSearch ? .large : .fit, onDismiss: {
            browsing = false
        }) {
            HomeScopeSheet(
                home: home,
                browsing: $browsing,
                onClose: { menu = false }
            )
        }
        .sessionRename(
            isPresented: Binding(
                get: { renameSessionID != nil },
                set: { if !$0 { renameSessionID = nil } }
            ),
            sessionID: renameSessionID ?? ""
        )
        .confirm(
            isPresented: Binding(
                get: { endTarget != nil },
                set: { if !$0 { endTarget = nil } }
            ),
            title: L10n.sessionEndTitle(),
            text: endSessionConfirmNote,
            confirm: L10n.sessionEnd(),
            danger: true
        ) {
            if let target = endTarget {
                let sid = target.id
                endTarget = nil
                Task { await context.coreHost.sessionSimpleCommand(sessionID: sid, kind: .stop) }
            }
        }
        .homeLaunchTweaks()
        .debugSignal("home.scope") {
            if let target = HomeLaunch.value("-homeScopeTarget") {
                context.dispatch { $0.navigation.homeSetScope.scopeKey = target == "all" ? "" : target }
            }
        }
    }

    private var endSessionConfirmNote: String {
        guard let target = endTarget else { return "" }
        if let vm = context.core.sessions[target.id] {
            if vm.actions.hasEndConfirmNote {
                return vm.actions.endConfirmNote.rendered()
            }
            let agent = vm.header.agentName.isEmpty ? agentName(vm.header.agent) : vm.header.agentName
            let computer = vm.header.hasComputerName ? vm.header.computerName.rendered() : L10n.commonUnknownComputer()
            return L10n.sessionEndNote(agent: agent, name: computer)
        }
        return target.title
    }
}

/// Pure presentation body for `HomeScreen`, driven solely by `PBCoreHomeViewModel`.
struct HomeContent: View {
    let home: PBCoreHomeViewModel
    var settings: PBSettingsViewModel = PBSettingsViewModel()
    var connection: PBConnectionViewModel = PBConnectionViewModel()
    var sessionMenus: [String: PBSessionViewModel] = [:]
    var activeSessionID: String? = nil
    @Binding var allAttention: Bool
    @Binding var allRunning: Bool
    @Binding var filterText: String
    var sessionActions = HomeSessionContextActions()
    var onOpenScope: () -> Void = {}
    var onRetryLoad: () -> Void = {}
    var onLoadMoreEnded: () -> Void = {}
    var onOpenAddDevice: () -> Void = {}
    var onStartFirst: () -> Void = {}
    var onOpenSecurity: () -> Void = {}

    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.sidebarCreate) private var sidebarCreate
    @State private var sidebarSearchOpen = false

    private var sidebar: Bool { sidebarCreate != nil }

    var body: some View {
        if sidebar {
            sidebarBody
        } else {
            phoneBody
        }
    }

    // MARK: - Phone Home

    private var phoneBody: some View {
        let tiles = home.tiles
        let hasBanners = !home.banners.isEmpty
        let hasDisk = !settings.diskReminders.isEmpty
        let hasNotices = hasBanners || hasDisk
        let showFilter = home.canFilter || !filterText.isEmpty
        let isPureEmpty = tiles.isEmpty && home.endedGroups.isEmpty && !hasNotices && !showFilter
            && home.empty.kind != .none && home.empty.kind != .unspecified

        return GeometryReader { viewport in
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    if hasBanners {
                        HomeNotices(
                            banners: home.banners,
                            onOpenSecurity: onOpenSecurity,
                            onRetryLoad: onRetryLoad
                        )
                        .padding(.horizontal, DS.Space.card)
                        .padding(.bottom, hasDisk ? 8 : 12)
                    }
                    if hasDisk {
                        HomeDiskReminders(reminders: settings.diskReminders)
                            .padding(.bottom, 12)
                    }
                    if showFilter {
                        FilterField(text: $filterText)
                            .padding(.horizontal, DS.Space.card)
                            .padding(.bottom, 12)
                            .accessibilityIdentifier("title-filter")
                    }
                    if isPureEmpty {
                        phoneEmptySection
                            .frame(minHeight: max(260, viewport.size.height - 96))
                    } else {
                        phoneEmptySection
                        if !tiles.isEmpty {
                            TileGridLayout(
                                columns: typeSize.isAccessibilitySize ? 1 : 2,
                                spacing: DS.Space.grid,
                                minRowHeight: 106
                            ) {
                                ForEach(tiles, id: \.listID) { tile in
                                    HomeTileView(
                                        tile: tile,
                                        menuVM: sessionMenus[tile.sessionID],
                                        actions: sessionActions
                                    )
                                }
                            }
                            .padding(.horizontal, DS.Space.card)
                        }
                        endedSections
                        tailSection
                    }
                }
                .padding(.bottom, 24)
                .frame(maxWidth: DS.column)
                .frame(maxWidth: .infinity)
                .animation(reduceMotion ? nil : Motion.enter(Motion.base), value: timelineAnimationIDs)
            }
            .scrollContentBackground(.hidden)
            .scrollDismissesKeyboard(.immediately)
            .defaultScrollAnchor(HomeLaunch.flag("-homeEnd") ? .bottom : .top)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .modifier(PhoneHeaderInset(
                home: home,
                connection: connection,
                onScope: onOpenScope
            ))
        }
    }

    @ViewBuilder private var phoneEmptySection: some View {
        let empty = home.empty
        if empty.kind == .loading {
            ProgressView()
                .tint(DS.ink2)
                .frame(maxWidth: .infinity)
                .padding(.vertical, 48)
        } else if empty.kind != .none && empty.kind != .unspecified {
            let rawHeading = home.headline.title.rendered()
            let heading = rawHeading.isEmpty ? L10n.homeNoSessions() : rawHeading
            let msg = empty.message.rendered()
            VStack(spacing: 0) {
                Text(heading)
                    .font(.system(size: 24, weight: .semibold))
                    .foregroundStyle(DS.ink)
                    .multilineTextAlignment(.center)
                    .accessibilityAddTraits(.isHeader)
                if !msg.isEmpty {
                    Text(msg)
                        .font(.system(size: 16.5))
                        .lineSpacing(4)
                        .foregroundStyle(DS.ink2)
                        .multilineTextAlignment(.center)
                        .padding(.top, 8)
                }
                if empty.canAddDevice {
                    Btn(L10n.homeAddDevice(), kind: .primary, fill: false, action: onOpenAddDevice)
                        .padding(.top, 20)
                } else if empty.canRetry {
                    Btn(L10n.commonRetry(), kind: .secondary, fill: false, action: onRetryLoad)
                        .padding(.top, 20)
                }
                // Note: when `empty.canStartFirst` is true (computers exist, 0 sessions),
                // `design.md` §3 promotes the bottom bar's `新任务` capsule to solid primary (`DS.pri`)
                // and omits any duplicate button in the centre of the page.
            }
            .padding(.horizontal, 44)
            .padding(.vertical, 28)
            .frame(maxWidth: .infinity)
        }
    }

    @ViewBuilder private var endedSections: some View {
        ForEach(home.endedGroups, id: \.groupKey) { group in
            SectionTitle(title: group.label.rendered(), dated: true)
            ForEach(group.items.map { EndedEntry(group: group.groupKey, row: $0) }) { entry in
                HomeEndedRow(row: entry.row)
            }
        }
    }

    // MARK: - Wide Sidebar Home

    private var sidebarBody: some View {
        let sidebarBanners = home.banners.filter(\.showInSidebar)
        let showFilterBar = sidebarSearchOpen || !filterText.isEmpty
        return VStack(spacing: 0) {
            if let create = sidebarCreate {
                SidebarHomeHeader(
                    scopeSelectable: home.scopeSelectable,
                    scopeTitle: home.scopeTitle.rendered().or(L10n.homeAllProjects()),
                    canSearch: home.canFilter || !home.tiles.isEmpty || !home.endedGroups.isEmpty || !filterText.isEmpty,
                    searchOpen: showFilterBar,
                    create: create,
                    onScope: onOpenScope,
                    onToggleSearch: {
                        withAnimation(reduceMotion ? nil : Motion.enter(Motion.fast)) {
                            if showFilterBar {
                                filterText = ""
                                sidebarSearchOpen = false
                            } else {
                                sidebarSearchOpen = true
                            }
                        }
                    }
                )
            }
            if showFilterBar {
                FilterField(text: $filterText)
                    .padding(.horizontal, 8)
                    .padding(.bottom, 6)
                    .accessibilityIdentifier("title-filter")
            }
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 2) {
                    if !sidebarBanners.isEmpty {
                        HomeNotices(
                            banners: sidebarBanners,
                            onOpenSecurity: onOpenSecurity,
                            onRetryLoad: onRetryLoad
                        )
                        .padding(.top, 4)
                        .padding(.bottom, 6)
                    }
                    if !settings.diskReminders.isEmpty {
                        HomeDiskReminders(reminders: settings.diskReminders, horizontalInset: 0)
                            .padding(.bottom, 6)
                    }
                    sidebarEmptySection
                    if !home.attention.isEmpty {
                        let waitingTitle = home.waitingSectionTitle.rendered()
                        SidebarGroupTitle(title: waitingTitle, first: true)
                        ForEach(home.attention, id: \.listID) { row in
                            SidebarSessionRow(
                                sessionID: row.sessionID,
                                agent: row.cli,
                                tone: .waiting,
                                title: row.title.rendered(),
                                secondLine: row.secondLine.rendered(),
                                time: row.time.rendered(),
                                selected: row.selected || activeSessionID == row.sessionID,
                                menuVM: sessionMenus[row.sessionID],
                                actions: sessionActions
                            )
                        }
                    }
                    if !home.running.isEmpty {
                        SidebarGroupTitle(title: L10n.homeLive(), first: home.attention.isEmpty)
                        ForEach(home.running, id: \.listID) { row in
                            let isRunning = row.tone == .live || row.status == .running || row.status == .starting
                            SidebarSessionRow(
                                sessionID: row.sessionID,
                                agent: row.agent,
                                tone: isRunning ? .running : .idle,
                                title: row.title.rendered(),
                                secondLine: row.secondLine.rendered(),
                                time: row.time.rendered(),
                                selected: row.selected || activeSessionID == row.sessionID,
                                menuVM: sessionMenus[row.sessionID],
                                actions: sessionActions
                            )
                        }
                    }
                    ForEach(Array(home.endedGroups.enumerated()), id: \.element.groupKey) { idx, group in
                        SidebarGroupTitle(
                            title: group.label.rendered(),
                            first: idx == 0 && home.attention.isEmpty && home.running.isEmpty
                        )
                        ForEach(group.items.map { EndedEntry(group: group.groupKey, row: $0) }) { entry in
                            SidebarEndedRow(
                                row: entry.row,
                                isSelected: activeSessionID == entry.row.sessionID
                            )
                        }
                    }
                    tailSection
                }
                .padding(.horizontal, 8)
                .padding(.bottom, 12)
            }
            .scrollContentBackground(.hidden)
            .scrollDismissesKeyboard(.immediately)
            .edgeFadeMask(.bottom, depth: 20)
        }
    }

    @ViewBuilder private var sidebarEmptySection: some View {
        let empty = home.empty
        if empty.kind == .loading {
            ProgressView()
                .tint(DS.ink2)
                .frame(maxWidth: .infinity)
                .padding(.vertical, 32)
        } else if empty.kind != .none && empty.kind != .unspecified,
                  home.attention.isEmpty && home.running.isEmpty && home.endedGroups.isEmpty {
            let msg = empty.message.rendered()
            if !msg.isEmpty {
                Text(msg)
                    .font(.system(size: 13.5))
                    .foregroundStyle(DS.ink2)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 14)
            }
        }
    }

    // MARK: - Tail & Tile Fallback

    @ViewBuilder private var tailSection: some View {
        let tail = home.endedTail
        let summaryText = tail.summaryText.rendered()
        let tailText = tail.text.rendered()
        let horizontalInset: CGFloat = sidebar ? 10 : DS.Space.page
        if !summaryText.isEmpty || (tail.kind != .unspecified && !tailText.isEmpty) {
            VStack(alignment: .leading, spacing: 6) {
                if !summaryText.isEmpty {
                    Text(summaryText)
                        .font(.subheadline)
                        .foregroundStyle(DS.ink2)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                if tail.kind == .loading || tail.kind == .offline || tail.kind == .failed {
                    EarlierTail(tailText, retry: tail.retry, onRetry: onRetryLoad)
                } else if tail.canLoadMore, !tailText.isEmpty {
                    Button(action: onLoadMoreEnded) {
                        Text(tailText)
                            .font(.subheadline)
                            .foregroundStyle(DS.ink2)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                    .buttonStyle(PressStyle())
                } else if !tailText.isEmpty {
                    Text(tailText)
                        .font(.subheadline)
                        .foregroundStyle(DS.ink2)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
            }
            .padding(.horizontal, horizontalInset)
            .padding(.top, 13)
            .padding(.bottom, 4)
            .accessibilityIdentifier("timeline-tail")
            .task(id: tail.autoLoadToken) {
                if !tail.autoLoadToken.isEmpty {
                    onLoadMoreEnded()
                }
            }
        }
    }

    private var timelineAnimationIDs: [String] {
        var ids = home.tiles.map { "\($0.sessionID):\($0.state.rawValue)" }
        for g in home.endedGroups {
            ids.append("grp:\(g.groupKey)")
            ids += g.items.map { EndedEntry(group: g.groupKey, row: $0).id }
        }
        return ids
    }
}

// MARK: - Phone Header & Sidebar Header

private struct PhoneHeaderInset: ViewModifier {
    let home: PBCoreHomeViewModel
    let connection: PBConnectionViewModel
    let onScope: () -> Void

    func body(content: Content) -> some View {
        content
            .edgeFadeMask(.top, depth: 20)
            .safeAreaInset(edge: .top, spacing: 0) {
                HomePhoneHeader(home: home, connection: connection, onScope: onScope)
            }
    }
}

/// Phone Home header (`home.html` `.top`):
/// - Left (`24pt`): Scope name (`33pt bold`) + downward chevron (`18pt semibold`), and 1-sentence status subtitle (`16pt`).
/// - Right (`16pt`): 44 pt round `gearshape` button.
private struct HomePhoneHeader: View {
    let home: PBCoreHomeViewModel
    let connection: PBConnectionViewModel
    let onScope: () -> Void
    @Environment(Navigator.self) private var nav
    @ScaledMetric(relativeTo: .largeTitle) private var titleSize: CGFloat = 33
    @ScaledMetric(relativeTo: .body) private var subSize: CGFloat = 16
    @State private var details = false

    var body: some View {
        let scopeName = home.scopeTitle.rendered()
        let subText = home.subtitle.rendered()
        let showDetails = home.subtitleDetailsAction

        HStack(alignment: .top, spacing: 12) {
            VStack(alignment: .leading, spacing: 1) {
                if home.scopeSelectable {
                    Button(action: onScope) {
                        HStack(alignment: .firstTextBaseline, spacing: 6) {
                            Text(scopeName)
                                .font(.system(size: titleSize, weight: .bold))
                                .foregroundStyle(DS.ink)
                                .multilineTextAlignment(.leading)
                            Image(systemName: scopeChevronSymbol)
                                .font(.system(size: 16, weight: .bold))
                                .foregroundStyle(DS.ink)
                        }
                        .frame(minHeight: DS.minHit, alignment: .leading)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(PressScale())
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel(scopeName)
                    .accessibilityHint(L10n.homeIosChangeScope())
                    .accessibilityAddTraits([.isHeader, .isButton])
                    .accessibilityIdentifier("scope-title")
                } else {
                    Text(scopeName)
                        .font(.system(size: titleSize, weight: .bold))
                        .foregroundStyle(DS.ink)
                        .frame(minHeight: 42, alignment: .leading)
                        .accessibilityAddTraits(.isHeader)
                        .accessibilityIdentifier("scope-title")
                }

                if !subText.isEmpty || showDetails {
                    HStack(alignment: .firstTextBaseline, spacing: 10) {
                        if !subText.isEmpty {
                            Text(subText)
                                .font(.system(size: subSize))
                                .foregroundStyle(DS.ink.opacity(0.92))
                                .fixedSize(horizontal: false, vertical: true)
                                .accessibilityIdentifier("home-headline")
                        }
                        if showDetails {
                            LinkButton(L10n.commonDetails()) { details = true }
                                .font(.system(size: subSize, weight: .semibold))
                                .padding(.vertical, -10)
                        }
                    }
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            GlassIconButton("gearshape", label: L10n.commonSettings()) {
                nav.open(.settings)
            }
            .accessibilityIdentifier("settings-button")
        }
        .padding(.leading, DS.Space.page)
        .padding(.trailing, DS.Space.card)
        .padding(.top, 6)
        .padding(.bottom, 16)
        .kitSheet(isPresented: $details) {
            ServerDetails(connection: connection) { details = false }
        }
    }
}

/// Wide sidebar header (`home.html` `.sd .hd`): 44 pt tall, scope title (`19pt bold`) + chevron,
/// 34 pt search round button, and `新任务` `DS.soft` pill.
private struct SidebarHomeHeader: View {
    let scopeSelectable: Bool
    let scopeTitle: String
    let canSearch: Bool
    let searchOpen: Bool
    let create: SidebarCreate
    let onScope: () -> Void
    let onToggleSearch: () -> Void

    var body: some View {
        HStack(spacing: 2) {
            if scopeSelectable {
                Button(action: onScope) {
                    HStack(spacing: 4) {
                        Text(scopeTitle)
                            .font(.system(size: 19, weight: .bold))
                            .foregroundStyle(DS.ink)
                            .lineLimit(1)
                        Image(systemName: scopeChevronSymbol)
                            .font(.system(size: 13, weight: .bold))
                            .foregroundStyle(DS.ink)
                    }
                    .frame(minHeight: DS.minHit)
                    .contentShape(Rectangle())
                }
                .buttonStyle(PressScale())
                .accessibilityElement(children: .ignore)
                .accessibilityLabel(scopeTitle)
                .accessibilityHint(L10n.homeIosChangeScope())
                .accessibilityAddTraits([.isHeader, .isButton])
                .accessibilityIdentifier("scope-title")
            } else {
                Text(scopeTitle)
                    .font(.system(size: 19, weight: .bold))
                    .foregroundStyle(DS.ink)
                    .lineLimit(1)
                    .accessibilityAddTraits(.isHeader)
                    .accessibilityIdentifier("scope-title")
            }

            Spacer(minLength: 4)

            if canSearch {
                Button(action: onToggleSearch) {
                    Image(systemName: searchOpen ? searchOpenSymbol : searchClosedSymbol)
                        .font(.system(size: 16, weight: .medium))
                        .foregroundStyle(DS.ink)
                        .frame(width: 34, height: 34)
                        .background(searchOpen ? DS.sel : Color.clear, in: Circle())
                        .frame(minWidth: DS.minHit, minHeight: DS.minHit)
                        .contentShape(Rectangle())
                }
                .buttonStyle(PressScale())
                .accessibilityLabel(searchOpen ? L10n.homeClearFilter() : L10n.homeFilterTitle())
            }

            SidebarCreateButton(create: create, schedules: false)
        }
        .padding(.leading, 18)
        .padding(.trailing, 8)
        .padding(.top, 6)
        .padding(.bottom, 2)
    }
}

private struct SidebarGroupTitle: View {
    let title: String
    var first = false

    var body: some View {
        Text(title)
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(DS.ink2)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 10)
            .padding(.top, first ? 8 : 16)
            .padding(.bottom, 5)
            .accessibilityAddTraits(.isHeader)
    }
}

// MARK: - Notices & Scope Sheet

/// Notices under the header, rendered directly from Core's `PBCoreBannerView` list (`DS.card`, radius 22).
private struct HomeNotices: View {
    let banners: [PBCoreBannerView]
    let onOpenSecurity: () -> Void
    let onRetryLoad: () -> Void

    var body: some View {
        VStack(spacing: 8) {
            ForEach(banners, id: \.kind) { b in
                let msg = b.text.rendered()
                if !msg.isEmpty {
                    let act = b.actionLabel.rendered()
                    let clickable = !act.isEmpty && b.action != .unspecified
                    let tone: NoticeTone = b.errorTone ? .error : (b.warnTone ? .attention : .plain)
                    Notice(
                        msg,
                        tone: tone,
                        symbol: b.clockIcon ? "clock" : nil,
                        action: clickable ? act : nil,
                        onAction: clickable ? {
                            switch b.action {
                            case .openSecurity: onOpenSecurity()
                            case .retryLoad: onRetryLoad()
                            default: break
                            }
                        } : nil
                    )
                }
            }
        }
    }
}

/// 看哪个项目 (`answers.md` #9: project subtitle/path uses non-monospaced 13 pt `DS.ink2`).
private struct HomeScopeSheet: View {
    let home: PBCoreHomeViewModel
    @Binding var browsing: Bool
    let onClose: () -> Void
    @Environment(Navigator.self) private var nav
    @Environment(AccountContext.self) private var context

    var body: some View {
        if browsing {
            SheetHead(L10n.projectsNewChooseDirectory(), onBack: { browsing = false })
            CoreDirPicker(pickerKey: "home-scope") { machine, path in
                onClose()
                nav.open(.newProjectAt(machine: machine, path: path))
            }
        } else {
            SheetHead(L10n.homeChooseScope(), action: L10n.commonCancel(), onAction: onClose)
            CoreProjectList(
                listing: home.sidebarProjects,
                onSearch: { q in context.dispatch { $0.navigation.projectSetSearch.query = q } },
                onNew: { browsing = true },
                sheet: true
            ) {
                if let all = home.scopeMenu.first(where: { $0.allProjects }) {
                    Button {
                        choose("")
                    } label: {
                        HStack(spacing: 12) {
                            Avatar.all()
                            VStack(alignment: .leading, spacing: 0) {
                                Text(all.name.rendered()).font(.headline).foregroundStyle(DS.ink).lineLimit(1)
                                Text(all.subtitle.rendered()).font(.system(size: 13)).foregroundStyle(DS.ink2).lineLimit(1)
                            }
                            .frame(maxWidth: .infinity, alignment: .leading)
                            check(all.checked)
                        }
                        .padding(.vertical, 6)
                        .frame(minHeight: 52)
                    }
                    .buttonStyle(RowPressStyle())
                    .accessibilityAddTraits(all.checked ? .isSelected : [])
                }
            } row: { pr in
                let current = pr.key == home.scopeKey
                CoreProjectRow(row: pr, action: { choose(pr.key) }) { check(current) }
                    .accessibilityAddTraits(current ? .isSelected : [])
            }
            SheetGroup {
                Button {
                    onClose()
                    nav.open(.manageProjects)
                } label: {
                    HStack {
                        Text(L10n.homeManageProjects()).font(.body).foregroundStyle(DS.link)
                        Spacer(minLength: 8)
                        Image(systemName: manageChevronSymbol).font(.footnote.weight(.semibold)).foregroundStyle(DS.ink3).accessibilityHidden(true)
                    }
                    .padding(.horizontal, 2)
                    .frame(maxWidth: .infinity, minHeight: 52, alignment: .leading)
                    .contentShape(Rectangle())
                }
                .buttonStyle(RowPressStyle())
            }
        }
    }

    private func choose(_ scopeKey: String) {
        Haptics.selection()
        context.dispatch { $0.navigation.homeSetScope.scopeKey = scopeKey }
        onClose()
    }

    private func check(_ on: Bool) -> some View {
        let checkSymbol = "checkmark"
        return Image(systemName: checkSymbol).font(.body.weight(.semibold)).foregroundStyle(DS.link).opacity(on ? 1 : 0)
            .accessibilityHidden(true)
    }
}

#if DEBUG
#Preview("Home Timeline") {
    HomeContent(
        home: ScreenGoldens.home("home_timeline", index: 0),
        allAttention: .constant(false),
        allRunning: .constant(false),
        filterText: .constant("")
    )
}
#endif

private struct EndedEntry: Identifiable {
    let group: String
    let row: PBCoreEndedRowView
    var id: String { "end:\(group):\(row.sessionID)" }
}
