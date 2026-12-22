package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.HomeViewModel
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.selection.selectableGroup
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
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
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
 * own 新任务 button).
 */
private object Tier {
    @Composable fun s0(): Color = if (pal.dark) Color(0xFF111113) else Color(0xFFF2F2F5)
    @Composable fun s1(): Color = if (pal.dark) Color(0xFF19191C) else Color(0xFFFFFFFF)
    @Composable fun s2(): Color = if (pal.dark) Color(0xFF222226) else Color(0xFFF5F5F7)
    @Composable fun s3(): Color = if (pal.dark) Color(0xFF2B2B30) else Color(0xFFFFFFFF)
    @Composable fun rim(): Color = if (pal.dark) Color(0x1AFFFFFF) else Color(0x14000000)
}

private val SidebarWidth = 340.dp

/**
 * The home page, or in a wide window (a tablet, a phone on its side) the
 * sidebar with the home list and, on a sheet of paper beside it, the main
 * area: the chosen session, or a new task (design-system §6: in a wide window
 * 新任务 is the main area itself, not a sheet). Going back from either
 * empties the main area.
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
    Row(Modifier.fillMaxSize().background(Tier.s0())) {
        CompositionLocalProvider(LocalNav provides here, LocalSelectedSession provides main?.takeIf { it.startsWith("s") }?.drop(1)) {
            Box(Modifier.width(SidebarWidth).fillMaxHeight()) { WideHomeSidebar() }
        }
        Box(Modifier.weight(1f).fillMaxHeight().padding(top = 8.dp, end = 8.dp, bottom = 8.dp).clip(Radii.R24).background(Tier.s1())) {
            val m = main
            CompositionLocalProvider(LocalNav provides here.copy(back = { main = null })) {
                key(m) {
                    val arg = m?.drop(1).orEmpty()
                    when (m?.firstOrNull()) {
                        's' -> SessionScreen(arg)
                        'n' -> AppSafeArea { ProjectScreen(arg, focus = true) }
                        else -> Text(uiText(UiMessages.homeAndroidSelectSession()), style = T.s15, color = p.ink2, modifier = Modifier.align(Alignment.Center))
                    }
                }
            }
        }
    }
}

/**
 * The sidebar's own version of the home list (design-system §6 宽屏): no big headline and no
 * floating waiting card (the main pane carries whatever is open instead) — what waits is a plain
 * count label over one line per item, the same rows the phone uses.
 */
@Composable
private fun WideHomeSidebar() {
    val remote = LocalRemote.current
    val vm by remote.homeView.collectAsState()
    WideHomeSidebarContent(vm)
}

