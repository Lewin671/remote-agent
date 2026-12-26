package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.TextFieldValue
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.PaddingValues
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
import androidx.compose.foundation.layout.exclude
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.layout.wrapContentWidth
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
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
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.text
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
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

/** A [GroupCard] with a page's margins around it. */
@Composable
fun Group(modifier: Modifier = Modifier, rows: List<@Composable () -> Unit>) {
    GroupCard(modifier.padding(start = 16.dp, end = 16.dp, bottom = 12.dp), rows)
}

/** A grouped list (radius 26 on pages, 22 inside sheets, 0.5dp hairlines between rows) in a column that is 16 in already: a sheet, a form. */
@Composable
fun GroupCard(modifier: Modifier = Modifier, rows: List<@Composable () -> Unit>) {
    val p = pal
    val shape = if (LocalOnSheet.current) Radii.R22 else if (wideWindow()) Radii.R16 else Radii.R26
    Column(
        modifier
            .fillMaxWidth()
            .clip(shape)
            .background(p.groupSurface())
            .then(if (LocalOnSheet.current) Modifier else Modifier.rim(p.dark, shape)),
    ) {
        rows.forEachIndexed { i, r ->
            Box(if (i > 0) Modifier.topLine(p.hair, 16.dp) else Modifier) { r() }
        }
    }
}

/** A row's name: 17, 15 in a wide window. */
internal val rowTitleStyle: TextStyle @Composable get() = if (wideWindow()) T.s15 else T.s17

/** What a row says at its end: 16, 15 in a wide window. */
internal val rowValueStyle: TextStyle @Composable get() = if (wideWindow()) T.s15 else T.s16

/**
 * A row in a group: its name with a value at the right. A row that goes somewhere
 * has a [chevron], after its value, or at its end without one; one that does
 * something is blue ([action]) or red ([danger]), its chevron right after
 * the text and an [icon] such as a plus before it. [singleLineValue] keeps compact
 * settings on one line, including at large font sizes, and truncates the trailing value.
 * [sub] is a line under the text, [valueLead] stands before the value, as the dot of a computer that is online.
 * [menu] is for a value picked where it stands ([MenuRow]).
 * [valueTail] follows the value after a dot, or stands on a line of its own under it when both do not fit on one.
 */
