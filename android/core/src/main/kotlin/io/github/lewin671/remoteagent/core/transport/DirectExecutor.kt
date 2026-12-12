package io.github.lewin671.remoteagent.core.transport

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.DirectDcCancelSendEffect
import io.github.lewin671.remoteagent.core.proto.DirectDcMessageReceivedEvent
import io.github.lewin671.remoteagent.core.proto.DirectDcReadStatsEffect
import io.github.lewin671.remoteagent.core.proto.DirectDcSendMessageEffect
import io.github.lewin671.remoteagent.core.proto.DirectDcSendResultEvent
import io.github.lewin671.remoteagent.core.proto.DirectDcStateEvent
import io.github.lewin671.remoteagent.core.proto.DirectDcStatsEvent
import io.github.lewin671.remoteagent.core.proto.DirectPcAddCandidatesEffect
import io.github.lewin671.remoteagent.core.proto.DirectPcCandidatesAddedEvent
import io.github.lewin671.remoteagent.core.proto.DirectPcCloseEffect
import io.github.lewin671.remoteagent.core.proto.DirectPcClosedEvent
import io.github.lewin671.remoteagent.core.proto.DirectPcConfirmEffect
import io.github.lewin671.remoteagent.core.proto.DirectPcCreateEffect
import io.github.lewin671.remoteagent.core.proto.DirectPcCreatedEvent
import io.github.lewin671.remoteagent.core.proto.DirectPcDescribeEffect
import io.github.lewin671.remoteagent.core.proto.DirectPcDescriptionEvent
import io.github.lewin671.remoteagent.core.proto.DirectPcLocalCandidateEvent
import io.github.lewin671.remoteagent.core.proto.DirectPcProbeReceivedEvent
import io.github.lewin671.remoteagent.core.proto.DirectPcRemoteSetEvent
import io.github.lewin671.remoteagent.core.proto.DirectPcSendProbeEffect
import io.github.lewin671.remoteagent.core.proto.DirectPcSetRemoteEffect
import io.github.lewin671.remoteagent.core.proto.DirectPcStateEvent
import io.github.lewin671.remoteagent.core.proto.DirectPcStunErrorEvent
import io.github.lewin671.remoteagent.core.proto.DirectSignalSendEffect
import io.github.lewin671.remoteagent.core.proto.DirectStateKind
import io.github.lewin671.remoteagent.core.proto.Event as CoreEvent
import io.github.lewin671.remoteagent.core.proto.TransportEvent
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.cancel
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicBoolean

internal const val STREAM_SIGNAL_MAX_PAYLOAD_BYTES = 65_536
internal const val STREAM_SIGNAL_MAX_FRAME_BYTES = 65_540

/**
 * Returns true when [raw] is a bounded `ServerFrame` carrying only direct-signaling
 * field 11 (`peer_frame_delivery`) or field 12 (`peer_frame_result`), without re-encoding.
 */
internal fun isDirectSignalServerFrame(raw: ByteArray): Boolean {
    if (raw.isEmpty() || raw.size > STREAM_SIGNAL_MAX_FRAME_BYTES) return false
    val tag = raw[0].toInt() and 0xff
    if (tag != ((11 shl 3) or 2) && tag != ((12 shl 3) or 2)) return false
    var length = 0
    var shift = 0
    val limit = minOf(raw.size, 5)
    for (at in 1 until limit) {
        val v = raw[at].toInt() and 0xff
        length = length or ((v and 0x7f) shl shift)
        if ((v and 0x80) == 0) {
            if (at > 1 && v == 0) return false
            return length <= STREAM_SIGNAL_MAX_PAYLOAD_BYTES && length == raw.size - at - 1
        }
        shift += 7
    }
    return false
}

/**
 * Thin platform I/O executor for Core's direct-path coordinator: owns WebRTC PCs
 * and raw byte send/receive without parsing v1.PeerFrame or v1.Envelope payloads.
 */
