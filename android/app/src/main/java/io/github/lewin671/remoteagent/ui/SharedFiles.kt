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
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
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
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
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
    val CardRadius = 20.dp
    val TileSize = 44.dp
    val TileRadius = 11.dp
    val PillRadius = 15.dp
    val MenuWidth = 250.dp
    val MenuRadius = 14.dp
    val OverlayGap = 10.dp

    val LiftScale = 1.02f
    val MenuRiseDp = 8.dp
    val BlurRadius = 14.dp
    val OverlayMargin = 16.dp

    /** The dim over the whole window: 18% over a real blur, a stronger one where nothing is blurred. */
    fun scrim(dark: Boolean, blurred: Boolean): Color = when {
        blurred -> Color(0x2E000000)
        dark -> Color(0x80000000)
        else -> Color(0x52000000)
    }

    fun controlFill(dark: Boolean): Color = if (dark) Color(0x57787880) else Color(0x2E787880)
    fun liftSurface(dark: Boolean): Color = if (dark) Color(0xFF1C1C1E) else Color.White
    fun menuSurface(dark: Boolean): Color = if (dark) Color(0xFF28282A) else Color(0xFFF6F6F8)
    fun menuDestructiveGap(dark: Boolean): Color = if (dark) Color(0x38787880) else Color(0x1A787880)
    fun darkHairline(dark: Boolean): Color? = if (dark) Color(0x1AFFFFFF) else null
    fun floatShadowColor(dark: Boolean): Color = Color.Black.copy(alpha = if (dark) 0.60f else 0.22f)
}

internal const val SharedFileCardTag = "shared-file-card"
internal const val SharedFileOverlayTag = "shared-file-overlay"
internal const val SharedFileMenuTag = "shared-file-menu"
internal val SharedTileSize = SharedFileSpec.TileSize

