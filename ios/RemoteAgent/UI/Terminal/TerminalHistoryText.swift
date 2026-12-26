// The reader's text: the styled runs of a history line drawn as plain
// attributed text, in the colours and font the live terminal is showing
// (architecture §11 「回看历史」). The runs come pre-parsed from clientcore
// (`PBCoreTerminalHistoryParsedPage` / `PBCoreTerminalHistoryRun`); what is
// here is colours and layout, which need UIKit.
//
// The sixteen basic colours are the ones the live SwiftTerm view was
// installed with — its `Color.terminalAppColors`, which this client never
// replaces — and 16...255 are the xterm cube and grey ramp SwiftTerm derives
// from them, so a coloured line looks the same before and after the switch.
// A default foreground or background is the view's own (TermColors.text /
// TermColors.bg). Dim is the live view's ~50% brightness, inverse swaps the
// two, and bold and italic come from the monospaced system font.
//
// A line is already the pane's width, so nothing wraps. East Asian wide
// characters are two cells in the emulator but about 1.6 cells wide in SF
// Mono with PingFang behind it, so each is followed by enough kern to make
// it exactly two; that is what keeps columns under a ruler line lined up.
import RACore
import RAProto
import SwiftUI
import UIKit

@MainActor
enum TerminalHistoryText {
    /// Shared 16 ANSI colours installed into both SwiftTerm and the history reader.
    private static let basic: [RGBA] = PalettesGenerated.terminal.ansi16Hex.map { RGBA($0) }

    /// The 256 the emulator can name: the sixteen above, then the xterm cube
    /// and the grey ramp, as SwiftTerm's `generateXtermPalette` builds them.
    private static let palette: [RGBA] = {
        var colors = basic
        let v: [UInt8] = [0x00, 0x5f, 0x87, 0xaf, 0xd7, 0xff]
        for i in 0..<216 {
            colors.append(RGBA(UInt32(v[(i / 36) % 6]) << 16 | UInt32(v[(i / 6) % 6]) << 8 | UInt32(v[i % 6])))
        }
        for i in 0..<24 {
            let c = UInt8(8 + i * 10)
            colors.append(RGBA(UInt32(c) << 16 | UInt32(c) << 8 | UInt32(c)))
        }
        return colors
    }()

    static var background: UIColor { UIColor(TermColors.bg) }
    static var foreground: UIColor { PalettesGenerated.terminal.foregroundUIColor }
    /// The grey of the reader's one status line, under the terminal's own font.
    static let status = UIColor(TermColors.tool)
    static var link: UIColor { UIColor(TermColors.link) }
    /// The tap target the 重试 link carries, so the delegate can tell it apart.
    static let retryURL = URL(string: "ra-retry://retry")!

    private static func color(_ kind: PBCoreTerminalSgrColorKind, value: UInt32, dim: Bool) -> UIColor? {
        let rgba: RGBA
        switch kind {
        case .palette:
            rgba = palette[min(max(Int(value), 0), palette.count - 1)]
        case .rgb:
            rgba = RGBA(value & 0xffffff)
        case .default, .UNRECOGNIZED:
            return nil
        }
        let factor = dim ? 0.5 : 1
        return UIColor(red: rgba.r * factor, green: rgba.g * factor, blue: rgba.b * factor, alpha: 1)
    }

    /// The monospaced system font the live terminal uses, with a run's weight and slant.
    static func font(points: CGFloat, bold: Bool, italic: Bool) -> UIFont {
        let base = UIFont.monospacedSystemFont(ofSize: points, weight: bold ? .bold : .regular)
        guard italic, let descriptor = base.fontDescriptor.withSymbolicTraits([base.fontDescriptor.symbolicTraits, .traitItalic])
        else { return base }
        return UIFont(descriptor: descriptor, size: points)
    }

