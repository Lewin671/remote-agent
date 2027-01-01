package io.github.lewin671.remoteagent.ui

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.wrapContentWidth
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.selection.DisableSelection
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.BlendMode
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.CompositingStrategy
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.layout.layout
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withAnnotation
import androidx.compose.ui.text.withLink
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.constrainHeight
import androidx.compose.ui.unit.constrainWidth
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.MarkdownBlock
import io.github.lewin671.remoteagent.core.proto.MarkdownCodeBlock
import io.github.lewin671.remoteagent.core.proto.MarkdownDocument
import io.github.lewin671.remoteagent.core.proto.MarkdownLine
import io.github.lewin671.remoteagent.core.proto.MarkdownList
import io.github.lewin671.remoteagent.core.proto.MarkdownParagraph
import io.github.lewin671.remoteagent.core.proto.MarkdownSpan
import io.github.lewin671.remoteagent.core.proto.MarkdownTable
import io.github.lewin671.remoteagent.core.proto.MarkdownTableAlign
import io.github.lewin671.remoteagent.core.proto.MarkdownTaskState
import io.github.lewin671.remoteagent.corebind.Corebind
import kotlinx.coroutines.delay

// Pure Compose renderer for Core's pre-parsed MarkdownDocument (docs/design-system.md §7).
// All block, inline, link-destination, and LaTeX parsing lives in clientcore/domain/markdown.

/** Code longer than this is cut to [FOLD_SHOWN] lines until it is opened. */
const val FOLD_OVER = 16
const val FOLD_SHOWN = 12

private const val CODE = "code"

/** How far the ground of inline code reaches past its letters. */
private const val CODE_PAD = 5

/** Inline code in the chat's 17 text (design-system §7): 15. */
val CHAT_CODE = 15.sp

private fun Char.isDocSpace(): Boolean =
    this == ' ' || this in '\t'..'\r' || this == '\u00A0' || this == '\u1680' || this in '\u2000'..'\u200A' ||
        this == '\u2028' || this == '\u2029' || this == '\u202F' || this == '\u205F' || this == '\u3000' || this == '\uFEFF'

private fun isWebHref(url: String): Boolean {
    val u = url.trim { it.isDocSpace() }
    val rest = when {
        u.startsWith("https://", ignoreCase = true) -> 8
        u.startsWith("http://", ignoreCase = true) -> 7
        else -> return false
    }
    return u.length > rest && u.none { it.isDocSpace() }
}

/** Parses standalone Markdown via Corebind (used for local .md viewer and synthetic unit-test builders). */
fun parseMarkdownDocument(md: String): MarkdownDocument {
    if (md.isEmpty()) return MarkdownDocument.getDefaultInstance()
    val raw = Corebind.parseMarkdown(md)
    return if (raw == null || raw.isEmpty()) MarkdownDocument.getDefaultInstance() else MarkdownDocument.parseFrom(raw)
}

/** Wraps plain localized fallback text into a single-paragraph MarkdownDocument without JNI parsing. */
internal fun plainMarkdownDocument(text: String): MarkdownDocument {
    if (text.isEmpty()) return MarkdownDocument.getDefaultInstance()
    val para = MarkdownParagraph.newBuilder()
    for (line in text.split('\n')) {
        val lb = MarkdownLine.newBuilder()
        if (line.isNotEmpty()) lb.addSpans(MarkdownSpan.newBuilder().setText(line))
        para.addLines(lb)
    }
    return MarkdownDocument.newBuilder()
        .addBlocks(MarkdownBlock.newBuilder().setParagraph(para))
        .build()
}

@Composable
internal fun rememberResolvedMarkdown(doc: MarkdownDocument, hasDoc: Boolean, fallbackText: String): MarkdownDocument {
    if (hasDoc) return doc
    return remember(fallbackText) { parseMarkdownDocument(fallbackText) }
}

private fun fileHeader(l: String, sign: Char): Boolean =
    l.length >= 3 && l[0] == sign && l[1] == sign && l[2] == sign && (l.length == 3 || l[3].isDocSpace())

