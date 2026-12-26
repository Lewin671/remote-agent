package io.github.lewin671.remoteagent.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.requiredHeight
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.appendInlineContent
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.lifecycle.compose.LifecycleStartEffect
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.DirPickerView
import io.github.lewin671.remoteagent.core.proto.ProjectListingView
import io.github.lewin671.remoteagent.core.proto.ScheduleDetailViewModel
import io.github.lewin671.remoteagent.core.proto.ScheduleEvent
import io.github.lewin671.remoteagent.core.proto.ScheduleFormBoolAction
import io.github.lewin671.remoteagent.core.proto.ScheduleFormMode
import io.github.lewin671.remoteagent.core.proto.ScheduleFormStringAction
import io.github.lewin671.remoteagent.core.proto.ScheduleFormViewModel
import io.github.lewin671.remoteagent.core.proto.ScheduleHistoryGroupView
import io.github.lewin671.remoteagent.core.proto.ScheduleMarkReadAction
import io.github.lewin671.remoteagent.core.proto.ScheduleMenuItemKind
import io.github.lewin671.remoteagent.core.proto.ScheduleMutationRef
import io.github.lewin671.remoteagent.core.proto.ScheduleMutationView
import io.github.lewin671.remoteagent.core.proto.ScheduleOperateAction
import io.github.lewin671.remoteagent.core.proto.ScheduleOperationKind
import io.github.lewin671.remoteagent.core.proto.ScheduleResultCardView
import io.github.lewin671.remoteagent.core.proto.ScheduleRunRowView
import io.github.lewin671.remoteagent.core.proto.ScheduleSessionStripViewModel
import io.github.lewin671.remoteagent.core.proto.ScheduleStringAction
import io.github.lewin671.remoteagent.core.proto.ScheduleTargetType
import io.github.lewin671.remoteagent.core.proto.ScheduleTaskBoolAction
import io.github.lewin671.remoteagent.core.proto.ScheduleTaskRef
import io.github.lewin671.remoteagent.core.proto.ScheduleTaskStringAction
import io.github.lewin671.remoteagent.proto.Agent

