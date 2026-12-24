package io.github.lewin671.remoteagent.ui

import androidx.compose.animation.animateContentSize
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Stable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.SessionToolCallItem
import io.github.lewin671.remoteagent.core.proto.SessionToolStatus

/** Saveable with its chat row, including independent calls inside a group. */
@Composable
fun ExpandableTool(
    rowKey: String,
    text: String,
    modifier: Modifier = Modifier,
    note: String = "",
    expanded: Boolean? = null,
    onToggle: (() -> Unit)? = null,
    preview: @Composable () -> Unit,
) {
    val copy = uiText()
    var saved by rememberSaveable(rowKey) { mutableStateOf(false) }
    val open = expanded ?: saved
    val p = pal
    val maxHeight = with(LocalDensity.current) { (T.mono13.lineHeight.toPx() * 12).toDp() }
    Column(
        modifier.animateContentSize(Motion.enter(Motion.BASE))
            .semantics { stateDescription = if (open) copy(UiMessages.projectsIosExpanded()) else copy(UiMessages.toolsAndroidCollapsed()) }
            .clickable(role = Role.Button) { if (onToggle != null) onToggle() else saved = !saved },
    ) {
        preview()
        if (open) Box(Modifier.fillMaxWidth().clip(Radii.R14).background(p.code)) {
            SelectionContainer {
                Text(
                    text,
                    style = T.mono13,
                    color = p.ink,
                    modifier = Modifier.fillMaxWidth().padding(vertical = 12.dp).heightIn(max = maxHeight)
                        .verticalScroll(rememberScrollState()).padding(start = 14.dp, end = 44.dp),
                )
            }
            Box(Modifier.align(Alignment.TopEnd)) { CopyButton(text) }
        }
        if (open && note.isNotEmpty()) Text(note, style = chatNoteText(), color = p.ink2, modifier = Modifier.padding(start = 14.dp, top = 8.dp, end = 14.dp, bottom = 6.dp))
    }
}

/** What the chat's timeline rows need from screen/app context. */
@Stable
class ChatContext(
    val sid: String,
    val onImage: (seq: Long, index: Int) -> Unit = { _, _ -> },
    val onSession: (String) -> Unit = {},
    val onToggleGroup: ((String) -> Unit)? = null,
)

val LocalChat = compositionLocalOf<ChatContext?> { null }

/** Renders one [SessionToolCallItem] from Core directly. */
@Composable
internal fun ToolCallRow(
    tool: SessionToolCallItem,
    rowKey: String,
    seq: Long,
    expanded: Boolean? = null,
    onToggle: (() -> Unit)? = null,
    inGroup: Boolean = false,
) {
    val ctx = LocalChat.current
    val line = uiText(tool.line)
    val meta = uiText(tool.meta)
    // Under the line that stands for all of them, which has the mark.
    Column(if (inGroup) Modifier.padding(start = ChatMarkRoom) else Modifier.padding(horizontal = ChatSide)) {
        ExpandableTool(rowKey, tool.commandText.ifEmpty { line }, note = uiText(tool.note), expanded = expanded, onToggle = onToggle) {
            if (tool.status == SessionToolStatus.SESSION_TOOL_STATUS_RUNNING) NowRow(line, meta, spin = !tool.runningFrozen)
            else ToolLine(toolMark(tool.status).takeUnless { inGroup }, line, meta = meta)
        }
        if (tool.imageViewsCount > 0) ImageRow(
            tool.imageViewsList,
            { i -> ctx?.onImage?.invoke(seq, i) },
            Modifier.padding(start = if (inGroup) 0.dp else ChatMarkRoom, bottom = 6.dp),
        )
    }
}

internal fun toolMark(status: SessionToolStatus): ImageVector = when (status) {
    SessionToolStatus.SESSION_TOOL_STATUS_OK -> Lucide.Check
    SessionToolStatus.SESSION_TOOL_STATUS_ERROR, SessionToolStatus.SESSION_TOOL_STATUS_DENIED -> Lucide.X
    else -> Lucide.CircleDashed
}

@Composable
private fun NowRow(title: String, meta: String, spin: Boolean) {
    val p = pal
    Row(
        Modifier
            .fillMaxWidth()
            .padding(vertical = 6.dp)
            .clip(Radii.R14)
            .background(p.groupSurface())
            .rim(p.dark, Radii.R14)
            .padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (spin) Spinner(p.ink, size = 16.dp) else Ic(Lucide.CircleDashed, 16.dp, p.ink3)
        Text(title, style = T.mono13, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
        if (meta.isNotEmpty()) Text(meta, style = T.s13, color = p.ink2, maxLines = 1)
    }
}
