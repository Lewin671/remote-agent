package io.github.lewin671.remoteagent.ui

import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.AttachmentItemKind
import io.github.lewin671.remoteagent.core.proto.SessionPendingTrayView
import io.github.lewin671.remoteagent.core.proto.SessionTrayGroupKind
import io.github.lewin671.remoteagent.core.proto.SessionTrayItemView
import io.github.lewin671.remoteagent.core.proto.SessionTrayTone

/**
 * Form A in-stream pending messages: right-aligned translucent bubbles rendered at the bottom of
 * the chat timeline with inline local image thumbnails, hairline section dividers, and an explicit
 * monochrome status + action row underneath each bubble.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun PendingTray(
    tray: SessionPendingTrayView,
    onTerminal: (() -> Unit)? = null,
    onCancelItem: (String) -> Unit = {},
    onIgnoreItem: (String) -> Unit = {},
    onPromoteItem: (String) -> Unit = {},
    onRestoreItem: (String) -> Unit = {},
    onRetryItem: (String) -> Unit = {},
    onResumeItem: (String) -> Unit = {},
    onCancelAllPaused: () -> Unit = {},
    thumbLoader: suspend (thumbRef: String, preparedRef: String) -> ImageBitmap? = { t, p ->
        RaApp.instanceOrNull()?.attachments?.loadThumbnail(t, p)
    },
    modifier: Modifier = Modifier,
) {
    val copy = uiText()
    val p = pal
    if (tray.totalCount == 0) return

    Column(
        modifier
            .fillMaxWidth()
            .testTag("pending-stream")
            .padding(horizontal = ChatSide, vertical = 4.dp),
        horizontalAlignment = Alignment.End,
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        for (group in tray.groupsList) {
            if (group.itemsList.isEmpty()) continue
            val showQueueRule = group.kind == SessionTrayGroupKind.SESSION_TRAY_GROUP_KIND_QUEUE
            val showPausedRule = group.kind == SessionTrayGroupKind.SESSION_TRAY_GROUP_KIND_PAUSED

            if (showQueueRule) {
                PendingStreamDivider(label = copy(UiMessages.queueDividerAfterTurn()))
            } else if (showPausedRule) {
                val title = (if (group.hasTitle()) uiText(group.title) else "").ifEmpty {
                    copy(UiMessages.queueGroupPaused())
                }
                PendingStreamDivider(
                    label = title,
                    actionLabel = if (group.canCancelAll) copy(UiMessages.queueCancelAll()) else null,
                    actionEnabled = !group.cancelAllDisabled,
                    onAction = onCancelAllPaused,
                )
            }

            for (it in group.itemsList) {
                PendingStreamItem(
                    item = it,
                    onTerminal = onTerminal,
                    onCancel = { onCancelItem(it.requestId) },
                    onIgnore = { onIgnoreItem(it.requestId) },
                    onPromote = { onPromoteItem(it.requestId) },
                    onRestore = { onRestoreItem(it.requestId) },
                    onRetry = { onRetryItem(it.requestId) },
                    onResume = { onResumeItem(it.requestId) },
                    thumbLoader = thumbLoader,
                    p = p,
                )
            }
        }
    }
}

@Composable
private fun PendingStreamDivider(
    label: String,
    actionLabel: String? = null,
    actionEnabled: Boolean = true,
    onAction: () -> Unit = {},
) {
    val p = pal
    Row(
        Modifier
            .fillMaxWidth()
            .padding(top = 6.dp, bottom = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(Modifier.weight(1f).height(0.5.dp).background(p.sep))
        Text(
            label,
            style = T.s12.copy(fontSize = 11.5.sp),
            color = p.ink3,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        if (actionLabel != null) {
            Text(
                actionLabel,
                style = T.s12.copy(fontSize = 11.5.sp),
                color = p.ink2,
                modifier = Modifier
                    .alpha(if (actionEnabled) 1f else 0.38f)
                    .clip(RoundedCornerShape(8.dp))
                    .clickable(enabled = actionEnabled, role = Role.Button, onClick = onAction)
                    .padding(horizontal = 4.dp, vertical = 2.dp),
            )
        }
        Box(Modifier.weight(1f).height(0.5.dp).background(p.sep))
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PendingStreamItem(
    item: SessionTrayItemView,
    onTerminal: (() -> Unit)?,
    onCancel: () -> Unit,
    onIgnore: () -> Unit,
    onPromote: () -> Unit,
    onRestore: () -> Unit,
    onRetry: () -> Unit,
    onResume: () -> Unit,
    thumbLoader: suspend (thumbRef: String, preparedRef: String) -> ImageBitmap?,
    p: Palette,
) {
    val copy = uiText()
    val id = item.requestId

    if (item.isSkeleton) {
        Box(Modifier.fillMaxWidth(0.84f), contentAlignment = Alignment.CenterEnd) {
            Box(
                Modifier
                    .clip(Radii.R22)
                    .background(p.bubble.copy(alpha = 0.72f))
                    .border(0.5.dp, p.sep, Radii.R22)
                    .padding(horizontal = 15.dp, vertical = 10.dp),
            ) {
                Text(
                    if (item.hasBodyText()) uiText(item.bodyText) else copy(UiMessages.sessionSkeleton()),
                    style = T.s15,
                    color = p.ink2,
                )
            }
        }
        return
    }

    val src = if (item.hasSourceLabel()) uiText(item.sourceLabel) else ""
    val body = item.text.trim().ifEmpty { if (item.hasBodyText()) uiText(item.bodyText) else "" }
    val statusLine = buildPendingStatusLine(item)
    val localImages = item.localAttachmentsList.filter {
        it.kind == AttachmentItemKind.ATTACHMENT_ITEM_KIND_IMAGE && it.thumbRef.isNotEmpty()
    }
    val localFiles = item.localAttachmentsList.filter {
        it.kind == AttachmentItemKind.ATTACHMENT_ITEM_KIND_FILE
    }
    val hasLocalAtts = localImages.isNotEmpty() || localFiles.isNotEmpty()
    val showFallbackClip = item.attachmentCount > 0 && !hasLocalAtts
    val showEdit = item.canRestore &&
        (item.group != SessionTrayGroupKind.SESSION_TRAY_GROUP_KIND_UNSURE || item.restoredFromCrash)
    val showStatusDot = statusLine.isNotEmpty() &&
        !(item.group == SessionTrayGroupKind.SESSION_TRAY_GROUP_KIND_QUEUE && item.imagesWaitIdle)

    val borderColor = when (item.tone) {
        SessionTrayTone.SESSION_TRAY_TONE_RED -> p.red.copy(alpha = 0.35f)
        SessionTrayTone.SESSION_TRAY_TONE_ORANGE -> p.orangeInk.copy(alpha = 0.35f)
        else -> p.sep
    }
    val statusColor = when (item.tone) {
        SessionTrayTone.SESSION_TRAY_TONE_RED -> p.red
        SessionTrayTone.SESSION_TRAY_TONE_ORANGE -> p.orangeInk
        else -> p.ink2
    }
    val dotColor = when (item.tone) {
        SessionTrayTone.SESSION_TRAY_TONE_RED -> p.red
        SessionTrayTone.SESSION_TRAY_TONE_ORANGE -> p.orangeInk
        else -> p.ink3
    }

    Column(
        Modifier
            .fillMaxWidth()
            .testTag("pending-item-$id"),
        horizontalAlignment = Alignment.End,
    ) {
        Box(Modifier.fillMaxWidth(0.84f), contentAlignment = Alignment.CenterEnd) {
            Column(
                Modifier
                    .clip(Radii.R22)
                    .background(p.bubble.copy(alpha = 0.72f))
                    .border(0.5.dp, borderColor, Radii.R22)
                    .padding(horizontal = 15.dp, vertical = 10.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                if (localImages.isNotEmpty()) {
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        val single = localImages.size == 1
                        for (img in localImages) {
                            Box(
                                Modifier
                                    .width(if (single) 88.dp else 56.dp)
                                    .height(if (single) 64.dp else 56.dp)
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(p.fill2)
                                    .border(0.5.dp, p.sep, RoundedCornerShape(10.dp)),
                            ) {
                                DraftImageThumb(img.thumbRef, "", loader = thumbLoader)
                            }
                        }
                    }
                }
                if (localFiles.isNotEmpty()) {
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        for (f in localFiles) {
                            Row(
                                Modifier
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(p.fill2)
                                    .padding(horizontal = 8.dp, vertical = 4.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(4.dp),
                            ) {
                                Ic(Lucide.File, 12.dp, p.ink2)
                                Text(
                                    f.displayName,
                                    style = T.s12,
                                    color = p.ink,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.widthIn(max = 180.dp),
                                )
                            }
                        }
                    }
                }
                if (src.isNotEmpty() || body.isNotEmpty() || showFallbackClip) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        if (src.isNotEmpty() || body.isNotEmpty()) {
                            Text(
                                buildAnnotatedString {
                                    if (src.isNotEmpty()) {
                                        withStyle(SpanStyle(color = p.ink2)) {
                                            append(if (body.isNotEmpty()) "$src · " else src)
                                        }
                                    }
                                    withStyle(SpanStyle(color = if (item.foreignDimmed) p.ink2 else p.ink)) {
                                        append(body)
                                    }
                                },
                                style = T.s17,
                                modifier = Modifier.weight(1f, fill = false),
                            )
                        }
                        if (showFallbackClip) {
                            val a11y = copy(UiMessages.queueAttachmentsA11Y(count = item.attachmentCount))
                            Row(
                                Modifier
                                    .padding(start = if (src.isNotEmpty() || body.isNotEmpty()) 6.dp else 0.dp)
                                    .semantics(mergeDescendants = true) { contentDescription = a11y },
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(2.dp),
                            ) {
                                Ic(Lucide.Paperclip, 13.dp, p.ink2)
                                Text(item.attachmentCount.toString(), style = T.s12, color = p.ink2)
                            }
                        }
                    }
                }
            }
        }

        FlowRow(
            Modifier
                .fillMaxWidth()
                .padding(top = 5.dp, end = 4.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
            verticalArrangement = Arrangement.spacedBy(4.dp),
            itemVerticalAlignment = Alignment.CenterVertically,
        ) {
            if (statusLine.isNotEmpty()) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                ) {
                    if (showStatusDot) {
                        PendingStatusDot(
                            color = dotColor,
                            pulsing = item.group == SessionTrayGroupKind.SESSION_TRAY_GROUP_KIND_STEER && item.showSpinner,
                        )
                    }
                    Text(
                        statusLine,
                        style = T.s12.copy(fontSize = 12.sp),
                        color = statusColor,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
            if (item.canPromote) {
                PendingActionChip(
                    label = copy(UiMessages.queueSendNow()),
                    primary = true,
                    enabled = !item.promoteDisabled,
                    onClick = onPromote,
                )
            }
            if (item.canResume) {
                PendingActionChip(
                    label = copy(UiMessages.composerSend()),
                    primary = true,
                    enabled = !item.resumeDisabled,
                    onClick = onResume,
                )
            }
            if (item.canRetry) {
                PendingActionChip(
                    label = copy(UiMessages.commonRetry()),
                    primary = true,
                    enabled = !item.retryDisabled,
                    onClick = onRetry,
                )
            }
            if (item.canOpenTerminal && onTerminal != null) {
                PendingActionChip(
                    label = copy(UiMessages.sessionGoTerminal()),
                    primary = true,
                    enabled = !item.openTerminalDisabled,
                    onClick = onTerminal,
                )
            }
            if (showEdit) {
                PendingActionChip(
                    label = copy(UiMessages.queueEdit()),
                    icon = Lucide.Pencil,
                    primary = false,
                    enabled = !item.restoreDisabled,
                    onClick = onRestore,
                )
            }
            if (item.canCancel) {
                PendingPlainAction(
                    label = copy(UiMessages.queueDelete()),
                    enabled = !item.cancelDisabled,
                    onClick = onCancel,
                )
            }
            if (item.canIgnore) {
                PendingPlainAction(
                    label = copy(UiMessages.queueIgnore()),
                    enabled = true,
                    onClick = onIgnore,
                )
            }
        }
    }
}

@Composable
private fun buildPendingStatusLine(item: SessionTrayItemView): String {
    val status = if (item.hasStatusText()) uiText(item.statusText) else ""
    val reason = if (item.hasReasonText()) uiText(item.reasonText) else ""
    if (item.group == SessionTrayGroupKind.SESSION_TRAY_GROUP_KIND_FAILED ||
        item.group == SessionTrayGroupKind.SESSION_TRAY_GROUP_KIND_UNSURE
    ) {
        if (status.isNotEmpty() && reason.isNotEmpty()) return "$status · $reason"
        return status.ifEmpty { reason }
    }
    return reason.ifEmpty { status }
}

@Composable
private fun PendingStatusDot(color: Color, pulsing: Boolean) {
    val alpha = if (pulsing && !Motion.reduced) {
        val transition = rememberInfiniteTransition(label = "pending-dot")
        val anim by transition.animateFloat(
            initialValue = 1f,
            targetValue = 0.28f,
            animationSpec = infiniteRepeatable(tween(900), RepeatMode.Reverse),
            label = "pending-dot-alpha",
        )
        anim
    } else {
        1f
    }
    Box(
        Modifier
            .size(6.dp)
            .alpha(alpha)
            .clip(CircleShape)
            .background(color),
    )
}

@Composable
private fun PendingActionChip(
    label: String,
    primary: Boolean,
    enabled: Boolean,
    icon: ImageVector? = null,
    onClick: () -> Unit,
) {
    val p = pal
    Row(
        Modifier
            .heightIn(min = 28.dp)
            .alpha(if (enabled) 1f else 0.38f)
            .clip(RoundedCornerShape(14.dp))
            .background(if (primary) p.fill2 else p.fill)
            .border(0.5.dp, p.sep, RoundedCornerShape(14.dp))
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .padding(horizontal = 9.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        if (icon != null) {
            Ic(icon, 11.dp, if (primary) p.ink else p.ink2)
        }
        Text(
            label,
            style = T.s12.copy(
                fontSize = 12.sp,
                fontWeight = platformWeight(if (primary) FontWeight.Medium else FontWeight.Normal),
            ),
            color = if (primary) p.ink else p.ink2,
            maxLines = 1,
        )
    }
}

@Composable
private fun PendingPlainAction(
    label: String,
    enabled: Boolean,
    onClick: () -> Unit,
) {
    val p = pal
    Box(
        Modifier
            .heightIn(min = 28.dp)
            .alpha(if (enabled) 1f else 0.38f)
            .clip(RoundedCornerShape(10.dp))
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .padding(horizontal = 6.dp, vertical = 4.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            label,
            style = T.s12.copy(fontSize = 12.sp),
            color = p.ink2,
            maxLines = 1,
        )
    }
}
