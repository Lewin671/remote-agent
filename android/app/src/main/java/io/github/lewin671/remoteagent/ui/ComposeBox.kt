package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.core.UiMessages
import androidx.compose.animation.Crossfade
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.snap
import androidx.compose.animation.core.tween
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.LocalIndication
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.indication
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isAltPressed
import androidx.compose.ui.input.key.isCtrlPressed
import androidx.compose.ui.input.key.isMetaPressed
import androidx.compose.ui.input.key.isShiftPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.layout.boundsInWindow
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntRect
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.PopupPositionProvider

/** Places a menu above the message box, aligned to the anchor's left (the ＋ menu). */
private class AboveProvider(private val gap: Int) : PopupPositionProvider {
    override fun calculatePosition(anchorBounds: IntRect, windowSize: IntSize, layoutDirection: LayoutDirection, popupContentSize: IntSize): IntOffset =
        IntOffset(anchorBounds.left.coerceIn(0, (windowSize.width - popupContentSize.width).coerceAtLeast(0)), (anchorBounds.top - popupContentSize.height - gap).coerceAtLeast(0))
}

/** Places a menu above the right-hand send button, aligned to its right edge. */
private class AboveEndProvider(private val gap: Int) : PopupPositionProvider {
    override fun calculatePosition(anchorBounds: IntRect, windowSize: IntSize, layoutDirection: LayoutDirection, popupContentSize: IntSize): IntOffset =
        IntOffset((anchorBounds.right - popupContentSize.width).coerceIn(0, (windowSize.width - popupContentSize.width).coerceAtLeast(0)), (anchorBounds.top - popupContentSize.height - gap).coerceAtLeast(0))
}

internal fun needsSlashWarning(raw: String, allowed: List<String>): Boolean {
    val trimmed = raw.trim()
    if (!trimmed.startsWith("/")) return false
    if (allowed.isEmpty()) return true
    val wsIdx = trimmed.indexOfFirst { it == ' ' || it == '\t' || it == '\n' || it == '\r' }
    val cmd = if (wsIdx >= 0) trimmed.substring(0, wsIdx) else trimmed
    val rest = if (wsIdx >= 0) trimmed.substring(wsIdx).trim() else ""
    if (cmd !in allowed) return true
    if (cmd == "/plan") return rest.isEmpty()
    if (cmd == "/swarm") {
        if (rest == "board") return true
        if (rest.startsWith("board") && rest.length > 5) {
            val c = rest[5]
            if (c == ' ' || c == '\t' || c == '\n' || c == '\r') return true
        }
    }
    return false
}

