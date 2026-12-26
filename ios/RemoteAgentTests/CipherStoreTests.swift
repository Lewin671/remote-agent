import Foundation
import GRDB
import os
import RACore
import RAProto
import Testing

@testable import RemoteAgent

extension CipherCache {
    func eventPage(sessionId: String, afterSeq: UInt64) async throws -> [Data] {
        try await eventPage(sessionId: sessionId, afterSeq: afterSeq, limit: cipherEventPageLimit)
    }

    func newestEvents(sessionId: String) async throws -> [Data] {
        try await newestEvents(sessionId: sessionId, limit: cipherEventPageLimit)
    }
}

@Suite struct CipherStoreTests {
    let root = FileManager.default.temporaryDirectory.appending(path: "ra-cache-\(UUID().uuidString)", directoryHint: .isDirectory)
    let account = CipherStore.accountKey(server: "https://ra.example.com", deviceId: "device-1")

    private func open(
        account: String? = nil,
        imageLimit: Int64 = CipherStore.defaultImageLimit,
        eventLimit: Int64 = CipherStore.defaultEventLimit,
        trimDelayMs: Int64 = 60_000,
        clock: TestClock? = nil
    ) throws -> CipherStore {
        let clock = clock ?? TestClock()
        return try CipherStore.open(
            root: root,
            account: account ?? self.account,
            imageLimit: imageLimit,
            eventLimit: eventLimit,
            trimDelayMs: trimDelayMs,
            now: { clock.now }
        )
    }

    private func cleanUp() { try? FileManager.default.removeItem(at: root) }

    /// Opaque non-protobuf payloads prove CipherStore stores bytes verbatim without wire parsing.
    private func rawMachine(_ id: String, key: UInt8 = 1) -> Data {
        Data("opaque-machine:\(id):\(key)".utf8)
    }

    private func rawSession(_ id: String, machine: String, rev: UInt8 = 1) -> Data {
        Data("opaque-session:\(id):\(machine):\(rev)".utf8)
    }

    private func rawEvent(_ seq: UInt64, fill: UInt8 = 0) -> Data {
        Data("opaque-event:\(seq):\(fill == 0 ? UInt8(truncatingIfNeeded: seq) : fill)".utf8)
    }

    private func row(_ seq: UInt64, fill: UInt8 = 0) -> CachedEventRow {
        CachedEventRow(seq: seq, raw: rawEvent(seq, fill: fill))
    }

    @Test func eventRestoreReadsBoundedNewestAfterAndBeforePureRanges() async throws {
        defer { cleanUp() }
        let store = try open()
        await store.putEvents(sessionId: "history", rows: (1...301).map { row(UInt64($0)) })
        let newest = try await store.newestEvents(sessionId: "history")
        #expect(newest == (174...301).map { rawEvent(UInt64($0)) })
        #expect(try await store.newestEvents(sessionId: "history", limit: 3) == [rawEvent(299), rawEvent(300), rawEvent(301)])
        let first = try await store.eventPage(sessionId: "history", afterSeq: 0)
        let next = try await store.eventPage(sessionId: "history", afterSeq: 128)
        #expect(first == (1...128).map { rawEvent(UInt64($0)) })
        #expect(next == (129...256).map { rawEvent(UInt64($0)) })
        #expect(try await store.eventPage(sessionId: "history", afterSeq: 301).isEmpty)
        #expect(try await store.eventPage(sessionId: "history", afterSeq: 0, limit: 500).count == 301)
        #expect(try await store.newestEvents(sessionId: "other").isEmpty)

        // eventsBefore is a pure seq range query with no shell-side gap truncation (Core truncates).
        await store.putEvents(sessionId: "gapped", rows: [row(1), row(2), row(10), row(12)])
        #expect(try await store.eventsBefore(sessionId: "gapped", beforeSeq: 13, limit: 10) == [rawEvent(1), rawEvent(2), rawEvent(10), rawEvent(12)])
        #expect(try await store.eventsBefore(sessionId: "gapped", beforeSeq: 12, limit: 2) == [rawEvent(2), rawEvent(10)])
        #expect(try await store.eventsBefore(sessionId: "gapped", beforeSeq: 1, limit: 10).isEmpty)
        #expect(try await store.eventsBefore(sessionId: "gapped", beforeSeq: 0, limit: 10).isEmpty)
    }

