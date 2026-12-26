// Streaming chunked AES-256-GCM blob codec (`RABLOB1`) for `PendingStore`.
import CryptoKit
import Foundation
import RACore

extension PendingStore {
    private static let blobMagic = Data("RABLOB1\0".utf8)
    private static let blobHeaderSize = 20 // 8 magic + 8 plainSize + 4 chunkSize
    private static let blobChunkSize = 256 * 1024
    private static let gcmOverhead = 28 // 12-byte nonce + 16-byte tag

    /// Stores raw or prepared image/thumbnail bytes as a chunked AES-256-GCM blob and returns `"blob:<id>"`.
    /// Releases `lock` during disk encryption/fsync so FIFO draft/outbox operations never block.
    func storeBlob(_ data: Data, prefix: String = "b", expectedEpoch: Int? = nil) throws -> String {
        try writeEncryptedBlob(
            prefix: prefix,
            expectedEpoch: expectedEpoch,
            totalPlain: Int64(data.count),
            ephemeralData: { data }
        ) { chunkSize, writeChunk in
            var offset = 0
            var chunkIdx = 0
            while offset < data.count {
                let end = min(offset + chunkSize, data.count)
                try autoreleasepool {
                    try writeChunk(data[offset..<end], chunkIdx)
                }
                offset = end
                chunkIdx += 1
            }
        }
    }

    /// Streams a file (e.g. a picked photo-library video) into a chunked AES-256-GCM blob without loading it into RAM.
    /// Releases `lock` during streaming encryption/fsync and re-checks epoch + quota atomically before renaming.
    func storeBlob(from sourceURL: URL, prefix: String = "vid", expectedEpoch: Int? = nil) throws -> String {
        let srcHandle = try FileHandle(forReadingFrom: sourceURL)
        defer { try? srcHandle.close() }
        let totalPlain = Int64(try srcHandle.seekToEnd())
        try srcHandle.seek(toOffset: 0)

        return try writeEncryptedBlob(
            prefix: prefix,
            expectedEpoch: expectedEpoch,
            totalPlain: totalPlain,
            ephemeralData: {
                let data = try srcHandle.readToEnd() ?? Data()
                guard Int64(data.count) == totalPlain else {
                    throw AttachmentFileIOError(.sourceChanged)
                }
                return data
            }
        ) { chunkSize, writeChunk in
            var writtenPlain: Int64 = 0
            var chunkIdx = 0
            while writtenPlain < totalPlain {
                let remaining = totalPlain - writtenPlain
                let toRead = Int(min(Int64(chunkSize), remaining))
                try autoreleasepool {
                    guard let plain = try srcHandle.read(upToCount: toRead), !plain.isEmpty else {
                        throw AttachmentFileIOError(.sourceChanged)
                    }
                    try writeChunk(plain, chunkIdx)
                    writtenPlain += Int64(plain.count)
                }
                chunkIdx += 1
            }
            if let extra = try srcHandle.read(upToCount: 1), !extra.isEmpty {
                throw AttachmentFileIOError(.sourceChanged)
            }
            #if DEBUG
            onBlobStreamingWriteForTesting?()
            #endif
        }
    }

