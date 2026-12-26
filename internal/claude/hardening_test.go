package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/tail"
)

func TestPlainTextReplacesNBSP(t *testing.T) {
	got := plainText("\x1b[1m❯\u00a0hello\u00a0world\x1b[0m")
	if got != "❯ hello world" {
		t.Fatalf("plainText = %q, want %q", got, "❯ hello world")
	}
}

func TestArgvAndFullAccessRespectDefaultModePrecedence(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	dir := t.TempDir()

	// User settings say default, but project local settings set bypassPermissions.
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"permissions":{"defaultMode":"default"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cwd, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".claude", "settings.local.json"), []byte(`{"permissions":{"defaultMode":"bypassPermissions"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	a := New("claude", home)
	argv, err := a.Argv(&agent.Launch{
		Dir:        dir,
		Cwd:        cwd,
		SessionID:  "sid-1",
		Resume:     true,
		FullAccess: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.Index(argv, "--permission-mode")
	if idx < 0 || idx+1 >= len(argv) || argv[idx+1] != "default" {
		t.Fatalf("resume did not guard against project-level bypass escalation: %q", argv)
	}

	// FullAccess consults managedSettings ahead of user settings.
	origManaged := managedSettings
	t.Cleanup(func() { managedSettings = origManaged })
	managed := filepath.Join(t.TempDir(), "managed-settings.json")
	if err := os.WriteFile(managed, []byte(`{"permissions":{"defaultMode":"bypassPermissions"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	managedSettings = managed
	if !a.FullAccess(nil) {
		t.Fatal("FullAccess ignored managedSettings bypassPermissions")
	}
}

func TestParserReportedFIFOAndPlanCleanupOnTurnEnd(t *testing.T) {
	p := NewParser()
	for i := 0; i < 1005; i++ {
		p.report(fmt.Sprintf("id-%04d", i))
	}
	if p.reported.Len() != 1000 {
		t.Fatalf("reported size = %d, want 1000", p.reported.Len())
	}
	if p.reported.Has("id-0000") || p.reported.Has("id-0004") {
		t.Fatal("oldest reported entries were not evicted")
	}
	if !p.reported.Has("id-0005") || !p.reported.Has("id-1004") {
		t.Fatal("recent reported entries were lost on eviction")
	}

	// TurnEnded cleans p.plans in both Replay and endTurn.
	p.Replay(&pb.Event{TurnId: "t1", Kind: &pb.Event_TurnStarted{TurnStarted: &pb.TurnStarted{}}})
	p.Replay(&pb.Event{TurnId: "t1", Kind: &pb.Event_PlanProposed{PlanProposed: &pb.PlanProposed{CallId: "plan-1"}}})
	if !p.plans["plan-1"] {
		t.Fatal("plan-1 not recorded on Replay")
	}
	p.Replay(&pb.Event{TurnId: "t1", Kind: &pb.Event_TurnEnded{TurnEnded: &pb.TurnEnded{}}})
	if len(p.plans) != 0 {
		t.Fatalf("p.plans not cleared on Replay TurnEnded: %v", p.plans)
	}

	p.inTurn = true
	p.turnID = "t2"
	p.plans["plan-2"] = true
	_ = p.endTurn(pb.TurnOutcome_TURN_OUTCOME_COMPLETED, "", 0)
	if len(p.plans) != 0 {
		t.Fatalf("p.plans not cleared on endTurn: %v", p.plans)
	}
}

func TestWriteCopiedUsesBoundedTailReader(t *testing.T) {
	dir := t.TempDir()
	transcript := filepath.Join(dir, "transcript.jsonl")
	b64 := strings.Repeat("QUJD", (tail.MaxLine+1024)/4)
	longRec, err := json.Marshal(map[string]any{
		"uuid": "u-long",
		"data": "data:image/png;base64," + b64,
	})
	if err != nil {
		t.Fatal(err)
	}
	shortRec := []byte(`{"uuid":"u-short"}`)
	content := append(append(longRec, '\n'), append(shortRec, '\n')...)
	if err := os.WriteFile(transcript, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeCopied(dir, transcript, int64(len(content))); err != nil {
		t.Fatal(err)
	}
	a := New("claude", t.TempDir())
	copied := a.Copied(dir)
	if copied == nil || !copied([]byte(`{"uuid":"u-long"}`)) || !copied([]byte(`{"uuid":"u-short"}`)) {
		t.Fatal("writeCopied missed expected UUIDs")
	}
	if copied([]byte(`{"uuid":"u-other"}`)) {
		t.Fatal("writeCopied matched unexpected UUID")
	}
}
