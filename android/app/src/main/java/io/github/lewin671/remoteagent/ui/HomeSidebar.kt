package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.ConnState as CoreConnState
import io.github.lewin671.remoteagent.core.proto.DirPickerView
import io.github.lewin671.remoteagent.core.proto.HomeViewModel
import io.github.lewin671.remoteagent.core.proto.SchedulesViewModel
import io.github.lewin671.remoteagent.core.proto.TabDotKind

@Composable
internal fun SidebarScopeHeading(
    title: String,
    selectable: Boolean,
    modifier: Modifier = Modifier,
    onOpen: () -> Unit,
) {
    val p = pal
    val changeScopeLabel = uiText(UiMessages.homeAndroidChangeScope())
    Row(
        modifier
            .then(
                if (selectable) {
                    Modifier.scaleClickable(
                        shape = Radii.R10,
                        minTouchSize = 48.dp,
                        onClickLabel = changeScopeLabel,
                        onClick = onOpen,
                    )
                } else {
                    Modifier.heightIn(min = 48.dp)
                },
            )
            .testTag("scope-title"),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Text(
            title,
            style = ts(19.sp, FontWeight.Bold, 1.25f),
            color = p.ink,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false),
        )
        if (selectable) {
            Ic(Lucide.ChevronDown, 17.dp, p.ink)
        }
    }
}

