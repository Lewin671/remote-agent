import RACore
import RAProto
import SwiftUI

private let schedSettingsID = "schedules-settings"
private let schedTileIDPrefix = "schedule-tile-"
private let schedSidebarIDPrefix = "sidebar-schedule-"

struct ScheduleTaskContextTarget: Equatable {
    let machineID: String
    let taskID: String
}

/// 定时: renders `PBSchedulesViewModel` from Core (`tiles`, `subtitle`, `endedGroups` on phone;
/// floating sidebar rows on wide) and dispatches Core events.
struct SchedulesScreen: View {
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @Environment(\.sidebarCreate) private var create
    @State private var deleteTarget: ScheduleTaskContextTarget?

    private func operate(_ ref: ScheduleTaskContextTarget, _ op: PBScheduleOperationKind) {
        context.dispatch {
            $0.schedules.scheduleOperate = .with {
                $0.machineID = ref.machineID
                $0.taskID = ref.taskID
                $0.operation = op
            }
        }
    }

    var body: some View {
        let vm = context.core.schedules
        SchedulesContent(
            vm: vm,
            sidebarCreate: create,
            connectionBar: { ConnectionBar() },
            onRetryMachine: { mid in context.dispatch { $0.schedules.scheduleRefresh.value = mid } },
            onMarkAllRead: { context.dispatch { $0.schedules.scheduleMarkRead = .with { $0.allFresh = true } } },
            onOpenConnectionDetails: { nav.open(.connectionCheck) },
            onOpenSettings: { nav.open(.settings) },
            onOpenTile: { tile in
                let run = tile.activeRun
                if run.canOpenSession && !run.sessionID.isEmpty {
                    context.sessionStore.jumpToScheduledRun(run.sessionID, runID: run.runID, seq: run.firstSeq)
                    nav.open(.session(id: run.sessionID))
                    return
                }
                context.dispatch {
                    $0.schedules.scheduleSelectTask = .with {
                        $0.machineID = tile.machineID
                        $0.taskID = tile.taskID
                    }
                }
                nav.open(.schedule(machine: tile.machineID, id: tile.taskID))
            },
            onOpenTask: { item in
                let run = item.activeRun
                if run.canOpenSession && !run.sessionID.isEmpty {
                    context.sessionStore.jumpToScheduledRun(run.sessionID, runID: run.runID, seq: run.firstSeq)
                    nav.open(.session(id: run.sessionID))
                    return
                }
                context.dispatch {
                    $0.schedules.scheduleSelectTask = .with {
                        $0.machineID = item.machineID
                        $0.taskID = item.taskID
                    }
                }
                nav.open(.schedule(machine: item.machineID, id: item.taskID))
            },
            onOpenEndedRow: { row in
                context.dispatch {
                    $0.schedules.scheduleSelectTask = .with {
                        $0.machineID = row.machineID
                        $0.taskID = row.taskID
                    }
                }
                nav.open(.schedule(machine: row.machineID, id: row.taskID))
            },
            onMenuAction: { ref, kind in
                switch kind {
                case .runNow:
                    operate(ref, .run)
                case .markRead:
                    context.dispatch {
                        $0.schedules.scheduleMarkRead = .with {
                            $0.tasks = [.with { $0.machineID = ref.machineID; $0.taskID = ref.taskID }]
                        }
                    }
                case .markUnread:
                    context.dispatch {
                        $0.schedules.scheduleMarkUnread = .with {
                            $0.machineID = ref.machineID
                            $0.taskID = ref.taskID
                            $0.value = true
                        }
                    }
                case .pause:
                    operate(ref, .pause)
                case .resume:
                    operate(ref, .recover)
                case .delete:
                    deleteTarget = ref
                case .unspecified, .UNRECOGNIZED:
                    break
                }
            }
        )
        .confirm(
            isPresented: Binding(
                get: { deleteTarget != nil },
                set: { if !$0 { deleteTarget = nil } }
            ),
            title: L10n.scheduleIosDeleteThisTask(),
            text: L10n.scheduleIosStopsFutureAutomaticRunsMessagesAlreadySentAndConversations(),
            confirm: L10n.scheduleDelete(),
            danger: true
        ) {
            if let ref = deleteTarget {
                deleteTarget = nil
                operate(ref, .cancel)
            }
        }
    }
}

