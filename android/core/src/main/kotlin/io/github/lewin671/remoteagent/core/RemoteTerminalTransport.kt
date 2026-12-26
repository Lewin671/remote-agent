package io.github.lewin671.remoteagent.core

import com.google.protobuf.ByteString
import io.github.lewin671.remoteagent.core.proto.SessionImageLoadStatus
import io.github.lewin671.remoteagent.core.proto.TerminalCloseSocketEffect
import io.github.lewin671.remoteagent.core.proto.TerminalDeliverOutputEffect
import io.github.lewin671.remoteagent.core.proto.TerminalDeliveredFrame
import io.github.lewin671.remoteagent.core.proto.TerminalHistoryInput
import io.github.lewin671.remoteagent.core.proto.TerminalLifecycleState
import io.github.lewin671.remoteagent.core.proto.TerminalOpenSocketEffect
import io.github.lewin671.remoteagent.core.proto.TerminalRelaySendEffect
import io.github.lewin671.remoteagent.core.proto.TerminalResizeInput
import io.github.lewin671.remoteagent.core.proto.TerminalStateChangedEffect
import io.github.lewin671.remoteagent.core.proto.TerminalStateReason
import io.github.lewin671.remoteagent.core.transport.FrameListener
import io.github.lewin671.remoteagent.core.transport.FrameStream
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext

internal class PendingTerminalOpen(
    val onOpenSocket: (TerminalOpenSocketEffect) -> Unit,
    val onStateChanged: (TerminalStateChangedEffect) -> Unit,
)

internal class ActiveTerminalStream(
    val onRelaySend: (TerminalRelaySendEffect) -> Unit,
    val onOpenSocket: (TerminalOpenSocketEffect) -> Unit,
    val onCloseSocket: (TerminalCloseSocketEffect) -> Unit,
    val onDeliver: (TerminalDeliverOutputEffect) -> Unit,
    val onStateChanged: (TerminalStateChangedEffect) -> Unit,
)

internal suspend fun Remote.fetchImageInternal(sid: String, imageId: String): Remote.ImageResult = withContext(dispatcher) {
    ensureSecurityConfigured()
    val cacheKey = "$sid/$imageId"
    val cachedBytes = runCatchingCancellable { cache?.image(cacheKey) }.getOrNull()
    val res = coreHost.fetchSessionImage(
        sessionId = sid,
        imageId = imageId,
        cachedEnvelope = cachedBytes,
        machineId = sessionMachineId(sid),
    )
    if (res.status == SessionImageLoadStatus.SESSION_IMAGE_LOAD_STATUS_OK) {
        if (!closed && !res.cacheEnvelopeBytes.isEmpty) {
            val envBytes = res.cacheEnvelopeBytes.toByteArray()
            enqueueCacheOp { runCatchingCancellable { cache?.putImage(cacheKey, envBytes) } }
        }
        Remote.ImageResult.Loaded(
            data = res.data,
            format = res.format,
            width = res.width,
            height = res.height,
        )
    } else {
        Remote.ImageResult.Unavailable(coreTextToMessageText(res.noteText), res.canRetry)
    }
}

internal suspend fun Remote.reportImageFetchFailureInternal(
    sid: String,
    imageId: String,
    online: Boolean,
    reason: String,
): Remote.ImageResult.Unavailable = withContext(dispatcher) {
    val res = coreHost.fetchSessionImage(
        sessionId = sid,
        imageId = imageId,
        machineId = sessionMachineId(sid),
        shellStatus = SessionImageLoadStatus.SESSION_IMAGE_LOAD_STATUS_ERROR,
        shellErrorCode = if (online) "" else "offline",
        shellErrorReason = if (online) reason else "",
    )
    Remote.ImageResult.Unavailable(coreTextToMessageText(res.noteText), res.canRetry)
}

