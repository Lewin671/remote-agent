package io.github.lewin671.remoteagent.ui

import android.app.Application
import android.graphics.Bitmap
import android.net.Uri
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import io.github.lewin671.remoteagent.core.Account
import io.github.lewin671.remoteagent.core.Api
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.flushMailboxForTest
import io.github.lewin671.remoteagent.core.proto.AttachmentDraftItemView
import io.github.lewin671.remoteagent.core.proto.AttachmentDraftView
import io.github.lewin671.remoteagent.core.proto.AttachmentIOErrorKind
import io.github.lewin671.remoteagent.core.proto.AttachmentItemKind
import io.github.lewin671.remoteagent.core.proto.AttachmentItemState
import io.github.lewin671.remoteagent.core.proto.DraftImageViewerView
import io.github.lewin671.remoteagent.core.proto.Text as CoreText
import io.github.lewin671.remoteagent.core.sessionDraftScope
import io.github.lewin671.remoteagent.data.ImagePrepareParams
import io.github.lewin671.remoteagent.data.PrepareImageException
import io.github.lewin671.remoteagent.data.ThemeMode
import io.github.lewin671.remoteagent.data.decodeDownsampledStream
import io.github.lewin671.remoteagent.data.encodeThumbnailBytes
import io.github.lewin671.remoteagent.data.prepareImageFromSource
import io.github.lewin671.remoteagent.data.prepareImageObserved
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.io.File
import java.nio.file.Files

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class AttachmentShellTest {
    @get:Rule(order = 0) val sessionMessages = SessionMessageContextRule()
    @get:Rule(order = 1) val ui = createComposeRule()
    private val remote = Remote(Account("http://127.0.0.1:1", "test-client"), Api.defaultHttp())

    @After fun close() = remote.close()

    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    @Test fun prepareImageHonorsCoreSuppliedLimitsWithoutHardcodedBudgets() {
        val dir = Files.createTempDirectory("ra-img-prep").toFile()
        try {
            val src = File(dir, "sample.png")
            val bmp = Bitmap.createBitmap(120, 80, Bitmap.Config.ARGB_8888).apply {
                setHasAlpha(false)
                eraseColor(android.graphics.Color.rgb(40, 120, 200))
            }
            val raw = ByteArrayOutputStream().apply { bmp.compress(Bitmap.CompressFormat.PNG, 100, this) }.toByteArray()
            src.writeBytes(raw)
            val ctx = RuntimeEnvironment.getApplication()
            val uri = Uri.fromFile(src).toString()

            val baseParams = ImagePrepareParams(
                original = false,
                maxOriginalBytes = 10L * 1024 * 1024,
                maxDimensionPx = 60,
                maxCompressedBytes = 2L * 1024 * 1024,
                maxSourceReadBytes = 80L * 1024 * 1024,
                jpegQualities = listOf(85, 75, 65, 55),
                shrinkPercent = 80,
                minDimensionPx = 800,
                transparentJpegFallback = true,
                originalReencodeJpegQuality = 95,
            )

            // Respects Core's maxDimensionPx=60.
            val compressed = prepareImageFromSource(
                context = ctx,
                sourceRef = uri,
                params = baseParams,
            )
            assertEquals(60, maxOf(compressed.width, compressed.height))
            assertTrue(compressed.bytes.isNotEmpty())

            // Rejects original when larger than Core's supplied maxOriginalBytes.
            val tooBig = runCatching {
                prepareImageFromSource(
                    context = ctx,
                    sourceRef = uri,
                    params = baseParams.copy(
                        original = true,
                        maxOriginalBytes = (raw.size - 1).toLong().coerceAtLeast(1L),
                        maxDimensionPx = 2048,
                        maxSourceReadBytes = 60L * 1024 * 1024,
                    ),
                )
            }.exceptionOrNull() as? PrepareImageException
            assertEquals(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_ORIGINAL_TOO_LARGE, tooBig?.kind)

            // Transparent PNG stops at Core's minDimensionPx (never shrinks below it), then falls back to the JPEG
            // ladder on white at that size; when that is still over budget it throws COMPRESSED_TOO_LARGE.
            val alphaSrc = File(dir, "alpha.png")
            val alphaBmp = Bitmap.createBitmap(1200, 600, Bitmap.Config.ARGB_8888).apply {
                setHasAlpha(true)
                eraseColor(android.graphics.Color.argb(128, 40, 120, 200))
            }
            alphaSrc.writeBytes(ByteArrayOutputStream().apply { alphaBmp.compress(Bitmap.CompressFormat.PNG, 100, this) }.toByteArray())
            val alphaAttempts = mutableListOf<Triple<Int, Int, Boolean>>()
            val alphaErr = runCatching {
                prepareImageObserved(
                    context = ctx,
                    sourceRef = Uri.fromFile(alphaSrc).toString(),
                    params = baseParams.copy(
                        maxDimensionPx = 2048,
                        maxCompressedBytes = 1L,
                        minDimensionPx = 800,
                        shrinkPercent = 80,
                    ),
                    readLocalBlob = { null },
                    onCompressAttempt = { w, _, q, png -> alphaAttempts += Triple(w, q, png) },
                )
            }.exceptionOrNull() as? PrepareImageException
            assertEquals(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_COMPRESSED_TOO_LARGE, alphaErr?.kind)
            assertEquals(
                listOf(
                    Triple(1200, 100, true), Triple(960, 100, true), Triple(800, 100, true),
                    Triple(800, 85, false), Triple(800, 75, false), Triple(800, 65, false), Triple(800, 55, false),
                ),
                alphaAttempts,
            )

            // Opaque JPEG runs quality ladder once at initial size, then shrinks at lowest quality to minDimensionPx, then fails COMPRESSED_TOO_LARGE.
            val jpegSrc = File(dir, "photo.jpg")
            val jpegBmp = Bitmap.createBitmap(1200, 600, Bitmap.Config.RGB_565).apply {
                eraseColor(android.graphics.Color.rgb(90, 150, 210))
            }
            jpegSrc.writeBytes(ByteArrayOutputStream().apply { jpegBmp.compress(Bitmap.CompressFormat.JPEG, 90, this) }.toByteArray())
            val jpegAttempts = mutableListOf<Pair<Int, Int>>()
            val jpegErr = runCatching {
                prepareImageObserved(
                    context = ctx,
                    sourceRef = Uri.fromFile(jpegSrc).toString(),
                    params = baseParams.copy(
                        maxDimensionPx = 2048,
                        maxCompressedBytes = 1L,
                        jpegQualities = listOf(85, 75, 65, 55),
                        shrinkPercent = 80,
                        minDimensionPx = 800,
                    ),
                    readLocalBlob = { null },
                    onCompressAttempt = { w, _, q, png ->
                        assertTrue("JPEG must not be encoded as PNG", !png)
                        jpegAttempts += w to q
                    },
                )
            }.exceptionOrNull() as? PrepareImageException
            assertEquals(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_COMPRESSED_TOO_LARGE, jpegErr?.kind)
            assertEquals(
                listOf(1200 to 85, 1200 to 75, 1200 to 65, 1200 to 55, 960 to 55, 800 to 55),
                jpegAttempts,
            )

            // Thumbnail scales a 510x510 image down to exact 256x256 (not power-of-two 510px) and respects skipBytes.
            val rng = java.util.Random(42L)
            val pixels = IntArray(510 * 510) {
                android.graphics.Color.rgb(rng.nextInt(256), rng.nextInt(256), rng.nextInt(256))
            }
            val midBmp = Bitmap.createBitmap(pixels, 510, 510, Bitmap.Config.ARGB_8888)
            val midPng = ByteArrayOutputStream().apply { midBmp.compress(Bitmap.CompressFormat.PNG, 100, this) }.toByteArray()
            val thumbBytes = encodeThumbnailBytes(midPng, maxDimensionPx = 256, jpegQuality = 80, skipBytes = 0L)
            assertNotNull(thumbBytes)
            val tb = android.graphics.BitmapFactory.Options().apply { inJustDecodeBounds = true }
            android.graphics.BitmapFactory.decodeByteArray(thumbBytes!!, 0, thumbBytes.size, tb)
            assertEquals(256, maxOf(tb.outWidth, tb.outHeight))
            val skippedThumb = encodeThumbnailBytes(midPng, maxDimensionPx = 256, jpegQuality = 80, skipBytes = midPng.size.toLong())
            assertTrue("Prepared bytes <= skipBytes must skip re-encoding", skippedThumb === midPng)
        } finally {
            dir.deleteRecursively()
        }
    }

    private fun noisyBitmap(w: Int, h: Int, alpha: Int): Bitmap {
        val rng = java.util.Random(7L)
        val pixels = IntArray(w * h) { android.graphics.Color.argb(alpha, rng.nextInt(256), rng.nextInt(256), rng.nextInt(256)) }
        return Bitmap.createBitmap(pixels, w, h, Bitmap.Config.ARGB_8888)
    }

    private fun pngOf(b: Bitmap): ByteArray = ByteArrayOutputStream().apply { b.compress(Bitmap.CompressFormat.PNG, 100, this) }.toByteArray()

    private val fallbackParams = ImagePrepareParams(
        original = false,
        maxOriginalBytes = 20L * 1024 * 1024,
        maxDimensionPx = 2048,
        maxCompressedBytes = 900L * 1024,
        maxSourceReadBytes = 80L * 1024 * 1024,
        jpegQualities = listOf(85, 75, 65, 55),
        shrinkPercent = 80,
        minDimensionPx = 800,
        transparentJpegFallback = true,
        originalReencodeJpegQuality = 95,
    )

    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    @Test fun transparentPngOverBudgetAtMinDimensionFallsBackToJpegOnWhite() {
        val dir = Files.createTempDirectory("ra-img-fallback").toFile()
        try {
            val src = File(dir, "noise-alpha.png").apply { writeBytes(pngOf(noisyBitmap(1200, 600, alpha = 128))) }
            val attempts = mutableListOf<Triple<Int, Int, Boolean>>()
            val out = prepareImageObserved(
                RuntimeEnvironment.getApplication(), Uri.fromFile(src).toString(), fallbackParams, { null },
            ) { w, _, q, png -> attempts += Triple(w, q, png) }
            assertEquals(io.github.lewin671.remoteagent.proto.ImageFormat.IMAGE_FORMAT_JPEG, out.format)
            assertEquals(800, out.width)
            assertTrue(out.bytes.size <= fallbackParams.maxCompressedBytes)
            assertEquals(Triple(1200, 100, true), attempts.first())
            assertTrue("the JPEG rung is the last attempt, at the floor size", attempts.last().let { it.first == 800 && !it.third })
            assertTrue("PNG attempts stop at the floor", attempts.filter { it.third }.all { it.first >= 800 })
        } finally {
            dir.deleteRecursively()
        }
    }

    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    @Test fun alphaChannelPngWithOnlyOpaquePixelsTakesTheJpegPath() {
        val dir = Files.createTempDirectory("ra-img-opaque-alpha").toFile()
        try {
            // An alpha-channel PNG whose pixels are all opaque: hasAlpha() is true on the decoded bitmap.
            val src = File(dir, "opaque-alpha.png").apply { writeBytes(pngOf(noisyBitmap(1200, 600, alpha = 255))) }
            val attempts = mutableListOf<Triple<Int, Int, Boolean>>()
            val out = prepareImageObserved(
                RuntimeEnvironment.getApplication(), Uri.fromFile(src).toString(), fallbackParams, { null },
            ) { w, _, q, png -> attempts += Triple(w, q, png) }
            assertEquals(io.github.lewin671.remoteagent.proto.ImageFormat.IMAGE_FORMAT_JPEG, out.format)
            assertTrue("never encoded as PNG", attempts.none { it.third })
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test fun draftStripRendersCoreOriginalTotalSizeTextAndDisabledReason() {
        val scope = sessionDraftScope("s1")
        val item = AttachmentDraftItemView.newBuilder()
            .setItemId("img-1")
            .setKind(AttachmentItemKind.ATTACHMENT_ITEM_KIND_IMAGE)
            .setState(AttachmentItemState.ATTACHMENT_ITEM_STATE_READY)
            .setImageIndex(0)
            .setDisplayName("photo.jpg")
            .setCanRemove(true)
            .build()
        val draft = AttachmentDraftView.newBuilder()
            .setScope(scope)
            .addItems(item)
            .addImages(item)
            .addThumbs(item)
            .setOriginal(true)
            .setCanToggleOriginal(false)
            .setOriginalToggleDisabledReason(CoreText.newBuilder().setLiteral("Original unavailable right now"))
            .setOriginalTotalSizeText(CoreText.newBuilder().setLiteral("（3.4 MB）"))
            .setImageCountText(CoreText.newBuilder().setLiteral("1 / 9"))
            .build()
        ui.setContent { RaTheme(ThemeMode.LIGHT) { AttachmentDraftStrip(draft, scope, remote) } }
        ui.onNodeWithText("（3.4 MB）", substring = true).assertIsDisplayed()
        ui.onNodeWithText("1 / 9").assertIsDisplayed()
        ui.onNodeWithText("（3.4 MB）", substring = true).performClick()
        remote.coreHost.flushMailboxForTest()
        assertEquals(
            "Original unavailable right now",
            remote.coreHost.snapshotAttachmentDraft(scope).bannerText.literal,
        )
    }

    @Test fun draftViewerRendersCorePositionTextAndPauseResumeRetryControls() {
        val scope = sessionDraftScope("s2")
        val item = AttachmentDraftItemView.newBuilder()
            .setItemId("img-1")
            .setKind(AttachmentItemKind.ATTACHMENT_ITEM_KIND_IMAGE)
            .setState(AttachmentItemState.ATTACHMENT_ITEM_STATE_PAUSED)
            .setImageIndex(0)
            .setPositionText(CoreText.newBuilder().setLiteral("1 / 3"))
            .setPositionA11Y(CoreText.newBuilder().setLiteral("Image 1 of 3"))
            .setStatusText(CoreText.newBuilder().setLiteral("Paused at 42%"))
            .setCanResume(true)
            .setCanRetry(true)
            .setCanRemove(true)
            .build()
        val draft = AttachmentDraftView.newBuilder()
            .setScope(scope)
            .addItems(item)
            .addImages(item)
            .setImageViewer(
                DraftImageViewerView.newBuilder()
                    .setOpen(true)
                    .setCurrentIndex(0)
                    .setTotalCount(3)
                    .setPositionText(CoreText.newBuilder().setLiteral("1 / 3")),
            )
            .build()
        ui.setContent { RaTheme(ThemeMode.LIGHT) { DraftImageViewer(draft, scope, remote) } }
        ui.onNodeWithText("1 / 3").assertIsDisplayed()
        ui.onNodeWithText("Paused at 42%").assertIsDisplayed()
        ui.onNodeWithText("继续").assertIsDisplayed()
        ui.onNodeWithText("重试").assertIsDisplayed()
    }

    @Test fun draftStripRendersCoreBadgeTextVerbatimForPausedAndFailedItems() {
        val scope = sessionDraftScope("s3")
        val paused = AttachmentDraftItemView.newBuilder()
            .setItemId("vid-1")
            .setKind(AttachmentItemKind.ATTACHMENT_ITEM_KIND_FILE)
            .setIsVideo(true)
            .setState(AttachmentItemState.ATTACHMENT_ITEM_STATE_PAUSED)
            .setDisplayName("clip.mp4")
            .setPositionA11Y(CoreText.newBuilder().setLiteral("Video 1"))
            .setBadgeText(CoreText.newBuilder().setLiteral("CORE-PAUSED-BADGE"))
            .setCanResume(true)
            .setCanRemove(true)
            .build()
        val failed = AttachmentDraftItemView.newBuilder()
            .setItemId("img-2")
            .setKind(AttachmentItemKind.ATTACHMENT_ITEM_KIND_IMAGE)
            .setState(AttachmentItemState.ATTACHMENT_ITEM_STATE_FAILED)
            .setImageIndex(0)
            .setDisplayName("bad.jpg")
            .setPositionA11Y(CoreText.newBuilder().setLiteral("Image 1"))
            .setBadgeText(CoreText.newBuilder().setLiteral("CORE-FAILED-BADGE"))
            .setCanRemove(true)
            .build()
        val noBadge = AttachmentDraftItemView.newBuilder()
            .setItemId("img-3")
            .setKind(AttachmentItemKind.ATTACHMENT_ITEM_KIND_IMAGE)
            .setState(AttachmentItemState.ATTACHMENT_ITEM_STATE_FAILED)
            .build()

        // Shell uses Core's badge_text verbatim without state-based text fallbacks.
        assertEquals("CORE-PAUSED-BADGE", draftThumbBadgeText(paused) { it.key })
        assertEquals("CORE-FAILED-BADGE", draftThumbBadgeText(failed) { it.key })
        assertEquals("", draftThumbBadgeText(noBadge) { it.key })

        val draft = AttachmentDraftView.newBuilder()
            .setScope(scope)
            .addItems(paused)
            .addItems(failed)
            .addImages(failed)
            .addThumbs(paused)
            .addThumbs(failed)
            .build()
        ui.setContent { RaTheme(ThemeMode.LIGHT) { AttachmentDraftStrip(draft, scope, remote) } }
        ui.onNodeWithContentDescription("Video 1").assertIsDisplayed()
        ui.onNodeWithContentDescription("Image 1").assertIsDisplayed()
    }

    @Test fun decodeDownsampledStreamDecodesUnderCapAndRejectsOversizedSource() {
        val bmp = Bitmap.createBitmap(240, 120, Bitmap.Config.ARGB_8888).apply {
            eraseColor(android.graphics.Color.rgb(10, 180, 90))
        }
        val raw = ByteArrayOutputStream().apply { bmp.compress(Bitmap.CompressFormat.PNG, 100, this) }.toByteArray()

        val ok = decodeDownsampledStream(
            openStream = { ByteArrayInputStream(raw) },
            maxLongSide = 120,
            maxSourceBytes = raw.size.toLong() + 1024L,
        )
        assertNotNull(ok)
        assertTrue(maxOf(ok!!.width, ok.height) <= 120)

        // Rejected upfront when knownSizeBytes exceeds cap.
        val rejectedByKnownSize = decodeDownsampledStream(
            openStream = { ByteArrayInputStream(raw) },
            maxLongSide = 120,
            maxSourceBytes = 1024L,
            knownSizeBytes = 1025L,
        )
        assertNull("Oversized known size must be rejected upfront", rejectedByKnownSize)

        // Rejected mid-stream when BoundedInputStream cap is exceeded even without knownSizeBytes.
        val rejectedByStreamCap = decodeDownsampledStream(
            openStream = { ByteArrayInputStream(raw) },
            maxLongSide = 120,
            maxSourceBytes = 16L,
        )
        assertNull("Oversized stream must be rejected cleanly via BoundedInputStream", rejectedByStreamCap)
    }

    @Test fun draftStripRemovesFirstItemWithoutLeakingThumbnailToPreparingSuccessor() {
        val scope = sessionDraftScope("s-thumb-reuse")
        val bmp = Bitmap.createBitmap(16, 16, Bitmap.Config.ARGB_8888).apply {
            eraseColor(android.graphics.Color.RED)
        }.asImageBitmap()
        val readyItem = AttachmentDraftItemView.newBuilder()
            .setItemId("img-a")
            .setKind(AttachmentItemKind.ATTACHMENT_ITEM_KIND_IMAGE)
            .setState(AttachmentItemState.ATTACHMENT_ITEM_STATE_READY)
            .setImageIndex(0)
            .setThumbRef("blob:thumb-a")
            .setPreparedRef("blob:prep-a")
            .setPositionA11Y(CoreText.newBuilder().setLiteral("Image 1"))
            .setCanRemove(true)
            .build()
        val preparingItem = AttachmentDraftItemView.newBuilder()
            .setItemId("img-b")
            .setKind(AttachmentItemKind.ATTACHMENT_ITEM_KIND_IMAGE)
            .setState(AttachmentItemState.ATTACHMENT_ITEM_STATE_PREPARING)
            .setImageIndex(1)
            .setPositionA11Y(CoreText.newBuilder().setLiteral("Image 2"))
            .setCanRemove(true)
            .build()

        val draftState = mutableStateOf(
            AttachmentDraftView.newBuilder()
                .setScope(scope)
                .addItems(readyItem)
                .addItems(preparingItem)
                .addImages(readyItem)
                .addImages(preparingItem)
                .addThumbs(readyItem)
                .addThumbs(preparingItem)
                .build(),
        )
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                AttachmentDraftStrip(
                    draft = draftState.value,
                    scope = scope,
                    remote = remote,
                    thumbLoader = { t, _ -> if (t == "blob:thumb-a") bmp else null },
                )
            }
        }
        ui.waitForIdle()
        assertEquals(1, ui.onAllNodesWithTag("draft-thumb-bitmap", useUnmergedTree = true).fetchSemanticsNodes().size)

        // Remove the first (ready) item so the still-preparing second item shifts to index 0.
        val shiftedPreparing = preparingItem.toBuilder()
            .setImageIndex(0)
            .setPositionA11Y(CoreText.newBuilder().setLiteral("Image 1"))
            .build()
        draftState.value = AttachmentDraftView.newBuilder()
            .setScope(scope)
            .addItems(shiftedPreparing)
            .addImages(shiftedPreparing)
            .addThumbs(shiftedPreparing)
            .build()
        ui.waitForIdle()
        assertEquals(
            "Removing an earlier item must not leak its decoded thumbnail into a preparing successor",
            0,
            ui.onAllNodesWithTag("draft-thumb-bitmap", useUnmergedTree = true).fetchSemanticsNodes().size,
        )
    }

    @Test fun draftImageThumbClearsBitmapWhenRefsBecomeEmpty() {
        val bmp = Bitmap.createBitmap(16, 16, Bitmap.Config.ARGB_8888).apply {
            eraseColor(android.graphics.Color.BLUE)
        }.asImageBitmap()
        val refs = mutableStateOf("blob:thumb-1" to "blob:prep-1")
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                DraftImageThumb(
                    thumbRef = refs.value.first,
                    preparedRef = refs.value.second,
                    loader = { t, _ -> if (t == "blob:thumb-1") bmp else null },
                )
            }
        }
        ui.waitForIdle()
        ui.onNodeWithTag("draft-thumb-bitmap").assertExists()

        // Clearing refs (e.g. toggling original mode) must clear the previous bitmap.
        refs.value = "" to ""
        ui.waitForIdle()
        ui.onNodeWithTag("draft-thumb-bitmap").assertDoesNotExist()
    }

    @Test fun galleryPickReservesDraftSlotsSynchronouslyBeforeIoCompletes() {
        val scope = sessionDraftScope("s-gallery-reserve")
        val ctx = RuntimeEnvironment.getApplication()
        val pausedJob = kotlinx.coroutines.Job()
        // Keep the IO coroutine queued so we observe Core state immediately after the Main-thread call.
        val queued = mutableListOf<Runnable>()
        val manualDispatcher = object : kotlinx.coroutines.CoroutineDispatcher() {
            override fun dispatch(context: kotlin.coroutines.CoroutineContext, block: Runnable) {
                queued.add(block)
            }
        }
        val pausedScope = kotlinx.coroutines.CoroutineScope(pausedJob + manualDispatcher)
        try {
            dispatchPickedUris(
                context = ctx,
                remote = remote,
                scope = scope,
                uris = listOf(Uri.parse("content://example/photo1"), Uri.parse("content://example/video2")),
                forceFile = false,
                remainingImageRoom = 1,
                coroutineScope = pausedScope,
            )
            remote.coreHost.flushMailboxForTest()
            val draft = remote.coreHost.snapshotAttachmentDraft(scope)
            assertTrue("Gallery pick must reserve slots synchronously so Send waits for IO", draft.hasPendingPicks)
        } finally {
            pausedJob.cancel()
        }
    }
}
