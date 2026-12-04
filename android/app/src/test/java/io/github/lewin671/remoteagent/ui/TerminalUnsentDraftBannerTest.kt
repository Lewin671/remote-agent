package io.github.lewin671.remoteagent.ui

import android.app.Application
import android.content.ClipData
import android.content.ClipboardManager
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.test.core.app.ApplicationProvider
import io.github.lewin671.remoteagent.core.Account
import io.github.lewin671.remoteagent.core.Api
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.data.ThemeMode
import io.github.lewin671.remoteagent.term.RemoteTerminal
import io.github.lewin671.remoteagent.term.UnsentInputBanner
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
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

            val draft = checkNotNull(term.unsentDraft.value)
            assertEquals(raw.size, draft.byteCount)
            assertEquals(full, draft.text)
            assertFalse("toString must not leak sensitive draft text", draft.toString().contains("你好"))

            ui.setContent {
                RaTheme(ThemeMode.LIGHT) {
                    val context = LocalContext.current
                    val current by term.unsentDraft.collectAsState()
                    current?.let { d ->
                        UnsentInputBanner(
                            draft = d,
                            onCopy = {
                                context.getSystemService(ClipboardManager::class.java)
                                    ?.setPrimaryClip(ClipData.newPlainText("terminal", d.text))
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
            assertNull(term.unsentDraft.value)
            ui.onNodeWithText("${raw.size}", substring = true).assertDoesNotExist()
        } finally {
            term.dispose()
            scope.cancel()
            remote.close()
        }
    }
}
