package sessionproj_test

import (
	"bytes"
	"fmt"
	"reflect"
	"testing"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/sessionproj"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func ts(ms int64) *timestamppb.Timestamp {
	return &timestamppb.Timestamp{
		Seconds: ms / 1000,
		Nanos:   int32((ms % 1000) * 1_000_000),
	}
}

func clientOrigin(dev, req string) *v1.Origin {
	return &v1.Origin{
		Kind:      v1.OriginKind_ORIGIN_KIND_CLIENT,
		DeviceId:  dev,
		RequestId: req,
	}
}

func localOrigin() *v1.Origin {
	return &v1.Origin{Kind: v1.OriginKind_ORIGIN_KIND_LOCAL}
}

func assertStatesEqual(t *testing.T, label string, got, want *sessionproj.State) {
	t.Helper()
	if got == nil || want == nil {
		if got != want {
			t.Fatalf("%s: nil mismatch got=%v want=%v", label, got, want)
		}
		return
	}

	if got.Running != want.Running || got.RunningSeq != want.RunningSeq ||
		got.ScheduledClosed != want.ScheduledClosed || got.IdleClosed != want.IdleClosed ||
		got.ActivePlanSeq != want.ActivePlanSeq || got.ActivePlanMarkdown != want.ActivePlanMarkdown ||
		got.SeenUserMessage != want.SeenUserMessage {
		t.Fatalf("%s: scalar mismatch:\ngot:  %+v\nwant: %+v", label, got, want)
	}
	if !proto.Equal(got.Usage, want.Usage) {
		t.Fatalf("%s: Usage mismatch:\ngot:  %v\nwant: %v", label, got.Usage, want.Usage)
	}
	if !proto.Equal(got.Plan, want.Plan) {
		t.Fatalf("%s: Plan mismatch:\ngot:  %v\nwant: %v", label, got.Plan, want.Plan)
	}
	if !reflect.DeepEqual(got.PlansBySeq, want.PlansBySeq) {
		t.Fatalf("%s: PlansBySeq mismatch:\ngot:  %v\nwant: %v", label, got.PlansBySeq, want.PlansBySeq)
	}
	if !reflect.DeepEqual(got.TurnTokens, want.TurnTokens) {
		t.Fatalf("%s: TurnTokens mismatch:\ngot:  %v\nwant: %v", label, got.TurnTokens, want.TurnTokens)
	}
	if !reflect.DeepEqual(got.QueuedAt, want.QueuedAt) {
		t.Fatalf("%s: QueuedAt mismatch:\ngot:  %v\nwant: %v", label, got.QueuedAt, want.QueuedAt)
	}
	if !reflect.DeepEqual(got.ForkSourceTitles, want.ForkSourceTitles) {
		t.Fatalf("%s: ForkSourceTitles mismatch:\ngot:  %v\nwant: %v", label, got.ForkSourceTitles, want.ForkSourceTitles)
	}
	if !reflect.DeepEqual(got.Tools, want.Tools) {
		t.Fatalf("%s: Tools mismatch:\ngot:  %+v\nwant: %+v", label, got.Tools, want.Tools)
	}
	if !reflect.DeepEqual(got.Background, want.Background) {
		t.Fatalf("%s: Background mismatch:\ngot:  %+v\nwant: %+v", label, got.Background, want.Background)
	}
	if !reflect.DeepEqual(got.CompletedAt, want.CompletedAt) {
		t.Fatalf("%s: CompletedAt mismatch:\ngot:  %v\nwant: %v", label, got.CompletedAt, want.CompletedAt)
	}
	if !reflect.DeepEqual(got.UnfinishedSeqs, want.UnfinishedSeqs) {
		t.Fatalf("%s: UnfinishedSeqs mismatch:\ngot:  %v\nwant: %v", label, got.UnfinishedSeqs, want.UnfinishedSeqs)
	}
	if !reflect.DeepEqual(got.NoResultSeqs, want.NoResultSeqs) {
		t.Fatalf("%s: NoResultSeqs mismatch:\ngot:  %v\nwant: %v", label, got.NoResultSeqs, want.NoResultSeqs)
	}
	if !reflect.DeepEqual(got.TypedLocallySeqs, want.TypedLocallySeqs) {
		t.Fatalf("%s: TypedLocallySeqs mismatch:\ngot:  %v\nwant: %v", label, got.TypedLocallySeqs, want.TypedLocallySeqs)
	}
	if !reflect.DeepEqual(got.Compactions, want.Compactions) {
		t.Fatalf("%s: Compactions mismatch:\ngot:  %+v\nwant: %+v", label, got.Compactions, want.Compactions)
	}
	if !reflect.DeepEqual(got.TerminalChanges, want.TerminalChanges) {
		t.Fatalf("%s: TerminalChanges mismatch:\ngot:  %+v\nwant: %+v", label, got.TerminalChanges, want.TerminalChanges)
	}
	if !reflect.DeepEqual(got.ApprovalCallIds, want.ApprovalCallIds) {
		t.Fatalf("%s: ApprovalCallIds mismatch:\ngot:  %v\nwant: %v", label, got.ApprovalCallIds, want.ApprovalCallIds)
	}
	if !reflect.DeepEqual(got.Unsent, want.Unsent) {
		t.Fatalf("%s: Unsent mismatch:\ngot:  %+v\nwant: %+v", label, got.Unsent, want.Unsent)
	}

	if len(got.Approvals) != len(want.Approvals) {
		t.Fatalf("%s: Approvals len got=%d want=%d", label, len(got.Approvals), len(want.Approvals))
	}
	for i := range want.Approvals {
		if got.Approvals[i].ApprovalId != want.Approvals[i].ApprovalId ||
			got.Approvals[i].Seq != want.Approvals[i].Seq ||
			!proto.Equal(got.Approvals[i].Request, want.Approvals[i].Request) {
			t.Fatalf("%s: Approvals[%d] mismatch got=%+v want=%+v", label, i, got.Approvals[i], want.Approvals[i])
		}
	}

	if len(got.Resolved) != len(want.Resolved) {
		t.Fatalf("%s: Resolved len got=%d want=%d", label, len(got.Resolved), len(want.Resolved))
	}
	for id, w := range want.Resolved {
		g, ok := got.Resolved[id]
		if !ok || g.Decision != w.Decision || g.Message != w.Message || !proto.Equal(g.Origin, w.Origin) {
			t.Fatalf("%s: Resolved[%s] mismatch got=%+v want=%+v", label, id, g, w)
		}
	}

	if len(got.Questions) != len(want.Questions) {
		t.Fatalf("%s: Questions len got=%d want=%d", label, len(got.Questions), len(want.Questions))
	}
	for i := range want.Questions {
		if got.Questions[i].QuestionId != want.Questions[i].QuestionId ||
			got.Questions[i].Seq != want.Questions[i].Seq ||
			got.Questions[i].AskedAtMs != want.Questions[i].AskedAtMs ||
			!proto.Equal(got.Questions[i].Request, want.Questions[i].Request) {
			t.Fatalf("%s: Questions[%d] mismatch got=%+v want=%+v", label, i, got.Questions[i], want.Questions[i])
		}
	}

	if len(got.Answered) != len(want.Answered) {
		t.Fatalf("%s: Answered len got=%d want=%d", label, len(got.Answered), len(want.Answered))
	}
	for id, w := range want.Answered {
		g, ok := got.Answered[id]
		if !ok || !reflect.DeepEqual(g.Answers, w.Answers) || !proto.Equal(g.Origin, w.Origin) {
			t.Fatalf("%s: Answered[%s] mismatch got=%+v want=%+v", label, id, g, w)
		}
	}

	if len(got.Inputs) != len(want.Inputs) {
		t.Fatalf("%s: Inputs len got=%d want=%d", label, len(got.Inputs), len(want.Inputs))
	}
	for i := range want.Inputs {
		g, w := got.Inputs[i], want.Inputs[i]
		if g.RequestId != w.RequestId || g.Status != w.Status || g.LastSeq != w.LastSeq ||
			!proto.Equal(g.Detail, w.Detail) || !reflect.DeepEqual(g.FailureReason, w.FailureReason) {
			t.Fatalf("%s: Inputs[%d] mismatch got=%+v want=%+v", label, i, g, w)
		}
		if (g.Accepted == nil) != (w.Accepted == nil) {
			t.Fatalf("%s: Inputs[%d].Accepted nil mismatch got=%+v want=%+v", label, i, g.Accepted, w.Accepted)
		}
		if w.Accepted != nil {
			if g.Accepted.Text != w.Accepted.Text || !reflect.DeepEqual(g.Accepted.ImageIds, w.Accepted.ImageIds) ||
				!proto.Equal(g.Accepted.Origin, w.Accepted.Origin) || g.Accepted.Stage != w.Accepted.Stage ||
				g.Accepted.TimeMs != w.Accepted.TimeMs || len(g.Accepted.Files) != len(w.Accepted.Files) {
				t.Fatalf("%s: Inputs[%d].Accepted mismatch got=%+v want=%+v", label, i, g.Accepted, w.Accepted)
			}
			for j := range w.Accepted.Files {
				if !proto.Equal(g.Accepted.Files[j], w.Accepted.Files[j]) {
					t.Fatalf("%s: Inputs[%d].Accepted.Files[%d] mismatch", label, i, j)
				}
			}
		}
	}

	if len(got.PendingInputs) != len(want.PendingInputs) {
		t.Fatalf("%s: PendingInputs len got=%d want=%d", label, len(got.PendingInputs), len(want.PendingInputs))
	}
	for i := range want.PendingInputs {
		g, w := got.PendingInputs[i], want.PendingInputs[i]
		if g.RequestId != w.RequestId || g.Text != w.Text || g.Mode != w.Mode ||
			g.Paused != w.Paused || g.Held != w.Held || !proto.Equal(g.Origin, w.Origin) ||
			len(g.Files) != len(w.Files) {
			t.Fatalf("%s: PendingInputs[%d] mismatch got=%+v want=%+v", label, i, g, w)
		}
	}
}

