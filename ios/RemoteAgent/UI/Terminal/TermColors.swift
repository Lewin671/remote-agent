// The terminal's own dark colours, in either theme: the emulator draws its
// screen on `bg`, and what frames it (the bars, the keys, the reader)
// matches it so the screen does not sit in a box of another black.
import SwiftUI
import UIKit

enum TermColors {
    static var bg: Color { PalettesGenerated.resolve(DS.palette, dark: true).term }
    static var bar: Color { PalettesGenerated.resolve(DS.palette, dark: true).sheet }
    static var key: Color { PalettesGenerated.resolve(DS.palette, dark: true).soft }
    static let fg = rgb(0xE6EDF3)
    static let text = rgb(0xE6EDF3)
    static let dim = rgb(0x9DA7B3)
    static let tool = rgb(0x9DA7B3)
    static var link: Color { PalettesGenerated.resolve(DS.palette, dark: true).link }
    static var line: Color { PalettesGenerated.resolve(DS.palette, dark: true).hair }
    static var rule: Color { PalettesGenerated.resolve(DS.palette, dark: true).hair }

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

