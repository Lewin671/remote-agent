package relay_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/relay"
	"github.com/Lewin671/remote-agent/internal/remoteclient"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"
)

func TestRecoveryNetworkChangeRetiresOnlyTheObsoleteSecurityRound(t *testing.T) {
	var armed, held atomic.Bool
	entered, canceled := make(chan struct{}), make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	e := setupWithHandler(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if armed.Load() && strings.HasSuffix(r.URL.Path, "/GetSecurityStates") && held.CompareAndSwap(false, true) {
				_, _ = io.Copy(io.Discard, r.Body)
				r.Body.Close()
				close(entered)
				select {
				case <-r.Context().Done():
					close(canceled)
				case <-release:
				}
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	e.backend.add(t, "security-recovery")
	changes := make(chan uint64, 1)
	ready := make(chan struct{}, 4)
	armed.Store(true)
	e.startRelayBackend(e.backend, func(r *relay.Relay) {
		relay.SetRecoveryTicksForTest(r, make(chan time.Time), nil)
		relay.SetNetworkChangesForTest(r, changes)
		relay.ObserveRecoveryForTest(r, func(event string) {
			if event == "ready" {
				ready <- struct{}{}
			}
		})
	})
	select {
	case <-entered:
	case <-t.Context().Done():
		t.Fatal("security round did not start")
	}
	select {
	case <-ready:
	case <-t.Context().Done():
		t.Fatal("initial path did not authenticate")
	}
	changes <- 1
	select {
	case <-canceled:
	case <-t.Context().Done():
		t.Fatal("old security HTTP still blocks the new network")
	}
	select {
	case <-ready:
	case <-t.Context().Done():
		t.Fatal("new authenticated path waited for the obsolete round")
	}
	s := e.session(t, "security-recovery", 0)
	if _, err := e.client.Do(t.Context(), s, &pb.Command{Kind: &pb.Command_RenameSession{RenameSession: &pb.RenameSessionRequest{SessionId: s.ID, Title: "recovered"}}}); err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryBlackholeBecomesUsableWithoutSocketClose(t *testing.T) {
	var attempts atomic.Int32
	var clockMu sync.Mutex
	fakeNow := time.Now()
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return fakeNow
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		fakeNow = fakeNow.Add(d)
		clockMu.Unlock()
	}
	hbSent := make(chan struct{}, 2)
	hbProcessed := make(chan struct{}, 4)
	secondReady := make(chan struct{}, 1)
	e := setupWithHandler(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/stream" || attempts.Add(1) > 1 {
				next.ServeHTTP(w, r)
				return
			}
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer ws.CloseNow()
			if _, _, err = ws.Read(r.Context()); err != nil {
				return
			}
			ready, _ := proto.Marshal(&pb.ServerFrame{Kind: &pb.ServerFrame_Ready{Ready: &pb.Ready{}}})
			if ws.Write(r.Context(), websocket.MessageBinary, ready) != nil {
				return
			}
			hb, _ := proto.Marshal(&pb.ServerFrame{Kind: &pb.ServerFrame_Heartbeat{Heartbeat: &pb.Heartbeat{}}})
			if ws.Write(r.Context(), websocket.MessageBinary, hb) != nil {
				return
			}
			// Wait for test clock to advance 1s after HB #1 is processed before sending HB #2.
			<-hbSent
			if ws.Write(r.Context(), websocket.MessageBinary, hb) != nil {
				return
			}
			// A silent application path; drain any inbound peer probes without ending this leg.
			for {
				if _, _, err := ws.Read(r.Context()); err != nil {
					return
				}
			}
		})
	})
	e.backend.add(t, "recovery")
	var readyCount atomic.Int32
	ticks := make(chan time.Time, 4)
	tickDone := make(chan struct{}, 4)
	e.startRelayBackend(e.backend, func(r *relay.Relay) {
		relay.SetRecoveryNowForTest(r, nowFn)
		relay.SetRecoveryTicksForTest(r, ticks, func() {
			select {
			case tickDone <- struct{}{}:
			default:
			}
		})
		relay.SetOnFrameForTest(r, func(isHeartbeat bool) {
			if isHeartbeat {
				select {
				case hbProcessed <- struct{}{}:
				default: // later legs keep beating; never block the reader
				}
			}
		})
		relay.ObserveRecoveryForTest(r, func(ev string) {
			if ev == "ready" && readyCount.Add(1) == 2 {
				secondReady <- struct{}{}
			}
		})
	})
	// Establish 1s heartbeat cadence deterministically: wait for OnFrame after each heartbeat.
	select {
	case <-hbProcessed:
	case <-t.Context().Done():
		t.Fatal("first heartbeat was not processed")
	}
	advance(time.Second)
	hbSent <- struct{}{}
	select {
	case <-hbProcessed:
	case <-t.Context().Done():
		t.Fatal("second heartbeat was not processed")
	}

	// A 10s silence (well above old 3s threshold, below 15s floor) must NOT replace the leg.
	advance(10 * time.Second)
	ticks <- nowFn()
	select {
	case <-tickDone:
	case <-t.Context().Done():
		t.Fatal("recovery tick did not run after 10s silence")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("falsely suspected leg after 10s silence: attempts=%d", got)
	}

	// Advancing past 15s silence triggers suspect recovery and restores usability.
	advance(6 * time.Second)
	ticks <- nowFn()
	select {
	case <-secondReady:
	case <-t.Context().Done():
		t.Fatal("silent blackhole leg did not recover after exceeding liveness threshold")
	}
	e.online(t, true)
	s := e.session(t, "recovery", 0)
	if _, err := e.client.Do(t.Context(), s, &pb.Command{Kind: &pb.Command_RenameSession{RenameSession: &pb.RenameSessionRequest{SessionId: s.ID, Title: "recovered"}}}); err != nil {
		t.Fatal(err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("unexpected probes: %d", attempts.Load())
	}
}

