import Foundation
import RAProto

/// Bounds ciphertext decoding and memory use during history restoration.
public let cipherEventPageLimit = 128

/// Where envelopes are cached between runs. Only ciphertext is stored.
public protocol CipherCache: Sendable {
    func machines() async -> [PBMachine]
    func sessions() async -> [PBRemoteSession]
    /// Both queries return at most cipherEventPageLimit rows, in sequence order.
    func eventPage(sessionId: String, afterSeq: UInt64) async -> [PBStoredEvent]
    func newestEvents(sessionId: String) async -> [PBStoredEvent]
    func eventsBefore(sessionId: String, beforeSeq: UInt64, limit: Int) async -> [PBStoredEvent]
    func putMachine(_ m: PBMachine) async
    func putSession(_ s: PBRemoteSession) async
    func putEvents(sessionId: String, events: [PBStoredEvent]) async

    /// Forgets a session's events, e.g. when one of them does not open; the session stays listed.
    func dropEvents(sessionId: String) async
    func dropMachineEventCaches(machineId: String) async
    func removeMachine(id: String) async

    /// A session that no longer exists: its entry and its events.
    func removeSession(id: String) async

    /// Takes a session off the cached list, which is the listing's first page; its events stay.
    func unlistSession(id: String) async

    /// Notes whose a session outside the cached list is (one of a later page,
    /// or fetched by its ID), so that events kept for it go with its machine.
    /// A session already noted, listed or not, is left as it is.
    func keepOwner(_ s: PBRemoteSession) async

    /// An image's display copy as fetched: its sealed envelope, never decrypted bytes.
    func image(key: String) async -> Data?
    func putImage(key: String, envelope: Data) async

    /// Other sealed objects by name, such as the account's project preferences.
    func blob(name: String) async -> Data?
    func putBlob(name: String, data: Data) async
    func removeBlob(name: String) async
}

extension CipherCache {
    /// A complete inspection, e.g. for cache diagnostics. Interactive restoration
    /// uses the bounded queries directly so it can show the tail before backfill.
    public func events(sessionId: String) async -> [PBStoredEvent] {
        var all: [PBStoredEvent] = []
        var after: UInt64 = 0
        while true {
            let page = await eventPage(sessionId: sessionId, afterSeq: after)
            guard let last = page.last, last.seq > after else { return all }
            all.append(contentsOf: page)
            if page.count < cipherEventPageLimit { return all }
            after = last.seq
        }
    }
    public func eventsBefore(sessionId: String, beforeSeq: UInt64, limit: Int) async -> [PBStoredEvent] { [] }
    public func dropMachineEventCaches(machineId: String) async {}
    public func keepOwner(_ s: PBRemoteSession) async {}
    public func image(key: String) async -> Data? { nil }
    public func putImage(key: String, envelope: Data) async {}
    public func blob(name: String) async -> Data? { nil }
    public func putBlob(name: String, data: Data) async {}
    public func removeBlob(name: String) async {}
}
