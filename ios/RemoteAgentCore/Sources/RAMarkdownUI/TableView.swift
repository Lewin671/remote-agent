import RACore
import RAMarkdown
import RAProto
import SwiftUI

private struct CellAlignment: LayoutValueKey {
    static let defaultValue: CGFloat = 0
}

struct TableLayout: Layout {
    let columns: Int
    let rows: Int
    let viewport: CGFloat
    let gap: CGFloat
    let pad: CGFloat
    let minWidth: CGFloat
    let maxWidth: CGFloat
    let readable: CGFloat
    var diagnosticEntity: UInt64 = 0

    struct Metrics {
        var widths: [CGFloat] = []
        var heights: [CGFloat] = []
        var size: CGSize = .zero
    }

    func makeCache(subviews: Subviews) -> Metrics? { nil }

    private func metrics(_ subviews: Subviews, _ cache: inout Metrics?) -> Metrics {
        if let cache { return cache }
        guard columns > 0, rows > 0, subviews.count >= rows * columns else { return Metrics() }
        let preferred = (0..<columns).map { ci -> Int in
            var widest: CGFloat = 0
            for ri in 0..<rows { widest = max(widest, subviews[ri * columns + ci].sizeThatFits(.unspecified).width) }
            return Int(min(max(widest, minWidth), maxWidth).rounded(.up))
        }
        let gaps = gap * CGFloat(columns - 1)
        let room = viewport.isFinite ? Int(max(0, viewport - gaps).rounded(.down)) : Int.max
        let widths = Markdown.tableColumnWidths(preferred: preferred, viewport: room, readable: Int(readable.rounded())).map { CGFloat($0) }
        let heights = (0..<rows).map { ri -> CGFloat in
            var highest: CGFloat = 0
            for ci in 0..<columns {
                highest = max(highest, subviews[ri * columns + ci].sizeThatFits(ProposedViewSize(width: widths[ci], height: nil)).height)
            }
            return highest + (ri == 0 ? pad : 2 * pad)
        }
        let m = Metrics(widths: widths, heights: heights, size: CGSize(width: widths.reduce(0, +) + gaps, height: heights.reduce(0, +)))
        cache = m
        return m
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout Metrics?) -> CGSize {
        let pass = ChatDiagnosticRing.shared.beginLayout(.tableSize, entity: diagnosticEntity)
        defer { ChatDiagnosticRing.shared.endLayout(pass) }
        return metrics(subviews, &cache).size
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout Metrics?) {
        let pass = ChatDiagnosticRing.shared.beginLayout(.tablePlace, entity: diagnosticEntity)
        defer { ChatDiagnosticRing.shared.endLayout(pass) }
        let m = metrics(subviews, &cache)
        guard !m.widths.isEmpty else { return }
        var y = bounds.minY
        for ri in 0..<rows {
            var x = bounds.minX
            for ci in 0..<columns {
                let cell = subviews[ri * columns + ci]
                let width = m.widths[ci]
                let size = cell.sizeThatFits(ProposedViewSize(width: width, height: nil))
                cell.place(
                    at: CGPoint(x: x + (width - size.width) * cell[CellAlignment.self], y: y + (ri == 0 ? 0 : pad)),
                    proposal: ProposedViewSize(width: width, height: nil))
                x += width + gap
            }
            y += m.heights[ri]
            let line = rows * columns + ri
            if ri < rows - 1, line < subviews.count {
                subviews[line].place(at: CGPoint(x: bounds.minX, y: y - 0.5), proposal: ProposedViewSize(width: m.size.width, height: 0.5))
            }
        }
    }
}

struct TableView: View, Equatable {
    let table: PBMarkdownTable
    let tone: MarkdownTone
    let bleed: CGFloat
    let look: Look

    private var theme: MarkdownTheme { look.theme }
    private var scale: CGFloat { look.scale }
    @State private var viewport = CGFloat.infinity
    @State private var more = false
    @Environment(\.chatDiagnosticEntity) private var diagnosticEntity