internal suspend fun Remote.openTerminalInternal(sid: String, listener: TermListener, terminalId: String): TermConn {
    if (this.closed) throw MessageException(UiMessages.terminalAndroidClosed().messageText())
    ensureSecurityConfigured()
    if (this.closed) throw MessageException(UiMessages.terminalAndroidClosed().messageText())
    val sessionMachineId = sessionMachineId(sid)
    val opId = nextTerminalOpId.getAndIncrement()
    val opened = CompletableDeferred<Unit>()
    val closed = AtomicBoolean(false)
    val streamIdRef = AtomicReference("")
    class LegEntry {
        @Volatile var stream: FrameStream? = null
        @Volatile var onReportClose: ((String, Boolean, Boolean) -> Unit)? = null
        val ended = AtomicBoolean(false)
        fun closeNow() {
            if (ended.compareAndSet(false, true)) {
                stream?.cancel()
            }
        }
    }
    val sockets = ConcurrentHashMap<ByteString, LegEntry>()
    val url = account.server.replaceFirst(Regex("^http"), "ws") + "/v1/term"
    val inPendingFrames = AtomicInteger(0)
    val inPendingBytes = AtomicLong(0L)
    val maxInboundFrames = AtomicInteger(512)
    val maxInboundBytes = AtomicLong(2L shl 20)
    val maxInboundFrameBytes = AtomicInteger(1 shl 20)

    fun closeSocket(legId: ByteString) {
        if (legId.isEmpty) {
            for (key in sockets.keys.toList()) {
                sockets.remove(key)?.let { entry -> runCatching { entry.closeNow() } }
            }
            return
        }
        sockets.remove(legId)?.let { entry -> runCatching { entry.closeNow() } }
    }

    val closeReasonRef = AtomicReference(TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED)
    val stream = deviceLink.openStream(stop = { reason ->
        if (closed.compareAndSet(false, true)) {
            pendingTerminalOpens.remove(opId)
            val sidStr = streamIdRef.get()
            if (sidStr.isNotEmpty()) activeTerminals.remove(sidStr)
            coreHost.terminalClose(sidStr, opId)
            val remaining = ArrayList<LegEntry>()
            for (key in sockets.keys.toList()) {
                sockets.remove(key)?.let { remaining.add(it) }
            }
            val actions = ArrayList<() -> Unit>(remaining.size + 1)
            for (entry in remaining) actions.add { entry.closeNow() }
            actions.add {
                opened.completeExceptionally(MessageException(reason ?: UiMessages.terminalAndroidClosed().messageText()))
            }
            cleanup(*actions.toTypedArray())
        }
    }, onClose = { reason -> listener.onClose(reason, closeReasonRef.get()) })

    fun finish(reason: MessageText? = null, closeReason: TerminalStateReason = TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED) {
        if (closeReason != TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED) {
            closeReasonRef.set(closeReason)
        }
        stream.end(reason)
    }

    fun reserveInbound(size: Int): Boolean {
        if (size > maxInboundFrameBytes.get() ||
            inPendingFrames.incrementAndGet() > maxInboundFrames.get() ||
            inPendingBytes.addAndGet(size.toLong()) > maxInboundBytes.get()
        ) {
            finish(UiMessages.errorsTerminalOutputBacklogReconnectForTheLatestDisplay().messageText(), TerminalStateReason.TERMINAL_STATE_REASON_OUTPUT_BACKLOG)
            return false
        }
        return true
    }

    fun openSocket(eff: TerminalOpenSocketEffect) {
        if (closed.get()) return
        if (eff.maxInboundFrames > 0) maxInboundFrames.set(eff.maxInboundFrames)
        if (eff.maxInboundBytes > 0) maxInboundBytes.set(eff.maxInboundBytes.toLong())
        if (eff.maxInboundFrameBytes > 0) maxInboundFrameBytes.set(eff.maxInboundFrameBytes)
        val sidStr = eff.streamId
        val legId = eff.legId
        val legBytes = legId.toByteArray()
        val helloBytes = eff.helloBytes.toByteArray()
        val entry = LegEntry()
        sockets.put(legId, entry)?.let { prev -> runCatching { prev.closeNow() } }
        if (closed.get()) {
            if (sockets.remove(legId, entry)) runCatching { entry.closeNow() }
            return
        }
        fun reportClose(error: String = "", transportError: Boolean = false, policyViolation: Boolean = false) {
            if (!sockets.remove(legId, entry)) return
            entry.ended.set(true)
            if (closed.get()) return
            coreHost.terminalSocket(
                streamId = sidStr,
                legId = legBytes,
                closed = true,
                policyViolation = policyViolation,
                error = error,
                transportError = transportError,
            )
        }
        entry.onReportClose = ::reportClose
        val nextWs = try {
            deviceLink.path.openStream(
                url,
                object : FrameListener() {
                    override fun onOpen(stream: FrameStream) {
                        if (closed.get() || sockets[legId] !== entry) {
                            runCatching { stream.cancel() }
                            return
                        }
                        entry.stream = stream
                        try {
                            stream.send(helloBytes)
                            coreHost.terminalSocket(sidStr, legBytes, opened = true)
                        } catch (e: Throwable) {
                            runCatching { stream.cancel() }
                            reportClose(error = e.message.orEmpty(), transportError = true)
                        }
                    }

                    override fun onFrame(stream: FrameStream, bytes: ByteArray) {
                        if (closed.get() || sockets[legId] !== entry) return
                        if (!reserveInbound(bytes.size)) return
                        coreHost.terminalInboundBytes(sidStr, bytes)
                    }

                    override fun onClosing(stream: FrameStream, code: Int) {
                        if (sockets[legId] !== entry) return
                        runCatching { stream.close() }
                        reportClose(policyViolation = code == POLICY_VIOLATION)
                    }

                    override fun onEnd(stream: FrameStream, code: Int) {
                        reportClose(policyViolation = code == POLICY_VIOLATION)
                    }

                    override fun onFailure(stream: FrameStream, error: Throwable) {
                        reportClose(error = error.message.orEmpty(), transportError = true)
                    }
                },
            )
        } catch (e: Throwable) {
            reportClose(error = e.message.orEmpty(), transportError = true)
            return
        }
        entry.stream = nextWs
        if (closed.get() || entry.ended.get() || sockets[legId] !== entry) {
            sockets.remove(legId, entry)
            runCatching { nextWs.cancel() }
        }
    }

    fun onDeliver(eff: TerminalDeliverOutputEffect) {
        if (closed.get()) return
        try {
            for (f in eff.framesList) {
                if (closed.get()) break
                if (f.kindCase != TerminalDeliveredFrame.KindCase.KIND_NOT_SET) {
                    listener.onFrame(f)
                }
            }
        } finally {
            if (eff.consumedFrames > 0) inPendingFrames.updateAndGet { maxOf(0, it - eff.consumedFrames) }
            if (eff.consumedBytes > 0) inPendingBytes.updateAndGet { maxOf(0L, it - eff.consumedBytes.toLong()) }
        }
    }

    fun onStateChanged(eff: TerminalStateChangedEffect) {
        if (closed.get()) return
        if (eff.unsentInputDraftsCount > 0) {
            val drafts = eff.unsentInputDraftsList.mapNotNull { bs ->
                if (bs.isEmpty) null else bs.toByteArray()
            }
            if (drafts.isNotEmpty()) {
                listener.onUnsentInputDrafts(drafts)
            }
        }
        if (eff.openSettled && !opened.isCompleted) {
            if (eff.openOk) {
                opened.complete(Unit)
                return
            }
            val msg = if (eff.hasOpenError()) coreTextToMessageText(eff.openError)
            else if (eff.hasReasonText()) coreTextToMessageText(eff.reasonText)
            else UiMessages.errorsTerminalConnectionClosed().messageText()
            opened.completeExceptionally(TerminalOpenException(eff.reason, msg))
            finish()
            return
        }
        when (eff.state) {
            TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_CONFIRM_INPUT ->
                listener.onConfirmRebuild(TermConfirmKind.INPUT)
            TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_CONFIRM_RESTART ->
                listener.onConfirmRebuild(TermConfirmKind.RESTART)
            TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_REBUILD -> {
                finish()
                listener.onRebuildConfirmed()
            }
            TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_CLOSED -> {
                val msg = if (eff.hasReasonText()) coreTextToMessageText(eff.reasonText)
                else UiMessages.errorsTerminalConnectionDropped().messageText()
                finish(msg, eff.reason)
            }
            TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_RECOVERING ->
                listener.onRecovering()
            TerminalLifecycleState.TERMINAL_LIFECYCLE_STATE_RECONCILED ->
                listener.onReconciled()
            else -> {}
        }
    }

    if (closed.get() || this.closed) {
        finish(UiMessages.terminalAndroidClosed().messageText())
        throw MessageException(UiMessages.terminalAndroidClosed().messageText())
    }
    pendingTerminalOpens[opId] = PendingTerminalOpen(
        onOpenSocket = { eff ->
            if (!closed.get()) {
                streamIdRef.set(eff.streamId)
                pendingTerminalOpens.remove(opId)
                activeTerminals[eff.streamId] = ActiveTerminalStream(
                    onRelaySend = { sendEff ->
                        if (!closed.get()) {
                            val entry = sockets[sendEff.legId]
                            val ws = entry?.stream
                            if (entry != null && ws != null) {
                                try {
                                    ws.send(sendEff.sealedEnvelope.toByteArray())
                                } catch (e: Throwable) {
                                    runCatching { entry.closeNow() }
                                    entry.onReportClose?.invoke(e.message.orEmpty(), true, false)
                                }
                            }
                        }
                    },
                    onOpenSocket = ::openSocket,
                    onCloseSocket = { closeEff -> closeSocket(closeEff.legId) },
                    onDeliver = ::onDeliver,
                    onStateChanged = ::onStateChanged,
                )
                openSocket(eff)
            }
        },
        onStateChanged = ::onStateChanged,
    )
    if (closed.get() || this.closed) {
        pendingTerminalOpens.remove(opId)
        finish(UiMessages.terminalAndroidClosed().messageText())
        throw MessageException(UiMessages.terminalAndroidClosed().messageText())
    }

    try {
        coreHost.terminalOpen(opId, sid, sessionMachineId, terminalId)
        opened.await()
        currentCoroutineContext().ensureActive()
        if (closed.get()) throw MessageException(UiMessages.terminalAndroidClosed().messageText())
        val sidStr = streamIdRef.get()
        return TermConn(
            sendInputAction = { data ->
                if (!closed.get() && sidStr.isNotEmpty()) {
                    coreHost.terminalInput { streamId = sidStr; input = ByteString.copyFrom(data) }
                }
            },
            sendResizeAction = { cols, rows, fit ->
                if (!closed.get() && sidStr.isNotEmpty()) {
                    coreHost.terminalInput {
                        streamId = sidStr
                        resize = TerminalResizeInput.newBuilder().setCols(cols).setRows(rows).setFit(fit).build()
                    }
                }
            },
            sendHistoryAction = { requestId, cursor ->
                if (!closed.get() && sidStr.isNotEmpty()) {
                    coreHost.terminalInput {
                        streamId = sidStr
                        history = TerminalHistoryInput.newBuilder().setRequestId(requestId).setCursor(cursor).build()
                    }
                }
            },
            closeLocal = { finish() },
        ).apply {
            confirmRebuildAction = { if (!closed.get() && sidStr.isNotEmpty()) coreHost.terminalConfirmRebuild(sidStr) }
        }
    } catch (e: Throwable) {
        finish()
        throw e
    }
}
