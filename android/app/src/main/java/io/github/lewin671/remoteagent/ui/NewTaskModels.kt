package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.LocalIndication
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.SubcomposeLayout
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import androidx.compose.ui.zIndex
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.*
import io.github.lewin671.remoteagent.proto.Agent

internal enum class OrchestratorRole { PLANNER, EXECUTOR }

/** What an Orchestrator's role runs with, its model by the name the lists give it or, where two roles share a line, by the [short] one. */
internal fun OrchestratorPanelView.roleValue(role: OrchestratorRole, short: Boolean = false): String {
    val planner = role == OrchestratorRole.PLANNER
    val model = if (short) (if (planner) plannerShortName else executorShortName) else (if (planner) plannerDisplayName else executorDisplayName)
    return listOf(model, if (planner) plannerEffort else executorEffort).filter { it.isNotEmpty() }.joinToString(" · ")
}

internal data class ModelSelectionPatch(
    val model: String? = null,
    val effort: String? = null,
    val standardContext: Boolean? = null,
    val orchestratorPlannerModel: String? = null,
    val orchestratorPlannerEffort: String? = null,
    val orchestratorExecutorModel: String? = null,
    val orchestratorExecutorEffort: String? = null,
)

/** The CLI or the model trigger in the new task's box: no fill, 15 ink2, a small down arrow, 40 tall. */
@Composable
internal fun BoxTool(
    onClick: () -> Unit,
    label: String,
    modifier: Modifier = Modifier,
    active: Boolean = false,
    content: @Composable RowScope.() -> Unit,
) {
    Row(
        modifier.heightIn(min = 40.dp).clip(Radii.Pill)
            .then(if (active) Modifier.background(pal.soft).semantics { selected = true } else Modifier)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = if (active) null else LocalIndication.current,
                role = Role.Button,
                onClick = onClick,
            )
            .semantics(mergeDescendants = true) { contentDescription = label }.padding(horizontal = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        content()
        Arrow(pal.ink3, T.s12, down = true)
    }
}

/** Only the model shrinks (or the Orchestrator pair suffix shrinks while keeping "Orchestrator" intact). */
@Composable
internal fun NewTaskModelLabel(
    model: String,
    effort: String = "",
    prefix: String = "",
    modifier: Modifier = Modifier,
    orchestratorSummary: String = "",
) {
    Row(modifier, verticalAlignment = Alignment.CenterVertically) {
        if (prefix.isNotEmpty()) Text(prefix, style = T.s15, color = pal.ink2, maxLines = 1)
        if (orchestratorSummary.isNotEmpty()) {
            Text(
                model,
                style = T.s15,
                color = pal.ink2,
                maxLines = 1,
                modifier = Modifier.testTag("new-model-name"),
            )
            Text(
                " · $orchestratorSummary",
                style = T.s15,
                color = pal.ink2,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f, fill = false).testTag("new-model-orchestrator"),
            )
        } else {
            Text(
                model,
                style = T.s15,
                color = pal.ink2,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f, fill = false).testTag("new-model-name"),
            )
            if (effort.isNotEmpty()) {
                Text(
                    " · $effort",
                    style = T.s15,
                    color = pal.ink2,
                    maxLines = 1,
                    modifier = Modifier.testTag("new-model-effort"),
                )
            }
        }
    }
}

/**
 * Measure the actual chip contents before giving space to the CLI name. The model
 * gets all remaining width after collapsing the CLI, so its effort stays whole and
 * even an ellipsized model retains a useful prefix on narrow phone tool rows.
 */
