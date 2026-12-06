package server

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

// Clients and daemons drop a stream whose first frame is not Ready, so
// nothing pushed while a stream opens may get ahead of it.
func TestReadyPrecedesConcurrentBroadcasts(t *testing.T) {
	ts, _, _, _, _, _ := newV2Env(t)
	cpriv, cid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "")
	if err != nil {
		t.Fatal(err)
	}
	token := ts.login(t, cpriv, cid)
	h := ts.srv.hub
	acct := ts.acct()
	frame := &pb.ServerFrame{Kind: &pb.ServerFrame_DeviceRemoved{DeviceRemoved: &pb.DeviceRemoved{DeviceId: "nobody"}}}
	hasQueueRoom := func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		for p := range h.clients[acct] {
			if len(p.out) >= sendQueue/2 {
				return false
			}
		}
		return true
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				if !hasQueueRoom() {
					runtime.Gosched()
					continue
				}
				h.account(acct).broadcast(frame)
				runtime.Gosched()
			}
		}
	}()
	defer wg.Wait()
	defer close(stop)
	for range 20 {
		// stream fails the test unless the first frame is Ready.
		s := ts.stream(t, token)
		// Confirm broadcasts are arriving concurrently behind Ready.
		s.next(t, func(f *pb.ServerFrame) bool { return f.GetDeviceRemoved() != nil })
		s.ws.CloseNow()
	}
}

// A client stream must not be exposed to concurrent broadcasts while hub.add
// is still blocked in touchDevice (SQLite write); otherwise broadcasts can
// fill p.out and cancel the stream before serve() enters its write loop and
// writes Ready.
func TestClientNotExposedToBroadcastsDuringTouchDevice(t *testing.T) {
	ts := newTestServer(t)
	_, cid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "setup")
	if err != nil {
		t.Fatal(err)
	}
	h := ts.srv.hub
	acct := ts.acct()
	var dropped atomic.Bool
	p := &peer{
		dev:    &device{id: cid, account: acct, kind: pb.DeviceKind_DEVICE_KIND_CLIENT},
		out:    make(chan queuedFrame, sendQueue),
		cancel: func() { dropped.Store(true) },
	}
	h.send(p, &pb.ServerFrame{Kind: &pb.ServerFrame_Ready{Ready: &pb.Ready{ServerTimeMs: nowMs()}}})

	// Hold the single SQLite writer so touchDevice inside hub.add blocks deterministically.
	tx, err := ts.srv.store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	waitBefore := ts.srv.store.db.Stats().WaitCount
	added := make(chan struct{})
	go func() {
		defer close(added)
		h.add(p)
	}()
	for ts.srv.store.db.Stats().WaitCount == waitBefore {
		runtime.Gosched()
	}

	frame := &pb.ServerFrame{Kind: &pb.ServerFrame_DeviceRemoved{DeviceRemoved: &pb.DeviceRemoved{DeviceId: "nobody"}}}
	for range sendQueue {
		h.account(acct).broadcast(frame)
	}
	if dropped.Load() {
		t.Fatal("client was disconnected as too slow while hub.add was blocked in touchDevice")
	}
	if got := len(p.out); got != 1 {
		t.Fatalf("queued frames while hub.add blocked = %d, want 1 (Ready only)", got)
	}

	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	<-added
	defer h.remove(p)

	h.account(acct).broadcast(frame)
	first := &pb.ServerFrame{}
	if err := proto.Unmarshal((<-p.out).data, first); err != nil {
		t.Fatal(err)
	}
	if first.GetReady() == nil {
		t.Fatalf("first frame after add = %v, want Ready", first)
	}
	second := &pb.ServerFrame{}
	if err := proto.Unmarshal((<-p.out).data, second); err != nil {
		t.Fatal(err)
	}
	if second.GetDeviceRemoved() == nil {
		t.Fatalf("second frame after add = %v, want DeviceRemoved", second)
	}
}

// A PutMachine that read the machine as online must not broadcast that
// after the disconnect was broadcast: clients take the flag as it comes.
func TestOnlineStateIsBroadcastInOrder(t *testing.T) {
	t.Parallel()
	ts := newTestServer(t)
	_, mid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_MACHINE, "setup")
	if err != nil {
		t.Fatal(err)
	}
	h := ts.srv.hub
	client := &peer{dev: &device{id: "client", account: ts.acct(), kind: pb.DeviceKind_DEVICE_KIND_CLIENT}, out: make(chan queuedFrame, sendQueue), cancel: func() {}}
	h.mu.Lock()
	h.clients[ts.acct()] = map[*peer]bool{client: true}
	h.mu.Unlock()
	for round := range 100 {
		machine := &peer{dev: &device{id: mid, account: ts.acct(), kind: pb.DeviceKind_DEVICE_KIND_MACHINE}, out: make(chan queuedFrame, sendQueue), cancel: func() {}}
		h.add(machine)
		// Several PutMachine calls are under way as the stream drops.
		var wg sync.WaitGroup
		for range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				h.account(ts.acct()).machineChanged(mid)
			}()
		}
		time.Sleep(time.Duration(round%10) * 50 * time.Microsecond)
		h.remove(machine)
		wg.Wait()
		var last *pb.Machine
		for len(client.out) > 0 {
			f := &pb.ServerFrame{}
			if err := proto.Unmarshal((<-client.out).data, f); err != nil {
				t.Fatal(err)
			}
			if m := f.GetMachineUpdated(); m != nil {
				last = m.Machine
			}
		}
		if last == nil || last.Online {
			t.Fatalf("round %d: the last word on a disconnected machine was online: %v", round, last != nil)
		}
	}
}

