package io.github.lewin671.remoteagent.ui

import io.github.lewin671.remoteagent.core.UiMessages
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.repeatOnLifecycle
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.core.proto.ConnBannerKind
import io.github.lewin671.remoteagent.core.proto.ConnBannerView
import io.github.lewin671.remoteagent.core.proto.ConnectionViewModel
import io.github.lewin671.remoteagent.core.proto.SessionViewModel
import io.github.lewin671.remoteagent.core.proto.SessionWindowRequest
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.StateFlow

val LocalRemote = staticCompositionLocalOf<Remote> { error("no remote") }

/**
 * Observes a Core screen [StateFlow] without blocking composition on `coreLock`.
 * When the current slot value matches [matches], it renders immediately; otherwise [default]
 * is returned until the worker thread publishes the updated view via [onRefresh] or the screen's
 * `open*()` effect.
 */
@Composable
internal fun <V> rememberCoreScreenView(
    flow: StateFlow<V>,
    default: V,
    vararg keys: Any?,
    matches: (V) -> Boolean = { it != default },
    onRefresh: (() -> Unit)? = null,
): V {
    val raw by flow.collectAsState()
    val matched = matches(raw)
    if (onRefresh != null) {
        LaunchedEffect(*keys) {
            if (!matched) onRefresh()
        }
    }
    return if (matched) raw else default
}

/**
 * Observes a Core [SessionViewModel] without invoking synchronous `core.view()` on the Main thread.
 */
@Composable
internal fun rememberCoreSessionView(
    remote: Remote,
    sessionId: String,
    initialWindow: SessionWindowRequest? = null,
): SessionViewModel {
    val initial = remember(remote, sessionId) {
        remote.coreHost.cachedSessionView(sessionId) ?: SessionViewModel.getDefaultInstance()
    }
    val vm by remember(remote, sessionId, initialWindow) {
        remote.watchSession(sessionId, initialWindow)
    }.collectAsState(initial = initial)
    return vm
}

/** Navigation actions shared by the screens. */
data class Nav(
    val back: () -> Unit,
    val session: (String) -> Unit,
    val project: (String) -> Unit,
    /** The project page with the new-session box focused. */
    val projectNew: (String) -> Unit,
    val home: () -> Unit,
    val settings: () -> Unit,
    val device: (String) -> Unit,
    val pair: () -> Unit,
    val approval: (sid: String, aid: String) -> Unit,
    val plan: (String) -> Unit,
    val newProject: () -> Unit,
    /** The session with its terminal showing. */
    val sessionTerminal: (String) -> Unit = {},
    val manageProjects: () -> Unit = {},
    val devices: () -> Unit = {},
    val quota: (String) -> Unit = {},
    val question: (sid: String, qid: String) -> Unit = { _, _ -> },
    /** The image viewer at an event's image. */
    val image: (sid: String, seq: Long, index: Int) -> Unit = { _, _, _ -> },
    val client: (String) -> Unit = {},
    val recovery: () -> Unit = {},
    val rejoin: (String) -> Unit = {},
    val schedules: () -> Unit = {},
    val task: (machine: String, id: String) -> Unit = { _, _ -> },
    /** Back from a run's own conversation: to the list when it was opened there, otherwise to its task. */
    val leaveRun: (machine: String, id: String) -> Unit = task,
    val newTask: () -> Unit = {},
    val scheduledSession: (sid: String, seq: Long) -> Unit = { _, _ -> },
    /** A session the new-task page just started: it takes the page's place, so back goes where the page was opened from. */
    val startedSession: (String) -> Unit = {},
    /** 设置' sub-pages: they slide in as pages, like the rest. */
    val licenses: () -> Unit = {},
    val phoneStorage: () -> Unit = {},
    /** 电脑状态 of a computer; its attachment storage (the computer's page, scrolled to it); a new session that asks the Agent to clean up. */
    val machineStatus: (String) -> Unit = {},
    val deviceStorage: (String) -> Unit = {},
    val cleanup: (String) -> Unit = {},
    val deviceConnection: (String) -> Unit = {},
    val openUsage: (String, io.github.lewin671.remoteagent.proto.Agent, String) -> Unit = { _, _, _ -> },
    val notifications: () -> Unit = {},
    val deviceForAgent: (String, io.github.lewin671.remoteagent.proto.Agent) -> Unit = { id, _ -> device(id) },
    val manageMachineProjects: (String) -> Unit = { manageProjects() },
)

val LocalNav = staticCompositionLocalOf<Nav> { error("no nav") }

/**
 * These actions as one page has them: its back closes that page and no other, so a second tap while it is
 * already leaving does not take the page under it too, or end the app from home.
 */
internal fun Nav.forPage(onTop: () -> Boolean): Nav = copy(
    back = { if (onTop()) back() },
    leaveRun = { machine, id -> if (onTop()) leaveRun(machine, id) },
)

/** The current time, ticking every [periodMs]. */
@Composable
fun now(periodMs: Long = 30_000): Long {
    var t by remember { mutableLongStateOf(System.currentTimeMillis()) }
    val owner = androidx.lifecycle.compose.LocalLifecycleOwner.current
    LaunchedEffect(periodMs, owner) {
        owner.lifecycle.repeatOnLifecycle(androidx.lifecycle.Lifecycle.State.STARTED) {
            t = System.currentTimeMillis()
            while (true) {
                delay(periodMs)
                t = System.currentTimeMillis()
            }
        }
    }
    return t
}

