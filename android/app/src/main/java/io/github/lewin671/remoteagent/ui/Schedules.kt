package io.github.lewin671.remoteagent.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.captionBar
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.LifecycleStartEffect
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import io.github.lewin671.remoteagent.core.proto.HomeViewModel
import io.github.lewin671.remoteagent.core.proto.ScheduleDisplayGroup
import io.github.lewin671.remoteagent.core.proto.ScheduleEndedRowView
import io.github.lewin671.remoteagent.core.proto.ScheduleEvent
import io.github.lewin671.remoteagent.core.proto.ScheduleMarkReadAction
import io.github.lewin671.remoteagent.core.proto.ScheduleMenuItemKind
import io.github.lewin671.remoteagent.core.proto.ScheduleOperateAction
import io.github.lewin671.remoteagent.core.proto.ScheduleOperationKind
import io.github.lewin671.remoteagent.core.proto.ScheduleStringAction
import io.github.lewin671.remoteagent.core.proto.ScheduleTaskBoolAction
import io.github.lewin671.remoteagent.core.proto.ScheduleTaskItemView
import io.github.lewin671.remoteagent.core.proto.ScheduleTaskRef
import io.github.lewin671.remoteagent.core.proto.ScheduleTileSpan
import io.github.lewin671.remoteagent.core.proto.ScheduleTileView
import io.github.lewin671.remoteagent.core.proto.SchedulesViewModel

internal const val SCHEDULE_AGENT_CLI_LABEL = "CLI"

private fun schedItemKey(prefix: String, item: ScheduleTaskItemView): String =
    listOf(prefix, item.machineId, item.taskId).joinToString("/")

private fun schedTileKey(tile: ScheduleTileView): String =
    listOf(1, tile.machineId, tile.taskId).joinToString("/")

private fun schedEndedKey(prefix: Int, groupKey: String, row: ScheduleEndedRowView): String =
    listOf(prefix, groupKey, row.machineId, row.taskId).joinToString("/")

private sealed interface ScheduleGridSlot {
    data class Full(val tile: ScheduleTileView) : ScheduleGridSlot
    data class PairRow(val left: ScheduleTileView, val right: ScheduleTileView?) : ScheduleGridSlot
}

private fun groupScheduleTileSlots(tiles: List<ScheduleTileView>, singleColumn: Boolean): List<ScheduleGridSlot> {
    val out = ArrayList<ScheduleGridSlot>(tiles.size)
    var i = 0
    while (i < tiles.size) {
        val cur = tiles[i]
        val isHalf = !singleColumn && cur.span == ScheduleTileSpan.SCHEDULE_TILE_SPAN_HALF
        if (!isHalf) {
            out += ScheduleGridSlot.Full(cur)
            i++
        } else {
            val next = tiles.getOrNull(i + 1)?.takeIf { it.span == ScheduleTileSpan.SCHEDULE_TILE_SPAN_HALF }
            if (next != null) {
                out += ScheduleGridSlot.PairRow(cur, next)
                i += 2
            } else {
                out += ScheduleGridSlot.PairRow(cur, null)
                i++
            }
        }
    }
    return out
}

private data class PressedScheduleRef(
    val machineId: String,
    val taskId: String,
    val boundsInWindow: Rect = Rect.Zero,
    val isHalf: Boolean = false,
)

internal fun routeScheduleTask(
    remote: Remote,
    targetNav: Nav,
    item: ScheduleTaskItemView,
) {
    remote.coreHost.selectScheduleTask(item.machineId, item.taskId)
    val run = item.activeRun
    when {
        !run.canOpenSession -> targetNav.task(item.machineId, item.taskId)
        run.firstSeq > 0L -> targetNav.scheduledSession(run.sessionId, run.firstSeq)
        else -> targetNav.session(run.sessionId)
    }
}

