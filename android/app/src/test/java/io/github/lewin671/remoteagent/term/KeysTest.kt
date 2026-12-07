package io.github.lewin671.remoteagent.term

import io.github.lewin671.remoteagent.ui.messageTextForTest

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

@org.junit.runner.RunWith(org.robolectric.RobolectricTestRunner::class)
@org.robolectric.annotation.Config(sdk = [35], application = android.app.Application::class)
class KeysTest {
    @get:org.junit.Rule(order = 0) val sessionMessages = io.github.lewin671.remoteagent.ui.SessionMessageContextRule()
    @Test
    fun arrowsFollowTheCursorKeyMode() {
        val left = keyRows[0].first { it is Key.Arrow && it.letter == 'D' }
        val right = keyRows[0].first { it is Key.Arrow && it.letter == 'C' }
        assertEquals("\u001b[D", keySequence(left, appCursor = false))
        assertEquals("\u001bOD", keySequence(left, appCursor = true))
        assertEquals("\u001b[C", keySequence(right, appCursor = false))
    }

    @Test
    fun theFirstRowHasEscArrowsAndEnter() {
        assertEquals(listOf("Esc", "左", "上", "下", "右", "回车"), keyRows[0].map { it.label.resolve { m -> io.github.lewin671.remoteagent.ui.messageTextForTest(m) } })
        assertEquals(listOf("Tab", "Ctrl+C"), keyRows[1].map { it.label.resolve { m -> io.github.lewin671.remoteagent.ui.messageTextForTest(m) } })
    }
}
