package io.github.lewin671.remoteagent.core

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.AttachmentHashFileEffect
import io.github.lewin671.remoteagent.core.proto.AttachmentHashFileResultEvent
import io.github.lewin671.remoteagent.core.proto.AttachmentIOErrorKind
import io.github.lewin671.remoteagent.core.proto.AttachmentItemKind
import io.github.lewin671.remoteagent.core.proto.AttachmentPrepareImageEffect
import io.github.lewin671.remoteagent.core.proto.AttachmentPrepareImageResultEvent
import io.github.lewin671.remoteagent.core.proto.AttachmentReadChunkEffect
import io.github.lewin671.remoteagent.core.proto.AttachmentReadChunkResultEvent
import io.github.lewin671.remoteagent.core.proto.AttachmentReleaseLocalEffect
import io.github.lewin671.remoteagent.core.proto.DraftScope
import io.github.lewin671.remoteagent.core.proto.DraftScopeKind
import io.github.lewin671.remoteagent.core.proto.DraftStorageBucket
import io.github.lewin671.remoteagent.core.proto.DraftStorageClearAllEffect
import io.github.lewin671.remoteagent.core.proto.DraftStorageDeleteEffect
import io.github.lewin671.remoteagent.core.proto.DraftStorageEntry
import io.github.lewin671.remoteagent.core.proto.DraftStorageListEffect
import io.github.lewin671.remoteagent.core.proto.DraftStorageListedEvent
import io.github.lewin671.remoteagent.core.proto.DraftStorageReadEffect
import io.github.lewin671.remoteagent.core.proto.DraftStorageReadResultEvent
import io.github.lewin671.remoteagent.core.proto.DraftStorageWriteEffect
import io.github.lewin671.remoteagent.core.proto.DraftStorageWriteResultEvent
import io.github.lewin671.remoteagent.proto.ImageFormat
import java.io.File
import java.io.FileNotFoundException
import java.io.IOException
import java.security.GeneralSecurityException
import java.util.concurrent.atomic.AtomicBoolean
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.launch

const val LOCAL_BLOB_REF_PREFIX = "blob:"

fun sessionDraftScope(sessionId: String): DraftScope =
    DraftScope.newBuilder()
        .setKind(DraftScopeKind.DRAFT_SCOPE_KIND_SESSION)
        .setId(sessionId)
        .build()

fun newSessionDraftScope(projectKey: String): DraftScope =
    DraftScope.newBuilder()
        .setKind(DraftScopeKind.DRAFT_SCOPE_KIND_NEW_SESSION)
        .setId(projectKey)
        .build()

fun draftScopeStorageKey(scope: DraftScope?): String {
    if (scope == null || scope.id.isEmpty()) return ""
    return when (scope.kind) {
        DraftScopeKind.DRAFT_SCOPE_KIND_SESSION -> "session:${scope.id}"
        DraftScopeKind.DRAFT_SCOPE_KIND_NEW_SESSION -> "new:${scope.id}"
        else -> ""
    }
}

class AttachmentStorageFullException : IOException()

/**
 * Thrown when persisted attachment key material exists (or Keystore itself failed transiently)
 * and cannot currently be read/unwrapped. Callers must preserve on-disk records/blobs and never
 * overwrite `key.bin` so the next startup can recover cleanly.
 */
class AttachmentKeyUnavailableException(message: String, cause: Throwable? = null) : IOException(message, cause)

/**
 * Provides the 32-byte AES-256 key used to seal persisted drafts, outbox records, and prepared
 * image/thumbnail blobs. On Android this is backed by Android KeyStore wrapping `key.bin`; in JVM
 * unit tests an in-memory key provider can be injected.
 */
interface AttachmentStorageKeyProvider {
    /**
     * Returns the existing key if present and openable, or `null` ONLY when no key exists yet.
     * Throws [AttachmentKeyUnavailableException] when Keystore/decryption fails transiently.
     */
    fun loadExistingKey(): ByteArray?

    /**
     * Returns an existing key or generates and persists a fresh 32-byte AES key when none exists.
     * Throws [AttachmentKeyUnavailableException] if existing key material cannot be read (never overwrites).
     */
    fun ensureKey(): ByteArray

