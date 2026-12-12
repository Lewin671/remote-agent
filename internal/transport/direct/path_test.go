package direct

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"runtime"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/pion/webrtc/v4"
	"google.golang.org/protobuf/proto"
)

func localPair(t *testing.T) (*Path, *Path, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	ac, bc := make(chan *webrtc.ICECandidateInit, 65), make(chan *webrtc.ICECandidateInit, 65)
	a, err := New(ctx, Config{Use: 1, Owner: "test", Peer: "peer-b", Generation: 1, Pool: NewPool(8), Allow: func() bool { return true }, LoopbackOnly: true, Candidate: func(c *webrtc.ICECandidateInit) { ac <- c }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close(); a.Wait() })
	b, err := New(ctx, Config{Use: 1, Owner: "test", Peer: "peer-a", Generation: 1, Pool: NewPool(8), Allow: func() bool { return true }, LoopbackOnly: true, Candidate: func(c *webrtc.ICECandidateInit) { bc <- c }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close(); b.Wait() })
	offer, err := a.Description(true, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Remote(offer, true); err != nil {
		t.Fatal(err)
	}
	answer, err := b.Description(false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Remote(answer, false); err != nil {
		t.Fatal(err)
	}
	for _, pair := range []struct {
		source chan *webrtc.ICECandidateInit
		target *Path
	}{{ac, b}, {bc, a}} {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case c := <-pair.source:
					if c == nil {
						return
					}
					_ = pair.target.AddCandidate(*c)
				}
			}
		}()
	}
	a.Confirm()
	b.Confirm()
	return a, b, ctx
}

type fakeDataSender struct {
	send func([]byte) error
}

func (f *fakeDataSender) ReadyState() webrtc.DataChannelState { return webrtc.DataChannelStateOpen }
func (f *fakeDataSender) BufferedAmount() uint64              { return 0 }
func (f *fakeDataSender) Send(b []byte) error                 { return f.send(b) }

// TestDataChannelFragmentRoundTrip verifies Path.Write fragmentation, frame
// size limits, Path.receive reassembly, SHA-256 verification, and pool budget
// accounting deterministically without real Pion ICE/DTLS/SCTP timers.
func TestDataChannelFragmentRoundTrip(t *testing.T) {
	t.Parallel()
	newMemPath := func(t *testing.T, peer string) (*Path, *Pool) {
		t.Helper()
		pool := NewPool(8)
		if !pool.acquire(peer, "test", 1) {
			t.Fatal("acquire")
		}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(func() {
			cancel()
			pool.release(peer, 1)
		})
		confirmed := make(chan struct{})
		close(confirmed)
		return &Path{
			ctx:          ctx,
			cancel:       cancel,
			cfg:          Config{Use: 1, Owner: "test", Peer: peer, Pool: pool, Generation: 1, Allow: func() bool { return true }},
			confirmed:    true,
			confirmation: confirmed,
			pending:      map[string]*partial{},
			received:     make(chan message, 128),
			ready:        make(chan struct{}, 1),
			low:          make(chan struct{}, 1),
			sendMu:       make(chan struct{}, 1),
			closed:       make(chan struct{}),
		}, pool
	}
	a, poolA := newMemPath(t, "peer-b")
	b, poolB := newMemPath(t, "peer-a")
	a.data = &fakeDataSender{send: func(frame []byte) error {
		if len(frame) > maxFrame {
			return fmt.Errorf("frame size %d exceeds maxFrame %d", len(frame), maxFrame)
		}
		b.receive(webrtc.DataChannelMessage{Data: append([]byte(nil), frame...)})
		return nil
	}}

	ctx := context.Background()
	for _, n := range []int{1, 768 << 10, 1 << 20} {
		raw := bytes.Repeat([]byte{byte(n + 17)}, n)
		if err := a.Write(ctx, raw); err != nil {
			t.Fatalf("write %d bytes: %v", n, err)
		}
		got, err := b.Read(ctx)
		if err != nil {
			t.Fatalf("read %d bytes: %v", n, err)
		}
		if sha256.Sum256(got) != sha256.Sum256(raw) {
			t.Fatalf("ciphertext changed for %d bytes", n)
		}
		if poolA.reserved(0) != 0 || poolB.reserved(1) != 0 {
			t.Fatalf("budget leaked after %d bytes: send=%d recv=%d", n, poolA.reserved(0), poolB.reserved(1))
		}
	}
}

