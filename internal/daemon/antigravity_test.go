package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/antigravity"
)

// agyHarness uses a long approval timeout: these tests run in parallel and a
// short real-time timeout expired cards under load before they were resolved.
// Tests that exercise expiry pass their own timeout to agyHarnessWithTimeout.
func agyHarness(t *testing.T) *harness { return agyHarnessWithTimeout(t, time.Minute) }

func agyHarnessWithTimeout(t *testing.T, timeout time.Duration) *harness {
	h := newHarness(t, Config{ApprovalTimeout: timeout})
	a := antigravity.New("/bin/true", t.TempDir())
	h.d.agents[a.Kind()] = a
	h.s.ag = a
	h.s.parser = a.NewParser()
	h.s.meta.Agent = a.Kind()
	h.s.meta.CodexSessionID = "conv"
	h.s.meta.NoFullAccess = true
	h.d.sessions[h.s.meta.ID] = h.s
	t.Cleanup(func() { h.s.retractApprovals() })
	return h
}
func agyScreen(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "antigravity", "testdata", "screen", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
func nativeCard(t *testing.T, h *harness) *pb.Event {
	t.Helper()
	_ = h.s.emit(&pb.Event{Kind: &pb.Event_ToolStarted{ToolStarted: &pb.ToolStarted{CallId: "conv/step_2", ItemType: "run_command", Input: `{"CommandLine":"echo hello_perm_test"}`}}})
	step := int64(2)
	_, err := h.s.hook(context.Background(), &agent.Hook{HookEventName: "PreToolUse", SessionID: "conv", StepIndex: &step, ToolName: "run_command", ToolUseID: "conv/step_2", ToolInput: []byte(`{"CommandLine":"echo hello_perm_test"}`)})
	if err != nil {
		t.Fatal(err)
	}
	h.term.setScreen(agyScreen(t, "permission-prompt.txt"))
	h.s.checkScreen()
	h.s.checkScreen()
	for _, e := range h.events() {
		if e.GetApprovalRequested() != nil {
			return e
		}
	}
	t.Fatal("native card missing")
	return nil
}
func TestAgyNativeApprovalIsMatchedAndDeliveredSynchronously(t *testing.T) {
	t.Parallel()
	h := agyHarness(t)
	card := nativeCard(t, h)
	h.term.mu.Lock()
	h.term.onWrite = func(f *fakeTerm, b string) {
		if b == "1" {
			f.screen = agyScreen(t, "idle-empty-box.txt")
		}
	}
	h.term.mu.Unlock()
	if err := h.s.resolve(card.GetApprovalRequested().ApprovalId, true, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(h.term.written(), ""), "1") {
		t.Fatal("RPC returned without delivery")
	}
	h.s.checkScreen()
	h.s.checkScreen()
	count := 0
	for _, e := range h.events() {
		if e.GetApprovalRequested() != nil {
			count++
		}
	}
	if count != 1 {
		t.Fatal("duplicate card after native answer")
	}
}
func TestAgyNativeApprovalDoesNotAnswerChangedScreen(t *testing.T) {
	h := agyHarness(t)
	card := nativeCard(t, h)
	h.term.setScreen(strings.ReplaceAll(agyScreen(t, "permission-prompt.txt"), "echo hello_perm_test", "echo changed"))
	if err := h.s.resolve(card.GetApprovalRequested().ApprovalId, true, ""); !errors.Is(err, agent.ErrNotAnswering) {
		t.Fatalf("changed prompt: %v", err)
	}
	if len(h.term.written()) != 0 {
		t.Fatal("sent keys to changed native prompt")
	}
}
func TestAgyNativeApprovalTimeoutDenies(t *testing.T) {
	t.Parallel()
	h := agyHarnessWithTimeout(t, 200*time.Millisecond)
	h.term.onWrite = func(f *fakeTerm, b string) {
		if b == "4" {
			f.screen = agyScreen(t, "idle-empty-box.txt")
		}
	}
	_ = nativeCard(t, h)
	eventually(t, "native timeout denial", func() bool {
		for _, e := range h.events() {
			if e.GetApprovalResolved().GetDecision() == pb.ApprovalDecision_APPROVAL_DECISION_TIMEOUT {
				return true
			}
		}
		return false
	})
	if !strings.Contains(strings.Join(h.term.written(), ""), "4") {
		t.Fatal("timeout did not deny in native terminal")
	}
}
func TestAgyNativeToolResultRetractsCard(t *testing.T) {
	h := agyHarness(t)
	card := nativeCard(t, h)
	req := card.GetApprovalRequested()
	h.s.retractFor(&pb.ToolCall{CallId: "conv/step_2", ItemType: req.ToolName, InputDigest: req.InputDigest})
	eventually(t, "terminal resolution", func() bool {
		for _, e := range h.events() {
			if e.GetApprovalResolved().GetDecision() == pb.ApprovalDecision_APPROVAL_DECISION_TERMINAL {
				return true
			}
		}
		return false
	})
	if len(h.term.written()) > 0 {
		t.Fatal("terminal-completed call received keys")
	}
}
func TestAgyLockedModeAndUnsupportedActions(t *testing.T) {
	h := agyHarness(t)
	if err := h.s.setModel("gemini-3.8-flash", "low"); !errors.Is(err, agent.ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := h.d.fork(h.s.meta.ID, originLocal); !errors.Is(err, agent.ErrUnsupported) {
		t.Fatal(err)
	}
	h.s.context = &pb.TurnContext{ApprovalPolicy: "always-proceed", PermissionMode: "default"}
	h.s.meta.NoFullAccess = false
	h.s.statusLineAt = time.Now()
	info := h.s.info()
	if !info.ModeLocked || info.FullAccessUnavailable || info.Mode != pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS {
		t.Fatal(info)
	}
	h.s.meta.NoFullAccess = true
	h.s.context = &pb.TurnContext{ApprovalPolicy: "request-review", PermissionMode: "default"}
	info = h.s.info()
	if info.ModeLocked || !info.FullAccessUnavailable {
		t.Fatal(info)
	}
}
func TestAgyStopHookClosesRunningTurn(t *testing.T) {
	h := agyHarness(t)
	if err := h.s.emit(&pb.Event{TurnId: "step_0", Kind: &pb.Event_TurnStarted{TurnStarted: &pb.TurnStarted{}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.s.hook(context.Background(), &agent.Hook{HookEventName: "Stop", SessionID: "conv", TerminationReason: "ERROR"}); err != nil {
		t.Fatal(err)
	}
	if h.s.isRunning() {
		t.Fatal("Stop hook left turn running")
	}
	ends := 0
	for _, e := range h.events() {
		if e.GetTurnEnded() != nil {
			ends++
			if e.TurnId != "step_0" {
				t.Fatal("Stop has no active turn ID")
			}
		}
	}
	_, _ = h.s.hook(context.Background(), &agent.Hook{HookEventName: "Stop", SessionID: "conv", TerminationReason: "ERROR"})
	count := 0
	for _, e := range h.events() {
		if e.GetTurnEnded() != nil {
			count++
		}
	}
	if ends != 1 || count != 1 {
		t.Fatal("Stop duplicate or missing")
	}
}

func TestAgyImagesRecognizedBeforeSubmittingText(t *testing.T) {
	t.Parallel()
	h := agyHarness(t)
	h.s.status = pb.SessionStatus_SESSION_STATUS_IDLE
	h.term.setScreen(agyScreen(t, "image-cleared-1.5.0.txt"))
	imgs := imagesFor(t, h.dir, "one.png", "two.png")
	n := 0
	h.term.onWrite = func(f *fakeTerm, b string) {
		if strings.HasSuffix(b, "\x1b[201~") {
			n++
			f.screen = strings.Replace(agyScreen(t, "image-terminal.txt"), "1 media attached", fmt.Sprintf("%d media attached", n), 1)
		}
	}
	if _, err := h.s.enqueue("describe both", "images", imgs, originLocal); err != nil {
		t.Fatal(err)
	}
	result, err := h.s.inject(h.s.queue.Queue[0])
	if err != nil || result != written {
		t.Fatalf("inject: %v %v", result, err)
	}
	writes := h.term.written()
	if len(writes) != 3 || !strings.HasSuffix(writes[2], "describe both\x1b[201~\r") {
		t.Fatalf("images/text order: %q", writes)
	}
}

func TestAgyImagesRecognizedInPhoneWidthTerminal(t *testing.T) {
	t.Parallel()
	for _, rows := range [][]string{
		{"▸ 📎 1 media attached (file, 103 B, image/png)", "▸ 📎 2 media attached  (ctrl+o to expand)"},
		{"▸ 📎 1 media attached (file, 1", "▸ 📎 2 media attached  (ctrl+o"},
	} {
		t.Run(rows[0], func(t *testing.T) {
			h := agyHarness(t)
			h.s.status = pb.SessionStatus_SESSION_STATUS_IDLE
			h.term.setScreen(agyScreen(t, "image-cleared-1.5.0.txt"))
			imgs := imagesFor(t, h.dir, "one.png", "two.png")
			n := 0
			h.term.onWrite = func(f *fakeTerm, b string) {
				if strings.HasSuffix(b, "\x1b[201~") {
					f.screen = strings.Replace(agyScreen(t, "image-terminal.txt"), "▸ 📎 1 media attached (file, 663 B, image/jpeg)  (ctrl+o to expand)", rows[n], 1)
					n++
				}
			}
			if _, err := h.s.enqueue("describe both", "phone-images", imgs, originLocal); err != nil {
				t.Fatal(err)
			}
			result, err := h.s.inject(h.s.queue.Queue[0])
			if err != nil || result != written {
				t.Fatalf("inject: %v %v", result, err)
			}
			writes := h.term.written()
			if n != 2 || len(writes) != 3 || !strings.HasSuffix(writes[2], "describe both\x1b[201~\r") {
				t.Fatalf("images/text order: %q", writes)
			}
		})
	}
}

func TestAgyImageCleanupVerifiesMediaDisappears(t *testing.T) {
	for _, disappears := range []bool{true, false} {
		t.Run(fmt.Sprint(disappears), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := agyHarness(t)
				h.term.setScreen(agyScreen(t, "image-terminal.txt"))
				h.term.onWrite = func(f *fakeTerm, b string) {
					if b == "\x05\x15\x1b" && disappears {
						f.screen = agyScreen(t, "image-cleared-1.5.0.txt")
					}
				}
				c, err := h.term.Control()
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				l, err := holdLease(c, injectBase)
				if err != nil {
					t.Fatal(err)
				}
				defer l.end()
				in := input{Images: imagesFor(t, h.dir, "one.png")}
				if got := h.s.clearPasted(c, l, in, []int32{1}, "", false, false); got != disappears {
					t.Fatalf("cleanup=%v want %v", got, disappears)
				}
			})
		})
	}
}

func TestAgyExistingMediaAndMenusBlockInjection(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"image-terminal.txt", "mcp-terminal.txt"} {
		t.Run(name, func(t *testing.T) {
			h := agyHarness(t)
			h.s.status = pb.SessionStatus_SESSION_STATUS_IDLE
			h.term.setScreen(agyScreen(t, name))
			if _, err := h.s.enqueue("do not send", "blocked", nil, originLocal); err != nil {
				t.Fatal(err)
			}
			result, err := h.s.inject(h.s.queue.Queue[0])
			if err != nil || result != notWritten || len(h.term.written()) != 0 {
				t.Fatalf("foreign input changed: %v %v", result, err)
			}
		})
	}
}

func TestAgyPlanIsActionableOnlyAfterForegroundTurnEnds(t *testing.T) {
	h := agyHarness(t)
	text := []byte("# Plan\nDo one thing.")
	path := filepath.Join(h.dir, "implementation_plan.md")
	if err := os.WriteFile(path, text, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(text)
	h.s.planFacts = &agent.PlanFacts{Path: path, Root: h.dir, Revision: hex.EncodeToString(sum[:]), Decisions: map[string]string{"implementation_plan.md": "new"}}
	h.term.setScreen(agyScreen(t, "plan-terminal-before.txt"))
	h.s.running = true
	h.s.checkScreen()
	h.s.checkScreen()
	if h.s.info().PlanOpen {
		t.Fatal("running turn exposed answer")
	}
	h.s.running = false
	h.s.checkScreen()
	h.s.checkScreen()
	if !h.s.info().PlanOpen {
		t.Fatal("idle bound plan missing actions")
	}
	if err := os.WriteFile(path, []byte("revised"), 0600); err != nil {
		t.Fatal(err)
	}
	h.s.checkScreen()
	h.s.checkScreen()
	if info := h.s.info(); info.PlanOpen || info.Status == pb.SessionStatus_SESSION_STATUS_BLOCKED {
		t.Fatalf("revision mismatch left an action or fabricated a popup: %v", info)
	}
	// A real review panel for the invalidated revision still requires the
	// terminal, without inventing a popup over an ordinary idle composer.
	h.term.setScreen(agyScreen(t, "plan-terminal-after.txt"))
	h.s.checkScreen()
	h.s.checkScreen()
	if info := h.s.info(); info.PlanOpen || info.Status != pb.SessionStatus_SESSION_STATUS_BLOCKED {
		t.Fatalf("native mismatch panel not terminal-only: %v", info)
	}
}

func TestAgyModeDisplayRetainsConfirmedModeWhenStale(t *testing.T) {
	for _, policy := range []string{"request-review", "always-proceed"} {
		h := agyHarness(t)
		h.s.context = &pb.TurnContext{ApprovalPolicy: policy, PermissionMode: "default"}
		h.s.statusLineAt = time.Now().Add(-time.Hour)
		expected := h.s.ag.Mode(h.s.context)
		if info := h.s.info(); info.Mode != expected || info.PermissionMode != "default" || info.ModeLocked != (policy == "always-proceed") {
			t.Fatal(info)
		}
		h.s.statusLineAt = time.Time{}
		if info := h.s.info(); info.Mode != 0 || strings.Contains(info.PermissionMode, "toolPermission") || strings.Contains(info.PermissionMode, "cycle_mode") {
			t.Fatal(info)
		}
		h.s.statusLineAt = time.Now()
		h.s.context.PermissionMode = "unknown"
		if info := h.s.info(); info.Mode != 0 || info.PermissionMode != "未知审批模式" {
			t.Fatal(info)
		}
	}
}

func TestAgyQuotaOrderSurvivesMergingAndUnknownBuckets(t *testing.T) {
	h := agyHarness(t)
	names := []string{"unknown-z", "3p-weekly", "gemini-argon-wtu-weekly", "gemini-weekly", "3p-5h", "gemini-5h", "unknown-a"}
	var windows []*pb.QuotaWindow
	for _, name := range names {
		windows = append(windows, &pb.QuotaWindow{Name: name})
	}
	q := &pb.AgentQuota{Agent: pb.Agent_AGENT_ANTIGRAVITY, Account: "example-account", Windows: windows, State: pb.QuotaState_QUOTA_STATE_OK}
	h.d.quota.record("example-session", q, time.Now(), false)
	h.d.quota.record("example-session", &pb.AgentQuota{Agent: q.Agent, Account: q.Account, Windows: []*pb.QuotaWindow{{Name: "gemini-5h"}}}, time.Now().Add(time.Second), false)
	entries := h.d.quota.entries()
	var got []string
	for _, entry := range entries {
		if entry.Agent == q.Agent {
			for _, window := range entry.Windows {
				got = append(got, window.Name)
			}
		}
	}
	want := "gemini-5h,gemini-weekly,gemini-argon-wtu-weekly,3p-5h,3p-weekly,unknown-a,unknown-z"
	if strings.Join(got, ",") != want {
		t.Fatalf("quota order: %v", got)
	}
}

func TestAgyBackgroundTaskDoesNotDelayAbortedForegroundTurn(t *testing.T) {
	h := agyHarness(t)
	if err := h.s.emit(&pb.Event{TurnId: "foreground", Kind: &pb.Event_TurnStarted{TurnStarted: &pb.TurnStarted{}}}); err != nil {
		t.Fatal(err)
	}
	h.term.setScreen(agyScreen(t, "interrupt-background-terminal.txt"))
	h.s.restoredPromptSince = time.Now().Add(-2 * time.Second)
	h.s.settleRestoredPrompt(agyScreen(t, "interrupt-background-terminal.txt"))
	if h.s.isRunning() {
		t.Fatal("background task kept interrupted foreground turn running")
	}
	found := false
	for _, e := range h.events() {
		if e.GetTurnEnded().GetOutcome() == pb.TurnOutcome_TURN_OUTCOME_ABORTED {
			found = true
		}
	}
	if !found {
		t.Fatal("no ABORTED turn end")
	}
}

func TestAgyImagesWaitForIdleSoCleanupCannotInterrupt(t *testing.T) {
	h := agyHarness(t)
	h.s.status = pb.SessionStatus_SESSION_STATUS_RUNNING
	h.s.running = true
	h.term.setScreen(agyScreen(t, "idle-empty-box.txt"))
	if _, err := h.s.enqueue("describe", "waiting-image", imagesFor(t, h.dir, "one.png"), originLocal); err != nil {
		t.Fatal(err)
	}
	result, err := h.s.inject(h.s.queue.Queue[0])
	if err != nil || result != notWritten || len(h.term.written()) != 0 {
		t.Fatalf("image pasted during foreground turn: %v %v", result, err)
	}
}

func TestAgyPendingPlanDoesNotInventPopupOverOrdinaryInput(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"ignored", "draft", "wrapped footer", "changed then ignored"} {
		t.Run(scenario, func(t *testing.T) {
			h := agyHarness(t)
			text := []byte("# Pending plan")
			path := filepath.Join(h.dir, "implementation_plan.md")
			if err := os.WriteFile(path, text, 0600); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(text)
			h.s.planFacts = &agent.PlanFacts{Path: path, Root: h.dir, Revision: hex.EncodeToString(sum[:]), Decisions: map[string]string{"implementation_plan.md": "new"}}
			screen := agyScreen(t, "idle-empty-box.txt")
			switch scenario {
			case "draft":
				screen = agyScreen(t, "draft-oneline.txt")
			case "wrapped footer":
				screen = strings.Replace(agyScreen(t, "plan-terminal-before.txt"), "1 artifact · /artifact to review", "1 artifact ·\n/artifact to review", 1)
			case "changed then ignored":
				if err := os.WriteFile(path, []byte("revised"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			h.term.setScreen(screen)
			h.s.checkScreen()
			h.s.checkScreen()
			if info := h.s.info(); info.PlanOpen || info.Status == pb.SessionStatus_SESSION_STATUS_BLOCKED || info.AttentionSince != nil {
				t.Fatalf("passive plan fabricated an interactive popup: %v", info)
			}
			if scenario != "draft" {
				if _, err := h.s.enqueue("hello", "followup", nil, originLocal); err != nil {
					t.Fatal(err)
				}
				result, err := h.s.inject(h.s.queue.Queue[0])
				if err != nil || result != written {
					t.Fatalf("ordinary composer refused followup: %v %v", result, err)
				}
			}
		})
	}
}

func TestAgyImageCleanupRechecksVisibleBusyTurn(t *testing.T) {
	h := agyHarness(t)
	screen := strings.Replace(agyScreen(t, "image-terminal.txt"), "  ▸ 📎 1 media attached", "⣟ Generating...\n  ▸ 📎 1 media attached", 1)
	h.term.setScreen(screen)
	if !h.s.ag.Analyze(screen).Busy {
		t.Fatal("fixture lacks a visible busy turn")
	}
	c, err := h.term.Control()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	l, err := holdLease(c, injectBase)
	if err != nil {
		t.Fatal(err)
	}
	defer l.end()
	in := input{Images: imagesFor(t, h.dir, "one.png")}
	if h.s.clearPasted(c, l, in, []int32{1}, "", false, false) || len(h.term.written()) != 0 {
		t.Fatal("cleanup interrupted an unparsed visible turn")
	}
}

func TestAgyUnconfirmedModeIsAbsentUntilIdentityIsProven(t *testing.T) {
	h := agyHarness(t)
	h.s.context = &pb.TurnContext{ApprovalPolicy: "always-proceed", PermissionMode: "default"}
	for _, resume := range []bool{false, true} {
		h.s.identityResume = resume
		h.s.identityPending = true
		h.s.statusLineAt = time.Now()
		if i := h.s.info(); i.Mode != 0 || i.PermissionMode != "" || i.ApprovalPolicy != "" || i.Sandbox != "" || i.ApprovalsReviewer != "" || i.CollaborationMode != "" {
			t.Fatalf("unconfirmed mode leaked: %v", i)
		}
	}
	h.s.identityPending = false
	h.s.statusLineAt = time.Time{}
	if i := h.s.info(); i.Mode != 0 || i.PermissionMode != "" || i.ApprovalPolicy != "" || i.Sandbox != "" || i.ApprovalsReviewer != "" || i.CollaborationMode != "" {
		t.Fatal("unobserved mode leaked", i)
	}
	h.s.statusLineAt = time.Now()
	if i := h.s.info(); i.Mode != pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS {
		t.Fatal("confirmed mode hidden", i)
	}
	h.s.context.PermissionMode = "auto"
	if i := h.s.info(); i.Mode != 0 || i.PermissionMode != "未知审批模式" {
		t.Fatal("genuinely unknown mode lost", i)
	}
	h.s.identityPending = true
	h.s.identityFailed = true
	if i := h.s.info(); i.Mode != 0 || i.PermissionMode != "未知审批模式" {
		t.Fatal("failed identity treated as transient", i)
	}
	// Exited sources use durable policy facts for delegated schedule checks.
	// Hiding a transient live label must not erase those facts.
	h.s.identityPending, h.s.identityFailed = false, false
	h.s.meta.Exited = true
	h.s.statusLineAt = time.Time{}
	h.s.context.PermissionMode = "default"
	h.s.context.Sandbox = "disabled"
	if i := h.s.info(); i.Mode != 0 || i.ApprovalPolicy != "always-proceed" || i.Sandbox != "disabled" {
		t.Fatal("exited durable policy was hidden", i)
	}
}

func TestAgyMCPReadinessWaitsWarnsOnTimeoutAndResetsOnResume(t *testing.T) {
	t.Run("warms /mcp and releases once mcp_ready arrives", func(t *testing.T) {
		h := newHarness(t, Config{
			RetryInterval:   10 * time.Millisecond,
			MCPReadyTimeout: 5 * time.Second,
		})
		a := antigravity.New("/bin/true", t.TempDir())
		h.d.agents[a.Kind()] = a
		h.s.ag = a
		h.s.parser = a.NewParser()
		h.s.meta.Agent = a.Kind()
		h.s.meta.MCPPending = true
		h.s.status = pb.SessionStatus_SESSION_STATUS_IDLE
		h.d.sessions[h.s.meta.ID] = h.s

		// Un-scoped mcp_ready is rejected; scoped mcp_ready clears MCPPending.
		if _, err := h.d.scheduleCommandScopedContext(context.Background(), &pb.ScheduleRequest{Operation: "mcp_ready", SessionId: h.s.meta.ID}, originLocal, ""); err == nil {
			t.Fatal("unscoped mcp_ready accepted")
		}

		h.term.setScreen(agyScreen(t, "idle-empty-box.txt"))
		h.term.mu.Lock()
		h.term.onWrite = func(f *fakeTerm, b string) {
			switch b {
			case agent.KeyEnter:
				if strings.Contains(strings.Join(f.writes, ""), "/mcp") && f.screen == agyScreen(t, "idle-empty-box.txt") {
					f.screen = agyScreen(t, "mcp-terminal.txt")
					if _, err := h.d.scheduleCommandScopedContext(context.Background(), &pb.ScheduleRequest{Operation: "mcp_ready", SessionId: h.s.meta.ID}, originLocal, h.s.meta.ID); err != nil {
						t.Errorf("scoped mcp_ready: %v", err)
					}
				}
			case agent.KeyEsc:
				f.screen = agyScreen(t, "idle-empty-box.txt")
			}
		}
		h.term.mu.Unlock()

		if _, err := h.s.enqueue("first turn", "req-mcp-1", nil, originLocal); err != nil {
			t.Fatal(err)
		}
		if !h.s.ensureMCPReady(context.Background()) {
			t.Fatal("ensureMCPReady did not become ready after scoped mcp_ready")
		}
		writes := strings.Join(h.term.written(), "")
		if !strings.Contains(writes, "/mcp\r\x1b") {
			t.Fatalf("missing /mcp warmup + dismiss: %q", writes)
		}
		result, err := h.s.inject(h.s.queue.Queue[0])
		if err != nil || result != written {
			t.Fatalf("inject after mcp_ready: %v %v", result, err)
		}
	})

	t.Run("timeout falls back to delivering input", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newHarness(t, Config{MCPReadyTimeout: time.Second})
			a := antigravity.New("/bin/true", t.TempDir())
			h.d.agents[a.Kind()] = a
			h.s.ag = a
			h.s.parser = a.NewParser()
			h.s.meta.Agent = a.Kind()
			h.s.meta.MCPPending = true
			h.s.status = pb.SessionStatus_SESSION_STATUS_IDLE
			h.term.setScreen(agyScreen(t, "idle-empty-box.txt"))
			if _, err := h.s.enqueue("hello", "req-timeout", nil, originLocal); err != nil {
				t.Fatal(err)
			}
			// Before deadline: held without writing to CLI.
			if result, err := h.s.inject(h.s.queue.Queue[0]); err != nil || result != notWritten || len(h.term.written()) != 0 {
				t.Fatalf("injected before MCPReadyTimeout: %v %v %q", result, err, h.term.written())
			}
			time.Sleep(time.Second + time.Millisecond)
			// Past deadline: diagnostic logged, MCPPending cleared, input delivered normally.
			if result, err := h.s.inject(h.s.queue.Queue[0]); err != nil || result != written {
				t.Fatalf("blocked past MCPReadyTimeout: %v %v", result, err)
			}
			if h.s.meta.MCPPending {
				t.Fatal("MCPPending stayed true after timeout fallback")
			}
		})
	})

	t.Run("resume resets MCPPending and warmup state", func(t *testing.T) {
		h := agyHarness(t)
		h.s.cliSubmitted = true
		h.s.meta.MCPPending = false
		h.s.meta.Exited = true
		h.s.mcpWarmupAttempted = true
		h.s.mcpWarmupSince = time.Now()
		h.s.mu.Lock()
		h.s.resumeStateLocked(true)
		h.s.mu.Unlock()
		if !h.s.meta.MCPPending || h.s.cliSubmitted || h.s.mcpWarmupAttempted || !h.s.mcpWarmupSince.IsZero() {
			t.Fatalf("resume did not reset MCP readiness state: pending=%v submitted=%v attempted=%v since=%v", h.s.meta.MCPPending, h.s.cliSubmitted, h.s.mcpWarmupAttempted, h.s.mcpWarmupSince)
		}
	})

	t.Run("injectLoop runs WarmMCP for INPUT_STAGE_WAITING", func(t *testing.T) {
		h := newHarness(t, Config{
			RetryInterval:   10 * time.Millisecond,
			SubmitTimeout:   2 * time.Second,
			MCPReadyTimeout: 5 * time.Second,
		})
		a := antigravity.New("/bin/true", t.TempDir())
		h.d.agents[a.Kind()] = a
		h.s.ag = a
		h.s.parser = a.NewParser()
		h.s.meta.Agent = a.Kind()
		h.s.meta.MCPPending = true
		h.s.status = pb.SessionStatus_SESSION_STATUS_IDLE
		h.d.sessions[h.s.meta.ID] = h.s

		done := make(chan struct{})
		h.term.setScreen(agyScreen(t, "idle-empty-box.txt"))
		h.term.mu.Lock()
		h.term.onWrite = func(f *fakeTerm, b string) {
			switch {
			case b == agent.KeyEnter && strings.Contains(strings.Join(f.writes, ""), "/mcp") && f.screen == agyScreen(t, "idle-empty-box.txt"):
				f.screen = agyScreen(t, "mcp-terminal.txt")
				if _, err := h.d.scheduleCommandScopedContext(context.Background(), &pb.ScheduleRequest{Operation: "mcp_ready", SessionId: h.s.meta.ID}, originLocal, h.s.meta.ID); err != nil {
					t.Errorf("scoped mcp_ready: %v", err)
				}
			case b == agent.KeyEsc:
				f.screen = agyScreen(t, "idle-empty-box.txt")
			case strings.Contains(b, "via loop"):
				close(done)
			}
		}
		h.term.mu.Unlock()

		ctx, cancel := context.WithCancel(context.Background())
		loopDone := make(chan struct{})
		go func() {
			defer close(loopDone)
			h.s.injectLoop(ctx)
		}()
		t.Cleanup(func() {
			cancel()
			<-loopDone
		})
		if _, err := h.s.enqueue("via loop", "req-loop-1", nil, originLocal); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("injectLoop did not warm MCP and deliver INPUT_STAGE_WAITING: writes=%q", h.term.written())
		}
	})
}

