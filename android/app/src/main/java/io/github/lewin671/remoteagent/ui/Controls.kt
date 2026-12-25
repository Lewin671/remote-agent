package io.github.lewin671.remoteagent.ui

import androidx.activity.compose.BackHandler
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.layout.onPlaced
import androidx.compose.ui.layout.positionInParent
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessages
import kotlin.math.roundToInt
import kotlinx.coroutines.launch

enum class ButtonKind {
    /** Primary button (`pri` / `priInk`): one per screen. */
    INK,
    /** Secondary button (`soft` / `ink`): 取消, 再试一次, 拒绝. */
    SECONDARY,
    /** Destructive button in confirmation dialogs (`redFill` / white). */
    DANGER,
}

/**
 * Pill button: `17 / 600`, `50dp` tall (or `15` and `38dp` when [small]),
 * `0.96f` press scale, greyed to 40% when disabled.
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
    shape: Shape = Radii.Pill,
    busy: Boolean = false,
) {
    val p = pal
    val (back, fore) = when (kind) {
        ButtonKind.INK -> p.pri to p.priInk
        ButtonKind.SECONDARY -> p.soft to p.ink
        ButtonKind.DANGER -> p.redFill to Color.White
    }
    val minH = if (small) 38.dp else 50.dp
    Row(
        modifier
            .heightIn(min = minH)
            .disabledAlpha(enabled)
            .scaleClickable(enabled = enabled, shape = shape, minTouchSize = minH, onClick = onClick)
            .clip(shape)
            .background(back)
            .padding(horizontal = if (small) 18.dp else 22.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally),
    ) {
        if (busy) Spinner(fore, size = 15.dp)
        if (icon != null) Ic(icon, if (small) 18.dp else 20.dp, fore)
        Text(text, style = if (small) T.s15b else T.s17b, color = fore, textAlign = TextAlign.Center, maxLines = 2)
    }
}

/**
 * Bottom-right floating action capsule: `60dp` tall, glass by default and
 * primary (`pri` / `priInk`) when [primary] is true (e.g. zero open sessions on Home).
 * Words that do not fit beside the tabs take its margins first, then a smaller size; they are never cut.
 */
@Composable
fun InkFab(
    text: String,
    icon: ImageVector,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    primary: Boolean = false,
) {
    val p = pal
    val reduce = LocalReduceTransparency.current
    val fore = if (primary) p.priInk else p.ink
    val measurer = rememberTextMeasurer()
    val density = LocalDensity.current
    val words = remember(text, density) { with(density) { measurer.measure(text, T.s17b).size.width.toDp() } }
    BoxWithConstraints(modifier) {
        val room = maxWidth - 31.dp - words
        val margins = room.coerceIn(28.dp, 45.dp)
        val style = if (room >= 28.dp) T.s17b else T.s17b.copy(fontSize = T.s17b.fontSize * ((words + room - 29.dp) / words))
        Row(
            Modifier
                .heightIn(min = 60.dp)
                .disabledAlpha(enabled, .4f)
                .scaleClickable(enabled = enabled, shape = Radii.Pill, minTouchSize = 60.dp, onClick = onClick)
                .then(
                    if (primary) {
                        Modifier.liftShadow(p, Radii.Pill, enabled).clip(Radii.Pill).background(p.pri)
                    } else {
                        Modifier.glass(p, Radii.Pill, solid = reduce)
                    },
                )
                .padding(start = margins * (4 / 9f), end = margins * (5 / 9f)),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(9.dp),
        ) {
            Ic(icon, 22.dp, fore)
            Text(text, style = style, color = fore, maxLines = 1, softWrap = false)
        }
    }
}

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
    val c = color ?: if (danger) pal.red else pal.link
    Row(
        modifier
            .heightIn(min = 48.dp)
            .widthIn(min = 48.dp)
            .disabledAlpha(enabled)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(text, style = style, color = c, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
        if (chevron != null) {
            Spacer(Modifier.width(2.dp))
            Ic(chevron, iconSize(style), c)
        }
    }
}

enum class NoticeTone { PLAIN, ERROR, WARN }

