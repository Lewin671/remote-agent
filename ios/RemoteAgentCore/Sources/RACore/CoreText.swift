import Foundation
import os
import RAProto

/// Renders a core `PBCoreText` message tree into a localized display string.
public func renderCoreText(
    _ text: PBCoreText?,
    locale: String = MessageLocale.current,
    timeZone: TimeZone = .current
) -> String {
    guard let text else { return "" }
    return renderCoreText(text, locale: locale, timeZone: timeZone)
}

/// Renders a core `PBCoreText` message tree into a localized display string.
public func renderCoreText(
    _ text: PBCoreText,
    locale: String = MessageLocale.current,
    timeZone: TimeZone = .current
) -> String {
    if !text.join.isEmpty {
        let separator = text.separatorKey.isEmpty
            ? text.separatorLiteral
            : L10nText.resolve(key: text.separatorKey, locale: locale)
        return text.join
            .map { renderCoreText($0, locale: locale, timeZone: timeZone) }
            .filter { !$0.isEmpty }
            .joined(separator: separator)
    }
    if text.hasTimestamp {
        return formatCoreTimestamp(text.timestamp, locale: locale, timeZone: timeZone)
    }
    if !text.key.isEmpty {
        var resolvedArgs: [String: L10nTextValue] = [:]
        resolvedArgs.reserveCapacity(text.args.count)
        for arg in text.args {
            switch arg.value {
            case .strValue(let value):
                resolvedArgs[arg.name] = .string(value)
            case .intValue(let value):
                resolvedArgs[arg.name] = .integer(value)
            case .floatValue(let value):
                resolvedArgs[arg.name] = .number(value)
            case .textValue(let nested):
                resolvedArgs[arg.name] = .string(renderCoreText(nested, locale: locale, timeZone: timeZone))
            case .timestampValue(let ts):
                resolvedArgs[arg.name] = .string(formatCoreTimestamp(ts, locale: locale, timeZone: timeZone))
            case nil:
                break
            }
        }
        return L10nText.resolve(key: text.key, args: resolvedArgs, locale: locale)
    }
    return text.literal
}

private enum TimestampStyleKey: Hashable {
    case time
    case weekday
    case monthDay
    case monthDayTime
    case date
    case dateTime

    init(_ style: PBCoreTimestampStyle) {
        switch style {
        case .time: self = .time
        case .weekday: self = .weekday
        case .monthDay: self = .monthDay
        case .monthDayTime: self = .monthDayTime
        case .date: self = .date
        case .dateTime, .unspecified, .UNRECOGNIZED: self = .dateTime
        }
    }
}

private struct TimestampFormatterKey: Hashable {
    let localeTag: String
    let timeZoneID: String
    let fixedOffsetSeconds: Int?
    let style: TimestampStyleKey
}

private final class CoreTimestampFormatterCache: @unchecked Sendable {
    static let shared = CoreTimestampFormatterCache()
    private static let maxEntries = 32

    private struct Entry {
        let formatter: DateFormatter
        var lastUsed: UInt64
    }

    private let lock = OSAllocatedUnfairLock()
    private var entries: [TimestampFormatterKey: Entry] = [:]
    private var tick: UInt64 = 0

    func format(date: Date, localeTag: String, timeZone: TimeZone, style: TimestampStyleKey) -> String {
        let fixedOffset: Int? = timeZone.nextDaylightSavingTimeTransition == nil
            ? timeZone.secondsFromGMT()
            : nil
        let key = TimestampFormatterKey(
            localeTag: localeTag,
            timeZoneID: timeZone.identifier,
            fixedOffsetSeconds: fixedOffset,
            style: style
        )
        return lock.withLock {
            tick &+= 1
            if var existing = entries[key] {
                existing.lastUsed = tick
                entries[key] = existing
                return existing.formatter.string(from: date)
            }
            if entries.count >= Self.maxEntries,
               let victim = entries.min(by: { $0.value.lastUsed < $1.value.lastUsed })?.key {
                entries.removeValue(forKey: victim)
            }
            let formatter = DateFormatter()
            formatter.locale = Locale(identifier: localeTag)
            formatter.timeZone = timeZone
            switch style {
            case .time:
                formatter.dateStyle = .none
                formatter.timeStyle = .short
            case .weekday:
                formatter.setLocalizedDateFormatFromTemplate("EEE")
            case .monthDay:
                formatter.setLocalizedDateFormatFromTemplate("MMMd")
            case .monthDayTime:
                formatter.setLocalizedDateFormatFromTemplate("MMMdjm")
            case .date:
                formatter.dateStyle = .medium
                formatter.timeStyle = .none
            case .dateTime:
                formatter.dateStyle = .medium
                formatter.timeStyle = .short
            }
            entries[key] = Entry(formatter: formatter, lastUsed: tick)
            return formatter.string(from: date)
        }
    }

    #if DEBUG
    var cachedCountForTesting: Int {
        lock.withLock { entries.count }
    }
    #endif
}

public func formatCoreTimestamp(
    _ ts: PBCoreTimestampArg,
    locale: String = MessageLocale.current,
    timeZone: TimeZone = .current
) -> String {
    let resolvedLocale = MessageLocale.resolve(locale, system: [])
    let tag = MessageLocale.appleTags[resolvedLocale] ?? resolvedLocale
    return CoreTimestampFormatterCache.shared.format(
        date: Date(timeIntervalSince1970: Double(ts.unixMs) / 1000),
        localeTag: tag,
        timeZone: timeZone,
        style: TimestampStyleKey(ts.style)
    )
}

public extension PBCoreText {
    func rendered(locale: String = MessageLocale.current, timeZone: TimeZone = .current) -> String {
        renderCoreText(self, locale: locale, timeZone: timeZone)
    }
}
