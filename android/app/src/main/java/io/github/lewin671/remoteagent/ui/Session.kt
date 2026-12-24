package io.github.lewin671.remoteagent.ui

import android.content.Context
import android.content.res.Configuration
import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.Crossfade
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.collectIsDraggedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.layout.Layout
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.layout.layout
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Popup
import androidx.compose.ui.window.PopupProperties
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.draftScopeStorageKey
import io.github.lewin671.remoteagent.core.proto.AttachmentDraftView
import io.github.lewin671.remoteagent.core.proto.SessionCommandStatus
import io.github.lewin671.remoteagent.core.proto.SessionDisplayStatus
import io.github.lewin671.remoteagent.core.proto.SessionMenuItemKind
import io.github.lewin671.remoteagent.core.proto.SessionOpeningStage
import io.github.lewin671.remoteagent.core.proto.SessionSharedFileItem
import io.github.lewin671.remoteagent.core.proto.SessionSimpleCommandKind
import io.github.lewin671.remoteagent.core.proto.SessionTimelineItem
import io.github.lewin671.remoteagent.core.proto.SessionTimelineView
import io.github.lewin671.remoteagent.core.proto.SessionPendingTrayView
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import io.github.lewin671.remoteagent.core.proto.SessionWindowRequest
import io.github.lewin671.remoteagent.core.sessionDraftScope
import io.github.lewin671.remoteagent.proto.ApprovalMode
import io.github.lewin671.remoteagent.proto.SendMode
import io.github.lewin671.remoteagent.term.TerminalPane
import java.util.UUID
import kotlinx.coroutines.launch

/** Sessions whose terminal another page asked to show. */
private const val TAIL_ERROR_KEY = "tail-error"

object OpenTerminal {
    val requested = mutableStateMapOf<String, Boolean>()
}

