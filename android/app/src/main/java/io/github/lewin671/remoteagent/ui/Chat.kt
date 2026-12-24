package io.github.lewin671.remoteagent.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.fadeIn
import androidx.compose.foundation.shape.RoundedCornerShape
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
import androidx.compose.ui.draw.alpha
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
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineBreak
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

/** Side gutter of rows inside a chat (`20dp`). */
val ChatSide = 20.dp

/** What the words of the user stand on: [faint], with a hairline, while they have not reached the CLI. */
@Composable
internal fun BubbleGround(faint: Boolean = false, content: @Composable () -> Unit) {
    val p = pal
    val wide = wideWindow()
    val shape = if (wide) Radii.R18 else RoundedCornerShape(21.dp)
    Box(Modifier.fillMaxWidth(0.84f), contentAlignment = Alignment.CenterEnd) {
        Box(
            Modifier.clip(shape)
                .then(
                    if (faint) Modifier.background(p.soft.copy(alpha = p.soft.alpha * 0.7f)).border(0.5.dp, p.hair, shape)
                    else Modifier.background(p.soft),
                )
                .padding(horizontal = if (wide) 15.dp else 16.dp, vertical = if (wide) 7.dp else 8.dp),
        ) { content() }
    }
}

@Composable
internal fun bubbleText(): TextStyle = if (wideWindow()) T.s15.copy(lineHeight = 23.5.sp) else T.s17

/** The words between messages and under them. */
@Composable
internal fun chatNoteText(): TextStyle = if (wideWindow()) T.s12 else T.s13

/** Where the line under a bubble goes: a little in from the edge, which is round there. */
internal val BubbleNotePlace = Modifier.padding(top = 6.dp, end = 4.dp)

@Composable
fun MeBubble(
    text: String?,
    caption: String? = null,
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
        if (body != null) BubbleGround {
            SelectionContainer {
                Text(
                    body,
                    style = bubbleText(),
                    color = p.ink,
                    maxLines = if (foldScheduled && !expanded) 6 else Int.MAX_VALUE,
                    overflow = TextOverflow.Ellipsis,
                    onTextLayout = { if (!expanded) long = it.hasVisualOverflow },
                )
            }
        }
        if (caption != null) CaptionRow(caption, folds = foldScheduled && long, expanded) { expanded = !expanded }
    }
}

@Composable
private fun CaptionRow(caption: String, folds: Boolean, expanded: Boolean, onToggle: () -> Unit) {
    val copy = uiText()
    val p = pal
    val style = chatNoteText()
    if (!folds) {
        Text(caption, style = style, color = p.ink2, textAlign = TextAlign.End, modifier = BubbleNotePlace)
        return
    }
    Box(BubbleNotePlace.tap(onClick = onToggle)) {
        ArrowText(caption + " · " + copy(if (expanded) UiMessages.markdownCollapse() else UiMessages.markdownExpand()), p.ink2, style, down = !expanded, up = expanded)
    }
}

/** Something that happened between turns, as a model changed or an error the CLI stopped at. */
@Composable
internal fun ChatNote(text: String, color: Color = pal.ink2) {
    Text(
        text,
        style = chatNoteText().copy(lineBreak = LineBreak.Heading),
        color = color,
        textAlign = TextAlign.Center,
        modifier = Modifier.fillMaxWidth().padding(horizontal = ChatSide, vertical = 10.dp),
    )
}

/** A line across the chat with words in it, and [action] after them when there is something to do about what follows. */
@Composable
fun SepLine(text: String, action: String = "", enabled: Boolean = true, onAction: () -> Unit = {}) {
    val p = pal
    Row(Modifier.fillMaxWidth().padding(horizontal = ChatSide, vertical = 12.dp), verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.weight(1f).height(0.5.dp).background(p.hair))
        Text(text, style = chatNoteText(), color = p.ink2, modifier = Modifier.padding(start = 10.dp, end = if (action.isEmpty()) 10.dp else 8.dp))
        if (action.isNotEmpty()) {
            Text(
                action,
                style = chatNoteText(),
                color = p.link,
                modifier = Modifier.alpha(if (enabled) 1f else 0.4f).tap(enabled, onClick = onAction).padding(end = 10.dp),
            )
        }
        Box(Modifier.weight(1f).height(0.5.dp).background(p.hair))
    }
}