/** A card on a grey page. */
@Composable
fun Card(
    modifier: Modifier = Modifier,
    onClick: (() -> Unit)? = null,
    content: @Composable () -> Unit,
) {
    val p = pal
    Box(
        modifier
            .fillMaxWidth()
            .then(if (onClick != null) Modifier.scaleClickable(shape = Radii.R26, onClick = onClick) else Modifier)
            .clip(Radii.R26)
            .background(p.groupSurface())
            .rim(p.dark, Radii.R26),
    ) {
        content()
    }
}

@Composable
private fun connBannerContent(
    conn: ConnectionViewModel,
    render: @Composable (b: ConnBannerView, icon: ImageVector, text: String, onDetails: () -> Unit) -> Unit,
) {
    if (!conn.hasBanner() || !conn.banner.visible) return
    val b = conn.banner
    val icon = when (b.kind) {
        ConnBannerKind.CONN_BANNER_KIND_NO_NETWORK -> Lucide.WifiOff
        ConnBannerKind.CONN_BANNER_KIND_NO_SERVER -> if (b.errorTone) Lucide.X else Lucide.CloudOff
        ConnBannerKind.CONN_BANNER_KIND_CLOCK_SKEW -> Lucide.Clock
        else -> Lucide.LoaderCircle
    }
    val text = uiText(b.text)
    var details by remember { mutableStateOf(false) }
    LaunchedEffect(b.showDetails) { if (!b.showDetails) details = false }
    render(b, icon, text) { details = true }
    if (details && b.showDetails) ServerDetails(conn) { details = false }
}

/**
 * The way to the server, under the navigation bar and apart from the session's state; nothing when
 * online. It names the nearest stretch that is down (client-v30 「断线」): this device's network, or
 * the server, whose details open from the bar. A quiet line on the page's own ground, not a band
 * of another grey across it; only the clock warning has a ground.
 */
@Composable
fun ConnBanner(conn: ConnectionViewModel) = connBannerContent(conn) { b, icon, text, onDetails ->
    val p = pal
    val warn = b.kind == ConnBannerKind.CONN_BANNER_KIND_CLOCK_SKEW
    val color = if (b.errorTone) p.red else if (warn) p.waitInk else p.ink2
    Row(
        Modifier.fillMaxWidth()
            .then(if (b.showDetails) Modifier.rowClickable(minHeight = 48.dp, onClick = onDetails) else Modifier)
            .padding(horizontal = 24.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Mark(icon, color, 12.dp)
        Spacer(Modifier.width(6.dp))
        Text(text, Modifier.weight(1f), style = T.s12, color = color, maxLines = 2, overflow = TextOverflow.Ellipsis)
        if (b.showDetails) Text(uiText(UiMessages.commonDetails()), Modifier.padding(start = 8.dp), style = T.s12b, color = p.link)
    }
}

/** The same sentence in a session, as the glass strip under its segmented control (design-system §6 连接状态). */
@Composable
fun ConnStrip(conn: ConnectionViewModel, modifier: Modifier = Modifier) = connBannerContent(conn) { b, icon, text, onDetails ->
    Strip(
        icon, text, modifier,
        action = if (b.showDetails) uiText(UiMessages.commonDetails()) else null,
        onClick = if (b.showDetails) onDetails else null,
        error = b.errorTone,
        warn = b.kind == ConnBannerKind.CONN_BANNER_KIND_CLOCK_SKEW,
        spin = b.kind == ConnBannerKind.CONN_BANNER_KIND_WAITING,
    )
}

/** Why the server is out of reach: the judgement first, the failure in the system's words last. */
@Composable
internal fun ServerDetails(conn: ConnectionViewModel, onClose: () -> Unit) {
    val p = pal
    val remote = LocalRemote.current
    val d = conn.serverDetails
    val reason = if (d.hasReasonText()) uiText(d.reasonText) else ""
    Sheet(onClose) {
        SheetHead(uiText(UiMessages.connectionNoServer()))
        Prose(uiText(UiMessages.connectionAndroidExplanation()), color = pal.ink)
        Prose(uiText(UiMessages.connectionAndroidServer(name = remote.account.server.substringAfter("://"))), Modifier.padding(top = 10.dp))
        // Since start nothing was reached: when it was last is not known here.
        if (d.hasDisconnectedDurationText())
            Prose(uiText(UiMessages.connectionAndroidDisconnectedAt(time = uiText(d.disconnectedDurationText))), Modifier.padding(top = 2.dp))
        if (reason.isNotEmpty())
            Prose(uiText(UiMessages.connectionAndroidReason(reason = reason)), Modifier.padding(top = 2.dp))
        PillButton(
            uiText(UiMessages.connectionAndroidRetryNow()),
            {
                remote.reconnectNow()
                onClose()
            },
            Modifier.fillMaxWidth().padding(top = 14.dp),
        )
    }
}

object ScheduleJump {
    val requested = mutableStateMapOf<String, Long>()
}
