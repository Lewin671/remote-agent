package io.github.lewin671.remoteagent.core

import com.google.protobuf.ByteString
import com.google.protobuf.Timestamp
import io.github.lewin671.remoteagent.proto.*
import io.github.lewin671.remoteagent.proto.Command
import io.github.lewin671.remoteagent.proto.CommandResult
import io.github.lewin671.remoteagent.proto.DeviceKind
import io.github.lewin671.remoteagent.proto.Envelope
import io.github.lewin671.remoteagent.proto.Event
import io.github.lewin671.remoteagent.proto.ForwardReply
import io.github.lewin671.remoteagent.proto.Header
import io.github.lewin671.remoteagent.proto.MachineMeta
import io.github.lewin671.remoteagent.proto.PayloadKind
import io.github.lewin671.remoteagent.proto.PeerFrame
import io.github.lewin671.remoteagent.proto.PutMachineRequest
import io.github.lewin671.remoteagent.proto.PutSessionRequest
import io.github.lewin671.remoteagent.proto.ServerFrame
import io.github.lewin671.remoteagent.proto.Session
import io.github.lewin671.remoteagent.proto.StoredEvent
import io.github.lewin671.remoteagent.proto.StreamHello
import io.github.lewin671.remoteagent.proto.UploadEventsRequest
import java.io.File
import java.nio.file.Files
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString.Companion.toByteString
import org.junit.Assume

/** A remote-agent-server process on a free local port. */
class TestServer(
    private val dbDir: File = Files.createTempDirectory("ra-server").toFile(),
    private val signupMode: String = "token",
    private val signupBits: Int = 0,
) : AutoCloseable {
    var port: Int = 0
        private set

    val url: String
        get() = "http://127.0.0.1:$port"

    val setupToken = "setup-token-for-tests"
    private var proc: Process? = null
    private var shutdownHook: Thread? = null

    init {
        start()
    }

    fun start() {
        val bin = File(System.getProperty("raServer") ?: "")
        Assume.assumeTrue("the Go server was not built", bin.canExecute())
        val log = File(dbDir, "server.log")
        val pb =
            ProcessBuilder(
                bin.absolutePath,
                "-listen",
                "127.0.0.1:$port",
                "-db",
                File(dbDir, "ra.db").absolutePath,
                "-signup",
                signupMode,
                "-signup-bits",
                signupBits.toString(),
                "-watch-stdin",
            )
        pb.environment()["RA_SETUP_TOKEN"] = setupToken
        pb.redirectError(log)
        val started = pb.start()
        val hook = Thread { stop() }
        synchronized(this) {
            proc = started
            shutdownHook = hook
        }
        runCatching { Runtime.getRuntime().addShutdownHook(hook) }
        // Read this child's post-bind notification, not a polled log file or
        // a guessed port. stderr remains in the per-test diagnostic log.
        val reader = java.util.concurrent.Executors.newSingleThreadExecutor { work ->
            Thread(work, "test-relay-ready").apply { isDaemon = true }
        }
        try {
            val ready = reader.submit<String> { started.inputStream.bufferedReader().readLine() }
                .get(10, TimeUnit.SECONDS)
            check(ready != null && ready.startsWith("TEST_SERVER_URL=")) { "test relay exited before readiness" }
            port = java.net.URI(ready.substringAfter('=')).port
            check(port > 0)
        } catch (error: Exception) {
            stop()
            dbDir.deleteRecursively()
            throw IllegalStateException("test relay did not become ready", error)
        } finally {
            reader.shutdownNow()
        }
    }

    fun stop() {
        val (child, hook) = synchronized(this) {
            val c = proc ?: return
            val h = shutdownHook
            proc = null
            shutdownHook = null
            c to h
        }
        if (hook != null) {
            runCatching { Runtime.getRuntime().removeShutdownHook(hook) }
        }
        runCatching { child.outputStream.close() }
        child.destroy()
        if (!child.waitFor(5, TimeUnit.SECONDS)) {
            child.destroyForcibly()
            check(child.waitFor(5, TimeUnit.SECONDS)) { "test relay did not stop" }
        }
    }

    override fun close() {
        stop()
        TestSecurity.remove(url)
        if (System.getenv("RA_KEEP_TEST_DIRS") != null) {
            println("test server dir: ${dbDir.absolutePath}")
            println(File(dbDir, "server.log").readText().takeLast(4000))
        } else {
            dbDir.deleteRecursively()
        }
    }
}

