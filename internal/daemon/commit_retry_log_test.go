package daemon

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestRetryingCommitFailureUsesOnlyRateLimitedStorageLog(t *testing.T) {
	for _, fault := range []string{"events", "queue"} {
		t.Run(fault, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				sink := &diagnosticLogs{}
				h := newHarness(t, Config{
					RetryInterval: 10 * time.Millisecond,
					Logger:        slog.New(sink),
				})
				if _, err := h.s.send("one", "r1"); err != nil {
					t.Fatal(err)
				}
				h.s.checkScreen()
				h.s.checkScreen()
				if fault == "events" {
					h.s.log.Close()
				} else {
					path := filepath.Join(h.dir, "queue.json")
					if err := os.Rename(path, path+".saved"); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(path, 0700); err != nil {
						t.Fatal(err)
					}
				}
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan struct{})
				go func() { h.s.injectLoop(ctx); close(done) }()
				defer func() { cancel(); <-done }()
				// Wait for the first failed attempt to log and arm the retry timer.
				synctest.Wait()
				// Advance virtual time across 10 retry ticks: none may log again.
				time.Sleep(100 * time.Millisecond)
				synctest.Wait()
				cancel()
				<-done
				sink.mu.Lock()
				defer sink.mu.Unlock()
				n := 0
				for _, msg := range sink.messages {
					if msg == "inject" {
						t.Fatal("duplicate storage warnings bypassed rate limit")
					}
					if msg == "session storage failure" {
						n++
					}
				}
				if n != 1 {
					t.Fatalf("storage fault logs=%d; want one", n)
				}
			})
		})
	}
}