func TestRealLocalDataChannelFragmentRoundTrip(t *testing.T) {
	a, b, ctx := localPair(t)
	for _, n := range []int{1, 768 << 10, 1 << 20} {
		raw := bytes.Repeat([]byte{byte(n + 17)}, n)
		done := make(chan error, 1)
		go func() { done <- a.Write(ctx, raw) }()
		got, err := b.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err = <-done; err != nil {
			t.Fatal(err)
		}
		if sha256.Sum256(got) != sha256.Sum256(raw) {
			t.Fatal("ciphertext changed")
		}
	}
}
func TestUntrustedFragmentsChargeActualBytesAndExpire(t *testing.T) {
	pool := NewPool(8)
	if !pool.acquire("peer", "test", 1) {
		t.Fatal("acquire")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &Path{ctx: ctx, cancel: cancel, cfg: Config{Use: 1, Owner: "test", Peer: "peer", Pool: pool, Generation: 1, Allow: func() bool { return true }}, confirmed: true, pending: map[string]*partial{}, received: make(chan message, 128)}
	send := func(f *pb.Fragment) { b, _ := proto.Marshal(f); p.receive(webrtc.DataChannelMessage{Data: b}) }
	f := &pb.Fragment{MessageId: make([]byte, 16), Count: 2, CiphertextLength: 8, CiphertextSha256: make([]byte, 32), PathGeneration: 1, Fragment: []byte("123456")}
	send(f)
	send(f)
	if pool.reserved(1) != 6 {
		t.Fatal("duplicate double charged")
	}
	f.Index = 1
	send(f)
	if pool.reserved(1) != 6 {
		t.Fatal("retained beyond declared total")
	}
	p.expire(time.Now().Add(5 * time.Second))
	if pool.reserved(1) != 0 || len(p.pending) != 0 {
		t.Fatal("expiry did not free actual retained bytes")
	}
	pool.release("peer", 1)
}
func TestAuthorizationLossClosesIdlePC(t *testing.T) {
	var allowed atomic.Bool
	allowed.Store(true)
	pool := NewPool(8)
	p, err := New(context.Background(), Config{Use: 1, Owner: "test", Peer: "peer", Generation: 1, Pool: pool, Allow: allowed.Load, LoopbackOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { p.Close(); p.Wait() }()
	allowed.Store(false)
	select {
	case <-p.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("idle peer survived authorization loss")
	}
	if err := p.Write(context.Background(), []byte{1}); err == nil {
		t.Fatal("unauthorized send")
	}
}

func TestRealSDKPeerBudgetIncludesClosingReplacements(t *testing.T) {
	pool := NewPool(8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var paths []*Path
	defer func() {
		for _, p := range paths {
			p.Close()
		}
		for _, p := range paths {
			p.Wait()
		}
	}()
	for peer := 0; peer < 8; peer++ {
		for use := uint64(1); use <= 2; use++ {
			p, err := New(ctx, Config{Peer: fmt.Sprintf("fixture-%d", peer), Owner: "round", Use: use, Generation: 1, Pool: pool, Allow: func() bool { return true }, LoopbackOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			paths = append(paths, p)
		}
	}
	if _, err := New(ctx, Config{Peer: "fixture-extra", Owner: "round", Use: 1, Generation: 1, Pool: pool, Allow: func() bool { return true }, LoopbackOnly: true}); err == nil {
		t.Fatal("ninth peer allocated an SDK PC")
	}
	if _, err := New(ctx, paths[0].cfg); err == nil {
		t.Fatal("same-use replacement escaped the PC budget")
	}
	paths[0].Close()
	paths[0].Wait()
	next, err := New(ctx, paths[0].cfg)
	if err != nil {
		t.Fatal("closed SDK reservation not released", err)
	}
	paths = append(paths, next)
}

// One reader races Close for the final buffered message. Leaving pc nil and
// silencing the per-path info log keeps the stress on queue ownership rather
// than SDK stats or stderr formatting, and relies on `go test -timeout` (with
// full goroutine dumps) to catch a genuine deadlock instead of a wall-clock
// throughput cutoff that fails under heavy CPU load.
func TestReadCloseConcurrentDrain(t *testing.T) {
	previous := runtime.GOMAXPROCS(2)
	defer runtime.GOMAXPROCS(previous)
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	defer slog.SetDefault(prevLogger)
	confirmed := make(chan struct{})
	close(confirmed)
	for i := 0; i < 20000; i++ {
		pool := NewPool(1)
		if !pool.acquire("peer", "round", 1) || !pool.reserve("peer", 1, 1, 1) {
			t.Fatal("fixture reservation failed")
		}
		ctx, cancel := context.WithCancel(context.Background())
		p := &Path{ctx: ctx, cancel: cancel, cfg: Config{Peer: "peer", Use: 1, Pool: pool, Allow: func() bool { return true }}, confirmed: true, confirmation: confirmed, pending: map[string]*partial{}, received: make(chan message, 1), closed: make(chan struct{})}
		p.received <- message{[]byte{1}}
		start, done := make(chan struct{}), make(chan struct{}, 2)
		go func() { <-start; _, _ = p.Read(context.Background()); done <- struct{}{} }()
		go func() { <-start; p.Close(); p.Wait(); done <- struct{}{} }()
		close(start)
		<-done
		<-done
		pool.mu.Lock()
		empty := pool.core.Idle()
		pool.mu.Unlock()
		if !empty {
			t.Fatal("close leaked receive or SDK reservations")
		}
	}
}

func TestTryWriteLowSingleFragmentAndRejectsOversizeOrBusy(t *testing.T) {
	a, b, ctx := localPair(t)
	// Wait for DataChannel open via one round-trip Write/Read.
	if err := a.Write(ctx, []byte("warm")); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Read(ctx); err != nil || string(got) != "warm" {
		t.Fatalf("warmup read got %q err=%v", got, err)
	}

	if a.TryWriteLow(make([]byte, MaxSingleFragmentBytes+1), 16<<10) {
		t.Fatal("expected TryWriteLow to reject oversize payload")
	}
	if a.TryWriteLow(nil, 16<<10) {
		t.Fatal("expected TryWriteLow to reject empty payload")
	}

	// Simulate busy sendMu: TryWriteLow must return false immediately without blocking.
	a.sendMu <- struct{}{}
	if a.TryWriteLow([]byte("blocked"), 16<<10) {
		<-a.sendMu
		t.Fatal("expected TryWriteLow to drop when sendMu is held")
	}
	<-a.sendMu

	payload := bytes.Repeat([]byte{0x5a}, 512)
	if !a.TryWriteLow(payload, 16<<10) {
		t.Fatal("expected TryWriteLow to send single-fragment payload")
	}
	got, err := b.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch: got %d bytes, want %d", len(got), len(payload))
	}
}

func TestReceiveDoesNotDoubleChargeBudgetOnReassembly(t *testing.T) {
	newTestPath := func(t *testing.T) (*Path, *Pool) {
		t.Helper()
		pool := NewPool(8)
		if !pool.acquire("peer", "test", 1) {
			t.Fatal("acquire")
		}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(func() {
			cancel()
			pool.release("peer", 1)
		})
		confirmed := make(chan struct{})
		close(confirmed)
		p := &Path{
			ctx:          ctx,
			cancel:       cancel,
			cfg:          Config{Use: 1, Owner: "test", Peer: "peer", Pool: pool, Generation: 1, Allow: func() bool { return true }},
			confirmed:    true,
			confirmation: confirmed,
			pending:      map[string]*partial{},
			received:     make(chan message, 128),
		}
		return p, pool
	}
	sendChunks := func(p *Path, idByte byte, payload []byte, count uint32) {
		hash := sha256.Sum256(payload)
		msgID := bytes.Repeat([]byte{idByte}, 16)
		chunkSize := (len(payload) + int(count) - 1) / int(count)
		for i := uint32(0); i < count; i++ {
			start := int(i) * chunkSize
			end := min(len(payload), start+chunkSize)
			f := &pb.Fragment{
				MessageId:        msgID,
				Index:            i,
				Count:            count,
				CiphertextLength: uint32(len(payload)),
				CiphertextSha256: hash[:],
				PathGeneration:   1,
				Fragment:         payload[start:end],
			}
			b, err := proto.Marshal(f)
			if err != nil {
				t.Fatal(err)
			}
			p.receive(webrtc.DataChannelMessage{Data: b})
		}
	}

	t.Run("128-fragment message delivers instead of hitting 129-frame double charge", func(t *testing.T) {
		p, pool := newTestPath(t)
		payload := bytes.Repeat([]byte{0x42}, 128*100)
		sendChunks(p, 1, payload, 128)
		if len(p.received) != 1 {
			t.Fatalf("received len = %d, want 1", len(p.received))
		}
		got, err := p.Read(context.Background())
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("read failed: err=%v len=%d", err, len(got))
		}
		if pool.reserved(1) != 0 {
			t.Fatalf("reserved = %d, want 0", pool.reserved(1))
		}
	})

	t.Run("two pipelined 768KiB messages fit within 2MiB cap", func(t *testing.T) {
		p, pool := newTestPath(t)
		msg1 := bytes.Repeat([]byte{0x11}, 768<<10)
		msg2 := bytes.Repeat([]byte{0x22}, 768<<10)
		sendChunks(p, 2, msg1, 49)
		sendChunks(p, 3, msg2, 49)
		if len(p.received) != 2 {
			t.Fatalf("received len = %d, want 2", len(p.received))
		}
		for idx, want := range [][]byte{msg1, msg2} {
			got, err := p.Read(context.Background())
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("msg %d read failed: err=%v len=%d", idx, err, len(got))
			}
		}
		if pool.reserved(1) != 0 {
			t.Fatalf("reserved = %d, want 0", pool.reserved(1))
		}
	})

	t.Run("1B unread plus 1MiB message fits within 2MiB cap", func(t *testing.T) {
		p, pool := newTestPath(t)
		small := []byte{0xaa}
		big := bytes.Repeat([]byte{0xbb}, 1<<20)
		sendChunks(p, 4, small, 1)
		sendChunks(p, 5, big, 65)
		if len(p.received) != 2 {
			t.Fatalf("received len = %d, want 2", len(p.received))
		}
		for idx, want := range [][]byte{small, big} {
			got, err := p.Read(context.Background())
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("msg %d read failed: err=%v len=%d", idx, err, len(got))
			}
		}
		if pool.reserved(1) != 0 {
			t.Fatalf("reserved = %d, want 0", pool.reserved(1))
		}
	})
}

func TestTransientPeerConnectionDisconnectedDoesNotCloseImmediately(t *testing.T) {
	t.Parallel()
	newGracePath := func(t *testing.T, onState func(webrtc.PeerConnectionState)) *Path {
		t.Helper()
		pool := NewPool(8)
		if !pool.acquire("peer", "test", 1) {
			t.Fatal("acquire")
		}
		ctx, cancel := context.WithCancel(context.Background())
		confirmed := make(chan struct{})
		close(confirmed)
		p := &Path{
			ctx:          ctx,
			cancel:       cancel,
			cfg:          Config{Use: 1, Owner: "test", Peer: "peer", Pool: pool, Generation: 1, Allow: func() bool { return true }, State: onState},
			confirmed:    true,
			confirmation: confirmed,
			pending:      map[string]*partial{},
			received:     make(chan message, 128),
			ready:        make(chan struct{}, 1),
			low:          make(chan struct{}, 1),
			sendMu:       make(chan struct{}, 1),
			closed:       make(chan struct{}),
		}
		t.Cleanup(func() { p.Close(); p.Wait() })
		return p
	}

	t.Run("recovers to Connected within grace window", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			var states []webrtc.PeerConnectionState
			p := newGracePath(t, func(s webrtc.PeerConnectionState) { states = append(states, s) })

			p.onConnectionState(webrtc.PeerConnectionStateDisconnected)
			select {
			case <-p.Done():
				t.Fatal("transient Disconnected closed path immediately")
			default:
			}
			time.Sleep(disconnectGrace / 2)
			synctest.Wait()
			p.onConnectionState(webrtc.PeerConnectionStateConnected)
			time.Sleep(disconnectGrace + time.Second)
			synctest.Wait()
			select {
			case <-p.Done():
				t.Fatal("path closed after recovering to Connected")
			default:
			}
			for _, s := range states {
				if s == webrtc.PeerConnectionStateDisconnected {
					t.Fatal("transient Disconnected was forwarded before grace elapsed")
				}
			}
		})
	})

	t.Run("closes after grace expires without recovery", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			var sawDisconnected atomic.Bool
			p := newGracePath(t, func(s webrtc.PeerConnectionState) {
				if s == webrtc.PeerConnectionStateDisconnected {
					sawDisconnected.Store(true)
				}
			})

			p.onConnectionState(webrtc.PeerConnectionStateDisconnected)
			time.Sleep(disconnectGrace - time.Millisecond)
			synctest.Wait()
			select {
			case <-p.Done():
				t.Fatal("Disconnected closed path before grace elapsed")
			default:
			}
			time.Sleep(time.Millisecond)
			synctest.Wait()
			select {
			case <-p.Done():
			default:
				t.Fatal("persistent Disconnected did not close path after grace")
			}
			if !sawDisconnected.Load() {
				t.Fatal("Disconnected state was not forwarded after grace expiry")
			}
		})
	})
}

