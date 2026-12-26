package io.github.lewin671.remoteagent.term

import android.os.Handler
import android.os.Looper
import android.util.Log
import android.view.KeyEvent
import android.view.MotionEvent
import com.termux.terminal.TerminalSession
import com.termux.terminal.TerminalSessionClient
import com.termux.view.TerminalView
import com.termux.view.TerminalViewClient
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.TermConfirmKind
import io.github.lewin671.remoteagent.core.TermConn
import io.github.lewin671.remoteagent.core.TermListener
import io.github.lewin671.remoteagent.core.TerminalOpenException
import io.github.lewin671.remoteagent.core.proto.TerminalDeliveredFrame
import io.github.lewin671.remoteagent.core.proto.TerminalHistoryEventKind
import io.github.lewin671.remoteagent.core.proto.TerminalStateReason
import io.github.lewin671.remoteagent.core.proto.TerminalStreamEventKind
import io.github.lewin671.remoteagent.core.proto.TerminalUiOp
import io.github.lewin671.remoteagent.core.proto.TerminalUiPhase
import io.github.lewin671.remoteagent.ui.displayError
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch
import java.io.ByteArrayOutputStream
import java.util.concurrent.atomic.AtomicInteger

/**
 * A session's terminal: a Termux emulator fed by the remote byte stream
 * (architecture §11, §15). The emulator keeps the tmux window's size; the
 * keyboard, rotation and the view's own size never change it. Only "fit"
 * resizes the tmux window, and each connection fits once on its own. Non-hot-path
 * UI state (cards, toolbar copy, fit tracking, resized timer, drafts) lives in clientcore.
 */
