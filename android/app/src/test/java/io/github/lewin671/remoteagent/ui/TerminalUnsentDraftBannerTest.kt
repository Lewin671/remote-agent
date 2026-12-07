package io.github.lewin671.remoteagent.ui

import android.app.Application
import android.content.ClipData
import android.content.ClipboardManager
import android.graphics.Bitmap
import android.graphics.Canvas
import android.view.inspector.WindowInspector
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.test.core.app.ApplicationProvider
import io.github.lewin671.remoteagent.core.Account
import io.github.lewin671.remoteagent.core.Api
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.flushMailboxForTest
import io.github.lewin671.remoteagent.core.proto.TerminalUiPhase
import io.github.lewin671.remoteagent.core.proto.Text as CoreText
import io.github.lewin671.remoteagent.data.ThemeMode
import io.github.lewin671.remoteagent.term.RemoteTerminal
import io.github.lewin671.remoteagent.term.TerminalStatusOverlay
import io.github.lewin671.remoteagent.term.TerminalStatusStrip
import io.github.lewin671.remoteagent.term.TerminalUiState
import io.github.lewin671.remoteagent.term.UnsentInputBanner
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.io.File

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class, qualifiers = "w390dp-h844dp-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class TerminalUnsentDraftBannerTest {
    @get:Rule val ui = createComposeRule()

    @Test fun unsentDraftBannerShowsByteCountCopiesConcatenatedTextAndDismisses() {
        val remote = Remote(Account("https://example.com", "fixture-device"), Api.defaultHttp())
        val scope = CoroutineScope(SupervisorJob())
        val term = RemoteTerminal(remote, "s1", scope)
        try {
            val full = "echo 你好\n"
            val raw = full.toByteArray(Charsets.UTF_8)
            val chunk1 = raw.copyOfRange(0, 6) // splits multi-byte '你' across chunks
            val chunk2 = raw.copyOfRange(6, raw.size)
            term.receiveUnsentInputDrafts(listOf(chunk1, chunk2))
            remote.coreHost.flushMailboxForTest()

            assertEquals(full, term.ui.unsentDraftText)
            assertFalse("toString must not leak sensitive draft text", term.ui.toString().contains("你好"))

            ui.setContent {
                RaTheme(ThemeMode.LIGHT) {
                    val context = LocalContext.current
                    val history by term.history.collectAsState()
                    val notice = history.ui.unsentDraftNotice
                    val text = history.ui.unsentDraftText
                    if (notice != null && text.isNotEmpty()) {
                        UnsentInputBanner(
                            notice = uiText(notice),
                            draftText = text,
                            onCopy = {
                                context.getSystemService(ClipboardManager::class.java)
                                    ?.setPrimaryClip(ClipData.newPlainText("terminal", text))
                            },
                            onDismiss = { term.dismissUnsentDraft() },
                        )
                    }
                }
            }

            ui.onNodeWithText("${raw.size}", substring = true).assertIsDisplayed()
            ui.onNodeWithText("复制").assertIsDisplayed().performClick()

            val cm = ApplicationProvider.getApplicationContext<Application>()
                .getSystemService(ClipboardManager::class.java)
            assertEquals(full, cm.primaryClip?.getItemAt(0)?.text?.toString())
            ui.onNodeWithText("已复制").assertIsDisplayed()

            ui.onNodeWithText("关闭").assertIsDisplayed().performClick()
            remote.coreHost.flushMailboxForTest()
            ui.waitForIdle()
            assertEquals("", term.ui.unsentDraftText)
            ui.onNodeWithText("${raw.size}", substring = true).assertDoesNotExist()
        } finally {
            term.dispose()
            scope.cancel()
            remote.close()
        }
    }

    @Test fun terminalStatusOverlayRendersCoreStates() {
        var state by mutableStateOf(
            TerminalUiState(
                hasUi = true,
                phase = TerminalUiPhase.TERMINAL_UI_PHASE_FAILED,
                frameReceived = false,
                actionEnabled = true,
                statusTitle = CoreText.newBuilder().setKey("terminal.failed_title").build(),
                statusMessage = CoreText.newBuilder().setKey("terminal.failed_retries_exhausted").build(),
                detailsText = CoreText.newBuilder().setLiteral("socket drop: 1006").build(),
                detailsToggleLabel = CoreText.newBuilder().setKey("terminal.details").build(),
            ),
        )
        var retries = 0
        fun captureShot(filename: String) {
            System.getenv("RA_TERMINAL_SHOTS")?.takeIf { it.isNotEmpty() }?.let { outDir ->
                ui.runOnIdle {
                    val view = WindowInspector.getGlobalWindowViews().last()
                    val bitmap = Bitmap.createBitmap(view.width, view.height, Bitmap.Config.ARGB_8888)
                    view.draw(Canvas(bitmap))
                    File(outDir, filename).apply { parentFile?.mkdirs() }
                        .outputStream().use { bitmap.compress(Bitmap.CompressFormat.PNG, 100, it) }
                }
            }
        }
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                Column(Modifier.fillMaxSize().background(TermColors.bg)) {
                    TerminalStatusStrip(
                        ui = state,
                        onRetry = { retries++ },
                        onToggleDetails = {
                            state = state.copy(
                                detailsOpen = !state.detailsOpen,
                                detailsToggleLabel = CoreText.newBuilder().setKey(
                                    if (state.detailsOpen) "terminal.details" else "terminal.android_hide_details",
                                ).build(),
                            )
                        },
                        modifier = Modifier.fillMaxWidth(),
                    )
                    Box(Modifier.weight(1f).fillMaxWidth()) {
                        if (state.frameReceived) {
                            Text(
                                text = ">_ OpenAI Codex (v0.166.0)\npermissions: YOLO mode\n\n> reply with ok\n> Ask Codex to do anything",
                                style = T.mono13,
                                color = Color(0xFFD0D7DE),
                                modifier = Modifier.padding(12.dp),
                            )
                        }
                        TerminalStatusOverlay(
                            ui = state,
                            onRetry = { retries++ },
                            onToggleDetails = {
                                state = state.copy(
                                    detailsOpen = !state.detailsOpen,
                                    detailsToggleLabel = CoreText.newBuilder().setKey(
                                        if (state.detailsOpen) "terminal.details" else "terminal.android_hide_details",
                                    ).build(),
                                )
                            },
                            onConfirmRebuild = {},
                            onCloseConfirm = {},
                            modifier = Modifier.fillMaxSize(),
                        )
                    }
                }
            }
        }

        // Empty-state FAILED: title, reason, Retry button, Details toggle.
        ui.onNodeWithText("终端没连上").assertIsDisplayed()
        ui.onNodeWithText("多次重连未成功").assertIsDisplayed()
        captureShot("android-failed-empty.png")
        ui.onNodeWithText("重试").assertIsDisplayed().performClick()
        assertEquals(1, retries)
        ui.onNodeWithText("详情").assertIsDisplayed().performClick()
        ui.onNodeWithText("socket drop: 1006").assertIsDisplayed()

        // Framed FAILED: compact top strip above terminal viewport (no empty-state title), Retry + Details both work.
        state = state.copy(
            frameReceived = true,
            detailsOpen = false,
            detailsToggleLabel = CoreText.newBuilder().setKey("terminal.details").build(),
        )
        ui.waitForIdle()
        ui.onNodeWithText("终端没连上").assertDoesNotExist()
        ui.onNodeWithText("多次重连未成功").assertIsDisplayed()
        captureShot("android-failed-framed.png")
        ui.onNodeWithText("详情").assertIsDisplayed().performClick()
        ui.onNodeWithText("socket drop: 1006").assertIsDisplayed()
        ui.onNodeWithText("重试").assertIsDisplayed().performClick()
        assertEquals(2, retries)

        // RECONNECTING & WAITING_MACHINE & ENDED capsules.
        state = TerminalUiState(
            hasUi = true,
            phase = TerminalUiPhase.TERMINAL_UI_PHASE_RECONNECTING,
            frameReceived = true,
            statusMessage = CoreText.newBuilder().setKey("terminal.reconnecting").build(),
        )
        ui.waitForIdle()
        ui.onNodeWithText("正在重新连接…").assertIsDisplayed()

        state = TerminalUiState(
            hasUi = true,
            phase = TerminalUiPhase.TERMINAL_UI_PHASE_WAITING_MACHINE,
            frameReceived = false,
            statusMessage = CoreText.newBuilder().setKey("terminal.waiting_machine").build(),
        )
        ui.waitForIdle()
        ui.onNodeWithText("电脑离线，恢复后自动连上").assertIsDisplayed()
        ui.onNodeWithText("重试").assertDoesNotExist()
    }
}