func TestRecoverySuspectDialAbortsIfActiveLegResumesBeforeHello(t *testing.T) {
	var dialAttempts atomic.Int32
	var hellos atomic.Int32
	var clockMu sync.Mutex
	fakeNow := time.Now()
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return fakeNow
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		fakeNow = fakeNow.Add(d)
		clockMu.Unlock()
	}

	sendHB := make(chan struct{}, 4)
	hbProcessed := make(chan struct{}, 8)
	candidateAtHello := make(chan struct{}, 1)
	candidateClosed := make(chan struct{}, 1)
	aborted := make(chan struct{}, 2)
	releaseCandidate := make(chan struct{})
	var releaseOnce sync.Once
	freeCandidate := func() { releaseOnce.Do(func() { close(releaseCandidate) }) }
	defer freeCandidate()

	e := setupWithHandler(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/stream" {
				next.ServeHTTP(w, r)
				return
			}
			n := dialAttempts.Add(1)
			if n > 1 {
				// Candidate leg: count if StreamHello ever arrives, and signal when closed.
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer func() {
					ws.CloseNow()
					select {
					case candidateClosed <- struct{}{}:
					default:
					}
				}()
				if _, _, err := ws.Read(r.Context()); err == nil {
					hellos.Add(1)
				}
				return
			}
			// First leg: controlled heartbeat sender.
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer ws.CloseNow()
			if _, _, err = ws.Read(r.Context()); err != nil {
				return
			}
			hellos.Add(1)
			ready, _ := proto.Marshal(&pb.ServerFrame{Kind: &pb.ServerFrame_Ready{Ready: &pb.Ready{}}})
			if ws.Write(r.Context(), websocket.MessageBinary, ready) != nil {
				return
			}
			hb, _ := proto.Marshal(&pb.ServerFrame{Kind: &pb.ServerFrame_Heartbeat{Heartbeat: &pb.Heartbeat{}}})
			for {
				select {
				case <-r.Context().Done():
					return
				case <-sendHB:
					if ws.Write(r.Context(), websocket.MessageBinary, hb) != nil {
						return
					}
				}
			}
		})
	})
	e.backend.add(t, "suspect-resume")
	var readyCount atomic.Int32
	firstReady := make(chan struct{}, 1)
	ticks := make(chan time.Time, 4)
	e.startRelayBackend(e.backend, func(r *relay.Relay) {
		relay.SetRecoveryNowForTest(r, nowFn)
		relay.SetRecoveryTicksForTest(r, ticks, nil)
		relay.SetOnFrameForTest(r, func(isHeartbeat bool) {
			if isHeartbeat {
				select {
				case hbProcessed <- struct{}{}:
				default: // later legs keep beating; never block the reader
				}
			}
		})
		relay.SetBeforeHelloForTest(r, func() {
			if dialAttempts.Load() == 2 {
				select {
				case candidateAtHello <- struct{}{}:
				default:
				}
				<-releaseCandidate
			}
		})
		relay.ObserveRecoveryForTest(r, func(ev string) {
			if ev == "ready" && readyCount.Add(1) == 1 {
				firstReady <- struct{}{}
			} else if ev == "aborted" {
				select {
				case aborted <- struct{}{}:
				default:
				}
			}
		})
	})
	select {
	case <-firstReady:
	case <-t.Context().Done():
		t.Fatal("initial leg did not become ready")
	}

	// Send 2 heartbeats 1s apart; wait for Liveness.OnFrame to process each before advancing clock.
	for i := range 2 {
		advance(time.Second)
		sendHB <- struct{}{}
		select {
		case <-hbProcessed:
		case <-t.Context().Done():
			t.Fatalf("heartbeat %d was not processed", i+1)
		}
	}

	// Advance past 15s silence -> triggers suspect candidate dial, paused right before StreamHello.
	advance(16 * time.Second)
	ticks <- nowFn()
	select {
	case <-candidateAtHello:
	case <-t.Context().Done():
		t.Fatal("suspect candidate dial did not reach pre-hello gate")
	}

	// While candidate is waiting before StreamHello, traffic resumes on the active leg.
	// Wait explicitly for OnFrame to observe the resumed heartbeat before unblocking candidate.
	advance(100 * time.Millisecond)
	sendHB <- struct{}{}
	select {
	case <-hbProcessed:
	case <-t.Context().Done():
		t.Fatal("resumed heartbeat was not processed")
	}

	// Unblock candidate and wait for explicit abort + candidate socket closure signals.
	freeCandidate()
	select {
	case <-aborted:
	case <-t.Context().Done():
		t.Fatal("candidate dial did not emit aborted event after active leg resumed")
	}
	select {
	case <-candidateClosed:
	case <-t.Context().Done():
		t.Fatal("candidate websocket was not closed after abort")
	}

	if got := hellos.Load(); got != 1 {
		t.Fatalf("candidate wrote StreamHello after active leg resumed: hellos=%d, want 1", got)
	}
	if got := readyCount.Load(); got != 1 {
		t.Fatalf("active leg was unnecessarily replaced after traffic resumed: readyCount=%d, want 1", got)
	}
}

