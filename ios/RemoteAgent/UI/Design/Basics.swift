// The small shared pieces of docs/design/client-v58.html: lines, tap
// targets, dots, arrows, chips. What each is for is in docs/design-system.md §6; the Android
// counterparts are in ui/Kit.kt and ui/Common.kt.
import RACore
import RAMarkdownUI
import SwiftUI
import UIKit

extension View {
    /// A 0.5 pt hairline at the bottom of the element.
    func bottomLine(_ color: Color = DS.hair, startInset: CGFloat = 0) -> some View {
        overlay(alignment: .bottom) {
            Rectangle().fill(color).frame(height: 0.5).padding(.leading, startInset).accessibilityHidden(true)
        }
    }

    /// Makes the element at least 44 × 44 to the finger without changing what is drawn (design-system §4).
    func hitTarget(minWidth: CGFloat = DS.minHit, minHeight: CGFloat = DS.minHit, alignment: Alignment = .center) -> some View {
        frame(minWidth: minWidth, minHeight: minHeight, alignment: alignment).contentShape(Rectangle())
    }

    /// On a wide screen (an iPad, a phone on its side) settings rows keep a centred column instead of stretching across the window.
    func readableColumn() -> some View {
        frame(maxWidth: DS.settingsColumn).frame(maxWidth: .infinity)
    }
}

/// Scales to 0.96 on press and springs back (dimming only when Reduce Motion is enabled).
struct PressStyle: ButtonStyle {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .opacity(configuration.isPressed && reduceMotion ? 0.65 : 1)
            .scaleEffect(configuration.isPressed && !reduceMotion ? Motion.pressScale : 1)
            .animation(Motion.enter(Motion.fast), value: configuration.isPressed)
    }
}

/// How a tappable row answers a touch: fills with `DS.sel`.
struct RowPressStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .contentShape(Rectangle())
            .background(configuration.isPressed ? DS.sel : Color.clear, ignoresSafeAreaEdges: [])
    }
}

/// The taps the system's own controls answer with a tick. Confirmations and
/// actions that cannot be taken back get one (the dialogs and the action
/// menu send them); ordinary navigation does not.
@MainActor
enum Haptics {
    private static let notificationGenerator = UINotificationFeedbackGenerator()
    private static let selectionGenerator = UISelectionFeedbackGenerator()
    private static let lightImpactGenerator = UIImpactFeedbackGenerator(style: .light)

    /// A confirmation went through.
    static func confirm() { notificationGenerator.notificationOccurred(.success) }
    /// Something that cannot be taken back was confirmed.
    static func destructive() { notificationGenerator.notificationOccurred(.warning) }
    /// Primes the selection feedback engine before continuous scrubbing begins.
    static func prepareSelection() { selectionGenerator.prepare() }
    /// One of several was chosen.
    static func selection() { selectionGenerator.selectionChanged() }
    /// A light tap or completion tick (message sent, decision tapped, download finished).
    static func light() { lightImpactGenerator.impactOccurred() }
}

/// A status dot: a drawn circle, not an icon; a status word always stands next to it (design-system §2, §5).
struct Dot: View {
    private let color: Color
    @ScaledMetric private var size: CGFloat

    init(_ color: Color, size: CGFloat = 8) {
        self.color = color
        _size = ScaledMetric(wrappedValue: size, relativeTo: .caption)
    }

    var body: some View {
        Circle().fill(color).frame(width: size, height: size).accessibilityHidden(true)
    }
}

/// Beside what has come and has not been read; `label` says so where nothing else does.
struct UnreadDot: View {
    var label = ""

    var body: some View {
        Circle().fill(DS.link).frame(width: 7, height: 7)
            .accessibilityLabel(label).accessibilityHidden(label.isEmpty)
    }
}

/// Which way an arrow points: to the right it goes to another page; down and up open and close in place (design-system §5).
enum ArrowDirection: Sendable { case right, down, up }

/// An arrow as tall as text in `style`.
struct Arrow: View {
    private let color: Color?
    private let style: Font
    private let direction: ArrowDirection

