package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.ClientUpdateView
import io.github.lewin671.remoteagent.data.Settings
import io.github.lewin671.remoteagent.update.UpdateCheck
import io.github.lewin671.remoteagent.update.UpdateState
import io.github.lewin671.remoteagent.update.Updater
import io.github.lewin671.remoteagent.update.release
import kotlinx.coroutines.launch

/** A pending installation may continue only after checking, for the exact release requested. */
internal fun readyForInstall(state: UpdateState, check: UpdateCheck, versionCode: Long): UpdateState.Ready? =
    (state as? UpdateState.Ready)?.takeIf { !check.running && it.release.versionCode == versionCode }

/**
 * 有新版本: one line on the home page while a newer release is known and has not been put off
 * (client-v35). It opens the same sheet as the 版本 row in 设置.
 */
@Composable
fun UpdateNotice(modifier: Modifier = Modifier, onOpen: () -> Unit) {
    val app = RaApp.instanceOrNull() ?: return
    val copy = uiText()
    val remote = LocalRemote.current
    val settingsView by remote.settingsView.collectAsState()
    val settings by app.prefs.settings.collectAsState(Settings())
    val u = settingsView.update
    if (!u.hasUpdate) return
    if (u.availableVersionCode > 0L && u.availableVersionCode <= settings.skippedUpdate) return
    Notice(copy(UiMessages.settingsAndroidNewVersionValue1Available(u.availableVersion)), modifier, action = copy(UiMessages.settingsAndroidUpdate()), onAction = onOpen)
}

/** How handing the download to the system went, when there is something to say about it. */
enum class InstallNote(val message: io.github.lewin671.remoteagent.core.UiMessage, val error: Boolean = false) {
    PERMISSION(UiMessages.settingsAndroidAllowRemoteAgentToInstallAppsInSystemSettingsThen()),
    CANCELLED(UiMessages.settingsAndroidInstallationDidNotFinishYouCanInstallAgain()),
    FAILED(UiMessages.settingsAndroidTheSystemCouldNotInstallThisPackage(), error = true),
    NO_INSTALLER(UiMessages.settingsAndroidCannotOpenTheSystemInstaller(), error = true),
}

/** 版本: the installed version, and the newer release when there is one, with what changed and the one step to take next. */
@Composable
fun UpdateSheet(onClose: () -> Unit) {
    val app = RaApp.instance
    val context = androidx.compose.ui.platform.LocalContext.current
    val remote = app.remote.collectAsState().value
    val settingsView = remote?.settingsView?.collectAsState()?.value
    val update = settingsView?.update ?: ClientUpdateView.getDefaultInstance()
    val state by Updater.state.collectAsState()
    val check by Updater.checking.collectAsState()
    // What to say about the last hand-off to the installer, and the release it was about: another release drops it.
    var note by remember { mutableStateOf<InstallNote?>(null) }
    var noteFor by remember { mutableStateOf(0L) }
    var permissionReturnedFor by remember { mutableStateOf<Long?>(null) }
    val shown = note?.takeIf {
        noteFor == update.availableVersionCode && update.downloadedVersion.isNotEmpty()
    }
    val installer = androidx.activity.compose.rememberLauncherForActivityResult(androidx.activity.result.contract.ActivityResultContracts.StartActivityForResult()) { r ->
        // On success the app is replaced and this never runs; anything else leaves the download ready to try again.
        note = when (r.resultCode) {
            android.app.Activity.RESULT_OK -> null
            android.app.Activity.RESULT_CANCELED -> InstallNote.CANCELLED
            else -> InstallNote.FAILED
        }
    }
    fun open(code: Long, file: java.io.File) {
        val ready = readyForInstall(Updater.state.value, Updater.checking.value, code) ?: return
        if (ready.file != file) return
        noteFor = code
        note = null
        try {
            installer.launch(Updater.installIntent(context, file))
        } catch (e: Exception) {
            note = InstallNote.NO_INSTALLER
        }
    }
    val permission = androidx.activity.compose.rememberLauncherForActivityResult(androidx.activity.result.contract.ActivityResultContracts.StartActivityForResult()) {
        // Defer the hand-off until a foreground check finishes, for the release permission was requested for.
        permissionReturnedFor = noteFor
    }
    androidx.compose.runtime.LaunchedEffect(state, check.running, permissionReturnedFor) {
        val code = permissionReturnedFor ?: return@LaunchedEffect
        if (check.running) return@LaunchedEffect
        permissionReturnedFor = null
        val ready = readyForInstall(Updater.state.value, Updater.checking.value, code) ?: return@LaunchedEffect
        if (Updater.canInstall(context)) open(code, ready.file) else note = InstallNote.PERMISSION
    }

    fun install(code: Long, file: java.io.File) {
        if (Updater.checking.value.running) return
        noteFor = code
        if (Updater.canInstall(context)) return open(code, file)
        note = InstallNote.PERMISSION
        try {
            permission.launch(Updater.permissionIntent(context))
        } catch (e: android.content.ActivityNotFoundException) {
            // Some vendor builds have no page per app; their security settings lead there.
            runCatching { permission.launch(android.content.Intent(android.provider.Settings.ACTION_SECURITY_SETTINGS)) }
        }
    }
    // Closing the sheet takes the request back: the package waits for a tap on 安装.
    androidx.compose.runtime.DisposableEffect(Unit) { onDispose { Updater.installWhenReady = false } }
    // The download asked for from here is in: on to the installer, while this sheet is in front.
    androidx.compose.runtime.LaunchedEffect(state, check.running) {
        val s = state
        if (s is UpdateState.Ready && Updater.installWhenReady && !check.running) {
            Updater.installWhenReady = false
            install(s.release.versionCode, s.file)
        }
    }
    UpdateSheetContent(
        update = update,
        productName = context.getString(io.github.lewin671.remoteagent.R.string.app_name),
        versionFallback = app.versionName,
        releaseNotes = state.release?.notes.orEmpty(),
        installNote = shown,
        onPrimaryAction = {
            if (update.checking || update.downloading) return@UpdateSheetContent
            val s = Updater.state.value
            if (s is UpdateState.Ready) install(s.release.versionCode, s.file) else Updater.download(app)
        },
        onCheck = { if (remote != null) remote.coreHost.checkForUpdates() else Updater.check(app, manual = true) },
        onLater = {
            val code = update.availableVersionCode
            if (code > 0L) app.scope.launch { app.prefs.update { it.copy(skippedUpdate = code) } }
            onClose()
        },
        onClose = onClose,
    )
}

