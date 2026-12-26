// What the settings pages share: the grey page they are all drawn on, the
// grey explanation under a group, the words for sizes and for a computer's
// state, and the sample values the pages show with `-demo`, where nothing
// answers a command.
import RACore
import RAProto
import SwiftUI
import UIKit

/// A settings page: the grey surface with its readable column, the
/// connection bar at the top, and the groups under it, scrolling. `refresh`
/// is what pulling down does.
struct SettingsPage<Content: View>: View {
    private let refresh: (@MainActor @Sendable () async -> Void)?
    private let content: Content

    init(
        refresh: (@MainActor @Sendable () async -> Void)? = nil,
        @ViewBuilder content: () -> Content
    ) {
        self.refresh = refresh
        self.content = content()
    }

    var body: some View {
        Page(gray: true) {
            let list = ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    ConnectionBar()
                    content
                    Color.clear.frame(height: 24)
                }
                .padding(.top, 8)
            }
            Group {
                if let refresh { list.refreshable { await refresh() } } else { list }
            }
            .startAtEndForScreenshots()
            .pageScroll()
        }
    }
}

/// What the group above needs said (design-system §1, level three): 13
/// muted, in line with the groups' labels. It sits 8 under its own card and
/// 20 over the next one, so that it reads as the first one's; several
/// follow each other 6 apart. Empty ones are left out.
struct GroupNote: View {
    private let notes: [String]
    private let color: Color

    init(_ notes: String..., color: Color = DS.ink2) { self.init(notes, color: color) }

    init(_ notes: [String], color: Color = DS.ink2) {
        self.notes = notes.filter { !$0.isEmpty }
        self.color = color
    }

    var body: some View {
        if !notes.isEmpty {
            VStack(alignment: .leading, spacing: 6) {
                ForEach(notes.indices, id: \.self) { Text(notes[$0]).font(.footnote).ink(color) }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, DS.Space.page)
            // A card leaves 12 under itself; a note takes 4 of them back.
            .padding(.top, -4).padding(.bottom, 20)
        }
    }
}

/// Words that stand on their own on a page (what it is for, what is
/// missing): 13 muted, where the groups' labels start. Orange or red only
/// when they warn.
struct Prose: View {
    private let text: String
    private let color: Color

    init(_ text: String, color: Color = DS.ink2) {
        self.text = text
        self.color = color
    }

    var body: some View {
        Text(text).font(.footnote).ink(color)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, DS.Space.page).padding(.bottom, 12)
    }
}

/// A notice between groups, at the cards' margin.
struct GroupBanner: View {
    private let text: String
    private let tone: BannerTone
    private let action: String?
    private let onAction: (() -> Void)?

    init(
        _ text: String, tone: BannerTone = .plain, action: String? = nil,
        onAction: (() -> Void)? = nil
    ) {
        self.text = text
        self.tone = tone
        self.action = action
        self.onAction = onAction
    }

    var body: some View {
        Banner(text, tone: tone, action: action, onAction: onAction)
            .padding(.horizontal, 16).padding(.bottom, 12)
    }
}

extension String {
    /// This text, or `other` when there is none.
    func or(_ other: @autoclosure () -> String) -> String { isEmpty ? other() : self }
}

#if DEBUG
/// Bytes as Core writes them on the storage rows: one decimal, and anything under a tenth of a MB said as such.
func imageBytes(_ n: Int64) -> String {
    if n == 0 { return "0 MB" }
    if n >= 1 && n < 104_858 { return L10n.settingsLessThan01Mib() }
    if n >= 1 << 30 { return String(format: "%.1f GB", Double(n) / 1_073_741_824) }
    return String(format: "%.1f MB", Double(n) / 1_048_576)
}
#endif

extension PBMachineStatusDot {
    var color: Color? {
        switch self {
        case .greenLive: DS.green
        case .orangeStatic: DS.waitB
        case .redStatic: DS.red
        case .grayStatic: DS.ink3
        case .unspecified, .UNRECOGNIZED: nil
        }
    }
}

