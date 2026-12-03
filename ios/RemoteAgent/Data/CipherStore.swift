// The cache between runs, the counterpart of Android's data/CacheDb.kt and
// data/ImageFiles.kt: what the server sent, as it was sent. Routing fields
// (IDs, which machine a session is of, sequence numbers) and sealed
// envelopes; nothing decrypted is written to disk.
//
// One SQLite database per account, in a directory of its own that is left
// out of backups and protected until the first unlock after a restart (the
// write-ahead log and its index too). Not "complete" protection: the app
// may still be finishing a write when the device locks, and what is stored
// is ciphertext whose keys the Keychain holds until the device is unlocked.
//
// There is no migration (AGENTS.md 「不写兼容逻辑」): a database of another
// schema version is emptied and filled again from the server.
import Foundation
import GRDB
import os
import RACore

/// A cache directory that could not be made or opened.
struct CacheError: Error, LocalizedError, CustomStringConvertible {
    let description: String
    var errorDescription: String? { description }
}

final class CipherStore: CipherCache {
    /// Bumped when a table changes; a database of another version is emptied.
    static let schemaVersion = 2
    /// Display copies of images are evicted, least recently shown first, once
    /// they take more than this (Android's ImageDiskPolicy.DEFAULT_LIMIT).
    static let defaultImageLimit = ImageDiskPolicy.defaultLimit

    /// This account's directory: the database and the image envelopes.
    let directory: URL
    private let pool: DatabasePool
    private let images: EnvelopeFiles
    private static let log = Logger(subsystem: "io.github.lewin671.remoteagent", category: "cache")

    /// Where every account's cache is: Application Support, which the system does not purge on its own.
    static var defaultRoot: URL {
        URL.applicationSupportDirectory.appending(path: "RemoteAgent/cache", directoryHint: .isDirectory)
    }

    /// The name an account's cache is kept under: not the server's address or the device ID themselves.
    static func accountKey(server: String, deviceId: String) -> String {
        sha256(Data("\(server)\n\(deviceId)".utf8)).hex.prefix(32).description
    }

    /// Opens the cache of `account` (an `accountKey`) under `root`, making it when it is not there.
    /// It touches the disk: call it off the main actor.
    static func open(
        root: URL = CipherStore.defaultRoot, account: String, imageLimit: Int64 = CipherStore.defaultImageLimit,
        now: @escaping @Sendable () -> Date = { Date() }
    ) throws -> CipherStore {
        let dir = root.appending(path: account, directoryHint: .isDirectory)
        try protectedDirectory(root)
        try protectedDirectory(dir)
        var config = Configuration()
        config.label = "ra.cache"
        let pool = try DatabasePool(path: dir.appending(path: "cache.sqlite").path, configuration: config)
        try pool.write { db in
            if try Int.fetchOne(db, sql: "PRAGMA user_version") != schemaVersion {
                for table in ["machines", "sessions", "events", "cursors", "session_access", "blobs"] {
                    try db.execute(sql: "DROP TABLE IF EXISTS \(table)")
                }
                try db.execute(sql: """
                    CREATE TABLE machines (id TEXT PRIMARY KEY NOT NULL, data BLOB NOT NULL) WITHOUT ROWID;
                    CREATE TABLE sessions (
                        id TEXT PRIMARY KEY NOT NULL, machineId TEXT NOT NULL, data BLOB NOT NULL,
                        listed INTEGER NOT NULL DEFAULT 1) WITHOUT ROWID;
                    CREATE INDEX sessions_machine ON sessions (machineId);
                    CREATE TABLE events (
                        sessionId TEXT NOT NULL, seq INTEGER NOT NULL, data BLOB NOT NULL,
                        PRIMARY KEY (sessionId, seq)) WITHOUT ROWID;
                    CREATE TABLE blobs (name TEXT PRIMARY KEY NOT NULL, data BLOB NOT NULL) WITHOUT ROWID;
                    PRAGMA user_version = \(schemaVersion);
                    """)
            }
        }
        // SQLite makes the log and its index itself; they hold the same rows as the database.
        for suffix in ["", "-wal", "-shm"] {
            let path = dir.appending(path: "cache.sqlite").path + suffix
            if FileManager.default.fileExists(atPath: path) {
                try FileManager.default.setAttributes([.protectionKey: fileProtection], ofItemAtPath: path)
            }
        }
        let images = try EnvelopeFiles(directory: dir.appending(path: "images", directoryHint: .isDirectory), limit: imageLimit, now: now)
        return CipherStore(directory: dir, pool: pool, images: images)
    }

