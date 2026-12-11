package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/antigravity"
)

func TestAgyRepeatedPendingCallsDoNotCreateCards(t *testing.T) {
	h := agyHarness(t)
	for _, id := range []string{"conv/step_2", "conv/step_3"} {
		_ = h.s.emit(&pb.Event{Kind: &pb.Event_ToolStarted{ToolStarted: &pb.ToolStarted{CallId: id, ItemType: "run_command", Input: `{"CommandLine":"echo hello_perm_test"}`}}})
	}
	step := int64(2)
	_, err := h.s.hook(context.Background(), &agent.Hook{SessionID: "conv", HookEventName: "PreToolUse", StepIndex: &step, ToolUseID: "conv/step_2", ToolName: "run_command", ToolInput: []byte(`{"CommandLine":"echo hello_perm_test"}`)})
	if err != nil {
		t.Fatal(err)
	}
	h.term.setScreen(agyScreen(t, "permission-prompt.txt"))
	h.s.checkScreen()
	h.s.checkScreen()
	if len(h.s.approvals) != 0 || len(h.term.written()) != 0 {
		t.Fatal("ambiguous native call became actionable")
	}
}
func TestAgyRewrittenArgsWithdrawNativeActions(t *testing.T) {
	h := agyHarness(t)
	_ = h.s.emit(&pb.Event{Kind: &pb.Event_ToolStarted{ToolStarted: &pb.ToolStarted{CallId: "conv/step_2", ItemType: "run_command", Input: `{"CommandLine":"echo hello_perm_test","toolSummary":"original"}`}}})
	step := int64(2)
	_, _ = h.s.hook(context.Background(), &agent.Hook{SessionID: "conv", HookEventName: "PreToolUse", StepIndex: &step, ToolUseID: "conv/step_2", ToolName: "run_command", ToolInput: []byte(`{"CommandLine":"echo hello_perm_test","toolSummary":"rewritten"}`)})
	h.term.setScreen(agyScreen(t, "permission-prompt.txt"))
	h.s.checkScreen()
	h.s.checkScreen()
	if len(h.s.approvals) != 0 {
		t.Fatal("full-argument mismatch ignored")
	}
}
func TestAgyLateIdenticalToolResultDoesNotRetractAnotherIdentity(t *testing.T) {
	h := agyHarness(t)
	card := nativeCard(t, h)
	a := card.GetApprovalRequested()
	h.s.retractFor(&pb.ToolCall{CallId: "conv/step_1", ItemType: a.ToolName, InputDigest: a.InputDigest})
	h.s.mu.Lock()
	_, ok := h.s.approvals[a.ApprovalId]
	h.s.mu.Unlock()
	if !ok {
		t.Fatal("another step's result retracted this card")
	}
}
func TestAgyResumeMismatchPausesQueuedInput(t *testing.T) {
	h := agyHarness(t)
	_, err := h.s.send("must not reach a different conversation", "identity-test")
	if err != nil {
		t.Fatal(err)
	}
	h.s.identityPending, h.s.identityResume = true, true
	if h.s.observeConversation(context.Background(), "wrong", "", time.Now()) {
		t.Fatal("resume silently accepted a fresh conversation")
	}
	if !h.s.identityFailed || h.s.meta.CodexSessionID != "conv" || !h.s.queue.Queue[0].Paused || len(h.term.written()) > 0 {
		t.Fatal("mismatched resume did not fence input")
	}
}
func TestAgyReconnectBlocksLocalConversationChange(t *testing.T) {
	h := agyHarness(t)
	agyHome := t.TempDir()
	a := antigravity.New("/bin/true", agyHome)
	h.d.agents[a.Kind()] = a
	h.s.ag = a
	h.s.parser = a.NewParser()
	path := filepath.Join(agyHome, "brain", "new-conversation", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h.s.identityPending, h.s.identityResume = true, false
	if h.s.observeConversation(context.Background(), "new-conversation", path, time.Now()) {
		t.Fatal("reconnect accepted a different conversation")
	}
	if h.s.meta.CodexSessionID != "conv" || !h.s.identityFailed {
		t.Fatal("original conversation was not fenced")
	}
	found := false
	for _, e := range h.events() {
		if e.GetSessionState().GetStatus() == pb.SessionStatus_SESSION_STATUS_BLOCKED {
			found = true
		}
	}
	if !found {
		t.Fatal("conversation change not recorded in chat")
	}
	// A late Stop from the old native conversation must never rebind it.
	_, _ = h.s.hook(context.Background(), &agent.Hook{SessionID: "conv", HookEventName: "Stop", TerminationReason: "ERROR"})
	if h.s.meta.CodexSessionID != "conv" {
		t.Fatal("late old hook rebound the session")
	}
}
func TestAgyResumeIdentityProofUnblocksWithoutResending(t *testing.T) {
	h := agyHarness(t)
	h.s.identityPending, h.s.identityResume = true, true
	if !h.s.observeConversation(context.Background(), "conv", "", time.Now()) || h.s.identityPending {
		t.Fatal("matching identity did not unblock")
	}
	if len(h.term.written()) > 0 {
		t.Fatal("observing identity dispatched input itself")
	}
}
func TestAgyPendingNativeEvidenceSurvivesRestart(t *testing.T) {
	h := agyHarness(t)
	_ = h.s.emit(&pb.Event{Kind: &pb.Event_ToolStarted{ToolStarted: &pb.ToolStarted{CallId: "conv/step_2", ItemType: "run_command", Input: `{"CommandLine":"echo hello_perm_test"}`}}})
	h.s.rememberNative(&agent.Hook{SessionID: "conv", ToolUseID: "conv/step_2", ToolName: "run_command", ToolInput: []byte(`{"CommandLine":"echo hello_perm_test"}`)})
	m := h.s.meta
	_ = h.s.log.Close()
	h.open(m)
	h.s.identityPending = false
	h.s.mu.Lock()
	candidates := h.s.nativeCandidatesLocked()
	h.s.mu.Unlock()
	if len(candidates) != 1 || candidates[0].Uncertain {
		t.Fatal("complete persisted native evidence lost")
	}
	_ = os.Remove(h.s.nativeRequestPath())
	_ = h.s.log.Close()
	h.open(m)
	h.s.identityPending = false
	h.s.mu.Lock()
	candidates = h.s.nativeCandidatesLocked()
	h.s.mu.Unlock()
	if len(candidates) != 1 || !candidates[0].Uncertain {
		t.Fatal("request reconstructed without report-only hook evidence")
	}
}
func TestQuotaProvidersRemainIndependentOnFingerprintCollision(t *testing.T) {
	h := agyHarness(t)
	now := time.Now()
	for _, kind := range []pb.Agent{pb.Agent_AGENT_CLAUDE, pb.Agent_AGENT_ANTIGRAVITY} {
		h.d.quota.record("source", &pb.AgentQuota{Agent: kind, Account: "same-fingerprint", State: pb.QuotaState_QUOTA_STATE_OK, Windows: []*pb.QuotaWindow{{Name: "window"}}}, now, true)
	}
	if len(h.d.quota.store) != 2 {
		t.Fatal("providers merged on account fingerprint")
	}
	h.d.quota.record("source", &pb.AgentQuota{Agent: pb.Agent_AGENT_ANTIGRAVITY, Account: "changed-account", State: pb.QuotaState_QUOTA_STATE_OK}, now.Add(time.Minute), true)
	if len(h.d.quota.store) != 2 {
		t.Fatal("agy account change deleted Claude's quota")
	}
}

func TestAgyOlderIdentityObservationCannotRebindAfterNewer(t *testing.T) {
	h := agyHarness(t)
	now := time.Now()
	if !h.s.observeConversation(context.Background(), "conv", "", now) {
		t.Fatal("initial identity")
	}
	if h.s.observeConversation(context.Background(), "old-snapshot", "", now.Add(-time.Second)) {
		t.Fatal("older observation accepted")
	}
	if h.s.meta.CodexSessionID != "conv" {
		t.Fatal("identity moved backwards")
	}
}
func TestAgyCLIGeneratedPlanInputKeepsScheduledProvenance(t *testing.T) {
	h := agyHarness(t)
	h.s.scheduledTask, h.s.scheduledRun = "task", "run"
	e := &pb.Event{Origin: originSystem, Kind: &pb.Event_UserMessage{UserMessage: &pb.UserMessage{Text: "[Approved] plan.md"}}}
	consume := h.s.annotate([]*pb.Event{e})
	if err := h.s.emit(e); err != nil {
		t.Fatal(err)
	}
	consume()
	if h.s.scheduledTask != "task" || h.s.scheduledRun != "run" {
		t.Fatal("generated native label took over scheduled provenance")
	}
}

func TestAgySubmissionEvidenceKeepsItsOriginalConversation(t *testing.T) {
	h := agyHarness(t)
	e := &pb.Event{TurnId: "conv/step_1", Kind: &pb.Event_UserMessage{UserMessage: &pb.UserMessage{Text: "identical"}}}
	if err := h.s.emit(e); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id   string
		want bool
	}{{"conv", true}, {"other", false}, {"", false}} {
		if got := h.s.loggedUserMessage(input{Text: "identical", CLIConversation: tc.id}); got != tc.want {
			t.Fatalf("conversation %q confirmed=%v", tc.id, got)
		}
	}
}
func TestAgyConsumptionDoesNotRaceTerminalResolution(t *testing.T) {
	t.Parallel()
	h := agyHarness(t)
	// This tests delivery/retraction ordering, not expiry. The shared harness's
	// 200 ms deadline can expire while a loaded runner persists the card.
	h.d.cfg.ApprovalTimeout = time.Minute
	card := nativeCard(t, h)
	req := card.GetApprovalRequested()
	h.term.mu.Lock()
	h.term.onWrite = func(f *fakeTerm, b string) {
		if b == "1" {
			call := &pb.ToolCall{CallId: "conv/step_2", ItemType: req.ToolName, InputDigest: req.InputDigest}
			h.hooks.Go(func() {
				_ = h.s.emit(&pb.Event{Kind: &pb.Event_ToolCall{ToolCall: call}})
				h.s.retractFor(call)
				f.setScreen(agyScreen(t, "idle-empty-box.txt"))
			})
		}
	}
	h.term.mu.Unlock()
	if err := h.s.resolve(req.ApprovalId, true, ""); err != nil {
		t.Fatal(err)
	}
	resolutions := 0
	for _, e := range h.events() {
		if a := e.GetApprovalResolved(); a != nil && a.ApprovalId == req.ApprovalId {
			resolutions++
			if a.Decision != pb.ApprovalDecision_APPROVAL_DECISION_ALLOW {
				t.Fatal("own key delivery reported as terminal response")
			}
		}
	}
	if resolutions != 1 {
		t.Fatalf("approval has %d outcomes", resolutions)
	}
}

