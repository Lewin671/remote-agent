package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.core.UiMessages
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isCtrlPressed
import androidx.compose.ui.input.key.isMetaPressed
import androidx.compose.ui.input.key.isShiftPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.*
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import io.github.lewin671.remoteagent.core.proto.ApprovalActionsView
import io.github.lewin671.remoteagent.core.proto.AttentionCardView
import io.github.lewin671.remoteagent.core.proto.HomeFocusPhase
import io.github.lewin671.remoteagent.core.proto.HomeQuestionCardView
import io.github.lewin671.remoteagent.core.proto.SessionCommandState
import io.github.lewin671.remoteagent.proto.Agent
import kotlinx.coroutines.delay

/*
 * The dark card (design-system §6 终端卡): what waits for the user, dark in
 * both themes. The same shell carries an approval on the home page, and,
 * once the session is redrawn, every item docked above the composer. The
 * pieces here are that shell, its head, the black command block, its
 * buttons and field, and the one line a submitted card shrinks to;
 * [ApprovalCard] puts them together for the home page.
 */

/** Whole lines of a command the home's card shows before 看完整命令. */
const val CARD_LINES = 5

/**
 * What is drawn on the floating card: ordinary tokens. The card is a plain surface, not a dark one; only
 * its dot is orange.
 */
object CardInk {
    val text: Color @Composable get() = pal.ink
    val text2: Color @Composable get() = pal.ink2
    /** The dot, a graphic. */
    val dot: Color @Composable get() = pal.waitB
    /** Orange words: the time left once it is under a minute, a warning. */
    val hot: Color @Composable get() = pal.waitInk
    val link: Color @Composable get() = pal.link
    val red: Color @Composable get() = pal.red
    val primary: Color @Composable get() = pal.pri
    val onPrimary: Color @Composable get() = pal.priInk
    val secondary: Color @Composable get() = pal.soft
    /** A field or a choice row on the card. */
    val field: Color @Composable get() = pal.soft
    val cmdText: Color @Composable get() = pal.ink
    /** The ❯ at the head of a command. */
    val prompt: Color @Composable get() = pal.ink3
}

/** The words on the card sit 2 further in than its blocks (`home.html` `.dock`: padding 14dp, `.hd`/`p`: 0 2dp). */
fun Modifier.cardText(): Modifier = padding(horizontal = 2.dp)

/** The docked card's own opaque surface (`dock`), highlight rim and outer drop shadow (`home.html` `.dock.g`). */
@Composable
internal fun Modifier.cardSurface(shape: Shape): Modifier {
    val p = pal
    return floating(p, shape)
        .clip(shape)
        .background(p.dock)
        .rim(p.dark, shape)
}

/** The shell: `dock` surface, radius 28 on phones / 22 on wide windows, 14 in from its edge. */
@Composable
fun DarkCard(modifier: Modifier = Modifier, float: Boolean = false, content: @Composable ColumnScope.() -> Unit) {
    val wide = wideWindow()
    val shape = if (wide) Radii.R22 else Radii.R28
    Column(
        modifier.fillMaxWidth().cardSurface(shape).padding(if (wide) 12.dp else 14.dp),
        content = content,
    )
}

/**
 * The card's head (`home.html` `.dock .hd`): a `26dp` orange `wait` CLI circle, what kind of thing
 * waits (`16 / 600` on phone, `15 / 600` on wide), and at the right [right] (`14` on phone, `13` on
 * wide), `waitInk` when [hot].
 */
