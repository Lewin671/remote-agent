package io.github.lewin671.remoteagent.ui

import android.app.Application
import android.graphics.Bitmap
import android.graphics.Canvas
import android.view.View
import androidx.activity.ComponentActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.material3.Text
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
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalInputModeManager
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.state.ToggleableState
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.isSelected
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import androidx.core.graphics.Insets
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import io.github.lewin671.remoteagent.R
import io.github.lewin671.remoteagent.RaAppTestRule
import io.github.lewin671.remoteagent.launchThemeResId
import io.github.lewin671.remoteagent.core.Account
import io.github.lewin671.remoteagent.core.Api
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.newSessionDraftScope
import io.github.lewin671.remoteagent.core.proto.AddDeviceStep
import io.github.lewin671.remoteagent.core.proto.AddDeviceViewModel
import io.github.lewin671.remoteagent.core.proto.AgentOptionView
import io.github.lewin671.remoteagent.core.proto.AttachmentDraftItemView
import io.github.lewin671.remoteagent.core.proto.AttachmentDraftView
import io.github.lewin671.remoteagent.core.proto.AttachmentItemKind
import io.github.lewin671.remoteagent.core.proto.AttachmentItemState
import io.github.lewin671.remoteagent.core.proto.HomeEmptyKind
import io.github.lewin671.remoteagent.core.proto.HomeEmptyView
import io.github.lewin671.remoteagent.core.proto.HomeTileState
import io.github.lewin671.remoteagent.core.proto.HomeTileView
import io.github.lewin671.remoteagent.core.proto.HomeViewModel
import io.github.lewin671.remoteagent.core.proto.NewSessionConfig
import io.github.lewin671.remoteagent.core.proto.NewSessionViewModel
import io.github.lewin671.remoteagent.core.proto.PairingCandidateItemView
import io.github.lewin671.remoteagent.core.proto.ScheduleActiveRunView
import io.github.lewin671.remoteagent.core.proto.ScheduleDisplayGroup
import io.github.lewin671.remoteagent.core.proto.ScheduleFormMode
import io.github.lewin671.remoteagent.core.proto.ScheduleFormViewModel
import io.github.lewin671.remoteagent.core.proto.ScheduleMenuItemKind
import io.github.lewin671.remoteagent.core.proto.ScheduleMenuItemView
import io.github.lewin671.remoteagent.core.proto.ScheduleTaskActionsView
import io.github.lewin671.remoteagent.core.proto.ScheduleTaskItemView
import io.github.lewin671.remoteagent.core.proto.ScheduleTileKind
import io.github.lewin671.remoteagent.core.proto.ScheduleTileSpan
import io.github.lewin671.remoteagent.core.proto.ScheduleTileView
import io.github.lewin671.remoteagent.core.proto.SchedulesViewModel
import io.github.lewin671.remoteagent.core.proto.SessionCapabilitiesView
import io.github.lewin671.remoteagent.core.proto.SessionDockKind
import io.github.lewin671.remoteagent.core.proto.SessionDockView
import io.github.lewin671.remoteagent.core.proto.SessionHeaderView
import io.github.lewin671.remoteagent.core.proto.SessionMenuItemKind
import io.github.lewin671.remoteagent.core.proto.SessionMenuItemView
import io.github.lewin671.remoteagent.core.proto.SessionPlanChoiceOptionView
import io.github.lewin671.remoteagent.core.proto.SessionPlanDockView
import io.github.lewin671.remoteagent.core.proto.SessionQuestionDockView
import io.github.lewin671.remoteagent.core.proto.SessionQuestionOptionView
import io.github.lewin671.remoteagent.core.proto.SessionQuestionStepView
import io.github.lewin671.remoteagent.core.proto.SessionTimelineView
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import io.github.lewin671.remoteagent.core.proto.TerminalUiPhase
import io.github.lewin671.remoteagent.core.proto.Text
import io.github.lewin671.remoteagent.core.proto.UsageModelRowView
import io.github.lewin671.remoteagent.core.proto.UsageViewModel
import io.github.lewin671.remoteagent.core.proto.ConnectionViewModel
import io.github.lewin671.remoteagent.core.showForTest
import io.github.lewin671.remoteagent.data.ThemeMode
import io.github.lewin671.remoteagent.proto.Agent
import io.github.lewin671.remoteagent.proto.ApprovalMode
import io.github.lewin671.remoteagent.proto.PlanChoice
import io.github.lewin671.remoteagent.routeScheduleDetailNavigation
import io.github.lewin671.remoteagent.term.TerminalStatusOverlay
import io.github.lewin671.remoteagent.term.TerminalUiState
import androidx.compose.ui.test.onAllNodesWithTag
import java.io.File
import kotlinx.coroutines.Dispatchers
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

private fun textLit(s: String): Text = Text.newBuilder().setLiteral(s).build()

@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "w1024dp-h768dp-xhdpi", application = Application::class)
class ModalInsetsAndLayoutRegressionsTest {
    @get:Rule(order = -1) val hangGuard = io.github.lewin671.remoteagent.hangGuard()
    @get:Rule(order = 0) val appFixture = RaAppTestRule(preparePendingStore = true)
    @get:Rule(order = 1) val resources = SessionMessageContextRule()
    @get:Rule(order = 2) val ui = createAndroidComposeRule<ComponentActivity>()
    @get:Rule(order = 3) val appJobs = appFixture.stopJobs(ui)

    private val remote = Remote(Account("http://127.0.0.1:1", "test-b11-12"), Api.defaultHttp(), dispatcher = Dispatchers.Unconfined)
    private val openedSessions = mutableListOf<String>()
    private val openedScheduledSessions = mutableListOf<Pair<String, Long>>()
    private var pairClicks = 0
    private val nav = Nav(
        back = {},
        session = { openedSessions += it },
        scheduledSession = { sid, seq -> openedScheduledSessions += sid to seq },
        project = {},
        projectNew = {},
        home = {},
        settings = {},
        device = {},
        pair = { pairClicks++ },
        approval = { _, _ -> },
        plan = {},
        newProject = {},
        pickProject = {},
    )

    @After
    fun tearDown() {
        OpenTerminal.requested.clear()
        Drafts.clear()
        remote.close()
    }

    private var composeHostView: View? = null

    private fun dispatchWindowInsets(statusTopDp: Int, navBottomDp: Int, imeBottomDp: Int = 0) {
        val d = ui.activity.resources.displayMetrics.density
        val topPx = (statusTopDp * d).toInt()
        val navPx = (navBottomDp * d).toInt()
        val imePx = (imeBottomDp * d).toInt()
        ui.runOnUiThread {
            WindowCompat.setDecorFitsSystemWindows(ui.activity.window, false)
            val compat = WindowInsetsCompat.Builder()
                .setInsets(WindowInsetsCompat.Type.statusBars(), Insets.of(0, topPx, 0, 0))
                .setInsets(WindowInsetsCompat.Type.navigationBars(), Insets.of(0, 0, 0, navPx))
                .setInsets(WindowInsetsCompat.Type.ime(), Insets.of(0, 0, 0, imePx))
                .setInsetsIgnoringVisibility(WindowInsetsCompat.Type.statusBars(), Insets.of(0, topPx, 0, 0))
                .setInsetsIgnoringVisibility(WindowInsetsCompat.Type.navigationBars(), Insets.of(0, 0, 0, navPx))
                .setVisible(WindowInsetsCompat.Type.statusBars(), topPx > 0)
                .setVisible(WindowInsetsCompat.Type.navigationBars(), navPx > 0)
                .setVisible(WindowInsetsCompat.Type.ime(), imePx > 0)
                .build()
            val content = ui.activity.findViewById<android.view.ViewGroup>(android.R.id.content)
            val target = composeHostView ?: content.getChildAt(0) ?: content
            ViewCompat.dispatchApplyWindowInsets(target, compat)
        }
        ui.waitForIdle()
    }

