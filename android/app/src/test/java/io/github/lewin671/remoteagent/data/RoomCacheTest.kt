package io.github.lewin671.remoteagent.data

import android.app.Application
import android.content.Context
import android.content.ContextWrapper
import android.database.sqlite.SQLiteDatabase
import android.os.Looper
import androidx.room.Room
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.CACHE_EVENT_PAGE
import io.github.lewin671.remoteagent.core.CacheBlobKeys
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.async
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.test.StandardTestDispatcher
import java.io.File
import java.util.concurrent.Executor
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

@OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], application = Application::class)
class RoomCacheTest {
    private val databases = mutableListOf<CacheDb>()
    private val caches = mutableListOf<RoomCache>()
    private val access get() = EventAccess(RuntimeEnvironment.getApplication())
    private var now = 0L
    private fun TestScope.database(): CacheDb = Room.inMemoryDatabaseBuilder(
        RuntimeEnvironment.getApplication(), CacheDb::class.java,
    ).setQueryCoroutineContext(StandardTestDispatcher(testScheduler))
        .allowMainThreadQueries().build().also { databases += it }

    private fun TestScope.cache(dao: CacheDao, budget: Long, reclaim: suspend () -> Unit = {}): RoomCache =
        RoomCache(dao, access, parentScope = backgroundScope, budget = budget, clock = { now }, reclaim = reclaim)
            .also { caches += it }

    @Test fun removingAComputerClearsItsSignedScheduleSnapshotOnly() = runTest {
        val c=cache(database().dao(),1024)
        c.putBlob("schedule:removed",byteArrayOf(1));c.putBlob("schedule:retained",byteArrayOf(2))
        c.removeMachine("removed")
        assertNull(c.blob("schedule:removed"));assertArrayEquals(byteArrayOf(2),c.blob("schedule:retained"))
    }

    // Opaque non-protobuf payloads with seq embedded in the first 8 bytes for assertions,
    // proving RoomCache never parses or re-encodes wire protobuf messages.
    private fun payload(seq: Long): ByteArray = ByteArray(64) { 7 }.also {
        for (i in 0 until 8) it[i] = ((seq ushr (i * 8)) and 0xff).toByte()
    }
    private fun event(seq: Long): Pair<Long, ByteArray> = seq to payload(seq)
    private fun seqOf(raw: ByteArray): Long {
        var v = 0L
        for (i in 0 until 8) v = v or ((raw[i].toLong() and 0xff) shl (i * 8))
        return v
    }
    private val bytes = 64L
    private suspend fun RoomCache.seed(sid: String, openedAt: Long) {
        now = openedAt
        putSession(sid, "machine", "session:$sid".toByteArray())
        putEvents(sid, listOf(event(1), event(2)))
        newestEvents(sid)
    }
    private fun TestScope.trim() { advanceTimeBy(1000); runCurrent() }

    private fun existingDatabase(version: Int = 3): SQLiteDatabase {
        val context = RuntimeEnvironment.getApplication()
        context.deleteDatabase(CacheDb.NAME)
        val schema = JSONObject(File(System.getProperty("cacheSchemas"),
            "io.github.lewin671.remoteagent.data.CacheDb/$version.json").readText()).getJSONObject("database")
        return context.openOrCreateDatabase(CacheDb.NAME, 0, null).apply {
            execSQL("PRAGMA auto_vacuum=NONE")
            execSQL("VACUUM")
            val entities = schema.getJSONArray("entities")
            for (i in 0 until entities.length()) {
                val entity = entities.getJSONObject(i)
                execSQL(entity.getString("createSql").replace("\${TABLE_NAME}", entity.getString("tableName")))
            }
            val setup = schema.getJSONArray("setupQueries")
            for (i in 0 until setup.length()) execSQL(setup.getString(i))
            this.version = version
            // Match Room's default journal mode on this device.
            assertTrue(enableWriteAheadLogging())
        }
    }

    private fun SQLiteDatabase.putEvents(sid: String) {
        for (seq in 1L..2L) execSQL("INSERT INTO events VALUES (?, ?, ?)", arrayOf(sid, seq, payload(seq)))
    }

    @After fun cleanup() {
        caches.forEach { it.close() }
        access.clear()
        databases.forEach { it.close() }
        RuntimeEnvironment.getApplication().deleteDatabase(CacheDb.NAME)
    }

