package sessionproj

import (
	"fmt"
	"testing"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func assertPendingSummaryMatchesState(t *testing.T, label string, got PendingSummary, want *State) {
	t.Helper()
	wantHasApproval := len(want.Approvals) > 0 && want.Approvals[0] != nil
	if got.HasApproval != wantHasApproval {
		t.Fatalf("%s: HasApproval=%v, want %v", label, got.HasApproval, wantHasApproval)
	}
	if wantHasApproval {
		wa := want.Approvals[0]
		if got.Approval.ApprovalId != wa.ApprovalId || got.Approval.Seq != wa.Seq || got.Approval.Request != wa.Request {
			t.Fatalf("%s: Approval=%+v, want %+v", label, got.Approval, *wa)
		}
	}
	wantHasQuestion := len(want.Questions) > 0 && want.Questions[0] != nil
	if got.HasQuestion != wantHasQuestion {
		t.Fatalf("%s: HasQuestion=%v, want %v", label, got.HasQuestion, wantHasQuestion)
	}
	if wantHasQuestion {
		wq := want.Questions[0]
		if got.Question.QuestionId != wq.QuestionId ||
			got.Question.Seq != wq.Seq ||
			got.Question.AskedAtMs != wq.AskedAtMs ||
			got.Question.Request != wq.Request {
			t.Fatalf("%s: Question=%+v, want %+v", label, got.Question, *wq)
		}
	}
	wantHasPlan := want.Plan != nil
	if got.HasPlan != wantHasPlan {
		t.Fatalf("%s: HasPlan=%v, want %v", label, got.HasPlan, wantHasPlan)
	}
}

func TestPendingSummaryParityWithSnapshot(t *testing.T) {
	ts := func(sec int64) *timestamppb.Timestamp {
		return &timestamppb.Timestamp{Seconds: sec}
	}
	events := []*v1.Event{
		{Seq: 1, Time: ts(100), Kind: &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}},
		{Seq: 2, Time: ts(101), Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "hi"}}},
		{Seq: 3, Time: ts(102), Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{CallId: "c1", Title: "bash"}}},
		{Seq: 4, Time: ts(103), Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{
			ApprovalId: "a1", ToolName: "bash", Command: "ls",
		}}},
		{Seq: 5, Time: ts(104), Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{
			ApprovalId: "a2", ToolName: "edit", Command: "write",
		}}},
		// Update existing first approval in place (orderedMap preserves key order).
		{Seq: 6, Time: ts(105), Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{
			ApprovalId: "a1", ToolName: "bash", Command: "ls -la",
		}}},
		// Async question must not appear in pending questions.
		{Seq: 7, Time: ts(106), Kind: &v1.Event_QuestionAsked{QuestionAsked: &v1.QuestionAsked{
			QuestionId: "q-async", Async: true,
		}}},
		{Seq: 8, Time: ts(107), Kind: &v1.Event_QuestionAsked{QuestionAsked: &v1.QuestionAsked{
			QuestionId: "q1", Questions: []*v1.Question{{Id: "k1", Text: "pick"}},
		}}},
		{Seq: 9, Time: ts(108), Kind: &v1.Event_QuestionAsked{QuestionAsked: &v1.QuestionAsked{
			QuestionId: "q2", Questions: []*v1.Question{{Id: "k2", Text: "pick 2"}},
		}}},
		{Seq: 10, Time: ts(109), Kind: &v1.Event_PlanProposed{PlanProposed: &v1.PlanProposed{Text: "# Plan"}}},
		// Resolve first approval -> second becomes head.
		{Seq: 11, Time: ts(110), Kind: &v1.Event_ApprovalResolved{ApprovalResolved: &v1.ApprovalResolved{
			ApprovalId: "a1", Decision: v1.ApprovalDecision_APPROVAL_DECISION_ALLOW,
		}}},
		// Answer first question -> second becomes head.
		{Seq: 12, Time: ts(111), Kind: &v1.Event_QuestionAnswered{QuestionAnswered: &v1.QuestionAnswered{
			QuestionId: "q1",
		}}},
		// TurnEnded clears remaining questions but keeps approvals and plan.
		{Seq: 13, Time: ts(112), Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{
			Outcome: v1.TurnOutcome_TURN_OUTCOME_COMPLETED,
		}}},
		// SessionForked clears all open state.
		{Seq: 14, Time: ts(113), Kind: &v1.Event_SessionForked{SessionForked: &v1.SessionForked{
			SourceSessionId: "src", SourceTitle: "origin",
		}}},
		// Re-open approval + plan, then exit session.
		{Seq: 15, Time: ts(114), Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{
			ApprovalId: "a3", ToolName: "bash",
		}}},
		{Seq: 16, Time: ts(115), Kind: &v1.Event_PlanProposed{PlanProposed: &v1.PlanProposed{Text: "# Plan 2"}}},
		{Seq: 17, Time: ts(116), Kind: &v1.Event_SessionState{SessionState: &v1.SessionState{
			Status: v1.SessionStatus_SESSION_STATUS_EXITED,
		}}},
	}

	r := NewReducer(v1.Agent_AGENT_CODEX)
	assertPendingSummaryMatchesState(t, "empty", r.PendingSummary(), r.Snapshot())
	for _, ev := range events {
		r.AppendOne(ev)
		assertPendingSummaryMatchesState(t, fmt.Sprintf("seq-%d", ev.Seq), r.PendingSummary(), r.Snapshot())
	}

	var nilReducer *Reducer
	if ps := nilReducer.PendingSummary(); ps.HasApproval || ps.HasQuestion || ps.HasPlan {
		t.Fatalf("expected empty summary for nil reducer, got %+v", ps)
	}
}

