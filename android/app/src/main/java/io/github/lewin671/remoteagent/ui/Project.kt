package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.layout.boundsInWindow
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.*
import io.github.lewin671.remoteagent.core.proto.*
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch

/**
 * 新任务 in a project (design-system §6 新任务): renders Core's [NewSessionViewModel].
 */
@Composable
fun ProjectScreen(key: String, focus: Boolean) {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val initialView = remember(remote, key) { remote.coreHost.snapshotNewSessionView(key) }
    LaunchedEffect(key) { remote.coreHost.openNewSession(key) }
    DisposableEffect(remote, key) { onDispose { remote.coreHost.closeNewSession(key) } }
    val rawView by remote.newSessionView.collectAsState()
    val view = if (key.isEmpty() || rawView.projectKey == key) rawView else initialView
    val home by remote.homeView.collectAsState()
    var picking by remember { mutableStateOf(false) }

    Column(Modifier.fillMaxSize().pageWall(WallKind.READ)) {
        NewSessionBox(
            view = view,
            focus = focus,
            onProject = { picking = true },
        )
    }
    if (picking) PickProjectSheet(home.sidebarProjects, onClose = { picking = false }) {
        picking = false
        nav.back()
        nav.projectNew(it)
    }
}

/**
 * The new-session composer and notice column driven directly by Core's [NewSessionViewModel]
 * and its embedded [AttachmentDraftView].
 */
