package io.github.lewin671.remoteagent.ui

import android.app.Application
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.Text
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipeLeft
import androidx.compose.ui.test.swipeRight
import io.github.lewin671.remoteagent.data.ThemeMode
import java.io.ByteArrayOutputStream
import java.io.DataOutputStream
import java.io.File
import java.nio.file.Files
import java.util.zip.CRC32
import java.util.zip.Deflater
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class, qualifiers = "w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class ViewerUiTest {
    @get:Rule
    val ui = createComposeRule()

    @Test
    fun pagedImageViewerUsesLatestOnPageSettledWhenSwipingBackToZero() {
        var currentIndex by mutableIntStateOf(0)
        val reported = mutableListOf<Int>()

        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                CompositionLocalProvider(LocalMessageLocale provides "zh-CN") {
                    PagedImageViewer(
                        count = 2,
                        start = 0,
                        onClose = {},
                        syncedPage = currentIndex,
                        onPageSettled = { page ->
                            if (page != currentIndex) {
                                currentIndex = page
                                reported += page
                            }
                        },
                        picture = { page ->
                            Box(Modifier.fillMaxSize().testTag("viewer-page-$page")) {
                                Text("Page $page")
                            }
                        },
                        info = { page -> Text("Info $page") },
                    )
                }
            }
        }
        ui.waitForIdle()

        // Swipe 0 -> 1
        ui.onNodeWithTag("viewer-page-0").performTouchInput { swipeLeft() }
        ui.waitForIdle()
        assertEquals(listOf(1), reported)
        assertEquals(1, currentIndex)

        // Swipe 1 -> 0: stale closure would compare 0 != 0 (false) and drop the event.
        ui.onNodeWithTag("viewer-page-1").performTouchInput { swipeRight() }
        ui.waitForIdle()
        assertEquals(listOf(1, 0), reported)
        assertEquals(0, currentIndex)
    }

    @Test
    fun boundedViewerDecodersDownsampleOversizedImagesWithinBudget() {
        val pngBytes = syntheticSolidPng(width = 6000, height = 4000)

        val decodedBytesBmp = decodeBoundedViewerBitmap(pngBytes)
        assertNotNull("decodeBoundedViewerBitmap must decode valid oversized PNG", decodedBytesBmp)
        assertTrue(
            "decodeBoundedViewerBitmap long side ${maxOf(decodedBytesBmp!!.width, decodedBytesBmp.height)} exceeds $VIEWER_MAX_LONG_SIDE",
            maxOf(decodedBytesBmp.width, decodedBytesBmp.height) <= VIEWER_MAX_LONG_SIDE,
        )
        assertTrue(
            "decodeBoundedViewerBitmap pixels exceed $VIEWER_MAX_PIXELS",
            decodedBytesBmp.width.toLong() * decodedBytesBmp.height.toLong() <= VIEWER_MAX_PIXELS,
        )

        // API 28+ ImageDecoder target-size budget calculation.
        val target = viewerTargetSize(6000, 4000)
        assertNotNull(target)
        assertEquals(2048 to 1365, target)
        val pixelBounded = viewerTargetSize(8000, 8000, maxLongSide = 4096, maxPixels = VIEWER_MAX_PIXELS)
        assertNotNull(pixelBounded)
        assertTrue(pixelBounded!!.first.toLong() * pixelBounded.second.toLong() <= VIEWER_MAX_PIXELS)

        val tempDir = Files.createTempDirectory("viewer-decode-test").toFile()
        try {
            val file = File(tempDir, "large.png").apply { writeBytes(pngBytes) }
            val decodedFileBmp = decodeSharedFileViewerBitmap(file, sdkInt = android.os.Build.VERSION_CODES.O_MR1)
            assertNotNull("decodeSharedFileViewerBitmap must decode valid oversized PNG", decodedFileBmp)
            assertTrue(
                "decodeSharedFileViewerBitmap long side ${maxOf(decodedFileBmp!!.width, decodedFileBmp.height)} exceeds $VIEWER_MAX_LONG_SIDE",
                maxOf(decodedFileBmp.width, decodedFileBmp.height) <= VIEWER_MAX_LONG_SIDE,
            )
            assertTrue(
                "decodeSharedFileViewerBitmap pixels exceed $VIEWER_MAX_PIXELS",
                decodedFileBmp.width.toLong() * decodedFileBmp.height.toLong() <= VIEWER_MAX_PIXELS,
            )
        } finally {
            tempDir.deleteRecursively()
        }
    }

    /** Generates a compact valid 8-bit grayscale solid PNG of arbitrary dimensions without allocating a large Bitmap. */
    private fun syntheticSolidPng(width: Int, height: Int): ByteArray {
        fun writeChunk(out: DataOutputStream, type: String, payload: ByteArray) {
            val typeBytes = type.toByteArray(Charsets.US_ASCII)
            out.writeInt(payload.size)
            out.write(typeBytes)
            out.write(payload)
            val crc = CRC32()
            crc.update(typeBytes)
            crc.update(payload)
            out.writeInt(crc.value.toInt())
        }

        val ihdr = ByteArrayOutputStream().apply {
            DataOutputStream(this).use { d ->
                d.writeInt(width)
                d.writeInt(height)
                d.writeByte(8) // bit depth
                d.writeByte(0) // color type: grayscale
                d.writeByte(0) // compression
                d.writeByte(0) // filter
                d.writeByte(0) // interlace
            }
        }.toByteArray()

        val idatStream = ByteArrayOutputStream()
        val deflater = Deflater(Deflater.BEST_SPEED)
        val row = ByteArray(1 + width) // filter byte 0 + zero-filled grayscale pixels
        val buf = ByteArray(8192)
        for (y in 0 until height) {
            deflater.setInput(row)
            while (!deflater.needsInput()) {
                val n = deflater.deflate(buf)
                if (n > 0) idatStream.write(buf, 0, n)
            }
        }
        deflater.finish()
        while (!deflater.finished()) {
            val n = deflater.deflate(buf)
            if (n > 0) idatStream.write(buf, 0, n)
        }
        deflater.end()

        return ByteArrayOutputStream().apply {
            DataOutputStream(this).use { out ->
                out.write(byteArrayOf(0x89.toByte(), 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A))
                writeChunk(out, "IHDR", ihdr)
                writeChunk(out, "IDAT", idatStream.toByteArray())
                writeChunk(out, "IEND", ByteArray(0))
            }
        }.toByteArray()
    }
}
