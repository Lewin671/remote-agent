package io.github.lewin671.remoteagent.ui

import android.graphics.BitmapFactory
import android.graphics.ImageDecoder
import android.os.Build
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.SessionSharedFileItem
import java.io.File
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

internal fun viewerTargetSize(
    width: Int,
    height: Int,
    maxLongSide: Int = VIEWER_MAX_LONG_SIDE,
    maxPixels: Long = VIEWER_MAX_PIXELS,
): Pair<Int, Int>? {
    if (width <= 0 || height <= 0) return null
    var (tw, th) = io.github.lewin671.remoteagent.core.fitLongSide(width, height, maxLongSide)
    val pixels = tw.toLong() * th.toLong()
    if (pixels > maxPixels) {
        val scale = kotlin.math.sqrt(maxPixels.toDouble() / pixels.toDouble())
        tw = maxOf(1, (tw * scale).toInt())
        th = maxOf(1, (th * scale).toInt())
    }
    return tw to th
}

internal fun decodeSharedFileViewerBitmap(
    localFile: File,
    maxLongSide: Int = VIEWER_MAX_LONG_SIDE,
    maxPixels: Long = VIEWER_MAX_PIXELS,
    sdkInt: Int = Build.VERSION.SDK_INT,
): android.graphics.Bitmap? {
    return if (sdkInt >= Build.VERSION_CODES.P) {
        ImageDecoder.decodeBitmap(ImageDecoder.createSource(localFile)) { decoder, info, _ ->
            val w = info.size.width
            val h = info.size.height
            viewerTargetSize(w, h, maxLongSide, maxPixels)?.let { (tw, th) ->
                if (tw != w || th != h) {
                    decoder.setTargetSize(tw, th)
                }
            }
        }
    } else {
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeFile(localFile.absolutePath, bounds)
        if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
        val sample = viewerSampleSize(bounds.outWidth, bounds.outHeight, maxLongSide, maxPixels)
        BitmapFactory.decodeFile(
            localFile.absolutePath,
            BitmapFactory.Options().apply { inSampleSize = sample },
        )
    }
}

@Composable
internal fun SharedFileImageViewerDialog(
    item: SessionSharedFileItem,
    localFile: File,
    ioDispatcher: CoroutineDispatcher = Dispatchers.IO,
    onDismiss: () -> Unit,
    onSave: () -> Unit,
    onShare: () -> Unit,
) {
    val copy = uiText()
    val name = item.displayName
    val sizeLabel = if (item.hasSizeText()) uiText(item.sizeText) else ""
    val bitmap by produceState<ImageBitmap?>(null, localFile.absolutePath) {
        value = withContext(ioDispatcher) {
            runCatching { decodeSharedFileViewerBitmap(localFile)?.asImageBitmap() }.getOrNull()
        }
    }

    Dialog(onDismissRequest = onDismiss, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        PagedImageViewer(
            count = 1,
            start = 0,
            onClose = onDismiss,
            picture = {
                Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                    bitmap?.let { ViewerBitmap(it, name) }
                }
            },
            info = {
                Text(name, color = Color.White, style = T.s15b)
                if (sizeLabel.isNotEmpty()) Text(sizeLabel, color = Color.White.copy(alpha = 0.8f), style = T.s13)
                val actionLink = pal.darkTokens.link
                Row {
                    TextButton(onClick = onSave) {
                        Text(copy(UiMessages.sharedFileMenuSaveToAlbum()), color = actionLink)
                    }
                    TextButton(onClick = onShare) {
                        Text(copy(UiMessages.sharedFileMenuShare()), color = actionLink)
                    }
                }
            },
        )
    }
}