func TestRecoveryLostLegReconnectsImmediately(t *testing.T) {
	var attempts atomic.Int32
	dropFirst := make(chan struct{})
	secondReady := make(chan struct{}, 1)
	firstReady := make(chan struct{}, 1)
	frozenNow := time.Now()
	e := setupWithHandler(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/stream" || attempts.Add(1) > 1 {
				next.ServeHTTP(w, r)
				return
			}
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer ws.CloseNow()
			if _, _, err = ws.Read(r.Context()); err != nil {
				return
			}
			ready, _ := proto.Marshal(&pb.ServerFrame{Kind: &pb.ServerFrame_Ready{Ready: &pb.Ready{}}})
			if ws.Write(r.Context(), websocket.MessageBinary, ready) != nil {
				return
			}
			<-dropFirst
			ws.CloseNow()
		})
	})
	e.backend.add(t, "lost-fast")
	var readyCount atomic.Int32
	var eventsMu sync.Mutex
	var events []string
	e.startRelayBackend(e.backend, func(r *relay.Relay) {
		// Frozen clock and manual ticks guarantee liveness/backoff/wake timers cannot fire;
		// recovery must come directly from the "lost" read error event.
		relay.SetRecoveryNowForTest(r, func() time.Time { return frozenNow })
		relay.SetRecoveryTicksForTest(r, make(chan time.Time), nil)
		relay.ObserveRecoveryForTest(r, func(ev string) {
			eventsMu.Lock()
			events = append(events, ev)
			eventsMu.Unlock()
			if ev == "ready" {
				if n := readyCount.Add(1); n == 1 {
					firstReady <- struct{}{}
				} else if n == 2 {
					secondReady <- struct{}{}
				}
			}
		})
	})
	select {
	case <-firstReady:
	case <-t.Context().Done():
		t.Fatal("initial leg did not become ready")
	}
	close(dropFirst)
	select {
	case <-secondReady:
	case <-t.Context().Done():
		t.Fatal("truly dropped leg did not reconnect after lost event")
	}
	eventsMu.Lock()
	got := append([]string(nil), events...)
	eventsMu.Unlock()
	sawLost, sawDialAfterLost := false, false
	for _, ev := range got {
		if ev == "suspect" {
			t.Fatalf("lost leg waited for suspect instead of immediate lost reconnect: events=%v", got)
		}
		if ev == "lost" {
			sawLost = true
		} else if sawLost && ev == "dial" {
			sawDialAfterLost = true
		}
	}
	if !sawLost || !sawDialAfterLost {
		t.Fatalf("expected immediate lost -> dial -> ready sequence with frozen clock, got events=%v", got)
	}
}

