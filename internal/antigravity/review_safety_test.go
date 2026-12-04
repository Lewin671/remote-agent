package antigravity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
)

func TestPendingNativeIdentitiesMustBeUnambiguous(t *testing.T) {
	a := New("agy", t.TempDir())
	screen := readScreenFixture(t, "permission-prompt.txt")
	one := &agent.Hook{SessionID: "conv", ToolUseID: "conv/step_1", ToolName: "run_command", ToolInput: []byte(`{"CommandLine":"echo hello_perm_test","toolSummary":"first"}`)}
	two := *one
	two.ToolUseID = "conv/step_2"
	two.ToolInput = []byte(`{"CommandLine":"echo hello_perm_test","toolSummary":"second"}`)
	if m := a.MatchApprovals(screen, []*agent.Hook{one, &two}); !m.Ambiguous || m.Hook != nil {
		t.Fatal("repeated command was guessed", m)
	}
	two.Uncertain = true
	if m := a.MatchApprovals(screen, []*agent.Hook{&two}); !m.Ambiguous {
		t.Fatal("rewritten or unproven args were trusted")
	}
	if m := a.MatchApprovals(screen, []*agent.Hook{one}); m.Ambiguous || m.Hook != one {
		t.Fatal("unique complete request rejected")
	}
	changed := strings.Replace(screen, "4. No, cancel", "4. Always allow", 1)
	if m := a.MatchApprovals(changed, []*agent.Hook{one}); m.Hook != nil {
		t.Fatal("unknown menu accepted")
	}
}

type contextTerm struct {
	*fakeTerm
	ctx context.Context
}

func (t contextTerm) Context() context.Context { return t.ctx }
func TestApprovalRequiresConsumptionProof(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := New("agy", t.TempDir())
		h := &agent.Hook{ToolName: "run_command", ToolInput: []byte(`{"CommandLine":"echo hello_perm_test"}`)}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		term := contextTerm{&fakeTerm{screen: readScreenFixture(t, "permission-prompt.txt")}, ctx}
		err := a.AnswerApproval(term, h, true, nil)
		if !errors.Is(err, agent.ErrDeliveryUnconfirmed) || string(term.written) != "1" {
			t.Fatalf("delivery without consumption %q %v", term.written, err)
		}
	})
}

