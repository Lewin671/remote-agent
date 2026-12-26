package io.github.lewin671.remoteagent.ui

import androidx.compose.animation.animateContentSize
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.collectIsDraggedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.layout.layout
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.SessionOpeningStage
import io.github.lewin671.remoteagent.core.proto.SessionPendingTrayView
import io.github.lewin671.remoteagent.core.proto.SessionTimelineItem
import io.github.lewin671.remoteagent.core.proto.SessionTimelineView
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import kotlinx.coroutines.launch

private const val TAIL_ERROR_KEY = "tail-error"

@Composable
internal fun ChatPane(
    sid: String,
    vm: SessionViewModel,
    modifier: Modifier,
    onTerminal: () -> Unit,
    onLoadEarlierWindow: (Boolean, Long) -> Unit,
    onScheduleRevealed: () -> Unit,
    onRetryHistory: () -> Unit = {},
    onToggleGroup: ((String) -> Unit)? = null,
) {
    val copy = uiText()
    val p = pal
    val nav = LocalNav.current
    val remote = LocalRemote.current
    val header = vm.header
    val tl = vm.timeline
    val list = rememberLazyListState()
    val followState = remember { Follow() }
    val unseen = remember { NewMessages() }
    val entrances = remember { RowEntrances() }

    val items = tl.itemsList
    val topBanner = if (tl.hasTopBanner()) tl.topBanner else null
    val showTopEarlierRow = tl.loadingEarlier || topBanner != null || (tl.canLoadEarlier && items.isNotEmpty())
    val canAutoLoadEarlier = tl.canAutoLoadEarlier

    val pending = if (vm.composer.trayVisible) vm.composer.pendingTray else SessionPendingTrayView.getDefaultInstance()
    val pendingKeys = remember(pending) {
        pending.groupsList.flatMap { g ->
            (if (g.hasTitle()) listOf(PENDING_RULE + g.kindValue) else emptyList()) + g.itemsList.map { PENDING_ROW + it.requestId }
        }
    }

    val timelineTracker = remember(sid) { TimelineScrollTracker() }
    SideEffect {
        if (timelineTracker.lastTimeline !== tl || timelineTracker.lastPending != pendingKeys) {
            val ids = items.map { it.id }
            val firstSeq = tl.windowFirstSeq
            val joined = timelineTracker.lastFirstSeq > 0L && firstSeq > 0L && firstSeq < timelineTracker.lastFirstSeq
            if (joined && timelineTracker.lastIds.isNotEmpty()) {
                val n = rowsInFront(timelineTracker.lastIds, ids)
                list.keepPlace(timelineTracker.lastIds, ids, n, headerCount = if (showTopEarlierRow) 1 else 0)
                unseen.joined(n)
            }
            entrances.rows(items, pendingKeys, joined)
            timelineTracker.lastPending = pendingKeys
            timelineTracker.lastTimeline = tl
            timelineTracker.lastIds = ids
            if (firstSeq > 0L) timelineTracker.lastFirstSeq = firstSeq
        }
    }

    val trayItems = pending.orderedItemsList
    var draftHasContent by remember(sid) { mutableStateOf(false) }
    var editConflictReqId by remember(sid) { mutableStateOf<String?>(null) }
    LaunchedEffect(editConflictReqId, trayItems) {
        val cid = editConflictReqId
        if (cid != null && trayItems.none { it.requestId == cid }) {
            editConflictReqId = null
        }
    }
    val scope = rememberCoroutineScope()
    val atBottom by remember { derivedStateOf { !list.canScrollForward } }
    val dragged by list.interactionSource.collectIsDraggedAsState()
    LaunchedEffect(dragged, atBottom) { followState.observe(dragged, atBottom) }
    val follow = followState.on
    val endIndex by rememberUpdatedState(items.size + pendingKeys.size + 5)
    val ime = WindowInsets.ime.getBottom(LocalDensity.current)

    LaunchedEffect(
        followState.sends,
        items.size,
        trayItems.size,
        ime,
        vm.dock.hasItem,
        vm.dock.kind,
        header.exited,
        header.computerOnline,
    ) {
        if (follow && (items.isNotEmpty() || trayItems.isNotEmpty())) list.scrollToItem(endIndex)
        if (follow) unseen.saw(items.size)
        if (follow && (items.isNotEmpty() || trayItems.isNotEmpty())) list.pinBottom({ endIndex }, { followState.on }, { list.moved() })
    }
    LaunchedEffect(list) {
        snapshotFlow { list.layoutInfo.totalItemsCount to list.layoutInfo.viewportEndOffset }.collect { (count, _) ->
            if (followState.on && !list.isScrollInProgress && list.canScrollForward && count > 0) {
                list.requestScrollToItem(count - 1, 1_000_000)
            }
        }
    }
    LaunchedEffect(atBottom) { if (atBottom) unseen.saw(items.size) }
    val away = farFromEnd(list)

    val canAutoLoadState = rememberUpdatedState(canAutoLoadEarlier)
    val itemCountState = rememberUpdatedState(items.size)
    val totalItemsState = rememberUpdatedState(tl.totalItems)
    val firstSeqState = rememberUpdatedState(tl.windowFirstSeq)
    val topRowCountState = rememberUpdatedState(if (showTopEarlierRow) 1 else 0)
    val onLoadEarlierState = rememberUpdatedState(onLoadEarlierWindow)
    var loadedTopKey by remember(sid) { mutableStateOf<AutoLoadTopKey?>(null) }

    LaunchedEffect(sid, list) {
        var settledCount = -1
        snapshotFlow {
            val info = list.layoutInfo
            val itemCount = itemCountState.value
            val firstMsgIndex = (list.firstVisibleItemIndex - topRowCountState.value).coerceAtLeast(0)
            AutoLoadTopSnapshot(
                hasLayout = info.visibleItemsInfo.isNotEmpty() && info.totalItemsCount >= itemCount,
                following = followState.on,
                canScrollForward = list.canScrollForward,
                nearTop = firstMsgIndex <= 2,
                canLoad = canAutoLoadState.value,
                key = AutoLoadTopKey(
                    itemCount = itemCount,
                    totalItems = totalItemsState.value,
                    firstSeq = firstSeqState.value,
                ),
            )
        }.collect { snap ->
            if (!snap.hasLayout) return@collect
            if (!snap.following || !snap.canScrollForward) {
                settledCount = snap.key.itemCount
            }
            if (settledCount == snap.key.itemCount && snap.nearTop && snap.canLoad && loadedTopKey != snap.key) {
                loadedTopKey = snap.key
                onLoadEarlierState.value(true, snap.key.firstSeq)
            }
        }
    }

    val anchorId = tl.anchorItemId
    LaunchedEffect(anchorId, items.size) {
        if (anchorId.isNotEmpty()) {
            val idx = items.indexOfFirst { it.id == anchorId }
            if (idx >= 0) {
                followState.observe(userDragging = true, atBottom = false)
                val offset = if (showTopEarlierRow) 1 else 0
                list.scrollToItem(idx + offset)
                onScheduleRevealed()
            }
        }
    }

    var shownHeight by remember { mutableIntStateOf(0) }
    val density = LocalDensity.current
    val dockMax = with(density) { maxOf(240.dp, (shownHeight * 0.6f).toDp()) }
    var typing by remember(sid) { mutableStateOf(false) }
    val dockLow = typing && with(density) { shownHeight.toDp() } < 430.dp

    Column(modifier.clipToBounds().onSizeChanged { shownHeight = it.height }) {
        val sharedItemsById = remember(tl.allSharedFilesList) {
            tl.allSharedFilesList.associateBy { it.fileId }
        }
        SharedFileHost(
            sessionId = sid,
            itemsById = sharedItemsById,
            modifier = Modifier.weight(1f),
        ) {
            Box(Modifier.fillMaxSize()) {
                val chatCtx = remember(sid, nav, onToggleGroup) {
                    ChatContext(
                        sid = sid,
                        onImage = { seq, i -> nav.image(sid, seq, i) },
                        onSession = { nav.session(it) },
                        onToggleGroup = onToggleGroup,
                    )
                }
                CompositionLocalProvider(LocalChat provides chatCtx) {
                    // On wide windows (720dp reading column), account for each row's
                    // `ChatSide` (`20dp`) padding so inner messages and bubbles span `720dp`, flush
                    // with the `720dp` dock and composer underneath.
                    val column = remember(density) { ColumnPadding(ChatMax + ChatSide * 2, density, top = 12.dp) }
                    LazyColumn(
                        state = list,
                        modifier = Modifier
                            .fillMaxSize()
                            .scrollEdgeFades(list)
                            .layout { measurable, constraints ->
                                column.width = constraints.maxWidth
                                val placeable = measurable.measure(constraints)
                                layout(placeable.width, placeable.height) { placeable.place(0, 0) }
                            },
                        contentPadding = column,
                    ) {
                        if (showTopEarlierRow) {
                            fun currentTopKey() = AutoLoadTopKey(
                                itemCount = items.size,
                                totalItems = tl.totalItems,
                                firstSeq = tl.windowFirstSeq,
                            )
                            item(key = "load-earlier") {
                                if (tl.loadingEarlier) {
                                    ChatNote(uiText(tl.loadingEarlierLabel))
                                } else if (topBanner != null) {
                                    Notice(
                                        uiText(topBanner.text),
                                        Modifier.padding(horizontal = ChatSide, vertical = 8.dp),
                                        NoticeTone.ERROR,
                                        action = if (topBanner.canRetry) uiText(topBanner.retryLabel) else null,
                                        onAction = if (topBanner.canRetry) {
                                            {
                                                loadedTopKey = currentTopKey()
                                                onRetryHistory()
                                            }
                                        } else null,
                                    )
                                } else {
                                    Box(
                                        Modifier
                                            .fillMaxWidth()
                                            .clickable {
                                                loadedTopKey = currentTopKey()
                                                onLoadEarlierWindow(false, 0L)
                                            }
                                            .heightIn(min = 44.dp),
                                        contentAlignment = Alignment.Center,
                                    ) {
                                        Text(uiText(tl.loadEarlierLabel), style = T.s13, color = p.link)
                                    }
                                }
                            }
                        }
                        when (tl.openingStage) {
                            SessionOpeningStage.SESSION_OPENING_STAGE_PLACEHOLDER -> item(key = "skeleton") { Skeleton() }
                            SessionOpeningStage.SESSION_OPENING_STAGE_SLOW -> item(key = "opening-slow") {
                                Notice(
                                    uiText(tl.openingSlowText),
                                    Modifier.padding(horizontal = ChatSide, vertical = 8.dp),
                                    NoticeTone.PLAIN,
                                    action = uiText(UiMessages.commonRetry()),
                                    onAction = onRetryHistory,
                                )
                            }
                            else -> Unit
                        }
                        itemsIndexed(items, key = { _, it -> it.id }) { i, item ->
                            val kind = remember(item.id) { entrances.take(item.id) }
                            Box(Modifier.entrance(kind)) {
                                TimelineItemView(
                                    item = item,
                                    receiptBefore = i > 0 && items[i - 1].kindCase == SessionTimelineItem.KindCase.NOTIFY_RECEIPT,
                                    receiptAfter = i + 1 < items.size && items[i + 1].kindCase == SessionTimelineItem.KindCase.NOTIFY_RECEIPT,
                                    onRestoreInput = { remote.putBackDraftInput(sid, it) },
                                    onTerminalPopup = if (header.capabilities.terminalAvailable) onTerminal else null,
                                )
                            }
                        }
                        if (tl.hasBottomBanner()) {
                            val banner = tl.bottomBanner
                            item(key = TAIL_ERROR_KEY) {
                                Notice(
                                    uiText(banner.text),
                                    Modifier.padding(horizontal = ChatSide, vertical = 8.dp),
                                    NoticeTone.ERROR,
                                    action = if (banner.canRetry) uiText(banner.retryLabel) else null,
                                    onAction = if (banner.canRetry) onRetryHistory else null,
                                )
                            }
                        }
                        pending.groupsList.forEach { group ->
                            if (group.hasTitle()) {
                                val key = PENDING_RULE + group.kindValue
                                item(key = key) {
                                    Box(Modifier.entrance(remember { entrances.take(key) })) {
                                        SepLine(
                                            uiText(group.title),
                                            action = if (group.canCancelAll) copy(UiMessages.queueCancelAll()) else "",
                                            enabled = !group.cancelAllDisabled,
                                        ) { remote.cancelAllPaused(sid) }
                                    }
                                }
                            }
                            items(group.itemsList, key = { PENDING_ROW + it.requestId }) { waiting ->
                                Box(Modifier.entrance(remember(waiting.requestId) { entrances.take(PENDING_ROW + waiting.requestId) })) {
                                    PendingBubble(
                                        waiting,
                                        onTerminal = if (header.exited || !header.capabilities.terminalAvailable) null else onTerminal,
                                        onCancel = { remote.cancelTrayItem(sid, it) },
                                        onIgnore = { remote.ignoreTrayItem(sid, it) },
                                        onPromote = { remote.promoteTrayItem(sid, it) },
                                        onEdit = {
                                            if (draftHasContent) editConflictReqId = it
                                            else remote.restoreTrayItem(sid, it, replaceDraft = false)
                                        },
                                        onRetry = { remote.retryTrayItem(sid, it) },
                                        onResume = { remote.resumeTrayItem(sid, it) },
                                    )
                                }
                            }
                        }
                        // The dock keeps this gap itself: over the keyboard it can reach the tabs.
                        if (!vm.dock.hasItem && !vm.dock.hasExternalResolution()) item(key = "end-spacer") { Spacer(Modifier.height(8.dp)) }
                    }
                }
                val fresh = unseen.count(items.size)
                val behind = !follow && (away || !atBottom && fresh > 0)
                // What it said stays while it leaves.
                var said by remember { mutableIntStateOf(0) }
                if (behind) said = fresh
                Reveal(
                    visible = behind,
                    // Its glass is 6 inside what can be touched.
                    modifier = Modifier.align(Alignment.BottomCenter).padding(bottom = 2.dp),
                    enter = Motion.appear(Motion.BASE, riseDp = Motion.BUBBLE_RISE_DP),
                    exit = Motion.vanish(Motion.BASE, shrink = false),
                ) {
                    ToLatest(said) { scope.launch { list.animateScrollToItem((list.layoutInfo.totalItemsCount - 1).coerceAtLeast(0)) } }
                }
            }
        }
        CompositionLocalProvider(LocalDockMax provides dockMax, LocalDockLow provides dockLow) {
            if (header.taskOwned) {
                Hint(copy(UiMessages.sessionReplyMoves()), Modifier.padding(horizontal = ChatSide), inset = 0.dp)
            }
            BottomArea(
                sid = sid,
                vm = vm,
                onTerminal = onTerminal,
                onPlan = { nav.plan(sid) },
                onQuestion = { qid -> nav.question(sid, qid) },
                onApproval = { aid -> nav.approval(sid, aid) },
                onSent = followState::sent,
                onFocus = { typing = it },
                onDraftHasContent = { draftHasContent = it },
                onEditLatest = {
                    val latest = trayItems.lastOrNull { it.canRestore && !it.restoreDisabled }
                    if (latest != null) {
                        remote.restoreTrayItem(sid, latest.requestId, replaceDraft = false)
                    }
                },
            )
        }
        val conflictId = editConflictReqId
        if (conflictId != null) {
            EditConflictDialog(
                onMerge = {
                    editConflictReqId = null
                    remote.restoreTrayItem(sid, conflictId, replaceDraft = false)
                },
                onReplace = {
                    editConflictReqId = null
                    remote.restoreTrayItem(sid, conflictId, replaceDraft = true)
                },
                onDismiss = { editConflictReqId = null },
            )
        }
    }
}

