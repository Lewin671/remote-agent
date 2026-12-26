import RACore
import RAProto
import SwiftUI

// MARK: - 2-Line Sortable Model Table

struct UsageModelTable: View {
    let vm: PBCoreUsageViewModel
    let isWide: Bool
    let onSelectSort: (PBCoreUsageSortColumn) -> Void
    let onSelectRow: (PBCoreUsageModelRowView) -> Void

    @Environment(\.horizontalSizeClass) private var width

    private var sortBy: PBCoreUsageSortColumn { vm.sortBy }

    /// From the card's edge to a row's selected ground, and from there to its words: 16 together, as in any card.
    private static let cardPad: CGFloat = 6
    private static let rowPad: CGFloat = 10

    var body: some View {
        let margin: CGFloat = isWide ? 0 : 16
        let sortCols: [(PBCoreUsageSortColumn, CGFloat)] = [
            (.tokens, 62),
            (.cacheHit, 42),
            (.speed, 46),
            (.ttft, 44),
        ]
        VStack(alignment: .leading, spacing: 0) {
            VStack(alignment: .leading, spacing: 0) {
                HStack(spacing: 8) {
                    Text(L10n.usageColModel())
                        .scaledFont(11.5, relativeTo: .caption)
                        .foregroundStyle(DS.ink2)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    ForEach(Array(sortCols.enumerated()), id: \.offset) { idx, col in
                        let headerText = idx < vm.sortHeaderTexts.count ? vm.sortHeaderTexts[idx].rendered() : ""
                        sortHeader(headerText, column: col.0, width: col.1)
                    }
                }
                .padding(.horizontal, Self.cardPad + Self.rowPad)
                .padding(.bottom, 4)

                VStack(spacing: 0) {
                    ForEach(Array(vm.rows.enumerated()), id: \.element.seriesKey) { idx, row in
                        let prevSel = idx > 0 && vm.rows[idx - 1].selected
                        if idx > 0 && !row.selected && !prevSel {
                            Rectangle()
                                .fill(DS.hair)
                                .frame(height: 0.5)
                                .padding(.horizontal, Self.rowPad)
                        }
                        modelRow(row)
                    }
                }
                .padding(Self.cardPad)
                .background { PageCardGround() }
            }
            .dynamicTypeSize(...DynamicTypeSize.xxxLarge)

            Group {
                Hint(L10n.usageFooterNote())
                if vm.hasUnsupportedFootnote {
                    let extra = vm.unsupportedFootnote.rendered()
                    if !extra.isEmpty { Hint(extra) }
                }
            }
            .padding(.horizontal, 8)
        }
        .padding(.horizontal, margin)
    }

    @ViewBuilder private func sortHeader(
        _ headerText: String,
        column: PBCoreUsageSortColumn,
        width: CGFloat
    ) -> some View {
        let active = sortBy == column
        Button {
            onSelectSort(column)
        } label: {
            Text(headerText)
                .scaledFont(11.5, weight: active ? .semibold : .regular, relativeTo: .caption)
                .foregroundStyle(active ? DS.ink : DS.ink2)
                .lineLimit(1)
                .frame(minWidth: width, minHeight: DS.minHit, alignment: .trailing)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .padding(.vertical, -(DS.minHit - 24) / 2)
    }

    @ViewBuilder private func modelRow(_ row: PBCoreUsageModelRowView) -> some View {
        let deltaStr = row.hasDeltaText ? row.deltaText.rendered() : ""
        let shape = RoundedRectangle(cornerRadius: DS.Radius.page(width) - Self.cardPad, style: .continuous)

        Button {
            onSelectRow(row)
        } label: {
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    if let glyph = AgentGlyph(row.agent) {
                        AgentMarkShape(glyph: glyph)
                            .fill(DS.ink2)
                            .frame(width: 13, height: 13)
                            .accessibilityLabel(row.agentName)
                    }
                    Text(row.model)
                        .scaledFont(13.5, weight: .medium, relativeTo: .footnote)
                        .foregroundStyle(DS.ink)
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    if !deltaStr.isEmpty {
                        Text(deltaStr)
                            .scaledFont(11.5, relativeTo: .caption)
                            .monospacedDigit()
                            .foregroundStyle(DS.ink2)
                    }
                }
                .frame(minHeight: 18)

                HStack(spacing: 8) {
                    GeometryReader { g in
                        let w = max(2, g.size.width * CGFloat(max(0, min(1, row.shareRatio))))
                        ZStack(alignment: .leading) {
                            Capsule().fill(DS.soft).frame(height: 3)
                            Capsule()
                                .fill(row.selected ? DS.ink : DS.data)
                                .frame(width: w, height: 3)
                        }
                    }
                    .frame(height: 3)
                    .frame(maxWidth: .infinity)

                    Text(row.hasTotalTokensText ? row.totalTokensText.rendered() : "0")
                        .scaledFont(13, weight: .semibold, relativeTo: .footnote)
                        .monospacedDigit()
                        .foregroundStyle(DS.ink)
                        .lineLimit(1)
                        .frame(minWidth: 62, alignment: .trailing)

                    metricCell(row.hasCacheHitText ? row.cacheHitText.rendered() : nil, width: 42)
                    metricCell(row.hasSpeedText ? row.speedText.rendered() : nil, width: 46)
                    metricCell(row.hasTtftText ? row.ttftText.rendered() : nil, width: 44)
                }
                .frame(minHeight: 17)
            }
            .padding(.horizontal, Self.rowPad)
            .padding(.top, 9)
            .padding(.bottom, 10)
            .background(row.selected ? DS.sel : Color.clear, in: shape)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    @ViewBuilder private func metricCell(_ text: String?, width: CGFloat) -> some View {
        Text(text ?? "–")
            .scaledFont(13, relativeTo: .footnote)
            .monospacedDigit()
            .foregroundStyle(text == nil ? DS.ink3 : DS.ink)
            .lineLimit(1)
            .frame(minWidth: width, alignment: .trailing)
            .accessibilityLabel(text ?? L10n.usageNoSampleA11Y())
    }
}
