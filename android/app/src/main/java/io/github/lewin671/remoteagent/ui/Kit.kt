package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.core.UiMessages
import androidx.compose.animation.core.animateFloat

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.layout.wrapContentWidth
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.addOutline
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties

/*
 * The shared pieces of docs/design/client-v7.html, sized as the mockup's CSS
 * (1 CSS px = 1 dp). What each is for is in docs/design-system.md §6.
 */

/** 0.5dp hairline at the bottom of the element, as a CSS border-bottom. */
fun Modifier.bottomLine(color: Color, startInset: Dp = 0.dp, endInset: Dp = startInset): Modifier = drawBehind {
    val stroke = 0.5.dp.toPx()
    val y = size.height - stroke * 0.5f
    val x0 = startInset.toPx()
    val x1 = (size.width - endInset.toPx()).coerceAtLeast(x0)
    drawLine(color, Offset(x0, y), Offset(x1, y), stroke)
}

/** 0.5dp hairline at the top, inset by [start] and [end]. */
fun Modifier.topLine(color: Color, start: Dp = 0.dp, end: Dp = start): Modifier = drawBehind {
    val stroke = 0.5.dp.toPx()
    val x0 = start.toPx()
    val x1 = (size.width - end.toPx()).coerceAtLeast(x0)
    drawLine(color, Offset(x0, stroke * 0.5f), Offset(x1, stroke * 0.5f), stroke)
}

/**
 * Cuts a row to its part of a list's rounded corners, for a [shape] that changes while the row is on
 * the screen (another row joins under it). `clip` cannot do that before Android 13: when the corners
 * stop being all alike, Compose drops what the layer has drawn and nothing asks for it again, so the
 * row is there to touch but not to see. Here the row cuts itself each time it draws.
 */
fun Modifier.clipRow(shape: androidx.compose.ui.graphics.Shape): Modifier = drawWithCache {
    val path = androidx.compose.ui.graphics.Path().apply { addOutline(shape.createOutline(size, layoutDirection, this@drawWithCache)) }
    onDrawWithContent { clipPath(path) { this@onDrawWithContent.drawContent() } }
}

/** The shape of one row at [index] of [count] stacked rows that read as a single grouped list: only the
 * group's own outer corners round, so adjacent rows meet edge to edge (design-system §6 等待卡 提问). */
fun groupRowShape(index: Int, count: Int, radius: Dp = 12.dp): androidx.compose.foundation.shape.RoundedCornerShape {
    val top = if (index == 0) radius else 0.dp
    val bottom = if (index == count - 1) radius else 0.dp
    return androidx.compose.foundation.shape.RoundedCornerShape(topStart = top, topEnd = top, bottomStart = bottom, bottomEnd = bottom)
}

/** A tap target without ripple bounds changing the look; at least 44 dp in the caller. */
fun Modifier.tap(enabled: Boolean = true, role: Role? = Role.Button, onClick: () -> Unit): Modifier =
    clickable(enabled = enabled, role = role, onClick = onClick)

/** An arrow as tall as text in [style]: to the right it goes to another page; [down] / [up] open and close in place (design-system §5). */
@Composable
fun Arrow(color: Color, style: TextStyle = T.s13, down: Boolean = false, up: Boolean = false) {
    Ic(if (down) Lucide.ChevronDown else if (up) Lucide.ChevronUp else Lucide.ChevronRight, iconSize(style), color)
}

/** Text with a trailing arrow, as 处理 with one down or 管理 with one to the right. */
@Composable
fun ArrowText(text: String, color: Color, style: TextStyle = T.s13, down: Boolean = false, up: Boolean = false) {
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text(text, style = style, color = color, maxLines = 1)
        Spacer(Modifier.width(4.dp))
        Arrow(color, style, down, up)
    }
}

/** Text after an icon of its height, as the plus of 添加设备 or the turning circle of 正在连接…. */
@Composable
fun IconText(icon: ImageVector, text: String, color: Color, style: TextStyle = T.s13, modifier: Modifier = Modifier) {
    Row(modifier, verticalAlignment = Alignment.CenterVertically) {
        Mark(icon, color, iconSize(style))
        Spacer(Modifier.width(6.dp))
        Text(text, style = style, color = color)
    }
}

/**
 * The top of a second-level page (design-system §6 顶部): the glass back
 * button, the title in the middle (17 / 600, one line) with an optional
 * line under it, and at the right the glass ⋯ ([more]) or [right].
 * [wrapTitle] lets fixed copy grow without truncating it.
 */
