// Encrypted draft/outbox record store and security-scoped bookmark persistence for `PendingStore`.
import CryptoKit
import Foundation
import RACore
import RAProto

extension PendingStore {
    // MARK: - Core DraftStorage Effects

    func list(opID: UInt64) -> PBDraftStorageListedEvent {
        lock.withLock {
            if ephemeral {
                var entries: [PBDraftStorageEntry] = []
                for (k, v) in memDrafts {
                    entries.append(.with { $0.bucket = .draft; $0.key = k; $0.data = v })
                }
                for (k, v) in memOutbox {
                    entries.append(.with { $0.bucket = .outbox; $0.key = k; $0.data = v })
                }
                let refs = Array(memBlobs.keys) + Array(memBookmarks.keys)
                return .with {
                    $0.opID = opID
                    $0.entries = entries
                    $0.localRefs = refs
                }
            }

            let fm = FileManager.default
            guard fm.fileExists(atPath: directory.path) else {
                return .with { $0.opID = opID }
            }

            let v1 = v1Root
            let loadedKey: SymmetricKey?
            do {
                loadedKey = try storedKey()
            } catch {
                return .with {
                    $0.opID = opID
                    $0.errorKind = .other
                    $0.errorDetail = coreErrorDetail(error)
                }
            }

            // Clean residual temp files left behind by interrupted atomic/blob writes.
            var cleanedBytes: Int64 = 0
            cleanedBytes += Self.cleanResidualTempFiles(in: draftsDir, skipping: inFlightTmpNames)
            cleanedBytes += Self.cleanResidualTempFiles(in: outboxDir, skipping: inFlightTmpNames)
            cleanedBytes += Self.cleanResidualTempFiles(in: blobsDir, skipping: inFlightTmpNames)
            if cleanedBytes > 0 {
                adjustTrackedBytes(delta: -cleanedBytes)
            }

            var entries: [PBDraftStorageEntry] = []
            var localRefs: [String] = []

            for (bucket, dirURL) in [(PBDraftStorageBucket.draft, draftsDir), (PBDraftStorageBucket.outbox, outboxDir)] {
                let aad = Self.recordAAD(bucket: bucket)
                let files = Self.visibleFiles(in: dirURL)
                for file in files {
                    if let key = loadedKey,
                       let sealed = try? Data(contentsOf: file),
                       let plain = try? AES.GCM.open(AES.GCM.SealedBox(combined: sealed), using: key, authenticating: aad),
                       let decoded = Self.decodeRecord(plain)
                    {
                        entries.append(.with {
                            $0.bucket = bucket
                            $0.key = decoded.key
                            $0.data = decoded.payload
                            $0.corrupt = false
                        })
                    } else {
                        // Either corrupt ciphertext or pendingKey is confirmed absent (`errSecItemNotFound`):
                        // report as corrupt so Core deletes the undecryptable record and storage self-heals.
                        entries.append(.with {
                            $0.bucket = bucket
                            $0.key = Self.rawPrefix + file.lastPathComponent
                            $0.corrupt = true
                        })
                    }
                }
            }

            // Report pre-v1 legacy files/folders in root as corrupt so Core deletes them cleanly.
            if let rootItems = try? fm.contentsOfDirectory(at: directory, includingPropertiesForKeys: nil) {
                for item in rootItems {
                    let name = item.lastPathComponent
                    if name == "v1" || name.hasPrefix(".") { continue }
                    entries.append(.with {
                        $0.bucket = .draft
                        $0.key = Self.legacyPrefix + name
                        $0.corrupt = true
                    })
                }
            }

            if fm.fileExists(atPath: v1.path) {
                for file in Self.visibleFiles(in: blobsDir) {
                    let ext = file.pathExtension
                    let stem = file.deletingPathExtension().lastPathComponent
                    if ext == "blob", !stem.isEmpty {
                        localRefs.append("blob:\(stem)")
                    } else if ext == "bmk", !stem.isEmpty {
                        localRefs.append("bmk:\(stem)")
                    }
                }
            }

            return .with {
                $0.opID = opID
                $0.entries = entries
                $0.localRefs = localRefs
            }
        }
    }

