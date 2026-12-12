package main

import (
	"bufio"
	"context"
	"database/sql"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/Lewin671/remote-agent/internal/server"
	_ "modernc.org/sqlite"
)

// pipeListener keeps HTTP I/O inside the synctest bubble, so waiting for
// Shutdown and an active request is deterministic without polling timers.
type pipeListener struct {
	conn     net.Conn
	accepted bool
	closed   chan struct{}
	once     sync.Once
}

func (l *pipeListener) Accept() (net.Conn, error) {
	if !l.accepted {
		l.accepted = true
		return l.conn, nil
	}
	<-l.closed
	return nil, net.ErrClosed
}
func (l *pipeListener) Close() error   { l.once.Do(func() { close(l.closed) }); return nil }
func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{} }

func TestServeHTTPWaitsForShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		defer func() {
			select {
			case <-release:
			default:
				close(release)
			}
		}()
		hs := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(entered)
			<-release
			w.Write([]byte("finished"))
		})}
		serverConn, clientConn := net.Pipe()
		defer clientConn.Close()
		ln := &pipeListener{conn: serverConn, closed: make(chan struct{})}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- serveHTTP(ctx, hs, ln) }()
		response := make(chan error, 1)
		go func() {
			req, _ := http.NewRequest("GET", "http://example.com/", nil)
			err := req.Write(clientConn)
			if err == nil {
				var res *http.Response
				res, err = http.ReadResponse(bufio.NewReader(clientConn), req)
				if err == nil {
					_, err = io.ReadAll(res.Body)
					res.Body.Close()
				}
			}
			response <- err
		}()
		<-entered
		cancel()
		synctest.Wait()
		returned := false
		select {
		case err := <-done:
			returned = true
			t.Errorf("returned before active request completed: %v", err)
		default:
		}
		close(release)
		if err := <-response; err != nil {
			t.Fatal(err)
		}
		if !returned {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestRunAdminAccountsArgsAndDBError(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "admin.db")
	srv, err := server.New(server.Config{DBPath: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}

	// Extra arguments to `admin accounts` must fail with usage exit code 2.
	if code := runAdmin([]string{"-db", dbPath, "accounts", "unexpected"}); code != 2 {
		t.Fatalf("admin accounts with extra arg returned %d, want 2", code)
	}
	// Normal `admin accounts` returns 0.
	if code := runAdmin([]string{"-db", dbPath, "accounts"}); code != 0 {
		t.Fatalf("admin accounts returned %d, want 0", code)
	}

	// Break the accounts table while keeping schemaVersion valid so OpenAdmin
	// succeeds and a.Accounts(ctx) fails: runAdmin must return 1 (not shadowed 0).
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE accounts`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()

	if code := runAdmin([]string{"-db", dbPath, "accounts"}); code != 1 {
		t.Fatalf("admin accounts after DB query failure returned %d, want 1", code)
	}
}
