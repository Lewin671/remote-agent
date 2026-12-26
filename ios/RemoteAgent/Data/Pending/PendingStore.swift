// Encrypted local persistence for Go Core's draft/outbox records and local
// attachment handles (photos, prepared images, thumbnails, security-scoped
// bookmarks, and gallery videos).
//
// All records, image bytes, and bookmarks are sealed in process with AES-256-GCM
// using a random 32-byte key kept in Keychain (`Vault.Item.pendingKey`). Every
// directory excludes itself from backups and sets iOS file protection
// (`completeFileProtectionUntilFirstUserAuthentication`). Logging out bumps the
// store epoch, forgets the key, deletes all files, and removes the Keychain key.
import CryptoKit
import Foundation
import RACore
import RAProto

final class PendingStore: @unchecked Sendable {
    static let rawPrefix = "__raw__:"
    static let legacyPrefix = "__legacy__:"

    let directory: URL
    let vault: Vault?
    let limit: Int64
    let ephemeral: Bool
    let lock = NSRecursiveLock()
    private var cachedKey: SymmetricKey?
    /// Counts the accounts this store has served: `clearAll` ends one. A
    /// `PendingScope` made before it writes and reads nothing after.
    var epoch = 0
    /// Temp filenames currently being written lock-free so `list()` never deletes an active write.
    var inFlightTmpNames = Set<String>()
    /// Incrementally tracked bytes on disk under `directory`, excluding `inFlightTmpNames`.
    private var trackedBytes: Int64?
    /// Reserved byte estimate for streaming blob writes currently executing lock-free.
    var inFlightBlobBytes: Int64 = 0
    #if DEBUG
    var onBlobStreamingWriteForTesting: (@Sendable () -> Void)?
    private(set) var directoryWalkCountForTesting = 0
    #endif

    // In-memory backing used when `ephemeral == true` (demo mode & unit tests).
    var memDrafts: [String: Data] = [:]
    var memOutbox: [String: Data] = [:]
    var memBlobs: [String: Data] = [:]
    var memBookmarks: [String: Data] = [:]

    static var defaultDirectory: URL {
        URL.applicationSupportDirectory.appending(path: "RemoteAgent/pending-images", directoryHint: .isDirectory)
    }

    init(
        directory: URL = PendingStore.defaultDirectory,
        vault: Vault = Vault(),
        limit: Int64 = ImageDiskPolicy.draftLimit
    ) {
        self.directory = directory
        self.vault = vault
        self.limit = limit
        self.ephemeral = false
    }

    private init(ephemeralLimit: Int64) {
        self.directory = FileManager.default.temporaryDirectory
            .appending(path: "ra-ephemeral-pending-\(UUID().uuidString)", directoryHint: .isDirectory)
        self.vault = nil
        self.limit = ephemeralLimit
        self.ephemeral = true
    }

    /// In-memory store for `-demo` mode and unit tests: touches neither Keychain nor permanent storage.
    static func ephemeral(limit: Int64 = ImageDiskPolicy.draftLimit) -> PendingStore {
        PendingStore(ephemeralLimit: limit)
    }

    /// Live on-disk bytes for storage reporting (resyncs the cached disk counter when idle).
    var used: Int64 {
        lock.withLock {
            if ephemeral {
                return ephemeralUsedBytes() + ImageDiskPolicy.bytes(directory)
            }
            let actual = ImageDiskPolicy.bytes(directory)
            if inFlightTmpNames.isEmpty {
                trackedBytes = actual
            }
            return actual
        }
    }

    /// O(1) tracked bytes used for quota enforcement without recursive directory scans.
    func usedBytes() -> Int64 {
        lock.withLock {
            if ephemeral {
                return ephemeralUsedBytes()
            }
            return trackedDiskBytes()
        }
    }

    func ephemeralUsedBytes() -> Int64 {
        let d = memDrafts.values.reduce(Int64(0)) { $0 + Int64($1.count) }
        let o = memOutbox.values.reduce(Int64(0)) { $0 + Int64($1.count) }
        let b = memBlobs.values.reduce(Int64(0)) { $0 + Int64($1.count) }
        let k = memBookmarks.values.reduce(Int64(0)) { $0 + Int64($1.count) }
        return d + o + b + k
    }

    /// Must be called while holding `lock`.
    func trackedDiskBytes() -> Int64 {
        if let trackedBytes { return trackedBytes }
        #if DEBUG
        directoryWalkCountForTesting += 1
        #endif
        var total = ImageDiskPolicy.bytes(directory)
        for tmpName in inFlightTmpNames {
            total = max(0, total - Self.fileSize(blobsDir.appending(path: tmpName)))
        }
        trackedBytes = total
        return total
    }

    /// Must be called while holding `lock`.
    func adjustTrackedBytes(delta: Int64) {
        guard delta != 0, let current = trackedBytes else { return }
        trackedBytes = max(0, current + delta)
    }

    /// Must be called while holding `lock`.
    func invalidateTrackedBytes() {
        trackedBytes = nil
    }

