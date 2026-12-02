package eventlog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestOpenWithVisitorMatchesEachAndDropsTornBatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Write > cacheEvents events including multi-event batches so both cached and uncached ranges are exercised.
	const total = cacheEvents + 40
	for i := 1; i <= total; i += 2 {
		batch := []*pb.Event{
			{Kind: &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Text: fmt.Sprintf("msg-%d", i)}}},
			{Kind: &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Text: fmt.Sprintf("msg-%d", i+1)}}},
		}
		if err := l.Append("sess", batch, "/tmp/rollout.jsonl", int64(i*10)); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	// Append a partial multi-event batch (first record complete with More=true, second line torn without newline).
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	tornBatch := fmt.Sprintf(
		"{\"more\":true,\"event\":{\"seq\":\"%d\",\"sessionId\":\"sess\",\"agentMessage\":{\"text\":\"dropped-1\"}}}\n{\"event\":{\"seq\":\"%d\",\"sessionId\":\"se",
		total+1, total+2,
	)
	if _, err := f.WriteString(tornBatch); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	var visited []uint64
	var texts []string
	reopened, err := OpenWithVisitor(path, func(e *pb.Event) error {
		visited = append(visited, e.Seq)
		texts = append(texts, e.GetAgentMessage().GetText())
		return nil
	})
	if err != nil {
		t.Fatalf("OpenWithVisitor failed: %v", err)
	}
	defer reopened.Close()

	if len(visited) != total {
		t.Fatalf("visited %d events, want %d (torn batch must not be visited)", len(visited), total)
	}
	var eachSeqs []uint64
	if err := reopened.Each(func(e *pb.Event) { eachSeqs = append(eachSeqs, e.Seq) }); err != nil {
		t.Fatal(err)
	}
	if len(eachSeqs) != len(visited) {
		t.Fatalf("Each=%d visited=%d", len(eachSeqs), len(visited))
	}
	for i := range visited {
		if visited[i] != eachSeqs[i] || visited[i] != uint64(i+1) {
			t.Fatalf("mismatch at %d: visited=%d each=%d", i, visited[i], eachSeqs[i])
		}
		want := fmt.Sprintf("msg-%d", i+1)
		if texts[i] != want {
			t.Fatalf("text[%d]=%q, want %q", i, texts[i], want)
		}
	}
}

func TestOpenWithVisitorPropagatesError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Append("sess", []*pb.Event{
		{Kind: &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Text: "one"}}},
		{Kind: &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Text: "two"}}},
	}, "", 0); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	sentinel := errors.New("stop visitor")
	gotLog, err := OpenWithVisitor(path, func(e *pb.Event) error {
		if e.Seq == 2 {
			return sentinel
		}
		return nil
	})
	if !errors.Is(err, sentinel) || gotLog != nil {
		t.Fatalf("expected sentinel error and nil log, got log=%v err=%v", gotLog, err)
	}
}
