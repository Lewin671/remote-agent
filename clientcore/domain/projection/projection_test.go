package projection

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func stdEventToLite(t testing.TB, raw json.RawMessage) *v1.Event {
	t.Helper()
	var ev v1.Event
	if err := protojson.Unmarshal(raw, &ev); err != nil {
		t.Fatal(err)
	}
	return &ev
}

func stdLiveToLite(t testing.TB, raw json.RawMessage) *v1.LiveSnapshot {
	t.Helper()
	var snap v1.LiveSnapshot
	if err := protojson.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	return &snap
}

func normalizeForVectors(s *State) map[string]any {
	seqs := func(xs []uint64) []string {
		cp := slices.Clone(xs)
		slices.Sort(cp)
		out := make([]string, len(cp))
		for i, v := range cp {
			out[i] = strconv.FormatUint(v, 10)
		}
		return out
	}

	approvals := make([]string, len(s.Approvals))
	for i, a := range s.Approvals {
		approvals[i] = a.ApprovalId
	}

	resolved := make(map[string]any, len(s.Resolved))
	for id, r := range s.Resolved {
		resolved[id] = float64(r.Decision)
	}

	questions := make([]string, len(s.Questions))
	for i, q := range s.Questions {
		questions[i] = q.QuestionId
	}

	answered := make(map[string]any, len(s.Answered))
	for id, a := range s.Answered {
		ans := make([]any, len(a.Answers))
		for i, v := range a.Answers {
			ans[i] = v
		}
		answered[id] = ans
	}

	inputs := make([]any, len(s.Inputs))
	accepted := make(map[string]any)
	failures := make(map[string]any)
	for i, in := range s.Inputs {
		var stage int32
		if in.Accepted != nil && in.Accepted.Stage != v1.InputStage_INPUT_STAGE_UNSPECIFIED {
			stage = int32(in.Accepted.Stage)
		} else if in.Detail != nil {
			stage = int32(in.Detail.Stage)
		}
		var mode int32
		var paused bool
		if in.Detail != nil {
			mode = int32(in.Detail.Mode)
			paused = in.Detail.Paused
		}
		inputs[i] = map[string]any{
			"id":     in.RequestId,
			"status": float64(in.Status),
			"stage":  float64(stage),
			"mode":   float64(mode),
			"paused": paused,
		}
		if in.Accepted != nil {
			imgs := make([]any, len(in.Accepted.ImageIds))
			for j, img := range in.Accepted.ImageIds {
				imgs[j] = img
			}
			var originKind int32
			if in.Accepted.Origin != nil {
				originKind = int32(in.Accepted.Origin.Kind)
			}
			accepted[in.RequestId] = map[string]any{
				"text":   in.Accepted.Text,
				"images": imgs,
				"origin": float64(originKind),
			}
		}
		if in.FailureReason != nil {
			failures[in.RequestId] = *in.FailureReason
		}
	}

	queue := make([]string, len(s.PendingInputs))
	for i, p := range s.PendingInputs {
		queue[i] = p.RequestId
	}

	var plan any
	if s.Plan != nil {
		plan = s.Plan.Text
	}

	unsent := make([]string, len(s.Unsent))
	for i, u := range s.Unsent {
		unsent[i] = u.RequestId
	}
	slices.Sort(unsent)

	runningToolsSeqs := make([]uint64, len(s.Tools))
	for i, t := range s.Tools {
		runningToolsSeqs[i] = t.Seq
	}

	noResultSet := make(map[uint64]struct{}, len(s.NoResultSeqs))
	for _, seq := range s.NoResultSeqs {
		noResultSet[seq] = struct{}{}
	}
	var interrupted []uint64
	for _, seq := range s.UnfinishedSeqs {
		if _, ok := noResultSet[seq]; !ok {
			interrupted = append(interrupted, seq)
		}
	}

	completed := make(map[string]any, len(s.CompletedAt))
	for start, end := range s.CompletedAt {
		completed[strconv.FormatUint(start, 10)] = strconv.FormatUint(end, 10)
	}

	bgSeqs := make([]uint64, len(s.Background))
	for i, b := range s.Background {
		bgSeqs[i] = b.Tool.Seq
	}

	compactions := make(map[string]any, len(s.Compactions))
	for seq, c := range s.Compactions {
		var before, after any
		if c.BeforePercent != nil {
			before = float64(*c.BeforePercent)
		}
		if c.AfterPercent != nil {
			after = float64(*c.AfterPercent)
		}
		compactions[strconv.FormatUint(seq, 10)] = []any{before, after}
	}

	tcSeqs := make([]uint64, 0, len(s.TerminalChanges))
	for seq := range s.TerminalChanges {
		tcSeqs = append(tcSeqs, seq)
	}

	merged := make([]string, 0, len(s.ApprovalCallIds))
	callDecisions := make([]uint64, 0, len(s.ApprovalCallIds))
	for callSeq, approvalID := range s.ApprovalCallIds {
		callDecisions = append(callDecisions, callSeq)
		merged = append(merged, approvalID)
	}
	slices.Sort(merged)

	toAnySlice := func(xs []string) []any {
		out := make([]any, len(xs))
		for i, x := range xs {
			out[i] = x
		}
		return out
	}

	return map[string]any{
		"running":          s.Running,
		"approvals":        toAnySlice(approvals),
		"resolved":         resolved,
		"questions":        toAnySlice(questions),
		"answered":         answered,
		"inputs":           inputs,
		"accepted":         accepted,
		"failures":         failures,
		"queue":            toAnySlice(queue),
		"plan":             plan,
		"unsent":           toAnySlice(unsent),
		"local":            toAnySlice(seqs(s.TypedLocallySeqs)),
		"runningTools":     toAnySlice(seqs(runningToolsSeqs)),
		"unknownTools":     toAnySlice(seqs(s.UnfinishedSeqs)),
		"interruptedTools": toAnySlice(seqs(interrupted)),
		"completed":        completed,
		"background":       toAnySlice(seqs(bgSeqs)),
		"compactions":      compactions,
		"terminalChanges":  toAnySlice(seqs(tcSeqs)),
		"merged":           toAnySlice(merged),
		"callDecisions":    toAnySlice(seqs(callDecisions)),
	}
}

