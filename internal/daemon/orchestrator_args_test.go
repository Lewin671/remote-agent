package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/antigravity"
)

func dualRoleFakeAgyBin(t *testing.T) (binDir, binPath string) {
	t.Helper()
	binDir = t.TempDir()
	binPath = filepath.Join(binDir, "agy")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then echo '1.6.1'; exit 0; fi\n" +
		"if [ \"$1\" = \"models\" ]; then\n" +
		"cat <<'EOF'\n" +
		"gemini-4-neon-high             Gemini Neon (High)\n" +
		"gemini-4-neon-xhigh            Gemini Neon (XHigh)\n" +
		"gemini-4-neon-medium           Gemini Neon (Medium)\n" +
		"gemini-4-neon-low              Gemini Neon (Low)\n" +
		"gemini-4-carbon-medium         Gemini Carbon (Medium)\n" +
		"gemini-4-carbon-high           Gemini Carbon (High)\n" +
		"gemini-4-carbon-low            Gemini Carbon (Low)\n" +
		"gemini-4-hydrogen-high         Gemini Hydrogen (High)\n" +
		"gemini-4-hydrogen-xhigh        Gemini Hydrogen (XHigh)\n" +
		"gemini-4-hydrogen-medium       Gemini Hydrogen (Medium)\n" +
		"gemini-4-hydrogen-low          Gemini Hydrogen (Low)\n" +
		"gemini-pro-orchestrator-neon   Orchestrator (Neon)\n" +
		"gemini-pro-orchestrator        Orchestrator (Carbon)\n" +
		"claude-opus-5-5-high           Claude Opus 5.5 (High)\n" +
		"claude-sonnet-5-5-medium       Claude Sonnet 5.5 (Medium)\n" +
		"EOF\n" +
		"exit 0\n" +
		"fi\n" +
		"exit 0\n"
	if err := os.WriteFile(binPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return binDir, binPath
}

func argFlagValue(args []string, name string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == name && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(args[i], name+"="); ok {
			return v
		}
	}
	return ""
}