func unconfirmedLocalPair(t *testing.T, allowB *atomic.Bool) (*Path, *Path, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	ac, bc := make(chan *webrtc.ICECandidateInit, 65), make(chan *webrtc.ICECandidateInit, 65)
	a, err := New(ctx, Config{Use: 1, Owner: "test", Peer: "peer-b", Generation: 1, Pool: NewPool(8), Allow: func() bool { return true }, LoopbackOnly: true, Candidate: func(c *webrtc.ICECandidateInit) { ac <- c }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close(); a.Wait() })
	b, err := New(ctx, Config{Use: 1, Owner: "test", Peer: "peer-a", Generation: 1, Pool: NewPool(8), Allow: allowB.Load, LoopbackOnly: true, Candidate: func(c *webrtc.ICECandidateInit) { bc <- c }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close(); b.Wait() })
	offer, err := a.Description(true, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Remote(offer, true); err != nil {
		t.Fatal(err)
	}
	answer, err := b.Description(false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Remote(answer, false); err != nil {
		t.Fatal(err)
	}
	for _, pair := range []struct {
		source chan *webrtc.ICECandidateInit
		target *Path
	}{{ac, b}, {bc, a}} {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case c := <-pair.source:
					if c == nil {
						return
					}
					_ = pair.target.AddCandidate(*c)
				}
			}
		}()
	}
	return a, b, ctx
}

