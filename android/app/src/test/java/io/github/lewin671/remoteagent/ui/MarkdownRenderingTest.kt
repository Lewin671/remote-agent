package io.github.lewin671.remoteagent.ui

import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.style.TextDecoration
import io.github.lewin671.remoteagent.core.proto.MarkdownLine
import io.github.lewin671.remoteagent.core.proto.MarkdownLinkSpan
import io.github.lewin671.remoteagent.core.proto.MarkdownSpan
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Corebind parseMarkdown smoke and AnnotatedString styling for links, inline code chips, and math. */
class MarkdownRenderingTest {
    @Test fun destinationsRenderWithoutStrayParenthesesAndUnsafeTargetsStayInert() {
        val doc = parseMarkdownDocument("[x](<https://example.com/a(b(c))> \"title\") [y](javascript:alert(1)) [z](https://en.wikipedia.org/wiki/Foo_(bar))")
        val lines = doc.getBlocks(0).paragraph.linesList
        for (palette in listOf(PalettesGenerated.blueLight, PalettesGenerated.blueDark)) {
            val rendered = richLines(lines, palette)
            assertEquals("x y z", rendered.text)
            val links = rendered.getLinkAnnotations(0, rendered.length)
            assertEquals(2, links.size)
            assertEquals("https://example.com/a(b(c))", (links[0].item as LinkAnnotation.Url).url)
            assertEquals(TextDecoration.Underline, (links[0].item as LinkAnnotation.Url).styles?.style?.textDecoration)
            assertEquals("x", rendered.text.substring(links[0].start, links[0].end))
            assertEquals("https://en.wikipedia.org/wiki/Foo_(bar)", (links[1].item as LinkAnnotation.Url).url)
            assertEquals("z", rendered.text.substring(links[1].start, links[1].end))

            // Defense in depth: non-http(s) href on a crafted Link span is never turned into a LinkAnnotation.
            val crafted = listOf(
                MarkdownLine.newBuilder()
                    .addSpans(MarkdownSpan.newBuilder().setLink(MarkdownLinkSpan.newBuilder().setText("bad").setHref("javascript:alert(1)")))
                    .build(),
            )
            assertTrue(richLines(crafted, palette).getLinkAnnotations(0, 3).isEmpty())
        }
    }

    @Test fun codeChipsAndMathSpansCarryExpectedAnnotationsAndStyles() {
        for (palette in listOf(PalettesGenerated.blueLight, PalettesGenerated.blueDark)) {
            val doc = parseMarkdownDocument("``x`|y`` and \$x_1 + y^2\$")
            val rendered = richLines(doc.getBlocks(0).paragraph.linesList, palette)
            assertEquals("x`|y and x₁ + y²", rendered.text)
            assertEquals(1, rendered.getStringAnnotations("code", 0, rendered.length).size)
            val formulas = rendered.spanStyles.filter { it.item.background == palette.soft }
            assertEquals(1, formulas.size)
            val formula = formulas.single()
            assertEquals("x₁ + y²", rendered.text.substring(formula.start, formula.end))
            assertNull(formula.item.fontFamily)
        }
    }

    @Test fun monochromeCodeHighlightingUsesOnlyPaletteLinkAndInk2() {
        for (palette in listOf(PalettesGenerated.blueDark, PalettesGenerated.wineLight)) {
            val lines = listOf(
                "// internal/handler/handler.go",
                "func New(url string) *Handler {",
                "    return &Handler{base: \"https://example.com/api\"}",
                "}",
            )
            val rendered = codeText(
                lines,
                diff = false,
                added = palette.greenInk,
                removed = palette.red,
                comment = palette.ink2,
                keyword = palette.link,
                lang = "go",
            )
            val spans = rendered.spanStyles.map { rendered.text.substring(it.start, it.end) to it.item.color }
            assertEquals(
                listOf(
                    "// internal/handler/handler.go" to palette.ink2,
                    "func" to palette.link,
                    "return" to palette.link,
                ),
                spans,
            )
        }
    }
}
