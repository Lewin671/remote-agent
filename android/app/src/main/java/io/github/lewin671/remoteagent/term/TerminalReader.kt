package io.github.lewin671.remoteagent.term

import io.github.lewin671.remoteagent.ui.isCoreTextNotEmpty
import io.github.lewin671.remoteagent.ui.uiText
import io.github.lewin671.remoteagent.core.PagedList
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.TerminalHistoryPhase
import io.github.lewin671.remoteagent.core.proto.TerminalHistoryRun
import io.github.lewin671.remoteagent.core.proto.TerminalHistoryStatus
import io.github.lewin671.remoteagent.core.proto.TerminalHistoryUpdatedEffect
import io.github.lewin671.remoteagent.core.proto.TerminalRunWidth
import io.github.lewin671.remoteagent.core.proto.TerminalSgrColorKind
import io.github.lewin671.remoteagent.core.proto.TerminalUiPhase
import io.github.lewin671.remoteagent.core.proto.Text as CoreText
import android.graphics.Paint
import android.graphics.Typeface
import android.view.ViewConfiguration
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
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
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.wrapContentWidth
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.MutableFloatState
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.util.VelocityTracker
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.PlatformTextStyle
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineHeightStyle
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import com.termux.terminal.TextStyle as TermStyle
import com.termux.view.WheelAxis
import io.github.lewin671.remoteagent.ui.Ic
import io.github.lewin671.remoteagent.ui.Lucide
import io.github.lewin671.remoteagent.ui.Radii
import io.github.lewin671.remoteagent.ui.T
import io.github.lewin671.remoteagent.ui.darkTokens
import io.github.lewin671.remoteagent.ui.glass
import io.github.lewin671.remoteagent.ui.pal
import io.github.lewin671.remoteagent.ui.scaleClickable
import io.github.lewin671.remoteagent.ui.ts
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlin.math.abs
import kotlin.math.exp
import kotlin.math.roundToInt

/** The axis a reader drag is on. */
internal enum class DragAxis { Horizontal, Vertical }

/**
 * The axis of a drag, decided by the dominant one. The same rule as the live terminal
 * (TerminalView.horizontalDrag): a tie keeps the vertical meaning, so the pull into reading works.
 */
internal fun dragAxis(dx: Float, dy: Float): DragAxis =
    if (abs(dx) > abs(dy)) DragAxis.Horizontal else DragAxis.Vertical

/**
 * The grid's drawn width: columns times the cell width. The live view's horizontal scroll range
 * uses the same product, so reading it from there makes both stop at the same right edge.
 */
internal fun gridWidthPx(cols: Int, cellWidth: Float): Int = (cols * cellWidth).roundToInt()

/** How far a viewport can be panned over a grid: the part of it past the viewport, never negative. */
internal fun maxPanPx(viewportWidthPx: Int, gridWidthPx: Int): Int = (gridWidthPx - viewportWidthPx).coerceAtLeast(0)

/**
 * The reader's content width: at least as wide as the viewport, and the whole grid when that is
 * wider. Only the part past the viewport is panned, so a fitted grid leaves the whole width as the
 * vertical list's own drag target.
 */
internal fun readerWidth(viewportWidthPx: Int, gridWidthPx: Int): Int =
    viewportWidthPx.coerceAtLeast(gridWidthPx)

data class TerminalUiState(
    val hasUi: Boolean = false,
    val phase: TerminalUiPhase = TerminalUiPhase.TERMINAL_UI_PHASE_CONNECTING,
    val online: Boolean = false,
    val waiting: Boolean = false,
    val frameReceived: Boolean = false,
    val fitted: Boolean = false,
    val resizedElsewhere: Boolean = false,
    val actionEnabled: Boolean = false,
    val detailsOpen: Boolean = false,
    val toolbarText: CoreText? = null,
    val fitButtonLabel: CoreText? = null,
    val statusTitle: CoreText? = null,
    val statusMessage: CoreText? = null,
    val detailsText: CoreText? = null,
    val detailsToggleLabel: CoreText? = null,
    val unsentDraftNotice: CoreText? = null,
    val unsentDraftText: String = "",
) {
    override fun toString(): String = "TerminalUiState(phase=$phase, online=$online, frameReceived=$frameReceived, hasDraft=${unsentDraftText.isNotEmpty()})"
}