    @Test func boundedPagesPreserveUnsignedSequenceOrderAcrossTheSQLiteSignBit() async throws {
        defer { cleanUp() }
        let store = try open()
        let boundary = UInt64(Int64.max)
        let seqs: [UInt64] = [1, boundary, boundary + 1, UInt64.max]
        await store.putEvents(sessionId: "history", rows: seqs.map { row($0) })
        #expect(try await store.newestEvents(sessionId: "history") == seqs.map { rawEvent($0) })
        #expect(try await store.eventPage(sessionId: "history", afterSeq: 0) == seqs.map { rawEvent($0) })
        #expect(try await store.eventPage(sessionId: "history", afterSeq: boundary) == [rawEvent(boundary + 1), rawEvent(UInt64.max)])
        #expect(try await store.eventPage(sessionId: "history", afterSeq: boundary + 1) == [rawEvent(UInt64.max)])
        #expect(try await store.eventPage(sessionId: "history", afterSeq: UInt64.max).isEmpty)

        // eventsBefore across Int64.max / Int64.max + 1 / UInt64.max.
        #expect(try await store.eventsBefore(sessionId: "history", beforeSeq: UInt64.max, limit: 10) == [rawEvent(1), rawEvent(boundary), rawEvent(boundary + 1)])
        #expect(try await store.eventsBefore(sessionId: "history", beforeSeq: boundary + 1, limit: 10) == [rawEvent(1), rawEvent(boundary)])
        #expect(try await store.eventsBefore(sessionId: "history", beforeSeq: boundary + 1, limit: 1) == [rawEvent(boundary)])
        #expect(try await store.eventsBefore(sessionId: "history", beforeSeq: boundary, limit: 10) == [rawEvent(1)])
    }

    @Test func machinesArePutReplacedAndRemoved() async throws {
        defer { cleanUp() }
        let store = try open()
        #expect(try await store.machines().isEmpty)
        await store.putMachine(id: "a", raw: rawMachine("a"))
        await store.putMachine(id: "b", raw: rawMachine("b"))
        await store.putMachine(id: "a", raw: rawMachine("a", key: 9))
        let all = Set(try await store.machines())
        #expect(all == Set([rawMachine("a", key: 9), rawMachine("b")]))
        await store.removeMachine(id: "a")
        #expect(try await store.machines() == [rawMachine("b")])
    }

    @Test func removingOrDroppingAMachineTakesItsSessionsAndEventsListedUnlistedOrOwnerOnly() async throws {
        defer { cleanUp() }
        let store = try open()
        await store.putMachine(id: "a", raw: rawMachine("a"))
        await store.putMachine(id: "b", raw: rawMachine("b"))
        await store.putSession(id: "s1", machineId: "a", raw: rawSession("s1", machine: "a"))
        await store.putSession(id: "s-unlisted", machineId: "a", raw: rawSession("s-unlisted", machine: "a"))
        await store.unlistSession(id: "s-unlisted")
        await store.keepOwner(sessionId: "s2", machineId: "a")
        await store.putSession(id: "s3", machineId: "b", raw: rawSession("s3", machine: "b"))
        for sid in ["s1", "s-unlisted", "s2", "s3"] {
            await store.putEvents(sessionId: sid, rows: [row(1), row(2)])
            await store.putBlob(name: "snapshot/" + sid, data: Data("snap-\(sid)".utf8))
        }

        await store.dropMachineEventCaches(machineId: "a")
        for sid in ["s1", "s-unlisted", "s2"] {
            #expect(try await store.eventPage(sessionId: sid, afterSeq: 0).isEmpty)
            #expect(try await store.blob(name: "snapshot/" + sid) == nil)
        }
        #expect(try await store.eventPage(sessionId: "s3", afterSeq: 0).count == 2)
        #expect(try await store.blob(name: "snapshot/s3") == Data("snap-s3".utf8))
        #expect(Set(try await store.sessions()) == Set([rawSession("s1", machine: "a"), rawSession("s3", machine: "b")]))

        // Re-seed events for machine "a" and verify removeMachine wipes everything including sessions & schedules.
        await store.putEvents(sessionId: "s1", rows: [row(1)])
        await store.putEvents(sessionId: "s-unlisted", rows: [row(1)])
        await store.putEvents(sessionId: "s2", rows: [row(1)])
        await store.putBlob(name: "schedules/a", data: Data([1, 2]))
        await store.removeMachine(id: "a")
        #expect(try await store.sessions() == [rawSession("s3", machine: "b")])
        #expect(try await store.eventPage(sessionId: "s1", afterSeq: 0).isEmpty)
        #expect(try await store.eventPage(sessionId: "s-unlisted", afterSeq: 0).isEmpty)
        #expect(try await store.eventPage(sessionId: "s2", afterSeq: 0).isEmpty)
        #expect(try await store.blob(name: "schedules/a") == nil)
        #expect(try await store.eventPage(sessionId: "s3", afterSeq: 0).count == 2)
    }

