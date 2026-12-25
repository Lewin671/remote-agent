// A block's pre-parsed inline Markdown spans/lines rendered as one styled Text.
import RAMarkdown
import RAProto
import SwiftUI

struct TextSpec: Equatable {
    var size: CGFloat
    var weight: Font.Weight = .regular
    var lineHeight: CGFloat
    var color: Color
    var codeSize: CGFloat
    var alignment: TextAlignment = .leading
    var tabular = false
}

struct CodeChip: TextAttribute {
    /// How far the ground reaches past the letters.
    static let pad: CGFloat = 5
    let id: Int
    /// On the last letter, which is wider by `pad` already.
    var ends = false
}

/// The round ground of inline code, taken from where its text was set. Not drawn by a `TextRenderer`: one that asks for
/// room around the text (`displayPadding`) also gets it wrapped that much later than it was measured, and the paragraph
/// ends in an empty line.
@available(iOS 18.0, macOS 15.0, *)
private func chipPath(_ layout: Text.Layout, at origin: CGPoint, half: CGFloat) -> Path {
    var path = Path()
    for line in layout {
        var open: (id: Int, rect: CGRect, ends: Bool)?
        func close() {
            guard let (_, r, ends) = open else { return }
            let chip = CGRect(x: origin.x + r.minX - CodeChip.pad, y: origin.y + r.midY - half, width: r.width + CodeChip.pad * (ends ? 1 : 2), height: half * 2)
            path.addRoundedRect(in: chip, cornerSize: CGSize(width: 6, height: 6), style: .continuous)
            open = nil
        }
        for run in line {
            guard let chip = run[CodeChip.self] else {
                close()
                continue
            }
            let rect = run.typographicBounds.rect
            if let o = open, o.id == chip.id {
                open = (chip.id, o.rect.union(rect), chip.ends)
            } else {
                close()
                open = (chip.id, rect, chip.ends)
            }
        }
        close()
    }
    return path
}

struct RichBuilder {
    enum Piece {
        case plain(AttributedString)
        case code(AttributedString)
    }

    struct Style {
        var weight: Font.Weight
        var italic = false
        var struck = false
        var color: Color
    }

    let spec: TextSpec
    let theme: MarkdownTheme
    let scale: CGFloat
    let chips: Bool
    var pieces: [Piece] = []

    private func font(_ size: CGFloat, _ style: Style, mono: Bool = false) -> Font {
        let f = Font.system(size: size * scale, weight: style.weight, design: mono ? .monospaced : .default)
        return style.italic ? f.italic() : f
    }

    private func run(_ text: String, _ font: Font, _ style: Style, color: Color? = nil) -> AttributedString {
        var a = AttributedString(text)
        a.swiftUI.font = font
        a.swiftUI.foregroundColor = color ?? style.color
        if style.struck { a.swiftUI.strikethroughStyle = .single }
        return a
    }

    mutating func appendPlainText(_ text: String, _ style: Style) {
        plain(run(text, font(spec.size, style), style))
    }

    private mutating func plain(_ a: AttributedString) {
        if case .plain(let last) = pieces.last {
            pieces[pieces.count - 1] = .plain(last + a)
        } else {
            pieces.append(.plain(a))
        }
    }

    mutating func append(_ spans: [PBMarkdownSpan], _ style: Style) {
        for s in spans {
            switch s.kind {
            case .text(let v)?:
                plain(run(v, font(spec.size, style), style))
            case .math(let m)?:
                var a = run(m.displayText, font(spec.size, style), style)
                a.swiftUI.backgroundColor = theme.chip
                plain(a)
            case .code(let v)?:
                var a = run(v, font(spec.codeSize, style, mono: true), style)
                if chips {
                    pieces.append(.code(a))
                } else {
                    a.swiftUI.backgroundColor = theme.chip
                    plain(a)
                }
            case .bold(let c)?:
                var inner = style
                inner.weight = .semibold
                append(c.spans, inner)
            case .italic(let c)?:
                var inner = style
                inner.italic = true
                append(c.spans, inner)
            case .strike(let c)?:
                var inner = style
                inner.struck = true
                inner.color = theme.muted
                append(c.spans, inner)
            case .link(let l)?:
                var a = run(l.text, font(spec.size, style), style, color: theme.link)
                a.swiftUI.underlineStyle = Text.LineStyle(pattern: .solid, color: theme.link.opacity(0.45))
                if let url = URL(string: l.href), isWebLink(url) { a.link = url }
                plain(a)
            case .ref(let r)?:
                plain(run(r.text, font(theme.inlineCodeSize, style, mono: true), style, color: theme.secondary))
            case nil:
                break
            }
        }
    }

