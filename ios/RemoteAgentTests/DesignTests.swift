import enum RACore.L10n
import Foundation
import RAProto
import SwiftUI
import Testing
import UIKit

@testable import RemoteAgent

private extension RGBA {
    var luminance: Double {
        func linear(_ c: Double) -> Double { c <= 0.03928 ? c / 12.92 : pow((c + 0.055) / 1.055, 2.4) }
        return 0.2126 * linear(r) + 0.7152 * linear(g) + 0.0722 * linear(b)
    }

    func contrast(with other: RGBA) -> Double {
        let (hi, lo) = (max(luminance, other.luminance), min(luminance, other.luminance))
        return (hi + 0.05) / (lo + 0.05)
    }

    func composited(over base: RGBA) -> RGBA {
        var out = RGBA(0)
        out.r = r * a + base.r * (1 - a)
        out.g = g * a + base.g * (1 - a)
        out.b = b * a + base.b * (1 - a)
        out.a = 1
        return out
    }
}

@MainActor
@Suite struct DesignTests {
    @Test func contrastIsTheWcagRatio() {
        #expect(abs(RGBA(0x000000).contrast(with: RGBA(0xFFFFFF)) - 21) < 0.001)
        #expect(RGBA(0x777777).contrast(with: RGBA(0x777777)) == 1)
    }

    @Test func aProjectIsNamedByItsLastFolder() {
        #expect(projectName("/Users/me/Code/foo") == "foo")
        #expect(projectName("/Users/me/Code/foo/") == "foo")
        #expect(projectName("/") == L10n.projectsUnknown())
    }

    @Test func allFivePalettesKeepTextContrastInLightAndDark() {
        defer { DS.setPalette(.defaultPalette) }
        for id in PaletteId.allCases {
            DS.setPalette(id)
            for style in [ColorScheme.light, .dark] {
                var env = EnvironmentValues()
                env.colorScheme = style
                func rgba(_ c: Color) -> RGBA {
                    var (r, g, b, a) = (CGFloat(0), CGFloat(0), CGFloat(0), CGFloat(0))
                    UIColor(cgColor: c.resolve(in: env).cgColor).getRed(&r, green: &g, blue: &b, alpha: &a)
                    var x = RGBA(0)
                    (x.r, x.g, x.b, x.a) = (Double(r), Double(g), Double(b), Double(a))
                    return x
                }
                let base = rgba(DS.base)
                let card = rgba(DS.card).composited(over: base)
                let dock = rgba(DS.dock)
                for ground in [base, card, dock] {
                    for text in [DS.ink, DS.ink2] {
                        let fg = rgba(text).composited(over: ground)
                        #expect(fg.contrast(with: ground) >= 4.5, "\(id) \(style) \(text) on \(ground)")
                    }
                }
                for text in [DS.link, DS.waitInk, DS.red] {
                    let fg = rgba(text).composited(over: base)
                    #expect(fg.contrast(with: base) >= 4.5, "\(id) \(style) \(text)")
                }
                #expect(rgba(DS.priInk).contrast(with: rgba(DS.pri)) >= 4.5, "\(id) \(style) pri")
                let tileOn = rgba(DS.tileOn)
                #expect(rgba(DS.onInk).contrast(with: tileOn) >= 4.5, "\(id) \(style) onInk")
                #expect(rgba(DS.onInk2).composited(over: tileOn).contrast(with: tileOn) >= 4.5, "\(id) \(style) onInk2")
            }
        }
    }

    @Test func wallAxialPointsMatchCssAngles() {
        let vertical = WallUIView.axialPoints(angleDeg: 180, size: CGSize(width: 393, height: 852))
        #expect(abs(vertical.start.x - 0.5) < 1e-6 && abs(vertical.start.y - 0) < 1e-6)
        #expect(abs(vertical.end.x - 0.5) < 1e-6 && abs(vertical.end.y - 1) < 1e-6)

        let wide = WallUIView.axialPoints(angleDeg: 168, size: CGSize(width: 1440, height: 900))
        let du = wide.end.x - wide.start.x
        let dv = wide.end.y - wide.start.y
        let norm2 = du * du + dv * dv
        let tTopLeft = ((0 - wide.start.x) * du + (0 - wide.start.y) * dv) / norm2
        let tBottomRight = ((1 - wide.start.x) * du + (1 - wide.start.y) * dv) / norm2
        #expect(abs(tTopLeft - 0) < 1e-5)
        #expect(abs(tBottomRight - 1) < 1e-5)
        #expect(WallNoiseCache.patternColor != nil)
    }

