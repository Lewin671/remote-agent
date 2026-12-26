import RACore
import RAProto
import SwiftUI

struct LiveLine: View {
    let dot: PBMachineStatusDot
    let text: String
    @Environment(\.accessibilityReduceMotion) private var reduce
    @State private var breathe = false

    var body: some View {
        HStack(spacing: 6) {
            dotView
            Text(text).font(.subheadline).foregroundStyle(DS.ink2).lineLimit(1)
        }
        .accessibilityElement(children: .combine)
    }

    @ViewBuilder private var dotView: some View {
        let color = dot.color ?? DS.ink3
        ZStack {
            if dot == .greenLive {
                Circle()
                    .stroke(DS.green.opacity(breathe ? 0 : 0.22), lineWidth: breathe ? 5 : 3)
                    .frame(width: 7 + (breathe ? 5 : 3), height: 7 + (breathe ? 5 : 3))
            }
            Circle().fill(color).frame(width: 7, height: 7)
        }
        .frame(width: 17, height: 17)
        .onAppear {
            guard dot == .greenLive, !reduce else { return }
            withAnimation(.easeInOut(duration: 1.2).repeatForever(autoreverses: true)) { breathe = true }
        }
        .accessibilityHidden(true)
    }
}

struct Kick: View {
    let symbol: StatusSymbol
    let label: String
    let color: Color

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: symbol.rawValue).font(.system(size: 14, weight: .semibold))
            Text(label).font(.footnote.weight(.semibold))
        }
        .foregroundStyle(color)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(label)
    }
}

