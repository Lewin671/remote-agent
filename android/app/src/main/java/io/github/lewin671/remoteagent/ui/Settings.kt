package io.github.lewin671.remoteagent.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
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
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.LifecycleResumeEffect
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.ImageDiskPolicy
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.AppearanceView
import io.github.lewin671.remoteagent.core.proto.ConnectionViewModel
import io.github.lewin671.remoteagent.core.proto.ExitConfirmView
import io.github.lewin671.remoteagent.core.proto.ExitIntentKind
import io.github.lewin671.remoteagent.core.proto.MachineStatusDot
import io.github.lewin671.remoteagent.core.proto.PalettePreference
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
    SettingsScreenContent(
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
        onPalette = { pref ->
            remote.coreHost.setPalettePref(pref)
            scope.launch { app.prefs.setPalette(pref.toPaletteId()) }
        },
        onRunningSend = { remote.coreHost.setRunningSendPref(it) },
        onOpenUpdate = { updating = true },
        onLicenses = nav.licenses,
        onOpenConnCheck = { checking = true },
        exitConfirmView = exitView,
        onRequestExit = { remote.coreHost.exitRequest(ExitIntentKind.EXIT_INTENT_KIND_LEAVE_ACCOUNT) },
        onConfirmExit = { remote.coreHost.exitConfirm(it) },
    )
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
    onPalette: (PalettePreference) -> Unit = {},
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
    val wide = wideWindow()
    val embeddedWide = wide && LocalWallDrawn.current
    BackHandler(enabled = embeddedWide, onBack = onBack)
    CompositionLocalProvider(LocalOnSheet provides false) {
        Column(
            Modifier.fillMaxSize()
                .pageWall(if (wide) WallKind.WIDE else WallKind.HOME)
                .then(if (embeddedWide) Modifier.windowInsetsPadding(WindowInsets.safeDrawing) else Modifier)
                .verticalScrollFaded()
                .settingsReadableColumn(),
        ) {
            if (embeddedWide) {
                Text(
                    copy(UiMessages.commonSettings()),
                    style = ts(28.sp, FontWeight.Bold, 1.25f),
                    color = p.ink,
                    modifier = Modifier.fillMaxWidth().padding(start = 32.dp, end = 32.dp, top = 28.dp, bottom = 4.dp),
                )
            } else {
                BackRow(onBack)
                LargeTitle(copy(UiMessages.commonSettings()))
            }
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
                            valueColor = if (notifWarn) p.waitInk else null,
                            singleLineValue = true,
                            onClick = onNotifications,
                            chevron = true,
                        )
                    },
                    {
                        val items = appearanceOpts.map { it.second }
                        GRowSeg(copy(UiMessages.settingsAppearance()), items) {
                            SegPick(
                                items,
                                appearanceOpts.indexOfFirst { it.first == vm.appearance.theme }.coerceAtLeast(0),
                            ) { i -> onTheme(appearanceOpts[i].first) }
                        }
                    },
                    {
                        PaletteSwatchesRow(
                            appearance = vm.appearance,
                            onPalette = onPalette,
                        )
                    },
                    {
                        val items = runningSendOpts.map { it.second }
                        GRowSeg(copy(UiMessages.settingsRunningSend()), items) {
                            SegPick(
                                items,
                                runningSendOpts.indexOfFirst { it.first == runningSendValue }.coerceAtLeast(0),
                            ) { i -> onRunningSend(runningSendOpts[i].first) }
                        }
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
                            valueColor = if (vm.clientsSummaryWarn) p.waitInk else null,
                            singleLineValue = true,
                            onClick = onDevices,
                            chevron = true,
                        )
                    },
                    {
                        GRow(
                            copy(UiMessages.settingsAccountSecurityTitle()),
                            uiText(vm.security.summaryText),
                            valueColor = if (vm.security.recoveryPending) p.waitInk else null,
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
                                valueColor = if (updateStatus.isNotEmpty()) p.link else null,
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

private data class SwatchChoice(
    val id: PaletteId,
    val pref: PalettePreference,
    val label: String,
    val selected: Boolean,
)

/**
 * Five-palette swatch row (`design.md` §7, `home.html` `.sw` / `.ws .sw`):
 * ordered `深海蓝` (`BLUE`), `青蓝` (`TEAL`), `松绿` (`GREEN`), `石墨` (`GRAY`), `酒红` (`WINE`).
 * Visual dot `28dp` on phones (`22dp` on wide), `>= 48dp` touch target, `2dp` outer `ink` ring
 * separated by `2.5dp` when selected, TalkBack announces localized palette name, and tapping
 * switches the active palette immediately without transition animation.
 */
@Composable
internal fun PaletteSwatchesRow(
    appearance: AppearanceView,
    onPalette: (PalettePreference) -> Unit,
) {
    val copy = uiText()
    val p = pal
    val wide = wideWindow()
    val titleStyle = if (wide) T.s15 else T.s17
    val rowHeight = if (wide) 46.dp else 54.dp
    val rowTitle = if (appearance.hasPaletteRowLabel()) uiText(appearance.paletteRowLabel) else copy(UiMessages.settingsPalette())
    val activeId = if (appearance.palette != PalettePreference.PALETTE_PREFERENCE_UNSPECIFIED) {
        appearance.palette.toPaletteId()
    } else {
        p.id
    }
    val choices = if (appearance.paletteChoicesCount > 0) {
        appearance.paletteChoicesList.map { c ->
            val id = c.palette.toPaletteId()
            SwatchChoice(
                id = id,
                pref = c.palette,
                label = uiText(c.label),
                selected = c.selected || (appearance.palette == PalettePreference.PALETTE_PREFERENCE_UNSPECIFIED && id == activeId),
            )
        }
    } else {
        listOf(
            PaletteId.BLUE to copy(UiMessages.settingsPaletteBlue()),
            PaletteId.TEAL to copy(UiMessages.settingsPaletteTeal()),
            PaletteId.GREEN to copy(UiMessages.settingsPaletteGreen()),
            PaletteId.GRAY to copy(UiMessages.settingsPaletteGray()),
            PaletteId.WINE to copy(UiMessages.settingsPaletteWine()),
        ).map { (id, label) ->
            SwatchChoice(
                id = id,
                pref = toPalettePreference(id),
                label = label,
                selected = id == activeId,
            )
        }
    }

    val dotSize = if (wide) 22.dp else 28.dp
    val ringSize = dotSize + 9.dp // 2.5dp clear gap + 2.0dp stroke on each side
    val touchW = 48.dp
    val touchH = 48.dp
    val endInset = (16.dp - (touchW - dotSize) / 2).coerceAtLeast(0.dp)
    val measurer = rememberTextMeasurer()
    val density = LocalDensity.current
    val labelWidth = remember(rowTitle, density, wide) {
        with(density) { measurer.measure(rowTitle, titleStyle).size.width.toDp() } + 1.dp
    }
    val swatchesWidth = touchW * choices.size
    val gap = 8.dp

    val swatchesRow: @Composable () -> Unit = {
        Row(
            Modifier.selectableGroup(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            for (choice in choices) {
                val swatchTokens = PalettesGenerated.resolve(choice.id, dark = true)
                val brush = remember(choice.id) {
                    Brush.linearGradient(
                        colors = listOf(swatchTokens.swatchA, swatchTokens.swatchB),
                        start = Offset(12f, 0f),
                        end = Offset(88f, 100f),
                    )
                }
                Box(
                    Modifier
                        .size(width = touchW, height = touchH)
                        .scaleClickable(shape = CircleShape, minTouchSize = 48.dp) {
                            onPalette(choice.pref)
                        }
                        .semantics {
                            role = Role.RadioButton
                            selected = choice.selected
                            contentDescription = choice.label
                        }
                        .testTag("palette-swatch-${choice.id.id}"),
                    contentAlignment = Alignment.Center,
                ) {
                    Box(
                        Modifier
                            .size(ringSize)
                            .then(
                                if (choice.selected) Modifier.border(2.dp, p.ink, CircleShape)
                                else Modifier,
                            ),
                        contentAlignment = Alignment.Center,
                    ) {
                        Box(
                            Modifier
                                .size(dotSize)
                                .clip(CircleShape)
                                .background(brush)
                                .border(0.5.dp, Color.White.copy(alpha = 0.40f), CircleShape),
                        )
                    }
                }
            }
        }
    }

    BoxWithConstraints(
        Modifier
            .fillMaxWidth()
            .padding(start = 16.dp, end = endInset),
    ) {
        if (labelWidth + gap + swatchesWidth <= maxWidth) {
            Row(
                Modifier.fillMaxWidth().heightIn(min = rowHeight),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    rowTitle,
                    style = titleStyle,
                    color = p.ink,
                    modifier = Modifier.weight(1f),
                )
                swatchesRow()
            }
        } else {
            Column(
                Modifier.fillMaxWidth().padding(vertical = 10.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Text(rowTitle, style = titleStyle, color = p.ink)
                Row(
                    Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.End,
                ) {
                    swatchesRow()
                }
            }
        }
    }
}
