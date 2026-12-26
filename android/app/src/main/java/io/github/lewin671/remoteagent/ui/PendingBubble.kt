package io.github.lewin671.remoteagent.ui

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.AttachmentItemKind
import io.github.lewin671.remoteagent.core.proto.SessionTrayDot
import io.github.lewin671.remoteagent.core.proto.SessionTrayItemView
import io.github.lewin671.remoteagent.core.proto.SessionTrayTone

/*
 * A message that has not reached the CLI (docs/design-components.md 「待发流式气泡」): at the end of the
 * chat while it waits, and in its place in the chat when it never went. It is the bubble of a sent
 * message on a fainter ground, with a dot, where it stands and what can be done about it underneath.
 * What it says and what it allows is Core's (SessionPendingTrayView, SessionInputStateItem).
 */

/** Something that can be done about a message that has not gone. */
internal class BubbleAction(
    val label: String,
    val kind: Kind,
    val icon: ImageVector? = null,
    val enabled: Boolean = true,
    val run: () -> Unit,
) {
    enum class Kind { MAIN, SIDE, PLAIN }
}

/** The line under such a message. The actions stay together: they move under a long status as one. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun BubbleFoot(
    status: String,
    tone: SessionTrayTone,
    actions: List<BubbleAction>,
    dot: SessionTrayDot = SessionTrayDot.SESSION_TRAY_DOT_STILL,
) {
    if (status.isEmpty() && actions.isEmpty()) return
    val p = pal
    val said = when (tone) {
        SessionTrayTone.SESSION_TRAY_TONE_RED -> p.red
        SessionTrayTone.SESSION_TRAY_TONE_ORANGE -> p.waitInk
        else -> null
    }
    FlowRow(
        Modifier.fillMaxWidth().then(BubbleNotePlace),
        horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
        verticalArrangement = Arrangement.spacedBy(6.dp),
        itemVerticalAlignment = Alignment.CenterVertically,
    ) {
        if (status.isNotEmpty()) {
            val style = chatNoteText()
            Row(horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                if (dot != SessionTrayDot.SESSION_TRAY_DOT_UNSPECIFIED) {
                    val pulsing = dot == SessionTrayDot.SESSION_TRAY_DOT_PULSING
                    val line = with(LocalDensity.current) { style.lineHeight.toDp() }
                    BubbleDot(said ?: if (pulsing) p.ink2 else p.ink3, pulsing, Modifier.padding(top = (line - 6.dp) / 2))
                }
                Text(status, style = style, color = said ?: p.ink2, textAlign = TextAlign.End, modifier = Modifier.weight(1f, fill = false))
            }
        }
        if (actions.isNotEmpty()) {
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) { actions.forEach { BubbleButton(it) } }
        }
    }
}

/** Before the words: still, or breathing while the message is on its way. */
@Composable
internal fun BubbleDot(color: Color, pulsing: Boolean, modifier: Modifier) {
    val breath = if (pulsing && !Motion.reduced) {
        rememberInfiniteTransition().animateFloat(
            1f,
            0.3f,
            infiniteRepeatable(tween(800, easing = LinearEasing), RepeatMode.Reverse),
        )
    } else null
    Box(
        modifier
            .size(6.dp)
            .graphicsLayer { alpha = breath?.value ?: 1f }
            .background(color, CircleShape),
    )
}

