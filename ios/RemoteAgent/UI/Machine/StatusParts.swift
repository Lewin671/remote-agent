// The drawing of 电脑状态 (ui-spec A; 界面稿 v2 第 ② 部分): cards, rolling digits, status rings,
// memory pressure scale, disk bar, usage meter, and curve chart rendered from Core ViewModels.
import RACore
import RAProto
import SwiftUI
import UIKit

enum StatusMetric: Hashable {
    case cpu
    case memory
}

extension PBMachineRingTone {
    /// The colour of a figure at this tone: red, orange (its readable ink as text), or `normal`.
    func ink(_ normal: Color, text: Bool = true) -> Color {
        switch self {
        case .warn: text ? DS.orangeInk : DS.orange
        case .critical: DS.red
        default: normal
        }
    }
}

extension PBMachinePressureTone {
    func ink(_ normal: Color, text: Bool = true) -> Color {
        switch self {
        case .high: text ? DS.orangeInk : DS.orange
        case .critical: DS.red
        default: normal
        }
    }
}

extension PBDiskPressureState {
    func ink(_ normal: Color, text: Bool = true) -> Color {
        switch self {
        case .low: text ? DS.orangeInk : DS.orange
        case .critical: DS.red
        default: normal
        }
    }
}

/// A figure's type: SF Rounded at the mockup's size, growing with Dynamic Type from `style` and not past `limit` times
/// the mockup's size, so that a large figure keeps its room at the largest settings.
private struct StatusFigure: ViewModifier {
    @ScaledMetric private var size: CGFloat
    private let weight: Font.Weight
    private let rounded: Bool
    private let cap: CGFloat

    init(size: CGFloat, weight: Font.Weight, rounded: Bool, style: Font.TextStyle, limit: CGFloat) {
        _size = ScaledMetric(wrappedValue: size, relativeTo: style)
        self.weight = weight
        self.rounded = rounded
        cap = size * limit
    }

    func body(content: Content) -> some View {
        content.font(.system(size: min(size, cap), weight: weight, design: rounded ? .rounded : .default))
    }
}

extension View {
    /// SF Rounded for a number: `size` at the default text size, scaled with `style`, kept under `limit` times `size`.
    func figure(_ size: CGFloat, _ weight: Font.Weight = .semibold, style: Font.TextStyle = .body, limit: CGFloat = 2) -> some View {
        modifier(StatusFigure(size: size, weight: weight, rounded: true, style: style, limit: limit))
    }

    /// A card of 电脑状态: radius 22, `lift`, and in the light theme the mockup's soft shadow.
    func statusCard() -> some View { modifier(StatusCardSurface()) }
}

private struct StatusCardSurface: ViewModifier {
    @Environment(\.colorScheme) private var scheme

    func body(content: Content) -> some View {
        content
            .background(
                RoundedRectangle(cornerRadius: DS.Radius.group, style: .continuous).fill(DS.lift)
                    .shadow(color: .black.opacity(scheme == .dark ? 0 : 0.07), radius: 10, y: 6)
            )
            .clipShape(RoundedRectangle(cornerRadius: DS.Radius.group, style: .continuous))
    }
}

/// The surface alone, for a card whose content is laid out apart from it (the swap).
struct StatusCardBackground: View {
    @Environment(\.colorScheme) private var scheme

    var body: some View {
        RoundedRectangle(cornerRadius: DS.Radius.group, style: .continuous).fill(DS.lift)
            .shadow(color: .black.opacity(scheme == .dark ? 0 : 0.07), radius: 10, y: 6)
    }
}

/// A number whose digits roll (ui-spec A4): only the places that changed move, up when the number grew and down when it fell,
/// 200 ms. With 减弱动态效果 it is just text.
struct RollingText: View {
    let text: String
    let number: Double
    @Environment(\.accessibilityReduceMotion) private var reduce

    var body: some View {
        Text(text).monospacedDigit().lineLimit(1)
            .contentTransition(reduce ? .identity : .numericText(value: number))
            .animation(reduce ? nil : .easeOut(duration: 0.2), value: text)
    }
}

// MARK: The three rings (A2)

/// The SF Symbols of 电脑状态: a CPU, memory, a disk, a process.
enum StatusSymbol: String {
    case cpu
    case memory = "memorychip"
    case disk = "internaldrive"
    case process = "terminal"
}

private func ringSymbol(_ kind: PBMachineRingKind) -> StatusSymbol {
    switch kind {
    case .memory: .memory
    case .disk: .disk
    default: .cpu
    }
}