/// Pure presentation body for `SchedulesScreen`, driven solely by `PBSchedulesViewModel`.
struct SchedulesContent<ConnectionView: View>: View {
    let vm: PBSchedulesViewModel
    var sidebarCreate: SidebarCreate? = nil
    @ViewBuilder var connectionBar: () -> ConnectionView
    var onRetryMachine: (String) -> Void = { _ in }
    var onMarkAllRead: () -> Void = {}
    var onOpenConnectionDetails: () -> Void = {}
    var onOpenSettings: () -> Void = {}
    var onOpenTile: (PBScheduleTileView) -> Void = { _ in }
    var onOpenTask: (PBScheduleTaskItemView) -> Void = { _ in }
    var onOpenEndedRow: (PBScheduleEndedRowView) -> Void = { _ in }
    var onMenuAction: (ScheduleTaskContextTarget, PBScheduleMenuItemKind) -> Void = { _, _ in }

    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        if let sidebarCreate {
            wideSidebarBody(sidebarCreate)
        } else {
            phoneBody
        }
    }

    // MARK: Phone Home-style Tile Layout

    private enum PhoneTileRow: Identifiable {
        case single(PBScheduleTileView)
        case halfAlone(PBScheduleTileView)
        case pair(PBScheduleTileView, PBScheduleTileView)

        var id: String {
            switch self {
            case .single(let t): "single:\(t.tileRowID)"
            case .halfAlone(let t): "half:\(t.tileRowID)"
            case .pair(let a, let b): "pair:\(a.tileRowID):\(b.tileRowID)"
            }
        }
    }

    private func phoneTileRows(_ tiles: [PBScheduleTileView], singleColumn: Bool) -> [PhoneTileRow] {
        var rows: [PhoneTileRow] = []
        var i = 0
        while i < tiles.count {
            let cur = tiles[i]
            if singleColumn || cur.span != .half {
                rows.append(.single(cur))
                i += 1
            } else if i + 1 < tiles.count && tiles[i + 1].span == .half {
                rows.append(.pair(cur, tiles[i + 1]))
                i += 2
            } else {
                rows.append(.halfAlone(cur))
                i += 1
            }
        }
        return rows
    }

    private var phoneBody: some View {
        let isEmpty = vm.tiles.isEmpty && vm.endedGroups.isEmpty && !vm.loading
        let tileRows = phoneTileRows(vm.tiles, singleColumn: typeSize.isAccessibilitySize)
        return Group {
            if isEmpty {
                ScrollView {
                    VStack(alignment: .leading, spacing: 0) {
                        phoneNotices
                        phoneEmptyState
                        Color.clear.frame(height: 24)
                    }
                    .readableColumn()
                }
                .scrollContentBackground(.hidden)
            } else {
                List {
                    if hasPhoneNotices {
                        phoneNotices
                            .listRowInsets(EdgeInsets())
                            .listRowBackground(Color.clear)
                            .listRowSeparator(.hidden)
                    }
                    ForEach(tileRows) { row in
                        switch row {
                        case .single(let tile):
                            ScheduleTileButton(
                                tile: tile,
                                onOpen: { onOpenTile(tile) },
                                onMenuAction: { kind in
                                    onMenuAction(
                                        ScheduleTaskContextTarget(machineID: tile.machineID, taskID: tile.taskID),
                                        kind
                                    )
                                }
                            )
                            .padding(.vertical, 4)
                            .listRowInsets(EdgeInsets(top: 0, leading: DS.Space.card, bottom: 0, trailing: DS.Space.card))
                            .listRowBackground(Color.clear)
                            .listRowSeparator(.hidden)
                            .modifier(ScheduleSwipeReadUnreadModifier(
                                canMarkRead: tile.span != .half && tile.actions.canMarkRead,
                                canMarkUnread: tile.span != .half && tile.actions.canMarkUnread,
                                onMarkRead: {
                                    onMenuAction(
                                        ScheduleTaskContextTarget(machineID: tile.machineID, taskID: tile.taskID),
                                        .markRead
                                    )
                                },
                                onMarkUnread: {
                                    onMenuAction(
                                        ScheduleTaskContextTarget(machineID: tile.machineID, taskID: tile.taskID),
                                        .markUnread
                                    )
                                }
                            ))
                        case .halfAlone(let tile):
                            TileGridLayout(columns: 2, spacing: 8, minRowHeight: 106) {
                                ScheduleTileButton(
                                    tile: tile,
                                    onOpen: { onOpenTile(tile) },
                                    onMenuAction: { kind in
                                        onMenuAction(
                                            ScheduleTaskContextTarget(machineID: tile.machineID, taskID: tile.taskID),
                                            kind
                                        )
                                    }
                                )
                            }
                            .padding(.vertical, 4)
                            .listRowInsets(EdgeInsets(top: 0, leading: DS.Space.card, bottom: 0, trailing: DS.Space.card))
                            .listRowBackground(Color.clear)
                            .listRowSeparator(.hidden)
                        case .pair(let left, let right):
                            TileGridLayout(columns: 2, spacing: 8, minRowHeight: 106) {
                                ScheduleTileButton(
                                    tile: left,
                                    onOpen: { onOpenTile(left) },
                                    onMenuAction: { kind in
                                        onMenuAction(
                                            ScheduleTaskContextTarget(machineID: left.machineID, taskID: left.taskID),
                                            kind
                                        )
                                    }
                                )
                                ScheduleTileButton(
                                    tile: right,
                                    onOpen: { onOpenTile(right) },
                                    onMenuAction: { kind in
                                        onMenuAction(
                                            ScheduleTaskContextTarget(machineID: right.machineID, taskID: right.taskID),
                                            kind
                                        )
                                    }
                                )
                            }
                            .padding(.vertical, 4)
                            .listRowInsets(EdgeInsets(top: 0, leading: DS.Space.card, bottom: 0, trailing: DS.Space.card))
                            .listRowBackground(Color.clear)
                            .listRowSeparator(.hidden)
                        }
                    }
                    ForEach(vm.endedGroups, id: \.groupKey) { group in
                        Text(group.label.rendered())
                            .scaledFont(14, weight: .semibold, relativeTo: .subheadline)
                            .foregroundStyle(DS.ink2)
                            .padding(.horizontal, DS.Space.page)
                            .padding(.top, 10)
                            .padding(.bottom, 4)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .accessibilityAddTraits(.isHeader)
                            .listRowInsets(EdgeInsets())
                            .listRowBackground(Color.clear)
                            .listRowSeparator(.hidden)
                        ForEach(group.items, id: \.endedRowID) { row in
                            phoneEndedRow(row)
                                .listRowInsets(EdgeInsets())
                                .listRowBackground(Color.clear)
                                .listRowSeparator(.hidden)
                                .modifier(ScheduleSwipeReadUnreadModifier(
                                    canMarkRead: row.actions.canMarkRead,
                                    canMarkUnread: row.actions.canMarkUnread,
                                    onMarkRead: {
                                        onMenuAction(
                                            ScheduleTaskContextTarget(machineID: row.machineID, taskID: row.taskID),
                                            .markRead
                                        )
                                    },
                                    onMarkUnread: {
                                        onMenuAction(
                                            ScheduleTaskContextTarget(machineID: row.machineID, taskID: row.taskID),
                                            .markUnread
                                        )
                                    }
                                ))
                        }
                    }
                    Color.clear
                        .frame(height: 24)
                        .listRowInsets(EdgeInsets())
                        .listRowBackground(Color.clear)
                        .listRowSeparator(.hidden)
                }
                .listStyle(.plain)
                .listRowSpacing(0)
                .environment(\.defaultMinListRowHeight, 0)
                .scrollContentBackground(.hidden)
            }
        }
        .edgeFadeMask(.top, depth: ScrollEdgeFadeCurve.minDepth)
        .safeAreaInset(edge: .top, spacing: 0) {
            phoneHeader
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
        .background { PageWall(kind: .home) }
        .tint(DS.link)
    }

    private var phoneHeader: some View {
        let sub = vm.subtitle.rendered()
        let showOfflineGlyph = vm.subtitleDetailsAction && !vm.subtitleIsConnecting
        return MainTabHeader(
            heading: L10n.homeSchedulesTab(),
            subline: sub,
            showOfflineIcon: showOfflineGlyph,
            showDetailsAction: vm.subtitleDetailsAction,
            onDetails: onOpenConnectionDetails,
            trailingActionTitle: vm.canMarkAllRead ? L10n.scheduleMarkAllAsRead() : nil,
            onTrailingAction: onMarkAllRead,
            settingsIdentifier: schedSettingsID,
            onSettings: onOpenSettings
        )
    }

    private var hasPhoneNotices: Bool {
        let unsupported = (!vm.anyMachineSupported && vm.hasUnsupportedNotice) ? vm.unsupportedNotice.rendered() : ""
        let offline = (unsupported.isEmpty && vm.hasOfflineNotice) ? vm.offlineNotice.rendered() : ""
        return !unsupported.isEmpty || !offline.isEmpty || !vm.machineErrors.isEmpty
    }

    @ViewBuilder private var phoneNotices: some View {
        let unsupported = (!vm.anyMachineSupported && vm.hasUnsupportedNotice) ? vm.unsupportedNotice.rendered() : ""
        let offline = (unsupported.isEmpty && vm.hasOfflineNotice) ? vm.offlineNotice.rendered() : ""
        if !unsupported.isEmpty || !offline.isEmpty || !vm.machineErrors.isEmpty {
            VStack(spacing: 8) {
                if !unsupported.isEmpty {
                    Banner(unsupported)
                } else if !offline.isEmpty {
                    Banner(offline)
                }
                ForEach(vm.machineErrors, id: \.machineID) { err in
                    Banner(
                        err.error.rendered(),
                        tone: .error,
                        action: err.canRetry ? L10n.commonRetry() : nil,
                        onAction: err.canRetry ? { onRetryMachine(err.machineID) } : nil
                    )
                }
            }
            .padding(.horizontal, DS.Space.card)
            .padding(.bottom, 4)
        }
    }

    private var phoneEmptyState: some View {
        let hint = vm.hasEmptyHint ? vm.emptyHint.rendered() : ""
        return VStack(spacing: 8) {
            Text(L10n.scheduleNoScheduledTasksYet())
                .scaledFont(24, weight: .semibold, relativeTo: .title2)
                .foregroundStyle(DS.ink)
                .multilineTextAlignment(.center)
                .accessibilityAddTraits(.isHeader)
            if !hint.isEmpty {
                Text(hint)
                    .scaledFont(16.5, relativeTo: .body)
                    .lineSpacing(3)
                    .foregroundStyle(DS.ink2)
                    .multilineTextAlignment(.center)
            }
        }
        .padding(.horizontal, 36)
        .padding(.top, 148)
        .frame(maxWidth: .infinity)
    }

    private func phoneEndedRow(_ row: PBScheduleEndedRowView) -> some View {
        Button {
            onOpenEndedRow(row)
        } label: {
            HStack(spacing: 8) {
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(row.title)
                        .scaledFont(16.5, relativeTo: .body)
                        .foregroundStyle(DS.ink)
                        .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                    if row.repeats {
                        Image(systemName: "repeat")
                            .scaledFont(12.5, weight: .semibold, relativeTo: .caption)
                            .foregroundStyle(DS.ink2)
                            .accessibilityLabel(L10n.scheduleRepeats())
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                let time = row.timeText.rendered()
                if !time.isEmpty {
                    Text(time)
                        .scaledFont(14.5, relativeTo: .subheadline)
                        .foregroundStyle(DS.ink2)
                        .lineLimit(1)
                        .fixedSize()
                }
            }
            .padding(.horizontal, DS.Space.page)
            .padding(.vertical, 6)
            .frame(minHeight: 45)
            .contentShape(Rectangle())
        }
        .buttonStyle(RowPressStyle())
        .contextMenu {
            scheduleContextMenuItems(row.actions.menuItems) { kind in
                onMenuAction(
                    ScheduleTaskContextTarget(machineID: row.machineID, taskID: row.taskID),
                    kind
                )
            }
        }
    }

    // MARK: Wide Floating Sidebar

    @Environment(\.wideSidebarControl) private var wideSidebarControl

    private func wideSidebarBody(_ create: SidebarCreate) -> some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 0) {
                HStack(spacing: 0) {
                    Text(L10n.homeSchedulesTab())
                        .scaledFont(19, weight: .bold, relativeTo: .title3)
                        .foregroundStyle(DS.ink)
                        .lineLimit(1)
                        .accessibilityAddTraits(.isHeader)
                    Spacer(minLength: 4)
                    SidebarCreateButton(create: create, schedules: true)
                    if let ctrl = wideSidebarControl, !ctrl.isCollapsed {
                        SidebarToggleButton(isCollapsed: false, action: ctrl.toggle)
                            .fixedSize()
                    }
                }
                .padding(.leading, 10)
                .padding(.trailing, 0)
                .frame(minHeight: 44)
                .padding(.bottom, 2)

                connectionBar()
                phoneNotices

                if vm.showEmptyHint && vm.hasEmptyHint {
                    Text(vm.emptyHint.rendered())
                        .scaledFont(13.5, relativeTo: .footnote)
                        .foregroundStyle(DS.ink2)
                        .padding(.horizontal, 10)
                        .padding(.top, 12)
                }

                if !vm.attention.isEmpty {
                    sidebarGroupHeader(L10n.scheduleIosNeedsAttention(), first: true)
                    ForEach(vm.attention, id: \.listRowID) { item in
                        SidebarScheduleRow(
                            item: item,
                            tone: .waiting,
                            onOpen: { onOpenTask(item) },
                            onMenuAction: { kind in
                                onMenuAction(
                                    ScheduleTaskContextTarget(machineID: item.machineID, taskID: item.taskID),
                                    kind
                                )
                            }
                        )
                    }
                }
                if !vm.running.isEmpty {
                    sidebarGroupHeader(L10n.homeLive(), first: vm.attention.isEmpty)
                    ForEach(vm.running, id: \.listRowID) { item in
                        SidebarScheduleRow(
                            item: item,
                            tone: .running,
                            onOpen: { onOpenTask(item) },
                            onMenuAction: { kind in
                                onMenuAction(
                                    ScheduleTaskContextTarget(machineID: item.machineID, taskID: item.taskID),
                                    kind
                                )
                            }
                        )
                    }
                }
                if !vm.fresh.isEmpty {
                    sidebarGroupHeader(
                        L10n.scheduleNewResultsSchedules(),
                        first: vm.attention.isEmpty && vm.running.isEmpty,
                        actionTitle: vm.canMarkAllRead ? L10n.scheduleMarkAllAsRead() : nil,
                        onAction: onMarkAllRead
                    )
                    ForEach(vm.fresh, id: \.listRowID) { item in
                        SidebarScheduleRow(
                            item: item,
                            tone: .idle,
                            onOpen: { onOpenTask(item) },
                            onMenuAction: { kind in
                                onMenuAction(
                                    ScheduleTaskContextTarget(machineID: item.machineID, taskID: item.taskID),
                                    kind
                                )
                            }
                        )
                    }
                }
                if !vm.upcoming.isEmpty {
                    sidebarGroupHeader(
                        L10n.scheduleUpNext(),
                        first: vm.attention.isEmpty && vm.running.isEmpty && vm.fresh.isEmpty
                    )
                    ForEach(vm.upcoming, id: \.listRowID) { item in
                        SidebarScheduleRow(
                            item: item,
                            tone: .idle,
                            onOpen: { onOpenTask(item) },
                            onMenuAction: { kind in
                                onMenuAction(
                                    ScheduleTaskContextTarget(machineID: item.machineID, taskID: item.taskID),
                                    kind
                                )
                            }
                        )
                    }
                }
                ForEach(vm.endedGroups, id: \.groupKey) { group in
                    sidebarGroupHeader(group.label.rendered())
                    ForEach(group.items, id: \.endedRowID) { row in
                        SidebarScheduleEndedRow(
                            row: row,
                            onOpen: { onOpenEndedRow(row) },
                            onMenuAction: { kind in
                                onMenuAction(
                                    ScheduleTaskContextTarget(machineID: row.machineID, taskID: row.taskID),
                                    kind
                                )
                            }
                        )
                    }
                }
                Color.clear.frame(height: 12)
            }
            .padding(.horizontal, 8)
            .padding(.top, 8)
        }
        .scrollContentBackground(.hidden)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
        .tint(DS.link)
    }

    private func sidebarGroupHeader(
        _ title: String,
        first: Bool = false,
        actionTitle: String? = nil,
        onAction: @escaping () -> Void = {}
    ) -> some View {
        HStack {
            Text(title)
                .scaledFont(12, weight: .semibold, relativeTo: .caption)
                .foregroundStyle(DS.ink2)
                .accessibilityAddTraits(.isHeader)
            Spacer(minLength: 6)
            if let actionTitle {
                ScheduleHeaderActionButton(
                    title: actionTitle,
                    fontSize: 12,
                    weight: .medium,
                    textStyle: .caption,
                    action: onAction
                )
                .padding(.vertical, -14)
            }
        }
        .padding(.horizontal, 10)
        .padding(.top, first ? 8 : 15)
        .padding(.bottom, 5)
    }
}