fun richText(spans: List<MarkdownSpan>, p: PaletteTokens, codeSize: TextUnit = 13.sp): AnnotatedString =
    buildAnnotatedString { appendSpans(spans, p, codeSize) }.withRoomForCode()

private fun AnnotatedString.Builder.appendSpans(spans: List<MarkdownSpan>, p: PaletteTokens, codeSize: TextUnit) {
    for (s in spans) when (s.kindCase) {
        MarkdownSpan.KindCase.TEXT -> append(s.text)
        MarkdownSpan.KindCase.MATH -> withStyle(SpanStyle(background = p.soft)) { append(s.math.displayText) }
        MarkdownSpan.KindCase.CODE -> withAnnotation(CODE, "") {
            withStyle(SpanStyle(fontFamily = MonoFamily, fontSize = codeSize)) { append(s.code) }
        }
        MarkdownSpan.KindCase.BOLD -> withStyle(SpanStyle(fontWeight = platformWeight(FontWeight.SemiBold))) {
            appendSpans(s.bold.spansList, p, codeSize)
        }
        MarkdownSpan.KindCase.ITALIC -> withStyle(SpanStyle(fontStyle = FontStyle.Italic)) {
            appendSpans(s.italic.spansList, p, codeSize)
        }
        MarkdownSpan.KindCase.STRIKE -> withStyle(SpanStyle(color = p.ink2, textDecoration = TextDecoration.LineThrough)) {
            appendSpans(s.strike.spansList, p, codeSize)
        }
        MarkdownSpan.KindCase.LINK -> {
            val href = s.link.href
            if (isWebHref(href)) {
                withLink(
                    LinkAnnotation.Url(
                        href,
                        TextLinkStyles(SpanStyle(color = p.link, textDecoration = TextDecoration.Underline)),
                    ),
                ) { append(s.link.text) }
            } else {
                append(s.link.text)
            }
        }
        MarkdownSpan.KindCase.REF -> withStyle(SpanStyle(fontFamily = MonoFamily, fontSize = codeSize, color = p.ink2)) {
            append(s.ref.text)
        }
        MarkdownSpan.KindCase.KIND_NOT_SET, null -> {}
    }
}

internal fun richLines(lines: List<MarkdownLine>, p: PaletteTokens, codeSize: TextUnit = 13.sp): AnnotatedString = buildAnnotatedString {
    lines.forEachIndexed { i, line ->
        if (i > 0) append('\n')
        appendSpans(line.spansList, p, codeSize)
    }
}.withRoomForCode()

/**
 * The characters on either side of inline code are set wider by what its ground takes of them. A letter's
 * extra width opens on both its sides, so a letter gets less than a space and the ground keeps closer to it.
 */
private fun AnnotatedString.withRoomForCode(): AnnotatedString {
    val text = this
    val codes = getStringAnnotations(CODE, 0, length)
    if (codes.isEmpty()) return text
    val beside = codes.flatMap { listOf(it.start - 1, it.end) }.filter { it in text.indices && text[it] != '\n' }.groupingBy { it }.eachCount()
    return buildAnnotatedString {
        append(text)
        for ((at, codesBeside) in beside) addStyle(SpanStyle(letterSpacing = (if (text[at] == ' ') CODE_PAD * codesBeside else 3).sp), at, at + 1)
    }
}

/** Where a run of blocks sits, which decides the space between them. */
internal enum class Place { REPLY, QUOTE, ITEM }

private fun titled(b: MarkdownBlock): Boolean =
    b.kindCase == MarkdownBlock.KindCase.HEADING ||
        (b.kindCase == MarkdownBlock.KindCase.PARAGRAPH && b.paragraph.boldHeading)