@Composable
fun GRow(
    text: String,
    value: String? = null,
    onClick: (() -> Unit)? = null,
    chevron: Boolean = false,
    menu: Boolean = false,
    action: Boolean = false,
    danger: Boolean = false,
    enabled: Boolean = true,
    valueColor: Color? = null,
    lead: (@Composable () -> Unit)? = null,
    trailing: (@Composable () -> Unit)? = null,
    icon: ImageVector? = null,
    singleLineValue: Boolean = false,
    sub: String? = null,
    valueLead: (@Composable () -> Unit)? = null,
    valueTail: String? = null,
) {
    val p = pal
    val wide = wideWindow()
    val rowHeight = if (wide) 46.dp else 54.dp
    val titleStyle = rowTitleStyle
    val valStyle = rowValueStyle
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
                valueLead?.invoke()
                Text(listOfNotNull(value, valueTail).joinToString(" · "), style = valStyle, color = valueColor ?: p.ink2, textAlign = TextAlign.End, modifier = Modifier.weight(1f, fill = false))
                if (chevron || menu) Arrow(p.ink3, T.s15, down = menu)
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
        val name: @Composable (Modifier) -> Unit = { modifier ->
            Column(modifier.padding(vertical = if (sub != null) 8.dp else if (wide) 10.dp else 12.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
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
                if (sub != null) Text(sub, style = T.s13, color = p.ink2)
            }
        }
        if (value == null) name(Modifier.weight(1f)) else RowSplit(Modifier.weight(1f), { name(Modifier) }) {
            Row(Modifier.padding(vertical = 8.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                valueLead?.invoke()
                if (valueTail != null) OneLineOrTwo(AnnotatedString(value), AnnotatedString(valueTail), valStyle, valueColor ?: p.ink2, Modifier.weight(1f, fill = false))
                else Text(value, style = valStyle, color = valueColor ?: p.ink2, textAlign = TextAlign.End, maxLines = if (singleLineValue) 1 else 2, overflow = if (singleLineValue) TextOverflow.Ellipsis else TextOverflow.Clip, modifier = Modifier.weight(1f, fill = false))
                if (chevron || menu) Arrow(p.ink3, T.s15, down = menu)
            }
        }
        trailing?.invoke()
        if (chevron && value == null && !action) Arrow(p.ink3, T.s15)
    }
}

/** [value] and [tail] with a dot between them when that fits on one line, otherwise one under the other: a [value] too long for its line is cut, the [tail] is not. */
@Composable
internal fun OneLineOrTwo(value: AnnotatedString, tail: AnnotatedString, style: TextStyle, color: Color, modifier: Modifier = Modifier, align: Alignment.Horizontal = Alignment.End) {
    val whole = buildAnnotatedString { append(value); append(" · "); append(tail) }
    Layout({
        Text(whole, style = style, color = color, maxLines = 1)
        Column(horizontalAlignment = align) {
            Text(value, style = style, color = color, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(tail, style = style, color = color, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }, modifier.clearAndSetSemantics { this.text = whole }) { (one, two), space ->
        val fits = one.maxIntrinsicWidth(Constraints.Infinity) <= space.maxWidth
        val shown = (if (fits) one else two).measure(space.copy(minWidth = 0, minHeight = 0))
        layout(shown.width, shown.height) { shown.placeRelative(0, 0) }
    }
}

/** A row's width between its name and its value: both whole when they fit; if not, the name first, and what it leaves for the value, though never less than two fifths. */
@Composable
private fun RowSplit(modifier: Modifier, name: @Composable () -> Unit, value: @Composable () -> Unit) {
    Layout({ Box { name() }; Box { value() } }, modifier) { (first, second), space ->
        val room = (space.maxWidth - 10.dp.roundToPx()).coerceAtLeast(0)
        val left = room - first.maxIntrinsicWidth(Constraints.Infinity)
        val kept = second.maxIntrinsicWidth(Constraints.Infinity).coerceAtMost(maxOf(left, room * 2 / 5))
        val names = first.measure(Constraints(maxWidth = room - kept))
        val values = second.measure(Constraints(maxWidth = kept))
        val height = maxOf(names.height, values.height)
        layout(space.maxWidth, height) {
            names.placeRelative(0, (height - names.height) / 2)
            values.placeRelative(space.maxWidth - values.width, (height - values.height) / 2)
        }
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

/** The title over a group: `14 / 600` `ink2`, and `13 / 600` in a wide window. 20 under the card before it, 12 of which is the card's own, and 6 over its own. */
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
    val side = LocalHintInset.current
    val style = if (wide) T.s13b else T.s14b
    Row(
        modifier.fillMaxWidth().padding(start = side, end = side, top = 8.dp, bottom = 6.dp),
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
            Text(trailing, style = (if (wide) T.s13 else T.s14).digits(), color = p.ink2)
        }
    }
}

/** The grab handle and title row of a sheet (title left edge aligned at 24dp = 16dp sheet padding + 8dp). */
@Composable
fun SheetHead(title: String, action: String? = null, onAction: (() -> Unit)? = null, onBack: (() -> Unit)? = null, actionEnabled: Boolean = true) {
    val p = pal
    // On a second step the phone's own Back does what the arrow does, instead of closing the whole sheet.
    if (onBack != null) BackHandler(onBack = onBack)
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
        if (action != null) Box(
            Modifier.heightIn(min = 48.dp).widthIn(min = 48.dp).tap(actionEnabled) { onAction?.invoke() }.disabledAlpha(actionEnabled),
            contentAlignment = Alignment.Center,
        ) { Text(action, style = T.s17, color = p.link, maxLines = 1) }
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
 * - Wide/tablet (`>= 840dp`): centered floating dialog (`<= maxWidth`) on the same ground (`Radii.R20`),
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
    // Whether the sheet may go now. One with changes asks first, and stays where it is meanwhile.
    val mayGo = {
        if (currentCanDismiss && currentDirty) confirmDiscard = true
        currentCanDismiss && !currentDirty
    }
    if (wideWindow()) {
        val dismissFromScrim = { if (mayGo()) onClose() }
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
                            .background(p.sheet)
                            .rim(p.dark, Radii.R20)
                            .pointerInput(Unit) { detectTapGestures(onTap = {}) }
                            .then(if (scroll) Modifier.verticalScrollFaded() else Modifier)
                            .padding(start = 16.dp, end = 16.dp, top = 18.dp, bottom = 20.dp),
                        content = content,
                    )
                }
            }
        }
    } else {
        ModalBottomSheet(
            onDismissRequest = onClose,
            modifier = Modifier.windowInsetsPadding(
                WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal),
            ),
            sheetState = rememberModalBottomSheetState(
                skipPartiallyExpanded = true,
                confirmValueChange = { it != androidx.compose.material3.SheetValue.Hidden || mayGo() },
            ),
            containerColor = p.sheet,
            shape = Radii.sheet,
            dragHandle = { Grab() },
            scrimColor = p.scrim,
            tonalElevation = 0.dp,
            contentWindowInsets = { WindowInsets(0, 0, 0, 0) },
        ) {
            ClearDialogBars()
            // Material answers a back press by sliding the sheet away before it asks whether it may go, and never brings it back.
            BackHandler(enabled = dirty || !canDismiss) { mayGo() }
            // Material already keeps the sheet above the keyboard: what is left to clear is the navigation bar.
            val navBottom = WindowInsets.safeDrawing.exclude(WindowInsets.ime).asPaddingValues().calculateBottomPadding()
            androidx.compose.runtime.CompositionLocalProvider(LocalOnSheet provides true, LocalHintInset provides 8.dp) {
                Column(
                    Modifier
                        .fillMaxWidth()
                        .then(if (scroll) Modifier.verticalScrollFaded(covered = navBottom) else Modifier)
                        .padding(start = 16.dp, end = 16.dp, bottom = navBottom + 24.dp),
                    content = content,
                )
            }
        }
    }
    if (confirmDiscard) DiscardAlert(onDismiss = { confirmDiscard = false }) { confirmDiscard = false; onClose() }
}