@Composable
internal fun SwarmToggleChip(
    enabled: Boolean,
    label: String,
    a11yLabel: String,
    onToggle: () -> Unit,
    modifier: Modifier = Modifier,
    clickableEnabled: Boolean = true,
) {
    val p = pal
    val bg by animateColorAsState(if (enabled) p.sel else Color.Transparent, Motion.enter(Motion.FAST))
    val fg by animateColorAsState(if (enabled) p.ink else p.ink2, Motion.enter(Motion.FAST))
    val dotColor by animateColorAsState(if (enabled) p.ink else p.ink3.copy(alpha = 0.55f), Motion.enter(Motion.FAST))
    Box(
        modifier
            .heightIn(min = 44.dp)
            .clip(RoundedCornerShape(18.dp))
            .toggleable(
                value = enabled,
                enabled = clickableEnabled,
                role = Role.Switch,
                onValueChange = { onToggle() },
            )
            .semantics { contentDescription = a11yLabel },
        contentAlignment = Alignment.Center,
    ) {
        Row(
            Modifier
                .clip(RoundedCornerShape(18.dp))
                .background(bg)
                .padding(horizontal = 10.dp, vertical = 7.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
        ) {
            Box(Modifier.size(6.dp).clip(CircleShape).background(dotColor))
            Text(
                label,
                style = if (enabled) T.s13b else T.s13,
                color = if (clickableEnabled) fg else fg.copy(alpha = 0.4f),
                maxLines = 1,
                softWrap = false,
            )
        }
    }
}

/**
 * The shared message box (design-system §6 输入框): a glass card hosting [top] (draft attachments)
 * above the field, optional [waitNote] (e.g. image-wait-idle notice), ＋ at the left, one to six
 * lines of 17 text, and a single right-hand action button (↑ using the default mode with long-press
 * / Alt+Enter for the alternate mode, or a low-noise ■ interrupt button while empty).
 *
 * With [tools] it is the new task's box (design-system §6 新任务).
 */
@Composable
fun ComposeBox(
    text: String,
    onText: (String) -> Unit,
    placeholder: String,
    canSend: Boolean,
    onSend: () -> Unit,
    onPlus: () -> Unit,
    modifier: Modifier = Modifier,
    plusEnabled: Boolean = true,
    onPlusBlocked: (() -> Unit)? = null,
    onFile: (() -> Unit)? = null,
    fileMetadataNotice: String = "",
    sendLabel: String = uiText(UiMessages.composerSend()),
    focusRequester: FocusRequester? = null,
    onFocus: (Boolean) -> Unit = {},
    top: (@Composable () -> Unit)? = null,
    waitNote: String = "",
    onAlternateSend: (() -> Unit)? = null,
    alternateSendLabel: String = "",
    onEditLatest: (() -> Unit)? = null,
    onInterrupt: (() -> Unit)? = null,
    canInterrupt: Boolean = false,
    hasDraft: Boolean = text.isNotBlank(),
    demoted: Boolean = false,
    horizontalPadding: Dp? = null,
    bottomPadding: Dp? = null,
    maxWidth: Dp = ChatMax,
    trailingAccessory: (@Composable () -> Unit)? = null,
    tools: (@Composable androidx.compose.foundation.layout.RowScope.() -> Unit)? = null,
) {
    val p = pal
    val wide = wideWindow()
    val menu = remember { ComposerPicker() }
    ComposerPickerBack(menu)
    val useTwoRow = tools == null && (text.length > 20 || text.contains('\n'))
    val interrupt = !hasDraft && onInterrupt != null
    val on = if (interrupt) canInterrupt else canSend
    val hasAltAction = tools == null && !interrupt && canSend && onAlternateSend != null && alternateSendLabel.isNotEmpty()
    val barMinH = if (wide) 48.dp else 54.dp
    val pillRadius = if (wide) 24.dp else 27.dp
    val shape = if (tools != null || useTwoRow || waitNote.isNotEmpty()) Radii.R24 else RoundedCornerShape(pillRadius)
    val inputTextStyle = if (wide && tools == null) T.s15 else T.s17
    val sidePad = horizontalPadding ?: if (wide) 16.dp else 12.dp
    val botPad = bottomPadding ?: if (wide) 18.dp else 12.dp

    LaunchedEffect(hasAltAction) {
        if (!hasAltAction && menu.open == "send") menu.close()
    }

    Box(
        modifier
            .fillMaxWidth()
            .padding(start = sidePad, end = sidePad, top = 4.dp, bottom = botPad)
            .composerPickerEvents(menu),
        contentAlignment = Alignment.TopCenter,
    ) {
        Box(Modifier.widthIn(max = maxWidth).fillMaxWidth()) {
            var tfvState by remember {
                mutableStateOf(TextFieldValue(text = text, selection = TextRange(text.length)))
            }
            val tfv = if (tfvState.text != text) {
                TextFieldValue(text = text, selection = TextRange(text.length))
            } else {
                tfvState
            }
            SideEffect {
                if (tfv != tfvState) {
                    tfvState = tfv
                }
            }
            var lastText by remember(text) { mutableStateOf(text) }
            val isComposing = tfv.composition != null

            val field: @Composable (Modifier, Int) -> Unit = { m, lines ->
                BasicTextField(
                    value = tfv,
                    onValueChange = { nextValue ->
                        tfvState = nextValue
                        val textChanged = lastText != nextValue.text
                        lastText = nextValue.text
                        if (textChanged) {
                            onText(nextValue.text)
                        }
                    },
                    modifier = m.then(if (focusRequester != null) Modifier.focusRequester(focusRequester) else Modifier)
                        .onFocusChanged { onFocus(it.isFocused) }
                        .onPreviewKeyEvent { ev ->
                            if (ev.type != KeyEventType.KeyDown) return@onPreviewKeyEvent false
                            val isEnter = ev.key == Key.Enter || ev.key == Key.NumPadEnter
                            if (isComposing && isEnter) return@onPreviewKeyEvent false
                            when {
                                isEnter && ev.isAltPressed && !ev.isCtrlPressed && !ev.isMetaPressed && onAlternateSend != null -> {
                                    if (canSend) {
                                        menu.close()
                                        onAlternateSend()
                                    }
                                    true
                                }
                                isEnter && (ev.isCtrlPressed || ev.isMetaPressed) && !ev.isAltPressed && !interrupt -> {
                                    if (canSend) {
                                        menu.close()
                                        onSend()
                                    }
                                    true
                                }
                                ev.key == Key.DirectionUp && !hasDraft && !isComposing && !ev.isAltPressed && !ev.isCtrlPressed && !ev.isMetaPressed && !ev.isShiftPressed && onEditLatest != null -> {
                                    onEditLatest()
                                    true
                                }
                                else -> false
                            }
                        },
                    textStyle = inputTextStyle.copy(color = p.ink),
                    cursorBrush = SolidColor(p.link),
                    maxLines = lines,
                    decorationBox = { inner ->
                        Box {
                            if (text.isEmpty()) Text(placeholder, style = inputTextStyle, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            inner()
                        }
                    },
                )
            }
            val triggerSend: () -> Unit = {
                menu.close()
                if (interrupt) onInterrupt?.invoke() else onSend()
            }
            val send = @Composable {
                SendButton(
                    interrupt = interrupt,
                    on = on,
                    sendLabel = sendLabel,
                    onClick = triggerSend,
                    onAlternateSend = if (hasAltAction) ({ menu.close(); onAlternateSend?.invoke() }) else null,
                    alternateSendLabel = alternateSendLabel,
                    menu = menu,
                    demoted = demoted,
                )
            }

            val ime = WindowInsets.ime
            val density = LocalDensity.current
            val imeOpen by remember(ime, density) { derivedStateOf { ime.getBottom(density) > 0 } }
            val maxDraftHeight = if (imeOpen) 116.dp else 220.dp
            val maxDraftRatio = if (imeOpen) 0.40f else 0.45f
            val newTaskMaxDraftHeight = if (wide) 320.dp else if (imeOpen) 168.dp else 260.dp

            if (tools != null) {
                val ntShape = if (wide) Radii.R22 else Radii.R26
                Box(
                    Modifier.fillMaxWidth()
                        .floating(p, ntShape)
                        .clip(ntShape)
                        .background(p.dock)
                        .rim(p.dark, ntShape)
                        .animateContentSize(Motion.enter(Motion.BASE), Alignment.BottomCenter)
                        .padding(start = 10.dp, end = 10.dp, top = 12.dp, bottom = 9.dp),
                ) {
                    NewSessionComposerLayout(
                        maxTopHeight = newTaskMaxDraftHeight,
                        maxTopRatio = if (wide) 0.70f else maxDraftRatio,
                        field = { field(Modifier.fillMaxWidth().heightIn(min = 26.dp).padding(horizontal = 8.dp, vertical = 2.dp), 8) },
                        top = {
                            if (top != null) {
                                Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState())) {
                                    top()
                                }
                            }
                        },
                        bottomRow = {
                            Row(Modifier.fillMaxWidth().padding(top = 8.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(2.dp)) {
                                AttachButton(onPlus, onPlusBlocked, onFile, plusEnabled, fileMetadataNotice, menu)
                                Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(2.dp)) { tools() }
                                send()
                            }
                        },
                    )
                }
            } else {
                Column(
                    Modifier
                        .fillMaxWidth()
                        .heightIn(min = barMinH)
                        .clip(shape)
                        .background(p.soft)
                        .animateContentSize(Motion.enter(Motion.BASE), Alignment.BottomCenter),
                ) {
                    val padH = if (wide) 6.dp else 7.dp
                    val padV = if (wide) 6.dp else 7.dp
                    Box(
                        Modifier
                            .fillMaxWidth()
                            .padding(start = padH, end = padH, top = if (useTwoRow) 10.dp else padV, bottom = padV),
                    ) {
                        ComposerDraftedLayout(
                            maxTopHeight = maxDraftHeight,
                            maxTopRatio = maxDraftRatio,
                            top = {
                                Column(Modifier.fillMaxWidth()) {
                                    if (top != null) {
                                        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState())) {
                                            top()
                                        }
                                    }
                                    if (waitNote.isNotEmpty()) {
                                        Text(
                                            waitNote,
                                            style = T.s12,
                                            color = p.ink2,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                            modifier = Modifier
                                                .testTag("composer-wait-note")
                                                .padding(start = 10.dp, end = 10.dp, top = 4.dp, bottom = 2.dp),
                                        )
                                    }
                                }
                            },
                            input = {
                                ComposerInputLayout(
                                    useTwoRow = useTwoRow,
                                    attach = { AttachButton(onPlus, onPlusBlocked, onFile, plusEnabled, fileMetadataNotice, menu) },
                                    field = {
                                        val singleRowMinH = if (wide) 36.dp else 40.dp
                                        val fieldMod = if (useTwoRow) {
                                            Modifier.fillMaxWidth().heightIn(min = 32.dp).padding(horizontal = 8.dp, vertical = 2.dp)
                                        } else {
                                            Modifier.fillMaxWidth().heightIn(min = singleRowMinH).padding(horizontal = 4.dp, vertical = if (wide) 7.dp else 8.dp)
                                        }
                                        field(fieldMod, 6)
                                    },
                                    trailing = {
                                        if (trailingAccessory != null) {
                                            Row(
                                                verticalAlignment = Alignment.CenterVertically,
                                                horizontalArrangement = Arrangement.spacedBy(4.dp),
                                            ) {
                                                trailingAccessory()
                                                send()
                                            }
                                        } else {
                                            send()
                                        }
                                    },
                                )
                            },
                        )
                    }
                }
            }
        }
    }
}

