import RACore
import RAProto
import SwiftUI

private let schedGearSymbol = "gearshape"
private let schedRepeatSymbol = "repeat"
private let schedOfflineSymbol = "icloud.slash"
private let schedRunNowSymbol = "play"
private let schedReadSymbol = "checkmark"
private let schedUnreadSymbol = "circle.fill"
private let schedPauseSymbol = "pause"
private let schedDeleteSymbol = "trash"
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

    // MARK: Phone Home-style Tile Layout (`more.html` `pSchedList`, `pSchedEmpty`)

    private var phoneBody: some View {
        let isEmpty = vm.tiles.isEmpty && vm.endedGroups.isEmpty && !vm.loading
        return ScrollView {
            VStack(alignment: .leading, spacing: 0) {
                phoneHeader
                phoneNotices
                if isEmpty {
                    phoneEmptyState
                } else {
                    if !vm.tiles.isEmpty {
                        TileGridLayout(
                            columns: typeSize.isAccessibilitySize ? 1 : 2,
                            spacing: 8,
                            minRowHeight: 0
                        ) {
                            ForEach(vm.tiles, id: \.tileRowID) { tile in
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
                                .tileGridSpan(tile.span == .half ? .half : .full)
                            }
                        }
                        .padding(.horizontal, DS.Space.card)
                    }
                    if !vm.endedGroups.isEmpty {
                        phoneEndedGroups
                    }
                }
                Color.clear.frame(height: 24)
            }
            .readableColumn()
        }
        .scrollContentBackground(.hidden)
        .mask { FloatingEdgeMask(edge: .bottom, depth: 28) }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
        .background { PageWall(kind: .home) }
        .tint(DS.link)
    }

    private var phoneHeader: some View {
        let sub = vm.subtitle.rendered()
        let showOfflineGlyph = vm.subtitleDetailsAction && !vm.subtitleIsConnecting
        return HStack(alignment: .top, spacing: 12) {
            VStack(alignment: .leading, spacing: 3) {
                Text(L10n.homeSchedulesTab())
                    .font(.system(size: 33, weight: .bold))
                    .tracking(-0.7)
                    .foregroundStyle(DS.ink)
                    .accessibilityAddTraits(.isHeader)
                if !sub.isEmpty {
                    HStack(spacing: 6) {
                        if showOfflineGlyph {
                            Image(systemName: schedOfflineSymbol)
                                .font(.system(size: 13.5, weight: .medium))
                                .foregroundStyle(DS.ink2)
                                .accessibilityHidden(true)
                        }
                        Text(sub)
                            .font(.system(size: 16))
                            .foregroundStyle(DS.ink2)
                            .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                        if vm.subtitleDetailsAction {
                            Button(L10n.commonDetails(), action: onOpenConnectionDetails)
                                .font(.system(size: 16, weight: .semibold))
                                .foregroundStyle(DS.link)
                                .buttonStyle(.plain)
                        }
                    }
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            GlassIconButton(schedGearSymbol, label: L10n.commonSettings(), action: onOpenSettings)
                .accessibilityIdentifier(schedSettingsID)
        }
        .padding(.horizontal, DS.Space.page)
        .padding(.top, 10)
        .padding(.bottom, 12)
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
            .padding(.bottom, 12)
        }
    }

    private var phoneEmptyState: some View {
        let title = vm.headline.title.rendered().or(L10n.homeSchedulesTab())
        let hint = vm.hasEmptyHint ? vm.emptyHint.rendered() : ""
        return VStack(spacing: 8) {
            Text(title)
                .font(.system(size: 24, weight: .semibold))
                .foregroundStyle(DS.ink)
                .multilineTextAlignment(.center)
            if !hint.isEmpty {
                Text(hint)
                    .font(.system(size: 16.5))
                    .lineSpacing(3)
                    .foregroundStyle(DS.ink2)
                    .multilineTextAlignment(.center)
            }
        }
        .padding(.horizontal, 44)
        .padding(.top, 148)
        .frame(maxWidth: .infinity)
    }

    private var phoneEndedGroups: some View {
        VStack(alignment: .leading, spacing: 0) {
            ForEach(vm.endedGroups, id: \.groupKey) { group in
                Text(group.label.rendered())
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(DS.ink2)
                    .padding(.horizontal, DS.Space.page)
                    .padding(.top, 18)
                    .padding(.bottom, 4)
                    .accessibilityAddTraits(.isHeader)
                ForEach(group.items, id: \.endedRowID) { row in
                    Button {
                        onOpenEndedRow(row)
                    } label: {
                        HStack(spacing: 8) {
                            HStack(alignment: .firstTextBaseline, spacing: 5) {
                                Text(row.title)
                                    .font(.system(size: 16.5))
                                    .foregroundStyle(DS.ink)
                                    .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                                if row.repeats {
                                    Image(systemName: schedRepeatSymbol)
                                        .font(.system(size: 12.5, weight: .semibold))
                                        .foregroundStyle(DS.ink2)
                                        .accessibilityLabel(L10n.scheduleRepeats())
                                }
                            }
                            .frame(maxWidth: .infinity, alignment: .leading)
                            let time = row.timeText.rendered()
                            if !time.isEmpty {
                                Text(time)
                                    .font(.system(size: 14.5))
                                    .foregroundStyle(DS.ink2)
                                    .lineLimit(1)
                                    .fixedSize()
                            }
                        }
                        .padding(.horizontal, DS.Space.page)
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
            }
        }
    }

    // MARK: Wide Floating Sidebar (`more.html` `sideSched`)

    private func wideSidebarBody(_ create: SidebarCreate) -> some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 0) {
                HStack(spacing: 4) {
                    Text(L10n.homeSchedulesTab())
                        .font(.system(size: 19, weight: .bold))
                        .foregroundStyle(DS.ink)
                        .accessibilityAddTraits(.isHeader)
                    Spacer(minLength: 4)
                    SidebarCreateButton(create: create, schedules: true)
                }
                .padding(.leading, 10)
                .padding(.trailing, 2)
                .frame(height: 44)
                .padding(.bottom, 2)

                connectionBar()
                phoneNotices

                if vm.showEmptyHint && vm.hasEmptyHint {
                    Text(vm.emptyHint.rendered())
                        .font(.system(size: 13.5))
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
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(DS.ink2)
                .accessibilityAddTraits(.isHeader)
            Spacer(minLength: 6)
            if let actionTitle {
                Button(actionTitle, action: onAction)
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(DS.link)
                    .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 10)
        .padding(.top, first ? 8 : 15)
        .padding(.bottom, 5)
    }
}

private extension PBScheduleTileView { var tileRowID: String { "\(machineID)/\(taskID)" } }
private extension PBScheduleTaskItemView { var listRowID: String { "\(machineID)/\(taskID)" } }
private extension PBScheduleEndedRowView { var endedRowID: String { "\(machineID)/\(taskID)" } }

// MARK: - Schedule Tile Views (`more.html` `pSchedList`, `answers.md` #2, #3, #4)

private struct ScheduleTileButton: View {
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
        let spoken = tile.a11YLabel.rendered().or(tile.title)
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
    @ScaledMetric(relativeTo: .footnote) private var statusSize: CGFloat = 13.5
    @ScaledMetric(relativeTo: .callout) private var titleSize: CGFloat = 16
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: DS.Radius.card, style: .continuous)
        let status = tile.statusText.rendered()
        let time = tile.timeText.rendered()
        let summary = tile.bodyText.rendered()
        let isStopped = tile.kind == .stopped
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
                    .font(.system(size: statusSize, weight: isStopped ? .semibold : .regular))
                    .foregroundStyle(statusColor)
                    .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                    .frame(maxWidth: .infinity, alignment: .leading)
                if !time.isEmpty {
                    Text(time)
                        .font(.system(size: 13))
                        .foregroundStyle(subColor)
                        .lineLimit(1)
                        .fixedSize()
                }
            }
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(tile.title)
                    .font(.system(size: titleSize, weight: .semibold))
                    .foregroundStyle(titleColor)
                    .lineLimit(typeSize.isAccessibilitySize ? nil : 1)
                if tile.repeats {
                    Image(systemName: schedRepeatSymbol)
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(subColor)
                        .accessibilityHidden(true)
                }
            }
            .padding(.top, 8)
            if !summary.isEmpty {
                Text(summary)
                    .font(.system(size: 13.5))
                    .lineSpacing(2)
                    .foregroundStyle(subColor)
                    .lineLimit(typeSize.isAccessibilitySize ? nil : 2)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.top, 4)
            }
        }
        .padding(.init(top: 12, leading: 15, bottom: 13, trailing: 15))
        .frame(maxWidth: .infinity, alignment: .topLeading)
        .background {
            if isRunningSurface {
                shape.fill(DS.tileOn).liftShadow()
            } else {
                shape.fill(DS.tile).specularRim(shape)
            }
        }
        .contentShape(shape)
    }
}

