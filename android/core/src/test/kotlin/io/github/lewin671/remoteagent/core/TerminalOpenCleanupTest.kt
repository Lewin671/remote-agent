package io.github.lewin671.remoteagent.core

import io.github.lewin671.remoteagent.core.assertMessageEquals as assertEquals

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.TerminalCloseSocketEffect
import io.github.lewin671.remoteagent.core.proto.TerminalDeliveredFrame
import io.github.lewin671.remoteagent.core.proto.TerminalLifecycleState
import io.github.lewin671.remoteagent.core.proto.TerminalOpenSocketEffect
import io.github.lewin671.remoteagent.core.proto.TerminalRelaySendEffect
import io.github.lewin671.remoteagent.core.proto.TerminalStateChangedEffect
import io.github.lewin671.remoteagent.core.proto.TerminalStateReason
import io.github.lewin671.remoteagent.proto.ForwardResponse
import kotlinx.coroutines.*
import kotlinx.coroutines.test.*
import okhttp3.*
import org.junit.Assert.*
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class TerminalOpenCleanupTest {
    @get:org.junit.Rule val hangGuard = hangGuard()
    private class Socket(
        private val req: Request,
        private val failCancel: Boolean = false,
        private val onCancel: (() -> Unit)? = null,
    ) : WebSocket {
        var cancelled = false
        val sent = mutableListOf<ByteArray>()
        override fun request() = req
        override fun queueSize() = 0L
        override fun send(text: String) = true
        override fun send(bytes: okio.ByteString): Boolean {
            sent.add(bytes.toByteArray())
            return true
        }
        override fun close(code: Int, reason: String?) = true
        override fun cancel() {
            cancelled = true
            onCancel?.invoke()
            if (failCancel) throw java.io.IOException("injected cancel")
        }
    }

    private fun children(remote: Remote): Int {
        val scope = Remote::class.java.getDeclaredField("scope").apply { isAccessible = true }.get(remote) as CoroutineScope
        return scope.coroutineContext[Job]!!.children.count { it.isActive }
    }

    private fun checkFailure(mode: String) = runTest {
        val fixture = ColdOpenFixture(2)
        val peer = ColdOpenPeer(fixture, this)
        if (mode == "command") {
            // An unverifiable reply ends this opening without starting a new
            // main-leg recovery job. Unavailable now intentionally starts that
            // independent work, covered by RemoteTest's pending-call tests.
            peer.unavailableMethods = emptySet()
            peer.response = { name, _ -> if (name == "Forward") ForwardResponse.getDefaultInstance() else null }
        }
        var socket: Socket? = null
        var closes = 0
        val factory = WebSocket.Factory { request, listener ->
            if (request.url.encodedPath != "/v1/term") peer.newWebSocket(request, listener)
            else {
                if (mode == "factory") throw java.io.IOException("injected factory failure")
                Socket(request).also {
                    socket = it
                    when (mode) {
                        "failure" -> listener.onFailure(it, java.io.IOException("injected failure"), null)
                        "closed" -> listener.onClosed(it, 1000, "closed before open")
                        "command", "cancel-command" -> listener.onOpen(it, Response.Builder().request(request)
                            .protocol(Protocol.HTTP_1_1).code(101).message("Switching Protocols").build())
                    }
                }
            }
        }
        val remote = peer.remote(sockets = factory)
        try {
            remote.start(); runCurrent()
            val baseline = children(remote)
            if (mode == "cancel-command") peer.before = { name, _ -> if (name == "Forward") awaitCancellation() }
            val opening = async {
                runCatching { remote.openTerminal("short", object : TermListener {
                    override fun onFrame(frame: TerminalDeliveredFrame) { fail("unexpected frame") }
                    override fun onClose(reason: MessageText) { closes++ }
                }) }
            }
            runCurrent()
            if (mode.startsWith("cancel")) opening.cancel()
            if (mode == "timeout") { advanceTimeBy(20_001); runCurrent() }
            opening.join(); runCurrent()
            if (!opening.isCancelled) assertTrue(opening.await().isFailure)
            assertEquals("reader retained after $mode", baseline, children(remote))
            socket?.let { assertTrue(it.cancelled) }
            assertEquals("open failure ($mode) must not invoke listener.onClose", 0, closes)
        } finally { remote.close(); runCurrent(); peer.close() }
    }

    @Test fun throwingCancelStillSettlesOpeningAndUnregistersStream() = runTest {
        val peer = ColdOpenPeer(ColdOpenFixture(2), this)
        lateinit var socket: Socket
        val factory = WebSocket.Factory { request, listener ->
            if (request.url.encodedPath != "/v1/term") peer.newWebSocket(request, listener)
            else Socket(request, failCancel = true).also { socket = it }
        }
        val remote = peer.remote(sockets = factory)
        try {
            remote.start(); runCurrent()
            val baseline = children(remote)
            val opening = async { runCatching { remote.openTerminal("short", object : TermListener {
                override fun onFrame(frame: TerminalDeliveredFrame) {}
                override fun onClose(reason: MessageText) {}
            }) } }
            runCurrent()
            assertTrue(runCatching { remote.deviceLink.closeStreams() }.isFailure)
            runCurrent()
            assertTrue("opening waiter retained after cancel failure", opening.isCompleted)
            assertTrue(opening.await().isFailure)
            assertTrue(socket.cancelled)
            assertEquals(baseline, children(remote))
            assertTrue(runCatching { remote.deviceLink.closeStreams() }.isSuccess)
        } finally { remote.close(); runCurrent(); peer.close() }
    }

    @Test fun throwingCancelDuringCoreTimeoutStillSettlesAndKeepsCoreHostAlive() = runTest {
        val peer = ColdOpenPeer(ColdOpenFixture(2), this)
        lateinit var socket: Socket
        val factory = WebSocket.Factory { request, listener ->
            if (request.url.encodedPath != "/v1/term") peer.newWebSocket(request, listener)
            else Socket(request, failCancel = true).also { socket = it }
        }
        val remote = peer.remote(sockets = factory)
        try {
            remote.start(); runCurrent()
            val baseline = children(remote)
            var closes = 0
            val opening = async { runCatching { remote.openTerminal("short", object : TermListener {
                override fun onFrame(frame: TerminalDeliveredFrame) {}
                override fun onClose(reason: MessageText) { closes++ }
            }) } }
            runCurrent()
            advanceTimeBy(20_001); runCurrent()
            assertTrue(opening.isCompleted)
            val err = opening.await().exceptionOrNull()
            assertTrue("expected TerminalOpenException(TIMEOUT), got $err", err is TerminalOpenException && err.reason == TerminalStateReason.TERMINAL_STATE_REASON_TIMEOUT)
            assertTrue(socket.cancelled)
            assertEquals(0, closes)
            assertEquals(baseline, children(remote))
            assertTrue(runCatching { remote.deviceLink.closeStreams() }.isSuccess)
        } finally { remote.close(); runCurrent(); peer.close() }
    }

    @Test fun perLegRoutingExplicitCloseAndStructuredRecoveringStates() = runTest {
        val peer = ColdOpenPeer(ColdOpenFixture(2), this)
        peer.before = { name, _ -> if (name == "Forward") awaitCancellation() }
        val sockets = mutableListOf<Pair<Socket, WebSocketListener>>()
        val factory = WebSocket.Factory { request, listener ->
            if (request.url.encodedPath != "/v1/term") peer.newWebSocket(request, listener)
            else Socket(request).also { sockets.add(it to listener) }
        }
        val remote = peer.remote(sockets = factory)
        val origOpen = remote.coreHost.onTerminalOpenSocket
        var firstOpenEff: TerminalOpenSocketEffect? = null
        remote.coreHost.onTerminalOpenSocket = { eff ->
            if (firstOpenEff == null) firstOpenEff = eff
            origOpen(eff)
        }
        try {
            remote.start(); runCurrent()
            val states = mutableListOf<String>()
            val opening = async {
                remote.openTerminal("short", object : TermListener {
                    override fun onFrame(frame: TerminalDeliveredFrame) {}
                    override fun onClose(reason: MessageText) { states.add("closed") }
                    override fun onRecovering() { states.add("recovering") }
                    override fun onReconciled() { states.add("reconciled") }
                })
            }
            runCurrent()
            val firstOpen = checkNotNull(firstOpenEff)
            assertEquals(1, sockets.size)
            assertEquals(512, firstOpen.maxInboundFrames)
            assertEquals(2 shl 20, firstOpen.maxInboundBytes)
            assertEquals(1 shl 20, firstOpen.maxInboundFrameBytes)

            val okResp = Response.Builder().request(sockets[0].first.request())
                .protocol(Protocol.HTTP_1_1).code(101).message("Switching Protocols").build()
            sockets[0].second.onOpen(sockets[0].first, okResp)
            runCurrent()
            remote.coreHost.onTerminalStateChanged(
                TerminalStateChangedEffect.newBuilder()
                    .setOpId(firstOpen.opId)
                    .setStreamId(firstOpen.streamId)
                    .setOpenSettled(true)
                    .setOpenOk(true)
                    .build(),
            )
            val conn = opening.await()

            // Open replacement leg2 alongside leg1; shell must NOT self-close leg1 on leg2.onOpen.
            val leg2 = ByteString.copyFrom(byteArrayOf(5, 6, 7, 8))
            remote.coreHost.onTerminalOpenSocket(
                TerminalOpenSocketEffect.newBuilder()
                    .setOpId(firstOpen.opId)
                    .setStreamId(firstOpen.streamId)
                    .setLegId(leg2)
                    .setHelloBytes(ByteString.copyFrom(byteArrayOf(0xbb.toByte())))
                    .setIsInitial(false)
                    .build(),
            )
            assertEquals(2, sockets.size)
            sockets[1].second.onOpen(sockets[1].first, okResp)
            assertFalse("shell must not self-close leg1 on leg2 open", sockets[0].first.cancelled)

            // Per-leg relay send routes strictly to leg2.
            remote.coreHost.onTerminalRelaySend(
                TerminalRelaySendEffect.newBuilder()
                    .setStreamId(firstOpen.streamId)
                    .setLegId(leg2)
                    .setSealedEnvelope(ByteString.copyFrom(byteArrayOf(0x22)))
                    .build(),
            )
            assertEquals(1, sockets[0].first.sent.size) // hello only
            assertEquals(2, sockets[1].first.sent.size) // hello + 0x22
            assertArrayEquals(byteArrayOf(0x22), sockets[1].first.sent[1])

            // Explicit close of leg1 closes ONLY leg1; leg2 remains open.
            remote.coreHost.onTerminalCloseSocket(
                TerminalCloseSocketEffect.newBuilder()
                    .setStreamId(firstOpen.streamId)
                    .setLegId(firstOpen.legId)
                    .build(),
            )
            assertTrue(sockets[0].first.cancelled)
            assertFalse(sockets[1].first.cancelled)

            // Structured RECOVERING / RECONCILED states.
            remote.coreHost.onTerminalStateChanged(
                TerminalStateChangedEffect.newBuilder()
                    .setOpId(firstOpen.opId)
                    .setStreamId(firstOpen.streamId)
                    .setState(TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_RECOVERING)
                    .setReason(TerminalStateReason.TERMINAL_STATE_REASON_RECOVERING)
                    .build(),
            )
            remote.coreHost.onTerminalStateChanged(
                TerminalStateChangedEffect.newBuilder()
                    .setOpId(firstOpen.opId)
                    .setStreamId(firstOpen.streamId)
                    .setState(TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_RECONCILED)
                    .setReason(TerminalStateReason.TERMINAL_STATE_REASON_RECONCILED)
                    .build(),
            )
            assertEquals(listOf("recovering", "reconciled"), states)

            // Empty leg_id closes all remaining sockets.
            remote.coreHost.onTerminalCloseSocket(
                TerminalCloseSocketEffect.newBuilder()
                    .setStreamId(firstOpen.streamId)
                    .build(),
            )
            assertTrue(sockets[1].first.cancelled)
            conn.close(); runCurrent()
        } finally { remote.close(); runCurrent(); peer.close() }
    }

    @Test fun duplicateLegIdClosesExistingSocketBeforeOverwritingWithoutStaleClose() = runTest {
        val peer = ColdOpenPeer(ColdOpenFixture(2), this)
        peer.before = { name, _ -> if (name == "Forward") awaitCancellation() }
        val sockets = mutableListOf<Pair<Socket, WebSocketListener>>()
        val factory = WebSocket.Factory { request, listener ->
            if (request.url.encodedPath != "/v1/term") peer.newWebSocket(request, listener)
            else {
                lateinit var s: Socket
                s = Socket(request, onCancel = {
                    // Simulate synchronous onClosed firing from cancel(); must NOT report stale close to Core.
                    listener.onClosed(s, 1000, "replaced")
                })
                sockets.add(s to listener)
                s
            }
        }
        val remote = peer.remote(sockets = factory)
        val origOpen = remote.coreHost.onTerminalOpenSocket
        var firstOpenEff: TerminalOpenSocketEffect? = null
        remote.coreHost.onTerminalOpenSocket = { eff ->
            if (firstOpenEff == null) firstOpenEff = eff
            origOpen(eff)
        }
        try {
            remote.start(); runCurrent()
            var closedReason: MessageText? = null
            val opening = async {
                remote.openTerminal("short", object : TermListener {
                    override fun onFrame(frame: TerminalDeliveredFrame) {}
                    override fun onClose(reason: MessageText) { closedReason = reason }
                })
            }
            runCurrent()
            val firstOpen = checkNotNull(firstOpenEff)
            val okResp = Response.Builder().request(sockets[0].first.request())
                .protocol(Protocol.HTTP_1_1).code(101).message("Switching Protocols").build()
            sockets[0].second.onOpen(sockets[0].first, okResp)
            runCurrent()
            remote.coreHost.onTerminalStateChanged(
                TerminalStateChangedEffect.newBuilder()
                    .setOpId(firstOpen.opId)
                    .setStreamId(firstOpen.streamId)
                    .setOpenSettled(true)
                    .setOpenOk(true)
                    .build(),
            )
            val conn = opening.await()

            // Re-open the exact same leg_id: old socket must be cancelled and must NOT fail the stream via stale close.
            remote.coreHost.onTerminalOpenSocket(
                TerminalOpenSocketEffect.newBuilder()
                    .setOpId(firstOpen.opId)
                    .setStreamId(firstOpen.streamId)
                    .setLegId(firstOpen.legId)
                    .setHelloBytes(ByteString.copyFrom(byteArrayOf(0x02)))
                    .setIsInitial(false)
                    .build(),
            )
            runCurrent()
            assertEquals(2, sockets.size)
            assertTrue("previous socket for duplicate leg_id must be closed", sockets[0].first.cancelled)
            assertNull("duplicate leg replacement must not close stream via stale onClosed", closedReason)

            sockets[1].second.onOpen(sockets[1].first, okResp)
            remote.coreHost.onTerminalRelaySend(
                TerminalRelaySendEffect.newBuilder()
                    .setStreamId(firstOpen.streamId)
                    .setLegId(firstOpen.legId)
                    .setSealedEnvelope(ByteString.copyFrom(byteArrayOf(0x99.toByte())))
                    .build(),
            )
            assertEquals(1, sockets[0].first.sent.size)
            assertEquals(2, sockets[1].first.sent.size)
            conn.close(); runCurrent()
        } finally { remote.close(); runCurrent(); peer.close() }
    }

    @Test fun inboundBackpressureUsesCoreDeliveredLimits() = runTest {
        val peer = ColdOpenPeer(ColdOpenFixture(2), this)
        peer.before = { name, _ -> if (name == "Forward") awaitCancellation() }
        val sockets = mutableListOf<Pair<Socket, WebSocketListener>>()
        val factory = WebSocket.Factory { request, listener ->
            if (request.url.encodedPath != "/v1/term") peer.newWebSocket(request, listener)
            else Socket(request).also { sockets.add(it to listener) }
        }
        val remote = peer.remote(sockets = factory)
        val origOpen = remote.coreHost.onTerminalOpenSocket
        var firstOpenEff: TerminalOpenSocketEffect? = null
        remote.coreHost.onTerminalOpenSocket = { eff ->
            if (firstOpenEff == null) firstOpenEff = eff
            origOpen(eff)
        }
        try {
            remote.start(); runCurrent()
            var closes = 0
            var closeReason: MessageText? = null
            val opening = async {
                remote.openTerminal("short", object : TermListener {
                    override fun onFrame(frame: TerminalDeliveredFrame) {}
                    override fun onClose(reason: MessageText) {
                        closes++
                        closeReason = reason
                    }
                })
            }
            runCurrent()
            val firstOpen = checkNotNull(firstOpenEff)
            val okResp = Response.Builder().request(sockets[0].first.request())
                .protocol(Protocol.HTTP_1_1).code(101).message("Switching Protocols").build()
            sockets[0].second.onOpen(sockets[0].first, okResp)
            runCurrent()
            remote.coreHost.onTerminalStateChanged(
                TerminalStateChangedEffect.newBuilder()
                    .setOpId(firstOpen.opId)
                    .setStreamId(firstOpen.streamId)
                    .setOpenSettled(true)
                    .setOpenOk(true)
                    .build(),
            )
            val conn = opening.await()

            // Core delivered maxInboundFrames=512 (not old hardcoded 128); 150 small frames must not trip backlog.
            val tiny = okio.ByteString.of(0x01)
            repeat(150) { sockets[0].second.onMessage(sockets[0].first, tiny) }
            assertEquals(0, closes)

            // Update cap via a subsequent TerminalOpenSocketEffect and verify shell enforces the Core-supplied cap.
            val leg2 = ByteString.copyFrom(byteArrayOf(7, 7))
            remote.coreHost.onTerminalOpenSocket(
                TerminalOpenSocketEffect.newBuilder()
                    .setOpId(firstOpen.opId)
                    .setStreamId(firstOpen.streamId)
                    .setLegId(leg2)
                    .setHelloBytes(ByteString.copyFrom(byteArrayOf(0x01)))
                    .setMaxInboundFrames(200)
                    .setMaxInboundBytes(2 shl 20)
                    .setMaxInboundFrameBytes(4)
                    .build(),
            )
            sockets[1].second.onOpen(sockets[1].first, okResp)
            sockets[1].second.onMessage(sockets[1].first, okio.ByteString.of(1, 2, 3, 4, 5))
            assertEquals("exceeding Core maxInboundFrameBytes must close stream", 1, closes)
            assertEquals(
                UiMessages.errorsTerminalOutputBacklogReconnectForTheLatestDisplay().messageText(),
                closeReason,
            )
            conn.close(); runCurrent()
        } finally { remote.close(); runCurrent(); peer.close() }
    }

    @Test fun unsentInputDraftsDeliveredBeforeRebuildAndClosed() = runTest {
        val peer = ColdOpenPeer(ColdOpenFixture(2), this)
        peer.before = { name, _ -> if (name == "Forward") awaitCancellation() }
        val sockets = mutableListOf<Pair<Socket, WebSocketListener>>()
        val factory = WebSocket.Factory { request, listener ->
            if (request.url.encodedPath != "/v1/term") peer.newWebSocket(request, listener)
            else Socket(request).also { sockets.add(it to listener) }
        }
        val remote = peer.remote(sockets = factory)
        val origOpen = remote.coreHost.onTerminalOpenSocket
        val openEffects = mutableListOf<TerminalOpenSocketEffect>()
        remote.coreHost.onTerminalOpenSocket = { eff ->
            openEffects.add(eff)
            origOpen(eff)
        }
        try {
            remote.start(); runCurrent()
            val events = mutableListOf<String>()
            val receivedDrafts = mutableListOf<List<ByteArray>>()
            val opening1 = async {
                remote.openTerminal("short", object : TermListener {
                    override fun onFrame(frame: TerminalDeliveredFrame) {}
                    override fun onClose(reason: MessageText) { events.add("close") }
                    override fun onRebuildConfirmed() { events.add("rebuild") }
                    override fun onUnsentInputDrafts(drafts: List<ByteArray>) {
                        events.add("drafts")
                        receivedDrafts.add(drafts)
                    }
                })
            }
            runCurrent()
            val open1 = openEffects.last()
            val okResp = Response.Builder().request(sockets.last().first.request())
                .protocol(Protocol.HTTP_1_1).code(101).message("Switching Protocols").build()
            sockets.last().second.onOpen(sockets.last().first, okResp)
            runCurrent()
            remote.coreHost.onTerminalStateChanged(
                TerminalStateChangedEffect.newBuilder()
                    .setOpId(open1.opId)
                    .setStreamId(open1.streamId)
                    .setOpenSettled(true)
                    .setOpenOk(true)
                    .build(),
            )
            opening1.await()

            remote.coreHost.onTerminalStateChanged(
                TerminalStateChangedEffect.newBuilder()
                    .setOpId(open1.opId)
                    .setStreamId(open1.streamId)
                    .setState(TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_REBUILD)
                    .addUnsentInputDrafts(ByteString.copyFromUtf8("echo "))
                    .addUnsentInputDrafts(ByteString.copyFromUtf8("hi\n"))
                    .build(),
            )
            assertEquals(listOf("drafts", "rebuild"), events)
            assertEquals(listOf("echo ", "hi\n"), receivedDrafts.single().map { String(it, Charsets.UTF_8) })

            events.clear()
            receivedDrafts.clear()
            val opening2 = async {
                remote.openTerminal("short", object : TermListener {
                    override fun onFrame(frame: TerminalDeliveredFrame) {}
                    override fun onClose(reason: MessageText) { events.add("close") }
                    override fun onUnsentInputDrafts(drafts: List<ByteArray>) {
                        events.add("drafts")
                        receivedDrafts.add(drafts)
                    }
                })
            }
            runCurrent()
            val open2 = openEffects.last()
            sockets.last().second.onOpen(sockets.last().first, okResp)
            runCurrent()
            remote.coreHost.onTerminalStateChanged(
                TerminalStateChangedEffect.newBuilder()
                    .setOpId(open2.opId)
                    .setStreamId(open2.streamId)
                    .setOpenSettled(true)
                    .setOpenOk(true)
                    .build(),
            )
            opening2.await()

            remote.coreHost.onTerminalStateChanged(
                TerminalStateChangedEffect.newBuilder()
                    .setOpId(open2.opId)
                    .setStreamId(open2.streamId)
                    .setState(TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_CLOSED)
                    .addUnsentInputDrafts(ByteString.copyFromUtf8("tail"))
                    .build(),
            )
            assertEquals(listOf("drafts", "close"), events)
            assertEquals(listOf("tail"), receivedDrafts.single().map { String(it, Charsets.UTF_8) })
        } finally { remote.close(); runCurrent(); peer.close() }
    }

    @Test fun openFailureRejectsWithoutCallingOnClose() = runTest {
        val peer = ColdOpenPeer(ColdOpenFixture(2), this)
        peer.before = { name, _ -> if (name == "Forward") awaitCancellation() }
        val sockets = mutableListOf<Pair<Socket, WebSocketListener>>()
        val factory = WebSocket.Factory { request, listener ->
            if (request.url.encodedPath != "/v1/term") peer.newWebSocket(request, listener)
            else Socket(request).also { sockets.add(it to listener) }
        }
        val remote = peer.remote(sockets = factory)
        val openEffects = mutableListOf<TerminalOpenSocketEffect>()
        val origOpen = remote.coreHost.onTerminalOpenSocket
        remote.coreHost.onTerminalOpenSocket = { eff ->
            openEffects.add(eff)
            origOpen(eff)
        }
        try {
            remote.start(); runCurrent()
            var closes = 0
            val opening = async {
                runCatching {
                    remote.openTerminal("short", object : TermListener {
                        override fun onFrame(frame: TerminalDeliveredFrame) { fail("unexpected frame") }
                        override fun onClose(reason: MessageText) { closes++ }
                    })
                }
            }
            runCurrent()
            val openEff = openEffects.last()
            remote.coreHost.onTerminalStateChanged(
                TerminalStateChangedEffect.newBuilder()
                    .setOpId(openEff.opId)
                    .setStreamId(openEff.streamId)
                    .setState(TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_CLOSED)
                    .setReason(TerminalStateReason.TERMINAL_STATE_REASON_NOT_FOUND)
                    .setOpenSettled(true)
                    .setOpenOk(false)
                    .setOpenError(io.github.lewin671.remoteagent.core.proto.Text.newBuilder().setLiteral("session missing"))
                    .build(),
            )
            val err = opening.await().exceptionOrNull()
            assertTrue("expected TerminalOpenException(NOT_FOUND), got $err", err is TerminalOpenException && err.reason == TerminalStateReason.TERMINAL_STATE_REASON_NOT_FOUND)
            assertEquals("open failure must not trigger listener.onClose", 0, closes)
        } finally { remote.close(); runCurrent(); peer.close() }
    }

    @Test fun factoryFailureReleasesReader() = checkFailure("factory")
    @Test fun socketFailureReleasesReader() = checkFailure("failure")
    @Test fun earlyClosureReleasesReader() = checkFailure("closed")
    @Test fun invalidCommandResultReleasesReader() = checkFailure("command")
    @Test fun cancellationWhileOpeningReleasesReader() = checkFailure("cancel-open")
    @Test fun cancellationDuringCommandReleasesReader() = checkFailure("cancel-command")
    @Test fun openTimeoutReleasesReader() = checkFailure("timeout")
}
