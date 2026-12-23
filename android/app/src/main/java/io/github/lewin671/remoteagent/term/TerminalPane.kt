package io.github.lewin671.remoteagent.term

import io.github.lewin671.remoteagent.ui.uiText
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.TerminalHistoryPhase
import io.github.lewin671.remoteagent.core.proto.TerminalUiPhase
import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.os.Build
import android.os.PersistableBundle
import android.view.inputmethod.InputMethodManager
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.style.TextAlign
import io.github.lewin671.remoteagent.ui.Ic
import io.github.lewin671.remoteagent.ui.IconText
import io.github.lewin671.remoteagent.ui.Lucide
import io.github.lewin671.remoteagent.ui.Radii
import io.github.lewin671.remoteagent.ui.T
import io.github.lewin671.remoteagent.ui.darkTokens
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import com.termux.terminal.TerminalColors
import com.termux.view.TerminalView
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.ui.pal
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import io.github.lewin671.remoteagent.ui.CardButton
import io.github.lewin671.remoteagent.ui.OnDarkPaletteScope
import io.github.lewin671.remoteagent.ui.Spinner
import io.github.lewin671.remoteagent.ui.bottomLine
import io.github.lewin671.remoteagent.ui.disabledAlpha
import io.github.lewin671.remoteagent.ui.glass
import io.github.lewin671.remoteagent.ui.scaleClickable
import io.github.lewin671.remoteagent.ui.wideWindow
import kotlinx.coroutines.launch
import kotlin.math.max

/**
 * The key bar's keys (client-v2): the arrows and Enter on the first row with
 * Esc, Tab and Ctrl+C next to the keyboard toggle on the second; none hidden
 * in a scrolling row. An arrow is a letter sent as ESC [ x, or ESC O x when
 * the program asked for application cursor keys, as a keyboard would.
 */
internal sealed interface Key {
    val label: io.github.lewin671.remoteagent.core.MessageText

    /** Drawn in place of [label], which then only names the key to a screen reader. */
    val icon: ImageVector?

    data class Text(override val label: io.github.lewin671.remoteagent.core.MessageText, val seq: String, override val icon: ImageVector? = null) : Key {
        constructor(label: String, seq: String, icon: ImageVector? = null) : this(io.github.lewin671.remoteagent.core.MessageText.Raw(label), seq, icon)
        constructor(label: io.github.lewin671.remoteagent.core.UiMessage, seq: String, icon: ImageVector? = null) : this(io.github.lewin671.remoteagent.core.MessageText.Message(label), seq, icon)
    }
    data class Arrow(override val label: io.github.lewin671.remoteagent.core.MessageText, val letter: Char, override val icon: ImageVector) : Key {
        constructor(label: String, letter: Char, icon: ImageVector) : this(io.github.lewin671.remoteagent.core.MessageText.Raw(label), letter, icon)
        constructor(label: io.github.lewin671.remoteagent.core.UiMessage, letter: Char, icon: ImageVector) : this(io.github.lewin671.remoteagent.core.MessageText.Message(label), letter, icon)
    }
}

internal val keyRows: List<List<Key>> = listOf(
    listOf(Key.Text("Esc", "\u001b"), Key.Arrow(UiMessages.terminalLeft(), 'D', Lucide.ArrowLeft), Key.Arrow(UiMessages.terminalUp(), 'A', Lucide.ArrowUp), Key.Arrow(UiMessages.terminalDown(), 'B', Lucide.ArrowDown), Key.Arrow(UiMessages.terminalRight(), 'C', Lucide.ArrowRight), Key.Text(UiMessages.terminalEnter(), "\r", Lucide.CornerDownLeft)),
    listOf(Key.Text("Tab", "\t"), Key.Text("Ctrl+C", "\u0003")),
)

/** What a key sends; [appCursor] is the terminal's application cursor keys mode. */
internal fun keySequence(k: Key, appCursor: Boolean): String = when (k) {
    is Key.Text -> k.seq
    is Key.Arrow -> (if (appCursor) "\u001bO" else "\u001b[") + k.letter
}

/** How far a pull on the live screen goes before it asks for a capture; the reader opens that far up. */
private const val ENTER_ROWS = 3

/** The 字号 (A−/A+) range in dp: the smallest doubles as the floor a wide terminal shrinks to (client-v41 §比屏幕宽的终端). */
internal const val FONT_MIN_DP = 6
internal const val FONT_MAX_DP = 22
internal const val FONT_DEFAULT_DP = 14

