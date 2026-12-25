package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.core.showForTest

import android.app.Application
import androidx.activity.ComponentDialog
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.Text
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.hasClickAction
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.click
import androidx.compose.ui.test.longClick
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.RaAppTestRule
import io.github.lewin671.remoteagent.core.Account
import io.github.lewin671.remoteagent.core.Api
import io.github.lewin671.remoteagent.core.ConnState
import io.github.lewin671.remoteagent.core.Link
import io.github.lewin671.remoteagent.core.MachineView
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.RemoteState
import io.github.lewin671.remoteagent.core.proto.SessionActionsView
import io.github.lewin671.remoteagent.core.proto.SessionApprovalDockView
import io.github.lewin671.remoteagent.core.proto.SessionCommandState
import io.github.lewin671.remoteagent.core.proto.SessionCommandStatus
import io.github.lewin671.remoteagent.core.proto.SessionDockKind
import io.github.lewin671.remoteagent.core.proto.SessionDockView
import io.github.lewin671.remoteagent.core.proto.SessionInputStateItem
import io.github.lewin671.remoteagent.core.proto.SessionMenuItemKind
import io.github.lewin671.remoteagent.core.proto.SessionMenuItemView
import io.github.lewin671.remoteagent.core.proto.SessionTimelineItem
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import io.github.lewin671.remoteagent.core.proto.SessionDirectChipView
import io.github.lewin671.remoteagent.core.proto.SessionTrayTone
import io.github.lewin671.remoteagent.core.proto.Text as CoreText
import io.github.lewin671.remoteagent.data.ThemeMode
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowDialog

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class V63UiInteractionsTest {
    @get:Rule(order = -1) val hangGuard = io.github.lewin671.remoteagent.hangGuard()
    @get:Rule(order = 0) val appFixture = RaAppTestRule(preparePendingStore = true)
    @get:Rule(order = 1) val sessionMessages = SessionMessageContextRule()
    @get:Rule(order = 2) val ui = createComposeRule()
    @get:Rule(order = 3) val appJobs = appFixture.stopJobs(ui)

    private fun coreLit(s: String) = CoreText.newBuilder().setLiteral(s).build()

    @After
    fun cleanDrafts() {
        Drafts.clear()
    }

    @Test
    fun composeBoxRunningDraftTogglesModePreservesInputAndDemotesSend() {
        var text by mutableStateOf("check logs")
        var demoted by mutableStateOf(false)
        var sends = 0
        var queues = 0
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                ComposeBox(
                    text,
                    { text = it },
                    "消息",
                    true,
                    { sends++ },
                    {},
                    onAlternateSend = { queues++ },
                    alternateSendLabel = "改用「本轮结束后发」",
                    demoted = demoted,
                )
            }
        }
        val field = ui.onNode(hasSetTextAction())
        field.performTouchInput { click() }
        field.assertIsFocused()

        ui.onNodeWithText("做完再发").assertDoesNotExist()
        field.performTextInput(" now")
        ui.waitForIdle()
        assertEquals("check logs now", text)

        ui.onNodeWithContentDescription("发送").performTouchInput { longClick() }
        ui.waitForIdle()
        ui.onNodeWithText("改用「本轮结束后发」").assertIsDisplayed().performClick()
        demoted = true
        ui.waitForIdle()
        ui.onNodeWithContentDescription("发送").performClick()
        assertEquals(1, sends)
        assertEquals(1, queues)
    }

    @Test
    fun approvalButtonsShowBusyDenyRetryDraftAndScrollToBottomGate() {
        Drafts.clear()
        val replyState = mutableStateOf(
            ApprovalReply(
                cmdState = null,
                send = { _, _, _ -> },
            ),
        )
        var denying by mutableStateOf(false)
        var scrollNeeded by mutableStateOf(true)
        var scrolledToBottom = 0
        var allowClicked = 0
        val baseReply = ApprovalReply(
            cmdState = null,
            send = { allow, _, _ -> if (allow) allowClicked++ },
        )
        replyState.value = baseReply

        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                DarkCard {
                    val actions = io.github.lewin671.remoteagent.core.proto.ApprovalActionsView.newBuilder()
                        .setShowDenyForm(denying)
                        .setNeedScrollToView(!denying && scrollNeeded)
                        .setAllowEnabled(!denying && !scrollNeeded)
                        .setDenySubmitEnabled(!(replyState.value.running))
                        .build()
                    ApprovalButtons(
                        approvalId = "a-test",
                        d = replyState.value,
                        actions = actions,
                        onDenying = { denying = it },
                        locked = false,
                        alwaysLabel = "总是允许",
                        onScrollToBottom = { scrolledToBottom++ },
                    )
                }
            }
        }

        // Scroll-to-bottom gate blocks allow until scrolled to bottom.
        ui.onNodeWithText("往下看完整内容").assertIsDisplayed().performClick()
        assertEquals(1, scrolledToBottom)
        assertEquals(0, allowClicked)

        ui.runOnUiThread { scrollNeeded = false }
        ui.waitForIdle()
        ui.onNodeWithText("允许").assertIsDisplayed()

        // Enter deny mode and preserve draft reason through busy + failed transitions.
        ui.onNodeWithText("拒绝").performClick()
        ui.onNode(hasSetTextAction()).performTextInput("危险命令")
        assertEquals("危险命令", Drafts.of("deny:a-test").value)

        ui.runOnUiThread {
            replyState.value = ApprovalReply(
                cmdState = SessionCommandState.newBuilder()
                    .setBusy(true)
                    .setStatus(SessionCommandStatus.SESSION_COMMAND_STATUS_PENDING)
                    .build(),
                send = { _, _, _ -> },
            )
        }
        ui.waitForIdle()
        ui.onNodeWithText("正在拒绝…").assertIsDisplayed()
        ui.onNodeWithText("危险命令").assertIsDisplayed()
        ui.onNodeWithText("取消").assertIsNotEnabled()

        ui.runOnUiThread {
            replyState.value = ApprovalReply(
                cmdState = SessionCommandState.newBuilder()
                    .setBusy(false)
                    .setFailed(true)
                    .setStatus(SessionCommandStatus.SESSION_COMMAND_STATUS_FAILED)
                    .setResultText(coreLit("没送到电脑：发送失败"))
                    .build(),
                send = { _, _, _ -> },
            )
        }
        ui.waitForIdle()
        ui.onNodeWithText("重试拒绝").assertIsDisplayed()
        ui.onNodeWithText("发送失败", substring = true).assertIsDisplayed()
        assertEquals("危险命令", Drafts.of("deny:a-test").value)
    }

    @Test
    fun sessionTopBarDirectBadgeOpensPopoverSurvivesRelayFallbackAndNavigatesToConnection() {
        val baseVm = ScreenGoldenLoader.sessionView("session_approval_flow", "pendingApprovalDock")
        val state = RemoteState(
            conn = ConnState.ONLINE,
            link = Link.ONLINE,
            loaded = true,
            synced = true,
            machines = mapOf("m1" to MachineView("m1", online = true, lastSeenMs = 0L)),
        )
        val remote = Remote(Account("http://127.0.0.1:1", "test"), Api.defaultHttp())
        var connectionOpened = ""
        val nav = Nav({}, {}, {}, {}, {}, {}, {}, {}, { _, _ -> }, {}, {}, {}, deviceConnection = { connectionOpened = it })
        val directChip = SessionDirectChipView.newBuilder()
            .setVisible(true)
            .setActive(true)
            .setReadDirect(true)
            .setFileDirect(true)
            .setCanKeepPopoverOpen(true)
            .setLabelText(coreLit("直连"))
            .setPopoverTitle(coreLit("已通过直连连接到电脑 · 14 ms"))
            .setPopoverBody(coreLit("加载、文件与终端走直连；发消息、审批和终端输入同时经直连和中继发出，以先到的为准。"))
            .setPopoverFoot(coreLit("直连稳定"))
            .build()
        val directHeader = baseVm.header.toBuilder()
            .setMachineId("m1")
            .setComputerOnline(true)
            .setComputerUnlinked(false)
            .setDirectChip(directChip)
            .build()
        val directVm = baseVm.toBuilder().setHeader(directHeader).build()
        val relayChip = SessionDirectChipView.newBuilder()
            .setVisible(false)
            .setActive(false)
            .setCanKeepPopoverOpen(true)
            .setLabelText(coreLit("直连"))
            .setPopoverTitle(coreLit("当前经中继连接到电脑"))
            .setPopoverBody(coreLit("直连已中断，所有消息、加载、文件与终端都经中继传输，内容仍为端到端加密。"))
            .setPopoverFoot(coreLit("已切回中继"))
            .build()
        val relayHeader = baseVm.header.toBuilder()
            .setMachineId("m1")
            .setComputerOnline(true)
            .setComputerUnlinked(false)
            .setDirectChip(relayChip)
            .build()
        val relayVm = baseVm.toBuilder().setHeader(relayHeader).build()
        try {
            remote.showForTest(state, sessions = mapOf(directVm.sessionId to directVm))
            ui.setContent {
                RaTheme(ThemeMode.LIGHT) {
                    CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav) {
                        Box(Modifier.fillMaxSize()) {
                            SessionScreen(directVm.sessionId)
                        }
                    }
                }
            }
            ui.waitForIdle()
            val badge = ui.onNodeWithContentDescription("直连已生效，点按查看连接详情")
            badge.assertIsDisplayed().performClick()
            ui.onNodeWithText("加载、文件与终端走直连；发消息、审批和终端输入同时经直连和中继发出，以先到的为准。").assertIsDisplayed()

            // Mid-open drop to relay: popover remains open and reflects relay fallback copy.
            ui.runOnIdle { remote.showForTest(state, sessions = mapOf(relayVm.sessionId to relayVm)) }
            ui.waitForIdle()
            ui.onNodeWithText("已切回中继").assertIsDisplayed()

            ui.onNodeWithText("连接设置").performClick()
            assertEquals("m1", connectionOpened)
        } finally {
            remote.close()
        }
    }

    @Test
    fun dirtySheetConfirmsDiscardOnDismissIncludingDynamicDirtyTransition() {
        var dirty by mutableStateOf(false)
        var closes = 0
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                Sheet(onClose = { closes++ }, dirty = dirty) {
                    Text("表单内容")
                }
            }
        }
        ui.waitForIdle()
        dirty = true
        ui.waitForIdle()

        // Back asks as well, and the sheet is still there afterwards.
        ui.runOnUiThread { (ShadowDialog.getLatestDialog() as ComponentDialog).onBackPressedDispatcher.onBackPressed() }
        ui.waitForIdle()
        ui.onNodeWithText("继续编辑").performClick()
        ui.onNodeWithText("表单内容").assertIsDisplayed()

        val scrimMatcher = hasClickAction().and(
            SemanticsMatcher("sheet scrim") { node ->
                node.config.getOrNull(SemanticsProperties.ContentDescription)?.any { desc ->
                    desc.contains("sheet", ignoreCase = true) ||
                        desc.contains("关闭") ||
                        desc.contains("close", ignoreCase = true)
                } == true
            },
        )
        ui.onNode(scrimMatcher).performClick()
        ui.waitForIdle()
        ui.onNodeWithText("放弃还没保存的修改？").assertIsDisplayed()
        ui.onNodeWithText("继续编辑").performClick()
        assertEquals(0, closes)
        ui.onAllNodesWithText("放弃还没保存的修改？").assertCountEquals(0)
        ui.onNode(scrimMatcher).performClick()
        ui.waitForIdle()
        ui.onNodeWithText("放弃修改").performClick()
        assertEquals(1, closes)
    }

    @Test
    fun approvalDockShowsAllLinesOfShortMultilineCommandAndRendersCoreActions() {
        val sixShortLines = "echo line1\necho line2\necho line3\necho line4\necho line5\nrm -rf /tmp/danger"
        assertTrue(sixShortLines.length <= 240)
        val vm = SessionViewModel.newBuilder()
            .setSessionId("s-short-multi")
            .setDock(
                SessionDockView.newBuilder()
                    .setHasItem(true)
                    .setKind(SessionDockKind.SESSION_DOCK_KIND_APPROVAL)
                    .setItemId("a-short-multi")
                    .setFoldKey("s-short-multi|approval|a-short-multi")
                    .setTitle(coreLit("审批"))
                    .setApproval(
                        SessionApprovalDockView.newBuilder()
                            .setApprovalId("a-short-multi")
                            .setBody(sixShortLines)
                            .setDenyReasonPlaceholder(coreLit("原因"))
                            .setDockActions(
                                io.github.lewin671.remoteagent.core.proto.ApprovalActionsView.newBuilder()
                                    .setBodyVersion("v1")
                                    .setNeedScrollToView(true)
                                    .setShowExpand(true)
                                    .setAllowEnabled(false),
                            ),
                    ),
            )
            .build()
        val remote = Remote(Account("http://127.0.0.1:1", "test"), Api.defaultHttp())
        var fullOpened = ""
        try {
            ui.setContent {
                RaTheme(ThemeMode.LIGHT) {
                    CompositionLocalProvider(LocalRemote provides remote, LocalDockMax provides 140.dp) {
                        ApprovalDock(sid = "s-short-multi", vm = vm, onFull = { fullOpened = it })
                    }
                }
            }
            ui.waitForIdle()
            val layouts = mutableListOf<TextLayoutResult>()
            ui.onNodeWithTag("command").fetchSemanticsNode()
                .config[SemanticsActions.GetTextLayoutResult].action?.invoke(layouts)
            assertTrue("expected text layout result", layouts.isNotEmpty())
            assertFalse("6th line must not be truncated by CARD_LINES", layouts.first().hasVisualOverflow)
            assertTrue("all 6 lines must be laid out", layouts.first().lineCount >= 6)
            // Dock renders Core's scroll-to-view gate and 展开 link directly.
            ui.onNodeWithText("往下看完整内容").assertIsDisplayed()
            ui.onNodeWithText("展开全文").assertIsDisplayed().performClick()
            assertEquals("a-short-multi", fullOpened)
        } finally {
            remote.close()
        }
    }

    @Test
    fun approvalDockAllowsShortCommandFromCoreActions() {
        val vm = SessionViewModel.newBuilder()
            .setSessionId("s-short-ok")
            .setDock(
                SessionDockView.newBuilder()
                    .setHasItem(true)
                    .setKind(SessionDockKind.SESSION_DOCK_KIND_APPROVAL)
                    .setItemId("a-short-ok")
                    .setFoldKey("s-short-ok|approval|a-short-ok")
                    .setTitle(coreLit("审批"))
                    .setApproval(
                        SessionApprovalDockView.newBuilder()
                            .setApprovalId("a-short-ok")
                            .setBody("echo ok")
                            .setAlwaysLabel(coreLit("总是允许"))
                            .setDenyReasonPlaceholder(coreLit("原因"))
                            .setDockActions(
                                io.github.lewin671.remoteagent.core.proto.ApprovalActionsView.newBuilder()
                                    .setBodyVersion("v1")
                                    .setAllowEnabled(true)
                                    .setShowAlwaysAllow(true),
                            ),
                    ),
            )
            .build()
        val remote = Remote(Account("http://127.0.0.1:1", "test"), Api.defaultHttp())
        try {
            ui.setContent {
                RaTheme(ThemeMode.LIGHT) {
                    CompositionLocalProvider(LocalRemote provides remote, LocalDockMax provides 240.dp) {
                        ApprovalDock(sid = "s-short-ok", vm = vm, onFull = {})
                    }
                }
            }
            ui.waitForIdle()
            ui.onNodeWithText("允许").assertIsDisplayed().assertIsEnabled()
            ui.onNodeWithText("总是允许").assertIsDisplayed()
            ui.onAllNodesWithText("往下看完整内容").assertCountEquals(0)
            ui.onAllNodesWithText("展开全文").assertCountEquals(0)
        } finally {
            remote.close()
        }
    }

    @Test
    fun timelineInputStateRendersCoreTerminalAndRestoreActions() {
        val needsTerminalItem = SessionTimelineItem.newBuilder()
            .setId("is:nt1")
            .setInputState(
                SessionInputStateItem.newBuilder()
                    .setRequestId("nt1")
                    .setPreview("rerun tests")
                    .setStatusText(coreLit("写入终端失败"))
                    .setTone(SessionTrayTone.SESSION_TRAY_TONE_ORANGE)
                    .setCanRestore(true)
                    .setCanOpenTerminal(true),
            )
            .build()
        var terminalClicks = 0
        var restoredId = ""
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                TimelineItemView(
                    item = needsTerminalItem,
                    onRestoreInput = { restoredId = it },
                    onTerminalPopup = { terminalClicks++ },
                )
            }
        }
        ui.waitForIdle()
        ui.onNodeWithText("去终端").assertIsDisplayed().performClick()
        ui.onNodeWithText("放回输入框").assertIsDisplayed().performClick()
        assertEquals(1, terminalClicks)
        assertEquals("nt1", restoredId)
    }

    @Test
    fun sessionMenuForkKeepsMenuOpenUntilForkSucceeds() {
        val baseVm = ScreenGoldenLoader.sessionView("session_approval_flow", "pendingApprovalDock")
        val forkItem = SessionMenuItemView.newBuilder()
            .setKind(SessionMenuItemKind.SESSION_MENU_ITEM_KIND_FORK)
            .setGroup(1)
            .setLabel(coreLit("分叉会话"))
            .setEnabled(true)
            .setKeepMenuOpen(true)
            .build()
        val initialVm = baseVm.toBuilder()
            .setActions(
                SessionActionsView.newBuilder()
                    .addMenuItems(forkItem)
                    .setFork(SessionCommandState.newBuilder().setSucceededSeq(0L)),
            )
            .build()
        val succeededVm = initialVm.toBuilder()
            .setActions(
                initialVm.actions.toBuilder()
                    .setFork(SessionCommandState.newBuilder().setSucceededSeq(1L)),
            )
            .build()
        val state = RemoteState(
            conn = ConnState.ONLINE,
            link = Link.ONLINE,
            loaded = true,
            synced = true,
            machines = mapOf("m1" to MachineView("m1", online = true, lastSeenMs = 0L)),
        )
        val remote = Remote(Account("http://127.0.0.1:1", "test"), Api.defaultHttp())
        val nav = Nav({}, {}, {}, {}, {}, {}, {}, {}, { _, _ -> }, {}, {}, {})
        try {
            remote.showForTest(state, sessions = mapOf(initialVm.sessionId to initialVm))
            ui.setContent {
                RaTheme(ThemeMode.LIGHT) {
                    CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav) {
                        Box(Modifier.fillMaxSize()) {
                            SessionScreen(initialVm.sessionId)
                        }
                    }
                }
            }
            ui.waitForIdle()
            ui.onNodeWithContentDescription("更多").assertIsDisplayed().performClick()
            ui.waitForIdle()
            ui.onNodeWithText("分叉会话").assertIsDisplayed().performClick()
            ui.waitForIdle()
            // keepMenuOpen=true must keep the menu sheet open to show in-flight/error state.
            ui.onNodeWithText("分叉会话").assertIsDisplayed()

            // Advancing fork.succeededSeq closes the menu sheet.
            ui.runOnIdle { remote.showForTest(state, sessions = mapOf(succeededVm.sessionId to succeededVm)) }
            ui.waitForIdle()
            ui.onAllNodesWithText("分叉会话").assertCountEquals(0)
        } finally {
            remote.close()
        }
    }
}