func TestRecoveryNetworkHintKeepsHealthyTerminalAndExecution(t *testing.T) {
	var attempts atomic.Int32
	replacement := make(chan struct{}, 1)
	e := setupWithHandler(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/stream" && attempts.Add(1) == 2 {
				replacement <- struct{}{}
			}
			next.ServeHTTP(w, r)
		})
	})
	e.backend.add(t, "recovery")
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	free := func() { releaseOnce.Do(func() { close(release) }) }
	defer free()
	e.backend.sendResult = func(ctx context.Context) error {
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	changes := make(chan uint64, 1)
	ready := make(chan struct{}, 4)
	e.startRelayBackend(e.backend, func(r *relay.Relay) {
		relay.SetRecoveryTicksForTest(r, make(chan time.Time), nil)
		relay.SetNetworkChangesForTest(r, changes)
		relay.ObserveRecoveryForTest(r, func(ev string) {
			if ev == "ready" {
				ready <- struct{}{}
			}
		})
	})
	select {
	case <-ready:
	case <-t.Context().Done():
		t.Fatal("initial path did not become ready")
	}
	e.online(t, true)
	s := e.session(t, "recovery", 0)
	ctx := t.Context()
	term, err := e.client.OpenTerminal(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	if _, err = term.Read(ctx); err != nil {
		t.Fatal(err)
	}
	e.backend.mu.Lock()
	native := e.backend.term
	e.backend.mu.Unlock()
	envelope, err := e.client.Seal(s.MachineID, s.ID, remoteclient.NewRequestID(), time.Now().Add(time.Minute), &pb.Command{Kind: &pb.Command_Send{Send: &pb.SendRequest{SessionId: s.ID, Text: "once", RequestId: "recovery-message"}}})
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { _, err := e.client.Forward(ctx, s.MachineID, envelope); finished <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("handler did not start")
	}
	changes <- 1
	select {
	case <-replacement:
	case <-ctx.Done():
		t.Fatal("network hint did not wake a new path")
	}
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("authenticated replacement did not become ready")
	}
	// The original handler is deliberately still blocked. A fresh harmless
	// operation proves the replacement is authenticated and executing calls.
	_, err = e.client.Do(ctx, s, &pb.Command{Kind: &pb.Command_RenameSession{RenameSession: &pb.RenameSessionRequest{SessionId: s.ID, Title: "new path"}}})
	if err != nil {
		t.Fatal(err)
	}
	if e.backend.sendCount() != 1 {
		t.Fatal("admitted operation repeated")
	}
	native.out <- []byte("healthy")
	f, err := term.Read(ctx)
	if err != nil || string(f.GetOutput()) != "healthy" {
		t.Fatalf("healthy terminal lost: %v", err)
	}
	if err = term.Send(ctx, &pb.TerminalFrame{Kind: &pb.TerminalFrame_Input{Input: []byte("once")}}); err != nil {
		t.Fatal(err)
	}
	select {
	case b := <-native.input:
		if string(b) != "once" {
			t.Fatal("input changed")
		}
	case <-ctx.Done():
		t.Fatal("input lost")
	}
	free()
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("original waiter remained stuck")
	}
	if _, err = e.client.Forward(ctx, s.MachineID, envelope, remoteclient.MayHaveBeenDispatched); err != nil {
		t.Fatal(err)
	}
	if e.backend.sendCount() != 1 {
		t.Fatal("original request was not deduplicated")
	}

}