@Composable
fun PageBar(
    title: String,
    onBack: (() -> Unit)?,
    subtitle: String? = null,
    more: (() -> Unit)? = null,
    right: (@Composable () -> Unit)? = null,
    subtitleColor: Color? = null,
    wrapTitle: Boolean = false,
    subtitleDot: io.github.lewin671.remoteagent.core.proto.MachineStatusDot? = null,
) {
    val p = pal
    Row(
        Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 6.dp, bottom = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(Modifier.widthIn(min = 44.dp)) { if (onBack != null) GlassButton(Lucide.ChevronLeft, uiText(UiMessages.commonBack()), onBack) }
        Column(Modifier.weight(1f), horizontalAlignment = Alignment.CenterHorizontally) {
            if (title.isNotEmpty()) Text(title, style = T.s17b, color = p.ink, maxLines = if (wrapTitle) Int.MAX_VALUE else 1, overflow = TextOverflow.Ellipsis)
            if (subtitle != null) {
                val showDot = subtitleDot != null && subtitleDot != io.github.lewin671.remoteagent.core.proto.MachineStatusDot.MACHINE_STATUS_DOT_UNSPECIFIED
                if (showDot) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                        StatusDotView(subtitleDot!!, size = 6.dp)
                        Text(subtitle, style = T.s12, color = subtitleColor ?: p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                } else {
                    Text(subtitle, style = T.s12, color = subtitleColor ?: p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
        }
        Box(Modifier.widthIn(min = 44.dp), contentAlignment = Alignment.CenterEnd) {
            if (right != null) right()
            else if (more != null) GlassButton(Lucide.Ellipsis, uiText(UiMessages.commonAndroidMore()), more)
        }
    }
}

/** A first-level page title: 设置, 34 / 700 (design-system §6 大标题). */
@Composable
fun LargeTitle(text: String, modifier: Modifier = Modifier) {
    Text(text, style = T.title, color = pal.ink, modifier = modifier.fillMaxWidth().padding(start = 24.dp, end = 24.dp, top = 6.dp, bottom = 6.dp))
}

/** A section label: 13 muted. */
@Composable
fun Label(text: String, modifier: Modifier = Modifier) {
    val p = pal
    Row(modifier.fillMaxWidth().padding(start = 24.dp, end = 24.dp, top = 14.dp, bottom = 6.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(text, style = T.s13, color = p.ink2, modifier = Modifier.weight(1f))
    }
}

/** A row of buttons sharing the width, 8 dp apart. */
@Composable
fun Btns(modifier: Modifier = Modifier, content: @Composable RowScope.() -> Unit) {
    Row(modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp), content = content)
}

/** A text action: link, or red for destructive actions; >= 48 dp touch area. */
@Composable
fun TextAction(text: String, onClick: () -> Unit, modifier: Modifier = Modifier, color: Color? = null, style: TextStyle = T.s13b, enabled: Boolean = true, alignment: Alignment = Alignment.CenterStart, arrow: Boolean = false) {
    Box(modifier.heightIn(min = 48.dp).widthIn(min = 48.dp).clickable(enabled = enabled, role = Role.Button, onClick = onClick).alpha(if (enabled) 1f else .45f), contentAlignment = alignment) {
        if (arrow) ArrowText(text, color ?: pal.link, style) else Text(text, style = style, color = color ?: pal.link, maxLines = 1)
    }
}

/** A grouped list (radius 26 on pages, 22 inside sheets, 0.5dp hairlines between rows). */
@Composable
fun Group(modifier: Modifier = Modifier, rows: List<@Composable () -> Unit>) {
    val p = pal
    val shape = if (LocalOnSheet.current) Radii.R22 else if (wideWindow()) Radii.R16 else Radii.R26
    Column(
        modifier
            .fillMaxWidth()
            .padding(start = 16.dp, end = 16.dp, bottom = 12.dp)
            .clip(shape)
            .background(p.groupSurface())
            .then(if (LocalOnSheet.current) Modifier else Modifier.rim(p.dark, shape)),
    ) {
        rows.forEachIndexed { i, r ->
            Box(if (i > 0) Modifier.topLine(p.hair, 16.dp) else Modifier) { r() }
        }
    }
}

/**
 * A row in a group: 15 with a value at the right. A row that goes somewhere
 * has a [chevron], after its value, or at its end without one; one that does
 * something is blue ([action]) or red ([danger]), its chevron right after
 * the text and an [icon] such as a plus before it. [singleLineValue] keeps compact
 * settings on one line, including at large font sizes, and truncates the trailing value.
 */
@Composable
fun GRow(
    text: String,
    value: String? = null,
    onClick: (() -> Unit)? = null,
    chevron: Boolean = false,
    action: Boolean = false,
    danger: Boolean = false,
    enabled: Boolean = true,
    valueColor: Color? = null,
    lead: (@Composable () -> Unit)? = null,
    trailing: (@Composable () -> Unit)? = null,
    icon: ImageVector? = null,
    singleLineValue: Boolean = false,
) {
    val p = pal
    val wide = wideWindow()
    val rowHeight = if (wide) 46.dp else 54.dp
    val titleStyle = if (wide) T.s15 else T.s17
    val valStyle = if (wide) T.s15 else T.s16
    val ink = if (danger) p.red else if (action) p.link else if (enabled) p.ink else p.ink2
    if (value != null && !singleLineValue && androidx.compose.ui.platform.LocalDensity.current.fontScale >= 1.8f) {
        Column(Modifier.fillMaxWidth().heightIn(min = rowHeight).then(if (onClick != null) Modifier.rowClickable(enabled = enabled, minHeight = rowHeight, onClick = onClick) else Modifier)
            .alpha(if (enabled) 1f else .6f).padding(start = 16.dp, end = 16.dp, top = 11.dp, bottom = 11.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                if (lead != null) { lead(); Spacer(Modifier.width(10.dp)) }
                Text(text, style = titleStyle, color = ink, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                trailing?.invoke()
            }
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp, Alignment.End)) {
                Text(value, style = valStyle, color = valueColor ?: p.ink2, textAlign = TextAlign.End, modifier = Modifier.weight(1f, fill = false))
                if (chevron) Arrow(p.ink3, T.s15)
            }
        }
        return
    }
    Row(
        Modifier.fillMaxWidth().heightIn(min = rowHeight).then(if (onClick != null) Modifier.rowClickable(enabled = enabled, minHeight = rowHeight, onClick = onClick) else Modifier)
            .alpha(if (enabled) 1f else .6f).padding(start = 16.dp, end = 16.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        lead?.invoke()
        Row(Modifier.weight(1f).padding(vertical = if (wide) 10.dp else 12.dp), verticalAlignment = Alignment.CenterVertically) {
            if (icon != null) {
                Ic(icon, iconSize(titleStyle), ink)
                Spacer(Modifier.width(6.dp))
            }
            Text(text, style = titleStyle, color = ink, maxLines = if (singleLineValue) 1 else Int.MAX_VALUE, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
            if (chevron && action) {
                Spacer(Modifier.width(4.dp))
                Arrow(ink, titleStyle)
            }
        }
        if (value != null) Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(value, style = valStyle, color = valueColor ?: p.ink2, textAlign = TextAlign.End, maxLines = if (singleLineValue) 1 else 2, overflow = if (singleLineValue) TextOverflow.Ellipsis else TextOverflow.Clip, modifier = Modifier.widthIn(max = 220.dp))
            if (chevron) Arrow(p.ink3, T.s15)
        }
        trailing?.invoke()
        if (chevron && value == null && !action) Arrow(p.ink3, T.s15)
    }
}

/**
 * A settings row that ends in a segmented control of [items] (design-system §6). Label and control
 * share the line only when both fit whole at this font size and in this language; otherwise the
 * control goes under the label.
 */
@Composable
fun GRowSeg(text: String, items: List<String>, icon: ImageVector? = null, enabled: Boolean = true, segmented: @Composable () -> Unit) {
    val p = pal
    val wide = wideWindow()
    val titleStyle = if (wide) T.s15 else T.s17
    val ink = if (enabled) p.ink else p.ink2
    val measurer = rememberTextMeasurer()
    val density = LocalDensity.current
    val iconWidth = if (icon != null) iconSize(titleStyle) + 6.dp else 0.dp
    val gap = 10.dp
    val needed = remember(text, density, wide) { with(density) { measurer.measure(text, titleStyle).size.width.toDp() } + 1.dp } + iconWidth + gap + segmentsWidth(items)
    val label = @Composable {
        Row(verticalAlignment = Alignment.CenterVertically) {
            if (icon != null) {
                Ic(icon, iconSize(titleStyle), ink)
                Spacer(Modifier.width(6.dp))
            }
            Text(text, style = titleStyle, color = ink)
        }
    }
    val rowHeight = if (wide) 46.dp else 54.dp
    BoxWithConstraints(Modifier.fillMaxWidth().alpha(if (enabled) 1f else .6f).padding(start = 16.dp, end = 16.dp)) {
        if (needed <= maxWidth) {
            Row(Modifier.fillMaxWidth().heightIn(min = rowHeight), verticalAlignment = Alignment.CenterVertically) {
                Box(Modifier.weight(1f)) { label() }
                Spacer(Modifier.width(gap))
                segmented()
            }
        } else {
            Column(Modifier.fillMaxWidth().padding(vertical = 11.dp)) {
                label()
                Spacer(Modifier.height(8.dp))
                segmented()
            }
        }
    }
}

/** A small title above a group, 14 / 600 ink2 aligned to the 24 dp prose left edge. */
@Composable
fun GLabel(text: String) {
    Row(Modifier.fillMaxWidth().padding(start = 24.dp, end = 24.dp, top = 14.dp, bottom = 6.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(text, style = T.s14b, color = pal.ink2, modifier = Modifier.weight(1f))
    }
}

/**
 * Section header above grouped cards:
 * aligned to the `24dp` prose left edge on phones (`14 / 600` `ink2`) and `32dp` (`16dp` outer
 * card margin + `16dp` inner card padding, `13 / 600` `ink2`) on centered `640dp` wide columns.
 */
@Composable
internal fun SectionLabel(
    text: String,
    trailing: String = "",
    actionLabel: String? = null,
    actionEnabled: Boolean = true,
    onAction: (() -> Unit)? = null,
    modifier: Modifier = Modifier,
) {
    val p = pal
    val wide = wideWindow()
    val side = if (wide) 32.dp else 24.dp
    val style = if (wide) T.s13b else T.s14b
    Row(
        modifier.fillMaxWidth().padding(start = side, end = side, top = if (wide) 22.dp else 18.dp, bottom = if (wide) 8.dp else 6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(text, style = style, color = p.ink2, modifier = Modifier.weight(1f))
        if (actionLabel != null && onAction != null) {
            Text(
                actionLabel,
                style = style,
                color = if (actionEnabled) p.link else p.ink3,
                maxLines = 1,
                modifier = Modifier
                    .clip(Radii.R8)
                    .clickable(enabled = actionEnabled, role = Role.Button, onClick = onAction)
                    .padding(vertical = 2.dp),
            )
        } else if (trailing.isNotEmpty()) {
            Text(trailing, style = style.digits(), color = p.ink2)
        }
    }
}

/** Constrains Settings / Computer screens to a centered 640 dp card column (`672dp` including `16dp` outer side padding) on wide/tablet displays. */
internal fun Modifier.settingsReadableColumn(): Modifier =
    this.fillMaxWidth().wrapContentWidth(Alignment.CenterHorizontally).widthIn(max = 672.dp)

/** The grab handle and title row of a sheet (title left edge aligned at 24dp = 16dp sheet padding + 8dp). */
@Composable
fun SheetHead(title: String, action: String? = null, onAction: (() -> Unit)? = null, onBack: (() -> Unit)? = null) {
    val p = pal
    Row(
        Modifier
            .fillMaxWidth()
            .padding(start = if (onBack != null) 2.dp else 8.dp, end = if (action != null) 4.dp else 8.dp, bottom = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        // The arrow takes 28 dp of the row, so the title stands next to it; its 48 dp touch area reaches over the start of the title.
        if (onBack != null) Box(Modifier.width(28.dp)) {
            Box(Modifier.wrapContentWidth(Alignment.Start, unbounded = true).size(48.dp).tap { onBack() }, contentAlignment = Alignment.CenterStart) { Ic(Lucide.ChevronLeft, 22.dp, p.link, contentDescription = uiText(UiMessages.commonBack())) }
        }
        // Leave 24 dp between a potentially long title and its action.
        Text(title, style = T.s17b, color = p.ink, modifier = Modifier.weight(1f).padding(end = if (action != null) 14.dp else 0.dp))
        // As wide as its words: 完成 and 取消 fit in 48 dp, 以后再说 does not.
        if (action != null) Box(Modifier.heightIn(min = 48.dp).widthIn(min = 48.dp).tap { onAction?.invoke() }, contentAlignment = Alignment.Center) { Text(action, style = T.s15, color = p.link, maxLines = 1) }
    }
}

@Composable
private fun Grab() {
    Box(Modifier.fillMaxWidth().padding(top = 10.dp, bottom = 12.dp), contentAlignment = Alignment.Center) {
        Box(Modifier.width(36.dp).height(5.dp).clip(RoundedCornerShape(3.dp)).background(pal.faint))
    }
}

/**
 * Unified modal sheet:
 * - Phones (`< 840dp`): bottom sheet on `sheet` ground, top corners `34dp`, same-hue scrim, scrolling
 *   flush to the bottom edge with bottom navigation bar inset inside content padding.
 * - Wide/tablet (`>= 840dp`): centered floating dialog (`<= maxWidth`) on `pop` ground (`Radii.R20`),
 *   same-hue scrim edge-to-edge, clearing system bars via `safeDrawingPadding()`.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun Sheet(
    onClose: () -> Unit,
    scroll: Boolean = true,
    canDismiss: Boolean = true,
    dirty: Boolean = false,
    maxWidth: Dp = 460.dp,
    content: @Composable ColumnScope.() -> Unit,
) {
    val p = pal
    var confirmDiscard by remember { mutableStateOf(false) }
    val currentDirty by rememberUpdatedState(dirty)
    val currentCanDismiss by rememberUpdatedState(canDismiss)
    if (wideWindow()) {
        val dismissFromScrim = {
            when {
                currentDirty -> confirmDiscard = true
                currentCanDismiss -> onClose()
            }
        }
        Dialog(
            onDismissRequest = dismissFromScrim,
            properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false),
        ) {
            ClearDialogBars(ownScrim = true)
            Box(
                Modifier
                    .fillMaxSize()
                    .background(p.scrim)
                    .pointerInput(dismissFromScrim) { detectTapGestures(onTap = { dismissFromScrim() }) }
                    .safeDrawingPadding()
                    .padding(horizontal = 24.dp, vertical = 20.dp),
                contentAlignment = Alignment.Center,
            ) {
                androidx.compose.runtime.CompositionLocalProvider(LocalOnSheet provides true, LocalHintInset provides 8.dp) {
                    Column(
                        Modifier
                            .widthIn(max = maxWidth)
                            .fillMaxWidth()
                            .floating(p, Radii.R20)
                            .clip(Radii.R20)
                            .background(p.pop)
                            .rim(p.dark, Radii.R20)
                            .pointerInput(Unit) { detectTapGestures(onTap = {}) }
                            .then(if (scroll) Modifier.verticalScroll(rememberScrollState()) else Modifier)
                            .padding(start = 16.dp, end = 16.dp, top = 18.dp, bottom = 20.dp),
                        content = content,
                    )
                }
            }
        }
    } else {
        val navBottom = WindowInsets.safeDrawing.asPaddingValues().calculateBottomPadding()
        ModalBottomSheet(
            onDismissRequest = {
                if (currentDirty) confirmDiscard = true else onClose()
            },
            modifier = Modifier.windowInsetsPadding(
                WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal),
            ),
            sheetState = rememberModalBottomSheetState(
                skipPartiallyExpanded = true,
                confirmValueChange = { target ->
                    if (target == androidx.compose.material3.SheetValue.Hidden && currentDirty) {
                        confirmDiscard = true
                        false
                    } else {
                        currentCanDismiss || target != androidx.compose.material3.SheetValue.Hidden
                    }
                },
            ),
            containerColor = p.sheet,
            shape = Radii.sheet,
            dragHandle = { Grab() },
            scrimColor = p.scrim,
            tonalElevation = 0.dp,
            contentWindowInsets = { WindowInsets(0, 0, 0, 0) },
        ) {
            ClearDialogBars()
            androidx.compose.runtime.CompositionLocalProvider(LocalOnSheet provides true, LocalHintInset provides 8.dp) {
                Column(
                    Modifier
                        .fillMaxWidth()
                        .then(if (scroll) Modifier.verticalScroll(rememberScrollState()) else Modifier)
                        .padding(start = 16.dp, end = 16.dp, bottom = navBottom + 24.dp),
                    content = content,
                )
            }
        }
    }
    if (confirmDiscard) DiscardChangesAlert(onDismiss = { confirmDiscard = false }) { confirmDiscard = false; onClose() }
}

@Composable
private fun DiscardChangesAlert(onDismiss: () -> Unit, onConfirm: () -> Unit) {
    val copy = uiText()
    Alert(
        title = copy(UiMessages.commonDiscardChangesTitle()),
        text = "",
        confirm = copy(UiMessages.commonDiscardChanges()),
        danger = true,
        cancel = copy(UiMessages.commonKeepEditing()),
        onDismiss = onDismiss,
        onConfirm = onConfirm,
    )
}

/**
 * How far in from its container a note or a title over a group starts, so that it lies 28 dp from the screen's
 * edge, where the group titles of a page are ([GLabel]). A container that is already 16 in (a sheet, a form
 * column) gives 12.
 */
val LocalHintInset = androidx.compose.runtime.compositionLocalOf { 24.dp }

/** 分组说明: 13 ink2 under a group, aligned to the 24 dp prose left edge; [inset] overrides where it starts. */
@Composable
fun Hint(text: String, modifier: Modifier = Modifier, color: Color? = null, inset: Dp = LocalHintInset.current) {
    Text(text, style = T.s13, color = color ?: pal.ink2, modifier = modifier.padding(horizontal = inset).padding(top = 8.dp))
}

/** A column that is 16 in from the screen's edge, as a form page's: its notes still start 24 in. */
@Composable
fun FormColumn(modifier: Modifier = Modifier, horizontalAlignment: Alignment.Horizontal = Alignment.Start, content: @Composable ColumnScope.() -> Unit) {
    Column(modifier.padding(horizontal = 16.dp), horizontalAlignment = horizontalAlignment) {
        androidx.compose.runtime.CompositionLocalProvider(LocalHintInset provides 8.dp) { content() }
    }
}

@Composable
fun FieldLabel(text: String, modifier: Modifier = Modifier) {
    Text(text, style = T.s13, color = pal.ink2, modifier = modifier.padding(horizontal = LocalHintInset.current).padding(top = 12.dp, bottom = 6.dp))
}

/** A choice in a sheet's list: title, optional description, a check when chosen; [icon] goes before the title. */
@Composable
fun ListItem(title: String, desc: String? = null, checked: Boolean = false, onClick: (() -> Unit)?, enabled: Boolean = true, danger: Boolean = false, small: String? = null, last: Boolean = false, trailing: (@Composable () -> Unit)? = null, icon: ImageVector? = null) {
    val p = pal
    val ink = if (!enabled) p.ink2 else if (danger) p.red else p.ink
    Row(
        Modifier.fillMaxWidth().heightIn(min = 50.dp).then(if (!last) Modifier.bottomLine(p.hair, 16.dp) else Modifier)
            .then(if (onClick != null) Modifier.rowClickable(enabled = enabled, minHeight = 50.dp, onClick = onClick) else Modifier).padding(horizontal = 16.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Column(Modifier.weight(1f).padding(vertical = 8.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                if (icon != null) {
                    Ic(icon, iconSize(T.s17), ink)
                    Spacer(Modifier.width(4.dp))
                }
                Text(title, style = if (desc != null) T.s17b else T.s17, color = ink)
                if (small != null) Text(small, style = T.s13, color = p.ink2, modifier = Modifier.padding(start = 4.dp))
            }
            if (desc != null) Text(desc, style = T.s13, color = p.ink2)
        }
        trailing?.invoke()
        if (checked) Mark(Lucide.Check, p.link, 16.dp)
    }
}

/** The rounded list [ListItem]s sit in: `group` (radius 22) inside a sheet, `card` (radius 26) on a page. */
@Composable
fun SheetList(modifier: Modifier = Modifier, content: @Composable ColumnScope.() -> Unit) {
    val p = pal
    val shape = if (LocalOnSheet.current) Radii.R22 else Radii.R26
    Column(modifier.fillMaxWidth().clip(shape).background(p.groupSurface()), content = content)
}

/** A confirmation dialog: `pop` ground, radius 26 (phone) / 20 (wide), `redFill` destructive button. */
@Composable
fun Alert(
    title: String,
    text: String,
    confirm: String,
    danger: Boolean = false,
    cancel: String = uiText(UiMessages.commonCancel()),
    confirmEnabled: Boolean = true,
    dismissEnabled: Boolean = true,
    onDismiss: () -> Unit,
    onConfirm: () -> Unit,
) {
    DialogCard({ if (dismissEnabled) onDismiss() }) {
        Text(title, style = T.s17b, color = pal.ink, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth().padding(bottom = if (text.isEmpty()) 20.dp else 6.dp))
        if (text.isNotEmpty()) Text(text, style = T.s15, color = pal.ink2, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth().padding(bottom = 20.dp))
        Btns {
            PillButton(cancel, { if (dismissEnabled) onDismiss() }, Modifier.weight(1f), enabled = dismissEnabled)
            PillButton(confirm, { if (confirmEnabled) onConfirm() }, Modifier.weight(1f), if (danger) ButtonKind.DANGER else ButtonKind.INK, enabled = confirmEnabled)
        }
    }
}

/** The shell of a dialog: centred, at most 340 wide, `pop` surface, radius 26 (phone) / 20 (wide), same-hue scrim, highlight rim and drop shadow. */
@Composable
fun DialogCard(onDismiss: () -> Unit, content: @Composable ColumnScope.() -> Unit) {
    val p = pal
    val shape = if (wideWindow()) Radii.R20 else Radii.R26
    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false),
    ) {
        ClearDialogBars(ownScrim = true)
        Box(
            Modifier
                .fillMaxSize()
                .background(p.scrim)
                .pointerInput(onDismiss) { detectTapGestures(onTap = { onDismiss() }) }
                .safeDrawingPadding()
                .padding(horizontal = 28.dp),
            contentAlignment = Alignment.Center,
        ) {
            Column(
                Modifier
                    .widthIn(max = 340.dp)
                    .fillMaxWidth()
                    .floating(p, shape)
                    .clip(shape)
                    .background(p.pop)
                    .rim(p.dark, shape)
                    .pointerInput(Unit) { detectTapGestures(onTap = {}) }
                    .padding(22.dp),
                content = content,
            )
        }
    }
}

/**
 * One choice of an action sheet. Not [enabled]: greyed and not tappable.
 * [note]: a small line under it, why it is not available or ([noteError])
 * how it failed. [busy]: it is running, shown with a spinner; the other
 * choices are then given not enabled and the sheet stays until it ends.
 * [keepOpen]: tapping it leaves the sheet open.
 */
class SheetAction(
    val text: String,
    val danger: Boolean = false,
    val warn: Boolean = false,
    val enabled: Boolean = true,
    val note: String = "",
    val noteError: Boolean = false,
    val busy: Boolean = false,
    val keepOpen: Boolean = false,
    val value: String? = null,
    val onClick: () -> Unit,
)

/**
 * The ⋯ menu (design-system §6 弹层与对话框): a gbg bottom sheet with [info]
 * at the top, what it is about, then each of [groups] as a rounded list of
 * its own. No centred buttons and no separate 取消.
 */
@Composable
fun ActionSheet(info: (@Composable () -> Unit)?, groups: List<List<SheetAction>>, onDismiss: () -> Unit) {
    val p = pal
    val busy = groups.any { g -> g.any { it.busy } }
    Sheet(onClose = { if (!busy) onDismiss() }, canDismiss = !busy) {
        if (info != null) Box(Modifier.fillMaxWidth().padding(start = 8.dp, end = 8.dp, bottom = 16.dp), contentAlignment = Alignment.CenterStart) { info() }
        groups.filter { it.isNotEmpty() }.forEachIndexed { gi, g ->
            Column(Modifier.fillMaxWidth().padding(top = if (gi > 0) 12.dp else 0.dp).clip(Radii.R22).background(p.group)) {
                g.forEachIndexed { i, a -> ActionSheetRow(a, first = i == 0) { if (!a.keepOpen) onDismiss(); a.onClick() } }
            }
        }
    }
}

/** The top of an [ActionSheet]: what it is about in bold, after [lead] if any, and a second line ([mono] for a path). */
@Composable
fun SheetInfo(title: String, sub: String, mono: Boolean = false, lead: (@Composable () -> Unit)? = null) {
    val p = pal
    Column(horizontalAlignment = Alignment.Start) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            lead?.invoke()
            Text(title, style = T.s17b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        if (sub.isNotEmpty()) Text(sub, style = if (mono) T.mono12.copy(fontSize = 13.sp) else T.s13, color = p.ink2, maxLines = 2, overflow = TextOverflow.Ellipsis)
    }
}

/** One row of an [ActionSheet] group: 17, its value at the end in ink2 and a chevron; a thin line above all but the [first]. */
@Composable
internal fun ActionSheetRow(a: SheetAction, first: Boolean = true, onClick: () -> Unit) {
    val p = pal
    val on = a.enabled && !a.busy
    Column(
        Modifier.fillMaxWidth().heightIn(min = 50.dp).then(if (first) Modifier else Modifier.topLine(p.hair, 16.dp))
            .rowClickable(enabled = on, minHeight = 50.dp, onClick = onClick).padding(start = 16.dp, end = 16.dp, top = 12.dp, bottom = 12.dp),
        horizontalAlignment = Alignment.Start,
        verticalArrangement = Arrangement.Center,
    ) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            if (a.busy) Spinner(p.ink2, size = 15.dp)
            Text(a.text, style = T.s17, color = if (!a.enabled) p.ink3 else if (a.danger && a.value == null) p.red else p.ink, modifier = Modifier.weight(1f))
            if (a.value != null) {
                Text(a.value, style = T.s17, color = if (a.danger) p.red else if (a.warn) p.waitInk else p.ink2,
                    textAlign = TextAlign.End, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.widthIn(max = 220.dp))
                Arrow(p.ink3, T.s15)
            }
        }
        if (a.note.isNotEmpty()) Text(a.note, style = T.s13, color = if (a.noteError) p.red else p.ink2, modifier = Modifier.padding(top = 2.dp))
    }
}

/** A code or command block: `code` ground, radius 14, mono 13 ink2. */
@Composable
fun Code(text: String, modifier: Modifier = Modifier, maxLines: Int = Int.MAX_VALUE, bg: Color? = null) {
    val p = pal
    Box(modifier.fillMaxWidth().clip(Radii.R14).background(bg ?: p.code).padding(horizontal = 14.dp, vertical = 10.dp)) {
        Text(text, style = T.mono13, color = p.ink2, maxLines = maxLines, overflow = TextOverflow.Ellipsis)
    }
}

/** A field's box: `soft`, radius 14, at least 48 tall. */
@Composable
fun FieldBox(modifier: Modifier = Modifier, content: @Composable BoxScope.() -> Unit) {
    Box(modifier.fillMaxWidth().heightIn(min = 48.dp).clip(Radii.R14).background(pal.soft).padding(horizontal = 14.dp, vertical = 12.dp), contentAlignment = Alignment.CenterStart, content = content)
}

internal val WIDE_WINDOW_MIN_WIDTH = 840.dp

@Composable
fun InputAlert(
    title: String,
    initial: String,
    placeholder: String,
    confirm: String,
    onDismiss: () -> Unit,
    dismiss: String = uiText(UiMessages.commonCancel()),
    text: String? = null,
    error: String = "",
    confirmEnabled: Boolean = true,
    maxLength: Int = 40,
    onConfirm: (String) -> Unit,
) {
    var value by remember(initial) { androidx.compose.runtime.mutableStateOf(initial) }
    DialogCard(onDismiss) {
        Text(title, style = T.s17b, color = pal.ink, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth().padding(bottom = 14.dp))
        InputField(value, { value = it.take(maxLength) }, placeholder)
        if (text != null) Text(text, style = T.s13, color = pal.ink2, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth().padding(top = 4.dp))
        if (error.isNotEmpty()) Notice(error, Modifier.padding(top = 10.dp), NoticeTone.ERROR)
        Btns(Modifier.padding(top = 14.dp)) {
            PillButton(dismiss, onDismiss, Modifier.weight(1f))
            PillButton(confirm, { onConfirm(value) }, Modifier.weight(1f), ButtonKind.INK, enabled = confirmEnabled)
        }
    }
}

/**
 * A status mark (design-system §5): check for done, x for failed, minus for
 * canceled, and loader-circle for in progress, which turns once in 0.9 s.
 * With the system's animations off the transition does not run and it
 * stays still.
 */
@Composable
fun Mark(icon: ImageVector, color: Color, size: Dp = 12.dp) {
    if (icon !== Lucide.LoaderCircle) return Ic(icon, size, color)
    val transition = androidx.compose.animation.core.rememberInfiniteTransition(label = "spinner")
    val angle by transition.animateFloat(0f, 360f,
        androidx.compose.animation.core.infiniteRepeatable(androidx.compose.animation.core.tween(900, easing = androidx.compose.animation.core.LinearEasing)),
        label = "rotation")
    Ic(icon, size, color, Modifier.rotate(if (Motion.reduced) 0f else angle))
}

@Composable
internal fun StatusDotView(
    dot: io.github.lewin671.remoteagent.core.proto.MachineStatusDot,
    size: Dp = 7.dp,
    modifier: Modifier = Modifier,
) {
    val p = pal
    val color = when (dot) {
        io.github.lewin671.remoteagent.core.proto.MachineStatusDot.MACHINE_STATUS_DOT_GREEN_LIVE -> p.green
        io.github.lewin671.remoteagent.core.proto.MachineStatusDot.MACHINE_STATUS_DOT_ORANGE_STATIC -> p.waitB
        io.github.lewin671.remoteagent.core.proto.MachineStatusDot.MACHINE_STATUS_DOT_RED_STATIC -> p.red
        else -> p.ink3
    }
    val live = dot == io.github.lewin671.remoteagent.core.proto.MachineStatusDot.MACHINE_STATUS_DOT_GREEN_LIVE &&
        !Motion.reduced && !LocalChartFrozen.current
    val pulse = if (live) {
        androidx.compose.animation.core.rememberInfiniteTransition(label = "status-dot")
            .animateFloat(
                1f,
                0.35f,
                androidx.compose.animation.core.infiniteRepeatable(
                    androidx.compose.animation.core.tween(1100),
                    androidx.compose.animation.core.RepeatMode.Reverse,
                ),
                label = "pulse",
            ).value
    } else 1f
    Box(modifier.size(size).clip(CircleShape).background(color.copy(alpha = color.alpha * pulse)))
}