    @Test func sessionsAreListedUnlistedAndRemoved() async throws {
        defer { cleanUp() }
        let store = try open()
        await store.putSession(id: "s1", machineId: "a", raw: rawSession("s1", machine: "a"))
        await store.putSession(id: "s2", machineId: "a", raw: rawSession("s2", machine: "a"))
        await store.putSession(id: "s1", machineId: "a", raw: rawSession("s1", machine: "a", rev: 5))
        #expect(Set(try await store.sessions()) == Set([rawSession("s1", machine: "a", rev: 5), rawSession("s2", machine: "a")]))

        // Off the list: only listed=0 changes; its events and snapshot stay.
        await store.putEvents(sessionId: "s1", rows: [row(1)])
        await store.putBlob(name: "snapshot/s1", data: Data("snap-s1".utf8))
        await store.unlistSession(id: "s1")
        #expect(try await store.sessions() == [rawSession("s2", machine: "a")])
        #expect(try await store.eventPage(sessionId: "s1", afterSeq: 0) == [rawEvent(1)])
        #expect(try await store.blob(name: "snapshot/s1") == Data("snap-s1".utf8))
        // Listed again when the server lists it again.
        await store.putSession(id: "s1", machineId: "a", raw: rawSession("s1", machine: "a", rev: 6))
        #expect(try await store.sessions().count == 2)

        // A session that no longer exists goes with its events and snapshot.
        await store.removeSession(id: "s1")
        #expect(try await store.sessions() == [rawSession("s2", machine: "a")])
        #expect(try await store.eventPage(sessionId: "s1", afterSeq: 0).isEmpty)
        #expect(try await store.blob(name: "snapshot/s1") == nil)
    }

    @Test func keepOwnerNotesASessionWithoutListingItOrTouchingOneAlreadyNoted() async throws {
        defer { cleanUp() }
        let store = try open()
        await store.keepOwner(sessionId: "later", machineId: "a")
        #expect(try await store.sessions().isEmpty)
        await store.putSession(id: "listed", machineId: "a", raw: rawSession("listed", machine: "a", rev: 3))
        await store.keepOwner(sessionId: "listed", machineId: "other")
        #expect(try await store.sessions() == [rawSession("listed", machine: "a", rev: 3)])
    }

    @Test func eventsComeBackInOrderAndAStoredOneIsNotReplaced() async throws {
        defer { cleanUp() }
        let store = try open()
        await store.putEvents(sessionId: "s", rows: [row(3), row(1)])
        await store.putEvents(sessionId: "s", rows: [row(2), row(3, fill: 99)])
        await store.putEvents(sessionId: "other", rows: [row(7)])
        #expect(try await store.eventPage(sessionId: "s", afterSeq: 0) == [rawEvent(1), rawEvent(2), rawEvent(3)])
        #expect(try await store.eventPage(sessionId: "other", afterSeq: 0) == [rawEvent(7)])
        #expect(try await store.eventPage(sessionId: "none", afterSeq: 0).isEmpty)
        await store.putEvents(sessionId: "empty", rows: [])
        #expect(try await store.eventPage(sessionId: "empty", afterSeq: 0).isEmpty)
    }