    var hasChips: Bool {
        pieces.contains { if case .code = $0 { true } else { false } }
    }

    @available(iOS 18.0, macOS 15.0, *)
    var chipped: Text {
        var out = Text(verbatim: "")
        for (i, p) in pieces.enumerated() {
            switch p {
            // What stands before the ground of inline code and what it ends with are set wider, so that it lies on no other letter.
            case .plain(var a):
                if i + 1 < pieces.count, let last = a.characters.indices.last { a[last..<a.endIndex].swiftUI.kern = CodeChip.pad }
                out = out + Text(a)
            case .code(var a):
                guard let last = a.characters.indices.last else { continue }
                a[last..<a.endIndex].swiftUI.kern = CodeChip.pad
                out = out + Text(AttributedString(a[..<last])).customAttribute(CodeChip(id: i))
                    + Text(AttributedString(a[last...])).customAttribute(CodeChip(id: i, ends: true))
            }
        }
        return out
    }

    var joined: Text {
        var all = AttributedString()
        for p in pieces {
            switch p {
            case .plain(let a), .code(let a): all += a
            }
        }
        return Text(all)
    }
}

/// Secondary URL gate when opening links: only http(s) addresses leave the app.
func isWebLink(_ url: URL) -> Bool {
    guard let scheme = url.scheme?.lowercased(), (scheme == "https" || scheme == "http"),
          let host = url.host, !host.isEmpty else { return false }
    return true
}

extension View {
    @ViewBuilder func lineBox(height: CGFloat, fontSize: CGFloat) -> some View {
        if #available(iOS 26.0, macOS 26.0, *) {
            lineHeight(.exact(points: height))
        } else {
            let extra = max(0, height - fontSize * 1.2)
            lineSpacing(extra).padding(.vertical, extra / 2)
        }
    }
}

struct InlineText: View, Equatable {
    enum Source: Equatable {
        case lines([PBMarkdownLine])
        case spans([PBMarkdownSpan])
    }

    let source: Source
    let spec: TextSpec
    let look: Look

    init(lines: [PBMarkdownLine], spec: TextSpec, look: Look) {
        self.source = .lines(lines)
        self.spec = spec
        self.look = look
    }

    init(spans: [PBMarkdownSpan], spec: TextSpec, look: Look) {
        self.source = .spans(spans)
        self.spec = spec
        self.look = look
    }

    private var theme: MarkdownTheme { look.theme }
    private var scale: CGFloat { look.scale }

    func build(chips: Bool) -> RichBuilder {
        var b = RichBuilder(spec: spec, theme: theme, scale: scale, chips: chips)
        let style = RichBuilder.Style(weight: spec.weight, color: spec.color)
        switch source {
        case .lines(let lines):
            for (i, line) in lines.enumerated() {
                if i > 0 { b.appendPlainText("\n", style) }
                b.append(line.spans, style)
            }
        case .spans(let spans):
            b.append(spans, style)
        }
        return b
    }

    private func set(_ text: Text) -> some View {
        text
            .multilineTextAlignment(spec.alignment)
            .monospacedDigit(spec.tabular)
            .lineBox(height: spec.size * spec.lineHeight * scale, fontSize: spec.size * scale)
            .tint(theme.link)
            .fixedSize(horizontal: false, vertical: true)
    }

    var body: some View {
        if #available(iOS 18.0, macOS 15.0, *) {
            let b = build(chips: true)
            if b.hasChips {
                set(b.chipped).backgroundPreferenceValue(Text.LayoutKey.self) { laid in
                    GeometryReader { box in
                        ForEach(Array(laid.enumerated()), id: \.offset) { _, text in
                            chipPath(text.layout, at: box[text.origin], half: spec.codeSize * scale * 0.72).fill(theme.chip)
                        }
                    }
                }
            } else {
                set(b.joined)
            }
        } else {
            set(build(chips: false).joined)
        }
    }
}

extension View {
    @ViewBuilder fileprivate func monospacedDigit(_ on: Bool) -> some View {
        if on { monospacedDigit() } else { self }
    }
}