internal fun spaced(blocks: List<MarkdownBlock>, place: Place, afterText: Boolean = false): List<Pair<Int, MarkdownBlock>> {
    val out = mutableListOf<Pair<Int, MarkdownBlock>>()
    var prev: MarkdownBlock? = null
    var ruled = false
    for (b in blocks) {
        if (b.kindCase == MarkdownBlock.KindCase.RULE) {
            ruled = true
            continue
        }
        val isList = b.kindCase == MarkdownBlock.KindCase.LIST
        val gap = when (place) {
            Place.ITEM -> if (prev == null && !afterText) 0 else if (isList) 4 else 8
            Place.QUOTE -> if (prev == null) 0 else 12
            Place.REPLY -> when {
                prev == null -> 0
                ruled -> 24
                prev.kindCase == MarkdownBlock.KindCase.HEADING && titled(b) -> 12
                b.kindCase == MarkdownBlock.KindCase.HEADING && b.heading.level <= 2 -> 24
                titled(b) -> 16
                titled(prev) -> 8
                prev.kindCase == MarkdownBlock.KindCase.TABLE -> 16
                prev.kindCase == MarkdownBlock.KindCase.PARAGRAPH && isList -> 8
                else -> 12
            }
        }
        out += gap to b
        prev = b
        ruled = false
    }
    return out
}

@Composable
fun Markdown(doc: MarkdownDocument, modifier: Modifier = Modifier, bleed: Dp = 0.dp, color: Color = pal.ink) {
    SelectionContainer(modifier) { Blocks(doc.blocksList, color, Place.REPLY, bleed = bleed) }
}

/** What a reply is set in. */
@Composable
internal fun replyText(): TextStyle = if (wideWindow()) T.s15.copy(lineHeight = 24.3.sp) else T.chat

/** Keep whole blocks, except an oversize leading paragraph previews eight complete lines. */
@Composable
internal fun ScheduleResultMarkdown(doc: MarkdownDocument) {
    val copy = uiText()
    val rows = remember(doc) { spaced(doc.blocksList, Place.REPLY) }
    var expanded by remember(doc) { mutableStateOf(false) }
    val p = pal
    val color = p.ink
    val density = LocalDensity.current
    val textMeasurer = androidx.compose.ui.text.rememberTextMeasurer()
    val limit = with(density) { (T.chat.lineHeight * 8).toPx() }.toInt()
    val windowWidth = with(density) { LocalWindowInfo.current.containerSize.width.toDp() }
    val collapse = windowWidth < WIDE_WINDOW_MIN_WIDTH && !expanded
    Box {
        SelectionContainer {
            androidx.compose.ui.layout.SubcomposeLayout { constraints ->
                val placed = mutableListOf<androidx.compose.ui.layout.Placeable>()
                var height = 0
                var count = 0
                var clippedParagraph = false
                for ((index, row) in rows.withIndex()) {
                    val (gap, block) = row
                    val childConstraints = constraints.copy(minHeight = 0, maxHeight = Constraints.Infinity)
                    if (collapse && block.kindCase == MarkdownBlock.KindCase.PARAGRAPH) {
                        val gapPx = gap.dp.roundToPx()
                        val paraText = richLines(block.paragraph.linesList, p)
                        val measuredHeight = textMeasurer.measure(
                            paraText,
                            style = T.chat.copy(color = color),
                            constraints = childConstraints,
                        ).size.height
                        if (height + gapPx + measuredHeight > limit) {
                            if (index > 0) break
                            clippedParagraph = true
                            val clipped = subcompose("block-$index") {
                                Box(Modifier.padding(top = gap.dp)) {
                                    RichText(paraText, T.chat.copy(color = color), maxLines = 8)
                                }
                            }.single().measure(childConstraints)
                            placed += clipped; height += clipped.height; count++
                            break
                        }
                    } else if (collapse && index > 0) {
                        // A slot can be composed only once per pass, so a block that may not fit is measured in
                        // its own, kept out of semantics and selection.
                        val probe = subcompose("probe-$index") {
                            Box(Modifier.clearAndSetSemantics {}.padding(top = gap.dp)) {
                                DisableSelection { Blocks(listOf(block), color, Place.REPLY) }
                            }
                        }.single().measure(childConstraints)
                        if (height + probe.height > limit) break
                    }
                    val child = subcompose("block-$index") {
                        Box(Modifier.padding(top = gap.dp)) {
                            Blocks(listOf(block), color, Place.REPLY)
                        }
                    }.single().measure(childConstraints)
                    placed += child; height += child.height; count++
                    if (collapse && height > limit) break
                }
                if (count < rows.size || clippedParagraph) {
                    val more = subcompose("expand") {
                        Box(Modifier.tap { expanded = true }.heightIn(min = 44.dp), contentAlignment = Alignment.CenterStart) {
                            ArrowText(copy(UiMessages.markdownExpand()), pal.link, T.s13b, down = true)
                        }
                    }.single().measure(constraints.copy(minHeight = 0))
                    placed += more; height += more.height
                }
                layout(constraints.maxWidth, height) {
                    var y = 0
                    placed.forEach { it.placeRelative(0, y); y += it.height }
                }
            }
        }
    }
}