/// Highlights digits inside `3.2 负载` / `Load 3.2`.
func highlightDigits(_ full: String, bold: Color, rest: Color) -> Text {
    var out = AttributedString(full)
    out.foregroundColor = rest
    out.font = .footnote
    if let r = full.range(of: #"\d+(?:\.\d+)?"#, options: .regularExpression),
       let attrRange = Range(r, in: out)
    {
        out[attrRange].foregroundColor = bold
        out[attrRange].font = Font.system(.subheadline, design: .rounded).weight(.semibold)
    }
    return Text(out)
}

struct HeroContent: View {
    let machineID: String
    let metric: StatusMetric
    let cpu: PBMachineCpuSection
    let mem: PBMachineMemorySection
    let dim: Bool
    let chartOn: Bool
    let moving: Bool
    let onScrub: (Int32, Bool) -> Void
    let onStep: (Int) -> Void

    private var chart: PBMachineChartView {
        metric == .cpu ? cpu.chart : mem.chart
    }

    private var figure: (value: String, number: Double, unit: String) {
        if chart.hasScrub_p {
            return (chart.scrubValueText.or("—"), chart.scrubNumericValue, chart.scrubUnit)
        }
        if metric == .cpu {
            return (cpu.valueText.or("—"), cpu.value, cpu.unit)
        }
        let unit = mem.hasValue_p ? mem.caption.rendered().or(mem.unit) : mem.unit
        return (mem.valueText.or("—"), mem.value, unit)
    }

    private func sideLines(_ alignment: HorizontalAlignment, ink: Color, ink2: Color) -> some View {
        VStack(alignment: alignment, spacing: 0) {
            if metric == .cpu {
                let d1 = cpu.detail.rendered()
                let d2 = cpu.detail2.rendered()
                if !d1.isEmpty { highlightDigits(d1, bold: ink, rest: ink2).monospacedDigit() }
                if !d2.isEmpty { Text(d2).font(.footnote).foregroundStyle(ink2) }
            } else {
                let summary = mem.totalText.rendered()
                if !summary.isEmpty { Text(summary).font(.footnote).foregroundStyle(ink2) }
            }
        }
    }

    var body: some View {
        let ink = dim ? DS.ink3 : DS.ink
        let ink2 = dim ? DS.ink3 : DS.ink2
        let fig = figure
        let label = metric == .cpu ? L10n.machineStatusCpu() : L10n.machineStatusMemory()

        VStack(alignment: .leading, spacing: 0) {
            let figureBlock = VStack(alignment: .leading, spacing: 4) {
                Kick(symbol: metric == .cpu ? .cpu : .memory, label: label, color: ink2)
                HStack(alignment: metric == .cpu ? .top : .lastTextBaseline, spacing: 4) {
                    RollingText(text: fig.value, number: fig.number)
                        .figure(52, style: .largeTitle, limit: 1.7)
                        .foregroundStyle(ink)
                        .minimumScaleFactor(0.5)
                    if metric == .cpu {
                        Text(fig.unit.or("%"))
                            .figure(24, style: .title2, limit: 1.7)
                            .foregroundStyle(ink)
                            .padding(.top, 7)
                    } else if !fig.unit.isEmpty {
                        Text(fig.unit)
                            .figure(24, style: .title2, limit: 1.4)
                            .foregroundStyle(ink2)
                            .lineLimit(1)
                            .minimumScaleFactor(0.6)
                    }
                }
            }

            ViewThatFits(in: .horizontal) {
                HStack(alignment: .bottom, spacing: 12) {
                    figureBlock
                    Spacer(minLength: 0)
                    sideLines(.trailing, ink: ink, ink2: ink2)
                        .multilineTextAlignment(.trailing)
                        .padding(.bottom, 8)
                }
                VStack(alignment: .leading, spacing: 6) {
                    figureBlock
                    sideLines(.leading, ink: ink, ink2: ink2)
                        .multilineTextAlignment(.leading)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
            }
            .padding(.horizontal, 18)

            if dim || !chart.visible || chart.points.isEmpty {
                Color.clear.frame(height: 16)
            } else {
                if chartOn {
                    StatusChart(chart: chart, color: ink, moving: moving, onScrub: onScrub)
                        .id(machineID)
                        .padding(.top, 6)
                        .accessibilityElement(children: .ignore)
                        .accessibilityLabel(chart.a11YSummary.rendered())
                        .accessibilityValue(chart.hasScrub_p ? chart.scrubA11YValue.rendered() : "")
                        .accessibilityAdjustableAction { dir in onStep(dir == .increment ? 1 : -1) }
                        .accessibilityAction(named: Text(L10n.machineStatusA11YPrevSample())) { onStep(-1) }
                        .accessibilityAction(named: Text(L10n.machineStatusA11YNextSample())) { onStep(1) }
                        .accessibilityIdentifier(StatusID.chart.rawValue)
                } else {
                    Color.clear.frame(height: 104).padding(.top, 6)
                }
                if metric == .memory {
                    let word = mem.pressureText.rendered()
                    if !word.isEmpty {
                        Text(word)
                            .font(.footnote.weight(.semibold))
                            .foregroundStyle(mem.pressure.ink(DS.ink2))
                            .frame(maxWidth: .infinity, alignment: .trailing)
                            .padding(.trailing, 18)
                            .padding(.top, 2)
                    }
                }
                HStack {
                    Text(L10n.machineStatusAxis2Min())
                    Spacer(minLength: 4)
                    Text(L10n.machineStatusAxis1Min())
                    Spacer(minLength: 4)
                    Text(L10n.machineStatusAxisNow())
                }
                .font(.caption2).foregroundStyle(DS.ink3).lineLimit(1).minimumScaleFactor(0.8)
                .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
                .padding(.horizontal, 18).padding(.top, 6).padding(.bottom, 13)
                .accessibilityHidden(true)
            }
        }
        .padding(.top, 16)
        .frame(maxWidth: .infinity, alignment: .topLeading)
    }
}

struct LargeFigure: View {
    let value: String
    let number: Double
    let unit: String
    let color: Color
    let unitColor: Color

    var body: some View {
        ViewThatFits(in: .horizontal) {
            HStack(alignment: .lastTextBaseline, spacing: 3) {
                RollingText(text: value, number: number).figure(34, style: .title, limit: 1.6).foregroundStyle(color)
                Text(unit).figure(17, style: .body, limit: 1.6).foregroundStyle(unitColor).lineLimit(1)
            }
            VStack(alignment: .leading, spacing: 0) {
                RollingText(text: value, number: number).figure(34, style: .title, limit: 1.6).foregroundStyle(color)
                Text(unit).figure(17, style: .body, limit: 1.6).foregroundStyle(unitColor)
            }
        }
        .padding(.top, 6)
    }
}

struct SayLines: View {
    let first: String
    let firstColor: Color
    var second: String?
    var secondColor: Color = DS.ink2
    var third: String?
    var breakAtComma = false
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Text(first).font(.footnote.weight(.semibold)).foregroundStyle(firstColor)
            if let second, !second.isEmpty { line(second) }
            if let third, !third.isEmpty { line(third) }
        }
        .padding(.top, 10)
    }

    @ViewBuilder private func line(_ line: String) -> some View {
        if breakAtComma, let i = line.firstIndex(where: { $0 == "，" || $0 == "," }) {
            ViewThatFits(in: .horizontal) {
                Text(line).font(.footnote).foregroundStyle(secondColor).lineLimit(1)
                VStack(alignment: .leading, spacing: 0) {
                    Text(String(line[...i])).font(.footnote).foregroundStyle(secondColor)
                    Text(String(line[line.index(after: i)...]).trimmingCharacters(in: .whitespaces))
                        .font(.footnote)
                        .foregroundStyle(secondColor)
                }
            }
        } else if typeSize.isAccessibilitySize || typeSize >= .xxxLarge {
            Text(line).font(.footnote).foregroundStyle(secondColor)
        } else {
            Text(line).font(.footnote).foregroundStyle(secondColor).lineLimit(1).minimumScaleFactor(0.75)
        }
    }
}

