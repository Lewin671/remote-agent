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
import io.github.lewin671.remoteagent.core.proto.MachineAgentDefaultsView
import io.github.lewin671.remoteagent.core.proto.MachineSettingsViewModel
import io.github.lewin671.remoteagent.proto.Agent
import io.github.lewin671.remoteagent.proto.ApprovalMode

internal fun effectiveDefaultsFor(cli: CliVersionView, vm: MachineSettingsViewModel): MachineAgentDefaultsView? = when {
    cli.hasDefaults() -> cli.defaults
    vm.hasAgentDefaults() && (vm.agentDefaults.agent == cli.agent || vm.cliVersionsCount == 1) -> vm.agentDefaults
    else -> null
}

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
) {
    val copy = uiText()
    val p = pal
    val showToggle = vm.cliVersionsCount >= 2 && vm.showCliSwitches
    val locked = cli.lockedLastEnabled
    val toggleInteractive = vm.cliSwitchesEditable && !locked && !cli.saving && onToggleAgent != null
    val verText = cli.version.ifEmpty { copy(UiMessages.settingsAndroidUnknown()) }
    val unverifiedWord = uiText(cli.unverifiedLabel)
        .ifEmpty { copy(UiMessages.settingsCliUnverifiedShort()) }
        .trimEnd()
        .removeSuffix("·")
        .trimEnd()

    AdaptiveSheet(onClose = onClose) {
        SheetHead(cli.name, copy(UiMessages.commonDone()), onClose)
        if (vm.hasCliSwitchesConflictBanner() && uiText(vm.cliSwitchesConflictBanner).isNotEmpty()) {
            Notice(
                uiText(vm.cliSwitchesConflictBanner),
                Modifier.padding(bottom = 10.dp),
                NoticeTone.WARN,
            )
        }
        if (vm.hasCliSwitchesDisabledReason() && uiText(vm.cliSwitchesDisabledReason).isNotEmpty()) {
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
                        Box(Modifier.alpha(if (locked) 0.4f else if (vm.cliSwitchesEditable) 1f else 0.5f)) {
                            Sw(cli.enabled)
                        }
                    }
                }
            }
            Box(if (showToggle) Modifier.topLine(p.sep, 18.dp) else Modifier) {
                GRow(
                    copy(UiMessages.settingsCliInstalledVersion()),
                    trailing = {
                        Text(
                            buildAnnotatedString {
                                if (!cli.verified) {
                                    withStyle(SpanStyle(color = p.orangeInk, fontWeight = FontWeight.SemiBold)) {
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

        if (vm.cliSwitchesLeaseExpired) {
            Hint(copy(UiMessages.settingsCliSwitchesLeaseExpiredFooter()))
        }
        if (!cli.verified) {
            Hint(copy(UiMessages.settingsVersionUnverifiedRunRemoteAgentDoctorOnThisComputer()))
        }

        val d = effectiveDefaultsFor(cli, vm)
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
            val modeDanger = d.selectedMode == ApprovalMode.APPROVAL_MODE_FULL_ACCESS || selectedMode?.danger == true

            SheetList {
                GRow(
                    copy(UiMessages.settingsCliSheetModel()),
                    modelLabel,
                    singleLineValue = true,
                    onClick = if (editableDefaults && d.modelChoicesList.isNotEmpty()) onPickModel else null,
                    chevron = true,
                )
                if (d.effortChoicesList.size > 1) {
                    Box(Modifier.topLine(p.sep, 18.dp)) {
                        GRow(
                            copy(UiMessages.settingsCliSheetEffort()),
                            effortLabel,
                            singleLineValue = true,
                            onClick = if (editableDefaults) onPickEffort else null,
                            chevron = true,
                        )
                    }
                }
                Box(Modifier.topLine(p.sep, 18.dp)) {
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
