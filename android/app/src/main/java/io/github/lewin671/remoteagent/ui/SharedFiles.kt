package io.github.lewin671.remoteagent.ui

import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import android.graphics.BlurMaskFilter
import android.graphics.Paint
import android.graphics.RectF
import android.os.Build
import android.widget.Toast
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.drawscope.drawIntoCanvas
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.SessionSharedFileItem
import io.github.lewin671.remoteagent.core.proto.SharedFileCardStatus
import io.github.lewin671.remoteagent.core.proto.SharedFileKind
import io.github.lewin671.remoteagent.core.proto.SharedFileMenuAction
import io.github.lewin671.remoteagent.data.SharedFileManager
import io.github.lewin671.remoteagent.data.isSharedTextFile
import io.github.lewin671.remoteagent.data.readSharedTextFile
import java.io.File
import java.util.Locale
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

internal object SharedFileSpec {
    val CardWidth = 296.dp
    val CardRadius = 22.dp
    val WideCardRadius = 16.dp
    val TileSize = 44.dp
    val TileRadius = 12.dp
    val WideTileRadius = 6.dp
    val PillRadius = 15.dp
    val MenuWidth = 250.dp
    val MenuRadius = 14.dp
    val OverlayGap = 10.dp

    fun cardRadius(wide: Boolean): Dp = if (wide) WideCardRadius else CardRadius
    fun tileRadius(wide: Boolean): Dp = if (wide) WideTileRadius else TileRadius

    val LiftScale = 1.02f
    val MenuRiseDp = 8.dp
    val BlurRadius = 14.dp
    val OverlayMargin = 16.dp

    private fun defaultPalette(dark: Boolean): PaletteTokens = if (dark) PalettesGenerated.blueDark else PalettesGenerated.blueLight

    /** The dim over the whole window: 18% over a real blur, a stronger one where nothing is blurred. */
    fun scrim(dark: Boolean, blurred: Boolean, p: PaletteTokens = defaultPalette(dark)): Color =
        p.scrim.copy(
            alpha = when {
                blurred -> 0.18f
                dark -> 0.50f
                else -> 0.32f
            },
        )

    fun controlFill(dark: Boolean, p: PaletteTokens = defaultPalette(dark)): Color = p.soft
    fun liftSurface(dark: Boolean, p: PaletteTokens = defaultPalette(dark)): Color = p.pop
    fun menuSurface(dark: Boolean, p: PaletteTokens = defaultPalette(dark)): Color = p.pop
    fun menuDestructiveGap(dark: Boolean, p: PaletteTokens = defaultPalette(dark)): Color = p.hair
    fun darkHairline(dark: Boolean, p: PaletteTokens = defaultPalette(dark)): Color? = if (dark) p.hair else null
    fun floatShadowColor(dark: Boolean, p: PaletteTokens = defaultPalette(dark)): Color = p.dropShadow.copy(alpha = if (dark) 0.55f else 0.42f)
}

internal const val SharedFileCardTag = "shared-file-card"
internal const val SharedFileOverlayTag = "shared-file-overlay"
internal const val SharedFileMenuTag = "shared-file-menu"
internal val SharedTileSize = SharedFileSpec.TileSize

internal fun Modifier.sharedFloatingShadow(
    cornerRadius: Dp,
    dark: Boolean,
    alpha: Float = 1f,
    p: PaletteTokens = if (dark) PalettesGenerated.blueDark else PalettesGenerated.blueLight,
): Modifier {
    val base = SharedFileSpec.floatShadowColor(dark, p)
    return outerShadow(
        color = base.copy(alpha = base.alpha * alpha),
        blurRadius = 20.dp,
        offsetY = 18.dp,
        inset = if (dark) 18.dp else 20.dp,
        shape = RoundedCornerShape(cornerRadius),
    )
}

