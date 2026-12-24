package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.core.UiMessages
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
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
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.*
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import io.github.lewin671.remoteagent.core.proto.ApprovalActionsView
import io.github.lewin671.remoteagent.core.proto.SessionCommandState
import io.github.lewin671.remoteagent.proto.Agent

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
}

/** The words on the card sit 2dp further in than its blocks (padding 14dp on the card, 2dp horizontal on prose). */
fun Modifier.cardText(): Modifier = padding(horizontal = 2.dp)

/** The docked card's own opaque surface (`dock`), highlight rim and outer drop shadow. */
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
 * The card's head: a `26dp` orange `wait` CLI circle, what kind of thing waits (`16 / 600` on phone, `15 / 600` on
 * wide), and at the right [right] and the time [left] (`13`; the time is `waitInk` when [hot]).
 * What does not fit beside the kind goes under it, and [trailing] keeps its corner.
 */
@Composable
fun DarkCardHead(
    kind: String,
    right: String = "",
    left: String = "",
    hot: Boolean = false,
    agent: Agent = Agent.AGENT_UNSPECIFIED,
    trailing: (@Composable () -> Unit)? = null,
) {
    val wide = wideWindow()
    val largeType = LocalDensity.current.fontScale >= 1.5f
    Layout(
        content = {
            Row(verticalAlignment = Alignment.CenterVertically) {
                CliCircleBadge(agent, CliBadgeTone.WAITING, size = 26.dp, iconSize = 15.dp)
                Spacer(Modifier.width(9.dp))
                Text(kind, style = if (wide) T.s15b else T.s16b, color = CardInk.text)
            }
            FlowRow(horizontalArrangement = Arrangement.End, itemVerticalAlignment = Alignment.CenterVertically) { trailing?.invoke() }
            Text(
                buildAnnotatedString {
                    append(right)
                    if (right.isNotEmpty() && left.isNotEmpty()) append(" · ")
                    withStyle(SpanStyle(color = if (hot) CardInk.hot else CardInk.text2)) { append(left) }
                },
                style = T.s13,
                color = CardInk.text2,
            )
        },
        modifier = Modifier.fillMaxWidth().cardText().padding(top = 2.dp),
    ) { (kindRow, actions, details), constraints ->
        val max = constraints.maxWidth
        val loose = constraints.copy(minWidth = 0, minHeight = 0)
        val gap = 8.dp.roundToPx()
        val empty = right.isEmpty() && left.isEmpty()
        val acts = actions.measure(loose)
        val natural = kindRow.maxIntrinsicWidth(Constraints.Infinity)
        val oneRow = empty || !largeType && natural + gap + details.maxIntrinsicWidth(Constraints.Infinity) + acts.width <= max
        // Type so large that the kind and the actions want a row each.
        val apart = natural + gap + acts.width > max
        val head = kindRow.measure(if (apart) loose else loose.copy(maxWidth = max - acts.width))
        // Under the kind's own words, past the circle.
        val indent = if (oneRow || largeType) 0 else 35.dp.roundToPx()
        val text = details.measure(loose.copy(maxWidth = if (oneRow) maxOf(0, max - head.width - acts.width) else max - indent))
        val textTop = when {
            oneRow -> (head.height - text.height) / 2
            apart -> head.height + acts.height
            else -> head.height + 1.dp.roundToPx()
        }
        // As tall as its words: the 44 dp the actions take to the finger reach into the card's own air.
        val height = maxOf(head.height + if (apart) acts.height else 0, if (empty) 0 else textTop + text.height)
        layout(max, constraints.constrainHeight(height)) {
            head.placeRelative(0, 0)
            acts.placeRelative(max - acts.width, if (apart) head.height else (head.height - acts.height) / 2)
            text.placeRelative(if (oneRow) max - acts.width - text.width else indent, textTop)
        }
    }
}

/**
 * What would run, in its slot: mono 14 (13 on wide windows) in ink. It wraps
 * anywhere and never scrolls on its own. With [maxLines] it shows that many
 * whole lines; [onLines] hears how many it takes at full length, as laid out
 * at this width.
 */
