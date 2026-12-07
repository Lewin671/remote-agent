// The terminal's key bar and whether its window is fitted to this screen
// (architecture §11 「尺寸」; Android's term/TerminalPane.kt and
// term/RemoteTerminal.kt).
import Foundation

/// A key of the key bar (client-v2): the arrows and Enter on the first row
/// with Esc, Tab and Ctrl+C next to the keyboard toggle on the second; none
/// hidden in a scrolling row. An arrow is a letter sent as ESC [ x, or
/// ESC O x when the program asked for application cursor keys, as a
/// keyboard would.
public struct TerminalKey: Sendable, Equatable {
    public enum Kind: Sendable, Equatable {
        case text(String)
        case arrow(Character)
    }

    public let label: String
    public let kind: Kind
    /// The SF Symbol drawn in place of `label`, which then only names the key to a screen reader.
    public let icon: String?

    public static func text(_ label: String, _ seq: String, icon: String? = nil) -> TerminalKey {
        TerminalKey(label: label, kind: .text(seq), icon: icon)
    }

    public static func arrow(_ label: String, _ letter: Character, icon: String) -> TerminalKey {
        TerminalKey(label: label, kind: .arrow(letter), icon: icon)
    }
}

public var terminalKeyRows: [[TerminalKey]] { [
    [
        .text("Esc", "\u{1b}"), .arrow(L10n.terminalLeft(), "D", icon: "arrow.left"), .arrow(L10n.terminalUp(), "A", icon: "arrow.up"),
        .arrow(L10n.terminalDown(), "B", icon: "arrow.down"), .arrow(L10n.terminalRight(), "C", icon: "arrow.right"),
        .text(L10n.terminalEnter(), "\r", icon: "return"),
    ],
    [.text("Tab", "\t"), .text("Ctrl+C", "\u{03}")],
] }

/// What a key sends; `appCursor` is the terminal's application cursor keys mode.
public func terminalKeySequence(_ key: TerminalKey, appCursor: Bool) -> String {
    switch key.kind {
    case .text(let seq): seq
    case .arrow(let letter): (appCursor ? "\u{1b}O" : "\u{1b}[") + String(letter)
    }
}

/// Columns and rows.
public struct TerminalSize: Sendable, Equatable {
    public var cols: Int
    public var rows: Int

    public init(_ cols: Int, _ rows: Int) {
        self.cols = cols
        self.rows = rows
    }
}