    func read(opID: UInt64, bucket: PBDraftStorageBucket, key: String) -> PBDraftStorageReadResultEvent {
        lock.withLock {
            if ephemeral {
                let data = bucket == .outbox ? memOutbox[key] : memDrafts[key]
                return .with {
                    $0.opID = opID
                    $0.bucket = bucket
                    $0.key = key
                    $0.found = data != nil
                    if let data { $0.data = data }
                }
            }
            if key.hasPrefix(Self.rawPrefix) || key.hasPrefix(Self.legacyPrefix) {
                return .with {
                    $0.opID = opID; $0.bucket = bucket; $0.key = key
                    $0.found = false; $0.errorKind = .corruptStore
                }
            }
            let file = recordURL(bucket: bucket, key: key)
            let sealed: Data
            do {
                sealed = try Data(contentsOf: file)
            } catch where isMissingFileError(error) {
                return .with { $0.opID = opID; $0.bucket = bucket; $0.key = key; $0.found = false }
            } catch {
                return .with {
                    $0.opID = opID; $0.bucket = bucket; $0.key = key
                    $0.found = false; $0.errorKind = attachmentIOErrorKind(for: error)
                    $0.errorDetail = coreErrorDetail(error)
                }
            }

            let loadedKey: SymmetricKey
            do {
                guard let k = try storedKey() else {
                    // pendingKey is confirmed absent (`errSecItemNotFound`), so this file can never decrypt.
                    return .with {
                        $0.opID = opID; $0.bucket = bucket; $0.key = key
                        $0.found = false; $0.errorKind = .corruptStore
                    }
                }
                loadedKey = k
            } catch {
                return .with {
                    $0.opID = opID; $0.bucket = bucket; $0.key = key
                    $0.found = false; $0.errorKind = .other
                    $0.errorDetail = coreErrorDetail(error)
                }
            }

            guard let plain = try? AES.GCM.open(AES.GCM.SealedBox(combined: sealed), using: loadedKey, authenticating: Self.recordAAD(bucket: bucket)),
                  let decoded = Self.decodeRecord(plain),
                  decoded.key == key
            else {
                return .with {
                    $0.opID = opID; $0.bucket = bucket; $0.key = key
                    $0.found = false; $0.errorKind = .corruptStore
                }
            }
            return .with {
                $0.opID = opID; $0.bucket = bucket; $0.key = key
                $0.found = true; $0.data = decoded.payload
            }
        }
    }