    private init(directory: URL, pool: DatabasePool, images: EnvelopeFiles) {
        self.directory = directory
        self.pool = pool
        self.images = images
    }

    /// Closes the database. The store is not used afterwards.
    func close() throws { try pool.close() }

    /// Logging out: removes every account's cache under `root`. Stores opened from it must be closed first.
    static func eraseAll(root: URL = CipherStore.defaultRoot) throws {
        try removeItemIfPresent(at: root)
    }

    // MARK: CipherCache

    func machines() async -> [Data] {
        await read([]) { db in
            try Data.fetchAll(db, sql: "SELECT data FROM machines")
        }
    }

    func sessions() async -> [Data] {
        await read([]) { db in
            try Data.fetchAll(db, sql: "SELECT data FROM sessions WHERE listed = 1 AND length(data) > 0")
        }
    }

    func eventPage(sessionId: String, afterSeq: UInt64, limit: Int) async -> [Data] {
        guard limit > 0, afterSeq < UInt64.max else { return [] }
        return await read([]) { db in
            // SQLite stores the uint64 bit pattern in a signed integer. Read
            // each half separately to preserve unsigned order and index seeks.
            let after = Int64(bitPattern: afterSeq)
            var data = try Data.fetchAll(db,
                sql: "SELECT data FROM events WHERE sessionId = ? AND seq > ?" + (after < 0 ? " AND seq < 0" : "") + " ORDER BY seq LIMIT ?",
                arguments: [sessionId, after, limit])
            if after >= 0 && data.count < limit {
                data += try Data.fetchAll(db,
                    sql: "SELECT data FROM events WHERE sessionId = ? AND seq < 0 ORDER BY seq LIMIT ?",
                    arguments: [sessionId, limit - data.count])
            }
            return data
        }
    }

    func newestEvents(sessionId: String, limit: Int) async -> [Data] {
        guard limit > 0 else { return [] }
        return await read([]) { db in
            var data = try Data.fetchAll(db,
                sql: "SELECT data FROM events WHERE sessionId = ? AND seq < 0 ORDER BY seq DESC LIMIT ?",
                arguments: [sessionId, limit])
            if data.count < limit {
                data += try Data.fetchAll(db,
                    sql: "SELECT data FROM events WHERE sessionId = ? AND seq >= 0 ORDER BY seq DESC LIMIT ?",
                    arguments: [sessionId, limit - data.count])
            }
            return Array(data.reversed())
        }
    }

    func eventsBefore(sessionId: String, beforeSeq: UInt64, limit: Int) async -> [Data] {
        guard beforeSeq > 1, limit > 0 else { return [] }
        return await read([]) { db in
            let before = Int64(bitPattern: beforeSeq)
            var data: [Data]
            if before > 0 {
                data = try Data.fetchAll(db,
                    sql: "SELECT data FROM events WHERE sessionId = ? AND seq >= 0 AND seq < ? ORDER BY seq DESC LIMIT ?",
                    arguments: [sessionId, before, limit])
            } else {
                data = try Data.fetchAll(db,
                    sql: "SELECT data FROM events WHERE sessionId = ? AND seq < 0 AND seq < ? ORDER BY seq DESC LIMIT ?",
                    arguments: [sessionId, before, limit])
                if data.count < limit {
                    data += try Data.fetchAll(db,
                        sql: "SELECT data FROM events WHERE sessionId = ? AND seq >= 0 ORDER BY seq DESC LIMIT ?",
                        arguments: [sessionId, limit - data.count])
                }
            }
            return Array(data.reversed())
        }
    }

    func putMachine(id: String, raw: Data) async {
        guard !id.isEmpty, !raw.isEmpty else { return }
        await write { db in
            try db.execute(sql: "INSERT OR REPLACE INTO machines (id, data) VALUES (?, ?)", arguments: [id, raw])
        }
    }