/** Read-only history reader and non-hot-path UI state driven by clientcore (`TerminalHistoryUpdatedEffect`). */
data class TerminalHistoryState(
    val phase: TerminalHistoryPhase = TerminalHistoryPhase.TERMINAL_HISTORY_PHASE_IDLE,
    val status: TerminalHistoryStatus = TerminalHistoryStatus.TERMINAL_HISTORY_STATUS_NONE,
    val statusText: CoreText? = null,
    val canRetry: Boolean = false,
    val canLoadEarlier: Boolean = false,
    val pending: Boolean = false,
    val maxCells: Int = 0,
    val items: PagedList<Pair<String, List<TerminalHistoryRun>>> = PagedList.empty(),
    val ui: TerminalUiState = TerminalUiState(),
) {
    val visible: Boolean get() = phase != TerminalHistoryPhase.TERMINAL_HISTORY_PHASE_IDLE
    val entered: Boolean get() = phase == TerminalHistoryPhase.TERMINAL_HISTORY_PHASE_OPEN

    fun applyUpdate(upd: TerminalHistoryUpdatedEffect): TerminalHistoryState {
        var nextItems = if (upd.resetPages) PagedList.empty() else items
        if (upd.hasAddedPage()) {
            val page = upd.addedPage
            nextItems = nextItems.append(page.linesList.indices.reversed().map { i -> "${page.id}:$i" to page.linesList[i].runsList })
        }
        val nextUi = if (!upd.hasUi()) ui else {
            val u = upd.ui
            TerminalUiState(
                hasUi = true,
                phase = u.phase,
                online = u.online,
                waiting = u.waiting,
                frameReceived = u.frameReceived,
                fitted = u.fitted,
                resizedElsewhere = u.resizedElsewhere,
                actionEnabled = u.actionEnabled,
                detailsOpen = u.detailsOpen,
                toolbarText = if (u.hasToolbarText()) u.toolbarText else null,
                fitButtonLabel = if (u.hasFitButtonLabel()) u.fitButtonLabel else null,
                statusTitle = if (u.hasStatusTitle()) u.statusTitle else null,
                statusMessage = if (u.hasStatusMessage()) u.statusMessage else null,
                detailsText = if (u.hasDetailsText()) u.detailsText else null,
                detailsToggleLabel = if (u.hasDetailsToggleLabel()) u.detailsToggleLabel else null,
                unsentDraftNotice = if (u.hasUnsentDraftNotice()) u.unsentDraftNotice else null,
                unsentDraftText = u.unsentDraftText,
            )
        }
        return TerminalHistoryState(
            phase = upd.phase, status = upd.status, statusText = if (upd.hasStatusText()) upd.statusText else null,
            canRetry = upd.canRetry, canLoadEarlier = upd.canLoadEarlier, pending = upd.pending,
            maxCells = upd.maxCells, items = nextItems, ui = nextUi,
        )
    }
}

/**
 * The reader's horizontal extent: wide enough for the captured lines, and never narrower than the
 * live grid. A terminal that got narrower since the capture must not clip what was captured wider.
 */
internal fun readerExtentPx(liveGridWidthPx: Int, capturedCells: Int, cellWidth: Float): Int =
    maxOf(liveGridWidthPx, gridWidthPx(capturedCells, cellWidth))

/**
 * Whether the reader takes a drag for its own sideways pan: a horizontal drag that has somewhere to
 * pan and crossed the touch slop before a long press could take it for text selection ([heldMillis]
 * under the long-press timeout). A drag the selection already owns is left to it.
 */
internal fun claimsPan(axis: DragAxis, maxOffsetPx: Float, heldMillis: Long, longPressTimeoutMillis: Long): Boolean =
    axis == DragAxis.Horizontal && maxOffsetPx > 0f && heldMillis < longPressTimeoutMillis

/**
 * One frame of a sideways fling: where it moves next, and the speed left. It stops at either end of
 * [maxOffset], which is read every frame, so a bound that shrank cannot be run past.
 */
internal fun flingStep(offset: Float, velocity: Float, dt: Float, maxOffset: Float): Pair<Float, Float> {
    val bound = maxOffset.coerceAtLeast(0f)
    val next = (offset + velocity * dt).coerceIn(0f, bound)
    val stopped = (next <= 0f && velocity < 0f) || (next >= bound && velocity > 0f)
    return next to if (stopped) 0f else velocity * exp(-FLING_FRICTION * dt)
}

