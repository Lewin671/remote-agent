package io.github.lewin671.remoteagent.ui

import android.content.Context
import android.content.Intent
import android.graphics.BitmapFactory
import android.os.Build
import android.provider.MediaStore
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.Orientation
import androidx.compose.foundation.gestures.draggable
import androidx.compose.foundation.gestures.rememberDraggableState
import androidx.compose.foundation.gestures.rememberTransformableState
import androidx.compose.foundation.gestures.transformable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.content.FileProvider
import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.MessageText
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.messageText
import io.github.lewin671.remoteagent.core.proto.ConnState as CoreConnState
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import io.github.lewin671.remoteagent.core.proto.SessionViewerImageView
import io.github.lewin671.remoteagent.proto.ImageFormat
import java.io.File
import java.util.concurrent.atomic.AtomicBoolean
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/** Where a display copy stands while the viewer shows an image. */
sealed interface Big {
    data object Loading : Big

    class Ready(
        val bitmap: ImageBitmap,
        val format: ImageFormat,
    ) : Big

    data class Note(val text: MessageText, val canRetry: Boolean) : Big
}

/**
 * The image viewer: every image of the session projected by Core (`timeline.viewerImages` +
 * `imageViewer`), paged from the tapped anchor. Pinch to zoom, swipe down or back to close;
 * save and share hand the picture to the system.
 */
