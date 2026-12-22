// 会话, the app's first page (client-v58 #home): renders `HomeViewModel`
// produced by the shared Go core and dispatches user actions back as `Event`s.
import RACore
import RAProto
import SwiftUI

struct HomeScreen: View {
    var onStartFirst: () -> Void = {}
    @Environment(Navigator.self) private var nav
    @Environment(AccountContext.self) private var context
    @State private var menu = ["scope", "browse"].contains(HomeLaunch.value("-homeSheet"))
    /// 看哪个项目 has turned into 新项目 · 选目录.
    @State private var browsing = HomeLaunch.value("-homeSheet") == "browse"
    @State private var allAttention = HomeLaunch.flag("-homeExpand")
    @State private var allRunning = HomeLaunch.flag("-homeExpand")
    @State private var filterText = HomeLaunch.value("-homeFilter") ?? ""

    var body: some View {
        let home = context.core.home
        let settings = context.core.settings
        HomeContent(
            home: home,
            settings: settings,
            connection: context.core.connection,
            allAttention: $allAttention,
            allRunning: $allRunning,
            filterText: $filterText,
            onOpenScope: { menu = true },
            onRetryLoad: { context.dispatch { $0.navigation.homeRetryLoad = PBCoreHomeRetryLoadAction() } },
            onLoadMoreEnded: { context.dispatch { $0.navigation.homeLoadMoreEnded = PBCoreHomeLoadMoreEndedAction() } },
            onOpenAddDevice: { nav.open(.addDevice()) },
            onStartFirst: onStartFirst,
            onOpenSecurity: { nav.open(.accountSecurity) }
        )
        .onChange(of: home.scopeKey) { _, _ in
            allAttention = false
            allRunning = false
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
        .homeLaunchTweaks()
        .debugSignal("home.scope") {
            if let target = HomeLaunch.value("-homeScopeTarget") {
                context.dispatch { $0.navigation.homeSetScope.scopeKey = target == "all" ? "" : target }
            }
        }
    }
}

/// Pure presentation body for `HomeScreen`, driven solely by `PBCoreHomeViewModel`.
struct HomeContent: View {
    let home: PBCoreHomeViewModel
    var settings: PBSettingsViewModel = PBSettingsViewModel()
    var connection: PBConnectionViewModel = PBConnectionViewModel()
    @Binding var allAttention: Bool
    @Binding var allRunning: Bool
    @Binding var filterText: String
    var onOpenScope: () -> Void = {}
    var onRetryLoad: () -> Void = {}
    var onLoadMoreEnded: () -> Void = {}
    var onOpenAddDevice: () -> Void = {}
    var onStartFirst: () -> Void = {}
    var onOpenSecurity: () -> Void = {}

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.sidebarCreate) private var sidebarCreate

