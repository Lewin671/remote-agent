package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.captionBar
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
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
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.agentName
import io.github.lewin671.remoteagent.core.draftScopeStorageKey
import io.github.lewin671.remoteagent.core.newSessionDraftScope
import io.github.lewin671.remoteagent.core.proto.AttachmentDraftView
import io.github.lewin671.remoteagent.core.proto.HomeViewModel
import io.github.lewin671.remoteagent.core.proto.NewSessionViewModel
import io.github.lewin671.remoteagent.core.proto.NoticeActionKind

/** The session shown beside the home list in a wide window, which its sidebar row highlights with `sel`. */
val LocalSelectedSession = compositionLocalOf<String?> { null }

/** Whether the window is wide enough for the floating sidebar and main area (`840dp`). */
@Composable
fun wideWindow(): Boolean = LocalConfiguration.current.screenWidthDp.dp >= WIDE_WINDOW_MIN_WIDTH

/** Wide sidebar is inset `8dp` on all sides, `292dp` wide, radius `16dp`. */
internal val SidebarWidth = 292.dp
internal val SidebarInset = 8.dp

/**
 * Wide layout (`>= 840dp`):
 * - `wallWide` is painted **once** across the entire window.
 * - Left sidebar floats on `side` glass (`8dp` inset, `292dp` wide, radius `16dp`).
 * - Main area sits directly on `wallWide` without a panel border; when no session is open, it
 *   shows the centered `680dp` `"在 <Mac> 的 <project> 用 <CLI>"` prompt and `dock` composer card.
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
    val remote = LocalRemote.current
    val homeVm by remote.homeView.collectAsState()
    val nav = LocalNav.current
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
        settings = { main = "g" },
    )
    HomeWideLayout(
        homeVm = homeVm,
        main = main,
        onMainChange = { main = it },
        hereNav = here,
    )
}

@Composable
internal fun HomeWideLayout(
    homeVm: HomeViewModel,
    main: String?,
    onMainChange: (String?) -> Unit,
    hereNav: Nav = LocalNav.current,
) {
    val p = pal
    val reduce = LocalReduceTransparency.current
    WallBox(
        WallKind.WIDE,
        Modifier
            .fillMaxSize()
            .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal)),
        forceOwnWall = true,
    ) {
        Row(Modifier.fillMaxSize()) {
            CompositionLocalProvider(
                LocalNav provides hereNav,
                LocalSelectedSession provides main?.takeIf { it.startsWith("s") }?.drop(1),
                LocalSidebar provides true,
            ) {
                Box(
                    Modifier
                        .windowInsetsPadding(
                            WindowInsets.statusBars
                                .union(WindowInsets.navigationBars)
                                .union(WindowInsets.captionBar)
                                .union(WindowInsets.displayCutout)
                                .only(WindowInsetsSides.Vertical),
                        )
                        .padding(
                            start = SidebarInset,
                            top = SidebarInset,
                            bottom = SidebarInset,
                        )
                        .width(SidebarWidth)
                        .fillMaxHeight()
                        .testTag("wide-home-sidebar")
                        .floating(p, Radii.R16)
                        .clip(Radii.R16)
                        .background(if (reduce) p.pop else p.side)
                        .rim(p.dark, Radii.R16),
                ) {
                    HomeScreenContent(homeVm, sidebar = true)
                }
            }
            Box(Modifier.weight(1f).fillMaxHeight()) {
                CompositionLocalProvider(LocalNav provides hereNav.copy(back = { onMainChange(null) })) {
                    key(main) {
                        val arg = main?.drop(1).orEmpty()
                        when (main?.firstOrNull()) {
                            's' -> SessionScreen(arg, embedded = true)
                            'g' -> SettingsScreen(embedded = true)
                            'n' -> WideNewSessionLanding(
                                homeVm = homeVm,
                                requestedProjectKey = arg,
                                onPickProject = { nextKey -> onMainChange("n$nextKey") },
                            )
                            else -> WideNewSessionLanding(
                                homeVm = homeVm,
                                requestedProjectKey = "",
                                onPickProject = { nextKey -> onMainChange("n$nextKey") },
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
internal fun WideNewSessionLanding(
    homeVm: HomeViewModel,
    requestedProjectKey: String,
    onPickProject: (String) -> Unit,
) {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val p = pal
    val copy = uiText()

    val firstListedProjectKey = homeVm.sidebarProjects.pinnedList.firstOrNull()?.key
        ?: homeVm.sidebarProjects.othersList.firstOrNull()?.key
        ?: ""
    val effectiveKey = requestedProjectKey.ifEmpty { homeVm.scopeKey.ifEmpty { firstListedProjectKey } }

    if (effectiveKey.isEmpty() && !homeVm.canStart) {
        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            if (homeVm.hasEmpty() && (homeVm.empty.message.isCoreTextNotEmpty() || homeVm.empty.canAddDevice || homeVm.empty.canRetry)) {
                EmptyHomeView(
                    empty = homeVm.empty,
                    onPair = nav.pair,
                    onRetry = { remote.coreHost.retryHomeLoad() },
                    modifier = Modifier.widthIn(max = 460.dp),
                )
            } else {
                Text(copy(UiMessages.homeAndroidSelectSession()), style = T.s15, color = p.ink2)
            }
        }
        return
    }

    val initialView = remember(remote, effectiveKey) { remote.coreHost.snapshotNewSessionView(effectiveKey) }
    LaunchedEffect(effectiveKey) {
        if (effectiveKey.isNotEmpty()) remote.coreHost.openNewSession(effectiveKey)
    }
    DisposableEffect(remote, effectiveKey) {
        onDispose {
            if (effectiveKey.isNotEmpty()) remote.coreHost.closeNewSession(effectiveKey)
        }
    }
    val rawView by remote.newSessionView.collectAsState()
    val liveView = if (effectiveKey.isEmpty() || rawView.projectKey == effectiveKey) rawView else initialView
    var pickProjectOpen by remember { mutableStateOf(false) }
    val fallbackProject = uiText(homeVm.scopeTitle).ifEmpty { copy(UiMessages.homeAllProjects()) }

    NewSessionBox(
        view = liveView,
        focus = false,
        onProject = { pickProjectOpen = true },
        wideLanding = true,
        fallbackProjectTitle = fallbackProject,
    )

    if (pickProjectOpen) {
        PickProjectSheet(
            homeVm.sidebarProjects,
            onClose = { pickProjectOpen = false },
            replace = true,
            onPickedOverride = { chosenKey ->
                pickProjectOpen = false
                onPickProject(chosenKey)
            },
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun WidePromptHeading(
    machineName: String,
    machineSelectable: Boolean,
    projectName: String,
    cliName: String,
    onPickMachine: () -> Unit,
    onPickProject: () -> Unit,
    onPickCli: () -> Unit,
    cliModifier: Modifier = Modifier,
    cliSelectable: Boolean = true,
) {
    val p = pal
    val headingStyle = ts(28.sp, FontWeight.SemiBold, 40f / 28f)
    val template = if (machineName.isNotEmpty()) {
        uiText(UiMessages.newSessionLocationMachineCli(machine = "\u0001", project = "\u0002", cli = "\u0003"))
    } else {
        uiText(UiMessages.newSessionLocationCli(project = "\u0002", cli = "\u0003"))
    }

    val tokens = remember(template) {
        buildList {
            val sb = StringBuilder()
            for (ch in template) {
                if (ch == '\u0001' || ch == '\u0002' || ch == '\u0003') {
                    if (sb.isNotEmpty()) {
                        add(sb.toString())
                        sb.clear()
                    }
                    add(ch.toString())
                } else {
                    sb.append(ch)
                }
            }
            if (sb.isNotEmpty()) add(sb.toString())
        }
    }

    FlowRow(
        Modifier.fillMaxWidth().padding(start = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        for (tok in tokens) {
            when (tok) {
                "\u0001" -> WidePromptChip(
                    value = machineName,
                    enabled = machineSelectable,
                    style = headingStyle,
                    onClick = onPickMachine,
                    modifier = Modifier.alignByBaseline(),
                )
                "\u0002" -> WidePromptChip(
                    value = projectName,
                    enabled = true,
                    style = headingStyle,
                    onClick = onPickProject,
                    modifier = Modifier.alignByBaseline(),
                )
                "\u0003" -> WidePromptChip(
                    value = cliName,
                    enabled = cliSelectable,
                    style = headingStyle,
                    onClick = onPickCli,
                    modifier = cliModifier.alignByBaseline(),
                )
                else -> {
                    val trimmed = tok.trim()
                    if (trimmed.isNotEmpty()) {
                        Text(
                            trimmed,
                            style = headingStyle,
                            color = p.ink2,
                            modifier = Modifier.alignByBaseline(),
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun WidePromptChip(
    value: String,
    enabled: Boolean,
    style: androidx.compose.ui.text.TextStyle,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val p = pal
    Row(
        modifier
            .then(
                if (enabled) {
                    Modifier.scaleClickable(shape = Radii.R10, minTouchSize = 48.dp, onClick = onClick)
                } else {
                    Modifier
                },
            ),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        Text(
            value,
            style = style,
            color = p.ink,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false),
        )
        if (enabled) {
            Ic(Lucide.ChevronDown, 17.dp, p.ink.copy(alpha = 0.72f))
        }
    }
}