    func putSession(id: String, machineId: String, raw: Data) async {
        guard !id.isEmpty, !raw.isEmpty else { return }
        await write { db in
            try db.execute(
                sql: "INSERT OR REPLACE INTO sessions (id, machineId, data, listed) VALUES (?, ?, ?, 1)",
                arguments: [id, machineId, raw])
        }
    }

    func putEvents(sessionId: String, rows: [CachedEventRow]) async {
        let valid = rows.filter { $0.seq > 0 && !$0.raw.isEmpty }
        guard !sessionId.isEmpty, !valid.isEmpty else { return }
        await write { db in
            for row in valid {
                try db.execute(
                    sql: "INSERT OR IGNORE INTO events (sessionId, seq, data) VALUES (?, ?, ?)",
                    arguments: [sessionId, Int64(bitPattern: row.seq), row.raw])
            }
        }
    }

    func dropEvents(sessionId: String) async {
        await write { db in
            try db.execute(sql: "DELETE FROM events WHERE sessionId = ?", arguments: [sessionId])
            try db.execute(sql: "DELETE FROM blobs WHERE name = ?", arguments: ["snapshot/" + sessionId])
        }
    }

    func dropMachineEventCaches(machineId: String) async {
        await write { db in
            try db.execute(
                sql: "DELETE FROM events WHERE sessionId IN (SELECT id FROM sessions WHERE machineId = ?)", arguments: [machineId])
            try db.execute(
                sql: "DELETE FROM blobs WHERE name IN (SELECT 'snapshot/' || id FROM sessions WHERE machineId = ?)", arguments: [machineId])
        }
    }

    func removeMachine(id: String) async {
        await write { db in
            // Rows that are not listed stay to say which machine their events are of, so that they go here.
            try db.execute(
                sql: "DELETE FROM events WHERE sessionId IN (SELECT id FROM sessions WHERE machineId = ?)", arguments: [id])
            try db.execute(
                sql: "DELETE FROM blobs WHERE name IN (SELECT 'snapshot/' || id FROM sessions WHERE machineId = ?)", arguments: [id])
            try db.execute(sql: "DELETE FROM sessions WHERE machineId = ?", arguments: [id])
            try db.execute(sql: "DELETE FROM machines WHERE id = ?", arguments: [id])
            try db.execute(sql: "DELETE FROM blobs WHERE name = ?", arguments: ["schedules/" + id])
        }
    }

    func removeSession(id: String) async {
        await write { db in
            try db.execute(sql: "DELETE FROM events WHERE sessionId = ?", arguments: [id])
            try db.execute(sql: "DELETE FROM blobs WHERE name = ?", arguments: ["snapshot/" + id])
            try db.execute(sql: "DELETE FROM sessions WHERE id = ?", arguments: [id])
        }
    }

    func unlistSession(id: String) async {
        guard !id.isEmpty else { return }
        await write { db in try db.execute(sql: "UPDATE sessions SET listed = 0 WHERE id = ?", arguments: [id]) }
    }

    func keepOwner(sessionId: String, machineId: String) async {
        guard !sessionId.isEmpty, !machineId.isEmpty else { return }
        await write { db in
            try db.execute(
                sql: "INSERT OR IGNORE INTO sessions (id, machineId, data, listed) VALUES (?, ?, ?, 0)",
                arguments: [sessionId, machineId, Data()])
        }
    }

    func image(key: String) async -> Data? { images.get(key) }

    func putImage(key: String, envelope: Data) async {
        do {
            try images.put(key, envelope)
        } catch {
            Self.log.error("image cache write failed: \(String(describing: error), privacy: .public)")
        }
    }

    func blob(name: String) async -> Data? {
        await read(nil) { db in try Data.fetchOne(db, sql: "SELECT data FROM blobs WHERE name = ?", arguments: [name]) }
    }

    func putBlob(name: String, data: Data) async {
        await write { db in
            try db.execute(sql: "INSERT OR REPLACE INTO blobs (name, data) VALUES (?, ?)", arguments: [name, data])
        }
    }

    func removeBlob(name: String) async {
        await write { db in try db.execute(sql: "DELETE FROM blobs WHERE name = ?", arguments: [name]) }
    }

