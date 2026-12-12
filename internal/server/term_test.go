package server

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"
)

func dialTerm(t *testing.T, baseURL string, hello *pb.TermHello) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(baseURL, "http")+"/v1/term", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := proto.Marshal(hello)
	if err != nil {
		conn.CloseNow()
		t.Fatal(err)
	}
	if err := conn.Write(ctx, websocket.MessageBinary, b); err != nil {
		conn.CloseNow()
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	return conn
}

func TestTermJoinLeaveRaceClosesConcurrentPeer(t *testing.T) {
	// Unit check: leave returns true when unpaired and false when concurrently paired.
	th := &termHub{waiting: map[string]*termEnd{}}
	m := &termEnd{dev: &device{id: "m1", account: "a", kind: pb.DeviceKind_DEVICE_KIND_MACHINE}, joined: make(chan *termEnd, 1)}
	c := &termEnd{dev: &device{id: "c1", account: "a", kind: pb.DeviceKind_DEVICE_KIND_CLIENT}, machine: "m1", joined: make(chan *termEnd, 1)}
	if peer, err := th.join("a/s1", m); err != nil || peer != nil {
		t.Fatalf("first join: peer=%v err=%v", peer, err)
	}
	if !th.leave("a/s1", m) {
		t.Fatal("leave returned false for waiting endpoint")
	}
	if peer, err := th.join("a/s1", m); err != nil || peer != nil {
		t.Fatalf("re-join: peer=%v err=%v", peer, err)
	}
	if peer, err := th.join("a/s1", c); err != nil || peer != m {
		t.Fatalf("second join: peer=%v err=%v", peer, err)
	}
	if th.leave("a/s1", m) {
		t.Fatal("leave returned true after concurrent join already paired endpoint")
	}
	if got := <-m.joined; got != c {
		t.Fatalf("paired peer = %v, want %v", got, c)
	}

	// End-to-end deterministic race: client times out right as machine joins;
	// client sees leave()==false, drains me.joined, and closes/cancels machine.
	ts := newTestServer(t)
	a := ts.account(t, ts.keys)
	enteredTimeout := make(chan struct{})
	releaseLeave := make(chan struct{})
	ts.srv.term.joinWait = 20 * time.Millisecond
	ts.srv.term.testBeforeLeave = func() {
		close(enteredTimeout)
		<-releaseLeave
	}

	const streamID = "term-race-stream-0123456789abcdef"
	clientConn := dialTerm(t, ts.url, &pb.TermHello{Token: a.ctok, MachineId: a.mid, StreamId: streamID})
	<-enteredTimeout

	// While client has exited select on timer.C but before calling leave(),
	// machine joins and pairs with client.
	machineConn := dialTerm(t, ts.url, &pb.TermHello{Token: a.mtok, StreamId: streamID})
	waitFor(t, "machine paired with client", func() bool {
		ts.srv.term.mu.Lock()
		defer ts.srv.term.mu.Unlock()
		return len(ts.srv.term.waiting) == 0
	})
	close(releaseLeave)

	rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := clientConn.Read(rctx); err == nil {
		t.Fatal("timed-out client connection stayed open")
	}
	if _, _, err := machineConn.Read(rctx); err == nil {
		t.Fatal("concurrently joined machine stayed open after client timeout race")
	}
}

func TestTermPingPongLivenessDropsSilentPeer(t *testing.T) {
	ts := newTestServerWithConfig(t, Config{
		PingInterval: 20 * time.Millisecond,
		PongTimeout:  60 * time.Millisecond,
	})
	a := ts.account(t, ts.keys)

	// Alive peers answering Pong (by reading) stay up well past PongTimeout
	// and relay frames cleanly.
	const aliveID = "term-alive-stream-0123456789abcdef"
	cAlive := dialTerm(t, ts.url, &pb.TermHello{Token: a.ctok, MachineId: a.mid, StreamId: aliveID})
	mAlive := dialTerm(t, ts.url, &pb.TermHello{Token: a.mtok, StreamId: aliveID})
	gotMsg := make(chan []byte, 1)
	go func() {
		_, b, err := mAlive.Read(context.Background())
		if err == nil {
			gotMsg <- b
		}
	}()
	cStopRead := make(chan struct{})
	go func() {
		defer close(cStopRead)
		for {
			if _, _, err := cAlive.Read(context.Background()); err != nil {
				return
			}
		}
	}()
	time.Sleep(180 * time.Millisecond)
	want := []byte("terminal-data-after-pongs")
	if err := cAlive.Write(context.Background(), websocket.MessageBinary, want); err != nil {
		t.Fatalf("alive terminal write failed after ping/pong: %v", err)
	}
	select {
	case got := <-gotMsg:
		if !bytes.Equal(got, want) {
			t.Fatalf("relayed %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not receive frame on alive terminal stream")
	}
	cAlive.CloseNow()
	mAlive.CloseNow()
	<-cStopRead

	// An unresponsive peer (never reads -> never answers Ping with Pong) must
	// be dropped after PingInterval + PongTimeout, closing its peer too.
	const deadID = "term-dead-stream-0123456789abcdef"
	_ = dialTerm(t, ts.url, &pb.TermHello{Token: a.ctok, MachineId: a.mid, StreamId: deadID})
	mPeer := dialTerm(t, ts.url, &pb.TermHello{Token: a.mtok, StreamId: deadID})
	rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := mPeer.Read(rctx); err == nil {
		t.Fatal("terminal stream stayed open when peer stopped answering Ping")
	}
}