    @Test fun budgetEvictsWholeLeastRecentlyOpenedSessionsAndCountsDuplicatesOnce() = runTest {
        val dao = database().dao()
        val cache = cache(dao, 4 * bytes)
        cache.seed("a", 10)
        cache.seed("b", 20)
        cache.seed("c", 30)
        now = 40
        // Appending is not opening. Duplicate deliveries must not inflate the budget.
        cache.putEvents("a", listOf(event(2), event(3)))
        cache.putEvents("b", listOf(event(1), event(2)))
        trim()
        assertTrue(dao.events("a").isEmpty())
        assertEquals(listOf(1L, 2L), dao.events("b").map { it.seq })
        assertEquals(listOf(1L, 2L), dao.events("c").map { it.seq })
        assertEquals(4 * bytes, dao.eventSizes().sumOf { it.bytes })
        assertEquals(3, cache.sessions().size) // Eviction must not remove the listing.
        assertNull(dao.eventSizes().find { it.sessionId == "a" })
    }

    @Test fun reopeningInMemoryProtectsAnOversizedCurrentSessionUntilItCloses() = runTest {
        val dao = database().dao()
        val cache = cache(dao, bytes)
        cache.seed("current", 10)
        cache.seed("other", 20)
        now = 30
        cache.setSessionOpen("current", true)
        trim()
        assertEquals(2, dao.events("current").size)
        assertEquals(30L, access.times()["current"])
        assertTrue(dao.events("other").isEmpty())
        cache.setSessionOpen("current", false)
        trim()
        assertTrue(dao.events("current").isEmpty())
        assertEquals(0L, dao.eventSizes().sumOf { it.bytes })
    }

    @Test fun accessOrderSurvivesCacheRestartAndListingUpdates() = runTest {
        val dao = database().dao()
        val old = cache(dao, Long.MAX_VALUE)
        old.seed("a", 10)
        old.seed("b", 20)
        now = 30
        old.newestEvents("a")
        old.putSession("a", "machine", "session:a-updated".toByteArray())
        old.close()
        cache(dao, 2 * bytes) // Startup must trim without any append.
        trim()
        assertEquals(2, dao.events("a").size)
        assertTrue(dao.events("b").isEmpty())
    }

    @Test fun trimPrunesOnlyAccessTimesWithNoRetainedSessionOrEvents() = runTest {
        val dao = database().dao()
        val cache = cache(dao, Long.MAX_VALUE)
        cache.seed("listed", 10)
        cache.dropEvents("listed")
        cache.seed("unlisted", 20)
        cache.unlistSession("unlisted")
        now = 30
        cache.putEvents("events-only", listOf(event(1)))
        cache.newestEvents("events-only")
        access.opened("gone", 30)
        cache.setSessionOpen("current", true)
        trim()
        assertEquals(setOf("listed", "unlisted", "events-only", "current"), access.times().keys)
        cache.setSessionOpen("current", false)
        cache.dropEvents("events-only")
        trim()
        assertEquals(setOf("listed", "unlisted"), access.times().keys)
    }

    @Test fun losingAccessTimesOnlyChangesEvictionOrder() = runTest {
        val dao = database().dao()
        val old = cache(dao, Long.MAX_VALUE)
        old.seed("a", 20)
        old.seed("b", 10)
        old.close()
        access.clear()
        assertEquals(listOf(1L, 2L), dao.events("a").map { seqOf(it.data) })
        assertEquals(4 * bytes, dao.eventSizes().sumOf { it.bytes })
        cache(dao, 2 * bytes)
        trim()
        // Missing timestamps tie deterministically by session ID.
        assertTrue(dao.events("a").isEmpty())
        assertEquals(listOf(1L, 2L), dao.events("b").map { seqOf(it.data) })
    }

    @Test fun evictedSessionWithNewTailRestoresWhatIsCachedForTheHistoryToFill() = runTest {
        val dao = database().dao()
        val cache = cache(dao, 2 * bytes)
        cache.seed("a", 10)
        dao.trimEvents(0, emptySet(), emptyMap())
        assertTrue(cache.newestEvents("a").isEmpty())
        // The engine still holding a in memory can append after eviction. The rows come back
        // with their gap; the history opens each and fetches what is missing.
        cache.putEvents("a", listOf(event(3), event(4)))
        assertEquals(listOf(3L, 4L), cache.newestEvents("a").map(::seqOf))
        // Relay pages refill from zero, preserving the already cached tail.
        cache.putEvents("a", listOf(event(1)))
        assertEquals(listOf(1L, 3L, 4L), cache.newestEvents("a").map(::seqOf))
        cache.putEvents("a", listOf(event(2), event(3), event(4)))
        assertEquals((1L..4L).toList(), cache.newestEvents("a").map(::seqOf))
        assertEquals(4 * bytes, dao.eventSizes().find { it.sessionId == "a" }!!.bytes)
    }

