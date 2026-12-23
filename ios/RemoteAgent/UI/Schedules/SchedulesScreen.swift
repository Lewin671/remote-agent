import RACore
import RAProto
import SwiftUI

/// 定时: renders `PBSchedulesViewModel` from Core and dispatches Core events.
struct SchedulesScreen: View {
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @Environment(\.sidebarCreate) private var create
    @AppStorage("schedules.endedExpanded") private var endedExpanded = false

    var body: some View {
        let vm = context.core.schedules
        SchedulesContent(
            vm: vm,
            sidebarCreate: create,
            connectionBar: { ConnectionBar() },
            onToggleEnded: {
                let next = !vm.endedExpanded
                endedExpanded = next
                context.dispatch { $0.schedules.scheduleToggleEnded.value = next }
            },
            onRetryMachine: { mid in context.dispatch { $0.schedules.scheduleRefresh.value = mid } },
            onMarkAllRead: { context.dispatch { $0.schedules.scheduleMarkRead = .with { $0.allFresh = true } } },
            onMarkRead: { item in
                context.dispatch { $0.schedules.scheduleMarkRead = .with { $0.tasks = [.with { $0.machineID = item.machineID; $0.taskID = item.taskID }] } }
            },
            onMarkUnread: { item in
                context.dispatch { $0.schedules.scheduleMarkUnread = .with { $0.machineID = item.machineID; $0.taskID = item.taskID; $0.value = true } }
            },
            onOpenTask: { item in
                let run = item.activeRun
                if run.canOpenSession {
                    context.sessionStore.jumpToScheduledRun(run.sessionID, runID: run.runID, seq: run.firstSeq)
                    nav.open(.session(id: run.sessionID))
                    return
                }
                context.dispatch { $0.schedules.scheduleSelectTask = .with { $0.machineID = item.machineID; $0.taskID = item.taskID } }
                nav.open(.schedule(machine: item.machineID, id: item.taskID))
            }
        )
        .task {
            let desired = endedExpanded
            if desired != vm.endedExpanded {
                await context.coreHost.dispatch { @Sendable ev in ev.schedules.scheduleToggleEnded.value = desired }
            }
        }
    }
}

/// Pure presentation body for `SchedulesScreen`, driven solely by `PBSchedulesViewModel`.
struct SchedulesContent<ConnectionView: View>: View {
    let vm: PBSchedulesViewModel
    var sidebarCreate: SidebarCreate? = nil
    @ViewBuilder var connectionBar: () -> ConnectionView
    var onToggleEnded: () -> Void = {}
    var onRetryMachine: (String) -> Void = { _ in }
    var onMarkAllRead: () -> Void = {}
    var onMarkRead: (PBScheduleTaskItemView) -> Void = { _ in }
    var onMarkUnread: (PBScheduleTaskItemView) -> Void = { _ in }
    var onOpenTask: (PBScheduleTaskItemView) -> Void = { _ in }