@Composable
fun DarkCardHead(
    kind: String,
    right: String = "",
    hot: Boolean = false,
    agent: Agent = Agent.AGENT_UNSPECIFIED,
    trailing: (@Composable () -> Unit)? = null,
) {
    val wide = wideWindow()
    val kindRow: @Composable (Modifier) -> Unit = { m ->
        Row(m, verticalAlignment = Alignment.CenterVertically) {
            CliCircleBadge(agent, CliBadgeTone.WAITING, size = 26.dp, iconSize = 15.dp)
            Spacer(Modifier.width(9.dp))
            Text(kind, style = if (wide) T.s15b else T.s16b, color = CardInk.text)
        }
    }
    val rightText: @Composable () -> Unit = {
        if (right.isNotEmpty()) {
            Text(
                right,
                style = if (wide) T.s13 else T.s14,
                color = if (hot) CardInk.hot else CardInk.text2,
                textAlign = TextAlign.End,
            )
        }
    }
    // Keep the compact row when its actual contents fit. Otherwise give the
    // title a full row; metadata and actions remain together below it.
    val largeType = LocalDensity.current.fontScale >= 1.5f
    androidx.compose.ui.layout.Layout(
        content = {
            kindRow(Modifier)
            FlowRow(horizontalArrangement = Arrangement.End, itemVerticalAlignment = Alignment.CenterVertically) {
                rightText()
                trailing?.invoke()
            }
        },
        modifier = Modifier.fillMaxWidth().cardText().padding(top = 2.dp),
    ) { measurables, constraints ->
        val loose = constraints.copy(minWidth = 0, minHeight = 0)
        val kind = measurables[0].measure(loose)
        val details = measurables[1].measure(loose)
        val gap = 8.dp.roundToPx()
        val stacked = largeType || kind.width + gap + details.width > constraints.maxWidth
        val rowGap = if (stacked && !largeType && details.height > 0) 4.dp.roundToPx() else 0
        val height = if (stacked) kind.height + rowGap + details.height else maxOf(kind.height, details.height)
        layout(constraints.maxWidth, constraints.constrainHeight(height)) {
            kind.placeRelative(0, if (stacked) 0 else (height - kind.height + 1) / 2)
            details.placeRelative(constraints.maxWidth - details.width,
                if (stacked) kind.height + rowGap else (height - details.height + 1) / 2)
        }
    }
}

/**
 * The command in its slot, mono 13 in ink after a grey ❯. It wraps
 * anywhere and never scrolls on its own. With [maxLines] it shows that many
 * whole lines; [onLines] hears how many it takes at full length, as laid out
 * at this width.
 */
@Composable
fun CommandBlock(text: String, modifier: Modifier = Modifier, maxLines: Int = Int.MAX_VALUE, onLines: (Int) -> Unit = {}) {
    val prompt = CardInk.prompt
    val shown: AnnotatedString = remember(text, prompt) {
        buildAnnotatedString {
            withStyle(SpanStyle(color = prompt)) { append("❯ ") }
            append(text)
        }
    }
    val measurer = rememberTextMeasurer()
    var width by remember { mutableIntStateOf(0) }
    if (width > 0) {
        val lines = remember(shown, width) { measurer.measure(shown, T.mono13, constraints = Constraints(maxWidth = width)).lineCount }
        onLines(lines)
    }
    val cmdShape = if (wideWindow()) Radii.R10 else Radii.R14
    Box(
        modifier.fillMaxWidth().clip(cmdShape).background(pal.code).padding(horizontal = 14.dp, vertical = 11.dp),
    ) {
        Text(
            shown, style = T.mono13, color = CardInk.cmdText, maxLines = maxLines, overflow = TextOverflow.Ellipsis,
            modifier = Modifier.fillMaxWidth().onSizeChanged { width = it.width }.testTag("command"),
        )
    }
}

