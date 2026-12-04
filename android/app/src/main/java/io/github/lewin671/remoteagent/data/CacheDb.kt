package io.github.lewin671.remoteagent.data

import android.content.Context
import android.util.Log
import androidx.room.Dao
import androidx.room.Database
import androidx.room.Entity
import androidx.room.Insert
import androidx.room.OnConflictStrategy
import androidx.room.Query
import androidx.room.Room
import androidx.room.RoomDatabase
import androidx.room.Transaction
import androidx.sqlite.db.SupportSQLiteDatabase
import androidx.sqlite.db.SupportSQLiteOpenHelper
import androidx.sqlite.db.framework.FrameworkSQLiteOpenHelperFactory
import io.github.lewin671.remoteagent.core.CACHE_EVENT_PAGE
import io.github.lewin671.remoteagent.core.CacheBlobKeys
import io.github.lewin671.remoteagent.core.CipherCache
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.util.concurrent.atomic.AtomicBoolean

// The cache holds what the server sent, as it was sent: routing fields and
// envelopes. Nothing decrypted is written to disk.

@Entity(tableName = "machines", primaryKeys = ["id"])
class MachineRow(val id: String, val data: ByteArray)

@Entity(tableName = "sessions", primaryKeys = ["id"])
class SessionRow(val id: String, val machineId: String, val data: ByteArray, val listed: Boolean = true)

@Entity(tableName = "events", primaryKeys = ["sessionId", "seq"])
class EventRow(val sessionId: String, val seq: Long, val data: ByteArray)

class EventSize(val sessionId: String, val bytes: Long)

/** Losing these timestamps only changes eviction order, never cached ciphertext. */
class EventAccess(context: Context) {
    private val prefs = context.getSharedPreferences("event-access", Context.MODE_PRIVATE)

    fun times(): Map<String, Long> = prefs.all.mapNotNull { (sid, time) -> (time as? Long)?.let { sid to it } }.toMap()
    fun opened(sid: String, now: Long) { prefs.edit().putLong(sid, now).apply() }
    fun remove(sid: String) { prefs.edit().remove(sid).apply() }
    fun retain(sessions: Set<String>) {
        val stale = prefs.all.keys - sessions
        if (stale.isNotEmpty()) prefs.edit().apply { stale.forEach { remove(it) } }.apply()
    }
    fun clear() { prefs.edit().clear().apply() }
}

/** A sealed object kept by name, e.g. the account's project preferences as the server sent them. */
@Entity(tableName = "blobs", primaryKeys = ["name"])
class BlobRow(val name: String, val data: ByteArray)

