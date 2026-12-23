package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/codex"
	"github.com/Lewin671/remote-agent/internal/eventlog"
)

const (
	idleScreen  = "\x1b[1m›\x1b[0m \x1b[2mAsk Codex to do anything\x1b[0m\n  GPT-6-Sol medium · /w\n"
	draftScreen = "\x1b[1m›\x1b[0m local draft\n  GPT-6-Sol medium · /w\n"
	trustScreen = "  Trust this folder? Codex can read, edit, and run files here.\n\x1b[1;7m› 1. Trust and continue\n\x1b[0m  2. Quit\n"
)

// fakeTerm stands in for tmux and the PTY host. Writes of pasted text are
// recorded and, like Codex, appended to history.jsonl.
type fakeTerm struct {
	mu        sync.Mutex
	screen    string
	alive     bool
	hostAlive bool
	panePID   int
	writes    []string
	held      bool
	history   string
	ops       []string // hold, release and write, in order
	// failWrites records a write but reports an error, like a lost reply.
	failWrites bool
	// onWrite, if set, lets a test react to keys like Codex would; it runs
	// with the lock held and may change the screen.
	onWrite func(f *fakeTerm, b string)
}

func (f *fakeTerm) Capture() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.screen, nil
}
func (f *fakeTerm) Poll(context.Context) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.screen, f.alive, nil
}
func (f *fakeTerm) CaptureContext(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return f.Capture()
}
func (f *fakeTerm) Alive() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.alive }
func (f *fakeTerm) PanePID() (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.panePID <= 0 {
		return 0, false
	}
	return f.panePID, true
}
func (f *fakeTerm) Kill() error { f.mu.Lock(); defer f.mu.Unlock(); f.alive = false; return nil }
func (f *fakeTerm) HostAlive(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hostAlive, nil
}
func (f *fakeTerm) Control() (control, error) {
	return &fakeControl{f}, nil
}
func (f *fakeTerm) setScreen(s string) { f.mu.Lock(); f.screen = s; f.mu.Unlock() }
func (f *fakeTerm) written() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.writes...)
}

type fakeControl struct{ f *fakeTerm }

func (c *fakeControl) Hold(time.Duration) error {
	c.f.mu.Lock()
	if !c.f.held {
		c.f.ops = append(c.f.ops, "hold")
	}
	c.f.held = true
	c.f.mu.Unlock()
	return nil
}
func (c *fakeControl) Release() error {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	c.f.held = false
	c.f.ops = append(c.f.ops, "release")
	return nil
}
func (c *fakeControl) Close() error { return nil }
func (c *fakeControl) Write(b []byte) error {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	if !c.f.held && bytes.HasPrefix(b, []byte("\x1b[200~")) {
		panic("pasted without holding local input")
	}
	c.f.writes = append(c.f.writes, string(b))
	c.f.ops = append(c.f.ops, "write")
	if c.f.failWrites {
		return errors.New("reply lost")
	}
	if c.f.onWrite != nil {
		c.f.onWrite(c.f, string(b))
	}
	if text, ok := strings.CutPrefix(string(b), "\x1b[200~"); ok {
		text = strings.TrimSuffix(text, "\x1b[201~\r")
		line, _ := json.Marshal(map[string]string{"session_id": "x", "text": text})
		fh, err := os.OpenFile(c.f.history, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			fh.Write(append(line, '\n'))
			fh.Close()
		}
	}
	return nil
}

type harness struct {
	t    *testing.T
	d    *Daemon
	s    *session
	term *fakeTerm
	dir  string
	// hooks counts hook calls started by goHook that have not returned: a
	// settled approval's hook still records its result after the test has
	// seen the card go, and that write must land before the event log is
	// closed or the test's directories are removed.
	hooks sync.WaitGroup
}

// goHook runs s's hook for p in the background, tracked by h.hooks, and
// returns what it printed.
func (h *harness) goHook(p *agent.Hook) <-chan []byte {
	s := h.s
	out := make(chan []byte, 1)
	h.hooks.Go(func() {
		b, _ := s.hook(context.Background(), p)
		out <- b
	})
	return out
}

// retract settles every waiting approval and waits for the hooks that were
// started by goHook to finish recording it. Call it before closing the
// session's log: a hook still writing then fails with "event log is closed"
// and leaves a storage diagnostic behind.
func (h *harness) retract() {
	h.t.Helper()
	h.s.retractApprovals()
	h.waitHooks()
}

