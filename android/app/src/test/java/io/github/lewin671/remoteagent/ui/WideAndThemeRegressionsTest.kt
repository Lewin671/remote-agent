package io.github.lewin671.remoteagent.ui

import android.app.Application
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Typeface
import android.provider.Settings
import android.view.View
import androidx.activity.ComponentActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.InputMode
import androidx.compose.ui.input.InputModeManager
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.platform.LocalInputModeManager
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performKeyInput
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.pressKey
import androidx.compose.ui.test.withKeyDown
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.RaAppTestRule
import io.github.lewin671.remoteagent.core.Account
import io.github.lewin671.remoteagent.core.Api
import io.github.lewin671.remoteagent.core.ConnState
import io.github.lewin671.remoteagent.core.Link
import io.github.lewin671.remoteagent.core.MachineView
import io.github.lewin671.remoteagent.core.PEER_PROTOCOL_VERSION
import io.github.lewin671.remoteagent.core.PagedList
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.RemoteState
import io.github.lewin671.remoteagent.core.flushMailboxForTest
import io.github.lewin671.remoteagent.core.showForTest
import io.github.lewin671.remoteagent.core.proto.AgentOptionView
import io.github.lewin671.remoteagent.core.proto.ApprovalActionsView
import io.github.lewin671.remoteagent.core.proto.AttachmentDraftItemView
import io.github.lewin671.remoteagent.core.proto.AttachmentDraftView
import io.github.lewin671.remoteagent.core.proto.AttachmentItemKind
import io.github.lewin671.remoteagent.core.proto.AttachmentItemState
import io.github.lewin671.remoteagent.core.proto.BannerAction
import io.github.lewin671.remoteagent.core.proto.BannerView
import io.github.lewin671.remoteagent.core.proto.HomeEmptyKind
import io.github.lewin671.remoteagent.core.proto.HomeEmptyView
import io.github.lewin671.remoteagent.core.proto.HomeHeadlineView
import io.github.lewin671.remoteagent.core.proto.HomeViewModel
import io.github.lewin671.remoteagent.core.proto.NewSessionConfig
import io.github.lewin671.remoteagent.core.proto.NewSessionNoticeView
import io.github.lewin671.remoteagent.core.proto.NewSessionViewModel
import io.github.lewin671.remoteagent.core.proto.NoticeSeverity
import io.github.lewin671.remoteagent.core.proto.QuotaRowView
import io.github.lewin671.remoteagent.core.proto.QuotaTone
import io.github.lewin671.remoteagent.core.proto.ScheduleDetailViewModel
import io.github.lewin671.remoteagent.core.proto.ScheduleMachineErrorView
import io.github.lewin671.remoteagent.core.proto.SchedulesViewModel
import io.github.lewin671.remoteagent.core.proto.SessionApprovalDockView
import io.github.lewin671.remoteagent.core.proto.SessionCapabilitiesView
import io.github.lewin671.remoteagent.core.proto.SessionDockKind
import io.github.lewin671.remoteagent.core.proto.SessionDockView
import io.github.lewin671.remoteagent.core.proto.SessionPlanChoiceOptionView
import io.github.lewin671.remoteagent.core.proto.SessionPlanDockView
import io.github.lewin671.remoteagent.core.proto.SessionQuestionDockView
import io.github.lewin671.remoteagent.core.proto.SessionQuestionOptionView
import io.github.lewin671.remoteagent.core.proto.SessionQuestionStepView
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import io.github.lewin671.remoteagent.core.proto.TerminalHistoryPhase
import io.github.lewin671.remoteagent.core.proto.TerminalHistoryRun
import io.github.lewin671.remoteagent.core.proto.Text
import io.github.lewin671.remoteagent.data.ThemeMode
import io.github.lewin671.remoteagent.proto.Agent
import io.github.lewin671.remoteagent.proto.DiskStatus
import io.github.lewin671.remoteagent.proto.MachineCapabilities
import io.github.lewin671.remoteagent.proto.MachineMeta
import io.github.lewin671.remoteagent.proto.PlanChoice
import io.github.lewin671.remoteagent.proto.ResourcePressure
import io.github.lewin671.remoteagent.term.TerminalHistoryReader
import io.github.lewin671.remoteagent.term.TerminalHistoryState
import kotlinx.coroutines.Dispatchers
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

private fun lit(s: String): Text = Text.newBuilder().setLiteral(s).build()

@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "w1024dp-h768dp-xhdpi", application = Application::class)
class WideAndThemeRegressionsTest {
    @get:Rule(order = -1) val hangGuard = io.github.lewin671.remoteagent.hangGuard()
    @get:Rule(order = 0) val appFixture = RaAppTestRule(preparePendingStore = true)
    @get:Rule(order = 1) val resources = SessionMessageContextRule()
    @get:Rule(order = 2) val ui = createAndroidComposeRule<ComponentActivity>()
    @get:Rule(order = 3) val appJobs = appFixture.stopJobs(ui)

    private val remote = Remote(Account("http://127.0.0.1:1", "test-wide"), Api.defaultHttp(), dispatcher = Dispatchers.Unconfined)
    private var leftRun: Pair<String, String>? = null
    private var backCount = 0
    private val nav = Nav(
        back = { backCount++ },
        session = {},
        project = {},
        projectNew = {},
        home = {},
        settings = {},
        device = {},
        pair = {},
        approval = { _, _ -> },
        plan = {},
        newProject = {},
        leaveRun = { m, t -> leftRun = m to t },
    )

    @After
    fun tearDown() {
        OpenTerminal.requested.clear()
        Drafts.clear()
        remote.close()
    }

