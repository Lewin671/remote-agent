package io.github.lewin671.remoteagent.ui

import android.app.Application
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.unit.dp
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class SendGestureTest {
    @get:Rule val ui = createComposeRule()
    private var sent = 0
    private var altSent = 0
    private fun show(waitNote: String = "") {
        val draft = mutableStateOf("Long draft\n".repeat(12))
        ui.setContent {
            RaTheme(io.github.lewin671.remoteagent.data.ThemeMode.LIGHT) {
                ComposeBox(
                    text = draft.value,
                    onText = { draft.value = it },
                    placeholder = "",
                    canSend = true,
                    onSend = { sent++ },
                    onPlus = {},
                    waitNote = waitNote,
                    onAlternateSend = { altSent++ },
                    alternateSendLabel = "改用「本轮结束后发」",
                )
            }
        }
    }

    @Test fun singleSendButtonOpensAlternatePopoverOnLongPress() {
        show()
        ui.onNodeWithText("做完再发").assertDoesNotExist()
        val send = ui.onNodeWithContentDescription("发送")
        send.assertWidthIsAtLeast(44.dp).assertHeightIsAtLeast(44.dp)
        send.performTouchInput { longClick() }
        ui.waitForIdle()
        val altOption = ui.onNodeWithText("改用「本轮结束后发」")
        altOption.assertIsDisplayed()
        altOption.performClick()
        ui.waitForIdle()
        assertEquals(0, sent)
        assertEquals(1, altSent)
    }

    @Test fun defaultSendActionTriggersOnSendWithoutOpeningMenu() {
        show()
        val send = ui.onNodeWithContentDescription("发送")
        send.performClick()
        assertEquals(1, sent)
        assertEquals(0, altSent)
        ui.onNodeWithTag("alt-send-menu").assertDoesNotExist()
    }

    @Test fun waitNoteRendersQuietNoticeAboveInput() {
        show(waitNote = "带图将在本轮结束后发送")
        ui.onNodeWithTag("composer-wait-note").assertIsDisplayed()
        ui.onNodeWithText("带图将在本轮结束后发送").assertIsDisplayed()
    }

    @Test fun switchingSingleAndTwoRowLayoutKeepsTextFieldFocused() {
        val draft = mutableStateOf("")
        val focusRequester = FocusRequester()
        val focusHistory = mutableListOf<Boolean>()
        ui.setContent {
            RaTheme(io.github.lewin671.remoteagent.data.ThemeMode.LIGHT) {
                ComposeBox(
                    text = draft.value,
                    onText = { draft.value = it },
                    placeholder = "消息",
                    canSend = draft.value.isNotBlank(),
                    onSend = {},
                    onPlus = {},
                    focusRequester = focusRequester,
                    onFocus = { focusHistory += it },
                )
            }
        }
        ui.runOnIdle { focusRequester.requestFocus() }
        ui.waitForIdle()
        assertTrue(focusHistory.lastOrNull() == true)
        focusHistory.clear()

        // Cross 20-char threshold (single-row -> two-row).
        ui.runOnIdle { draft.value = "gemini-flash-worker-agy" }
        ui.waitForIdle()
        assertTrue("Focus dropped when expanding to two rows: $focusHistory", focusHistory.none { !it })

        // Drop back to 20 chars (two-row -> single-row).
        ui.runOnIdle { draft.value = "gemini-flash-worker-" }
        ui.waitForIdle()
        assertTrue("Focus dropped when collapsing to single row: $focusHistory", focusHistory.none { !it })

        // Cross via newline and back.
        ui.runOnIdle { draft.value = "a\nb" }
        ui.waitForIdle()
        ui.runOnIdle { draft.value = "ab" }
        ui.waitForIdle()
        assertTrue("Focus dropped when toggling newline layout: $focusHistory", focusHistory.none { !it })
    }
}