func buildRich600Session() ([]*v1.Event, uint64) {
	events := make([]*v1.Event, 0, 600)
	var seq uint64
	emit := func(origin *v1.Origin, ev *v1.Event) uint64 {
		seq++
		ev.SessionId = "sess-golden-600"
		ev.Seq = seq
		ev.Time = ts(1_700_000_000_000 + int64(seq)*250)
		ev.TurnId = fmt.Sprintf("turn-%d", (seq-1)/25+1)
		ev.Origin = origin
		events = append(events, ev)
		return seq
	}

	// Fork marker early in session (seq 1).
	emit(nil, &v1.Event{Kind: &v1.Event_SessionForked{SessionForked: &v1.SessionForked{
		SourceSessionId: "src-sess-0",
		SourceTitle:     "Original Design Session",
	}}})

	// Initial TurnContext establishing baseline mode & model (seq 2).
	emit(nil, &v1.Event{Kind: &v1.Event_TurnContext{TurnContext: &v1.TurnContext{
		PermissionMode: "default",
		Model:          "claude-sonnet-4-5",
		Effort:         "high",
	}}})

	var inTokens int64 = 2000
	var outTokens int64 = 400
	var activePlanSeq uint64

	for seq < 600 {
		remaining := 600 - int(seq)

		// Cross-K=200 scenario (seqs 196..206):
		// - Unclaimed UserMessage at 199 reconciled by InputState(SUBMITTED) at 201!
		// - ToolStarted at 197 completed by ToolCall at 203!
		// - ApprovalRequested at 198 resolved at 202 and matched via digest to ToolCall at 203!
		// - Compaction started (SettingsChanged.Compacted) at 200 and completed by TokenUsage at 204!
		if seq == 195 {
			emit(nil, &v1.Event{Kind: &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}}) // 196
			emit(nil, &v1.Event{Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{     // 197
				CallId:      "cross-200-call",
				Title:       "git diff",
				Kind:        v1.ToolKind_TOOL_KIND_COMMAND,
				ItemType:    "Bash",
				Input:       "git diff",
				InputDigest: "digest-cross-200",
			}}})
			emit(nil, &v1.Event{Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{ // 198
				ApprovalId:  "ap-cross-200",
				ToolName:    "Bash",
				Command:     "git diff",
				InputDigest: "digest-cross-200",
			}}})
			emit(nil, &v1.Event{Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "reconciled across K=200"}}}) // 199
			emit(localOrigin(), &v1.Event{Kind: &v1.Event_SettingsChanged{SettingsChanged: &v1.SettingsChanged{              // 200 (split K=200!)
				Compacted: true,
				Model:     "opus",
				Effort:    "max",
				Mode:      v1.ApprovalMode_APPROVAL_MODE_AUTO,
			}}})
			emit(clientOrigin("dev-a", "req-200-reconcile"), &v1.Event{Kind: &v1.Event_InputState{InputState: &v1.InputState{ // 201
				RequestId: "req-200-reconcile",
				Status:    v1.InputStatus_INPUT_STATUS_SUBMITTED,
				Text:      "reconciled across K=200",
			}}})
			emit(clientOrigin("dev-a", "req-ap-200"), &v1.Event{Kind: &v1.Event_ApprovalResolved{ApprovalResolved: &v1.ApprovalResolved{ // 202
				ApprovalId: "ap-cross-200",
				Decision:   v1.ApprovalDecision_APPROVAL_DECISION_ALLOW,
				Message:    "go ahead",
			}}})
			emit(nil, &v1.Event{Kind: &v1.Event_ToolCall{ToolCall: &v1.ToolCall{ // 203
				CallId:      "cross-200-call",
				Title:       "git diff",
				Kind:        v1.ToolKind_TOOL_KIND_COMMAND,
				ItemType:    "Bash",
				Input:       "git diff",
				InputDigest: "digest-cross-200",
				Status:      "completed",
			}}})
			inTokens = 18000
			outTokens += 900
			emit(nil, &v1.Event{Kind: &v1.Event_TokenUsage{TokenUsage: &v1.TokenUsage{ // 204
				InputTokens:     inTokens,
				OutputTokens:    outTokens,
				LastTotalTokens: 18000,
				ContextWindow:   200000,
			}}})
			emit(nil, &v1.Event{Kind: &v1.Event_TurnContext{TurnContext: &v1.TurnContext{ // 205
				PermissionMode: "auto",
				Model:          "claude-haiku-4-5",
				Effort:         "low",
			}}})
			emit(nil, &v1.Event{Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{ // 206
				Outcome:    v1.TurnOutcome_TURN_OUTCOME_COMPLETED,
				DurationMs: 4200,
			}}})
			continue
		}

		// Cross-K=350 scenario (seqs 344..355):
		// - Aborted turn leaves unfinished background tool in unfinishedByID before 350, completed after 350!
		// - PlanProposed at 348 (active across K=350 and referenced by LiveSnapshot.PlanEventSeq)!
		// - Sync QuestionAsked at 349 answered at 352!
		// - Queued InputState at 350 upgraded to NeedsTerminal at 351!
		if seq == 343 {
			emit(nil, &v1.Event{Kind: &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}}) // 344
			emit(nil, &v1.Event{Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{     // 345
				CallId:   "bg-across-350",
				Title:    "long build",
				Kind:     v1.ToolKind_TOOL_KIND_COMMAND,
				ItemType: "Bash",
				Input:    "./build.sh",
			}}})
			emit(localOrigin(), &v1.Event{Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{ // 346
				Outcome:    v1.TurnOutcome_TURN_OUTCOME_ABORTED,
				DurationMs: 3100,
			}}})
			emit(nil, &v1.Event{Kind: &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}})                // 347
			activePlanSeq = emit(nil, &v1.Event{Kind: &v1.Event_PlanProposed{PlanProposed: &v1.PlanProposed{ // 348
				CallId: "plan-348",
				Text:   "# Step-by-Step Plan\n1. Snapshot state\n2. Paginate upward",
			}}})
			emit(nil, &v1.Event{Kind: &v1.Event_QuestionAsked{QuestionAsked: &v1.QuestionAsked{ // 349
				QuestionId: "q-cross-350",
				Questions: []*v1.Question{{
					Id:   "q1",
					Text: "Proceed with snapshot?",
				}},
			}}})
			emit(clientOrigin("dev-b", "req-queued-350"), &v1.Event{Kind: &v1.Event_InputState{InputState: &v1.InputState{ // 350 (split K=350!)
				RequestId: "req-queued-350",
				Status:    v1.InputStatus_INPUT_STATUS_QUEUED,
				Mode:      v1.SendMode_SEND_MODE_QUEUE,
				Stage:     v1.InputStage_INPUT_STAGE_WAITING,
				Text:      "run checks next",
				ImageIds:  []string{"img-1"},
				Files:     []*v1.SentFile{{Name: "spec.md", Path: "/tmp/spec.md", SizeBytes: 512}},
			}}})
			emit(nil, &v1.Event{Kind: &v1.Event_InputState{InputState: &v1.InputState{ // 351
				RequestId: "req-queued-350",
				Status:    v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL,
				Stage:     v1.InputStage_INPUT_STAGE_SUBMITTING,
				Reason:    "input_changed",
			}}})
			emit(clientOrigin("dev-b", "req-ans-350"), &v1.Event{Kind: &v1.Event_QuestionAnswered{QuestionAnswered: &v1.QuestionAnswered{ // 352
				QuestionId: "q-cross-350",
				Answers:    []*v1.QuestionAnswer{{QuestionId: "q1", Answers: []string{"Yes"}}},
			}}})
			emit(nil, &v1.Event{Kind: &v1.Event_ToolCall{ToolCall: &v1.ToolCall{ // 353
				CallId:       "bg-across-350",
				Title:        "long build",
				Kind:         v1.ToolKind_TOOL_KIND_COMMAND,
				ItemType:     "Bash",
				Status:       "completed",
				Background:   v1.ToolBackground_TOOL_BACKGROUND_STILL_RUNNING,
				BackgroundId: "bg-id-1",
			}}})
			inTokens += 5000
			outTokens += 1200
			emit(nil, &v1.Event{Kind: &v1.Event_TokenUsage{TokenUsage: &v1.TokenUsage{ // 354
				InputTokens:     inTokens,
				OutputTokens:    outTokens,
				LastTotalTokens: 64000,
				ContextWindow:   200000,
			}}})
			emit(nil, &v1.Event{Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{ // 355
				Outcome:    v1.TurnOutcome_TURN_OUTCOME_COMPLETED,
				DurationMs: 5500,
			}}})
			continue
		}

		// Final tail around 590..600 (covering split K=599!).
		if remaining <= 10 {
			switch seq {
			case 590:
				emit(clientOrigin("dev-a", "req-unsent"), &v1.Event{Kind: &v1.Event_InputState{InputState: &v1.InputState{
					RequestId: "req-unsent",
					Status:    v1.InputStatus_INPUT_STATUS_CANCELED,
					Reason:    "exited",
					Text:      "canceled on exit",
				}}})
			case 591:
				emit(clientOrigin("dev-a", "req-failed"), &v1.Event{Kind: &v1.Event_InputState{InputState: &v1.InputState{
					RequestId: "req-failed",
					Status:    v1.InputStatus_INPUT_STATUS_FAILED,
					Reason:    "tmux_dead",
					Text:      "failed send",
				}}})
			case 592:
				emit(nil, &v1.Event{Kind: &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}})
			case 593:
				emit(localOrigin(), &v1.Event{Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "typed in terminal"}}})
			case 594:
				emit(clientOrigin("dev-b", "req-held"), &v1.Event{Kind: &v1.Event_InputState{InputState: &v1.InputState{
					RequestId: "req-held",
					Status:    v1.InputStatus_INPUT_STATUS_HELD_BY_CLI,
					Mode:      v1.SendMode_SEND_MODE_STEER,
					Text:      "held steer message",
				}}})
			case 595:
				emit(clientOrigin("dev-a", "req-pending-q"), &v1.Event{Kind: &v1.Event_InputState{InputState: &v1.InputState{
					RequestId: "req-pending-q",
					Status:    v1.InputStatus_INPUT_STATUS_QUEUED,
					Mode:      v1.SendMode_SEND_MODE_QUEUE,
					Paused:    true,
					Text:      "paused queued message",
				}}})
			case 596:
				emit(nil, &v1.Event{Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{
					CallId:      "tail-running-call",
					Title:       "rm -rf /tmp/test",
					Kind:        v1.ToolKind_TOOL_KIND_COMMAND,
					ItemType:    "Bash",
					Input:       "rm -rf /tmp/test",
					InputDigest: "tail-digest",
				}}})
			case 597:
				emit(nil, &v1.Event{Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{
					ApprovalId:  "tail-approval",
					ToolName:    "Bash",
					Command:     "rm -rf /tmp/test",
					InputDigest: "tail-digest",
				}}})
			case 598:
				emit(nil, &v1.Event{Kind: &v1.Event_QuestionAsked{QuestionAsked: &v1.QuestionAsked{
					QuestionId: "tail-question",
					Questions:  []*v1.Question{{Id: "tq", Text: "Confirm?"}},
				}}})
			case 599:
				inTokens += 3300
				outTokens += 770
				emit(nil, &v1.Event{Kind: &v1.Event_TokenUsage{TokenUsage: &v1.TokenUsage{
					InputTokens:     inTokens,
					OutputTokens:    outTokens,
					LastTotalTokens: 92000,
					ContextWindow:   200000,
				}}})
			default:
				emit(nil, &v1.Event{Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "filler"}}})
			}
			continue
		}

		// Standard multi-event mini-turn filler (9 events per cycle).
		if (seq+9 <= 195) || (seq > 206 && seq+9 <= 343) || (seq > 355 && seq+9 <= 590) {
			turnIdx := int(seq)
			reqID := fmt.Sprintf("req-%d", turnIdx)
			callID := fmt.Sprintf("call-%d", turnIdx)
			digest := fmt.Sprintf("unique-digest-%d", turnIdx)
			if turnIdx%18 == 0 {
				digest = "ambiguous-repeated-digest"
			}
			emit(clientOrigin("dev-a", reqID), &v1.Event{Kind: &v1.Event_InputState{InputState: &v1.InputState{
				RequestId: reqID,
				Status:    v1.InputStatus_INPUT_STATUS_SUBMITTED,
				Text:      fmt.Sprintf("prompt %d", turnIdx),
			}}})
			emit(clientOrigin("dev-a", reqID), &v1.Event{Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{
				RequestId: reqID,
				Text:      fmt.Sprintf("prompt %d", turnIdx),
			}}})
			emit(nil, &v1.Event{Kind: &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}})
			emit(nil, &v1.Event{Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{
				ApprovalId:  fmt.Sprintf("ap-%d", turnIdx),
				ToolName:    "Bash",
				Command:     fmt.Sprintf("cmd %d", turnIdx),
				InputDigest: digest,
			}}})
			emit(clientOrigin("dev-a", ""), &v1.Event{Kind: &v1.Event_ApprovalResolved{ApprovalResolved: &v1.ApprovalResolved{
				ApprovalId: fmt.Sprintf("ap-%d", turnIdx),
				Decision:   v1.ApprovalDecision_APPROVAL_DECISION_ALLOW,
			}}})
			emit(nil, &v1.Event{Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{
				CallId:      callID,
				Title:       fmt.Sprintf("cmd %d", turnIdx),
				Kind:        v1.ToolKind_TOOL_KIND_COMMAND,
				ItemType:    "Bash",
				InputDigest: digest,
			}}})
			emit(nil, &v1.Event{Kind: &v1.Event_ToolCall{ToolCall: &v1.ToolCall{
				CallId:      callID,
				Title:       fmt.Sprintf("cmd %d", turnIdx),
				Kind:        v1.ToolKind_TOOL_KIND_COMMAND,
				ItemType:    "Bash",
				InputDigest: digest,
				Status:      "completed",
			}}})
			inTokens += 1100
			outTokens += 250
			emit(nil, &v1.Event{Kind: &v1.Event_TokenUsage{TokenUsage: &v1.TokenUsage{
				InputTokens:     inTokens,
				OutputTokens:    outTokens,
				LastTotalTokens: 30000 + (inTokens % 90000),
				ContextWindow:   200000,
			}}})
			emit(nil, &v1.Event{Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{
				Outcome:    v1.TurnOutcome_TURN_OUTCOME_COMPLETED,
				DurationMs: 2500,
			}}})
			continue
		}

		emit(nil, &v1.Event{Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{
			Text: fmt.Sprintf("assistant note at %d", seq+1),
		}}})
	}

	return events, activePlanSeq
}

