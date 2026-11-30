package io.github.lewin671.remoteagent.ui

import androidx.compose.ui.graphics.Color
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** Layout spacing, diff coloring, and table column width fitting for Compose Markdown rendering. */
class MarkdownTableTest {
    @Test fun diffColorsAddedAndRemovedLinesButNotFileHeaders() {
        val add = Color.Green
        val del = Color.Red
        val lines = listOf("--- a/x", "+++ b/x", "@@ -1 +1 @@", "-old", "+new", " same", "---n;", "+++n;")
        val text = codeText(lines, diff = true, add, del)
        assertEquals(lines.joinToString("\n"), text.text)
        assertEquals(listOf("-old" to del, "+new" to add, "---n;" to del, "+++n;" to add), text.spanStyles.map { text.text.substring(it.start, it.end) to it.item.color })
        assertTrue(codeText(lines, diff = false, add, del).spanStyles.isEmpty())
    }

    @Test fun compactTablesFitWithoutShrinkingNumbersAndWideTablesRemainScrollable() {
        assertEquals(listOf(210, 90, 60), tableColumnWidths(listOf(240, 90, 60), 360, 96))
        assertEquals(listOf(140, 140, 80), tableColumnWidths(listOf(240, 240, 80), 360, 96))
        assertEquals(listOf(60, 70), tableColumnWidths(listOf(60, 70), 360, 96))
        assertEquals(listOf(96, 96, 80), tableColumnWidths(listOf(240, 240, 80), 272, 96))
        assertEquals(List(6) { 120 }, tableColumnWidths(List(6) { 120 }, 320, 96))
        assertEquals(listOf(240, 160, 120), tableColumnWidths(listOf(240, 160, 120), 320, 192))
        val uneven = tableColumnWidths(listOf(239, 238, 120), 361, 96)
        assertEquals(361, uneven.sum()); assertTrue(uneven.all { it >= 96 })
    }

    private fun gaps(md: String, place: Place = Place.REPLY, afterText: Boolean = false) =
        spaced(parseMarkdownDocument(md).blocksList, place, afterText).map { it.first }

    @Test fun spaceBetweenBlocksIsTheFirstRuleThatFits() {
        assertEquals(listOf(0, 12, 8, 12, 12, 12), gaps("a\n\nb\n- c\n\nd\n\n```\nx\n```\n\n> q"))
        assertEquals(listOf(0, 24, 8, 16, 8, 16, 8), gaps("a\n# h1\nb\n### h3\nc\n\n**bold**\n\nd"))
        assertEquals(listOf(0, 12, 12, 16, 16), gaps("# a\n## b\n**c**\n\n**d**\n\n### e"))
        assertEquals(listOf(0, 24, 24), gaps("---\na\n\n---\n\n## b\n***\nc\n\n---"))
        assertEquals(listOf(0, 16, 16), gaps("| a | b |\n| --- | --- |\n| 1 | 2 |\n\nc\n\n### d"))
        assertEquals(listOf(0, 12, 12, 12), gaps("a\n## h\n- b\n\nc", Place.QUOTE))
        assertEquals(listOf(4, 8, 8, 4), gaps("- a\n\nb\n\n```\nx\n```\n- c", Place.ITEM, afterText = true))
        assertEquals(listOf(0, 8), gaps("```\nx\n```\n\nb", Place.ITEM))
    }
}
