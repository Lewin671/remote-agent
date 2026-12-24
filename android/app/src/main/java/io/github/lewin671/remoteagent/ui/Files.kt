package io.github.lewin671.remoteagent.ui

import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.coreTextToMessageText
import io.github.lewin671.remoteagent.core.proto.AttachmentDraftView
import io.github.lewin671.remoteagent.core.proto.DraftScope
import io.github.lewin671.remoteagent.core.proto.SessionFileRefView

@Composable
internal fun rememberDocumentPicker(
    draft: AttachmentDraftView,
    scope: DraftScope,
    remote: Remote,
    supportsFiles: Boolean,
): (() -> Unit)? {
    val copy = uiText()
    val context = LocalContext.current
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        if (uris.isNotEmpty()) {
            dispatchPickedUris(context, remote, scope, uris, forceFile = true)
        }
    }
    if (!supportsFiles) return null
    return {
        if (!draft.restoring && !draft.hasPendingPicks) {
            if (!draft.canPickFiles) {
                val reason = if (draft.hasFilesPickBlockedReason()) {
                    coreTextToMessageText(draft.filesPickBlockedReason).resolve(copy)
                } else {
                    ""
                }
                if (reason.isNotEmpty()) remote.showDraftNotice(scope, reason)
            } else {
                picker.launch(arrayOf("*/*"))
            }
        }
    }
}

/**
 * A file capsule in the composer draft or in a sent message: the file icon, its name (the middle
 * elided with extension preserved), its size and Core-provided status/progress, and optional
 * pause/resume/retry/remove actions. No file content is loaded to draw it.
 */