    @Test fun eventsAreReadInBoundedPagesInUnsignedOrder() = runTest {
        val dao = database().dao()
        val cache = cache(dao, Long.MAX_VALUE)
        val high = listOf(Long.MIN_VALUE, -2L, -1L) // 2^63, 2^64 - 2, 2^64 - 1 as unsigned.
        val seqs = (1L..300L) + high
        cache.putEvents("a", seqs.map { event(it) })
        cache.putEvents("b", (1L..5L).map { event(it) })
        now = 40
        val newest = cache.newestEvents("a").map(::seqOf)
        assertEquals(seqs.takeLast(CACHE_EVENT_PAGE), newest)
        assertEquals(40L, access.times()["a"])
        val pages = mutableListOf<List<Long>>()
        var after = 0L
        while (true) {
            val page = cache.eventPage("a", after).map(::seqOf)
            if (page.isEmpty()) break
            assertTrue(page.size <= CACHE_EVENT_PAGE)
            pages += page
            after = page.last()
        }
        assertEquals(seqs, pages.flatten())
        assertEquals(listOf(CACHE_EVENT_PAGE, CACHE_EVENT_PAGE, 300 - 2 * CACHE_EVENT_PAGE + 3), pages.map { it.size })
        assertEquals(listOf(-1L), cache.eventPage("a", -2L).map(::seqOf))
        assertTrue(cache.eventPage("a", -1L).isEmpty())
        assertEquals((1L..5L).toList(), cache.newestEvents("b").map(::seqOf))
    }

    @Test fun unsignedSeqBoundariesAndEventsBeforeReturnRawRangeWithoutGapTruncation() = runTest {
        val dao = database().dao()
        val cache = cache(dao, Long.MAX_VALUE)
        val seqs = listOf(
            1L,
            3L,
            Long.MAX_VALUE - 1L,
            Long.MAX_VALUE,
            Long.MIN_VALUE,
            Long.MIN_VALUE + 2L,
            -2L,
            -1L,
        )
        // seq == 0 and empty payloads must be ignored.
        cache.putEvents("s", listOf(0L to payload(0L), 5L to ByteArray(0)) + seqs.map(::event))

        assertEquals(listOf(Long.MIN_VALUE, Long.MIN_VALUE + 2L, -2L, -1L), cache.newestEvents("s", 4).map(::seqOf))
        assertEquals(listOf(Long.MAX_VALUE, Long.MIN_VALUE, Long.MIN_VALUE + 2L, -2L, -1L), cache.newestEvents("s", 5).map(::seqOf))

        assertEquals(listOf(1L, 3L, Long.MAX_VALUE - 1L), cache.eventPage("s", 0L, 3).map(::seqOf))
        assertEquals(listOf(Long.MAX_VALUE, Long.MIN_VALUE, Long.MIN_VALUE + 2L), cache.eventPage("s", Long.MAX_VALUE - 1L, 3).map(::seqOf))
        assertEquals(listOf(Long.MIN_VALUE, Long.MIN_VALUE + 2L, -2L), cache.eventPage("s", Long.MAX_VALUE, 3).map(::seqOf))
        assertEquals(listOf(-1L), cache.eventPage("s", -2L, 10).map(::seqOf))
        assertTrue(cache.eventPage("s", -1L, 10).isEmpty())

        // eventsBefore is a pure unsigned range query: gaps are preserved for clientcore to truncate.
        assertEquals(listOf(Long.MAX_VALUE, Long.MIN_VALUE, Long.MIN_VALUE + 2L, -2L), cache.eventsBefore("s", -1L, 4).map(::seqOf))
        assertEquals(listOf(3L, Long.MAX_VALUE - 1L, Long.MAX_VALUE), cache.eventsBefore("s", Long.MIN_VALUE, 3).map(::seqOf))
        assertEquals(listOf(1L, 3L), cache.eventsBefore("s", Long.MAX_VALUE - 1L, 5).map(::seqOf))
        assertTrue(cache.eventsBefore("s", 1L, 5).isEmpty())
        assertTrue(cache.eventsBefore("s", 0L, 5).isEmpty())
        assertTrue(cache.eventsBefore("s", -1L, 0).isEmpty())
    }