    var body: some View {
        let timelineIDs = timelineAnimationIDs
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 0) {
                if !sidebar { HomeHeadlineView(headline: home.headline, connection: connection) }
                HomeNotices(
                    banners: home.banners,
                    onOpenSecurity: onOpenSecurity,
                    onRetryLoad: onRetryLoad
                )
                .padding(.horizontal, DS.Space.card)
                .padding(.top, 12)
                HomeDiskReminders(reminders: settings.diskReminders)
                if home.canFilter {
                    FilterField(text: $filterText)
                        .padding(.horizontal, DS.Space.card)
                        .padding(.top, 18)
                        .padding(.bottom, 4)
                        .accessibilityIdentifier("title-filter")
                }
                emptySection
                attentionSection
                runningSection
                endedSections
                tailSection
            }
            .padding(.bottom, 24)
            .frame(maxWidth: DS.column)
            .frame(maxWidth: .infinity)
            .animation(reduceMotion ? nil : Motion.enter(), value: timelineIDs)
        }
        .scrollDismissesKeyboard(.immediately)
        .defaultScrollAnchor(HomeLaunch.flag("-homeEnd") ? .bottom : .top)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background((sidebar ? DS.sidebar : DS.paper).ignoresSafeArea())
        .floatingBar(.top) {
            HomeTopBar(
                scopeSelectable: home.scopeSelectable,
                scopeKey: home.scopeKey,
                scopeTitle: home.scopeTitle.rendered(),
                onScope: onOpenScope
            )
        }
    }

    /// The wide window's sidebar: what waits is one row each, with no card and no big title (design-system §6 「宽屏」).
    private var sidebar: Bool { sidebarCreate != nil }

    private var showTopCard: Bool {
        !sidebar && home.hasTopAttentionCard && !home.topAttentionCard.approvalID.isEmpty
    }

    private var showTopQuestion: Bool {
        !sidebar && !showTopCard && home.hasTopAttentionQuestion && !home.topAttentionQuestion.questionID.isEmpty
    }

    private var filteredAttentionRows: [PBCoreAttentionRowView] {
        sidebar ? home.attention : home.attention.filter { !$0.promotedToTop }
    }

    private var timelineAnimationIDs: [String] {
        var ids: [String] = []
        if showTopCard {
            ids.append("card:\(home.topAttentionCard.sessionID)")
        } else if showTopQuestion {
            ids.append("qcard:\(home.topAttentionQuestion.sessionID)")
        }
        ids += filteredAttentionRows.map(\.listID)
        ids += home.running.map(\.listID)
        for g in home.endedGroups {
            ids.append("grp:\(g.groupKey)")
            ids += g.items.map { EndedEntry(group: g.groupKey, row: $0).id }
        }
        return ids
    }

    @ViewBuilder private var emptySection: some View {
        let empty = home.empty
        if empty.kind == .loading {
            ProgressView().frame(maxWidth: .infinity).padding(.vertical, 48)
        } else if empty.kind != .none && empty.kind != .unspecified {
            let msg = empty.message.rendered()
            if !msg.isEmpty { note(msg) }
            let plusSymbol = "plus"
            if empty.canAddDevice {
                InkButton(L10n.homeAddDevice(), symbol: plusSymbol, action: onOpenAddDevice)
                    .padding(.horizontal, DS.Space.page)
                    .padding(.top, 4)
            }
            if empty.canStartFirst {
                InkButton(L10n.homeStartFirst(), symbol: plusSymbol, action: onStartFirst)
                    .padding(.horizontal, DS.Space.page)
                    .padding(.top, 4)
            }
            if empty.canRetry {
                let retrySymbol = "arrow.clockwise"
                InkButton(L10n.commonRetry(), symbol: retrySymbol, action: onRetryLoad)
                    .padding(.horizontal, DS.Space.page)
                    .padding(.top, 4)
            }
        }
    }

    @ViewBuilder private var attentionSection: some View {
        if showTopCard {
            HomeApprovalCard(card: home.topAttentionCard)
                .id(home.topAttentionCard.approvalID)
                .padding(.top, 20)
        } else if showTopQuestion {
            HomeQuestionCard(question: home.topAttentionQuestion)
                .id(home.topAttentionQuestion.questionID)
                .padding(.top, 20)
        }
        let attentionRows = filteredAttentionRows
        let foldLimit = Int(home.attentionFoldLimit)
        let rows = allAttention || foldLimit <= 0
            ? attentionRows
            : Array(attentionRows.prefix(foldLimit))
        let hidden = max(0, attentionRows.count - rows.count)
        if sidebar && !attentionRows.isEmpty {
            SectionTitle(title: L10n.homePendingLabel(count: attentionRows.count), dated: false)
        }
        ForEach(Array(rows.enumerated()), id: \.element.listID) { index, row in
            HomePendingRow(
                row: row,
                first: index == 0,
                last: index == rows.count - 1 && hidden == 0
            )
            .padding(.top, index == 0 ? 10 : 0)
        }
        if hidden > 0 {
            Button { allAttention = true } label: {
                PendingMoreRow(text: L10n.homeMoreWaiting(count: hidden))
            }
            .buttonStyle(RowHighlight())
        }
    }

    @ViewBuilder private var runningSection: some View {
        if !home.running.isEmpty {
            SectionTitle(title: L10n.homeLive(), dated: false)
            let foldLimit = Int(home.runningFoldLimit)
            let rows = allRunning || foldLimit <= 0
                ? home.running
                : Array(home.running.prefix(foldLimit))
            ForEach(Array(rows.enumerated()), id: \.element.listID) { index, row in
                HomeSessionRow(row: row, last: index == rows.count - 1)
            }
            if rows.count < home.running.count {
                LinkButton(L10n.homeMoreLive(count: home.running.count - rows.count), chevron: true) {
                    allRunning = true
                }
                .font(.subheadline)
                .padding(.horizontal, DS.Space.page)
            }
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

    @ViewBuilder private var tailSection: some View {
        let tail = home.endedTail
        let summaryText = tail.summaryText.rendered()
        let tailText = tail.text.rendered()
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
                    .buttonStyle(.plain)
                } else if !tailText.isEmpty {
                    Text(tailText)
                        .font(.subheadline)
                        .foregroundStyle(DS.ink2)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
            }
            .padding(.horizontal, DS.Space.page)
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

    private func note(_ text: String) -> some View {
        Text(text).font(.body).foregroundStyle(DS.ink2)
            .fixedSize(horizontal: false, vertical: true)
            .padding(.horizontal, DS.Space.page).padding(.top, 10).padding(.bottom, 16)
            .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// The top of the page (design-system §6 「范围胶囊」).
private struct HomeTopBar: View {
    let scopeSelectable: Bool
    let scopeKey: String
    let scopeTitle: String
    let onScope: () -> Void
    @Environment(Navigator.self) private var nav
    @Environment(\.sidebarCreate) private var create

    var body: some View {
        GlassGroup {
            HStack(spacing: 10) {
                if scopeSelectable {
                    Button(action: onScope) {
                        HStack(spacing: 7) {
                            if !scopeKey.isEmpty { Avatar(scopeKey) } else { Avatar.all() }
                            Text(scopeTitle).font(.subheadline.weight(.semibold)).foregroundStyle(DS.ink).lineLimit(1)
                            Image(systemName: "chevron.down").font(.footnote.weight(.semibold)).foregroundStyle(DS.ink2)
                        }
                        .padding(.leading, 8).padding(.trailing, 14)
                        .frame(minHeight: DS.minHit)
                        .contentShape(Capsule())
                    }
                    .buttonStyle(GlassPressStyle())
                    .glass(Capsule())
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel(scopeTitle)
                    .accessibilityHint(L10n.homeIosChangeScope())
                    .accessibilityAddTraits(.isButton)
                    .accessibilityIdentifier("scope-title")
                }
                Spacer(minLength: 0)
                if let create {
                    SidebarCreateButton(create: create, schedules: false)
                } else {
                    GlassIconButton("gearshape", label: L10n.commonSettings()) { nav.open(.settings) }
                        .accessibilityIdentifier("settings-button")
                }
            }
        }
        .padding(.horizontal, DS.Space.card)
        .padding(.top, 4).padding(.bottom, 8)
        .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
    }
}

/// The sentence at the top (design-system §6 「大标题」).
private struct HomeHeadlineView: View {
    let headline: PBCoreHomeHeadlineView
    let connection: PBConnectionViewModel
    @State private var details = false

    var body: some View {
        let subText = headline.sub.rendered()
        VStack(alignment: .leading, spacing: 7) {
            title
                .font(.largeTitle.bold())
                .foregroundStyle(DS.ink)
                .fixedSize(horizontal: false, vertical: true)
                .accessibilityAddTraits(.isHeader)
                .accessibilityIdentifier("home-headline")
            if !subText.isEmpty || headline.detailsAction {
                HStack(alignment: .firstTextBaseline, spacing: 12) {
                    if !subText.isEmpty {
                        Text(subText)
                            .font(headline.subPath ? .subheadline.monospaced() : .body)
                            .foregroundStyle(headline.subError ? DS.red : DS.ink2)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    if headline.detailsAction {
                        LinkButton(L10n.commonDetails()) { details = true }.font(.body).padding(.vertical, -12)
                    }
                }
            }
        }
        .padding(.horizontal, DS.Space.page)
        .padding(.top, 6)
        .frame(maxWidth: .infinity, alignment: .leading)
        .kitSheet(isPresented: $details) {
            ServerDetails(connection: connection) { details = false }
        }
    }

    private var title: Text {
        let rendered = headline.title.rendered()
        if headline.kind == .waiting && headline.highlightCount > 0 {
            var attributed = AttributedString(rendered)
            if let range = attributed.range(of: String(headline.highlightCount)) {
                attributed[range].foregroundColor = DS.orange
            }
            return Text(attributed)
        }
        return Text(rendered)
    }
}

/// Notices under the headline, rendered directly from Core's `PBCoreBannerView` list.
private struct HomeNotices: View {
    let banners: [PBCoreBannerView]
    let onOpenSecurity: () -> Void
    let onRetryLoad: () -> Void

    var body: some View {
        VStack(spacing: 8) {
            #if DEBUG
            // -homeBanners: the long banners of a lease that ends and one for content the app cannot show, as the core words them.
            if HomeLaunch.flag("-homeBanners") {
                Notice(L10n.homeLeaseEnding(name: "iPhone", time: "12月25日 18:30"), tone: .attention)
                Notice(L10n.homeLeaseEnded(name: "iPhone"), tone: .attention)
                Notice(L10n.homeUnreadContentBanner(agent: "Claude Code", machine: "MacBook"), tone: .plain)
            }
            #endif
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

/// 看哪个项目: rendered directly from `home.scopeMenu` and `home.sidebarProjects`.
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
                                Text(all.subtitle.rendered()).font(.footnote).foregroundStyle(DS.ink2).lineLimit(1)
                            }
                            .frame(maxWidth: .infinity, alignment: .leading)
                            check(all.checked)
                        }
                        .padding(.vertical, 6)
                        .frame(minHeight: 52)
                    }
                    .buttonStyle(RowHighlight())
                    .accessibilityAddTraits(all.checked ? .isSelected : [])
                }
            } row: { pr in
                let current = pr.key == home.scopeKey
                CoreProjectRow(row: pr, action: { choose(pr.key) }) { check(current) }
                    .accessibilityAddTraits(current ? .isSelected : [])
            }
            // One white row of its own: blue words, › at the end.
            SheetGroup {
                Button {
                    onClose()
                    nav.open(.manageProjects)
                } label: {
                    HStack {
                        Text(L10n.homeManageProjects()).font(.body).foregroundStyle(DS.blue)
                        Spacer(minLength: 8)
                        Image(systemName: "chevron.right").font(.footnote.weight(.semibold)).foregroundStyle(DS.ink3).accessibilityHidden(true)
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
        return Image(systemName: checkSymbol).font(.body.weight(.semibold)).foregroundStyle(DS.blue).opacity(on ? 1 : 0)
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

/// An ended row keyed by its date group too: at midnight, or when the local
/// calendar arrives, a session moves from one group to the next, and the lazy
/// stack must build a new row there rather than keep the old one.
private struct EndedEntry: Identifiable {
    let group: String
    let row: PBCoreEndedRowView
    var id: String { "end:\(group):\(row.sessionID)" }
}
