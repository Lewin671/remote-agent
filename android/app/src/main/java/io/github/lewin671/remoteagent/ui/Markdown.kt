package io.github.lewin671.remoteagent.ui

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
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
    buildAnnotatedString { appendSpans(spans, p, codeSize) }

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
        MarkdownSpan.KindCase.REF -> withStyle(SpanStyle(fontFamily = MonoFamily, fontSize = 13.sp, color = p.ink)) {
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
fun Markdown(doc: MarkdownDocument, modifier: Modifier = Modifier, bleed: Dp = 0.dp) {
    SelectionContainer(modifier) { Blocks(doc.blocksList, pal.ink, Place.REPLY, bleed = bleed) }
}

@Composable
fun Markdown(text: String, modifier: Modifier = Modifier, bleed: Dp = 0.dp) {
    val doc = remember(text) { parseMarkdownDocument(text) }
    Markdown(doc, modifier, bleed)
}

@Composable
internal fun ScheduleResultMarkdown(text: String) {
    val doc = remember(text) { parseMarkdownDocument(text) }
    ScheduleResultMarkdown(doc)
}

/** Keep whole blocks, except an oversize leading paragraph previews eight complete lines. */
@Composable
internal fun ScheduleResultMarkdown(doc: MarkdownDocument) {
    val copy = uiText()
    val rows = remember(doc) { spaced(doc.blocksList, Place.REPLY) }
    var expanded by remember(doc) { mutableStateOf(false) }
    val color = pal.ink
    val density = LocalDensity.current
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
                    var oversizeFirst = false
                    if (collapse) {
                        val probe = subcompose("probe-$index") {
                            Box(Modifier.clearAndSetSemantics {}.padding(top = gap.dp)) {
                                DisableSelection { Blocks(listOf(block), color, Place.REPLY) }
                            }
                        }.single().measure(childConstraints)
                        if (height + probe.height > limit) {
                            if (index > 0) break
                            oversizeFirst = true
                            clippedParagraph = block.kindCase == MarkdownBlock.KindCase.PARAGRAPH
                        }
                    }
                    val previewParagraph = clippedParagraph
                    val child = subcompose(index) {
                        Box(Modifier.padding(top = gap.dp)) {
                            if (previewParagraph && block.kindCase == MarkdownBlock.KindCase.PARAGRAPH) {
                                RichText(richLines(block.paragraph.linesList, pal), T.chat.copy(color = color), maxLines = 8)
                            } else {
                                Blocks(listOf(block), color, Place.REPLY)
                            }
                        }
                    }.single().measure(childConstraints)
                    placed += child; height += child.height; count++
                    if (oversizeFirst) break
                }
                if (count < rows.size || clippedParagraph) {
                    val more = subcompose("expand") {
                        Row(Modifier.heightIn(min = 44.dp).clickable { expanded = true }, verticalAlignment = Alignment.CenterVertically) {
                            Text(copy(UiMessages.markdownExpand()), style = T.s13, color = pal.link)
                            Ic(Lucide.ChevronDown, 14.dp, pal.link)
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
    val bodyStyle = if (wide) T.s15.copy(lineHeight = 24.3.sp) else T.chat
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
                        h.level <= 2 -> ts(20.sp, FontWeight.SemiBold, 1.35f).copy(color = color)
                        h.level == 3 -> ts(17.sp, FontWeight.SemiBold, 1.35f).copy(color = color)
                        else -> ts(15.sp, FontWeight.SemiBold, 1.35f).copy(color = p.ink2)
                    }
                    val codeSize = if (h.level <= 2) 17.sp else 15.sp
                    RichText(remember(h, p) { richText(h.spansList, p, codeSize) }, style, codeSize = codeSize)
                }
                MarkdownBlock.KindCase.CODE -> ReplyCode(b.code)
                MarkdownBlock.KindCase.QUOTE -> {
                    val bar = p.faint
                    Box(Modifier.fillMaxWidth().drawBehind { drawRect(bar, size = Size(2.dp.toPx(), size.height)) }.padding(start = 14.dp)) {
                        Blocks(b.quote.blocksList, p.ink, Place.QUOTE, level)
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
    val body = if (wide) T.s15.copy(lineHeight = 24.3.sp) else T.chat
    val inlineCodeSize = if (wide) 13.5.sp else CHAT_CODE
    val gutter = if (list.ordered && list.start + list.itemsCount - 1 >= 10) 28.dp else 20.dp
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
            val padX = 5.dp.toPx()
            val half = codeSize.toPx() * 0.72f
            for (a in codes) {
                if (a.end <= a.start || a.end > l.layoutInput.text.length) continue
                for (line in l.getLineForOffset(a.start)..l.getLineForOffset(a.end - 1)) {
                    val s = maxOf(a.start, l.getLineStart(line))
                    val e = minOf(a.end, l.getLineEnd(line, visibleEnd = true))
                    if (e <= s) continue
                    val x0 = l.getBoundingBox(s).left
                    val x1 = l.getBoundingBox(e - 1).right
                    val mid = (l.getLineTop(line) + l.getLineBottom(line)) / 2
                    drawRoundRect(bg, Offset(x0 - padX, mid - half), Size(x1 - x0 + padX * 2, half * 2), CornerRadius(6.dp.toPx()))
                }
            }
        },
    )
}

private val MonochromeKeywords = setOf(
    "as", "async", "await", "break", "case", "catch", "chan", "class", "const", "continue",
    "def", "default", "defer", "elif", "else", "enum", "export", "false", "finally", "fn",
    "for", "from", "fun", "func", "function", "go", "if", "impl", "import", "in", "interface",
    "internal", "is", "let", "loop", "map", "match", "mut", "nil", "null", "object", "override",
    "package", "private", "protected", "pub", "raise", "return", "select", "struct", "suspend",
    "switch", "throw", "throws", "trait", "true", "try", "type", "val", "var", "when", "while",
)

private fun Char.isIdentStart(): Boolean = this in 'a'..'z' || this in 'A'..'Z' || this == '_'
private fun Char.isIdentPart(): Boolean = isIdentStart() || this in '0'..'9'

private fun AnnotatedString.Builder.appendMonochromeLine(
    line: String,
    inBlockCommentInit: Boolean,
    comment: Color?,
    keyword: Color?,
    hashComments: Boolean,
): Boolean {
    var inBlock = inBlockCommentInit
    var i = 0
    val n = line.length
    while (i < n) {
        if (inBlock) {
            val close = line.indexOf("*/", i)
            if (close < 0) {
                if (comment != null) withStyle(SpanStyle(color = comment)) { append(line, i, n) }
                else append(line, i, n)
                return true
            }
            val end = close + 2
            if (comment != null) withStyle(SpanStyle(color = comment)) { append(line, i, end) }
            else append(line, i, end)
            inBlock = false
            i = end
            continue
        }
        val ch = line[i]
        if (ch == '/' && i + 1 < n && line[i + 1] == '/') {
            if (comment != null) withStyle(SpanStyle(color = comment)) { append(line, i, n) }
            else append(line, i, n)
            return false
        }
        if (ch == '/' && i + 1 < n && line[i + 1] == '*') {
            inBlock = true
            continue
        }
        if (hashComments && ch == '#' && (i == 0 || line[i - 1].isWhitespace()) && !(i + 1 < n && line[i + 1] == '[')) {
            if (comment != null) withStyle(SpanStyle(color = comment)) { append(line, i, n) }
            else append(line, i, n)
            return false
        }
        if (ch == '"' || ch == '\'' || ch == '`') {
            var j = i + 1
            while (j < n) {
                if (line[j] == '\\' && ch != '`') {
                    j += 2
                    continue
                }
                if (line[j] == ch) {
                    j++
                    break
                }
                j++
            }
            append(line, i, j.coerceAtMost(n))
            i = j.coerceAtMost(n)
            continue
        }
        if (ch.isIdentStart()) {
            var j = i + 1
            while (j < n && line[j].isIdentPart()) j++
            val word = line.substring(i, j)
            if (keyword != null && word in MonochromeKeywords) {
                withStyle(SpanStyle(color = keyword)) { append(word) }
            } else {
                append(word)
            }
            i = j
            continue
        }
        append(ch)
        i++
    }
    return inBlock
}

internal fun codeText(
    lines: List<String>,
    diff: Boolean,
    added: Color,
    removed: Color,
    comment: Color? = null,
    keyword: Color? = null,
    lang: String = "",
): AnnotatedString = buildAnnotatedString {
    val highlight = !diff && (comment != null || keyword != null)
    val hashComments = lang.lowercase() !in setOf("c", "cpp", "c++", "cc", "cxx", "h", "hpp", "cs", "csharp", "css", "html", "markdown", "md")
    var inBlockComment = false
    lines.forEachIndexed { i, l ->
        if (i > 0) append('\n')
        if (diff) {
            val color = when {
                l.startsWith("+") && !fileHeader(l, '+') -> added
                l.startsWith("-") && !fileHeader(l, '-') -> removed
                else -> null
            }
            if (color != null) withStyle(SpanStyle(color = color)) { append(l) } else append(l)
        } else if (highlight) {
            inBlockComment = appendMonochromeLine(l, inBlockComment, comment, keyword, hashComments)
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
    val shown = remember(lines, open, diff, b.lang, p) {
        codeText(
            if (long && !open) lines.take(FOLD_SHOWN) else lines,
            diff,
            p.greenInk,
            p.red,
            comment = p.ink2,
            keyword = p.link,
            lang = b.lang,
        )
    }
    Box(Modifier.fillMaxWidth().clip(Radii.R14).background(p.code)) {
        Column {
            Text(
                shown, style = T.mono13.copy(lineHeight = 20.5.sp), color = p.ink, softWrap = false,
                modifier = Modifier.horizontalScroll(rememberScrollState()).padding(start = 16.dp, end = 46.dp, top = 12.dp, bottom = 12.dp),
            )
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
    Box(Modifier.size(44.dp).tap { state = if (copyText(context, text)) Copied.OK else Copied.FAILED }, contentAlignment = Alignment.TopEnd) {
        Box(Modifier.fillMaxWidth().height(34.dp).background(Brush.horizontalGradient(0f to p.code.copy(alpha = 0f), 0.4f to p.code)))
        Ic(
            when (state) { Copied.OK -> Lucide.Check; Copied.FAILED -> Lucide.X; Copied.NO -> Lucide.Copy }, 16.dp, p.ink2,
            Modifier.padding(top = 9.dp, end = 12.dp),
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
    var heights by remember(t) { mutableStateOf(emptyList<Int>()) }
    val scroll = rememberScrollState()
    val headStyle = T.s12.copy(color = p.ink2)
    val cellStyle = ts(13.sp, lineHeight = 1.45f).copy(color = color)
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        val viewport = constraints.maxWidth
        Layout(
            modifier = Modifier.bleed(bleed).fadeEnd(scroll.canScrollForward).horizontalScroll(scroll).padding(horizontal = bleed).drawBehind {
                var y = 0f
                for (h in heights.dropLast(1)) {
                    y += h
                    drawLine(p.hair, Offset(0f, y - 0.5.dp.toPx()), Offset(size.width, y - 0.5.dp.toPx()), 1.dp.toPx())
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
            heights = rowHeights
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
