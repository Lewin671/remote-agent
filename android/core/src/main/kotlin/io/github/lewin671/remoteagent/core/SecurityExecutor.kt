package io.github.lewin671.remoteagent.core

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.Effect
import io.github.lewin671.remoteagent.core.proto.EffectBatch
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import io.github.lewin671.remoteagent.core.proto.RelayRpcCancelEffect
import io.github.lewin671.remoteagent.core.proto.RelayRpcEffect
import io.github.lewin671.remoteagent.core.proto.RelayRpcResultEvent
import io.github.lewin671.remoteagent.core.proto.RelayTransportErrorKind
import io.github.lewin671.remoteagent.core.proto.SecurityEffect
import io.github.lewin671.remoteagent.core.proto.SecurityEvent
import io.github.lewin671.remoteagent.core.proto.SecurityKeyAgreeEffect
import io.github.lewin671.remoteagent.core.proto.SecurityKeyAgreedEvent
import io.github.lewin671.remoteagent.core.proto.SecurityKeyDiscardEffect
import io.github.lewin671.remoteagent.core.proto.SecurityKeyEncapsulateEffect
import io.github.lewin671.remoteagent.core.proto.SecurityKeyEncapsulatedEvent
import io.github.lewin671.remoteagent.core.proto.SecurityKeyGenerateEffect
import io.github.lewin671.remoteagent.core.proto.SecurityKeyGeneratedEvent
import io.github.lewin671.remoteagent.core.proto.SecurityKeySignEffect
import io.github.lewin671.remoteagent.core.proto.SecurityKeySignedEvent
import io.github.lewin671.remoteagent.core.proto.SecurityNotifyDisplay
import io.github.lewin671.remoteagent.core.proto.SecurityOpenNotifyEvent
import io.github.lewin671.remoteagent.core.proto.SecurityStorageEffect
import io.github.lewin671.remoteagent.core.proto.SecurityStorageResultEvent
import io.github.lewin671.remoteagent.core.proto.TransportEffect
import io.github.lewin671.remoteagent.core.proto.TransportEvent
import io.github.lewin671.remoteagent.corebind.Corebind
import io.github.lewin671.remoteagent.proto.Envelope
import io.github.lewin671.remoteagent.proto.NotifyKind
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import okhttp3.Authenticator
import okhttp3.Call
import okhttp3.Callback
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import java.io.IOException
import java.io.InterruptedIOException
import java.net.UnknownHostException
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.coroutines.resume

private val PROTO_MEDIA_TYPE = "application/proto".toMediaType()
private const val DEFAULT_RELAY_RPC_TIMEOUT_MS = 45_000L
private const val RPC_HTTP2_PING_INTERVAL_MS = 20_000L

private fun errorMessage(t: Throwable): String = t.message?.takeIf { it.isNotEmpty() } ?: t.javaClass.simpleName

/**
 * Keeps OkHttp's per-stream HTTP/2 read timeout slightly below [callTimeoutMs] so a hung pooled
 * HTTP/2 stream fires `Http2Stream.StreamTimeout` (triggering OkHttp's degraded-ping health check)
 * before whole-call `RealCall.cancel()` resets the stream without marking the connection unhealthy.
 */
internal fun rpcPhaseReadTimeoutMs(callTimeoutMs: Long): Long {
    if (callTimeoutMs <= 100L) return callTimeoutMs
    val margin = minOf(250L, maxOf(25L, callTimeoutMs / 20L))
    return maxOf(1L, callTimeoutMs - margin)
}

private fun buildRpcHttpClient(http: OkHttpClient): OkHttpClient =
    http.newBuilder()
        .connectTimeout(0L, TimeUnit.MILLISECONDS)
        .readTimeout(0L, TimeUnit.MILLISECONDS)
        .writeTimeout(0L, TimeUnit.MILLISECONDS)
        .pingInterval(
            if (http.pingIntervalMillis > 0) http.pingIntervalMillis.toLong() else RPC_HTTP2_PING_INTERVAL_MS,
            TimeUnit.MILLISECONDS,
        )
        .retryOnConnectionFailure(false)
        .followRedirects(false)
        .followSslRedirects(false)
        .authenticator(Authenticator.NONE)
        .proxyAuthenticator(Authenticator.NONE)
        .apply { interceptors().add(0, OneShotRPCBody) }
        .build()

