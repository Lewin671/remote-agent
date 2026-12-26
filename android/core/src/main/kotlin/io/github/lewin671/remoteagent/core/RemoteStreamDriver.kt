package io.github.lewin671.remoteagent.core

import io.github.lewin671.remoteagent.core.proto.StreamCloseReason
import io.github.lewin671.remoteagent.core.proto.StreamClosedEvent
import io.github.lewin671.remoteagent.core.transport.FrameListener
import io.github.lewin671.remoteagent.core.transport.FrameStream
import io.github.lewin671.remoteagent.core.transport.isDirectSignalServerFrame
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.launch

internal const val STREAM_PING_SECONDS = 20L
private const val STREAM_FRAME_BYTES = 2 * 1024 * 1024
// Frames now wait for Core to process each one (so the direct-signal lane can overtake them), so
// a catch-up burst queues here: match the iOS budget so large histories do not overflow the leg.
private const val STREAM_QUEUE_BYTES = 32L * 1024 * 1024
private const val STREAM_SIGNAL_QUEUE_FRAMES = 64
private const val STREAM_SIGNAL_QUEUE_BYTES = 4L * 1024 * 1024
internal const val POLICY_VIOLATION = 1008

internal class ActiveStreamLeg(val legId: Long) {
    @Volatile var socket: FrameStream? = null
    @Volatile var job: Job? = null
    var detached: Boolean = false
}

