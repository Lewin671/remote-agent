package io.github.lewin671.remoteagent.core

import io.github.lewin671.remoteagent.core.proto.SessionWindowRequest
import io.github.lewin671.remoteagent.core.assertMessageEquals as assertEquals

import io.github.lewin671.remoteagent.proto.*
import io.github.lewin671.remoteagent.proto.AgentMessage
import io.github.lewin671.remoteagent.proto.Event
import io.github.lewin671.remoteagent.proto.RemoteSession
import io.github.lewin671.remoteagent.proto.Session
import io.github.lewin671.remoteagent.proto.SessionStatus
import io.github.lewin671.remoteagent.proto.StoredEvent
import io.github.lewin671.remoteagent.proto.UserMessage
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import org.junit.After
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

/** The sync engine against the real Go server and a fake daemon. */
class RemoteTest {
    @get:org.junit.Rule val hangGuard = hangGuard()
    private lateinit var server: TestServer
    private val http = Api.defaultHttp()
    private val root = randomBytes(32)
    private lateinit var daemon: FakeDaemon
    private val closers = mutableListOf<AutoCloseable>()

    @Before
    fun setUp() =
        runBlocking<Unit> {
            server = TestServer()
            daemon = FakeDaemon.create(root, server.url, http, server.setupToken)
            daemon.putMachine("fake-mac.local")
            daemon.putSession("s1", session("/Users/me/Code/foo", "修复登录超时"))
            daemon.upload("s1", user("你好"), agent("你好，有什么要做的？"), agent("第三条"))
            daemon.connect()
        }

    @After
    fun tearDown() {
        try {
            closers.forEach { runCatching { it.close() } }
            if (this::daemon.isInitialized) runCatching { daemon.close() }
        } finally {
            if (this::server.isInitialized) server.close()
        }
    }

    private fun session(cwd: String, title: String) =
        Session.newBuilder()
            .setCwd(cwd)
            .setTitle(title)
            .setStatus(SessionStatus.SESSION_STATUS_IDLE)
            .build()

    private fun user(t: String) =
        Event.newBuilder().setUserMessage(UserMessage.newBuilder().setText(t))

    private fun agent(t: String) =
        Event.newBuilder().setAgentMessage(AgentMessage.newBuilder().setText(t))

    private suspend fun client(
        cache: CipherCache? = null,
        frameQueue: Int = 1024,
        httpClient: okhttp3.OkHttpClient = http,
    ): Remote {
        val acct = approvedClient(daemon.phone, http)
        val r =
            fixtureRemote(
                acct,
                httpClient,
                cache,
                frameQueue = frameQueue,
            )
        closers += AutoCloseable { r.close() }
        return r
    }

    @Test
    fun retiredSessionAndCachedEventShowTheSameExplicitError() = runBlocking<Unit> {
        val cache = MemoryCache()
        val old = Envelope.newBuilder().setHeader(Header.newBuilder().setVersion(1)
            .setKind(PayloadKind.PAYLOAD_KIND_SESSION_KEY).build().toByteString()).build()
        cache.putSession(
            "retired",
            daemon.account.deviceId,
            RemoteSession.newBuilder().setSessionId("retired")
                .setMachineId(daemon.account.deviceId).setKey(old).build().toByteArray(),
        )
        cache.putEvents(
            "s1",
            listOf(
                1L to StoredEvent.newBuilder().setSeq(1).setEnvelope(old.toBuilder()
                    .setHeader(Header.newBuilder().setVersion(1).setKind(PayloadKind.PAYLOAD_KIND_EVENT).build().toByteString())).build().toByteArray(),
            ),
        )
        val r = client(cache = cache)
        r.start()
        val retiredVm = kotlinx.coroutines.withTimeout(10_000) {
            r.watchSession("retired").first { it.timeline.retired }
        }
        assertTrue(retiredVm.timeline.retired)
        assertTrue(retiredVm.timeline.hasHistoryNotice())
        val s1Vm = kotlinx.coroutines.withTimeout(10_000) {
            r.watchSession("s1").first { it.header.found && it.timeline.retired }
        }
        assertTrue(s1Vm.timeline.retired)
        assertTrue(s1Vm.timeline.hasHistoryNotice())
        assertTrue(s1Vm.timeline.itemsList.isEmpty())
        assertEquals(1, cache.events("s1").size)
        cache.putImage("s1/retired", old.toBuilder().setHeader(Header.newBuilder().setVersion(1)
            .setKind(PayloadKind.PAYLOAD_KIND_IMAGE).build().toByteString()).build().toByteArray())
        assertEquals(Remote.ImageResult.Corrupt(RETIRED_HISTORY_ERROR), r.image("s1", "retired"))
    }

