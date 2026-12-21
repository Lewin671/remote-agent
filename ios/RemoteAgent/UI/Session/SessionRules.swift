// Shell-level session rules that stay outside Go Core: scroll-to-bottom
// tracking (`ChatScroll`), slash-command warning, and VoiceOver arrival
// announcements (`LiveAnnouncer`).
import Foundation
import RACore
import RAProto

// MARK: Following the end of the chat

struct ChatScroll: Equatable, Sendable {
    private var follow = Follow()
    private(set) var atBottom = true
    private(set) var seen = 0

    var following: Bool { follow.on }

    mutating func observe(userDragging: Bool, atBottom: Bool, rows: Int) {
        self.atBottom = atBottom
        follow.observe(userDragging: userDragging, atBottom: atBottom)
        if atBottom { seen = rows }
    }

    mutating func contentChanged(rows: Int) -> Bool {
        if follow.on { seen = rows }
        return follow.on
    }

    mutating func prepended(_ n: Int) {
        if !follow.on { seen += n }
    }

    mutating func jumpToEnd(rows: Int) {
        follow = Follow()
        seen = rows
    }

    func fresh(rows: Int) -> Int { atBottom ? 0 : max(0, rows - seen) }
}

// MARK: The message box

func slashWarning(_ text: String, allowed: [String] = []) -> Bool {
    let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
    guard trimmed.hasPrefix("/") else { return false }
    guard !allowed.isEmpty else { return true }
    let cmd: String
    let rest: String
    if let ws = trimmed.firstIndex(where: { $0 == " " || $0 == "\t" || $0 == "\n" || $0 == "\r" }) {
        cmd = String(trimmed[..<ws])
        rest = trimmed[ws...].trimmingCharacters(in: .whitespacesAndNewlines)
    } else {
        cmd = trimmed
        rest = ""
    }
    guard allowed.contains(cmd) else { return true }
    if cmd == "/plan" { return rest.isEmpty }
    if cmd == "/swarm" {
        if rest == "board" { return true }
        if rest.hasPrefix("board"), let next = rest.dropFirst("board".count).first,
           next == " " || next == "\t" || next == "\n" || next == "\r" {
            return true
        }
    }
    return false
}

// MARK: Telling VoiceOver what arrived

struct LiveAnnouncer: Equatable, Sendable {
    private var lastKey: String?
    private var lastAt: Int64 = 0
    private var lastDockKey = ""
    static let gapMs: Int64 = 4_000

    mutating func announce(last: PBSessionTimelineItem?, dock: PBSessionDockView?, agent: String, now: Int64, initial: Bool) -> String? {
        let dockKey = (dock?.hasItem_p == true) ? "\(dock!.kind.rawValue):\(dock!.itemID)" : ""
        let dockArrived = !dockKey.isEmpty && dockKey != lastDockKey
        lastDockKey = dockKey

        let key = last?.id
        let newReply = key != lastKey
        lastKey = key

        if initial { return nil }
        if dockArrived, let dock {
            lastAt = now
            return dock.title.rendered()
        }
        guard newReply, let last, case .agentMessage = last.kind, now - lastAt >= Self.gapMs else { return nil }
        lastAt = now
        return L10n.sessionIosReplyArrived(agent: agent)
    }
}
