package antigravity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestSwarmPromptSlashParsingAndSubmitted(t *testing.T) {
	a := New("agy", t.TempDir())
	p := NewParser()
	p.SetConversation("conv-swarm")

	// 1. /swarm <task> USER_INPUT starts a turn and preserves "/swarm <task>" text.
	evs, err := p.Parse([]byte(`{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-21T10:00:00Z","content":"<USER_REQUEST>\n/swarm fix auth tests and add coverage\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\n/swarm is a [Slash Command]:\n</ADDITIONAL_METADATA>"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 || evs[0].GetTurnStarted() == nil || evs[1].GetUserMessage() == nil {
		t.Fatalf("expected TurnStarted + UserMessage, got %+v", evs)
	}
	if got := evs[1].GetUserMessage().Text; got != "/swarm fix auth tests and add coverage" {
		t.Fatalf("UserMessage.Text = %q, want /swarm prompt", got)
	}

	// 2. Other prompt-bearing slash skills with "is a [Slash Command]:" also start turns.
	evs, err = p.Parse([]byte(`{"step_index":1,"type":"USER_INPUT","created_at":"2026-12-21T10:00:05Z","content":"<USER_REQUEST>\n/boost investigate slow test\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\n/boost is a [Slash Command]:\n</ADDITIONAL_METADATA>"}`))
	if err != nil {
		t.Fatal(err)
	}
	var gotBoost string
	for _, e := range evs {
		if u := e.GetUserMessage(); u != nil {
			gotBoost = u.Text
		}
	}
	if gotBoost != "/boost investigate slow test" {
		t.Fatalf("expected /boost user message, got %q", gotBoost)
	}

	// 3. Control-only /compact without [Slash Command] metadata is still ignored.
	evs, err = p.Parse([]byte(`{"step_index":2,"type":"USER_INPUT","created_at":"2026-12-21T10:00:10Z","content":"<USER_REQUEST>\n/compact\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-12-21T10:00:10Z.\n</ADDITIONAL_METADATA>"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 0 {
		t.Fatalf("expected /compact USER_INPUT to be ignored, got %+v", evs)
	}

	// 4. Submitted() accepts /swarm prompts whether type is omitted or slash_command,
	//    and rejects UI-only /swarm board and /mcp.
	match := func(want string) func(string) bool {
		return func(got string) bool { return got == want }
	}
	if !a.Submitted([]byte(`{"display":"/swarm fix tests","conversationId":"conv-1"}`), match("fix tests"), "conv-1") {
		t.Fatal("Submitted rejected /swarm without type")
	}
	if !a.Submitted([]byte(`{"display":"/swarm fix tests","conversationId":"conv-1","type":"slash_command"}`), match("fix tests"), "conv-1") {
		t.Fatal("Submitted rejected /swarm with slash_command type")
	}
	if a.Submitted([]byte(`{"display":"/swarm board","conversationId":"conv-1","type":"slash_command"}`), match("/swarm board"), "conv-1") {
		t.Fatal("Submitted accepted TUI-only /swarm board")
	}
	if a.Submitted([]byte(`{"display":"/swarm board --channel ops","conversationId":"conv-1","type":"slash_command"}`), match("/swarm board --channel ops"), "conv-1") {
		t.Fatal("Submitted accepted TUI-only /swarm board --channel")
	}
	if a.Submitted([]byte(`{"display":"/mcp","conversationId":"conv-1","type":"slash_command"}`), match("/mcp"), "conv-1") {
		t.Fatal("Submitted accepted TUI-only /mcp")
	}
}

func TestDescribeSwarmTools(t *testing.T) {
	cases := []struct {
		name string
		args string
		want string
	}{
		{"swarm", `{"action":"title","title":"Auth test cleanup"}`, "Swarm: Auth test cleanup"},
		{"swarm", `{"action":"add","name":"worker-a","brief":"fix tests"}`, "Swarm add @worker-a"},
		{"swarm", `{"action":"add","name":"worker","n":3,"model":"gemini-4-hydrogen"}`, "Swarm add @worker ×3 (gemini-4-hydrogen)"},
		{"swarm", `{"action":"add","name":"shard","tasks":["a.go","b.go"]}`, "Swarm add @shard ×2"},
		{"swarm", `{"action":"kill","name":"worker-a"}`, "Swarm kill @worker-a"},
		{"swarm", `{"action":"model","name":"worker-a","model":"gemini-4-neon"}`, "Swarm model @worker-a → gemini-4-neon"},
		{"swarm", `{"action":"model","name":"all","model":"gemini-4-hydrogen"}`, "Swarm model all → gemini-4-hydrogen"},
		{"swarm", `{"action":"status"}`, "Swarm status"},
		{"swarm", `{"action":"models"}`, "Swarm models"},
		{"swarm", `{"action":"channel","op":"create","channel":"review"}`, "Swarm channel create #review"},
		{"post_message", `{"text":"@worker-a please start\nsecond line"}`, "Swarm post: @worker-a please start"},
		{"post_message", `{"channel":"review","text":"LGTM"}`, "Swarm post #review: LGTM"},
		{"read_board", `{"since":4}`, "Swarm board (#4+)"},
		{"read_board", `{"channel":"review","since":2}`, "Swarm board #review (#2+)"},
		{"swarm_wait", `{}`, "Swarm wait"},
		{"swarm_wait", `{"mentions_only":false}`, "Swarm wait (any post)"},
	}
	for _, tc := range cases {
		got := describeTool(tc.name, json.RawMessage(tc.args)).title
		if got != tc.want {
			t.Errorf("describeTool(%s, %s) = %q, want %q", tc.name, tc.args, got, tc.want)
		}
	}
}

func TestSwarmWaitBackgroundAndIdleCompletion(t *testing.T) {
	dir := t.TempDir()
	trPath := filepath.Join(dir, "brain", "conv-1", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(trPath), 0o700); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-21T10:00:00Z","content":"<USER_REQUEST>\n/swarm run workers\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\n/swarm is a [Slash Command]:\n</ADDITIONAL_METADATA>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-21T10:00:01Z","tool_calls":[{"name":"swarm","args":{"action":"add","name":"w1","brief":"work"}},{"name":"swarm_wait","args":{}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"2026-12-21T10:00:02Z","content":"Added w1"}`,
		`{"step_index":3,"type":"GENERIC","status":"DONE","created_at":"2026-12-21T10:00:03Z","content":"Parked"}`,
	}
	content := ""
	for _, l := range lines {
		content += l + "\n"
	}
	if err := os.WriteFile(trPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	p := NewParser()
	p.SetTranscriptPath(trPath)
	if err := p.CaptureAttachSnapshot(trPath); err != nil {
		t.Fatal(err)
	}
	var addBG, waitBG pb.ToolBackground
	for _, l := range lines {
		evs, err := p.Parse([]byte(l))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evs {
			if tc := e.GetToolCall(); tc != nil {
				if tc.ItemType == "swarm" {
					addBG = tc.Background
				}
				if tc.ItemType == "swarm_wait" {
					waitBG = tc.Background
				}
			}
		}
	}
	if addBG != pb.ToolBackground_TOOL_BACKGROUND_TIMED_OUT {
		t.Fatalf("swarm add background = %v, want TIMED_OUT", addBG)
	}
	if waitBG != pb.ToolBackground_TOOL_BACKGROUND_TIMED_OUT {
		t.Fatalf("swarm_wait background = %v, want TIMED_OUT", waitBG)
	}
	// Offline missed Stop after swarm_wait should be recoverable via IdleCompletion.
	idleEv := p.IdleCompletion()
	if idleEv == nil || idleEv.GetTurnEnded() == nil || idleEv.GetTurnEnded().Outcome != pb.TurnOutcome_TURN_OUTCOME_COMPLETED {
		t.Fatalf("IdleCompletion() = %+v, want TurnEnded COMPLETED", idleEv)
	}

	// Failed swarm_wait must NOT trigger IdleCompletion.
	pErr := NewParser()
	pErr.SetTranscriptPath(trPath)
	if err := pErr.CaptureAttachSnapshot(trPath); err != nil {
		t.Fatal(err)
	}
	errLines := []string{
		lines[0],
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-21T10:00:01Z","tool_calls":[{"name":"swarm_wait","args":{}}]}`,
		`{"step_index":2,"type":"GENERIC","status":"ERROR","created_at":"2026-12-21T10:00:02Z","content":"unread posts"}`,
	}
	for _, l := range errLines {
		if _, err := pErr.Parse([]byte(l)); err != nil {
			t.Fatal(err)
		}
	}
	if idleEv := pErr.IdleCompletion(); idleEv != nil {
		t.Fatalf("failed swarm_wait unexpectedly produced IdleCompletion: %+v", idleEv)
	}
}

func TestStopHookSwarmFullyIdleOverride(t *testing.T) {
	home := t.TempDir()
	coord := "coord-conv"
	worker := "worker-conv"
	swarmDir := filepath.Join(home, "brain", coord, ".system_generated", "swarm")
	workerLogs := filepath.Join(home, "brain", worker, ".system_generated", "logs")
	if err := os.MkdirAll(swarmDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workerLogs, 0o700); err != nil {
		t.Fatal(err)
	}
	members := `{"title":"Demo","members":{"coordinator":{"conversation_id":"coord-conv","role":"coordinator"},"w1":{"conversation_id":"worker-conv","role":"worker","wake_mode":"working"}}}`
	if err := os.WriteFile(filepath.Join(swarmDir, "members.json"), []byte(members), 0o600); err != nil {
		t.Fatal(err)
	}
	a := New("agy", home)

	// 1. TERMINAL_STEP_TYPE (swarm_wait) always forces FullyIdle=false even if raw payload says true.
	h, err := a.DecodeHook([]byte(`{"hook_event_name":"Stop","conversationId":"coord-conv","terminationReason":"TERMINAL_STEP_TYPE","fullyIdle":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if h.FullyIdle == nil || *h.FullyIdle {
		t.Fatalf("TERMINAL_STEP_TYPE Stop FullyIdle = %v, want false", h.FullyIdle)
	}

	// 2. NO_TOOL_CALL while worker has no transcript yet (wake_mode=working) forces FullyIdle=false.
	h, err = a.DecodeHook([]byte(`{"hook_event_name":"Stop","conversationId":"coord-conv","terminationReason":"NO_TOOL_CALL","fullyIdle":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if h.FullyIdle == nil || *h.FullyIdle {
		t.Fatalf("NO_TOOL_CALL with working worker FullyIdle = %v, want false", h.FullyIdle)
	}

	// 3. Worker mid-turn (tool call without result) keeps FullyIdle=false.
	workerTr := filepath.Join(workerLogs, "transcript.jsonl")
	if err := os.WriteFile(workerTr, []byte(`{"step_index":0,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command"}]}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err = a.DecodeHook([]byte(`{"hook_event_name":"Stop","conversationId":"coord-conv","terminationReason":"NO_TOOL_CALL","fullyIdle":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if h.FullyIdle == nil || *h.FullyIdle {
		t.Fatalf("NO_TOOL_CALL with mid-turn worker FullyIdle = %v, want false", h.FullyIdle)
	}

	// 4. Once worker parks on swarm_wait DONE, NO_TOOL_CALL allows FullyIdle=true.
	doneTr := `{"step_index":0,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"post_message"},{"name":"swarm_wait"}]}` + "\n" +
		`{"step_index":1,"type":"GENERIC","status":"DONE","content":"posted"}` + "\n" +
		`{"step_index":2,"type":"GENERIC","status":"DONE","content":"parked"}` + "\n"
	if err := os.WriteFile(workerTr, []byte(doneTr), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err = a.DecodeHook([]byte(`{"hook_event_name":"Stop","conversationId":"coord-conv","terminationReason":"NO_TOOL_CALL","fullyIdle":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if h.FullyIdle == nil || !*h.FullyIdle {
		t.Fatalf("NO_TOOL_CALL with parked worker FullyIdle = %v, want true", h.FullyIdle)
	}
}

func TestSwarmBoardScreenDetection(t *testing.T) {
	a := New("", "")
	board := "🐝 Swarm(Auth refactor)  [follow: on] · 5 total\n" +
		"────────────────────────────────────────────────────\n" +
		"Roster                     │ Posts\n" +
		"🐝 coordinator (waiting)   │ #1 coordinator -> @w1\n" +
		"────────────────────────────────────────────────────\n" +
		"j/k prev/next post · f follow · esc back\n"
	s := a.Analyze(board)
	if s.Popup != "swarm board" || s.ComposerReady {
		t.Fatalf("active /swarm board: %+v, want Popup='swarm board'", s)
	}

	emptyBoard := "No swarm in this conversation. Start one with /swarm <task>\n\nesc back\n"
	s = a.Analyze(emptyBoard)
	if s.Popup != "swarm board" || s.ComposerReady {
		t.Fatalf("empty /swarm board: %+v, want Popup='swarm board'", s)
	}

	// Normal chat mentioning /swarm board above an idle composer must NOT trigger popup.
	normal := "Run /swarm board (default shortcut alt+s) to open the live board.\n" +
		"Swarm(Auth refactor) [follow: on]\n" +
		"────────────────────\n> \n────────────────────\n? for shortcuts\n"
	s = a.Analyze(normal)
	if !s.ComposerReady || s.Popup != "" {
		t.Fatalf("chat mentioning swarm board falsely triggered popup: %+v", s)
	}
}

func TestSwarmNormalizeInput(t *testing.T) {
	a := New("agy", t.TempDir())
	cases := []struct {
		in, want string
	}{
		{"/swarm build feature X", "build feature X"},
		{"/swarm   build feature X", "build feature X"},
		{"/swarm\nline1\nline2", "line1\nline2"},
		{"/swarm", "/swarm"},
		{"/swarm board", "/swarm board"},
		{"/swarm board extra", "/swarm board extra"},
		{"/plan write design", "write design"},
		{"plain message", "plain message"},
	}
	for _, tc := range cases {
		if got := a.NormalizeInput(tc.in); got != tc.want {
			t.Errorf("NormalizeInput(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	msg := &pb.UserMessage{Text: "/swarm build feature X"}
	if got := a.MessageInputText(msg); got != "build feature X" {
		t.Fatalf("MessageInputText(%q) = %q, want %q", msg.Text, got, "build feature X")
	}
}

func TestSwarmStopHookSymlinkEscapeAndLargeTail(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	a := New("agy", home)

	// 1. Symlinked members.json outside brain/ must be rejected (returns false).
	outsideMembers := filepath.Join(outside, "members.json")
	if err := os.WriteFile(outsideMembers, []byte(`{"members":{"worker-1":{"conversation_id":"w-1","role":"worker","killed":false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	swarmDir := filepath.Join(home, "brain", "coord-sym", ".system_generated", "swarm")
	if err := os.MkdirAll(swarmDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideMembers, filepath.Join(swarmDir, "members.json")); err != nil {
		t.Fatal(err)
	}
	if a.hasWorkingSwarmMember("coord-sym") {
		t.Fatal("hasWorkingSwarmMember followed symlinked members.json outside brain/")
	}

	// 2. Worker transcript with >64 KiB GENERIC tool output before swarm_wait DONE
	//    must expand its tail window and detect that the worker turn has ended.
	coordDir := filepath.Join(home, "brain", "coord-large", ".system_generated", "swarm")
	workerLogDir := filepath.Join(home, "brain", "worker-large", ".system_generated", "logs")
	if err := os.MkdirAll(coordDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workerLogDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(coordDir, "members.json"), []byte(`{"members":{"coordinator":{"conversation_id":"coord-large","role":"coordinator"},"worker-1":{"conversation_id":"worker-large","role":"worker","wake_mode":"mentions","killed":false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bigBlob := strings.Repeat("x", 96*1024)
	workerTranscript := "{\"step_index\":1,\"type\":\"PLANNER_RESPONSE\",\"tool_calls\":[{\"name\":\"read_file\"},{\"name\":\"swarm_wait\"}]}\n" +
		"{\"step_index\":2,\"type\":\"GENERIC\",\"status\":\"DONE\",\"content\":\"" + bigBlob + "\"}\n" +
		"{\"step_index\":3,\"type\":\"GENERIC\",\"status\":\"DONE\",\"content\":\"waiting\"}\n"
	if err := os.WriteFile(filepath.Join(workerLogDir, "transcript.jsonl"), []byte(workerTranscript), 0o600); err != nil {
		t.Fatal(err)
	}
	if a.hasWorkingSwarmMember("coord-large") {
		t.Fatal("hasWorkingSwarmMember misclassified ended worker with >64KiB GENERIC output as running")
	}
}