struct ScheduleSwipeReadUnreadModifier: ViewModifier {
    let canMarkRead: Bool
    let canMarkUnread: Bool
    let onMarkRead: () -> Void
    let onMarkUnread: () -> Void

    func body(content: Content) -> some View {
        if canMarkRead || canMarkUnread {
            content
                .swipeActions(edge: .trailing, allowsFullSwipe: true) {
                    if canMarkRead {
                        Button(action: onMarkRead) {
                            Label(L10n.scheduleIosRead(), systemImage: "checkmark")
                        }
                        .tint(DS.link)
                    }
                    if canMarkUnread {
                        Button(action: onMarkUnread) {
                            Text(L10n.scheduleIosUnread())
                        }
                        .tint(DS.link)
                    }
                }
                .accessibilityActions {
                    if canMarkRead {
                        Button(L10n.scheduleMarkAsRead(), action: onMarkRead)
                    }
                    if canMarkUnread {
                        Button(L10n.scheduleMarkAsUnread(), action: onMarkUnread)
                    }
                }
        } else {
            content
        }
    }
}

private extension PBScheduleTileView { var tileRowID: String { "\(machineID)/\(taskID)" } }
private extension PBScheduleTaskItemView { var listRowID: String { "\(machineID)/\(taskID)" } }
private extension PBScheduleEndedRowView { var endedRowID: String { "\(machineID)/\(taskID)" } }