// Clients show a disconnected machine's last-seen time as when it went
// offline, so that is when it has to be recorded.
func TestMachineIsLastSeenWhenItDisconnects(t *testing.T) {
	ts, mid, _, _, client, machine := newV2Env(t)
	cpriv, cid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "")
	if err != nil {
		t.Fatal(err)
	}
	watcher := ts.stream(t, ts.login(t, cpriv, cid))
	// The machine has been connected, with nothing to report, for hours.
	connected := nowMs() - 3*3600*1000
	if _, err := ts.srv.store.db.Exec(`UPDATE machines SET last_seen_ms = ? WHERE id = ?`, connected, mid); err != nil {
		t.Fatal(err)
	}
	before := nowMs()
	machine.ws.CloseNow()
	f := watcher.next(t, func(f *pb.ServerFrame) bool {
		return f.GetMachineUpdated() != nil && !f.GetMachineUpdated().Machine.Online
	})
	if seen := f.GetMachineUpdated().Machine.LastSeenMs; seen < before {
		t.Fatalf("the disconnect was broadcast with a last-seen time %d ms before it", before-seen)
	}
	res, err := client.ListMachines(context.Background(), connect.NewRequest(&pb.ListMachinesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if ms := res.Msg.Machines; len(ms) != 1 || ms[0].Online || ms[0].LastSeenMs < before {
		t.Fatalf("machines after the disconnect: %v", ms)
	}
}

func bigEvents(n int) *pb.ServerFrame {
	env := &pb.Envelope{Ciphertext: make([]byte, n)}
	return &pb.ServerFrame{Kind: &pb.ServerFrame_EventsAppended{EventsAppended: &pb.EventsAppended{
		SessionId: "s1", Events: []*pb.StoredEvent{{Seq: 1, Envelope: env}},
	}}}
}

// Frames of events can be near 1 MiB each, so a count of frames alone lets
// one stalled client hold more than the server's memory.
func TestSlowStreamPeerIsDroppedByBytesQueued(t *testing.T) {
	ts := newTestServer(t)
	h := ts.srv.hub
	dropped := false
	slow := &peer{dev: &device{id: "client", account: "a", kind: pb.DeviceKind_DEVICE_KIND_CLIENT}, out: make(chan queuedFrame, sendQueue), cancel: func() { dropped = true }}
	h.mu.Lock()
	h.clients["a"] = map[*peer]bool{slow: true}
	h.mu.Unlock()
	f := bigEvents(900 << 10)
	sent := 0
	for !dropped && sent < sendQueue {
		h.account("a").broadcast(f)
		sent++
	}
	if !dropped {
		t.Fatalf("a peer that reads nothing holds %d frames, %d MiB", sent, sent*proto.Size(f)>>20)
	}
	if held := len(slow.out) * proto.Size(f); held > sendQueueBytes {
		t.Fatalf("%d bytes queued for one peer, over the budget of %d", held, sendQueueBytes)
	}
}

// What a peer has been sent no longer counts against it.
func TestStreamPeerThatKeepsUpIsNotDropped(t *testing.T) {
	ts, _, _, _, _, _ := newV2Env(t)
	cpriv, cid, err := ts.register(t, ts.keys, pb.DeviceKind_DEVICE_KIND_CLIENT, "")
	if err != nil {
		t.Fatal(err)
	}
	s := ts.stream(t, ts.login(t, cpriv, cid))
	f := bigEvents(900 << 10)
	for i := range 2 * sendQueueBytes / proto.Size(f) {
		ts.srv.hub.account(ts.acct()).broadcast(f)
		if got := s.next(t, func(f *pb.ServerFrame) bool { return f.GetEventsAppended() != nil }); len(got.GetEventsAppended().Events) != 1 {
			t.Fatalf("frame %d: %d events", i, len(got.GetEventsAppended().Events))
		}
	}
}

func TestBroadcastSharesSerializedBytes(t *testing.T) {
	h := newHub(nil)
	peers := make([]*peer, 3)
	h.clients["a"] = map[*peer]bool{}
	for i := range peers {
		peers[i] = &peer{dev: &device{id: "phone", account: "a"}, out: make(chan queuedFrame, sendQueue), cancel: func() {}}
		h.clients["a"][peers[i]] = true
	}
	f := bigEvents(1024)
	h.account("a").broadcast(f)
	first := <-peers[0].out
	for _, p := range peers[1:] {
		q := <-p.out
		if &q.data[0] != &first.data[0] {
			t.Fatal("broadcast serialized separately for each peer")
		}
		if p.queued.Load() != q.size {
			t.Fatal("bytes released before write")
		}
	}
	f.GetEventsAppended().SessionId = "changed after enqueue"
	got := &pb.ServerFrame{}
	if err := proto.Unmarshal(first.data, got); err != nil {
		t.Fatal(err)
	}
	if got.GetEventsAppended().SessionId != "s1" {
		t.Fatal("queued bytes changed with source frame")
	}
}
