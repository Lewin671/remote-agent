package peerwire

import (
	"bytes"
	"os"
	"testing"
)

func TestSenderAndBatcher(t *testing.T) {
	check := func(ok bool) {
		t.Helper()
		if !ok {
			t.Fatal("sender/batcher invariant")
		}
	}
	s := NewSender(10000)
	var rows [][]byte
	for i := 0; i < 33; i++ {
		rows = append(rows, []byte{byte(i)})
	}
	for _, r := range rows[:32] {
		check(s.Enqueue(r, 0, 10000, 1))
	}
	check(!s.Enqueue(rows[32], 0, 10000, 1))
	t0 := s.Tick(0)
	check(len(t0) == 32)
	check(len(s.Tick(499)) == 0)
	t500 := s.Tick(500)
	check(len(t500) == 32)
	t1500 := s.Tick(1500)
	check(len(t1500) == 32)
	for i := range t0 {
		check(len(t0[i]) == 1 && len(t500[i]) == 1 && len(t1500[i]) == 1 && t0[i][0] == t500[i][0] && t0[i][0] == t1500[i][0])
	}
	check(len(s.Tick(2000)) == 0)
	for _, r := range rows[:32] {
		check(s.Ack(Hash(r)))
	}
	check(s.Enqueue(rows[32], 2000, 10000, 1))
	check(len(s.Tick(2000)) == 1)
	s.Limited(Hash(rows[32]), 2000, 9000)
	check(len(s.Tick(9999)) == 0)
	check(len(s.Tick(10000)) == 0 && s.TimedOut && len(s.Pending) == 0)
	check(s.Backoff(10000, .5) == 10500)
	for i := uint64(1); i <= 1000; i++ {
		s.NetworkChanged(i)
	}
	check(s.RetryAt == 10500)
	check(s.Backoff(10500, .5) == 11500)
	p := NewSender(10000)
	check(p.Enqueue(rows[0], 0, 10000, 1))
	check(len(p.Tick(0)) == 1)
	p.Limited(Hash(rows[0]), 0, 800)
	check(len(p.Tick(500)) == 0)
	check(len(p.Tick(800)) == 1)
	check(len(p.Tick(1500)) == 1)
	p.Limited(Hash(rows[0]), 10001, 5)
	check(len(p.Tick(10001)) == 0)
	b := CandidateBatcher{Generation: 2, Deadline: 10000, Binding: 1}
	check(!b.Add([]byte{1}, 1, 0, 1))
	for i := 0; i < 64; i++ {
		check(b.Add([]byte{byte(i)}, 2, 0, 1))
	}
	check(!b.Add([]byte{65}, 2, 0, 1))
	check(len(b.Flush(49, false, 2, 1)) == 0)
	check(len(b.Flush(50, false, 2, 1)) == 4)
	check(len(b.Flush(51, true, 2, 1)) == 0)
	check(!b.Add([]byte{1}, 2, 52, 1))
}

func TestOfflineDiscoveryKeepsOriginalRetryWindow(t *testing.T) {
	s := NewSender(10000)
	raw := []byte{1, 2, 3}
	if !s.Enqueue(raw, 0, 10000, 1) || len(s.Tick(0)) != 1 {
		t.Fatal("initial send")
	}
	s.Offline()
	if len(s.Tick(500)) != 0 {
		t.Fatal("offline retried without discovery")
	}
	s.Discovered()
	if len(s.Tick(1500)) != 1 || len(s.Tick(1501)) != 1 || len(s.Tick(1502)) != 0 {
		t.Fatal("discovery changed three-attempt cap")
	}
	s.Offline()
	s.Discovered()
	if len(s.Tick(10000)) != 0 || !s.TimedOut {
		t.Fatal("discovery extended total deadline")
	}
}