@Composable
internal fun SidebarNewTaskButton(text: String, icon: ImageVector, enabled: Boolean, onClick: () -> Unit) {
    val p = pal
    val words = LocalDensity.current.fontScale < 1.5f
    Box(
        Modifier
            .disabledAlpha(enabled, .4f)
            .scaleClickable(enabled = enabled, shape = Radii.Pill, minTouchSize = 48.dp, onClick = onClick)
            .then(if (words) Modifier else Modifier.semantics { contentDescription = text }),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            Modifier
                .heightIn(min = 32.dp)
                .clip(Radii.Pill)
                .background(p.soft)
                .padding(start = 10.dp, end = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Ic(icon, 16.dp, p.ink)
            if (words) Text(text, style = T.s13b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }
}

/**
 * The wide sidebar's fixed bottom bar:
 * - While not connected: single-line `soft` status strip (`连不上服务器` + `详情`), worded as on the other clients.
 * - Bottom row: `会话` / `定时` `34dp` segmented control (`7dp` unselected dot) + `34dp` compact gear button.
 */
@Composable
internal fun SidebarBottomBar(
    active: ShellTab,
    home: HomeViewModel,
    schedules: SchedulesViewModel,
    line: Boolean = false,
    onSelect: (ShellTab) -> Unit,
    onSettings: () -> Unit,
    onDetails: () -> Unit = {},
) {
    val p = pal
    val copy = uiText()
    val baseDensity = LocalDensity.current
    val cappedDensity = remember(baseDensity) {
        Density(baseDensity.density, baseDensity.fontScale.coerceAtMost(1.3f))
    }

    CompositionLocalProvider(LocalDensity provides cappedDensity) {
        Column(
            Modifier
                .fillMaxWidth()
                .then(if (line) Modifier.topLine(p.hair) else Modifier)
                .padding(horizontal = 8.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            val connText = uiText(home.connection.sidebarBadgeText)
            if (connText.isNotEmpty()) {
                val icon = when (home.connection.state) {
                    CoreConnState.CONN_STATE_NO_NETWORK -> Lucide.WifiOff
                    CoreConnState.CONN_STATE_OFFLINE -> Lucide.CloudOff
                    else -> Lucide.LoaderCircle
                }
                Box(
                    Modifier
                        .fillMaxWidth()
                        .rowClickable(minHeight = 48.dp, onClick = onDetails),
                    contentAlignment = Alignment.Center,
                ) {
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .clip(Radii.R10)
                            .background(p.soft)
                            .padding(horizontal = 10.dp, vertical = 7.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(7.dp),
                    ) {
                        Mark(icon, p.ink2, 14.dp)
                        Text(
                            connText,
                            style = ts(12.5.sp, lineHeight = 1.35f),
                            color = p.ink2,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f),
                        )
                        Text(copy(UiMessages.commonDetails()), style = T.s12b, color = p.link, maxLines = 1)
                    }
                }
            }
            Row(
                Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Row(
                    Modifier
                        .weight(1f)
                        .height(34.dp)
                        .clip(Radii.Pill)
                        .background(p.soft)
                        .padding(3.dp)
                        .selectableGroup(),
                ) {
                    for (tab in ShellTab.entries) {
                        val on = tab == active
                        val count = if (tab == ShellTab.SESSIONS) home.waitingTotal else schedules.attentionCount1
                        val dotKind = if (tab == ShellTab.SESSIONS) home.sessionsTabDot else home.schedulesTabDot
                        val tabLabel = uiText(tab.copy)
                        val spoken = when {
                            count > 0 && tab == ShellTab.SESSIONS -> uiText(UiMessages.homeAndroidSessionsPending(count))
                            count > 0 -> uiText(UiMessages.homeAndroidSchedulesPending(count))
                            tab == ShellTab.SCHEDULES && dotKind == TabDotKind.TAB_DOT_KIND_LINK -> uiText(UiMessages.homeAndroidSchedulesNew())
                            else -> tabLabel
                        }
                        SidebarTab(tabLabel, on, dotKind, spoken) { if (!on) onSelect(tab) }
                    }
                }
                SidebarIconButton(Lucide.Settings, copy(UiMessages.commonSettings()), onSettings)
            }
        }
    }
}

@Composable
internal fun RowScope.SidebarTab(
    tabLabel: String,
    on: Boolean,
    dotKind: TabDotKind,
    spoken: String,
    onClick: () -> Unit,
) {
    val p = pal
    val dotColor: Color? = when {
        on -> null
        dotKind == TabDotKind.TAB_DOT_KIND_WAIT -> p.waitB
        dotKind == TabDotKind.TAB_DOT_KIND_LINK -> p.link
        else -> null
    }
    Row(
        Modifier
            .weight(1f)
            .fillMaxHeight()
            .clip(Radii.Pill)
            .then(if (on) Modifier.background(p.segOn) else Modifier)
            .selectable(selected = on, role = Role.Tab, onClick = onClick)
            .semantics(mergeDescendants = true) { contentDescription = spoken }
            .padding(horizontal = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp, Alignment.CenterHorizontally),
    ) {
        Text(
            tabLabel,
            style = T.s13b,
            color = if (on) p.ink else p.ink2,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false),
        )
        if (dotColor != null) Box(Modifier.size(7.dp).clip(CircleShape).background(dotColor))
    }
}

private const val HOME_SCOPE_PICKER_KEY = "home-scope"

/**
 * Scope picker sheet:
 * `sheet` top radius 34dp, `group` radius 22dp, 项目管理 as the last row,
 * project path rendered in regular `13sp` `ink2` (never monospace).
 */
@Composable
internal fun ScopeSheet(vm: HomeViewModel, onPick: (String) -> Unit, onClose: () -> Unit) {
    val p = pal
    val nav = LocalNav.current
    val remote = LocalRemote.current
    val dirPicker by remember(remote) { remote.coreHost.watchDirPicker(HOME_SCOPE_PICKER_KEY) }
        .collectAsState(initial = DirPickerView.getDefaultInstance())
    var browsing by remember { mutableStateOf(false) }
    Sheet(onClose, scroll = !browsing) {
        if (browsing) {
            CoreDirPickerBody(
                dirPicker,
                onBack = { remote.coreHost.closeDirPicker(HOME_SCOPE_PICKER_KEY); browsing = false },
                onChosen = { _, path ->
                    browsing = false
                    onClose()
                    remote.coreHost.addProject(path, HOME_SCOPE_PICKER_KEY)
                },
            )
            return@Sheet
        }
        SheetHead(uiText(UiMessages.homeChooseScope()), uiText(UiMessages.commonCancel()), onClose)
        @Composable
        fun check(on: Boolean) {
            val currentScope = uiText(UiMessages.homeAndroidCurrentScope())
            Box(Modifier.size(44.dp).semantics { if (on) contentDescription = currentScope }, contentAlignment = Alignment.Center) {
                if (on) Ic(Lucide.Check, 18.dp, p.link)
            }
        }
        val allRow = vm.scopeMenuList.firstOrNull { it.allProjects }
        CoreProjectList(
            vm.sidebarProjects,
            onSearch = { remote.coreHost.setProjectSearch(it) },
            onNew = { remote.coreHost.openDirPicker(HOME_SCOPE_PICKER_KEY, forNewTask = true); browsing = true },
            first = allRow?.let { all ->
                @Composable {
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .heightIn(min = 54.dp)
                            .rowClickable(minHeight = 54.dp) {
                                onPick("")
                                onClose()
                            }
                            .padding(vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        ProjectAvatar("", 34, all = true)
                        Column(Modifier.weight(1f)) {
                            Text(uiText(all.name), style = T.s16b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Text(uiText(all.subtitle), style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                        check(all.checked)
                    }
                }
            },
        ) { pr ->
            CoreProjectRow(
                pr,
                retryEnabled = false,
                onClick = { onPick(pr.key); onClose() },
            ) { check(vm.scopeKey == pr.key) }
        }
        SheetList {
            ListItem(uiText(UiMessages.projectsManage()), last = true, onClick = { onClose(); nav.manageProjects() }, trailing = { Arrow(p.ink3, T.s15) })
        }
    }
}