func TestProbeEchoesBeforeConfirmWhileBusinessTrafficStaysGated(t *testing.T) {
	var allowB atomic.Bool
	allowB.Store(true)
	a, b, ctx := unconfirmedLocalPair(t, &allowB)

	// Wait for probe channel on a to open (ICE + DTLS + SCTP complete) without calling b.Confirm().
	probeOpen := make(chan struct{})
	a.probe.OnOpen(func() { close(probeOpen) })
	if a.probe.ReadyState() != webrtc.DataChannelStateOpen {
		select {
		case <-probeOpen:
		case <-ctx.Done():
			t.Fatal("probe channel did not open")
		}
	}

	// Capture probe echoes returning to a.
	echoed := make(chan []byte, 4)
	a.probe.OnMessage(func(m webrtc.DataChannelMessage) {
		if !m.IsString && len(m.Data) == 17 && m.Data[0] == 1 {
			echoed <- append([]byte(nil), m.Data...)
		}
	})

	// Send a 17-byte liveness probe before b.Confirm(): b must echo it immediately.
	req := make([]byte, 17)
	req[0] = 0
	for i := 1; i < len(req); i++ {
		req[i] = byte(i + 0x20)
	}
	if err := a.probe.Send(req); err != nil {
		t.Fatalf("send probe: %v", err)
	}
	select {
	case got := <-echoed:
		if !bytes.Equal(got[1:], req[1:]) {
			t.Fatalf("echo nonce mismatch: got %x want %x", got[1:], req[1:])
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pre-confirm liveness probe was not echoed")
	}

	// Business writes on unconfirmed b must still be rejected.
	if err := b.Write(ctx, []byte("secret")); err != ErrClosed {
		t.Fatalf("unconfirmed Write err = %v, want ErrClosed", err)
	}
	if b.diag.unready.Load() != 0 || b.diag.echoed.Load() != 1 {
		t.Fatalf("probe diag = echoed:%d unready:%d, want 1/0", b.diag.echoed.Load(), b.diag.unready.Load())
	}
}

func TestPathCloseReleasesPoolSlotSynchronouslyWhenIdle(t *testing.T) {
	pool := NewPool(1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := Config{
		Peer:         "peer-sync-release",
		Owner:        "round",
		Use:          1,
		Generation:   1,
		Pool:         pool,
		Allow:        func() bool { return true },
		LoopbackOnly: true,
	}
	p1, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("New p1: %v", err)
	}
	// Close without Wait: with no in-flight writers, Pool slot is freed immediately
	// so an immediate restartPC does not fail with ErrLimit.
	p1.Close()
	cfg.Generation = 2
	p2, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("immediate replacement after Close failed with %v", err)
	}
	p2.Close()
	p1.Wait()
	p2.Wait()
}

