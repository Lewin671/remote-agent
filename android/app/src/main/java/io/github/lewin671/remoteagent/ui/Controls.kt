package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.ui.text.rememberTextMeasurer
import io.github.lewin671.remoteagent.core.UiMessages
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.tween
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.offset
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.layout.onPlaced
import androidx.compose.ui.layout.positionInParent
import androidx.compose.ui.unit.IntOffset
import kotlin.math.roundToInt
import kotlinx.coroutines.launch
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

/*
 * The buttons, notices and titles of design-system §6, for every screen of
 * client-v58. A screen has at most one [InkButton]: the one thing it is
 * there to do.
 */

/** The kinds of button (design-system §6 按钮). The white one on the dark card is [CardButton]. */
enum class ButtonKind {
    /** Ink, the screen's one main action. */
    INK,
    /** fill2 with ink text: 取消, 再试一次, 拒绝. */
    SECONDARY,
    /** Solid red: only in a confirmation. */
    DANGER,
}

/**
 * A pill button: 17 / 600, 48 tall, or 15 and 38 when [small]. Greyed to
 * 40% when not [enabled]. [icon] goes before the words.
 */
@Composable
fun PillButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    kind: ButtonKind = ButtonKind.SECONDARY,
    enabled: Boolean = true,
    small: Boolean = false,
    icon: ImageVector? = null,
    shape: androidx.compose.ui.graphics.Shape = Radii.Pill,
) {
    val p = pal
    val (back, fore) = when (kind) {
        ButtonKind.INK -> p.btn to p.btnFg
        ButtonKind.SECONDARY -> p.fill2 to p.ink
        ButtonKind.DANGER -> p.red to Color.White
    }
    Row(
        modifier.heightIn(min = if (small) 38.dp else 48.dp).disabledAlpha(enabled).clip(shape).background(back)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick).padding(horizontal = if (small) 18.dp else 22.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally),
    ) {
        if (icon != null) Ic(icon, if (small) 18.dp else 20.dp, fore)
        Text(text, style = if (small) T.s15b else T.s17b, color = fore, textAlign = TextAlign.Center, maxLines = 2)
    }
}

/** The ink new button at the bottom right: 「新任务」「新定时」, 56 tall and floating; greyed and flat when it cannot be used. */
@Composable
fun InkFab(text: String, icon: ImageVector, onClick: () -> Unit, modifier: Modifier = Modifier, enabled: Boolean = true, quiet: Boolean = false) {
    val p = pal
    // [quiet]: another thing on the page is the one to do (an approval waits), so this steps back to glass.
    val ink = if (quiet) p.ink else p.btnFg
    Row(
        // The fade wraps the whole button, including its ink background: placed before it in the
        // chain, alpha would only dim the icon and words and leave a flat black pill behind them.
        modifier.heightIn(min = 56.dp)
            .disabledAlpha(enabled, .35f)
            .then(if (quiet) Modifier.glass(p, Radii.Pill) else Modifier.floating(p, Radii.Pill, enabled).clip(Radii.Pill).background(p.btn))
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick).padding(start = 18.dp, end = 22.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Ic(icon, 20.dp, ink)
        Text(text, style = T.s17b, color = ink, maxLines = 1)
    }
}

/**
 * A text action (design-system §6 文字操作): blue, or red when it loses
 * something; 44 tall. [chevron] ends one that goes elsewhere (right) or opens
 * in place (down / up).
 */