/// A progress ring: 54 across, line 5.5, round caps, from twelve o'clock, the icon in its middle. `fraction` nil draws only the track.
struct StatusRing: View {
    let fraction: Double?
    let tone: PBMachineRingTone
    let symbol: StatusSymbol
    @Environment(\.accessibilityReduceMotion) private var reduce

    var body: some View {
        ZStack {
            Circle().stroke(DS.fill2, lineWidth: 5.5)
            if let fraction {
                Circle().trim(from: 0, to: max(fraction, 0.002))
                    .stroke(tone.ink(DS.data, text: false), style: StrokeStyle(lineWidth: 5.5, lineCap: .round))
                    .rotationEffect(.degrees(-90))
                    .animation(reduce ? nil : .timingCurve(0.2, 0.8, 0.2, 1, duration: 0.4), value: fraction)
            }
            Image(systemName: symbol.rawValue).font(.system(size: 18, weight: .regular)).foregroundStyle(tone.ink(DS.ink2, text: false))
        }
        .padding(2.75)
        .frame(width: 54, height: 54)
        .accessibilityHidden(true)
    }
}

/// The three rings at the top of a computer's page (design-system `rings`): one card, one target.
struct MachineRingsCard: View {
    let rings: [PBMachineRingView]
    let online: Bool
    var showHeader = false
    var statusDot: PBMachineStatusDot = .unspecified
    var statusBadge = ""
    var statusWarn = false
    let onOpen: () -> Void
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        VStack(spacing: 0) {
            if showHeader {
                HStack(spacing: 8) {
                    Text(L10n.settingsStatusCardTitle())
                        .font(.body.weight(.semibold))
                        .foregroundStyle(DS.ink)
                    Spacer(minLength: 0)
                    HStack(spacing: 5) {
                        machineStatusDotView(statusDot, size: 7)
                        if !statusBadge.isEmpty {
                            Text(statusBadge)
                                .font(.subheadline)
                                .foregroundStyle(statusWarn ? DS.orangeInk : DS.ink2)
                                .fontWeight(statusWarn ? .semibold : .regular)
                        }
                        if online {
                            Arrow(DS.ink2)
                        }
                    }
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 12)
                Rectangle().fill(DS.sep).frame(height: 1)
                    .padding(.horizontal, 14)
                    .accessibilityHidden(true)
            }
            if typeSize.isAccessibilitySize {
                VStack(alignment: .leading, spacing: 14) {
                    ForEach(Array(rings.enumerated()), id: \.offset) { _, r in
                        HStack(spacing: 16) {
                            StatusRing(fraction: r.hasValue_p ? r.fraction : nil, tone: r.tone, symbol: ringSymbol(r.kind))
                            VStack(alignment: .leading, spacing: 2) {
                                Text(r.valueText.rendered().or("—")).figure(17, style: .body, limit: 3).foregroundStyle(r.tone.ink(DS.ink))
                                Text(r.label.rendered()).font(.caption).foregroundStyle(DS.ink2)
                            }
                            Spacer(minLength: 0)
                        }
                        .accessibilityElement(children: .ignore)
                        .accessibilityLabel(r.a11YLabel.rendered())
                        .accessibilityAddTraits(online ? .isButton : [])
                    }
                }
                .padding(.horizontal, 18).padding(.vertical, 16)
            } else {
                HStack(alignment: .top, spacing: 0) {
                    ForEach(Array(rings.enumerated()), id: \.offset) { _, r in
                        VStack(spacing: 8) {
                            StatusRing(fraction: r.hasValue_p ? r.fraction : nil, tone: r.tone, symbol: ringSymbol(r.kind))
                            VStack(spacing: 0) {
                                Text(r.valueText.rendered().or("—")).figure(17, style: .body).foregroundStyle(r.tone.ink(DS.ink)).lineLimit(1).minimumScaleFactor(0.7)
                                Text(r.label.rendered()).font(.caption).foregroundStyle(DS.ink2).multilineTextAlignment(.center)
                            }
                        }
                        .frame(maxWidth: .infinity)
                        .accessibilityElement(children: .ignore)
                        .accessibilityLabel(r.a11YLabel.rendered())
                        .accessibilityAddTraits(online ? .isButton : [])
                    }
                }
                .padding(.horizontal, 6).padding(.top, 16).padding(.bottom, 14)
            }
        }
        .frame(maxWidth: .infinity)
        .background { CardGround(shape: RoundedRectangle(cornerRadius: DS.Radius.group, style: .continuous)) }
        .opacity(online ? 1 : 0.55)
        .ringsCardAction(enabled: online, action: onOpen)
        .padding(.init(top: 0, leading: 16, bottom: 12, trailing: 16))
        .accessibilityIdentifier("machine-rings")
    }
}