@Dao
interface CacheDao {
    @Query("SELECT * FROM blobs WHERE name = :name") suspend fun blob(name: String): BlobRow?
    @Query("SELECT * FROM blobs WHERE name = :name") fun blobSync(name: String): BlobRow?
    @Insert(onConflict = OnConflictStrategy.REPLACE) suspend fun put(b: BlobRow)
    @Insert(onConflict = OnConflictStrategy.REPLACE) fun putSync(b: BlobRow)
    @Query(
        "SELECT EXISTS(SELECT 1 FROM machines) " +
            "OR EXISTS(SELECT 1 FROM sessions) " +
            "OR EXISTS(SELECT 1 FROM events) " +
            "OR EXISTS(SELECT 1 FROM blobs)"
    )
    fun hasAnyCachedDataSync(): Boolean
    @Query("DELETE FROM blobs WHERE name = :name") suspend fun deleteBlob(name: String)
    @Query("SELECT * FROM machines") suspend fun machines(): List<MachineRow>
    @Query("SELECT * FROM sessions WHERE listed = 1") suspend fun sessions(): List<SessionRow>
    @Query("SELECT * FROM events WHERE sessionId = :sid ORDER BY seq") suspend fun events(sid: String): List<EventRow>
    // A seq is unsigned; SQLite holds its bit pattern, so the upper half sorts below zero.
    @Query("SELECT * FROM events WHERE sessionId = :sid AND seq < 0 ORDER BY seq DESC LIMIT :limit")
    suspend fun newestHigh(sid: String, limit: Int): List<EventRow>
    @Query("SELECT * FROM events WHERE sessionId = :sid AND seq > 0 ORDER BY seq DESC LIMIT :limit")
    suspend fun newestLow(sid: String, limit: Int): List<EventRow>
    @Query("SELECT * FROM events WHERE sessionId = :sid AND seq > :after AND seq > 0 ORDER BY seq LIMIT :limit")
    suspend fun pageLow(sid: String, after: Long, limit: Int): List<EventRow>
    @Query("SELECT * FROM events WHERE sessionId = :sid AND seq > :after AND seq < 0 ORDER BY seq LIMIT :limit")
    suspend fun pageHigh(sid: String, after: Long, limit: Int): List<EventRow>
    @Query("SELECT * FROM events WHERE sessionId = :sid AND seq < 0 ORDER BY seq LIMIT :limit")
    suspend fun firstHigh(sid: String, limit: Int): List<EventRow>
    @Query("SELECT * FROM events WHERE sessionId = :sid AND seq > 0 AND seq < :before ORDER BY seq DESC LIMIT :limit")
    suspend fun beforeLow(sid: String, before: Long, limit: Int): List<EventRow>
    @Query("SELECT * FROM events WHERE sessionId = :sid AND seq < 0 AND seq < :before ORDER BY seq DESC LIMIT :limit")
    suspend fun beforeHigh(sid: String, before: Long, limit: Int): List<EventRow>
    @Insert(onConflict = OnConflictStrategy.REPLACE) suspend fun put(m: MachineRow)
    @Insert(onConflict = OnConflictStrategy.REPLACE) suspend fun put(s: SessionRow)
    @Insert(onConflict = OnConflictStrategy.IGNORE) suspend fun putIfAbsent(s: SessionRow)
    @Query("UPDATE sessions SET listed = 0 WHERE id = :id") suspend fun unlist(id: String)
    @Insert(onConflict = OnConflictStrategy.IGNORE) suspend fun put(e: List<EventRow>)
    @Query("SELECT sessionId, SUM(LENGTH(data)) AS bytes FROM events GROUP BY sessionId") suspend fun eventSizes(): List<EventSize>
    @Query("SELECT id FROM sessions UNION SELECT sessionId FROM events") suspend fun cachedSessionIds(): List<String>
    @Query("DELETE FROM machines WHERE id = :id") suspend fun deleteMachine(id: String)
    @Query("DELETE FROM sessions WHERE id = :id") suspend fun deleteSession(id: String)
    @Query("DELETE FROM events WHERE sessionId = :sid") suspend fun deleteEvents(sid: String)
    @Query("SELECT id FROM sessions WHERE machineId = :mid") suspend fun sessionsOf(mid: String): List<String>

    @Transaction
    suspend fun trimEvents(budget: Long, open: Set<String>, openedAt: Map<String, Long>): Boolean {
        // SQLite measures BLOB lengths without loading the ciphertext into memory.
        val sessions = eventSizes().sortedWith(compareBy<EventSize> { openedAt[it.sessionId] ?: Long.MIN_VALUE }.thenBy { it.sessionId })
        var total = sessions.sumOf { it.bytes }
        var evicted = false
        for (session in sessions) {
            if (total <= budget) break
            if (session.sessionId in open) continue
            deleteEvents(session.sessionId)
            deleteBlob(CacheBlobKeys.snapshot(session.sessionId))
            total -= session.bytes
            evicted = true
        }
        return evicted
    }

    // Listed sessions are the listing's first page (architecture §8). An
    // unlisted row still identifies the owner of any retained events.
    @Transaction
    suspend fun removeMachine(id: String) {
        for (sid in sessionsOf(id)) {
            deleteEvents(sid)
            deleteBlob(CacheBlobKeys.snapshot(sid))
            deleteSession(sid)
        }
        deleteMachine(id)
        deleteBlob(CacheBlobKeys.schedule(id))
        for (key in CacheBlobKeys.usageKeys(id)) deleteBlob(key)
    }

    @Transaction
    suspend fun removeSession(id: String) {
        deleteEvents(id)
        deleteBlob(CacheBlobKeys.snapshot(id))
        deleteSession(id)
    }
}