@Composable
fun CommandBlock(text: String, modifier: Modifier = Modifier, maxLines: Int = Int.MAX_VALUE, onLines: (Int) -> Unit = {}) {
    val wide = wideWindow()
    val style = if (wide) T.mono13 else T.mono14
    val measurer = rememberTextMeasurer()
    var width by remember { mutableIntStateOf(0) }
    if (width > 0) {
        val lines = remember(text, style, width) { measurer.measure(text, style, constraints = Constraints(maxWidth = width)).lineCount }
        onLines(lines)
    }
    Box(
        modifier.fillMaxWidth().clip(if (wide) Radii.R10 else Radii.R14).background(pal.code)
            .padding(horizontal = 14.dp, vertical = if (wide) 10.dp else 11.dp),
    ) {
        Text(
            text, style = style, color = CardInk.cmdText, maxLines = maxLines, overflow = TextOverflow.Ellipsis,
            modifier = Modifier.fillMaxWidth().onSizeChanged { width = it.width }.testTag("command"),
        )
    }
}

internal val WideDockButtonMinWidth = 132.dp
internal val WideDockButtonVisualHeight = 40.dp
internal val WideDockButtonTouchHeight = 44.dp

/**
 * Shared dock action row:
 * - Phones (`!wideWindow()`): one or two buttons share the card's width evenly while each label fits on one line;
 *   otherwise they stack, each as wide as the card.
 * - Wide (`wideWindow()`): right-aligned, minimum `132dp` width growing with text (`40dp` visual / `44dp` touch),
 *   primary button on the far right; when all buttons do not fit on one row, stacks vertically while remaining right-aligned.
 */
@Composable
internal fun DockButtonRow(
    modifier: Modifier = Modifier,
    fillMaxWidthOnWide: Boolean = true,
    content: @Composable (buttonModifier: Modifier) -> Unit,
) {
    if (wideWindow()) {
        Layout(
            content = { content(Modifier.widthIn(min = WideDockButtonMinWidth)) },
            modifier = if (fillMaxWidthOnWide) modifier.fillMaxWidth() else modifier,
        ) { measurables, constraints ->
            if (measurables.isEmpty()) {
                val emptyW = if (fillMaxWidthOnWide && constraints.hasBoundedWidth) constraints.maxWidth else constraints.minWidth
                return@Layout layout(emptyW, 0) {}
            }
            val gapPx = 8.dp.roundToPx()
            val minBtnPx = WideDockButtonMinWidth.roundToPx().coerceAtMost(constraints.maxWidth)
            val childConstraints = Constraints(
                minWidth = minBtnPx,
                maxWidth = constraints.maxWidth,
                minHeight = 0,
                maxHeight = Constraints.Infinity,
            )
            val placeables = measurables.map { it.measure(childConstraints) }
            val totalRowW = placeables.sumOf { it.width } + gapPx * (placeables.size - 1)
            val fitsSingleRow = totalRowW <= constraints.maxWidth
            if (fitsSingleRow) {
                val containerW = if (fillMaxWidthOnWide && constraints.hasBoundedWidth) {
                    constraints.maxWidth
                } else {
                    totalRowW.coerceAtLeast(constraints.minWidth)
                }
                val rowH = placeables.maxOf { it.height }
                layout(containerW, rowH) {
                    var x = containerW - totalRowW
                    for (p in placeables) {
                        p.placeRelative(x, (rowH - p.height) / 2)
                        x += p.width + gapPx
                    }
                }
            } else {
                val widest = placeables.maxOf { it.width }
                val containerW = if (fillMaxWidthOnWide && constraints.hasBoundedWidth) {
                    constraints.maxWidth
                } else {
                    widest.coerceAtLeast(constraints.minWidth)
                }
                val totalColH = placeables.sumOf { it.height } + gapPx * (placeables.size - 1)
                layout(containerW, totalColH) {
                    var y = 0
                    for (p in placeables) {
                        p.placeRelative(containerW - p.width, y)
                        y += p.height + gapPx
                    }
                }
            }
        }
    } else {
        Layout(
            content = { content(Modifier) },
            modifier = modifier.fillMaxWidth(),
        ) { measurables, constraints ->
            if (measurables.isEmpty()) {
                return@Layout layout(constraints.maxWidth, 0) {}
            }
            val gapPx = 8.dp.roundToPx()
            val n = measurables.size
            val shareW = ((constraints.maxWidth - gapPx * (n - 1)) / n).coerceAtLeast(0)
            val fitsSingleRow = n <= 2 && measurables.all { it.maxIntrinsicWidth(Constraints.Infinity) <= shareW }
            if (fitsSingleRow) {
                val childConstraints = Constraints.fixedWidth(shareW)
                val placeables = measurables.map { it.measure(childConstraints) }
                val rowH = placeables.maxOf { it.height }
                layout(constraints.maxWidth, rowH) {
                    var x = 0
                    for (p in placeables) {
                        p.placeRelative(x, (rowH - p.height) / 2)
                        x += shareW + gapPx
                    }
                }
            } else {
                val childConstraints = Constraints.fixedWidth(constraints.maxWidth)
                val placeables = measurables.map { it.measure(childConstraints) }
                val totalH = placeables.sumOf { it.height } + gapPx * (n - 1)
                layout(constraints.maxWidth, totalH) {
                    var y = 0
                    for (p in placeables) {
                        p.placeRelative(0, y)
                        y += p.height + gapPx
                    }
                }
            }
        }
    }
}