func (h *harness) waitHooks() {
	h.t.Helper()
	done := make(chan struct{})
	go func() { h.hooks.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		h.t.Error("a background hook call did not return")
	}
}

func testEchoCodexConfig() map[pb.Agent]AgentConfig {
	return map[pb.Agent]AgentConfig{
		pb.Agent_AGENT_CODEX: {Bin: "/bin/echo", Cmd: "codex"},
	}
}

func newHarness(t *testing.T, cfg Config) *harness {
	t.Helper()
	dir := t.TempDir()
	if cfg.Agents == nil {
		cfg.Agents = map[pb.Agent]AgentConfig{}
	}
	cx := cfg.Agents[pb.Agent_AGENT_CODEX]
	if cx.HistoryPath == "" {
		cx.HistoryPath = filepath.Join(dir, "history.jsonl")
	}
	cfg.Agents[pb.Agent_AGENT_CODEX] = cx
	if cfg.PollInterval == 0 {
		cfg.PollInterval = 10 * time.Millisecond
	}
	if cfg.ScreenInterval == 0 {
		cfg.ScreenInterval = 10 * time.Millisecond
	}
	if cfg.RetryInterval == 0 {
		cfg.RetryInterval = 10 * time.Millisecond
	}
	if cfg.SubmitTimeout == 0 {
		cfg.SubmitTimeout = time.Second
	}
	d := New(t.TempDir(), cfg)
	d.ctx = context.Background()
	term := &fakeTerm{screen: idleScreen, alive: true, history: cx.HistoryPath}
	h := &harness{t: t, d: d, term: term, dir: dir}
	h.open(meta{ID: "0123456789abcdef", Cwd: dir, Tmux: "ra-01234567", CreatedAt: time.Now()})
	// A started session's loops are done before the test's directories
	// are removed: they may still be saving when the test has seen what
	// it waited for. The harness's own session is not always in the
	// daemon's map, and a test can add more (a fork starts its own loops),
	// so both are stopped here.
	t.Cleanup(func() {
		h.d.mu.Lock()
		sessions := make([]*session, 0, len(h.d.sessions)+1)
		for _, s := range h.d.sessions {
			sessions = append(sessions, s)
		}
		h.d.mu.Unlock()
		sessions = append(sessions, h.s)
		h.waitHooks()
		stopped := map[*session]bool{}
		for _, s := range sessions {
			if s == nil || stopped[s] {
				continue
			}
			stopped[s] = true
			if s.stop == nil {
				continue
			}
			s.stop()
			<-s.done
		}
	})
	return h
}

func (h *harness) open(m meta) {
	h.t.Helper()
	log, err := eventlog.Open(filepath.Join(h.dir, "events.jsonl"))
	if err != nil {
		h.t.Fatal(err)
	}
	h.s, err = newSession(h.d, h.dir, m, h.term, log)
	if err != nil {
		_ = log.Close()
		h.t.Fatal(err)
	}
}

