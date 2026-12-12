package codex

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
)

func TestRestoreRebuildsOpenCallsItemsUserImagesAndViews(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	lines := []string{
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`,
		// Completed call c0 should be excluded after Restore.
		`{"type":"response_item","payload":{"type":"function_call","name":"shell_command","call_id":"c0","arguments":"{\"command\":\"echo 0\"}"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"c0","output":"0"}}`,
		// Open non-exec call c1 with a completed child item inside it.
		`{"type":"response_item","payload":{"type":"function_call","name":"shell_command","call_id":"c1","arguments":"{\"command\":\"sleep 1\"}"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"CommandExecution","id":"i1","command":"sleep 1","status":"completed"}}}`,
		// Pending ImageView waiting for its tool output.
		`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"ImageView","id":"v1","path":"/tmp/pic.png"}}}`,
		// Pending user message image stashed before the matching event_msg UserMessage.
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<image name=[Image #1] path=\"/tmp/u.png\">"},{"type":"input_image","image_url":"data:image/png;base64,AAAA"},{"type":"input_text","text":"</image>"}]}}`,
	}
	p := restored(t, path, lines)
	if p.calls["c0"] != nil {
		t.Fatalf("completed call c0 leaked into restored calls: %+v", p.calls)
	}
	c1 := p.calls["c1"]
	if c1 == nil || c1.items != 1 || p.current != "c1" {
		t.Fatalf("restored open call c1 = %+v, current=%q, want items=1 current=c1", c1, p.current)
	}
	if len(p.views) != 1 || len(p.userImages) != 1 {
		t.Fatalf("restored views=%d userImages=%d, want 1 and 1", len(p.views), len(p.userImages))
	}
	// Follow-up user message event consumes restored userImages.
	evs, err := p.Parse([]byte(`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"UserMessage","id":"u1","content":[{"type":"local_image","path":"/tmp/u.png"},{"type":"text","text":"[Image #1] check"}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	var gotUser *pb.UserMessage
	for _, e := range evs {
		if u := e.GetUserMessage(); u != nil {
			gotUser = u
		}
	}
	if gotUser == nil || len(gotUser.Images) != 1 || len(p.Images()) != 1 {
		t.Fatalf("restored user image did not attach to subsequent UserMessage: %+v", gotUser)
	}
}

func TestArgvPlacesMCPConfigBeforeDoubleDash(t *testing.T) {
	a := New("codex", t.TempDir(), "")
	argv, err := a.Argv(&agent.Launch{
		Exe:           "/usr/local/bin/remote-agent",
		RemoteSession: "sess-1",
		Args:          []string{"-m", "gpt-6-sol", "--", "initial prompt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	dd := slices.Index(argv, "--")
	if dd < 0 {
		t.Fatalf("missing -- in argv: %q", argv)
	}
	mcpIdx := -1
	for i, arg := range argv {
		if arg == "-c" && i+1 < len(argv) && len(argv[i+1]) > 12 && argv[i+1][:12] == "mcp_servers." {
			mcpIdx = i
			break
		}
	}
	if mcpIdx < 0 || mcpIdx > dd {
		t.Fatalf("MCP -c flag at %d must precede -- at %d: %q", mcpIdx, dd, argv)
	}
}

func TestDefaultModelHonorsSelectedProfile(t *testing.T) {
	home := t.TempDir()
	tomlCfg := `
model = "top-model"
profile = "work"

[profiles.work]
model = "profile-model"
`
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(tomlCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(`{"models":[{"slug":"top-model","visibility":"list"},{"slug":"profile-model","visibility":"list"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := New("codex", home, "")
	m, err := a.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.DefaultModel != "profile-model" {
		t.Fatalf("DefaultModel = %q, want profile-model", m.DefaultModel)
	}
}
