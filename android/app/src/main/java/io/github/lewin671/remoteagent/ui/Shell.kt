package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.BoxWithConstraints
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
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessage
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.TabDotKind

/** The two tabs at the bottom. */
enum class ShellTab(val route: String, val copy: UiMessage) {
    SESSIONS("home", UiMessages.homeSessionsTab()),
    SCHEDULES("schedules", UiMessages.homeSchedulesTab()),
}

/** Space reserved at the bottom of a first-level page for the 60dp capsule bar, 26dp margin, and 56dp fade + 4dp clearance. */
val BottomBarSpace = 146.dp

/** Space below the status bar for the top header / glass row. */
val TopBarSpace = 58.dp

/** Measured content padding provided by [ShellPage] so 200% font scale never overlaps top or bottom chrome. */
internal val LocalShellMeasuredPadding = compositionLocalOf<PaddingValues?> { null }

@Composable
fun shellPadding(top: Boolean = true, topSpace: androidx.compose.ui.unit.Dp = TopBarSpace): PaddingValues {
    val measured = LocalShellMeasuredPadding.current
    val status = WindowInsets.statusBars.asPaddingValues().calculateTopPadding()
    val nav = WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
    val fallbackTop = status + if (top) topSpace else 0.dp
    val fallbackBottom = nav + BottomBarSpace
    if (measured == null) return PaddingValues(top = fallbackTop, bottom = fallbackBottom)
    return PaddingValues(
        top = if (top) maxOf(measured.calculateTopPadding(), fallbackTop) else status,
        bottom = maxOf(measured.calculateBottomPadding(), fallbackBottom),
    )
}

/**
 * First-level shell (`wallHome` on phones, `wallWide` on wide windows — drawn once via [WallBox]).
 * Measures the actual rendered heights of [top] and [bottom] so both content padding and the top/bottom
 * alpha fade masks adapt dynamically at large font scales up to 200%.
 */
@Composable
fun ShellPage(
    modifier: Modifier = Modifier,
    top: (@Composable RowScope.() -> Unit)? = null,
    docked: Boolean = false,
    wall: WallKind = WallKind.HOME,
    topClear: androidx.compose.ui.unit.Dp? = null,
    topFade: androidx.compose.ui.unit.Dp = 24.dp,
    topTouchOverhang: androidx.compose.ui.unit.Dp = 0.dp,
    topAlignment: Alignment.Vertical = Alignment.CenterVertically,
    bottom: @Composable () -> Unit,
    content: @Composable BoxScope.() -> Unit,
) {
    val effectiveWall = if (wideWindow()) WallKind.WIDE else wall
    val density = LocalDensity.current
    var measuredTopPx by remember { mutableIntStateOf(0) }
    var measuredBottomPx by remember { mutableIntStateOf(0) }
    val clampedTopFade = topFade.coerceAtLeast(24.dp)

    WallBox(
        effectiveWall,
        modifier,
        contentInsets = WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal),
    ) {
        if (docked) {
            val topDp = with(density) { measuredTopPx.toDp() }
            Column(Modifier.fillMaxSize()) {
                Box(Modifier.weight(1f).fillMaxWidth()) {
                    val tc = if (top != null && topDp > 0.dp) {
                        (topDp - 4.dp).coerceAtLeast(0.dp)
                    } else {
                        topClear ?: if (top != null) 44.dp else 0.dp
                    }
                    Box(Modifier.fillMaxSize().edgeAlphaMask(topClear = tc, topFade = if (tc > 0.dp) 24.dp else 0.dp), content = content)
                    if (top != null) ShellTop(topAlignment, docked = true, onMeasuredHeight = { measuredTopPx = it }, content = top)
                }
                Box(Modifier.fillMaxWidth()) { bottom() }
            }
        } else {
            val rawTopDp = with(density) { measuredTopPx.toDp() }
            val topDp = if (rawTopDp > topTouchOverhang) rawTopDp - topTouchOverhang else rawTopDp
            val bottomDp = with(density) { measuredBottomPx.toDp() }
            val statusInset = WindowInsets.statusBars.asPaddingValues().calculateTopPadding()
            val navInset = WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
            val dynamicTopClear = when {
                top != null && topDp > statusInset -> (topDp - statusInset - 4.dp).coerceAtLeast(0.dp)
                else -> topClear ?: if (top != null) 48.dp else 4.dp
            }
            // Full transparency (`opacity = 0`) is reached 4dp above the top edge of the bottom bar capsule
            // (`60dp` capsule + `26dp` bottom margin = `86dp` above navInset -> `90dp` clear zone).
            val dynamicBottomClear = if (bottomDp > navInset) {
                (bottomDp - navInset + 4.dp).coerceAtLeast(90.dp)
            } else {
                90.dp
            }
            val dynamicPadding = PaddingValues(
                top = if (top != null && topDp > 0.dp) topDp + 18.dp else statusInset + (topClear ?: TopBarSpace) + 18.dp,
                bottom = if (bottomDp > 0.dp) bottomDp + 60.dp else navInset + BottomBarSpace,
            )
            CompositionLocalProvider(LocalShellMeasuredPadding provides dynamicPadding) {
                Box(
                    Modifier
                        .fillMaxSize()
                        .shellScrollMask(
                            topExtra = dynamicTopClear,
                            bottomExtra = dynamicBottomClear,
                            topFade = clampedTopFade,
                            bottomFade = 56.dp,
                        ),
                    content = content,
                )
            }
            if (top != null) ShellTop(topAlignment, docked = false, onMeasuredHeight = { measuredTopPx = it }, content = top)
            Box(
                Modifier
                    .align(Alignment.BottomCenter)
                    .fillMaxWidth()
                    .onSizeChanged { measuredBottomPx = it.height }
                    .windowInsetsPadding(WindowInsets.navigationBars),
            ) {
                bottom()
            }
        }
    }
}

