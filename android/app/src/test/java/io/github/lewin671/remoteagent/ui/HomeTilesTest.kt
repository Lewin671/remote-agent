package io.github.lewin671.remoteagent.ui

import android.app.Application
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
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

    @Test
    fun longPressMenuFollowsLiveViewModelAndClosesWhenSessionDisappears() {
        val baseVm = ScreenGoldenLoader.homeView("home_timeline", "homeInitial")
        val tile = baseVm.getTiles(0)
        val forkReady = io.github.lewin671.remoteagent.core.proto.SessionMenuItemView.newBuilder()
            .setKind(io.github.lewin671.remoteagent.core.proto.SessionMenuItemKind.SESSION_MENU_ITEM_KIND_FORK)
            .setLabel(io.github.lewin671.remoteagent.core.proto.Text.newBuilder().setLiteral("分叉会话"))
            .setEnabled(true)
            .setKeepMenuOpen(true)
            .build()
        val forkBusy = forkReady.toBuilder()
            .setLabel(io.github.lewin671.remoteagent.core.proto.Text.newBuilder().setLiteral("分叉中…"))
            .setBusy(true)
            .build()
        var currentVm by mutableStateOf(
            baseVm.toBuilder().setTiles(0, tile.toBuilder().clearMenuItems().addMenuItems(forkReady)).build(),
        )
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    HomeScreenContent(currentVm)
                }
            }
        }
        ui.onNodeWithText(tile.title.literal).performTouchInput { longClick() }
        ui.onNodeWithTag("tile-menu-scrim").assertExists()
        // Tapping a keepMenuOpen item keeps the menu open so busy state updates live.
        ui.onNodeWithText("分叉会话").performClick()
        ui.onNodeWithTag("tile-menu-scrim").assertExists()

        ui.runOnIdle {
            currentVm = baseVm.toBuilder().setTiles(0, tile.toBuilder().clearMenuItems().addMenuItems(forkBusy)).build()
        }
        ui.onNodeWithText("分叉中…").assertExists()

        ui.runOnIdle {
            currentVm = baseVm.toBuilder().clearTiles().clearAttention().clearRunning().build()
        }
        ui.waitForIdle()
        ui.onNodeWithTag("tile-menu-scrim").assertDoesNotExist()
    }
}