private extension View {
    @ViewBuilder func ringsCardAction(enabled: Bool, action: @escaping () -> Void) -> some View {
        if enabled {
            self
                .contentShape(RoundedRectangle(cornerRadius: DS.Radius.group, style: .continuous))
                .onTapGesture { action() }
                .accessibilityAction { action() }
        } else {
            self
        }
    }
}

// MARK: Scale, bar, meter

/// The memory pressure scale (ui-spec A3 ②): 6 high, green to yellow (at 70%) to red.
struct PressureScale: View {
    let position: Double

    var body: some View {
        GeometryReader { geo in
            let w = geo.size.width
            let x = min(max(position * w, 6), max(6, w - 6))
            ZStack(alignment: .leading) {
                Capsule().fill(
                    LinearGradient(
                        stops: [
                            .init(color: DS.green, location: 0),
                            .init(color: DS.green, location: 0.45),
                            .init(color: DS.yellow, location: 0.7),
                            .init(color: DS.red, location: 1),
                        ],
                        startPoint: .leading,
                        endPoint: .trailing
                    )
                )
                .frame(height: 6)
                Circle().fill(DS.ink).frame(width: 12, height: 12)
                    .background(Circle().fill(DS.lift).frame(width: 18, height: 18))
                    .position(x: x, y: 6)
            }
            .frame(height: 12)
        }
        .frame(height: 12)
        .accessibilityHidden(true)
    }
}

/// The disk bar (ui-spec A3 ②): 10 high; filled proportion in `data` (or red when critical) against the groove.
struct DiskBar: View {
    let usedFraction: Double
    let state: PBDiskPressureState

    var body: some View {
        let clamped = min(max(usedFraction, 0), 1)
        let fillColor: Color = switch state {
        case .critical: DS.red
        case .low: DS.orange
        default: DS.data
        }
        GeometryReader { geo in
            ZStack(alignment: .leading) {
                Capsule().fill(DS.fill2)
                if clamped > 0.0005 {
                    Capsule().fill(fillColor).frame(width: max(4, geo.size.width * clamped))
                }
            }
            .frame(width: geo.size.width, height: 10, alignment: .leading)
        }
        .frame(height: 10)
        .accessibilityHidden(true)
    }
}

/// The bar of a ranking row and the words after it: the bar is its share of the row's width (at least 5), and never crowds the words out.
struct UsageMeter: Layout {
    var fraction: Double

    var animatableData: Double {
        get { fraction }
        set { fraction = newValue }
    }

    private let gap: CGFloat = 10

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let w = proposal.width ?? 200
        let text = subviews[1].sizeThatFits(ProposedViewSize(width: max(0, w - gap - 5), height: nil))
        return CGSize(width: w, height: max(5, text.height))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        let text = subviews[1].sizeThatFits(ProposedViewSize(width: max(0, bounds.width - gap - 5), height: nil))
        let wanted = max(5, bounds.width * fraction)
        let barW = max(5, min(wanted, bounds.width - text.width - gap))
        subviews[0].place(at: CGPoint(x: bounds.minX, y: bounds.midY), anchor: .leading, proposal: ProposedViewSize(width: barW, height: 5))
        subviews[1].place(at: CGPoint(x: bounds.minX + barW + gap, y: bounds.midY), anchor: .leading, proposal: ProposedViewSize(width: text.width, height: nil))
    }
}

// MARK: The chart (A3 ①, A4)

enum ChartPlaybackConstants {
    static let defaultWindowMs: Int64 = 116_000
    static let defaultGapMs: Int64 = 10_000
    static let fallbackPlaybackOffsetMs: Int64 = 2_000
    static let minRate: Double = 0.9
    static let maxRate: Double = 1.1
    static let slewTauMs: Double = 2_000.0
    static let resetGapMs: Double = 5_000.0
    static let dotInset: CGFloat = 4
}

