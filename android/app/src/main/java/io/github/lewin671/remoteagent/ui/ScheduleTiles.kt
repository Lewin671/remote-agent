package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.Orientation
import androidx.compose.foundation.gestures.draggable
import androidx.compose.foundation.gestures.rememberDraggableState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.requiredWidth
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.InlineTextContent
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.Placeholder
import androidx.compose.ui.text.PlaceholderVerticalAlign
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.unit.toSize
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.ScheduleMenuItemKind
import io.github.lewin671.remoteagent.core.proto.ScheduleMenuItemView
import io.github.lewin671.remoteagent.core.proto.ScheduleTileKind
import io.github.lewin671.remoteagent.core.proto.ScheduleTileView
import kotlin.math.roundToInt

internal const val REPEAT_INLINE_ID = "sched_repeat"

@Composable
internal fun rememberRepeatInlineContent(tint: Color, sizeDp: Int): Map<String, InlineTextContent> =
    remember(tint, sizeDp) {
        mapOf(
            REPEAT_INLINE_ID to InlineTextContent(
                Placeholder(
                    width = (sizeDp + 6).sp,
                    height = sizeDp.sp,
                    placeholderVerticalAlign = PlaceholderVerticalAlign.TextCenter,
                ),
            ) {
                Box(Modifier.fillMaxSize().padding(start = 6.dp), contentAlignment = Alignment.CenterEnd) {
                    Ic(Lucide.Repeat, sizeDp.dp, tint)
                }
            },
        )
    }