/**
 * The reader's sideways offset after a wheel or trackpad scroll: by the scroll's own amount
 * in pixels, stopped at the pan's bounds. The axis value is the one the live view pans by, so
 * a wheel towards the right end moves the content the way a sideways drag does.
 */
internal fun readerWheelOffset(offset: Float, scrollDeltaX: Float, pixelsPerUnit: Float, maxOffset: Float): Float =
    (offset + scrollDeltaX * pixelsPerUnit).coerceIn(0f, maxOffset.coerceAtLeast(0f))

/**
 * The reader's own thin sideways bar: the thumb's left edge and width within a track of
 * [trackPx], for content [extentPx] wide panned by [offsetPx] behind a [viewportPx]-wide view,
 * in the platform's own proportions — the thumb reaches the track's right edge exactly at the
 * end of the pan, and a fitted extent fills the whole track.
 */
internal fun scrollThumb(offsetPx: Int, viewportPx: Int, extentPx: Int, trackPx: Int): Pair<Float, Float> {
    if (trackPx <= 0) return 0f to 0f
    val track = trackPx.toFloat()
    if (extentPx <= viewportPx) return 0f to track
    val width = track * viewportPx / extentPx
    val left = track * offsetPx / extentPx
    return left.coerceIn(0f, track - width) to width
}

/**
 * The reader of client-v40 §terminal-history: a capture of the terminal as read-only text
 * over the live screen, which keeps running behind it. It is drawn in the live terminal's own
 * font, size, line height and colours, so that entering it looks like the same picture moving
 * up. Lines come from the pane already at its width, so none of them wrap; each line is one
 * item, so an earlier page only ever adds items where the reader is not looking. Content wider
 * than the screen — the captured lines, never narrower than the live grid ([liveGridWidthPx]) — is
 * panned sideways, opening at the live screen's own [entryX] and clipping nothing.
 *
 * One gesture has one axis, decided the way the live terminal decides it: the first move past the
 * touch slop sets it, and a sideways drag is taken whole so the vertical list never claims it. The
 * bottom exit is a vertical gesture.
 */
