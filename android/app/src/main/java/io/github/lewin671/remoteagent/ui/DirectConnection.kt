@file:Suppress("DEPRECATION")

package io.github.lewin671.remoteagent.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.Crossfade
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.wrapContentWidth
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.ConnectionGroupStage
import io.github.lewin671.remoteagent.core.proto.ConnectionGroupView
import io.github.lewin671.remoteagent.core.proto.DiagCheckMark
import io.github.lewin671.remoteagent.core.proto.DirectDiagnosticsViewModel
import kotlinx.coroutines.delay

/**
 * Unified direct-connection sheet/dialog rendered strictly from Core's [ConnectionGroupView] and
 * [DirectDiagnosticsViewModel] inside [DeviceScreen] (phone modal sheet / wide tablet centered dialog).
 */
private enum class CopyFeedback { IDLE, OK, FAIL }

@Composable
internal fun DirectConnectionSheet(
    machineId: String,
    view: ConnectionGroupView,
    diagVm: DirectDiagnosticsViewModel,
    onToggle: (Boolean) -> Unit,
    onRetry: () -> Unit,
    onOpenDiag: () -> Unit = {},
    onCloseDiag: () -> Unit = {},
    onClose: () -> Unit,
) {
    val copy = uiText()
    val p = pal

    val enter = if (Motion.reduced) fadeIn(tween(150)) else expandVertically(tween(200)) + fadeIn(tween(200))
    val exit = if (Motion.reduced) fadeOut(tween(150)) else shrinkVertically(tween(200)) + fadeOut(tween(200))

    val clipboard = LocalClipboardManager.current
    var copyFeedback by remember { mutableStateOf(CopyFeedback.IDLE) }

    val matchingDiag = diagVm.machineId.isEmpty() || diagVm.machineId == machineId
    val prefError = if (matchingDiag) uiText(diagVm.prefError) else ""
    val body = if (matchingDiag) uiText(diagVm.bodyText) else ""
    val checks = if (matchingDiag) diagVm.checksList else emptyList()
    val canRetry = matchingDiag && diagVm.canRetry
    val retrying = matchingDiag && diagVm.trying
    val retryLabel = if (matchingDiag) uiText(diagVm.retryLabel) else ""
    val reportPayload = if (matchingDiag) uiText(diagVm.reportText) else ""
    val footerText = if (matchingDiag && diagVm.hasEffectiveFooterText()) {
        uiText(diagVm.effectiveFooterText)
    } else {
        uiText(view.footerText)
    }

    DisposableEffect(machineId) {
        onOpenDiag()
        onDispose { onCloseDiag() }
    }
    LaunchedEffect(copyFeedback) {
        if (copyFeedback != CopyFeedback.IDLE) {
            delay(if (copyFeedback == CopyFeedback.FAIL) 2500L else 1500L)
            copyFeedback = CopyFeedback.IDLE
        }
    }

    Sheet(onClose) {
        SheetHead(copy(UiMessages.transportDirect()), copy(UiMessages.commonDone()), onClose)
        if (prefError.isNotEmpty()) Notice(prefError, Modifier.padding(bottom = 12.dp), NoticeTone.ERROR)
        SheetList {
            ToggleRow(copy(UiMessages.transportRowAllowDirect()), "", view.toggleChecked, view.toggleEnabled, onChange = onToggle)
            AnimatedVisibility(visible = view.showStatus, enter = enter, exit = exit) {
                val mark = when (view.stage) {
                    ConnectionGroupStage.CONNECTION_GROUP_STAGE_DIRECT -> DiagCheckMark.DIAG_CHECK_MARK_ONLINE
                    ConnectionGroupStage.CONNECTION_GROUP_STAGE_CONNECTING,
                    ConnectionGroupStage.CONNECTION_GROUP_STAGE_MEASURING -> DiagCheckMark.DIAG_CHECK_MARK_RUN
                    else -> DiagCheckMark.DIAG_CHECK_MARK_OFF
                }
                DirectRow(mark, uiText(view.statusText), uiText(view.detailText), uiText(view.metricText), Modifier.topLine(p.hair, 16.dp), p.ink2)
            }
        }
        if (matchingDiag && diagVm.showDiagnostics) {
            FieldLabel(copy(UiMessages.transportDiagSectionAuto()))
            if (body.isNotEmpty()) {
                Text(
                    body,
                    style = T.s13,
                    color = p.ink2,
                    modifier = Modifier.padding(horizontal = 8.dp).padding(bottom = 10.dp).semantics { liveRegion = LiveRegionMode.Polite },
                )
            }
            SheetList {
                checks.forEachIndexed { idx, c ->
                    // The line starts where the words do.
                    DirectRow(c.mark, uiText(c.labelText), uiText(c.detailText), uiText(c.statusText), if (idx > 0) Modifier.topLine(p.hair, start = 34.dp, end = 16.dp) else Modifier)
                }
            }
            PillButton(retryLabel, onRetry, Modifier.fillMaxWidth().padding(top = 16.dp), ButtonKind.INK, enabled = canRetry, busy = retrying)
            Row(
                Modifier.fillMaxWidth().heightIn(min = 48.dp).clickable(role = Role.Button) {
                    runCatching { clipboard.setText(AnnotatedString(reportPayload)) }
                        .onSuccess { copyFeedback = CopyFeedback.OK }
                        .onFailure { copyFeedback = CopyFeedback.FAIL }
                },
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterHorizontally),
            ) {
                val (icon, words, color) = when (copyFeedback) {
                    CopyFeedback.OK -> Triple(Lucide.Check, UiMessages.transportRowDiagCopied(), p.ink2)
                    CopyFeedback.FAIL -> Triple(null, UiMessages.transportDiagCopyPermission(), p.red)
                    CopyFeedback.IDLE -> Triple(Lucide.Copy, UiMessages.transportRowDiagCopySupport(), p.link)
                }
                if (icon != null) Ic(icon, 15.dp, color)
                Text(copy(words), style = T.s15b, color = color)
            }
        }
        if (footerText.isNotEmpty()) Hint(footerText)
    }
}

/** A state of the way there: its mark, what it is with a line under it, and how it stands at the end. */
@Composable
private fun DirectRow(mark: DiagCheckMark, title: String, detail: String, value: String, modifier: Modifier = Modifier, color: Color = pal.ink) {
    val p = pal
    Row(
        modifier.fillMaxWidth().heightIn(min = if (wideWindow()) 46.dp else 52.dp).padding(horizontal = 16.dp, vertical = 8.dp).semantics(mergeDescendants = true) {},
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        // The ring of a try is wider than the dot it replaces; the words stay where they are.
        Box(Modifier.width(8.dp).wrapContentWidth(unbounded = true)) {
            when (mark) {
                DiagCheckMark.DIAG_CHECK_MARK_ONLINE -> StatusMark(MarkKind.ONLINE, size = 8.dp)
                DiagCheckMark.DIAG_CHECK_MARK_RUN -> Spinner(p.ink, size = 13.dp)
                else -> StatusMark(MarkKind.OFF, size = 8.dp)
            }
        }
        Crossfade(targetState = title to detail, animationSpec = tween(200), modifier = Modifier.weight(1f), label = "direct-words") { (words, under) ->
            Column {
                Text(words, style = rowTitleStyle, color = color)
                if (under.isNotEmpty()) Text(under, style = T.s13, color = p.ink2)
            }
        }
        if (value.isNotEmpty()) Text(value, style = rowValueStyle.digits(), color = p.ink2)
    }
}
