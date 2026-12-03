package codex

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/tail"
)

// Every started call ends with a ToolCall of the same ID: from the item
// that reports what it did, or from its output when no item does; a wait
// on a yielded exec cell continues that exec (sequences from 0.159.0
// rollouts).
func TestCallsPairByID(t *testing.T) {
	p := NewParser()
	var starts, ends []string
	feed := func(line string) {
		t.Helper()
		evs, err := p.Parse([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evs {
			if s := e.GetToolStarted(); s != nil {
				starts = append(starts, s.CallId)
			}
			if c := e.GetToolCall(); c != nil {
				ends = append(ends, c.CallId+":"+c.Status)
			}
		}
	}
	// An exec with a command item.
	feed(`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c1","input":"tools.exec_command({cmd:\"sleep 20\"})"}}`)
	feed(`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t","item":{"type":"CommandExecution","id":"exec-1","command":["/bin/zsh","-lc","sleep 20"],"status":"completed"}}}`)
	feed(`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":[{"type":"input_text","text":"Script completed"}]}}`)
	// An exec without an item.
	feed(`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c2","input":"tools.exec_command({cmd:\"touch x\"})"}}`)
	feed(`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c2","output":[{"type":"input_text","text":"Script completed\nOutput:\n"}]}}`)
	// An exec that yields, two waits, then fails.
	feed(`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c3","input":"tools.exec_command({cmd:\"touch y\"})"}}`)
	feed(`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c3","output":"Script running with cell ID 6\nWall time 31.0 seconds"}}`)
	feed(`{"type":"response_item","payload":{"type":"function_call","name":"wait","call_id":"w1","arguments":"{\"cell_id\":\"6\",\"yield_time_ms\":20000}"}}`)
	feed(`{"type":"response_item","payload":{"type":"function_call_output","call_id":"w1","output":"Script running with cell ID 6\nWall time 21.0 seconds"}}`)
	feed(`{"type":"response_item","payload":{"type":"function_call","name":"wait","call_id":"w2","arguments":"{\"cell_id\":\"6\",\"yield_time_ms\":20000}"}}`)
	feed(`{"type":"response_item","payload":{"type":"function_call_output","call_id":"w2","output":[{"type":"input_text","text":"Script failed\nWall time 11.1 seconds"}]}}`)
	want := []string{"c1", "c2", "c3"}
	if len(starts) != 3 || starts[0] != want[0] || starts[1] != want[1] || starts[2] != want[2] {
		t.Fatalf("starts %v", starts)
	}
	if len(ends) != 3 || ends[0] != "c1:completed" || ends[1] != "c2:unknown" || ends[2] != "c3:failed" {
		t.Fatalf("ends %v", ends)
	}
}

// An exec cell still running when the turn ends is reported as gone to
// the background.
func TestYieldedExecAtTurnEnd(t *testing.T) {
	p := NewParser()
	p.Parse([]byte(`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c1","input":"tools.exec_command({cmd:\"npm run dev\"})"}}`))
	p.Parse([]byte(`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":"Script running with cell ID 3"}}`))
	evs, _ := p.Parse([]byte(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t"}}`))
	if len(evs) != 2 || evs[0].GetToolCall().GetBackground() != pb.ToolBackground_TOOL_BACKGROUND_STILL_RUNNING || evs[0].GetToolCall().CallId != "c1" {
		t.Fatalf("events %v", evs)
	}
}

// Notifications precede a yielded cell and its eventual result. They must
// neither finish the call nor prevent a wait from continuing the same call.
func TestExecNotificationsDoNotFinishCall(t *testing.T) {
	for _, replay := range []bool{false, true} {
		t.Run(fmt.Sprintf("replay=%v", replay), func(t *testing.T) {
			p := NewParser()
			feed := func(line string) []*pb.Event {
				t.Helper()
				evs, err := p.Parse([]byte(line))
				if err != nil {
					t.Fatal(err)
				}
				return evs
			}
			starts := feed(`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c1","input":"notify(123); await slowTool()"}}`)
			if replay {
				p = NewParser()
				p.Replay(starts[0])
			}
			for _, text := range []string{"123", ""} {
				evs := feed(fmt.Sprintf(`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":%q}}`, text))
				if len(evs) != 0 || p.calls["c1"] == nil {
					t.Fatalf("notification ended call: %v", evs)
				}
			}
			feed(`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":"Script running with cell ID 7"}}`)
			evs := feed(`{"type":"response_item","payload":{"type":"function_call","name":"wait","call_id":"w1","arguments":"{\"cell_id\":\"7\"}"}}`)
			if len(evs) != 0 {
				t.Fatalf("wait became a new call: %v", evs)
			}
			evs = feed(`{"type":"response_item","payload":{"type":"function_call_output","call_id":"w1","output":"progress"}}`)
			if len(evs) != 0 || p.calls["c1"] == nil {
				t.Fatal("wait notification ended call")
			}
			// A later output on the same wait still belongs to the original exec.
			evs = feed(`{"type":"response_item","payload":{"type":"function_call_output","call_id":"w1","output":"Script completed\nOutput:\nDone"}}`)
			if len(evs) != 1 || evs[0].GetToolCall().GetCallId() != "c1" || evs[0].GetToolCall().GetStatus() != "completed" {
				t.Fatalf("completion %v", evs)
			}
		})
	}
}

func TestPlainFunctionResultFinishesCall(t *testing.T) {
	p := NewParser()
	p.Parse([]byte(`{"type":"response_item","payload":{"type":"function_call","name":"sleep","call_id":"c1","arguments":"{}"}}`))
	evs, err := p.Parse([]byte(`{"type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"Slept"}}`))
	if err != nil || len(evs) != 1 || evs[0].GetToolCall().GetCallId() != "c1" {
		t.Fatalf("events %v, err %v", evs, err)
	}
}

// A restart after an exec yielded: the yield itself has no event, and the
// token count after it moved the saved reading position past its record,
// so only the rollout still says which call cell 7 is. The wait that
// follows continues that call, as without a restart (records as 0.159.0
// writes them).
func TestYieldedExecAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	var file []byte
	var logged []*pb.Event
	p := NewParser()
	feed := func(line string) []*pb.Event {
		t.Helper()
		file = append(file, line+"\n"...)
		if err := os.WriteFile(path, file, 0o600); err != nil {
			t.Fatal(err)
		}
		evs, err := p.Parse([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		logged = append(logged, evs...)
		return evs
	}
	restart := func() {
		t.Helper()
		p = NewParser()
		for _, e := range logged {
			p.Replay(e)
		}
		if err := p.Restore(path, int64(len(file))); err != nil {
			t.Fatal(err)
		}
	}
	const usage = `{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":10},"last_token_usage":{"total_tokens":10},"model_context_window":1000}}}`
	feed(`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t0"}}`)
	// An earlier turn's cell with the same number is over with its turn.
	feed(`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c0","input":"tools.exec_command({cmd:\"npm run dev\"})"}}`)
	feed(`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c0","output":"Script running with cell ID 7"}}`)
	feed(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t0"}}`)
	feed(`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`)
	feed(`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c1","input":"tools.exec_command({cmd:\"go test ./...\"})"}}`)
	feed(`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":"Script running with cell ID 7\nWall time 31.0 seconds"}}`)
	if evs := feed(usage); len(evs) != 1 {
		t.Fatalf("token count: %v", evs)
	}
	restart()
	if evs := feed(`{"type":"response_item","payload":{"type":"function_call","name":"wait","call_id":"w1","arguments":"{\"cell_id\":\"7\",\"yield_time_ms\":20000}"}}`); len(evs) != 0 {
		t.Fatalf("wait became a call of its own: %v", evs)
	}
	feed(`{"type":"response_item","payload":{"type":"function_call_output","call_id":"w1","output":"Script running with cell ID 7\nWall time 21.0 seconds"}}`)
	feed(usage)
	// And again, with the wait itself before the restart.
	feed(`{"type":"response_item","payload":{"type":"function_call","name":"wait","call_id":"w2","arguments":"{\"cell_id\":\"7\",\"yield_time_ms\":20000}"}}`)
	feed(usage)
	restart()
	evs := feed(`{"type":"response_item","payload":{"type":"function_call_output","call_id":"w2","output":[{"type":"input_text","text":"Script completed\nWall time 11.1 seconds\nOutput:\n{\"chunk_id\":\"chk1\",\"exit_code\":0,\"original_token_count\":1,\"output\":\"ok\",\"wall_time_seconds\":11.1}"}]}}`)
	if len(evs) != 1 || evs[0].GetToolCall().GetCallId() != "c1" || evs[0].GetToolCall().GetStatus() != "completed" || evs[0].GetToolCall().ExitCode == nil || *evs[0].GetToolCall().ExitCode != 0 {
		t.Fatalf("completion %v", evs)
	}
	if len(p.calls) != 0 || len(p.cells) != 0 || len(p.waits) != 0 {
		t.Fatalf("left over: calls %v, cells %v, waits %v", p.calls, p.cells, p.waits)
	}
	// With no call open there is nothing to read the rollout for.
	restart()
	if err := NewParser().Restore(filepath.Join(t.TempDir(), "none.jsonl"), 100); err != nil {
		t.Fatal(err)
	}
}

// restored is a parser as a restarted daemon builds it: the events parsed
// from lines replayed, then the rollout read again up to its end.
func restored(t *testing.T, path string, lines []string) *Parser {
	t.Helper()
	var file []byte
	var logged []*pb.Event
	p := NewParser()
	for _, l := range lines {
		file = append(file, l+"\n"...)
		evs, err := p.Parse([]byte(l))
		if err != nil {
			t.Fatal(err)
		}
		logged = append(logged, evs...)
	}
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	p = NewParser()
	for _, e := range logged {
		p.Replay(e)
	}
	if err := p.Restore(path, int64(len(file))); err != nil {
		t.Fatal(err)
	}
	return p
}

// The rollout is read in batches of bounded size. An exec that yielded
// further in than the first batch is still found after a restart.
func TestYieldedExecBeyondTheFirstBatchAfterRestart(t *testing.T) {
	lines := []string{`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`}
	filler := `{"type":"session_meta","payload":"` + strings.Repeat("x", 1<<20) + `"}`
	for size := 0; size <= tail.MaxBatch; size += len(filler) {
		lines = append(lines, filler)
	}
	lines = append(lines,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c1","input":"tools.exec_command({cmd:\"go test ./...\"})"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":"Script running with cell ID 7\nWall time 31.0 seconds"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":10},"last_token_usage":{"total_tokens":10},"model_context_window":1000}}}`,
	)
	p := restored(t, filepath.Join(t.TempDir(), "rollout.jsonl"), lines)
	evs, err := p.Parse([]byte(`{"type":"response_item","payload":{"type":"function_call","name":"wait","call_id":"w1","arguments":"{\"cell_id\":\"7\",\"yield_time_ms\":20000}"}}`))
	if err != nil || len(evs) != 0 {
		t.Fatalf("wait became a call of its own: %v, err %v", evs, err)
	}
	evs, _ = p.Parse([]byte(`{"type":"response_item","payload":{"type":"function_call_output","call_id":"w1","output":[{"type":"input_text","text":"Script completed\nWall time 11.1 seconds\nOutput:\n{\"chunk_id\":\"chk1\",\"exit_code\":0,\"original_token_count\":1,\"output\":\"ok\",\"wall_time_seconds\":11.1}"}]}}`))
	if len(evs) != 1 || evs[0].GetToolCall().GetCallId() != "c1" || evs[0].GetToolCall().GetStatus() != "completed" || evs[0].GetToolCall().ExitCode == nil || *evs[0].GetToolCall().ExitCode != 0 {
		t.Fatalf("completion %v", evs)
	}
}

// Two execs yielded and a wait went back to the first. The wait has no
// event, so after a restart only the rollout says which call runs now:
// what completes inside the wait belongs to the first exec, not to the
// one started last.
func TestWaitTargetAfterRestart(t *testing.T) {
	p := restored(t, filepath.Join(t.TempDir(), "rollout.jsonl"), []string{
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c1","input":"tools.exec_command({cmd:\"go test ./...\"})"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":"Script running with cell ID 6"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c2","input":"tools.exec_command({cmd:\"npm run dev\"})"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c2","output":"Script running with cell ID 7"}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"wait","call_id":"w1","arguments":"{\"cell_id\":\"6\",\"yield_time_ms\":20000}"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":10},"last_token_usage":{"total_tokens":10},"model_context_window":1000}}}`,
	})
	evs, err := p.Parse([]byte(`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"CommandExecution","id":"exec-1","command":["/bin/zsh","-lc","go test ./..."],"status":"completed"}}}`))
	if err != nil || len(evs) != 1 || evs[0].GetToolCall().GetCallId() != "c1" {
		t.Fatalf("item inside the wait: %v, err %v", evs, err)
	}
}

// The call that ran last had ended before the restart: nothing runs now,
// and an item completed afterwards is not given that call's ID.
func TestNoCurrentCallAfterRestart(t *testing.T) {
	p := restored(t, filepath.Join(t.TempDir(), "rollout.jsonl"), []string{
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c1","input":"tools.exec_command({cmd:\"npm run dev\"})"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":"Script running with cell ID 6"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c2","input":"tools.exec_command({cmd:\"touch x\"})"}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c2","output":[{"type":"input_text","text":"Script completed\nOutput:\n"}]}}`,
	})
	evs, err := p.Parse([]byte(`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"CommandExecution","id":"exec-9","command":["/bin/zsh","-lc","ls"],"status":"completed"}}}`))
	if err != nil || len(evs) != 1 || evs[0].GetToolCall().GetCallId() != "exec-9" {
		t.Fatalf("item with no call running: %v, err %v", evs, err)
	}
}

func int32Ptr(v int32) *int32 { return &v }

// Table-driven coverage for Codex command exit codes, failure status, timed-out
// background sessions, and unknown outcomes across 0.142 direct exec_command
// and 0.166 JS exec / CommandExecution formats.
func TestCommandOutcomeParsing(t *testing.T) {
	cases := []struct {
		name       string
		lines      []string
		wantKind   pb.ToolKind
		wantStatus string
		wantExit   *int32
		wantBG     pb.ToolBackground
		wantBGID   string
		wantDurMs  int64
	}{
		{
			name: "CommandExecution completed exit 0",
			lines: []string{
				`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"CommandExecution","id":"exec-1","command":["/bin/zsh","-lc","true"],"status":"completed","exit_code":0,"duration":{"secs":1,"nanos":250000000}}}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "completed", wantExit: int32Ptr(0), wantDurMs: 1250,
		},
		{
			name: "CommandExecution failed exit 2",
			lines: []string{
				`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"CommandExecution","id":"exec-2","command":["/bin/zsh","-lc","exit 2"],"status":"failed","exit_code":2}}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "failed", wantExit: int32Ptr(2),
		},
		{
			name: "CommandExecution declined without exit code",
			lines: []string{
				`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"CommandExecution","id":"exec-3","command":["/bin/zsh","-lc","rm -rf x"],"status":"declined"}}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "failed",
		},
		{
			name: "CommandExecution in_progress without exit code is unknown",
			lines: []string{
				`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"CommandExecution","id":"exec-4","command":["/bin/zsh","-lc","sleep 10"],"process_id":"9999","source":"unified_exec_startup","status":"in_progress"}}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "unknown",
		},
		{
			name: "CommandExecution contradictory completed status with non-zero exit_code fails",
			lines: []string{
				`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"CommandExecution","id":"exec-5","command":["/bin/zsh","-lc","false"],"status":"completed","exit_code":1}}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "failed", wantExit: int32Ptr(1),
		},
		{
			name: "exec JSON output single exit 0",
			lines: []string{
				`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c1","input":"await tools.write_stdin({session_id:42,chars:\"\"})"}}`,
				`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":[{"type":"input_text","text":"Script completed\nWall time 0.5 seconds\nOutput:\n{\"chunk_id\":\"a1\",\"exit_code\":0,\"original_token_count\":5,\"output\":\"ok\",\"wall_time_seconds\":0.4}"}]}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "completed", wantExit: int32Ptr(0), wantDurMs: 500,
		},
		{
			name: "exec JSON output non-zero exit fails with exit code",
			lines: []string{
				`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c2","input":"await tools.write_stdin({session_id:42,chars:\"\"})"}}`,
				`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c2","output":[{"type":"input_text","text":"Script completed\nWall time 0.8 seconds\nOutput:\n{\"chunk_id\":\"a2\",\"exit_code\":1,\"original_token_count\":5,\"output\":\"fail\",\"wall_time_seconds\":0.7}"}]}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "failed", wantExit: int32Ptr(1), wantDurMs: 800,
		},
		{
			name: "exec JSONL Promise.allSettled wrapper with failure",
			lines: []string{
				`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c3","input":"await tools.exec_command({cmd:\"check\"})"}}`,
				`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c3","output":[{"type":"input_text","text":"Script completed\nWall time 1.2 seconds\nOutput:\n{\"status\":\"fulfilled\",\"value\":{\"chunk_id\":\"b1\",\"exit_code\":0,\"original_token_count\":1,\"output\":\"\",\"wall_time_seconds\":0.2}}\n{\"i\":1,\"result\":{\"status\":\"fulfilled\",\"value\":{\"chunk_id\":\"b2\",\"exit_code\":127,\"original_token_count\":2,\"output\":\"not found\",\"wall_time_seconds\":0.3}}}"}]}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "failed", wantExit: int32Ptr(127), wantDurMs: 1200,
		},
		{
			name: "exec JSON output yielded session_id marks timed-out background",
			lines: []string{
				`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c4","input":"await tools.exec_command({cmd:\"long-cmd\"})"}}`,
				`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c4","output":[{"type":"input_text","text":"Script completed\nWall time 1.0 seconds\nOutput:\n{\"chunk_id\":\"c1\",\"original_token_count\":4,\"output\":\"...\",\"session_id\":4201,\"wall_time_seconds\":1.0}"}]}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "running", wantBG: pb.ToolBackground_TOOL_BACKGROUND_TIMED_OUT, wantBGID: "4201", wantDurMs: 1000,
		},
		{
			name: "exec JSONL failure takes precedence over sibling yielded session_id",
			lines: []string{
				`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c5","input":"await tools.exec_command({cmd:\"a\"}); await tools.write_stdin({session_id:7})"}}`,
				`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c5","output":[{"type":"input_text","text":"Script completed\nWall time 2.0 seconds\nOutput:\n{\"chunk_id\":\"d1\",\"original_token_count\":1,\"output\":\"\",\"session_id\":7,\"wall_time_seconds\":1.0}\n{\"chunk_id\":\"d2\",\"exit_code\":2,\"original_token_count\":1,\"output\":\"err\",\"wall_time_seconds\":0.5}"}]}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "failed", wantExit: int32Ptr(2), wantDurMs: 2000,
		},
		{
			name: "exec JSON object with both exit_code and session_id uses exit_code",
			lines: []string{
				`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c6","input":"await tools.write_stdin({session_id:7})"}}`,
				`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c6","output":[{"type":"input_text","text":"Script completed\nWall time 0.3 seconds\nOutput:\n{\"chunk_id\":\"d3\",\"exit_code\":0,\"original_token_count\":1,\"output\":\"done\",\"session_id\":7,\"wall_time_seconds\":0.3}"}]}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "completed", wantExit: int32Ptr(0), wantDurMs: 300,
		},
		{
			name: "exec command plain text without exit_code is unknown",
			lines: []string{
				`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c7","input":"const r = await tools.exec_command({cmd:\"echo hi\"}); console.log(r.output)"}}`,
				`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c7","output":[{"type":"input_text","text":"Script completed\nWall time 0.2 seconds\nOutput:\nhi"}]}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "unknown", wantDurMs: 200,
		},
		{
			name: "exec command arbitrary stdout JSON without chunk_id and wall_time_seconds stays unknown",
			lines: []string{
				`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c8","input":"await tools.exec_command({cmd:\"echo fake\"})"}}`,
				`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c8","output":[{"type":"input_text","text":"Script completed\nOutput:\n{\"exit_code\":0}"}]}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "unknown",
		},
		{
			name: "exec Script failed with exit_code 0 stays failed without exit code",
			lines: []string{
				`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c9","input":"await tools.exec_command({cmd:\"ok\"}); throw new Error(\"boom\")"}}`,
				`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c9","output":[{"type":"input_text","text":"Script failed\nWall time 0.4 seconds\nOutput:\n{\"chunk_id\":\"e1\",\"exit_code\":0,\"original_token_count\":1,\"output\":\"ok\",\"wall_time_seconds\":0.1}\nScript error: boom"}]}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "failed", wantDurMs: 400,
		},
		{
			name: "exec non-command script completes without exit code",
			lines: []string{
				`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c10","input":"tools.list()"}}`,
				`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c10","output":[{"type":"input_text","text":"Script completed\nWall time 0.1 seconds\nOutput:\n[{\"name\":\"demo\"}]"}]}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_OTHER, wantStatus: "completed", wantDurMs: 100,
		},
		{
			name: "direct function_call exec_command exit 0 (0.142 format)",
			lines: []string{
				`{"type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"f1","arguments":"{\"cmd\":\"echo ok\"}"}}`,
				`{"type":"response_item","payload":{"type":"function_call_output","call_id":"f1","output":"Chunk ID: a1b2\nWall time: 0.1500 seconds\nProcess exited with code 0\nOriginal token count: 3\nOutput:\nok\n"}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "completed", wantExit: int32Ptr(0), wantDurMs: 150,
		},
		{
			name: "direct function_call exec_command non-zero exit (0.142 format)",
			lines: []string{
				`{"type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"f2","arguments":"{\"cmd\":\"exit 7\"}"}}`,
				`{"type":"response_item","payload":{"type":"function_call_output","call_id":"f2","output":"Chunk ID: a1b3\nWall time: 0.2000 seconds\nProcess exited with code 7\nOriginal token count: 3\nOutput:\nerr\n"}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "failed", wantExit: int32Ptr(7), wantDurMs: 200,
		},
		{
			name: "direct function_call exec_command running session (0.142 format)",
			lines: []string{
				`{"type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"f3","arguments":"{\"cmd\":\"sleep 30\"}"}}`,
				`{"type":"response_item","payload":{"type":"function_call_output","call_id":"f3","output":"Chunk ID: a1b4\nWall time: 1.0000 seconds\nProcess running with session ID 8899\nOriginal token count: 2\nOutput:\n"}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "running", wantBG: pb.ToolBackground_TOOL_BACKGROUND_TIMED_OUT, wantBGID: "8899", wantDurMs: 1000,
		},
		{
			name: "direct function_call exec_command spoofed exit line inside Output body stays unknown",
			lines: []string{
				`{"type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"f4","arguments":"{\"cmd\":\"echo spoof\"}"}}`,
				`{"type":"response_item","payload":{"type":"function_call_output","call_id":"f4","output":"Chunk ID: a1b5\nOutput:\nProcess exited with code 0\n"}}`,
			},
			wantKind: pb.ToolKind_TOOL_KIND_COMMAND, wantStatus: "unknown",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewParser()
			var got *pb.ToolCall
			for _, line := range tc.lines {
				evs, err := p.Parse([]byte(line))
				if err != nil {
					t.Fatalf("parse %s: %v", line, err)
				}
				for _, e := range evs {
					if c := e.GetToolCall(); c != nil {
						got = c
					}
				}
			}
			if got == nil {
				t.Fatal("expected ToolCall event")
			}
			if got.Kind != tc.wantKind {
				t.Errorf("Kind = %v, want %v", got.Kind, tc.wantKind)
			}
			if got.Status != tc.wantStatus {
				t.Errorf("Status = %q, want %q", got.Status, tc.wantStatus)
			}
			if tc.wantExit == nil {
				if got.ExitCode != nil {
					t.Errorf("ExitCode = %d, want nil", *got.ExitCode)
				}
			} else if got.ExitCode == nil || *got.ExitCode != *tc.wantExit {
				t.Errorf("ExitCode = %v, want %d", got.ExitCode, *tc.wantExit)
			}
			if got.Background != tc.wantBG {
				t.Errorf("Background = %v, want %v", got.Background, tc.wantBG)
			}
			if got.BackgroundId != tc.wantBGID {
				t.Errorf("BackgroundId = %q, want %q", got.BackgroundId, tc.wantBGID)
			}
			if tc.wantDurMs != 0 && got.DurationMs != tc.wantDurMs {
				t.Errorf("DurationMs = %d, want %d", got.DurationMs, tc.wantDurMs)
			}
		})
	}
}

func TestReplayPreservesCommandCallUnknownFallback(t *testing.T) {
	p := NewParser()
	starts, err := p.Parse([]byte(`{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c1","input":"tools.exec_command({cmd:\"false\"})"}}`))
	if err != nil || len(starts) != 1 || starts[0].GetToolStarted().GetKind() != pb.ToolKind_TOOL_KIND_COMMAND {
		t.Fatalf("start: %v %v", starts, err)
	}
	replayed := NewParser()
	replayed.Replay(starts[0])
	evs, err := replayed.Parse([]byte(`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":[{"type":"input_text","text":"Script completed\nOutput:\n"}]}}`))
	if err != nil || len(evs) != 1 {
		t.Fatalf("output: %v %v", evs, err)
	}
	tc := evs[0].GetToolCall()
	if tc == nil || tc.Kind != pb.ToolKind_TOOL_KIND_COMMAND || tc.Status != "unknown" || tc.ExitCode != nil {
		t.Fatalf("replayed fallback = %v, want COMMAND unknown without exit_code", tc)
	}
}