/** 定时: renders Core's [SchedulesViewModel] directly. */
@Composable
fun SchedulesScreen(onScheduleRoute: (((String?) -> Unit)?) -> Unit = {}) {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val vm by remote.schedulesView.collectAsState()
    var serverDetailsOpen by remember { mutableStateOf(false) }
    LifecycleStartEffect(remote) {
        remote.coreHost.openScheduleList(true)
        onStopOrDispose { remote.coreHost.openScheduleList(false) }
    }
    val dispatchEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit = { block ->
        val ev = ScheduleEvent.newBuilder().apply(block).build()
        remote.coreHost.dispatch(CoreEvent.newBuilder().setSchedules(ev).build())
    }
    if (wideWindow()) {
        SchedulesWideLayout(
            vm = vm,
            homeVm = null,
            onEvent = dispatchEvent,
            onDetails = { serverDetailsOpen = true },
            onScheduleRoute = onScheduleRoute,
        )
    } else {
        DisposableEffect(onScheduleRoute) {
            onScheduleRoute(null)
            onDispose {}
        }
        SchedulesScreenContent(
            vm = vm,
            bottom = {
                val homeVm by remote.homeView.collectAsState()
                ShellBottom(
                    active = ShellTab.SCHEDULES,
                    action = uiText(UiMessages.homeNewSchedule()),
                    icon = Lucide.Plus,
                    enabled = vm.canCreate,
                    primaryAction = vm.newSchedulePrimary,
                    home = homeVm,
                    schedules = vm,
                ) {
                    nav.newTask()
                }
            },
            onSettings = nav.settings,
            onSubtitleDetails = { serverDetailsOpen = true },
            onEvent = dispatchEvent,
            onOpenTask = { item -> routeScheduleTask(remote, nav, item) },
        )
    }
    if (serverDetailsOpen) {
        val connView by remote.coreHost.connectionView.collectAsState()
        ServerDetails(connView) { serverDetailsOpen = false }
    }
}

