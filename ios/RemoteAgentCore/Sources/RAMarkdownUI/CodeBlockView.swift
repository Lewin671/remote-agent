import RAMarkdown
import SwiftUI

#if canImport(UIKit)
import UIKit
#elseif canImport(AppKit)
import AppKit
#endif

/// Puts `text` on the system's clipboard; false when it was refused.
@MainActor private func copyToClipboard(_ text: String) -> Bool {
    #if canImport(UIKit)
    UIPasteboard.general.string = text
    return true
    #elseif canImport(AppKit)
    NSPasteboard.general.clearContents()
    return NSPasteboard.general.setString(text, forType: .string)
    #else
    return false
    #endif
}

private let syntaxKeywords: Set<String> = [
    "as", "async", "await", "break", "case", "catch", "class", "const", "continue",
    "def", "default", "defer", "do", "else", "enum", "export", "extension", "false",
    "final", "fn", "for", "from", "fun", "func", "go", "guard", "if", "impl", "import",
    "in", "init", "interface", "internal", "let", "match", "mut", "mutating", "new",
    "nil", "null", "object", "override", "package", "private", "protocol", "pub",
    "public", "range", "return", "select", "self", "Self", "some", "static", "struct",
    "switch", "throw", "throws", "trait", "true", "try", "type", "typealias", "use",
    "val", "var", "where", "while", "when",
]

/// A code block in a reply (`design.md` §6; `home.html` `.col pre`):
/// `DS.code` ground, radius 14, no border, same-hue syntax highlighting
/// (`ink` for code, `ink2` for comments, `link` for keywords; `greenInk`/`red` for diff lines).
struct CodeBlockView: View, Equatable {
    let lang: String
    let text: String
    let look: Look

    private var theme: MarkdownTheme { look.theme }
    private var scale: CGFloat { look.scale }
    @State private var open = false

    nonisolated static func == (a: CodeBlockView, b: CodeBlockView) -> Bool {
        a.lang == b.lang && a.text == b.text && a.look == b.look
    }

    private func code(_ lines: ArraySlice<Substring>) -> Text {
        if lang == "diff" || lang == "patch" {
            var out = AttributedString()
            for (i, l) in lines.enumerated() {
                var a = AttributedString((i > 0 ? "\n" : "") + l)
                switch Markdown.diffLine(String(l)) {
                case .added: a.swiftUI.foregroundColor = theme.added
                case .removed: a.swiftUI.foregroundColor = theme.removed
                case .context: a.swiftUI.foregroundColor = theme.text
                }
                out += a
            }
            return Text(out)
        }
        return Text(highlightSameHue(lines))
    }

    /// Lightweight same-hue highlighter (`theme.text`, `theme.secondary` for comments, `theme.link` for keywords).
    func highlightSameHue(_ lines: ArraySlice<Substring>) -> AttributedString {
        let lowerLang = lang.lowercased()
        let plainText = lowerLang == "text" || lowerLang == "txt" || lowerLang == "plain"
        if plainText {
            var plain = AttributedString(lines.joined(separator: "\n"))
            plain.swiftUI.foregroundColor = theme.text
            return plain
        }
        let hashComments = ["sh", "bash", "zsh", "shell", "py", "python", "rb", "ruby", "yaml", "yml", "toml", "dockerfile", "make", "makefile", ""].contains(lowerLang)
        let sqlComments = ["sql", "lua", "haskell", "hs"].contains(lowerLang)

        var out = AttributedString()
        var inBlockComment = false

        func appendSpan(_ str: String, _ color: Color) {
            guard !str.isEmpty else { return }
            var attr = AttributedString(str)
            attr.swiftUI.foregroundColor = color
            out += attr
        }

        for (lineIdx, rawSub) in lines.enumerated() {
            if lineIdx > 0 {
                appendSpan("\n", theme.text)
            }
            let chars = Array(rawSub)
            var i = 0
            var normalBuf = ""

            func flushNormal() {
                if !normalBuf.isEmpty {
                    appendSpan(normalBuf, theme.text)
                    normalBuf.removeAll(keepingCapacity: true)
                }
            }

            while i < chars.count {
                if inBlockComment {
                    let start = i
                    while i < chars.count {
                        if i + 1 < chars.count && chars[i] == "*" && chars[i + 1] == "/" {
                            i += 2
                            inBlockComment = false
                            break
                        }
                        i += 1
                    }
                    appendSpan(String(chars[start..<i]), theme.secondary)
                    continue
                }

                let c = chars[i]
                // Block comment `/* ... */`
                if i + 1 < chars.count && c == "/" && chars[i + 1] == "*" {
                    flushNormal()
                    let start = i
                    i += 2
                    inBlockComment = true
                    while i < chars.count {
                        if i + 1 < chars.count && chars[i] == "*" && chars[i + 1] == "/" {
                            i += 2
                            inBlockComment = false
                            break
                        }
                        i += 1
                    }
                    appendSpan(String(chars[start..<i]), theme.secondary)
                    continue
                }
                // Line comments `//`, `#`, `--`
                if (i + 1 < chars.count && c == "/" && chars[i + 1] == "/")
                    || (hashComments && c == "#" && (i == 0 || chars[i - 1].isWhitespace))
                    || (sqlComments && i + 1 < chars.count && c == "-" && chars[i + 1] == "-") {
                    flushNormal()
                    appendSpan(String(chars[i..<chars.count]), theme.secondary)
                    break
                }
                // String literal: keep in `theme.text` without highlighting keywords inside quotes.
                if c == "\"" || c == "'" || c == "`" {
                    let quote = c
                    normalBuf.append(c)
                    i += 1
                    while i < chars.count {
                        let qc = chars[i]
                        normalBuf.append(qc)
                        i += 1
                        if qc == "\\" && i < chars.count {
                            normalBuf.append(chars[i])
                            i += 1
                        } else if qc == quote {
                            break
                        }
                    }
                    continue
                }
                // Identifier / keyword
                if c.isLetter || c == "_" {
                    let prevIsIdent = i > 0 && (chars[i - 1].isLetter || chars[i - 1].isNumber || chars[i - 1] == "_" || chars[i - 1] == ".")
                    let start = i
                    i += 1
                    while i < chars.count && (chars[i].isLetter || chars[i].isNumber || chars[i] == "_") {
                        i += 1
                    }
                    let word = String(chars[start..<i])
                    if !prevIsIdent && syntaxKeywords.contains(word) {
                        flushNormal()
                        appendSpan(word, theme.link)
                    } else {
                        normalBuf.append(contentsOf: word)
                    }
                    continue
                }

                normalBuf.append(c)
                i += 1
            }
            flushNormal()
        }
        return out
    }