/// Unified shell playback timeline (architecture §21): tracks the curve's right-edge timestamp `end`
/// in sample `time_ms`, advancing at 1x against wall clock `nowMs - playbackOffsetMs` with bounded
/// [0.9, 1.1]x slew convergence and clamping within `[firstMs, latestMs]` without extrapolation.
final class ChartTimeline {
    private(set) var endMs: Double?
    private var lastNowMs: Double = 0

    func advance(
        nowMs: Double,
        firstMs: Int64,
        latestMs: Int64,
        moving: Bool = true,
        playbackOffsetMs: Int64? = nil
    ) -> Double {
        guard latestMs > 0 else {
            endMs = nil
            return 0
        }
        guard moving else {
            endMs = nil
            lastNowMs = nowMs
            return Double(latestMs)
        }
        let first = Double(firstMs)
        let latest = Double(latestMs)
        func clamp(_ t: Double) -> Double {
            min(latest, max(first, t))
        }
        let target = playbackOffsetMs.map { nowMs - Double($0) }
            ?? Double(latestMs - ChartPlaybackConstants.fallbackPlaybackOffsetMs)
        if let prev = endMs, latest >= prev, nowMs - lastNowMs <= ChartPlaybackConstants.resetGapMs {
            let dt = max(0, nowMs - lastNowMs)
            lastNowMs = nowMs
            let rate: Double
            if playbackOffsetMs != nil {
                let err = target - (prev + dt)
                rate = min(
                    ChartPlaybackConstants.maxRate,
                    max(ChartPlaybackConstants.minRate, 1.0 + err / ChartPlaybackConstants.slewTauMs)
                )
            } else {
                rate = 1.0
            }
            let next = clamp(prev + dt * rate)
            endMs = next
            return next
        }
        let snapped = clamp(target)
        endMs = snapped
        lastNowMs = nowMs
        return snapped
    }
}

struct ChartGeometry: Equatable {
    let runs: [[CGPoint]]
    let head: CGPoint?
}

func chartWindowMs(_ chart: PBMachineChartView) -> Int64 {
    let span = chart.windowEndMs - chart.windowStartMs
    return span > 0 ? max(1_000, span) : ChartPlaybackConstants.defaultWindowMs
}

func chartGapThresholdMs(_ chart: PBMachineChartView) -> Int64 {
    chart.gapThresholdMs > 0 ? max(1_000, chart.gapThresholdMs) : ChartPlaybackConstants.defaultGapMs
}

func chartX(timeMs: Double, endMs: Double, windowMs: Int64, plotWidth: CGFloat) -> CGFloat {
    let span = Double(max(1, windowMs))
    return CGFloat((timeMs - (endMs - span)) / span) * plotWidth
}

func chartY(value: Double, ceiling: Double, height: CGFloat, padY: CGFloat = 4) -> CGFloat {
    let cap = max(1.0, ceiling)
    let frac = min(1.0, max(0.0, value / cap))
    return padY + CGFloat(1.0 - frac) * max(0, height - 2 * padY)
}

func chartGeometry(
    points: [PBMachineChartPoint],
    endMs: Double,
    windowMs: Int64,
    gapThresholdMs: Int64,
    ceiling: Double,
    plotWidth: CGFloat,
    height: CGFloat,
    padY: CGFloat = 4
) -> ChartGeometry {
    guard !points.isEmpty else { return ChartGeometry(runs: [], head: nil) }
    let gapMs = Double(gapThresholdMs > 0 ? gapThresholdMs : ChartPlaybackConstants.defaultGapMs)
    let span = max(1, windowMs)

    var shown: [(t: Double, v: Double)] = []
    shown.reserveCapacity(points.count + 1)
    for i in points.indices {
        let pt = points[i]
        let t = Double(pt.timeMs)
        if t <= endMs {
            shown.append((t, pt.value))
        } else {
            if i > 0 {
                let prev = points[i - 1]
                let delta = Double(pt.timeMs - prev.timeMs)
                if delta > 0, delta <= gapMs, endMs > Double(prev.timeMs) {
                    let frac = (endMs - Double(prev.timeMs)) / delta
                    let value = prev.value + (pt.value - prev.value) * frac
                    shown.append((endMs, value))
                }
            }
            break
        }
    }

    let minKeep = endMs - Double(span) - gapMs
    var runs: [[CGPoint]] = []
    var current: [CGPoint] = []
    var lastTime: Double?
    var head: CGPoint?
    for sample in shown where sample.t >= minKeep {
        if let prev = lastTime, sample.t - prev > gapMs, !current.isEmpty {
            runs.append(current)
            current = []
        }
        let pt = CGPoint(
            x: chartX(timeMs: sample.t, endMs: endMs, windowMs: span, plotWidth: plotWidth),
            y: chartY(value: sample.v, ceiling: ceiling, height: height, padY: padY)
        )
        current.append(pt)
        head = pt
        lastTime = sample.t
    }
    if !current.isEmpty {
        runs.append(current)
    }
    return ChartGeometry(runs: runs, head: head)
}