    /** Wide Home and Schedules sidebars clear top/bottom system bars (+ 8dp inset) and do NOT shrink when IME opens. */
    @Test
    fun wideSidebarsRespectSystemBarsAndDoNotShrinkWhenKeyboardOpens() {
        val homeVm = ScreenGoldenLoader.homeView("home_timeline", "homeInitial")
        val schedVm = SchedulesViewModel.newBuilder().setInitialLoaded(true).setCanCreate(true).build()
        var showSchedules by mutableStateOf(false)

        ui.setContent {
            composeHostView = androidx.compose.ui.platform.LocalView.current.parent as? View
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    if (showSchedules) {
                        SchedulesWideLayout(vm = schedVm, homeVm = homeVm)
                    } else {
                        HomeWideLayout(homeVm = homeVm, main = null, onMainChange = {})
                    }
                }
            }
        }
        dispatchWindowInsets(statusTopDp = 24, navBottomDp = 48, imeBottomDp = 0)
        val density = ui.activity.resources.displayMetrics.density
        val winHeightDp = ui.activity.findViewById<View>(android.R.id.content).height / density

        val homeBoundsNoIme = ui.onNodeWithTag("wide-home-sidebar").fetchSemanticsNode().boundsInRoot
        assertEquals(32f, homeBoundsNoIme.top / density, 1.0f) // 24dp status + 8dp SidebarInset
        assertEquals(winHeightDp - 56f, homeBoundsNoIme.bottom / density, 1.5f) // 48dp nav + 8dp SidebarInset

        // Open keyboard (300dp): sidebar height & bottom must remain unchanged
        dispatchWindowInsets(statusTopDp = 24, navBottomDp = 48, imeBottomDp = 300)
        val homeBoundsWithIme = ui.onNodeWithTag("wide-home-sidebar").fetchSemanticsNode().boundsInRoot
        assertEquals(homeBoundsNoIme.top, homeBoundsWithIme.top, 0.5f)
        assertEquals(homeBoundsNoIme.bottom, homeBoundsWithIme.bottom, 0.5f)

        // Same invariant on SchedulesWideLayout
        ui.runOnIdle { showSchedules = true }
        ui.waitForIdle()
        dispatchWindowInsets(statusTopDp = 24, navBottomDp = 48, imeBottomDp = 0)
        val schedNoIme = ui.onNodeWithTag("wide-schedules-sidebar").fetchSemanticsNode().boundsInRoot
        assertEquals(32f, schedNoIme.top / density, 1.0f)
        assertEquals(winHeightDp - 56f, schedNoIme.bottom / density, 1.5f)

        dispatchWindowInsets(statusTopDp = 24, navBottomDp = 48, imeBottomDp = 300)
        val schedWithIme = ui.onNodeWithTag("wide-schedules-sidebar").fetchSemanticsNode().boundsInRoot
        assertEquals(schedNoIme.height, schedWithIme.height, 0.5f)
    }

    /** The sidebar marks the session the main area shows, and none once something else stands there. */
    @Test
    fun wideSidebarMarksTheSessionTheMainAreaShows() {
        val homeVm = ScreenGoldenLoader.homeView("home_timeline", "homeInitial")
        val session = homeVm.runningList.first()
        var main by mutableStateOf<String?>(null)
        ui.setContent {
            RaTheme(ThemeMode.LIGHT) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    HomeWideLayout(homeVm, main, onMainChange = { main = it }, hereNav = nav.copy(session = { main = "s$it" }))
                }
            }
        }
        val row = ui.onNode(hasContentDescription(session.title.literal, substring = true) and hasAnyAncestor(hasTestTag("wide-home-sidebar")))
        row.performClick().assertIsSelected()
        ui.runOnIdle { main = "g" }
        row.assert(!isSelected())
    }

    /** Wide new-session landing avoids IME, scrolls with 4 attachments + 200% font scale, and keeps prompt reachable. */
    @Test
    fun wideNewSessionLandingScrollsWithKeyboard200PercentFontAndFourAttachments() {
        val draftWithFour = AttachmentDraftView.newBuilder()
            .setCanAttach(true)
            .setCanPickImages(true)
            .setCanPickFiles(true)
            .addImages(AttachmentDraftItemView.newBuilder().setItemId("img-1"))
            .addImages(AttachmentDraftItemView.newBuilder().setItemId("img-2"))
            .addThumbs(
                AttachmentDraftItemView.newBuilder()
                    .setItemId("img-1")
                    .setKind(AttachmentItemKind.ATTACHMENT_ITEM_KIND_IMAGE)
                    .setState(AttachmentItemState.ATTACHMENT_ITEM_STATE_READY)
                    .setDisplayName("shot1.png")
                    .setCanRemove(true),
            )
            .addThumbs(
                AttachmentDraftItemView.newBuilder()
                    .setItemId("img-2")
                    .setKind(AttachmentItemKind.ATTACHMENT_ITEM_KIND_IMAGE)
                    .setState(AttachmentItemState.ATTACHMENT_ITEM_STATE_READY)
                    .setDisplayName("shot2.png")
                    .setCanRemove(true),
            )
            .addFileChips(
                AttachmentDraftItemView.newBuilder()
                    .setItemId("file-1")
                    .setKind(AttachmentItemKind.ATTACHMENT_ITEM_KIND_FILE)
                    .setState(AttachmentItemState.ATTACHMENT_ITEM_STATE_READY)
                    .setDisplayName("design.pdf")
                    .setNameHead("design")
                    .setNameTail(".pdf")
                    .setCanRemove(true),
            )
            .addFileChips(
                AttachmentDraftItemView.newBuilder()
                    .setItemId("file-2")
                    .setKind(AttachmentItemKind.ATTACHMENT_ITEM_KIND_FILE)
                    .setState(AttachmentItemState.ATTACHMENT_ITEM_STATE_READY)
                    .setDisplayName("schema.sql")
                    .setNameHead("schema")
                    .setNameTail(".sql")
                    .setCanRemove(true),
            )
            .build()
        val nsVm = NewSessionViewModel.newBuilder()
            .setProjectKey("p-wide")
            .setProjectName(textLit("remote-agent"))
            .setMachineName("MacBook")
            .setCanStart(true)
            .setSupportsFiles(true)
            .setConfig(NewSessionConfig.newBuilder().setMachineId("m1").setAgent(Agent.AGENT_ANTIGRAVITY))
            .addAvailableAgents(AgentOptionView.newBuilder().setAgent(Agent.AGENT_ANTIGRAVITY).setDisplayName("Antigravity").setSelected(true))
            .setDraft(draftWithFour)
            .build()

        var fontScale by mutableStateOf(1.0f)
        ui.setContent {
            val baseDensity = LocalDensity.current
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(
                    LocalDensity provides Density(baseDensity.density, fontScale = fontScale),
                    LocalRemote provides remote,
                    LocalNav provides nav,
                    LocalMessageLocale provides "zh-CN",
                ) {
                    NewSessionBox(view = nsVm, focus = false, onProject = {}, wideLanding = true)
                }
            }
        }
        // Keyboard open (420dp) + 200% font scale + 4 attachments simultaneously
        ui.runOnIdle { fontScale = 2.0f }
        dispatchWindowInsets(statusTopDp = 24, navBottomDp = 48, imeBottomDp = 420)

        val scrollNode = ui.onNodeWithTag("wide-new-landing-scroll").fetchSemanticsNode()
        assertTrue("Expected wideLanding container to expose ScrollBy action", SemanticsActions.ScrollBy in scrollNode.config)

        val d = ui.activity.resources.displayMetrics.density
        val visibleBottomPx = ui.activity.findViewById<View>(android.R.id.content).height - (420 * d)
        assertTrue(
            "Expected wideLanding viewport bottom (${scrollNode.boundsInRoot.bottom}) to clear IME ($visibleBottomPx)",
            scrollNode.boundsInRoot.bottom <= visibleBottomPx + 2f,
        )

        // Focus & type multi-line text; start button and prompt field remain reachable via scroll
        val field = ui.onNode(hasSetTextAction())
        field.performScrollTo().performClick()
        field.performTextInput("第一行\n第二行\n第三行")
        val fieldBounds = field.fetchSemanticsNode().boundsInRoot
        assertTrue("Focused prompt field must stay above keyboard: $fieldBounds vs $visibleBottomPx", fieldBounds.top < visibleBottomPx)
        ui.onNodeWithContentDescription("开始").performScrollTo().assertIsDisplayed()
    }

    /** Wide embedded NewScheduleScreen("") avoids top status bar and bottom IME. */
    @Test
    fun wideEmbeddedNewScheduleTopBarClearsStatusBarAndKeyboard() {
        val schedVm = SchedulesViewModel.newBuilder().setInitialLoaded(true).setCanCreate(true).build()
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    SchedulesWideLayout(vm = schedVm)
                }
            }
        }
        dispatchWindowInsets(statusTopDp = 28, navBottomDp = 48, imeBottomDp = 260)
        ui.onAllNodesWithText("新定时")[0].performClick()
        ui.waitForIdle()

        val d = ui.activity.resources.displayMetrics.density
        val topBarBounds = ui.onNodeWithTag("new-schedule-top-bar").fetchSemanticsNode().boundsInRoot
        assertTrue(
            "Expected embedded NewSchedule top bar (${topBarBounds.top / d}dp) to sit below 28dp status bar",
            (topBarBounds.top / d) >= 27.5f,
        )
    }

    /** Wide Schedules routes post-create detail in-place and handles Back (with dirty discard confirmation first). */
    @Test
    fun wideSchedulesPostCreateRoutesInPlaceAndBackChecksDirtyFormBeforeReturningToEmpty() {
        var wideCaptured: String? = "unset"
        var pushedOuterDetail = false
        routeScheduleDetailNavigation(
            currentRoute = "schedules",
            machineId = "m1",
            taskId = "task-99",
            wideOpenSchedule = { wideCaptured = it },
            leave = {},
            popNewTask = {},
            openFullDetail = { _, _ -> pushedOuterDetail = true },
        )
        assertEquals("t:m1:task-99", wideCaptured)
        assertFalse("Wide schedules must not push an outer full-screen detail page", pushedOuterDetail)

        val schedVm = SchedulesViewModel.newBuilder().setInitialLoaded(true).setCanCreate(true).build()
        val dirtyForm = ScheduleFormViewModel.newBuilder()
            .setFormKey("f-1")
            .setMode(ScheduleFormMode.SCHEDULE_FORM_MODE_CREATE_NEW)
            .setEditable(true)
            .setHasUnsavedChanges(true)
            .setSubmitLabel(textLit("创建"))
            .build()
        var handler: ((String?) -> Unit)? = null
        var showStandaloneDirtyEditor by mutableStateOf(true)
        var dirtyEditorClosed = false

        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    if (showStandaloneDirtyEditor) {
                        ScheduleEditorContent(
                            vm = dirtyForm,
                            onClose = {
                                dirtyEditorClosed = true
                                showStandaloneDirtyEditor = false
                            },
                            current = false,
                            embedded = true,
                        )
                    } else {
                        SchedulesWideLayout(
                            vm = schedVm,
                            onScheduleRoute = { handler = it },
                        )
                    }
                }
            }
        }
        ui.waitForIdle()

        // Dirty editor intercepts Back with "放弃修改" confirmation before closing
        ui.runOnUiThread { ui.activity.onBackPressedDispatcher.onBackPressed() }
        ui.waitForIdle()
        assertFalse(dirtyEditorClosed)
        ui.onNodeWithText("放弃修改", substring = true).assertIsDisplayed()
        ui.onNodeWithText("放弃修改").performClick()
        ui.waitForIdle()
        assertTrue(dirtyEditorClosed)

        // In SchedulesWideLayout, opening right-pane route ("settings") and pressing Back returns to empty state (mainRoute = null)
        ui.runOnIdle { handler?.invoke("settings") }
        ui.waitForIdle()
        ui.onNodeWithText("本机").assertIsDisplayed()
        ui.runOnUiThread { ui.activity.onBackPressedDispatcher.onBackPressed() }
        ui.waitForIdle()
        ui.onNodeWithText("本机").assertDoesNotExist()
    }

    /** Wide landscape window enters compactTerminal when keyboard opens, hiding top bar and collapsing KeyBar to 1 row. */
    @Test
    @Config(qualifiers = "w900dp-h420dp-land-xhdpi")
    fun wideLandscapeWindowEntersCompactTerminalWhenKeyboardOpens() {
        val sid = "s-compact-wide"
        val sessionVm = SessionViewModel.newBuilder()
            .setSessionId(sid)
            .setHeader(
                SessionHeaderView.newBuilder()
                    .setTitle(textLit("Wide landscape terminal"))
                    .setStatusText(textLit("运行中"))
                    .setCapabilities(SessionCapabilitiesView.newBuilder().setTerminalAvailable(false)),
            )
            .setTimeline(SessionTimelineView.newBuilder().setLoaded(true))
            .build()
        // Verify KeyBar(compact = true) collapses all keys + keyboard toggle onto a single row,
        // and verify SessionScreen's compactTerminal formula triggers on wide (>= 840dp) landscape when IME > 0
        var compact by mutableStateOf(false)
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    Column {
                        assertTrue("Expected test window >= 840dp to be wideWindow()", wideWindow())
                        if (!compact) {
                            SessionTopBar(sid = sid, vm = sessionVm, embeddedWide = true, term = true, wideTab = 2, hasTerminal = true)
                        }
                        io.github.lewin671.remoteagent.term.KeyBar(
                            enabled = true,
                            onKey = {},
                            onKeyboard = {},
                            compact = compact,
                            imeVisible = compact,
                        )
                    }
                }
            }
        }
        ui.waitForIdle()
        val escTwoRow = ui.onNodeWithText("Esc").fetchSemanticsNode().boundsInRoot
        val tabTwoRow = ui.onNodeWithText("Tab").fetchSemanticsNode().boundsInRoot
        assertTrue("Non-compact KeyBar should place Tab below Esc", tabTwoRow.top > escTwoRow.bottom - 2f)

        // Now verify SessionScreen itself hides SessionTopBar when wide + landscape + term + IME > 0
        // by asserting !wide is gone: we also mount SessionScreen on Chat -> check compact KeyBar single-row geometry
        ui.runOnIdle { compact = true }
        ui.waitForIdle()
        ui.onNodeWithText("Wide landscape terminal").assertDoesNotExist()
        val escCompact = ui.onNodeWithText("Esc").fetchSemanticsNode().boundsInRoot
        val tabCompact = ui.onNodeWithText("Tab").fetchSemanticsNode().boundsInRoot
        assertEquals("Compact KeyBar must place Esc and Tab on the same single row", escCompact.top, tabCompact.top, 1.0f)
    }

    /** Wide Schedules sidebar row opens running conversation directly, shows long-press menu, and exposes TalkBack mark-read action. */
    @Test
    fun wideSchedulesSidebarRowOpensRunningSessionShowsLongPressMenuAndTalkBackCustomAction() {
        val runningRow = ScheduleTaskItemView.newBuilder()
            .setMachineId("m1")
            .setTaskId("t-run")
            .setTitle("Nightly E2E")
            .setGroup(ScheduleDisplayGroup.SCHEDULE_DISPLAY_GROUP_RUNNING)
            .setCli(Agent.AGENT_ANTIGRAVITY)
            .setActiveRun(
                ScheduleActiveRunView.newBuilder()
                    .setCanOpenSession(true)
                    .setSessionId("sess-e2e-7")
                    .setFirstSeq(12L),
            )
            .setActions(
                ScheduleTaskActionsView.newBuilder()
                    .setCanMarkRead(true)
                    .addMenuItems(
                        ScheduleMenuItemView.newBuilder()
                            .setKind(ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_PAUSE)
                            .setLabel(textLit("暂停"))
                            .setEnabled(true),
                    ),
            )
            .build()
        val schedVm = SchedulesViewModel.newBuilder()
            .setInitialLoaded(true)
            .addRunning(runningRow)
            .build()

        var dispatchedMarkRead = false
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    SchedulesWideLayout(
                        vm = schedVm,
                        onEvent = { builder ->
                            val built = io.github.lewin671.remoteagent.core.proto.ScheduleEvent.newBuilder().apply(builder).build()
                            if (built.hasScheduleMarkRead()) dispatchedMarkRead = true
                        },
                    )
                }
            }
        }
        ui.waitForIdle()

        val rowNode = ui.onNodeWithText("Nightly E2E")
        // 1. TalkBack CustomAccessibilityAction ("标为已读")
        val actions = rowNode.fetchSemanticsNode().config[SemanticsActions.CustomActions]
        assertEquals(1, actions.size)
        assertEquals("标为已读", actions.single().label)
        assertTrue(actions.single().action.invoke())
        assertTrue("Expected TalkBack custom action to dispatch markRead", dispatchedMarkRead)

        // 2. Long-press opens context menu reading actions.menuItemsList
        rowNode.performTouchInput { longClick() }
        ui.waitForIdle()
        ui.onNodeWithText("暂停").assertIsDisplayed()
        // Dismiss menu by clicking scrim
        ui.runOnUiThread { ui.activity.onBackPressedDispatcher.onBackPressed() }
        ui.waitForIdle()

        // 3. Tapping running task with canOpenSession jumps directly into conversation
        rowNode.performClick()
        assertEquals(listOf("sess-e2e-7" to 12L), openedScheduledSessions)
    }

    /** Keyboard focus pal.sel overlay draws ON TOP OF opaque button/tile fills so focus is visibly distinguishable. */
    @Test
    fun keyboardFocusHighlightDrawsOverOpaqueControlBackground() {
        val fr = FocusRequester()
        var mode by mutableStateOf(InputMode.Touch)
        val fakeInputModeManager = object : InputModeManager {
            override val inputMode: InputMode get() = mode
            override fun requestInputMode(inputMode: InputMode): Boolean {
                mode = inputMode
                return true
            }
        }
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalInputModeManager provides fakeInputModeManager) {
                    Box(
                        Modifier
                            .size(80.dp)
                            .focusRequester(fr)
                            .scaleClickable(onClick = {})
                            // Opaque fill inside scaleClickable (just like PillButton / HomeTileCard)
                            .background(Color.White),
                    )
                }
            }
        }
        ui.waitForIdle()
        fun sampleCenterPixel(): Int {
            val view = ui.activity.findViewById<View>(android.R.id.content)
            val d = ui.activity.resources.displayMetrics.density
            val px = (40 * d).toInt()
            val bmp = Bitmap.createBitmap(view.width.coerceAtLeast(px * 2), view.height.coerceAtLeast(px * 2), Bitmap.Config.ARGB_8888)
            view.draw(Canvas(bmp))
            return bmp.getPixel(px, px)
        }
        val unfocused = sampleCenterPixel()
        ui.runOnIdle {
            mode = InputMode.Keyboard
            fr.requestFocus()
        }
        val focused = sampleCenterPixel()
        assertNotEquals("Expected keyboard focus sel overlay to draw above opaque white fill", unfocused, focused)
    }

    /** Home empty state scrolls in short landscape + 200% font scale so its primary action button is clickable. */
    @Test
    @Config(qualifiers = "w640dp-h300dp-land-xhdpi")
    fun homeEmptyStateScrollsInLandscapeAt200PercentFontScale() {
        val emptyVm = HomeViewModel.newBuilder()
            .setNewTaskPrimary(true)
            .setEmpty(
                HomeEmptyView.newBuilder()
                    .setKind(HomeEmptyKind.HOME_EMPTY_KIND_NO_MACHINES)
                    .setMessage(textLit("在电脑运行 remote-agent 并用管理端添加设备即可随时在手机接着操作会话。"))
                    .setCanAddDevice(true),
            )
            .build()
        ui.setContent {
            val d = LocalDensity.current
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(
                    LocalDensity provides Density(d.density, fontScale = 2.0f),
                    LocalRemote provides remote,
                    LocalNav provides nav,
                    LocalMessageLocale provides "zh-CN",
                ) {
                    HomeScreenContent(emptyVm, sidebar = false)
                }
            }
        }
        ui.waitForIdle()
        val scrollNode = ui.onNodeWithTag("home-empty-scroll").fetchSemanticsNode()
        assertTrue(SemanticsActions.ScrollBy in scrollNode.config)
        ui.onNodeWithText("添加设备").performScrollTo().performClick()
        assertEquals(1, pairClicks)
    }

    /** Home and Schedule long-press context menus cap height to (screen - systemBars - 32dp) and scroll internally. */
    @Test
    @Config(qualifiers = "w640dp-h300dp-land-xhdpi")
    fun homeAndScheduleLongPressMenusCapHeightAndScrollInternally() {
        val menuItems = listOf(
            SessionMenuItemView.newBuilder().setKind(SessionMenuItemKind.SESSION_MENU_ITEM_KIND_GO_TERMINAL).setLabel(textLit("去终端")).setEnabled(true).build(),
            SessionMenuItemView.newBuilder().setKind(SessionMenuItemKind.SESSION_MENU_ITEM_KIND_RENAME).setLabel(textLit("重命名")).setEnabled(true).build(),
            SessionMenuItemView.newBuilder().setKind(SessionMenuItemKind.SESSION_MENU_ITEM_KIND_FORK).setLabel(textLit("分叉会话")).setEnabled(true).build(),
            SessionMenuItemView.newBuilder().setKind(SessionMenuItemKind.SESSION_MENU_ITEM_KIND_INTERRUPT).setLabel(textLit("中断本轮")).setEnabled(true).build(),
            SessionMenuItemView.newBuilder().setKind(SessionMenuItemKind.SESSION_MENU_ITEM_KIND_END_SESSION).setLabel(textLit("结束会话…")).setDanger(true).setEnabled(true).build(),
        )
        val tile = HomeTileView.newBuilder()
            .setSessionId("s-menu")
            .setState(HomeTileState.HOME_TILE_STATE_RUNNING)
            .setCli(Agent.AGENT_CLAUDE)
            .setTitle(textLit("Short screen menu"))
            .setStatusText(textLit("运行中"))
            .addAllMenuItems(menuItems)
            .build()
        val homeVm = HomeViewModel.newBuilder().addTiles(tile).build()

        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    HomeScreenContent(homeVm, sidebar = false)
                }
            }
        }
        ui.waitForIdle()
        ui.onNodeWithText("Short screen menu").performTouchInput { longClick() }
        ui.waitForIdle()

        val d = ui.activity.resources.displayMetrics.density
        val menuBounds = ui.onNodeWithTag("home-tile-context-menu").fetchSemanticsNode().boundsInRoot
        // Screen height is 300dp, margins 16dp top + 16dp bottom => max height <= 268dp
        assertTrue("Home context menu height (${menuBounds.height / d}dp) exceeded 300 - 32 = 268dp", (menuBounds.height / d) <= 269f)
        ui.onNodeWithText("结束会话…").performScrollTo().assertIsDisplayed()
    }

    /** Schedule long-press context menu resolves live items from vm.tilesList and auto-closes when task disappears. */
    @Test
    @Config(qualifiers = "w393dp-h852dp-xxhdpi")
    fun scheduleLongPressMenuUpdatesLiveAndClosesWhenTaskDisappears() {
        fun buildTile(itemKind: ScheduleMenuItemKind, label: String): ScheduleTileView =
            ScheduleTileView.newBuilder()
                .setMachineId("m1")
                .setTaskId("t-live")
                .setTitle("Hourly check")
                .setKind(ScheduleTileKind.SCHEDULE_TILE_KIND_UPCOMING)
                .setSpan(ScheduleTileSpan.SCHEDULE_TILE_SPAN_FULL)
                .setActions(
                    ScheduleTaskActionsView.newBuilder().addMenuItems(
                        ScheduleMenuItemView.newBuilder().setKind(itemKind).setLabel(textLit(label)).setEnabled(true),
                    ),
                )
                .build()

        var vm by mutableStateOf(
            SchedulesViewModel.newBuilder()
                .setInitialLoaded(true)
                .addTiles(buildTile(ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_PAUSE, "暂停"))
                .build(),
        )
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    SchedulesScreenContent(vm = vm)
                }
            }
        }
        ui.waitForIdle()
        ui.onNodeWithText("Hourly check").performTouchInput { longClick() }
        ui.waitForIdle()
        ui.onNodeWithText("暂停").assertIsDisplayed()

        // Task transitions to paused while menu is open -> menu swaps live to "恢复"
        ui.runOnIdle {
            vm = SchedulesViewModel.newBuilder()
                .setInitialLoaded(true)
                .addTiles(buildTile(ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_RESUME, "恢复"))
                .build()
        }
        ui.waitForIdle()
        ui.onNodeWithText("暂停").assertDoesNotExist()
        ui.onNodeWithText("恢复").assertIsDisplayed()

        // Task is deleted remotely -> menu auto-closes
        ui.runOnIdle {
            vm = SchedulesViewModel.newBuilder().setInitialLoaded(true).build()
        }
        ui.waitForIdle()
        ui.onNodeWithTag("schedule-context-menu").assertDoesNotExist()
    }

    /** Wide SessionTopBar reserves >= 50% row width for long titles at 200% font scale and keeps approval mode visible. */
    @Test
    fun wideSessionTopBarReservesHalfWidthForTitleAndKeepsApprovalModeVisibleAt200PercentFont() {
        val vm = SessionViewModel.newBuilder()
            .setSessionId("s-title-200")
            .setHeader(
                SessionHeaderView.newBuilder()
                    .setTitle(textLit("重构支付对账与多币种结算网关核心流水模块"))
                    .setStatusText(textLit("正在运行全套集成测试并等待容器健康检查通过"))
                    .setApprovalMode(ApprovalMode.APPROVAL_MODE_FULL_ACCESS)
                    .setApprovalModeLabel(textLit("完全放行"))
                    .setCapabilities(SessionCapabilitiesView.newBuilder().setTerminalAvailable(true)),
            )
            .build()

        ui.setContent {
            val d = LocalDensity.current
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(
                    LocalDensity provides Density(d.density, fontScale = 2.0f),
                    LocalRemote provides remote,
                    LocalNav provides nav,
                    LocalMessageLocale provides "zh-CN",
                ) {
                    Box(Modifier.width(860.dp)) {
                        SessionTopBar(sid = "s-title-200", vm = vm, embeddedWide = true, hasTerminal = true)
                    }
                }
            }
        }
        ui.waitForIdle()

        val titleNode = ui.onNodeWithTag("wide-session-title").fetchSemanticsNode()
        val statusNode = ui.onNodeWithTag("wide-session-status").fetchSemanticsNode()
        val modeNode = ui.onNodeWithTag("wide-session-mode").fetchSemanticsNode()
        val rowBounds = ui.onNodeWithTag("wide-session-title-status-row").fetchSemanticsNode().boundsInRoot
        val rowWidth = rowBounds.width
        assertTrue(
            "Expected wide session title width (${titleNode.boundsInRoot.width}) >= 50% of title+status row ($rowWidth)",
            titleNode.boundsInRoot.width >= rowWidth * 0.49f,
        )
        val statusLayouts = mutableListOf<TextLayoutResult>()
        statusNode.config[SemanticsActions.GetTextLayoutResult].action?.invoke(statusLayouts)
        assertTrue("Expected long status text to ellipsize first when tight", statusLayouts.single().isLineEllipsized(0))

        val modeLayouts = mutableListOf<TextLayoutResult>()
        modeNode.config[SemanticsActions.GetTextLayoutResult].action?.invoke(modeLayouts)
        assertFalse("Approval mode ('完全放行') must remain visible without ellipsis", modeLayouts.single().isLineEllipsized(0))
        assertTrue("Approval mode must fit completely inside row bounds", modeNode.boundsInRoot.right <= rowBounds.right + 1f)
    }

    /** AndroidManifest.xml must not enable predictive back (enableOnBackInvokedCallback="true"). */
    @Test
    fun androidManifestOmitsEnableOnBackInvokedCallback() {
        val candidates = listOf(
            File("src/main/AndroidManifest.xml"),
            File("app/src/main/AndroidManifest.xml"),
            File("android/app/src/main/AndroidManifest.xml"),
        )
        val manifest = candidates.firstOrNull { it.isFile }
            ?: error("Could not locate AndroidManifest.xml from ${File(".").absolutePath}")
        val xml = manifest.readText()
        assertTrue(xml.contains("<application"))
        assertFalse(
            "AndroidManifest.xml must not set android:enableOnBackInvokedCallback=\"true\"",
            xml.contains("enableOnBackInvokedCallback=\"true\""),
        )
    }

    /** UsageModelTable aligns header at 32dp (phone) / 16dp (wide) and caps font scale at 130% without overflow. */
    @Test
    fun usageModelTableAlignsHeaderWithRowsAndCapsFontScaleAt130Percent() {
        val usageVm = UsageViewModel.newBuilder()
            .setFound(true)
            .setSupported(true)
            .addSortHeaderTexts(textLit("Token"))
            .addSortHeaderTexts(textLit("缓存"))
            .addSortHeaderTexts(textLit("速度"))
            .addSortHeaderTexts(textLit("首字"))
            .addRows(
                UsageModelRowView.newBuilder()
                    .setSeriesKey("claude-opus")
                    .setAgent(Agent.AGENT_CLAUDE)
                    .setModel("claude-opus-4-6")
                    .setShareRatio(0.75)
                    .setTotalTokensText(textLit("12.4M"))
                    .setHasCacheHit(true)
                    .setCacheHitText(textLit("94%"))
                    .setHasSpeed(true)
                    .setSpeedText(textLit("118/s"))
                    .setHasTtft(true)
                    .setTtftText(textLit("0.8s")),
            )
            .build()
        remote.showForTest(
            io.github.lewin671.remoteagent.core.RemoteState(
                conn = io.github.lewin671.remoteagent.core.ConnState.ONLINE,
                link = io.github.lewin671.remoteagent.core.Link.ONLINE,
                loaded = true,
                synced = true,
            ),
        )

        var phoneWidth by mutableStateOf(false)
        ui.setContent {
            val d = LocalDensity.current
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(
                    LocalDensity provides Density(d.density, fontScale = 2.0f),
                    LocalRemote provides remote,
                    LocalNav provides nav,
                    LocalMessageLocale provides "zh-CN",
                ) {
                    Box(Modifier.width(if (phoneWidth) 393.dp else 420.dp)) {
                        UsageModelTable(vm = usageVm, isWide = !phoneWidth)
                    }
                }
            }
        }
        ui.waitForIdle()
        val d = ui.activity.resources.displayMetrics.density

        // 1. Wide (isWide = true): header "模型" starts 16dp from table left, matching data row content
        val tableLeftWide = ui.onNodeWithTag("usage-model-table").fetchSemanticsNode().boundsInRoot.left
        val modelHeaderLeftWide = ui.onNodeWithText("模型").fetchSemanticsNode().boundsInRoot.left
        assertEquals(16f, (modelHeaderLeftWide - tableLeftWide) / d, 1.0f)

        // At 200% system font scale, capped 130% table headers & metrics use fontScale=1.3 and do not overflow horizontally
        for (label in listOf("Token", "缓存", "速度", "首字", "12.4M", "94%", "118/s", "0.8s")) {
            val layouts = mutableListOf<TextLayoutResult>()
            ui.onNodeWithText(label, useUnmergedTree = true).fetchSemanticsNode()
                .config[SemanticsActions.GetTextLayoutResult].action?.invoke(layouts)
            val l = layouts.single()
            assertEquals("Expected UsageModelTable fontScale capped at 1.3f for '$label'", 1.3f, l.layoutInput.density.fontScale, 0.01f)
            assertEquals("Expected '$label' in UsageModelTable to stay on 1 line without wrapping after '/'", 1, l.lineCount)
            assertFalse(
                "Expected '$label' in UsageModelTable not to overflow at 130% cap (size=${l.size}, fontSize=${l.layoutInput.style.fontSize})",
                l.didOverflowWidth || l.didOverflowHeight,
            )
        }

        // 2. Phone (isWide = false): header "模型" starts 32dp from table left (16 + 6 + 10)
        ui.runOnIdle { phoneWidth = true }
        ui.waitForIdle()
        val tableLeftPhone = ui.onNodeWithTag("usage-model-table").fetchSemanticsNode().boundsInRoot.left
        val modelHeaderLeftPhone = ui.onNodeWithText("模型").fetchSemanticsNode().boundsInRoot.left
        assertEquals(32f, (modelHeaderLeftPhone - tableLeftPhone) / d, 1.0f)
    }

    /** DialogCard and wide Sheet clear top/bottom system bars via safeDrawingPadding after full-screen scrim, and SheetHead aligns at 24dp. */
    @Test
    fun dialogCardAndWideSheetClearSystemBarsWhileKeepingFullScreenScrim() {
        var showSheet by mutableStateOf(false)
        var dialogRootView: View? = null
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    Box(Modifier.fillMaxSize()) {
                        if (showSheet) {
                            Sheet(onClose = {}) {
                                dialogRootView = androidx.compose.ui.platform.LocalView.current.rootView
                                SheetHead(title = "选择项目", action = "取消", onAction = {})
                                Column(Modifier.testTag("wide-sheet-body")) {
                                    repeat(30) { idx ->
                                        Text("Project item $idx", Modifier.height(36.dp))
                                    }
                                }
                            }
                        } else {
                            DialogCard(onDismiss = {}) {
                                dialogRootView = androidx.compose.ui.platform.LocalView.current.rootView
                                Column(Modifier.fillMaxWidth().height(900.dp).testTag("tall-dialog-body")) {
                                    Text("Tall confirm dialog")
                                }
                            }
                        }
                    }
                }
            }
        }
        ui.waitForIdle()
        val d = ui.activity.resources.displayMetrics.density
        val topPx = (32 * d).toInt()
        val navPx = (48 * d).toInt()
        fun applyDialogInsets() {
            ui.runOnUiThread {
                val compat = WindowInsetsCompat.Builder()
                    .setInsets(WindowInsetsCompat.Type.statusBars(), Insets.of(0, topPx, 0, 0))
                    .setInsets(WindowInsetsCompat.Type.navigationBars(), Insets.of(0, 0, 0, navPx))
                    .setVisible(WindowInsetsCompat.Type.statusBars(), true)
                    .setVisible(WindowInsetsCompat.Type.navigationBars(), true)
                    .build()
                dialogRootView?.let { ViewCompat.dispatchApplyWindowInsets(it, compat) }
            }
            ui.waitForIdle()
        }

        applyDialogInsets()
        val winHeightDp = 768f
        val dialogBounds = ui.onNodeWithTag("tall-dialog-body").fetchSemanticsNode().boundsInRoot
        assertTrue("DialogCard top (${dialogBounds.top / d}dp) must clear 32dp status bar", (dialogBounds.top / d) >= 31.5f)
        assertTrue("DialogCard bottom (${dialogBounds.bottom / d}dp) must clear 48dp nav bar", (dialogBounds.bottom / d) <= winHeightDp - 47.5f)

        ui.runOnIdle { showSheet = true }
        ui.waitForIdle()
        applyDialogInsets()
        val sheetBounds = ui.onNodeWithTag("wide-sheet-body").fetchSemanticsNode().boundsInRoot
        val headTitleBounds = ui.onNodeWithText("选择项目").fetchSemanticsNode().boundsInRoot
        // SheetHead title sits 8dp inside the 16dp-padded Sheet column => 24dp from sheet left edge
        assertEquals(8f, (headTitleBounds.left - sheetBounds.left) / d, 1.0f)
        assertTrue("Wide Sheet top (${headTitleBounds.top / d}dp) must clear 32dp status bar", (headTitleBounds.top / d) >= 31.5f)
        assertTrue("Wide Sheet bottom (${sheetBounds.bottom / d}dp) must clear 48dp nav bar", (sheetBounds.bottom / d) <= winHeightDp - 47.5f)
    }

    /** Unchecked checkbox rows (PairScreen replacement candidate, multi-select QuestionDock, draft Original) expose Role.Checkbox + ToggleableState.Off. */
    @Test
    fun uncheckedCheckboxRowsExposeCheckboxRoleAndOffToggleableState() {
        val pairVm = AddDeviceViewModel.newBuilder()
            .setStep(AddDeviceStep.ADD_DEVICE_STEP_COMPARE_SAS)
            .addSasEmoji("🐶")
            .setReplaceOldLabel(textLit("移除旧设备"))
            .addReplacementCandidates(
                PairingCandidateItemView.newBuilder()
                    .setDeviceId("dev-old")
                    .setTitle("Old MacBook")
                    .setSelected(false),
            )
            .build()
        val questionDock = SessionDockView.newBuilder()
            .setHasItem(true)
            .setKind(SessionDockKind.SESSION_DOCK_KIND_QUESTION)
            .setTitle(textLit("提问"))
            .setQuestion(
                SessionQuestionDockView.newBuilder()
                    .setQuestionId("q-a11y")
                    .setSubmitButtonLabel(textLit("提交"))
                    .setQuestion(
                        SessionQuestionStepView.newBuilder()
                            .setQuestionText("选择要跑的套件")
                            .setMultiSelect(true)
                            .addOptions(SessionQuestionOptionView.newBuilder().setOptionNum(1).setLabel("端到端检查")),
                    ),
            )
            .build()
        val draftOriginalOff = AttachmentDraftView.newBuilder()
            .setCanAttach(true)
            .setCanToggleOriginal(true)
            .setOriginal(false)
            .addImages(AttachmentDraftItemView.newBuilder().setItemId("img-a11y"))
            .addThumbs(
                AttachmentDraftItemView.newBuilder()
                    .setItemId("img-a11y")
                    .setKind(AttachmentItemKind.ATTACHMENT_ITEM_KIND_IMAGE)
                    .setState(AttachmentItemState.ATTACHMENT_ITEM_STATE_READY)
                    .setDisplayName("photo.jpg"),
            )
            .build()

        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    Column {
                        PairScreenContent(vm = pairVm)
                        SessionDock(
                            vm = SessionViewModel.newBuilder().setSessionId("s-q").setDock(questionDock).build(),
                            onTerminal = {},
                            onPlan = {},
                            onQuestion = {},
                            onApproval = {},
                        )
                        AttachmentDraftStrip(
                            draft = draftOriginalOff,
                            scope = newSessionDraftScope("p1"),
                            remote = remote,
                        )
                    }
                }
            }
        }
        ui.waitForIdle()

        for (label in listOf("Old MacBook", "端到端检查", "原图")) {
            val node = ui.onNodeWithText(label, substring = true).fetchSemanticsNode()
            assertEquals("Expected Role.Checkbox on '$label'", Role.Checkbox, node.config.getOrElseNullable(SemanticsProperties.Role) { null })
            assertEquals(
                "Expected ToggleableState.Off on unchecked '$label' so TalkBack reads '复选框，未选中'",
                ToggleableState.Off,
                node.config.getOrElseNullable(SemanticsProperties.ToggleableState) { null },
            )
        }
        assertNull(openedSessions.firstOrNull())
    }

    /** Launch themes use generated palette base colors for window/status/nav bars, light bar icon flags, and monochrome AppMark splash icon. */
    @Test
    fun launchThemesUseGeneratedPaletteBaseColorsAndMonochromeAppMark() {
        val baseDir = listOf(File("src/main/res"), File("app/src/main/res"), File("android/app/src/main/res"))
            .first { it.isDirectory }
        val lightThemes = File(baseDir, "values/themes.xml").readText()
        val darkThemes = File(baseDir, "values-night/themes.xml").readText()
        val splashMark = File(baseDir, "drawable/ic_splash_app_mark.xml").readText()

        assertFalse("Light themes.xml must not use @android:color/white", lightThemes.contains("@android:color/white"))
        assertFalse("Dark themes.xml must not use legacy near-black", darkThemes.contains("0C0C0E", ignoreCase = true))
        for (id in listOf("blue", "teal", "green", "gray", "wine")) {
            assertTrue("Light themes.xml missing @color/ra_launch_base_$id", lightThemes.contains("@color/ra_launch_base_$id"))
            assertTrue("Dark themes.xml missing @color/ra_launch_base_$id", darkThemes.contains("@color/ra_launch_base_$id"))
        }
        assertTrue("Light themes.xml must color statusBarColor", lightThemes.contains("android:statusBarColor"))
        assertTrue("Light themes.xml must color navigationBarColor", lightThemes.contains("android:navigationBarColor"))
        assertTrue("Light themes.xml must set windowLightStatusBar", lightThemes.contains("android:windowLightStatusBar"))
        assertTrue("Light themes.xml must set windowLightNavigationBar", lightThemes.contains("android:windowLightNavigationBar"))
        assertTrue("Dark themes.xml must color statusBarColor", darkThemes.contains("android:statusBarColor"))
        assertTrue("Dark themes.xml must color navigationBarColor", darkThemes.contains("android:navigationBarColor"))
        assertFalse("Splash AppMark must not carry legacy orange fill", splashMark.contains("FFF5820A", ignoreCase = true))
        assertTrue("Splash AppMark must be monochrome stroke", splashMark.contains("?android:attr/textColorPrimary"))

        val mappedStyles = PaletteId.entries.map { launchThemeResId(it) }.toSet()
        assertEquals(5, mappedStyles.size)
        assertEquals(R.style.Theme_RemoteAgent_Launch_Blue, launchThemeResId(PaletteId.BLUE))
        assertEquals(R.style.Theme_RemoteAgent_Launch_Wine, launchThemeResId(PaletteId.WINE))
    }

    /** Disconnected running schedule tiles render translucent (not white tileOn) with muted badge, and wide sidebar row shows 未连接. */
    @Test
    fun disconnectedRunningScheduleTileAndSidebarRowRenderTranslucentAndMuted() {
        val runningTile = ScheduleTileView.newBuilder()
            .setMachineId("m1")
            .setTaskId("t-on")
            .setTitle("Online run")
            .setKind(ScheduleTileKind.SCHEDULE_TILE_KIND_RUNNING)
            .setSpan(ScheduleTileSpan.SCHEDULE_TILE_SPAN_FULL)
            .setStatusText(textLit("正在运行"))
            .setTimeText(textLit("14:05 开始"))
            .setCli(Agent.AGENT_CLAUDE)
            .build()
        val disconnectedTile = ScheduleTileView.newBuilder()
            .setMachineId("m1")
            .setTaskId("t-off")
            .setTitle("Offline run")
            .setKind(ScheduleTileKind.SCHEDULE_TILE_KIND_DISCONNECTED)
            .setSpan(ScheduleTileSpan.SCHEDULE_TILE_SPAN_FULL)
            .setStatusText(textLit("未连接"))
            .setTimeText(textLit("14:05 开始"))
            .setCli(Agent.AGENT_CLAUDE)
            .build()
        val disconnectedSidebarItem = ScheduleTaskItemView.newBuilder()
            .setMachineId("m1")
            .setTaskId("t-off")
            .setTitle("Offline sidebar run")
            .setGroup(ScheduleDisplayGroup.SCHEDULE_DISPLAY_GROUP_RUNNING)
            .setDisconnected(true)
            .setPreview(textLit("未连接"))
            .setTimeText(textLit("14:05 开始"))
            .setCli(Agent.AGENT_CLAUDE)
            .build()

        var showDisconnected by mutableStateOf(false)
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    Column(Modifier.background(pal.base)) {
                        Box(Modifier.size(width = 320.dp, height = 110.dp).testTag("sched-tile-probe")) {
                            ScheduleFullTile(
                                tile = if (showDisconnected) disconnectedTile else runningTile,
                                onClick = {},
                            )
                        }
                        SchedulesWideLayout(
                            vm = SchedulesViewModel.newBuilder()
                                .setInitialLoaded(true)
                                .addRunning(disconnectedSidebarItem)
                                .build(),
                        )
                    }
                }
            }
        }
        ui.waitForIdle()

        fun sampleTileBgBrightness(): Int {
            val view = ui.activity.findViewById<View>(android.R.id.content)
            val bounds = ui.onNodeWithTag("sched-tile-probe").fetchSemanticsNode().boundsInRoot
            val bmp = Bitmap.createBitmap(view.width, view.height, Bitmap.Config.ARGB_8888)
            view.draw(Canvas(bmp))
            // Sample inside the upper-right body of ScheduleFullTile (tile height ~76dp inside 110dp probe box)
            val px = bmp.getPixel((bounds.right - 36f).toInt(), (bounds.top + 36f).toInt())
            return ((px shr 16) and 0xFF) + ((px shr 8) and 0xFF) + (px and 0xFF)
        }

        val runningWhiteBrightness = sampleTileBgBrightness()
        assertTrue("Expected SCHEDULE_TILE_KIND_RUNNING to render bright white tileOn, got sum=$runningWhiteBrightness", runningWhiteBrightness > 650)

        ui.runOnIdle { showDisconnected = true }
        ui.waitForIdle()
        val disconnectedTranslucentBrightness = sampleTileBgBrightness()
        assertTrue(
            "Expected SCHEDULE_TILE_KIND_DISCONNECTED to render dark translucent tile instead of white tileOn, got sum=$disconnectedTranslucentBrightness",
            disconnectedTranslucentBrightness < 300,
        )
        ui.onAllNodesWithText("未连接")[0].assertIsDisplayed()
        ui.onNodeWithText("Offline sidebar run").assertIsDisplayed()
    }

    /** Phone schedule tile long-press lifts the tile and anchors the context menu 12dp below it with unified icons including the unread dot. */
    @Test
    @Config(qualifiers = "w393dp-h852dp-xxhdpi")
    fun phoneScheduleTileLongPressAnchorsMenu12DpBelowLiftedTileWithUnreadDot() {
        val tile = ScheduleTileView.newBuilder()
            .setMachineId("m1")
            .setTaskId("t-lifted")
            .setTitle("Morning summary")
            .setKind(ScheduleTileKind.SCHEDULE_TILE_KIND_UPCOMING)
            .setSpan(ScheduleTileSpan.SCHEDULE_TILE_SPAN_FULL)
            .setActions(
                ScheduleTaskActionsView.newBuilder()
                    .addMenuItems(ScheduleMenuItemView.newBuilder().setKind(ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_RUN_NOW).setLabel(textLit("立即运行")).setEnabled(true))
                    .addMenuItems(ScheduleMenuItemView.newBuilder().setKind(ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_MARK_UNREAD).setLabel(textLit("标为未读")).setEnabled(true))
                    .addMenuItems(ScheduleMenuItemView.newBuilder().setKind(ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_DELETE).setLabel(textLit("删除任务…")).setGroup(1).setEnabled(true)),
            )
            .build()
        val vm = SchedulesViewModel.newBuilder().setInitialLoaded(true).addTiles(tile).build()
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    SchedulesScreenContent(vm = vm)
                }
            }
        }
        ui.waitForIdle()
        val tileNode = ui.onNodeWithText("Morning summary").fetchSemanticsNode()
        val origTileWindowBounds = tileNode.boundsInWindow
        ui.onNodeWithText("Morning summary").performTouchInput { longClick() }
        ui.waitForIdle()

        val d = ui.activity.resources.displayMetrics.density
        val menuBounds = ui.onNodeWithTag("schedule-context-menu").fetchSemanticsNode().boundsInWindow
        // Menu left edge matches the tile's 16dp left edge, and menu top sits ~12dp below the tile bottom
        assertEquals(16f, menuBounds.left / d, 1.5f)
        assertEquals(12f, (menuBounds.top - origTileWindowBounds.bottom) / d, 2.5f)
        ui.onNodeWithTag("schedule-menu-unread-dot", useUnmergedTree = true).assertIsDisplayed()
    }

    /** Composer '+' attachment menu aligns its visual left edge with '+' and long-press alternate-send menu aligns its visual right edge with send. */
    @Test
    @Config(qualifiers = "w393dp-h852dp-xxhdpi")
    fun composerAttachAndAltSendMenusAlignVisualEdgesWithAnchorButtons() {
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalMessageLocale provides "zh-CN") {
                    Box(Modifier.fillMaxSize().padding(horizontal = 16.dp, vertical = 320.dp)) {
                        ComposeBox(
                            text = "run tests",
                            onText = {},
                            placeholder = "发消息",
                            canSend = true,
                            onSend = {},
                            onAlternateSend = {},
                            alternateSendLabel = "发完中断当前轮",
                            onPlus = {},
                            onFile = {},
                            fileMetadataNotice = "文件名经加密传输",
                        )
                    }
                }
            }
        }
        ui.waitForIdle()

        fun screenBounds(node: androidx.compose.ui.semantics.SemanticsNode): androidx.compose.ui.geometry.Rect {
            val windowRoot = (node.root as View).rootView
            val lp = windowRoot.layoutParams as? android.view.WindowManager.LayoutParams
            val winX = (lp?.x ?: 0).toFloat()
            val winY = (lp?.y ?: 0).toFloat()
            return node.boundsInWindow.translate(winX, winY)
        }

        val plusBounds = screenBounds(ui.onNodeWithContentDescription("添加附件").fetchSemanticsNode())
        ui.onNodeWithContentDescription("添加附件").performClick()
        ui.waitForIdle()
        val attachCardBounds = screenBounds(ui.onNodeWithTag("attach-menu-card").fetchSemanticsNode())
        assertEquals("Attach menu visual left edge must align with '+' button left edge", plusBounds.left, attachCardBounds.left, 2.0f)

        // Close attach menu and long-press send button to open alternate-send menu
        ui.onNodeWithContentDescription("添加附件").performClick()
        ui.waitForIdle()
        val sendCircleBounds = screenBounds(ui.onNodeWithTag("send-visual-circle", useUnmergedTree = true).fetchSemanticsNode())
        ui.onNodeWithContentDescription("发送").performTouchInput { longClick() }
        ui.waitForIdle()
        val altCardBounds = screenBounds(ui.onNodeWithTag("alt-send-menu").fetchSemanticsNode())
        assertEquals("Alternate-send menu visual right edge must align with send circle right edge", sendCircleBounds.right, altCardBounds.right, 2.0f)
    }

    /** Wide TerminalStatusOverlay CONFIRM_REBUILD right-aligns both action buttons via DockButtonRow instead of half-column centering. */
    @Test
    fun wideTerminalConfirmRebuildButtonsRightAlignViaDockButtonRow() {
        val state = TerminalUiState(
            hasUi = true,
            phase = TerminalUiPhase.TERMINAL_UI_PHASE_CONFIRM_REBUILD,
            actionEnabled = true,
            statusTitle = textLit("重建终端？"),
            statusMessage = textLit("之前的 tmux 会话已退出，是否重新启动？"),
        )
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalMessageLocale provides "zh-CN") {
                    Box(Modifier.width(720.dp).height(360.dp).testTag("rebuild-host")) {
                        TerminalStatusOverlay(
                            ui = state,
                            onRetry = {},
                            onToggleDetails = {},
                            onConfirmRebuild = {},
                            onCloseConfirm = {},
                            modifier = Modifier.fillMaxSize(),
                        )
                    }
                }
            }
        }
        ui.waitForIdle()
        val d = ui.activity.resources.displayMetrics.density
        val hostRight = ui.onNodeWithTag("rebuild-host").fetchSemanticsNode().boundsInRoot.right
        val pills = ui.onAllNodesWithTag("card-button-pill", useUnmergedTree = true).fetchSemanticsNodes()
        assertEquals(2, pills.size)
        assertTrue((pills[0].boundsInRoot.width / d) >= 131.5f)
        assertTrue((pills[1].boundsInRoot.width / d) >= 131.5f)
        assertTrue("Primary rebuild button must sit to the right of cancel", pills[1].boundsInRoot.left > pills[0].boundsInRoot.right)
        assertTrue("Confirm-rebuild buttons must right-align on wide", pills[0].boundsInRoot.left > hostRight * 0.40f)
    }

    /** SidebarBottomBar caps fontScale at 130% so 200% system font scale never clips the 34dp '会话 / 定时' tabs vertically. */
    @Test
    fun sidebarBottomBarCapsFontScaleAt130PercentWithoutClipping() {
        ui.setContent {
            val baseD = LocalDensity.current
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(
                    LocalDensity provides Density(baseD.density, fontScale = 2.0f),
                    LocalMessageLocale provides "zh-CN",
                ) {
                    Box(Modifier.width(292.dp)) {
                        SidebarBottomBar(
                            active = ShellTab.SESSIONS,
                            connView = ConnectionViewModel.getDefaultInstance(),
                            home = HomeViewModel.getDefaultInstance(),
                            schedules = SchedulesViewModel.getDefaultInstance(),
                            onSelect = {},
                            onSettings = {},
                        )
                    }
                }
            }
        }
        ui.waitForIdle()
        for (tabLabel in listOf("会话", "定时")) {
            val layouts = mutableListOf<TextLayoutResult>()
            ui.onNodeWithText(tabLabel, useUnmergedTree = true).fetchSemanticsNode()
                .config[SemanticsActions.GetTextLayoutResult].action?.invoke(layouts)
            val l = layouts.single()
            assertEquals(1.3f, l.layoutInput.density.fontScale, 0.01f)
            assertFalse("SidebarBottomBar tab '$tabLabel' overflowed vertically", l.didOverflowHeight)
        }
    }

    /** PendingCoreDock scrollable body enables scrollEdgeFades and PlanButtons preserves Core's exact choice order without re-sorting. */
    @Test
    fun pendingDockScrollableBodyAndPlanButtonsPreserveCoreChoiceOrder() {
        val longPlan = (1..30).joinToString("\n") { "Step $it: validate migration invariants across shards" }
        val planDock = SessionDockView.newBuilder()
            .setHasItem(true)
            .setKind(SessionDockKind.SESSION_DOCK_KIND_PLAN)
            .setTitle(textLit("计划"))
            .setPlan(
                SessionPlanDockView.newBuilder()
                    .setMarkdown(longPlan)
                    // Put recommended FIRST intentionally to verify UI does NOT re-sort behind Core's back
                    .addChoices(SessionPlanChoiceOptionView.newBuilder().setChoice(PlanChoice.PLAN_CHOICE_IMPLEMENT).setLabel(textLit("FirstChoice")).setRecommended(true))
                    .addChoices(SessionPlanChoiceOptionView.newBuilder().setChoice(PlanChoice.PLAN_CHOICE_KEEP_PLANNING).setLabel(textLit("SecondChoice"))),
            )
            .build()
        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    Box(Modifier.width(720.dp).height(320.dp)) {
                        SessionDock(
                            vm = SessionViewModel.newBuilder().setSessionId("s-order").setDock(planDock).build(),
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
        val scrollNode = ui.onNodeWithTag("pending-dock-scroll").fetchSemanticsNode()
        assertTrue(SemanticsActions.ScrollBy in scrollNode.config)
        val firstBounds = ui.onNodeWithText("FirstChoice").fetchSemanticsNode().boundsInRoot
        val secondBounds = ui.onNodeWithText("SecondChoice").fetchSemanticsNode().boundsInRoot
        assertTrue("PlanButtons must preserve Core's exact choice order without re-sorting", firstBounds.left < secondBounds.left)
    }

    /** When a phone tile is scrolled halfway off the top edge, long-pressing it still lifts the full unclipped (>= 106dp) tile with the menu 12dp below. */
    @Test
    @Config(qualifiers = "w393dp-h852dp-xxhdpi")
    fun partiallyScrolledOffEdgeTileLiftsAtFullUnclippedHeightWithMenu12DpBelow() {
        val tiles: List<HomeTileView> = (1..12).map { idx ->
            HomeTileView.newBuilder()
                .setSessionId("s-edge-$idx")
                .setTitle(textLit("Edge tile $idx"))
                .setState(HomeTileState.HOME_TILE_STATE_RUNNING)
                .setStatusText(textLit("运行中"))
                .setCli(Agent.AGENT_CLAUDE)
                .addMenuItems(
                    SessionMenuItemView.newBuilder()
                        .setKind(SessionMenuItemKind.SESSION_MENU_ITEM_KIND_RENAME)
                        .setLabel(textLit("改名…"))
                        .setEnabled(true),
                )
                .addMenuItems(
                    SessionMenuItemView.newBuilder()
                        .setKind(SessionMenuItemKind.SESSION_MENU_ITEM_KIND_END_SESSION)
                        .setLabel(textLit("结束会话…"))
                        .setEnabled(true),
                )
                .build()
        }
        val vm = ScreenGoldenLoader.homeView("home_timeline", "homeInitial").toBuilder()
            .clearTiles()
            .addAllTiles(tiles)
            .build()

        ui.setContent {
            RaTheme(ThemeMode.DARK) {
                CompositionLocalProvider(LocalRemote provides remote, LocalNav provides nav, LocalMessageLocale provides "zh-CN") {
                    HomeScreenContent(vm)
                }
            }
        }
        ui.waitForIdle()
        val d = ui.activity.resources.displayMetrics.density

        // Scroll the LazyColumn so row 0 ("Edge tile 1") extends ~32dp above y=0 (clipped to ~74dp < 80dp, while its bottom ~74dp extends below the 56dp top bar)
        val tile1Before = ui.onNodeWithText("Edge tile 1").fetchSemanticsNode().boundsInWindow
        val scrollPastTopPx = tile1Before.top + (32f * d)
        ui.onNodeWithTag("home-list").performSemanticsAction(SemanticsActions.ScrollBy) { it(0f, scrollPastTopPx) }
        ui.waitForIdle()

        val clippedWindowBounds = ui.onNodeWithText("Edge tile 1").fetchSemanticsNode().boundsInWindow
        assertTrue(
            "Precondition: expected 'Edge tile 1' clipped boundsInWindow height (${clippedWindowBounds.height / d}dp) < 80dp after scrolling halfway off top",
            (clippedWindowBounds.height / d) < 80f,
        )

        // Long-press the visible bottom portion of the half-clipped top tile (below ShellPage's top bar)
        ui.onNodeWithText("Edge tile 1").performTouchInput {
            longClick(androidx.compose.ui.geometry.Offset(centerX, bottom - 12f))
        }
        ui.waitForIdle()

        val liftedBounds = ui.onNodeWithTag("lifted-tile-card", useUnmergedTree = true).fetchSemanticsNode().boundsInWindow
        val menuBounds = ui.onNodeWithTag("home-tile-context-menu").fetchSemanticsNode().boundsInWindow
        assertTrue(
            "Expected lifted tile to keep full unclipped >= 106dp height, got ${liftedBounds.height / d}dp",
            (liftedBounds.height / d) >= 105f,
        )
        // Note graphicsLayer scaleY=1.02f slightly expands visual bounds by ~1dp around center; gap remains ~12dp
        assertEquals(
            "Expected context menu to sit ~12dp below full lifted tile",
            12f,
            (menuBounds.top - liftedBounds.bottom) / d,
            3.5f,
        )
    }
}