@Composable
internal fun ScheduleFullTile(
    tile: ScheduleTileView,
    modifier: Modifier = Modifier,
    lifted: Boolean = false,
    onPositioned: ((Rect) -> Unit)? = null,
    onClick: (() -> Unit)? = null,
    onLongClick: (() -> Unit)? = null,
    onToggleRead: (() -> Unit)? = null,
    markAsRead: Boolean = true,
) {
    val copy = uiText()
    val p = pal
    val isRunning = tile.kind == ScheduleTileKind.SCHEDULE_TILE_KIND_RUNNING
    val isDisconnected = tile.kind == ScheduleTileKind.SCHEDULE_TILE_KIND_DISCONNECTED
    val isStopped = tile.kind == ScheduleTileKind.SCHEDULE_TILE_KIND_STOPPED
    val isNewResult = tile.kind == ScheduleTileKind.SCHEDULE_TILE_KIND_NEW_RESULT
    val badgeTone = when {
        isStopped -> CliBadgeTone.WAITING
        isRunning -> CliBadgeTone.RUNNING
        else -> CliBadgeTone.IDLE
    }
    val statusStr = uiText(tile.statusText)
    val timeStr = uiText(tile.timeText)
    val bodyStr = uiText(tile.bodyText)
    val a11y = uiText(tile.a11YLabel).ifEmpty { listOf(tile.title, statusStr, timeStr).filter { it.isNotEmpty() }.joinToString("，") }
    val customMarkLabel = if (markAsRead) copy(UiMessages.scheduleMarkAsRead()) else copy(UiMessages.scheduleMarkAsUnread())

    val surfaceMod = when {
        isRunning -> Modifier.liftShadow(p, Radii.R26).clip(Radii.R26).background(p.tileOn).rim(p.dark, Radii.R26)
        lifted -> Modifier.floating(p, Radii.R26).clip(Radii.R26).background(p.dock).rim(p.dark, Radii.R26)
        else -> Modifier.clip(Radii.R26).background(p.tile).rim(p.dark, Radii.R26)
    }
    val titleColor = if (tile.paused) p.ink2 else p.ink
    val statusColor = if (isStopped) p.waitInk else p.ink2
    val bodyColor = if (isStopped) p.ink else p.ink2

    val interactive = if (onClick != null && !lifted) {
        Modifier.scaleCombinedClickable(
            shape = Radii.R26,
            minTouchSize = 48.dp,
            onLongClick = onLongClick,
            onClick = onClick,
        )
    } else {
        Modifier
    }

    Column(
        modifier
            .fillMaxWidth()
            .then(if (onPositioned != null) Modifier.onGloballyPositioned { onPositioned(Rect(it.positionInWindow(), it.size.toSize())) } else Modifier)
            .then(interactive)
            .then(surfaceMod)
            .semantics(mergeDescendants = true) {
                contentDescription = a11y
                if (onToggleRead != null) {
                    customActions = listOf(CustomAccessibilityAction(customMarkLabel) { onToggleRead(); true })
                }
            }
            .padding(start = 15.dp, end = 15.dp, top = 11.dp, bottom = 12.dp),
        verticalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            CliCircleBadge(tile.cli, badgeTone, size = 30.dp, iconSize = 15.dp, muted = tile.paused || isDisconnected)
            if (tile.showUnreadDot) {
                Box(Modifier.size(7.dp).clip(CircleShape).background(p.link).testTag("schedule-tile-unread-dot"))
            }
            Text(
                statusStr,
                style = if (isStopped) ts(13.5.sp, FontWeight.SemiBold, 1.3f) else ts(13.5.sp, FontWeight.Normal, 1.3f),
                color = statusColor,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            if (timeStr.isNotEmpty()) {
                Text(
                    timeStr,
                    style = T.s13.digits(),
                    color = p.ink2,
                    maxLines = 1,
                )
            }
        }
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
        ) {
            Text(
                tile.title,
                style = T.s16b,
                color = titleColor,
                maxLines = if (LocalDensity.current.fontScale >= 1.5f) 4 else 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f, fill = false).testTag("schedule-tile-title"),
            )
            if (tile.repeats) {
                Ic(Lucide.Repeat, 14.dp, p.ink2)
            }
        }
        if (bodyStr.isNotEmpty() && !isRunning && !isDisconnected) {
            Text(
                bodyStr,
                style = ts(13.5.sp, FontWeight.Normal, 1.4f),
                color = bodyColor,
                maxLines = if (isNewResult) 3 else 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

@Composable
internal fun ScheduleHalfTile(
    tile: ScheduleTileView,
    singleColumn: Boolean,
    modifier: Modifier = Modifier,
    lifted: Boolean = false,
    onPositioned: ((Rect) -> Unit)? = null,
    onClick: (() -> Unit)? = null,
    onLongClick: (() -> Unit)? = null,
) {
    val p = pal
    val statusStr = uiText(tile.statusText)
    val a11y = uiText(tile.a11YLabel).ifEmpty { listOf(tile.title, statusStr).filter { it.isNotEmpty() }.joinToString("，") }
    val titleColor = if (tile.paused) p.ink2 else p.ink
    val interactive = if (onClick != null && !lifted) {
        Modifier.scaleCombinedClickable(
            shape = Radii.R26,
            minTouchSize = 48.dp,
            onLongClick = onLongClick,
            onClick = onClick,
        )
    } else {
        Modifier
    }

    Column(
        modifier
            .fillMaxWidth()
            .heightIn(min = 106.dp)
            .then(if (onPositioned != null) Modifier.onGloballyPositioned { onPositioned(Rect(it.positionInWindow(), it.size.toSize())) } else Modifier)
            .then(interactive)
            .then(if (lifted) Modifier.floating(p, Radii.R26) else Modifier)
            .clip(Radii.R26)
            .background(if (lifted) p.dock else p.tile)
            .rim(p.dark, Radii.R26)
            .semantics(mergeDescendants = true) {
                contentDescription = a11y
            }
            .padding(start = 14.dp, end = 14.dp, top = 13.dp, bottom = 14.dp),
        verticalArrangement = Arrangement.SpaceBetween,
    ) {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            CliCircleBadge(
                tile.cli,
                CliBadgeTone.IDLE,
                size = 30.dp,
                iconSize = 15.dp,
                muted = tile.paused || tile.kind == ScheduleTileKind.SCHEDULE_TILE_KIND_DISCONNECTED,
            )
            // The mark goes with the time: after a title of two lines it would be cut off with the words.
            Row(
                Modifier.weight(1f),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(5.dp),
            ) {
                // A time to come is not cut: 「Tomorrow 08:00」 has no room on one line beside the circle.
                Text(
                    statusStr,
                    style = ts(13.5.sp, FontWeight.Normal, 1.15f),
                    color = p.ink2,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (tile.repeats) Ic(Lucide.Repeat, 13.dp, p.ink2)
            }
        }
        Spacer(Modifier.height(6.dp))
        Text(
            tile.title,
            style = T.s16b.copy(lineHeight = 20.8.sp, lineBreak = LineBreak.Heading),
            color = titleColor,
            maxLines = if (singleColumn) 4 else 2,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
internal fun ScheduleTileContextMenuDialog(
    menuItems: List<ScheduleMenuItemView>,
    onDismiss: () -> Unit,
    onSelect: (ScheduleMenuItemKind) -> Unit,
    boundsInWindow: Rect = Rect.Zero,
    liftedTile: ScheduleTileView? = null,
    liftedIsHalf: Boolean = false,
    singleColumn: Boolean = false,
) {
    LiftedTileContextMenuOverlay(
        boundsInWindow = boundsInWindow,
        rowCount = menuItems.size,
        onDismiss = onDismiss,
        liftedTileContent = liftedTile?.let { tile ->
            { mod ->
                if (liftedIsHalf) {
                    ScheduleHalfTile(tile = tile, singleColumn = singleColumn, lifted = true, modifier = mod)
                } else {
                    ScheduleFullTile(tile = tile, lifted = true, modifier = mod)
                }
            }
        },
    ) { menuModifier ->
        PopMenu(menuModifier.testTag("schedule-context-menu")) {
            menuItems.forEachIndexed { i, item ->
                if (i > 0 && item.group != menuItems[i - 1].group) PopMenuDivider()
                PopMenuItem(
                    uiText(item.label),
                    icon = when (item.kind) {
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_RUN_NOW,
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_RESUME -> Lucide.Play
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_PAUSE -> Lucide.Pause
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_MARK_READ -> Lucide.Check
                        ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_DELETE -> Lucide.Trash2
                        else -> null
                    },
                    danger = item.kind == ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_DELETE,
                    enabled = item.enabled,
                    note = uiText(item.noteText),
                    end = if (item.kind != ScheduleMenuItemKind.SCHEDULE_MENU_ITEM_KIND_MARK_UNREAD) null else {
                        {
                            Box(Modifier.size(PopIcon).testTag("schedule-menu-unread-dot"), contentAlignment = Alignment.Center) {
                                Box(Modifier.size(8.dp).clip(CircleShape).background(pal.ink2))
                            }
                        }
                    },
                ) { onSelect(item.kind) }
            }
        }
    }
}

/**
 * Left-swipe mark-as-read wrapper for full-width schedule tiles with new results.
 * Because schedule tiles are translucent (`tile`), the `"已读"` block is never drawn underneath the
 * tile: it sits outside to the right of the sliding tile (`8dp` gap, matching height, radius `22dp`,
 * `link` fill) and triggers [onMarkRead] directly on a full swipe.
 */
@Composable
internal fun SwipeToMarkTile(
    canMarkRead: Boolean,
    onMarkRead: () -> Unit,
    modifier: Modifier = Modifier,
    markAsRead: Boolean = true,
    content: @Composable (swipeOpen: Boolean, closeSwipe: () -> Unit) -> Unit,
) {
    val copy = uiText()
    val p = pal
    val density = LocalDensity.current
    var offset by remember(canMarkRead) { mutableFloatStateOf(0f) }
    var rowWidth by remember { mutableIntStateOf(1) }
    val sidePadPx = with(density) { 16.dp.toPx() }
    val gapPx = with(density) { 8.dp.toPx() }
    val pillBaseWidthDp = 76.dp
    val revealPx = with(density) { (pillBaseWidthDp + 8.dp).toPx() }
    val tileWidthPx = (rowWidth - 2f * sidePadPx).coerceAtLeast(1f)

    Box(modifier.fillMaxWidth().onSizeChanged { rowWidth = it.width }) {
        Box(
            Modifier
                .fillMaxWidth()
                .offset { IntOffset(offset.roundToInt(), 0) }
                .then(
                    if (!canMarkRead) {
                        Modifier
                    } else {
                        Modifier.draggable(
                            rememberDraggableState { delta ->
                                offset = (offset + delta).coerceIn(-tileWidthPx, 0f)
                            },
                            Orientation.Horizontal,
                            onDragStopped = {
                                if (-offset >= tileWidthPx * 0.55f) {
                                    offset = 0f
                                    onMarkRead()
                                } else {
                                    offset = if (-offset >= revealPx * 0.5f) -revealPx else 0f
                                }
                            },
                        )
                    },
                ),
        ) {
            content(offset != 0f) { offset = 0f }
        }
        if (canMarkRead && -offset > gapPx) {
            val pillWidthDp = with(density) { (-offset - gapPx).toDp() }
            Box(Modifier.matchParentSize()) {
                Box(
                    Modifier
                        .align(Alignment.CenterEnd)
                        .padding(end = 16.dp)
                        .width(pillWidthDp)
                        .fillMaxHeight()
                        .clip(Radii.R22)
                        .background(p.link)
                        .clickable(
                            role = Role.Button,
                            onClickLabel = copy(if (markAsRead) UiMessages.scheduleMarkAsRead() else UiMessages.scheduleMarkAsUnread()),
                        ) {
                            offset = 0f
                            onMarkRead()
                        }
                        .testTag("schedule-swipe-mark-read"),
                    contentAlignment = Alignment.Center,
                ) {
                    Row(
                        Modifier.requiredWidth(pillBaseWidthDp),
                        horizontalArrangement = Arrangement.Center,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        if (markAsRead) {
                            Ic(Lucide.Check, 16.dp, p.priInk)
                            Spacer(Modifier.width(4.dp))
                        }
                        Text(
                            copy(if (markAsRead) UiMessages.scheduleAndroidRead() else UiMessages.scheduleAndroidUnread()),
                            style = T.s15b,
                            color = p.priInk,
                            maxLines = 1,
                            softWrap = false,
                        )
                    }
                }
            }
        }
    }
}

@Composable
internal fun ScheduleResultDot() {
    val label = uiText(UiMessages.scheduleUnreadOnEntry())
    Box(Modifier.size(7.dp).background(pal.link, CircleShape).semantics { contentDescription = label })
}
