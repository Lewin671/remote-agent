package io.github.lewin671.remoteagent.core

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.CacheDeleteEffect
import io.github.lewin671.remoteagent.core.proto.CacheKeepSessionOwner
import io.github.lewin671.remoteagent.core.proto.CacheReadEffect
import io.github.lewin671.remoteagent.core.proto.CacheReadEvents
import io.github.lewin671.remoteagent.core.proto.CacheSessionOpen
import io.github.lewin671.remoteagent.core.proto.CacheStoredEvent
import io.github.lewin671.remoteagent.core.proto.CacheWriteEffect
import io.github.lewin671.remoteagent.core.proto.CacheWriteMachine
import io.github.lewin671.remoteagent.core.proto.CacheWriteSession
import io.github.lewin671.remoteagent.core.proto.CacheWriteStoredEvents
import io.github.lewin671.remoteagent.core.proto.ConnectionQualityStoreEffect
import java.io.File
import java.io.IOException
import java.nio.file.Files
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.async
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class CacheExecutorTest {
    @Test
    fun structuredCacheEffectsStoreAndQueryOpaqueBytesWithoutProtobufParsing() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val memory = MemoryCache()
        val openCalls = mutableListOf<Pair<String, Boolean>>()
        val readCalls = mutableListOf<String>()
        val spy = object : CipherCache by memory {
            override suspend fun setSessionOpen(sessionId: String, open: Boolean) {
                openCalls += sessionId to open
            }

            override suspend fun newestEvents(sessionId: String, limit: Int): List<ByteArray> {
                readCalls += "newest:$sessionId:$limit"
                return memory.newestEvents(sessionId, limit)
            }

            override suspend fun eventPage(sessionId: String, afterSeq: Long, limit: Int): List<ByteArray> {
                readCalls += "page:$sessionId:$afterSeq:$limit"
                return memory.eventPage(sessionId, afterSeq, limit)
            }

            override suspend fun eventsBefore(sessionId: String, beforeSeq: Long, limit: Int): List<ByteArray> {
                readCalls += "before:$sessionId:$beforeSeq:$limit"
                return memory.eventsBefore(sessionId, beforeSeq, limit)
            }
        }
        val remote = Remote(
            account = Account("http://127.0.0.1:1", "dev-1"),
            http = Api.defaultHttp(),
            cache = spy,
            dispatcher = dispatcher,
        )
        try {
            val rawMachine = byteArrayOf(0xff.toByte(), 0xfe.toByte(), 0x01)
            val rawSession = byteArrayOf(0xaa.toByte(), 0xbb.toByte(), 0x02)
            val rawSnap = byteArrayOf(0xcc.toByte(), 0xdd.toByte(), 0x03)
            val rawPrefs = byteArrayOf(0xee.toByte(), 0x04)
            val rawEvLow = byteArrayOf(0x10, 0x20, 0x30)
            val rawEvHigh = byteArrayOf(0x40, 0x50, 0x60)

            remote.coreHost.onCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setPutMachine(CacheWriteMachine.newBuilder().setMachineId("m1").setRaw(ByteString.copyFrom(rawMachine)))
                    .build(),
            )
            remote.coreHost.onCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setPutSession(CacheWriteSession.newBuilder().setSessionId("s1").setMachineId("m1").setRaw(ByteString.copyFrom(rawSession)))
                    .build(),
            )
            remote.coreHost.onCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setKeepOwner(CacheKeepSessionOwner.newBuilder().setSessionId("s-owner").setMachineId("m1"))
                    .build(),
            )
            remote.coreHost.onCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setWriteStoredEvents(
                        CacheWriteStoredEvents.newBuilder()
                            .setSessionId("s1")
                            .addRows(CacheStoredEvent.newBuilder().setSeq(Long.MAX_VALUE).setRaw(ByteString.copyFrom(rawEvLow)))
                            .addRows(CacheStoredEvent.newBuilder().setSeq(Long.MIN_VALUE).setRaw(ByteString.copyFrom(rawEvHigh)))
                            .setRawSnapshot(ByteString.copyFrom(rawSnap)),
                    )
                    .build(),
            )
            remote.coreHost.onCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setWriteStoredEvents(
                        CacheWriteStoredEvents.newBuilder()
                            .setSessionId("s-owner")
                            .addRows(CacheStoredEvent.newBuilder().setSeq(1L).setRaw(ByteString.copyFrom(rawEvLow))),
                    )
                    .build(),
            )
            remote.coreHost.onCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setRawWritePrefs(ByteString.copyFrom(rawPrefs))
                    .build(),
            )
            remote.coreHost.onCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setSetSessionOpen(CacheSessionOpen.newBuilder().setSessionId("s1").setOpen(true))
                    .build(),
            )

            // Forward explicit limits and unsigned seq cursors to CipherCache without shell truncation.
            remote.coreHost.onCacheRead(
                CacheReadEffect.newBuilder()
                    .setEvents(CacheReadEvents.newBuilder().setOpId(1L).setSessionId("s1").setNewest(true).setLimit(50))
                    .build(),
            )
            remote.coreHost.onCacheRead(
                CacheReadEffect.newBuilder()
                    .setEvents(CacheReadEvents.newBuilder().setOpId(2L).setSessionId("s1").setAfterSeq(Long.MAX_VALUE).setLimit(25))
                    .build(),
            )
            remote.coreHost.onCacheRead(
                CacheReadEffect.newBuilder()
                    .setEvents(CacheReadEvents.newBuilder().setOpId(3L).setSessionId("s1").setBeforeSeq(Long.MIN_VALUE).setLimit(10))
                    .build(),
            )
            runCurrent()

            assertArrayEquals(rawMachine, memory.machines().single())
            assertArrayEquals(rawSession, memory.sessions().single())
            assertEquals(2, memory.events("s1").size)
            assertArrayEquals(rawEvLow, memory.events("s1")[0])
            assertArrayEquals(rawEvHigh, memory.events("s1")[1])
            assertArrayEquals(rawSnap, memory.blob(CacheBlobKeys.snapshot("s1")))
            assertArrayEquals(rawPrefs, memory.blob(PROJECT_PREFS))
            assertEquals(listOf("s1" to true), openCalls)
            assertEquals(
                listOf("newest:s1:50", "page:s1:${Long.MAX_VALUE}:25", "before:s1:${Long.MIN_VALUE}:10"),
                readCalls,
            )

            // Unlist preserves events and snapshot; machine-scoped drop covers both unlisted and keepOwner sessions.
            remote.coreHost.onCacheDelete(CacheDeleteEffect.newBuilder().setUnlistSessionId("s1").build())
            runCurrent()
            assertTrue(memory.sessions().isEmpty())
            assertEquals(2, memory.events("s1").size)
            assertArrayEquals(rawSnap, memory.blob(CacheBlobKeys.snapshot("s1")))

            remote.coreHost.onCacheDelete(CacheDeleteEffect.newBuilder().setDropMachineEventCachesId("m1").build())
            runCurrent()
            assertTrue(memory.events("s1").isEmpty())
            assertTrue(memory.events("s-owner").isEmpty())
            assertNull(memory.blob(CacheBlobKeys.snapshot("s1")))
        } finally {
            remote.close()
            runCurrent()
        }
    }

    @Test
    fun closeAndDrainCacheWaitsForInFlightWriteDropsPendingAndBlocksLateWrites() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val sharedHost = CoreHost(workerDispatcher = dispatcher)
        val memory = MemoryCache()
        val writeEntered = CompletableDeferred<Unit>()
        val releaseWrite = CompletableDeferred<Unit>()
        val written = mutableListOf<String>()
        var cacheDrained = false
        val gated = object : CipherCache by memory {
            override suspend fun putMachine(id: String, raw: ByteArray) {
                written += id
                if (id == "m-in-flight") {
                    writeEntered.complete(Unit)
                    releaseWrite.await()
                }
                memory.putMachine(id, raw)
            }

            override suspend fun closeAndDrain() {
                cacheDrained = true
            }
        }
        val remote = Remote(
            account = Account("http://127.0.0.1:1", "dev-1"),
            http = Api.defaultHttp(),
            cache = gated,
            dispatcher = dispatcher,
            sharedCoreHost = sharedHost,
        )
        try {
            val capturedOnCacheWrite = sharedHost.onCacheWrite
            capturedOnCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setPutMachine(CacheWriteMachine.newBuilder().setMachineId("m-in-flight").setRaw(ByteString.copyFrom(byteArrayOf(1))))
                    .build(),
            )
            capturedOnCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setPutMachine(CacheWriteMachine.newBuilder().setMachineId("m-queued").setRaw(ByteString.copyFrom(byteArrayOf(2))))
                    .build(),
            )
            runCurrent()
            assertTrue("in-flight write must have entered cache", writeEntered.isCompleted)

            var tablesCleared = false
            val drainAndClear = launch(dispatcher) {
                remote.closeAndDrainCache()
                memory.removeMachine("m-in-flight")
                memory.removeMachine("m-queued")
                memory.removeMachine("m-late")
                tablesCleared = true
            }
            runCurrent()
            assertFalse("clearAllTables must wait for in-flight cache write", tablesCleared)
            assertFalse("cache.closeAndDrain must wait for active writer job", cacheDrained)

            // Even a racing callback captured before clearRemoteCallbacks() must be dropped.
            capturedOnCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setPutMachine(CacheWriteMachine.newBuilder().setMachineId("m-late").setRaw(ByteString.copyFrom(byteArrayOf(3))))
                    .build(),
            )
            sharedHost.onCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setPutMachine(CacheWriteMachine.newBuilder().setMachineId("m-late-host").setRaw(ByteString.copyFrom(byteArrayOf(4))))
                    .build(),
            )
            runCurrent()
            assertFalse("still blocked until in-flight write releases", tablesCleared)

            releaseWrite.complete(Unit)
            drainAndClear.join()

            assertTrue(tablesCleared)
            assertTrue(cacheDrained)
            assertEquals(listOf("m-in-flight"), written)
            assertTrue(memory.machines().isEmpty())
        } finally {
            releaseWrite.complete(Unit)
            sharedHost.close()
            runCurrent()
        }
    }

    @Test
    fun closeAndDrainCacheRepliesToDroppedAndLateCacheReadsSoCoreNeverHangs() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val sharedHost = CoreHost(workerDispatcher = dispatcher)
        val memory = MemoryCache()
        val writeEntered = CompletableDeferred<Unit>()
        val releaseWrite = CompletableDeferred<Unit>()
        val gated = object : CipherCache by memory {
            override suspend fun putMachine(id: String, raw: ByteArray) {
                if (id == "m-block") {
                    writeEntered.complete(Unit)
                    releaseWrite.await()
                }
                memory.putMachine(id, raw)
            }
        }
        val bootReplies = mutableListOf<Pair<Long, String>>()
        val eventReplies = mutableListOf<Pair<Long, String>>()
        val scheduleReplies = mutableListOf<Pair<Long, String>>()
        sharedHost.debugEventObserverForTest = { ev ->
            if (ev.hasLifecycle()) {
                val lc = ev.lifecycle
                if (lc.hasCacheBootstrapLoaded()) {
                    bootReplies += lc.cacheBootstrapLoaded.opId to lc.cacheBootstrapLoaded.error
                }
                if (lc.hasCacheEventsLoaded()) {
                    eventReplies += lc.cacheEventsLoaded.opId to lc.cacheEventsLoaded.sessionId
                }
            }
            if (ev.hasSchedules() && ev.schedules.hasScheduleCacheLoaded()) {
                val sc = ev.schedules.scheduleCacheLoaded
                scheduleReplies += sc.opId to sc.machineId
            }
        }
        val remote = Remote(
            account = Account("http://127.0.0.1:1", "dev-1"),
            http = Api.defaultHttp(),
            cache = gated,
            dispatcher = dispatcher,
            sharedCoreHost = sharedHost,
        )
        try {
            val capturedCacheRead = sharedHost.onCacheRead
            val capturedScheduleRead = sharedHost.onScheduleReadCache
            sharedHost.onCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setPutMachine(CacheWriteMachine.newBuilder().setMachineId("m-block").setRaw(ByteString.copyFrom(byteArrayOf(1))))
                    .build(),
            )
            // Queue bootstrap, events, and schedule reads behind the in-flight write.
            capturedCacheRead(
                CacheReadEffect.newBuilder()
                    .setBootstrap(io.github.lewin671.remoteagent.core.proto.CacheReadBootstrap.newBuilder().setOpId(101L))
                    .build(),
            )
            capturedCacheRead(
                CacheReadEffect.newBuilder()
                    .setEvents(CacheReadEvents.newBuilder().setOpId(202L).setSessionId("s-drop"))
                    .build(),
            )
            capturedScheduleRead(
                io.github.lewin671.remoteagent.core.proto.ScheduleReadCacheEffect.newBuilder()
                    .setOpId(303L)
                    .setMachineId("m-drop")
                    .build(),
            )
            runCurrent()
            assertTrue(writeEntered.isCompleted)

            val drain = launch(dispatcher) { remote.closeAndDrainCache() }
            runCurrent()
            // Also fire a late read after cacheClosed=true.
            capturedCacheRead(
                CacheReadEffect.newBuilder()
                    .setEvents(CacheReadEvents.newBuilder().setOpId(404L).setSessionId("s-late"))
                    .build(),
            )
            releaseWrite.complete(Unit)
            drain.join()
            runCurrent()

            assertEquals(listOf(101L to "cache_cleared"), bootReplies)
            assertEquals(listOf(202L to "s-drop", 404L to "s-late"), eventReplies)
            assertEquals(listOf(303L to "m-drop"), scheduleReplies)
        } finally {
            releaseWrite.complete(Unit)
            sharedHost.close()
            runCurrent()
        }
    }

    @Test
    fun setSessionOpenPinsSynchronouslyAndScheduleLoadSeenIsQueuedAndOpenTerminalRejectsWhenClosed() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val sharedHost = CoreHost(workerDispatcher = dispatcher)
        val memory = MemoryCache()
        val pinned = mutableListOf<String>()
        val writeEntered = CompletableDeferred<Unit>()
        val releaseWrite = CompletableDeferred<Unit>()
        val cache = object : CipherCache by memory {
            override fun pinSessionOpen(sessionId: String) {
                pinned += sessionId
            }
            override suspend fun putMachine(id: String, raw: ByteArray) {
                if (id == "m-block") {
                    writeEntered.complete(Unit)
                    releaseWrite.await()
                }
                memory.putMachine(id, raw)
            }
        }
        val seenReplies = mutableListOf<Pair<String, Boolean>>()
        sharedHost.debugEventObserverForTest = { ev ->
            if (ev.hasSchedules() && ev.schedules.hasScheduleSeenLoaded()) {
                val sl = ev.schedules.scheduleSeenLoaded
                seenReplies += sl.machineId to sl.found
            }
        }
        val remote = Remote(
            account = Account("http://127.0.0.1:1", "dev-1"),
            http = Api.defaultHttp(),
            cache = cache,
            dispatcher = dispatcher,
            sharedCoreHost = sharedHost,
        )
        try {
            // G10-6: pinSessionOpen runs synchronously on onCacheWrite before the queued write executes.
            sharedHost.onCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setPutMachine(CacheWriteMachine.newBuilder().setMachineId("m-block").setRaw(ByteString.copyFrom(byteArrayOf(1))))
                    .build(),
            )
            sharedHost.onCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setSetSessionOpen(
                        io.github.lewin671.remoteagent.core.proto.CacheSessionOpen.newBuilder()
                            .setSessionId("s-pin")
                            .setOpen(true),
                    )
                    .build(),
            )
            assertEquals(listOf("s-pin"), pinned)

            // G10-9: onScheduleLoadSeen runs on the cache queue and does NOT emit a stale found=false reply on close.
            sharedHost.onScheduleLoadSeen(
                io.github.lewin671.remoteagent.core.proto.ScheduleLoadSeenEffect.newBuilder()
                    .setOpId(7L)
                    .setMachineId("m-seen")
                    .build(),
            )
            runCurrent()
            assertTrue(writeEntered.isCompleted)
            assertTrue(seenReplies.isEmpty())

            val drain = launch(dispatcher) { remote.closeAndDrainCache() }
            runCurrent()
            releaseWrite.complete(Unit)
            drain.join()
            runCurrent()
            assertTrue("dropped scheduleLoadSeen must not deliver stale found=false into shared CoreHost", seenReplies.isEmpty())

            // G5-7: openTerminal on a closed Remote throws immediately without leaking pendingTerminalOpens.
            var threw = false
            try {
                remote.openTerminal(
                    "s1",
                    object : TermListener {
                        override fun onFrame(frame: io.github.lewin671.remoteagent.core.proto.TerminalDeliveredFrame) {}
                        override fun onClose(reason: MessageText) {}
                    },
                )
            } catch (_: MessageException) {
                threw = true
            }
            assertTrue("openTerminal on closed Remote must fail fast", threw)
        } finally {
            releaseWrite.complete(Unit)
            sharedHost.close()
            runCurrent()
        }
    }

    @Test
    fun imageReturnsImmediatelyWhenCacheWriteQueueIsBacklogged() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val sharedHost = CoreHost(workerDispatcher = dispatcher)
        val memory = MemoryCache()
        val writeEntered = CompletableDeferred<Unit>()
        val releaseWrite = CompletableDeferred<Unit>()
        val cache = object : CipherCache by memory {
            override suspend fun putMachine(id: String, raw: ByteArray) {
                if (id == "m-block") {
                    writeEntered.complete(Unit)
                    releaseWrite.await()
                }
                memory.putMachine(id, raw)
            }
        }
        val remote = Remote(
            account = Account("http://127.0.0.1:1", "dev-1"),
            http = Api.defaultHttp(),
            cache = cache,
            dispatcher = dispatcher,
            sharedCoreHost = sharedHost,
        )
        try {
            // Occupy the serial cache write queue with an in-flight write.
            sharedHost.onCacheWrite(
                CacheWriteEffect.newBuilder()
                    .setPutMachine(CacheWriteMachine.newBuilder().setMachineId("m-block").setRaw(ByteString.copyFrom(byteArrayOf(1))))
                    .build(),
            )
            runCurrent()
            assertTrue("in-flight write must occupy cache queue", writeEntered.isCompleted)

            val expectedBytes = byteArrayOf(0x89.toByte(), 0x50, 0x4E, 0x47)
            val expectedEnv = byteArrayOf(10, 20, 30, 40)
            sharedHost.debugEventObserverForTest = { ev ->
                if (ev.hasMedia() && ev.media.hasSessionFetchImage()) {
                    val opId = ev.media.sessionFetchImage.opId
                    sharedHost.pendingImageFetches.remove(opId)?.complete(
                        io.github.lewin671.remoteagent.core.proto.SessionImageLoadedEffect.newBuilder()
                            .setOpId(opId)
                            .setStatus(io.github.lewin671.remoteagent.core.proto.SessionImageLoadStatus.SESSION_IMAGE_LOAD_STATUS_OK)
                            .setFormat(io.github.lewin671.remoteagent.proto.ImageFormat.IMAGE_FORMAT_PNG)
                            .setWidth(1)
                            .setHeight(1)
                            .setData(ByteString.copyFrom(expectedBytes))
                            .setCacheEnvelopeBytes(ByteString.copyFrom(expectedEnv))
                            .build(),
                    )
                }
            }

            val imageJob = async(dispatcher) { remote.image("s1", "img-fast") }
            runCurrent()

            // image() must return immediately for display without waiting for the backlogged cache write queue.
            assertTrue("image() must not wait for backlogged cache queue", imageJob.isCompleted)
            val res = imageJob.await()
            assertTrue(res is Remote.ImageResult.Loaded)
            assertArrayEquals(expectedBytes, (res as Remote.ImageResult.Loaded).payload.data.toByteArray())
            assertNull("putImage should still be queued behind the blocked write", memory.image("s1/img-fast"))

            // Once the queue unblocks, the queued putImage completes asynchronously.
            releaseWrite.complete(Unit)
            runCurrent()
            assertArrayEquals(expectedEnv, memory.image("s1/img-fast"))
        } finally {
            releaseWrite.complete(Unit)
            remote.close()
            sharedHost.close()
            runCurrent()
        }
    }

    @Test
    fun fileConnectionQualityStoreAtomicSaveLoadDelete() {
        val dir = Files.createTempDirectory("ra-cq-store-").toFile()
        try {
            val target = File(File(dir, "diagnostics"), "connection-quality.json")
            val store = FileConnectionQualityStore(target)
            assertNull(store.load())

            val v1 = """{"v":1,"days":[{"d":20792}]}""".toByteArray()
            store.save(v1)
            assertTrue(target.isFile)
            assertArrayEquals(v1, store.load())
            assertEquals(listOf("connection-quality.json"), target.parentFile!!.list()?.toList())

            val v2 = """{"v":1,"days":[{"d":20793}]}""".toByteArray()
            store.save(v2)
            assertArrayEquals(v2, store.load())

            val orphanTmp = File(target.parentFile, "connection-quality.json.stale.tmp").apply { writeText("tmp") }
            store.delete()
            assertFalse(target.exists())
            assertFalse(orphanTmp.exists())
            assertNull(store.load())
            store.delete()
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test
    fun connectionQualityStoreExecutorHandlesLoadSaveDeleteAndErrorReplies() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val sharedHost = CoreHost(workerDispatcher = dispatcher)
        var stored: ByteArray? = null
        var failLoad = false
        val store = object : ConnectionQualityStore {
            override fun load(): ByteArray? {
                if (failLoad) throw IOException("disk read error")
                return stored?.copyOf()
            }

            override fun save(payload: ByteArray) {
                stored = payload.copyOf()
            }

            override fun delete() {
                stored = null
            }
        }
        val remote = Remote(
            account = Account("http://127.0.0.1:1", "dev-1"),
            http = Api.defaultHttp(),
            dispatcher = dispatcher,
            sharedCoreHost = sharedHost,
            connectionQualityStore = store,
        )
        val loadedPayloads = mutableListOf<ByteArray>()
        sharedHost.debugEventObserverForTest = { ev ->
            if (ev.hasSettings() && ev.settings.hasConnectionQualityLoaded()) {
                loadedPayloads += ev.settings.connectionQualityLoaded.payload.toByteArray()
            }
        }
        try {
            val handler = sharedHost.onConnectionQualityStore!!

            // op=1 LOAD when missing -> empty payload reply.
            handler(ConnectionQualityStoreEffect.newBuilder().setOp(1).build())
            runCurrent()
            assertEquals(1, loadedPayloads.size)
            assertEquals(0, loadedPayloads[0].size)

            // op=2 SAVE -> persists bytes; subsequent op=1 LOAD returns exact bytes.
            val payload = """{"v":1,"days":[]}""".toByteArray()
            handler(ConnectionQualityStoreEffect.newBuilder().setOp(2).setPayload(ByteString.copyFrom(payload)).build())
            handler(ConnectionQualityStoreEffect.newBuilder().setOp(1).build())
            runCurrent()
            assertArrayEquals(payload, stored)
            assertEquals(2, loadedPayloads.size)
            assertArrayEquals(payload, loadedPayloads[1])

            // op=1 LOAD when store throws -> still replies empty payload.
            failLoad = true
            handler(ConnectionQualityStoreEffect.newBuilder().setOp(1).build())
            runCurrent()
            assertEquals(3, loadedPayloads.size)
            assertEquals(0, loadedPayloads[2].size)
            failLoad = false

            // op=3 DELETE -> removes stored payload; subsequent op=1 LOAD returns empty.
            handler(ConnectionQualityStoreEffect.newBuilder().setOp(3).build())
            handler(ConnectionQualityStoreEffect.newBuilder().setOp(1).build())
            runCurrent()
            assertNull(stored)
            assertEquals(4, loadedPayloads.size)
            assertEquals(0, loadedPayloads[3].size)

            // Dropped op=1 after remote.close() still replies empty while sharedHost is open.
            remote.close()
            handler(ConnectionQualityStoreEffect.newBuilder().setOp(1).build())
            runCurrent()
            assertEquals(5, loadedPayloads.size)
            assertEquals(0, loadedPayloads[4].size)
        } finally {
            remote.close()
            sharedHost.close()
            runCurrent()
        }
    }
}