@Composable
fun ForkLine(label: String, onOpen: (() -> Unit)?) {
    val p = pal
    BoxWithConstraints(Modifier.fillMaxWidth().padding(horizontal = ChatSide)) {
        val room = (maxWidth - 32.dp).coerceAtLeast(0.dp)
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Box(Modifier.weight(1f).height(0.5.dp).background(p.hair))
            Row(
                Modifier.widthIn(max = room)
                    .padding(horizontal = 8.dp)
                    .then(if (onOpen != null) Modifier.tap(onClick = onOpen).padding(vertical = 12.dp) else Modifier),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    label,
                    style = chatNoteText(),
                    color = if (onOpen != null) p.link else p.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (onOpen != null) {
                    Spacer(Modifier.width(4.dp))
                    Arrow(p.link, chatNoteText())
                }
            }
            Box(Modifier.weight(1f).height(0.5.dp).background(p.hair))
        }
    }
}

/** The mark in front of a quiet line, fainter than its words. */
@Composable
private fun ChatMark(icon: ImageVector) = Box(Modifier.width(ChatMarkRoom), contentAlignment = Alignment.CenterStart) { Ic(icon, 16.dp, pal.ink3) }

/** How far in the words of a quiet line start: its mark and the space after. */
internal val ChatMarkRoom = 24.dp

/**
 * What the agent did, one line each (design-components 「对话里的行」): a command and how it ended, some of them folded
 * into one, or what was decided about one. Without a [mark] it is one of those under the line that has it.
 */