@Composable
fun ImageViewer(sid: String, seq: Long, index: Int) {
    val copy = uiText()
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val closed = remember(remote, sid, seq, index) { AtomicBoolean(false) }
    val closeCoreOnly = remember(remote, sid, closed) {
        {
            if (closed.compareAndSet(false, true)) {
                remote.closeSessionImageViewer(sid)
            }
        }
    }
    val closeAndBack = remember(closeCoreOnly, nav) {
        {
            closeCoreOnly()
            nav.back()
        }
    }

    LaunchedEffect(remote, sid) { remote.openSession(sid) }
    LaunchedEffect(remote, sid, seq, index) {
        remote.openSessionImageViewer(sid, seq = seq, imageIndex = index)
    }
    DisposableEffect(remote, sid, closeCoreOnly) {
        onDispose { closeCoreOnly() }
    }

    val vm by remember(remote, sid) { remote.watchSession(sid) }.collectAsState(
        initial = remember(sid) { remote.currentSessionView(sid) ?: SessionViewModel.getDefaultInstance() },
    )
    val all = vm.timeline.viewerImagesList
    val viewer = vm.imageViewer

    val start = remember(all.size, viewer.open, viewer.currentIndex, seq, index) {
        when {
            all.isEmpty() -> 0
            viewer.open -> viewer.currentIndex.coerceIn(0, all.lastIndex)
            else -> all.indexOfFirst { it.seq == seq && it.eventImageIndex == index }
                .takeIf { it >= 0 }
                ?: all.indexOfFirst { it.seq == seq }.takeIf { it >= 0 }?.let { (it + index).coerceIn(0, all.lastIndex) }
                ?: 0
        }
    }

    val emptyNote = if (viewer.hasEmptyText()) uiText(viewer.emptyText) else copy(UiMessages.commonLoading())

    fun previewFor(page: Int): ByteString =
        if (viewer.open) viewer.previewsList.firstOrNull { it.viewerIndex == page }?.preview ?: ByteString.EMPTY
        else ByteString.EMPTY

    var loadedRev by remember(sid) { mutableIntStateOf(0) }

    PagedImageViewer(
        count = all.size,
        start = start,
        onClose = closeAndBack,
        empty = emptyNote,
        syncedPage = if (viewer.open && all.isNotEmpty()) viewer.currentIndex.coerceIn(0, all.lastIndex) else null,
        onPageSettled = { page ->
            if (page != viewer.currentIndex) {
                remote.navigateSessionImageViewer(sid, setIndex = true, index = page)
            }
        },
        positionLabel = { page ->
            all.getOrNull(page)?.takeIf { it.hasPositionText() }?.let { uiText(it.positionText) }.orEmpty()
        },
        picture = { page ->
            val cur = all[page]
            ViewerPage(
                remote = remote,
                sid = sid,
                img = cur,
                previewBytes = previewFor(page),
                online = vm.header.connState == CoreConnState.CONN_STATE_CONNECTED,
                onLoaded = { loadedRev++ },
            )
        },
        info = { page ->
            val dp = pal.darkTokens
            val cur = all[page]
            val from = if (cur.hasSourceLabel()) uiText(cur.sourceLabel) else ""
            if (from.isNotEmpty()) {
                Text(from, color = Color.White, style = T.s13b, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            val path = cur.displayPath.ifEmpty { cur.displayName }
            if (path.isNotEmpty()) {
                Text(
                    path,
                    color = dp.ink,
                    style = T.s13,
                    fontFamily = MonoFamily,
                    maxLines = 1,
                    overflow = TextOverflow.MiddleEllipsis,
                )
            }
            val meta = if (cur.hasMetaText()) uiText(cur.metaText) else ""
            if (meta.isNotEmpty()) {
                Text(meta, color = dp.ink2, style = T.s13)
            }
            ViewerActions(remote, sid, cur, previewFor(page), loadedRev)
        },
    )
}

/** The same full-screen paging/close controls for message and draft images. */
@Composable
internal fun PagedImageViewer(
    count: Int,
    start: Int,
    onClose: () -> Unit,
    empty: String = uiText(UiMessages.imageViewerEmpty()),
    syncedPage: Int? = null,
    onPageSettled: ((Int) -> Unit)? = null,
    positionLabel: (@Composable (Int) -> String)? = null,
    picture: @Composable (Int) -> Unit,
    info: @Composable (Int) -> Unit,
) {
    OnDarkPaletteScope {
    val dp = pal
    BackHandler { onClose() }
    Box(Modifier.fillMaxSize().background(Color.Black)) {
        if (count == 0) {
            Text(empty, Modifier.align(Alignment.Center), color = dp.ink)
            return@Box
        }
        val pager = rememberPagerState(initialPage = start.coerceIn(0, count - 1)) { count }
        LaunchedEffect(syncedPage, count) {
            val target = syncedPage?.coerceIn(0, count - 1) ?: return@LaunchedEffect
            if (!pager.isScrollInProgress && pager.currentPage != target) {
                pager.scrollToPage(target)
            }
        }
        val currentOnPageSettled by rememberUpdatedState(onPageSettled)
        if (onPageSettled != null) {
            LaunchedEffect(pager) {
                snapshotFlow { pager.settledPage }
                    .distinctUntilChanged()
                    .collect { settled -> currentOnPageSettled?.invoke(settled) }
            }
        }
        var drag by remember { mutableFloatStateOf(0f) }
        HorizontalPager(
            pager,
            Modifier.fillMaxSize()
                .graphicsLayer { translationY = drag }
                .draggable(
                    rememberDraggableState { drag = (drag + it).coerceAtLeast(0f) },
                    Orientation.Vertical,
                    onDragStopped = { if (drag > 300f) onClose() else drag = 0f },
                ),
        ) { page ->
            picture(page)
        }
        val current = pager.currentPage.coerceAtMost(count - 1)
        Row(Modifier.fillMaxWidth().padding(8.dp), verticalAlignment = Alignment.CenterVertically) {
            GlassButton(Lucide.X, uiText(UiMessages.commonClose()), onClose, dark = true)
            Spacer(Modifier.width(12.dp))
            val posLabel = positionLabel?.invoke(current).orEmpty()
            if (posLabel.isNotEmpty()) {
                Text(
                    posLabel,
                    color = dp.ink,
                    style = T.s15b,
                )
            }
        }
        Column(
            Modifier.align(Alignment.BottomCenter)
                .fillMaxWidth()
                .background(dp.pop.copy(alpha = 0.84f))
                .padding(horizontal = 16.dp, vertical = 10.dp),
        ) {
            info(current)
        }
    }
    }
}

/**
 * Images decrypted while the viewer is open, by session and image, so paging back does not fetch
 * again. Stores bounded display bitmaps only; original bytes are read on demand when saving/sharing.
 */
internal val ViewerImages = AccountCache<Big.Ready>(4)

internal const val VIEWER_MAX_LONG_SIDE = 2048
internal const val VIEWER_MAX_PIXELS = 4_194_304L

internal fun viewerSampleSize(
    width: Int,
    height: Int,
    maxLongSide: Int = VIEWER_MAX_LONG_SIDE,
    maxPixels: Long = VIEWER_MAX_PIXELS,
): Int {
    if (width <= 0 || height <= 0) return 1
    var sample = 1
    while (maxOf(width, height) / sample > maxLongSide ||
        (width.toLong() / sample) * (height.toLong() / sample) > maxPixels
    ) {
        sample *= 2
    }
    return sample
}

internal fun decodeBoundedViewerBitmap(
    bytes: ByteArray,
    maxLongSide: Int = VIEWER_MAX_LONG_SIDE,
    maxPixels: Long = VIEWER_MAX_PIXELS,
): android.graphics.Bitmap? {
    if (bytes.isEmpty()) return null
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
    if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
    val sample = viewerSampleSize(bounds.outWidth, bounds.outHeight, maxLongSide, maxPixels)
    return BitmapFactory.decodeByteArray(
        bytes,
        0,
        bytes.size,
        BitmapFactory.Options().apply { inSampleSize = sample },
    )
}

@Composable
private fun ViewerPage(
    remote: Remote,
    sid: String,
    img: SessionViewerImageView,
    previewBytes: ByteString,
    online: Boolean,
    onLoaded: () -> Unit,
) {
    val copy = uiText()
    val previewKey = img.imageId.ifEmpty { img.seq.toString() + ":" + img.eventImageIndex }
    val preview = rememberPreviewBytes(previewKey, previewBytes)
    val unsyncedCopy = if (img.hasUnsyncedNote()) uiText(img.unsyncedNote) else ""
    var big by remember(img.imageId, img.hasDisplayCopy, img.seq, img.eventImageIndex) { mutableStateOf<Big>(Big.Loading) }
    var attempt by remember { mutableIntStateOf(0) }
    LaunchedEffect(img.imageId, img.hasDisplayCopy, unsyncedCopy, attempt, online) {
        val loaded = load(remote, sid, img, unsyncedCopy, online)
        big = loaded
        if (loaded is Big.Ready) onLoaded()
    }
    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
        val b = big
        val bmp = (b as? Big.Ready)?.bitmap ?: preview
        val label = img.displayName.ifEmpty { img.displayPath.ifEmpty { copy(UiMessages.imageTitle()) } }
        if (bmp != null) ViewerBitmap(bmp, label)
        else Text(label, color = Color.White)
        if (b == Big.Loading) {
            Spinner(Color.White, Modifier.align(Alignment.Center), size = 32.dp, stroke = 3.dp)
        }
        val renderedNote = if (b is Big.Note) uiText(b.text) else ""
        if (b is Big.Note && renderedNote.isNotEmpty()) {
            Text(
                renderedNote,
                Modifier.align(Alignment.TopCenter)
                    .padding(top = 72.dp)
                    .background(pal.darkTokens.pop.copy(alpha = 0.86f), Radii.Pill)
                    .clickable(enabled = b.canRetry) { attempt++ }
                    .padding(horizontal = 16.dp, vertical = 10.dp),
                color = Color.White,
                style = T.s15,
            )
        }
    }
}

@Composable
internal fun ViewerBitmap(bitmap: ImageBitmap, label: String) {
    var scale by remember(bitmap) { mutableFloatStateOf(1f) }
    var offset by remember(bitmap) { mutableStateOf(androidx.compose.ui.geometry.Offset.Zero) }
    val zoom = rememberTransformableState { z, pan, _ ->
        scale = (scale * z).coerceIn(1f, 6f)
        offset = if (scale == 1f) androidx.compose.ui.geometry.Offset.Zero else offset + pan
    }
    Image(
        bitmap,
        label,
        Modifier.fillMaxSize().transformable(zoom, canPan = { scale > 1f }).graphicsLayer {
            scaleX = scale
            scaleY = scale
            translationX = offset.x
            translationY = offset.y
        },
        contentScale = ContentScale.Fit,
    )
}

private suspend fun load(
    remote: Remote,
    sid: String,
    img: SessionViewerImageView,
    unsyncedCopy: String,
    online: Boolean,
): Big {
    val cacheKey = "$sid/${img.imageId}"
    if (!img.hasDisplayCopy || img.imageId.isEmpty()) return Big.Note(unsyncedCopy.messageText(), canRetry = false)
    ViewerImages.get(remote, cacheKey)?.let { return it }
    return try {
        when (val r = remote.image(sid, img.imageId)) {
            is Remote.ImageResult.Loaded -> {
                val bytes = r.data.toByteArray()
                val bmp = withContext(Dispatchers.Default) {
                    decodeBoundedViewerBitmap(bytes)
                } ?: return Big.Note(
                    MessageText.Computed { resolve ->
                        resolve(UiMessages.imageVerifyFailedReason(reason = resolve(UiMessages.imageAndroidCannotDecodeImage())))
                    },
                    canRetry = false,
                )
                Big.Ready(bmp.asImageBitmap(), r.format).also {
                    ViewerImages.put(remote, cacheKey, it)
                }
            }
            is Remote.ImageResult.Unavailable -> Big.Note(r.note, r.canRetry)
        }
    } catch (e: kotlin.coroutines.cancellation.CancellationException) {
        throw e
    } catch (e: Exception) {
        val reported = runCatching {
            remote.reportImageFetchFailure(sid, img.imageId, online, displayError(e))
        }.getOrNull() ?: return Big.Loading
        Big.Note(reported.note, reported.canRetry)
    }
}

/**
 * 保存 and 分享: the display copy (or the preview when that is all there is) leaves the app here, by
 * the user's choice.
 */
@Composable
private fun ViewerActions(
    remote: Remote,
    sid: String,
    img: SessionViewerImageView,
    previewBytes: ByteString,
    loadedRev: Int,
) {
    val copy = uiText()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var msg by remember(img.imageId) { mutableStateOf("") }
    val mime = img.mimeType.ifEmpty { "image/jpeg" }
    val downloadName = img.downloadName

    suspend fun loadBytes(): ByteArray? {
        if (img.hasDisplayCopy && img.imageId.isNotEmpty()) {
            val loaded = runCatching { remote.image(sid, img.imageId) }.getOrNull()
            if (loaded is Remote.ImageResult.Loaded) {
                val raw = loaded.data.toByteArray()
                if (raw.isNotEmpty()) return raw
            }
        }
        val p = previewBytes.toByteArray()
        return if (p.isEmpty()) null else p
    }
    val hasBytes = remember(loadedRev, sid, img.imageId, previewBytes) {
        ViewerImages.get(remote, "$sid/${img.imageId}") != null || !previewBytes.isEmpty
    }
    val canLeave = img.canSaveOrShare && hasBytes
    val darkLink = pal.darkTokens.link
    val actionColor = if (canLeave) darkLink else darkLink.copy(alpha = 0.4f)

    fun doSave() {
        scope.launch {
            val data = loadBytes() ?: return@launch
            msg = try {
                withContext(Dispatchers.IO) {
                    save(context, data, mime, downloadName)
                }
                copy(UiMessages.imageAndroidSaved())
            } catch (e: Exception) {
                copy(UiMessages.projectsAndroidSaveFailed(reason = displayError(e)))
            }
        }
    }

    val askStorage = androidx.activity.compose.rememberLauncherForActivityResult(
        androidx.activity.result.contract.ActivityResultContracts.RequestPermission(),
    ) { ok ->
        if (ok) doSave() else msg = copy(UiMessages.imageAndroidSavePermission())
    }

    Row(
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        TextButton(
            enabled = canLeave,
            onClick = {
                if (
                    needsStoragePermission(Build.VERSION.SDK_INT) &&
                    androidx.core.content.ContextCompat.checkSelfPermission(
                        context,
                        android.Manifest.permission.WRITE_EXTERNAL_STORAGE,
                    ) != android.content.pm.PackageManager.PERMISSION_GRANTED
                ) {
                    askStorage.launch(android.Manifest.permission.WRITE_EXTERNAL_STORAGE)
                } else {
                    doSave()
                }
            },
        ) {
            Text(copy(UiMessages.commonSave()), style = T.s15b, color = actionColor)
        }
        TextButton(
            enabled = canLeave,
            onClick = {
                scope.launch {
                    val data = loadBytes() ?: return@launch
                    try {
                        val uri = withContext(Dispatchers.IO) { shareFile(context, data, downloadName) }
                        context.startActivity(
                            Intent.createChooser(
                                Intent(Intent.ACTION_SEND)
                                    .setType(mime)
                                    .putExtra(Intent.EXTRA_STREAM, uri)
                                    .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION),
                                copy(UiMessages.imageAndroidShareTitle()),
                            ),
                        )
                    } catch (e: Exception) {
                        msg = copy(UiMessages.imageShareFailed(reason = displayError(e)))
                    }
                }
            },
        ) {
            Text(copy(UiMessages.imageShare()), style = T.s15b, color = actionColor)
        }
        if (msg.isNotEmpty()) {
            Text(msg, color = Color.White, style = T.s13)
        }
    }
}

