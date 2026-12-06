import RACore
import RAProto
import SwiftUI
import UIKit

/// 连接检测 (client-v66 「连接检测」): how long a round trip takes now on
/// each stretch of the way, the nearest first: this device's network, the
/// server (/healthz median of 3), then each online computer via Core's
/// `MachineLatencyView` (`probe_latency`), all run by Core once
/// `ConnCheckStart` arrives. Measured when opened and on 再测一次; nothing
/// runs in the background (architecture §9 「连接检测」).
struct ConnectionCheckScreen: View {
    @Environment(AppModel.self) private var model
    @Environment(AccountContext.self) private var context
    /// Bumped by 再测一次.
    @State private var run = 0
    @State private var nowMs: Int64 = Int64(Date().timeIntervalSince1970 * 1000)
    @State private var qualityCopied = false
    @State private var qualityCopyTask: Task<Void, Never>?
    @State private var confirmingClearQuality = false
    #if DEBUG
    @State private var demoQualityCleared = false
    #endif

    var body: some View {
        let settingsVM = context.core.settings
        let cc = settingsVM.connCheck
        let machines = settingsVM.machines
        let isConnected = cc.connState == .connected
        let connStep = cc.connStep.rendered()
        let connecting = !isConnected && !connStep.isEmpty && cc.connStartedAtMs > 0
        let busy = cc.serverState == .checking || cc.machinesBusy
        let qualityGroups = displayedQualityGroups(cc)
        SettingsPage {
            GroupCard {
                livePushRow(cc)
                let network = cc.networkAvailable
                GRow(L10n.connectionLocalNetwork(), value: network ? L10n.connectionWorking() : L10n.connectionUnavailable()).valueLead { Dot(network ? DS.green : DS.ink3) }
                serverRow(cc)
                for m in machines {
                    let tag = m.disambiguator.isEmpty ? nil : m.disambiguator
                    let tagA11y = m.hasDisambiguatorA11Y ? m.disambiguatorA11Y.rendered() : nil
                    if m.online, m.hasLatency {
                        ConnCheckMachineRow(card: m, tag: tag, tagA11y: tagA11y)
                    } else if !m.online {
                        GRow(m.name, tag: tag, tagA11y: tagA11y, value: L10n.commonIosOffline()).valueLead { Dot(DS.ink3) }
                    } else {
                        GRow(m.name, tag: tag, tagA11y: tagA11y, value: m.statusText.rendered().or(L10n.connectionNotChecked()))
                    }
                }
            }
            .padding(.top, 4)
            if !isConnected {
                let notice = disconnectedNotice(cc, connecting: connecting, connStep: connStep)
                if !notice.isEmpty {
                    GroupNote(notice)
                }
            }
            let foot = cc.footerText.rendered().or(L10n.connectionLatencyIsOneRoundTripTheServerRowMeasures())
            GroupNote(foot)
            if !isConnected {
                Btns {
                    Btn(L10n.connectionReconnectNow(), kind: .primary) { model.reconnectNow() }
                    Btn(L10n.connectionTestAgain(), enabled: !busy, background: DS.gbg) { run += 1 }
                }
                .padding(.horizontal, 16)
            } else {
                Btn(L10n.connectionTestAgain(), enabled: !busy, background: DS.gbg) { run += 1 }
                    .padding(.horizontal, 16)
            }
            if !qualityGroups.isEmpty {
                ForEach(Array(qualityGroups.enumerated()), id: \.offset) { _, group in
                    let title = group.titleText.rendered()
                    if !title.isEmpty { GroupLabel(title) }
                    GroupCard {
                        for row in group.rows {
                            GRow(row.labelText.rendered(), value: row.valueText.rendered(), valueLines: nil)
                        }
                    }
                }
                Btns {
                    Btn(qualityCopied ? L10n.commonCopied() : L10n.connectionQualityCopy(), background: DS.gbg) {
                        UIPasteboard.general.string = formatConnectionQualitySummary(qualityGroups)
                        qualityCopied = true
                        qualityCopyTask?.cancel()
                        qualityCopyTask = Task {
                            try? await Task.sleep(for: .seconds(1.5))
                            if !Task.isCancelled { qualityCopied = false }
                        }
                    }
                    Btn(L10n.connectionQualityClear(), kind: .negative, background: DS.gbg) {
                        confirmingClearQuality = true
                    }
                }
                .padding(.horizontal, 16)
            }
        }
        .navBar(L10n.homeConnectionCheck())
        .debugSignal("check.again") { run += 1 }
        .confirm(
            isPresented: $confirmingClearQuality,
            title: L10n.connectionQualityClear(),
            text: L10n.connectionQualityClearConfirm(),
            confirm: L10n.connectionQualityClear(),
            danger: true
        ) {
            #if DEBUG
            if model.isDemo { demoQualityCleared = true }
            #endif
            context.dispatch { $0.settings.connectionQualityReset = PBConnectionQualityResetAction() }
        }
        .task(id: run) {
            await context.coreHost.openSettings()
            await context.coreHost.dispatch(PBCoreEvent.with { $0.settings.connCheckStart = PBConnCheckStartEvent() })
        }
        .task(id: connecting ? cc.connStartedAtMs : 0) {
            guard connecting else { return }
            nowMs = Int64(Date().timeIntervalSince1970 * 1000)
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(1))
                guard !Task.isCancelled else { break }
                nowMs = Int64(Date().timeIntervalSince1970 * 1000)
            }
        }
        .onDisappear {
            qualityCopyTask?.cancel()
            qualityCopyTask = nil
            context.dispatch { $0.settings.connCheckStop = PBConnCheckStopEvent() }
        }
    }

    private func displayedQualityGroups(_ cc: PBConnCheckSummaryView) -> [PBDiagGroupView] {
        if !cc.qualityGroups.isEmpty { return cc.qualityGroups }
        #if DEBUG
        if model.isDemo && !demoQualityCleared && SettingsDemo.state != "empty" {
            return SettingsDemo.connectionQualityGroups
        }
        #endif
        return []
    }

    private func livePushRow(_ cc: PBConnCheckSummaryView) -> GRow {
        let row = GRow(L10n.connectionLivePush(), value: cc.livePushText.rendered())
        if let color = connDotColor(cc.livePushDot) {
            return row.valueLead { Dot(color) }
        }
        return row
    }

    private func disconnectedNotice(_ cc: PBConnCheckSummaryView, connecting: Bool, connStep: String) -> String {
        if connecting {
            let elapsed = max(0, Int((nowMs - cc.connStartedAtMs) / 1000))
            let lastFail = cc.lastFailureText.rendered()
            let prev = lastFail.isEmpty ? "" : L10n.connectionLastFailure(value: lastFail)
            let action = cc.everOnline
                ? L10n.connectionReconnectingConnCheckLabel()
                : L10n.connectionConnectingConnCheckLabel()
            return L10n.connectionSecElapsed(count: elapsed, detail: connStep, previousFailure: prev, value: action)
        }
        return cc.disconnectedHintText.rendered()
    }

    /// The server's row: rendered directly from Core's /healthz verdict.
    private func serverRow(_ cc: PBConnCheckSummaryView) -> GRow {
        let title = L10n.securityServer()
        let sub = hostOf(context.account.server)
        let value = cc.serverValueText.rendered()
        switch cc.serverState {
        case .working, .slow:
            let row = GRow(title, sub: sub, value: value, valueColor: DS.ink2)
            if let color = connDotColor(cc.serverDot) {
                return row.valueLead { Dot(color) }
            }
            return row
        case .unavailable:
            return GRow(title, sub: sub, value: value.or(L10n.connectionNoResponse()), valueColor: DS.red)
        case .notChecked:
            return GRow(title, sub: sub, value: value.or(L10n.connectionNotChecked()))
        default:
            return GRow(title, sub: sub, value: value.or(L10n.connectionChecking()))
                .valueLead { Mark(Mark.progress, color: DS.ink2, size: 13, relativeTo: .footnote) }
        }
    }
}