    init(_ color: Color? = nil, style: Font = .subheadline, direction: ArrowDirection = .right) {
        self.color = color
        self.style = style
        self.direction = direction
    }

    var body: some View {
        let icon: String = switch direction {
        case .right: "chevron.right"
        case .down: "chevron.down"
        case .up: "chevron.up"
        }
        SymbolImage(icon, style: style, color: color)
    }
}

/// Text with a trailing arrow, as 处理 with one down or 管理 with one to the right.
struct ArrowText: View {
    private let text: String
    private let color: Color
    private let style: Font
    private let direction: ArrowDirection

    init(_ text: String, color: Color = DS.link, style: Font = .subheadline, direction: ArrowDirection = .right) {
        self.text = text
        self.color = color
        self.style = style
        self.direction = direction
    }

    var body: some View {
        HStack(spacing: 4) {
            Text(text).font(style).ink(color)
            Arrow(color, style: style, direction: direction)
        }
    }
}

/// A project's name: the last folder of its path.
func projectName(_ key: String) -> String {
    key.split(separator: "/").last.map(String.init) ?? L10n.projectsUnknown()
}

/// A code or command block outside the terminal: `gbg`, radius 14, mono (design-system §2, §6).
struct Code: View {
    private let text: String

    init(_ text: String) {
        self.text = text
    }

    var body: some View {
        Text(text).font(.footnote.monospaced()).ink(DS.ink2)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 10).padding(.vertical, 7)
            .background(DS.code, in: RoundedRectangle(cornerRadius: DS.Radius.code, style: .continuous))
    }
}

/// The app's mark, the one on its icon: a terminal prompt and its cursor,
/// in the coordinates of the icon's 512 master drawing
/// (scripts/gen-icons.swift).
struct AppMark: Shape {
    private static let outline: Path = {
        var prompt = Path()
        prompt.move(to: CGPoint(x: 146, y: 176))
        prompt.addLine(to: CGPoint(x: 238, y: 256))
        prompt.addLine(to: CGPoint(x: 146, y: 336))
        var p = prompt.strokedPath(StrokeStyle(lineWidth: 42, lineCap: .round, lineJoin: .round))
        p.addRoundedRect(in: CGRect(x: 276, y: 314, width: 110, height: 42), cornerSize: CGSize(width: 21, height: 21))
        return p
    }()
    /// What the mark covers of the master drawing.
    private static let box = CGRect(x: 125, y: 155, width: 261, height: 202)

    func path(in rect: CGRect) -> Path {
        let k = min(rect.width / Self.box.width, rect.height / Self.box.height)
        let t = CGAffineTransform(
            translationX: rect.midX - Self.box.width * k / 2, y: rect.midY - Self.box.height * k / 2
        ).scaledBy(x: k, y: k).translatedBy(x: -Self.box.minX, y: -Self.box.minY)
        return Self.outline.applying(t)
    }

    /// The mark in `color`, `size` tall.
    @MainActor
    static func view(size: CGFloat, color: Color) -> some View {
        AppMark().fill(color)
            .frame(width: size * 261 / 202, height: size)
            .accessibilityHidden(true)
    }

    /// Monochrome `>_` badge on `DS.card` with specular rim and floating shadow.
    @MainActor
    static func badge(size: CGFloat = 58, radius: CGFloat = 16) -> some View {
        let shape = RoundedRectangle(cornerRadius: radius, style: .continuous)
        return ZStack {
            shape.fill(DS.card)
            view(size: size <= 48 ? 11 : 13, color: DS.ink)
        }
        .frame(width: size, height: size)
        .specularRim(shape)
        .floatShadow(in: shape, outsideOnly: true)
        .accessibilityHidden(true)
    }
}