/**
 * Measures the input row first at its full intrinsic height so `+`, the text field, and send
 * controls are never squashed or clipped; the attachment draft area above gets at most the
 * remaining space capped by [maxTopHeight] and [maxTopRatio], scrolling internally when taller.
 */
@Composable
private fun ComposerDraftedLayout(
    maxTopHeight: Dp,
    maxTopRatio: Float,
    top: @Composable () -> Unit,
    input: @Composable () -> Unit,
) {
    Layout(
        content = {
            Box(Modifier.fillMaxWidth()) { top() }
            Box(Modifier.fillMaxWidth()) { input() }
        },
        modifier = Modifier.fillMaxWidth(),
    ) { measurables, constraints ->
        val slotConstraints = constraints.copy(minWidth = 0, minHeight = 0)
        val inputPlaceable = measurables[1].measure(slotConstraints)
        val capPx = maxTopHeight.roundToPx()
        val topMaxPx = if (constraints.hasBoundedHeight) {
            val remaining = (constraints.maxHeight - inputPlaceable.height).coerceAtLeast(0)
            val ratioCap = (constraints.maxHeight * maxTopRatio).toInt().coerceAtLeast(0)
            minOf(remaining, capPx, ratioCap)
        } else {
            capPx
        }
        val topPlaceable = measurables[0].measure(slotConstraints.copy(maxHeight = topMaxPx))
        val width = if (constraints.hasBoundedWidth) {
            constraints.maxWidth
        } else {
            maxOf(topPlaceable.width, inputPlaceable.width)
        }
        val height = (topPlaceable.height + inputPlaceable.height).let { total ->
            if (constraints.hasBoundedHeight) total.coerceAtMost(constraints.maxHeight) else total
        }
        layout(width, height) {
            topPlaceable.placeRelative(0, 0)
            inputPlaceable.placeRelative(0, topPlaceable.height)
        }
    }
}