    private val Remote.conn: io.github.lewin671.remoteagent.core.proto.ConnectionViewModel
        get() = coreHost.connectionView.value
    private val io.github.lewin671.remoteagent.core.proto.ConnectionViewModel.isOnline: Boolean
        get() = connected
    private val io.github.lewin671.remoteagent.core.proto.ConnectionViewModel.isOffline: Boolean
        get() = state == io.github.lewin671.remoteagent.core.proto.ConnState.CONN_STATE_OFFLINE
    private fun Remote.machineCard(id: String) =
        coreHost.snapshotSettingsView().machinesList.firstOrNull { it.machineId == id }
    private fun Remote.clientRow(id: String) =
        coreHost.snapshotDevicesView().clientsList.firstOrNull { it.deviceId == id }
    private fun Remote.projectListing() =
        coreHost.snapshotProjectView(manage = true).manage.listing
    private fun Remote.isProjectPinned(path: String): Boolean =
        coreHost.snapshotProjectView(manage = false, projectKey = path).detail.isPinned
    private fun Remote.isProjectHidden(path: String): Boolean =
        coreHost.snapshotProjectView(manage = false, projectKey = path).detail.isHidden

    private suspend fun Remote.awaitUntil(what: String, ok: () -> Boolean) {
        kotlinx.coroutines.withTimeout(15_000) {
            while (!ok()) delay(15)
        }
    }

    @Test
    fun storedPrefsSurviveRemovalOfTheirWriter() =
        runBlocking<Unit> {
            val writer = client()
            val reader = client()
            writer.start()
            writer.coreHost.connectionView.first { it.isOnline }
            writer.coreHost.toggleProjectPin("/stored")
            writer.awaitUntil("writer pinned") { !writer.projectListing().loading && writer.isProjectPinned("/stored") }
            val admin = fixtureRemote(daemon.phone, http)
            closers += AutoCloseable { admin.close() }
            admin.ensureSecurityBootstrapped()
            admin.coreHost.openDevices()
            admin.coreHost.removeDevice(writer.account.deviceId)
            withTimeout(15_000) {
                admin.coreHost.devicesView.first {
                    it.deviceAction.deviceId == writer.account.deviceId &&
                        it.deviceAction.status == io.github.lewin671.remoteagent.core.proto.DeviceManagementActionStatus.DEVICE_MANAGEMENT_ACTION_STATUS_SUCCEEDED
                }
            }
            reader.start()
            reader.coreHost.connectionView.first { it.isOnline }
            reader.coreHost.toggleProjectHide("/next")
            reader.awaitUntil("reader hidden") {
                !reader.projectListing().loading && reader.isProjectPinned("/stored") && reader.isProjectHidden("/next")
            }
            assertTrue(reader.isProjectPinned("/stored"))
            assertTrue(reader.isProjectHidden("/next"))
        }

