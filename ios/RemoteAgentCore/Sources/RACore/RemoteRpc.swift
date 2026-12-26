import Foundation
import RAProto

extension Remote {
    // MARK: - Cache I/O Execution

    public func executeCacheRead(_ effect: PBCoreCacheReadEffect) async -> PBCoreEvent {
        var event = PBCoreEvent()
        switch effect.kind {
        case .bootstrap(let req):
            var loaded = PBCoreCacheBootstrapLoadedEvent()
            loaded.opID = req.opID
            if let cache {
                do {
                    loaded.rawMachines = try await cache.machines()
                    loaded.rawSessions = try await cache.sessions()
                    if let blob = try await cache.blob(name: projectPrefsID) {
                        loaded.rawPrefs = blob
                    }
                } catch {
                    loaded.error = coreErrorDetail(error)
                }
            }
            event.lifecycle.cacheBootstrapLoaded = loaded
        case .events(let req):
            var loaded = PBCoreCacheEventsLoadedEvent()
            loaded.opID = req.opID
            loaded.sessionID = req.sessionID
            if let cache {
                do {
                    if req.beforeSeq > 0 {
                        let limit = req.limit > 0 ? Int(req.limit) : 200
                        loaded.rawEvents = try await cache.eventsBefore(
                            sessionId: req.sessionID,
                            beforeSeq: req.beforeSeq,
                            limit: limit
                        )
                    } else if req.newest {
                        let limit = req.limit > 0 ? Int(req.limit) : cipherEventPageLimit
                        loaded.rawEvents = try await cache.newestEvents(sessionId: req.sessionID, limit: limit)
                    } else {
                        let limit = req.limit > 0 ? Int(req.limit) : cipherEventPageLimit
                        loaded.rawEvents = try await cache.eventPage(
                            sessionId: req.sessionID,
                            afterSeq: req.afterSeq,
                            limit: limit
                        )
                    }
                    if req.includeSnapshot, let snap = try await cache.blob(name: "snapshot/" + req.sessionID), !snap.isEmpty {
                        loaded.rawSnapshot = snap
                    }
                } catch {
                    loaded.error = coreErrorDetail(error)
                }
            }
            event.lifecycle.cacheEventsLoaded = loaded
        case nil:
            break
        }
        return event
    }

    public nonisolated func pinSessionOpen(_ sessionId: String) {
        guard !sessionId.isEmpty else { return }
        cache?.pinSessionOpen(sessionId: sessionId)
    }

    public func executeCacheWrite(_ effect: PBCoreCacheWriteEffect) async {
        guard let cache else { return }
        switch effect.kind {
        case .putMachine(let m):
            if !m.machineID.isEmpty, !m.raw.isEmpty {
                await cache.putMachine(id: m.machineID, raw: m.raw)
            }
        case .putSession(let s):
            if !s.sessionID.isEmpty, !s.raw.isEmpty {
                await cache.putSession(id: s.sessionID, machineId: s.machineID, raw: s.raw)
            }
        case .keepOwner(let o):
            if !o.sessionID.isEmpty, !o.machineID.isEmpty {
                await cache.keepOwner(sessionId: o.sessionID, machineId: o.machineID)
            }
        case .writeStoredEvents(let batch):
            let rows = batch.rows.compactMap { row -> CachedEventRow? in
                guard row.seq > 0, !row.raw.isEmpty else { return nil }
                return CachedEventRow(seq: row.seq, raw: row.raw)
            }
            if !rows.isEmpty {
                await cache.putEvents(sessionId: batch.sessionID, rows: rows)
            }
            if !batch.rawSnapshot.isEmpty {
                await cache.putBlob(name: "snapshot/" + batch.sessionID, data: batch.rawSnapshot)
            }
        case .rawWritePrefs(let data):
            if !data.isEmpty {
                await cache.putBlob(name: projectPrefsID, data: data)
            }
        case .setSessionOpen(let s):
            if !s.sessionID.isEmpty {
                await cache.setSessionOpen(sessionId: s.sessionID, open: s.open)
            }
        case nil:
            break
        }
    }

    public func executeCacheDelete(
        _ effect: PBCoreCacheDeleteEffect,
        onSessionRemoved: (@Sendable (String) async -> Void)? = nil
    ) async {
        switch effect.kind {
        case .dropEventsSessionID(let sid):
            await cache?.dropEvents(sessionId: sid)
        case .removeSessionID(let sid):
            await cache?.removeSession(id: sid)
            await onSessionRemoved?(sid)
        case .unlistSessionID(let sid):
            await cache?.unlistSession(id: sid)
        case .removeMachineID(let mid):
            await cache?.removeMachine(id: mid)
        case .dropMachineEventCachesID(let mid):
            await cache?.dropMachineEventCaches(machineId: mid)
        case nil:
            break
        }
    }

    /// Reads the opaque schedule cache blob persisted for `machineID` (decrypted and verified in Go clientcore).
    public func readScheduleCacheBlob(_ machineID: String) async throws -> Data? {
        try await cache?.blob(name: "schedules/" + machineID)
    }

    /// Persists the opaque schedule cache blob produced by Go clientcore for `machineID`.
    public func writeScheduleCacheBlob(_ machineID: String, blob: Data) async {
        await cache?.putBlob(name: "schedules/" + machineID, data: blob)
    }

    /// Deletes the persisted schedule cache blob for `machineID`.
    public func deleteScheduleCache(_ machineID: String) async {
        await cache?.removeBlob(name: "schedules/" + machineID)
    }

    private static func usageCacheBlobName(_ machineID: String, preset: PBUsageRangePreset) -> String {
        "usage/\(machineID)/\(preset.rawValue)"
    }

    /// Reads persisted opaque usage cache blobs for `machineID` from the encrypted cache database.
    public func readUsageCacheBlobs(_ machineID: String) async throws -> [(preset: PBUsageRangePreset, raw: Data)] {
        let presets: [PBUsageRangePreset] = [.today, .sevenDays, .thirtyDays]
        var out: [(preset: PBUsageRangePreset, raw: Data)] = []
        for preset in presets {
            if let data = try await cache?.blob(name: Self.usageCacheBlobName(machineID, preset: preset)), !data.isEmpty {
                out.append((preset, data))
            }
        }
        return out
    }

    /// Persists an opaque usage cache blob for `machineID` and `preset` into the encrypted cache database.
    public func writeUsageCacheBlob(_ machineID: String, preset: PBUsageRangePreset, raw: Data) async {
        guard preset == .today || preset == .sevenDays || preset == .thirtyDays, !raw.isEmpty else { return }
        await cache?.putBlob(name: Self.usageCacheBlobName(machineID, preset: preset), data: raw)
    }

    /// Deletes all persisted usage cache blobs for `machineID`.
    public func deleteUsageCache(_ machineID: String) async {
        let presets: [PBUsageRangePreset] = [.today, .sevenDays, .thirtyDays]
        for preset in presets {
            await cache?.removeBlob(name: Self.usageCacheBlobName(machineID, preset: preset))
        }
    }
}
