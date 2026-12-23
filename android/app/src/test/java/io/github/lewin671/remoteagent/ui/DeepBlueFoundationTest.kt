package io.github.lewin671.remoteagent.ui

import android.app.Application
import android.graphics.Bitmap
import android.graphics.Canvas
import android.view.inspector.WindowInspector
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.size
import androidx.compose.material3.Text
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.assertWidthIsAtLeast
import androidx.compose.ui.test.assertHeightIsAtLeast
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ApplicationProvider
import io.github.lewin671.remoteagent.data.Prefs
import io.github.lewin671.remoteagent.data.ThemeMode
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w393dp-h852dp-xxhdpi", application = Application::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class DeepBlueFoundationTest {
    @get:Rule(order = 0) val resources = SessionMessageContextRule()
    @get:Rule(order = 1) val ui = createComposeRule()

    @Test
    fun palettePreferencePersistsIndependentlyOfThemeAndLoadsSynchronously() = runBlocking {
        val context = ApplicationProvider.getApplicationContext<Application>()
        val prefs = Prefs(context)
        prefs.clear()

        assertEquals(PaletteId.BLUE, prefs.cachedPalette())
        assertEquals(ThemeMode.SYSTEM, prefs.cachedTheme())

        prefs.setTheme(ThemeMode.DARK)
        prefs.setPalette(PaletteId.WINE)
        assertEquals(ThemeMode.DARK, prefs.cachedTheme())
        assertEquals(PaletteId.WINE, prefs.cachedPalette())
        assertEquals(ThemeMode.DARK, prefs.settings.first().theme)
        assertEquals(PaletteId.WINE, prefs.settings.first().palette)

        // Changing theme afterwards never resets the saved palette, and vice versa.
        prefs.setTheme(ThemeMode.LIGHT)
        assertEquals(PaletteId.WINE, prefs.cachedPalette())
        assertEquals(PaletteId.WINE, prefs.settings.first().palette)

        prefs.setPalette(PaletteId.GREEN)
        assertEquals(ThemeMode.LIGHT, prefs.cachedTheme())
        assertEquals(PaletteId.GREEN, prefs.cachedPalette())
        prefs.clear()
    }

    private fun drawWindowBitmap(): Bitmap {
        val view = WindowInspector.getGlobalWindowViews().first()
        val bmp = Bitmap.createBitmap(view.width, view.height, Bitmap.Config.ARGB_8888)
        view.draw(Canvas(bmp))
        return bmp
    }

    @Test
    fun wallCachesBrushesAndNoiseAcrossChildRedrawsAndPaintsEllipticalTopLight() {
        val builds = AtomicInteger(0)
        var palette by mutableStateOf(PaletteId.BLUE)
        var childTick by mutableIntStateOf(0)

        ui.setContent {
            RaTheme(ThemeMode.DARK, palette) {
                val spec = pal.wallHome
                Box(Modifier.fillMaxSize().wall(spec, cacheBuildsCounter = builds)) {
                    Text("tick-$childTick", color = pal.ink)
                }
            }
        }
        ui.waitForIdle()
        ui.runOnIdle {
            val bmp = drawWindowBitmap()
            val topCenter = bmp.getPixel(bmp.width / 2, 12)
            val bottomCenter = bmp.getPixel(bmp.width / 2, bmp.height - 12)
            assertNotEquals("top radial light and fall should differ from deep bottom", topCenter, bottomCenter)
            assertTrue(
                "top of wallHome is brighter than bottom",
                android.graphics.Color.blue(topCenter) > android.graphics.Color.blue(bottomCenter),
            )
            bmp.recycle()
        }

        val initialBuilds = builds.get()
        val initialNoiseBuilds = NoiseLayer.buildCount.get()
        assertEquals("wall drawWithCache should build once for initial size and palette", 1, initialBuilds)
        assertEquals("singleton noise bitmap must only build once", 1, initialNoiseBuilds)

        // Multiple child state changes and rendered frames must not rebuild the wall shaders or noise bitmap.
        repeat(4) { step ->
            ui.runOnIdle { childTick = step + 1 }
            ui.waitForIdle()
            ui.runOnIdle { drawWindowBitmap().recycle() }
        }
        assertEquals(initialBuilds, builds.get())
        assertEquals(1, NoiseLayer.buildCount.get())

        // Switching palette rebuilds wall brushes once without re-allocating the noise bitmap.
        ui.runOnIdle { palette = PaletteId.TEAL }
        ui.waitForIdle()
        ui.runOnIdle { drawWindowBitmap().recycle() }
        assertEquals(initialBuilds + 1, builds.get())
        assertEquals(1, NoiseLayer.buildCount.get())
    }

    @Test
    fun glassButtonEnforces48dpTouchTargetAndReduceTransparencyUsesOpaquePop() {
        var reduce by mutableStateOf(false)
        ui.setContent {
            RaTheme(ThemeMode.DARK, PaletteId.PINE_OR_TEAL) {
                CompositionLocalProvider(LocalReduceTransparency provides reduce) {
                    Column(Modifier.size(200.dp)) {
                        GlassButton(Lucide.Settings, "设置", onClick = {})
                        Box(Modifier.testTag("glass-probe").size(80.dp).glass(pal, Radii.R16, reduceTransparency = LocalReduceTransparency.current))
                    }
                }
            }
        }
        ui.onNodeWithContentDescription("设置")
            .assertWidthIsAtLeast(48.dp)
            .assertHeightIsAtLeast(48.dp)

        ui.runOnIdle { reduce = true }
        ui.waitForIdle()
        ui.runOnIdle {
            val bounds = ui.onNodeWithTag("glass-probe").fetchSemanticsNode().boundsInWindow
            val view = WindowInspector.getGlobalWindowViews().first()
            val bmp = Bitmap.createBitmap(view.width, view.height, Bitmap.Config.ARGB_8888)
            view.draw(Canvas(bmp))
            val centerPixel = bmp.getPixel(bounds.center.x.toInt(), bounds.center.y.toInt())
            assertEquals(PalettesGenerated.resolve(PaletteId.PINE_OR_TEAL, dark = true).pop.toArgb(), centerPixel)
            bmp.recycle()
        }
    }

    @Test
    fun palettePreferenceRoundTripsAllFivePalettes() {
        for (id in PaletteId.entries) {
            val proto = toPalettePreference(id)
            assertEquals(id, proto.toPaletteId())
        }
    }

    @Test
    fun settingsFivePaletteSwatchesMeet48DpTouchTargetsAndSwitchImmediately() {
        var activePalette by mutableStateOf(PaletteId.BLUE)
        val picked = mutableListOf<PaletteId>()
        ui.setContent {
            RaTheme(ThemeMode.DARK, palette = activePalette) {
                CompositionLocalProvider(LocalChartFrozen provides true) {
                    io.github.lewin671.remoteagent.ui.SettingsScreenContent(
                        vm = io.github.lewin671.remoteagent.core.proto.SettingsViewModel.newBuilder()
                            .setAppearance(
                                io.github.lewin671.remoteagent.core.proto.AppearanceView.newBuilder()
                                    .setPalette(toPalettePreference(activePalette)),
                            )
                            .build(),
                        onPalette = { pref ->
                            val next = pref.toPaletteId()
                            picked += next
                            activePalette = next
                        },
                    )
                }
            }
        }
        val expectedOrder = listOf(
            "blue" to "深海蓝",
            "teal" to "青蓝",
            "green" to "松绿",
            "gray" to "石墨",
            "wine" to "酒红",
        )
        var prevLeft = -1f
        for ((id, label) in expectedOrder) {
            val node = ui.onNodeWithTag("palette-swatch-$id")
            node.assertWidthIsAtLeast(48.dp).assertHeightIsAtLeast(48.dp)
            assertEquals(
                label,
                node.fetchSemanticsNode().config[androidx.compose.ui.semantics.SemanticsProperties.ContentDescription].single(),
            )
            val left = node.fetchSemanticsNode().boundsInRoot.left
            assertTrue("Expected swatch $id after $prevLeft, got $left", left > prevLeft)
            prevLeft = left
        }
        assertTrue(
            ui.onNodeWithTag("palette-swatch-blue")
                .fetchSemanticsNode()
                .config[androidx.compose.ui.semantics.SemanticsProperties.Selected],
        )
        ui.onNodeWithContentDescription("酒红").performClick()
        ui.waitForIdle()
        assertEquals(listOf(PaletteId.WINE), picked)
        assertEquals(PaletteId.WINE, activePalette)
        assertTrue(
            ui.onNodeWithTag("palette-swatch-wine")
                .fetchSemanticsNode()
                .config[androidx.compose.ui.semantics.SemanticsProperties.Selected],
        )
    }

    companion object {
        private val PaletteId.Companion.PINE_OR_TEAL get() = PaletteId.TEAL
    }
}
