package io.github.lewin671.remoteagent.ui

import android.content.Context
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.systemBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.unit.toSize
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import io.github.lewin671.remoteagent.core.HomeScopeStore
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.BannerAction
import io.github.lewin671.remoteagent.core.proto.BannerView
import io.github.lewin671.remoteagent.core.proto.ConnBannerKind
import io.github.lewin671.remoteagent.core.proto.ConnectionViewModel
import io.github.lewin671.remoteagent.core.proto.DirPickerView
import io.github.lewin671.remoteagent.core.proto.HeadlineKind
import io.github.lewin671.remoteagent.core.proto.HomeEmptyKind
import io.github.lewin671.remoteagent.core.proto.HomeEmptyView
import io.github.lewin671.remoteagent.core.proto.HomeTileState
import io.github.lewin671.remoteagent.core.proto.HomeTileView
import io.github.lewin671.remoteagent.core.proto.HomeViewModel
import io.github.lewin671.remoteagent.core.proto.SessionMenuItemKind
import io.github.lewin671.remoteagent.core.proto.SessionMenuItemView
import io.github.lewin671.remoteagent.core.proto.SessionSimpleCommandKind
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import io.github.lewin671.remoteagent.core.proto.TabDotKind
import kotlin.math.roundToInt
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
    val connView by remote.coreHost.connectionView.collectAsState()
    val schedulesVm by remote.schedulesView.collectAsState()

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
    var renamingSessionId by remember { mutableStateOf<String?>(null) }
    var stoppingSession by remember { mutableStateOf<Pair<String, String>?>(null) }

    val startFirst = { if (vm.scopeKey.isNotEmpty()) nav.projectNew(vm.scopeKey) else pick = true }
    val scopeTitleText = uiText(vm.scopeTitle)
    val subtitleText = uiText(vm.subtitle)
    val waitingTitle = uiText(vm.waitingSectionTitle)
    val isOfflineSubtitle = vm.hasHeadline() && vm.headline.kind == HeadlineKind.HEADLINE_KIND_ERROR && !vm.subtitleIsConnecting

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
                SidebarBottomBar(
                    active = ShellTab.SESSIONS,
                    connView = connView,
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
                        EmptyHomeView(
                            empty = vm.empty,
                            scopedProject = vm.scopeKey.isNotEmpty(),
                            newTaskPrimary = vm.newTaskPrimary,
                            onPair = nav.pair,
                            onStartFirst = startFirst,
                            onRetry = { remote.coreHost.retryHomeLoad() },
                        )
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
                            remote.coreHost.selectHomeSession(row.sessionId)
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
                            remote.coreHost.selectHomeSession(row.sessionId)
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
                            remote.coreHost.selectHomeSession(row.sessionId)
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
                    isOffline = isOfflineSubtitle,
                    detailsAction = vm.subtitleDetailsAction,
                    onOpenScope = { scopeSheetOpen = true },
                    onDetails = { details = true },
                    onSettings = nav.settings,
                )
            },
            bottom = {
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
                } else if (!hasContentRows && !showCenteredEmpty &&
                    emptyKind != HomeEmptyKind.HOME_EMPTY_KIND_UNSPECIFIED &&
                    emptyKind != HomeEmptyKind.HOME_EMPTY_KIND_NONE
                ) {
                    item(key = "empty-inline") {
                        EmptyHomeView(
                            empty = vm.empty,
                            scopedProject = vm.scopeKey.isNotEmpty(),
                            newTaskPrimary = vm.newTaskPrimary,
                            onPair = nav.pair,
                            onStartFirst = startFirst,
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
                                    remote.coreHost.selectHomeSession(tile.sessionId)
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
                            remote.coreHost.selectHomeSession(row.sessionId)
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
                            empty = vm.empty,
                            scopedProject = vm.scopeKey.isNotEmpty(),
                            newTaskPrimary = vm.newTaskPrimary,
                            onPair = nav.pair,
                            onStartFirst = startFirst,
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
                            renamingSessionId = sid
                        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_FORK ->
                            remote.sessionSimpleCommand(sid, SessionSimpleCommandKind.SESSION_SIMPLE_COMMAND_KIND_FORK)
                        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_ABANDON_FORK -> {
                            if (item.slotKey.isNotEmpty()) remote.abandonSessionCommand(sid, item.slotKey)
                        }
                        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_INTERRUPT ->
                            remote.sessionSimpleCommand(sid, SessionSimpleCommandKind.SESSION_SIMPLE_COMMAND_KIND_INTERRUPT)
                        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_END_SESSION ->
                            stoppingSession = sid to activeTitle
                        else -> Unit
                    }
                },
            )
        }
    }

    renamingSessionId?.let { sid ->
        LaunchedEffect(remote, sid) { remote.openSession(sid) }
        val sessionVm by remember(remote, sid) { remote.watchSession(sid) }
            .collectAsState(initial = remember(sid) { remote.currentSessionView(sid) ?: SessionViewModel.getDefaultInstance() })
        RenameDialog(sid, sessionVm, onClose = { renamingSessionId = null })
    }

    stoppingSession?.let { (sid, fallbackTitle) ->
        LaunchedEffect(remote, sid) { remote.openSession(sid) }
        val copy = uiText()
        val sessionVm by remember(remote, sid) { remote.watchSession(sid) }
            .collectAsState(initial = remember(sid) { remote.currentSessionView(sid) ?: SessionViewModel.getDefaultInstance() })
        val note = if (sessionVm.actions.hasEndConfirmNote()) {
            uiText(sessionVm.actions.endConfirmNote)
        } else {
            fallbackTitle
        }
        Alert(
            title = copy(UiMessages.sessionEndTitle()),
            text = note,
            confirm = copy(UiMessages.sessionEnd()),
            danger = true,
            onDismiss = { stoppingSession = null },
        ) {
            stoppingSession = null
            remote.sessionSimpleCommand(sid, SessionSimpleCommandKind.SESSION_SIMPLE_COMMAND_KIND_STOP)
        }
    }

    if (updating) UpdateSheet { updating = false }
    if (details) ServerDetails(connView) { details = false }
    if (pick) PickProjectSheet(vm.sidebarProjects, onClose = { pick = false })
    if (scopeSheetOpen) ScopeSheet(vm, onPick = { remote.coreHost.setHomeScope(it) }) { scopeSheetOpen = false }
}