func TestPendingSummaryFromLiveParityWithCurrentActions(t *testing.T) {
	ts := func(sec int64) *timestamppb.Timestamp {
		return &timestamppb.Timestamp{Seconds: sec}
	}
	hash32 := make([]byte, 32)
	hash32[0] = 0xab

	historyEvents := []*v1.Event{
		{Seq: 1, Time: ts(10), Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "hist-a"}}},
		{Seq: 2, Time: ts(11), Kind: &v1.Event_QuestionAsked{QuestionAsked: &v1.QuestionAsked{QuestionId: "hist-q"}}},
		{Seq: 3, Time: ts(12), Kind: &v1.Event_PlanProposed{PlanProposed: &v1.PlanProposed{Text: "hist plan"}}},
	}
	histState := Derive(historyEvents, v1.Agent_AGENT_CLAUDE)

	cases := []struct {
		name string
		live *v1.LiveSnapshot
	}{
		{name: "nil_live", live: nil},
		{name: "empty_live", live: &v1.LiveSnapshot{}},
		{
			name: "approvals_questions_and_plan",
			live: &v1.LiveSnapshot{
				Session:        &v1.Session{LastSeq: 20, PlanOpen: true},
				PlanEventSeq:   3,
				PlanScreenHash: hash32,
				PlanScreen:     "screen plan",
				Actions: []*v1.Event{
					{Seq: 10, Time: ts(50), Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "la1", Command: "echo 1"}}},
					{Seq: 11, Time: ts(51), Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "la2", Command: "echo 2"}}},
					// Duplicate ID updates head approval in place.
					{Seq: 12, Time: ts(52), Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "la1", Command: "echo 1b"}}},
					// Async question ignored.
					{Seq: 13, Time: ts(53), Kind: &v1.Event_QuestionAsked{QuestionAsked: &v1.QuestionAsked{QuestionId: "lq-async", Async: true}}},
					{Seq: 14, Time: ts(54), Kind: &v1.Event_QuestionAsked{QuestionAsked: &v1.QuestionAsked{QuestionId: "lq1", Questions: []*v1.Question{{Text: "first"}}}}},
					{Seq: 15, Time: ts(55), Kind: &v1.Event_QuestionAsked{QuestionAsked: &v1.QuestionAsked{QuestionId: "lq1", Questions: []*v1.Question{{Text: "first-updated"}}}}},
				},
			},
		},
		{
			name: "plan_missing_hash",
			live: &v1.LiveSnapshot{
				Session:        &v1.Session{LastSeq: 20, PlanOpen: true},
				PlanEventSeq:   3,
				PlanScreenHash: []byte{1, 2, 3},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := CurrentActions(histState, tc.live, historyEvents)
			got := PendingSummaryFromLive(tc.live)
			assertPendingSummaryMatchesState(t, tc.name, got, want)
		})
	}
}