    private func writeEncryptedBlob(
        prefix: String,
        expectedEpoch: Int?,
        totalPlain: Int64,
        ephemeralData: () throws -> Data,
        writeChunks: (_ chunkSize: Int, _ writeChunk: (Data, Int) throws -> Void) throws -> Void
    ) throws -> String {
        let id = "\(prefix)-\(newRequestId())"
        let ref = "blob:\(id)"
        if ephemeral {
            let data = try ephemeralData()
            return try lock.withLock {
                if let expectedEpoch, expectedEpoch != epoch { throw AttachmentFileIOError(.other) }
                guard used + totalPlain <= limit else {
                    throw AttachmentFileIOError(.storageFull)
                }
                memBlobs[ref] = data
                return ref
            }
        }

        let chunkSize = Self.blobChunkSize
        let chunkCount = totalPlain == 0 ? 0 : Int((totalPlain + Int64(chunkSize) - 1) / Int64(chunkSize))
        let estimatedBytes = Int64(Self.blobHeaderSize) + totalPlain + Int64(chunkCount) * Int64(Self.gcmOverhead)
        let target = blobURL(id: id)
        let tmpName = ".\(id).blob.tmp"
        let tmp = blobsDir.appending(path: tmpName)

        let (key, startEpoch): (SymmetricKey, Int) = try lock.withLock {
            if let expectedEpoch, expectedEpoch != epoch { throw AttachmentFileIOError(.other) }
            let k = try self.key()
            let currentUsed = trackedDiskBytes()
            guard currentUsed + inFlightBlobBytes + estimatedBytes <= limit else {
                throw AttachmentFileIOError(.storageFull)
            }
            try ensureDir(blobsDir)
            inFlightTmpNames.insert(tmpName)
            inFlightBlobBytes += estimatedBytes
            return (k, epoch)
        }

        var committed = false
        var releasedReservation = false
        defer {
            if !committed {
                try? FileManager.default.removeItem(at: tmp)
                if !releasedReservation {
                    lock.withLock {
                        _ = inFlightTmpNames.remove(tmpName)
                        inFlightBlobBytes = max(0, inFlightBlobBytes - estimatedBytes)
                    }
                }
            }
        }

        FileManager.default.createFile(
            atPath: tmp.path,
            contents: nil,
            attributes: [.protectionKey: FileProtectionType.completeUntilFirstUserAuthentication]
        )
        do {
            let dstHandle = try FileHandle(forWritingTo: tmp)
            defer { try? dstHandle.close() }
            var header = Data()
            header.reserveCapacity(Self.blobHeaderSize)
            header.append(Self.blobMagic)
            var sizeBE = UInt64(totalPlain).bigEndian
            withUnsafeBytes(of: &sizeBE) { header.append(contentsOf: $0) }
            var chunkBE = UInt32(chunkSize).bigEndian
            withUnsafeBytes(of: &chunkBE) { header.append(contentsOf: $0) }
            try dstHandle.write(contentsOf: header)

            try writeChunks(chunkSize) { plain, chunkIdx in
                guard let combined = try AES.GCM.seal(
                    plain,
                    using: key,
                    authenticating: Self.blobAAD(ref: ref, plainSize: totalPlain, chunkIndex: chunkIdx)
                ).combined else {
                    throw AttachmentFileIOError(.other)
                }
                try dstHandle.write(contentsOf: combined)
            }
            try dstHandle.synchronize()
        }

        try lock.withLock {
            inFlightTmpNames.remove(tmpName)
            inFlightBlobBytes = max(0, inFlightBlobBytes - estimatedBytes)
            releasedReservation = true
            guard epoch == startEpoch else {
                try? FileManager.default.removeItem(at: tmp)
                throw AttachmentFileIOError(.other)
            }
            let actualBytes = Self.fileSize(tmp)
            guard trackedDiskBytes() + actualBytes <= limit else {
                try? FileManager.default.removeItem(at: tmp)
                throw AttachmentFileIOError(.storageFull)
            }
            try FileManager.default.moveItem(at: tmp, to: target)
            adjustTrackedBytes(delta: actualBytes)
            committed = true
        }
        return ref
    }

    /// Reads and decrypts a full `"blob:<id>"` (for `AttachmentPrepareImageEffect`, thumbnails, and viewer).
    /// When `maxBytes > 0`, rejects blobs larger than `maxBytes` before allocating or decrypting chunks.
    /// Releases `lock` during streaming decryption.
    func readBlob(_ ref: String, maxBytes: Int64 = 0, expectedEpoch: Int? = nil) throws -> Data {
        guard let id = Self.refID(ref, prefix: "blob:") else {
            throw AttachmentFileIOError(.sourceMissing)
        }
        if ephemeral {
            return try lock.withLock {
                if let expectedEpoch, expectedEpoch != epoch { throw AttachmentFileIOError(.sourceMissing) }
                guard let data = memBlobs[ref] else { throw AttachmentFileIOError(.sourceMissing) }
                if maxBytes > 0 && Int64(data.count) > maxBytes { throw AttachmentFileIOError(.fileTooLarge) }
                return data
            }
        }
        let (handle, key, startEpoch): (FileHandle, SymmetricKey, Int) = try lock.withLock {
            if let expectedEpoch, expectedEpoch != epoch { throw AttachmentFileIOError(.sourceMissing) }
            let file = blobURL(id: id)
            guard FileManager.default.fileExists(atPath: file.path) else {
                throw AttachmentFileIOError(.sourceMissing)
            }
            guard let key = try storedKey() else {
                throw AttachmentFileIOError(.corruptStore)
            }
            return (try FileHandle(forReadingFrom: file), key, epoch)
        }
        defer { try? handle.close() }
        let fileSize = Int64(try handle.seekToEnd())
        try handle.seek(toOffset: 0)
        let (plainSize, chunkSize) = try Self.readBlobHeader(handle, fileSize: fileSize, maxPlainBytes: limit)
        if maxBytes > 0 && plainSize > maxBytes {
            throw AttachmentFileIOError(.fileTooLarge)
        }
        if plainSize == 0 {
            try lock.withLock { if epoch != startEpoch { throw AttachmentFileIOError(.sourceMissing) } }
            return Data()
        }
        var out = Data()
        out.reserveCapacity(Int(plainSize))
        let totalChunks = Int(((plainSize - 1) / Int64(chunkSize)) + 1)
        for idx in 0..<totalChunks {
            let plainLen = idx == totalChunks - 1
                ? Int(plainSize - Int64(idx) * Int64(chunkSize))
                : chunkSize
            let sealedLen = plainLen + Self.gcmOverhead
            let chunk = try autoreleasepool {
                guard let sealed = try handle.read(upToCount: sealedLen), sealed.count == sealedLen else {
                    throw AttachmentFileIOError(.corruptStore)
                }
                return try AES.GCM.open(
                    AES.GCM.SealedBox(combined: sealed),
                    using: key,
                    authenticating: Self.blobAAD(ref: ref, plainSize: plainSize, chunkIndex: idx)
                )
            }
            out.append(chunk)
        }
        try lock.withLock { if epoch != startEpoch { throw AttachmentFileIOError(.sourceMissing) } }
        return out
    }

