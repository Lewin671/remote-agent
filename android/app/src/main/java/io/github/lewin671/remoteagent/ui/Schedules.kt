package io.github.lewin671.remoteagent.ui

import android.content.Context
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.Orientation
import androidx.compose.foundation.gestures.draggable
import androidx.compose.foundation.gestures.rememberDraggableState
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.InlineTextContent
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.appendInlineContent
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.unit.toSize
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.Placeholder
import androidx.compose.ui.text.PlaceholderVerticalAlign
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.lifecycle.compose.LifecycleStartEffect
import io.github.lewin671.remoteagent.core.ScheduleZones
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.*
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import java.time.LocalDate
import java.time.LocalTime
import kotlin.math.roundToInt

private enum class ScheduleConfigFocus { ALL, TARGET, MODE, MODEL }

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
    remote: io.github.lewin671.remoteagent.core.Remote,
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
    val connView by remote.coreHost.connectionView.collectAsState()
    val homeVm by remote.homeView.collectAsState()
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
            homeVm = homeVm,
            connView = connView,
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
                ShellBottom(
                    active = ShellTab.SCHEDULES,
                    action = uiText(UiMessages.homeNewSchedule()),
                    icon = Lucide.Plus,
                    enabled = vm.canCreate,
                    primaryAction = vm.newSchedulePrimary,
                    home = homeVm,
                    schedules = vm,
                ) {
                    nav.newTask("")
                }
            },
            connBanner = { if (!vm.initialLoaded) ConnStrip(connView) },
            onSettings = nav.settings,
            onSubtitleDetails = { serverDetailsOpen = true },
            onEvent = dispatchEvent,
            onOpenTask = { item -> routeScheduleTask(remote, nav, item) },
        )
    }
    if (serverDetailsOpen) {
        ServerDetails(connView) { serverDetailsOpen = false }
    }
}

