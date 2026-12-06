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
            members = listOf(Triple(machineId, machineSeed, machineX)),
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
        // (prevents 45s readTimeout truncation when Core sets timeout_ms > 45s).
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
        assertEquals(0, seenConnectTimeoutMs)
        assertEquals(0, seenReadTimeoutMs)
        assertEquals(0, seenWriteTimeoutMs)
        assertEquals(java.util.concurrent.TimeUnit.MILLISECONDS.toNanos(1_500L), seenCallTimeoutNanos)
        assertEquals(RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_NONE, ev.transportErrorKind)
        assertArrayEquals("ok".toByteArray(), ev.responseBytes.toByteArray())
    }
}