    @Test fun keyedCrudUnlistAndKeepOwnerPreserveEventsAndCleanByMachine() = runTest {
        val dao = database().dao()
        val cache = cache(dao, Long.MAX_VALUE)
        val m1Bytes = byteArrayOf(0xde.toByte(), 0xad.toByte(), 0x01)
        val m2Bytes = byteArrayOf(0xbe.toByte(), 0xef.toByte(), 0x02)
        cache.putMachine("m1", m1Bytes)
        cache.putMachine("m2", m2Bytes)
        assertEquals(2, cache.machines().size)
        val m1Updated = byteArrayOf(0xca.toByte(), 0xfe.toByte(), 0x03)
        cache.putMachine("m1", m1Updated)
        assertTrue(cache.machines().any { it.contentEquals(m1Updated) })
        assertFalse(cache.machines().any { it.contentEquals(m1Bytes) })

        val listedRaw = byteArrayOf(11, 22, 33)
        val unlistedRaw = byteArrayOf(44, 55, 66)
        val otherRaw = byteArrayOf(77, 88, 99)
        cache.putSession("s-listed", "m1", listedRaw)
        cache.putSession("s-unlisted", "m1", unlistedRaw)
        cache.keepOwner("s-owner", "m1")
        // keepOwner must not overwrite an existing listed session.
        cache.keepOwner("s-listed", "m1")
        cache.putSession("s-other", "m2", otherRaw)

        for (sid in listOf("s-listed", "s-unlisted", "s-owner", "s-other")) {
            cache.putEvents(sid, listOf(event(1)))
            cache.putBlob(CacheBlobKeys.snapshot(sid), "snap:$sid".toByteArray())
        }
        cache.unlistSession("s-unlisted")

        // Bootstrap sessions() returns only listed sessions; unlist preserves events and snapshot.
        val listedSessions = cache.sessions()
        assertEquals(2, listedSessions.size)
        assertTrue(listedSessions.any { it.contentEquals(listedRaw) })
        assertTrue(listedSessions.any { it.contentEquals(otherRaw) })
        assertEquals(listOf(1L), cache.newestEvents("s-unlisted").map(::seqOf))
        assertArrayEquals("snap:s-unlisted".toByteArray(), cache.blob(CacheBlobKeys.snapshot("s-unlisted")))

        // dropMachineEventCaches covers listed, unlisted, and keepOwner-only sessions for m1 only.
        cache.dropMachineEventCaches("m1")
        for (sid in listOf("s-listed", "s-unlisted", "s-owner")) {
            assertTrue(dao.events(sid).isEmpty())
            assertNull(cache.blob(CacheBlobKeys.snapshot(sid)))
        }
        assertEquals(1, dao.events("s-other").size)
        assertNotNull(cache.blob(CacheBlobKeys.snapshot("s-other")))
        // Listed session row itself remains until removeMachine.
        assertEquals(2, cache.sessions().size)

        // removeMachine removes machine, all listed/unlisted/keepOwner sessions, schedule and usage blobs.
        cache.putBlob(CacheBlobKeys.schedule("m1"), byteArrayOf(9))
        cache.putBlob(CacheBlobKeys.usage("m1", CacheBlobKeys.usagePresets.first()), byteArrayOf(8))
        cache.removeMachine("m1")
        assertEquals(1, cache.machines().size)
        assertTrue(cache.machines().single().contentEquals(m2Bytes))
        assertEquals(1, cache.sessions().size)
        assertTrue(cache.sessions().single().contentEquals(otherRaw))
        assertTrue(dao.sessionsOf("m1").isEmpty())
        assertNull(cache.blob(CacheBlobKeys.schedule("m1")))
        assertNull(cache.blob(CacheBlobKeys.usage("m1", CacheBlobKeys.usagePresets.first())))
    }

    @Test fun appendsDuringTheCoalescingDelayNeedOnlyOneTrim() = runTest {
        val dao = database().dao()
        var passes = 0
        val observed = object : CacheDao by dao {
            override suspend fun trimEvents(budget: Long, open: Set<String>, openedAt: Map<String, Long>): Boolean {
                passes++
                return dao.trimEvents(budget, open, openedAt)
            }
        }
        val cache = cache(observed, 2 * bytes)
        runCurrent() // Startup trim is waiting for the coalescing delay.
        cache.seed("a", 10)
        cache.seed("b", 20)
        trim()
        assertEquals(1, passes)
        trim()
        assertEquals(1, passes)
    }