internal fun Modifier.sharedFloatingShadow(
    cornerRadius: Dp,
    dark: Boolean,
    alpha: Float = 1f,
): Modifier = drawBehind {
    val radiusPx = cornerRadius.toPx()
    val blurPx = 28.dp.toPx()
    val offsetYPx = 14.dp.toPx()
    val base = SharedFileSpec.floatShadowColor(dark)
    val shadowColor = base.copy(alpha = base.alpha * alpha).toArgb()
    drawIntoCanvas { canvas ->
        val paint = Paint().apply {
            isAntiAlias = true
            color = shadowColor
            maskFilter = BlurMaskFilter(blurPx, BlurMaskFilter.Blur.NORMAL)
        }
        canvas.nativeCanvas.drawRoundRect(
            RectF(0f, offsetYPx, size.width, size.height + offsetYPx),
            radiusPx,
            radiusPx,
            paint,
        )
    }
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

    val lifecycle = LocalLifecycleOwner.current.lifecycle
    DisposableEffect(manager, sessionId, lifecycle) {
        val token = Any()
        if (lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED)) {
            manager.enterVisibleSession(token, sessionId)
        }
        val observer = LifecycleEventObserver { _, event ->
            when (event) {
                Lifecycle.Event.ON_RESUME -> manager.enterVisibleSession(token, sessionId)
                Lifecycle.Event.ON_PAUSE -> manager.leaveVisibleSession(token)
                else -> Unit
            }
        }
        lifecycle.addObserver(observer)
        onDispose {
            lifecycle.removeObserver(observer)
            manager.leaveVisibleSession(token)
        }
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

    CompositionLocalProvider(LocalSharedFileHost provides liveHost) {
        Box(modifier) {
            content()

            liveHost.menuTarget?.let { target ->
                val freshItem = itemsById[target.item.fileId] ?: target.item
                val localFile = if (freshItem.status == SharedFileCardStatus.SHARED_FILE_CARD_STATUS_DOWNLOADED) {
                    manager.localFileIfDownloaded(sessionId, freshItem.fileId, freshItem.displayName)
                } else {
                    null
                }
                if (freshItem.status == SharedFileCardStatus.SHARED_FILE_CARD_STATUS_CLEANED || freshItem.menuItemsCount == 0) {
                    liveHost.menuTarget = null
                } else {
                    SharedFileContextMenuOverlay(
                        request = target.copy(item = freshItem),
                        onDismiss = { liveHost.menuTarget = null },
                        onAction = { action ->
                            handleMenuAction(
                                action = action,
                                item = freshItem,
                                localFile = localFile,
                                sessionId = sessionId,
                                manager = manager,
                                context = context,
                                host = liveHost,
                                scope = scope,
                                copy = copy,
                            )
                        },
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
        val name = preview.item.displayName
        SharedFileTextViewerDialog(
            fileName = name,
            nameHead = preview.item.nameHead,
            nameTail = preview.item.nameTail,
            text = preview.text,
            menuItems = viewerMenuItems(preview.item),
            onDismiss = { liveHost.textPreview = null },
            onAction = { action ->
                handleMenuAction(action, preview.item, preview.localFile, sessionId, manager, context, liveHost, scope, copy)
            },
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
            onAction = { action ->
                handleMenuAction(action, preview.item, preview.localFile, sessionId, manager, context, liveHost, scope, copy)
            },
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
                runWithStoragePermission(context, liveHost) {
                    scope.launch {
                        val res = manager.saveToAlbum(preview.localFile, SharedFileKind.SHARED_FILE_KIND_IMAGE, name)
                        if (res.isSuccess) {
                            Toast.makeText(context, copy(UiMessages.sharedFileToastSavedToAlbum()), Toast.LENGTH_SHORT).show()
                        }
                    }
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
            onAction = { action ->
                handleMenuAction(
                    action = action,
                    item = target.item,
                    localFile = target.localFile,
                    sessionId = sessionId,
                    manager = manager,
                    context = context,
                    host = liveHost,
                    scope = scope,
                    copy = copy,
                )
            },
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
                runWithStoragePermission(context, liveHost) {
                    scope.launch {
                        val res = manager.saveToDownloads(target.localFile, name)
                        if (res.isSuccess) {
                            Toast.makeText(context, copy(UiMessages.sharedFileToastSavedToDownloads()), Toast.LENGTH_SHORT).show()
                        }
                    }
                }
            },
        )
    }
}

private fun runWithStoragePermission(
    context: Context,
    host: SharedFileHostState,
    action: () -> Unit,
) {
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q &&
        ContextCompat.checkSelfPermission(context, Manifest.permission.WRITE_EXTERNAL_STORAGE) != PackageManager.PERMISSION_GRANTED
    ) {
        host.pendingSaveAction = action
        host.requestStoragePermission?.invoke()
    } else {
        action()
    }
}

private fun handleMenuAction(
    action: SharedFileMenuAction,
    item: SessionSharedFileItem,
    localFile: File?,
    sessionId: String,
    manager: SharedFileManager,
    context: Context,
    host: SharedFileHostState,
    scope: kotlinx.coroutines.CoroutineScope,
    copy: (io.github.lewin671.remoteagent.core.UiMessage) -> String,
) {
    val name = item.displayName
    fun resolveLocalOrReportMissing(): File? {
        val found = localFile?.takeIf { it.isFile }
            ?: manager.localFileIfDownloaded(sessionId, item.fileId, name)
        if (found == null) {
            manager.reportLocalMissing(sessionId, item.fileId)
        }
        return found
    }
    when (action) {
        SharedFileMenuAction.SHARED_FILE_MENU_ACTION_DOWNLOAD,
        SharedFileMenuAction.SHARED_FILE_MENU_ACTION_RESUME,
        SharedFileMenuAction.SHARED_FILE_MENU_ACTION_RETRY -> host.startDownload(item)
        SharedFileMenuAction.SHARED_FILE_MENU_ACTION_PAUSE -> manager.pause(sessionId, item.fileId)
        SharedFileMenuAction.SHARED_FILE_MENU_ACTION_CANCEL_DOWNLOAD -> manager.cancel(sessionId, item.fileId)
        SharedFileMenuAction.SHARED_FILE_MENU_ACTION_SAVE_TO_ALBUM -> {
            val local = resolveLocalOrReportMissing() ?: return
            runWithStoragePermission(context, host) {
                scope.launch {
                    val res = manager.saveToAlbum(local, item.kind, name)
                    if (res.isSuccess) {
                        Toast.makeText(context, copy(UiMessages.sharedFileToastSavedToAlbum()), Toast.LENGTH_SHORT).show()
                    }
                }
            }
        }
        SharedFileMenuAction.SHARED_FILE_MENU_ACTION_SAVE -> {
            val local = resolveLocalOrReportMissing() ?: return
            runWithStoragePermission(context, host) {
                scope.launch {
                    val res = manager.saveToDownloads(local, name)
                    if (res.isSuccess) {
                        Toast.makeText(context, copy(UiMessages.sharedFileToastSavedToDownloads()), Toast.LENGTH_SHORT).show()
                    }
                }
            }
        }
        SharedFileMenuAction.SHARED_FILE_MENU_ACTION_SHARE -> {
            val local = resolveLocalOrReportMissing() ?: return
            manager.shareFile(context, local, name)
        }
        SharedFileMenuAction.SHARED_FILE_MENU_ACTION_OPEN_WITH -> {
            val local = resolveLocalOrReportMissing() ?: return
            if (!manager.openExternal(context, local, name)) {
                host.unopenableTarget = SharedFilePreviewTarget(item, local)
            }
        }
        SharedFileMenuAction.SHARED_FILE_MENU_ACTION_DELETE_LOCAL -> manager.deleteLocal(sessionId, item.fileId)
        else -> Unit
    }
}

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