// MARK: - Schedule Tile Views

struct ScheduleTileButton: View {
    let tile: PBScheduleTileView
    let onOpen: () -> Void
    let onMenuAction: (PBScheduleMenuItemKind) -> Void

    private var circleTone: TileCircleTone {
        switch tile.kind {
        case .stopped: .waiting
        case .running: .running
        case .newResult, .lastUnfinished, .upcoming, .unspecified, .UNRECOGNIZED: .idle
        }
    }

    var body: some View {
        let baseSpoken = tile.a11YLabel.rendered().or(tile.title)
        let repeatsWord = L10n.scheduleRepeats()
        let spoken = (tile.repeats && !baseSpoken.contains(repeatsWord))
            ? [baseSpoken, repeatsWord].joined(separator: L10n.commonIosSpokenSeparator())
            : baseSpoken
        let running = tile.kind == .running

        Button(action: onOpen) {
            if tile.span == .half {
                HomeTileCardSurface(
                    agent: tile.cli,
                    tone: circleTone,
                    isRunningSurface: running,
                    statusText: tile.statusText.rendered(),
                    titleText: tile.title,
                    repeats: tile.repeats
                )
            } else {
                ScheduleFullTileSurface(tile: tile, tone: circleTone, isRunningSurface: running)
            }
        }
        .buttonStyle(PressScale())
        .contextMenu {
            scheduleContextMenuItems(tile.actions.menuItems, onAction: onMenuAction)
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spoken)
        .accessibilityAddTraits(.isButton)
        .accessibilityActions {
            if tile.actions.canMarkRead {
                Button(L10n.scheduleIosRead()) { onMenuAction(.markRead) }
            }
            if tile.actions.canMarkUnread {
                Button(L10n.scheduleIosUnread()) { onMenuAction(.markUnread) }
            }
        }
        .accessibilityIdentifier(schedTileIDPrefix + tile.taskID)
    }
}