    @Test fun trimsAreCoalescedAndAnAppendDuringATrimGetsAnotherPass() = runTest {
        val dao = database().dao()
        val entered = CompletableDeferred<Unit>()
        val release = CompletableDeferred<Unit>()
        var passes = 0
        val observed = object : CacheDao by dao {
            override suspend fun trimEvents(budget: Long, open: Set<String>, openedAt: Map<String, Long>): Boolean {
                passes++
                if (passes == 1) { entered.complete(Unit); release.await() }
                return dao.trimEvents(budget, open, openedAt)
            }
        }
        val cache = cache(observed, 2 * bytes)
        cache.seed("a", 10)
        cache.seed("b", 20)
        assertEquals(0, passes)
        advanceTimeBy(1000)
        entered.await()
        val append = launch { cache.putEvents("b", listOf(event(3))) }
        runCurrent()
        assertFalse(append.isCompleted)
        release.complete(Unit)
        append.join()
        assertEquals(1, passes)
        trim()
        assertEquals(2, passes)
        assertTrue(dao.events("b").isEmpty())
        assertEquals(0L, dao.eventSizes().sumOf { it.bytes })
    }

    @Test fun deletingSessionsOrMachinesClearsAccessAndCloseCancelsMaintenance() = runTest {
        val dao = database().dao()
        val cache = cache(dao, 0)
        cache.seed("a", 10)
        cache.seed("b", 20)
        cache.removeSession("a")
        assertFalse(access.times().containsKey("a"))
        cache.removeMachine("machine")
        assertTrue(dao.eventSizes().isEmpty())
        assertTrue(access.times().isEmpty())
        cache.seed("kept", 30)
        cache.close()
        trim()
        assertEquals(2, dao.events("kept").size)
    }

    @Test fun existingVersionThreeCacheIsUsedAsIsWithoutVacuumOnOpen() = runTest {
        val context = RuntimeEnvironment.getApplication()
        val machine = byteArrayOf(1, 2, 3)
        val blob = byteArrayOf(4, 5, 6)
        val session = byteArrayOf(10, 20, 30)
        val unlisted = byteArrayOf(40, 50, 60)
        var pages = 0
        var free = 0
        existingDatabase().use { db ->
            db.execSQL("INSERT INTO machines VALUES (?, ?)", arrayOf("machine", machine))
            db.execSQL("INSERT INTO sessions VALUES (?, ?, ?, ?)", arrayOf("old", "machine", session, 1))
            db.execSQL("INSERT INTO sessions VALUES (?, ?, ?, ?)", arrayOf("unlisted", "machine", unlisted, 0))
            db.execSQL("INSERT INTO blobs VALUES (?, ?)", arrayOf("preferences", blob))
            db.putEvents("old")
            db.putEvents("unlisted")
            db.execSQL("INSERT INTO events VALUES (?, ?, ?)", arrayOf("deleted", 1, ByteArray(64 * 1024)))
            db.execSQL("DELETE FROM events WHERE sessionId = 'deleted'")
            pages = db.rawQuery("PRAGMA page_count", null).use { it.moveToFirst(); it.getInt(0) }
            free = db.rawQuery("PRAGMA freelist_count", null).use { it.moveToFirst(); it.getInt(0) }
            assertTrue(free > 0)
        }
        val db = CacheDb.open(context).also { databases += it }
        val dao = db.dao()
        for (sid in listOf("old", "unlisted")) {
            val rows = dao.events(sid)
            assertEquals(listOf(1L, 2L), rows.map { it.seq })
            rows.forEach { assertArrayEquals(payload(it.seq), it.data) }
        }
        assertArrayEquals(machine, dao.machines().single().data)
        assertArrayEquals(blob, dao.blob("preferences")!!.data)
        assertArrayEquals(session, dao.sessions().single().data)
        assertEquals(listOf("old", "unlisted"), dao.sessionsOf("machine").sorted())
        val sqlite = db.openHelper.writableDatabase
        sqlite.query("SELECT data, listed FROM sessions WHERE id = 'unlisted'").use {
            assertTrue(it.moveToFirst())
            assertArrayEquals(unlisted, it.getBlob(0))
            assertEquals(0, it.getInt(1))
        }
        assertEquals(3, sqlite.version)
        sqlite.query("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name != 'android_metadata'").use {
            val tables = mutableSetOf<String>()
            while (it.moveToNext()) tables += it.getString(0)
            assertEquals(setOf("machines", "sessions", "events", "blobs", "room_master_table"), tables)
        }
        val cache = cache(dao, Long.MAX_VALUE)
        assertEquals(listOf(1L, 2L), cache.newestEvents("old").map(::seqOf))
        assertEquals(2 * bytes, dao.eventSizes().first { it.sessionId == "old" }.bytes)
        assertEquals(0, sqlite.query("PRAGMA auto_vacuum").use { it.moveToFirst(); it.getInt(0) })
        assertEquals(pages, sqlite.query("PRAGMA page_count").use { it.moveToFirst(); it.getInt(0) })
        assertEquals(free, sqlite.query("PRAGMA freelist_count").use { it.moveToFirst(); it.getInt(0) })
    }

