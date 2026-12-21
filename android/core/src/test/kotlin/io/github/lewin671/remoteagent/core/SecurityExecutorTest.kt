package io.github.lewin671.remoteagent.core

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.RelayTransportErrorKind
import io.github.lewin671.remoteagent.core.proto.SecurityKeyKind
import io.github.lewin671.remoteagent.core.proto.SecurityStorageEffect
import io.github.lewin671.remoteagent.core.proto.SecurityStorageOp
import io.github.lewin671.remoteagent.core.proto.SecurityStoreBucket
import io.github.lewin671.remoteagent.corebind.Corebind
import io.github.lewin671.remoteagent.proto.Envelope
import io.github.lewin671.remoteagent.proto.Header
import io.github.lewin671.remoteagent.proto.NotifyContent
import io.github.lewin671.remoteagent.proto.NotifyKind
import io.github.lewin671.remoteagent.proto.PayloadKind
import io.github.lewin671.remoteagent.proto.RelayErrorDetail
import io.github.lewin671.remoteagent.proto.RelayErrorReason
import java.io.File
import java.util.Base64
import okhttp3.ResponseBody.Companion.toResponseBody
import okio.buffer
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class SecurityExecutorTest {
    @get:org.junit.Rule val hangGuard = hangGuard()

    @Test
    fun keySignAndKeyAgreeDelegatePrivateOperationsAndValidateInputs() {
        val store = MemorySecurityStoreV4()
        val edPub = store.generateKey(SecurityKeyKind.SECURITY_KEY_KIND_DEVICE_ED, "", persist = true)
        val xPub = store.generateKey(SecurityKeyKind.SECURITY_KEY_KIND_DEVICE_X, "", persist = true)
        val peerXPriv = ByteArray(32) { (it + 51).toByte() }
        val peerXPub = Corebind.x25519PublicKey(peerXPriv)

        val sig = store.signKey(SecurityKeyKind.SECURITY_KEY_KIND_DEVICE_ED, "", "hello-sign".toByteArray())
        assertTrue(Corebind.ed25519Verify(edPub, "hello-sign".toByteArray(), sig))

        val shared1 = store.agreeKey(SecurityKeyKind.SECURITY_KEY_KIND_DEVICE_X, "", peerXPub)
        val shared2 = Corebind.x25519Shared(peerXPriv, xPub)
        assertArrayEquals(shared2, shared1)

        assertTrue(runCatching { store.agreeKey(SecurityKeyKind.SECURITY_KEY_KIND_DEVICE_X, "", ByteArray(16)) }.isFailure)

        store.executeStorage(
            SecurityStorageEffect.newBuilder()
                .setOpId(1L)
                .setOp(SecurityStorageOp.SECURITY_STORAGE_OP_CLEAR_ALL)
                .build(),
        )
        assertTrue(runCatching { store.signKey(SecurityKeyKind.SECURITY_KEY_KIND_DEVICE_ED, "", "x".toByteArray()) }.isFailure)
        assertTrue(runCatching { store.agreeKey(SecurityKeyKind.SECURITY_KEY_KIND_DEVICE_X, "", peerXPub) }.isFailure)
    }

    @Test
    fun openNotifyEnvelopeViaCoreRoundTripsValidAndRejectsTampered() {
        val v = Json.parseToJsonElement(File(System.getProperty("domainVectors")).readText()).jsonObject
        val genesisRaw = Base64.getDecoder().decode(v["genesis"]!!.jsonObject["state"]!!.jsonPrimitive.content)
        val addedRaw = Base64.getDecoder().decode(v["added"]!!.jsonObject["state"]!!.jsonPrimitive.content)
        val accountId = v["account"]!!.jsonPrimitive.content
        val domain = v["domain"]!!.jsonPrimitive.content.unhex()
        val genesisHash = v["genesis"]!!.jsonObject["hash"]!!.jsonPrimitive.content.unhex()
        val machineSeed = v["machine_seed"]!!.jsonPrimitive.content.unhex()
        val machineX = v["machine_x"]!!.jsonPrimitive.content.unhex()
        val machineMLKem = v["machine_mlkem"]!!.jsonPrimitive.content.unhex()
        val lease = Base64.getDecoder().decode(v["lease"]!!.jsonPrimitive.content)
        val secret = v["content_secret_2"]!!.jsonPrimitive.content.unhex()
        val machineId = deviceIdForEdPublic(Corebind.ed25519PublicKey(machineSeed))
        val (contentEpoch, _) = parseStateContentEpochAndParent(addedRaw)

        val notifyBlob = encodeV4NotifyRecordBytes(
            account = accountId,
            domain = domain,
            genesis = genesisHash,
            headState = addedRaw,
            purposeKey = deriveNotifyPurposeKey(secret, accountId, domain, contentEpoch),
        )

        val content = NotifyContent.newBuilder()
            .setMachineId(machineId)
            .setSessionId("s-notify")
            .setKind(NotifyKind.NOTIFY_KIND_ATTENTION)
            .setSourceEventSeq(1L)
            .setTitle("Title")
            .setText("Body")
            .build()

        val env: Envelope = TestSecurity.forVectors(
            account = accountId,
            domain = domain,
            genesis = genesisHash,
            states = listOf(genesisRaw, addedRaw),
            lease = lease,
            members = listOf(TestSecurity.VectorMember(machineId, machineSeed, machineX, machineMLKem)),
        ).use { fx ->
            fx.sealMember(
                memberId = machineId,
                h = Header.newBuilder()
                    .setKind(PayloadKind.PAYLOAD_KIND_NOTIFY)
                    .setMachineId(machineId)
                    .setSessionId("s-notify")
                    .setRequestId("notify:1:1")
                    .build(),
                plain = content.toByteArray(),
            )
        }

        val nowMs = parseLeaseIssuedAt(lease) + 1000L
        val opened = openNotifyEnvelopeViaCore(
            notifyBlob = notifyBlob,
            rawEnvelope = env.toByteArray(),
            nowMs = nowMs,
            sessionId = "s-notify",
            tag = "s-notify/NOTIFY_KIND_ATTENTION",
            machineId = machineId,
            expectedKind = NotifyKind.NOTIFY_KIND_ATTENTION,
        )
        assertNotNull(opened)
        assertTrue(opened!!.valid)
        assertEquals("s-notify", opened.sessionId)
        assertEquals("Title", opened.title.literal)
        assertEquals("Body", opened.body.literal)

        val tamperedSig = env.signature.toByteArray().also { it[0] = (it[0].toInt() xor 1).toByte() }
        val tampered = env.toBuilder().setSignature(ByteString.copyFrom(tamperedSig)).build()
        assertNull(
            openNotifyEnvelopeViaCore(
                notifyBlob = notifyBlob,
                rawEnvelope = tampered.toByteArray(),
                nowMs = nowMs,
                sessionId = "s-notify",
                tag = "s-notify/NOTIFY_KIND_ATTENTION",
                machineId = machineId,
                expectedKind = NotifyKind.NOTIFY_KIND_ATTENTION,
            ),
        )
    }

    @Test
    fun executeRelayRpcUnaryForwardsRawHttpErrorMetadata() = kotlinx.coroutines.runBlocking {
        val detail = RelayErrorDetail.newBuilder()
            .setReason(RelayErrorReason.RELAY_ERROR_REASON_PROTOCOL_MISMATCH)
            .setServerRelayVersion(17)
            .build()
        val unpadded = Base64.getEncoder().withoutPadding().encodeToString(detail.toByteArray())
        val body = """{"code":"failed_precondition","message":"relay version mismatch","details":[{"type":"remoteagent.v1.RelayErrorDetail","value":"$unpadded"}]}"""
        val bodyBytes = body.toByteArray()

        java.net.ServerSocket(0, 4, java.net.InetAddress.getLoopbackAddress()).use { server ->
            val served = java.util.concurrent.CompletableFuture.runAsync {
                server.accept().use { sock ->
                    val reader = sock.getInputStream().bufferedReader()
                    while (!reader.readLine().isNullOrEmpty()) { }
                    val resp = "HTTP/1.1 412 Precondition Failed\r\n" +
                        "Content-Type: application/json\r\n" +
                        "Remote-Agent-Relay-Epoch: ep-42\r\n" +
                        "Content-Length: ${bodyBytes.size}\r\n" +
                        "Connection: close\r\n\r\n"
                    sock.getOutputStream().write(resp.toByteArray() + bodyBytes)
                }
            }
            val ev = executeRelayRpcUnary(
                http = okhttp3.OkHttpClient(),
                path = "/remoteagent.v1.AuthService/Login",
                server = "http://127.0.0.1:${server.localPort}",
                opId = 42L,
            )
            served.get()
            assertEquals(42L, ev.opId)
            assertEquals(412, ev.httpStatus)
            assertEquals("application/json", ev.contentType)
            assertEquals("ep-42", ev.relayEpoch)
            assertArrayEquals(bodyBytes, ev.rawErrorBody.toByteArray())
        }
    }

    @Test
    fun executeRelayRpcUnaryReportsStructuredTransportErrorKindWithoutLegacyFields() = kotlinx.coroutines.runBlocking {
        fun assertOnlyTransportKind(
            ev: io.github.lewin671.remoteagent.core.proto.RelayRpcResultEvent,
            expected: RelayTransportErrorKind,
        ) {
            assertEquals(expected, ev.transportErrorKind)
        }

        // INVALID_INPUT: missing path / server
        assertOnlyTransportKind(
            executeRelayRpcUnary(http = okhttp3.OkHttpClient(), path = "", server = "https://relay.example.com", opId = 1L),
            RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_INVALID_INPUT,
        )
        assertOnlyTransportKind(
            executeRelayRpcUnary(http = okhttp3.OkHttpClient(), path = "/healthz", server = "", opId = 2L),
            RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_INVALID_INPUT,
        )

        // DNS_UNRESOLVED
        val dnsClient = okhttp3.OkHttpClient.Builder()
            .proxy(java.net.Proxy.NO_PROXY)
            .dns { throw java.net.UnknownHostException("unresolved.invalid") }
            .build()
        assertOnlyTransportKind(
            executeRelayRpcUnary(http = dnsClient, path = "/healthz", server = "https://relay.example.com", opId = 3L),
            RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_DNS_UNRESOLVED,
        )

        // TIMEOUT (including OkHttp callTimeout where RealCall marks canceled=true and throws InterruptedIOException("timeout"))
        val timeoutClient = okhttp3.OkHttpClient.Builder()
            .addInterceptor { chain ->
                chain.call().cancel()
                throw java.io.InterruptedIOException("timeout")
            }
            .build()
        assertOnlyTransportKind(
            executeRelayRpcUnary(http = timeoutClient, path = "/healthz", server = "https://relay.example.com", opId = 4L),
            RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_TIMEOUT,
        )

        // CANCELED
        val cancelClient = okhttp3.OkHttpClient.Builder()
            .addInterceptor { chain ->
                chain.call().cancel()
                throw java.io.IOException("Canceled")
            }
            .build()
        assertOnlyTransportKind(
            executeRelayRpcUnary(http = cancelClient, path = "/healthz", server = "https://relay.example.com", opId = 5L),
            RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_CANCELED,
        )

        // NETWORK
        val netClient = okhttp3.OkHttpClient.Builder()
            .addInterceptor { throw java.io.IOException("connection reset") }
            .build()
        assertOnlyTransportKind(
            executeRelayRpcUnary(http = netClient, path = "/healthz", server = "https://relay.example.com", opId = 6L),
            RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_NETWORK,
        )
    }

    @Test
    fun executeRelayRpcUnaryResumesWithTransportErrorWhenBodyReadFails() = kotlinx.coroutines.runBlocking {
        fun clientWithFailingBody(error: java.io.IOException): okhttp3.OkHttpClient {
            val failingBody = object : okhttp3.ResponseBody() {
                override fun contentType(): okhttp3.MediaType? = null
                override fun contentLength(): Long = -1L
                override fun source(): okio.BufferedSource = object : okio.Source {
                    override fun read(sink: okio.Buffer, byteCount: Long): Long = throw error
                    override fun timeout(): okio.Timeout = okio.Timeout.NONE
                    override fun close() {}
                }.buffer()
            }
            return okhttp3.OkHttpClient.Builder()
                .addInterceptor { chain ->
                    okhttp3.Response.Builder()
                        .request(chain.request())
                        .protocol(okhttp3.Protocol.HTTP_1_1)
                        .code(200)
                        .message("OK")
                        .body(failingBody)
                        .build()
                }
                .build()
        }

        val netEv = executeRelayRpcUnary(
            http = clientWithFailingBody(java.io.IOException("tcp reset mid-body")),
            path = "/healthz",
            server = "https://relay.example.com",
            opId = 101L,
        )
        assertEquals(101L, netEv.opId)
        assertEquals(RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_NETWORK, netEv.transportErrorKind)

        val timeoutEv = executeRelayRpcUnary(
            http = clientWithFailingBody(java.io.InterruptedIOException("body read timeout")),
            path = "/healthz",
            server = "https://relay.example.com",
            opId = 102L,
        )
        assertEquals(102L, timeoutEv.opId)
        assertEquals(RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_TIMEOUT, timeoutEv.transportErrorKind)
    }

    @Test
    fun executeRelayRpcUnaryInvalidUrlAndWholeCallTimeoutSemantics(): Unit = kotlinx.coroutines.runBlocking {
        // 1) Invalid URL returns INVALID_INPUT directly without throwing.
        val badUrl = executeRelayRpcUnary(
            http = okhttp3.OkHttpClient(),
            path = "/healthz",
            server = "ftp://relay.example.com",
            opId = 201L,
        )
        assertEquals(RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_INVALID_INPUT, badUrl.transportErrorKind)

        // 2) Whole-call timeout_ms overrides shorter per-phase readTimeout on base OkHttpClient
        // (prevents 45s readTimeout truncation when Core sets timeout_ms > 45s) while keeping
        // per-stream readTimeout slightly below callTimeout so OkHttp's HTTP/2 degraded-ping check fires.
        var seenReadTimeoutMs = -1
        var seenConnectTimeoutMs = -1
        var seenWriteTimeoutMs = -1
        var seenCallTimeoutNanos = -1L
        val shortReadBase = okhttp3.OkHttpClient.Builder()
            .connectTimeout(40, java.util.concurrent.TimeUnit.MILLISECONDS)
            .readTimeout(40, java.util.concurrent.TimeUnit.MILLISECONDS)
            .writeTimeout(40, java.util.concurrent.TimeUnit.MILLISECONDS)
            .addInterceptor { chain ->
                seenConnectTimeoutMs = chain.connectTimeoutMillis()
                seenReadTimeoutMs = chain.readTimeoutMillis()
                seenWriteTimeoutMs = chain.writeTimeoutMillis()
                seenCallTimeoutNanos = chain.call().timeout().timeoutNanos()
                okhttp3.Response.Builder()
                    .request(chain.request())
                    .protocol(okhttp3.Protocol.HTTP_1_1)
                    .code(200)
                    .message("OK")
                    .body("ok".toByteArray().toResponseBody())
                    .build()
            }
            .build()
        val ev = executeRelayRpcUnary(
            http = shortReadBase,
            path = "/healthz",
            server = "https://relay.example.com",
            timeoutMs = 1_500L,
            opId = 202L,
        )
        assertEquals(1_500, seenConnectTimeoutMs)
        assertEquals(rpcPhaseReadTimeoutMs(1_500L).toInt(), seenReadTimeoutMs)
        assertTrue("readTimeout ($seenReadTimeoutMs) must stay strictly below callTimeout (1500)", seenReadTimeoutMs in 1..1_499)
        assertEquals(1_500, seenWriteTimeoutMs)
        assertEquals(java.util.concurrent.TimeUnit.MILLISECONDS.toNanos(1_500L), seenCallTimeoutNanos)
        assertEquals(RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_NONE, ev.transportErrorKind)
        assertArrayEquals("ok".toByteArray(), ev.responseBytes.toByteArray())

        // Also confirm timeout_ms > 45s is not truncated by base 45s readTimeout.
        val evLong = executeRelayRpcUnary(
            http = shortReadBase,
            path = "/healthz",
            server = "https://relay.example.com",
            timeoutMs = 60_000L,
            opId = 203L,
        )
        assertEquals(60_000, seenConnectTimeoutMs)
        assertEquals(rpcPhaseReadTimeoutMs(60_000L).toInt(), seenReadTimeoutMs)
        assertTrue("long timeout must not truncate to 45s", seenReadTimeoutMs > 45_000)
        assertEquals(60_000, seenWriteTimeoutMs)
        assertEquals(java.util.concurrent.TimeUnit.MILLISECONDS.toNanos(60_000L), seenCallTimeoutNanos)
        assertEquals(RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_NONE, evLong.transportErrorKind)
    }

    @Test
    fun executeRelayRpcUnaryRecoversFromBlackholedHttp2Connection(): Unit = kotlinx.coroutines.runBlocking {
        // Reproduces a silently dead/blackholed pooled HTTP/2 connection:
        // Conn #1 completes RPC #1, then stops replying (no FIN/RST/PONG).
        // RPC #2 times out via Http2Stream.StreamTimeout, triggering OkHttp's degraded PING probe.
        // Once the degraded PING deadline (1s) elapses without PONG, RPC #3 opens Conn #2 and succeeds.
        val serverSocket = java.net.ServerSocket(0, 8, java.net.InetAddress.getByName("127.0.0.1"))
        val accepted = java.util.concurrent.atomic.AtomicInteger(0)
        val pingSeenOnConn1 = java.util.concurrent.CountDownLatch(1)
        val openSockets = java.util.Collections.synchronizedList(mutableListOf<java.net.Socket>())

        fun writeH2Frame(out: java.io.OutputStream, type: Int, flags: Int, streamId: Int, payload: ByteArray) {
            val len = payload.size
            val hdr = byteArrayOf(
                ((len ushr 16) and 0xff).toByte(),
                ((len ushr 8) and 0xff).toByte(),
                (len and 0xff).toByte(),
                type.toByte(),
                flags.toByte(),
                ((streamId ushr 24) and 0x7f).toByte(),
                ((streamId ushr 16) and 0xff).toByte(),
                ((streamId ushr 8) and 0xff).toByte(),
                (streamId and 0xff).toByte(),
            )
            out.write(hdr)
            if (payload.isNotEmpty()) out.write(payload)
            out.flush()
        }

        val serverThread = Thread {
            while (!serverSocket.isClosed) {
                val sock = try {
                    serverSocket.accept()
                } catch (_: java.io.IOException) {
                    break
                }
                openSockets.add(sock)
                val connNum = accepted.incrementAndGet()
                Thread {
                    try {
                        val input = java.io.DataInputStream(sock.getInputStream())
                        val out = sock.getOutputStream()
                        val preface = ByteArray(24)
                        input.readFully(preface)
                        // Empty server SETTINGS frame.
                        writeH2Frame(out, type = 0x04, flags = 0x00, streamId = 0, payload = ByteArray(0))
                        var answeredOnce = false
                        while (!sock.isClosed) {
                            val h = ByteArray(9)
                            input.readFully(h)
                            val len = ((h[0].toInt() and 0xff) shl 16) or ((h[1].toInt() and 0xff) shl 8) or (h[2].toInt() and 0xff)
                            val type = h[3].toInt() and 0xff
                            val flags = h[4].toInt() and 0xff
                            val streamId = ((h[5].toInt() and 0x7f) shl 24) or
                                ((h[6].toInt() and 0xff) shl 16) or
                                ((h[7].toInt() and 0xff) shl 8) or
                                (h[8].toInt() and 0xff)
                            val payload = ByteArray(len)
                            if (len > 0) input.readFully(payload)
                            val blackholed = connNum == 1 && answeredOnce
                            if (type == 0x06 && connNum == 1) {
                                // HTTP/2 PING frame emitted by OkHttp degraded-connection probe.
                                pingSeenOnConn1.countDown()
                            }
                            if (blackholed) continue
                            when (type) {
                                0x04 -> if ((flags and 0x01) == 0) {
                                    writeH2Frame(out, type = 0x04, flags = 0x01, streamId = 0, payload = ByteArray(0))
                                }
                                0x01 -> {
                                    // HPACK indexed header 0x88 = ":status: 200"
                                    val body = if (connNum == 1) "first".toByteArray() else "second".toByteArray()
                                    writeH2Frame(out, type = 0x01, flags = 0x04, streamId = streamId, payload = byteArrayOf(0x88.toByte()))
                                    writeH2Frame(out, type = 0x00, flags = 0x01, streamId = streamId, payload = body)
                                    answeredOnce = true
                                }
                            }
                        }
                    } catch (_: java.io.IOException) {
                    }
                }.apply { isDaemon = true }.start()
            }
        }.apply { isDaemon = true }
        serverThread.start()

        val baseClient = Api.defaultHttp().newBuilder()
            .protocols(listOf(okhttp3.Protocol.H2_PRIOR_KNOWLEDGE))
            .build()
        val serverUrl = "http://127.0.0.1:${serverSocket.localPort}"
        try {
            val ev1 = executeRelayRpcUnary(
                http = baseClient,
                path = "/healthz",
                server = serverUrl,
                timeoutMs = 2_000L,
                opId = 301L,
            )
            assertEquals(RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_NONE, ev1.transportErrorKind)
            assertArrayEquals("first".toByteArray(), ev1.responseBytes.toByteArray())
            assertEquals(1, accepted.get())

            // RPC #2 reuses blackholed Conn #1 and must time out via StreamTimeout + send degraded PING.
            val ev2 = executeRelayRpcUnary(
                http = baseClient,
                path = "/healthz",
                server = serverUrl,
                timeoutMs = 300L,
                opId = 302L,
            )
            assertEquals(RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_TIMEOUT, ev2.transportErrorKind)
            assertTrue("expected OkHttp HTTP/2 degraded PING on timed-out connection", pingSeenOnConn1.await(2, java.util.concurrent.TimeUnit.SECONDS))

            // Wait past OkHttp's 1s DEGRADED_PONG_TIMEOUT_NS so Conn #1 becomes unhealthy.
            Thread.sleep(1_150L)

            val ev3 = executeRelayRpcUnary(
                http = baseClient,
                path = "/healthz",
                server = serverUrl,
                timeoutMs = 2_000L,
                opId = 303L,
            )
            assertEquals(RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_NONE, ev3.transportErrorKind)
            assertArrayEquals("second".toByteArray(), ev3.responseBytes.toByteArray())
            assertEquals(2, accepted.get())
        } finally {
            runCatching { serverSocket.close() }
            synchronized(openSockets) { openSockets.forEach { runCatching { it.close() } } }
            baseClient.dispatcher.cancelAll()
            baseClient.connectionPool.evictAll()
        }
    }
}