func buildRichReducerForBench() *Reducer {
	r := NewReducer(v1.Agent_AGENT_CODEX)
	seq := uint64(1)
	for turn := 0; turn < 25; turn++ {
		r.AppendOne(&v1.Event{Seq: seq, Kind: &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}})
		seq++
		r.AppendOne(&v1.Event{Seq: seq, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "prompt"}}})
		seq++
		for j := 0; j < 4; j++ {
			cid := fmt.Sprintf("c-%d-%d", turn, j)
			r.AppendOne(&v1.Event{Seq: seq, Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{CallId: cid, Title: "cmd"}}})
			seq++
			r.AppendOne(&v1.Event{Seq: seq, Kind: &v1.Event_ToolCall{ToolCall: &v1.ToolCall{CallId: cid, Title: "cmd"}}})
			seq++
		}
		r.AppendOne(&v1.Event{Seq: seq, Kind: &v1.Event_TokenUsage{TokenUsage: &v1.TokenUsage{InputTokens: int64(turn * 100), OutputTokens: int64(turn * 50)}}})
		seq++
		r.AppendOne(&v1.Event{Seq: seq, Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{Outcome: v1.TurnOutcome_TURN_OUTCOME_COMPLETED}}})
		seq++
	}
	r.AppendOne(&v1.Event{Seq: seq, Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "ap-live", ToolName: "bash"}}})
	return r
}

func BenchmarkReducerPendingSummary(b *testing.B) {
	r := buildRichReducerForBench()
	b.ReportAllocs()
	b.ResetTimer()
	var sink PendingSummary
	for i := 0; i < b.N; i++ {
		sink = r.PendingSummary()
	}
	if !sink.HasApproval {
		b.Fatal("unexpected empty summary")
	}
}

func BenchmarkReducerSnapshot(b *testing.B) {
	r := buildRichReducerForBench()
	b.ReportAllocs()
	b.ResetTimer()
	var sink *State
	for i := 0; i < b.N; i++ {
		sink = r.Snapshot()
	}
	if len(sink.Approvals) == 0 {
		b.Fatal("unexpected empty snapshot")
	}
}

func TestReducerCurrentActionsSuppressesAnsweredPlan(t *testing.T) {
	hash32 := make([]byte, 32)
	hash32[0] = 0x55
	live := &v1.LiveSnapshot{
		Session:        &v1.Session{LastSeq: 2, PlanOpen: true},
		PlanEventSeq:   2,
		PlanScreenHash: hash32,
		PlanScreen:     "screen plan",
	}

	events := []*v1.Event{
		{Seq: 1, Kind: &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}},
		{Seq: 2, Kind: &v1.Event_PlanProposed{PlanProposed: &v1.PlanProposed{Text: "# Proposed Plan"}}},
	}
	r := NewReducer(v1.Agent_AGENT_CLAUDE)
	r.Append(events)

	// Before PlanAnswered, both free-function and Reducer.CurrentActions expose the plan.
	if got := r.CurrentActions(live); got.Plan == nil {
		t.Fatal("expected active plan before PlanAnswered")
	}

	// After PlanAnswered at seq > live.PlanEventSeq, both must suppress the stale live plan.
	answered := append(events, &v1.Event{Seq: 3, Kind: &v1.Event_PlanAnswered{PlanAnswered: &v1.PlanAnswered{}}})
	r.AppendOne(answered[len(answered)-1])
	freeOut := CurrentActions(r.Snapshot(), live, answered)
	methodOut := r.CurrentActions(live)
	if freeOut.Plan != nil {
		t.Fatalf("free CurrentActions kept stale plan: %+v", freeOut.Plan)
	}
	if methodOut.Plan != nil {
		t.Fatalf("Reducer.CurrentActions kept stale plan: %+v", methodOut.Plan)
	}

	// A newer live snapshot for a later plan proposed after seq 3 is NOT suppressed.
	r.AppendOne(&v1.Event{Seq: 4, Kind: &v1.Event_PlanProposed{PlanProposed: &v1.PlanProposed{Text: "# Plan 2"}}})
	live2 := &v1.LiveSnapshot{
		Session:        &v1.Session{LastSeq: 4, PlanOpen: true},
		PlanEventSeq:   4,
		PlanScreenHash: hash32,
		PlanScreen:     "screen plan 2",
	}
	if got := r.CurrentActions(live2); got.Plan == nil || got.Plan.Text != "# Plan 2" {
		t.Fatalf("newer plan suppressed unexpectedly: %+v", got.Plan)
	}

	// Reset clears lastPlanAnsweredSeq.
	r.Reset(v1.Agent_AGENT_CLAUDE)
	r.Append(events)
	if got := r.CurrentActions(live); got.Plan == nil {
		t.Fatal("Reset did not clear lastPlanAnsweredSeq")
	}
}
