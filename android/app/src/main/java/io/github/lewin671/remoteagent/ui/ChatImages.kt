package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.core.UiMessages
import android.graphics.BitmapFactory
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.constrainWidth
import androidx.compose.ui.unit.constrainHeight
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.OutboxAttachmentSummary
import io.github.lewin671.remoteagent.core.proto.SessionImageSyncState
import io.github.lewin671.remoteagent.core.proto.SessionImageView
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/** Account-scoped LRU cache for decoded chat image previews (cleared via [AccountMemory.clear]). */
internal object PreviewBitmapCache {
    private const val MAX_ENTRIES = 64
    private val lock = Any()
    private val cache = object : LinkedHashMap<String, ImageBitmap>(MAX_ENTRIES, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<String, ImageBitmap>?): Boolean =
            size > MAX_ENTRIES
    }

    fun get(key: String): ImageBitmap? = synchronized(lock) { cache[key] }

    fun put(key: String, bitmap: ImageBitmap) {
        synchronized(lock) { cache[key] = bitmap }
    }

    fun clear() {
        synchronized(lock) { cache.clear() }
    }
}

/** The preview embedded in an image view, decoded once; null without one or when it does not decode. */
@Composable
fun rememberPreview(image: SessionImageView): ImageBitmap? =
    rememberPreviewBytes(image.imageId.ifEmpty { image.displayName }, image.preview)

@Composable
fun rememberPreviewBytes(key: String, preview: ByteString): ImageBitmap? {
    if (preview.isEmpty) return null
    val cacheKey = remember(key, preview) { "$key:${preview.size()}:${preview.hashCode()}" }
    val cached = remember(cacheKey) { PreviewBitmapCache.get(cacheKey) }
    val decoded by produceState<ImageBitmap?>(initialValue = cached, key1 = cacheKey) {
        if (value != null) return@produceState
        val bmp = withContext(Dispatchers.Default) {
            val b = preview.toByteArray()
            if (b.isEmpty()) null else runCatching { BitmapFactory.decodeByteArray(b, 0, b.size)?.asImageBitmap() }.getOrNull()
        }
        if (bmp != null) PreviewBitmapCache.put(cacheKey, bmp)
        value = bmp
    }
    return decoded
}

private fun clampedAspect(image: SessionImageView): Float =
    (if (image.clampedAspectRatio > 0.0) image.clampedAspectRatio
    else if (image.aspectRatio > 0.0) image.aspectRatio
    else 4.0 / 3.0).toFloat().coerceIn(0.4f, 2.5f)

internal data class ImageRowGeometry(val widths: List<Int>, val height: Int, val gap: Int)

/** Match iOS ThumbStrip: shrink the whole row uniformly to its proposed width. */
internal fun imageRowGeometry(aspects: List<Float>, available: Int, height: Int, maxWidth: Int, spacing: Int): ImageRowGeometry {
    val gap = if (aspects.size > 1) minOf(spacing, available / (aspects.size - 1)) else 0
    val ideal = aspects.map { minOf(maxWidth.toFloat(), height * it) }
    val total = ideal.sum()
    val room = (available - gap * (aspects.size - 1).coerceAtLeast(0)).coerceAtLeast(0)
    val scale = if (total > 0) minOf(1f, room / total) else 1f
    return ImageRowGeometry(ideal.map { (it * scale).toInt().coerceAtLeast(0) }, (height * scale).toInt().coerceAtLeast(0), gap)
}

/**
 * A message's or tool's images: previews at their own proportions, four to
 * a row at most, the rest folded into +N. The corner number is the CLI's
 * [Image #N], so it matches the text and the terminal. A tap opens the
 * viewer at that image.
 */
@Composable
fun ImageRow(images: List<SessionImageView>, onOpen: (Int) -> Unit, modifier: Modifier = Modifier, height: Int = 88) {
    if (images.isEmpty()) return
    val shown = images.take(4)
    ThumbStrip(shown.map(::clampedAspect), modifier, height) {
        shown.forEachIndexed { i, img ->
            Thumb(img, Modifier, if (i == 3) (images.size - 4).coerceAtLeast(0) else 0) { onOpen(i) }
        }
    }
}

/** The images of a message on its way, from this device's copies: the row the chat will show once the CLI has it. */
@Composable
internal fun PendingImageRow(
    images: List<OutboxAttachmentSummary>,
    modifier: Modifier = Modifier,
    loader: suspend (thumbRef: String, preparedRef: String) -> ImageBitmap?,
) {
    val said = uiText(UiMessages.imageCount(count = images.size))
    val shown = images.take(4)
    ThumbStrip(shown.map { it.clampedAspectRatio.toFloat() }, modifier.semantics(mergeDescendants = true) { contentDescription = said }) {
        shown.forEachIndexed { i, img ->
            Box(Modifier.clip(Radii.R14).background(pal.soft)) {
                DraftImageThumb(img.thumbRef, "", loader = loader)
                if (i == 3 && images.size > 4) MoreImages(images.size - 4)
            }
        }
    }
}