/** A pill button on the dock card (`home.html` `.bt span`): `50dp` tall on phones (`36dp` on wide), `pri` or `soft`. */
@Composable
fun CardButton(text: String, onClick: () -> Unit, modifier: Modifier = Modifier, primary: Boolean = false, enabled: Boolean = true) {
    val wide = wideWindow()
    val minH = if (wide) 36.dp else 50.dp
    Box(
        modifier
            .heightIn(min = minH)
            .disabledAlpha(enabled)
            .scaleClickable(enabled = enabled, shape = Radii.Pill, minTouchSize = minH, onClick = onClick)
            .clip(Radii.Pill)
            .background(if (primary) CardInk.primary else CardInk.secondary)
            .padding(horizontal = 18.dp, vertical = 6.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(text, style = if (wide) T.s14b else T.s17b, color = if (primary) CardInk.onPrimary else CardInk.text, textAlign = TextAlign.Center, maxLines = 2)
    }
}

/** A field on the dark card, radius 12, 17 text; the caret is orange. */
@Composable
fun CardField(
    value: String,
    onValue: (String) -> Unit,
    placeholder: String,
    modifier: Modifier = Modifier,
    label: String = placeholder,
    readOnly: Boolean = false,
    onSubmit: (() -> Unit)? = null,
    onCancel: (() -> Unit)? = null,
) {
    BasicTextField(
        value, onValue,
        modifier.fillMaxWidth()
            .onPreviewKeyEvent { ev ->
                if (ev.type != KeyEventType.KeyDown) return@onPreviewKeyEvent false
                when {
                    ev.key == Key.Escape && onCancel != null -> {
                        onCancel()
                        true
                    }
                    ev.key == Key.Enter && (!ev.isShiftPressed || ev.isCtrlPressed || ev.isMetaPressed) && onSubmit != null -> {
                        onSubmit()
                        true
                    }
                    else -> false
                }
            }
            .semantics { contentDescription = label },
        readOnly = readOnly,
        textStyle = T.s17.copy(color = if (readOnly) CardInk.text2 else CardInk.text),
        cursorBrush = SolidColor(CardInk.dot),
        maxLines = 4,
        decorationBox = { inner ->
            Box(Modifier.fillMaxWidth().heightIn(min = 48.dp).clip(Radii.R12).background(CardInk.field).padding(horizontal = 14.dp, vertical = 13.dp)) {
                if (value.isEmpty()) Text(placeholder, style = T.s17, color = CardInk.text2)
                inner()
            }
        },
    )
}

/**
 * A card shrunk to one line once it was answered (「已允许」「已拒绝」), or,
 * when the answer did not reach the computer, why, in red, and 重试.
 */
@Composable
fun DarkCardLine(
    kind: String,
    status: String,
    modifier: Modifier = Modifier,
    error: Boolean = false,
    agent: Agent = Agent.AGENT_UNSPECIFIED,
    retry: (() -> Unit)? = null,
    abandon: (() -> Unit)? = null,
) {
    val copy = uiText()
    Row(
        modifier.fillMaxWidth().cardSurface(if (wideWindow()) Radii.R22 else Radii.R28).heightIn(min = 48.dp)
            .padding(start = 14.dp, end = if (retry != null || abandon != null) 6.dp else 16.dp, top = 6.dp, bottom = 6.dp)
            .semantics(mergeDescendants = true) {},
        verticalAlignment = Alignment.CenterVertically,
    ) {
        CliCircleBadge(agent, CliBadgeTone.WAITING, size = 24.dp, iconSize = 14.dp)
        Spacer(Modifier.width(8.dp))
        Text(kind, style = T.s14b, color = CardInk.text, maxLines = 1)
        Spacer(Modifier.width(8.dp))
        Text(status, style = T.s13, color = if (error) CardInk.red else CardInk.text2, maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
        if (retry != null) Box(Modifier.heightIn(min = 44.dp).clickable(role = Role.Button, onClick = retry).padding(horizontal = 10.dp), contentAlignment = Alignment.Center) {
            Text(copy(UiMessages.commonRetry()), style = T.s13b, color = CardInk.link)
        }
        if (abandon != null) Box(Modifier.heightIn(min = 44.dp).clickable(role = Role.Button, onClick = abandon).padding(horizontal = 10.dp), contentAlignment = Alignment.Center) {
            Text(copy(UiMessages.commonCancel()), style = T.s13, color = CardInk.link)
        }
    }
}

/**
 * Core-backed approval reply state on [SessionCommandState] for Home, Dock and ApprovalPage.
 */
class ApprovalReply internal constructor(
    val cmdState: SessionCommandState?,
    private val send: (allow: Boolean, message: String, always: Boolean) -> Unit,
    val retryAction: (() -> Unit)? = null,
    val abandonAction: (() -> Unit)? = null,
) {
    val running: Boolean get() = cmdState?.busy == true
    val failed: Boolean get() = cmdState?.failed == true
    val submitted: Boolean get() = running || failed

    fun resolve(allow: Boolean, message: String = "", always: Boolean = false) = send(allow, message, always)
}

@Composable
fun rememberApprovalReply(
    sessionId: String,
    approvalId: String,
    cmdState: SessionCommandState?,
    isHome: Boolean = false,
    fromPage: Boolean = false,
): ApprovalReply {
    val remote = LocalRemote.current
    val view = androidx.compose.ui.platform.LocalView.current
    val slotKey = cmdState?.slotKey.orEmpty()
    val retry: (() -> Unit)? = when {
        isHome -> ({ remote.homeRetryAttention(sessionId, approvalId) })
        slotKey.isNotEmpty() -> ({ remote.retrySessionCommand(sessionId, slotKey) })
        else -> null
    }
    val abandon: (() -> Unit)? = when {
        isHome -> ({ remote.homeAbandonAttention(sessionId, approvalId) })
        slotKey.isNotEmpty() -> ({ remote.abandonSessionCommand(sessionId, slotKey) })
        else -> null
    }
    return ApprovalReply(
        cmdState = cmdState,
        send = { allow, message, always ->
            Motion.tap(view)
            if (isHome) remote.homeResolveApproval(sessionId, approvalId, allow, always, message)
            else remote.resolveApproval(sessionId, approvalId, allow, always, message, fromPage = fromPage)
        },
        retryAction = retry,
        abandonAction = abandon,
    )
}

/**
 * The one line a submitted approval shrinks to: rendered directly from Core's [SessionCommandState.resultText].
 */
@Composable
fun ApprovalSubmitted(kind: String, d: ApprovalReply, modifier: Modifier = Modifier, agent: Agent = Agent.AGENT_UNSPECIFIED) {
    val st = d.cmdState
    val status = st?.let { uiText(it.resultText) }.orEmpty()
    val retry: (() -> Unit)? = if (d.failed && st?.canRetry == true) d.retryAction else null
    val abandon: (() -> Unit)? = if (d.failed && st?.canAbandon == true) d.abandonAction else null
    DarkCardLine(kind, status, modifier, error = d.failed, agent = agent, retry = retry, abandon = abandon)
}

/**
 * An approval's buttons on the dark card (home card, dock, and approval page).
 */
@Composable
fun ApprovalButtons(
    approvalId: String,
    d: ApprovalReply,
    actions: ApprovalActionsView,
    onDenying: (Boolean) -> Unit,
    locked: Boolean,
    alwaysLabel: String,
    denyPlaceholder: String = "",
    onFull: () -> Unit = {},
    onScrollToBottom: () -> Unit = {},
) {
    val copy = uiText()
    var reason by Drafts.of("deny:$approvalId")
    val denying = actions.showDenyForm
    val sendingDeny = denying && d.running
    val failedDeny = denying && d.failed
    val submitDeny = {
        d.resolve(false, reason.trim())
    }
    if (denying) {
        CardField(
            reason,
            { if (!sendingDeny) reason = it },
            denyPlaceholder,
            Modifier.padding(top = 12.dp),
            label = copy(UiMessages.approvalDenialReason()),
            readOnly = sendingDeny,
            onSubmit = { if (actions.denySubmitEnabled) submitDeny() },
            onCancel = { if (!sendingDeny) onDenying(false) },
        )
        Row(Modifier.fillMaxWidth().padding(top = 16.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            CardButton(copy(UiMessages.commonCancel()), { onDenying(false) }, Modifier.weight(1f), enabled = !sendingDeny)
            val denyBtnLabel = when {
                sendingDeny -> copy(UiMessages.approvalDenying())
                failedDeny -> copy(UiMessages.approvalRetryDeny())
                else -> copy(UiMessages.approvalDeny())
            }
            CardButton(denyBtnLabel, submitDeny, Modifier.weight(1f), primary = true, enabled = actions.denySubmitEnabled)
        }
        if (failedDeny) {
            val msg = d.cmdState?.let { uiText(it.resultText) }.orEmpty()
            if (msg.isNotEmpty()) CardNote(msg)
        }
        return
    }
    Row(Modifier.fillMaxWidth().padding(top = 16.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        CardButton(copy(UiMessages.approvalDeny()), { onDenying(true) }, Modifier.weight(1f), enabled = !locked)
        when {
            actions.showFullCommand -> CardButton(copy(UiMessages.approvalFullCommand()), onFull, Modifier.weight(1f), primary = true)
            actions.needScrollToView -> CardButton(copy(UiMessages.approvalScrollToView()), onScrollToBottom, Modifier.weight(1f), primary = true, enabled = !locked)
            else -> CardButton(copy(UiMessages.approvalAllow()), { if (actions.allowEnabled) d.resolve(true) }, Modifier.weight(1f), primary = true, enabled = actions.allowEnabled)
        }
    }
    if (actions.showAlwaysAllow) Box(
        Modifier.fillMaxWidth().heightIn(min = 44.dp).padding(top = 4.dp).clickable(role = Role.Button) {
            if (actions.allowEnabled && actions.showAlwaysAllow) d.resolve(true, always = true)
        },
        contentAlignment = Alignment.Center,
    ) { Text(alwaysLabel, style = T.s15, color = CardInk.link) }
}

@Composable
private fun HomeResolvedLine(text: String, checked: Boolean, modifier: Modifier = Modifier) {
    Row(
        modifier.fillMaxWidth().cardSurface(Radii.R24).heightIn(min = 48.dp)
            .padding(horizontal = 16.dp, vertical = 10.dp).semantics(mergeDescendants = true) {
                liveRegion = LiveRegionMode.Polite
            },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (checked) Ic(Lucide.Check, 15.dp, pal.waitInk)
        Text(text, style = T.s13, color = pal.ink2, maxLines = 2, overflow = TextOverflow.Ellipsis)
    }
}

/**
 * The home page's dark card for the most urgent approval (design-system §6 终端卡), rendered purely from
 * Core's [AttentionCardView] without any hidden session subscription.
 */
@Composable
fun ApprovalCard(
    card: AttentionCardView,
    onOpen: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val copy = uiText()
    val remote = LocalRemote.current
    if (card.phase == HomeFocusPhase.HOME_FOCUS_PHASE_RESOLVED_THIS_CLIENT ||
        card.phase == HomeFocusPhase.HOME_FOCUS_PHASE_RESOLVED_ELSEWHERE
    ) {
        HomeResolvedLine(
            text = uiText(card.resolutionText),
            checked = card.phase == HomeFocusPhase.HOME_FOCUS_PHASE_RESOLVED_THIS_CLIENT,
            modifier = modifier,
        )
        return
    }
    val kind = uiText(card.kindText)
    if (card.isSkeleton) {
        DarkCard(modifier) {
            DarkCardHead(kind)
            Text(copy(UiMessages.sessionSkeleton()), style = T.s15, color = CardInk.text2, modifier = Modifier.cardText().padding(top = 12.dp))
        }
        return
    }
    val time = uiText(card.time)
    val cmdState = if (card.hasCommand()) card.command else null
    val d = rememberApprovalReply(card.sessionId, card.approvalId, cmdState, isHome = true)
    val actions = card.actions
    if (actions.showSubmitted) return ApprovalSubmitted(kind, d, modifier)
    val command = card.body.trim()
    val bodyVersion = actions.bodyVersion
    var lines by remember(card.approvalId, bodyVersion) { mutableIntStateOf(0) }
    LaunchedEffect(card.sessionId, card.approvalId, bodyVersion, lines) {
        if (command.isNotEmpty() && lines > 0 && bodyVersion.isNotEmpty()) {
            val overflows = lines > CARD_LINES
            remote.reportApprovalLayout(
                sid = card.sessionId,
                approvalId = card.approvalId,
                isHome = true,
                isPage = false,
                bodyVersion = bodyVersion,
                measured = true,
                overflows = overflows,
                atBottom = !overflows,
            )
        }
    }
    DisposableEffect(card.sessionId, card.approvalId, bodyVersion) {
        onDispose {
            if (bodyVersion.isNotEmpty()) {
                remote.reportApprovalLayout(card.sessionId, card.approvalId, isHome = true, isPage = false, bodyVersion = bodyVersion, measured = false, overflows = false, atBottom = false)
            }
        }
    }
    val clamped = actions.showExpand
    val more = (lines - CARD_LINES).coerceAtLeast(0)
    DarkCard(modifier.semantics(mergeDescendants = false) {}) {
        DarkCardHead(kind, time, card.hot)
        DarkCardSessionTitle(uiText(card.title), onOpen)
        Text(uiText(card.where), style = T.s13, color = CardInk.text2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.cardText().padding(top = 2.dp))
        if (command.isNotEmpty()) CommandBlock(
            command, Modifier.padding(top = 14.dp),
            maxLines = if (actions.showCollapse) Int.MAX_VALUE else CARD_LINES,
            onLines = { lines = it },
        )
        if (clamped && more > 0) Text(copy(UiMessages.markdownIosHiddenLines(count = more)), style = T.s13, color = CardInk.text2, modifier = Modifier.cardText().padding(top = 8.dp))
        else if (actions.showCollapse && lines > 0) Row(Modifier.cardText(), verticalAlignment = Alignment.CenterVertically) {
            Text(copy(UiMessages.markdownLineCount(count = lines)), style = T.s13, color = CardInk.text2)
            Box(
                Modifier.heightIn(min = 36.dp).clickable(role = Role.Button) {
                    remote.reportApprovalLayout(card.sessionId, card.approvalId, isHome = true, isPage = false, bodyVersion = bodyVersion, measured = true, overflows = true, atBottom = false, setExpanded = true, expanded = false)
                }.padding(horizontal = 6.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text(copy(UiMessages.markdownCollapse()), style = T.s13, color = CardInk.link)
            }
        }
        if (card.truncated) Text(copy(UiMessages.approvalTruncated()), style = T.s13, color = CardInk.red, modifier = Modifier.cardText().padding(top = 8.dp))
        if (!actions.showDenyForm && card.description.isNotEmpty()) {
            Text(card.description.trim(), style = T.s15, color = CardInk.text2, modifier = Modifier.cardText().padding(top = 12.dp))
        }
        ApprovalButtons(
            approvalId = card.approvalId,
            d = d,
            actions = actions,
            onDenying = { remote.homeEditApprovalDeny(card.sessionId, card.approvalId, it) },
            locked = card.locked,
            alwaysLabel = uiText(card.alwaysLabel),
            denyPlaceholder = uiText(card.denyReasonPlaceholder),
            onFull = {
                remote.reportApprovalLayout(card.sessionId, card.approvalId, isHome = true, isPage = false, bodyVersion = bodyVersion, measured = true, overflows = true, atBottom = false, setExpanded = true, expanded = true)
            },
        )
    }
}

@Composable
private fun DarkCardSessionTitle(title: String, onOpen: () -> Unit) {
    Row(
        Modifier.cardText().padding(top = 12.dp).heightIn(min = 32.dp)
            .clickable(onClickLabel = uiText(UiMessages.homeIosOpenSession()), role = Role.Button, onClick = onOpen)
            .semantics { heading() },
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(title, style = T.h20, color = CardInk.text, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
        Spacer(Modifier.width(2.dp))
        Ic(Lucide.ChevronRight, 20.dp, pal.ink3)
    }
}

/**
 * Renders Home's inline single-select question dark focus card purely from Core's [HomeQuestionCardView].
 * Keeps only a 150ms pure visual spinner delay while SUBMITTING.
 */
@Composable
fun HomeQuestionSlot(
    question: HomeQuestionCardView?,
    onOpenSession: (String) -> Unit,
    onOpenTerminal: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val active = question ?: return
    val copy = uiText()
    val remote = LocalRemote.current
    val view = androidx.compose.ui.platform.LocalView.current
    val phase = active.phase

    if (phase == HomeFocusPhase.HOME_FOCUS_PHASE_RESOLVED_THIS_CLIENT ||
        phase == HomeFocusPhase.HOME_FOCUS_PHASE_RESOLVED_ELSEWHERE
    ) {
        HomeResolvedLine(
            text = uiText(active.resolutionText),
            checked = phase == HomeFocusPhase.HOME_FOCUS_PHASE_RESOLVED_THIS_CLIENT,
            modifier = modifier,
        )
        return
    }

    val sending = phase == HomeFocusPhase.HOME_FOCUS_PHASE_SUBMITTING
    var showSpinner by remember(active.sessionId, active.questionId, active.pickedOptionNum) { mutableStateOf(false) }
    LaunchedEffect(sending, active.sessionId, active.questionId, active.pickedOptionNum) {
        if (sending) {
            showSpinner = false
            delay(150)
            showSpinner = true
        } else {
            showSpinner = false
        }
    }

    val errMsg = uiText(active.errorText)

    DarkCard(modifier.semantics(mergeDescendants = false) {}) {
        DarkCardHead(uiText(active.badgeText), uiText(active.timeText))
        DarkCardSessionTitle(uiText(active.title)) { onOpenSession(active.sessionId) }
        val where = uiText(active.where)
        if (where.isNotEmpty()) {
            Text(where, style = T.s13, color = CardInk.text2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.cardText().padding(top = 2.dp))
        }
        if (active.header.isNotEmpty()) {
            Text(active.header, style = T.s12b, color = CardInk.text2, modifier = Modifier.cardText().padding(top = 12.dp))
        }
        Text(
            active.questionText,
            style = T.s17,
            color = CardInk.text,
            modifier = Modifier.cardText().padding(top = if (active.header.isNotEmpty()) 4.dp else 12.dp),
        )
        Column(Modifier.fillMaxWidth().padding(top = 14.dp)) {
            val recWord = copy(UiMessages.dockRecommended())
            val count = active.optionsCount
            active.optionsList.forEachIndexed { index, opt ->
                val isPicked = active.highlightedOptionNum == opt.optionNum
                val dimmed = sending && !isPicked
                val enabled = active.canAnswer && !sending
                Row(
                    Modifier.fillMaxWidth().heightIn(min = 44.dp)
                        .disabledAlpha(!dimmed)
                        .clipRow(groupRowShape(index, count))
                        .background(if (isPicked) CardInk.primary else CardInk.field)
                        .then(if (index > 0) Modifier.topLine(pal.hair, 14.dp) else Modifier)
                        .clickable(enabled = enabled, role = Role.Button) {
                            Motion.tap(view)
                            remote.homeAnswerQuestion(active.sessionId, active.questionId, opt.optionNum)
                        }
                        .padding(horizontal = 14.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Column(Modifier.weight(1f)) {
                        val title = buildAnnotatedString {
                            append(opt.label)
                            if (opt.recommended && recWord.isNotEmpty()) {
                                withStyle(SpanStyle(color = if (isPicked) CardInk.onPrimary.copy(alpha = .62f) else CardInk.text2, fontWeight = T.s13.fontWeight)) {
                                    append(" · $recWord")
                                }
                            }
                        }
                        Text(title, style = T.s15b, color = if (isPicked) CardInk.onPrimary else CardInk.text)
                        if (opt.description.isNotEmpty()) {
                            Text(
                                opt.description,
                                style = T.s13,
                                color = if (isPicked) CardInk.onPrimary.copy(alpha = .62f) else CardInk.text2,
                                modifier = Modifier.padding(top = 2.dp),
                            )
                        }
                    }
                    if (sending && isPicked && showSpinner) {
                        Spinner(CardInk.onPrimary, size = 16.dp)
                    }
                }
            }
        }
        if (errMsg.isNotEmpty()) {
            CardNote(
                errMsg,
                action = if (active.canRetry) copy(UiMessages.commonRetry()) else null,
                onAction = {
                    Motion.tap(view)
                    remote.homeRetryAttention(active.sessionId, active.questionId)
                },
            )
        }
        if (!active.canAnswer && active.hasOfflineNote()) {
            Text(uiText(active.offlineNote), style = T.s13, color = CardInk.text2, modifier = Modifier.cardText().padding(top = 8.dp))
        }
        Row(
            Modifier.fillMaxWidth().cardText().padding(top = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(copy(UiMessages.dockNoneFit()), style = T.s13, color = CardInk.text2)
            CardLink(copy(UiMessages.homeQuestionAnswerInTerminal()), { onOpenTerminal(active.sessionId) })
        }
    }
}
