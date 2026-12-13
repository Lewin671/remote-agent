package io.github.lewin671.remoteagent.core.transport

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.DirectCandFamily
import io.github.lewin671.remoteagent.core.proto.DirectCandType
import io.github.lewin671.remoteagent.core.proto.DirectDcCancelSendEffect
import io.github.lewin671.remoteagent.core.proto.DirectDcReadStatsEffect
import io.github.lewin671.remoteagent.core.proto.DirectDcSendMessageEffect
import io.github.lewin671.remoteagent.core.proto.DirectPcAddCandidatesEffect
import io.github.lewin671.remoteagent.core.proto.DirectPcCloseEffect
import io.github.lewin671.remoteagent.core.proto.DirectPcConfirmEffect
import io.github.lewin671.remoteagent.core.proto.DirectPcCreateEffect
import io.github.lewin671.remoteagent.core.proto.DirectPcDescribeEffect
import io.github.lewin671.remoteagent.core.proto.DirectPcSetRemoteEffect
import io.github.lewin671.remoteagent.core.proto.DirectSignalSendEffect
import io.github.lewin671.remoteagent.core.proto.DirectIceCandidate
import io.github.lewin671.remoteagent.core.proto.DirectStatsPair
import io.github.lewin671.remoteagent.core.proto.DirectStatsReport
import io.github.lewin671.remoteagent.core.proto.TransportEvent
import io.github.lewin671.remoteagent.proto.Fragment
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeoutOrNull
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.nio.charset.StandardCharsets
import java.util.concurrent.CopyOnWriteArrayList

class DirectExecutorTest {
    @get:org.junit.Rule val hangGuard = io.github.lewin671.remoteagent.core.hangGuard()
    private class StubDataChannel(private val listener: RtcDataChannelListener) : RtcDataChannel {
        @Volatile var chState = RtcChannelState.CONNECTING
        @Volatile var buffered: Long = 0L
        @Volatile var failNextSend: Boolean = false
        @Volatile var onBufferedAmountChecked: (() -> Unit)? = null
        val sent = CopyOnWriteArrayList<ByteArray>()
        private val sentSignals = kotlinx.coroutines.channels.Channel<Int>(kotlinx.coroutines.channels.Channel.UNLIMITED)
        @Volatile var closed = false

        override fun state(): RtcChannelState = chState
        override fun bufferedAmount(): Long {
            onBufferedAmountChecked?.invoke()
            return buffered
        }
        override fun send(data: ByteArray, binary: Boolean): Boolean {
            if (closed || chState != RtcChannelState.OPEN) return false
            if (failNextSend) {
                failNextSend = false
                return false
            }
            sent.add(data.copyOf())
            sentSignals.trySend(sent.size)
            return true
        }

        fun notifyBufferedAmountLow(previousAmount: Long) {
            listener.onBufferedAmountChange(previousAmount)
        }

        suspend fun awaitSentCount(expected: Int) {
            while (sent.size < expected) {
                sentSignals.receive()
            }
        }

        override fun close() {
            closed = true
            chState = RtcChannelState.CLOSED
        }

        fun open() {
            chState = RtcChannelState.OPEN
            listener.onStateChange()
        }

        fun deliver(bytes: ByteArray) = listener.onMessage(bytes)
    }

    private class StubPeerConnection(
        private val listener: RtcPeerListener,
        private val report: DirectStatsReport,
        emitSyncOnCreate: Boolean = false,
        private val hangDescribeAndStats: Boolean = false,
        private val failReadStats: Boolean = false,
        private val onDescribeEntered: CompletableDeferred<Unit>? = null,
        private val onReadStatsEntered: CompletableDeferred<Unit>? = null,
    ) : RtcPeerConnection {
        val channels = LinkedHashMap<Int, StubDataChannel>()
        @Volatile var closed = false
        val closedDeferred = CompletableDeferred<Unit>()
        val endOfCandidatesCalls = java.util.concurrent.atomic.AtomicInteger(0)

        init {
            if (emitSyncOnCreate) {
                listener.onConnectionStateChange(RtcPeerState.CONNECTING)
                listener.onIceCandidate(RtcIceCandidate("candidate:0 1 udp 1 192.0.2.1 9999 typ host", "0", 0))
            }
        }

        override fun createDataChannel(
            label: String,
            id: Int,
            ordered: Boolean,
            maxRetransmits: Int?,
            listener: RtcDataChannelListener,
        ): RtcDataChannel = StubDataChannel(listener).also { channels[id] = it }

        override suspend fun createOffer(iceRestart: Boolean): String {
            onDescribeEntered?.complete(Unit)
            if (hangDescribeAndStats) kotlinx.coroutines.awaitCancellation()
            return "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\na=fingerprint:sha-256 00\r\nm=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\n"
        }

        override suspend fun createAnswer(): String = createOffer(false)
        override suspend fun setLocalDescription(offer: Boolean, sdp: String) {}
        override suspend fun setRemoteDescription(offer: Boolean, sdp: String) {}
        override suspend fun addIceCandidate(candidate: String, sdpMid: String, sdpMLineIndex: Int, usernameFragment: String) {}
        override suspend fun endOfCandidates() {
            endOfCandidatesCalls.incrementAndGet()
        }
        override suspend fun readStats(): DirectStatsReport {
            onReadStatsEntered?.complete(Unit)
            if (hangDescribeAndStats) kotlinx.coroutines.awaitCancellation()
            if (failReadStats) throw IllegalStateException("stats boom")
            return report
        }
        override fun close() {
            closed = true
            channels.values.forEach { it.close() }
            closedDeferred.complete(Unit)
        }
    }