/**
 * A stand-in for the daemon: it uploads a machine, sessions and events the way internal/relay does,
 * and answers forwarded commands.
 */
class FakeDaemon(val account: Account, private val http: OkHttpClient, val phone: Account) :
    AutoCloseable {
    private val security = TestSecurity.get(account.server)
    private val store = security.stores.getValue(account.deviceId)

    private fun seal(h: Header, plain: ByteArray, seed: ByteArray? = null): Envelope =
        security.seal(account, h, plain, seed)

    private fun openWithMeta(
        env: Envelope,
        seed: ByteArray? = null,
    ): Triple<Header, ByteArray, Int> = security.openWithPurpose(account, env, seed)

    val id = account.deviceId
    private val api = TestApi(account.server, http)
    private var token = ""
    private var ws: WebSocket? = null
    private var metaRev = 0L
    val sessionKeys = HashMap<String, ByteArray>()
    private val info = java.util.concurrent.ConcurrentHashMap<String, Session>()
    private val history =
        java.util.concurrent.ConcurrentHashMap<String, CopyOnWriteArrayList<Event>>()
    private val sessionRevs = HashMap<String, Long>()
    private val lastSeq = HashMap<String, Long>()
    val commands = LinkedBlockingQueue<Pair<Header, Command>>()

    suspend fun login() {
        token = loginWithStore(TestApi(account.server, http), account.deviceId, store).token
    }

    suspend fun putMachine(
        hostname: String,
        protocol: Int = PEER_PROTOCOL_VERSION,
    ) {
        metaRev++
        val meta =
            MachineMeta.newBuilder()
                .setHostname(hostname)
                .setOs("darwin")
                .setHome("/Users/me")
                .setProtocolVersion(protocol)
                .build()
        val env =
            seal(
                header(PayloadKind.PAYLOAD_KIND_MACHINE_META).setSeq(metaRev).build(),
                meta.toByteArray(),
            )
        api.unary(
            "/remoteagent.v1.MachineService/PutMachine",
            PutMachineRequest.newBuilder().setMeta(env).build(),
            PutMachineResponse::parseFrom,
            token,
        )
    }

    suspend fun putSession(sid: String, info: Session) {
        this.info[sid] = info.toBuilder().setId(sid).build()
        val key = sessionKeys.getOrPut(sid) { randomBytes(32) }
        val rev = (sessionRevs[sid] ?: 0) + 1
        sessionRevs[sid] = rev
        val keyEnv =
            seal(
                header(PayloadKind.PAYLOAD_KIND_SESSION_KEY).setSessionId(sid).setSeq(1).build(),
                key,
            )
        val meta =
            seal(
                header(PayloadKind.PAYLOAD_KIND_SESSION_META).setSessionId(sid).setSeq(rev).build(),
                info.toBuilder().setId(sid).build().toByteArray(),
            )
        api.unary(
            "/remoteagent.v1.MachineService/PutSession",
            PutSessionRequest.newBuilder()
                .setSessionId(sid)
                .setKey(keyEnv)
                .setMeta(meta)
                .build(),
            PutSessionResponse::parseFrom,
            token,
        )
    }

    /** Appends events to a session, numbering them. */
    suspend fun upload(sid: String, vararg events: Event.Builder) {
        val key = sessionKeys.getValue(sid)
        val stored =
            events.map { b ->
                val seq = (lastSeq[sid] ?: 0) + 1
                lastSeq[sid] = seq
                val ev =
                    b.setSeq(seq)
                        .setSessionId(sid)
                        .setTime(
                            Timestamp.newBuilder().setSeconds(System.currentTimeMillis() / 1000)
                        )
                        .build()
                history.getOrPut(sid) { CopyOnWriteArrayList() }.add(ev)
                StoredEvent.newBuilder()
                    .setSeq(seq)
                    .setEnvelope(
                        seal(
                            header(PayloadKind.PAYLOAD_KIND_EVENT)
                                .setSessionId(sid)
                                .setSeq(seq)
                                .build(),
                            ev.toByteArray(),
                            key,
                        )
                    )
                    .build()
            }
        api.unary(
            "/remoteagent.v1.MachineService/UploadEvents",
            UploadEventsRequest.newBuilder().setSessionId(sid).addAllEvents(stored).build(),
            UploadEventsResponse::parseFrom,
            token,
        )
    }

    fun connect() {
        val url = account.server.replaceFirst("http", "ws") + "/v1/stream"
        ws =
            http.newWebSocket(
                Request.Builder().url(url).build(),
                object : WebSocketListener() {
                    override fun onOpen(webSocket: WebSocket, response: Response) {
                        webSocket.send(
                            PeerFrame.newBuilder()
                                .setHello(StreamHello.newBuilder().setToken(token))
                                .build()
                                .toByteArray()
                                .toByteString()
                        )
                    }

                    override fun onMessage(webSocket: WebSocket, bytes: okio.ByteString) {
                        val f = ServerFrame.parseFrom(bytes.toByteArray())
                        if (!f.hasForwardCall()) return
                        val call = f.forwardCall
                        val (h, pt, purpose) = openWithMeta(call.command)
                        val cmd = Command.parseFrom(pt)
                        if (!cmd.hasGetLiveSnapshot()) commands += h to cmd
                        val result =
                            if (cmd.hasGetLiveSnapshot()) {
                                val sid = cmd.getLiveSnapshot.sessionId
                                CommandResult.newBuilder()
                                    .setLiveSnapshot(
                                        LiveSnapshot.newBuilder()
                                            .setRunning(false)
                                            .setSession(
                                                info[sid] ?: Session.newBuilder().setId(sid).build()
                                            )
                                            .build()
                                    )
                                    .build()
                            } else {
                                CommandResult.newBuilder()
                                    .setErrorCode("unimplemented")
                                    .setErrorMessage("fake daemon")
                                    .build()
                            }
                        val domain = security.domains[account.accountId]
                            ?: security.record(account.deviceId).domain
                        val binding = requestIdentityForTest(account.accountId, domain, h, purpose, pt)
                        val proof = result.toBuilder().setRequestKeyHash(ByteString.copyFrom(binding.first)).setPayloadHash(ByteString.copyFrom(binding.second)).apply {
                            if (result.outcome.isEmpty()) { setOutcome("executed"); setReason("completed"); setResultAvailable(true) }
                        }.build()
                        val env =
                            seal(
                                header(PayloadKind.PAYLOAD_KIND_COMMAND_RESULT)
                                    .setSessionId(h.sessionId)
                                    .setRequestId(h.requestId)
                                    .build(),
                                proof.toByteArray(),
                            )
                        webSocket.send(
                            PeerFrame.newBuilder()
                                .setForwardReply(
                                    ForwardReply.newBuilder().setCallId(call.callId).setResult(env).setOutcome(proof.outcome).setReason(proof.reason).setAttemptId(call.attemptId)
                                )
                                .build()
                                .toByteArray()
                                .toByteString()
                        )
                    }
                },
            )
    }

    private fun header(kind: PayloadKind) =
        Header.newBuilder().setKind(kind).setMachineId(id).setSender(id)

    override fun close() {
        ws?.close(1000, null)
        ws = null
    }

    companion object {
        suspend fun create(
            root: ByteArray,
            server: String,
            http: OkHttpClient,
            setupToken: String,
        ): FakeDaemon {
            val phone = newAuthorityAccount(root, server, http, setupToken)
            val machine = approvedClient(phone, http, DeviceKind.DEVICE_KIND_MACHINE)
            return FakeDaemon(machine, http, phone).also { it.login() }
        }
    }
}