@Composable
private fun BoxScope.ShellTop(
    verticalAlignment: Alignment.Vertical,
    docked: Boolean,
    onMeasuredHeight: (Int) -> Unit = {},
    content: @Composable RowScope.() -> Unit,
) = Row(
    Modifier
        .align(Alignment.TopCenter)
        .fillMaxWidth()
        .onSizeChanged { onMeasuredHeight(it.height) }
        .then(if (docked) Modifier else Modifier.windowInsetsPadding(WindowInsets.statusBars))
        .padding(
            start = if (docked) 8.dp else 16.dp,
            end = if (docked) 8.dp else 16.dp,
            top = if (docked) 8.dp else 6.dp,
        ),
    verticalAlignment = verticalAlignment,
    horizontalArrangement = Arrangement.spacedBy(10.dp),
    content = content,
)

/**
 * Bottom floating bar:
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
    val baseDensity = LocalDensity.current
    val cappedDensity = remember(baseDensity) {
        Density(baseDensity.density, baseDensity.fontScale.coerceAtMost(1.3f))
    }
    val tabsInteraction = remember { MutableInteractionSource() }
    CompositionLocalProvider(LocalDensity provides cappedDensity) {
        BoxWithConstraints(Modifier.fillMaxWidth()) {
            // Below 375 the tabs give way, so that the button beside them always has 167: 「New schedule」 needs that much.
            val tabWidth = ((maxWidth - 219.dp) / 2).coerceIn(50.dp, 78.dp)
            Row(
                Modifier
                    .fillMaxWidth()
                    .padding(start = 16.dp, end = 16.dp, bottom = 26.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Row(
                    Modifier
                        .heightIn(min = 60.dp)
                        .pressScale(tabsInteraction, Radii.Pill, p.sel)
                        .glass(p, Radii.Pill, solid = reduce)
                        .padding(4.dp)
                        .selectableGroup(),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    for (tab in ShellTab.entries) {
                        val on = tab == active
                        val count = if (tab == ShellTab.SESSIONS) waiting else scheduled
                        val label = uiText(tab.copy)
                        val dotKind = if (tab == ShellTab.SESSIONS) sessionsDot else schedulesDot
                        val spoken = when {
                            count > 0 && tab == ShellTab.SESSIONS -> uiText(UiMessages.homeAndroidSessionsPending(count))
                            count > 0 -> uiText(UiMessages.homeAndroidSchedulesPending(count))
                            tab == ShellTab.SCHEDULES && (newResults || dotKind == TabDotKind.TAB_DOT_KIND_LINK) -> uiText(UiMessages.homeAndroidSchedulesNew())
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
                                .widthIn(min = tabWidth)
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
                                .semantics(mergeDescendants = true) { contentDescription = spoken }
                                .padding(horizontal = 2.dp, vertical = 4.dp),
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
                Spacer(Modifier.weight(1f))
                InkFab(action, actionIcon, onAction, Modifier.padding(start = 12.dp), enabled = actionEnabled, primary = primaryAction)
            }
        }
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
    home: io.github.lewin671.remoteagent.core.proto.HomeViewModel,
    schedules: io.github.lewin671.remoteagent.core.proto.SchedulesViewModel,
    onAction: () -> Unit,
) {
    val nav = LocalNav.current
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
        schedulesDot = home.schedulesTabDot,
    )
}