    @Test
    fun pcLifecycleSignalSendBytePipeAndCloseWorkEndToEnd() = runBlocking {
        val events = CopyOnWriteArrayList<TransportEvent>()
        val eventSignals = kotlinx.coroutines.channels.Channel<TransportEvent>(kotlinx.coroutines.channels.Channel.UNLIMITED)
        val report = DirectStatsReport.newBuilder()
            .setDcState("open")
            .addPairs(
                DirectStatsPair.newBuilder()
                    .setLocalFamily(DirectCandFamily.DIRECT_CAND_FAMILY_V6)
                    .setLocalType(DirectCandType.DIRECT_CAND_TYPE_HOST)
                    .setRemoteType(DirectCandType.DIRECT_CAND_TYPE_SRFLX)
                    .setNominated(true),
            )
            .build()
        var pc: StubPeerConnection? = null

        val executor = DirectExecutor(
            emit = {
                events.add(it.transport)
                eventSignals.trySend(it.transport)
            },
            factory = RtcFactory { _, l -> StubPeerConnection(l, report, emitSyncOnCreate = true).also { pc = it } },
        )

        // 0. signalSend forwards rawPeerFrame verbatim and rejects empty / missing leg
        val signalSent = CopyOnWriteArrayList<ByteArray>()
        val fakeStream = object : FrameStream {
            override fun send(frame: ByteArray): Boolean {
                signalSent.add(frame.copyOf())
                return true
            }
            override fun close(): Boolean = true
            override fun cancel() {}
        }
        val rawPeerFrame = byteArrayOf(0x0a, 0x03, 0x11, 0x22, 0x33)
        assertFalse(executor.signalSend(DirectSignalSendEffect.newBuilder().setRawPeerFrame(ByteString.copyFrom(rawPeerFrame)).build()))
        executor.attachLeg(fakeStream)
        assertFalse(executor.signalSend(DirectSignalSendEffect.getDefaultInstance()))
        assertTrue(executor.signalSend(DirectSignalSendEffect.newBuilder().setRawPeerFrame(ByteString.copyFrom(rawPeerFrame)).build()))
        assertEquals(1, signalSent.size)
        assertArrayEquals(rawPeerFrame, signalSent[0])

        // 1. Synchronous callbacks during factory.create() must not lose pcId events before DirectPcCreatedEvent
        executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(10L).setMachineId("m-1").setRoundId(100L).setUse(1).setGeneration(5L).build())
        assertTrue(events.any { it.hasDirectPcState() && it.directPcState.pcId == 10L })
        assertTrue(events.any { it.hasDirectPcLocalCandidate() && it.directPcLocalCandidate.pcId == 10L })
        assertTrue(events.any { it.hasDirectPcCreated() && it.directPcCreated.pcId == 10L && it.directPcCreated.ok })

        // 2. Describe / SetRemote / AddCandidates / Confirm / DcReadStats
        executor.pcDescribe(DirectPcDescribeEffect.newBuilder().setPcId(10L).setOffer(true).build())
        assertTrue(events.last().directPcDescription.ok)

        val validRemoteSdp = "v=0\r\na=fingerprint:sha-256 00\r\nm=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\n"
            .toByteArray(StandardCharsets.UTF_8)
        executor.pcSetRemote(DirectPcSetRemoteEffect.newBuilder().setPcId(10L).setOffer(false).setSdp(ByteString.copyFrom(validRemoteSdp)).build())
        assertTrue(events.last().directPcRemoteSet.ok)

        executor.pcAddCandidates(
            DirectPcAddCandidatesEffect.newBuilder()
                .setPcId(10L)
                .addCandidates(DirectIceCandidate.newBuilder().setLine(ByteString.copyFromUtf8("cand")).setMid(ByteString.copyFromUtf8("0")))
                .build(),
        )
        assertTrue(events.last().directPcCandidatesAdded.ok)

        // Before confirm, dcSendMessage immediately reports not_ready with handedOff=false.
        executor.dcSendMessage(
            DirectDcSendMessageEffect.newBuilder()
                .setPcId(10L)
                .setSendId(1L)
                .setPayload(ByteString.copyFrom(byteArrayOf(1, 2, 3)))
                .build(),
        )
        val notReady = events.last().directDcSendResult
        assertEquals(1L, notReady.sendId)
        assertFalse(notReady.ok)
        assertFalse(notReady.handedOff)
        assertEquals("not_ready", notReady.error)

        pc!!.channels.getValue(0).open()
        executor.pcConfirm(DirectPcConfirmEffect.newBuilder().setPcId(10L).setMachineId("m-1").setUse(1).build())

        executor.dcReadStats(DirectDcReadStatsEffect.newBuilder().setPcId(10L).build())
        val statsEv = events.last().directDcStats
        assertEquals(10L, statsEv.pcId)
        assertEquals(DirectCandFamily.DIRECT_CAND_FAMILY_V6, statsEv.report.pairsList[0].localFamily)

        // 3. dcSendMessage transmits raw payload & emits DirectDcSendResultEvent(ok=true, handedOff=true)
        val reqBytes = byteArrayOf(0xde.toByte(), 0xad.toByte(), 0xbe.toByte(), 0xef.toByte())
        executor.dcSendMessage(
            DirectDcSendMessageEffect.newBuilder()
                .setPcId(10L)
                .setSendId(2L)
                .setPayload(ByteString.copyFrom(reqBytes))
                .build(),
        )
        val dataCh = pc!!.channels.getValue(0)
        dataCh.awaitSentCount(1)
        val sendOk = run {
            while (true) {
                val ev = eventSignals.receive()
                if (ev.hasDirectDcSendResult() && ev.directDcSendResult.sendId == 2L) return@run ev.directDcSendResult
            }
            @Suppress("UNREACHABLE_CODE")
            error("unreachable")
        }
        assertTrue(sendOk.ok)
        assertTrue(sendOk.handedOff)

        // 4. Inbound DC frame is emitted verbatim as DirectDcMessageReceivedEvent without parsing Envelope/Header
        val rawInbound = byteArrayOf(0xca.toByte(), 0xfe.toByte(), 0xba.toByte(), 0xbe.toByte())
        val inFrag = Fragment.newBuilder()
            .setMessageId(ByteString.copyFrom(ByteArray(16) { 1 }))
            .setIndex(0)
            .setCount(1)
            .setCiphertextLength(rawInbound.size)
            .setCiphertextSha256(ByteString.copyFrom(sha256Bytes(rawInbound)))
            .setPathGeneration(5L)
            .setFragment(ByteString.copyFrom(rawInbound))
            .build()
        dataCh.deliver(inFrag.toByteArray())
        val receivedEv = run {
            while (true) {
                val ev = eventSignals.receive()
                if (ev.hasDirectDcMessageReceived()) return@run ev.directDcMessageReceived
            }
            @Suppress("UNREACHABLE_CODE")
            error("unreachable")
        }
        assertEquals(10L, receivedEv.pcId)
        assertArrayEquals(rawInbound, receivedEv.rawEnvelope.toByteArray())

        // 5. pcClose closes PC without emitting unexpected DirectPcClosedEvent
        val countBeforeClose = events.size
        executor.pcClose(DirectPcCloseEffect.newBuilder().setPcId(10L).setReason("done").build())
        pc!!.closedDeferred.await()
        assertTrue(pc!!.closed)
        assertFalse(events.drop(countBeforeClose).any { it.hasDirectPcClosed() })

