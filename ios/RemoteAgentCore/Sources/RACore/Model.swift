// Remaining shell helpers: wall-clock timestamp, running timer, and schedule title clamping.
import Foundation

/// The wall clock in milliseconds since the epoch.
public func nowMs() -> Int64 { Int64((Date().timeIntervalSince1970 * 1000).rounded(.down)) }

// --- sessions ---

/// The most a session's title holds, counted in code points as the daemon counts them.
public let titleMax = 60

/// What the rename field takes of `text`: one line, and nothing past `limit` code points.
public func titleInput(_ text: String, limit: Int = titleMax) -> String {
    // By code point: Swift's Character would take \r\n for one, and an emoji sequence for one.
    var line = String.UnicodeScalarView()
    var inBreak = false
    for u in text.unicodeScalars {
        if u == "\r" || u == "\n" {
            if !inBreak { line.append(" ") }
            inBreak = true
        } else {
            line.append(u)
            inBreak = false
        }
    }
    guard limit > 0 else { return String(line) }
    return line.count <= limit ? String(line) : String(String.UnicodeScalarView(line.prefix(limit)))
}