func TestSharedProjectionVectors(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "projection", "vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Version int `json:"projectionVersion"`
		Vectors []struct {
			Name         string            `json:"name"`
			Agent        int32             `json:"agent"`
			Events       []json.RawMessage `json:"events"`
			Cuts         []int             `json:"cuts"`
			Observations []struct {
				Through string         `json:"through"`
				State   map[string]any `json:"state"`
				History *struct {
					AsyncQuestions []string `json:"asyncQuestions"`
				} `json:"history"`
			} `json:"observations"`
		} `json:"vectors"`
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	if corpus.Version != 1 || len(corpus.Vectors) == 0 {
		t.Fatalf("unexpected corpus version %d", corpus.Version)
	}

	for _, v := range corpus.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			events := make([]*v1.Event, len(v.Events))
			for i, raw := range v.Events {
				events[i] = stdEventToLite(t, raw)
			}
			agent := v1.Agent(v.Agent)
			for _, obs := range v.Observations {
				through, err := strconv.Atoi(obs.Through)
				if err != nil {
					t.Fatal(err)
				}
				prefix := events[:through]
				got := normalizeForVectors(Derive(prefix, agent))
				if !reflect.DeepEqual(obs.State, got) {
					t.Fatalf("through %d full replay mismatch:\ngot:  %#v\nwant: %#v", through, got, obs.State)
				}
				if obs.History != nil {
					var asyncSeqs []string
					for _, e := range prefix {
						if qa := e.GetQuestionAsked(); qa != nil && qa.Async {
							asyncSeqs = append(asyncSeqs, strconv.FormatUint(e.Seq, 10))
						}
					}
					if asyncSeqs == nil {
						asyncSeqs = []string{}
					}
					if !slices.Equal(obs.History.AsyncQuestions, asyncSeqs) {
						t.Fatalf("asyncQuestions mismatch: got %v, want %v", asyncSeqs, obs.History.AsyncQuestions)
					}
				}
				for _, cut := range v.Cuts {
					if cut > len(prefix) {
						continue
					}
					r := NewReducer(agent)
					r.Append(prefix[:cut])
					heldSnap := r.Snapshot()
					heldNorm := normalizeForVectors(heldSnap)

					proj := NewProjection()
					proj.Update(prefix[:cut], agent)

					r.Append(prefix[cut:])
					afterNorm := normalizeForVectors(r.Snapshot())
					if !reflect.DeepEqual(obs.State, afterNorm) {
						t.Fatalf("through %d cut %d reducer mismatch:\ngot:  %#v\nwant: %#v", through, cut, afterNorm, obs.State)
					}
					projAfter := normalizeForVectors(proj.Update(prefix, agent))
					if !reflect.DeepEqual(obs.State, projAfter) {
						t.Fatalf("through %d cut %d projection mismatch:\ngot:  %#v\nwant: %#v", through, cut, projAfter, obs.State)
					}
					if !reflect.DeepEqual(heldNorm, normalizeForVectors(heldSnap)) {
						t.Fatalf("cut %d mutated earlier snapshot", cut)
					}
				}
			}
		})
	}
}