    var body: some View {
        List {
            Group {
                if let sidebarCreate {
                        // The wide sidebar: the page's name and 新定时 on one line, no big title (design-system §6 「宽屏」).
                        HStack {
                            Text(L10n.homeSchedulesTab()).font(.headline).foregroundStyle(DS.ink).accessibilityAddTraits(.isHeader)
                            Spacer()
                            SidebarCreateButton(create: sidebarCreate, schedules: true)
                        }.padding(.horizontal, DS.Space.l)
                    } else {
                        ScheduleHeadlineView(headline: vm.headline)
                    }
                    connectionBar()
                    if !vm.anyMachineSupported && vm.hasUnsupportedNotice {
                        Banner(vm.unsupportedNotice.rendered()).padding(.horizontal, DS.Space.l).padding(.vertical, 4)
                    } else if vm.hasOfflineNotice {
                        let text = vm.offlineNotice.rendered()
                        if !text.isEmpty { Banner(text).padding(.horizontal, DS.Space.l).padding(.vertical, 4) }
                    }
                    ForEach(vm.machineErrors, id: \.machineID) { err in
                        Banner(err.error.rendered(), tone: .error, action: err.canRetry ? L10n.commonRetry() : nil,
                               onAction: err.canRetry ? { onRetryMachine(err.machineID) } : nil)
                            .padding(.horizontal, DS.Space.l).padding(.vertical, 4)
                    }
                    if vm.showEmptyHint && vm.hasEmptyHint {
                        Text(vm.emptyHint.rendered()).font(.body).foregroundStyle(DS.ink2)
                            .frame(maxWidth: .infinity, alignment: .leading).padding(.horizontal, DS.Space.page).padding(.top, 8)
                    }
                    // Stopped tasks, then what runs now: no title between or over them.
                    rows(vm.attention + vm.running)
                    if !vm.fresh.isEmpty {
                        ScheduleSectionTitle(L10n.scheduleNewResultsSchedules(),
                                             action: vm.canMarkAllRead ? L10n.scheduleMarkAllAsRead() : nil, onAction: onMarkAllRead)
                        rows(vm.fresh)
                    }
                    if !vm.upcoming.isEmpty {
                        ScheduleSectionTitle(L10n.scheduleUpNext())
                        rows(vm.upcoming)
                    }
                    if !vm.ended.isEmpty || vm.totalEnded > 0 {
                        let endedTitle = vm.endedLabel.rendered()
                        Button(action: onToggleEnded) {
                            HStack(spacing: 6) {
                                Text(endedTitle.isEmpty ? L10n.projectsIosEndedCount(count: Int(vm.totalEnded)) : endedTitle)
                                    .font(.subheadline).foregroundStyle(DS.ink2)
                                Image(systemName: vm.endedExpanded ? "chevron.up" : "chevron.down")
                                    .font(.footnote.weight(.semibold)).foregroundStyle(DS.ink3)
                                Spacer()
                            }
                            .frame(minHeight: DS.minHit).padding(.horizontal, DS.Space.page).padding(.top, 8).contentShape(Rectangle())
                        }
                        .buttonStyle(PressStyle())
                        .accessibilityValue(vm.endedExpanded ? L10n.projectsIosExpanded() : L10n.sessionIosCollapsed())
                        if vm.endedExpanded { rows(vm.ended) }
                    }
                Color.clear.frame(height: 24)
            }
            .listRowInsets(EdgeInsets()).listRowSeparator(.hidden).listRowBackground(Color.clear)
        }
        .listStyle(.plain)
        .scrollContentBackground(.hidden)
        .environment(\.defaultMinListRowHeight, 0)
        .readableColumn()
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .top)
        .background { if sidebarCreate == nil { PageWall(kind: .home) } }
        .tint(DS.link)
    }
}

private extension SchedulesContent {
    func rows(_ items: [PBScheduleTaskItemView]) -> some View {
        ForEach(Array(items.enumerated()), id: \.element.listRowID) { i, item in
            ScheduleListRow(item: item, last: i == items.count - 1, onMarkRead: { onMarkRead(item) },
                            onMarkUnread: { onMarkUnread(item) }, onOpen: { onOpenTask(item) })
        }
    }
}

private extension PBScheduleTaskItemView { var listRowID: String { "\(machineID)/\(taskID)" } }

private struct ScheduleHeadlineView: View {
    let headline: PBScheduleHeadlineView
    var body: some View {
        VStack(alignment: .leading, spacing: 7) {
            Group {
                if headline.kind == .stopped && headline.highlightCount > 0 { stoppedTitle(Int(headline.highlightCount)) }
                else { Text(headline.title.rendered()) }
            }
            .font(.largeTitle.bold()).foregroundStyle(DS.ink).fixedSize(horizontal: false, vertical: true).accessibilityAddTraits(.isHeader)
            let sub = headline.sub.rendered()
            if !sub.isEmpty { Text(sub).font(.body).foregroundStyle(DS.ink2) }
        }
        .frame(maxWidth: .infinity, alignment: .leading).padding(.horizontal, DS.Space.page).padding(.top, 6).padding(.bottom, 12)
    }

    private func stoppedTitle(_ count: Int) -> Text {
        let marker = "{total}"
        let parts = L10n.scheduleStoppedCount(count: count, total: marker).components(separatedBy: marker)
        guard parts.count >= 2 else { return Text(headline.title.rendered()) }
        return Text(parts[0]) + Text(String(count)).foregroundStyle(DS.waitB) + Text(parts[1])
    }
}