class RemoteTerminal(
    private val remote: Remote,
    private val sessionId: String,
    private val scope: CoroutineScope,
) {
    private val main = Handler(Looper.getMainLooper())
    private val terminalId = "term-${nextId.getAndIncrement()}"
    private val _history = MutableStateFlow(TerminalHistoryState())
    val history: StateFlow<TerminalHistoryState> = _history
    val ui: TerminalUiState get() = _history.value.ui
    private var unsubReopen: (() -> Unit)? = null
    private var unsubHistoryReq: (() -> Unit)? = null
    private var unsubHistoryUpd: (() -> Unit)? = null
    @Volatile private var active = false
    @Volatile private var liveNotified = false

    private fun sendUi(
        op: TerminalUiOp,
        sessionId: String = "",
        cols: Int = 0,
        rows: Int = 0,
        drafts: List<ByteArray> = emptyList(),
    ) {
        remote.coreHost.sendTerminalStream(
            terminalId,
            TerminalStreamEventKind.TERMINAL_STREAM_EVENT_KIND_UNSPECIFIED,
            false,
            uiOp = op,
            sessionId = sessionId,
            cols = cols,
            rows = rows,
            unsentDrafts = drafts,
        )
    }

    init {
        active = true
        ensureReopenSubscription()
        unsubHistoryReq = remote.coreHost.onTerminalHistorySendRequest(terminalId) { req ->
            main.post { conn?.sendHistory(req.requestId, req.cursor) }
        }
        unsubHistoryUpd = remote.coreHost.onTerminalHistoryUpdated(terminalId) { upd ->
            _history.value = _history.value.applyUpdate(upd)
        }
        sendUi(TerminalUiOp.TERMINAL_UI_OP_ATTACH, sessionId = sessionId)
    }

    private val isLive: Boolean get() = conn != null && pictured && !recovering && !confirming && liveNotified

    fun openHistory() {
        if (!isLive) return
        remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_OPEN)
    }

    fun loadEarlierHistory() {
        if (!isLive) return
        remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_LOAD_EARLIER)
    }

    fun retryHistory() {
        if (!isLive) return
        remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_RETRY)
    }

    fun closeHistory(onClosed: (() -> Unit)? = null) {
        remote.coreHost.sendTerminalHistory(
            terminalId,
            TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_CLOSE,
            onProcessed = onClosed?.let { cb -> { main.post(cb) } },
        )
    }

    internal fun receiveUnsentInputDrafts(drafts: List<ByteArray>) {
        if (drafts.any { it.isNotEmpty() }) sendUi(TerminalUiOp.TERMINAL_UI_OP_DRAFTS, drafts = drafts)
    }

    fun dismissUnsentDraft() = sendUi(TerminalUiOp.TERMINAL_UI_OP_DRAFTS)

    fun toggleDetails() = sendUi(TerminalUiOp.TERMINAL_UI_OP_TOGGLE_DETAILS)

    /** The tmux window's size, from the latest snapshot. */
    private val _size = MutableStateFlow(0 to 0)
    val size: StateFlow<Pair<Int, Int>> = _size

    /** Columns and rows the view has room for at a readable size, for "fit". */
    var fitSize: Pair<Int, Int> = 0 to 0

    var view: TerminalView? = null
    private var conn: TermConn? = null

    /** This connection's first snapshot is on the screen. */
    private var pictured = false
    /** Any snapshot has ever been drawn on this terminal instance. */
    private var frameSeen = false
    /** Structured close reason reported by Core's terminal pipe for the current stream. */
    @Volatile private var streamCloseReason = TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED
    /** Core reported RECOVERING (both legs dropped during bounded recovery); cleared on RECONCILED or fresh snapshot. */
    private var recovering = false
    private var confirming = false
    private var job: Job? = null
    private var jobGen = 0
    private var generation = 0

    /** This connection has yet to fit on its own; never again once "还原" was chosen here. */
    private var autoFit = false
    private var released = false
    private var frames = TerminalFrames(MAX_BACKLOG)

    val session = TerminalSession(10000, SessionClient(), object : TerminalSession.Sink {
        override fun onInput(data: ByteArray) = send(data)
        override fun onViewSize(columns: Int, rows: Int) {}
    })

    /**
     * Resumes from background PAUSED state by delegating to Core (`UI_OP_RESUME`).
     * Never self-opens during CONNECTING / RECONNECTING / WAITING_MACHINE so Core's
     * backoff, stability window, and shared reopen budget remain the single source of truth.
     */
    fun connectIfNeeded() {
        if (confirming || ui.phase != TerminalUiPhase.TERMINAL_UI_PHASE_PAUSED) return
        if (conn != null || job?.isActive == true) return
        active = true
        ensureReopenSubscription()
        sendUi(TerminalUiOp.TERMINAL_UI_OP_RESUME)
    }

    fun connect() {
        active = true
        ensureReopenSubscription()
        liveNotified = false
        confirming = false
        recovering = false
        job?.cancel()
        job = null
        val previous = conn
        conn = null
        generation++
        frames.close()
        previous?.close()
        remote.coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.TERMINAL_STREAM_EVENT_KIND_MANUAL_RECONNECT, false)
    }

    private fun ensureReopenSubscription() {
        if (unsubReopen == null) {
            unsubReopen = remote.coreHost.onTerminalReopen(terminalId) {
                main.post { if (active && conn == null) openAttempt() }
            }
        }
    }

    private fun reportClosed(
        opened: Boolean,
        reason: String = "",
        isKey: Boolean = false,
        closeReason: TerminalStateReason = TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED,
    ) {
        val wasOpened = opened || liveNotified
        liveNotified = false
        val framed = frameSeen || pictured
        if (active) {
            remote.coreHost.sendTerminalStream(
                terminalId,
                TerminalStreamEventKind.TERMINAL_STREAM_EVENT_KIND_CLOSED,
                wasOpened,
                reason = reason,
                reasonIsKey = isKey,
                closeReason = closeReason,
                frameReceived = framed,
            )
        } else if (reason.isNotEmpty() || closeReason != TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED) {
            remote.coreHost.sendTerminalStream(
                terminalId,
                TerminalStreamEventKind.TERMINAL_STREAM_EVENT_KIND_CLOSED,
                false,
                reason = reason,
                reasonIsKey = isKey,
                closeReason = closeReason,
                frameReceived = framed,
            )
        }
    }

    private fun openAttempt() {
        remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_CLOSE)
        val reach = ui
        if (reach.hasUi && (!reach.online || reach.phase == TerminalUiPhase.TERMINAL_UI_PHASE_ENDED)) {
            return
        }
        active = true
        ensureReopenSubscription()
        liveNotified = false
        confirming = false
        streamCloseReason = TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED
        job?.cancel()
        job = null
        val previous = conn
        conn = null
        val gen = ++generation
        frames.close()
        previous?.close()
        val queue = TerminalFrames(MAX_BACKLOG)
        frames = queue
        fun flush() {
            if (gen != generation) return
            val (batch, more) = queue.drain()
            applyBatch(gen, batch)
            if (more && gen == generation) main.postDelayed({ flush() }, FRAME_INTERVAL_MS)
        }
        fun enqueue(frame: TerminalDeliveredFrame) {
            when (queue.offer(frame)) {
                TerminalFrames.Offer.SCHEDULE -> main.postDelayed({ flush() }, FRAME_INTERVAL_MS)
                TerminalFrames.Offer.OVERFLOW -> main.post {
                    if (gen == generation) {
                        closeDisconnected(
                            "errors.terminal_output_backlog_reconnect_for_the_latest_display",
                            isKey = true,
                            closeReason = TerminalStateReason.TERMINAL_STATE_REASON_OUTPUT_BACKLOG,
                        )
                    }
                }
                else -> {}
            }
        }
        sendUi(TerminalUiOp.TERMINAL_UI_OP_CONNECTING)
        pictured = false
        recovering = false
        autoFit = !released
        jobGen = gen
        job = scope.launch {
            try {
                val c = remote.openTerminal(sessionId, object : TermListener {
                    override fun onFrame(frame: TerminalDeliveredFrame) = enqueue(frame)

                    override fun onClose(reason: io.github.lewin671.remoteagent.core.MessageText) {
                        onClose(reason, TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED)
                    }

                    override fun onClose(reason: io.github.lewin671.remoteagent.core.MessageText, closeReason: TerminalStateReason) {
                        if (closeReason != TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED) {
                            streamCloseReason = closeReason
                        }
                        enqueue(TerminalDeliveredFrame.newBuilder().setClosed(io.github.lewin671.remoteagent.ui.sessionText(reason)).build())
                    }

                    override fun onConfirmRebuild(kind: TermConfirmKind) {
                        main.post {
                            if (gen == generation && !isTerminalClosedPhase(ui.phase)) {
                                recovering = false
                                confirming = true
                                sendUi(
                                    if (kind == TermConfirmKind.RESTART) TerminalUiOp.TERMINAL_UI_OP_CONFIRM_RESTART
                                    else TerminalUiOp.TERMINAL_UI_OP_CONFIRM_INPUT,
                                )
                            }
                        }
                    }

                    override fun onRebuildConfirmed() {
                        main.post {
                            if (gen == generation && active) {
                                recovering = false
                                confirming = false
                                openAttempt()
                            }
                        }
                    }

                    override fun onRecovering() {
                        main.post { if (gen == generation) handleRecovering() }
                    }

                    override fun onReconciled() {
                        main.post { if (gen == generation) handleReconciled() }
                    }

                    override fun onUnsentInputDrafts(drafts: List<ByteArray>) {
                        main.post { if (gen == generation) receiveUnsentInputDrafts(drafts) }
                    }
                }, terminalId)
                if (gen == generation) { conn = c; goLive() } else c.close()
            } catch (e: Exception) {
                if (e is kotlinx.coroutines.CancellationException) throw e
                if (gen == generation) {
                    val cr = (e as? TerminalOpenException)?.reason ?: TerminalStateReason.TERMINAL_STATE_REASON_UNSPECIFIED
                    reportClosed(false, displayError(e), closeReason = cr)
                }
            } finally {
                if (jobGen == gen) job = null
            }
        }
    }

    /** Concatenate adjacent output only; snapshots and closes retain their position. */
    private fun applyBatch(gen: Int, batch: List<TerminalDeliveredFrame>) {
        val output = ByteArrayOutputStream()
        fun flushOutput() {
            if (output.size() == 0) return
            val bytes = output.toByteArray()
            session.append(bytes, bytes.size)
            output.reset()
        }
        for (frame in batch) {
            if (gen != generation) break
            if (frame.kindCase == TerminalDeliveredFrame.KindCase.OUTPUT) frame.output.writeTo(output)
            else { flushOutput(); apply(frame) }
        }
        flushOutput()
    }

    private fun apply(f: TerminalDeliveredFrame) {
        when (f.kindCase) {
            TerminalDeliveredFrame.KindCase.SNAPSHOT -> {
                recovering = false
                val s = f.snapshot
                session.snapshot(s.cols, s.rows, s.data.toByteArray())
                _size.value = s.cols to s.rows
                sendUi(TerminalUiOp.TERMINAL_UI_OP_SNAPSHOT_DIMS, cols = s.cols, rows = s.rows)
                pictured = true
                frameSeen = true
                goLive()
            }
            // The daemon says why before it hangs up; the end of the connection that follows says less.
            TerminalDeliveredFrame.KindCase.CLOSED -> {
                recovering = false
                remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_DISCONNECTED)
                if (!isTerminalClosedPhase(ui.phase)) {
                    val opened = conn != null
                    val reason = f.closed.ifEmpty { "terminal.android_closed" }
                    val isKey = f.closed.isEmpty()
                    val cr = streamCloseReason
                    generation++
                    frames.close()
                    job?.cancel()
                    job = null
                    val previous = conn
                    conn = null
                    previous?.close()
                    if (opened) {
                        val gen = generation
                        main.post { if (gen == generation) reportClosed(true, reason, isKey, cr) }
                    } else {
                        reportClosed(false, reason, isKey, cr)
                    }
                }
            }
            else -> {}
        }
    }

    fun send(data: ByteArray) {
        if (!isLive || _history.value.visible) return
        conn?.sendInput(data)
    }

    fun sendText(s: String) = send(s.toByteArray())

    /** Resizes the tmux window to this screen, or lets it follow the attached terminals again. */
    fun toggleFit() {
        val c = conn ?: return
        if (ui.fitted) {
            c.sendResize(0, 0, false)
            sendUi(TerminalUiOp.TERMINAL_UI_OP_FIT)
            released = true
        } else {
            released = false
            fitToScreen()
        }
    }

    private fun isTerminalClosedPhase(phase: TerminalUiPhase): Boolean =
        phase == TerminalUiPhase.TERMINAL_UI_PHASE_FAILED ||
            phase == TerminalUiPhase.TERMINAL_UI_PHASE_ENDED ||
            phase == TerminalUiPhase.TERMINAL_UI_PHASE_WAITING_MACHINE ||
            phase == TerminalUiPhase.TERMINAL_UI_PHASE_PAUSED

    private fun closeDisconnected(
        reason: String = "errors.terminal_connection_dropped",
        isKey: Boolean = true,
        closeReason: TerminalStateReason = TerminalStateReason.TERMINAL_STATE_REASON_DROPPED,
        force: Boolean = false,
    ) {
        if (!force && (confirming || ui.phase == TerminalUiPhase.TERMINAL_UI_PHASE_CONFIRM_REBUILD)) return
        if (isTerminalClosedPhase(ui.phase) && conn == null && job?.isActive != true) return
        val wasOpened = conn != null || liveNotified
        recovering = false
        liveNotified = false
        generation++
        frames.close()
        job?.cancel()
        job = null
        remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_DISCONNECTED)
        val previous = conn
        conn = null
        previous?.close()
        reportClosed(wasOpened, reason, isKey, closeReason)
    }

    internal fun handleRecovering() {
        if (confirming || isTerminalClosedPhase(ui.phase) || ui.phase == TerminalUiPhase.TERMINAL_UI_PHASE_CONFIRM_REBUILD) return
        recovering = true
        if (!ui.online && !ui.waiting) {
            closeDisconnected()
        } else if (ui.phase == TerminalUiPhase.TERMINAL_UI_PHASE_LIVE || liveNotified) {
            sendUi(TerminalUiOp.TERMINAL_UI_OP_RECOVERING)
        }
    }

    internal fun handleReconciled() {
        recovering = false
        if (pictured && conn != null) {
            liveNotified = false
            goLive()
        }
    }

    /**
     * The first snapshot and the connection arrive in either order: the
     * snapshot can be here before the opening command has answered. Live,
     * and fitted, once both are here; until then keys would go nowhere.
     */
    private fun goLive() {
        if (!pictured || conn == null || recovering) return
        if (!liveNotified) {
            liveNotified = true
            remote.coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.TERMINAL_STREAM_EVENT_KIND_LIVE, true, frameReceived = true)
        }
        fitOnOpen()
    }

    private fun fitOnOpen() {
        if (autoFit && fitToScreen()) autoFit = false
    }

    /** Explicit user font changes may refit an already fitted window. */
    fun fitToScreen(): Boolean {
        if (!isLive) return false
        val c = conn ?: return false
        val (cols, rows) = fitSize
        if (cols < 20 || rows < 5) return false
        c.sendResize(cols, rows, true)
        sendUi(TerminalUiOp.TERMINAL_UI_OP_FIT, cols = cols, rows = rows)
        return true
    }

    fun confirmRebuild() {
        confirming = false
        dismissUnsentDraft()
        conn?.confirmRebuild()
    }

    fun closeFromConfirm() {
        confirming = false
        dismissUnsentDraft()
        closeDisconnected(
            reason = "errors.terminal_connection_canceled",
            isKey = true,
            closeReason = TerminalStateReason.TERMINAL_STATE_REASON_CANCELED,
            force = true,
        )
    }

    internal fun handleOffline() {
        closeDisconnected()
    }

    private fun stopTransport() {
        active = false
        liveNotified = false
        recovering = false
        confirming = false
        unsubReopen?.invoke()
        unsubReopen = null
        generation++
        frames.close()
        job?.cancel()
        job = null
        val previous = conn
        conn = null
        previous?.close()
    }

    fun close() {
        sendUi(TerminalUiOp.TERMINAL_UI_OP_PAUSED)
        remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_DISCONNECTED)
        stopTransport()
    }

    fun dispose() {
        unsubHistoryReq?.invoke()
        unsubHistoryReq = null
        unsubHistoryUpd?.invoke()
        unsubHistoryUpd = null
        view = null
        onScreen = null
        main.removeCallbacksAndMessages(null)
        remote.coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.TERMINAL_STREAM_EVENT_KIND_DISPOSED, false)
        remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_DISPOSED)
        stopTransport()
    }

    private inner class SessionClient : TerminalSessionClient {
        override fun onTextChanged(changedSession: TerminalSession) {
            view?.onScreenUpdated()
            onScreen?.invoke()
        }
        override fun onTitleChanged(changedSession: TerminalSession) {}
        override fun onSessionFinished(finishedSession: TerminalSession) {}
        override fun onCopyTextToClipboard(session: TerminalSession, text: String) {
            val cm = RaApp.instance.getSystemService(android.content.ClipboardManager::class.java)
            cm.setPrimaryClip(android.content.ClipData.newPlainText("terminal", text))
        }
        override fun onPasteTextFromClipboard(session: TerminalSession?) {
            val cm = RaApp.instance.getSystemService(android.content.ClipboardManager::class.java)
            val t = cm.primaryClip?.getItemAt(0)?.coerceToText(RaApp.instance)?.toString() ?: return
            sendText(t)
        }
        override fun onBell(session: TerminalSession) {}
        override fun onColorsChanged(session: TerminalSession) {}
        override fun onTerminalCursorStateChange(state: Boolean) {}
        override fun getTerminalCursorStyle(): Int? = null
        override fun logError(tag: String?, message: String?) = log(message)
        override fun logWarn(tag: String?, message: String?) = log(message)
        override fun logInfo(tag: String?, message: String?) {}
        override fun logDebug(tag: String?, message: String?) {}
        override fun logVerbose(tag: String?, message: String?) {}
        override fun logStackTraceWithMessage(tag: String?, message: String?, e: Exception?) = log(message)
        override fun logStackTrace(tag: String?, e: Exception?) = log(e?.javaClass?.simpleName)
    }

    /** Called after the screen changed, e.g. to keep the cursor in view. */
    var onScreen: (() -> Unit)? = null

    /** Callbacks from the view. [onTap] shows the keyboard. */
    class ViewClient(private val onTap: () -> Unit) : TerminalViewClient {
        override fun onScale(scale: Float): Float = 1f
        override fun onSingleTapUp(e: MotionEvent?) = onTap()
        override fun shouldBackButtonBeMappedToEscape() = false
        override fun shouldEnforceCharBasedInput() = false
        override fun shouldUseCtrlSpaceWorkaround() = false
        override fun isTerminalViewSelected() = true
        override fun copyModeChanged(copyMode: Boolean) {}
        override fun onKeyDown(keyCode: Int, e: KeyEvent?, session: TerminalSession?) = false
        override fun onKeyUp(keyCode: Int, e: KeyEvent?) = false
        override fun onLongPress(event: MotionEvent?) = false
        override fun readControlKey() = false
        override fun readAltKey() = false
        override fun readShiftKey() = false
        override fun readFnKey() = false
        override fun onCodePoint(codePoint: Int, ctrlDown: Boolean, session: TerminalSession?) = false
        override fun onEmulatorSet() {}
        override fun logError(tag: String?, message: String?) = log(message)
        override fun logWarn(tag: String?, message: String?) = log(message)
        override fun logInfo(tag: String?, message: String?) {}
        override fun logDebug(tag: String?, message: String?) {}
        override fun logVerbose(tag: String?, message: String?) {}
        override fun logStackTraceWithMessage(tag: String?, message: String?, e: Exception?) = log(message)
        override fun logStackTrace(tag: String?, e: Exception?) = log(e?.javaClass?.simpleName)
    }

    companion object {
        private val nextId = AtomicInteger(1)
        /** Bytes received but not yet shown before the stream is restarted. */
        const val MAX_BACKLOG = 2L * 1024 * 1024
        private const val FRAME_INTERVAL_MS = 33L

        // The emulator's messages can quote terminal output (a bad OSC 52
        // payload, an unknown control string): only their size is logged.
        private fun log(m: String?) {
            Log.w("remote-agent", redact(m))
        }

        fun redact(m: String?): String = "terminal: emulator message of ${m?.length ?: 0} chars"
    }
}
