package lists

import (
	"testing"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func sampleDualRoleOrchestratorInfo() *v1.OrchestratorInfo {
	return &v1.OrchestratorInfo{
		Mode:       v1.OrchestratorMode_ORCHESTRATOR_MODE_DUAL_ROLE,
		LaunchSlug: "gemini-pro-orchestrator-neon",
		Planners: []*v1.OrchestratorRoleModel{
			{Slug: "gemini-4-neon", DisplayName: "Gemini 4 Neon", Efforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "high"},
			{Slug: "gemini-4-carbon", DisplayName: "Gemini 4 Carbon", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "high"},
			{Slug: "claude-opus-5-5", DisplayName: "Claude Opus 5.5", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "high"},
		},
		Executors: []*v1.OrchestratorRoleModel{
			{Slug: "gemini-4-hydrogen", DisplayName: "Gemini 4 Hydrogen", Efforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "high"},
			{Slug: "gemini-4-neon", DisplayName: "Gemini 4 Neon", Efforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "high"},
			{Slug: "claude-sonnet-5-5", DisplayName: "Claude Sonnet 5.5", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "high"},
		},
		DefaultPlannerModel:   "gemini-4-neon",
		DefaultPlannerEffort:  "high",
		DefaultExecutorModel:  "gemini-4-hydrogen",
		DefaultExecutorEffort: "high",
	}
}

func TestOrchestratorSummaryAndPatchIsolation(t *testing.T) {
	info := sampleDualRoleOrchestratorInfo()

	if got := FormatOrchestratorSummary(info, nil, nil, ""); got != "Neon / Hydrogen" {
		t.Fatalf("default summary = %q, want Neon / Hydrogen", got)
	}
	if IsOrchestratorSameRolePair(info, nil, nil) {
		t.Fatal("default pair should not be same-model")
	}

	// Switch planner to Opus 5.5 while executor stays Hydrogen high.
	pm := "claude-opus-5-5"
	sel := ApplyOrchestratorPatch(info, nil, nil, &pm, nil, nil, nil)
	if sel.PlannerModel != "claude-opus-5-5" || sel.PlannerEffort != "high" || sel.ExecutorModel != "gemini-4-hydrogen" || sel.ExecutorEffort != "high" {
		t.Fatalf("after planner switch: %+v", sel)
	}
	if got := FormatOrchestratorSummary(info, sel, nil, ""); got != "Opus 5.5 / Hydrogen" {
		t.Fatalf("summary = %q", got)
	}

	// Switch planner to Neon xhigh, then switch planner to Opus 5.5 (no xhigh) -> snaps to high.
	neon, xhigh := "gemini-4-neon", "xhigh"
	sel = ApplyOrchestratorPatch(info, sel, nil, &neon, &xhigh, nil, nil)
	if sel.PlannerModel != "gemini-4-neon" || sel.PlannerEffort != "xhigh" {
		t.Fatalf("after neon xhigh: %+v", sel)
	}
	sel = ApplyOrchestratorPatch(info, sel, nil, &pm, nil, nil, nil)
	if sel.PlannerModel != "claude-opus-5-5" || sel.PlannerEffort != "high" {
		t.Fatalf("expected snap from xhigh to high on Opus 5.5: %+v", sel)
	}

	// Same model, different efforts -> "Neon xhigh / low" and NOT same-role-pair.
	low := "low"
	sel = ApplyOrchestratorPatch(info, sel, nil, &neon, &xhigh, &neon, &low)
	if got := FormatOrchestratorSummary(info, sel, nil, ""); got != "Neon xhigh / low" {
		t.Fatalf("same model diff effort = %q", got)
	}
	if IsOrchestratorSameRolePair(info, sel, nil) {
		t.Fatal("different efforts should not trigger same-model notice")
	}

	// Same model, same effort -> "Neon low" and triggers same-role-pair.
	sel = ApplyOrchestratorPatch(info, sel, nil, nil, &low, nil, nil)
	if got := FormatOrchestratorSummary(info, sel, nil, ""); got != "Neon low" {
		t.Fatalf("same model same effort = %q", got)
	}
	if !IsOrchestratorSameRolePair(info, sel, nil) {
		t.Fatal("identical planner & executor must trigger same-model notice")
	}

	// Legacy presets summary.
	legacy := &v1.OrchestratorInfo{
		Mode: v1.OrchestratorMode_ORCHESTRATOR_MODE_LEGACY_PRESETS,
		Presets: []*v1.OrchestratorPreset{
			{Slug: "gemini-pro-orchestrator-neon", DisplayName: "Orchestrator (Neon)", ShortName: "Neon"},
			{Slug: "gemini-pro-orchestrator", DisplayName: "Orchestrator (Carbon)", ShortName: "Carbon"},
		},
		DefaultPresetSlug: "gemini-pro-orchestrator-neon",
	}
	if got := FormatOrchestratorSummary(legacy, nil, nil, "gemini-pro-orchestrator"); got != "Carbon" {
		t.Fatalf("legacy summary = %q, want Carbon", got)
	}

	// Fixed mode summary is empty.
	fixed := &v1.OrchestratorInfo{Mode: v1.OrchestratorMode_ORCHESTRATOR_MODE_FIXED}
	if got := FormatOrchestratorSummary(fixed, nil, nil, "gemini-pro-orchestrator"); got != "" {
		t.Fatalf("fixed summary = %q, want empty", got)
	}
}

func TestShownModelsKeepsSixAndPreservesOrchestratorWhenFolding(t *testing.T) {
	six := []*v1.ModelInfo{
		{Slug: "gemini-4-neon", DisplayName: "Gemini 4 Neon"},
		{Slug: "gemini-4-carbon", DisplayName: "Gemini 4 Carbon"},
		{Slug: "gemini-4-hydrogen", DisplayName: "Gemini 4 Hydrogen"},
		{Slug: "gemini-pro-orchestrator-neon", DisplayName: "Orchestrator", Orchestrator: sampleDualRoleOrchestratorInfo()},
		{Slug: "claude-opus-5-5", DisplayName: "Claude Opus 5.5"},
		{Slug: "claude-sonnet-5-5", DisplayName: "Claude Sonnet 5.5"},
	}
	if got := ShownModels(six, nil, false); len(got) != 6 {
		t.Fatalf("6 models should not fold, got %d", len(got))
	}
	// Legacy slug resolves to unified Orchestrator model.
	if m := FindModel(six, "gemini-pro-orchestrator-argon"); m == nil || m.Slug != "gemini-pro-orchestrator-neon" {
		t.Fatalf("legacy slug did not resolve to unified orchestrator: %+v", m)
	}

	seven := append(six, &v1.ModelInfo{Slug: "gpt-oss-120b", DisplayName: "GPT-OSS 120B"})
	folded := ShownModels(seven, seven[6], false)
	// Must keep first 3 + Orchestrator + picked 7th model.
	if len(folded) != 5 || folded[3].Slug != "gemini-pro-orchestrator-neon" || folded[4].Slug != "gpt-oss-120b" {
		t.Fatalf("folded 7 models = %+v", folded)
	}
}