private fun applyRpcTimeouts(baseHttp: OkHttpClient, timeoutMs: Long): OkHttpClient {
    val effectiveMs = if (timeoutMs > 0L) timeoutMs else DEFAULT_RELAY_RPC_TIMEOUT_MS
    return baseHttp.newBuilder()
        .callTimeout(effectiveMs, TimeUnit.MILLISECONDS)
        .connectTimeout(effectiveMs, TimeUnit.MILLISECONDS)
        .readTimeout(rpcPhaseReadTimeoutMs(effectiveMs), TimeUnit.MILLISECONDS)
        .writeTimeout(effectiveMs, TimeUnit.MILLISECONDS)
        .build()
}

/**
 * Executes all host-side security and universal relay byte-pipe effects emitted by Go `clientcore`:
 * - Key generation, Ed25519 signing, X25519 agreement, KEM encapsulation, discard
 * - CAS storage operations & bootstrap / clear-all
 * - Connect unary binary-protobuf RPC & /healthz transport with one-shot body guard and cancellation
 */
class SecurityExecutor(
    private val store: SecurityStoreV4,
    http: OkHttpClient,
    private val emit: (CoreEvent) -> Unit,
    parentScope: CoroutineScope,
    private val allowPlainHttp: Boolean = true,
    dispatcher: CoroutineDispatcher = Dispatchers.IO,
    @Volatile private var defaultServer: String = "",
    @Volatile private var defaultDeviceId: String = "",
    cryptoDispatcher: CoroutineDispatcher = if (dispatcher === Dispatchers.IO) Dispatchers.Default else dispatcher,
) {
    fun setDefaultAccount(server: String, deviceId: String) {
        defaultServer = server
        defaultDeviceId = deviceId
    }
    private val closed = AtomicBoolean(false)
    private val scope = CoroutineScope(SupervisorJob(parentScope.coroutineContext[kotlinx.coroutines.Job]) + dispatcher)
    private val cryptoScope = CoroutineScope(SupervisorJob(parentScope.coroutineContext[kotlinx.coroutines.Job]) + cryptoDispatcher)
    private val activeRelayJobs = ConcurrentHashMap<Long, Job>()
    private val timedRpcClients = ConcurrentHashMap<Long, OkHttpClient>()
    private val rpcHttp = buildRpcHttpClient(http)

    fun close() {
        if (closed.compareAndSet(false, true)) {
            activeRelayJobs.values.forEach { it.cancel() }
            activeRelayJobs.clear()
            timedRpcClients.clear()
            cryptoScope.cancel()
            scope.cancel()
        }
    }

    private fun emitIfOpen(block: CoreEvent.Builder.() -> Unit) {
        if (!closed.get()) emit(CoreEvent.newBuilder().apply(block).build())
    }

    private inline fun <T> launchOp(
        crossinline onErr: (String) -> T,
        crossinline emitBlock: CoreEvent.Builder.(T) -> Unit,
        opScope: CoroutineScope = scope,
        crossinline block: suspend () -> T,
    ) {
        if (closed.get()) return
        opScope.launch {
            val ev = try {
                block()
            } catch (t: Throwable) {
                if (t is CancellationException) throw t
                onErr(errorMessage(t))
            }
            emitIfOpen { emitBlock(ev) }
        }
    }

    fun handleEffect(outer: Effect): Boolean {
        when (outer.domainCase) {
            Effect.DomainCase.SECURITY -> {
                val eff = outer.security
                when (eff.effectCase) {
                    SecurityEffect.EffectCase.SECURITY_KEY_GENERATE -> launchOp(
                        { SecurityKeyGeneratedEvent.newBuilder().setOpId(eff.securityKeyGenerate.opId).setError(it).build() },
                        { setSecurity(SecurityEvent.newBuilder().setSecurityKeyGenerated(it)) },
                    ) {
                        val e = eff.securityKeyGenerate
                        val pub = store.generateKey(e.keyKind, e.slot, e.persist)
                        SecurityKeyGeneratedEvent.newBuilder().setOpId(e.opId).setPublicKey(ByteString.copyFrom(pub)).build()
                    }
                    SecurityEffect.EffectCase.SECURITY_KEY_SIGN -> launchOp(
                        { SecurityKeySignedEvent.newBuilder().setOpId(eff.securityKeySign.opId).setError(it).build() },
                        { setSecurity(SecurityEvent.newBuilder().setSecurityKeySigned(it)) },
                    ) {
                        val e = eff.securityKeySign
                        val msg = e.message.toByteArray()
                        require(msg.isNotEmpty()) { "empty message to sign" }
                        val sig = store.signKey(e.keyKind, e.slot, msg, e.context)
                        SecurityKeySignedEvent.newBuilder().setOpId(e.opId).setSignature(ByteString.copyFrom(sig)).build()
                    }
                    SecurityEffect.EffectCase.SECURITY_KEY_AGREE -> launchOp(
                        { SecurityKeyAgreedEvent.newBuilder().setOpId(eff.securityKeyAgree.opId).setError(it).build() },
                        { setSecurity(SecurityEvent.newBuilder().setSecurityKeyAgreed(it)) },
                    ) {
                        val e = eff.securityKeyAgree
                        val shared = store.agreeKey(
                            e.keyKind,
                            e.slot,
                            e.peerPublic.toByteArray(),
                            e.mlkemKeyKind,
                            e.mlkemSlot,
                            e.info.toByteArray(),
                            e.exportLabel.toByteArray(),
                        )
                        SecurityKeyAgreedEvent.newBuilder().setOpId(e.opId).setShared(ByteString.copyFrom(shared)).build()
                    }
                    SecurityEffect.EffectCase.SECURITY_KEY_ENCAPSULATE -> launchOp(
                        onErr = { SecurityKeyEncapsulatedEvent.newBuilder().setOpId(eff.securityKeyEncapsulate.opId).setError(it).build() },
                        emitBlock = { setSecurity(SecurityEvent.newBuilder().setSecurityKeyEncapsulated(it)) },
                        opScope = cryptoScope,
                    ) {
                        val e = eff.securityKeyEncapsulate
                        SecurityKeyEncapsulatedEvent.newBuilder().setOpId(e.opId).addAllPairs(store.encapsulate(e.recipientsList)).build()
                    }
                    SecurityEffect.EffectCase.SECURITY_KEY_DISCARD -> if (!closed.get()) {
                        val e = eff.securityKeyDiscard
                        scope.launch { runCatching { store.discardKey(e.keyKind, e.slot) } }
                    }
                    SecurityEffect.EffectCase.SECURITY_STORAGE -> launchOp(
                        { SecurityStorageResultEvent.newBuilder().setOpId(eff.securityStorage.opId).setError(it).build() },
                        { setSecurity(SecurityEvent.newBuilder().setSecurityStorageResult(it)) },
                    ) {
                        val res = store.executeStorage(eff.securityStorage)
                        if (eff.securityStorage.op == io.github.lewin671.remoteagent.core.proto.SecurityStorageOp.SECURITY_STORAGE_OP_READ_BOOTSTRAP &&
                            res.loginToken.isEmpty() &&
                            defaultServer.isNotEmpty() &&
                            defaultDeviceId.isNotEmpty()
                        ) {
                            val saved = runCatching { store.loadLoginToken(defaultServer, defaultDeviceId) }.getOrNull()
                            if (saved != null && saved.token.isNotEmpty()) {
                                res.toBuilder()
                                    .setLoginToken(saved.token)
                                    .setLoginTokenExpiresMs(saved.expiresMs)
                                    .build()
                            } else {
                                res
                            }
                        } else {
                            res
                        }
                    }
                    else -> return false
                }
            }
            Effect.DomainCase.TRANSPORT -> {
                val tr = outer.transport
                when (tr.effectCase) {
                    TransportEffect.EffectCase.RELAY_RPC -> handleRelayRpc(tr.relayRpc)
                    TransportEffect.EffectCase.RELAY_RPC_CANCEL -> handleRelayRpcCancel(tr.relayRpcCancel)
                    else -> return false
                }
            }
            else -> return false
        }
        return true
    }

    fun handleRelayRpc(eff: RelayRpcEffect) {
        if (closed.get()) return
        val opId = eff.opId
        val job = scope.launch {
            val res = try {
                executeRelayUnary(
                    opId = opId,
                    path = eff.path,
                    server = eff.server,
                    authToken = eff.authToken,
                    timeoutMs = eff.timeoutMs,
                    attemptHeader = eff.attemptHeader,
                    requestBytes = eff.requestBytes.toByteArray(),
                )
            } catch (t: Throwable) {
                if (t is CancellationException) throw t
                val kind = if (t is IllegalArgumentException) {
                    RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_INVALID_INPUT
                } else {
                    RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_NETWORK
                }
                relayRpcErr(opId, kind, errorMessage(t))
            }
            emitIfOpen { setTransport(TransportEvent.newBuilder().setRelayRpcResult(res)) }
        }
        activeRelayJobs[opId] = job
        job.invokeOnCompletion { activeRelayJobs.remove(opId, job) }
    }

    fun handleRelayRpcCancel(eff: RelayRpcCancelEffect) {
        activeRelayJobs.remove(eff.opId)?.cancel()
    }

    private fun rpcClientForTimeout(timeoutMs: Long): OkHttpClient {
        val effectiveMs = if (timeoutMs > 0L) timeoutMs else DEFAULT_RELAY_RPC_TIMEOUT_MS
        timedRpcClients[effectiveMs]?.let { return it }
        val built = applyRpcTimeouts(rpcHttp, effectiveMs)
        if (timedRpcClients.size < MAX_TIMED_RPC_CLIENTS) {
            return timedRpcClients.putIfAbsent(effectiveMs, built) ?: built
        }
        return built
    }

    internal suspend fun executeRelayUnary(
        opId: Long,
        path: String,
        server: String,
        authToken: String = "",
        timeoutMs: Long = 0L,
        attemptHeader: String = "",
        requestBytes: ByteArray = ByteArray(0),
    ): RelayRpcResultEvent = executeRelayRpcUnary(
        http = rpcClientForTimeout(timeoutMs),
        path = path,
        server = server.ifEmpty { defaultServer },
        authToken = authToken,
        timeoutMs = 0L,
        attemptHeader = attemptHeader,
        requestBytes = requestBytes,
        allowPlainHttp = allowPlainHttp,
        opId = opId,
        preconfiguredHttp = true,
    )

    companion object {
        private const val MAX_TIMED_RPC_CLIENTS = 16
    }
}

