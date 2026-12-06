@file:Suppress("DEPRECATION")

package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.ConnCheckDirectRowView
import io.github.lewin671.remoteagent.core.proto.ConnProbeState
import io.github.lewin671.remoteagent.core.proto.ConnState as CoreConnState
import io.github.lewin671.remoteagent.core.proto.MachineLatencyState
import io.github.lewin671.remoteagent.core.proto.MachineLatencyView
import io.github.lewin671.remoteagent.core.proto.MachineListCardView
import io.github.lewin671.remoteagent.core.proto.SettingsViewModel
import java.text.NumberFormat
import java.util.Locale
import kotlinx.coroutines.delay

@Composable
fun ConnCheckSheet(onClose: () -> Unit) {
    val remote = LocalRemote.current
    val initialVm = remember(remote) { remote.coreHost.snapshotSettingsView() }
    val rawVm by remote.settingsView.collectAsState()
    val settingsView = if (rawVm != SettingsViewModel.getDefaultInstance()) rawVm else initialVm
    ConnCheckSheet(
        settingsView = settingsView,
        onClose = onClose,
        serverAddress = remote.account.server,
        reconnectNow = { remote.reconnectNow() },
        onStartCheck = { remote.coreHost.startConnCheck() },
        onStopCheck = { remote.coreHost.stopConnCheck() },
        onResetQuality = { remote.coreHost.resetConnectionQuality() },
    )
}

