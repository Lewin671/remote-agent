import RACore
import RAProto
// Floating bottom bar of the two phone first-level pages (`design.md` §3, §4 + `answers.md` #7):
// - Left: 60 pt tall glass capsule containing 会话 and 定时 (each 78 × 52 pt, radius 26, selected `sel`).
//   No numeric count badges; only the unselected tab shows a 7 pt dot at its icon's top-right
//   (`waitB` when waiting/stopped, `link` when only new results).
// - Right: 60 pt tall 新任务 / 新定时 capsule — glass normally, promoted to solid primary (`pri` / `priInk`)
//   when there are no open sessions (or no active schedules), and 40% opacity when disabled.
import SwiftUI

/// A tab's state for the unselected 7 pt indicator dot and VoiceOver announcement.
struct TabBadge: Equatable, Sendable {
    var count = 0
    /// New results (定时 only), when nothing waits.
    var dot = false
    /// Core's precomputed dot kind (`NONE` / `WAIT` / `LINK`); falls back to `count`/`dot` when `.none`.
    var dotKind: PBCoreTabDotKind = .none
    enum Unit: Sendable { case sessions, tasks }
    var unit = Unit.sessions

    /// Resolved indicator dot kind shown when this tab is NOT selected.
    var resolvedDot: PBCoreTabDotKind {
        switch dotKind {
        case .wait, .link:
            return dotKind
        case .none, .UNRECOGNIZED:
            if count > 0 { return .wait }
            if dot { return .link }
            return .none
        }
    }

    /// What VoiceOver says after the tab's name.
    var spoken: String {
        if count > 0 {
            return unit == .tasks
                ? L10n.homeIosBadgeTasks(count: count)
                : L10n.homeIosBadgeSessions(count: count)
        }
        if resolvedDot == .wait {
            return L10n.commonIosAttention()
        }
        if resolvedDot == .link {
            return L10n.homeIosNewResults()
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
        HStack(alignment: .center, spacing: 12) {
            GlassGroup {
                HStack(spacing: 0) {
                    item(.home, L10n.homeSessionsTab(), "bubble.left")
                    item(.schedules, L10n.homeSchedulesTab(), "clock")
                }
                .padding(4)
                .frame(height: 60)
                .glass(Capsule(), interactive: false)
            }
            Spacer(minLength: 0)
            NewActionCapsule(
                title: tab == .schedules ? L10n.homeNewSchedule() : L10n.homeNewTask(),
                symbol: tab == .schedules ? "plus" : "square.and.pencil",
                primary: primaryCreate && canCreate,
                action: onCreate
            )
            .disabled(!canCreate)
            .opacity(canCreate ? 1 : 0.4)
            .accessibilityIdentifier("new-button")
        }
        .padding(.horizontal, 16)
        .padding(.top, 8)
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
            .frame(width: 78, height: 52)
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
            HStack(spacing: 9) {
                Image(systemName: symbol)
                    .font(.system(size: 19, weight: .semibold))
                    .accessibilityHidden(true)
                Text(title)
                    .font(.system(size: 17, weight: .semibold))
            }
            .foregroundStyle(primary ? DS.priInk : DS.ink)
            .padding(.leading, 20)
            .padding(.trailing, 25)
            .frame(height: 60)
            .modifier(NewActionSurface(primary: primary))
            .contentShape(Capsule())
        }
        .buttonStyle(PressScale())
    }
}

private struct NewActionSurface: ViewModifier {
    let primary: Bool

    func body(content: Content) -> some View {
        if primary {
            content
                .background {
                    Capsule().fill(DS.pri).floatShadow()
                }
        } else {
            content.glass(Capsule(), interactive: true)
        }
    }
}
