import Foundation
import RACore
import RAProto

/// Local-only connection quality JSON file in `Library/Application Support/Diagnostics/connection-quality.json`,
/// sharing the diagnostics directory and privacy/backup attributes with `ChatStallFiles`.
struct ConnectionQualityFiles: Sendable {
    static let fileName = "connection-quality.json"
    let directory: URL
    var fileURL: URL { directory.appendingPathComponent(Self.fileName, isDirectory: false) }

    init(directory: URL = ChatStallFiles().directory) {
        self.directory = directory
    }

    func load() -> Data {
        (try? Data(contentsOf: fileURL)) ?? Data()
    }

    func save(_ payload: Data) throws {
        let manager = FileManager.default
        try manager.createDirectory(at: directory, withIntermediateDirectories: true)
        var excludedDir = directory
        var resources = URLResourceValues()
        resources.isExcludedFromBackup = true
        try excludedDir.setResourceValues(resources)
        #if os(iOS)
        try manager.setAttributes([.protectionKey: FileProtectionType.completeUntilFirstUserAuthentication], ofItemAtPath: directory.path)
        try payload.write(to: fileURL, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
        #else
        try payload.write(to: fileURL, options: .atomic)
        #endif
        var excludedFile = fileURL
        try excludedFile.setResourceValues(resources)
    }

    func delete() throws {
        try removeItemIfPresent(at: fileURL)
    }
}

struct ScopeDefaults: @unchecked Sendable {
    let raw: UserDefaults
    let scope: [String]
    init(_ raw: UserDefaults = .standard, scope: [String] = []) {
        self.raw = raw
        self.scope = scope
    }

    func homeScopeToken() -> String { raw.string(forKey: AccountDefaults.key("homeScopeToken")) ?? "" }
    func setHomeScopeToken(_ token: String) { raw.set(token, forKey: AccountDefaults.key("homeScopeToken")) }

    private func scheduleSeenKey(_ machineID: String) -> String {
        let arr = scope + [machineID]
        let encoded = (try? JSONEncoder().encode(arr)).flatMap { String(data: $0, encoding: .utf8) } ?? "[]"
        return AccountDefaults.key("scheduleSeen:" + encoded)
    }

    func loadScheduleSeen(machineID: String) -> [PBScheduleSeenToken]? {
        guard let list = raw.stringArray(forKey: scheduleSeenKey(machineID)) else { return nil }
        return list.compactMap { entry in
            guard let data = entry.data(using: .utf8),
                  let pair = try? JSONDecoder().decode([String].self, from: data),
                  pair.count >= 2
            else { return nil }
            return PBScheduleSeenToken.with {
                $0.taskID = pair[0]
                $0.runID = pair[1]
            }
        }
    }

    func saveScheduleSeen(machineID: String, tokens: [PBScheduleSeenToken]) {
        let encoded = tokens.compactMap { tok -> String? in
            guard let data = try? JSONEncoder().encode([tok.taskID, tok.runID]) else { return nil }
            return String(data: data, encoding: .utf8)
        }
        raw.set(encoded, forKey: scheduleSeenKey(machineID))
    }

    func deleteScheduleSeen(machineID: String) {
        raw.removeObject(forKey: scheduleSeenKey(machineID))
    }

    private func usageCacheKey(machineID: String, preset: PBUsageRangePreset) -> String {
        let arr = scope + [machineID, String(preset.rawValue)]
        let encoded = (try? JSONEncoder().encode(arr)).flatMap { String(data: $0, encoding: .utf8) } ?? "[]"
        return AccountDefaults.key("usageCache:" + encoded)
    }

    func loadUsageCache(machineID: String) -> [(preset: PBUsageRangePreset, raw: Data)] {
        let presets: [PBUsageRangePreset] = [.today, .sevenDays, .thirtyDays]
        return presets.compactMap { preset in
            guard let data = raw.data(forKey: usageCacheKey(machineID: machineID, preset: preset)), !data.isEmpty else { return nil }
            return (preset, data)
        }
    }

    func saveUsageCache(machineID: String, preset: PBUsageRangePreset, raw data: Data) {
        guard preset == .today || preset == .sevenDays || preset == .thirtyDays, !data.isEmpty else { return }
        raw.set(data, forKey: usageCacheKey(machineID: machineID, preset: preset))
    }

    func deleteUsageCache(machineID: String) {
        let presets: [PBUsageRangePreset] = [.today, .sevenDays, .thirtyDays]
        for preset in presets {
            raw.removeObject(forKey: usageCacheKey(machineID: machineID, preset: preset))
        }
    }

    /// Reads any legacy usage cache entries stored in `UserDefaults` and deletes them immediately
    /// so subsequent sessions read exclusively from `CipherStore`.
    func consumeLegacyUsageCache(machineID: String) -> [(preset: PBUsageRangePreset, raw: Data)] {
        let entries = loadUsageCache(machineID: machineID)
        if !entries.isEmpty {
            deleteUsageCache(machineID: machineID)
        }
        return entries
    }
}

/// Coordinates off-actor cache persistence (`cacheChain`), off-actor connection-quality
/// file I/O (`connQualityChain`), and usage cache hydration state for `CoreHost`.
final class CoreHostCacheBridge: @unchecked Sendable {
    let cacheChain = SerialChain()
    let connQualityChain = SerialChain()
    let connQualityFiles: ConnectionQualityFiles

    init(connQualityFiles: ConnectionQualityFiles) {
        self.connQualityFiles = connQualityFiles
    }

    func loadConnectionQualityOffActor(
        onLoaded: @escaping @Sendable (Data) async -> Void
    ) {
        let files = connQualityFiles
        connQualityChain.run {
            let payload = await Task.detached(priority: .utility) {
                files.load()
            }.value
            await onLoaded(payload)
        }
    }

    func saveConnectionQualityOffActor(_ payload: Data) {
        let files = connQualityFiles
        connQualityChain.run {
            await Task.detached(priority: .utility) {
                try? files.save(payload)
            }.value
        }
    }

    func deleteConnectionQualityOffActor() {
        let files = connQualityFiles
        connQualityChain.run {
            await Task.detached(priority: .utility) {
                try? files.delete()
            }.value
        }
    }
}