func TestSharedLiveInputVectors(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "projection", "live-inputs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Version int `json:"projectionVersion"`
		Vectors []struct {
			Name     string            `json:"name"`
			History  []json.RawMessage `json:"history"`
			Live     json.RawMessage   `json:"live"`
			Expected []any             `json:"expected"`
		} `json:"vectors"`
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	for _, v := range corpus.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			events := make([]*v1.Event, len(v.History))
			for i, raw := range v.History {
				events[i] = stdEventToLite(t, raw)
			}
			live := stdLiveToLite(t, v.Live)

			r := NewReducer(DefaultAgent)
			r.Append(events)
			states := []*State{
				CurrentActions(Derive(events, DefaultAgent), live, events),
				r.CurrentActions(live),
			}
			for idx, st := range states {
				if st.Plan != nil {
					t.Fatalf("case %d: expected nil plan, got %v", idx, st.Plan)
				}
				actual := make([]any, len(st.Inputs))
				for i, in := range st.Inputs {
					var stage, mode int32
					var paused bool
					if in.Detail != nil {
						if in.Accepted != nil && in.Accepted.Stage != v1.InputStage_INPUT_STAGE_UNSPECIFIED {
							stage = int32(in.Accepted.Stage)
						} else {
							stage = int32(in.Detail.Stage)
						}
						mode = int32(in.Detail.Mode)
						paused = in.Detail.Paused
					}
					var text string
					imgs := []any{}
					files := []any{}
					var originKind int32
					var originDevice string
					if in.Accepted != nil {
						text = in.Accepted.Text
						imgs = make([]any, len(in.Accepted.ImageIds))
						for j, img := range in.Accepted.ImageIds {
							imgs[j] = img
						}
						files = make([]any, len(in.Accepted.Files))
						for j, f := range in.Accepted.Files {
							files[j] = map[string]any{
								"fileId":    f.FileId,
								"name":      f.Name,
								"sizeBytes": strconv.FormatInt(f.SizeBytes, 10),
							}
						}
						if in.Accepted.Origin != nil {
							originKind = int32(in.Accepted.Origin.Kind)
							originDevice = in.Accepted.Origin.DeviceId
						}
					}
					actual[i] = map[string]any{
						"id":     in.RequestId,
						"status": float64(in.Status),
						"stage":  float64(stage),
						"mode":   float64(mode),
						"paused": paused,
						"text":   text,
						"images": imgs,
						"files":  files,
						"origin": map[string]any{
							"kind":     float64(originKind),
							"deviceId": originDevice,
						},
					}
				}
				if !reflect.DeepEqual(v.Expected, actual) {
					t.Fatalf("case %d mismatch:\ngot:  %#v\nwant: %#v", idx, actual, v.Expected)
				}
			}
		})
	}
}