private func connDotColor(_ dot: PBMachineStatusDot) -> Color? {
    switch dot {
    case .greenLive: DS.green
    case .orangeStatic: DS.orange
    case .redStatic: DS.red
    case .grayStatic: DS.faint
    case .unspecified, .UNRECOGNIZED: nil
    }
}

/// Joins the already-rendered quality groups into plain text for the clipboard (no statistical rules).
func formatConnectionQualitySummary(_ groups: [PBDiagGroupView]) -> String {
    var lines: [String] = []
    for group in groups {
        let title = group.titleText.rendered()
        if !title.isEmpty { lines.append(title) }
        for row in group.rows {
            lines.append("\(row.labelText.rendered()): \(row.valueText.rendered())")
        }
    }
    return lines.joined(separator: "\n")
}

/// One online computer in 连接检测, drawn from Core's `MachineLatencyView`:
/// name, the route summary under it and the total at its end, then the
/// network and computer segments (and waiting for direct, after a reroute)
/// as two aligned columns, a slow or stuck one in bold `ink`.
private struct ConnCheckMachineRow: View {
    let card: PBMachineListCardView
    let tag: String?
    let tagA11y: String?

    var body: some View {
        let lat = card.latency
        let a11y = lat.a11YText.rendered()
        VStack(alignment: .leading, spacing: 0) {
            head(lat)
            if !lat.segments.isEmpty || !lat.noteText.rendered().isEmpty {
                VStack(alignment: .leading, spacing: 2) {
                    ForEach(Array(lat.segments.enumerated()), id: \.offset) { _, seg in
                        segment(seg)
                    }
                    let note = lat.noteText.rendered()
                    if !note.isEmpty {
                        Text(note).font(.footnote).ink(DS.ink2)
                            .fixedSize(horizontal: false, vertical: true)
                            .padding(.top, lat.segments.isEmpty ? 0 : 2)
                    }
                }
                .padding(.horizontal, 14)
                .padding(.top, -4)
                .padding(.bottom, 11)
            }
        }
        .accessibilityElement(children: a11y.isEmpty ? .combine : .ignore)
        .modifier(OptionalA11yLabel(text: a11y))
    }

