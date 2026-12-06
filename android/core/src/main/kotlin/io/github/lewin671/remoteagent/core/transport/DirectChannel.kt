package io.github.lewin671.remoteagent.core.transport

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.cleanup
import io.github.lewin671.remoteagent.core.proto.DirectStateKind
import io.github.lewin671.remoteagent.core.proto.DirectStatsReport
import io.github.lewin671.remoteagent.proto.Fragment
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import io.github.lewin671.remoteagent.core.hex
import io.github.lewin671.remoteagent.core.sha256
import kotlinx.coroutines.sync.withLock
import java.nio.ByteBuffer
import java.nio.charset.CodingErrorAction
import java.nio.charset.StandardCharsets
import java.security.SecureRandom
import java.util.concurrent.atomic.AtomicBoolean

private const val FRAME_BYTES = 16 shl 10
private const val PAYLOAD_BYTES = FRAME_BYTES - 128
private const val INCOMING_FRAME_CAP = 128

internal fun decodeUtf8Strict(bytes: ByteArray): String =
    StandardCharsets.UTF_8.newDecoder()
        .onMalformedInput(CodingErrorAction.REPORT)
        .onUnmappableCharacter(CodingErrorAction.REPORT)
        .decode(ByteBuffer.wrap(bytes))
        .toString()

private val BARE_LF_OR_CR = Regex("""(^|[^\r])\n|\r(?!\n)""")

/** Minimal platform sanity check before calling WebRTC SDP APIs; semantic validation lives in shared/peerwire. */
internal fun validateMinimalSDP(bytes: ByteArray): String {
    if (bytes.isEmpty() || bytes.size > 60 * 1024) throw PathChanged()
    if (bytes.size >= 3 &&
        bytes[0] == 0xef.toByte() &&
        bytes[1] == 0xbb.toByte() &&
        bytes[2] == 0xbf.toByte()
    ) throw PathChanged()
    val raw = try {
        decodeUtf8Strict(bytes)
    } catch (_: Exception) {
        throw PathChanged()
    }
    if (!raw.endsWith("\r\n") ||
        '\u0000' in raw ||
        raw.any { it == '\u000B' || it == '\u000C' || it == '\u0085' || it == '\u2028' || it == '\u2029' } ||
        BARE_LF_OR_CR.containsMatchIn(raw)
    ) throw PathChanged()
    if ("m=application " !in raw || "a=fingerprint:sha-256 " !in raw) throw PathChanged()
    return raw
}

/** Shared by both PC uses and replacement connections; hints never reset it. */
internal class DirectBudget(private val maxPeers: Int = 4) {
    private class Usage(
        var owner: String,
        val uses: MutableSet<Int> = HashSet(),
        val bytes: IntArray = IntArray(2),
        val frames: IntArray = IntArray(2),
    )

    private val lock = Any()
    private val peers = HashMap<String, Usage>()
    private val totalBytes = IntArray(2)

    fun acquire(peer: String, owner: String, use: Int): Boolean = synchronized(lock) {
        var current = peers[peer]
        if (current == null) {
            if (peers.size >= maxPeers) return false
            current = Usage(owner)
            peers[peer] = current
        } else if (current.uses.isEmpty()) {
            // Previous round released all active uses; allow the new round to take ownership while
            // preserving any unwinding in-flight byte/frame accounting against the shared cap.
            current.owner = owner
        }
        if (current.owner != owner || use in current.uses || current.uses.size >= 2) return false
        current.uses.add(use)
        true
    }

    fun release(peer: String, use: Int, owner: String? = null) = synchronized(lock) {
        val current = peers[peer] ?: return@synchronized
        if (owner == null || current.owner == owner) {
            current.uses.remove(use)
        }
        prune(peer, current)
    }

    fun reserve(peer: String, owner: String, use: Int, direction: Int, bytes: Int, frames: Int): Boolean = synchronized(lock) {
        val current = peers[peer] ?: return false
        if (current.owner != owner || use !in current.uses) return false
        if (bytes < 0 || frames < 0 ||
            current.bytes[direction] + bytes > (2 shl 20) ||
            current.frames[direction] + frames > 128 ||
            totalBytes[direction] + bytes > (16 shl 20)
        ) return false
        current.bytes[direction] += bytes
        current.frames[direction] += frames
        totalBytes[direction] += bytes
        true
    }

