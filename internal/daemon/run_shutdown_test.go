package daemon

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"

	"github.com/Lewin671/remote-agent/internal/updater"
)

func newRunHarness(t *testing.T) *restoreHarness {
	r := newRestoreHarness(t)
	dir, err := os.MkdirTemp("/tmp", "ra-run-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	r.d.dir = dir
	r.d.uploads = newUploads(dir)
	r.d.uploads.limits = func() int64 { return r.d.settings().ImageUploadQuotaBytes }
	r.d.uploads.pins = r.d.protectedImageSessions
	if err := updater.EnsureState(dir); err != nil {
		t.Fatal(err)
	}
	return r
}

// pipeListener is an in-memory net.Listener backed by net.Pipe so serveLocal
// tests can run deterministically inside testing/synctest without OS sockets.
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

func (l *pipeListener) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.closed:
		client.Close()
		server.Close()
		return nil, net.ErrClosed
	case <-ctx.Done():
		client.Close()
		server.Close()
		return nil, ctx.Err()
	}
}

func TestRunWaitsForStartedBeforeUnlock(t *testing.T) {
	// Run holds daemon.lock and executes a freshly written tmux script. Keep
	// this in the serial phase: concurrent forks can inherit those descriptors.
	synctest.Test(t, func(t *testing.T) {
		r := newRunHarness(t)
		ready, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		r.d.cfg.Started = func(ctx context.Context) {
			close(ready)
			<-ctx.Done()
			close(canceled)
			<-release
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- r.d.Run(ctx) }()
		select {
		case <-ready:
		case err := <-done:
			t.Fatalf("startup: %v", err)
		}
		cancel()
		<-canceled
		// After cancel, serveLocal closes its listener and every background loop
		// exits, leaving only Run (durably blocked in background.Wait) and
		// Started (durably blocked on <-release). If background.Wait were
		// removed, Run would finish and send on done before synctest.Wait returns.
		synctest.Wait()
		select {
		case err := <-done:
			close(release)
			t.Fatalf("Run returned before Started finished: %v", err)
		default:
		}
		lock, err := os.OpenFile(filepath.Join(r.d.dir, "daemon.lock"), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			close(release)
			t.Fatal("daemon lock released before workers finished")
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatalf("daemon lock still held after Run returned: %v", err)
		}
	})
}

func TestRunStartupFailureCancelsRestoredWorkers(t *testing.T) {
	// Run holds daemon.lock and executes a freshly written tmux script. Keep
	// this in the serial phase: concurrent forks can inherit those descriptors.
	r := newRunHarness(t)
	r.save(meta{ID: "00000000000000ab"}, true)
	if err := os.WriteFile(filepath.Join(r.d.dir, "schedules.json"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := r.d.Run(ctx); err == nil {
		t.Fatal("accepted broken schedules")
	}
	if r.d.ctx.Err() == nil {
		t.Fatal("startup failure left daemon context alive")
	}
	s := r.session("00000000000000ab")
	select {
	case <-s.done:
	default:
		t.Fatal("Run returned before restored workers finished")
	}
	if s.meta.Exited {
		t.Fatal("shutdown marked native CLI exited")
	}
}

type shutdownPollTerm struct {
	terminal
	entered, release chan struct{}
}

func (f *shutdownPollTerm) Poll(ctx context.Context) (string, bool, error) {
	close(f.entered)
	<-f.release // stand in for an event commit that is already in progress
	return "", true, ctx.Err()
}

func TestRunWaitsForSessionWorkers(t *testing.T) {
	// Run holds daemon.lock and executes a freshly written tmux script. Keep
	// this in the serial phase: concurrent forks can inherit those descriptors.
	synctest.Test(t, func(t *testing.T) {
		r := newRunHarness(t)
		h := newHarness(t, Config{})
		h.s.d = r.d
		term := &shutdownPollTerm{terminal: h.term, entered: make(chan struct{}), release: make(chan struct{})}
		h.s.term = term
		r.d.cfg.Started = func(ctx context.Context) {
			r.d.mu.Lock()
			r.d.sessions[h.s.meta.ID] = h.s
			r.d.mu.Unlock()
			h.s.start(ctx)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- r.d.Run(ctx) }()
		<-term.entered
		cancel()
		// After cancel, serveLocal closes its listener and every background loop
		// exits, leaving only Run (durably blocked in sessionWorkers.Wait) and
		// Poll (durably blocked on <-term.release).
		synctest.Wait()
		select {
		case err := <-done:
			close(term.release)
			t.Fatalf("Run returned before poll worker finished: %v", err)
		default:
		}
		close(term.release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !h.term.Alive() {
			t.Fatal("shutdown killed native CLI")
		}
	})
}

func TestServeLocalWaitsForHTTPDrain(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ln := newPipeListener()
		entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var releaseOnce sync.Once
		releaseHandler := func() { releaseOnce.Do(func() { close(release) }) }
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- serveLocal(ctx, ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				<-r.Context().Done()
				close(canceled)
				<-release
				w.WriteHeader(http.StatusNoContent)
			}))
		}()
		client := &http.Client{Transport: &http.Transport{DialContext: ln.DialContext}}
		defer client.CloseIdleConnections()
		clientDone := make(chan struct{})
		defer func() {
			releaseHandler()
			<-clientDone
		}()
		go func() {
			defer close(clientDone)
			resp, err := client.Get("http://local/")
			if err == nil {
				resp.Body.Close()
			}
		}()
		<-entered
		cancel()
		<-canceled
		// synctest.Wait() does not return until serveLocal is durably blocked
		// waiting on <-drained (or, on regression, has already returned into done).
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("Serve returned before HTTP drain: %v", err)
		default:
		}
		releaseHandler()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}