internal data class SharedFileMenuRequest(
    val item: SessionSharedFileItem,
    /** Where the pressed card is on the screen, in pixels; the lifted card is drawn exactly there. */
    val cardBoundsOnScreen: Rect,
    val thumbnail: ImageBitmap?,
    /** Which card on the page was pressed: the same file can be on the page more than once. */
    val token: Any,
)

/** Where a downloaded file opens on Android. */
internal enum class SharedFileOpenRoute { IMAGE_VIEWER, VIDEO_PLAYER, AUDIO_PLAYER, TEXT_VIEWER, PDF_VIEWER, SYSTEM_CHOOSER }

/** Containers Core classifies as video/audio that Android's framework MediaPlayer does not reliably decode. */
private val MediaPlayerUnsupportedVideoMimes = setOf(
    "video/x-msvideo", "video/avi", "video/msvideo", "video/3gpp", "video/3gpp2",
    "video/x-flv", "video/x-ms-wmv", "video/x-ms-asf",
)
private val MediaPlayerUnsupportedVideoContainers = setOf("avi", "3gp", "3g2", "flv", "wmv")
private val MediaPlayerUnsupportedAudioMimes = setOf("audio/opus")
private val MediaPlayerUnsupportedAudioContainers = setOf("opus")

private fun mediaPlayerSupports(displayName: String, mimeType: String, video: Boolean): Boolean {
    val ext = displayName.substringAfterLast('/', displayName).substringAfterLast('\\')
        .trim().substringAfterLast('.', "").lowercase(Locale.ROOT)
    val resolvedMime = mimeType.substringBefore(';').trim().lowercase(Locale.ROOT)
        .ifEmpty {
            if (ext.isEmpty()) ""
            else android.webkit.MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext)?.lowercase(Locale.ROOT).orEmpty()
        }
    return if (video) {
        resolvedMime !in MediaPlayerUnsupportedVideoMimes && ext !in MediaPlayerUnsupportedVideoContainers
    } else {
        resolvedMime !in MediaPlayerUnsupportedAudioMimes && ext !in MediaPlayerUnsupportedAudioContainers
    }
}

internal fun sharedFileOpenRoute(
    displayName: String,
    kind: SharedFileKind = SharedFileKind.SHARED_FILE_KIND_UNSPECIFIED,
    mimeType: String = "",
): SharedFileOpenRoute = when (kind) {
    SharedFileKind.SHARED_FILE_KIND_IMAGE -> SharedFileOpenRoute.IMAGE_VIEWER
    SharedFileKind.SHARED_FILE_KIND_PDF -> SharedFileOpenRoute.PDF_VIEWER
    SharedFileKind.SHARED_FILE_KIND_VIDEO ->
        if (mediaPlayerSupports(displayName, mimeType, video = true)) SharedFileOpenRoute.VIDEO_PLAYER
        else SharedFileOpenRoute.SYSTEM_CHOOSER
    SharedFileKind.SHARED_FILE_KIND_AUDIO ->
        if (mediaPlayerSupports(displayName, mimeType, video = false)) SharedFileOpenRoute.AUDIO_PLAYER
        else SharedFileOpenRoute.SYSTEM_CHOOSER
    else ->
        if (isSharedTextFile(displayName)) SharedFileOpenRoute.TEXT_VIEWER
        else SharedFileOpenRoute.SYSTEM_CHOOSER
}

internal data class SharedFilePreviewTarget(
    val item: SessionSharedFileItem,
    val localFile: File,
)

internal data class SharedFilePlayerTarget(
    val item: SessionSharedFileItem,
    val localFile: File,
    val video: Boolean,
)

internal data class SharedFileTextPreview(
    val item: SessionSharedFileItem,
    val localFile: File,
    val text: String,
)

