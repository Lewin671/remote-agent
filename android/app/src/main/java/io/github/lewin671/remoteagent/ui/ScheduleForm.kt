package io.github.lewin671.remoteagent.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.AgentOptionView
import io.github.lewin671.remoteagent.core.proto.DirPickerView
import io.github.lewin671.remoteagent.core.proto.NewSessionModelPanelState
import io.github.lewin671.remoteagent.core.proto.OrchestratorPanelMode
import io.github.lewin671.remoteagent.core.proto.ProjectListingView
import io.github.lewin671.remoteagent.core.proto.ScheduleEvent
import io.github.lewin671.remoteagent.core.proto.ScheduleFormBoolAction
import io.github.lewin671.remoteagent.core.proto.ScheduleFormMode
import io.github.lewin671.remoteagent.core.proto.ScheduleFormNoticeSeverity
import io.github.lewin671.remoteagent.core.proto.ScheduleFormSelectAgentAction
import io.github.lewin671.remoteagent.core.proto.ScheduleFormSelectModelAction
import io.github.lewin671.remoteagent.core.proto.ScheduleFormSelectProjectAction
import io.github.lewin671.remoteagent.core.proto.ScheduleFormStringAction
import io.github.lewin671.remoteagent.core.proto.ScheduleFormUpdateTimingAction
import io.github.lewin671.remoteagent.core.proto.ScheduleFormViewModel
import io.github.lewin671.remoteagent.core.proto.ScheduleMutationRef
import io.github.lewin671.remoteagent.proto.Agent
import io.github.lewin671.remoteagent.proto.ApprovalMode

internal enum class ScheduleConfigFocus { ALL, TARGET, MODE, MODEL }

internal const val SCHEDULE_FORM_PICKER_KEY = "schedule-form"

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