func TestRecoveryDoesNotSuspectBeforeTwoHeartbeats(t *testing.T) {
	var attempts atomic.Int32
	var clockMu sync.Mutex
	fakeNow := time.Now()
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return fakeNow
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		fakeNow = fakeNow.Add(d)
		clockMu.Unlock()
	}
	hbProcessed := make(chan struct{}, 2)
	ticks := make(chan time.Time, 4)
	tickDone := make(chan struct{}, 4)
	e := setupWithHandler(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/stream" || attempts.Add(1) > 1 {
				next.ServeHTTP(w, r)
				return
			}
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer ws.CloseNow()
			if _, _, err = ws.Read(r.Context()); err != nil {
				return
			}
			ready, _ := proto.Marshal(&pb.ServerFrame{Kind: &pb.ServerFrame_Ready{Ready: &pb.Ready{}}})
			if ws.Write(r.Context(), websocket.MessageBinary, ready) != nil {
				return
			}
			hb, _ := proto.Marshal(&pb.ServerFrame{Kind: &pb.ServerFrame_Heartbeat{Heartbeat: &pb.Heartbeat{}}})
			if ws.Write(r.Context(), websocket.MessageBinary, hb) != nil {
				return
			}
			// Protocol 16 may send directed peer probes while the server stays
			// silent. Drain them without ending this deliberately quiet leg.
			for {
				if _, _, err := ws.Read(r.Context()); err != nil {
					return
				}
			}
		})
	})
	e.backend.add(t, "no-suspect")
	e.startRelayBackend(e.backend, func(r *relay.Relay) {
		relay.SetRecoveryNowForTest(r, nowFn)
		relay.SetRecoveryTicksForTest(r, ticks, func() {
			select {
			case tickDone <- struct{}{}:
			default:
			}
		})
		relay.SetOnFrameForTest(r, func(isHeartbeat bool) {
			if isHeartbeat {
				select {
				case hbProcessed <- struct{}{}:
				default:
				}
			}
		})
	})
	select {
	case <-hbProcessed:
	case <-t.Context().Done():
		t.Fatal("first heartbeat was not processed")
	}
	// With only 1 heartbeat observed, silence threshold must remain at 60s rather than 3s/15s.
	advance(50 * time.Second)
	for range 2 {
		ticks <- nowFn()
		select {
		case <-tickDone:
		case <-t.Context().Done():
			t.Fatal("recovery tick did not run")
		}
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("suspected leg before 2 heartbeats: attempts=%d", got)
	}
}

func TestRecoveryPreservesReadyCandidateOnHintUnlessRouteGone(t *testing.T) {
	for _, tc := range []struct {
		name           string
		routeAvailable bool
		wantAttempts   int32
	}{
		{name: "valid_route_kept", routeAvailable: true, wantAttempts: 2},
		{name: "gone_route_discarded", routeAvailable: false, wantAttempts: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			e := setupWithHandler(t, func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/v1/stream" {
						attempts.Add(1)
					}
					next.ServeHTTP(w, r)
				})
			})
			e.backend.add(t, "candidate")
			changes := make(chan uint64, 4)
			ready := make(chan struct{}, 8)
			hint2Seen := make(chan struct{})
			var hints atomic.Int32
			ticks := make(chan time.Time, 4)
			tickDone := make(chan struct{}, 4)
			var injected atomic.Bool
			e.startRelayBackend(e.backend, func(r *relay.Relay) {
				relay.SetNetworkChangesForTest(r, changes)
				relay.SetRouteAvailableForTest(r, func(net.IP) bool { return tc.routeAvailable })
				relay.SetRecoveryTicksForTest(r, ticks, func() {
					select {
					case tickDone <- struct{}{}:
					default:
					}
				})
				relay.ObserveRecoveryForTest(r, func(ev string) {
					if ev == "ready" {
						ready <- struct{}{}
					} else if ev == "hint" {
						if hints.Add(1) == 2 {
							close(hint2Seen)
						}
					}
				})
				relay.SetBeforeDialResultForTest(r, func(gen uint64) {
					if gen == 1 && injected.CompareAndSwap(false, true) {
						changes <- 2
						select {
						case <-hint2Seen:
						case <-t.Context().Done():
						}
					}
				})
			})
			select {
			case <-ready:
			case <-t.Context().Done():
				t.Fatal("initial ready timeout")
			}
			changes <- 1
			select {
			case <-ready:
			case <-t.Context().Done():
				t.Fatal("recovery ready timeout")
			}
			// Drive two full recovery loop iterations after ready so any extra
			// dial triggered by the hint would already have been launched.
			for range 2 {
				ticks <- time.Now()
				select {
				case <-tickDone:
				case <-t.Context().Done():
					t.Fatal("recovery tick timeout")
				}
			}
			if got := attempts.Load(); got != tc.wantAttempts {
				t.Fatalf("%s: /v1/stream attempts=%d, want %d", tc.name, got, tc.wantAttempts)
			}
		})
	}
}