// MARK: - Wide Sidebar Schedule Rows (`more.html` `sideSched`)

private struct SidebarScheduleRow: View {
    let item: PBScheduleTaskItemView
    let tone: TileCircleTone
    let onOpen: () -> Void
    let onMenuAction: (PBScheduleMenuItemKind) -> Void

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 10, style: .continuous)
        let lead = item.lead.rendered()
        let preview = item.preview.rendered()
        let meta = item.metadata.rendered()
        let secondLine = [lead, preview.isEmpty ? meta : preview].filter { !$0.isEmpty }.joined(separator: " · ")
        let time = item.timeText.rendered()
        let spoken = [item.title, secondLine, time].filter { !$0.isEmpty }.joined(separator: L10n.commonIosSpokenSeparator())

        Button(action: onOpen) {
            HStack(alignment: .center, spacing: 11) {
                TileCliCircle(agent: item.cli, tone: tone, size: 28, glyphSize: 15, sidebarStyle: true)
                VStack(alignment: .leading, spacing: 1) {
                    HStack(alignment: .firstTextBaseline, spacing: 5) {
                        Text(item.title)
                            .font(.system(size: 15, weight: .semibold))
                            .foregroundStyle(item.paused ? DS.ink2 : DS.ink)
                            .lineLimit(1)
                        if item.repeats {
                            Image(systemName: schedRepeatSymbol)
                                .font(.system(size: 11.5, weight: .semibold))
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
                                .font(.system(size: 13))
                                .foregroundStyle(item.selected ? DS.ink.opacity(0.9) : DS.ink2)
                                .lineLimit(1)
                        }
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                if !time.isEmpty {
                    Text(time)
                        .font(.system(size: 12))
                        .foregroundStyle(DS.ink2)
                        .lineLimit(1)
                        .fixedSize()
                        .frame(maxHeight: .infinity, alignment: .top)
                        .padding(.top, 9)
                }
            }
            .padding(.horizontal, 10)
            .frame(height: 52)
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

private struct SidebarScheduleEndedRow: View {
    let row: PBScheduleEndedRowView
    let onOpen: () -> Void
    let onMenuAction: (PBScheduleMenuItemKind) -> Void

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 8, style: .continuous)
        let time = row.timeText.rendered()
        let spoken = [row.title, time].filter { !$0.isEmpty }.joined(separator: L10n.commonIosSpokenSeparator())

        Button(action: onOpen) {
            HStack(spacing: 6) {
                HStack(alignment: .firstTextBaseline, spacing: 4) {
                    Text(row.title)
                        .font(.system(size: 14))
                        .foregroundStyle(DS.ink)
                        .lineLimit(1)
                    if row.repeats {
                        Image(systemName: schedRepeatSymbol)
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(DS.ink2)
                            .accessibilityHidden(true)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                if !time.isEmpty {
                    Text(time)
                        .font(.system(size: 12))
                        .foregroundStyle(DS.ink2)
                        .lineLimit(1)
                        .fixedSize()
                }
            }
            .padding(.horizontal, 10)
            .frame(height: 34)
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
                Button { onAction(.runNow) } label: { Label(label, systemImage: schedRunNowSymbol) }
            case .markRead:
                Button { onAction(.markRead) } label: { Label(label, systemImage: schedReadSymbol) }
            case .markUnread:
                Button { onAction(.markUnread) } label: { Label(label, systemImage: schedUnreadSymbol) }
            case .pause:
                Button { onAction(.pause) } label: { Label(label, systemImage: schedPauseSymbol) }
            case .resume:
                Button { onAction(.resume) } label: { Label(label, systemImage: schedRunNowSymbol) }
            case .delete:
                Button(role: .destructive) { onAction(.delete) } label: { Label(label, systemImage: schedDeleteSymbol) }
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
