package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.CliVersionView
import io.github.lewin671.remoteagent.core.proto.MachineSettingsViewModel
import io.github.lewin671.remoteagent.core.proto.OrchestratorPanelMode
import io.github.lewin671.remoteagent.proto.Agent
import io.github.lewin671.remoteagent.proto.ApprovalMode

private enum class CliPage { ROOT, MODEL, EFFORT, MODE, ROLE, PRESET }

/** A row of what a new project starts with: what it sets, what that is now, and where it is chosen. */
private class CliDefault(val title: String, val value: String, val color: Color? = null, val open: () -> Unit)

/** One coding CLI on one computer: whether it is offered there, its version, and what a new project starts with. */
@Composable
internal fun CliSettingsSheet(
    vm: MachineSettingsViewModel,
    cli: CliVersionView,
    onSelectAgent: (Agent) -> Unit,
    onToggleAgent: (Agent, Boolean) -> Unit,
    onUpdateDefaults: (agent: Agent, model: String?, effort: String?, mode: ApprovalMode?) -> Unit,
    onUpdateOrchestrator: (Agent, ModelSelectionPatch) -> Unit,
    onClose: () -> Unit,
) {
    var page by remember(cli.agent) { mutableStateOf(CliPage.ROOT) }
    var role by remember(cli.agent) { mutableStateOf(OrchestratorRole.PLANNER) }
    val enabled = vm.editable && !vm.savePending
    val d = cli.defaults
    val orch = d.orchestrator
    val back = { page = CliPage.ROOT }
    fun pick(change: () -> Unit) {
        change()
        back()
    }
    LaunchedEffect(cli.agent) { onSelectAgent(cli.agent) }

    Sheet(onClose) {
        when (page) {
            CliPage.ROOT -> {
                SheetHead(cli.name, uiText(UiMessages.commonDone()), onClose)
                CliInstalled(vm, cli, onToggleAgent)
                if (cli.enabled) {
                    FieldLabel(uiText(UiMessages.settingsNewProjectDefaults()))
                    val mode = d.modeChoicesList.firstOrNull { it.selected }
                    val rows = buildList {
                        add(CliDefault(uiText(UiMessages.settingsCliSheetModel()), uiText(d.selectedModelLabel)) { page = CliPage.MODEL })
                        when (orch.mode) {
                            OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_DUAL_ROLE -> {
                                add(CliDefault(uiText(UiMessages.modelsOrchestratorPlannerModel()), orch.roleValue(OrchestratorRole.PLANNER)) { role = OrchestratorRole.PLANNER; page = CliPage.ROLE })
                                add(CliDefault(uiText(UiMessages.modelsOrchestratorExecutorModel()), orch.roleValue(OrchestratorRole.EXECUTOR)) { role = OrchestratorRole.EXECUTOR; page = CliPage.ROLE })
                            }
                            OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_LEGACY_PRESETS -> if (orch.presetsCount > 0) {
                                add(CliDefault(uiText(UiMessages.modelsOrchestratorPlannerModel()), (orch.presetsList.firstOrNull { it.checked } ?: orch.getPresets(0)).shortName) { page = CliPage.PRESET })
                            }
                            OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_FIXED -> Unit
                            else -> if (d.effortChoicesCount > 1) {
                                add(CliDefault(uiText(UiMessages.settingsCliSheetEffort()), d.effortChoicesList.firstOrNull { it.selected }?.let { uiText(it.label) }.orEmpty()) { page = CliPage.EFFORT })
                            }
                        }
                        add(CliDefault(uiText(UiMessages.settingsCliSheetMode()), mode?.let { uiText(it.label) }.orEmpty(), if (mode?.danger == true) pal.red else null) { page = CliPage.MODE })
                    }
                    GroupCard(rows = rows.map { row -> { GRow(row.title, row.value, onClick = row.open, chevron = true, enabled = enabled, valueColor = row.color, singleLineValue = true) } })
                    val note = uiText(if (orch.mode == OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_DUAL_ROLE) orch.sameModelNote else orch.fixedNote)
                    if (note.isNotEmpty()) Hint(note)
                    Hint(uiText(UiMessages.settingsCliNewProjectDefaultsFooter()))
                }
            }
            CliPage.MODEL -> {
                SheetHead(uiText(UiMessages.settingsCliSheetModel()), onBack = back)
                ChoiceList(d.modelChoicesList.map { uiText(it.label) to null }, d.modelChoicesList.indexOfFirst { it.selected }) {
                    pick { onUpdateDefaults(cli.agent, d.getModelChoices(it).id, null, null) }
                }
            }
            CliPage.EFFORT -> {
                SheetHead(uiText(UiMessages.settingsCliSheetEffort()), onBack = back)
                ChoiceList(d.effortChoicesList.map { uiText(it.label) to null }, d.effortChoicesList.indexOfFirst { it.selected }) {
                    pick { onUpdateDefaults(cli.agent, null, d.getEffortChoices(it).id, null) }
                }
            }
            CliPage.MODE -> {
                SheetHead(uiText(UiMessages.settingsCliSheetMode()), onBack = back)
                ChoiceList(
                    d.modeChoicesList.map { uiText(it.label) to uiText(it.disabledReason) },
                    d.modeChoicesList.indexOfFirst { it.selected },
                    enabled = { !d.getModeChoices(it).disabled },
                    danger = { d.getModeChoices(it).danger },
                ) {
                    pick { onUpdateDefaults(cli.agent, null, null, d.getModeChoices(it).mode) }
                }
            }
            CliPage.ROLE -> {
                SheetHead("Orchestrator", onBack = back)
                OrchestratorRoleEditor(orch, role, { role = it }, enabled) { onUpdateOrchestrator(cli.agent, it) }
            }
            CliPage.PRESET -> {
                SheetHead(uiText(UiMessages.modelsOrchestratorPlannerModel()), onBack = back)
                ChoiceList(orch.presetsList.map { it.shortName to null }, orch.presetsList.indexOfFirst { it.checked }) {
                    pick { onUpdateDefaults(cli.agent, orch.getPresets(it).slug, null, null) }
                }
            }
        }
    }
}

