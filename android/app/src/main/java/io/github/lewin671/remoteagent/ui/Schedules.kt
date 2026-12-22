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
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.view.WindowCompat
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

/** 定时 (design-system §6 定时任务): renders Core's [SchedulesViewModel] directly. */
@Composable
fun SchedulesScreen() {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val connView by remote.coreHost.connectionView.collectAsState()
    val vm by remote.schedulesView.collectAsState()
    val prefs = LocalContext.current.let {
        remember(it) { it.getSharedPreferences("schedule-display", Context.MODE_PRIVATE) }
    }
    LaunchedEffect(remote) {
        if (prefs.contains("ended-open")) {
            val saved = prefs.getBoolean("ended-open", false)
            if (saved != vm.endedExpanded) remote.coreHost.sendSchedules {
                setScheduleToggleEnded(ScheduleBoolAction.newBuilder().setValue(saved))
            }
        }
    }
    LifecycleStartEffect(remote) {
        remote.coreHost.openScheduleList(true)
        onStopOrDispose { remote.coreHost.openScheduleList(false) }
    }
    SchedulesScreenContent(
        vm = vm,
        bottom = {
            ShellBottom(ShellTab.SCHEDULES, uiText(UiMessages.homeNewSchedule()), Lucide.Plus, vm.canCreate) {
                nav.newTask("")
            }
        },
        connBanner = { if (!vm.initialLoaded) ConnStrip(connView) },
        onEvent = { block ->
            val ev = ScheduleEvent.newBuilder().apply(block).build()
            if (ev.hasScheduleToggleEnded()) prefs.edit().putBoolean("ended-open", ev.scheduleToggleEnded.value).apply()
            remote.coreHost.dispatch(CoreEvent.newBuilder().setSchedules(ev).build())
        },
        onOpenTask = { item ->
            remote.coreHost.selectScheduleTask(item.machineId, item.taskId)
            nav.task(item.machineId, item.taskId)
        },
    )
}