@Composable
private fun Blocks(blocks: List<MarkdownBlock>, color: Color, place: Place, level: Int = 0, bleed: Dp = 0.dp, afterText: Boolean = false) {
    val p = pal
    val wide = wideWindow()
    val bodyStyle = replyText()
    val inlineCodeSize = if (wide) 13.5.sp else CHAT_CODE
    val rows = remember(blocks, place, afterText) { spaced(blocks, place, afterText) }
    Column {
        for ((gap, b) in rows) {
            if (gap > 0) Spacer(Modifier.height(gap.dp))
            when (b.kindCase) {
                MarkdownBlock.KindCase.PARAGRAPH -> {
                    val para = b.paragraph
                    RichText(remember(para, p, inlineCodeSize) { richLines(para.linesList, p, inlineCodeSize) }, bodyStyle.copy(color = color), codeSize = inlineCodeSize)
                }
                MarkdownBlock.KindCase.HEADING -> {
                    val h = b.heading
                    val style = when {
                        h.level <= 2 -> ts(if (wide) 17.sp else 20.sp, FontWeight.SemiBold, 1.35f).copy(color = color)
                        h.level == 3 -> ts(if (wide) 15.sp else 17.sp, FontWeight.SemiBold, 1.35f).copy(color = color)
                        else -> ts(if (wide) 13.sp else 15.sp, FontWeight.SemiBold, 1.35f).copy(color = p.ink2)
                    }
                    val codeSize = if (h.level > 2) inlineCodeSize else if (wide) 15.sp else 17.sp
                    RichText(remember(h, p) { richText(h.spansList, p, codeSize) }, style, codeSize = codeSize)
                }
                MarkdownBlock.KindCase.CODE -> ReplyCode(b.code)
                MarkdownBlock.KindCase.QUOTE -> {
                    val bar = p.faint
                    Box(Modifier.fillMaxWidth().drawBehind { drawRect(bar, size = Size(2.dp.toPx(), size.height)) }.padding(start = 14.dp)) {
                        Blocks(b.quote.blocksList, p.ink2, Place.QUOTE, level)
                    }
                }
                MarkdownBlock.KindCase.LIST -> Items(b.list, color, level)
                MarkdownBlock.KindCase.TABLE -> TableBlock(b.table, color, if (place == Place.REPLY) bleed else 0.dp)
                MarkdownBlock.KindCase.RULE, MarkdownBlock.KindCase.KIND_NOT_SET, null -> {}
            }
        }
    }
}

@Composable
private fun Items(list: MarkdownList, color: Color, level: Int) {
    val p = pal
    val wide = wideWindow()
    val body = replyText()
    val inlineCodeSize = if (wide) 13.5.sp else CHAT_CODE
    val gutter = if (list.ordered && list.start + list.itemsCount - 1 >= 10) 32.dp else 22.dp
    val line = with(LocalDensity.current) { body.lineHeight.toDp() }
    val between = if (list.loose) 8.dp else 4.dp
    Column {
        list.itemsList.forEachIndexed { n, item ->
            if (n > 0) Spacer(Modifier.height(between))
            val hasTask = item.task == MarkdownTaskState.MARKDOWN_TASK_STATE_DONE || item.task == MarkdownTaskState.MARKDOWN_TASK_STATE_TODO
            val isDone = item.task == MarkdownTaskState.MARKDOWN_TASK_STATE_DONE
            val ink = if (isDone) p.ink2 else color
            Row {
                DisableSelection {
                    Box(Modifier.width(gutter).height(line), contentAlignment = if (hasTask) Alignment.CenterStart else Alignment.Center) {
                        when {
                            hasTask -> Ic(if (isDone) Lucide.BoxChecked else Lucide.Box, iconSize(body), p.ink2)
                            list.ordered -> Text(
                                "${list.start + n}.", style = body.copy(fontFeatureSettings = "tnum"), color = p.ink2, softWrap = false, maxLines = 1,
                                modifier = Modifier.fillMaxWidth().padding(end = 6.dp).wrapContentWidth(Alignment.End, unbounded = true),
                            )
                            level == 0 -> Box(Modifier.size(5.dp).background(p.ink2, CircleShape))
                            else -> Box(Modifier.size(5.dp).border(1.dp, p.ink2, CircleShape))
                        }
                    }
                }
                val hasText = item.linesCount > 0
                Column(Modifier.weight(1f)) {
                    if (hasText) RichText(remember(item, p, inlineCodeSize) { richLines(item.linesList, p, inlineCodeSize) }, body.copy(color = ink), codeSize = inlineCodeSize)
                    Blocks(item.childrenList, ink, Place.ITEM, level + 1, afterText = hasText)
                }
            }
        }
    }
}

