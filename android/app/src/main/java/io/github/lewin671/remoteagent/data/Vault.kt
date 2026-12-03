package io.github.lewin671.remoteagent.data

import android.app.KeyguardManager
import android.content.Context
import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.system.ErrnoException
import android.system.Os
import android.system.OsConstants
import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.LoginToken
import io.github.lewin671.remoteagent.core.SecurityFailure
import io.github.lewin671.remoteagent.core.SecurityStoreBucketId
import io.github.lewin671.remoteagent.core.SecurityStoreKeyId
import io.github.lewin671.remoteagent.core.SecurityStoreStoredBucket
import io.github.lewin671.remoteagent.core.SecurityStoreStoredKey
import io.github.lewin671.remoteagent.core.SecurityStoreV4Backend
import io.github.lewin671.remoteagent.core.SecurityStoreV4Core
import io.github.lewin671.remoteagent.core.SecurityStoreV4Proxy
import io.github.lewin671.remoteagent.core.proto.SecurityEncapsulateRecipient
import io.github.lewin671.remoteagent.core.proto.SecurityEncapsulatedPair
import io.github.lewin671.remoteagent.core.proto.SecurityKeyKind
import io.github.lewin671.remoteagent.core.proto.SecurityStorageEffect
import io.github.lewin671.remoteagent.core.proto.SecurityStorageResultEvent
import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.File
import java.io.FileOutputStream
import java.nio.file.Files
import java.nio.file.attribute.BasicFileAttributes
import java.security.GeneralSecurityException
import java.security.KeyStore
import java.util.concurrent.atomic.AtomicLong
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Keystore-backed S6 v4 security storage on Android:
 * - Persistent Ed25519/X25519 keys, v4 buckets, and login tokens are encrypted under
 *   [ACCOUNT_ALIAS] (unlocked-device required on API 28+).
 * - Notify record blob is mirrored to `security-v4-notify.bin` under [NOTIFY_ALIAS]
 *   (usable while locked) so FCM pushes can open in Core without unwrapping device identity keys.
 * - Legacy v3/v2 files trigger a clean wipe (preserving app [Prefs]) and raise a persistent
 *   repair notice flag until dismissed or re-paired.
 */
