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
struct CacheError: Error, LocalizedError, CustomStringConvertible, CoreDiagnosticError {
    let description: String
    var errorDescription: String? { description }
    var coreDiagnosticDetail: String { "cache_error" }
}

final class CipherStore: CipherCache {
    /// Bumped when a table changes; a database of another version is emptied.
    static let schemaVersion = 2
    /// Display copies of images are evicted, least recently shown first, once
    /// they take more than this (Android's ImageDiskPolicy.DEFAULT_LIMIT).
    static let defaultImageLimit = ImageDiskPolicy.defaultLimit
    /// Event ciphertext budget (matches Android CacheDb and Web EventCache: 256 MiB).
    /// Counts serialized StoredEvent bytes stored in `events.data`; SQLite page/index overhead is outside this budget.
    static let defaultEventLimit: Int64 = 256 * 1024 * 1024
    /// Coalesces rapid event appends and session closes before running LRU eviction.
    static let defaultTrimDelayMs: Int64 = 1_000

    private struct TrimState: @unchecked Sendable {
        var closed = false
        var openSessions: Set<String> = []
        var pendingOpens: [String: Int] = [:]
        var trimTimer: DispatchSourceTimer?
        var trackedEventBytes: Int64?
        var eventBytesEpoch: UInt64 = 0
        #if DEBUG
        var onTrimWriteForTesting: (@Sendable () -> Void)?
        var onTrimCompleteForTesting: (@Sendable () -> Void)?
        #endif

        func isPinned(_ sid: String) -> Bool {
            openSessions.contains(sid) || (pendingOpens[sid] ?? 0) > 0
        }
    }