    fun free(peer: String, direction: Int, bytes: Int, frames: Int) = synchronized(lock) {
        val current = peers[peer] ?: return@synchronized
        current.bytes[direction] -= bytes
        current.frames[direction] -= frames
        totalBytes[direction] -= bytes
        prune(peer, current)
    }

    private fun prune(peer: String, current: Usage) {
        if (current.uses.isEmpty() && current.bytes[0] == 0 && current.bytes[1] == 0 &&
            current.frames[0] == 0 && current.frames[1] == 0
        ) {
            peers.remove(peer)
        }
    }
}

internal class DirectChannelOptions(
    val peer: String,
    val roundId: Long,
    val use: Int,
    val generation: Long,
    val budget: DirectBudget,
    val valid: () -> Boolean,
    val stun: List<String>,
    val factory: RtcFactory,
    val candidate: (RtcIceCandidate?) -> Unit,
    val state: (DirectStateKind, String) -> Unit,
    val dcState: ((Boolean) -> Unit)? = null,
    val stunError: ((Int, String) -> Unit)? = null,
    val frame: (ByteArray) -> Unit,
    val closed: (String) -> Unit,
    val probeReply: ((ByteArray) -> Unit)? = null,
    val clock: () -> Long = System::currentTimeMillis,
    val monotonic: () -> Long = { System.nanoTime() / 1_000_000L },
    val dispatcher: CoroutineDispatcher = Dispatchers.Default,
    val receiveDispatcher: CoroutineDispatcher = Dispatchers.Default,
    val closeScope: CoroutineScope = DirectChannel.sharedCloseScope,
    val partialTimeoutMs: Long = 5_000L,
)

/** Framed DataChannel adapter; signaling, state machine, and routing policy live in Go Core. */
internal class DirectChannel(private val options: DirectChannelOptions) {
    private class PartialMessage(
        val count: Int,
        val length: Int,
        val hash: ByteArray,
        val parts: MutableMap<Int, ByteArray> = HashMap(),
        var bytes: Int = 0,
        val until: Long,
    )

    private val connOwner = options.roundId.toString()
    private val random = SecureRandom()
    private val lifetimeJob = SupervisorJob()
    private val scope = CoroutineScope(lifetimeJob + options.dispatcher)
    private val stateLock = Any()
    private val writeMutex = Mutex()
    private val wake = Channel<Unit>(Channel.CONFLATED)
    private val incoming = Channel<ByteArray>(INCOMING_FRAME_CAP)

    @Volatile private var confirmed = false
    @Volatile private var ended = false
    @Volatile private var connState = RtcPeerState.NEW
    private val reservationReleased = AtomicBoolean(false)

    private val partial = HashMap<String, PartialMessage>()
    private val waiting = ArrayList<ByteArray>()
    private var expiryJob: Job? = null

    private val pc: RtcPeerConnection
    @Volatile private var dataRef: RtcDataChannel? = null
    @Volatile private var probeRef: RtcDataChannel? = null
    private val data: RtcDataChannel
    private val probe: RtcDataChannel

