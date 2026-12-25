import RACore
import RAProto
// Floating bottom bar of the two phone first-level pages:
// - Left: 60 pt tall glass capsule containing 会话 and 定时 (each 78 × 52 pt, radius 26, selected `sel`).
//   No numeric count badges; only the unselected tab shows a 7 pt dot at its icon's top-right
//   (`waitB` when waiting/stopped, `link` when only new results).
// - Right: 60 pt tall 新任务 / 新定时 capsule — glass normally, promoted to solid primary (`pri` / `priInk`)
//   when there are no open sessions (or no active schedules), and 40% opacity when disabled.
import SwiftUI

/// A tab's state for the unselected 7 pt indicator dot and VoiceOver announcement.
struct TabBadge: Equatable, Sendable {
    var count = 0
    /// Core's precomputed dot kind (`NONE` / `WAIT` / `LINK`); the shell never recomputes dot visibility.
    var dotKind: PBCoreTabDotKind = .none
    enum Unit: Sendable { case sessions, tasks }
    var unit = Unit.sessions

    /// Resolved indicator dot kind shown when this tab is NOT selected (strictly Core's `dotKind`).
    var resolvedDot: PBCoreTabDotKind { dotKind }

    /// What VoiceOver says after the tab's name.
    var spoken: String {
        if count > 0 {
            return unit == .tasks
                ? L10n.homeIosBadgeTasks(count: count)
                : L10n.homeIosBadgeSessions(count: count)
        }
        if dotKind == .wait {
            return L10n.commonIosAttention()
        }
        if dotKind == .link {
            return L10n.homeNewResults()
        }
        return ""
    }
}

struct BottomBar: View {
    @Binding var tab: MainTab
    let badges: [MainTab: TabBadge]
    /// 新任务 or 新定时 can be started now: not while the server is out of reach, nor without a computer.
    let canCreate: Bool
    /// True when no open sessions (or no active schedules) exist, promoting 新任务 / 新定时 to the solid primary button.
    var primaryCreate = false
    let onCreate: () -> Void

    var body: some View {
        HStack(alignment: .center, spacing: 0) {
            GlassGroup {
                HStack(spacing: 0) {
                    item(.home, L10n.homeSessionsTab(), "bubble.left")
                    item(.schedules, L10n.homeSchedulesTab(), "clock")
                }
                .padding(4)
                .frame(minHeight: 60)
                .glass(Capsule(), interactive: false)
            }
            .fixedSize(horizontal: true, vertical: false)
            Spacer(minLength: 12)
            NewActionCapsule(
                title: tab == .schedules ? L10n.homeNewSchedule() : L10n.homeNewTask(),
                symbol: tab == .schedules ? "plus" : "square.and.pencil",
                primary: primaryCreate && canCreate,
                action: onCreate
            )
            .disabled(!canCreate)
            .opacity(canCreate ? 1 : 0.4)
            .layoutPriority(1)
            .accessibilityIdentifier("new-button")
        }
        .padding(.horizontal, 16)
        .padding(.top, ScrollEdgeFadeCurve.mainListBottomClearGap)
        .padding(.bottom, 8)
        .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
    }

    private func item(_ which: MainTab, _ label: String, _ symbol: String) -> some View {
        let on = tab == which
        let badge = badges[which] ?? TabBadge()
        return Button {
            if !on {
                Haptics.selection()
                tab = which
            }
        } label: {
            VStack(spacing: 2) {
                Image(systemName: symbol)
                    .font(.system(size: 20, weight: .medium))
                    .overlay(alignment: .topTrailing) {
                        if !on {
                            TabIndicatorDot(kind: badge.resolvedDot)
                                .offset(x: 5, y: -2)
                        }
                    }
                Text(label)
                    .font(.system(size: 10.5, weight: .semibold))
            }
            .foregroundStyle(on ? DS.ink : DS.ink2)
            // Below 375 the tabs give way, so that the button beside them always has 167: 「New schedule」 needs that much.
            .containerRelativeFrame(.horizontal) { width, _ in min(max((width - 219) / 2, 50), 78) }
            .frame(height: 52)
            .background {
                if on {
                    RoundedRectangle(cornerRadius: 26, style: .continuous)
                        .fill(DS.sel)
                }
            }
            .contentShape(RoundedRectangle(cornerRadius: 26, style: .continuous))
        }
        .buttonStyle(PressScale())
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(label)
        .accessibilityValue(badge.spoken)
        .accessibilityAddTraits(on ? [.isButton, .isSelected] : .isButton)
        .accessibilityShowsLargeContentViewer {
            Image(systemName: symbol)
            Text(label)
        }
        .accessibilityIdentifier("tab-" + which.rawValue)
    }
}

/// 7 pt indicator dot on the unselected tab (`waitB` for waiting/stopped, `link` for unread results).
struct TabIndicatorDot: View {
    let kind: PBCoreTabDotKind

    var body: some View {
        switch kind {
        case .wait:
            Circle().fill(DS.waitB).frame(width: 7, height: 7)
        case .link:
            Circle().fill(DS.link).frame(width: 7, height: 7)
        case .none, .UNRECOGNIZED:
            EmptyView()
        }
    }
}

/// Right-hand 60 pt action capsule (`新任务` / `新定时`): glass normally, solid `pri` / `priInk` when `primary` is true.
private struct NewActionCapsule: View {
    let title: String
    let symbol: String
    let primary: Bool
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            // Words that do not fit beside the tabs take the margins first, then a smaller size; they are never cut.
            ViewThatFits(in: .horizontal) {
                label(spacing: 9, leading: 20, trailing: 25)
                    .fixedSize(horizontal: true, vertical: false)
                label(spacing: 6, leading: 14, trailing: 18)
                    .minimumScaleFactor(0.6)
            }
            .foregroundStyle(primary ? DS.priInk : DS.ink)
            .padding(.vertical, 10)
            .frame(minHeight: 60)
            .modifier(NewActionSurface(primary: primary))
            .contentShape(Capsule())
        }
        .buttonStyle(PressScale())
    }

    private func label(spacing: CGFloat, leading: CGFloat, trailing: CGFloat) -> some View {
        HStack(spacing: spacing) {
            Image(systemName: symbol)
                .scaledFont(19, weight: .semibold, relativeTo: .body)
                .accessibilityHidden(true)
            Text(title)
                .scaledFont(17, weight: .semibold, relativeTo: .body)
                .lineLimit(1)
        }
        .padding(.leading, leading)
        .padding(.trailing, trailing)
    }
}

private struct NewActionSurface: ViewModifier {
    let primary: Bool

    func body(content: Content) -> some View {
        if primary {
            content
                .background {
                    Capsule().fill(DS.pri)
                }
                .floatShadow(in: Capsule())
        } else {
            content.glass(Capsule(), interactive: true)
        }
    }
}
