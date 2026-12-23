package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.asPaddingValues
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
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessage
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.TabDotKind

/** The two tabs at the bottom (`home.html` `.bar`). */
enum class ShellTab(val route: String, val copy: UiMessage) {
    SESSIONS("home", UiMessages.homeSessionsTab()),
    SCHEDULES("schedules", UiMessages.homeSchedulesTab()),
}

/** Space reserved at the bottom of a first-level page for the 60dp capsule bar and its 26dp margin. */
val BottomBarSpace = 112.dp

/** Space below the status bar for the top header / glass row. */
val TopBarSpace = 58.dp

@Composable
fun shellPadding(top: Boolean = true): PaddingValues {
    val status = WindowInsets.statusBars.asPaddingValues().calculateTopPadding()
    val nav = WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
    return PaddingValues(top = status + if (top) TopBarSpace else 0.dp, bottom = nav + BottomBarSpace)
}

/**
 * First-level shell (`wallHome` on phones, `wallWide` on wide windows — drawn once via [WallBox]).
 * Scrolling content fades to transparent behind the floating top row and bottom glass bar.
 */
@Composable
fun ShellPage(
    modifier: Modifier = Modifier,
    top: (@Composable RowScope.() -> Unit)? = null,
    docked: Boolean = false,
    wall: WallKind = WallKind.HOME,
    topClear: androidx.compose.ui.unit.Dp? = null,
    bottom: @Composable () -> Unit,
    content: @Composable BoxScope.() -> Unit,
) {
    val effectiveWall = if (wideWindow()) WallKind.WIDE else wall
    WallBox(
        effectiveWall,
        modifier.windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal)),
    ) {
        if (docked) {
            Column(Modifier.fillMaxSize()) {
                Box(Modifier.weight(1f).fillMaxWidth()) {
                    val tc = topClear ?: if (top != null) 44.dp else 0.dp
                    Box(Modifier.fillMaxSize().edgeAlphaMask(topClear = tc, topFade = if (tc > 0.dp) 20.dp else 0.dp), content = content)
                    if (top != null) ShellTop(top)
                }
                Box(Modifier.fillMaxWidth()) { bottom() }
            }
        } else {
            val tc = topClear ?: if (top != null) 48.dp else 4.dp
            Box(
                Modifier
                    .fillMaxSize()
                    .shellScrollMask(topExtra = tc, bottomExtra = 58.dp, topFade = 24.dp, bottomFade = 54.dp),
                content = content,
            )
            if (top != null) ShellTop(top)
            Box(
                Modifier
                    .align(Alignment.BottomCenter)
                    .fillMaxWidth()
                    .windowInsetsPadding(WindowInsets.navigationBars),
            ) {
                bottom()
            }
        }
    }
}

@Composable
private fun BoxScope.ShellTop(content: @Composable RowScope.() -> Unit) = Row(
    Modifier
        .align(Alignment.TopCenter)
        .fillMaxWidth()
        .windowInsetsPadding(WindowInsets.statusBars)
        .padding(start = 16.dp, end = 16.dp, top = 4.dp),
    verticalAlignment = Alignment.CenterVertically,
    horizontalArrangement = Arrangement.spacedBy(10.dp),
    content = content,
)

/**
 * Bottom floating bar (`design.md` §3, §4):
 * - Left: 60dp glass capsule with two 78dp tabs (`会话`, `定时`), radius 30dp (inner selected pill
 *   radius 26dp on `sel`), no numeric badges! Only the **unselected** tab shows a 7dp dot at the
 *   icon's top-right when something awaits (`waitB` for waiting/stopped, `link` for new results).
 * - Right: 60dp "新任务" capsule — glass by default, or primary (`pri` / `priInk`) when [primaryAction]
 *   is true (e.g. zero open sessions).
 */