    @Test
    fun aRemovedClientLearnsItAndStopsConnecting() =
        runBlocking<Unit> {
            val holdRetryLogin = java.util.concurrent.atomic.AtomicBoolean(false)
            val watchStartLogin = java.util.concurrent.atomic.AtomicBoolean(false)
            val startLoginSeen = CompletableDeferred<Unit>()
            val retryEntered = CompletableDeferred<Unit>()
            val retryRelease = java.util.concurrent.CountDownLatch(1)
            val gatedHttp =
                http
                    .newBuilder()
                    .addInterceptor { chain ->
                        val path = chain.request().url.encodedPath
                        if (path.endsWith("/Login") && watchStartLogin.get()) {
                            startLoginSeen.complete(Unit)
                        }
                        if (path.endsWith("/GetChallenge") &&
                            holdRetryLogin.compareAndSet(true, false)
                        ) {
                            retryEntered.complete(Unit)
                            retryRelease.await()
                        }
                        chain.proceed(chain.request())
                    }
                    .build()
            val r = client(httpClient = gatedHttp)
            val other = client()
            try {
                r.start()
                other.start()
                r.awaitUntil("online") {
                    r.conn.isOnline && r.clientRow(r.account.deviceId) != null
                }
                other.awaitUntil("online") {
                    other.conn.isOnline && other.clientRow(r.account.deviceId) != null
                }
                other.refreshDevices()
                removeAsAuthority(daemon.phone, r.account.deviceId, http)
                val st = r.coreHost.connectionView.first { it.removed }
                assertTrue(st.isOffline)
                // It stays put rather than reconnecting, also when asked to start.
                watchStartLogin.set(true)
                r.start()
                kotlinx.coroutines.withTimeout(5_000) {
                    startLoginSeen.await()
                    r.coreHost.connectionView.first { it.removed && it.isOffline }
                }
                assertTrue(r.conn.removed)
                assertTrue(r.conn.isOffline)
                // Asked to try again, hold the retry login RPC so trying=!removed is observed
                // before the conflated StateFlow returns to removed=true on rejection.
                holdRetryLogin.set(true)
                r.retryLogin()
                retryEntered.await()
                r.coreHost.connectionView.first { !it.removed }
                retryRelease.countDown()
                r.coreHost.connectionView.first { it.removed }
            } finally {
                retryRelease.countDown()
            }
        }

    @Test
    fun initialSyncOver4096EventsNeverDropsCacheWrites() =
        runBlocking<Unit> {
            val sessionCount = 10
            val eventsPerSession = 460 // 4,600 events total > previous 4,096 CACHE_REF_LIMIT
            val sids = (0 until sessionCount).map { "bulk-$it" }
            for (sid in sids) {
                daemon.putSession(sid, session("/Users/me/Code/bulk", "Bulk $sid"))
                val batch = (1..eventsPerSession).map { seq -> agent("msg-$sid-$seq") }.toTypedArray()
                daemon.upload(sid, *batch)
            }
            val memory = MemoryCache()
            val allReadQueued = CompletableDeferred<Unit>()
            val putGate = CompletableDeferred<Unit>()
            val allCached = CompletableDeferred<Unit>()
            val cache = object : CipherCache by memory {
                override suspend fun newestEvents(sessionId: String, limit: Int): List<ByteArray> {
                    if (sessionId in sids) allReadQueued.await()
                    return memory.newestEvents(sessionId, limit)
                }

                override suspend fun putEvents(sessionId: String, rows: List<Pair<Long, ByteArray>>) {
                    putGate.await()
                    memory.putEvents(sessionId, rows)
                    if (sids.all { memory.events(it).size >= eventsPerSession }) {
                        allCached.complete(Unit)
                    }
                }
            }
            val r = client(cache = cache)
            r.start()
            r.coreHost.connectionView.first { it.isOnline && it.liveLoaded }
            // Watch all 10 sessions concurrently while cache disk writes are gated,
            // so >4096 event objects pass through Core before cache writes drain.
            // Ensure every session's initial CacheRead is queued on Remote's serial
            // pendingCacheOps FIFO ahead of any gated EventsWrite so a fast first
            // session cannot block later sessions' CacheRead behind putGate.
            val win = SessionWindowRequest.newBuilder().setLimit(eventsPerSession).build()
            val jobs = sids.map { sid ->
                async(start = kotlinx.coroutines.CoroutineStart.UNDISPATCHED) {
                    r.watchSession(sid, win).first { it.timeline.itemsCount == eventsPerSession }
                }
            }
            r.coreHost.flushMailboxForTest()
            allReadQueued.complete(Unit)
            jobs.forEach { it.await() }
            putGate.complete(Unit)
            if (sids.any { memory.events(it).size < eventsPerSession }) {
                allCached.await()
            }
            for (sid in sids) {
                assertEquals("cache missing events for $sid", eventsPerSession, memory.events(sid).size)
            }

            // Cold start against the populated cache restores every event without network.
            val cold = fixtureRemote(r.account, http, memory)
            closers += AutoCloseable { cold.close() }
            cold.start()
            for (sid in sids) {
                val restored = cold.watchSession(sid, win).first { it.timeline.itemsCount == eventsPerSession }
                assertEquals(eventsPerSession, restored.timeline.itemsCount)
            }
        }