@Composable
fun ScheduleDetailScreen(machine: String, id: String, embedded: Boolean = false) {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val connView by remote.coreHost.connectionView.collectAsState()
    val vm = rememberCoreScreenView(
        remote.scheduleDetailView,
        ScheduleDetailViewModel.getDefaultInstance(),
        remote,
        machine,
        id,
        matches = { it.machineId == machine && it.taskId == id },
    )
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
        onOpenDirPicker = { remote.coreHost.openDirPicker(SCHEDULE_FORM_PICKER_KEY, machineId = machine) },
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
            if (ag != Agent.AGENT_UNSPECIFIED) nav.deviceForAgent(m, ag)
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
    onOpenMachineSettings: (String, Agent) -> Unit = { _, _ -> },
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
                Text(
                    buildAnnotatedString {
                        append(if (vm.found) vm.title else copy(UiMessages.queueAndroidScheduled()))
                        if (vm.found && vm.repeats) appendInlineContent(REPEAT_INLINE_ID, "↻")
                    },
                    inlineContent = rememberRepeatInlineContent(p.ink2, sizeDp = 15),
                    style = ts(23.sp, FontWeight.Bold, 1.28f),
                    color = p.ink,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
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
        val proseInset = LocalHintInset.current
        Column(
            Modifier
                .weight(1f)
                .fillMaxWidth()
                .readableColumn()
                .verticalScrollFaded(),
        ) {
            if (vm.machineError.isCoreTextNotEmpty()) {
                Notice(
                    uiText(vm.machineError),
                    Modifier.padding(start = 16.dp, end = 16.dp, bottom = 12.dp),
                    tone = NoticeTone.ERROR,
                    action = if (vm.canRetryMachineList) copy(UiMessages.commonRetry()) else null,
                    onAction = { onEvent { setScheduleRefresh(ScheduleStringAction.newBuilder().setValue(vm.machineId)) } },
                )
            }
            if (vm.readOnly && vm.readOnlyNotice.isCoreTextNotEmpty()) Notice(uiText(vm.readOnlyNotice), Modifier.padding(start = 16.dp, end = 16.dp, bottom = 12.dp))
            ScheduleMutationBanner(vm.mutation, ScheduleMutationRef.newBuilder().setMachineId(vm.machineId).setTaskId(vm.taskId).build(), onEvent, Modifier.padding(start = 16.dp, end = 16.dp, bottom = 12.dp))
            if (vm.attention.show) {
                val recover = vm.attention.showPrimaryAction
                val enableCli = copy(UiMessages.scheduleEnableCli()).takeIf { vm.attention.showEnableCliAction }
                val openCli = { onOpenMachineSettings(vm.machineId, vm.attention.disabledAgent) }
                ScheduleAttentionBanner(
                    uiText(vm.attention.message),
                    action = if (recover) uiText(vm.attention.primaryActionLabel) else enableCli,
                    onAction = if (recover) ({ operate(ScheduleOperationKind.SCHEDULE_OPERATION_KIND_RECOVER) }) else openCli,
                    actionEnabled = !recover || vm.attention.primaryActionEnabled,
                    second = enableCli.takeIf { recover },
                    onSecond = openCli,
                )
            }
            if (vm.activeRun.hasActive) {
                Column(
                    Modifier
                        .fillMaxWidth()
                        .padding(start = 16.dp, end = 16.dp, bottom = 12.dp)
                        .clip(cardShape)
                        .background(p.groupSurface())
                        .rim(p.dark, cardShape)
                        .padding(horizontal = 16.dp, vertical = 14.dp),
                ) {
                    Row(Modifier.fillMaxWidth().heightIn(min = 24.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        StatusMark(if (vm.activeRun.waiting) MarkKind.WAITING else MarkKind.RUNNING, size = 8.dp)
                        Text(uiText(vm.activeRun.statusText), Modifier.weight(1f), style = if (wide) T.s13 else T.s14, color = p.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
                        if (vm.activeRun.canOpenSession && vm.activeRun.sessionId.isNotEmpty()) {
                            ScheduleConversationLink { onOpenSession(vm.activeRun.sessionId, vm.activeRun.firstSeq) }
                        }
                    }
                }
            }
            if (vm.resultCard.hasResult) {
                SectionLabel(
                    uiText(vm.latestResultTitle),
                    actionLabel = if (vm.resultCard.hasNewerResult) copy(UiMessages.homeNewResults()) else null,
                    onAction = { onEvent { setScheduleDetailShowLatestResult(taskRef) } },
                )
                ScheduleLatestResult(vm.resultCard) { onOpenSession(vm.resultCard.sessionId, vm.resultCard.firstSeq) }
            }
            if (vm.earlierGroupsList.isNotEmpty() || vm.emptyHistory) {
                SectionLabel(uiText(vm.earlierTitle), trailing = uiText(vm.earlierCountText))
                // Plain-text rows directly on the wall without a card wrapper on either phone or wide.
                Column(Modifier.fillMaxWidth().padding(start = proseInset, end = proseInset, bottom = 8.dp)) {
                    if (vm.emptyHistory) Text(uiText(vm.emptyHistoryText), Modifier.padding(vertical = 4.dp), style = T.s15, color = p.ink2)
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
                    .padding(start = 16.dp, end = 16.dp, bottom = 12.dp)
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
            val takeover = if (vm.takeover.hasTakeover) uiText(vm.takeover.label) else ""
            val opensTakeover = takeover.isNotEmpty() && vm.takeover.sessionId.isNotEmpty()
            GroupNote(
                keepCreationDateTimeTogether(uiText(vm.creationFooter)),
                if (opensTakeover) "" else takeover,
            )
            if (opensTakeover) TextAction(takeover, { onOpenTargetSession(vm.takeover.sessionId) }, Modifier.padding(horizontal = proseInset), style = T.s13)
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
            Alert(
                copy(UiMessages.scheduleAndroidDeleteThisTask()),
                copy(UiMessages.scheduleAndroidStopFutureSchedulingSentMessagesAndOpenedConversationsAreKept()),
                copy(UiMessages.scheduleDelete()),
                danger = true,
                onDismiss = { deleting = false },
            ) {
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

/** The way to a run's conversation, at the end of its card's first line: as high as the line, and 48 to the finger. */
@Composable
private fun ScheduleConversationLink(open: () -> Unit) {
    TextAction(
        uiText()(UiMessages.scheduleConversation()), open, Modifier.height(24.dp).requiredHeight(48.dp),
        style = ts(13.5.sp, FontWeight.SemiBold), arrow = true, alignment = Alignment.CenterEnd,
    )
}

@Composable
internal fun ScheduleLatestResult(card: ScheduleResultCardView, open: () -> Unit) {
    val p = pal
    val shape = if (wideWindow()) Radii.R16 else Radii.R26
    Column(
        Modifier
            .fillMaxWidth()
            .padding(start = 16.dp, end = 16.dp, bottom = 12.dp)
            .clip(shape)
            .background(p.groupSurface())
            .rim(p.dark, shape)
            .padding(start = 16.dp, end = 16.dp, top = 15.dp, bottom = 16.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(Modifier.fillMaxWidth().heightIn(min = 24.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
            if (card.unreadOnEntry) ScheduleResultDot()
            Text(uiText(card.timeText), Modifier.weight(1f), style = ts(13.5.sp, FontWeight.Normal, 1.3f), color = p.ink2)
            if (card.showConversationAction && card.sessionId.isNotEmpty()) ScheduleConversationLink(open)
        }
        if (card.resultTitle.isNotBlank()) Text(card.resultTitle, style = ts(17.sp, FontWeight.SemiBold, 1.35f), color = p.ink)
        if (card.resultLoading) {
            LoadingRow(inset = 0.dp)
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
    onAction: () -> Unit = {},
    actionEnabled: Boolean = true,
    second: String? = null,
    onSecond: () -> Unit = {},
) {
    val p = pal
    val wide = wideWindow()
    val shape = if (wide) Radii.R16 else Radii.R22
    if (wide) {
        Row(
            Modifier
                .padding(start = 16.dp, end = 16.dp, bottom = 12.dp)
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
            if (second != null) TextAction(second, onSecond)
            if (action != null) PillButton(action, onAction, kind = ButtonKind.INK, small = true, enabled = actionEnabled)
        }
    } else {
        Column(
            Modifier
                .padding(start = 16.dp, end = 16.dp, bottom = 12.dp)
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
            if (action != null) Column(horizontalAlignment = Alignment.CenterHorizontally) {
                PillButton(action, onAction, Modifier.fillMaxWidth(), kind = ButtonKind.INK, enabled = actionEnabled)
                if (second != null) TextAction(second, onSecond, Modifier.height(38.dp).requiredHeight(48.dp), style = T.s15b, alignment = Alignment.Center)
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
        Text(
            message,
            style = replyText(),
            color = pal.ink,
            maxLines = if (expanded) Int.MAX_VALUE else 6,
            overflow = TextOverflow.Ellipsis,
            onTextLayout = { if (!expanded) overflow = it.hasVisualOverflow },
        )
        if (expanded || overflow) Box(Modifier.tap { expanded = !expanded }.heightIn(min = 44.dp), contentAlignment = Alignment.CenterStart) {
            ArrowText(copy(if (expanded) UiMessages.markdownCollapse() else UiMessages.markdownExpand()), pal.link, T.s13b, down = !expanded, up = expanded)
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
    val failed = uiText(vm.mutation.error)
    InputAlert(
        title = copy(UiMessages.scheduleRenameTask()),
        initial = vm.title,
        placeholder = copy(UiMessages.scheduleTaskName()),
        note = copy(UiMessages.scheduleSavingBlankUsesTheMessageSFirstSentence()),
        confirm = uiText(vm.submitLabel),
        error = if (failed.isEmpty()) "" else copy(UiMessages.commonSaveFailed(reason = failed)),
        busy = vm.mutation.busy,
        enabled = vm.canSubmit,
        readOnly = !vm.editable,
        onChange = { onEvent { setScheduleFormSetTitle(ScheduleFormStringAction.newBuilder().setFormKey(vm.formKey).setValue(it)) } },
        onDismiss = onClose,
    ) { onEvent { setScheduleFormSubmit(ScheduleFormBoolAction.newBuilder().setFormKey(vm.formKey).setValue(false)) } }
}

@Composable
internal fun ScheduleMessageEditor(vm: ScheduleFormViewModel, onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit = {}, close: () -> Unit = {}) {
    val copy = uiText()
    var text by remember(vm.formKey) { mutableStateOf(TextFieldValue(vm.message, TextRange(vm.message.length))) }
    var discard by remember { mutableStateOf(false) }
    val focus = remember { FocusRequester() }
    val busy = vm.mutation.busy
    fun cancel() { if (vm.hasUnsavedChanges) discard = true else close() }
    Dialog({ if (!busy) cancel() }, properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false)) {
        ClearDialogBars(fullScreen = true)
        BackHandler { if (!busy) cancel() }
        Column(Modifier.fillMaxSize().pageWall(WallKind.READ).safeDrawingPadding()) {
            Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                TextAction(copy(UiMessages.commonCancel()), ::cancel, style = T.s17, enabled = !busy)
                Text(copy(UiMessages.scheduleWhatShouldTheAgentDo()), Modifier.weight(1f), style = T.s17b, color = pal.ink, textAlign = TextAlign.Center)
                TextAction(
                    uiText(vm.submitLabel),
                    { onEvent { setScheduleFormSubmit(ScheduleFormBoolAction.newBuilder().setFormKey(vm.formKey).setValue(false)) } },
                    style = T.s17,
                    enabled = vm.canSubmit,
                    alignment = Alignment.CenterEnd,
                )
            }
            ScheduleMutationBanner(vm.mutation, ScheduleMutationRef.newBuilder().setFormKey(vm.formKey).build(), onEvent, Modifier.readableColumn().padding(start = 16.dp, end = 16.dp, top = 8.dp))
            BasicTextField(
                text,
                {
                    if (it.text != text.text) onEvent { setScheduleFormSetMessage(ScheduleFormStringAction.newBuilder().setFormKey(vm.formKey).setValue(it.text)) }
                    text = it
                },
                Modifier.weight(1f).fillMaxWidth().readableColumn().padding(horizontal = 24.dp, vertical = 16.dp).focusRequester(focus),
                textStyle = ts(17.sp, lineHeight = 1.5f).copy(color = pal.ink),
                cursorBrush = SolidColor(pal.link),
                readOnly = busy || !vm.editable,
            )
            if (vm.messageTooLong && vm.messageError.isCoreTextNotEmpty()) Prose(uiText(vm.messageError), Modifier.padding(bottom = 16.dp), color = pal.red)
        }
        LaunchedEffect(Unit) { focus.requestFocus() }
        if (discard) DiscardAlert(onDismiss = { discard = false }) { discard = false; close() }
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
        SheetHead(copy(UiMessages.scheduleThisConversationSScheduledTasks()), copy(UiMessages.commonCancel()), { choosing = false })
        SheetList {
            tasks.forEachIndexed { i, t ->
                val times = listOf(uiText(t.timingText), uiText(t.nextRunText)).filter { it.isNotEmpty() }.joinToString(" · ")
                ListItem(t.title, times, onClick = { choosing = false; onOpenTask(t.machineId, t.taskId) }, last = i == tasks.lastIndex, trailing = {
                    if (t.hasUnread) ScheduleResultDot()
                    Arrow(pal.ink3, T.s15)
                })
            }
        }
    }
    Strip(Lucide.Clock, uiText(vm.summaryText), modifier, action = copy(UiMessages.scheduleManage()), onClick = {
        if (tasks.size == 1) tasks.first().let { onOpenTask(it.machineId, it.taskId) } else choosing = true
    })
}
