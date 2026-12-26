package io.github.lewin671.remoteagent.ui

import android.content.Context
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.toSize
import io.github.lewin671.remoteagent.core.HomeScopeStore
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.BannerAction
import io.github.lewin671.remoteagent.core.proto.HomeEmptyKind
import io.github.lewin671.remoteagent.core.proto.HomeViewModel
import io.github.lewin671.remoteagent.core.proto.SessionMenuItemKind
import io.github.lewin671.remoteagent.core.proto.SessionSimpleCommandKind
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
private fun HomeDiskReminders(modifier: Modifier = Modifier) {
    val remote = LocalRemote.current
    val reminders by remember(remote) {
        remote.settingsView.map { it.diskRemindersList }.distinctUntilChanged()
    }.collectAsState(initial = remote.settingsView.value.diskRemindersList)
    DiskReminderCards(reminders, modifier)
}

/**
 * Home screen: renders Core's [HomeViewModel] directly.
 */
@Composable
fun HomeScreen() {
    val remote = LocalRemote.current
    val vm by remote.homeView.collectAsState()
    HomeScreenContent(vm)
}

private data class PressedHomeTile(
    val sessionId: String,
    val boundsInWindow: Rect = Rect.Zero,
)

@Composable
internal fun HomeScreenContent(
    vm: HomeViewModel,
    sidebar: Boolean = false,
) {
    val remote = LocalRemote.current
    val nav = LocalNav.current

    var filterText by remember(vm.scopeKey) { mutableStateOf(vm.filterQuery) }
    LaunchedEffect(vm.filterQuery) {
        if (vm.filterQuery.isEmpty() && filterText.isNotEmpty()) filterText = ""
    }
    var sidebarSearchOpen by rememberSaveable(vm.scopeKey) { mutableStateOf(false) }
    LaunchedEffect(vm.canFilter, filterText) {
        if (!vm.canFilter && filterText.isEmpty() && sidebarSearchOpen) {
            sidebarSearchOpen = false
        }
    }

    var pick by rememberSaveable { mutableStateOf(false) }
    var scopeSheetOpen by rememberSaveable { mutableStateOf(false) }
    var details by remember { mutableStateOf(false) }
    var updating by remember { mutableStateOf(false) }

    var pressedTile by remember { mutableStateOf<PressedHomeTile?>(null) }
    var renamingSession by remember { mutableStateOf<Pair<String, String>?>(null) }
    var stoppingSession by remember { mutableStateOf<String?>(null) }

    val startFirst = { if (vm.scopeKey.isNotEmpty()) nav.projectNew(vm.scopeKey) else pick = true }
    val scopeTitleText = uiText(vm.scopeTitle)
    val subtitleText = uiText(vm.subtitle)
    val waitingTitle = uiText(vm.waitingSectionTitle)

    val list = rememberLazyListState()

    if (sidebar) {
        ShellPage(
            Modifier.fillMaxSize(),
            docked = true,
            topClear = 52.dp,
            top = {
                if ((sidebarSearchOpen && vm.canFilter) || filterText.isNotEmpty()) {
                    FilterField(
                        value = filterText,
                        onChange = { next ->
                            filterText = next
                            remote.coreHost.setHomeFilter(next)
                        },
                        modifier = Modifier.weight(1f),
                        alwaysShowClear = true,
                        autoFocus = sidebarSearchOpen,
                        onClose = {
                            sidebarSearchOpen = false
                            if (filterText.isNotEmpty()) {
                                filterText = ""
                                remote.coreHost.setHomeFilter("")
                            }
                        },
                    )
                } else {
                    SidebarScopeHeading(
                        title = scopeTitleText,
                        selectable = vm.scopeSelectable,
                        modifier = Modifier.weight(1f).padding(start = 10.dp),
                        onOpen = { scopeSheetOpen = true },
                    )
                    if (vm.canFilter) {
                        SidebarIconButton(
                            icon = Lucide.Search,
                            label = uiText(UiMessages.homeFilterTitle()),
                            onClick = { sidebarSearchOpen = true },
                        )
                    }
                    SidebarNewTaskButton(
                        text = uiText(UiMessages.homeNewTask()),
                        icon = Lucide.SquarePen,
                        enabled = vm.canStart,
                        onClick = startFirst,
                    )
                }
            },
            bottom = {
                val schedulesVm by remote.schedulesView.collectAsState()
                SidebarBottomBar(
                    active = ShellTab.SESSIONS,
                    home = vm,
                    schedules = schedulesVm,
                    line = false,
                    onSelect = { if (it == ShellTab.SCHEDULES) nav.schedules() },
                    onSettings = nav.settings,
                    onDetails = { details = true },
                )
            },
        ) {
            LazyColumn(
                Modifier.fillMaxSize().testTag("home-list"),
                state = list,
                contentPadding = PaddingValues(top = 56.dp, bottom = 14.dp),
            ) {
                item(key = "sidebar-top-notices") {
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        UpdateNotice(Modifier.padding(start = 8.dp, end = 8.dp, top = 4.dp)) { updating = true }
                        if (vm.bannersCount > 0) {
                            CoreBanners(vm.bannersList, Modifier.padding(start = 8.dp, end = 8.dp, top = 4.dp)) { act ->
                                when (act) {
                                    BannerAction.BANNER_ACTION_OPEN_SECURITY -> nav.recovery()
                                    BannerAction.BANNER_ACTION_RETRY_LOAD -> remote.coreHost.retryHomeLoad()
                                    else -> Unit
                                }
                            }
                        }
                        HomeDiskReminders(Modifier.padding(top = 4.dp))
                    }
                }
                val emptyKind = if (vm.hasEmpty()) vm.empty.kind else HomeEmptyKind.HOME_EMPTY_KIND_UNSPECIFIED
                val hasSidebarRows = vm.attentionCount > 0 || vm.runningCount > 0 || vm.endedGroupsCount > 0
                if (!hasSidebarRows && emptyKind == HomeEmptyKind.HOME_EMPTY_KIND_LOADING) {
                    item(key = "loading") { DelayedHomeSkeleton() }
                } else if (!hasSidebarRows && emptyKind != HomeEmptyKind.HOME_EMPTY_KIND_UNSPECIFIED && emptyKind != HomeEmptyKind.HOME_EMPTY_KIND_NONE) {
                    item(key = "empty") {
                        val note = uiText(vm.empty.sidebarNote)
                        if (note.isNotEmpty()) ListMore(note, onClick = null)
                    }
                }
                if (vm.attentionCount > 0) {
                    if (waitingTitle.isNotEmpty()) {
                        item(key = "label:pending") {
                            GroupTitle(waitingTitle, date = false)
                        }
                    }
                    itemsIndexed(vm.attentionList, key = { _, r -> "att:${r.sessionId}" }) { idx, row ->
                        PendingRow(
                            row,
                            first = idx == 0,
                            last = idx == vm.attentionCount - 1,
                            onLongClick = if (row.menuItemsCount > 0) ({
                                pressedTile = PressedHomeTile(sessionId = row.sessionId)
                            }) else null,
                        ) {
                            nav.session(row.sessionId)
                        }
                    }
                }
                if (vm.runningCount > 0) {
                    item(key = "label:running") {
                        GroupTitle(uiText(UiMessages.homeLive()), date = false)
                    }
                    itemsIndexed(vm.runningList, key = { _, r -> "run:${r.sessionId}" }) { idx, row ->
                        SessionRow(
                            row,
                            last = idx == vm.runningCount - 1,
                            onLongClick = if (row.menuItemsCount > 0) ({
                                pressedTile = PressedHomeTile(sessionId = row.sessionId)
                            }) else null,
                        ) {
                            nav.session(row.sessionId)
                        }
                    }
                }
                for (group in vm.endedGroupsList) {
                    item(key = "label:${group.groupKey}") {
                        GroupTitle(uiText(group.label), date = true)
                    }
                    itemsIndexed(group.itemsList, key = { _, r -> "end:${r.sessionId}" }) { idx, row ->
                        EndedRow(row, last = idx == group.itemsList.lastIndex) {
                            nav.session(row.sessionId)
                        }
                    }
                }
                homeEndedTailItem(vm, onRetry = { remote.coreHost.retryHomeLoad() }, onLoadMore = { remote.coreHost.loadMoreHomeEnded() })
            }
        }
    } else {
        val singleColumn = LocalDensity.current.fontScale >= 1.5f
        val cols = if (singleColumn) 1 else 2
        val tileRows = remember(vm.tilesList, cols) { vm.tilesList.chunked(cols) }
        val hasContentRows = vm.tilesCount > 0 || vm.endedGroupsCount > 0 || vm.hasEndedTail()
        val emptyKind = if (vm.hasEmpty()) vm.empty.kind else HomeEmptyKind.HOME_EMPTY_KIND_UNSPECIFIED
        val showCenteredEmpty = !hasContentRows &&
            emptyKind != HomeEmptyKind.HOME_EMPTY_KIND_UNSPECIFIED &&
            emptyKind != HomeEmptyKind.HOME_EMPTY_KIND_NONE &&
            emptyKind != HomeEmptyKind.HOME_EMPTY_KIND_LOADING &&
            !vm.empty.saidAlready &&
            vm.bannersCount == 0

        ShellPage(
            Modifier.fillMaxSize(),
            docked = false,
            wall = WallKind.HOME,
            topClear = 76.dp,
            topFade = 24.dp,
            topTouchOverhang = 12.dp,
            topAlignment = Alignment.Top,
            top = {
                FirstLevelTopBar(
                    title = scopeTitleText,
                    selectable = vm.scopeSelectable,
                    subtitle = subtitleText,
                    keepSubtitleSlot = true,
                    isConnecting = vm.subtitleIsConnecting,
                    isOffline = vm.connection.cutOff,
                    detailsAction = vm.subtitleDetailsAction,
                    onOpenScope = { scopeSheetOpen = true },
                    onDetails = { details = true },
                    onSettings = nav.settings,
                )
            },
            bottom = {
                val schedulesVm by remote.schedulesView.collectAsState()
                ShellBottom(
                    active = ShellTab.SESSIONS,
                    action = uiText(UiMessages.homeNewTask()),
                    icon = Lucide.SquarePen,
                    enabled = vm.canStart,
                    primaryAction = vm.newTaskPrimary,
                    home = vm,
                    schedules = schedulesVm,
                    onAction = startFirst,
                )
            },
        ) {
            LazyColumn(
                Modifier.fillMaxSize().align(Alignment.TopCenter).widthIn(max = 760.dp).testTag("home-list"),
                state = list,
                contentPadding = shellPadding(top = true, topSpace = 94.dp),
            ) {
                item(key = "top-extras") {
                    val diskCount by remember(remote) {
                        remote.settingsView.map { it.diskRemindersCount }.distinctUntilChanged()
                    }.collectAsState(initial = remote.settingsView.value.diskRemindersCount)
                    val hasAnyBanner = vm.bannersList.any { uiText(it.text).isNotEmpty() } || diskCount > 0
                    Column {
                        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                            UpdateNotice(Modifier.padding(horizontal = 16.dp)) { updating = true }
                            CoreBanners(vm.bannersList, Modifier.padding(horizontal = 16.dp)) { act ->
                                when (act) {
                                    BannerAction.BANNER_ACTION_OPEN_SECURITY -> nav.recovery()
                                    BannerAction.BANNER_ACTION_RETRY_LOAD -> remote.coreHost.retryHomeLoad()
                                    else -> Unit
                                }
                            }
                            HomeDiskReminders()
                        }
                        if (hasAnyBanner && vm.canFilter) {
                            Spacer(Modifier.height(12.dp))
                        }
                        if (vm.canFilter) {
                            FilterField(
                                value = filterText,
                                onChange = {
                                    filterText = it
                                    remote.coreHost.setHomeFilter(it)
                                },
                                modifier = Modifier.padding(horizontal = 16.dp),
                            )
                        }
                        if ((hasAnyBanner || vm.canFilter) && tileRows.isNotEmpty()) {
                            Spacer(Modifier.height(12.dp))
                        }
                    }
                }

                if (!hasContentRows && emptyKind == HomeEmptyKind.HOME_EMPTY_KIND_LOADING) {
                    item(key = "loading") { DelayedHomeSkeleton() }
                } else if (!hasContentRows && !showCenteredEmpty && !vm.empty.saidAlready &&
                    emptyKind != HomeEmptyKind.HOME_EMPTY_KIND_UNSPECIFIED &&
                    emptyKind != HomeEmptyKind.HOME_EMPTY_KIND_NONE
                ) {
                    item(key = "empty-inline") {
                        EmptyHomeView(
                            heading = uiText(vm.headline.title),
                            empty = vm.empty,
                            onPair = nav.pair,
                            onRetry = { remote.coreHost.retryHomeLoad() },
                            modifier = Modifier.padding(top = 48.dp),
                        )
                    }
                }

                itemsIndexed(tileRows, key = { _, pair -> "tilerow:" + pair.joinToString(",") { it.sessionId } }) { rowIdx, pair ->
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .padding(
                                start = 16.dp,
                                end = 16.dp,
                                top = if (rowIdx == 0) 0.dp else 10.dp,
                            )
                            .height(IntrinsicSize.Max),
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        for (tile in pair) {
                            var tileBounds by remember(tile.sessionId) { mutableStateOf(Rect.Zero) }
                            HomeTileCard(
                                tile = tile,
                                modifier = Modifier
                                    .weight(1f)
                                    .fillMaxHeight()
                                    .onGloballyPositioned { tileBounds = Rect(it.positionInWindow(), it.size.toSize()) },
                                onClick = {
                                    nav.session(tile.sessionId)
                                },
                                onLongClick = if (tile.menuItemsCount > 0) ({
                                    pressedTile = PressedHomeTile(
                                        sessionId = tile.sessionId,
                                        boundsInWindow = tileBounds,
                                    )
                                }) else null,
                            )
                        }
                        if (cols == 2 && pair.size == 1) {
                            Spacer(Modifier.weight(1f))
                        }
                    }
                }

                for (group in vm.endedGroupsList) {
                    item(key = "label:${group.groupKey}") {
                        GroupTitle(uiText(group.label), date = true)
                    }
                    itemsIndexed(group.itemsList, key = { _, r -> "end:${r.sessionId}" }) { idx, row ->
                        EndedRow(row, last = idx == group.itemsList.lastIndex) {
                            nav.session(row.sessionId)
                        }
                    }
                }

                homeEndedTailItem(vm, onRetry = { remote.coreHost.retryHomeLoad() }, onLoadMore = { remote.coreHost.loadMoreHomeEnded() })
            }

            if (showCenteredEmpty) {
                val emptyScroll = rememberScrollState()
                BoxWithConstraints(Modifier.fillMaxSize()) {
                    val minViewportHeight = maxHeight
                    Box(
                        Modifier
                            .fillMaxWidth()
                            .testTag("home-empty-scroll")
                            .verticalScroll(emptyScroll)
                            .heightIn(min = minViewportHeight)
                            .padding(top = 120.dp, bottom = 100.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        EmptyHomeView(
                            heading = uiText(vm.headline.title),
                            empty = vm.empty,
                            onPair = nav.pair,
                            onRetry = { remote.coreHost.retryHomeLoad() },
                        )
                    }
                }
            }
        }
    }

    pressedTile?.let { active ->
        val sid = active.sessionId
        val liveTile = vm.tilesList.firstOrNull { it.sessionId == sid }
        val liveAtt = vm.attentionList.firstOrNull { it.sessionId == sid }
        val liveRun = vm.runningList.firstOrNull { it.sessionId == sid }
        val liveItems = when {
            liveTile != null -> liveTile.menuItemsList
            liveAtt != null -> liveAtt.menuItemsList
            liveRun != null -> liveRun.menuItemsList
            else -> emptyList()
        }
        val liveTitleProto = when {
            liveTile != null -> liveTile.title
            liveAtt != null -> liveAtt.title
            liveRun != null -> liveRun.title
            else -> null
        }
        LaunchedEffect(liveItems.isEmpty()) {
            if (liveItems.isEmpty()) pressedTile = null
        }
        if (liveItems.isNotEmpty()) {
            val activeTitle = if (liveTitleProto != null) uiText(liveTitleProto) else ""
            HomeTileContextMenuOverlay(
                boundsInWindow = active.boundsInWindow,
                liftedTile = liveTile,
                coreItems = liveItems,
                onDismiss = { pressedTile = null },
                onMenuAction = { item ->
                    if (!item.keepMenuOpen) pressedTile = null
                    when (item.kind) {
                        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_GO_TERMINAL ->
                            nav.sessionTerminal(sid)
                        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_RENAME ->
                            renamingSession = sid to activeTitle
                        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_FORK ->
                            remote.sessionSimpleCommand(sid, SessionSimpleCommandKind.SESSION_SIMPLE_COMMAND_KIND_FORK)
                        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_ABANDON_FORK -> {
                            if (item.slotKey.isNotEmpty()) remote.abandonSessionCommand(sid, item.slotKey)
                        }
                        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_INTERRUPT ->
                            remote.sessionSimpleCommand(sid, SessionSimpleCommandKind.SESSION_SIMPLE_COMMAND_KIND_INTERRUPT)
                        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_END_SESSION ->
                            stoppingSession = sid
                        else -> Unit
                    }
                },
            )
        }
    }

    renamingSession?.let { (sid, title) ->
        LaunchedEffect(remote, sid) { remote.openSession(sid) }
        val sessionVm = rememberCoreSessionView(remote, sid)
        RenameDialog(sid, sessionVm, title, onClose = { renamingSession = null })
    }

    stoppingSession?.let { sid ->
        LaunchedEffect(remote, sid) { remote.openSession(sid) }
        val copy = uiText()
        val sessionVm = rememberCoreSessionView(remote, sid)
        Alert(
            title = copy(UiMessages.sessionEndTitle()),
            text = uiText(sessionVm.actions.endConfirmNote),
            confirm = copy(UiMessages.sessionEnd()),
            danger = true,
            onDismiss = { stoppingSession = null },
        ) {
            stoppingSession = null
            remote.sessionSimpleCommand(sid, SessionSimpleCommandKind.SESSION_SIMPLE_COMMAND_KIND_STOP)
        }
    }

    if (updating) UpdateSheet { updating = false }
    if (details) {
        val connView by remote.coreHost.connectionView.collectAsState()
        ServerDetails(connView) { details = false }
    }
    if (pick) PickProjectSheet(vm.sidebarProjects, onClose = { pick = false }) {
        pick = false
        nav.projectNew(it)
    }
    if (scopeSheetOpen) ScopeSheet(vm, onPick = { remote.coreHost.setHomeScope(it) }) { scopeSheetOpen = false }
}

private fun LazyListScope.homeEndedTailItem(
    vm: HomeViewModel,
    onRetry: () -> Unit,
    onLoadMore: () -> Unit,
) {
    if (vm.hasEndedTail() && (vm.endedTail.summaryText.isCoreTextNotEmpty() || vm.endedTail.text.isCoreTextNotEmpty())) {
        item(key = "tail") {
            val tail = vm.endedTail
            if (tail.autoLoadToken.isNotEmpty()) {
                LaunchedEffect(tail.autoLoadToken) {
                    onLoadMore()
                }
            }
            Column(Modifier.testTag("timeline-tail")) {
                if (tail.summaryText.isCoreTextNotEmpty()) {
                    ListMore(uiText(tail.summaryText), null)
                }
                if (tail.text.isCoreTextNotEmpty()) {
                    ListMore(
                        uiText(tail.text),
                        when {
                            tail.retry -> onRetry
                            tail.canLoadMore -> onLoadMore
                            else -> null
                        },
                    )
                }
            }
        }
    }
}

@Composable
private fun DelayedHomeSkeleton() {
    var showLoading by remember { mutableStateOf(false) }
    LaunchedEffect(Unit) {
        delay(300)
        showLoading = true
    }
    if (showLoading) Skeleton()
}
