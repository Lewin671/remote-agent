package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessages

/** The session shown beside the home list in a wide window, which its row marks. */
val LocalSelectedSession = compositionLocalOf<String?> { null }

/** Whether the window is wide enough for the floating sidebar and main area (`design.md` §5): `840dp`. */
@Composable
fun wideWindow(): Boolean = LocalConfiguration.current.screenWidthDp.dp >= WIDE_WINDOW_MIN_WIDTH

/** `design.md` §3: wide sidebar is inset `8dp` on all sides, `292dp` wide, radius `16dp`. */
internal val SidebarWidth = 292.dp
internal val SidebarInset = 8.dp

/**
 * Wide layout (`>= 840dp`): `wallWide` is painted once across the entire window; the left sidebar
 * floats on `side` glass (`8dp` inset, `292dp` wide, radius `16dp`), and the main area sits
 * directly on the window backdrop without a panel border (`design.md` §3, §5).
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
    val p = pal
    val reduce = LocalReduceTransparency.current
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
    WallBox(
        WallKind.WIDE,
        Modifier
            .fillMaxSize()
            .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal)),
        forceOwnWall = true,
    ) {
        Row(Modifier.fillMaxSize()) {
            CompositionLocalProvider(
                LocalNav provides here,
                LocalSelectedSession provides main?.takeIf { it.startsWith("s") }?.drop(1),
                LocalSidebar provides true,
            ) {
                Box(
                    Modifier
                        .padding(
                            start = SidebarInset,
                            top = SidebarInset,
                            bottom = SidebarInset,
                        )
                        .width(SidebarWidth)
                        .fillMaxHeight()
                        .shadow(16.dp, Radii.R16, clip = false, ambientColor = p.dropShadow, spotColor = p.dropShadow)
                        .clip(Radii.R16)
                        .background(if (reduce) p.pop else p.side)
                        .rim(p.dark, Radii.R16),
                ) {
                    val remote = LocalRemote.current
                    val vm by remote.homeView.collectAsState()
                    HomeScreenContent(vm, sidebar = true)
                }
            }
            Box(Modifier.weight(1f).fillMaxHeight()) {
                val m = main
                CompositionLocalProvider(LocalNav provides here.copy(back = { main = null })) {
                    key(m) {
                        val arg = m?.drop(1).orEmpty()
                        when (m?.firstOrNull()) {
                            's' -> SessionScreen(arg)
                            'n' -> AppSafeArea { ProjectScreen(arg, focus = true) }
                            else -> Text(
                                uiText(UiMessages.homeAndroidSelectSession()),
                                style = T.s15,
                                color = p.ink2,
                                modifier = Modifier.align(Alignment.Center),
                            )
                        }
                    }
                }
            }
        }
    }
}
