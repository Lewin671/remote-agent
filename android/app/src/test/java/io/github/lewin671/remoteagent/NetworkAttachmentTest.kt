package io.github.lewin671.remoteagent

import io.github.lewin671.remoteagent.core.*
import kotlinx.coroutines.test.*
import kotlinx.coroutines.*
import io.github.lewin671.remoteagent.proto.*
import com.google.protobuf.ByteString
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.Protocol
import okhttp3.Response
import okhttp3.ResponseBody.Companion.toResponseBody
import org.junit.Assert.*
import org.junit.Test

@OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
@org.junit.runner.RunWith(org.robolectric.RobolectricTestRunner::class)
@org.robolectric.annotation.Config(sdk=[35], application=android.app.Application::class)
class NetworkAttachmentTest {
    @get:org.junit.Rule val hangGuard = hangGuard()
    @get:org.junit.Rule val fixture=RaAppTestRule()
    @Test fun networkObservedBeforeAccountLoadingSeedsEachEngine()=runTest {
        val app=fixture.app
        app.observeNetwork("wifi",true)
        var challenges=0
        val workerPool = java.util.concurrent.Executors.newCachedThreadPool { r ->
            Thread(r, "network-attachment-http").apply { isDaemon = true }
        }
        val callLatches = ThreadLocal<Pair<java.util.concurrent.CountDownLatch, java.util.concurrent.CountDownLatch>>()
        val inFlight = java.util.concurrent.ConcurrentHashMap<okhttp3.Call, Pair<Job, java.util.concurrent.CompletableFuture<Response>>>()
        val dispatcher = okhttp3.Dispatcher(
            object : java.util.concurrent.AbstractExecutorService() {
                override fun shutdown() { workerPool.shutdown() }
                override fun shutdownNow(): MutableList<Runnable> = workerPool.shutdownNow()
                override fun isShutdown() = workerPool.isShutdown
                override fun isTerminated() = workerPool.isTerminated
                override fun awaitTermination(timeout: Long, unit: java.util.concurrent.TimeUnit) =
                    workerPool.awaitTermination(timeout, unit)
                override fun execute(command: Runnable) {
                    val entered = java.util.concurrent.CountDownLatch(1)
                    val finished = java.util.concurrent.CountDownLatch(1)
                    workerPool.execute {
                        callLatches.set(entered to finished)
                        try {
                            command.run()
                        } finally {
                            callLatches.remove()
                            entered.countDown()
                            finished.countDown()
                        }
                    }
                    entered.await()
                }
            },
        ).apply {
            maxRequests = 128
            maxRequestsPerHost = 64
        }
        val baseNowMs = 1_763_200_000_000L
        val testHttp = Api.defaultHttp().newBuilder()
            .dispatcher(dispatcher)
            .eventListenerFactory {
                object : okhttp3.EventListener() {
                    override fun canceled(call: okhttp3.Call) {
                        inFlight.remove(call)?.let { (job, done) ->
                            job.cancel()
                            done.completeExceptionally(java.io.IOException("Canceled"))
                        }
                    }
                }
            }
            .addInterceptor { chain ->
                val req = chain.request()
                val call = chain.call()
                val (entered, finished) = callLatches.get() ?: (null to null)
                val done = java.util.concurrent.CompletableFuture<Response>()
                val job = backgroundScope.launch {
                    try {
                        val method = req.url.encodedPath.substringAfterLast('/')
                        if (method == "GetChallenge" && ++challenges == 1) awaitCancellation()
                        val response = if (method == "GetChallenge") {
                            GetChallengeResponse.newBuilder().setChallenge(ByteString.copyFrom(ByteArray(32))).build()
                        } else {
                            LoginResponse.newBuilder().setToken("fresh-token").setExpiresMs(baseNowMs + testScheduler.currentTime + 3 * 86_400_000L).build()
                        }
                        val httpRes = Response.Builder()
                            .request(req)
                            .protocol(Protocol.HTTP_1_1)
                            .code(200)
                            .message("OK")
                            .header("content-type", "application/proto")
                            .body(response.toByteArray().toResponseBody("application/proto".toMediaType()))
                            .build()
                        done.complete(httpRes)
                        finished?.await()
                    } catch (t: Throwable) {
                        done.completeExceptionally(t)
                        if (t is CancellationException) throw t
                    }
                }
                inFlight[call] = job to done
                if (call.isCanceled()) {
                    inFlight.remove(call)
                    job.cancel()
                    done.completeExceptionally(java.io.IOException("Canceled"))
                }
                entered?.countDown()
                try {
                    done.get()
                } catch (e: java.util.concurrent.ExecutionException) {
                    val cause = e.cause
                    if (cause is java.io.IOException) throw cause
                    throw java.io.IOException(cause?.message ?: "interrupted", cause)
                } finally {
                    inFlight.remove(call)
                }
            }
            .build()
        val store=MemorySecurityStoreV4().apply {
            generateKey(io.github.lewin671.remoteagent.core.proto.SecurityKeyKind.SECURITY_KEY_KIND_DEVICE_ED, "", persist=true)
        }
        val dummySocketFactory = okhttp3.WebSocket.Factory { req, _ ->
            object : okhttp3.WebSocket {
                override fun request() = req
                override fun queueSize() = 0L
                override fun send(text: String) = true
                override fun send(bytes: okio.ByteString) = true
                override fun close(code: Int, reason: String?) = true
                override fun cancel() {}
            }
        }
        val r = Remote(
            Account("https://example.com", "fixture-device"),
            testHttp,
            clock = { baseNowMs + testScheduler.currentTime },
            securityStore = store,
            dispatcher = StandardTestDispatcher(testScheduler),
            socketFactory = dummySocketFactory,
            monotonic = { testScheduler.currentTime },
        )
        try {
            app.attachNetwork(r);runCurrent()
            r.start();runCurrent();assertEquals(1,challenges)
            // Re-reporting the seeded network does not retire the cold login.
            r.networkChanged("wifi",true);runCurrent()
            assertEquals("",r.currentToken());assertEquals(1,challenges)
            // A real change before any Ready retires the blocked cold login.
            r.networkChanged("cellular",true);runCurrent()
            assertEquals("fresh-token",r.currentToken());assertEquals(2,challenges)
        } finally {
            r.close()
            runCurrent()
            testHttp.dispatcher.cancelAll()
            testHttp.connectionPool.evictAll()
            workerPool.shutdownNow()
        }
    }

