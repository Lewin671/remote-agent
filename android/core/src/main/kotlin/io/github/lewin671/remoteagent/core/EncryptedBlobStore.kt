package io.github.lewin671.remoteagent.core

import io.github.lewin671.remoteagent.core.proto.AttachmentIOErrorKind
import io.github.lewin671.remoteagent.core.proto.DraftStorageBucket
import java.io.EOFException
import java.io.File
import java.io.FileNotFoundException
import java.io.RandomAccessFile
import java.nio.ByteBuffer
import java.security.GeneralSecurityException
import java.util.UUID
import java.util.concurrent.atomic.AtomicLong
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec
import kotlinx.coroutines.CancellationException

private const val DRAFTS_DIR_NAME = "drafts"
private const val OUTBOX_DIR_NAME = "outbox"
private const val BLOBS_DIR_NAME = "blobs"
private const val KEY_FILE_NAME = "key.bin"
internal const val RECORD_SUFFIX = ".rec"
internal const val CORRUPT_KEY_PREFIX = "__corrupt__:"

private val BLOB_MAGIC = byteArrayOf('R'.code.toByte(), 'A'.code.toByte(), 'B'.code.toByte(), '1'.code.toByte())
private const val BLOB_HEADER_BYTES = 16
private const val BLOB_CHUNK_PLAIN_BYTES = 256 * 1024
private const val GCM_IV_BYTES = 12
private const val GCM_TAG_BYTES = 16
private const val GCM_TAG_BITS = 128

private val KNOWN_ROOT_CHILDREN = setOf(DRAFTS_DIR_NAME, OUTBOX_DIR_NAME, BLOBS_DIR_NAME, KEY_FILE_NAME)

/**
 * Encrypted on-disk storage for draft/outbox records and chunked AES-256-GCM blobs.
 * Guarantees atomic writes, quota checks, O(1) range reads, and synchronized key/clear epochs.
 */
