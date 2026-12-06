// What several screens need and would otherwise each write: the bar that
// says how the connection stands with the sheet behind it, one command with
// its progress, a session's history followed while a screen shows it, and a
// clock that stops in the background. Counterparts of Android's
// ui/Common.kt (`ConnBanner`, `now`) and ui/Actions.kt (`Action`).
import Observation
import RACore
import RAProto
import SwiftUI
import UIKit

/// How this device is called in iOS-specific sentences ("这台手机" / "这台 iPad").
@MainActor var thisDeviceWord: String {
    UIDevice.current.userInterfaceIdiom == .pad ? L10n.securityIosThisIpad() : L10n.securityIosThisPhone()
}

/// The connection notice of a page, under its navigation bar, in from the page's sides.
struct ConnectionBar: View {
    var body: some View { ConnectionStrip(inset: true) }
}

/// How the way to the server stands, as a strip of glass under a page's
/// title (design-system §6 「连接状态」, architecture §9 「断线时显示什么」):
/// driven directly by Core's `PBConnectionViewModel`.
struct ConnectionStrip: View {
    var inset = false
    @Environment(AccountContext.self) private var context: AccountContext?
    @State private var details = false

    static func stripData(for connection: PBConnectionViewModel) -> (text: String, symbol: String?, spinning: Bool, tone: NoticeTone, showDetails: Bool)? {
        if connection.hasBanner && connection.banner.visible {
            let banner = connection.banner
            switch banner.kind {
            case .noNetwork:
                return (banner.text.rendered(), "wifi.slash", false, .plain, banner.showDetails)
            case .waiting:
                return (banner.text.rendered(), nil, true, .plain, banner.showDetails)
            case .noServer:
                if banner.errorTone {
                    let detail = banner.hasDetailText ? banner.detailText.rendered() : ""
                    return (detail.or(banner.text.rendered()), "xmark", false, .error, banner.showDetails)
                }
                return (banner.text.rendered(), "icloud.slash", false, .plain, banner.showDetails)
            case .none, .unspecified, .UNRECOGNIZED:
                break
            }
        }
        if connection.hasClockSkewNotice {
            let clockText = connection.clockSkewNotice.rendered()
            if !clockText.isEmpty {
                return (clockText, "clock", false, .attention, false)
            }
        }
        return nil
    }

    var body: some View {
        if let context {
            let connection = context.core.connection
            // The details sheet hangs off an unconditional container so it stays
            // open when the connection recovers and the strip goes away.
            Group {
                if let item = Self.stripData(for: connection) {
                    let strip = Group {
                        if item.showDetails {
                            GlassStrip(text: item.text, symbol: item.symbol, spinning: item.spinning, tone: item.tone, action: L10n.commonDetails()) {
                                details = true
                            }
                        } else {
                            GlassStrip(text: item.text, symbol: item.symbol, spinning: item.spinning, tone: item.tone)
                        }
                    }
                    if inset {
                        strip.padding(.horizontal, DS.Space.l).padding(.vertical, 6)
                    } else {
                        strip
                    }
                }
            }
            .kitSheet(isPresented: $details) {
                ServerDetails(connection: connection) { details = false }
            }
        }
    }
}

/// Why the server is out of reach: the judgement first, the failure in the system's words last.
struct ServerDetails: View {
    let connection: PBConnectionViewModel
    let onClose: () -> Void
    @Environment(AppModel.self) private var model

    var body: some View {
        let details = connection.serverDetails
        let reason = details.hasReasonText ? details.reasonText.rendered() : ""
        SheetHead(L10n.connectionNoServer())
        Text(L10n.connectionIosExplanation())
            .font(.subheadline).ink(DS.ink2)
        if let server = model.account?.server {
            Text(L10n.connectionIosHost(host: hostOf(server))).font(.subheadline).ink(DS.ink2).padding(.top, 10)
        }
        // Since start nothing was reached: when it was last is not known here.
        if details.showDisconnectedAt {
            Ticking { now in
                Text(L10n.connectionIosDisconnectedAt(time: whenText(details.disconnectedAtMs, now: now))).font(.subheadline).ink(DS.ink2).padding(.top, 2)
            }
        }
        if !reason.isEmpty { Text(L10n.connectionIosReason(reason: reason)).font(.subheadline).ink(DS.ink2).padding(.top, 2) }
        Btn(L10n.connectionIosRetryNow()) {
            model.reconnectNow()
            onClose()
        }
        .padding(.top, 14)
    }
}

/// A server address without its scheme, as rows show it.
func hostOf(_ server: String) -> String {
    server.range(of: "://").map { String(server[$0.upperBound...]) } ?? server
}

private struct Tick: ViewModifier {
    @Binding var now: Int64
    let seconds: TimeInterval
    @Environment(AppModel.self) private var model

    func body(content: Content) -> some View {
        // Nothing ticks in the background (architecture §10 「后台和内存」); coming back starts with the time it is then.
        content.task(id: model.foreground) {
            guard model.foreground else { return }
            while !Task.isCancelled {
                now = nowMs()
                try? await Task.sleep(for: .seconds(seconds))
            }
        }
    }
}

extension View {
    /// Keeps `now` at the current time in milliseconds, renewed every
    /// `seconds` while the app is in front (Android's `now()`). The view
    /// stays what it was when the app comes back: a list keeps where it was
    /// scrolled to, a field what was typed.
    func ticking(_ now: Binding<Int64>, every seconds: TimeInterval = 30) -> some View {
        modifier(Tick(now: now, seconds: seconds))
    }
}

/// The current time in milliseconds, handed to `content` again every
/// `seconds` while the app is in front; for where only a part of a page
/// needs the time. `content` is drawn again with the new time, never built
/// anew: what it holds (scroll position, focus, its own state) stays.
struct Ticking<Content: View>: View {
    private let seconds: TimeInterval
    private let content: (Int64) -> Content
    @State private var now = nowMs()

    init(every seconds: TimeInterval = 30, @ViewBuilder content: @escaping (_ now: Int64) -> Content) {
        self.seconds = seconds
        self.content = content
    }

    var body: some View {
        content(now).ticking($now, every: seconds)
    }
}