@Composable
internal fun TerminalHistoryReader(
    history: TerminalHistoryState,
    typeface: Typeface,
    palette: IntArray,
    fontPx: Int,
    lineHeightPx: Int,
    cellWidth: Float,
    viewportPx: Int,
    viewportWidthPx: Int,
    liveGridWidthPx: Int,
    entryX: Int,
    entryRows: Int,
    onLoadOlder: () -> Unit,
    onRetry: () -> Unit,
    onLeave: () -> Unit,
    modifier: Modifier = Modifier,
    searchOpen: Boolean = false,
    initialSearchQuery: String = "",
    onCloseSearch: () -> Unit = {},
) {
    val density = LocalDensity.current
    // The pixels one wheel or trackpad notch moves: the platform's own factor, the same amount
    // the live view pans by, so a wheel moves both pictures alike.
    val context = LocalContext.current
    val wheelPixels = remember(context) { ViewConfiguration.get(context).getScaledHorizontalScrollFactor() }
    // The scroll's own axis, kept across the events of one gesture until it pauses.
    val wheelAxis = remember { WheelAxis() }
    val family = remember(typeface) { FontFamily(typeface) }
    val text = remember(family, palette, fontPx, lineHeightPx, density) {
        TextStyle(
            fontFamily = family,
            fontSize = with(density) { fontPx.toSp() },
            lineHeight = with(density) { lineHeightPx.toSp() },
            color = Color(palette[TermStyle.COLOR_INDEX_FOREGROUND]),
            lineHeightStyle = LineHeightStyle(LineHeightStyle.Alignment.Center, LineHeightStyle.Trim.None),
            // A line box is exactly one terminal row, padding and all.
            platformStyle = PlatformTextStyle(includeFontPadding = false),
        )
    }
    val paint = remember(typeface, fontPx) {
        Paint(Paint.ANTI_ALIAS_FLAG).apply { this.typeface = typeface; textSize = fontPx.toFloat() }
    }
    val list = rememberLazyListState()
    val items = history.items
    val last = items.lastIndex
    val nearTop by remember(last) { derivedStateOf { list.layoutInfo.visibleItemsInfo.any { it.index >= last } } }
    LaunchedEffect(nearTop, last, history.canLoadEarlier) {
        if (nearTop && history.canLoadEarlier) onLoadOlder()
    }
    // Opens where the gesture left off: the newest lines are at the bottom, [entryRows] rows of
    // them just below the fold.
    val rows = (viewportPx / lineHeightPx.coerceAtLeast(1)).coerceAtLeast(1)
    LaunchedEffect(Unit) { list.scrollToItem(entryRows.coerceIn(0, rows).coerceAtMost(last.coerceAtLeast(0)), 0) }

    // The capture may have been taken when the terminal was wider than it is now: the extent covers
    // the widest captured line, with the live grid only as a minimum, so a narrower window never
    // clips lines that are already on screen. It is also at least the viewport, so a fitted grid
    // still fills the width for a vertical drag.
    val capturedCells = history.maxCells
    val extentPx = readerExtentPx(liveGridWidthPx, capturedCells, cellWidth)
    val widthPx = readerWidth(viewportWidthPx, extentPx)
    val width = with(density) { widthPx.toDp() }
    val maxOffset = maxPanPx(viewportWidthPx, extentPx).toFloat()
    val offset = remember { mutableFloatStateOf(entryX.toFloat().coerceIn(0f, maxOffset)) }
    // A viewport change (rotation) can leave the pan past the end of the grid, and must take a
    // running fling with it instead of letting it write past the new end.
    val fling = remember { Fling() }
    LaunchedEffect(maxOffset) {
        fling.job?.cancel()
        offset.floatValue = offset.floatValue.coerceIn(0f, maxOffset)
    }
    // The bound the fling reads every frame, so a viewport change re-bounds it mid-flight.
    val bound = rememberUpdatedState(maxOffset)
    val panning = remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val p = pal
    val dp = p.darkTokens
    var searchQuery by remember(initialSearchQuery) { mutableStateOf(initialSearchQuery) }
    var activeMatchIdx by remember { mutableIntStateOf(0) }
    val matches = remember(items, searchQuery) {
        if (searchQuery.isEmpty()) emptyList()
        else {
            val out = mutableListOf<Triple<Int, Int, Int>>() // (itemIdx, charStart, charEnd)
            items.forEachIndexed { itemIdx, (_, runs) ->
                val raw = buildString { runs.forEach { append(it.text) } }
                var from = 0
                while (from < raw.length) {
                    val found = raw.indexOf(searchQuery, from, ignoreCase = true)
                    if (found < 0) break
                    out += Triple(itemIdx, found, found + searchQuery.length)
                    from = found + searchQuery.length.coerceAtLeast(1)
                }
            }
            out
        }
    }
    val clampedMatchIdx = if (matches.isEmpty()) -1 else activeMatchIdx.coerceIn(0, matches.lastIndex)
    LaunchedEffect(clampedMatchIdx, matches.size) {
        if (clampedMatchIdx >= 0) {
            list.scrollToItem(matches[clampedMatchIdx].first)
        }
    }

    Column(modifier.background(p.term)) {
        if (searchOpen || searchQuery.isNotEmpty()) {
            TerminalHistorySearchBar(
                query = searchQuery,
                onQueryChange = {
                    searchQuery = it
                    activeMatchIdx = 0
                },
                currentMatch = if (matches.isEmpty()) 0 else clampedMatchIdx + 1,
                totalMatches = matches.size,
                onPrev = {
                    if (matches.isNotEmpty()) {
                        activeMatchIdx = if (clampedMatchIdx <= 0) matches.lastIndex else clampedMatchIdx - 1
                    }
                },
                onNext = {
                    if (matches.isNotEmpty()) {
                        activeMatchIdx = (clampedMatchIdx + 1) % matches.size
                    }
                },
                onClose = {
                    searchQuery = ""
                    onCloseSearch()
                },
            )
        }
        Box(Modifier.weight(1f).fillMaxWidth().nestedScroll(leaveAtBottom(list, lineHeightPx, panning, onLeave))) {
            Box(
                Modifier.fillMaxSize().clipToBounds()
                // A wheel or trackpad scroll sideways pans the reader like a drag, by the pan's
                // own bounds. It is taken whole, so it reaches neither the list (the pull out of
                // reading) nor the live screen behind it; a vertical scroll is left to the list,
                // which scrolls and leaves as it always has.
                .pointerInput(wheelPixels) {
                    awaitPointerEventScope {
                        while (true) {
                            val event = awaitPointerEvent(PointerEventPass.Initial)
                            if (event.type != PointerEventType.Scroll) continue
                            var dx = 0f
                            var dy = 0f
                            var time = 0L
                            for (change in event.changes) {
                                dx += change.scrollDelta.x
                                dy += change.scrollDelta.y
                                time = change.uptimeMillis
                            }
                            // The scroll keeps the axis it started on until it pauses: a pan that
                            // drifts vertically is still taken whole, so it can never scroll the
                            // list or leave reading; a vertical scroll is never taken for a pan.
                            if (wheelAxis.axis(dx, dy, time) != WheelAxis.Axis.HORIZONTAL) continue
                            fling.job?.cancel()
                            event.changes.forEach { it.consume() }
                            offset.floatValue = readerWheelOffset(offset.floatValue, dx, wheelPixels, bound.value)
                        }
                    }
                }
                .pointerInput(widthPx, viewportWidthPx) {
                awaitEachGesture {
                    val down = awaitFirstDown(requireUnconsumed = false)
                    // A new touch takes the pan over from a fling still running.
                    fling.job?.cancel()
                    panning.value = false
                    var decided = false
                    var claimed = false
                    val tracker = VelocityTracker()
                    tracker.addPosition(down.uptimeMillis, down.position)
                    while (true) {
                        // Read before the list's own scrollable: a sideways gesture is taken here
                        // whole, so it can neither scroll rows nor leave reading.
                        val event = awaitPointerEvent(PointerEventPass.Initial)
                        val change = event.changes.firstOrNull { it.id == down.id } ?: break
                        if (!change.pressed) break
                        tracker.addPosition(change.uptimeMillis, change.position)
                        if (!decided) {
                            val total = change.position - down.position
                            if (total.getDistance() > viewConfiguration.touchSlop) {
                                decided = true
                                // A long press (or a grid with nowhere to pan) owns the drag: leave
                                // it to text selection rather than taking it for a pan.
                                claimed = claimsPan(
                                    dragAxis(total.x, total.y), maxOffset,
                                    change.uptimeMillis - down.uptimeMillis, viewConfiguration.longPressTimeoutMillis,
                                )
                                panning.value = claimed
                            }
                        }
                        if (claimed) {
                            change.consume()
                            val delta = change.position - change.previousPosition
                            offset.floatValue = (offset.floatValue - delta.x).coerceIn(0f, maxOffset)
                        }
                    }
                    // The gesture is over: a wheel or trackpad scroll is not on either axis of it.
                    panning.value = false
                    if (claimed) {
                        val velocity = tracker.calculateVelocity().x
                        fling.job = scope.launch { flingPan(offset, velocity) { bound.value } }
                    }
                }
            },
        ) {
            // Measured at the whole grid width but reported as the viewport and placed at its start:
            // width() alone is clamped by the viewport-sized box (every line laid out short), and
            // requiredWidth is centered by the layout system when it overflows (shifting the grid by
            // (width - viewport)/2, so column 0 sits off the left edge and the pan overruns). The
            // outer box clips the part past the viewport.
            SelectionContainer(
                Modifier
                    .offset { IntOffset(-offset.floatValue.roundToInt(), 0) }
                    .wrapContentWidth(Alignment.Start, unbounded = true)
                    .width(width)
                    .fillMaxHeight(),
            ) {
                val activeTriple = matches.getOrNull(clampedMatchIdx)
                LazyColumn(Modifier.fillMaxSize(), state = list, reverseLayout = true) {
                    itemsIndexed(items, key = { _, pair -> pair.first }) { idx, (_, line) ->
                        val lineMatches = if (searchQuery.isEmpty()) emptyList() else {
                            matches.filter { it.first == idx }
                        }
                        Text(
                            sgrText(
                                line = line,
                                paint = paint,
                                cellWidth = cellWidth,
                                fontPx = fontPx,
                                palette = palette,
                                hitRanges = lineMatches.map { (it.second until it.third) to (it == activeTriple) },
                                hitBg = dp.link.copy(alpha = 0.28f),
                                activeHitBg = dp.link.copy(alpha = 0.54f),
                            ),
                            style = text,
                            softWrap = false,
                            maxLines = 1,
                        )
                    }
                    // Last here is the top of the screen: the one line about what the reader is doing.
                    item(key = "status") { HistoryStatusLine(history, onRetry = onRetry) }
                }
            }
        }
            // The capture is wider than the viewport: the reader's own thin sideways bar sits at the
            // foot, in the platform's colours, showing how far along the pan is.
            if (extentPx > viewportWidthPx) {
                ReaderScrollbar({ offset.floatValue }, viewportWidthPx, extentPx, Modifier.align(Alignment.BottomStart))
            }
        }
    }
}