/// Centred AppMark startup placeholder; [status] fades in after 300ms so fast cold starts stay quiet.
struct StartupShell: View {
    var status: String? = nil
    @State private var showStatus = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        ZStack {
            Wall(.home).ignoresSafeArea()
            VStack(spacing: 14) {
                AppMark.badge(size: 48, radius: 12)
                if let status, !status.isEmpty {
                    Text(status)
                        .font(.footnote)
                        .foregroundStyle(DS.ink2)
                        .opacity(showStatus ? 1 : 0)
                }
            }
            .padding(24)
        }
        .task(id: status) {
            showStatus = false
            guard let status, !status.isEmpty else { return }
            try? await Task.sleep(for: .milliseconds(300))
            guard !Task.isCancelled else { return }
            if reduceMotion {
                showStatus = true
            } else {
                withAnimation(.easeOut(duration: 0.12)) { showStatus = true }
            }
        }
    }
}

// MARK: - Scroll edge fades

/// Canonical 5-segment ease-in-out scroll edge fade curve shared across Home, Schedules, Session, and sheets:
/// 0% -> 1.0, 20% -> 0.90, 40% -> 0.65, 60% -> 0.35, 80% -> 0.10, 100% -> 0.0.
enum ScrollEdgeFadeCurve {
    static let minDepth: CGFloat = 24
    static let mainListBottomDepth: CGFloat = 56
    static let mainListBottomClearGap: CGFloat = 4

    static let stops: [(location: CGFloat, alpha: Double)] = [
        (0.0, 1.00),
        (0.2, 0.90),
        (0.4, 0.65),
        (0.6, 0.35),
        (0.8, 0.10),
        (1.0, 0.00),
    ]

    /// Builds an alpha-mask gradient from the opaque interior (`startPoint`) toward the masked edge (`endPoint`),
    /// scaled by `progress` (`1` = full fade to `0`, `0` = completely opaque at rest).
    static func gradient(from startPoint: UnitPoint, to endPoint: UnitPoint, progress: CGFloat = 1) -> LinearGradient {
        let t = Double(min(max(progress, 0), 1))
        let gradientStops = stops.map { stop in
            Gradient.Stop(
                color: .black.opacity(1.0 - t * (1.0 - stop.alpha)),
                location: stop.location
            )
        }
        return LinearGradient(stops: gradientStops, startPoint: startPoint, endPoint: endPoint)
    }
}

/// Where a scrolling region is cut by the bar above or below it, its content fades into the surface it is on
/// instead of ending in a hard line, using `ScrollEdgeFadeCurve` over at least 24 pt. An edge fades only while
/// there is content past it, so a list at rest keeps its first and last rows whole. Before iOS 18 it does not fade.
private struct ScrollEdgeFades: ViewModifier {
    private static let depth: CGFloat = ScrollEdgeFadeCurve.minDepth
    let top: Bool
    @State private var before: CGFloat = 0
    @State private var after: CGFloat = 0

    func body(content: Content) -> some View {
        if #available(iOS 18, *) {
            content
                .onScrollGeometryChange(for: [CGFloat].self) { g in
                    [g.contentOffset.y + g.contentInsets.top, g.contentSize.height - g.contentOffset.y - g.containerSize.height + g.contentInsets.bottom]
                } action: { _, new in
                    before = new[0]
                    after = new[1]
                }
                .mask {
                    GeometryReader { geo in
                        let edgeH = min(Self.depth, max(0, geo.size.height / 2))
                        VStack(spacing: 0) {
                            ScrollEdgeFadeCurve.gradient(
                                from: .bottom,
                                to: .top,
                                progress: top ? min(max(before / Self.depth, 0), 1) : 0
                            )
                            .frame(height: edgeH)
                            Rectangle()
                            ScrollEdgeFadeCurve.gradient(
                                from: .top,
                                to: .bottom,
                                progress: min(max(after / Self.depth, 0), 1)
                            )
                            .frame(height: edgeH)
                        }
                        .frame(width: geo.size.width, height: geo.size.height)
                    }
                }
        } else {
            content
        }
    }
}

extension View {
    /// The edges of a scroll view that content passes under fade into the surface behind it; not the top one where
    /// something is pinned there.
    func scrollEdgeFades(top: Bool = true) -> some View { modifier(ScrollEdgeFades(top: top)) }
}

