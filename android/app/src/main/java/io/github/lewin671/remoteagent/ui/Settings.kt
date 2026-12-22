package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.LifecycleResumeEffect
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.ImageDiskPolicy
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.ConnectionViewModel
import io.github.lewin671.remoteagent.core.proto.ExitConfirmView
import io.github.lewin671.remoteagent.core.proto.ExitIntentKind
import io.github.lewin671.remoteagent.core.proto.MachineStatusDot
import io.github.lewin671.remoteagent.core.proto.RunningSendPreference
import io.github.lewin671.remoteagent.core.proto.SettingsViewModel
import io.github.lewin671.remoteagent.core.proto.ThemePreference
import io.github.lewin671.remoteagent.update.Updater
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/**
 * 设置 (client-v7): computers, clients, notifications, this phone's storage, appearance and the
 * account, on a grey page.
 */
@Composable
fun SettingsScreen() {
    val app = RaApp.instance
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val copy = uiText()
    val connView by remote.coreHost.connectionView.collectAsState()
    val initialVm = remember(remote) { remote.coreHost.snapshotSettingsView() }
    val rawVm by remote.settingsView.collectAsState()
    val vm = if (rawVm != SettingsViewModel.getDefaultInstance()) rawVm else initialVm
    var checking by remember { mutableStateOf(false) }
    var updating by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(Unit) { remote.coreHost.openSettings() }
    LifecycleResumeEffect(Unit) {
        scope.launch {
            val (used, cache, received) = withContext(Dispatchers.IO) {
                Triple(app.attachments.usedBytes(), app.imageEnvelopes.used, app.sharedFiles.usedBytes())
            }
            remote.coreHost.reportLocalStorage(
                loaded = true,
                pendingBytes = used,
                pendingLimitBytes = ImageDiskPolicy.DRAFT_LIMIT,
                cacheBytes = cache,
                cacheLimitBytes = ImageDiskPolicy.DEFAULT_LIMIT,
                receivedBytes = received,
            )
        }
        onPauseOrDispose {}
    }
    val version =
        app.versionName.let { v ->
            val c = app.buildCommit.take(7)
            if (c.isEmpty() || c in v) v else "$v · $c"
        }
    val exitView by remote.coreHost.exitConfirmView.collectAsState()
    GroupedSurface { SettingsScreenContent(
        vm = vm,
        connView = connView,
        serverDisplay = vm.connCheck.serverHost,
        localCacheText = uiText(vm.localStorage.summaryText),
        versionFallback = version,
        updaterEnabled = Updater.enabled(app),
        onBack = nav.back,
        onRecovery = { nav.recovery() },
        onDevices = { nav.devices() },
        onDevice = { nav.device(it) },
        onNotifications = { nav.notifications() },
        onPair = { nav.pair() },
        onPhoneStorage = nav.phoneStorage,
        onTheme = { remote.coreHost.setAppearancePref(it) },
        onRunningSend = { remote.coreHost.setRunningSendPref(it) },
        onOpenUpdate = { updating = true },
        onLicenses = nav.licenses,
        onOpenConnCheck = { checking = true },
        exitConfirmView = exitView,
        onRequestExit = { remote.coreHost.exitRequest(ExitIntentKind.EXIT_INTENT_KIND_LEAVE_ACCOUNT) },
        onConfirmExit = { remote.coreHost.exitConfirm(it) },
    ) }
    if (checking) ConnCheckSheet { checking = false }
    if (updating) UpdateSheet { updating = false }
}

