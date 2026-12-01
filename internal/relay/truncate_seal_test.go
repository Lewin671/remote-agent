package relay

import (
	"context"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/eventview"
	"google.golang.org/protobuf/proto"
	"strings"
	"testing"
)

func TestSealEventFitsIrreducibleStructure(t *testing.T) {
	q := &pb.Question{Id: "q"}
	for range 4000 {
		q.Options = append(q.Options, &pb.QuestionOption{Label: strings.Repeat("private-label", 30)})
	}
	e := &pb.Event{Seq: 7, SessionId: "session", Kind: &pb.Event_QuestionAsked{QuestionAsked: &pb.QuestionAsked{QuestionId: "call", Questions: []*pb.Question{q}}}}
	before := proto.CloneOf(e)
	c := &conn{acct: &Account{DeviceID: "machine"}}
	initializeTestSecurity(t, c)
	key := make([]byte, 32)
	env, err := c.sealEvent(context.Background(), key, "session", e)
	if err != nil || proto.Size(env) > 1<<20 {
		t.Fatalf("skeleton upload: %v", err)
	}
	got := &pb.Event{}
	if _, err := openTestSecureMessage(c, key, env, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_EVENT, SessionId: "session", Seq: 7}, got); err != nil {
		t.Fatal(err)
	}
	if got.GetQuestionAsked() == nil || got.GetQuestionAsked().QuestionId != "call" || !eventview.IsSkeleton(got) || !proto.Equal(e, before) {
		t.Fatal("skeleton lost identity, marker or original log")
	}
}

func TestSealEventPreservesOversizedQuestion(t *testing.T) {
	e := &pb.Event{Seq: 7, SessionId: "session", Kind: &pb.Event_QuestionAsked{QuestionAsked: &pb.QuestionAsked{QuestionId: "call", Questions: []*pb.Question{{Id: "q", Text: strings.Repeat("长", 1<<20), Options: []*pb.QuestionOption{{Label: "A"}, {Label: "B"}}}}}}}
	key := make([]byte, 32)
	c := &conn{acct: &Account{DeviceID: "machine"}}
	initializeTestSecurity(t, c)
	env, err := c.sealEvent(context.Background(), key, "session", e)
	if err != nil {
		t.Fatal(err)
	}
	got := &pb.Event{}
	if _, err := openTestSecureMessage(c, key, env, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_EVENT, MachineId: c.acct.DeviceID, SessionId: "session", Seq: 7, Sender: c.acct.DeviceID}, got); err != nil {
		t.Fatal(err)
	}
	q := got.GetQuestionAsked()
	if q == nil || q.QuestionId != "call" || got.Seq != 7 || !strings.HasSuffix(q.Questions[0].Text, eventview.TruncatedNote) || q.Questions[0].Options[1].Label != "B" {
		t.Fatal("encrypted question lost")
	}
}

func TestMaybeBuildSessionSnapshotAdvancesStrideOnOversizedSnapshot(t *testing.T) {
	c := &conn{acct: &Account{DeviceID: "machine"}}
	initializeTestSecurity(t, c)
	key := make([]byte, 32)
	r := &Relay{}
	st := r.snapshotState("sess-oversized", pb.Agent_AGENT_CLAUDE)

	// Populate incompressible high-entropy ForkSourceTitles so the deflated+sealed snapshot exceeds 1 MiB (uploadBytes).
	rng := uint64(0x9e3779b97f4a7c15)
	incompressible := func(n int) string {
		const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
		buf := make([]byte, n)
		for i := range buf {
			rng ^= rng << 13
			rng ^= rng >> 7
			rng ^= rng << 17
			buf[i] = alphabet[rng&63]
		}
		return string(buf)
	}
	for seq := uint64(1); seq <= snapshotMinSeq; seq++ {
		var ev *pb.Event
		if seq <= 50 {
			ev = &pb.Event{
				Seq: seq,
				Kind: &pb.Event_SessionForked{
					SessionForked: &pb.SessionForked{
						SourceSessionId: incompressible(24),
						SourceTitle:     incompressible(32 * 1024),
					},
				},
			}
		} else {
			ev = &pb.Event{
				Seq:  seq,
				Kind: &pb.Event_TurnEnded{TurnEnded: &pb.TurnEnded{Outcome: pb.TurnOutcome_TURN_OUTCOME_COMPLETED}},
			}
		}
		st.reducer.Append([]*pb.Event{ev})
		st.reducedThrough = seq
	}
	st.pendingTurnEnd = true

	env, snapSeq := c.maybeBuildSessionSnapshot(key, "sess-oversized", st, snapshotMinSeq)
	if env != nil || snapSeq != 0 {
		t.Fatalf("expected oversized (>1 MiB) snapshot to be skipped, got size=%d seq=%d", proto.Size(env), snapSeq)
	}
	if st.lastSnapshotSeq != snapshotMinSeq || st.pendingTurnEnd {
		t.Fatalf("expected oversized snapshot to advance lastSnapshotSeq=%d and clear pendingTurnEnd, got last=%d pending=%v",
			snapshotMinSeq, st.lastSnapshotSeq, st.pendingTurnEnd)
	}

	// Next small event batch must NOT re-export/seal the oversized snapshot before the next stride.
	nextSeq := uint64(snapshotMinSeq + 1)
	st.reducer.Append([]*pb.Event{{Seq: nextSeq, Kind: &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Text: "small"}}}})
	st.reducedThrough = nextSeq
	if env2, seq2 := c.maybeBuildSessionSnapshot(key, "sess-oversized", st, nextSeq); env2 != nil || seq2 != 0 {
		t.Fatalf("expected no snapshot retry at seq=%d, got seq=%d", nextSeq, seq2)
	}
}
