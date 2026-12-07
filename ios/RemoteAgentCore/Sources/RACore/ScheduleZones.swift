import Foundation
import RAProto

public struct ZonedWallResolution: Equatable, Sendable {
    public let valid: Bool
    public let ms: Int64?
    public let gap: Bool

    public init(valid: Bool, ms: Int64? = nil, gap: Bool = false) {
        self.valid = valid
        self.ms = ms
        self.gap = gap
    }
}

/// Platform IANA timezone & DST resolver for schedule timing drafts.
/// Reuses the Web Intl delegation contract so clientcore omits embedded time/tzdata.
public enum ScheduleZones: Sendable {
    private static let knownZoneIDs: Set<String> = Set(TimeZone.knownTimeZoneIdentifiers)

    public static func resolveTimeZone(_ zone: String) -> TimeZone? {
        let trimmed = zone.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, trimmed != "Local" else { return nil }
        if trimmed == "UTC" || trimmed == "GMT" || trimmed == "Etc/UTC" || trimmed == "Etc/GMT" {
            return TimeZone(secondsFromGMT: 0)
        }
        if knownZoneIDs.contains(trimmed) {
            return TimeZone(identifier: trimmed)
        }
        // Accept legacy Area/Location IANA links (e.g. US/Eastern, Etc/GMT+8) while rejecting
        // Foundation's synthesized fixed offsets ("GMT+8", "GMT+08:00") and abbreviations ("PST").
        guard trimmed.contains("/"), let tz = TimeZone(identifier: trimmed) else {
            return nil
        }
        return tz
    }

    public static func isValidZone(_ zone: String) -> Bool {
        resolveTimeZone(zone) != nil
    }

    public static func formatDate(ms: Int64, zone: String) -> String? {
        guard ms > 0, let tz = resolveTimeZone(zone) else { return nil }
        var cal = Calendar(identifier: .gregorian)
        cal.timeZone = tz
        let c = cal.dateComponents([.year, .month, .day], from: Date(timeIntervalSince1970: Double(ms) / 1000))
        guard let y = c.year, let m = c.month, let d = c.day else { return nil }
        return String(format: "%04d-%02d-%02d", y, m, d)
    }

    public static func formatDateTime(ms: Int64, zone: String) -> (date: String, time: String)? {
        guard ms > 0, let tz = resolveTimeZone(zone) else { return nil }
        var cal = Calendar(identifier: .gregorian)
        cal.timeZone = tz
        let c = cal.dateComponents([.year, .month, .day, .hour, .minute], from: Date(timeIntervalSince1970: Double(ms) / 1000))
        guard let y = c.year, let m = c.month, let d = c.day, let hr = c.hour, let mn = c.minute else { return nil }
        return (String(format: "%04d-%02d-%02d", y, m, d), String(format: "%02d:%02d", hr, mn))
    }

    /// Resolves a civil wall date+time in an IANA zone to Unix ms.
    /// - Spring-forward DST gaps report `valid: true, ms: nil, gap: true`.
    /// - Fall-back DST folds select the earlier occurrence (matching daemon CalendarOn & Web Intl).
    public static func resolveWall(date: String, time: String, second: Int = 0, zone: String) -> ZonedWallResolution {
        guard let tz = resolveTimeZone(zone), (0...59).contains(second) else {
            return ZonedWallResolution(valid: false)
        }
        guard let (y, mo, d) = parseStrictYmd(date), let (hr, mn) = parseStrictHm(time) else {
            return ZonedWallResolution(valid: false)
        }
        var cal = Calendar(identifier: .gregorian)
        cal.timeZone = tz
        let comps = DateComponents(timeZone: tz, year: y, month: mo, day: d, hour: hr, minute: mn, second: second)
        guard let cand = cal.date(from: comps) else {
            return ZonedWallResolution(valid: true, ms: nil, gap: true)
        }
        func matchesWall(_ instant: Date) -> Bool {
            let c = cal.dateComponents([.year, .month, .day, .hour, .minute, .second], from: instant)
            return c.year == y && c.month == mo && c.day == d && c.hour == hr && c.minute == mn && c.second == second
        }
        guard matchesWall(cand) else {
            return ZonedWallResolution(valid: true, ms: nil, gap: true)
        }
        var best = cand
        var shifts: [TimeInterval] = [3600, 1800]
        if let tr = tz.nextDaylightSavingTimeTransition(after: cand.addingTimeInterval(-86400)), tr <= cand {
            let delta = TimeInterval(tz.secondsFromGMT(for: tr.addingTimeInterval(-1)) - tz.secondsFromGMT(for: tr))
            if delta > 0 { shifts.append(delta) }
        }
        for shift in shifts {
            let earlier = cand.addingTimeInterval(-shift)
            if matchesWall(earlier) && earlier < best {
                best = earlier
            }
        }
        return ZonedWallResolution(valid: true, ms: Int64((best.timeIntervalSince1970 * 1000).rounded()), gap: false)
    }

