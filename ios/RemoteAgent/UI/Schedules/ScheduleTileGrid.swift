import RACore
import RAProto
import SwiftUI

let schedTileIDPrefix = "schedule-tile-"

// MARK: - Schedule Tile Views

struct ScheduleTileButton: View {
    let tile: PBScheduleTileView
    let onOpen: () -> Void
    let onMenuAction: (PBScheduleMenuItemKind) -> Void
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.dynamicTypeSize) private var dynamicTypeSize
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var pressed = false
    @State private var menuOpen = false

    var circleTone: TileCircleTone {
        switch tile.kind {
        case .stopped: .waiting
        case .running: .running
        case .disconnected, .newResult, .lastUnfinished, .upcoming, .unspecified, .UNRECOGNIZED: .idle
        }
    }

    var isRunningSurface: Bool {
        tile.kind == .running
    }

    var spokenLabel: String { tile.a11YLabel.rendered().or(tile.title) }

    var body: some View {
        let spoken = spokenLabel
        let running = isRunningSurface

        // Two half-width tiles share one List row (`case .pair`), where the row's `.contextMenu` belongs to the left
        // one, and a full-width tile's lifts the whole row with a square of the wall around the card. So each tile
        // has its own `UIContextMenuInteraction`, which lifts exactly the card.
        ScheduleTileSurface(tile: tile, tone: circleTone, isRunningSurface: running)
            .opacity(menuOpen ? 0.01 : 1)
            .scaleEffect(pressed && !reduceMotion ? 0.96 : 1)
            .animation(reduceMotion ? nil : .spring(response: 0.22, dampingFraction: 0.78), value: pressed)
            .overlay {
                ScheduleTileInteractionOverlay(
                    tile: tile,
                    tone: circleTone,
                    isRunningSurface: running,
                    colorScheme: colorScheme,
                    dynamicTypeSize: dynamicTypeSize,
                    onPressChanged: { pressed = $0 },
                    onMenuOpenChanged: { menuOpen = $0 },
                    onOpen: onOpen,
                    onMenuAction: onMenuAction
                )
            }
            .accessibilityAction(.default, onOpen)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(spoken)
            .accessibilityAddTraits(.isButton)
            // VoiceOver doesn't offer the UIKit menu, so its items are the tile's own actions.
            .accessibilityActions {
                ForEach(Array(tile.actions.menuItems.enumerated()), id: \.offset) { _, item in
                    if item.enabled {
                        Button(item.label.rendered()) { onMenuAction(item.kind) }
                    }
                }
            }
            .accessibilityIdentifier(schedTileIDPrefix + tile.taskID)
    }
}

/// The card of a schedule: two to a row, or one with its summary.
struct ScheduleTileSurface: View {
    let tile: PBScheduleTileView
    let tone: TileCircleTone
    let isRunningSurface: Bool

    var body: some View {
        if tile.span == .half {
            HomeTileCardSurface(
                agent: tile.cli,
                tone: tone,
                isRunningSurface: isRunningSurface,
                statusText: tile.statusText.rendered(),
                titleText: tile.title,
                repeats: tile.repeats,
                statusLines: 2
            )
        } else {
            ScheduleFullTileSurface(tile: tile, tone: tone, isRunningSurface: isRunningSurface)
        }
    }
}

private struct ScheduleFullTileSurface: View {
    let tile: PBScheduleTileView
    let tone: TileCircleTone
    let isRunningSurface: Bool
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: DS.Radius.card, style: .continuous)
        let status = tile.statusText.rendered()
        let time = tile.timeText.rendered()
        let summary = tile.bodyText.rendered()
        let isStopped = tile.kind == .stopped
        let summaryLines: Int? = typeSize.isAccessibilitySize ? nil : (tile.kind == .newResult ? 3 : 2)

        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                TileCliCircle(agent: tile.cli, tone: tone, size: 30, glyphSize: 15)
                if tile.showUnreadDot { UnreadDot() }
                Text(status)
                    .scaledFont(13.5, weight: isStopped ? .semibold : .regular, relativeTo: .footnote)
                    .foregroundStyle(isStopped ? DS.waitInk : DS.ink2)
                    .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                    .frame(maxWidth: .infinity, alignment: .leading)
                if !time.isEmpty {
                    Text(time)
                        .scaledFont(13, relativeTo: .footnote)
                        .foregroundStyle(DS.ink2)
                        .lineLimit(1)
                        .fixedSize()
                }
            }
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(tile.title)
                    .scaledFont(16, weight: .semibold, relativeTo: .callout)
                    .foregroundStyle(tile.paused ? DS.ink2 : DS.ink)
                    .lineLimit(typeSize.isAccessibilitySize ? nil : 1)
                if tile.repeats {
                    Image(systemName: "repeat")
                        .scaledFont(13, weight: .semibold, relativeTo: .footnote)
                        .foregroundStyle(DS.ink2)
                        .accessibilityHidden(true)
                }
            }
            .padding(.top, 8)
            if !summary.isEmpty {
                Text(summary)
                    .scaledFont(13.5, relativeTo: .footnote)
                    .lineSpacing(2)
                    .foregroundStyle(DS.ink2)
                    .lineLimit(summaryLines)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.top, 4)
            }
        }
        .padding(.init(top: 12, leading: 15, bottom: 13, trailing: 15))
        .frame(maxWidth: .infinity, alignment: .topLeading)
        .background {
            if isRunningSurface {
                shape.fill(DS.tileOn).liftShadow(in: shape).specularRim(shape)
            } else {
                shape.fill(DS.tile).specularRim(shape)
            }
        }
        .contentShape(shape)
    }
}

extension PBScheduleMenuItemKind {
    /// The picture beside it in a system menu.
    var symbol: String? {
        switch self {
        case .runNow, .resume: "play"
        case .markRead: "checkmark"
        case .markUnread: "circlebadge.fill"
        case .pause: "pause"
        case .delete: "trash"
        case .unspecified, .UNRECOGNIZED: nil
        }
    }
}

@MainActor
@ViewBuilder
func scheduleContextMenuItems(
    _ items: [PBScheduleMenuItemView],
    onAction: @escaping (PBScheduleMenuItemKind) -> Void
) -> some View {
    ForEach(Array(items.enumerated()), id: \.offset) { i, item in
        if let symbol = item.kind.symbol {
            let delete = item.kind == .delete
            if i > 0, items[i - 1].group != item.group { Divider() }
            Button(role: delete ? .destructive : nil) { onAction(item.kind) } label: {
                MenuLabel(item.label.rendered(), note: item.noteText.rendered(), symbol: symbol)
            }
            .disabled(!item.enabled)
            // The app's tint would draw every icon in the link blue; `sessionContextMenuItems` says why these colours.
            .tint(!item.enabled ? Color(.tertiaryLabel) : delete ? Color(.systemRed) : Color(.label))
        }
    }
}
