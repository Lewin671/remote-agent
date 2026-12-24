package io.github.lewin671.remoteagent.ui

import android.widget.Toast
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.LifecycleStartEffect
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.DirectDiagnosticsViewModel
import io.github.lewin671.remoteagent.core.proto.MachinePollMode
import io.github.lewin671.remoteagent.core.proto.MachineSettingsViewModel
import io.github.lewin671.remoteagent.core.proto.MachineStatusDot
import io.github.lewin671.remoteagent.proto.Agent
import io.github.lewin671.remoteagent.proto.ApprovalMode
import java.util.UUID
import kotlinx.coroutines.launch

/**
 * 电脑详情: 4 core modules (电脑状态, 额度与用量, 编程 CLI, 运行与存储) + 管理.
 * Renders Core's [MachineSettingsViewModel] directly.
 */
@Composable
fun DeviceScreen(
    id: String,
    openDirect: Boolean = false,
    initialAgent: Agent? = null,
) {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    val initialVm = remember(remote, id) { remote.coreHost.snapshotMachineSettingsView(id) }
    val rawVm by remote.machineSettingsView.collectAsState()
    val vm = if (rawVm.machineId == id) rawVm else initialVm
    val doneMsg = uiText(vm.management.action.succeededText)
    val diagVm by remote.coreHost.directDiagnosticsView.collectAsState()
    LaunchedEffect(remote, id) {
        remote.coreHost.clearDeviceAction(id)
        remote.coreHost.openMachineSettings(id)
    }
    DisposableEffect(remote, id) {
        onDispose { remote.coreHost.clearDeviceAction(id) }
    }
    if (vm.showStatusEntry) {
        val watcherId = remember(remote, id) { UUID.randomUUID().toString() }
        LifecycleStartEffect(remote, id) {
            remote.coreHost.watchMachineStatus(watcherId, id, true, MachinePollMode.MACHINE_POLL_MODE_OVERVIEW)
            onStopOrDispose {
                remote.coreHost.watchMachineStatus(watcherId, id, false, MachinePollMode.MACHINE_POLL_MODE_OVERVIEW)
            }
        }
    }
    DeviceScreenContent(
        vm = vm,
        directDiagnostics = diagVm,
        openDirect = openDirect,
        initialAgent = initialAgent,
        onOpenStatus = { nav.machineStatus(id) },
        onOpenQuota = { nav.quota(id) },
        onOpenUsage = { nav.openUsage(id, Agent.AGENT_UNSPECIFIED, "") },
        onToggleDirect = { enabled -> remote.coreHost.updateDirectPreference(id, enabled) },
        onRetryDirect = { scope.launch { remote.retryDirect(id) } },
        onOpenDirectDiag = { remote.coreHost.openDirectDiagnostics(id) },
        onCloseDirectDiag = { remote.coreHost.closeDirectDiagnostics(id) },
        onOpenStorage = { nav.deviceStorage(id) },
        onOpenProjects = { nav.manageMachineProjects(id) },
        onRetrySettings = { remote.coreHost.openMachineSettings(id) },
        onSelectAgent = { agent -> remote.coreHost.selectMachineSettingsAgent(id, agent) },
        onToggleAgent = { agent, enabled -> remote.coreHost.toggleMachineAgent(id, agent, enabled) },
        onUpdateAgentDefaults = { agent, model, effort, mode ->
            remote.coreHost.updateMachineAgentDefaults(id, agent, model = model, effort = effort, mode = mode)
        },
        onUpdateAgentOrchestrator = { agent, patch ->
            remote.coreHost.updateMachineAgentDefaults(
                id,
                agent,
                model = patch.model,
                effort = patch.effort,
                orchestratorPlannerModel = patch.orchestratorPlannerModel,
                orchestratorPlannerEffort = patch.orchestratorPlannerEffort,
                orchestratorExecutorModel = patch.orchestratorExecutorModel,
                orchestratorExecutorEffort = patch.orchestratorExecutorEffort,
            )
        },
        onUpdateDaemonSettings = { timeoutSec, idleMin, quotaBytes, clean ->
            remote.coreHost.updateMachineDaemonSettings(
                id,
                approvalTimeoutSeconds = timeoutSec,
                idleCloseMinutes = idleMin,
                imageUploadQuotaBytes = quotaBytes,
                cleanImages = clean,
            )
        },
        onRejoin = { nav.rejoin(id) },
        onRemove = { remote.coreHost.removeDevice(id) },
        onDeleteRecords = { remote.coreHost.deleteMachineRecords(id) },
        onRemoved = {
            if (doneMsg.isNotEmpty()) Toast.makeText(ctx, doneMsg, Toast.LENGTH_SHORT).show()
            nav.back()
        },
    )
}