    @Test func glassFallsBackToOpaquePopWhenReduceTransparencyIsOn() {
        defer { DS.setPalette(.defaultPalette) }
        for id in PaletteId.allCases {
            DS.setPalette(id)
            var env = EnvironmentValues()
            env.colorScheme = .dark
            let opaque = Glass.surfaceColor(reduceTransparency: true).resolve(in: env)
            let pop = DS.pop.resolve(in: env)
            let translucent = Glass.surfaceColor(reduceTransparency: false).resolve(in: env)
            #expect(opaque == pop)
            #expect(opaque.opacity == 1)
            #expect(translucent.opacity < 1)
        }
    }

    @Test func scrollEdgeFadeCurveUsesFiveSegmentEaseAnd56PtMainBottomDepth() {
        #expect(ScrollEdgeFadeCurve.mainListBottomDepth == 56)
        #expect(ScrollEdgeFadeCurve.mainListBottomClearGap == 4)
        #expect(ScrollEdgeFadeCurve.minDepth == 24)
        #expect(ScrollEdgeFadeCurve.stops.count == 6)
        let expected: [(CGFloat, Double)] = [
            (0.0, 1.00),
            (0.2, 0.90),
            (0.4, 0.65),
            (0.6, 0.35),
            (0.8, 0.10),
            (1.0, 0.00),
        ]
        for (actual, want) in zip(ScrollEdgeFadeCurve.stops, expected) {
            #expect(abs(actual.location - want.0) < 1e-6)
            #expect(abs(actual.alpha - want.1) < 1e-6)
        }

        let badgeHost = UIHostingController(rootView: WaitAlertBadge())
        let badgeSize = badgeHost.sizeThatFits(in: CGSize(width: 100, height: 100))
        #expect(abs(badgeSize.width - 28) < 0.5 && abs(badgeSize.height - 28) < 0.5)
    }
}

@Suite struct AfterDismissTests {
    @Test func aRowThatClosesTheMenuActsOnceTheSheetHasGone() {
        var after = AfterDismiss()
        var ran = 0
        #expect(after.choose({ ran += 1 }, keepOpen: false) == nil)
        #expect(ran == 0)
        after.dismissed()?()
        #expect(ran == 1)
        // Swiping the sheet away later runs nothing again.
        #expect(after.dismissed() == nil)
    }

    @Test func aRowThatKeepsTheMenuOpenActsAtOnce() {
        var after = AfterDismiss()
        var ran = 0
        after.choose({ ran += 1 }, keepOpen: true)?()
        #expect(ran == 1)
        #expect(after.dismissed() == nil)
    }
}

@MainActor
@Suite struct ConnectionStripTests {
    @Test func resolvesCoreConnBannerAndClockSkewText() {
        var conn = PBConnectionViewModel()
        #expect(ConnectionStrip.stripData(for: conn) == nil)

        conn.banner = .with {
            $0.visible = true
            $0.kind = .noNetwork
            $0.text = .with { $0.key = "connection.no_network_empty" }
        }
        let noNet = ConnectionStrip.stripData(for: conn)
        #expect(noNet?.symbol == "wifi.slash")
        #expect(noNet?.showDetails == false)
        #expect(noNet?.text == L10n.connectionNoNetworkEmpty())

        conn.banner = .with {
            $0.visible = true
            $0.kind = .noServer
            $0.errorTone = true
            $0.showDetails = true
            $0.text = .with { $0.literal = "Server error: 503" }
        }
        let errBanner = ConnectionStrip.stripData(for: conn)
        #expect(errBanner?.tone == .error)
        #expect(errBanner?.symbol == "xmark")
        #expect(errBanner?.showDetails == true)
        #expect(errBanner?.text == "Server error: 503")

        conn.banner = .with {
            $0.visible = true
            $0.kind = .clockSkew
            $0.text = .with { $0.key = "errors.this_device_s_clock_is_behind_the_account_state" }
        }
        let skew = ConnectionStrip.stripData(for: conn)
        #expect(skew?.tone == .attention)
        #expect(skew?.symbol == "clock")
        #expect(skew?.text == L10n.errorsThisDeviceSClockIsBehindTheAccountState())
    }
}
