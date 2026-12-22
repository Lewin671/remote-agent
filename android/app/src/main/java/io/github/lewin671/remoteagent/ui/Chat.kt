package io.github.lewin671.remoteagent.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.fadeIn
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.wrapContentHeight
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.layout
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.role
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.SessionMessageTextSegment
import io.github.lewin671.remoteagent.core.proto.SessionNoteKind
import io.github.lewin671.remoteagent.core.proto.SessionNoteTone
import io.github.lewin671.remoteagent.core.proto.SessionNotifyReceiptItem
import io.github.lewin671.remoteagent.core.proto.SessionTimelineItem
import io.github.lewin671.remoteagent.core.proto.SessionToolStatus

/** Side gutter of rows inside a chat (design-system §3). */
val ChatSide = 16.dp

@Composable
fun MeBubble(
    text: String?,
    caption: String? = null,
    captionColor: Color? = null,
    captionIcon: ImageVector? = null,
    failed: Boolean = false,
    actions: List<Pair<String, () -> Unit>> = emptyList(),
    top: (@Composable () -> Unit)? = null,
    foldScheduled: Boolean = false,
    richText: AnnotatedString? = null,
) {
    val p = pal
    val body = richText ?: text?.let { AnnotatedString(it) }
    var expanded by remember(body) { mutableStateOf(false) }
    var long by remember(body) { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth().padding(horizontal = ChatSide, vertical = 8.dp), horizontalAlignment = Alignment.End) {
        top?.invoke()
        if (body != null) Box(Modifier.fillMaxWidth(0.84f), contentAlignment = Alignment.CenterEnd) {
            val shape = Radii.R22
            Box(
                Modifier.clip(shape).background(if (failed) p.fill2 else p.bubble)
                    .then(if (failed) Modifier.border(1.5.dp, p.red, shape) else Modifier).padding(horizontal = 16.dp, vertical = 10.dp),
            ) {
                SelectionContainer {
                    Text(
                        body,
                        style = T.s17,
                        color = p.ink,
                        maxLines = if (foldScheduled && !expanded) 6 else Int.MAX_VALUE,
                        overflow = TextOverflow.Ellipsis,
                        onTextLayout = { if (!expanded) long = it.hasVisualOverflow },
                    )
                }
            }
        }
        if (caption != null || actions.isNotEmpty()) {
            CaptionRow(caption, captionColor, captionIcon, actions, foldScheduled, long, expanded) { expanded = !expanded }
        }
    }
}

@Composable
private fun CaptionRow(
    caption: String?,
    captionColor: Color?,
    captionIcon: ImageVector?,
    actions: List<Pair<String, () -> Unit>>,
    foldScheduled: Boolean,
    long: Boolean,
    expanded: Boolean,
    onToggle: () -> Unit,
) {
    val copy = uiText()
    val p = pal
    Row(Modifier.padding(top = 6.dp, end = 8.dp), verticalAlignment = Alignment.CenterVertically) {
        if (captionIcon != null) {
            Mark(captionIcon, captionColor ?: p.ink2, iconSize(T.s13))
            Spacer(Modifier.width(4.dp))
        }
        if (caption != null) {
            val suffix = if (foldScheduled && long) " · " + if (expanded) copy(UiMessages.markdownCollapse()) else copy(UiMessages.markdownExpand()) else ""
            Text(
                caption + suffix,
                style = T.s13,
                color = captionColor ?: p.ink2,
                textAlign = TextAlign.End,
                modifier = Modifier.weight(1f, fill = false).then(if (foldScheduled && long) Modifier.heightIn(min = 44.dp).clickable(onClick = onToggle) else Modifier),
            )
        }
        actions.forEach { (label, onClick) ->
            Text(
                label,
                style = T.s13,
                color = p.blue,
                modifier = Modifier.padding(start = 12.dp).heightIn(min = 32.dp).clickable(onClick = onClick).wrapContentHeight(),
            )
        }
    }
}

@Composable
fun SepLine(text: String) {
    val p = pal
    Row(Modifier.fillMaxWidth().padding(horizontal = ChatSide, vertical = 14.dp), verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.weight(1f).height(0.5.dp).background(p.sep))
        Text(text, style = T.s13, color = p.ink2, modifier = Modifier.padding(horizontal = 10.dp))
        Box(Modifier.weight(1f).height(0.5.dp).background(p.sep))
    }
}

