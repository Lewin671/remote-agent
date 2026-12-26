package antigravity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
)

const sampleDualRoleAgyModelsOutput = `gemini-4-neon-high             Gemini 4 Neon (High)
gemini-4-neon-xhigh            Gemini 4 Neon (XHigh)
gemini-4-neon-medium           Gemini 4 Neon (Medium)
gemini-4-neon-low              Gemini 4 Neon (Low)
gemini-4-carbon-medium         Gemini 4 Carbon (Medium)
gemini-4-carbon-high           Gemini 4 Carbon (High)
gemini-4-carbon-low            Gemini 4 Carbon (Low)
gemini-4-hydrogen-high         Gemini 4 Hydrogen (High)
gemini-4-hydrogen-xhigh        Gemini 4 Hydrogen (XHigh)
gemini-4-hydrogen-medium       Gemini 4 Hydrogen (Medium)
gemini-4-hydrogen-low          Gemini 4 Hydrogen (Low)
gemini-pro-orchestrator-neon   Orchestrator (Neon)
gemini-pro-orchestrator        Orchestrator (Carbon)
gemini-pro-orchestrator-argon  Orchestrator (Argon)
claude-opus-5-5-low            Claude Opus 5.5 (Low)
claude-opus-5-5-medium         Claude Opus 5.5 (Medium)
claude-opus-5-5-high           Claude Opus 5.5 (High)
claude-sonnet-5-5-low          Claude Sonnet 5.5 (Low)
claude-sonnet-5-5-medium       Claude Sonnet 5.5 (Medium)
claude-sonnet-5-5-high         Claude Sonnet 5.5 (High)
`

func TestCollapseOrchestratorTiers(t *testing.T) {
	raw, err := ParseModels(sampleDualRoleAgyModelsOutput)
	if err != nil {
		t.Fatal(err)
	}

	// Tier A: agy >= 1.5.14 consumer dual-role collapses all 3 orchestrators into 1 row at index 3.
	models, aliases := CollapseOrchestratorModels(raw, "1.5.30")
	wantSlugs := []string{
		"gemini-4-neon",
		"gemini-4-carbon",
		"gemini-4-hydrogen",
		"gemini-pro-orchestrator-neon",
		"claude-opus-5-5",
		"claude-sonnet-5-5",
	}
	if len(models) != len(wantSlugs) {
		t.Fatalf("got %d models, want %d", len(models), len(wantSlugs))
	}
	for i, slug := range wantSlugs {
		if models[i].Slug != slug {
			t.Fatalf("index %d: got %q, want %q", i, models[i].Slug, slug)
		}
	}
	orch := models[3]
	if orch.DisplayName != "Orchestrator" || len(orch.Efforts) != 0 || orch.Orchestrator == nil {
		t.Fatalf("unexpected unified orchestrator: %+v", orch)
	}
	if orch.Orchestrator.Mode != pb.OrchestratorMode_ORCHESTRATOR_MODE_DUAL_ROLE {
		t.Fatalf("mode = %v, want DUAL_ROLE", orch.Orchestrator.Mode)
	}
	if len(orch.Orchestrator.Planners) != 3 || orch.Orchestrator.Planners[0].Slug != "gemini-4-neon" || orch.Orchestrator.Planners[2].Slug != "claude-opus-5-5" {
		t.Fatalf("planners = %+v", orch.Orchestrator.Planners)
	}
	if len(orch.Orchestrator.Executors) != 3 || orch.Orchestrator.Executors[0].Slug != "gemini-4-hydrogen" || orch.Orchestrator.Executors[2].Slug != "claude-sonnet-5-5" {
		t.Fatalf("executors = %+v", orch.Orchestrator.Executors)
	}
	if orch.Orchestrator.DefaultPlannerModel != "gemini-4-neon" || orch.Orchestrator.DefaultPlannerEffort != "high" || orch.Orchestrator.DefaultExecutorModel != "gemini-4-hydrogen" || orch.Orchestrator.DefaultExecutorEffort != "high" {
		t.Fatalf("default selection = %+v", orch.Orchestrator)
	}
	if aliases["orchestrator (carbon)"] != "gemini-pro-orchestrator" || aliases["orchestrator (neon)"] != "gemini-pro-orchestrator-neon" || aliases["orchestrator"] != "gemini-pro-orchestrator-neon" {
		t.Fatalf("aliases = %+v", aliases)
	}

	// Tier B: agy < 1.5.14 exposes LEGACY_PRESETS.
	legacy, _ := CollapseOrchestratorModels(raw, "1.5.13")
	legacyOrch := legacy[3].Orchestrator
	if legacyOrch == nil || legacyOrch.Mode != pb.OrchestratorMode_ORCHESTRATOR_MODE_LEGACY_PRESETS {
		t.Fatalf("legacy mode = %+v", legacyOrch)
	}
	if len(legacyOrch.Presets) != 3 || legacyOrch.Presets[0].ShortName != "Neon" || legacyOrch.Presets[1].ShortName != "Carbon" || legacyOrch.Presets[2].ShortName != "Argon" {
		t.Fatalf("legacy presets = %+v", legacyOrch.Presets)
	}

	// Tier C: Enterprise single gemini-pro-orchestrator exposes FIXED.
	entRaw, err := ParseModels("gemini-4-carbon-high Gemini 4 Carbon (High)\ngemini-4-hydrogen-high Gemini 4 Hydrogen (High)\ngemini-pro-orchestrator Orchestrator (Carbon)\n")
	if err != nil {
		t.Fatal(err)
	}
	entModels, _ := CollapseOrchestratorModels(entRaw, "1.5.30")
	entOrch := entModels[2].Orchestrator
	if entOrch == nil || entOrch.Mode != pb.OrchestratorMode_ORCHESTRATOR_MODE_FIXED {
		t.Fatalf("enterprise mode = %+v", entOrch)
	}
	if entModels[2].Slug != "gemini-pro-orchestrator" {
		t.Fatalf("enterprise slug = %q", entModels[2].Slug)
	}

	// Tier D: No orchestrator models leaves list untouched.
	noOrchRaw, err := ParseModels("gemini-4-neon-high Gemini 4 Neon (High)\n")
	if err != nil {
		t.Fatal(err)
	}
	noOrch, _ := CollapseOrchestratorModels(noOrchRaw, "1.5.30")
	if len(noOrch) != 1 || noOrch[0].Orchestrator != nil {
		t.Fatalf("unexpected orchestrator on tier D: %+v", noOrch)
	}
}

