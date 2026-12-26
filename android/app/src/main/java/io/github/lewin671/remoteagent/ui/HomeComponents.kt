package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.systemBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.BannerAction
import io.github.lewin671.remoteagent.core.proto.BannerView
import io.github.lewin671.remoteagent.core.proto.ConnState as CoreConnState
import io.github.lewin671.remoteagent.core.proto.ConnectionStatusView
import io.github.lewin671.remoteagent.core.proto.HomeEmptyView
import io.github.lewin671.remoteagent.core.proto.HomeTileState
import io.github.lewin671.remoteagent.core.proto.HomeTileView
import io.github.lewin671.remoteagent.core.proto.SessionMenuItemKind
import io.github.lewin671.remoteagent.core.proto.SessionMenuItemView
import kotlin.math.roundToInt

/** This client does not reach the server, and is no longer only about to. */
internal val ConnectionStatusView.cutOff: Boolean
    get() = state == CoreConnState.CONN_STATE_OFFLINE || state == CoreConnState.CONN_STATE_NO_NETWORK

/**
 * Shared first-level phone header block for Home and Schedules:
 * - Scope / tab title (`33sp / 700`, line-height `42sp`, `48dp` row height) at the `24dp` prose left edge,
 *   paired with the top-right gear button (`16dp` visual right edge) so switching tabs never shifts either element.
 * - Single-sentence status subtitle (`16sp`, line-height `22sp`) right under it, with optional trailing action.
 */
@Composable
internal fun RowScope.FirstLevelTopBar(
    title: String,
    selectable: Boolean = false,
    subtitle: String = "",
    keepSubtitleSlot: Boolean = false,
    isConnecting: Boolean = false,
    isOffline: Boolean = false,
    detailsAction: Boolean = false,
    trailingActionLabel: String? = null,
    onOpenScope: () -> Unit = {},
    onDetails: () -> Unit = {},
    onTrailingAction: (() -> Unit)? = null,
    onSettings: () -> Unit,
) {
    val p = pal
    val changeScopeLabel = uiText(UiMessages.homeAndroidChangeScope())
    val hasTrailingAction = !trailingActionLabel.isNullOrEmpty() && onTrailingAction != null
    val showSubtitle = keepSubtitleSlot || subtitle.isNotEmpty() || isConnecting || isOffline || detailsAction || hasTrailingAction
    Layout(
        modifier = Modifier.weight(1f),
        content = {
            Row(
                Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Row(
                    Modifier
                        .weight(1f)
                        .padding(start = 8.dp, top = 2.dp)
                        .heightIn(min = 48.dp)
                        .then(
                            if (selectable) {
                                Modifier.scaleClickable(
                                    shape = Radii.R12,
                                    minTouchSize = 48.dp,
                                    onClickLabel = changeScopeLabel,
                                    onClick = onOpenScope,
                                )
                            } else {
                                Modifier
                            },
                        )
                        .semantics { heading() }
                        .testTag("scope-title"),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                ) {
                    Text(
                        title,
                        style = T.title,
                        color = p.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    if (selectable) {
                        Ic(Lucide.ChevronDown, 22.dp, p.ink)
                    }
                }
                GlassButton(
                    icon = Lucide.Settings,
                    label = uiText(UiMessages.commonSettings()),
                    onClick = onSettings,
                    modifier = Modifier.padding(top = 2.dp).offset(x = 2.dp),
                )
            }
            if (showSubtitle) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .padding(start = 8.dp, end = 8.dp)
                        .heightIn(min = 48.dp)
                        .testTag("headline"),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Row(
                        Modifier.weight(1f),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        if (isConnecting) {
                            Spinner(p.ink2, size = 14.dp)
                        } else if (isOffline) {
                            Ic(Lucide.CloudOff, 15.dp, p.ink2)
                        }
                        if (subtitle.isNotEmpty() || keepSubtitleSlot) {
                            Text(
                                subtitle,
                                minLines = 1,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                style = T.s16,
                                color = p.ink.copy(alpha = 0.90f),
                                modifier = Modifier
                                    .weight(1f, fill = false)
                                    .then(if (subtitle.isEmpty()) Modifier.clearAndSetSemantics {} else Modifier),
                            )
                        }
                        if (detailsAction) {
                            Box(
                                Modifier
                                    .heightIn(min = 48.dp)
                                    .widthIn(min = 48.dp)
                                    .clip(Radii.R8)
                                    .clickable(role = Role.Button, onClick = onDetails)
                                    .padding(horizontal = 4.dp),
                                contentAlignment = Alignment.Center,
                            ) {
                                Text(
                                    uiText(UiMessages.commonDetails()),
                                    style = T.s16,
                                    color = p.link,
                                    maxLines = 1,
                                )
                            }
                        }
                    }
                    if (hasTrailingAction) {
                        Box(
                            Modifier
                                .heightIn(min = 48.dp)
                                .clip(Radii.R8)
                                .clickable(role = Role.Button, onClick = onTrailingAction!!)
                                .padding(horizontal = 4.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                trailingActionLabel!!,
                                style = ts(15.sp, FontWeight.Medium, 1.3f),
                                color = p.link,
                                maxLines = 1,
                            )
                        }
                    }
                }
            }
        },
    ) { measurables, constraints ->
        val loose = constraints.copy(minHeight = 0)
        val head = measurables[0].measure(loose)
        if (measurables.size < 2) {
            layout(head.width, head.height) { head.placeRelative(0, 0) }
        } else {
            val sub = measurables[1].measure(loose)
            val visualSubPx = (24.dp.toPx() * fontScale).roundToInt()
            val subCenterY = head.height + 1.dp.roundToPx() + visualSubPx / 2
            val subTop = subCenterY - sub.height / 2
            val totalH = maxOf(head.height + 1.dp.roundToPx() + visualSubPx, subTop + sub.height)
            layout(maxOf(head.width, sub.width), totalH) {
                head.placeRelative(0, 0)
                sub.placeRelative(0, subTop)
            }
        }
    }
}