/**
 * Page notice banner: `card` ground (`code` on the sidebar and popovers), radius 22, leading icon, `ink` text (or `red`
 * on error), at most one text action. Items needing user attention (`WARN`) ONLY change the leading
 * icon to an orange `wait` circle — the card background never turns orange.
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
    val textColor = if (tone == NoticeTone.ERROR) p.red else p.ink
    Row(
        modifier
            .fillMaxWidth()
            .clip(Radii.R22)
            .background(p.groupSurface())
            .then(if (LocalOnSheet.current || LocalOnWhite.current) Modifier else Modifier.rim(p.dark, Radii.R22))
            .heightIn(min = 52.dp)
            .padding(start = 16.dp, end = if (action != null) 8.dp else 16.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (tone == NoticeTone.WARN) {
            Box(
                Modifier
                    .size(28.dp)
                    .clip(CircleShape)
                    .background(Brush.verticalGradient(listOf(p.waitA, p.waitB))),
                contentAlignment = Alignment.Center,
            ) {
                Ic(icon ?: Lucide.Exclamation, if (icon == null) 24.dp else 15.dp, Color.White)
            }
        } else if (icon != null) {
            Ic(icon, 18.dp, if (tone == NoticeTone.ERROR) p.red else p.ink2)
        }
        Text(text, style = T.s14, color = textColor, modifier = Modifier.weight(1f).padding(vertical = 12.dp))
        if (action != null) {
            Box(
                Modifier
                    .heightIn(min = 48.dp)
                    .widthIn(min = 48.dp)
                    .clickable(enabled = actionEnabled, role = Role.Button) { onAction?.invoke() }
                    .padding(horizontal = 10.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text(action, style = T.s14b, color = if (actionEnabled) p.link else p.ink3, maxLines = 1)
            }
        }
    }
}

/** A [Notice] between a page's groups, at the cards' margin. */
@Composable
internal fun PageNotice(text: String, tone: NoticeTone = NoticeTone.PLAIN, action: String? = null, onAction: (() -> Unit)? = null) =
    Notice(text, Modifier.padding(horizontal = 16.dp).padding(bottom = 12.dp), tone, action, onAction)

/**
 * Group header on a list page: ended date groups are `14 / 600` in `ink2` at the
 * `24dp` prose left edge (`18dp` inside the `292dp` wide sidebar).
 */
