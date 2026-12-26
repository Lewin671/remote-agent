package io.github.lewin671.remoteagent.ui

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.SizeTransform
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.layout
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.launch
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.PlanRecoveryLayout
import io.github.lewin671.remoteagent.core.proto.SessionApprovalDockView
import io.github.lewin671.remoteagent.core.proto.SessionDockKind
import io.github.lewin671.remoteagent.core.proto.SessionDockView
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import io.github.lewin671.remoteagent.proto.Agent
import io.github.lewin671.remoteagent.proto.PlanChoice

val LocalDockMax = androidx.compose.runtime.compositionLocalOf { 240.dp }

/** Something is being typed and the keyboard leaves no room for an open dock over it: the dock is its line meanwhile. */
val LocalDockLow = androidx.compose.runtime.compositionLocalOf { false }

val ChatMax = 720.dp

internal fun <S> androidx.compose.animation.AnimatedContentTransitionScope<S>.dockSwap(): androidx.compose.animation.ContentTransform =
    (fadeIn(Motion.fadeInSpec(Motion.BASE)) togetherWith fadeOut(Motion.fadeOutSpec(Motion.BASE))) using
        SizeTransform(clip = true) { _, _ -> Motion.enter(Motion.BASE) }

@Composable
fun DockShell(content: @Composable () -> Unit) {
    val wide = wideWindow()
    Box(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = if (wide) 16.dp else 12.dp, vertical = 8.dp),
        contentAlignment = Alignment.TopCenter,
    ) {
        Box(Modifier.widthIn(max = ChatMax).fillMaxWidth()) { content() }
    }
}