/// Left-aligned wrapping flow layout that aligns items within each row by first-text baseline
/// (or vertical centre when `baselineAligned` is false) and constrains oversized items to the row width
/// so single-line tokens truncate at the trailing edge instead of overflowing.
struct FlowRowLayout: Layout {
    var spacing: CGFloat = 6
    var lineSpacing: CGFloat = 2
    var baselineAligned = false

    private struct MeasuredItem {
        let subview: LayoutSubview
        let size: CGSize
        let ascent: CGFloat
        let descent: CGFloat
    }

    private func measure(_ sub: LayoutSubview, maxWidth: CGFloat) -> MeasuredItem {
        let idealDims = sub.dimensions(in: .unspecified)
        let dims: ViewDimensions
        let clampedWidth: CGFloat
        if maxWidth.isFinite, maxWidth > 0, idealDims.width > maxWidth {
            dims = sub.dimensions(in: ProposedViewSize(width: maxWidth, height: nil))
            clampedWidth = min(dims.width, maxWidth)
        } else {
            dims = idealDims
            clampedWidth = idealDims.width
        }
        let size = CGSize(width: clampedWidth, height: dims.height)
        let rawAscent = dims[.firstTextBaseline]
        let ascent = (baselineAligned && rawAscent.isFinite && rawAscent > 0 && rawAscent <= size.height)
            ? rawAscent
            : size.height * 0.78
        return MeasuredItem(subview: sub, size: size, ascent: ascent, descent: max(0, size.height - ascent))
    }

    private func rows(in maxWidth: CGFloat, subviews: Subviews) -> [[MeasuredItem]] {
        var result: [[MeasuredItem]] = []
        var current: [MeasuredItem] = []
        var x: CGFloat = 0
        for sub in subviews {
            let item = measure(sub, maxWidth: maxWidth)
            if !current.isEmpty && x + spacing + item.size.width > maxWidth {
                result.append(current)
                current = [item]
                x = item.size.width
            } else {
                if !current.isEmpty { x += spacing }
                current.append(item)
                x += item.size.width
            }
        }
        if !current.isEmpty { result.append(current) }
        return result
    }

    private func rowMetrics(_ row: [MeasuredItem]) -> (width: CGFloat, height: CGFloat, maxAscent: CGFloat) {
        guard !row.isEmpty else { return (0, 0, 0) }
        let width = row.reduce(CGFloat(0)) { $0 + $1.size.width } + spacing * CGFloat(max(0, row.count - 1))
        if baselineAligned {
            let maxAscent = row.map(\.ascent).max() ?? 0
            let maxDescent = row.map(\.descent).max() ?? 0
            return (width, maxAscent + maxDescent, maxAscent)
        } else {
            let maxH = row.map(\.size.height).max() ?? 0
            return (width, maxH, 0)
        }
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let maxWidth = proposal.width ?? .infinity
        let grouped = rows(in: maxWidth, subviews: subviews)
        var usedWidth: CGFloat = 0
        var totalHeight: CGFloat = 0
        for (idx, row) in grouped.enumerated() {
            let m = rowMetrics(row)
            usedWidth = max(usedWidth, m.width)
            if idx > 0 { totalHeight += lineSpacing }
            totalHeight += m.height
        }
        if maxWidth.isFinite {
            let finalWidth = baselineAligned ? maxWidth : min(usedWidth, maxWidth)
            return CGSize(width: finalWidth, height: totalHeight)
        }
        return CGSize(width: usedWidth, height: totalHeight)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        let grouped = rows(in: bounds.width, subviews: subviews)
        var y = bounds.minY
        for row in grouped {
            let m = rowMetrics(row)
            var curX = bounds.minX
            for item in row {
                let itemY: CGFloat = baselineAligned
                    ? y + (m.maxAscent - item.ascent)
                    : y + (m.height - item.size.height) / 2
                item.subview.place(
                    at: CGPoint(x: curX, y: itemY),
                    anchor: .topLeading,
                    proposal: ProposedViewSize(item.size)
                )
                curX += item.size.width + spacing
            }
            y += m.height + lineSpacing
        }
    }
}
