package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntRect
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Popup
import androidx.compose.ui.window.PopupPositionProvider
import androidx.compose.ui.window.PopupProperties

/** What a menu's own window leaves under it for its shadow, which falls down and needs no room at the other sides. */
internal val PopMenuShadow = 20.dp

/** What a menu in a window of its own stands in, [around] it and the room for its shadow. A touch there is one outside it. */
@Composable
internal fun PopMenuRoom(onDismiss: () -> Unit, around: Modifier = Modifier, content: @Composable () -> Unit) {
    val dismiss by rememberUpdatedState(onDismiss)
    Box(
        Modifier.pointerInput(Unit) { detectTapGestures { dismiss() } }.then(around).padding(bottom = PopMenuShadow)
            .pointerInput(Unit) { detectTapGestures {} },
    ) { content() }
}

/** The icons of a menu's items. */
internal val PopIcon = 18.dp

/**
 * A small menu over the page: the ＋, what a held tile or file offers, a value picked in its row. `pop`, 26 round on a
 * phone and 14 in a wide window; its items are 6 in from its edge, and scroll where they do not all fit.
 */
@Composable
internal fun PopMenu(modifier: Modifier = Modifier, content: @Composable ColumnScope.() -> Unit) {
    val p = pal
    val shape = if (wideWindow()) Radii.R14 else Radii.R26
    Column(
        modifier.floating(p, shape).clip(shape).background(p.pop).rim(p.dark, shape)
            .pointerInput(Unit) { detectTapGestures {} }
            .verticalScroll(rememberScrollState()).padding(6.dp),
        content = content,
    )
}

/**
 * One line of a [PopMenu]. [lead], before the words, is the picture of what it names; [icon], after them, is what it
 * does. One of several to choose from says so with [checked]. [note] is why it cannot be done now.
 */
@Composable
internal fun PopMenuItem(
    title: String,
    icon: ImageVector? = null,
    lead: (@Composable () -> Unit)? = null,
    checked: Boolean? = null,
    danger: Boolean = false,
    enabled: Boolean = true,
    busy: Boolean = false,
    note: String = "",
    noteError: Boolean = false,
    end: (@Composable () -> Unit)? = null,
    onClick: () -> Unit,
) {
    val p = pal
    val wide = wideWindow()
    Column(
        Modifier.fillMaxWidth().clip(if (wide) Radii.R8 else Radii.R20)
            .then(if (checked != null) Modifier.semantics { selected = checked } else Modifier)
            .rowClickable(enabled = enabled && !busy, minHeight = 46.dp, role = if (checked != null) Role.RadioButton else Role.Button, onClick = onClick)
            .padding(horizontal = if (wide) 10.dp else 14.dp, vertical = 6.dp),
        verticalArrangement = Arrangement.Center,
    ) {
        Row(
            Modifier.fillMaxWidth().disabledAlpha(enabled || busy),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            lead?.invoke()
            Text(title, Modifier.weight(1f), style = if (wide) T.s15 else T.s16, color = if (danger) p.red else p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (busy) Spinner(p.ink2, size = PopIcon)
            else if (icon != null) Ic(icon, PopIcon, if (danger) p.red else p.ink2)
            else if (checked == true) Ic(Lucide.Check, PopIcon, p.link)
            end?.invoke()
        }
        if (note.isNotEmpty()) Text(note, Modifier.padding(top = 2.dp), style = T.s12, color = if (noteError) p.red else p.ink2)
    }
}

/** The hairline between two groups of a [PopMenu]. */
@Composable
internal fun PopMenuDivider() {
    Box(Modifier.fillMaxWidth().padding(horizontal = if (wideWindow()) 6.dp else 10.dp, vertical = 4.dp).height(.5.dp).background(pal.hair))
}

/** A row whose value is one of a few, picked where it stands: 「结束 …… 不结束 ⌄」. */
@Composable
internal fun MenuRow(text: String, options: List<String>, selected: Int, enabled: Boolean = true, onPick: (Int) -> Unit) {
    var open by remember { mutableStateOf(false) }
    Box {
        GRow(text, options.getOrElse(selected) { "" }, onClick = { open = true }, menu = enabled, enabled = enabled, singleLineValue = true)
        if (open) PickMenu(options, selected, onDismiss = { open = false }, onPick)
    }
}

/** The same value at the end of a row that has something else in it too. [label] is what it sets. */
@Composable
internal fun MenuValue(label: String, options: List<String>, selected: Int, enabled: Boolean = true, onPick: (Int) -> Unit) {
    var open by remember { mutableStateOf(false) }
    val value = options.getOrElse(selected) { "" }
    Box {
        Row(
            Modifier.heightIn(min = 48.dp).tap(enabled) { open = true }.semantics { contentDescription = label; stateDescription = value },
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            Text(value, style = if (wideWindow()) T.s15 else T.s16, color = pal.ink2, maxLines = 1)
            if (enabled) Arrow(pal.ink3, T.s15, down = true)
        }
        if (open) PickMenu(options, selected, onDismiss = { open = false }, onPick)
    }
}

@Composable
private fun PickMenu(options: List<String>, selected: Int, onDismiss: () -> Unit, onPick: (Int) -> Unit) {
    val density = LocalDensity.current
    val place = remember(density) { with(density) { UnderItsEnd(4.dp.roundToPx(), PopMenuShadow.roundToPx()) } }
    Popup(place, onDismissRequest = onDismiss, properties = PopupProperties(focusable = true)) {
        PopMenuRoom(onDismiss) {
            PopMenu(Modifier.widthIn(min = 160.dp, max = 280.dp).width(IntrinsicSize.Max)) {
                options.forEachIndexed { i, name ->
                    PopMenuItem(name, checked = i == selected) {
                        onDismiss()
                        onPick(i)
                    }
                }
            }
        }
    }
}

/** Under what it is opened from, its end at that end; over it where there is no room below. [shadow] is what the window leaves under the menu. */
private class UnderItsEnd(private val gap: Int, private val shadow: Int) : PopupPositionProvider {
    override fun calculatePosition(anchorBounds: IntRect, windowSize: IntSize, layoutDirection: LayoutDirection, popupContentSize: IntSize): IntOffset {
        val below = anchorBounds.bottom + gap
        val above = anchorBounds.top - gap + shadow - popupContentSize.height
        val fits = below + popupContentSize.height <= windowSize.height
        return IntOffset((anchorBounds.right - popupContentSize.width).coerceAtLeast(0), if (fits || above < 0) below else above)
    }
}