    init {
        if (!options.valid() ||
            options.stun.size > 2 ||
            options.stun.any { url -> !url.startsWith("stun:") || (url.contains("?") && !url.endsWith("?transport=udp")) } ||
            !options.budget.acquire(options.peer, connOwner, options.use)
        ) {
            throw PathChanged()
        }
        var created: RtcPeerConnection? = null
        val pendingDataState = AtomicBoolean(false)
        val pendingProbeState = AtomicBoolean(false)
        try {
            created = options.factory.create(
                options.stun,
                object : RtcPeerListener {
                    override fun onIceCandidate(candidate: RtcIceCandidate) {
                        if (valid()) options.candidate(candidate)
                    }

                    override fun onIceGatheringComplete() {
                        if (valid()) options.candidate(null)
                    }

                    override fun onConnectionStateChange(state: RtcPeerState) {
                        if (!valid()) return
                        connState = state
                        options.state(DirectStateKind.DIRECT_STATE_KIND_CONN, state.name.lowercase())
                        if (state == RtcPeerState.CLOSED) close("pc_closed")
                    }

                    override fun onIceConnectionStateChange(state: String) {
                        if (valid()) options.state(DirectStateKind.DIRECT_STATE_KIND_ICE, state)
                    }

                    override fun onIceGatheringStateChange(state: String) {
                        if (valid()) options.state(DirectStateKind.DIRECT_STATE_KIND_GATHER, state)
                    }

                    override fun onIceCandidateError(errorCode: Int, address: String) {
                        if (valid()) options.stunError?.invoke(errorCode, address)
                    }

                    override fun onUnexpectedDataChannel() {
                        if (valid()) close("unexpected_dc")
                    }
                },
            )
            val dataListener = object : RtcDataChannelListener {
                override fun onStateChange() {
                    val ch = dataRef
                    if (ch == null) {
                        pendingDataState.set(true)
                        return
                    }
                    handleDataState(ch.state())
                }

                override fun onBufferedAmountChange(previousAmount: Long) {
                    val ch = dataRef ?: return
                    if (ch.bufferedAmount() <= (32 shl 10)) wake.trySend(Unit)
                }

                override fun onMessage(data: ByteArray) {
                    if (!valid()) return
                    if (data.size > FRAME_BYTES) {
                        close("frame_oversize")
                        return
                    }
                    if (!incoming.trySend(data).isSuccess && !ended) {
                        close("frame_overflow")
                    }
                }
            }
            val probeListener = object : RtcDataChannelListener {
                override fun onStateChange() {
                    val ch = probeRef
                    if (ch == null) {
                        pendingProbeState.set(true)
                        return
                    }
                    if (valid() && ch.state() == RtcChannelState.CLOSED) close("dc1_closed")
                }

                override fun onBufferedAmountChange(previousAmount: Long) {}

                override fun onMessage(data: ByteArray) {
                    if (!valid() || data.size != 17) return
                    if (data[0] == 0.toByte()) {
                        val ch = probeRef ?: return
                        if (!ready) return
                        val reply = data.copyOf()
                        reply[0] = 1
                        ch.send(reply, true)
                    } else if (data[0] == 1.toByte()) {
                        options.probeReply?.invoke(data.copyOf())
                    }
                }
            }
            pc = created
            data = pc.createDataChannel("remote-agent", 0, ordered = true, maxRetransmits = null, dataListener)
            dataRef = data
            probe = pc.createDataChannel("remote-agent", 1, ordered = false, maxRetransmits = 0, probeListener)
            probeRef = probe
        } catch (e: Exception) {
            runCatching { created?.close() }
            options.budget.release(options.peer, options.use, connOwner)
            throw PathChanged()
        }

        if (pendingDataState.compareAndSet(true, false)) {
            handleDataState(data.state())
        }
        if (pendingProbeState.compareAndSet(true, false) && valid() && probe.state() == RtcChannelState.CLOSED) {
            close("dc1_closed")
        }

        scope.launch(options.receiveDispatcher) {
            for (msg in incoming) {
                if (!valid()) break
                try {
                    receive(msg)
                } catch (_: Exception) {
                    close("receive_error")
                    break
                }
            }
        }
    }

    private fun handleDataState(state: RtcChannelState) {
        if (!valid()) return
        if (state == RtcChannelState.OPEN) {
            options.state(DirectStateKind.DIRECT_STATE_KIND_DC, "open")
            options.dcState?.invoke(true)
            wake.trySend(Unit)
        } else if (state == RtcChannelState.CLOSED) {
            options.state(DirectStateKind.DIRECT_STATE_KIND_DC, "closed")
            options.dcState?.invoke(false)
            close("dc0_closed")
        }
    }