/** Clamps a stored or chosen font size into the A−/A+ range. */
internal fun clampFontDp(dp: Int): Int = dp.coerceIn(FONT_MIN_DP, FONT_MAX_DP)

/** Where the terminal view hands over the scroll gestures it does not apply itself. */
private class ScrollInbox {
    var onRows: (Int) -> Unit = {}
}

/**
 * The pull on the live screen that opens the reader (client-v40): how far it has gathered, and
 * whether it now asks for a fresh capture. It counts whole terminal rows, negative upward, as
 * the terminal view reports them, so a small drag that never reaches [ENTER_ROWS] leaves the
 * screen alone.
 */
internal class ReadingPull {
    /** Where the reader opens: that many rows above the newest line. */
    var rows = 0
        private set

    /** Forgets the pull: on leaving reading, and once a capture has failed. */
    fun reset() {
        rows = 0
    }

    /** Reads a scroll of [rowsDown]; true when a fresh capture should be asked for now. */
    fun onScroll(reading: TerminalHistoryState, rowsDown: Int): Boolean {
        // The reader is on screen: it scrolls itself, and nothing here opens one or asks for a capture.
        if (reading.entered) return false
        rows = (rows - rowsDown).coerceAtLeast(0)
        if (rows < ENTER_ROWS) return false
        // The pull opened the reader: it keeps its distance, which is where the reader opens.
        if (!reading.visible) return true
        // The first page is on its way, and pulling further only sizes the reader. A capture that
        // failed is the one case that is asked for again, by a pull of its own.
        if (reading.phase != TerminalHistoryPhase.TERMINAL_HISTORY_PHASE_OPENING_FAILED || reading.pending) return false
        reset()
        return true
    }
}

/**
 * The live terminal of a session with its toolbar and key bar. The font is
 * scaled so the whole tmux window fits. Opening it fits the remote window to
 * this screen; the keyboard and rotation never resize it. Font changes refit
 * only an already fitted window.
 *
 * The screen keeps no scrollback of its own: pulling up on it opens the reader
 * over it (client-v40 §terminal-history), which is where history is read.
 */