@Composable
internal fun NewTaskTools(
    view: NewSessionViewModel,
    modelOpen: Boolean,
    onAgent: () -> Unit,
    onModel: () -> Unit,
    modifier: Modifier = Modifier,
    agentModifier: Modifier = Modifier,
    modelModifier: Modifier = Modifier,
    showAgent: Boolean = true,
) {
    val agent = if (!showAgent) null else view.config.agent.takeIf {
        view.availableAgentsCount > 1 && it != Agent.AGENT_UNSPECIFIED && it != Agent.UNRECOGNIZED
    }
    val prefix = if (showAgent && view.availableAgentsCount <= 1 && view.agentName.isNotEmpty()) "${view.agentName} · " else ""
    NewTaskToolsRow(
        agent = agent,
        agentTitle = view.agentName,
        model = uiText(view.modelLabel),
        effort = view.effortLabel,
        orchestratorSummary = view.orchestratorSummary,
        a11yLabel = if (view.hasModelSummaryA11Y()) uiText(view.modelSummaryA11Y) else "",
        prefix = prefix,
        modelOpen = modelOpen,
        onAgent = onAgent,
        onModel = onModel,
        modifier = modifier,
        agentModifier = agentModifier,
        modelModifier = modelModifier,
    )
}

@Composable
internal fun NewTaskToolsRow(
    agent: Agent?,
    agentTitle: String = "",
    model: String,
    effort: String = "",
    prefix: String = "",
    modelOpen: Boolean,
    onAgent: () -> Unit,
    onModel: () -> Unit,
    modifier: Modifier = Modifier,
    agentModifier: Modifier = Modifier,
    modelModifier: Modifier = Modifier,
    orchestratorSummary: String = "",
    a11yLabel: String = "",
) {
    SubcomposeLayout(modifier) { constraints ->
        val loose = constraints.copy(minWidth = 0, minHeight = 0)
        val gap = if (agent == null) 0 else 2.dp.roundToPx()
        val modelMeasurable = subcompose("model") {
            val desc = a11yLabel.ifEmpty {
                uiText(
                    if (effort.isEmpty()) UiMessages.modelsSummaryLabel(model)
                    else UiMessages.modelsSummaryEffortLabel(effort, model),
                )
            }
            BoxTool(onModel, desc, modelModifier.testTag("new-model"), active = modelOpen) {
                NewTaskModelLabel(model, effort, prefix, Modifier.weight(1f, fill = false), orchestratorSummary = orchestratorSummary)
            }
        }.single()
        val modelWidth = modelMeasurable.maxIntrinsicWidth(Constraints.Infinity)
        val fullAgentWidth = if (agent == null) 0 else subcompose("agent-width") {
            BoxTool({}, "", Modifier.clearAndSetSemantics {}) { AgentToolLabel(agent, agentTitle, compact = false) }
        }.single().maxIntrinsicWidth(Constraints.Infinity)
        val compact = fullAgentWidth + gap + modelWidth > constraints.maxWidth
        val agentPlaceable = if (agent == null) null else subcompose("agent") {
            BoxTool(onAgent, uiText(UiMessages.newSessionCliLabel(agentTitle)), agentModifier.testTag("new-agent")) {
                AgentToolLabel(agent, agentTitle, compact)
            }
        }.single().measure(loose)
        val modelPlaceable = modelMeasurable.measure(
            loose.copy(maxWidth = (constraints.maxWidth - (agentPlaceable?.width ?: 0) - gap).coerceAtLeast(0)),
        )
        val height = maxOf(agentPlaceable?.height ?: 0, modelPlaceable.height)
        layout(constraints.constrainWidth((agentPlaceable?.width ?: 0) + gap + modelPlaceable.width), constraints.constrainHeight(height)) {
            agentPlaceable?.placeRelative(0, (height - agentPlaceable.height) / 2)
            modelPlaceable.placeRelative((agentPlaceable?.width ?: 0) + gap, (height - modelPlaceable.height) / 2)
        }
    }
}

@Composable
private fun RowScope.AgentToolLabel(agent: Agent, title: String, compact: Boolean) {
    AgentMark(agent, T.s15, pal.ink2)
    if (!compact) Text(title, style = T.s15, color = pal.ink2, maxLines = 1)
}

internal fun shouldPinModelControls(bodyHeight: Int, controlsHeight: Int, rowHeight: Int, padding: Int): Boolean =
    rowHeight > 0 && bodyHeight - controlsHeight >= rowHeight * 2 + padding

