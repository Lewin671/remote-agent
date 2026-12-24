// The rows and tiles of design-system §6: a session that has ended, the titles between groups of them, a row's hairline,
// and the two columns of the tiles. Layout only: what they say is the core's, and what a tap does is the caller's.
import RACore
import RAProto
import SwiftUI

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

/// A row's hairline.
struct RowSeparator: View {
    var body: some View {
        Rectangle().fill(DS.hair).frame(height: 0.5).accessibilityHidden(true)
    }
}

/// The title of a date group (14 / 600, `ink2`).
struct SectionTitle: View {
    let title: String

    var body: some View {
        Text(title)
            .scaledFont(14, weight: .semibold, relativeTo: .subheadline)
            .foregroundStyle(DS.ink2)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, DS.Space.page)
            .padding(.top, 22).padding(.bottom, 6)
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

/// The tiles in rows of `columns` (one at the large text sizes): as wide as each other, and in a row as tall as the tallest.
struct TileGridLayout: Layout {
    var columns: Int = 2
    var spacing: CGFloat = 10
    var minRowHeight: CGFloat = 106

    private func compute(in width: CGFloat, subviews: Subviews) -> (frames: [CGRect], height: CGFloat) {
        let column = max(0, (width - spacing * CGFloat(columns - 1)) / CGFloat(columns))
        var frames: [CGRect] = []
        var y: CGFloat = 0
        for start in stride(from: 0, to: subviews.count, by: columns) {
            let row = start..<min(start + columns, subviews.count)
            let height = row.map { subviews[$0].sizeThatFits(ProposedViewSize(width: column, height: nil)).height }.reduce(minRowHeight, max)
            frames += row.map { CGRect(x: CGFloat($0 - start) * (column + spacing), y: y, width: column, height: height) }
            y += height + spacing
        }
        return (frames, max(0, y - spacing))
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let width = max(0, proposal.width ?? 360)
        return CGSize(width: width, height: compute(in: width, subviews: subviews).height)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        for (tile, frame) in zip(subviews, compute(in: bounds.width, subviews: subviews).frames) {
            tile.place(at: CGPoint(x: bounds.minX + frame.minX, y: bounds.minY + frame.minY), proposal: ProposedViewSize(frame.size))
        }
    }
}
