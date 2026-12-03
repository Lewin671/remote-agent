package relay

import (
	"testing"

	"github.com/Lewin671/remote-agent/shared/linkcore"
)

func TestDirectManagerPerPeerInboundOrderAndCrossPeerParallelism(t *testing.T) {
	m := &directManager{
		incoming:      linkcore.FairQueue[*peerInput]{Entries: 16, Bytes: 4096, PeerEntries: 8, PeerBytes: 2048},
		inFlightPeers: map[string]struct{}{},
		readWake:      make(chan struct{}, 2),
	}

	a1 := &peerInput{peer: "peer-a", raw: []byte("a1")}
	a2 := &peerInput{peer: "peer-a", raw: []byte("a2")}
	b1 := &peerInput{peer: "peer-b", raw: []byte("b1")}
	m.incoming.Push(a1.peer, a1.peer, len(a1.raw), a1)
	m.incoming.Push(a2.peer, a2.peer, len(a2.raw), a2)
	m.incoming.Push(b1.peer, b1.peer, len(b1.raw), b1)

	got1, ok := m.popIncoming()
	if !ok || got1 != a1 {
		t.Fatalf("first pop = (%v, %v), want a1", got1, ok)
	}

	// While peer-a is in-flight, a second worker must skip peer-a (preserving
	// per-peer FIFO) and pick peer-b so cross-peer parallelism is kept.
	got2, ok := m.popIncoming()
	if !ok || got2 != b1 {
		t.Fatalf("second pop while peer-a in-flight = (%v, %v), want b1", got2, ok)
	}

	// With peer-a still in-flight and only a2 queued, pop must return false rather
	// than dispatching a2 concurrently with a1.
	if got3, ok := m.popIncoming(); ok {
		t.Fatalf("unexpected concurrent pop for busy peer-a: %v", got3)
	}

	// Drain wake channel, then finish peer-a: finishIncoming must release peer-a
	// and notify readWake so a2 can be popped next.
	for len(m.readWake) > 0 {
		<-m.readWake
	}
	m.finishIncoming("peer-a")
	if len(m.readWake) == 0 {
		t.Fatal("finishIncoming did not notify readWake while queued items remain")
	}

	got4, ok := m.popIncoming()
	if !ok || got4 != a2 {
		t.Fatalf("pop after peer-a finished = (%v, %v), want a2", got4, ok)
	}
	m.finishIncoming("peer-a")
	m.finishIncoming("peer-b")
}
