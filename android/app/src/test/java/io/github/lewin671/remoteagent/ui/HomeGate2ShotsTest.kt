package io.github.lewin671.remoteagent.ui

import android.app.Application
import android.graphics.Bitmap
import android.graphics.Canvas
import android.view.inspector.WindowInspector
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.click
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.unit.Density
import io.github.lewin671.remoteagent.core.Account
import io.github.lewin671.remoteagent.core.Api
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.proto.AgentOptionView
import io.github.lewin671.remoteagent.core.proto.AttentionRowView
import io.github.lewin671.remoteagent.core.proto.BannerAction
import io.github.lewin671.remoteagent.core.proto.BannerView
import io.github.lewin671.remoteagent.core.proto.ConnectionViewModel
import io.github.lewin671.remoteagent.core.proto.EndedGroupView
import io.github.lewin671.remoteagent.core.proto.EndedRowView
import io.github.lewin671.remoteagent.core.proto.HeadlineKind
import io.github.lewin671.remoteagent.core.proto.HomeEmptyKind
import io.github.lewin671.remoteagent.core.proto.HomeEmptyView
import io.github.lewin671.remoteagent.core.proto.HomeHeadlineView
import io.github.lewin671.remoteagent.core.proto.HomeTileState
import io.github.lewin671.remoteagent.core.proto.HomeTileView
import io.github.lewin671.remoteagent.core.proto.HomeViewModel
import io.github.lewin671.remoteagent.core.proto.NewSessionConfig
import io.github.lewin671.remoteagent.core.proto.NewSessionViewModel
import io.github.lewin671.remoteagent.core.proto.SessionActionsView
import io.github.lewin671.remoteagent.core.proto.SessionCapabilitiesView
import io.github.lewin671.remoteagent.core.proto.SessionDisplayStatus
import io.github.lewin671.remoteagent.core.proto.SessionHeaderView
import io.github.lewin671.remoteagent.core.proto.SessionMenuItemKind
import io.github.lewin671.remoteagent.core.proto.SessionMenuItemView
import io.github.lewin671.remoteagent.core.proto.SessionRowView
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import io.github.lewin671.remoteagent.core.proto.TabDotKind
import io.github.lewin671.remoteagent.core.proto.Text as CoreText
import io.github.lewin671.remoteagent.data.ThemeMode
import io.github.lewin671.remoteagent.proto.Agent
import java.io.File
import java.io.FileOutputStream
import kotlinx.coroutines.Dispatchers
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/**
 * Step 3 / GATE ② Robolectric native-graphics renderer and layout/interaction verification for
 * Phone Home and Tablet Wide (`>= 840dp`) Home.
 *
 * When `-Dra.shots.dir=<dir>` is passed (or when `/tmp` / target output directory is requested),
 * exports crisp PNGs for visual inspection.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w393dp-h852dp-xxhdpi", application = Application::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class HomeGate2ShotsTest {
    @get:Rule val ui = createComposeRule()
    @get:Rule val resources = SessionMessageContextRule()

    private val remote = Remote(
        Account("https://example.com", "d1"),
        Api.defaultHttp(),
        dispatcher = Dispatchers.Unconfined,
    )
    private var openedSession: String? = null
    private var openedTerminal: String? = null
    private val nav = Nav(
        back = {},
        session = { openedSession = it },
        project = {},
        projectNew = {},
        home = {},
        settings = {},
        device = {},
        pair = {},
        approval = { _, _ -> },
        plan = {},
        newProject = {},
        pickProject = {},
        sessionTerminal = { openedTerminal = it },
    )

    @After
    fun tearDown() {
        remote.close()
    }

    private fun lit(s: String): CoreText = CoreText.newBuilder().setLiteral(s).build()

    private fun tile(
        id: String,
        cli: Agent,
        state: HomeTileState,
        title: String,
        status: String,
    ): HomeTileView {
        val a11y = if (state == HomeTileState.HOME_TILE_STATE_WAITING) {
            "$title，$status，需要处理"
        } else {
            "$title，$status"
        }
        return HomeTileView.newBuilder()
            .setSessionId(id)
            .setMachineId("m-1")
            .setCli(cli)
            .setState(state)
            .setTitle(lit(title))
            .setStatusText(lit(status))
            .setA11YLabel(lit(a11y))
            .build()
    }

    private fun endedGroup(label: String, vararg items: Pair<String, String>): EndedGroupView =
        EndedGroupView.newBuilder()
            .setGroupKey(label)
            .setLabel(lit(label))
            .apply {
                items.forEachIndexed { i, (t, time) ->
                    addItems(
                        EndedRowView.newBuilder()
                            .setSessionId("end-$label-$i")
                            .setMachineId("m-1")
                            .setTitle(lit(t))
                            .setRight(lit(time)),
                    )
                }
            }
            .build()

    private fun dayHomeVm(schedulesDot: TabDotKind = TabDotKind.TAB_DOT_KIND_NONE): HomeViewModel =
        HomeViewModel.newBuilder()
            .setScopeSelectable(true)
            .setScopeTitle(lit("全部项目"))
            .setSubtitle(lit("1 件等你，2 个在跑"))
            .setWaitingTotal(1)
            .setLiveTotal(3)
            .setCanStart(true)
            .setSessionsTabDot(TabDotKind.TAB_DOT_KIND_WAIT)
            .setSchedulesTabDot(schedulesDot)
            .addTiles(tile("s1", Agent.AGENT_CLAUDE, HomeTileState.HOME_TILE_STATE_WAITING, "重构 API 层", "请求执行"))
            .addTiles(tile("s2", Agent.AGENT_CLAUDE, HomeTileState.HOME_TILE_STATE_RUNNING, "修复登录超时", "go test ./auth/…"))
            .addTiles(tile("s3", Agent.AGENT_CODEX, HomeTileState.HOME_TILE_STATE_RUNNING, "整理发布说明", "更新 README.md"))
            .addTiles(tile("s4", Agent.AGENT_ANTIGRAVITY, HomeTileState.HOME_TILE_STATE_IDLE, "对账脚本", "空闲"))
            .addEndedGroups(
                endedGroup(
                    "今天",
                    "给登录接口加限流并补测试" to "13:40",
                    "升级依赖" to "11:02",
                    "清理日志" to "09:15",
                ),
            )
            .addEndedGroups(
                endedGroup(
                    "昨天",
                    "调研推送方案" to "22:30",
                    "改 CI 缓存" to "18:05",
                ),
            )
            .build()

    private fun busyHomeVm(): HomeViewModel =
        HomeViewModel.newBuilder()
            .setScopeSelectable(true)
            .setScopeTitle(lit("全部项目"))
            .setSubtitle(lit("5 件等你，3 个在跑"))
            .setCanFilter(true)
            .setWaitingTotal(5)
            .setLiveTotal(7)
            .setCanStart(true)
            .setSessionsTabDot(TabDotKind.TAB_DOT_KIND_WAIT)
            .setSchedulesTabDot(TabDotKind.TAB_DOT_KIND_LINK)
            .addTiles(tile("b1", Agent.AGENT_CLAUDE, HomeTileState.HOME_TILE_STATE_WAITING, "重构 API 层", "请求执行"))
            .addTiles(tile("b2", Agent.AGENT_CODEX, HomeTileState.HOME_TILE_STATE_WAITING, "给网关接口加幂等键并补并发测试", "在问你"))
            .addTiles(tile("b3", Agent.AGENT_CLAUDE, HomeTileState.HOME_TILE_STATE_WAITING, "修复 Android 键盘遮挡输入框", "请求执行"))
            .addTiles(tile("b4", Agent.AGENT_ANTIGRAVITY, HomeTileState.HOME_TILE_STATE_WAITING, "升级依赖", "计划待批准"))
            .addTiles(tile("b5", Agent.AGENT_CLAUDE, HomeTileState.HOME_TILE_STATE_WAITING, "清理日志", "在问你"))
            .addTiles(tile("b6", Agent.AGENT_CLAUDE, HomeTileState.HOME_TILE_STATE_RUNNING, "修复登录超时", "go test ./auth/…"))
            .addTiles(tile("b7", Agent.AGENT_CODEX, HomeTileState.HOME_TILE_STATE_RUNNING, "整理发布说明", "更新 README.md"))
            .addTiles(tile("b8", Agent.AGENT_ANTIGRAVITY, HomeTileState.HOME_TILE_STATE_RUNNING, "把日志改成结构化输出", "排查 logger 字段"))
            .addTiles(tile("b9", Agent.AGENT_ANTIGRAVITY, HomeTileState.HOME_TILE_STATE_IDLE, "对账脚本", "空闲"))
            .addTiles(tile("b10", Agent.AGENT_CODEX, HomeTileState.HOME_TILE_STATE_IDLE, "调研推送方案", "空闲"))
            .build()

    private fun bannerHomeVm(): HomeViewModel =
        dayHomeVm().toBuilder()
            .addBanners(
                BannerView.newBuilder()
                    .setKind("recovery")
                    .setWarnTone(true)
                    .setText(lit("有一台新设备请求恢复管理权，核对无误后再批准"))
                    .setActionLabel(lit("处理"))
                    .setAction(BannerAction.BANNER_ACTION_OPEN_SECURITY),
            )
            .build()

    private fun emptyHomeVm(): HomeViewModel =
        HomeViewModel.newBuilder()
            .setScopeSelectable(false)
            .setScopeTitle(lit("全部项目"))
            .setSubtitle(lit("2 台电脑在线"))
            .setCanStart(true)
            .setNewTaskPrimary(true)
            .setEmpty(
                HomeEmptyView.newBuilder()
                    .setKind(HomeEmptyKind.HOME_EMPTY_KIND_READY_TO_START)
                    .setMessage(lit("开一个新任务，电脑上的 CLI 就会开始干活。"))
                    .setCanStartFirst(true),
            )
            .build()

    private fun disconnectedHomeVm(): HomeViewModel =
        HomeViewModel.newBuilder()
            .setScopeSelectable(true)
            .setScopeTitle(lit("全部项目"))
            .setHeadline(HomeHeadlineView.newBuilder().setKind(HeadlineKind.HEADLINE_KIND_ERROR).setTitle(lit("连不上服务器")))
            .setSubtitle(lit("连不上服务器 · 正在重试"))
            .setSubtitleDetailsAction(true)
            .setCanStart(false)
            .addTiles(tile("d1", Agent.AGENT_CLAUDE, HomeTileState.HOME_TILE_STATE_WAITING, "重构 API 层", "请求执行"))
            .addTiles(tile("d2", Agent.AGENT_CLAUDE, HomeTileState.HOME_TILE_STATE_DISCONNECTED, "修复登录超时", "未连接"))
            .addTiles(tile("d3", Agent.AGENT_CODEX, HomeTileState.HOME_TILE_STATE_DISCONNECTED, "整理发布说明", "未连接"))
            .addTiles(tile("d4", Agent.AGENT_ANTIGRAVITY, HomeTileState.HOME_TILE_STATE_DISCONNECTED, "对账脚本", "未连接"))
            .addEndedGroups(
                endedGroup(
                    "今天",
                    "给登录接口加限流并补测试" to "13:40",
                    "升级依赖" to "11:02",
                    "清理日志" to "09:15",
                ),
            )
            .build()

    private fun wideHomeVm(): HomeViewModel =
        HomeViewModel.newBuilder()
            .setScopeSelectable(true)
            .setScopeTitle(lit("全部项目"))
            .setWaitingSectionTitle(lit("3 件等你"))
            .setWaitingTotal(3)
            .setLiveTotal(4)
            .setCanStart(true)
            .setCanFilter(true)
            .setSessionsTabDot(TabDotKind.TAB_DOT_KIND_WAIT)
            .setSchedulesTabDot(TabDotKind.TAB_DOT_KIND_LINK)
            .addAttention(
                AttentionRowView.newBuilder()
                    .setSessionId("w1")
                    .setMachineId("m-1")
                    .setCli(Agent.AGENT_CLAUDE)
                    .setTitle(lit("重构 API 层"))
                    .setSecondLine(lit("请求执行 rm -rf gen/remoteagent …")),
            )
            .addAttention(
                AttentionRowView.newBuilder()
                    .setSessionId("w2")
                    .setMachineId("m-1")
                    .setCli(Agent.AGENT_CODEX)
                    .setTitle(lit("给登录接口加限流并补测试"))
                    .setSecondLine(lit("在问你 · foo")),
            )
            .addAttention(
                AttentionRowView.newBuilder()
                    .setSessionId("w3")
                    .setMachineId("m-1")
                    .setCli(Agent.AGENT_ANTIGRAVITY)
                    .setTitle(lit("升级依赖"))
                    .setSecondLine(lit("计划待批准 · bar")),
            )
            .addRunning(
                SessionRowView.newBuilder()
                    .setSessionId("r1")
                    .setMachineId("m-1")
                    .setAgent(Agent.AGENT_CLAUDE)
                    .setStatus(SessionDisplayStatus.SESSION_DISPLAY_STATUS_RUNNING)
                    .setTitle(lit("修复登录超时"))
                    .setSecondLine(lit("go test ./internal/auth/…"))
                    .setTime(lit("刚刚")),
            )
            .addRunning(
                SessionRowView.newBuilder()
                    .setSessionId("r2")
                    .setMachineId("m-1")
                    .setAgent(Agent.AGENT_CODEX)
                    .setStatus(SessionDisplayStatus.SESSION_DISPLAY_STATUS_RUNNING)
                    .setTitle(lit("整理发布说明"))
                    .setSecondLine(lit("更新 README.md"))
                    .setTime(lit("2 分钟")),
            )
            .addRunning(
                SessionRowView.newBuilder()
                    .setSessionId("r3")
                    .setMachineId("m-1")
                    .setAgent(Agent.AGENT_ANTIGRAVITY)
                    .setStatus(SessionDisplayStatus.SESSION_DISPLAY_STATUS_IDLE)
                    .setTitle(lit("对账脚本"))
                    .setSecondLine(lit("空闲 · billing"))
                    .setTime(lit("11:25")),
            )
            .addEndedGroups(
                endedGroup(
                    "今天",
                    "清理日志" to "09:15",
                    "改 CI 缓存" to "08:52",
                    "写周报" to "08:10",
                ),
            )
            .build()

    private fun onlineMenuSessionVm(sid: String): SessionViewModel =
        SessionViewModel.newBuilder()
            .setSessionId(sid)
            .setHeader(
                SessionHeaderView.newBuilder()
                    .setFound(true)
                    .setTitle(lit("重构 API 层"))
                    .setCapabilities(SessionCapabilitiesView.newBuilder().setTerminalAvailable(true)),
            )
            .setActions(
                SessionActionsView.newBuilder()
                    .addMenuItems(
                        SessionMenuItemView.newBuilder()
                            .setKind(SessionMenuItemKind.SESSION_MENU_ITEM_KIND_RENAME)
                            .setLabel(lit("重命名"))
                            .setEnabled(true),
                    )
                    .addMenuItems(
                        SessionMenuItemView.newBuilder()
                            .setKind(SessionMenuItemKind.SESSION_MENU_ITEM_KIND_FORK)
                            .setLabel(lit("分叉会话"))
                            .setEnabled(true),
                    )
                    .addMenuItems(
                        SessionMenuItemView.newBuilder()
                            .setKind(SessionMenuItemKind.SESSION_MENU_ITEM_KIND_END_SESSION)
                            .setLabel(lit("结束会话…"))
                            .setDanger(true)
                            .setEnabled(true),
                    ),
            )
            .build()

    private fun offlineMenuSessionVm(sid: String): SessionViewModel =
        SessionViewModel.newBuilder()
            .setSessionId(sid)
            .setHeader(SessionHeaderView.newBuilder().setFound(true).setTitle(lit("修复登录超时")))
            .setActions(
                SessionActionsView.newBuilder()
                    .addMenuItems(
                        SessionMenuItemView.newBuilder()
                            .setKind(SessionMenuItemKind.SESSION_MENU_ITEM_KIND_END_SESSION)
                            .setLabel(lit("结束会话…"))
                            .setDanger(true)
                            .setEnabled(false),
                    ),
            )
            .build()

    private fun wideNewSessionVm(): NewSessionViewModel =
        NewSessionViewModel.newBuilder()
            .setProjectKey("proj-foo")
            .setProjectName(lit("foo"))
            .setMachineName("DevBox")
            .setMachineSelectable(true)
            .setCanStart(true)
            .setAgentName("Codex")
            .setModelLabel(lit("GPT-6-Astra"))
            .setEffortLabel("medium")
            .setConfig(NewSessionConfig.newBuilder().setMachineId("m-1").setAgent(Agent.AGENT_CODEX))
            .addAvailableAgents(AgentOptionView.newBuilder().setAgent(Agent.AGENT_CODEX).setDisplayName("Codex").setSelected(true))
            .build()

    private fun shotsOutDir(): File? {
        val raw = System.getProperty("ra.shots.dir")?.takeIf { it.isNotBlank() }
            ?: System.getenv("RA_SHOTS_DIR")?.takeIf { it.isNotBlank() }
            ?: return null
        return File(raw)
    }

    private fun saveWindowPng(fileName: String) {
        val outDir = shotsOutDir() ?: return
        outDir.mkdirs()
        ui.waitForIdle()
        ui.runOnIdle {
            val views = WindowInspector.getGlobalWindowViews()
            val root = views.first()
            val bmp = Bitmap.createBitmap(root.width, root.height, Bitmap.Config.ARGB_8888)
            val canvas = Canvas(bmp)
            for (v in views) {
                val loc = IntArray(2)
                v.getLocationOnScreen(loc)
                canvas.save()
                canvas.translate(loc[0].toFloat(), loc[1].toFloat())
                v.draw(canvas)
                canvas.restore()
            }
            FileOutputStream(File(outDir, fileName)).use { out ->
                bmp.compress(Bitmap.CompressFormat.PNG, 100, out)
            }
            bmp.recycle()
        }
    }

    @Test
    fun phoneHomeTilesAlignmentA11yTapLongPressAndFontScale200() {
        var mode by mutableStateOf(ThemeMode.DARK)
        var palette by mutableStateOf(PaletteId.BLUE)
        var scale by mutableStateOf(1f)
        var currentVm by mutableStateOf(dayHomeVm(schedulesDot = TabDotKind.TAB_DOT_KIND_LINK))

        var menuSessionProvider by mutableStateOf<(String) -> SessionViewModel?>({ sid -> onlineMenuSessionVm(sid) })

        ui.setContent {
            val baseDensity = LocalDensity.current
            CompositionLocalProvider(
                LocalRemote provides remote,
                LocalNav provides nav,
                LocalDensity provides Density(baseDensity.density, scale),
                LocalMessageLocale provides "zh-CN",
            ) {
                RaTheme(mode, palette) {
                    HomeScreenContent(currentVm, sessionViewOverride = menuSessionProvider)
                }
            }
        }
        ui.waitForIdle()

        // Left-edge discipline: 16dp tile left edge, 24dp scope title & ended rows left edge.
        val density = ui.density.density
        val scopeLeftDp = ui.onNodeWithTag("scope-title").fetchSemanticsNode().boundsInRoot.left / density
        val waitingTileNode = ui.onNode(hasContentDescription("重构 API 层，请求执行，需要处理"))
        val runningTileNode = ui.onNode(hasContentDescription("修复登录超时，go test ./auth/…"))
        val leftTileBounds = waitingTileNode.fetchSemanticsNode().boundsInRoot
        val rightTileBounds = runningTileNode.fetchSemanticsNode().boundsInRoot
        val endedGroupBounds = ui.onNodeWithText("今天").fetchSemanticsNode().boundsInRoot

        assertEquals("scope title left edge must be 24dp", 24f, scopeLeftDp, 1.5f)
        assertEquals("first column tile left edge must be 16dp", 16f, leftTileBounds.left / density, 1.5f)
        assertEquals("ended group header left edge must be 24dp", 24f, endedGroupBounds.left / density, 1.5f)
        assertEquals("paired tiles in 2-column row share equal height (>= 106dp)", leftTileBounds.height, rightTileBounds.height, 1.5f)
        assertTrue("tile height >= 106dp", leftTileBounds.height / density >= 105.5f)

        // Export GATE ② phone Home screenshots when RA_SHOTS_DIR is provided.
        saveWindowPng("home-phone-dark.png")

        ui.runOnIdle { mode = ThemeMode.LIGHT }
        saveWindowPng("home-phone-light.png")

        ui.runOnIdle { mode = ThemeMode.DARK; currentVm = busyHomeVm() }
        saveWindowPng("home-phone-busy-dark.png")

        ui.runOnIdle { currentVm = bannerHomeVm() }
        saveWindowPng("home-phone-banner-dark.png")

        ui.runOnIdle { currentVm = emptyHomeVm() }
        saveWindowPng("home-phone-empty-dark.png")
        ui.runOnIdle { mode = ThemeMode.LIGHT }
        saveWindowPng("home-phone-empty-light.png")

        ui.runOnIdle { mode = ThemeMode.DARK; currentVm = disconnectedHomeVm() }
        saveWindowPng("home-phone-disconnected-dark.png")

        // Tap on tile opens session directly (no inline approval card).
        ui.runOnIdle { mode = ThemeMode.DARK; currentVm = dayHomeVm() }
        ui.waitForIdle()
        ui.onNode(hasContentDescription("重构 API 层，请求执行，需要处理")).performClick()
        assertEquals("s1", openedSession)

        // Long-press on tile opens `pop` context menu strictly driven by core menuItems.
        ui.onNode(hasContentDescription("重构 API 层，请求执行，需要处理")).performTouchInput { longClick() }
        ui.waitForIdle()
        ui.onNodeWithText("结束会话…").assertIsDisplayed()
        saveWindowPng("home-phone-tile-menu-dark.png")
        ui.onNodeWithText("去终端").performClick()
        ui.waitForIdle()
        assertEquals("s1", openedTerminal)

        // When core omits items or marks them disabled (e.g. offline), shell never invents enabled actions.
        ui.runOnIdle { menuSessionProvider = { sid -> offlineMenuSessionVm(sid) } }
        ui.onNode(hasContentDescription("重构 API 层，请求执行，需要处理")).performTouchInput { longClick() }
        ui.waitForIdle()
        ui.onNodeWithText("分叉会话").assertDoesNotExist()
        ui.onNodeWithText("重命名").assertDoesNotExist()
        ui.onNodeWithText("结束会话…").assertIsNotEnabled()
        // Dismiss overlay by tapping top-left corner of scrim before 200% font scale check.
        ui.onNodeWithTag("tile-menu-scrim").performTouchInput { click(androidx.compose.ui.geometry.Offset(10f, 10f)) }
        ui.waitForIdle()
        ui.runOnIdle { menuSessionProvider = { sid -> onlineMenuSessionVm(sid) } }

        // 200% font scale switches to 1 column, never overlaps the subtitle, and caps bottom bar text scale.
        ui.runOnIdle { scale = 2.0f }
        ui.waitForIdle()
        val subtitleBottom = ui.onNodeWithTag("headline").fetchSemanticsNode().boundsInRoot.bottom
        val fullWidthTile = ui.onNode(hasContentDescription("重构 API 层，请求执行，需要处理")).fetchSemanticsNode().boundsInRoot
        assertEquals(16f, fullWidthTile.left / density, 1.5f)
        assertTrue("at 200% font scale tile spans full single column (>300dp)", (fullWidthTile.width / density) > 300f)
        assertTrue("at 200% font scale first tile never overlaps subtitle ($subtitleBottom vs ${fullWidthTile.top})", fullWidthTile.top > subtitleBottom)
        saveWindowPng("home-phone-200pct-dark.png")
    }

    @Test
    @Config(qualifiers = "w1280dp-h800dp-xxhdpi")
    fun wideHomeSidebarAndLandingRenderOnSingleWallWide() {
        remote.coreHost.showViewsForTest(connection = ConnectionViewModel.getDefaultInstance())
        var mode by mutableStateOf(ThemeMode.DARK)
        val homeVm = wideHomeVm()
        val newVm = wideNewSessionVm()

        ui.setContent {
            CompositionLocalProvider(
                LocalRemote provides remote,
                LocalNav provides nav,
                LocalMessageLocale provides "zh-CN",
            ) {
                RaTheme(mode, PaletteId.BLUE) {
                    HomeWideLayout(
                        homeVm = homeVm,
                        main = null,
                        onMainChange = {},
                        wideComposerOverride = newVm,
                    )
                }
            }
        }
        ui.waitForIdle()
        ui.onNodeWithText("3 件等你").assertIsDisplayed()
        ui.onNodeWithText("进行中").assertIsDisplayed()
        ui.onNodeWithTag("wide-new-composer").assertIsDisplayed()

        // Sidebar left-edge alignment (answers.md #11): scope heading, group titles, and ended row text share one left edge.
        val density = ui.density.density
        val scopeLeft = ui.onNodeWithTag("scope-title").fetchSemanticsNode().boundsInRoot.left / density
        val groupLeft = ui.onNodeWithText("3 件等你").fetchSemanticsNode().boundsInRoot.left / density
        val endedLeft = ui.onNodeWithText("清理日志", useUnmergedTree = true).fetchSemanticsNode().boundsInRoot.left / density
        assertEquals("sidebar group header must align with scope heading", scopeLeft, groupLeft, 1.5f)
        assertEquals("sidebar ended row title must align with group header", groupLeft, endedLeft, 1.5f)

        saveWindowPng("home-wide-dark.png")

        ui.runOnIdle { mode = ThemeMode.LIGHT }
        saveWindowPng("home-wide-light.png")
    }
}