    /** Deletes any persisted key material and zeroes in-memory copies. */
    fun clearKey()
}

/** Simple in-memory key provider for deterministic pure-JVM unit tests. */
class InMemoryAttachmentKeyProvider(initialKey: ByteArray? = null) : AttachmentStorageKeyProvider {
    @Volatile private var key: ByteArray? = initialKey?.copyOf()

    @Synchronized override fun loadExistingKey(): ByteArray? = key?.copyOf()

    @Synchronized override fun ensureKey(): ByteArray {
        key?.let { return it.copyOf() }
        val fresh = randomBytes(32)
        key = fresh
        return fresh.copyOf()
    }

    @Synchronized override fun clearKey() {
        key?.fill(0)
        key = null
    }
}

data class PreparedImageOutcome(
    val ok: Boolean,
    val preparedRef: String = "",
    val thumbRef: String = "",
    val format: ImageFormat = ImageFormat.IMAGE_FORMAT_UNSPECIFIED,
    val width: Int = 0,
    val height: Int = 0,
    val sizeBytes: Long = 0L,
    val sha256: ByteArray = ByteArray(0),
    val errorKind: AttachmentIOErrorKind = AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_UNSPECIFIED,
    val errorDetail: String = "",
    val isReadingSource: Boolean = false,
)

data class HashedFileOutcome(
    val ok: Boolean,
    val sizeBytes: Long = 0L,
    val sha256: ByteArray = ByteArray(0),
    val updatedSourceRef: String = "",
    val hasDuration: Boolean = false,
    val durationMs: Long = 0L,
    val errorKind: AttachmentIOErrorKind = AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_UNSPECIFIED,
    val errorDetail: String = "",
)

data class ReadChunkOutcome(
    val ok: Boolean,
    val data: ByteArray = ByteArray(0),
    val errorKind: AttachmentIOErrorKind = AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_UNSPECIFIED,
    val errorDetail: String = "",
)

/** Platform media & content-URI operations injected by `:app` (or test doubles in `:core:test`). */
interface AttachmentPlatformIo {
    fun prepareImage(
        eff: AttachmentPrepareImageEffect,
        storeBlob: (suffix: String, bytes: ByteArray) -> String,
    ): PreparedImageOutcome

    fun hashFile(eff: AttachmentHashFileEffect): HashedFileOutcome

    fun readFileChunk(eff: AttachmentReadChunkEffect): ReadChunkOutcome

    /** External local handles (e.g., Android persisted SAF URI permissions) included in orphan GC. */
    fun listExternalLocalRefs(): List<String> = emptyList()

    /** Releases one unreferenced external handle (e.g., revokes a persisted SAF URI grant). */
    fun releaseExternalRef(ref: String) {}

    /** Releases all external handles on full clear / logout. */
    fun releaseAllExternalRefs() {}

    /** Platform check for OS-level out-of-space errors (e.g., `ENOSPC`/`EDQUOT`). */
    fun isStorageFullError(t: Throwable): Boolean = false

    fun onLocalBlobDeleted(ref: String) {}

    fun onAllCleared() {}
}

/**
 * Pure-JVM platform storage & attachment I/O executor for Core-driven attachment uploads,
 * composer drafts, and outbox persistence (Step 3C-1).
 *
 * Strictly executes all 6 storage/release Effects (`DraftStorageList`, `DraftStorageRead`,
 * `DraftStorageWrite`, `DraftStorageDelete`, `DraftStorageClearAll`, `AttachmentReleaseLocal`)
 * through a single global FIFO queue so write barriers and local handle releases never reorder.
 * Media/chunk work (`PrepareImage`, `HashFile`, `ReadChunk`) runs off the storage FIFO queue and
 * always delivers exactly one result event with the original `op_id`.
 */
