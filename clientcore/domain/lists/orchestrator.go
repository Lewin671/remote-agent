package lists

import (
	"slices"
	"strings"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

const orchestratorSlugPrefix = "gemini-pro-orchestrator"

// IsOrchestratorModel reports whether m represents Antigravity's composite Orchestrator.
func IsOrchestratorModel(m *v1.ModelInfo) bool {
	return m != nil && m.Orchestrator != nil && m.Orchestrator.Mode != v1.OrchestratorMode_ORCHESTRATOR_MODE_UNSPECIFIED
}

// IsOrchestratorSlug reports whether slug names an Antigravity Orchestrator model or preset.
func IsOrchestratorSlug(slug string) bool {
	trimmed := strings.TrimSpace(slug)
	if trimmed == "" {
		return false
	}
	return strings.HasPrefix(trimmed, orchestratorSlugPrefix) || strings.EqualFold(trimmed, "orchestrator")
}

// FindOrchestratorModel returns the composite Orchestrator entry from models, or nil.
func FindOrchestratorModel(models []*v1.ModelInfo) *v1.ModelInfo {
	for _, m := range models {
		if IsOrchestratorModel(m) {
			return m
		}
	}
	return nil
}

// CloneOrchestrator returns a normalized copy of o, or nil if all fields are empty.
func CloneOrchestrator(o *v1.OrchestratorSelection) *v1.OrchestratorSelection {
	if o == nil {
		return nil
	}
	pm := strings.TrimSpace(o.PlannerModel)
	pe := strings.ToLower(strings.TrimSpace(o.PlannerEffort))
	em := strings.TrimSpace(o.ExecutorModel)
	ee := strings.ToLower(strings.TrimSpace(o.ExecutorEffort))
	if pm == "" && pe == "" && em == "" && ee == "" {
		return nil
	}
	return &v1.OrchestratorSelection{
		PlannerModel:   pm,
		PlannerEffort:  pe,
		ExecutorModel:  em,
		ExecutorEffort: ee,
	}
}

// OrchestratorEqual reports whether two OrchestratorSelection values match after normalization.
func OrchestratorEqual(a, b *v1.OrchestratorSelection) bool {
	na, nb := CloneOrchestrator(a), CloneOrchestrator(b)
	if na == nil && nb == nil {
		return true
	}
	if na == nil || nb == nil {
		return false
	}
	return na.PlannerModel == nb.PlannerModel &&
		na.PlannerEffort == nb.PlannerEffort &&
		na.ExecutorModel == nb.ExecutorModel &&
		na.ExecutorEffort == nb.ExecutorEffort
}

// ShortOrchestratorModelName compacts full family display names for chips and dual-role tabs.
// Examples: "Gemini 4 Neon" -> "Neon", "Claude Opus 5.5" -> "Opus 5.5".
func ShortOrchestratorModelName(displayName, slug string) string {
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = strings.TrimSpace(slug)
	}
	for _, prefix := range []string{"Gemini 4 ", "Gemini ", "Claude "} {
		if rest, ok := strings.CutPrefix(name, prefix); ok && strings.TrimSpace(rest) != "" {
			return strings.TrimSpace(rest)
		}
	}
	return name
}

func findRoleModel(roles []*v1.OrchestratorRoleModel, slug string) *v1.OrchestratorRoleModel {
	for _, r := range roles {
		if r != nil && r.Slug == slug {
			return r
		}
	}
	return nil
}

func resolveRoleChoice(roles []*v1.OrchestratorRoleModel, candModel, candEffort, fbModel, fbEffort string) (string, string) {
	model := strings.TrimSpace(candModel)
	effort := strings.ToLower(strings.TrimSpace(candEffort))
	var chosen *v1.OrchestratorRoleModel
	if model != "" {
		chosen = findRoleModel(roles, model)
	}
	if chosen == nil && fbModel != "" {
		chosen = findRoleModel(roles, fbModel)
		if chosen != nil && effort == "" {
			effort = strings.ToLower(strings.TrimSpace(fbEffort))
		}
	}
	if chosen == nil && len(roles) > 0 {
		chosen = roles[0]
	}
	if chosen == nil {
		if model == "" {
			model = fbModel
		}
		if effort == "" {
			effort = fbEffort
		}
		return model, effort
	}
	model = chosen.Slug
	if effort == "" || (len(chosen.Efforts) > 0 && !slices.Contains(chosen.Efforts, effort)) {
		if chosen.DefaultEffort != "" && (len(chosen.Efforts) == 0 || slices.Contains(chosen.Efforts, chosen.DefaultEffort)) {
			effort = chosen.DefaultEffort
		} else if len(chosen.Efforts) > 0 {
			effort = chosen.Efforts[0]
		} else {
			effort = ""
		}
	}
	return model, effort
}