/**
 * Same input-first priority for the new-session box: the prompt field and bottom tools/send bar
 * always keep their full height while [top] scrolls inside the bounded space between them.
 */
@Composable
private fun NewSessionComposerLayout(
    maxTopHeight: Dp,
    maxTopRatio: Float,
    field: @Composable () -> Unit,
    top: @Composable () -> Unit,
    bottomRow: @Composable () -> Unit,
) {
    Layout(
        content = {
            Box(Modifier.fillMaxWidth()) { field() }
            Box(Modifier.fillMaxWidth().testTag("new-session-attachment-slot")) { top() }
            Box(Modifier.fillMaxWidth()) { bottomRow() }
        },
        modifier = Modifier.fillMaxWidth(),
    ) { measurables, constraints ->
        val slotConstraints = constraints.copy(minWidth = 0, minHeight = 0)
        val bottomPlaceable = measurables[2].measure(slotConstraints)
        val fieldMaxPx = if (constraints.hasBoundedHeight) {
            (constraints.maxHeight - bottomPlaceable.height).coerceAtLeast(0)
        } else {
            constraints.maxHeight
        }
        val fieldPlaceable = measurables[0].measure(slotConstraints.copy(maxHeight = fieldMaxPx))
        // Combined with the prompt field's 2dp bottom padding, 8dp here yields a 10dp gap between
        // the prompt text and the attachment strip whenever attachments are present.
        val candidateGapPx = 8.dp.roundToPx()
        val capPx = maxTopHeight.roundToPx()
        val topMaxPx = if (constraints.hasBoundedHeight) {
            val remaining = (constraints.maxHeight - fieldPlaceable.height - bottomPlaceable.height - candidateGapPx).coerceAtLeast(0)
            val ratioCap = (constraints.maxHeight * maxTopRatio).toInt().coerceAtLeast(0)
            minOf(remaining, capPx, ratioCap)
        } else {
            capPx
        }
        val topPlaceable = measurables[1].measure(slotConstraints.copy(maxHeight = topMaxPx))
        val topGapPx = if (topPlaceable.height > 0) candidateGapPx else 0
        val width = if (constraints.hasBoundedWidth) {
            constraints.maxWidth
        } else {
            maxOf(fieldPlaceable.width, topPlaceable.width, bottomPlaceable.width)
        }
        val height = (fieldPlaceable.height + topGapPx + topPlaceable.height + bottomPlaceable.height).let { total ->
            if (constraints.hasBoundedHeight) total.coerceAtMost(constraints.maxHeight) else total
        }
        layout(width, height) {
            fieldPlaceable.placeRelative(0, 0)
            topPlaceable.placeRelative(0, fieldPlaceable.height + topGapPx)
            bottomPlaceable.placeRelative(0, fieldPlaceable.height + topGapPx + topPlaceable.height)
        }
    }
}

