package io.github.lewin671.remoteagent.ui

import androidx.compose.runtime.Composable
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.ExitConfirmView

/**
 * Core drives exit risk evaluation, two-phase re-check on confirm, push withdrawal,
 * key erasure, and cache cleanup through [ExitConfirmView].
 */
@Composable
internal fun AccountExitActionContent(
    exitView: ExitConfirmView,
    onRequestExit: () -> Unit,
    onConfirmExit: (Boolean) -> Unit,
) {
    val copy = uiText()
    // It asks first, as every row that ends in an ellipsis does (design-system §8).
    GRow(
        copy(UiMessages.settingsExitAndDeleteLocalKeys()),
        onClick = onRequestExit,
        danger = true,
        enabled = !exitView.busy,
    )
    ExitConfirmDialog(view = exitView, onConfirm = onConfirmExit)
}
