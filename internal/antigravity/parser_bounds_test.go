package antigravity

import (
	"fmt"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestParserMapsAreBoundedWithFIFOEviction(t *testing.T) {
	p := NewParser()
	total := parserMapLimit + 250

	for i := range total {
		id := fmt.Sprintf("id-%04d", i)
		p.report(id)
		p.noteAnsweredPlan(id)
		path := fmt.Sprintf("/tmp/artifacts/file-%04d.md", i)
		p.noteArtifact(path, i%2 == 0)
		p.notePlanMessage(fmt.Sprintf("[Approved] file-%04d.md", i))
	}

	if p.reported.Len() != parserMapLimit {
		t.Fatalf("reported len=%d, want %d", p.reported.Len(), parserMapLimit)
	}
	if p.answeredPlans.Len() != parserMapLimit {
		t.Fatalf("answeredPlans len=%d, want %d", p.answeredPlans.Len(), parserMapLimit)
	}
	if p.artifacts.Len() != parserMapLimit || len(p.artifactDecisions) != parserMapLimit {
		t.Fatalf("artifacts=%d artifactDecisions=%d, want %d", p.artifacts.Len(), len(p.artifactDecisions), parserMapLimit)
	}
	if len(p.planMessages) != parserMapLimit {
		t.Fatalf("planMessages len=%d, want %d", len(p.planMessages), parserMapLimit)
	}

	// Oldest entries must be evicted; newest entries must remain for live dedup.
	oldEv := &pb.Event{Kind: &pb.Event_QuestionAsked{QuestionAsked: &pb.QuestionAsked{QuestionId: "id-0000"}}}
	newEv := &pb.Event{Kind: &pb.Event_QuestionAsked{QuestionAsked: &pb.QuestionAsked{QuestionId: fmt.Sprintf("id-%04d", total-1)}}}
	if p.Reported(oldEv) {
		t.Fatal("expected oldest reported ID to be evicted")
	}
	if !p.Reported(newEv) {
		t.Fatal("expected recent reported ID to remain suppressed")
	}
	if _, ok := p.artifactDecisions["/tmp/artifacts/file-0000.md"]; ok {
		t.Fatal("expected oldest artifactDecision to be evicted alongside artifact")
	}
	newestPath := fmt.Sprintf("/tmp/artifacts/file-%04d.md", total-1)
	if _, ok := p.artifactDecisions[newestPath]; !ok {
		t.Fatal("expected newest artifactDecision to be retained")
	}
	if p.answeredPlans.Has("id-0000") || !p.answeredPlans.Has(fmt.Sprintf("id-%04d", total-1)) {
		t.Fatal("unexpected answeredPlans FIFO retention")
	}
}