    @Test fun backgroundMaintenanceVacuumsOnceAfterEvictionAndReclaimsPages() = runTest {
        val context = RuntimeEnvironment.getApplication()
        existingDatabase().use { db ->
            db.execSQL("INSERT INTO events VALUES (?, ?, ?)", arrayOf("large", 1, ByteArray(64 * 1024)))
            db.execSQL("INSERT INTO events VALUES (?, ?, ?)", arrayOf("retained", 1, payload(1)))
        }
        val vacuums = AtomicInteger()
        val onMain = AtomicBoolean()
        val db = Room.databaseBuilder(context, CacheDb::class.java, CacheDb.NAME)
            .setQueryCallback({ sql, _ ->
                if (sql == "VACUUM") {
                    vacuums.incrementAndGet()
                    onMain.set(Looper.myLooper() == Looper.getMainLooper())
                }
            }, Executor { it.run() }).build().also { databases += it }
        val sqlite = db.openHelper.writableDatabase
        fun pages() = sqlite.query("PRAGMA page_count").use { it.moveToFirst(); it.getInt(0) }
        val before = pages()
        val finished = Channel<Unit>(Channel.UNLIMITED)
        val cache = cache(db.dao(), bytes) {
            db.reclaimSpace()
            finished.trySend(Unit)
        }
        assertEquals(0, vacuums.get())
        trim()
        finished.receive()
        assertEquals(1, vacuums.get())
        assertFalse("VACUUM must run off the main thread", onMain.get())
        assertTrue("evicted pages should be returned to the filesystem", pages() < before)
        assertEquals(1, sqlite.query("PRAGMA auto_vacuum").use { it.moveToFirst(); it.getInt(0) })
        assertEquals(listOf(1L), cache.newestEvents("retained").map(::seqOf))
        cache.setSessionOpen("retained", true)
        cache.putEvents("later", listOf(event(1)))
        trim()
        finished.receive()
        assertTrue(db.dao().events("later").isEmpty())
        assertEquals(1, vacuums.get()) // FULL persists; later evictions need no further rewrite.
    }

    @Test fun maintenanceWaitsForEvictionAndDoesNotHoldTheCacheReadLock() = runTest {
        val dao = database().dao()
        val entered = CompletableDeferred<Unit>()
        val release = CompletableDeferred<Unit>()
        val cache = cache(dao, 2 * bytes) {
            entered.complete(Unit)
            // Mirror real CacheDb.reclaimSpace() blocking SQLite VACUUM, which runs to completion
            // even after scope.cancel() is invoked during closeAndDrain().
            withContext(NonCancellable) { release.await() }
        }
        cache.seed("a", 10)
        trim()
        assertFalse("an under-budget cache needs no rewrite", entered.isCompleted)
        cache.seed("b", 20)
        trim()
        assertTrue(entered.isCompleted)
        try {
            val read = async { cache.newestEvents("b") }
            runCurrent()
            assertTrue("cache reads must not wait for maintenance", read.isCompleted)
            assertEquals(listOf(1L, 2L), read.await().map(::seqOf))
        } finally { release.complete(Unit) }
    }

    @Test fun maintenanceFailureIsNonFatalAndCanRetryAfterAnotherEviction() = runTest {
        val dao = database().dao()
        var attempts = 0
        val cache = cache(dao, 2 * bytes) {
            if (++attempts == 1) error("unavailable")
        }
        cache.seed("a", 10)
        cache.seed("b", 20)
        trim()
        assertEquals(1, attempts)
        assertEquals(listOf(1L, 2L), cache.newestEvents("b").map(::seqOf))
        cache.seed("c", 30)
        trim()
        assertEquals(2, attempts)
        assertTrue(dao.events("b").isEmpty())
        assertEquals(listOf(1L, 2L), cache.newestEvents("c").map(::seqOf))
    }

    @Test fun appendingToExistingEventsCountsBlobBytesWithoutDoubleCountingDuplicates() = runTest {
        val dao = database().dao()
        dao.put(listOf(EventRow("old", 1, payload(1)), EventRow("old", 2, payload(2))))
        val cache = cache(dao, Long.MAX_VALUE)
        cache.putEvents("old", listOf(event(2), event(3)))
        assertEquals(3 * bytes, dao.eventSizes().first { it.sessionId == "old" }.bytes)
        assertFalse(access.times().containsKey("old"))
        assertEquals(listOf(1L, 2L, 3L), dao.events("old").map { it.seq })
    }

