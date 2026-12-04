package io.github.lewin671.remoteagent.term

import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.MessageText
import io.github.lewin671.remoteagent.core.messageText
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
import io.github.lewin671.remoteagent.core.proto.ConnState as CoreConnState
import io.github.lewin671.remoteagent.core.proto.TerminalDeliveredFrame
import io.github.lewin671.remoteagent.core.proto.TerminalHistoryEventKind
import io.github.lewin671.remoteagent.core.proto.TerminalStreamEventKind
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
 * resizes the tmux window, and each connection fits once on its own. When output arrives faster than it is shown the
 * stream is dropped and reopened for a fresh snapshot rather than skipping
 * bytes.
 */
class RemoteTerminal(
    private val remote: Remote,
    private val sessionId: String,
    private val scope: CoroutineScope,
) {
    data class UnsentInputDraft(val text: String, val byteCount: Int) {
        override fun toString(): String = "UnsentInputDraft(byteCount=$byteCount)"
    }

    sealed interface State {
        data object Connecting : State
        /** The screen shows the remote terminal and what is typed goes to it. */
        data object Live : State
        /** Core requires explicit user confirmation before rebuilding after input/daemon uncertainty. */
        data class ConfirmRebuild(val kind: TermConfirmKind) : State
        data class Closed(val reason: MessageText) : State
    }

    private val main = Handler(Looper.getMainLooper())
    private val terminalId = "term-${nextId.getAndIncrement()}"
    private val _history = MutableStateFlow(TerminalHistoryState())
    val history: StateFlow<TerminalHistoryState> = _history
    private var unsubReopen: (() -> Unit)? = null
    private var unsubHistoryReq: (() -> Unit)? = null
    private var unsubHistoryUpd: (() -> Unit)? = null
    @Volatile private var active = false
    @Volatile private var liveNotified = false

    init {
        unsubHistoryReq = remote.coreHost.onTerminalHistorySendRequest(terminalId) { req ->
            main.post {
                conn?.sendHistory(req.requestId, req.cursor)
            }
        }
        unsubHistoryUpd = remote.coreHost.onTerminalHistoryUpdated(terminalId) { upd ->
            _history.value = _history.value.applyUpdate(upd)
        }
    }

    fun openHistory() {
        if (_state.value != State.Live) return
        remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_OPEN)
    }

    fun loadEarlierHistory() {
        if (_state.value != State.Live) return
        remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_LOAD_EARLIER)
    }

    fun retryHistory() {
        if (_state.value != State.Live) return
        remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_RETRY)
    }

    fun closeHistory(onClosed: (() -> Unit)? = null) {
        remote.coreHost.sendTerminalHistory(
            terminalId,
            TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_CLOSE,
            onProcessed = onClosed?.let { cb -> { main.post(cb) } },
        )
    }

    private val _state = MutableStateFlow<State>(State.Connecting)
    val state: StateFlow<State> = _state

    private val _unsentDraft = MutableStateFlow<UnsentInputDraft?>(null)
    val unsentDraft: StateFlow<UnsentInputDraft?> = _unsentDraft

    internal fun receiveUnsentInputDrafts(drafts: List<ByteArray>) {
        var total = 0
        for (chunk in drafts) total += chunk.size
        if (total <= 0) return
        val joined = ByteArray(total)
        var off = 0
        for (chunk in drafts) {
            System.arraycopy(chunk, 0, joined, off, chunk.size)
            off += chunk.size
        }
        _unsentDraft.value = UnsentInputDraft(String(joined, Charsets.UTF_8), total)
    }

    fun dismissUnsentDraft() {
        _unsentDraft.value = null
    }

    /** The tmux window's size, from the latest snapshot. */
    private val _size = MutableStateFlow(0 to 0)
    val size: StateFlow<Pair<Int, Int>> = _size
    private val fit = FitTracker()
    private val _fitted = MutableStateFlow(false)
    val fitted: StateFlow<Boolean> = _fitted

    /** The window changed size without this screen asking: another screen fitted it or the computer's terminal was resized. */
    private val _resizedElsewhere = MutableStateFlow(false)
    val resizedElsewhere: StateFlow<Boolean> = _resizedElsewhere

    fun dismissResized() {
        _resizedElsewhere.value = false
    }

    /** Columns and rows the view has room for at a readable size, for "fit". */
    var fitSize: Pair<Int, Int> = 0 to 0

    var view: TerminalView? = null
    private var conn: TermConn? = null

    /** This connection's first snapshot is on the screen. */
    private var pictured = false
    /** Core reported RECOVERING (both legs dropped during bounded recovery); cleared on RECONCILED or fresh snapshot. */
    private var recovering = false
    private var job: Job? = null
    private var generation = 0

    /** This connection has yet to fit on its own; never again once "还原" was chosen here. */
    private var autoFit = false
    private var released = false
    private var frames = TerminalFrames(MAX_BACKLOG)

    val session = TerminalSession(10000, SessionClient(), object : TerminalSession.Sink {
        override fun onInput(data: ByteArray) = send(data)
        override fun onViewSize(columns: Int, rows: Int) {}
    })

    fun connectIfNeeded() {
        if (_state.value is State.ConfirmRebuild) return
        if (conn != null || job?.isActive == true) return
        if (!active || _state.value !is State.Closed) {
            connect()
        }
    }

    fun connect() {
        _unsentDraft.value = null
        active = true
        ensureReopenSubscription()
        remote.coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.TERMINAL_STREAM_EVENT_KIND_MANUAL_RECONNECT, false)
        openAttempt()
    }

    private fun ensureReopenSubscription() {
        if (unsubReopen == null) {
            unsubReopen = remote.coreHost.onTerminalReopen(terminalId) {
                main.post {
                    if (active) openAttempt()
                }
            }
        }
    }

    private fun reportClosed(opened: Boolean) {
        if (!active) return
        val wasOpened = opened || liveNotified
        liveNotified = false
        remote.coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.TERMINAL_STREAM_EVENT_KIND_CLOSED, wasOpened)
    }

    private fun openAttempt() {
        remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_CLOSE)
        val header = remote.currentSessionView(sessionId)?.header
        val connState = remote.coreHost.connectionView.value
        val ready = if (header != null && header.found) header.terminalReady else connState.connected
        if (!ready) { close(); return }
        active = true
        ensureReopenSubscription()
        liveNotified = false
        job?.cancel()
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
            applyBatch(batch)
            if (more) main.postDelayed({ flush() }, FRAME_INTERVAL_MS)
        }
        fun enqueue(frame: TerminalDeliveredFrame) {
            when (queue.offer(frame)) {
                TerminalFrames.Offer.SCHEDULE -> main.postDelayed({ flush() }, FRAME_INTERVAL_MS)
                TerminalFrames.Offer.OVERFLOW -> main.post {
                    if (gen == generation) {
                        val wasOpened = conn != null
                        remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_DISCONNECTED)
                        conn?.close()
                        conn = null
                        _state.value = State.Closed(UiMessages.terminalAndroidClosed().messageText())
                        reportClosed(wasOpened)
                    }
                }
                else -> {}
            }
        }
        _state.value = State.Connecting
        pictured = false
        recovering = false
        fit.reset()
        _fitted.value = false
        autoFit = !released
        job = scope.launch {
            try {
                val c = remote.openTerminal(sessionId, object : TermListener {
                    override fun onFrame(frame: TerminalDeliveredFrame) {
                        enqueue(frame)
                    }

                    override fun onClose(reason: io.github.lewin671.remoteagent.core.MessageText) {
                        enqueue(TerminalDeliveredFrame.newBuilder().setClosed(io.github.lewin671.remoteagent.ui.sessionText(reason)).build())
                    }

                    override fun onConfirmRebuild(kind: TermConfirmKind) {
                        main.post {
                            if (gen == generation && _state.value !is State.Closed) {
                                recovering = false
                                _state.value = State.ConfirmRebuild(kind)
                            }
                        }
                    }

                    override fun onRebuildConfirmed() {
                        main.post {
                            if (gen == generation && active) {
                                recovering = false
                                openAttempt()
                            }
                        }
                    }

                    override fun onRecovering() {
                        main.post {
                            if (gen == generation) handleRecovering()
                        }
                    }

                    override fun onReconciled() {
                        main.post {
                            if (gen == generation) handleReconciled()
                        }
                    }

                    override fun onUnsentInputDrafts(drafts: List<ByteArray>) {
                        main.post {
                            if (gen == generation) {
                                receiveUnsentInputDrafts(drafts)
                            }
                        }
                    }
                }, terminalId)
                if (gen == generation) { conn = c; goLive() } else c.close()
            } catch (e: Exception) {
                if (e is kotlinx.coroutines.CancellationException) throw e
                if (gen == generation) {
                    _state.value = State.Closed(displayError(e).messageText())
                    reportClosed(false)
                }
            }
        }
    }

    /** Concatenate adjacent output only; snapshots and closes retain their position. */
    private fun applyBatch(batch: List<TerminalDeliveredFrame>) {
        val output = ByteArrayOutputStream()
        fun flushOutput() {
            if (output.size() == 0) return
            val bytes = output.toByteArray()
            session.append(bytes, bytes.size)
            output.reset()
        }
        for (frame in batch) {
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
                if (fit.onSnapshot(s.cols to s.rows)) _resizedElsewhere.value = true
                _fitted.value = fit.fitted
                pictured = true
                goLive()
            }
            TerminalDeliveredFrame.KindCase.OUTPUT -> {
                val b = f.output.toByteArray()
                session.append(b, b.size)
            }
            // The daemon says why before it hangs up; the end of the connection that follows says less.
            TerminalDeliveredFrame.KindCase.CLOSED -> {
                recovering = false
                remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_DISCONNECTED)
                if (_state.value !is State.Closed) {
                    val opened = conn != null
                    _state.value = State.Closed(f.closed.takeIf { it.isNotEmpty() }?.messageText() ?: UiMessages.terminalAndroidClosed().messageText())
                    if (opened) {
                        val gen = generation
                        main.post {
                            if (gen == generation) reportClosed(true)
                        }
                    }
                }
            }
            else -> {}
        }
    }

    fun send(data: ByteArray) {
        if (_state.value != State.Live || _history.value.visible) return
        conn?.sendInput(data)
    }

    fun sendText(s: String) = send(s.toByteArray())

    /** Resizes the tmux window to this screen, or lets it follow the attached terminals again. */
    fun toggleFit() {
        val c = conn ?: return
        if (_fitted.value) {
            c.sendResize(0, 0, false)
            fit.release()
            released = true
        } else {
            released = false
            fitToScreen()
        }
        _resizedElsewhere.value = false
        _fitted.value = fit.fitted
    }

    private fun isReachableOrWaiting(): Boolean {
        val header = remote.currentSessionView(sessionId)?.header
        val connState = remote.coreHost.connectionView.value
        val online = if (header != null && header.found) header.terminalReady else connState.connected
        val waiting = if (header != null && header.found) header.terminalWaiting else (!online && (connState.reachabilityUnknown || connState.displayGrace))
        return online || waiting
    }

    private fun closeDisconnected(reason: MessageText = UiMessages.errorsTerminalConnectionDropped().messageText()) {
        if (_state.value is State.Closed || _state.value is State.ConfirmRebuild) return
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
        _state.value = State.Closed(reason)
        reportClosed(wasOpened)
    }

    internal fun handleRecovering() {
        if (_state.value is State.Closed || _state.value is State.ConfirmRebuild) return
        recovering = true
        if (!isReachableOrWaiting()) {
            closeDisconnected()
        } else if (_state.value == State.Live) {
            _state.value = State.Connecting
        }
    }

    internal fun handleReconciled() {
        recovering = false
        if (pictured && conn != null && _state.value == State.Connecting) {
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
        if (_state.value == State.Connecting) _state.value = State.Live
        fitOnOpen()
        if (!liveNotified) {
            liveNotified = true
            remote.coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.TERMINAL_STREAM_EVENT_KIND_LIVE, true)
        }
    }

    private fun fitOnOpen() {
        if (autoFit && fitToScreen()) autoFit = false
    }

    /** Explicit user font changes may refit an already fitted window. */
    fun fitToScreen(): Boolean {
        if (_state.value != State.Live) return false
        val c = conn ?: return false
        val (cols, rows) = fitSize
        if (cols < 20 || rows < 5) return false
        c.sendResize(cols, rows, true)
        fit.request(cols to rows)
        _resizedElsewhere.value = false
        _fitted.value = fit.fitted
        return true
    }

    fun confirmRebuild() {
        _unsentDraft.value = null
        conn?.confirmRebuild()
    }

    fun closeFromConfirm() {
        _unsentDraft.value = null
        close()
    }

    internal fun handleOffline() {
        closeDisconnected()
    }

    fun close() {
        active = false
        liveNotified = false
        recovering = false
        unsubReopen?.invoke()
        unsubReopen = null
        remote.coreHost.sendTerminalStream(terminalId, TerminalStreamEventKind.TERMINAL_STREAM_EVENT_KIND_DISPOSED, false)
        remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_DISCONNECTED)
        generation++
        frames.close()
        _state.value = State.Closed(UiMessages.terminalAndroidPaused().messageText())
        job?.cancel()
        val previous = conn
        conn = null
        previous?.close()
    }

    fun dispose() {
        _unsentDraft.value = null
        close()
        unsubHistoryReq?.invoke()
        unsubHistoryReq = null
        unsubHistoryUpd?.invoke()
        unsubHistoryUpd = null
        remote.coreHost.sendTerminalHistory(terminalId, TerminalHistoryEventKind.TERMINAL_HISTORY_EVENT_KIND_DISPOSED)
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

/**
 * Whether the shared tmux window is fitted to this screen (architecture §9):
 * only while the latest snapshot has the size this screen asked for. Once
 * another screen or the computer changes it, it no longer is, whatever this
 * screen did before.
 */
class FitTracker {
    private var requested: Pair<Int, Int>? = null
    private var confirmed = false
    private var last: Pair<Int, Int>? = null
    private var releasing = false

    /** Shown as fitted: asked for, and not changed since by anyone else. */
    val fitted: Boolean get() = requested != null

    fun request(size: Pair<Int, Int>) {
        requested = size
        // A window already this size sends no new snapshot to confirm it.
        confirmed = size == last
        releasing = false
    }

    /** Let the window follow the attached terminals again; the next size change is ours. */
    fun release() {
        requested = null
        confirmed = false
        releasing = true
    }

    fun reset() {
        requested = null
        confirmed = false
        last = null
        releasing = false
    }

    /** A new snapshot's size; true when it changed without this screen asking. */
    fun onSnapshot(size: Pair<Int, Int>): Boolean {
        val before = last
        last = size
        val r = requested
        if (r != null) {
            if (size == r) {
                confirmed = true
                return false
            }
            // A snapshot in flight before the resize took effect.
            if (!confirmed) return false
            requested = null
            return true
        }
        if (releasing) {
            if (before != null && size != before) releasing = false
            return false
        }
        return before != null && size != before
    }
}