@Composable
internal fun SettingsScreenContent(
    vm: SettingsViewModel,
    connView: ConnectionViewModel = ConnectionViewModel.getDefaultInstance(),
    serverDisplay: String = "",
    localCacheText: String = "",
    versionFallback: String = "",
    updaterEnabled: Boolean = false,
    onBack: () -> Unit = {},
    onRecovery: () -> Unit = {},
    onDevices: () -> Unit = {},
    onDevice: (String) -> Unit = {},
    onNotifications: () -> Unit = {},
    onPair: () -> Unit = {},
    onPhoneStorage: () -> Unit = {},
    onTheme: (ThemePreference) -> Unit = {},
    onRunningSend: (RunningSendPreference) -> Unit = {},
    onOpenUpdate: () -> Unit = {},
    onLicenses: () -> Unit = {},
    onOpenConnCheck: () -> Unit = {},
    exitConfirmView: ExitConfirmView = ExitConfirmView.getDefaultInstance(),
    onRequestExit: () -> Unit = {},
    onConfirmExit: (Boolean) -> Unit = {},
) {
    val copy = uiText()
    val p = pal
    CompositionLocalProvider(LocalOnSoft provides false) {
        Column(
            Modifier.fillMaxSize()
                .background(p.paper)
                .verticalScrollFaded()
                .settingsReadableColumn(),
        ) {
            BackRow(onBack)
            LargeTitle(copy(UiMessages.commonSettings()))
            ConnBanner(connView)
            val recMsg = uiText(vm.recoveryBannerText)
            if (recMsg.isNotEmpty()) {
                Notice(
                    recMsg,
                    Modifier.padding(horizontal = 16.dp, vertical = 6.dp),
                    NoticeTone.WARN,
                    action = if (vm.recoveryPending && vm.isManager) copy(UiMessages.dockHandle()) else null,
                    onAction = if (vm.recoveryPending && vm.isManager) onRecovery else null,
                )
            }
            val unlinkedMsg = uiText(vm.unlinkedBannerText)
            if (vm.unlinked && unlinkedMsg.isNotEmpty()) {
                Notice(
                    unlinkedMsg,
                    Modifier.padding(horizontal = 16.dp, vertical = 6.dp),
                    NoticeTone.WARN,
                )
            }

            // Group 1: 电脑
            MachinesGroup(vm, onDevice = onDevice, onPair = onPair)

            // Group 2: 本机
            SectionLabel(copy(UiMessages.settingsSectionThisDevice()))
            val n = vm.notifications
            val notifSummary = uiText(n.summaryText)
            val notifWarn = n.summaryWarn
            val appearanceOpts = listOf(
                ThemePreference.THEME_PREFERENCE_AUTO to copy(UiMessages.modesAuto()),
                ThemePreference.THEME_PREFERENCE_LIGHT to copy(UiMessages.settingsLight()),
                ThemePreference.THEME_PREFERENCE_DARK to copy(UiMessages.settingsDark()),
            )
            val runningSendOpts = listOf(
                RunningSendPreference.RUNNING_SEND_PREFERENCE_STEER to copy(UiMessages.settingsRunningSendSteer()),
                RunningSendPreference.RUNNING_SEND_PREFERENCE_QUEUE to copy(UiMessages.settingsRunningSendQueue()),
            )
            val runningSendValue = if (vm.runningSendMode == RunningSendPreference.RUNNING_SEND_PREFERENCE_QUEUE) {
                RunningSendPreference.RUNNING_SEND_PREFERENCE_QUEUE
            } else {
                RunningSendPreference.RUNNING_SEND_PREFERENCE_STEER
            }
            Group(
                rows = listOf(
                    {
                        GRow(
                            copy(UiMessages.settingsNotificationsTitle()),
                            notifSummary,
                            valueColor = if (notifWarn) p.orangeInk else null,
                            singleLineValue = true,
                            onClick = onNotifications,
                            chevron = true,
                        )
                    },
                    {
                        GRow(
                            copy(UiMessages.settingsAppearance()),
                            trailing = {
                                SegPick(
                                    appearanceOpts.map { it.second },
                                    appearanceOpts.indexOfFirst { it.first == vm.appearance.theme }.coerceAtLeast(0),
                                ) { i -> onTheme(appearanceOpts[i].first) }
                            },
                        )
                    },
                    {
                        GRow(
                            copy(UiMessages.settingsRunningSend()),
                            trailing = {
                                SegPick(
                                    runningSendOpts.map { it.second },
                                    runningSendOpts.indexOfFirst { it.first == runningSendValue }.coerceAtLeast(0),
                                ) { i -> onRunningSend(runningSendOpts[i].first) }
                            },
                        )
                    },
                    {
                        GRow(
                            copy(UiMessages.settingsLocalCache()),
                            localCacheText,
                            singleLineValue = true,
                            onClick = onPhoneStorage,
                            chevron = true,
                        )
                    },
                ),
            )

            // Group 3: 账户与设备
            SectionLabel(copy(UiMessages.settingsSectionAccountAndDevices()))
            val clientsSummary = uiText(vm.clientsSummaryText)
            Group(
                rows = listOf(
                    {
                        GRow(
                            copy(UiMessages.settingsClientsTitle()),
                            clientsSummary,
                            valueColor = if (vm.clientsSummaryWarn) p.orangeInk else null,
                            singleLineValue = true,
                            onClick = onDevices,
                            chevron = true,
                        )
                    },
                    {
                        GRow(
                            copy(UiMessages.settingsAccountSecurityTitle()),
                            uiText(vm.security.summaryText),
                            valueColor = if (vm.security.recoveryPending) p.orangeInk else null,
                            singleLineValue = true,
                            onClick = onRecovery,
                            chevron = true,
                        )
                    },
                    {
                        GRow(
                            copy(UiMessages.settingsServerAndConnection()),
                            onClick = onOpenConnCheck,
                            trailing = {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                                ) {
                                    if (vm.connCheck.settingsDot != MachineStatusDot.MACHINE_STATUS_DOT_UNSPECIFIED) {
                                        StatusDotView(vm.connCheck.settingsDot, size = 7.dp)
                                    }
                                    if (serverDisplay.isNotEmpty()) {
                                        Text(
                                            serverDisplay,
                                            style = T.s15,
                                            color = p.ink2,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                            modifier = Modifier.widthIn(max = 180.dp),
                                        )
                                    }
                                    Arrow(p.ink3, T.s15)
                                }
                            },
                        )
                    },
                ),
            )

            // Group 4: 关于
            SectionLabel(copy(UiMessages.settingsAbout()))
            val u = vm.update
            val version = u.currentVersion.ifEmpty { versionFallback }
            val updateStatus = if (u.checking || u.hasUpdate) uiText(u.statusText) else ""
            Group(
                rows = listOf(
                    {
                        if (!updaterEnabled) {
                            GRow(copy(UiMessages.settingsVersionLabel()), version, singleLineValue = true)
                        } else {
                            GRow(
                                copy(UiMessages.settingsVersionLabel()),
                                updateStatus.ifEmpty { version },
                                onClick = onOpenUpdate,
                                chevron = true,
                                singleLineValue = true,
                                valueColor = if (updateStatus.isNotEmpty()) p.blue else null,
                            )
                        }
                    },
                    { GRow(copy(UiMessages.settingsOpenSourceLicenses()), onClick = onLicenses, chevron = true) },
                ),
            )

            // Separated danger card
            if (vm.canExitAccount) {
                Group(
                    rows = listOf {
                        AccountExitActionContent(
                            exitView = exitConfirmView,
                            onRequestExit = onRequestExit,
                            onConfirmExit = onConfirmExit,
                        )
                    },
                )
            }
            Spacer(Modifier.height(24.dp))
        }
    }
}
