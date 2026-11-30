import Foundation
import RAProto
import Testing

@testable import RAMarkdown

/// Corebind Markdown bridge smoke and SwiftUI layout helpers (spacing, diff line classification, column fitting).
@Suite(.timeLimit(.minutes(2))) struct ParserTests {
    @Test func corebindParseSmokeAndWebLinkSafety() {
        let doc = Markdown.parse("## 标题 `code`\n\n[a](https://a.b) [b](/tmp/x) [c](javascript:void) $x_1^2$")
        #expect(doc.blocks.count == 2)
        guard case .heading(let h)? = doc.blocks[0].kind else {
            Issue.record("expected heading block")
            return
        }
        #expect(h.level == 2)
        guard case .paragraph(let p)? = doc.blocks[1].kind, p.lines.count == 1 else {
            Issue.record("expected single-line paragraph")
            return
        }
        var hrefs: [String] = []
        var refs: [String] = []
        for s in p.lines[0].spans {
            switch s.kind {
            case .link(let l)?: hrefs.append(l.href)
            case .ref(let r)?: refs.append(r.target)
            default: break
            }
        }
        #expect(hrefs == ["https://a.b"])
        #expect(refs == ["/tmp/x", "javascript:void"])
    }

    @Test func diffColorsAddedAndRemovedLinesButNotFileHeaders() {
        let lines = ["--- a/x", "+++ b/x", "@@ -1 +1 @@", "-old", "+new", " same", "---n;", "+++n;", "---", "+++", ""]
        #expect(lines.map(Markdown.diffLine) == [.context, .context, .context, .removed, .added, .context, .removed, .added, .context, .context, .context])
    }

    @Test func compactTablesFitWithoutShrinkingNumbersAndWideTablesRemainScrollable() {
        func widths(_ preferred: [Int], _ viewport: Int, _ readable: Int) -> [Int] {
            Markdown.tableColumnWidths(preferred: preferred, viewport: viewport, readable: readable)
        }
        #expect(widths([240, 90, 60], 360, 96) == [210, 90, 60])
        #expect(widths([240, 240, 80], 360, 96) == [140, 140, 80])
        #expect(widths([60, 70], 360, 96) == [60, 70])
        #expect(widths([240, 240, 80], 272, 96) == [96, 96, 80])
        #expect(widths(Array(repeating: 120, count: 6), 320, 96) == Array(repeating: 120, count: 6))
        #expect(widths([240, 160, 120], 320, 192) == [240, 160, 120])
        let uneven = widths([239, 238, 120], 361, 96)
        #expect(uneven.reduce(0, +) == 361)
        #expect(uneven.allSatisfy { $0 >= 96 })
    }

    private func gaps(_ md: String, _ place: MarkdownPlace = .reply, afterText: Bool = false) -> [Int] {
        Markdown.spaced(Markdown.parse(md).blocks, in: place, afterText: afterText).map(\.gap)
    }

    @Test func spaceBetweenBlocksIsTheFirstRuleThatFits() {
        #expect(gaps("a\n\nb\n- c\n\nd\n\n```\nx\n```\n\n> q") == [0, 12, 8, 12, 12, 12])
        #expect(gaps("a\n# h1\nb\n### h3\nc\n\n**bold**\n\nd") == [0, 24, 8, 16, 8, 16, 8])
        #expect(gaps("# a\n## b\n**c**\n\n**d**\n\n### e") == [0, 12, 12, 16, 16])
        #expect(gaps("---\na\n\n---\n\n## b\n***\nc\n\n---") == [0, 24, 24])
        #expect(gaps("| a | b |\n| --- | --- |\n| 1 | 2 |\n\nc\n\n### d") == [0, 16, 16])
        #expect(gaps("a\n## h\n- b\n\nc", .quote) == [0, 12, 12, 12])
        #expect(gaps("- a\n\nb\n\n```\nx\n```\n- c", .item, afterText: true) == [4, 8, 8, 4])
        #expect(gaps("```\nx\n```\n\nb", .item) == [0, 8])
    }

    @Test func aBlocksIndexDoesNotMoveAsTheReplyGrows() {
        let full = "# 标题\n\n第一段\n\n---\n\n- 一\n- 二\n\n```sh\nls\n```\n\n| a | b |\n| --- | --- |\n| 1 | 2 |\n\n结尾"
        let whole = Markdown.spaced(Markdown.parse(full).blocks, in: .reply)
        #expect(whole.map(\.index) == [0, 1, 3, 4, 5, 6])
    }
}