private struct ScheduleFullTileSurface: View {
    let tile: PBScheduleTileView
    let tone: TileCircleTone
    let isRunningSurface: Bool
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: DS.Radius.card, style: .continuous)
        let status = tile.statusText.rendered()
        let time = tile.timeText.rendered()
        let summary = tile.bodyText.rendered()
        let isStopped = tile.kind == .stopped
        let summaryLines: Int? = typeSize.isAccessibilitySize ? nil : (tile.kind == .newResult ? 3 : 2)
        let statusColor: Color = isRunningSurface
            ? DS.onInk2
            : (isStopped ? DS.waitInk : DS.ink2)
        let titleColor: Color = isRunningSurface
            ? DS.onInk
            : (tile.paused ? DS.ink2 : DS.ink)
        let subColor: Color = isRunningSurface ? DS.onInk2 : DS.ink2

        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                TileCliCircle(agent: tile.cli, tone: tone, size: 30, glyphSize: 15)
                if tile.showUnreadDot {
                    Circle()
                        .fill(DS.link)
                        .frame(width: 7, height: 7)
                        .accessibilityHidden(true)
                }
                Text(status)
                    .scaledFont(13.5, weight: isStopped ? .semibold : .regular, relativeTo: .footnote)
                    .foregroundStyle(statusColor)
                    .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                    .frame(maxWidth: .infinity, alignment: .leading)
                if !time.isEmpty {
                    Text(time)
                        .scaledFont(13, relativeTo: .footnote)
                        .foregroundStyle(subColor)
                        .lineLimit(1)
                        .fixedSize()
                }
            }
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(tile.title)
                    .scaledFont(16, weight: .semibold, relativeTo: .callout)
                    .foregroundStyle(titleColor)
                    .lineLimit(typeSize.isAccessibilitySize ? nil : 1)
                if tile.repeats {
                    Image(systemName: "repeat")
                        .scaledFont(13, weight: .semibold, relativeTo: .footnote)
                        .foregroundStyle(subColor)
                        .accessibilityHidden(true)
                }
            }
            .padding(.top, 8)
            if !summary.isEmpty {
                Text(summary)
                    .scaledFont(13.5, relativeTo: .footnote)
                    .lineSpacing(2)
                    .foregroundStyle(subColor)
                    .lineLimit(summaryLines)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.top, 4)
            }
        }
        .padding(.init(top: 12, leading: 15, bottom: 13, trailing: 15))
        .frame(maxWidth: .infinity, alignment: .topLeading)
        .background {
            if isRunningSurface {
                shape.fill(DS.tileOn).liftShadow(in: shape)
            } else {
                shape.fill(DS.tile).specularRim(shape)
            }
        }
        .contentShape(shape)
    }
}