    public static func displayedOnceDateTime(draft: PBScheduleTimingDraftView, atDirty: Bool) -> (date: String, time: String) {
        if !atDirty, draft.atMs > 0, let formatted = formatDateTime(ms: draft.atMs, zone: draft.zone) {
            return formatted
        }
        return (draft.date, draft.time)
    }

    public static func displayedUntilDate(draft: PBScheduleTimingDraftView, untilDirty: Bool) -> String {
        if !untilDirty, draft.untilMs > 0, let formatted = formatDate(ms: draft.untilMs, zone: draft.zone) {
            return formatted
        }
        return draft.untilDate
    }

    /// Populates zone-change fields (preserving any cutoff instant across zones).
    /// Returns true if a converted until date was written and callers should clear `untilDirty`.
    @discardableResult
    public static func fillZoneChange(
        draft: PBScheduleTimingDraftView,
        nextZone: String,
        action: inout PBScheduleFormUpdateTimingAction
    ) -> Bool {
        action.zone = nextZone
        guard draft.end == .date else { return false }
        let anchorMs: Int64? = draft.untilMs > 0
            ? draft.untilMs
            : resolveWall(
                date: draft.untilDate,
                time: draft.untilDefaultTime,
                second: Int(draft.untilDefaultSecond),
                zone: draft.zone
            ).ms
        if let anchorMs {
            action.untilMs = anchorMs
            if let converted = formatDate(ms: anchorMs, zone: nextZone) {
                action.untilDate = converted
                return true
            }
        }
        return false
    }

    /// Populates timezone validation, DST gap flags, expected revision, and resolved timestamps on apply.
    public static func fillApply(
        draft: PBScheduleTimingDraftView,
        atDirty: Bool = false,
        displayedOnceDate: String? = nil,
        displayedOnceTime: String? = nil,
        untilDirty: Bool,
        displayedUntilDate: String,
        action: inout PBScheduleFormUpdateTimingAction
    ) {
        action.expectedRevision = draft.timingRevision
        let zone = draft.zone.trimmingCharacters(in: .whitespacesAndNewlines)
        let zoneValid = isValidZone(zone)
        if draft.showTimezone {
            action.zoneValid = zoneValid
        }
        if draft.kind == .once {
            if !atDirty && draft.atMs > 0 {
                action.atMs = draft.atMs
                action.atDstGap = false
            } else {
                let d = displayedOnceDate ?? draft.date
                let t = displayedOnceTime ?? draft.time
                let atRes = resolveWall(date: d, time: t, second: 0, zone: zone)
                if let ms = atRes.ms { action.atMs = ms }
                action.atDstGap = atRes.gap
            }
        } else {
            action.atDstGap = false
        }
        if draft.kind != .once && draft.end == .date {
            if untilDirty || draft.untilMs <= 0 {
                let res = resolveWall(
                    date: displayedUntilDate,
                    time: draft.untilDefaultTime,
                    second: Int(draft.untilDefaultSecond),
                    zone: zone
                )
                if let ms = res.ms { action.untilMs = ms }
                action.untilDstGap = res.gap
            } else {
                action.untilMs = draft.untilMs
                action.untilDstGap = false
            }
        } else {
            action.untilDstGap = false
        }
    }

    private static func parseStrictYmd(_ raw: String) -> (Int, Int, Int)? {
        let s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        let parts = s.split(separator: "-")
        guard parts.count == 3, parts[0].count == 4, parts[1].count == 2, parts[2].count == 2,
              let y = Int(parts[0]), let m = Int(parts[1]), let d = Int(parts[2]),
              (1...12).contains(m), (1...31).contains(d) else {
            return nil
        }
        var utc = Calendar(identifier: .gregorian)
        utc.timeZone = TimeZone(secondsFromGMT: 0)!
        guard let check = utc.date(from: DateComponents(year: y, month: m, day: d, hour: 12)) else {
            return nil
        }
        let c = utc.dateComponents([.year, .month, .day], from: check)
        guard c.year == y && c.month == m && c.day == d else { return nil }
        return (y, m, d)
    }

    private static func parseStrictHm(_ raw: String) -> (Int, Int)? {
        let s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        let parts = s.split(separator: ":")
        guard parts.count == 2, parts[0].count == 2, parts[1].count == 2,
              let h = Int(parts[0]), let m = Int(parts[1]),
              (0...23).contains(h), (0...59).contains(m) else {
            return nil
        }
        return (h, m)
    }
}