@Composable
private fun DockLine(label: String, rest: String, agent: Agent, onOpen: () -> Unit) {
    val copy = uiText()
    val shape = if (wideWindow()) Radii.R22 else Radii.R28
    Row(
        Modifier.fillMaxWidth().cardSurface(shape)
            .heightIn(min = 48.dp).scaleClickable(shape = shape, onClickLabel = copy(UiMessages.dockHandle()), onClick = onOpen)
            .padding(start = 14.dp, end = 14.dp, top = 6.dp, bottom = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        CliCircleBadge(agent, CliBadgeTone.WAITING, size = 24.dp, iconSize = 14.dp)
        Text(
            buildAnnotatedString {
                withStyle(SpanStyle(color = CardInk.text, fontWeight = T.s14b.fontWeight)) { append(label) }
                if (rest.isNotEmpty()) withStyle(SpanStyle(color = CardInk.text2)) { append(" · $rest") }
            },
            style = T.s14,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
        ArrowText(copy(UiMessages.dockHandle()), CardInk.link, T.s13, down = true)
    }
}

@Composable
fun CardLink(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    up: Boolean = false,
    down: Boolean = false,
    arrow: Boolean = true,
    lead: androidx.compose.ui.unit.Dp = 12.dp,
    enabled: Boolean = true,
    style: androidx.compose.ui.text.TextStyle = T.s13,
) {
    val linkColor = if (enabled) CardInk.link else CardInk.text2.copy(alpha = 0.45f)
    Box(modifier.heightIn(min = 44.dp).clickable(enabled = enabled, role = Role.Button, onClick = onClick).padding(start = lead), contentAlignment = Alignment.CenterEnd) {
        if (arrow) ArrowText(text, linkColor, style, down = down, up = up) else Text(text, style = style, color = linkColor)
    }
}

@Composable
fun CardNote(
    text: String,
    modifier: Modifier = Modifier,
    action: String? = null,
    actionEnabled: Boolean = true,
    onAction: () -> Unit = {},
) {
    Row(modifier.fillMaxWidth().cardText().padding(top = 10.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(text, style = T.s13, color = CardInk.red, modifier = Modifier.weight(1f))
        if (action != null) CardLink(action, onAction, Modifier.overAir(8.dp), arrow = false, enabled = actionEnabled)
    }
}

/** 44 dp to the finger but not to the eye: [air] of it, above and below, lies over the card's own air. */
private fun Modifier.overAir(air: androidx.compose.ui.unit.Dp) = layout { measurable, constraints ->
    val placeable = measurable.measure(constraints)
    val out = air.roundToPx()
    layout(placeable.width, placeable.height - 2 * out) { placeable.placeRelative(0, -out) }
}

@Composable
private fun DockSkeleton() = DockShell {
    WaitCard(float = true) { Text(uiText(UiMessages.sessionSkeleton()), style = T.s15, color = CardInk.text2, modifier = Modifier.cardText()) }
}

/** Main entry point for Session's docked pending action card (`SessionViewModel.dock`). */
@Composable
internal fun SessionDock(
    vm: SessionViewModel,
    onTerminal: () -> Unit,
    onPlan: () -> Unit,
    onQuestion: (qid: String) -> Unit,
    onApproval: (aid: String) -> Unit,
    onDenyingChange: (Boolean) -> Unit = {},
    onOpenChange: (Boolean) -> Unit = {},
) {
    val dock = vm.dock
    val externalText = if (dock.hasExternalResolution() && dock.externalResolution.hasText()) {
        uiText(dock.externalResolution.text)
    } else ""

    if (externalText.isNotEmpty()) {
        DockShell {
            WaitCardLine("", externalText, agent = vm.header.agent)
        }
    }
    if (!dock.hasItem) {
        DisposableEffect(Unit) {
            onOpenChange(false)
            onDenyingChange(false)
            onDispose { }
        }
        return
    }
    val sid = vm.sessionId
    if (dock.kind != SessionDockKind.SESSION_DOCK_KIND_APPROVAL) {
        DisposableEffect(dock.kind) {
            onDenyingChange(false)
            onDispose {}
        }
    }
    when (dock.kind) {
        SessionDockKind.SESSION_DOCK_KIND_APPROVAL -> ApprovalDock(
            sid = sid,
            vm = vm,
            onDenyingChange = onDenyingChange,
            onOpenChange = onOpenChange,
            onFull = onApproval,
        )
        SessionDockKind.SESSION_DOCK_KIND_QUESTION ->
            QuestionDock(sid, vm, onTerminal, onQuestion, onOpenChange = onOpenChange)
        SessionDockKind.SESSION_DOCK_KIND_PLAN ->
            PlanDock(sid = sid, vm = vm, onOpenChange = onOpenChange, onFull = onPlan)
        SessionDockKind.SESSION_DOCK_KIND_TERMINAL_POPUP ->
            PopupDock(sid, dock, vm.header.agent, onTerminal, onOpenChange = onOpenChange)
        else -> {}
    }
}

@Composable
private fun PendingCoreDock(
    sid: String,
    dock: SessionDockView,
    agent: Agent = Agent.AGENT_UNSPECIFIED,
    /** To its own page: offered in the head when it is [long], or when the card shows only part of it. */
    onFull: (() -> Unit)? = null,
    long: Boolean = false,
    scrollState: ScrollState = rememberScrollState(),
    scrollMinHeight: androidx.compose.ui.unit.Dp = 0.dp,
    onOpenChange: (Boolean) -> Unit = {},
    onScrollMeasured: () -> Unit = {},
    body: @Composable ColumnScope.(close: () -> Unit) -> Unit,
    actions: @Composable ColumnScope.() -> Unit,
) {
    val copy = uiText()
    val remote = LocalRemote.current
    val foldKey = dock.foldKey
    val open = !dock.folded && !LocalDockLow.current
    DisposableEffect(open) {
        onOpenChange(open)
        onDispose { onOpenChange(false) }
    }
    val keyboard = LocalSoftwareKeyboardController.current
    val focus = LocalFocusManager.current
    val label = uiText(dock.title)
    val summary = uiText(dock.summary)
    val meta = uiText(dock.meta)
    val left = uiText(dock.timeLeftPlain)
    val moreStr = if (dock.moreCount > 0) copy(UiMessages.dockMore(count = dock.moreCount)) else ""
    val rest = if (open) {
        listOf(meta, moreStr).filter { it.isNotEmpty() }.joinToString(" · ")
    } else {
        listOf(summary, moreStr).filter { it.isNotEmpty() }.joinToString(" · ")
    }
    val toggle = {
        if (!open) {
            keyboard?.hide()
            focus.clearFocus()
        }
        remote.setSessionDockFold(sid, foldKey, open)
    }
    AnimatedContent(open, transitionSpec = { dockSwap() }, label = "dock-fold") { isOpen ->
        DockShell {
            if (!isOpen) DockLine(label, rest, agent, toggle)
            else WaitCard(float = true) {
                WaitCardHead(label, rest, left, hot = dock.urgent, agent = agent, trailing = {
                    // Before it is measured, the most it scrolls is Int.MAX_VALUE.
                    if (onFull != null && (long || scrollState.maxValue in 1 until Int.MAX_VALUE)) {
                        CardLink(copy(UiMessages.markdownExpand()), onFull)
                    }
                    CardLink(copy(UiMessages.markdownCollapse()), toggle, up = true)
                })
                Column(Modifier.heightIn(max = LocalDockMax.current)) {
                    Column(
                        Modifier.weight(1f, fill = false)
                            .testTag("pending-dock-scroll")
                            .then(if (scrollMinHeight > 0.dp) Modifier.heightIn(min = scrollMinHeight) else Modifier)
                            .onGloballyPositioned { onScrollMeasured() }
                            .scrollEdgeFades(scrollState)
                            .verticalScroll(scrollState),
                    ) {
                        body { remote.setSessionDockFold(sid, foldKey, true) }
                    }
                    Column { actions() }
                }
            }
        }
    }
}

@Composable
fun ApprovalContent(a: SessionApprovalDockView, maxLines: Int = Int.MAX_VALUE, onLines: (Int) -> Unit = {}) {
    val body = a.body.trim()
    val currentOnLines by rememberUpdatedState(onLines)
    if (body.isNotEmpty()) {
        CommandBlock(body, Modifier.padding(top = 14.dp), maxLines = maxLines, onLines = currentOnLines)
    } else {
        LaunchedEffect(Unit) { currentOnLines(0) }
    }
    if (a.bodyTruncated) Text(uiText(UiMessages.approvalTruncated()), style = T.s13, color = CardInk.red, modifier = Modifier.cardText().padding(top = 8.dp))
    if (a.description.isNotEmpty()) {
        Text(a.description.trim(), style = T.s15, color = CardInk.text2, modifier = Modifier.cardText().padding(top = 12.dp))
    }
}

@Composable
internal fun ApprovalDock(
    sid: String,
    vm: SessionViewModel,
    onDenyingChange: (Boolean) -> Unit = {},
    onOpenChange: (Boolean) -> Unit = {},
    onFull: (String) -> Unit,
) {
    val copy = uiText()
    val remote = LocalRemote.current
    val dock = vm.dock
    val a = dock.approval
    if (dock.isSkeleton) return DockSkeleton()
    val actions = a.dockActions
    val bodyVersion = actions.bodyVersion
    val d = rememberApprovalReply(sid, a.approvalId, dock.command)
    val denying = actions.showDenyForm
    var commandLines by remember(a.approvalId, bodyVersion) { mutableIntStateOf(0) }
    var dockOpen by remember { mutableStateOf(!dock.folded) }
    val scrollState = key(a.approvalId, bodyVersion) { rememberScrollState() }
    var scrollMeasured by remember(a.approvalId, bodyVersion) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()

    LaunchedEffect(dockOpen, a.approvalId, bodyVersion) {
        if (!dockOpen) {
            scrollMeasured = false
            if (bodyVersion.isNotEmpty()) {
                remote.reportApprovalLayout(sid, a.approvalId, isPage = false, bodyVersion = bodyVersion, measured = false, overflows = false, atBottom = false)
            }
        }
    }
    LaunchedEffect(dockOpen, scrollMeasured, scrollState.value, scrollState.maxValue, a.approvalId, bodyVersion) {
        if (dockOpen && scrollMeasured && bodyVersion.isNotEmpty()) {
            val overflows = scrollState.maxValue > 0
            val atBottom = !overflows || scrollState.value >= scrollState.maxValue - 4
            remote.reportApprovalLayout(sid, a.approvalId, isPage = false, bodyVersion = bodyVersion, measured = true, overflows = overflows, atBottom = atBottom)
        }
    }
    DisposableEffect(sid, a.approvalId, bodyVersion) {
        onDispose {
            if (bodyVersion.isNotEmpty()) {
                remote.reportApprovalLayout(sid, a.approvalId, isPage = false, bodyVersion = bodyVersion, measured = false, overflows = false, atBottom = false)
            }
        }
    }

    val showCompactSubmitted = actions.showSubmitted
    val activeDenying = denying && dockOpen && !showCompactSubmitted
    DisposableEffect(activeDenying) {
        onDenyingChange(activeDenying)
        onDispose { onDenyingChange(false) }
    }

    AnimatedContent(showCompactSubmitted, transitionSpec = { dockSwap() }, label = "approval-answered") { submitted ->
        if (submitted) DockShell { ApprovalSubmitted(uiText(dock.title), d, agent = vm.header.agent) }
        else PendingCoreDock(
            sid,
            dock,
            agent = vm.header.agent,
            onFull = { onFull(a.approvalId) },
            long = actions.showExpand,
            scrollState = scrollState,
            // A command that would need 5 lines keeps that much room while the reason is being typed,
            // so it does not shrink when the 2-line description collapses; a short command stays its own height.
            scrollMinHeight = if (denying && commandLines >= CARD_LINES) 120.dp else 0.dp,
            onOpenChange = {
                dockOpen = it
                onOpenChange(it)
            },
            onScrollMeasured = { scrollMeasured = true },
            body = { ApprovalContent(a, onLines = { commandLines = it }) },
        ) {
            ApprovalButtons(
                approvalId = a.approvalId,
                d = d,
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
internal fun QuestionBody(
    sid: String,
    vm: SessionViewModel,
    onTerminal: () -> Unit,
    part: Int = 0,
) {
    val copy = uiText()
    val remote = LocalRemote.current
    val dock = vm.dock
    val q = dock.question
    if (dock.isSkeleton && q.question.questionText.isEmpty()) {
        if (part != 2) Text(copy(UiMessages.sessionSkeleton()), style = T.s15, color = CardInk.text2, modifier = Modifier.cardText().padding(top = 12.dp))
        return
    }
    val cur = q.question
    val cmd = dock.command
    val busy = cmd.busy
    val failed = cmd.failed
    val answered = q.answered
    val resultText = uiText(cmd.resultText)
    val pickedMulti = q.draftedOptionNumsList
    val selectedNums = q.selectedOptionNumsList

    if (part != 2) {
        val wide = wideWindow()
        Text(
            cur.questionText,
            style = if (wide) T.s15 else T.s17.copy(lineHeight = 24.6.sp),
            color = CardInk.text,
            modifier = Modifier.cardText().padding(top = 12.dp),
        )
        // One grouped list (design-system §6 等待卡): only the group's outer corners round, rows meet
        // edge to edge with a thin line between, not separate rounded blocks with gaps.
        Column(Modifier.fillMaxWidth().padding(top = 12.dp)) {
            val count = cur.optionsCount
            cur.optionsList.forEachIndexed { index, o ->
                val sel = o.optionNum in selectedNums
                val onPrimary = sel && !cur.multiSelect
                val bg = if (sel) { if (cur.multiSelect) pal.sel else CardInk.primary } else CardInk.field
                val ink = if (onPrimary) CardInk.onPrimary else CardInk.text
                val ink2 = if (onPrimary) CardInk.onPrimary.copy(alpha = .6f) else CardInk.text2
                Row(
                    Modifier.fillMaxWidth()
                        .heightIn(min = 48.dp)
                        .clipRow(groupRowShape(index, count))
                        .background(bg)
                        .then(if (index > 0) Modifier.topLine(pal.hair, 14.dp) else Modifier)
                        .then(
                            if (cur.multiSelect) {
                                Modifier.toggleable(
                                    value = sel,
                                    enabled = !dock.locked,
                                    role = Role.Checkbox,
                                ) {
                                    remote.toggleQuestionOption(sid, q.questionId, o.optionNum)
                                }
                            } else {
                                Modifier.clickable(enabled = !dock.locked, role = Role.Button) {
                                    remote.answerQuestion(sid, q.questionId, optionNum = o.optionNum)
                                }
                            },
                        )
                        .padding(horizontal = 14.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    if (cur.multiSelect) {
                        CircleCheck(checked = sel, enabled = !dock.locked)
                    }
                    Column(Modifier.weight(1f)) {
                        Text(o.label, style = if (wide) T.s15 else T.s17.copy(lineHeight = 23.sp), color = ink)
                        if (o.description.isNotEmpty()) Text(o.description, style = T.s13, color = ink2)
                        if (sel && busy && !cur.multiSelect && resultText.isNotEmpty()) Text(resultText, style = T.s13, color = ink2)
                    }
                    if (o.recommended) Text(
                        copy(UiMessages.dockRecommended()),
                        style = T.s12b,
                        color = if (onPrimary) ink2 else CardInk.text2,
                        modifier = Modifier.clip(Radii.Pill).background(if (onPrimary) CardInk.onPrimary.copy(alpha = .16f) else pal.sel).padding(horizontal = 8.dp, vertical = 2.dp),
                    )
                    if (onPrimary) Ic(Lucide.Check, 18.dp, ink)
                }
            }
        }
        if (answered && q.hasAnsweredText()) {
            Text(uiText(q.answeredText), style = T.s13, color = CardInk.text2, modifier = Modifier.cardText().padding(top = 10.dp))
        }
    }
    if (part != 1) {
        // With the buttons, not after the options: a long list scrolls it out of sight.
        val note = failed && !answered && resultText.isNotEmpty()
        if (note) {
            CardNote(
                resultText,
                action = if (cmd.canAbandon && cmd.slotKey.isNotEmpty()) copy(UiMessages.newSessionAndroidAbandon()) else null,
            ) {
                remote.abandonSessionCommand(sid, cmd.slotKey)
            }
        }
        val showSubmitMulti = cur.multiSelect && !(failed && cmd.frozen)
        val showRetry = failed && cmd.canRetry && cmd.slotKey.isNotEmpty()
        if (showSubmitMulti || showRetry) {
            DockButtonRow(Modifier.padding(top = if (note) 8.dp else 16.dp)) { btnMod ->
                if (showSubmitMulti) {
                    CardButton(
                        uiText(q.submitButtonLabel),
                        { remote.answerQuestion(sid, q.questionId, optionNums = pickedMulti) },
                        btnMod,
                        primary = !showRetry,
                        enabled = q.canSubmitMulti,
                    )
                }
                if (showRetry) {
                    CardButton(
                        copy(UiMessages.commonRetry()),
                        { remote.retrySessionCommand(sid, cmd.slotKey) },
                        btnMod,
                        primary = true,
                    )
                }
            }
        }
        Row(
            Modifier.fillMaxWidth().cardText().padding(top = if (cur.multiSelect) 4.dp else 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(copy(UiMessages.dockNoneFit()), style = T.s13, color = CardInk.text2)
            CardLink(copy(UiMessages.dockOtherTerminal()), onTerminal)
        }
    }
}

@Composable
private fun QuestionDock(sid: String, vm: SessionViewModel, onTerminal: () -> Unit, onQuestion: (String) -> Unit, onOpenChange: (Boolean) -> Unit = {}) {
    val q = vm.dock.question
    PendingCoreDock(
        sid,
        vm.dock,
        agent = vm.header.agent,
        onFull = { onQuestion(q.questionId) },
        // The next question starts at its top.
        scrollState = key(q.activeIndex) { rememberScrollState() },
        onOpenChange = onOpenChange,
        body = { QuestionBody(sid, vm, onTerminal, part = 1) },
    ) {
        QuestionBody(sid, vm, onTerminal, part = 2)
    }
}

@Composable
fun QuestionPage(sid: String, qid: String) {
    val copy = uiText()
    val remote = LocalRemote.current
    val nav = LocalNav.current
    LaunchedEffect(remote, sid) { remote.openSession(sid) }
    val vm by remote.watchSession(sid).collectAsState(initial = SessionViewModel.getDefaultInstance())
    val hasQuestion = vm.dock.hasItem && vm.dock.kind == SessionDockKind.SESSION_DOCK_KIND_QUESTION &&
        (qid.isEmpty() || vm.dock.question.questionId == qid)
    val initialSeq = remember(sid, qid) { vm.dock.command.succeededSeq }
    val succeededSeq = if (hasQuestion) vm.dock.command.succeededSeq else 0L
    val isLastStep = hasQuestion && vm.dock.question.isLastStep
    LaunchedEffect(isLastStep, succeededSeq) {
        if (isLastStep && succeededSeq > initialSeq) nav.back()
    }
    PageScaffold(copy(UiMessages.dockAnswerTitle()), subtitle = uiText(vm.header.title).ifEmpty { null }, grouped = false) {
        if (!hasQuestion) {
            PageNote(
                if (vm.timeline.loaded) copy(UiMessages.dockAndroidQuestionAnswered())
                else copy(UiMessages.projectsReadingDirectory()),
            )
            return@PageScaffold
        }
        val toTerminal = {
            nav.back()
            nav.sessionTerminal(sid)
        }
        WaitCard(Modifier.weight(1f, fill = false).padding(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 16.dp)) {
            WaitCardHead(uiText(vm.dock.title), uiText(vm.dock.question.progressText), agent = vm.header.agent)
            key(vm.dock.question.activeIndex) {
                Column(Modifier.weight(1f, fill = false).verticalScrollFaded()) {
                    QuestionBody(sid, vm, toTerminal, part = 1)
                }
            }
            QuestionBody(sid, vm, toTerminal, part = 2)
        }
    }
}

@Composable
internal fun PlanDock(sid: String, vm: SessionViewModel, onOpenChange: (Boolean) -> Unit = {}, onFull: () -> Unit) {
    val copy = uiText()
    val dock = vm.dock
    val plan = dock.plan
    if (dock.isSkeleton && plan.markdown.isEmpty()) return DockSkeleton()
    PendingCoreDock(
        sid,
        dock,
        agent = vm.header.agent,
        onFull = onFull,
        long = true,
        onOpenChange = onOpenChange,
        body = {
            val at = Modifier.cardText().padding(top = 12.dp)
            if (plan.markdown.isEmpty()) Text(uiText(dock.summary), style = T.s15, color = CardInk.text2, modifier = at)
            else Markdown(rememberResolvedMarkdown(plan.document, plan.hasDocument(), plan.markdown), at)
        },
    ) {
        PlanButtons(sid, vm, full = false)
        if (plan.hasNote()) {
            Text(uiText(plan.note), style = T.s13, color = CardInk.text2, modifier = Modifier.cardText().padding(top = 8.dp))
        }
    }
}

@Composable
internal fun PlanButtons(
    sid: String,
    vm: SessionViewModel,
    full: Boolean,
    onCard: Boolean = true,
    onDone: () -> Unit = {},
) {
    val copy = uiText()
    val remote = LocalRemote.current
    val dock = vm.dock
    val plan = dock.plan
    val cmd = dock.command
    val resultText = uiText(cmd.resultText)
    val initialSeq = remember(sid, plan.screenHash) { cmd.succeededSeq }
    LaunchedEffect(cmd.succeededSeq) {
        if (cmd.succeededSeq > initialSeq) onDone()
    }

    fun answer(c: PlanChoice) {
        remote.answerPlan(sid, c)
    }

    @Composable
    fun Choice(text: String, onClick: () -> Unit, modifier: Modifier, primary: Boolean = false, enabled: Boolean = true) =
        if (onCard || wideWindow()) CardButton(text, onClick, modifier, primary, enabled)
        else PillButton(text, onClick, modifier, if (primary) ButtonKind.INK else ButtonKind.SECONDARY, enabled)

    @Composable
    fun Note(text: String, action: String? = null, actionEnabled: Boolean = true, onAction: () -> Unit = {}) =
        if (onCard) CardNote(text, action = action, onAction = onAction, actionEnabled = actionEnabled)
        else Notice(text, Modifier.padding(top = 10.dp), NoticeTone.ERROR, action = action, onAction = onAction, actionEnabled = actionEnabled)

    // An answer of which nobody knows whether it arrived: until it is sent again or given up, there is no other choice.
    val unsure = dock.locked && plan.recoveryLayout == PlanRecoveryLayout.PLAN_RECOVERY_LAYOUT_ACTION_ROW
    val mainRow = if (unsure) emptyList() else plan.choicesList.filter { !it.fullOnly }
    val fullChoices = if (full) plan.choicesList.filter { it.fullOnly } else emptyList()

    if (mainRow.isNotEmpty()) {
        DockButtonRow(Modifier.padding(top = 16.dp)) { btnMod ->
            mainRow.forEach { opt ->
                Choice(uiText(opt.label), { answer(opt.choice) }, btnMod, primary = opt.recommended, enabled = !dock.locked)
            }
        }
    }
    if (!dock.locked) {
        fullChoices.forEach { opt ->
            val clear = { answer(opt.choice) }
            val clearLabel = uiText(opt.label)
            if (onCard) CardLink(clearLabel, clear, Modifier.fillMaxWidth(), arrow = false)
            else TextLink(clearLabel, clear, Modifier.fillMaxWidth())
        }
    }
    when (plan.recoveryLayout) {
        PlanRecoveryLayout.PLAN_RECOVERY_LAYOUT_BANNER_ONLY -> {
            if (resultText.isNotEmpty()) Note(resultText)
        }
        PlanRecoveryLayout.PLAN_RECOVERY_LAYOUT_INLINE_ACTION -> {
            if (resultText.isNotEmpty()) {
                val actionLabel = if (plan.showRetry) copy(UiMessages.commonRetry()) else copy(UiMessages.newSessionAndroidAbandon())
                val actionEnabled = if (plan.showRetry) plan.retryEnabled else plan.abandonEnabled
                Note(resultText, action = actionLabel, actionEnabled = actionEnabled) {
                    if (plan.showRetry) remote.retrySessionCommand(sid, cmd.slotKey)
                    else remote.abandonSessionCommand(sid, cmd.slotKey)
                }
            }
        }
        PlanRecoveryLayout.PLAN_RECOVERY_LAYOUT_ACTION_ROW -> {
            if (resultText.isNotEmpty()) Note(resultText)
            if (plan.showAbandon || plan.showRetry) {
                DockButtonRow(Modifier.padding(top = 12.dp)) { btnMod ->
                    if (plan.showAbandon) {
                        Choice(copy(UiMessages.newSessionAndroidAbandon()), { remote.abandonSessionCommand(sid, cmd.slotKey) }, btnMod, enabled = plan.abandonEnabled)
                    }
                    if (plan.showRetry) {
                        Choice(copy(UiMessages.commonRetry()), { remote.retrySessionCommand(sid, cmd.slotKey) }, btnMod, primary = true, enabled = plan.retryEnabled)
                    }
                }
            }
        }
        else -> Unit
    }
}

@Composable
private fun PopupDock(sid: String, dock: SessionDockView, agent: Agent, onTerminal: () -> Unit, onOpenChange: (Boolean) -> Unit = {}) {
    val copy = uiText()
    val popup = dock.terminalPopup
    // dock.title, dock.summary and popup.popupTitle are the same fixed sentence (core always
    // sets them together): the card head already says it, so neither the folded summary nor the
    // body repeats it — the body is just the hint, in a quiet ink, not the orange of a time warning.
    PendingCoreDock(
        sid,
        dock.toBuilder().clearSummary().build(),
        agent = agent,
        onOpenChange = onOpenChange,
        body = {
            if (popup.hasHint()) {
                Text(uiText(popup.hint), style = T.s13, color = CardInk.text2, modifier = Modifier.cardText().padding(top = 12.dp))
            }
        },
    ) {
        if (popup.canGoTerminal) {
            DockButtonRow(Modifier.padding(top = 16.dp)) { btnMod ->
                CardButton(copy(UiMessages.dockHandleTerminal()), onTerminal, btnMod, primary = true)
            }
        }
    }
}