    // MARK: Beyond the protocol

    /// Bytes the image envelopes take on disk.
    var imageBytes: Int64 { images.used }

    /// Removes the image envelopes (设置 › 清理查看缓存); sessions and events stay.
    func clearImages() { images.clear() }

    // The protocol's methods cannot fail: a cache that cannot be read is an
    // empty one, and one that cannot be written is fetched again next time.
    // Errors are logged without their arguments, which GRDB leaves out.

    private func read<T: Sendable>(_ fallback: T, _ body: @escaping @Sendable (Database) throws -> T) async -> T {
        do {
            return try await pool.read(body)
        } catch {
            Self.log.error("cache read failed: \(String(describing: error), privacy: .public)")
            return fallback
        }
    }

    private func write(_ body: @escaping @Sendable (Database) throws -> Void) async {
        do {
            try await pool.write(body)
        } catch {
            Self.log.error("cache write failed: \(String(describing: error), privacy: .public)")
        }
    }
}

/// What files of the cache and of pending images are protected with.
let fileProtection = FileProtectionType.completeUntilFirstUserAuthentication

/// Makes `url` a directory whose files are protected as above and left out of iCloud and device backups.
func protectedDirectory(_ url: URL) throws {
    do {
        try FileManager.default.createDirectory(
            at: url, withIntermediateDirectories: true, attributes: [.protectionKey: fileProtection])
        // A directory that was already there keeps the attributes it was made with unless they are set again.
        try FileManager.default.setAttributes([.protectionKey: fileProtection], ofItemAtPath: url.path)
        var values = URLResourceValues()
        values.isExcludedFromBackup = true
        var u = url
        try u.setResourceValues(values)
    } catch {
        throw CacheError(description: L10n.attachmentIosCouldNotCreateTheLocalCacheDirectory(value: String(describing: error.localizedDescription)))
    }
}

/// Display copies of images as fetched: sealed envelopes only, one file
/// each, so a viewed image opens offline and nothing decrypted touches the
/// disk. The least recently used go once they take more than `limit` bytes.
private final class EnvelopeFiles: @unchecked Sendable {
    private let directory: URL
    private let limit: Int64
    private let now: @Sendable () -> Date
    private let lock = NSLock()

    init(directory: URL, limit: Int64, now: @escaping @Sendable () -> Date) throws {
        self.directory = directory
        self.limit = limit
        self.now = now
        try protectedDirectory(directory)
        trim()
    }

    private func file(_ key: String) -> URL { directory.appending(path: sha256(Data(key.utf8)).hex) }

    func get(_ key: String) -> Data? {
        lock.withLock {
            let f = file(key)
            guard let data = try? Data(contentsOf: f) else { return nil }
            try? FileManager.default.setAttributes([.modificationDate: now()], ofItemAtPath: f.path)
            return data
        }
    }

    func put(_ key: String, _ envelope: Data) throws {
        try lock.withLock {
            let f = file(key)
            try envelope.write(to: f, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
            try FileManager.default.setAttributes([.modificationDate: now()], ofItemAtPath: f.path)
            trim()
        }
    }

    var used: Int64 { lock.withLock { entries().reduce(0) { $0 + $1.size } } }

    func clear() {
        lock.withLock { for e in entries() { try? FileManager.default.removeItem(at: e.url) } }
    }

    private func entries() -> [(url: URL, size: Int64, used: Date)] {
        let keys: Set<URLResourceKey> = [.fileSizeKey, .contentModificationDateKey, .isRegularFileKey]
        let files = (try? FileManager.default.contentsOfDirectory(at: directory, includingPropertiesForKeys: Array(keys))) ?? []
        return files.compactMap { url in
            guard let v = try? url.resourceValues(forKeys: keys), v.isRegularFile == true else { return nil }
            return (url, Int64(v.fileSize ?? 0), v.contentModificationDate ?? .distantPast)
        }
    }

    private func trim() {
        let all = entries().sorted { $0.used < $1.used }
        var total = all.reduce(0) { $0 + $1.size }
        for e in all {
            if total <= limit { break }
            if (try? FileManager.default.removeItem(at: e.url)) != nil { total -= e.size }
        }
    }
}
