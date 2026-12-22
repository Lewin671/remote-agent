package io.github.lewin671.remoteagent.ui

import android.widget.Toast
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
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
import io.github.lewin671.remoteagent.core.proto.OrchestratorPanelMode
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
    onToggleAgent: ((Agent, Boolean) -> Unit)? = null,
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
    var pickModelAgent by remember(vm.machineId) { mutableStateOf<Agent?>(null) }
    var pickEffortAgent by remember(vm.machineId) { mutableStateOf<Agent?>(null) }
    var pickModeAgent by remember(vm.machineId) { mutableStateOf<Agent?>(null) }
    var pickOrchRoleTarget by remember(vm.machineId) { mutableStateOf<Pair<Agent, OrchestratorRole>?>(null) }
    var pickOrchPresetAgent by remember(vm.machineId) { mutableStateOf<Agent?>(null) }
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
        Column(Modifier.weight(1f).settingsReadableColumn().verticalScrollFaded()) {
            val topBanner = uiText(vm.removedBanner).ifEmpty { uiText(vm.offlineOrMismatchBanner) }
            if (topBanner.isNotEmpty()) {
                Notice(topBanner, Modifier.padding(horizontal = 16.dp).padding(bottom = 12.dp))
            }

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
                                            color = if (sec.summaryPrimaryWarn) p.orangeInk else p.ink2,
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
                                trailing = {
                                    if (trailingText.isNotEmpty()) {
                                        Text(
                                            trailingText,
                                            style = T.s15.digits(),
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                            modifier = Modifier.widthIn(max = 200.dp),
                                        )
                                    }
                                    Arrow(p.ink3, T.s15)
                                },
                            ) {
                                Text(sec.agentName, style = T.s17, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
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
                                trailing = {
                                    if (usageSummary.isNotEmpty()) {
                                        Text(
                                            usageSummary,
                                            style = T.s15.digits(),
                                            color = p.ink2,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                            modifier = Modifier.widthIn(max = 200.dp),
                                        )
                                    }
                                    Arrow(p.ink3, T.s15)
                                },
                            ) {
                                Text(copy(UiMessages.settingsUsageAndSpeed()), style = T.s17, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            }
                        }
                    }
                }
                ClientsAlignedCard(rows = rows)
            }

            // Module 2: 编程 CLI
            if (vm.cliVersionsList.isNotEmpty()) {
                SectionLabel(copy(UiMessages.settingsSectionCodingClis()))
                val conflictBanner = uiText(vm.cliSwitchesConflictBanner)
                if (conflictBanner.isNotEmpty()) {
                    Notice(
                        conflictBanner,
                        Modifier.padding(horizontal = 16.dp).padding(bottom = 8.dp),
                        tone = NoticeTone.WARN,
                    )
                }
                ClientsAlignedCard(
                    rows = vm.cliVersionsList.map { cli ->
                        @Composable {
                            val verText = cli.version.ifEmpty { copy(UiMessages.settingsAndroidUnknown()) }
                            val modelLbl = uiText(cli.defaultModelLabel)
                            val modeLbl = uiText(cli.defaultModeLabel)
                            AlignedNavRow(
                                onClick = {
                                    onSelectAgent(cli.agent)
                                    openCliAgent = cli.agent
                                },
                                nameFirst = true,
                                leading = {
                                    AgentMarks.of(cli.agent)?.let {
                                        Icon(it, null, Modifier.size(20.dp), if (cli.enabled) p.ink2 else p.ink3)
                                    }
                                },
                                trailing = {
                                    if (!cli.enabled) {
                                        Text(uiText(cli.disabledLabel), style = T.s13, color = p.ink2, softWrap = false, maxLines = 1)
                                    } else {
                                        // 完全放行 is a warning and is never cut; what is beside it is.
                                        val danger = cli.defaultModeDanger
                                        if (modelLbl.isNotEmpty()) {
                                            Text(
                                                modelLbl, style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis,
                                                modifier = if (danger) Modifier.weight(1f, fill = false) else Modifier.widthIn(max = 110.dp),
                                            )
                                        }
                                        if (modelLbl.isNotEmpty() && modeLbl.isNotEmpty()) {
                                            Text("·", style = T.s13, color = p.ink2, softWrap = false, maxLines = 1)
                                        }
                                        if (modeLbl.isNotEmpty()) {
                                            Text(
                                                modeLbl, style = T.s13, color = if (danger) p.red else p.ink2, softWrap = false, maxLines = 1,
                                                overflow = TextOverflow.Ellipsis,
                                                modifier = if (danger) Modifier else Modifier.weight(1f, fill = false),
                                            )
                                        }
                                    }
                                    Arrow(p.ink3, T.s15)
                                },
                            ) {
                                Text(cli.name, style = T.s17, color = if (cli.enabled) p.ink else p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                if (!cli.verified) {
                                    Text(
                                        buildAnnotatedString {
                                            withStyle(SpanStyle(color = p.ink2, fontWeight = FontWeight.SemiBold)) {
                                                append(copy(UiMessages.settingsCliUnverifiedShort()))
                                            }
                                            withStyle(SpanStyle(color = p.ink2)) { append(" · "); append(verText) }
                                        },
                                        style = T.s13,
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
            val readError = uiText(vm.settingsError)
            val saveErr = uiText(vm.saveError)
            val editableControls = vm.editable && !vm.savePending
            if (vm.online && readError.isNotEmpty()) {
                Notice(
                    readError,
                    Modifier.padding(horizontal = 16.dp).padding(bottom = 8.dp),
                    NoticeTone.ERROR,
                    action = copy(UiMessages.commonRetry()),
                    onAction = onRetrySettings,
                )
            }
            if (vm.saveUnknown && saveErr.isNotEmpty()) {
                Notice(
                    saveErr,
                    Modifier.padding(horizontal = 16.dp).padding(bottom = 8.dp),
                    NoticeTone.WARN,
                    action = copy(UiMessages.settingsIosReload()),
                    onAction = onRetrySettings,
                )
            } else if (saveErr.isNotEmpty()) {
                Notice(
                    saveErr,
                    Modifier.padding(horizontal = 16.dp).padding(bottom = 8.dp),
                    NoticeTone.ERROR,
                )
            }
            SectionLabel(copy(UiMessages.settingsSectionRuntimeAndStorage()))
            val timeoutLabel = vm.approvalTimeoutChoicesList.firstOrNull { it.selected }?.let { uiText(it.label) }
                ?: if (vm.settingsLoading && vm.approvalTimeoutChoicesList.isEmpty()) copy(UiMessages.projectsReadingDirectory()) else "—"
            val idleLabel = vm.idleCloseChoicesList.firstOrNull { it.selected }?.let { uiText(it.label) }
                ?: if (vm.settingsLoading && vm.idleCloseChoicesList.isEmpty()) copy(UiMessages.projectsReadingDirectory()) else "—"
            val storageSummary = uiText(vm.attachmentStorage.summaryText).ifEmpty { "—" }
            val runtimeRows: List<@Composable () -> Unit> = buildList {
                if (vm.member && vm.hasConnection()) {
                    add {
                        val conn = vm.connection
                        val rowVal = uiText(conn.rowValueText).ifEmpty { uiText(conn.statusText) }
                        val rowSub = uiText(conn.rowSubtitleText)
                        AlignedNavRow(
                            onClick = { showDirectSheet = true },
                            startPadding = 18.dp,
                            trailing = {
                                when {
                                    conn.rowSpinning -> Spinner(p.ink2, size = 12.dp)
                                    conn.rowDot != MachineStatusDot.MACHINE_STATUS_DOT_UNSPECIFIED ->
                                        StatusDotView(conn.rowDot, size = 7.dp)
                                }
                                if (rowVal.isNotEmpty()) {
                                    Text(rowVal, style = T.s15.digits(), color = p.ink2, maxLines = 1)
                                }
                                Arrow(p.ink3, T.s15)
                            },
                        ) {
                            Text(copy(UiMessages.transportDirect()), style = T.s17, color = p.ink, maxLines = 1)
                            if (rowSub.isNotEmpty()) {
                                Text(rowSub, style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            }
                        }
                    }
                }
                add {
                    GRow(
                        copy(UiMessages.settingsApprovalTimeout()),
                        timeoutLabel,
                        singleLineValue = true,
                        onClick = if (editableControls && vm.approvalTimeoutChoicesList.isNotEmpty()) ({ pickTimeout = true }) else null,
                        chevron = true,
                    )
                }
                add {
                    GRow(
                        copy(UiMessages.settingsAutomaticallyEndIdleSessions()),
                        idleLabel,
                        singleLineValue = true,
                        onClick = if (editableControls && vm.idleCloseChoicesList.isNotEmpty()) ({ pickIdleClose = true }) else null,
                        chevron = true,
                    )
                }
                add {
                    GRow(
                        copy(UiMessages.settingsAttachmentStorage()),
                        storageSummary,
                        valueColor = if (vm.attachmentStorage.summaryWarn) p.orangeInk else null,
                        singleLineValue = true,
                        onClick = if (vm.member && vm.protocolMismatch == 0) onOpenStorage else null,
                        chevron = true,
                    )
                }
            }
            Group(rows = runtimeRows)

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
                                style = T.s13.copy(fontFamily = FontFamily.Monospace),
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
            val expHint = uiText(mgmt.explanationText)
            if (expHint.isNotEmpty()) {
                Hint(expHint, Modifier.padding(bottom = 8.dp), inset = 32.dp)
            }
            if (actionError.isNotEmpty()) {
                Notice(actionError, Modifier.padding(16.dp), NoticeTone.ERROR)
            }
            if (actionDone.isNotEmpty()) {
                Notice(actionDone, Modifier.padding(16.dp))
            }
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
            editableDefaults = vm.editable && !vm.savePending,
            readError = uiText(vm.settingsError),
            onRetrySettings = onRetrySettings,
            onToggleAgent = onToggleAgent,
            onPickModel = { pickModelAgent = openCli.agent },
            onPickEffort = { pickEffortAgent = openCli.agent },
            onPickMode = { pickModeAgent = openCli.agent },
            onClose = { openCliAgent = null },
            onPickOrchestratorRole = { role -> pickOrchRoleTarget = openCli.agent to role },
            onPickOrchestratorPreset = { pickOrchPresetAgent = openCli.agent },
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

    fun defaultsFor(agent: Agent?) = agent?.let { ag ->
        vm.cliVersionsList.firstOrNull { it.agent == ag && it.hasDefaults() }?.let { ag to it.defaults }
    }

    val modelTarget = defaultsFor(pickModelAgent)
    if (modelTarget != null && modelTarget.second.modelChoicesList.isNotEmpty()) {
        val (targetAgent, d) = modelTarget
        val opts = d.modelChoicesList.map { uiText(it.label) to it.desc.ifEmpty { null } }
        ChoiceSheet(
            copy(UiMessages.settingsAndroidValue1DefaultModelForNewSessions(d.agentName)),
            opts,
            d.modelChoicesList.indexOfFirst { it.selected }.coerceAtLeast(0),
            onPick = { i ->
                pickModelAgent = null
                onUpdateAgentDefaults(targetAgent, d.modelChoicesList[i].id, "", null)
            },
            onClose = { pickModelAgent = null },
        )
    }

    val orchRoleTarget = pickOrchRoleTarget?.let { (ag, role) ->
        defaultsFor(ag)?.takeIf { it.second.hasOrchestrator() && it.second.orchestrator.mode == OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_DUAL_ROLE }?.let { Triple(ag, it.second, role) }
    }
    if (orchRoleTarget != null) {
        val (targetAgent, d, initialRole) = orchRoleTarget
        var activeRole by remember(targetAgent, initialRole) { mutableStateOf(initialRole) }
        AdaptiveSheet(onClose = { pickOrchRoleTarget = null }) {
            SheetHead("Orchestrator", copy(UiMessages.commonDone()), { pickOrchRoleTarget = null }, onBack = { pickOrchRoleTarget = null })
            OrchestratorRoleEditor(
                orch = d.orchestrator,
                role = activeRole,
                onRoleChange = { activeRole = it },
                enabled = vm.editable && !vm.savePending,
                onSelect = { patch -> onUpdateAgentOrchestrator(targetAgent, patch) },
            )
        }
    }

    val orchPresetTarget = defaultsFor(pickOrchPresetAgent)?.takeIf { it.second.hasOrchestrator() && it.second.orchestrator.presetsCount > 0 }
    if (orchPresetTarget != null) {
        val (targetAgent, d) = orchPresetTarget
        val presets = d.orchestrator.presetsList
        ChoiceSheet(
            copy(UiMessages.modelsOrchestratorPlannerModel()),
            presets.map { it.shortName to null },
            presets.indexOfFirst { it.checked }.coerceAtLeast(0),
            onPick = { i ->
                pickOrchPresetAgent = null
                onUpdateAgentDefaults(targetAgent, presets[i].slug, "", null)
            },
            onClose = { pickOrchPresetAgent = null },
        )
    }

    val effortTarget = defaultsFor(pickEffortAgent)
    if (effortTarget != null && effortTarget.second.effortChoicesList.isNotEmpty()) {
        val (targetAgent, d) = effortTarget
        val opts = d.effortChoicesList.map { uiText(it.label) to null }
        ChoiceSheet(
            copy(UiMessages.modelsEffort()),
            opts,
            d.effortChoicesList.indexOfFirst { it.selected }.coerceAtLeast(0),
            onPick = { i ->
                pickEffortAgent = null
                onUpdateAgentDefaults(targetAgent, d.selectedModel, d.effortChoicesList[i].id, null)
            },
            onClose = { pickEffortAgent = null },
        )
    }

    val modeTarget = defaultsFor(pickModeAgent)
    if (modeTarget != null && modeTarget.second.modeChoicesList.isNotEmpty()) {
        val (targetAgent, d) = modeTarget
        val autoNotice = uiText(d.autoUnavailableNotice)
        val opts = d.modeChoicesList.map { c ->
            val reason = uiText(c.disabledReason).ifEmpty { if (c.disabled) autoNotice else "" }
            uiText(c.label) to reason.ifEmpty { null }
        }
        ChoiceSheet(
            copy(UiMessages.settingsAndroidValue1ApprovalMode(d.agentName)),
            opts,
            d.modeChoicesList.indexOfFirst { it.selected }.coerceAtLeast(0),
            enabled = { i -> !d.modeChoicesList[i].disabled },
            danger = { i -> d.modeChoicesList[i].danger },
            onPick = { i ->
                pickModeAgent = null
                onUpdateAgentDefaults(targetAgent, null, null, d.modeChoicesList[i].mode)
            },
            onClose = { pickModeAgent = null },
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
            copy(UiMessages.settingsAutomaticallyEndIdleSessions()),
            vm.idleCloseChoicesList.map { uiText(it.label) to null },
            vm.idleCloseChoicesList.indexOfFirst { it.selected }.coerceAtLeast(0),
            footer = copy(UiMessages.settingsAndroidSessionsEndAutomaticallyAfterProlongedInactivityNotRunningNoPending()),
            onPick = { i ->
                pickIdleClose = false
                onUpdateDaemonSettings(null, vm.idleCloseChoicesList[i].minutes, null, false)
            },
            onClose = { pickIdleClose = false },
        )
    }
}