@Composable
private fun TerminalHistorySearchBar(
    query: String,
    onQueryChange: (String) -> Unit,
    currentMatch: Int,
    totalMatches: Int,
    onPrev: () -> Unit,
    onNext: () -> Unit,
    onClose: () -> Unit,
) {
    val copy = uiText()
    val dp = pal.darkTokens
    Row(
        Modifier
            .fillMaxWidth()
            .padding(start = 12.dp, end = 12.dp, top = 6.dp, bottom = 4.dp)
            .heightIn(min = 38.dp)
            .clip(Radii.Pill)
            .background(dp.soft)
            .border(0.5.dp, dp.hair, Radii.Pill)
            .padding(start = 12.dp, end = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Ic(Lucide.Search, 15.dp, dp.ink2)
        BasicTextField(
            value = query,
            onValueChange = onQueryChange,
            singleLine = true,
            textStyle = T.s13.copy(color = dp.ink),
            cursorBrush = SolidColor(dp.link),
            modifier = Modifier.weight(1f),
            decorationBox = { inner ->
                Box {
                    if (query.isEmpty()) Text(copy(UiMessages.projectsSearch()), style = T.s13, color = dp.ink2, maxLines = 1)
                    inner()
                }
            },
        )
        if (query.isNotEmpty()) {
            Text(
                copy(UiMessages.sharedFilePdfPagePosition(currentMatch, totalMatches)),
                style = T.s12,
                color = dp.ink2,
                maxLines = 1,
            )
            Box(
                Modifier
                    .size(28.dp)
                    .clip(CircleShape)
                    .background(dp.soft)
                    .scaleClickable(shape = CircleShape, minTouchSize = 36.dp, onClick = onPrev)
                    .semantics { contentDescription = copy(UiMessages.terminalUp()) },
                contentAlignment = Alignment.Center,
            ) {
                Ic(Lucide.ArrowUp, 14.dp, dp.ink2)
            }
            Box(
                Modifier
                    .size(28.dp)
                    .clip(CircleShape)
                    .background(dp.soft)
                    .scaleClickable(shape = CircleShape, minTouchSize = 36.dp, onClick = onNext)
                    .semantics { contentDescription = copy(UiMessages.terminalDown()) },
                contentAlignment = Alignment.Center,
            ) {
                Ic(Lucide.ArrowDown, 14.dp, dp.ink2)
            }
        }
        Box(
            Modifier
                .size(28.dp)
                .clip(CircleShape)
                .background(dp.soft)
                .scaleClickable(shape = CircleShape, minTouchSize = 36.dp, onClick = onClose)
                .semantics { contentDescription = copy(UiMessages.commonClose()) },
            contentAlignment = Alignment.Center,
        ) {
            Ic(Lucide.X, 14.dp, dp.ink2)
        }
    }
}

/**
 * The reader's own thin sideways bar at the foot of the viewport, in the platform's own colours
 * and shape: the track is inset at both ends as the design has it, and the thumb is the part of
 * the wider capture that is in sight, at the pan's own position. [offset] is read when it draws,
 * not when it composes, so a pan does not recompose the reader.
 */
@Composable
private fun ReaderScrollbar(offset: () -> Float, viewportPx: Int, extentPx: Int, modifier: Modifier = Modifier) {
    val dp = pal.darkTokens
    val trackPx = (viewportPx - with(LocalDensity.current) { SCROLLBAR_LEFT.dp.roundToPx() + SCROLLBAR_RIGHT.dp.roundToPx() }).coerceAtLeast(1)
    Box(
        modifier.padding(start = SCROLLBAR_LEFT.dp, end = SCROLLBAR_RIGHT.dp, bottom = 4.dp)
            .fillMaxWidth()
            .height(3.dp)
            .clip(RoundedCornerShape(2.dp))
            .drawBehind {
                val (thumbLeft, thumbWidth) = scrollThumb(offset().roundToInt(), viewportPx, extentPx, trackPx)
                drawRect(dp.hair)
                drawRect(dp.ink3, topLeft = Offset(thumbLeft, 0f), size = Size(thumbWidth, size.height))
            },
    )
}

/** The reader's bar insets, as the design draws them: clear on the left, clear of the pill on the right. */
private const val SCROLLBAR_LEFT = 12
private const val SCROLLBAR_RIGHT = 120

/** The running sideways fling, so a new touch can take the pan back over. */
private class Fling {
    var job: Job? = null
}

/**
 * Carries a sideways pan on with the finger's momentum, losing speed to friction and stopping at
 * the ends of the grid. The offset moves opposite the finger, so the fling runs opposite its x
 * velocity.
 */
private suspend fun flingPan(offset: MutableFloatState, velocityX: Float, maxOffset: () -> Float) {
    var velocity = -velocityX
    if (abs(velocity) < FLING_STOP_VELOCITY) return
    var last = withFrameNanos { it }
    while (abs(velocity) > FLING_STOP_VELOCITY) {
        val now = withFrameNanos { it }
        val dt = ((now - last) / 1_000_000_000f).coerceIn(0f, 0.05f)
        last = now
        val (next, remaining) = flingStep(offset.floatValue, velocity, dt, maxOffset())
        offset.floatValue = next
        velocity = remaining
    }
}

/** Below this speed the fling has stopped; a slower flick is just a drag that ended. */
private const val FLING_STOP_VELOCITY = 50f

/** How fast a fling loses speed, per second: its velocity e-folds in about a sixth of one. */
private const val FLING_FRICTION = 6f

/** The grey line at the top of the reader's content, with a retry after a failure. */
@Composable
internal fun HistoryStatusLine(
    history: TerminalHistoryState,
    onRetry: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val statusText = history.statusText?.takeIf { it.isCoreTextNotEmpty() } ?: return
    val copy = uiText()
    val dp = pal.darkTokens
    Row(modifier.padding(start = 12.dp, end = 12.dp, top = 6.dp, bottom = 10.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(uiText(statusText), style = T.s12, color = dp.ink2, softWrap = false, maxLines = 1)
        if (history.canRetry) Text(
            copy(UiMessages.commonRetry()), style = T.s12b, color = dp.link,
            modifier = Modifier.clickable(onClick = onRetry).padding(start = 8.dp, top = 12.dp, bottom = 12.dp),
        )
    }
}

/** The floating way back to the live screen; it says when output has arrived since. */
@Composable
internal fun HistoryPill(newOutput: Boolean, onLeave: () -> Unit, modifier: Modifier = Modifier) {
    val copy = uiText()
    val p = pal
    val dp = p.darkTokens
    Row(
        modifier
            .glass(p, Radii.Pill, dark = true)
            .scaleClickable(shape = Radii.Pill, minTouchSize = 44.dp, onClick = onLeave)
            .padding(horizontal = 15.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (newOutput) {
            Box(Modifier.size(7.dp).clip(CircleShape).background(dp.link))
            Spacer(Modifier.width(6.dp))
            Ic(Lucide.ArrowDown, 15.dp, dp.ink)
            Spacer(Modifier.width(5.dp))
            Text(copy(UiMessages.terminalFresh()), style = pillText, color = dp.ink, maxLines = 1)
        } else {
            Ic(Lucide.ArrowDown, 15.dp, dp.ink)
            Spacer(Modifier.width(6.dp))
            Text(copy(UiMessages.terminalLive()), style = pillText, color = dp.ink, maxLines = 1)
        }
    }
}

private val pillText = ts(13.sp, FontWeight.SemiBold)

/**
 * Leaves reading when the scroll goes past the newest line, which is what a wheel down or a
 * drag up along the bottom edge is: the reverse list has nothing to take it, so the whole
 * delta is left to us and one line's worth of it is enough. Only a vertical gesture counts: while
 * the reader is panning sideways it must never leave reading.
 */
@Composable
private fun leaveAtBottom(list: LazyListState, lineHeightPx: Int, panning: MutableState<Boolean>, onLeave: () -> Unit): NestedScrollConnection {
    val leave = rememberUpdatedState(onLeave)
    val threshold = lineHeightPx.coerceAtLeast(1).toFloat()
    val past = remember { Past() }
    return remember(list, threshold) {
        object : NestedScrollConnection {
            override fun onPostScroll(consumed: Offset, available: Offset, source: NestedScrollSource): Offset {
                if (available.y < 0f && !list.canScrollBackward && !panning.value) {
                    past.pixels += available.y
                    if (-past.pixels >= threshold) leave.value()
                } else {
                    past.pixels = 0f
                }
                return Offset.Zero
            }
        }
    }
}

/** How far past the newest line the reader was scrolled with nothing left to scroll. */
private class Past {
    var pixels = 0f
}

/** A line as styled runs using clientcore's unified cell widths (no shell width table). */
private fun sgrText(
    line: List<TerminalHistoryRun>,
    paint: Paint,
    cellWidth: Float,
    fontPx: Int,
    palette: IntArray,
    hitRanges: List<Pair<IntRange, Boolean>> = emptyList(),
    hitBg: Color = Color.Unspecified,
    activeHitBg: Color = Color.Unspecified,
): AnnotatedString =
    buildAnnotatedString {
        fun appendAdjusted(piece: String, targetCells: Int) {
            val extra = targetCells * cellWidth - paint.measureText(piece)
            if (fontPx > 0 && cellWidth > 0f && abs(extra) > HALF_PIXEL) {
                withStyle(SpanStyle(letterSpacing = (extra / fontPx).em)) { append(piece) }
            } else {
                append(piece)
            }
        }
        for (run in line) withStyle(styleOf(run, palette)) {
            val text = run.text
            when (run.width) {
                TerminalRunWidth.TERMINAL_RUN_WIDTH_WIDE -> {
                    var i = 0
                    while (i < text.length) {
                        val chars = Character.charCount(text.codePointAt(i))
                        appendAdjusted(text.substring(i, i + chars), 2)
                        i += chars
                    }
                }
                TerminalRunWidth.TERMINAL_RUN_WIDTH_CLUSTER_NARROW -> appendAdjusted(text, 1)
                TerminalRunWidth.TERMINAL_RUN_WIDTH_CLUSTER_WIDE -> appendAdjusted(text, 2)
                TerminalRunWidth.TERMINAL_RUN_WIDTH_ZERO -> appendAdjusted(text, 0)
                else -> {
                    if (text.all { it.code < 0x80 }) {
                        append(text)
                    } else {
                        var i = 0
                        while (i < text.length) {
                            val chars = Character.charCount(text.codePointAt(i))
                            appendAdjusted(text.substring(i, i + chars), 1)
                            i += chars
                        }
                    }
                }
            }
        }
        for ((range, isActive) in hitRanges) {
            val s = range.first.coerceIn(0, length)
            val e = (range.last + 1).coerceIn(s, length)
            if (e > s) {
                addStyle(
                    SpanStyle(
                        background = if (isActive) activeHitBg else hitBg,
                        color = if (isActive) Color.White else Color.Unspecified,
                    ),
                    s,
                    e,
                )
            }
        }
    }

private const val HALF_PIXEL = 0.5f

/** A run's style, with its colours and attributes resolved as the live renderer has them. */
private fun styleOf(run: TerminalHistoryRun, palette: IntArray): SpanStyle {
    val default = palette[TermStyle.COLOR_INDEX_BACKGROUND]
    var fg = color(run.fgKind, run.fgValue, palette[TermStyle.COLOR_INDEX_FOREGROUND], run.bold, palette)
    var bg = color(run.bgKind, run.bgValue, default, false, palette)
    if (run.inverse) {
        val swap = fg
        fg = bg
        bg = swap
    }
    if (run.dim) fg = Color(fg.red * 2f / 3f, fg.green * 2f / 3f, fg.blue * 2f / 3f, fg.alpha)
    return SpanStyle(
        color = fg,
        // The live terminal paints the default background as nothing, so the pane's own
        // colour stays behind the text.
        background = if (bg == Color(default)) Color.Unspecified else bg,
        fontWeight = if (run.bold) FontWeight.Bold else null,
        fontStyle = if (run.italic) FontStyle.Italic else null,
        textDecoration = if (run.underline) TextDecoration.Underline else null,
    )
}

/** The colour of a palette index or packed 0xRRGGBB truecolor value; DEFAULT is the terminal's own default. */
private fun color(kind: TerminalSgrColorKind, value: Int, fallback: Int, bold: Boolean, palette: IntArray): Color = when (kind) {
    TerminalSgrColorKind.TERMINAL_SGR_COLOR_KIND_RGB -> Color(0xff000000.toInt() or (value and 0xffffff))
    TerminalSgrColorKind.TERMINAL_SGR_COLOR_KIND_PALETTE -> {
        // Bold brightens the first eight colours, as the live renderer does.
        val index = if (bold && value < 8) value + 8 else value
        Color(if (index in palette.indices) palette[index] else fallback)
    }
    else -> Color(fallback)
}
