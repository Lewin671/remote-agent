package screens

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func testAgyDualRoleModels() *v1.ListModelsResponse {
	return &v1.ListModelsResponse{
		DefaultModel: "gemini-4-neon",
		Models: []*v1.ModelInfo{
			{Slug: "gemini-4-neon", DisplayName: "Gemini 4 Neon", Efforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "medium"},
			{Slug: "gemini-4-carbon", DisplayName: "Gemini 4 Carbon", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
			{Slug: "gemini-4-hydrogen", DisplayName: "Gemini 4 Hydrogen", Efforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "medium"},
			{
				Slug:        "gemini-pro-orchestrator-neon",
				DisplayName: "Orchestrator",
				Orchestrator: &v1.OrchestratorInfo{
					Mode:       v1.OrchestratorMode_ORCHESTRATOR_MODE_DUAL_ROLE,
					LaunchSlug: "gemini-pro-orchestrator-neon",
					Planners: []*v1.OrchestratorRoleModel{
						{Slug: "gemini-4-neon", DisplayName: "Gemini 4 Neon", Efforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "high"},
						{Slug: "claude-opus-5-5", DisplayName: "Claude Opus 5.5", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "high"},
					},
					Executors: []*v1.OrchestratorRoleModel{
						{Slug: "gemini-4-hydrogen", DisplayName: "Gemini 4 Hydrogen", Efforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "high"},
						{Slug: "gemini-4-neon", DisplayName: "Gemini 4 Neon", Efforts: []string{"low", "medium", "high", "xhigh"}, DefaultEffort: "high"},
					},
					DefaultPlannerModel:   "gemini-4-neon",
					DefaultPlannerEffort:  "high",
					DefaultExecutorModel:  "gemini-4-hydrogen",
					DefaultExecutorEffort: "high",
				},
			},
			{Slug: "claude-opus-5-5", DisplayName: "Claude Opus 5.5", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
			{Slug: "claude-sonnet-5-5", DisplayName: "Claude Sonnet 5.5", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
		},
	}
}

func TestNewSessionOrchestratorViewModelAndTrailingHint(t *testing.T) {
	st := NewState(nil)
	st.World.Connection = lists.ConnConnected
	st.World.MachinesListed = true
	st.World.PrefsLoaded = true
	online := true
	st.World.Machines = []*lists.Machine{{
		ID: "m1", Online: true, Reachable: &online,
		Meta: &v1.MachineMeta{
			Hostname: "mac-studio",
			Agents:   []*v1.AgentInfo{{Agent: v1.Agent_AGENT_ANTIGRAVITY}},
		},
	}}
	st.MachineModels[MachineAgentKey{MachineID: "m1", Agent: v1.Agent_AGENT_ANTIGRAVITY}] = &ModelsCacheEntry{
		Loaded: true, Response: testAgyDualRoleModels(),
	}

	// Regular model selected: Orchestrator row shows quiet trailing hint, no orchestrator panel.
	st.NewSessions["/proj"] = &NewSessionDraft{
		ProjectKey:        "/proj",
		ConfigInitialized: true,
		ConfigChosen:      true,
		Config: lists.StartConfig{
			MachineID: "m1", Cwd: "/proj", Agent: v1.Agent_AGENT_ANTIGRAVITY, Model: "gemini-4-neon", Effort: "xhigh",
		},
	}
	vm := BuildNewSession(st, "/proj")
	if vm.ModelPanel.Orchestrator != nil {
		t.Fatalf("expected nil orchestrator panel when regular model is selected")
	}
	if vm.OrchestratorSummary != "" {
		t.Fatalf("expected empty summary for regular model, got %q", vm.OrchestratorSummary)
	}
	if vm.ModelPanel.Models[3].TrailingHint != "Neon / Hydrogen" {
		t.Fatalf("trailing hint = %q, want Neon / Hydrogen", vm.ModelPanel.Models[3].TrailingHint)
	}

	// Orchestrator selected: top panel populated, trailing hint cleared, summary + a11y set.
	st.NewSessions["/proj"].Config.Model = "gemini-pro-orchestrator-neon"
	st.NewSessions["/proj"].Config.Effort = ""
	st.NewSessions["/proj"].Config.Orchestrator = &v1.OrchestratorSelection{
		PlannerModel: "claude-opus-5-5", PlannerEffort: "high",
		ExecutorModel: "gemini-4-hydrogen", ExecutorEffort: "medium",
	}
	vm = BuildNewSession(st, "/proj")
	orch := vm.ModelPanel.Orchestrator
	if orch == nil || orch.Mode != corev1.OrchestratorPanelMode_ORCHESTRATOR_PANEL_MODE_DUAL_ROLE {
		t.Fatalf("expected DUAL_ROLE panel, got %+v", orch)
	}
	if orch.PlannerDisplayName != "Claude Opus 5.5" || orch.PlannerShortName != "Opus 5.5" || orch.ExecutorEffort != "medium" {
		t.Fatalf("unexpected orchestrator panel: %+v", orch)
	}
	if vm.ModelPanel.Models[3].TrailingHint != "" || !vm.ModelPanel.Models[3].Checked {
		t.Fatalf("selected orchestrator row should be checked with no trailing hint: %+v", vm.ModelPanel.Models[3])
	}
	if vm.OrchestratorSummary != "Opus 5.5 / Hydrogen" {
		t.Fatalf("OrchestratorSummary = %q", vm.OrchestratorSummary)
	}
	if vm.ModelSummaryA11Y == nil || vm.ModelSummaryA11Y.Key != text.KeyModelsOrchestratorSummaryA11Y {
		t.Fatalf("ModelSummaryA11Y = %+v", vm.ModelSummaryA11Y)
	}
	if orch.SameModelNote != nil {
		t.Fatalf("unexpected same-model note: %+v", orch.SameModelNote)
	}

	// Identical planner & executor triggers same_model_note.
	st.NewSessions["/proj"].Config.Orchestrator = &v1.OrchestratorSelection{
		PlannerModel: "gemini-4-neon", PlannerEffort: "high",
		ExecutorModel: "gemini-4-neon", ExecutorEffort: "high",
	}
	vm = BuildNewSession(st, "/proj")
	if vm.ModelPanel.Orchestrator.SameModelNote == nil || vm.ModelPanel.Orchestrator.SameModelNote.Key != text.KeyModelsOrchestratorSameModelNote {
		t.Fatalf("expected same_model_note, got %+v", vm.ModelPanel.Orchestrator.SameModelNote)
	}
}

func TestSessionActionsLockedOrchestrator(t *testing.T) {
	st := NewState(nil)
	ls := &lists.Session{
		ID:        "s1",
		MachineID: "m1",
		Info: &v1.Session{
			Id:    "s1",
			Agent: v1.Agent_AGENT_ANTIGRAVITY,
			Model: "gemini-pro-orchestrator-neon",
			Orchestrator: &v1.OrchestratorSelection{
				PlannerModel:   "claude-opus-5-5",
				PlannerEffort:  "high",
				ExecutorModel:  "gemini-4-hydrogen",
				ExecutorEffort: "medium",
			},
		},
	}
	header := &corev1.SessionHeaderView{
		Found:        true,
		Model:        "gemini-pro-orchestrator-neon",
		ModelLabel:   "Orchestrator",
		Capabilities: &corev1.SessionCapabilitiesView{},
	}
	acts := buildSessionActions(
		world.SessionSnapshot{Found: true},
		st, ls, nil, header, lists.AgentInfo(v1.Agent_AGENT_ANTIGRAVITY),
		testAgyDualRoleModels(), true, false, nil, "", nil,
	)
	if !acts.HasLockedOrchestrator {
		t.Fatal("expected HasLockedOrchestrator=true")
	}
	if acts.LockedOrchestratorPlanner == nil || acts.LockedOrchestratorPlanner.Key != text.KeyModelsOrchestratorPlannerLine ||
		len(acts.LockedOrchestratorPlanner.Args) != 1 || acts.LockedOrchestratorPlanner.Args[0].GetStrValue() != "Claude Opus 5.5 (high)" {
		t.Fatalf("planner line = %+v", acts.LockedOrchestratorPlanner)
	}
	if acts.LockedOrchestratorExecutor == nil || acts.LockedOrchestratorExecutor.Key != text.KeyModelsOrchestratorExecutorLine ||
		len(acts.LockedOrchestratorExecutor.Args) != 1 || acts.LockedOrchestratorExecutor.Args[0].GetStrValue() != "Gemini 4 Hydrogen (medium)" {
		t.Fatalf("executor line = %+v", acts.LockedOrchestratorExecutor)
	}
}