    @Test func droppingASessionsEventsLeavesTheSessionListedAndTakesAFreshCopy() async throws {
        defer { cleanUp() }
        let store = try open()
        await store.putMachine(id: "a", raw: rawMachine("a"))
        await store.putSession(id: "s", machineId: "a", raw: rawSession("s", machine: "a"))
        await store.putEvents(sessionId: "s", rows: [row(1), row(2, fill: 99)])
        await store.putEvents(sessionId: "other", rows: [row(7)])
        await store.dropEvents(sessionId: "s")
        #expect(try await store.eventPage(sessionId: "s", afterSeq: 0).isEmpty)
        #expect(try await store.sessions() == [rawSession("s", machine: "a")])
        #expect(try await store.eventPage(sessionId: "other", afterSeq: 0) == [rawEvent(7)])
        // What is stored after that is the copy fetched again.
        await store.putEvents(sessionId: "s", rows: [row(1), row(2)])
        #expect(try await store.eventPage(sessionId: "s", afterSeq: 0) == [rawEvent(1), rawEvent(2)])
    }

    @Test func blobsAreKeptByName() async throws {
        defer { cleanUp() }
        let store = try open()
        #expect(try await store.blob(name: "project-prefs") == nil)
        await store.putBlob(name: "project-prefs", data: Data([1, 2, 3]))
        await store.putBlob(name: "other", data: Data())
        await store.putBlob(name: "project-prefs", data: Data([4]))
        #expect(try await store.blob(name: "project-prefs") == Data([4]))
        #expect(try await store.blob(name: "other") == Data())
        await store.removeBlob(name: "project-prefs")
        #expect(try await store.blob(name: "project-prefs") == nil)
        #expect(try await store.blob(name: "other") == Data())
    }

    @Test func imageEnvelopesAreKeptAndTheLeastRecentlyUsedGoFirst() async throws {
        defer { cleanUp() }
        let clock = TestClock(Date(timeIntervalSince1970: 1_800_000_000))
        let store = try open(imageLimit: 250, clock: clock)
        #expect(await store.image(key: "a") == nil)
        await store.putImage(key: "a", envelope: Data(repeating: 1, count: 100))
        clock.advance(10)
        await store.putImage(key: "b", envelope: Data(repeating: 2, count: 100))
        #expect(store.imageBytes == 200)
        clock.advance(10)
        // Showing the older one makes it the newer.
        #expect(await store.image(key: "a") == Data(repeating: 1, count: 100))
        clock.advance(10)
        await store.putImage(key: "c", envelope: Data(repeating: 3, count: 100))
        #expect(await store.image(key: "b") == nil)
        #expect(await store.image(key: "a") == Data(repeating: 1, count: 100))
        #expect(await store.image(key: "c") == Data(repeating: 3, count: 100))
        #expect(store.imageBytes == 200)
        // Putting one again replaces it rather than adding to the total.
        await store.putImage(key: "c", envelope: Data(repeating: 4, count: 50))
        #expect(store.imageBytes == 150)
        store.clearImages()
        #expect(store.imageBytes == 0)
        #expect(await store.image(key: "a") == nil)
    }

    @Test func aStoreOpenedAgainHasWhatWasStored() async throws {
        defer { cleanUp() }
        var store = try open()
        await store.putMachine(id: "a", raw: rawMachine("a"))
        await store.putSession(id: "s1", machineId: "a", raw: rawSession("s1", machine: "a"))
        await store.keepOwner(sessionId: "s2", machineId: "a")
        await store.putEvents(sessionId: "s1", rows: [row(1), row(2)])
        await store.putBlob(name: "project-prefs", data: Data([7]))
        await store.putImage(key: "img", envelope: Data([8, 9]))
        try store.close()

        store = try open()
        #expect(try await store.machines() == [rawMachine("a")])
        #expect(try await store.sessions() == [rawSession("s1", machine: "a")])
        #expect(try await store.eventPage(sessionId: "s1", afterSeq: 0) == [rawEvent(1), rawEvent(2)])
        #expect(try await store.blob(name: "project-prefs") == Data([7]))
        #expect(await store.image(key: "img") == Data([8, 9]))
        // The unlisted owner is still known: its machine going takes its events.
        await store.putEvents(sessionId: "s2", rows: [row(1)])
        await store.removeMachine(id: "a")
        #expect(try await store.eventPage(sessionId: "s2", afterSeq: 0).isEmpty)
        try store.close()
    }