/** Thumbnails [aspects] wide for their height, in one row that shrinks as one where it does not fit. */
@Composable
private fun ThumbStrip(aspects: List<Float>, modifier: Modifier, height: Int = 88, content: @Composable () -> Unit) {
    Layout(content, modifier) { children, constraints ->
        val geometry = imageRowGeometry(aspects, constraints.maxWidth, height.dp.roundToPx(), 180.dp.roundToPx(), 6.dp.roundToPx())
        val placed = children.mapIndexed { i, child -> child.measure(Constraints.fixed(geometry.widths[i], geometry.height)) }
        layout(constraints.constrainWidth(geometry.widths.sum() + geometry.gap * (aspects.size - 1)), constraints.constrainHeight(geometry.height)) {
            var x = 0
            for (child in placed) { child.placeRelative(x, 0); x += child.width + geometry.gap }
        }
    }
}

/** Over the last image of a row that has more. */
@Composable
private fun MoreImages(count: Int) {
    Box(Modifier.fillMaxSize().background(Color.Black.copy(alpha = 0.53f)), contentAlignment = Alignment.Center) {
        Text("+$count", color = Color.White, style = T.s17b)
    }
}

@Composable
fun Thumb(image: SessionImageView, modifier: Modifier, more: Int = 0, onClick: () -> Unit) {
    val copy = uiText()
    val p = pal
    val bmp = rememberPreview(image)
    val label = image.displayName.ifEmpty { copy(UiMessages.imageTitle()) }
    Box(modifier.clip(Radii.R14).background(p.soft).clickable(onClick = onClick)) {
        if (bmp != null) Image(bmp, label, Modifier.fillMaxSize(), contentScale = ContentScale.Crop)
        else Column(Modifier.fillMaxSize().padding(6.dp), verticalArrangement = Arrangement.Center, horizontalAlignment = Alignment.CenterHorizontally) {
            // Not even a preview: the file name is all there is.
            Text(if (image.syncState == SessionImageSyncState.SESSION_IMAGE_SYNC_STATE_NAME_ONLY) copy(UiMessages.imageUnsynced()) else copy(UiMessages.imageAndroidNoPreview()), style = T.s12, color = p.ink2)
            if (image.displayName.isNotEmpty()) Text(image.displayName, style = T.s12, color = p.ink3, maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
        val badgeBg = Color.Black.copy(alpha = 0.60f)
        if (image.cliIndex > 0) Text(
            image.cliIndex.toString(),
            Modifier.align(Alignment.TopStart).padding(4.dp).background(badgeBg, RoundedCornerShape(6.dp)).padding(horizontal = 5.dp),
            color = Color.White, style = T.s12b,
        )
        if (image.syncState == SessionImageSyncState.SESSION_IMAGE_SYNC_STATE_PREVIEW_ONLY && more == 0) Text(
            copy(UiMessages.imagePreviewOnly()),
            Modifier.align(Alignment.BottomStart).padding(4.dp).background(badgeBg, RoundedCornerShape(6.dp)).padding(horizontal = 5.dp),
            color = Color.White, style = T.s12b,
        )
        if (more > 0) MoreImages(more)
    }
}

/** A generated image: its own card across the chat, with the prompt the CLI rewrote behind 提示词. */
@Composable
fun GeneratedCard(
    rowKey: String,
    images: List<SessionImageView>,
    prompt: String,
    sourceLabel: String = "",
    onOpen: (Int) -> Unit,
) {
    val copy = uiText()
    val p = pal
    var open by rememberSaveable(rowKey) { mutableStateOf(false) }
    Column(Modifier.padding(horizontal = ChatSide, vertical = 8.dp).fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        images.forEachIndexed { i, img ->
            val bmp = rememberPreview(img)
            // A picture taller than the screen would push the chat away.
            Box(Modifier.heightIn(max = 420.dp).aspectRatio(clampedAspect(img)).clip(Radii.R14).background(p.soft).clickable { onOpen(i) }) {
                if (bmp != null) Image(bmp, copy(UiMessages.imageGenerated()), Modifier.fillMaxSize(), contentScale = ContentScale.Fit)
                else Text(copy(UiMessages.imageAndroidNoPreview()), Modifier.align(Alignment.Center), style = T.s15, color = p.ink2)
            }
        }
        Row(verticalAlignment = Alignment.CenterVertically) {
            val r = images.firstOrNull()
            val caption = listOf(sourceLabel, r?.sizeText.orEmpty()).filter { it.isNotEmpty() }.joinToString(" · ")
            Text(caption, Modifier.weight(1f), style = T.s13, color = p.ink2)
            if (prompt.isNotEmpty()) Box(Modifier.tap { open = !open }) { ArrowText(copy(UiMessages.imagePrompt()), p.link, T.s13, down = !open, up = open) }
        }
        if (open) Text(prompt, style = T.s15, color = p.ink2)
    }
}
