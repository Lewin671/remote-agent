package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.selection.toggleable
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.toggleableState
import androidx.compose.ui.state.ToggleableState
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.CliVersionView
import io.github.lewin671.remoteagent.core.proto.MachineSettingsViewModel
import io.github.lewin671.remoteagent.core.proto.OrchestratorPanelMode
import io.github.lewin671.remoteagent.proto.Agent

@Composable
internal fun CliSettingsSheet(
    vm: MachineSettingsViewModel,
    cli: CliVersionView,
    editableDefaults: Boolean,
    readError: String,
    onRetrySettings: () -> Unit,
    onToggleAgent: ((Agent, Boolean) -> Unit)?,
    onPickModel: () -> Unit,
    onPickEffort: () -> Unit,
    onPickMode: () -> Unit,
    onClose: () -> Unit,
    onPickOrchestratorRole: ((OrchestratorRole) -> Unit)? = null,
    onPickOrchestratorPreset: (() -> Unit)? = null,
) {
    val copy = uiText()
    val p = pal
    val showToggle = cli.showToggle
    val locked = cli.lockedLastEnabled
    val toggleInteractive = cli.canToggle && onToggleAgent != null
    val verText = cli.version.ifEmpty { copy(UiMessages.settingsAndroidUnknown()) }
    val unverifiedWord = copy(UiMessages.settingsCliUnverifiedShort())

    AdaptiveSheet(onClose = onClose) {
        SheetHead(cli.name, copy(UiMessages.commonDone()), onClose)
        if (showToggle && vm.hasCliSwitchesConflictBanner() && uiText(vm.cliSwitchesConflictBanner).isNotEmpty()) {
            Notice(
                uiText(vm.cliSwitchesConflictBanner),
                Modifier.padding(bottom = 10.dp),
                NoticeTone.WARN,
            )
        }
        if (showToggle && vm.hasCliSwitchesDisabledReason() && uiText(vm.cliSwitchesDisabledReason).isNotEmpty()) {
            Notice(
                uiText(vm.cliSwitchesDisabledReason),
                Modifier.padding(bottom = 10.dp),
                NoticeTone.WARN,
            )
        }
        SheetList {
            if (showToggle) {
                val sub = when {
                    locked -> copy(UiMessages.settingsCliSwitchesKeepOne())
                    else -> ""
                }
                val a11yText = if (locked) {
                    copy(UiMessages.settingsCliSwitchesA11YLocked(cli.name, verText))
                } else {
                    copy(
                        UiMessages.settingsCliSwitchesA11YRow(
                            name = cli.name,
                            state = if (cli.enabled) copy(UiMessages.settingsCliSwitchesStateOn()) else copy(UiMessages.settingsCliSwitchesStateOff()),
                            version = verText,
                        ),
                    )
                }
                Row(
                    Modifier.fillMaxWidth()
                        .heightIn(min = 50.dp)
                        .toggleable(
                            value = cli.enabled,
                            enabled = toggleInteractive,
                            role = Role.Switch,
                            onValueChange = { next -> onToggleAgent?.invoke(cli.agent, next) },
                        )
                        .semantics(mergeDescendants = true) {
                            contentDescription = a11yText
                            toggleableState = if (cli.enabled) ToggleableState.On else ToggleableState.Off
                        }
                        .padding(start = 18.dp, end = 16.dp, top = 8.dp, bottom = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Column(Modifier.weight(1f)) {
                        Text(copy(UiMessages.settingsCliEnableOnComputer()), style = T.s17, color = p.ink)
                        if (sub.isNotEmpty()) {
                            Text(sub, style = T.s13, color = p.ink2)
                        }
                    }
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        if (cli.saving) Spinner(p.ink2, size = 16.dp)
                        Box(Modifier.alpha(if (locked) 0.4f else if (cli.canToggle || cli.saving) 1f else 0.5f)) {
                            Sw(cli.enabled)
                        }
                    }
                }
            }
            Box(if (showToggle) Modifier.topLine(p.hair, 16.dp) else Modifier) {
                GRow(
                    copy(UiMessages.settingsCliInstalledVersion()),
                    trailing = {
                        Text(
                            buildAnnotatedString {
                                if (!cli.verified) {
                                    withStyle(SpanStyle(color = p.ink2, fontWeight = FontWeight.SemiBold)) {
                                        append(unverifiedWord)
                                    }
                                    withStyle(SpanStyle(color = p.ink2)) { append(" · ") }
                                }
                                withStyle(SpanStyle(color = p.ink2)) { append(verText) }
                            },
                            style = T.s15.copy(fontFamily = FontFamily.Monospace),
                            maxLines = 1,
                        )
                    },
                )
            }
        }

        val switchesFooter = uiText(vm.cliSwitchesFooter)
        if (showToggle && switchesFooter.isNotEmpty()) {
            Hint(switchesFooter)
        }
        if (!cli.verified) {
            Hint(copy(UiMessages.settingsVersionUnverifiedRunRemoteAgentDoctorOnThisComputer()))
        }

        val d = cli.takeIf { it.hasDefaults() }?.defaults
        if (!cli.enabled) {
            Hint(copy(UiMessages.settingsCliDisabledExplanation()))
        } else if (d != null) {
            FieldLabel(copy(UiMessages.settingsNewProjectDefaults()))
            val modelLabel = uiText(d.selectedModelLabel).ifEmpty {
                d.selectedModel.ifEmpty { copy(UiMessages.modelsDefault()) }
            }
            val selectedEffort = d.effortChoicesList.firstOrNull { it.selected }
            val effortLabel = selectedEffort?.let { uiText(it.label) }?.ifEmpty { null }
                ?: d.selectedEffort.ifEmpty { copy(UiMessages.modelsDefault()) }
            val selectedMode = d.modeChoicesList.firstOrNull { it.selected }
            val modeLabel = selectedMode?.let { uiText(it.label) }.orEmpty()
            val modeDanger = selectedMode?.danger == true

            val orch = if (d.hasOrchestrator()) d.orchestrator else null
            SheetList {
                GRow(
                    copy(UiMessages.settingsCliSheetModel()),
                    modelLabel,
                    singleLineValue = true,
                    onClick = if (editableDefaults && d.modelChoicesList.isNotEmpty()) onPickModel else null,
                    chevron = true,
                )
                when (orch?.mode) {
                    OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_DUAL_ROLE -> {
                        Box(Modifier.topLine(p.hair, 16.dp)) {
                            GRow(
                                copy(UiMessages.modelsOrchestratorPlannerModel()),
                                listOf(orch.plannerDisplayName, orch.plannerEffort).filter { it.isNotEmpty() }.joinToString(" · "),
                                singleLineValue = true,
                                onClick = if (editableDefaults && onPickOrchestratorRole != null) {
                                    { onPickOrchestratorRole(OrchestratorRole.PLANNER) }
                                } else null,
                                chevron = true,
                            )
                        }
                        Box(Modifier.topLine(p.hair, 16.dp)) {
                            GRow(
                                copy(UiMessages.modelsOrchestratorExecutorModel()),
                                listOf(orch.executorDisplayName, orch.executorEffort).filter { it.isNotEmpty() }.joinToString(" · "),
                                singleLineValue = true,
                                onClick = if (editableDefaults && onPickOrchestratorRole != null) {
                                    { onPickOrchestratorRole(OrchestratorRole.EXECUTOR) }
                                } else null,
                                chevron = true,
                            )
                        }
                    }
                    OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_LEGACY_PRESETS -> if (orch.presetsCount > 0) {
                        val activePreset = orch.presetsList.firstOrNull { it.checked }?.shortName ?: orch.presetsList.first().shortName
                        Box(Modifier.topLine(p.hair, 16.dp)) {
                            GRow(
                                copy(UiMessages.modelsOrchestratorPlannerModel()),
                                activePreset,
                                singleLineValue = true,
                                onClick = if (editableDefaults) onPickOrchestratorPreset else null,
                                chevron = true,
                            )
                        }
                    }
                    OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_FIXED -> Unit
                    else -> if (d.effortChoicesList.size > 1) {
                        Box(Modifier.topLine(p.hair, 16.dp)) {
                            GRow(
                                copy(UiMessages.settingsCliSheetEffort()),
                                effortLabel,
                                singleLineValue = true,
                                onClick = if (editableDefaults) onPickEffort else null,
                                chevron = true,
                            )
                        }
                    }
                }
                Box(Modifier.topLine(p.hair, 16.dp)) {
                    GRow(
                        copy(UiMessages.settingsCliSheetMode()),
                        modeLabel,
                        singleLineValue = true,
                        valueColor = if (modeDanger) p.red else null,
                        onClick = if (editableDefaults && d.modeChoicesList.isNotEmpty()) onPickMode else null,
                        chevron = true,
                    )
                }
            }
            if (orch?.mode == OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_DUAL_ROLE && orch.sameModelNote.isCoreTextNotEmpty()) {
                Hint(uiText(orch.sameModelNote))
            } else if (orch?.mode == OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_FIXED && orch.fixedNote.isCoreTextNotEmpty()) {
                Hint(uiText(orch.fixedNote))
            }
            Hint(copy(UiMessages.settingsCliNewProjectDefaultsFooter()))
        } else if (vm.online && readError.isNotEmpty()) {
            Spacer(Modifier.height(10.dp))
            Notice(
                readError,
                tone = NoticeTone.ERROR,
                action = copy(UiMessages.commonRetry()),
                onAction = onRetrySettings,
            )
        } else if (!vm.online) {
            Hint(copy(UiMessages.settingsAndroidValue1IsOfflineConnectToReadAndEditNewSession(vm.name.ifEmpty { vm.machineId })))
        }
    }
}