// MARK: - Wide Sidebar Schedule Rows

struct SidebarScheduleRow: View {
    let item: PBScheduleTaskItemView
    let tone: TileCircleTone
    let onOpen: () -> Void
    let onMenuAction: (PBScheduleMenuItemKind) -> Void
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 10, style: .continuous)
        let lead = item.lead.rendered()
        let preview = item.preview.rendered()
        let meta = item.metadata.rendered()
        let secondLine = [lead, preview.isEmpty ? meta : preview].filter { !$0.isEmpty }.joined(separator: " · ")
        let time = item.timeText.rendered()
        let spoken = [
            item.title,
            item.repeats ? L10n.scheduleRepeats() : "",
            secondLine,
            time,
        ].filter { !$0.isEmpty }.joined(separator: L10n.commonIosSpokenSeparator())

        Button(action: onOpen) {
            HStack(alignment: .center, spacing: 11) {
                TileCliCircle(agent: item.cli, tone: tone, size: 28, glyphSize: 15, sidebarStyle: true)
                VStack(alignment: .leading, spacing: 1) {
                    HStack(alignment: .firstTextBaseline, spacing: 6) {
                        Text(item.title)
                            .scaledFont(15, weight: .semibold, relativeTo: .subheadline)
                            .foregroundStyle(item.paused ? DS.ink2 : DS.ink)
                            .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                        if item.repeats {
                            Image(systemName: "repeat")
                                .scaledFont(11.5, weight: .semibold, relativeTo: .caption)
                                .foregroundStyle(DS.ink2)
                                .accessibilityHidden(true)
                        }
                    }
                    if !secondLine.isEmpty {
                        HStack(spacing: 5) {
                            if item.hasUnread_p {
                                Circle()
                                    .fill(DS.link)
                                    .frame(width: 7, height: 7)
                                    .accessibilityHidden(true)
                            }
                            Text(secondLine)
                                .scaledFont(13, relativeTo: .footnote)
                                .foregroundStyle(item.selected ? DS.ink.opacity(0.9) : DS.ink2)
                                .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                        }
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                if !time.isEmpty {
                    Text(time)
                        .scaledFont(12, relativeTo: .caption)
                        .foregroundStyle(DS.ink2)
                        .lineLimit(1)
                        .fixedSize()
                        .frame(maxHeight: .infinity, alignment: .top)
                        .padding(.top, 3)
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .frame(minHeight: 52)
            .background {
                if item.selected {
                    shape.fill(DS.sel)
                }
            }
            .clipShape(shape)
            .contentShape(shape)
        }
        .buttonStyle(RowPressStyle())
        .contextMenu {
            scheduleContextMenuItems(item.actions.menuItems, onAction: onMenuAction)
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spoken)
        .accessibilityAddTraits(item.selected ? [.isButton, .isSelected] : .isButton)
        .accessibilityActions {
            if item.actions.canMarkRead {
                Button(L10n.scheduleIosRead()) { onMenuAction(.markRead) }
            }
            if item.actions.canMarkUnread {
                Button(L10n.scheduleIosUnread()) { onMenuAction(.markUnread) }
            }
        }
        .accessibilityIdentifier(schedSidebarIDPrefix + item.taskID)
    }
}

struct SidebarScheduleEndedRow: View {
    let row: PBScheduleEndedRowView
    let onOpen: () -> Void
    let onMenuAction: (PBScheduleMenuItemKind) -> Void
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 8, style: .continuous)
        let time = row.timeText.rendered()
        let spoken = [
            row.title,
            row.repeats ? L10n.scheduleRepeats() : "",
            time,
        ].filter { !$0.isEmpty }.joined(separator: L10n.commonIosSpokenSeparator())

        Button(action: onOpen) {
            HStack(spacing: 6) {
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(row.title)
                        .scaledFont(14, relativeTo: .subheadline)
                        .foregroundStyle(DS.ink)
                        .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                    if row.repeats {
                        Image(systemName: "repeat")
                            .scaledFont(11, weight: .semibold, relativeTo: .caption2)
                            .foregroundStyle(DS.ink2)
                            .accessibilityHidden(true)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                if !time.isEmpty {
                    Text(time)
                        .scaledFont(12, relativeTo: .caption)
                        .foregroundStyle(DS.ink2)
                        .lineLimit(1)
                        .fixedSize()
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .frame(minHeight: 34)
            .background {
                if row.selected {
                    shape.fill(DS.sel)
                }
            }
            .clipShape(shape)
            .contentShape(shape)
        }
        .buttonStyle(RowPressStyle())
        .contextMenu {
            scheduleContextMenuItems(row.actions.menuItems, onAction: onMenuAction)
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spoken)
        .accessibilityAddTraits(row.selected ? [.isButton, .isSelected] : .isButton)
    }
}

@MainActor
@ViewBuilder
private func scheduleContextMenuItems(
    _ items: [PBScheduleMenuItemView],
    onAction: @escaping (PBScheduleMenuItemKind) -> Void
) -> some View {
    ForEach(Array(items.enumerated()), id: \.offset) { _, item in
        if item.enabled {
            let label = item.label.rendered()
            switch item.kind {
            case .runNow:
                Button { onAction(.runNow) } label: { Label(label, systemImage: "play") }
            case .markRead:
                Button { onAction(.markRead) } label: { Label(label, systemImage: "checkmark") }
            case .markUnread:
                Button { onAction(.markUnread) } label: { Label(label, systemImage: "circle.fill") }
            case .pause:
                Button { onAction(.pause) } label: { Label(label, systemImage: "pause") }
            case .resume:
                Button { onAction(.resume) } label: { Label(label, systemImage: "play") }
            case .delete:
                Button(role: .destructive) { onAction(.delete) } label: { Label(label, systemImage: "trash") }
            case .unspecified, .UNRECOGNIZED:
                EmptyView()
            }
        }
    }
}

struct ScheduleMutationBanner: View {
    let mutation: PBScheduleMutationView
    var onRetry: () -> Void = {}
    var onAbandon: () -> Void = {}
    var body: some View {
        let error = mutation.hasError ? mutation.error.rendered() : ""
        let notice = mutation.hasNotice ? mutation.notice.rendered() : ""
        let frozenHint = mutation.frozen && mutation.hasFrozenHint ? mutation.frozenHint.rendered() : ""
        if !error.isEmpty || !notice.isEmpty || !frozenHint.isEmpty || mutation.canRetry || mutation.canAbandon {
            VStack(alignment: .leading, spacing: 6) {
                if !error.isEmpty { Banner(error, tone: .error) }
                if !notice.isEmpty { Banner(notice) }
                if !frozenHint.isEmpty { Banner(frozenHint, tone: .warn) }
                if mutation.canRetry || mutation.canAbandon {
                    HStack(spacing: 12) {
                        if mutation.canRetry { TextAction(mutation.retryLabel.rendered(), action: onRetry) }
                        if mutation.canAbandon { TextAction(mutation.abandonLabel.rendered(), color: DS.red, action: onAbandon) }
                    }.padding(.horizontal, 4)
                }
            }
        }
    }
}
