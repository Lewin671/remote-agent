// Home tiles, wide sidebar session rows, and ended session rows backed directly by Core ViewModels.
import RACore
import RAProto
import SwiftUI

private let homeTileIDPrefix = "home-tile-"
private let sidebarSessionIDPrefix = "sidebar-session-"

extension PBCoreHomeTileView { var listID: String { "tile:\(sessionID)" } }
extension PBCoreAttentionRowView { var listID: String { "att:\(sessionID)" } }
extension PBCoreSessionRowView { var listID: String { "run:\(sessionID)" } }
extension PBCoreEndedRowView { var listID: String { "end:\(sessionID)" } }

/// Callbacks for long-press context menu actions on an active session tile or sidebar row.
struct HomeSessionContextActions: Sendable {
    var onOpenTerminal: @MainActor @Sendable (String) -> Void = { _ in }
    var onRename: @MainActor @Sendable (_ sessionID: String, _ title: String) -> Void = { _, _ in }
    var onInterrupt: @MainActor @Sendable (String) -> Void = { _ in }
    var onFork: @MainActor @Sendable (String) -> Void = { _ in }
    var onAbandonFork: @MainActor @Sendable (_ sessionID: String, _ slotKey: String) -> Void = { _, _ in }
    var onEnd: @MainActor @Sendable (_ sessionID: String, _ title: String) -> Void = { _, _ in }
}

/// Reusable 106 pt equal-size tile card:
/// radius 26, padding `13 14 14`, 30 pt CLI circle + 1-line status on top, 2-line title at bottom
/// (unclipped at Dynamic Type ≥150% / 200%). Reused by Schedule half-width upcoming tiles too.
struct HomeTileCardSurface: View {
    let agent: PBAgent
    let tone: TileCircleTone
    let isRunningSurface: Bool
    let statusText: String
    let titleText: String
    var repeats = false
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: DS.Radius.card, style: .continuous)
        let statusColor: Color = isRunningSurface
            ? DS.onInk2
            : (tone == .waiting ? DS.ink : DS.ink2)
        let titleColor: Color = isRunningSurface ? DS.onInk : DS.ink

        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                TileCliCircle(agent: agent, tone: tone, size: 30, glyphSize: 16)
                Text(statusText)
                    .scaledFont(13.5, relativeTo: .footnote)
                    .foregroundStyle(statusColor)
                    .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            Spacer(minLength: 8)
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(titleText)
                    .scaledFont(16, weight: .semibold, relativeTo: .callout)
                    .lineSpacing(2)
                    .foregroundStyle(titleColor)
                    .lineLimit(typeSize.isAccessibilitySize ? nil : 2)
                    .multilineTextAlignment(.leading)
                if repeats {
                    Image(systemName: "repeat")
                        .scaledFont(13, weight: .semibold, relativeTo: .footnote)
                        .foregroundStyle(isRunningSurface ? DS.onInk2 : DS.ink2)
                        .accessibilityLabel(L10n.scheduleRepeats())
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.init(top: 13, leading: 14, bottom: 14, trailing: 14))
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .frame(minHeight: 106)
        .background {
            if isRunningSurface {
                shape.fill(DS.tileOn).liftShadow(in: shape)
            } else {
                shape.fill(DS.tile).specularRim(shape)
            }
        }
        .contentShape(shape)
        .animation(reduceMotion ? nil : Motion.enter(Motion.base), value: isRunningSurface)
        .animation(reduceMotion ? nil : Motion.enter(Motion.base), value: tone)
    }
}

/// Phone Home session tile driven strictly by Core's `PBCoreHomeTileView`.
struct HomeTileView: View {
    let tile: PBCoreHomeTileView
    var actions = HomeSessionContextActions()
    @Environment(Navigator.self) private var nav

    private var circleTone: TileCircleTone {
        switch tile.state {
        case .waiting: .waiting
        case .running: .running
        case .idle, .disconnected, .unspecified, .UNRECOGNIZED: .idle
        }
    }

    var body: some View {
        let title = tile.title.rendered()
        let status = tile.statusText.rendered()
        let spoken = tile.a11YLabel.rendered()
        let running = tile.state == .running

        Button {
            nav.open(.session(id: tile.sessionID))
        } label: {
            HomeTileCardSurface(
                agent: tile.cli,
                tone: circleTone,
                isRunningSurface: running,
                statusText: status,
                titleText: title
            )
        }
        .buttonStyle(PressScale())
        .modifier(OptionalSessionContextMenu(
            sessionID: tile.sessionID,
            title: title,
            menuItems: tile.menuItems,
            actions: actions
        ))
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spoken)
        .accessibilityAddTraits(.isButton)
        .accessibilityIdentifier(homeTileIDPrefix + tile.sessionID)
    }
}