private fun save(
    context: Context,
    data: ByteArray,
    mime: String,
    downloadName: String,
    copy: io.github.lewin671.remoteagent.core.MessageResolver = ::sessionText,
) {
    val dot = downloadName.lastIndexOf('.')
    val displayName = if (dot > 0 && dot < downloadName.length - 1) {
        "${downloadName.substring(0, dot)}-${System.currentTimeMillis()}${downloadName.substring(dot)}"
    } else {
        "$downloadName-${System.currentTimeMillis()}"
    }
    io.github.lewin671.remoteagent.data.writeMediaStoreEntry(
        context = context,
        collection = MediaStore.Images.Media.EXTERNAL_CONTENT_URI,
        relativePath = "Pictures/remote-agent",
        displayName = displayName,
        mimeType = mime,
        errorFactory = { IllegalStateException(copy(UiMessages.imageAndroidPhotoLibraryIsNotWritable())) },
    ) { it.write(data) }
}

/** A file for the share sheet; shared files are deleted when the app starts again. */
private fun shareFile(context: Context, data: ByteArray, downloadName: String): android.net.Uri {
    val dir = File(File(context.cacheDir, SHARED_DIR), System.currentTimeMillis().toString()).apply { mkdirs() }
    val safeName = File(downloadName).name.ifEmpty { "image.bin" }
    val f = File(dir, safeName)
    f.writeBytes(data)
    return FileProvider.getUriForFile(context, context.packageName + ".files", f)
}

const val SHARED_DIR = "shared"

/** Saving to the gallery asks for the storage permission before Android 10 only. */
fun needsStoragePermission(sdk: Int): Boolean = sdk < 29