    private fun schedulePartialExpiryLocked() {
        if (ended || expiryJob?.isActive == true || partial.isEmpty()) return
        expiryJob = scope.launch {
            val self = coroutineContext[Job]
            while (isActive && !ended) {
                val delayMs = synchronized(stateLock) {
                    val nextUntil = partial.values.minOfOrNull { it.until }
                    if (nextUntil == null) {
                        if (expiryJob === self) expiryJob = null
                        return@launch
                    }
                    (nextUntil - options.monotonic()).coerceAtLeast(1L)
                }
                delay(delayMs)
                val now = options.monotonic()
                var stop = false
                val expiredParts = synchronized(stateLock) {
                    val expired = partial.entries.filter { now >= it.value.until }.map { it.key to it.value }
                    for ((k, _) in expired) partial.remove(k)
                    if (partial.isEmpty()) {
                        if (expiryJob === self) expiryJob = null
                        stop = true
                    }
                    expired
                }
                for ((_, part) in expiredParts) {
                    options.budget.free(options.peer, 1, part.bytes, part.parts.size)
                }
                if (stop) return@launch
            }
        }
    }

    private fun valid(): Boolean = !ended && options.valid()

    val ready: Boolean
        get() = confirmed &&
            valid() &&
            data.state() == RtcChannelState.OPEN &&
            connState != RtcPeerState.FAILED &&
            connState != RtcPeerState.CLOSED

    fun sendProbe(raw: ByteArray): Boolean {
        if (confirmed && valid() && (data.state() == RtcChannelState.CLOSED || probe.state() == RtcChannelState.CLOSED)) {
            close(if (data.state() == RtcChannelState.CLOSED) "dc0_closed" else "dc1_closed")
            return false
        }
        if (!ready || probe.state() != RtcChannelState.OPEN || raw.size != 17) return false
        if (!probe.send(raw, true)) {
            close("probe_send_failed")
            return false
        }
        return true
    }

    suspend fun description(offer: Boolean, restart: Boolean = false): ByteArray {
        if (!valid()) throw PathChanged()
        val sdp = if (offer) pc.createOffer(restart) else pc.createAnswer()
        if (!valid() || sdp.isEmpty()) throw PathChanged()
        val raw = sdp.toByteArray(StandardCharsets.UTF_8)
        validateMinimalSDP(raw)
        pc.setLocalDescription(offer, sdp)
        if (!valid()) throw PathChanged()
        return raw
    }

    suspend fun remote(raw: ByteArray, offer: Boolean) {
        if (!valid()) throw PathChanged()
        val sdp = validateMinimalSDP(raw)
        pc.setRemoteDescription(offer, sdp)
        if (!valid()) throw PathChanged()
    }

    suspend fun addCandidate(candidate: String, sdpMid: String, sdpMLineIndex: Int, usernameFragment: String) {
        if (!valid()) throw PathChanged()
        pc.addIceCandidate(candidate, sdpMid, sdpMLineIndex, usernameFragment)
        if (!valid()) throw PathChanged()
    }

    suspend fun endOfCandidates() {
        if (!valid()) throw PathChanged()
        pc.endOfCandidates()
        if (!valid()) throw PathChanged()
    }

    fun confirm() {
        val queued = synchronized(stateLock) {
            if (!valid()) return
            confirmed = true
            waiting.toList().also { waiting.clear() }
        }
        for (raw in queued) deliver(raw)
    }

    suspend fun readStats(): DirectStatsReport {
        if (!valid()) throw PathChanged()
        val report = pc.readStats()
        return if (report.dcState.isNotEmpty()) {
            report
        } else {
            val dcState = runCatching { data.state().name.lowercase() }.getOrDefault("")
            if (dcState.isNotEmpty()) report.toBuilder().setDcState(dcState).build() else report
        }
    }

    internal class WriteReservation(
        val byteLength: Int,
        val fragmentCount: Int,
        private val onRelease: () -> Unit,
    ) {
        private val released = AtomicBoolean(false)
        fun release() {
            if (released.compareAndSet(false, true)) onRelease()
        }
    }

    internal fun reserveWrite(raw: ByteArray): WriteReservation? {
        val count = (raw.size + PAYLOAD_BYTES - 1) / PAYLOAD_BYTES
        if (!ready || raw.isEmpty() || raw.size > (1 shl 20)) return null
        if (!options.budget.reserve(options.peer, connOwner, options.use, 0, raw.size, count)) {
            return null
        }
        return WriteReservation(raw.size, count) {
            options.budget.free(options.peer, 0, raw.size, count)
        }
    }

