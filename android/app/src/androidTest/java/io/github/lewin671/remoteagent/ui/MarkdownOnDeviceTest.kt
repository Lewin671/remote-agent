package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.core.proto.MarkdownBlock
import io.github.lewin671.remoteagent.core.proto.MarkdownSpan
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** Minimal on-device smoke test for the gomobile AAR JNI parseMarkdownDocument binding. */
class MarkdownOnDeviceTest {
    @Test fun corebindParsesMarkdownAndSafeLinksOnDevice() {
        val doc = parseMarkdownDocument("## 标题\n\n见 https://例子.测试/文档 和 \$x_1^2\$ 及 [本地](/tmp/a)")
        assertEquals(2, doc.blocksCount)
        assertEquals(MarkdownBlock.KindCase.HEADING, doc.getBlocks(0).kindCase)
        assertEquals(2, doc.getBlocks(0).heading.level)
        val spans = doc.getBlocks(1).paragraph.getLines(0).spansList
        assertTrue(spans.any { it.kindCase == MarkdownSpan.KindCase.LINK && it.link.href == "https://例子.测试/文档" })
        assertTrue(spans.any { it.kindCase == MarkdownSpan.KindCase.MATH && it.math.displayText == "x₁²" })
        assertTrue(spans.any { it.kindCase == MarkdownSpan.KindCase.REF && it.ref.target == "/tmp/a" })
    }
}