@Composable
fun SessionScreen(sid: String, embedded: Boolean = false) {
    val copy = uiText()
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val p = pal
    val connView by remote.coreHost.connectionView.collectAsState()

    val pendingJump = ScheduleJump.requested[sid] ?: 0L
    var revealSeq by remember(sid) { mutableLongStateOf(pendingJump) }
    var expandedGroups by remember(sid) { mutableStateOf(emptyList<String>()) }
    LaunchedEffect(pendingJump) { if (pendingJump > 0L) revealSeq = pendingJump }
    val windowReq = remember(revealSeq, expandedGroups) {
        SessionWindowRequest.newBuilder().apply {
            if (revealSeq > 0L) this.revealSeq = revealSeq
            addAllExpandedGroupIds(expandedGroups)
        }.build()
    }
    val initialWindow = remember(sid) { windowReq }
    LaunchedEffect(remote, sid) { remote.openSession(sid) }
    val visibleOwnerId = remember { UUID.randomUUID().toString() }
    if (sid.isNotEmpty()) {
        DisposableEffect(remote, sid) {
            remote.setVisibleSession(visibleOwnerId, sid)
            onDispose { remote.setVisibleSession(visibleOwnerId, "") }
        }
    }
    LaunchedEffect(remote, sid, windowReq) { remote.updateSessionWindow(sid, windowReq) }

    val vm by remember(remote, sid, initialWindow) { remote.watchSession(sid, initialWindow) }
        .collectAsState(initial = remember(sid) { remote.currentSessionView(sid) ?: SessionViewModel.getDefaultInstance() })
    val header = vm.header

    LaunchedEffect(remote, sid, header.machineId) {
        remote.openDraft(sessionDraftScope(sid), header.machineId)
    }

    if (!header.found) {
        Column(
            Modifier.fillMaxSize().pageWall(WallKind.READ).windowInsetsPadding(WindowInsets.safeDrawing).padding(24.dp),
            verticalArrangement = Arrangement.Center,
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            when (header.absentStage) {
                SessionOpeningStage.SESSION_OPENING_STAGE_MISSING,
                SessionOpeningStage.SESSION_OPENING_STAGE_LOOKUP_FAILED -> {
                    Text(uiText(header.absentTitle), style = T.s17b, color = p.ink, textAlign = TextAlign.Center)
                    if (header.hasAbsentBody()) {
                        Text(uiText(header.absentBody), style = T.s15, color = p.ink2, textAlign = TextAlign.Center, modifier = Modifier.padding(top = 8.dp))
                    }
                    if (header.absentCanRetry) {
                        PillButton(uiText(UiMessages.commonRetry()), { remote.retrySessionLoad(sid) }, Modifier.padding(top = 16.dp), ButtonKind.INK)
                    }
                    TextLink(uiText(UiMessages.commonBack()), nav.back)
                }
                SessionOpeningStage.SESSION_OPENING_STAGE_PLACEHOLDER -> {
                    Spinner(p.ink2, size = 24.dp)
                    if (header.hasAbsentBody()) {
                        Text(uiText(header.absentBody), style = T.s15, color = p.ink2, textAlign = TextAlign.Center, modifier = Modifier.padding(top = 12.dp))
                    }
                }
                SessionOpeningStage.SESSION_OPENING_STAGE_SLOW -> {
                    Text(uiText(header.absentBody), style = T.s15, color = p.ink2, textAlign = TextAlign.Center)
                    PillButton(uiText(UiMessages.commonRetry()), { remote.retrySessionLoad(sid) }, Modifier.padding(top = 16.dp), ButtonKind.INK)
                    TextLink(uiText(UiMessages.commonBack()), nav.back)
                }
                else -> Unit
            }
        }
        return
    }

    val context = LocalContext.current
    val viewPrefs = remember(context) { context.getSharedPreferences("session-view", Context.MODE_PRIVATE) }
    var tab by rememberSaveable { mutableIntStateOf(viewPrefs.getInt("tab", 0)) }
    val wantTerminal = OpenTerminal.requested[sid] == true
    LaunchedEffect(wantTerminal) {
        if (wantTerminal) {
            tab = 1
            OpenTerminal.requested.remove(sid)
        }
    }

    val hasTerminal = header.capabilities.terminalAvailable
    val wide = wideWindow()
    val embeddedWide = wide && embedded
    val term = tab == 1 && hasTerminal
    val both = tab == 2 && wide && hasTerminal
    BackHandler { if (term) tab = 0 else nav.back() }
    val landscape = LocalConfiguration.current.orientation == Configuration.ORIENTATION_LANDSCAPE
    val imeOpen = WindowInsets.ime.getBottom(LocalDensity.current) > 0
    val compactTerminal = term && landscape && imeOpen
    val showBars = !compactTerminal && !typingInShortWindow()
    val selectTab: (Int) -> Unit = { next ->
        tab = next
        viewPrefs.edit().putInt("tab", next).apply()
    }
    val outerInsets = if (term && !wide) {
        WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal)
    } else {
        WindowInsets.safeDrawing
    }

    Column(
        Modifier
            .fillMaxSize()
            .pageWall(WallKind.READ)
            .windowInsetsPadding(outerInsets),
    ) {
        if (showBars) {
            SessionTopBar(
                sid = sid,
                vm = vm,
                embeddedWide = embeddedWide,
                term = term,
                wideTab = when {
                    both -> 1
                    term -> 2
                    else -> 0
                },
                hasTerminal = hasTerminal,
                onSelectWideSegment = { seg ->
                    selectTab(
                        when (seg) {
                            1 -> 2
                            2 -> 1
                            else -> 0
                        },
                    )
                },
            )
        }
        if (showBars && !embeddedWide) {
            val segments = if (wide) {
                listOf(copy(UiMessages.sessionChat()), copy(UiMessages.sessionSplit()), copy(UiMessages.sessionTerminal()))
            } else {
                listOf(copy(UiMessages.sessionChat()), copy(UiMessages.sessionTerminal()))
            }
            val selectedSeg = if (wide) {
                when {
                    both -> 1
                    term -> 2
                    else -> 0
                }
            } else if (term) 1 else 0
            val popupSeg = if (header.status == SessionDisplayStatus.SESSION_DISPLAY_STATUS_POPUP) {
                if (wide) 2 else 1
            } else -1
            Segmented(
                segments,
                selectedSeg,
                { seg ->
                    if (wide) {
                        selectTab(when (seg) { 1 -> 2; 2 -> 1; else -> 0 })
                    } else {
                        selectTab(seg)
                    }
                },
                Modifier
                    .align(Alignment.CenterHorizontally)
                    .padding(top = 8.dp)
                    .widthIn(min = 178.dp)
                    .width(IntrinsicSize.Max),
                enabled = { it == 0 || hasTerminal },
                dot = popupSeg,
            )
        }
        val stripMod = if (embeddedWide) {
            Modifier.widthIn(max = ChatMax).align(Alignment.CenterHorizontally).padding(start = 16.dp, end = 16.dp, top = 4.dp)
        } else {
            Modifier.padding(start = 16.dp, end = 16.dp, top = 8.dp)
        }
        ConnStrip(connView, stripMod)
        if (!term) SessionScheduleStrip(sid, stripMod)
        if (term) {
            val termMod = if (wide) {
                Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .padding(
                        start = 8.dp,
                        end = 8.dp,
                        top = if (compactTerminal) 4.dp else 0.dp,
                        bottom = if (compactTerminal) 0.dp else 8.dp,
                    )
                    .clip(Radii.R16)
                    .background(p.term)
            } else {
                Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .padding(top = if (compactTerminal) 0.dp else 10.dp)
                    .clip(if (compactTerminal) RoundedCornerShape(0.dp) else Radii.termPhone)
                    .background(p.term)
                    .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Bottom))
            }
            TerminalPane(
                remote,
                sid,
                modifier = termMod,
                compact = compactTerminal,
            )
        } else {
            Row(Modifier.weight(1f)) {
                Column(Modifier.weight(1f)) {
                    val tl = vm.timeline
                    if (tl.hasHistoryNotice()) ChatNote(uiText(tl.historyNotice))
                    ChatPane(
                        sid = sid,
                        vm = vm,
                        modifier = Modifier.weight(1f),
                        onTerminal = { selectTab(1) },
                        onLoadEarlierWindow = { auto, firstSeq -> remote.loadEarlierSessionHistory(sid, auto, firstSeq) },
                        onRetryHistory = { remote.retrySessionLoad(sid) },
                        onToggleGroup = { gid ->
                            expandedGroups = if (gid in expandedGroups) expandedGroups - gid else expandedGroups + gid
                        },
                        onScheduleRevealed = {
                            if (ScheduleJump.requested[sid] != null) ScheduleJump.requested.remove(sid)
                        },
                    )
                }
                if (both) TerminalPane(
                    remote,
                    sid,
                    modifier = Modifier
                        .widthIn(max = 552.dp)
                        .weight(1f)
                        .fillMaxHeight()
                        .padding(end = 8.dp, bottom = 8.dp)
                        .clip(Radii.R16)
                        .background(p.term),
                    compact = landscape && imeOpen,
                )
            }
        }
    }
}

