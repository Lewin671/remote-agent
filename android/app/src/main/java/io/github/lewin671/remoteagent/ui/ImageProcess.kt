package io.github.lewin671.remoteagent.ui

import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.ImageDecoder
import android.graphics.Matrix
import android.net.Uri
import android.os.Build
import io.github.lewin671.remoteagent.core.LOCAL_BLOB_REF_PREFIX
import io.github.lewin671.remoteagent.core.MAX_DECODE_PIXELS
import io.github.lewin671.remoteagent.core.decodeSample
import io.github.lewin671.remoteagent.core.detectFormat
import io.github.lewin671.remoteagent.core.fitLongSide
import io.github.lewin671.remoteagent.core.orientationOf
import io.github.lewin671.remoteagent.core.proto.AttachmentIOErrorKind
import io.github.lewin671.remoteagent.core.stripOriginal
import io.github.lewin671.remoteagent.proto.ImageFormat
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.FileInputStream
import java.io.FileNotFoundException
import java.io.IOException

/** An image prepared on the phone: no metadata, upright, encoded per Core's effect parameters. */
class PreparedImageBytes(
    val bytes: ByteArray,
    val format: ImageFormat,
    val width: Int,
    val height: Int,
)

/** Structured preparation failure mapped directly to Core's [AttachmentIOErrorKind]. */
class PrepareImageException(
    val kind: AttachmentIOErrorKind,
    val isReadingSource: Boolean = false,
    val detail: String = "",
    cause: Throwable? = null,
) : Exception(detail.ifEmpty { kind.name }, cause)

/** Core-supplied image preparation policy from `AttachmentPrepareImageEffect`. */
data class ImagePrepareParams(
    val original: Boolean,
    val maxOriginalBytes: Long,
    val maxDimensionPx: Int,
    val maxCompressedBytes: Long,
    val maxSourceReadBytes: Long,
    val jpegQualities: List<Int>,
    val shrinkPercent: Int,
    val minDimensionPx: Int,
    val transparentJpegFallback: Boolean,
    val originalReencodeJpegQuality: Int,
)

/** Reads the raw source bytes up to [readLimitBytes], reporting structured I/O errors. */
private fun readSourceBytes(
    context: Context,
    sourceRef: String,
    readLimitBytes: Long,
    original: Boolean,
    readLocalBlob: (String) -> ByteArray?,
): ByteArray {
    if (sourceRef.isEmpty()) {
        throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING, isReadingSource = true, detail = "empty_source_ref")
    }
    if (sourceRef.startsWith(LOCAL_BLOB_REF_PREFIX)) {
        val blob = readLocalBlob(sourceRef)
            ?: throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING, isReadingSource = true, detail = "missing_blob")
        if (readLimitBytes > 0L && blob.size > readLimitBytes) {
            throw PrepareImageException(
                if (original) AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_ORIGINAL_TOO_LARGE
                else AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DIMENSIONS,
                detail = "source_exceeds_read_limit",
            )
        }
        return blob
    }
    val uri = Uri.parse(sourceRef)
    val stream = try {
        if (uri.scheme == "file" && uri.path != null) {
            FileInputStream(File(uri.path!!))
        } else {
            context.contentResolver.openInputStream(uri)
        }
    } catch (e: FileNotFoundException) {
        throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING, isReadingSource = true, detail = e.message.orEmpty(), cause = e)
    } catch (e: SecurityException) {
        throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING, isReadingSource = true, detail = e.message.orEmpty(), cause = e)
    } catch (e: IOException) {
        throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DECODE, isReadingSource = true, detail = e.message.orEmpty(), cause = e)
    } ?: throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING, isReadingSource = true, detail = "null_input_stream")

    val out = ByteArrayOutputStream()
    try {
        stream.use { input ->
            val buf = ByteArray(64 * 1024)
            var total = 0L
            while (true) {
                val n = input.read(buf)
                if (n < 0) break
                total += n
                if (readLimitBytes > 0L && total > readLimitBytes) {
                    throw PrepareImageException(
                        if (original) AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_ORIGINAL_TOO_LARGE
                        else AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DIMENSIONS,
                        detail = "source_exceeds_read_limit",
                    )
                }
                out.write(buf, 0, n)
            }
        }
    } catch (e: PrepareImageException) {
        throw e
    } catch (e: SecurityException) {
        throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING, isReadingSource = true, detail = e.message.orEmpty(), cause = e)
    } catch (e: IOException) {
        throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DECODE, isReadingSource = true, detail = e.message.orEmpty(), cause = e)
    }
    return out.toByteArray()
}