func TestPlanAnswerRequiresExactSelectedArtifactName(t *testing.T) {
	for _, selected := range []string{"old-plan.md", "nested/plan.md", "plan.md.bak"} {
		t.Run(selected, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "plan.md")
			content := []byte("Current plan")
			mustWrite(t, path, content)
			sum := sha256.Sum256(content)
			facts := &agent.PlanFacts{Path: path, Root: root, Revision: hex.EncodeToString(sum[:]), Decisions: map[string]string{"plan.md": "new", selected: "approved"}}
			screen := "Action required (1 left)\n› ✓ approved " + selected + "   open approve reject\n  □ new plan.md\nKeyboard: y/n Approve/reject esc Done\n"
			term := &fakeTerm{screen: screen}
			a := New("agy", root)
			if a.PlanScreen(screen, facts) {
				t.Fatal("another selected artifact matched the pending plan")
			}
			if err := a.AnswerPlan(term, pb.PlanChoice_PLAN_CHOICE_KEEP_PLANNING, facts, nil); err == nil || len(term.written) != 0 {
				t.Fatalf("sent %q to another artifact: %v", term.written, err)
			}
		})
	}
}
func TestModeUsesBothPolicyAndCycle(t *testing.T) {
	a := New("agy", t.TempDir())
	for _, tc := range []struct {
		policy, cycle string
		want          pb.ApprovalMode
	}{
		{"request-review", "default", pb.ApprovalMode_APPROVAL_MODE_ASK}, {"request-review", "auto", pb.ApprovalMode_APPROVAL_MODE_AUTO}, {"request-review", "plan", pb.ApprovalMode_APPROVAL_MODE_PLAN},
		{"always-proceed", "default", pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS}, {"always-proceed", "plan", 0}, {"always-proceed", "auto", 0}, {"strict", "default", 0}, {"", "default", 0}, {"request-review", "accept-edits", 0},
	} {
		c := &pb.TurnContext{ApprovalPolicy: tc.policy, PermissionMode: tc.cycle}
		if got := a.Mode(c); got != tc.want {
			t.Fatalf("%s + %s = %v", tc.policy, tc.cycle, got)
		}
		if a.ModeLocked(c) != (tc.policy == "always-proceed") {
			t.Fatal("full-access policy lock changed")
		}
	}
}
func TestModeCyclingRejectsUnknownStaleAndBackground(t *testing.T) {
	a := New("agy", t.TempDir())
	for _, o := range []agent.ModeObservation{{ToolPermission: "request-review", Mode: "default"}, {ToolPermission: "request-review", Mode: "default", At: time.Now().Add(-time.Minute), IdleKnown: true}, {ToolPermission: "request-review", Mode: "default", At: time.Now(), IdleKnown: true, Background: true}, {ToolPermission: "request-review", Mode: "default", At: time.Now()}} {
		term := &fakeTerm{screen: readScreenFixture(t, "idle-empty-box.txt")}
		if err := a.SetMode(term, pb.ApprovalMode_APPROVAL_MODE_PLAN, false, agent.ModeFacts{Observation: func() agent.ModeObservation { return o }}); err == nil || len(term.written) > 0 {
			t.Fatal("unsafe cycle started", o)
		}
	}
}
func TestFirstPromptRequiresConversationBoundTranscript(t *testing.T) {
	a := New("agy", t.TempDir())
	line := []byte(`{"display":"identical prompt","workspace":"/workspace/project"}`)
	for _, id := range []string{"", "conversation-one", "conversation-two"} {
		if a.Submitted(line, func(s string) bool { return s == "identical prompt" }, id) {
			t.Fatal("unbound history confirmed", id)
		}
	}
	later := []byte(`{"display":"identical prompt","conversationId":"conversation-one"}`)
	if !a.Submitted(later, func(string) bool { return true }, "conversation-one") || a.Submitted(later, func(string) bool { return true }, "conversation-two") {
		t.Fatal("bound later history mismatch")
	}
}
func TestPlanIdentityRevisionAndLocalCompletion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.md")
	text := "# Exact plan\nDo one thing.\n"
	mustWrite(t, path, []byte(text))
	args, _ := json.Marshal(map[string]any{"Path": path, "Content": text, "ArtifactMetadata": map[string]bool{"RequestFeedback": true}})
	planner, _ := json.Marshal(map[string]any{"step_index": 1, "type": "PLANNER_RESPONSE", "tool_calls": []any{map[string]any{"name": "write_file", "args": json.RawMessage(args)}}})
	p := NewParser()
	p.SetTranscriptPath(filepath.Join(dir, ".system_generated", "logs", "transcript.jsonl"))
	p.SetConversation("conv")
	if evs, err := p.Parse(planner); err != nil || len(evs) != 2 || evs[0].GetPlanProposed() != nil {
		t.Fatalf("plan presented before successful write %v %v", evs, err)
	}
	evs, err := p.Parse([]byte(`{"step_index":2,"type":"GENERIC","status":"DONE","content":"Created file"}`))
	if err != nil || len(evs) != 2 || evs[1].GetPlanProposed() == nil {
		t.Fatal(evs, err)
	}
	facts := p.Plan()
	sum := sha256.Sum256([]byte(text))
	if facts == nil || facts.Path != path || facts.Revision != hex.EncodeToString(sum[:]) || !planRevisionMatches(facts) {
		t.Fatal("unbound plan", facts)
	}
	mustWrite(t, path, []byte("edited after presentation"))
	if planRevisionMatches(facts) {
		t.Fatal("old revision remained actionable")
	}
	mustWrite(t, path, []byte(text))
	evs, err = p.Parse([]byte(`{"step_index":3,"type":"USER_INPUT","content":"<USER_REQUEST>\n[Approved] plan.md\n</USER_REQUEST>"}`))
	if err != nil {
		t.Fatal(err)
	}
	answered, system := false, false
	for _, e := range evs {
		if e.GetPlanAnswered() != nil {
			answered = true
		}
		if e.GetUserMessage() != nil {
			system = e.Origin.GetKind() == pb.OriginKind_ORIGIN_KIND_SYSTEM
		}
	}
	if !answered || !system || p.Plan() != nil {
		t.Fatal("local plan completion or provenance missing")
	}
}
func TestAmbiguousPlansAndEditsNeverSendKeys(t *testing.T) {
	p := NewParser()
	p.plans["one"] = &agent.PlanFacts{Path: "one"}
	p.plans["two"] = &agent.PlanFacts{Path: "two"}
	if p.Plan() != nil {
		t.Fatal("selected one of multiple pending plans")
	}
	a := New("agy", t.TempDir())
	term := &fakeTerm{screen: readScreenFixture(t, "artifact-review-screen.txt")}
	if err := a.AnswerPlan(term, pb.PlanChoice_PLAN_CHOICE_IMPLEMENT, nil, nil); err == nil || len(term.written) > 0 {
		t.Fatal("empty list answered as a plan")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.md")
	_ = os.WriteFile(path, []byte("new revision"), 0600)
	if err := a.AnswerPlan(term, pb.PlanChoice_PLAN_CHOICE_IMPLEMENT, &agent.PlanFacts{Path: path, Revision: "old"}, nil); err == nil || len(term.written) > 0 {
		t.Fatal("changed artifact received a key")
	}
}

func TestHookLiteralStringsAreNotDecodedAsJSONValues(t *testing.T) {
	a := New("agy", t.TempDir())
	h, err := a.DecodeHook([]byte(`{"hook_event_name":"PreToolUse","conversationId":"conv","stepIdx":1,"toolCall":{"name":"run_command","args":{"CommandLine":"true","WaitMsBeforeAsync":5000}}}`))
	if err != nil {
		t.Fatal(err)
	}
	normalized := normalizeTranscriptArgs([]byte(`{"CommandLine":"\"true\"","WaitMsBeforeAsync":"5000"}`))
	if agent.InputDigest("run_command", h.ToolInput) != agent.InputDigest("run_command", normalized) {
		t.Fatalf("native literal string was changed: %s / %s", h.ToolInput, normalized)
	}
}

func TestNoToolResponseWaitsForStopOrIdleProof(t *testing.T) {
	p := NewParser()
	p.SetConversation("conv")
	_, _ = p.Parse([]byte(`{"step_index":0,"type":"USER_INPUT","content":"<USER_REQUEST>hello</USER_REQUEST>"}`))
	evs, err := p.Parse([]byte(`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","content":"reply"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.GetTurnEnded() != nil {
			t.Fatal("no-tool response ended before Stop")
		}
	}
	if p.IdleCompletion() != nil {
		t.Fatal("live response became an offline recovery candidate")
	}
	if p.pendingOutcome == nil {
		t.Fatal("missing deferred completion")
	}
	turn := p.turnID
	evs, err = p.Parse([]byte(`{"step_index":2,"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command","args":{"CommandLine":"echo continue"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.IdleCompletion() != nil || p.turnID != turn {
		t.Fatal("forced continuation split the native turn")
	}
	for _, e := range evs {
		if e.GetTurnStarted() != nil || e.GetTurnEnded() != nil {
			t.Fatal("forced continuation created a false boundary")
		}
	}
	a := New("agy", t.TempDir())
	end := a.HookEvents(&agent.Hook{HookEventName: "Stop", TerminationReason: "ERROR"})
	if len(end) != 1 || end[0].GetTurnEnded().Outcome != pb.TurnOutcome_TURN_OUTCOME_ABORTED {
		t.Fatal("Stop error was lost")
	}
	p.Replay(end[0])
	if p.IdleCompletion() != nil || p.inTurn {
		t.Fatal("Stop did not consume completion candidate")
	}
}

func TestRemotePlanAcknowledgementIsNotDuplicatedAsLocal(t *testing.T) {
	for _, success := range []bool{true, false} {
		p := NewParser()
		facts := &agent.PlanFacts{Path: "/workspace/plan.md", CallID: "conv/step_2"}
		p.plans[facts.Path] = facts
		p.planMessages["[Approved] plan.md"] = true
		p.BeginPlanAnswer(facts, pb.PlanChoice_PLAN_CHOICE_IMPLEMENT)
		events, err := p.Parse([]byte(`{"step_index":3,"type":"USER_INPUT","content":"<USER_REQUEST>[Approved] plan.md</USER_REQUEST>"}`))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			if e.GetPlanAnswered() != nil {
				t.Fatal("remote confirmation also emitted a local answer")
			}
		}
		if !p.PlanAnswerObserved() {
			t.Fatal("native consumption was not visible to the controller")
		}
		deferred := p.EndPlanAnswer(success)
		if success && len(deferred) != 0 || !success && len(deferred) != 1 {
			t.Fatal("wrong deferred answer outcome", success, deferred)
		}
	}
}

func TestNativePlanInputEnvelopeIsHumanPrompt(t *testing.T) {
	p := NewParser()
	events, err := p.Parse([]byte(`{"step_index":0,"type":"USER_INPUT","content":"<USER_REQUEST>/plan Create a plan</USER_REQUEST>"}`))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		if m := e.GetUserMessage(); m != nil {
			found = m.Text == "Create a plan"
		}
	}
	if !found {
		t.Fatal("plan-mode prompt disappeared as a slash command")
	}
	a := New("agy", t.TempDir())
	if !a.Submitted([]byte(`{"display":"/plan Create a plan","conversationId":"conv","type":"slash_command"}`), func(s string) bool { return s == "Create a plan" }, "conv") {
		t.Fatal("bound plan prompt was not confirmed")
	}
}

func TestCompositeNativeReviewInputIsNotHuman(t *testing.T) {
	p := NewParser()
	for _, name := range []string{"one.md", "two.md"} {
		path := "/workspace/" + name
		p.artifacts[path] = true
		p.plans[path] = &agent.PlanFacts{Path: path, CallID: name}
		p.planMessages["[Approved] "+name] = true
		p.planMessages["[Rejected] "+name] = true
	}
	events, err := p.Parse([]byte(`{"step_index":3,"type":"USER_INPUT","content":"<USER_REQUEST>[Approved] one.md\n[Rejected] two.md</USER_REQUEST>"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.GetUserMessage() != nil && e.Origin.GetKind() != pb.OriginKind_ORIGIN_KIND_SYSTEM {
			t.Fatal("native composite review counted as human")
		}
	}
	if len(p.plans) != 0 {
		t.Fatal("reviewed artifacts stayed pending")
	}
}

func TestIdlePlanOpensBoundReviewBeforeAnswer(t *testing.T) {
	closed := readScreenFixture(t, "plan-terminal-before.txt")
	opened := readScreenFixture(t, "plan-terminal-after.txt")
	idle := readScreenFixture(t, "idle-empty-box.txt")
	for _, scenario := range []string{"approve", "reject", "wrong artifact", "changed revision", "local first", "draft"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				root := t.TempDir()
				path := filepath.Join(root, "implementation_plan.md")
				content := []byte("# Plan\nCreate a file.\n")
				mustWrite(t, path, content)
				sum := sha256.Sum256(content)
				facts := &agent.PlanFacts{Path: path, Root: root, Revision: hex.EncodeToString(sum[:]), Decisions: map[string]string{"implementation_plan.md": "new"}}
				a := New("agy", root)
				if !a.PlanScreen(closed, facts) {
					t.Fatal("idle feedback request is not actionable")
				}
				term := &fakeTerm{screen: closed}
				choice := pb.PlanChoice_PLAN_CHOICE_IMPLEMENT
				key := "y"
				if scenario == "reject" {
					choice, key = pb.PlanChoice_PLAN_CHOICE_KEEP_PLANNING, "n"
				}
				switch scenario {
				case "local first":
					term.screen = idle
				case "draft":
					term.screen = strings.Replace(closed, "\n>\n", "\n> local draft\n", 1)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 120*time.Millisecond)
				defer cancel()
				term.onWrite = func(b []byte) {
					switch string(b) {
					case "\x12":
						term.screen = opened
						if scenario == "wrong artifact" {
							term.screen = strings.ReplaceAll(opened, "implementation_plan.md", "other.md")
						}
						if scenario == "changed revision" {
							mustWrite(t, path, []byte("edited"))
						}
					case key:
						term.screen = idle
					}
				}
				err := a.AnswerPlan(contextTerm{term, ctx}, choice, facts, nil)
				if scenario == "approve" || scenario == "reject" {
					if err != nil || string(term.written) != "\x12"+key {
						t.Fatalf("natural answer %q: %v", term.written, err)
					}
				} else {
					if err == nil || strings.ContainsAny(string(term.written), "yn") {
						t.Fatalf("unsafe answer %q: %v", term.written, err)
					}
					if scenario == "local first" || scenario == "draft" {
						if len(term.written) != 0 {
							t.Fatal("changed composer received Ctrl-R")
						}
					}
				}
			})
		})
	}
}