@Composable
private fun WideSessionTitleStatusRow(
    title: String,
    status: String,
    mode: String,
    modeIsDanger: Boolean,
    showDirectBadge: Boolean,
    directLabel: String,
    directA11y: String,
    onToggleDirect: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val p = pal
    val sub = p.ink2
    val hasStatus = status.isNotEmpty()
    val hasSuffix = mode.isNotEmpty() || showDirectBadge

    Layout(
        modifier = modifier
            .testTag("wide-session-title-status-row")
            .then(
                if (showDirectBadge) {
                Modifier
                    .clickable(role = Role.Button, onClickLabel = directA11y, onClick = onToggleDirect)
                    .semantics { contentDescription = directA11y }
            } else {
                Modifier
            },
        ),
        content = {
            Text(
                title,
                style = T.s16b,
                color = p.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.testTag("wide-session-title"),
            )
            Box {
                if (hasStatus) {
                    Text(
                        status,
                        style = T.s13,
                        color = sub,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.testTag("wide-session-status"),
                    )
                }
            }
            Box {
                if (hasStatus && hasSuffix) {
                    Text(" · ", style = T.s13, color = sub, maxLines = 1, softWrap = false)
                }
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                if (mode.isNotEmpty()) {
                    Text(
                        mode,
                        style = T.s13,
                        color = if (modeIsDanger) p.red else sub,
                        maxLines = 1,
                        softWrap = false,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.testTag("wide-session-mode"),
                    )
                }
                if (showDirectBadge) {
                    if (mode.isNotEmpty()) Text(" · ", style = T.s13, color = sub, maxLines = 1, softWrap = false)
                    Ic(Lucide.Zap, 13.dp, sub)
                    Spacer(Modifier.width(3.dp))
                    Text(directLabel, style = T.s13, color = sub, maxLines = 1, softWrap = false)
                }
            }
        },
    ) { measurables, constraints ->
        val totalW = if (constraints.hasBoundedWidth) constraints.maxWidth else 10_000
        val loose = constraints.copy(minWidth = 0, minHeight = 0)
        val gapPx = 10.dp.roundToPx()
        val halfW = totalW / 2

        val naturalTitleW = measurables[0].maxIntrinsicWidth(constraints.maxHeight).coerceAtMost(totalW)
        val minReservedTitleW = minOf(naturalTitleW, halfW)
        val rightBudget = if (hasStatus || hasSuffix) {
            (totalW - minReservedTitleW - gapPx).coerceAtLeast(0)
        } else {
            0
        }

        val suffixPlaceable = measurables[3].measure(loose.copy(maxWidth = rightBudget))
        val remainingForStatusAndSep = (rightBudget - suffixPlaceable.width).coerceAtLeast(0)
        val sepNaturalW = if (hasStatus && hasSuffix) measurables[2].maxIntrinsicWidth(constraints.maxHeight) else 0
        val showStatusAndSep = hasStatus && remainingForStatusAndSep > sepNaturalW
        val sepPlaceable = measurables[2].measure(
            loose.copy(maxWidth = if (showStatusAndSep) sepNaturalW else 0),
        )
        val statusBudget = if (showStatusAndSep) (remainingForStatusAndSep - sepPlaceable.width).coerceAtLeast(0) else 0
        val statusPlaceable = measurables[1].measure(loose.copy(maxWidth = statusBudget))
        val actualRightW = statusPlaceable.width + sepPlaceable.width + suffixPlaceable.width

        val titleMaxW = if (actualRightW > 0) {
            (totalW - actualRightW - gapPx).coerceAtLeast(minReservedTitleW)
        } else {
            totalW
        }
        val titlePlaceable = measurables[0].measure(loose.copy(maxWidth = titleMaxW))

        val rowHeight = maxOf(
            constraints.minHeight,
            titlePlaceable.height,
            statusPlaceable.height,
            sepPlaceable.height,
            suffixPlaceable.height,
        )
        layout(totalW, rowHeight) {
            titlePlaceable.placeRelative(0, (rowHeight - titlePlaceable.height) / 2)
            if (actualRightW > 0) {
                var x = titlePlaceable.width + gapPx
                if (statusPlaceable.width > 0) {
                    statusPlaceable.placeRelative(x, (rowHeight - statusPlaceable.height) / 2)
                    x += statusPlaceable.width
                }
                if (sepPlaceable.width > 0) {
                    sepPlaceable.placeRelative(x, (rowHeight - sepPlaceable.height) / 2)
                    x += sepPlaceable.width
                }
                suffixPlaceable.placeRelative(x, (rowHeight - suffixPlaceable.height) / 2)
            }
        }
    }
}