    internal suspend fun writeReserved(raw: ByteArray, reservation: WriteReservation, handoff: () -> Unit) {
        try {
            if (!ready) throw PathChanged()
            writeMutex.withLock {
                writeNow(raw, handoff)
            }
        } finally {
            reservation.release()
        }
    }

    /** Callers pass an immutable sealed ciphertext buffer; write() slices directly without copying raw. */
    suspend fun write(raw: ByteArray, handoff: () -> Unit) {
        val reservation = reserveWrite(raw) ?: throw PathChanged()
        writeReserved(raw, reservation, handoff)
    }

    private suspend fun writeNow(raw: ByteArray, handoff: () -> Unit) {
        val hash = sha256(raw)
        val id = ByteArray(16)
        random.nextBytes(id)
        val count = (raw.size + PAYLOAD_BYTES - 1) / PAYLOAD_BYTES
        for (index in 0 until count) {
            while (valid() && (!ready || data.bufferedAmount() > (64 shl 10))) {
                currentCoroutineContext().ensureActive()
                if (ended) throw PathChanged()
                val res = wake.receiveCatching()
                if (res.isClosed) throw PathChanged()
            }
            currentCoroutineContext().ensureActive()
            if (!ready) throw PathChanged()
            val start = index * PAYLOAD_BYTES
            val end = minOf(raw.size, start + PAYLOAD_BYTES)
            val frame = Fragment.newBuilder()
                .setMessageId(ByteString.copyFrom(id))
                .setIndex(index)
                .setCount(count)
                .setCiphertextLength(raw.size)
                .setCiphertextSha256(ByteString.copyFrom(hash))
                .setPathGeneration(options.generation)
                .setFragment(ByteString.copyFrom(raw, start, end - start))
                .build()
                .toByteArray()
            val maxMsg = pc.maxMessageSize() ?: FRAME_BYTES
            if (frame.size > FRAME_BYTES || (maxMsg > 0 && frame.size > maxMsg)) {
                throw PathChanged()
            }
            if (index == 0) handoff()
            if (!data.send(frame, true)) {
                close("dc_send_failed")
                throw PathChanged()
            }
        }
    }

    private fun hasUnknownFragmentFields(raw: ByteArray): Boolean {
        val input = com.google.protobuf.CodedInputStream.newInstance(raw)
        while (true) {
            val tag = input.readTag()
            if (tag == 0) return false
            val field = com.google.protobuf.WireFormat.getTagFieldNumber(tag)
            val wire = com.google.protobuf.WireFormat.getTagWireType(tag)
            val ok = when (field) {
                1, 5, 7 -> wire == com.google.protobuf.WireFormat.WIRETYPE_LENGTH_DELIMITED
                2, 3, 4, 6 -> wire == com.google.protobuf.WireFormat.WIRETYPE_VARINT
                else -> false
            }
            if (!ok || !input.skipField(tag)) return true
        }
    }