@Composable
internal fun SchedulesWideLayout(
    vm: SchedulesViewModel,
    homeVm: HomeViewModel? = HomeViewModel.getDefaultInstance(),
    onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit = {},
    onDetails: () -> Unit = {},
    onScheduleRoute: (((String?) -> Unit)?) -> Unit = {},
) {
    val p = pal
    val copy = uiText()
    val nav = LocalNav.current
    val remote = LocalRemote.current
    val reduce = LocalReduceTransparency.current
    var mainRoute by rememberSaveable { mutableStateOf<String?>(null) }
    var pressedRef by remember { mutableStateOf<PressedScheduleRef?>(null) }
    var deletingRef by remember { mutableStateOf<PressedScheduleRef?>(null) }

    DisposableEffect(onScheduleRoute) {
        onScheduleRoute { next -> mainRoute = next }
        onDispose { onScheduleRoute(null) }
    }

    BackHandler(enabled = mainRoute != null) {
        mainRoute = null
    }

    // Selecting a task marks its results read; a wide window starts with none selected.
    val activeRoute = mainRoute
    val selectedKey = activeRoute?.takeIf { it.startsWith("t:") }?.removePrefix("t:")

    val hereNav = nav.copy(
        schedules = { mainRoute = null },
        task = { m, id -> mainRoute = "t:$m:$id" },
        newTask = { mainRoute = "new" },
        settings = { mainRoute = "settings" },
    )

    fun markRead(machineId: String, taskId: String) = onEvent {
        setScheduleMarkRead(
            ScheduleMarkReadAction.newBuilder().addTasks(
                ScheduleTaskRef.newBuilder().setMachineId(machineId).setTaskId(taskId),
            ),
        )
    }

    fun markUnread(machineId: String, taskId: String) = onEvent {
        setScheduleMarkUnread(
            ScheduleTaskBoolAction.newBuilder().setMachineId(machineId).setTaskId(taskId).setValue(true),
        )
    }

    fun operate(machineId: String, taskId: String, op: ScheduleOperationKind) = onEvent {
        setScheduleOperate(
            ScheduleOperateAction.newBuilder().setMachineId(machineId).setTaskId(taskId).setOperation(op),
        )
    }

    WallBox(
        WallKind.WIDE,
        Modifier.fillMaxSize(),
        forceOwnWall = true,
        contentInsets = WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal),
    ) {
        Row(Modifier.fillMaxSize()) {
            CompositionLocalProvider(
                LocalNav provides hereNav,
                LocalSidebar provides true,
                LocalOnWhite provides true,
            ) {
                Box(
                    Modifier
                        .windowInsetsPadding(
                            WindowInsets.statusBars
                                .union(WindowInsets.navigationBars)
                                .union(WindowInsets.captionBar)
                                .union(WindowInsets.displayCutout)
                                .only(WindowInsetsSides.Vertical),
                        )
                        .padding(start = SidebarInset, top = SidebarInset, bottom = SidebarInset)
                        .width(SidebarWidth)
                        .fillMaxHeight()
                        .testTag("wide-schedules-sidebar")
                        .floating(p, Radii.R16)
                        .clip(Radii.R16)
                        .background(if (reduce) p.pop else p.side)
                        .rim(p.dark, Radii.R16),
                ) {
                    val att = vm.attention14List
                    val run = vm.runningList
                    val fresh = vm.freshList
                    val upcoming = vm.upcomingList
                    val endedGroups = vm.endedGroupsList.mapNotNull { grp ->
                        val rows = grp.itemsList
                        if (rows.isEmpty()) null else grp to rows
                    }

                    ShellPage(
                        Modifier.fillMaxSize(),
                        docked = true,
                        topClear = 52.dp,
                        top = {
                            Text(
                                copy(UiMessages.homeSchedulesTab()),
                                style = ts(19.sp, FontWeight.Bold, 1.25f),
                                color = p.ink,
                                maxLines = 1,
                                modifier = Modifier.weight(1f).padding(start = 10.dp),
                            )
                            SidebarNewTaskButton(
                                text = copy(UiMessages.homeNewSchedule()),
                                icon = Lucide.Plus,
                                enabled = vm.canCreate,
                                onClick = { mainRoute = "new" },
                            )
                        },
                        bottom = {
                            val resolvedHome = homeVm ?: remote.homeView.collectAsState().value
                            SidebarBottomBar(
                                active = ShellTab.SCHEDULES,
                                home = resolvedHome,
                                schedules = vm,
                                line = false,
                                onSelect = { tab -> if (tab == ShellTab.SESSIONS) nav.home() },
                                onSettings = { mainRoute = "settings" },
                                onDetails = onDetails,
                            )
                        },
                    ) {
                        val listState = rememberLazyListState()
                        val hasSidebarNotices = vm.unsupportedNotice.isCoreTextNotEmpty() ||
                            vm.offlineNotice.isCoreTextNotEmpty() ||
                            vm.machineErrorsCount > 0
                        LazyColumn(
                            Modifier.fillMaxSize().scrollEdgeFades(listState),
                            state = listState,
                            contentPadding = PaddingValues(top = 56.dp, bottom = 14.dp),
                        ) {
                            if (hasSidebarNotices) {
                                item("sb-notices") {
                                    Column(
                                        Modifier.padding(start = 8.dp, end = 8.dp, top = 4.dp, bottom = 8.dp),
                                        verticalArrangement = Arrangement.spacedBy(6.dp),
                                    ) {
                                        if (vm.unsupportedNotice.isCoreTextNotEmpty()) Notice(uiText(vm.unsupportedNotice), tone = NoticeTone.WARN)
                                        if (vm.offlineNotice.isCoreTextNotEmpty()) Notice(uiText(vm.offlineNotice))
                                        vm.machineErrorsList.forEach { err ->
                                            Notice(
                                                uiText(err.error),
                                                tone = NoticeTone.ERROR,
                                                action = if (err.canRetry) copy(UiMessages.commonRetry()) else null,
                                                onAction = { onEvent { setScheduleRefresh(ScheduleStringAction.newBuilder().setValue(err.machineId)) } },
                                            )
                                        }
                                    }
                                }
                            }
                            @Composable
                            fun RenderSidebarRow(item: ScheduleTaskItemView) {
                                ScheduleSidebarRow(
                                    item = item,
                                    selected = selectedKey == "${item.machineId}:${item.taskId}",
                                    onClick = { routeScheduleTask(remote, hereNav, item) },
                                    onLongClick = if (item.actions.menuItemsCount > 0) ({
                                        pressedRef = PressedScheduleRef(item.machineId, item.taskId)
                                    }) else null,
                                    onToggleRead = when {
                                        item.actions.canMarkRead -> ({ markRead(item.machineId, item.taskId) })
                                        item.actions.canMarkUnread -> ({ markUnread(item.machineId, item.taskId) })
                                        else -> null
                                    },
                                    markAsRead = item.actions.canMarkRead,
                                )
                            }
                            if (att.isNotEmpty()) {
                                item("sb-att-hd") { GroupTitle(copy(UiMessages.scheduleNeedsYourAttention())) }
                                items(att, key = { schedItemKey("sb-att", it) }) { item ->
                                    RenderSidebarRow(item)
                                }
                            }
                            if (run.isNotEmpty()) {
                                item("sb-run-hd") { GroupTitle(copy(UiMessages.scheduleRunning())) }
                                items(run, key = { schedItemKey("sb-run", it) }) { item ->
                                    RenderSidebarRow(item)
                                }
                            }
                            if (fresh.isNotEmpty()) {
                                item("sb-fresh-hd") {
                                    Row(
                                        Modifier.fillMaxWidth().padding(start = 18.dp, end = 14.dp, top = 15.dp, bottom = 5.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Text(copy(UiMessages.scheduleNewResultsSchedules()), style = T.s12b, color = p.ink2, modifier = Modifier.weight(1f))
                                        if (vm.canMarkAllRead) {
                                            Text(
                                                copy(UiMessages.scheduleMarkAllAsRead()),
                                                style = T.s12b,
                                                color = p.link,
                                                modifier = Modifier
                                                    .clip(Radii.R8)
                                                    .clickable(role = Role.Button) {
                                                        onEvent { setScheduleMarkRead(ScheduleMarkReadAction.newBuilder().setAllFresh(true)) }
                                                    }
                                                    .padding(horizontal = 4.dp, vertical = 2.dp),
                                            )
                                        }
                                    }
                                }
                                items(fresh, key = { schedItemKey("sb-fresh", it) }) { item ->
                                    RenderSidebarRow(item)
                                }
                            }
                            if (upcoming.isNotEmpty()) {
                                item("sb-up-hd") { GroupTitle(copy(UiMessages.scheduleUpNext())) }
                                items(upcoming, key = { schedItemKey("sb-up", it) }) { item ->
                                    RenderSidebarRow(item)
                                }
                            }
                            endedGroups.forEachIndexed { grpIdx, (grp, rows) ->
                                val gk = grp.groupKey.ifEmpty { grpIdx.toString() }
                                item(key = listOf(10, gk).joinToString("/")) { GroupTitle(uiText(grp.label), date = true) }
                                items(rows, key = { schedEndedKey(11, gk, it) }) { row ->
                                    val isSel = selectedKey == "${row.machineId}:${row.taskId}"
                                    Row(
                                        Modifier
                                            .fillMaxWidth()
                                            .padding(horizontal = 8.dp)
                                            .heightIn(min = 34.dp)
                                            .clip(Radii.R10)
                                            .background(if (isSel) p.sel else Color.Transparent)
                                            .rowClickable(minHeight = 34.dp) {
                                                remote.coreHost.selectScheduleTask(row.machineId, row.taskId)
                                                mainRoute = "t:${row.machineId}:${row.taskId}"
                                            }
                                            .padding(horizontal = 10.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                                    ) {
                                        Text(
                                            row.title,
                                            style = T.s14,
                                            color = p.ink,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                            modifier = Modifier.weight(1f),
                                        )
                                        Text(
                                            uiText(row.timeText),
                                            style = T.s12.digits(),
                                            color = p.ink2,
                                            maxLines = 1,
                                        )
                                    }
                                }
                            }
                            item("sb-end-pad") { Spacer(Modifier.height(12.dp)) }
                        }
                    }
                }
            }

            Box(Modifier.weight(1f).fillMaxHeight()) {
                CompositionLocalProvider(LocalNav provides hereNav.copy(back = { mainRoute = null })) {
                    when {
                        activeRoute == "settings" -> SettingsScreen(embedded = true)
                        activeRoute == "new" -> NewScheduleScreen(embedded = true)
                        activeRoute != null && activeRoute.startsWith("t:") -> {
                            val rest = activeRoute.removePrefix("t:")
                            val sep = rest.indexOf(':')
                            val m = if (sep >= 0) rest.substring(0, sep) else ""
                            val tid = if (sep >= 0) rest.substring(sep + 1) else rest
                            key(m, tid) {
                                ScheduleDetailScreen(m, tid, embedded = true)
                            }
                        }
                        else -> WideTasksEmpty(vm, onNewSchedule = { mainRoute = "new" })
                    }
                }
            }
        }
    }

    pressedRef?.let { ref ->
        val allRows = vm.attention14List + vm.runningList + vm.freshList + vm.upcomingList
        val liveRow = allRows.firstOrNull { it.machineId == ref.machineId && it.taskId == ref.taskId }
        val liveMenuItems = liveRow?.actions?.menuItemsList
            ?: vm.tilesList.firstOrNull { it.machineId == ref.machineId && it.taskId == ref.taskId }?.actions?.menuItemsList
            ?: emptyList()
        LaunchedEffect(liveMenuItems.isEmpty()) {
            if (liveMenuItems.isEmpty()) pressedRef = null
        }
        if (liveMenuItems.isNotEmpty()) {
            ScheduleTileContextMenuDialog(
                menuItems = liveMenuItems,
                onDismiss = { pressedRef = null },
                onSelect = { kind ->
                    pressedRef = null
                    when (kind) {
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_RUN_NOW ->
                            operate(ref.machineId, ref.taskId, ScheduleOperationKind.SCHEDULE_OPERATION_KIND_RUN)
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_MARK_READ ->
                            markRead(ref.machineId, ref.taskId)
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_MARK_UNREAD ->
                            markUnread(ref.machineId, ref.taskId)
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_PAUSE ->
                            operate(ref.machineId, ref.taskId, ScheduleOperationKind.SCHEDULE_OPERATION_KIND_PAUSE)
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_RESUME ->
                            operate(ref.machineId, ref.taskId, ScheduleOperationKind.SCHEDULE_OPERATION_KIND_RECOVER)
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_DELETE ->
                            deletingRef = ref
                        else -> {}
                    }
                },
            )
        }
    }

    deletingRef?.let { target ->
        Alert(
            copy(UiMessages.scheduleAndroidDeleteThisTask()),
            copy(UiMessages.scheduleAndroidStopFutureSchedulingSentMessagesAndOpenedConversationsAreKept()),
            copy(UiMessages.scheduleDelete()),
            danger = true,
            onDismiss = { deletingRef = null },
        ) {
            deletingRef = null
            operate(target.machineId, target.taskId, ScheduleOperationKind.SCHEDULE_OPERATION_KIND_CANCEL)
        }
    }
}

@Composable
private fun ScheduleSidebarRow(
    item: ScheduleTaskItemView,
    selected: Boolean,
    onClick: () -> Unit,
    onLongClick: (() -> Unit)? = null,
    onToggleRead: (() -> Unit)? = null,
    markAsRead: Boolean = true,
) {
    val copy = uiText()
    val p = pal
    val isWaiting = item.group == ScheduleDisplayGroup.SCHEDULE_DISPLAY_GROUP_ATTENTION
    val isRunning = item.group == ScheduleDisplayGroup.SCHEDULE_DISPLAY_GROUP_RUNNING && !item.disconnected
    val badgeTone = when {
        isWaiting -> CliBadgeTone.WAITING
        isRunning -> CliBadgeTone.RUNNING
        else -> CliBadgeTone.IDLE
    }
    val lead = uiText(item.lead)
    val preview = uiText(item.preview)
    val second = listOf(lead, preview).filter { it.isNotEmpty() }.joinToString(" · ")
        .ifEmpty { uiText(item.metadata) }
    val customMarkLabel = if (markAsRead) copy(UiMessages.scheduleMarkAsRead()) else copy(UiMessages.scheduleMarkAsUnread())
    Row(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = 8.dp)
            .heightIn(min = 52.dp)
            .clip(Radii.R10)
            .background(if (selected) p.sel else Color.Transparent)
            .rowCombinedClickable(
                minHeight = 52.dp,
                role = Role.Button,
                onLongClick = onLongClick,
                onClick = onClick,
            )
            .semantics(mergeDescendants = true) {
                this.selected = selected
                if (onToggleRead != null) {
                    customActions = listOf(CustomAccessibilityAction(customMarkLabel) { onToggleRead(); true })
                }
            }
            .padding(horizontal = 10.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(11.dp),
    ) {
        CliCircleBadge(item.cli, badgeTone, size = 28.dp, iconSize = 15.dp, muted = item.paused || item.disconnected)
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                Text(
                    item.title,
                    style = T.s15b,
                    color = if (item.paused) p.ink2 else p.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (item.repeats) {
                    Ic(Lucide.Repeat, 12.dp, p.ink2)
                }
            }
            if (second.isNotEmpty()) {
                Text(
                    second,
                    style = T.s13,
                    color = if (selected) p.ink.copy(alpha = 0.90f) else p.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        val time = uiText(item.timeText)
        if (time.isNotEmpty()) {
            Text(
                time,
                style = T.s12.digits(),
                color = p.ink2,
                maxLines = 1,
                modifier = Modifier.align(Alignment.Top).padding(top = 3.dp),
            )
        }
    }
}

@Composable
private fun WideTasksEmpty(vm: SchedulesViewModel, onNewSchedule: () -> Unit) {
    val copy = uiText()
    val p = pal
    if (vm.showEmptyHint) {
        val body = uiText(vm.emptyHint)
        Box(Modifier.fillMaxSize().padding(horizontal = 32.dp), contentAlignment = Alignment.Center) {
            Column(Modifier.widthIn(max = 360.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                Text(
                    copy(UiMessages.scheduleNoScheduledTasksYet()),
                    style = ts(24.sp, FontWeight.SemiBold, 1.3f),
                    color = p.ink,
                    textAlign = TextAlign.Center,
                )
                if (body.isNotEmpty()) {
                    Text(
                        body,
                        style = T.s16.copy(lineHeight = 25.sp, lineBreak = LineBreak.Heading),
                        color = p.ink2,
                        textAlign = TextAlign.Center,
                        modifier = Modifier.padding(top = 8.dp),
                    )
                }
                PillButton(
                    copy(UiMessages.homeNewSchedule()),
                    onNewSchedule,
                    Modifier.padding(top = 20.dp),
                    kind = ButtonKind.INK,
                    small = true,
                    icon = Lucide.Plus,
                    enabled = vm.canCreate,
                )
            }
        }
        return
    }
    // While it is not known whether there are any tasks, there is none to choose.
    val none = vm.tilesCount == 0 && vm.endedGroupsCount == 0
    if (none && !vm.loading) return
    Box(Modifier.fillMaxSize().padding(horizontal = 32.dp), contentAlignment = Alignment.Center) {
        Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(14.dp)) {
            Text(
                copy(if (none) UiMessages.scheduleReadingTasks() else UiMessages.homeIosChooseTask()),
                style = T.s15,
                color = p.ink2,
                textAlign = TextAlign.Center,
            )
            PillButton(
                copy(UiMessages.homeNewSchedule()),
                onNewSchedule,
                kind = ButtonKind.SECONDARY,
                small = true,
                enabled = vm.canCreate,
            )
        }
    }
}

@Composable
private fun ScheduleEmptyCenter(vm: SchedulesViewModel, modifier: Modifier = Modifier) {
    val copy = uiText()
    val p = pal
    val body = uiText(vm.emptyHint)
    Box(modifier.fillMaxSize().padding(horizontal = 24.dp), contentAlignment = Alignment.Center) {
        Column(Modifier.widthIn(max = 320.dp), horizontalAlignment = Alignment.CenterHorizontally) {
            Text(
                copy(UiMessages.scheduleNoScheduledTasksYet()),
                style = ts(24.sp, FontWeight.SemiBold, 1.3f),
                color = p.ink,
                textAlign = TextAlign.Center,
            )
            if (body.isNotEmpty()) {
                Text(
                    body,
                    style = T.s16.copy(lineHeight = 25.sp, lineBreak = LineBreak.Heading),
                    color = p.ink2,
                    textAlign = TextAlign.Center,
                    modifier = Modifier.padding(top = 8.dp),
                )
            }
        }
    }
}

@Composable
internal fun SchedulesScreenContent(
    vm: SchedulesViewModel,
    bottom: @Composable () -> Unit = {},
    onSettings: () -> Unit = {},
    onSubtitleDetails: () -> Unit = {},
    onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit = {},
    onOpenTask: (ScheduleTaskItemView) -> Unit = {},
) {
    val copy = uiText()
    val p = pal
    val density = LocalDensity.current
    val singleColumn = density.fontScale >= 1.5f
    val subtitleText = uiText(vm.subtitle)
    val tiles = vm.tilesList
    val tileSlots = remember(tiles, singleColumn) { groupScheduleTileSlots(tiles, singleColumn) }
    val endedGroups = vm.endedGroupsList
    val isEmptyState = tiles.isEmpty() && endedGroups.isEmpty() && vm.showEmptyHint

    var pressedRef by remember { mutableStateOf<PressedScheduleRef?>(null) }
    var deletingRef by remember { mutableStateOf<PressedScheduleRef?>(null) }
    val tileBounds = remember { mutableStateMapOf<String, Rect>() }

    fun markRead(machineId: String, taskId: String) = onEvent {
        setScheduleMarkRead(
            ScheduleMarkReadAction.newBuilder().addTasks(
                ScheduleTaskRef.newBuilder().setMachineId(machineId).setTaskId(taskId),
            ),
        )
    }

    fun markUnread(machineId: String, taskId: String) = onEvent {
        setScheduleMarkUnread(
            ScheduleTaskBoolAction.newBuilder().setMachineId(machineId).setTaskId(taskId).setValue(true),
        )
    }

    fun operate(machineId: String, taskId: String, op: ScheduleOperationKind) = onEvent {
        setScheduleOperate(
            ScheduleOperateAction.newBuilder().setMachineId(machineId).setTaskId(taskId).setOperation(op),
        )
    }

    fun openTile(tile: ScheduleTileView) {
        onOpenTask(
            ScheduleTaskItemView.newBuilder()
                .setMachineId(tile.machineId)
                .setTaskId(tile.taskId)
                .setTitle(tile.title)
                .setActiveRun(tile.activeRun)
                .build(),
        )
    }

    val hasSubtitleLine = subtitleText.isNotEmpty() || vm.subtitleIsConnecting || vm.subtitleDetailsAction || vm.canMarkAllRead
    ShellPage(
        Modifier.fillMaxSize(),
        docked = false,
        wall = WallKind.HOME,
        topClear = 76.dp,
        topFade = 24.dp,
        topTouchOverhang = if (hasSubtitleLine) 12.dp else 0.dp,
        topAlignment = Alignment.Top,
        top = {
            FirstLevelTopBar(
                title = copy(UiMessages.homeSchedulesTab()),
                selectable = false,
                subtitle = subtitleText,
                keepSubtitleSlot = false,
                isConnecting = vm.subtitleIsConnecting,
                isOffline = vm.connection.cutOff,
                detailsAction = vm.subtitleDetailsAction,
                trailingActionLabel = if (vm.canMarkAllRead) copy(UiMessages.scheduleMarkAllAsRead()) else null,
                onDetails = onSubtitleDetails,
                onTrailingAction = if (vm.canMarkAllRead) ({
                    onEvent { setScheduleMarkRead(ScheduleMarkReadAction.newBuilder().setAllFresh(true)) }
                }) else null,
                onSettings = onSettings,
            )
        },
        bottom = bottom,
    ) {
        val listState = rememberLazyListState()
        val contentPadding = shellPadding(top = true, topSpace = 94.dp)
        Box(Modifier.fillMaxSize()) {
            LazyColumn(
                Modifier.fillMaxSize().readableColumn(),
                state = listState,
                contentPadding = contentPadding,
            ) {
                val hasNotices = vm.unsupportedNotice.isCoreTextNotEmpty() ||
                    vm.offlineNotice.isCoreTextNotEmpty() ||
                    vm.machineErrorsCount > 0
                if (hasNotices) {
                    item("notices") {
                        Column(
                            Modifier.padding(start = 16.dp, end = 16.dp, bottom = 12.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            if (vm.unsupportedNotice.isCoreTextNotEmpty()) Notice(uiText(vm.unsupportedNotice), tone = NoticeTone.WARN)
                            if (vm.offlineNotice.isCoreTextNotEmpty()) Notice(uiText(vm.offlineNotice))
                            vm.machineErrorsList.forEach { err ->
                                Notice(
                                    uiText(err.error),
                                    tone = NoticeTone.ERROR,
                                    action = if (err.canRetry) copy(UiMessages.commonRetry()) else null,
                                    onAction = { onEvent { setScheduleRefresh(ScheduleStringAction.newBuilder().setValue(err.machineId)) } },
                                )
                            }
                        }
                    }
                }

                items(
                    count = tileSlots.size,
                    key = { idx ->
                        when (val slot = tileSlots[idx]) {
                            is ScheduleGridSlot.Full -> schedTileKey(slot.tile)
                            is ScheduleGridSlot.PairRow -> schedTileKey(slot.left) + "+" + (slot.right?.let(::schedTileKey) ?: "solo")
                        }
                    },
                ) { idx ->
                    val bottomGap = if (idx == tileSlots.lastIndex) 0.dp else 10.dp
                    when (val slot = tileSlots[idx]) {
                        is ScheduleGridSlot.Full -> {
                            val canSwipeMarkRead = slot.tile.span != ScheduleTileSpan.SCHEDULE_TILE_SPAN_HALF &&
                                slot.tile.actions.canMarkRead
                            SwipeToMarkTile(
                                canMarkRead = canSwipeMarkRead,
                                onMarkRead = { markRead(slot.tile.machineId, slot.tile.taskId) },
                                modifier = Modifier.padding(bottom = bottomGap),
                            ) { swipeOpen, closeSwipe ->
                                val fullKey = schedTileKey(slot.tile)
                                ScheduleFullTile(
                                    tile = slot.tile,
                                    modifier = Modifier.padding(horizontal = 16.dp),
                                    onPositioned = { tileBounds[fullKey] = it },
                                    onClick = { if (swipeOpen) closeSwipe() else openTile(slot.tile) },
                                    onLongClick = if (slot.tile.actions.menuItemsCount > 0) ({
                                        pressedRef = PressedScheduleRef(
                                            machineId = slot.tile.machineId,
                                            taskId = slot.tile.taskId,
                                            boundsInWindow = tileBounds[fullKey] ?: Rect.Zero,
                                            isHalf = false,
                                        )
                                    }) else null,
                                    onToggleRead = when {
                                        slot.tile.actions.canMarkRead -> ({ markRead(slot.tile.machineId, slot.tile.taskId) })
                                        slot.tile.actions.canMarkUnread -> ({ markUnread(slot.tile.machineId, slot.tile.taskId) })
                                        else -> null
                                    },
                                    markAsRead = slot.tile.actions.canMarkRead,
                                )
                            }
                        }
                        is ScheduleGridSlot.PairRow -> {
                            Row(
                                Modifier
                                    .fillMaxWidth()
                                    .padding(start = 16.dp, end = 16.dp, bottom = bottomGap)
                                    .height(IntrinsicSize.Max),
                                horizontalArrangement = Arrangement.spacedBy(10.dp),
                            ) {
                                val leftKey = schedTileKey(slot.left)
                                ScheduleHalfTile(
                                    tile = slot.left,
                                    singleColumn = false,
                                    modifier = Modifier.weight(1f).fillMaxHeight(),
                                    onPositioned = { tileBounds[leftKey] = it },
                                    onClick = { openTile(slot.left) },
                                    onLongClick = if (slot.left.actions.menuItemsCount > 0) ({
                                        pressedRef = PressedScheduleRef(
                                            machineId = slot.left.machineId,
                                            taskId = slot.left.taskId,
                                            boundsInWindow = tileBounds[leftKey] ?: Rect.Zero,
                                            isHalf = true,
                                        )
                                    }) else null,
                                )
                                if (slot.right != null) {
                                    val rightKey = schedTileKey(slot.right)
                                    ScheduleHalfTile(
                                        tile = slot.right,
                                        singleColumn = false,
                                        modifier = Modifier.weight(1f).fillMaxHeight(),
                                        onPositioned = { tileBounds[rightKey] = it },
                                        onClick = { openTile(slot.right) },
                                        onLongClick = if (slot.right.actions.menuItemsCount > 0) ({
                                            pressedRef = PressedScheduleRef(
                                                machineId = slot.right.machineId,
                                                taskId = slot.right.taskId,
                                                boundsInWindow = tileBounds[rightKey] ?: Rect.Zero,
                                                isHalf = true,
                                            )
                                        }) else null,
                                    )
                                } else {
                                    Spacer(Modifier.weight(1f))
                                }
                            }
                        }
                    }
                }

                endedGroups.forEachIndexed { grpIdx, grp ->
                    val gk = grp.groupKey.ifEmpty { grpIdx.toString() }
                    item(key = listOf(20, gk).joinToString("/")) {
                        GroupTitle(uiText(grp.label), date = true)
                    }
                    items(grp.itemsList, key = { schedEndedKey(21, gk, it) }) { row ->
                        Row(
                            Modifier
                                .fillMaxWidth()
                                .heightIn(min = 48.dp)
                                .rowClickable(minHeight = 48.dp) {
                                    onOpenTask(
                                        ScheduleTaskItemView.newBuilder()
                                            .setMachineId(row.machineId)
                                            .setTaskId(row.taskId)
                                            .setTitle(row.title)
                                            .build(),
                                    )
                                }
                                .padding(horizontal = 24.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(12.dp),
                        ) {
                            Text(
                                row.title,
                                style = ts(16.5.sp, FontWeight.Normal, 1.3f),
                                color = p.ink,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f),
                            )
                            val time = uiText(row.timeText)
                            if (time.isNotEmpty()) {
                                Text(
                                    time,
                                    style = ts(14.5.sp, FontWeight.Normal, 1.25f).digits(),
                                    color = p.ink2,
                                    maxLines = 1,
                                )
                            }
                        }
                    }
                }
            }

            if (isEmptyState) {
                ScheduleEmptyCenter(vm)
            }
        }
    }

    pressedRef?.let { ref ->
        val liveTile = vm.tilesList.firstOrNull { it.machineId == ref.machineId && it.taskId == ref.taskId }
        val liveItems = liveTile?.actions?.menuItemsList.orEmpty()
        LaunchedEffect(liveItems.isEmpty()) {
            if (liveItems.isEmpty()) pressedRef = null
        }
        if (liveItems.isNotEmpty()) {
            ScheduleTileContextMenuDialog(
                menuItems = liveItems,
                boundsInWindow = ref.boundsInWindow,
                liftedTile = liveTile,
                liftedIsHalf = ref.isHalf,
                singleColumn = singleColumn,
                onDismiss = { pressedRef = null },
                onSelect = { kind ->
                    pressedRef = null
                    when (kind) {
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_RUN_NOW ->
                            operate(ref.machineId, ref.taskId, ScheduleOperationKind.SCHEDULE_OPERATION_KIND_RUN)
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_MARK_READ ->
                            markRead(ref.machineId, ref.taskId)
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_MARK_UNREAD ->
                            markUnread(ref.machineId, ref.taskId)
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_PAUSE ->
                            operate(ref.machineId, ref.taskId, ScheduleOperationKind.SCHEDULE_OPERATION_KIND_PAUSE)
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_RESUME ->
                            operate(ref.machineId, ref.taskId, ScheduleOperationKind.SCHEDULE_OPERATION_KIND_RECOVER)
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_DELETE ->
                            deletingRef = ref
                        else -> {}
                    }
                },
            )
        }
    }

    val confirmDelete = deletingRef
    if (confirmDelete != null) {
        Alert(
            copy(UiMessages.scheduleAndroidDeleteThisTask()),
            copy(UiMessages.scheduleAndroidStopFutureSchedulingSentMessagesAndOpenedConversationsAreKept()),
            copy(UiMessages.scheduleDelete()),
            danger = true,
            onDismiss = { deletingRef = null },
        ) {
            val target = confirmDelete
            deletingRef = null
            operate(target.machineId, target.taskId, ScheduleOperationKind.SCHEDULE_OPERATION_KIND_CANCEL)
        }
    }
}