@Composable
fun BottomBar(
    active: ShellTab,
    waiting: Int,
    scheduled: Int,
    newResults: Boolean,
    onSelect: (ShellTab) -> Unit,
    action: String,
    actionIcon: ImageVector,
    onAction: () -> Unit,
    actionEnabled: Boolean,
    primaryAction: Boolean = false,
    sessionsDot: TabDotKind = TabDotKind.TAB_DOT_KIND_NONE,
    schedulesDot: TabDotKind = TabDotKind.TAB_DOT_KIND_NONE,
) {
    val p = pal
    val reduce = LocalReduceTransparency.current
    val tabsInteraction = remember { MutableInteractionSource() }
    Row(
        Modifier
            .fillMaxWidth()
            .padding(start = 16.dp, end = 16.dp, bottom = 26.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            Modifier
                .height(60.dp)
                .pressScale(tabsInteraction, Radii.Pill, p.sel)
                .glass(p, Radii.Pill, reduceTransparency = reduce)
                .padding(4.dp)
                .selectableGroup(),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            for (tab in ShellTab.entries) {
                val on = tab == active
                val count = if (tab == ShellTab.SESSIONS) waiting else scheduled
                val label = uiText(tab.copy)
                val dotKind = if (tab == ShellTab.SESSIONS) {
                    if (sessionsDot != TabDotKind.TAB_DOT_KIND_NONE) sessionsDot
                    else if (waiting > 0) TabDotKind.TAB_DOT_KIND_WAIT else TabDotKind.TAB_DOT_KIND_NONE
                } else {
                    if (schedulesDot != TabDotKind.TAB_DOT_KIND_NONE) schedulesDot
                    else if (scheduled > 0) TabDotKind.TAB_DOT_KIND_WAIT
                    else if (newResults) TabDotKind.TAB_DOT_KIND_LINK else TabDotKind.TAB_DOT_KIND_NONE
                }
                val spoken = when {
                    count > 0 && tab == ShellTab.SESSIONS -> uiText(UiMessages.homeAndroidSessionsPending(count))
                    count > 0 -> uiText(UiMessages.homeAndroidSchedulesPending(count))
                    (tab == ShellTab.SCHEDULES && (newResults || dotKind == TabDotKind.TAB_DOT_KIND_LINK)) -> uiText(UiMessages.homeAndroidSchedulesNew())
                    else -> label
                }
                val dotColor: Color? = when {
                    on -> null
                    dotKind == TabDotKind.TAB_DOT_KIND_WAIT -> p.waitB
                    dotKind == TabDotKind.TAB_DOT_KIND_LINK -> p.link
                    else -> null
                }
                val tabInteraction = remember(tab) { MutableInteractionSource() }
                val tabShape = RoundedCornerShape(26.dp)
                Box(
                    Modifier
                        .widthIn(min = 78.dp)
                        .heightIn(min = 52.dp)
                        .pressScale(tabInteraction, tabShape, p.sel)
                        .clip(tabShape)
                        .background(if (on) p.sel else Color.Transparent)
                        .selectable(
                            selected = on,
                            interactionSource = tabInteraction,
                            indication = null,
                            role = Role.Tab,
                        ) { if (!on) onSelect(tab) }
                        .semantics(mergeDescendants = true) { contentDescription = spoken },
                    contentAlignment = Alignment.Center,
                ) {
                    Column(
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(2.dp),
                    ) {
                        Box {
                            Ic(
                                if (tab == ShellTab.SESSIONS) Lucide.MessageCircle else Lucide.Clock,
                                22.dp,
                                if (on) p.ink else p.ink2,
                            )
                            if (dotColor != null) {
                                Box(
                                    Modifier
                                        .align(Alignment.TopEnd)
                                        .offset(x = 3.dp, y = (-1).dp)
                                        .size(7.dp)
                                        .clip(CircleShape)
                                        .background(dotColor),
                                )
                            }
                        }
                        Text(label, style = T.s10, color = if (on) p.ink else p.ink2, maxLines = 1)
                    }
                }
            }
        }
        Spacer(Modifier.weight(1f).widthIn(min = 12.dp))
        InkFab(action, actionIcon, onAction, enabled = actionEnabled, primary = primaryAction)
    }
}

/** The top of a page that is not first-level: the glass back button over the content. */
@Composable
fun BackRow(onBack: () -> Unit, modifier: Modifier = Modifier, trailing: (@Composable RowScope.() -> Unit)? = null) {
    Row(
        modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        GlassButton(Lucide.ChevronLeft, uiText(UiMessages.commonBack()), onBack)
        Spacer(Modifier.weight(1f))
        trailing?.invoke(this)
    }
}

@Composable
fun ShellBottom(
    active: ShellTab,
    action: String,
    icon: ImageVector,
    enabled: Boolean,
    primaryAction: Boolean = false,
    onAction: () -> Unit,
) {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val home by remote.homeView.collectAsState()
    val schedules by remote.schedulesView.collectAsState()
    val effectiveSchedulesDot = if (schedules.schedulesTabDot != TabDotKind.TAB_DOT_KIND_NONE) {
        schedules.schedulesTabDot
    } else {
        home.schedulesTabDot
    }
    BottomBar(
        active = active,
        waiting = home.waitingTotal,
        scheduled = schedules.attentionCount1,
        newResults = schedules.hasNewResults,
        onSelect = { if (it == ShellTab.SESSIONS) nav.home() else nav.schedules() },
        action = action,
        actionIcon = icon,
        onAction = onAction,
        actionEnabled = enabled,
        primaryAction = primaryAction,
        sessionsDot = home.sessionsTabDot,
        schedulesDot = effectiveSchedulesDot,
    )
}
