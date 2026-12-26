import RACore
import RAProto
import SwiftUI
import UIKit

// MARK: - 4 Stacked Charts + Shared X-Axis + Hold/Drag Scrub

struct UsageChartsStack: View {
    let vm: PBCoreUsageViewModel
    let isWide: Bool
    let onScrub: (Int32, Bool) -> Void

    @State private var lastBucket: Int?

    var body: some View {
        let barH: CGFloat = isWide ? 150 : 108
        let stripH: CGFloat = isWide ? 34 : 26
        let barChart = vm.hasBarChart ? vm.barChart : PBCoreUsageBarChartView()
        let buckets = barChart.buckets
        let n = buckets.count
        let hero = vm.hasHero ? vm.hero : PBCoreUsageHeroView()
        let scrubbing = hero.scrubbing && n > 0
        let scrubIdx = Int(hero.scrubBucketIndex)
        let hasSelected = hero.hasSelectedModel_p

        let ticks = barChart.ticks

        VStack(alignment: .leading, spacing: 4) {
            ZStack(alignment: .topLeading) {
                VStack(alignment: .leading, spacing: 12) {
                    UsageBarChartCanvas(
                        barChart: barChart,
                        hasSelected: hasSelected,
                        scrubbing: scrubbing,
                        scrubIdx: scrubIdx,
                        height: barH
                    )

                    UsageStripBlock(
                        label: L10n.usageStripCacheHit(),
                        unit: nil,
                        strip: vm.hasCacheHitStrip ? vm.cacheHitStrip : PBCoreUsageMetricStripView(),
                        scrubbing: scrubbing,
                        scrubIdx: scrubIdx,
                        height: stripH
                    )

                    UsageStripBlock(
                        label: L10n.usageStripSpeed(),
                        unit: L10n.usageKpiUnitToks(),
                        strip: vm.hasOutputSpeedStrip ? vm.outputSpeedStrip : PBCoreUsageMetricStripView(),
                        scrubbing: scrubbing,
                        scrubIdx: scrubIdx,
                        height: stripH
                    )

                    UsageStripBlock(
                        label: L10n.usageStripTtft(),
                        unit: nil,
                        strip: vm.hasTtftStrip ? vm.ttftStrip : PBCoreUsageMetricStripView(),
                        scrubbing: scrubbing,
                        scrubIdx: scrubIdx,
                        height: stripH
                    )
                }

                if scrubbing && scrubIdx >= 0 && scrubIdx < n {
                    Canvas { ctx, size in
                        let cx = (CGFloat(scrubIdx) + 0.5) / CGFloat(n) * size.width
                        var path = Path()
                        path.move(to: CGPoint(x: cx, y: 0))
                        path.addLine(to: CGPoint(x: cx, y: size.height))
                        ctx.stroke(path, with: .color(DS.ink2), lineWidth: 1)
                    }
                    .allowsHitTesting(false)
                }
            }
            .overlay {
                ChartHold(
                    onBegin: { Haptics.prepareSelection() },
                    onMove: { share in
                        guard n > 0 else { return }
                        let bucket = max(0, min(n - 1, Int(share * CGFloat(n))))
                        guard bucket != lastBucket else { return }
                        lastBucket = bucket
                        Haptics.selection()
                        onScrub(Int32(bucket), false)
                    },
                    onEnd: {
                        lastBucket = nil
                        onScrub(0, true)
                    }
                )
            }

            UsageAxisView(ticks: ticks)
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(vm.hasChartsA11YLabel ? vm.chartsA11YLabel.rendered() : "")
    }
}

/// Reads the charts under a finger held still for 0.15 s and then moved: where it is, as a share of the width.
/// A finger that moves sooner scrolls the page. A SwiftUI long press sequenced before a drag cannot say this: it keeps
/// the scroll view under it from moving at all.
private struct ChartHold: UIViewRepresentable {
    var onBegin: () -> Void = {}
    let onMove: (CGFloat) -> Void
    let onEnd: () -> Void

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    func makeUIView(context: Context) -> UIView {
        let view = UIView()
        let hold = UILongPressGestureRecognizer(target: context.coordinator, action: #selector(Coordinator.held))
        hold.minimumPressDuration = 0.15
        hold.allowableMovement = 10
        view.addGestureRecognizer(hold)
        return view
    }

    func updateUIView(_ view: UIView, context: Context) { context.coordinator.hold = self }

    @MainActor final class Coordinator: NSObject {
        var hold: ChartHold

        init(_ hold: ChartHold) { self.hold = hold }

        @objc func held(_ press: UILongPressGestureRecognizer) {
            guard let view = press.view, view.bounds.width > 0 else { return }
            switch press.state {
            case .began:
                hold.onBegin()
                hold.onMove(press.location(in: view).x / view.bounds.width)
            case .changed:
                hold.onMove(press.location(in: view).x / view.bounds.width)
            case .ended, .cancelled, .failed:
                hold.onEnd()
            default:
                break
            }
        }
    }
}

private struct UsageBarChartCanvas: View {
    let barChart: PBCoreUsageBarChartView
    let hasSelected: Bool
    let scrubbing: Bool
    let scrubIdx: Int
    let height: CGFloat