    /// The store as one account's writers see it: once `clearAll` runs the scope
    /// reads/writes/deletes nothing so late work cannot leak into the next account.
    func scoped() -> PendingScope {
        PendingScope(store: self, epoch: lock.withLock { epoch })
    }

    fileprivate func current<T>(_ scope: Int, _ body: () throws -> T) rethrows -> T? {
        try lock.withLock { scope == epoch ? try body() : nil }
    }

    /// Logging out: bumps epoch, forgets key, removes directory and Keychain key.
    func clearAll() throws {
        try lock.withLock {
            epoch += 1
            cachedKey = nil
            inFlightBlobBytes = 0
            inFlightTmpNames.removeAll()
            if ephemeral {
                memDrafts.removeAll()
                memOutbox.removeAll()
                memBlobs.removeAll()
                memBookmarks.removeAll()
                if FileManager.default.fileExists(atPath: directory.path) {
                    try? FileManager.default.removeItem(at: directory)
                }
                return
            }
            var removedDirectory = false
            defer {
                trackedBytes = removedDirectory ? 0 : nil
            }
            try everyStep([
                {
                    try removeItemIfPresent(at: self.directory)
                    removedDirectory = true
                },
                { try self.vault?.delete(.pendingKey) },
            ])
        }
    }

    func releaseLocal(refs: [String]) {
        lock.withLock {
            let fm = FileManager.default
            for ref in refs {
                if let id = Self.refID(ref, prefix: "blob:") {
                    if ephemeral {
                        memBlobs.removeValue(forKey: ref)
                    } else {
                        let url = blobURL(id: id)
                        let size = Self.fileSize(url)
                        if (try? fm.removeItem(at: url)) != nil {
                            adjustTrackedBytes(delta: -size)
                        }
                    }
                } else if let id = Self.refID(ref, prefix: "bmk:") {
                    if ephemeral {
                        memBookmarks.removeValue(forKey: ref)
                    } else {
                        let url = blobsDir.appending(path: id).appendingPathExtension("bmk")
                        let size = Self.fileSize(url)
                        if (try? fm.removeItem(at: url)) != nil {
                            adjustTrackedBytes(delta: -size)
                        }
                    }
                }
            }
        }
    }

    // MARK: - Paths & Helpers

    var v1Root: URL { directory.appending(path: "v1", directoryHint: .isDirectory) }
    var draftsDir: URL { v1Root.appending(path: "drafts", directoryHint: .isDirectory) }
    var outboxDir: URL { v1Root.appending(path: "outbox", directoryHint: .isDirectory) }
    var blobsDir: URL { v1Root.appending(path: "blobs", directoryHint: .isDirectory) }

    func blobURL(id: String) -> URL {
        blobsDir.appending(path: id).appendingPathExtension("blob")
    }

    func recordURL(bucket: PBDraftStorageBucket, key: String) -> URL {
        let dir = bucket == .outbox ? outboxDir : draftsDir
        let name = sha256(Data(key.utf8)).hex + ".rec"
        return dir.appending(path: name)
    }

    func ensureDir(_ dir: URL) throws {
        try protectedDirectory(directory)
        try protectedDirectory(v1Root)
        try protectedDirectory(dir)
    }

    private func hasEncryptedV1Files() -> Bool {
        !Self.visibleFiles(in: draftsDir).isEmpty
            || !Self.visibleFiles(in: outboxDir).isEmpty
            || !Self.visibleFiles(in: blobsDir).isEmpty
    }

    @discardableResult
    static func cleanResidualTempFiles(in dir: URL, skipping: Set<String> = []) -> Int64 {
        let fm = FileManager.default
        guard let list = try? fm.contentsOfDirectory(
            at: dir,
            includingPropertiesForKeys: [.isRegularFileKey, .fileSizeKey]
        ) else { return 0 }
        var removed: Int64 = 0
        for item in list {
            let name = item.lastPathComponent
            if skipping.contains(name) { continue }
            if name.hasSuffix(".tmp") || name.hasPrefix(".dat.nosync") {
                let size = fileSize(item)
                if (try? fm.removeItem(at: item)) != nil {
                    removed += size
                }
            }
        }
        return removed
    }

    static func visibleFiles(in dir: URL) -> [URL] {
        guard let list = try? FileManager.default.contentsOfDirectory(
            at: dir,
            includingPropertiesForKeys: [.isRegularFileKey]
        ) else { return [] }
        return list.filter {
            !$0.lastPathComponent.hasPrefix(".")
                && (try? $0.resourceValues(forKeys: [.isRegularFileKey]).isRegularFile) == true
        }
    }

    static func fileSize(_ url: URL) -> Int64 {
        Int64((try? url.resourceValues(forKeys: [.fileSizeKey]).fileSize) ?? 0)
    }

    static func itemSize(_ url: URL) -> Int64 {
        guard let values = try? url.resourceValues(forKeys: [.isDirectoryKey, .fileSizeKey]) else { return 0 }
        if values.isDirectory == true {
            return ImageDiskPolicy.bytes(url)
        }
        return Int64(values.fileSize ?? 0)
    }

    static func isSafeFilename(_ name: String) -> Bool {
        !name.isEmpty && !name.contains("/") && !name.contains("\\") && name != "." && name != ".."
    }

