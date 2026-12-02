package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/eventlog"
	"github.com/Lewin671/remote-agent/internal/tmux"
)

type countingRestoreAdapter struct {
	agent.Adapter
	restoreCalls *atomic.Int64
	replayCalls  *atomic.Int64
}

func (a *countingRestoreAdapter) NewParser() agent.Parser {
	return &countingRestoreParser{
		Parser:       a.Adapter.NewParser(),
		restoreCalls: a.restoreCalls,
		replayCalls:  a.replayCalls,
	}
}

type countingRestoreParser struct {
	agent.Parser
	restoreCalls *atomic.Int64
	replayCalls  *atomic.Int64
}

func (p *countingRestoreParser) Restore(path string, end int64) error {
	p.restoreCalls.Add(1)
	return p.Parser.Restore(path, end)
}

func (p *countingRestoreParser) Replay(e *pb.Event) {
	p.replayCalls.Add(1)
	p.Parser.Replay(e)
}

func TestSinglePassOpenSessionRestoresLateInputPastMatchedHistory(t *testing.T) {
	h := newHarness(t, Config{})
	defer h.s.log.Close()

	dir := t.TempDir()
	logPath := filepath.Join(dir, "events.jsonl")
	l, err := eventlog.Open(logPath)
	if err != nil {
		t.Fatal(err)
	}
	events := []*pb.Event{
		{Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: "queued", Status: pb.InputStatus_INPUT_STATUS_QUEUED, Stage: pb.InputStage_INPUT_STAGE_WAITING, Text: "still queued"}}},
		{Origin: &pb.Origin{DeviceId: "phone"}, Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: "late", Status: pb.InputStatus_INPUT_STATUS_QUEUED, Stage: pb.InputStage_INPUT_STAGE_WAITING, Text: "late message"}}},
		{Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: "late", Status: pb.InputStatus_INPUT_STATUS_QUEUED, Stage: pb.InputStage_INPUT_STAGE_SUBMITTING}}},
		{Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: "late", Status: pb.InputStatus_INPUT_STATUS_UNCONFIRMED}}},
	}
	for i := range 500 {
		id := fmt.Sprintf("matched-%04d", i)
		events = append(events,
			&pb.Event{Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: id, Status: pb.InputStatus_INPUT_STATUS_QUEUED, Stage: pb.InputStage_INPUT_STAGE_WAITING, Text: "already recorded"}}},
			&pb.Event{Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: id, Status: pb.InputStatus_INPUT_STATUS_QUEUED, Stage: pb.InputStage_INPUT_STAGE_SUBMITTING}}},
			&pb.Event{Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: id, Status: pb.InputStatus_INPUT_STATUS_SUBMITTED}}},
			&pb.Event{Kind: &pb.Event_UserMessage{UserMessage: &pb.UserMessage{RequestId: id, Text: "already recorded"}}},
		)
	}
	if err := l.Append("sess-1", events, "", 0); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	q := &queueState{Queue: []input{{RequestID: "queued", Text: "still queued"}}}
	if err := q.save(dir); err != nil {
		t.Fatal(err)
	}

	s, err := openSession(h.d, dir, meta{ID: "sess-1", Cwd: dir, Tmux: "ra-sess1", CreatedAt: time.Now()}, h.term)
	if err != nil {
		t.Fatalf("openSession failed: %v", err)
	}
	defer s.log.Close()

	if len(s.recent) != 1 || s.recent[0].RequestID != "late" || s.recent[0].Text != "late message" || s.recent[0].Origin.DeviceID != "phone" {
		t.Fatalf("single-pass openSession lost late input: %+v", s.recent)
	}
	if !s.unproven["late"] {
		t.Fatal("single-pass openSession lost unproven late input mark")
	}
	if len(s.queue.Queue) != 1 || s.queue.Queue[0].RequestID != "queued" {
		t.Fatalf("unexpected queue after single-pass openSession: %+v", s.queue.Queue)
	}
}

func TestRestoreSkipsParserRestoreForExitedSessionsAndRestoresLazilyOnResume(t *testing.T) {
	d := New(t.TempDir(), Config{})
	var restoreCalls, replayCalls atomic.Int64
	baseAdapter := d.agents[pb.Agent_AGENT_CODEX]
	d.agents[pb.Agent_AGENT_CODEX] = &countingRestoreAdapter{
		Adapter:      baseAdapter,
		restoreCalls: &restoreCalls,
		replayCalls:  &replayCalls,
	}

	sid := "0123456789abcdef"
	sdir := d.sessionDir(sid)
	if err := os.MkdirAll(sdir, 0o700); err != nil {
		t.Fatal(err)
	}
	rolloutPath := filepath.Join(sdir, "rollout.jsonl")
	line1 := taskStarted + "\n"
	if err := os.WriteFile(rolloutPath, []byte(line1), 0o600); err != nil {
		t.Fatal(err)
	}

	l, err := eventlog.Open(filepath.Join(sdir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Append(sid, []*pb.Event{
		{Kind: &pb.Event_TurnStarted{TurnStarted: &pb.TurnStarted{}}},
		{Kind: &pb.Event_TurnEnded{TurnEnded: &pb.TurnEnded{Outcome: pb.TurnOutcome_TURN_OUTCOME_COMPLETED}}},
		{Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{Status: pb.SessionStatus_SESSION_STATUS_EXITED, Detail: "exited"}}},
	}, rolloutPath, int64(len(line1))); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	m := meta{
		ID:          sid,
		Agent:       pb.Agent_AGENT_CODEX,
		Cwd:         sdir,
		Tmux:        "ra-01234567",
		RolloutPath: rolloutPath,
		CreatedAt:   time.Now(),
		Exited:      true,
	}
	if err := m.save(sdir); err != nil {
		t.Fatal(err)
	}

	if err := d.restoreWithSessionList(func() ([]tmux.SessionInfo, error) { return nil, nil }); err != nil {
		t.Fatalf("restoreWithSessionList failed: %v", err)
	}
	s := d.sessions[sid]
	if s == nil {
		t.Fatal("exited session was not registered")
	}
	defer s.log.Close()

	if got := restoreCalls.Load(); got != 0 {
		t.Fatalf("restore called parser.Restore %d times for exited session, want 0", got)
	}
	if got := replayCalls.Load(); got != 0 {
		t.Fatalf("restore called parser.Replay %d times for exited session, want 0", got)
	}
	if !s.parserRestoreDeferred {
		t.Fatal("expected parserRestoreDeferred=true for exited session")
	}

	// Simulate resume restoring the deferred parser lazily.
	s.restoreDeferredParser()
	if got := restoreCalls.Load(); got != 1 {
		t.Fatalf("expected 1 parser.Restore call on lazy resume restore, got %d", got)
	}
	if got := replayCalls.Load(); got == 0 {
		t.Fatal("expected parser.Replay calls on lazy resume restore")
	}
	if s.parserRestoreDeferred {
		t.Fatal("expected parserRestoreDeferred=false after restoreDeferredParser")
	}

	// Subsequent rollout lines must parse cleanly after lazy restore.
	f, err := os.OpenFile(rolloutPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(groupMessage(1) + "\n"); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if !s.readRollout() {
		t.Fatal("readRollout failed after lazy restore")
	}
	if s.preview != "✓ message 1" && s.preview != "message 1" {
		t.Fatalf("unexpected preview after reading new rollout line: %q", s.preview)
	}
}
