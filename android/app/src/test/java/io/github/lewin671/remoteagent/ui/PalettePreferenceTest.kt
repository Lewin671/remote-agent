package io.github.lewin671.remoteagent.ui

import android.app.Application
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.test.core.app.ApplicationProvider
import io.github.lewin671.remoteagent.core.proto.AppearanceView
import io.github.lewin671.remoteagent.core.proto.PaletteChoiceView
import io.github.lewin671.remoteagent.core.proto.PalettePreference
import io.github.lewin671.remoteagent.core.proto.SettingsViewModel
import io.github.lewin671.remoteagent.core.proto.Text
import io.github.lewin671.remoteagent.data.Prefs
import io.github.lewin671.remoteagent.data.ThemeMode
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class PalettePreferenceTest {
    @get:Rule(order = 0) val resources = SessionMessageContextRule()
    @get:Rule(order = 1) val ui = createComposeRule()

    @Test
    fun palettePreferencePersistsAcrossRestartIndependentlyOfTheme() = runBlocking {
        val context = ApplicationProvider.getApplicationContext<Application>()
        val prefs = Prefs(context)
        prefs.clear()

        prefs.setTheme(ThemeMode.DARK)
        prefs.setPalette(PaletteId.WINE)

        val restarted = Prefs(context)
        assertEquals(ThemeMode.DARK, restarted.cachedTheme())
        assertEquals(PaletteId.WINE, restarted.cachedPalette())
        assertEquals(PaletteId.WINE, restarted.settings.first().palette)

        restarted.setTheme(ThemeMode.LIGHT)
        assertEquals(PaletteId.WINE, restarted.cachedPalette())
        prefs.clear()
    }

    @Test
    fun tappingPaletteSwatchSwitchesImmediately() {
        var active by mutableStateOf(PalettePreference.PALETTE_PREFERENCE_BLUE)
        val swatches = listOf(
            PalettePreference.PALETTE_PREFERENCE_BLUE to "settings.palette_blue",
            PalettePreference.PALETTE_PREFERENCE_TEAL to "settings.palette_teal",
            PalettePreference.PALETTE_PREFERENCE_GREEN to "settings.palette_green",
            PalettePreference.PALETTE_PREFERENCE_GRAY to "settings.palette_gray",
            PalettePreference.PALETTE_PREFERENCE_WINE to "settings.palette_wine",
        )
        ui.setContent {
            RaTheme(ThemeMode.DARK, palette = active.toPaletteId()) {
                CompositionLocalProvider(LocalChartFrozen provides true, LocalMessageLocale provides "zh-CN") {
                    SettingsScreenContent(
                        vm = SettingsViewModel.newBuilder()
                            .setAppearance(
                                AppearanceView.newBuilder()
                                    .setPalette(active)
                                    .setPaletteRowLabel(Text.newBuilder().setKey("settings.palette"))
                                    .apply {
                                        for ((pref, key) in swatches) {
                                            addPaletteChoices(
                                                PaletteChoiceView.newBuilder()
                                                    .setPalette(pref)
                                                    .setLabel(Text.newBuilder().setKey(key))
                                                    .setSelected(pref == active),
                                            )
                                        }
                                    },
                            )
                            .build(),
                        onPalette = { active = it },
                    )
                }
            }
        }
        assertTrue(ui.onNodeWithTag("palette-swatch-blue").fetchSemanticsNode().config[SemanticsProperties.Selected])
        ui.onNodeWithContentDescription("酒红").performClick()
        ui.waitForIdle()
        assertEquals(PalettePreference.PALETTE_PREFERENCE_WINE, active)
        assertTrue(ui.onNodeWithTag("palette-swatch-wine").fetchSemanticsNode().config[SemanticsProperties.Selected])
    }
}
