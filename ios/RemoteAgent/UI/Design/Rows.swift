// The rows of design-system §6: a session that goes on (「会话行」), one
// that has ended, a row of the grey list of what waits, and the section
// titles between them. Layout only: what they say is RACore's
// (`sessionRowText`, `endedRowText`, `pendingRowText`), and what a tap does
// is the caller's. Each takes the whole width; the line under a row starts
// where its text does.
import RACore
import RAProto
import SwiftUI

/// The gutter of a row: the status graphic's column, so that titles line up with or without one.
struct Gutter: DynamicProperty {
    @ScaledMetric(relativeTo: .body) var width: CGFloat = 26
}

/// A session that has not ended: the status graphic, the title (17 / 600)
/// with the time at the right, 「状态 · 预览」 (15, `ink2`, at most two
/// lines), and a third line (13) only when there is something to say: the
/// CLI's mark where the list uses more than one CLI, then words.
struct SessionRowLayout: View {
    let mark: StatusKind?
    let title: String
    let time: String
    let second: String
    var third = ""
    /// The CLI whose mark leads the third line; nil for none.
    var agent: PBAgent?
    /// The second line holds to one line, as a running command.
    var oneLine = false
    /// The last of its list draws no line under it.
    var last = false
    private let gutter = Gutter()
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 0) {
            ZStack(alignment: .leading) {
                Text(" ").font(.headline).hidden()
                if let mark { StatusMark(mark).alignmentGuide(.firstTextBaseline) { $0[VerticalAlignment.center] + 4 } }
            }
            .frame(width: gutter.width, alignment: .leading)
            VStack(alignment: .leading, spacing: 3) {
                TitleAndTime(title: title, time: time, weight: .semibold)
                Text(second)
                    .font(.subheadline)
                    .foregroundStyle(DS.ink2)
                    .lineLimit(oneLine ? 1 : 2)
                if agent != nil || !third.isEmpty {
                    HStack(alignment: .firstTextBaseline, spacing: 0) {
                        if let agent { AgentMark(agent, style: .footnote, scale: 1.15) }
                        // A mark alone looks unfinished: with nothing else to say, the line names the CLI.
                        let words = third.isEmpty ? (agent.map { agentName($0) } ?? "") : third
                        if !words.isEmpty { Text(words).lineLimit(typeSize.isAccessibilitySize ? 2 : 1) }
                    }
                    .font(.footnote).foregroundStyle(DS.ink2).padding(.top, 1)
                }
            }
            .padding(.vertical, 13)
            .padding(.trailing, DS.Space.page)
            .frame(maxWidth: .infinity, alignment: .leading)
            .overlay(alignment: .bottom) { if !last { RowSeparator() } }
        }
        .padding(.leading, DS.Space.page)
        .contentShape(Rectangle())
    }
}

/// An ended session: one line directly on the page wall, 45 pt tall,
/// title 16.5 pt `DS.ink`, trailing time 14.5 pt `DS.ink2`, 24 pt leading/trailing, no card or separator.
struct EndedRowLayout: View {
    let title: String
    let right: String
    var repeats = false
    @ScaledMetric(relativeTo: .body) private var titleSize: CGFloat = 16.5
    @ScaledMetric(relativeTo: .subheadline) private var timeSize: CGFloat = 14.5
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        let name = HStack(alignment: .firstTextBaseline, spacing: 5) {
            Text(title)
                .font(.system(size: titleSize, weight: .regular))
                .foregroundStyle(DS.ink)
            if repeats {
                SymbolImage("repeat", size: 13, color: DS.ink2, label: L10n.scheduleRepeats())
            }
        }
        let when = Text(right)
            .font(.system(size: timeSize, weight: .regular))
            .foregroundStyle(DS.ink2)
        Group {
            if typeSize.isAccessibilitySize {
                VStack(alignment: .leading, spacing: 2) {
                    name
                    if !right.isEmpty {
                        when.frame(maxWidth: .infinity, alignment: .trailing)
                    }
                }
            } else {
                HStack(alignment: .center, spacing: 12) {
                    name.lineLimit(1).frame(maxWidth: .infinity, alignment: .leading)
                    if !right.isEmpty {
                        when.lineLimit(1).fixedSize()
                    }
                }
            }
        }
        .padding(.vertical, 8)
        .padding(.horizontal, DS.Space.page)
        .frame(maxWidth: .infinity, minHeight: 45, alignment: .leading)
        .contentShape(Rectangle())
    }
}

/// The title with the time at its right; at the accessibility sizes the
/// time goes under it, at the right, rather than squeezing it.
struct TitleAndTime: View {
    let title: String
    let time: String
    let weight: Font.Weight
    var color = DS.ink
    /// A repeat icon follows the title.
    var repeats = false
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        let name = HStack(alignment: .firstTextBaseline, spacing: 5) {
            Text(title).font(.body.weight(weight)).foregroundStyle(color)
            if repeats { SymbolImage("repeat", style: .caption, color: DS.ink2, label: L10n.scheduleRepeats()) }
        }
        let when = Text(time).font(.footnote).foregroundStyle(DS.ink2)
        if typeSize.isAccessibilitySize {
            VStack(alignment: .leading, spacing: 2) {
                name.lineLimit(2)
                if !time.isEmpty { when.lineLimit(1).frame(maxWidth: .infinity, alignment: .trailing) }
            }
        } else {
            HStack(alignment: .firstTextBaseline, spacing: 10) {
                name.lineLimit(1).frame(maxWidth: .infinity, alignment: .leading)
                when.lineLimit(1).fixedSize()
            }
        }
    }
}

/// A row's hairline.
struct RowSeparator: View {
    var body: some View {
        Rectangle().fill(DS.hair).frame(height: 0.5).accessibilityHidden(true)
    }
}

