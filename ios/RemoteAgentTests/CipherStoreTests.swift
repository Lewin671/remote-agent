import Foundation
import GRDB
import RACore
import Testing

@testable import RemoteAgent

@Suite struct CipherStoreTests {
    let root = FileManager.default.temporaryDirectory.appending(path: "ra-cache-\(UUID().uuidString)", directoryHint: .isDirectory)
    let account = CipherStore.accountKey(server: "https://ra.example.com", deviceId: "device-1")

    private func open(account: String? = nil, imageLimit: Int64 = CipherStore.defaultImageLimit, clock: TestClock? = nil) throws -> CipherStore {
        let clock = clock ?? TestClock()
        return try CipherStore.open(root: root, account: account ?? self.account, imageLimit: imageLimit, now: { clock.now })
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
        let newest = await store.newestEvents(sessionId: "history")
        #expect(newest == (174...301).map { rawEvent(UInt64($0)) })
        #expect(await store.newestEvents(sessionId: "history", limit: 3) == [rawEvent(299), rawEvent(300), rawEvent(301)])
        let first = await store.eventPage(sessionId: "history", afterSeq: 0)
        let next = await store.eventPage(sessionId: "history", afterSeq: 128)
        #expect(first == (1...128).map { rawEvent(UInt64($0)) })
        #expect(next == (129...256).map { rawEvent(UInt64($0)) })
        #expect(await store.eventPage(sessionId: "history", afterSeq: 301).isEmpty)
        #expect(await store.eventPage(sessionId: "history", afterSeq: 0, limit: 500).count == 301)
        #expect(await store.newestEvents(sessionId: "other").isEmpty)

        // eventsBefore is a pure seq range query with no shell-side gap truncation (Core truncates).
        await store.putEvents(sessionId: "gapped", rows: [row(1), row(2), row(10), row(12)])
        #expect(await store.eventsBefore(sessionId: "gapped", beforeSeq: 13, limit: 10) == [rawEvent(1), rawEvent(2), rawEvent(10), rawEvent(12)])
        #expect(await store.eventsBefore(sessionId: "gapped", beforeSeq: 12, limit: 2) == [rawEvent(2), rawEvent(10)])
        #expect(await store.eventsBefore(sessionId: "gapped", beforeSeq: 1, limit: 10).isEmpty)
        #expect(await store.eventsBefore(sessionId: "gapped", beforeSeq: 0, limit: 10).isEmpty)
    }

    @Test func boundedPagesPreserveUnsignedSequenceOrderAcrossTheSQLiteSignBit() async throws {
        defer { cleanUp() }
        let store = try open()
        let boundary = UInt64(Int64.max)
        let seqs: [UInt64] = [1, boundary, boundary + 1, UInt64.max]
        await store.putEvents(sessionId: "history", rows: seqs.map { row($0) })
        #expect(await store.newestEvents(sessionId: "history") == seqs.map { rawEvent($0) })
        #expect(await store.eventPage(sessionId: "history", afterSeq: 0) == seqs.map { rawEvent($0) })
        #expect(await store.eventPage(sessionId: "history", afterSeq: boundary) == [rawEvent(boundary + 1), rawEvent(UInt64.max)])
        #expect(await store.eventPage(sessionId: "history", afterSeq: boundary + 1) == [rawEvent(UInt64.max)])
        #expect(await store.eventPage(sessionId: "history", afterSeq: UInt64.max).isEmpty)

        // eventsBefore across Int64.max / Int64.max + 1 / UInt64.max.
        #expect(await store.eventsBefore(sessionId: "history", beforeSeq: UInt64.max, limit: 10) == [rawEvent(1), rawEvent(boundary), rawEvent(boundary + 1)])
        #expect(await store.eventsBefore(sessionId: "history", beforeSeq: boundary + 1, limit: 10) == [rawEvent(1), rawEvent(boundary)])
        #expect(await store.eventsBefore(sessionId: "history", beforeSeq: boundary + 1, limit: 1) == [rawEvent(boundary)])
        #expect(await store.eventsBefore(sessionId: "history", beforeSeq: boundary, limit: 10) == [rawEvent(1)])
    }