@Composable
fun TextLink(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    style: TextStyle = T.s15,
    danger: Boolean = false,
    enabled: Boolean = true,
    chevron: ImageVector? = null,
    color: Color? = null,
) {
    val c = color ?: if (danger) pal.red else pal.blue
    Row(
        modifier.heightIn(min = 44.dp).widthIn(min = 44.dp).disabledAlpha(enabled).clickable(enabled = enabled, role = Role.Button, onClick = onClick),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(text, style = style, color = c, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
        if (chevron != null) {
            Spacer(Modifier.width(2.dp))
            Ic(chevron, iconSize(style), c)
        }
    }
}

/** How a notice reads: grey, red for an error, orange for what the user has to handle. */
enum class NoticeTone { PLAIN, ERROR, WARN }

/**
 * A notice on a page (design-system §6 提示条): gbg, radius 18, 13 ink2; the
 * words at the left and at most one text action at the right.
 */
@Composable
fun Notice(
    text: String,
    modifier: Modifier = Modifier,
    tone: NoticeTone = NoticeTone.PLAIN,
    action: String? = null,
    onAction: (() -> Unit)? = null,
    icon: ImageVector? = null,
    actionEnabled: Boolean = true,
) {
    val p = pal
    val ink = when (tone) {
        NoticeTone.PLAIN -> p.ink2
        NoticeTone.ERROR -> p.red
        NoticeTone.WARN -> p.orangeInk
    }
    Row(
        modifier.fillMaxWidth().clip(Radii.R18).background(if (tone == NoticeTone.WARN) p.orangeSoft else p.card())
            .padding(start = 14.dp, end = if (action != null) 6.dp else 14.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (icon != null) Ic(icon, 16.dp, ink)
        Text(text, style = T.s13, color = ink, modifier = Modifier.weight(1f).padding(vertical = 12.dp))
        if (action != null) Box(
            Modifier.heightIn(min = 44.dp).widthIn(min = 44.dp).clickable(enabled = actionEnabled, role = Role.Button) { onAction?.invoke() }.padding(horizontal = 8.dp),
            contentAlignment = Alignment.Center,
        ) { Text(action, style = T.s13b, color = if (actionEnabled) p.blue else p.ink3, maxLines = 1) }
    }
}

/**
 * A group's title on a page of rows (design-system §6 分组标题): 进行中 is 15
 * / 600 ink; a [date] group of ended sessions one step lighter, 13 ink2.
 */
@Composable
fun GroupTitle(text: String, modifier: Modifier = Modifier, date: Boolean = false) {
    val p = pal
    Row(
        modifier.fillMaxWidth().padding(start = 24.dp, end = 24.dp, top = if (date) 26.dp else 30.dp, bottom = 4.dp).semantics(mergeDescendants = true) {},
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(text, style = if (date) T.s13 else T.s15b, color = if (date) p.ink2 else p.ink, modifier = Modifier.weight(1f))
    }
}

/**
 * A project's avatar (design-system §2): its name's first letter, ink on a
 * fill2 circle, the same for every project: colour only says a state. [all]
 * is 全部项目's 全.
 */
@Composable
fun ProjectAvatar(name: String, size: Int = 28, all: Boolean = false) {
    val p = pal
    // The letter only decorates the name beside it: hidden from screen readers (design-system §5).
    Box(Modifier.clearAndSetSemantics {}.size(size.dp).clip(CircleShape).background(p.fill2), contentAlignment = Alignment.Center) {
        Text(
            if (all) uiText(UiMessages.commonAllProjectsAvatar()) else name.take(1).lowercase(),
            // In the circle's own scale: the letter does not grow past it with the font size.
            style = ts(with(LocalDensity.current) { (size / 2).dp.toSp() }, FontWeight.Bold, 1.2f),
            color = p.ink,
        )
    }
}

/**
 * The title filter (design-system §6 筛选框): a fill pill 40 tall with ⌕ and
 * 按标题筛选, and ✕ to clear once something is typed.
 */
@Composable
fun FilterField(value: String, onChange: (String) -> Unit, modifier: Modifier = Modifier, placeholder: String = uiText(UiMessages.homeFilterTitle())) {
    val clearLabel = uiText(UiMessages.homeClearFilter())
    val p = pal
    BasicTextField(
        value,
        onChange,
        modifier.fillMaxWidth().testTag("title-filter"),
        singleLine = true,
        textStyle = T.s17.copy(color = p.ink),
        cursorBrush = SolidColor(p.orange),
        decorationBox = { inner ->
            Row(
                Modifier.fillMaxWidth().heightIn(min = 40.dp).clip(Radii.Pill).background(p.fill).padding(start = 14.dp, end = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Ic(Lucide.Search, 18.dp, p.ink3)
                Box(Modifier.weight(1f)) {
                    if (value.isEmpty()) Text(placeholder, style = T.s17, color = p.ink3, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    inner()
                }
                if (value.isNotEmpty()) Box(
                    Modifier.size(40.dp).tap { onChange("") }.semantics { contentDescription = clearLabel },
                    contentAlignment = Alignment.Center,
                ) { Ic(Lucide.X, 18.dp, p.ink3) }
            }
        },
    )
}

/**
 * The glass segmented control (design-system §6 分段控件), 38 tall: the
 * chosen item is a light slider (paper, or mid grey on the dark terminal),
 * never ink. [dot] puts an orange dot on that item; an item not [enabled]
 * greys and cannot be chosen.
 */
@Composable
fun Segmented(
    items: List<String>,
    selected: Int,
    onSelect: (Int) -> Unit,
    modifier: Modifier = Modifier,
    enabled: (Int) -> Boolean = { true },
    dot: Int = -1,
    dark: Boolean = false,
    // Equal width is for a whole-row switch (appearance, a mode picker); a control that shares its
    // row with a label (`GRowSeg`) sizes each segment to its own text instead, so the control's own
    // width is the sum of what its words need, not `N * the widest word`.
    equalWidth: Boolean = true,
) {
    val p = pal
    val bounds = remember { mutableStateMapOf<Int, IntRange>() }
    Box(modifier.heightIn(min = 38.dp).segmentTrack(p, dark).padding(3.dp)) {
        SegmentThumb(bounds, selected, if (dark) DarkPalette.knob else p.knob, Modifier.matchParentSize())
        Row(Modifier.selectableGroup(), verticalAlignment = Alignment.CenterVertically) {
            items.forEachIndexed { i, title ->
                val on = i == selected
                val ok = enabled(i)
                val text = when {
                    dark && on -> Color.White
                    dark -> CardColors.text.copy(alpha = if (ok) .7f else .35f)
                    on -> p.ink
                    ok -> p.ink2
                    else -> p.ink3
                }
                val shown by animateColorAsState(text, tween(Motion.FAST, easing = Motion.Decelerate), label = "segment-ink")
                Row(
                    (if (equalWidth) Modifier.weight(1f) else Modifier).heightIn(min = 32.dp).segmentBounds(bounds, i)
                        .clip(Radii.Pill)
                        .selectable(selected = on, enabled = ok, role = Role.Tab) { onSelect(i) }
                        .padding(horizontal = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.Center,
                ) {
                    Text(title, style = if (on) T.s13b else T.s13.copy(fontWeight = platformWeight(FontWeight.Medium)), color = shown, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    if (i == dot) {
                        Spacer(Modifier.width(5.dp))
                        Box(Modifier.size(7.dp).clip(CircleShape).background(p.orange))
                    }
                }
            }
        }
    }
}

/** How wide [items] make a [Segmented] whose segments are as wide as their words, at this font size. */
@Composable
internal fun segmentsWidth(items: List<String>): Dp {
    val measurer = rememberTextMeasurer()
    val density = LocalDensity.current
    return remember(items, density) {
        // 10 on each side of the words, and 3 around them all; 1 more each, as widths are rounded.
        with(density) { items.sumOf { measurer.measure(it, T.s13b).size.width }.toDp() } + 21.dp * items.size + 6.dp
    }
}

/**
 * The same choice when the words do not fit side by side (a large font, a narrow window): one under
 * another, so that none is cut or pushed out.
 */
@Composable
internal fun SegmentStack(items: List<String>, selected: Int, onSelect: (Int) -> Unit, modifier: Modifier = Modifier, enabled: Boolean = true) {
    val p = pal
    Column(modifier.fillMaxWidth().clip(Radii.R18).background(p.fill2).padding(3.dp).selectableGroup()) {
        items.forEachIndexed { i, title ->
            val on = i == selected
            Box(
                Modifier.fillMaxWidth().heightIn(min = 44.dp).clip(RoundedCornerShape(15.dp))
                    .background(if (on) p.knob else Color.Transparent)
                    .selectable(selected = on, enabled = enabled, role = Role.Tab) { onSelect(i) }
                    .padding(horizontal = 14.dp, vertical = 8.dp),
                contentAlignment = Alignment.CenterStart,
            ) { Text(title, style = if (on) T.s13b else T.s13.copy(fontWeight = platformWeight(FontWeight.Medium)), color = if (on) p.ink else p.ink2) }
        }
    }
}

/**
 * The track of a segmented control: glass on a page; on a sheet's grey, where glass would be white like
 * the slider, a darker fill the white slider stands out from, as on the 主题 control of 设置.
 */
@Composable
private fun Modifier.segmentTrack(p: Palette, dark: Boolean): Modifier =
    if (LocalOnSoft.current && !dark) clip(Radii.Pill).background(p.fill2)
    else glass(p, Radii.Pill, dark = dark)


/** Reports where an item of a segmented control lies, in the row of items, for the slider under the chosen one. */
internal fun Modifier.segmentBounds(bounds: MutableMap<Int, IntRange>, i: Int): Modifier = onPlaced {
    val x = it.positionInParent().x.roundToInt()
    bounds[i] = x until x + it.size.width
}

/**
 * The light slider under the chosen item of a segmented control (paper, or mid grey on the dark
 * terminal). It slides to the item chosen next, 200 ms (design-system §4 动效); with animations
 * reduced it is there at once. It is first drawn where the chosen item is, never sliding in.
 */
@Composable
internal fun SegmentThumb(
    bounds: Map<Int, IntRange>,
    selected: Int,
    color: Color,
    modifier: Modifier = Modifier,
    shape: Shape = Radii.Pill,
    elevation: Dp = 2.dp,
    borderColor: Color? = null,
    frozen: Boolean = false,
) {
    val p = pal
    val target = bounds[selected]
    val x = remember { Animatable(0f) }
    val w = remember { Animatable(0f) }
    var placed by remember { mutableStateOf(false) }
    LaunchedEffect(target, frozen) {
        if (target == null) return@LaunchedEffect
        val left = target.first.toFloat()
        val width = (target.last - target.first + 1).toFloat()
        if (!placed || frozen) {
            x.snapTo(left); w.snapTo(width); placed = true
        } else {
            launch { x.animateTo(left, Motion.enter(Motion.BASE)) }
            launch { w.animateTo(width, Motion.enter(Motion.BASE)) }
        }
    }
    Box(modifier) {
        if (placed && w.value > 0f) Box(
            Modifier.offset { IntOffset(x.value.roundToInt(), 0) }
                .width(with(LocalDensity.current) { w.value.toDp() }).fillMaxHeight()
                .shadow(elevation, shape, clip = false, ambientColor = p.glassShadow, spotColor = p.glassShadow)
                .clip(shape).background(color)
                .then(if (borderColor != null) Modifier.border(0.5.dp, borderColor, shape) else Modifier),
        )
    }
}

/**
 * The segmented control that chooses a machine (client-v58 新项目 · 选目录): each segment is an online
 * dot or a grey one and the name, whole on one line. Where the names do not fit the width the control
 * slides sideways, never wraps or cuts a name. A machine that is not online is greyed and cannot be
 * chosen.
 */
@Composable
fun MachineSegmented(
    names: List<String>,
    online: List<Boolean>,
    selected: Int,
    onSelect: (Int) -> Unit,
    modifier: Modifier = Modifier,
) {
    val p = pal
    val bounds = remember { mutableStateMapOf<Int, IntRange>() }
    androidx.compose.foundation.layout.BoxWithConstraints(modifier) {
        val share = (maxWidth - 6.dp) / names.size.coerceAtLeast(1)
        Box(Modifier.fillMaxWidth().heightIn(min = 38.dp).segmentTrack(p, false).padding(3.dp)) {
            Box(Modifier.horizontalScroll(androidx.compose.foundation.rememberScrollState())) {
                SegmentThumb(bounds, selected, p.knob, Modifier.matchParentSize())
                Row(Modifier.selectableGroup(), verticalAlignment = Alignment.CenterVertically) {
                    names.forEachIndexed { i, name ->
                        val on = i == selected
                        val ok = online[i]
                        val ink by animateColorAsState(if (on) p.ink else if (ok) p.ink2 else p.ink3, tween(Motion.FAST, easing = Motion.Decelerate), label = "segment-ink")
                        Row(
                            Modifier.defaultMinSize(minWidth = share).heightIn(min = 32.dp).segmentBounds(bounds, i)
                                .clip(Radii.Pill)
                                .selectable(selected = on, enabled = ok, role = Role.Tab) { onSelect(i) }
                                .padding(horizontal = 14.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.Center,
                        ) {
                            StatusMark(if (ok) MarkKind.ONLINE else MarkKind.OFF, size = 7.dp)
                            Spacer(Modifier.width(6.dp))
                            Text(name, style = if (on) T.s13b else T.s13.copy(fontWeight = platformWeight(FontWeight.Medium)), color = ink, maxLines = 1, softWrap = false)
                        }
                    }
                }
            }
        }
    }
}

/**
 * A strip (design-system §6 提示条): a glass capsule under the session's
 * segmented control, 13 ink2 with an icon at the left, one sentence, and at
 * most one text action at the right. [warn] is the orange safety strip;
 * [error] writes the sentence in red. The whole strip takes the tap.
 */
@Composable
fun Strip(
    icon: ImageVector,
    text: String,
    modifier: Modifier = Modifier,
    action: String? = null,
    onClick: (() -> Unit)? = null,
    error: Boolean = false,
    warn: Boolean = false,
    spin: Boolean = false,
) {
    val p = pal
    val color = if (error) p.red else if (warn) p.orangeInk else p.ink2
    Row(
        modifier.fillMaxWidth().heightIn(min = 38.dp)
            .then(if (warn) Modifier.clip(Radii.Pill).background(p.orangeSoft) else Modifier.glass(p, Radii.Pill, onGrey = LocalOnSoft.current))
            .then(if (onClick != null) Modifier.clickable(role = Role.Button, onClick = onClick) else Modifier)
            .padding(horizontal = 14.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (spin) Spinner(color, size = 14.dp) else Ic(icon, 15.dp, color)
        Text(text, style = T.s13, color = color, maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
        if (action != null) Text(action, style = T.s13, color = p.blue, maxLines = 1)
    }
}

/**
 * A text box (design-system §2 fill): fill, radius 14, 17 text, the blue
 * caret; [placeholder] in ink3. One line with [singleLine], else up to
 * [maxLines].
 */
@Composable
fun InputField(
    value: String,
    onValue: (String) -> Unit,
    placeholder: String,
    modifier: Modifier = Modifier,
    singleLine: Boolean = false,
    maxLines: Int = 4,
) {
    val p = pal
    BasicTextField(
        value,
        onValue,
        modifier.fillMaxWidth().padding(bottom = 8.dp),
        textStyle = T.s17.copy(color = p.ink),
        cursorBrush = SolidColor(p.blue),
        maxLines = if (singleLine) 1 else maxLines,
        singleLine = singleLine,
        decorationBox = { inner ->
            FieldBox {
                if (value.isEmpty()) Text(placeholder, style = T.s17, color = p.ink3)
                inner()
            }
        },
    )
}