/// Wide sidebar active session row: minHeight 52 pt, radius 10, `DS.sel` when selected,
/// 28 pt CLI circle, 15 pt semibold title + 13 pt second line, 12 pt top-right time.
struct SidebarSessionRow: View {
    let sessionID: String
    let agent: PBAgent
    let tone: TileCircleTone
    let title: String
    let secondLine: String
    let time: String
    let selected: Bool
    var menuItems: [PBCoreSessionMenuItemView] = []
    var actions = HomeSessionContextActions()
    @Environment(Navigator.self) private var nav
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 10, style: .continuous)
        let spoken = [
            title,
            secondLine,
            tone == .waiting ? L10n.commonIosAttention() : "",
            time,
        ].filter { !$0.isEmpty }.joined(separator: L10n.commonIosSpokenSeparator())

        Button {
            nav.open(.session(id: sessionID))
        } label: {
            HStack(alignment: .center, spacing: 11) {
                TileCliCircle(agent: agent, tone: tone, size: 28, glyphSize: 15, sidebarStyle: true)
                VStack(alignment: .leading, spacing: 1) {
                    Text(title)
                        .scaledFont(15, weight: .semibold, relativeTo: .subheadline)
                        .foregroundStyle(DS.ink)
                        .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                    if !secondLine.isEmpty {
                        Text(secondLine)
                            .scaledFont(13, relativeTo: .footnote)
                            .foregroundStyle(selected ? DS.ink.opacity(0.9) : DS.ink2)
                            .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                if !time.isEmpty {
                    Text(time)
                        .scaledFont(12, relativeTo: .caption)
                        .foregroundStyle(DS.ink2)
                        .lineLimit(1)
                        .fixedSize()
                        .frame(maxHeight: .infinity, alignment: .top)
                        .padding(.top, 3)
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .frame(minHeight: 52)
            .background {
                if selected {
                    shape.fill(DS.sel)
                }
            }
            .clipShape(shape)
            .contentShape(shape)
        }
        .buttonStyle(RowPressStyle())
        .modifier(OptionalSessionContextMenu(
            sessionID: sessionID,
            title: title,
            menuItems: menuItems,
            actions: actions
        ))
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spoken)
        .accessibilityAddTraits(selected ? [.isButton, .isSelected] : .isButton)
        .accessibilityIdentifier(sidebarSessionIDPrefix + sessionID)
    }
}

/// Attaches a native context menu only when Core provides at least one menu item,
/// preventing offline sessions with zero items from lifting the tile on long-press.
struct OptionalSessionContextMenu: ViewModifier {
    let sessionID: String
    let title: String
    let menuItems: [PBCoreSessionMenuItemView]
    let actions: HomeSessionContextActions

    static func attachesContextMenu(for menuItems: [PBCoreSessionMenuItemView]) -> Bool {
        !menuItems.isEmpty
    }

    func body(content: Content) -> some View {
        if !Self.attachesContextMenu(for: menuItems) {
            content
        } else {
            content.contextMenu {
                sessionContextMenuItems(
                    sessionID: sessionID,
                    title: title,
                    menuItems: menuItems,
                    actions: actions
                )
            }
        }
    }
}

/// Wide sidebar ended session row: minHeight 34 pt, plain text + trailing time.
struct SidebarEndedRow: View {
    let row: PBCoreEndedRowView
    var isSelected = false
    @Environment(Navigator.self) private var nav
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        let title = row.title.rendered()
        let right = row.right.rendered()
        let selected = isSelected || row.selected
        let shape = RoundedRectangle(cornerRadius: 8, style: .continuous)
        let spoken = [title, right].filter { !$0.isEmpty }.joined(separator: L10n.commonIosSpokenSeparator())

        Button {
            nav.open(.session(id: row.sessionID))
        } label: {
            HStack(spacing: 8) {
                Text(title)
                    .scaledFont(15, relativeTo: .subheadline)
                    .foregroundStyle(DS.ink)
                    .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                    .frame(maxWidth: .infinity, alignment: .leading)
                if !right.isEmpty {
                    Text(right)
                        .scaledFont(12, relativeTo: .caption)
                        .foregroundStyle(DS.ink2)
                        .lineLimit(1)
                        .fixedSize()
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .frame(minHeight: 34)
            .background {
                if selected {
                    shape.fill(DS.sel)
                }
            }
            .clipShape(shape)
            .contentShape(shape)
        }
        .buttonStyle(RowPressStyle())
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spoken)
        .accessibilityAddTraits(selected ? [.isButton, .isSelected] : .isButton)
    }
}

/// Strictly renders Core's `menuItems`: items omitted by Core are never shown, and items with `!enabled || busy` are disabled.
@MainActor
@ViewBuilder
private func sessionContextMenuItems(
    sessionID: String,
    title: String,
    menuItems: [PBCoreSessionMenuItemView],
    actions: HomeSessionContextActions
) -> some View {
    ForEach(Array(menuItems.enumerated()), id: \.offset) { _, item in
        let disabled = !item.enabled || item.busy
        let labelText = item.label.rendered()
        // The app's tint would draw every icon in the link blue. The system draws the words, so each icon takes the
        // system's colour for them.
        Group {
            switch item.kind {
            case .goTerminal:
                Button {
                    actions.onOpenTerminal(sessionID)
                } label: {
                    Label(labelText, systemImage: "terminal")
                }
                .disabled(disabled)
            case .rename:
                Button {
                    actions.onRename(sessionID, title)
                } label: {
                    Label(labelText, systemImage: "pencil")
                }
                .disabled(disabled)
            case .interrupt:
                Button(role: item.danger ? .destructive : nil) {
                    actions.onInterrupt(sessionID)
                } label: {
                    Label(labelText, systemImage: "square")
                }
                .disabled(disabled)
            case .fork:
                Button {
                    actions.onFork(sessionID)
                } label: {
                    Label(labelText, systemImage: "arrow.triangle.branch")
                }
                .disabled(disabled)
            case .abandonFork:
                let slotKey = item.slotKey
                Button {
                    actions.onAbandonFork(sessionID, slotKey)
                } label: {
                    Label(labelText, systemImage: "xmark")
                }
                .disabled(disabled || slotKey.isEmpty)
            case .endSession:
                Divider()
                Button(role: item.danger ? .destructive : nil) {
                    actions.onEnd(sessionID, title)
                } label: {
                    Label(labelText, systemImage: "xmark.circle")
                }
                .disabled(disabled)
            case .mode, .model, .context, .projectSettings, .schedule, .unspecified, .UNRECOGNIZED:
                EmptyView()
            }
        }
        .tint(disabled ? Color(.tertiaryLabel) : item.danger ? Color(.systemRed) : Color(.label))
    }
}

/// Project-detail active session row (`ProjectScreen`).
struct HomeSessionRow: View {
    let row: PBCoreSessionRowView
    var last = false
    @Environment(Navigator.self) private var nav

    var body: some View {
        let title = row.title.rendered()
        let time = row.time.rendered()
        let second = row.secondLine.rendered().or(row.preview.rendered())
        let third = row.metaLine.rendered()
        let status = row.statusText.rendered()
        let spokenSecond = second.contains(status) ? second : [status, second].filter { !$0.isEmpty }.joined(separator: L10n.commonIosSpokenSeparator())
        let spoken = [title, spokenSecond, third, time]
            .filter { !$0.isEmpty }.joined(separator: L10n.commonIosSpokenSeparator())
        Button {
            nav.open(.session(id: row.sessionID))
        } label: {
            SessionRowLayout(
                mark: StatusKind(row),
                title: title,
                time: time,
                second: second,
                third: third,
                agent: row.multipleAgents ? row.agent : nil,
                oneLine: row.tone == .live,
                last: last
            )
        }
        .buttonStyle(RowPressStyle())
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spoken)
        .accessibilityAddTraits(.isButton)
    }
}

/// Ended session plain text row directly on the page wall (`HomeScreen` & `ProjectScreen`).
struct HomeEndedRow: View {
    let row: PBCoreEndedRowView
    @Environment(Navigator.self) private var nav

    var body: some View {
        let title = row.title.rendered()
        let right = row.right.rendered()
        let spoken = [title, right].filter { !$0.isEmpty }.joined(separator: L10n.commonIosSpokenSeparator())
        Button {
            nav.open(.session(id: row.sessionID))
        } label: {
            EndedRowLayout(title: title, right: right)
        }
        .buttonStyle(RowPressStyle())
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spoken)
        .accessibilityAddTraits(.isButton)
    }
}