@Composable
fun GroupTitle(text: String, modifier: Modifier = Modifier, date: Boolean = false) {
    val p = pal
    val side = if (LocalSidebar.current) 18.dp else 24.dp
    Row(
        modifier
            .fillMaxWidth()
            .padding(start = side, end = side, top = if (LocalSidebar.current) 15.dp else 22.dp, bottom = 5.dp)
            .semantics(mergeDescendants = true) {},
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(
            text,
            style = if (LocalSidebar.current) T.s12b else if (date) T.s14b else T.s15b,
            color = p.ink2,
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
fun ProjectAvatar(name: String, size: Int = 28, all: Boolean = false) {
    val p = pal
    val shape = RoundedCornerShape((size * 8 / 28).coerceAtLeast(6).dp)
    Box(Modifier.clearAndSetSemantics {}.size(size.dp).clip(shape).background(p.sel), contentAlignment = Alignment.Center) {
        Text(
            if (all) uiText(UiMessages.commonAllProjectsAvatar()) else name.take(1).uppercase(),
            style = ts(with(LocalDensity.current) { (size / 2).dp.toSp() }, FontWeight.Bold, 1.2f),
            color = p.ink,
        )
    }
}

/**
 * Title filter capsule: `soft` ground, `40dp` visual height (`>= 48dp` clear touch target).
 */
@Composable
fun FilterField(
    value: String,
    onChange: (String) -> Unit,
    modifier: Modifier = Modifier,
    placeholder: String = uiText(UiMessages.homeFilterTitle()),
    alwaysShowClear: Boolean = false,
    autoFocus: Boolean = false,
    onClose: (() -> Unit)? = null,
) {
    val clearLabel = if (value.isEmpty() && onClose != null) uiText(UiMessages.commonClose()) else uiText(UiMessages.homeClearFilter())
    val p = pal
    val focusRequester = remember { FocusRequester() }
    var hadFocus by remember { mutableStateOf(false) }
    LaunchedEffect(autoFocus) {
        if (autoFocus) runCatching { focusRequester.requestFocus() }
    }
    if (onClose != null) {
        BackHandler {
            if (value.isNotEmpty()) onChange("")
            onClose()
        }
    }
    BasicTextField(
        value,
        onChange,
        modifier
            .fillMaxWidth()
            .focusRequester(focusRequester)
            .onFocusChanged { st ->
                if (st.isFocused) {
                    hadFocus = true
                } else if (hadFocus && value.isEmpty()) {
                    onClose?.invoke()
                }
            }
            .onPreviewKeyEvent { ev ->
                if (ev.type == KeyEventType.KeyDown && ev.key == Key.Escape && (value.isNotEmpty() || onClose != null)) {
                    if (value.isNotEmpty()) onChange("")
                    onClose?.invoke()
                    true
                } else {
                    false
                }
            }
            .testTag("title-filter"),
        singleLine = true,
        textStyle = T.s16.copy(color = p.ink),
        cursorBrush = SolidColor(p.link),
        decorationBox = { inner ->
            Box(
                Modifier
                    .fillMaxWidth()
                    .heightIn(min = 48.dp),
                contentAlignment = Alignment.Center,
            ) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .heightIn(min = 40.dp)
                        .clip(Radii.Pill)
                        .background(p.soft)
                        .padding(start = 14.dp, end = if (alwaysShowClear || value.isNotEmpty()) 44.dp else 14.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Ic(Lucide.Search, 18.dp, p.ink2)
                    Box(Modifier.weight(1f)) {
                        if (value.isEmpty()) Text(placeholder, style = T.s16, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        inner()
                    }
                }
                if (alwaysShowClear || value.isNotEmpty()) {
                    Box(
                        Modifier
                            .align(Alignment.CenterEnd)
                            .size(48.dp)
                            .scaleClickable(shape = CircleShape, minTouchSize = 48.dp) {
                                if (value.isNotEmpty()) onChange("")
                                onClose?.invoke()
                            }
                            .semantics { contentDescription = clearLabel },
                        contentAlignment = Alignment.Center,
                    ) {
                        Ic(Lucide.X, 18.dp, p.ink3)
                    }
                }
            }
        },
    )
}

/**
 * Segmented control: `36dp` tall on `soft` track, `3dp` padding, chosen thumb
 * on `segOn` (translucent with 0.5dp inner rim in dark mode, crisp white with light shadow in light mode).
 * [dense]: smaller words with nothing kept beside them, for the levels of a setting ([LevelSegments]).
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
    equalWidth: Boolean = true,
    compact: Boolean = false,
    dense: Boolean = false,
) {
    val tp = if (dark) pal.darkTokens else pal
    val bounds = remember { mutableStateMapOf<Int, IntRange>() }
    val trackH = if (compact) 34.dp else 36.dp
    val itemH = if (compact) 28.dp else 30.dp
    val textStyle = if (compact || dense) T.s13b else T.s14b
    Box(
        modifier
            .heightIn(min = trackH)
            .clip(Radii.Pill)
            .background(tp.soft)
            .padding(3.dp),
    ) {
        SegmentThumb(
            bounds = bounds,
            selected = selected,
            color = tp.segOn,
            modifier = Modifier.matchParentSize(),
            elevation = if (tp.dark) 0.dp else 2.dp,
            borderColor = if (tp.dark) tp.hair else null,
        )
        Row(Modifier.selectableGroup(), verticalAlignment = Alignment.CenterVertically) {
            items.forEachIndexed { i, title ->
                val on = i == selected
                val ok = enabled(i)
                val text = when {
                    !ok -> tp.ink3
                    on -> tp.ink
                    else -> tp.ink2
                }
                val shown by animateColorAsState(text, tween(Motion.FAST, easing = Motion.Decelerate), label = "segment-ink")
                val interaction = remember(i) { MutableInteractionSource() }
                Row(
                    (if (equalWidth) Modifier.weight(1f) else Modifier)
                        .heightIn(min = itemH)
                        .segmentBounds(bounds, i)
                        .clip(Radii.Pill)
                        .selectable(
                            selected = on,
                            interactionSource = interaction,
                            indication = null,
                            enabled = ok,
                            role = Role.Tab,
                        ) { onSelect(i) }
                        // Segments of equal width hold their words in the middle: the room at the sides is only so that two words never touch.
                        .padding(horizontal = if (dense) 0.dp else if (equalWidth) 4.dp else if (compact) 12.dp else 13.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.Center,
                ) {
                    Text(title, style = textStyle, color = shown, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    if (i == dot) {
                        Spacer(Modifier.width(5.dp))
                        Box(Modifier.size(7.dp).clip(CircleShape).background(tp.waitB))
                    }
                }
            }
        }
    }
}

@Composable
internal fun segmentsWidth(items: List<String>, equal: Boolean = false, dense: Boolean = false): Dp {
    val measurer = rememberTextMeasurer()
    val density = LocalDensity.current
    return remember(items, density, equal, dense) {
        val widths = items.map { measurer.measure(it, if (dense) T.s13b else T.s14b).size.width }
        with(density) { (if (equal) widths.max() * widths.size else widths.sum()).toDp() } + (if (dense) 1.dp else 27.dp) * items.size + 6.dp
    }
}

/**
 * The levels of one setting over the whole width (推理强度, 上下文窗口), in a sheet and in the model panel alike: as many as
 * six share the row. [selected] is -1 while none of them holds.
 */
@Composable
fun LevelSegments(items: List<String>, selected: Int, enabled: Boolean = true, onPick: (Int) -> Unit) {
    val width = segmentsWidth(items, equal = true, dense = true)
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        if (width <= maxWidth) Segmented(items, selected, onPick, Modifier.fillMaxWidth(), enabled = { enabled }, dense = true, compact = wideWindow())
        else SegmentStack(items, selected, onPick, enabled = enabled)
    }
}

@Composable
internal fun SegmentStack(items: List<String>, selected: Int, onSelect: (Int) -> Unit, modifier: Modifier = Modifier, enabled: Boolean = true) {
    val p = pal
    Column(modifier.fillMaxWidth().clip(Radii.R18).background(p.soft).padding(3.dp).selectableGroup()) {
        items.forEachIndexed { i, title ->
            val on = i == selected
            Box(
                Modifier
                    .fillMaxWidth()
                    .heightIn(min = 48.dp)
                    .clip(RoundedCornerShape(15.dp))
                    .background(if (on) p.segOn else Color.Transparent)
                    .selectable(selected = on, enabled = enabled, role = Role.Tab) { onSelect(i) }
                    .padding(horizontal = 14.dp, vertical = 8.dp),
                contentAlignment = Alignment.CenterStart,
            ) {
                Text(title, style = T.s14b, color = if (!enabled) p.ink3 else if (on) p.ink else p.ink2)
            }
        }
    }
}

internal fun Modifier.segmentBounds(bounds: MutableMap<Int, IntRange>, i: Int): Modifier = onPlaced {
    val x = it.positionInParent().x.roundToInt()
    bounds[i] = x until x + it.size.width
}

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
        if (placed && w.value > 0f) {
            Box(
                Modifier
                    .offset { IntOffset(x.value.roundToInt(), 0) }
                    .width(with(LocalDensity.current) { w.value.toDp() })
                    .fillMaxHeight()
                    .then(
                        if (elevation > 0.dp) {
                            Modifier.outerShadow(
                                color = p.dropShadow.copy(alpha = 0.28f),
                                blurRadius = 4.dp,
                                offsetY = 3.dp,
                                inset = 3.dp,
                                shape = shape,
                            )
                        } else {
                            Modifier
                        },
                    )
                    .clip(shape)
                    .background(color)
                    .then(if (borderColor != null) Modifier.border(0.5.dp, borderColor, shape) else Modifier),
            )
        }
    }
}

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
    BoxWithConstraints(modifier) {
        val share = (maxWidth - 6.dp) / names.size.coerceAtLeast(1)
        Box(Modifier.fillMaxWidth().heightIn(min = 38.dp).clip(Radii.Pill).background(p.soft).padding(3.dp)) {
            Box(Modifier.horizontalScroll(rememberScrollState())) {
                SegmentThumb(
                    bounds = bounds,
                    selected = selected,
                    color = p.segOn,
                    modifier = Modifier.matchParentSize(),
                    elevation = if (p.dark) 0.dp else 2.dp,
                    borderColor = if (p.dark) p.hair else null,
                )
                Row(Modifier.selectableGroup(), verticalAlignment = Alignment.CenterVertically) {
                    names.forEachIndexed { i, name ->
                        val on = i == selected
                        val ok = online[i]
                        val ink by animateColorAsState(if (on) p.ink else if (ok) p.ink2 else p.ink3, tween(Motion.FAST, easing = Motion.Decelerate), label = "segment-ink")
                        Row(
                            Modifier
                                .defaultMinSize(minWidth = share)
                                .heightIn(min = 32.dp)
                                .segmentBounds(bounds, i)
                                .clip(Radii.Pill)
                                .selectable(selected = on, enabled = ok, role = Role.Tab) { onSelect(i) }
                                .padding(horizontal = 14.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.Center,
                        ) {
                            StatusMark(if (ok) MarkKind.ONLINE else MarkKind.OFF, size = 7.dp)
                            Spacer(Modifier.width(6.dp))
                            Text(name, style = T.s14b, color = ink, maxLines = 1, softWrap = false)
                        }
                    }
                }
            }
        }
    }
}

