package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.agentName
import io.github.lewin671.remoteagent.core.draftScopeStorageKey
import io.github.lewin671.remoteagent.core.newSessionDraftScope
import io.github.lewin671.remoteagent.core.proto.AttachmentDraftView
import io.github.lewin671.remoteagent.core.proto.HomeViewModel
import io.github.lewin671.remoteagent.core.proto.NewSessionViewModel
import io.github.lewin671.remoteagent.core.proto.NoticeActionKind

/** The session shown beside the home list in a wide window, which its sidebar row highlights with `sel`. */
val LocalSelectedSession = compositionLocalOf<String?> { null }

/** Whether the window is wide enough for the floating sidebar and main area (`design.md` §5): `840dp`. */
@Composable
fun wideWindow(): Boolean = LocalConfiguration.current.screenWidthDp.dp >= WIDE_WINDOW_MIN_WIDTH

/** `design.md` §3: wide sidebar is inset `8dp` on all sides, `292dp` wide, radius `16dp`. */
internal val SidebarWidth = 292.dp
internal val SidebarInset = 8.dp

/**
 * Wide layout (`>= 840dp`, `design.md` §3 & §5, `home.html` `wHome` / `wSes`):
 * - `wallWide` is painted **once** across the entire window.
 * - Left sidebar floats on `side` glass (`8dp` inset, `292dp` wide, radius `16dp`).
 * - Main area sits directly on `wallWide` without a panel border; when no session is open, it
 *   shows the centered `680dp` `"在 <Mac> 的 <project> 用 <CLI>"` prompt and `dock` composer card.
 */
@Composable
fun HomeOrWide(onProjectRoute: (((String) -> Unit)?) -> Unit = {}) {
    if (!wideWindow()) {
        DisposableEffect(onProjectRoute) {
            onProjectRoute(null)
            onDispose {}
        }
        return HomeScreen()
    }
    val remote = LocalRemote.current
    val homeVm by remote.homeView.collectAsState()
    val nav = LocalNav.current
    var main by rememberSaveable { mutableStateOf<String?>(null) }
    DisposableEffect(onProjectRoute) {
        onProjectRoute { main = "n$it" }
        onDispose { onProjectRoute(null) }
    }
    val here = nav.copy(
        session = { main = "s$it" },
        startedSession = { main = "s$it" },
        sessionTerminal = { OpenTerminal.requested[it] = true; main = "s$it" },
        project = { main = "n$it" },
        projectNew = { main = "n$it" },
        settings = { main = "g" },
    )
    HomeWideLayout(
        homeVm = homeVm,
        main = main,
        onMainChange = { main = it },
        hereNav = here,
    )
}