// ResolveOrchestratorSelection returns the effective Planner/Executor pair for info,
// overlaying machineDef and explicit selections onto info's defaults.
func ResolveOrchestratorSelection(info *v1.OrchestratorInfo, explicit, machineDef *v1.OrchestratorSelection) *v1.OrchestratorSelection {
	if info == nil {
		return CloneOrchestrator(explicit)
	}
	switch info.Mode {
	case v1.OrchestratorMode_ORCHESTRATOR_MODE_DUAL_ROLE:
		pm, pe := resolveRoleChoice(info.Planners, info.DefaultPlannerModel, info.DefaultPlannerEffort, "", "")
		em, ee := resolveRoleChoice(info.Executors, info.DefaultExecutorModel, info.DefaultExecutorEffort, "", "")
		if d := CloneOrchestrator(machineDef); d != nil {
			if d.PlannerModel != "" || d.PlannerEffort != "" {
				pm, pe = resolveRoleChoice(info.Planners, d.PlannerModel, d.PlannerEffort, pm, pe)
			}
			if d.ExecutorModel != "" || d.ExecutorEffort != "" {
				em, ee = resolveRoleChoice(info.Executors, d.ExecutorModel, d.ExecutorEffort, em, ee)
			}
		}
		if e := CloneOrchestrator(explicit); e != nil {
			if e.PlannerModel != "" || e.PlannerEffort != "" {
				pm, pe = resolveRoleChoice(info.Planners, e.PlannerModel, e.PlannerEffort, pm, pe)
			}
			if e.ExecutorModel != "" || e.ExecutorEffort != "" {
				em, ee = resolveRoleChoice(info.Executors, e.ExecutorModel, e.ExecutorEffort, em, ee)
			}
		}
		return CloneOrchestrator(&v1.OrchestratorSelection{
			PlannerModel:   pm,
			PlannerEffort:  pe,
			ExecutorModel:  em,
			ExecutorEffort: ee,
		})
	case v1.OrchestratorMode_ORCHESTRATOR_MODE_FIXED:
		return CloneOrchestrator(&v1.OrchestratorSelection{
			PlannerModel:   info.DefaultPlannerModel,
			PlannerEffort:  info.DefaultPlannerEffort,
			ExecutorModel:  info.DefaultExecutorModel,
			ExecutorEffort: info.DefaultExecutorEffort,
		})
	default:
		return nil
	}
}

// ApplyOrchestratorPatch applies non-nil planner/executor patch fields with strict
// field isolation: changing one role never resets the other, and switching a role's
// model preserves its effort if supported by the new model, else snaps to default.
func ApplyOrchestratorPatch(info *v1.OrchestratorInfo, current, machineDef *v1.OrchestratorSelection, plannerModel, plannerEffort, executorModel, executorEffort *string) *v1.OrchestratorSelection {
	base := ResolveOrchestratorSelection(info, current, machineDef)
	if base == nil {
		base = &v1.OrchestratorSelection{}
	}
	pm, pe := base.PlannerModel, base.PlannerEffort
	em, ee := base.ExecutorModel, base.ExecutorEffort
	if plannerModel != nil {
		pm = strings.TrimSpace(*plannerModel)
	}
	if plannerEffort != nil {
		pe = strings.ToLower(strings.TrimSpace(*plannerEffort))
	}
	if executorModel != nil {
		em = strings.TrimSpace(*executorModel)
	}
	if executorEffort != nil {
		ee = strings.ToLower(strings.TrimSpace(*executorEffort))
	}
	if info != nil && info.Mode == v1.OrchestratorMode_ORCHESTRATOR_MODE_DUAL_ROLE {
		pm, pe = resolveRoleChoice(info.Planners, pm, pe, base.PlannerModel, base.PlannerEffort)
		em, ee = resolveRoleChoice(info.Executors, em, ee, base.ExecutorModel, base.ExecutorEffort)
	}
	return CloneOrchestrator(&v1.OrchestratorSelection{
		PlannerModel:   pm,
		PlannerEffort:  pe,
		ExecutorModel:  em,
		ExecutorEffort: ee,
	})
}