@Composable
private fun BubbleButton(action: BubbleAction) {
    val p = pal
    val wide = wideWindow()
    val main = action.kind == BubbleAction.Kind.MAIN
    val plain = action.kind == BubbleAction.Kind.PLAIN
    val ink = if (main) p.ink else p.ink2
    Row(
        Modifier
            .alpha(if (action.enabled) 1f else 0.4f)
            // The line stays as tall as the button; what is touched reaches 48 around it by itself.
            .scaleClickable(action.enabled, minTouchSize = 0.dp, onClick = action.run)
            .then(if (plain) Modifier else Modifier.background(if (main) p.sel else p.soft, Radii.Pill).border(0.5.dp, p.hair, Radii.Pill))
            .heightIn(min = if (wide) 26.dp else 28.dp)
            // Nothing around a plain one's words: they end where the line above them ends.
            .padding(start = if (plain) 6.dp else 10.dp, end = if (plain) 0.dp else 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        action.icon?.let { Ic(it, 11.dp, ink) }
        Text(
            action.label,
            style = chatNoteText().copy(fontWeight = platformWeight(if (main) FontWeight.Medium else FontWeight.Normal)),
            color = ink,
            maxLines = 1,
        )
    }
}

@Composable
internal fun PendingBubble(
    item: SessionTrayItemView,
    onTerminal: (() -> Unit)? = null,
    onCancel: (String) -> Unit = {},
    onIgnore: (String) -> Unit = {},
    onPromote: (String) -> Unit = {},
    onEdit: (String) -> Unit = {},
    onRetry: (String) -> Unit = {},
    onResume: (String) -> Unit = {},
    thumbLoader: suspend (thumbRef: String, preparedRef: String) -> ImageBitmap? = { t, p ->
        RaApp.instanceOrNull()?.attachments?.loadThumbnail(t, p)
    },
) {
    val copy = uiText()
    val p = pal
    val id = item.requestId
    val words = if (item.hasBodyText()) uiText(item.bodyText) else ""
    val images = item.localAttachmentsList.filter { it.kind == AttachmentItemKind.ATTACHMENT_ITEM_KIND_IMAGE }
    val files = item.localAttachmentsList.filter { it.kind != AttachmentItemKind.ATTACHMENT_ITEM_KIND_IMAGE }
    Column(
        Modifier.fillMaxWidth().testTag("pending-$id").padding(horizontal = ChatSide, vertical = 8.dp),
        horizontalAlignment = Alignment.End,
    ) {
        // Drawn from this device's copies, the way the chat will show them once the CLI has the message.
        if (images.isNotEmpty()) PendingImageRow(images, Modifier.padding(bottom = 6.dp), thumbLoader)
        if (files.isNotEmpty()) BubbleFiles {
            files.forEach { FileChip(it.displayName, if (it.hasSizeText()) uiText(it.sizeText) else "", fill = false) }
        }
        if (words.isNotEmpty() || item.clipCount > 0) BubbleGround(faint = true) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                if (words.isNotEmpty()) {
                    Text(words, style = bubbleText(), color = if (item.dimmed) p.ink2 else p.ink, modifier = Modifier.weight(1f, fill = false))
                }
                if (item.clipCount > 0) {
                    val said = copy(UiMessages.queueAttachmentsA11Y(count = item.clipCount))
                    Row(
                        Modifier.semantics(mergeDescendants = true) { contentDescription = said },
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(2.dp),
                    ) {
                        Ic(Lucide.Paperclip, 13.dp, p.ink2)
                        Text(item.clipCount.toString(), style = T.s13, color = p.ink2)
                    }
                }
            }
        }
        BubbleFoot(
            status = if (item.hasStatusText()) uiText(item.statusText) else "",
            tone = item.tone,
            dot = item.dot,
            actions = buildList {
                if (item.canPromote) add(BubbleAction(copy(UiMessages.queueSendNow()), BubbleAction.Kind.MAIN, enabled = !item.promoteDisabled) { onPromote(id) })
                if (item.canResume) add(BubbleAction(copy(UiMessages.composerSend()), BubbleAction.Kind.MAIN, enabled = !item.resumeDisabled) { onResume(id) })
                if (item.canRetry) add(BubbleAction(copy(UiMessages.commonRetry()), BubbleAction.Kind.MAIN, enabled = !item.retryDisabled) { onRetry(id) })
                if (item.canOpenTerminal && onTerminal != null) {
                    add(BubbleAction(copy(UiMessages.sessionGoTerminal()), BubbleAction.Kind.MAIN, enabled = !item.openTerminalDisabled, run = onTerminal))
                }
                if (item.canRestore) add(BubbleAction(copy(UiMessages.queueEdit()), BubbleAction.Kind.SIDE, Lucide.Pencil, !item.restoreDisabled) { onEdit(id) })
                if (item.canCancel) add(BubbleAction(copy(UiMessages.queueDelete()), BubbleAction.Kind.PLAIN, enabled = !item.cancelDisabled) { onCancel(id) })
                if (item.canIgnore) add(BubbleAction(copy(UiMessages.queueIgnore()), BubbleAction.Kind.PLAIN) { onIgnore(id) })
            },
        )
    }
}
