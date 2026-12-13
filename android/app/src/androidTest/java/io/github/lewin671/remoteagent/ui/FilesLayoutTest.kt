package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.data.ThemeMode
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test

class FilesLayoutTest {
    @get:Rule val ui = createComposeRule()

    @Test fun chipsAndMenuAtTwoHundredPercentLight() = chips(false)
    @Test fun chipsAndMenuAtTwoHundredPercentDark() = chips(true)

    private fun chips(dark: Boolean) {
        val name = "季度资料-非常长的文件名称-包含补充说明和修订记录.zip"
        var picturePicks = 0
        var filePicks = 0
        var removals = 0
        ui.setContent {
            val density = LocalDensity.current
            RaTheme(if (dark) ThemeMode.DARK else ThemeMode.LIGHT) {
                CompositionLocalProvider(LocalDensity provides Density(density.density, 2f)) {
                    Column(Modifier.width(320.dp)) {
                        FileChip(
                            name = name,
                            metaText = "1.0 KB",
                            showProgress = true,
                            progress = .4f,
                            onRemove = { removals++ },
                        )
                        FileChip(
                            name = "data.csv",
                            metaText = "0 B",
                            errorCaption = "Missing file",
                            onRetry = {},
                            onRemove = {},
                        )
                        ComposeBox("", {}, "消息", false, {}, { picturePicks++ }, onFile = { filePicks++ })
                    }
                }
            }
        }
        val nameNode = ui.onNodeWithContentDescription(name, useUnmergedTree = true)
        nameNode.assertIsDisplayed()
        val remove = ui.onNodeWithContentDescription("移除文件 $name", useUnmergedTree = true)
        remove.assertIsDisplayed()
        remove.assertWidthIsAtLeast(44.dp).assertHeightIsAtLeast(44.dp)
        remove.performClick()
        ui.runOnIdle { assertEquals(1, removals) }
        ui.onNodeWithContentDescription("添加附件").performClick()
        ui.onNodeWithText("照片和视频", useUnmergedTree = true).assertIsDisplayed()
        ui.onNodeWithText(resolveUiMessage(androidx.test.platform.app.InstrumentationRegistry.getInstrumentation().targetContext, io.github.lewin671.remoteagent.core.UiMessages.attachmentMetadata()), useUnmergedTree = true).assertIsDisplayed()
        ui.onNodeWithText("文件", useUnmergedTree = true).performClick()
        ui.runOnIdle { assertEquals(1, filePicks); assertEquals(0, picturePicks) }
    }

    @Test fun menuChoicesKeepDraftFocusAndRunOnlyTheirAction() {
        var media = 0
        var files = 0
        var sends = 0
        var queues = 0
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                ComposeBox(
                    "Draft",
                    {},
                    "消息",
                    true,
                    { sends++ },
                    { media++ },
                    onFile = { files++ },
                    onAlternateSend = { queues++ },
                    alternateSendLabel = "改用「本轮结束后发」",
                )
            }
        }
        val field = ui.onNode(hasSetTextAction())
        field.performTouchInput { click() }
        for (choice in listOf("照片和视频", "文件")) {
            ui.onNodeWithContentDescription("添加附件").performClick()
            field.assertIsFocused()
            ui.onNodeWithText(choice).performClick()
            ui.onNodeWithText("照片和视频").assertDoesNotExist()
            field.assertIsFocused()
        }
        ui.onNodeWithContentDescription("发送").performTouchInput { longClick() }
        ui.onNodeWithText("改用「本轮结束后发」").assertIsDisplayed().performClick()
        field.assertIsFocused()
        ui.onNodeWithContentDescription("发送").performClick()
        field.assertIsFocused()
        ui.runOnIdle {
            assertEquals(1, media); assertEquals(1, files)
            assertEquals(1, sends); assertEquals(1, queues)
        }
    }

    @Test fun newTaskAttachmentMenuDoesNotFocusAnUnfocusedDraft() {
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                ComposeBox("Draft", {}, "消息", true, {}, {}, onFile = {}, tools = { androidx.compose.material3.Text("CLI") })
            }
        }
        val field = ui.onNode(hasSetTextAction())
        field.assertIsNotFocused()
        val plus = ui.onNodeWithContentDescription("添加附件")
        plus.performTouchInput { click() }
        ui.onNodeWithText("照片和视频").assertIsDisplayed()
        field.assertIsNotFocused()
        plus.performTouchInput { click() }
        ui.onNodeWithText("照片和视频").assertDoesNotExist()
        field.assertIsNotFocused()
    }

    @Test fun filesOnlyHistoryHasChipsWithoutAnEmptyBubble() {
        val file = io.github.lewin671.remoteagent.core.proto.SessionFileRefView.newBuilder().setName("data.csv").setSizeBytes(3).build()
        val item = io.github.lewin671.remoteagent.core.proto.SessionTimelineItem.newBuilder()
            .setId("u")
            .setUserMessage(io.github.lewin671.remoteagent.core.proto.SessionUserMessageItem.newBuilder().addFiles(file))
            .build()
        ui.setContent { RaTheme(ThemeMode.LIGHT) { TimelineItemView(item) } }
        ui.onNodeWithText("data.csv").assertIsDisplayed()
        ui.onAllNodes(hasText("", substring = false), useUnmergedTree = true).assertCountEquals(0)
    }

    @Test fun aMachineWithoutFilesKeepsTheDirectPhotoAction() {
        var picks = 0
        ui.setContent { RaTheme(ThemeMode.LIGHT) { ComposeBox("", {}, "消息", false, {}, { picks++ }) } }
        ui.onNodeWithContentDescription("添加图片").performClick()
        ui.runOnIdle { assertEquals(1, picks) }
        ui.onNodeWithText("文件").assertDoesNotExist()
    }
}
