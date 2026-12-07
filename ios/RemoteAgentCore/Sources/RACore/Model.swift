// Remaining shell helpers: wall-clock timestamp, running timer, schedule title
// clamping, and relative disconnect time.
import Foundation

/// The wall clock in milliseconds since the epoch.
public func nowMs() -> Int64 { Int64((Date().timeIntervalSince1970 * 1000).rounded(.down)) }

private func pad2(_ n: Int) -> String { n < 10 && n >= 0 ? "0\(n)" : "\(n)" }

// --- sessions ---

/// 2:12, 1:02:03: a running timer.
public func clock(_ ms: Int64) -> String {
    let s = ms / 1000
    return s >= 3600 ? "\(s / 3600):\(pad2(Int(s % 3600 / 60))):\(pad2(Int(s % 60)))" : "\(s / 60):\(pad2(Int(s % 60)))"
}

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

/// Short relative time, like the mockup: 刚刚, 3 分钟前, 9:12, 昨天, 9月27日.
public func whenText(_ ms: Int64, now: Int64 = nowMs(), zone: TimeZone = .current) -> String {
    if ms <= 0 { return "" }
    let d = now - ms
    if d < 60_000 { return L10n.timeJustNow() }
    if d < 3_600_000 { return L10n.timeMinutesAgo(count: Int(d / 60_000)) }
    var cal = Calendar(identifier: .gregorian)
    cal.timeZone = zone
    let thenDate = Date(timeIntervalSince1970: Double(ms) / 1000)
    let nowDate = Date(timeIntervalSince1970: Double(now) / 1000)
    let then = cal.dateComponents([.year, .month, .day, .hour, .minute], from: thenDate)
    if cal.isDate(thenDate, inSameDayAs: nowDate) {
        return "\(then.hour ?? 0):\(pad2(then.minute ?? 0))"
    }
    if let yesterday = cal.date(byAdding: .day, value: -1, to: nowDate),
       cal.isDate(thenDate, inSameDayAs: yesterday) {
        return L10n.timeYesterday()
    }
    return L10n.timeMonthDay(day: then.day ?? 1, month: then.month ?? 1)
}