func (h *harness) events() []*pb.Event {
	evs, _, err := h.s.log.Since(0)
	if errors.Is(err, eventlog.ErrClosed) {
		log, openErr := eventlog.Open(filepath.Join(h.dir, "events.jsonl"))
		if openErr != nil {
			h.t.Fatal(openErr)
		}
		defer log.Close()
		evs, _, err = log.Since(0)
	}
	if err != nil {
		h.t.Fatal(err)
	}
	return evs
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestSendWaitsForLocalDraftAndPopups(t *testing.T) {
	synctest.Test(t, testSendWaitsForLocalDraftAndPopups)
}

func testSendWaitsForLocalDraftAndPopups(t *testing.T) {
	h := newHarness(t, Config{})
	h.term.setScreen(draftScreen)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.s.start(ctx)

	if _, err := h.s.send("first", "r1"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.s.send("first", "r1"); err != nil { // retry of the same request
		t.Fatal(err)
	}
	if _, err := h.s.send("second", "r2"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if w := h.term.written(); len(w) != 0 {
		t.Fatalf("wrote over a local draft: %q", w)
	}
	h.term.setScreen(trustScreen)
	time.Sleep(100 * time.Millisecond)
	if w := h.term.written(); len(w) != 0 {
		t.Fatalf("wrote into a popup: %q", w)
	}
	eventually(t, "blocked state", func() bool {
		info := h.s.info()
		return info.Status == pb.SessionStatus_SESSION_STATUS_BLOCKED && info.StatusDetail == "trust folder"
	})

	h.term.setScreen(idleScreen)
	eventually(t, "both messages", func() bool { return len(h.term.written()) == 2 })
	w := h.term.written()
	if w[0] != string(codex.PasteBytes("first")) || w[1] != string(codex.PasteBytes("second")) {
		t.Fatalf("writes %q", w)
	}
	// A written message leaves the queue once it is settled.
	eventually(t, "queue drained", func() bool { return h.s.info().QueuedInputs == 0 })
}

func (h *harness) writeRollout(lines ...string) {
	h.t.Helper()
	path := filepath.Join(h.dir, "rollout.jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		h.t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		f.WriteString(l + "\n")
	}
}

func turnContextLine(reviewer string) string {
	return `{"timestamp":"2026-09-29T10:00:00Z","type":"turn_context","payload":{"turn_id":"t1","model":"gpt-6-sol","effort":"high","approvals_reviewer":"` + reviewer + `"}}`
}

func permissionPayload(h *harness) *agent.Hook {
	return &agent.Hook{
		HookEventName:  "PermissionRequest",
		SessionID:      "codex-1",
		TurnID:         "t1",
		TranscriptPath: filepath.Join(h.dir, "rollout.jsonl"),
		ToolName:       "Bash",
		ToolInput:      json.RawMessage(`{"command":"touch ~/x","description":"May I?"}`),
	}
}

func TestPermissionWithAutoReviewAbstains(t *testing.T) {
	h := newHarness(t, Config{ApprovalTimeout: time.Minute})
	h.writeRollout(turnContextLine("auto_review"))
	out, err := h.s.hook(context.Background(), permissionPayload(h))
	if err != nil || out != nil {
		t.Fatalf("hook = %q, %v; want no output", out, err)
	}
	for _, e := range h.events() {
		if e.GetApprovalRequested() != nil {
			t.Fatal("auto_review request was forwarded")
		}
	}
}

func TestPermissionAllowDenyTimeout(t *testing.T) {
	synctest.Test(t, testPermissionAllowDenyTimeout)
}

func testPermissionAllowDenyTimeout(t *testing.T) {
	h := newHarness(t, Config{ApprovalTimeout: 200 * time.Millisecond})
	defer h.s.log.Close()
	h.writeRollout(turnContextLine("user"))

	type result struct {
		out []byte
		err error
	}
	ask := func() (string, chan result) {
		ch := make(chan result, 1)
		go func() {
			out, err := h.s.hook(context.Background(), permissionPayload(h))
			ch <- result{out, err}
		}()
		var id string
		// Wait for the hook to publish and block; real CPU/IO delays do not spend
		// the 200ms virtual deadline used by the timeout branch below.
		synctest.Wait()
		h.s.mu.Lock()
		for k := range h.s.approvals {
			id = k
		}
		h.s.mu.Unlock()
		if id == "" {
			t.Fatal("approval did not enter its waiting state")
		}
		return id, ch
	}

	id, ch := ask()
	if err := h.s.resolve(id, true, ""); err != nil {
		t.Fatal(err)
	}
	if r := <-ch; r.err != nil || !strings.Contains(string(r.out), `"behavior":"allow"`) {
		t.Fatalf("allow: %s %v", r.out, r.err)
	}
	if err := h.s.resolve(id, true, ""); err == nil {
		t.Fatal("resolving twice should fail")
	}

	id, ch = ask()
	h.s.resolve(id, false, "no")
	if r := <-ch; !strings.Contains(string(r.out), `"behavior":"deny","message":"The user denied this request from remote-agent: no"`) {
		t.Fatalf("deny: %s", r.out)
	}

	_, ch = ask()
	if r := <-ch; !strings.Contains(string(r.out), `"behavior":"deny"`) || !strings.Contains(string(r.out), "no answer within") {
		t.Fatalf("timeout: %s", r.out)
	}

	var decisions []pb.ApprovalDecision
	for _, e := range h.events() {
		if r := e.GetApprovalResolved(); r != nil {
			decisions = append(decisions, r.Decision)
		}
		if r := e.GetApprovalRequested(); r != nil && (r.Command != "touch ~/x" || r.Description != "May I?" || r.Deadline == nil) {
			t.Errorf("request event %v", r)
		}
	}
	want := []pb.ApprovalDecision{
		pb.ApprovalDecision_APPROVAL_DECISION_ALLOW,
		pb.ApprovalDecision_APPROVAL_DECISION_DENY,
		pb.ApprovalDecision_APPROVAL_DECISION_TIMEOUT,
	}
	if len(decisions) != 3 || decisions[0] != want[0] || decisions[1] != want[1] || decisions[2] != want[2] {
		t.Fatalf("decisions %v", decisions)
	}
}

// Canceling the hook call (Codex gave up on the hook) records a canceled
// approval rather than leaving it pending.
func TestPermissionCanceled(t *testing.T) {
	h := newHarness(t, Config{ApprovalTimeout: time.Minute})
	h.writeRollout(turnContextLine("user"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.s.hook(ctx, permissionPayload(h)); close(done) }()
	eventually(t, "approval request", func() bool { return h.s.info().PendingApprovals == 1 })
	cancel()
	<-done
	evs := h.events()
	last := evs[len(evs)-1].GetApprovalResolved()
	if last == nil || last.Decision != pb.ApprovalDecision_APPROVAL_DECISION_CANCELED {
		t.Fatalf("last event %v", evs[len(evs)-1])
	}
	if h.s.info().PendingApprovals != 0 {
		t.Fatal("approval still pending")
	}
}

// After a restart, reading resumes after the last consumed rollout line:
// no event is repeated and sequence numbers continue.
func TestRestartContinuesSequence(t *testing.T) {
	h := newHarness(t, Config{})
	h.writeRollout(
		`{"timestamp":"2026-09-29T10:00:00Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`,
		`{"timestamp":"2026-09-29T10:00:01Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"AgentMessage","id":"m1","content":[{"text":"one"}]}}}`,
		`{"timestamp":"2026-09-29T10:00:01Z","type":"response_item","payload":{"type":"message","role":"assistant"}}`,
	)
	h.s.bindRollout("codex-1", filepath.Join(h.dir, "rollout.jsonl"))
	h.s.emit(&pb.Event{Kind: &pb.Event_SessionState{SessionState: &pb.SessionState{Status: pb.SessionStatus_SESSION_STATUS_IDLE}}})
	if n := len(h.events()); n != 3 {
		t.Fatalf("got %d events before restart", n)
	}
	if !h.s.running {
		t.Fatal("turn should be running")
	}
	m := h.s.meta
	h.s.log.Close()

	h.writeRollout(
		`{"timestamp":"2026-09-29T10:00:02Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","duration_ms":2000}}`,
	)
	h.open(m)
	if !h.s.running {
		t.Fatal("running state not rebuilt from the log")
	}
	h.s.readRollout()
	evs := h.events()
	var kinds []string
	for i, e := range evs {
		if e.Seq != uint64(i+1) {
			t.Fatalf("event %d has seq %d", i, e.Seq)
		}
		kinds = append(kinds, string(e.ProtoReflect().WhichOneof(e.ProtoReflect().Descriptor().Oneofs().ByName("kind")).Name()))
	}
	if got := strings.Join(kinds, ","); got != "turn_started,agent_message,session_state,turn_ended" {
		t.Fatalf("events after restart: %s", got)
	}
	if h.s.running {
		t.Fatal("turn should have ended")
	}
}

func TestStaleApprovalsCanceledOnRestart(t *testing.T) {
	h := newHarness(t, Config{})
	h.s.emit(&pb.Event{Kind: &pb.Event_ApprovalRequested{ApprovalRequested: &pb.ApprovalRequested{ApprovalId: "a1"}}})
	h.s.emit(&pb.Event{Kind: &pb.Event_ApprovalRequested{ApprovalRequested: &pb.ApprovalRequested{ApprovalId: "a2"}}})
	h.s.emit(&pb.Event{Kind: &pb.Event_ApprovalResolved{ApprovalResolved: &pb.ApprovalResolved{ApprovalId: "a2"}}})
	m := h.s.meta
	h.s.log.Close()
	h.open(m)
	h.s.cancelStaleApprovals()
	evs := h.events()
	last := evs[len(evs)-1].GetApprovalResolved()
	if len(evs) != 4 || last.ApprovalId != "a1" || last.Decision != pb.ApprovalDecision_APPROVAL_DECISION_CANCELED {
		t.Fatalf("events %v", evs)
	}
}

func TestInterruptOnlyWhileRunning(t *testing.T) {
	h := newHarness(t, Config{})
	if ok, err := h.s.interrupt(); ok || err != nil {
		t.Fatalf("idle interrupt = %v, %v", ok, err)
	}
	h.s.emit(&pb.Event{Kind: &pb.Event_TurnStarted{TurnStarted: &pb.TurnStarted{}}})
	if ok, err := h.s.interrupt(); !ok || err != nil {
		t.Fatalf("running interrupt = %v, %v", ok, err)
	}
	if w := h.term.written(); len(w) != 1 || w[0] != "\x1b" {
		t.Fatalf("writes %q", w)
	}
}

func TestExitMarksSession(t *testing.T) {
	h := newHarness(t, Config{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.s.start(ctx)
	h.term.Kill()
	select {
	case <-h.s.done:
	case <-time.After(3 * time.Second):
		t.Fatal("session loops did not stop")
	}
	if h.s.info().Status != pb.SessionStatus_SESSION_STATUS_EXITED {
		t.Fatal("not marked exited")
	}
	if _, err := h.s.send("x", ""); err == nil {
		t.Fatal("send to exited session should fail")
	}
	m, err := loadMeta(h.dir)
	if err != nil || !m.Exited {
		t.Fatalf("meta not saved: %+v %v", m, err)
	}
}

func TestSessionEnv(t *testing.T) {
	env := sessionEnv(map[string]string{"PATH": "/bin", "TMUX": "x", "TERM": "xterm", "HTTP_PROXY": "a"}, map[string]string{"HTTP_PROXY": "b"})
	if env["PATH"] != "/bin" || env["HTTP_PROXY"] != "b" || env["TMUX"] != "" || env["TERM"] != "" {
		t.Fatalf("env %v", env)
	}
}

func TestInfoSummarizesTheSession(t *testing.T) {
	h := newHarness(t, Config{})
	h.s.emit(
		&pb.Event{Kind: &pb.Event_UserMessage{UserMessage: &pb.UserMessage{Text: "\n  修复登录超时\n详细说明"}}},
		&pb.Event{Kind: &pb.Event_TurnContext{TurnContext: &pb.TurnContext{Model: "m", Effort: "high", ApprovalsReviewer: "auto_review", Sandbox: "workspace-write"}}},
		&pb.Event{Kind: &pb.Event_ToolStarted{ToolStarted: &pb.ToolStarted{Title: "go test ./..."}}},
	)
	started := h.s.info()
	if started.Preview != "go test ./..." || started.PreviewKind != pb.SessionPreviewKind_SESSION_PREVIEW_KIND_TOOL_RUNNING {
		t.Fatalf("tool started preview=%q kind=%v", started.Preview, started.PreviewKind)
	}
	h.s.emit(
		&pb.Event{Kind: &pb.Event_ToolCall{ToolCall: &pb.ToolCall{Title: "go test ./..."}}},
		&pb.Event{Kind: &pb.Event_TokenUsage{TokenUsage: &pb.TokenUsage{LastTotalTokens: 1000, ContextWindow: 10000}}},
		&pb.Event{Kind: &pb.Event_UserMessage{UserMessage: &pb.UserMessage{Text: "second"}}},
	)
	info := h.s.info()
	if info.Title != "修复登录超时" || info.Preview != "go test ./..." || info.PreviewKind != pb.SessionPreviewKind_SESSION_PREVIEW_KIND_TOOL_DONE {
		t.Fatalf("title %q preview %q kind %v", info.Title, info.Preview, info.PreviewKind)
	}
	h.s.emit(&pb.Event{Kind: &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Text: "全部通过"}}})
	msgInfo := h.s.info()
	if msgInfo.Preview != "全部通过" || msgInfo.PreviewKind != pb.SessionPreviewKind_SESSION_PREVIEW_KIND_MESSAGE {
		t.Fatalf("agent message preview=%q kind=%v", msgInfo.Preview, msgInfo.PreviewKind)
	}
	if info.ApprovalsReviewer != "auto_review" || info.Effort != "high" || info.ContextTokens != 1000 || info.ContextWindow != 10000 {
		t.Fatalf("info %v", info)
	}
	if s := summary(strings.Repeat("长", 200), 60); len([]rune(s)) != 60 || !strings.HasSuffix(s, "…") {
		t.Fatalf("summary %q", s)
	}
}

func TestRenameOverridesTheAutomaticTitle(t *testing.T) {
	h := newHarness(t, Config{})
	h.s.emit(&pb.Event{Kind: &pb.Event_UserMessage{UserMessage: &pb.UserMessage{Text: "修复登录超时"}}})
	_, changed, err := h.s.log.Since(0)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.s.rename("  登录超时：\n限流和重试 "); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	default:
		t.Fatal("those uploading the session were not woken")
	}
	if got := h.s.info().Title; got != "登录超时： 限流和重试" {
		t.Fatalf("title %q", got)
	}
	// Later messages leave it, and so does a restart.
	h.s.emit(&pb.Event{Kind: &pb.Event_UserMessage{UserMessage: &pb.UserMessage{Text: "second"}}})
	m, err := loadMeta(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	h.s.log.Close()
	h.open(*m)
	if got := h.s.info().Title; got != "登录超时： 限流和重试" {
		t.Fatalf("title after restart %q", got)
	}

	if err := h.s.rename(strings.Repeat("长", renameMax+1)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("a title too long: %v", err)
	}
	if err := h.s.rename(strings.Repeat("长", renameMax)); err != nil {
		t.Fatal(err)
	}
	if err := h.s.rename(" "); err != nil {
		t.Fatal(err)
	}
	if got := h.s.info().Title; got != "修复登录超时" {
		t.Fatalf("title after clearing %q", got)
	}
}

func TestSummaryDoesNotRetainLargeMessageBody(t *testing.T) {
	text := "short title\n" + strings.Repeat("x", 4<<20)
	got := summary(text, 60)
	if got != "short title" {
		t.Fatalf("summary = %q", got)
	}
	if unsafe.StringData(got) == unsafe.StringData(text) {
		t.Fatal("short summary aliases the full message body")
	}
}

func TestTitleFromFirstClause(t *testing.T) {
	for in, want := range map[string]string{
		"设计稿里面，感觉还是得把项目和会话分开，各种配置跟着项目走":                               "设计稿里面",
		"嗯，帮我修一下登录超时。谢谢":                                              "嗯，帮我修一下登录超时",
		"Fix the login timeout, then release v0.8.0":                  "Fix the login timeout",
		"bump main.go to v0.8.0":                                      "bump main.go to v0.8.0",
		"\n  修复登录超时\n详细说明":                                            "修复登录超时",
		strings.Repeat("长", 50):                                       strings.Repeat("长", 20) + "…",
		"Please review the whole authentication module for bugs":      "Please review the whole authentication m…",
		"[Image #1] [Image #2] [Image #3] [Image #4] [Image #5]帮我处理下": "帮我处理下",
		"[Image #1]\n看下这张图，哪里不对":                                      "看下这张图",
		"/swarm 重构认证模块并补齐测试":                                          "重构认证模块并补齐测试",
		"/swarm   Fix the login timeout, then release v0.8.0":         "Fix the login timeout",
		"[Image #1] /swarm 修复图片上传失败":                                "修复图片上传失败",
		"/swarm":                                                      "/swarm",
		" [Image #1] ": "",
		"":             "",
	} {
		if got := titleFrom(in); got != want {
			t.Errorf("titleFrom(%q) = %q, want %q", in, got, want)
		}
	}
}

// A transcript that grew by more than one batch while nobody read it is
// read to its end in one go.
func TestRolloutBacklogIsReadToTheEnd(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Config{})
	var lines []string
	for i := range 10 {
		lines = append(lines, fmt.Sprintf(`{"timestamp":"2026-09-29T10:00:00Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"AgentMessage","id":"m%d","content":[{"text":"%s"}]}}}`, i, strings.Repeat("x", 1<<20)))
	}
	h.writeRollout(lines...)
	h.s.bindRollout("codex-1", filepath.Join(h.dir, "rollout.jsonl")) // reads once
	n := 0
	for _, e := range h.events() {
		if e.GetAgentMessage() != nil {
			n++
		}
	}
	if n != 10 {
		t.Fatalf("read %d of 10 messages", n)
	}
}
