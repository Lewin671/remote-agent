package io.github.lewin671.remoteagent.ui

import android.app.Application
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.material3.Text
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.test.assertHeightIsAtLeast
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ApplicationProvider
import io.github.lewin671.remoteagent.core.proto.Text as CoreText
import io.github.lewin671.remoteagent.core.proto.TextArg
import io.github.lewin671.remoteagent.data.ThemeMode
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@GraphicsMode(GraphicsMode.Mode.NATIVE)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class HomeHeadlineLayoutTest {
    @get:Rule(order = 0) val resources = SessionMessageContextRule()
    @get:Rule(order = 1) val ui = createComposeRule()

    @Test fun subtitleSpaceStaysWhenConnectingChangesToEmptyIdleOrDetailsSubtitle() {
        val subtitle = mutableStateOf("正在连接…")
        val showDetails = mutableStateOf(false)
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalMessageLocale provides "zh-CN") {
                    Column {
                        Row {
                            FirstLevelTopBar(
                                title = "全部项目",
                                selectable = true,
                                subtitle = subtitle.value,
                                keepSubtitleSlot = true,
                                detailsAction = showDetails.value,
                                onSettings = {},
                            )
                        }
                        Text("anchor")
                    }
                }
            }
        }
        val top = ui.onNodeWithText("anchor").getUnclippedBoundsInRoot().top
        val subTop = ui.onNodeWithText("正在连接…").getUnclippedBoundsInRoot().top
        ui.runOnIdle { subtitle.value = "" }
        assertEquals(top, ui.onNodeWithText("anchor").getUnclippedBoundsInRoot().top)
        ui.runOnIdle { subtitle.value = "1 个空闲" }
        assertEquals(top, ui.onNodeWithText("anchor").getUnclippedBoundsInRoot().top)
        assertEquals(subTop, ui.onNodeWithText("1 个空闲").getUnclippedBoundsInRoot().top)
        ui.runOnIdle {
            subtitle.value = "连不上服务器"
            showDetails.value = true
        }
        assertEquals(top, ui.onNodeWithText("anchor").getUnclippedBoundsInRoot().top)
        assertEquals(subTop, ui.onNodeWithText("连不上服务器").getUnclippedBoundsInRoot().top)
        ui.onNodeWithText("详情").assertHeightIsAtLeast(48.dp)
    }

    @Test fun highlightsStructuredWaitingCountInZhAndEnWithoutStringSearch() {
        val ctx = ApplicationProvider.getApplicationContext<Application>()
        val style = SpanStyle(color = Color(0xFFFF6600))
        val text = CoreText.newBuilder()
            .setKey("home.waiting_count")
            .addArgs(TextArg.newBuilder().setName("count").setIntValue(3))
            .build()

        val zh = resolveHighlightedCoreText(ctx, text, "count", style, "zh-CN")
        assertEquals(resolveCoreText(ctx, text, "zh-CN"), zh.text)
        assertEquals(1, zh.spanStyles.size)
        assertEquals("3", zh.text.substring(zh.spanStyles[0].start, zh.spanStyles[0].end))
        assertEquals(style.color, zh.spanStyles[0].item.color)

        val en = resolveHighlightedCoreText(ctx, text, "en", "count", style)
        assertEquals(resolveCoreText(ctx, text, "en"), en.text)
        assertEquals(1, en.spanStyles.size)
        assertEquals("3", en.text.substring(en.spanStyles[0].start, en.spanStyles[0].end))
        assertEquals(style.color, en.spanStyles[0].item.color)
    }

    private fun resolveHighlightedCoreText(
        ctx: Application,
        text: CoreText,
        locale: String,
        arg: String,
        style: SpanStyle,
    ) = io.github.lewin671.remoteagent.ui.resolveHighlightedCoreText(ctx, text, arg, style, locale)
}