func TestPathWriteGuardsZeroMaxMessageSizeAndNilSCTP(t *testing.T) {
	pool := NewPool(1)
	if !pool.acquire("peer-sctp", "round", 1) {
		t.Fatal("acquire")
	}
	defer pool.release("peer-sctp", 1)
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("NewPeerConnection: %v", err)
	}
	defer pc.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	confirmed := make(chan struct{})
	close(confirmed)
	sent := 0
	p := &Path{
		ctx:          ctx,
		cancel:       cancel,
		pc:           pc,
		data:         &fakeDataSender{send: func([]byte) error { sent++; return nil }},
		cfg:          Config{Use: 1, Owner: "round", Peer: "peer-sctp", Pool: pool, Generation: 1, Allow: func() bool { return true }},
		confirmed:    true,
		confirmation: confirmed,
		pending:      map[string]*partial{},
		received:     make(chan message, 4),
		ready:        make(chan struct{}, 1),
		low:          make(chan struct{}, 1),
		sendMu:       make(chan struct{}, 1),
		closed:       make(chan struct{}),
	}
	if err := p.Write(ctx, []byte("hello")); err != nil {
		t.Fatalf("Write with unopened PC/zero MaxMessageSize failed: %v", err)
	}
	if sent != 1 {
		t.Fatalf("expected 1 sent fragment, got %d", sent)
	}
}
