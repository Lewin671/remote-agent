package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/antigravity"
)

func composer(footer string) string {
	return "• done\n\x1b[1m›\x1b[0m \x1b[2mAsk Codex to do anything\x1b[0m\n  " + footer + "\n  ? for shortcuts\n"
}

// Menus as codex-cli 0.157.1 draws them (plain parts).
const (
	modelMenu = "  Select Model and Effort\n" +
		"  1. GPT-6-Astra (default)  Frontier intelligence.\n" +
		"\x1b[1;7m› 2. GPT-6-Sol (current)    Workhorse model.\n\x1b[0m" +
		"  3. GPT-6-Luna             Fast and affordable.\n" +
		"  enter select · esc back\n"
	permissionsMenu = "  Update Model Permissions\n" +
		"  1. Ask for approval          Read and edit workspace files\n" +
		"\x1b[1;7m› 2. Approve for me (current)  Only ask for unsafe actions\n\x1b[0m" +
		"  3. Full Access               Use with caution\n" +
		"  enter select · esc back\n"
	fullAccessConfirm = "  Enable full access?\n" +
		"\x1b[1;7m› 1. Yes, continue anyway  Apply full access for this session\n\x1b[0m" +
		"  2. Cancel                Go back\n" +
		"  enter select · esc back\n"
)

func effortMenu(cursor int) string {
	labels := []string{"Low", "Medium (default)", "High", "Extra high", "More reasoning…"}
	var b strings.Builder
	b.WriteString("  Select Reasoning Level for GPT-6-Luna\n")
	for i, l := range labels {
		if i == cursor {
			b.WriteString("\x1b[1;7m› ")
		} else {
			b.WriteString("  ")
		}
		b.WriteString(string(rune('1'+i)) + ". " + l + "   Description\n")
		if i == cursor {
			b.WriteString("\x1b[0m")
		}
	}
	b.WriteString("  enter default · s session · esc back\n")
	return b.String()
}

// fakeCodex reacts to keys the way Codex's menus do.
func fakeCodex(footer *string) func(f *fakeTerm, b string) {
	typed := ""
	cursor := 1
	return func(f *fakeTerm, b string) {
		switch {
		case b == "/model" || b == "/permissions" || b == "/compact" || b == "/plan":
			typed = b
		case b == "\r" && typed == "/plan":
			if !strings.HasSuffix(*footer, "Plan mode") {
				*footer += "   Plan mode"
			}
			f.screen = composer(*footer)
		case b == "\r" && typed == "/model":
			f.screen = modelMenu
		case b == "\r" && typed == "/permissions":
			f.screen = permissionsMenu
		case b == "\r" && typed == "/compact":
			f.screen = "\x1b[1m›\x1b[0m compacting\n  " + *footer + "\n"
		case strings.Contains(f.screen, "Select Model and Effort") && b == "3":
			cursor = 1
			f.screen = effortMenu(cursor)
		case strings.Contains(f.screen, "Select Reasoning Level") && b == agent.KeyDown:
			cursor++
			f.screen = effortMenu(cursor)
		case strings.Contains(f.screen, "Select Reasoning Level") && b == "s":
			level := []string{"low", "medium", "high", "xhigh"}[cursor]
			*footer = "GPT-6-Luna " + level + " · /tmp/w"
			f.screen = composer(*footer)
		case strings.Contains(f.screen, "Update Model Permissions") && b == "3":
			f.screen = fullAccessConfirm
		case strings.Contains(f.screen, "Update Model Permissions") && (b == "1" || b == "2"):
			f.screen = "• Permission selection requested: X\n" + composer(*footer)
		case strings.Contains(f.screen, "Enable full access?") && b == "1":
			f.screen = "• Permission selection requested: Full Access\n" + composer(*footer)
		case b == agent.KeyBTab:
			if strings.HasSuffix(*footer, "Plan mode") {
				*footer = strings.TrimSuffix(*footer, "   Plan mode")
			} else {
				*footer += "   Plan mode"
			}
			f.screen = composer(*footer)
		case b == agent.KeyEsc:
			f.screen = composer(*footer)
		}
	}
}