    /// Streams an exact `[offset, offset + length)` slice from `"blob:<id>"` without decoding the whole file.
    /// Releases `lock` during chunk I/O and decryption.
    func readBlobChunk(_ ref: String, offset: Int64, length: Int, expectedSizeBytes: Int64, expectedEpoch: Int? = nil) throws -> Data {
        guard let id = Self.refID(ref, prefix: "blob:") else {
            throw AttachmentFileIOError(.sourceMissing)
        }
        guard offset >= 0, length >= 0, expectedSizeBytes >= 0, offset + Int64(length) <= expectedSizeBytes else {
            throw AttachmentFileIOError(.sourceChanged)
        }
        if ephemeral {
            return try lock.withLock {
                if let expectedEpoch, expectedEpoch != epoch { throw AttachmentFileIOError(.sourceMissing) }
                guard let data = memBlobs[ref] else { throw AttachmentFileIOError(.sourceMissing) }
                guard Int64(data.count) == expectedSizeBytes else { throw AttachmentFileIOError(.sourceChanged) }
                if length == 0 { return Data() }
                return Data(data[Int(offset)..<Int(offset + Int64(length))])
            }
        }
        let (handle, key, startEpoch): (FileHandle, SymmetricKey, Int) = try lock.withLock {
            if let expectedEpoch, expectedEpoch != epoch { throw AttachmentFileIOError(.sourceMissing) }
            let file = blobURL(id: id)
            guard FileManager.default.fileExists(atPath: file.path) else {
                throw AttachmentFileIOError(.sourceMissing)
            }
            guard let key = try storedKey() else {
                throw AttachmentFileIOError(.corruptStore)
            }
            return (try FileHandle(forReadingFrom: file), key, epoch)
        }
        defer { try? handle.close() }
        let fileSize = Int64(try handle.seekToEnd())
        try handle.seek(toOffset: 0)
        let (plainSize, chunkSize) = try Self.readBlobHeader(handle, fileSize: fileSize, maxPlainBytes: limit)
        guard plainSize == expectedSizeBytes else {
            throw AttachmentFileIOError(.sourceChanged)
        }
        if length == 0 {
            try lock.withLock { if epoch != startEpoch { throw AttachmentFileIOError(.sourceMissing) } }
            return Data()
        }

        let totalChunks = Int(((plainSize - 1) / Int64(chunkSize)) + 1)
        let firstChunk = Int(offset / Int64(chunkSize))
        let lastChunk = Int((offset + Int64(length) - 1) / Int64(chunkSize))
        let sealedStride = Int64(chunkSize) + Int64(Self.gcmOverhead)

        var out = Data()
        out.reserveCapacity(length)
        for idx in firstChunk...lastChunk {
            let chunkStart = Int64(idx) * Int64(chunkSize)
            let plainLen = idx == totalChunks - 1 ? Int(plainSize - chunkStart) : chunkSize
            let sealedLen = plainLen + Self.gcmOverhead
            let fileOffset = UInt64(Int64(Self.blobHeaderSize) + Int64(idx) * sealedStride)
            let slice = try autoreleasepool {
                try handle.seek(toOffset: fileOffset)
                guard let sealed = try handle.read(upToCount: sealedLen), sealed.count == sealedLen else {
                    throw AttachmentFileIOError(.corruptStore)
                }
                let plain = try AES.GCM.open(
                    AES.GCM.SealedBox(combined: sealed),
                    using: key,
                    authenticating: Self.blobAAD(ref: ref, plainSize: plainSize, chunkIndex: idx)
                )
                let lo = max(0, Int(offset - chunkStart))
                let hi = min(plainLen, Int(offset + Int64(length) - chunkStart))
                return plain[lo..<hi]
            }
            out.append(slice)
        }
        try lock.withLock { if epoch != startEpoch { throw AttachmentFileIOError(.sourceMissing) } }
        return out
    }