@Composable
fun ForkLine(label: String, onOpen: (() -> Unit)?) {
    val p = pal
    BoxWithConstraints(Modifier.fillMaxWidth().padding(horizontal = ChatSide)) {
        val room = (maxWidth - 32.dp).coerceAtLeast(0.dp)
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Box(Modifier.weight(1f).height(0.5.dp).background(p.sep))
            Row(
                Modifier.widthIn(max = room)
                    .padding(horizontal = 8.dp)
                    .then(if (onOpen != null) Modifier.tap(onClick = onOpen).padding(vertical = 12.dp) else Modifier),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    label,
                    style = T.s13,
                    color = if (onOpen != null) p.blue else p.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (onOpen != null) {
                    Spacer(Modifier.width(4.dp))
                    Arrow(p.blue, T.s13)
                }
            }
            Box(Modifier.weight(1f).height(0.5.dp).background(p.sep))
        }
    }
}

@Composable
fun ToolLine(
    mark: ImageVector,
    markColor: Color,
    title: String,
    modifier: Modifier = Modifier,
    meta: String = "",
    metaColor: Color? = null,
    onClick: (() -> Unit)? = null,
    bold: Boolean = false,
    trailing: (@Composable () -> Unit)? = null,
) {
    val p = pal
    Row(
        modifier.fillMaxWidth().then(if (onClick != null) Modifier.clickable(onClick = onClick) else Modifier).padding(vertical = 5.dp).heightIn(min = 20.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Mark(mark, markColor, 15.dp)
        Spacer(Modifier.width(8.dp))
        Row(
            Modifier.weight(1f),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(if (trailing != null) 4.dp else 8.dp),
        ) {
            if (bold) Text(title, style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
            else Text(title, style = T.mono13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
            trailing?.invoke()
        }
        if (meta.isNotEmpty()) {
            Spacer(Modifier.width(8.dp))
            Text(meta, style = T.s13, color = metaColor ?: p.ink2, maxLines = 1)
        }
    }
}

@Composable
fun Expandable(title: String, modifier: Modifier = Modifier, color: Color? = null, saveKey: String = title, content: @Composable () -> Unit) {
    val copy = uiText()
    val p = pal
    var open by rememberSaveable(saveKey) { mutableStateOf(false) }
    Column(modifier.animateContentSize()) {
        Box(Modifier.fillMaxWidth().clickable { open = !open }.padding(vertical = 6.dp)) {
            ArrowText(if (open) copy(UiMessages.sessionAndroidCollapseTitle(title = title)) else title, color ?: p.ink2, T.s13, down = !open, up = open)
        }
        if (open) content()
    }
}

/**
 * A scheduled run's push, left as one grey line (design-system §7): Core
 * says what it shows; the agent's longer texts open in place. Two receipts
 * in a row sit 4 apart, so the row is told whether one comes before or after.
 */
@Composable
private fun NotifyReceiptRow(id: String, r: SessionNotifyReceiptItem, receiptBefore: Boolean, receiptAfter: Boolean) {
    val copy = uiText()
    val p = pal
    var open by rememberSaveable(id) { mutableStateOf(false) }
    val turn by animateFloatAsState(if (open) 180f else 0f, tween(160, easing = Motion.Decelerate), label = "receipt-chevron")
    val line = uiText(r.label) + " · " + if (open || r.preview.isEmpty()) uiText(r.time) else r.preview
    val bleed = 12.dp
    Column(Modifier.fillMaxWidth().padding(start = ChatSide, end = ChatSide, top = if (receiptBefore) 0.dp else 6.dp, bottom = if (receiptAfter) 4.dp else 6.dp)) {
        Row(
            Modifier
                .then(
                    if (r.expandable) {
                        // The whole line answers a tap, 12 more above and below, without taking that room.
                        Modifier.layout { m, c ->
                            val px = bleed.roundToPx()
                            val pl = m.measure(c)
                            layout(pl.width, (pl.height - 2 * px).coerceAtLeast(0)) { pl.place(0, -px) }
                        }
                            .clearAndSetSemantics {
                                role = Role.Button
                                contentDescription = if (open) copy(UiMessages.markdownCollapse()) else copy(UiMessages.sessionNotifyReceiptExpand())
                                onClick { open = !open; true }
                            }
                            .clickable { open = !open }
                            .padding(vertical = bleed)
                    } else Modifier,
                )
                .heightIn(min = 20.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Mark(Lucide.Bell, p.ink3, 15.dp)
            Spacer(Modifier.width(8.dp))
            Text(line, style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
            if (r.expandable) {
                Spacer(Modifier.width(4.dp))
                Box(Modifier.rotate(turn)) { Arrow(p.ink3, T.s13, down = true) }
            }
        }
        AnimatedVisibility(open && r.expandable, enter = fadeIn(tween(Motion.FAST)), exit = ExitTransition.None) {
            Row(Modifier.padding(top = 8.dp, bottom = 4.dp, start = 6.dp).height(IntrinsicSize.Min)) {
                Box(Modifier.width(2.dp).fillMaxHeight().background(p.faint))
                Text(r.body, style = T.s15.copy(lineHeight = 22.5.sp), color = p.ink2, modifier = Modifier.padding(start = 15.dp))
            }
        }
    }
}

/** Renders one [SessionTimelineItem] from Core's [SessionViewModel.timeline]. */
@Composable
internal fun TimelineItemView(
    item: SessionTimelineItem,
    onRestoreInput: ((requestId: String, text: String) -> Unit)? = null,
    onTerminalPopup: (() -> Unit)? = null,
    receiptBefore: Boolean = false,
    receiptAfter: Boolean = false,
    pendingPlan: Boolean = false,
) {
    val copy = uiText()
    val p = pal
    val chat = LocalChat.current
    when (item.kindCase) {
        SessionTimelineItem.KindCase.QUIET_SCHEDULED_GROUP -> {
            val g = item.quietScheduledGroup
            val groupId = g.groupId.ifEmpty { item.id }
            val toggle = chat?.onToggleGroup
            var localExpanded by rememberSaveable(item.id) { mutableStateOf(g.expanded) }
            val expanded = if (toggle != null) g.expanded else localExpanded
            Row(
                Modifier.fillMaxWidth().heightIn(min = 44.dp).clickable {
                    if (toggle != null) toggle(groupId) else localExpanded = !localExpanded
                }.padding(horizontal = ChatSide),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(uiText(g.title), Modifier.weight(1f), style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                Arrow(p.ink2, T.s13, down = !expanded, up = expanded)
            }
            if (expanded) g.itemsList.forEach { TimelineItemView(it, onRestoreInput = onRestoreInput, onTerminalPopup = onTerminalPopup) }
        }
        SessionTimelineItem.KindCase.USER_MESSAGE -> {
            val um = item.userMessage
            val richBody = if (um.textSegmentsCount > 0) {
                buildAnnotatedString {
                    for (seg in um.textSegmentsList) {
                        when (seg.kindCase) {
                            SessionMessageTextSegment.KindCase.IMAGE_INDEX -> {
                                val label = uiText(seg.imageLabel)
                                pushStyle(SpanStyle(color = p.ink2, fontWeight = platformWeight(FontWeight.Medium)))
                                append(label)
                                pop()
                            }
                            SessionMessageTextSegment.KindCase.TEXT -> append(seg.text)
                            else -> Unit
                        }
                    }
                }.takeIf { it.isNotEmpty() }
            } else null
            MeBubble(
                text = if (richBody != null) null else um.text.ifEmpty { null },
                richText = richBody,
                caption = uiText(um.originCaption).ifEmpty { null },
                captionIcon = if (um.isScheduled) Lucide.Clock else null,
                foldScheduled = um.isScheduled,
                top = if (um.imageViewsCount > 0 || um.filesCount > 0) {
                    {
                        if (um.imageViewsCount > 0) ImageRow(um.imageViewsList, { i -> chat?.onImage?.invoke(item.seq, i) })
                        if (um.filesCount > 0) {
                            FileChips(um.filesList)
                        }
                    }
                } else null,
            )
        }
        SessionTimelineItem.KindCase.AGENT_MESSAGE -> {
            val a = item.agentMessage
            Markdown(rememberResolvedMarkdown(a.document, a.hasDocument(), a.markdown), Modifier.fillMaxWidth().padding(horizontal = ChatSide, vertical = 8.dp), bleed = ChatSide)
        }
        SessionTimelineItem.KindCase.REASONING -> Expandable(copy(UiMessages.sessionAndroidThinking()), Modifier.padding(horizontal = ChatSide), saveKey = item.id) {
            val r = item.reasoning
            Markdown(rememberResolvedMarkdown(r.document, r.hasDocument(), r.markdown), Modifier.padding(top = 4.dp, bottom = 6.dp))
        }
        SessionTimelineItem.KindCase.TOOL_CALL -> ToolCallRow(item.toolCall, item.id, item.seq)
        SessionTimelineItem.KindCase.TOOL_GROUP -> {
            val g = item.toolGroup
            var expanded by rememberSaveable(item.id) { mutableStateOf(false) }
            var commands by rememberSaveable(item.id) { mutableStateOf(emptyList<String>()) }
            val groupIcon = when (g.status) {
                SessionToolStatus.SESSION_TOOL_STATUS_ERROR,
                SessionToolStatus.SESSION_TOOL_STATUS_DENIED,
                -> Lucide.X
                SessionToolStatus.SESSION_TOOL_STATUS_RUNNING,
                SessionToolStatus.SESSION_TOOL_STATUS_UNCONFIRMED,
                SessionToolStatus.SESSION_TOOL_STATUS_BACKGROUND,
                -> Lucide.LoaderCircle
                else -> Lucide.Check
            }
            Column(Modifier.padding(horizontal = ChatSide).animateContentSize(Motion.enter(Motion.BASE))) {
                ToolLine(
                    groupIcon,
                    p.ink3,
                    uiText(g.summary),
                    onClick = { expanded = !expanded },
                    bold = true,
                    trailing = { Arrow(p.ink2, T.s13, down = !expanded, up = expanded) },
                )
                if (expanded) g.callsList.forEachIndexed { idx, call ->
                    val cid = call.callId.ifEmpty { idx.toString() }
                    androidx.compose.runtime.key(cid) {
                        ToolCallRow(
                            call,
                            "${item.id}:$cid",
                            call.seq.takeIf { it > 0L } ?: item.seq,
                            expanded = cid in commands,
                            onToggle = { commands = if (cid in commands) commands - cid else commands + cid },
                            modifier = Modifier.padding(start = 10.dp),
                        )
                    }
                } else {
                    val indexed = g.callsList.flatMap { c ->
                        val cSeq = c.seq.takeIf { it > 0L } ?: item.seq
                        c.imageViewsList.mapIndexed { idx, img -> Triple(cSeq, idx, img) }
                    }
                    if (indexed.isNotEmpty()) {
                        ImageRow(indexed.map { it.third }, { i -> indexed.getOrNull(i)?.let { chat?.onImage?.invoke(it.first, it.second) } })
                    }
                }
            }
        }
        SessionTimelineItem.KindCase.SHARED_FILES -> if (chat != null) {
            SharedFilesBlock(item.sharedFiles.filesList, chat.sid)
        }
        SessionTimelineItem.KindCase.GENERATED_IMAGES -> {
            val g = item.generatedImages
            GeneratedCard(item.id, g.imageViewsList, g.revisedPrompt, uiText(g.sourceLabel)) { i -> chat?.onImage?.invoke(item.seq, i) }
        }
        SessionTimelineItem.KindCase.ASYNC_QUESTION -> SelectionContainer {
            Column(Modifier.fillMaxWidth().padding(horizontal = ChatSide, vertical = 8.dp).clip(Radii.R18).background(p.gbg).padding(14.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(copy(UiMessages.listStateQuestion()), style = T.s13b, color = p.ink2)
                for (q in item.asyncQuestion.questionsList) {
                    if (q.questionText.isNotEmpty()) Text(q.questionText, style = T.s15, color = p.ink)
                    for (o in q.optionsList) {
                        val line = listOfNotNull("${o.optionNum}. ${o.label}", o.description.takeIf { it.isNotEmpty() }).joinToString(" — ")
                        Text(line, style = T.s13, color = p.ink2)
                    }
                }
            }
        }
        SessionTimelineItem.KindCase.PLAN -> {
            var full by rememberSaveable(item.id) { mutableStateOf(false) }
            val pl = item.plan
            val folds = pl.hasFoldedDocument()
            // While the plan still waits on the dock below, its content already shows there: this
            // row stays one line until the user asks to see it too, so nothing is said twice.
            val hidden = pendingPlan && !full
            val doc = if (hidden) {
                null
            } else if (folds && !full) {
                pl.foldedDocument
            } else {
                rememberResolvedMarkdown(pl.document, pl.hasDocument(), pl.markdown)
            }
            Column(
                Modifier.padding(horizontal = ChatSide, vertical = 8.dp).fillMaxWidth()
                    .let { if (hidden) it.clickable(role = Role.Button) { full = true } else it }
                    .clip(Radii.R18).background(p.gbg).padding(14.dp),
            ) {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    Text(copy(UiMessages.modesPlan()), style = T.s13b, color = p.ink2, modifier = Modifier.weight(1f))
                    if (hidden) Arrow(p.ink2, T.s13, down = true)
                }
                if (doc != null) {
                    Markdown(doc)
                    if (folds || pendingPlan) Box(Modifier.clickable(role = Role.Button) { full = !full }.padding(top = 8.dp)) {
                        ArrowText(if (full) copy(UiMessages.markdownCollapse()) else copy(UiMessages.markdownExpand()), p.blue, T.s13, down = !full, up = full)
                    }
                }
            }
        }
        SessionTimelineItem.KindCase.NOTE -> {
            val n = item.note
            val meta = if (n.hasMeta()) uiText(n.meta) else ""
            val click = if (n.kind == SessionNoteKind.SESSION_NOTE_KIND_TERMINAL_CHANGES && onTerminalPopup != null) onTerminalPopup else null
            val record = n.kind == SessionNoteKind.SESSION_NOTE_KIND_APPROVAL ||
                n.kind == SessionNoteKind.SESSION_NOTE_KIND_QUESTION ||
                n.kind == SessionNoteKind.SESSION_NOTE_KIND_INTERRUPTED
            if (record) {
                // A decision already made reads like a finished tool line: grey mark and command, only a failure is red.
                val failed = n.tone == SessionNoteTone.SESSION_NOTE_TONE_NEGATIVE || n.tone == SessionNoteTone.SESSION_NOTE_TONE_WARNING
                ToolLine(
                    when {
                        failed -> Lucide.X
                        n.kind == SessionNoteKind.SESSION_NOTE_KIND_INTERRUPTED -> Lucide.Minus
                        else -> Lucide.Check
                    },
                    p.ink3,
                    uiText(n.text),
                    Modifier.padding(horizontal = ChatSide),
                    meta = meta,
                    metaColor = if (failed) p.red else p.ink2,
                    onClick = click,
                    // Only a command is set in mono; the words of an answer or an interruption are not code.
                    bold = n.kind != SessionNoteKind.SESSION_NOTE_KIND_APPROVAL,
                )
            } else {
                Column(Modifier.fillMaxWidth().then(if (click != null) Modifier.clickable(onClick = click) else Modifier).padding(horizontal = ChatSide, vertical = 5.dp)) {
                    Text(uiText(n.text), style = T.s13, color = p.ink2)
                    if (meta.isNotEmpty()) Text(meta, style = T.s13, color = p.ink2, modifier = Modifier.padding(top = 2.dp))
                }
            }
        }
        SessionTimelineItem.KindCase.NOTIFY_RECEIPT -> NotifyReceiptRow(item.id, item.notifyReceipt, receiptBefore, receiptAfter)
        SessionTimelineItem.KindCase.TURN_END -> SepLine(uiText(item.turnEnd.label))
        SessionTimelineItem.KindCase.ERROR_LINE -> Text(
            uiText(item.errorLine.text),
            style = T.s13,
            color = p.red,
            modifier = Modifier.fillMaxWidth().padding(horizontal = ChatSide, vertical = 6.dp),
        )
        SessionTimelineItem.KindCase.FORK_MARKER -> {
            val f = item.forkMarker
            val src = f.sourceSessionId.takeIf { it.isNotEmpty() }
            ForkLine(
                uiText(f.text),
                if (chat != null && src != null) ({ chat.onSession(src) }) else null,
            )
        }
        SessionTimelineItem.KindCase.INPUT_STATE -> {
            val st = item.inputState
            val cap = uiText(st.statusText).ifEmpty { null }
            val actions = buildList {
                if (st.canOpenTerminal && onTerminalPopup != null) {
                    add(copy(UiMessages.sessionGoTerminal()) to onTerminalPopup)
                }
                if (st.canRestore && onRestoreInput != null) {
                    add(copy(UiMessages.composerRestore()) to { onRestoreInput(st.requestId, st.preview) })
                }
            }
            MeBubble(
                text = st.preview.ifEmpty { null },
                caption = cap,
                captionColor = if (st.isError) p.red else p.orangeInk,
                failed = st.isError,
                actions = actions,
            )
        }
        SessionTimelineItem.KindCase.SKELETON ->
            Text(uiText(item.skeleton.text), style = T.s13, color = p.ink3, modifier = Modifier.padding(horizontal = ChatSide, vertical = 6.dp))
        else -> {}
    }
}