func controlHarness(t *testing.T) (*harness, *string) {
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(`{"models":[
		{"slug":"gpt-6-sol","display_name":"GPT-6-Sol","visibility":"list","priority":2},
		{"slug":"gpt-6-luna","display_name":"GPT-6-Luna","visibility":"list","priority":3}]}`), 0o600)
	h := newHarness(t, Config{Agents: map[pb.Agent]AgentConfig{pb.Agent_AGENT_CODEX: {Home: home}}})
	footer := "GPT-6-Sol medium · /tmp/w"
	h.term.mu.Lock()
	h.term.screen = composer(footer)
	h.term.onWrite = fakeCodex(&footer)
	h.term.mu.Unlock()
	return h, &footer
}

func lastSettings(h *harness) *pb.SettingsChanged {
	var last *pb.SettingsChanged
	h.s.log.Each(func(e *pb.Event) {
		if c := e.GetSettingsChanged(); c != nil {
			last = c
		}
	})
	return last
}

func TestSetModel(t *testing.T) {
	t.Parallel()
	h, footer := controlHarness(t)
	if err := h.s.setModel("gpt-6-luna", "high"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(*footer, "GPT-6-Luna high") {
		t.Fatalf("footer %q", *footer)
	}
	w := h.term.written()
	want := []string{"/model", "\r", "3", agent.KeyDown, "s"}
	if strings.Join(w, "|") != strings.Join(want, "|") {
		t.Fatalf("keys %q, want %q", w, want)
	}
	if c := lastSettings(h); c == nil || c.Model != "gpt-6-luna" || c.Effort != "high" {
		t.Fatalf("settings event %v", c)
	}
	if info := h.s.info(); info.Model != "gpt-6-luna" || info.Effort != "high" {
		t.Fatalf("info %v %v", info.Model, info.Effort)
	}
	// Display names and omitted effort resolve cleanly on Codex.
	if err := h.s.setModel("GPT-6-Luna", ""); err != nil {
		t.Fatalf("setModel by display name and default effort: %v", err)
	}
	if info := h.s.info(); info.Model != "gpt-6-luna" || info.Effort != "medium" {
		t.Fatalf("expected canonical gpt-6-luna medium, got %v %v", info.Model, info.Effort)
	}
}

func TestSetModelRefusesUnknownScreens(t *testing.T) {
	t.Parallel()
	h, _ := controlHarness(t)
	if err := h.s.setModel("gpt-9", "high"); err == nil {
		t.Fatal("picked a model the menu does not list")
	}
	// The menu was left with Esc and nothing else was chosen.
	for _, k := range h.term.written() {
		if k == "s" || k == "\r\r" {
			t.Fatalf("keys %q", h.term.written())
		}
	}
	// A draft in the input box is never typed over.
	h.term.setScreen("\x1b[1m›\x1b[0m my draft\n  GPT-6-Sol medium\n")
	n := len(h.term.written())
	if err := h.s.setModel("gpt-6-luna", "high"); !errors.Is(err, errNotReady) {
		t.Fatalf("with a draft: %v", err)
	}
	if len(h.term.written()) != n {
		t.Fatal("typed over a draft")
	}
}

func TestSetApprovalMode(t *testing.T) {
	t.Parallel()
	h, footer := controlHarness(t)
	if err := h.s.setApprovalMode(pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS); err != nil {
		t.Fatal(err)
	}
	if w := strings.Join(h.term.written(), "|"); w != "/permissions|\r|3|1" {
		t.Fatalf("keys %q", w)
	}
	if info := h.s.info(); info.Sandbox != "danger-full-access" || info.ApprovalPolicy != "never" {
		t.Fatalf("info %v", info)
	}

	// Plan turns Plan mode on and leaves the permissions alone.
	if err := h.s.setApprovalMode(pb.ApprovalMode_APPROVAL_MODE_PLAN); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(*footer, "Plan mode") {
		t.Fatalf("footer %q", *footer)
	}
	// Any other mode leaves Plan mode first.
	if err := h.s.setApprovalMode(pb.ApprovalMode_APPROVAL_MODE_ASK); err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(*footer, "Plan mode") {
		t.Fatal("still in Plan mode")
	}
	if info := h.s.info(); info.ApprovalsReviewer != "user" || info.CollaborationMode != "default" {
		t.Fatalf("info %v", info)
	}
}

func TestAnswerPlan(t *testing.T) {
	t.Parallel()
	h, _ := controlHarness(t)
	if err := h.s.answerPlan(pb.PlanChoice_PLAN_CHOICE_IMPLEMENT); !errors.Is(err, errNoPlan) {
		t.Fatalf("no plan showing: %v", err)
	}
	h.term.setScreen("  Implement this plan?\n\x1b[1;7m› 1. Yes, implement this plan  Switch\n\x1b[0m  2. Yes, clear context  Fresh\n  3. No, stay in Plan mode  Continue\n")
	if err := h.s.answerPlan(pb.PlanChoice_PLAN_CHOICE_KEEP_PLANNING); err != nil {
		t.Fatal(err)
	}
	if w := h.term.written(); len(w) != 1 || w[0] != "3" {
		t.Fatalf("keys %q", w)
	}
}

func TestListModelsAndDirectories(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(`{"models":[
		{"slug":"b","display_name":"B","visibility":"list","priority":5,"default_reasoning_level":"low","supported_reasoning_levels":[{"effort":"low"}]},
		{"slug":"hidden","display_name":"H","visibility":"hide","priority":1},
		{"slug":"a","display_name":"A","visibility":"list","priority":2,"supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}]}]}`), 0o600)
	os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"a\"\n[profiles.x]\nmodel = \"b\"\n"), 0o600)
	d := New(t.TempDir(), Config{Agents: map[pb.Agent]AgentConfig{pb.Agent_AGENT_CODEX: {Home: home}}})
	res, err := d.listModels(pb.Agent_AGENT_UNSPECIFIED)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Models) != 2 || res.Models[0].Slug != "a" || res.DefaultModel != "a" || len(res.Models[0].Efforts) != 2 {
		t.Fatalf("models %v", res)
	}

	root := t.TempDir()
	for _, n := range []string{"zeta", "Alpha", ".hidden"} {
		os.Mkdir(filepath.Join(root, n), 0o700)
	}
	os.WriteFile(filepath.Join(root, "file"), nil, 0o600)
	dirs, err := listDirectories(context.Background(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(dirs.Dirs, ",") != "Alpha,zeta" || dirs.Parent != filepath.Dir(root) {
		t.Fatalf("dirs %v", dirs)
	}
	if _, err := listDirectories(context.Background(), "relative/path", nil); err == nil {
		t.Fatal("accepted a relative path")
	}
}

func TestSettingsAndSessionArgs(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Config{})
	d := h.d
	if _, err := d.settingsStore.UpdateSettings(&pb.DaemonSettings{ApprovalTimeoutSeconds: 5}); err == nil {
		t.Fatal("accepted a 5s timeout")
	}
	st, err := d.settingsStore.UpdateSettings(&pb.DaemonSettings{ApprovalTimeoutSeconds: 300, DefaultModel: "gpt-6-sol", DefaultEffort: "high", DefaultMode: pb.ApprovalMode_APPROVAL_MODE_AUTO})
	if err != nil || st.ApprovalTimeoutSeconds != 300 {
		t.Fatalf("%v %v", st, err)
	}
	if d.settingsStore.ApprovalTimeout().Seconds() != 300 {
		t.Fatal("timeout not applied")
	}
	ag, _ := d.knownAgent(0)
	args, err := d.sessionArgs(ag, &pb.CreateSessionRequest{})
	if err != nil || !strings.Contains(strings.Join(args, " "), `-m gpt-6-sol -c model_reasoning_effort="high" -c approvals_reviewer="auto_review"`) {
		t.Fatalf("defaults: %q %v", args, err)
	}
	args, _ = d.sessionArgs(ag, &pb.CreateSessionRequest{Model: "gpt-6-luna", Mode: pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS})
	if j := strings.Join(args, " "); !strings.Contains(j, "-m gpt-6-luna") || !strings.Contains(j, `sandbox_mode="danger-full-access"`) {
		t.Fatalf("explicit: %q", args)
	}
	args, _ = d.sessionArgs(ag, &pb.CreateSessionRequest{Effort: "low"})
	if j := strings.Join(args, " "); !strings.Contains(j, "-m gpt-6-sol") || !strings.Contains(j, `model_reasoning_effort="low"`) {
		t.Fatalf("effort only: %q", args)
	}
	if _, err := d.sessionArgs(ag, &pb.CreateSessionRequest{Model: "x; rm -rf /"}); err == nil {
		t.Fatal("accepted a bad model name")
	}

	// Selecting a different model explicitly must not inherit DefaultEffort from
	// DefaultModel, and an effortless Antigravity model (Orchestrator) must not
	// inherit DefaultEffort even if saved in settings.
	if strings.Contains(strings.Join(mustSessionArgs(t, d, ag, &pb.CreateSessionRequest{Model: "gpt-6-luna"}), " "), "model_reasoning_effort") {
		t.Fatal("different explicit model inherited DefaultModel's effort")
	}
	agyAg, err := d.knownAgent(pb.Agent_AGENT_ANTIGRAVITY)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.settingsStore.UpdateSettings(&pb.DaemonSettings{
		ApprovalTimeoutSeconds: 300,
		Antigravity:            &pb.AgentDefaults{Model: "gemini-4-neon", Effort: "high", Mode: pb.ApprovalMode_APPROVAL_MODE_AUTO},
	}); err != nil {
		t.Fatal(err)
	}
	orchArgs := mustSessionArgs(t, d, agyAg, &pb.CreateSessionRequest{Model: "gemini-pro-orchestrator"})
	if j := strings.Join(orchArgs, " "); !strings.Contains(j, "--model gemini-pro-orchestrator") || strings.Contains(j, "--effort") {
		t.Fatalf("orchestrator inherited default effort: %q", orchArgs)
	}
	if _, err := d.sessionArgs(agyAg, &pb.CreateSessionRequest{Model: "gemini-pro-orchestrator", Effort: "medium"}); err == nil {
		t.Fatal("explicit effort on orchestrator must fail")
	}
	if _, err := d.settingsStore.UpdateSettings(&pb.DaemonSettings{
		ApprovalTimeoutSeconds: 300,
		Antigravity:            &pb.AgentDefaults{Model: "gemini-pro-orchestrator", Effort: "high"},
	}); err != nil {
		t.Fatal(err)
	}
	defOrchArgs := mustSessionArgs(t, d, agyAg, &pb.CreateSessionRequest{})
	if j := strings.Join(defOrchArgs, " "); !strings.Contains(j, "--model gemini-pro-orchestrator") || strings.Contains(j, "--effort") {
		t.Fatalf("effortless default model kept stale effort: %q", defOrchArgs)
	}

	// Client display names and per-model effort constraints resolve uniformly across CLIs.
	agyScript := filepath.Join(t.TempDir(), "fake-agy")
	if err := os.WriteFile(agyScript, []byte("#!/bin/sh\nprintf 'gemini-4-carbon-medium Gemini 4 Carbon (Medium)\\ngemini-pro-orchestrator Orchestrator (Carbon)\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	agyWithCatalog := antigravity.New(agyScript, t.TempDir())
	byDisplay, err := d.sessionArgs(agyWithCatalog, &pb.CreateSessionRequest{Model: "Orchestrator (Carbon)"})
	if err != nil || !strings.Contains(strings.Join(byDisplay, " "), "--model gemini-pro-orchestrator") || strings.Contains(strings.Join(byDisplay, " "), "--effort") {
		t.Fatalf("Orchestrator display name failed: %v %v", byDisplay, err)
	}
	byInline, err := d.sessionArgs(agyWithCatalog, &pb.CreateSessionRequest{Model: "gemini-4-carbon-medium"})
	if err != nil || !strings.Contains(strings.Join(byInline, " "), "--model gemini-4-carbon --effort medium") {
		t.Fatalf("inline Antigravity effort failed: %v %v", byInline, err)
	}
	if _, err := d.sessionArgs(agyWithCatalog, &pb.CreateSessionRequest{Model: "Gemini 4 Carbon", Effort: "xhigh"}); err == nil {
		t.Fatal("accepted unsupported xhigh on Gemini 4 Carbon")
	}
	if _, err := d.sessionArgs(agyWithCatalog, &pb.CreateSessionRequest{Model: "Unknown Display Name"}); err == nil || !strings.Contains(err.Error(), "remote-agent models agy") {
		t.Fatalf("expected actionable models hint, got %v", err)
	}

	// Dual-role Antigravity Orchestrator settings validation and launch spec resolution.
	dualScript := filepath.Join(t.TempDir(), "fake-agy-dual")
	dualBody := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then echo '1.5.30'; exit 0; fi\n" +
		"cat <<'EOF'\n" +
		"gemini-4-neon-high Gemini 4 Neon (High)\n" +
		"gemini-4-neon-xhigh Gemini 4 Neon (XHigh)\n" +
		"gemini-4-carbon-high Gemini 4 Carbon (High)\n" +
		"gemini-4-hydrogen-high Gemini 4 Hydrogen (High)\n" +
		"gemini-pro-orchestrator-neon Orchestrator (Neon)\n" +
		"gemini-pro-orchestrator Orchestrator (Carbon)\n" +
		"claude-opus-5-5-high Claude Opus 5.5 (High)\n" +
		"claude-sonnet-5-5-medium Claude Sonnet 5.5 (Medium)\n" +
		"EOF\n"
	if err := os.WriteFile(dualScript, []byte(dualBody), 0o700); err != nil {
		t.Fatal(err)
	}
	dualAgy := antigravity.New(dualScript, t.TempDir())
	if _, err := d.settingsStore.UpdateSettings(&pb.DaemonSettings{
		ApprovalTimeoutSeconds: 300,
		Antigravity: &pb.AgentDefaults{
			Model: "gemini-pro-orchestrator-neon",
			Orchestrator: &pb.OrchestratorSelection{
				PlannerModel:   "claude-opus-5-5",
				PlannerEffort:  "high",
				ExecutorModel:  "claude-sonnet-5-5",
				ExecutorEffort: "medium",
			},
		},
	}); err != nil {
		t.Fatalf("valid orchestrator default failed: %v", err)
	}
	specDef, err := d.sessionLaunchSpecContext(context.Background(), dualAgy, &pb.CreateSessionRequest{})
	if err != nil {
		t.Fatalf("default orchestrator spec failed: %v", err)
	}
	if specDef.launchOrch == nil || specDef.launchOrch.PlannerModel != "claude-opus-5-5" || specDef.launchOrch.ExecutorEffort != "medium" {
		t.Fatalf("inherited machine default orchestrator = %+v", specDef.launchOrch)
	}
	// Switching to a regular model must not inherit machine default orchestrator.
	specReg, err := d.sessionLaunchSpecContext(context.Background(), dualAgy, &pb.CreateSessionRequest{Model: "gemini-4-neon", Effort: "xhigh"})
	if err != nil {
		t.Fatalf("regular model spec failed: %v", err)
	}
	if specReg.launchOrch != nil || specReg.displayOrch != nil {
		t.Fatalf("regular model inherited orchestrator: %+v", specReg)
	}
	// Explicit orchestrator selection overrides machine default and aligns --model with the planner preset.
	specExplicit, err := d.sessionLaunchSpecContext(context.Background(), dualAgy, &pb.CreateSessionRequest{
		Model: "Orchestrator",
		Orchestrator: &pb.OrchestratorSelection{
			PlannerModel:   "gemini-4-carbon",
			PlannerEffort:  "high",
			ExecutorModel:  "gemini-4-neon",
			ExecutorEffort: "xhigh",
		},
	})
	if err != nil {
		t.Fatalf("explicit orchestrator spec failed: %v", err)
	}
	if !strings.Contains(strings.Join(specExplicit.args, " "), "--model gemini-pro-orchestrator") ||
		strings.Contains(strings.Join(specExplicit.args, " "), "--model gemini-pro-orchestrator-neon") ||
		specExplicit.launchOrch.PlannerModel != "gemini-4-carbon" || specExplicit.launchOrch.ExecutorEffort != "xhigh" {
		t.Fatalf("unexpected explicit orchestrator spec: %+v", specExplicit)
	}
	// Invalid effort in machine defaults is rejected.
	if _, err := d.settingsStore.UpdateSettings(&pb.DaemonSettings{
		ApprovalTimeoutSeconds: 300,
		Antigravity: &pb.AgentDefaults{
			Model:        "gemini-pro-orchestrator-neon",
			Orchestrator: &pb.OrchestratorSelection{PlannerModel: "gemini-4-neon", PlannerEffort: "invalid"},
		},
	}); err == nil {
		t.Fatal("accepted invalid orchestrator effort in daemon settings")
	}
}

func mustSessionArgs(t *testing.T, d *Daemon, ag agent.Adapter, req *pb.CreateSessionRequest) []string {
	t.Helper()
	args, err := d.sessionArgs(ag, req)
	if err != nil {
		t.Fatal(err)
	}
	return args
}

func TestSessionEnvStripsParentCodingCLISessionMarkers(t *testing.T) {
	t.Parallel()
	got := sessionEnv(map[string]string{
		"PATH":                           "/usr/local/bin:/usr/bin",
		"HTTPS_PROXY":                    "http://127.0.0.1:7890",
		"CODEX_HOME":                     "/tmp/codex-home",
		"CLAUDE_CONFIG_DIR":              "/tmp/claude-home",
		"CLAUDE_CODE_USE_VERTEX":         "1",
		"RA_SESSION":                     "parent-ra-session",
		"RA_EXE":                         "/bin/remote-agent",
		"CLAUDECODE":                     "1",
		"CLAUDE_CODE_ENTRYPOINT":         "cli",
		"CLAUDE_CODE_CHILD_SESSION":      "1",
		"CLAUDE_CODE_MESSAGING_TOKEN":    "secret",
		"CODEX_THREAD_ID":                "thread-123",
		"CODEX_SANDBOX_NETWORK_DISABLED": "1",
		"ANTIGRAVITY_AGENT":              "1",
		"ANTIGRAVITY_CONVERSATION_ID":    "conv-123",
		"ANTIGRAVITY_CSRF_TOKEN":         "secret",
		"ANTIGRAVITY_TRAJECTORY_ID":      "traj-123",
	}, nil)
	for _, stripped := range []string{
		"RA_SESSION", "RA_EXE", "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT",
		"CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_MESSAGING_TOKEN",
		"CODEX_THREAD_ID", "CODEX_SANDBOX_NETWORK_DISABLED",
		"ANTIGRAVITY_AGENT", "ANTIGRAVITY_CONVERSATION_ID", "ANTIGRAVITY_CSRF_TOKEN", "ANTIGRAVITY_TRAJECTORY_ID",
	} {
		if _, exists := got[stripped]; exists {
			t.Fatalf("%s leaked into child session env: %v", stripped, got)
		}
	}
	for _, kept := range []string{"PATH", "HTTPS_PROXY", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_USE_VERTEX"} {
		if got[kept] == "" {
			t.Fatalf("expected %s to be preserved: %v", kept, got)
		}
	}
}

// The busy state found by drive is passed to Codex, and a rejected mode
// transition must neither type keys nor record a SettingsChanged event.
func TestCodexRunningPlanTransitionDoesNotRecordSettings(t *testing.T) {
	t.Parallel()
	for _, plan := range []bool{false, true} {
		t.Run(fmt.Sprintf("from-plan-%t", plan), func(t *testing.T) {
			h, _ := controlHarness(t)
			initial, want := pb.ApprovalMode_APPROVAL_MODE_ASK, pb.ApprovalMode_APPROVAL_MODE_PLAN
			if plan {
				initial, want = want, initial
			}
			if err := h.s.setApprovalMode(initial); err != nil {
				t.Fatal(err)
			}
			countSettings := func() int {
				n := 0
				h.s.log.Each(func(e *pb.Event) {
					if e.GetSettingsChanged() != nil {
						n++
					}
				})
				return n
			}
			beforeSettings, beforeWrites := countSettings(), len(h.term.written())
			beforeMode := h.s.info().CollaborationMode
			if err := h.s.emit(&pb.Event{TurnId: "running-turn", Kind: &pb.Event_TurnStarted{TurnStarted: &pb.TurnStarted{}}}); err != nil {
				t.Fatal(err)
			}
			if err := h.s.setApprovalMode(want); !errors.Is(err, errBusy) {
				t.Fatalf("got %v, want ErrBusy", err)
			}
			if countSettings() != beforeSettings || len(h.term.written()) != beforeWrites || h.s.info().CollaborationMode != beforeMode {
				t.Fatal("rejected transition changed terminal or settings")
			}
		})
	}
}