@Composable
internal fun OrchestratorControls(
    orch: OrchestratorPanelView,
    enabled: Boolean,
    onOpenRole: (OrchestratorRole) -> Unit,
    onSelectPreset: (String) -> Unit,
) {
    val p = pal
    when (orch.mode) {
        OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_DUAL_ROLE -> {
            Column(Modifier.fillMaxWidth().clip(Radii.R12).background(p.soft).testTag("orch-pair")) {
                OrchestratorPairRow(
                    roleLabel = uiText(UiMessages.modelsOrchestratorPlanner()),
                    value = orch.roleValue(OrchestratorRole.PLANNER),
                    enabled = enabled,
                    modifier = Modifier.testTag("orch-pair-planner"),
                    onClick = { onOpenRole(OrchestratorRole.PLANNER) },
                )
                Box(Modifier.fillMaxWidth().topLine(p.hair, 12.dp)) {
                    OrchestratorPairRow(
                        roleLabel = uiText(UiMessages.modelsOrchestratorExecutor()),
                        value = orch.roleValue(OrchestratorRole.EXECUTOR),
                        enabled = enabled,
                        modifier = Modifier.testTag("orch-pair-executor"),
                        onClick = { onOpenRole(OrchestratorRole.EXECUTOR) },
                    )
                }
            }
            if (orch.sameModelNote.isCoreTextNotEmpty()) PanelNote(uiText(orch.sameModelNote))
        }
        OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_LEGACY_PRESETS -> {
            if (orch.presetsCount > 0) {
                PanelLabel(uiText(UiMessages.modelsOrchestratorPlannerModel()))
                OrchestratorPresets(orch, enabled, onSelectPreset)
            }
        }
        OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_FIXED -> {
            if (orch.fixedNote.isCoreTextNotEmpty()) PanelNote(uiText(orch.fixedNote), first = true)
        }
        else -> Unit
    }
}

/** What a choice in the panel is of, as [FieldLabel] in a sheet; the panel's own padding is all it is in by. */
@Composable
private fun PanelLabel(text: String, modifier: Modifier = Modifier) =
    Text(text, style = T.s13b, color = pal.ink2, modifier = modifier.padding(bottom = 6.dp).semantics { heading() })

/** What the panel says of a choice, or instead of one it does not offer ([first]). */
@Composable
private fun PanelNote(text: String, first: Boolean = false) =
    Text(text, style = T.s13, color = pal.ink2, modifier = Modifier.padding(top = if (first) 4.dp else 8.dp, bottom = 4.dp))