struct SmallTile: View {
    let metric: StatusMetric
    let cpu: PBMachineCpuSection
    let mem: PBMachineMemorySection
    let dim: Bool
    let onTap: () -> Void

    var body: some View {
        let ink = dim ? DS.ink3 : DS.ink
        let ink2 = dim ? DS.ink3 : DS.ink2
        let fig: (value: String, number: Double, unit: String) = if metric == .memory {
            (mem.valueText.or("—"), mem.value, mem.hasValue_p ? mem.caption.rendered().or(mem.unit) : mem.unit)
        } else {
            (cpu.valueText.or("—"), cpu.value, cpu.unit)
        }

        Button(action: onTap) {
            VStack(alignment: .leading, spacing: 0) {
                if metric == .memory {
                    let pressureWord = mem.pressureText.rendered()
                    let totalLine = mem.totalText.rendered()
                    Kick(symbol: .memory, label: L10n.machineStatusMemory(), color: ink2)
                    LargeFigure(value: fig.value, number: fig.number, unit: fig.unit, color: ink, unitColor: ink2)
                    if mem.hasPressurePosition_p {
                        PressureScale(position: mem.pressurePosition)
                            .padding(.top, 14)
                            .opacity(dim ? 0.5 : 1)
                    }
                    Spacer(minLength: 0)
                    SayLines(
                        first: pressureWord.or(totalLine),
                        firstColor: dim ? DS.ink3 : mem.pressure.ink(DS.ink),
                        second: pressureWord.isEmpty ? nil : totalLine,
                        secondColor: ink2,
                        breakAtComma: true
                    )
                } else {
                    let d1 = cpu.detail.rendered()
                    let d2 = cpu.detail2.rendered()
                    Kick(symbol: .cpu, label: L10n.machineStatusCpu(), color: ink2)
                    LargeFigure(value: fig.value, number: fig.number, unit: fig.unit, color: ink, unitColor: ink2)
                    Spacer(minLength: 0)
                    SayLines(
                        first: d1,
                        firstColor: ink,
                        second: d2.isEmpty ? nil : d2,
                        secondColor: ink2
                    )
                }
            }
            .padding(.init(top: 14, leading: 16, bottom: 15, trailing: 16))
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(metric == .cpu ? cpu.a11YLabel.rendered() : mem.a11YLabel.rendered())
        .accessibilityAddTraits(.isButton)
        .accessibilityIdentifier(metric == .cpu ? StatusID.cpuCard.rawValue : StatusID.memoryCard.rawValue)
    }
}

struct DiskTile: View {
    let disk: PBMachineDiskSection
    let dim: Bool
    let onTap: () -> Void

