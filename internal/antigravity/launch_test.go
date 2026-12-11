package antigravity

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
)

func TestLaunchPermissionAndResume(t *testing.T) {
	for _, tc := range []struct {
		name, global string
		mode         pb.ApprovalMode
		want         string
		full         bool
	}{
		{"explicit ask", "always-proceed", pb.ApprovalMode_APPROVAL_MODE_ASK, "request-review", false},
		{"explicit full", "request-review", pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS, "always-proceed", true},
		{"explicit auto", "always-proceed", pb.ApprovalMode_APPROVAL_MODE_AUTO, "request-review", false},
		{"explicit plan", "always-proceed", pb.ApprovalMode_APPROVAL_MODE_PLAN, "request-review", false},
		{"follow full", "always-proceed", 0, "always-proceed", true},
		{"follow strict", "strict", 0, "strict", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			config := filepath.Join(home, "settings.json")
			original := []byte(`{"toolPermission":"` + tc.global + `","statusLine":{"type":"command","command":"cat","padding":2,"refreshInterval":5}}`)
			mustWrite(t, config, original)
			a := launchTestAdapter(t, home)
			args, err := a.Options(nil, "gemini-3.8-flash", "low", tc.mode)
			if err != nil {
				t.Fatal(err)
			}
			if a.FullAccess(args) != tc.full {
				t.Fatal("wrong full-access capability")
			}
			l := &agent.Launch{Dir: t.TempDir(), Cwd: "/workspace/project", Args: args, Exe: "/bin/remote-agent", RemoteSession: "remote-session"}
			argv, err := a.Argv(l)
			if err != nil {
				t.Fatal(err)
			}
			if hasFlag(argv, "--ra-tool-permission") || hasFlag(argv, "--dangerously-skip-permissions") || hasFlag(argv, "--conversation") {
				t.Fatalf("bad argv %v", argv)
			}
			var st map[string]any
			b, _ := os.ReadFile(filepath.Join(l.Dir, SettingsFile))
			if json.Unmarshal(b, &st) != nil || st["toolPermission"] != tc.want || st["agentMode"] != "" {
				t.Fatalf("settings %s", b)
			}
			if got, _ := os.ReadFile(config); string(got) != string(original) {
				t.Fatal("user settings changed")
			}
			hooks, err := os.ReadFile(filepath.Join(l.Dir, AddonDir, ".agents", "hooks.json"))
			if err != nil {
				t.Fatal(err)
			}
			for _, event := range []string{"SessionStart", "PreToolUse", "Stop"} {
				if !strings.Contains(string(hooks), hookCommand+" "+event) { // JSON escapes quotes
					var groups map[string]map[string]json.RawMessage
					if json.Unmarshal(hooks, &groups) != nil || len(groups["remote-agent"][event]) == 0 {
						t.Fatalf("missing hook %s", event)
					}
				}
			}
			mcp, _ := os.ReadFile(filepath.Join(l.Dir, AddonDir, ".agents", "plugins", "remote-agent", "mcp_config.json"))
			if !strings.Contains(string(mcp), "remote_agent") || !strings.Contains(string(mcp), "remote-session") {
				t.Fatal("MCP binding missing")
			}
			manifest := filepath.Join(l.Dir, AddonDir, ".agents", "plugins", "remote-agent", "plugin.json")
			var plugin struct {
				Name string `json:"name"`
			}
			manifestJSON, err := os.ReadFile(manifest)
			if err != nil || json.Unmarshal(manifestJSON, &plugin) != nil || plugin.Name != "remote-agent" {
				t.Fatal("native MCP plugin manifest missing")
			}
			if info, err := os.Stat(manifest); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatal("plugin manifest must be private")
			}
			if _, err := os.Stat(filepath.Join(l.Dir, AddonDir, ".agents", "mcp_config.json")); !os.IsNotExist(err) {
				t.Fatal("standalone MCP registration must not be generated")
			}
			mustWrite(t, config, []byte(`{"toolPermission":"always-proceed"}`))
			l.Resume = true
			l.SessionID = "conversation"
			l.FullAccess = tc.full
			l.Context = &pb.TurnContext{PermissionMode: "default", Model: "gemini-3.8-flash", Effort: "low"}
			l.Args = append(l.Args, "--mode", "plan")
			resumed, err := a.Argv(l)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(resumed, "--conversation") || hasFlag(resumed, "--mode") {
				t.Fatalf("resume did not clear old mode %v", resumed)
			}
			b, _ = os.ReadFile(filepath.Join(l.Dir, SettingsFile))
			_ = json.Unmarshal(b, &st)
			if st["toolPermission"] != tc.want || st["agentMode"] != "" {
				t.Fatal("resume changed original policy")
			}
		})
	}
}
func mustWrite(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}
func TestOptionsAndDefaultMode(t *testing.T) {
	a := launchTestAdapter(t, t.TempDir())
	for _, flag := range ownFlags {
		if _, err := a.Options([]string{flag}, "", "", 0); err == nil {
			t.Fatalf("accepted %s", flag)
		}
	}
	for _, mode := range []pb.ApprovalMode{1, 2, 3, 4} {
		if _, err := a.Options(nil, "gemini-3.8-flash", "low", mode); err != nil {
			t.Fatalf("mode %v: %v", mode, err)
		}
	}
	if _, err := a.Options(nil, "x;touch injected", "", 0); err == nil {
		t.Fatal("unsafe model")
	}
	for _, tc := range []struct {
		policy string
		mode   pb.ApprovalMode
		known  bool
	}{
		{"always-proceed", pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS, true}, {"request-review", pb.ApprovalMode_APPROVAL_MODE_ASK, true}, {"strict", pb.ApprovalMode_APPROVAL_MODE_ASK, true}, {"proceed-in-sandbox", 0, false}, {"", 0, false},
	} {
		mustWrite(t, filepath.Join(a.home, "settings.json"), []byte(`{"toolPermission":"`+tc.policy+`"}`))
		m, k, _ := a.DefaultMode("")
		if m != tc.mode || k != tc.known {
			t.Fatalf("policy %q: %v %v", tc.policy, m, k)
		}
	}
	if _, err := a.Argv(&agent.Launch{ForkOf: "parent"}); err != agent.ErrUnsupported {
		t.Fatal("fork must be unsupported")
	}
}