/** What is there: the switch that offers this CLI on the computer, and the version it found. */
@Composable
private fun ColumnScope.CliInstalled(vm: MachineSettingsViewModel, cli: CliVersionView, onToggleAgent: (Agent, Boolean) -> Unit) {
    if (cli.showToggle) {
        val changed = uiText(vm.cliSwitchesBanner)
        val frozen = uiText(vm.cliSwitchesDisabledReason)
        if (changed.isNotEmpty()) Notice(changed, Modifier.padding(bottom = 12.dp), if (vm.cliSwitchesBannerIsError) NoticeTone.ERROR else NoticeTone.PLAIN)
        if (frozen.isNotEmpty()) Notice(frozen, Modifier.padding(bottom = 12.dp))
    }
    GroupCard(rows = buildList {
        if (cli.showToggle) add {
            ToggleRow(
                uiText(UiMessages.settingsCliEnableOnComputer()),
                if (cli.lockedLastEnabled) uiText(UiMessages.settingsCliSwitchesKeepOne()) else "",
                cli.enabled,
                enabled = cli.canToggle,
                busy = cli.saving,
            ) { onToggleAgent(cli.agent, it) }
        }
        add {
            val unverified = if (cli.verified) "" else uiText(UiMessages.settingsCliUnverifiedShort()) + " · "
            GRow(uiText(UiMessages.settingsCliInstalledVersion()), unverified + cli.version.ifEmpty { "—" }, singleLineValue = true)
        }
    })
    if (!cli.verified) Hint(uiText(UiMessages.settingsVersionUnverifiedRunRemoteAgentDoctorOnThisComputer()))
    val switches = uiText(vm.cliSwitchesFooter)
    if (cli.showToggle && switches.isNotEmpty()) Hint(switches)
}