    private suspend fun refused(protocol: Int): CommandException {
        val r = client()
        r.start()
        val vmFlow = r.watchSession("s1")
        vmFlow.first { r.conn.isOnline && it.header.found && it.header.computerOnline }
        daemon.putMachine("fake-mac.local", protocol)
        val wantMismatch = protocol.compareTo(PEER_PROTOCOL_VERSION)
        r.awaitUntil("machine protocol") {
            r.machineCard(daemon.id)?.protocolMismatch == wantMismatch
        }
        r.coreHost.renameSession("s1", "Updated Title")
        val failed = vmFlow.first {
            it.actions.rename.status == io.github.lewin671.remoteagent.core.proto.SessionCommandStatus.SESSION_COMMAND_STATUS_FAILED
        }
        // Nothing was sent.
        assertEquals(null, daemon.commands.poll(300, TimeUnit.MILLISECONDS))
        return CommandException(
            failed.actions.rename.errorCode,
            coreTextToMessageText(failed.actions.rename.errorText),
            fromDaemon = false,
        )
    }

    @Test
    fun sendsNothingToAMachineOfAnOlderProtocol() =
        runBlocking<Unit> {
            val e = refused(PEER_PROTOCOL_VERSION - 1)
            assertEquals("failed_precondition", e.code)
            assertEquals("fake-mac 上的 remote-agent 版本较旧，请在电脑上更新后再试", errorText(e).testText())
        }

    @Test
    fun sendsNothingToAMachineOfANewerProtocol() =
        runBlocking<Unit> {
            val e = refused(PEER_PROTOCOL_VERSION + 1)
            assertEquals("failed_precondition", e.code)
            assertEquals(messageTextForTest(UiMessages.errorsClientOutOfDate()), errorText(e).testText())
        }

    @Test
    fun preferencesThatCouldNotBeReadAreReadAgainWhileTheConnectionHolds() =
        runBlocking<Unit> {
            val reads = java.util.concurrent.atomic.AtomicInteger()
            val flaky =
                http
                    .newBuilder()
                    .addInterceptor { chain ->
                        if (
                            chain.request().url.encodedPath.endsWith("/GetAccountPrefs") &&
                                reads.incrementAndGet() == 1
                        )
                            throw java.io.IOException("connection lost")
                        chain.proceed(chain.request())
                    }
                    .build()
            val r = fixtureRemote(approvedClient(daemon.phone, http), flaky)
            closers += AutoCloseable { r.close() }
            r.start()
            // The stream stays up throughout: nothing but the read itself brings them.
            r.awaitUntil("preferences") { r.conn.isOnline && !r.projectListing().loading && reads.get() >= 2 }
            assertTrue(r.conn.isOnline)
            assertEquals(2, reads.get())
        }

}

/** A CipherCache in memory, as the Room one behaves. */
class MemoryCache : CipherCache {
    val blobs = ConcurrentHashMap<String, ByteArray>()
    val blobReads = ConcurrentHashMap<String, java.util.concurrent.atomic.AtomicInteger>()
    override suspend fun blob(name: String): ByteArray? {
        blobReads.computeIfAbsent(name) { java.util.concurrent.atomic.AtomicInteger() }.incrementAndGet()
        return blobs[name]
    }
    override suspend fun putBlob(name: String, data: ByteArray) { blobs[name] = data }
    override suspend fun removeBlob(name: String) { blobs.remove(name) }
    val images = ConcurrentHashMap<String, ByteArray>()

    override suspend fun image(key: String) = images[key]

    override suspend fun putImage(key: String, envelope: ByteArray) {
        images[key] = envelope
    }

