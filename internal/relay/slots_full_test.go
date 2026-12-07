package relay_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/relay"
	"github.com/Lewin671/remote-agent/internal/remoteclient"
	"github.com/Lewin671/remote-agent/internal/transport"
)

// Real local server + encrypted WS + production admission and execution pools.
func TestFullOrdinaryPoolLeavesInteractionsAndCoalescesDuplicate(t *testing.T) {
	var forwards atomic.Int32
	e := setupWithHandler(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/Forward") {
				forwards.Add(1)
			}
			next.ServeHTTP(w, r)
		})
	})
	e.backend.add(t, "sess1")
	entered := make(chan struct{}, 9)
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	var executions atomic.Int32
	e.backend.normalResult = func(ctx context.Context) error {
		executions.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	r := e.startRelay()
	s := e.session(t, "sess1", 0)
	e.online(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	envs := make([]*pb.Envelope, 9)
	for i := range envs {
		var err error
		envs[i], err = e.client.Seal(s.MachineID, s.ID, remoteclient.NewRequestID(), time.Now().Add(time.Minute), &pb.Command{Kind: &pb.Command_RenameSession{RenameSession: &pb.RenameSessionRequest{SessionId: s.ID, Title: fmt.Sprintf("ordinary-%d", i)}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	results := make(chan error, 10)
	forward := func(i int) { _, err := e.client.Forward(ctx, s.MachineID, envs[i]); results <- err }
	for i := range 4 {
		go forward(i)
	}
	for range 4 {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("execution slots did not fill")
		}
	}
	// Submit the queued ordinary requests and duplicate only after the first
	// four have left admission's per-peer frame queue (PeerEntries=8).
	for i := 4; i < 9; i++ {
		go forward(i)
	}
	go forward(0)
	// Wait until all 5 queued ordinary requests sit in the daemon's ordinary
	// scheduler queue (and all 10 forwards including the duplicate entered the
	// server), then send interactive commands as an end-to-end barrier.
	waitFor(t, "5 ordinary calls queued in daemon scheduler", func() bool {
		return relay.QueuedCallsForTest(r)[transport.Ordinary] == 5 && forwards.Load() >= 10
	})
	for _, command := range []*pb.Command{
		{Kind: &pb.Command_Send{Send: &pb.SendRequest{SessionId: s.ID, Text: "interactive"}}},
		{Kind: &pb.Command_ResolveApproval{ResolveApproval: &pb.ResolveApprovalRequest{SessionId: s.ID, ApprovalId: "fixture-approval", Allow: true}}},
	} {
		if _, err := e.client.Do(ctx, s, command); err != nil {
			t.Fatalf("ordinary saturation blocked interaction: %v", err)
		}
	}
	select {
	case err := <-results:
		t.Fatalf("full slots returned before release: %v", err)
	default:
	}
	if n := executions.Load(); n != 4 {
		t.Fatalf("executed while full: %d", n)
	}
	if q := relay.QueuedCallsForTest(r)[transport.Ordinary]; q != 5 {
		t.Fatalf("ordinary queue drained while slots held: got %d, want 5", q)
	}
	once.Do(func() { close(release) })
	for range 10 {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("queued request never completed")
		}
	}
	if n := executions.Load(); n != 9 {
		t.Fatalf("wanted nine unique callbacks, got %d", n)
	}
}