@Composable
internal fun SessionTopBar(
    sid: String,
    vm: SessionViewModel,
    embeddedWide: Boolean = false,
    term: Boolean = false,
    wideTab: Int = 0,
    hasTerminal: Boolean = false,
    onSelectWideSegment: (Int) -> Unit = {},
) {
    val copy = uiText()
    val p = pal
    val nav = LocalNav.current
    val remote = LocalRemote.current
    val header = vm.header
    val actions = vm.actions

    var menu by remember(sid) { mutableStateOf(false) }
    var confirmStop by remember(sid) { mutableStateOf(false) }
    var rename by remember(sid) { mutableStateOf(false) }
    var sheet by remember(sid) { mutableStateOf(0) } // 1 mode, 2 model, 3 project settings, 4 a scheduled message

    val forkSlot = actions.fork
    var lastForkSucceededSeq by remember(sid) { mutableLongStateOf(forkSlot.succeededSeq) }
    LaunchedEffect(forkSlot.succeededSeq) {
        if (forkSlot.succeededSeq > lastForkSucceededSeq) {
            menu = false
        }
        lastForkSucceededSeq = forkSlot.succeededSeq
    }
    val high = header.hasContext && header.highContextWarning
    val statusStr = uiText(header.statusText)
    val modeStr = if (header.exited || !header.hasApprovalModeLabel()) "" else uiText(header.approvalModeLabel)
    val subtitleText = listOf(statusStr, modeStr).filter { it.isNotEmpty() }.joinToString(" · ")
    val rich = if (!header.exited && header.approvalMode == ApprovalMode.APPROVAL_MODE_FULL_ACCESS && modeStr.isNotEmpty()) {
        buildAnnotatedString {
            append("$statusStr · ")
            pushStyle(SpanStyle(color = p.red))
            append(modeStr)
            pop()
        }
    } else null

    val taskOwned = header.taskOwned
    BackHandler(enabled = taskOwned && !term) { nav.leaveRun(header.machineId, header.scheduledTaskId) }
    val back = { if (taskOwned) nav.leaveRun(header.machineId, header.scheduledTaskId) else nav.back() }

    val chip = if (header.hasDirectChip()) header.directChip else null
    val canKeepDirect = chip?.canKeepPopoverOpen == true
    val directActive = chip?.active == true
    var directOpen by remember(sid) { mutableStateOf(false) }
    LaunchedEffect(canKeepDirect) {
        if (!canKeepDirect) directOpen = false
    }
    val showDirectBadge = chip?.visible == true || directOpen
    val computer = uiText(header.computerName)

    Box(Modifier.fillMaxWidth()) {
        if (embeddedWide) {
            Row(
                Modifier
                    .fillMaxWidth()
                    .heightIn(min = 58.dp)
                    .padding(start = 26.dp, end = 16.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                WideSessionTitleStatusRow(
                    title = uiText(header.title),
                    status = statusStr,
                    mode = modeStr,
                    modeIsDanger = !header.exited && header.approvalMode == ApprovalMode.APPROVAL_MODE_FULL_ACCESS,
                    showDirectBadge = showDirectBadge,
                    directLabel = chip?.let { uiText(it.labelText) }.orEmpty(),
                    directA11y = copy(UiMessages.transportPopoverA11Y()),
                    onToggleDirect = { directOpen = !directOpen },
                    modifier = Modifier.weight(1f).heightIn(min = 44.dp),
                )
                Segmented(
                    listOf(copy(UiMessages.sessionChat()), copy(UiMessages.sessionSplit()), copy(UiMessages.sessionTerminal())),
                    wideTab,
                    onSelectWideSegment,
                    enabled = { it == 0 || hasTerminal },
                    dot = if (header.status == SessionDisplayStatus.SESSION_DISPLAY_STATUS_POPUP) 2 else -1,
                    equalWidth = false,
                    compact = true,
                )
                GlassButton(Lucide.Ellipsis, copy(UiMessages.commonAndroidMore()), { menu = true }, dot = high, compact = true)
            }
        } else {
            Row(
                Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                GlassButton(Lucide.ChevronLeft, uiText(UiMessages.commonBack()), back)
                Column(
                    Modifier.weight(1f)
                        .heightIn(min = 48.dp)
                        .then(
                            if (showDirectBadge) {
                                Modifier
                                    .clickable(role = Role.Button, onClickLabel = copy(UiMessages.transportPopoverA11Y())) {
                                        directOpen = !directOpen
                                    }
                                    .semantics { contentDescription = copy(UiMessages.transportPopoverA11Y()) }
                            } else Modifier,
                        ),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.Center,
                ) {
                    Text(uiText(header.title), style = T.s17b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        val sub = p.ink2
                        if (rich != null) Text(rich, style = T.s13, color = sub, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
                        else Text(subtitleText, style = T.s13, color = sub, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
                        AnimatedVisibility(
                            visible = showDirectBadge,
                            enter = fadeIn(tween(200)),
                            exit = fadeOut(tween(160)),
                        ) {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text(" · ", style = T.s13, color = sub)
                                Ic(Lucide.Zap, 12.dp, sub)
                                Spacer(Modifier.width(3.dp))
                                Text(chip?.let { uiText(it.labelText) }.orEmpty(), style = T.s13, color = sub, maxLines = 1)
                            }
                        }
                    }
                }
                GlassButton(Lucide.Ellipsis, copy(UiMessages.commonAndroidMore()), { menu = true }, dot = high)
            }
        }
        if (directOpen && chip != null) {
            Popup(
                alignment = if (embeddedWide) Alignment.TopStart else Alignment.TopCenter,
                onDismissRequest = { directOpen = false },
                properties = PopupProperties(focusable = true, dismissOnBackPress = true, dismissOnClickOutside = true),
            ) {
                val popShape = if (wideWindow()) Radii.R14 else Radii.R26
                PopMenuRoom({ directOpen = false }, Modifier.padding(top = 58.dp, start = 20.dp, end = 20.dp)) { Column(
                    Modifier
                        .widthIn(max = 332.dp)
                        .fillMaxWidth()
                        .floating(p, popShape)
                        .clip(popShape)
                        .background(p.pop)
                        .rim(p.dark, popShape)
                        .padding(start = 16.dp, end = 16.dp, top = 14.dp, bottom = 6.dp),
                ) {
                    Crossfade(
                        targetState = directActive,
                        animationSpec = tween(if (Motion.reduced) 100 else 200),
                    ) { isDirect ->
                        Column {
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                StatusMark(if (isDirect) MarkKind.ONLINE else MarkKind.OFF, color = if (isDirect) p.green else p.faint)
                                Text(uiText(chip.popoverTitle), style = T.s15b.digits(), color = p.ink, maxLines = 2, overflow = TextOverflow.Ellipsis)
                            }
                            Text(
                                uiText(chip.popoverBody),
                                style = T.s13,
                                color = p.ink2,
                                modifier = Modifier.padding(top = 6.dp),
                            )
                        }
                    }
                    Row(
                        Modifier.fillMaxWidth().padding(top = 10.dp).topLine(p.hair).heightIn(min = 48.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Text(uiText(chip.popoverFoot), style = T.s13, color = p.ink2, modifier = Modifier.weight(1f, fill = false))
                        TextAction(
                            copy(UiMessages.transportPopoverSettings()),
                            onClick = {
                                directOpen = false
                                nav.deviceConnection(header.machineId)
                            },
                            arrow = true,
                        )
                    }
                } }
            }
        }
    }

    if (menu) {
        val menuTitle = listOf(header.agentName, uiText(header.projectName)).filter { it.isNotEmpty() }.joinToString(" · ")
        val menuPlace = listOf(if (header.multipleMachines) computer else "", header.shortPath.ifEmpty { header.cwd })
            .filter { it.isNotEmpty() }.joinToString(" · ")

        val menuGroups = (0..2).map { grp ->
            actions.menuItemsList
                .filter { it.group == grp }
                .map { item ->
                    SheetAction(
                        uiText(item.label),
                        // A setting without a value to show still has an arrow; what acts at once has none.
                        value = uiText(item.valueText).takeIf {
                            it.isNotEmpty() || item.kind == SessionMenuItemKind.SESSION_MENU_ITEM_KIND_MODEL || item.kind == SessionMenuItemKind.SESSION_MENU_ITEM_KIND_PROJECT_SETTINGS
                        },
                        danger = item.danger,
                        warn = item.warn,
                        enabled = item.enabled,
                        busy = item.busy,
                        keepOpen = item.keepMenuOpen,
                        note = uiText(item.noteText),
                        noteError = item.noteError,
                    ) {
                        when (item.kind) {
                            SessionMenuItemKind.SESSION_MENU_ITEM_KIND_MODE -> sheet = 1
                            SessionMenuItemKind.SESSION_MENU_ITEM_KIND_MODEL,
                            SessionMenuItemKind.SESSION_MENU_ITEM_KIND_CONTEXT -> sheet = 2
                            SessionMenuItemKind.SESSION_MENU_ITEM_KIND_PROJECT_SETTINGS -> sheet = 3
                            SessionMenuItemKind.SESSION_MENU_ITEM_KIND_RENAME -> rename = true
                            SessionMenuItemKind.SESSION_MENU_ITEM_KIND_FORK ->
                                remote.sessionSimpleCommand(sid, SessionSimpleCommandKind.SESSION_SIMPLE_COMMAND_KIND_FORK)
                            SessionMenuItemKind.SESSION_MENU_ITEM_KIND_ABANDON_FORK -> {
                                if (forkSlot.slotKey.isNotEmpty()) remote.abandonSessionCommand(sid, forkSlot.slotKey)
                            }
                            SessionMenuItemKind.SESSION_MENU_ITEM_KIND_SCHEDULE -> sheet = 4
                            SessionMenuItemKind.SESSION_MENU_ITEM_KIND_INTERRUPT ->
                                remote.sessionSimpleCommand(sid, SessionSimpleCommandKind.SESSION_SIMPLE_COMMAND_KIND_INTERRUPT)
                            SessionMenuItemKind.SESSION_MENU_ITEM_KIND_END_SESSION -> confirmStop = true
                            else -> {}
                        }
                    }
                }
        }.filter { it.isNotEmpty() }

        ActionSheet(
            info = {
                SheetInfo(
                    menuTitle,
                    menuPlace,
                    lead = { AgentMarkLead(header.agent, T.s17b, p.ink) },
                )
            },
            groups = menuGroups,
            onDismiss = { menu = false },
        )
    }

    if (rename) RenameDialog(sid, vm, onClose = { rename = false })
    when (sheet) {
        1 -> ModeSheet(sid, vm, onClose = { sheet = 0 })
        2 -> ModelSheet(
            sid,
            vm,
            onClose = { sheet = 0 },
            onOpenUsage = {
                val ag = header.agent
                nav.openUsage(header.machineId, ag, header.model)
            },
        )
        3 -> header.projectKey.takeIf { it.isNotEmpty() }?.let { key ->
            CoreProjectSettingsSheet(projectKey = key, onClose = { sheet = 0 })
        }
        4 -> NewScheduleScreen(sid, onClose = { sheet = 0 })
    }

    val endSlot = actions.end
    if (endSlot.hasErrorText()) {
        Text(uiText(endSlot.errorText), Modifier.padding(horizontal = 20.dp), color = p.red, style = T.s12)
    }
    if (confirmStop) {
        Alert(
            copy(UiMessages.sessionEndTitle()),
            uiText(actions.endConfirmNote),
            copy(UiMessages.sessionEnd()),
            danger = true,
            onDismiss = { confirmStop = false },
        ) {
            confirmStop = false
            remote.sessionSimpleCommand(sid, SessionSimpleCommandKind.SESSION_SIMPLE_COMMAND_KIND_STOP)
        }
    }
}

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
private fun BottomArea(
    sid: String,
    vm: SessionViewModel,
    onTerminal: () -> Unit,
    onPlan: () -> Unit,
    onQuestion: (String) -> Unit,
    onApproval: (String) -> Unit,
    onSent: () -> Unit,
    onFocus: (Boolean) -> Unit,
    onDraftHasContent: (Boolean) -> Unit = {},
    onEditLatest: () -> Unit = {},
) {
    val p = pal
    val remote = LocalRemote.current

    if (vm.bottomCard.visible) {
        val card = vm.bottomCard
        val err = if (card.hasErrorText()) uiText(card.errorText) else ""
        EndCard(
            uiText(card.title),
            if (card.hasBody()) uiText(card.body) else "",
            running = card.running,
        ) {
            if (card.showResumeAction) {
                PillButton(
                    uiText(card.resumeLabel),
                    { remote.sessionSimpleCommand(sid, SessionSimpleCommandKind.SESSION_SIMPLE_COMMAND_KIND_RESUME) },
                    Modifier.fillMaxWidth().padding(top = 14.dp),
                    if (card.resumePrimary) ButtonKind.INK else ButtonKind.SECONDARY,
                )
            }
            if (err.isNotEmpty()) {
                Text(err, color = p.red, style = T.s13, modifier = Modifier.padding(top = 8.dp))
            }
        }
        return
    }

    var dockDenying by remember(sid) { mutableStateOf(false) }
    var dockOpen by remember(sid) { mutableStateOf(false) }
    val showDock = vm.dock.hasItem || vm.dock.hasExternalResolution()

    Reveal(
        visible = showDock || dockDenying,
        enter = Motion.appear(Motion.BASE, riseDp = Motion.DOCK_RISE_DP, grow = true),
        exit = Motion.vanish(Motion.BASE),
    ) {
        SessionDock(
            vm,
            onTerminal = onTerminal,
            onPlan = onPlan,
            onQuestion = onQuestion,
            onApproval = onApproval,
            onDenyingChange = { dockDenying = it },
            onOpenChange = { dockOpen = it },
        )
    }

    // The box goes while the card's own takes its place, and does not say that it lost the focus.
    LaunchedEffect(dockDenying) { if (dockDenying) onFocus(false) }
    if (!dockDenying) {
        Composer(
            sid = sid,
            vm = vm,
            onSent = onSent,
            onFocus = onFocus,
            onDraftHasContent = onDraftHasContent,
            onEditLatest = onEditLatest,
            demoted = showDock && dockOpen,
        )
    }
}

@Composable
private fun EndCard(
    title: String,
    text: String,
    running: Boolean = false,
    actions: @Composable () -> Unit,
) {
    val p = pal
    val wide = wideWindow()
    val shape = if (wide) Radii.R22 else Radii.R28
    Box(Modifier.fillMaxWidth().padding(horizontal = if (wide) 16.dp else 12.dp), contentAlignment = Alignment.TopCenter) {
        Column(
            Modifier.widthIn(max = ChatMax).fillMaxWidth()
                .padding(top = 6.dp, bottom = 12.dp)
                .floating(p, shape)
                .clip(shape)
                .background(p.dock)
                .rim(p.dark, shape)
                .padding(if (wide) 12.dp else 14.dp),
        ) {
            // The card's 24 less a 12 margin is the button's 12; the words sit 16 in.
            Row(Modifier.padding(start = 4.dp, end = 4.dp, top = 6.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (running) Spinner(p.ink2, size = 15.dp) else StatusMark(MarkKind.OFF)
                Text(title, style = T.s17b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            if (text.isNotEmpty()) Text(text, style = T.s15, color = p.ink2, modifier = Modifier.padding(start = 4.dp, end = 4.dp, top = 6.dp))
            actions()
        }
    }
}

@Composable
internal fun Composer(
    sid: String,
    vm: SessionViewModel,
    onSent: () -> Unit,
    onFocus: (Boolean) -> Unit,
    onDraftHasContent: (Boolean) -> Unit = {},
    onEditLatest: () -> Unit = {},
    demoted: Boolean = false,
) {
    val copy = uiText()
    val p = pal
    val remote = LocalRemote.current
    val view = LocalView.current
    val header = vm.header
    val composer = vm.composer
    val scope = remember(sid) { sessionDraftScope(sid) }
    val scopeKey = remember(scope) { draftScopeStorageKey(scope) }
    val fallbackDraft = if (composer.hasDraft()) composer.draft else AttachmentDraftView.getDefaultInstance()
    val watchedDraft by remember(remote, scopeKey) {
        remote.coreHost.watchAttachmentDraft(scope)
    }.collectAsState(initial = fallbackDraft)
    val draft = if (watchedDraft != AttachmentDraftView.getDefaultInstance() || !composer.hasDraft()) {
        watchedDraft
    } else {
        fallbackDraft
    }

    val (text, onText) = rememberDraftTextState(scopeKey, draft.text, draft.textRevision) { next ->
        remote.setDraftText(scope, next)
    }
    val composerFocus = remember(sid) { FocusRequester() }
    LaunchedEffect(remote, sid) {
        remote.restoreComposerEvents(sid).collect {
            runCatching { composerFocus.requestFocus() }
        }
    }
    val pick = rememberImagePicker(draft, scope, remote)
    val docPicker = rememberDocumentPicker(draft, scope, remote, supportsFiles = header.capabilities.supportsFiles)

    fun send(requestedMode: SendMode? = null) {
        val mode = requestedMode ?: composer.defaultSendMode
        if (!composer.canSend) return
        Motion.tap(view)
        remote.sendDraftSession(sid, mode)
        onSent()
    }

    val placeholder = uiText(composer.placeholder)
    val hasDraftContent = text.isNotBlank() || draft.itemsCount > 0 || draft.hasPendingPicks
    SideEffect { onDraftHasContent(hasDraftContent) }

    val altMode = composer.alternateSendMode
    val hasAltMode = altMode != SendMode.SEND_MODE_UNSPECIFIED
    val altLabel = if (altMode == SendMode.SEND_MODE_STEER) {
        copy(UiMessages.composerAltSteer())
    } else {
        copy(UiMessages.composerAltQueue())
    }
    val waitNote = if (composer.imagesWaitIdle && composer.hasImagesWaitIdleText()) {
        uiText(composer.imagesWaitIdleText)
    } else {
        ""
    }

    ComposeBox(
        text = text,
        onText = onText,
        placeholder = placeholder,
        canSend = composer.canSend,
        onSend = { send() },
        onPlus = pick,
        onPlusBlocked = if (!draft.restoring) ({ showAttachmentBlockedNotice(draft, scope, remote, copy = copy) }) else null,
        onFile = docPicker,
        fileMetadataNotice = uiText(draft.fileMetadataNotice),
        plusEnabled = draft.canAttach,
        focusRequester = composerFocus,
        waitNote = waitNote,
        onAlternateSend = if (hasAltMode) ({ send(altMode) }) else null,
        alternateSendLabel = if (hasAltMode) altLabel else "",
        onEditLatest = onEditLatest,
        onInterrupt = if (composer.interruptVisible) ({
            remote.sessionSimpleCommand(sid, SessionSimpleCommandKind.SESSION_SIMPLE_COMMAND_KIND_INTERRUPT)
        }) else null,
        canInterrupt = composer.canInterrupt,
        hasDraft = hasDraftContent,
        demoted = demoted,
        trailingAccessory = if (composer.supportsSwarm) ({
            SwarmToggleChip(
                enabled = composer.swarmEnabled,
                label = if (composer.hasSwarmLabel()) uiText(composer.swarmLabel) else uiText(UiMessages.composerSwarmLabel()),
                a11yLabel = if (composer.hasSwarmA11YLabel()) uiText(composer.swarmA11YLabel) else uiText(UiMessages.composerSwarmA11Y()),
                clickableEnabled = composer.enabled,
                onToggle = { remote.setSessionSwarm(sid, !composer.swarmEnabled) },
                modifier = Modifier.testTag("session-swarm-toggle"),
            )
        }) else null,
        onFocus = onFocus,
        top = { AttachmentDraftStrip(draft = draft, scope = scope, remote = remote) },
    )
    if (composer.hasInterruptError()) {
        Notice(uiText(composer.interruptError), Modifier.padding(horizontal = 12.dp).padding(bottom = 8.dp), NoticeTone.ERROR)
    }
    if (composer.showDisabledReason && composer.hasDisabledReason()) {
        Hint(uiText(composer.disabledReason), Modifier.padding(horizontal = ChatSide), inset = 0.dp)
    }
    if (draft.itemsCount == 0 && needsSlashWarning(text, composer.promptSlashCommandsList)) {
        val warn = uiText(composer.slashWarningText)
        if (warn.isNotEmpty()) {
            Text(warn, Modifier.padding(horizontal = ChatSide).padding(bottom = 8.dp), style = T.s13, color = p.waitInk)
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
