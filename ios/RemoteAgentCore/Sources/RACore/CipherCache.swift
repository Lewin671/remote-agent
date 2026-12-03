import Foundation

/// Bounds ciphertext decoding and memory use during history restoration.
public let cipherEventPageLimit = 128

/// A single cached event row: plaintext unsigned sequence number paired with
/// opaque serialized `v1.StoredEvent` bytes from clientcore.
public struct CachedEventRow: Equatable, Sendable {
    public let seq: UInt64
    public let raw: Data

    public init(seq: UInt64, raw: Data) {
        self.seq = seq
        self.raw = raw
    }
}

/// Where sealed objects are cached between runs. Only opaque ciphertext bytes
/// and plaintext routing keys are stored; implementations never parse wire protobufs.
public protocol CipherCache: Sendable {
    func machines() async throws -> [Data]
    func sessions() async throws -> [Data]
    /// Pure unsigned uint64 range queries returning at most `limit` opaque
    /// `v1.StoredEvent` payloads in ascending sequence order (no gap truncation).
    func eventPage(sessionId: String, afterSeq: UInt64, limit: Int) async throws -> [Data]
    func newestEvents(sessionId: String, limit: Int) async throws -> [Data]
    func eventsBefore(sessionId: String, beforeSeq: UInt64, limit: Int) async throws -> [Data]
    func putMachine(id: String, raw: Data) async
    func putSession(id: String, machineId: String, raw: Data) async
    func putEvents(sessionId: String, rows: [CachedEventRow]) async

    /// Forgets a session's events, e.g. when one of them does not open; the session stays listed.
    func dropEvents(sessionId: String) async
    func dropMachineEventCaches(machineId: String) async
    func removeMachine(id: String) async

    /// A session that no longer exists: its entry and its events.
    func removeSession(id: String) async

    /// Takes a session off the cached list, which is the listing's first page; its events and snapshot stay.
    func unlistSession(id: String) async

    /// Notes whose a session outside the cached list is (one of a later page,
    /// or fetched by its ID), so that events kept for it go with its machine.
    /// A session already noted, listed or not, is left as it is.
    func keepOwner(sessionId: String, machineId: String) async

    /// Protects an open session from LRU eviction while open; closing makes it eligible again.
    func setSessionOpen(sessionId: String, open: Bool) async
    /// Synchronously pins a session before an async `setSessionOpen(..., open: true)` runs on `cacheChain`
    /// so concurrent background LRU trim cannot evict the opening session.
    func pinSessionOpen(sessionId: String)

    /// An image's display copy as fetched: its sealed envelope, never decrypted bytes.
    func image(key: String) async -> Data?
    func putImage(key: String, envelope: Data) async

    /// Other sealed objects by name, such as the account's project preferences.
    func blob(name: String) async throws -> Data?
    func putBlob(name: String, data: Data) async
    func removeBlob(name: String) async
}

extension CipherCache {
    public func eventPage(sessionId: String, afterSeq: UInt64) async throws -> [Data] {
        try await eventPage(sessionId: sessionId, afterSeq: afterSeq, limit: cipherEventPageLimit)
    }
    public func newestEvents(sessionId: String) async throws -> [Data] {
        try await newestEvents(sessionId: sessionId, limit: cipherEventPageLimit)
    }
    public func eventsBefore(sessionId: String, beforeSeq: UInt64, limit: Int) async throws -> [Data] { [] }
    public func dropMachineEventCaches(machineId: String) async {}
    public func keepOwner(sessionId: String, machineId: String) async {}
    public func setSessionOpen(sessionId: String, open: Bool) async {}
    public func pinSessionOpen(sessionId: String) {}
    public func image(key: String) async -> Data? { nil }
    public func putImage(key: String, envelope: Data) async {}
    public func blob(name: String) async throws -> Data? { nil }
    public func putBlob(name: String, data: Data) async {}
    public func removeBlob(name: String) async {}
}