@Composable
internal fun ConnCheckSheet(
    settingsView: SettingsViewModel,
    onClose: () -> Unit,
    serverAddress: String,
    reconnectNow: () -> Unit,
    clock: () -> Long = System::currentTimeMillis,
    onStartCheck: () -> Unit = {},
    onStopCheck: () -> Unit = {},
    onResetQuality: () -> Unit = {},
) {
    val copy = uiText()
    val p = pal
    val currentOnStart by rememberUpdatedState(onStartCheck)
    val currentOnStop by rememberUpdatedState(onStopCheck)
    val cc = settingsView.connCheck
    val isConnected = cc.connState == CoreConnState.CONN_STATE_CONNECTED
    val startedAt = cc.connStartedAtMs.takeIf { it > 0L }
    val hasConnStep = cc.connStep.isCoreTextNotEmpty()
    val connecting = cc.isConnecting && hasConnStep && startedAt != null
    var tick by remember(startedAt) { mutableStateOf(clock()) }
    LaunchedEffect(connecting, startedAt) {
        if (connecting) {
            tick = clock()
            while (true) {
                delay(1000)
                tick = clock()
            }
        }
    }
    DisposableEffect(Unit) {
        currentOnStart()
        onDispose { currentOnStop() }
    }
    val busy = cc.serverState == ConnProbeState.CONN_PROBE_STATE_CHECKING || cc.machinesBusy
    val largeFont = LocalDensity.current.fontScale >= 1.8f
    val clipboard = LocalClipboardManager.current
    var copyFeedback by remember { mutableStateOf(0) }
    var confirmClearQuality by remember { mutableStateOf(false) }
    LaunchedEffect(copyFeedback) {
        if (copyFeedback != 0) {
            delay(if (copyFeedback < 0) 2500L else 1500L)
            copyFeedback = 0
        }
    }

    @Composable
    fun dotted(color: Color, text: String, ink: Color = p.ink2) =
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            StatusMark(MarkKind.ONLINE, size = 9.dp, color = color)
            Text(text, style = T.s17.digits(), color = ink, maxLines = 1, softWrap = false)
        }

    @Composable
    fun spinning(text: String) =
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            Spinner(p.ink, size = 12.dp, stroke = 1.5.dp)
            Text(text, style = T.s17.digits(), color = p.ink2, maxLines = 1, softWrap = false)
        }

    @Composable
    fun metricHeader(
        name: String,
        sub: String? = null,
        tag: String = "",
        tagA11y: String = "",
        verticalAlignment: Alignment.Vertical = Alignment.CenterVertically,
        modifier: Modifier = Modifier,
        value: @Composable () -> Unit,
    ) {
        @Composable
        fun titleAndSub() {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(name, style = T.s17, color = p.ink, modifier = Modifier.weight(1f, fill = false))
                if (tag.isNotEmpty()) DisambiguatorTag(tag, a11y = tagA11y)
            }
            if (!sub.isNullOrEmpty()) Text(sub, style = T.s13, color = p.ink2, modifier = Modifier.padding(top = 1.dp))
        }
        if (largeFont) {
            Column(modifier.fillMaxWidth()) {
                titleAndSub()
                Row(Modifier.fillMaxWidth().padding(top = 4.dp), horizontalArrangement = Arrangement.End) { value() }
            }
        } else {
            Row(modifier.fillMaxWidth(), verticalAlignment = verticalAlignment, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Column(Modifier.weight(1f)) { titleAndSub() }
                value()
            }
        }
    }

    @Composable
    fun standardLine(
        name: String,
        sub: String? = null,
        tag: String = "",
        tagA11y: String = "",
        value: @Composable () -> Unit,
    ) = metricHeader(
        name = name,
        sub = sub,
        tag = tag,
        tagA11y = tagA11y,
        modifier = Modifier.heightIn(min = 50.dp).padding(start = 18.dp, end = 16.dp, top = 11.dp, bottom = 11.dp),
        value = value,
    )

    @Composable
    fun serverResult() = when (cc.serverState) {
        ConnProbeState.CONN_PROBE_STATE_WORKING,
        ConnProbeState.CONN_PROBE_STATE_SLOW -> {
            val slow = cc.serverState == ConnProbeState.CONN_PROBE_STATE_SLOW
            val formatted = formatLatencyMs(cc.latencyMs.toLong().coerceAtLeast(0L))
            val label = copy(
                if (slow) UiMessages.connectionLatencyMsSlow(formatted)
                else UiMessages.connectionLatencyMs(formatted),
            )
            dotted(if (slow) p.faint else p.green, label)
        }
        ConnProbeState.CONN_PROBE_STATE_UNAVAILABLE -> {
            val err = uiText(cc.serverFailureText)
                .ifEmpty { uiText(cc.lastFailureText) }
                .ifEmpty { copy(UiMessages.connectionNoResponse()) }
            Text(
                err,
                style = T.s17,
                color = p.red,
                textAlign = TextAlign.End,
                modifier = Modifier.widthIn(max = 168.dp),
            )
        }
        ConnProbeState.CONN_PROBE_STATE_NOT_CHECKED -> {
            Text(
                copy(UiMessages.connectionNotChecked()),
                style = T.s17,
                color = p.ink2,
                maxLines = 1,
                softWrap = false,
            )
        }
        else -> spinning(copy(UiMessages.connectionChecking()))
    }

    @Composable
    fun machineLatencyValue(latency: MachineLatencyView) {
        val valText = uiText(latency.valueText)
        when (latency.state) {
            MachineLatencyState.MACHINE_LATENCY_STATE_MEASURING ->
                spinning(valText.ifEmpty { copy(UiMessages.connectionChecking()) })
            MachineLatencyState.MACHINE_LATENCY_STATE_DONE ->
                dotted(if (latency.slow) p.faint else p.green, valText)
            MachineLatencyState.MACHINE_LATENCY_STATE_FAILED ->
                Text(
                    valText,
                    style = T.s17,
                    color = p.red,
                    textAlign = TextAlign.End,
                    modifier = Modifier.widthIn(max = 168.dp),
                )
            else ->
                Text(
                    valText.ifEmpty { copy(UiMessages.connectionNotChecked()) },
                    style = T.s17,
                    color = p.ink2,
                    maxLines = 1,
                    softWrap = false,
                )
        }
    }

    @Composable
    fun machineLatencyRow(m: MachineListCardView, directRow: ConnCheckDirectRowView?, latency: MachineLatencyView) {
        val name = m.name.ifEmpty { m.machineId }
        val tagA11y = uiText(m.disambiguatorA11Y)
        val summary = when {
            latency.summaryOverrideText.isCoreTextNotEmpty() -> uiText(latency.summaryOverrideText)
            directRow != null && directRow.visible -> {
                val statusWord = uiText(directRow.statusText)
                val detailWord = uiText(directRow.detailText).takeIf { it.isNotEmpty() }
                listOfNotNull(statusWord.takeIf { it.isNotEmpty() }, detailWord).joinToString(" · ")
            }
            else -> ""
        }
        val a11y = uiText(latency.a11YText)
        val rowMod = Modifier
            .fillMaxWidth()
            .then(
                if (a11y.isNotEmpty()) Modifier.semantics(mergeDescendants = true) { contentDescription = a11y }
                else Modifier,
            )
            .padding(start = 18.dp, end = 16.dp, top = 13.dp, bottom = 13.dp)

        Column(rowMod) {
            metricHeader(
                name = name,
                sub = summary,
                tag = m.disambiguator,
                tagA11y = tagA11y,
                verticalAlignment = Alignment.Top,
            ) { machineLatencyValue(latency) }
            if (latency.segmentsCount > 0) {
                Column(Modifier.fillMaxWidth().padding(top = 8.dp)) {
                    for (seg in latency.segmentsList) {
                        val emphasized = seg.slow || seg.stuck
                        val segStyle = (if (emphasized) T.s13b else T.s13).copy(lineHeight = 20.sp)
                        val segColor = if (emphasized) p.ink else p.ink2
                        val label = uiText(seg.labelText)
                        val slowTag = if (seg.slow) uiText(seg.slowLabelText) else ""
                        val leftText = if (slowTag.isNotEmpty()) label + " · " + slowTag else label
                        val segVal = uiText(seg.valueText)
                        Row(
                            Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.Top,
                            horizontalArrangement = Arrangement.spacedBy(12.dp),
                        ) {
                            Text(leftText, style = segStyle, color = segColor, modifier = Modifier.weight(1f))
                            Text(
                                segVal,
                                style = segStyle.digits(),
                                color = segColor,
                                textAlign = TextAlign.End,
                                maxLines = 1,
                                softWrap = false,
                            )
                        }
                        val detail = uiText(seg.detailText)
                        if (detail.isNotEmpty()) {
                            Text(
                                detail,
                                style = T.s12.copy(lineHeight = 17.sp),
                                color = p.ink2,
                                modifier = Modifier.fillMaxWidth().padding(bottom = 3.dp),
                            )
                        }
                    }
                }
            }
            val note = uiText(latency.noteText)
            if (note.isNotEmpty()) {
                Text(
                    note,
                    style = T.s13,
                    color = p.ink2,
                    modifier = Modifier.fillMaxWidth().padding(top = if (latency.segmentsCount > 0) 4.dp else 8.dp),
                )
            }
        }
    }

    Sheet(onClose) {
        SheetHead(copy(UiMessages.homeConnectionCheck()), copy(UiMessages.commonDone()), onClose)
        Column(Modifier.fillMaxWidth().clip(Radii.R18).background(if (LocalOnSoft.current) p.raised else p.gbg)) {
            standardLine(copy(UiMessages.connectionLivePush())) {
                val connLabel = when (cc.connState) {
                    CoreConnState.CONN_STATE_CONNECTED -> copy(UiMessages.connectionConnected())
                    CoreConnState.CONN_STATE_CONNECTING -> copy(UiMessages.connectionConnectingConnCheck())
                    CoreConnState.CONN_STATE_RECONNECTING -> copy(UiMessages.connectionReconnectingConnCheck())
                    else ->
                        if (cc.everOnline) copy(UiMessages.connectionReconnectingConnCheck())
                        else copy(UiMessages.connectionUnreachable())
                }
                val dotColor = when {
                    isConnected -> p.green
                    cc.everOnline || cc.connState == CoreConnState.CONN_STATE_RECONNECTING -> p.orange
                    else -> p.faint
                }
                dotted(dotColor, connLabel)
            }
            HorizontalDivider(Modifier.padding(start = 18.dp), thickness = 0.5.dp, color = p.sep)
            val network = cc.networkAvailable
            standardLine(copy(UiMessages.connectionLocalNetwork())) {
                dotted(if (network) p.green else p.faint, if (network) copy(UiMessages.connectionWorking()) else copy(UiMessages.connectionUnavailable()))
            }
            HorizontalDivider(Modifier.padding(start = 18.dp), thickness = 0.5.dp, color = p.sep)
            standardLine(copy(UiMessages.securityServer()), serverAddress.substringAfter("://")) { serverResult() }
            for (m in settingsView.machinesList) {
                HorizontalDivider(Modifier.padding(start = 18.dp), thickness = 0.5.dp, color = p.sep)
                val directRow: ConnCheckDirectRowView? = if (m.online && m.member && m.hasDirectRow()) m.directRow else null
                if (m.online && m.hasLatency()) {
                    machineLatencyRow(m, directRow, m.latency)
                } else {
                    standardLine(m.name.ifEmpty { m.machineId }, tag = m.disambiguator, tagA11y = uiText(m.disambiguatorA11Y)) {
                        if (!m.online) {
                            dotted(p.faint, copy(UiMessages.settingsOffline()), p.ink2)
                        } else {
                            Text(
                                uiText(m.statusText).ifEmpty { copy(UiMessages.connectionNotChecked()) },
                                style = T.s17,
                                color = p.ink2,
                                maxLines = 1,
                                softWrap = false,
                            )
                        }
                    }
                }
            }
        }
        if (!isConnected) {
            val rawFailure = uiText(cc.lastFailureText)
            Hint(
                when {
                    connecting -> {
                        val seconds = ((tick - startedAt!!) / 1000).coerceAtLeast(0)
                        val failureClause = if (rawFailure.isEmpty()) "" else copy(UiMessages.connectionLastFailure(rawFailure))
                        copy(
                            UiMessages.connectionSecElapsed(
                                seconds.coerceAtMost(Int.MAX_VALUE.toLong()).toInt(),
                                uiText(cc.connStep),
                                failureClause,
                                copy(if (cc.everOnline) UiMessages.connectionReconnectingConnCheckLabel() else UiMessages.connectionConnectingConnCheckLabel()),
                            ),
                        )
                    }
                    rawFailure.isNotEmpty() -> copy(UiMessages.connectionLivePushIsNotConnectedSessionChangesMayBe(rawFailure))
                    !cc.networkAvailable || cc.connState == CoreConnState.CONN_STATE_NO_NETWORK ->
                        copy(UiMessages.connectionThisDeviceHasNoNetworkItWillReconnectWhen())
                    else -> copy(UiMessages.connectionLivePushIsNotConnected())
                },
            )
        }
        Hint(uiText(cc.footerText))
        Btns(Modifier.padding(top = 12.dp)) {
            if (!isConnected) PillButton(copy(UiMessages.connectionReconnectNow()), reconnectNow, Modifier.weight(1f), ButtonKind.INK)
            PillButton(
                copy(UiMessages.connectionTestAgain()),
                { currentOnStart() },
                Modifier.weight(1f),
                kind = if (isConnected) ButtonKind.INK else ButtonKind.SECONDARY,
                enabled = !busy,
            )
        }
        if (cc.qualityGroupsCount > 0) {
            val renderedGroups = cc.qualityGroupsList.map { g ->
                uiText(g.titleText) to g.rowsList.map { r -> uiText(r.labelText) to uiText(r.valueText) }
            }
            for ((title, rows) in renderedGroups) {
                if (title.isNotEmpty()) FieldLabel(title, Modifier.padding(top = 6.dp))
                if (rows.isNotEmpty()) {
                    SheetList {
                        rows.forEachIndexed { idx, (rowLabel, rowValue) ->
                            if (idx > 0) HorizontalDivider(Modifier.padding(start = 18.dp), thickness = 0.5.dp, color = p.sep)
                            Column(
                                Modifier.fillMaxWidth()
                                    .padding(start = 18.dp, end = 16.dp, top = 11.dp, bottom = 11.dp)
                                    .semantics(mergeDescendants = true) {},
                            ) {
                                Text(rowLabel, style = T.s15, color = p.ink)
                                if (rowValue.isNotEmpty()) {
                                    Text(
                                        rowValue,
                                        style = T.s13.digits(),
                                        color = p.ink2,
                                        modifier = Modifier.padding(top = 2.dp),
                                    )
                                }
                            }
                        }
                    }
                }
            }
            Btns(Modifier.padding(top = 12.dp)) {
                PillButton(
                    when (copyFeedback) {
                        1 -> copy(UiMessages.commonCopied())
                        -1 -> copy(UiMessages.transportDiagCopyPermission())
                        else -> copy(UiMessages.connectionQualityCopy())
                    },
                    {
                        runCatching { clipboard.setText(AnnotatedString(formatQualitySummary(renderedGroups))) }
                            .onSuccess { copyFeedback = 1 }
                            .onFailure { copyFeedback = -1 }
                    },
                    Modifier.weight(1f),
                    kind = ButtonKind.SECONDARY,
                )
                PillButton(
                    copy(UiMessages.connectionQualityClear()),
                    { confirmClearQuality = true },
                    Modifier.weight(1f),
                    kind = ButtonKind.SECONDARY,
                )
            }
        }
    }
    if (confirmClearQuality) {
        Alert(
            title = copy(UiMessages.connectionQualityClearConfirm()),
            text = "",
            confirm = copy(UiMessages.connectionQualityClear()),
            danger = true,
            onDismiss = { confirmClearQuality = false },
            onConfirm = {
                confirmClearQuality = false
                onResetQuality()
            },
        )
    }
}

private fun formatQualitySummary(groups: List<Pair<String, List<Pair<String, String>>>>): String =
    buildString {
        groups.forEachIndexed { idx, (title, rows) ->
            if (idx > 0) appendLine()
            if (title.isNotEmpty()) appendLine(title)
            for ((k, v) in rows) appendLine(if (v.isNotEmpty()) "$k: $v" else k)
        }
    }.trim()

private fun formatLatencyMs(ms: Long): String =
    NumberFormat.getIntegerInstance(Locale.US).format(ms)
