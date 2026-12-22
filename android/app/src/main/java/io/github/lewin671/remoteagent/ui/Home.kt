package io.github.lewin671.remoteagent.ui

import android.content.Context
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyItemScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.core.HomeScopeStore
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.*
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map

/**
 * Device-local Home scope persistence storing only an HMAC token ("all" or "project:<hmac>")
 * in SharedPreferences, never plaintext project paths.
 */
object HomeScopes {
    private fun store(context: Context) =
        context.applicationContext.getSharedPreferences("home-scope", Context.MODE_PRIVATE)

    fun storeAdapter(context: Context): HomeScopeStore = object : HomeScopeStore {
        override fun readToken(): String? = store(context).getString("scope", null)
        override fun writeToken(token: String) {
            store(context).edit().putString("scope", token).apply()
        }
        override fun clear() {
            store(context).edit().clear().apply()
        }
    }

    /** Forgotten with the account: the mark is one of its projects'. */
    fun clear(context: Context) {
        store(context).edit().clear().apply()
    }
}

@Composable
private fun HomeDiskReminders() {
    val remote = LocalRemote.current
    val reminders by remember(remote) {
        remote.settingsView.map { it.diskRemindersList }.distinctUntilChanged()
    }.collectAsState(initial = remote.settingsView.value.diskRemindersList)
    DiskReminderCards(reminders)
}

/**
 * 主页 (client-v58 #home): renders Core's [HomeViewModel] directly.
 */
@Composable
fun HomeScreen() {
    val remote = LocalRemote.current
    val vm by remote.homeView.collectAsState()
    HomeScreenContent(vm)
}

/**
 * [sidebar] is the wide window's own version of this same page (design-system §6 宽屏「侧栏」),
 * drawn by the same rows and states as the phone so nothing here has two drawings: no big headline
 * and no floating waiting card (the main pane beside it carries whatever is open instead, so the
 * single item a phone promotes to that card is just another row here), 新任务 moves to the top bar
 * at the right, and the bottom is 会话/定时 plus the gear instead of the phone's tab bar and FAB.
 */