/** An orientation (1 to 8) as the matrix that turns a stored picture upright. */
private fun orientationMatrix(o: Int): Matrix = Matrix().apply {
    when (o) {
        2 -> postScale(-1f, 1f)
        3 -> postRotate(180f)
        4 -> postScale(1f, -1f)
        5 -> { postRotate(90f); postScale(-1f, 1f) }
        6 -> postRotate(90f)
        7 -> { postRotate(270f); postScale(-1f, 1f) }
        8 -> postRotate(270f)
    }
}

/**
 * Pixels this process may decode at once: the fixed cap, and a share of
 * the heap that leaves room for the rotated copy and the encoded bytes.
 */
private fun pixelBudget(): Long = minOf(MAX_DECODE_PIXELS, Runtime.getRuntime().maxMemory() / 4 / 4)

private fun decodeUpright(data: ByteArray, maxLong: Int): Bitmap {
    val budget = pixelBudget()
    val fmt = detectFormat(data)
    if (fmt == null) {
        if (Build.VERSION.SDK_INT < 28) {
            throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DECODE, detail = "unsupported_image_format")
        }
        return try {
            ImageDecoder.decodeBitmap(ImageDecoder.createSource(java.nio.ByteBuffer.wrap(data))) { d, info, _ ->
                d.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
                if (info.size.width <= 0 || info.size.height <= 0) {
                    throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DIMENSIONS, detail = "zero_dimensions")
                }
                val sample = decodeSample(info.size.width, info.size.height, maxLong, budget)
                val (w, h) = if (maxLong > 0) fitLongSide(info.size.width, info.size.height, maxLong) else info.size.width to info.size.height
                val (bw, bh) = if (w.toLong() * h > budget) (info.size.width / sample) to (info.size.height / sample) else w to h
                if (bw != info.size.width || bh != info.size.height) d.setTargetSize(bw, bh)
            }
        } catch (e: PrepareImageException) {
            throw e
        } catch (e: Throwable) {
            throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DECODE, detail = e.message.orEmpty(), cause = e)
        }
    }
    val o = orientationOf(data)
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeByteArray(data, 0, data.size, bounds)
    if (bounds.outWidth <= 0 || bounds.outHeight <= 0) {
        throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DECODE, detail = "cannot_decode_bounds")
    }
    val sample = decodeSample(bounds.outWidth, bounds.outHeight, maxLong, budget)
    var bmp = BitmapFactory.decodeByteArray(data, 0, data.size, BitmapFactory.Options().apply { inSampleSize = sample })
        ?: throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DECODE, detail = "cannot_decode_bitmap")
    if (maxLong > 0) {
        val (w, h) = fitLongSide(bmp.width, bmp.height, maxLong)
        if (w != bmp.width) bmp = Bitmap.createScaledBitmap(bmp, w, h, true).also { if (it !== bmp) bmp.recycle() }
    }
    if (o != 1) {
        bmp = Bitmap.createBitmap(bmp, 0, 0, bmp.width, bmp.height, orientationMatrix(o), true).also { if (it !== bmp) bmp.recycle() }
    }
    return bmp
}

/** One image is prepared at a time: several full-size decodes at once could run out of memory. */
private val preparingLock = Any()

/**
 * Whether any pixel is not fully opaque. The decoder's `hasAlpha()` only reflects the file's
 * channel layout, so an alpha-channel PNG with every pixel opaque would be kept as a (larger) PNG;
 * after that cheap check, the pixels are read back row by row (one `IntArray` row at a time).
 */
private fun hasTransparentPixel(b: Bitmap): Boolean {
    if (!b.hasAlpha()) return false
    val row = IntArray(b.width)
    for (y in 0 until b.height) {
        b.getPixels(row, 0, b.width, 0, y, b.width, 1)
        for (p in row) if ((p ushr 24) != 0xFF) return true
    }
    return false
}

/** A copy of [src] with its transparent pixels flattened onto white, for JPEG, which has no alpha. */
private fun flattenOnWhite(src: Bitmap): Bitmap {
    val out = Bitmap.createBitmap(src.width, src.height, Bitmap.Config.ARGB_8888)
    Canvas(out).apply {
        drawColor(Color.WHITE)
        drawBitmap(src, 0f, 0f, null)
    }
    return out
}

