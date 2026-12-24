package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.wrapContentWidth
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.withResumed
import kotlinx.coroutines.launch
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.SessionCommandStatus
import io.github.lewin671.remoteagent.core.proto.SessionDockKind
import io.github.lewin671.remoteagent.core.proto.SessionModelSheetState
import io.github.lewin671.remoteagent.core.proto.SessionSimpleCommandKind
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import io.github.lewin671.remoteagent.proto.ApprovalMode

/** Approval mode picker rendered from [SessionViewModel.actions]. */
@Composable
fun ModeSheet(sid: String, vm: SessionViewModel, onClose: () -> Unit) {
    val copy = uiText()
    val p = pal
    val remote = LocalRemote.current
    var confirmFull by remember { mutableStateOf(false) }
    val actions = vm.actions
    val initialSeq = remember(sid) { actions.setMode.succeededSeq }
    LaunchedEffect(actions.setMode.succeededSeq) {
        if (actions.setMode.succeededSeq > initialSeq) onClose()
    }
    fun set(mode: ApprovalMode) {
        remote.setApprovalMode(sid, mode)
    }
    Sheet(onClose) {
        SheetHead(copy(UiMessages.modesTitle()))
        if (actions.hasModeTerminalNotice()) {
            Prose(uiText(actions.modeTerminalNotice), Modifier.padding(bottom = 10.dp))
        }
        val choices = actions.modeChoicesList
        SheetList {
            choices.forEachIndexed { i, c ->
                ListItem(
                    uiText(c.label),
                    uiText(c.note),
                    checked = c.selected,
                    enabled = c.enabled,
                    danger = c.danger,
                    last = i == choices.size - 1,
                    onClick = {
                        if (c.confirmRequired) confirmFull = true
                        else set(c.mode)
                    },
                )
            }
        }
        if (actions.hasModeFooterText()) Hint(uiText(actions.modeFooterText))
        if (actions.hasModeErrorText()) Hint(uiText(actions.modeErrorText), color = p.red)
    }
    if (confirmFull) {
        Alert(
            copy(UiMessages.modesFullTitle()),
            copy(UiMessages.modesFullCurrentNote()),
            copy(UiMessages.modesSwitch()),
            danger = true,
            onDismiss = { confirmFull = false },
        ) {
            confirmFull = false
            set(ApprovalMode.APPROVAL_MODE_FULL_ACCESS)
        }
    }
}

private fun limitCodePoints(text: String, max: Int): String {
    if (max <= 0) return text
    var count = 0
    var i = 0
    while (i < text.length && count < max) {
        i += Character.charCount(text.codePointAt(i))
        count++
    }
    return if (i < text.length) text.substring(0, i) else text
}

/** 重命名会话. [fallbackTitle] stands in for the title until the session has been read. */
@Composable
fun RenameDialog(sid: String, vm: SessionViewModel, fallbackTitle: String = "", onClose: () -> Unit) {
    val copy = uiText()
    val remote = LocalRemote.current
    val slot = vm.actions.rename
    val initialSeq = remember(sid) { slot.succeededSeq }
    LaunchedEffect(slot.succeededSeq) {
        if (slot.succeededSeq > initialSeq) onClose()
    }
    InputAlert(
        title = copy(UiMessages.sessionRenameTitle()),
        initial = limitCodePoints((if (vm.header.found) uiText(vm.header.title) else fallbackTitle).trim(), vm.actions.renameMaxCodePoints),
        placeholder = copy(UiMessages.sessionTitleLabel()),
        note = copy(UiMessages.sessionAutoTitleHint()),
        error = if (vm.actions.hasRenameErrorText()) uiText(vm.actions.renameErrorText) else "",
        busy = slot.busy || slot.status == SessionCommandStatus.SESSION_COMMAND_STATUS_PENDING,
        clean = { limitCodePoints(it, vm.actions.renameMaxCodePoints) },
        onDismiss = onClose,
    ) { remote.renameSession(sid, it) }
}

@Composable
fun ContextBox(
    percent: Int,
    detail: String,
    action: String?,
    onAction: () -> Unit,
    enabled: Boolean = true,
    highContextWarning: Boolean = false,
) {
    val p = pal
    Row(
        Modifier.fillMaxWidth().clip(Radii.R22).background(p.groupSurface()).padding(start = 16.dp, end = 10.dp, top = 14.dp, bottom = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Text("$percent%", style = T.h22, color = if (highContextWarning) p.waitInk else p.ink)
            Text(detail, style = T.s13, color = p.ink2)
        }
        if (action != null) {
            Box(Modifier.heightIn(min = 48.dp).clickable(enabled = enabled, onClick = onAction).padding(horizontal = 6.dp), contentAlignment = Alignment.Center) {
                Text(action, style = T.s15b, color = if (enabled) p.link else p.ink2)
            }
        }
    }
}