/**
 * Places attach (`+`), the text field, and trailing action buttons in either one row or two rows
 * without moving the text field across composition branches, so focus and IME stay intact.
 */
@Composable
private fun ComposerInputLayout(
    useTwoRow: Boolean,
    attach: @Composable () -> Unit,
    field: @Composable () -> Unit,
    trailing: @Composable () -> Unit,
) {
    Layout(
        content = {
            attach()
            field()
            trailing()
        },
        modifier = Modifier.fillMaxWidth(),
    ) { measurables, constraints ->
        val loose = constraints.copy(minWidth = 0, minHeight = 0)
        val attachPlaceable = measurables[0].measure(loose)
        val trailingPlaceable = measurables[2].measure(loose)
        if (!useTwoRow) {
            val gapPx = 8.dp.roundToPx()
            val fieldConstraints = if (constraints.hasBoundedWidth) {
                val fieldW = (constraints.maxWidth - attachPlaceable.width - trailingPlaceable.width - gapPx * 2).coerceAtLeast(0)
                constraints.copy(minWidth = fieldW, maxWidth = fieldW, minHeight = 0)
            } else {
                loose
            }
            val fieldPlaceable = measurables[1].measure(fieldConstraints)
            val width = if (constraints.hasBoundedWidth) {
                constraints.maxWidth
            } else {
                attachPlaceable.width + gapPx + fieldPlaceable.width + gapPx + trailingPlaceable.width
            }
            val height = maxOf(attachPlaceable.height, fieldPlaceable.height, trailingPlaceable.height)
            layout(width, height) {
                attachPlaceable.placeRelative(0, height - attachPlaceable.height)
                fieldPlaceable.placeRelative(attachPlaceable.width + gapPx, height - fieldPlaceable.height)
                trailingPlaceable.placeRelative(width - trailingPlaceable.width, height - trailingPlaceable.height)
            }
        } else {
            val rowGapPx = 6.dp.roundToPx()
            val fieldConstraints = if (constraints.hasBoundedWidth) {
                constraints.copy(minWidth = constraints.maxWidth, maxWidth = constraints.maxWidth, minHeight = 0)
            } else {
                loose
            }
            val fieldPlaceable = measurables[1].measure(fieldConstraints)
            val width = if (constraints.hasBoundedWidth) {
                constraints.maxWidth
            } else {
                maxOf(fieldPlaceable.width, attachPlaceable.width + trailingPlaceable.width)
            }
            val bottomRowHeight = maxOf(attachPlaceable.height, trailingPlaceable.height)
            val height = fieldPlaceable.height + rowGapPx + bottomRowHeight
            layout(width, height) {
                fieldPlaceable.placeRelative(0, 0)
                val bottomY = fieldPlaceable.height + rowGapPx
                attachPlaceable.placeRelative(0, bottomY + (bottomRowHeight - attachPlaceable.height) / 2)
                trailingPlaceable.placeRelative(width - trailingPlaceable.width, bottomY + (bottomRowHeight - trailingPlaceable.height) / 2)
            }
        }
    }
}