@Composable
private fun OrchestratorPairRow(
    roleLabel: String,
    value: String,
    enabled: Boolean,
    modifier: Modifier = Modifier,
    onClick: () -> Unit,
) {
    val p = pal
    Row(
        modifier.fillMaxWidth().heightIn(min = 44.dp)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .padding(horizontal = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(roleLabel, style = T.s15, color = if (enabled) p.ink else p.ink3, maxLines = 1)
        Text(
            value,
            style = T.s15,
            color = if (enabled) p.ink2 else p.ink3,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            textAlign = TextAlign.End,
            modifier = Modifier.weight(1f),
        )
        Ic(Lucide.ChevronRight, 15.dp, p.ink3)
    }
}

@Composable
internal fun OrchestratorRoleEditor(
    orch: OrchestratorPanelView,
    role: OrchestratorRole,
    onRoleChange: (OrchestratorRole) -> Unit,
    enabled: Boolean,
    onSelect: (ModelSelectionPatch) -> Unit,
) {
    val p = pal
    val isPlanner = role == OrchestratorRole.PLANNER
    val models = if (isPlanner) orch.plannerModelsList else orch.executorModelsList
    val efforts = if (isPlanner) orch.plannerEffortChoicesList else orch.executorEffortChoicesList
    val selectedEffort = if (isPlanner) orch.plannerEffort else orch.executorEffort
    val trackBg = p.soft
    val activeTileBg = p.segOn
    val rolesLabel = uiText(UiMessages.modelsOrchestratorRolesLabel())

    Column(Modifier.fillMaxWidth().testTag("orch-subpage")) {
        Row(
            Modifier.fillMaxWidth().clip(Radii.R12).background(trackBg).padding(3.dp)
                .selectableGroup()
                .semantics { contentDescription = rolesLabel },
            horizontalArrangement = Arrangement.spacedBy(3.dp),
        ) {
            OrchestratorRoleTab(
                label = uiText(UiMessages.modelsOrchestratorPlanner()),
                value = orch.roleValue(OrchestratorRole.PLANNER, short = true),
                selected = isPlanner,
                activeBg = activeTileBg,
                modifier = Modifier.weight(1f).testTag("orch-tab-planner"),
                onClick = { onRoleChange(OrchestratorRole.PLANNER) },
            )
            OrchestratorRoleTab(
                label = uiText(UiMessages.modelsOrchestratorExecutor()),
                value = orch.roleValue(OrchestratorRole.EXECUTOR, short = true),
                selected = !isPlanner,
                activeBg = activeTileBg,
                modifier = Modifier.weight(1f).testTag("orch-tab-executor"),
                onClick = { onRoleChange(OrchestratorRole.EXECUTOR) },
            )
        }
        val desc = uiText(if (isPlanner) UiMessages.modelsOrchestratorPlannerDesc() else UiMessages.modelsOrchestratorExecutorDesc())
        val groupLabel = uiText(if (isPlanner) UiMessages.modelsOrchestratorPlannerModel() else UiMessages.modelsOrchestratorExecutorModel())
        fun pickModel(slug: String) = onSelect(
            if (isPlanner) ModelSelectionPatch(orchestratorPlannerModel = slug)
            else ModelSelectionPatch(orchestratorExecutorModel = slug),
        )
        fun pickEffort(effort: String) = onSelect(
            if (isPlanner) ModelSelectionPatch(orchestratorPlannerEffort = effort)
            else ModelSelectionPatch(orchestratorExecutorEffort = effort),
        )
        val onSheet = LocalOnSheet.current
        if (onSheet) Hint(desc) else PanelNote(desc)
        if (efforts.isNotEmpty()) {
            if (onSheet) FieldLabel(uiText(UiMessages.modelsEffort())) else PanelLabel(uiText(UiMessages.modelsEffort()), Modifier.padding(top = 8.dp))
            LevelSegments(efforts, efforts.indexOf(selectedEffort), enabled) { pickEffort(efforts[it]) }
        }
        val rows = Modifier.selectableGroup().semantics { contentDescription = groupLabel }
        if (onSheet) {
            FieldLabel(uiText(UiMessages.modelsTitle()))
            SheetList(rows) {
                models.forEachIndexed { i, m ->
                    ListItem(m.displayName.ifEmpty { m.slug }, checked = m.checked, enabled = enabled, last = i == models.lastIndex, onClick = { pickModel(m.slug) })
                }
            }
        } else Column(rows.padding(top = 8.dp)) {
            models.forEach { m -> ModelPanelRow(m.displayName.ifEmpty { m.slug }, m.checked, enabled) { pickModel(m.slug) } }
        }
        if (orch.sameModelNote.isCoreTextNotEmpty()) {
            if (onSheet) Hint(uiText(orch.sameModelNote)) else PanelNote(uiText(orch.sameModelNote))
        }
    }
}

@Composable
private fun OrchestratorRoleTab(
    label: String,
    value: String,
    selected: Boolean,
    activeBg: Color,
    modifier: Modifier = Modifier,
    onClick: () -> Unit,
) {
    val p = pal
    Column(
        modifier.heightIn(min = 44.dp).clip(RoundedCornerShape(9.dp))
            .then(if (selected) Modifier.background(activeBg) else Modifier)
            .selectable(selected = selected, role = Role.Tab, onClick = onClick)
            .padding(horizontal = 10.dp, vertical = 5.dp),
        verticalArrangement = Arrangement.Center,
    ) {
        Text(label, style = T.s13b, color = if (selected) p.ink else p.ink2, maxLines = 1)
        Text(
            value,
            style = T.s12,
            color = if (selected) p.ink else p.ink2,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/**
 * Anchored model, effort, and context-window panel inside New Session, rendered from
 * Core's [NewSessionModelPanelView].
 */
@Composable
internal fun ColumnScope.NewTaskModelPanel(
    panel: NewSessionModelPanelView,
    onSelectModel: (model: String?, effort: String?, standardContext: Boolean?) -> Unit,
    onRetryModels: () -> Unit,
    onClose: () -> Unit,
    onSelectOrchestrator: (ModelSelectionPatch) -> Unit = {},
) {
    val enabled = panel.panelEnabled
    var page by remember { mutableStateOf("main") }
    var orchRole by remember { mutableStateOf(OrchestratorRole.PLANNER) }
    val orch = if (panel.hasOrchestrator()) panel.orchestrator else null
    val activePage = if (page == "orch" && orch?.mode != OrchestratorPanelMode.ORCHESTRATOR_PANEL_MODE_DUAL_ROLE) "main" else page

    Row(Modifier.fillMaxWidth().heightIn(min = 48.dp), verticalAlignment = Alignment.CenterVertically) {
        when (activePage) {
            "all" -> Row(
                Modifier.weight(1f).heightIn(min = 48.dp).clickable(role = Role.Button) { page = "main" }.testTag("new-model-back"),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Ic(Lucide.ChevronLeft, 20.dp, pal.link)
                Text(uiText(UiMessages.modelsAll()), style = T.s17b, color = pal.ink)
            }
            "orch" -> Row(
                Modifier.weight(1f).heightIn(min = 48.dp).clickable(role = Role.Button) { page = "main" }.testTag("new-model-back"),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Ic(Lucide.ChevronLeft, 20.dp, pal.link)
                Text("Orchestrator", style = T.s17b, color = pal.ink)
            }
            else -> Text(uiText(UiMessages.modelsTitle()), style = T.s17b, color = pal.ink, modifier = Modifier.weight(1f))
        }
        Box(Modifier.heightIn(min = 48.dp).widthIn(min = 48.dp).clickable(role = Role.Button, onClick = onClose), contentAlignment = Alignment.CenterEnd) {
            Text(uiText(UiMessages.commonDone()), style = T.s17, color = pal.link)
        }
    }

    key(activePage) {
        BoxWithConstraints(Modifier.weight(1f, fill = false)) {
            val density = LocalDensity.current
            val scroll = rememberScrollState()
            var noticeHeight by remember { mutableIntStateOf(0) }
            var controlsHeight by remember { mutableIntStateOf(0) }
            var rowHeight by remember { mutableIntStateOf(0) }
            val pinned = shouldPinModelControls(
                with(density) { maxHeight.roundToPx() } - noticeHeight,
                controlsHeight,
                rowHeight,
                with(density) { 8.dp.roundToPx() },
            )
            val shown = if (activePage == "all") panel.modelsList else panel.modelsList.filterNot { it.hiddenWhenFolded }
            // Two or three rows show over the keyboard: it opens on the chosen one, clear of the fade.
            LaunchedEffect(rowHeight > 0) {
                val rowsAbove = shown.indexOfFirst { it.checked } + 1
                if (rowHeight > 0 && rowsAbove > 0 && (activePage == "all" || pinned)) {
                    scroll.scrollTo(noticeHeight + controlsHeight + (rowsAbove + 1) * rowHeight + with(density) { 28.dp.roundToPx() } - scroll.viewportSize)
                }
            }
            Column(
                Modifier.scrollEdgeFades(scroll, top = activePage != "main").verticalScroll(scroll).testTag(
                    when (activePage) {
                        "all" -> "new-model-all"
                        "orch" -> "new-model-orch"
                        else -> "new-model-main"
                    },
                ),
            ) {
                Box(Modifier.onSizeChanged { noticeHeight = it.height }) {
                    if (panel.modelsError.isCoreTextNotEmpty()) Notice(
                        uiText(panel.modelsError),
                        tone = NoticeTone.ERROR,
                        action = uiText(UiMessages.commonRetry()),
                        onAction = onRetryModels,
                    )
                }
                when (panel.panelState) {
                    NewSessionModelPanelState.NEW_SESSION_MODEL_PANEL_STATE_LOADING -> Box(Modifier.fillMaxWidth().height(120.dp)) {
                        Text(uiText(panel.loadingText), style = T.s13, color = pal.ink2)
                    }
                    NewSessionModelPanelState.NEW_SESSION_MODEL_PANEL_STATE_ERROR -> Unit
                    else -> if (activePage == "orch" && orch != null) {
                        OrchestratorRoleEditor(
                            orch = orch,
                            role = orchRole,
                            onRoleChange = { orchRole = it },
                            enabled = enabled,
                            onSelect = onSelectOrchestrator,
                        )
                    } else {
                        if (activePage == "main") Column(
                            Modifier
                                .onSizeChanged { controlsHeight = it.height }
                                .offset { IntOffset(0, if (pinned) (scroll.value - noticeHeight).coerceAtLeast(0) else 0) }
                                .zIndex(1f)
                                .background(pal.pop)
                                .padding(bottom = 8.dp)
                                .testTag("new-model-controls"),
                        ) {
                            if (orch != null) {
                                OrchestratorControls(
                                    orch = orch,
                                    enabled = enabled,
                                    onOpenRole = { role -> orchRole = role; page = "orch" },
                                    onSelectPreset = { slug -> onSelectModel(slug, null, null) },
                                )
                            } else {
                                val efforts = panel.effortChoicesList
                                if (panel.effortNote.isCoreTextNotEmpty()) PanelNote(uiText(panel.effortNote), first = true)
                                else if (efforts.isNotEmpty()) {
                                    PanelLabel(uiText(panel.effortTitle))
                                    LevelSegments(efforts, efforts.indexOf(panel.selectedEffort), enabled) { onSelectModel(null, efforts[it], null) }
                                }
                            }
                            if (panel.supportsContextWindow) {
                                if (panel.contextFixed) PanelNote(uiText(panel.contextNote), first = true)
                                else {
                                    PanelLabel(uiText(UiMessages.modelsContextWindow()), Modifier.padding(top = 12.dp))
                                    LevelSegments(listOf(uiText(UiMessages.modelsExtendedWindow()), uiText(UiMessages.modelsStandardWindow())), if (panel.standardContext) 1 else 0, enabled) {
                                        onSelectModel(null, null, it == 1)
                                    }
                                }
                            }
                        }
                        Column(Modifier.testTag("new-model-list")) {
                            fun pick(slug: String) {
                                onSelectModel(slug, null, null)
                                page = "main"
                            }
                            Column(Modifier.selectableGroup()) {
                                ModelPanelRow(
                                    uiText(panel.defaultModelLabel),
                                    panel.defaultModelChecked,
                                    enabled,
                                    Modifier.onSizeChanged { rowHeight = it.height },
                                ) { pick("") }
                                shown.forEach { m ->
                                    ModelPanelRow(
                                        name = m.displayName.ifEmpty { m.slug },
                                        checked = m.checked,
                                        enabled = enabled,
                                        trailingHint = m.trailingHint,
                                    ) { pick(m.slug) }
                                }
                            }
                            if (activePage == "main" && shown.size < panel.modelsCount) Row(
                                Modifier.fillMaxWidth().heightIn(min = 44.dp).clickable(role = Role.Button) { page = "all" }.testTag("new-model-show-all"),
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                Text(uiText(UiMessages.modelsAll()), style = T.s15, color = pal.link, modifier = Modifier.weight(1f))
                                Ic(Lucide.ChevronRight, 15.dp, pal.ink3)
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
internal fun ModelPanelRow(
    name: String,
    checked: Boolean,
    enabled: Boolean,
    modifier: Modifier = Modifier,
    trailingHint: String = "",
    onClick: () -> Unit,
) {
    Row(
        modifier.fillMaxWidth().heightIn(min = 44.dp).clip(Radii.R14)
            .selectable(selected = checked, enabled = enabled, role = Role.RadioButton, onClick = onClick),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(name, style = T.s15, color = if (enabled) pal.ink else pal.ink3, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
        if (trailingHint.isNotEmpty() && !checked) {
            Text(trailingHint, style = T.s13, color = pal.ink2, maxLines = 1)
        } else if (checked) {
            Ic(Lucide.Check, 18.dp, pal.link)
        }
    }
}