/**
 * Session strip: a `soft` capsule under the segmented control. Items requiring
 * attention ([warn]) put an orange `wait` circle on the leading icon without tinting the capsule.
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
    val textColor = if (error) p.red else p.ink
    val iconColor = if (error) p.red else p.ink2
    Row(
        modifier
            .fillMaxWidth()
            .then(if (onClick != null) Modifier.scaleClickable(shape = Radii.Pill, minTouchSize = 48.dp, onClick = onClick) else Modifier.heightIn(min = 40.dp))
            .clip(Radii.Pill)
            .background(p.soft)
            .padding(horizontal = 14.dp, vertical = 7.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        when {
            warn -> Box(
                Modifier
                    .size(22.dp)
                    .clip(CircleShape)
                    .background(Brush.verticalGradient(listOf(p.waitA, p.waitB))),
                contentAlignment = Alignment.Center,
            ) {
                if (spin) Spinner(Color.White, size = 12.dp) else Ic(icon, if (icon === Lucide.Exclamation) 19.dp else 13.dp, Color.White)
            }
            spin -> Spinner(iconColor, size = 14.dp)
            else -> Ic(icon, 15.dp, iconColor)
        }
        Text(text, style = T.s13, color = textColor, maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
        if (action != null) Text(action, style = T.s13b, color = p.link, maxLines = 1)
    }
}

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
        cursorBrush = SolidColor(p.link),
        maxLines = if (singleLine) 1 else maxLines,
        singleLine = singleLine,
        decorationBox = { inner ->
            FieldBox {
                if (value.isEmpty()) Text(placeholder, style = T.s17, color = p.ink2)
                inner()
            }
        },
    )
}

/**
 * Shared 22dp circular checkbox: unchecked `1.5dp` `ink3` ring, checked `pri` fill with `priInk`
 * check mark. Paired with a full-row `Role.Checkbox` toggleable container.
 */
@Composable
fun CircleCheck(
    checked: Boolean,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
) {
    val p = pal
    Box(
        modifier
            .size(22.dp)
            .disabledAlpha(enabled)
            .then(
                if (checked) {
                    Modifier.clip(CircleShape).background(p.pri)
                } else {
                    Modifier.border(1.5.dp, p.ink3, CircleShape)
                },
            ),
        contentAlignment = Alignment.Center,
    ) {
        if (checked) {
            Ic(Lucide.Check, 14.dp, p.priInk)
        }
    }
}