@Composable
fun NewSessionBox(
    view: NewSessionViewModel,
    focus: Boolean,
    onProject: (() -> Unit)? = null,
    wideLanding: Boolean = false,
    fallbackProjectTitle: String = "",
) {
    val p = pal
    val remote = LocalRemote.current
    val nav = LocalNav.current
    if (!wideLanding) {
        androidx.activity.compose.BackHandler { nav.back() }
    }
    val key = view.projectKey
    val cfg = view.config
    val machine = cfg.machineId.takeIf { it.isNotEmpty() }
    val scope = remember(key) { newSessionDraftScope(key) }
    val scopeKey = remember(scope) { draftScopeStorageKey(scope) }
    val draft = if (view.hasDraft()) view.draft else AttachmentDraftView.getDefaultInstance()

    LaunchedEffect(remote, key, cfg.machineId) {
        if (key.isNotEmpty()) {
            remote.openDraft(scope, cfg.machineId)
        }
    }

    val (text, onText) = rememberDraftTextState(scopeKey, draft.text, draft.textRevision) { next ->
        if (key.isNotEmpty()) remote.setDraftText(scope, next)
    }
    val fr = remember { FocusRequester() }
    var focused by rememberSaveable { mutableStateOf(false) }
    LaunchedEffect(focus) { if (focus && !focused) { focused = true; runCatching { fr.requestFocus() } } }

    val copy = uiText()
    val pick = rememberImagePicker(draft, scope, remote)
    val docPicker = rememberDocumentPicker(draft, scope, remote, supportsFiles = view.supportsFiles)
    val canStart = view.canStart

    fun start() {
        if (!canStart) return
        remote.coreHost.submitNewSession(
            projectKey = key,
            autoModeSupported = true,
        )
    }

    val picker = remember { ComposerPicker {} }
    val keyboard = LocalSoftwareKeyboardController.current
    val focusManager = LocalFocusManager.current
    val density = LocalDensity.current
    val ime = WindowInsets.ime
    val pickerScope = rememberCoroutineScope()
    var opening by remember { mutableStateOf<Job?>(null) }
    var machineSheetOpen by remember { mutableStateOf(false) }

    fun afterKeyboard(action: () -> Unit) {
        opening?.cancel()
        focusManager.clearFocus(force = true)
        keyboard?.hide()
        opening = pickerScope.launch {
            snapshotFlow { ime.getBottom(density) }.first { it == 0 }
            withFrameNanos { }
            action()
        }
    }

    // Where the keyboard leaves no room above the composer it goes before a picker opens there. The model panel needs
    // enough for its title, its controls and two models under them.
    val cramped = typingInShortWindow()
    val modelRoom = with(density) { 308.dp.toPx() * fontScale.coerceAtLeast(1f) }
    fun togglePicker(name: String) {
        val opensCut = name == "model" && picker.open != name && ime.getBottom(density) > 0 && picker.composer.top - picker.top < modelRoom
        if (cramped || opensCut) afterKeyboard { picker.toggle(name) } else picker.toggle(name)
    }

    LaunchedEffect(key, machine, cfg.agent) {
        opening?.cancel()
        picker.cancel()
    }

    val projectTitle = uiText(view.projectName).ifEmpty { fallbackProjectTitle }
    val cliLabel = view.availableAgentsList.firstOrNull { it.selected }?.displayName
        ?.takeIf { it.isNotEmpty() }
        ?: view.agentName.ifEmpty { agentName(cfg.agent, copy = copy) }

    val noticesContent: @Composable (Modifier) -> Unit = { mod ->
        if (view.noticesCount > 0) {
            Column(mod, verticalArrangement = Arrangement.spacedBy(8.dp)) {
                for (n in view.noticesList) {
                    NewSessionNoticeRow(
                        n = n,
                        onAction = { act ->
                            when (act) {
                                NoticeActionKind.NOTICE_ACTION_KIND_RETRY_START -> start()
                                NoticeActionKind.NOTICE_ACTION_KIND_ABANDON_START -> remote.coreHost.abandonNewSessionStart(key)
                                NoticeActionKind.NOTICE_ACTION_KIND_CHANGE_MACHINE -> afterKeyboard { machineSheetOpen = true }
                                NoticeActionKind.NOTICE_ACTION_KIND_CHANGE_MODEL -> togglePicker("model")
                                NoticeActionKind.NOTICE_ACTION_KIND_OPEN_MACHINE_SETTINGS -> nav.device(n.targetMachineId.ifEmpty { cfg.machineId })
                                NoticeActionKind.NOTICE_ACTION_KIND_RETRY_SAVE_CONFIG -> remote.coreHost.retryNewSessionSaveConfig(key)
                                NoticeActionKind.NOTICE_ACTION_KIND_READD_PROJECT -> remote.coreHost.addProject(key)
                                NoticeActionKind.NOTICE_ACTION_KIND_OPEN_DISK_USAGE -> nav.machineStatus(n.targetMachineId.ifEmpty { cfg.machineId })
                                NoticeActionKind.NOTICE_ACTION_KIND_RETRY_READ_SETTINGS -> remote.coreHost.retryNewSessionModels(key)
                                NoticeActionKind.NOTICE_ACTION_KIND_ENABLE_AGENT -> nav.deviceForAgent(n.targetMachineId.ifEmpty { cfg.machineId }, n.targetAgent)
                                else -> {}
                            }
                        },
                        onChooseOfflineMachine = { machineId -> remote.coreHost.selectNewSessionMachine(machineId) },
                    )
                }
            }
        }
    }

    val composerContent: @Composable (Boolean) -> Unit = { wideBox ->
        ComposeBox(
            text, onText,
            modifier = Modifier
                .onGloballyPositioned { picker.composer = it.boundsInWindow() }
                .testTag(if (wideBox) "wide-new-composer" else "new-composer"),
            placeholder = if (view.hasPromptPlaceholder()) uiText(view.promptPlaceholder) else uiText(UiMessages.newSessionPrompt()),
            canSend = canStart,
            onSend = { start() },
            onPlus = pick,
            onPlusBlocked = if (!draft.restoring) ({ showAttachmentBlockedNotice(draft, scope, remote, copy = copy) }) else null,
            onFile = docPicker,
            fileMetadataNotice = if (draft.hasFileMetadataNotice()) uiText(draft.fileMetadataNotice) else "",
            plusEnabled = draft.canAttach,
            sendLabel = uiText(UiMessages.newSessionAndroidStart()),
            focusRequester = fr,
            hasDraft = text.isNotBlank() || draft.itemsCount > 0,
            horizontalPadding = if (wideBox) 0.dp else null,
            bottomPadding = if (wideBox) 0.dp else null,
            maxWidth = if (wideBox) 680.dp else ChatMax,
            top = { AttachmentDraftStrip(draft = draft, scope = scope, remote = remote) },
            tools = {
                NewTaskTools(
                    view = view,
                    modelOpen = picker.open == "model",
                    onAgent = { togglePicker("agent") },
                    onModel = { togglePicker("model") },
                    modifier = Modifier.weight(1f, fill = false),
                    agentModifier = if (wideBox) Modifier else Modifier.onGloballyPositioned { picker.agent = it.boundsInWindow() },
                    modelModifier = Modifier.onGloballyPositioned { picker.model = it.boundsInWindow() },
                    showAgent = !wideBox,
                )
                if (view.supportsSwarm) {
                    SwarmToggleChip(
                        enabled = view.swarmEnabled,
                        label = if (view.hasSwarmLabel()) uiText(view.swarmLabel) else uiText(UiMessages.composerSwarmLabel()),
                        a11yLabel = if (view.hasSwarmA11YLabel()) uiText(view.swarmA11YLabel) else uiText(UiMessages.composerSwarmA11Y()),
                        clickableEnabled = !view.busy,
                        onToggle = { remote.coreHost.setNewSessionSwarm(key, !view.swarmEnabled) },
                        modifier = Modifier.testTag("new-swarm-toggle"),
                    )
                }
            },
        )
    }

    ComposerPickerBack(picker)
    if (wideLanding) {
        val landingScroll = rememberScrollState()
        BoxWithConstraints(
            Modifier
                .fillMaxSize()
                .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Vertical))
                .composerPickerEvents(picker),
        ) {
            val minViewportHeight = maxHeight
            Box(
                Modifier
                    .fillMaxWidth()
                    .testTag("wide-new-landing-scroll")
                    .verticalScroll(landingScroll)
                    .heightIn(min = minViewportHeight)
                    .padding(horizontal = 32.dp, vertical = 16.dp),
                contentAlignment = Alignment.Center,
            ) {
                Column(Modifier.widthIn(max = 680.dp).fillMaxWidth()) {
                    WidePromptHeading(
                        machineName = view.machineName,
                        machineSelectable = view.machineSelectable,
                        projectName = projectTitle,
                        cliName = cliLabel,
                        onPickMachine = { afterKeyboard { machineSheetOpen = true } },
                        onPickProject = { if (onProject != null) afterKeyboard(onProject) },
                        onPickCli = { if (view.availableAgentsCount > 1) picker.toggle("agent") },
                        cliModifier = Modifier.onGloballyPositioned { picker.agent = it.boundsInWindow() },
                        cliSelectable = view.availableAgentsCount > 1,
                    )
                    Spacer(Modifier.height(14.dp))
                    noticesContent(Modifier.padding(bottom = 10.dp))
                    composerContent(true)
                }
            }
        }
    } else {
        Column(Modifier.fillMaxSize().composerPickerEvents(picker).onGloballyPositioned { if (cramped) picker.top = it.boundsInWindow().top }) {
            if (!cramped) Row(
                Modifier.fillMaxWidth().onGloballyPositioned { picker.top = it.boundsInWindow().bottom }.padding(start = 16.dp, end = 16.dp, top = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                GlassButton(Lucide.X, uiText(UiMessages.commonClose()), nav.back)
                Column(Modifier.weight(1f).padding(horizontal = 8.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                    Row(
                        Modifier.heightIn(min = 32.dp).clip(Radii.Pill)
                            .then(if (onProject != null) Modifier.clickable(role = Role.Button, onClickLabel = uiText(UiMessages.newSessionAndroidChangeProject()), onClick = { afterKeyboard(onProject) }) else Modifier)
                            .padding(horizontal = 6.dp).testTag("new-project"),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Text(projectTitle, style = T.s17b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
                        if (onProject != null) Arrow(p.ink2, T.s13, down = true)
                    }
                    if (view.machineSelectable && view.machineName.isNotEmpty()) Row(
                        Modifier.heightIn(min = 24.dp).clip(Radii.Pill)
                            .clickable(role = Role.Button, onClickLabel = uiText(UiMessages.newSessionAndroidChangeComputer()), onClick = { afterKeyboard { machineSheetOpen = true } })
                            .padding(horizontal = 6.dp).testTag("new-machine"),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(3.dp),
                    ) {
                        Text(view.machineName, style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
                        Arrow(p.ink2, T.s13, down = true)
                    }
                }
                Spacer(Modifier.size(44.dp))
            }

            Column(Modifier.weight(1f).fillMaxWidth().verticalScroll(rememberScrollState()).padding(top = 10.dp)) {
                noticesContent(Modifier.padding(horizontal = 12.dp))
            }

            composerContent(false)
        }
    }

    if (picker.open == "agent") ComposerPopover(picker, uiText(UiMessages.newSessionCliPickerLabel()), panel = false, below = wideLanding) {
        view.availableAgentsList.forEach { opt ->
            PopMenuItem(opt.displayName, lead = { AgentMark(opt.agent, PopIcon, pal.ink) }, checked = opt.selected) {
                picker.close()
                remote.coreHost.selectNewSessionAgent(opt.agent)
            }
        }
    }

    if (picker.open == "model") ComposerPopover(picker, uiText(UiMessages.modelsTitle()), panel = true) {
        NewTaskModelPanel(
            panel = view.modelPanel,
            onSelectModel = { model, effort, standardContext ->
                remote.coreHost.selectNewSessionModel(model, effort, standardContext)
            },
            onRetryModels = { remote.coreHost.retryNewSessionModels(key) },
            onClose = picker::close,
            onSelectOrchestrator = { patch ->
                remote.coreHost.selectNewSessionModel(
                    model = patch.model,
                    effort = patch.effort,
                    standardContext = patch.standardContext,
                    orchestratorPlannerModel = patch.orchestratorPlannerModel,
                    orchestratorPlannerEffort = patch.orchestratorPlannerEffort,
                    orchestratorExecutorModel = patch.orchestratorExecutorModel,
                    orchestratorExecutorEffort = patch.orchestratorExecutorEffort,
                )
            },
        )
    }

    if (machineSheetOpen) Sheet({ machineSheetOpen = false }) {
        SheetHead(uiText(UiMessages.commonMachine()), uiText(UiMessages.commonDone()), { machineSheetOpen = false })
        MachineChoiceSheetBody(
            choices = view.modelPanel.machineChoicesList,
            editable = true,
            onSelect = { id ->
                remote.coreHost.selectNewSessionMachine(id)
                machineSheetOpen = false
            },
        )
    }
}

@Composable
private fun MachineChoiceSheetBody(
    choices: List<MachineChoiceView>,
    editable: Boolean,
    onSelect: (String) -> Unit,
) {
    SheetList {
        choices.forEachIndexed { i, mc ->
            ListItem(
                mc.name,
                uiText(mc.note),
                checked = mc.selected,
                enabled = mc.online && editable,
                small = mc.disambiguator,
                last = i == choices.lastIndex,
                onClick = { onSelect(mc.machineId) },
                trailing = { StatusMark(if (mc.online) MarkKind.ONLINE else MarkKind.OFF) },
            )
        }
    }
    Hint(uiText(UiMessages.newSessionChangeMachineHint()))
}

/**
 * 项目设置 sheet backed directly by Core's [NewSessionViewModel] and [NewSessionModelPanelView].
 */
@Composable
fun CoreProjectSettingsSheet(
    projectKey: String,
    open: String = "",
    onClose: () -> Unit,
) {
    val p = pal
    val remote = LocalRemote.current
    val initialView = remember(remote, projectKey) { remote.coreHost.snapshotNewSessionView(projectKey) }
    LaunchedEffect(projectKey) { remote.coreHost.openNewSession(projectKey) }
    DisposableEffect(remote, projectKey) { onDispose { remote.coreHost.closeNewSession(projectKey) } }
    val rawView by remote.newSessionView.collectAsState()
    val view = if (projectKey.isEmpty() || rawView.projectKey == projectKey) rawView else initialView
    val panel = view.modelPanel
    val blockedPrefsText = if (view.prefsBlocked) uiText(view.prefsBlockedReason) else null
    val manyMachines = panel.machineChoicesCount > 1
    val root = open.ifEmpty { if (!manyMachines) "model" else "" }
    var page by remember(open) { mutableStateOf(open) }
    var orchRole by remember { mutableStateOf(OrchestratorRole.PLANNER) }
    val shown = page.ifEmpty { root }
    val back: (() -> Unit)? = if (shown == root) null else ({ page = "" })
    val editable = blockedPrefsText == null && view.settled
    val agents = view.availableAgentsList
    fun select(patch: ModelSelectionPatch) = remote.coreHost.selectNewSessionModel(
        model = patch.model,
        effort = patch.effort,
        standardContext = patch.standardContext,
        orchestratorPlannerModel = patch.orchestratorPlannerModel,
        orchestratorPlannerEffort = patch.orchestratorPlannerEffort,
        orchestratorExecutorModel = patch.orchestratorExecutorModel,
        orchestratorExecutorEffort = patch.orchestratorExecutorEffort,
    )

    /** Why nothing here can be changed, and what did not get saved: under the head of every step. */
    @Composable
    fun notices() {
        if (blockedPrefsText != null) Notice(blockedPrefsText, Modifier.padding(bottom = 12.dp))
        val failed = view.noticesList.firstOrNull { it.kind == NoticeKind.NOTICE_KIND_CONFIG_SAVE_ERROR } ?: return
        Notice(
            uiText(failed.text),
            Modifier.padding(bottom = 12.dp),
            NoticeTone.ERROR,
            action = uiText(failed.actionLabel).ifEmpty { null },
            onAction = { remote.coreHost.retryNewSessionSaveConfig(projectKey) },
        )
    }

    @Composable
    fun agentSelector() {
        if (agents.size > 1) {
            Segmented(
                agents.map { it.displayName },
                agents.indexOfFirst { it.selected }.coerceAtLeast(0),
                { idx -> remote.coreHost.selectNewSessionAgent(agents[idx].agent) },
                Modifier.padding(top = 4.dp, bottom = 12.dp).fillMaxWidth(),
                enabled = { editable },
            )
        }
    }

    Sheet(onClose) {
        when (shown) {
            "" -> {
                SheetHead(uiText(UiMessages.projectsSettings()), uiText(UiMessages.commonDone()), onClose)
                notices()
                if (!view.settled) LoadingRow(uiText(UiMessages.newSessionReadingPrevious()))
                agentSelector()
                val modelValue = listOf(uiText(view.modelLabel), view.orchestratorSummary.ifEmpty { view.effortLabel }).filter { it.isNotEmpty() }.joinToString(" · ")
                GroupCard(rows = buildList {
                    if (manyMachines) add {
                        val online = panel.machineChoicesList.any { it.selected && it.online }
                        GRow(
                            uiText(UiMessages.commonMachine()), view.machineName, onClick = { page = "machine" }, chevron = true,
                            valueLead = { StatusMark(if (online) MarkKind.ONLINE else MarkKind.OFF) },
                        )
                    }
                    add { GRow(uiText(UiMessages.modelsTitle()), modelValue, onClick = { page = "model" }, chevron = true) }
                })
            }
            "machine" -> {
                SheetHead(uiText(UiMessages.commonMachine()), if (back == null) uiText(UiMessages.commonDone()) else null, onClose, onBack = back)
                notices()
                MachineChoiceSheetBody(
                    choices = panel.machineChoicesList,
                    editable = editable,
                    onSelect = { id ->
                        remote.coreHost.selectNewSessionMachine(id)
                        if (back != null) back() else onClose()
                    },
                )
            }
            "model" -> {
                // With one computer the models are all there is to set, and the sheet keeps the name it was opened by.
                val whole = open.isEmpty() && back == null
                SheetHead(uiText(if (whole) UiMessages.projectsSettings() else UiMessages.modelsTitle()), if (back == null) uiText(UiMessages.commonDone()) else null, onClose, onBack = back)
                notices()
                if (back == null) agentSelector()
                val controlsEnabled = editable && panel.panelEnabled
                if (panel.modelsError.isCoreTextNotEmpty()) Notice(
                    uiText(panel.modelsError),
                    Modifier.padding(bottom = 12.dp),
                    NoticeTone.ERROR,
                    action = uiText(UiMessages.commonRetry()),
                    onAction = { remote.coreHost.retryNewSessionModels(projectKey) },
                )
                when (panel.panelState) {
                    NewSessionModelPanelState.NEW_SESSION_MODEL_PANEL_STATE_LOADING -> LoadingRow(uiText(panel.loadingText))
                    NewSessionModelPanelState.NEW_SESSION_MODEL_PANEL_STATE_ERROR -> Unit
                    else -> key(view.config.machineId, view.config.agent) {
                        val orch = if (panel.hasOrchestrator()) panel.orchestrator else null
                        val windowToChoose = panel.supportsContextWindow && !panel.contextFixed
                        ModelChoices(
                            enabled = controlsEnabled,
                            underItsTitle = !whole,
                            orchestrator = orch,
                            effortTitle = uiText(panel.effortTitle),
                            efforts = panel.effortChoicesList,
                            selectedEffort = panel.selectedEffort,
                            standardContext = if (windowToChoose) panel.standardContext else null,
                            defaultLabel = uiText(panel.defaultModelLabel),
                            defaultChecked = panel.defaultModelChecked,
                            models = panel.modelsList,
                            notes = listOf(uiText(orch?.fixedNote ?: panel.effortNote), if (panel.supportsContextWindow && panel.contextFixed) uiText(panel.contextNote) else ""),
                            onOpenRole = { role -> orchRole = role; page = "orch" },
                            onPick = ::select,
                        )
                    }
                }
            }
            "orch" -> {
                SheetHead("Orchestrator", uiText(UiMessages.commonDone()), onClose, onBack = { page = "model" })
                if (panel.hasOrchestrator()) {
                    OrchestratorRoleEditor(
                        orch = panel.orchestrator,
                        role = orchRole,
                        onRoleChange = { orchRole = it },
                        enabled = editable && panel.panelEnabled,
                        onSelect = ::select,
                    )
                }
            }
        }
    }
}

@Composable
internal fun NewSessionNoticeRow(
    n: NewSessionNoticeView,
    onAction: (NoticeActionKind) -> Unit,
    onChooseOfflineMachine: (String) -> Unit,
) {
    val tone = when (n.severity) {
        NoticeSeverity.NOTICE_SEVERITY_ERROR -> NoticeTone.ERROR
        NoticeSeverity.NOTICE_SEVERITY_WARN -> NoticeTone.WARN
        else -> NoticeTone.PLAIN
    }
    val actionLabel = uiText(n.actionLabel).ifEmpty { null }
    if (n.kind == io.github.lewin671.remoteagent.core.proto.NoticeKind.NOTICE_KIND_DISK_FULL) {
        DiskFullCard(
            onUsage = { onAction(NoticeActionKind.NOTICE_ACTION_KIND_OPEN_DISK_USAGE) },
            onRetry = if (n.action == NoticeActionKind.NOTICE_ACTION_KIND_RETRY_START) ({ onAction(NoticeActionKind.NOTICE_ACTION_KIND_RETRY_START) }) else null,
        )
        return
    }
    Notice(
        uiText(n.text),
        tone = tone,
        action = actionLabel,
        onAction = { onAction(n.action) },
    )
    if (n.draftChoicesCount > 0) GroupCard(
        rows = n.draftChoicesList.map { choice ->
            { GRow(uiText(choice.title), sub = uiText(choice.note).ifEmpty { null }, action = true, onClick = { onChooseOfflineMachine(choice.machineId) }) }
        },
    )
}

private const val PICK_PROJECT_PICKER_KEY = "pick-project"
private const val NEW_PROJECT_PICKER_KEY = "new-project"

/** No project at all, not just none that matches a search. */
private val ProjectListingView.none get() = pinnedCount + othersCount == 0 && !searching && !loading

/** 选项目 for a new task: a folder that is no project yet becomes one. */
@Composable
fun PickProjectSheet(listing: ProjectListingView, onClose: () -> Unit, onPick: (String) -> Unit) {
    val remote = LocalRemote.current
    val dirPicker by remember(remote) { remote.coreHost.watchDirPicker(PICK_PROJECT_PICKER_KEY) }
        .collectAsState(initial = DirPickerView.getDefaultInstance())
    PickProjectSheet(
        listing,
        dirPicker,
        onSearch = { remote.coreHost.setProjectSearch(it) },
        onBrowse = { remote.coreHost.openDirPicker(PICK_PROJECT_PICKER_KEY, forNewTask = true) },
        onEndBrowse = { remote.coreHost.closeDirPicker(PICK_PROJECT_PICKER_KEY) },
        onClose = onClose,
        onPick = onPick,
        onFolder = { _, path ->
            onClose()
            remote.coreHost.addProject(path, PICK_PROJECT_PICKER_KEY)
        },
    )
}

/**
 * 选项目, and behind its 新项目… the folders. With no project yet there is nothing to choose from, so the folders come first.
 * [machineFixed]: the folders are those of one computer, chosen before.
 */
@Composable
internal fun PickProjectSheet(
    listing: ProjectListingView,
    dirPicker: DirPickerView,
    onSearch: (String) -> Unit,
    onBrowse: () -> Unit,
    onEndBrowse: () -> Unit,
    onClose: () -> Unit,
    onPick: (String) -> Unit,
    onFolder: (machine: String, path: String) -> Unit,
    machineFixed: Boolean = false,
) {
    val folderFirst = remember { listing.none }
    var browsing by remember { mutableStateOf(folderFirst) }
    if (browsing) DisposableEffect(Unit) {
        onBrowse()
        onDispose { onEndBrowse() }
    }
    Sheet(onClose, scroll = !browsing) {
        if (browsing) {
            CoreDirPickerBody(
                dirPicker,
                machineFixed = machineFixed,
                onBack = if (folderFirst) null else ({ browsing = false }),
                onCancel = onClose,
                onChosen = onFolder,
            )
        } else {
            SheetHead(uiText(UiMessages.projectsChoose()), uiText(UiMessages.commonCancel()), onClose)
            CoreProjectList(listing, onSearch = onSearch, onNew = { browsing = true }) { pr ->
                CoreProjectRow(pr, retryEnabled = false, onClick = { onPick(pr.key) }) { ProjectRowArrow() }
            }
        }
    }
}

/**
 * Directory picker rendered from Core's [DirPickerView]. In a sheet it goes back to the step before ([onBack]), or is
 * cancelled as the first one ([onCancel]); on a page, which has a bar of its own, neither.
 */
@Composable
fun CoreDirPickerBody(
    picker: DirPickerView,
    modifier: Modifier = Modifier,
    machineFixed: Boolean = false,
    onBack: (() -> Unit)? = null,
    onCancel: (() -> Unit)? = null,
    onChosen: (machine: String, path: String) -> Unit,
) {
    val remote = LocalRemote.current
    val p = pal
    val sheetHeightMod = if (LocalOnSheet.current) {
        Modifier.heightIn(max = if (wideWindow()) 520.dp else 560.dp)
    } else {
        Modifier
    }
    Column(sheetHeightMod.then(modifier).fillMaxWidth()) {
        if (onBack != null) SheetHead(uiText(UiMessages.projectsNewChooseDirectory()), onBack = onBack)
        else if (onCancel != null) SheetHead(uiText(UiMessages.projectsNewChooseDirectory()), uiText(UiMessages.commonCancel()), onCancel)

        if (!machineFixed && picker.machinesCount > 1) {
            MachineSegmented(
                picker.machinesList.map { it.name },
                picker.machinesList.map { it.online },
                picker.machinesList.indexOfFirst { it.machineId == picker.machineId },
                { i ->
                    val m = picker.machinesList[i]
                    if (picker.machineId != m.machineId) {
                        remote.coreHost.navigateDirPicker(picker.pickerKey, m.machineId, "")
                    }
                },
                Modifier.padding(bottom = 10.dp),
            )
        }
        when {
            !picker.open -> {}
            !picker.showBrowser && !picker.loading -> Notice(uiText(picker.statusNote))
            !picker.showBrowser -> LoadingRow(uiText(picker.statusNote))
            else -> {
                if (picker.crumbsCount > 0) Text(
                    buildAnnotatedString {
                        picker.crumbsList.forEachIndexed { i, crumb ->
                            if (i > 0) append(" / ")
                            val label = uiText(crumb.label)
                            if (i == picker.crumbsCount - 1) {
                                pushStyle(SpanStyle(color = p.ink, fontWeight = platformWeight(FontWeight.SemiBold)))
                                append(label)
                                pop()
                            } else {
                                append(label)
                            }
                        }
                    },
                    style = T.mono13,
                    color = p.ink2,
                    modifier = Modifier.padding(start = 8.dp, end = 8.dp, bottom = 6.dp),
                )
                if (picker.error.isCoreTextNotEmpty()) Notice(
                    uiText(picker.error),
                    Modifier.padding(bottom = 12.dp),
                    NoticeTone.ERROR,
                    action = uiText(UiMessages.commonRetry()),
                    onAction = { remote.coreHost.navigateDirPicker(picker.pickerKey, picker.machineId, picker.currentPath) },
                )
                val note = uiText(picker.statusNote)
                val listState = remember(picker.currentPath) { androidx.compose.foundation.lazy.LazyListState() }
                val fillBrowserHeight = !(LocalOnSheet.current && wideWindow())
                Box(Modifier.weight(1f, fill = fillBrowserHeight).fillMaxWidth().alpha(if (picker.loading) .45f else 1f)) {
                    if (picker.parentPath.isNotEmpty() || picker.dirsCount > 0 || note.isNotEmpty()) LazyColumn(
                        Modifier.scrollEdgeFades(listState).clip(Radii.R22).background(p.groupSurface()),
                        state = listState,
                    ) {
                        if (picker.parentPath.isNotEmpty()) item(key = "..") {
                            ListItem(
                                uiText(UiMessages.projectsParentDirectory()),
                                last = picker.dirsCount == 0 && note.isEmpty(),
                                onClick = if (picker.loading) null else ({ remote.coreHost.navigateDirPicker(picker.pickerKey, picker.machineId, picker.parentPath) }),
                                icon = Lucide.ChevronLeft,
                            )
                        }
                        itemsIndexed(picker.dirsList, key = { _, entry -> entry.path }) { i, entry ->
                            ListItem(
                                entry.name,
                                last = i == picker.dirsCount - 1 && note.isEmpty(),
                                onClick = if (picker.loading) null else ({ remote.coreHost.navigateDirPicker(picker.pickerKey, picker.machineId, entry.path) }),
                                trailing = { Arrow(p.ink3, T.s15) },
                            )
                        }
                        if (note.isNotEmpty()) item(key = "note") {
                            Text(note, style = T.s13, color = p.ink2, modifier = Modifier.padding(horizontal = 16.dp, vertical = 14.dp))
                        }
                    }
                }
                PillButton(
                    uiText(picker.confirmLabel),
                    { onChosen(picker.machineId, picker.currentPath) },
                    Modifier.fillMaxWidth().padding(top = 10.dp),
                    ButtonKind.INK,
                    enabled = picker.canConfirm,
                )
            }
        }
    }
}

/** 新项目 · 选目录 as a page. */
@Composable
fun NewProjectScreen() {
    val remote = LocalRemote.current
    val dirPicker by remember(remote) { remote.coreHost.watchDirPicker(NEW_PROJECT_PICKER_KEY) }
        .collectAsState(initial = DirPickerView.getDefaultInstance())
    LaunchedEffect(Unit) { remote.coreHost.openDirPicker(NEW_PROJECT_PICKER_KEY, forNewTask = true) }
    DisposableEffect(Unit) { onDispose { CleanupDraft.clear() } }
    PageScaffold(uiText(UiMessages.projectsNewChooseDirectory())) {
        CoreDirPickerBody(
            dirPicker,
            modifier = Modifier.weight(1f).padding(horizontal = 16.dp).padding(bottom = 8.dp),
        ) { machine, path ->
            if (machine.isNotEmpty()) {
                CleanupDraft.take(machine)?.let { prompt ->
                    val scope = newSessionDraftScope(path)
                    remote.openDraft(scope, machine)
                    remote.appendDraftText(scope, machine, prompt)
                }
            }
            remote.coreHost.addProject(path, NEW_PROJECT_PICKER_KEY)
        }
    }
}