internal suspend fun Remote.openStreamLegInternal(
    legId: Long,
    helloFrame: ByteArray,
    onRawFrame: suspend (Long, ByteArray) -> Unit,
    onClosed: (StreamClosedEvent) -> Unit,
) {
    if (this.closed) return
    if (helloFrame.isEmpty()) {
        closeStreamLeg(0L)
        onClosed(
            StreamClosedEvent.newBuilder()
                .setLegId(legId)
                .setReason(StreamCloseReason.STREAM_CLOSE_REASON_TRANSPORT_ERROR)
                .build(),
        )
        return
    }
    val url = account.server.replaceFirst(Regex("^http"), "ws") + "/v1/stream"
    val queuedBytes = AtomicLong()
    val frames = Channel<ByteArray>(frameQueue, onUndeliveredElement = { queuedBytes.addAndGet(-it.size.toLong()) })
    val signalQueuedBytes = AtomicLong()
    val signalFrames = Channel<ByteArray>(STREAM_SIGNAL_QUEUE_FRAMES, onUndeliveredElement = { signalQueuedBytes.addAndGet(-it.size.toLong()) })
    val leg = ActiveStreamLeg(legId)
    val overflowed = AtomicBoolean(false)
    val closeCode = AtomicInteger(0)
    val streamError = AtomicReference<Throwable?>(null)

    val prevLeg = synchronized(streamLock) {
        if (this.closed) return
        val prev = activeLeg
        if (prev != null) {
            prev.detached = true
            prev.socket?.let { directExecutor.detachLeg(it) }
        }
        activeLeg = leg
        prev
    }
    prevLeg?.let { old ->
        old.job?.cancel()
        old.socket?.cancel()
    }

    val listener = object : FrameListener() {
        override fun onOpen(stream: FrameStream) {
            val valid = synchronized(streamLock) {
                if (this@openStreamLegInternal.closed || leg.detached || activeLeg !== leg) {
                    false
                } else if (leg.socket != null && leg.socket !== stream) {
                    false
                } else {
                    if (leg.socket == null) leg.socket = stream
                    true
                }
            }
            if (!valid) {
                stream.cancel()
                return
            }
            if (helloFrame.isEmpty()) {
                streamError.compareAndSet(null, IllegalStateException("missing_hello_frame"))
                cleanup({ stream.cancel() }, { frames.close() }, { signalFrames.close() })
                return
            }
            stream.send(helloFrame)
            val attached = synchronized(streamLock) {
                if (!this@openStreamLegInternal.closed && !leg.detached && activeLeg === leg && leg.socket === stream) {
                    directExecutor.attachLeg(stream)
                    true
                } else {
                    directExecutor.detachLeg(stream)
                    false
                }
            }
            if (!attached) {
                stream.cancel()
            }
        }

        override fun onFrame(stream: FrameStream, bytes: ByteArray) {
            if (isDirectSignalServerFrame(bytes)) {
                if (signalQueuedBytes.addAndGet(bytes.size.toLong()) <= STREAM_SIGNAL_QUEUE_BYTES) {
                    if (signalFrames.trySend(bytes).isFailure) {
                        signalQueuedBytes.addAndGet(-bytes.size.toLong())
                    }
                } else {
                    signalQueuedBytes.addAndGet(-bytes.size.toLong())
                }
                return
            }
            fun dropStream() {
                overflowed.set(true)
                cleanup({ stream.cancel() }, { frames.close() }, { signalFrames.close() })
            }
            if (bytes.size > STREAM_FRAME_BYTES) {
                dropStream()
                return
            }
            if (queuedBytes.addAndGet(bytes.size.toLong()) > STREAM_QUEUE_BYTES) {
                queuedBytes.addAndGet(-bytes.size.toLong())
                dropStream()
                return
            }
            if (frames.trySend(bytes).isFailure) {
                queuedBytes.addAndGet(-bytes.size.toLong())
                dropStream()
            }
        }

        override fun onClosing(stream: FrameStream, code: Int) {
            closeCode.compareAndSet(0, code)
            cleanup({ stream.close() }, { frames.close() }, { signalFrames.close() })
        }

        override fun onEnd(stream: FrameStream, code: Int) {
            closeCode.compareAndSet(0, code)
            cleanup({ frames.close() }, { signalFrames.close() })
        }

        override fun onFailure(stream: FrameStream, error: Throwable) {
            streamError.compareAndSet(null, error)
            cleanup({ frames.close() }, { signalFrames.close() })
        }
    }

    val socket = deviceLink.path.openStream(url, listener)
    // Registered as the active leg before it runs: a stream that fails at once
    // must still find itself current and report its close to Core.
    val legJob = scope.launch(start = CoroutineStart.LAZY) {
        var notifyClose = true
        val signalJob = launch(directDispatcher) {
            for (raw in signalFrames) {
                ensureActive()
                signalQueuedBytes.addAndGet(-raw.size.toLong())
                onRawFrame(legId, raw)
            }
        }
        try {
            for (raw in frames) {
                ensureActive()
                queuedBytes.addAndGet(-raw.size.toLong())
                if (overflowed.get()) break
                onRawFrame(legId, raw)
            }
        } catch (e: CancellationException) {
            notifyClose = false
            throw e
        } catch (e: Exception) {
            streamError.compareAndSet(null, e)
        } finally {
            cleanup({ signalJob.cancel() }, { signalFrames.cancel() })
            val wasCurrent = synchronized(streamLock) {
                leg.detached = true
                directExecutor.detachLeg(socket)
                if (activeLeg === leg) {
                    activeLeg = null
                    true
                } else {
                    false
                }
            }
            cleanup({ socket.cancel() }, { frames.cancel() })
            if (notifyClose && wasCurrent) {
                val code = closeCode.get()
                val err = streamError.get()
                val reason = when {
                    overflowed.get() -> StreamCloseReason.STREAM_CLOSE_REASON_BACKLOG_OVERFLOW
                    code == POLICY_VIOLATION -> StreamCloseReason.STREAM_CLOSE_REASON_POLICY_VIOLATION
                    err != null && unresolvedHost(err) -> StreamCloseReason.STREAM_CLOSE_REASON_UNRESOLVED_HOST
                    err is java.io.InterruptedIOException -> StreamCloseReason.STREAM_CLOSE_REASON_TIMEOUT
                    err != null -> StreamCloseReason.STREAM_CLOSE_REASON_TRANSPORT_ERROR
                    else -> StreamCloseReason.STREAM_CLOSE_REASON_DISCONNECTED
                }
                onClosed(
                    StreamClosedEvent.newBuilder()
                        .setLegId(legId)
                        .setReason(reason)
                        .setWsCloseCode(if (code > 0) code else 0)
                        .build(),
                )
            }
        }
    }

    val stillActive = synchronized(streamLock) {
        if (this.closed || leg.detached || activeLeg !== leg) {
            false
        } else {
            leg.socket = socket
            leg.job = legJob
            true
        }
    }
    if (!stillActive) {
        directExecutor.detachLeg(socket)
        legJob.cancel()
        socket.cancel()
        cleanup({ frames.cancel() }, { signalFrames.cancel() })
        return
    }
    legJob.start()
}

internal fun Remote.closeStreamLeg(legId: Long) {
    val toClose = synchronized(streamLock) {
        val cur = activeLeg
        if (cur != null && (legId == 0L || cur.legId == legId)) {
            cur.detached = true
            activeLeg = null
            cur.socket?.let { directExecutor.detachLeg(it) }
            cur
        } else {
            null
        }
    }
    toClose?.let {
        it.job?.cancel()
        it.socket?.cancel()
    }
}
