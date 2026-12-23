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

/// A code block in a reply: `DS.code` ground, radius 14, no border, `DS.ink` text
/// (`greenInk`/`red` for diff added/removed lines).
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
        var plain = AttributedString(lines.joined(separator: "\n"))
        plain.swiftUI.foregroundColor = theme.text
        return Text(plain)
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
            .codeCopyCornerMask()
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

public extension View {
    /// Fades out code text in the top-right `44 × 40` copy-icon zone without stacking a second
    /// translucent tint layer over `DS.code`.
    func codeCopyCornerMask() -> some View {
        mask {
            ZStack(alignment: .topTrailing) {
                Color.black
                LinearGradient(
                    stops: [
                        .init(color: .clear, location: 0),
                        .init(color: .black, location: 0.45),
                    ],
                    startPoint: .leading,
                    endPoint: .trailing
                )
                .mask {
                    LinearGradient(
                        stops: [
                            .init(color: .black, location: 0),
                            .init(color: .black, location: 0.8),
                            .init(color: .clear, location: 1),
                        ],
                        startPoint: .top,
                        endPoint: .bottom
                    )
                }
                .frame(width: 44, height: 40)
                .blendMode(.destinationOut)
            }
            .compositingGroup()
        }
    }
}