func TestAgyMidTurnSteerPromotesAndPreservesQueuedInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		agyHome := t.TempDir()
		h := newHarness(t, Config{SubmitTimeout: 2 * time.Second})
		a := antigravity.New("/bin/true", agyHome)
		h.d.agents[a.Kind()] = a
		h.s.ag = a
		h.s.parser = a.NewParser()
		h.s.meta.Agent = a.Kind()
		h.s.meta.CodexSessionID = "conv-steer"
		h.s.status = pb.SessionStatus_SESSION_STATUS_RUNNING
		h.d.sessions[h.s.meta.ID] = h.s

		transcriptDir := filepath.Join(agyHome, "brain", "conv-steer", ".system_generated", "logs")
		if err := os.MkdirAll(transcriptDir, 0700); err != nil {
			t.Fatal(err)
		}
		transcriptPath := filepath.Join(transcriptDir, "transcript.jsonl")
		appendLine := func(path, line string) {
			t.Helper()
			f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.WriteString(line + "\n"); err != nil {
				t.Fatal(err)
			}
		}
		appendLine(transcriptPath, `{"step_index":0,"type":"USER_INPUT","content":"<USER_REQUEST>initial task</USER_REQUEST>"}`)
		appendLine(transcriptPath, `{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command","args":{"CommandLine":"sleep 10"}}]}`)
		h.s.bindRollout("conv-steer", transcriptPath)
		h.s.readRollout()
		if !h.s.isRunning() {
			t.Fatal("expected active turn after initial USER_INPUT + PLANNER_RESPONSE")
		}

		composer := "────────────────────\n> \n────────────────────\n? for shortcuts\n"
		busyScreen := "⠋ Running command...\n" + composer
		queuedScreen := "⠋ Running command...\n▸ 不要用codex。  (alt+m to send immediately)\n" + composer
		promotedScreen := "⠋ Running command...\n▸ 不要用codex。\n  ⎿  Sending to agent...\n" + composer
		h.term.setScreen(busyScreen)

		historyPath := filepath.Join(agyHome, "history.jsonl")
		h.term.mu.Lock()
		h.term.onWrite = func(f *fakeTerm, b string) {
			switch {
			case strings.Contains(b, "不要用codex。"):
				appendLine(historyPath, `{"display":"不要用codex。","conversationId":"conv-steer","type":"user_message"}`)
				f.screen = queuedScreen
			case b == agent.KeyAltM:
				f.screen = promotedScreen
			}
		}
		h.term.mu.Unlock()

		// Queue Q1 for after the turn, then enqueue S1 as mid-turn steer (as "现在发" does).
		if _, err := h.s.enqueueMode("run after turn", "req-q1", nil, originLocal, pb.SendMode_SEND_MODE_QUEUE); err != nil {
			t.Fatal(err)
		}
		if _, err := h.s.enqueueMode("不要用codex。", "req-s1", nil, originLocal, pb.SendMode_SEND_MODE_STEER); err != nil {
			t.Fatal(err)
		}

		// Queue item Q1 must stay held while the turn runs; steer item S1 is placed ahead and injectable.
		h.s.mu.Lock()
		if len(h.s.queue.Queue) != 2 || h.s.queue.Queue[0].RequestID != "req-s1" || h.s.holdsLocked(h.s.queue.Queue[0]) || h.s.queue.Queue[1].RequestID != "req-q1" || !h.s.holdsLocked(h.s.queue.Queue[1]) {
			q := h.s.queue.Queue
			h.s.mu.Unlock()
			t.Fatalf("unexpected queue order/hold state: %+v", q)
		}
		head := h.s.queue.Queue[0]
		h.s.mu.Unlock()
		res, err := h.s.inject(head)
		if err != nil || res != written {
			t.Fatalf("inject(req-s1) = (%v, %v), want written", res, err)
		}
		writes := h.term.written()
		if len(writes) < 2 || !strings.Contains(writes[0], "不要用codex。") || writes[1] != agent.KeyAltM {
			t.Fatalf("expected Paste followed by Alt+M, got writes=%q", writes)
		}

		// Settle moves S1 into CLI-held status while the tool is still running.
		h.s.mu.Lock()
		inflight := h.s.queue.Queue[0]
		h.s.mu.Unlock()
		if !h.s.settle(context.Background(), inflight) {
			t.Fatal("settle returned false")
		}
		h.s.mu.Lock()
		heldCount := len(h.s.queue.Held)
		h.s.mu.Unlock()
		if heldCount != 1 {
			t.Fatalf("expected 1 held input while tool runs, got %d", heldCount)
		}

		// Tool finishes and agy delivers steered S1 directly inside the same turn.
		appendLine(transcriptPath, `{"step_index":2,"type":"GENERIC","status":"DONE","content":"slept"}`)
		appendLine(transcriptPath, `{"step_index":3,"type":"USER_INPUT","content":"<USER_REQUEST>不要用codex。</USER_REQUEST>"}`)
		h.s.readRollout()

		if !h.s.isRunning() {
			t.Fatal("mid-turn steered USER_INPUT must keep the active turn running")
		}
		for _, e := range h.events() {
			if te := e.GetTurnEnded(); te != nil && te.Outcome == pb.TurnOutcome_TURN_OUTCOME_ABORTED {
				t.Fatalf("unexpected ABORTED turn end on steered USER_INPUT: %v", te)
			}
		}
		var s1Submitted bool
		for _, e := range h.events() {
			if st := e.GetInputState(); st != nil && st.RequestId == "req-s1" && st.Status == pb.InputStatus_INPUT_STATUS_SUBMITTED {
				s1Submitted = true
			}
		}
		if !s1Submitted {
			t.Fatal("steered input req-s1 did not transition to SUBMITTED after mid-turn USER_INPUT")
		}
		h.s.mu.Lock()
		if len(h.s.queue.Held) != 0 {
			h.s.mu.Unlock()
			t.Fatalf("expected held list empty after delivery, got %d", len(h.s.queue.Held))
		}
		if len(h.s.queue.Queue) != 1 || h.s.queue.Queue[0].RequestID != "req-q1" || h.s.queue.Queue[0].Paused {
			q := h.s.queue.Queue
			h.s.mu.Unlock()
			t.Fatalf("queued item req-q1 was falsely paused or lost: %+v", q)
		}
		h.s.mu.Unlock()

		// Finishing the turn normally leaves Q1 ready to inject without being paused.
		appendLine(transcriptPath, `{"step_index":4,"type":"PLANNER_RESPONSE","status":"DONE","content":"understood, not using codex"}`)
		h.s.readRollout()
		if _, err := h.s.hook(context.Background(), &agent.Hook{
			HookEventName:     "Stop",
			SessionID:         "conv-steer",
			TerminationReason: "NO_TOOL_CALL",
		}); err != nil {
			t.Fatal(err)
		}
		if h.s.isRunning() {
			t.Fatal("expected turn idle after Stop hook")
		}
		h.s.mu.Lock()
		if len(h.s.queue.Queue) != 1 || h.s.queue.Queue[0].RequestID != "req-q1" || h.s.queue.Queue[0].Paused || h.s.holdsLocked(h.s.queue.Queue[0]) {
			q := h.s.queue.Queue
			h.s.mu.Unlock()
			t.Fatalf("expected Q1 ready and unpaused after normal turn end, got %+v", q)
		}
		h.s.mu.Unlock()
	})
}