internal class SharedFileHostState(
    val manager: SharedFileManager,
    val sessionId: String,
) {
    fun startDownload(item: SessionSharedFileItem) {
        manager.startDownload(sessionId, item.fileId, autoOpenIfStaying = true)
    }

    var menuTarget by mutableStateOf<SharedFileMenuRequest?>(null)
    var imagePreview by mutableStateOf<SharedFilePreviewTarget?>(null)
    var pendingTextPreview by mutableStateOf<SharedFilePreviewTarget?>(null)
    var textPreview by mutableStateOf<SharedFileTextPreview?>(null)
    var pdfPreview by mutableStateOf<SharedFilePreviewTarget?>(null)
    var playerTarget by mutableStateOf<SharedFilePlayerTarget?>(null)
    var unopenableTarget by mutableStateOf<SharedFilePreviewTarget?>(null)
    var pendingSaveAction by mutableStateOf<(() -> Unit)?>(null)
    var requestStoragePermission: (() -> Unit)? = null
}

internal val LocalSharedFileHost = compositionLocalOf<SharedFileHostState?> { null }

/**
 * Wraps the chat area so that completed downloads auto-open when on the same session screen,
 * long-press blurs the underlying chat, and in-app viewers or "no app" prompts work cleanly.
 */
@Composable
internal fun SharedFileHost(
    sessionId: String,
    itemsById: Map<String, SessionSharedFileItem> = emptyMap(),
    modifier: Modifier = Modifier,
    manager: SharedFileManager = RaApp.instance.sharedFiles,
    content: @Composable () -> Unit,
) {
    val copy = uiText()
    val context = LocalContext.current
    val view = LocalView.current
    val scope = rememberCoroutineScope()
    val currentItemsById by rememberUpdatedState(itemsById)

    val liveHost = remember(manager, sessionId) {
        SharedFileHostState(manager, sessionId)
    }

    val permLauncher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        val pending = liveHost.pendingSaveAction
        liveHost.pendingSaveAction = null
        if (granted) pending?.invoke()
    }
    liveHost.requestStoragePermission = {
        permLauncher.launch(Manifest.permission.WRITE_EXTERNAL_STORAGE)
    }

    LaunchedEffect(manager, sessionId) {
        manager.completions.collect { comp ->
            if (comp.sessionId != sessionId || comp.deliverOnly) return@collect
            Motion.tap(view)
            view.announceForAccessibility(copy(UiMessages.sharedFileA11YDownloadedAnnounce(name = comp.displayName)))
            if (comp.autoOpen) {
                val localFile = withContext(manager.ioDispatcher) {
                    manager.localFileIfDownloaded(comp.sessionId, comp.fileId, comp.displayName)
                }
                if (localFile != null) {
                    val item = currentItemsById[comp.fileId] ?: SessionSharedFileItem.newBuilder()
                        .setFileId(comp.fileId)
                        .setDisplayName(comp.displayName)
                        .setSizeBytes(comp.sizeBytes)
                        .setKind(comp.kind)
                        .build()
                    openSharedFile(context, item, localFile, liveHost)
                } else {
                    manager.reportLocalMissing(comp.sessionId, comp.fileId)
                }
            }
        }
    }

    fun saveWithPermission(toastMsg: io.github.lewin671.remoteagent.core.UiMessage, save: suspend () -> Result<Unit>) {
        val runSave = {
            scope.launch {
                val result = save()
                val msg = if (result.isSuccess) {
                    copy(toastMsg)
                } else {
                    val reason = result.exceptionOrNull()?.message?.takeIf { it.isNotBlank() }
                        ?: copy(UiMessages.sharedFileReasonUnknown())
                    copy(UiMessages.commonSaveFailed(reason = reason))
                }
                Toast.makeText(context, msg, Toast.LENGTH_SHORT).show()
            }
            Unit
        }
        if (needsStoragePermission(Build.VERSION.SDK_INT) &&
            ContextCompat.checkSelfPermission(context, Manifest.permission.WRITE_EXTERNAL_STORAGE) != PackageManager.PERMISSION_GRANTED
        ) {
            liveHost.pendingSaveAction = runSave
            liveHost.requestStoragePermission?.invoke()
        } else {
            runSave()
        }
    }

    fun dispatchMenuAction(action: SharedFileMenuAction, item: SessionSharedFileItem, localFile: File? = null) {
        val name = item.displayName
        fun withLocal(onFound: (File) -> Unit) {
            scope.launch {
                val found = withContext(manager.ioDispatcher) {
                    localFile?.takeIf { it.isFile }
                        ?: manager.localFileIfDownloaded(sessionId, item.fileId, name)
                }
                if (found != null) onFound(found)
                else manager.reportLocalMissing(sessionId, item.fileId)
            }
        }
        when (action) {
            SharedFileMenuAction.SHARED_FILE_MENU_ACTION_DOWNLOAD,
            SharedFileMenuAction.SHARED_FILE_MENU_ACTION_RESUME,
            SharedFileMenuAction.SHARED_FILE_MENU_ACTION_RETRY -> liveHost.startDownload(item)
            SharedFileMenuAction.SHARED_FILE_MENU_ACTION_PAUSE -> manager.pause(sessionId, item.fileId)
            SharedFileMenuAction.SHARED_FILE_MENU_ACTION_CANCEL_DOWNLOAD -> manager.cancel(sessionId, item.fileId)
            SharedFileMenuAction.SHARED_FILE_MENU_ACTION_SAVE_TO_ALBUM -> withLocal { local ->
                saveWithPermission(UiMessages.sharedFileToastSavedToAlbum()) { manager.saveToAlbum(local, item.kind, name) }
            }
            SharedFileMenuAction.SHARED_FILE_MENU_ACTION_SAVE -> withLocal { local ->
                saveWithPermission(UiMessages.sharedFileToastSavedToDownloads()) { manager.saveToDownloads(local, name) }
            }
            SharedFileMenuAction.SHARED_FILE_MENU_ACTION_SHARE -> withLocal { local ->
                manager.shareFile(context, local, name)
            }
            SharedFileMenuAction.SHARED_FILE_MENU_ACTION_OPEN_WITH -> withLocal { local ->
                if (!manager.openExternal(context, local, name)) {
                    liveHost.unopenableTarget = SharedFilePreviewTarget(item, local)
                }
            }
            SharedFileMenuAction.SHARED_FILE_MENU_ACTION_DELETE_LOCAL -> manager.deleteLocal(sessionId, item.fileId)
            else -> Unit
        }
    }

    CompositionLocalProvider(LocalSharedFileHost provides liveHost) {
        Box(modifier) {
            content()

            liveHost.menuTarget?.let { target ->
                val freshItem = itemsById[target.item.fileId] ?: target.item
                if (!freshItem.hasContextMenu()) {
                    liveHost.menuTarget = null
                } else {
                    SharedFileContextMenuOverlay(
                        request = target.copy(item = freshItem),
                        onDismiss = { liveHost.menuTarget = null },
                        onAction = { dispatchMenuAction(it, freshItem) },
                        onDisabledAction = { reason ->
                            if (reason.isNotEmpty()) Toast.makeText(context, reason, Toast.LENGTH_SHORT).show()
                        },
                    )
                }
            }
        }
    }

    LaunchedEffect(liveHost.pendingTextPreview) {
        val pending = liveHost.pendingTextPreview ?: return@LaunchedEffect
        val text = withContext(manager.ioDispatcher) { readSharedTextFile(pending.localFile) }
        val name = pending.item.displayName
        if (text != null) {
            liveHost.textPreview = SharedFileTextPreview(pending.item, pending.localFile, text)
        } else if (!manager.openExternal(context, pending.localFile, name)) {
            liveHost.unopenableTarget = pending
        }
        liveHost.pendingTextPreview = null
    }

    liveHost.textPreview?.let { preview ->
        SharedFileTextViewerDialog(
            fileName = preview.item.displayName,
            nameHead = preview.item.nameHead,
            nameTail = preview.item.nameTail,
            text = preview.text,
            menuItems = viewerMenuItems(preview.item),
            onDismiss = { liveHost.textPreview = null },
            onAction = { dispatchMenuAction(it, preview.item, preview.localFile) },
        )
    }

    liveHost.pdfPreview?.let { preview ->
        val name = preview.item.displayName
        SharedFilePdfViewer(
            fileName = name,
            nameHead = preview.item.nameHead,
            nameTail = preview.item.nameTail,
            localFile = preview.localFile,
            menuItems = viewerMenuItems(preview.item),
            onDismiss = { liveHost.pdfPreview = null },
            onUnsupported = {
                liveHost.pdfPreview = null
                if (!manager.openExternal(context, preview.localFile, name)) {
                    liveHost.unopenableTarget = preview
                }
            },
            onAction = { dispatchMenuAction(it, preview.item, preview.localFile) },
        )
    }

    liveHost.imagePreview?.let { preview ->
        val name = preview.item.displayName
        SharedFileImageViewerDialog(
            item = preview.item,
            localFile = preview.localFile,
            ioDispatcher = manager.ioDispatcher,
            onDismiss = { liveHost.imagePreview = null },
            onSave = {
                saveWithPermission(UiMessages.sharedFileToastSavedToAlbum()) {
                    manager.saveToAlbum(preview.localFile, SharedFileKind.SHARED_FILE_KIND_IMAGE, name)
                }
            },
            onShare = { manager.shareFile(context, preview.localFile, name) },
        )
    }

    liveHost.playerTarget?.let { target ->
        SharedMediaPlayerDialog(
            item = target.item,
            localFile = target.localFile,
            video = target.video,
            onDismiss = { liveHost.playerTarget = null },
            onAction = { dispatchMenuAction(it, target.item, target.localFile) },
            onDurationKnown = { dur ->
                manager.reportDurationProbed(sessionId, target.item.fileId, dur)
            },
        )
    }

    liveHost.unopenableTarget?.let { target ->
        val name = target.item.displayName
        Alert(
            title = name,
            text = copy(UiMessages.sharedFileOpenNoApp()),
            confirm = copy(UiMessages.sharedFileActionSaveToPhone()),
            onDismiss = { liveHost.unopenableTarget = null },
            onConfirm = {
                liveHost.unopenableTarget = null
                saveWithPermission(UiMessages.sharedFileToastSavedToDownloads()) {
                    manager.saveToDownloads(target.localFile, name)
                }
            },
        )
    }
}