// OrchestratorPresetForSlug resolves the active preset for LEGACY_PRESETS mode.
func OrchestratorPresetForSlug(info *v1.OrchestratorInfo, slug string) *v1.OrchestratorPreset {
	if info == nil || len(info.Presets) == 0 {
		return nil
	}
	for _, p := range info.Presets {
		if p != nil && p.Slug == slug {
			return p
		}
	}
	if info.DefaultPresetSlug != "" {
		for _, p := range info.Presets {
			if p != nil && p.Slug == info.DefaultPresetSlug {
				return p
			}
		}
	}
	return info.Presets[0]
}

// FormatOrchestratorSummary formats the compact pairing summary shown in composer
// chips and unselected Orchestrator row hints.
// - Distinct models: "Neon / Hydrogen"
// - Same model, different efforts: "Neon xhigh / low"
// - Same model, same effort: "Neon high"
// - Legacy presets: "Neon"
// - Fixed: ""
func FormatOrchestratorSummary(info *v1.OrchestratorInfo, explicit, machineDef *v1.OrchestratorSelection, selectedSlug string) string {
	if info == nil {
		return ""
	}
	switch info.Mode {
	case v1.OrchestratorMode_ORCHESTRATOR_MODE_DUAL_ROLE:
		sel := ResolveOrchestratorSelection(info, explicit, machineDef)
		if sel == nil || (sel.PlannerModel == "" && sel.ExecutorModel == "") {
			return ""
		}
		pRole := findRoleModel(info.Planners, sel.PlannerModel)
		eRole := findRoleModel(info.Executors, sel.ExecutorModel)
		pDisp, eDisp := sel.PlannerModel, sel.ExecutorModel
		if pRole != nil && pRole.DisplayName != "" {
			pDisp = pRole.DisplayName
		}
		if eRole != nil && eRole.DisplayName != "" {
			eDisp = eRole.DisplayName
		}
		pShort := ShortOrchestratorModelName(pDisp, sel.PlannerModel)
		eShort := ShortOrchestratorModelName(eDisp, sel.ExecutorModel)
		if sel.PlannerModel != sel.ExecutorModel {
			return pShort + " / " + eShort
		}
		if sel.PlannerEffort != sel.ExecutorEffort {
			return pShort + " " + sel.PlannerEffort + " / " + sel.ExecutorEffort
		}
		if sel.PlannerEffort != "" {
			return pShort + " " + sel.PlannerEffort
		}
		return pShort
	case v1.OrchestratorMode_ORCHESTRATOR_MODE_LEGACY_PRESETS:
		if p := OrchestratorPresetForSlug(info, selectedSlug); p != nil {
			return p.ShortName
		}
		return ""
	default:
		return ""
	}
}

// IsOrchestratorSameRolePair reports whether Planner and Executor resolve to the
// exact same model and reasoning effort in DUAL_ROLE mode.
func IsOrchestratorSameRolePair(info *v1.OrchestratorInfo, explicit, machineDef *v1.OrchestratorSelection) bool {
	if info == nil || info.Mode != v1.OrchestratorMode_ORCHESTRATOR_MODE_DUAL_ROLE {
		return false
	}
	sel := ResolveOrchestratorSelection(info, explicit, machineDef)
	if sel == nil || sel.PlannerModel == "" {
		return false
	}
	return sel.PlannerModel == sel.ExecutorModel && sel.PlannerEffort == sel.ExecutorEffort
}

// FormatOrchestratorRoleValue formats a role selection as "<DisplayName> (<effort>)"
// or "<DisplayName>" when effort is empty (used in locked session model details).
func FormatOrchestratorRoleValue(models []*v1.ModelInfo, roleModels []*v1.OrchestratorRoleModel, slug, effort string) string {
	if slug == "" {
		return ""
	}
	name := ""
	if r := findRoleModel(roleModels, slug); r != nil && r.DisplayName != "" {
		name = r.DisplayName
	}
	if name == "" {
		if m := FindModel(models, slug); m != nil && m.DisplayName != "" {
			name = m.DisplayName
		}
	}
	if name == "" {
		name = slug
	}
	if effort != "" {
		return name + " (" + effort + ")"
	}
	return name
}