private fun relayRpcOk(opId: Long, bodyBytes: ByteArray, relayEpoch: String): RelayRpcResultEvent =
    RelayRpcResultEvent.newBuilder()
        .setOpId(opId)
        .setResponseBytes(ByteString.copyFrom(bodyBytes))
        .apply { if (relayEpoch.isNotEmpty()) setRelayEpoch(relayEpoch) }
        .build()

private fun relayRpcErr(
    opId: Long,
    kind: RelayTransportErrorKind,
    msg: String,
    relayEpoch: String = "",
): RelayRpcResultEvent =
    RelayRpcResultEvent.newBuilder()
        .setOpId(opId)
        .setTransportErrorKind(kind)
        .setDiagnosticMessage(msg)
        .apply {
            if (relayEpoch.isNotEmpty()) setRelayEpoch(relayEpoch)
        }
        .build()

/** Executes a single unary relay HTTP+protobuf call and returns raw response/error bytes to Core. */
suspend fun executeRelayRpcUnary(
    http: OkHttpClient,
    path: String,
    server: String,
    authToken: String = "",
    timeoutMs: Long = 0L,
    attemptHeader: String = "",
    requestBytes: ByteArray = ByteArray(0),
    allowPlainHttp: Boolean = true,
    opId: Long = 0L,
    preconfiguredHttp: Boolean = false,
): RelayRpcResultEvent {
    if (path.isEmpty()) {
        return relayRpcErr(opId, RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_INVALID_INPUT, "missing relay rpc path")
    }
    if (server.isEmpty()) {
        return relayRpcErr(opId, RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_INVALID_INPUT, "missing relay server")
    }
    val reqBuilder = try {
        val url = Secret.checkServer(server, allowPlainHttp = allowPlainHttp).trimEnd('/') + path
        Request.Builder().url(url)
    } catch (e: IllegalArgumentException) {
        return relayRpcErr(opId, RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_INVALID_INPUT, errorMessage(e))
    }
    val isHealthz = path == "/healthz"
    if (isHealthz) {
        reqBuilder.header("Cache-Control", "no-store").get()
    } else {
        reqBuilder
            .header("Content-Type", "application/proto")
            .header("Connect-Protocol-Version", "1")
            .apply {
                if (authToken.isNotEmpty()) header("Authorization", "Bearer $authToken")
                if (attemptHeader.isNotEmpty()) header("Remote-Agent-Attempt", attemptHeader)
            }
            .post(requestBytes.toRequestBody(PROTO_MEDIA_TYPE))
    }
    val baseHttp = if (preconfiguredHttp) http else buildRpcHttpClient(http)
    val client = if (preconfiguredHttp) {
        baseHttp
    } else {
        applyRpcTimeouts(baseHttp, timeoutMs)
    }
    return suspendCancellableCoroutine { cont ->
        val call = client.newCall(reqBuilder.build())
        cont.invokeOnCancellation {
            call.cancel()
        }
        fun classifyFailure(call: Call, e: Throwable): RelayTransportErrorKind = when {
            e is InterruptedIOException -> RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_TIMEOUT
            call.isCanceled() -> RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_CANCELED
            e is UnknownHostException -> RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_DNS_UNRESOLVED
            else -> RelayTransportErrorKind.RELAY_TRANSPORT_ERROR_KIND_NETWORK
        }
        call.enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) {
                if (!cont.isActive) return
                cont.resume(
                    relayRpcErr(
                        opId = opId,
                        kind = classifyFailure(call, e),
                        msg = errorMessage(e),
                    ),
                )
            }

            override fun onResponse(call: Call, response: Response) {
                val result = try {
                    response.use { res ->
                        val epoch = res.header(RELAY_EPOCH_HEADER).orEmpty()
                        val bodyBytes = res.body?.bytes() ?: ByteArray(0)
                        if (res.isSuccessful) {
                            relayRpcOk(opId, bodyBytes, epoch)
                        } else {
                            RelayRpcResultEvent.newBuilder()
                                .setOpId(opId)
                                .setHttpStatus(res.code)
                                .setContentType(res.header("Content-Type").orEmpty())
                                .setRawErrorBody(ByteString.copyFrom(bodyBytes))
                                .apply { if (epoch.isNotEmpty()) setRelayEpoch(epoch) }
                                .build()
                        }
                    }
                } catch (t: Throwable) {
                    if (t is Error) throw t
                    relayRpcErr(
                        opId = opId,
                        kind = classifyFailure(call, t),
                        msg = errorMessage(t),
                    )
                }
                if (cont.isActive) cont.resume(result)
            }
        })
    }
}