func TestOrchestratorSettingsLaunchAndResume(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, "fake-agy")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then echo '1.5.30'; exit 0; fi\n" +
		"cat <<'EOF'\n" + sampleDualRoleAgyModelsOutput + "EOF\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(home, "settings.json"), []byte(`{
		"toolPermission": "request-review",
		"model": "Orchestrator (Neon)",
		"orchestrator": {
			"planner": "Claude Opus 5.5 (High)",
			"executor": "Gemini 4 Neon (XHigh)"
		}
	}`))

	a := New(bin, home)
	resp, err := a.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if resp.DefaultModel != "gemini-pro-orchestrator-neon" {
		t.Fatalf("DefaultModel = %q, want gemini-pro-orchestrator-neon", resp.DefaultModel)
	}
	orchInfo := findOrchestratorInfo(resp.Models)
	if orchInfo == nil {
		t.Fatalf("missing orchestrator info: %+v", resp)
	}
	if orchInfo.DefaultPlannerModel != "claude-opus-5-5" || orchInfo.DefaultPlannerEffort != "high" ||
		orchInfo.DefaultExecutorModel != "gemini-4-neon" || orchInfo.DefaultExecutorEffort != "xhigh" {
		t.Fatalf("user defaults not applied: %+v", orchInfo)
	}

	// Validate display formatting and agy-settings.json persistence across launch + resume.
	sel := &pb.OrchestratorSelection{
		PlannerModel:   "claude-opus-5-5",
		PlannerEffort:  "high",
		ExecutorModel:  "claude-sonnet-5-5",
		ExecutorEffort: "medium",
	}
	resolvedModel, launchSel, displaySel, err := a.NormalizeOrchestrator("Orchestrator", sel, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resolvedModel != "gemini-pro-orchestrator-neon" {
		t.Fatalf("resolvedModel = %q", resolvedModel)
	}
	if launchSel == nil || displaySel == nil || launchSel.PlannerModel != "claude-opus-5-5" || launchSel.ExecutorEffort != "medium" {
		t.Fatalf("launch/display = %+v / %+v", launchSel, displaySel)
	}

	// Reject unsupported effort for role.
	if _, _, _, err := a.NormalizeOrchestrator("gemini-pro-orchestrator-neon", &pb.OrchestratorSelection{
		PlannerModel:  "claude-opus-5-5",
		PlannerEffort: "xhigh",
	}, nil); err == nil {
		t.Fatal("expected error for unsupported xhigh on claude-opus-5-5")
	}

	// Reject orchestrator selection on non-orchestrator model.
	if _, _, _, err := a.NormalizeOrchestrator("gemini-4-neon", sel, nil); err == nil {
		t.Fatal("expected error when passing orchestrator selection for non-orchestrator model")
	}

	args, err := a.Options(nil, resolvedModel, "", pb.ApprovalMode_APPROVAL_MODE_AUTO)
	if err != nil {
		t.Fatal(err)
	}
	sessionDir := t.TempDir()
	argv, err := a.Argv(&agent.Launch{
		Dir:           sessionDir,
		Cwd:           "/workspace/example",
		Args:          args,
		Exe:           "/bin/remote-agent",
		RemoteSession: "sess-1",
		Orchestrator:  launchSel,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(argv, "gemini-pro-orchestrator-neon") || hasFlag(argv, "--effort") {
		t.Fatalf("unexpected argv: %v", argv)
	}
	var st struct {
		Orchestrator *orchestratorSetting `json:"orchestrator"`
	}
	rawSettings, err := os.ReadFile(filepath.Join(sessionDir, SettingsFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawSettings, &st); err != nil || st.Orchestrator == nil {
		t.Fatalf("missing orchestrator in agy-settings.json: %s", rawSettings)
	}
	if st.Orchestrator.Planner != "Claude Opus 5.5 (High)" || st.Orchestrator.Executor != "Claude Sonnet 5.5 (Medium)" {
		t.Fatalf("wrong display strings in agy-settings.json: %+v", st.Orchestrator)
	}

	// Resume must preserve orchestrator settings written at launch.
	resumed, err := a.Argv(&agent.Launch{
		Dir:       sessionDir,
		Cwd:       "/workspace/example",
		Args:      args,
		Resume:    true,
		SessionID: "conv-1",
		Context:   &pb.TurnContext{Model: "gemini-pro-orchestrator-neon", PermissionMode: "auto"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hasFlag(resumed, "--effort") {
		t.Fatalf("resume added --effort: %v", resumed)
	}
	rawSettings, _ = os.ReadFile(filepath.Join(sessionDir, SettingsFile))
	st.Orchestrator = nil
	if err := json.Unmarshal(rawSettings, &st); err != nil || st.Orchestrator == nil ||
		st.Orchestrator.Planner != "Claude Opus 5.5 (High)" || st.Orchestrator.Executor != "Claude Sonnet 5.5 (Medium)" {
		t.Fatalf("resume lost orchestrator settings: %s", rawSettings)
	}

	// StatusLine reporting "Orchestrator (Neon)" or "Orchestrator (Carbon)" still resolves to valid slug.
	if got := a.models.Resolve(bin, "Orchestrator (Neon)"); got != "gemini-pro-orchestrator-neon" {
		t.Fatalf("Resolve Orchestrator (Neon) = %q", got)
	}
	if got := a.models.Resolve(bin, "Orchestrator (Carbon)"); got != "gemini-pro-orchestrator" {
		t.Fatalf("Resolve Orchestrator (Carbon) = %q", got)
	}
	if got := a.models.Resolve(bin, "Orchestrator"); got != "gemini-pro-orchestrator-neon" {
		t.Fatalf("Resolve Orchestrator = %q", got)
	}
	if got := a.models.Resolve(bin, "Unknown Orchestrator"); got != "" {
		t.Fatalf("Resolve unknown = %q", got)
	}
	if !strings.Contains(string(rawSettings), `"Claude Opus 5.5 (High)"`) {
		t.Fatalf("expected exact display string in settings JSON")
	}
}

const sampleAgy161ModelsOutput = `gemini-4-neon-high             Gemini Neon (High)
gemini-4-neon-xhigh            Gemini Neon (XHigh)
gemini-4-neon-medium           Gemini Neon (Medium)
gemini-4-neon-low              Gemini Neon (Low)
gemini-4-carbon-medium         Gemini Carbon (Medium)
gemini-4-carbon-high           Gemini Carbon (High)
gemini-4-carbon-low            Gemini Carbon (Low)
gemini-helium-high             Gemini Helium (High)
gemini-helium-medium           Gemini Helium (Medium)
gemini-4-hydrogen-high         Gemini Hydrogen (High)
gemini-4-hydrogen-xhigh        Gemini Hydrogen (XHigh)
gemini-4-hydrogen-medium       Gemini Hydrogen (Medium)
gemini-4-hydrogen-low          Gemini Hydrogen (Low)
gemini-pro-orchestrator-neon   Orchestrator (Neon)
gemini-pro-orchestrator        Orchestrator (Carbon)
claude-opus-5-5-low            Claude Opus 5.5 (Low)
claude-opus-5-5-medium         Claude Opus 5.5 (Medium)
claude-opus-5-5-high           Claude Opus 5.5 (High)
claude-sonnet-5-5-low          Claude Sonnet 5.5 (Low)
claude-sonnet-5-5-medium       Claude Sonnet 5.5 (Medium)
claude-sonnet-5-5-high         Claude Sonnet 5.5 (High)
`

func TestOrchestratorDisplayNameDrift(t *testing.T) {
	renamedModelsOutput := strings.ReplaceAll(sampleAgy161ModelsOutput, "Gemini Carbon", "Gemini Carbon Next")

	for _, tc := range []struct {
		name             string
		modelsOutput     string
		settingsJSON     string
		wantDefaultModel string
		wantWrittenPlan  string
		wantWrittenExec  string
	}{
		{
			name:         "1.6.1 catalog with legacy settings",
			modelsOutput: sampleAgy161ModelsOutput,
			settingsJSON: `{
				"toolPermission": "request-review",
				"model": "Gemini 4 Carbon (High)",
				"orchestrator": {
					"planner": "Gemini 4 Carbon (High)",
					"executor": "Gemini 4 Neon (XHigh)"
				}
			}`,
			wantDefaultModel: "gemini-4-carbon",
			wantWrittenPlan:  "Gemini Carbon (High)",
			wantWrittenExec:  "Gemini Neon (XHigh)",
		},
		{
			name:         "1.6.1 catalog with current settings",
			modelsOutput: sampleAgy161ModelsOutput,
			settingsJSON: `{
				"toolPermission": "request-review",
				"model": "Gemini Carbon (High)",
				"orchestrator": {
					"planner": "Gemini Carbon (High)",
					"executor": "Gemini Neon (XHigh)"
				}
			}`,
			wantDefaultModel: "gemini-4-carbon",
			wantWrittenPlan:  "Gemini Carbon (High)",
			wantWrittenExec:  "Gemini Neon (XHigh)",
		},
		{
			name:         "runtime renamed display name takes precedence",
			modelsOutput: renamedModelsOutput,
			settingsJSON: `{
				"toolPermission": "request-review",
				"model": "Gemini Carbon Next (High)",
				"orchestrator": {
					"planner": "Gemini Carbon Next (High)",
					"executor": "Gemini Neon (XHigh)"
				}
			}`,
			wantDefaultModel: "gemini-4-carbon",
			wantWrittenPlan:  "Gemini Carbon Next (High)",
			wantWrittenExec:  "Gemini Neon (XHigh)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			bin := filepath.Join(home, "fake-agy")
			script := "#!/bin/sh\n" +
				"if [ \"$1\" = \"--version\" ]; then echo '1.6.1'; exit 0; fi\n" +
				"cat <<'EOF'\n" + tc.modelsOutput + "EOF\n"
			if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, filepath.Join(home, "settings.json"), []byte(tc.settingsJSON))

			a := New(bin, home)
			resp, err := a.Models(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if resp.DefaultModel != tc.wantDefaultModel {
				t.Fatalf("DefaultModel = %q, want %q", resp.DefaultModel, tc.wantDefaultModel)
			}
			orchInfo := findOrchestratorInfo(resp.Models)
			if orchInfo == nil || orchInfo.DefaultPlannerModel != "gemini-4-carbon" || orchInfo.DefaultPlannerEffort != "high" ||
				orchInfo.DefaultExecutorModel != "gemini-4-neon" || orchInfo.DefaultExecutorEffort != "xhigh" {
				t.Fatalf("unexpected orchestrator defaults: %+v", orchInfo)
			}

			resolvedModel, launchSel, _, err := a.NormalizeOrchestrator("Orchestrator", &pb.OrchestratorSelection{
				PlannerModel:   "gemini-4-carbon",
				PlannerEffort:  "high",
				ExecutorModel:  "gemini-4-neon",
				ExecutorEffort: "xhigh",
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if resolvedModel != "gemini-pro-orchestrator" {
				t.Fatalf("resolvedModel = %q, want gemini-pro-orchestrator", resolvedModel)
			}
			args, err := a.Options(nil, resolvedModel, "", pb.ApprovalMode_APPROVAL_MODE_AUTO)
			if err != nil {
				t.Fatal(err)
			}
			sessionDir := t.TempDir()
			argv, err := a.Argv(&agent.Launch{
				Dir:           sessionDir,
				Cwd:           "/workspace/example",
				Args:          args,
				Exe:           "/bin/remote-agent",
				RemoteSession: "sess-drift",
				Orchestrator:  launchSel,
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := flagValue(argv, "--model"); got != "gemini-pro-orchestrator" {
				t.Fatalf("launch --model = %q, want gemini-pro-orchestrator", got)
			}
			var st struct {
				Orchestrator *orchestratorSetting `json:"orchestrator"`
			}
			rawSettings, err := os.ReadFile(filepath.Join(sessionDir, SettingsFile))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(rawSettings, &st); err != nil || st.Orchestrator == nil {
				t.Fatalf("missing orchestrator in agy-settings.json: %s", rawSettings)
			}
			if st.Orchestrator.Planner != tc.wantWrittenPlan || st.Orchestrator.Executor != tc.wantWrittenExec {
				t.Fatalf("agy-settings.json orchestrator = %+v, want (%q, %q)", st.Orchestrator, tc.wantWrittenPlan, tc.wantWrittenExec)
			}

			// Resume without Launch.Orchestrator resolves the planner display string from agy-settings.json.
			resumed, err := a.Argv(&agent.Launch{
				Dir:       sessionDir,
				Cwd:       "/workspace/example",
				Args:      []string{"--model", "gemini-pro-orchestrator-neon", "--ra-tool-permission=request-review"},
				Resume:    true,
				SessionID: "conv-drift",
				Context:   &pb.TurnContext{Model: "gemini-pro-orchestrator-neon", PermissionMode: "auto"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := flagValue(resumed, "--model"); got != "gemini-pro-orchestrator" {
				t.Fatalf("resume --model = %q, want gemini-pro-orchestrator", got)
			}
		})
	}
}

func TestCanFetchModelsUsesTestSeamNotMagicStrings(t *testing.T) {
	home := t.TempDir()
	if !New("agy", home).canFetchModels() {
		t.Fatal(`New("agy", ...) must allow model fetching`)
	}
	if !New("/bin/true", home).canFetchModels() {
		t.Fatal(`New("/bin/true", ...) must not be special-cased out of model fetching`)
	}
	if New("", home).canFetchModels() {
		t.Fatal(`New("", ...) must not allow model fetching`)
	}
	if newTestAdapter(home).canFetchModels() {
		t.Fatal("newTestAdapter must disable model fetching via explicit test seam")
	}
}
