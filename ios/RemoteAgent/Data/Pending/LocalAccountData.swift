// Account-level teardown helpers and draft scope utilities.
import Foundation
import RACore
import RAProto

/// Logging out: keys go first, then cache, pending store, shared files, and local connection quality records.
enum LocalAccountData {
    static func erase(
        vault: Vault = Vault(),
        cacheRoot: URL = CipherStore.defaultRoot,
        sharedFiles: URL = SharedFileCenter.defaultRoot,
        pending: PendingStore,
        connQualityFiles: ConnectionQualityFiles = ConnectionQualityFiles()
    ) throws {
        try vault.clear()
        try everyStep([
            { try CipherStore.eraseAll(root: cacheRoot) },
            { try pending.clearAll() },
            { try removeItemIfPresent(at: sharedFiles) },
            { try connQualityFiles.delete() },
        ])
    }
}

/// Removes `url` if present, treating an already-absent path (`NSFileNoSuchFileError` / `ENOENT`)
/// as success so concurrent cleanup or OS cache purges do not fail account teardown.
func removeItemIfPresent(at url: URL) throws {
    do {
        try FileManager.default.removeItem(at: url)
    } catch where isMissingFileError(error) {
        return
    }
}

extension PBDraftScope {
    static func session(_ id: String) -> PBDraftScope {
        .with { $0.kind = .session; $0.id = id }
    }

    static func newSession(_ projectKey: String) -> PBDraftScope {
        .with { $0.kind = .newSession; $0.id = projectKey }
    }

    var debugKey: String {
        switch kind {
        case .session: return "session:\(id)"
        case .newSession: return "new:\(id)"
        default: return id
        }
    }
}

func everyStep(_ steps: [() throws -> Void]) throws {
    var first: (any Error)?
    for step in steps {
        do { try step() } catch { first = first ?? error }
    }
    if let first { throw first }
}