    nonisolated static func == (a: TableView, b: TableView) -> Bool {
        a.table == b.table && a.tone == b.tone && a.bleed == b.bleed && a.look == b.look
    }

    var body: some View {
        let entity = diagnosticEntity
        let columns = table.head.count
        let rowCount = 1 + table.rows.count
        let numeric = (0..<columns).map { k in k < table.numeric.count && table.numeric[k] }
        let scroll = ScrollView(.horizontal, showsIndicators: false) {
            TableLayout(
                columns: columns, rows: rowCount, viewport: viewport, gap: theme.tableColumnGap, pad: theme.tableRowPadding,
                minWidth: theme.tableCellMinWidth, maxWidth: theme.tableCellMaxWidth, readable: theme.tableReadableWidth * scale, diagnosticEntity: entity
            ) {
                ForEach(0..<rowCount, id: \.self) { ri in
                    ForEach(0..<columns, id: \.self) { ci in
                        let lines: [PBMarkdownLine] = if ri == 0 {
                            table.head[ci].lines
                        } else {
                            ci < table.rows[ri - 1].cells.count ? table.rows[ri - 1].cells[ci].lines : []
                        }
                        let rawAlign = ci < table.align.count ? table.align[ci] : .unspecified
                        cell(ri, lines, rawAlign, numeric[ci])
                    }
                }
                ForEach(0..<max(0, rowCount - 1), id: \.self) { _ in
                    Rectangle().fill(theme.line).frame(height: 0.5).accessibilityHidden(true)
                }
            }
            .padding(.horizontal, bleed)
        }
        .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
        .onGeometryChange(for: CGFloat.self) { g in ChatDiagnosticRing.shared.measure(.tableViewport, entity: entity) { g.size.width } } action: {
            let width = max(0, $0 - 2 * bleed)
            ChatDiagnosticRing.shared.record(.tableViewport, entity: entity, Double(width), Double($0))
            viewport = width
        }
        Group {
            if #available(iOS 18.0, macOS 15.0, *) {
                scroll
                    .onScrollGeometryChange(for: Bool.self) { $0.contentOffset.x + $0.containerSize.width < $0.contentSize.width - 1 } action: { _, new in
                        ChatDiagnosticRing.shared.record(.tableMore, entity: entity, new ? 1 : 0); more = new
                    }
                    .mask { fade }
            } else {
                scroll
            }
        }
        .padding(.horizontal, -bleed)
    }

    private var fade: some View {
        HStack(spacing: 0) {
            Rectangle()
            LinearGradient(colors: [.black, .black.opacity(more ? 0 : 1)], startPoint: .leading, endPoint: .trailing).frame(width: 32)
        }
    }

    private func cell(_ row: Int, _ lines: [PBMarkdownLine], _ align: PBMarkdownTableAlign, _ numeric: Bool) -> some View {
        let side: PBMarkdownTableAlign = switch align {
        case .left, .center, .right: align
        default: numeric ? .right : .left
        }
        let textAlignment: TextAlignment = switch side {
        case .center: .center
        case .right: .trailing
        default: .leading
        }
        let spec = row == 0
            ? TextSpec(
                size: theme.tableHeadSize, lineHeight: 1.5, color: theme.muted, codeSize: theme.tableHeadSize,
                alignment: textAlignment, tabular: numeric)
            : TextSpec(
                size: theme.tableCellSize, lineHeight: theme.tableLineHeight, color: theme.color(tone), codeSize: theme.tableCellSize,
                alignment: textAlignment, tabular: numeric)
        return InlineText(lines: lines, spec: spec, look: look)
            .equatable()
            .layoutValue(key: CellAlignment.self, value: side == .left ? 0 : side == .center ? 0.5 : 1)
            .accessibilityAddTraits(row == 0 ? .isHeader : [])
    }
}