@OptIn(ExperimentalCoroutinesApi::class)
class AttachmentIoExecutor(
    val rootDir: File,
    private val keyProvider: AttachmentStorageKeyProvider,
    private val platformIo: AttachmentPlatformIo,
    draftLimitBytes: Long = ImageDiskPolicy.DRAFT_LIMIT,
    storageDispatcher: CoroutineDispatcher = Dispatchers.IO.limitedParallelism(1),
    workDispatcher: CoroutineDispatcher = Dispatchers.IO,
) {
    private val storageScope = CoroutineScope(SupervisorJob() + storageDispatcher)
    private val workScope = CoroutineScope(SupervisorJob() + workDispatcher)
    private val fifo = Channel<() -> Unit>(Channel.UNLIMITED)
    private val closed = AtomicBoolean(false)
    private val pendingBarriers = LinkedHashSet<CompletableDeferred<Unit>>()
    private var consumerExited = false
    private val blobStore = EncryptedBlobStore(
        rootDir = rootDir,
        keyProvider = keyProvider,
        draftLimitBytes = draftLimitBytes,
        classifyIoError = ::classifyIoError,
    )

    init {
        storageScope.launch {
            try {
                for (task in fifo) {
                    if (closed.get()) break
                    try {
                        task()
                    } catch (e: CancellationException) {
                        if (closed.get()) break
                    } catch (_: Throwable) {
                        // Isolate unexpected exceptions so the global FIFO queue never dies.
                    }
                }
            } finally {
                completePendingBarriers(markExited = true)
            }
        }
    }

    /** Wires all 9 Core attachment & draft storage Effect callbacks on [coreHost]. */
    fun attach(coreHost: CoreHost) {
        coreHost.onDraftStorageList = { eff ->
            enqueueStorage {
                val res = try {
                    executeList(eff)
                } catch (t: Throwable) {
                    DraftStorageListedEvent.newBuilder()
                        .setOpId(eff.opId)
                        .setErrorKind(classifyIoError(t))
                        .setErrorDetail(t.message.orEmpty())
                        .build()
                }
                coreHost.deliverDraftStorageListed(res)
            }
        }
        coreHost.onDraftStorageRead = { eff ->
            enqueueStorage {
                val res = try {
                    executeRead(eff)
                } catch (t: Throwable) {
                    DraftStorageReadResultEvent.newBuilder()
                        .setOpId(eff.opId)
                        .setBucket(eff.bucket)
                        .setKey(eff.key)
                        .setFound(false)
                        .setErrorKind(classifyIoError(t))
                        .setErrorDetail(t.message.orEmpty())
                        .build()
                }
                coreHost.deliverDraftStorageReadResult(res)
            }
        }
        coreHost.onDraftStorageWrite = { eff ->
            enqueueStorage {
                val res = try {
                    executeWrite(eff)
                } catch (t: Throwable) {
                    DraftStorageWriteResultEvent.newBuilder()
                        .setOpId(eff.opId)
                        .setBucket(eff.bucket)
                        .setKey(eff.key)
                        .setOk(false)
                        .setErrorKind(classifyIoError(t))
                        .setErrorDetail(t.message.orEmpty())
                        .build()
                }
                coreHost.deliverDraftStorageWriteResult(res)
            }
        }
        coreHost.onDraftStorageDelete = { eff ->
            enqueueStorage { executeDelete(eff) }
        }
        coreHost.onDraftStorageClearAll = { eff ->
            enqueueStorage { executeClearAll(eff) }
        }
        coreHost.onAttachmentReleaseLocal = { eff ->
            enqueueStorage { executeReleaseLocal(eff) }
        }
        coreHost.onAttachmentPrepareImage = { eff ->
            workScope.launch {
                val res = try {
                    executePrepareImage(eff)
                } catch (t: Throwable) {
                    AttachmentPrepareImageResultEvent.newBuilder()
                        .setOpId(eff.opId)
                        .setScope(eff.scope)
                        .setOutboxRequestId(eff.outboxRequestId)
                        .setItemId(eff.itemId)
                        .setOk(false)
                        .setErrorKind(classifyIoError(t))
                        .setErrorDetail(t.message.orEmpty())
                        .build()
                }
                if (!closed.get()) coreHost.deliverAttachmentPrepareImageResult(res)
            }
        }
        coreHost.onAttachmentHashFile = { eff ->
            workScope.launch {
                val res = try {
                    executeHashFile(eff)
                } catch (t: Throwable) {
                    AttachmentHashFileResultEvent.newBuilder()
                        .setOpId(eff.opId)
                        .setScope(eff.scope)
                        .setOutboxRequestId(eff.outboxRequestId)
                        .setItemId(eff.itemId)
                        .setOk(false)
                        .setErrorKind(classifyIoError(t))
                        .setErrorDetail(t.message.orEmpty())
                        .build()
                }
                if (!closed.get()) coreHost.deliverAttachmentHashFileResult(res)
            }
        }
        coreHost.onAttachmentReadChunk = { eff ->
            workScope.launch {
                val res = try {
                    executeReadChunk(eff)
                } catch (t: Throwable) {
                    AttachmentReadChunkResultEvent.newBuilder()
                        .setOpId(eff.opId)
                        .setScope(eff.scope)
                        .setOutboxRequestId(eff.outboxRequestId)
                        .setItemId(eff.itemId)
                        .setOk(false)
                        .setOffset(eff.offset)
                        .setErrorKind(classifyIoError(t))
                        .setErrorDetail(t.message.orEmpty())
                        .build()
                }
                if (!closed.get()) coreHost.deliverAttachmentReadChunkResult(res)
            }
        }
    }

    /** Enqueues a full wipe of all persisted drafts, outbox records, blobs, key, and URI grants. */
    fun enqueueClearAll() {
        enqueueStorage { executeClearAll(DraftStorageClearAllEffect.getDefaultInstance(), wipeKey = true) }
    }

    /** Wipes all persisted drafts, outbox records, blobs, key, and URI grants on the FIFO queue and suspends until done. */
    suspend fun clearAllAndWait() {
        blobStore.bumpClearEpoch()
        val activeWork = workScope.coroutineContext[Job]?.children?.toList().orEmpty()
        activeWork.forEach { it.cancel() }
        activeWork.forEach { it.join() }
        enqueueAndAwaitBarrier {
            executeClearAll(DraftStorageClearAllEffect.getDefaultInstance(), wipeKey = true)
        }
    }

    /** Suspends until all previously enqueued FIFO storage operations have completed. */
    suspend fun awaitStorageIdle() {
        enqueueAndAwaitBarrier {}
    }

    private suspend fun enqueueAndAwaitBarrier(action: () -> Unit) {
        val barrier = CompletableDeferred<Unit>()
        synchronized(pendingBarriers) {
            if (closed.get() || consumerExited) return
            pendingBarriers.add(barrier)
        }
        val sent = fifo.trySend {
            try {
                action()
            } finally {
                synchronized(pendingBarriers) { pendingBarriers.remove(barrier) }
                barrier.complete(Unit)
            }
        }
        if (sent.isFailure) {
            synchronized(pendingBarriers) { pendingBarriers.remove(barrier) }
            return
        }
        try {
            barrier.await()
        } finally {
            synchronized(pendingBarriers) { pendingBarriers.remove(barrier) }
        }
    }

    private fun completePendingBarriers(markExited: Boolean = false) {
        val pending = synchronized(pendingBarriers) {
            if (markExited) consumerExited = true
            pendingBarriers.toList().also { pendingBarriers.clear() }
        }
        for (b in pending) b.complete(Unit)
    }

    internal fun pendingBarriersForTest(): Int = synchronized(pendingBarriers) { pendingBarriers.size }

    fun usedBytes(): Long = blobStore.usedBytes()

    fun close() {
        if (closed.compareAndSet(false, true)) {
            fifo.close()
            storageScope.cancel()
            workScope.cancel()
            completePendingBarriers()
        }
    }

    private fun enqueueStorage(task: () -> Unit) {
        if (closed.get()) return
        fifo.trySend(task)
    }

    // --- FIFO Storage Effect Execution ---

    fun executeList(eff: DraftStorageListEffect): DraftStorageListedEvent {
        val builder = DraftStorageListedEvent.newBuilder().setOpId(eff.opId)
        blobStore.cleanUnknownRootChildren()
        val key = keyProvider.loadExistingKey()
        try {
            scanBucket(DraftStorageBucket.DRAFT_STORAGE_BUCKET_DRAFT, key, builder)
            scanBucket(DraftStorageBucket.DRAFT_STORAGE_BUCKET_OUTBOX, key, builder)
            val blobDir = blobStore.blobsDir()
            if (blobDir.isDirectory) {
                for (f in blobDir.listFiles().orEmpty()) {
                    if (!f.isFile) continue
                    if (f.name.endsWith(".tmp")) {
                        runCatching { f.delete() }
                        continue
                    }
                    builder.addLocalRefs(LOCAL_BLOB_REF_PREFIX + f.name)
                }
            }
            for (ext in platformIo.listExternalLocalRefs()) {
                if (ext.isNotEmpty()) builder.addLocalRefs(ext)
            }
            return builder.build()
        } finally {
            key?.fill(0)
        }
    }

    private fun scanBucket(
        bucket: DraftStorageBucket,
        key: ByteArray?,
        out: DraftStorageListedEvent.Builder,
    ) {
        val dir = blobStore.bucketDir(bucket)
        if (!dir.isDirectory) return
        for (f in dir.listFiles().orEmpty()) {
            if (!f.isFile) continue
            if (f.name.endsWith(".tmp")) {
                runCatching { f.delete() }
                continue
            }
            if (!f.name.endsWith(RECORD_SUFFIX) || key == null) {
                out.addEntries(
                    DraftStorageEntry.newBuilder()
                        .setBucket(bucket)
                        .setKey(CORRUPT_KEY_PREFIX + f.name)
                        .setCorrupt(true),
                )
                continue
            }
            val parsed = runCatching { blobStore.openRecord(f.readBytes(), key, bucket) }.getOrNull()
            if (parsed == null) {
                out.addEntries(
                    DraftStorageEntry.newBuilder()
                        .setBucket(bucket)
                        .setKey(CORRUPT_KEY_PREFIX + f.name)
                        .setCorrupt(true),
                )
            } else {
                out.addEntries(
                    DraftStorageEntry.newBuilder()
                        .setBucket(bucket)
                        .setKey(parsed.first)
                        .setData(ByteString.copyFrom(parsed.second))
                        .setCorrupt(false),
                )
            }
        }
    }

    internal fun executeRead(eff: DraftStorageReadEffect): DraftStorageReadResultEvent {
        val builder = DraftStorageReadResultEvent.newBuilder()
            .setOpId(eff.opId)
            .setBucket(eff.bucket)
            .setKey(eff.key)
        val f = blobStore.recordFile(eff.bucket, eff.key)
        if (!f.isFile) {
            return builder.setFound(false).build()
        }
        val key = keyProvider.loadExistingKey()
            ?: return builder
                .setFound(false)
                .setErrorKind(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_CORRUPT_STORE)
                .setErrorDetail("missing_storage_key")
                .build()
        return try {
            val raw = f.readBytes()
            val parsed = blobStore.openRecord(raw, key, eff.bucket)
            if (parsed.first != eff.key) {
                builder
                    .setFound(false)
                    .setErrorKind(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_CORRUPT_STORE)
                    .setErrorDetail("record_key_mismatch")
                    .build()
            } else {
                builder
                    .setFound(true)
                    .setData(ByteString.copyFrom(parsed.second))
                    .build()
            }
        } catch (e: GeneralSecurityException) {
            builder
                .setFound(false)
                .setErrorKind(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_CORRUPT_STORE)
                .setErrorDetail(e.message.orEmpty())
                .build()
        } catch (e: IllegalArgumentException) {
            builder
                .setFound(false)
                .setErrorKind(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_CORRUPT_STORE)
                .setErrorDetail(e.message.orEmpty())
                .build()
        } finally {
            key.fill(0)
        }
    }

    fun executeWrite(eff: DraftStorageWriteEffect): DraftStorageWriteResultEvent {
        val builder = DraftStorageWriteResultEvent.newBuilder()
            .setOpId(eff.opId)
            .setBucket(eff.bucket)
            .setKey(eff.key)
        val key = keyProvider.ensureKey()
        return try {
            val sealed = blobStore.sealRecord(eff.key, eff.data.toByteArray(), key, eff.bucket)
            val target = blobStore.recordFile(eff.bucket, eff.key)
            blobStore.writeFileAtomicWithQuota(target, sealed)
            builder.setOk(true).build()
        } catch (t: Throwable) {
            builder
                .setOk(false)
                .setErrorKind(classifyIoError(t))
                .setErrorDetail(t.message.orEmpty())
                .build()
        } finally {
            key.fill(0)
        }
    }

    internal fun executeDelete(eff: DraftStorageDeleteEffect) {
        val f = blobStore.recordFile(eff.bucket, eff.key)
        runCatching { f.delete() }
    }

    internal fun executeClearAll(@Suppress("UNUSED_PARAMETER") eff: DraftStorageClearAllEffect, wipeKey: Boolean = false) {
        blobStore.clearAllOnDisk(wipeKey)
        runCatching { platformIo.releaseAllExternalRefs() }
        runCatching { platformIo.onAllCleared() }
    }

    internal fun executeReleaseLocal(eff: AttachmentReleaseLocalEffect) {
        for (ref in eff.refsList) {
            if (ref.isEmpty()) continue
            if (ref.startsWith(LOCAL_BLOB_REF_PREFIX)) {
                val f = blobStore.blobFile(ref)
                if (f != null) {
                    runCatching { f.delete() }
                }
                runCatching { platformIo.onLocalBlobDeleted(ref) }
            } else {
                runCatching { platformIo.releaseExternalRef(ref) }
            }
        }
    }

    // --- Media / Chunk Effect Execution (off FIFO queue) ---

    internal fun executePrepareImage(eff: AttachmentPrepareImageEffect): AttachmentPrepareImageResultEvent {
        val epoch = blobStore.currentClearEpoch()
        val createdBlobs = ArrayList<String>(2)
        val outcome = try {
            platformIo.prepareImage(eff) { suffix, bytes ->
                val ref = blobStore.writeEncryptedBlob(suffix, bytes, expectedClearEpoch = epoch)
                createdBlobs += ref
                ref
            }
        } catch (t: Throwable) {
            for (ref in createdBlobs) blobStore.blobFile(ref)?.delete()
            return AttachmentPrepareImageResultEvent.newBuilder()
                .setOpId(eff.opId)
                .setScope(eff.scope)
                .setOutboxRequestId(eff.outboxRequestId)
                .setItemId(eff.itemId)
                .setOk(false)
                .setErrorKind(classifyIoError(t))
                .setErrorDetail(t.message.orEmpty())
                .build()
        }
        if (!outcome.ok || blobStore.currentClearEpoch() != epoch) {
            for (ref in createdBlobs) blobStore.blobFile(ref)?.delete()
            return AttachmentPrepareImageResultEvent.newBuilder()
                .setOpId(eff.opId)
                .setScope(eff.scope)
                .setOutboxRequestId(eff.outboxRequestId)
                .setItemId(eff.itemId)
                .setOk(false)
                .setErrorKind(
                    if (blobStore.currentClearEpoch() != epoch) AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_OTHER
                    else outcome.errorKind.takeIf { it != AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_UNSPECIFIED }
                        ?: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_OTHER,
                )
                .setErrorDetail(outcome.errorDetail)
                .setIsReadingSource(outcome.isReadingSource)
                .build()
        }
        return AttachmentPrepareImageResultEvent.newBuilder()
            .setOpId(eff.opId)
            .setScope(eff.scope)
            .setOutboxRequestId(eff.outboxRequestId)
            .setItemId(eff.itemId)
            .setOk(true)
            .setPreparedRef(outcome.preparedRef)
            .setThumbRef(outcome.thumbRef)
            .setFormat(outcome.format)
            .setWidth(outcome.width)
            .setHeight(outcome.height)
            .setSizeBytes(outcome.sizeBytes)
            .setSha256(ByteString.copyFrom(outcome.sha256))
            .build()
    }

    internal fun executeHashFile(eff: AttachmentHashFileEffect): AttachmentHashFileResultEvent {
        val outcome = platformIo.hashFile(eff)
        return AttachmentHashFileResultEvent.newBuilder()
            .setOpId(eff.opId)
            .setScope(eff.scope)
            .setOutboxRequestId(eff.outboxRequestId)
            .setItemId(eff.itemId)
            .setOk(outcome.ok)
            .setSizeBytes(outcome.sizeBytes)
            .setSha256(ByteString.copyFrom(outcome.sha256))
            .setUpdatedSourceRef(outcome.updatedSourceRef)
            .setHasDuration(outcome.hasDuration)
            .setDurationMs(outcome.durationMs)
            .setErrorKind(outcome.errorKind)
            .setErrorDetail(outcome.errorDetail)
            .build()
    }

    internal fun executeReadChunk(eff: AttachmentReadChunkEffect): AttachmentReadChunkResultEvent {
        val base = AttachmentReadChunkResultEvent.newBuilder()
            .setOpId(eff.opId)
            .setScope(eff.scope)
            .setOutboxRequestId(eff.outboxRequestId)
            .setItemId(eff.itemId)
            .setOffset(eff.offset)
        val outcome = when (eff.kind) {
            AttachmentItemKind.ATTACHMENT_ITEM_KIND_IMAGE -> {
                blobStore.readBlobRange(
                    blobRef = eff.preparedRef,
                    offset = eff.offset,
                    length = eff.length,
                    expectedSizeBytes = eff.expectedSizeBytes,
                )
            }
            AttachmentItemKind.ATTACHMENT_ITEM_KIND_FILE -> {
                if (eff.sourceRef.startsWith(LOCAL_BLOB_REF_PREFIX)) {
                    blobStore.readBlobRange(
                        blobRef = eff.sourceRef,
                        offset = eff.offset,
                        length = eff.length,
                        expectedSizeBytes = eff.expectedSizeBytes,
                    )
                } else {
                    platformIo.readFileChunk(eff)
                }
            }
            else -> ReadChunkOutcome(
                ok = false,
                errorKind = AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_OTHER,
                errorDetail = "unspecified_item_kind",
            )
        }
        return if (outcome.ok) {
            base.setOk(true).setData(ByteString.copyFrom(outcome.data)).build()
        } else {
            base.setOk(false)
                .setErrorKind(
                    outcome.errorKind.takeIf { it != AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_UNSPECIFIED }
                        ?: AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_OTHER,
                )
                .setErrorDetail(outcome.errorDetail)
                .build()
        }
    }

    // --- Blob Store Forwarding ---

    /** Encrypts [plain] in 256 KiB AES-GCM chunks, writes atomically under `blobs/`, and returns its opaque ref. */
    fun writeEncryptedBlob(suffix: String, plain: ByteArray, expectedClearEpoch: Long? = null): String =
        blobStore.writeEncryptedBlob(suffix, plain, expectedClearEpoch)

    /** Reads the entire decrypted bytes of a local blob (for thumbnail or image viewer display). */
    fun readEncryptedBlobFull(blobRef: String): ByteArray? = blobStore.readEncryptedBlobFull(blobRef)

    /** Streams only the encrypted chunks overlapping `[offset, offset + length)` without reading the whole blob. */
    internal fun readBlobRange(
        blobRef: String,
        offset: Long,
        length: Int,
        expectedSizeBytes: Long,
    ): ReadChunkOutcome = blobStore.readBlobRange(blobRef, offset, length, expectedSizeBytes)

    internal fun blobFile(blobRef: String): File? = blobStore.blobFile(blobRef)

    /**
     * Classifies local storage/source errors strictly by exception type across the cause chain —
     * never by error-message substring matching.
     */
    fun classifyIoError(t: Throwable): AttachmentIOErrorKind {
        var cur: Throwable? = t
        val seen = HashSet<Throwable>()
        while (cur != null && seen.add(cur)) {
            if (cur is AttachmentStorageFullException || platformIo.isStorageFullError(cur)) {
                return AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_STORAGE_FULL
            }
            if (cur is FileNotFoundException || cur is SecurityException) {
                return AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING
            }
            cur = cur.cause
        }
        return AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_OTHER
    }
}