/**
 * The round action button at the right of the message box:
 * - ↑ sends in the configured default mode; long-pressing opens the one-off alternate-mode menu.
 * - ■ interrupts while the box is empty in a running session, rendered as a low-noise secondary
 *   control (`fill2` + `ink`) rather than solid primary ink.
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun SendButton(
    interrupt: Boolean,
    on: Boolean,
    sendLabel: String,
    onClick: () -> Unit,
    onAlternateSend: (() -> Unit)?,
    alternateSendLabel: String,
    menu: ComposerPicker,
    demoted: Boolean = false,
) {
    val copy = uiText()
    val p = pal
    val wide = wideWindow()
    val circleSize = if (wide) 36.dp else 40.dp
    val touchSize = if (wide) 40.dp else 44.dp
    val view = LocalView.current
    val source = remember { androidx.compose.foundation.interaction.MutableInteractionSource() }
    val pressed by source.collectIsPressedAsState()
    val scale by animateFloatAsState(if (pressed && on) Motion.PRESS_SCALE else 1f, if (Motion.reduced) snap() else tween(Motion.FAST, easing = Motion.Decelerate), label = "send-press")
    val fade = tween<Color>(Motion.FAST, easing = Motion.Decelerate)
    val bg by animateColorAsState(if (interrupt) p.soft else if (on) p.pri else p.soft, fade, label = "send-bg")
    val fg by animateColorAsState(if (interrupt) p.ink else if (on) p.priInk else p.ink3, fade, label = "send-fg")
    val open = menu.open == "send" && onAlternateSend != null
    val gap = with(LocalDensity.current) { 8.dp.roundToPx() }
    val desc = if (interrupt) copy(UiMessages.sessionInterruptTurn()) else sendLabel

    Box(
        // Keep the touch target fixed while only the visual circle shrinks on press.
        Modifier.size(touchSize)
            .onGloballyPositioned { menu.send = it.boundsInWindow() }
            .disabledAlpha(!interrupt || on)
            .graphicsLayer { alpha = if (demoted && !interrupt) 0.5f else 1f }
            .combinedClickable(
                interactionSource = source,
                indication = null,
                enabled = on,
                role = Role.Button,
                onClickLabel = desc,
                onLongClickLabel = if (onAlternateSend != null) alternateSendLabel else null,
                onClick = onClick,
                onLongClick = if (onAlternateSend != null) {
                    {
                        Motion.tap(view)
                        menu.toggle("send")
                    }
                } else null,
            )
            .semantics { contentDescription = desc },
        contentAlignment = Alignment.Center,
    ) {
        Box(
            Modifier.size(circleSize).graphicsLayer { scaleX = scale; scaleY = scale }.clip(CircleShape)
                .background(bg).indication(source, LocalIndication.current),
            contentAlignment = Alignment.Center,
        ) {
            Crossfade(interrupt, animationSpec = Motion.fadeInSpec(Motion.FAST), label = "send-icon") { stop ->
                if (stop) {
                    Box(Modifier.size(if (wide) 12.dp else 13.dp).clip(RoundedCornerShape(3.5.dp)).background(fg))
                } else {
                    Ic(Lucide.ArrowUp, if (wide) 19.dp else 20.dp, fg)
                }
            }
        }
        if (open) {
            val altSend = onAlternateSend!!
            val popShape = if (wide) Radii.R14 else Radii.R26
            val itemShape = if (wide) Radii.R10 else Radii.R18
            ComposerMenuPopup(menu, AboveEndProvider(gap)) {
                Column(
                    Modifier
                        .padding(12.dp)
                        .floating(p, popShape)
                        .clip(popShape)
                        .background(p.pop)
                        .rim(p.dark, popShape)
                        .padding(6.dp)
                        .testTag("alt-send-menu"),
                ) {
                    Row(
                        Modifier
                            .heightIn(min = 44.dp)
                            .clip(itemShape)
                            .clickable(role = Role.Button, onClick = altSend)
                            .padding(horizontal = 14.dp, vertical = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(alternateSendLabel, style = T.s15, color = p.ink, maxLines = 1)
                    }
                }
            }
        }
    }
}

/**
 * ＋: `40dp` on phone / `36dp` on wide. Opens the media picker directly,
 * or, when the computer accepts files ([onFile]), a `pop` menu above it.
 */