    var body: some View {
        let bad = disk.state == .critical
        let ink = dim ? DS.ink3 : disk.state.ink(DS.ink)
        let ink2 = dim ? DS.ink3 : (bad ? DS.red : DS.ink2)
        let fig = (
            value: disk.valueText.or("—"),
            number: disk.value,
            unit: disk.caption.rendered().or(disk.unit)
        )

        Button(action: onTap) {
            VStack(alignment: .leading, spacing: 0) {
                Kick(symbol: .disk, label: L10n.machineStatusDisk(), color: dim ? DS.ink3 : DS.ink2)
                LargeFigure(value: fig.value, number: fig.number, unit: fig.unit, color: ink, unitColor: ink2)
                if disk.hasUsedFraction_p {
                    DiskBar(usedFraction: disk.usedFraction, state: disk.state)
                        .padding(.top, 12)
                        .opacity(dim ? 0.5 : 1)
                }
                Spacer(minLength: 0)
                SayLines(
                    first: disk.stateBadge.rendered(),
                    firstColor: ink,
                    second: disk.detail.rendered(),
                    secondColor: ink2,
                    third: disk.detail2.rendered()
                )
            }
            .padding(.init(top: 14, leading: 16, bottom: 15, trailing: 16))
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
            .background(PageCardGround())
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(disk.a11YLabel.rendered())
        .accessibilityAddTraits(.isButton)
        .accessibilityHint(L10n.machineStatusAgentUsage())
        .accessibilityIdentifier(StatusID.diskCard.rawValue)
    }
}

struct UsageRowView: View {
    let row: PBMachineUsageRow
    let primary: String
    let bar: Double
    let top: Bool
    let last: Bool
    let dim: Bool
    let onTap: () -> Void
    @Environment(\.accessibilityReduceMotion) private var reduce

    var body: some View {
        let tappable = !row.sessionID.isEmpty
        let title = row.title.rendered().or(row.id)
        let secondary = row.secondary.rendered()
        let spoken = [title, primary, secondary].filter { !$0.isEmpty }.joined(separator: L10n.commonIosSpokenSeparator())

        let inner = HStack(alignment: .top, spacing: 12) {
            icon.padding(.top, 1)
            VStack(alignment: .leading, spacing: 6) {
                HStack(alignment: .firstTextBaseline, spacing: 10) {
                    Text(title).font(.system(.callout)).foregroundStyle(dim ? DS.ink3 : DS.ink).lineLimit(1).truncationMode(.tail)
                    Spacer(minLength: 0)
                    Text(primary).figure(16, .medium, style: .callout, limit: 1.6).monospacedDigit().foregroundStyle(dim ? DS.ink3 : DS.ink).lineLimit(1).fixedSize()
                }
                UsageMeter(fraction: bar) {
                    Capsule().fill(dim || !top ? DS.ink3 : DS.data).frame(height: 5)
                    Text(secondary).font(.system(size: 12.5)).monospacedDigit().foregroundStyle(dim ? DS.ink3 : DS.ink2).lineLimit(1)
                }
                .animation(reduce ? nil : .timingCurve(0.2, 0.8, 0.2, 1, duration: 0.3), value: bar)
            }
            .padding(.bottom, 12)
            .overlay(alignment: .bottom) { if !last { Rectangle().fill(DS.hair).frame(height: 0.5) } }
        }
        .padding(.leading, 16).padding(.trailing, 16).padding(.top, 11)
        .contentShape(Rectangle())

        if tappable {
            Button(action: onTap) { inner }
                .buttonStyle(RowPressStyle())
                .accessibilityElement(children: .ignore)
                .accessibilityLabel(spoken)
                .accessibilityAddTraits(.isButton)
        } else {
            inner
                .accessibilityElement(children: .ignore)
                .accessibilityLabel(spoken)
        }
    }

    @ViewBuilder private var icon: some View {
        let glyph = !row.sessionID.isEmpty && row.agent != .unspecified ? AgentGlyph(row.agent) : nil
        ZStack {
            RoundedRectangle(cornerRadius: 8, style: .continuous).fill(DS.soft)
            if let glyph {
                AgentMarkShape(glyph: glyph).fill(dim ? DS.ink3 : DS.ink2).frame(width: 16, height: 16)
            } else {
                Image(systemName: StatusSymbol.process.rawValue).font(.system(size: 14, weight: .medium)).foregroundStyle(dim ? DS.ink3 : DS.ink2)
            }
        }
        .frame(width: 30, height: 30)
    }
}