internal class DirectExecutor(
    private val emit: (CoreEvent) -> Unit,
    private val factory: RtcFactory? = null,
    private val clock: () -> Long = System::currentTimeMillis,
    private val monotonic: () -> Long = { System.nanoTime() / 1_000_000L },
    private val dispatcher: CoroutineDispatcher = Dispatchers.Default,
    private val bulkReceiveDispatcher: CoroutineDispatcher = CpuLanes.bulk,
    private val directLog: (String) -> Unit = {},
) {
    private class PcEntry(
        val machineId: String,
        val use: Int,
        val createdAtMs: Long,
        @Volatile var confirmed: Boolean = false,
        @Volatile var closedByCore: Boolean = false,
    ) {
        @Volatile var channel: DirectChannel? = null
        val sendQueue = Channel<QueuedSend>(
            capacity = SEND_QUEUE_CAPACITY,
            onUndeliveredElement = { it.reservation.release() },
        )
        @Volatile var sendWorker: Job? = null
        private val jobsLock = Any()
        private val inFlightJobs = LinkedHashSet<Job>()
        private var jobsCancelled = false

        fun closeSendQueue() {
            // cancel(), not close(): it drops buffered sends through onUndeliveredElement so
            // fire-and-forget sends (send_id 0, untracked in activeSends) release their budget.
            sendQueue.cancel()
            sendWorker?.cancel()
        }

        companion object {
            const val SEND_QUEUE_CAPACITY = 256
        }

        fun attachJob(job: Job): Boolean = synchronized(jobsLock) {
            if (jobsCancelled) {
                false
            } else {
                inFlightJobs.add(job)
                true
            }
        }

        fun detachJob(job: Job) = synchronized(jobsLock) {
            inFlightJobs.remove(job)
        }

        fun cancelInFlightJobs() {
            val toCancel = synchronized(jobsLock) {
                jobsCancelled = true
                inFlightJobs.toList().also { inFlightJobs.clear() }
            }
            for (job in toCancel) job.cancel()
        }
    }

    private suspend fun <T> withEntryJob(entry: PcEntry, block: suspend () -> T): T = coroutineScope {
        val child = async { block() }
        if (!entry.attachJob(child)) {
            child.cancel()
            throw PathChanged()
        }
        try {
            child.await()
        } catch (e: CancellationException) {
            if (!currentCoroutineContext().isActive) throw e
            throw PathChanged()
        } finally {
            entry.detachJob(child)
        }
    }

    private class ActiveSend(
        val pcId: Long,
        val sendId: Long,
        val reservation: DirectChannel.WriteReservation,
    ) {
        val lock = Any()
        var handedOff: Boolean = false
        var canceled: Boolean = false
        var settled: Boolean = false
        var job: Job? = null
        @Volatile var emitThread: Thread? = null
        val emitted = java.util.concurrent.CountDownLatch(1)
    }

    private class QueuedSend(
        val raw: ByteArray,
        val send: ActiveSend?,
        val reservation: DirectChannel.WriteReservation,
    )

    private val sendScope = CoroutineScope(SupervisorJob() + dispatcher)
    val budget = DirectBudget()
    private val pcsLock = Any()
    private val pcs = ConcurrentHashMap<Long, PcEntry>()
    private val activeSends = ConcurrentHashMap<Long, ActiveSend>()
    @Volatile private var leg: FrameStream? = null
    private val closed = AtomicBoolean(false)

    private inline fun emitEvent(block: TransportEvent.Builder.() -> Unit) {
        if (!closed.get()) {
            emit(CoreEvent.newBuilder().setTransport(TransportEvent.newBuilder().apply(block)).build())
        }
    }

    private fun useName(use: Int): String = when (use) {
        1 -> "read"
        2 -> "file"
        else -> "use$use"
    }

    private fun stateKindName(kind: DirectStateKind): String = when (kind) {
        DirectStateKind.DIRECT_STATE_KIND_GATHER -> "gather"
        DirectStateKind.DIRECT_STATE_KIND_ICE -> "ice"
        DirectStateKind.DIRECT_STATE_KIND_CONN -> "conn"
        DirectStateKind.DIRECT_STATE_KIND_DTLS -> "dtls"
        DirectStateKind.DIRECT_STATE_KIND_SCTP -> "sctp"
        DirectStateKind.DIRECT_STATE_KIND_DC -> "dc"
        else -> "other"
    }

    private fun elapsedMs(entry: PcEntry): Long = (monotonic() - entry.createdAtMs).coerceAtLeast(0L)

    private fun logEvent(msg: String) {
        runCatching { directLog(msg) }
    }

    fun attachLeg(stream: FrameStream) {
        leg = stream
    }

    fun detachLeg(stream: FrameStream) {
        if (leg === stream) leg = null
    }

    fun detachAll() {
        leg = null
    }

    fun signalSend(eff: DirectSignalSendEffect): Boolean {
        val stream = leg ?: return false
        if (closed.get() || eff.rawPeerFrame.isEmpty) return false
        return try {
            stream.send(eff.rawPeerFrame.toByteArray())
        } catch (_: Exception) {
            false
        }
    }

    fun pcCreate(eff: DirectPcCreateEffect) {
        val rtc = factory
        if (closed.get() || rtc == null) {
            emitEvent {
                setDirectPcCreated(DirectPcCreatedEvent.newBuilder().setPcId(eff.pcId).setOk(false))
            }
            return
        }
        val entry = PcEntry(
            machineId = eff.machineId,
            use = eff.use,
            createdAtMs = monotonic(),
        )
        // Register before constructing DirectChannel so synchronous SDK callbacks never miss the entry.
        val (accepted, prev) = synchronized(pcsLock) {
            if (closed.get()) {
                false to null
            } else {
                true to pcs.put(eff.pcId, entry)
            }
        }
        if (!accepted) {
            emitEvent {
                setDirectPcCreated(DirectPcCreatedEvent.newBuilder().setPcId(eff.pcId).setOk(false))
            }
            return
        }
        prev?.let {
            it.closedByCore = true
            logEvent("pc=${eff.pcId} use=${useName(it.use)} close=core reason=replaced at_ms=${elapsedMs(it)}")
            it.closeSendQueue()
            it.cancelInFlightJobs()
            failActiveSendsForPc(eff.pcId, "pc_replaced")
            runCatching { it.channel?.close("replaced") }
        }
        try {
            val ch = DirectChannel(
                DirectChannelOptions(
                    peer = eff.machineId,
                    roundId = eff.roundId,
                    use = eff.use,
                    generation = eff.generation,
                    budget = budget,
                    valid = { !closed.get() && pcs[eff.pcId] === entry },
                    stun = eff.stunServersList,
                    factory = rtc,
                    candidate = { cand ->
                        if (!closed.get() && pcs[eff.pcId] === entry) {
                            val b = DirectPcLocalCandidateEvent.newBuilder().setPcId(eff.pcId)
                            if (cand == null) b.setEndOfCandidates(true) else b.setCandidate(cand.candidate)
                            emitEvent { setDirectPcLocalCandidate(b) }
                        }
                    },
                    state = { kind: DirectStateKind, value: String ->
                        if (!closed.get() && pcs[eff.pcId] === entry) {
                            if (kind == DirectStateKind.DIRECT_STATE_KIND_ICE || kind == DirectStateKind.DIRECT_STATE_KIND_CONN) {
                                logEvent("pc=${eff.pcId} use=${useName(eff.use)} state=${stateKindName(kind)}:$value at_ms=${elapsedMs(entry)}")
                            }
                            emitEvent {
                                setDirectPcState(
                                    DirectPcStateEvent.newBuilder()
                                        .setPcId(eff.pcId)
                                        .setKind(kind)
                                        .setValue(value),
                                )
                            }
                        }
                    },
                    dcState = { open ->
                        if (!closed.get() && pcs[eff.pcId] === entry) {
                            if (!open) {
                                logEvent("pc=${eff.pcId} use=${useName(eff.use)} dc=closed at_ms=${elapsedMs(entry)}")
                            }
                            emitEvent {
                                setDirectDcState(DirectDcStateEvent.newBuilder().setPcId(eff.pcId).setOpen(open))
                            }
                        }
                    },
                    stunError = { code, address ->
                        if (!closed.get() && pcs[eff.pcId] === entry) {
                            emitEvent {
                                setDirectPcStunError(
                                    DirectPcStunErrorEvent.newBuilder()
                                        .setPcId(eff.pcId)
                                        .setCode(code)
                                        .setAddress(address),
                                )
                            }
                        }
                    },
                    probeReply = { raw ->
                        if (!closed.get() && pcs[eff.pcId] === entry) {
                            emitEvent {
                                setDirectPcProbeReceived(
                                    DirectPcProbeReceivedEvent.newBuilder()
                                        .setPcId(eff.pcId)
                                        .setRaw(ByteString.copyFrom(raw)),
                                )
                            }
                        }
                    },
                    frame = { raw -> handleDcFrame(eff.pcId, entry, raw) },
                    closed = { reason ->
                        synchronized(pcsLock) { pcs.remove(eff.pcId, entry) }
                        entry.closeSendQueue()
                        entry.cancelInFlightJobs()
                        // Flush active writes with exact handedOff state BEFORE emitting DirectPcClosedEvent.
                        failActiveSendsForPc(eff.pcId, reason.ifEmpty { "pc_closed" }, awaitEmitted = !entry.closedByCore)
                        if (!entry.closedByCore) {
                            logEvent("pc=${eff.pcId} use=${useName(eff.use)} close=native reason=$reason at_ms=${elapsedMs(entry)}")
                            emitEvent {
                                setDirectPcClosed(
                                    DirectPcClosedEvent.newBuilder()
                                        .setPcId(eff.pcId)
                                        .setReason(reason),
                                )
                            }
                        }
                    },
                    clock = clock,
                    monotonic = monotonic,
                    dispatcher = dispatcher,
                    receiveDispatcher = if (eff.use == 2) bulkReceiveDispatcher else dispatcher,
                ),
            )
            val stillActive = synchronized(pcsLock) {
                if (!closed.get() && pcs[eff.pcId] === entry) {
                    entry.channel = ch
                    entry.sendWorker = sendScope.launch { processSendQueue(entry, ch) }
                    true
                } else {
                    false
                }
            }
            if (!stillActive) {
                entry.closedByCore = true
                entry.closeSendQueue()
                entry.cancelInFlightJobs()
                runCatching { ch.close("executor_close") }
                emitEvent {
                    setDirectPcCreated(DirectPcCreatedEvent.newBuilder().setPcId(eff.pcId).setOk(false))
                }
                return
            }
            emitEvent {
                setDirectPcCreated(DirectPcCreatedEvent.newBuilder().setPcId(eff.pcId).setOk(true))
            }
        } catch (_: Exception) {
            synchronized(pcsLock) { pcs.remove(eff.pcId, entry) }
            emitEvent {
                setDirectPcCreated(DirectPcCreatedEvent.newBuilder().setPcId(eff.pcId).setOk(false))
            }
        }
    }

    suspend fun pcDescribe(eff: DirectPcDescribeEffect) {
        val entry = pcs[eff.pcId]
        val ch = entry?.channel
        if (entry == null || ch == null) {
            emitEvent {
                setDirectPcDescription(DirectPcDescriptionEvent.newBuilder().setPcId(eff.pcId).setOk(false))
            }
            return
        }
        try {
            val sdp = withEntryJob(entry) { ch.description(eff.offer, eff.iceRestart) }
            emitEvent {
                setDirectPcDescription(
                    DirectPcDescriptionEvent.newBuilder()
                        .setPcId(eff.pcId)
                        .setSdp(ByteString.copyFrom(sdp))
                        .setOk(true),
                )
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            emitEvent {
                setDirectPcDescription(DirectPcDescriptionEvent.newBuilder().setPcId(eff.pcId).setOk(false))
            }
        }
    }

    suspend fun pcSetRemote(eff: DirectPcSetRemoteEffect) {
        val entry = pcs[eff.pcId]
        val ch = entry?.channel
        if (entry == null || ch == null) {
            emitEvent {
                setDirectPcRemoteSet(DirectPcRemoteSetEvent.newBuilder().setPcId(eff.pcId).setOk(false).setError("closed"))
            }
            return
        }
        try {
            withEntryJob(entry) { ch.remote(eff.sdp.toByteArray(), eff.offer) }
            emitEvent {
                setDirectPcRemoteSet(DirectPcRemoteSetEvent.newBuilder().setPcId(eff.pcId).setOk(true))
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            emitEvent {
                setDirectPcRemoteSet(
                    DirectPcRemoteSetEvent.newBuilder()
                        .setPcId(eff.pcId)
                        .setOk(false)
                        .setError(e.javaClass.simpleName),
                )
            }
        }
    }

    suspend fun pcAddCandidates(eff: DirectPcAddCandidatesEffect) {
        val entry = pcs[eff.pcId]
        val ch = entry?.channel
        if (entry == null || ch == null) {
            emitEvent {
                setDirectPcCandidatesAdded(
                    DirectPcCandidatesAddedEvent.newBuilder().setPcId(eff.pcId).setOk(false).setError("closed"),
                )
            }
            return
        }
        try {
            withEntryJob(entry) {
                for (c in eff.candidatesList) {
                    val line = decodeUtf8Strict(c.line.toByteArray())
                    val ufrag = if (c.ufrag.isEmpty) "" else decodeUtf8Strict(c.ufrag.toByteArray())
                    val mid = if (c.mid.isEmpty) "" else decodeUtf8Strict(c.mid.toByteArray())
                    ch.addCandidate(line, mid, c.mlineIndex, ufrag)
                }
                if (eff.endOfCandidates) {
                    ch.endOfCandidates()
                }
            }
            emitEvent {
                setDirectPcCandidatesAdded(DirectPcCandidatesAddedEvent.newBuilder().setPcId(eff.pcId).setOk(true))
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            emitEvent {
                setDirectPcCandidatesAdded(
                    DirectPcCandidatesAddedEvent.newBuilder()
                        .setPcId(eff.pcId)
                        .setOk(false)
                        .setError(e.javaClass.simpleName),
                )
            }
        }
    }

    fun pcConfirm(eff: DirectPcConfirmEffect) {
        val entry = pcs[eff.pcId] ?: return
        if (entry.machineId != eff.machineId || entry.use != eff.use) return
        val ch = entry.channel ?: return
        entry.confirmed = true
        ch.confirm()
    }

    fun pcClose(eff: DirectPcCloseEffect) {
        val entry = synchronized(pcsLock) { pcs.remove(eff.pcId) } ?: return
        entry.closedByCore = true
        val reason = eff.reason.ifEmpty { "core_close" }
        logEvent("pc=${eff.pcId} use=${useName(entry.use)} close=core reason=$reason at_ms=${elapsedMs(entry)}")
        entry.closeSendQueue()
        entry.cancelInFlightJobs()
        failActiveSendsForPc(eff.pcId, reason)
        entry.channel?.close(reason)
    }

    fun pcSendProbe(eff: DirectPcSendProbeEffect) {
        val entry = pcs[eff.pcId] ?: return
        entry.channel?.sendProbe(eff.raw.toByteArray())
    }

    suspend fun dcReadStats(eff: DirectDcReadStatsEffect) {
        val entry = pcs[eff.pcId]
        val ch = entry?.channel
        if (entry == null || ch == null) {
            emitEvent {
                setDirectDcStats(DirectDcStatsEvent.newBuilder().setPcId(eff.pcId).setFailed(true))
            }
            return
        }
        try {
            val report = withEntryJob(entry) { ch.readStats() }
            emitEvent {
                setDirectDcStats(DirectDcStatsEvent.newBuilder().setPcId(eff.pcId).setReport(report))
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            emitEvent {
                setDirectDcStats(DirectDcStatsEvent.newBuilder().setPcId(eff.pcId).setFailed(true))
            }
        }
    }

    private suspend fun processSendQueue(entry: PcEntry, ch: DirectChannel) {
        for (item in entry.sendQueue) {
            val send = item.send
            if (send == null) {
                try {
                    ch.writeReserved(item.raw, item.reservation) {}
                } catch (e: CancellationException) {
                    item.reservation.release()
                    throw e
                } catch (_: Exception) {
                    item.reservation.release()
                }
                continue
            }
            val alreadyDone = synchronized(send.lock) { send.canceled || send.settled }
            if (alreadyDone) {
                item.reservation.release()
                continue
            }
            val job = sendScope.launch(start = CoroutineStart.LAZY) {
                try {
                    ch.writeReserved(item.raw, item.reservation) {
                        synchronized(send.lock) {
                            if (send.canceled || send.settled) throw CancellationException("canceled")
                            send.handedOff = true
                        }
                    }
                    settleSend(send, ok = true, error = "")
                } catch (e: CancellationException) {
                    item.reservation.release()
                    settleSend(send, ok = false, error = "canceled")
                    throw e
                } catch (_: Exception) {
                    item.reservation.release()
                    val err = synchronized(send.lock) { if (send.canceled) "canceled" else "write_failed" }
                    settleSend(send, ok = false, error = err)
                }
            }
            val shouldStart = synchronized(send.lock) {
                send.job = job
                !send.canceled && !send.settled
            }
            if (shouldStart) {
                job.start()
                job.join()
            } else {
                item.reservation.release()
                job.cancel()
            }
        }
    }

    fun dcSendMessage(eff: DirectDcSendMessageEffect) {
        val entry = pcs[eff.pcId]
        val ch = entry?.channel
        if (closed.get() || entry == null || ch == null || !entry.confirmed || !ch.ready) {
            emitSendResult(eff.pcId, eff.sendId, ok = false, handedOff = false, error = "not_ready")
            return
        }
        val raw = eff.payload.toByteArray()
        val reservation = ch.reserveWrite(raw)
        if (reservation == null) {
            emitSendResult(eff.pcId, eff.sendId, ok = false, handedOff = false, error = "not_ready")
            return
        }
        if (eff.sendId == 0L) {
            if (entry.sendQueue.trySend(QueuedSend(raw, null, reservation)).isFailure) {
                reservation.release()
            }
            return
        }
        val send = ActiveSend(eff.pcId, eff.sendId, reservation)
        activeSends[eff.sendId] = send
        if (closed.get() || pcs[eff.pcId] !== entry) {
            reservation.release()
            settleSend(send, ok = false, error = "not_ready")
            return
        }
        if (entry.sendQueue.trySend(QueuedSend(raw, send, reservation)).isFailure) {
            reservation.release()
            settleSend(send, ok = false, error = "not_ready")
        }
    }

    fun dcCancelSend(eff: DirectDcCancelSendEffect) {
        val send = activeSends[eff.sendId] ?: return
        if (send.pcId == eff.pcId) cancelSend(send, error = "canceled", onlyBeforeHandoff = true)
    }

    private fun cancelSend(send: ActiveSend, error: String, onlyBeforeHandoff: Boolean, awaitEmitted: Boolean = false) {
        val jobToCancel: Job?
        val shouldEmit: Boolean
        val handedOff: Boolean
        val alreadySettled: Boolean
        synchronized(send.lock) {
            send.canceled = true
            alreadySettled = send.settled
            val canSettle = !send.settled && (!onlyBeforeHandoff || !send.handedOff)
            jobToCancel = if (!onlyBeforeHandoff || !send.handedOff) send.job else null
            if (canSettle) {
                send.settled = true
                shouldEmit = true
                handedOff = send.handedOff
            } else {
                shouldEmit = false
                handedOff = false
            }
        }
        jobToCancel?.cancel()
        if (shouldEmit) {
            send.emitThread = Thread.currentThread()
            try {
                if (!handedOff) send.reservation.release()
                emitSendResult(send.pcId, send.sendId, ok = false, handedOff = handedOff, error = error)
            } finally {
                send.emitThread = null
                activeSends.remove(send.sendId, send)
                send.emitted.countDown()
            }
        } else if (awaitEmitted && alreadySettled && send.emitThread !== Thread.currentThread()) {
            try {
                send.emitted.await()
            } catch (_: InterruptedException) {
                Thread.currentThread().interrupt()
            }
        }
    }

    private fun emitSendResult(pcId: Long, sendId: Long, ok: Boolean, handedOff: Boolean, error: String) {
        if (sendId > 0L) {
            emitEvent {
                setDirectDcSendResult(
                    DirectDcSendResultEvent.newBuilder()
                        .setPcId(pcId)
                        .setSendId(sendId)
                        .setOk(ok)
                        .setHandedOff(handedOff)
                        .setError(error),
                )
            }
        }
    }

    private fun settleSend(send: ActiveSend, ok: Boolean, error: String) {
        var handedOff = false
        val shouldEmit = synchronized(send.lock) {
            if (send.settled) {
                false
            } else {
                send.settled = true
                handedOff = send.handedOff
                true
            }
        }
        if (shouldEmit) {
            send.emitThread = Thread.currentThread()
            try {
                emitSendResult(send.pcId, send.sendId, ok = ok, handedOff = handedOff, error = error)
            } finally {
                send.emitThread = null
                activeSends.remove(send.sendId, send)
                send.emitted.countDown()
            }
        }
    }

    private fun failActiveSendsForPc(pcId: Long, error: String, awaitEmitted: Boolean = false) {
        for (send in activeSends.values) {
            if (send.pcId == pcId) cancelSend(send, error = error, onlyBeforeHandoff = false, awaitEmitted = awaitEmitted)
        }
    }

    private fun handleDcFrame(pcId: Long, entry: PcEntry, raw: ByteArray) {
        if (closed.get() || pcs[pcId] !== entry) return
        emitEvent {
            setDirectDcMessageReceived(
                DirectDcMessageReceivedEvent.newBuilder()
                    .setPcId(pcId)
                    .setRawEnvelope(ByteString.copyFrom(raw)),
            )
        }
    }

    fun close() {
        val entriesToClose = synchronized(pcsLock) {
            if (!closed.compareAndSet(false, true)) return
            pcs.entries.map { (k, v) -> k to v }.also { pcs.clear() }
        }
        leg = null
        val sendsIter = activeSends.values.iterator()
        while (sendsIter.hasNext()) {
            val send = sendsIter.next()
            sendsIter.remove()
            val job: Job?
            val tookOver: Boolean
            synchronized(send.lock) {
                send.canceled = true
                tookOver = !send.settled
                send.settled = true
                job = send.job
            }
            job?.cancel()
            if (tookOver) send.emitted.countDown()
        }
        sendScope.cancel()
        for ((pcId, entry) in entriesToClose) {
            entry.closedByCore = true
            logEvent("pc=$pcId use=${useName(entry.use)} close=core reason=executor_close at_ms=${elapsedMs(entry)}")
            entry.closeSendQueue()
            entry.cancelInFlightJobs()
            runCatching { entry.channel?.close("executor_close") }
        }
    }
}
