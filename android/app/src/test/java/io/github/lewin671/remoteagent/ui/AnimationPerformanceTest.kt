package io.github.lewin671.remoteagent.ui

import android.app.Application
import android.graphics.Bitmap
import androidx.compose.foundation.layout.Column
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.test.junit4.createComposeRule
import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.MachineStatusDot
import io.github.lewin671.remoteagent.data.ThemeMode
import java.io.ByteArrayOutputStream
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class AnimationPerformanceTest {
    @get:Rule
    val ui = createComposeRule()

    @After
    fun tearDown() {
        AccountMemory.clear()
    }

    @Test
    fun animatedIndicatorsDoNotRecomposeAcrossAnimationFrames() {
        var hostCompositions = 0
        ui.mainClock.autoAdvance = false
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                CompositionLocalProvider(LocalMessageLocale provides "zh-CN") {
                    SideEffect { hostCompositions++ }
                    Column {
                        Spinner(Color.Black)
                        Mark(Lucide.LoaderCircle, Color.Black)
                        StatusDotView(MachineStatusDot.MACHINE_STATUS_DOT_GREEN_LIVE)
                        BubbleDot(Color.Black, pulsing = true, modifier = Modifier)
                    }
                }
            }
        }
        ui.mainClock.advanceTimeByFrame()
        val initial = hostCompositions
        repeat(60) {
            ui.mainClock.advanceTimeBy(16L)
        }
        assertEquals(
            "Infinite-transition indicators must defer reads to graphicsLayer without recomposing",
            initial,
            hostCompositions,
        )
    }

    @Test
    fun previewBitmapCacheReusesDecodedBitmapAndClearsWithAccountMemory() {
        val pngBytes = ByteArrayOutputStream().apply {
            Bitmap.createBitmap(16, 16, Bitmap.Config.ARGB_8888).compress(Bitmap.CompressFormat.PNG, 100, this)
        }.toByteArray()
        val bs = ByteString.copyFrom(pngBytes)
        var pass by mutableIntStateOf(0)
        var firstBitmap: ImageBitmap? = null
        var secondBitmap: ImageBitmap? = null

        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                val bmp = rememberPreviewBytes("img-preview-1", bs)
                if (pass == 0 && bmp != null) firstBitmap = bmp
                if (pass == 1 && bmp != null) secondBitmap = bmp
            }
        }
        ui.waitUntil(5_000L) { firstBitmap != null }
        assertNotNull("Preview bytes should decode asynchronously", firstBitmap)

        ui.runOnIdle { pass = 1 }
        ui.waitForIdle()
        assertSame("Subsequent composition must hit PreviewBitmapCache synchronously", firstBitmap, secondBitmap)

        val expectedKey = "img-preview-1:${bs.size()}:${bs.hashCode()}"
        assertSame(firstBitmap, PreviewBitmapCache.get(expectedKey))
        AccountMemory.clear()
        assertNull("AccountMemory.clear() must evict PreviewBitmapCache", PreviewBitmapCache.get(expectedKey))
    }
}