/** 会话设置: the context and 压缩, the reasoning effort, the model, and the way to 用量与速度. */
@Composable
fun ModelSheet(sid: String, vm: SessionViewModel, onOpenUsage: (() -> Unit)? = null, onClose: () -> Unit) {
    val copy = uiText()
    val p = pal
    val remote = LocalRemote.current
    var all by remember { mutableStateOf(false) }

    val actions = vm.actions
    val header = vm.header
    val modelSlot = actions.setModel
    val compactSlot = actions.compact
    val initialModelSeq = remember(sid) { modelSlot.succeededSeq }
    val initialCompactSeq = remember(sid) { compactSlot.succeededSeq }
    val compactBusy = compactSlot.busy || compactSlot.status == SessionCommandStatus.SESSION_COMMAND_STATUS_PENDING

    LaunchedEffect(remote, sid) { remote.openSession(sid, refreshModels = true) }
    LaunchedEffect(modelSlot.succeededSeq) {
        if (modelSlot.succeededSeq > initialModelSeq) onClose()
    }
    LaunchedEffect(compactSlot.succeededSeq) {
        if (compactSlot.succeededSeq > initialCompactSeq) onClose()
    }

    fun setModel(slug: String, effort: String) {
        remote.setSessionModel(sid, slug, effort)
    }

    Sheet(onClose) {
        SheetHead(copy(UiMessages.sessionSettings()))
        if (header.hasContext) {
            ContextBox(
                header.contextPercent,
                uiText(header.contextText),
                if (compactBusy) copy(UiMessages.sessionCompacting()) else copy(UiMessages.sessionCompact()),
                enabled = actions.canCompact,
                highContextWarning = header.highContextWarning,
                onAction = {
                    remote.sessionSimpleCommand(sid, SessionSimpleCommandKind.SESSION_SIMPLE_COMMAND_KIND_COMPACT)
                },
            )
            if (actions.hasCompactNoteText()) {
                Hint(uiText(actions.compactNoteText))
            }
            if (actions.hasCompactErrorText()) {
                Hint(uiText(actions.compactErrorText), color = p.red)
            }
        }
        val belowContext = Modifier.padding(top = if (header.hasContext) 12.dp else 0.dp)
        when (actions.modelSheetState) {
            // What the session runs with where its CLI cannot change it: read, not chosen.
            SessionModelSheetState.SESSION_MODEL_SHEET_STATE_LOCKED -> {
                val rows = listOf(UiMessages.modelsTitle() to actions.lockedModelLabel) + if (actions.hasLockedOrchestrator) listOf(
                    UiMessages.modelsOrchestratorPlanner() to actions.lockedOrchestratorPlanner,
                    UiMessages.modelsOrchestratorExecutor() to actions.lockedOrchestratorExecutor,
                ) else listOf(UiMessages.modelsEffort() to actions.lockedEffortLabel)
                GroupCard(belowContext, rows.map { (name, value) -> { GRow(copy(name), uiText(value)) } })
            }
            else -> {
                if (actions.hasModelsError()) {
                    Notice(
                        uiText(actions.modelsError),
                        belowContext,
                        tone = NoticeTone.ERROR,
                        action = uiText(UiMessages.commonRetry()),
                        onAction = { remote.openSession(sid, refreshModels = true) },
                    )
                }
                if (actions.modelSheetState == SessionModelSheetState.SESSION_MODEL_SHEET_STATE_LOADING) {
                    LoadingRow(copy(UiMessages.sessionReadingModels()))
                } else if (actions.modelSheetState != SessionModelSheetState.SESSION_MODEL_SHEET_STATE_ERROR) {
                    val efforts = actions.effortChoicesList
                    if (efforts.isNotEmpty()) {
                        FieldLabel(copy(UiMessages.modelsEffort()))
                        LevelSegments(efforts.map { uiText(it.label) }, efforts.indexOfFirst { it.selected }, actions.canSwitchModel) { setModel("", efforts[it].id) }
                    }
                    val folded = actions.foldedModelChoicesList
                    val shown = if (all || folded.isEmpty()) actions.modelChoicesList else folded
                    val more = !all && actions.hasMoreModels
                    FieldLabel(copy(UiMessages.modelsTitle()))
                    SheetList {
                        shown.forEachIndexed { i, m ->
                            ListItem(
                                m.displayName,
                                small = uiText(m.note),
                                checked = m.selected,
                                enabled = actions.canSwitchModel,
                                last = i == shown.lastIndex && !more,
                                onClick = { if (!m.selected) setModel(m.slug, "") },
                            )
                        }
                        if (more) AllModelsRow { all = true }
                    }
                    if (efforts.isEmpty() && actions.hasEffortNote()) Hint(uiText(actions.effortNote))
                }
            }
        }
        if (actions.hasModelFooterText()) Hint(uiText(actions.modelFooterText))
        if (actions.hasModelSwitchingText()) Hint(uiText(actions.modelSwitchingText))
        if (actions.hasModelErrorText()) Hint(uiText(actions.modelErrorText), color = p.red)
        if (actions.hasUsageEntry() && actions.usageEntry.visible) {
            val usage = actions.usageEntry
            val open = onOpenUsage?.takeIf { usage.supported }
            GroupCard(
                Modifier.padding(top = 20.dp),
                listOf {
                    if (usage.loading) GRow(copy(UiMessages.sessionUsageEntryTitle()), trailing = { Spinner(p.ink2, size = 15.dp) })
                    else GRow(
                        copy(UiMessages.sessionUsageEntryTitle()),
                        uiText(usage.valueText).ifEmpty { null },
                        onClick = { onClose(); open?.invoke() },
                        chevron = true,
                        enabled = open != null,
                        sub = uiText(usage.subtitle).ifEmpty { null },
                    )
                },
            )
            val foot = uiText(usage.footnote)
            if (foot.isNotEmpty()) Hint(foot)
        }
    }
}