@Composable
internal fun HomeScreenContent(vm: HomeViewModel, sidebar: Boolean = false) {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val connView by remote.coreHost.connectionView.collectAsState()

    var filterText by remember(vm.scopeKey) { mutableStateOf(vm.filterQuery) }
    LaunchedEffect(vm.filterQuery) {
        if (vm.filterQuery.isEmpty() && filterText.isNotEmpty()) filterText = ""
    }
    val wide = sidebar || LocalConfiguration.current.screenWidthDp >= 600
    var allAttention by remember(vm.scopeKey) { mutableStateOf(false) }
    var allRunning by remember(vm.scopeKey, vm.filterQuery) { mutableStateOf(false) }

    val showCard = !sidebar && vm.hasTopAttentionCard() && vm.topAttentionCard.approvalId.isNotEmpty()
    val showQuestion = !sidebar && !showCard && vm.hasTopAttentionQuestion() && vm.topAttentionQuestion.questionId.isNotEmpty()
    // The sidebar never draws the big card a phone promotes one item to, so nothing is excluded here.
    val attentionRows = if (sidebar) vm.attentionList else vm.attentionList.filterNot { it.promotedToTop }
    val visibleAttention =
        if (wide || allAttention || vm.attentionFoldLimit <= 0 || attentionRows.size <= vm.attentionFoldLimit) attentionRows
        else attentionRows.take(vm.attentionFoldLimit)
    val hiddenAttentionCount = attentionRows.size - visibleAttention.size

    val visibleRunning =
        if (wide || allRunning || vm.runningFoldLimit <= 0 || vm.runningList.size <= vm.runningFoldLimit) vm.runningList
        else vm.runningList.take(vm.runningFoldLimit)
    val hiddenRunningCount = vm.runningList.size - visibleRunning.size

    // While a card waits for a decision, the card holds the one thing to do and the new-task button steps back.
    val resolvedPhases = setOf(HomeFocusPhase.HOME_FOCUS_PHASE_RESOLVED_THIS_CLIENT, HomeFocusPhase.HOME_FOCUS_PHASE_RESOLVED_ELSEWHERE)
    val cardOpen = (showCard && vm.topAttentionCard.phase !in resolvedPhases) ||
        (showQuestion && vm.topAttentionQuestion.phase !in resolvedPhases)
    val hasRows = showCard || showQuestion || visibleAttention.isNotEmpty() || visibleRunning.isNotEmpty() || vm.endedGroupsCount > 0 || vm.hasEndedTail()
    var calm by remember { mutableStateOf(false) }
    LaunchedEffect(vm.scopeKey, vm.filterQuery, hasRows) {
        calm = false
        if (hasRows) {
            delay(Motion.SLOW + 120L)
            calm = true
        }
    }

    var pick by rememberSaveable { mutableStateOf(false) }
    var menu by rememberSaveable { mutableStateOf(false) }
    var details by remember { mutableStateOf(false) }
    var updating by remember { mutableStateOf(false) }

    val hasHeadline = !sidebar && vm.hasHeadline() && (vm.headline.kind != HeadlineKind.HEADLINE_KIND_UNSPECIFIED || vm.headline.title.isCoreTextNotEmpty())
    val startFirst = { if (vm.scopeKey.isNotEmpty()) nav.projectNew(vm.scopeKey) else pick = true }

    val list = rememberLazyListState()
    ShellPage(
        Modifier.fillMaxSize(),
        docked = sidebar,
        top = {
            Box(Modifier.weight(1f)) {
                if (vm.scopeSelectable) {
                    ScopeCapsule(vm.scopeKey, uiText(vm.scopeTitle)) { menu = true }
                }
            }
            if (sidebar) {
                SidebarNewTaskButton(uiText(UiMessages.homeNewTask()), Lucide.SquarePen, vm.canStart, startFirst)
            } else {
                GlassButton(Lucide.Settings, uiText(UiMessages.commonSettings()), nav.settings)
            }
        },
        bottom = {
            if (sidebar) {
                SidebarBottomBar(ShellTab.SESSIONS, connView, line = list.canScrollForward, onSelect = { if (it == ShellTab.SCHEDULES) nav.schedules() }, onSettings = nav.settings)
            } else {
                ShellBottom(
                    ShellTab.SESSIONS, uiText(UiMessages.homeNewTask()), Lucide.SquarePen, enabled = vm.canStart, quiet = cardOpen,
                    onAction = startFirst,
                )
            }
        },
    ) {
        LazyColumn(
            Modifier.fillMaxSize().align(Alignment.TopCenter).widthIn(max = 760.dp).testTag("home-list"),
            state = list,
            contentPadding = if (sidebar) PaddingValues(top = shellPadding().calculateTopPadding(), bottom = 12.dp) else shellPadding(),
        ) {
            item(key = "headline") {
                Column {
                    if (hasHeadline) Headline(vm.headline) { details = true }
                    UpdateNotice(Modifier.padding(start = 16.dp, end = 16.dp, top = 10.dp)) { updating = true }
                    CoreBanners(vm.bannersList, Modifier.padding(start = 16.dp, end = 16.dp, top = 10.dp)) { action ->
                        when (action) {
                            BannerAction.BANNER_ACTION_OPEN_SECURITY -> nav.recovery()
                            BannerAction.BANNER_ACTION_RETRY_LOAD -> remote.coreHost.retryHomeLoad()
                            else -> Unit
                        }
                    }
                    if (vm.canFilter) FilterField(
                        filterText,
                        { filterText = it; remote.coreHost.setHomeFilter(it) },
                        Modifier.padding(start = 16.dp, end = 16.dp, top = 18.dp),
                    )
                }
            }
            item(key = "disk-reminders") {
                HomeDiskReminders()
            }
            val emptyKind = if (vm.hasEmpty()) vm.empty.kind else HomeEmptyKind.HOME_EMPTY_KIND_UNSPECIFIED
            if (emptyKind == HomeEmptyKind.HOME_EMPTY_KIND_LOADING) {
                item(key = "loading") {
                    var showLoading by remember { mutableStateOf(false) }
                    LaunchedEffect(Unit) {
                        delay(300)
                        showLoading = true
                    }
                    if (showLoading) Skeleton()
                }
            } else if (emptyKind != HomeEmptyKind.HOME_EMPTY_KIND_UNSPECIFIED && emptyKind != HomeEmptyKind.HOME_EMPTY_KIND_NONE) {
                item(key = "empty") {
                    EmptyHomeView(
                        vm.empty,
                        onPair = nav.pair,
                        onStartFirst = { if (vm.scopeKey.isNotEmpty()) nav.projectNew(vm.scopeKey) else pick = true },
                        onRetry = { remote.coreHost.retryHomeLoad() },
                    )
                }
            }

            @Composable
            fun LazyItemScope.animatedItem(content: @Composable () -> Unit) {
                Box(if (calm) Modifier.animateItem(Motion.fadeInSpec(), Motion.enter(Motion.BASE), Motion.fadeOutSpec()) else Modifier) {
                    content()
                }
            }

            if (showCard) {
                item(key = "card:${vm.topAttentionCard.approvalId}") {
                    animatedItem {
                        androidx.compose.runtime.key(vm.topAttentionCard.approvalId) {
                            ApprovalCard(
                                vm.topAttentionCard,
                                onOpen = { nav.session(vm.topAttentionCard.sessionId) },
                                modifier = Modifier.padding(start = 16.dp, end = 16.dp, top = 20.dp),
                            )
                        }
                    }
                }
            }
            if (!sidebar && !showCard) {
                item(key = "top-question") {
                    animatedItem {
                        HomeQuestionSlot(
                            question = if (showQuestion) vm.topAttentionQuestion else null,
                            onOpenSession = { sid -> nav.session(sid) },
                            onOpenTerminal = { sid -> nav.sessionTerminal(sid) },
                            modifier = Modifier.padding(start = 16.dp, end = 16.dp, top = 20.dp),
                        )
                    }
                }
            }
            if (sidebar && attentionRows.isNotEmpty()) {
                item(key = "label:pending") {
                    animatedItem { GroupTitle(uiText(UiMessages.homePendingLabel(count = attentionRows.size)), date = false) }
                }
            }
            itemsIndexed(visibleAttention, key = { _, r -> "att:${r.sessionId}" }) { idx, row ->
                val last = idx == visibleAttention.lastIndex && hiddenAttentionCount == 0
                animatedItem {
                    PendingRow(row, first = idx == 0, last = last, underCard = showCard || showQuestion) { nav.session(row.sessionId) }
                }
            }
            if (hiddenAttentionCount > 0) {
                item(key = "more:attention") {
                    animatedItem {
                        MoreRow(uiText(UiMessages.homeMoreWaiting(count = hiddenAttentionCount))) { allAttention = true }
                    }
                }
            }

            if (visibleRunning.isNotEmpty()) {
                item(key = "label:running") {
                    animatedItem { GroupTitle(uiText(UiMessages.homeLive()), date = false) }
                }
                itemsIndexed(visibleRunning, key = { _, r -> "run:${r.sessionId}" }) { idx, row ->
                    animatedItem {
                        SessionRow(row, last = idx == visibleRunning.lastIndex) {
                            remote.coreHost.selectHomeSession(row.sessionId)
                            nav.session(row.sessionId)
                        }
                    }
                }
                if (hiddenRunningCount > 0) {
                    item(key = "more:running") {
                        animatedItem {
                            ListMore(uiText(UiMessages.homeMoreLive(count = hiddenRunningCount)), { allRunning = true })
                        }
                    }
                }
            }

            for (group in vm.endedGroupsList) {
                item(key = "label:${group.groupKey}") {
                    animatedItem { GroupTitle(uiText(group.label), date = true) }
                }
                itemsIndexed(group.itemsList, key = { _, r -> "end:${r.sessionId}" }) { idx, row ->
                    animatedItem {
                        EndedRow(row, last = idx == group.itemsList.lastIndex) {
                            remote.coreHost.selectHomeSession(row.sessionId)
                            nav.session(row.sessionId)
                        }
                    }
                }
            }

            if (vm.hasEndedTail() && (vm.endedTail.summaryText.isCoreTextNotEmpty() || vm.endedTail.text.isCoreTextNotEmpty())) {
                item(key = "tail") {
                    val tail = vm.endedTail
                    if (tail.autoLoadToken.isNotEmpty()) {
                        LaunchedEffect(tail.autoLoadToken) {
                            remote.coreHost.loadMoreHomeEnded()
                        }
                    }
                    animatedItem {
                        Column(Modifier.testTag("timeline-tail")) {
                            if (tail.summaryText.isCoreTextNotEmpty()) {
                                ListMore(uiText(tail.summaryText), null)
                            }
                            if (tail.text.isCoreTextNotEmpty()) {
                                ListMore(
                                    uiText(tail.text),
                                    when {
                                        tail.retry -> ({ remote.coreHost.retryHomeLoad() })
                                        tail.canLoadMore -> ({ remote.coreHost.loadMoreHomeEnded() })
                                        else -> null
                                    },
                                )
                            }
                        }
                    }
                }
            }
        }
    }

    if (updating) UpdateSheet { updating = false }
    if (details) ServerDetails(connView) { details = false }
    if (pick) PickProjectSheet(vm.sidebarProjects, onClose = { pick = false })
    if (menu) ScopeSheet(vm, onPick = { remote.coreHost.setHomeScope(it) }) { menu = false }
}

