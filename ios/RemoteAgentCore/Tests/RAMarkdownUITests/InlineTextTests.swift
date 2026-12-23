import RAMarkdown
import RAProto
import SwiftUI
import Testing

@testable import RAMarkdownUI

@Suite(.timeLimit(.minutes(2))) @MainActor struct InlineTextTests {
    @Test func destinationsRenderWithoutStrayParenthesesAndUnsafeTargetsStayInert() {
        let doc = Markdown.parse("[x](<https://example.com/a(b(c))> \"title\") [y](javascript:alert(1)) [z](https://en.wikipedia.org/wiki/Foo_(bar))")
        let lines = doc.blocks[0].paragraph.lines
        for scheme in [ColorScheme.light, .dark] {
            let theme = MarkdownTheme.standard(for: scheme)
            let spec = theme.body(.primary)
            let look = Look(theme: theme, scale: 1)
            for chips in [false, true] {
                let builder = InlineText(lines: lines, spec: spec, look: look).build(chips: chips)
                var rendered = AttributedString()
                for piece in builder.pieces {
                    switch piece {
                    case .plain(let a), .code(let a): rendered += a
                    }
                }
                #expect(String(rendered.characters) == "x y z")
                let links = rendered.runs.filter { $0.link != nil }
                #expect(links.count == 2)
                #expect(links.map { $0.link?.absoluteString } == ["https://example.com/a(b(c))", "https://en.wikipedia.org/wiki/Foo_(bar)"])
                #expect(links.map { String(rendered[$0.range].characters) } == ["x", "z"])
            }

            // Defense in depth: crafted Link span with javascript: scheme never attaches a URL.
            let crafted: [PBMarkdownLine] = [
                .with { line in
                    line.spans = [.with { $0.link = .with { $0.text = "bad"; $0.href = "javascript:alert(1)" } }]
                },
            ]
            let built = InlineText(lines: crafted, spec: spec, look: look).build(chips: true)
            var attr = AttributedString()
            for piece in built.pieces {
                if case .plain(let a) = piece { attr += a }
            }
            #expect(attr.runs.allSatisfy { $0.link == nil })
        }
    }

    @Test func codeChipsAndMathSpansCarryExpectedStyles() {
        for scheme in [ColorScheme.light, .dark] {
            let theme = MarkdownTheme.standard(for: scheme)
            let spec = theme.body(.primary)
            let look = Look(theme: theme, scale: 1)
            let doc = Markdown.parse("a `b` d and $x_1 + y^2$")
            let lines = doc.blocks[0].paragraph.lines
            let builder = InlineText(lines: lines, spec: spec, look: look).build(chips: true)
            #expect(builder.hasChips)
            var rendered = AttributedString()
            for piece in builder.pieces {
                switch piece {
                case .plain(let a), .code(let a): rendered += a
                }
            }
            #expect(String(rendered.characters) == "a b d and x₁ + y²")
            let formulas = rendered.runs.filter { $0.swiftUI.backgroundColor == theme.chip }
            #expect(formulas.count == 1)
            #expect(formulas.map { String(rendered[$0.range].characters) } == ["x₁ + y²"])
        }
    }

    @Test func sameHueCodeHighlightAndLinkUnderline() {
        for scheme in [ColorScheme.light, .dark] {
            let theme = MarkdownTheme.standard(for: scheme)
            let look = Look(theme: theme, scale: 1)

            // Links carry `theme.link` foreground and a 0.45-alpha underline.
            let linkDoc = Markdown.parse("See [docs](https://example.com) now")
            let built = InlineText(lines: linkDoc.blocks[0].paragraph.lines, spec: theme.body(.primary), look: look).build(chips: true)
            var rendered = AttributedString()
            for piece in built.pieces {
                if case .plain(let a) = piece { rendered += a }
            }
            let linkRun = rendered.runs.first { $0.link != nil }
            #expect(linkRun != nil)
            #expect(linkRun?.swiftUI.foregroundColor == theme.link)
            #expect(linkRun?.swiftUI.underlineStyle != nil)

            // Same-hue code highlighting: keywords -> theme.link, comments -> theme.secondary, strings/code -> theme.text.
            let src = "func greet() -> String {\n    // comment with return\n    return \"if not keyword\"\n}"
            let block = CodeBlockView(lang: "swift", text: src, look: look)
            let lines = src.split(separator: "\n", omittingEmptySubsequences: false)[...]
            let highlighted = block.highlightSameHue(lines)
            var runColors: [String: Color?] = [:]
            for run in highlighted.runs {
                let slice = String(highlighted[run.range].characters)
                if slice == "func" || slice == "return" {
                    runColors[slice] = run.swiftUI.foregroundColor
                } else if slice.contains("// comment") {
                    runColors["comment"] = run.swiftUI.foregroundColor
                } else if slice.contains("\"if not keyword\"") {
                    runColors["string"] = run.swiftUI.foregroundColor
                }
            }
            #expect(runColors["func"] == theme.link)
            #expect(runColors["return"] == theme.link)
            #expect(runColors["comment"] == theme.secondary)
            #expect(runColors["string"] == theme.text)
        }
    }
}