/** The one question asked before what has been typed or picked is thrown away. */
@Composable
internal fun DiscardAlert(onDismiss: () -> Unit, onConfirm: () -> Unit) {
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
 * How far in from its container the words around groups start (the titles over them, the notes under them, and words
 * that stand on their own), so that they lie 24 from the edge of the screen or of a wide window's column. A
 * container that is 16 in already (a sheet, a form column) gives 8.
 */
val LocalHintInset = androidx.compose.runtime.compositionLocalOf { 24.dp }

/**
 * What the group above needs said: 13 ink2. It sits 8 under its own card and 20 over the next one, so that it reads
 * as the first one's; several follow each other 6 apart. Empty ones are left out.
 */
@Composable
fun GroupNote(vararg notes: String, color: Color = pal.ink2) {
    val shown = notes.filter { it.isNotEmpty() }
    if (shown.isEmpty()) return
    // A group leaves 12 under itself; a note takes 4 of them back.
    Column(Modifier.offset(y = (-4).dp).padding(horizontal = LocalHintInset.current).padding(bottom = 16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        for (note in shown) Text(note, style = T.s13, color = color)
    }
}

/** A note under a card that leaves no space under itself, as those of a sheet and a form: 13 ink2, 8 down; [inset] overrides where it starts. */
@Composable
fun Hint(text: String, modifier: Modifier = Modifier, color: Color? = null, inset: Dp = LocalHintInset.current) {
    Text(text, style = T.s13, color = color ?: pal.ink2, modifier = modifier.padding(horizontal = inset).padding(top = 8.dp))
}

/** A column that is 16 in from the screen's edge, as a form page's: the words in it still start where a page's do. */
@Composable
fun FormColumn(modifier: Modifier = Modifier, horizontalAlignment: Alignment.Horizontal = Alignment.Start, content: @Composable ColumnScope.() -> Unit) {
    Column(modifier.padding(horizontal = 16.dp), horizontalAlignment = horizontalAlignment) {
        androidx.compose.runtime.CompositionLocalProvider(LocalHintInset provides 8.dp) { content() }
    }
}

@Composable
fun FieldLabel(text: String, modifier: Modifier = Modifier) {
    Text(text, style = T.s13b, color = pal.ink2, modifier = modifier.padding(horizontal = LocalHintInset.current).padding(top = 16.dp, bottom = 6.dp))
}

/** What a sheet is still reading, in the place of what it will show. */
@Composable
fun LoadingRow(text: String = uiText(UiMessages.projectsReadingDirectory()), inset: Dp = LocalHintInset.current) = IconText(Lucide.LoaderCircle, text, pal.ink2, modifier = Modifier.padding(horizontal = inset, vertical = 12.dp))

/** Words that stand on their own, on a page or in a sheet: they start where its titles do. */
@Composable
fun Prose(text: String, modifier: Modifier = Modifier, style: TextStyle = T.s13, color: Color = pal.ink2) {
    Text(text, style = style, color = color, modifier = modifier.padding(horizontal = LocalHintInset.current))
}

/** A choice in a sheet's list: title, optional description, a check when chosen; [icon] goes before the title, [small] after it or, with no room left, under it. */
@Composable
fun ListItem(title: String, desc: String = "", checked: Boolean = false, onClick: (() -> Unit)?, enabled: Boolean = true, danger: Boolean = false, small: String = "", last: Boolean = false, trailing: (@Composable () -> Unit)? = null, icon: ImageVector? = null) {
    val p = pal
    val wide = wideWindow()
    val rowHeight = if (wide) 46.dp else 52.dp
    val style = if (wide) T.s15 else T.s17
    val ink = if (!enabled) p.ink2 else if (danger) p.red else p.ink
    Row(
        Modifier.fillMaxWidth().heightIn(min = rowHeight).then(if (!last) Modifier.bottomLine(p.hair, 16.dp) else Modifier)
            .then(if (onClick != null) Modifier.rowClickable(enabled = enabled, minHeight = rowHeight, onClick = onClick) else Modifier).padding(horizontal = 16.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Column(Modifier.weight(1f).padding(vertical = 8.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                if (icon != null) {
                    Ic(icon, iconSize(style), ink)
                    Spacer(Modifier.width(4.dp))
                }
                FlowRow(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    Text(title, style = style, color = ink, modifier = Modifier.alignByBaseline())
                    if (small.isNotEmpty()) Text(small, style = T.s13, color = p.ink2, modifier = Modifier.alignByBaseline())
                }
            }
            if (desc.isNotEmpty()) Text(desc, style = T.s13, color = p.ink2)
        }
        trailing?.invoke()
        if (checked) Mark(Lucide.Check, p.link, 16.dp)
    }
}

/** The last row of a list of models that leaves some out: it shows them in place. */
@Composable
fun AllModelsRow(onClick: () -> Unit) {
    val wide = wideWindow()
    val rowHeight = if (wide) 46.dp else 52.dp
    Row(Modifier.fillMaxWidth().heightIn(min = rowHeight).rowClickable(minHeight = rowHeight, onClick = onClick).padding(horizontal = 16.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(uiText(UiMessages.modelsAll()), Modifier.weight(1f), style = if (wide) T.s15 else T.s17, color = pal.link)
        Arrow(pal.ink3, T.s15, down = true)
    }
}

/** The rounded list [ListItem]s sit in: `group` (radius 22) inside a sheet, `card` (radius 26) on a page. */
@Composable
fun SheetList(modifier: Modifier = Modifier, content: @Composable ColumnScope.() -> Unit) {
    val p = pal
    val shape = if (LocalOnSheet.current) Radii.R22 else if (wideWindow()) Radii.R16 else Radii.R26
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
        DialogWords(title, text)
        Btns {
            PillButton(cancel, { if (dismissEnabled) onDismiss() }, Modifier.weight(1f), enabled = dismissEnabled)
            PillButton(confirm, { if (confirmEnabled) onConfirm() }, Modifier.weight(1f), if (danger) ButtonKind.DANGER else ButtonKind.INK, enabled = confirmEnabled)
        }
    }
}

/** What a dialog asks (17 semibold) and what it means (15), 8 apart and 18 over the buttons, set from the left as everything else is. */
@Composable
fun DialogWords(title: String, text: String = "") {
    Text(title, style = T.s17b.copy(lineBreak = LineBreak.Heading), color = pal.ink, modifier = Modifier.fillMaxWidth().padding(bottom = if (text.isEmpty()) 20.dp else 8.dp).semantics { heading() })
    if (text.isNotEmpty()) Text(text, style = T.s15, color = pal.ink2, modifier = Modifier.fillMaxWidth().padding(bottom = 18.dp))
}

/** The shell of a dialog: centred, at most [maxWidth] wide, `pop` surface, radius 26 (phone) / 20 (wide), same-hue scrim, highlight rim and drop shadow. */
@Composable
fun DialogCard(
    onDismiss: () -> Unit,
    maxWidth: Dp = if (wideWindow()) 380.dp else 340.dp,
    margin: Dp = 28.dp,
    padding: PaddingValues = PaddingValues(start = 20.dp, top = 22.dp, end = 20.dp, bottom = 20.dp),
    content: @Composable ColumnScope.() -> Unit,
) {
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
                .padding(horizontal = margin, vertical = 12.dp),
            contentAlignment = Alignment.Center,
        ) {
            Column(
                Modifier
                    .widthIn(max = maxWidth)
                    .fillMaxWidth()
                    .floating(p, shape)
                    .clip(shape)
                    .background(p.pop)
                    .rim(p.dark, shape)
                    .pointerInput(Unit) { detectTapGestures(onTap = {}) }
                    .padding(padding),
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
    Sheet(onDismiss, canDismiss = !busy) {
        if (info != null) Box(Modifier.fillMaxWidth().padding(start = 8.dp, end = 8.dp, bottom = 16.dp), contentAlignment = Alignment.CenterStart) { info() }
        groups.filter { it.isNotEmpty() }.forEachIndexed { gi, g ->
            Column(Modifier.fillMaxWidth().padding(top = if (gi > 0) 12.dp else 0.dp).clip(Radii.R22).background(p.group)) {
                g.forEachIndexed { i, a -> ActionSheetRow(a, first = i == 0) { if (!a.keepOpen) onDismiss(); a.onClick() } }
            }
        }
    }
}

/** The top of an [ActionSheet]: what it is about in bold, after [lead] if any, and a second line. */
@Composable
fun SheetInfo(title: String, sub: String, lead: (@Composable () -> Unit)? = null) {
    val p = pal
    Column(horizontalAlignment = Alignment.Start) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            lead?.invoke()
            Text(title, style = T.s17b, color = p.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
        if (sub.isNotEmpty()) Text(sub, style = T.s13, color = p.ink2, maxLines = 2, overflow = TextOverflow.Ellipsis)
    }
}

/** One row of an [ActionSheet] group: 17, its value at the end in ink2 and a chevron; a thin line above all but the [first]. The name keeps its room, a long value gives way. */
@Composable
internal fun ActionSheetRow(a: SheetAction, first: Boolean = true, onClick: () -> Unit) {
    val p = pal
    val wide = wideWindow()
    val on = a.enabled && !a.busy
    val rowHeight = if (wide) 46.dp else 52.dp
    Row(
        Modifier.fillMaxWidth().heightIn(min = rowHeight).then(if (first) Modifier else Modifier.topLine(p.hair, 16.dp))
            .rowClickable(enabled = on, minHeight = rowHeight, onClick = onClick).padding(horizontal = 16.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Column(if (a.value == null) Modifier.weight(1f) else Modifier) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (a.busy) Spinner(p.ink2, size = 15.dp)
                Text(a.text, style = if (wide) T.s15 else T.s17, color = if (!a.enabled) p.ink3 else if (a.busy) p.ink2 else if (a.danger && a.value == null) p.red else p.ink)
            }
            if (a.note.isNotEmpty()) Text(a.note, style = T.s13, color = if (a.noteError) p.red else p.ink2)
        }
        if (a.value != null) Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp, Alignment.End)) {
            if (a.value.isNotEmpty()) Text(a.value, Modifier.weight(1f, fill = false), style = if (wide) T.s15 else T.s16, maxLines = 1, overflow = TextOverflow.Ellipsis,
                color = if (!a.enabled) p.ink3 else if (a.danger) p.red else if (a.warn) p.waitInk else p.ink2)
            Arrow(p.ink3, T.s15)
        }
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

/** A field's box: `soft`, radius 22, at least 48 tall. */
@Composable
fun FieldBox(modifier: Modifier = Modifier, content: @Composable BoxScope.() -> Unit) {
    Box(modifier.fillMaxWidth().heightIn(min = 48.dp).clip(Radii.R22).background(pal.soft).padding(horizontal = 16.dp, vertical = 12.dp), contentAlignment = Alignment.CenterStart, content = content)
}

internal val WIDE_WINDOW_MIN_WIDTH = 840.dp

/**
 * A dialog that asks for a few words: [title], the box with [initial] in it and all of it chosen, [note] or in red why
 * saving them failed (13), and the buttons. The keyboard comes up with it: there is nothing else to do in it.
 * [clean] is what may be typed, applied to every change; while [busy] the dialog cannot be left.
 */
@Composable
fun InputAlert(
    title: String,
    initial: String,
    placeholder: String,
    note: String,
    confirm: String = uiText(UiMessages.commonSave()),
    error: String = "",
    busy: Boolean = false,
    enabled: Boolean = true,
    readOnly: Boolean = false,
    clean: (String) -> String = { it },
    onChange: (String) -> Unit = {},
    onDismiss: () -> Unit,
    onConfirm: (String) -> Unit,
) {
    val p = pal
    var value by remember { mutableStateOf(TextFieldValue(initial, TextRange(0, initial.length))) }
    val focus = remember { FocusRequester() }
    fun save() { if (enabled && !busy) onConfirm(value.text) }
    DialogCard({ if (!busy) onDismiss() }) {
        // The keyboard only comes up for a window that has the focus, and a dialog gets it a moment after it opens.
        val window = LocalWindowInfo.current
        LaunchedEffect(window) { snapshotFlow { window.isWindowFocused }.collect { if (it) focus.requestFocus() } }
        Text(title, style = T.s17b, color = p.ink, modifier = Modifier.fillMaxWidth().padding(bottom = 12.dp).semantics { heading() })
        BasicTextField(
            value,
            { typed ->
                val kept = clean(typed.text.replace('\n', ' ').replace('\r', ' '))
                fun at(i: Int) = i.coerceAtMost(kept.length)
                val composing = typed.composition?.let { TextRange(at(it.start), at(it.end)) }?.takeIf { !it.collapsed }
                val changed = kept != value.text
                value = if (kept == typed.text) typed else TextFieldValue(kept, TextRange(at(typed.selection.start), at(typed.selection.end)), composing)
                if (changed) onChange(kept)
            },
            Modifier.fillMaxWidth().focusRequester(focus),
            readOnly = readOnly,
            textStyle = T.s17.copy(color = p.ink),
            cursorBrush = SolidColor(p.link),
            singleLine = true,
            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
            keyboardActions = KeyboardActions(onDone = { save() }),
            decorationBox = { inner ->
                FieldBox {
                    if (value.text.isEmpty()) Text(placeholder, style = T.s17, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    inner()
                }
            },
        )
        Text(error.ifEmpty { note }, style = T.s13, color = if (error.isEmpty()) p.ink2 else p.red, modifier = Modifier.fillMaxWidth().padding(top = 8.dp))
        Btns(Modifier.padding(top = 16.dp)) {
            PillButton(uiText(UiMessages.commonCancel()), onDismiss, Modifier.weight(1f), enabled = !busy)
            PillButton(confirm, ::save, Modifier.weight(1f), ButtonKind.INK, enabled = enabled && !busy)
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
    val angle = if (!Motion.reduced) {
        androidx.compose.animation.core.rememberInfiniteTransition(label = "spinner").animateFloat(
            0f,
            360f,
            androidx.compose.animation.core.infiniteRepeatable(
                androidx.compose.animation.core.tween(900, easing = androidx.compose.animation.core.LinearEasing),
            ),
            label = "rotation",
        )
    } else null
    Ic(icon, size, color, Modifier.graphicsLayer { rotationZ = angle?.value ?: 0f })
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
            )
    } else null
    Box(
        modifier
            .size(size)
            .graphicsLayer { alpha = pulse?.value ?: 1f }
            .clip(CircleShape)
            .background(color),
    )
}