class Vault internal constructor(
    context: Context,
    private val onDecrypt: ((String) -> Unit)? = null,
    private val onParse: ((String) -> Unit)? = null,
    private val onLegacyWipe: (() -> Unit)? = null,
    private val onClearAll: (() -> Unit)? = null,
    private val onReadBytes: ((String) -> Unit)? = null,
    private val loadSecretKeyOverride: ((String) -> SecretKey?)? = null,
    private val createSecretKeyOverride: ((String, Boolean) -> SecretKey)? = null,
    private val deleteSecretKeysOverride: (() -> Unit)? = null,
    private val syncDirectoryOverride: ((File) -> Unit)? = null,
    private val isDeviceLockedOverride: (() -> Boolean)? = null,
) : SecurityStoreV4Proxy {
    constructor(
        context: Context,
        onLegacyWipe: (() -> Unit)? = null,
        onClearAll: (() -> Unit)? = null,
    ) : this(context, null, null, onLegacyWipe, onClearAll)

    private data class FileStamp(
        val dev: Long,
        val ino: Long,
        val fileKey: Any?,
        val size: Long,
        val mtimeSec: Long,
        val mtimeNsec: Long,
        val ctimeSec: Long,
        val ctimeNsec: Long,
        val writeGen: Long,
    )

    private val keyguard = context.getSystemService(KeyguardManager::class.java)
    private val dir = context.noBackupFilesDir
    private val bucketsFile = File(dir, "security-v4-buckets.bin")
    private val keysFile = File(dir, "security-v4-keys.bin")
    private val tokenFile = File(dir, "security-v4-token.bin")
    private val notifyFile = File(dir, "security-v4-notify.bin")
    private val upgradeNoticeFile = File(dir, "security-v4-upgrade-notice.flag")

    // Access under SECURITY_LOCK. Cache only ciphertexts that were decrypted and parsed cleanly.
    private var bucketsStamp: FileStamp? = null
    private var bucketsCiphertext: ByteArray? = null
    private var bucketsCache: LinkedHashMap<SecurityStoreBucketId, SecurityStoreStoredBucket>? = null
    private var keysStamp: FileStamp? = null
    private var keysCiphertext: ByteArray? = null
    private var keysCache: LinkedHashMap<SecurityStoreKeyId, SecurityStoreStoredKey>? = null
    private var notifyStamp: FileStamp? = null
    private var notifyCiphertext: ByteArray? = null
    private var notifyPlain: ByteArray? = null
    private var inTransaction: Boolean = false
    private var transactionUnlocked: Boolean = false

    override val securityCore = SecurityStoreV4Core(
        backend = object : SecurityStoreV4Backend {
            override fun <T> transaction(block: () -> T): T = securityTransaction(block)
            override fun readBuckets() = readBucketsUnlocked()
            override fun writeBuckets(buckets: Map<SecurityStoreBucketId, SecurityStoreStoredBucket>) = writeBucketsUnlocked(buckets)
            override fun readKeys() = readKeysUnlocked()
            override fun writeKeys(keys: Map<SecurityStoreKeyId, SecurityStoreStoredKey>) = writeKeysUnlocked(keys)
            override fun readNotifyBlob(): ByteArray? = readNotifyBlobUnlocked()
            override fun writeNotifyBlob(blob: ByteArray) = writeNotifyBlobUnlocked(blob)
            override fun deleteNotifyBlob() = deleteNotifyBlobUnlocked()
            override fun deleteLoginToken() = deleteLoginTokenUnlocked()
            override fun clearUpgradeNotice() = clearUpgradeNoticeUnlocked()
            override fun detectAndClearLegacy(): Boolean = detectAndClearLegacyUnlocked()
            override fun clearAll() {
                clearAllUnlocked()
                onClearAll?.invoke()
            }
        },
        onLoadLoginToken = ::loadLoginTokenImpl,
        onSaveLoginToken = ::saveLoginTokenImpl,
        onClearLoginToken = ::clearLoginTokenImpl,
        onClearCache = { clearMemoryCache() },
    )

    fun hasAccount(): Boolean = securityTransaction {
        bucketsFile.exists() || notifyFile.exists()
    }

    fun hasUpgradeNotice(): Boolean = upgradeNoticeFile.exists()

    override fun clearMemoryCache() = synchronized(SECURITY_LOCK) {
        bucketsStamp = null
        bucketsCiphertext = null
        bucketsCache = null
        keysStamp = null
        keysCiphertext = null
        keysCache = null
        notifyStamp = null
        notifyCiphertext = null
        notifyPlain = null
    }

    private fun checkDeviceLocked(): Boolean {
        if (Build.VERSION.SDK_INT < 28) return false
        if (inTransaction && transactionUnlocked) return false
        val locked = isDeviceLockedOverride?.invoke() ?: keyguard.isDeviceLocked
        if (!locked && inTransaction) transactionUnlocked = true
        return locked
    }

    private fun requireDeviceUnlocked() {
        if (checkDeviceLocked()) {
            clearMemoryCache()
            throw SecurityFailure("locked")
        }
    }

    private fun <T> securityTransaction(block: () -> T): T =
        synchronized(SECURITY_LOCK) {
            dir.mkdirs()
            FileOutputStream(File(dir, "security-v4.lock"), true).channel.use { channel ->
                channel.lock().use {
                    val outer = inTransaction
                    if (!outer) {
                        inTransaction = true
                        transactionUnlocked = false
                    }
                    try {
                        block()
                    } finally {
                        if (!outer) {
                            inTransaction = false
                            transactionUnlocked = false
                        }
                    }
                }
            }
        }

    private fun loadLoginTokenImpl(server: String, deviceId: String): LoginToken? =
        securityTransaction {
            if (checkDeviceLocked()) {
                return@securityTransaction null
            }
            val buckets = try {
                readBucketsUnlocked()
            } catch (_: java.security.GeneralSecurityException) {
                return@securityTransaction null
            } catch (_: java.security.ProviderException) {
                return@securityTransaction null
            } catch (_: Exception) {
                null
            }
            if (buckets != null && buckets.isEmpty()) {
                deleteLoginTokenUnlocked()
                return@securityTransaction null
            }
            val raw = try {
                read(tokenFile, ACCOUNT_ALIAS) ?: return@securityTransaction null
            } catch (_: java.security.GeneralSecurityException) {
                return@securityTransaction null
            } catch (_: java.security.ProviderException) {
                return@securityTransaction null
            } catch (_: SecurityFailure) {
                deleteLoginTokenUnlocked()
                return@securityTransaction null
            }
            try {
                DataInputStream(ByteArrayInputStream(raw)).use { s ->
                    if (s.readUTF() != server || s.readUTF() != deviceId) {
                        deleteLoginTokenUnlocked()
                        return@securityTransaction null
                    }
                    LoginToken(s.readUTF(), s.readLong())
                }
            } catch (_: Exception) {
                deleteLoginTokenUnlocked()
                null
            }
        }

    private fun saveLoginTokenImpl(server: String, deviceId: String, token: LoginToken) =
        securityTransaction {
            val out = ByteArrayOutputStream()
            DataOutputStream(out).use { s ->
                s.writeUTF(server)
                s.writeUTF(deviceId)
                s.writeUTF(token.value)
                s.writeLong(token.expiresMs)
            }
            write(tokenFile, ACCOUNT_ALIAS, out.toByteArray(), unlockedOnly = true)
        }

    private fun clearLoginTokenImpl(server: String, deviceId: String) =
        securityTransaction {
            val existing = runCatching {
                val raw = read(tokenFile, ACCOUNT_ALIAS) ?: return@securityTransaction
                DataInputStream(ByteArrayInputStream(raw)).use { s -> s.readUTF() to s.readUTF() }
            }.getOrNull()
            if (existing == null || (existing.first == server && existing.second == deviceId)) {
                deleteLoginTokenUnlocked()
            }
        }

    private fun readNotifyBlobUnlocked(): ByteArray? {
        if (!notifyFile.exists()) {
            notifyStamp = null
            notifyCiphertext = null
            notifyPlain = null
            return null
        }
        val stamp = readFileStamp(notifyFile, notifyWriteGen.get())
        if (stamp != null && stamp == notifyStamp && notifyPlain != null) {
            return notifyPlain!!.copyOf()
        }
        val data = readFileBytes(notifyFile)
        if (notifyCiphertext?.contentEquals(data) == true) {
            notifyStamp = stamp
            return notifyPlain?.copyOf()
        }
        val plain = decrypt(notifyFile, NOTIFY_ALIAS, data) ?: return null
        notifyStamp = stamp
        notifyCiphertext = data
        notifyPlain = plain
        return plain.copyOf()
    }

    fun clear() = securityTransaction {
        securityCore.clearEphemeralKeys()
        clearAllUnlocked()
        onClearAll?.invoke()
    }

    private fun clearAllUnlocked() {
        securityCore.clearEphemeralKeys()
        clearMemoryCache()
        secretKeyCache.clear()
        bucketsWriteGen.incrementAndGet()
        keysWriteGen.incrementAndGet()
        notifyWriteGen.incrementAndGet()
        deleteLoginTokenUnlocked()
        deleteNotifyBlobUnlocked()
        bucketsFile.delete()
        keysFile.delete()
        upgradeNoticeFile.delete()
        deleteLegacyFilesUnlocked()
        val deleteOverride = deleteSecretKeysOverride
        if (deleteOverride != null) {
            deleteOverride()
        } else {
            val ks = keyStore()
            for (a in listOf(ACCOUNT_ALIAS, NOTIFY_ALIAS)) {
                if (ks.containsAlias(a)) ks.deleteEntry(a)
            }
        }
        syncDirectory()
    }

    private fun clearUpgradeNoticeUnlocked() {
        if (upgradeNoticeFile.exists()) {
            upgradeNoticeFile.delete()
            syncDirectory()
        }
    }

    private fun detectAndClearLegacyUnlocked(): Boolean {
        val hasLegacy = LEGACY_FILES.any { File(dir, it).exists() } ||
            (dir.listFiles()?.any { it.name.startsWith("pair-candidate-") } == true)
        if (!hasLegacy) {
            return upgradeNoticeFile.exists()
        }
        clearMemoryCache()
        bucketsWriteGen.incrementAndGet()
        keysWriteGen.incrementAndGet()
        notifyWriteGen.incrementAndGet()
        securityCore.clearEphemeralKeys()
        deleteLegacyFilesUnlocked()
        deleteLoginTokenUnlocked()
        deleteNotifyBlobUnlocked()
        bucketsFile.delete()
        keysFile.delete()
        upgradeNoticeFile.writeBytes(byteArrayOf(1))
        syncDirectory()
        onLegacyWipe?.invoke()
        return true
    }

    private fun deleteLegacyFilesUnlocked() {
        for (name in LEGACY_FILES) {
            val f = File(dir, name)
            if (f.isDirectory) f.deleteRecursively() else f.delete()
        }
        dir.listFiles()?.filter { it.name.startsWith("pair-candidate-") }?.forEach { it.delete() }
    }

    private fun deleteLoginTokenUnlocked() {
        if (tokenFile.exists() && !tokenFile.delete()) throw SecurityFailure("storage")
        syncDirectory()
    }

    private fun writeNotifyBlobUnlocked(blob: ByteArray) {
        notifyStamp = null
        notifyCiphertext = null
        notifyPlain = null
        val gen = notifyWriteGen.incrementAndGet()
        if (blob.isEmpty()) {
            deleteNotifyBlobUnlocked()
            return
        }
        val payload = write(notifyFile, NOTIFY_ALIAS, blob, unlockedOnly = false)
        val stamp = readFileStamp(notifyFile, gen)
        if (stamp != null) {
            notifyStamp = stamp
            notifyCiphertext = payload
            notifyPlain = blob.copyOf()
        }
    }

    private fun deleteNotifyBlobUnlocked() {
        notifyStamp = null
        notifyCiphertext = null
        notifyPlain = null
        notifyWriteGen.incrementAndGet()
        if (notifyFile.exists() && !notifyFile.delete()) throw SecurityFailure("storage")
        syncDirectory()
    }

    private fun readBucketsUnlocked(): Map<SecurityStoreBucketId, SecurityStoreStoredBucket> {
        if (!bucketsFile.exists()) {
            bucketsStamp = null
            bucketsCiphertext = null
            bucketsCache = null
            return emptyMap()
        }
        requireDeviceUnlocked()
        val stamp = readFileStamp(bucketsFile, bucketsWriteGen.get())
        if (stamp != null && stamp == bucketsStamp && bucketsCache != null) {
            return bucketsCache!!
        }
        val data = readFileBytes(bucketsFile)
        if (bucketsCiphertext?.contentEquals(data) == true) {
            bucketsStamp = stamp
            return bucketsCache ?: emptyMap()
        }
        bucketsStamp = null
        bucketsCiphertext = null
        bucketsCache = null
        val plain = decrypt(bucketsFile, ACCOUNT_ALIAS, data) ?: throw SecurityFailure("storage")
        onParse?.invoke(bucketsFile.name)
        val parsed = decodeBuckets(plain)
        bucketsStamp = stamp
        bucketsCiphertext = data
        bucketsCache = parsed
        return parsed
    }

    private fun writeBucketsUnlocked(map: Map<SecurityStoreBucketId, SecurityStoreStoredBucket>) {
        bucketsStamp = null
        bucketsCiphertext = null
        bucketsCache = null
        val gen = bucketsWriteGen.incrementAndGet()
        val payload = write(bucketsFile, ACCOUNT_ALIAS, encodeBuckets(map), unlockedOnly = true)
        if (!checkDeviceLocked()) {
            val stamp = readFileStamp(bucketsFile, gen)
            if (stamp != null) {
                bucketsStamp = stamp
                bucketsCiphertext = payload
                bucketsCache = LinkedHashMap(map)
            }
        }
    }

    private fun readKeysUnlocked(): Map<SecurityStoreKeyId, SecurityStoreStoredKey> {
        if (!keysFile.exists()) {
            keysStamp = null
            keysCiphertext = null
            keysCache = null
            return emptyMap()
        }
        requireDeviceUnlocked()
        val stamp = readFileStamp(keysFile, keysWriteGen.get())
        if (stamp != null && stamp == keysStamp && keysCache != null) {
            return keysCache!!
        }
        val data = readFileBytes(keysFile)
        if (keysCiphertext?.contentEquals(data) == true) {
            keysStamp = stamp
            return keysCache ?: emptyMap()
        }
        keysStamp = null
        keysCiphertext = null
        keysCache = null
        val plain = decrypt(keysFile, ACCOUNT_ALIAS, data) ?: throw SecurityFailure("storage")
        onParse?.invoke(keysFile.name)
        val parsed = decodeKeys(plain)
        keysStamp = stamp
        keysCiphertext = data
        keysCache = parsed
        return parsed
    }

    private fun writeKeysUnlocked(map: Map<SecurityStoreKeyId, SecurityStoreStoredKey>) {
        keysStamp = null
        keysCiphertext = null
        keysCache = null
        val gen = keysWriteGen.incrementAndGet()
        val payload = write(keysFile, ACCOUNT_ALIAS, encodeKeys(map), unlockedOnly = true)
        if (!checkDeviceLocked()) {
            val stamp = readFileStamp(keysFile, gen)
            if (stamp != null) {
                keysStamp = stamp
                keysCiphertext = payload
                keysCache = LinkedHashMap(map)
            }
        }
    }

    private fun encodeBuckets(map: Map<SecurityStoreBucketId, SecurityStoreStoredBucket>): ByteArray {
        val out = ByteArrayOutputStream()
        DataOutputStream(out).use { s ->
            s.writeInt(CODEC_VERSION)
            s.writeInt(map.size)
            for (row in map.values) {
                s.writeInt(row.bucketNum)
                s.writeUTF(row.key)
                s.writeUTF(row.revision)
                s.writeInt(row.data.size)
                s.write(row.data)
            }
        }
        return out.toByteArray()
    }

    private fun decodeBuckets(plain: ByteArray): LinkedHashMap<SecurityStoreBucketId, SecurityStoreStoredBucket> {
        val map = LinkedHashMap<SecurityStoreBucketId, SecurityStoreStoredBucket>()
        DataInputStream(ByteArrayInputStream(plain)).use { s ->
            val ver = s.readInt()
            if (ver != CODEC_VERSION) throw SecurityFailure("storage")
            val count = s.readInt()
            repeat(count) {
                val b = s.readInt()
                val k = s.readUTF()
                val rev = s.readUTF()
                val len = s.readInt()
                val bytes = ByteArray(len).also { s.readFully(it) }
                map[SecurityStoreBucketId(b, k)] = SecurityStoreStoredBucket(b, k, rev, bytes)
            }
        }
        return map
    }

    private fun encodeKeys(map: Map<SecurityStoreKeyId, SecurityStoreStoredKey>): ByteArray {
        val out = ByteArrayOutputStream()
        DataOutputStream(out).use { s ->
            s.writeInt(CODEC_VERSION)
            s.writeInt(map.size)
            for ((id, row) in map) {
                s.writeInt(id.kindNum)
                s.writeUTF(id.slot)
                s.writeInt(row.privateKey.size)
                s.write(row.privateKey)
                s.writeInt(row.publicKey.size)
                s.write(row.publicKey)
            }
        }
        return out.toByteArray()
    }

    private fun decodeKeys(plain: ByteArray): LinkedHashMap<SecurityStoreKeyId, SecurityStoreStoredKey> {
        val map = LinkedHashMap<SecurityStoreKeyId, SecurityStoreStoredKey>()
        DataInputStream(ByteArrayInputStream(plain)).use { s ->
            val ver = s.readInt()
            if (ver != CODEC_VERSION) throw SecurityFailure("storage")
            val count = s.readInt()
            repeat(count) {
                val kind = s.readInt()
                val slot = s.readUTF()
                val privLen = s.readInt()
                val priv = ByteArray(privLen).also { s.readFully(it) }
                val pubLen = s.readInt()
                val pub = ByteArray(pubLen).also { s.readFully(it) }
                map[SecurityStoreKeyId(kind, slot)] = SecurityStoreStoredKey(priv, pub)
            }
        }
        return map
    }

    private fun readFileBytes(file: File): ByteArray {
        onReadBytes?.invoke(file.name)
        return file.readBytes()
    }

    private fun readFileStamp(file: File, writeGen: Long): FileStamp? {
        try {
            val st = Os.stat(file.absolutePath)
            if (st.st_ino != 0L || st.st_size != 0L || st.st_mtime != 0L) {
                val mtimeSec: Long
                val mtimeNsec: Long
                val ctimeSec: Long
                val ctimeNsec: Long
                if (Build.VERSION.SDK_INT >= 27) {
                    mtimeSec = st.st_mtim.tv_sec
                    mtimeNsec = st.st_mtim.tv_nsec
                    ctimeSec = st.st_ctim.tv_sec
                    ctimeNsec = st.st_ctim.tv_nsec
                } else {
                    mtimeSec = st.st_mtime
                    mtimeNsec = (file.lastModified() % 1000L) * 1_000_000L
                    ctimeSec = st.st_ctime
                    ctimeNsec = 0L
                }
                return FileStamp(
                    dev = st.st_dev,
                    ino = st.st_ino,
                    fileKey = null,
                    size = st.st_size,
                    mtimeSec = mtimeSec,
                    mtimeNsec = mtimeNsec,
                    ctimeSec = ctimeSec,
                    ctimeNsec = ctimeNsec,
                    writeGen = writeGen,
                )
            }
        } catch (e: ErrnoException) {
            if (e.errno == OsConstants.ENOENT) return null
        } catch (_: LinkageError) {
            // Robolectric / plain JVM fallback below.
        } catch (_: UnsupportedOperationException) {
            // Robolectric / plain JVM fallback below.
        } catch (_: RuntimeException) {
            // Robolectric shadow without Os.stat support falls back below.
        }
        return try {
            val attrs = Files.readAttributes(file.toPath(), BasicFileAttributes::class.java)
            val fileKey = attrs.fileKey()
            val mtime = attrs.lastModifiedTime().toInstant()
            if (fileKey == null && mtime.nano == 0) return null
            FileStamp(
                dev = 0L,
                ino = 0L,
                fileKey = fileKey,
                size = attrs.size(),
                mtimeSec = mtime.epochSecond,
                mtimeNsec = mtime.nano.toLong(),
                ctimeSec = 0L,
                ctimeNsec = 0L,
                writeGen = writeGen,
            )
        } catch (_: Exception) {
            null
        }
    }

    private fun syncDirectory(directory: File = dir) {
        syncDirectoryOverride?.let {
            it(directory)
            return
        }
        val parent = Os.open(directory.absolutePath, OsConstants.O_RDONLY, 0)
        try {
            Os.fsync(parent)
        } finally {
            Os.close(parent)
        }
    }

    private fun read(f: File, alias: String): ByteArray? {
        if (!f.exists()) return null
        return decrypt(f, alias, readFileBytes(f))
    }

    private fun loadSecretKey(alias: String): SecretKey? =
        if (loadSecretKeyOverride != null) loadSecretKeyOverride.invoke(alias)
        else keyStore().getKey(alias, null) as? SecretKey

    private fun createSecretKey(alias: String, unlockedOnly: Boolean): SecretKey =
        if (createSecretKeyOverride != null) createSecretKeyOverride.invoke(alias, unlockedOnly)
        else newKey(alias, unlockedOnly)

    private fun decrypt(f: File, alias: String, data: ByteArray): ByteArray? {
        if (data.size < 12) throw SecurityFailure("storage")
        val cached = secretKeyCache[alias]
        val key = cached ?: (loadSecretKey(alias) ?: return null).also {
            secretKeyCache[alias] = it
        }
        return try {
            decryptWithKey(f, key, data)
        } catch (e: Exception) {
            if (cached == null || (e !is GeneralSecurityException && e !is java.security.ProviderException)) throw e
            secretKeyCache.remove(alias)
            val reloaded = (loadSecretKey(alias) ?: return null).also {
                secretKeyCache[alias] = it
            }
            decryptWithKey(f, reloaded, data)
        }
    }

    private fun decryptWithKey(f: File, key: SecretKey, data: ByteArray): ByteArray {
        val c = Cipher.getInstance("AES/GCM/NoPadding")
        c.init(Cipher.DECRYPT_MODE, key, GCMParameterSpec(128, data, 0, 12))
        onDecrypt?.invoke(f.name)
        return c.doFinal(data, 12, data.size - 12)
    }

    private fun write(f: File, alias: String, plain: ByteArray, unlockedOnly: Boolean): ByteArray {
        val cached = secretKeyCache[alias]
        val key = cached ?: (loadSecretKey(alias) ?: createSecretKey(alias, unlockedOnly)).also {
            secretKeyCache[alias] = it
        }
        val payload = try {
            encryptWithKey(key, plain)
        } catch (e: Exception) {
            if (cached == null || (e !is GeneralSecurityException && e !is java.security.ProviderException)) throw e
            secretKeyCache.remove(alias)
            val reloaded = (loadSecretKey(alias) ?: createSecretKey(alias, unlockedOnly)).also {
                secretKeyCache[alias] = it
            }
            encryptWithKey(reloaded, plain)
        }
        val tmp = File(f.parentFile, f.name + ".tmp")
        try {
            FileOutputStream(tmp).use { out ->
                out.write(payload)
                out.fd.sync()
            }
            check(tmp.renameTo(f)) { "Unable to persist security file" }
            syncDirectory(f.parentFile!!)
        } finally {
            tmp.delete()
        }
        return payload
    }

    private fun encryptWithKey(key: SecretKey, plain: ByteArray): ByteArray {
        val c = Cipher.getInstance("AES/GCM/NoPadding")
        c.init(Cipher.ENCRYPT_MODE, key)
        return c.iv + c.doFinal(plain)
    }

    private fun newKey(alias: String, unlockedOnly: Boolean): SecretKey {
        val b = KeyGenParameterSpec.Builder(
            alias,
            KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT,
        )
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256)
        if (unlockedOnly && Build.VERSION.SDK_INT >= 28) b.setUnlockedDeviceRequired(true)
        val g = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
        g.init(b.build())
        return g.generateKey()
    }

    private fun keyStore() = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }

    companion object {
        private val SECURITY_LOCK = Any()
        private val secretKeyCache = HashMap<String, SecretKey>()
        private val bucketsWriteGen = AtomicLong(0L)
        private val keysWriteGen = AtomicLong(0L)
        private val notifyWriteGen = AtomicLong(0L)
        private const val CODEC_VERSION = 1
        private const val ACCOUNT_ALIAS = "ra-account-unlocked-v2"
        private const val NOTIFY_ALIAS = "ra-notify"
        private val LEGACY_FILES = listOf(
            "account-v2.bin",
            "notify.bin",
            "login-token.bin",
            "security-v3.bin",
            "security-operation.bin",
            "registration-intent.bin",
            "security-v2.bin",
            "security-removals-v2.bin",
            "security-history-v2",
            "recovery-pending.bin",
            "security-v3.lock",
        )
    }
}