/**
 * Decodes, verifies, and projects a push notification [Envelope] using Go `clientcore` Path A (`notify_blob`).
 * Runs in a short-lived sandboxed Core instance without needing unlocked device private keys.
 */
fun openNotifyEnvelopeViaCore(
    notifyBlob: ByteArray,
    rawEnvelope: ByteArray,
    nowMs: Long = System.currentTimeMillis(),
    sessionId: String = "",
    tag: String = "",
    machineId: String = "",
    expectedKind: NotifyKind = NotifyKind.NOTIFY_KIND_UNSPECIFIED,
    eventKey: String = "",
): SecurityNotifyDisplay? {
    if (notifyBlob.isEmpty() || rawEnvelope.isEmpty()) return null
    val core = Corebind.new_()
    return try {
        val ev = CoreEvent.newBuilder()
            .setNowMs(nowMs)
            .setSecurity(SecurityEvent.newBuilder().setSecurityOpenNotify(
                SecurityOpenNotifyEvent.newBuilder()
                    .setOpId(1L)
                    .setNotifyBlob(ByteString.copyFrom(notifyBlob))
                    .setRawEnvelope(ByteString.copyFrom(rawEnvelope))
                    .setNowMs(nowMs)
                    .setSessionId(sessionId)
                    .setTag(tag)
                    .setMachineId(machineId)
                    .setExpectedKind(expectedKind)
                    .setEventKey(eventKey),
            ))
            .build()
        val batchBytes: ByteArray? = core.dispatch(ev.toByteArray())
        if (batchBytes == null || batchBytes.isEmpty()) return null
        val batch = EffectBatch.parseFrom(batchBytes)
        for (eff in batch.effectsList) {
            if (eff.hasSecurity() && eff.security.hasSecurityNotifyOpened()) {
                val opened = eff.security.securityNotifyOpened
                if (opened.error.isEmpty() && opened.hasDisplay()) {
                    return opened.display
                }
            }
        }
        null
    } finally {
        core.close()
    }
}
