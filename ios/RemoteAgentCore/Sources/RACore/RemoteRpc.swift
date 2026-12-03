import Foundation
import RAProto
import SwiftProtobuf

extension Remote {
    // MARK: - Cache I/O Execution

    public func executeCacheRead(_ effect: PBCoreCacheReadEffect) async -> PBCoreEvent {
        var event = PBCoreEvent()
        switch effect.kind {
        case .bootstrap(let req):
            var loaded = PBCoreCacheBootstrapLoadedEvent()
            loaded.opID = req.opID
            if let cache {
                loaded.rawMachines = await cache.machines().compactMap { try? $0.serializedData() }
                loaded.rawSessions = await cache.sessions().compactMap { try? $0.serializedData() }
                if let blob = await cache.blob(name: projectPrefsID) {
                    loaded.rawPrefs = blob
                }
            }
            event.lifecycle.cacheBootstrapLoaded = loaded
        case .events(let req):
            var loaded = PBCoreCacheEventsLoadedEvent()
            loaded.opID = req.opID
            loaded.sessionID = req.sessionID
            if let cache {
                let raw: [PBStoredEvent]
                if req.beforeSeq > 0 {
                    raw = await cache.eventsBefore(
                        sessionId: req.sessionID,
                        beforeSeq: req.beforeSeq,
                        limit: req.limit > 0 ? Int(req.limit) : 200
                    )
                } else if req.newest {
                    raw = await cache.newestEvents(sessionId: req.sessionID)
                } else {
                    raw = await cache.eventPage(sessionId: req.sessionID, afterSeq: req.afterSeq)
                }
                let limited = req.limit > 0 && raw.count > Int(req.limit) ? Array(raw.prefix(Int(req.limit))) : raw
                loaded.rawEvents = limited.compactMap { try? $0.serializedData() }
                if req.includeSnapshot, let snap = await cache.blob(name: "snapshot/" + req.sessionID), !snap.isEmpty {
                    loaded.rawSnapshot = snap
                }
            }
            event.lifecycle.cacheEventsLoaded = loaded
        case nil:
            break
        }
        return event
    }

    public func executeCacheWrite(_ effect: PBCoreCacheWriteEffect) async {
        guard let cache else { return }
        switch effect.kind {
        case .rawWriteMachine(let raw):
            if let m = try? PBMachine(serializedBytes: raw) {
                await cache.putMachine(m)
            }
        case .rawWriteSession(let raw):
            if let rs = try? PBRemoteSession(serializedBytes: raw) {
                await cache.putSession(rs)
            }
        case .rawKeepSessionOwner(let raw):
            if let rs = try? PBRemoteSession(serializedBytes: raw) {
                await cache.keepOwner(rs)
            }
        case .writeStoredEvents(let batch):
            let parsed = batch.rawEvents.compactMap { try? PBStoredEvent(serializedBytes: $0) }
            if !parsed.isEmpty {
                await cache.putEvents(sessionId: batch.sessionID, events: parsed)
            }
            if !batch.rawSnapshot.isEmpty {
                await cache.putBlob(name: "snapshot/" + batch.sessionID, data: batch.rawSnapshot)
            }
        case .rawWritePrefs(let data):
            if !data.isEmpty {
                await cache.putBlob(name: projectPrefsID, data: data)
            }
        // Transitional stub until iOS migrates to structured_cache=true (G10).
        case .putMachine, .putSession, .keepOwner, .setSessionOpen, nil:
            break
        }
    }

    public func executeCacheDelete(
        _ effect: PBCoreCacheDeleteEffect,
        onSessionRemoved: (@Sendable (String) async -> Void)? = nil
    ) async {
        switch effect.kind {
        case .dropEventsSessionID(let sid):
            await cache?.removeBlob(name: "snapshot/" + sid)
            await cache?.dropEvents(sessionId: sid)
        case .removeSessionID(let sid):
            await cache?.removeBlob(name: "snapshot/" + sid)
            await cache?.removeSession(id: sid)
            await onSessionRemoved?(sid)
        case .unlistSessionID(let sid):
            await cache?.unlistSession(id: sid)
        case .removeMachineID(let mid):
            await cache?.dropMachineEventCaches(machineId: mid)
            await cache?.removeMachine(id: mid)
            await cache?.removeBlob(name: "schedules/" + mid)
        case .dropMachineEventCachesID(let mid):
            await cache?.dropMachineEventCaches(machineId: mid)
        case nil:
            break
        }
    }

    /// Reads the opaque schedule cache blob persisted for `machineID` (decrypted and verified in Go clientcore).
    public func readScheduleCacheBlob(_ machineID: String) async -> Data? {
        await cache?.blob(name: "schedules/" + machineID)
    }

    /// Persists the opaque schedule cache blob produced by Go clientcore for `machineID`.
    public func writeScheduleCacheBlob(_ machineID: String, blob: Data) async {
        await cache?.putBlob(name: "schedules/" + machineID, data: blob)
    }

    /// Deletes the persisted schedule cache blob for `machineID`.
    public func deleteScheduleCache(_ machineID: String) async {
        await cache?.removeBlob(name: "schedules/" + machineID)
    }
}