@Composable
fun RichText(text: AnnotatedString, style: TextStyle, modifier: Modifier = Modifier, codeSize: TextUnit = 13.sp, maxLines: Int = Int.MAX_VALUE) {
    val bg = pal.soft
    val codes = remember(text) { text.getStringAnnotations(CODE, 0, text.length) }
    var layout by remember { mutableStateOf<TextLayoutResult?>(null) }
    Text(
        text, style = style, maxLines = maxLines, onTextLayout = { layout = it },
        modifier = if (codes.isEmpty()) modifier else modifier.drawBehind {
            val l = layout ?: return@drawBehind
            val half = codeSize.toPx() * 0.72f
            fun pad(beside: Char?) = (if (beside == null || beside.isWhitespace()) CODE_PAD.dp else CODE_PAD.dp / 2).toPx()
            for (a in codes) {
                if (a.end <= a.start || a.end > l.layoutInput.text.length) continue
                for (line in l.getLineForOffset(a.start)..l.getLineForOffset(a.end - 1)) {
                    val from = l.getLineStart(line)
                    val to = l.getLineEnd(line, visibleEnd = true)
                    val s = maxOf(a.start, from)
                    val e = minOf(a.end, to)
                    if (e <= s) continue
                    val x0 = l.getBoundingBox(s).left - pad(if (s > from) text[s - 1] else null)
                    val x1 = l.getBoundingBox(e - 1).right + pad(if (e < to) text[e] else null)
                    val mid = (l.getLineTop(line) + l.getLineBottom(line)) / 2
                    drawRoundRect(bg, Offset(x0, mid - half), Size(x1 - x0, half * 2), CornerRadius(6.dp.toPx()))
                }
            }
        },
    )
}

internal fun codeText(
    lines: List<String>,
    diff: Boolean,
    added: Color,
    removed: Color,
): AnnotatedString = buildAnnotatedString {
    lines.forEachIndexed { i, l ->
        if (i > 0) append('\n')
        if (diff) {
            val color = when {
                l.startsWith("+") && !fileHeader(l, '+') -> added
                l.startsWith("-") && !fileHeader(l, '-') -> removed
                else -> null
            }
            if (color != null) withStyle(SpanStyle(color = color)) { append(l) } else append(l)
        } else {
            append(l)
        }
    }
}