func launchTestAdapter(t *testing.T, home string) *Adapter {
	t.Helper()
	a := New("agy", home)
	models, err := ParseModels(sampleAgyModelsOutput)
	if err != nil {
		t.Fatal(err)
	}
	a.models.cached, a.models.bin, a.models.fetchedAt = &pb.ListModelsResponse{Models: models}, a.Bin(), time.Now()
	return a
}

func TestLaunchTrustIncludesCanonicalWorkspaceAndAddon(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.MkdirAll(filepath.Join(real, "addon"), 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Trusted []string `json:"trustedWorkspaces"`
	}
	if err := json.Unmarshal(buildSettingsJSON(alias, filepath.Join(alias, "addon"), "request-review", nil), &settings); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{alias, filepath.Join(alias, "addon")} {
		canonical, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(settings.Trusted, path) || !slices.Contains(settings.Trusted, canonical) {
			t.Fatalf("missing trust for %q: %v", path, settings.Trusted)
		}
	}
	canonical, _ := filepath.EvalSymlinks(real)
	if !slices.Contains(settings.Trusted, canonical) {
		t.Fatal("canonical workspace missing")
	}
}

func TestFollowingSettingsPreservesExplicitNativeCycle(t *testing.T) {
	for _, cycle := range []string{"auto", "plan", "accept-edits"} {
		home := t.TempDir()
		config := []byte(`{"toolPermission":"request-review","agentMode":"` + cycle + `"}`)
		mustWrite(t, filepath.Join(home, "settings.json"), config)
		a := launchTestAdapter(t, home)
		args, err := a.Options(nil, "", "", pb.ApprovalMode_APPROVAL_MODE_UNSPECIFIED)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(args, cycle) || !hasFlag(args, "--mode") {
			t.Fatalf("lost explicit native cycle: %v", args)
		}
		args, err = a.Options(nil, "", "", pb.ApprovalMode_APPROVAL_MODE_ASK)
		if err != nil || hasFlag(args, "--mode") {
			t.Fatalf("explicit Ask inherited wider mode: %v %v", args, err)
		}
	}
}

func TestReplaceModelArgsKeepsOnlyTheRequestedSwitch(t *testing.T) {
	a := New("agy", t.TempDir())
	args, err := a.ReplaceModelArgs([]string{"--model", "gemini-4-neon", "--effort=high", "--add-dir", "/workspace"}, "gemini-4-carbon", "medium")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--add-dir", "/workspace", "--model", "gemini-4-carbon", "--effort", "medium"}
	if !slices.Equal(args, want) {
		t.Fatalf("args=%v want=%v", args, want)
	}
	args, err = a.ReplaceModelArgs(args, "gemini-4-hydrogen-high", "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(args, "gemini-4-hydrogen") || !slices.Contains(args, "high") {
		t.Fatalf("inline effort was not split: %v", args)
	}
}

func TestEffortlessOrchestratorModelsRejectExplicitEffortAndClearOnResume(t *testing.T) {
	// Even with an unpopulated cache, Orchestrator models never accept --effort.
	cold := New("agy", t.TempDir())
	for _, slug := range []string{"gemini-pro-orchestrator", "gemini-pro-orchestrator-neon", "gemini-pro-orchestrator-argon"} {
		args, err := cold.Options(nil, slug, "", pb.ApprovalMode_APPROVAL_MODE_AUTO)
		if err != nil || hasFlag(args, "--effort") || !slices.Contains(args, slug) {
			t.Fatalf("%s without effort: args=%v err=%v", slug, args, err)
		}
		_, err = cold.Options(nil, slug, "medium", pb.ApprovalMode_APPROVAL_MODE_AUTO)
		var noEff *agent.EffortNotSupportedError
		if !errors.As(err, &noEff) {
			t.Fatalf("%s with effort: expected EffortNotSupportedError, got %v", slug, err)
		}
	}

	home := t.TempDir()
	mustWrite(t, filepath.Join(home, "settings.json"), []byte(`{"toolPermission":"request-review"}`))
	a := launchTestAdapter(t, home)
	dir := t.TempDir()
	initial, err := a.Options(nil, "gemini-4-argon", "high", pb.ApprovalMode_APPROVAL_MODE_AUTO)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Argv(&agent.Launch{Dir: dir, Cwd: "/workspace", Args: initial, Exe: "/bin/remote-agent", RemoteSession: "s1"}); err != nil {
		t.Fatal(err)
	}
	resumed, err := a.Argv(&agent.Launch{
		Dir: dir, Cwd: "/workspace", Args: initial, Resume: true, SessionID: "conv-1",
		Context: &pb.TurnContext{Model: "gemini-pro-orchestrator", Effort: "high", PermissionMode: "auto"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hasFlag(resumed, "--effort") || !slices.Contains(resumed, "gemini-pro-orchestrator") {
		t.Fatalf("resume kept --effort for effortless model: %v", resumed)
	}
}