@Composable
private fun AttachButton(
    onPlus: () -> Unit,
    onPlusBlocked: (() -> Unit)?,
    onFile: (() -> Unit)?,
    enabled: Boolean,
    fileMetadataNotice: String,
    menu: ComposerPicker,
) {
    val copy = uiText()
    val p = pal
    val wide = wideWindow()
    val btnSize = if (wide) 36.dp else 40.dp
    val open = menu.open == "attach"
    val gap = with(LocalDensity.current) { 8.dp.roundToPx() }
    val label = if (onFile != null) copy(UiMessages.newSessionIosAttach()) else copy(UiMessages.imageAdd())
    Box(
        Modifier.size(btnSize).onGloballyPositioned { menu.attach = it.boundsInWindow() }.disabledAlpha(enabled).clip(CircleShape).background(if (open) p.sel else Color.Transparent)
            .clickable(enabled = enabled || onPlusBlocked != null, role = Role.Button, onClickLabel = label) {
                if (!enabled) onPlusBlocked?.invoke()
                else if (onFile != null) menu.toggle("attach")
                else onPlus()
            }
            .semantics { contentDescription = label },
        contentAlignment = Alignment.Center,
    ) {
        Ic(Lucide.Plus, if (wide) 19.dp else 22.dp, p.ink)
        if (open && onFile != null) ComposerMenuPopup(menu, AboveProvider(gap)) {
            AttachMenu(onMedia = { menu.close(); onPlus() }, onFile = { menu.close(); onFile() }, fileMetadataNotice = fileMetadataNotice)
        }
    }
}

/** The ＋ menu when the computer takes files: `照片和视频`, `文件`, and that files go as they are. */
@Composable
private fun AttachMenu(onMedia: () -> Unit, onFile: () -> Unit, fileMetadataNotice: String) {
    val copy = uiText()
    val p = pal
    val wide = wideWindow()
    val popShape = if (wide) Radii.R14 else Radii.R26
    val itemShape = if (wide) Radii.R10 else Radii.R18
    Column(
        Modifier
            .padding(12.dp)
            .width(248.dp)
            .floating(p, popShape)
            .clip(popShape)
            .background(p.pop)
            .rim(p.dark, popShape)
            .padding(6.dp),
    ) {
        listOf(Triple(Lucide.Image, copy(UiMessages.attachmentPhotosVideos()), onMedia), Triple(Lucide.File, copy(UiMessages.attachmentFile()), onFile)).forEachIndexed { i, (icon, label, action) ->
            Row(
                Modifier.fillMaxWidth().heightIn(min = 48.dp).then(if (i > 0) Modifier.topLine(p.hair) else Modifier)
                    .clip(itemShape).clickable(role = Role.Button, onClick = action).padding(horizontal = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Ic(icon, 22.dp, p.ink2)
                Text(label, style = T.s17, color = p.ink)
            }
        }
        if (fileMetadataNotice.isNotEmpty()) {
            Text(fileMetadataNotice, style = T.s13, color = p.ink2, modifier = Modifier.padding(start = 12.dp, end = 12.dp, top = 4.dp, bottom = 8.dp))
        }
    }
}
