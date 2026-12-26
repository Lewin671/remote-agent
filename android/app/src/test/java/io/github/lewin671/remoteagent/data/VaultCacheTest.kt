package io.github.lewin671.remoteagent.data

import android.app.Application
import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.SecurityKeyKind
import io.github.lewin671.remoteagent.core.proto.SecurityStorageEffect
import io.github.lewin671.remoteagent.core.proto.SecurityStorageOp
import io.github.lewin671.remoteagent.core.proto.SecurityStoreBucket
import java.io.File
import java.util.concurrent.atomic.AtomicInteger
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class VaultCacheTest {
    private fun freshAesKey(): SecretKey =
        KeyGenerator.getInstance("AES").apply { init(256) }.generateKey()

    @Test
    fun warmReadsSkipDiskReadDecryptParseAndKeystoreLookup() {
        val context = RuntimeEnvironment.getApplication()
        val keys = HashMap<String, SecretKey>()
        val keyLoads = AtomicInteger(0)
        val reads = AtomicInteger(0)
        val decrypts = AtomicInteger(0)
        val parses = AtomicInteger(0)

        val vault = Vault(
            context = context,
            onDecrypt = { decrypts.incrementAndGet() },
            onParse = { parses.incrementAndGet() },
            onReadBytes = { reads.incrementAndGet() },
            loadSecretKeyOverride = { alias ->
                keyLoads.incrementAndGet()
                keys[alias]
            },
            createSecretKeyOverride = { alias, _ ->
                freshAesKey().also { keys[alias] = it }
            },
            deleteSecretKeysOverride = { keys.clear() },
            syncDirectoryOverride = {},
        )

        vault.clear()
        keyLoads.set(0)
        reads.set(0)
        decrypts.set(0)
        parses.set(0)

        val pub = vault.generateKey(SecurityKeyKind.SECURITY_KEY_KIND_DEVICE_ED, "", persist = true)
        assertEquals(32, pub.size)

        val writeRes = vault.executeStorage(
            SecurityStorageEffect.newBuilder()
                .setOpId(1L)
                .setOp(SecurityStorageOp.SECURITY_STORAGE_OP_WRITE_CAS)
                .setBucket(SecurityStoreBucket.SECURITY_STORE_BUCKET_NOTIFY_RECORD)
                .setKey("notify")
                .setCreateOnly(true)
                .setNextRevision("r1")
                .setData(ByteString.copyFromUtf8("notify-payload-v1"))
                .build(),
        )
        assertFalse(writeRes.conflict)
        assertEquals("", writeRes.error)

        // First reads warm caches.
        val sig1 = vault.signKey(SecurityKeyKind.SECURITY_KEY_KIND_DEVICE_ED, "", "hello".toByteArray())
        assertEquals(64, sig1.size)
        val notify1 = vault.readNotifyBlob()
        assertArrayEquals("notify-payload-v1".toByteArray(), notify1)
        val boot1 = vault.executeStorage(
            SecurityStorageEffect.newBuilder()
                .setOpId(2L)
                .setOp(SecurityStorageOp.SECURITY_STORAGE_OP_READ_BOOTSTRAP)
                .build(),
        )
        assertEquals("", boot1.error)

        val readsAfterWarm = reads.get()
        val decryptsAfterWarm = decrypts.get()
        val parsesAfterWarm = parses.get()
        val keyLoadsAfterWarm = keyLoads.get()

        // Subsequent warm reads must hit FileStamp + in-memory cache with 0 disk reads / decrypts / parses / keystore lookups.
        repeat(5) {
            val sig = vault.signKey(SecurityKeyKind.SECURITY_KEY_KIND_DEVICE_ED, "", "msg-$it".toByteArray())
            assertEquals(64, sig.size)
            assertArrayEquals("notify-payload-v1".toByteArray(), vault.readNotifyBlob())
            val boot = vault.executeStorage(
                SecurityStorageEffect.newBuilder()
                    .setOpId(10L + it)
                    .setOp(SecurityStorageOp.SECURITY_STORAGE_OP_READ_BOOTSTRAP)
                    .build(),
            )
            assertEquals("", boot.error)
        }
        assertEquals(readsAfterWarm, reads.get())
        assertEquals(decryptsAfterWarm, decrypts.get())
        assertEquals(parsesAfterWarm, parses.get())
        assertEquals(keyLoadsAfterWarm, keyLoads.get())

        // External file mutation invalidates warm FileStamp cache immediately.
        val notifyFile = File(context.noBackupFilesDir, "security-v4-notify.bin")
        notifyFile.writeBytes(byteArrayOf(1, 2, 3))
        assertEquals(
            true,
            runCatching { vault.readNotifyBlob() }.isFailure,
        )
        assertEquals(readsAfterWarm + 1, reads.get())

        // clear() invalidates both file caches and cached SecretKeys.
        vault.clear()
        val loadsBeforeNextWrite = keyLoads.get()
        vault.generateKey(SecurityKeyKind.SECURITY_KEY_KIND_DEVICE_ED, "", persist = true)
        assertEquals(loadsBeforeNextWrite + 1, keyLoads.get())
    }

    @Test
    fun staleCachedSecretKeyRetriesOnceAfterReload() {
        val context = RuntimeEnvironment.getApplication()
        val key1 = freshAesKey()
        val key2 = freshAesKey()
        var activeKey: SecretKey = key1
        val loadCount = AtomicInteger(0)

        val vault = Vault(
            context = context,
            loadSecretKeyOverride = { _ ->
                loadCount.incrementAndGet()
                activeKey
            },
            createSecretKeyOverride = { _, _ -> activeKey },
            deleteSecretKeysOverride = {},
            syncDirectoryOverride = {},
        )
        vault.clear()
        loadCount.set(0)

        // 1. Write with key1 -> warms secretKeyCache with key1 (loadCount = 1).
        val write1 = vault.executeStorage(
            SecurityStorageEffect.newBuilder()
                .setOpId(1L)
                .setOp(SecurityStorageOp.SECURITY_STORAGE_OP_WRITE_CAS)
                .setBucket(SecurityStoreBucket.SECURITY_STORE_BUCKET_OPERATION)
                .setKey("op")
                .setCreateOnly(true)
                .setNextRevision("r1")
                .setData(ByteString.copyFromUtf8("payload-1"))
                .build(),
        )
        assertFalse(write1.conflict)
        assertEquals("", write1.error)
        assertEquals(1, loadCount.get())

        // 2. Simulate external key rotation: re-encrypt bucketsFile on disk with key2 while
        //    secretKeyCache still holds stale key1.
        activeKey = key2
        val plainBuckets = run {
            val f = File(context.noBackupFilesDir, "security-v4-buckets.bin")
            val raw = f.readBytes()
            val dec = javax.crypto.Cipher.getInstance("AES/GCM/NoPadding")
            dec.init(javax.crypto.Cipher.DECRYPT_MODE, key1, javax.crypto.spec.GCMParameterSpec(128, raw, 0, 12))
            dec.doFinal(raw, 12, raw.size - 12)
        }
        val enc = javax.crypto.Cipher.getInstance("AES/GCM/NoPadding")
        enc.init(javax.crypto.Cipher.ENCRYPT_MODE, key2)
        File(context.noBackupFilesDir, "security-v4-buckets.bin").writeBytes(enc.iv + enc.doFinal(plainBuckets))
        vault.clearMemoryCache()

        // 3. Read hits stale cached key1 -> AEADBadTagException (GeneralSecurityException) ->
        //    invalidates cache -> reloads key2 (loadCount = 2) -> decrypts cleanly!
        val readRes = vault.executeStorage(
            SecurityStorageEffect.newBuilder()
                .setOpId(2L)
                .setOp(SecurityStorageOp.SECURITY_STORAGE_OP_READ_BOOTSTRAP)
                .build(),
        )
        assertEquals("", readRes.error)
        assertEquals(2, loadCount.get())

        // 4. Subsequent decrypt after clearing file cache reuses the newly cached key2 (no extra KeyStore load).
        vault.clearMemoryCache()
        val readRes2 = vault.executeStorage(
            SecurityStorageEffect.newBuilder()
                .setOpId(3L)
                .setOp(SecurityStorageOp.SECURITY_STORAGE_OP_READ_BOOTSTRAP)
                .build(),
        )
        assertEquals("", readRes2.error)
        assertEquals(2, loadCount.get())
    }

    @Test
    fun writesPopulateMemoryCacheImmediatelyAndDeduplicateLockChecksPerTransaction() {
        val context = RuntimeEnvironment.getApplication()
        val keys = HashMap<String, SecretKey>()
        val reads = AtomicInteger(0)
        val decrypts = AtomicInteger(0)
        val parses = AtomicInteger(0)
        val lockChecks = AtomicInteger(0)
        var locked = false

        val vault = Vault(
            context = context,
            onDecrypt = { decrypts.incrementAndGet() },
            onParse = { parses.incrementAndGet() },
            onReadBytes = { reads.incrementAndGet() },
            loadSecretKeyOverride = { alias -> keys[alias] },
            createSecretKeyOverride = { alias, _ -> freshAesKey().also { keys[alias] = it } },
            deleteSecretKeysOverride = { keys.clear() },
            syncDirectoryOverride = {},
            isDeviceLockedOverride = {
                lockChecks.incrementAndGet()
                locked
            },
        )
        vault.clear()
        reads.set(0)
        decrypts.set(0)
        parses.set(0)
        lockChecks.set(0)

        // Write persistent key + buckets + notify blob; writes must leave memory cache warm.
        val pub = vault.generateKey(SecurityKeyKind.SECURITY_KEY_KIND_DEVICE_ED, "", persist = true)
        assertEquals(32, pub.size)
        val writeRes = vault.executeStorage(
            SecurityStorageEffect.newBuilder()
                .setOpId(1L)
                .setOp(SecurityStorageOp.SECURITY_STORAGE_OP_WRITE_CAS)
                .setBucket(SecurityStoreBucket.SECURITY_STORE_BUCKET_NOTIFY_RECORD)
                .setKey("notify")
                .setCreateOnly(true)
                .setNextRevision("r1")
                .setData(ByteString.copyFromUtf8("notify-warm-v1"))
                .build(),
        )
        assertFalse(writeRes.conflict)
        assertEquals("", writeRes.error)
        assertEquals("write-through must not require disk reads for initial writes", 0, reads.get())
        assertEquals("write-through must not require decrypts", 0, decrypts.get())
        assertEquals("write-through must not require parses", 0, parses.get())

        // Immediate post-write reads must hit warm cache with 0 disk reads / decrypts / parses.
        lockChecks.set(0)
        val sig = vault.signKey(SecurityKeyKind.SECURITY_KEY_KIND_DEVICE_ED, "", "approve".toByteArray())
        assertEquals(64, sig.size)
        assertArrayEquals("notify-warm-v1".toByteArray(), vault.readNotifyBlob())
        assertEquals("signKey should check lock state once", 1, lockChecks.get())

        lockChecks.set(0)
        val readRes = vault.executeStorage(
            SecurityStorageEffect.newBuilder()
                .setOpId(2L)
                .setOp(SecurityStorageOp.SECURITY_STORAGE_OP_READ)
                .setBucket(SecurityStoreBucket.SECURITY_STORE_BUCKET_NOTIFY_RECORD)
                .setKey("notify")
                .build(),
        )
        assertEquals("", readRes.error)
        assertEquals("notify-warm-v1", readRes.data.toStringUtf8())
        assertEquals("single storage transaction reading buckets+keys must check device lock only once", 1, lockChecks.get())
        assertEquals(0, reads.get())
        assertEquals(0, decrypts.get())
        assertEquals(0, parses.get())

        // Locking the device still clears memory cache and fails closed with "locked".
        locked = true
        val lockedRead = vault.executeStorage(
            SecurityStorageEffect.newBuilder()
                .setOpId(3L)
                .setOp(SecurityStorageOp.SECURITY_STORAGE_OP_READ)
                .setBucket(SecurityStoreBucket.SECURITY_STORE_BUCKET_NOTIFY_RECORD)
                .setKey("notify")
                .build(),
        )
        assertEquals("locked", lockedRead.error)

        // Unlocking reloads from disk cleanly.
        locked = false
        val unlockedRead = vault.executeStorage(
            SecurityStorageEffect.newBuilder()
                .setOpId(4L)
                .setOp(SecurityStorageOp.SECURITY_STORAGE_OP_READ)
                .setBucket(SecurityStoreBucket.SECURITY_STORE_BUCKET_NOTIFY_RECORD)
                .setKey("notify")
                .build(),
        )
        assertEquals("", unlockedRead.error)
        assertEquals("notify-warm-v1", unlockedRead.data.toStringUtf8())
        assertEquals(2, reads.get()) // buckets + keys reloaded once after lock cleared cache
        assertEquals(2, decrypts.get())
        assertEquals(2, parses.get())
    }

    @Test
    fun concurrentReadNotifyBlobWithClearMemoryCacheAndWritesNeverThrowsOrCorrupts() {
        val context = RuntimeEnvironment.getApplication()
        val keys = java.util.concurrent.ConcurrentHashMap<String, SecretKey>()
        val vault = Vault(
            context = context,
            loadSecretKeyOverride = { alias -> keys[alias] },
            createSecretKeyOverride = { alias, _ -> keys.computeIfAbsent(alias) { freshAesKey() } },
            deleteSecretKeysOverride = { keys.clear() },
            syncDirectoryOverride = {},
        )
        vault.clear()

        val payloadA = "notify-payload-alpha".toByteArray()
        val payloadB = "notify-payload-beta".toByteArray()
        val initial = vault.executeStorage(
            SecurityStorageEffect.newBuilder()
                .setOpId(1L)
                .setOp(SecurityStorageOp.SECURITY_STORAGE_OP_WRITE_CAS)
                .setBucket(SecurityStoreBucket.SECURITY_STORE_BUCKET_NOTIFY_RECORD)
                .setKey("notify")
                .setCreateOnly(true)
                .setNextRevision("r0")
                .setData(ByteString.copyFrom(payloadA))
                .build(),
        )
        assertFalse(initial.conflict)
        assertEquals("", initial.error)

        val failure = java.util.concurrent.atomic.AtomicReference<Throwable?>(null)
        val stop = java.util.concurrent.atomic.AtomicBoolean(false)
        val reader = Thread {
            try {
                var iterations = 0
                while (!stop.get() || iterations < 2_000) {
                    val blob = vault.readNotifyBlob()
                    if (blob != null && !blob.contentEquals(payloadA) && !blob.contentEquals(payloadB)) {
                        throw AssertionError("Corrupted notify payload: ${blob.decodeToString()}")
                    }
                    iterations++
                    if (iterations >= 4_000) break
                }
            } catch (t: Throwable) {
                failure.compareAndSet(null, t)
            }
        }
        val writer = Thread {
            try {
                var rev = "r0"
                for (i in 1..400) {
                    vault.clearMemoryCache()
                    val nextPayload = if (i % 2 == 0) payloadA else payloadB
                    val nextRev = "r$i"
                    val res = vault.executeStorage(
                        SecurityStorageEffect.newBuilder()
                            .setOpId(100L + i)
                            .setOp(SecurityStorageOp.SECURITY_STORAGE_OP_WRITE_CAS)
                            .setBucket(SecurityStoreBucket.SECURITY_STORE_BUCKET_NOTIFY_RECORD)
                            .setKey("notify")
                            .setExpectedRevision(rev)
                            .setNextRevision(nextRev)
                            .setData(ByteString.copyFrom(nextPayload))
                            .build(),
                    )
                    assertFalse("Unexpected CAS conflict at $i", res.conflict)
                    assertEquals("", res.error)
                    rev = nextRev
                }
            } catch (t: Throwable) {
                failure.compareAndSet(null, t)
            } finally {
                stop.set(true)
            }
        }
        reader.start()
        writer.start()
        writer.join(15_000L)
        reader.join(15_000L)
        assertFalse("Writer thread must finish", writer.isAlive)
        assertFalse("Reader thread must finish", reader.isAlive)
        failure.get()?.let { throw AssertionError("Concurrent Vault notify access failed", it) }
    }
}