@Composable
fun ToolLine(
    mark: ImageVector?,
    title: String,
    modifier: Modifier = Modifier,
    meta: String = "",
    words: Boolean = false,
    open: Boolean? = null,
    onClick: (() -> Unit)? = null,
) {
    val p = pal
    val style = if (words) T.s13 else T.mono13
    Row(
        modifier.fillMaxWidth().then(if (onClick != null) Modifier.clickable(onClick = onClick) else Modifier).padding(vertical = 4.dp).heightIn(min = 20.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (mark != null) ChatMark(mark)
        Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(title, style = style, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
            if (open != null) Arrow(p.ink2, T.s13, down = !open, up = open)
        }
        if (meta.isNotEmpty()) {
            Spacer(Modifier.width(8.dp))
            // A reason given with a decision can be long, and stands in full under the opened command.
            Text(meta, style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.atMostHalf())
        }
    }
}

/** Takes half of what its row has left at most. */
private fun Modifier.atMostHalf() = layout { measurable, constraints ->
    val placeable = measurable.measure(constraints.copy(minWidth = 0, maxWidth = constraints.maxWidth / 2))
    layout(placeable.width, placeable.height) { placeable.placeRelative(0, 0) }
}

/** One line that opens in place, as 思考过程 and 计划. */
@Composable
private fun Expandable(title: String, saveKey: String, content: @Composable () -> Unit) {
    val copy = uiText()
    var open by rememberSaveable(saveKey) { mutableStateOf(false) }
    Column(Modifier.padding(horizontal = ChatSide).animateContentSize()) {
        Box(
            Modifier.fillMaxWidth()
                .semantics { stateDescription = copy(if (open) UiMessages.projectsIosExpanded() else UiMessages.toolsAndroidCollapsed()) }
                .tap { open = !open }
                .padding(vertical = 4.dp).heightIn(min = 20.dp),
            contentAlignment = Alignment.CenterStart,
        ) { ArrowText(title, pal.ink2, T.s13, down = !open, up = open) }
        if (open) Box(Modifier.padding(vertical = 8.dp)) { content() }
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
            Box(Modifier.width(ChatMarkRoom).padding(start = 1.dp)) { Ic(Lucide.Bell, 14.dp, p.ink3) }
            Text(line, style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
            if (r.expandable) {
                Spacer(Modifier.width(4.dp))
                Box(Modifier.rotate(turn)) { Arrow(p.ink2, T.s13, down = true) }
            }
        }
        AnimatedVisibility(open && r.expandable, enter = fadeIn(tween(Motion.FAST)), exit = ExitTransition.None) {
            Row(Modifier.padding(top = 8.dp, bottom = 4.dp, start = 7.dp).height(IntrinsicSize.Min)) {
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
    onRestoreInput: ((requestId: String) -> Unit)? = null,
    onTerminalPopup: (() -> Unit)? = null,
    receiptBefore: Boolean = false,
    receiptAfter: Boolean = false,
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
            Box(
                Modifier.fillMaxWidth().tap {
                    if (toggle != null) toggle(groupId) else localExpanded = !localExpanded
                }.heightIn(min = 44.dp).padding(horizontal = ChatSide),
                contentAlignment = Alignment.CenterStart,
            ) { ArrowText(uiText(g.title), p.ink2, T.s13, down = !expanded, up = expanded) }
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
                foldScheduled = um.isScheduled,
                top = if (um.imageViewsCount > 0 || um.filesCount > 0) {
                    {
                        if (um.imageViewsCount > 0) {
                            ImageRow(um.imageViewsList, { i -> chat?.onImage?.invoke(item.seq, i) }, Modifier.padding(bottom = 6.dp))
                        }
                        FileChips(um.filesList)
                    }
                } else null,
            )
        }
        SessionTimelineItem.KindCase.AGENT_MESSAGE -> {
            val a = item.agentMessage
            Markdown(rememberResolvedMarkdown(a.document, a.hasDocument(), a.markdown), Modifier.fillMaxWidth().padding(horizontal = ChatSide, vertical = 8.dp), bleed = ChatSide)
        }
        SessionTimelineItem.KindCase.REASONING -> Expandable(copy(UiMessages.sessionThinking()), saveKey = item.id) {
            val r = item.reasoning
            Markdown(rememberResolvedMarkdown(r.document, r.hasDocument(), r.markdown), bleed = ChatSide, color = p.ink2)
        }
        SessionTimelineItem.KindCase.TOOL_CALL -> ToolCallRow(item.toolCall, item.id, item.seq)
        SessionTimelineItem.KindCase.TOOL_GROUP -> {
            val g = item.toolGroup
            var expanded by rememberSaveable(item.id) { mutableStateOf(false) }
            var commands by rememberSaveable(item.id) { mutableStateOf(emptyList<String>()) }
            Column(Modifier.padding(horizontal = ChatSide).animateContentSize(Motion.enter(Motion.BASE))) {
                ToolLine(toolMark(g.status), uiText(g.summary), words = true, open = expanded) { expanded = !expanded }
                if (expanded) g.callsList.forEachIndexed { idx, call ->
                    val cid = call.callId.ifEmpty { idx.toString() }
                    androidx.compose.runtime.key(cid) {
                        ToolCallRow(
                            call,
                            "${item.id}:$cid",
                            call.seq.takeIf { it > 0L } ?: item.seq,
                            expanded = cid in commands,
                            onToggle = { commands = if (cid in commands) commands - cid else commands + cid },
                            inGroup = true,
                        )
                    }
                } else {
                    val indexed = g.callsList.flatMap { c ->
                        val cSeq = c.seq.takeIf { it > 0L } ?: item.seq
                        c.imageViewsList.mapIndexed { idx, img -> Triple(cSeq, idx, img) }
                    }
                    if (indexed.isNotEmpty()) {
                        ImageRow(
                            indexed.map { it.third },
                            { i -> indexed.getOrNull(i)?.let { chat?.onImage?.invoke(it.first, it.second) } },
                            Modifier.padding(start = ChatMarkRoom, bottom = 6.dp),
                        )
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
        // Asked without waiting for an answer: words of the agent like any other.
        SessionTimelineItem.KindCase.ASYNC_QUESTION -> SelectionContainer {
            Column(Modifier.fillMaxWidth().padding(horizontal = ChatSide, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                for (q in item.asyncQuestion.questionsList) {
                    if (q.header.isNotEmpty()) Text(q.header, style = replyText().copy(fontWeight = platformWeight(FontWeight.SemiBold)), color = p.ink)
                    Markdown(rememberResolvedMarkdown(q.questionDocument, q.hasQuestionDocument(), q.questionText), bleed = ChatSide)
                    for (o in q.optionsList) Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Text("•", style = replyText(), color = p.ink2)
                        Text(
                            buildAnnotatedString {
                                pushStyle(SpanStyle(fontWeight = platformWeight(FontWeight.SemiBold)))
                                append(o.label)
                                pop()
                                if (o.description.isNotEmpty()) append(" · " + o.description)
                            },
                            style = replyText(),
                            color = p.ink,
                        )
                    }
                }
            }
        }
        SessionTimelineItem.KindCase.PLAN -> {
            val pl = item.plan
            val doc = rememberResolvedMarkdown(pl.document, pl.hasDocument(), pl.markdown)
            // One line, like 思考过程: the dock already shows a pending plan in full, and an
            // answered one is a record the words themselves rarely need re-reading.
            Expandable(copy(UiMessages.modesPlan()), saveKey = item.id) { Markdown(doc, bleed = ChatSide) }
        }
        SessionTimelineItem.KindCase.NOTE -> {
            val n = item.note
            val decided = n.kind == SessionNoteKind.SESSION_NOTE_KIND_APPROVAL ||
                n.kind == SessionNoteKind.SESSION_NOTE_KIND_QUESTION ||
                n.kind == SessionNoteKind.SESSION_NOTE_KIND_INTERRUPTED
            // Something decided, and by whom: a line like the tools' own. Only a command is set in mono.
            if (decided) ToolLine(
                when (n.tone) {
                    SessionNoteTone.SESSION_NOTE_TONE_POSITIVE -> Lucide.Check
                    SessionNoteTone.SESSION_NOTE_TONE_NEUTRAL -> Lucide.Minus
                    else -> Lucide.X
                },
                uiText(n.text),
                Modifier.padding(horizontal = ChatSide),
                meta = if (n.hasMeta()) uiText(n.meta) else "",
                words = n.kind != SessionNoteKind.SESSION_NOTE_KIND_APPROVAL,
            ) else ChatNote(uiText(n.text))
        }
        SessionTimelineItem.KindCase.NOTIFY_RECEIPT -> NotifyReceiptRow(item.id, item.notifyReceipt, receiptBefore, receiptAfter)
        SessionTimelineItem.KindCase.TURN_END -> SepLine(uiText(item.turnEnd.label))
        SessionTimelineItem.KindCase.ERROR_LINE -> ChatNote(uiText(item.errorLine.text), p.red)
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
            Column(Modifier.fillMaxWidth().padding(horizontal = ChatSide, vertical = 8.dp), horizontalAlignment = Alignment.End) {
                BubbleGround(faint = true) {
                    SelectionContainer {
                        Text(
                            st.preview.ifEmpty { copy(UiMessages.composerMessageFallback()) },
                            style = bubbleText(),
                            color = if (st.preview.isEmpty()) p.ink2 else p.ink,
                        )
                    }
                }
                BubbleFoot(
                    uiText(st.statusText),
                    st.tone,
                    buildList {
                        if (st.canOpenTerminal && onTerminalPopup != null) {
                            add(BubbleAction(copy(UiMessages.sessionGoTerminal()), BubbleAction.Kind.MAIN, run = onTerminalPopup))
                        }
                        if (st.canRestore && onRestoreInput != null) {
                            add(BubbleAction(copy(UiMessages.composerRestore()), BubbleAction.Kind.SIDE) { onRestoreInput(st.requestId) })
                        }
                    },
                )
            }
        }
        SessionTimelineItem.KindCase.SKELETON ->
            Text(uiText(item.skeleton.text), style = T.s13, color = p.ink2, modifier = Modifier.padding(horizontal = ChatSide, vertical = 6.dp))
        else -> {}
    }
}
