// Home tiles, wide sidebar session rows, and ended session rows backed directly by Core ViewModels.
import RACore
import RAProto
import SwiftUI

private let repeatGlyphSymbol = "repeat"
private let terminalMenuSymbol = "terminal"
private let renameMenuSymbol = "pencil"
private let interruptMenuSymbol = "stop.circle"
private let forkMenuSymbol = "arrow.triangle.branch"
private let abandonForkMenuSymbol = "xmark"
private let endMenuSymbol = "xmark.circle"
private let homeTileIDPrefix = "home-tile-"
private let sidebarSessionIDPrefix = "sidebar-session-"

extension PBCoreHomeTileView { var listID: String { "tile:\(sessionID)" } }
extension PBCoreAttentionRowView { var listID: String { "att:\(sessionID)" } }
extension PBCoreSessionRowView { var listID: String { "run:\(sessionID)" } }
extension PBCoreEndedRowView { var listID: String { "end:\(sessionID)" } }

/// Callbacks for long-press context menu actions on an active session tile or sidebar row.
struct HomeSessionContextActions: Sendable {
    var onOpenTerminal: @MainActor @Sendable (String) -> Void = { _ in }
    var onRename: @MainActor @Sendable (String) -> Void = { _ in }
    var onInterrupt: @MainActor @Sendable (String) -> Void = { _ in }
    var onFork: @MainActor @Sendable (String) -> Void = { _ in }
    var onAbandonFork: @MainActor @Sendable (_ sessionID: String, _ slotKey: String) -> Void = { _, _ in }
    var onEnd: @MainActor @Sendable (_ sessionID: String, _ title: String) -> Void = { _, _ in }
}

/// Reusable 106 pt equal-size tile card (`home.html` `.t`, `design.md` §3, §4 + `answers.md` #4):
/// radius 26, padding `13 14 14`, 30 pt CLI circle + 1-line status on top, 2-line title at bottom
/// (unclipped at Dynamic Type ≥150% / 200%). Reused by Schedule half-width upcoming tiles too.
struct HomeTileCardSurface: View {
    let agent: PBAgent
    let tone: TileCircleTone
    let isRunningSurface: Bool
    let statusText: String
    let titleText: String
    var repeats = false
    @ScaledMetric(relativeTo: .footnote) private var statusSize: CGFloat = 13.5
    @ScaledMetric(relativeTo: .callout) private var titleSize: CGFloat = 16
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
                    .font(.system(size: statusSize, weight: .regular))
                    .foregroundStyle(statusColor)
                    .lineLimit(typeSize.isAccessibilitySize ? 2 : 1)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            Spacer(minLength: 8)
            HStack(alignment: .firstTextBaseline, spacing: 5) {
                Text(titleText)
                    .font(.system(size: titleSize, weight: .semibold))
                    .lineSpacing(2)
                    .foregroundStyle(titleColor)
                    .lineLimit(typeSize.isAccessibilitySize ? nil : 2)
                    .multilineTextAlignment(.leading)
                if repeats {
                    Image(systemName: repeatGlyphSymbol)
                        .font(.system(size: 13, weight: .semibold))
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
                shape.fill(DS.tileOn).liftShadow()
            } else {
                shape.fill(DS.tile).specularRim(shape)
            }
        }
        .contentShape(shape)
        .animation(reduceMotion ? nil : Motion.enter(Motion.base), value: isRunningSurface)
        .animation(reduceMotion ? nil : Motion.enter(Motion.base), value: tone)
    }
}

/// Phone Home session tile driven strictly by Core's `PBCoreHomeTileView` (`answers.md` #9, #10).
struct HomeTileView: View {
    let tile: PBCoreHomeTileView
    var menuVM: PBSessionViewModel? = nil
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
        .contextMenu {
            sessionContextMenuItems(
                sessionID: tile.sessionID,
                title: title,
                menuVM: menuVM,
                actions: actions
            )
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spoken)
        .accessibilityAddTraits(.isButton)
        .accessibilityIdentifier(homeTileIDPrefix + tile.sessionID)
    }
}