@Composable
fun TerminalPane(remote: Remote, sessionId: String, modifier: Modifier = Modifier, compact: Boolean = false) {
    val copy = uiText()
    val scope = rememberCoroutineScope()
    val term = remember(remote, sessionId) { RemoteTerminal(remote, sessionId, scope) }
    val owner = androidx.lifecycle.compose.LocalLifecycleOwner.current
    val history by term.history.collectAsState()
    val ui = history.ui
    DisposableEffect(term, owner) {
        val observer = androidx.lifecycle.LifecycleEventObserver { _, event ->
            when (event) {
                androidx.lifecycle.Lifecycle.Event.ON_START -> {
                    if (term.ui.hasUi) term.connectIfNeeded()
                }
                androidx.lifecycle.Lifecycle.Event.ON_STOP -> term.close()
                else -> {}
            }
        }
        owner.lifecycle.addObserver(observer)
        onDispose { owner.lifecycle.removeObserver(observer); term.dispose() }
    }
    LaunchedEffect(ui.hasUi, ui.online, ui.waiting) {
        if (!ui.hasUi) return@LaunchedEffect
        if (!ui.online && !ui.waiting) {
            term.handleOffline()
        }
    }
    val size by term.size.collectAsState()
    val context = LocalContext.current
    val typeface = remember(context) { terminalTypeface(context) }
    val preferences = remember(context) { context.getSharedPreferences("terminal-display", android.content.Context.MODE_PRIVATE) }
    var fontDp by remember { mutableIntStateOf(clampFontDp(preferences.getInt("font-dp", FONT_DEFAULT_DP))) }
    var refitAfterFontChange by remember { mutableStateOf(false) }
    fun changeFont(delta: Int) {
        fontDp = clampFontDp(fontDp + delta)
        preferences.edit().putInt("font-dp", fontDp).apply()
        refitAfterFontChange = true
    }
    val hostView = LocalView.current
    val density = LocalDensity.current
    val imeVisible = WindowInsets.ime.getBottom(density) > 0
    val p = pal
    val dp = p.darkTokens
    LaunchedEffect(term, p.term) {
        io.github.lewin671.remoteagent.ui.syncTerminalSessionColors(term.session, p)
        term.view?.invalidate()
    }

    // Reading: the pull that opens the reader, and the output that has arrived since it opened.
    // The live screen keeps running behind the reader, which never follows it.
    val pull = remember(term) { ReadingPull() }
    var newOutput by remember(term) { mutableStateOf(false) }
    var readerSearchOpen by remember(term) { mutableStateOf(false) }
    val gestures = remember { ScrollInbox() }
    gestures.onRows = { rowsDown ->
        if (pull.onScroll(term.history.value, rowsDown)) {
            newOutput = false
            term.openHistory()
        }
    }
    fun leaveReading(onClosed: (() -> Unit)? = null) {
        pull.reset()
        newOutput = false
        readerSearchOpen = false
        term.closeHistory(onClosed)
    }
    // A capture that came back empty, or failed, starts the pull over: asking again takes a fresh
    // pull, not the distance this one had already gathered.
    LaunchedEffect(history.phase) {
        if (!history.visible || history.phase == TerminalHistoryPhase.TERMINAL_HISTORY_PHASE_OPENING_FAILED) pull.reset()
    }
    // Reading is read-only, and the keyboard belongs to the live screen.
    LaunchedEffect(history.entered) {
        if (!history.entered) return@LaunchedEffect
        val v = term.view ?: return@LaunchedEffect
        v.clearFocus()
        (v.context.getSystemService(InputMethodManager::class.java)).hideSoftInputFromWindow(v.windowToken, 0)
    }

    OnDarkPaletteScope {
    Column(modifier) {
        // The chips say the size, and that it changed; nothing pops up over the screen. Dark glass, as the whole terminal is dark.
        // Shown only when LIVE or reading history (never repeats disconnected status).
        val toolbarText = ui.toolbarText?.let { uiText(it) } ?: ""
        val fitLabel = ui.fitButtonLabel?.let { uiText(it) } ?: ""
        val wide = wideWindow()
        if (!compact && (toolbarText.isNotEmpty() || fitLabel.isNotEmpty())) {
            val fontControls: @Composable () -> Unit = {
                if (history.entered) {
                    Box(
                        Modifier
                            .scaleClickable(shape = CircleShape, minTouchSize = 48.dp) { readerSearchOpen = !readerSearchOpen }
                            .semantics { contentDescription = copy(UiMessages.projectsSearch()) },
                        contentAlignment = Alignment.Center,
                    ) {
                        Box(
                            Modifier
                                .size(36.dp)
                                .clip(CircleShape)
                                .background(if (readerSearchOpen) dp.sel else Color.Transparent),
                            contentAlignment = Alignment.Center,
                        ) {
                            Ic(Lucide.Search, 16.dp, dp.ink)
                        }
                    }
                }
                FontButton("A−", copy(UiMessages.terminalAndroidFontSmaller()), fontDp > FONT_MIN_DP) { changeFont(-1) }
                Text("$fontDp", style = T.s13, color = dp.ink2, modifier = Modifier.semantics { contentDescription = copy(UiMessages.terminalAndroidFontSize(size = fontDp.toString())) })
                FontButton("A+", copy(UiMessages.terminalAndroidFontLarger()), fontDp < FONT_MAX_DP) { changeFont(1) }
            }
            if (!wide) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .bottomLine(dp.hair, 0.dp)
                        .padding(start = 16.dp, end = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Text(
                        toolbarText,
                        style = T.s13,
                        color = dp.ink2,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f).padding(vertical = 10.dp),
                    )
                    if (fitLabel.isNotEmpty()) {
                        Box(
                            Modifier
                                .heightIn(min = 48.dp)
                                .clickable(role = Role.Button) { term.toggleFit() }
                                .padding(horizontal = 8.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            if (ui.fitted || ui.resizedElsewhere) Text(fitLabel, style = T.s13b, color = dp.link)
                            else IconText(Lucide.Maximize2, fitLabel, dp.link, T.s13b)
                        }
                    }
                    fontControls()
                }
            } else {
                Row(
                    Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Row(
                        Modifier.weight(1f).heightIn(min = 38.dp).glass(p, Radii.Pill, dark = true).padding(start = 14.dp, end = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(toolbarText, style = T.s13, color = dp.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                        if (fitLabel.isNotEmpty()) Box(Modifier.heightIn(min = 48.dp).clickable(role = Role.Button) { term.toggleFit() }.padding(horizontal = 10.dp), contentAlignment = Alignment.Center) {
                            if (ui.fitted || ui.resizedElsewhere) Text(fitLabel, style = T.s13, color = dp.link)
                            else IconText(Lucide.Maximize2, fitLabel, dp.link, T.s13)
                        }
                    }
                    Row(Modifier.heightIn(min = 38.dp).glass(p, Radii.Pill, dark = true).padding(horizontal = 4.dp), verticalAlignment = Alignment.CenterVertically) { fontControls() }
                }
            }
        } else if (!history.visible) {
            TerminalStatusStrip(
                ui = ui,
                onRetry = { if (term.ui.actionEnabled) term.connect() },
                onToggleDetails = { term.toggleDetails() },
                modifier = Modifier.fillMaxWidth(),
            )
        }
        val draftNotice = ui.unsentDraftNotice
        if (draftNotice != null && ui.unsentDraftText.isNotEmpty()) {
            UnsentInputBanner(
                notice = uiText(draftNotice),
                draftText = ui.unsentDraftText,
                onCopy = {
                    val clip = ClipData.newPlainText("", ui.unsentDraftText).apply {
                        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                            description.extras = PersistableBundle().apply {
                                putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true)
                            }
                        }
                    }
                    context.getSystemService(ClipboardManager::class.java)?.setPrimaryClip(clip)
                },
                onDismiss = { term.dismissUnsentDraft() },
                modifier = Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, bottom = 8.dp),
            )
        }
        BoxWithConstraints(Modifier.weight(1f).fillMaxWidth().background(p.term)) {
            val widthPx = constraints.maxWidth
            val heightPx = constraints.maxHeight
            val (cols, rows) = size
            // Opening the keyboard must neither shrink the font nor resize the shared window.
            var fullHeightPx by remember { mutableIntStateOf(heightPx) }
            // adjustResize can arrive before Compose's IME insets update. Read the
            // native insets too, so the smaller keyboard viewport never becomes our baseline.
            val keyboardVisible = imeVisible ||
                ViewCompat.getRootWindowInsets(hostView)?.isVisible(WindowInsetsCompat.Type.ime()) == true
            if (!keyboardVisible) fullHeightPx = heightPx
            val sizingHeight = fullHeightPx
            val pad = with(density) { 8.dp.roundToPx() }
            val preferredPx = with(density) { fontDp.dp.roundToPx() }
            // The smallest 字号, in pixels: a wide terminal shrinks to this and then pans.
            val minFontPx = with(density) { FONT_MIN_DP.dp.roundToPx() }
            val preferredGeometry = remember(typeface, preferredPx) { terminalGeometry(typeface, preferredPx) }
            term.fitSize = preferredGeometry.capacity(widthPx - pad, sizingHeight - pad)
            val fontPx = remember(typeface, preferredPx, widthPx, sizingHeight, cols, rows, pad, minFontPx) {
                terminalFontPixels(typeface, preferredPx, widthPx - pad, sizingHeight - pad, cols, rows, minFontPx)
            }
            LaunchedEffect(fontDp, refitAfterFontChange) {
                if (refitAfterFontChange) {
                    if (ui.fitted) term.fitToScreen()
                    refitAfterFontChange = false
                }
            }
            val geometry = remember(typeface, fontPx) { terminalGeometry(typeface, fontPx) }
            val lineHeightPx = geometry.lineHeight
            val contentPx = max(heightPx, rows.coerceAtLeast(1) * lineHeightPx + geometry.topOffset)
            val scroll = rememberScrollState()
            fun followCursor() {
                val em = term.session.emulator ?: return
                val bottom = (em.cursorRow + 3) * lineHeightPx
                val target = (bottom - heightPx).coerceIn(0, scroll.maxValue)
                if (bottom > scroll.value + heightPx || em.cursorRow * lineHeightPx < scroll.value) scope.launch { scroll.scrollTo(target) }
            }
            LaunchedEffect(imeVisible, heightPx) { followCursor() }
            term.onScreen = {
                followCursor()
                if (term.history.value.entered) newOutput = true
            }
            Box(Modifier.fillMaxSize().verticalScroll(scroll, enabled = false)) {
                AndroidView(
                    factory = { ctx ->
                        TerminalView(ctx, null).apply {
                            setTextSelectionLabels(copy(UiMessages.terminalAndroidSelectionCopy()), copy(UiMessages.terminalAndroidSelectionPaste()), copy(UiMessages.terminalAndroidSelectionMore()))
                            val v = this
                            setTerminalViewClient(RemoteTerminal.ViewClient {
                                v.requestFocus()
                                ctx.getSystemService(InputMethodManager::class.java).showSoftInput(v, 0)
                            })
                            setScrollListener { rowsDown -> gestures.onRows(rowsDown) }
                            isFocusable = true
                            isFocusableInTouchMode = true
                            setTextSize(fontPx)
                            setTypeface(typeface)
                            tag = fontPx
                            attachSession(term.session)
                            term.view = this
                        }
                    },
                    update = { v ->
                        v.setTextSelectionLabels(copy(UiMessages.terminalAndroidSelectionCopy()), copy(UiMessages.terminalAndroidSelectionPaste()), copy(UiMessages.terminalAndroidSelectionMore()))
                        if (v.tag != fontPx) {
                            v.setTextSize(fontPx)
                            v.tag = fontPx
                        }
                    },
                    modifier = Modifier.fillMaxWidth().height(with(density) { contentPx.toDp() }),
                )
            }
            if (history.visible && !history.entered) {
                // The first page is on its way, or failed: the live screen stays, with one grey
                // line over it, and its retry captures the terminal again from scratch.
                HistoryStatusLine(history, onRetry = { term.retryHistory() }, modifier = Modifier.align(Alignment.TopStart))
            }
            if (history.entered) {
                val palette = term.session.emulator?.mColors?.mCurrentColors ?: TerminalColors.COLOR_SCHEME.mDefaultColors
                // The reader pans sideways like the live screen: its cell width is the one the live view
                // draws at this font (measured the same way), so both stop at the same right edge, and it
                // opens at the column the live screen is panned to. Taken from the font being applied, not
                // the view, which only takes a new size after this composition.
                val cellWidth = geometry.cellWidth
                val liveGridWidthPx = gridWidthPx(cols.coerceAtLeast(1), cellWidth)
                TerminalHistoryReader(
                    history = history, typeface = typeface, palette = palette, fontPx = fontPx,
                    lineHeightPx = lineHeightPx, cellWidth = cellWidth, viewportPx = heightPx,
                    viewportWidthPx = widthPx, liveGridWidthPx = liveGridWidthPx, entryX = term.view?.panOffset ?: 0,
                    entryRows = pull.rows, onLoadOlder = { term.loadEarlierHistory() }, onRetry = { term.retryHistory() },
                    onLeave = { leaveReading() }, modifier = Modifier.fillMaxSize(),
                    searchOpen = readerSearchOpen,
                    onCloseSearch = { readerSearchOpen = false },
                )
                HistoryPill(newOutput, { leaveReading() }, Modifier.align(Alignment.BottomCenter).padding(bottom = 12.dp))
            }
            if (!history.visible && ui.phase != TerminalUiPhase.TERMINAL_UI_PHASE_LIVE && ui.phase != TerminalUiPhase.TERMINAL_UI_PHASE_PAUSED) {
                TerminalStatusOverlay(
                    ui = ui,
                    onRetry = { if (term.ui.actionEnabled) term.connect() },
                    onToggleDetails = { term.toggleDetails() },
                    onConfirmRebuild = { term.confirmRebuild() },
                    onCloseConfirm = { term.closeFromConfirm() },
                    modifier = Modifier.fillMaxSize(),
                )
            }
        }
        KeyBar(
            compact = compact,
            enabled = ui.phase == TerminalUiPhase.TERMINAL_UI_PHASE_LIVE,
            imeVisible = imeVisible,
            onKey = { key ->
                val seq = keySequence(key, term.session.emulator?.isCursorKeysApplicationMode == true)
                if (term.history.value.visible) leaveReading { term.sendText(seq) }
                else term.sendText(seq)
            },
            onKeyboard = {
                val v = term.view ?: return@KeyBar
                val reading = term.history.value.visible
                if (reading) leaveReading()
                val imm = v.context.getSystemService(InputMethodManager::class.java)
                // Leaving reading opens the keyboard; otherwise the key goes on toggling it.
                if (imeVisible && !reading) imm.hideSoftInputFromWindow(v.windowToken, 0)
                else {
                    v.requestFocus()
                    imm.showSoftInput(v, 0)
                }
            },
        )
    }
    }
}