    private func head(_ lat: PBMachineLatencyView) -> GRow {
        let summary = lat.routeSummaryText.rendered()
        let sub = summary.isEmpty ? nil : summary
        let value = lat.valueText.rendered()
        switch lat.state {
        case .measuring:
            return GRow(card.name, tag: tag, tagA11y: tagA11y, sub: sub, value: value.or(L10n.connectionChecking()))
                .valueLead { Mark(Mark.progress, color: DS.ink2, size: 13, relativeTo: .footnote) }
        case .done:
            return GRow(card.name, tag: tag, tagA11y: tagA11y, sub: sub, value: value, valueColor: DS.ink2)
                // Slow asks nothing of you: a light grey dot, not orange (design-system §2).
                .valueLead { Dot(lat.slow ? DS.faint : DS.green) }
        case .failed:
            return GRow(card.name, tag: tag, tagA11y: tagA11y, sub: sub, value: value, valueColor: DS.red)
        default:
            return GRow(card.name, tag: tag, tagA11y: tagA11y, sub: sub, value: value.or(L10n.connectionNotChecked()))
        }
    }

    private func segment(_ seg: PBMachineLatencySegment) -> some View {
        let strong = seg.slow || seg.stuck
        let label = seg.labelText.rendered()
        let slowTag = seg.slow ? seg.slowLabelText.rendered() : ""
        let left = slowTag.isEmpty ? label : label + " · " + slowTag
        let detail = seg.detailText.rendered()
        return VStack(alignment: .leading, spacing: 1) {
            HStack(alignment: .firstTextBaseline, spacing: 12) {
                Text(left).frame(maxWidth: .infinity, alignment: .leading)
                Text(seg.valueText.rendered()).monospacedDigit().lineLimit(1).fixedSize()
            }
            .font(.footnote.weight(strong ? .semibold : .regular))
            .ink(strong ? DS.ink : DS.ink2)
            if !detail.isEmpty {
                Text(detail).font(.caption).ink(DS.ink2).fixedSize(horizontal: false, vertical: true)
            }
        }
    }
}

private struct OptionalA11yLabel: ViewModifier {
    let text: String
    func body(content: Content) -> some View {
        if text.isEmpty { content } else { content.accessibilityLabel(text) }
    }
}