@Database(entities = [MachineRow::class, SessionRow::class, EventRow::class, BlobRow::class], version = 3)
abstract class CacheDb : RoomDatabase() {
    abstract fun dao(): CacheDao
    private val maintenanceLock = Mutex()

    suspend fun reclaimSpace() = withContext(Dispatchers.IO) {
        maintenanceLock.withLock {
            if (openHelper.databaseName != null) {
                val db = openHelper.writableDatabase
                val mode = db.query("PRAGMA auto_vacuum").use { it.moveToFirst(); it.getInt(0) }
                if (mode != 1) {
                    // Existing files need one rewrite, after an eviction rather than at startup.
                    db.execSQL("PRAGMA auto_vacuum=FULL")
                    db.execSQL("VACUUM")
                }
            }
        }
    }

    suspend fun ensureAccountOwner(accountOwner: String): Boolean = withContext(Dispatchers.IO) {
        val expected = accountOwner.toByteArray(Charsets.UTF_8)
        maintenanceLock.withLock {
            runInTransaction<Boolean> {
                val current = dao().blobSync(ACCOUNT_OWNER_BLOB_KEY)?.data
                if (current != null && current.contentEquals(expected)) {
                    return@runInTransaction false
                }
                val cleared = current != null || dao().hasAnyCachedDataSync()
                if (cleared) {
                    clearAllTables()
                }
                dao().putSync(BlobRow(ACCOUNT_OWNER_BLOB_KEY, expected))
                cleared
            }
        }
    }

    companion object {
        const val NAME = "cache.db"
        private const val ACCOUNT_OWNER_BLOB_KEY = "__account_owner__"

        fun open(context: Context): CacheDb {
            var disk: CacheDb? = null
            return try {
                // Cache is rebuildable ciphertext (AGENTS.md 「不写兼容逻辑」): Room's
                // fallbackToDestructiveMigration(true) wipes and recreates on any schema
                // version mismatch (upgrade or downgrade), matching Web and iOS.
                disk = diskBuilder(context).build()
                disk.openHelper.writableDatabase
                disk
            } catch (e: Exception) {
                runCatching { disk?.close() }
                Log.w("remote-agent", "event cache unavailable; using memory: ${e.javaClass.simpleName}")
                Room.inMemoryDatabaseBuilder(context, CacheDb::class.java).build().also {
                    it.openHelper.writableDatabase
                }
            }
        }

        private fun diskBuilder(context: Context) = Room.databaseBuilder(context, CacheDb::class.java, NAME)
            .fallbackToDestructiveMigration(true)
            .openHelperFactory { config ->
                val callback = config.callback
                val configured = object : SupportSQLiteOpenHelper.Callback(callback.version) {
                    override fun onConfigure(db: SupportSQLiteDatabase) {
                        callback.onConfigure(db)
                        // Configure fresh files before Room creates any tables; no rewrite needed.
                        if (db.version == 0) db.execSQL("PRAGMA auto_vacuum=FULL")
                    }
                    override fun onCreate(db: SupportSQLiteDatabase) = callback.onCreate(db)
                    override fun onUpgrade(db: SupportSQLiteDatabase, oldVersion: Int, newVersion: Int) = callback.onUpgrade(db, oldVersion, newVersion)
                    override fun onDowngrade(db: SupportSQLiteDatabase, oldVersion: Int, newVersion: Int) = callback.onDowngrade(db, oldVersion, newVersion)
                    override fun onOpen(db: SupportSQLiteDatabase) = callback.onOpen(db)
                    override fun onCorruption(db: SupportSQLiteDatabase) = callback.onCorruption(db)
                }
                FrameworkSQLiteOpenHelperFactory().create(
                    SupportSQLiteOpenHelper.Configuration.builder(config.context)
                        .name(config.name)
                        .callback(configured)
                        .noBackupDirectory(config.useNoBackupDirectory)
                        .allowDataLossOnRecovery(config.allowDataLossOnRecovery)
                        .build(),
                )
            }
    }
}