    /// The foreground and background of a run, the defaults filled in and inverse swapped.
    private static func colors(_ run: PBCoreTerminalHistoryRun) -> (fg: UIColor, bg: UIColor?) {
        var fg = color(run.fgKind, value: run.fgValue, dim: run.dim) ?? foreground
        var bg = color(run.bgKind, value: run.bgValue, dim: false)
        if run.inverse {
            let swapped = (fg: bg ?? background, bg: fg)
            fg = swapped.fg
            bg = swapped.bg
        }
        return (fg, bg)
    }

    /// The lines of a Core-parsed page, one paragraph each, at the terminal's line height.
    static func page(_ page: PBCoreTerminalHistoryParsedPage, points: CGFloat, cell: CGSize) -> NSAttributedString {
        let out = NSMutableAttributedString()
        for (i, line) in page.lines.enumerated() {
            if i > 0 { out.append(NSAttributedString(string: "\n", attributes: plain(points: points, cell: cell))) }
            out.append(self.line(line, points: points, cell: cell))
        }
        return out
    }

    /// One Core-parsed history line as attributed text.
    static func line(_ line: PBCoreTerminalHistoryLine, points: CGFloat, cell: CGSize) -> NSAttributedString {
        let out = NSMutableAttributedString()
        for run in line.runs {
            let font = font(points: points, bold: run.bold, italic: run.italic)
            let (fg, bg) = colors(run)
            var attributes = plain(points: points, cell: cell, font: font)
            attributes[.foregroundColor] = fg
            if let bg { attributes[.backgroundColor] = bg }
            if run.underline { attributes[.underlineStyle] = NSUnderlineStyle.single.rawValue }
            append(run.text, width: run.width, attributes: attributes, font: font, cellWidth: cell.width, to: out)
        }
        return out
    }

    /// Reusable immutable paragraph style for the reader's one status line.
    private static let statusParagraphStyle: NSParagraphStyle = {
        let paragraph = NSMutableParagraphStyle()
        paragraph.minimumLineHeight = 18
        paragraph.maximumLineHeight = 18
        paragraph.paragraphSpacing = 6
        return paragraph.copy() as! NSParagraphStyle
    }()

    /// Cached immutable paragraph styles keyed by terminal line height so per-run
    /// rendering does not allocate a fresh `NSMutableParagraphStyle` on every run.
    private static var lineParagraphStyles: [CGFloat: NSParagraphStyle] = [:]

    private static func lineParagraphStyle(height: CGFloat) -> NSParagraphStyle {
        if let existing = lineParagraphStyles[height] { return existing }
        if lineParagraphStyles.count >= 32 { lineParagraphStyles.removeAll(keepingCapacity: true) }
        let paragraph = NSMutableParagraphStyle()
        paragraph.minimumLineHeight = height
        paragraph.maximumLineHeight = height
        paragraph.lineBreakMode = .byClipping
        let immutable = paragraph.copy() as! NSParagraphStyle
        lineParagraphStyles[height] = immutable
        return immutable
    }

    /// The reader's one status line: the mockup's own small grey line, first in
    /// the flow, with 重试 beside it after a failure.
    static func statusLine(text: PBCoreText?, canRetry: Bool, online: Bool) -> NSAttributedString {
        let attributes: [NSAttributedString.Key: Any] = [
            .font: UIFont.systemFont(ofSize: 12), .foregroundColor: self.status, .paragraphStyle: statusParagraphStyle,
        ]
        let out = NSMutableAttributedString(string: renderCoreText(text), attributes: attributes)
        guard canRetry else { return out }
        out.append(NSAttributedString(string: " ", attributes: attributes))
        var linkAttributes = attributes
        linkAttributes[.foregroundColor] = online ? link : self.status
        if online {
            linkAttributes[.link] = retryURL
        }
        out.append(NSAttributedString(string: L10n.commonRetry(), attributes: linkAttributes))
        return out
    }