/// A section title: 进行中 (15 / 600, `ink`), or a date group (14 / 600, `ink2`, `dated`).
struct SectionTitle: View {
    let title: String
    var dated = false

    var body: some View {
        Group {
            if dated {
                Text(title).scaledFont(14, weight: .semibold, relativeTo: .subheadline)
            } else {
                Text(title).font(.subheadline.weight(.semibold))
            }
        }
        .foregroundStyle(dated ? DS.ink2 : DS.ink)
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, DS.Space.page)
        .padding(.top, dated ? 22 : 26).padding(.bottom, 6)
        .accessibilityAddTraits(.isHeader)
    }
}

// MARK: - Tile CLI Circle & Equal-Height Two-Column Tile Grid

enum TileCircleTone: Equatable, Sendable {
    case waiting
    case running
    case idle
}

/// Circular CLI badge used on Home/Schedule tiles (`30 pt` circle, `16 pt` glyph) and wide sidebar rows
/// (`28 pt` circle, `15 pt` glyph; in dark mode `sidebarRunning` uses a white circle with palette-tinted glyph).
struct TileCliCircle: View {
    let agent: PBAgent
    let tone: TileCircleTone
    var size: CGFloat = 30
    var glyphSize: CGFloat = 16
    var sidebarStyle = false
    @Environment(\.colorScheme) private var scheme

    var body: some View {
        let dark = scheme == .dark
        let fg: Color = switch tone {
        case .waiting:
            .white
        case .running:
            (sidebarStyle && dark) ? DS.tokens(dark: false).link : .white
        case .idle:
            DS.ink
        }
        ZStack {
            switch tone {
            case .waiting:
                Circle().fill(DS.waitGradient)
            case .running:
                if sidebarStyle && dark {
                    Circle().fill(Color.white)
                } else {
                    Circle().fill(DS.goGradient)
                }
            case .idle:
                Circle().fill(DS.soft)
            }
            if let glyph = AgentGlyph(agent) {
                AgentMarkShape(glyph: glyph)
                    .fill(fg)
                    .frame(width: glyphSize, height: glyphSize)
            } else {
                AppMark.view(size: glyphSize * 0.72, color: fg)
            }
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }
}

enum TileGridSpan: Sendable {
    case half
    case full
}

private struct TileGridSpanKey: LayoutValueKey {
    static let defaultValue: TileGridSpan = .half
}

extension View {
    /// Marks whether a tile occupies one column (`.half`, default) or spans both columns (`.full`, e.g. active schedule tiles).
    func tileGridSpan(_ span: TileGridSpan) -> some View {
        layoutValue(key: TileGridSpanKey.self, value: span)
    }
}

/// Two-column equal-width, equal-row-height tile grid.
/// Automatically collapses to 1 column when `columns == 1` (e.g. Dynamic Type ≥150%),
/// and supports `.tileGridSpan(.full)` for full-width schedule cards.
struct TileGridLayout: Layout {
    var columns: Int = 2
    var spacing: CGFloat = 10
    var minRowHeight: CGFloat = 106

    private struct PlacedItem {
        let index: Int
        let frame: CGRect
    }

    private func compute(in width: CGFloat, subviews: Subviews) -> (items: [PlacedItem], totalHeight: CGFloat) {
        guard !subviews.isEmpty else { return ([], 0) }
        let cols = max(1, columns)
        let colWidth = cols == 1 ? width : max(0, (width - spacing * CGFloat(cols - 1)) / CGFloat(cols))
        var placed: [PlacedItem] = []
        placed.reserveCapacity(subviews.count)

        var y: CGFloat = 0
        var i = 0
        while i < subviews.count {
            let span = subviews[i][TileGridSpanKey.self]
            if cols == 1 || span == .full {
                let h = max(minRowHeight, subviews[i].sizeThatFits(ProposedViewSize(width: width, height: nil)).height)
                placed.append(PlacedItem(index: i, frame: CGRect(x: 0, y: y, width: width, height: h)))
                y += h + spacing
                i += 1
            } else if i + 1 < subviews.count && subviews[i + 1][TileGridSpanKey.self] == .half {
                let h0 = subviews[i].sizeThatFits(ProposedViewSize(width: colWidth, height: nil)).height
                let h1 = subviews[i + 1].sizeThatFits(ProposedViewSize(width: colWidth, height: nil)).height
                let rowH = max(minRowHeight, max(h0, h1))
                placed.append(PlacedItem(index: i, frame: CGRect(x: 0, y: y, width: colWidth, height: rowH)))
                placed.append(PlacedItem(index: i + 1, frame: CGRect(x: colWidth + spacing, y: y, width: colWidth, height: rowH)))
                y += rowH + spacing
                i += 2
            } else {
                let h0 = max(minRowHeight, subviews[i].sizeThatFits(ProposedViewSize(width: colWidth, height: nil)).height)
                placed.append(PlacedItem(index: i, frame: CGRect(x: 0, y: y, width: colWidth, height: h0)))
                y += h0 + spacing
                i += 1
            }
        }
        let totalH = max(0, y - spacing)
        return (placed, totalH)
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let width = max(0, proposal.width ?? 360)
        let (_, totalHeight) = compute(in: width, subviews: subviews)
        return CGSize(width: width, height: totalHeight)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        let (items, _) = compute(in: bounds.width, subviews: subviews)
        for item in items {
            let origin = CGPoint(x: bounds.minX + item.frame.minX, y: bounds.minY + item.frame.minY)
            subviews[item.index].place(
                at: origin,
                anchor: .topLeading,
                proposal: ProposedViewSize(width: item.frame.width, height: item.frame.height)
            )
        }
    }
}
