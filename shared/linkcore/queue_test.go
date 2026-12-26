package linkcore

import (
	"fmt"
	"testing"
)

func TestQueueRotatesPeersAndSessions(t *testing.T) {
	q := FairQueue[string]{Entries: 64, Bytes: 4096, PeerEntries: 16, PeerBytes: 1024}
	for _, v := range []struct{ peer, flow, value string }{{"p", "a", "a1"}, {"p", "a", "a2"}, {"p", "b", "b1"}, {"q", "c", "c1"}} {
		if !q.Push(v.peer, v.flow, 1, v.value) {
			t.Fatal("push")
		}
	}
	for _, want := range []string{"a1", "c1", "b1", "a2"} {
		got, ok := q.Pop(func(string) bool { return true })
		if !ok || got != want {
			t.Fatalf("got %q want %q", got, want)
		}
	}
}

func TestQueueSkipsBlockedResourceInSamePeerFlow(t *testing.T) {
	q := FairQueue[string]{Entries: 64, Bytes: 4096, PeerEntries: 16, PeerBytes: 1024}
	q.Push("peer", "machine", 1, "quarantined")
	q.Push("peer", "machine", 1, "healthy")
	got, ok := q.Pop(func(resource string) bool { return resource != "quarantined" })
	if !ok || got != "healthy" {
		t.Fatal("quarantined resource blocked an unrelated request from the same peer")
	}
	if q.Len() != 1 {
		t.Fatal("blocked request was discarded")
	}
}

func TestQueuePopPriorityRemoveDuplicatesAndLimits(t *testing.T) {
	q := FairQueue[string]{Entries: 8, Bytes: 100, PeerEntries: 4, PeerBytes: 20, EmptyPeerException: true}
	// EmptyPeerException allows a single oversized item for an empty peer within total Bytes.
	if !q.Push("big", "f1", 50, "oversize") {
		t.Fatal("EmptyPeerException should allow first oversized item")
	}
	if q.Push("big", "f1", 1, "over-limit") {
		t.Fatal("peer over PeerBytes should reject second item")
	}
	if !q.Remove("oversize") || q.Len() != 0 || q.UsedBytes() != 0 {
		t.Fatalf("remove oversize failed: len=%d bytes=%d", q.Len(), q.UsedBytes())
	}

	// Duplicate values preserve FIFO removal order.
	if !q.Push("p1", "f1", 5, "dup") || !q.Push("p2", "f1", 5, "dup") {
		t.Fatal("push duplicates")
	}
	if !q.Remove("dup") || q.Len() != 1 || q.UsedBytes() != 5 {
		t.Fatalf("remove first dup: len=%d bytes=%d", q.Len(), q.UsedBytes())
	}
	got, ok := q.Pop(func(string) bool { return true })
	if !ok || got != "dup" || q.Len() != 0 {
		t.Fatalf("pop second dup: got=%q ok=%v len=%d", got, ok, q.Len())
	}

	// PopPriority picks minimum priority while preserving round-robin within that priority.
	q2 := FairQueue[string]{Entries: 32, Bytes: 4096, PeerEntries: 16, PeerBytes: 1024}
	pri := map[string]uint8{"p1-lo": 2, "p1-hi1": 0, "p1-hi2": 0, "p2-hi1": 0, "p2-mid": 1}
	for _, item := range []struct{ peer, flow, val string }{
		{"p1", "f1", "p1-lo"},
		{"p1", "f1", "p1-hi1"},
		{"p1", "f2", "p1-hi2"},
		{"p2", "f1", "p2-hi1"},
		{"p2", "f2", "p2-mid"},
	} {
		if !q2.Push(item.peer, item.flow, 10, item.val) {
			t.Fatal("push")
		}
	}
	for _, want := range []string{"p1-hi1", "p2-hi1", "p1-hi2", "p2-mid", "p1-lo"} {
		got, ok := q2.PopPriority(func(string) bool { return true }, func(v string) uint8 { return pri[v] })
		if !ok || got != want {
			t.Fatalf("PopPriority got %q want %q", got, want)
		}
	}
	if q2.Len() != 0 || q2.UsedBytes() != 0 {
		t.Fatalf("queue not empty: len=%d bytes=%d", q2.Len(), q2.UsedBytes())
	}
}

func BenchmarkFairQueuePushPop4096(b *testing.B) {
	peers := make([]string, 16)
	flows := make([]string, 8)
	for i := range peers {
		peers[i] = fmt.Sprintf("peer-%02d", i)
	}
	for i := range flows {
		flows[i] = fmt.Sprintf("flow-%02d", i)
	}
	b.ResetTimer()
	for range b.N {
		q := FairQueue[int]{Entries: 4096, Bytes: 32 << 20, PeerEntries: 512, PeerBytes: 4 << 20}
		for i := range 4096 {
			if !q.Push(peers[i%len(peers)], flows[(i/len(peers))%len(flows)], 1024, i) {
				b.Fatalf("push %d failed", i)
			}
		}
		for range 4096 {
			if _, ok := q.Pop(func(int) bool { return true }); !ok {
				b.Fatal("pop failed")
			}
		}
	}
}