@Composable
private fun ReplyCode(b: MarkdownCodeBlock) {
    val copy = uiText()
    val p = pal
    val lines = remember(b.text) { b.text.split("\n") }
    val long = lines.size > FOLD_OVER
    var open by rememberSaveable { mutableStateOf(false) }
    val diff = b.lang == "diff" || b.lang == "patch"
    val shown = remember(lines, open, diff, p) {
        codeText(
            if (long && !open) lines.take(FOLD_SHOWN) else lines,
            diff,
            p.greenInk,
            p.red,
        )
    }
    Box(Modifier.fillMaxWidth().clip(Radii.R14).background(p.code)) {
        Column {
            Box(
                Modifier
                    .fillMaxWidth()
                    .graphicsLayer { compositingStrategy = CompositingStrategy.Offscreen }
                    .drawWithContent {
                        drawContent()
                        val fadeW = 44.dp.toPx()
                        val fadeH = 40.dp.toPx()
                        val startX = (size.width - fadeW).coerceAtLeast(0f)
                        if (size.width > startX && size.height > 0f) {
                            drawRect(
                                brush = Brush.horizontalGradient(
                                    0f to Color.Transparent,
                                    0.45f to Color.Black,
                                    1f to Color.Black,
                                    startX = startX,
                                    endX = size.width,
                                ),
                                topLeft = Offset(startX, 0f),
                                size = Size(size.width - startX, fadeH.coerceAtMost(size.height)),
                                blendMode = BlendMode.DstOut,
                            )
                        }
                    },
            ) {
                Text(
                    shown, style = T.mono13, color = p.ink, softWrap = false,
                    modifier = Modifier.horizontalScroll(rememberScrollState()).padding(start = 14.dp, end = 44.dp, top = 12.dp, bottom = 12.dp),
                )
            }
            if (long) Row(
                Modifier.fillMaxWidth().heightIn(min = 44.dp).tap { open = !open }.padding(horizontal = 14.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                ArrowText(if (open) copy(UiMessages.markdownCollapse()) else copy(UiMessages.markdownExpand()), p.link, T.s13b, down = !open, up = open)
                Spacer(Modifier.weight(1f))
                Text(copy(UiMessages.markdownLineCount(lines.size)), style = T.s13, color = p.ink2, maxLines = 1)
            }
        }
        Box(Modifier.matchParentSize(), contentAlignment = Alignment.TopEnd) { CopyButton(b.text) }
    }
}

private enum class Copied { NO, OK, FAILED }

internal fun copyText(context: Context, text: String): Boolean = try {
    context.getSystemService(ClipboardManager::class.java).setPrimaryClip(ClipData.newPlainText("code", text))
    true
} catch (_: RuntimeException) {
    false
}

@Composable
internal fun CopyButton(text: String) {
    val copy = uiText()
    val p = pal
    val context = LocalContext.current
    var state by remember { mutableStateOf(Copied.NO) }
    LaunchedEffect(state) {
        if (state != Copied.NO) {
            delay(1500)
            state = Copied.NO
        }
    }
    Box(Modifier.size(48.dp).tap { state = if (copyText(context, text)) Copied.OK else Copied.FAILED }, contentAlignment = Alignment.TopEnd) {
        Ic(
            when (state) { Copied.OK -> Lucide.Check; Copied.FAILED -> Lucide.X; Copied.NO -> Lucide.Copy }, 16.dp, p.ink2,
            Modifier.padding(top = 12.dp, end = 12.dp),
            contentDescription = when (state) { Copied.OK -> uiText(UiMessages.commonCopied()); Copied.FAILED -> copy(UiMessages.markdownCopyFailed()); Copied.NO -> copy(UiMessages.markdownCopyCode()) },
        )
    }
}

fun tableColumnWidths(preferred: List<Int>, viewport: Int, readable: Int): List<Int> {
    if (preferred.sum() <= viewport) return preferred
    val floors = preferred.map { minOf(it, readable) }
    val minimum = floors.sum()
    if (minimum > viewport) return preferred
    val capacity = preferred.sum() - minimum
    val extra = viewport - minimum
    val widths = preferred.indices.map { i -> floors[i] + ((preferred[i] - floors[i]).toLong() * extra / capacity).toInt() }.toMutableList()
    var remainder = viewport - widths.sum()
    for (i in widths.indices) if (remainder > 0 && widths[i] < preferred[i]) { widths[i]++; remainder-- }
    return widths
}

private fun Modifier.bleed(by: Dp): Modifier = if (by <= 0.dp) this else layout { measurable, constraints ->
    val x = by.roundToPx()
    val placed = measurable.measure(constraints.copy(minWidth = 0, maxWidth = if (constraints.hasBoundedWidth) constraints.maxWidth + 2 * x else constraints.maxWidth))
    layout((placed.width - 2 * x).coerceAtLeast(0), placed.height) { placed.place(-x, 0) }
}

private fun Modifier.fadeEnd(on: Boolean): Modifier = if (!on) this else graphicsLayer { compositingStrategy = CompositingStrategy.Offscreen }.drawWithContent {
    drawContent()
    val w = 32.dp.toPx()
    drawRect(
        Brush.horizontalGradient(listOf(Color.Black, Color.Transparent), startX = size.width - w, endX = size.width),
        topLeft = Offset(size.width - w, 0f), size = Size(w, size.height), blendMode = BlendMode.DstIn,
    )
}

@Composable
private fun TableBlock(t: MarkdownTable, color: Color, bleed: Dp) {
    val p = pal
    val columns = t.headCount
    if (columns == 0) return
    val rowCount = 1 + t.rowsCount
    val numeric = remember(t) { List(columns) { k -> k < t.numericCount && t.getNumeric(k) } }
    val heightsHolder = remember(t) { object { var values: List<Int> = emptyList() } }
    val scroll = rememberScrollState()
    val headStyle = ts(13.sp, lineHeight = 1.45f).copy(color = p.ink2)
    val cellStyle = ts(13.sp, lineHeight = 1.45f).copy(color = color)
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        val viewport = constraints.maxWidth
        Layout(
            modifier = Modifier.bleed(bleed).fadeEnd(scroll.canScrollForward).horizontalScroll(scroll).padding(horizontal = bleed).drawBehind {
                var y = 0f
                for (h in heightsHolder.values.dropLast(1)) {
                    y += h
                    drawLine(p.hair, Offset(0f, y - 0.25.dp.toPx()), Offset(size.width, y - 0.25.dp.toPx()), 0.5.dp.toPx())
                }
            },
            content = {
                for (ri in 0 until rowCount) for (ci in 0 until columns) {
                    val lines = if (ri == 0) {
                        t.getHead(ci).linesList
                    } else {
                        val r = t.getRows(ri - 1)
                        if (ci < r.cellsCount) r.getCells(ci).linesList else emptyList()
                    }
                    val rawAlign = if (ci < t.alignCount) t.getAlign(ci) else MarkdownTableAlign.MARKDOWN_TABLE_ALIGN_UNSPECIFIED
                    val align = when (rawAlign) {
                        MarkdownTableAlign.MARKDOWN_TABLE_ALIGN_CENTER -> TextAlign.Center
                        MarkdownTableAlign.MARKDOWN_TABLE_ALIGN_RIGHT -> TextAlign.Right
                        MarkdownTableAlign.MARKDOWN_TABLE_ALIGN_LEFT -> TextAlign.Left
                        else -> if (numeric[ci]) TextAlign.Right else TextAlign.Left
                    }
                    RichText(
                        remember(lines, p) { richLines(lines, p) },
                        (if (ri == 0) headStyle else cellStyle).copy(textAlign = align, fontFeatureSettings = if (numeric[ci]) "tnum" else null),
                    )
                }
            },
        ) { cells, constraints ->
            val gap = 24.dp.roundToPx()
            val pad = 8.dp.roundToPx()
            val preferred = List(columns) { ci ->
                (0 until rowCount).maxOf { ri -> cells[ri * columns + ci].maxIntrinsicWidth(Constraints.Infinity) }.coerceIn(34.dp.roundToPx(), 240.dp.roundToPx())
            }
            val widths = tableColumnWidths(preferred, viewport - gap * (columns - 1), 96.sp.roundToPx())
            val placed = cells.mapIndexed { i, cell -> cell.measure(Constraints.fixedWidth(widths[i % columns])) }
            val rowHeights = (0 until rowCount).map { ri -> (0 until columns).maxOf { ci -> placed[ri * columns + ci].height } + if (ri == 0) pad else 2 * pad }
            heightsHolder.values = rowHeights
            layout(constraints.constrainWidth(widths.sum() + gap * (columns - 1)), constraints.constrainHeight(rowHeights.sum())) {
                var y = 0
                for (ri in 0 until rowCount) {
                    var x = 0
                    for (ci in 0 until columns) {
                        placed[ri * columns + ci].placeRelative(x, y + if (ri == 0) 0 else pad)
                        x += widths[ci] + gap
                    }
                    y += rowHeights[ri]
                }
            }
        }
    }
}
