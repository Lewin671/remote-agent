// An agent's reply, drawn from Core's pre-parsed PBMarkdownDocument: docs/design-system.md §7.
import RAMarkdown
import RAProto
import SwiftUI

/// An agent's reply as Markdown. Only http(s) links can be opened.
public struct MarkdownView: View {
    private let blocks: [PBMarkdownBlock]
    private let tone: MarkdownTone
    private let bleed: CGFloat
    private let selectable: Bool

    @Environment(\.markdownTheme) private var custom
    @Environment(\.colorScheme) private var scheme
    @Environment(\.openURL) private var openURL
    @ScaledMetric(relativeTo: .body) private var scale: CGFloat = 1

    public init(_ doc: PBMarkdownDocument, tone: MarkdownTone = .primary, bleed: CGFloat = 0, selectable: Bool = true) {
        self.init(blocks: doc.blocks, tone: tone, bleed: bleed, selectable: selectable)
    }

    public init(_ text: String, tone: MarkdownTone = .primary, bleed: CGFloat = 0, selectable: Bool = true) {
        self.init(blocks: Markdown.parse(text).blocks, tone: tone, bleed: bleed, selectable: selectable)
    }

    public init(blocks: [PBMarkdownBlock], tone: MarkdownTone = .primary, bleed: CGFloat = 0, selectable: Bool = true) {
        self.blocks = blocks
        self.tone = tone
        self.bleed = bleed
        self.selectable = selectable
    }

    public var body: some View {
        let outer = openURL
        BlockStack(blocks: blocks, place: .reply, tone: tone, bleed: bleed, look: Look(theme: custom ?? .standard(for: scheme), scale: scale))
            .equatable()
            .environment(\.openURL, OpenURLAction { url in
                guard isWebLink(url) else { return .discarded }
                outer(url)
                return .handled
            })
            .modifier(Selection(on: selectable))
    }
}

private struct Selection: ViewModifier {
    let on: Bool

    func body(content: Content) -> some View {
        if on { content.textSelection(.enabled) } else { content.textSelection(.disabled) }
    }
}

struct BlockStack: View, Equatable {
    let blocks: [PBMarkdownBlock]
    let place: MarkdownPlace
    var afterText = false
    let tone: MarkdownTone
    var level = 0
    var bleed: CGFloat = 0
    let look: Look

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            ForEach(Markdown.spaced(blocks, in: place, afterText: afterText), id: \.index) { row in
                BlockView(block: row.block, tone: tone, level: level, bleed: place == .reply ? bleed : 0, look: look)
                    .equatable()
                    .padding(.top, CGFloat(row.gap))
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

struct BlockView: View, Equatable {
    let block: PBMarkdownBlock
    let tone: MarkdownTone
    let level: Int
    let bleed: CGFloat
    let look: Look

    var body: some View {
        let theme = look.theme
        switch block.kind {
        case .paragraph(let p)?:
            InlineText(lines: p.lines, spec: theme.body(tone), look: look)
        case .heading(let h)?:
            InlineText(spans: h.spans, spec: theme.heading(Int(h.level), tone), look: look)
                .accessibilityAddTraits(.isHeader)
        case .code(let c)?:
            CodeBlockView(lang: c.lang, text: c.text, look: look).equatable()
        case .quote(let q)?:
            BlockStack(blocks: q.blocks, place: .quote, tone: .secondary, level: level, look: look)
                .padding(.leading, 14)
                .overlay(alignment: .leading) { Rectangle().fill(theme.track).frame(width: 2) }
        case .list(let l)?:
            ListView(list: l, tone: tone, level: level, look: look)
        case .table(let t)?:
            TableView(table: t, tone: tone, bleed: bleed, look: look).equatable()
        case .rule?, nil:
            EmptyView()
        }
    }
}

extension MarkdownTheme {
    func body(_ tone: MarkdownTone) -> TextSpec {
        TextSpec(size: bodySize, lineHeight: bodyLineHeight, color: color(tone), codeSize: inlineCodeSize)
    }

    func heading(_ level: Int, _ tone: MarkdownTone) -> TextSpec {
        let large = level <= 2
        let size = headingSizes[large ? 0 : level == 3 ? 1 : 2]
        return TextSpec(
            size: size, weight: .semibold, lineHeight: headingLineHeight, color: level <= 3 ? color(tone) : muted,
            codeSize: large ? largeCodeSize : inlineCodeSize)
    }
}

private struct ListView: View {
    let list: PBMarkdownList
    let tone: MarkdownTone
    let level: Int
    let look: Look

    private var theme: MarkdownTheme { look.theme }
    private var scale: CGFloat { look.scale }

    var body: some View {
        let start = Int(list.start)
        let gutter: CGFloat = list.ordered && start + list.items.count - 1 >= 10 ? 28 : 20
        VStack(alignment: .leading, spacing: list.loose ? 8 : 4) {
            ForEach(Array(list.items.enumerated()), id: \.offset) { n, item in
                let isDone = item.task == .done
                let hasTask = isDone || item.task == .todo
                let ink: MarkdownTone = isDone ? .muted : tone
                let hasText = !item.lines.isEmpty
                HStack(alignment: .top, spacing: 0) {
                    marker(n, start: start, item: item)
                        .frame(width: gutter, height: theme.bodySize * theme.bodyLineHeight * scale, alignment: hasTask ? .leading : .center)
                    VStack(alignment: .leading, spacing: 0) {
                        if hasText { InlineText(lines: item.lines, spec: theme.body(ink), look: look).equatable() }
                        BlockStack(blocks: item.children, place: .item, afterText: hasText, tone: ink, level: level + 1, look: look).equatable()
                    }
                }
            }
        }
    }

    @ViewBuilder private func marker(_ n: Int, start: Int, item: PBMarkdownListItem) -> some View {
        if item.task == .done || item.task == .todo {
            let done = item.task == .done
            IconView(
                icon: done ? .boxChecked : .box, size: theme.bodySize * scale, color: theme.muted,
                label: done ? theme.strings.taskDone : theme.strings.taskTodo)
        } else if list.ordered {
            Text(verbatim: "\(start + n).")
                .font(.system(size: theme.bodySize * scale))
                .monospacedDigit()
                .foregroundStyle(theme.muted)
                .lineLimit(1)
                .lineBox(height: theme.bodySize * theme.bodyLineHeight * scale, fontSize: theme.bodySize * scale)
                .fixedSize()
                .frame(width: 0, alignment: .trailing)
                .padding(.trailing, 6)
                .frame(maxWidth: .infinity, alignment: .trailing)
                .textSelection(.disabled)
        } else {
            Group {
                if level == 0 {
                    Circle().fill(theme.muted)
                } else {
                    Circle().strokeBorder(theme.muted, lineWidth: 1)
                }
            }
            .frame(width: 5, height: 5)
            .accessibilityHidden(true)
        }
    }
}
