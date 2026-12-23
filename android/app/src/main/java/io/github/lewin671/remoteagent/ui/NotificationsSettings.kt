package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.LifecycleResumeEffect
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.BannerAction
import io.github.lewin671.remoteagent.core.proto.BannerView
import io.github.lewin671.remoteagent.core.proto.NotificationsView
import io.github.lewin671.remoteagent.core.proto.PushRegistrationState
import io.github.lewin671.remoteagent.core.proto.SettingsViewModel
import io.github.lewin671.remoteagent.push.Autostart
import io.github.lewin671.remoteagent.push.Push

/** Notifications secondary screen (`只影响这台设备`). */
@Composable
fun NotificationsScreen() {
    val app = RaApp.instance
    val remote = LocalRemote.current
    val initialVm = remember(remote) { remote.coreHost.snapshotSettingsView() }
    val rawVm by remote.settingsView.collectAsState()
    val vm = if (rawVm != SettingsViewModel.getDefaultInstance()) rawVm else initialVm
    LaunchedEffect(Unit) { remote.coreHost.openSettings() }
    // Read again on the way back from the system page, so the notice goes once the switch is on.
    var autostartOff by remember { mutableStateOf(false) }
    LifecycleResumeEffect(Unit) {
        autostartOff = Autostart.isOff(app)
        onPauseOrDispose { }
    }
    NotificationsScreenContent(
        notifications = vm.notifications,
        autostartOff = autostartOff,
        onNotifyAttention = { remote.coreHost.reportNotificationPrefs(notifyAttention = it) },
        onNotifyTurnEnded = { remote.coreHost.reportNotificationPrefs(notifyTurnEnded = it) },
        onNotifyScheduled = { remote.coreHost.reportNotificationPrefs(notifyScheduled = it) },
        onShowContent = { remote.coreHost.reportNotificationPrefs(showContent = it) },
        onFixPush = { Push.fix(app, remote) },
        onOpenAutostart = { app.startActivity(Autostart.settings(app)) },
    )
}

@Composable
internal fun NotificationsScreenContent(
    notifications: NotificationsView,
    autostartOff: Boolean = false,
    onNotifyAttention: (Boolean) -> Unit = {},
    onNotifyTurnEnded: (Boolean) -> Unit = {},
    onNotifyScheduled: (Boolean) -> Unit = {},
    onShowContent: (Boolean) -> Unit = {},
    onFixPush: () -> Unit = {},
    onOpenAutostart: () -> Unit = {},
) {
    val copy = uiText()
    PageScaffold(
        copy(UiMessages.settingsNotificationsTitle()),
        subtitle = copy(UiMessages.settingsNotificationsSubtitle()),
    ) {
        Column(Modifier.weight(1f).settingsReadableColumn().verticalScrollFaded()) {
            notifications.bannersList.forEach { banner ->
                NotificationBanner(banner, onAction = onFixPush)
            }
            // Until push itself works, its own banner comes first.
            if (autostartOff && notifications.pushState == PushRegistrationState.PUSH_REGISTRATION_STATE_ACTIVE) {
                Notice(
                    copy(UiMessages.notificationsAndroidAutostartIsOff()),
                    Modifier.padding(horizontal = 16.dp).padding(bottom = 12.dp),
                    action = copy(UiMessages.settingsEnable()),
                    onAction = onOpenAutostart,
                )
            }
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
internal fun NotificationBanner(
    banner: BannerView,
    onAction: () -> Unit,
) {
    val text = uiText(banner.text)
    if (text.isEmpty()) return
    val actionLabel = if (banner.action != BannerAction.BANNER_ACTION_UNSPECIFIED) {
        uiText(banner.actionLabel).ifEmpty { null }
    } else {
        null
    }
    val tone = when {
        banner.errorTone -> NoticeTone.ERROR
        banner.warnTone -> NoticeTone.WARN
        else -> NoticeTone.PLAIN
    }
    Notice(
        text,
        Modifier.padding(horizontal = 16.dp).padding(bottom = 12.dp),
        tone = tone,
        action = actionLabel,
        onAction = if (actionLabel != null && !banner.actionDisabled) onAction else null,
    )
}