    static func refID(_ ref: String, prefix: String) -> String? {
        guard ref.hasPrefix(prefix) else { return nil }
        let id = String(ref.dropFirst(prefix.count))
        guard isSafeFilename(id) else { return nil }
        return id
    }

    // MARK: - Sealing

    func seal(_ plain: Data, authenticating aad: Data) throws -> Data {
        guard let combined = try AES.GCM.seal(plain, using: key(), authenticating: aad).combined else {
            throw AttachmentFileIOError(.other)
        }
        return combined
    }

    func storedKey() throws -> SymmetricKey? {
        if let cachedKey { return cachedKey }
        guard let vault, let stored = try vault.read(.pendingKey) else { return nil }
        guard stored.count == keySize else { throw VaultError.unreadable }
        let k = SymmetricKey(data: stored)
        cachedKey = k
        return k
    }

    func key() throws -> SymmetricKey {
        if let stored = try storedKey() { return stored }
        if hasEncryptedV1Files() {
            // Keychain explicitly confirmed `errSecItemNotFound`: existing ciphertext can never be
            // decrypted (e.g. a previous logout deleted Keychain but failed to remove files). Wipe
            // undecryptable v1 remnants before generating a fresh key so storage self-heals.
            let fm = FileManager.default
            var wiped: Int64 = 0
            for dir in [draftsDir, outboxDir, blobsDir] {
                for file in Self.visibleFiles(in: dir) {
                    let size = Self.fileSize(file)
                    if (try? fm.removeItem(at: file)) != nil {
                        wiped += size
                    }
                }
            }
            adjustTrackedBytes(delta: -wiped)
        }
        let fresh = randomBytes(keySize)
        try vault?.write(.pendingKey, fresh)
        let k = SymmetricKey(data: fresh)
        cachedKey = k
        return k
    }
}

/// Account-scoped handle into `PendingStore` (`PendingStore.scoped()`): once
/// `clearAll()` runs on logout, stale scopes become inert and never touch the next account.
struct PendingScope: Sendable {
    fileprivate let store: PendingStore
    fileprivate let epoch: Int

    var used: Int64 { store.current(epoch) { store.used } ?? 0 }

    func list(opID: UInt64) -> PBDraftStorageListedEvent {
        store.current(epoch) { store.list(opID: opID) } ?? .with { $0.opID = opID }
    }

    func read(opID: UInt64, bucket: PBDraftStorageBucket, key: String) -> PBDraftStorageReadResultEvent {
        store.current(epoch) { store.read(opID: opID, bucket: bucket, key: key) } ?? .with {
            $0.opID = opID; $0.bucket = bucket; $0.key = key; $0.found = false
        }
    }

    func write(opID: UInt64, bucket: PBDraftStorageBucket, key: String, data: Data) -> PBDraftStorageWriteResultEvent {
        store.current(epoch) { store.write(opID: opID, bucket: bucket, key: key, data: data) } ?? .with {
            $0.opID = opID; $0.bucket = bucket; $0.key = key
            $0.ok = false; $0.errorKind = .other
        }
    }

    func delete(bucket: PBDraftStorageBucket, key: String) {
        store.current(epoch) { store.delete(bucket: bucket, key: key) }
    }

    func clearAll() throws {
        try store.current(epoch) { try store.clearAll() }
    }

    func storeBlob(_ data: Data, prefix: String = "b") throws -> String {
        try store.storeBlob(data, prefix: prefix, expectedEpoch: epoch)
    }

    func storeBlob(from sourceURL: URL, prefix: String = "vid") throws -> String {
        try store.storeBlob(from: sourceURL, prefix: prefix, expectedEpoch: epoch)
    }

    func readBlob(_ ref: String, maxBytes: Int64 = 0) throws -> Data {
        try store.readBlob(ref, maxBytes: maxBytes, expectedEpoch: epoch)
    }

    func readBlobChunk(_ ref: String, offset: Int64, length: Int, expectedSizeBytes: Int64) throws -> Data {
        try store.readBlobChunk(ref, offset: offset, length: length, expectedSizeBytes: expectedSizeBytes, expectedEpoch: epoch)
    }

    func hashBlob(_ ref: String, maxBytes: Int64) throws -> (sizeBytes: Int64, sha256: Data) {
        try store.hashBlob(ref, maxBytes: maxBytes, expectedEpoch: epoch)
    }

    func storeBookmark(_ bookmark: Data) throws -> String {
        guard let ref = try store.current(epoch, { try store.storeBookmark(bookmark) }) else {
            throw AttachmentFileIOError(.other)
        }
        return ref
    }

    func readBookmark(_ ref: String) throws -> Data {
        guard let data = try store.current(epoch, { try store.readBookmark(ref) }) else {
            throw AttachmentFileIOError(.sourceMissing)
        }
        return data
    }

    func updateBookmark(_ ref: String, bookmark: Data) throws {
        try store.current(epoch) { try store.updateBookmark(ref, bookmark: bookmark) }
    }

    func releaseLocal(refs: [String]) {
        store.current(epoch) { store.releaseLocal(refs: refs) }
    }
}
