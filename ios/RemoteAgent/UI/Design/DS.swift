// The tokens of docs/design-system.md (client-v58) for the system-built
// interface: colours (§2), spacing and radii (§4). Each colour is named as
// the design system names it, so a rule there reads straight into code:
// `DS.ink2`, `DS.orangeInk`, `DS.gbg`.
//
// Where a system colour already means the same thing it is the system's:
// the page (`paper`) is systemBackground, the grey surface (`gbg`) is
// secondarySystemBackground and text (`ink`) is label, so they follow
// Increase Contrast and whatever the system does with them. The rest are
// the mockup's values (its `:root` and `[data-theme="dark"]`), because the
// system's are weaker than the 4.5:1 the design asks of text (secondaryLabel,
// systemBlue) or mean something else (systemGreen as a status).
//
// Type is the system's text styles, which are the design's sizes at the
// default Dynamic Type size and grow with it, and take Bold Text with them:
//
//   34 largeTitle · 22 title2 · 20 title3 · 17 body / headline (600)
//   15 subheadline · 13 footnote · 12 caption · 10 the tab labels (caption2)
//
// Weights by `.weight(_:)` or `.bold()`; code, paths and commands by
// `.monospaced()`. Icons are SF Symbols by the names in design-system §5.
import SwiftUI
import UIKit

enum DS {
    /// A colour of the light and the dark theme. `wide`: the values on a wide screen (a regular width), where the surfaces are the four levels of
    /// design-system §2 「宽屏表面」 and everything that names them follows.
    private static func dynamic(_ light: UInt32, _ dark: UInt32, alpha: (Double, Double) = (1, 1), wideAlpha: (Double, Double)? = nil, wide: (light: UInt32, dark: UInt32)? = nil) -> Color {
        Color(uiColor: UIColor { trait in
            let isWide = trait.horizontalSizeClass == .regular
            let (l, d) = isWide ? (wide?.light ?? light, wide?.dark ?? dark) : (light, dark)
            let a = isWide ? (wideAlpha ?? alpha) : alpha
            return trait.userInterfaceStyle == .dark ? rgb(d, a.1) : rgb(l, a.0)
        })
    }

    private static func rgb(_ hex: UInt32, _ alpha: Double) -> UIColor {
        UIColor(
            red: CGFloat(hex >> 16 & 0xff) / 255, green: CGFloat(hex >> 8 & 0xff) / 255, blue: CGFloat(hex & 0xff) / 255,
            alpha: alpha)
    }

    // Surfaces.

    /// The page: white, #0C0C0E in the dark.
    static let paper = dynamic(0xFFFFFF, 0x0C0C0E, wide: (0xFFFFFF, 0x19191C))
    /// The grey surface on the page: cards, grouped lists, the list of what waits, notices.
    static let gbg = dynamic(0xF5F5F7, 0x1C1C20, wide: (0xF5F5F7, 0x222226))
    /// The rounded lists on a sheet's `gbg`: white, one grey up from `gbg` in the dark.
    static let raised = dynamic(0xFFFFFF, 0x28282D, wide: (0xFFFFFF, 0x2B2B30))
    /// Level-3 anchored panels and their half-point rim.
    static let popover = dynamic(0xFFFFFF, 0x2B2B30)
    static let rim = dynamic(0x000000, 0xFFFFFF, alpha: (0.08, 0.10))
    /// Fields, the ＋ circle, inline code, bar track.
    static let fill = dynamic(0x000000, 0xFFFFFF, alpha: (0.05, 0.07))
    /// Secondary buttons, a segmented control's groove, the chosen tab's ground, project avatars.
    static let fill2 = dynamic(0x000000, 0xFFFFFF, alpha: (0.09, 0.13))
    /// Your message's bubble.
    static let bubble = dynamic(0xF0F0F3, 0x26262B, wide: (0xF5F5F7, 0x222226))
    /// The cards of 电脑状态 (`lift`): white, one grey up from the page in the dark.
    static let lift = dynamic(0xFFFFFF, 0x1C1C20, wide: (0xFFFFFF, 0x222226))
    /// The page of a page made of grouped lists (设置 and its pages, 电脑, 电脑状态, 账户额度, 项目管理, 附件存储, 定时详情, 新建定时), behind its `lift` cards: F4F4F7, #0C0C0E in the dark. Pages for reading are on `paper` with `gbg` cards.
    static let liftPage = dynamic(0xF4F4F7, 0x0C0C0E, wide: (0xF8F8FA, 0x19191C))
    /// The wide window's sidebar: F2F2F5 in the light theme, `gbg` in the dark.
    static let sidebar = dynamic(0xF2F2F5, 0x1C1C20, wide: (0xF2F2F5, 0x111113))
    /// On a wide screen, light theme only: the 0.5 hairline round a white card on a grouped page, and the 1 pt line round the message box.
    static let wideCardRim = dynamic(0x000000, 0x000000, alpha: (0.08, 0))
    static let wideBoxLine = dynamic(0x000000, 0x000000, alpha: (0.13, 0))

    // Text and graphics.