@Composable
fun ApprovalPage(sid: String, aid: String) {
    val copy = uiText()
    val remote = LocalRemote.current
    LaunchedEffect(remote, sid) { remote.openSession(sid) }
    val vm by remote.watchSession(sid).collectAsState(initial = SessionViewModel.getDefaultInstance())
    val p = pal
    val dock = vm.dock
    val hasApproval = dock.hasItem && dock.kind == SessionDockKind.SESSION_DOCK_KIND_APPROVAL &&
        (aid.isEmpty() || dock.approval.approvalId == aid)
    val a = if (hasApproval) dock.approval else null
    var reason by Drafts.of("deny:$aid")
    val context = LocalContext.current
    val nav = LocalNav.current
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    // Answered here, it goes back to the session, as a question's page does. Handled elsewhere or out of time, it stays and says so.
    var decided by remember(aid) { mutableStateOf(false) }
    LaunchedEffect(a == null, decided) { if (a == null && decided) lifecycle.withResumed { nav.back() } }

    PageScaffold(copy(UiMessages.approvalDetails()), subtitle = uiText(vm.header.title).ifEmpty { null }, grouped = false) {
        if (a == null) {
            if (decided) return@PageScaffold
            PageNote(if (vm.timeline.loaded) copy(UiMessages.sessionApprovalResolved()) else copy(UiMessages.projectsReadingDirectory()))
            if (vm.timeline.loaded && reason.isNotEmpty()) {
                Column(Modifier.fillMaxWidth().verticalScrollFaded().padding(horizontal = 16.dp)) {
                    Code(reason)
                    TextAction(
                        uiText(UiMessages.commonCopy()),
                        { copyText(context, reason) },
                        alignment = Alignment.Center,
                    )
                }
            }
            return@PageScaffold
        }
        val decision = rememberApprovalReply(sid, a.approvalId, dock.command, fromPage = true) { decided = true }
        val actions = a.pageActions
        val bodyVersion = actions.bodyVersion
        val card = Modifier.padding(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 16.dp)
        if (actions.showSubmitted) {
            ApprovalSubmitted(uiText(dock.title), decision, card, agent = vm.header.agent)
            return@PageScaffold
        }
        val scrollState = key(a.approvalId, bodyVersion) { rememberScrollState() }
        var scrollMeasured by remember(a.approvalId, bodyVersion) { mutableStateOf(false) }
        val scope = rememberCoroutineScope()
        LaunchedEffect(scrollMeasured, scrollState.value, scrollState.maxValue, a.approvalId, bodyVersion) {
            if (scrollMeasured && bodyVersion.isNotEmpty() && !dock.isSkeleton) {
                val overflows = scrollState.maxValue > 0
                val atBottom = !overflows || scrollState.value >= scrollState.maxValue - 4
                remote.reportApprovalLayout(sid, a.approvalId, isPage = true, bodyVersion = bodyVersion, measured = true, overflows = overflows, atBottom = atBottom)
            }
        }
        DisposableEffect(sid, a.approvalId, bodyVersion) {
            onDispose {
                if (bodyVersion.isNotEmpty()) {
                    remote.reportApprovalLayout(sid, a.approvalId, isPage = true, bodyVersion = bodyVersion, measured = false, overflows = false, atBottom = false)
                }
            }
        }
        DarkCard(Modifier.weight(1f, fill = false).then(card)) {
            DarkCardHead(uiText(dock.title), uiText(dock.meta), uiText(dock.timeLeftPlain), hot = dock.urgent, agent = vm.header.agent)
            if (dock.isSkeleton) {
                Text(copy(UiMessages.sessionSkeleton()), style = T.s15, color = CardInk.text2, modifier = Modifier.padding(top = 12.dp))
                return@DarkCard
            }
            Column(
                Modifier.weight(1f, fill = false)
                    .onGloballyPositioned { scrollMeasured = true }
                    .scrollEdgeFades(scrollState).verticalScroll(scrollState),
            ) { ApprovalContent(a) }
            ApprovalButtons(
                approvalId = a.approvalId,
                d = decision,
                actions = actions,
                onDenying = { remote.editApprovalDeny(sid, a.approvalId, it) },
                locked = dock.locked,
                alwaysLabel = uiText(a.alwaysLabel),
                denyPlaceholder = uiText(a.denyReasonPlaceholder),
                onScrollToBottom = { scope.launch { scrollState.animateScrollTo(scrollState.maxValue) } },
            )
        }
    }
}

