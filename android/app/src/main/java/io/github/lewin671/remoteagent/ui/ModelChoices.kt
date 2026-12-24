package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.ModelOptionView
import io.github.lewin671.remoteagent.core.proto.OrchestratorPanelMode
import io.github.lewin671.remoteagent.core.proto.OrchestratorPanelView

/**
 * What a task runs with, as the settings sheets show it (项目设置, 电脑与模型, 模型), in one order: 推理强度 or the two
 * roles of an Orchestrator, the context window, the models with 全部模型 as their last row, and under them why
 * something is not offered. [underItsTitle]: the sheet's own title is 模型, so the list says it again only to stand
 * apart from what is over it. [standardContext] is null when there is no window to choose.
 */
@Composable
internal fun ModelChoices(
    enabled: Boolean,
    underItsTitle: Boolean,
    orchestrator: OrchestratorPanelView?,
    effortTitle: String,
    efforts: List<String>,
    selectedEffort: String,
    standardContext: Boolean? = null,
    defaultLabel: String,
    defaultChecked: Boolean,
    models: List<ModelOptionView>,
    notes: List<String>,
    onOpenRole: (OrchestratorRole) -> Unit,
    onPick: (ModelSelectionPatch) -> Unit,
) {
    var all by remember { mutableStateOf(false) }
    if (orchestrator != null) {
        OrchestratorCard(orchestrator, enabled, onOpenRole) { onPick(ModelSelectionPatch(model = it)) }
    } else if (efforts.isNotEmpty()) {
        FieldLabel(effortTitle)
        LevelSegments(efforts, efforts.indexOf(selectedEffort), enabled) { onPick(ModelSelectionPatch(effort = efforts[it])) }
    }
    if (standardContext != null) {
        FieldLabel(uiText(UiMessages.modelsContextWindow()))
        LevelSegments(listOf(uiText(UiMessages.modelsExtendedWindow()), uiText(UiMessages.modelsStandardWindow())), if (standardContext) 1 else 0, enabled) {
            onPick(ModelSelectionPatch(standardContext = it == 1))
        }
    }
    if (!underItsTitle || orchestrator != null || efforts.isNotEmpty() || standardContext != null) FieldLabel(uiText(UiMessages.modelsTitle()))
    val shown = if (all) models else models.filterNot { it.hiddenWhenFolded }
    val more = shown.size < models.size
    SheetList(Modifier.selectableGroup()) {
        ListItem(defaultLabel, checked = defaultChecked, enabled = enabled, last = shown.isEmpty() && !more, onClick = { onPick(ModelSelectionPatch(model = "")) })
        shown.forEachIndexed { i, m ->
            ListItem(
                m.displayName.ifEmpty { m.slug },
                small = if (m.checked) "" else m.trailingHint,
                checked = m.checked,
                enabled = enabled,
                last = i == shown.lastIndex && !more,
                onClick = { onPick(ModelSelectionPatch(model = m.slug)) },
            )
        }
        if (more) AllModelsRow { all = true }
    }
    for (note in notes) if (note.isNotEmpty()) Hint(note)
}

/** An Orchestrator's two roles as rows that open them; or, where it only comes in ready-made pairs, those. */
@Composable
private fun OrchestratorCard(orch: OrchestratorPanelView, enabled: Boolean, onOpenRole: (OrchestratorRole) -> Unit, onPreset: (String) -> Unit) {
    when (orch.mode) {
        OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_DUAL_ROLE -> {
            @Composable
            fun role(label: String, role: OrchestratorRole) = GRow(
                label,
                orch.roleValue(role),
                onClick = { onOpenRole(role) },
                chevron = true,
                enabled = enabled,
                singleLineValue = true,
            )
            GroupCard(
                rows = listOf(
                    { role(uiText(UiMessages.modelsOrchestratorPlanner()), OrchestratorRole.PLANNER) },
                    { role(uiText(UiMessages.modelsOrchestratorExecutor()), OrchestratorRole.EXECUTOR) },
                ),
            )
            if (orch.sameModelNote.isCoreTextNotEmpty()) Hint(uiText(orch.sameModelNote))
        }
        OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_LEGACY_PRESETS -> if (orch.presetsCount > 0) {
            FieldLabel(uiText(UiMessages.modelsOrchestratorPlannerModel()))
            OrchestratorPresets(orch, enabled, onPreset)
        }
        else -> Unit
    }
}

/** The ready-made pairs of an Orchestrator that does not take its two models apart. */
@Composable
internal fun OrchestratorPresets(orch: OrchestratorPanelView, enabled: Boolean, onPick: (String) -> Unit) = LevelSegments(
    orch.presetsList.map { it.shortName.ifEmpty { it.slug } },
    orch.presetsList.indexOfFirst { it.slug == orch.selectedPresetSlug },
    enabled,
) { onPick(orch.presetsList[it].slug) }
