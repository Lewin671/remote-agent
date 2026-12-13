package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.core.showForTest

import android.app.Application
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasScrollToIndexAction
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToIndex
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipeDown
import io.github.lewin671.remoteagent.RaAppTestRule
import io.github.lewin671.remoteagent.core.Account
import io.github.lewin671.remoteagent.core.Api
import io.github.lewin671.remoteagent.core.ConnState
import io.github.lewin671.remoteagent.core.Link
import io.github.lewin671.remoteagent.core.MachineView
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.RemoteState
import io.github.lewin671.remoteagent.core.coreTextToMessageText
import io.github.lewin671.remoteagent.core.proto.SessionCapabilitiesView
import io.github.lewin671.remoteagent.core.proto.SessionComposerView
import io.github.lewin671.remoteagent.core.proto.SessionDisplayStatus
import io.github.lewin671.remoteagent.core.proto.SessionHeaderView
import io.github.lewin671.remoteagent.core.proto.SessionPendingTrayView
import io.github.lewin671.remoteagent.core.proto.SessionTimelineItem
import io.github.lewin671.remoteagent.core.proto.SessionTimelineView
import io.github.lewin671.remoteagent.core.proto.SessionTrayGroupKind
import io.github.lewin671.remoteagent.core.proto.SessionTrayGroupView
import io.github.lewin671.remoteagent.core.proto.SessionTrayItemView
import io.github.lewin671.remoteagent.core.proto.SessionTrayTone
import io.github.lewin671.remoteagent.core.proto.SessionUserMessageItem
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import io.github.lewin671.remoteagent.core.proto.Text
import io.github.lewin671.remoteagent.data.ThemeMode
import io.github.lewin671.remoteagent.proto.Agent
import io.github.lewin671.remoteagent.proto.InputStatus
import io.github.lewin671.remoteagent.proto.SendMode
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.robolectric.annotation.Config

