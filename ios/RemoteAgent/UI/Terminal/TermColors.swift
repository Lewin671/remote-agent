// The terminal's own dark colours, in either theme: the emulator draws its
// screen on `bg`, and what frames it (the bars, the keys, the reader)
// matches it so the screen does not sit in a box of another black.
import SwiftUI
import UIKit

enum TermColors {
    private static var dark: PaletteTokens { PalettesGenerated.resolve(DS.palette, dark: true) }
    static var bg: Color { dark.term }
    static var bar: Color { dark.sheet }
    static var key: Color { dark.soft }
    static var fg: Color { dark.ink }
    /// Default terminal foreground & cursor (`#d3dbe6`, `answers.md` #19).
    static let text = rgb(0xD3DBE6)
    static var dim: Color { dark.ink2 }
    static var tool: Color { dark.ink2 }
    static var link: Color { dark.link }
    static var line: Color { dark.hair }
    static var rule: Color { dark.hair }

    private static func rgb(_ hex: UInt32) -> Color {
        Color(red: Double(hex >> 16 & 0xff) / 255, green: Double(hex >> 8 & 0xff) / 255, blue: Double(hex & 0xff) / 255)
    }
}

/// One colour as 8-bit sRGB with an alpha.
struct RGBA: Sendable, Equatable {
    var r: Double
    var g: Double
    var b: Double
    var a: Double

    /// `hex` is 0xRRGGBB.
    init(_ hex: UInt32, alpha: Double = 1) {
        r = Double(hex >> 16 & 0xff) / 255
        g = Double(hex >> 8 & 0xff) / 255
        b = Double(hex & 0xff) / 255
        a = alpha
    }
}