private fun androidx.compose.foundation.lazy.LazyListScope.homeEndedTailItem(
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

/**
 * Shared first-level phone header block for Home and Schedules:
 * - Scope / tab title (`33sp / 700`, line-height `42sp`, `48dp` row height) at the `24dp` prose left edge,
 *   paired with the top-right gear button (`16dp` visual right edge) so switching tabs never shifts either element.
 * - Single-sentence status subtitle (`16sp`, line-height `22sp`) right under it, with optional trailing action.
 */
@Composable
internal fun RowScope.FirstLevelTopBar(
    title: String,
    selectable: Boolean = false,
    subtitle: String = "",
    keepSubtitleSlot: Boolean = false,
    isConnecting: Boolean = false,
    isOffline: Boolean = false,
    detailsAction: Boolean = false,
    trailingActionLabel: String? = null,
    onOpenScope: () -> Unit = {},
    onDetails: () -> Unit = {},
    onTrailingAction: (() -> Unit)? = null,
    onSettings: () -> Unit,
) {
    val p = pal
    val changeScopeLabel = uiText(UiMessages.homeAndroidChangeScope())
    val hasTrailingAction = !trailingActionLabel.isNullOrEmpty() && onTrailingAction != null
    val showSubtitle = keepSubtitleSlot || subtitle.isNotEmpty() || isConnecting || isOffline || detailsAction || hasTrailingAction
    androidx.compose.ui.layout.Layout(
        modifier = Modifier.weight(1f),
        content = {
            Row(
                Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Row(
                    Modifier
                        .weight(1f)
                        .padding(start = 8.dp, top = 2.dp)
                        .heightIn(min = 48.dp)
                        .then(
                            if (selectable) {
                                Modifier.scaleClickable(
                                    shape = Radii.R12,
                                    minTouchSize = 48.dp,
                                    onClickLabel = changeScopeLabel,
                                    onClick = onOpenScope,
                                )
                            } else {
                                Modifier
                            },
                        )
                        .semantics { heading() }
                        .testTag("scope-title"),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                ) {
                    Text(
                        title,
                        style = T.title,
                        color = p.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    if (selectable) {
                        Ic(Lucide.ChevronDown, 22.dp, p.ink)
                    }
                }
                GlassButton(
                    icon = Lucide.Settings,
                    label = uiText(UiMessages.commonSettings()),
                    onClick = onSettings,
                    modifier = Modifier.padding(top = 2.dp).offset(x = 2.dp),
                )
            }
            if (showSubtitle) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .padding(start = 8.dp, end = 8.dp)
                        .heightIn(min = 48.dp)
                        .testTag("headline"),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Row(
                        Modifier.weight(1f),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        if (isConnecting) {
                            Spinner(p.ink2, size = 14.dp)
                        } else if (isOffline) {
                            Ic(Lucide.CloudOff, 15.dp, p.ink2)
                        }
                        if (subtitle.isNotEmpty() || keepSubtitleSlot) {
                            Text(
                                subtitle,
                                minLines = 1,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                style = T.s16,
                                color = p.ink.copy(alpha = 0.90f),
                                modifier = Modifier
                                    .weight(1f, fill = false)
                                    .then(if (subtitle.isEmpty()) Modifier.clearAndSetSemantics {} else Modifier),
                            )
                        }
                        if (detailsAction) {
                            Box(
                                Modifier
                                    .heightIn(min = 48.dp)
                                    .widthIn(min = 48.dp)
                                    .clip(Radii.R8)
                                    .clickable(role = Role.Button, onClick = onDetails)
                                    .padding(horizontal = 4.dp),
                                contentAlignment = Alignment.Center,
                            ) {
                                Text(
                                    uiText(UiMessages.commonDetails()),
                                    style = T.s16,
                                    color = p.link,
                                    maxLines = 1,
                                )
                            }
                        }
                    }
                    if (hasTrailingAction) {
                        Box(
                            Modifier
                                .heightIn(min = 48.dp)
                                .clip(Radii.R8)
                                .clickable(role = Role.Button, onClick = onTrailingAction!!)
                                .padding(horizontal = 4.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                trailingActionLabel!!,
                                style = ts(15.sp, FontWeight.Medium, 1.3f),
                                color = p.link,
                                maxLines = 1,
                            )
                        }
                    }
                }
            }
        },
    ) { measurables, constraints ->
        val loose = constraints.copy(minHeight = 0)
        val head = measurables[0].measure(loose)
        if (measurables.size < 2) {
            layout(head.width, head.height) { head.placeRelative(0, 0) }
        } else {
            val sub = measurables[1].measure(loose)
            val visualSubPx = (24.dp.toPx() * fontScale).roundToInt()
            val subCenterY = head.height + 1.dp.roundToPx() + visualSubPx / 2
            val subTop = subCenterY - sub.height / 2
            val totalH = maxOf(head.height + 1.dp.roundToPx() + visualSubPx, subTop + sub.height)
            layout(maxOf(head.width, sub.width), totalH) {
                head.placeRelative(0, 0)
                sub.placeRelative(0, subTop)
            }
        }
    }
}