private struct ScheduleSectionTitle: View {
    let title: String
    var action: String?
    var onAction: () -> Void = {}
    init(_ title: String, action: String? = nil, onAction: @escaping () -> Void = {}) { self.title = title; self.action = action; self.onAction = onAction }
    var body: some View {
        HStack {
            Text(title).font(.subheadline.weight(.semibold)).foregroundStyle(DS.ink).accessibilityAddTraits(.isHeader)
            Spacer()
            if let action { LinkButton(action, action: onAction).font(.subheadline) }
        }
        .frame(minHeight: DS.minHit).padding(.horizontal, DS.Space.page).padding(.top, 8)
    }
}

/// The swipe that marks a task's result read.
private struct MarkReadSwipe: View {
    let action: () -> Void
    var body: some View { Button(action: action) { Label(L10n.scheduleIosRead(), systemImage: "checkmark") }.tint(DS.link) }
}

/// A task as a row of the session list. The leading column says what it needs or does; a result is read in ink, three lines of it,
/// and what runs next takes one line. One that ended is its title and when.
struct ScheduleListRow: View {
    let item: PBScheduleTaskItemView
    let last: Bool
    var onMarkRead: () -> Void = {}
    var onMarkUnread: () -> Void = {}
    var onOpen: () -> Void = {}
    private let gutter = Gutter()

    private var mark: (kind: StatusKind, spoken: String)? {
        switch item.group {
        case .attention: (.waiting, L10n.scheduleIosNeedsAttention())
        case .running: (.running, L10n.scheduleRunning())
        case .fresh: (.unread, L10n.homeIosNewResults())
        default: nil
        }
    }

    var body: some View {
        let attention = item.group == .attention, fresh = item.group == .fresh, ended = item.group == .ended
        let lead = item.lead.rendered(), preview = item.preview.rendered(), meta = item.metadata.rendered()
        Button(action: onOpen) {
            HStack(alignment: .firstTextBaseline, spacing: 0) {
                if !ended {
                    ZStack(alignment: .leading) {
                        Text(" ").font(.headline).hidden()
                        if let mark { StatusMark(mark.kind).alignmentGuide(.firstTextBaseline) { $0[VerticalAlignment.center] + 4 } }
                    }
                    .frame(width: gutter.width, alignment: .leading)
                }
                VStack(alignment: .leading, spacing: fresh ? 4 : 3) {
                    TitleAndTime(title: item.title, time: item.timeText.rendered(), weight: ended ? .regular : attention || fresh ? .semibold : .medium,
                                 color: item.paused ? DS.ink2 : DS.ink, repeats: item.repeats)
                    if !lead.isEmpty || !preview.isEmpty {
                        (Text(lead).fontWeight(attention ? .semibold : .medium).foregroundStyle(DS.ink)
                            + Text(lead.isEmpty || preview.isEmpty ? preview : " · " + preview))
                            .font(.subheadline).foregroundStyle(fresh ? DS.ink : DS.ink2)
                            .lineSpacing(fresh ? 2 : 0)
                            .lineLimit(fresh ? 3 : attention ? 2 : 1)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                    if !meta.isEmpty { Text(meta).font(.footnote).foregroundStyle(DS.ink2).lineLimit(1).padding(.top, 1) }
                }
                .padding(.top, ended ? 12 : 13).padding(.bottom, ended ? 12 : 14).padding(.trailing, DS.Space.page)
                .frame(maxWidth: .infinity, alignment: .leading)
                .overlay(alignment: .bottom) { if !last { RowSeparator() } }
            }
            .padding(.leading, DS.Space.page)
            .contentShape(Rectangle())
        }
        .buttonStyle(RowPressStyle())
        .accessibilityElement(children: .combine)
        .accessibilityValue(mark?.spoken ?? "")
        .swipeActions(edge: .trailing, allowsFullSwipe: true) {
            if item.actions.canMarkRead { MarkReadSwipe(action: onMarkRead) }
            if item.actions.canMarkUnread { Button(action: onMarkUnread) { Text(L10n.scheduleIosUnread()) }.tint(DS.link) }
        }
        .accessibilityActions {
            if item.actions.canMarkRead { Button(L10n.scheduleMarkAsRead(), action: onMarkRead) }
            if item.actions.canMarkUnread { Button(L10n.scheduleMarkAsUnread(), action: onMarkUnread) }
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
