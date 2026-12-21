package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
)

func TestModelCacheSingleflightReleasesLockAndHonorsCancel(t *testing.T) {
	dir := t.TempDir()
	gate := filepath.Join(dir, "gate")
	started := filepath.Join(dir, "started")
	countFile := filepath.Join(dir, "count")
	if err := syscall.Mkfifo(started, 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "agy")
	// Each run reports its start through the FIFO from a background writer, so
	// an unexpected second run still reaches the gate and fails the count check
	// instead of blocking on the FIFO. A run left behind by a failed test exits
	// once the temporary directory is removed.
	script := `#!/bin/sh
echo x >> ` + countFile + `
echo started > ` + started + ` &
while [ ! -f ` + gate + ` ]; do
  [ -d ` + dir + ` ] || exit 1
  sleep 0.02
done
printf '%s\n' 'gemini-4-hydrogen-low Gemini 4 Hydrogen (Low)'
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	// Blocks until a run has started.
	waitStarted := func() {
		t.Helper()
		if _, err := os.ReadFile(started); err != nil {
			t.Fatal(err)
		}
	}

	mc := NewModelCache(time.Minute)
	const n = 4
	var wg sync.WaitGroup
	errs := make([]error, n)
	resps := make([]*pb.ListModelsResponse, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			resps[idx], errs[idx] = mc.Get(context.Background(), bin, "", "", nil, nil)
		}(i)
	}
	waitStarted()

	// The run is held at the gate until Resolve and SupportsEffort return, so
	// holding mc.mu across the subprocess would deadlock here.
	_ = mc.Resolve(bin, "Gemini 4 Hydrogen (Low)")
	_, _ = mc.SupportsEffort(bin, "gemini-4-hydrogen")

	// Release gate so the single flight completes.
	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	for i := 0; i < n; i++ {
		if errs[i] != nil || resps[i] == nil || len(resps[i].Models) != 1 {
			t.Fatalf("caller %d failed: resp=%v err=%v", i, resps[i], errs[i])
		}
	}
	b, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	if runs := len(strings.Fields(string(b))); runs != 1 {
		t.Fatalf("expected 1 coalesced subprocess invocation, got %d", runs)
	}

	// A cancelled caller returns while a fresh flight is still blocked; as the
	// last waiter it also cancels the flight, which stops the subprocess.
	_ = os.Remove(gate)
	mc2 := NewModelCache(time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := mc2.Get(ctx, bin, "", "", nil, nil)
		done <- err
	}()
	waitStarted()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Get err = %v, want Canceled", err)
	}
}

func TestActiveQuestionAreaUsesLastHeaderOnAnswerAndMultiSelect(t *testing.T) {
	a := New("", "")
	oldAndActive := strings.Join([]string{
		"Question 1/2:",
		"Pick old thing",
		"  1. [x] Alpha",
		"  2. [ ] Beta",
		"↑/↓ Navigate",
		"",
		"Question 2/2:",
		"Pick active things",
		"> 1. [ ] Alpha",
		"  2. [ ] Beta",
		"↑/↓ Navigate · space Toggle · enter Submit",
	}, "\n")
	afterToggle := strings.Replace(oldAndActive, "> 1. [ ] Alpha", "> 1. [x] Alpha", 1)

	q := &pb.QuestionAsked{
		QuestionId: "q1",
		Questions: []*pb.Question{
			{
				Id:   "Pick old thing",
				Text: "Pick old thing",
				Options: []*pb.QuestionOption{
					{Label: "Alpha"},
					{Label: "Beta"},
				},
				MultiSelect: true,
			},
			{
				Id:   "Pick active things",
				Text: "Pick active things",
				Options: []*pb.QuestionOption{
					{Label: "Alpha"},
					{Label: "Beta"},
				},
				MultiSelect: true,
			},
		},
	}

	term := &fakeTerm{screen: oldAndActive}
	term.onWrite = func(b []byte) {
		if string(b) == "1" {
			term.screen = afterToggle
		}
	}
	idx := int32(1)
	if err := a.Answer(term, q, &idx, []int32{1}); err != nil {
		t.Fatalf("Answer failed with earlier question in scrollback: %v", err)
	}
	if string(term.written) != "1\r" {
		t.Fatalf("written = %q, want %q", term.written, "1\r")
	}
}

func TestPermissionPositionIgnoresCommandBodySubstrings(t *testing.T) {
	a := New("", "")
	cmd := `echo "Allow calling this tool?" && echo "Run this command?"`
	screen := strings.Join([]string{
		"Command",
		"────────────────────────────────────────",
		"Requesting permission for:",
		"   " + cmd,
		"",
		"Run this command?",
		"> 1. Yes, run command",
		"  2. Yes, and always allow in this conversation for commands that start with 'echo'",
		"  3. Yes, and always allow for commands that start with 'echo' (Persist to settings.json)",
		"  4. No, cancel",
		"  ↑/↓ Navigate",
	}, "\n")
	input, _ := json.Marshal(map[string]string{"CommandLine": cmd})
	h := &agent.Hook{ToolName: "run_command", ToolUseID: "conv/step_10", ToolInput: input}
	req, ok := a.MatchApproval(screen, h)
	if !ok || req == nil {
		t.Fatal("command body containing permission phrases hijacked permissionPosition")
	}
}

func TestParserLineIndexSkipResetAndTruncation(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "conv-xyz", ".system_generated", "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	transcriptPath := filepath.Join(logs, "transcript.jsonl")

	p := NewParser()
	p.SetTranscriptPath(transcriptPath)
	// Invalid JSON must not increment lineIndex.
	if _, err := p.Parse([]byte("{not-json")); err == nil {
		t.Fatal("expected parse error")
	}
	if p.lineIndex != 0 {
		t.Fatalf("lineIndex after failed Parse = %d, want 0", p.lineIndex)
	}
	// SkipLine advances lineIndex once when permanently skipped.
	p.SkipLine()
	if p.lineIndex != 1 {
		t.Fatalf("lineIndex after SkipLine = %d, want 1", p.lineIndex)
	}
	p.Reset()
	if p.lineIndex != 0 {
		t.Fatalf("lineIndex after Reset = %d, want 0", p.lineIndex)
	}

	// Restore with end > 0 updates artifactRoot and conversation via SetTranscriptPath.
	line1 := `{"step_index":0,"type":"USER_INPUT","content":"<USER_REQUEST>hi</USER_REQUEST>"}` + "\n"
	if err := os.WriteFile(transcriptPath, []byte(line1), 0o600); err != nil {
		t.Fatal(err)
	}
	p2 := NewParser()
	if err := p2.Restore(transcriptPath, int64(len(line1))); err != nil {
		t.Fatal(err)
	}
	if p2.conversation != "conv-xyz" || p2.artifactRoot == "" || p2.lineIndex != 1 {
		t.Fatalf("Restore(end>0) state: conv=%q root=%q lineIndex=%d", p2.conversation, p2.artifactRoot, p2.lineIndex)
	}

	// Large tool input is truncated to 16 KiB while InputDigest uses full untruncated args,
	// and plan ToolCall.Output is truncated to 16 KiB too.
	bigContent := strings.Repeat("中", 10000) // 30,000 bytes (> 16 KiB)
	planPath := filepath.Join(dir, "conv-xyz", "plan.md")
	nativeArgs, _ := json.Marshal(map[string]any{
		"Path":             planPath,
		"Content":          bigContent,
		"ArtifactMetadata": map[string]any{"RequestFeedback": true, "Summary": "s", "UserFacing": true},
	})
	fullRec, _ := json.Marshal(map[string]any{
		"step_index": 1,
		"type":       "PLANNER_RESPONSE",
		"tool_calls": []any{map[string]any{"name": "write_file", "args": json.RawMessage(nativeArgs)}},
	})
	if err := os.WriteFile(filepath.Join(logs, "transcript_full.jsonl"), append(fullRec, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	compactRec := `{"step_index":1,"type":"PLANNER_RESPONSE","truncated_fields":["tool_calls"]}`
	p3 := NewParser()
	p3.SetTranscriptPath(transcriptPath)
	evs, err := p3.Parse([]byte(compactRec))
	if err != nil {
		t.Fatal(err)
	}
	var started *pb.ToolStarted
	for _, e := range evs {
		if ts := e.GetToolStarted(); ts != nil {
			started = ts
		}
	}
	if started == nil {
		t.Fatal("missing ToolStarted")
	}
	if len(started.Input) > maxToolFieldBytes {
		t.Fatalf("ToolStarted.Input len = %d, want <= %d", len(started.Input), maxToolFieldBytes)
	}
	if started.InputDigest != agent.InputDigest("write_file", nativeArgs) {
		t.Fatalf("InputDigest did not match full untruncated args")
	}
	bigOut := strings.Repeat("a", 32*1024)
	resRec, _ := json.Marshal(map[string]any{"step_index": 2, "type": "GENERIC", "content": bigOut})
	evs2, err := p3.Parse(resRec)
	if err != nil {
		t.Fatal(err)
	}
	var tc *pb.ToolCall
	for _, e := range evs2 {
		if c := e.GetToolCall(); c != nil {
			tc = c
		}
	}
	if tc == nil || len(tc.Output) > maxToolFieldBytes || !tc.OutputTruncated {
		t.Fatalf("plan ToolCall.Output not truncated: len=%d truncated=%v", len(tc.GetOutput()), tc.GetOutputTruncated())
	}
}

func TestExtractPlanContentAndDescribeToolPreserveLiteralQuotes(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{
		"Content":     `"literal quoted plan"`,
		"CommandLine": `"echo hi"`,
	})
	if got := extractPlanContent(raw); got != `"literal quoted plan"` {
		t.Fatalf("extractPlanContent double-unquoted: %q", got)
	}
	if got := describeTool("run_command", raw).title; got != `"echo hi"` {
		t.Fatalf("describeTool double-unquoted: %q", got)
	}
}

func TestApplySettingsClearsEffortOnModelSwitchWithoutEffort(t *testing.T) {
	cur := &pb.TurnContext{Model: "gemini-4-hydrogen", Effort: "high"}
	next := applySettings(cur, &pb.SettingsChanged{Model: "gemini-pro-orchestrator"})
	if next.Model != "gemini-pro-orchestrator" || next.Effort != "" {
		t.Fatalf("applySettings left stale effort: %+v", next)
	}
}

func TestUsageLogScansPastOversizedLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cli.log")
	oversized := strings.Repeat("x", maxUsageLogLine+256*1024) + "\n"
	content := oversized + "applyAuthResult: email=tester@example.com\ntriggering interactive OAuth\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if fp := ExtractLogEmailFingerprint(path); fp != EmailFingerprint("tester@example.com") {
		t.Fatalf("ExtractLogEmailFingerprint after >1MiB line = %q, want %q", fp, EmailFingerprint("tester@example.com"))
	}
	if !logIndicatesNotLoggedIn(path) {
		t.Fatal("logIndicatesNotLoggedIn missed marker after >1MiB line")
	}
}