    /// Streams `"blob:<id>"` to compute exact byte size and SHA-256 without loading the entire blob into memory.
    /// Releases `lock` during streaming decryption and hashing.
    func hashBlob(_ ref: String, maxBytes: Int64, expectedEpoch: Int? = nil) throws -> (sizeBytes: Int64, sha256: Data) {
        guard let id = Self.refID(ref, prefix: "blob:") else {
            throw AttachmentFileIOError(.sourceMissing)
        }
        if ephemeral {
            return try lock.withLock {
                if let expectedEpoch, expectedEpoch != epoch { throw AttachmentFileIOError(.sourceMissing) }
                guard let data = memBlobs[ref] else { throw AttachmentFileIOError(.sourceMissing) }
                if maxBytes > 0 && Int64(data.count) > maxBytes { throw AttachmentFileIOError(.fileTooLarge) }
                return (Int64(data.count), Data(SHA256.hash(data: data)))
            }
        }
        let (handle, key, startEpoch): (FileHandle, SymmetricKey, Int) = try lock.withLock {
            if let expectedEpoch, expectedEpoch != epoch { throw AttachmentFileIOError(.sourceMissing) }
            let file = blobURL(id: id)
            guard FileManager.default.fileExists(atPath: file.path) else {
                throw AttachmentFileIOError(.sourceMissing)
            }
            guard let key = try storedKey() else {
                throw AttachmentFileIOError(.corruptStore)
            }
            return (try FileHandle(forReadingFrom: file), key, epoch)
        }
        defer { try? handle.close() }
        let fileSize = Int64(try handle.seekToEnd())
        try handle.seek(toOffset: 0)
        let (plainSize, chunkSize) = try Self.readBlobHeader(handle, fileSize: fileSize, maxPlainBytes: limit)
        if maxBytes > 0 && plainSize > maxBytes { throw AttachmentFileIOError(.fileTooLarge) }
        var hasher = SHA256()
        let totalChunks = plainSize == 0 ? 0 : Int(((plainSize - 1) / Int64(chunkSize)) + 1)
        for idx in 0..<totalChunks {
            let plainLen = idx == totalChunks - 1
                ? Int(plainSize - Int64(idx) * Int64(chunkSize))
                : chunkSize
            let sealedLen = plainLen + Self.gcmOverhead
            try autoreleasepool {
                guard let sealed = try handle.read(upToCount: sealedLen), sealed.count == sealedLen else {
                    throw AttachmentFileIOError(.corruptStore)
                }
                let plain = try AES.GCM.open(
                    AES.GCM.SealedBox(combined: sealed),
                    using: key,
                    authenticating: Self.blobAAD(ref: ref, plainSize: plainSize, chunkIndex: idx)
                )
                hasher.update(data: plain)
            }
        }
        try lock.withLock { if epoch != startEpoch { throw AttachmentFileIOError(.sourceMissing) } }
        return (plainSize, Data(hasher.finalize()))
    }

    private static func readBlobHeader(_ handle: FileHandle, fileSize: Int64, maxPlainBytes: Int64) throws -> (plainSize: Int64, chunkSize: Int) {
        guard fileSize >= Int64(blobHeaderSize),
              let header = try handle.read(upToCount: blobHeaderSize),
              header.count == blobHeaderSize,
              header.prefix(8) == blobMagic
        else {
            throw AttachmentFileIOError(.corruptStore)
        }
        let plainSizeU64 = header[8..<16].withUnsafeBytes { UInt64(bigEndian: $0.loadUnaligned(as: UInt64.self)) }
        let chunkSizeU32 = header[16..<20].withUnsafeBytes { UInt32(bigEndian: $0.loadUnaligned(as: UInt32.self)) }
        let bodyBytes = fileSize - Int64(blobHeaderSize)
        let bound = max(Int64(0), min(maxPlainBytes, bodyBytes))
        guard chunkSizeU32 > 0,
              chunkSizeU32 <= UInt32(blobChunkSize * 4),
              plainSizeU64 <= UInt64(bound)
        else {
            throw AttachmentFileIOError(.corruptStore)
        }
        let plainSize = Int64(plainSizeU64)
        let chunkSize = Int(chunkSizeU32)
        let chunkCount: Int64 = plainSize == 0 ? 0 : ((plainSize - 1) / Int64(chunkSize)) + 1
        let (overhead, ov1) = chunkCount.multipliedReportingOverflow(by: Int64(gcmOverhead))
        let (expectedBody, ov2) = plainSize.addingReportingOverflow(overhead)
        guard !ov1, !ov2, expectedBody == bodyBytes else {
            throw AttachmentFileIOError(.corruptStore)
        }
        return (plainSize, chunkSize)
    }

    private static func blobAAD(ref: String, plainSize: Int64, chunkIndex: Int) -> Data {
        Data("\(ref):\(plainSize):\(chunkIndex)".utf8)
    }
}