type manualDialDeadlineCtx struct {
	context.Context
	done    chan struct{}
	once    sync.Once
	mu      sync.Mutex
	err     error
	stopPar func() bool
}

func newManualDialDeadlineCtx(parent context.Context) (ctx *manualDialDeadlineCtx, expire func(), cancel func()) {
	c := &manualDialDeadlineCtx{
		Context: parent,
		done:    make(chan struct{}),
	}
	finish := func(err error) {
		c.once.Do(func() {
			c.mu.Lock()
			c.err = err
			c.mu.Unlock()
			close(c.done)
		})
	}
	c.stopPar = context.AfterFunc(parent, func() {
		finish(parent.Err())
	})
	expire = func() {
		c.stopPar()
		finish(context.DeadlineExceeded)
	}
	cancel = func() {
		c.stopPar()
		finish(context.Canceled)
	}
	return c, expire, cancel
}

func (c *manualDialDeadlineCtx) Done() <-chan struct{} { return c.done }
func (c *manualDialDeadlineCtx) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func TestRecoveryDialBudgetFirstLoginVsCachedNetworkChange(t *testing.T) {
	const readyTimeout = 5500 * time.Millisecond
	var relayStarted, firstReady atomic.Bool
	var streamAttempts atomic.Int32
	loginEntered := make(chan struct{}, 1)
	releaseLogin := make(chan struct{})
	var releaseLoginOnce sync.Once
	freeLogin := func() { releaseLoginOnce.Do(func() { close(releaseLogin) }) }
	defer freeLogin()

	stream2Entered := make(chan struct{}, 1)
	stream2Canceled := make(chan struct{}, 1)
	e := setupWithHandler(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if relayStarted.Load() && !firstReady.Load() && strings.HasSuffix(r.URL.Path, "/Login") {
				select {
				case loginEntered <- struct{}{}:
				default:
				}
				select {
				case <-releaseLogin:
				case <-r.Context().Done():
					return
				}
			}
			if relayStarted.Load() && r.URL.Path == "/v1/stream" {
				if streamAttempts.Add(1) == 2 {
					select {
					case stream2Entered <- struct{}{}:
					default:
					}
					<-r.Context().Done()
					select {
					case stream2Canceled <- struct{}{}:
					default:
					}
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	})
	e.backend.add(t, "budget")
	changes := make(chan uint64, 1)
	ready := make(chan struct{}, 4)
	type dialAttempt struct {
		budget time.Duration
		expire func()
	}
	dialAttempts := make(chan dialAttempt, 8)
	relayStarted.Store(true)
	e.startRelayBackend(e.backend, func(r *relay.Relay) {
		relay.SetReadyTimeoutForTest(r, readyTimeout)
		relay.SetRecoveryTicksForTest(r, make(chan time.Time), nil)
		relay.SetNetworkChangesForTest(r, changes)
		relay.SetDialWithTimeoutForTest(r, func(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
			ctx, expire, cancel := newManualDialDeadlineCtx(parent)
			dialAttempts <- dialAttempt{budget: d, expire: expire}
			return ctx, cancel
		})
		relay.ObserveRecoveryForTest(r, func(ev string) {
			if ev == "ready" {
				ready <- struct{}{}
			}
		})
	})

	// Initial login dial keeps the full readyTimeout (not narrowed to 3s).
	var attempt1 dialAttempt
	select {
	case attempt1 = <-dialAttempts:
	case <-t.Context().Done():
		t.Fatal("initial dial did not start")
	}
	if attempt1.budget != readyTimeout {
		t.Fatalf("first dial budget=%v, want full readyTimeout %v", attempt1.budget, readyTimeout)
	}
	select {
	case <-loginEntered:
	case <-t.Context().Done():
		t.Fatal("initial dial did not reach /Login")
	}
	freeLogin()
	select {
	case <-ready:
	case <-t.Context().Done():
		t.Fatal("first dial did not become ready")
	}
	firstReady.Store(true)
	if streamAttempts.Load() != 1 || len(dialAttempts) != 0 {
		t.Fatalf("first dial retried unexpectedly: streamAttempts=%d, extraDials=%d", streamAttempts.Load(), len(dialAttempts))
	}

	// Network change with a cached token narrows the dial budget to 3s and recovers after timeout.
	changes <- 1
	var attempt2 dialAttempt
	select {
	case attempt2 = <-dialAttempts:
	case <-t.Context().Done():
		t.Fatal("cached network recovery dial did not start")
	}
	if attempt2.budget != 3*time.Second {
		t.Fatalf("cached network recovery dial budget=%v, want 3s", attempt2.budget)
	}
	select {
	case <-stream2Entered:
	case <-t.Context().Done():
		t.Fatal("cached network recovery dial did not reach /v1/stream")
	}
	attempt2.expire()
	select {
	case <-stream2Canceled:
	case <-t.Context().Done():
		t.Fatal("cached network recovery dial did not cancel on budget expiry")
	}
	var attempt3 dialAttempt
	select {
	case attempt3 = <-dialAttempts:
	case <-t.Context().Done():
		t.Fatal("recovery did not retry after narrowed dial timeout")
	}
	if attempt3.budget != 3*time.Second {
		t.Fatalf("cached network recovery retry budget=%v, want 3s", attempt3.budget)
	}
	select {
	case <-ready:
	case <-t.Context().Done():
		t.Fatal("recovery did not become ready after narrowed dial timeout")
	}
}

func TestRecoverySecurityFailureBlocksWakeNotNetworkChange(t *testing.T) {
	var failSecurity atomic.Bool
	secFailed := make(chan struct{}, 16)
	e := setupWithHandler(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/GetSecurityStates") {
				if failSecurity.Load() {
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					select {
					case secFailed <- struct{}{}:
					default:
					}
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	})
	e.backend.add(t, "security-gate")
	changes := make(chan uint64, 2)
	wakes := make(chan struct{}, 2)
	ready := make(chan struct{}, 8)
	e.startRelayBackend(e.backend, func(r *relay.Relay) {
		relay.SetSecurityIntervalForTest(r, 40*time.Millisecond)
		relay.SetRecoveryTicksForTest(r, make(chan time.Time), nil)
		relay.SetNetworkChangesForTest(r, changes)
		relay.SetWakeEventsForTest(r, wakes)
		relay.ObserveRecoveryForTest(r, func(ev string) {
			if ev == "ready" {
				ready <- struct{}{}
			}
		})
	})
	select {
	case <-ready:
	case <-t.Context().Done():
		t.Fatal("initial ready timeout")
	}
	failSecurity.Store(true)
	changes <- 1
	select {
	case <-ready:
	case <-t.Context().Done():
		t.Fatal("pure network change must not be blocked by GetSecurityStates failure")
	}
	select {
	case <-secFailed:
	case <-t.Context().Done():
		t.Fatal("expected background security sync to keep polling after network change")
	}

	for len(secFailed) > 0 {
		<-secFailed
	}
	wakes <- struct{}{}
	// Wait for two failed GetSecurityStates retries after wake; wake must stay blocked throughout.
	for range 2 {
		select {
		case <-ready:
			t.Fatal("wake must remain blocked while GetSecurityStates fails")
		case <-secFailed:
		case <-t.Context().Done():
			t.Fatal("timed out waiting for failed security sync retries after wake")
		}
	}
	select {
	case <-ready:
		t.Fatal("wake must remain blocked while GetSecurityStates fails")
	default:
	}
	failSecurity.Store(false)
	select {
	case <-ready:
	case <-t.Context().Done():
		t.Fatal("wake did not recover once GetSecurityStates succeeded")
	}
}