    var body: some View {
        let buckets = barChart.buckets
        let n = buckets.count
        let topPad: CGFloat = 12
        let midY = topPad + (height - topPad) / 2

        Canvas { ctx, size in
            let w = size.width
            let innerH = max(1, size.height - topPad)

            var gTop = Path()
            gTop.move(to: CGPoint(x: 0, y: topPad))
            gTop.addLine(to: CGPoint(x: w, y: topPad))
            ctx.stroke(gTop, with: .color(DS.hair), lineWidth: 0.5)

            var gMid = Path()
            gMid.move(to: CGPoint(x: 0, y: midY))
            gMid.addLine(to: CGPoint(x: w, y: midY))
            ctx.stroke(gMid, with: .color(DS.hair), lineWidth: 0.5)

            let yMax = Double(barChart.yMax)
            if yMax > 0 && n > 0 {
                let bw = w / CGFloat(n)
                let gap: CGFloat = n > 26 ? 2 : 3
                let barW = max(1, bw - gap)

                for (i, b) in buckets.enumerated() {
                    func bar(_ tokens: UInt64, _ color: Color) {
                        guard tokens > 0 else { return }
                        let h = min(innerH, max(1.5, CGFloat(Double(tokens) / yMax) * innerH))
                        let rect = CGRect(x: CGFloat(i) * bw + gap / 2, y: size.height - h, width: barW, height: h)
                        ctx.fill(Path(roundedRect: rect, cornerRadius: 1.5), with: .color(color))
                    }
                    // One model in front of all of them together.
                    if hasSelected { bar(b.allTokens, DS.soft) }
                    bar(hasSelected ? b.selectedTokens : b.allTokens, scrubbing && scrubIdx == i ? DS.ink : DS.data)
                }

                if barChart.hasYMaxText {
                    drawHaloLabel(ctx, text: barChart.yMaxText.rendered(), x: w, bottomY: topPad - 2)
                }
            }

            var base = Path()
            base.move(to: CGPoint(x: 0, y: size.height - 0.5))
            base.addLine(to: CGPoint(x: w, y: size.height - 0.5))
            ctx.stroke(base, with: .color(DS.faint), lineWidth: 1)
        }
        .frame(height: height)
    }

    private func drawHaloLabel(_ ctx: GraphicsContext, text: String, x: CGFloat, bottomY: CGFloat) {
        let halo = ctx.resolve(Text(text).font(.system(size: 10.5)).monospacedDigit().foregroundStyle(DS.base))
        let ink = ctx.resolve(Text(text).font(.system(size: 10.5)).monospacedDigit().foregroundStyle(DS.ink2))
        let anchor = CGPoint(x: x, y: bottomY)
        for r in [1.3, 2.5] as [CGFloat] {
            for k in 0..<12 {
                let angle = Double(k) * (.pi / 6.0)
                let dx = CGFloat(cos(angle)) * r
                let dy = CGFloat(sin(angle)) * r
                ctx.draw(halo, at: CGPoint(x: anchor.x + dx, y: anchor.y + dy), anchor: .bottomTrailing)
            }
        }
        ctx.draw(ink, at: anchor, anchor: .bottomTrailing)
    }
}

private struct UsageStripBlock: View {
    let label: String
    let unit: String?
    let strip: PBCoreUsageMetricStripView
    let scrubbing: Bool
    let scrubIdx: Int
    let height: CGFloat

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            if !strip.hasRange_p {
                HStack(spacing: 6) {
                    Text(label).scaledFont(12, relativeTo: .caption).foregroundStyle(DS.ink2)
                    Text("–")
                        .scaledFont(13.5, weight: .semibold, relativeTo: .footnote)
                        .foregroundStyle(DS.ink3)
                        .accessibilityLabel(L10n.usageNoSampleA11Y())
                }
                .frame(minHeight: 17)
                Color.clear.frame(height: height)
            } else {
                let curStr = strip.hasCurrentValueText ? strip.currentValueText.rendered() : "–"
                let minStr = strip.hasMinValueText ? strip.minValueText.rendered() : ""
                let maxStr = strip.hasMaxValueText ? strip.maxValueText.rendered() : ""

                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(label).scaledFont(12, relativeTo: .caption).foregroundStyle(DS.ink2)
                    Text(curStr)
                        .scaledFont(13.5, weight: .semibold, relativeTo: .footnote)
                        .monospacedDigit()
                        .foregroundStyle(strip.hasValue_p ? DS.ink : DS.ink3)
                    if strip.hasValue_p, let unit {
                        Text(unit).scaledFont(12, relativeTo: .caption).foregroundStyle(DS.ink2)
                    }
                    Spacer()
                    if strip.showRange {
                        let rangeText = [minStr, maxStr].joined(separator: " – ")
                        Text(rangeText)
                            .scaledFont(11, relativeTo: .caption2)
                            .monospacedDigit()
                            .foregroundStyle(DS.ink2)
                    }
                }
                .frame(minHeight: 17)

