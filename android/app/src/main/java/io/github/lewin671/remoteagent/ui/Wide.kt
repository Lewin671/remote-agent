package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.core.UiMessages
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.unit.dp

/** The session shown beside the home list in a wide window, which its row marks. */
val LocalSelectedSession = compositionLocalOf<String?> { null }

/** Whether the window is wide enough for the sidebar and a main area (design-system §6 宽屏): 840. */
@Composable
fun wideWindow(): Boolean = LocalConfiguration.current.screenWidthDp.dp >= WIDE_WINDOW_MIN_WIDTH

/**
 * The four-level surface a wide window reads against (design-system §6 宽屏表面), in place of the
 * phone's `paper`/`gbg`: s0 is the window and the sidebar, s1 the main pane, s2 a card or a grouped
 * page's own white card, s3 what floats over all of it (a popup, the sidebar's selected row, its
 * own 新任务 button). Pure functions of [dark], not `@Composable`, so any surface (the sidebar's own
 * `LocalPalette` override, a row drawn inside it) can read them without depending on the ambient
 * palette already being the one it is about to install.
 */
internal object Tier {
    fun s0(dark: Boolean): Color = if (dark) Color(0xFF111113) else Color(0xFFF2F2F5)
    fun s1(dark: Boolean): Color = if (dark) Color(0xFF19191C) else Color(0xFFFFFFFF)
    fun s2(dark: Boolean): Color = if (dark) Color(0xFF222226) else Color(0xFFF5F5F7)
    fun s3(dark: Boolean): Color = if (dark) Color(0xFF2B2B30) else Color(0xFFFFFFFF)
    fun rim(dark: Boolean): Color = if (dark) Color(0x1AFFFFFF) else Color(0x14000000)
}

/** Design-system §6 「宽屏」: the web's left column is 288px; the Android sidebar matches it. */
private val SidebarWidth = 288.dp

/**
 * The home page, or in a wide window (a tablet, a phone on its side) the
 * sidebar with the home list and, on a sheet of paper beside it, the main
 * area: the chosen session, or a new task (design-system §6: in a wide window
 * 新任务 is the main area itself, not a sheet). Going back from either
 * empties the main area. The sidebar is [HomeScreenContent] itself with
 * `sidebar = true` (same rows, same empty/connection/banner states as the
 * phone, no second drawing of any of them), not a separate page.
 */
@Composable
fun HomeOrWide(onProjectRoute: (((String) -> Unit)?) -> Unit = {}) {
    if (!wideWindow()) {
        DisposableEffect(onProjectRoute) {
            onProjectRoute(null)
            onDispose {}
        }
        return HomeScreen()
    }
    val nav = LocalNav.current
    val base = LocalBasePalette.current
    // "s" + a session ID, or "n" + a project key.
    var main by rememberSaveable { mutableStateOf<String?>(null) }
    DisposableEffect(onProjectRoute) {
        onProjectRoute { main = "n$it" }
        onDispose { onProjectRoute(null) }
    }
    val here = nav.copy(
        session = { main = "s$it" },
        startedSession = { main = "s$it" },
        sessionTerminal = { OpenTerminal.requested[it] = true; main = "s$it" },
        project = { main = "n$it" },
        projectNew = { main = "n$it" },
    )
    // The window keeps clear of a side bar or a cutout once, here: neither pane counts it again.
    Row(Modifier.fillMaxSize().background(Tier.s0(base.dark)).windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal))) {
        CompositionLocalProvider(LocalNav provides here, LocalSelectedSession provides main?.takeIf { it.startsWith("s") }?.drop(1)) {
            Box(Modifier.width(SidebarWidth).fillMaxHeight()) {
                val sidebarPalette = remember(base) { base.copy(paper = Tier.s0(base.dark), gbg = Tier.s1(base.dark)) }
                CompositionLocalProvider(LocalPalette provides sidebarPalette, LocalSidebar provides true) {
                    val remote = LocalRemote.current
                    val vm by remote.homeView.collectAsState()
                    HomeScreenContent(vm, sidebar = true)
                }
            }
        }
        Box(
            Modifier.weight(1f).fillMaxHeight().padding(top = 8.dp, end = 8.dp, bottom = 8.dp)
                .clip(Radii.R12).background(Tier.s1(base.dark)).border(0.5.dp, Tier.rim(base.dark), Radii.R12),
        ) {
            val mainPalette = remember(base) { base.copy(paper = Tier.s1(base.dark), gbg = Tier.s2(base.dark)) }
            CompositionLocalProvider(LocalPalette provides mainPalette) {
                val m = main
                CompositionLocalProvider(LocalNav provides here.copy(back = { main = null })) {
                    key(m) {
                        val arg = m?.drop(1).orEmpty()
                        when (m?.firstOrNull()) {
                            's' -> SessionScreen(arg)
                            'n' -> AppSafeArea { ProjectScreen(arg, focus = true) }
                            else -> Text(uiText(UiMessages.homeAndroidSelectSession()), style = T.s15, color = pal.ink2, modifier = Modifier.align(Alignment.Center))
                        }
                    }
                }
            }
        }
    }
}