    /** Wide new-session landing reuses NewSessionBox/ComposeBox (files + images, Swarm, notices, Shift+Enter vs Enter, 60-char project ellipsis). */
    @Test
    fun wideNewSessionReusesComposeBoxWithAttachmentsSwarmNoticesAnd60CharHeading() {
        val longProject = "enterprise-monorepo-billing-reconciliation-service-production-v2"
        val nsVm = NewSessionViewModel.newBuilder()
            .setProjectKey("p1")
            .setProjectName(lit(longProject))
            .setMachineName("MacBook")
            .setMachineSelectable(true)
            .setCanStart(true)
            .setSupportsFiles(true)
            .setSupportsSwarm(true)
            .setSwarmEnabled(true)
            .setSwarmLabel(lit("Swarm"))
            .setSwarmA11YLabel(lit("Swarm 协作开关"))
            .setConfig(NewSessionConfig.newBuilder().setMachineId("m1").setAgent(Agent.AGENT_ANTIGRAVITY))
            .addAvailableAgents(AgentOptionView.newBuilder().setAgent(Agent.AGENT_ANTIGRAVITY).setDisplayName("Antigravity").setSelected(true))
            .addNotices(
                NewSessionNoticeView.newBuilder()
                    .setSeverity(NoticeSeverity.NOTICE_SEVERITY_WARN)
                    .setText(lit("上次选的电脑当前离线，已切到 MacBook")),
            )
            .setDraft(
                AttachmentDraftView.newBuilder()
                    .setCanAttach(true)
                    .setCanPickImages(true)
                    .setCanPickFiles(true)
                    .setFileMetadataNotice(lit("文件名与大小经中继加密传输"))
                    .addFileChips(
                        AttachmentDraftItemView.newBuilder()
                            .setItemId("att-1")
                            .setKind(AttachmentItemKind.ATTACHMENT_ITEM_KIND_FILE)
                            .setState(AttachmentItemState.ATTACHMENT_ITEM_STATE_READY)
                            .setDisplayName("spec.pdf")
                            .setNameHead("spec")
                            .setNameTail(".pdf")
                            .setStatusText(lit("42 KB"))
                            .setCanRemove(true),
                    ),
            )
            .build()

        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    Box(Modifier.width(560.dp)) {
                        NewSessionBox(
                            view = nsVm,
                            focus = false,
                            onProject = {},
                            wideLanding = true,
                            fallbackProjectTitle = longProject,
                        )
                    }
                }
            }
        }
        ui.waitForIdle()

        // Swarm toggle chip, offline notice, and draft attachment strip are all rendered via NewSessionBox/ComposeBox
        ui.onNodeWithTag("new-swarm-toggle").assertIsDisplayed()
        ui.onNodeWithText("上次选的电脑当前离线，已切到 MacBook").assertIsDisplayed()
        ui.onNodeWithText("spec", substring = true).assertIsDisplayed()

        // Tapping + opens AttachButton's menu offering BOTH Image and File (not short-circuiting to image-only)
        ui.onNodeWithContentDescription("添加附件").performClick()
        ui.onNodeWithText("照片和视频").assertIsDisplayed()
        ui.onNodeWithText("文件").assertIsDisplayed()
        ui.onAllNodesWithText("文件名与大小经中继加密传输")[0].assertIsDisplayed()
        ui.onNodeWithContentDescription("添加附件").performClick()

        // Hardware Enter inserts a newline while Ctrl+Enter triggers ComposeBox's onPreviewKeyEvent send
        val field = ui.onNode(hasSetTextAction())
        field.performClick()
        field.performTextInput("第一行\n第二行")
        ui.onNodeWithText("第一行\n第二行").assertExists()
        field.performKeyInput {
            withKeyDown(Key.CtrlLeft) { pressKey(Key.Enter) }
        }

        // 60+ char project name in narrow split-screen width ellipses cleanly without exceeding container
        val layouts = mutableListOf<TextLayoutResult>()
        ui.onNodeWithText(longProject, useUnmergedTree = true)
            .performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layouts) }
        assertEquals(1, layouts.single().lineCount)
        val projBounds = ui.onNodeWithText(longProject, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
        assertTrue("60-char project chip overflowed narrow container: $projBounds", projBounds.right <= ui.activity.window.decorView.width)
    }

    /** Wide sidebar search hides when !canFilter, auto-focuses on open, shows close button while empty, and closes on Esc or clear. */
    @Test
    fun wideSidebarSearchHidesWhenDisabledAutoFocusesAndClosesOnEscOrClear() {
        val base = ScreenGoldenLoader.homeView("home_timeline", "homeInitial")
        var vm by mutableStateOf(base.toBuilder().setCanFilter(false).setFilterQuery("").build())
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    Box(Modifier.width(292.dp)) {
                        HomeScreenContent(vm, sidebar = true)
                    }
                }
            }
        }
        ui.onNodeWithContentDescription("按标题筛选").assertDoesNotExist()

        ui.runOnIdle { vm = base.toBuilder().setCanFilter(true).setFilterQuery("").build() }
        ui.onNodeWithContentDescription("按标题筛选").assertIsDisplayed().performClick()

        // Auto-focused immediately and close button is visible even with empty input
        ui.onNodeWithTag("title-filter").assertIsFocused()
        ui.onNodeWithContentDescription("关闭").assertIsDisplayed()

        // Escape closes search and restores New Task button
        ui.onNodeWithTag("title-filter").performKeyInput { pressKey(Key.Escape) }
        ui.onNodeWithTag("title-filter").assertDoesNotExist()
        ui.onNodeWithText("新任务").assertIsDisplayed()

        // Re-open and close via the right-hand X button while empty
        ui.onNodeWithContentDescription("按标题筛选").performClick()
        ui.onNodeWithContentDescription("关闭").performClick()
        ui.onNodeWithTag("title-filter").assertDoesNotExist()
    }

    /** The empty sidebar has its own line; why it is empty and the one primary button are in the main column beside it. */
    @Test
    fun emptySidebarLeavesTheButtonToTheMainColumn() {
        val vm = HomeViewModel.newBuilder()
            .setHeadline(HomeHeadlineView.newBuilder().setTitle(lit("还没有会话")))
            .setEmpty(
                HomeEmptyView.newBuilder()
                    .setKind(HomeEmptyKind.HOME_EMPTY_KIND_NO_MACHINES)
                    .setMessage(lit("这个账户还没有电脑"))
                    .setSidebarNote(lit("还没有会话"))
                    .setCanAddDevice(true),
            )
            .build()
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    Box(Modifier.width(292.dp)) { HomeScreenContent(vm, sidebar = true) }
                }
            }
        }
        ui.onNodeWithText("还没有会话").assertIsDisplayed()
        ui.onNodeWithText("这个账户还没有电脑").assertDoesNotExist()
        ui.onNodeWithText("添加设备").assertDoesNotExist()
    }

    /** Wide sidebar displays disk reminders and prefs_load_failed / clock_skew banners at the top of the list. */
    @Test
    fun wideSidebarRendersDiskRemindersAndPrefsLoadFailedBanners() {
        val vm = ScreenGoldenLoader.homeView("home_timeline", "homeInitial").toBuilder()
            .clearBanners()
            .addBanners(
                BannerView.newBuilder()
                    .setKind("prefs_load_failed")
                    .setErrorTone(true)
                    .setShowInSidebar(false)
                    .setText(lit("项目读取失败"))
                    .setActionLabel(lit("重试"))
                    .setAction(BannerAction.BANNER_ACTION_RETRY_LOAD),
            )
            .addBanners(
                BannerView.newBuilder()
                    .setKind("clock_skew")
                    .setWarnTone(true)
                    .setShowInSidebar(true)
                    .setClockIcon(true)
                    .setText(lit("本机时间偏差较大")),
            )
            .build()
        val lowDiskMachine = MachineView(
            id = "m1",
            online = true,
            lastSeenMs = 0,
            meta = MachineMeta.newBuilder()
                .setHostname("MacBook")
                .setProtocolVersion(PEER_PROTOCOL_VERSION)
                .setCapabilities(MachineCapabilities.newBuilder().setMachineStatus(true))
                .setDiskStatus(
                    DiskStatus.newBuilder()
                        .setObservedMs(System.currentTimeMillis())
                        .setTotalBytes(100_000_000_000L)
                        .setAvailableBytes(1_500_000_000L)
                        .setPressure(ResourcePressure.RESOURCE_PRESSURE_CRITICAL),
                )
                .build(),
        )
        remote.showForTest(
            RemoteState(
                conn = ConnState.ONLINE,
                link = Link.ONLINE,
                loaded = true,
                synced = true,
                machines = mapOf("m1" to lowDiskMachine),
            ),
        )
        remote.coreHost.openSettings()
        remote.coreHost.flushMailboxForTest()

        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    Box(Modifier.width(292.dp).fillMaxSize()) {
                        HomeScreenContent(vm, sidebar = true)
                    }
                }
            }
        }
        ui.onNodeWithText("项目读取失败").assertIsDisplayed()
        ui.onNodeWithText("本机时间偏差较大").assertIsDisplayed()
        ui.onNodeWithText("MacBook", substring = true).assertIsDisplayed()
    }

    /** Standalone tablet SessionScreen inside WallBox still shows Back button; taskOwned on Terminal tab returns to Chat first on Back. */
    @Test
    fun standaloneTabletSessionInsideWallShowsBackAndTaskOwnedTerminalBackReturnsToChatFirst() {
        val base = ScreenGoldenLoader.sessionView("session_approval_flow", "pendingApprovalDock")
        val vm = base.toBuilder()
            .setHeader(
                base.header.toBuilder()
                    .setFound(true)
                    .setTaskOwned(true)
                    .setMachineId("m1")
                    .setScheduledTaskId("task-9")
                    .setCapabilities(SessionCapabilitiesView.newBuilder().setTerminalAvailable(true)),
            )
            .build()
        val st = RemoteState(
            conn = ConnState.ONLINE,
            link = Link.ONLINE,
            loaded = true,
            synced = true,
            machines = mapOf("m1" to MachineView("m1", true, 0)),
        )
        remote.showForTest(st, sessions = mapOf(vm.sessionId to vm))
        var inSessionScreen by mutableStateOf(true)
        var termTab by mutableStateOf(true)

        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    WallBox(WallKind.WIDE, Modifier.fillMaxSize()) {
                        if (inSessionScreen) {
                            SessionScreen(vm.sessionId)
                        } else {
                            androidx.activity.compose.BackHandler { if (termTab) termTab = false else nav.back() }
                            SessionTopBar(sid = vm.sessionId, vm = vm, embeddedWide = false, term = termTab)
                        }
                    }
                }
            }
        }
        ui.waitForIdle()

        // Even inside WallBox on a 1024dp tablet, standalone SessionScreen (`embedded = false`) MUST show Back!
        ui.onNodeWithContentDescription("返回").assertIsDisplayed()

        // Pressing system Back while on the Terminal tab of a taskOwned session switches back to Chat first
        ui.runOnIdle { inSessionScreen = false }
        ui.waitForIdle()
        ui.runOnIdle { ui.activity.onBackPressedDispatcher.onBackPressed() }
        ui.waitForIdle()
        assertFalse(termTab)
        assertEquals(null, leftRun)

        // Second Back press from Chat leaves the scheduled run
        ui.runOnIdle { ui.activity.onBackPressedDispatcher.onBackPressed() }
        ui.waitForIdle()
        assertEquals("m1" to "task-9", leftRun)
    }

    /** Standalone tablet ScheduleDetailScreenContent inside WallBox renders Back button. */
    @Test
    fun standaloneTabletScheduleDetailInsideWallShowsBackButton() {
        val detail = ScheduleDetailViewModel.newBuilder()
            .setFound(true)
            .setMachineId("m1")
            .setTaskId("t1")
            .setTitle("每日巡检")
            .build()
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalMessageLocale provides "zh-CN") {
                    WallBox(WallKind.WIDE, Modifier.fillMaxSize()) {
                        ScheduleDetailScreenContent(vm = detail, embedded = false)
                    }
                }
            }
        }
        ui.onNodeWithContentDescription("返回").assertIsDisplayed()
    }

    /** TerminalHistoryReader has no search input bar. */
    @Test
    fun terminalHistoryReaderOmitsSearchBar() {
        val run = TerminalHistoryRun.newBuilder().setText("hello terminal").build()
        val history = TerminalHistoryState(
            phase = TerminalHistoryPhase.TERMINAL_HISTORY_PHASE_OPEN,
            maxCells = 80,
            items = PagedList.empty<Pair<String, List<TerminalHistoryRun>>>().append(listOf("0:0" to listOf(run))),
        )
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                TerminalHistoryReader(
                    history = history,
                    typeface = Typeface.MONOSPACE,
                    palette = IntArray(260) { 0xFFFFFFFF.toInt() },
                    fontPx = 24,
                    lineHeightPx = 32,
                    cellWidth = 14f,
                    viewportPx = 400,
                    viewportWidthPx = 600,
                    liveGridWidthPx = 600,
                    entryX = 0,
                    entryRows = 0,
                    onLoadOlder = {},
                    onRetry = {},
                    onLeave = {},
                )
            }
        }
        ui.onNodeWithText("hello terminal").assertIsDisplayed()
        ui.onNode(hasSetTextAction()).assertDoesNotExist()
    }

    /** Wide Schedules left sidebar renders unsupportedNotice, offlineNotice, and machineErrors. */
    @Test
    fun wideSchedulesSidebarRendersUnsupportedOfflineAndMachineErrors() {
        val vm = SchedulesViewModel.newBuilder()
            .setUnsupportedNotice(lit("有一台旧版 daemon 不支持定时任务"))
            .setOfflineNotice(lit("MacBook 当前离线"))
            .addMachineErrors(
                ScheduleMachineErrorView.newBuilder()
                    .setMachineId("m1")
                    .setError(lit("读取定时列表超时"))
                    .setCanRetry(true),
            )
            .build()
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    SchedulesWideLayout(vm = vm, homeVm = HomeViewModel.getDefaultInstance())
                }
            }
        }
        ui.onNodeWithText("有一台旧版 daemon 不支持定时任务").assertIsDisplayed()
        ui.onNodeWithText("MacBook 当前离线").assertIsDisplayed()
        ui.onNodeWithText("读取定时列表超时").assertIsDisplayed()
        ui.onNodeWithText("重试").assertIsDisplayed()
    }

    /** Stale quota row with <= 20% remaining uses neutral tone instead of orange WARN. */
    @Test
    fun staleLowPercentQuotaUsesNeutralToneInsteadOfOrangeWarn() {
        val staleRow = QuotaRowView.newBuilder()
            .setLabel(lit("5 小时窗口"))
            .setRemainingText(lit("剩 12%"))
            .setHasPercent(true)
            .setRemainingPercent(12)
            .setTone(QuotaTone.QUOTA_TONE_STALE)
            .build()
        val warnRow = staleRow.toBuilder()
            .setLabel(lit("周窗口"))
            .setRemainingText(lit("剩 15%"))
            .setTone(QuotaTone.QUOTA_TONE_WARN)
            .build()
        var waitInk = Color.Unspecified
        var ink2 = Color.Unspecified
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                waitInk = pal.waitInk
                ink2 = pal.ink2
                Column {
                    QuotaRowItem(staleRow)
                    QuotaRowItem(warnRow)
                }
            }
        }
        val staleLayouts = mutableListOf<TextLayoutResult>()
        ui.onNodeWithText("剩 12%").performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(staleLayouts) }
        assertEquals(ink2, staleLayouts.single().layoutInput.style.color)
        assertNotEquals(waitInk, staleLayouts.single().layoutInput.style.color)

        val warnLayouts = mutableListOf<TextLayoutResult>()
        ui.onNodeWithText("剩 15%").performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(warnLayouts) }
        assertEquals(waitInk, warnLayouts.single().layoutInput.style.color)
    }

    /** RaTheme updates LocalReduceTransparency live when Motion.reduceTransparency changes, and Motion.observe registers once. */
    @Test
    fun raThemeUpdatesReduceTransparencyLiveAndObserveRegistersOncePerProcess() {
        val app = RuntimeEnvironment.getApplication()
        val uri = Settings.System.getUriFor("accessibility_reduce_transparency")
        Settings.System.putInt(app.contentResolver, "accessibility_reduce_transparency", 0)
        Motion.observe(app)
        val countAfterFirst = Shadows.shadowOf(app.contentResolver).getContentObservers(uri).size
        Motion.observe(app)
        val countAfterSecond = Shadows.shadowOf(app.contentResolver).getContentObservers(uri).size
        assertEquals(1, countAfterFirst)
        assertEquals(countAfterFirst, countAfterSecond)

        var observedReduce = false
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                observedReduce = LocalReduceTransparency.current
            }
        }
        ui.runOnIdle { assertFalse(observedReduce) }

        ui.runOnIdle {
            Settings.System.putInt(app.contentResolver, "accessibility_reduce_transparency", 1)
            Shadows.shadowOf(app.contentResolver).getContentObservers(uri).forEach { it.onChange(false) }
        }
        ui.runOnIdle { assertTrue(observedReduce) }

        ui.runOnIdle {
            Settings.System.putInt(app.contentResolver, "accessibility_reduce_transparency", 0)
            Shadows.shadowOf(app.contentResolver).getContentObservers(uri).forEach { it.onChange(false) }
        }
    }

    /** NoIndication draws pal.sel highlight when focused in keyboard mode, and stays clear when unfocused / touch mode. */
    @Test
    fun noIndicationDrawsSelHighlightOnKeyboardFocusOnly() {
        val fr = FocusRequester()
        var mode by mutableStateOf(InputMode.Touch)
        val fakeInputMode = object : InputModeManager {
            override val inputMode: InputMode get() = mode
            override fun requestInputMode(inputMode: InputMode): Boolean {
                mode = inputMode
                return true
            }
        }
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalInputModeManager provides fakeInputMode) {
                    Box(
                        Modifier
                            .size(120.dp)
                            .background(pal.base)
                            .focusRequester(fr)
                            .clickable {}
                            .testTag("kbd-focus-box"),
                    )
                }
            }
        }
        ui.waitForIdle()
        val contentView = ui.activity.findViewById<View>(android.R.id.content)
        fun samplePixel(): Int {
            ui.waitForIdle()
            val bmp = Bitmap.createBitmap(contentView.width.coerceAtLeast(80), contentView.height.coerceAtLeast(80), Bitmap.Config.ARGB_8888)
            contentView.draw(Canvas(bmp))
            return bmp.getPixel(40, 40)
        }
        val unfocusedPx = samplePixel()
        assertNotEquals(0, unfocusedPx)

        ui.runOnIdle {
            mode = InputMode.Keyboard
            fr.requestFocus()
        }
        val keyboardFocusedPx = samplePixel()
        assertNotEquals("Expected keyboard focus to tint control with pal.sel", unfocusedPx, keyboardFocusedPx)

        ui.runOnIdle { mode = InputMode.Touch }
        val touchModePx = samplePixel()
        assertEquals(unfocusedPx, touchModePx)
    }

    /** EdgeAlphaMaskNode uses the 5-segment ease curve (1, 0.90, 0.65, 0.35, 0.10, 0) and reaches 0 opacity 4dp above bottom bar. */
    @Test
    fun edgeAlphaMaskAppliesFiveSegmentEaseCurveAndClearsAboveBottomBar() {
        assertArrayEquals(floatArrayOf(1f, 0.90f, 0.65f, 0.35f, 0.10f, 0f), EdgeAlphaMaskNode.FADE_OPACITIES, 0.001f)

        ui.setContent {
            Box(
                Modifier
                    .size(width = 80.dp, height = 300.dp)
                    .edgeAlphaMask(bottomClear = 90.dp, bottomFade = 56.dp)
                    .background(Color.White),
            )
        }
        ui.waitForIdle()
        val contentView = ui.activity.findViewById<View>(android.R.id.content)
        val density = ui.activity.resources.displayMetrics.density
        val wPx = (80 * density).toInt()
        val hPx = (300 * density).toInt()
        val bmp = Bitmap.createBitmap(contentView.width.coerceAtLeast(wPx), contentView.height.coerceAtLeast(hPx), Bitmap.Config.ARGB_8888)
        contentView.draw(Canvas(bmp))

        val botSolidY = hPx - (90 * density)
        val botFadeStartY = botSolidY - (56 * density)
        fun alphaAtFrac(t: Float): Float {
            val y = (botFadeStartY + t * (56 * density)).toInt().coerceIn(0, hPx - 1)
            return ((bmp.getPixel(wPx / 2, y) ushr 24) and 0xFF) / 255f
        }

        val aboveAlpha = ((bmp.getPixel(wPx / 2, (botFadeStartY - 6 * density).toInt()) ushr 24) and 0xFF) / 255f
        assertEquals(1.0f, aboveAlpha, 0.02f)

        assertEquals(0.90f, alphaAtFrac(0.20f), 0.06f)
        assertEquals(0.65f, alphaAtFrac(0.40f), 0.06f)
        assertEquals(0.35f, alphaAtFrac(0.60f), 0.06f)
        assertEquals(0.10f, alphaAtFrac(0.80f), 0.06f)

        val clearAlpha = ((bmp.getPixel(wPx / 2, (botSolidY + 2).toInt()) ushr 24) and 0xFF) / 255f
        assertEquals(0.0f, clearAlpha, 0.01f)
    }

    /** WidePromptHeading aligns all words on the same row to identical text baselines (<= 0.5px) whether machineSelectable is true or false. */
    @Test
    fun widePromptHeadingAlignsAllTextBaselinesWithinHalfPxWhetherMachineSelectableOrNot() {
        var selectable by mutableStateOf(false)
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalMessageLocale provides "zh-CN") {
                    Box(Modifier.width(860.dp)) {
                        WidePromptHeading(
                            machineName = "MacBook",
                            machineSelectable = selectable,
                            projectName = "remote-agent",
                            cliName = "Antigravity",
                            onPickMachine = {},
                            onPickProject = {},
                            onPickCli = {},
                        )
                    }
                }
            }
        }

        fun assertBaselinesAligned(caseName: String) {
            ui.waitForIdle()
            val words = listOf("在", "MacBook", "的", "remote-agent", "用", "Antigravity")
            val baselines = words.map { word ->
                val node = ui.onNodeWithText(word, useUnmergedTree = true).fetchSemanticsNode()
                val layouts = mutableListOf<TextLayoutResult>()
                val ok = node.config[SemanticsActions.GetTextLayoutResult].action?.invoke(layouts)
                assertTrue("Missing TextLayoutResult for '$word' ($caseName): $ok", layouts.isNotEmpty())
                word to (node.boundsInRoot.top + layouts.first().firstBaseline)
            }
            val minB = baselines.minOf { it.second }
            val maxB = baselines.maxOf { it.second }
            assertTrue(
                "Expected text baselines within 0.5px ($caseName), got delta=${maxB - minB}: $baselines",
                maxB - minB <= 0.5f,
            )
        }

        assertBaselinesAligned("machineSelectable=false")
        ui.runOnIdle { selectable = true }
        assertBaselinesAligned("machineSelectable=true")
    }

    /** ComposeBox and CardField handle Enter/NumPadEnter, Escape, and DirectionUp directly on string BasicTextField. */
    @Test
    fun numPadEnterEscapeAndUpArrowWorkDirectlyInComposerAndCardField() {
        var composerText by mutableStateOf("")
        var composerSendCount = 0
        var editLatestCount = 0
        var denyText by mutableStateOf("not safe")
        var denySubmitCount = 0
        var denyCancelCount = 0

        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalMessageLocale provides "zh-CN") {
                    Column(Modifier.width(680.dp)) {
                        ComposeBox(
                            text = composerText,
                            onText = { composerText = it },
                            placeholder = "要做什么",
                            canSend = true,
                            onSend = { composerSendCount++ },
                            onEditLatest = { editLatestCount++ },
                            onPlus = {},
                            modifier = Modifier.testTag("ime-composer"),
                            tools = {},
                        )
                        CardField(
                            value = denyText,
                            onValue = { denyText = it },
                            placeholder = "拒绝原因",
                            modifier = Modifier.testTag("ime-deny"),
                            onSubmit = { denySubmitCount++ },
                            onCancel = { denyCancelCount++ },
                        )
                    }
                }
            }
        }
        ui.waitForIdle()

        val fields = ui.onAllNodes(hasSetTextAction())
        fields[0].performClick()
        fields[0].performKeyInput { pressKey(Key.DirectionUp) }
        assertEquals(1, editLatestCount)

        fields[0].performTextInput("ship")
        fields[0].performKeyInput { withKeyDown(Key.CtrlLeft) { pressKey(Key.NumPadEnter) } }
        assertEquals(1, composerSendCount)

        fields[1].performClick()
        fields[1].performKeyInput { pressKey(Key.NumPadEnter) }
        assertEquals(1, denySubmitCount)
        fields[1].performKeyInput { pressKey(Key.Escape) }
        assertEquals(1, denyCancelCount)
    }

    /** Wide dock buttons have min-width 132dp, grow with long labels, right-align with primary rightmost, and stack vertically right-aligned when a single row cannot hold them. */
    @Test
    fun wideApprovalQuestionAndPlanDockButtonsGrowFrom132MinWidthAndStackVerticallyRightAligned() {
        val approvalDock = SessionDockView.newBuilder()
            .setHasItem(true)
            .setKind(SessionDockKind.SESSION_DOCK_KIND_APPROVAL)
            .setTitle(lit("审批"))
            .setApproval(
                SessionApprovalDockView.newBuilder()
                    .setApprovalId("ap-1")
                    .setBody("go test ./...")
                    .setDockActions(ApprovalActionsView.newBuilder().setAllowEnabled(true)),
            )
            .build()
        val questionDock = SessionDockView.newBuilder()
            .setHasItem(true)
            .setKind(SessionDockKind.SESSION_DOCK_KIND_QUESTION)
            .setTitle(lit("提问"))
            .setQuestion(
                SessionQuestionDockView.newBuilder()
                    .setQuestionId("q-1")
                    .setCanSubmitMulti(true)
                    .setSubmitButtonLabel(lit("提交回答"))
                    .setQuestion(
                        SessionQuestionStepView.newBuilder()
                            .setQuestionText("请选择要启用的检查项")
                            .setMultiSelect(true)
                            .addOptions(SessionQuestionOptionView.newBuilder().setOptionNum(1).setLabel("单元测试")),
                    ),
            )
            .build()
        val longLabelsFitRowDock = SessionDockView.newBuilder()
            .setHasItem(true)
            .setKind(SessionDockKind.SESSION_DOCK_KIND_PLAN)
            .setTitle(lit("计划"))
            .setPlan(
                SessionPlanDockView.newBuilder()
                    .setMarkdown("1. 更新布局\n2. 跑通单测")
                    .addChoices(SessionPlanChoiceOptionView.newBuilder().setChoice(PlanChoice.PLAN_CHOICE_KEEP_PLANNING).setLabel(lit("Approved plan execution")))
                    .addChoices(SessionPlanChoiceOptionView.newBuilder().setChoice(PlanChoice.PLAN_CHOICE_IMPLEMENT).setLabel(lit("Execute plan with cleared context")).setRecommended(true)),
            )
            .build()
        val longLabelsVerticalStackDock = SessionDockView.newBuilder()
            .setHasItem(true)
            .setKind(SessionDockKind.SESSION_DOCK_KIND_PLAN)
            .setTitle(lit("计划"))
            .setPlan(
                SessionPlanDockView.newBuilder()
                    .setMarkdown("1. 更新布局\n2. 跑通单测")
                    .addChoices(SessionPlanChoiceOptionView.newBuilder().setChoice(PlanChoice.PLAN_CHOICE_KEEP_PLANNING).setLabel(lit("Keep planning")))
                    .addChoices(SessionPlanChoiceOptionView.newBuilder().setChoice(PlanChoice.PLAN_CHOICE_KEEP_PLANNING).setLabel(lit("Approved plan execution")))
                    .addChoices(SessionPlanChoiceOptionView.newBuilder().setChoice(PlanChoice.PLAN_CHOICE_KEEP_PLANNING).setLabel(lit("清空上下文后执行计划")))
                    .addChoices(SessionPlanChoiceOptionView.newBuilder().setChoice(PlanChoice.PLAN_CHOICE_IMPLEMENT).setLabel(lit("Execute plan with cleared context")).setRecommended(true)),
            )
            .build()

        var dock by mutableStateOf(approvalDock)
        var boxWidth by mutableStateOf(760.dp)
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    Box(Modifier.width(boxWidth).testTag("dock-host")) {
                        SessionDock(
                            vm = SessionViewModel.newBuilder().setSessionId("s-dock").setDock(dock).build(),
                            onTerminal = {},
                            onPlan = {},
                            onQuestion = {},
                            onApproval = {},
                        )
                    }
                }
            }
        }
        ui.waitForIdle()
        val density = ui.activity.resources.displayMetrics.density

        // 1. Short ApprovalDock labels: min-width 132dp, right-aligned, primary ("允许") rightmost, 44dp touch / 40dp visual height
        val hostRight = ui.onNodeWithTag("dock-host").fetchSemanticsNode().boundsInRoot.right
        val denyBounds = ui.onNodeWithText("拒绝").fetchSemanticsNode().boundsInRoot
        val allowBounds = ui.onNodeWithText("允许").fetchSemanticsNode().boundsInRoot
        assertEquals(132f, denyBounds.width / density, 1.0f)
        assertEquals(132f, allowBounds.width / density, 1.0f)
        assertEquals(44f, denyBounds.height / density, 1.0f)
        assertEquals(44f, allowBounds.height / density, 1.0f)
        assertTrue("Primary '允许' must sit to the right of '拒绝': deny=$denyBounds allow=$allowBounds", allowBounds.left > denyBounds.right)
        assertTrue("Buttons must right-align instead of stretching across left half: deny=$denyBounds hostRight=$hostRight", denyBounds.left > hostRight * 0.45f)

        val pills = ui.onAllNodesWithTag("card-button-pill", useUnmergedTree = true).fetchSemanticsNodes()
        assertEquals(2, pills.size)
        pills.forEach { pill ->
            assertEquals(132f, pill.boundsInRoot.width / density, 1.0f)
            assertEquals(40f, pill.boundsInRoot.height / density, 1.0f)
        }

        // 2. QuestionDock (multiSelect): right-aligned 132x40 (44 touch)
        ui.runOnIdle { dock = questionDock }
        ui.waitForIdle()
        val submitBounds = ui.onNodeWithText("提交回答").fetchSemanticsNode().boundsInRoot
        assertEquals(132f, submitBounds.width / density, 1.0f)
        assertEquals(44f, submitBounds.height / density, 1.0f)
        assertTrue("Multi-select submit button must right-align on wide: $submitBounds", submitBounds.left > hostRight * 0.65f)

        // 3. Long labels on 1 row grow beyond 132dp without truncation/ellipsis, primary rightmost
        ui.runOnIdle { dock = longLabelsFitRowDock }
        ui.waitForIdle()
        val approvedNode = ui.onNodeWithText("Approved plan execution", useUnmergedTree = true).fetchSemanticsNode()
        val execClearNode = ui.onNodeWithText("Execute plan with cleared context", useUnmergedTree = true).fetchSemanticsNode()
        for (n in listOf(approvedNode, execClearNode)) {
            val layouts = mutableListOf<TextLayoutResult>()
            n.config[SemanticsActions.GetTextLayoutResult].action?.invoke(layouts)
            val l = layouts.single()
            assertEquals(1, l.lineCount)
            assertFalse("Long wide dock button text must not ellipsize: ${l.layoutInput.text}", l.isLineEllipsized(0))
        }
        val longPills = ui.onAllNodesWithTag("card-button-pill", useUnmergedTree = true).fetchSemanticsNodes()
        assertEquals(2, longPills.size)
        assertTrue("Expected 'Approved plan execution' pill (${longPills[0].boundsInRoot.width / density}dp) > 160dp", (longPills[0].boundsInRoot.width / density) > 160f)
        assertTrue("Expected 'Execute plan with cleared context' pill (${longPills[1].boundsInRoot.width / density}dp) > 220dp", (longPills[1].boundsInRoot.width / density) > 220f)
        assertTrue("Primary long button must sit to the right of secondary button", longPills[1].boundsInRoot.left > longPills[0].boundsInRoot.right)

        // 4. When all buttons do not fit on one row, ALL buttons stack vertically top-to-bottom AND remain right-aligned!
        ui.runOnIdle {
            boxWidth = 560.dp
            dock = longLabelsVerticalStackDock
        }
        ui.waitForIdle()
        val stackedPills = ui.onAllNodesWithTag("card-button-pill", useUnmergedTree = true).fetchSemanticsNodes()
        assertEquals(4, stackedPills.size)
        val rightEdge = stackedPills.first().boundsInRoot.right
        // Short "Keep planning" stays >= 132dp, while all 4 share the exact same right edge and strictly increase in Y
        assertTrue((stackedPills[0].boundsInRoot.width / density) >= 131.5f)
        for (i in stackedPills.indices) {
            assertEquals("Expected stacked wide button index $i right edge to stay right-aligned", rightEdge, stackedPills[i].boundsInRoot.right, 1.5f)
            if (i > 0) {
                assertTrue(
                    "Expected vertical stacking when row overflows: button index $i (${stackedPills[i].boundsInRoot}) should sit below index ${i - 1} (${stackedPills[i - 1].boundsInRoot})",
                    stackedPills[i].boundsInRoot.top >= stackedPills[i - 1].boundsInRoot.bottom + 1f,
                )
            }
        }
    }

    /** On phone width (< 840dp), short ApprovalDock pairs stretch 50/50 at 50dp height while long English PlanDock labels stack full-width vertically without uneven heights. */
    @Test
    @Config(qualifiers = "w393dp-h852dp-xxhdpi")
    fun phoneApprovalDockButtonsRemainFullWidthAt50Dp() {
        val approvalDock = SessionDockView.newBuilder()
            .setHasItem(true)
            .setKind(SessionDockKind.SESSION_DOCK_KIND_APPROVAL)
            .setTitle(lit("审批"))
            .setApproval(
                SessionApprovalDockView.newBuilder()
                    .setApprovalId("ap-phone")
                    .setBody("go test ./...")
                    .setDockActions(ApprovalActionsView.newBuilder().setAllowEnabled(true)),
            )
            .build()
        val englishPlanDock = SessionDockView.newBuilder()
            .setHasItem(true)
            .setKind(SessionDockKind.SESSION_DOCK_KIND_PLAN)
            .setTitle(lit("Plan"))
            .setPlan(
                SessionPlanDockView.newBuilder()
                    .setMarkdown("1. Step A\n2. Step B")
                    .addChoices(SessionPlanChoiceOptionView.newBuilder().setChoice(PlanChoice.PLAN_CHOICE_KEEP_PLANNING).setLabel(lit("Keep planning")))
                    .addChoices(SessionPlanChoiceOptionView.newBuilder().setChoice(PlanChoice.PLAN_CHOICE_IMPLEMENT).setLabel(lit("Approved plan execution")).setRecommended(true)),
            )
            .build()
        var activeDock by mutableStateOf(approvalDock)
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    SessionDock(
                        vm = SessionViewModel.newBuilder().setSessionId("s-phone").setDock(activeDock).build(),
                        onTerminal = {},
                        onPlan = {},
                        onQuestion = {},
                        onApproval = {},
                    )
                }
            }
        }
        ui.waitForIdle()
        val density = ui.activity.resources.displayMetrics.density
        val denyBounds = ui.onNodeWithText("拒绝").fetchSemanticsNode().boundsInRoot
        val allowBounds = ui.onNodeWithText("允许").fetchSemanticsNode().boundsInRoot
        assertEquals(denyBounds.width / density, allowBounds.width / density, 1.0f)
        assertTrue("Phone button should stretch beyond 150dp, got ${allowBounds.width / density}dp", (allowBounds.width / density) > 155f)
        assertEquals(50f, allowBounds.height / density, 1.0f)
        assertTrue("Phone left button should start near card's left edge: $denyBounds", (denyBounds.left / density) < 40f)

        ui.runOnIdle { activeDock = englishPlanDock }
        ui.waitForIdle()
        val phonePills = ui.onAllNodesWithTag("card-button-pill", useUnmergedTree = true).fetchSemanticsNodes()
        assertEquals(2, phonePills.size)
        assertEquals(phonePills[0].boundsInRoot.width / density, phonePills[1].boundsInRoot.width / density, 1.0f)
        assertTrue("Long English phone plan buttons should stack full-width (> 300dp)", (phonePills[0].boundsInRoot.width / density) > 300f)
        assertEquals(50f, phonePills[0].boundsInRoot.height / density, 1.0f)
        assertEquals(50f, phonePills[1].boundsInRoot.height / density, 1.0f)
        assertTrue("Second phone plan button must stack vertically below first", phonePills[1].boundsInRoot.top >= phonePills[0].boundsInRoot.bottom + 1f)
    }

    /** Wide new-session composer maintains 10dp vertical spacing between the prompt text and the attachment strip below it. */
    @Test
    fun wideNewSessionPromptFieldAndAttachmentStripMaintain10DpSpacing() {
        val nsVm = NewSessionViewModel.newBuilder()
            .setProjectKey("p1")
            .setProjectName(lit("remote-agent"))
            .setMachineName("MacBook")
            .setCanStart(true)
            .setSupportsFiles(true)
            .setConfig(NewSessionConfig.newBuilder().setMachineId("m1").setAgent(Agent.AGENT_ANTIGRAVITY))
            .setDraft(
                AttachmentDraftView.newBuilder()
                    .setCanAttach(true)
                    .setCanPickFiles(true)
                    .addFileChips(
                        AttachmentDraftItemView.newBuilder()
                            .setItemId("att-gap")
                            .setKind(AttachmentItemKind.ATTACHMENT_ITEM_KIND_FILE)
                            .setState(AttachmentItemState.ATTACHMENT_ITEM_STATE_READY)
                            .setDisplayName("architecture-spec.pdf")
                            .setNameHead("architecture-spec")
                            .setNameTail(".pdf")
                            .setCanRemove(true),
                    ),
            )
            .build()

        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    NewSessionBox(
                        view = nsVm,
                        focus = false,
                        onProject = {},
                        wideLanding = true,
                    )
                }
            }
        }
        ui.waitForIdle()
        val density = ui.activity.resources.displayMetrics.density
        val promptBottom = ui.onNodeWithText("要做什么", useUnmergedTree = true).fetchSemanticsNode().boundsInRoot.bottom
        val attachmentTop = ui.onNodeWithTag("new-session-attachment-slot", useUnmergedTree = true).fetchSemanticsNode().boundsInRoot.top
        val gapDp = (attachmentTop - promptBottom) / density
        assertEquals("Expected 10dp gap between prompt text and attachment strip", 10f, gapDp, 1.0f)
    }

    /** Wide new-session composer omits duplicate bottom CLI icon and single-CLI prefix, and anchors the CLI menu below the heading phrase. */
    @Test
    fun wideNewSessionOmitsBottomCliIconAndPrefixAndAnchorsAgentMenuBelowHeading() {
        val multiCliVm = NewSessionViewModel.newBuilder()
            .setProjectKey("p1")
            .setProjectName(lit("remote-agent"))
            .setMachineName("MacStudio")
            .setAgentName("Claude Code")
            .setModelLabel(lit("Opus 4.7"))
            .setEffortLabel("high")
            .setCanStart(true)
            .setSupportsSwarm(true)
            .setSwarmLabel(lit("Swarm"))
            .setConfig(NewSessionConfig.newBuilder().setMachineId("m1").setAgent(Agent.AGENT_CLAUDE))
            .addAvailableAgents(AgentOptionView.newBuilder().setAgent(Agent.AGENT_CLAUDE).setDisplayName("Claude Code").setSelected(true))
            .addAvailableAgents(AgentOptionView.newBuilder().setAgent(Agent.AGENT_CODEX).setDisplayName("Codex").setSelected(false))
            .build()
        val singleCliVm = multiCliVm.toBuilder()
            .clearAvailableAgents()
            .addAvailableAgents(AgentOptionView.newBuilder().setAgent(Agent.AGENT_CLAUDE).setDisplayName("Claude Code").setSelected(true))
            .build()

        var vm by mutableStateOf(multiCliVm)
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    Box(Modifier.fillMaxSize()) {
                        NewSessionBox(
                            view = vm,
                            focus = false,
                            onProject = {},
                            wideLanding = true,
                        )
                    }
                }
            }
        }
        ui.waitForIdle()

        // 1. Multi-CLI wide landing: "Claude Code" appears ONLY once (in WidePromptHeading), NOT duplicated in composer bottom bar
        val claudeNodes = ui.onAllNodesWithText("Claude Code", substring = true, useUnmergedTree = true).fetchSemanticsNodes()
        assertEquals("Expected 'Claude Code' only in WidePromptHeading, not duplicated in bottom tools", 1, claudeNodes.size)
        ui.onNodeWithContentDescription("Claude Code").assertDoesNotExist()
        ui.onNodeWithText("Opus 4.7", substring = true).assertIsDisplayed()

        // Clicking "Claude Code" in WidePromptHeading opens the CLI menu BELOW the heading chip
        fun screenRect(node: androidx.compose.ui.semantics.SemanticsNode): androidx.compose.ui.geometry.Rect {
            val winRoot = (node.root as View).rootView
            val lp = winRoot.layoutParams as? android.view.WindowManager.LayoutParams
            return node.boundsInWindow.translate((lp?.x ?: 0).toFloat(), (lp?.y ?: 0).toFloat())
        }
        val headingCliRect = screenRect(ui.onNodeWithText("Claude Code").fetchSemanticsNode())
        ui.onNodeWithText("Claude Code").performClick()
        ui.waitForIdle()
        val menuRect = screenRect(ui.onNodeWithTag("new-agent-menu").fetchSemanticsNode())
        assertTrue(
            "Expected wide CLI menu ($menuRect) to open below WidePromptHeading CLI chip ($headingCliRect)",
            menuRect.top >= headingCliRect.bottom - 2f,
        )
        assertEquals("Expected wide CLI menu left edge to align with heading CLI chip", headingCliRect.left, menuRect.left, 4f)

        // Close menu & switch to single-CLI: bottom bar still omits "Claude Code · " prefix
        ui.onNodeWithText("Codex").performClick()
        ui.runOnIdle { vm = singleCliVm }
        ui.waitForIdle()
        ui.onNodeWithText("Claude Code · Opus 4.7", substring = true).assertDoesNotExist()
        ui.onNodeWithText("Opus 4.7", substring = true).assertIsDisplayed()
    }

    @Test
    fun homeWideLayoutKeepsStableLocalNavAndSkipsSessionRecompositionOnHomeUpdates() {
        var homeVm by mutableStateOf(
            HomeViewModel.newBuilder()
                .setScopeTitle(lit("All Projects"))
                .setSubtitle(lit("tick-0"))
                .build(),
        )
        var sessionCompositions = 0
        val observedNavs = mutableListOf<Nav>()
        val spySession: @androidx.compose.runtime.Composable (String) -> Unit = { sid ->
            sessionCompositions++
            observedNavs += LocalNav.current
            androidx.compose.material3.Text("embedded-$sid")
        }

        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    HomeWideLayout(
                        homeVm = homeVm,
                        main = "s-session-1",
                        onMainChange = {},
                        hereNav = nav,
                        sessionContent = spySession,
                    )
                }
            }
        }
        ui.waitForIdle()
        assertEquals(1, sessionCompositions)

        repeat(10) { i ->
            ui.runOnIdle {
                homeVm = HomeViewModel.newBuilder()
                    .setScopeTitle(lit("All Projects"))
                    .setSubtitle(lit("tick-${i + 1}"))
                    .build()
            }
            ui.waitForIdle()
        }
        assertEquals("Home updates must not recompose embedded session pane", 1, sessionCompositions)
        assertEquals(1, observedNavs.size)
    }
}