    /// This account's directory: the database and the image envelopes.
    let directory: URL
    private let pool: DatabasePool
    private let images: EnvelopeFiles
    private let eventLimit: Int64
    private let trimDelayMs: Int64
    private let now: @Sendable () -> Date
    private static let trimQueueName = "io.github.lewin671.remoteagent.cache.trim"
    // Match GRDB DatabasePool's default QoS (IO tier 0): trimEventsSync acquires
    // the exclusive SQLite write lock, so running it at .utility risks
    // throttle_lowpri_io stalls and priority inversion against foreground writes/close.
    private let trimQueue = DispatchQueue(label: CipherStore.trimQueueName, qos: .default)
    private let trimState = OSAllocatedUnfairLock(initialState: TrimState())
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
        root: URL = CipherStore.defaultRoot,
        account: String,
        imageLimit: Int64 = CipherStore.defaultImageLimit,
        eventLimit: Int64 = CipherStore.defaultEventLimit,
        trimDelayMs: Int64 = CipherStore.defaultTrimDelayMs,
        now: @escaping @Sendable () -> Date = { Date() }
    ) throws -> CipherStore {
        let dir = root.appending(path: account, directoryHint: .isDirectory)
        try protectedDirectory(root)
        try protectedDirectory(dir)
        var config = Configuration()
        config.label = "ra.cache"
        let pool = try DatabasePool(path: dir.appending(path: "cache.sqlite").path, configuration: config)
        try pool.writeWithoutTransaction { db in
            if try Int.fetchOne(db, sql: "PRAGMA user_version") != schemaVersion {
                try db.inTransaction {
                    for table in ["machines", "sessions", "events", "cursors", "session_access", "blobs"] {
                        try db.execute(sql: "DROP TABLE IF EXISTS \(table)")
                    }
                    return .commit
                }
                if try Int.fetchOne(db, sql: "PRAGMA auto_vacuum") != 1 {
                    try db.execute(sql: "PRAGMA auto_vacuum = FULL")
                    try db.execute(sql: "VACUUM")
                }
                try db.inTransaction {
                    try db.execute(sql: """
                        CREATE TABLE machines (id TEXT PRIMARY KEY NOT NULL, data BLOB NOT NULL) WITHOUT ROWID;
                        CREATE TABLE sessions (
                            id TEXT PRIMARY KEY NOT NULL, machineId TEXT NOT NULL, data BLOB NOT NULL,
                            listed INTEGER NOT NULL DEFAULT 1) WITHOUT ROWID;
                        CREATE INDEX sessions_machine ON sessions (machineId);
                        CREATE TABLE events (
                            sessionId TEXT NOT NULL, seq INTEGER NOT NULL, data BLOB NOT NULL,
                            PRIMARY KEY (sessionId, seq)) WITHOUT ROWID;
                        CREATE TABLE session_access (
                            sessionId TEXT PRIMARY KEY NOT NULL, usedAt INTEGER NOT NULL) WITHOUT ROWID;
                        CREATE TABLE blobs (name TEXT PRIMARY KEY NOT NULL, data BLOB NOT NULL) WITHOUT ROWID;
                        PRAGMA user_version = \(schemaVersion);
                        """)
                    return .commit
                }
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
        let store = CipherStore(
            directory: dir,
            pool: pool,
            images: images,
            eventLimit: max(0, eventLimit),
            trimDelayMs: max(0, trimDelayMs),
            now: now
        )
        store.scheduleTrim()
        return store
    }

    private init(
        directory: URL,
        pool: DatabasePool,
        images: EnvelopeFiles,
        eventLimit: Int64,
        trimDelayMs: Int64,
        now: @escaping @Sendable () -> Date
    ) {
        self.directory = directory
        self.pool = pool
        self.images = images
        self.eventLimit = eventLimit
        self.trimDelayMs = trimDelayMs
        self.now = now
    }

    deinit {
        trimState.withLock {
            $0.closed = true
            $0.trimTimer?.cancel()
            $0.trimTimer = nil
        }
    }

    /// Cancels any pending trim timer, waits for any in-flight trim to finish, and closes the database.
    /// The store is not used afterwards.
    func close() throws {
        trimState.withLock {
            $0.closed = true
            $0.trimTimer?.cancel()
            $0.trimTimer = nil
            $0.openSessions.removeAll()
            $0.pendingOpens.removeAll()
        }
        trimQueue.sync {}
        images.close()
        try pool.close()
    }

    /// Logging out: removes every account's cache under `root`. Stores opened from it must be closed first.
    static func eraseAll(root: URL = CipherStore.defaultRoot) throws {
        try removeItemIfPresent(at: root)
    }

    private func nowMs() -> Int64 {
        Int64(now().timeIntervalSince1970 * 1000)
    }

    // MARK: CipherCache

    func machines() async throws -> [Data] {
        try await read { db in
            try Data.fetchAll(db, sql: "SELECT data FROM machines")
        }
    }

    func sessions() async throws -> [Data] {
        try await read { db in
            try Data.fetchAll(db, sql: "SELECT data FROM sessions WHERE listed = 1 AND length(data) > 0")
        }
    }

    func eventPage(sessionId: String, afterSeq: UInt64, limit: Int) async throws -> [Data] {
        guard limit > 0, afterSeq < UInt64.max else { return [] }
        return try await read { db in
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

    func newestEvents(sessionId: String, limit: Int) async throws -> [Data] {
        guard limit > 0 else { return [] }
        let data: [Data] = try await read { db in
            var rows = try Data.fetchAll(db,
                sql: "SELECT data FROM events WHERE sessionId = ? AND seq < 0 ORDER BY seq DESC LIMIT ?",
                arguments: [sessionId, limit])
            if rows.count < limit {
                rows += try Data.fetchAll(db,
                    sql: "SELECT data FROM events WHERE sessionId = ? AND seq >= 0 ORDER BY seq DESC LIMIT ?",
                    arguments: [sessionId, limit - rows.count])
            }
            return Array(rows.reversed())
        }
        if !data.isEmpty {
            let ts = nowMs()
            await write { db in
                try db.execute(
                    sql: "INSERT OR REPLACE INTO session_access (sessionId, usedAt) VALUES (?, ?)",
                    arguments: [sessionId, ts])
            }
        }
        return data
    }

    func eventsBefore(sessionId: String, beforeSeq: UInt64, limit: Int) async throws -> [Data] {
        guard beforeSeq > 1, limit > 0 else { return [] }
        return try await read { db in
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
        let wrote = await writeResult { [self] db in
            var addedBytes: Int64 = 0
            for row in valid {
                try db.execute(
                    sql: "INSERT OR IGNORE INTO events (sessionId, seq, data) VALUES (?, ?, ?)",
                    arguments: [sessionId, Int64(bitPattern: row.seq), row.raw])
                if db.changesCount > 0 {
                    addedBytes += Int64(row.raw.count)
                }
            }
            if addedBytes > 0 {
                let delta = addedBytes
                self.trimState.withLock { state in
                    state.eventBytesEpoch &+= 1
                    if let current = state.trackedEventBytes {
                        state.trackedEventBytes = current + delta
                    }
                }
            }
        }
        if wrote && shouldScheduleTrim() {
            scheduleTrim()
        }
    }

    func dropEvents(sessionId: String) async {
        await write { [self] db in
            let removed = try Int64.fetchOne(
                db,
                sql: "SELECT COALESCE(SUM(LENGTH(data)), 0) FROM events WHERE sessionId = ?",
                arguments: [sessionId]) ?? 0
            try db.execute(sql: "DELETE FROM events WHERE sessionId = ?", arguments: [sessionId])
            try db.execute(sql: "DELETE FROM session_access WHERE sessionId = ?", arguments: [sessionId])
            try db.execute(sql: "DELETE FROM blobs WHERE name = ?", arguments: ["snapshot/" + sessionId])
            self.recordEventBytesRemoved(removed)
        }
    }

    func dropMachineEventCaches(machineId: String) async {
        await write { [self] db in
            let removed = try Int64.fetchOne(
                db,
                sql: "SELECT COALESCE(SUM(LENGTH(data)), 0) FROM events WHERE sessionId IN (SELECT id FROM sessions WHERE machineId = ?)",
                arguments: [machineId]) ?? 0
            try db.execute(
                sql: "DELETE FROM events WHERE sessionId IN (SELECT id FROM sessions WHERE machineId = ?)", arguments: [machineId])
            try db.execute(
                sql: "DELETE FROM session_access WHERE sessionId IN (SELECT id FROM sessions WHERE machineId = ?)", arguments: [machineId])
            try db.execute(
                sql: "DELETE FROM blobs WHERE name IN (SELECT 'snapshot/' || id FROM sessions WHERE machineId = ?)", arguments: [machineId])
            self.recordEventBytesRemoved(removed)
        }
    }

    func removeMachine(id: String) async {
        await write { [self] db in
            let sids = try String.fetchAll(db, sql: "SELECT id FROM sessions WHERE machineId = ?", arguments: [id])
            let removed = try Int64.fetchOne(
                db,
                sql: "SELECT COALESCE(SUM(LENGTH(data)), 0) FROM events WHERE sessionId IN (SELECT id FROM sessions WHERE machineId = ?)",
                arguments: [id]) ?? 0
            // Rows that are not listed stay to say which machine their events are of, so that they go here.
            try db.execute(
                sql: "DELETE FROM events WHERE sessionId IN (SELECT id FROM sessions WHERE machineId = ?)", arguments: [id])
            try db.execute(
                sql: "DELETE FROM session_access WHERE sessionId IN (SELECT id FROM sessions WHERE machineId = ?)", arguments: [id])
            try db.execute(
                sql: "DELETE FROM blobs WHERE name IN (SELECT 'snapshot/' || id FROM sessions WHERE machineId = ?)", arguments: [id])
            try db.execute(sql: "DELETE FROM sessions WHERE machineId = ?", arguments: [id])
            try db.execute(sql: "DELETE FROM machines WHERE id = ?", arguments: [id])
            try db.execute(sql: "DELETE FROM blobs WHERE name = ?", arguments: ["schedules/" + id])
            try db.execute(sql: "DELETE FROM blobs WHERE name LIKE ?", arguments: ["usage/" + id + "/%"])
            self.trimState.withLock { state in
                state.eventBytesEpoch &+= 1
                if let current = state.trackedEventBytes {
                    state.trackedEventBytes = max(0, current - removed)
                }
                for sid in sids { state.openSessions.remove(sid) }
            }
        }
    }

    func removeSession(id: String) async {
        trimState.withLock { _ = $0.openSessions.remove(id) }
        await write { [self] db in
            let removed = try Int64.fetchOne(
                db,
                sql: "SELECT COALESCE(SUM(LENGTH(data)), 0) FROM events WHERE sessionId = ?",
                arguments: [id]) ?? 0
            try db.execute(sql: "DELETE FROM events WHERE sessionId = ?", arguments: [id])
            try db.execute(sql: "DELETE FROM session_access WHERE sessionId = ?", arguments: [id])
            try db.execute(sql: "DELETE FROM blobs WHERE name = ?", arguments: ["snapshot/" + id])
            try db.execute(sql: "DELETE FROM sessions WHERE id = ?", arguments: [id])
            self.recordEventBytesRemoved(removed)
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

    func pinSessionOpen(sessionId: String) {
        guard !sessionId.isEmpty else { return }
        trimState.withLock { state in
            guard !state.closed else { return }
            state.pendingOpens[sessionId, default: 0] += 1
        }
    }

    func setSessionOpen(sessionId: String, open: Bool) async {
        guard !sessionId.isEmpty else { return }
        if open {
            let isClosed = trimState.withLock { state -> Bool in
                guard !state.closed else { return true }
                state.openSessions.insert(sessionId)
                if let count = state.pendingOpens[sessionId] {
                    if count <= 1 {
                        state.pendingOpens.removeValue(forKey: sessionId)
                    } else {
                        state.pendingOpens[sessionId] = count - 1
                    }
                }
                return false
            }
            guard !isClosed else { return }
            let ts = nowMs()
            await write { db in
                try db.execute(
                    sql: "INSERT OR REPLACE INTO session_access (sessionId, usedAt) VALUES (?, ?)",
                    arguments: [sessionId, ts])
            }
        } else {
            let shouldSchedule = trimState.withLock { state -> Bool in
                state.openSessions.remove(sessionId)
                guard !state.closed else { return false }
                return state.trackedEventBytes == nil || state.trackedEventBytes! > eventLimit
            }
            if shouldSchedule {
                scheduleTrim()
            }
        }
    }

    func image(key: String) async -> Data? {
        guard !trimState.withLock({ $0.closed }) else { return nil }
        return images.get(key)
    }

    func putImage(key: String, envelope: Data) async {
        guard !trimState.withLock({ $0.closed }) else { return }
        do {
            try images.put(key, envelope)
        } catch {
            Self.log.error("image cache write failed: \(String(describing: error), privacy: .public)")
        }
    }

    func blob(name: String) async throws -> Data? {
        try await read { db in try Data.fetchOne(db, sql: "SELECT data FROM blobs WHERE name = ?", arguments: [name]) }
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

    /// Runs an immediate LRU eviction pass on `trimQueue` (primarily for deterministic testing).
    func trimEventsNow() async {
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            trimQueue.async(qos: .userInitiated, flags: .enforceQoS) { [self] in
                self.trimEventsSync()
                cont.resume()
            }
        }
    }

    #if DEBUG
    func setTrimHooksForTesting(
        onWrite: (@Sendable () -> Void)? = nil,
        onComplete: (@Sendable () -> Void)? = nil
    ) {
        trimState.withLock {
            $0.onTrimWriteForTesting = onWrite
            $0.onTrimCompleteForTesting = onComplete
        }
    }

    func setImagePutHookForTesting(_ hook: (@Sendable () -> Void)?) {
        images.setPutHookForTesting(hook)
    }
    #endif

    private func scheduleTrim() {
        trimState.withLock { state in
            guard !state.closed, state.trimTimer == nil else { return }
            let timer = DispatchSource.makeTimerSource(queue: trimQueue)
            timer.schedule(deadline: .now() + .milliseconds(Int(trimDelayMs)))
            timer.setEventHandler { [weak self] in
                guard let self else { return }
                let shouldRun = self.trimState.withLock { s -> Bool in
                    s.trimTimer?.cancel()
                    s.trimTimer = nil
                    return !s.closed
                }
                if shouldRun {
                    self.trimEventsSync()
                }
            }
            state.trimTimer = timer
            timer.resume()
        }
    }

    private func recordEventBytesRemoved(_ removed: Int64) {
        trimState.withLock { state in
            state.eventBytesEpoch &+= 1
            if let current = state.trackedEventBytes {
                state.trackedEventBytes = max(0, current - removed)
            }
        }
    }

    private func shouldScheduleTrim() -> Bool {
        trimState.withLock { state in
            guard !state.closed else { return false }
            guard let tracked = state.trackedEventBytes else { return true }
            return tracked > eventLimit
        }
    }

    private func resolveTrackedEventBytes() -> Int64? {
        for _ in 0..<2 {
            let (cached, startEpoch, isClosed) = trimState.withLock {
                ($0.trackedEventBytes, $0.eventBytesEpoch, $0.closed)
            }
            if isClosed { return nil }
            if let cached { return cached }
            do {
                let sum = try pool.read { db in
                    try Int64.fetchOne(db, sql: "SELECT COALESCE(SUM(LENGTH(data)), 0) FROM events") ?? 0
                }
                let stored = trimState.withLock { state -> Int64? in
                    guard !state.closed else { return nil }
                    if let existing = state.trackedEventBytes { return existing }
                    if state.eventBytesEpoch == startEpoch {
                        state.trackedEventBytes = sum
                        return sum
                    }
                    return nil
                }
                if let stored { return stored }
            } catch {
                return nil
            }
        }
        return nil
    }

    private func trimEventsSync() {
        guard !trimState.withLock({ $0.closed }) else { return }
        if let tracked = resolveTrackedEventBytes(), tracked <= eventLimit {
            #if DEBUG
            if let hook = trimState.withLock({ $0.onTrimCompleteForTesting }) {
                hook()
            }
            #endif
            return
        }
        do {
            try pool.write { db in
                #if DEBUG
                if let hook = trimState.withLock({ $0.onTrimWriteForTesting }) {
                    hook()
                }
                #endif
                guard !trimState.withLock({ $0.closed }) else { return }
                // SQLite measures BLOB lengths without loading ciphertext payloads into memory.
                let rows = try Row.fetchAll(db, sql: """
                    SELECT e.sessionId AS sessionId,
                           COALESCE(SUM(LENGTH(e.data)), 0) AS bytes,
                           MAX(a.usedAt) AS usedAt
                    FROM events e
                    LEFT JOIN session_access a ON a.sessionId = e.sessionId
                    GROUP BY e.sessionId
                    """)
                var sessions: [(sessionId: String, bytes: Int64, usedAt: Int64)] = rows.map { row in
                    let sid: String = row["sessionId"]
                    let bytes: Int64 = row["bytes"]
                    let usedAt: Int64 = row["usedAt"] ?? Int64.min
                    return (sid, bytes, usedAt)
                }
                sessions.sort { lhs, rhs in
                    if lhs.usedAt != rhs.usedAt { return lhs.usedAt < rhs.usedAt }
                    return lhs.sessionId < rhs.sessionId
                }
                var total = sessions.reduce(Int64(0)) { $0 + $1.bytes }
                for s in sessions {
                    if total <= eventLimit { break }
                    if trimState.withLock({ $0.closed || $0.isPinned(s.sessionId) }) { continue }
                    try db.execute(sql: "DELETE FROM events WHERE sessionId = ?", arguments: [s.sessionId])
                    try db.execute(sql: "DELETE FROM session_access WHERE sessionId = ?", arguments: [s.sessionId])
                    try db.execute(sql: "DELETE FROM blobs WHERE name = ?", arguments: ["snapshot/" + s.sessionId])
                    total -= s.bytes
                }
                // Prune stale session_access entries for sessions with no events and not currently open.
                let accessIds = try String.fetchAll(db, sql: "SELECT sessionId FROM session_access")
                if !accessIds.isEmpty {
                    let remainingEventIds = Set(try String.fetchAll(db, sql: "SELECT DISTINCT sessionId FROM events"))
                    for sid in accessIds where !remainingEventIds.contains(sid) && !trimState.withLock({ $0.isPinned(sid) }) {
                        try db.execute(sql: "DELETE FROM session_access WHERE sessionId = ?", arguments: [sid])
                    }
                }
                let remaining = total
                trimState.withLock { state in
                    state.eventBytesEpoch &+= 1
                    state.trackedEventBytes = remaining
                }
            }
        } catch {
            trimState.withLock { state in
                state.eventBytesEpoch &+= 1
                state.trackedEventBytes = nil
            }
            Self.log.warning("cache trim failed: \(String(describing: error), privacy: .public)")
        }
        #if DEBUG
        if let hook = trimState.withLock({ $0.onTrimCompleteForTesting }) {
            hook()
        }
        #endif
    }

    // Read errors are logged without arguments (GRDB omits bindings) and rethrown so Core can
    // clear corrupted cache and refetch from relay; writes remain best-effort.

    private func read<T: Sendable>(_ body: @escaping @Sendable (Database) throws -> T) async throws -> T {
        guard !trimState.withLock({ $0.closed }) else {
            throw CacheError(description: "cache closed")
        }
        do {
            return try await pool.read(body)
        } catch {
            Self.log.error("cache read failed: \(String(describing: error), privacy: .public)")
            throw error
        }
    }

    private func write(_ body: @escaping @Sendable (Database) throws -> Void) async {
        _ = await writeResult(body)
    }

    private func writeResult(_ body: @escaping @Sendable (Database) throws -> Void) async -> Bool {
        guard !trimState.withLock({ $0.closed }) else { return false }
        do {
            try await pool.write(body)
            return true
        } catch {
            trimState.withLock { state in
                state.eventBytesEpoch &+= 1
                state.trackedEventBytes = nil
            }
            Self.log.error("cache write failed: \(String(describing: error), privacy: .public)")
            return false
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
    private var closed = false
    #if DEBUG
    private var onPutForTesting: (@Sendable () -> Void)?
    func setPutHookForTesting(_ hook: (@Sendable () -> Void)?) {
        lock.withLock { onPutForTesting = hook }
    }
    #endif

    init(directory: URL, limit: Int64, now: @escaping @Sendable () -> Date) throws {
        self.directory = directory
        self.limit = limit
        self.now = now
        try protectedDirectory(directory)
        trim()
    }

    func close() {
        lock.withLock {
            closed = true
        }
    }

    private func file(_ key: String) -> URL { directory.appending(path: sha256(Data(key.utf8)).hex) }

    func get(_ key: String) -> Data? {
        lock.withLock {
            guard !closed else { return nil }
            let f = file(key)
            guard let data = try? Data(contentsOf: f) else { return nil }
            try? FileManager.default.setAttributes([.modificationDate: now()], ofItemAtPath: f.path)
            return data
        }
    }

    func put(_ key: String, _ envelope: Data) throws {
        try lock.withLock {
            guard !closed else { return }
            #if DEBUG
            onPutForTesting?()
            #endif
            let f = file(key)
            try envelope.write(to: f, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
            try FileManager.default.setAttributes([.modificationDate: now()], ofItemAtPath: f.path)
            trim()
        }
    }

    var used: Int64 {
        lock.withLock {
            guard !closed else { return 0 }
            return entries().reduce(0) { $0 + $1.size }
        }
    }

    func clear() {
        lock.withLock {
            guard !closed else { return }
            for e in entries() { try? FileManager.default.removeItem(at: e.url) }
        }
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