@Composable
private fun EditConflictDialog(
    onMerge: () -> Unit,
    onReplace: () -> Unit,
    onDismiss: () -> Unit,
) {
    val copy = uiText()
    DialogCard(onDismiss = onDismiss) {
        DialogWords(copy(UiMessages.queueEditConflictTitle()), copy(UiMessages.queueEditConflictBody()))
        Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            PillButton(copy(UiMessages.queueEditConflictMerge()), onMerge, Modifier.fillMaxWidth(), ButtonKind.INK)
            PillButton(copy(UiMessages.queueEditConflictReplace()), onReplace, Modifier.fillMaxWidth(), ButtonKind.SECONDARY)
            PillButton(copy(UiMessages.commonCancel()), onDismiss, Modifier.fillMaxWidth(), ButtonKind.SECONDARY)
        }
    }
}

@Composable
fun Skeleton() {
    val p = pal
    Column(Modifier.padding(horizontal = ChatSide, vertical = 8.dp)) {
        for (w in listOf(0.7f, 0.9f, 0.5f)) Box(
            Modifier.padding(vertical = 7.dp).fillMaxWidth(w).height(12.dp).clip(RoundedCornerShape(6.dp)).background(p.soft),
        )
    }
}

/** The way back to the end of the chat: how many rows came since, or with none only the arrow. */
@Composable
private fun ToLatest(fresh: Int, onClick: () -> Unit) {
    val p = pal
    val copy = uiText()
    val alone = copy(UiMessages.sessionLatest())
    Box(
        Modifier.scaleClickable(onClick = onClick).then(if (fresh > 0) Modifier else Modifier.semantics { contentDescription = alone }),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            Modifier
                .glass(p, Radii.Pill, solid = true)
                .animateContentSize(Motion.enter(Motion.BASE), Alignment.Center)
                .defaultMinSize(minWidth = 36.dp, minHeight = 36.dp)
                .padding(horizontal = if (fresh > 0) 14.dp else 0.dp),
            horizontalArrangement = Arrangement.Center,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (fresh > 0) {
                IconText(Lucide.ArrowDown, copy(UiMessages.sessionNewMessages(count = fresh)), p.ink, T.s13b)
            } else {
                Ic(Lucide.ArrowDown, 17.dp, p.ink)
            }
        }
    }
}