func TestCandidateBatcherTrickleAndBounds(t *testing.T) {
	// 1. Typical Trickle timing: initial host burst flushes at 50ms (batch 0),
	//    subsequent STUN srflx flushes at 50ms (batch 1), batches 2 & 3 wait for 16 or end=true.
	b := CandidateBatcher{Generation: 1, Deadline: 10000, Binding: 1}
	for i := 0; i < 4; i++ {
		if !b.Add([]byte{byte(i)}, 1, 5, 1) {
			t.Fatalf("add host %d failed", i)
		}
	}
	groups := b.Flush(55, false, 1, 1)
	if len(groups) != 1 || len(groups[0]) != 4 || b.Batches != 1 || b.Count != 4 || b.Dropped != 0 {
		t.Fatalf("batch 0 host burst: groups=%d batches=%d count=%d dropped=%d", len(groups), b.Batches, b.Count, b.Dropped)
	}

	// STUN srflx arrives later at 80ms -> flushes as batch 1 at 130ms without waiting for end=true.
	if !b.Add([]byte{10}, 1, 80, 1) || !b.Add([]byte{11}, 1, 85, 1) {
		t.Fatal("add srflx failed")
	}
	groups = b.Flush(130, false, 1, 1)
	if len(groups) != 1 || len(groups[0]) != 2 || b.Batches != 2 || b.Count != 6 || b.Dropped != 0 {
		t.Fatalf("batch 1 srflx: groups=%d batches=%d count=%d dropped=%d", len(groups), b.Batches, b.Count, b.Dropped)
	}

	// Batch 2 and 3 hold until 16 candidates accumulate or end=true (no 50ms timer spin).
	if !b.Add([]byte{12}, 1, 200, 1) {
		t.Fatal("add batch 2 cand failed")
	}
	if b.Due != 0 {
		t.Fatalf("expected no 50ms timer spin on batch 2, got Due=%d", b.Due)
	}
	if got := b.Flush(300, false, 1, 1); len(got) != 0 {
		t.Fatalf("expected batch 2 to wait for 16 or end, got %d batches", len(got))
	}
	groups = b.Flush(400, true, 1, 1)
	if len(groups) != 1 || len(groups[0]) != 1 || b.Batches != 3 || b.Count != 7 || b.Dropped != 0 {
		t.Fatalf("tail flush: groups=%d batches=%d count=%d dropped=%d", len(groups), b.Batches, b.Count, b.Dropped)
	}

	// 2. Worst-case 40 candidates (1 in batch 0, 1 in batch 1, then 38 more):
	//    never panics, emits >= 34 (exact 1+1+16+16=34), counts 6 drops, End Count == emitted,
	//    and still enforces the 64-candidate hard budget.
	w := CandidateBatcher{Generation: 1, Deadline: 10000, Binding: 1}
	emitted := 0
	flushEmitted := func(now uint64, end bool) {
		for _, g := range w.Flush(now, end, 1, 1) {
			emitted += len(g)
		}
	}
	if !w.Add([]byte{0}, 1, 0, 1) {
		t.Fatal("add #1")
	}
	flushEmitted(50, false) // batch 0: 1
	if !w.Add([]byte{1}, 1, 100, 1) {
		t.Fatal("add #2")
	}
	flushEmitted(150, false) // batch 1: 1
	if w.Batches != 2 || emitted != 2 {
		t.Fatalf("expected 2 early batches with 2 emitted, got batches=%d emitted=%d", w.Batches, emitted)
	}
	for i := 2; i < 40; i++ {
		if !w.Add([]byte{byte(i)}, 1, 200+uint64(i), 1) {
			t.Fatalf("add #%d rejected unexpectedly", i+1)
		}
		if len(w.Pending) >= 16 {
			flushEmitted(200+uint64(i), false)
		}
	}
	flushEmitted(500, true)
	if w.Batches != 4 {
		t.Fatalf("expected 4 wire batches, got %d", w.Batches)
	}
	if emitted < 34 || emitted != 34 {
		t.Fatalf("expected >=34 (exact 34) emitted in worst-case 40-candidate burst, got %d", emitted)
	}
	if w.Dropped != 6 {
		t.Fatalf("expected 6 dropped candidates counted, got %d", w.Dropped)
	}
	if w.Count != emitted {
		t.Fatalf("EndCandidates Count mismatch: w.Count=%d emitted=%d", w.Count, emitted)
	}

	// 3. 64-candidate hard budget still rejects the 65th candidate even when batches are full.
	capB := CandidateBatcher{Generation: 1, Deadline: 10000, Binding: 1}
	for i := 0; i < 64; i++ {
		if !capB.Add([]byte{byte(i)}, 1, 0, 1) {
			t.Fatalf("capB add #%d failed", i+1)
		}
	}
	if capB.Add([]byte{65}, 1, 0, 1) {
		t.Fatal("65th candidate must be rejected")
	}

	// 4. End=true flushes immediately even before 50ms.
	b2 := CandidateBatcher{Generation: 1, Deadline: 10000, Binding: 1}
	if !b2.Add([]byte{1}, 1, 10, 1) {
		t.Fatal("b2 add failed")
	}
	groups = b2.Flush(15, true, 1, 1)
	if len(groups) != 1 || len(groups[0]) != 1 || !b2.Ended {
		t.Fatalf("expected immediate flush on end=true, got %d", len(groups))
	}

	// 5. Mismatched generation or binding on Flush returns nil WITHOUT corrupting
	//    Pending or Ended on the active batcher.
	b3 := CandidateBatcher{Generation: 2, Deadline: 10000, Binding: 1}
	if !b3.Add([]byte{42}, 2, 10, 1) {
		t.Fatal("b3 add failed")
	}
	if got := b3.Flush(60, true, 1, 1); got != nil {
		t.Fatalf("wrong generation flush emitted %d batches", len(got))
	}
	if got := b3.Flush(60, true, 2, 99); got != nil {
		t.Fatalf("wrong binding flush emitted %d batches", len(got))
	}
	if b3.Ended || len(b3.Pending) != 1 || b3.Due != 60 {
		t.Fatalf("mismatched flush corrupted batcher: ended=%v pending=%d due=%d", b3.Ended, len(b3.Pending), b3.Due)
	}
	if want := b3.PendingBatches(60, false, 2, 1); want != 1 {
		t.Fatalf("PendingBatches = %d, want 1", want)
	}
	if got := b3.Flush(60, false, 2, 1); len(got) != 1 || len(got[0]) != 1 {
		t.Fatalf("valid flush after mismatched flush failed: %+v", got)
	}
}