    private class StoredSession(val machineId: String, val raw: ByteArray, val listed: Boolean)

    private val machines = ConcurrentHashMap<String, ByteArray>()
    private val sessions = ConcurrentHashMap<String, StoredSession>()
    private val events = ConcurrentHashMap<String, java.util.TreeMap<Long, ByteArray>>()

    override suspend fun machines(): List<ByteArray> = machines.values.toList()

    override suspend fun sessions(): List<ByteArray> =
        sessions.values.filter { it.listed && it.raw.isNotEmpty() }.map { it.raw }

    /** Every stored event of a session, for checking what the cache holds. */
    fun events(sessionId: String): List<ByteArray> =
        events[sessionId]?.let { m -> synchronized(m) { m.values.toList() } }.orEmpty()

    override suspend fun newestEvents(sessionId: String, limit: Int): List<ByteArray> {
        val cap = if (limit > 0) limit else CACHE_EVENT_PAGE
        return events[sessionId]?.let { m ->
            synchronized(m) { m.descendingMap().values.take(cap).reversed() }
        }.orEmpty()
    }

    override suspend fun eventPage(sessionId: String, afterSeq: Long, limit: Int): List<ByteArray> {
        val cap = if (limit > 0) limit else CACHE_EVENT_PAGE
        return events[sessionId]?.let { m ->
            synchronized(m) { m.tailMap(afterSeq, false).values.take(cap) }
        }.orEmpty()
    }

    override suspend fun eventsBefore(sessionId: String, beforeSeq: Long, limit: Int): List<ByteArray> {
        if (java.lang.Long.compareUnsigned(beforeSeq, 1L) <= 0 || limit <= 0) return emptyList()
        val m = events[sessionId] ?: return emptyList()
        return synchronized(m) {
            m.headMap(beforeSeq, false).descendingMap().values.take(limit).reversed()
        }
    }

    override suspend fun putMachine(id: String, raw: ByteArray) {
        if (id.isNotEmpty() && raw.isNotEmpty()) machines[id] = raw
    }

    override suspend fun putSession(sessionId: String, machineId: String, raw: ByteArray) {
        if (sessionId.isNotEmpty() && raw.isNotEmpty()) {
            sessions[sessionId] = StoredSession(machineId, raw, listed = true)
        }
    }

    override suspend fun putEvents(sessionId: String, rows: List<Pair<Long, ByteArray>>) {
        val m = this.events.getOrPut(sessionId) { java.util.TreeMap(java.lang.Long::compareUnsigned) }
        // An event already stored is left as it is, as in the app's database.
        synchronized(m) {
            for ((seq, raw) in rows) {
                if (seq != 0L && raw.isNotEmpty()) m.putIfAbsent(seq, raw)
            }
        }
    }

    override suspend fun dropEvents(sessionId: String) {
        events.remove(sessionId)
        blobs.remove("snapshot:$sessionId")
    }

    override suspend fun dropMachineEventCaches(machineId: String) {
        sessions.entries
            .filter { it.value.machineId == machineId }
            .forEach { (sid, _) ->
                events.remove(sid)
                blobs.remove("snapshot:$sid")
            }
    }

    override suspend fun removeMachine(id: String) {
        machines.remove(id)
        blobs.remove("schedule:$id")
        for (key in CacheBlobKeys.usageKeys(id)) blobs.remove(key)
        sessions.entries
            .filter { it.value.machineId == id }
            .map { it.key }
            .forEach { sid ->
                sessions.remove(sid)
                events.remove(sid)
                blobs.remove("snapshot:$sid")
            }
    }

    override suspend fun removeSession(id: String) {
        sessions.remove(id)
        events.remove(id)
        blobs.remove("snapshot:$id")
    }

    override suspend fun unlistSession(id: String) {
        sessions.computeIfPresent(id) { _, existing -> StoredSession(existing.machineId, existing.raw, listed = false) }
    }

    override suspend fun keepOwner(sessionId: String, machineId: String) {
        if (sessionId.isNotEmpty() && machineId.isNotEmpty()) {
            sessions.putIfAbsent(sessionId, StoredSession(machineId, ByteArray(0), listed = false))
        }
    }
}