    @Test func aDatabaseOfAnotherSchemaVersionIsEmptiedNotMigratedAndDropsDeadCursorsTable() async throws {
        defer { cleanUp() }
        var store = try open()
        await store.putMachine(id: "a", raw: rawMachine("a"))
        await store.putEvents(sessionId: "s", rows: [row(1)])
        try store.close()
        let dbPath = store.directory.appending(path: "cache.sqlite").path
        let queue = try DatabaseQueue(path: dbPath)
        try await queue.write { db in
            try db.execute(sql: "CREATE TABLE cursors (sessionId TEXT PRIMARY KEY NOT NULL, seq INTEGER NOT NULL) WITHOUT ROWID")
            try db.execute(sql: "PRAGMA user_version = 1")
        }
        try queue.close()

        store = try open()
        #expect(try await store.machines().isEmpty)
        #expect(try await store.eventPage(sessionId: "s", afterSeq: 0).isEmpty)
        await store.putMachine(id: "b", raw: rawMachine("b"))
        #expect(try await store.machines() == [rawMachine("b")])
        try store.close()

        let checkQueue = try DatabaseQueue(path: dbPath)
        let tables = try await checkQueue.read { db in
            try String.fetchAll(db, sql: "SELECT name FROM sqlite_master WHERE type = 'table'")
        }
        try checkQueue.close()
        #expect(!tables.contains("cursors"))
    }

    @Test func eachAccountHasItsOwnCacheAndLoggingOutRemovesThem() async throws {
        defer { cleanUp() }
        let other = CipherStore.accountKey(server: "https://ra.example.com", deviceId: "device-2")
        #expect(other != account)
        // The directory's name gives away neither the server nor the device.
        #expect(!account.contains("example") && !account.contains("device"))
        let a = try open()
        let b = try open(account: other)
        await a.putMachine(id: "only-a", raw: rawMachine("only-a"))
        #expect(try await b.machines().isEmpty)
        #expect(a.directory != b.directory)

        try b.close()
        try a.close()
        try CipherStore.eraseAll(root: root)
        #expect(!FileManager.default.fileExists(atPath: root.path))
        // Nothing there is not an error.
        try CipherStore.eraseAll(root: root)
        #expect(try await open().machines().isEmpty)
    }

    @Test func theCacheIsLeftOutOfBackupsAndProtectedUntilFirstUnlock() async throws {
        defer { cleanUp() }
        let store = try open()
        await store.putEvents(sessionId: "s", rows: [row(1)])
        await store.putImage(key: "img", envelope: Data([1]))
        for dir in [root, store.directory, store.directory.appending(path: "images")] {
            #expect(try dir.resourceValues(forKeys: [.isExcludedFromBackupKey]).isExcludedFromBackup == true)
        }
        // The database in write-ahead mode is three files; all of them are there and none is unprotected.
        var files = ["cache.sqlite", "cache.sqlite-wal", "cache.sqlite-shm"].map { store.directory.appending(path: $0) }
        files += try FileManager.default.contentsOfDirectory(at: store.directory.appending(path: "images"), includingPropertiesForKeys: nil)
        #expect(files.count == 4)
        for file in files + [store.directory] {
            #expect(FileManager.default.fileExists(atPath: file.path))
            let protection = try FileManager.default.attributesOfItem(atPath: file.path)[.protectionKey] as? FileProtectionType
            #if targetEnvironment(simulator)
            // The simulator has no data protection: it reports no class for any file, whatever was asked for.
            #expect(protection == nil || protection == .completeUntilFirstUserAuthentication, "\(file.lastPathComponent)")
            #else
            #expect(protection == .completeUntilFirstUserAuthentication, "\(file.lastPathComponent): \(String(describing: protection))")
            #endif
        }
    }

    @Test func onlyWhatItWasGivenIsOnDisk() async throws {
        defer { cleanUp() }
        let store = try open()
        let raw = Data("CIPHERTEXT-MARKER".utf8)
        await store.putEvents(sessionId: "session-id", rows: [CachedEventRow(seq: 1, raw: raw)])
        try store.close()
        // The payload is there verbatim as it was given (opaque ciphertext from the server).
        let reopened = try open()
        #expect(try await reopened.eventPage(sessionId: "session-id", afterSeq: 0) == [raw])
        try reopened.close()
    }

