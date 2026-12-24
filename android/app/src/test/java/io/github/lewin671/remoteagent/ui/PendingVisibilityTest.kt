package io.github.lewin671.remoteagent.ui

import android.app.Application
import android.view.View
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.height
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.unit.dp
import androidx.core.view.updateLayoutParams
import io.github.lewin671.remoteagent.core.*
import io.github.lewin671.remoteagent.core.proto.*
import io.github.lewin671.remoteagent.data.ThemeMode
import io.github.lewin671.remoteagent.proto.*
import org.junit.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class PendingVisibilityTest {
    @get:Rule(order = -1) val hangGuard = io.github.lewin671.remoteagent.hangGuard()
    @get:Rule(order = 0) val appFixture = io.github.lewin671.remoteagent.RaAppTestRule(preparePendingStore = true)
    @get:Rule(order = 1) val ui = createComposeRule()
    @get:Rule(order = 2) val appJobs = appFixture.stopJobs(ui)
    private val remote = Remote(Account("http://127.0.0.1:1", "test-client"), Api.defaultHttp())
    private val session = SessionView("s", "m", Session.newBuilder().setId("s").setCwd("/example/demo").setAgent(Agent.AGENT_CODEX).setStatus(SessionStatus.SESSION_STATUS_RUNNING).build())
    private val state = RemoteState(conn = io.github.lewin671.remoteagent.core.ConnState.ONLINE, loaded = true, machines = mapOf("m" to MachineView("m", true, 0)), sessions = mapOf("s" to session))

    @After fun close() { remote.close() }

    private fun vmWithTray(item: SessionTrayItemView?, paused: Boolean = false): SessionViewModel {
        val tl = SessionTimelineView.newBuilder().setLoaded(true)
        for (i in 1..12) {
            tl.addItems(
                SessionTimelineItem.newBuilder()
                    .setId("e$i").setSeq(i.toLong())
                    .setAgentMessage(SessionAgentMessageItem.newBuilder().setMarkdown("Reply $i\nA second line of history.")),
            )
        }
        val composer = SessionComposerView.newBuilder().setEnabled(true).setHasActiveTurn(true)
        if (item != null) {
            val gKind = if (paused) SessionTrayGroupKind.SESSION_TRAY_GROUP_KIND_PAUSED else SessionTrayGroupKind.SESSION_TRAY_GROUP_KIND_QUEUE
            val gKey = if (paused) UiMessages.queueGroupPaused().key else UiMessages.queueDividerAfterTurn().key
            composer.setTrayVisible(true)
            composer.setPendingTray(
                SessionPendingTrayView.newBuilder()
                    .setTotalCount(1)
                    .addOrderedItems(item)
                    .addGroups(
                        SessionTrayGroupView.newBuilder()
                            .setKind(gKind)
                            .setTitle(Text.newBuilder().setKey(gKey))
                            .addItems(item),
                    ),
            )
        }
        return SessionViewModel.newBuilder()
            .setSessionId("s")
            .setHeader(SessionHeaderView.newBuilder().setFound(true).setMachineId("m").setComputerOnline(true).setAgent(Agent.AGENT_CODEX).setAgentName("Codex"))
            .setComposer(composer)
            .setTimeline(tl)
            .build()
    }

    @Test fun dockedTrayAndGrowingActionsStayInShortViewport() {
        val baseVm = vmWithTray(null)
        remote.showForTest(state, sessions = mapOf("s" to baseVm))
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides Nav({}, {}, {}, {}, {}, {}, {}, {}, { _, _ -> }, {}, {}, {})) {
                    val vm by remote.watchSession("s").collectAsState(initial = baseVm)
                    Box(Modifier.height(360.dp)) {
                        ChatPane("s", vm, Modifier, {}, { _, _ -> }, {})
                    }
                }
            }
        }
        io.github.lewin671.remoteagent.awaitUiCondition(ui) {
            ui.onAllNodesWithText("Reply 12", substring = true).fetchSemanticsNodes().isNotEmpty()
        }
        ui.waitForIdle()
        val queued = SessionTrayItemView.newBuilder()
            .setRequestId("queued")
            .setGroup(SessionTrayGroupKind.SESSION_TRAY_GROUP_KIND_QUEUE)
            .setTone(SessionTrayTone.SESSION_TRAY_TONE_NEUTRAL)
            .setText("Queued message line")
            .setBodyText(Text.newBuilder().setLiteral("Queued message line"))
            .setMode(SendMode.SEND_MODE_QUEUE)
            .setCanCancel(true)
            .setCanPromote(true)
            .setCanRestore(true)
            .build()
        ui.runOnIdle { remote.showForTest(state, sessions = mapOf("s" to vmWithTray(queued, paused = false))) }
        ui.waitForIdle()
        ui.onNodeWithText("Queued message line", substring = true).assertIsDisplayed()
        ui.onNodeWithText("立即插入").assertIsDisplayed()
        ui.onNodeWithText("编辑").assertIsDisplayed()
        ui.onNodeWithText("删除").assertIsDisplayed()
        val paused = queued.toBuilder()
            .setGroup(SessionTrayGroupKind.SESSION_TRAY_GROUP_KIND_PAUSED)
            .setCanResume(true)
            .setCanPromote(false)
            .build()
        ui.runOnIdle { remote.showForTest(state, sessions = mapOf("s" to vmWithTray(paused, paused = true))) }
        ui.waitForIdle()
        ui.onNodeWithText("发送", substring = false).assertIsDisplayed()
        ui.onNodeWithText("删除").assertIsDisplayed()
    }

    @Test fun theEndStaysInViewWhenTheListGetsShorter() {
        val vm = vmWithTray(null)
        lateinit var root: View
        remote.showForTest(state, sessions = mapOf("s" to vm))
        ui.setContent {
            root = LocalView.current
            RaTheme(ThemeMode.LIGHT) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides Nav({}, {}, {}, {}, {}, {}, {}, {}, { _, _ -> }, {}, {}, {})) {
                    ChatPane("s", vm, Modifier, {}, { _, _ -> }, {})
                }
            }
        }
        ui.waitForIdle()
        ui.onNodeWithText("Reply 12", substring = true).assertIsDisplayed()
        // The window itself gets shorter, as it does under a keyboard: rows leave the list in the
        // layout pass that changes its height.
        val before = root.height
        ui.runOnUiThread { (root.parent as View).updateLayoutParams { height = before * 2 / 3 } }
        ui.waitForIdle()
        Assert.assertTrue(root.height < before)
        ui.onNodeWithText("Reply 12", substring = true).assertIsDisplayed()
    }

    @Test fun editWithNonEmptyDraftShowsConflictDialogAndSupportsMergeReplaceCancel() {
        val steer = SessionTrayItemView.newBuilder()
            .setRequestId("req-edit")
            .setGroup(SessionTrayGroupKind.SESSION_TRAY_GROUP_KIND_STEER)
            .setTone(SessionTrayTone.SESSION_TRAY_TONE_NEUTRAL)
            .setDot(SessionTrayDot.SESSION_TRAY_DOT_PULSING)
            .setStatusText(Text.newBuilder().setKey(UiMessages.queueStatusSteer().key))
            .setText("待插入消息")
            .setBodyText(Text.newBuilder().setLiteral("待插入消息"))
            .setMode(SendMode.SEND_MODE_STEER)
            .setCanCancel(true)
            .setCanRestore(true)
            .build()
        val vm = vmWithTray(steer).toBuilder()
            .setComposer(
                vmWithTray(steer).composer.toBuilder()
                    .setCanSend(true)
                    .setDraft(
                        AttachmentDraftView.newBuilder()
                            .setText("当前草稿")
                            .setTextRevision(1),
                    ),
            )
            .build()
        remote.showForTest(state, sessions = mapOf("s" to vm))
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides Nav({}, {}, {}, {}, {}, {}, {}, {}, { _, _ -> }, {}, {}, {})) {
                    Box(Modifier.height(520.dp)) {
                        ChatPane("s", vm, Modifier, {}, { _, _ -> }, {})
                    }
                }
            }
        }
        ui.waitForIdle()
        ui.onNodeWithText("编辑").performClick()
        ui.waitForIdle()
        ui.onNodeWithText("输入框里还有未发送的内容").assertIsDisplayed()
        ui.onNodeWithText("合并到输入框").assertIsDisplayed()
        ui.onNodeWithText("替换当前草稿").assertIsDisplayed()
        ui.onNodeWithText("取消").performClick()
        ui.waitForIdle()
        ui.onNodeWithText("输入框里还有未发送的内容").assertDoesNotExist()
    }

    @Test fun quietScheduledGroupReportsToggleToChatContext() {
        val toggled = mutableListOf<String>()
        val item = SessionTimelineItem.newBuilder()
            .setId("grp-1")
            .setQuietScheduledGroup(
                SessionQuietScheduledGroupItem.newBuilder()
                    .setGroupId("grp-1")
                    .setTitle(Text.newBuilder().setLiteral("2 quiet runs"))
                    .setExpanded(false),
            )
            .build()
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                CompositionLocalProvider(LocalChat provides ChatContext(sid = "s", onToggleGroup = { toggled += it })) {
                    TimelineItemView(item)
                }
            }
        }
        ui.onNodeWithText("2 quiet runs").performClick()
        Assert.assertEquals(listOf("grp-1"), toggled)
    }
}