func TestAgyImageSteerNormalizesAndDoesNotBlockTextSteer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		agyHome := t.TempDir()
		h := newHarness(t, Config{SubmitTimeout: 2 * time.Second})
		a := antigravity.New("/bin/true", agyHome)
		h.d.agents[a.Kind()] = a
		h.s.ag = a
		h.s.parser = a.NewParser()
		h.s.meta.Agent = a.Kind()
		h.s.meta.CodexSessionID = "conv-img-queue"
		h.s.status = pb.SessionStatus_SESSION_STATUS_RUNNING
		h.d.sessions[h.s.meta.ID] = h.s

		composer := "────────────────────\n> \n────────────────────\n? for shortcuts\n"
		busyScreen := "⠋ Running command...\n" + composer

		// Case 1: Active turn + image sent with STEER normalizes to QUEUE at enqueue time;
		// plain file without images stays STEER and sorts ahead of the image message.
		h.s.mu.Lock()
		h.s.running = true
		h.s.mu.Unlock()

		img := []queuedImage{{ID: "img-1", Path: filepath.Join(agyHome, "a.png")}}
		if _, err := h.s.enqueueMode("check image", "req-img", img, originLocal, pb.SendMode_SEND_MODE_STEER); err != nil {
			t.Fatal(err)
		}
		if _, err := h.s.enqueueInput("with file", "req-file", nil, []queuedFile{{ID: "f-1", Path: filepath.Join(agyHome, "doc.txt"), Name: "doc.txt"}}, originLocal, pb.SendMode_SEND_MODE_STEER, nil, nil); err != nil {
			t.Fatal(err)
		}
		h.s.mu.Lock()
		if len(h.s.queue.Queue) != 2 ||
			h.s.queue.Queue[0].RequestID != "req-file" || h.s.queue.Queue[0].Mode != pb.SendMode_SEND_MODE_STEER ||
			h.s.queue.Queue[1].RequestID != "req-img" || h.s.queue.Queue[1].Mode != pb.SendMode_SEND_MODE_QUEUE {
			q := h.s.queue.Queue
			h.s.mu.Unlock()
			t.Fatalf("unexpected queue order/modes: %+v", q)
		}
		h.s.mu.Unlock()
		if st := inputStates(h, "req-img"); len(st) == 0 || st[len(st)-1].Mode != pb.SendMode_SEND_MODE_QUEUE {
			t.Fatalf("expected req-img InputState mode=QUEUE, got %+v", st)
		}

		// Case 2: Busy race at inject time — image enters while daemon thinks idle,
		// then terminal shows busy before inject runs; inject must demote it to QUEUE
		// behind text steer and clear stale waitReason.
		h.s.mu.Lock()
		h.s.running = false
		h.s.queue.Queue = nil
		h.s.waitReason = "draft"
		h.s.mu.Unlock()

		if _, err := h.s.enqueueMode("race image", "req-img-race", img, originLocal, pb.SendMode_SEND_MODE_STEER); err != nil {
			t.Fatal(err)
		}
		if _, err := h.s.enqueueMode("text steer", "req-text-race", nil, originLocal, pb.SendMode_SEND_MODE_STEER); err != nil {
			t.Fatal(err)
		}
		h.term.setScreen(busyScreen)
		h.s.mu.Lock()
		head := h.s.queue.Queue[0]
		h.s.mu.Unlock()
		if head.RequestID != "req-img-race" {
			t.Fatalf("expected req-img-race at head before inject, got %s", head.RequestID)
		}
		res, err := h.s.inject(head)
		if err != nil || res != notWritten {
			t.Fatalf("inject(req-img-race) = (%v, %v), want notWritten", res, err)
		}
		h.s.mu.Lock()
		q := append([]input(nil), h.s.queue.Queue...)
		wait := h.s.waitReason
		h.s.mu.Unlock()
		if len(q) != 2 || q[0].RequestID != "req-text-race" || q[1].RequestID != "req-img-race" || q[1].Mode != pb.SendMode_SEND_MODE_QUEUE {
			t.Fatalf("expected req-img-race demoted behind req-text-race, got %+v", q)
		}
		if wait != "" {
			t.Fatalf("expected stale waitReason cleared on mediaWaits, got %q", wait)
		}
		if st := inputStates(h, "req-img-race"); len(st) < 2 || st[len(st)-1].Mode != pb.SendMode_SEND_MODE_QUEUE {
			t.Fatalf("expected demotion InputState mode=QUEUE, got %+v", st)
		}
	})
}