func nearestSampleIndex(
    points: [PBMachineChartPoint],
    endMs: Double,
    windowMs: Int64,
    fracX: Double
) -> Int {
    guard !points.isEmpty else { return -1 }
    let span = Double(max(1, windowMs))
    let startMs = endMs - span
    let clampedFrac = min(1.0, max(0.0, fracX))
    let targetMs = startMs + span * clampedFrac
    var bestIdx = -1
    var bestDist = Double.infinity
    for (i, pt) in points.enumerated() {
        let t = Double(pt.timeMs)
        if t > endMs + 1.0 { continue }
        let dist = abs(t - targetMs)
        if dist < bestDist {
            bestDist = dist
            bestIdx = i
        }
    }
    if bestIdx >= 0 { return bestIdx }
    bestIdx = 0
    for (i, pt) in points.enumerated() {
        let dist = abs(Double(pt.timeMs) - targetMs)
        if dist < bestDist {
            bestDist = dist
            bestIdx = i
        }
    }
    return bestIdx
}

/// The smooth curve through the points, without overshoot (a monotone cubic).
func smoothPath(_ pts: [CGPoint]) -> Path {
    var path = Path()
    guard let first = pts.first else { return path }
    path.move(to: first)
    guard pts.count > 1 else { return path }
    let n = pts.count
    let dx = (0..<n - 1).map { pts[$0 + 1].x - pts[$0].x }
    let d = (0..<n - 1).map { dx[$0] == 0 ? CGFloat(0) : (pts[$0 + 1].y - pts[$0].y) / dx[$0] }
    var m = [CGFloat](repeating: 0, count: n)
    m[0] = d[0]
    m[n - 1] = d[n - 2]
    for i in 1..<max(1, n - 1) where n > 2 { m[i] = d[i - 1] * d[i] <= 0 ? 0 : (d[i - 1] + d[i]) / 2 }
    for i in 0..<n - 1 {
        if d[i] == 0 { m[i] = 0; m[i + 1] = 0; continue }
        let a = m[i] / d[i], b = m[i + 1] / d[i]
        let s = a * a + b * b
        if s > 9 { let t = 3 / s.squareRoot(); m[i] = t * a * d[i]; m[i + 1] = t * b * d[i] }
    }
    for i in 0..<n - 1 {
        let h = dx[i] / 3
        path.addCurve(
            to: pts[i + 1],
            control1: CGPoint(x: pts[i].x + h, y: pts[i].y + m[i] * h),
            control2: CGPoint(x: pts[i + 1].x - h, y: pts[i + 1].y - m[i + 1] * h)
        )
    }
    return path
}

/// The chart driven by Core's `PBMachineChartView`. Dragging dispatches scrub index changes; releasing clears scrub.
struct StatusChart: View {
    let chart: PBMachineChartView
    let color: Color
    let moving: Bool
    let onScrub: (Int32, Bool) -> Void
    var nowMs: () -> Double = { Date().timeIntervalSince1970 * 1000 }
    @State private var timeline = ChartTimeline()
    @State private var width: CGFloat = 0
    @GestureState private var pressing = false
    @State private var lastIndex: Int?

    private var firstMs: Int64 {
        chart.points.first?.timeMs ?? chart.windowStartMs
    }

    private var latestMs: Int64 {
        chart.points.last?.timeMs ?? chart.windowEndMs
    }

    private var playbackOffsetMs: Int64? {
        chart.hasPlaybackOffset_p ? chart.playbackOffsetMs : nil
    }

    private var windowMs: Int64 {
        chartWindowMs(chart)
    }

    private var gapThresholdMs: Int64 {
        chartGapThresholdMs(chart)
    }

    private var liveMoving: Bool {
        moving && !chart.hasScrub_p && !chart.points.isEmpty
    }

    private var plotWidth: CGFloat {
        max(1, width - ChartPlaybackConstants.dotInset)
    }