@Composable
internal fun WideHomeSidebarContent(vm: HomeViewModel) {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val copy = uiText()
    var pick by rememberSaveable { mutableStateOf(false) }
    var menu by rememberSaveable { mutableStateOf(false) }
    var filterText by remember(vm.scopeKey) { mutableStateOf(vm.filterQuery) }
    LaunchedEffect(vm.filterQuery) {
        if (vm.filterQuery.isEmpty() && filterText.isNotEmpty()) filterText = ""
    }

    // The phone drops its single `promotedToTop` item from this list because that one gets its
    // own big waiting card above it instead; the sidebar never draws that card, so every pending
    // item — including the one a phone would promote — is just another one-line row here.
    val attentionRows = vm.attentionList

    Column(Modifier.fillMaxSize()) {
        Row(
            Modifier.fillMaxWidth().padding(start = 12.dp, end = 12.dp, top = 10.dp, bottom = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            // The scope capsule, when there is one, sits at the left; 新任务 always sits flush
            // against the sidebar's own right margin (same rule as web), never drifting to the
            // middle just because there is nothing to its left.
            Box(Modifier.weight(1f)) {
                if (vm.scopeSelectable) ScopeCapsule(vm.scopeKey, uiText(vm.scopeTitle)) { menu = true }
            }
            SidebarNewTaskButton(uiText(UiMessages.homeNewTask()), Lucide.SquarePen, vm.canStart) {
                if (vm.scopeKey.isNotEmpty()) nav.projectNew(vm.scopeKey) else pick = true
            }
        }
        if (vm.canFilter) FilterField(
            filterText,
            { filterText = it; remote.coreHost.setHomeFilter(it) },
            Modifier.padding(start = 12.dp, end = 12.dp, top = 2.dp, bottom = 6.dp),
        )
        LazyColumn(Modifier.weight(1f).fillMaxWidth()) {
            if (attentionRows.isNotEmpty()) {
                item(key = "label:pending") {
                    Text(
                        copy(UiMessages.homePendingLabel(count = attentionRows.size)),
                        style = T.s13, color = pal.ink2,
                        modifier = Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 14.dp, bottom = 4.dp),
                    )
                }
                itemsIndexed(attentionRows, key = { _, r -> "att:${r.sessionId}" }) { idx, row ->
                    PendingRow(row, first = idx == 0, last = idx == attentionRows.lastIndex) { nav.session(row.sessionId) }
                }
            }
            if (vm.runningList.isNotEmpty()) {
                item(key = "label:running") { GroupTitle(copy(UiMessages.homeLive()), date = false) }
                itemsIndexed(vm.runningList, key = { _, r -> "run:${r.sessionId}" }) { idx, row ->
                    SessionRow(row, last = idx == vm.runningList.lastIndex) {
                        remote.coreHost.selectHomeSession(row.sessionId)
                        nav.session(row.sessionId)
                    }
                }
            }
            for (group in vm.endedGroupsList) {
                item(key = "label:${group.groupKey}") { GroupTitle(uiText(group.label), date = true) }
                itemsIndexed(group.itemsList, key = { _, r -> "end:${r.sessionId}" }) { idx, row ->
                    EndedRow(row, last = idx == group.itemsList.lastIndex) {
                        remote.coreHost.selectHomeSession(row.sessionId)
                        nav.session(row.sessionId)
                    }
                }
            }
            if (vm.hasEndedTail() && vm.endedTail.canLoadMore) {
                item(key = "tail") {
                    ListMore(uiText(vm.endedTail.text), onClick = { remote.coreHost.loadMoreHomeEnded() })
                }
            }
        }
        SidebarTabsRow(ShellTab.SESSIONS, onSelect = { if (it == ShellTab.SCHEDULES) nav.schedules() }, onSettings = nav.settings)
    }

    if (pick) PickProjectSheet(vm.sidebarProjects, onClose = { pick = false })
    if (menu) ScopeSheet(vm, onPick = { remote.coreHost.setHomeScope(it) }) { menu = false }
}

/** 新任务 in the sidebar: a small button that floats a step above the sidebar (s3), not the ink
 * button a phone's thumb reaches for, since it sits by the scope capsule, not alone at a corner. */
@Composable
private fun SidebarNewTaskButton(text: String, icon: androidx.compose.ui.graphics.vector.ImageVector, enabled: Boolean, onClick: () -> Unit) {
    val p = pal
    Row(
        Modifier.heightIn(min = 40.dp)
            .disabledAlpha(enabled)
            .floating(p, Radii.Pill, enabled).clip(Radii.Pill).background(Tier.s3())
            .border(0.5.dp, Tier.rim(), Radii.Pill)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .padding(horizontal = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Ic(icon, 16.dp, p.ink)
        Text(text, style = T.s13b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

/** The sidebar's own bottom bar: 会话/定时 in one s2 track with the chosen one raised to s3, and
 * the gear beside it — the ink 新任务 button does not repeat down here, it is already at the top. */
@Composable
private fun SidebarTabsRow(active: ShellTab, onSelect: (ShellTab) -> Unit, onSettings: () -> Unit) {
    val p = pal
    val copy = uiText()
    Row(
        Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, bottom = 12.dp, top = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(Modifier.weight(1f).clip(Radii.Pill).background(Tier.s2()).padding(3.dp).selectableGroup()) {
            for (tab in ShellTab.entries) {
                val on = tab == active
                Box(
                    Modifier.weight(1f).heightIn(min = 40.dp).clip(Radii.Pill)
                        .then(if (on) Modifier.background(Tier.s3()).border(0.5.dp, Tier.rim(), Radii.Pill) else Modifier)
                        .clickable(role = Role.Tab) { if (!on) onSelect(tab) },
                    contentAlignment = Alignment.Center,
                ) {
                    Text(copy(tab.label), style = T.s13b, color = if (on) p.ink else p.ink2, maxLines = 1)
                }
            }
        }
        GlassButton(Lucide.Settings, copy(UiMessages.commonSettings()), onSettings)
    }
}