@Composable
internal fun FileChip(
    name: String,
    metaText: String,
    errorCaption: String = "",
    showProgress: Boolean = false,
    progress: Float = 0f,
    onPause: (() -> Unit)? = null,
    onResume: (() -> Unit)? = null,
    onRetry: (() -> Unit)? = null,
    onRemove: (() -> Unit)? = null,
    removeContentDescription: String = "",
    nameHead: String = "",
    nameTail: String = "",
    /** As wide as the room it has; a file already sent is as wide as its name. */
    fill: Boolean = true,
) {
    val copy = uiText()
    val p = pal
    val wide = wideWindow()
    val nameStyle = T.s15.copy(fontWeight = platformWeight(androidx.compose.ui.text.font.FontWeight.Medium))
    val hasTrailing = onRemove != null || onRetry != null || onPause != null || onResume != null
    Row(
        Modifier
            .then(if (fill) Modifier.fillMaxWidth() else Modifier)
            .heightIn(min = if (wide) 44.dp else 52.dp)
            .clip(if (wide) Radii.R10 else Radii.R18)
            .background(p.soft)
            .padding(start = 14.dp, end = if (hasTrailing) 6.dp else 16.dp, top = 6.dp, bottom = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Ic(Lucide.File, 20.dp, p.ink2)
        Column(Modifier.weight(1f, fill = fill)) {
            if (nameHead.isNotEmpty() && nameTail.isNotEmpty()) {
                MiddleEllipsizedFileName(
                    name = name,
                    head = nameHead,
                    tail = nameTail,
                    color = p.ink,
                    modifier = if (fill) Modifier.fillMaxWidth() else Modifier,
                    style = nameStyle,
                    maxLines = 1,
                    contentDescription = name,
                )
            } else {
                Text(
                    name,
                    maxLines = 1,
                    overflow = TextOverflow.MiddleEllipsis,
                    style = nameStyle,
                    color = p.ink,
                    modifier = Modifier.semantics { contentDescription = name },
                )
            }
            if (metaText.isNotEmpty()) {
                Text(metaText, style = T.s13, color = p.ink2)
            }
            if (errorCaption.isNotEmpty()) {
                Text(errorCaption, style = T.s13, color = p.red)
            }
            if (showProgress) {
                Box(
                    Modifier
                        .padding(top = 5.dp)
                        .fillMaxWidth()
                        .height(3.dp)
                        .clip(Radii.Pill)
                        .background(p.sel),
                ) {
                    Box(
                        Modifier
                            .fillMaxWidth(progress.coerceIn(0f, 1f))
                            .height(3.dp)
                            .clip(Radii.Pill)
                            .background(p.ink),
                    )
                }
            }
        }
        @Composable
        fun ChipAction(label: String, color: Color, onClick: () -> Unit) {
            Box(
                Modifier.heightIn(min = 44.dp).clickable(role = Role.Button, onClick = onClick).padding(horizontal = 4.dp),
                contentAlignment = Alignment.Center,
            ) { Text(label, style = T.s15b, color = color) }
        }
        if (onPause != null) ChipAction(copy(UiMessages.attachmentPauseUpload()), p.link, onPause)
        if (onResume != null) ChipAction(copy(UiMessages.attachmentResumeUpload()), p.link, onResume)
        if (onRetry != null) ChipAction(copy(UiMessages.commonRetry()), p.link, onRetry)
        if (onRemove != null) {
            val a11y = removeContentDescription.ifEmpty { copy(UiMessages.attachmentRemoveFile(name = name)) }
            Box(
                Modifier
                    .size(48.dp)
                    .clip(CircleShape)
                    .clickable(role = Role.Button, onClick = onRemove)
                    .semantics { contentDescription = a11y },
                contentAlignment = Alignment.Center,
            ) {
                Ic(Lucide.X, 18.dp, p.ink2)
            }
        }
    }
}

/** The files of a message, above its words and against the same edge. */
@Composable
internal fun BubbleFiles(files: @Composable () -> Unit) {
    Column(
        Modifier.fillMaxWidth(0.84f).padding(bottom = 6.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
        horizontalAlignment = Alignment.End,
    ) { files() }
}

@Composable
internal fun FileChips(files: List<SessionFileRefView>) {
    if (files.isNotEmpty()) BubbleFiles {
        files.forEach { f ->
            FileChip(
                name = f.displayName.ifEmpty { f.name },
                metaText = if (f.hasSizeText()) uiText(f.sizeText) else "",
                nameHead = f.nameHead,
                nameTail = f.nameTail,
                fill = false,
            )
        }
    }
}

/** Non-video draft files in the composer box, rendered purely from Core's [AttachmentDraftView]. */
@Composable
internal fun FileStrip(
    draft: AttachmentDraftView,
    scope: DraftScope,
    remote: Remote,
) {
    val copy = uiText()
    if (draft.hasPendingPicks) {
        Text(
            copy(UiMessages.attachmentAndroidReadingFiles()),
            style = T.s13,
            color = pal.ink2,
            modifier = Modifier.padding(horizontal = 8.dp, vertical = 4.dp),
        )
    }
    val files = draft.fileChipsList
    if (files.isEmpty()) return
    val metadataNotice = if (draft.hasFileMetadataNotice()) uiText(draft.fileMetadataNotice) else ""
    Column(Modifier.padding(bottom = 6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        files.forEach { item ->
            FileChip(
                name = item.displayName,
                metaText = if (item.hasMetaText()) uiText(item.metaText) else "",
                errorCaption = if (item.hasErrorCaption()) uiText(item.errorCaption) else "",
                showProgress = item.showProgress,
                progress = item.progress.toFloat(),
                onPause = if (item.canPause) ({ remote.pauseAttachmentUpload(scope, item.itemId) }) else null,
                onResume = if (item.canResume) ({ remote.resumeAttachmentUpload(scope, item.itemId) }) else null,
                onRetry = if (item.canRetry) ({ remote.retryDraftItem(scope, item.itemId) }) else null,
                onRemove = if (item.canRemove) ({ remote.removeDraftItem(scope, item.itemId) }) else null,
                removeContentDescription = if (item.hasRemoveA11Y()) uiText(item.removeA11Y) else "",
                nameHead = item.nameHead,
                nameTail = item.nameTail,
            )
        }
        if (metadataNotice.isNotEmpty()) {
            Text(metadataNotice, style = T.s13, color = pal.ink2, modifier = Modifier.padding(horizontal = 8.dp))
        }
    }
}
