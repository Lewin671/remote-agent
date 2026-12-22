package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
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
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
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
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.TextFieldValue
import kotlinx.coroutines.launch
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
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
            Text(
                uiText(actions.modeTerminalNotice),
                style = T.s12,
                color = p.ink2,
                modifier = Modifier.padding(bottom = 4.dp),
            )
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
        if (actions.hasModePermissionNotice()) Hint(uiText(actions.modePermissionNotice))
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

@Composable
fun RenameDialog(sid: String, vm: SessionViewModel, onClose: () -> Unit) {
    val copy = uiText()
    val p = pal
    val remote = LocalRemote.current
    val maxLen = vm.actions.renameMaxCodePoints
    val titleText = uiText(vm.header.title)
    val initial = remember(sid) { limitCodePoints(titleText.trim(), maxLen) }
    var value by remember { mutableStateOf(TextFieldValue(initial, TextRange(0, initial.length))) }
    val slot = vm.actions.rename
    val initialSeq = remember(sid) { slot.succeededSeq }
    val busy = slot.busy || slot.status == SessionCommandStatus.SESSION_COMMAND_STATUS_PENDING
    LaunchedEffect(slot.succeededSeq) {
        if (slot.succeededSeq > initialSeq) onClose()
    }
    val focus = remember { FocusRequester() }
    fun save() {
        if (busy) return
        remote.renameSession(sid, value.text)
    }
    Dialog(
        onDismissRequest = { if (!busy) onClose() },
        properties = DialogProperties(usePlatformDefaultWidth = false),
    ) {
        val window = LocalWindowInfo.current
        LaunchedEffect(window) {
            snapshotFlow { window.isWindowFocused }.collect { if (it) focus.requestFocus() }
        }
        Box(Modifier.fillMaxWidth().padding(horizontal = 30.dp).imePadding(), contentAlignment = Alignment.Center) {
            Column(
                Modifier.widthIn(max = 320.dp).fillMaxWidth().clip(Radii.R20).background(p.paper)
                    .padding(start = 16.dp, end = 16.dp, top = 18.dp, bottom = 12.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Text(copy(UiMessages.sessionRenameTitle()), style = T.s17b, color = p.ink, textAlign = TextAlign.Center, modifier = Modifier.padding(bottom = 12.dp))
                BasicTextField(
                    value,
                    { next ->
                        val capped = limitCodePoints(next.text, maxLen)
                        value = if (capped == next.text) next else next.copy(
                            text = capped,
                            selection = TextRange(
                                next.selection.start.coerceAtMost(capped.length),
                                next.selection.end.coerceAtMost(capped.length),
                            ),
                            composition = next.composition?.let { c ->
                                val s = c.start.coerceAtMost(capped.length)
                                val e = c.end.coerceAtMost(capped.length)
                                if (s < e) TextRange(s, e) else null
                            },
                        )
                    },
                    Modifier.fillMaxWidth().padding(bottom = 8.dp).focusRequester(focus),
                    textStyle = T.s15.copy(color = p.ink),
                    cursorBrush = SolidColor(p.blue),
                    singleLine = true,
                    keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
                    keyboardActions = KeyboardActions(onDone = { save() }),
                    decorationBox = { inner -> FieldBox { inner() } },
                )
                val err = if (vm.actions.hasRenameErrorText()) uiText(vm.actions.renameErrorText) else ""
                Text(
                    err.ifEmpty { copy(UiMessages.sessionAutoTitleHint()) },
                    style = T.s13,
                    color = if (err.isNotEmpty()) p.red else p.ink2,
                    textAlign = TextAlign.Center,
                    modifier = Modifier.padding(bottom = 14.dp),
                )
                Btns {
                    PillButton(uiText(UiMessages.commonCancel()), onClose, Modifier.weight(1f), enabled = !busy)
                    PillButton(uiText(UiMessages.commonSave()), { save() }, Modifier.weight(1f), ButtonKind.INK, enabled = !busy)
                }
            }
        }
    }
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
        Modifier.fillMaxWidth().clip(Radii.R14).background(if (LocalOnSoft.current) p.raised else p.gbg).padding(12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Text("$percent%", style = T.h22, color = if (highContextWarning) p.orangeInk else p.ink)
            Text(detail, style = T.s13, color = p.ink2)
        }
        if (action != null) {
            Box(Modifier.heightIn(min = 44.dp).clickable(enabled = enabled, onClick = onAction).padding(horizontal = 6.dp), contentAlignment = Alignment.Center) {
                Text(action, style = T.s15b, color = if (enabled) p.blue else p.ink2)
            }
        }
    }
}

