// The drawn marks of design-system §2 and §6: the status graphic at the
// head of a row, which always has its status word beside it, and a
// project's avatar. They are drawn, not icons, and grow with the text.
import RACore
import RAProto
import SwiftUI

/// The status graphic (design-system §2 「状态图形」).
enum StatusKind: Sendable, Equatable {
    /// 运行中: an ink ring, half open, turning; still when the system asks for less motion.
    case running
    /// 空闲: an empty grey ring.
    case idle
    /// 等你: an orange dot.
    case waiting
    /// 未连接, 电脑离线: a faint dot.
    case off
    /// 未读结果: a blue dot.
    case unread
    /// 在线: a green dot.
    case online

    init?(_ row: PBCoreSessionRowView) {
        self.init(status: row.status, tone: row.tone)
    }

    init?(_ header: PBSessionHeaderView) {
        self.init(status: header.status, tone: header.tone)
    }

    init?(status: PBCoreSessionDisplayStatus, tone: PBCoreSessionTone) {
        switch status {
        case .ended: return nil
        case .starting, .running: self = .running
        case .idle: self = .idle
        case .approval, .question, .plan, .popup: self = .waiting
        case .offline, .unlinked: self = .off
        case .unspecified, .UNRECOGNIZED:
            switch tone {
            case .live: self = .running
            case .warn: self = .waiting
            case .bad: self = .off
            case .neutral, .unspecified, .UNRECOGNIZED: self = .idle
            }
        }
    }
}

struct StatusMark: View {
    private let kind: StatusKind
    @ScaledMetric(relativeTo: .body) private var side: CGFloat = 10
    @Environment(\.accessibilityReduceMotion) private var still

    init(_ kind: StatusKind) {
        self.kind = kind
    }

    var body: some View {
        Group {
            switch kind {
            case .running:
                Spinner(color: DS.ink).frame(width: side + 2, height: side + 2)
            case .idle:
                Circle().strokeBorder(DS.ink3, lineWidth: 1.6).frame(width: side, height: side)
            case .waiting: dot(DS.waitB)
            case .off: dot(DS.faint)
            case .unread: dot(DS.link)
            case .online: dot(DS.green)
            }
        }
        .accessibilityHidden(true)
    }

    private func dot(_ color: Color) -> some View {
        Circle().fill(color).frame(width: side * 0.8, height: side * 0.8)
    }
}

/// The running ring: a little over half a circle in ink, a turn every 0.9 s.
/// The turning ring of something in progress, half open; still when the system asks for less motion.
struct Spinner: View {
    var color: Color = DS.ink
    @State private var turning = false
    @Environment(\.accessibilityReduceMotion) private var still

    var body: some View {
        Circle()
            .trim(from: 0, to: 0.7)
            .stroke(color, style: StrokeStyle(lineWidth: 1.8, lineCap: .round))
            .rotationEffect(.degrees(turning ? 360 : 0))
            .animation(still ? nil : .linear(duration: 0.9).repeatForever(autoreverses: false), value: turning)
            .onAppear { turning = !still }
            .onChange(of: still) { _, still in turning = !still }
    }
}

/// A project's avatar: its name's first letter uppercased in ink on a rounded `DS.soft` square,
/// or 全 for every project. Never coloured by project: colour says state. It grows with the text beside it.
struct Avatar: View {
    private let letter: String
    @ScaledMetric private var side: CGFloat

    /// `key` is the project's path.
    init(_ key: String, size: CGFloat = 34) {
        letter = projectName(key).prefix(1).uppercased()
        _side = ScaledMetric(wrappedValue: size, relativeTo: .body)
    }

    /// 全, for 全部项目.
    static func all(size: CGFloat = 34) -> Avatar { Avatar(letter: L10n.commonAllProjectsAvatar(), size: size) }

    private init(letter: String, size: CGFloat) {
        self.letter = letter
        _side = ScaledMetric(wrappedValue: size, relativeTo: .body)
    }

    var body: some View {
        let radius = (side * 10 / 34).rounded(.toNearestOrAwayFromZero)
        Text(letter)
            .font(.system(size: side * 15 / 34, weight: .bold))
            .foregroundStyle(DS.ink)
            .frame(width: side, height: side)
            .background(DS.soft, in: RoundedRectangle(cornerRadius: radius, style: .continuous))
            .accessibilityHidden(true)
    }
}

/// Orange attention circle (`28pt` default) with a drawn `!` centered horizontally and vertically
/// (`13pt` total height, `2.4pt` stroke width at `28pt`), or a custom SF Symbol when `symbol` is
/// non-nil and not `"exclamationmark"`.
struct WaitAlertBadge: View {
    private let symbol: String?
    private let baseSize: CGFloat
    @ScaledMetric private var side: CGFloat

    init(symbol: String? = nil, size: CGFloat = 28) {
        self.symbol = symbol
        self.baseSize = size
        self._side = ScaledMetric(wrappedValue: size, relativeTo: .subheadline)
    }

    var body: some View {
        let d = min(max(side, baseSize), baseSize * 1.35)
        ZStack {
            Circle().fill(DS.waitGradient)
            if let symbol, symbol != "exclamationmark" {
                Image(systemName: symbol)
                    .font(.system(size: d * 13 / 28, weight: .semibold))
                    .foregroundStyle(.white)
            } else {
                Canvas { ctx, size in
                    let k = min(size.width, size.height) / 28.0
                    let cx = size.width / 2
                    let cy = size.height / 2
                    var stem = Path()
                    stem.move(to: CGPoint(x: cx, y: cy - 5.3 * k))
                    stem.addLine(to: CGPoint(x: cx, y: cy + 0.8 * k))
                    ctx.stroke(stem, with: .color(.white), style: StrokeStyle(lineWidth: 2.4 * k, lineCap: .round))
                    let dotR = 1.2 * k
                    let dotRect = CGRect(x: cx - dotR, y: cy + 5.3 * k - dotR, width: dotR * 2, height: dotR * 2)
                    ctx.fill(Path(ellipseIn: dotRect), with: .color(.white))
                }
            }
        }
        .frame(width: d, height: d)
        .accessibilityHidden(true)
    }
}