    private fun receive(raw: ByteArray) {
        if (!valid()) return
        if (hasUnknownFragmentFields(raw)) return
        val frame = Fragment.parseFrom(raw)
        if (frame.messageId.size() != 16 ||
            frame.ciphertextSha256.size() != 32 ||
            frame.pathGeneration != options.generation ||
            frame.count <= 0 || frame.count > 128 ||
            frame.index < 0 || frame.index >= frame.count ||
            frame.ciphertextLength <= 0 || frame.ciphertextLength > (1 shl 20) ||
            frame.fragment.isEmpty
        ) return

        val key = frame.messageId.toByteArray().hex()
        val fragBytes = frame.fragment.toByteArray()
        val msgHash = frame.ciphertextSha256.toByteArray()
        var completed: ByteArray? = null
        var mismatch = false

        synchronized(stateLock) {
            if (!valid()) return
            val existing = partial[key]
            if (existing == null) {
                if (fragBytes.size > frame.ciphertextLength) return
                if (frame.count == 1) {
                    if (fragBytes.size != frame.ciphertextLength) return
                    if (!options.budget.reserve(options.peer, connOwner, options.use, 1, fragBytes.size, 1)) return
                    completed = fragBytes
                } else {
                    if (!options.budget.reserve(options.peer, connOwner, options.use, 1, fragBytes.size, 1)) return
                    val part = PartialMessage(
                        count = frame.count,
                        length = frame.ciphertextLength,
                        hash = msgHash,
                        until = options.monotonic() + options.partialTimeoutMs,
                    )
                    part.parts[frame.index] = fragBytes
                    part.bytes = fragBytes.size
                    partial[key] = part
                    schedulePartialExpiryLocked()
                    return
                }
            } else {
                val part = existing
                if (part.count != frame.count || part.length != frame.ciphertextLength || !part.hash.contentEquals(msgHash)) {
                    return
                }
                val old = part.parts[frame.index]
                if (old != null) {
                    if (!old.contentEquals(fragBytes)) mismatch = true
                    return@synchronized
                }
                if (part.bytes + fragBytes.size > part.length) return
                if (!options.budget.reserve(options.peer, connOwner, options.use, 1, fragBytes.size, 1)) return
                part.parts[frame.index] = fragBytes
                part.bytes += fragBytes.size
                if (part.parts.size != part.count) return
                partial.remove(key)
                val totalReserved = part.bytes
                val totalParts = part.parts.size
                if (part.bytes != part.length) {
                    options.budget.free(options.peer, 1, totalReserved, totalParts)
                    return
                }
                val buf = try {
                    val assembled = ByteArray(part.length)
                    var offset = 0
                    for (i in 0 until part.count) {
                        val p = part.parts[i]!!
                        System.arraycopy(p, 0, assembled, offset, p.size)
                        offset += p.size
                    }
                    assembled
                } catch (t: Throwable) {
                    options.budget.free(options.peer, 1, totalReserved, totalParts)
                    throw t
                }
                // Transfer the fragments' already-reserved bytes directly to the assembled message
                // and release only the extra (totalParts - 1) frame slots to avoid a 2x byte spike
                // or a 128+1 frame-count rejection during reassembly.
                if (totalParts > 1) {
                    options.budget.free(options.peer, 1, 0, totalParts - 1)
                }
                completed = buf
            }
        }

        if (mismatch) {
            close("frame_conflict")
            return
        }
        val full = completed ?: return
        val hashValid = try {
            msgHash.contentEquals(sha256(full))
        } catch (e: Exception) {
            options.budget.free(options.peer, 1, full.size, 1)
            throw e
        }
        if (!hashValid || !valid()) {
            options.budget.free(options.peer, 1, full.size, 1)
            return
        }
        val deliverNow = synchronized(stateLock) {
            if (ended) {
                options.budget.free(options.peer, 1, full.size, 1)
                return
            }
            if (confirmed) true
            else {
                waiting.add(full)
                false
            }
        }
        if (deliverNow) deliver(full)
    }

    private fun deliver(raw: ByteArray) {
        options.budget.free(options.peer, 1, raw.size, 1)
        if (valid() && confirmed) options.frame(raw)
    }

    fun close(reason: String = "core_close") {
        val toFreeParts: List<PartialMessage>
        val toFreeWaiting: List<ByteArray>
        val jobToCancel: Job?
        synchronized(stateLock) {
            if (ended) return
            ended = true
            toFreeParts = partial.values.toList()
            partial.clear()
            toFreeWaiting = waiting.toList()
            waiting.clear()
            jobToCancel = expiryJob
            expiryJob = null
        }
        for (part in toFreeParts) options.budget.free(options.peer, 1, part.bytes, part.parts.size)
        for (raw in toFreeWaiting) options.budget.free(options.peer, 1, raw.size, 1)
        incoming.close()
        jobToCancel?.cancel()
        lifetimeJob.cancel()
        cleanup(
            { options.closed(reason) },
            { wake.close() },
            { releaseReservation() },
        )
        // WebRTC PeerConnection.close() can block inside native locks; run on a shared supervised scope
        // so callers and DirectBudget never stall and no unbounded per-close scopes accumulate.
        options.closeScope.launch { runCatching { pc.close() } }
    }

    private fun releaseReservation() {
        if (ended && reservationReleased.compareAndSet(false, true)) {
            options.budget.release(options.peer, options.use, connOwner)
        }
    }

    companion object {
        internal val sharedCloseScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    }
}