/** Core-driven banners shared by Home and ManageProjects. */
@Composable
internal fun CoreBanners(
    banners: List<BannerView>,
    modifier: Modifier = Modifier,
    onAction: (BannerAction) -> Unit = {},
) {
    banners.forEach { b ->
        val msg = uiText(b.text)
        if (msg.isNotEmpty()) {
            val tone = when {
                b.errorTone -> NoticeTone.ERROR
                b.warnTone -> NoticeTone.WARN
                else -> NoticeTone.PLAIN
            }
            val act = uiText(b.actionLabel).ifEmpty { null }
            val clickable = act != null && b.action != BannerAction.BANNER_ACTION_UNSPECIFIED
            Notice(
                msg,
                modifier,
                tone,
                action = if (clickable) act else null,
                onAction = if (clickable) ({ onAction(b.action) }) else null,
                icon = if (b.syncing) Lucide.LoaderCircle else null,
            )
        }
    }
}

/**
 * The sentence at the top (design-system §6 大标题): 34 / 700, count in orange, and subtitle.
 */
@Composable
internal fun Headline(h: HomeHeadlineView, onDetails: () -> Unit) {
    val p = pal
    val ms = if (Motion.reduced) 100 else 200
    val key = Triple(h.kind, uiText(h.title), uiText(h.sub))
    AnimatedContent(
        targetState = key,
        transitionSpec = { fadeIn(tween(ms)) togetherWith fadeOut(tween(ms)) },
    ) { (_, _, sub) ->
        Column {
            Text(
                uiHighlightedText(h.title, h.highlightArg, SpanStyle(color = p.orange)),
                style = T.title, color = p.ink,
                modifier = Modifier.fillMaxWidth().padding(start = 24.dp, end = 24.dp, top = 6.dp).semantics { heading() }.testTag("headline"),
            )
            Row(
                Modifier.fillMaxWidth().padding(start = 24.dp, end = 24.dp, top = 7.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    sub.ifEmpty { uiText(UiMessages.connectionPreviousBelow()) },
                    minLines = 1,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    style = if (h.subPath) T.mono13.copy(fontSize = 15.sp, lineHeight = 21.sp) else T.s17,
                    color = if (h.subError) p.red else p.ink2,
                    modifier = Modifier.weight(1f, fill = false).then(
                        if (sub.isEmpty()) Modifier.alpha(0f).clearAndSetSemantics {} else Modifier,
                    ),
                )
                if (h.detailsAction) Box(
                    Modifier.heightIn(min = 44.dp).clickable(role = Role.Button, onClick = onDetails).padding(start = 12.dp, end = 4.dp),
                    contentAlignment = Alignment.Center,
                ) { Text(uiText(UiMessages.commonDetails()), style = T.s17, color = p.blue) }
            }
        }
    }
}