    @Test func eventCacheBudgetEvictsLeastRecentlyUsedClosedSessionsAndProtectsOpenSessions() async throws {
        defer { cleanUp() }
        #expect(CipherStore.defaultEventLimit == 256 * 1024 * 1024)

        let clock = TestClock(Date(timeIntervalSince1970: 1_800_000_000))
        let store = try open(eventLimit: 250, trimDelayMs: 60_000, clock: clock)
        let payload100 = Data(repeating: 0xAB, count: 100)

        for sid in ["s1", "s2", "s3"] {
            await store.putSession(id: sid, machineId: "m1", raw: rawSession(sid, machine: "m1"))
            await store.putEvents(sessionId: sid, rows: [CachedEventRow(seq: 1, raw: payload100)])
            await store.putBlob(name: "snapshot/" + sid, data: Data("snap-\(sid)".utf8))
        }

        // Open s1 at t=0, touch s2 at t+10s, leave s3 unopened.
        await store.setSessionOpen(sessionId: "s1", open: true)
        clock.advance(10)
        _ = try await store.newestEvents(sessionId: "s2")
        // Reading an empty session must not create a 0-byte session_access row.
        #expect(try await store.newestEvents(sessionId: "empty-session").isEmpty)

        // Total is 300 > 250: unopened s3 is evicted first; session listing stays intact.
        await store.trimEventsNow()
        #expect(try await store.eventPage(sessionId: "s3", afterSeq: 0).isEmpty)
        #expect(try await store.blob(name: "snapshot/s3") == nil)
        #expect(try await store.sessions().count == 3)
        #expect(try await store.eventPage(sessionId: "s1", afterSeq: 0) == [payload100])
        #expect(try await store.eventPage(sessionId: "s2", afterSeq: 0) == [payload100])

        // Add s4 (100 bytes) touched at t+20s. Now total is 300 > 250:
        // s1 has oldest usedAt (t=0) but is pinned open, so closed s2 (t+10s) is evicted instead.
        clock.advance(10)
        await store.putEvents(sessionId: "s4", rows: [CachedEventRow(seq: 1, raw: payload100)])
        _ = try await store.newestEvents(sessionId: "s4")
        await store.trimEventsNow()
        #expect(try await store.eventPage(sessionId: "s1", afterSeq: 0) == [payload100])
        #expect(try await store.eventPage(sessionId: "s2", afterSeq: 0).isEmpty)
        #expect(try await store.blob(name: "snapshot/s2") == nil)
        #expect(try await store.eventPage(sessionId: "s4", afterSeq: 0) == [payload100])

        // Close s1 and add s5 (100 bytes) touched at t+30s: now closed s1 (oldest) is evicted.
        await store.setSessionOpen(sessionId: "s1", open: false)
        clock.advance(10)
        await store.putEvents(sessionId: "s5", rows: [CachedEventRow(seq: 1, raw: payload100)])
        _ = try await store.newestEvents(sessionId: "s5")
        await store.trimEventsNow()
        #expect(try await store.eventPage(sessionId: "s1", afterSeq: 0).isEmpty)
        #expect(try await store.blob(name: "snapshot/s1") == nil)
        #expect(try await store.eventPage(sessionId: "s4", afterSeq: 0) == [payload100])
        #expect(try await store.eventPage(sessionId: "s5", afterSeq: 0) == [payload100])

        // Confirm empty-session never got a session_access row.
        try store.close()
        let checkQueue = try DatabaseQueue(path: store.directory.appending(path: "cache.sqlite").path)
        let accessIds = try await checkQueue.read { db in
            try String.fetchAll(db, sql: "SELECT sessionId FROM session_access")
        }
        try checkQueue.close()
        #expect(!accessIds.contains("empty-session"))
        #expect(Set(accessIds) == Set(["s4", "s5"]))
    }