    @Test fun openingExistingEventsProtectsThemFromEviction() = runTest {
        val dao = database().dao()
        dao.put(listOf(EventRow("old", 1, payload(1)), EventRow("old", 2, payload(2))))
        val cache = cache(dao, bytes)
        now = 30
        cache.setSessionOpen("old", true)
        assertEquals(2 * bytes, dao.eventSizes().first { it.sessionId == "old" }.bytes)
        assertEquals(30L, access.times()["old"])
        trim()
        assertEquals(2, dao.events("old").size)
        cache.setSessionOpen("old", false)
        trim()
        assertTrue(dao.events("old").isEmpty())
    }

    @Test fun startupTrimIncludesExistingSessionsWithoutAccessTimes() = runTest {
        val context = RuntimeEnvironment.getApplication()
        existingDatabase().use { db ->
            db.putEvents("legacy-a")
            db.putEvents("legacy-b")
        }
        val dao = CacheDb.open(context).also { databases += it }.dao()
        val trimmed = Channel<Unit>(Channel.UNLIMITED)
        val observed = object : CacheDao by dao {
            override suspend fun trimEvents(budget: Long, open: Set<String>, openedAt: Map<String, Long>): Boolean {
                val evicted = dao.trimEvents(budget, open, openedAt)
                trimmed.trySend(Unit)
                return evicted
            }
        }
        dao.put(listOf(EventRow("opened", 1, payload(1)), EventRow("opened", 2, payload(2))))
        access.opened("opened", 20)
        cache(observed, 4 * bytes)
        trim()
        trimmed.receive() // The file-backed database runs on Room's I/O dispatcher.
        assertTrue(dao.events("legacy-a").isEmpty())
        assertEquals(2, dao.events("legacy-b").size)
        assertEquals(2, dao.events("opened").size)
        assertEquals(4 * bytes, dao.eventSizes().sumOf { it.bytes })
        assertFalse(access.times().containsKey("legacy-b"))
    }

    @Test fun olderVersionRebuildsPersistentCacheOnDisk() = runTest {
        val context = RuntimeEnvironment.getApplication()
        existingDatabase(2).use { it.putEvents("old") }
        val app = RaApp()
        ContextWrapper::class.java.getDeclaredMethod("attachBaseContext", Context::class.java)
            .apply { isAccessible = true }.invoke(app, context)
        val db = app.db.also { databases += it }
        assertSame(db, app.db)
        assertTrue("open must validate eagerly", db.isOpen)
        assertNotNull("version mismatch must rebuild on disk, not fall back to memory", db.openHelper.databaseName)
        val cache = cache(db.dao(), Long.MAX_VALUE)
        assertTrue(cache.newestEvents("old").isEmpty())
        cache.seed("persisted", 20)
        assertEquals(listOf(1L, 2L), cache.newestEvents("persisted").map(::seqOf))
        cache.close()
        backgroundScope.coroutineContext[kotlinx.coroutines.Job]!!.children.toList().forEach { it.join() }
        db.close()

        val next = CacheDb.open(context).also { databases += it }
        assertNotNull(next.openHelper.databaseName)
        assertEquals(listOf(1L, 2L), next.dao().events("persisted").map { it.seq })
        next.close()
    }

    @Test fun healthyCacheOpensEagerlyAndRemainsPersistent() = runTest {
        val context = RuntimeEnvironment.getApplication()
        val db = CacheDb.open(context).also { databases += it }
        assertTrue(db.isOpen)
        assertEquals(1, db.openHelper.writableDatabase.query("PRAGMA auto_vacuum").use { it.moveToFirst(); it.getInt(0) })
        assertTrue("fresh caches should use Room's default WAL", db.openHelper.writableDatabase.isWriteAheadLoggingEnabled)
        db.dao().put(BlobRow("retained", byteArrayOf(1, 2, 3)))
        db.close()
        val reopened = CacheDb.open(context).also { databases += it }
        assertTrue(reopened.isOpen)
        assertArrayEquals(byteArrayOf(1, 2, 3), reopened.dao().blob("retained")!!.data)
    }

    @Test fun downgradeRebuildsPersistentCacheOnDisk() = runTest {
        val context = RuntimeEnvironment.getApplication()
        existingDatabase().use { it.putEvents("old"); it.version = 5 }
        val db = CacheDb.open(context).also { databases += it }
        assertTrue(db.isOpen)
        assertNotNull("downgrade must rebuild on disk, not fall back to memory", db.openHelper.databaseName)
        assertTrue(db.dao().events("old").isEmpty())
        db.dao().put(BlobRow("persisted", byteArrayOf(1)))
        db.close()

        val next = CacheDb.open(context).also { databases += it }
        assertNotNull(next.openHelper.databaseName)
        assertArrayEquals(byteArrayOf(1), next.dao().blob("persisted")!!.data)
        next.close()
    }