func TestBackoffDelayAndCapabilitiesHelpers(t *testing.T) {
	if got := BackoffDelay(50, 500, 0); got != 50 {
		t.Fatalf("attempt 0: %d", got)
	}
	if got := BackoffDelay(50, 500, 3); got != 400 {
		t.Fatalf("attempt 3: %d", got)
	}
	if got := BackoffDelay(50, 500, 100); got != 500 {
		t.Fatalf("overflow clamp: %d", got)
	}
	var id [16]byte
	id[0] = 7
	body := CapabilitiesBody(id, 12345)
	parsed, ok := ParseCapabilities(body)
	if !ok || !parsed.FileDownload || !parsed.EventPush || !parsed.Phase2Commands || !parsed.TerminalDirect {
		t.Fatalf("ParseCapabilities failed: ok=%v parsed=%+v", ok, parsed)
	}
}

func TestSignalOutOfOrderInvalidFrameDoesNotPoisonSeen(t *testing.T) {
	codec := fixtureCodec()
	a := fixture("c000000000000001", 1)
	b := fixture("m000000000000001", 2)
	if bytes.Compare(a.Public.ID, b.Public.ID) > 0 {
		a, b = b, a
	}
	conn := Hash([]byte("ooo-invalid-test"))[:16]
	var now uint64 = 1_700_000_000_000
	sB := newTestSignal(codec, b, a.Public, conn, 1, now)
	sB.Peer = a.Public
	sB.BootReady = true

	sdp, err := os.ReadFile("../../testdata/transport/sdp/pion-offer.sdp")
	if err != nil {
		t.Fatal(err)
	}
	info, err := InspectSDP(sdp)
	if err != nil {
		t.Fatal(err)
	}
	offerCtx := NewContext(a.Public, b.Public, conn, 1, 1, 1, now, 1, false)
	offerRaw, err := codec.seal(a, b.Public, offerCtx, 3, SDPBody(sdp), nil)
	if err != nil {
		t.Fatal(err)
	}
	// Out-of-order seq 2 with mismatched ufrag ("wrongufrag") passes preflight and buffers in Pending.
	badCandCtx := NewContext(a.Public, b.Public, conn, 1, 1, 2, now, 1, false)
	badCand := Candidate{
		Original:   []byte("candidate:1 1 UDP 2122252543 192.0.2.1 50000 typ host ufrag wrongufrag"),
		Ufrag:      []byte("wrongufrag"),
		Mid:        info.Mid,
		Generation: 1,
	}
	badCandRaw, err := codec.seal(a, b.Public, badCandCtx, 5, CandidateBody([]Candidate{badCand}, 0), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sB.Receive(badCandRaw, now); err != nil {
		t.Fatalf("buffer out-of-order seq 2: %v", err)
	}
	if _, poisoned := sB.Seen[Key(badCandCtx)]; poisoned {
		t.Fatal("buffered out-of-order frame must not be recorded in Seen before apply")
	}
	// Offer seq 1 arrives, applies seq 1, then rejects buffered invalid seq 2.
	acts, err := sB.Receive(offerRaw, now+10)
	if err == nil || len(acts) != 1 || acts[0].Type != 3 {
		t.Fatalf("expected offer applied + buffered seq 2 rejected: acts=%d err=%v", len(acts), err)
	}
	if sB.Next != 2 {
		t.Fatalf("expected Next=2 after seq 1 applied and seq 2 rejected, got %d", sB.Next)
	}
	// Now a valid seq 2 arrives and MUST succeed (not hit a permanent conflict in Seen).
	goodCandCtx := NewContext(a.Public, b.Public, conn, 1, 1, 2, now+20, 1, false)
	goodCand := Candidate{
		Original:   []byte("candidate:1 1 UDP 2122252543 192.0.2.1 50000 typ host ufrag " + string(info.Ufrag)),
		Ufrag:      info.Ufrag,
		Mid:        info.Mid,
		Generation: 1,
	}
	goodCandRaw, err := codec.seal(a, b.Public, goodCandCtx, 5, CandidateBody([]Candidate{goodCand}, 0), nil)
	if err != nil {
		t.Fatal(err)
	}
	acts, err = sB.Receive(goodCandRaw, now+20)
	if err != nil || len(acts) != 1 || acts[0].Type != 5 || sB.Next != 3 {
		t.Fatalf("valid seq 2 stalled after invalid out-of-order seq 2: acts=%d next=%d err=%v", len(acts), sB.Next, err)
	}
}