private fun encodeBitmap(b: Bitmap, png: Boolean, quality: Int): ByteArray =
    ByteArrayOutputStream().also { b.compress(if (png) Bitmap.CompressFormat.PNG else Bitmap.CompressFormat.JPEG, quality, it) }.toByteArray()

/**
 * Prepares an image strictly according to Core's `AttachmentPrepareImageEffect` parameters
 * ([params]). Never hardcodes budgets, quality ladders, shrink steps, or minimum dimensions.
 */
fun prepareImageFromSource(
    context: Context,
    sourceRef: String,
    params: ImagePrepareParams,
    readLocalBlob: (String) -> ByteArray? = { null },
): PreparedImageBytes = prepareImageObserved(context, sourceRef, params, readLocalBlob, null)

/** [prepareImageFromSource] that reports every encode attempt; the observer is for tests only. */
internal fun prepareImageObserved(
    context: Context,
    sourceRef: String,
    params: ImagePrepareParams,
    readLocalBlob: (String) -> ByteArray?,
    onCompressAttempt: ((width: Int, height: Int, quality: Int, png: Boolean) -> Unit)?,
): PreparedImageBytes = synchronized(preparingLock) {
    try {
        val data = readSourceBytes(context, sourceRef, params.maxSourceReadBytes, params.original, readLocalBlob)
        if (params.original) {
            val stripped = try {
                stripOriginal(data)
            } catch (e: Throwable) {
                throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DECODE, detail = e.message.orEmpty(), cause = e)
            }
            if (stripped != null) {
                if (stripped.size > params.maxOriginalBytes) {
                    throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_ORIGINAL_TOO_LARGE, detail = "original_exceeds_limit")
                }
                val b = BitmapFactory.Options().apply { inJustDecodeBounds = true }
                BitmapFactory.decodeByteArray(stripped, 0, stripped.size, b)
                val fmt = detectFormat(stripped)
                    ?: throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DECODE, detail = "unknown_stripped_format")
                return@synchronized PreparedImageBytes(stripped, fmt, b.outWidth, b.outHeight)
            }
            val turned = detectFormat(data) != null
            val bmp = decodeUpright(data, maxLong = 0)
            val reencodeQuality = if (turned) 100 else params.originalReencodeJpegQuality.coerceIn(1, 100)
            val (out, png, w, h) = try {
                val hasAlpha = hasTransparentPixel(bmp)
                val encoded = encodeBitmap(bmp, hasAlpha, reencodeQuality)
                Quadruple(encoded, hasAlpha, bmp.width, bmp.height)
            } finally {
                if (!bmp.isRecycled) bmp.recycle()
            }
            if (out.size > params.maxOriginalBytes) {
                throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_ORIGINAL_TOO_LARGE, detail = "original_exceeds_limit")
            }
            return@synchronized PreparedImageBytes(
                out,
                if (png) ImageFormat.IMAGE_FORMAT_PNG else ImageFormat.IMAGE_FORMAT_JPEG,
                w,
                h,
            )
        }

        var bmp = decodeUpright(data, maxLong = params.maxDimensionPx)
        try {
            val png = hasTransparentPixel(bmp)
            val qualities = params.jpegQualities.ifEmpty { listOf(85) }.map { it.coerceIn(1, 100) }
            val lowestQuality = qualities.last()
            val minDim = params.minDimensionPx.coerceAtLeast(1)
            val shrinkPct = if (params.shrinkPercent in 1..99) params.shrinkPercent else 80
            val initW = bmp.width
            val initH = bmp.height

            // Phase 1: try the quality ladder once at the initial scaled size (PNG skips quality loop).
            if (png) {
                onCompressAttempt?.invoke(bmp.width, bmp.height, 100, true)
                val out = encodeBitmap(bmp, true, 100)
                if (out.size <= params.maxCompressedBytes) {
                    return@synchronized PreparedImageBytes(out, ImageFormat.IMAGE_FORMAT_PNG, bmp.width, bmp.height)
                }
            } else {
                for (q in qualities) {
                    onCompressAttempt?.invoke(bmp.width, bmp.height, q, false)
                    val out = encodeBitmap(bmp, false, q)
                    if (out.size <= params.maxCompressedBytes) {
                        return@synchronized PreparedImageBytes(out, ImageFormat.IMAGE_FORMAT_JPEG, bmp.width, bmp.height)
                    }
                }
            }

            // Phase 2: shrink at fixed lowest quality (or PNG) down to minDimensionPx.
            var longSide = maxOf(bmp.width, bmp.height)
            while (longSide > minDim) {
                var nextLong = maxOf(minDim, (longSide * shrinkPct) / 100)
                if (nextLong >= longSide) nextLong = longSide - 1
                val (nextW, nextH) = if (initW >= initH) {
                    nextLong to kotlin.math.round(initH.toDouble() * nextLong / initW).toInt().coerceAtLeast(1)
                } else {
                    kotlin.math.round(initW.toDouble() * nextLong / initH).toInt().coerceAtLeast(1) to nextLong
                }
                val scaled = Bitmap.createScaledBitmap(bmp, nextW, nextH, true)
                if (scaled !== bmp) bmp.recycle()
                bmp = scaled
                longSide = maxOf(bmp.width, bmp.height)
                onCompressAttempt?.invoke(bmp.width, bmp.height, if (png) 100 else lowestQuality, png)
                val out = encodeBitmap(bmp, png, lowestQuality)
                if (out.size <= params.maxCompressedBytes) {
                    return@synchronized PreparedImageBytes(
                        out,
                        if (png) ImageFormat.IMAGE_FORMAT_PNG else ImageFormat.IMAGE_FORMAT_JPEG,
                        bmp.width,
                        bmp.height,
                    )
                }
            }
            // Real transparency that no PNG size within the floor could fit: JPEG on white, whole ladder at this size.
            if (png && params.transparentJpegFallback) {
                val flat = flattenOnWhite(bmp)
                try {
                    for (q in qualities) {
                        onCompressAttempt?.invoke(flat.width, flat.height, q, false)
                        val out = encodeBitmap(flat, false, q)
                        if (out.size <= params.maxCompressedBytes) {
                            return@synchronized PreparedImageBytes(out, ImageFormat.IMAGE_FORMAT_JPEG, flat.width, flat.height)
                        }
                    }
                } finally {
                    flat.recycle()
                }
            }
            throw PrepareImageException(
                AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_COMPRESSED_TOO_LARGE,
                detail = "compressed_exceeds_limit",
            )
        } finally {
            if (!bmp.isRecycled) bmp.recycle()
        }
    } catch (e: PrepareImageException) {
        throw e
    } catch (e: OutOfMemoryError) {
        throw PrepareImageException(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DIMENSIONS, detail = "out_of_memory", cause = e)
    }
}