        executor.close()
    }

    @Test
    fun replacedPcLateCallbacksAreIgnored() = runBlocking {
        val events = CopyOnWriteArrayList<TransportEvent>()
        val createdPcs = ArrayList<Pair<StubPeerConnection, RtcPeerListener>>()
        val executor = DirectExecutor(
            emit = { events.add(it.transport) },
            factory = RtcFactory { _, l ->
                StubPeerConnection(l, DirectStatsReport.getDefaultInstance()).also { createdPcs.add(it to l) }
            },
        )
        try {
            executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(10L).setMachineId("m-1").setRoundId(100L).setUse(0).setGeneration(1L).build())
            executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(10L).setMachineId("m-1").setRoundId(101L).setUse(0).setGeneration(2L).build())
            assertEquals(2, createdPcs.size)
            val (pc1, listener1) = createdPcs[0]
            val beforeLate = events.size

            // Fire late callbacks on replaced pc1 -> zero events should be emitted.
            listener1.onIceCandidate(RtcIceCandidate("candidate:9 1 udp 1 192.0.2.9 9999 typ host", "0", 0))
            listener1.onConnectionStateChange(RtcPeerState.FAILED)
            pc1.channels.getValue(0).close()
            pc1.channels.getValue(0).open()
            kotlinx.coroutines.yield()
            assertEquals(beforeLate, events.size)

            // Replacement pc2 still handles describe normally.
            executor.pcDescribe(DirectPcDescribeEffect.newBuilder().setPcId(10L).setOffer(true).build())
            assertTrue(events.drop(beforeLate).any { it.hasDirectPcDescription() && it.directPcDescription.pcId == 10L && it.directPcDescription.ok })
        } finally {
            executor.close()
        }
    }

    @Test
    fun remoteStartPrewarmsRtcFactoryOffCallerThread() = runBlocking {
        val callerThread = Thread.currentThread()
        val prewarmedOn = CompletableDeferred<Thread>()
        val account = io.github.lewin671.remoteagent.core.Account(
            server = "https://example.com",
            deviceId = "0123456789abcdef0123456789abcdef",
        )
        val remote = io.github.lewin671.remoteagent.core.Remote(
            account = account,
            http = okhttp3.OkHttpClient(),
            rtcFactory = object : RtcFactory {
                override fun create(stunUrls: List<String>, listener: RtcPeerListener): RtcPeerConnection =
                    error("unused")

                override fun prewarm() {
                    prewarmedOn.complete(Thread.currentThread())
                }
            },
        )
        try {
            remote.start()
            val workerThread = prewarmedOn.await()
            assertTrue(workerThread !== callerThread)
        } finally {
            remote.close()
        }
    }

    private fun sha256Bytes(data: ByteArray): ByteArray =
        java.security.MessageDigest.getInstance("SHA-256").digest(data)

    @Test
    fun pcCloseCancelsInFlightDescribeAndReadStatsAndEmitsStatsEvent() = runBlocking {
        val events = CopyOnWriteArrayList<TransportEvent>()
        val describeEntered = CompletableDeferred<Unit>()
        val statsEntered = CompletableDeferred<Unit>()
        val executor = DirectExecutor(
            emit = { events.add(it.transport) },
            factory = RtcFactory { _, l ->
                StubPeerConnection(
                    l,
                    DirectStatsReport.getDefaultInstance(),
                    hangDescribeAndStats = true,
                    onDescribeEntered = describeEntered,
                    onReadStatsEntered = statsEntered,
                )
            },
        )
        try {
            executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(10L).setMachineId("m-1").setRoundId(100L).setUse(1).setGeneration(1L).build())
            val descJob = async(kotlinx.coroutines.Dispatchers.Default) {
                executor.pcDescribe(DirectPcDescribeEffect.newBuilder().setPcId(10L).setOffer(true).build())
            }
            val statsJob = async(kotlinx.coroutines.Dispatchers.Default) {
                executor.dcReadStats(DirectDcReadStatsEffect.newBuilder().setPcId(10L).build())
            }
            describeEntered.await()
            statsEntered.await()
            executor.pcClose(DirectPcCloseEffect.newBuilder().setPcId(10L).setReason("closed").build())
            descJob.await()
            statsJob.await()
            assertTrue(
                "expected failed DirectDcStatsEvent after pcClose",
                events.any { it.hasDirectDcStats() && it.directDcStats.pcId == 10L && it.directDcStats.failed },
            )
        } finally {
            executor.close()
        }
    }

    @Test
    fun pcAddCandidatesForwardsEndOfCandidates() = runBlocking {
        val events = CopyOnWriteArrayList<TransportEvent>()
        var pc: StubPeerConnection? = null
        val executor = DirectExecutor(
            emit = { events.add(it.transport) },
            factory = RtcFactory { _, l -> StubPeerConnection(l, DirectStatsReport.getDefaultInstance()).also { pc = it } },
        )
        try {
            executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(10L).setMachineId("m-1").setRoundId(100L).setUse(1).setGeneration(1L).build())
            executor.pcAddCandidates(
                DirectPcAddCandidatesEffect.newBuilder()
                    .setPcId(10L)
                    .setEndOfCandidates(true)
                    .build(),
            )
            assertEquals(1, pc!!.endOfCandidatesCalls.get())
            assertTrue(events.last().directPcCandidatesAdded.ok)
        } finally {
            executor.close()
        }
    }

    @Test
    fun remoteOrdersDirectConfirmAndSendProbeBehindPcCreateOnDirectDispatcher() = runBlocking {
        val inCreate = java.util.concurrent.CountDownLatch(1)
        val releaseCreate = java.util.concurrent.CountDownLatch(1)
        var pc: StubPeerConnection? = null
        val account = io.github.lewin671.remoteagent.core.Account(
            server = "https://example.com",
            deviceId = "0123456789abcdef0123456789abcdef",
        )
        val probeSentThread = CompletableDeferred<Thread>()
        val callerThread = Thread.currentThread()
        val remote = io.github.lewin671.remoteagent.core.Remote(
            account = account,
            http = okhttp3.OkHttpClient(),
            rtcFactory = RtcFactory { _, l ->
                inCreate.countDown()
                releaseCreate.await()
                object : RtcPeerConnection {
                    val stub = StubPeerConnection(l, DirectStatsReport.getDefaultInstance()).also { pc = it }
                    override fun createDataChannel(label: String, id: Int, ordered: Boolean, maxRetransmits: Int?, listener: RtcDataChannelListener): RtcDataChannel {
                        val base = stub.createDataChannel(label, id, ordered, maxRetransmits, listener) as StubDataChannel
                        return object : RtcDataChannel by base {
                            override fun send(data: ByteArray, binary: Boolean): Boolean {
                                val ok = base.send(data, binary)
                                if (id == 1) probeSentThread.complete(Thread.currentThread())
                                return ok
                            }
                        }.also {
                            base.chState = RtcChannelState.OPEN
                        }
                    }
                    override suspend fun createOffer(iceRestart: Boolean) = stub.createOffer(iceRestart)
                    override suspend fun createAnswer() = stub.createAnswer()
                    override suspend fun setLocalDescription(offer: Boolean, sdp: String) = stub.setLocalDescription(offer, sdp)
                    override suspend fun setRemoteDescription(offer: Boolean, sdp: String) = stub.setRemoteDescription(offer, sdp)
                    override suspend fun addIceCandidate(candidate: String, sdpMid: String, sdpMLineIndex: Int, usernameFragment: String) =
                        stub.addIceCandidate(candidate, sdpMid, sdpMLineIndex, usernameFragment)
                    override suspend fun readStats() = stub.readStats()
                    override fun close() = stub.close()
                }
            },
        )
        try {
            remote.coreHost.onDirectPcCreate(
                DirectPcCreateEffect.newBuilder().setPcId(77L).setMachineId("m-1").setRoundId(1L).setUse(1).setGeneration(1L).build(),
            )
            inCreate.await()
            // Queue confirm and sendProbe while pcCreate is still running on directDispatcher.
            remote.coreHost.onDirectPcConfirm(
                DirectPcConfirmEffect.newBuilder().setPcId(77L).setMachineId("m-1").setUse(1).build(),
            )
            remote.coreHost.onDirectPcSendProbe(
                io.github.lewin671.remoteagent.core.proto.DirectPcSendProbeEffect.newBuilder()
                    .setPcId(77L)
                    .setRaw(ByteString.copyFrom(ByteArray(17)))
                    .build(),
            )
            releaseCreate.countDown()
            val sentThread = probeSentThread.await()
            assertTrue("sendProbe must run off caller thread on directDispatcher", sentThread !== callerThread)
            assertEquals(1, pc!!.channels.getValue(1).sent.size)
        } finally {
            releaseCreate.countDown()
            remote.close()
        }
    }

    @Test
    fun directExecutorLogsStateAndCloseReasonsWithoutAddressesAndForwardsReasonToCore() = runBlocking {
        val events = CopyOnWriteArrayList<TransportEvent>()
        val logs = CopyOnWriteArrayList<String>()
        var nowMs = 1_000L
        val listeners = ArrayList<Pair<StubPeerConnection, RtcPeerListener>>()
        val executor = DirectExecutor(
            emit = { events.add(it.transport) },
            factory = RtcFactory { _, l ->
                StubPeerConnection(l, DirectStatsReport.getDefaultInstance()).also { listeners.add(it to l) }
            },
            monotonic = { nowMs },
            directLog = { msg -> logs.add(msg) },
        )
        try {
            executor.pcCreate(
                DirectPcCreateEffect.newBuilder().setPcId(21L).setMachineId("m-1").setRoundId(10L).setUse(1).setGeneration(1L).build(),
            )
            val (_, l1) = listeners[0]
            nowMs = 1_450L
            l1.onIceConnectionStateChange("checking")
            nowMs = 1_900L
            l1.onConnectionStateChange(RtcPeerState.CONNECTED)
            nowMs = 5_100L
            l1.onConnectionStateChange(RtcPeerState.DISCONNECTED)
            l1.onConnectionStateChange(RtcPeerState.FAILED)
            assertFalse("failed/disconnected must not emit DirectPcClosedEvent", events.any { it.hasDirectPcClosed() })
            assertTrue(logs.any { it == "pc=21 use=read state=conn:disconnected at_ms=4100" })
            assertTrue(logs.any { it == "pc=21 use=read state=conn:failed at_ms=4100" })

            nowMs = 5_200L
            l1.onConnectionStateChange(RtcPeerState.CLOSED)

            val closedEv = events.last { it.hasDirectPcClosed() }.directPcClosed
            assertEquals(21L, closedEv.pcId)
            assertEquals("pc_closed", closedEv.reason)

            assertTrue(logs.any { it == "pc=21 use=read state=ice:checking at_ms=450" })
            assertTrue(logs.any { it == "pc=21 use=read state=conn:connected at_ms=900" })
            assertTrue(logs.any { it == "pc=21 use=read close=native reason=pc_closed at_ms=4200" })

            // Core-initiated close logs close=core with Core's reason word.
            nowMs = 6_000L
            executor.pcCreate(
                DirectPcCreateEffect.newBuilder().setPcId(22L).setMachineId("m-1").setRoundId(11L).setUse(2).setGeneration(1L).build(),
            )
            nowMs = 9_200L
            executor.pcClose(DirectPcCloseEffect.newBuilder().setPcId(22L).setReason("probe_timeout").build())
            assertTrue(logs.any { it == "pc=22 use=file close=core reason=probe_timeout at_ms=3200" })

            // Privacy guard: logs must never contain IPs, ports, or SDP tokens.
            for (line in logs) {
                assertFalse("log leaked address/sdp: $line", line.contains("192.") || line.contains("candidate:") || line.contains("v=0"))
            }
        } finally {
            executor.close()
        }
    }

    @Test
    fun dcReadStatsReportsFailedWhenPcMissingOrReadStatsThrows() = runBlocking {
        val events = CopyOnWriteArrayList<TransportEvent>()
        val executor = DirectExecutor(
            emit = { events.add(it.transport) },
            factory = RtcFactory { _, l ->
                StubPeerConnection(l, DirectStatsReport.getDefaultInstance(), failReadStats = true)
            },
        )
        try {
            // Missing PC -> failed = true
            executor.dcReadStats(DirectDcReadStatsEffect.newBuilder().setPcId(99L).build())
            val missingEv = events.last().directDcStats
            assertEquals(99L, missingEv.pcId)
            assertTrue(missingEv.failed)

            // Existing PC whose readStats() throws -> failed = true
            executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(100L).setMachineId("m-1").setRoundId(1L).setUse(1).setGeneration(1L).build())
            executor.dcReadStats(DirectDcReadStatsEffect.newBuilder().setPcId(100L).build())
            val errEv = events.last().directDcStats
            assertEquals(100L, errEv.pcId)
            assertTrue(errEv.failed)
        } finally {
            executor.close()
        }
    }

    @Test
    fun dcCancelSendAbortsQueuedWriteBeforeHandoffAndSendsZeroBytes() = runBlocking {
        val events = CopyOnWriteArrayList<TransportEvent>()
        var pc: StubPeerConnection? = null
        val executor = DirectExecutor(
            emit = { events.add(it.transport) },
            factory = RtcFactory { _, l -> StubPeerConnection(l, DirectStatsReport.getDefaultInstance()).also { pc = it } },
        )
        try {
            executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(61L).setMachineId("m-1").setRoundId(1L).setUse(1).setGeneration(1L).build())
            val dataCh = pc!!.channels.getValue(0)
            dataCh.open()
            executor.pcConfirm(DirectPcConfirmEffect.newBuilder().setPcId(61L).setMachineId("m-1").setUse(1).build())
            val backpressureEntered = CompletableDeferred<Unit>()
            dataCh.onBufferedAmountChecked = { backpressureEntered.complete(Unit) }
            dataCh.buffered = (64 shl 10) + 1024L
            events.clear()

            executor.dcSendMessage(
                DirectDcSendMessageEffect.newBuilder()
                    .setPcId(61L)
                    .setSendId(77L)
                    .setPayload(ByteString.copyFrom(byteArrayOf(1, 2, 3, 4)))
                    .build(),
            )
            backpressureEntered.await()
            assertEquals(0, dataCh.sent.size)

            executor.dcCancelSend(DirectDcCancelSendEffect.newBuilder().setPcId(61L).setSendId(77L).build())
            val res = events.firstOrNull { it.hasDirectDcSendResult() && it.directDcSendResult.sendId == 77L }?.directDcSendResult
            assertTrue("expected immediate DirectDcSendResultEvent on cancel before handoff", res != null)
            assertFalse(res!!.ok)
            assertFalse(res.handedOff)
            assertEquals("canceled", res.error)

            // Even after buffer drains, canceled send must never transmit bytes on DC.
            dataCh.buffered = 0L
            dataCh.notifyBufferedAmountLow((64 shl 10) + 1024L)
            // Send a second message to prove the channel is unblocked and only the second message is transmitted.
            executor.dcSendMessage(
                DirectDcSendMessageEffect.newBuilder()
                    .setPcId(61L)
                    .setSendId(78L)
                    .setPayload(ByteString.copyFrom(byteArrayOf(5, 6)))
                    .build(),
            )
            dataCh.awaitSentCount(1)
            assertEquals(1, dataCh.sent.size)
            val onlyFrag = Fragment.parseFrom(dataCh.sent[0])
            assertArrayEquals(byteArrayOf(5, 6), onlyFrag.fragment.toByteArray())
        } finally {
            executor.close()
        }
    }

    @Test
    fun nativePcCloseFlushesHandedOffFalseBeforeDirectPcClosed() = runBlocking {
        val events = CopyOnWriteArrayList<TransportEvent>()
        var pc: StubPeerConnection? = null
        var peerListener: RtcPeerListener? = null
        val executor = DirectExecutor(
            emit = { events.add(it.transport) },
            factory = RtcFactory { _, l ->
                peerListener = l
                StubPeerConnection(l, DirectStatsReport.getDefaultInstance()).also { pc = it }
            },
        )
        try {
            executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(41L).setMachineId("m-1").setRoundId(1L).setUse(1).setGeneration(1L).build())
            val dataCh = pc!!.channels.getValue(0)
            dataCh.open()
            executor.pcConfirm(DirectPcConfirmEffect.newBuilder().setPcId(41L).setMachineId("m-1").setUse(1).build())
            val backpressureEntered = CompletableDeferred<Unit>()
            dataCh.onBufferedAmountChecked = { backpressureEntered.complete(Unit) }
            dataCh.buffered = (128 shl 10).toLong()
            events.clear()

            executor.dcSendMessage(
                DirectDcSendMessageEffect.newBuilder()
                    .setPcId(41L)
                    .setSendId(77L)
                    .setPayload(ByteString.copyFrom(byteArrayOf(1, 2, 3)))
                    .build(),
            )
            backpressureEntered.await()
            peerListener!!.onConnectionStateChange(RtcPeerState.CLOSED)

            val sendIdx = events.indexOfFirst { it.hasDirectDcSendResult() && it.directDcSendResult.sendId == 77L }
            val closeIdx = events.indexOfFirst { it.hasDirectPcClosed() && it.directPcClosed.pcId == 41L }
            assertTrue("expected DirectDcSendResultEvent, events=$events", sendIdx >= 0)
            assertTrue("expected DirectPcClosedEvent after DirectDcSendResultEvent", closeIdx > sendIdx)
            val sendEv = events[sendIdx].directDcSendResult
            assertFalse(sendEv.ok)
            assertFalse(sendEv.handedOff)
        } finally {
            executor.close()
        }
    }

    @Test
    fun nativePcCloseWaitsForInFlightSendResultBeforeEmittingDirectPcClosed() = runBlocking {
        val events = CopyOnWriteArrayList<TransportEvent>()
        val sendEmitEntered = CompletableDeferred<Unit>()
        val releaseSendEmit = java.util.concurrent.CountDownLatch(1)
        val connClosedSeen = CompletableDeferred<Unit>()
        var pc: StubPeerConnection? = null
        var peerListener: RtcPeerListener? = null
        val executor = DirectExecutor(
            emit = {
                val tr = it.transport
                if (tr.hasDirectDcSendResult() && tr.directDcSendResult.sendId == 77L) {
                    sendEmitEntered.complete(Unit)
                    releaseSendEmit.await()
                }
                events.add(tr)
                if (tr.hasDirectPcState() && tr.directPcState.kind == io.github.lewin671.remoteagent.core.proto.DirectStateKind.DIRECT_STATE_KIND_CONN && tr.directPcState.value == "closed") {
                    connClosedSeen.complete(Unit)
                }
            },
            factory = RtcFactory { _, l ->
                peerListener = l
                StubPeerConnection(l, DirectStatsReport.getDefaultInstance()).also { pc = it }
            },
        )
        try {
            executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(43L).setMachineId("m-1").setRoundId(1L).setUse(1).setGeneration(1L).build())
            val dataCh = pc!!.channels.getValue(0)
            dataCh.open()
            executor.pcConfirm(DirectPcConfirmEffect.newBuilder().setPcId(43L).setMachineId("m-1").setUse(1).build())
            events.clear()

            executor.dcSendMessage(
                DirectDcSendMessageEffect.newBuilder()
                    .setPcId(43L)
                    .setSendId(77L)
                    .setPayload(ByteString.copyFrom(byteArrayOf(1, 2, 3)))
                    .build(),
            )
            // Wait until the send worker has marked send 77 settled and entered emit(), before recording it.
            sendEmitEntered.await()

            val closeThread = Thread {
                peerListener!!.onConnectionStateChange(RtcPeerState.CLOSED)
            }
            closeThread.start()
            connClosedSeen.await()
            while (closeThread.isAlive && closeThread.state != Thread.State.WAITING) {
                Thread.onSpinWait()
            }
            val closedWhileSendInFlight = events.any { it.hasDirectPcClosed() && it.directPcClosed.pcId == 43L }
            releaseSendEmit.countDown()
            closeThread.join()

            assertFalse("DirectPcClosedEvent must wait until in-flight DirectDcSendResultEvent finishes emitting", closedWhileSendInFlight)
            val sendIdx = events.indexOfFirst { it.hasDirectDcSendResult() && it.directDcSendResult.sendId == 77L }
            val closeIdx = events.indexOfFirst { it.hasDirectPcClosed() && it.directPcClosed.pcId == 43L }
            assertTrue("expected DirectDcSendResultEvent, events=$events", sendIdx >= 0)
            assertTrue("expected DirectPcClosedEvent after DirectDcSendResultEvent, events=$events", closeIdx > sendIdx)
        } finally {
            releaseSendEmit.countDown()
            executor.close()
        }
    }

    @Test
    fun dcSendFailureAfterHandoffFlushesHandedOffTrueBeforeDirectPcClosed() = runBlocking {
        val events = CopyOnWriteArrayList<TransportEvent>()
        val closedSeen = CompletableDeferred<Unit>()
        var pc: StubPeerConnection? = null
        val executor = DirectExecutor(
            emit = {
                events.add(it.transport)
                if (it.transport.hasDirectPcClosed() && it.transport.directPcClosed.pcId == 42L) {
                    closedSeen.complete(Unit)
                }
            },
            factory = RtcFactory { _, l -> StubPeerConnection(l, DirectStatsReport.getDefaultInstance()).also { pc = it } },
        )
        try {
            executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(42L).setMachineId("m-1").setRoundId(1L).setUse(1).setGeneration(1L).build())
            val dataCh = pc!!.channels.getValue(0)
            dataCh.open()
            executor.pcConfirm(DirectPcConfirmEffect.newBuilder().setPcId(42L).setMachineId("m-1").setUse(1).build())
            dataCh.failNextSend = true
            events.clear()

            executor.dcSendMessage(
                DirectDcSendMessageEffect.newBuilder()
                    .setPcId(42L)
                    .setSendId(88L)
                    .setPayload(ByteString.copyFrom(byteArrayOf(9, 8)))
                    .build(),
            )
            closedSeen.await()
            val sendIdx = events.indexOfFirst { it.hasDirectDcSendResult() && it.directDcSendResult.sendId == 88L }
            val closeIdx = events.indexOfFirst { it.hasDirectPcClosed() && it.directPcClosed.pcId == 42L }
            assertTrue("expected DirectDcSendResultEvent", sendIdx >= 0)
            assertTrue("expected DirectPcClosedEvent after DirectDcSendResultEvent", closeIdx > sendIdx)
            val sendEv = events[sendIdx].directDcSendResult
            assertFalse(sendEv.ok)
            assertTrue(sendEv.handedOff)
        } finally {
            executor.close()
        }
    }

    @Test
    fun dcSendMessagePreservesInvocationOrderPerPc() = runBlocking {
        val count = 40
        val completed = CompletableDeferred<Unit>()
        val settled = java.util.concurrent.atomic.AtomicInteger(0)
        var pc: StubPeerConnection? = null
        val executor = DirectExecutor(
            emit = {
                val tr = it.transport
                if (tr.hasDirectDcSendResult() && tr.directDcSendResult.ok) {
                    if (settled.incrementAndGet() == count) completed.complete(Unit)
                }
            },
            factory = RtcFactory { _, l -> StubPeerConnection(l, DirectStatsReport.getDefaultInstance()).also { pc = it } },
        )
        try {
            executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(51L).setMachineId("m-1").setRoundId(1L).setUse(1).setGeneration(1L).build())
            val dataCh = pc!!.channels.getValue(0)
            dataCh.open()
            executor.pcConfirm(DirectPcConfirmEffect.newBuilder().setPcId(51L).setMachineId("m-1").setUse(1).build())

            // Hold the first write at backpressure so all subsequent dcSendMessage calls are enqueued concurrently.
            val backpressureEntered = CompletableDeferred<Unit>()
            dataCh.onBufferedAmountChecked = { backpressureEntered.complete(Unit) }
            dataCh.buffered = (128 shl 10).toLong()

            for (i in 1..count) {
                executor.dcSendMessage(
                    DirectDcSendMessageEffect.newBuilder()
                        .setPcId(51L)
                        .setSendId(i.toLong())
                        .setPayload(ByteString.copyFrom(byteArrayOf(i.toByte())))
                        .build(),
                )
            }
            backpressureEntered.await()
            dataCh.onBufferedAmountChecked = null
            dataCh.buffered = 0L
            dataCh.notifyBufferedAmountLow((128 shl 10).toLong())

            dataCh.awaitSentCount(count)
            completed.await()

            val observed = dataCh.sent.map { raw ->
                val frag = Fragment.parseFrom(raw)
                frag.fragment.byteAt(0).toInt() and 0xff
            }
            assertEquals((1..count).toList(), observed)
        } finally {
            executor.close()
        }
    }

    @Test
    fun dcCancelAndSettleInvokeEmitOutsideSendLock(): Unit = runBlocking {
        var pc: StubPeerConnection? = null
        var executorRef: DirectExecutor? = null
        val reenterFinished = CompletableDeferred<Unit>()
        val reenterError = java.util.concurrent.atomic.AtomicReference<Throwable?>(null)
        val executor = DirectExecutor(
            emit = {
                val tr = it.transport
                if (tr.hasDirectDcSendResult() && tr.directDcSendResult.sendId == 99L) {
                    // Spawn another thread that acquires ActiveSend.lock via dcCancelSend;
                    // if emit was invoked while holding ActiveSend.lock, joining it deadlocks.
                    val t = Thread {
                        try {
                            executorRef!!.dcCancelSend(
                                DirectDcCancelSendEffect.newBuilder().setPcId(52L).setSendId(99L).build(),
                            )
                        } catch (e: Throwable) {
                            reenterError.set(e)
                        }
                    }
                    t.start()
                    t.join()
                    reenterFinished.complete(Unit)
                }
            },
            factory = RtcFactory { _, l -> StubPeerConnection(l, DirectStatsReport.getDefaultInstance()).also { pc = it } },
        )
        executorRef = executor
        try {
            executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(52L).setMachineId("m-1").setRoundId(1L).setUse(1).setGeneration(1L).build())
            val dataCh = pc!!.channels.getValue(0)
            dataCh.open()
            executor.pcConfirm(DirectPcConfirmEffect.newBuilder().setPcId(52L).setMachineId("m-1").setUse(1).build())

            executor.dcSendMessage(
                DirectDcSendMessageEffect.newBuilder()
                    .setPcId(52L)
                    .setSendId(99L)
                    .setPayload(ByteString.copyFrom(byteArrayOf(1, 2, 3)))
                    .build(),
            )
            reenterFinished.await()
            reenterError.get()?.let { throw it }
        } finally {
            executor.close()
        }
    }

    @Test
    fun dcSendMessageReservesBudgetAtEnqueueTimeAndReleasesOnCancel(): Unit = runBlocking {
        val events = CopyOnWriteArrayList<TransportEvent>()
        var pc: StubPeerConnection? = null
        val executor = DirectExecutor(
            emit = { events.add(it.transport) },
            factory = RtcFactory { _, l -> StubPeerConnection(l, DirectStatsReport.getDefaultInstance()).also { pc = it } },
        )
        try {
            executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(81L).setMachineId("m-1").setRoundId(1L).setUse(1).setGeneration(1L).build())
            val dataCh = pc!!.channels.getValue(0)
            // Keep bufferedAmount above 64 KiB so the first write stalls before transmitting.
            dataCh.buffered = (64 shl 10) + 1024
            dataCh.open()
            executor.pcConfirm(DirectPcConfirmEffect.newBuilder().setPcId(81L).setMachineId("m-1").setUse(1).build())
            events.clear()

            // 768 KiB = 49 fragments: two sends fit (1.5 MiB / 98 frags <= 2 MiB / 128 frags),
            // while a third exceeds both per-peer caps synchronously at enqueue time.
            val chunk768KiB = ByteString.copyFrom(ByteArray(768 shl 10) { 0x41 })
            executor.dcSendMessage(DirectDcSendMessageEffect.newBuilder().setPcId(81L).setSendId(1L).setPayload(chunk768KiB).build())
            executor.dcSendMessage(DirectDcSendMessageEffect.newBuilder().setPcId(81L).setSendId(2L).setPayload(chunk768KiB).build())
            assertFalse("send #2 should fit within 2 MiB / 128-fragment budget", events.any { it.hasDirectDcSendResult() && it.directDcSendResult.sendId == 2L })
            executor.dcSendMessage(DirectDcSendMessageEffect.newBuilder().setPcId(81L).setSendId(3L).setPayload(chunk768KiB).build())

            val rej = events.find { it.hasDirectDcSendResult() && it.directDcSendResult.sendId == 3L }?.directDcSendResult
            assertTrue("expected synchronous budget rejection for 3rd 768 KiB send, got $events", rej != null && !rej.ok && !rej.handedOff && rej.error == "not_ready")

            // Canceling queued send #2 immediately releases its budget so a new 768 KiB send #4 succeeds.
            executor.dcCancelSend(DirectDcCancelSendEffect.newBuilder().setPcId(81L).setSendId(2L).build())
            events.clear()
            executor.dcSendMessage(DirectDcSendMessageEffect.newBuilder().setPcId(81L).setSendId(4L).setPayload(chunk768KiB).build())
            assertFalse("send #4 should fit after send #2 canceled and freed budget", events.any { it.hasDirectDcSendResult() && it.directDcSendResult.sendId == 4L && !it.directDcSendResult.ok })
        } finally {
            executor.close()
        }
    }
    @Test
    fun closingPcReleasesBudgetOfQueuedFireAndForgetSends(): Unit = runBlocking {
        val events = CopyOnWriteArrayList<TransportEvent>()
        val pcs = mutableListOf<StubPeerConnection>()
        val executor = DirectExecutor(
            emit = { events.add(it.transport) },
            factory = RtcFactory { _, l -> StubPeerConnection(l, DirectStatsReport.getDefaultInstance()).also { pcs.add(it) } },
        )
        try {
            executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(91L).setMachineId("m-1").setRoundId(1L).setUse(1).setGeneration(1L).build())
            val stalled = pcs.last().channels.getValue(0)
            // Keep bufferedAmount above 64 KiB so the first write stalls and the rest stay queued.
            stalled.buffered = (64 shl 10) + 1024
            stalled.open()
            executor.pcConfirm(DirectPcConfirmEffect.newBuilder().setPcId(91L).setMachineId("m-1").setUse(1).build())
            // Terminal frames are fire-and-forget (send_id 0): they are not tracked in activeSends.
            // 512 KiB = 33 fragments; three of them fit the 2 MiB / 128-fragment per-peer budget.
            val chunk512KiB = ByteString.copyFrom(ByteArray(512 shl 10) { 0x41 })
            repeat(3) {
                executor.dcSendMessage(DirectDcSendMessageEffect.newBuilder().setPcId(91L).setSendId(0L).setPayload(chunk512KiB).build())
            }
            executor.pcClose(DirectPcCloseEffect.newBuilder().setPcId(91L).build())

            executor.pcCreate(DirectPcCreateEffect.newBuilder().setPcId(92L).setMachineId("m-1").setRoundId(2L).setUse(1).setGeneration(2L).build())
            val fresh = pcs.last().channels.getValue(0)
            fresh.buffered = (64 shl 10) + 1024
            fresh.open()
            executor.pcConfirm(DirectPcConfirmEffect.newBuilder().setPcId(92L).setMachineId("m-1").setUse(1).build())
            events.clear()
            // 1 MiB = 65 fragments. The stalled in-flight write may still hold its 33 fragments while its
            // worker unwinds (98 total: fits), but the two queued sends must have been released; if they
            // leaked, 66 + 65 = 131 fragments exceed the 128-fragment cap however the in-flight write ends.
            val chunk1MiB = ByteString.copyFrom(ByteArray(1 shl 20) { 0x42 })
            executor.dcSendMessage(DirectDcSendMessageEffect.newBuilder().setPcId(92L).setSendId(1L).setPayload(chunk1MiB).build())
            val rejected = events.filter { it.hasDirectDcSendResult() && !it.directDcSendResult.ok }
            assertTrue("queued sends of a closed PC must release their budget, got $rejected", rejected.isEmpty())
        } finally {
            executor.close()
        }
    }

    /**
     * Guards against head-of-line blocking of direct WebRTC handshake signaling behind
     * large history-catchup event bursts on `/v1/stream` (fields 11 & 12 must bypass the
     * main frame queue, drop excess signaling frames silently on overflow without closing
     * the main stream, and cancel cleanly on Remote close).
     */
    @Test
    fun directSignalFramesBypassBlockedMainStreamQueueAndDropOverflowSilently(): Unit = runBlocking {
        val deliveryBytes = io.github.lewin671.remoteagent.proto.ServerFrame.newBuilder()
            .setPeerFrameDelivery(
                io.github.lewin671.remoteagent.proto.PeerFrameDelivery.newBuilder()
                    .setFromDevice(ByteString.copyFromUtf8("dev-mac"))
                    .setFrameId(ByteString.copyFrom(byteArrayOf(1, 2, 3)))
                    .setSealed(ByteString.copyFromUtf8("sig-payload")),
            )
            .build()
            .toByteArray()
        assertTrue(isDirectSignalServerFrame(deliveryBytes))

        val resultBytes = io.github.lewin671.remoteagent.proto.ServerFrame.newBuilder()
            .setPeerFrameResult(
                io.github.lewin671.remoteagent.proto.PeerFrameResult.newBuilder()
                    .setFrameId(ByteString.copyFrom(byteArrayOf(4, 5, 6)))
                    .setStatus(io.github.lewin671.remoteagent.proto.PeerFrameResult.Status.DELIVERED),
            )
            .build()
            .toByteArray()
        assertTrue(isDirectSignalServerFrame(resultBytes))

        val heartbeatBytes = io.github.lewin671.remoteagent.proto.ServerFrame.newBuilder()
            .setHeartbeat(io.github.lewin671.remoteagent.proto.Heartbeat.getDefaultInstance())
            .build()
            .toByteArray()
        assertFalse(isDirectSignalServerFrame(heartbeatBytes))
        assertFalse(isDirectSignalServerFrame(ByteArray(0)))
        assertFalse(isDirectSignalServerFrame(byteArrayOf(((11 shl 3) or 2).toByte(), 0x80.toByte(), 0x00)))
        val oversizedDelivery = io.github.lewin671.remoteagent.proto.ServerFrame.newBuilder()
            .setPeerFrameDelivery(
                io.github.lewin671.remoteagent.proto.PeerFrameDelivery.newBuilder()
                    .setSealed(ByteString.copyFrom(ByteArray(STREAM_SIGNAL_MAX_PAYLOAD_BYTES + 1))),
            )
            .build()
            .toByteArray()
        assertFalse(isDirectSignalServerFrame(oversizedDelivery))

        var ws: okhttp3.WebSocket? = null
        var wsListener: okhttp3.WebSocketListener? = null
        val wsReady = CompletableDeferred<Unit>()
        val factory = okhttp3.WebSocket.Factory { req, listener ->
            object : okhttp3.WebSocket {
                override fun request() = req
                override fun queueSize() = 0L
                override fun send(text: String) = true
                override fun send(bytes: okio.ByteString) = true
                override fun close(code: Int, reason: String?) = true
                override fun cancel() {}
            }.also {
                ws = it
                wsListener = listener
                wsReady.complete(Unit)
            }
        }
        val remote = io.github.lewin671.remoteagent.core.Remote(
            account = io.github.lewin671.remoteagent.core.Account(
                server = "https://example.com",
                deviceId = "dev-1",
                accountId = "acct-1",
            ),
            http = okhttp3.OkHttpClient(),
            socketFactory = factory,
        )
        val normalEntered = CompletableDeferred<Unit>()
        val normalGate = CompletableDeferred<Unit>()
        val signalHoldEntered = CompletableDeferred<Unit>()
        val signalHoldCancelled = CompletableDeferred<Unit>()
        val signalHoldGate = CompletableDeferred<Unit>()
        val deliveredSignals = CopyOnWriteArrayList<ByteArray>()
        val twoSignalsDelivered = CompletableDeferred<Unit>()
        val closedEvents = CopyOnWriteArrayList<io.github.lewin671.remoteagent.core.proto.StreamClosedEvent>()
        try {
            remote.openStreamLeg(
                legId = 7L,
                helloFrame = byteArrayOf(1),
                onRawFrame = { _, raw ->
                    if (isDirectSignalServerFrame(raw)) {
                        deliveredSignals.add(raw)
                        if (deliveredSignals.size == 2) twoSignalsDelivered.complete(Unit)
                        if (deliveredSignals.size == 3) {
                            signalHoldEntered.complete(Unit)
                            try {
                                signalHoldGate.await()
                            } catch (e: kotlinx.coroutines.CancellationException) {
                                signalHoldCancelled.complete(Unit)
                                throw e
                            }
                        }
                        return@openStreamLeg
                    }
                    normalEntered.complete(Unit)
                    normalGate.await()
                },
                onClosed = { closedEvents.add(it) },
            )
            wsReady.await()
            val socket = ws!!
            val listener = wsListener!!

            // Push a burst of normal frames; the first blocks the main consumer while the rest queue up.
            repeat(20) { listener.onMessage(socket, okio.ByteString.of(*heartbeatBytes)) }
            normalEntered.await()

            // Push both field 11 and field 12 signaling frames; they must bypass the 19 queued normal frames.
            listener.onMessage(socket, okio.ByteString.of(*deliveryBytes))
            listener.onMessage(socket, okio.ByteString.of(*resultBytes))
            twoSignalsDelivered.await()
            assertEquals(2, deliveredSignals.size)
            assertTrue(deliveredSignals[0].contentEquals(deliveryBytes))
            assertTrue(deliveredSignals[1].contentEquals(resultBytes))

            // Overflowing the 64-frame signal queue drops excess signaling frames silently without closing the stream.
            listener.onMessage(socket, okio.ByteString.of(*deliveryBytes))
            signalHoldEntered.await()
            repeat(70) { listener.onMessage(socket, okio.ByteString.of(*deliveryBytes)) }
            assertTrue("signal queue overflow must not close the main stream", closedEvents.isEmpty())

            // Closing Remote must cancel the active signal consumer cleanly.
            remote.close()
            signalHoldCancelled.await()
        } finally {
            normalGate.complete(Unit)
            signalHoldGate.complete(Unit)
            remote.close()
        }
    }

    @Test
    fun closeDuringPcCreateClosesPeerConnectionWithoutLeaking() = runBlocking {
        val entered = java.util.concurrent.CountDownLatch(1)
        val proceed = java.util.concurrent.CountDownLatch(1)
        val createdPc = java.util.concurrent.atomic.AtomicReference<StubPeerConnection?>()
        val events = CopyOnWriteArrayList<TransportEvent>()

        val factory = object : RtcFactory {
            override fun create(stunUrls: List<String>, listener: RtcPeerListener): RtcPeerConnection {
                val pc = StubPeerConnection(listener, DirectStatsReport.getDefaultInstance())
                createdPc.set(pc)
                entered.countDown()
                proceed.await(5, java.util.concurrent.TimeUnit.SECONDS)
                return pc
            }
        }
        val executor = DirectExecutor(
            emit = { ev -> if (ev.hasTransport()) events.add(ev.transport) },
            factory = factory,
        )
        val createThread = Thread {
            executor.pcCreate(
                DirectPcCreateEffect.newBuilder()
                    .setPcId(99L)
                    .setMachineId("m1")
                    .setUse(1)
                    .setRoundId(1L)
                    .setGeneration(1)
                    .build(),
            )
        }
        createThread.start()
        assertTrue("pcCreate must enter factory.create", entered.await(5, java.util.concurrent.TimeUnit.SECONDS))
        executor.close()
        proceed.countDown()
        createThread.join(5_000)

        val pc = createdPc.get()!!
        // DirectChannel.close() runs pc.close() asynchronously on its closeScope; wait for that completion.
        val closedInTime = withTimeoutOrNull(5_000) {
            pc.closedDeferred.await()
            true
        } == true
        assertTrue("PeerConnection created racing with executor.close() must be closed", closedInTime && pc.closed)
        assertTrue(
            "no DirectPcCreated(ok=true) should be emitted after close",
            events.none { it.hasDirectPcCreated() && it.directPcCreated.ok },
        )
    }
}