@Composable
fun PlanPage(sid: String) {
    val copy = uiText()
    val remote = LocalRemote.current
    val nav = LocalNav.current
    LaunchedEffect(remote, sid) { remote.openSession(sid) }
    val vm by remote.watchSession(sid).collectAsState(initial = SessionViewModel.getDefaultInstance())
    val hasPlan = vm.dock.hasItem && vm.dock.kind == SessionDockKind.SESSION_DOCK_KIND_PLAN
    val timelinePlan = vm.timeline.itemsList.asReversed().firstOrNull {
        it.kindCase == io.github.lewin671.remoteagent.core.proto.SessionTimelineItem.KindCase.PLAN &&
            it.plan.markdown.isNotEmpty()
    }?.plan
    PageScaffold(copy(UiMessages.modesPlan()), subtitle = uiText(vm.header.title).ifEmpty { null }, grouped = false) {
        if (!hasPlan) {
            if (timelinePlan != null) {
                Column(Modifier.weight(1f).verticalScrollFaded().padding(horizontal = 16.dp)) {
                    Markdown(
                        rememberResolvedMarkdown(timelinePlan.document, timelinePlan.hasDocument(), timelinePlan.markdown),
                        bleed = 16.dp,
                    )
                }
            } else {
                val absent = vm.header.absentStage == io.github.lewin671.remoteagent.core.proto.SessionOpeningStage.SESSION_OPENING_STAGE_MISSING ||
                    vm.header.absentStage == io.github.lewin671.remoteagent.core.proto.SessionOpeningStage.SESSION_OPENING_STAGE_LOOKUP_FAILED
                val note = if (absent) {
                    uiText(vm.header.absentTitle).ifEmpty { copy(UiMessages.commonCannotFindThisSession()) }
                } else {
                    copy(UiMessages.projectsReadingDirectory())
                }
                PageNote(note)
            }
            return@PageScaffold
        }
        val plan = vm.dock.plan
        val md = plan.markdown
        if (vm.dock.isSkeleton || md.isEmpty()) {
            PageNote(copy(UiMessages.sessionSkeleton()))
            return@PageScaffold
        }
        Column(Modifier.weight(1f).verticalScrollFaded().padding(horizontal = 16.dp)) {
            Markdown(rememberResolvedMarkdown(plan.document, plan.hasDocument(), md), bleed = 16.dp)
        }
        Column(Modifier.padding(horizontal = 14.dp).padding(top = 8.dp, bottom = 16.dp)) {
            PlanButtons(sid, vm, full = true, onCard = false) { nav.back() }
        }
    }
}

@Composable
fun PageScaffold(
    title: String,
    subtitle: String? = null,
    action: (@Composable () -> Unit)? = null,
    onBack: (() -> Unit)? = null,
    wrapTitle: Boolean = false,
    subtitleDot: io.github.lewin671.remoteagent.core.proto.MachineStatusDot? = null,
    grouped: Boolean = true,
    wall: WallKind = WallKind.READ,
    content: @Composable ColumnScope.() -> Unit,
) {
    val back = onBack ?: LocalNav.current.back
    if (onBack != null) androidx.activity.compose.BackHandler(onBack = onBack)
    Column(Modifier.fillMaxSize().pageWall(wall).imePadding()) {
        PageBar(title, back, subtitle = subtitle, right = action, wrapTitle = wrapTitle, subtitleDot = subtitleDot)
        Column(Modifier.weight(1f).fillMaxWidth().readableColumn(), content = content)
    }
}

/** One column in the middle of a wide window: 640 of cards and the 16 at each side of them. */
fun Modifier.readableColumn(max: Dp = 672.dp): Modifier =
    wrapContentWidth(Alignment.CenterHorizontally).widthIn(max = max).fillMaxWidth()

@Composable
fun PageNote(text: String) {
    Text(
        text,
        style = T.s13.copy(lineBreak = LineBreak.Heading),
        color = pal.ink2,
        textAlign = TextAlign.Center,
        modifier = Modifier.fillMaxWidth().padding(24.dp),
    )
}