@Composable
fun ChoiceGrid(
    items: List<String>,
    selected: String?,
    enabled: Boolean,
    label: (String) -> String = { it },
    onPick: (String) -> Unit,
) {
    val p = pal
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        for (row in items.chunked(3)) Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            for (e in row) {
                val on = e == selected
                Box(
                    Modifier.weight(1f).heightIn(min = 44.dp).clip(Radii.R14)
                        .background(if (on) p.fill else p.gbg)
                        .then(if (on) Modifier.border(1.dp, p.blue, Radii.R14) else Modifier)
                        .clickable(enabled = enabled) { onPick(e) },
                    contentAlignment = Alignment.Center,
                ) {
                    Text(label(e), style = T.s13, color = if (on) p.blue else if (enabled) p.ink else p.ink2)
                }
            }
            repeat(3 - row.size) { Box(Modifier.weight(1f)) }
        }
    }
}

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
        FieldLabel(copy(UiMessages.modelsTitle()), Modifier.padding(top = 2.dp))
        when (actions.modelSheetState) {
            SessionModelSheetState.SESSION_MODEL_SHEET_STATE_LOCKED -> {
                SheetList {
                    ListItem(uiText(actions.lockedModelLabel), small = copy(UiMessages.sessionModelLocked()), enabled = false, last = true, onClick = null)
                }
                if (actions.hasLockedOrchestrator) {
                    FieldLabel(copy(UiMessages.modelsOrchestratorPairTitle()))
                    val lines = listOfNotNull(
                        if (actions.hasLockedOrchestratorPlanner()) uiText(actions.lockedOrchestratorPlanner).ifEmpty { null } else null,
                        if (actions.hasLockedOrchestratorExecutor()) uiText(actions.lockedOrchestratorExecutor).ifEmpty { null } else null,
                    )
                    SheetList {
                        ListItem(
                            lines.joinToString("\n"),
                            small = copy(UiMessages.sessionEffortLocked()),
                            enabled = false,
                            last = true,
                            onClick = null,
                        )
                    }
                } else {
                    FieldLabel(copy(UiMessages.modelsEffort()))
                    SheetList {
                        ListItem(uiText(actions.lockedEffortLabel), small = copy(UiMessages.sessionEffortLocked()), enabled = false, last = true, onClick = null)
                    }
                }
            }
            else -> {
                if (actions.hasModelsError()) {
                    Notice(
                        uiText(actions.modelsError),
                        tone = NoticeTone.ERROR,
                        action = uiText(UiMessages.commonRetry()),
                        onAction = { remote.openSession(sid, refreshModels = true) },
                    )
                }
                if (actions.modelSheetState == SessionModelSheetState.SESSION_MODEL_SHEET_STATE_LOADING) {
                    Text(copy(UiMessages.sessionReadingModels()), style = T.s13, color = p.ink2, modifier = Modifier.padding(vertical = 12.dp))
                } else if (actions.modelSheetState != SessionModelSheetState.SESSION_MODEL_SHEET_STATE_ERROR) {
                    val offered = actions.modelChoicesList
                    val folded = actions.foldedModelChoicesList
                    val list = if (all || folded.isEmpty()) offered else folded
                    if (list.isNotEmpty()) {
                        SheetList {
                            list.forEachIndexed { i, m ->
                                ListItem(
                                    m.displayName,
                                    small = uiText(m.note).ifEmpty { null },
                                    checked = m.selected,
                                    enabled = actions.canSwitchModel,
                                    last = i == list.size - 1,
                                    onClick = { if (!m.selected) setModel(m.slug, "") },
                                )
                            }
                        }
                    }
                    if (!all && actions.hasMoreModels) AllModels { all = true }
                    val efforts = actions.effortChoicesList
                    if (efforts.isNotEmpty()) {
                        FieldLabel(copy(UiMessages.modelsEffort()))
                        val labels = efforts.associate { it.id to uiText(it.label) }
                        ChoiceGrid(
                            efforts.map { it.id },
                            efforts.firstOrNull { it.selected }?.id,
                            actions.canSwitchModel,
                            label = { id -> labels[id] ?: id },
                        ) { setModel("", it) }
                    } else if (actions.hasEffortNote()) {
                        FieldLabel(copy(UiMessages.modelsEffort()))
                        Hint(uiText(actions.effortNote))
                    }
                }
            }
        }
        if (actions.hasModelFooterText()) Hint(uiText(actions.modelFooterText))
        if (actions.hasModelSwitchingText()) Hint(uiText(actions.modelSwitchingText))
        if (actions.hasModelErrorText()) Hint(uiText(actions.modelErrorText), color = p.red)
        if (actions.hasUsageEntry() && actions.usageEntry.visible) {
            val ue = actions.usageEntry
            val titleText = copy(UiMessages.sessionUsageEntryTitle())
            val valText = uiText(ue.valueText)
            val sub = uiText(ue.subtitle)
            val foot = uiText(ue.footnote)
            val canNav = ue.supported && onOpenUsage != null
            val a11yLabel = listOf(titleText, sub, valText).filter { it.isNotEmpty() }.joinToString(" · ")
            androidx.compose.foundation.layout.Spacer(Modifier.heightIn(min = 8.dp))
            SheetList {
                Row(
                    Modifier.fillMaxWidth()
                        .heightIn(min = 50.dp)
                        .then(
                            if (canNav) Modifier.clickable(role = Role.Button) {
                                onClose()
                                onOpenUsage?.invoke()
                            } else Modifier,
                        )
                        .semantics(mergeDescendants = true) {
                            contentDescription = a11yLabel
                        }
                        .padding(horizontal = 18.dp, vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Column(Modifier.weight(1f)) {
                        Text(titleText, style = T.s17, color = if (canNav) p.ink else p.ink2)
                        if (sub.isNotEmpty()) {
                            Text(sub, style = T.s13, color = p.ink2)
                        }
                    }
                    if (valText.isNotEmpty()) {
                        Text(valText, style = T.s15.digits(), color = p.ink2)
                    }
                    if (canNav) {
                        Arrow(p.ink3, T.s15)
                    }
                }
            }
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
    val subtitle = listOfNotNull(
        uiText(vm.header.title).ifEmpty { null },
        if (a != null) uiText(dock.timeLeftPlain).ifEmpty { null } else null,
    ).joinToString(" · ").ifEmpty { null }

    PageScaffold(copy(UiMessages.approvalDetails()), subtitle = subtitle, grouped = false) {
        if (a == null) {
            Text(
                if (vm.timeline.loaded) copy(UiMessages.sessionApprovalResolved()) else copy(UiMessages.projectsReadingDirectory()),
                style = T.s15,
                color = p.ink2,
                modifier = Modifier.padding(16.dp),
            )
            if (vm.timeline.loaded && reason.isNotEmpty()) {
                Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 16.dp)) {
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
        val decision = rememberApprovalReply(sid, a.approvalId, dock.command, isHome = false, fromPage = true)
        val actions = a.pageActions
        val bodyVersion = actions.bodyVersion
        val card = Modifier.padding(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 16.dp)
        if (actions.showSubmitted) {
            ApprovalSubmitted(uiText(dock.title), decision, card)
            return@PageScaffold
        }
        val scrollState = key(a.approvalId, bodyVersion) { rememberScrollState() }
        var scrollMeasured by remember(a.approvalId, bodyVersion) { mutableStateOf(false) }
        val scope = rememberCoroutineScope()
        LaunchedEffect(scrollMeasured, scrollState.value, scrollState.maxValue, a.approvalId, bodyVersion) {
            if (scrollMeasured && bodyVersion.isNotEmpty() && !dock.isSkeleton) {
                val overflows = scrollState.maxValue > 0
                val atBottom = !overflows || scrollState.value >= scrollState.maxValue - 4
                remote.reportApprovalLayout(sid, a.approvalId, isHome = false, isPage = true, bodyVersion = bodyVersion, measured = true, overflows = overflows, atBottom = atBottom)
            }
        }
        DisposableEffect(sid, a.approvalId, bodyVersion) {
            onDispose {
                if (bodyVersion.isNotEmpty()) {
                    remote.reportApprovalLayout(sid, a.approvalId, isHome = false, isPage = true, bodyVersion = bodyVersion, measured = false, overflows = false, atBottom = false)
                }
            }
        }
        DarkCard(Modifier.weight(1f, fill = false).then(card)) {
            DarkCardHead(uiText(dock.title), uiText(dock.timeLeftPlain))
            if (dock.isSkeleton) {
                Text(copy(UiMessages.sessionSkeleton()), style = T.s15, color = CardColors.text2, modifier = Modifier.padding(top = 12.dp))
                return@DarkCard
            }
            Column(
                Modifier.weight(1f, fill = false)
                    .onGloballyPositioned { scrollMeasured = true }
                    .verticalScroll(scrollState),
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
                Text(
                    note,
                    style = T.s15,
                    color = pal.ink2,
                    modifier = Modifier.padding(16.dp),
                )
            }
            return@PageScaffold
        }
        val plan = vm.dock.plan
        val md = plan.markdown
        if (vm.dock.isSkeleton || md.isEmpty()) {
            Text(copy(UiMessages.sessionSkeleton()), style = T.s13, color = pal.ink2, modifier = Modifier.padding(16.dp))
            return@PageScaffold
        }
        Column(Modifier.weight(1f).verticalScrollFaded().padding(horizontal = 16.dp)) {
            Markdown(rememberResolvedMarkdown(plan.document, plan.hasDocument(), md), bleed = 16.dp)
        }
        Column(Modifier.padding(horizontal = 14.dp).topLine(pal.sep).padding(top = 8.dp, bottom = 16.dp)) {
            PlanButtons(sid, vm, full = true, onCard = false) { nav.back() }
        }
    }
}

@Composable
fun PageScaffold(
    title: String,
    subtitle: String? = null,
    readable: Boolean = false,
    action: (@Composable () -> Unit)? = null,
    onBack: (() -> Unit)? = null,
    wrapTitle: Boolean = false,
    subtitleDot: io.github.lewin671.remoteagent.core.proto.MachineStatusDot? = null,
    grouped: Boolean = true,
    content: @Composable ColumnScope.() -> Unit,
) {
    val back = onBack ?: LocalNav.current.back
    if (onBack != null) androidx.activity.compose.BackHandler(onBack = onBack)
    // Pages of grouped lists sit on grey with white cards; pages that are read keep the white ground.
    val surface: @Composable (@Composable () -> Unit) -> Unit = { if (grouped) GroupedSurface(it) else it() }
    surface {
        val p = pal
        Column(Modifier.fillMaxSize().background(p.paper).imePadding()) {
            PageBar(title, back, subtitle = subtitle, right = action, wrapTitle = wrapTitle, subtitleDot = subtitleDot)
            if (readable) Column(Modifier.weight(1f).fillMaxWidth().readableColumn()) { content() }
            else content()
        }
    }
}

fun Modifier.readableColumn(): Modifier =
    wrapContentWidth(Alignment.CenterHorizontally).widthIn(max = 672.dp)

@Composable
fun PageNote(text: String) {
    Text(
        text,
        style = T.s13,
        color = pal.ink2,
        textAlign = TextAlign.Center,
        modifier = Modifier.fillMaxWidth().padding(24.dp),
    )
}

@Composable
fun AllModels(onClick: () -> Unit) {
    Box(Modifier.heightIn(min = 44.dp).clickable(onClick = onClick), contentAlignment = Alignment.CenterStart) {
        ArrowText(uiText(UiMessages.modelsAll()), pal.blue, T.s15)
    }
}