/// Maps Core's `PBMachineStatusDot` onto a visible `Dot` or empty space.
@MainActor
@ViewBuilder
func machineStatusDotView(_ dot: PBMachineStatusDot, size: CGFloat = 8) -> some View {
    if let color = dot.color {
        Dot(color, size: size)
    }
}

/// What a client is, drawn as a computer's row draws its laptop: a browser, a tablet, a desktop or a phone.
func clientIcon(kind: PBClientIconKind) -> String {
    switch kind {
    case .tablet: "ipad"
    case .browser: "globe"
    case .desktop: "laptopcomputer"
    case .phone, .unspecified, .UNRECOGNIZED: "iphone"
    }
}

/// A client's row, the same wherever clients are listed (设置 and 设备): its
/// badge, its name, what it runs on under it, and at the right 当前客户端 or
/// when it was last used. A long press copies its ID, and renames or removes it
/// where the list offers that.
struct ClientRow: View {
    let client: PBClientRowView
    var onRename: (() -> Void)?
    var onRemove: (() -> Void)?
    @Environment(Navigator.self) private var nav

    var body: some View {
        let sub = client.subtitleText.rendered()
        let trailing = client.trailingText.rendered()
        GRow(
            client.displayName.or(L10n.securityNewDevice()),
            sub: sub.isEmpty ? nil : sub,
            value: trailing.isEmpty ? nil : trailing,
            chevron: true,
            valueColor: client.trailingWarning ? DS.waitInk : nil
        ) { nav.open(.client(id: client.deviceID)) }
        .lead { SymbolImage(clientIcon(kind: client.iconKind), size: 20, color: DS.ink2) }
        .contextMenu(on: [DS.base, DS.card], in: RoundedRectangle(cornerRadius: DS.Radius.group, style: .continuous)) {
            if let onRename { Button(L10n.sessionRename(), action: onRename) }
            Button(L10n.settingsIosCopyDeviceId()) { UIPasteboard.general.string = client.deviceID }
            if let onRemove {
                Button(L10n.commonRemove(), role: .destructive, action: onRemove)
            }
        }
    }
}

extension View {
    /// `-settingsEnd` (debug builds) opens a settings page scrolled to its end, to look at what is below the fold.
    @ViewBuilder func startAtEndForScreenshots() -> some View {
        #if DEBUG
            if ProcessInfo.processInfo.arguments.contains("-settingsEnd") {
                defaultScrollAnchor(.bottom)
            } else {
                self
            }
        #else
            self
        #endif
    }
}