/**
 * Whether the end of the chat is further below the screen than a short glance up. A list knows only
 * the rows on the screen, so each row's height is kept, counted from the end, for when it is below it.
 */
@Composable
private fun farFromEnd(list: LazyListState): Boolean {
    val far = with(LocalDensity.current) { 240.dp.roundToPx() }
    var away by remember(list) { mutableStateOf(false) }
    LaunchedEffect(list, far) {
        val heights = HashMap<Int, Int>()
        snapshotFlow { list.layoutInfo }.collect { info ->
            val rows = info.visibleItemsInfo
            val last = rows.lastOrNull() ?: return@collect
            rows.forEach { heights[info.totalItemsCount - 1 - it.index] = it.size }
            var below = last.offset + last.size - info.viewportEndOffset
            var next = info.totalItemsCount - 2 - last.index
            while (next >= 0 && below < far) below += heights[next--] ?: far
            away = below >= far
        }
    }
    return away
}

class Follow {
    var on by mutableStateOf(true)
        private set
    var sends by mutableIntStateOf(0)
        private set

    fun observe(userDragging: Boolean, atBottom: Boolean) {
        if (atBottom) on = true else if (userDragging) on = false
    }

    fun sent() {
        on = true
        sends++
    }
}

class NewMessages {
    private var seen by mutableIntStateOf(0)
    fun saw(rows: Int) { seen = rows }
    fun joined(rows: Int) { seen += rows }
    fun count(rows: Int) = maxOf(0, rows - seen)
}