    /// A single newline carrying the terminal's line height and font attributes.
    static func newline(points: CGFloat, cell: CGSize) -> NSAttributedString {
        NSAttributedString(string: "\n", attributes: plain(points: points, cell: cell))
    }

    /// Measures the maximum unwrapped line width of an attributed chunk (single page or status line).
    static func measureWidth(_ text: NSAttributedString) -> CGFloat {
        guard text.length > 0 else { return 0 }
        return text.boundingRect(
            with: CGSize(width: 1_000_000, height: CGFloat.greatestFiniteMagnitude),
            options: [.usesLineFragmentOrigin, .usesFontLeading],
            context: nil
        ).width
    }

    /// The whole reader: the status line, then the pages from oldest to newest.
    static func document(
        pages: [PBCoreTerminalHistoryParsedPage],
        statusText: PBCoreText?,
        canRetry: Bool,
        online: Bool,
        points: CGFloat,
        cell: CGSize
    ) -> NSAttributedString {
        let out = NSMutableAttributedString()
        out.append(statusLine(text: statusText, canRetry: canRetry, online: online))
        let nl = newline(points: points, cell: cell)
        for page in pages {
            out.append(nl)
            out.append(self.page(page, points: points, cell: cell))
        }
        return out
    }

    /// The attributes everything shares: the font, the colour, the one line height.
    private static func plain(points: CGFloat, cell: CGSize, font: UIFont? = nil) -> [NSAttributedString.Key: Any] {
        [
            .font: font ?? self.font(points: points, bold: false, italic: false),
            .foregroundColor: foreground,
            .paragraphStyle: lineParagraphStyle(height: cell.height),
        ]
    }

    /// Appends a run using clientcore's unified cell widths so wide CJK/emoji
    /// and multi-codepoint clusters align to the live terminal's columns without
    /// duplicating a width table or guessing cell counts from font advance.
    private static func append(
        _ text: String, width: PBCoreTerminalRunWidth, attributes: [NSAttributedString.Key: Any], font: UIFont, cellWidth: CGFloat, to out: NSMutableAttributedString
    ) {
        guard cellWidth > 0 else {
            out.append(NSAttributedString(string: text, attributes: attributes))
            return
        }
        func appendCluster(_ piece: String, cells: Int) {
            let start = out.length
            out.append(NSAttributedString(string: piece, attributes: attributes))
            let advance = measure(piece, font: font)
            let kern = CGFloat(cells) * cellWidth - advance
            if abs(kern) > 0.05 { out.addAttribute(.kern, value: kern, range: NSRange(location: start, length: out.length - start)) }
        }
        switch width {
        case .wide:
            for scalar in text.unicodeScalars {
                appendCluster(String(scalar), cells: 2)
            }
        case .clusterNarrow:
            appendCluster(text, cells: 1)
        case .clusterWide:
            appendCluster(text, cells: 2)
        case .zero:
            appendCluster(text, cells: 0)
        case .narrow, .UNRECOGNIZED:
            guard text.unicodeScalars.contains(where: { $0.value > 0x7F }) else {
                out.append(NSAttributedString(string: text, attributes: attributes))
                return
            }
            for scalar in text.unicodeScalars {
                appendCluster(String(scalar), cells: 1)
            }
        }
    }

    /// How wide the monospaced font draws a cluster. Measured once each, bounded to cap memory.
    private static let maxCachedWidths = 4_096
    private static var widths: [String: CGFloat] = [:]

    #if DEBUG
    static var widthCacheCountForTesting: Int { widths.count }
    #endif

    private static func measure(_ cluster: String, font: UIFont) -> CGFloat {
        let key = "\(font.pointSize)/\(font.fontDescriptor.symbolicTraits.rawValue)/\(cluster)"
        if let w = widths[key] { return w }
        if widths.count >= maxCachedWidths {
            widths.removeAll(keepingCapacity: true)
        }
        let w = (cluster as NSString).size(withAttributes: [.font: font]).width
        widths[key] = w
        return w
    }
}