@Composable
internal fun SchedulesWideLayout(
    vm: SchedulesViewModel,
    homeVm: HomeViewModel = HomeViewModel.getDefaultInstance(),
    connView: ConnectionViewModel = ConnectionViewModel.getDefaultInstance(),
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
        newTask = { sid -> if (sid.isEmpty()) mainRoute = "new" else nav.newTask(sid) },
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
        Modifier
            .fillMaxSize()
            .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal)),
        forceOwnWall = true,
    ) {
        Row(Modifier.fillMaxSize()) {
            CompositionLocalProvider(
                LocalNav provides hereNav,
                LocalSidebar provides true,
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
                            SidebarBottomBar(
                                active = ShellTab.SCHEDULES,
                                connView = connView,
                                home = homeVm,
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
                            vm.machineErrorsCount > 0 ||
                            !vm.initialLoaded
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
                                        if (!vm.initialLoaded) ConnBanner(connView)
                                        if (vm.unsupportedNotice.isCoreTextNotEmpty()) Notice(uiText(vm.unsupportedNotice))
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
                        activeRoute == "new" -> NewScheduleScreen("", embedded = true)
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
        isRunning && p.dark -> CliBadgeTone.RUNNING_SIDEBAR_DARK
        isRunning -> CliBadgeTone.RUNNING_ON_WHITE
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
    Box(Modifier.fillMaxSize().padding(horizontal = 32.dp), contentAlignment = Alignment.Center) {
        Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(14.dp)) {
            Text(copy(UiMessages.homeIosChooseTask()), style = T.s15, color = p.ink2, textAlign = TextAlign.Center)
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
    connBanner: @Composable () -> Unit = {},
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
                    vm.machineErrorsCount > 0 ||
                    !vm.initialLoaded
                if (hasNotices) {
                    item("notices") {
                        Column(
                            Modifier.padding(start = 16.dp, end = 16.dp, bottom = 12.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            connBanner()
                            if (vm.unsupportedNotice.isCoreTextNotEmpty()) Notice(uiText(vm.unsupportedNotice))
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

private const val REPEAT_INLINE_ID = "sched_repeat"

@Composable
private fun rememberRepeatInlineContent(tint: Color, sizeDp: Int = 14): Map<String, InlineTextContent> =
    remember(tint, sizeDp) {
        mapOf(
            REPEAT_INLINE_ID to InlineTextContent(
                Placeholder(
                    width = (sizeDp + 6).sp,
                    height = sizeDp.sp,
                    placeholderVerticalAlign = PlaceholderVerticalAlign.TextCenter,
                ),
            ) {
                Box(Modifier.fillMaxSize().padding(start = 6.dp), contentAlignment = Alignment.CenterEnd) {
                    Ic(Lucide.Repeat, sizeDp.dp, tint)
                }
            },
        )
    }

@Composable
internal fun ScheduleFullTile(
    tile: ScheduleTileView,
    modifier: Modifier = Modifier,
    lifted: Boolean = false,
    onPositioned: ((Rect) -> Unit)? = null,
    onClick: (() -> Unit)? = null,
    onLongClick: (() -> Unit)? = null,
    onToggleRead: (() -> Unit)? = null,
    markAsRead: Boolean = true,
) {
    val copy = uiText()
    val p = pal
    val isRunning = tile.kind == ScheduleTileKind.SCHEDULE_TILE_KIND_RUNNING
    val isDisconnected = tile.kind == ScheduleTileKind.SCHEDULE_TILE_KIND_DISCONNECTED
    val isStopped = tile.kind == ScheduleTileKind.SCHEDULE_TILE_KIND_STOPPED
    val isNewResult = tile.kind == ScheduleTileKind.SCHEDULE_TILE_KIND_NEW_RESULT
    val badgeTone = when {
        isStopped -> CliBadgeTone.WAITING
        isRunning -> CliBadgeTone.RUNNING_ON_WHITE
        else -> CliBadgeTone.IDLE
    }
    val statusStr = uiText(tile.statusText)
    val timeStr = uiText(tile.timeText)
    val bodyStr = uiText(tile.bodyText)
    val a11y = uiText(tile.a11YLabel).ifEmpty { listOf(tile.title, statusStr, timeStr).filter { it.isNotEmpty() }.joinToString("，") }
    val customMarkLabel = if (markAsRead) copy(UiMessages.scheduleMarkAsRead()) else copy(UiMessages.scheduleMarkAsUnread())

    val surfaceMod = when {
        isRunning -> Modifier.liftShadow(p, Radii.R26).clip(Radii.R26).background(p.tileOn)
        lifted -> Modifier.floating(p, Radii.R26).clip(Radii.R26).background(p.dock).rim(p.dark, Radii.R26)
        else -> Modifier.clip(Radii.R26).background(p.tile).rim(p.dark, Radii.R26)
    }
    val titleColor = when {
        isRunning -> p.onInk
        tile.paused -> p.ink2
        else -> p.ink
    }
    val repeatColor = if (isRunning) p.onInk2 else p.ink2
    val statusColor = when {
        isRunning -> p.onInk2
        isStopped -> p.waitInk
        else -> p.ink2
    }
    val timeColor = if (isRunning) p.onInk2 else p.ink2
    val bodyColor = when {
        isRunning -> p.onInk2
        isStopped -> p.ink
        else -> p.ink2
    }

    val interactive = if (onClick != null && !lifted) {
        Modifier.scaleCombinedClickable(
            shape = Radii.R26,
            minTouchSize = 48.dp,
            onLongClick = onLongClick,
            onClick = onClick,
        )
    } else {
        Modifier
    }

    Column(
        modifier
            .fillMaxWidth()
            .then(if (onPositioned != null) Modifier.onGloballyPositioned { onPositioned(Rect(it.positionInWindow(), it.size.toSize())) } else Modifier)
            .then(interactive)
            .then(surfaceMod)
            .semantics(mergeDescendants = true) {
                contentDescription = a11y
                if (onToggleRead != null) {
                    customActions = listOf(CustomAccessibilityAction(customMarkLabel) { onToggleRead(); true })
                }
            }
            .padding(start = 15.dp, end = 15.dp, top = 11.dp, bottom = 12.dp),
        verticalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            CliCircleBadge(tile.cli, badgeTone, size = 30.dp, iconSize = 15.dp, muted = tile.paused || isDisconnected)
            if (tile.showUnreadDot) {
                Box(Modifier.size(7.dp).clip(CircleShape).background(p.link).testTag("schedule-tile-unread-dot"))
            }
            Text(
                statusStr,
                style = if (isStopped) ts(13.5.sp, FontWeight.SemiBold, 1.3f) else ts(13.5.sp, FontWeight.Normal, 1.3f),
                color = statusColor,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            if (timeStr.isNotEmpty()) {
                Text(
                    timeStr,
                    style = T.s13.digits(),
                    color = timeColor,
                    maxLines = 1,
                )
            }
        }
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
        ) {
            Text(
                tile.title,
                style = T.s16b,
                color = titleColor,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f, fill = false).testTag("schedule-tile-title"),
            )
            if (tile.repeats) {
                Ic(Lucide.Repeat, 14.dp, repeatColor)
            }
        }
        if (bodyStr.isNotEmpty() && !isRunning && !isDisconnected) {
            Text(
                bodyStr,
                style = ts(13.5.sp, FontWeight.Normal, 1.4f),
                color = bodyColor,
                maxLines = if (isNewResult) 3 else 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

@Composable
internal fun ScheduleHalfTile(
    tile: ScheduleTileView,
    singleColumn: Boolean,
    modifier: Modifier = Modifier,
    lifted: Boolean = false,
    onPositioned: ((Rect) -> Unit)? = null,
    onClick: (() -> Unit)? = null,
    onLongClick: (() -> Unit)? = null,
) {
    val p = pal
    val statusStr = uiText(tile.statusText)
    val a11y = uiText(tile.a11YLabel).ifEmpty { listOf(tile.title, statusStr).filter { it.isNotEmpty() }.joinToString("，") }
    val titleColor = if (tile.paused) p.ink2 else p.ink
    val inlineMap = rememberRepeatInlineContent(p.ink2, sizeDp = 14)
    val richTitle = remember(tile.title, tile.repeats) {
        buildAnnotatedString {
            append(tile.title)
            if (tile.repeats) {
                appendInlineContent(REPEAT_INLINE_ID, "↻")
            }
        }
    }
    val interactive = if (onClick != null && !lifted) {
        Modifier.scaleCombinedClickable(
            shape = Radii.R26,
            minTouchSize = 48.dp,
            onLongClick = onLongClick,
            onClick = onClick,
        )
    } else {
        Modifier
    }

    Column(
        modifier
            .fillMaxWidth()
            .heightIn(min = 106.dp)
            .then(if (onPositioned != null) Modifier.onGloballyPositioned { onPositioned(Rect(it.positionInWindow(), it.size.toSize())) } else Modifier)
            .then(interactive)
            .then(if (lifted) Modifier.floating(p, Radii.R26) else Modifier)
            .clip(Radii.R26)
            .background(if (lifted) p.dock else p.tile)
            .rim(p.dark, Radii.R26)
            .semantics(mergeDescendants = true) {
                contentDescription = a11y
            }
            .padding(start = 14.dp, end = 14.dp, top = 13.dp, bottom = 14.dp),
        verticalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            CliCircleBadge(
                tile.cli,
                CliBadgeTone.IDLE,
                size = 30.dp,
                iconSize = 15.dp,
                muted = tile.paused || tile.kind == ScheduleTileKind.SCHEDULE_TILE_KIND_DISCONNECTED,
            )
            Text(
                statusStr,
                style = ts(13.5.sp, FontWeight.Normal, 1.3f),
                color = p.ink2,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
        }
        Spacer(Modifier.height(10.dp))
        Text(
            text = richTitle,
            inlineContent = if (tile.repeats) inlineMap else emptyMap(),
            style = T.s16b.copy(lineHeight = 20.8.sp, lineBreak = LineBreak.Heading),
            color = titleColor,
            maxLines = if (singleColumn) 4 else 2,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun ScheduleTileContextMenuDialog(
    menuItems: List<ScheduleMenuItemView>,
    onDismiss: () -> Unit,
    onSelect: (ScheduleMenuItemKind) -> Unit,
    boundsInWindow: Rect = Rect.Zero,
    liftedTile: ScheduleTileView? = null,
    liftedIsHalf: Boolean = false,
    singleColumn: Boolean = false,
) {
    val p = pal
    val wide = wideWindow()
    val itemShape = if (wide) Radii.R10 else Radii.R18
    val groups = buildList<MutableList<ScheduleMenuItemView>> {
        var lastGroup: Int? = null
        menuItems.forEach { item ->
            if (lastGroup != item.group) {
                add(mutableListOf())
                lastGroup = item.group
            }
            last().add(item)
        }
    }
    LiftedTileContextMenuOverlay(
        boundsInWindow = boundsInWindow,
        rowCount = menuItems.size,
        onDismiss = onDismiss,
        liftedTileContent = liftedTile?.let { tile ->
            { mod ->
                if (liftedIsHalf) {
                    ScheduleHalfTile(tile = tile, singleColumn = singleColumn, lifted = true, modifier = mod)
                } else {
                    ScheduleFullTile(tile = tile, lifted = true, modifier = mod)
                }
            }
        },
    ) { menuShape, maxHeight, menuModifier ->
        Column(
            menuModifier
                .heightIn(max = maxHeight)
                .testTag("schedule-context-menu")
                .floating(p, menuShape)
                .clip(menuShape)
                .background(p.pop)
                .rim(p.dark, menuShape)
                .pointerInput(Unit) { detectTapGestures(onTap = {}) }
                .verticalScroll(rememberScrollState())
                .padding(6.dp),
        ) {
            groups.forEachIndexed { gi, items ->
                if (gi > 0) {
                    Box(
                        Modifier
                            .fillMaxWidth()
                            .padding(horizontal = 8.dp, vertical = 4.dp)
                            .height(0.5.dp)
                            .background(p.hair),
                    )
                }
                items.forEach { item ->
                    val isDanger = item.kind == ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_DELETE
                    val isUnreadDot = item.kind == ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_MARK_UNREAD
                    val icon = when (item.kind) {
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_RUN_NOW,
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_RESUME -> Lucide.Play
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_PAUSE -> Lucide.Pause
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_MARK_READ -> Lucide.Check
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_DELETE -> Lucide.Trash2
                        else -> null
                    }
                    val tint = if (isDanger) p.red else p.ink
                    val iconTint = if (isDanger) p.red else p.ink
                    Column(
                        Modifier
                            .fillMaxWidth()
                            .disabledAlpha(item.enabled, .4f)
                            .clip(itemShape)
                            .rowClickable(enabled = item.enabled, minHeight = 48.dp) {
                                onSelect(item.kind)
                            }
                            .padding(horizontal = 14.dp, vertical = 10.dp),
                    ) {
                        Row(
                            Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Text(
                                uiText(item.label),
                                style = T.s16,
                                color = tint,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f),
                            )
                            if (isUnreadDot) {
                                Spacer(Modifier.width(12.dp))
                                Box(Modifier.size(18.dp).testTag("schedule-menu-unread-dot"), contentAlignment = Alignment.Center) {
                                    Box(Modifier.size(8.dp).clip(CircleShape).background(iconTint))
                                }
                            } else if (icon != null) {
                                Spacer(Modifier.width(12.dp))
                                Ic(icon, 18.dp, iconTint)
                            }
                        }
                        val note = uiText(item.noteText)
                        if (note.isNotEmpty()) {
                            Text(note, style = T.s12, color = p.ink2, maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(top = 2.dp))
                        }
                    }
                }
            }
        }
    }
}

/**
 * Left-swipe mark-as-read wrapper for full-width schedule tiles with new results.
 * Because schedule tiles are translucent (`tile`), the `"已读"` block is never drawn underneath the
 * tile: it sits outside to the right of the sliding tile (`8dp` gap, matching height, radius `22dp`,
 * `link` fill) and triggers [onMarkRead] directly on a full swipe.
 */
@Composable
internal fun SwipeToMarkTile(
    canMarkRead: Boolean,
    onMarkRead: () -> Unit,
    modifier: Modifier = Modifier,
    content: @Composable (swipeOpen: Boolean, closeSwipe: () -> Unit) -> Unit,
) {
    val copy = uiText()
    val p = pal
    val density = LocalDensity.current
    var offset by remember(canMarkRead) { mutableFloatStateOf(0f) }
    var rowWidth by remember { mutableIntStateOf(1) }
    val sidePadPx = with(density) { 16.dp.toPx() }
    val gapPx = with(density) { 8.dp.toPx() }
    val pillBaseWidthDp = 76.dp
    val revealPx = with(density) { (pillBaseWidthDp + 8.dp).toPx() }
    val tileWidthPx = (rowWidth - 2f * sidePadPx).coerceAtLeast(1f)

    Box(modifier.fillMaxWidth().onSizeChanged { rowWidth = it.width }) {
        Box(
            Modifier
                .fillMaxWidth()
                .offset { IntOffset(offset.roundToInt(), 0) }
                .then(
                    if (!canMarkRead) {
                        Modifier
                    } else {
                        Modifier.draggable(
                            rememberDraggableState { delta ->
                                offset = (offset + delta).coerceIn(-tileWidthPx, 0f)
                            },
                            Orientation.Horizontal,
                            onDragStopped = {
                                if (-offset >= tileWidthPx * 0.55f) {
                                    offset = 0f
                                    onMarkRead()
                                } else {
                                    offset = if (-offset >= revealPx * 0.5f) -revealPx else 0f
                                }
                            },
                        )
                    },
                ),
        ) {
            content(offset != 0f) { offset = 0f }
        }
        if (canMarkRead && -offset > gapPx) {
            val pillWidthDp = with(density) { (-offset - gapPx).toDp() }
            Box(Modifier.matchParentSize()) {
                Box(
                    Modifier
                        .align(Alignment.CenterEnd)
                        .padding(end = 16.dp)
                        .width(pillWidthDp)
                        .fillMaxHeight()
                        .clip(Radii.R22)
                        .background(p.link)
                        .clickable(role = Role.Button, onClickLabel = copy(UiMessages.scheduleMarkAsRead())) {
                            offset = 0f
                            onMarkRead()
                        }
                        .testTag("schedule-swipe-mark-read"),
                    contentAlignment = Alignment.Center,
                ) {
                    Row(
                        Modifier.requiredWidth(pillBaseWidthDp),
                        horizontalArrangement = Arrangement.Center,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Ic(Lucide.Check, 16.dp, p.priInk)
                        Spacer(Modifier.width(4.dp))
                        Text(
                            copy(UiMessages.scheduleAndroidRead()),
                            style = T.s15b,
                            color = p.priInk,
                            maxLines = 1,
                            softWrap = false,
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun SwipeToMark(
    canMark: Boolean,
    markAsRead: Boolean,
    onMark: () -> Unit,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    content: @Composable () -> Unit,
) {
    val copy = uiText()
    var offset by remember(canMark, markAsRead) { mutableFloatStateOf(0f) }
    var width by remember { mutableIntStateOf(1) }
    val reveal = with(LocalDensity.current) { 88.dp.toPx() }
    val action = if (markAsRead) copy(UiMessages.scheduleMarkAsRead()) else copy(UiMessages.scheduleMarkAsUnread())
    Box(modifier.fillMaxWidth().onSizeChanged { width = it.width }) {
        if (canMark && offset < 0) {
            Row(Modifier.matchParentSize().background(pal.link).padding(end = 16.dp), Arrangement.End, Alignment.CenterVertically) {
                Row(
                    Modifier.width(72.dp).fillMaxHeight().clickable { offset = 0f; onMark() },
                    Arrangement.Center, Alignment.CenterVertically,
                ) {
                    if (markAsRead) { Ic(Lucide.Check, 16.dp, pal.priInk); Spacer(Modifier.width(4.dp)) }
                    Text(if (markAsRead) copy(UiMessages.scheduleAndroidRead()) else copy(UiMessages.scheduleAndroidUnread()), style = T.s15b, color = pal.priInk)
                }
            }
        }
        Box(
            Modifier.offset { IntOffset(offset.roundToInt(), 0) }.fillMaxWidth().background(pal.base)
                .then(
                    if (!canMark) Modifier else Modifier.draggable(
                        rememberDraggableState { delta -> offset = (offset + delta).coerceIn(-width.toFloat(), 0f) },
                        Orientation.Horizontal,
                        onDragStopped = {
                            if (-offset >= width * .65f) { offset = 0f; onMark() }
                            else offset = if (-offset >= reveal / 2) -reveal else 0f
                        },
                    ),
                )
                .semantics { if (canMark) customActions = listOf(CustomAccessibilityAction(action) { onMark(); true }) }
                .clickable { if (offset != 0f) offset = 0f else onClick() },
        ) { content() }
    }
}

@Composable
internal fun ScheduleResultDot() {
    val label = uiText(UiMessages.scheduleUnreadOnEntry())
    Box(Modifier.size(7.dp).background(pal.link, CircleShape).semantics { contentDescription = label })
}

@Composable
fun ScheduleDetailScreen(machine: String, id: String, embedded: Boolean = false) {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val connView by remote.coreHost.connectionView.collectAsState()
    val initialVm = remember(remote, machine, id) { remote.coreHost.snapshotScheduleDetailView(machine, id) }
    val rawVm by remote.scheduleDetailView.collectAsState()
    val vm = if (rawVm.machineId == machine && rawVm.taskId == id) rawVm else initialVm
    val formVm by remote.scheduleFormView.collectAsState()
    val home by remote.homeView.collectAsState()
    val dirPicker by remember(remote) { remote.coreHost.watchDirPicker(SCHEDULE_FORM_PICKER_KEY) }
        .collectAsState(initial = DirPickerView.getDefaultInstance())

    LifecycleStartEffect(remote, machine, id) {
        remote.coreHost.openScheduleDetail(machine, id)
        onStopOrDispose { remote.coreHost.sendSchedules { setScheduleDetailHide(ScheduleTaskRef.newBuilder().setMachineId(machine).setTaskId(id)) } }
    }
    DisposableEffect(remote, machine, id) {
        onDispose { remote.coreHost.sendSchedules { setScheduleDetailClose(ScheduleTaskRef.newBuilder().setMachineId(machine).setTaskId(id)) } }
    }
    val activeEdit = formVm.takeIf {
        it.open && it.machineId == machine && it.taskId == id &&
            it.mode != ScheduleFormMode.SCHEDULE_FORM_MODE_CREATE_NEW &&
            it.mode != ScheduleFormMode.SCHEDULE_FORM_MODE_CREATE_FOR_SESSION
    }
    ScheduleDetailScreenContent(
        vm = vm,
        editForm = activeEdit,
        sidebarProjects = home.sidebarProjects,
        dirPicker = dirPicker,
        connBanner = { if (!vm.initialLoaded) ConnBanner(connView) },
        onBack = nav.back,
        onEvent = remote.coreHost::sendSchedules,
        onOpenDirPicker = { remote.coreHost.openDirPicker(SCHEDULE_FORM_PICKER_KEY, forNewTask = false) },
        onCloseDirPicker = { remote.coreHost.closeDirPicker(SCHEDULE_FORM_PICKER_KEY) },
        onSearchProjects = { remote.coreHost.setProjectSearch(it) },
        onOpenSession = { sid, seq -> if (seq > 0L) nav.scheduledSession(sid, seq) else nav.session(sid) },
        onOpenTargetSession = nav.session,
        onOpenEdit = { mode -> remote.coreHost.openScheduleForm(mode, machineId = machine, taskId = id) },
        onMarkUnreadAndBackToInbox = {
            remote.coreHost.sendSchedules { setScheduleMarkUnread(ScheduleTaskBoolAction.newBuilder().setMachineId(machine).setTaskId(id).setValue(true)) }
            nav.schedules()
        },
        onOpenMachineSettings = { m, ag ->
            if (ag != io.github.lewin671.remoteagent.proto.Agent.AGENT_UNSPECIFIED) nav.deviceForAgent(m, ag)
            else nav.device(m)
        },
        embedded = embedded,
    )
}

@Composable
internal fun ScheduleDetailScreenContent(
    vm: ScheduleDetailViewModel,
    editForm: ScheduleFormViewModel? = null,
    sidebarProjects: ProjectListingView = ProjectListingView.getDefaultInstance(),
    dirPicker: DirPickerView = DirPickerView.getDefaultInstance(),
    connBanner: @Composable () -> Unit = {},
    onBack: () -> Unit = {},
    onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit = {},
    onOpenDirPicker: () -> Unit = {},
    onCloseDirPicker: () -> Unit = {},
    onSearchProjects: (String) -> Unit = {},
    onOpenSession: (sessionId: String, firstSeq: Long) -> Unit = { _, _ -> },
    onOpenTargetSession: (String) -> Unit = {},
    onOpenEdit: (ScheduleFormMode) -> Unit = {},
    onMarkUnreadAndBackToInbox: () -> Unit = {},
    onOpenMachineSettings: (String, io.github.lewin671.remoteagent.proto.Agent) -> Unit = { _, _ -> },
    embedded: Boolean = false,
) {
    val copy = uiText()
    val p = pal
    val wide = wideWindow()
    val embeddedWide = wide && embedded
    val cardShape = if (wide) Radii.R16 else Radii.R26
    var menu by remember { mutableStateOf(false) }
    var deleting by remember { mutableStateOf(false) }
    val taskRef = ScheduleTaskRef.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId)
    fun operate(op: ScheduleOperationKind) = onEvent {
        setScheduleOperate(ScheduleOperateAction.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId).setOperation(op))
    }
    val runNowItem = vm.actions.menuItemsList.firstOrNull { it.kind == ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_RUN_NOW }
    val detailSubtitleRich = remember(vm.stopped, vm.stoppedLead, vm.detailSubtitleRest, vm.subtitle, p) {
        null
    }
    val stoppedLeadText = if (vm.stopped && vm.stoppedLead.isCoreTextNotEmpty()) uiText(vm.stoppedLead) else ""
    val subtitleRestText = if (stoppedLeadText.isNotEmpty()) uiText(vm.detailSubtitleRest) else uiText(vm.subtitle)

    Column(
        Modifier
            .fillMaxSize()
            .pageWall(if (wide) WallKind.WIDE else WallKind.READ)
            .then(if (embeddedWide) Modifier.windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Bottom)) else Modifier),
    ) {
        if (embeddedWide) {
            Row(
                Modifier
                    .fillMaxWidth()
                    .heightIn(min = 58.dp)
                    .padding(start = 26.dp, end = 16.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    Modifier.weight(1f),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Text(
                        if (vm.found) vm.title else copy(UiMessages.queueAndroidScheduled()),
                        style = T.s16b,
                        color = p.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    if (vm.found && vm.repeats) {
                        Ic(Lucide.Repeat, 12.dp, p.ink2)
                    }
                    if (vm.found && (stoppedLeadText.isNotEmpty() || subtitleRestText.isNotEmpty())) {
                        Spacer(Modifier.width(4.dp))
                        Text(
                            buildAnnotatedString {
                                if (stoppedLeadText.isNotEmpty()) {
                                    withStyle(SpanStyle(color = p.waitInk, fontWeight = FontWeight.SemiBold)) { append(stoppedLeadText) }
                                    if (subtitleRestText.isNotEmpty()) append(" · ")
                                }
                                append(subtitleRestText)
                            },
                            style = T.s13,
                            color = p.ink2,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                if (vm.found && runNowItem != null) {
                    PillButton(
                        uiText(runNowItem.label),
                        { operate(ScheduleOperationKind.SCHEDULE_OPERATION_KIND_RUN) },
                        kind = ButtonKind.SECONDARY,
                        small = true,
                        enabled = runNowItem.enabled,
                    )
                }
                if (vm.found) {
                    GlassButton(Lucide.Ellipsis, copy(UiMessages.commonAndroidMore()), { menu = true }, compact = true)
                }
            }
        } else {
            BackRow(
                onBack = onBack,
                trailing = if (vm.found) {
                    { GlassButton(Lucide.Ellipsis, copy(UiMessages.commonAndroidMore()), { menu = true }) }
                } else null,
            )
            Column(Modifier.fillMaxWidth().padding(start = 24.dp, end = 24.dp, top = 4.dp, bottom = 10.dp)) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Text(
                        if (vm.found) vm.title else copy(UiMessages.queueAndroidScheduled()),
                        style = ts(23.sp, FontWeight.Bold, 1.28f),
                        color = p.ink,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    if (vm.found && vm.repeats) {
                        Ic(Lucide.Repeat, 14.dp, p.ink2)
                    }
                }
                if (vm.found && (stoppedLeadText.isNotEmpty() || subtitleRestText.isNotEmpty())) {
                    Text(
                        buildAnnotatedString {
                            if (stoppedLeadText.isNotEmpty()) {
                                withStyle(SpanStyle(color = p.waitInk, fontWeight = FontWeight.SemiBold)) { append(stoppedLeadText) }
                                if (subtitleRestText.isNotEmpty()) append(" · ")
                            }
                            append(subtitleRestText)
                        },
                        style = ts(14.5.sp, FontWeight.Normal, 1.35f),
                        color = p.ink2,
                        modifier = Modifier.padding(top = 4.dp),
                    )
                }
            }
        }
        connBanner()
        if (!vm.found) {
            Notice(
                uiText(vm.notFoundText).ifEmpty {
                    if (vm.loading) copy(UiMessages.scheduleReadingTasks())
                    else copy(UiMessages.scheduleAndroidTaskNotFoundItMayHaveBeenDeletedOnAnother())
                },
                Modifier.padding(horizontal = 16.dp, vertical = 8.dp),
                action = if (vm.canRetryMachineList) copy(UiMessages.commonRetry()) else null,
                onAction = if (vm.canRetryMachineList) ({ onEvent { setScheduleRefresh(ScheduleStringAction.newBuilder().setValue(vm.machineId)) } }) else null,
            )
            return@Column
        }
        val proseInset = if (wide) 32.dp else 24.dp
        Column(
            Modifier
                .weight(1f)
                .fillMaxWidth()
                .settingsReadableColumn()
                .verticalScrollFaded(),
        ) {
            if (vm.machineError.isCoreTextNotEmpty()) {
                Notice(
                    uiText(vm.machineError),
                    Modifier.padding(horizontal = 16.dp, vertical = 4.dp),
                    tone = NoticeTone.WARN,
                    action = if (vm.canRetryMachineList) copy(UiMessages.commonRetry()) else null,
                    onAction = { onEvent { setScheduleRefresh(ScheduleStringAction.newBuilder().setValue(vm.machineId)) } },
                )
            }
            ScheduleMutationBanner(vm.mutation, ScheduleMutationRef.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId).build(), onEvent, Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
            if (vm.attention.show) {
                val enableCli = vm.attention.showEnableCliAction && vm.machineId.isNotEmpty()
                val pillAction = when {
                    vm.attention.showPrimaryAction -> uiText(vm.attention.primaryActionLabel)
                    enableCli -> copy(UiMessages.scheduleEnableCli())
                    else -> null
                }
                val onPillAction = when {
                    vm.attention.showPrimaryAction -> ({ operate(ScheduleOperationKind.SCHEDULE_OPERATION_KIND_RECOVER) })
                    enableCli -> ({ onOpenMachineSettings(vm.machineId, vm.attention.disabledAgent) })
                    else -> null
                }
                ScheduleAttentionBanner(
                    uiText(vm.attention.message),
                    action = pillAction,
                    onAction = onPillAction,
                    actionEnabled = if (vm.attention.showPrimaryAction) vm.attention.primaryActionEnabled else true,
                )
                if (vm.attention.showPrimaryAction && enableCli) {
                    TextAction(
                        copy(UiMessages.scheduleEnableCli()),
                        { onOpenMachineSettings(vm.machineId, vm.attention.disabledAgent) },
                        Modifier.padding(horizontal = proseInset),
                        style = T.s13,
                    )
                }
            }
            if (vm.resultCard.hasResult && vm.resultCard.hasNewerResult) {
                TextAction(
                    copy(UiMessages.scheduleAndroidNewResult0653C4()),
                    { onEvent { setScheduleDetailShowLatestResult(taskRef) } },
                    Modifier.fillMaxWidth().padding(horizontal = proseInset),
                    style = T.s13,
                )
            }
            if (vm.activeRun.hasActive) {
                Column(
                    Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 16.dp, vertical = 6.dp)
                        .clip(cardShape)
                        .background(p.groupSurface())
                        .rim(p.dark, cardShape)
                        .padding(start = 16.dp, end = 10.dp, top = 4.dp, bottom = 4.dp),
                ) {
                    Row(Modifier.fillMaxWidth().heightIn(min = 44.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Mark(Lucide.LoaderCircle, p.link, 15.dp)
                        Text(uiText(vm.activeRun.statusText), Modifier.weight(1f), style = T.s14, color = p.ink)
                        if (vm.activeRun.canOpenSession && vm.activeRun.sessionId.isNotEmpty()) {
                            TextAction(copy(UiMessages.scheduleConversation()), { onOpenSession(vm.activeRun.sessionId, vm.activeRun.firstSeq) }, style = T.s13, arrow = true)
                        }
                    }
                }
            }
            if (vm.resultCard.hasResult) {
                SectionLabel(copy(UiMessages.scheduleLatestResult()))
                ScheduleLatestResult(vm.resultCard) { onOpenSession(vm.resultCard.sessionId, vm.resultCard.firstSeq) }
            }
            if (vm.earlierGroupsList.isNotEmpty()) {
                SectionLabel(copy(UiMessages.scheduleEarlier()), trailing = uiText(vm.earlierCountText))
                // Plain-text rows directly on the wall without a card wrapper on either phone or wide.
                Column(Modifier.fillMaxWidth().padding(horizontal = proseInset)) {
                    vm.earlierGroupsList.forEach { group ->
                        ScheduleRunGroup(
                            group,
                            onToggleQuiet = { onEvent { setScheduleDetailToggleQuietGroup(ScheduleTaskStringAction.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId).setValue(group.groupKey)) } },
                            openRun = { run -> onEvent { setScheduleDetailOpenRun(ScheduleTaskStringAction.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId).setValue(run.runId)) } },
                        )
                    }
                    if (vm.hasMoreEarlierRuns) {
                        TextAction(
                            uiText(vm.viewAllText),
                            { onEvent { setScheduleDetailShowAllRuns(ScheduleTaskBoolAction.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId).setValue(true)) } },
                            Modifier.fillMaxWidth(),
                        )
                    }
                }
            } else if (vm.emptyHistory && vm.emptyHistoryText.isCoreTextNotEmpty()) {
                Hint(uiText(vm.emptyHistoryText), inset = proseInset)
            }
            SectionLabel(
                copy(UiMessages.scheduleWhatShouldTheAgentDo()),
                actionLabel = copy(UiMessages.toolsAndroidEdit()),
                actionEnabled = vm.actions.canEditDefinition,
                onAction = { onOpenEdit(ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_MESSAGE) },
            )
            Column(
                Modifier
                    .fillMaxWidth()
                    .padding(start = 16.dp, end = 16.dp, bottom = 8.dp)
                    .clip(cardShape)
                    .background(p.groupSurface())
                    .rim(p.dark, cardShape)
                    .padding(horizontal = 16.dp, vertical = 14.dp),
            ) {
                ScheduleDescription(vm.message)
            }
            SectionLabel(copy(UiMessages.commonSettings()))
            val settingRows = buildList<@Composable () -> Unit> {
                add {
                    GRow(
                        copy(UiMessages.scheduleWhen()),
                        uiText(vm.timingText),
                        onClick = { onOpenEdit(ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_TIMING) },
                        chevron = vm.actions.canEditDefinition,
                        enabled = vm.actions.canEditDefinition,
                        singleLineValue = true,
                    )
                }
                add {
                    ToggleRow(copy(UiMessages.scheduleNotifyOnCompletion()), "", vm.notifyOnFinish, vm.actions.canToggleNotify) { on ->
                        onEvent { setScheduleSetNotify(ScheduleTaskBoolAction.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId).setValue(on)) }
                    }
                }
                if (vm.hasLimits && vm.limitsText.isCoreTextNotEmpty()) {
                    add {
                        GRow(
                            copy(UiMessages.sessionEnd()),
                            uiText(vm.limitsText),
                            onClick = { onOpenEdit(ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_TIMING) },
                            chevron = vm.actions.canEditDefinition,
                            enabled = vm.actions.canEditDefinition,
                            singleLineValue = true,
                        )
                    }
                }
                val resume = vm.targetType == ScheduleTargetType.SCHEDULE_TARGET_TYPE_RESUME_SESSION
                val targetEnabled = if (resume) vm.canOpenTargetSession else vm.actions.canEditDefinition
                add {
                    GRow(
                        uiText(vm.targetLabel),
                        uiText(vm.targetValue),
                        onClick = {
                            if (resume) onOpenTargetSession(vm.targetSessionId)
                            else onOpenEdit(ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_TARGET)
                        },
                        chevron = targetEnabled,
                        enabled = targetEnabled,
                        singleLineValue = true,
                    )
                }
                add {
                    GRow(
                        copy(UiMessages.newSessionPermissions()),
                        uiText(vm.permissionsText),
                        onClick = if (vm.canEditPermissions) ({ onOpenEdit(ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_MODE) }) else null,
                        chevron = vm.canEditPermissions,
                        enabled = vm.canEditPermissions,
                        valueColor = if (vm.permissionsIsDanger) p.red else null,
                        singleLineValue = true,
                    )
                }
                add {
                    GRow(
                        copy(UiMessages.scheduleTaskName()),
                        vm.taskName,
                        onClick = { onOpenEdit(ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_RENAME) },
                        chevron = vm.actions.canRename,
                        enabled = vm.actions.canRename,
                        singleLineValue = true,
                    )
                }
            }
            Group(rows = settingRows)
            Hint(keepCreationDateTimeTogether(uiText(vm.creationFooter)), inset = proseInset)
            if (vm.readOnlyNotice.isCoreTextNotEmpty()) Hint(uiText(vm.readOnlyNotice), Modifier.padding(bottom = 8.dp), inset = proseInset)
            if (vm.runOnceFooter.isCoreTextNotEmpty()) Hint(uiText(vm.runOnceFooter), Modifier.padding(bottom = 8.dp), inset = proseInset)
            if (vm.takeover.hasTakeover) {
                val lbl = uiText(vm.takeover.label)
                if (vm.takeover.sessionId.isNotEmpty()) TextAction(lbl, { onOpenTargetSession(vm.takeover.sessionId) }, Modifier.padding(horizontal = proseInset), style = T.s13)
                else Hint(lbl, Modifier.padding(bottom = 8.dp), inset = proseInset)
            }
            Spacer(Modifier.height(24.dp))
        }
    }

    if (vm.found) {
        if (menu) {
            val menuGroups = buildList<MutableList<SheetAction>> {
                var lastGroup: Int? = null
                vm.actions.menuItemsList.forEach { item ->
                    if (lastGroup != item.group) { add(mutableListOf()); lastGroup = item.group }
                    last().add(
                        SheetAction(
                            uiText(item.label),
                            danger = item.kind == ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_DELETE,
                            enabled = item.enabled,
                            note = uiText(item.noteText),
                        ) {
                            when (item.kind) {
                                ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_RUN_NOW -> operate(ScheduleOperationKind.SCHEDULE_OPERATION_KIND_RUN)
                                ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_MARK_READ -> onEvent {
                                    setScheduleMarkRead(ScheduleMarkReadAction.newBuilder().addTasks(taskRef))
                                }
                                ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_MARK_UNREAD -> onMarkUnreadAndBackToInbox()
                                ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_PAUSE -> operate(ScheduleOperationKind.SCHEDULE_OPERATION_KIND_PAUSE)
                                ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_RESUME -> operate(ScheduleOperationKind.SCHEDULE_OPERATION_KIND_RECOVER)
                                ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_DELETE -> deleting = true
                                else -> {}
                            }
                        },
                    )
                }
            }
            ActionSheet(
                info = { SheetInfo(vm.title, uiText(vm.menuSubtitle)) },
                groups = menuGroups,
                onDismiss = { menu = false },
            )
        }
        if (editForm != null) {
            fun closeEdit() = onEvent { setScheduleFormClose(ScheduleFormBoolAction.newBuilder().setFormKey(editForm.formKey).setValue(true)) }
            when (editForm.mode) {
                ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_RENAME -> ScheduleRenameDialog(editForm, onEvent, ::closeEdit)
                ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_MESSAGE -> ScheduleMessageEditor(editForm, onEvent, ::closeEdit)
                ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_TIMING -> ScheduleTimeSheet(
                    editForm.timing, editForm.mutation, editForm.formKey, editForm.editable,
                    onEvent = onEvent,
                    close = ::closeEdit,
                )
                ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_TARGET, ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_MODE -> ScheduleConfigSheet(
                    editForm,
                    if (editForm.mode == ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_MODE) ScheduleConfigFocus.MODE else ScheduleConfigFocus.TARGET,
                    showSaveButton = true,
                    sidebarProjects = sidebarProjects,
                    dirPicker = dirPicker,
                    onOpenDirPicker = onOpenDirPicker,
                    onCloseDirPicker = onCloseDirPicker,
                    onSearchProjects = onSearchProjects,
                    onEvent = onEvent,
                    onClose = ::closeEdit,
                )
                else -> {}
            }
        }
        if (deleting) {
            Alert(copy(UiMessages.scheduleAndroidDeleteThisTask()), copy(UiMessages.scheduleAndroidStopFutureSchedulingSentMessagesAndOpenedConversationsAreKept()),
                copy(UiMessages.scheduleDelete()), danger = true, onDismiss = { deleting = false }) {
                deleting = false
                operate(ScheduleOperationKind.SCHEDULE_OPERATION_KIND_CANCEL)
            }
        }
    }
}

@Composable
internal fun ScheduleMutationBanner(
    mutation: ScheduleMutationView,
    ref: ScheduleMutationRef,
    onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit,
    modifier: Modifier = Modifier,
) {
    if (!mutation.error.isCoreTextNotEmpty() && !mutation.notice.isCoreTextNotEmpty() && !mutation.frozenHint.isCoreTextNotEmpty() && !mutation.canRetry && !mutation.canAbandon) return
    Column(modifier, verticalArrangement = Arrangement.spacedBy(6.dp)) {
        if (mutation.error.isCoreTextNotEmpty()) Notice(uiText(mutation.error), tone = NoticeTone.ERROR)
        if (mutation.notice.isCoreTextNotEmpty()) Notice(uiText(mutation.notice))
        if (mutation.frozen && mutation.frozenHint.isCoreTextNotEmpty()) Notice(uiText(mutation.frozenHint), tone = NoticeTone.WARN)
        if (mutation.canRetry || mutation.canAbandon) Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            if (mutation.canRetry) TextAction(uiText(mutation.retryLabel), { onEvent { setScheduleRetryMutation(ref) } })
            if (mutation.canAbandon) TextAction(uiText(mutation.abandonLabel), { onEvent { setScheduleAbandonMutation(ref) } })
        }
    }
}

@Composable
private fun FullAccessConfirmAlert(
    vm: ScheduleFormViewModel,
    onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit,
    onDismiss: () -> Unit,
) {
    Alert(
        uiText(vm.fullAccessConfirmTitle),
        uiText(vm.fullAccessConfirmBody),
        uiText(vm.fullAccessConfirmAction),
        danger = true,
        onDismiss = onDismiss,
    ) {
        onDismiss()
        onEvent { setScheduleFormSubmit(ScheduleFormBoolAction.newBuilder().setFormKey(vm.formKey).setValue(true)) }
    }
}

@Composable
internal fun ScheduleLatestResult(card: ScheduleResultCardView, open: () -> Unit) {
    val copy = uiText()
    val p = pal
    val shape = if (wideWindow()) Radii.R16 else Radii.R26
    Column(
        Modifier
            .fillMaxWidth()
            .padding(start = 16.dp, end = 16.dp, bottom = 8.dp)
            .clip(shape)
            .background(p.groupSurface())
            .rim(p.dark, shape)
            .padding(horizontal = 16.dp, vertical = 12.dp),
    ) {
        Row(Modifier.fillMaxWidth().heightIn(min = 36.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
            if (card.unreadOnEntry) ScheduleResultDot()
            Text(uiText(card.timeText), Modifier.weight(1f), style = ts(13.5.sp, FontWeight.Normal, 1.3f), color = p.ink2)
            if (card.showConversationAction && card.sessionId.isNotEmpty()) TextAction(copy(UiMessages.scheduleConversation()), open, style = T.s13b, arrow = true, alignment = Alignment.CenterEnd)
        }
        if (card.resultTitle.isNotBlank()) Text(card.resultTitle, style = T.s16b, color = p.ink, modifier = Modifier.padding(top = 4.dp, bottom = 6.dp))
        if (card.resultLoading) {
            Row(
                Modifier.fillMaxWidth().padding(vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Spinner(p.ink2, size = 14.dp)
                Text(copy(UiMessages.scheduleReadingTasks()), style = T.s13, color = p.ink2)
            }
        } else if (card.markdownBody.isNotBlank()) {
            ScheduleResultMarkdown(rememberResolvedMarkdown(card.markdownDocument, card.hasMarkdownDocument(), card.markdownBody))
        } else {
            val fallback = uiText(card.fallbackReasonText)
            if (fallback.isNotBlank()) ScheduleResultMarkdown(remember(fallback) { plainMarkdownDocument(fallback) })
        }
    }
}

/**
 * Stopped task card: `card` surface, leading `28dp` orange `wait` circle,
 * `ink` explanation, and full-width primary action button on phones (compact trailing pill on wide).
 */
@Composable
internal fun ScheduleAttentionBanner(
    text: String,
    modifier: Modifier = Modifier,
    action: String? = null,
    onAction: (() -> Unit)? = null,
    actionEnabled: Boolean = true,
) {
    val p = pal
    val wide = wideWindow()
    val shape = if (wide) Radii.R16 else Radii.R26
    if (wide) {
        Row(
            Modifier
                .padding(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 4.dp)
                .then(modifier)
                .fillMaxWidth()
                .clip(shape)
                .background(p.groupSurface())
                .rim(p.dark, shape)
                .padding(horizontal = 16.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Box(
                Modifier
                    .size(28.dp)
                    .clip(CircleShape)
                    .background(Brush.verticalGradient(listOf(p.waitA, p.waitB))),
                contentAlignment = Alignment.Center,
            ) {
                Ic(Lucide.Exclamation, 24.dp, Color.White)
            }
            Text(text, style = T.s14, color = p.ink, modifier = Modifier.weight(1f))
            if (action != null) PillButton(action, { onAction?.invoke() }, kind = ButtonKind.INK, small = true, enabled = actionEnabled)
        }
    } else {
        Column(
            Modifier
                .padding(start = 16.dp, end = 16.dp, top = 6.dp, bottom = 4.dp)
                .then(modifier)
                .fillMaxWidth()
                .clip(shape)
                .background(p.groupSurface())
                .rim(p.dark, shape)
                .padding(horizontal = 16.dp, vertical = 14.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.Top,
                horizontalArrangement = Arrangement.spacedBy(11.dp),
            ) {
                Box(
                    Modifier
                        .size(28.dp)
                        .clip(CircleShape)
                        .background(Brush.verticalGradient(listOf(p.waitA, p.waitB))),
                    contentAlignment = Alignment.Center,
                ) {
                    Ic(Lucide.Exclamation, 24.dp, Color.White)
                }
                Text(text, style = ts(14.5.sp, FontWeight.Normal, 1.45f), color = p.ink, modifier = Modifier.weight(1f))
            }
            if (action != null) {
                PillButton(action, { onAction?.invoke() }, Modifier.fillMaxWidth(), kind = ButtonKind.INK, enabled = actionEnabled)
            }
        }
    }
}

@Composable
fun ScheduleDescription(message: String, modifier: Modifier = Modifier) {
    val copy = uiText()
    var expanded by remember(message) { mutableStateOf(false) }
    var overflow by remember(message) { mutableStateOf(false) }
    Column(modifier) {
        Text(message, style = T.s15, color = pal.ink, maxLines = if (expanded) Int.MAX_VALUE else 3, overflow = TextOverflow.Ellipsis,
            onTextLayout = { if (!expanded) overflow = it.hasVisualOverflow })
        if (expanded || overflow) Row(Modifier.heightIn(min = 44.dp).clickable { expanded = !expanded }, verticalAlignment = Alignment.CenterVertically) {
            Text(if (expanded) copy(UiMessages.markdownCollapse()) else copy(UiMessages.markdownExpand()), style = T.s13b, color = pal.link)
            Ic(if (expanded) Lucide.ChevronUp else Lucide.ChevronDown, 14.dp, pal.link)
        }
    }
}

@Composable
internal fun ScheduleRenameDialog(
    vm: ScheduleFormViewModel,
    onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit,
    onClose: () -> Unit,
) {
    val copy = uiText()
    var value by remember(vm.formKey) { mutableStateOf(TextFieldValue(vm.title, TextRange(0, vm.title.length))) }
    val busy = vm.mutation.busy
    val hasError = vm.mutation.error.isCoreTextNotEmpty()
    val focus = remember { FocusRequester() }
    fun save() {
        if (!vm.canSubmit) return
        onEvent { setScheduleFormSubmit(ScheduleFormBoolAction.newBuilder().setFormKey(vm.formKey).setValue(false)) }
    }
    DialogCard({ if (!busy) onClose() }) {
        LaunchedEffect(Unit) { focus.requestFocus() }
        Text(copy(UiMessages.scheduleRenameTask()), style = T.s17b, color = pal.ink, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth().padding(bottom = 12.dp))
        BasicTextField(
            value,
            {
                val clean = it.text.replace('\n', ' ').replace('\r', ' ')
                value = it.copy(text = clean)
                onEvent { setScheduleFormSetTitle(ScheduleFormStringAction.newBuilder().setFormKey(vm.formKey).setValue(clean)) }
            },
            Modifier.fillMaxWidth().padding(bottom = 8.dp).focusRequester(focus),
            textStyle = T.s15.copy(color = pal.ink), cursorBrush = SolidColor(pal.link), singleLine = true,
            readOnly = !vm.editable, keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
            keyboardActions = KeyboardActions(onDone = { save() }), decorationBox = { inner -> FieldBox { inner() } },
        )
        Text(if (hasError) uiText(vm.mutation.error) else copy(UiMessages.scheduleSavingBlankUsesTheMessageSFirstSentence()),
            style = T.s13, color = if (hasError) pal.red else pal.ink2, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth().padding(bottom = 14.dp))
        Btns {
            PillButton(copy(UiMessages.commonCancel()), onClose, Modifier.weight(1f), enabled = !busy)
            PillButton(uiText(vm.submitLabel), ::save, Modifier.weight(1f), ButtonKind.INK, vm.canSubmit)
        }
    }
}

@Composable
internal fun ScheduleMessageEditor(vm: ScheduleFormViewModel, onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit = {}, close: () -> Unit = {}) {
    val copy = uiText()
    var text by remember(vm.formKey) { mutableStateOf(vm.message) }
    var discard by remember { mutableStateOf(false) }
    val busy = vm.mutation.busy
    fun cancel() { if (vm.hasUnsavedChanges) discard = true else close() }
    Dialog({ if (!busy) cancel() }, properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false)) {
        ClearDialogBars(fullScreen = true)
        BackHandler { if (!busy) cancel() }
        Column(Modifier.fillMaxSize().pageWall(WallKind.READ).safeDrawingPadding()) {
            Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                TextAction(copy(UiMessages.commonCancel()), ::cancel, enabled = !busy)
                Text(copy(UiMessages.scheduleWhatShouldTheAgentDo()), Modifier.weight(1f), style = T.s15b, color = pal.ink, textAlign = TextAlign.Center)
                TextAction(uiText(vm.submitLabel),
                    { onEvent { setScheduleFormSubmit(ScheduleFormBoolAction.newBuilder().setFormKey(vm.formKey).setValue(false)) } },
                    enabled = vm.canSubmit)
            }
            ScheduleMutationBanner(vm.mutation, ScheduleMutationRef.newBuilder().setFormKey(vm.formKey).build(), onEvent, Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
            BasicTextField(text, { text = it; onEvent { setScheduleFormSetMessage(ScheduleFormStringAction.newBuilder().setFormKey(vm.formKey).setValue(it)) } },
                Modifier.weight(1f).fillMaxWidth().padding(16.dp), textStyle = T.s15.copy(color = pal.ink), cursorBrush = SolidColor(pal.link), readOnly = busy || !vm.editable)
            if (vm.messageTooLong && vm.messageError.isCoreTextNotEmpty()) Hint(uiText(vm.messageError), Modifier.padding(vertical = 16.dp), inset = 16.dp)
        }
        if (discard) Alert(copy(UiMessages.scheduleDiscardChanges()), copy(UiMessages.scheduleAndroidChangesHaveNotBeenSaved()),
            copy(UiMessages.newSessionAndroidAbandon()), danger = true, onDismiss = { discard = false }) { discard = false; close() }
    }
}

@Composable
internal fun ScheduleRunGroup(group: ScheduleHistoryGroupView, onToggleQuiet: () -> Unit, openRun: (ScheduleRunRowView) -> Unit) {
    val p = pal
    if (group.foldedQuiet && group.runsCount > 1) {
        Row(
            Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp)
                .rowClickable(minHeight = 48.dp, onClick = onToggleQuiet)
                .padding(vertical = 8.dp),
            verticalAlignment = Alignment.Top,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Column(Modifier.weight(1f)) {
                Text(uiText(group.foldedTitle), style = T.s15, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (group.foldedSummary.isCoreTextNotEmpty()) {
                    Text(uiText(group.foldedSummary), style = T.s13, color = p.ink2, maxLines = 2, overflow = TextOverflow.Ellipsis)
                }
            }
            Ic(if (group.expanded) Lucide.ChevronUp else Lucide.ChevronDown, 16.dp, p.ink2, modifier = Modifier.padding(top = 3.dp))
        }
        if (!group.expanded) return
    }
    group.runsList.forEach { run ->
        val canOpen = run.canOpenSession && run.sessionId.isNotEmpty()
        Row(
            Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp)
                .then(if (canOpen) Modifier.rowClickable(minHeight = 48.dp) { openRun(run) } else Modifier)
                .padding(vertical = 7.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    if (run.unreadOnEntry) ScheduleResultDot()
                    Text(uiText(run.timeText), style = ts(13.5.sp, FontWeight.Normal, 1.3f).digits(), color = p.ink2)
                }
                Text(uiText(run.summaryText), style = T.s15, color = p.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
            }
            if (canOpen) Ic(Lucide.ChevronRight, 16.dp, p.ink3)
        }
    }
}

@Composable
fun ScheduleFieldCard(
    label: String,
    value: String,
    onValue: (String) -> Unit,
    placeholder: String,
    singleLine: Boolean = false,
    maxLines: Int = 4,
    editable: Boolean = true,
) {
    val p = pal
    val shape = if (LocalOnSheet.current) Radii.R22 else if (wideWindow()) Radii.R16 else Radii.R26
    BasicTextField(
        value,
        onValue,
        Modifier
            .fillMaxWidth()
            .padding(bottom = 12.dp)
            .clip(shape)
            .background(p.groupSurface())
            .then(if (LocalOnSheet.current) Modifier else Modifier.rim(p.dark, shape))
            .padding(horizontal = 16.dp, vertical = 14.dp),
        textStyle = T.s16.copy(color = p.ink, lineHeight = 24.sp),
        cursorBrush = SolidColor(p.link),
        maxLines = if (singleLine) 1 else maxLines,
        singleLine = singleLine,
        readOnly = !editable,
        decorationBox = { inner ->
            Column {
                Text(label, style = T.s13b, color = p.ink2)
                Box(Modifier.fillMaxWidth().padding(top = 6.dp)) {
                    if (value.isEmpty()) Text(placeholder, style = T.s16.copy(lineHeight = 24.sp), color = p.ink2)
                    inner()
                }
            }
        },
    )
}

@Composable
fun ScheduleSetting(label: String, value: String, enabled: Boolean = true, valueColor: Color? = null, onClick: () -> Unit) {
    Box(Modifier.bottomLine(pal.hair, 16.dp)) { GRow(label, value, onClick = onClick, chevron = enabled, enabled = enabled, valueColor = valueColor, singleLineValue = true) }
}

@Composable
internal fun ScheduleAgentSetting(agents: List<AgentOptionView>, selected: io.github.lewin671.remoteagent.proto.Agent, enabled: Boolean, onSelect: (io.github.lewin671.remoteagent.proto.Agent) -> Unit) {
    if (agents.size < 2) return
    val idx = agents.indexOfFirst { it.agent == selected || it.selected }.coerceAtLeast(0)
    Box(Modifier.bottomLine(pal.hair, 16.dp)) { GRowSeg("CLI", agents.map { it.displayName }, enabled = enabled) { SegPick(agents.map { it.displayName }, idx, enabled) { onSelect(agents[it].agent) } } }
}

private fun keepCreationDateTimeTogether(text: String): String {
    val sep = " · "
    val idx = text.lastIndexOf(sep)
    if (idx < 0) return text
    val prefix = text.substring(0, idx + sep.length)
    val stamp = text.substring(idx + sep.length).replace(' ', '\u00A0').let { raw ->
        // Prevent line breaking inside CJK dates like "10月24日\u00A009:00" as well (Word Joiner \u2060).
        buildString(raw.length * 2) {
            for (i in raw.indices) {
                if (i > 0) append('\u2060')
                append(raw[i])
            }
        }
    }
    return prefix + stamp
}

private const val SCHEDULE_FORM_PICKER_KEY = "schedule-form"

@Composable
fun NewScheduleScreen(session: String, embedded: Boolean = false) {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val connView by remote.coreHost.connectionView.collectAsState()
    val home by remote.homeView.collectAsState()
    val dirPicker by remember(remote) { remote.coreHost.watchDirPicker(SCHEDULE_FORM_PICKER_KEY) }
        .collectAsState(initial = DirPickerView.getDefaultInstance())
    val vm by remote.scheduleFormView.collectAsState()
    val mode = if (session.isNotEmpty()) ScheduleFormMode.SCHEDULE_FORM_MODE_CREATE_FOR_SESSION else ScheduleFormMode.SCHEDULE_FORM_MODE_CREATE_NEW
    LaunchedEffect(remote, session) { remote.coreHost.openScheduleForm(mode = mode, sessionId = session) }
    fun close() {
        if (vm.formKey.isNotEmpty()) remote.coreHost.sendSchedules { setScheduleFormClose(ScheduleFormBoolAction.newBuilder().setFormKey(vm.formKey).setValue(true)) }
        nav.back()
    }
    val content: @Composable () -> Unit = {
        ScheduleEditorContent(
            vm, home.sidebarProjects, dirPicker, { ConnBanner(connView) }, ::close,
            { remote.coreHost.openDirPicker(SCHEDULE_FORM_PICKER_KEY, forNewTask = false) }, { remote.coreHost.closeDirPicker(SCHEDULE_FORM_PICKER_KEY) }, remote.coreHost::sendSchedules,
            onSearchProjects = { remote.coreHost.setProjectSearch(it) },
            current = session.isNotEmpty(),
            embedded = embedded,
        )
    }
    if (session.isEmpty()) {
        content()
    } else {
        Sheet(::close, scroll = false, dirty = vm.hasUnsavedChanges, maxWidth = 520.dp) {
            Box(
                if (wideWindow()) Modifier.heightIn(max = 580.dp) else Modifier.fillMaxHeight(.9f),
            ) {
                content()
            }
        }
    }
}

@Composable
internal fun ScheduleEditorContent(
    vm: ScheduleFormViewModel,
    sidebarProjects: ProjectListingView = ProjectListingView.getDefaultInstance(),
    dirPicker: DirPickerView = DirPickerView.getDefaultInstance(),
    connBanner: @Composable () -> Unit = {},
    onClose: () -> Unit = {},
    onOpenDirPicker: () -> Unit = {},
    onCloseDirPicker: () -> Unit = {},
    onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit = {},
    onSearchProjects: (String) -> Unit = {},
    // Said by who shows it: the form's own mode arrives a moment later.
    current: Boolean = vm.mode == ScheduleFormMode.SCHEDULE_FORM_MODE_CREATE_FOR_SESSION,
    embedded: Boolean = false,
) {
    val copy = uiText()
    var message by remember(vm.formKey) { mutableStateOf(vm.message) }
    var title by remember(vm.formKey) { mutableStateOf(vm.title) }
    var pickProject by remember { mutableStateOf(false) }
    var pickDirectory by remember { mutableStateOf(false) }
    var settingsFocus by remember { mutableStateOf<ScheduleConfigFocus?>(null) }
    var timeOpen by remember { mutableStateOf(false) }
    var confirmFullAccess by remember { mutableStateOf(false) }
    var confirmDiscard by remember(vm.formKey) { mutableStateOf(false) }
    val hasDirtyDraft = vm.hasUnsavedChanges || message != vm.message || title != vm.title

    fun requestClose() {
        if (vm.mutation.busy) return
        if (hasDirtyDraft) confirmDiscard = true else onClose()
    }

    if (!current) {
        BackHandler(enabled = !vm.mutation.busy) { requestClose() }
    }

    fun submit() {
        if (!vm.canSubmit) return
        if (vm.requiresFullAccessConfirm) confirmFullAccess = true
        else onEvent { setScheduleFormSubmit(ScheduleFormBoolAction.newBuilder().setFormKey(vm.formKey).setValue(false)) }
    }
    val submitButton = @Composable { PillButton(uiText(vm.submitLabel), ::submit, kind = ButtonKind.INK, small = true, enabled = vm.canSubmit) }

    // A standalone "新定时" page paints its own full-page ground; a session's own sheet already has
    // one (its containerColor), so painting a second, full-size `paper` here would both double the
    // fill and, in the dark theme, mismatch it (GroupedSurface leaves `paper` alone there).
    val applyEmbeddedInsets = !current && embedded
    val inWideSheet = current && wideWindow()
    Column(
        Modifier
            .then(if (inWideSheet) Modifier.fillMaxWidth().heightIn(max = 580.dp) else Modifier.fillMaxSize())
            .then(if (current) Modifier else Modifier.pageWall(WallKind.READ))
            .then(
                if (applyEmbeddedInsets) {
                    Modifier.windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Vertical))
                } else {
                    Modifier
                },
            ),
    ) {
        if (current) {
            Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                TextAction(copy(UiMessages.commonCancel()), ::requestClose, style = T.s15)
                Text(
                    copy(UiMessages.scheduleScheduleMessagesToThisConversation()), style = T.s17b, color = pal.ink,
                    maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f).padding(horizontal = 8.dp), textAlign = TextAlign.Center,
                )
                submitButton()
            }
        } else {
            Row(
                Modifier
                    .fillMaxWidth()
                    .testTag("new-schedule-top-bar")
                    .padding(start = 16.dp, end = 16.dp, top = 6.dp, bottom = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                GlassButton(Lucide.X, copy(UiMessages.commonClose()), ::requestClose)
                Text(
                    copy(UiMessages.homeNewSchedule()),
                    style = T.s17b,
                    color = pal.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    textAlign = TextAlign.Center,
                    modifier = Modifier.weight(1f),
                )
                submitButton()
            }
        }
        connBanner()
        val formModifier = Modifier
            .weight(1f, fill = !inWideSheet)
            .fillMaxWidth()
            .readableColumn()
            .then(if (applyEmbeddedInsets) Modifier else Modifier.imePadding())
            .verticalScrollFaded()
        // FormColumn's own 16dp margin is for a standalone page (!current, PageBar above); inside the
        // sheet a session schedules itself in, that margin is already the sheet's own, so a second
        // 16dp here would double it and FormColumn's dark `pal.paper` fill would paint a second,
        // mismatched box inside the sheet's own background — a plain Column, with no fill of its own,
        // leaves both to the sheet.
        val formContent: @Composable ColumnScope.() -> Unit = {
            ScheduleMutationBanner(vm.mutation, ScheduleMutationRef.newBuilder().setFormKey(vm.formKey).build(), onEvent, Modifier.fillMaxWidth().padding(bottom = 12.dp))
            vm.noticesList.forEach { n ->
                when (n.severity) {
                    ScheduleFormNoticeSeverity.SCHEDULE_FORM_NOTICE_SEVERITY_ERROR -> Notice(uiText(n.text), Modifier.padding(bottom = 12.dp), tone = NoticeTone.ERROR)
                    ScheduleFormNoticeSeverity.SCHEDULE_FORM_NOTICE_SEVERITY_WARN -> Notice(uiText(n.text), Modifier.padding(bottom = 12.dp), tone = NoticeTone.WARN)
                    else -> Unit
                }
            }
            ScheduleFieldCard(
                copy(UiMessages.scheduleWhatShouldTheAgentDo()),
                message,
                { if (vm.editable) { message = it; onEvent { setScheduleFormSetMessage(ScheduleFormStringAction.newBuilder().setFormKey(vm.formKey).setValue(it)) } } },
                copy(UiMessages.scheduleAndroidCheckProjectUpdatesAndNotifyMeOfNoteworthyChanges()), maxLines = if (current) 4 else 8,
                editable = vm.editable,
            )
            if (vm.messageTooLong && vm.messageError.isCoreTextNotEmpty()) Hint(uiText(vm.messageError))
            ScheduleFieldCard(
                copy(UiMessages.scheduleTaskName()),
                title,
                {
                    if (vm.editable) {
                        val clean = it.replace('\n', ' ').replace('\r', ' ')
                        title = clean
                        onEvent { setScheduleFormSetTitle(ScheduleFormStringAction.newBuilder().setFormKey(vm.formKey).setValue(clean)) }
                    }
                },
                uiText(vm.titlePlaceholder), singleLine = true,
                editable = vm.editable,
            )
            val settingsRows = buildList<@Composable () -> Unit> {
                add { ScheduleSetting(copy(UiMessages.scheduleWhen()), uiText(vm.timingSummary), vm.editable) { timeOpen = true } }
                if (!current) {
                    add { ScheduleSetting(copy(UiMessages.scheduleProject()), if (vm.hasProject) uiText(vm.projectName) else copy(UiMessages.scheduleAndroidChooseAProject()), vm.editable) { pickProject = true } }
                    if (vm.hasProject) {
                        add {
                            ScheduleAgentSetting(vm.availableAgentsList, vm.agent, vm.editable) { ag ->
                                onEvent { setScheduleFormSelectAgent(ScheduleFormSelectAgentAction.newBuilder().setFormKey(vm.formKey).setAgent(ag)) }
                            }
                        }
                        add {
                            ScheduleSetting(copy(UiMessages.newSessionPermissions()), uiText(vm.approvalModeLabel), vm.editable,
                                valueColor = if (vm.approvalModeIsDanger) pal.red else null) { settingsFocus = ScheduleConfigFocus.MODE }
                        }
                        add {
                            val multiMachine = vm.machineChoicesCount > 1
                            val modelDisplay = listOfNotNull(
                                vm.machineName.takeIf { multiMachine && it.isNotEmpty() },
                                uiText(vm.modelLabel).ifEmpty { null },
                                vm.orchestratorSummary.ifEmpty { vm.effortLabel }.ifEmpty { null },
                            ).joinToString(" · ")
                            ScheduleSetting(if (multiMachine) copy(UiMessages.scheduleComputerAndModel()) else copy(UiMessages.modelsTitle()),
                                modelDisplay, vm.editable) { settingsFocus = if (multiMachine) ScheduleConfigFocus.ALL else ScheduleConfigFocus.MODEL }
                        }
                    }
                }
                add {
                    ToggleRow(copy(UiMessages.scheduleNotifyOnCompletion()), "", vm.notifyOnFinish, vm.editable) {
                        onEvent { setScheduleFormSetNotify(ScheduleFormBoolAction.newBuilder().setFormKey(vm.formKey).setValue(it)) }
                    }
                }
            }
            val formCardShape = if (LocalOnSheet.current) Radii.R22 else if (wideWindow()) Radii.R16 else Radii.R26
            Column(
                Modifier
                    .fillMaxWidth()
                    .padding(bottom = 12.dp)
                    .clip(formCardShape)
                    .background(pal.groupSurface())
                    .then(if (LocalOnSheet.current) Modifier else Modifier.rim(pal.dark, formCardShape)),
            ) {
                settingsRows.forEach { it() }
            }
            // The plain explanation (how this task behaves) reads under its settings, 13/ink2, not
            // pinned to the top against the first card.
            vm.noticesList.forEach { n ->
                if (n.severity != ScheduleFormNoticeSeverity.SCHEDULE_FORM_NOTICE_SEVERITY_ERROR &&
                    n.severity != ScheduleFormNoticeSeverity.SCHEDULE_FORM_NOTICE_SEVERITY_WARN
                ) Hint(uiText(n.text))
            }
            Spacer(Modifier.height(16.dp))
        }
        if (current) Column(formModifier, content = formContent) else FormColumn(formModifier, content = formContent)
    }

    if (confirmDiscard) {
        Alert(
            copy(UiMessages.scheduleDiscardChanges()),
            copy(UiMessages.scheduleAndroidChangesHaveNotBeenSaved()),
            copy(UiMessages.newSessionAndroidAbandon()),
            danger = true,
            onDismiss = { confirmDiscard = false },
        ) {
            confirmDiscard = false
            onClose()
        }
    }
    if (confirmFullAccess) FullAccessConfirmAlert(vm, onEvent) { confirmFullAccess = false }
    if (timeOpen) ScheduleTimeSheet(vm.timing, formKey = vm.formKey, enabled = vm.editable, onEvent = onEvent,
        onApplied = { timeOpen = false },
        close = { onEvent { setScheduleFormUpdateTiming(ScheduleFormUpdateTimingAction.newBuilder().setFormKey(vm.formKey).setResetDraft(true)) }; timeOpen = false })
    ScheduleProjectPickSheets(
        vm = vm,
        sidebarProjects = sidebarProjects,
        dirPicker = dirPicker,
        pickProject = pickProject,
        pickDirectory = pickDirectory,
        onDismissProject = { pickProject = false },
        onStartNewDirectory = { onOpenDirPicker(); pickProject = false; pickDirectory = true },
        onDismissDirectory = { onCloseDirPicker(); pickDirectory = false },
        onSearchProjects = onSearchProjects,
        onEvent = onEvent,
    )
    settingsFocus?.let { focus ->
        ScheduleConfigSheet(vm, focus, showSaveButton = false, onEvent = onEvent, onClose = { settingsFocus = null })
    }
}

@Composable
private fun ScheduleProjectPickSheets(
    vm: ScheduleFormViewModel,
    sidebarProjects: ProjectListingView,
    dirPicker: DirPickerView,
    pickProject: Boolean,
    pickDirectory: Boolean,
    onDismissProject: () -> Unit,
    onStartNewDirectory: () -> Unit,
    onDismissDirectory: () -> Unit,
    onSearchProjects: (String) -> Unit,
    onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit,
) {
    val copy = uiText()
    if (pickProject) Sheet(onDismissProject) {
        SheetHead(copy(UiMessages.projectsChoose()), copy(UiMessages.commonCancel()), onDismissProject)
        if (sidebarProjects.searching || sidebarProjects.pinnedCount + sidebarProjects.othersCount > 0 || vm.projectChoicesCount == 0) {
            CoreProjectList(sidebarProjects, onSearch = onSearchProjects, onNew = onStartNewDirectory) { pr ->
                CoreProjectRow(pr, retryEnabled = false, onClick = {
                    onEvent { setScheduleFormSelectProject(ScheduleFormSelectProjectAction.newBuilder().setFormKey(vm.formKey).setProjectKey(pr.key)) }
                    onDismissProject()
                }) { Arrow(pal.ink3, ts(18.sp)) }
            }
        } else vm.projectChoicesList.forEach { ch ->
            GRow(uiText(ch.name), ch.shortPath, chevron = true, onClick = {
                onEvent { setScheduleFormSelectProject(ScheduleFormSelectProjectAction.newBuilder().setFormKey(vm.formKey).setProjectKey(ch.projectKey)) }
                onDismissProject()
            })
        }
    }
    if (pickDirectory) Sheet(onDismissDirectory, scroll = false) {
        CoreDirPickerBody(dirPicker, title = copy(UiMessages.scheduleAndroidChooseDirectory()), onBack = onDismissDirectory) { m, path ->
            onDismissDirectory()
            onEvent { setScheduleFormSelectProject(ScheduleFormSelectProjectAction.newBuilder().setFormKey(vm.formKey).setProjectKey(path).setMachineId(m)) }
        }
    }
}

@Composable
private fun ScheduleConfigSheet(
    vm: ScheduleFormViewModel,
    focus: ScheduleConfigFocus,
    showSaveButton: Boolean,
    sidebarProjects: ProjectListingView = ProjectListingView.getDefaultInstance(),
    dirPicker: DirPickerView = DirPickerView.getDefaultInstance(),
    onOpenDirPicker: () -> Unit = {},
    onCloseDirPicker: () -> Unit = {},
    onSearchProjects: (String) -> Unit = {},
    onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit,
    onClose: () -> Unit,
) {
    val copy = uiText()
    var confirmFullAccess by remember { mutableStateOf(false) }
    var pickProject by remember { mutableStateOf(false) }
    var pickDirectory by remember { mutableStateOf(false) }
    var orchRole by remember { mutableStateOf<OrchestratorRole?>(null) }
    val enabled = vm.editable && !vm.mutation.busy && !vm.mutation.frozen
    fun selectModel(
        model: String? = null,
        effort: String? = null,
        mode: io.github.lewin671.remoteagent.proto.ApprovalMode? = null,
        orchestratorPlannerModel: String? = null,
        orchestratorPlannerEffort: String? = null,
        orchestratorExecutorModel: String? = null,
        orchestratorExecutorEffort: String? = null,
    ) = onEvent {
        val b = ScheduleFormSelectModelAction.newBuilder().setFormKey(vm.formKey)
        model?.let { b.setModel(it) }
        effort?.let { b.setEffort(it) }
        mode?.let { b.setMode(it) }
        orchestratorPlannerModel?.let { b.setOrchestratorPlannerModel(it) }
        orchestratorPlannerEffort?.let { b.setOrchestratorPlannerEffort(it) }
        orchestratorExecutorModel?.let { b.setOrchestratorExecutorModel(it) }
        orchestratorExecutorEffort?.let { b.setOrchestratorExecutorEffort(it) }
        setScheduleFormSelectModel(b)
    }
    fun done() {
        if (!showSaveButton) { onClose(); return }
        if (vm.requiresFullAccessConfirm) confirmFullAccess = true
        else onEvent { setScheduleFormSubmit(ScheduleFormBoolAction.newBuilder().setFormKey(vm.formKey).setValue(false)) }
    }

    val dirty = showSaveButton && vm.hasUnsavedChanges

    Sheet({ if (!vm.mutation.busy) onClose() }, dirty = dirty) {
        Row(Modifier.fillMaxWidth().padding(bottom = 10.dp), verticalAlignment = Alignment.CenterVertically) {
            val sheetTitle = when (focus) {
                ScheduleConfigFocus.MODE -> copy(UiMessages.newSessionPermissions())
                ScheduleConfigFocus.TARGET -> copy(UiMessages.scheduleRunIn())
                else -> copy(UiMessages.modelsTitle())
            }
            Text(sheetTitle, Modifier.weight(1f), style = T.s17b, color = pal.ink)
            TextAction(copy(UiMessages.commonCancel()), { if (!vm.mutation.busy) onClose() }, enabled = !vm.mutation.busy)
            TextAction(if (showSaveButton) uiText(vm.submitLabel) else copy(UiMessages.commonDone()), ::done, enabled = !showSaveButton || vm.canSubmit)
        }
        if (showSaveButton) ScheduleMutationBanner(vm.mutation, ScheduleMutationRef.newBuilder().setFormKey(vm.formKey).build(), onEvent, Modifier.fillMaxWidth())
        if (focus == ScheduleConfigFocus.TARGET) {
            ScheduleSetting(
                copy(UiMessages.scheduleProject()),
                if (vm.hasProject) uiText(vm.projectName) else copy(UiMessages.scheduleAndroidChooseAProject()),
                enabled,
            ) { pickProject = true }
        }
        if (focus != ScheduleConfigFocus.MODE && !vm.lockMachine && vm.machineSelectable && vm.machineChoicesCount > 1) {
            FieldLabel(copy(UiMessages.commonMachine()))
            SheetList(Modifier.selectableGroup()) {
                vm.machineChoicesList.forEach { m ->
                    ListItem(m.name, uiText(m.note).ifEmpty { null }, m.selected, enabled = enabled && m.supported, onClick = {
                        onEvent { setScheduleFormSelectMachine(ScheduleFormStringAction.newBuilder().setFormKey(vm.formKey).setValue(m.machineId)) }
                    })
                }
            }
        }
        if (focus != ScheduleConfigFocus.MODE && vm.availableAgentsCount > 1) ScheduleAgentSetting(vm.availableAgentsList, vm.agent, enabled) { ag ->
            onEvent { setScheduleFormSelectAgent(ScheduleFormSelectAgentAction.newBuilder().setFormKey(vm.formKey).setAgent(ag)) }
        }
        if (focus == ScheduleConfigFocus.MODE || focus == ScheduleConfigFocus.ALL || focus == ScheduleConfigFocus.TARGET) {
            FieldLabel(copy(UiMessages.newSessionPermissions()))
            SheetList(Modifier.selectableGroup()) {
                vm.modeChoicesList.forEach { opt ->
                    ListItem(uiText(opt.label), if (!opt.enabled) uiText(opt.disabledReason).ifEmpty { null } else null, opt.selected,
                        enabled = enabled && opt.enabled, danger = opt.isDanger, onClick = { selectModel(mode = opt.mode) })
                }
            }
        }
        if (focus != ScheduleConfigFocus.MODE) {
            val panel = vm.modelPanel
            val panelEnabled = enabled && panel.panelEnabled
            var showAllModels by remember { mutableStateOf(false) }
            FieldLabel(copy(UiMessages.modelsTitle()))
            when (panel.panelState) {
                NewSessionModelPanelState.NEW_SESSION_MODEL_PANEL_STATE_ERROR -> Notice(
                    uiText(panel.modelsError),
                    tone = NoticeTone.WARN,
                    action = copy(UiMessages.commonRetry()),
                    onAction = { onEvent { setScheduleFormRetryModels(ScheduleFormStringAction.newBuilder().setFormKey(vm.formKey)) } },
                )
                NewSessionModelPanelState.NEW_SESSION_MODEL_PANEL_STATE_LOADING -> Text(uiText(panel.loadingText), style = T.s13, color = pal.ink2, modifier = Modifier.padding(vertical = 8.dp))
                else -> {
                    val orch = if (panel.hasOrchestrator()) panel.orchestrator else null
                    if (orch != null) {
                        OrchestratorControls(
                            orch = orch,
                            enabled = panelEnabled,
                            onOpenRole = { role -> orchRole = role },
                            onSelectPreset = { slug -> selectModel(model = slug) },
                        )
                    } else if (panel.effortNote.isCoreTextNotEmpty()) {
                        Text(uiText(panel.effortNote), style = T.s13, color = pal.ink2, modifier = Modifier.padding(vertical = 4.dp))
                    } else if (panel.effortChoicesCount > 0) {
                        Text(copy(UiMessages.modelsEffort()), style = T.s12, color = pal.ink2)
                        ModelSegments(panel.effortChoicesList, panel.selectedEffort, panelEnabled) { selectModel(effort = it) }
                    }
                    val shown = if (showAllModels) panel.modelsList else panel.modelsList.filterNot { it.hiddenWhenFolded }
                    SheetList(Modifier.selectableGroup()) {
                        ModelPanelRow(uiText(panel.defaultModelLabel), panel.defaultModelChecked, panelEnabled, Modifier.padding(horizontal = 18.dp)) { selectModel(model = "") }
                        shown.forEach { m ->
                            ModelPanelRow(m.displayName.ifEmpty { m.slug }, m.checked, panelEnabled, Modifier.topLine(pal.hair, 18.dp).padding(horizontal = 18.dp), trailingHint = m.trailingHint) { selectModel(model = m.slug) }
                        }
                    }
                    if (!showAllModels && panel.hasMoreModels) {
                        Row(Modifier.fillMaxWidth().heightIn(min = 44.dp).clickable(role = Role.Button) { showAllModels = true }, verticalAlignment = Alignment.CenterVertically) {
                            Text(copy(UiMessages.modelsAll()), style = T.s15, color = pal.ink2, modifier = Modifier.weight(1f))
                            Ic(Lucide.ChevronRight, 18.dp, pal.ink3)
                        }
                    }
                    if (panel.modelsError.isCoreTextNotEmpty()) Notice(
                        uiText(panel.modelsError),
                        tone = NoticeTone.WARN,
                        action = copy(UiMessages.commonRetry()),
                        onAction = { onEvent { setScheduleFormRetryModels(ScheduleFormStringAction.newBuilder().setFormKey(vm.formKey)) } },
                    )
                }
            }
        }
    }
    if (confirmFullAccess) FullAccessConfirmAlert(vm, onEvent) { confirmFullAccess = false }
    val activeOrchRole = orchRole
    if (activeOrchRole != null && vm.modelPanel.hasOrchestrator() && vm.modelPanel.orchestrator.mode == OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_DUAL_ROLE) {
        Sheet({ orchRole = null }) {
            SheetHead("Orchestrator", copy(UiMessages.commonDone()), { orchRole = null }, onBack = { orchRole = null })
            OrchestratorRoleEditor(
                orch = vm.modelPanel.orchestrator,
                role = activeOrchRole,
                onRoleChange = { orchRole = it },
                enabled = enabled && vm.modelPanel.panelEnabled,
                onSelect = { patch ->
                    selectModel(
                        model = patch.model,
                        effort = patch.effort,
                        orchestratorPlannerModel = patch.orchestratorPlannerModel,
                        orchestratorPlannerEffort = patch.orchestratorPlannerEffort,
                        orchestratorExecutorModel = patch.orchestratorExecutorModel,
                        orchestratorExecutorEffort = patch.orchestratorExecutorEffort,
                    )
                },
            )
        }
    }
    if (focus == ScheduleConfigFocus.TARGET) {
        ScheduleProjectPickSheets(
            vm = vm,
            sidebarProjects = sidebarProjects,
            dirPicker = dirPicker,
            pickProject = pickProject,
            pickDirectory = pickDirectory,
            onDismissProject = { pickProject = false },
            onStartNewDirectory = { onOpenDirPicker(); pickProject = false; pickDirectory = true },
            onDismissDirectory = { onCloseDirPicker(); pickDirectory = false },
            onSearchProjects = onSearchProjects,
            onEvent = onEvent,
        )
    }
}

@Composable
internal fun ScheduleTimeSheet(
    draft: ScheduleTimingDraftView,
    mutation: ScheduleMutationView = ScheduleMutationView.getDefaultInstance(),
    formKey: String = "",
    enabled: Boolean = true,
    onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit = {},
    onApplied: () -> Unit = {},
    close: () -> Unit = {},
) {
    val copy = uiText()
    val context = LocalContext.current
    var intervalInput by remember { mutableStateOf(draft.interval) }
    var countInput by remember { mutableStateOf(draft.count) }
    var zoneInput by remember { mutableStateOf(draft.zone) }
    var atDirty by remember(formKey) { mutableStateOf(false) }
    var untilDirty by remember(formKey) { mutableStateOf(false) }
    var lastValidOnceDate by remember(formKey) { mutableStateOf("") }
    var lastValidOnceTime by remember(formKey) { mutableStateOf("") }
    var lastValidUntilDate by remember(formKey) { mutableStateOf("") }
    var initialAppliedSeq by remember(formKey) { mutableStateOf(draft.appliedSeq) }
    var pickingJitter by remember { mutableStateOf(false) }

    LaunchedEffect(draft.interval) { if (draft.interval != intervalInput) intervalInput = draft.interval }
    LaunchedEffect(draft.count) { if (draft.count != countInput) countInput = draft.count }
    LaunchedEffect(draft.zone) { if (draft.zone != zoneInput) zoneInput = draft.zone }
    LaunchedEffect(draft.atMs) { if (draft.atMs > 0L) atDirty = false }
    LaunchedEffect(draft.appliedSeq) {
        if (draft.appliedSeq > initialAppliedSeq) {
            initialAppliedSeq = draft.appliedSeq
            onApplied()
        }
    }
    fun update(build: ScheduleFormUpdateTimingAction.Builder.() -> Unit) = onEvent {
        setScheduleFormUpdateTiming(ScheduleFormUpdateTimingAction.newBuilder().setFormKey(formKey).apply(build))
    }
    fun pickDate(current: String, picked: (String) -> Unit) {
        val d = runCatching { LocalDate.parse(current) }.getOrElse { LocalDate.now() }
        android.app.DatePickerDialog(context, { _, y, m, day -> picked(LocalDate.of(y, m + 1, day).toString()) }, d.year, d.monthValue - 1, d.dayOfMonth).show()
    }

    val effectiveZone = zoneInput.trim()
    val formattedOnce = if (!atDirty && draft.atMs > 0L) ScheduleZones.formatDateTime(draft.atMs, effectiveZone) else null
    LaunchedEffect(formattedOnce) {
        if (formattedOnce != null) {
            lastValidOnceDate = formattedOnce.first
            lastValidOnceTime = formattedOnce.second
        }
    }
    val displayedOnceDate = when {
        atDirty || draft.atMs <= 0L -> draft.date
        formattedOnce != null -> formattedOnce.first
        lastValidOnceDate.isNotEmpty() -> lastValidOnceDate
        else -> draft.date
    }
    val displayedOnceTime = when {
        draft.kind != ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE -> draft.time
        atDirty || draft.atMs <= 0L -> draft.time
        formattedOnce != null -> formattedOnce.second
        lastValidOnceTime.isNotEmpty() -> lastValidOnceTime
        else -> draft.time
    }
    val formattedUntil = if (!untilDirty && draft.untilMs > 0L) ScheduleZones.formatDate(draft.untilMs, effectiveZone) else null
    LaunchedEffect(formattedUntil) {
        if (formattedUntil != null) lastValidUntilDate = formattedUntil
    }
    val displayedUntilDate = when {
        untilDirty || draft.untilMs <= 0L -> draft.untilDate
        formattedUntil != null -> formattedUntil
        lastValidUntilDate.isNotEmpty() -> lastValidUntilDate
        else -> draft.untilDate
    }

    fun changeZone(nextRaw: String) {
        zoneInput = nextRaw
        val nextZone = nextRaw.trim()
        if (draft.end == ScheduleTimingEnd.SCHEDULE_TIMING_END_DATE) {
            val anchorMs = if (draft.untilMs > 0L) {
                draft.untilMs
            } else {
                ScheduleZones.resolveWall(displayedUntilDate, draft.untilDefaultTime, draft.untilDefaultSecond, draft.zone).ms
            }
            val convertedDate = if (anchorMs != null) ScheduleZones.formatDate(anchorMs, nextZone) else null
            if (convertedDate != null) untilDirty = false
            update {
                setZone(nextZone)
                if (anchorMs != null) setUntilMs(anchorMs)
                if (convertedDate != null) setUntilDate(convertedDate)
            }
        } else {
            update { setZone(nextZone) }
        }
    }

    val kindSegs = listOf(ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE, ScheduleTimingKind.SCHEDULE_TIMING_KIND_DAILY,
        ScheduleTimingKind.SCHEDULE_TIMING_KIND_WEEKLY, ScheduleTimingKind.SCHEDULE_TIMING_KIND_INTERVAL)
    val unitSegs = listOf(ScheduleIntervalUnit.SCHEDULE_INTERVAL_UNIT_MINUTES, ScheduleIntervalUnit.SCHEDULE_INTERVAL_UNIT_HOURS,
        ScheduleIntervalUnit.SCHEDULE_INTERVAL_UNIT_DAYS, ScheduleIntervalUnit.SCHEDULE_INTERVAL_UNIT_SECONDS)
    val endSegs = listOf(ScheduleTimingEnd.SCHEDULE_TIMING_END_NEVER, ScheduleTimingEnd.SCHEDULE_TIMING_END_COUNT, ScheduleTimingEnd.SCHEDULE_TIMING_END_DATE)
    val busy = mutation.busy
    val sheetEnabled = enabled && !busy
    val selectedJitter = draft.jitterOptionsList.firstOrNull { it.selected } ?: draft.jitterOptionsList.firstOrNull()

    fun applyNow() {
        if (!draft.timingDoneEnabled) return
        val zone = zoneInput.trim()
        val zoneValid = ScheduleZones.isValidZone(zone)
        var resolvedAtMs: Long? = null
        var atDstGap = false
        if (draft.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE) {
            if (!atDirty && draft.atMs > 0L) {
                resolvedAtMs = draft.atMs
            } else {
                val atRes = ScheduleZones.resolveWall(displayedOnceDate, displayedOnceTime, 0, zone)
                resolvedAtMs = atRes.ms
                atDstGap = atRes.gap
            }
        }
        var resolvedUntilMs: Long? = null
        var untilDstGap = false
        var resolvedUntilDate: String? = null
        if (draft.kind != ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE && draft.end == ScheduleTimingEnd.SCHEDULE_TIMING_END_DATE) {
            if (untilDirty || draft.untilMs <= 0L) {
                val res = ScheduleZones.resolveWall(displayedUntilDate, draft.untilDefaultTime, draft.untilDefaultSecond, zone)
                untilDstGap = res.gap
                resolvedUntilMs = res.ms
            } else {
                resolvedUntilMs = draft.untilMs
                if (zoneValid && zone != draft.zone) {
                    resolvedUntilDate = ScheduleZones.formatDate(draft.untilMs, zone)
                }
            }
        }
        update {
            setExpectedRevision(draft.timingRevision)
            if (zone != draft.zone) setZone(zone)
            if (draft.showTimezone) setZoneValid(zoneValid)
            if (resolvedAtMs != null) setAtMs(resolvedAtMs)
            setAtDstGap(atDstGap)
            if (resolvedUntilDate != null) setUntilDate(resolvedUntilDate)
            if (resolvedUntilMs != null) setUntilMs(resolvedUntilMs)
            setUntilDstGap(untilDstGap)
            setApply(true)
            if (draft.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_INTERVAL) setInterval(intervalInput)
            if (draft.end == ScheduleTimingEnd.SCHEDULE_TIMING_END_COUNT) setCount(countInput)
        }
    }

    Sheet({ if (!busy) close() }, dirty = draft.dirty) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Text(copy(UiMessages.scheduleWhen()), Modifier.weight(1f), style = T.s17b, color = pal.ink)
            TextAction(uiText(draft.doneLabel), ::applyNow, enabled = draft.timingDoneEnabled)
        }
        if (draft.showMutation) ScheduleMutationBanner(mutation, ScheduleMutationRef.newBuilder().setFormKey(formKey).build(), onEvent, Modifier.fillMaxWidth())
        SegPick(listOf(copy(UiMessages.scheduleOnceSchedules()), copy(UiMessages.scheduleDaily()), copy(UiMessages.scheduleWeeklyOn()), copy(UiMessages.scheduleEvery())),
            kindSegs.indexOf(draft.kind), sheetEnabled) { idx -> update { setKind(kindSegs[idx]) } }
        if (draft.timingError.isCoreTextNotEmpty()) Notice(uiText(draft.timingError), tone = NoticeTone.ERROR)
        if (draft.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE) {
            ScheduleSetting(copy(UiMessages.scheduleAndroidDate()), displayedOnceDate, sheetEnabled) {
                pickDate(displayedOnceDate) { d ->
                    atDirty = true
                    update {
                        setDate(d)
                        if (displayedOnceTime.isNotEmpty()) setTime(displayedOnceTime)
                    }
                }
            }
        }
        if (draft.kind != ScheduleTimingKind.SCHEDULE_TIMING_KIND_INTERVAL) {
            ScheduleSetting(copy(UiMessages.scheduleTime()), displayedOnceTime, sheetEnabled) {
                val t = runCatching { LocalTime.parse(displayedOnceTime) }.getOrElse { LocalTime.of(8, 0) }
                android.app.TimePickerDialog(context, { _, h, m ->
                    val nextTime = "%02d:%02d".format(h, m)
                    if (draft.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE) {
                        atDirty = true
                        update {
                            if (displayedOnceDate.isNotEmpty()) setDate(displayedOnceDate)
                            setTime(nextTime)
                        }
                    } else {
                        update { setTime(nextTime) }
                    }
                }, t.hour, t.minute, true).show()
            }
        } else {
            FieldLabel(copy(UiMessages.scheduleAndroidInterval()))
            InputField(intervalInput, { if (sheetEnabled) { intervalInput = it; update { setInterval(it) } } }, copy(UiMessages.scheduleAndroidPositiveInteger()))
            val unitItems = listOf(copy(UiMessages.scheduleAndroidMinutes()), copy(UiMessages.scheduleAndroidHours()), copy(UiMessages.scheduleAndroidDays()), copy(UiMessages.scheduleAndroidSeconds()))
            GRowSeg(copy(UiMessages.scheduleAndroidUnit()), unitItems, enabled = sheetEnabled) {
                SegPick(unitItems, unitSegs.indexOf(draft.unit).coerceAtLeast(0), sheetEnabled) { idx -> update { setUnit(unitSegs[idx]) } }
            }
        }
        if (draft.showJitter && selectedJitter != null) {
            ScheduleSetting(uiText(draft.jitterLabel), uiText(selectedJitter.label), sheetEnabled) { pickingJitter = true }
            if (draft.jitterHint.isCoreTextNotEmpty()) Hint(uiText(draft.jitterHint))
        }
        if (draft.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_DAILY) {
            ToggleRow(copy(UiMessages.scheduleWeekdaysOnly()), copy(UiMessages.scheduleAndroidMondayToFriday()), draft.workdays, sheetEnabled) {
                update { setWorkdays(it) }
            }
        }
        if (draft.kind == ScheduleTimingKind.SCHEDULE_TIMING_KIND_WEEKLY) {
            val days = draft.weekdaysList.toSet()
            val dayLabels = listOf(copy(UiMessages.scheduleMon()), copy(UiMessages.scheduleTue()), copy(UiMessages.scheduleWed()),
                copy(UiMessages.scheduleThu()), copy(UiMessages.scheduleFri()), copy(UiMessages.scheduleSat()), copy(UiMessages.scheduleSun()))
            Row(Modifier.fillMaxWidth().clip(Radii.R14).background(pal.soft).padding(2.dp), horizontalArrangement = Arrangement.spacedBy(2.dp)) {
                (1..7).forEach { day ->
                    val selected = day in days
                    Box(
                        Modifier.weight(1f).heightIn(min = 44.dp).clip(Radii.R14)
                            .background(if (selected) pal.segOn else Color.Transparent)
                            .toggleable(selected, sheetEnabled, Role.Checkbox) {
                                update { setReplaceWeekdays(true).addAllWeekdays((if (selected) days - day else days + day).sorted()) }
                            },
                        contentAlignment = Alignment.Center,
                    ) { Text(dayLabels[day - 1], style = if (selected) T.s13b else T.s13, color = if (selected) pal.ink else pal.ink2) }
                }
            }
        }
        if (draft.kind != ScheduleTimingKind.SCHEDULE_TIMING_KIND_ONCE) {
            val endItems = listOf(copy(UiMessages.scheduleNever()), copy(UiMessages.scheduleAfterARunCount()), copy(UiMessages.scheduleEndDate()))
            GRowSeg(copy(UiMessages.sessionEnd()), endItems, enabled = sheetEnabled) {
                SegPick(endItems, endSegs.indexOf(draft.end).coerceAtLeast(0), sheetEnabled) { idx -> update { setEnd(endSegs[idx]) } }
            }
            if (draft.end == ScheduleTimingEnd.SCHEDULE_TIMING_END_COUNT) {
                InputField(countInput, { if (sheetEnabled) { countInput = it; update { setCount(it) } } }, copy(UiMessages.scheduleAndroidAutomaticRunCount()))
            }
            if (draft.end == ScheduleTimingEnd.SCHEDULE_TIMING_END_DATE) {
                ScheduleSetting(copy(UiMessages.scheduleAndroidEndDate()), displayedUntilDate, sheetEnabled) {
                    pickDate(displayedUntilDate) { d ->
                        untilDirty = true
                        val res = ScheduleZones.resolveWall(d, draft.untilDefaultTime, draft.untilDefaultSecond, effectiveZone)
                        update {
                            setUntilDate(d)
                            setUntilMs(res.ms ?: 0L)
                        }
                    }
                }
            }
        }
        if (draft.showTimezone) {
            FieldLabel(copy(UiMessages.scheduleTimeZone()))
            InputField(zoneInput, { if (sheetEnabled) changeZone(it) }, copy(UiMessages.scheduleAndroidForExampleAsiaShanghai()))
        }
        if (draft.showIntervalHint && draft.intervalHint.isCoreTextNotEmpty()) {
            Hint(uiText(draft.intervalHint))
        }
    }
    if (pickingJitter && draft.showJitter && draft.jitterOptionsCount > 0) {
        Sheet({ pickingJitter = false }) {
            SheetHead(uiText(draft.jitterLabel), copy(UiMessages.commonCancel()), { pickingJitter = false })
            SheetList(Modifier.selectableGroup()) {
                draft.jitterOptionsList.forEachIndexed { idx, opt ->
                    ListItem(
                        uiText(opt.label),
                        checked = opt.selected,
                        enabled = sheetEnabled,
                        last = idx == draft.jitterOptionsCount - 1,
                        onClick = {
                            update { setJitterMinutes(opt.minutes) }
                            pickingJitter = false
                        },
                    )
                }
            }
        }
    }
}

@Composable
fun SessionScheduleStrip(sid: String, modifier: Modifier = Modifier) {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val strip by remember(remote, sid) { remote.coreHost.watchScheduleSessionStrip(sid) }.collectAsState(initial = ScheduleSessionStripViewModel.getDefaultInstance())
    SessionScheduleStripContent(strip, modifier) { m, id -> nav.task(m, id) }
}

@Composable
internal fun SessionScheduleStripContent(vm: ScheduleSessionStripViewModel, modifier: Modifier = Modifier, onOpenTask: (String, String) -> Unit = { _, _ -> }) {
    val copy = uiText()
    if (!vm.visible || vm.tasksCount == 0) return
    val tasks = vm.tasksList
    var choosing by remember { mutableStateOf(false) }
    if (choosing) Sheet({ choosing = false }) {
        SheetHead(copy(UiMessages.queueAndroidScheduled()), copy(UiMessages.commonCancel()), { choosing = false })
        tasks.forEach { t -> GRow(t.title, onClick = { choosing = false; onOpenTask(t.machineId, t.taskId) }, chevron = true, singleLineValue = true) }
    }
    Strip(Lucide.Clock, uiText(vm.summaryText), modifier, action = copy(UiMessages.scheduleManage()), onClick = {
        if (tasks.size == 1) tasks.first().let { onOpenTask(it.machineId, it.taskId) } else choosing = true
    })
}