@Composable
internal fun SchedulesScreenContent(
    vm: SchedulesViewModel,
    bottom: @Composable () -> Unit = {},
    connBanner: @Composable () -> Unit = {},
    onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit = {},
    onOpenTask: (ScheduleTaskItemView) -> Unit = {},
) {
    val copy = uiText()
    val headline = vm.headline
    val attention = vm.attention14List
    val fresh = vm.freshList
    val others = vm.othersList
    val ended = vm.endedList

    fun markRead(item: ScheduleTaskItemView) = onEvent {
        setScheduleMarkRead(
            ScheduleMarkReadAction.newBuilder().addTasks(
                ScheduleTaskRef.newBuilder().setMachineId(item.machineId).setTaskId(item.taskId),
            ),
        )
    }

    fun markUnread(item: ScheduleTaskItemView) = onEvent {
        setScheduleMarkUnread(
            ScheduleTaskBoolAction.newBuilder().setMachineId(item.machineId).setTaskId(item.taskId).setValue(true),
        )
    }

    fun toggleMark(item: ScheduleTaskItemView) = if (item.actions.canMarkRead) markRead(item) else markUnread(item)

    ShellPage(Modifier.fillMaxSize(), bottom = bottom) {
        LazyColumn(Modifier.fillMaxSize().readableColumn(), contentPadding = shellPadding(top = false)) {
            item("headline") {
                Text(
                    buildAnnotatedString {
                        if (headline.kind == ScheduleHeadlineKind.SCHEDULE_HEADLINE_KIND_STOPPED && headline.highlightCount > 0) {
                            val tpl = copy(UiMessages.scheduleStoppedCount(headline.highlightCount, "\uFFFC"))
                            append(tpl.substringBefore('\uFFFC'))
                            withStyle(SpanStyle(color = pal.orange)) { append(headline.highlightCount.toString()) }
                            append(tpl.substringAfter('\uFFFC'))
                        } else {
                            append(uiText(headline.title))
                        }
                    },
                    style = T.title, color = pal.ink,
                    modifier = Modifier.padding(start = 24.dp, end = 24.dp, top = 20.dp),
                )
                if (headline.sub.isCoreTextNotEmpty()) {
                    Text(uiText(headline.sub), style = T.s17, color = pal.ink2, modifier = Modifier.padding(start = 24.dp, end = 24.dp, top = 7.dp))
                }
                Column(Modifier.padding(start = 16.dp, end = 16.dp, top = 10.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    connBanner()
                    if (vm.unsupportedNotice.isCoreTextNotEmpty()) Notice(uiText(vm.unsupportedNotice))
                    if (vm.offlineNotice.isCoreTextNotEmpty()) Notice(uiText(vm.offlineNotice))
                    vm.machineErrorsList.forEach { err ->
                        Notice(
                            uiText(err.error),
                            action = if (err.canRetry) copy(UiMessages.commonRetry()) else null,
                            onAction = { onEvent { setScheduleRefresh(ScheduleStringAction.newBuilder().setValue(err.machineId)) } },
                        )
                    }
                }
                if (vm.showEmptyHint && vm.emptyHint.isCoreTextNotEmpty()) {
                    Text(uiText(vm.emptyHint), style = T.s17, color = pal.ink2, modifier = Modifier.padding(start = 24.dp, end = 24.dp, top = 16.dp))
                }
            }
            items(attention, key = { schedItemKey("stop", it) }) { item ->
                ScheduleCard(item, warn = true, onMark = { toggleMark(item) }) { onOpenTask(item) }
            }
            if (fresh.isNotEmpty()) {
                item("fresh") {
                    ScheduleSection(
                        copy(UiMessages.scheduleNewResultsSchedules()),
                        if (vm.canMarkAllRead) copy(UiMessages.scheduleMarkAllAsRead()) else null,
                    ) { onEvent { setScheduleMarkRead(ScheduleMarkReadAction.newBuilder().setAllFresh(true)) } }
                }
            }
            items(fresh, key = { schedItemKey("new", it) }) { item ->
                ScheduleCard(item, warn = false, onMark = { markRead(item) }) { onOpenTask(item) }
            }
            if (others.isNotEmpty()) item("others") { ScheduleSection(uiText(vm.othersSectionTitle)) }
            items(others, key = { schedItemKey("o", it) }) { item ->
                TaskRow(item, last = item == others.last(), onMark = { toggleMark(item) }) { onOpenTask(item) }
            }
            if (vm.totalEnded > 0 || ended.isNotEmpty()) {
                item("ended") {
                    Row(
                        Modifier.fillMaxWidth().heightIn(min = 44.dp).clickable {
                            onEvent { setScheduleToggleEnded(ScheduleBoolAction.newBuilder().setValue(!vm.endedExpanded)) }
                        }.padding(horizontal = 24.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) { ArrowText(uiText(vm.endedLabel), pal.ink2, T.s15, down = !vm.endedExpanded, up = vm.endedExpanded) }
                }
                if (vm.endedExpanded) {
                    items(ended, key = { schedItemKey("end", it) }) { item ->
                        TaskRow(item, last = item == ended.last(), onMark = { toggleMark(item) }) { onOpenTask(item) }
                    }
                }
            }
        }
    }
}

@Composable
private fun ScheduleSection(text: String, action: String? = null, onAction: () -> Unit = {}) {
    Row(Modifier.fillMaxWidth().padding(start = 24.dp, end = 12.dp, top = 22.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(text, style = T.s15b, color = pal.ink, modifier = Modifier.weight(1f))
        if (action != null) TextAction(action, onAction, style = T.s15, alignment = Alignment.Center, modifier = Modifier.padding(horizontal = 12.dp))
    }
}

@Composable
internal fun ScheduleCard(item: ScheduleTaskItemView, warn: Boolean, onMark: () -> Unit, onClick: () -> Unit) {
    val copy = uiText()
    val p = pal
    SwipeToMark(item.actions.canMarkRead || item.actions.canMarkUnread, item.actions.canMarkRead, onMark, onClick,
        Modifier.padding(start = 16.dp, end = 16.dp, top = 12.dp).clip(Radii.R28)) {
        Column(Modifier.fillMaxWidth().background(p.gbg).padding(18.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                ScheduleResultDot(if (warn) p.orange else p.blue, if (warn) copy(UiMessages.scheduleNeedsYourAttention()) else copy(UiMessages.scheduleAndroidNewResult()))
                Text(item.title, Modifier.weight(1f), style = T.s15b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                Text(uiText(item.timeText), style = T.s13, color = p.ink2, maxLines = 1)
            }
            if (warn && item.attentionLead.isCoreTextNotEmpty()) {
                Text(
                    buildAnnotatedString {
                        withStyle(SpanStyle(color = p.orangeInk, fontWeight = T.s15b.fontWeight)) { append(uiText(item.attentionLead)) }
                        append(uiText(item.attentionReason))
                    },
                    style = T.s15, color = p.ink2, maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(top = 10.dp),
                )
            } else {
                Text(
                    uiText(item.preview),
                    style = if (warn) T.s15 else T.s17.copy(lineHeight = 25.5.sp),
                    color = if (warn) p.ink2 else p.ink,
                    maxLines = if (warn) 2 else 4, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(top = 10.dp),
                )
            }
            Row(Modifier.padding(top = 12.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                Text(uiText(item.metadata), style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                ArrowText(if (warn) copy(UiMessages.scheduleTakeAction()) else copy(UiMessages.scheduleReadFullText()), p.blue, T.s15)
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
            Row(Modifier.matchParentSize().background(pal.blue).padding(end = 16.dp), Arrangement.End, Alignment.CenterVertically) {
                Row(
                    Modifier.width(72.dp).fillMaxHeight().clickable { offset = 0f; onMark() },
                    Arrangement.Center, Alignment.CenterVertically,
                ) {
                    if (markAsRead) { Ic(Lucide.Check, 16.dp, Color.White); Spacer(Modifier.width(4.dp)) }
                    Text(if (markAsRead) copy(UiMessages.scheduleAndroidRead()) else copy(UiMessages.scheduleAndroidUnread()), style = T.s15b, color = Color.White)
                }
            }
        }
        Box(
            Modifier.offset { IntOffset(offset.roundToInt(), 0) }.fillMaxWidth().background(pal.paper)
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
internal fun TaskRow(item: ScheduleTaskItemView, last: Boolean = false, onMark: () -> Unit = {}, onClick: () -> Unit) {
    val copy = uiText()
    val p = pal
    val attention = item.group == ScheduleDisplayGroup.SCHEDULE_DISPLAY_GROUP_ATTENTION
    SwipeToMark(item.actions.canMarkRead || item.actions.canMarkUnread, item.actions.canMarkRead, onMark, onClick) {
        Row(Modifier.fillMaxWidth().padding(start = 24.dp), verticalAlignment = Alignment.Top) {
            if (attention || item.hasUnread) {
                Box(Modifier.width(26.dp).padding(top = 20.dp)) {
                    ScheduleResultDot(if (attention) p.orange else p.blue, if (attention) copy(UiMessages.scheduleNeedsYourAttention()) else copy(UiMessages.scheduleAndroidNewResult0653C4()))
                }
            }
            Column(Modifier.weight(1f).then(if (last) Modifier else Modifier.bottomLine(p.sep)).padding(end = 24.dp, top = 13.dp, bottom = 13.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(item.title, Modifier.weight(1f), style = T.s17b, color = if (item.paused) p.ink3 else p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Text(uiText(item.timeText), style = T.s13, color = p.ink2, maxLines = 1)
                }
                val preview = uiText(item.preview)
                if (preview.isNotEmpty()) Text(preview, Modifier.padding(top = 2.dp), style = T.s15, color = p.ink2, maxLines = 2, overflow = TextOverflow.Ellipsis)
                Row(Modifier.padding(top = 3.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    if (item.inProgress) {
                        Spinner(p.ink2, size = 12.dp)
                        Text(copy(UiMessages.scheduleAndroidRunningLabel()), style = T.s13, color = p.ink2)
                    }
                    Text(uiText(item.metadata), style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
        }
    }
}

@Composable
internal fun ScheduleResultDot(color: Color = pal.blue, description: String? = null) {
    val label = description ?: uiText(UiMessages.scheduleUnreadOnEntry())
    Box(Modifier.size(8.dp).background(color, CircleShape).semantics { contentDescription = label })
}

@Composable
fun ScheduleDetailScreen(machine: String, id: String) {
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
    GroupedSurface { ScheduleDetailScreenContent(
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
    ) }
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
) {
    val copy = uiText()
    var menu by remember { mutableStateOf(false) }
    var deleting by remember { mutableStateOf(false) }
    val taskRef = ScheduleTaskRef.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId)
    fun operate(op: ScheduleOperationKind) = onEvent {
        setScheduleOperate(ScheduleOperateAction.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId).setOperation(op))
    }

    Column(Modifier.fillMaxSize().background(pal.paper)) {
        PageBar(if (vm.found) vm.title else copy(UiMessages.queueAndroidScheduled()), onBack, if (vm.found) uiText(vm.subtitle) else "", if (vm.found) ({ menu = true }) else null)
        connBanner()
        if (!vm.found) {
            Notice(
                uiText(vm.notFoundText).ifEmpty {
                    if (vm.loading) copy(UiMessages.scheduleReadingTasks())
                    else copy(UiMessages.scheduleAndroidTaskNotFoundItMayHaveBeenDeletedOnAnother())
                },
                action = if (vm.canRetryMachineList) copy(UiMessages.commonRetry()) else null,
                onAction = if (vm.canRetryMachineList) ({ onEvent { setScheduleRefresh(ScheduleStringAction.newBuilder().setValue(vm.machineId)) } }) else null,
            )
            return@Column
        }
        Column(Modifier.weight(1f).fillMaxWidth().readableColumn().verticalScrollFaded()) {
            if (vm.machineError.isCoreTextNotEmpty()) {
                Notice(
                    uiText(vm.machineError),
                    tone = NoticeTone.WARN,
                    action = if (vm.canRetryMachineList) copy(UiMessages.commonRetry()) else null,
                    onAction = { onEvent { setScheduleRefresh(ScheduleStringAction.newBuilder().setValue(vm.machineId)) } },
                )
            }
            ScheduleMutationBanner(vm.mutation, ScheduleMutationRef.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId).build(), onEvent, Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
            if (vm.attention.show) {
                val enableCli = vm.attention.showEnableCliAction && vm.machineId.isNotEmpty()
                // 恢复/立即运行 is the one small pill the card carries; 启用 CLI only shows when there is
                // no such action to take over its spot.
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
                    TextAction(copy(UiMessages.scheduleEnableCli()), { onOpenMachineSettings(vm.machineId, vm.attention.disabledAgent) },
                        Modifier.padding(horizontal = 16.dp), style = T.s13)
                }
            }
            if (vm.resultCard.hasResult && vm.resultCard.hasNewerResult) {
                TextAction(copy(UiMessages.scheduleAndroidNewResult0653C4()), { onEvent { setScheduleDetailShowLatestResult(taskRef) } },
                    Modifier.fillMaxWidth().padding(horizontal = 16.dp), style = T.s13)
            }
            if (vm.activeRun.hasActive) {
                Card(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                    Row(Modifier.fillMaxWidth().padding(start = 14.dp, end = 6.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        Mark(Lucide.LoaderCircle, pal.blue, 14.dp)
                        Text(uiText(vm.activeRun.statusText), Modifier.weight(1f), style = T.s13, color = pal.blue)
                        if (vm.activeRun.canOpenSession && vm.activeRun.sessionId.isNotEmpty()) {
                            TextAction(copy(UiMessages.scheduleConversation()), { onOpenSession(vm.activeRun.sessionId, vm.activeRun.firstSeq) }, style = T.s13, arrow = true)
                        }
                    }
                }
            }
            if (vm.resultCard.hasResult) ScheduleLatestResult(vm.resultCard) { onOpenSession(vm.resultCard.sessionId, vm.resultCard.firstSeq) }
            if (vm.earlierGroupsList.isNotEmpty()) {
                Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp).heightIn(min = 44.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(copy(UiMessages.scheduleEarlier()), Modifier.weight(1f), style = T.s13b, color = pal.ink2)
                    Text(uiText(vm.earlierCountText), style = T.s13, color = pal.ink2)
                }
                Card(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                    Column {
                        vm.earlierGroupsList.forEach { group ->
                            ScheduleRunGroup(
                                group,
                                onToggleQuiet = { onEvent { setScheduleDetailToggleQuietGroup(ScheduleTaskStringAction.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId).setValue(group.groupKey)) } },
                                openRun = { run -> onEvent { setScheduleDetailOpenRun(ScheduleTaskStringAction.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId).setValue(run.runId)) } },
                            )
                        }
                        if (vm.hasMoreEarlierRuns) TextAction(uiText(vm.viewAllText), { onEvent { setScheduleDetailShowAllRuns(ScheduleTaskBoolAction.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId).setValue(true)) } }, Modifier.fillMaxWidth())
                    }
                }
            } else if (vm.emptyHistory && vm.emptyHistoryText.isCoreTextNotEmpty()) {
                Hint(uiText(vm.emptyHistoryText))
            }
            Card(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                Column(Modifier.padding(horizontal = 14.dp, vertical = 12.dp)) {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Text(copy(UiMessages.scheduleWhatShouldTheAgentDo()), Modifier.weight(1f), style = T.s13, color = pal.ink2)
                        TextAction(copy(UiMessages.toolsAndroidEdit()), { onOpenEdit(ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_MESSAGE) }, enabled = vm.actions.canEditDefinition, style = T.s13)
                    }
                    ScheduleDescription(vm.message, Modifier.padding(top = 4.dp))
                }
            }
            Label(copy(UiMessages.commonSettings()))
            Card(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                Column {
                    ScheduleSetting(copy(UiMessages.scheduleWhen()), uiText(vm.timingText), vm.actions.canEditDefinition) { onOpenEdit(ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_TIMING) }
                    ToggleRow(copy(UiMessages.scheduleNotifyOnCompletion()), "", vm.notifyOnFinish, vm.actions.canToggleNotify) { on ->
                        onEvent { setScheduleSetNotify(ScheduleTaskBoolAction.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId).setValue(on)) }
                    }
                    if (vm.hasLimits && vm.limitsText.isCoreTextNotEmpty()) {
                        ScheduleSetting(copy(UiMessages.sessionEnd()), uiText(vm.limitsText), vm.actions.canEditDefinition) { onOpenEdit(ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_TIMING) }
                    }
                    val resume = vm.targetType == ScheduleTargetType.SCHEDULE_TARGET_TYPE_RESUME_SESSION
                    ScheduleSetting(uiText(vm.targetLabel), uiText(vm.targetValue), if (resume) vm.canOpenTargetSession else vm.actions.canEditDefinition) {
                        if (resume) onOpenTargetSession(vm.targetSessionId) else onOpenEdit(ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_TARGET)
                    }
                    Box(Modifier.bottomLine(pal.sep)) {
                        GRow(copy(UiMessages.newSessionPermissions()), uiText(vm.permissionsText),
                            onClick = if (vm.canEditPermissions) ({ onOpenEdit(ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_MODE) }) else null,
                            chevron = vm.canEditPermissions, enabled = vm.canEditPermissions,
                            valueColor = if (vm.permissionsIsDanger) pal.red else null, singleLineValue = true)
                    }
                    ScheduleSetting(copy(UiMessages.scheduleTaskName()), vm.taskName, vm.actions.canRename) {
                        onOpenEdit(ScheduleFormMode.SCHEDULE_FORM_MODE_EDIT_RENAME)
                    }
                }
            }
            Hint(uiText(vm.creationFooter))
            if (vm.readOnlyNotice.isCoreTextNotEmpty()) Hint(uiText(vm.readOnlyNotice), Modifier.padding(bottom = 8.dp))
            if (vm.runOnceFooter.isCoreTextNotEmpty()) Hint(uiText(vm.runOnceFooter), Modifier.padding(bottom = 8.dp))
            if (vm.takeover.hasTakeover) {
                val lbl = uiText(vm.takeover.label)
                if (vm.takeover.sessionId.isNotEmpty()) TextAction(lbl, { onOpenTargetSession(vm.takeover.sessionId) }, Modifier.padding(horizontal = 16.dp), style = T.s13)
                else Hint(lbl, Modifier.padding(bottom = 8.dp))
            }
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
    Card(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 8.dp)) {
            Row(Modifier.fillMaxWidth().heightIn(min = 44.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                if (card.unreadOnEntry) ScheduleResultDot()
                Text(uiText(card.timeText), Modifier.weight(1f), style = T.s12, color = pal.ink2)
                if (card.showConversationAction && card.sessionId.isNotEmpty()) TextAction(copy(UiMessages.scheduleConversation()), open, style = T.s13, arrow = true)
            }
            if (card.resultTitle.isNotBlank()) Text(card.resultTitle, style = T.s15b, color = pal.ink, modifier = Modifier.padding(bottom = 8.dp))
            if (card.resultLoading) {
                Row(
                    Modifier.fillMaxWidth().padding(vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Spinner(pal.ink2, size = 14.dp)
                    Text(copy(UiMessages.scheduleReadingTasks()), style = T.s13, color = pal.ink2)
                }
            } else if (card.markdownBody.isNotBlank()) {
                ScheduleResultMarkdown(rememberResolvedMarkdown(card.markdownDocument, card.hasMarkdownDocument(), card.markdownBody))
            } else {
                val fallback = uiText(card.fallbackReasonText)
                if (fallback.isNotBlank()) ScheduleResultMarkdown(remember(fallback) { plainMarkdownDocument(fallback) })
            }
        }
    }
}

/**
 * A stopped task's orange card (design-system §6 提示条): the message at the
 * left; [action] a small ink pill at the right, not a button of its own
 * width, so the card stays one piece.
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
    Row(
        Modifier.padding(start = 16.dp, end = 16.dp, top = 8.dp).then(modifier)
            .fillMaxWidth().clip(Radii.R18).background(p.orangeSoft)
            .padding(start = 14.dp, end = if (action != null) 8.dp else 14.dp, top = 10.dp, bottom = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Text(text, style = T.s13, color = p.orangeInk, modifier = Modifier.weight(1f))
        if (action != null) PillButton(action, { onAction?.invoke() }, kind = ButtonKind.INK, small = true, enabled = actionEnabled)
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
            Text(if (expanded) copy(UiMessages.markdownCollapse()) else copy(UiMessages.markdownExpand()), style = T.s13b, color = pal.blue)
            Ic(if (expanded) Lucide.ChevronUp else Lucide.ChevronDown, 14.dp, pal.blue)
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
            textStyle = T.s15.copy(color = pal.ink), cursorBrush = SolidColor(pal.blue), singleLine = true,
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
        val view = LocalView.current
        val light = pal.ink.luminance() < .5f
        SideEffect {
            (view.parent as? DialogWindowProvider)?.window?.let { w ->
                WindowCompat.getInsetsController(w, view).apply { isAppearanceLightStatusBars = light; isAppearanceLightNavigationBars = light }
            }
        }
        BackHandler { if (!busy) cancel() }
        Column(Modifier.fillMaxSize().background(pal.paper).safeDrawingPadding().imePadding()) {
            Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                TextAction(copy(UiMessages.commonCancel()), ::cancel, enabled = !busy)
                Text(copy(UiMessages.scheduleWhatShouldTheAgentDo()), Modifier.weight(1f), style = T.s15b, color = pal.ink, textAlign = TextAlign.Center)
                TextAction(uiText(vm.submitLabel),
                    { onEvent { setScheduleFormSubmit(ScheduleFormBoolAction.newBuilder().setFormKey(vm.formKey).setValue(false)) } },
                    enabled = vm.canSubmit)
            }
            ScheduleMutationBanner(vm.mutation, ScheduleMutationRef.newBuilder().setFormKey(vm.formKey).build(), onEvent, Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
            BasicTextField(text, { text = it; onEvent { setScheduleFormSetMessage(ScheduleFormStringAction.newBuilder().setFormKey(vm.formKey).setValue(it)) } },
                Modifier.weight(1f).fillMaxWidth().padding(16.dp), textStyle = T.s15.copy(color = pal.ink), cursorBrush = SolidColor(pal.blue), readOnly = busy || !vm.editable)
            if (vm.messageTooLong && vm.messageError.isCoreTextNotEmpty()) Hint(uiText(vm.messageError), Modifier.padding(vertical = 16.dp), inset = 16.dp)
        }
        if (discard) Alert(copy(UiMessages.scheduleDiscardChanges()), copy(UiMessages.scheduleAndroidChangesHaveNotBeenSaved()),
            copy(UiMessages.newSessionAndroidAbandon()), danger = true, onDismiss = { discard = false }) { discard = false; close() }
    }
}

@Composable
internal fun ScheduleRunGroup(group: ScheduleHistoryGroupView, onToggleQuiet: () -> Unit, openRun: (ScheduleRunRowView) -> Unit) {
    if (group.foldedQuiet && group.runsCount > 1) {
        // One row, one thing: title and its summary line stack in the same column the other runs'
        // text sits in, with no line splitting them in two.
        Row(
            Modifier.fillMaxWidth().heightIn(min = 44.dp).clickable(onClick = onToggleQuiet)
                .bottomLine(pal.sep).padding(horizontal = 14.dp, vertical = 12.dp),
            verticalAlignment = Alignment.Top,
        ) {
            Box(Modifier.width(22.dp))
            Column(Modifier.weight(1f)) {
                Text(uiText(group.foldedTitle), style = T.s15, color = pal.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (group.foldedSummary.isCoreTextNotEmpty()) {
                    Text(uiText(group.foldedSummary), style = T.s13, color = pal.ink2, maxLines = 2, overflow = TextOverflow.Ellipsis)
                }
            }
            Ic(if (group.expanded) Lucide.ChevronUp else Lucide.ChevronDown, 16.dp, pal.ink2, modifier = Modifier.padding(top = 3.dp))
        }
        if (!group.expanded) return
    }
    group.runsList.forEach { run ->
        val canOpen = run.canOpenSession && run.sessionId.isNotEmpty()
        Row(
            Modifier.fillMaxWidth().heightIn(min = 44.dp).then(if (canOpen) Modifier.clickable { openRun(run) } else Modifier)
                .bottomLine(pal.sep).padding(horizontal = 14.dp, vertical = 12.dp),
            verticalAlignment = Alignment.Top,
        ) {
            Box(Modifier.width(22.dp).padding(top = 5.dp), contentAlignment = Alignment.TopCenter) { if (run.unreadOnEntry) ScheduleResultDot() }
            Column(Modifier.weight(1f)) {
                Text(uiText(run.timeText), style = T.s13, color = pal.ink2)
                Text(uiText(run.summaryText), style = T.s15, color = pal.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
            }
            if (canOpen) Ic(Lucide.ChevronRight, 16.dp, pal.ink3)
        }
    }
}

/**
 * A text field of the new-task/new-schedule form (design-system §6): one white card, radius 18,
 * a 13 ink2 caption at its own top, the text right under it; not [FieldBox]'s fill on the page's
 * own grey, which would read as two greys stacked.
 */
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
    Column(Modifier.fillMaxWidth().padding(bottom = 12.dp).clip(Radii.R18).background(p.gbg).padding(start = 14.dp, end = 14.dp, top = 12.dp, bottom = 12.dp)) {
        Text(label, style = T.s13, color = p.ink2)
        BasicTextField(
            value,
            onValue,
            Modifier.fillMaxWidth().heightIn(min = 44.dp).padding(top = 4.dp).semantics { contentDescription = label },
            textStyle = T.s17.copy(color = p.ink),
            cursorBrush = SolidColor(p.blue),
            maxLines = if (singleLine) 1 else maxLines,
            singleLine = singleLine,
            readOnly = !editable,
            decorationBox = { inner ->
                Box {
                    if (value.isEmpty()) Text(placeholder, style = T.s17, color = p.ink3)
                    inner()
                }
            },
        )
    }
}

@Composable
fun ScheduleSetting(label: String, value: String, enabled: Boolean = true, valueColor: Color? = null, onClick: () -> Unit) {
    Box(Modifier.bottomLine(pal.sep)) { GRow(label, value, onClick = onClick, chevron = enabled, enabled = enabled, valueColor = valueColor, singleLineValue = true) }
}

@Composable
internal fun ScheduleAgentSetting(agents: List<AgentOptionView>, selected: io.github.lewin671.remoteagent.proto.Agent, enabled: Boolean, onSelect: (io.github.lewin671.remoteagent.proto.Agent) -> Unit) {
    if (agents.size < 2) return
    val idx = agents.indexOfFirst { it.agent == selected || it.selected }.coerceAtLeast(0)
    Box(Modifier.bottomLine(pal.sep)) { GRowSeg("CLI", agents.map { it.displayName }, enabled = enabled) { SegPick(agents.map { it.displayName }, idx, enabled) { onSelect(agents[it].agent) } } }
}

private const val SCHEDULE_FORM_PICKER_KEY = "schedule-form"

@Composable
fun NewScheduleScreen(session: String) {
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
        GroupedSurface { ScheduleEditorContent(
            vm, home.sidebarProjects, dirPicker, { ConnBanner(connView) }, ::close,
            { remote.coreHost.openDirPicker(SCHEDULE_FORM_PICKER_KEY, forNewTask = false) }, { remote.coreHost.closeDirPicker(SCHEDULE_FORM_PICKER_KEY) }, remote.coreHost::sendSchedules,
            onSearchProjects = { remote.coreHost.setProjectSearch(it) },
        ) }
    }
    if (session.isEmpty()) content() else Sheet(::close, scroll = false) { Box(Modifier.fillMaxHeight(.9f)) { content() } }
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
) {
    val copy = uiText()
    val current = vm.mode == ScheduleFormMode.SCHEDULE_FORM_MODE_CREATE_FOR_SESSION
    var message by remember(vm.formKey) { mutableStateOf(vm.message) }
    var title by remember(vm.formKey) { mutableStateOf(vm.title) }
    var pickProject by remember { mutableStateOf(false) }
    var pickDirectory by remember { mutableStateOf(false) }
    var settingsFocus by remember { mutableStateOf<ScheduleConfigFocus?>(null) }
    var timeOpen by remember { mutableStateOf(false) }
    var confirmFullAccess by remember { mutableStateOf(false) }

    fun submit() {
        if (!vm.canSubmit) return
        if (vm.requiresFullAccessConfirm) confirmFullAccess = true
        else onEvent { setScheduleFormSubmit(ScheduleFormBoolAction.newBuilder().setFormKey(vm.formKey).setValue(false)) }
    }
    val submitButton = @Composable { PillButton(uiText(vm.submitLabel), ::submit, kind = ButtonKind.INK, small = true, enabled = vm.canSubmit) }

    // A standalone "新定时" page paints its own full-page ground; a session's own sheet already has
    // one (its containerColor), so painting a second, full-size `paper` here would both double the
    // fill and, in the dark theme, mismatch it (GroupedSurface leaves `paper` alone there).
    Column(Modifier.fillMaxSize().then(if (current) Modifier else Modifier.background(pal.paper))) {
        if (current) {
            Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                TextAction(copy(UiMessages.commonCancel()), onClose, style = T.s15)
                Text(
                    copy(UiMessages.scheduleScheduleMessagesToThisConversation()), style = T.s17b, color = pal.ink,
                    maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f).padding(horizontal = 8.dp), textAlign = TextAlign.Center,
                )
                submitButton()
            }
        } else {
            PageBar(copy(UiMessages.homeNewSchedule()), onClose, right = submitButton)
        }
        connBanner()
        val formModifier = Modifier.weight(1f).fillMaxWidth().readableColumn().imePadding().verticalScrollFaded()
        // FormColumn's own 16dp margin is for a standalone page (!current, PageBar above); inside the
        // sheet a session schedules itself in, that margin is already the sheet's own, so a second
        // 16dp here would double it and FormColumn's dark `pal.paper` fill would paint a second,
        // mismatched box inside the sheet's own background — a plain Column, with no fill of its own,
        // leaves both to the sheet.
        val formContent: @Composable ColumnScope.() -> Unit = {
            ScheduleMutationBanner(vm.mutation, ScheduleMutationRef.newBuilder().setFormKey(vm.formKey).build(), onEvent, Modifier.fillMaxWidth())
            vm.noticesList.forEach { n ->
                when (n.severity) {
                    ScheduleFormNoticeSeverity.SCHEDULE_FORM_NOTICE_SEVERITY_ERROR -> Notice(uiText(n.text), tone = NoticeTone.ERROR)
                    ScheduleFormNoticeSeverity.SCHEDULE_FORM_NOTICE_SEVERITY_WARN -> Notice(uiText(n.text), tone = NoticeTone.WARN)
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
            // Group's own 16 margin would double FormColumn's; ScheduleSetting already draws its
            // own line under each row (as the detail page's settings card relies on too), so this
            // wrap only needs the white card, not another divider.
            Column(Modifier.fillMaxWidth().padding(bottom = 12.dp).clip(Radii.R18).background(pal.gbg)) {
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
                            ModelPanelRow(m.displayName.ifEmpty { m.slug }, m.checked, panelEnabled, Modifier.topLine(pal.sep, 18.dp).padding(horizontal = 18.dp), trailingHint = m.trailingHint) { selectModel(model = m.slug) }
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
            if (draft.afterTurnUnselected) -1 else kindSegs.indexOf(draft.kind), sheetEnabled) { idx -> update { setKind(kindSegs[idx]) } }
        if (draft.afterTurnUnselected && draft.afterTurnHint.isCoreTextNotEmpty()) {
            Hint(uiText(draft.afterTurnHint))
        } else {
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
                Row(Modifier.fillMaxWidth().clip(Radii.R14).background(pal.fill2).padding(2.dp), horizontalArrangement = Arrangement.spacedBy(2.dp)) {
                    (1..7).forEach { day ->
                        val selected = day in days
                        Box(
                            Modifier.weight(1f).heightIn(min = 44.dp).clip(Radii.R14)
                                .background(if (selected) (if (pal.dark) Color(0xFF636366) else pal.paper) else Color.Transparent)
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
