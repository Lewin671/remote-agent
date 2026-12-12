package app

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestEffectiveWireOrchestratorGatedByMachineCapability(t *testing.T) {
	sel := &v1.OrchestratorSelection{
		PlannerModel:   "claude-opus-5-5",
		PlannerEffort:  "max",
		ExecutorModel:  "claude-sonnet-5-5",
		ExecutorEffort: "medium",
	}
	baseCfg := lists.StartConfig{
		MachineID:    "m1",
		Agent:        v1.Agent_AGENT_ANTIGRAVITY,
		Model:        "gemini-pro-orchestrator-neon",
		Orchestrator: sel,
	}

	makeModel := func(resp *v1.ListModelsResponse) *Model {
		m := &Model{state: screens.NewState(nil)}
		if resp != nil {
			m.state.MachineModels[screens.MachineAgentKey{
				MachineID: "m1",
				Agent:     v1.Agent_AGENT_ANTIGRAVITY,
			}] = &screens.ModelsCacheEntry{Loaded: true, Response: resp}
		}
		return m
	}

	// 1. Target machine advertises DUAL_ROLE Orchestrator -> forwards selection.
	dualResp := &v1.ListModelsResponse{
		DefaultModel: "gemini-4-neon",
		Models: []*v1.ModelInfo{
			{Slug: "gemini-4-neon", DisplayName: "Gemini 4 Neon"},
			{
				Slug:        "gemini-pro-orchestrator-neon",
				DisplayName: "Orchestrator",
				Orchestrator: &v1.OrchestratorInfo{
					Mode:       v1.OrchestratorMode_ORCHESTRATOR_MODE_DUAL_ROLE,
					LaunchSlug: "gemini-pro-orchestrator-neon",
				},
			},
		},
	}
	got := makeModel(dualResp).effectiveWireOrchestrator(baseCfg)
	if got == nil || got.PlannerModel != "claude-opus-5-5" || got.ExecutorEffort != "medium" {
		t.Fatalf("expected DUAL_ROLE orchestrator forwarded, got %+v", got)
	}

	// 2. Same DUAL_ROLE machine, but non-Orchestrator model picked -> nil.
	nonOrchCfg := baseCfg
	nonOrchCfg.Model = "gemini-4-neon"
	if got := makeModel(dualResp).effectiveWireOrchestrator(nonOrchCfg); got != nil {
		t.Fatalf("expected nil for non-Orchestrator model, got %+v", got)
	}

	// 3. Older daemon on same PeerVersion (ModelInfo.Orchestrator == nil) -> nil.
	oldDaemonResp := &v1.ListModelsResponse{
		DefaultModel: "gemini-4-neon",
		Models: []*v1.ModelInfo{
			{Slug: "gemini-pro-orchestrator-neon", DisplayName: "Orchestrator (Neon)"},
		},
	}
	if got := makeModel(oldDaemonResp).effectiveWireOrchestrator(baseCfg); got != nil {
		t.Fatalf("expected nil for older daemon without OrchestratorInfo, got %+v", got)
	}

	// 4. FIXED enterprise account -> nil (never spuriously rejected by daemon).
	fixedResp := &v1.ListModelsResponse{
		Models: []*v1.ModelInfo{
			{
				Slug:        "gemini-pro-orchestrator-neon",
				DisplayName: "Orchestrator",
				Orchestrator: &v1.OrchestratorInfo{
					Mode:       v1.OrchestratorMode_ORCHESTRATOR_MODE_FIXED,
					LaunchSlug: "gemini-pro-orchestrator-neon",
				},
			},
		},
	}
	if got := makeModel(fixedResp).effectiveWireOrchestrator(baseCfg); got != nil {
		t.Fatalf("expected nil for FIXED account, got %+v", got)
	}

	// 5. LEGACY_PRESETS CLI (agy 1.5.10-1.5.13) -> nil.
	legacyResp := &v1.ListModelsResponse{
		Models: []*v1.ModelInfo{
			{
				Slug:        "gemini-pro-orchestrator-neon",
				DisplayName: "Orchestrator",
				Orchestrator: &v1.OrchestratorInfo{
					Mode:       v1.OrchestratorMode_ORCHESTRATOR_MODE_LEGACY_PRESETS,
					LaunchSlug: "gemini-pro-orchestrator-neon",
				},
			},
		},
	}
	if got := makeModel(legacyResp).effectiveWireOrchestrator(baseCfg); got != nil {
		t.Fatalf("expected nil for LEGACY_PRESETS CLI, got %+v", got)
	}
}