    @Test fun foregroundPrewarmRunsOffMainOnlyWhenForegroundAndAccountExists() = runBlocking {
        val app = fixture.app
        val prewarmCount = java.util.concurrent.atomic.AtomicInteger(0)
        val mainThread = Thread.currentThread()
        val prewarmThread = java.util.concurrent.atomic.AtomicReference<Thread?>()
        app.testRtcFactory = object : io.github.lewin671.remoteagent.core.transport.RtcFactory {
            override fun create(
                stunUrls: List<String>,
                listener: io.github.lewin671.remoteagent.core.transport.RtcPeerListener,
            ) = error("unused")

            override fun prewarm() {
                prewarmThread.set(Thread.currentThread())
                prewarmCount.incrementAndGet()
            }
        }
        val marker = java.io.File(app.noBackupFilesDir, "security-v4-buckets.bin")
        val notifyMarker = java.io.File(app.noBackupFilesDir, "security-v4-notify.bin")
        marker.delete()
        notifyMarker.delete()
        try {
            // No account present -> must not prewarm.
            app.prewarmRtcIfAccountPresent(foregroundOverride = true)?.join()
            assertEquals(0, prewarmCount.get())

            // Account exists, but background wakeup -> must not prewarm.
            marker.parentFile?.mkdirs()
            marker.writeBytes(byteArrayOf(1))
            assertNull(app.prewarmRtcIfAccountPresent(foregroundOverride = false))
            assertEquals(0, prewarmCount.get())

            // Account exists and foreground -> prewarms on IO thread.
            app.prewarmRtcIfAccountPresent(foregroundOverride = true)?.join()
            assertEquals(1, prewarmCount.get())
            assertTrue("expected prewarm off main thread", prewarmThread.get() !== mainThread)
        } finally {
            marker.delete()
            notifyMarker.delete()
        }
    }

    @Test fun foregroundAndNetworkChangeEvictIdleHttpConnections() {
        val app = fixture.app
        val server = java.net.ServerSocket(0, 8, java.net.InetAddress.getByName("127.0.0.1"))
        val sockets = java.util.Collections.synchronizedList(mutableListOf<java.net.Socket>())
        val worker = Thread {
            while (!server.isClosed) {
                val s = try {
                    server.accept()
                } catch (_: java.io.IOException) {
                    break
                }
                sockets.add(s)
                Thread {
                    try {
                        val reader = s.getInputStream().bufferedReader()
                        val out = s.getOutputStream()
                        while (!s.isClosed) {
                            val line = reader.readLine() ?: break
                            if (line.isEmpty()) continue
                            while (true) {
                                val h = reader.readLine() ?: return@Thread
                                if (h.isEmpty()) break
                            }
                            out.write("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: keep-alive\r\n\r\nok".toByteArray())
                            out.flush()
                        }
                    } catch (_: java.io.IOException) {
                    }
                }.apply { isDaemon = true }.start()
            }
        }.apply { isDaemon = true }
        worker.start()

        fun seedIdleConnection() {
            val req = okhttp3.Request.Builder().url("http://127.0.0.1:${server.localPort}/ping").build()
            app.http.newCall(req).execute().use { res ->
                assertEquals(200, res.code)
                assertEquals("ok", res.body?.string())
            }
            assertTrue("expected pooled idle connection", app.http.connectionPool.idleConnectionCount() >= 1)
        }

        fun awaitIdleConnectionsEvicted() {
            val deadline = System.nanoTime() + java.util.concurrent.TimeUnit.SECONDS.toNanos(5)
            while (app.http.connectionPool.idleConnectionCount() > 0 && System.nanoTime() < deadline) {
                Thread.sleep(10L)
            }
            assertEquals(0, app.http.connectionPool.idleConnectionCount())
        }

        try {
            // 1) Initial network observation + duplicate observation keep pooled connection.
            app.observeNetwork("wifi-a", true)
            seedIdleConnection()
            app.observeNetwork("wifi-a", true)
            assertTrue("duplicate network observation must not evict", app.http.connectionPool.idleConnectionCount() >= 1)

            // 2) Switching network evicts idle HTTP connections asynchronously off Main.
            app.observeNetwork("cellular-b", true)
            awaitIdleConnectionsEvicted()

            // 3) Returning to foreground evicts stale idle HTTP connections asynchronously off Main.
            seedIdleConnection()
            app.onForegroundStart()
            awaitIdleConnectionsEvicted()
        } finally {
            runCatching { server.close() }
            synchronized(sockets) { sockets.forEach { runCatching { it.close() } } }
            app.http.connectionPool.evictAll()
        }
    }
}