private data class Quadruple<A, B, C, D>(val first: A, val second: B, val third: C, val fourth: D)

/**
 * Encodes a compact JPEG preview thumbnail from already-prepared image bytes, honoring Core's
 * [maxDimensionPx], [jpegQuality], and [skipBytes] parameters with exact long-side scaling.
 */
fun encodeThumbnailBytes(
    preparedBytes: ByteArray,
    maxDimensionPx: Int,
    jpegQuality: Int,
    skipBytes: Long,
): ByteArray? = runCatching {
    if (skipBytes > 0L && preparedBytes.size.toLong() <= skipBytes) {
        return preparedBytes
    }
    if (maxDimensionPx <= 0) return preparedBytes
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeByteArray(preparedBytes, 0, preparedBytes.size, bounds)
    if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
    if (maxOf(bounds.outWidth, bounds.outHeight) <= maxDimensionPx) {
        return preparedBytes
    }
    var sample = 1
    while (maxOf(bounds.outWidth, bounds.outHeight) / (sample * 2) >= maxDimensionPx) sample *= 2
    var bmp = BitmapFactory.decodeByteArray(
        preparedBytes,
        0,
        preparedBytes.size,
        BitmapFactory.Options().apply { inSampleSize = sample },
    ) ?: return null
    try {
        val (w, h) = fitLongSide(bmp.width, bmp.height, maxDimensionPx)
        if (w != bmp.width || h != bmp.height) {
            val scaled = Bitmap.createScaledBitmap(bmp, w, h, true)
            if (scaled !== bmp) bmp.recycle()
            bmp = scaled
        }
        val q = jpegQuality.coerceIn(1, 100)
        val encoded = ByteArrayOutputStream().also { bmp.compress(Bitmap.CompressFormat.JPEG, q, it) }.toByteArray()
        if (encoded.isNotEmpty() && encoded.size < preparedBytes.size) encoded else preparedBytes
    } finally {
        if (!bmp.isRecycled) bmp.recycle()
    }
}.getOrNull()
