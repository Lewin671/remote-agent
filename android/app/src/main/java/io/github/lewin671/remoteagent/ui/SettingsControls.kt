package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.MessageResolver
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.ClientIconKind

/**
 * A 50 dp aligned row with optional 20 dp leading icon slot, primary/secondary content, and trailing slot.
 * With a [value] the content is a short name that is always whole: the value takes what is left of the
 * line and gives way, or at a large font goes on a line of its own under the name.
 */
@Composable
internal fun AlignedNavRow(
    onClick: () -> Unit,
    startPadding: Dp = 16.dp,
    role: Role? = null,
    leading: (@Composable () -> Unit)? = null,
    value: (@Composable RowScope.() -> Unit)? = null,
    trailing: (@Composable RowScope.() -> Unit)? = null,
    content: @Composable ColumnScope.() -> Unit,
) {
    val rowHeight = if (wideWindow()) 46.dp else 54.dp
    Row(
        Modifier.fillMaxWidth()
            .heightIn(min = rowHeight)
            .rowClickable(role = role, minHeight = rowHeight, onClick = onClick)
            .padding(start = startPadding, end = 16.dp, top = 10.dp, bottom = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (leading != null) Box(Modifier.size(20.dp), contentAlignment = Alignment.Center) { leading() }
        val under = value != null && LocalDensity.current.fontScale >= 1.3f
        Column(if (value == null || under) Modifier.weight(1f) else Modifier) {
            content()
            if (value != null && under) Row(Modifier.padding(top = 2.dp), horizontalArrangement = Arrangement.spacedBy(4.dp), content = value)
        }
        if (value != null && !under) Row(
            Modifier.weight(1f),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp, Alignment.End),
            content = value,
        )
        if (trailing != null) Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp),
            content = trailing,
        )
    }
}

/** A switch as the mockup draws it: 42 × 25, green when on. */
@Composable
fun Sw(on: Boolean) {
    val p = pal
    Box(
        Modifier.size(width = 42.dp, height = 25.dp)
            .clip(RoundedCornerShape(13.dp))
            .background(if (on) p.green else p.soft)
            .padding(2.dp),
        contentAlignment = if (on) Alignment.CenterEnd else Alignment.CenterStart,
    ) {
        Box(Modifier.size(21.dp).clip(CircleShape).background(Color.White))
    }
}

/** A row with a switch; [sub] explains it under the title. One that cannot be turned dims the switch and leaves the words; [busy] while the change is still on its way. */
@Composable
fun ToggleRow(title: String, sub: String, value: Boolean, enabled: Boolean = true, busy: Boolean = false, onChange: (Boolean) -> Unit) {
    val p = pal
    Row(
        Modifier.fillMaxWidth()
            .heightIn(min = if (wideWindow()) 46.dp else 54.dp)
            .toggleable(value = value, enabled = enabled && !busy, role = Role.Switch, onValueChange = onChange)
            .padding(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Column(Modifier.weight(1f)) {
            Text(title, style = rowTitleStyle, color = p.ink)
            if (sub.isNotEmpty()) Text(sub, style = T.s13, color = p.ink2)
        }
        if (busy) Spinner(p.ink2, size = 15.dp)
        Box(Modifier.disabledAlpha(enabled || busy)) { Sw(value) }
    }
}

internal fun clientIconForKind(kind: ClientIconKind): ImageVector = when (kind) {
    ClientIconKind.CLIENT_ICON_KIND_TABLET -> Lucide.Tablet
    ClientIconKind.CLIENT_ICON_KIND_BROWSER -> Lucide.Globe
    ClientIconKind.CLIENT_ICON_KIND_DESKTOP -> Lucide.Laptop
    else -> Lucide.Smartphone
}

@Composable
internal fun DisambiguatorTag(code: String, a11y: String = "", modifier: Modifier = Modifier) {
    if (code.isEmpty()) return
    val p = pal
    Box(
        modifier
            .semantics { if (a11y.isNotEmpty()) contentDescription = a11y }
            .clip(Radii.R6)
            .background(p.soft)
            .padding(horizontal = 6.dp, vertical = 2.dp),
    ) {
        Text(code, style = T.mono12, color = p.ink2, maxLines = 1)
    }
}

/**
 * One setting's few values at the right of its row (外观): the same segmented control as everywhere,
 * on the row's card, so the chosen one is the light slider. [fill] gives it a line of its own, each value
 * an equal share. Values that do not fit are listed instead.
 */
@Composable
fun SegPick(items: List<String>, selected: Int, enabled: Boolean = true, fill: Boolean = false, onSelect: (Int) -> Unit) {
    val wide = wideWindow()
    val width = segmentsWidth(items, equal = fill)
    BoxWithConstraints {
        if (width <= maxWidth) Segmented(items, selected, onSelect, if (fill) Modifier.fillMaxWidth() else Modifier, enabled = { enabled }, equalWidth = fill, compact = wide)
        else SegmentStack(items, selected, onSelect, enabled = enabled)
    }
}

/** A choice from a few options in an adaptive sheet/dialog: a mode, a timeout, a limit. */
@Composable
internal fun ChoiceSheet(
    title: String,
    options: List<Pair<String, String?>>,
    selected: Int,
    enabled: (Int) -> Boolean = { true },
    danger: (Int) -> Boolean = { false },
    footer: String? = null,
    onPick: (Int) -> Unit,
    onClose: () -> Unit,
) {
    Sheet(onClose) {
        SheetHead(title, if (wideWindow()) uiText(UiMessages.commonCancel()) else null, onClose)
        ChoiceList(options, selected, enabled, danger, onPick)
        if (!footer.isNullOrEmpty()) {
            Hint(footer)
        }
    }
}

/** The options of a [ChoiceSheet], for a sheet that opens them as its second step. */
@Composable
internal fun ChoiceList(
    options: List<Pair<String, String?>>,
    selected: Int,
    enabled: (Int) -> Boolean = { true },
    danger: (Int) -> Boolean = { false },
    onPick: (Int) -> Unit,
) = SheetList {
    options.forEachIndexed { i, (label, desc) ->
        val ok = enabled(i)
        ListItem(
            label,
            desc.orEmpty(),
            checked = i == selected,
            enabled = ok,
            danger = danger(i),
            last = i == options.lastIndex,
            onClick = if (ok) ({ onPick(i) }) else null,
        )
    }
}