/** What a task does: the message, and under a line its name, typed at the row's end. */
@Composable
private fun ScheduleWhatCard(message: String, onMessage: (String) -> Unit, name: String, onName: (String) -> Unit, nameHint: String, editable: Boolean) {
    val copy = uiText()
    val p = pal
    val wide = wideWindow()
    val rowHeight = if (wide) 46.dp else 54.dp
    val words = if (wide) ts(15.sp, lineHeight = 1.5f) else ts(17.sp, lineHeight = 1.45f)
    val value = if (wide) T.s15 else T.s16
    val messageLabel = copy(UiMessages.scheduleWhatShouldTheAgentDo())
    val nameLabel = copy(UiMessages.scheduleTaskName())
    val nameFocus = remember { FocusRequester() }
    GroupCard(
        Modifier.padding(bottom = 12.dp),
        rows = listOf(
            {
                BasicTextField(
                    message,
                    onMessage,
                    Modifier.fillMaxWidth().semantics { contentDescription = messageLabel },
                    readOnly = !editable,
                    textStyle = words.copy(color = p.ink),
                    cursorBrush = SolidColor(p.link),
                    minLines = 3,
                    maxLines = 8,
                    decorationBox = { field ->
                        Box(Modifier.padding(horizontal = 16.dp, vertical = 14.dp)) {
                            if (message.isEmpty()) Text(copy(UiMessages.schedulePromptExample()), style = words, color = p.ink2)
                            field()
                        }
                    },
                )
            },
            {
                Row(
                    Modifier.fillMaxWidth().heightIn(min = rowHeight).rowClickable(enabled = editable, minHeight = rowHeight) { nameFocus.requestFocus() }
                        .padding(horizontal = 16.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Text(nameLabel, style = if (wide) T.s15 else T.s17, color = p.ink)
                    BasicTextField(
                        name,
                        onName,
                        Modifier.weight(1f).focusRequester(nameFocus).semantics { contentDescription = nameLabel },
                        readOnly = !editable,
                        textStyle = value.copy(color = p.ink, textAlign = TextAlign.End),
                        cursorBrush = SolidColor(p.link),
                        singleLine = true,
                        keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
                        decorationBox = { field ->
                            Box(Modifier.padding(vertical = 8.dp), contentAlignment = Alignment.CenterEnd) {
                                if (name.isEmpty()) Text(nameHint, style = value, color = p.ink2, textAlign = TextAlign.End, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                field()
                            }
                        },
                    )
                }
            },
        ),
    )
}

@Composable
fun ScheduleSetting(label: String, value: String, enabled: Boolean = true, valueColor: Color? = null, onClick: () -> Unit) {
    GRow(label, value, onClick = onClick, chevron = enabled, enabled = enabled, valueColor = valueColor, singleLineValue = true)
}

@Composable
internal fun ScheduleAgentSetting(agents: List<AgentOptionView>, selected: Agent, enabled: Boolean, onSelect: (Agent) -> Unit) {
    if (agents.isEmpty()) return
    if (agents.size == 1) return GRow(SCHEDULE_AGENT_CLI_LABEL, agents.first().displayName, singleLineValue = true)
    val idx = agents.indexOfFirst { it.agent == selected || it.selected }.coerceAtLeast(0)
    GRowSeg(SCHEDULE_AGENT_CLI_LABEL, agents.map { it.displayName }, enabled = enabled) { SegPick(agents.map { it.displayName }, idx, enabled) { onSelect(agents[it].agent) } }
}

/** 新定时 as a page or, with a [session], 定时发到这个对话 as a sheet over that conversation. */
@Composable
fun NewScheduleScreen(session: String = "", embedded: Boolean = false, onClose: () -> Unit = LocalNav.current.back) {
    val remote = LocalRemote.current
    val connView by remote.coreHost.connectionView.collectAsState()
    val home by remote.homeView.collectAsState()
    val dirPicker by remember(remote) { remote.coreHost.watchDirPicker(SCHEDULE_FORM_PICKER_KEY) }
        .collectAsState(initial = DirPickerView.getDefaultInstance())
    val vm by remote.scheduleFormView.collectAsState()
    val mode = if (session.isNotEmpty()) ScheduleFormMode.SCHEDULE_FORM_MODE_CREATE_FOR_SESSION else ScheduleFormMode.SCHEDULE_FORM_MODE_CREATE_NEW
    LaunchedEffect(remote, session) { remote.coreHost.openScheduleForm(mode = mode, sessionId = session) }
    if (session.isNotEmpty()) {
        // Once the task is made the core closes the form, and the sheet goes with it. A page is navigated away from.
        var opened by remember { mutableStateOf(false) }
        LaunchedEffect(vm.open) { if (vm.open) opened = true else if (opened) onClose() }
    }
    fun close() {
        if (vm.formKey.isNotEmpty()) remote.coreHost.sendSchedules { setScheduleFormClose(ScheduleFormBoolAction.newBuilder().setFormKey(vm.formKey).setValue(true)) }
        onClose()
    }
    val content: @Composable () -> Unit = {
        ScheduleEditorContent(
            vm, home.sidebarProjects, dirPicker, { ConnBanner(connView) }, ::close,
            { remote.coreHost.openDirPicker(SCHEDULE_FORM_PICKER_KEY, machineId = if (vm.lockMachine) vm.machineId else "") },
            { remote.coreHost.closeDirPicker(SCHEDULE_FORM_PICKER_KEY) },
            remote.coreHost::sendSchedules,
            onSearchProjects = { remote.coreHost.setProjectSearch(it) },
            current = session.isNotEmpty(),
            embedded = embedded,
        )
    }
    if (session.isEmpty()) {
        content()
    } else {
        // Its title stays while the form scrolls under it.
        Sheet(::close, scroll = false, canDismiss = !vm.mutation.busy, dirty = vm.hasUnsavedChanges) { content() }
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
    // A standalone "新定时" page paints its own full-page ground; a session's own sheet already has
    // one (its containerColor), so painting a second, full-size `paper` here would both double the
    // fill and, in the dark theme, mismatch it (GroupedSurface leaves `paper` alone there).
    val applyEmbeddedInsets = !current && embedded
    val sheetHeight = if (wideWindow()) 580.dp else LocalConfiguration.current.screenHeightDp.dp * .85f
    Column(
        Modifier
            .then(if (current) Modifier.fillMaxWidth().heightIn(max = sheetHeight) else Modifier.fillMaxSize().pageWall(WallKind.READ))
            .then(
                if (applyEmbeddedInsets) {
                    Modifier.windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Vertical))
                } else {
                    Modifier
                },
            ),
    ) {
        if (current) {
            SheetHead(copy(UiMessages.scheduleScheduleMessagesToThisConversation()), uiText(vm.submitLabel), ::submit, actionEnabled = vm.canSubmit)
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
                PillButton(uiText(vm.submitLabel), ::submit, kind = ButtonKind.INK, small = true, enabled = vm.canSubmit)
            }
        }
        connBanner()
        val formModifier = Modifier
            .weight(1f, fill = !current)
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
            // A page names its groups; the sheet in a conversation has few enough rows to go without.
            if (!current) SectionLabel(copy(UiMessages.scheduleWhatShouldTheAgentDo()))
            ScheduleWhatCard(
                message,
                { message = it; onEvent { setScheduleFormSetMessage(ScheduleFormStringAction.newBuilder().setFormKey(vm.formKey).setValue(it)) } },
                title,
                {
                    val clean = it.replace('\n', ' ').replace('\r', ' ')
                    title = clean
                    onEvent { setScheduleFormSetTitle(ScheduleFormStringAction.newBuilder().setFormKey(vm.formKey).setValue(clean)) }
                },
                uiText(vm.titlePlaceholder),
                vm.editable,
            )
            if (vm.messageTooLong && vm.messageError.isCoreTextNotEmpty()) GroupNote(uiText(vm.messageError), color = pal.red)
            if (!current) SectionLabel(copy(UiMessages.scheduleTimeAndNotification()))
            GroupCard(
                Modifier.padding(bottom = 12.dp),
                listOf(
                    { ScheduleSetting(copy(UiMessages.scheduleWhen()), uiText(vm.timingSummary), vm.editable) { timeOpen = true } },
                    {
                        ToggleRow(copy(UiMessages.scheduleNotifyOnCompletion()), "", vm.notifyOnFinish, vm.editable) {
                            onEvent { setScheduleFormSetNotify(ScheduleFormBoolAction.newBuilder().setFormKey(vm.formKey).setValue(it)) }
                        }
                    },
                ),
            )
            if (!current) {
                SectionLabel(copy(UiMessages.scheduleHowItRuns()))
                GroupCard(
                    Modifier.padding(bottom = 12.dp),
                    buildList {
                        add { ScheduleSetting(copy(UiMessages.scheduleProject()), uiText(vm.projectName), vm.editable) { pickProject = true } }
                        if (vm.hasProject) {
                            if (vm.availableAgentsCount > 0) add {
                                ScheduleAgentSetting(vm.availableAgentsList, vm.agent, vm.editable) { ag ->
                                    onEvent { setScheduleFormSelectAgent(ScheduleFormSelectAgentAction.newBuilder().setFormKey(vm.formKey).setAgent(ag)) }
                                }
                            }
                            add {
                                ScheduleSetting(
                                    copy(UiMessages.newSessionPermissions()),
                                    uiText(vm.approvalModeLabel),
                                    vm.editable,
                                    valueColor = if (vm.approvalModeIsDanger) pal.red else null,
                                ) { settingsFocus = ScheduleConfigFocus.MODE }
                            }
                            add {
                                val multiMachine = vm.machineChoicesCount > 1
                                val model = listOf(uiText(vm.modelLabel), vm.orchestratorSummary.ifEmpty { vm.effortLabel }).filter { it.isNotEmpty() }.joinToString(" · ")
                                GRow(
                                    if (multiMachine) copy(UiMessages.scheduleComputerAndModel()) else copy(UiMessages.modelsTitle()),
                                    if (multiMachine) vm.machineName else model,
                                    chevron = vm.editable,
                                    enabled = vm.editable,
                                    valueTail = if (multiMachine) model else null,
                                    onClick = { settingsFocus = if (multiMachine) ScheduleConfigFocus.ALL else ScheduleConfigFocus.MODEL },
                                )
                            }
                        }
                    },
                )
            }
            // The plain explanation (how this task behaves) reads under its settings, not pinned to the
            // top against the first card.
            val explained = vm.noticesList.filter {
                it.severity != ScheduleFormNoticeSeverity.SCHEDULE_FORM_NOTICE_SEVERITY_ERROR &&
                    it.severity != ScheduleFormNoticeSeverity.SCHEDULE_FORM_NOTICE_SEVERITY_WARN
            }
            GroupNote(*explained.map { uiText(it.text) }.toTypedArray())
            Spacer(Modifier.height(16.dp))
        }
        if (current) Column(formModifier, content = formContent) else FormColumn(formModifier, content = formContent)
    }

    if (confirmDiscard) DiscardAlert(onDismiss = { confirmDiscard = false }) { confirmDiscard = false; onClose() }
    if (confirmFullAccess) FullAccessConfirmAlert(vm, onEvent) { confirmFullAccess = false }
    if (timeOpen) ScheduleTimeSheet(
        vm.timing,
        formKey = vm.formKey,
        enabled = vm.editable,
        onEvent = onEvent,
        onApplied = { timeOpen = false },
        close = { onEvent { setScheduleFormUpdateTiming(ScheduleFormUpdateTimingAction.newBuilder().setFormKey(vm.formKey).setResetDraft(true)) }; timeOpen = false },
    )
    if (pickProject) {
        ScheduleProjectPickSheet(vm, sidebarProjects, dirPicker, onOpenDirPicker, onCloseDirPicker, onSearchProjects, onEvent) { pickProject = false }
    }
    settingsFocus?.let { focus ->
        ScheduleConfigSheet(vm, focus, showSaveButton = false, onEvent = onEvent, onClose = { settingsFocus = null })
    }
}