    @Test func closingSessionTriggersDebouncedTrimAndCloseDrainsInFlightTrimBeforeErase() async throws {
        defer { cleanUp() }
        let clock = TestClock(Date(timeIntervalSince1970: 1_800_000_000))
        let store = try open(eventLimit: 150, trimDelayMs: 0, clock: clock)
        let payload100 = Data(repeating: 0xCD, count: 100)

        // Drain the initial startup trim before installing hooks.
        await store.trimEventsNow()

        // Both s1 and s2 are open so neither is evicted even though 200 > 150.
        await store.setSessionOpen(sessionId: "s1", open: true)
        await store.setSessionOpen(sessionId: "s2", open: true)
        await store.putEvents(sessionId: "s1", rows: [CachedEventRow(seq: 1, raw: payload100)])
        await store.putEvents(sessionId: "s2", rows: [CachedEventRow(seq: 1, raw: payload100)])
        await store.trimEventsNow()
        #expect(try await store.eventPage(sessionId: "s1", afterSeq: 0) == [payload100])
        #expect(try await store.eventPage(sessionId: "s2", afterSeq: 0) == [payload100])

        // Closing s1 schedules a debounced trim that evicts s1 while keeping s2.
        let trimDone = SignalCounter()
        store.setTrimHooksForTesting(onComplete: { trimDone.signal() })
        await store.setSessionOpen(sessionId: "s1", open: false)
        try await trimDone.wait(atLeast: 1)
        #expect(try await store.eventPage(sessionId: "s1", afterSeq: 0).isEmpty)
        #expect(try await store.eventPage(sessionId: "s2", afterSeq: 0) == [payload100])

        // Barrier check: close() waits for an active SQLite trim transaction before closing & erasing.
        let trace = OSAllocatedUnfairLock<[String]>(initialState: [])
        let trimEnteredWrite = SignalCounter()
        let releaseTrim = DispatchSemaphore(value: 0)
        let closeAboutToRun = SignalCounter()
        let closeFinished = OSAllocatedUnfairLock<Bool>(initialState: false)

        store.setTrimHooksForTesting(onWrite: {
            trace.withLock { $0.append("trim:start") }
            trimEnteredWrite.signal()
            releaseTrim.wait()
            trace.withLock { $0.append("trim:end") }
        })

        // Trigger a new debounced trim by writing events for closed session s3.
        await store.putEvents(sessionId: "s3", rows: [CachedEventRow(seq: 1, raw: payload100)])
        try await trimEnteredWrite.wait(atLeast: 1)

        let cacheRoot = self.root
        let closeTask = Task.detached {
            closeAboutToRun.signal()
            try store.close()
            trace.withLock { $0.append("close:done") }
            try CipherStore.eraseAll(root: cacheRoot)
            trace.withLock { $0.append("erase:done") }
            closeFinished.withLock { $0 = true }
        }

        try await closeAboutToRun.wait(atLeast: 1)
        #expect(!closeFinished.withLock { $0 })

        releaseTrim.signal()
        try await closeTask.value
        #expect(trace.withLock { $0 } == ["trim:start", "trim:end", "close:done", "erase:done"])
        #expect(!FileManager.default.fileExists(atPath: root.path))
    }

    /// G10-5: `close()` must wait for any in-flight `putImage` before returning (and before
    /// `eraseAll()` deletes the directory), and reject any `putImage` called after `close()`.
    @Test func closeDrainsInFlightPutImageAndRejectsLateImageWrites() async throws {
        defer { cleanUp() }
        let store = try open()

        let trace = OSAllocatedUnfairLock<[String]>(initialState: [])
        let putEntered = SignalCounter()
        let releasePut = DispatchSemaphore(value: 0)
        let closeEntered = SignalCounter()

        store.setImagePutHookForTesting {
            trace.withLock { $0.append("putImage:start") }
            putEntered.signal()
            releasePut.wait()
            trace.withLock { $0.append("putImage:end") }
        }

        let putTask = Task.detached {
            await store.putImage(key: "img-in-flight", envelope: Data([1, 2, 3, 4]))
        }
        try await putEntered.wait(atLeast: 1)

        let closeTask = Task.detached {
            closeEntered.signal()
            try store.close()
            trace.withLock { $0.append("close:done") }
        }
        try await closeEntered.wait(atLeast: 1)

        // Release the in-flight putImage; close() must strictly follow putImage:end.
        releasePut.signal()
        await putTask.value
        try await closeTask.value
        #expect(trace.withLock { $0 } == ["putImage:start", "putImage:end", "close:done"])

        // Late putImage after close() must be ignored without writing to disk.
        store.setImagePutHookForTesting(nil)
        await store.putImage(key: "img-after-close", envelope: Data([9, 8, 7]))
        #expect(await store.image(key: "img-after-close") == nil)
        let imagesDir = store.directory.appending(path: "images")
        let files = (try? FileManager.default.contentsOfDirectory(atPath: imagesDir.path)) ?? []
        #expect(files.count == 1)

        try CipherStore.eraseAll(root: root)
        #expect(!FileManager.default.fileExists(atPath: root.path))
    }