/**
 * Session tile on Phone Home:
 * - Radius `26dp`, min-height `106dp`, padding `13/14/14`, `0.96f` press scale.
 * - `RUNNING`: opaque white `tileOn`, `onInk` title, `onInk2` status, `goA -> goB` 30dp CLI circle, `liftShadow`.
 * - `WAITING`: translucent `tile` + 0.5dp rim, `waitA -> waitB` 30dp CLI circle, `ink` status & title.
 * - `IDLE` / `DISCONNECTED`: translucent `tile` + 0.5dp rim, `soft` 30dp CLI circle, `ink2` status & `ink` title.
 */
@Composable
internal fun HomeTileCard(
    tile: HomeTileView,
    modifier: Modifier = Modifier,
    lifted: Boolean = false,
    onClick: (() -> Unit)? = null,
    onLongClick: (() -> Unit)? = null,
) {
    val p = pal
    val state = tile.state
    val isRunning = state == HomeTileState.HOME_TILE_STATE_RUNNING
    val isWaiting = state == HomeTileState.HOME_TILE_STATE_WAITING
    val isDisconnected = state == HomeTileState.HOME_TILE_STATE_DISCONNECTED

    val titleText = uiText(tile.title)
    val statusText = uiText(tile.statusText)
    val a11yText = uiText(tile.a11YLabel)

    val bg = when {
        isRunning -> p.tileOn
        lifted -> p.dock
        else -> p.tile
    }
    val titleColor = if (isRunning) p.onInk else p.ink
    val statusColor = when {
        isRunning -> p.onInk2
        isWaiting -> p.ink
        else -> p.ink2
    }
    val badgeTone = when {
        isWaiting -> CliBadgeTone.WAITING
        isRunning -> CliBadgeTone.RUNNING_ON_WHITE
        else -> CliBadgeTone.IDLE
    }
    val largeFont = LocalDensity.current.fontScale >= 1.5f
    val statusStyle = ts(13.5.sp, lineHeight = 1.3f)

    val interactive = if (onClick != null) {
        Modifier.scaleCombinedClickable(
            shape = Radii.R26,
            minTouchSize = 106.dp,
            onLongClick = onLongClick,
            onClick = onClick,
        )
    } else {
        Modifier
    }

    Column(
        modifier
            .heightIn(min = 106.dp)
            .then(interactive)
            .then(
                when {
                    isRunning -> Modifier.liftShadow(p, Radii.R26)
                    lifted -> Modifier.floating(p, Radii.R26)
                    else -> Modifier
                },
            )
            .clip(Radii.R26)
            .background(bg)
            .then(if (isRunning) Modifier else Modifier.rim(p.dark, Radii.R26))
            .semantics(mergeDescendants = true) { contentDescription = a11yText }
            .padding(start = 14.dp, end = 14.dp, top = 13.dp, bottom = 14.dp),
        verticalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            CliCircleBadge(
                cli = tile.cli,
                tone = badgeTone,
                size = 30.dp,
                iconSize = 16.dp,
                muted = isDisconnected,
            )
            Text(
                statusText,
                style = statusStyle,
                color = statusColor,
                maxLines = if (largeFont) 2 else 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
        }
        Spacer(Modifier.height(8.dp))
        Text(
            titleText,
            style = T.s16b.copy(lineBreak = LineBreak.Heading),
            color = titleColor,
            maxLines = if (largeFont) 3 else 2,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/**
 * Long-press context menu on a Home session tile or sidebar session row:
 * renders the fixed-order actions directly from Core's `menuItems`, greying and disabling any
 * item where `!item.enabled || item.busy`.
 */
@Composable
private fun HomeTileContextMenuOverlay(
    boundsInWindow: Rect,
    liftedTile: HomeTileView?,
    coreItems: List<SessionMenuItemView>,
    onDismiss: () -> Unit,
    onMenuAction: (SessionMenuItemView) -> Unit,
) {
    LiftedTileContextMenuOverlay(
        boundsInWindow = boundsInWindow,
        rowCount = coreItems.size,
        onDismiss = onDismiss,
        liftedTileContent = liftedTile?.let { tile ->
            { mod -> HomeTileCard(tile = tile, lifted = true, modifier = mod) }
        },
    ) { menuShape, maxHeight, menuModifier ->
        TileContextMenuPopupCard(
            menuShape = menuShape,
            maxHeight = maxHeight,
            modifier = menuModifier,
            coreItems = coreItems,
            onMenuAction = onMenuAction,
        )
    }
}

/**
 * Shared lifted-tile context menu overlay used by both Home session tiles and Schedule tiles:
 * lifts the pressed tile in place (`1.02f` scale) over a same-hue scrim and anchors the `214dp`
 * `pop` menu `12dp` below it, clamped inside system bars + `16dp` margin.
 */
@Composable
internal fun LiftedTileContextMenuOverlay(
    boundsInWindow: Rect,
    rowCount: Int,
    onDismiss: () -> Unit,
    liftedTileContent: (@Composable (Modifier) -> Unit)?,
    menuContent: @Composable (menuShape: androidx.compose.ui.graphics.Shape, maxHeight: androidx.compose.ui.unit.Dp, modifier: Modifier) -> Unit,
) {
    val p = pal
    val density = LocalDensity.current
    val wide = wideWindow()
    val menuShape = if (wide) Radii.R14 else Radii.R26

    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(
            dismissOnBackPress = true,
            dismissOnClickOutside = true,
            usePlatformDefaultWidth = false,
            decorFitsSystemWindows = false,
        ),
    ) {
        ClearDialogBars(ownScrim = true)
        BoxWithConstraints(
            Modifier
                .fillMaxSize()
                .background(p.scrim)
                .testTag("tile-menu-scrim")
                .pointerInput(onDismiss) { detectTapGestures(onTap = { onDismiss() }) },
        ) {
            val winW = constraints.maxWidth.toFloat()
            val winH = constraints.maxHeight.toFloat()
            val sysInsets = WindowInsets.systemBars.union(WindowInsets.displayCutout).asPaddingValues()
            val marginPx = with(density) { 16.dp.toPx() }
            val topBoundPx = with(density) { (sysInsets.calculateTopPadding() + 16.dp).toPx() }
            val bottomBoundPx = (winH - with(density) { (sysInsets.calculateBottomPadding() + 16.dp).toPx() })
                .coerceAtLeast(topBoundPx + with(density) { 96.dp.toPx() })
            val fullMaxMenuHeightPx = (bottomBoundPx - topBoundPx).coerceAtLeast(with(density) { 96.dp.toPx() })
            val fullMaxMenuHeightDp = with(density) { fullMaxMenuHeightPx.toDp() }
            val menuWidthDp = 214.dp
            val menuWidthPx = with(density) { menuWidthDp.toPx() }
            val estMenuHeightPx = with(density) { ((rowCount.coerceAtLeast(1) * 50) + 20).dp.toPx() }
            val clampedEstHeightPx = minOf(estMenuHeightPx, fullMaxMenuHeightPx)
            val gapPx = with(density) { 12.dp.toPx() }

            val hasBounds = boundsInWindow.width > 1f && boundsInWindow.height > 1f
            if (hasBounds && !wide && liftedTileContent != null) {
                val b = boundsInWindow
                val neededBottom = b.bottom + gapPx + clampedEstHeightPx
                val shiftUp = (neededBottom - bottomBoundPx).coerceAtLeast(0f)
                val tileTop = (b.top - shiftUp).coerceAtLeast(topBoundPx)
                val candidateMenuTop = tileTop + b.height + gapPx
                val belowPx = bottomBoundPx - candidateMenuTop
                val minBelowPx = minOf(clampedEstHeightPx, with(density) { 168.dp.toPx() }, fullMaxMenuHeightPx)
                val menuTop: Float
                val menuMaxHeightDp: androidx.compose.ui.unit.Dp
                if (belowPx >= minBelowPx) {
                    menuTop = candidateMenuTop
                    menuMaxHeightDp = with(density) { belowPx.toDp() }
                } else {
                    menuTop = (bottomBoundPx - clampedEstHeightPx).coerceAtLeast(topBoundPx)
                    menuMaxHeightDp = fullMaxMenuHeightDp
                }
                val menuLeft = b.left.coerceIn(marginPx, (winW - menuWidthPx - marginPx).coerceAtLeast(marginPx))

                liftedTileContent(
                    Modifier
                        .offset { IntOffset(b.left.roundToInt(), tileTop.roundToInt()) }
                        .size(
                            width = with(density) { b.width.toDp() },
                            height = with(density) { b.height.toDp() },
                        )
                        .graphicsLayer {
                            scaleX = 1.02f
                            scaleY = 1.02f
                        }
                        .clearAndSetSemantics { testTag = "lifted-tile-card" },
                )
                menuContent(
                    menuShape,
                    menuMaxHeightDp,
                    Modifier
                        .offset { IntOffset(menuLeft.roundToInt(), menuTop.roundToInt()) }
                        .width(menuWidthDp),
                )
            } else {
                menuContent(
                    menuShape,
                    fullMaxMenuHeightDp,
                    Modifier
                        .align(Alignment.Center)
                        .width(menuWidthDp),
                )
            }
        }
    }
}

@Composable
private fun TileContextMenuPopupCard(
    menuShape: androidx.compose.ui.graphics.Shape,
    maxHeight: androidx.compose.ui.unit.Dp,
    modifier: Modifier,
    coreItems: List<SessionMenuItemView>,
    onMenuAction: (SessionMenuItemView) -> Unit,
) {
    val p = pal
    val regularItems = coreItems.filter { it.kind != SessionMenuItemKind.SESSION_MENU_ITEM_KIND_END_SESSION }
    val endItems = coreItems.filter { it.kind == SessionMenuItemKind.SESSION_MENU_ITEM_KIND_END_SESSION }
    Column(
        modifier
            .heightIn(max = maxHeight)
            .testTag("home-tile-context-menu")
            .floating(p, menuShape)
            .clip(menuShape)
            .background(p.pop)
            .rim(p.dark, menuShape)
            .pointerInput(Unit) { detectTapGestures(onTap = {}) }
            .verticalScroll(rememberScrollState())
            .padding(6.dp),
    ) {
        for (item in regularItems) {
            val icon = when (item.kind) {
                SessionMenuItemKind.SESSION_MENU_ITEM_KIND_GO_TERMINAL -> Lucide.Terminal
                SessionMenuItemKind.SESSION_MENU_ITEM_KIND_RENAME -> Lucide.Pencil
                SessionMenuItemKind.SESSION_MENU_ITEM_KIND_FORK,
                SessionMenuItemKind.SESSION_MENU_ITEM_KIND_ABANDON_FORK -> Lucide.GitFork
                SessionMenuItemKind.SESSION_MENU_ITEM_KIND_INTERRUPT -> Lucide.Box
                else -> Lucide.Ellipsis
            }
            TileContextMenuItem(
                title = uiText(item.label),
                icon = icon,
                danger = item.danger,
                enabled = item.enabled && !item.busy,
                busy = item.busy,
                note = uiText(item.noteText),
                noteError = item.noteError,
                onClick = { onMenuAction(item) },
            )
        }
        if (regularItems.isNotEmpty() && endItems.isNotEmpty()) {
            TileContextMenuDivider()
        }
        for (item in endItems) {
            TileContextMenuItem(
                title = uiText(item.label),
                icon = Lucide.Trash2,
                danger = true,
                enabled = item.enabled && !item.busy,
                busy = item.busy,
                note = uiText(item.noteText),
                noteError = item.noteError,
                onClick = { onMenuAction(item) },
            )
        }
    }
}

/** The hairline between two groups of a tile's or a file's menu. */
@Composable
internal fun TileContextMenuDivider() {
    Box(Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 4.dp).height(0.5.dp).background(pal.hair))
}

@Composable
internal fun TileContextMenuItem(
    title: String,
    icon: ImageVector,
    danger: Boolean,
    enabled: Boolean,
    busy: Boolean = false,
    note: String = "",
    noteError: Boolean = false,
    onClick: () -> Unit,
) {
    val p = pal
    val color = if (danger) p.red else p.ink
    Column(
        Modifier
            .fillMaxWidth()
            .disabledAlpha(enabled || busy, .4f)
            .clip(Radii.R18)
            .rowClickable(enabled = enabled, minHeight = 48.dp, onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 10.dp),
    ) {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(title, style = T.s16, color = color, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
            Spacer(Modifier.width(12.dp))
            if (busy) {
                Spinner(color, size = 18.dp)
            } else {
                Ic(icon, 18.dp, color)
            }
        }
        if (note.isNotEmpty()) {
            Text(note, style = T.s12, color = if (noteError) p.red else p.ink2, modifier = Modifier.padding(top = 2.dp))
        }
    }
}

/** Core-driven banners shared by Home and ManageProjects (`card` radius 22, 8dp apart when stacked, orange icon circle only on attention). */
@Composable
internal fun CoreBanners(
    banners: List<BannerView>,
    modifier: Modifier = Modifier,
    onAction: (BannerAction) -> Unit = {},
) {
    val visible = banners.filter { uiText(it.text).isNotEmpty() }
    if (visible.isEmpty()) return
    Column(modifier, verticalArrangement = Arrangement.spacedBy(8.dp)) {
        visible.forEach { b ->
            val msg = uiText(b.text)
            val tone = when {
                b.errorTone -> NoticeTone.ERROR
                b.warnTone -> NoticeTone.WARN
                else -> NoticeTone.PLAIN
            }
            val act = uiText(b.actionLabel).ifEmpty { null }
            val clickable = act != null && b.action != BannerAction.BANNER_ACTION_UNSPECIFIED
            Notice(
                msg,
                Modifier,
                tone,
                action = if (clickable) act else null,
                onAction = if (clickable) ({ onAction(b.action) }) else null,
                icon = when {
                    b.syncing -> Lucide.LoaderCircle
                    b.clockIcon -> Lucide.Clock
                    else -> null
                },
                actionEnabled = !b.actionDisabled,
            )
        }
    }
}

/**
 * Centered Home empty state:
 * - `24sp / 600` title (`还没有会话` / `这个项目还没有会话`) + `16.5sp` balanced body in `ink2`.
 * - When [newTaskPrimary] is true, the bottom-right `新任务` capsule is already promoted to the
 *   sole primary button on screen, so no duplicate middle button is drawn.
 */
@Composable
internal fun EmptyHomeView(
    empty: HomeEmptyView,
    onPair: () -> Unit,
    onStartFirst: () -> Unit = {},
    onRetry: () -> Unit,
    modifier: Modifier = Modifier,
    scopedProject: Boolean = false,
    newTaskPrimary: Boolean = false,
) {
    val p = pal
    val msg = uiText(empty.message)
    val headingText = when (empty.kind) {
        HomeEmptyKind.HOME_EMPTY_KIND_SCOPED_PROJECT -> uiText(UiMessages.homeProjectNoSessions())
        HomeEmptyKind.HOME_EMPTY_KIND_READY_TO_START -> uiText(UiMessages.homeNoSessions())
        else -> if (scopedProject) uiText(UiMessages.homeProjectNoSessions()) else ""
    }
    val sidebar = LocalSidebar.current
    Column(
        modifier
            .fillMaxWidth()
            .padding(horizontal = if (sidebar) 18.dp else 44.dp, vertical = 16.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        if (headingText.isNotEmpty()) {
            Text(
                headingText,
                style = (if (sidebar) T.s17b else T.h24).copy(lineBreak = LineBreak.Heading),
                color = p.ink,
                textAlign = TextAlign.Center,
            )
        }
        if (msg.isNotEmpty()) {
            Text(
                msg,
                style = ts(if (sidebar) 14.sp else 16.5.sp, lineHeight = 1.55f).copy(lineBreak = LineBreak.Heading),
                color = p.ink2,
                textAlign = TextAlign.Center,
                modifier = Modifier.padding(top = if (headingText.isNotEmpty()) 8.dp else 0.dp),
            )
        }
        if (empty.canAddDevice) {
            PillButton(
                uiText(UiMessages.homeAddDevice()),
                onPair,
                Modifier.padding(top = 20.dp),
                ButtonKind.INK,
                icon = Lucide.Plus,
            )
        }
        if (empty.canStartFirst && !newTaskPrimary && !sidebar) {
            PillButton(
                uiText(UiMessages.homeStartFirst()),
                onStartFirst,
                Modifier.padding(top = 20.dp),
                ButtonKind.INK,
                icon = Lucide.Plus,
            )
        }
        if (empty.canRetry) {
            PillButton(
                uiText(UiMessages.commonRetry()),
                onRetry,
                Modifier.padding(top = 20.dp),
                ButtonKind.INK,
            )
        }
    }
}

@Composable
private fun SidebarScopeHeading(
    title: String,
    selectable: Boolean,
    modifier: Modifier = Modifier,
    onOpen: () -> Unit,
) {
    val p = pal
    val changeScopeLabel = uiText(UiMessages.homeAndroidChangeScope())
    Row(
        modifier
            .then(
                if (selectable) {
                    Modifier.scaleClickable(
                        shape = Radii.R10,
                        minTouchSize = 48.dp,
                        onClickLabel = changeScopeLabel,
                        onClick = onOpen,
                    )
                } else {
                    Modifier.heightIn(min = 48.dp)
                },
            )
            .testTag("scope-title"),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Text(
            title,
            style = ts(19.sp, FontWeight.Bold, 1.25f),
            color = p.ink,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false),
        )
        if (selectable) {
            Ic(Lucide.ChevronDown, 17.dp, p.ink)
        }
    }
}

@Composable
internal fun SidebarNewTaskButton(text: String, icon: ImageVector, enabled: Boolean, onClick: () -> Unit) {
    val p = pal
    val words = LocalDensity.current.fontScale < 1.5f
    Box(
        Modifier
            .disabledAlpha(enabled, .4f)
            .scaleClickable(enabled = enabled, shape = Radii.Pill, minTouchSize = 48.dp, onClick = onClick)
            .then(if (words) Modifier else Modifier.semantics { contentDescription = text }),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            Modifier
                .heightIn(min = 32.dp)
                .clip(Radii.Pill)
                .background(p.soft)
                .padding(start = 10.dp, end = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Ic(icon, 16.dp, p.ink)
            if (words) Text(text, style = T.s13b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }
}

/**
 * The wide sidebar's fixed bottom bar:
 * - While disconnected: single-line `soft` status strip (`连不上服务器 · 正在重试` + `详情`).
 * - Bottom row: `会话` / `定时` `34dp` segmented control (`7dp` unselected dot) + `34dp` compact gear button.
 */
@Composable
internal fun SidebarBottomBar(
    active: ShellTab,
    connView: ConnectionViewModel,
    home: HomeViewModel,
    schedules: io.github.lewin671.remoteagent.core.proto.SchedulesViewModel,
    line: Boolean = false,
    onSelect: (ShellTab) -> Unit,
    onSettings: () -> Unit,
    onDetails: (() -> Unit)? = null,
) {
    val p = pal
    val copy = uiText()
    val baseDensity = LocalDensity.current
    val cappedDensity = remember(baseDensity) {
        androidx.compose.ui.unit.Density(baseDensity.density, baseDensity.fontScale.coerceAtMost(1.3f))
    }

    CompositionLocalProvider(LocalDensity provides cappedDensity) {
    Column(
        Modifier
            .fillMaxWidth()
            .then(if (line) Modifier.topLine(p.hair) else Modifier)
            .padding(horizontal = 8.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        if (connView.hasBanner() && connView.banner.visible) {
            val b = connView.banner
            val icon = when (b.kind) {
                ConnBannerKind.CONN_BANNER_KIND_NO_NETWORK -> Lucide.WifiOff
                ConnBannerKind.CONN_BANNER_KIND_CLOCK_SKEW -> Lucide.Clock
                ConnBannerKind.CONN_BANNER_KIND_WAITING -> Lucide.LoaderCircle
                else -> Lucide.CloudOff
            }
            Box(
                Modifier
                    .fillMaxWidth()
                    .then(
                        if (b.showDetails && onDetails != null) {
                            Modifier.rowClickable(minHeight = 48.dp, onClick = onDetails)
                        } else {
                            Modifier
                        },
                    ),
                contentAlignment = Alignment.Center,
            ) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .clip(Radii.R10)
                        .background(p.soft)
                        .padding(horizontal = 10.dp, vertical = 7.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(7.dp),
                ) {
                    Mark(icon, if (b.errorTone) p.red else p.ink2, 14.dp)
                    Text(
                        uiText(b.text),
                        style = ts(12.5.sp, lineHeight = 1.35f),
                        color = if (b.errorTone) p.red else p.ink2,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f),
                    )
                    if (b.showDetails && onDetails != null) {
                        Text(copy(UiMessages.commonDetails()), style = T.s12b, color = p.link, maxLines = 1)
                    }
                }
            }
        }
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Row(
                Modifier
                    .weight(1f)
                    .height(34.dp)
                    .clip(Radii.Pill)
                    .background(p.soft)
                    .padding(3.dp)
                    .selectableGroup(),
            ) {
                for (tab in ShellTab.entries) {
                    val on = tab == active
                    val count = if (tab == ShellTab.SESSIONS) home.waitingTotal else schedules.attentionCount1
                    val dotKind = if (tab == ShellTab.SESSIONS) home.sessionsTabDot else home.schedulesTabDot
                    val tabLabel = uiText(tab.copy)
                    val spoken = when {
                        count > 0 && tab == ShellTab.SESSIONS -> uiText(UiMessages.homeAndroidSessionsPending(count))
                        count > 0 -> uiText(UiMessages.homeAndroidSchedulesPending(count))
                        tab == ShellTab.SCHEDULES && dotKind == TabDotKind.TAB_DOT_KIND_LINK -> uiText(UiMessages.homeAndroidSchedulesNew())
                        else -> tabLabel
                    }
                    SidebarTab(tabLabel, on, dotKind, spoken) { if (!on) onSelect(tab) }
                }
            }
            SidebarIconButton(Lucide.Settings, copy(UiMessages.commonSettings()), onSettings)
        }
    }
    }
}

@Composable
internal fun RowScope.SidebarTab(
    tabLabel: String,
    on: Boolean,
    dotKind: TabDotKind,
    spoken: String,
    onClick: () -> Unit,
) {
    val p = pal
    val dotColor: Color? = when {
        on -> null
        dotKind == TabDotKind.TAB_DOT_KIND_WAIT -> p.waitB
        dotKind == TabDotKind.TAB_DOT_KIND_LINK -> p.link
        else -> null
    }
    Row(
        Modifier
            .weight(1f)
            .fillMaxHeight()
            .clip(Radii.Pill)
            .then(if (on) Modifier.background(p.segOn) else Modifier)
            .selectable(selected = on, role = Role.Tab, onClick = onClick)
            .semantics(mergeDescendants = true) { contentDescription = spoken }
            .padding(horizontal = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp, Alignment.CenterHorizontally),
    ) {
        Text(
            tabLabel,
            style = T.s13b,
            color = if (on) p.ink else p.ink2,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false),
        )
        if (dotColor != null) Box(Modifier.size(7.dp).clip(CircleShape).background(dotColor))
    }
}

private const val HOME_SCOPE_PICKER_KEY = "home-scope"

/**
 * Scope picker sheet:
 * `sheet` top radius 34dp, `group` radius 22dp, header `选择范围` + right `管理` action,
 * project path rendered in regular `13sp` `ink2` (never monospace).
 */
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
        SheetHead(
            title = uiText(UiMessages.homeChooseScope()),
            action = uiText(UiMessages.scheduleManage()),
            onAction = {
                onClose()
                nav.manageProjects()
            },
        )
        @Composable
        fun check(on: Boolean) {
            val currentScope = uiText(UiMessages.homeAndroidCurrentScope())
            Box(Modifier.size(44.dp).semantics { if (on) contentDescription = currentScope }, contentAlignment = Alignment.Center) {
                if (on) Ic(Lucide.Check, 18.dp, p.link)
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
                        Modifier
                            .fillMaxWidth()
                            .heightIn(min = 54.dp)
                            .rowClickable(minHeight = 54.dp) {
                                onPick("")
                                onClose()
                            }
                            .padding(vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        ProjectAvatar("", 34, all = true)
                        Column(Modifier.weight(1f)) {
                            Text(uiText(all.name), style = T.s16b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Text(uiText(all.subtitle), style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                        check(all.checked)
                    }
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