    var body: some View {
        let lines = text.split(separator: "\n", omittingEmptySubsequences: false)
        let long = lines.count > Markdown.foldOver
        let radius = theme.codeRadius
        VStack(alignment: .leading, spacing: 0) {
            ScrollView(.horizontal, showsIndicators: false) {
                code(long && !open ? lines.prefix(Markdown.foldShown) : lines[...])
                    .font(.system(size: theme.codeSize * scale, design: .monospaced))
                    .foregroundStyle(theme.text)
                    .lineBox(height: theme.codeSize * theme.codeLineHeight * scale, fontSize: theme.codeSize * scale)
                    .fixedSize()
                    .padding(EdgeInsets(top: 11, leading: 14, bottom: 11, trailing: 44))
            }
            .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
            if long { fold(lines.count) }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(theme.soft)
        .clipShape(RoundedRectangle(cornerRadius: radius, style: .continuous))
        .overlay(alignment: .topTrailing) { CodeCopyButton(text: text, theme: theme) }
    }

    private func fold(_ count: Int) -> some View {
        Button {
            open.toggle()
        } label: {
            HStack(spacing: 2) {
                Text(verbatim: open ? theme.strings.collapse : theme.strings.expand)
                    .font(.system(size: 13 * scale, weight: .semibold))
                    .foregroundStyle(theme.link)
                IconView(icon: open ? .chevronUp : .chevronDown, size: 13 * scale, color: theme.link)
                Spacer(minLength: 8)
                Text(verbatim: theme.strings.lineCount(count))
                    .font(.system(size: 12 * scale))
                    .foregroundStyle(theme.muted)
                    .lineLimit(1)
            }
            .padding(.horizontal, 14)
            .frame(maxWidth: .infinity, minHeight: 44)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }
}

/// The same copy control for reply code and expanded tool commands.
public struct CodeCopyButton: View {
    private let text: String
    private let theme: MarkdownTheme
    private enum Copied { case no, ok, failed }
    @State private var copied = Copied.no

    public init(text: String, theme: MarkdownTheme) {
        self.text = text
        self.theme = theme
    }

    public var body: some View {
        Button {
            copied = copyToClipboard(text) ? .ok : .failed
        } label: {
            IconView(icon: copied == .ok ? .check : copied == .failed ? .x : .copy, size: 16, color: theme.muted)
                .padding(EdgeInsets(top: 10, leading: 0, bottom: 0, trailing: 12))
                .frame(width: 44, height: 44, alignment: .topTrailing)
                .background(alignment: .top) {
                    LinearGradient(
                        stops: [.init(color: theme.soft.opacity(0), location: 0), .init(color: theme.soft, location: 0.4)],
                        startPoint: .leading,
                        endPoint: .trailing
                    )
                    .frame(height: 36)
                    .clipShape(UnevenRoundedRectangle(topTrailingRadius: theme.codeRadius, style: .continuous))
                }
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(copied == .ok ? theme.strings.copied : copied == .failed ? theme.strings.copyFailed : theme.strings.copy)
        .task(id: copied) {
            guard copied != .no else { return }
            try? await Task.sleep(for: .seconds(1.5))
            if !Task.isCancelled { copied = .no }
        }
    }
}