internal fun SessionSharedFileItem.hasContextMenu(): Boolean =
    menuItemsCount > 0 || displayPath.isNotEmpty() || (hasSourceCaption() && sourceCaption.isCoreTextNotEmpty())

internal fun openSharedFile(
    context: Context,
    item: SessionSharedFileItem,
    localFile: File,
    host: SharedFileHostState?,
) {
    val name = item.displayName
    when (val route = sharedFileOpenRoute(name, item.kind, item.webPreviewMime)) {
        SharedFileOpenRoute.PDF_VIEWER -> host?.pdfPreview = SharedFilePreviewTarget(item, localFile)
        SharedFileOpenRoute.TEXT_VIEWER -> host?.pendingTextPreview = SharedFilePreviewTarget(item, localFile)
        SharedFileOpenRoute.IMAGE_VIEWER -> host?.imagePreview = SharedFilePreviewTarget(item, localFile)
        SharedFileOpenRoute.VIDEO_PLAYER, SharedFileOpenRoute.AUDIO_PLAYER ->
            host?.playerTarget = SharedFilePlayerTarget(item, localFile, route == SharedFileOpenRoute.VIDEO_PLAYER)
        SharedFileOpenRoute.SYSTEM_CHOOSER -> {
            val opened = host?.manager?.openExternal(context, localFile, name) ?: false
            if (!opened) {
                host?.unopenableTarget = SharedFilePreviewTarget(item, localFile)
            }
        }
    }
}