@Composable
internal fun HomeWideLayout(
    homeVm: HomeViewModel,
    main: String?,
    onMainChange: (String?) -> Unit,
    hereNav: Nav = LocalNav.current,
    wideComposerOverride: NewSessionViewModel? = null,
) {
    val p = pal
    val reduce = LocalReduceTransparency.current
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
                LocalSelectedSession provides main?.takeIf { it.startsWith("s") }?.drop(1),
                LocalSidebar provides true,
            ) {
                Box(
                    Modifier
                        .padding(
                            start = SidebarInset,
                            top = SidebarInset,
                            bottom = SidebarInset,
                        )
                        .width(SidebarWidth)
                        .fillMaxHeight()
                        .shadow(16.dp, Radii.R16, clip = false, ambientColor = p.dropShadow, spotColor = p.dropShadow)
                        .clip(Radii.R16)
                        .background(if (reduce) p.pop else p.side)
                        .rim(p.dark, Radii.R16),
                ) {
                    HomeScreenContent(homeVm, sidebar = true)
                }
            }
            Box(Modifier.weight(1f).fillMaxHeight()) {
                CompositionLocalProvider(LocalNav provides hereNav.copy(back = { onMainChange(null) })) {
                    key(main) {
                        val arg = main?.drop(1).orEmpty()
                        when (main?.firstOrNull()) {
                            's' -> SessionScreen(arg)
                            'g' -> SettingsScreen()
                            'n' -> WideNewSessionLanding(
                                homeVm = homeVm,
                                requestedProjectKey = arg,
                                viewOverride = wideComposerOverride,
                                onPickProject = { nextKey -> onMainChange("n$nextKey") },
                            )
                            else -> WideNewSessionLanding(
                                homeVm = homeVm,
                                requestedProjectKey = "",
                                viewOverride = wideComposerOverride,
                                onPickProject = { nextKey -> onMainChange("n$nextKey") },
                            )
                        }
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun WideNewSessionLanding(
    homeVm: HomeViewModel,
    requestedProjectKey: String,
    viewOverride: NewSessionViewModel? = null,
    onPickProject: (String) -> Unit,
) {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val p = pal
    val copy = uiText()

    val firstListedProjectKey = homeVm.sidebarProjects.pinnedList.firstOrNull()?.key
        ?: homeVm.sidebarProjects.othersList.firstOrNull()?.key
        ?: ""
    val effectiveKey = requestedProjectKey.ifEmpty { homeVm.scopeKey.ifEmpty { firstListedProjectKey } }

    if (viewOverride == null && effectiveKey.isEmpty() && !homeVm.canStart) {
        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            if (homeVm.hasEmpty() && (homeVm.empty.message.isCoreTextNotEmpty() || homeVm.empty.canAddDevice || homeVm.empty.canRetry)) {
                EmptyHomeView(
                    empty = homeVm.empty,
                    onPair = nav.pair,
                    onRetry = { remote.coreHost.retryHomeLoad() },
                    modifier = Modifier.widthIn(max = 460.dp),
                )
            } else {
                Text(copy(UiMessages.homeAndroidSelectSession()), style = T.s15, color = p.ink2)
            }
        }
        return
    }

    val liveView = if (viewOverride != null) {
        viewOverride
    } else {
        val initialView = remember(remote, effectiveKey) { remote.coreHost.snapshotNewSessionView(effectiveKey) }
        LaunchedEffect(effectiveKey) {
            if (effectiveKey.isNotEmpty()) remote.coreHost.openNewSession(effectiveKey)
        }
        DisposableEffect(remote, effectiveKey) {
            onDispose {
                if (effectiveKey.isNotEmpty()) remote.coreHost.closeNewSession(effectiveKey)
            }
        }
        val rawView by remote.newSessionView.collectAsState()
        if (effectiveKey.isEmpty() || rawView.projectKey == effectiveKey) rawView else initialView
    }

    val key = liveView.projectKey.ifEmpty { effectiveKey }
    val cfg = liveView.config
    val scope = remember(key) { newSessionDraftScope(key) }
    val scopeKey = remember(scope) { draftScopeStorageKey(scope) }
    val draft = if (liveView.hasDraft()) liveView.draft else AttachmentDraftView.getDefaultInstance()

    if (viewOverride == null) {
        LaunchedEffect(remote, key, cfg.machineId) {
            if (key.isNotEmpty()) remote.openDraft(scope, cfg.machineId)
        }
    }

    val (text, onText) = rememberDraftTextState(scopeKey, draft.text, draft.textRevision) { next ->
        if (viewOverride == null && key.isNotEmpty()) remote.setDraftText(scope, next)
    }
    val pickImage = rememberImagePicker(draft, scope, remote)
    val docPicker = rememberDocumentPicker(draft, scope, remote, supportsFiles = liveView.supportsFiles)

    var pickProjectOpen by remember { mutableStateOf(false) }
    var machineSheetOpen by remember { mutableStateOf(false) }
    var agentSheetOpen by remember { mutableStateOf(false) }
    var modelSheetOpen by remember { mutableStateOf(false) }

    val projectLabel = uiText(liveView.projectName).ifEmpty {
        uiText(homeVm.scopeTitle).ifEmpty { copy(UiMessages.homeAllProjects()) }
    }
    val machineLabel = liveView.machineName
    val cliLabel = liveView.availableAgentsList.firstOrNull { it.selected }?.displayName
        ?.takeIf { it.isNotEmpty() }
        ?: liveView.agentName.ifEmpty { agentName(cfg.agent, copy = copy) }
    val baseModel = uiText(liveView.modelLabel)
    val suffix = liveView.orchestratorSummary.ifEmpty { liveView.effortLabel }
    val modelSummary = when {
        baseModel.isNotEmpty() && suffix.isNotEmpty() -> "$baseModel · $suffix"
        baseModel.isNotEmpty() -> baseModel
        else -> copy(UiMessages.newSessionDefaultModel())
    }
    val canStart = liveView.canStart && (text.isNotBlank() || draft.itemsCount > 0)

    fun submit() {
        if (!liveView.canStart) return
        remote.coreHost.submitNewSession(projectKey = key, autoModeSupported = true)
    }

    Box(Modifier.fillMaxSize().padding(horizontal = 32.dp), contentAlignment = Alignment.Center) {
        Column(Modifier.widthIn(max = 680.dp).fillMaxWidth()) {
            WidePromptHeading(
                machineName = machineLabel,
                machineSelectable = liveView.machineSelectable,
                projectName = projectLabel,
                cliName = cliLabel,
                onPickMachine = { machineSheetOpen = true },
                onPickProject = { pickProjectOpen = true },
                onPickCli = { agentSheetOpen = true },
            )
            Spacer(Modifier.height(18.dp))
            Column(
                Modifier
                    .fillMaxWidth()
                    .floating(p, Radii.R22)
                    .clip(Radii.R22)
                    .background(p.card)
                    .rim(p.dark, Radii.R22)
                    .padding(start = 19.dp, end = 10.dp, top = 16.dp, bottom = 10.dp)
                    .testTag("wide-new-composer"),
            ) {
                val placeholderText = if (liveView.hasPromptPlaceholder()) {
                    uiText(liveView.promptPlaceholder)
                } else {
                    copy(UiMessages.newSessionPrompt())
                }
                BasicTextField(
                    value = text,
                    onValueChange = onText,
                    modifier = Modifier.fillMaxWidth().heightIn(min = 54.dp),
                    textStyle = T.s17.copy(color = p.ink),
                    cursorBrush = SolidColor(p.link),
                    maxLines = 8,
                    decorationBox = { inner ->
                        Box(Modifier.fillMaxWidth()) {
                            if (text.isEmpty()) {
                                Text(placeholderText, style = T.s17, color = p.ink2)
                            }
                            inner()
                        }
                    },
                )
                AttachmentDraftStrip(draft = draft, scope = scope, remote = remote)
                if (liveView.noticesCount > 0) {
                    Column(Modifier.padding(top = 8.dp, end = 8.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        for (n in liveView.noticesList) {
                            NewSessionNoticeRow(
                                n = n,
                                onAction = { act ->
                                    when (act) {
                                        NoticeActionKind.NOTICE_ACTION_KIND_RETRY_START -> submit()
                                        NoticeActionKind.NOTICE_ACTION_KIND_ABANDON_START -> remote.coreHost.abandonNewSessionStart(key)
                                        NoticeActionKind.NOTICE_ACTION_KIND_CHANGE_MACHINE -> machineSheetOpen = true
                                        NoticeActionKind.NOTICE_ACTION_KIND_CHANGE_MODEL -> modelSheetOpen = true
                                        NoticeActionKind.NOTICE_ACTION_KIND_OPEN_MACHINE_SETTINGS -> nav.device(n.targetMachineId.ifEmpty { cfg.machineId })
                                        NoticeActionKind.NOTICE_ACTION_KIND_RETRY_SAVE_CONFIG -> remote.coreHost.retryNewSessionSaveConfig(key)
                                        NoticeActionKind.NOTICE_ACTION_KIND_READD_PROJECT -> remote.coreHost.addProject(key)
                                        NoticeActionKind.NOTICE_ACTION_KIND_OPEN_DISK_USAGE -> nav.machineStatus(n.targetMachineId.ifEmpty { cfg.machineId })
                                        NoticeActionKind.NOTICE_ACTION_KIND_RETRY_READ_SETTINGS -> remote.coreHost.retryNewSessionModels(key)
                                        NoticeActionKind.NOTICE_ACTION_KIND_ENABLE_AGENT -> nav.deviceForAgent(n.targetMachineId.ifEmpty { cfg.machineId }, n.targetAgent)
                                        else -> Unit
                                    }
                                },
                                onChooseOfflineMachine = { machineId -> remote.coreHost.selectNewSessionMachine(machineId) },
                            )
                        }
                    }
                }
                Row(
                    Modifier
                        .fillMaxWidth()
                        .padding(top = 18.dp)
                        .offset(x = (-9).dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Box(
                        Modifier
                            .size(36.dp)
                            .scaleClickable(
                                enabled = draft.canAttach,
                                shape = CircleShape,
                                minTouchSize = 40.dp,
                                onClick = { pickImage?.invoke() ?: docPicker?.invoke() },
                            )
                            .semantics { contentDescription = copy(UiMessages.newSessionIosAttach()) },
                        contentAlignment = Alignment.Center,
                    ) {
                        Ic(Lucide.Plus, 19.dp, if (draft.canAttach) p.ink else p.ink3)
                    }
                    Row(
                        Modifier
                            .heightIn(min = 36.dp)
                            .scaleClickable(shape = Radii.Pill, minTouchSize = 40.dp) { modelSheetOpen = true }
                            .clip(Radii.Pill)
                            .padding(horizontal = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Text(modelSummary, style = T.s14b, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        Ic(Lucide.ChevronDown, 14.dp, p.ink2)
                    }
                    Spacer(Modifier.weight(1f))
                    Box(
                        Modifier
                            .offset(x = 9.dp)
                            .size(36.dp)
                            .scaleClickable(enabled = canStart, shape = CircleShape, minTouchSize = 40.dp) { submit() }
                            .clip(CircleShape)
                            .background(if (canStart) p.pri else p.soft)
                            .semantics { contentDescription = copy(UiMessages.newSessionAndroidStart()) },
                        contentAlignment = Alignment.Center,
                    ) {
                        Ic(Lucide.ArrowUp, 18.dp, if (canStart) p.priInk else p.ink)
                    }
                }
            }
        }
    }

    if (pickProjectOpen) {
        PickProjectSheet(
            homeVm.sidebarProjects,
            onClose = { pickProjectOpen = false },
            replace = true,
            onPickedOverride = { chosenKey ->
                pickProjectOpen = false
                onPickProject(chosenKey)
            },
        )
    }

    if (agentSheetOpen && liveView.availableAgentsCount > 0) {
        AdaptiveSheet(onClose = { agentSheetOpen = false }, maxWidth = 360.dp) {
            SheetHead(copy(UiMessages.newSessionChooseCli()))
            SheetList {
                liveView.availableAgentsList.forEachIndexed { i, opt ->
                    ListItem(
                        title = opt.displayName,
                        checked = opt.selected,
                        last = i == liveView.availableAgentsCount - 1,
                        onClick = {
                            agentSheetOpen = false
                            remote.coreHost.selectNewSessionAgent(opt.agent)
                        },
                    )
                }
            }
        }
    }

    if (modelSheetOpen) {
        AdaptiveSheet(onClose = { modelSheetOpen = false }, maxWidth = 420.dp) {
            NewTaskModelPanel(
                panel = liveView.modelPanel,
                onSelectModel = { model, effort, standardContext ->
                    remote.coreHost.selectNewSessionModel(model, effort, standardContext)
                },
                onRetryModels = { remote.coreHost.retryNewSessionModels(key) },
                onClose = { modelSheetOpen = false },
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
    }

    if (machineSheetOpen) {
        AdaptiveSheet(onClose = { machineSheetOpen = false }, maxWidth = 400.dp) {
            SheetHead(copy(UiMessages.commonMachine()))
            SheetList {
                val choices = liveView.modelPanel.machineChoicesList
                choices.forEachIndexed { i, mc ->
                    ListItem(
                        title = mc.name,
                        desc = uiText(mc.note).ifEmpty { null },
                        checked = mc.selected,
                        enabled = mc.online,
                        small = mc.disambiguator.ifEmpty { null },
                        last = i == choices.lastIndex,
                        onClick = {
                            remote.coreHost.selectNewSessionMachine(mc.machineId)
                            machineSheetOpen = false
                        },
                        trailing = { StatusMark(if (mc.online) MarkKind.ONLINE else MarkKind.OFF) },
                    )
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun WidePromptHeading(
    machineName: String,
    machineSelectable: Boolean,
    projectName: String,
    cliName: String,
    onPickMachine: () -> Unit,
    onPickProject: () -> Unit,
    onPickCli: () -> Unit,
) {
    val p = pal
    val headingStyle = ts(28.sp, FontWeight.SemiBold, 40f / 28f)
    val template = if (machineName.isNotEmpty()) {
        uiText(UiMessages.newSessionLocationMachineCli(machine = "\u0001", project = "\u0002", cli = "\u0003"))
    } else {
        uiText(UiMessages.newSessionLocationCli(project = "\u0002", cli = "\u0003"))
    }

    val tokens = remember(template) {
        buildList {
            val sb = StringBuilder()
            for (ch in template) {
                if (ch == '\u0001' || ch == '\u0002' || ch == '\u0003') {
                    if (sb.isNotEmpty()) {
                        add(sb.toString())
                        sb.clear()
                    }
                    add(ch.toString())
                } else {
                    sb.append(ch)
                }
            }
            if (sb.isNotEmpty()) add(sb.toString())
        }
    }

    FlowRow(
        Modifier.padding(start = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        for (tok in tokens) {
            when (tok) {
                "\u0001" -> WidePromptChip(
                    value = machineName,
                    enabled = machineSelectable,
                    style = headingStyle,
                    onClick = onPickMachine,
                )
                "\u0002" -> WidePromptChip(
                    value = projectName,
                    enabled = true,
                    style = headingStyle,
                    onClick = onPickProject,
                )
                "\u0003" -> WidePromptChip(
                    value = cliName,
                    enabled = true,
                    style = headingStyle,
                    onClick = onPickCli,
                )
                else -> {
                    val trimmed = tok.trim()
                    if (trimmed.isNotEmpty()) {
                        Text(trimmed, style = headingStyle, color = p.ink2)
                    }
                }
            }
        }
    }
}

@Composable
private fun WidePromptChip(
    value: String,
    enabled: Boolean,
    style: androidx.compose.ui.text.TextStyle,
    onClick: () -> Unit,
) {
    val p = pal
    Row(
        Modifier
            .then(
                if (enabled) {
                    Modifier.scaleClickable(shape = Radii.R10, minTouchSize = 40.dp, onClick = onClick)
                } else {
                    Modifier
                },
            ),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        Text(value, style = style, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
        if (enabled) {
            Ic(Lucide.ChevronDown, 17.dp, p.ink.copy(alpha = 0.72f))
        }
    }
}