func TestSharedSkeletonContract(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "projection", "skeletons.json"))
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Note   string            `json:"note"`
		Events []json.RawMessage `json:"events"`
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	if corpus.Note != SkeletonNote {
		t.Fatalf("note mismatch: %q", corpus.Note)
	}
	for i, raw := range corpus.Events {
		e := stdEventToLite(t, raw)
		if !IsSkeleton(e) {
			t.Fatalf("event %d (%T) not recognized as skeleton", i, e.Kind)
		}
	}
	history := []*v1.Event{
		{Seq: 1, Kind: &v1.Event_PlanProposed{PlanProposed: &v1.PlanProposed{Text: "large plan" + corpus.Note}}},
	}
	live := &v1.LiveSnapshot{
		Session:        &v1.Session{Id: "s", PlanOpen: true},
		PlanEventSeq:   1,
		PlanScreenHash: bytes.Repeat([]byte{1}, 32),
		PlanScreen:     "screen fallback",
	}
	st := CurrentActions(Derive(history, DefaultAgent), live, history)
	if st.Plan == nil || st.Plan.Text != "screen fallback" {
		t.Fatalf("expected planScreen fallback for skeleton plan, got %v", st.Plan)
	}
}

func TestAdditionalProjectionRules(t *testing.T) {
	hash32 := bytes.Repeat([]byte{1}, 32)
	events := []*v1.Event{
		{Seq: 1, Time: &timestamppb.Timestamp{Seconds: 100}, Kind: &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}},
		{Seq: 2, Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{Title: "rm -rf build", CallId: "c1", InputDigest: "d1"}}},
		{Seq: 3, Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "a1", InputDigest: "d1"}}},
		{Seq: 4, Kind: &v1.Event_PlanProposed{PlanProposed: &v1.PlanProposed{Text: "# real plan"}}},
		{Seq: 5, Kind: &v1.Event_InputState{InputState: &v1.InputState{RequestId: "r1", Status: v1.InputStatus_INPUT_STATUS_QUEUED, Text: "hi"}}},
	}

	t.Run("awaitingApprovalAndProjectionReplace", func(t *testing.T) {
		p := NewProjection()
		s1 := p.Update(events[:3], v1.Agent_AGENT_CLAUDE)
		if len(s1.Tools) != 1 || !s1.Tools[0].AwaitingApproval {
			t.Fatalf("expected tool awaiting approval, got %+v", s1.Tools)
		}
		if s2 := p.Update(events[:3], v1.Agent_AGENT_CLAUDE); s2 != s1 {
			t.Fatal("expected cached snapshot pointer on unchanged prefix and agent")
		}
		replaced := slices.Clone(events[:3])
		replaced[2] = &v1.Event{Seq: 3, Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "a2", InputDigest: "other"}}}
		s3 := p.Update(replaced, v1.Agent_AGENT_CLAUDE)
		if len(s3.Tools) != 1 || s3.Tools[0].AwaitingApproval {
			t.Fatalf("expected awaitingApproval=false after digest mismatch, got %+v", s3.Tools)
		}
		codex := Derive([]*v1.Event{
			{Seq: 1, Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{Title: "exec", CallId: "x", Input: "go test ./..."}}},
			{Seq: 2, Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "a", Command: "go test ./..."}}},
		}, v1.Agent_AGENT_CODEX)
		if len(codex.Tools) != 1 || !codex.Tools[0].AwaitingApproval {
			t.Fatalf("expected Codex command match awaitingApproval=true")
		}
	})

	t.Run("livePlanAndRunningWatermark", func(t *testing.T) {
		r := NewReducer(DefaultAgent)
		r.Append(events)
		live := &v1.LiveSnapshot{
			Session:        &v1.Session{Id: "s", LastSeq: 5, PlanOpen: true},
			PlanEventSeq:   4,
			PlanScreenHash: hash32,
			PlanScreen:     "screen",
			Running:        false,
		}
		st := r.CurrentActions(live)
		if st.Running {
			t.Fatal("expected live.Running=false to win when runningSeq <= lastSeq")
		}
		if st.Plan == nil || st.Plan.Text != "# real plan" {
			t.Fatalf("expected markdown plan text, got %v", st.Plan)
		}
		liveClosed := &v1.LiveSnapshot{
			Session:        &v1.Session{Id: "s", LastSeq: 0, PlanOpen: false},
			PlanEventSeq:   4,
			PlanScreenHash: hash32,
			PlanScreen:     "screen",
			Running:        true,
		}
		stClosed := r.CurrentActions(liveClosed)
		if stClosed.Plan != nil {
			t.Fatalf("expected nil plan when planOpen=false, got %v", stClosed.Plan)
		}
		if !stClosed.Running {
			t.Fatal("expected historical running=true when runningSeq (1) > lastSeq (0)")
		}
		if stNil := r.CurrentActions(nil); stNil.Plan != nil || len(stNil.Approvals) != 0 || len(stNil.Questions) != 0 {
			t.Fatal("expected nil live to clear pending actions")
		}
		// Answered: the plan is over at once, although the last live snapshot still shows its prompt.
		answered := append(slices.Clone(events), &v1.Event{Seq: 6, Kind: &v1.Event_PlanAnswered{PlanAnswered: &v1.PlanAnswered{}}})
		if st := CurrentActions(r.Snapshot(), live, answered); st.Plan != nil {
			t.Fatalf("expected no plan once it is answered, got %v", st.Plan)
		}
		live.PlanEventSeq = 7
		if st := CurrentActions(r.Snapshot(), live, append(answered, &v1.Event{Seq: 7, Kind: events[3].Kind})); st.Plan == nil {
			t.Fatal("expected the next plan to show after an answered one")
		}
	})

	t.Run("pendingInputDefaultSendMode", func(t *testing.T) {
		d := Derive([]*v1.Event{
			{Seq: 1, Kind: &v1.Event_InputState{InputState: &v1.InputState{RequestId: "r", Status: v1.InputStatus_INPUT_STATUS_QUEUED, Text: "go"}}},
		}, DefaultAgent)
		if len(d.PendingInputs) != 1 || d.PendingInputs[0].Mode != v1.SendMode_SEND_MODE_STEER {
			t.Fatalf("expected default STEER mode, got %+v", d.PendingInputs)
		}
	})
}

func BenchmarkDerive10K(b *testing.B) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "projection", "vectors.json"))
	if err != nil {
		b.Fatal(err)
	}
	var corpus struct {
		Vectors []struct {
			Agent  int32             `json:"agent"`
			Events []json.RawMessage `json:"events"`
		} `json:"vectors"`
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		b.Fatal(err)
	}
	var longest []*v1.Event
	var agent v1.Agent
	for _, v := range corpus.Vectors {
		if len(v.Events) > len(longest) {
			agent = v1.Agent(v.Agent)
			longest = make([]*v1.Event, len(v.Events))
			for i, raw := range v.Events {
				longest[i] = stdEventToLite(b, raw)
			}
		}
	}
	const target = 10000
	events := make([]*v1.Event, target)
	for i := 0; i < target; i++ {
		src := longest[i%len(longest)]
		cp := proto.CloneOf(src)
		cp.Seq = uint64(i + 1)
		events[i] = cp
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Derive(events, agent)
	}
}