@Composable
internal fun UpdateSheetContent(
    update: ClientUpdateView,
    productName: String,
    versionFallback: String = "",
    releaseNotes: String = "",
    installNote: InstallNote? = null,
    onPrimaryAction: () -> Unit = {},
    onCheck: () -> Unit = {},
    onLater: () -> Unit = {},
    onClose: () -> Unit = {},
) {
    val copy = uiText()
    val p = pal
    val installedVersion = update.currentVersion.ifEmpty { versionFallback }
    val canAct = !update.checking && !update.downloading
    val checkLabel = if (update.checking) copy(UiMessages.settingsAndroidCheckingForUpdates()) else copy(UiMessages.settingsCheckForUpdates())
    Sheet(onClose) {
        if (!update.hasUpdate) {
            SheetHead(copy(UiMessages.settingsAndroidVersion()), copy(UiMessages.commonDone()), onClose)
            Text(listOf(productName, installedVersion).filter { it.isNotEmpty() }.joinToString(" "), style = T.s15, color = p.ink)
            if (!update.checking && update.statusText.isCoreTextNotEmpty()) {
                Text(uiText(update.statusText), style = T.s13, color = p.ink2, modifier = Modifier.padding(top = 6.dp))
            }
            if (update.errorText.isCoreTextNotEmpty()) {
                Text(uiText(update.errorText), style = T.s13, color = p.red, modifier = Modifier.padding(top = 6.dp))
            }
            PillButton(
                checkLabel,
                onCheck,
                Modifier.fillMaxWidth().padding(top = 14.dp),
                enabled = canAct,
            )
            return@Sheet
        }
        SheetHead(copy(UiMessages.settingsAndroidNewVersionValue1(update.availableVersion)), copy(UiMessages.settingsAndroidLater()), onLater)
        Column {
            Text(copy(UiMessages.settingsAndroidCurrentVersionValue1(installedVersion)), style = T.s13, color = p.ink2)
            if (releaseNotes.isNotEmpty()) Text(releaseNotes, style = T.s15, color = p.ink, modifier = Modifier.padding(top = 8.dp))
            if (update.protocolChanged) {
                Notice(copy(UiMessages.settingsAndroidThisReleaseChangesTheProtocolAfterInstallingAlsoUpdateRemote()), Modifier.padding(top = 10.dp), tone = NoticeTone.WARN)
            }
        }
        if (update.downloadErrorText.isCoreTextNotEmpty()) {
            Text(uiText(update.downloadErrorText), style = T.s13, color = p.red, modifier = Modifier.padding(top = 10.dp))
        }
        installNote?.let { Text(copy(it.message), style = T.s13, color = if (it.error) p.red else p.waitInk, modifier = Modifier.padding(top = 10.dp)) }
        PillButton(
            if (installNote == InstallNote.PERMISSION) copy(UiMessages.settingsAndroidAllowInSettings()) else uiText(update.primaryActionLabel),
            onPrimaryAction,
            Modifier.fillMaxWidth().padding(top = 14.dp),
            ButtonKind.INK,
            enabled = canAct,
        )
        Hint(copy(UiMessages.settingsAndroidTheSystemWillConfirmInstallationAfterDownloadingTheFirstTime()))
        when {
            update.errorText.isCoreTextNotEmpty() -> Text(uiText(update.errorText), style = T.s13, color = p.red, modifier = Modifier.padding(top = 6.dp))
            update.checkUpToDate -> Text(copy(UiMessages.settingsAndroidAlreadyOnTheLatestPublishedVersion()), style = T.s13, color = p.ink2, modifier = Modifier.padding(top = 6.dp))
        }
        TextAction(
            checkLabel,
            onCheck,
            Modifier.fillMaxWidth().padding(top = 8.dp),
            style = T.s15b,
            enabled = canAct,
            alignment = Alignment.Center,
        )
    }
}