/**
 * Non-blocking status strip rendered in the toolbar slot ABOVE the terminal viewport
 * (never overlapping terminal row 1 or the bottom input line). Covers reconnecting,
 * framed waiting-machine / ended capsules, and the framed FAILED bar with Retry + Details.
 */
@Composable
internal fun TerminalStatusStrip(
    ui: TerminalUiState,
    onRetry: () -> Unit,
    onToggleDetails: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val copy = uiText()
    val dp = pal.darkTokens
    val showCapsule = ui.phase == TerminalUiPhase.TERMINAL_UI_PHASE_RECONNECTING ||
        (ui.frameReceived && (ui.phase == TerminalUiPhase.TERMINAL_UI_PHASE_WAITING_MACHINE || ui.phase == TerminalUiPhase.TERMINAL_UI_PHASE_ENDED))
    val showFailedBar = ui.phase == TerminalUiPhase.TERMINAL_UI_PHASE_FAILED && ui.frameReceived
    when {
        showCapsule -> {
            Box(
                modifier.padding(horizontal = 16.dp, vertical = 8.dp),
                contentAlignment = Alignment.Center,
            ) {
                TerminalStatusCapsule(
                    message = ui.statusMessage?.let { uiText(it) } ?: "",
                    spinning = ui.phase == TerminalUiPhase.TERMINAL_UI_PHASE_RECONNECTING,
                )
            }
        }
        showFailedBar -> {
            val msg = ui.statusMessage?.let { uiText(it) } ?: ""
            val toggleLabel = ui.detailsToggleLabel?.let { uiText(it) } ?: ""
            Column(
                modifier
                    .padding(horizontal = 16.dp, vertical = 8.dp)
                    .clip(RoundedCornerShape(14.dp))
                    .background(dp.pop.copy(alpha = 0.86f))
                    .border(0.5.dp, dp.hair, RoundedCornerShape(14.dp)),
            ) {
                Row(
                    Modifier.fillMaxWidth().padding(start = 14.dp, end = 8.dp, top = 6.dp, bottom = 6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Text(
                        msg,
                        style = T.s13,
                        color = dp.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f),
                    )
                    if (toggleLabel.isNotEmpty()) {
                        Box(
                            Modifier
                                .heightIn(min = 32.dp)
                                .clickable(role = Role.Button, onClick = onToggleDetails)
                                .padding(horizontal = 8.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(toggleLabel, style = T.s13, color = dp.link)
                        }
                    }
                    Box(
                        Modifier
                            .heightIn(min = 32.dp)
                            .clip(Radii.Pill)
                            .background(dp.pri.copy(alpha = if (ui.actionEnabled) 0.92f else 0.35f))
                            .clickable(enabled = ui.actionEnabled, role = Role.Button, onClick = onRetry)
                            .padding(horizontal = 12.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(copy(UiMessages.commonRetry()), style = T.s13, color = dp.priInk)
                    }
                }
                if (ui.detailsOpen) {
                    ui.detailsText?.let { det ->
                        Box(
                            Modifier
                                .fillMaxWidth()
                                .background(dp.code)
                                .padding(horizontal = 14.dp, vertical = 8.dp),
                        ) {
                            Text(uiText(det), style = T.mono12, color = dp.ink2)
                        }
                    }
                }
            }
        }
    }
}

@Composable
internal fun TerminalStatusOverlay(
    ui: TerminalUiState,
    onRetry: () -> Unit,
    onToggleDetails: () -> Unit,
    onConfirmRebuild: () -> Unit,
    onCloseConfirm: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val copy = uiText()
    val p = pal
    val dp = p.darkTokens
    val dimmed = ui.frameReceived && (
        ui.phase == TerminalUiPhase.TERMINAL_UI_PHASE_WAITING_MACHINE ||
            ui.phase == TerminalUiPhase.TERMINAL_UI_PHASE_RECONNECTING ||
            ui.phase == TerminalUiPhase.TERMINAL_UI_PHASE_FAILED ||
            ui.phase == TerminalUiPhase.TERMINAL_UI_PHASE_CONFIRM_REBUILD
        )
    Box(modifier) {
        if (dimmed) {
            Box(Modifier.fillMaxSize().background(p.term.copy(alpha = 0.45f)))
        }
        when (ui.phase) {
            TerminalUiPhase.TERMINAL_UI_PHASE_CONNECTING -> {
                Column(
                    Modifier.align(Alignment.Center).padding(24.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Spinner(dp.ink2, size = 18.dp)
                    Text(
                        ui.statusMessage?.let { uiText(it) } ?: "",
                        style = T.s13,
                        color = dp.ink2,
                        textAlign = TextAlign.Center,
                    )
                }
            }
            TerminalUiPhase.TERMINAL_UI_PHASE_WAITING_MACHINE -> {
                if (!ui.frameReceived) {
                    val msg = ui.statusMessage?.let { uiText(it) } ?: ""
                    Column(
                        Modifier.align(Alignment.Center).padding(24.dp),
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        Ic(Lucide.CloudOff, 28.dp, dp.ink3)
                        Text(msg, style = T.s13, color = dp.ink2, textAlign = TextAlign.Center)
                    }
                }
            }
            TerminalUiPhase.TERMINAL_UI_PHASE_ENDED -> {
                if (!ui.frameReceived) {
                    val msg = ui.statusMessage?.let { uiText(it) } ?: ""
                    Text(
                        msg,
                        style = T.s13,
                        color = dp.ink2,
                        textAlign = TextAlign.Center,
                        modifier = Modifier.align(Alignment.Center).padding(24.dp),
                    )
                }
            }
            TerminalUiPhase.TERMINAL_UI_PHASE_CONFIRM_REBUILD -> {
                Column(
                    Modifier.align(Alignment.BottomCenter).padding(16.dp).fillMaxWidth().glass(p, Radii.R28, dark = true).padding(18.dp),
                ) {
                    Text(ui.statusTitle?.let { uiText(it) } ?: "", style = T.s17b, color = dp.ink)
                    Text(
                        ui.statusMessage?.let { uiText(it) } ?: "",
                        style = T.s15, color = dp.ink2, modifier = Modifier.padding(top = 6.dp, bottom = 14.dp),
                    )
                    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        CardButton(copy(UiMessages.terminalConfirmCloseAction()), onCloseConfirm, Modifier.weight(1f))
                        CardButton(copy(UiMessages.terminalConfirmRebuildAction()), onConfirmRebuild, Modifier.weight(1f), primary = true, enabled = ui.actionEnabled)
                    }
                }
            }
            TerminalUiPhase.TERMINAL_UI_PHASE_FAILED -> {
                if (!ui.frameReceived) {
                    val msg = ui.statusMessage?.let { uiText(it) } ?: ""
                    Column(
                        Modifier.align(Alignment.Center).padding(24.dp),
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Ic(Lucide.Terminal, 28.dp, dp.ink3)
                        Text(ui.statusTitle?.let { uiText(it) } ?: "", style = T.s17b, color = dp.ink, textAlign = TextAlign.Center)
                        Text(
                            msg,
                            style = T.s13,
                            color = dp.ink2,
                            textAlign = TextAlign.Center,
                            maxLines = 2,
                            overflow = TextOverflow.Ellipsis,
                        )
                        Spacer(Modifier.height(4.dp))
                        Box(
                            Modifier
                                .widthIn(min = 104.dp)
                                .heightIn(min = 38.dp)
                                .clip(Radii.Pill)
                                .background(dp.pri.copy(alpha = if (ui.actionEnabled) 0.92f else 0.35f))
                                .clickable(enabled = ui.actionEnabled, role = Role.Button, onClick = onRetry)
                                .padding(horizontal = 22.dp, vertical = 8.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(copy(UiMessages.commonRetry()), style = T.s15b, color = dp.priInk)
                        }
                        val toggleLabel = ui.detailsToggleLabel?.let { uiText(it) } ?: ""
                        if (toggleLabel.isNotEmpty()) {
                            Box(
                                Modifier.heightIn(min = 36.dp).clickable(role = Role.Button, onClick = onToggleDetails).padding(horizontal = 12.dp),
                                contentAlignment = Alignment.Center,
                            ) {
                                Text(toggleLabel, style = T.s13, color = dp.link)
                            }
                            if (ui.detailsOpen) {
                                ui.detailsText?.let { det ->
                                    Box(
                                        Modifier
                                            .widthIn(max = 320.dp)
                                            .clip(RoundedCornerShape(10.dp))
                                            .background(dp.code)
                                            .border(0.5.dp, dp.hair, RoundedCornerShape(10.dp))
                                            .padding(horizontal = 12.dp, vertical = 8.dp),
                                    ) {
                                        Text(uiText(det), style = T.mono12, color = dp.ink2)
                                    }
                                }
                            }
                        }
                    }
                }
            }
            else -> {}
        }
    }
}

@Composable
private fun TerminalStatusCapsule(message: String, spinning: Boolean, modifier: Modifier = Modifier) {
    val dp = pal.darkTokens
    Row(
        modifier
            .clip(Radii.Pill)
            .background(dp.pop.copy(alpha = 0.86f))
            .border(0.5.dp, dp.hair, Radii.Pill)
            .padding(horizontal = 12.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(7.dp),
    ) {
        if (spinning) {
            Spinner(dp.ink2, size = 13.dp)
        } else {
            Box(Modifier.size(6.dp).clip(CircleShape).background(dp.ink3))
        }
        Text(message, style = T.s13, color = dp.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

@Composable
internal fun UnsentInputBanner(
    notice: String,
    draftText: String,
    onCopy: () -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val copy = uiText()
    val p = pal
    val dp = p.darkTokens
    var copied by remember(notice, draftText) { mutableStateOf(false) }
    Row(
        modifier = modifier.glass(p, RoundedCornerShape(16.dp), dark = true).padding(start = 14.dp, end = 8.dp, top = 8.dp, bottom = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(
            text = notice,
            style = T.s13,
            color = dp.ink,
            modifier = Modifier.weight(1f),
        )
        Box(
            Modifier
                .heightIn(min = 36.dp)
                .clip(Radii.Pill)
                .background(dp.pri)
                .clickable(role = Role.Button) {
                    onCopy()
                    copied = true
                }
                .padding(horizontal = 12.dp),
            contentAlignment = Alignment.Center,
        ) {
            Text(
                text = copy(if (copied) UiMessages.commonCopied() else UiMessages.commonCopy()),
                style = T.s13,
                color = dp.priInk,
            )
        }
        Box(
            Modifier
                .heightIn(min = 36.dp)
                .clip(Radii.Pill)
                .background(dp.soft)
                .clickable(role = Role.Button, onClick = onDismiss)
                .padding(horizontal = 12.dp),
            contentAlignment = Alignment.Center,
        ) {
            Text(
                text = copy(UiMessages.commonClose()),
                style = T.s13,
                color = dp.ink,
            )
        }
    }
}

@Composable
private fun FontButton(label: String, said: String, enabled: Boolean, onClick: () -> Unit) {
    val dp = pal.darkTokens
    Box(Modifier.size(44.dp).disabledAlpha(enabled).clickable(enabled = enabled, role = Role.Button, onClick = onClick).semantics { contentDescription = said }, contentAlignment = Alignment.Center) {
        Text(label, style = T.s15b, color = dp.ink)
    }
}

/**
 * Floating dark-glass key bar: Esc, arrows and Enter on row 1;
 * Tab, Ctrl+C and the `soft`-filled (`sel` while [imeVisible]) `"键盘"` toggle on row 2 — never bright
 * white `pri`, leaving white exclusively for the terminal cursor.
 */
@Composable
internal fun KeyBar(
    enabled: Boolean,
    onKey: (Key) -> Unit,
    onKeyboard: () -> Unit,
    compact: Boolean = false,
    imeVisible: Boolean = false,
) {
    val copy = uiText()
    val p = pal
    Column(
        Modifier.fillMaxWidth().padding(start = 12.dp, end = 12.dp, top = 4.dp, bottom = if (compact) 4.dp else 12.dp)
            .glass(p, RoundedCornerShape(27.dp), dark = true).padding(7.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Row(Modifier.fillMaxWidth().disabledAlpha(enabled), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            for (k in if (compact) keyRows.flatten() else keyRows[0]) KeyButton(uiText(k.label), enabled, Modifier.weight(1f), k.icon) { onKey(k) }
            if (compact) KeyButton(copy(UiMessages.terminalKeyboard()), true, Modifier.weight(1f), Lucide.Keyboard, keyboardToggle = true, keyboardActive = imeVisible, onClick = onKeyboard)
        }
        if (!compact) Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            for (k in keyRows[1]) KeyButton(uiText(k.label), enabled, Modifier.weight(1f).disabledAlpha(enabled), k.icon) { onKey(k) }
            KeyButton(copy(UiMessages.terminalKeyboard()), true, Modifier.weight(1.5f), Lucide.Keyboard, named = true, keyboardToggle = true, keyboardActive = imeVisible, onClick = onKeyboard)
        }
    }
}

@Composable
private fun KeyButton(
    label: String,
    enabled: Boolean,
    modifier: Modifier,
    icon: ImageVector? = null,
    named: Boolean = false,
    keyboardToggle: Boolean = false,
    keyboardActive: Boolean = false,
    onClick: () -> Unit,
) {
    val dp = pal.darkTokens
    val bg = when {
        keyboardToggle && keyboardActive -> dp.sel
        keyboardToggle -> dp.soft
        else -> Color.Transparent
    }
    Box(
        modifier
            .height(44.dp)
            .clip(Radii.Pill)
            .background(bg)
            .scaleClickable(enabled = enabled, shape = Radii.Pill, minTouchSize = 44.dp, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        val color = dp.ink
        if (icon == null) Text(label, style = T.mono13, color = color, maxLines = 1)
        else if (named) IconText(icon, label, color, T.s15b)
        else Ic(icon, 20.dp, color, contentDescription = label)
    }
}
