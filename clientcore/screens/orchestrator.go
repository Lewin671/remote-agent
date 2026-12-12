package screens

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func orchestratorConfigView(sel *v1.OrchestratorSelection) *corev1.OrchestratorConfig {
	sel = lists.CloneOrchestrator(sel)
	if sel == nil {
		return nil
	}
	return &corev1.OrchestratorConfig{
		PlannerModel:   sel.PlannerModel,
		PlannerEffort:  sel.PlannerEffort,
		ExecutorModel:  sel.ExecutorModel,
		ExecutorEffort: sel.ExecutorEffort,
	}
}

func buildOrchestratorPanelView(
	info *v1.OrchestratorInfo,
	explicit, machineDef *v1.OrchestratorSelection,
	selectedSlug string,
) *corev1.OrchestratorPanelView {
	if info == nil || info.Mode == v1.OrchestratorMode_ORCHESTRATOR_MODE_UNSPECIFIED {
		return nil
	}

	switch info.Mode {
	case v1.OrchestratorMode_ORCHESTRATOR_MODE_DUAL_ROLE:
		sel := lists.ResolveOrchestratorSelection(info, explicit, machineDef)
		if sel == nil {
			sel = &v1.OrchestratorSelection{}
		}
		buildRoleOpts := func(roles []*v1.OrchestratorRoleModel, activeSlug string) ([]*corev1.OrchestratorRoleOptionView, string, string, []string) {
			opts := make([]*corev1.OrchestratorRoleOptionView, 0, len(roles))
			disp, short := activeSlug, lists.ShortOrchestratorModelName("", activeSlug)
			var efforts []string
			for _, r := range roles {
				if r == nil || r.Slug == "" {
					continue
				}
				d := r.DisplayName
				if d == "" {
					d = r.Slug
				}
				sn := lists.ShortOrchestratorModelName(d, r.Slug)
				checked := r.Slug == activeSlug
				if checked {
					disp = d
					short = sn
					efforts = slices.Clone(r.Efforts)
				}
				opts = append(opts, &corev1.OrchestratorRoleOptionView{
					Slug:          r.Slug,
					DisplayName:   d,
					ShortName:     sn,
					Efforts:       slices.Clone(r.Efforts),
					DefaultEffort: r.DefaultEffort,
					Checked:       checked,
				})
			}
			return opts, disp, short, efforts
		}

		pOpts, pDisp, pShort, pEffs := buildRoleOpts(info.Planners, sel.PlannerModel)
		eOpts, eDisp, eShort, eEffs := buildRoleOpts(info.Executors, sel.ExecutorModel)
		var sameNote *corev1.Text
		if lists.IsOrchestratorSameRolePair(info, explicit, machineDef) {
			sameNote = text.Msg(text.KeyModelsOrchestratorSameModelNote)
		}
		return &corev1.OrchestratorPanelView{
			Mode:                  corev1.OrchestratorPanelMode_ORCHESTRATOR_PANEL_MODE_DUAL_ROLE,
			PlannerModel:          sel.PlannerModel,
			PlannerDisplayName:    pDisp,
			PlannerShortName:      pShort,
			PlannerEffort:         sel.PlannerEffort,
			PlannerModels:         pOpts,
			PlannerEffortChoices:  pEffs,
			ExecutorModel:         sel.ExecutorModel,
			ExecutorDisplayName:   eDisp,
			ExecutorShortName:     eShort,
			ExecutorEffort:        sel.ExecutorEffort,
			ExecutorModels:        eOpts,
			ExecutorEffortChoices: eEffs,
			SameModelNote:         sameNote,
		}

	case v1.OrchestratorMode_ORCHESTRATOR_MODE_LEGACY_PRESETS:
		active := lists.OrchestratorPresetForSlug(info, selectedSlug)
		activeSlug := ""
		if active != nil {
			activeSlug = active.Slug
		}
		presets := make([]*corev1.OrchestratorPresetOptionView, 0, len(info.Presets))
		for _, p := range info.Presets {
			if p == nil || p.Slug == "" {
				continue
			}
			presets = append(presets, &corev1.OrchestratorPresetOptionView{
				Slug:      p.Slug,
				ShortName: p.ShortName,
				Checked:   p.Slug == activeSlug,
			})
		}
		return &corev1.OrchestratorPanelView{
			Mode:               corev1.OrchestratorPanelMode_ORCHESTRATOR_PANEL_MODE_LEGACY_PRESETS,
			Presets:            presets,
			SelectedPresetSlug: activeSlug,
		}

	case v1.OrchestratorMode_ORCHESTRATOR_MODE_FIXED:
		plannerLabel := info.FixedPlannerLabel
		if plannerLabel == "" {
			plannerLabel = "Gemini 4 Carbon (high)"
		}
		executorLabel := info.FixedExecutorLabel
		if executorLabel == "" {
			executorLabel = "Gemini 4 Hydrogen (high)"
		}
		return &corev1.OrchestratorPanelView{
			Mode:      corev1.OrchestratorPanelMode_ORCHESTRATOR_PANEL_MODE_FIXED,
			FixedNote: text.Msg(text.KeyModelsOrchestratorFixedNote, text.Str("planner", plannerLabel), text.Str("executor", executorLabel)),
		}
	default:
		return nil
	}
}

func orchestratorModelSummaryA11y(panel *corev1.OrchestratorPanelView) *corev1.Text {
	if panel == nil {
		return nil
	}
	switch panel.Mode {
	case corev1.OrchestratorPanelMode_ORCHESTRATOR_PANEL_MODE_DUAL_ROLE:
		planner := panel.PlannerDisplayName
		if panel.PlannerEffort != "" {
			planner += " " + panel.PlannerEffort
		}
		executor := panel.ExecutorDisplayName
		if panel.ExecutorEffort != "" {
			executor += " " + panel.ExecutorEffort
		}
		return text.Msg(text.KeyModelsOrchestratorSummaryA11Y, text.Str("planner", planner), text.Str("executor", executor))
	case corev1.OrchestratorPanelMode_ORCHESTRATOR_PANEL_MODE_LEGACY_PRESETS:
		for _, p := range panel.Presets {
			if p != nil && p.Checked && p.ShortName != "" {
				return text.Msg(text.KeyModelsSummaryLabel, text.Str("model", "Orchestrator ("+p.ShortName+")"))
			}
		}
		return text.Msg(text.KeyModelsSummaryLabel, text.Str("model", "Orchestrator"))
	case corev1.OrchestratorPanelMode_ORCHESTRATOR_PANEL_MODE_FIXED:
		return text.Msg(text.KeyModelsSummaryLabel, text.Str("model", "Orchestrator"))
	default:
		return nil
	}
}
