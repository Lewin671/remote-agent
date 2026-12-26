package io.github.lewin671.remoteagent.ui

import android.content.Context
import android.content.res.Configuration
import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.Crossfade
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Popup
import androidx.compose.ui.window.PopupProperties
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.SessionDisplayStatus
import io.github.lewin671.remoteagent.core.proto.SessionMenuItemKind
import io.github.lewin671.remoteagent.core.proto.SessionOpeningStage
import io.github.lewin671.remoteagent.core.proto.SessionSimpleCommandKind
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import io.github.lewin671.remoteagent.core.proto.SessionWindowRequest
import io.github.lewin671.remoteagent.core.sessionDraftScope
import io.github.lewin671.remoteagent.proto.ApprovalMode
import io.github.lewin671.remoteagent.term.TerminalPane
import java.util.UUID

/** Sessions whose terminal another page asked to show. */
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

    val vm = rememberCoreSessionView(remote, sid, initialWindow)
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
                PopMenuRoom({ directOpen = false }, Modifier.padding(top = 58.dp, start = 20.dp, end = 20.dp)) {
                    Column(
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
                    }
                }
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