    func write(opID: UInt64, bucket: PBDraftStorageBucket, key: String, data: Data) -> PBDraftStorageWriteResultEvent {
        lock.withLock {
            if ephemeral {
                let existing = Int64((bucket == .outbox ? memOutbox[key] : memDrafts[key])?.count ?? 0)
                guard used - existing + Int64(data.count) <= limit else {
                    return .with {
                        $0.opID = opID; $0.bucket = bucket; $0.key = key
                        $0.ok = false; $0.errorKind = .storageFull
                    }
                }
                if bucket == .outbox { memOutbox[key] = data } else { memDrafts[key] = data }
                return .with { $0.opID = opID; $0.bucket = bucket; $0.key = key; $0.ok = true }
            }

            do {
                let plain = Self.encodeRecord(key: key, payload: data)
                let sealed = try seal(plain, authenticating: Self.recordAAD(bucket: bucket))
                try ensureDir(bucket == .outbox ? outboxDir : draftsDir)
                let file = recordURL(bucket: bucket, key: key)
                let replacing = Self.fileSize(file)
                let nextSize = Int64(sealed.count)
                guard trackedDiskBytes() + inFlightBlobBytes - replacing + nextSize <= limit else {
                    return .with {
                        $0.opID = opID; $0.bucket = bucket; $0.key = key
                        $0.ok = false; $0.errorKind = .storageFull
                    }
                }
                try sealed.write(to: file, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
                adjustTrackedBytes(delta: nextSize - replacing)
                return .with { $0.opID = opID; $0.bucket = bucket; $0.key = key; $0.ok = true }
            } catch {
                return .with {
                    $0.opID = opID; $0.bucket = bucket; $0.key = key
                    $0.ok = false
                    $0.errorKind = attachmentIOErrorKind(for: error)
                    $0.errorDetail = coreErrorDetail(error)
                }
            }
        }
    }

    func delete(bucket: PBDraftStorageBucket, key: String) {
        lock.withLock {
            if ephemeral {
                if bucket == .outbox { memOutbox.removeValue(forKey: key) }
                else { memDrafts.removeValue(forKey: key) }
                return
            }
            let fm = FileManager.default
            let target: URL
            if key.hasPrefix(Self.rawPrefix) {
                let name = String(key.dropFirst(Self.rawPrefix.count))
                guard Self.isSafeFilename(name) else { return }
                let dir = bucket == .outbox ? outboxDir : draftsDir
                target = dir.appending(path: name)
            } else if key.hasPrefix(Self.legacyPrefix) {
                let name = String(key.dropFirst(Self.legacyPrefix.count))
                guard Self.isSafeFilename(name), name != "v1" else { return }
                target = directory.appending(path: name)
            } else {
                target = recordURL(bucket: bucket, key: key)
            }
            let removed = Self.itemSize(target)
            if (try? fm.removeItem(at: target)) != nil {
                adjustTrackedBytes(delta: -removed)
            }
        }
    }

    // MARK: - Security-Scoped Bookmarks

    /// Stores a security-scoped bookmark sealed on disk and returns `"bmk:<id>"`.
    func storeBookmark(_ bookmark: Data) throws -> String {
        try lock.withLock {
            let id = newRequestId()
            let ref = "bmk:\(id)"
            if ephemeral {
                memBookmarks[ref] = bookmark
                return ref
            }
            let sealed = try seal(bookmark, authenticating: Self.bookmarkAAD(ref: ref))
            try ensureDir(blobsDir)
            let nextSize = Int64(sealed.count)
            guard trackedDiskBytes() + inFlightBlobBytes + nextSize <= limit else {
                throw AttachmentFileIOError(.storageFull)
            }
            let file = blobsDir.appending(path: id).appendingPathExtension("bmk")
            try sealed.write(to: file, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
            adjustTrackedBytes(delta: nextSize)
            return ref
        }
    }

    func readBookmark(_ ref: String) throws -> Data {
        try lock.withLock {
            guard let id = Self.refID(ref, prefix: "bmk:") else {
                throw AttachmentFileIOError(.sourceMissing)
            }
            if ephemeral {
                guard let data = memBookmarks[ref] else { throw AttachmentFileIOError(.sourceMissing) }
                return data
            }
            let file = blobsDir.appending(path: id).appendingPathExtension("bmk")
            let sealed: Data
            do { sealed = try Data(contentsOf: file) }
            catch where isMissingFileError(error) { throw AttachmentFileIOError(.sourceMissing) }
            guard let key = try storedKey() else {
                throw AttachmentFileIOError(.corruptStore)
            }
            return try AES.GCM.open(
                AES.GCM.SealedBox(combined: sealed),
                using: key,
                authenticating: Self.bookmarkAAD(ref: ref)
            )
        }
    }

    /// Refreshes a stale bookmark in place under the same `"bmk:<id>"` handle.
    func updateBookmark(_ ref: String, bookmark: Data) throws {
        try lock.withLock {
            guard let id = Self.refID(ref, prefix: "bmk:") else { return }
            if ephemeral {
                if memBookmarks[ref] != nil { memBookmarks[ref] = bookmark }
                return
            }
            let file = blobsDir.appending(path: id).appendingPathExtension("bmk")
            guard FileManager.default.fileExists(atPath: file.path) else { return }
            let sealed = try seal(bookmark, authenticating: Self.bookmarkAAD(ref: ref))
            let replacing = Self.fileSize(file)
            let nextSize = Int64(sealed.count)
            guard trackedDiskBytes() + inFlightBlobBytes - replacing + nextSize <= limit else {
                throw AttachmentFileIOError(.storageFull)
            }
            try sealed.write(to: file, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
            adjustTrackedBytes(delta: nextSize - replacing)
        }
    }

    // MARK: - Record Framing & AAD

    private static func encodeRecord(key: String, payload: Data) -> Data {
        let keyBytes = Data(key.utf8)
        var out = Data()
        out.reserveCapacity(4 + keyBytes.count + payload.count)
        var lenBE = UInt32(keyBytes.count).bigEndian
        withUnsafeBytes(of: &lenBE) { out.append(contentsOf: $0) }
        out.append(keyBytes)
        out.append(payload)
        return out
    }

    private static func decodeRecord(_ plain: Data) -> (key: String, payload: Data)? {
        guard plain.count >= 4 else { return nil }
        let len = plain.prefix(4).withUnsafeBytes { raw in
            UInt32(bigEndian: raw.load(as: UInt32.self))
        }
        let end = 4 + Int(len)
        guard end <= plain.count else { return nil }
        guard let key = String(data: plain[4..<end], encoding: .utf8), !key.isEmpty else { return nil }
        return (key, Data(plain[end...]))
    }

    private static func recordAAD(bucket: PBDraftStorageBucket) -> Data {
        Data("rec:\(bucket.rawValue)".utf8)
    }

    private static func bookmarkAAD(ref: String) -> Data {
        Data("bmk:\(ref)".utf8)
    }
}
