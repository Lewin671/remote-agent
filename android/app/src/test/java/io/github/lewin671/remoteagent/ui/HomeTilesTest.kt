package io.github.lewin671.remoteagent.ui

import android.app.Application
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import io.github.lewin671.remoteagent.core.Account
import io.github.lewin671.remoteagent.core.Api
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.data.ThemeMode
import kotlinx.coroutines.Dispatchers
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w393dp-h852dp-xxhdpi", application = Application::class)
class HomeTilesTest {
    @get:Rule(order = 0) val resources = SessionMessageContextRule()
    @get:Rule(order = 1) val ui = createComposeRule()

    private val remote = Remote(Account("https://example.com", "d1"), Api.defaultHttp(), dispatcher = Dispatchers.Unconfined)
    private var openedSession: String? = null
    private var openedTerminal: String? = null
    private val nav = Nav(
        back = {}, session = { openedSession = it }, project = {}, projectNew = {},
        home = {}, settings = {}, device = {}, pair = {}, approval = { _, _ -> },
        plan = {}, newProject = {}, pickProject = {}, sessionTerminal = { openedTerminal = it },
    )

    @After
    fun tearDown() = remote.close()

    @Test
    fun tapOpensSessionAndLongPressOpensCoreMenu() {
        val vm = ScreenGoldenLoader.homeView("home_timeline", "homeInitial")
        val firstTile = vm.getTiles(0)
        val tileTitle = firstTile.title.literal
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    HomeScreenContent(vm)
                }
            }
        }
        ui.onNodeWithText(tileTitle).performClick()
        assertEquals(firstTile.sessionId, openedSession)

        ui.onNodeWithText(tileTitle).performTouchInput { longClick() }
        ui.onNodeWithTag("tile-menu-scrim").assertExists()
        ui.onNodeWithText("去终端").performClick()
        assertEquals(firstTile.sessionId, openedTerminal)
    }
}