fun rowsInFront(before: List<String>, after: List<String>): Int {
    val at = HashMap<String, Int>(after.size * 2)
    after.forEachIndexed { i, key -> at[key] = i }
    var behind = 0
    for (i in before.indices.reversed()) {
        val j = at[before[i]] ?: continue
        behind = (after.size - 1 - j) - (before.size - 1 - i)
        break
    }
    return maxOf(0, after.size - before.size - maxOf(0, behind))
}

private class TimelineScrollTracker {
    var lastTimeline: SessionTimelineView? = null
    var lastPending: List<String> = emptyList()
    var lastIds: List<String> = emptyList()
    var lastFirstSeq: Long = 0L
}

private data class AutoLoadTopKey(
    val itemCount: Int,
    val totalItems: Int,
    val firstSeq: Long = 0L,
)

private data class AutoLoadTopSnapshot(
    val hasLayout: Boolean,
    val following: Boolean,
    val canScrollForward: Boolean,
    val nearTop: Boolean,
    val canLoad: Boolean,
    val key: AutoLoadTopKey,
)

fun LazyListState.keepPlace(
    before: List<Any>,
    after: List<Any>,
    joined: Int,
    headerCount: Int = 0,
) {
    val visible = layoutInfo.visibleItemsInfo
    for (item in visible) {
        val now = after.indexOf(item.key)
        if (now >= 0) {
            val targetIndex = headerCount + now
            // Negative when a vanishing header row sat above this item; LazyList honours
            // negative offsets, so the item keeps its on-screen position.
            val targetOffset = -item.offset
            if (targetIndex != firstVisibleItemIndex || targetOffset != firstVisibleItemScrollOffset) {
                requestScrollToItem(targetIndex, targetOffset)
            }
            return
        }
    }
    val index = firstVisibleItemIndex
    val key = visible.firstOrNull { it.index == index }?.key
    val was = if (key == null) -1 else before.indexOf(key)
    val now = if (was < 0) -1 else after.indexOf(key)
    val targetIndex = (index + if (now >= 0) now - was else joined).coerceAtLeast(0)
    if (targetIndex != index) {
        requestScrollToItem(targetIndex, firstVisibleItemScrollOffset)
    }
}

/** The padding that centres a column of at most [max] in a list [width] px wide, read as the list is measured. */
private class ColumnPadding(private val max: Dp, private val density: Density, private val top: Dp) : PaddingValues {
    var width by mutableIntStateOf(0)
    private val side: Dp get() = with(density) { ((width.toDp() - max) / 2).coerceAtLeast(0.dp) }
    override fun calculateLeftPadding(layoutDirection: LayoutDirection) = side
    override fun calculateRightPadding(layoutDirection: LayoutDirection) = side
    override fun calculateTopPadding() = top
    override fun calculateBottomPadding() = 0.dp
}