    @Test func trimSkipsWriteLockAndFullScanWhenBelowEventLimit() async throws {
        defer { cleanUp() }
        let clock = TestClock(Date(timeIntervalSince1970: 1_800_000_000))
        let store = try open(eventLimit: 250, trimDelayMs: 60_000, clock: clock)
        defer { try? store.close() }
        let payload100 = Data(repeating: 0xEF, count: 100)

        let writeScans = OSAllocatedUnfairLock(initialState: 0)
        store.setTrimHooksForTesting(onWrite: {
            writeScans.withLock { $0 += 1 }
        })

        // Initial trim on empty store populates running byte count via read-only query; zero pool.write scans.
        await store.trimEventsNow()
        #expect(writeScans.withLock { $0 } == 0)

        // Two 100-byte batches stay under 250-byte limit: trim skips pool.write completely.
        await store.putEvents(sessionId: "s1", rows: [CachedEventRow(seq: 1, raw: payload100)])
        await store.putEvents(sessionId: "s2", rows: [CachedEventRow(seq: 1, raw: payload100)])
        await store.trimEventsNow()
        #expect(writeScans.withLock { $0 } == 0)

        // Crossing limit (300 > 250) triggers exactly one pool.write eviction pass and brings total back to 200.
        await store.putEvents(sessionId: "s3", rows: [CachedEventRow(seq: 1, raw: payload100)])
        await store.trimEventsNow()
        #expect(writeScans.withLock { $0 } == 1)

        // Subsequent trim while back below limit skips pool.write again.
        await store.trimEventsNow()
        #expect(writeScans.withLock { $0 } == 1)
    }

    /// §1.3 #6: SQLite read failures must propagate a non-empty `error` in `CacheBootstrapLoadedEvent`
    /// and `CacheEventsLoadedEvent` instead of being swallowed as empty data so Core can recover.
    @Test func sqliteReadFailureReportsErrorToCoreInsteadOfSwallowingAsEmpty() async throws {
        defer { cleanUp() }
        let store = try open()
        defer { try? store.close() }

        // Simulate a corrupt/missing schema underneath an open store.
        let corruptQueue = try DatabaseQueue(path: store.directory.appending(path: "cache.sqlite").path)
        try await corruptQueue.write { db in
            try db.execute(sql: "DROP TABLE machines")
            try db.execute(sql: "DROP TABLE events")
            try db.execute(sql: "DROP TABLE blobs")
        }
        try corruptQueue.close()

        let remote = try Remote(
            account: Account(server: "https://ra.example.com", deviceId: "device-1", accountId: "acc-1"),
            http: HTTP(),
            cache: store,
            securityStore: MemorySecurityStoreV4()
        )
        try await withAsyncCleanup({ await remote.closeAsync() }) {
            let boot = await remote.executeCacheRead(.with {
                $0.bootstrap = .with { $0.opID = 11 }
            }).lifecycle.cacheBootstrapLoaded
            #expect(!boot.error.isEmpty)

            let events = await remote.executeCacheRead(.with {
                $0.events = .with { $0.opID = 12; $0.sessionID = "s1"; $0.newest = true; $0.limit = 10 }
            }).lifecycle.cacheEventsLoaded
            #expect(!events.error.isEmpty)

            var scheduleReadThrew = false
            do {
                _ = try await remote.readScheduleCacheBlob("m1")
            } catch {
                scheduleReadThrew = true
            }
            #expect(scheduleReadThrew)
        }
    }
}