@Composable
private fun ScheduleProjectPickSheet(
    vm: ScheduleFormViewModel,
    sidebarProjects: ProjectListingView,
    dirPicker: DirPickerView,
    onOpenDirPicker: () -> Unit,
    onCloseDirPicker: () -> Unit,
    onSearchProjects: (String) -> Unit,
    onEvent: (ScheduleEvent.Builder.() -> Unit) -> Unit,
    onDismiss: () -> Unit,
) {
    fun choose(key: String, machine: String = "") {
        onEvent { setScheduleFormSelectProject(ScheduleFormSelectProjectAction.newBuilder().setFormKey(vm.formKey).setProjectKey(key).setMachineId(machine)) }
        onDismiss()
    }
    PickProjectSheet(
        sidebarProjects,
        dirPicker,
        onSearch = onSearchProjects,
        onBrowse = onOpenDirPicker,
        onEndBrowse = onCloseDirPicker,
        onClose = onDismiss,
        onPick = { choose(it) },
        onFolder = { machine, path -> choose(path, machine) },
        machineFixed = vm.lockMachine,
    )
}

@Composable
internal fun ScheduleConfigSheet(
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
    var orchRole by remember { mutableStateOf<OrchestratorRole?>(null) }
    val enabled = vm.editable && !vm.mutation.busy && !vm.mutation.frozen
    fun selectModel(
        model: String? = null,
        effort: String? = null,
        mode: ApprovalMode? = null,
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

    Sheet(onClose, canDismiss = !vm.mutation.busy, dirty = dirty) {
        SheetHead(
            copy(
                when (focus) {
                    ScheduleConfigFocus.MODE -> UiMessages.newSessionPermissions()
                    ScheduleConfigFocus.TARGET -> UiMessages.scheduleRunIn()
                    ScheduleConfigFocus.ALL -> UiMessages.scheduleComputerAndModel()
                    ScheduleConfigFocus.MODEL -> UiMessages.modelsTitle()
                },
            ),
            if (showSaveButton) uiText(vm.submitLabel) else copy(UiMessages.commonDone()),
            ::done,
            actionEnabled = !showSaveButton || vm.canSubmit,
        )
        if (showSaveButton) ScheduleMutationBanner(vm.mutation, ScheduleMutationRef.newBuilder().setFormKey(vm.formKey).build(), onEvent, Modifier.fillMaxWidth().padding(bottom = 12.dp))
        if (focus == ScheduleConfigFocus.TARGET) GroupCard(
            rows = buildList {
                add {
                    ScheduleSetting(
                        copy(UiMessages.scheduleProject()),
                        uiText(vm.projectName),
                        enabled,
                    ) { pickProject = true }
                }
                if (vm.availableAgentsCount > 0) add {
                    ScheduleAgentSetting(vm.availableAgentsList, vm.agent, enabled) { ag ->
                        onEvent { setScheduleFormSelectAgent(ScheduleFormSelectAgentAction.newBuilder().setFormKey(vm.formKey).setAgent(ag)) }
                    }
                }
            },
        )
        if (focus == ScheduleConfigFocus.ALL && !vm.lockMachine && vm.machineSelectable && vm.machineChoicesCount > 1) {
            FieldLabel(copy(UiMessages.commonMachine()))
            SheetList(Modifier.selectableGroup()) {
                vm.machineChoicesList.forEachIndexed { i, m ->
                    ListItem(m.name, uiText(m.note), m.selected, enabled = enabled && m.supported, last = i == vm.machineChoicesCount - 1, onClick = {
                        onEvent { setScheduleFormSelectMachine(ScheduleFormStringAction.newBuilder().setFormKey(vm.formKey).setValue(m.machineId)) }
                    })
                }
            }
        }
        if (focus == ScheduleConfigFocus.MODE) {
            SheetList(Modifier.selectableGroup()) {
                vm.modeChoicesList.forEachIndexed { i, opt ->
                    ListItem(
                        uiText(opt.label),
                        if (opt.enabled) "" else uiText(opt.disabledReason),
                        opt.selected,
                        enabled = enabled && opt.enabled,
                        danger = opt.isDanger,
                        last = i == vm.modeChoicesCount - 1,
                        onClick = { selectModel(mode = opt.mode) },
                    )
                }
            }
        }
        if (focus != ScheduleConfigFocus.MODE) {
            val panel = vm.modelPanel
            val panelEnabled = enabled && panel.panelEnabled
            when (panel.panelState) {
                NewSessionModelPanelState.NEW_SESSION_MODEL_PANEL_STATE_ERROR -> Notice(
                    uiText(panel.modelsError),
                    tone = NoticeTone.ERROR,
                    action = copy(UiMessages.commonRetry()),
                    onAction = { onEvent { setScheduleFormRetryModels(ScheduleFormStringAction.newBuilder().setFormKey(vm.formKey)) } },
                )
                NewSessionModelPanelState.NEW_SESSION_MODEL_PANEL_STATE_LOADING -> LoadingRow(uiText(panel.loadingText))
                else -> {
                    val orch = if (panel.hasOrchestrator()) panel.orchestrator else null
                    // The two roles follow a list here; everything else that comes first has a label of its own.
                    if (orch != null && focus != ScheduleConfigFocus.MODEL) Spacer(Modifier.height(12.dp))
                    ModelChoices(
                        enabled = panelEnabled,
                        underItsTitle = focus == ScheduleConfigFocus.MODEL,
                        orchestrator = orch,
                        effortTitle = uiText(panel.effortTitle),
                        efforts = panel.effortChoicesList,
                        selectedEffort = panel.selectedEffort,
                        defaultLabel = uiText(panel.defaultModelLabel),
                        defaultChecked = panel.defaultModelChecked,
                        models = panel.modelsList,
                        notes = listOf(uiText(orch?.fixedNote ?: panel.effortNote)),
                        onOpenRole = { role -> orchRole = role },
                        onPick = { selectModel(model = it.model, effort = it.effort) },
                    )
                    if (panel.modelsError.isCoreTextNotEmpty()) Notice(
                        uiText(panel.modelsError),
                        Modifier.padding(top = 12.dp),
                        tone = NoticeTone.ERROR,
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
            SheetHead("Orchestrator", onBack = { orchRole = null })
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
    if (pickProject) {
        ScheduleProjectPickSheet(vm, sidebarProjects, dirPicker, onOpenDirPicker, onCloseDirPicker, onSearchProjects, onEvent) { pickProject = false }
    }
}