                Canvas { ctx, size in
                    let w = size.width
                    let h = size.height
                    let pad: CGFloat = 3
                    let innerH = max(1, h - pad * 2)
                    let span = max(strip.scaleMax - strip.scaleMin, 1e-9)

                    func coord(_ pts: [PBCoreUsageStripPointView], _ i: Int) -> CGPoint? {
                        guard i >= 0, i < pts.count, pts[i].hasValue_p else { return nil }
                        let n = pts.count
                        let x = (CGFloat(i) + 0.5) / CGFloat(n) * w
                        let y = h - pad - CGFloat((pts[i].value - strip.scaleMin) / span) * innerH
                        return CGPoint(x: x, y: y)
                    }

                    func drawSeries(_ pts: [PBCoreUsageStripPointView], color: Color, width: CGFloat, drawDots: Bool) {
                        var path = Path()
                        var pen = false
                        for i in 0..<pts.count {
                            guard let pt = coord(pts, i) else {
                                pen = false
                                continue
                            }
                            let prev = coord(pts, i - 1)
                            let next = coord(pts, i + 1)
                            if prev == nil && next == nil {
                                if drawDots {
                                    ctx.fill(
                                        Path(ellipseIn: CGRect(x: pt.x - 1.8, y: pt.y - 1.8, width: 3.6, height: 3.6)),
                                        with: .color(color)
                                    )
                                }
                                pen = false
                                continue
                            }
                            if !pen { path.move(to: pt) } else { path.addLine(to: pt) }
                            pen = true
                        }
                        if !path.isEmpty {
                            ctx.stroke(
                                path,
                                with: .color(color),
                                style: StrokeStyle(lineWidth: width, lineCap: .round, lineJoin: .round)
                            )
                        }
                    }

                    let hasSel = !strip.selectedPoints.isEmpty
                    let frontPts = hasSel ? strip.selectedPoints : strip.allPoints
                    if hasSel { drawSeries(strip.allPoints, color: DS.faint, width: 1.2, drawDots: false) }
                    drawSeries(frontPts, color: DS.ink2, width: 1.6, drawDots: true)

                    let mark = scrubbing
                        ? coord(frontPts, scrubIdx)
                        : coord(frontPts, Int(strip.lastValidIndex))
                    if let mark {
                        if scrubbing {
                            let ringRect = CGRect(x: mark.x - 3, y: mark.y - 3, width: 6, height: 6)
                            ctx.fill(Path(ellipseIn: ringRect), with: .color(DS.base))
                            ctx.stroke(Path(ellipseIn: ringRect), with: .color(DS.ink), lineWidth: 1.6)
                        } else {
                            let dotRect = CGRect(x: mark.x - 2.2, y: mark.y - 2.2, width: 4.4, height: 4.4)
                            ctx.fill(Path(ellipseIn: dotRect), with: .color(DS.ink2))
                        }
                    }
                }
                .frame(height: height)
            }
        }
    }
}

struct UsageAxisView: View {
    let ticks: [PBCoreUsageAxisTickView]

    var body: some View {
        GeometryReader { geo in
            let w = geo.size.width
            ZStack(alignment: .topLeading) {
                ForEach(Array(ticks.enumerated()), id: \.offset) { _, tick in
                    let anchorX = CGFloat(tick.pct) / 100 * w
                    let alignment: Alignment = tick.align < 0 ? .topLeading : (tick.align > 0 ? .topTrailing : .top)
                    let posX: CGFloat = tick.align < 0 ? 0 : (tick.align > 0 ? w : anchorX)
                    Text(tick.label.rendered())
                        .scaledFont(10.5, relativeTo: .caption2)
                        .monospacedDigit()
                        .foregroundStyle(DS.ink2)
                        .lineLimit(1)
                        .fixedSize()
                        .position(x: posX, y: 11)
                        .frame(width: 0, alignment: alignment)
                }
            }
        }
        .frame(height: 20)
    }
}