func TestGoldenSnapshotEquivalence600Events(t *testing.T) {
	events, activePlanSeq := buildRich600Session()
	if len(events) != 600 || events[599].Seq != 600 {
		t.Fatalf("expected 600 contiguous events, got len=%d lastSeq=%d", len(events), events[len(events)-1].Seq)
	}
	if activePlanSeq != 348 {
		t.Fatalf("expected activePlanSeq=348, got %d", activePlanSeq)
	}

	for _, agent := range []v1.Agent{v1.Agent_AGENT_CLAUDE, v1.Agent_AGENT_CODEX} {
		t.Run(agent.String(), func(t *testing.T) {
			fullReducer := sessionproj.NewReducer(agent)
			fullReducer.Append(events)
			wantFull := fullReducer.Snapshot()

			// Sanity-check that our 600-event golden trace exercised all required categories!
			if len(wantFull.Tools) == 0 || !wantFull.Tools[0].AwaitingApproval {
				t.Fatalf("expected active running tool awaiting approval in golden trace: %+v", wantFull.Tools)
			}
			if wantFull.CompletedAt[197] != 203 || wantFull.CompletedAt[345] != 353 {
				t.Fatalf("expected cross-K tool completions (197->203, 345->353), got %v", wantFull.CompletedAt)
			}
			if wantFull.ApprovalCallIds[203] != "ap-cross-200" {
				t.Fatalf("expected cross-K digest match at 203 -> ap-cross-200, got %v", wantFull.ApprovalCallIds)
			}
			if wantFull.Compactions[200] == nil || wantFull.Compactions[200].BeforePercent == nil || wantFull.Compactions[200].AfterPercent == nil {
				t.Fatalf("expected completed cross-K compaction at 200, got %+v", wantFull.Compactions[200])
			}
			if wantFull.TerminalChanges[205] == nil || len(wantFull.TerminalChanges[205].Changes) == 0 {
				t.Fatalf("expected terminal model override at 205, got %+v", wantFull.TerminalChanges)
			}
			if len(wantFull.Approvals) != 1 || len(wantFull.Questions) != 1 || len(wantFull.PendingInputs) != 2 || len(wantFull.Unsent) != 1 {
				t.Fatalf("unexpected pending items: approvals=%d questions=%d pendingInputs=%d unsent=%d",
					len(wantFull.Approvals), len(wantFull.Questions), len(wantFull.PendingInputs), len(wantFull.Unsent))
			}

			live := &v1.LiveSnapshot{
				Session: &v1.Session{
					Id:       "sess-golden-600",
					LastSeq:  600,
					PlanOpen: true,
				},
				PlanEventSeq:   activePlanSeq, // seq 348 <= K for K=350, K=599!
				PlanScreenHash: bytes.Repeat([]byte{0x42}, 32),
				PlanScreen:     "fallback screen should NOT be used when PlanProposed(348) is in snapshot",
				Running:        true,
				Actions: []*v1.Event{
					events[596], // ApprovalRequested at 597
					events[597], // QuestionAsked at 598
					events[593], // Held input at 594
					events[594], // Queued input at 595
				},
			}
			wantLive := sessionproj.CurrentActions(wantFull, live, events)
			if wantLive.Plan == nil || wantLive.Plan.Text != "# Step-by-Step Plan\n1. Snapshot state\n2. Paginate upward" {
				t.Fatalf("expected live plan resolved from seq 348, got %+v", wantLive.Plan)
			}

			for _, splitK := range []int{200, 350, 599} {
				t.Run(fmt.Sprintf("K=%d", splitK), func(t *testing.T) {
					prefixReducer := sessionproj.NewReducer(agent)
					prefixReducer.Append(events[:splitK])
					exported := prefixReducer.ExportSnapshot(uint64(splitK))
					if exported.ThroughSeq != uint64(splitK) {
						t.Fatalf("ThroughSeq = %d, want %d", exported.ThroughSeq, splitK)
					}

					// Round-trip through protobuf wire bytes exactly as E2EE envelope sealing/opening does.
					wireBytes, err := proto.Marshal(exported)
					if err != nil {
						t.Fatalf("proto.Marshal snapshot: %v", err)
					}
					var decoded v1.SessionHistorySnapshot
					if err := proto.Unmarshal(wireBytes, &decoded); err != nil {
						t.Fatalf("proto.Unmarshal snapshot: %v", err)
					}

					resumed := sessionproj.FromSnapshot(agent, &decoded)
					resumed.Append(events[splitK:])
					gotState := resumed.Snapshot()

					assertStatesEqual(t, fmt.Sprintf("agent=%s K=%d Snapshot", agent, splitK), gotState, wantFull)

					// Also verify CurrentActions when client ONLY holds tail events (splitK+1..600]!
					tailOnly := events[splitK:]
					gotLive := sessionproj.CurrentActions(gotState, live, tailOnly)
					assertStatesEqual(t, fmt.Sprintf("agent=%s K=%d CurrentActions(tailOnly)", agent, splitK), gotLive, wantLive)
				})
			}
		})
	}
}