    @Test func machinesArePutReplacedAndRemoved() async throws {
        defer { cleanUp() }
        let store = try open()
        #expect(await store.machines().isEmpty)
        await store.putMachine(id: "a", raw: rawMachine("a"))
        await store.putMachine(id: "b", raw: rawMachine("b"))
        await store.putMachine(id: "a", raw: rawMachine("a", key: 9))
        let all = Set(await store.machines())
        #expect(all == Set([rawMachine("a", key: 9), rawMachine("b")]))
        await store.removeMachine(id: "a")
        #expect(await store.machines() == [rawMachine("b")])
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
            #expect(await store.eventPage(sessionId: sid, afterSeq: 0).isEmpty)
            #expect(await store.blob(name: "snapshot/" + sid) == nil)
        }
        #expect(await store.eventPage(sessionId: "s3", afterSeq: 0).count == 2)
        #expect(await store.blob(name: "snapshot/s3") == Data("snap-s3".utf8))
        #expect(Set(await store.sessions()) == Set([rawSession("s1", machine: "a"), rawSession("s3", machine: "b")]))

        // Re-seed events for machine "a" and verify removeMachine wipes everything including sessions & schedules.
        await store.putEvents(sessionId: "s1", rows: [row(1)])
        await store.putEvents(sessionId: "s-unlisted", rows: [row(1)])
        await store.putEvents(sessionId: "s2", rows: [row(1)])
        await store.putBlob(name: "schedules/a", data: Data([1, 2]))
        await store.removeMachine(id: "a")
        #expect(await store.sessions() == [rawSession("s3", machine: "b")])
        #expect(await store.eventPage(sessionId: "s1", afterSeq: 0).isEmpty)
        #expect(await store.eventPage(sessionId: "s-unlisted", afterSeq: 0).isEmpty)
        #expect(await store.eventPage(sessionId: "s2", afterSeq: 0).isEmpty)
        #expect(await store.blob(name: "schedules/a") == nil)
        #expect(await store.eventPage(sessionId: "s3", afterSeq: 0).count == 2)
    }

    @Test func sessionsAreListedUnlistedAndRemoved() async throws {
        defer { cleanUp() }
        let store = try open()
        await store.putSession(id: "s1", machineId: "a", raw: rawSession("s1", machine: "a"))
        await store.putSession(id: "s2", machineId: "a", raw: rawSession("s2", machine: "a"))
        await store.putSession(id: "s1", machineId: "a", raw: rawSession("s1", machine: "a", rev: 5))
        #expect(Set(await store.sessions()) == Set([rawSession("s1", machine: "a", rev: 5), rawSession("s2", machine: "a")]))

        // Off the list: only listed=0 changes; its events and snapshot stay.
        await store.putEvents(sessionId: "s1", rows: [row(1)])
        await store.putBlob(name: "snapshot/s1", data: Data("snap-s1".utf8))
        await store.unlistSession(id: "s1")
        #expect(await store.sessions() == [rawSession("s2", machine: "a")])
        #expect(await store.eventPage(sessionId: "s1", afterSeq: 0) == [rawEvent(1)])
        #expect(await store.blob(name: "snapshot/s1") == Data("snap-s1".utf8))
        // Listed again when the server lists it again.
        await store.putSession(id: "s1", machineId: "a", raw: rawSession("s1", machine: "a", rev: 6))
        #expect(await store.sessions().count == 2)

        // A session that no longer exists goes with its events and snapshot.
        await store.removeSession(id: "s1")
        #expect(await store.sessions() == [rawSession("s2", machine: "a")])
        #expect(await store.eventPage(sessionId: "s1", afterSeq: 0).isEmpty)
        #expect(await store.blob(name: "snapshot/s1") == nil)
    }

    @Test func keepOwnerNotesASessionWithoutListingItOrTouchingOneAlreadyNoted() async throws {
        defer { cleanUp() }
        let store = try open()
        await store.keepOwner(sessionId: "later", machineId: "a")
        #expect(await store.sessions().isEmpty)
        await store.putSession(id: "listed", machineId: "a", raw: rawSession("listed", machine: "a", rev: 3))
        await store.keepOwner(sessionId: "listed", machineId: "other")
        #expect(await store.sessions() == [rawSession("listed", machine: "a", rev: 3)])
    }

    @Test func eventsComeBackInOrderAndAStoredOneIsNotReplaced() async throws {
        defer { cleanUp() }
        let store = try open()
        await store.putEvents(sessionId: "s", rows: [row(3), row(1)])
        await store.putEvents(sessionId: "s", rows: [row(2), row(3, fill: 99)])
        await store.putEvents(sessionId: "other", rows: [row(7)])
        #expect(await store.eventPage(sessionId: "s", afterSeq: 0) == [rawEvent(1), rawEvent(2), rawEvent(3)])
        #expect(await store.eventPage(sessionId: "other", afterSeq: 0) == [rawEvent(7)])
        #expect(await store.eventPage(sessionId: "none", afterSeq: 0).isEmpty)
        await store.putEvents(sessionId: "empty", rows: [])
        #expect(await store.eventPage(sessionId: "empty", afterSeq: 0).isEmpty)
    }

    @Test func droppingASessionsEventsLeavesTheSessionListedAndTakesAFreshCopy() async throws {
        defer { cleanUp() }
        let store = try open()
        await store.putMachine(id: "a", raw: rawMachine("a"))
        await store.putSession(id: "s", machineId: "a", raw: rawSession("s", machine: "a"))
        await store.putEvents(sessionId: "s", rows: [row(1), row(2, fill: 99)])
        await store.putEvents(sessionId: "other", rows: [row(7)])
        await store.dropEvents(sessionId: "s")
        #expect(await store.eventPage(sessionId: "s", afterSeq: 0).isEmpty)
        #expect(await store.sessions() == [rawSession("s", machine: "a")])
        #expect(await store.eventPage(sessionId: "other", afterSeq: 0) == [rawEvent(7)])
        // What is stored after that is the copy fetched again.
        await store.putEvents(sessionId: "s", rows: [row(1), row(2)])
        #expect(await store.eventPage(sessionId: "s", afterSeq: 0) == [rawEvent(1), rawEvent(2)])
    }

    @Test func blobsAreKeptByName() async throws {
        defer { cleanUp() }
        let store = try open()
        #expect(await store.blob(name: "project-prefs") == nil)
        await store.putBlob(name: "project-prefs", data: Data([1, 2, 3]))
        await store.putBlob(name: "other", data: Data())
        await store.putBlob(name: "project-prefs", data: Data([4]))
        #expect(await store.blob(name: "project-prefs") == Data([4]))
        #expect(await store.blob(name: "other") == Data())
        await store.removeBlob(name: "project-prefs")
        #expect(await store.blob(name: "project-prefs") == nil)
        #expect(await store.blob(name: "other") == Data())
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
        #expect(await store.machines() == [rawMachine("a")])
        #expect(await store.sessions() == [rawSession("s1", machine: "a")])
        #expect(await store.eventPage(sessionId: "s1", afterSeq: 0) == [rawEvent(1), rawEvent(2)])
        #expect(await store.blob(name: "project-prefs") == Data([7]))
        #expect(await store.image(key: "img") == Data([8, 9]))
        // The unlisted owner is still known: its machine going takes its events.
        await store.putEvents(sessionId: "s2", rows: [row(1)])
        await store.removeMachine(id: "a")
        #expect(await store.eventPage(sessionId: "s2", afterSeq: 0).isEmpty)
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
        #expect(await store.machines().isEmpty)
        #expect(await store.eventPage(sessionId: "s", afterSeq: 0).isEmpty)
        await store.putMachine(id: "b", raw: rawMachine("b"))
        #expect(await store.machines() == [rawMachine("b")])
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
        #expect(await b.machines().isEmpty)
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
        #expect(await reopened.eventPage(sessionId: "session-id", afterSeq: 0) == [raw])
        try reopened.close()
    }
}