    @Test fun schemaValidationFailureUsesMemoryAndLeavesTheFileBytesUnchanged() = runTest {
        val context = RuntimeEnvironment.getApplication()
        existingDatabase().use { it.putEvents("old"); it.execSQL("UPDATE room_master_table SET identity_hash = 'invalid'") }
        val file = context.getDatabasePath(CacheDb.NAME)
        val original = file.readBytes()
        val db = CacheDb.open(context).also { databases += it }
        assertTrue(db.isOpen)
        db.dao().put(BlobRow("temporary", byteArrayOf(1)))
        assertArrayEquals(byteArrayOf(1), db.dao().blob("temporary")!!.data)
        db.close()
        assertArrayEquals(original, file.readBytes())
    }

    @Test fun closeAndDrainWaitsForInFlightMaintenanceAndBlocksSubsequentWrites() = runTest {
        val db = database()
        val dao = db.dao()
        val entered = CompletableDeferred<Unit>()
        val release = CompletableDeferred<Unit>()
        val cache = cache(dao, 2 * bytes) {
            entered.complete(Unit)
            // Mirror real CacheDb.reclaimSpace() blocking SQLite VACUUM, which runs to completion
            // even after scope.cancel() is invoked during closeAndDrain().
            withContext(NonCancellable) { release.await() }
        }
        cache.seed("a", 10)
        cache.seed("b", 20)
        trim()
        assertTrue(entered.isCompleted)

        var cleared = false
        val drainJob = launch {
            cache.closeAndDrain()
            db.clearAllTables()
            access.clear()
            cleared = true
        }
        runCurrent()
        assertFalse("closeAndDrain must wait for in-flight maintenance reclaim", cleared)

        release.complete(Unit)
        drainJob.join()
        assertTrue(cleared)

        // Writes against the closed cache after clearAllTables must be ignored.
        cache.putMachine("m1", byteArrayOf(1, 2))
        cache.putSession("s1", "m1", byteArrayOf(3, 4))
        cache.keepOwner("s2", "m1")
        cache.putEvents("s1", listOf(event(1)))
        cache.putBlob("preferences", byteArrayOf(5))
        cache.setSessionOpen("s1", true)
        assertTrue(dao.machines().isEmpty())
        assertTrue(dao.sessions().isEmpty())
        assertTrue(dao.events("s1").isEmpty())
        assertNull(dao.blob("preferences"))
        assertTrue(access.times().isEmpty())
    }

    @Test fun setSessionOpenTrueDoesNotScheduleTrimUntilClosed() = runTest {
        val dao = database().dao()
        var trimCalls = 0
        val observed = object : CacheDao by dao {
            override suspend fun trimEvents(budget: Long, open: Set<String>, openedAt: Map<String, Long>): Boolean {
                trimCalls++
                return dao.trimEvents(budget, open, openedAt)
            }
        }
        val cache = cache(observed, Long.MAX_VALUE)
        // Consume the startup trim pass.
        trim()
        assertEquals(1, trimCalls)

        // Pinning a session open must not schedule an extra trim pass.
        cache.setSessionOpen("s1", true)
        trim()
        assertEquals(1, trimCalls)

        // Closing the session schedules a trim pass.
        cache.setSessionOpen("s1", false)
        trim()
        assertEquals(2, trimCalls)
    }

    @Test fun newestEventsOnEmptySessionDoesNotRecordEventAccess() = runTest {
        val dao = database().dao()
        val cache = cache(dao, Long.MAX_VALUE)
        now = 123L
        assertTrue(cache.newestEvents("empty-session").isEmpty())
        assertFalse("empty newestEvents must not pollute EventAccess", access.times().containsKey("empty-session"))
    }

    @Test fun removeSessionAndRemoveMachineUnpinOpenSessions() = runTest {
        val dao = database().dao()
        val cache = cache(dao, bytes)
        cache.putMachine("m1", "m1".toByteArray())
        cache.putSession("s1", "m1", "s1".toByteArray())
        cache.putSession("s2", "m1", "s2".toByteArray())
        cache.setSessionOpen("s1", true)
        cache.setSessionOpen("s2", true)

        cache.removeSession("s1")
        cache.removeMachine("m1")

        // Re-inserting events without re-opening must NOT remain pinned by stale open entries.
        cache.putEvents("s1", listOf(event(1), event(2)))
        cache.putEvents("s2", listOf(event(1), event(2)))
        trim()
        assertTrue(dao.events("s1").isEmpty())
        assertTrue(dao.events("s2").isEmpty())
    }
}