@Composable
private fun EmptyNote(text: String) {
    Text(text, style = T.s17.copy(lineHeight = 24.sp), color = pal.ink2, modifier = Modifier.padding(start = 24.dp, end = 24.dp, top = 14.dp))
}

@Composable
internal fun EmptyHomeView(
    empty: HomeEmptyView,
    onPair: () -> Unit,
    onStartFirst: () -> Unit = {},
    onRetry: () -> Unit,
) {
    val msg = uiText(empty.message)
    Column {
        if (msg.isNotEmpty()) EmptyNote(msg)
        if (empty.canAddDevice) PillButton(uiText(UiMessages.homeAddDevice()), onPair, Modifier.padding(start = 24.dp, top = 20.dp), ButtonKind.INK, icon = Lucide.Plus)
        if (empty.canStartFirst) PillButton(uiText(UiMessages.homeStartFirst()), onStartFirst, Modifier.padding(start = 24.dp, top = 20.dp), ButtonKind.INK, icon = Lucide.Plus)
        if (empty.canRetry) PillButton(uiText(UiMessages.commonRetry()), onRetry, Modifier.padding(start = 24.dp, top = 20.dp), ButtonKind.INK)
    }
}

@Composable
internal fun ScopeCapsule(scopeKey: String, title: String, modifier: Modifier = Modifier, onOpen: () -> Unit) {
    val p = pal
    GlassCapsule(onOpen, modifier.testTag("scope-title"), onClickLabel = uiText(UiMessages.homeAndroidChangeScope())) {
        ProjectAvatar(title, 28, all = scopeKey.isEmpty())
        Spacer(Modifier.size(7.dp))
        Text(title, style = T.s15b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
        Spacer(Modifier.size(4.dp))
        Ic(Lucide.ChevronDown, 15.dp, p.ink3)
    }
}

/** 新任务 in the sidebar (design-system §6 侧栏): a level-3 button with a thin edge, ink words and
 * icon, not an ink fill — it is always there, so it does not need the loudest colour; the solid
 * ink fill stays for the one primary action in view (allow, send, start). */
@Composable
internal fun SidebarNewTaskButton(text: String, icon: ImageVector, enabled: Boolean, onClick: () -> Unit) {
    val p = pal
    // At a large font its words would leave the scope beside it no room: the icon alone, still named.
    val words = LocalDensity.current.fontScale < 1.5f
    Row(
        Modifier.heightIn(min = 44.dp)
            .disabledAlpha(enabled)
            .floating(p, Radii.Pill, enabled).clip(Radii.Pill).background(Tier.s3(p.dark))
            .border(0.5.dp, Tier.rim(p.dark), Radii.Pill)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .then(if (words) Modifier else Modifier.semantics { contentDescription = text })
            .padding(horizontal = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Ic(icon, 16.dp, p.ink)
        if (words) Text(text, style = T.s13b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

/**
 * The sidebar's own fixed bottom bar (design-system §6 侧栏): 会话/定时 as a segmented control (not
 * the phone's pill tabs) with the gear beside it, and — only while disconnected — one line above it
 * naming the connection state, the same sentence a session shows under its segmented control.
 */
@Composable
internal fun SidebarBottomBar(active: ShellTab, connView: ConnectionViewModel, line: Boolean = false, onSelect: (ShellTab) -> Unit, onSettings: () -> Unit) {
    val remote = LocalRemote.current
    val home by remote.homeView.collectAsState()
    val schedules by remote.schedulesView.collectAsState()
    val p = pal
    val copy = uiText()
    // [line] says that the list above goes on (design-system §6 侧栏).
    Column(Modifier.fillMaxWidth().then(if (line) Modifier.topLine(p.sep) else Modifier)) {
        ConnBanner(connView)
        Row(
            Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, bottom = 12.dp, top = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Row(Modifier.weight(1f).clip(Radii.Pill).background(Tier.s2(p.dark)).padding(3.dp).selectableGroup()) {
                for (tab in ShellTab.entries) {
                    val on = tab == active
                    val count = if (tab == ShellTab.SESSIONS) home.waitingTotal else schedules.attentionCount1
                    val newResults = tab == ShellTab.SCHEDULES && schedules.hasNewResults
                    val label = uiText(tab.label)
                    val spoken = when {
                        count > 0 && tab == ShellTab.SESSIONS -> uiText(UiMessages.homeAndroidSessionsPending(count))
                        count > 0 -> uiText(UiMessages.homeAndroidSchedulesPending(count))
                        tab == ShellTab.SCHEDULES && newResults -> uiText(UiMessages.homeAndroidSchedulesNew())
                        else -> label
                    }
                    SidebarTab(label, on, count, newResults, spoken) { if (!on) onSelect(tab) }
                }
            }
            GlassButton(Lucide.Settings, copy(UiMessages.commonSettings()), onSettings)
        }
    }
}

/** One of the sidebar's two tabs. Its [count] is never cut: at a large font the label gives way. */
@Composable
internal fun RowScope.SidebarTab(label: String, on: Boolean, count: Int, newResults: Boolean, spoken: String, onClick: () -> Unit) {
    val p = pal
    Row(
        Modifier.weight(1f).heightIn(min = 44.dp).clip(Radii.Pill)
            .then(if (on) Modifier.background(Tier.s3(p.dark)).border(0.5.dp, Tier.rim(p.dark), Radii.Pill) else Modifier)
            .selectable(selected = on, role = Role.Tab, onClick = onClick)
            .semantics(mergeDescendants = true) { contentDescription = spoken }
            .padding(horizontal = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp, Alignment.CenterHorizontally),
    ) {
        Text(label, style = T.s13b, color = if (on) p.ink else p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
        if (count > 0) TabBadge(count) else if (newResults) Box(Modifier.size(9.dp).clip(CircleShape).background(p.blue))
    }
}

private const val HOME_SCOPE_PICKER_KEY = "home-scope"

@Composable
internal fun ScopeSheet(vm: HomeViewModel, onPick: (String) -> Unit, onClose: () -> Unit) {
    val p = pal
    val nav = LocalNav.current
    val remote = LocalRemote.current
    val dirPicker by remember(remote) { remote.coreHost.watchDirPicker(HOME_SCOPE_PICKER_KEY) }
        .collectAsState(initial = DirPickerView.getDefaultInstance())
    var browsing by remember { mutableStateOf(false) }
    Sheet(onClose, scroll = !browsing) {
        if (browsing) {
            CoreDirPickerBody(
                dirPicker,
                onBack = { remote.coreHost.closeDirPicker(HOME_SCOPE_PICKER_KEY); browsing = false },
                onChosen = { _, path ->
                    browsing = false
                    onClose()
                    remote.coreHost.addProject(path, HOME_SCOPE_PICKER_KEY)
                },
            )
            return@Sheet
        }
        Box(Modifier.fillMaxWidth().padding(bottom = 10.dp)) {
            Text(uiText(UiMessages.homeChooseScope()), style = T.s17b, color = p.ink, textAlign = TextAlign.Center, modifier = Modifier.align(Alignment.Center))
            Box(Modifier.align(Alignment.CenterEnd).heightIn(min = 44.dp).clickable(role = Role.Button, onClick = onClose), contentAlignment = Alignment.Center) {
                Text(uiText(UiMessages.commonCancel()), style = T.s17, color = p.blue)
            }
        }
        @Composable
        fun check(on: Boolean) {
            val currentScope = uiText(UiMessages.homeAndroidCurrentScope())
            Box(Modifier.size(44.dp).semantics { if (on) contentDescription = currentScope }, contentAlignment = Alignment.Center) {
                if (on) Ic(Lucide.Check, 18.dp, p.blue)
            }
        }
        val allRow = vm.scopeMenuList.firstOrNull { it.allProjects }
        CoreProjectList(
            vm.sidebarProjects,
            onSearch = { remote.coreHost.setProjectSearch(it) },
            onNew = { remote.coreHost.openDirPicker(HOME_SCOPE_PICKER_KEY, forNewTask = true); browsing = true },
            first = allRow?.let { all ->
                @Composable {
                    Row(
                        Modifier.fillMaxWidth().heightIn(min = 52.dp).clickable(role = Role.Button) {
                            onPick("")
                            onClose()
                        }.padding(vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        ProjectAvatar("", 28, all = true)
                        Column(Modifier.weight(1f)) {
                            Text(uiText(all.name), style = T.s17b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Text(uiText(all.subtitle), style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                        check(all.checked)
                    }
                }
            },
            foot = {
                Row(
                    Modifier.fillMaxWidth().heightIn(min = 50.dp)
                        .clickable(role = Role.Button) {
                            onClose()
                            nav.manageProjects()
                        }.padding(end = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(uiText(UiMessages.homeManageProjects()), style = T.s17, color = p.ink, modifier = Modifier.weight(1f))
                    Ic(Lucide.ChevronRight, 18.dp, p.ink3)
                }
            },
        ) { pr ->
            CoreProjectRow(
                pr,
                retryEnabled = false,
                onClick = { onPick(pr.key); onClose() },
            ) { check(vm.scopeKey == pr.key) }
        }
    }
}