/** The budget counts serialized ciphertext, like the web cache; SQLite adds page/index overhead. */
class RoomCache(
    private val dao: CacheDao,
    private val access: EventAccess,
    private val images: ImageEnvelopes? = null,
    parentScope: CoroutineScope = CoroutineScope(Dispatchers.IO),
    private val budget: Long = 256L * 1024 * 1024,
    private val clock: () -> Long = System::currentTimeMillis,
    private val reclaim: suspend () -> Unit = {},
) : CipherCache {
    private val scope = CoroutineScope(parentScope.coroutineContext + SupervisorJob(parentScope.coroutineContext[kotlinx.coroutines.Job]))
    private val lock = Mutex()
    private val imageWriteLock = Mutex()
    private val open: MutableSet<String> = java.util.concurrent.ConcurrentHashMap.newKeySet()
    private val trims = Channel<Unit>(Channel.CONFLATED)
    private val closed = AtomicBoolean(false)
    private val trimJob: Job = scope.launch {
        for (request in trims) {
            delay(1000)
            while (trims.tryReceive().isSuccess) { /* Coalesce appends during the delay. */ }
            try {
                val evicted = lock.withLock {
                    if (closed.get()) return@launch
                    val evicted = dao.trimEvents(budget, open, access.times())
                    access.retain(dao.cachedSessionIds().toSet() + open)
                    evicted
                }
                // WAL readers and cache reads must not wait on our mutex for the rewrite.
                if (evicted && !closed.get()) reclaim()
            } catch (e: Exception) {
                if (e is CancellationException) throw e
                Log.w("remote-agent", "event cache maintenance failed: ${e.javaClass.simpleName}")
            }
        }
    }

    init {
        trims.trySend(Unit)
    }

    override fun close() {
        closed.set(true)
        trims.close()
        scope.cancel()
    }

    override suspend fun closeAndDrain() {
        closed.set(true)
        trims.close()
        scope.cancel()
        trimJob.join()
        lock.withLock {
            open.clear()
        }
        imageWriteLock.withLock {}
    }

    override fun pinSessionOpen(sessionId: String) {
        if (!closed.get() && sessionId.isNotEmpty()) {
            open.add(sessionId)
        }
    }

    override suspend fun setSessionOpen(sessionId: String, open: Boolean) = lock.withLock {
        if (closed.get()) return@withLock
        if (open) {
            this.open.add(sessionId)
            access.opened(sessionId, clock())
        } else {
            this.open.remove(sessionId)
            trims.trySend(Unit)
        }
        Unit
    }

    override suspend fun image(key: String): ByteArray? {
        if (closed.get()) return null
        return kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) {
            if (closed.get()) null else images?.get(key)
        }
    }
    override suspend fun putImage(key: String, envelope: ByteArray) = imageWriteLock.withLock {
        if (!closed.get()) {
            kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) { images?.put(key, envelope) }
        }
        Unit
    }
    override suspend fun machines(): List<ByteArray> = lock.withLock {
        if (closed.get()) return@withLock emptyList()
        dao.machines().mapNotNull { it.data.takeIf { b -> b.isNotEmpty() } }
    }
    override suspend fun sessions(): List<ByteArray> = lock.withLock {
        if (closed.get()) return@withLock emptyList()
        dao.sessions().mapNotNull { it.data.takeIf { b -> b.isNotEmpty() } }
    }
    // Pure unsigned uint64 range queries returning opaque stored-event bytes in ascending order;
    // clientcore enforces ordering, deduplication, and contiguous gap truncation.
    override suspend fun newestEvents(sessionId: String, limit: Int): List<ByteArray> = lock.withLock {
        if (closed.get()) return@withLock emptyList()
        val cap = if (limit > 0) limit else CACHE_EVENT_PAGE
        val rows = dao.newestHigh(sessionId, cap).toMutableList()
        if (rows.size < cap) rows += dao.newestLow(sessionId, cap - rows.size)
        if (rows.isNotEmpty()) access.opened(sessionId, clock())
        rows.asReversed().mapNotNull { it.data.takeIf { b -> b.isNotEmpty() } }
    }
    override suspend fun eventPage(sessionId: String, afterSeq: Long, limit: Int): List<ByteArray> = lock.withLock {
        if (closed.get()) return@withLock emptyList()
        val cap = if (limit > 0) limit else CACHE_EVENT_PAGE
        val rows = if (afterSeq < 0) dao.pageHigh(sessionId, afterSeq, cap) else {
            val low = dao.pageLow(sessionId, afterSeq, cap)
            if (low.size < cap) low + dao.firstHigh(sessionId, cap - low.size)
            else low
        }
        rows.mapNotNull { it.data.takeIf { b -> b.isNotEmpty() } }
    }
    override suspend fun eventsBefore(sessionId: String, beforeSeq: Long, limit: Int): List<ByteArray> = lock.withLock {
        if (closed.get() || java.lang.Long.compareUnsigned(beforeSeq, 1L) <= 0 || limit <= 0) return@withLock emptyList()
        val rows = if (beforeSeq > 0L) {
            dao.beforeLow(sessionId, beforeSeq, limit)
        } else {
            val high = dao.beforeHigh(sessionId, beforeSeq, limit)
            if (high.size < limit) high + dao.newestLow(sessionId, limit - high.size) else high
        }
        rows.asReversed().mapNotNull { it.data.takeIf { b -> b.isNotEmpty() } }
    }
    override suspend fun putMachine(id: String, raw: ByteArray) = lock.withLock {
        if (!closed.get() && id.isNotEmpty() && raw.isNotEmpty()) dao.put(MachineRow(id, raw))
    }
    override suspend fun putSession(sessionId: String, machineId: String, raw: ByteArray) = lock.withLock {
        if (!closed.get() && sessionId.isNotEmpty() && raw.isNotEmpty()) dao.put(SessionRow(sessionId, machineId, raw, listed = true))
    }
    override suspend fun putEvents(sessionId: String, rows: List<Pair<Long, ByteArray>>) = lock.withLock {
        if (closed.get()) return@withLock
        val valid = rows.mapNotNull { (seq, raw) ->
            if (seq == 0L || raw.isEmpty()) null else EventRow(sessionId, seq, raw)
        }
        if (valid.isNotEmpty()) {
            dao.put(valid)
            trims.trySend(Unit)
        }
        Unit
    }
    override suspend fun dropEvents(sessionId: String) = lock.withLock {
        if (closed.get()) return@withLock
        dao.deleteEvents(sessionId)
        dao.deleteBlob(CacheBlobKeys.snapshot(sessionId))
    }
    override suspend fun dropMachineEventCaches(machineId: String) = lock.withLock {
        if (closed.get()) return@withLock
        for (sid in dao.sessionsOf(machineId)) {
            dao.deleteEvents(sid)
            dao.deleteBlob(CacheBlobKeys.snapshot(sid))
            access.remove(sid)
        }
    }
    override suspend fun removeMachine(id: String) = lock.withLock {
        if (closed.get()) return@withLock
        val sessions = dao.sessionsOf(id)
        dao.removeMachine(id)
        sessions.forEach {
            this.open.remove(it)
            access.remove(it)
        }
    }
    override suspend fun removeSession(id: String) = lock.withLock {
        if (closed.get()) return@withLock
        dao.removeSession(id)
        this.open.remove(id)
        access.remove(id)
    }
    override suspend fun unlistSession(id: String) = lock.withLock {
        if (!closed.get()) dao.unlist(id)
    }
    override suspend fun keepOwner(sessionId: String, machineId: String) = lock.withLock {
        if (!closed.get() && sessionId.isNotEmpty() && machineId.isNotEmpty()) {
            dao.putIfAbsent(SessionRow(sessionId, machineId, ByteArray(0), listed = false))
        }
    }
    override suspend fun removeBlob(name: String) = lock.withLock {
        if (!closed.get()) dao.deleteBlob(name)
    }
    override suspend fun blob(name: String): ByteArray? = lock.withLock {
        if (closed.get()) return@withLock null
        dao.blob(name)?.data
    }
    override suspend fun putBlob(name: String, data: ByteArray) = lock.withLock {
        if (!closed.get()) dao.put(BlobRow(name, data))
    }
}