internal class EncryptedBlobStore(
    val rootDir: File,
    private val keyProvider: AttachmentStorageKeyProvider,
    private val draftLimitBytes: Long,
    private val classifyIoError: (Throwable) -> AttachmentIOErrorKind,
) {
    private val clearEpoch = AtomicLong(0L)
    private val blobKeyLock = Any()

    fun currentClearEpoch(): Long = clearEpoch.get()

    fun bumpClearEpoch(): Long = synchronized(blobKeyLock) { clearEpoch.incrementAndGet() }

    fun usedBytes(): Long = if (rootDir.exists()) ImageDiskPolicy.bytes(rootDir) else 0L

    fun cleanUnknownRootChildren() {
        if (!rootDir.exists()) return
        // Drop legacy pre-3C-1 directories/files outside our known v2 layout without migrating.
        for (child in rootDir.listFiles().orEmpty()) {
            if (child.name !in KNOWN_ROOT_CHILDREN) {
                runCatching { child.deleteRecursively() }
            }
        }
    }

    fun clearAllOnDisk(wipeKey: Boolean) {
        synchronized(blobKeyLock) {
            clearEpoch.incrementAndGet()
            runCatching {
                if (rootDir.exists()) {
                    for (child in rootDir.listFiles().orEmpty()) {
                        if (wipeKey || child.name != KEY_FILE_NAME) {
                            child.deleteRecursively()
                        }
                    }
                }
            }
            if (wipeKey) {
                runCatching { keyProvider.clearKey() }
            }
        }
    }

    // --- Chunked AES-256-GCM Blob Store (O(1) range reads, zero plaintext on disk) ---

    /** Encrypts [plain] in 256 KiB AES-GCM chunks, writes atomically under `blobs/`, and returns its opaque ref. */
    fun writeEncryptedBlob(suffix: String, plain: ByteArray, expectedClearEpoch: Long? = null): String {
        val safeSuffix = suffix.filter { it.isLetterOrDigit() || it == '.' || it == '-' || it == '_' }
        val fileName = UUID.randomUUID().toString().replace("-", "") + safeSuffix
        return synchronized(blobKeyLock) {
            if (expectedClearEpoch != null && clearEpoch.get() != expectedClearEpoch) {
                throw CancellationException("attachment store cleared during write")
            }
            val target = File(blobsDir().apply { mkdirs() }, fileName)
            val key = keyProvider.ensureKey()
            try {
                val totalSize = plain.size.toLong()
                val chunkCount = if (plain.isEmpty()) 0 else (plain.size + BLOB_CHUNK_PLAIN_BYTES - 1) / BLOB_CHUNK_PLAIN_BYTES
                val estimatedSize = BLOB_HEADER_BYTES.toLong() + totalSize + chunkCount.toLong() * (GCM_IV_BYTES + GCM_TAG_BYTES)
                requireRoomForWrite(target, estimatedSize)
                writeFileAtomic(target) { rawOut ->
                    rawOut.buffered().use { out ->
                        val header = ByteBuffer.allocate(BLOB_HEADER_BYTES)
                            .put(BLOB_MAGIC)
                            .putLong(totalSize)
                            .putInt(BLOB_CHUNK_PLAIN_BYTES)
                            .array()
                        out.write(header)
                        val keySpec = SecretKeySpec(key, "AES")
                        var chunkIdx = 0
                        var pos = 0
                        while (pos < plain.size) {
                            val len = minOf(BLOB_CHUNK_PLAIN_BYTES, plain.size - pos)
                            val iv = randomBytes(GCM_IV_BYTES)
                            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
                            cipher.init(Cipher.ENCRYPT_MODE, keySpec, GCMParameterSpec(GCM_TAG_BITS, iv))
                            cipher.updateAAD(blobChunkAad(totalSize, chunkIdx))
                            val sealed = cipher.doFinal(plain, pos, len)
                            out.write(iv)
                            out.write(sealed)
                            pos += len
                            chunkIdx++
                        }
                        out.flush()
                    }
                }
                LOCAL_BLOB_REF_PREFIX + fileName
            } finally {
                key.fill(0)
            }
        }
    }

    /** Reads the entire decrypted bytes of a local blob (for thumbnail or image viewer display). */
    fun readEncryptedBlobFull(blobRef: String): ByteArray? {
        val f = blobFile(blobRef) ?: return null
        if (!f.isFile) return null
        val key = runCatching { keyProvider.loadExistingKey() }.getOrNull() ?: return null
        return try {
            RandomAccessFile(f, "r").use { raf ->
                val (totalSize, chunkSize) = readBlobHeader(raf) ?: return null
                if (totalSize == 0L) return ByteArray(0)
                if (totalSize > Int.MAX_VALUE) return null
                readBlobRangeFromRaf(raf, key, totalSize, chunkSize, 0L, totalSize.toInt())
            }
        } catch (_: Throwable) {
            null
        } finally {
            key.fill(0)
        }
    }

    /** Streams only the encrypted chunks overlapping `[offset, offset + length)` without reading the whole blob. */
    fun readBlobRange(
        blobRef: String,
        offset: Long,
        length: Int,
        expectedSizeBytes: Long,
    ): ReadChunkOutcome {
        val f = blobFile(blobRef)
            ?: return ReadChunkOutcome(false, errorKind = AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING, errorDetail = "invalid_blob_ref")
        if (!f.isFile) {
            return ReadChunkOutcome(false, errorKind = AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING, errorDetail = "blob_missing")
        }
        val key = try {
            keyProvider.loadExistingKey()
                ?: return ReadChunkOutcome(false, errorKind = AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_CORRUPT_STORE, errorDetail = "missing_storage_key")
        } catch (t: Throwable) {
            return ReadChunkOutcome(false, errorKind = classifyIoError(t), errorDetail = t.message.orEmpty())
        }
        return try {
            RandomAccessFile(f, "r").use { raf ->
                val (totalSize, chunkSize) = readBlobHeader(raf)
                    ?: return ReadChunkOutcome(false, errorKind = AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_CORRUPT_STORE, errorDetail = "corrupt_blob_header")
                if (expectedSizeBytes >= 0L && totalSize != expectedSizeBytes) {
                    return ReadChunkOutcome(false, errorKind = AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_CHANGED, errorDetail = "blob_size_mismatch")
                }
                if (offset < 0L || length < 0 || offset + length > totalSize) {
                    return ReadChunkOutcome(false, errorKind = AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_CHANGED, errorDetail = "range_out_of_bounds")
                }
                if (length == 0) {
                    return ReadChunkOutcome(true, ByteArray(0))
                }
                val slice = readBlobRangeFromRaf(raf, key, totalSize, chunkSize, offset, length)
                ReadChunkOutcome(true, slice)
            }
        } catch (e: FileNotFoundException) {
            ReadChunkOutcome(false, errorKind = AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING, errorDetail = e.message.orEmpty())
        } catch (e: GeneralSecurityException) {
            ReadChunkOutcome(false, errorKind = AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_CORRUPT_STORE, errorDetail = e.message.orEmpty())
        } catch (e: EOFException) {
            ReadChunkOutcome(false, errorKind = AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_CORRUPT_STORE, errorDetail = e.message.orEmpty())
        } catch (t: Throwable) {
            ReadChunkOutcome(false, errorKind = classifyIoError(t), errorDetail = t.message.orEmpty())
        } finally {
            key.fill(0)
        }
    }

    private fun readBlobHeader(raf: RandomAccessFile): Pair<Long, Int>? {
        if (raf.length() < BLOB_HEADER_BYTES) return null
        val hdr = ByteArray(BLOB_HEADER_BYTES)
        raf.seek(0L)
        raf.readFully(hdr)
        if (!hdr.copyOfRange(0, 4).contentEquals(BLOB_MAGIC)) return null
        val buf = ByteBuffer.wrap(hdr, 4, 12)
        val totalSize = buf.long
        val chunkSize = buf.int
        if (totalSize < 0L || chunkSize <= 0) return null
        return totalSize to chunkSize
    }

    private fun readBlobRangeFromRaf(
        raf: RandomAccessFile,
        key: ByteArray,
        totalSize: Long,
        chunkSize: Int,
        offset: Long,
        length: Int,
    ): ByteArray {
        val out = ByteArray(length)
        val keySpec = SecretKeySpec(key, "AES")
        val fullFrameBytes = (GCM_IV_BYTES + chunkSize + GCM_TAG_BYTES).toLong()
        val firstChunk = (offset / chunkSize).toInt()
        val lastChunk = ((offset + length - 1L) / chunkSize).toInt()
        val totalChunks = ((totalSize + chunkSize - 1L) / chunkSize).toInt()
        var outPos = 0
        for (chunkIdx in firstChunk..lastChunk) {
            val chunkPlainStart = chunkIdx.toLong() * chunkSize
            val chunkPlainLen = if (chunkIdx == totalChunks - 1) {
                (totalSize - chunkPlainStart).toInt()
            } else {
                chunkSize
            }
            val frameOffset = BLOB_HEADER_BYTES.toLong() + chunkIdx.toLong() * fullFrameBytes
            val iv = ByteArray(GCM_IV_BYTES)
            val cipherBuf = ByteArray(chunkPlainLen + GCM_TAG_BYTES)
            raf.seek(frameOffset)
            raf.readFully(iv)
            raf.readFully(cipherBuf)
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.DECRYPT_MODE, keySpec, GCMParameterSpec(GCM_TAG_BITS, iv))
            cipher.updateAAD(blobChunkAad(totalSize, chunkIdx))
            val plain = cipher.doFinal(cipherBuf)
            val copyStart = (maxOf(offset, chunkPlainStart) - chunkPlainStart).toInt()
            val copyEnd = (minOf(offset + length, chunkPlainStart + plain.size) - chunkPlainStart).toInt()
            val copyLen = copyEnd - copyStart
            System.arraycopy(plain, copyStart, out, outPos, copyLen)
            outPos += copyLen
        }
        return out
    }

    private fun blobChunkAad(totalSize: Long, chunkIndex: Int): ByteArray =
        ByteBuffer.allocate(16)
            .put(BLOB_MAGIC)
            .putLong(totalSize)
            .putInt(chunkIndex)
            .array()

    // --- Encrypted Record Framing ---

    fun sealRecord(recordKey: String, data: ByteArray, key: ByteArray, bucket: DraftStorageBucket): ByteArray {
        val keyBytes = recordKey.toByteArray(Charsets.UTF_8)
        val plain = ByteBuffer.allocate(4 + keyBytes.size + data.size)
            .putInt(keyBytes.size)
            .put(keyBytes)
            .put(data)
            .array()
        val iv = randomBytes(GCM_IV_BYTES)
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, SecretKeySpec(key, "AES"), GCMParameterSpec(GCM_TAG_BITS, iv))
        cipher.updateAAD(recordAad(bucket))
        val sealed = cipher.doFinal(plain)
        return ByteArray(GCM_IV_BYTES + sealed.size).also {
            System.arraycopy(iv, 0, it, 0, GCM_IV_BYTES)
            System.arraycopy(sealed, 0, it, GCM_IV_BYTES, sealed.size)
        }
    }

    fun openRecord(raw: ByteArray, key: ByteArray, bucket: DraftStorageBucket): Pair<String, ByteArray> {
        require(raw.size >= GCM_IV_BYTES + GCM_TAG_BYTES + 4) { "record_too_short" }
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.DECRYPT_MODE, SecretKeySpec(key, "AES"), GCMParameterSpec(GCM_TAG_BITS, raw, 0, GCM_IV_BYTES))
        cipher.updateAAD(recordAad(bucket))
        val plain = cipher.doFinal(raw, GCM_IV_BYTES, raw.size - GCM_IV_BYTES)
        require(plain.size >= 4) { "record_missing_key_len" }
        val keyLen = ByteBuffer.wrap(plain, 0, 4).int
        require(keyLen in 1..(plain.size - 4)) { "record_invalid_key_len" }
        val recordKey = String(plain, 4, keyLen, Charsets.UTF_8)
        val payload = plain.copyOfRange(4 + keyLen, plain.size)
        return recordKey to payload
    }

    private fun recordAad(bucket: DraftStorageBucket): ByteArray =
        "RAR1:${bucket.number}".toByteArray(Charsets.UTF_8)

    // --- Path & Atomic Quota Writes ---

    fun bucketDir(bucket: DraftStorageBucket): File = when (bucket) {
        DraftStorageBucket.DRAFT_STORAGE_BUCKET_DRAFT -> File(rootDir, DRAFTS_DIR_NAME)
        DraftStorageBucket.DRAFT_STORAGE_BUCKET_OUTBOX -> File(rootDir, OUTBOX_DIR_NAME)
        else -> File(rootDir, "unknown")
    }

    fun blobsDir(): File = File(rootDir, BLOBS_DIR_NAME)

    fun recordFile(bucket: DraftStorageBucket, key: String): File {
        val dir = bucketDir(bucket)
        if (key.startsWith(CORRUPT_KEY_PREFIX)) {
            val rawName = key.removePrefix(CORRUPT_KEY_PREFIX)
            // Guard against path traversal in corrupt filename tokens.
            val safe = File(rawName).name
            return File(dir, safe)
        }
        val hash = sha256(key.toByteArray(Charsets.UTF_8)).hex().take(32)
        return File(dir, hash + RECORD_SUFFIX)
    }

    fun blobFile(blobRef: String): File? {
        if (!blobRef.startsWith(LOCAL_BLOB_REF_PREFIX)) return null
        val name = blobRef.removePrefix(LOCAL_BLOB_REF_PREFIX)
        if (name.isEmpty() || name.contains('/') || name.contains('\\') || name == "." || name == "..") return null
        return File(blobsDir(), name)
    }

    private fun requireRoomForWrite(replacing: File, incomingBytes: Long) {
        if (draftLimitBytes <= 0L) return
        val existingTotal = if (rootDir.exists()) ImageDiskPolicy.bytes(rootDir) else 0L
        val replacingLen = if (replacing.isFile) replacing.length() else 0L
        if (existingTotal - replacingLen + incomingBytes > draftLimitBytes) {
            throw AttachmentStorageFullException()
        }
    }

    fun writeFileAtomicWithQuota(target: File, bytes: ByteArray) {
        target.parentFile?.mkdirs()
        requireRoomForWrite(target, bytes.size.toLong())
        writeFileAtomic(target) { it.write(bytes) }
    }
}