// TestOrchestratorArgsConsistentAcrossCreateAndResume verifies that session.json
// args, agy-settings.json, and the launched CLI argv agree on the planner-aligned
// orchestrator preset slug on create and on resume.
func TestOrchestratorArgsConsistentAcrossCreateAndResume(t *testing.T) {
	binDir, agyBin := dualRoleFakeAgyBin(t)
	agyHome := t.TempDir()
	if err := os.WriteFile(filepath.Join(agyHome, "settings.json"), []byte(`{"toolPermission":"request-review"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, Config{
		Exe: "remote-agent-test",
		Agents: map[pb.Agent]AgentConfig{
			pb.Agent_AGENT_CODEX:       {Bin: "/bin/echo", Cmd: "codex"},
			pb.Agent_AGENT_ANTIGRAVITY: {Bin: agyBin, Cmd: agyBin, Home: agyHome},
		},
	})
	calls := fakeTmux(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.d.ctx = ctx

	sel := &pb.OrchestratorSelection{
		PlannerModel:   "gemini-4-carbon",
		PlannerEffort:  "high",
		ExecutorModel:  "gemini-4-neon",
		ExecutorEffort: "high",
	}
	s := createSession(t, h, &pb.CreateSessionRequest{
		Cwd:          h.dir,
		Agent:        pb.Agent_AGENT_ANTIGRAVITY,
		Model:        "gemini-pro-orchestrator-neon",
		Orchestrator: sel,
		Env:          map[string]string{"PATH": binDir + ":/usr/bin:/bin"},
	})
	defer func() {
		s.stop()
		<-s.done
		_ = s.log.Close()
	}()

	// 1. Create path: persisted session.json args, launch argv, and agy-settings.json all agree.
	m, err := loadMeta(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := argFlagValue(m.Args, "--model"); got != "gemini-pro-orchestrator" {
		t.Fatalf("create session.json --model = %q, want gemini-pro-orchestrator (args=%v)", got, m.Args)
	}
	if m.Orchestrator == nil || m.Orchestrator.PlannerModel != "gemini-4-carbon" || m.Orchestrator.ExecutorModel != "gemini-4-neon" {
		t.Fatalf("create session.json orchestrator = %+v", m.Orchestrator)
	}
	createSpec, _ := lastLaunchSpec(t, calls)
	if got := argFlagValue(createSpec.Argv, "--model"); got != "gemini-pro-orchestrator" {
		t.Fatalf("create launched --model = %q, want gemini-pro-orchestrator (argv=%v)", got, createSpec.Argv)
	}
	var agySettings struct {
		Orchestrator *struct {
			Planner  string `json:"planner"`
			Executor string `json:"executor"`
		} `json:"orchestrator"`
	}
	rawSettings, err := os.ReadFile(filepath.Join(s.dir, antigravity.SettingsFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawSettings, &agySettings); err != nil || agySettings.Orchestrator == nil {
		t.Fatalf("missing orchestrator in agy-settings.json: %s", rawSettings)
	}
	if agySettings.Orchestrator.Planner != "Gemini Carbon (High)" || agySettings.Orchestrator.Executor != "Gemini Neon (High)" {
		t.Fatalf("agy-settings.json orchestrator = %+v", agySettings.Orchestrator)
	}

	// 2. Resume path (clean session): wait for stopped loop, mark exited with no turnContext, resume.
	s.stop()
	<-s.done
	s.mu.Lock()
	s.meta.Exited = true
	s.meta.CodexSessionID = "conv-1"
	s.context = nil
	s.sessionLoops = nil
	if err := s.meta.save(s.dir); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.mu.Unlock()

	if _, err := h.d.resume(s.meta.ID); err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	resumeSpec, _ := lastLaunchSpec(t, calls)
	if got := argFlagValue(resumeSpec.Argv, "--model"); got != "gemini-pro-orchestrator" {
		t.Fatalf("resume launched --model = %q, want gemini-pro-orchestrator (argv=%v)", got, resumeSpec.Argv)
	}
	m, err = loadMeta(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := argFlagValue(m.Args, "--model"); got != "gemini-pro-orchestrator" {
		t.Fatalf("resume session.json --model = %q, want gemini-pro-orchestrator (args=%v)", got, m.Args)
	}
}

func TestSessionLaunchSpecRejectsInvalidOrchestratorRequests(t *testing.T) {
	_, agyBin := dualRoleFakeAgyBin(t)
	agyHome := t.TempDir()
	if err := os.WriteFile(filepath.Join(agyHome, "settings.json"), []byte(`{"toolPermission":"request-review","model":"Gemini Neon (High)"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, Config{
		Exe: "remote-agent-test",
		Agents: map[pb.Agent]AgentConfig{
			pb.Agent_AGENT_CODEX:       {Bin: "/bin/echo", Cmd: "codex"},
			pb.Agent_AGENT_ANTIGRAVITY: {Bin: agyBin, Cmd: agyBin, Home: agyHome},
		},
	})
	agyAg, err := h.d.knownAgent(pb.Agent_AGENT_ANTIGRAVITY)
	if err != nil {
		t.Fatal(err)
	}
	codexAg, err := h.d.knownAgent(pb.Agent_AGENT_CODEX)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		ag      agent.Adapter
		req     *pb.CreateSessionRequest
		wantErr string
	}{
		{
			name: "non-orchestrator explicit model",
			ag:   agyAg,
			req: &pb.CreateSessionRequest{
				Model:        "gemini-4-neon",
				Orchestrator: &pb.OrchestratorSelection{PlannerModel: "gemini-4-carbon", PlannerEffort: "high"},
			},
			wantErr: "requires the Orchestrator model",
		},
		{
			name: "default model is not orchestrator",
			ag:   agyAg,
			req: &pb.CreateSessionRequest{
				Orchestrator: &pb.OrchestratorSelection{PlannerModel: "gemini-4-carbon", PlannerEffort: "high"},
			},
			wantErr: "requires the Orchestrator model",
		},
		{
			name: "non-antigravity agent",
			ag:   codexAg,
			req: &pb.CreateSessionRequest{
				Orchestrator: &pb.OrchestratorSelection{PlannerModel: "gemini-4-carbon", PlannerEffort: "high"},
			},
			wantErr: "does not support orchestrator settings",
		},
		{
			name: "unsupported planner effort",
			ag:   agyAg,
			req: &pb.CreateSessionRequest{
				Model:        "gemini-pro-orchestrator",
				Orchestrator: &pb.OrchestratorSelection{PlannerModel: "gemini-4-carbon", PlannerEffort: "xhigh"},
			},
			wantErr: "not supported by gemini-4-carbon",
		},
		{
			name: "unavailable executor model",
			ag:   agyAg,
			req: &pb.CreateSessionRequest{
				Model:        "gemini-pro-orchestrator",
				Orchestrator: &pb.OrchestratorSelection{ExecutorModel: "gemini-4-carbon", ExecutorEffort: "high"},
			},
			wantErr: `orchestrator executor model "gemini-4-carbon" is not available`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.d.sessionLaunchSpecContext(context.Background(), tc.ag, tc.req)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got err %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}