/** A pill button on the dock card: `50dp` tall on phones (`40dp` visual height inside a `44dp` touch target on wide), `pri` or `soft`. */
@Composable
fun CardButton(text: String, onClick: () -> Unit, modifier: Modifier = Modifier, primary: Boolean = false, enabled: Boolean = true) {
    val wide = wideWindow()
    val visualH = if (wide) WideDockButtonVisualHeight else 50.dp
    val touchH = if (wide) WideDockButtonTouchHeight else 50.dp
    Box(
        modifier
            .heightIn(min = touchH)
            .disabledAlpha(enabled)
            .scaleClickable(enabled = enabled, shape = Radii.Pill, minTouchSize = touchH, onClick = onClick),
        contentAlignment = Alignment.Center,
        propagateMinConstraints = !wide,
    ) {
        Box(
            Modifier
                .testTag("card-button-pill")
                .then(if (wide) Modifier.widthIn(min = WideDockButtonMinWidth) else Modifier)
                .heightIn(min = visualH)
                .clip(Radii.Pill)
                .background(if (primary) CardInk.primary else CardInk.secondary)
                .padding(horizontal = 18.dp, vertical = 6.dp),
            contentAlignment = Alignment.Center,
        ) {
            Text(
                text,
                style = if (wide) T.s14b else T.s17b,
                color = if (primary) CardInk.onPrimary else CardInk.text,
                textAlign = TextAlign.Center,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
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
        value = value,
        onValueChange = onValue,
        modifier = modifier.fillMaxWidth()
            .onPreviewKeyEvent { ev ->
                if (ev.type != KeyEventType.KeyDown) return@onPreviewKeyEvent false
                val isEnter = ev.key == Key.Enter || ev.key == Key.NumPadEnter
                when {
                    ev.key == Key.Escape && onCancel != null -> {
                        onCancel()
                        true
                    }
                    isEnter && (!ev.isShiftPressed || ev.isCtrlPressed || ev.isMetaPressed) && onSubmit != null -> {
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
 * A card shrunk to one line: what was answered and how it stands, or, without a [kind], a word on what was handled
 * elsewhere. When the answer did not reach the computer, 放弃 and 重试 end the line and the reason is under it, whole.
 */
@Composable
fun DarkCardLine(
    kind: String,
    status: String,
    modifier: Modifier = Modifier,
    failed: Boolean = false,
    agent: Agent = Agent.AGENT_UNSPECIFIED,
    retry: (() -> Unit)? = null,
    abandon: (() -> Unit)? = null,
) {
    val copy = uiText()
    Column(
        modifier.fillMaxWidth().cardSurface(if (wideWindow()) Radii.R22 else Radii.R28).heightIn(min = 48.dp)
            .padding(horizontal = 16.dp, vertical = 6.dp)
            .semantics(mergeDescendants = true) {},
        verticalArrangement = Arrangement.Center,
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            CliCircleBadge(agent, CliBadgeTone.WAITING, size = 24.dp, iconSize = 14.dp)
            Spacer(Modifier.width(8.dp))
            if (kind.isNotEmpty()) Text(kind, style = T.s14b, color = CardInk.text, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = if (failed) Modifier.weight(1f) else Modifier.padding(end = 8.dp))
            if (failed) {
                if (abandon != null) CardLink(copy(UiMessages.newSessionAndroidAbandon()), abandon, arrow = false)
                if (retry != null) CardLink(copy(UiMessages.commonRetry()), retry, arrow = false, lead = 18.dp, style = T.s13b)
            } else {
                Text(status, style = T.s13, color = CardInk.text2, textAlign = if (kind.isEmpty()) TextAlign.Start else TextAlign.End, modifier = Modifier.weight(1f))
            }
        }
        if (failed && status.isNotEmpty()) Text(status, style = T.s13, color = CardInk.red, modifier = Modifier.padding(bottom = 8.dp))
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
    fromPage: Boolean = false,
    onSend: () -> Unit = {},
): ApprovalReply {
    val remote = LocalRemote.current
    val view = androidx.compose.ui.platform.LocalView.current
    val slotKey = cmdState?.slotKey.orEmpty()
    val retry: (() -> Unit)? = if (slotKey.isNotEmpty()) ({ remote.retrySessionCommand(sessionId, slotKey) }) else null
    val abandon: (() -> Unit)? = if (slotKey.isNotEmpty()) ({ remote.abandonSessionCommand(sessionId, slotKey) }) else null
    return ApprovalReply(
        cmdState = cmdState,
        send = { allow, message, always ->
            Motion.tap(view)
            onSend()
            remote.resolveApproval(sessionId, approvalId, allow, always, message, fromPage = fromPage)
        },
        retryAction = retry,
        abandonAction = abandon,
    )
}

/**
 * What a submitted approval shrinks to: rendered directly from Core's [SessionCommandState.resultText].
 */
@Composable
fun ApprovalSubmitted(kind: String, d: ApprovalReply, modifier: Modifier = Modifier, agent: Agent = Agent.AGENT_UNSPECIFIED) {
    val st = d.cmdState
    val status = st?.let { uiText(it.resultText) }.orEmpty()
    val retry: (() -> Unit)? = if (d.failed && st?.canRetry == true) d.retryAction else null
    val abandon: (() -> Unit)? = if (d.failed && st?.canAbandon == true) d.abandonAction else null
    DarkCardLine(kind, status, modifier, failed = d.failed, agent = agent, retry = retry, abandon = abandon)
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
        DockButtonRow(Modifier.padding(top = 16.dp)) { btnMod ->
            CardButton(copy(UiMessages.commonCancel()), { onDenying(false) }, btnMod, enabled = !sendingDeny)
            val denyBtnLabel = when {
                sendingDeny -> copy(UiMessages.approvalDenying())
                failedDeny -> copy(UiMessages.approvalRetryDeny())
                else -> copy(UiMessages.approvalDeny())
            }
            CardButton(denyBtnLabel, submitDeny, btnMod, primary = true, enabled = actions.denySubmitEnabled)
        }
        if (failedDeny) {
            val msg = d.cmdState?.let { uiText(it.resultText) }.orEmpty()
            if (msg.isNotEmpty()) CardNote(msg)
        }
        return
    }
    if (wideWindow() && actions.showAlwaysAllow) {
        Row(
            Modifier.fillMaxWidth().padding(top = 16.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Box(
                Modifier
                    .weight(1f)
                    .heightIn(min = 44.dp)
                    .clickable(role = Role.Button) {
                        if (actions.allowEnabled && actions.showAlwaysAllow) d.resolve(true, always = true)
                    },
                contentAlignment = Alignment.CenterStart,
            ) {
                Text(alwaysLabel, style = T.s13, color = CardInk.link)
            }
            DockButtonRow(fillMaxWidthOnWide = false) { btnMod ->
                CardButton(copy(UiMessages.approvalDeny()), { onDenying(true) }, btnMod, enabled = !locked)
                when {
                    actions.needScrollToView -> CardButton(copy(UiMessages.approvalScrollToView()), onScrollToBottom, btnMod, primary = true, enabled = !locked)
                    else -> CardButton(copy(UiMessages.approvalAllow()), { if (actions.allowEnabled) d.resolve(true) }, btnMod, primary = true, enabled = actions.allowEnabled)
                }
            }
        }
    } else {
        DockButtonRow(Modifier.padding(top = 16.dp)) { btnMod ->
            CardButton(copy(UiMessages.approvalDeny()), { onDenying(true) }, btnMod, enabled = !locked)
            when {
                actions.needScrollToView -> CardButton(copy(UiMessages.approvalScrollToView()), onScrollToBottom, btnMod, primary = true, enabled = !locked)
                else -> CardButton(copy(UiMessages.approvalAllow()), { if (actions.allowEnabled) d.resolve(true) }, btnMod, primary = true, enabled = actions.allowEnabled)
            }
        }
        if (actions.showAlwaysAllow) Box(
            Modifier.fillMaxWidth().heightIn(min = 44.dp).padding(top = 4.dp).clickable(role = Role.Button) {
                if (actions.allowEnabled && actions.showAlwaysAllow) d.resolve(true, always = true)
            },
            contentAlignment = Alignment.Center,
        ) { Text(alwaysLabel, style = T.s15, color = CardInk.link) }
    }
}
