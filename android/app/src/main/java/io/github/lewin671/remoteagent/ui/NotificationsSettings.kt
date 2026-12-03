package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.NotificationsView
import io.github.lewin671.remoteagent.core.proto.SettingsViewModel
import io.github.lewin671.remoteagent.push.Push
import io.github.lewin671.remoteagent.push.PushStatus

/** Notifications secondary screen (`只影响这台设备`). */
@Composable
fun NotificationsScreen() {
    val app = RaApp.instance
    val remote = LocalRemote.current
    val initialVm = remember(remote) { remote.coreHost.snapshotSettingsView() }
    val rawVm by remote.settingsView.collectAsState()
    val vm = if (rawVm != SettingsViewModel.getDefaultInstance()) rawVm else initialVm
    val push by Push.status.collectAsState()
    LaunchedEffect(Unit) { remote.coreHost.openSettings() }
    NotificationsScreenContent(
        notifications = vm.notifications,
        push = push,
        onNotifyAttention = { remote.coreHost.reportNotificationPrefs(notifyAttention = it) },
        onNotifyTurnEnded = { remote.coreHost.reportNotificationPrefs(notifyTurnEnded = it) },
        onNotifyScheduled = { remote.coreHost.reportNotificationPrefs(notifyScheduled = it) },
        onShowContent = { remote.coreHost.reportNotificationPrefs(showContent = it) },
        onFixPush = { Push.fix(app, remote) },
    )
}

@Composable
internal fun NotificationsScreenContent(
    notifications: NotificationsView,
    push: PushStatus = PushStatus(),
    onNotifyAttention: (Boolean) -> Unit = {},
    onNotifyTurnEnded: (Boolean) -> Unit = {},
    onNotifyScheduled: (Boolean) -> Unit = {},
    onShowContent: (Boolean) -> Unit = {},
    onFixPush: () -> Unit = {},
) {
    val copy = uiText()
    PageScaffold(
        copy(UiMessages.settingsNotificationsTitle()),
        subtitle = copy(UiMessages.settingsNotificationsSubtitle()),
    ) {
        Column(Modifier.weight(1f).settingsReadableColumn().verticalScrollFaded()) {
            PushNotice(push, onAction = onFixPush)
            SectionLabel(copy(UiMessages.settingsNotificationsGroupAlerts()))
            Group(
                rows = listOf(
                    {
                        ToggleRow(
                            copy(UiMessages.settingsWhenINeedToAct()),
                            copy(UiMessages.settingsNotificationsWhenINeedToActDesc()),
                            notifications.notifyAttention,
                            onChange = onNotifyAttention,
                        )
                    },
                    {
                        ToggleRow(
                            copy(UiMessages.settingsWhenATurnEnds()),
                            copy(UiMessages.settingsNotificationsWhenATurnEndsDesc()),
                            notifications.notifyTurnEnded,
                            onChange = onNotifyTurnEnded,
                        )
                    },
                    {
                        ToggleRow(
                            copy(UiMessages.settingsScheduledTaskResults()),
                            copy(UiMessages.settingsNotificationsScheduledResultsDesc()),
                            notifications.notifyScheduled,
                            onChange = onNotifyScheduled,
                        )
                    },
                ),
            )
            SectionLabel(copy(UiMessages.settingsNotificationsGroupPrivacy()))
            Group(
                rows = listOf {
                    ToggleRow(
                        copy(UiMessages.settingsNotificationsShowContentTitle()),
                        copy(UiMessages.settingsNotificationsShowContentDesc()),
                        notifications.showContent,
                        onChange = onShowContent,
                    )
                },
            )
            Hint(copy(UiMessages.settingsNotificationsSecurityFooter()), Modifier.padding(bottom = 24.dp), inset = 32.dp)
        }
    }
}

/**
 * Optional background delivery belongs with notification settings, not the app's connection banner: a
 * notice under the group (design-system §6 提示条) with the one action that fixes it.
 */
@Composable
internal fun PushNotice(
    push: PushStatus,
    onAction: () -> Unit,
) {
    val copy = uiText()
    if (push.problem.isEmpty()) return
    Notice(
        push.problem + copy(UiMessages.settingsAndroidOnlyAffectsSystemNotificationsWhileTheAppIsInThe()),
        Modifier.padding(horizontal = 16.dp).padding(bottom = 12.dp),
        action = push.action.ifEmpty { null },
        onAction = onAction,
    )
}
