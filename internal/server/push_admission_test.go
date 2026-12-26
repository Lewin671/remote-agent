package server

import (
	"context"
	"database/sql"
	"errors"
	"github.com/Lewin671/remote-agent/internal/e2e"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func stallPushReaderPool(t *testing.T, st *store) func() {
	t.Helper()
	var conns []*sql.Conn
	for range st.reader.Stats().MaxOpenConnections {
		c, err := st.reader.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	return func() {
		for _, c := range conns {
			c.Close()
		}
		conns = nil
	}
}

func TestPushQueryCancellationDoesNotHoldAdmissionLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ts := newPushAdmissionServer(t)
		release := stallPushReaderPool(t, ts.srv.store)
		defer release()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- ts.srv.push.notify(ctx, ts.tenant(), "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "key")
		}()
		synctest.Wait()
		if !ts.srv.push.mu.TryLock() {
			t.Fatal("database wait holds push admission lock")
		}
		ts.srv.push.mu.Unlock()
		cancel()
		synctest.Wait()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("query cancellation: %v", err)
			}
		default:
			t.Fatal("cancellation did not end database wait")
		}
	})
}

func TestPushRechecksAdmissionAfterQuery(t *testing.T) {
	for _, change := range []string{"dedupe", "recent capacity", "delivery capacity"} {
		t.Run(change, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ts := newPushAdmissionServer(t)
				p := ts.srv.push
				// A target makes delivery-capacity rejection observable; its invalid
				// subscription avoids network calls if a broken implementation admits it.
				seedPushAccount(t, ts, ts.acct(), "phone")
				if _, err := ts.srv.store.db.Exec(`INSERT INTO push_subs VALUES ('phone', ?, '{}', ?)`, ts.acct(), kindBit(pb.NotifyKind_NOTIFY_KIND_ATTENTION)); err != nil {
					t.Fatal(err)
				}
				release := stallPushReaderPool(t, ts.srv.store)
				defer release()
				done := make(chan error, 1)
				go func() {
					done <- p.notify(context.Background(), ts.tenant(), "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, nil, "key")
				}()
				synctest.Wait()
				if !p.mu.TryLock() {
					t.Fatal("query holds mutex")
				}
				key := pushRecentKey(ts.acct(), "s", pb.NotifyKind_NOTIFY_KIND_ATTENTION, "key")
				switch change {
				case "dedupe":
					p.regular.recordRecentLocked(key, ts.acct(), time.Now().Add(-time.Minute))
				case "recent capacity":
					for i := range maxAccountPushRecent {
						p.regular.recordRecentLocked(string(rune(i)), ts.acct(), time.Now())
					}
				case "delivery capacity":
					p.regular.busy[ts.acct()] = maxAccountPushDeliveries
				}
				p.mu.Unlock()
				release()
				err := <-done
				if change == "dedupe" {
					if err != nil {
						t.Fatal(err)
					}
				} else if !errors.Is(err, errPushBusy) {
					t.Fatalf("admission after capacity changed: %v", err)
				}
				synctest.Wait()
				if change == "dedupe" && (len(p.regular.recent) != 1 || time.Since(p.regular.recent[key].at) != time.Minute) {
					t.Fatal("duplicate changed recent keys")
				}
				if change != "dedupe" {
					if _, ok := p.regular.recent[key]; ok {
						t.Fatal("rejected work consumed dedupe key")
					}
				}
				if len(p.regular.deliveries) != 0 {
					t.Fatal("partial reservation")
				}
			})
		})
	}
}

// No HTTP or maintenance goroutines may access the database from outside
// the synctest bubble while it owns database/sql wait channels.
func newPushAdmissionServer(t *testing.T) *testServer {
	st, err := openStore(filepath.Join(t.TempDir(), "push.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	srv := &Server{store: st, ctx: context.Background()}
	srv.push, err = newPusher(srv)
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := e2e.Derive(e2e.NewKey())
	return &testServer{srv: srv, keys: keys}
}
