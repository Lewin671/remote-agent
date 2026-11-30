// Bridge to Core's shared MarkdownDocument parser and pure layout helpers
// (block spacing, table column fitting, diff line classification) for RAMarkdownUI.
import Corebind
import Foundation
import RAProto
import SwiftProtobuf

/// Where a run of blocks sits, which decides the space between them.
public enum MarkdownPlace: Hashable, Sendable {
    case reply, quote, item
}

/// A block to draw: where it was among its siblings, and the space above it.
public struct MarkdownSpaced: Hashable, Sendable {
    /// The block's position before rules were dropped. It does not change
    /// while a reply grows, so it identifies the block's view.
    public let index: Int
    public let gap: Int
    public let block: PBMarkdownBlock
}

public enum MarkdownDiffLine: Hashable, Sendable {
    case added, removed, context
}

private func isDocSpace(_ c: Unicode.Scalar) -> Bool {
    switch c.value {
    case 0x20, 0x09...0x0D, 0xA0, 0x1680, 0x2000...0x200A, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF: true
    default: false
    }
}

private func fileHeader(_ l: [Unicode.Scalar], _ sign: Unicode.Scalar) -> Bool {
    l.count >= 3 && l[0] == sign && l[1] == sign && l[2] == sign && (l.count == 3 || isDocSpace(l[3]))
}

public enum Markdown {
    /// Code longer than this is cut to `foldShown` lines until it is opened.
    public static let foldOver = 16
    public static let foldShown = 12

    /// Parses standalone Markdown via Corebind (used for previews and standalone strings).
    public static func parse(_ md: String) -> PBMarkdownDocument {
        guard !md.isEmpty else { return PBMarkdownDocument() }
        var err: NSError?
        guard let data = CorebindParseMarkdown(md, &err) else {
            return PBMarkdownDocument()
        }
        return (try? PBMarkdownDocument(serializedBytes: data)) ?? PBMarkdownDocument()
    }

    /// Wraps plain localized fallback text into a single-paragraph PBMarkdownDocument without FFI parsing.
    public static func plain(_ text: String) -> PBMarkdownDocument {
        guard !text.isEmpty else { return PBMarkdownDocument() }
        return .with { doc in
            doc.blocks = [
                .with { block in
                    block.paragraph = .with { para in
                        para.lines = text.split(separator: "\n", omittingEmptySubsequences: false).map { line in
                            .with { l in
                                if !line.isEmpty {
                                    l.spans = [.with { $0.text = String(line) }]
                                }
                            }
                        }
                    }
                },
            ]
        }
    }

    /// Returns Core's pre-parsed document when populated, falling back to `parse(fallback)` for synthetic test models.
    public static func resolved(_ doc: PBMarkdownDocument, hasDocument: Bool, fallback: String) -> PBMarkdownDocument {
        hasDocument ? doc : parse(fallback)
    }

    private static func titled(_ b: PBMarkdownBlock) -> Bool {
        switch b.kind {
        case .heading?: true
        case .paragraph(let p)?: p.boldHeading
        default: false
        }
    }

    /// The blocks to draw, each with the space in points above it: the first
    /// row of §7's table that fits. A rule is not drawn, it only widens the
    /// space where it stood.
    public static func spaced(_ blocks: [PBMarkdownBlock], in place: MarkdownPlace, afterText: Bool = false) -> [MarkdownSpaced] {
        var out: [MarkdownSpaced] = []
        var prev: PBMarkdownBlock?
        var ruled = false
        for (index, b) in blocks.enumerated() {
            if case .rule? = b.kind {
                ruled = true
                continue
            }
            var isList = false
            if case .list? = b.kind { isList = true }
            let gap: Int
            switch place {
            case .item:
                gap = prev == nil && !afterText ? 0 : isList ? 4 : 8
            case .quote:
                gap = prev == nil ? 0 : 12
            case .reply:
                guard let prev else {
                    gap = 0
                    break
                }
                var afterHeading = false
                if case .heading? = prev.kind { afterHeading = true }
                var largeHeading = false
                if case .heading(let h)? = b.kind, h.level <= 2 { largeHeading = true }
                var afterTable = false
                if case .table? = prev.kind { afterTable = true }
                var afterParagraph = false
                if case .paragraph? = prev.kind { afterParagraph = true }
                if ruled {
                    gap = 24
                } else if afterHeading, titled(b) {
                    gap = 12
                } else if largeHeading {
                    gap = 24
                } else if titled(b) {
                    gap = 16
                } else if titled(prev) {
                    gap = 8
                } else if afterTable {
                    gap = 16
                } else if afterParagraph, isList {
                    gap = 8
                } else {
                    gap = 12
                }
            }
            out.append(MarkdownSpaced(index: index, gap: gap, block: b))
            prev = b
            ruled = false
        }
        return out
    }

    /// Fits a table that is a little too wide into the viewport by narrowing
    /// its long columns, never below a readable width; one that still does
    /// not fit keeps its widths and scrolls.
    public static func tableColumnWidths(preferred: [Int], viewport: Int, readable: Int) -> [Int] {
        let total = preferred.reduce(0, +)
        if total <= viewport { return preferred }
        let floors = preferred.map { min($0, readable) }
        let minimum = floors.reduce(0, +)
        if minimum > viewport { return preferred }
        let capacity = total - minimum
        let extra = viewport - minimum
        var widths = preferred.indices.map { floors[$0] + (preferred[$0] - floors[$0]) * extra / capacity }
        var remainder = viewport - widths.reduce(0, +)
        for i in widths.indices where remainder > 0 && widths[i] < preferred[i] {
            widths[i] += 1
            remainder -= 1
        }
        return widths
    }

    /// How a line of a `diff` or `patch` block is colored; the file headers are not.
    public static func diffLine(_ line: String) -> MarkdownDiffLine {
        let l = Array(line.unicodeScalars.prefix(4))
        if l.first == "+", !fileHeader(l, "+") { return .added }
        if l.first == "-", !fileHeader(l, "-") { return .removed }
        return .context
    }
}