func TestAgyStableIdleRecoversMissedStop(t *testing.T) {
	h := agyHarness(t)
	p := h.s.parser.(interface {
		SetConversation(string)
		Parse([]byte) ([]*pb.Event, error)
	})
	p.SetConversation("conv")
	for _, line := range []string{`{"step_index":0,"type":"USER_INPUT","content":"<USER_REQUEST>hello</USER_REQUEST>"}`, `{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","content":"reply","created_at":"2000-01-01T00:00:00Z"}`} {
		evs, err := p.Parse([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		if err := h.s.emit(evs...); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := filepath.Join(t.TempDir(), "transcript.jsonl")
	_ = os.WriteFile(snapshot, []byte("{}\n{}\n"), 0600)
	if err := h.s.parser.(agent.AttachSnapshotSource).CaptureAttachSnapshot(snapshot); err != nil {
		t.Fatal(err)
	}
	h.s.statusLineAt = time.Now()
	h.s.statusLineIdle = true
	busy := agyScreen(t, "busy-spinner.txt")
	h.term.setScreen(busy)
	h.s.idleCompleteSince = time.Now().Add(-2 * time.Second)
	h.s.settleIdleCompletion(busy)
	if !h.s.isRunning() {
		t.Fatal("busy screen inferred completion")
	}
	idle := agyScreen(t, "idle-empty-box.txt")
	h.term.setScreen(idle)
	h.s.settleIdleCompletion(idle)
	if !h.s.isRunning() {
		t.Fatal("one idle frame ended the turn")
	}
	h.s.idleCompleteSince = time.Now().Add(-2 * time.Second)
	h.s.settleIdleCompletion(idle)
	if h.s.isRunning() {
		t.Fatal("stable idle did not recover the missing Stop")
	}
}

func TestAgyQuotaCanRecoverWithinSameResetWindow(t *testing.T) {
	h := agyHarness(t)
	now := time.Now()
	used := 100.0
	h.d.quota.record("source", &pb.AgentQuota{Agent: pb.Agent_AGENT_ANTIGRAVITY, Account: "account", Windows: []*pb.QuotaWindow{{Name: "gemini-5h", UsedPercent: &used, ResetsAtMs: 2000000}}}, now, false)
	recovered := 99.8
	h.d.quota.record("source", &pb.AgentQuota{Agent: pb.Agent_AGENT_ANTIGRAVITY, Account: "account", Windows: []*pb.QuotaWindow{{Name: "gemini-5h", UsedPercent: &recovered, ResetsAtMs: 2000000}}}, now.Add(time.Second), false)
	var q *pb.AgentQuota
	for _, entry := range h.d.quota.store {
		q = entry
	}
	if q.Windows[0].GetUsedPercent() != 99.8 {
		t.Fatal("credit recovery discarded as decreasing usage")
	}
	older := 100.0
	h.d.quota.record("source", &pb.AgentQuota{Agent: pb.Agent_AGENT_ANTIGRAVITY, Account: "account", Windows: []*pb.QuotaWindow{{Name: "gemini-5h", UsedPercent: &older, ResetsAtMs: 1000000}}}, now.Add(2*time.Second), false)
	for _, entry := range h.d.quota.store {
		q = entry
	}
	if q.Windows[0].GetUsedPercent() != 99.8 {
		t.Fatal("an old reset cycle replaced the new record")
	}
}

func TestAgyUnconfirmedFreshResumeBecomesVisibleFailure(t *testing.T) {
	h := agyHarness(t)
	h.s.identityPending, h.s.identityResume = true, true
	now := time.Now()
	report := &agent.StatusLine{IdleKnown: true}
	h.s.observeEmptyIdentity(context.Background(), report, now)
	h.s.observeEmptyIdentity(context.Background(), report, now.Add(16*time.Second))
	if !h.s.identityFailed || h.s.nativeIdentityReady() {
		t.Fatal("missing resume proof stayed dispatchable")
	}
}