    /// Text, titles, main lines.
    static let ink = Color(uiColor: .label)
    /// Second lines, metadata, status words, times. The only other colour for text to be read.
    static let ink2 = dynamic(0x6E6E73, 0xA1A1A8)
    /// Arrows, placeholders, the idle ring: graphics, never text to be read.
    static let ink3 = dynamic(0xA1A1A6, 0x6E6E73)
    /// The not-connected dot, thin outlines of waiting bubbles, a quote's bar.
    static let faint = dynamic(0xD2D2D7, 0x48484A)
    /// 1 pt separators.
    static let sep = dynamic(0x000000, 0xFFFFFF, alpha: (0.09, 0.10))
    /// Big blocks of data: a ring, a bar, the disk bar, the top of a ranking. Quieter than `ink`, which stays for text and lines.
    static let data = dynamic(0x45454A, 0xC9C9CE)
    /// Quota progress fill for normal (above 20%) bars.
    static let barFg = dynamic(0x1D1D1F, 0xF5F5F7, alpha: (0.30, 0.32))

    // The one solid button of a screen.

    /// 墨色: near black, near white in the dark.
    static let btn = dynamic(0x1D1D1F, 0xF5F5F7)
    static let btnFg = dynamic(0xFFFFFF, 0x0C0C0E)

    // Colours that each mean one thing.

    /// What can be tapped as text, the chosen one's check, an unread result.
    static let blue = dynamic(0x0A66E0, 0x5AA9FF)
    /// Waits for you, as a graphic only: the dot, the number in the large title. Never for words: those are `orangeInk`.
    static let orange = dynamic(0xF26B00, 0xFF9F2E)
    /// Waits for you, as text: type words, reasons, the text of an orange notice.
    static let orangeInk = dynamic(0xB85000, 0xFFB25C)
    /// The ground of a notice that wants you to act.
    static let orangeSoft = dynamic(0xFFF2E6, 0xFF9F2E, alpha: (1, 0.14))
    /// The ground of a tab's count badge, and its figure.
    static let badge = dynamic(0xFF8A1F, 0xFF9F2E)
    static let badgeFg = dynamic(0x1D1D1F, 0x1D1D1F)
    /// Online, as a graphic only: the dot, a switch that is on. Words are `greenInk`.
    static let green = dynamic(0x2FB84F, 0x32D15D)
    /// Green as text: a diff's added lines.
    static let greenInk = dynamic(0x1F7A34, 0x4FDB78)
    /// The middle of the memory pressure scale, between its green and its red (`yellow`): nothing else.
    static let yellow = dynamic(0xFFCC00, 0xFFD60A)
    /// Danger and full access; failures.
    static let red = dynamic(0xD92018, 0xFF5F55)

    // The card of what waits for you: the one thing that floats on a page.

    /// Its ground: white, #242429 in the dark (#28282D on a wide screen, see `WaitingCard`).
    static let floatCard = dynamic(0xFFFFFF, 0x242429, wide: (0xFFFFFF, 0x28282D))
    /// Its 0.5 pt line.
    static let floatCardLine = dynamic(0x000000, 0xFFFFFF, alpha: (0.08, 0.09), wideAlpha: (0.08, 0.10))
    /// What a command sits in on it: F5F5F7, #151518 in the dark.
    static let cmdSlot = dynamic(0xF5F5F7, 0x151518)

    /// Spacing, multiples of 4 (design-system §4).
    enum Space {
        static let m: CGFloat = 12
        static let l: CGFloat = 16
        static let xl: CGFloat = 20
        /// A phone's lists and large titles keep this from the screen's edge.
        static let page: CGFloat = 24
        /// Cards and grouped lists keep this from the screen's edge.
        static let card: CGFloat = 16
    }

    /// Corner radii (design-system §4): 5-tier phone ladder 6 / 12 / 18 / 24 / 28. A pill is a `Capsule`.
    enum Radius {
        /// Inline code, an image's badge.
        static let inline: CGFloat = 6
        /// Choices on a list, small buttons.
        static let small: CGFloat = 12
        static let code: CGFloat = 12
        static let command: CGFloat = 12
        static let notice: CGFloat = 12
        static let group: CGFloat = 18
        /// The list of what waits.
        static let pending: CGFloat = 18
        static let card: CGFloat = 24
        /// The dark card and dialogs.
        static let darkCard: CGFloat = 24
        /// A bottom sheet's top corners.
        static let sheet: CGFloat = 28
    }

    /// The smallest side of anything that can be tapped.
    static let minHit: CGFloat = 44
    /// The phone's widest column of content on a wide screen.
    static let column: CGFloat = 760
}

extension View {
    /// The shadow of what floats over the page: the dark card, the ink button, a dialog (`float`).
    func floatShadow() -> some View {
        modifier(FloatShadow())
    }
}

private struct FloatShadow: ViewModifier {
    @Environment(\.colorScheme) private var scheme

    func body(content: Content) -> some View {
        content.shadow(color: .black.opacity(scheme == .dark ? 0.6 : 0.18), radius: 20, y: 16)
    }
}

import RAMarkdownUI

extension DS {
    /// A reply's Markdown in the design's tokens and design-system §7's
    /// sizes: text 17, headings 20 / 17 / 15, inline code 15, code blocks
    /// and tables 13. One theme for both: the colours resolve by the scheme.
    static let markdown: MarkdownTheme = {
        var t = MarkdownTheme(
            text: DS.ink, secondary: DS.ink2, muted: DS.ink2, line: DS.sep, soft: DS.gbg, chip: DS.fill, track: DS.faint,
            link: DS.blue, added: DS.greenInk, removed: DS.red)
        t.bodySize = 17
        t.bodyLineHeight = 1.55
        t.headingSizes = [20, 17, 15]
        t.inlineCodeSize = 15
        t.largeCodeSize = 17
        t.codeSize = 13
        t.tableHeadSize = 13
        t.tableCellSize = 13
        return t
    }()
}