/**
 * Session tile on Phone Home:
 * - Radius `26dp`, min-height `106dp`, padding `13/14/14`, `0.96f` press scale.
 * - `RUNNING`: opaque `tileOn`, a step brighter than the rest, `goA -> goB` 30dp CLI circle, `liftShadow`.
 * - `WAITING`: translucent `tile` + 0.5dp rim, `waitA -> waitB` 30dp CLI circle, `ink` status & title.
 * - `IDLE` / `DISCONNECTED`: translucent `tile` + 0.5dp rim, `soft` 30dp CLI circle, `ink2` status & `ink` title.
 */
@Composable
internal fun HomeTileCard(
    tile: HomeTileView,
    modifier: Modifier = Modifier,
    lifted: Boolean = false,
    onClick: (() -> Unit)? = null,
    onLongClick: (() -> Unit)? = null,
) {
    val p = pal
    val state = tile.state
    val isRunning = state == HomeTileState.HOME_TILE_STATE_RUNNING
    val isWaiting = state == HomeTileState.HOME_TILE_STATE_WAITING
    val isDisconnected = state == HomeTileState.HOME_TILE_STATE_DISCONNECTED

    val titleText = uiText(tile.title)
    val statusText = uiText(tile.statusText)
    val a11yText = uiText(tile.a11YLabel)

    val bg = when {
        isRunning -> p.tileOn
        lifted -> p.dock
        else -> p.tile
    }
    val statusColor = if (isWaiting) p.ink else p.ink2
    val badgeTone = when {
        isWaiting -> CliBadgeTone.WAITING
        isRunning -> CliBadgeTone.RUNNING
        else -> CliBadgeTone.IDLE
    }
    val largeFont = LocalDensity.current.fontScale >= 1.5f
    val statusStyle = ts(13.5.sp, lineHeight = 1.3f)

    val interactive = if (onClick != null) {
        Modifier.scaleCombinedClickable(
            shape = Radii.R26,
            minTouchSize = 106.dp,
            onLongClick = onLongClick,
            onClick = onClick,
        )
    } else {
        Modifier
    }

    Column(
        modifier
            .heightIn(min = 106.dp)
            .then(interactive)
            .then(
                when {
                    isRunning -> Modifier.liftShadow(p, Radii.R26)
                    lifted -> Modifier.floating(p, Radii.R26)
                    else -> Modifier
                },
            )
            .clip(Radii.R26)
            .background(bg)
            .rim(p.dark, Radii.R26)
            .semantics(mergeDescendants = true) { contentDescription = a11yText }
            .padding(start = 14.dp, end = 14.dp, top = 13.dp, bottom = 14.dp),
        verticalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            CliCircleBadge(
                cli = tile.cli,
                tone = badgeTone,
                size = 30.dp,
                iconSize = 16.dp,
                muted = isDisconnected,
            )
            Text(
                statusText,
                style = statusStyle,
                color = statusColor,
                maxLines = if (largeFont) 2 else 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
        }
        Spacer(Modifier.height(6.dp))
        Text(
            titleText,
            style = T.s16b.copy(lineBreak = LineBreak.Heading),
            color = p.ink,
            maxLines = if (largeFont) 3 else 2,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/**
 * Long-press context menu on a Home session tile or sidebar session row:
 * renders the fixed-order actions directly from Core's `menuItems`, greying and disabling any
 * item where `!item.enabled || item.busy`.
 */
@Composable
internal fun HomeTileContextMenuOverlay(
    boundsInWindow: Rect,
    liftedTile: HomeTileView?,
    coreItems: List<SessionMenuItemView>,
    onDismiss: () -> Unit,
    onMenuAction: (SessionMenuItemView) -> Unit,
) {
    LiftedTileContextMenuOverlay(
        boundsInWindow = boundsInWindow,
        rowCount = coreItems.size,
        onDismiss = onDismiss,
        liftedTileContent = liftedTile?.let { tile ->
            { mod -> HomeTileCard(tile = tile, lifted = true, modifier = mod) }
        },
    ) { menuModifier -> SessionTileMenu(menuModifier, coreItems, onMenuAction) }
}

/**
 * Shared lifted-tile context menu overlay used by both Home session tiles and Schedule tiles:
 * lifts the pressed tile in place (`1.02f` scale) over a same-hue scrim and anchors the [PopMenu]
 * `12dp` below it, clamped inside system bars + `16dp` margin.
 */
@Composable
internal fun LiftedTileContextMenuOverlay(
    boundsInWindow: Rect,
    rowCount: Int,
    onDismiss: () -> Unit,
    liftedTileContent: (@Composable (Modifier) -> Unit)?,
    menuContent: @Composable (modifier: Modifier) -> Unit,
) {
    val p = pal
    val density = LocalDensity.current
    val wide = wideWindow()

    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(
            dismissOnBackPress = true,
            dismissOnClickOutside = true,
            usePlatformDefaultWidth = false,
            decorFitsSystemWindows = false,
        ),
    ) {
        ClearDialogBars(ownScrim = true)
        BoxWithConstraints(
            Modifier
                .fillMaxSize()
                .background(p.scrim)
                .testTag("tile-menu-scrim")
                .pointerInput(onDismiss) { detectTapGestures(onTap = { onDismiss() }) },
        ) {
            val winW = constraints.maxWidth.toFloat()
            val winH = constraints.maxHeight.toFloat()
            val sysInsets = WindowInsets.systemBars.union(WindowInsets.displayCutout).asPaddingValues()
            val marginPx = with(density) { 16.dp.toPx() }
            val topBoundPx = with(density) { (sysInsets.calculateTopPadding() + 16.dp).toPx() }
            val bottomBoundPx = (winH - with(density) { (sysInsets.calculateBottomPadding() + 16.dp).toPx() })
                .coerceAtLeast(topBoundPx + with(density) { 96.dp.toPx() })
            val fullMaxMenuHeightPx = (bottomBoundPx - topBoundPx).coerceAtLeast(with(density) { 96.dp.toPx() })
            val fullMaxMenuHeightDp = with(density) { fullMaxMenuHeightPx.toDp() }
            val menuWidthDp = 236.dp
            val menuWidthPx = with(density) { menuWidthDp.toPx() }
            val estMenuHeightPx = with(density) { ((rowCount.coerceAtLeast(1) * 46) + 22).dp.toPx() }
            val clampedEstHeightPx = minOf(estMenuHeightPx, fullMaxMenuHeightPx)
            val gapPx = with(density) { 12.dp.toPx() }

            val hasBounds = boundsInWindow.width > 1f && boundsInWindow.height > 1f
            if (hasBounds && !wide && liftedTileContent != null) {
                val b = boundsInWindow
                val neededBottom = b.bottom + gapPx + clampedEstHeightPx
                val shiftUp = (neededBottom - bottomBoundPx).coerceAtLeast(0f)
                val tileTop = (b.top - shiftUp).coerceAtLeast(topBoundPx)
                val candidateMenuTop = tileTop + b.height + gapPx
                val belowPx = bottomBoundPx - candidateMenuTop
                val minBelowPx = minOf(clampedEstHeightPx, with(density) { 168.dp.toPx() }, fullMaxMenuHeightPx)
                val menuTop: Float
                val menuMaxHeightDp: Dp
                if (belowPx >= minBelowPx) {
                    menuTop = candidateMenuTop
                    menuMaxHeightDp = with(density) { belowPx.toDp() }
                } else {
                    menuTop = (bottomBoundPx - clampedEstHeightPx).coerceAtLeast(topBoundPx)
                    menuMaxHeightDp = fullMaxMenuHeightDp
                }
                val menuLeft = b.left.coerceIn(marginPx, (winW - menuWidthPx - marginPx).coerceAtLeast(marginPx))

                liftedTileContent(
                    Modifier
                        .offset { IntOffset(b.left.roundToInt(), tileTop.roundToInt()) }
                        .size(
                            width = with(density) { b.width.toDp() },
                            height = with(density) { b.height.toDp() },
                        )
                        .graphicsLayer {
                            scaleX = 1.02f
                            scaleY = 1.02f
                        }
                        .clearAndSetSemantics { testTag = "lifted-tile-card" },
                )
                menuContent(
                    Modifier
                        .offset { IntOffset(menuLeft.roundToInt(), menuTop.roundToInt()) }
                        .width(menuWidthDp).heightIn(max = menuMaxHeightDp),
                )
            } else {
                menuContent(Modifier.align(Alignment.Center).width(menuWidthDp).heightIn(max = fullMaxMenuHeightDp))
            }
        }
    }
}

/** What a held session tile offers; 结束会话 is on its own at the end. */
@Composable
private fun SessionTileMenu(modifier: Modifier, items: List<SessionMenuItemView>, onAction: (SessionMenuItemView) -> Unit) {
    val (ending, others) = items.partition { it.kind == SessionMenuItemKind.SESSION_MENU_ITEM_KIND_END_SESSION }
    PopMenu(modifier.testTag("home-tile-context-menu")) {
        others.forEach { SessionTileMenuItem(it, it.danger, onAction) }
        if (others.isNotEmpty() && ending.isNotEmpty()) PopMenuDivider()
        ending.forEach { SessionTileMenuItem(it, true, onAction) }
    }
}

@Composable
private fun SessionTileMenuItem(item: SessionMenuItemView, danger: Boolean, onAction: (SessionMenuItemView) -> Unit) = PopMenuItem(
    uiText(item.label),
    icon = when (item.kind) {
        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_GO_TERMINAL -> Lucide.Terminal
        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_RENAME -> Lucide.Pencil
        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_FORK,
        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_ABANDON_FORK -> Lucide.GitFork
        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_INTERRUPT -> Lucide.Box
        SessionMenuItemKind.SESSION_MENU_ITEM_KIND_END_SESSION -> Lucide.Trash2
        else -> Lucide.Ellipsis
    },
    danger = danger,
    enabled = item.enabled,
    busy = item.busy,
    note = uiText(item.noteText),
    noteError = item.noteError,
) { onAction(item) }

/** Core-driven banners shared by Home and ManageProjects (`card` radius 22, 8dp apart when stacked, orange icon circle only on attention). */
@Composable
internal fun CoreBanners(
    banners: List<BannerView>,
    modifier: Modifier = Modifier,
    onAction: (BannerAction) -> Unit = {},
) {
    val visible = banners.filter { uiText(it.text).isNotEmpty() }
    if (visible.isEmpty()) return
    Column(modifier, verticalArrangement = Arrangement.spacedBy(8.dp)) {
        visible.forEach { b ->
            val msg = uiText(b.text)
            val tone = when {
                b.errorTone -> NoticeTone.ERROR
                b.warnTone -> NoticeTone.WARN
                else -> NoticeTone.PLAIN
            }
            val act = uiText(b.actionLabel).ifEmpty { null }
            val clickable = act != null && b.action != BannerAction.BANNER_ACTION_UNSPECIFIED
            Notice(
                msg,
                Modifier,
                tone,
                action = if (clickable) act else null,
                onAction = if (clickable) ({ onAction(b.action) }) else null,
                icon = when {
                    b.syncing -> Lucide.LoaderCircle
                    b.clockIcon -> Lucide.Clock
                    else -> null
                },
                actionEnabled = !b.actionDisabled,
            )
        }
    }
}

/** An empty Home: what is so ([heading]), and under it what to do about it. */
@Composable
internal fun EmptyHomeView(
    heading: String,
    empty: HomeEmptyView,
    onPair: () -> Unit,
    onRetry: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val p = pal
    val msg = uiText(empty.message)
    Column(
        modifier
            .fillMaxWidth()
            .padding(horizontal = 44.dp, vertical = 16.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        if (heading.isNotEmpty()) {
            Text(
                heading,
                style = T.h24.copy(lineBreak = LineBreak.Heading),
                color = p.ink,
                textAlign = TextAlign.Center,
            )
        }
        if (msg.isNotEmpty()) {
            Text(
                msg,
                style = ts(16.5.sp, lineHeight = 1.55f).copy(lineBreak = LineBreak.Heading),
                color = p.ink2,
                textAlign = TextAlign.Center,
                modifier = Modifier.padding(top = if (heading.isNotEmpty()) 8.dp else 0.dp),
            )
        }
        if (empty.canAddDevice) {
            PillButton(
                uiText(UiMessages.homeAddDevice()),
                onPair,
                Modifier.padding(top = 20.dp),
                ButtonKind.INK,
            )
        }
        if (empty.canRetry) {
            PillButton(
                uiText(UiMessages.commonRetry()),
                onRetry,
                Modifier.padding(top = 20.dp),
                ButtonKind.INK,
            )
        }
    }
}