    private func currentEndMs() -> Double {
        guard liveMoving else { return Double(latestMs) }
        if let end = timeline.endMs { return end }
        guard latestMs > 0 else { return 0 }
        let target = playbackOffsetMs.map { nowMs() - Double($0) }
            ?? Double(latestMs - ChartPlaybackConstants.fallbackPlaybackOffsetMs)
        return min(Double(latestMs), max(Double(firstMs), target))
    }

    private func selectedIndex(at x: CGFloat) -> Int? {
        guard width > 0, !chart.points.isEmpty else { return nil }
        let idx = nearestSampleIndex(
            points: chart.points,
            endMs: currentEndMs(),
            windowMs: windowMs,
            fracX: Double(x / plotWidth)
        )
        return idx >= 0 ? idx : nil
    }

    private func pick(_ x: CGFloat) {
        guard let idx = selectedIndex(at: x) else { return }
        if idx != lastIndex {
            lastIndex = idx
            onScrub(Int32(idx), false)
            UISelectionFeedbackGenerator().selectionChanged()
        }
    }

    var body: some View {
        TimelineView(.animation(minimumInterval: nil, paused: !liveMoving)) { tl in
            let _ = tl.date
            let end = timeline.advance(
                nowMs: nowMs(),
                firstMs: firstMs,
                latestMs: latestMs,
                moving: liveMoving,
                playbackOffsetMs: playbackOffsetMs
            )
            Canvas { ctx, size in draw(&ctx, size, endMs: end) }
        }
        .frame(height: 104)
        .background(
            GeometryReader { g in
                Color.clear
                    .onAppear { width = g.size.width }
                    .onChange(of: g.size.width) { _, w in width = w }
            }
        )
        .contentShape(Rectangle())
        .gesture(
            DragGesture(minimumDistance: 0)
                .updating($pressing) { _, state, _ in state = true }
                .onChanged { pick($0.location.x) }
        )
        .onChange(of: pressing) { _, now in
            if !now && lastIndex != nil {
                lastIndex = nil
                onScrub(0, true)
            }
        }
    }

    private func draw(_ ctx: inout GraphicsContext, _ size: CGSize, endMs: Double) {
        let pts = chart.points
        guard !pts.isEmpty else { return }
        let ceiling = max(chart.ceiling, 1)
        let win = windowMs
        let h = size.height
        let pad: CGFloat = 4
        let plotW = max(1, size.width - ChartPlaybackConstants.dotInset)
        let geom = chartGeometry(
            points: pts,
            endMs: endMs,
            windowMs: win,
            gapThresholdMs: gapThresholdMs,
            ceiling: ceiling,
            plotWidth: plotW,
            height: h,
            padY: pad
        )

        ctx.drawLayer { layer in
            layer.clip(to: Path(CGRect(origin: .zero, size: size)))
            for runPts in geom.runs where runPts.count >= 2 {
                let line = smoothPath(runPts)
                var fill = line
                fill.addLine(to: CGPoint(x: runPts.last!.x, y: h))
                fill.addLine(to: CGPoint(x: runPts.first!.x, y: h))
                fill.closeSubpath()
                let top = runPts.map(\.y).min() ?? 0
                layer.fill(
                    fill,
                    with: .linearGradient(
                        Gradient(colors: [color.opacity(0.16), color.opacity(0)]),
                        startPoint: CGPoint(x: 0, y: top),
                        endPoint: CGPoint(x: 0, y: h)
                    )
                )
                layer.stroke(line, with: .color(color), style: StrokeStyle(lineWidth: 2, lineCap: .round, lineJoin: .round))
            }
        }

        if chart.hasScrub_p {
            let idx = Int(chart.scrubIndex)
            if pts.indices.contains(idx) {
                let s = pts[idx]
                let x = min(max(chartX(timeMs: Double(s.timeMs), endMs: endMs, windowMs: win, plotWidth: plotW), 0), plotW)
                var rule = Path()
                rule.move(to: CGPoint(x: x, y: 0))
                rule.addLine(to: CGPoint(x: x, y: h))
                ctx.stroke(rule, with: .color(DS.ink3), lineWidth: 1)
                let y = chartY(value: s.value, ceiling: ceiling, height: h, padY: pad)
                ctx.fill(Path(ellipseIn: CGRect(x: x - 3.5, y: y - 3.5, width: 7, height: 7)), with: .color(color))
            }
        } else if let head = geom.head {
            ctx.fill(Path(ellipseIn: CGRect(x: head.x - 3.5, y: head.y - 3.5, width: 7, height: 7)), with: .color(color))
        }
    }
}