@Composable
internal fun DeviceScreenContent(
    vm: MachineSettingsViewModel,
    directDiagnostics: DirectDiagnosticsViewModel = DirectDiagnosticsViewModel.getDefaultInstance(),
    openDirect: Boolean = false,
    initialAgent: Agent? = null,
    onOpenStatus: () -> Unit = {},
    onOpenQuota: () -> Unit = {},
    onOpenUsage: () -> Unit = {},
    onToggleDirect: (Boolean) -> Unit = {},
    onRetryDirect: () -> Unit = {},
    onOpenDirectDiag: () -> Unit = {},
    onCloseDirectDiag: () -> Unit = {},
    onOpenStorage: () -> Unit = {},
    onOpenProjects: (String) -> Unit = {},
    onRetrySettings: () -> Unit = {},
    onSelectAgent: (Agent) -> Unit = {},
    onUpdateAgentDefaults: (agent: Agent, model: String?, effort: String?, mode: ApprovalMode?) -> Unit = { _, _, _, _ -> },
    onUpdateAgentOrchestrator: (agent: Agent, patch: ModelSelectionPatch) -> Unit = { _, _ -> },
    onUpdateDaemonSettings: (approvalTimeoutSeconds: Int?, idleCloseMinutes: Int?, imageUploadQuotaBytes: Long?, cleanImages: Boolean) -> Unit = { _, _, _, _ -> },
    onRejoin: () -> Unit = {},
    onRemove: () -> Unit = {},
    onDeleteRecords: () -> Unit = {},
    onRemoved: () -> Unit = {},
    onToggleAgent: (Agent, Boolean) -> Unit = { _, _ -> },
) {
    val copy = uiText()
    val p = pal
    var confirmRemove by remember(vm.machineId) { mutableStateOf(false) }
    var confirmDeleteRecords by remember(vm.machineId) { mutableStateOf(false) }
    val mgmt = vm.management
    val actionBusy = mgmt.action.busy
    val actionError = uiText(mgmt.action.errorText)
    val actionDone = uiText(mgmt.action.succeededText)
    OnDeviceActionSucceeded(vm.machineId, mgmt.action.succeededSeq, onRemoved)
    var showDirectSheet by remember(vm.machineId, openDirect) { mutableStateOf(openDirect) }
    var openCliAgent by remember(vm.machineId, initialAgent) {
        mutableStateOf(
            initialAgent?.takeIf {
                it != Agent.AGENT_UNSPECIFIED && it != Agent.UNRECOGNIZED
            },
        )
    }
    var pickTimeout by remember(vm.machineId) { mutableStateOf(false) }
    var pickIdleClose by remember(vm.machineId) { mutableStateOf(false) }

    val title = vm.name.ifEmpty { vm.machineId }
    val headerSub = uiText(vm.headerSubtitle).ifEmpty { null }
    val headerDot = vm.headerDot.takeIf { it != MachineStatusDot.MACHINE_STATUS_DOT_UNSPECIFIED }
    PageScaffold(title, subtitle = headerSub, subtitleDot = headerDot) {
        if (!vm.found) {
            PageNote(actionDone.ifEmpty { uiText(vm.offlineOrMismatchBanner) })
            return@PageScaffold
        }
        Column(Modifier.weight(1f).settingsReadableColumn().verticalScrollFaded().padding(top = 8.dp)) {
            MachineStateNotice(vm)

            // Module 0: 电脑状态
            if (vm.showStatusEntry) {
                MachineRingsCard(
                    vm.statusRingsList,
                    vm.member && vm.online && vm.protocolMismatch == 0,
                    onOpen = onOpenStatus,
                    dot = vm.statusCardDot,
                    badge = uiText(vm.statusCardBadge),
                    warn = vm.statusCardWarn,
                )
            }

            // Module 1: 额度与用量
            if (vm.quotaRowsList.isNotEmpty() || vm.showUsageEntry) {
                SectionLabel(copy(UiMessages.settingsSectionQuotaAndUsage()))
                val rows: List<@Composable () -> Unit> = buildList {
                    for (sec in vm.quotaRowsList) {
                        add {
                            val primary = uiText(sec.summaryPrimaryText)
                            val window = uiText(sec.summaryWindowText)
                            val trailingText = if (primary.isNotEmpty()) {
                                buildAnnotatedString {
                                    withStyle(
                                        SpanStyle(
                                            color = if (sec.summaryPrimaryWarn) p.waitInk else p.ink2,
                                            fontWeight = if (sec.summaryPrimaryWarn) FontWeight.SemiBold else FontWeight.Normal,
                                        ),
                                    ) { append(primary) }
                                    if (window.isNotEmpty()) {
                                        withStyle(SpanStyle(color = p.ink2)) { append(" · "); append(window) }
                                    }
                                }
                            } else AnnotatedString("")
                            AlignedNavRow(
                                onClick = onOpenQuota,
                                leading = { AgentMarks.of(sec.agent)?.let { Icon(it, null, Modifier.size(20.dp), p.ink2) } },
                                value = { if (trailingText.isNotEmpty()) Text(trailingText, style = rowValueStyle.digits(), maxLines = 1, overflow = TextOverflow.Ellipsis) },
                                trailing = { Arrow(p.ink3, T.s15) },
                            ) {
                                Text(sec.agentName, style = rowTitleStyle, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            }
                        }
                    }
                    if (vm.showUsageEntry) {
                        add {
                            val usageSummary = uiText(vm.usageSummaryText)
                                .ifEmpty { uiText(vm.usageEmptyText) }
                                .ifEmpty { copy(UiMessages.settingsUsageSummaryEmpty()) }
                            AlignedNavRow(
                                onClick = onOpenUsage,
                                leading = { Ic(Lucide.Gauge, 20.dp, p.ink2) },
                                value = { if (usageSummary.isNotEmpty()) Text(usageSummary, style = rowValueStyle.digits(), color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                                trailing = { Arrow(p.ink3, T.s15) },
                            ) {
                                Text(copy(UiMessages.settingsUsageAndSpeed()), style = rowTitleStyle, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            }
                        }
                    }
                }
                ClientsAlignedCard(rows = rows)
            }

            // Module 2: 编程 CLI
            if (vm.cliVersionsList.isNotEmpty()) {
                SectionLabel(copy(UiMessages.settingsSectionCodingClis()))
                val changed = uiText(vm.cliSwitchesBanner)
                if (changed.isNotEmpty()) PageNotice(changed, if (vm.cliSwitchesBannerIsError) NoticeTone.ERROR else NoticeTone.PLAIN)
                ClientsAlignedCard(
                    rows = vm.cliVersionsList.map { cli ->
                        @Composable {
                            val modelLbl = uiText(cli.defaultModelLabel)
                            val modeLbl = uiText(cli.defaultModeLabel)
                            AlignedNavRow(
                                onClick = { openCliAgent = cli.agent },
                                leading = {
                                    AgentMarks.of(cli.agent)?.let {
                                        Icon(it, null, Modifier.size(20.dp), if (cli.enabled) p.ink2 else p.ink3)
                                    }
                                },
                                value = { CliDefaults(cli.enabled, uiText(cli.disabledLabel), modelLbl, modeLbl, cli.defaultModeDanger) },
                                trailing = { Arrow(p.ink3, T.s15) },
                            ) {
                                Text(cli.name, style = rowTitleStyle, color = if (cli.enabled) p.ink else p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                if (!cli.verified) {
                                    Text(
                                        buildAnnotatedString {
                                            withStyle(SpanStyle(fontWeight = FontWeight.SemiBold)) { append(copy(UiMessages.settingsCliUnverifiedShort())) }
                                            // No version read: only the word, not 「· —」.
                                            if (cli.version.isNotEmpty()) append(" · " + cli.version)
                                        },
                                        style = T.s13,
                                        color = p.ink2,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                        modifier = Modifier.padding(top = 2.dp),
                                    )
                                }
                            }
                        }
                    },
                )
            }

            // Module 3: 运行与存储
            MachineSettingsNotices(vm, onRetrySettings)
            SectionLabel(copy(UiMessages.settingsSectionRuntimeAndStorage()))
            // Where the computer has not said what a row is set to, the row says 「—」 and cannot be opened.
            val editable = vm.editable && !vm.savePending
            Group(rows = buildList {
                if (vm.member && vm.hasConnection()) add {
                    val conn = vm.connection
                    GRow(
                        copy(UiMessages.transportDirect()),
                        uiText(conn.rowValueText),
                        onClick = { showDirectSheet = true },
                        chevron = true,
                        singleLineValue = true,
                        sub = uiText(conn.rowSubtitleText).ifEmpty { null },
                        valueLead = {
                            if (conn.rowSpinning) Spinner(p.ink2, size = 13.dp)
                            else if (conn.rowDot != MachineStatusDot.MACHINE_STATUS_DOT_UNSPECIFIED) StatusDotView(conn.rowDot, size = 8.dp)
                        },
                    )
                }
                add {
                    GRow(
                        copy(UiMessages.settingsApprovalTimeout()),
                        vm.approvalTimeoutChoicesList.firstOrNull { it.selected }?.let { uiText(it.label) } ?: "—",
                        onClick = { pickTimeout = true },
                        chevron = true,
                        enabled = editable && vm.approvalTimeoutChoicesCount > 0,
                        singleLineValue = true,
                    )
                }
                add {
                    GRow(
                        copy(UiMessages.settingsIdleCloseShort()),
                        vm.idleCloseChoicesList.firstOrNull { it.selected }?.let { uiText(it.label) } ?: "—",
                        onClick = { pickIdleClose = true },
                        chevron = true,
                        enabled = editable && vm.idleCloseChoicesCount > 0,
                        singleLineValue = true,
                    )
                }
                add {
                    GRow(
                        copy(UiMessages.settingsAttachmentStorage()),
                        uiText(vm.attachmentStorage.summaryText).ifEmpty { "—" },
                        onClick = onOpenStorage,
                        chevron = true,
                        enabled = vm.member && vm.protocolMismatch == 0,
                        valueColor = if (vm.attachmentStorage.summaryWarn) p.waitInk else null,
                        singleLineValue = true,
                    )
                }
            })

            // Module 4: 管理 + Bottom Danger
            SectionLabel(copy(UiMessages.settingsSectionManagement()))
            val projectCountLabel = uiText(vm.projectCountText)
            val mgmtRows: List<@Composable () -> Unit> = buildList {
                if (projectCountLabel.isNotEmpty()) {
                    add {
                        GRow(
                            copy(UiMessages.settingsProjectsRow()),
                            projectCountLabel,
                            singleLineValue = true,
                            onClick = { onOpenProjects(vm.machineId) },
                            chevron = true,
                        )
                    }
                }
                add {
                    GRow(
                        copy(UiMessages.settingsDeviceId()),
                        trailing = {
                            Text(
                                vm.shortId,
                                style = rowValueStyle.copy(fontFamily = FontFamily.Monospace),
                                color = p.ink2,
                                maxLines = 1,
                            )
                        },
                    )
                }
            }
            Group(rows = mgmtRows)

            if (mgmt.canRejoin) {
                Group(rows = listOf { GRow(uiText(mgmt.rejoinLabel), onClick = onRejoin, enabled = !actionBusy) })
            }
            if (mgmt.canDeleteRecords) {
                Group(rows = listOf { GRow(uiText(mgmt.deleteRecordsLabel), onClick = { confirmDeleteRecords = true }, danger = true, enabled = !actionBusy) })
            }
            if (mgmt.canRemove) {
                Group(rows = listOf { GRow(uiText(mgmt.removeLabel), onClick = { confirmRemove = true }, danger = true, enabled = !actionBusy) })
            }
            GroupNote(uiText(mgmt.explanationText))
            if (actionError.isNotEmpty()) PageNotice(actionError, NoticeTone.ERROR)
            if (actionDone.isNotEmpty()) PageNotice(actionDone)
            Spacer(Modifier.height(24.dp))
        }
    }

    if (confirmRemove && mgmt.canRemove) {
        Alert(
            uiText(mgmt.removeConfirmTitle),
            uiText(mgmt.removeConfirmText),
            uiText(mgmt.removeConfirmOk),
            danger = true,
            onDismiss = { confirmRemove = false },
        ) {
            confirmRemove = false
            onRemove()
        }
    }
    if (confirmDeleteRecords && mgmt.canDeleteRecords) {
        Alert(
            uiText(mgmt.deleteRecordsConfirmTitle),
            uiText(mgmt.deleteRecordsConfirmText),
            uiText(mgmt.deleteRecordsConfirmOk),
            danger = true,
            onDismiss = { confirmDeleteRecords = false },
        ) {
            confirmDeleteRecords = false
            onDeleteRecords()
        }
    }

    val openCli = openCliAgent?.let { ag -> vm.cliVersionsList.firstOrNull { it.agent == ag } }
    if (openCli != null) {
        CliSettingsSheet(
            vm = vm,
            cli = openCli,
            onSelectAgent = onSelectAgent,
            onToggleAgent = onToggleAgent,
            onUpdateDefaults = onUpdateAgentDefaults,
            onUpdateOrchestrator = onUpdateAgentOrchestrator,
            onClose = { openCliAgent = null },
        )
    }

    if (showDirectSheet && vm.hasConnection()) {
        DirectConnectionSheet(
            machineId = vm.machineId,
            view = vm.connection,
            diagVm = directDiagnostics,
            onToggle = onToggleDirect,
            onRetry = onRetryDirect,
            onOpenDiag = onOpenDirectDiag,
            onCloseDiag = onCloseDirectDiag,
            onClose = { showDirectSheet = false },
        )
    }

    if (pickTimeout && vm.approvalTimeoutChoicesList.isNotEmpty()) {
        ChoiceSheet(
            copy(UiMessages.settingsApprovalTimeout()),
            vm.approvalTimeoutChoicesList.map { uiText(it.label) to null },
            vm.approvalTimeoutChoicesList.indexOfFirst { it.selected }.coerceAtLeast(0),
            footer = copy(UiMessages.settingsTimeoutFooter()),
            onPick = { i ->
                pickTimeout = false
                onUpdateDaemonSettings(vm.approvalTimeoutChoicesList[i].seconds, null, null, false)
            },
            onClose = { pickTimeout = false },
        )
    }
    if (pickIdleClose && vm.idleCloseChoicesList.isNotEmpty()) {
        ChoiceSheet(
            copy(UiMessages.settingsIdleCloseShort()),
            vm.idleCloseChoicesList.map { uiText(it.label) to null },
            vm.idleCloseChoicesList.indexOfFirst { it.selected }.coerceAtLeast(0),
            footer = copy(UiMessages.settingsSessionsEndAutomaticallyAfterThisMuchInactivityNotRunning()),
            onPick = { i ->
                pickIdleClose = false
                onUpdateDaemonSettings(null, vm.idleCloseChoicesList[i].minutes, null, false)
            },
            onClose = { pickIdleClose = false },
        )
    }
}

/**
 * What a CLI starts with, in one line: its model and approval mode. 完全放行 is a warning and is never
 * cut; the model beside it gives way, and takes the dot between them with it.
 */
@Composable
private fun RowScope.CliDefaults(enabled: Boolean, disabled: String, model: String, mode: String, danger: Boolean) {
    val p = pal
    if (!enabled) return Text(disabled, style = rowValueStyle, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
    val before = if (danger) (if (model.isNotEmpty() && mode.isNotEmpty()) "$model ·" else model) else listOf(model, mode).filter { it.isNotEmpty() }.joinToString(" · ")
    if (before.isNotEmpty()) Text(before, style = rowValueStyle, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
    if (danger && mode.isNotEmpty()) Text(mode, style = rowValueStyle, color = p.red, softWrap = false, maxLines = 1)
}

/** What keeps a computer's settings from being changed at all: it left the account, it is away, or one side needs an update. */
@Composable
internal fun MachineStateNotice(vm: MachineSettingsViewModel) {
    val text = uiText(vm.removedBanner).ifEmpty { uiText(vm.offlineOrMismatchBanner) }
    // Only an update is for the user to do.
    if (text.isNotEmpty()) PageNotice(text, if (vm.member && vm.online && vm.protocolMismatch != 0) NoticeTone.WARN else NoticeTone.PLAIN)
}

/** What went wrong reading or saving a computer's settings. */
@Composable
internal fun MachineSettingsNotices(vm: MachineSettingsViewModel, onRetry: () -> Unit) {
    val unread = uiText(vm.settingsError)
    val unsaved = uiText(vm.saveError)
    if (vm.online && unread.isNotEmpty()) PageNotice(unread, NoticeTone.ERROR, uiText(UiMessages.commonRetry()), onRetry)
    if (unsaved.isNotEmpty()) {
        // Nobody knows whether it was saved: reading it again tells.
        if (vm.saveUnknown) PageNotice(unsaved, NoticeTone.WARN, uiText(UiMessages.settingsIosReload()), onRetry)
        else PageNotice(unsaved, NoticeTone.ERROR)
    }
}