/// Wide sidebar active session row (`home.html` `.sr`): 52 pt tall, radius 10, `DS.sel` when selected,
/// 28 pt CLI circle, 15 pt semibold title + 13 pt second line, 12 pt top-right time.
struct SidebarSessionRow: View {
    let sessionID: String
    let agent: PBAgent
    let tone: TileCircleTone
    let title: String
    let secondLine: String
    let time: String
    let selected: Bool
    var menuVM: PBSessionViewModel? = nil
    var actions = HomeSessionContextActions()
    @Environment(Navigator.self) private var nav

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
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(DS.ink)
                        .lineLimit(1)
                    if !secondLine.isEmpty {
                        Text(secondLine)
                            .font(.system(size: 13))
                            .foregroundStyle(selected ? DS.ink.opacity(0.9) : DS.ink2)
                            .lineLimit(1)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                if !time.isEmpty {
                    Text(time)
                        .font(.system(size: 12))
                        .foregroundStyle(DS.ink2)
                        .lineLimit(1)
                        .fixedSize()
                        .frame(maxHeight: .infinity, alignment: .top)
                        .padding(.top, 9)
                }
            }
            .padding(.horizontal, 10)
            .frame(height: 52)
            .background {
                if selected {
                    shape.fill(DS.sel)
                }
            }
            .clipShape(shape)
            .contentShape(shape)
        }
        .buttonStyle(RowPressStyle())
        .contextMenu {
            sessionContextMenuItems(
                sessionID: sessionID,
                title: title,
                menuVM: menuVM,
                actions: actions
            )
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spoken)
        .accessibilityAddTraits(selected ? [.isButton, .isSelected] : .isButton)
        .accessibilityIdentifier(sidebarSessionIDPrefix + sessionID)
    }
}

/// Wide sidebar ended session row (`home.html` `.ed`): 34 pt tall, plain text + trailing time.
struct SidebarEndedRow: View {
    let row: PBCoreEndedRowView
    var isSelected = false
    @Environment(Navigator.self) private var nav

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
                    .font(.system(size: 15))
                    .foregroundStyle(DS.ink)
                    .lineLimit(1)
                    .frame(maxWidth: .infinity, alignment: .leading)
                if !right.isEmpty {
                    Text(right)
                        .font(.system(size: 12))
                        .foregroundStyle(DS.ink2)
                        .lineLimit(1)
                        .fixedSize()
                }
            }
            .padding(.horizontal, 10)
            .frame(height: 34)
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

/// Strictly renders Core's `PBSessionActionsView.menuItems` (plus `terminalAvailable` from `header`):
/// items omitted by Core are never shown, and items with `!enabled || busy` are disabled (`answers.md` #10).
@MainActor
@ViewBuilder
private func sessionContextMenuItems(
    sessionID: String,
    title: String,
    menuVM: PBSessionViewModel?,
    actions: HomeSessionContextActions
) -> some View {
    if let vm = menuVM {
        let header = vm.header
        let menuItems = vm.actions.menuItems
        if header.capabilities.terminalAvailable {
            let canOpenTerm = header.computerOnline && !header.computerUnlinked
            Button {
                actions.onOpenTerminal(sessionID)
            } label: {
                Label(L10n.sessionTerminal(), systemImage: terminalMenuSymbol)
            }
            .disabled(!canOpenTerm)
        }
        ForEach(Array(menuItems.enumerated()), id: \.offset) { _, item in
            let disabled = !item.enabled || item.busy
            let labelText = item.label.rendered()
            switch item.kind {
            case .rename:
                Button {
                    actions.onRename(sessionID)
                } label: {
                    Label(labelText, systemImage: renameMenuSymbol)
                }
                .disabled(disabled)
            case .interrupt:
                Button {
                    actions.onInterrupt(sessionID)
                } label: {
                    Label(labelText, systemImage: interruptMenuSymbol)
                }
                .disabled(disabled)
            case .fork:
                Button {
                    actions.onFork(sessionID)
                } label: {
                    Label(labelText, systemImage: forkMenuSymbol)
                }
                .disabled(disabled)
            case .abandonFork:
                let slotKey = vm.actions.fork.slotKey
                Button {
                    actions.onAbandonFork(sessionID, slotKey)
                } label: {
                    Label(labelText, systemImage: abandonForkMenuSymbol)
                }
                .disabled(disabled || slotKey.isEmpty)
            case .endSession:
                Divider()
                Button(role: .destructive) {
                    actions.onEnd(sessionID, title)
                } label: {
                    Label(labelText, systemImage: endMenuSymbol)
                }
                .disabled(disabled)
            case .mode, .model, .context, .projectSettings, .schedule, .unspecified, .UNRECOGNIZED:
                EmptyView()
            }
        }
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