#if DEBUG
    /// With `-demo` nothing answers a command, so the pages that ask a computer
    /// or the server show fixed answers instead, and `-settingsState <name>`
    /// picks which: a page's loading, failed and unknown-outcome states can be
    /// looked at without a computer that misbehaves on cue.
    ///
    ///   machine/<id>      loading, failed, saveFailed, saveUnknown, mismatch
    ///   connection        checking, serverDown, machineDown
    ///   image-storage     empty, clearing
    ///   licenses          <a licence's id>: opened on its text
    ///   client/<id>, devices   renaming, removing: with the dialog up
    enum SettingsDemo {
        static let state: String? = {
            let args = ProcessInfo.processInfo.arguments
            guard let i = args.firstIndex(of: "-settingsState"), i + 1 < args.count else {
                return nil
            }
            return args[i + 1]
        }()

        static var daemonSettings: PBDaemonSettings {
            PBDaemonSettings.with {
                $0.approvalTimeoutSeconds = 600
                $0.idleCloseMinutes = 360
                $0.imageUploadQuotaBytes = 1 << 30
                $0.defaultModel = "gpt-6-astra"
                $0.defaultEffort = "medium"
                $0.defaultMode = .ask
                $0.claude = .with {
                    $0.model = "claude-opus-5-5-preview-20261001-extended"
                }
                $0.antigravity = .with {
                    $0.model = "gemini-3.1-pro"
                    $0.effort = "high"
                    $0.mode = .ask
                }
            }
        }

        static var imageStorage: PBImageStorageUsage {
            .with {
                $0.uploadBytes = 187 << 20
                $0.reclaimableBytes = 96 << 20
                $0.reservedBytes = 3 << 20
                $0.cacheBytes = 41 << 20
                $0.emergencyReserveBytes = 256 << 20
            }
        }

        static func usageStats(
            request req: PBGetUsageStatsRequest,
            machineID _: String,
            now: Int64
        ) -> PBUsageStatsResponse {
            let bounds: [Int64] = req.bucketBoundsMs.count >= 2
                ? req.bucketBoundsMs
                : (0...7).map { now - Int64(7 - $0) * 86_400_000 }
            let avgSpan = bounds.count >= 2 ? Double(bounds.last! - bounds.first!) / Double(bounds.count - 1) : 86_400_000
            let gran: PBUsageBucketGranularity = avgSpan <= 7_200_000 ? .hour : (avgSpan <= 43_200_000 ? .sixHours : .day)
            let startMs = bounds.first ?? (now - 7 * 86_400_000)
            let endMs = bounds.last ?? now
            if state == "usageEmpty" {
                return .with {
                    $0.preset = req.preset == .unspecified ? .sevenDays : req.preset
                    $0.granularity = gran
                    $0.startMs = startMs
                    $0.endMs = endMs
                    $0.generatedAtMs = now
                    $0.sources = [
                        .with { $0.agent = .codex; $0.state = .ok },
                        .with { $0.agent = .claude; $0.state = .ok },
                        .with { $0.agent = .antigravity; $0.state = .unavailable },
                    ]
                }
            }

            func makeSeries(
                agent: PBAgent,
                model: String,
                cacheWrite: Bool,
                baseTok: Double,
                baseSpeed: Double,
                baseTtft: Double,
                phase: Double
            ) -> PBUsageSeries {
                var points: [PBUsageBucketPoint] = []
                var uncachedSum: UInt64 = 0
                var readSum: UInt64 = 0
                var writeSum: UInt64 = 0
                var outSum: UInt64 = 0
                var reasSum: UInt64 = 0
                var reqSum: UInt64 = 0
                var speedReqSum: UInt64 = 0
                let count = max(0, bounds.count - 1)
                for i in 0..<count {
                    let sMs = bounds[i]
                    let eMs = bounds[i + 1]
                    let wave = 0.65 + 0.45 * sin(Double(i) * 0.85 + phase) + 0.2 * cos(Double(i) * 0.4)
                    let active = !(gran == .day && count >= 7 && i == 2 && phase > 1.0)
                    let factor = active ? max(0.25, wave) : 0.0
                    let uncached = UInt64((baseTok * 0.22 * factor).rounded())
                    let read = UInt64((baseTok * 0.62 * factor).rounded())
                    let write = cacheWrite ? UInt64((baseTok * 0.08 * factor).rounded()) : 0
                    let out = UInt64((baseTok * 0.11 * factor).rounded())
                    let reas = agent == .codex ? out / 3 : 0
                    let reqs: UInt64 = active ? UInt64(max(2, Int((6.0 * factor).rounded()))) : 0
                    let sReqs: UInt64 = active ? reqs : 0
                    let p50 = active ? baseSpeed + 8.0 * sin(Double(i) * 0.7 + phase) : 0
                    let t50 = active ? baseTtft + 140.0 * cos(Double(i) * 0.6 + phase) : 0
                    uncachedSum += uncached
                    readSum += read
                    writeSum += write
                    outSum += out
                    reasSum += reas
                    reqSum += reqs
                    speedReqSum += sReqs
                    points.append(.with {
                        $0.startMs = sMs
                        $0.endMs = eMs
                        $0.uncachedInputTokens = uncached
                        $0.cacheReadTokens = read
                        $0.cacheWriteTokens = write
                        $0.outputTokens = out
                        $0.reasoningOutputTokens = reas
                        $0.usageRequestCount = reqs
                        $0.speedRequestCount = sReqs
                        if sReqs > 0 {
                            $0.speedP10 = max(12, p50 * 0.74)
                            $0.speedP50 = p50
                            $0.speedP90 = p50 * 1.28
                            $0.ttftP10Ms = max(180, t50 * 0.68)
                            $0.ttftP50Ms = t50
                            $0.ttftP90Ms = t50 * 1.52
                        }
                    })
                }
                let inDenom = Double(uncachedSum + readSum + writeSum)
                let cur = PBUsagePeriodSummary.with {
                    $0.uncachedInputTokens = uncachedSum
                    $0.cacheReadTokens = readSum
                    $0.cacheWriteTokens = writeSum
                    $0.outputTokens = outSum
                    $0.reasoningOutputTokens = reasSum
                    $0.usageRequestCount = reqSum
                    $0.speedRequestCount = speedReqSum
                    if inDenom > 0 {
                        $0.hasCacheHitRate_p = true
                        $0.cacheHitRate = Double(readSum) / inDenom
                    }
                    if speedReqSum > 0 {
                        $0.hasSpeed_p = true
                        $0.speedP10 = baseSpeed * 0.75
                        $0.speedP50 = baseSpeed
                        $0.speedP90 = baseSpeed * 1.29
                        $0.hasTtft_p = true
                        $0.ttftP10Ms = baseTtft * 0.7
                        $0.ttftP50Ms = baseTtft
                        $0.ttftP90Ms = baseTtft * 1.5
                        $0.recent10SpeedCount = 10
                        $0.recent10SpeedP50 = baseSpeed + 4.5
                    }
                }
                let prev = PBUsagePeriodSummary.with {
                    $0.uncachedInputTokens = UInt64(Double(uncachedSum) * 0.85)
                    $0.cacheReadTokens = UInt64(Double(readSum) * 0.82)
                    $0.cacheWriteTokens = UInt64(Double(writeSum) * 0.88)
                    $0.outputTokens = UInt64(Double(outSum) * 0.84)
                    $0.usageRequestCount = max(3, reqSum > 2 ? reqSum - 2 : 0)
                    $0.speedRequestCount = max(3, speedReqSum > 2 ? speedReqSum - 2 : 0)
                    if inDenom > 0 {
                        $0.hasCacheHitRate_p = true
                        $0.cacheHitRate = max(0, (Double(readSum) / inDenom) - 0.04)
                    }
                    if speedReqSum > 0 {
                        $0.hasSpeed_p = true
                        $0.speedP10 = baseSpeed * 0.72
                        $0.speedP50 = baseSpeed * 0.94
                        $0.speedP90 = baseSpeed * 1.24
                        $0.hasTtft_p = true
                        $0.ttftP10Ms = baseTtft * 0.74
                        $0.ttftP50Ms = baseTtft * 1.08
                        $0.ttftP90Ms = baseTtft * 1.55
                    }
                }
                return .with {
                    $0.agent = agent
                    $0.model = model
                    $0.cacheWriteSupported = cacheWrite
                    $0.current = cur
                    $0.previous = prev
                    $0.buckets = points
                }
            }

            return .with {
                $0.preset = req.preset == .unspecified ? .sevenDays : req.preset
                $0.granularity = gran
                $0.startMs = startMs
                $0.endMs = endMs
                $0.generatedAtMs = now
                $0.sources = [
                    .with { $0.agent = .codex; $0.state = .ok },
                    .with { $0.agent = .claude; $0.state = .ok },
                    .with { $0.agent = .antigravity; $0.state = .unavailable },
                ]
                $0.series = [
                    makeSeries(agent: .codex, model: "gpt-6-astra", cacheWrite: false, baseTok: 18_500_000, baseSpeed: 74, baseTtft: 820, phase: 0.2),
                    makeSeries(agent: .claude, model: "claude-sonnet-5-5", cacheWrite: true, baseTok: 11_200_000, baseSpeed: 62, baseTtft: 1_150, phase: 1.4),
                    makeSeries(agent: .claude, model: "claude-opus-5-5-preview", cacheWrite: true, baseTok: 4_800_000, baseSpeed: 48, baseTtft: 1_480, phase: 2.3),
                ]
            }
        }

        static var connectionQualityGroups: [PBDiagGroupView] {
            func msg(_ key: String, _ args: [PBCoreTextArg] = []) -> PBCoreText {
                .with { $0.key = key; $0.args = args }
            }
            func str(_ name: String, _ val: String) -> PBCoreTextArg {
                .with { $0.name = name; $0.strValue = val }
            }
            func int(_ name: String, _ val: Int64) -> PBCoreTextArg {
                .with { $0.name = name; $0.intValue = val }
            }
            func row(_ labelKey: String, _ value: PBCoreText) -> PBDiagRowView {
                .with { $0.labelText = msg(labelKey); $0.valueText = value }
            }
            return [
                .with {
                    $0.titleText = msg("connection.quality_window", [int("days", 6)])
                    $0.rows = [
                        row("connection.quality_relay_drops", msg("connection.quality_drops_val", [int("count", 5), str("suspect", "1")])),
                        row("connection.quality_relay_reasons", .with { $0.literal = "disconnected ×3, timeout ×2" }),
                        row("connection.quality_relay_recovery", msg("connection.quality_count_hist", [str("count", "5"), str("lat", "0.5-1s / 2-5s / 3.8s")])),
                        row("connection.quality_fg_resume", msg("connection.quality_fg_val", [str("total", "14"), str("instant", "8"), str("lat", "0.5-1s / 1-2s / 2.1s")])),
                        row("connection.quality_net_recovery", msg("connection.quality_count_hist", [str("count", "6"), str("lat", "0.5-1s / 2-5s / 4.6s")])),
                        row("connection.quality_direct_attempts", msg("connection.quality_direct_rate", [str("ratio", "18/24 (75%)"), str("lost", "2"), str("lat", "0.5-1s / 2-5s")])),
                        row("connection.quality_direct_pairs", .with { $0.literal = "host_v6->host_v6 ×11, srflx_v4->host_v4 ×7" }),
                        row("connection.quality_direct_fails", .with { $0.literal = "nat_ice ×4, ipv6_silent ×2" }),
                        row("connection.quality_approval_routes", msg("connection.quality_approval_val", [str("total", "32"), str("dist", "19/12/0/1"), str("lat", "<=200ms / 0.5-1s")])),
                    ]
                }
            ]
        }
    }
#endif

/// What keeps a computer's settings from being changed at all: it left the account, it is away, or one side needs an update.
struct MachineStateBanner: View {
    let vm: PBMachineSettingsViewModel

    var body: some View {
        let text = (vm.hasRemovedBanner ? vm.removedBanner : vm.offlineOrMismatchBanner).rendered()
        // Only an update is for the user to do.
        if !text.isEmpty { GroupBanner(text, tone: vm.member && vm.online && vm.protocolMismatch != 0 ? .warn : .plain) }
    }
}

/// What went wrong reading or saving a computer's settings.
struct MachineSettingsBanners: View {
    let vm: PBMachineSettingsViewModel
    let onRetry: () -> Void

    var body: some View {
        let unread = vm.settingsError.rendered(), unsaved = vm.saveError.rendered()
        if vm.online && !unread.isEmpty { GroupBanner(unread, tone: .error, action: L10n.commonRetry(), onAction: onRetry) }
        if !unsaved.isEmpty {
            // Nobody knows whether it was saved: reading it again tells.
            GroupBanner(unsaved, tone: vm.saveUnknown ? .warn : .error, action: vm.saveUnknown ? L10n.settingsIosReload() : nil, onAction: vm.saveUnknown ? onRetry : nil)
        }
    }
}