@org.junit.runner.RunWith(org.robolectric.RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class SessionViewTest {
    @get:Rule(order = -1) val hangGuard = io.github.lewin671.remoteagent.hangGuard()
    @get:Rule(order = 0) val appFixture = RaAppTestRule(preparePendingStore = true)
    @get:Rule(order = 1) val sessionMessages = SessionMessageContextRule()
    @get:Rule(order = 2) val ui = createComposeRule()
    @get:Rule(order = 3) val appJobs = appFixture.stopJobs(ui)

    @Test
    fun coreSessionGoldensRenderDockComposerTimelineAndWindowedHistory() {
        val approval = ScreenGoldenLoader.sessionView("session_approval_flow", "pendingApprovalDock")
        val question = ScreenGoldenLoader.sessionView("session_question_plan", "questionStep0")
        val plan = ScreenGoldenLoader.sessionView("session_question_plan", "planDockOpen")
        val queueRetry = ScreenGoldenLoader.sessionView("session_queue_retry", "queuedPendingAndFailedOutgoing")
        val longTail = ScreenGoldenLoader.sessionView("session_long_window", "tail10")
        val cliErr = ScreenGoldenLoader.sessionView("session_cli_error_turn", "cliErrorTurns")
        val folded = ScreenGoldenLoader.sessionView("session_scheduled_fold", "foldedQuietRuns")

        val remote = Remote(Account("http://127.0.0.1:1", "test"), Api.defaultHttp())
        val nav = Nav({}, {}, {}, {}, {}, {}, {}, {}, { _, _ -> }, {}, {}, {})
        try {
            val st = RemoteState(
                conn = ConnState.ONLINE,
                link = Link.ONLINE,
                loaded = true,
                synced = true,
                machines = mapOf("m1" to MachineView("m1", true, 0)),
            )
            remote.showForTest(st, sessions = mapOf(approval.sessionId to approval))
            ui.setContent {
                RaTheme(ThemeMode.LIGHT) {
                    CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav) {
                        Box(Modifier.fillMaxSize()) {
                            SessionScreen(approval.sessionId)
                        }
                    }
                }
            }
            ui.waitForIdle()
            ui.onNodeWithText("Approval test").assertIsDisplayed()
            ui.onNodeWithText("允许").assertIsDisplayed()

            ui.runOnIdle { remote.showForTest(st, sessions = mapOf(approval.sessionId to question)) }
            ui.waitForIdle()
            ui.onNodeWithText(question.dock.question.question.questionText, substring = true).assertIsDisplayed()

            ui.runOnIdle { remote.showForTest(st, sessions = mapOf(approval.sessionId to plan)) }
            ui.waitForIdle()
            ui.onAllNodesWithText(plan.dock.plan.markdown.lines().first().trimStart('#', ' '), substring = true)[0].assertIsDisplayed()

            ui.runOnIdle { remote.showForTest(st, sessions = mapOf(approval.sessionId to queueRetry)) }
            ui.waitForIdle()
            if (queueRetry.composer.pendingTray.orderedItemsCount > 0) {
                ui.onNodeWithText(queueRetry.composer.pendingTray.getOrderedItems(0).text, substring = true).assertIsDisplayed()
            }

            ui.runOnIdle { remote.showForTest(st, sessions = mapOf(approval.sessionId to longTail)) }
            ui.waitForIdle()
            if (longTail.timeline.canLoadEarlier) {
                ui.onNode(hasScrollToIndexAction()).performScrollToIndex(0)
                ui.onNodeWithText("更早").assertDoesNotExist()
            }

            ui.runOnIdle { remote.showForTest(st, sessions = mapOf(approval.sessionId to cliErr)) }
            ui.waitForIdle()
            val errLine = cliErr.timeline.itemsList.first { it.hasErrorLine() }
            assertEquals(true, errLine.errorLine.rawReason.isNotEmpty() || errLine.errorLine.hasText())

            ui.runOnIdle { remote.showForTest(st, sessions = mapOf(approval.sessionId to folded)) }
            ui.waitForIdle()
            val foldedTopOffset =
                if (folded.timeline.loadingEarlier || folded.timeline.hasTopBanner() || folded.timeline.canLoadEarlier) 1 else 0
            val quietIdx = folded.timeline.itemsList.indexOfFirst { it.hasQuietScheduledGroup() } + foldedTopOffset
            ui.onNode(hasScrollToIndexAction()).performScrollToIndex(quietIdx)
            val quiet = folded.timeline.itemsList.first { it.hasQuietScheduledGroup() }
            val quietLabel = coreTextToMessageText(quiet.quietScheduledGroup.title).resolve(::messageTextForTest)
            ui.onNodeWithText(quietLabel, substring = true).performClick()

            // The agent's short push renders as a one-line receipt.
            val receiptIdx = folded.timeline.itemsList.indexOfFirst { it.hasNotifyReceipt() } + foldedTopOffset
            ui.onNode(hasScrollToIndexAction()).performScrollToIndex(receiptIdx)
            ui.onNodeWithText(" · Disk warning sent", substring = true).assertIsDisplayed()
        } finally {
            remote.close()
        }
    }

    @Test
    fun pendingTrayRendersGroupHeaderAndOriginOnce() {
        val origin = Text.newBuilder().setLiteral("MyPhone").build()
        val item = SessionTrayItemView.newBuilder()
            .setRequestId("req-1")
            .setGroup(SessionTrayGroupKind.SESSION_TRAY_GROUP_KIND_STEER)
            .setTone(SessionTrayTone.SESSION_TRAY_TONE_NEUTRAL)
            .setShowSpinner(true)
            .setStatusText(Text.newBuilder().setKey("queue.status_steer"))
            .setText("hi")
            .setBodyText(Text.newBuilder().setLiteral("hi"))
            .setMode(SendMode.SEND_MODE_STEER)
            .setSourceLabel(origin)
            .setCanCancel(true)
            .setCanRestore(true)
            .setHasExpandActions(true)
            .build()
        val tray = SessionPendingTrayView.newBuilder()
            .setTotalCount(1)
            .addOrderedItems(item)
            .addGroups(
                SessionTrayGroupView.newBuilder()
                    .setKind(SessionTrayGroupKind.SESSION_TRAY_GROUP_KIND_STEER)
                    .setTone(SessionTrayTone.SESSION_TRAY_TONE_NEUTRAL)
                    .setTitle(Text.newBuilder().setKey("queue.group_steer"))
                    .setHeaderText(Text.newBuilder().setKey("queue.group_steer"))
                    .setTotalCount(1)
                    .addItems(item),
            )
            .build()
        val vm = SessionViewModel.newBuilder()
            .setSessionId("s-pending-cap")
            .setHeader(
                SessionHeaderView.newBuilder()
                    .setFound(true)
                    .setLiveLoaded(true)
                    .setTitle(Text.newBuilder().setLiteral("Pending test"))
                    .setAgent(Agent.AGENT_ANTIGRAVITY)
                    .setAgentName("Antigravity")
                    .setStatus(SessionDisplayStatus.SESSION_DISPLAY_STATUS_RUNNING)
                    .setStatusText(Text.newBuilder().setKey("list_state.running"))
                    .setMachineId("m1")
                    .setComputerOnline(true)
                    .setCapabilities(SessionCapabilitiesView.newBuilder().setCanSend(true).setTerminalAvailable(true)),
            )
            .setComposer(
                SessionComposerView.newBuilder()
                    .setEnabled(true)
                    .setTrayVisible(true)
                    .setPendingTray(tray),
            )
            .setTimeline(SessionTimelineView.newBuilder().setLoaded(true))
            .build()

        val remote = Remote(Account("http://127.0.0.1:1", "test"), Api.defaultHttp())
        val nav = Nav({}, {}, {}, {}, {}, {}, {}, {}, { _, _ -> }, {}, {}, {})
        try {
            val st = RemoteState(
                conn = ConnState.ONLINE,
                link = Link.ONLINE,
                loaded = true,
                synced = true,
                machines = mapOf("m1" to MachineView("m1", true, 0)),
            )
            remote.showForTest(st, sessions = mapOf("s-pending-cap" to vm))
            ui.setContent {
                RaTheme(ThemeMode.LIGHT) {
                    CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav) {
                        Box(Modifier.fillMaxSize()) {
                            SessionScreen("s-pending-cap")
                        }
                    }
                }
            }
            ui.waitForIdle()
            ui.onNodeWithText("MyPhone · hi").assertIsDisplayed()
            ui.onNodeWithText("本步后插入").assertIsDisplayed()
        } finally {
            remote.close()
        }
    }

    @Test
    fun scrollingNearTopAutoLoadsEarlierOncePerCountAndShowsLoadingOrRetry() {
        fun timelineVm(
            firstSeq: Long,
            lastSeq: Long,
            canLoadEarlier: Boolean = false,
            canAutoLoadEarlier: Boolean = canLoadEarlier,
            loadingEarlier: Boolean = false,
            topBannerKey: String? = null,
            bottomBannerKey: String? = null,
        ): SessionViewModel {
            val tl = SessionTimelineView.newBuilder()
                .setLoaded(true)
                .setCanLoadEarlier(canLoadEarlier)
                .setCanAutoLoadEarlier(canAutoLoadEarlier)
                .setLoadingEarlier(loadingEarlier)
                .setWindowFirstSeq(firstSeq)
                .setWindowLastSeq(lastSeq)
                .setTotalItems((lastSeq - firstSeq + 1).toInt() + if (canLoadEarlier || loadingEarlier) 20 else 0)
            if (canLoadEarlier) tl.setLoadEarlierLabel(Text.newBuilder().setKey("session.load_earlier_messages"))
            if (loadingEarlier) tl.setLoadingEarlierLabel(Text.newBuilder().setKey("session.loading_earlier"))
            if (topBannerKey != null) {
                tl.setTopBanner(
                    io.github.lewin671.remoteagent.core.proto.SessionTimelineBannerView.newBuilder()
                        .setText(Text.newBuilder().setKey(topBannerKey))
                        .setCanRetry(true)
                        .setRetryLabel(Text.newBuilder().setKey("common.retry")),
                )
            }
            if (bottomBannerKey != null) {
                tl.setBottomBanner(
                    io.github.lewin671.remoteagent.core.proto.SessionTimelineBannerView.newBuilder()
                        .setText(Text.newBuilder().setKey(bottomBannerKey))
                        .setCanRetry(true)
                        .setRetryLabel(Text.newBuilder().setKey("common.retry")),
                )
            }
            for (seq in firstSeq..lastSeq) {
                tl.addItems(
                    SessionTimelineItem.newBuilder()
                        .setId("m-$seq")
                        .setSeq(seq)
                        .setUserMessage(SessionUserMessageItem.newBuilder().setText("Message $seq\nLine 2\nLine 3")),
                )
            }
            return SessionViewModel.newBuilder()
                .setSessionId("s-auto-earlier")
                .setHeader(
                    SessionHeaderView.newBuilder()
                        .setFound(true)
                        .setLiveLoaded(true)
                        .setTitle(Text.newBuilder().setLiteral("Auto earlier"))
                        .setAgent(Agent.AGENT_CODEX)
                        .setAgentName("Codex")
                        .setStatus(SessionDisplayStatus.SESSION_DISPLAY_STATUS_IDLE)
                        .setStatusText(Text.newBuilder().setKey("list_state.idle"))
                        .setMachineId("m1")
                        .setComputerOnline(true)
                        .setCapabilities(SessionCapabilitiesView.newBuilder().setCanSend(true)),
                )
                .setComposer(SessionComposerView.newBuilder().setEnabled(true))
                .setTimeline(tl)
                .build()
        }

        val remote = Remote(Account("http://127.0.0.1:1", "test"), Api.defaultHttp())
        val nav = Nav({}, {}, {}, {}, {}, {}, {}, {}, { _, _ -> }, {}, {}, {})
        var currentVm by mutableStateOf(timelineVm(firstSeq = 21, lastSeq = 50, canLoadEarlier = true))
        var loadCalls = 0
        var retryCalls = 0
        try {
            ui.setContent {
                RaTheme(ThemeMode.LIGHT) {
                    CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav) {
                        Box(Modifier.fillMaxSize()) {
                            ChatPane(
                                sid = "s-auto-earlier",
                                vm = currentVm,
                                modifier = Modifier.fillMaxSize(),
                                onTerminal = {},
                                onLoadEarlierWindow = { _, _ -> loadCalls++ },
                                onScheduleRevealed = {},
                                onRetryHistory = { retryCalls++ },
                            )
                        }
                    }
                }
            }
            ui.waitForIdle()
            assertEquals(0, loadCalls)
            ui.onNodeWithText("更早").assertDoesNotExist()

            // Scrolling near the top triggers loading once for this item count.
            ui.onNode(hasScrollToIndexAction()).performScrollToIndex(0)
            ui.waitForIdle()
            assertEquals(1, loadCalls)
            ui.onNodeWithText("更早").assertDoesNotExist()

            // Scrolling near the top again at the same item count does not loop.
            ui.onNode(hasScrollToIndexAction()).performScrollToIndex(1)
            ui.waitForIdle()
            ui.onNode(hasScrollToIndexAction()).performScrollToIndex(0)
            ui.waitForIdle()
            assertEquals(1, loadCalls)

            // Backfilling shows the loading-earlier indicator at the top.
            ui.runOnIdle {
                currentVm = timelineVm(firstSeq = 21, lastSeq = 50, loadingEarlier = true)
            }
            ui.waitForIdle()
            ui.onNode(hasScrollToIndexAction()).performScrollToIndex(0)
            ui.waitForIdle()
            ui.onNodeWithText("正在读取更早的记录…").assertIsDisplayed()
            assertEquals(1, loadCalls)

            // Merging earlier items removes the loading row; the message that sat below it
            // keeps its on-screen position instead of sliding up by the row's height.
            // A real drag stops bottom-following, as a user's scroll to the top would.
            ui.onNode(hasScrollToIndexAction()).performTouchInput { swipeDown() }
            ui.waitForIdle()
            val anchorTop = ui.onNodeWithText("Message 21", substring = true).fetchSemanticsNode().boundsInRoot.top
            ui.runOnIdle {
                currentVm = timelineVm(firstSeq = 1, lastSeq = 50)
            }
            ui.waitForIdle()
            ui.onNodeWithText("正在读取更早的记录…").assertDoesNotExist()
            val mergedTop = ui.onNodeWithText("Message 21", substring = true).fetchSemanticsNode().boundsInRoot.top
            assertEquals(anchorTop, mergedTop, 1f)
            assertEquals(1, loadCalls)

            // Earlier-load failure pauses auto-load and shows an explicit retry action at the top.
            ui.runOnIdle {
                currentVm = timelineVm(
                    firstSeq = 21,
                    lastSeq = 50,
                    topBannerKey = "errors.history_could_not_continue_loading_retry",
                )
            }
            ui.waitForIdle()
            ui.onNode(hasScrollToIndexAction()).performScrollToIndex(0)
            ui.waitForIdle()
            assertEquals(1, loadCalls)
            assertEquals(0, retryCalls)
            ui.onNodeWithText("重试").assertIsDisplayed().performClick()
            ui.waitForIdle()
            assertEquals(1, loadCalls)
            assertEquals(1, retryCalls)

            // Tail catch-up failure renders at the bottom, not the top, even when earlier messages exist.
            ui.runOnIdle {
                currentVm = timelineVm(
                    firstSeq = 21,
                    lastSeq = 50,
                    canLoadEarlier = true,
                    canAutoLoadEarlier = false,
                    bottomBannerKey = "errors.history_could_not_continue_loading_retry",
                )
            }
            ui.waitForIdle()
            ui.onNode(hasScrollToIndexAction()).performScrollToIndex(0)
            ui.waitForIdle()
            ui.onNodeWithText("重试").assertDoesNotExist()
            ui.onNode(hasScrollToIndexAction()).performScrollToIndex(31)
            ui.waitForIdle()
            ui.onNodeWithText("重试").assertIsDisplayed().performClick()
            ui.waitForIdle()
            assertEquals(2, retryCalls)
        } finally {
            remote.close()
        }
    }
}
