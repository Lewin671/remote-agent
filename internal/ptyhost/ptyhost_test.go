package ptyhost

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/creack/pty"
)

func shortTempDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "ra-pty")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func waitForSocket(t *testing.T, path string) *Conn {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := Dial(path); err == nil {
			return c
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("socket %s never came up", path)
	return nil
}

// A command started with an environment of its own gets exactly that
// environment: nothing of the host process's leaks into it. The login
// shell a client-created session runs must not inherit the daemon's.
func TestRunEnvReplacesTheHostEnvironment(t *testing.T) {
	dir := shortTempDir(t)
	sock := filepath.Join(dir, "c.sock")
	out := filepath.Join(dir, "out")
	t.Setenv("RA_HOST_ONLY", "host")

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdinW.Close()
	code, err := run(sock, []string{"/bin/sh", "-c", `printf '%s|%s' "$RA_ONLY" "$RA_HOST_ONLY" > ` + out},
		stdinR, io.Discard, runOptions{env: []string{"RA_ONLY=session", "PATH=" + os.Getenv("PATH")}})
	if err != nil || code != 0 {
		t.Fatalf("run: %d %v", code, err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "session|" {
		t.Fatalf("the command saw %q, want the given environment only", got)
	}
}

// Local bytes typed while input is held must reach the child after the
// injected bytes, not interleaved with them and not lost.
func TestHoldBuffersLocalInput(t *testing.T) {
	dir := shortTempDir(t)
	sock := filepath.Join(dir, "c.sock")
	out := filepath.Join(dir, "out")
	ready := filepath.Join(dir, "ready")

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdinW.Close()

	var localMu sync.Mutex
	var localBuf []byte
	localCh := make(chan struct{}, 8)
	done := make(chan int, 1)
	go func() {
		code, err := run(sock, []string{"/bin/sh", "-c", "stty raw -echo; printf ready > " + ready + "; head -c 2 > " + out + "; printf read > " + ready + ".prefix; head -c 10 >> " + out}, stdinR, io.Discard, runOptions{
			onLocal: func(b []byte) {
				localMu.Lock()
				localBuf = append(localBuf, b...)
				localMu.Unlock()
				select {
				case localCh <- struct{}{}:
				default:
				}
			},
		})
		if err != nil {
			t.Error(err)
		}
		done <- code
	}()

	c := waitForSocket(t, sock)
	defer c.Close()
	if err := waitForFile(ready, 5*time.Second); err != nil {
		t.Fatal(err)
	}

	if _, err := stdinW.Write([]byte("ab")); err != nil {
		t.Fatal(err)
	}
	if err := waitForFile(ready+".prefix", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Hold(30 * time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := stdinW.Write([]byte("cdef")); err != nil {
		t.Fatal(err)
	}
	for {
		localMu.Lock()
		gotLocal := string(localBuf)
		localMu.Unlock()
		if gotLocal == "abcdef" {
			break
		}
		select {
		case <-localCh:
		case <-t.Context().Done():
			t.Fatalf("local bytes did not reach host: got %q", gotLocal)
		}
	}
	if err := c.Write([]byte("XYZWVU")); err != nil {
		t.Fatal(err)
	}
	if err := c.Release(); err != nil {
		t.Fatal(err)
	}

	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("child exit code %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("child did not exit")
	}
	got, _ := os.ReadFile(out)
	if string(got) != "abXYZWVUcdef" {
		t.Fatalf("child read %q, want %q", got, "abXYZWVUcdef")
	}
}

// Closing the control connection releases a hold it made.
func TestDisconnectReleasesHold(t *testing.T) {
	dir := shortTempDir(t)
	sock := filepath.Join(dir, "c.sock")
	out := filepath.Join(dir, "out")
	ready := filepath.Join(dir, "ready")
	stdinR, stdinW, _ := os.Pipe()
	defer stdinW.Close()
	var localMu sync.Mutex
	var localBuf []byte
	localCh := make(chan struct{}, 8)
	done := make(chan int, 1)
	go func() {
		code, _ := run(sock, []string{"/bin/sh", "-c", "stty raw -echo; printf ready > " + ready + "; head -c 3 > " + out}, stdinR, io.Discard, runOptions{
			onLocal: func(b []byte) {
				localMu.Lock()
				localBuf = append(localBuf, b...)
				localMu.Unlock()
				select {
				case localCh <- struct{}{}:
				default:
				}
			},
		})
		done <- code
	}()
	c := waitForSocket(t, sock)
	if err := waitForFile(ready, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Hold(30 * time.Second); err != nil {
		t.Fatal(err)
	}
	stdinW.Write([]byte("abc"))
	for {
		localMu.Lock()
		gotLocal := string(localBuf)
		localMu.Unlock()
		if gotLocal == "abc" {
			break
		}
		select {
		case <-localCh:
		case <-t.Context().Done():
			t.Fatalf("local bytes did not reach the host: got %q", gotLocal)
		}
	}
	c.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("held input was not released after disconnect")
	}
	got, _ := os.ReadFile(out)
	if string(got) != "abc" {
		t.Fatalf("got %q", got)
	}
}

// A second controller can neither take over nor break a hold.
func TestHoldIsExclusive(t *testing.T) {
	dir := shortTempDir(t)
	sock := filepath.Join(dir, "c.sock")
	stdinR, stdinW, _ := os.Pipe()
	defer stdinW.Close()
	go run(sock, []string{"/bin/sh", "-c", "sleep 5"}, stdinR, io.Discard, runOptions{})
	a := waitForSocket(t, sock)
	defer a.Close()
	b := waitForSocket(t, sock)
	defer b.Close()
	if _, err := a.Hold(time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Hold(time.Second); err == nil {
		t.Fatal("second controller took the hold")
	}
	if err := b.Write([]byte("x")); err == nil {
		t.Fatal("second controller wrote during the hold")
	}
	if err := b.Release(); err != nil {
		t.Fatal(err)
	}
	if st, _ := a.Status(); !st.Held {
		t.Fatal("another controller's release ended the hold")
	}
	if err := a.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Hold(time.Second); err != nil {
		t.Fatalf("hold after release: %v", err)
	}
}

func TestListenMakesControlDirectoryPrivate(t *testing.T) {
	dir := shortTempDir(t)
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "private.sock")
	ln, err := listen(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	defer os.Remove(socket)
	for _, item := range []struct {
		path string
		perm os.FileMode
	}{{dir, 0o700}, {socket, 0o600}} {
		fi, err := os.Stat(item.path)
		if err != nil || fi.Mode().Perm() != item.perm {
			t.Fatalf("permissions for %s: %v, %v", item.path, fi, err)
		}
	}
}

func TestExitedHostDoesNotRemoveReplacedSocket(t *testing.T) {
	h := startRunHelper(t, "prompt-hup")
	replacement, err := listen(h.socket)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	want, err := os.Stat(h.socket)
	if err != nil {
		t.Fatal(err)
	}

	if err := h.cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	if err := h.wait(3 * time.Second); err != nil {
		t.Fatal(err)
	}
	got, err := os.Stat(h.socket)
	if err != nil {
		t.Fatalf("new listener's socket was removed when the old host exited: %v", err)
	}
	if !os.SameFile(want, got) {
		t.Fatal("socket path no longer refers to the replacement listener")
	}
	c, err := Dial(h.socket)
	if err != nil {
		t.Fatalf("replacement socket no longer accepts connections: %v", err)
	}
	_ = c.Close()
}

// fakePTYWriter is an in-memory ptyWriter whose blocking writes honor
// SetWriteDeadline using virtual time inside testing/synctest bubbles.
type fakePTYWriter struct {
	mu       sync.Mutex
	deadline time.Time
	blocked  bool
	unblock  chan struct{}
	writing  chan struct{}
	buf      bytes.Buffer
}

func newFakePTYWriter(blocked bool) *fakePTYWriter {
	return &fakePTYWriter{
		blocked: blocked,
		unblock: make(chan struct{}),
		writing: make(chan struct{}, 8),
	}
}

func (w *fakePTYWriter) SetWriteDeadline(t time.Time) error {
	w.mu.Lock()
	w.deadline = t
	w.mu.Unlock()
	return nil
}

func (w *fakePTYWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	if !w.blocked {
		n, _ := w.buf.Write(p)
		w.mu.Unlock()
		return n, nil
	}
	unblock := w.unblock
	dl := w.deadline
	select {
	case w.writing <- struct{}{}:
	default:
	}
	w.mu.Unlock()

	if dl.IsZero() {
		<-unblock
	} else {
		rem := time.Until(dl)
		if rem <= 0 {
			return 0, os.ErrDeadlineExceeded
		}
		timer := time.NewTimer(rem)
		defer timer.Stop()
		select {
		case <-unblock:
		case <-timer.C:
			return 0, os.ErrDeadlineExceeded
		}
	}
	w.mu.Lock()
	n, _ := w.buf.Write(p)
	w.mu.Unlock()
	return n, nil
}

func (w *fakePTYWriter) releaseAll() {
	w.mu.Lock()
	if w.blocked {
		w.blocked = false
		close(w.unblock)
	}
	w.mu.Unlock()
}

func (w *fakePTYWriter) releaseOne() {
	w.mu.Lock()
	old := w.unblock
	w.unblock = make(chan struct{})
	close(old)
	w.mu.Unlock()
}

func (w *fakePTYWriter) bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.buf.Bytes()...)
}

// An expiry callback can already be running when renewal calls Timer.Stop.
// Reproduce its eventual arrival directly: an old callback must not release
// a renewed hold, or local keystrokes can enter a checked remote draft.
func TestExpiredCallbackCannotReleaseRenewedHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newFakePTYWriter(false)
		h := &Host{ptmx: w, cmd: &exec.Cmd{}}
		if err := h.hold(1, time.Second); err != nil {
			t.Fatal(err)
		}
		old := h.holdGeneration
		h.local([]byte("local draft"))
		if err := h.hold(1, time.Second); err != nil {
			t.Fatal(err)
		}
		h.expire(1, old)
		if !h.status().Held || string(h.pending) != "local draft" {
			t.Fatal("expired callback released renewed lease and flushed local input")
		}
		h.expire(1, h.holdGeneration)
		if h.status().Held {
			t.Fatal("current lease did not expire")
		}
		synctest.Wait()
		if got := string(w.bytes()); got != "local draft" {
			t.Fatalf("buffered input = %q, want %q", got, "local draft")
		}
	})
}

func TestExpiredCallbackCannotReleaseReacquiredHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &Host{ptmx: newFakePTYWriter(false), cmd: &exec.Cmd{}}
		if err := h.hold(1, time.Second); err != nil {
			t.Fatal(err)
		}
		old := h.holdGeneration
		h.release(1)
		if err := h.hold(1, time.Second); err != nil {
			t.Fatal(err)
		}
		defer h.release(1)
		h.expire(1, old)
		if !h.status().Held {
			t.Fatal("expired callback released reacquired hold")
		}
	})
}

type failingWriter struct{ marker string }

func (w failingWriter) Write([]byte) (int, error) {
	_ = os.WriteFile(w.marker, []byte("failed"), 0o600)
	return 0, errors.New("stdout closed")
}

type runHelper struct {
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	done       chan struct{}
	waitErr    error
	childPID   int
	socket     string
	result     string
	marker     string
	complete   string
	term       string
	child      string
	grandchild string
}

func startRunHelper(t *testing.T, mode string) *runHelper {
	t.Helper()
	dir := shortTempDir(t)
	h := &runHelper{
		socket:     filepath.Join(dir, "control.sock"),
		result:     filepath.Join(dir, "result"),
		marker:     filepath.Join(dir, "marker"),
		complete:   filepath.Join(dir, "complete"),
		term:       filepath.Join(dir, "term"),
		child:      filepath.Join(dir, "child.pid"),
		grandchild: filepath.Join(dir, "grandchild.pid"),
	}
	h.cmd = exec.Command(os.Args[0], "-test.run=^TestPtyhostRunHelper$")
	h.cmd.Env = append(os.Environ(),
		"PTYHOST_TEST_MODE="+mode,
		"PTYHOST_TEST_SOCKET="+h.socket,
		"PTYHOST_TEST_RESULT="+h.result,
		"PTYHOST_TEST_MARKER="+h.marker,
		"PTYHOST_TEST_COMPLETE="+h.complete,
		"PTYHOST_TEST_TERM="+h.term,
		"PTYHOST_TEST_CHILD="+h.child,
		"PTYHOST_TEST_GRANDCHILD="+h.grandchild,
	)
	var err error
	h.stdin, err = h.cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.stdin.Close() })
	h.cmd.Stdout, h.cmd.Stderr = io.Discard, io.Discard
	if err := h.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h.done = make(chan struct{})
	go func() {
		h.waitErr = h.cmd.Wait()
		close(h.done)
	}()
	t.Cleanup(func() { h.stop() })
	c := waitForHelperSocket(t, h)
	status, err := c.Status()
	_ = c.Close()
	if err != nil {
		t.Fatal(err)
	}
	h.childPID = status.PID
	return h
}

func waitForHelperSocket(t *testing.T, h *runHelper) *Conn {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-h.done:
			t.Fatalf("pty-host helper exited before socket appeared: %v", h.waitErr)
		default:
		}
		if c, err := Dial(h.socket); err == nil {
			return c
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("socket %s never came up", h.socket)
	return nil
}

func (h *runHelper) stop() {
	select {
	case <-h.done:
		return
	default:
	}
	if h.childPID > 0 {
		_ = syscall.Kill(-h.childPID, syscall.SIGKILL)
	}
	if h.cmd.Process != nil {
		_ = h.cmd.Process.Kill()
	}
	select {
	case <-h.done:
	case <-time.After(3 * time.Second):
	}
	if h.childPID > 0 {
		_ = syscall.Kill(-h.childPID, syscall.SIGKILL)
	}
}

func (h *runHelper) wait(d time.Duration) error {
	select {
	case <-h.done:
		return h.waitErr
	case <-time.After(d):
		return fmt.Errorf("pty-host helper did not exit within %s", d)
	}
}

func (h *runHelper) waitDone(t *testing.T) error {
	t.Helper()
	select {
	case <-h.done:
		return h.waitErr
	case <-t.Context().Done():
		t.Fatalf("pty-host helper did not exit: %v", t.Context().Err())
		return nil
	}
}

func (h *runHelper) waitForFile(t *testing.T, path string) {
	t.Helper()
	for {
		if st, err := os.Stat(path); err == nil && st.Size() > 0 {
			return
		}
		select {
		case <-h.done:
			if st, err := os.Stat(path); err == nil && st.Size() > 0 {
				return
			}
			t.Fatalf("pty-host helper exited before writing %s: %v", path, h.waitErr)
		case <-t.Context().Done():
			t.Fatalf("timed out waiting for %s: %v", path, t.Context().Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (h *runHelper) exitCode(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(h.result)
	if err != nil {
		t.Fatalf("read helper result: %v", err)
	}
	code, err := strconv.Atoi(string(b))
	if err != nil {
		t.Fatalf("helper result %q: %v", b, err)
	}
	return code
}

// TestPtyhostRunHelper runs run() in an isolated process so its signals and
// PTY lifetime can be controlled without affecting the test process.
func TestPtyhostRunHelper(t *testing.T) {
	mode := os.Getenv("PTYHOST_TEST_MODE")
	if mode == "" {
		return
	}
	socket := os.Getenv("PTYHOST_TEST_SOCKET")
	result := os.Getenv("PTYHOST_TEST_RESULT")
	marker := os.Getenv("PTYHOST_TEST_MARKER")
	complete := os.Getenv("PTYHOST_TEST_COMPLETE")
	grandchild := os.Getenv("PTYHOST_TEST_GRANDCHILD")
	child := os.Getenv("PTYHOST_TEST_CHILD")
	defer func() {
		if _, err := os.Stat(result); err == nil {
			return
		}
		if b, err := os.ReadFile(child); err == nil {
			if pid, err := strconv.Atoi(string(b)); err == nil {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
		}
	}()
	var script string
	var stdout io.Writer = io.Discard
	switch mode {
	case "failed-stdout", "failed-stdout-hup":
		stdout = failingWriter{marker: marker}
		script = "dd if=/dev/zero bs=65536 count=128 2>/dev/null; printf complete > " + shellQuote(complete)
		if mode == "failed-stdout-hup" {
			// Signal the child directly in this case: bulk PTY throughput
			// must not race the host's deliberately short shutdown grace.
			// Use a background sleep with wait so SIGHUP triggers the trap
			// immediately without fork churn under heavy load.
			trapCmd := "kill $pid 2>/dev/null; wait $pid 2>/dev/null; " + script + "; exit 0"
			script = "trap " + shellQuote(trapCmd) + ` HUP; sleep 60 & pid=$!; printf ready > "$PTYHOST_TEST_GRANDCHILD"; wait`
		}
	case "blocked-input":
		// Acknowledge the first byte before blocking further reads, so the
		// parent can synchronize on actual PTY I/O rather than client state.
		script = `stty raw -echo; printf ready > "$PTYHOST_TEST_GRANDCHILD"; dd bs=1 count=1 > "$PTYHOST_TEST_TERM" 2>/dev/null; printf started > "$PTYHOST_TEST_MARKER"; while [ ! -f "$PTYHOST_TEST_COMPLETE" ]; do sleep 0.01; done; cat >> "$PTYHOST_TEST_TERM"`
	case "ignore-signals":
		grandchildScript := "trap '' HUP TERM; printf '%s' \"$$\" > " + shellQuote(grandchild) + "; while :; do sleep 1; done"
		script = "trap '' HUP TERM; sh -c " + shellQuote(grandchildScript) + " & wait"
	case "prompt-hup":
		stdout = failingWriter{marker: marker}
		// Keep this handler prompt even on a busy machine. Large writes
		// during HUP are covered by TestRunDrainsOutputAfterStdoutFails.
		script = `trap 'printf hup; printf hup > "$PTYHOST_TEST_COMPLETE"; exit 23' HUP; trap 'printf term > "$PTYHOST_TEST_TERM"; exit 99' TERM; printf ready; printf ready > "$PTYHOST_TEST_GRANDCHILD"; while :; do sleep 0.01; done`
	default:
		t.Fatalf("unknown helper mode %q", mode)
	}
	script = `printf '%s' "$$" > "$PTYHOST_TEST_CHILD"; ` + script
	shutdown := runOptions{childSignalGrace: 150 * time.Millisecond, groupTermGrace: 150 * time.Millisecond}
	if mode == "prompt-hup" {
		shutdown.childSignalGrace = 5 * time.Second
	}
	code, err := run(socket, []string{"/bin/sh", "-c", script}, os.Stdin, stdout, shutdown)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if err := os.WriteFile(result, []byte(strconv.Itoa(code)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func TestRunDrainsOutputAfterStdoutFails(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"failed-stdout", "failed-stdout-hup"} {
		t.Run(mode, func(t *testing.T) {
			h := startRunHelper(t, mode)
			if mode == "failed-stdout-hup" {
				h.waitForFile(t, h.grandchild)
				if err := syscall.Kill(h.childPID, syscall.SIGHUP); err != nil {
					t.Fatal(err)
				}
			}
			h.waitForFile(t, h.marker)
			if err := h.waitDone(t); err != nil {
				t.Fatal(err)
			}
			if code := h.exitCode(t); code != 0 {
				t.Fatalf("child exit code %d, want 0", code)
			}
			if b, err := os.ReadFile(h.marker); err != nil || string(b) != "failed" {
				t.Fatalf("failing stdout marker = %q, err = %v", b, err)
			}
			if b, err := os.ReadFile(h.complete); err != nil || string(b) != "complete" {
				t.Fatalf("child completion marker = %q, err = %v", b, err)
			}
		})
	}
}

func TestRunSignalEscalatesToWholeProcessGroup(t *testing.T) {
	t.Parallel()
	h := startRunHelper(t, "ignore-signals")
	if err := waitForFile(h.grandchild, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(h.grandchild)
	if err != nil {
		t.Fatal(err)
	}
	grandchildPID, err := strconv.Atoi(string(b))
	if err != nil {
		t.Fatalf("grandchild PID %q: %v", b, err)
	}
	if err := h.cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	if err := h.waitDone(t); err != nil {
		t.Fatal(err)
	}
	if code := h.exitCode(t); code != 128+int(syscall.SIGKILL) {
		t.Fatalf("child exit code %d, want %d after SIGKILL", code, 128+int(syscall.SIGKILL))
	}
	if processRunning(h.childPID) {
		t.Fatalf("child process %d is still running", h.childPID)
	}
	if err := waitForProcessExit(grandchildPID, 2*time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestRunDoesNotEscalatePromptSIGHUPExit(t *testing.T) {
	t.Parallel()
	h := startRunHelper(t, "prompt-hup")
	if err := waitForFile(h.grandchild, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := waitForFile(h.marker, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := h.cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	if err := h.waitDone(t); err != nil {
		t.Fatal(err)
	}
	if code := h.exitCode(t); code != 23 {
		t.Fatalf("child exit code %d, want 23 from SIGHUP handler", code)
	}
	if b, err := os.ReadFile(h.marker); err != nil || string(b) != "failed" {
		t.Fatalf("failing stdout marker = %q, err = %v", b, err)
	}
	if b, err := os.ReadFile(h.complete); err != nil || string(b) != "hup" {
		t.Fatalf("signal handler marker = %q, err = %v", b, err)
	}
	if _, err := os.Stat(h.term); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("TERM handler ran, stat error = %v", err)
	}
}

func waitForFile(path string, d time.Duration) error {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		// Shell redirections create the file before writing to it.
		if st, err := os.Stat(path); err == nil && st.Size() > 0 {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("file %s was not written within %s", path, d)
}

func processRunning(pid int) bool {
	err := syscall.Kill(pid, 0)
	return !errors.Is(err, syscall.ESRCH)
}

func waitForProcessExit(pid int, d time.Duration) error {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if !processRunning(pid) {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("process %d is still running", pid)
}

// A non-reading CLI must not lock state or retain a timed-out paste. Once
// it reads again, buffered local keys precede subsequent remote input.
func TestBlockedPTYWriteExpiresAndRestoresLocalInput(t *testing.T) {
	t.Parallel()
	h := startRunHelper(t, "blocked-input")
	if err := waitForFile(h.grandchild, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	c := waitForSocket(t, h.socket)
	defer c.Close()
	observer := waitForSocket(t, h.socket)
	defer observer.Close()
	// The lease is clearly shorter than remoteWriteTimeout so it expires
	// while the paste is blocked, but long enough for the write request to
	// reach the PTY first.
	const lease = time.Second
	if _, err := c.Hold(lease); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- c.Write(bytes.Repeat([]byte("x"), 1<<20)) }()
	// The child reads exactly one byte and acknowledges it before it stops
	// reading. This proves the paste reached the PTY before local input is
	// queued; holding Conn.mu alone would not even prove JSON was encoded.
	if err := waitForFile(h.marker, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	// A timed-out large PTY write does not guarantee that a small write
	// will also block: the terminal may still accept a few bytes. Queue
	// more local input than fits in its buffers so the next hold really
	// must wait for a blocked local flush, on Linux as well as macOS.
	local := bytes.Repeat([]byte("LOCAL"), (1<<20)/len("LOCAL")+1)
	if _, err := h.stdin.Write(local); err != nil {
		t.Fatal(err)
	}
	// Status must keep answering while the write is blocked, and the lease
	// must lapse on its own before the write's two-second deadline. Each
	// status call is bounded so a stuck status cannot hang the test.
	statusWithin := func(d time.Duration) (Response, error) {
		type status struct {
			st  Response
			err error
		}
		ch := make(chan status, 1)
		go func() {
			st, err := observer.Status()
			ch <- status{st, err}
		}()
		select {
		case r := <-ch:
			return r.st, r.err
		case <-time.After(d):
			return Response{}, fmt.Errorf("status did not return within %s", d)
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, err := statusWithin(5 * time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if st.LastLocalInput == 0 {
			if time.Now().After(deadline) {
				t.Fatal("local input was not recorded")
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		select {
		case err := <-result:
			t.Fatalf("the write returned before its lease lapsed: %v", err)
		default:
		}
		if st.Held {
			if time.Now().After(deadline) {
				t.Fatal("the lease did not expire while the write was blocked")
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		break // the lease lapsed while the write was still blocked
	}
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), "deadline") {
			t.Fatalf("blocked paste result = %v, want explicit deadline failure", err)
		}
	case <-time.After(remoteWriteTimeout + 2*time.Second):
		t.Fatal("blocked paste did not return a bounded failure")
	}
	// The lease ended on its own, so the large local input is now flushing
	// and blocks until the child reads again; a new hold must not
	// overtake those keys.
	if _, err := observer.Hold(time.Second); err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Fatalf("hold overtook blocked local input: %v", err)
	}
	if st, err := statusWithin(time.Second); err != nil || st.Held {
		t.Fatalf("state during blocked local flush = %+v, %v", st, err)
	}
	if err := observer.Release(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.complete, []byte("read"), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(10 * time.Second)
	for {
		b, _ := os.ReadFile(h.term)
		if bytes.HasSuffix(b, local) {
			prefix := bytes.TrimSuffix(b, local)
			if len(prefix) == 0 || len(prefix) >= 1<<20 || bytes.Count(prefix, []byte("x")) != len(prefix) {
				t.Fatalf("unexpected partial paste before local input: %d bytes", len(prefix))
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("local input did not recover after the CLI resumed reading")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := c.Write([]byte("REMOTE")); err != nil {
		t.Fatal(err)
	}
	want := append(local, []byte("REMOTE")...)
	deadline = time.Now().Add(10 * time.Second)
	for {
		b, _ := os.ReadFile(h.term)
		if bytes.HasSuffix(b, want) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("subsequent remote input was lost or reordered")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func writeFileAtomic(path, content string) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// TestPtyhostGroupLeaderHelper runs a Go leader/grandchild pair for
// TestExitedLeaderStillCleansProcessGroup. Using Go's signal.Notify overrides
// an inherited SIGHUP=SIG_IGN (which POSIX /bin/sh refuses to trap) and avoids
// shell fork/sleep polling churn.
func TestPtyhostGroupLeaderHelper(t *testing.T) {
	mode := os.Getenv("PTYHOST_GROUP_MODE")
	if mode == "" {
		return
	}
	pidfile := os.Getenv("PTYHOST_GROUP_PIDFILE")
	readyfile := os.Getenv("PTYHOST_GROUP_READY")
	termMarker := os.Getenv("PTYHOST_GROUP_TERM_MARKER")
	if mode == "grandchild" {
		signal.Ignore(syscall.SIGHUP, syscall.SIGTERM)
		// Guard against orphan leaks if go test panics on timeout before defers run.
		time.AfterFunc(60*time.Second, func() { syscall.Exit(0) })
		// Keep the runtime signal goroutine active (avoiding Go's all-goroutines-asleep
		// deadlock panic) while ignoring HUP and TERM until SIGKILL arrives.
		block := make(chan os.Signal, 1)
		signal.Notify(block, syscall.SIGUSR1)
		if err := writeFileAtomic(readyfile, strconv.Itoa(os.Getpid())); err != nil {
			syscall.Exit(2)
		}
		<-block
		syscall.Exit(0)
	}

	var sigCh chan os.Signal
	switch mode {
	case "hangup":
		sigCh = make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGHUP)
	case "termination":
		signal.Ignore(syscall.SIGHUP)
		sigCh = make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGTERM)
	case "natural":
	default:
		syscall.Exit(3)
	}

	gc := exec.Command(os.Args[0], "-test.run=^TestPtyhostGroupLeaderHelper$")
	gc.Env = append(os.Environ(),
		"PTYHOST_GROUP_MODE=grandchild",
		"PTYHOST_GROUP_READY="+readyfile,
	)
	if err := gc.Start(); err != nil {
		syscall.Exit(4)
	}
	if err := waitForFile(readyfile, 10*time.Second); err != nil {
		_ = gc.Process.Kill()
		syscall.Exit(5)
	}
	if err := writeFileAtomic(pidfile, strconv.Itoa(gc.Process.Pid)); err != nil {
		_ = gc.Process.Kill()
		syscall.Exit(6)
	}
	if mode == "natural" {
		syscall.Exit(0)
	}
	// Same leak guard as the grandchild: a leader that never sees its stop
	// signal must not outlive a go test timeout panic.
	time.AfterFunc(60*time.Second, func() { syscall.Exit(0) })
	<-sigCh
	if termMarker != "" {
		_ = writeFileAtomic(termMarker, "1")
	}
	syscall.Exit(0)
}

// Cleanup follows the process group lifetime, even when its leader exits
// promptly on HUP, during TERM escalation, or before a stop signal arrives.
func TestExitedLeaderStillCleansProcessGroup(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"hangup", "termination", "natural"} {
		t.Run(mode, func(t *testing.T) {
			dir := shortTempDir(t)
			pidfile := filepath.Join(dir, "grandchild")
			readyfile := filepath.Join(dir, "grandchild.ready")
			termMarker := filepath.Join(dir, "leader.term")
			cmd := exec.Command(os.Args[0], "-test.run=^TestPtyhostGroupLeaderHelper$")
			cmd.Env = append(os.Environ(),
				"PTYHOST_GROUP_MODE="+mode,
				"PTYHOST_GROUP_PIDFILE="+pidfile,
				"PTYHOST_GROUP_READY="+readyfile,
				"PTYHOST_GROUP_TERM_MARKER="+termMarker,
			)
			master, err := pty.Start(cmd)
			if err != nil {
				t.Fatal(err)
			}
			defer master.Close()
			defer syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			if err := waitForFile(pidfile, 10*time.Second); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(pidfile)
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(string(b))
			if err != nil {
				t.Fatal(err)
			}
			if !processRunning(pid) {
				t.Fatalf("grandchild %d exited before waitForChild", pid)
			}
			sigs := make(chan os.Signal, 1)
			if mode != "natural" {
				sigs <- syscall.SIGHUP
			}
			fired := func() <-chan time.Time {
				ch := make(chan time.Time, 1)
				ch <- time.Now()
				return ch
			}
			var timerCall int
			done := make(chan struct{})
			defer close(done)
			opts := runOptions{
				childSignalGrace: 100 * time.Millisecond,
				groupTermGrace:   150 * time.Millisecond,
				after: func(time.Duration) <-chan time.Time {
					timerCall++
					switch mode {
					case "hangup":
						if timerCall == 1 {
							// Never expire childSignalGrace so the leader deterministically
							// exits on SIGHUP before finishProcessGroup runs.
							return make(chan time.Time)
						}
						// Leader has already exited; escalate past TERM to SIGKILL the grandchild.
						return fired()
					case "termination":
						if timerCall == 1 {
							// Expire childSignalGrace immediately to enter TERM escalation.
							return fired()
						}
						// Fire groupTermGrace only after the leader handles SIGTERM and
						// cmd.Wait() reaps it, then escalate to SIGKILL the grandchild.
						ch := make(chan time.Time, 1)
						go func() {
							for {
								if st, err := os.Stat(termMarker); err == nil && st.Size() > 0 && !processRunning(cmd.Process.Pid) {
									ch <- time.Now()
									return
								}
								select {
								case <-done:
									return
								case <-time.After(5 * time.Millisecond):
								}
							}
						}()
						return ch
					default: // natural
						return fired()
					}
				},
			}
			if err := waitForChild(cmd, sigs, opts); err != nil {
				t.Fatal(err)
			}
			master.Close()
			if err := waitForProcessExit(pid, 5*time.Second); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A write lasting longer than daemon holdFor/2 must not reject its owner's
// renewal or let buffered keys through at the original lease's expiry.
func TestHolderRenewsDuringOwnBlockedWrite(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := newFakePTYWriter(true)
		h := &Host{ptmx: w, cmd: &exec.Cmd{}}
		const holdFor = 3 * time.Second // daemon renews this lease every 1.5 s
		if err := h.hold(1, holdFor); err != nil {
			t.Fatal(err)
		}
		defer h.release(1)

		result := make(chan error, 1)
		go func() { result <- h.write(1, bytes.Repeat([]byte("x"), 1<<20)) }()
		<-w.writing

		h.local([]byte("LOCAL"))
		time.Sleep(holdFor/2 + 100*time.Millisecond)
		synctest.Wait()
		select {
		case err := <-result:
			t.Fatalf("write finished before renewal: %v", err)
		default:
		}
		if err := h.hold(1, holdFor); err != nil {
			t.Fatalf("owner could not renew during its own write: %v", err)
		}
		// Advance past remoteWriteTimeout (2s) so the blocked write times out.
		time.Sleep(remoteWriteTimeout - (holdFor/2 + 100*time.Millisecond))
		synctest.Wait()
		if err := <-result; err == nil {
			t.Fatal("expected the blocked writer to time out")
		}
		// Advance past the original 3s lease deadline; the renewed lease must still hold.
		time.Sleep(holdFor + 100*time.Millisecond - remoteWriteTimeout)
		synctest.Wait()
		if !h.status().Held {
			t.Fatal("renewed lease expired at the original deadline")
		}
		h.mu.Lock()
		pending := string(h.pending)
		h.mu.Unlock()
		if pending != "LOCAL" {
			t.Fatalf("local input escaped renewed hold: %q", pending)
		}
		// Verify the renewed lease expires after its full holdFor window and flushes LOCAL.
		w.releaseAll()
		time.Sleep(holdFor)
		synctest.Wait()
		if h.status().Held {
			t.Fatal("renewed lease did not expire after its extended deadline")
		}
		if got := string(w.bytes()); got != "LOCAL" {
			t.Fatalf("buffered local input after expiry = %q, want %q", got, "LOCAL")
		}
	})
}

// Brief local backpressure should delay new remote operations, not fail
// them. Both operations must remain responsive to status while waiting.
func TestRemoteOperationsWaitForLocalFlush(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"hold", "write"} {
		t.Run(op, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newFakePTYWriter(true)
				h := &Host{ptmx: w, cmd: &exec.Cmd{}}
				defer h.release(1)
				local := bytes.Repeat([]byte("x"), 1<<20)
				h.local(local)
				<-w.writing

				result := make(chan error, 1)
				go func() {
					if op == "hold" {
						result <- h.hold(1, time.Second)
					} else {
						result <- h.write(1, []byte("REMOTE"))
					}
				}()
				synctest.Wait()
				select {
				case err := <-result:
					t.Fatalf("%s returned before local flush finished: %v", op, err)
				default:
				}
				if !h.status().OK {
					t.Fatal("status failed during writer wait")
				}
				w.releaseAll()
				synctest.Wait()
				select {
				case err := <-result:
					if err != nil {
						t.Fatal(err)
					}
				default:
					t.Fatal("operation did not resume after local flush")
				}
				if op == "hold" {
					if !h.status().Held {
						t.Fatal("hold not acquired after local flush")
					}
					if !bytes.Equal(w.bytes(), local) {
						t.Fatal("local bytes changed")
					}
				} else {
					want := append(append([]byte(nil), local...), []byte("REMOTE")...)
					if !bytes.Equal(w.bytes(), want) {
						t.Fatalf("remote input after local flush mismatch: got %d bytes, want %d", len(w.bytes()), len(want))
					}
				}
			})
		})
	}
}

// Contention must not grant a fresh I/O budget after the prior local
// writer drains; the remote caller has one deadline for the whole call.
func TestRemoteWriteSharesDeadlineWithWriterWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := newFakePTYWriter(true)
		h := &Host{ptmx: w, cmd: &exec.Cmd{}}
		local := bytes.Repeat([]byte("l"), 1<<20)
		h.local(local)
		<-w.writing

		result := make(chan error, 1)
		started := time.Now()
		go func() { result <- h.write(1, bytes.Repeat([]byte("r"), 1<<20)) }()

		waitPart := remoteWriteTimeout/2 + 100*time.Millisecond
		time.Sleep(waitPart)
		synctest.Wait()
		select {
		case err := <-result:
			t.Fatalf("remote write returned before local drain: %v", err)
		default:
		}
		// Unblock only the local write; the subsequent remote write stays blocked
		// and must inherit the remaining budget rather than a fresh 2s deadline.
		w.releaseOne()
		<-w.writing
		time.Sleep(remoteWriteTimeout - waitPart)
		synctest.Wait()
		select {
		case err := <-result:
			if err == nil || !strings.Contains(err.Error(), "deadline") {
				t.Fatalf("remote write = %v, want deadline failure", err)
			}
			if elapsed := time.Since(started); elapsed != remoteWriteTimeout {
				t.Fatalf("writer wait and I/O elapsed = %s, want %s", elapsed, remoteWriteTimeout)
			}
		default:
			t.Fatal("writer wait reset the I/O deadline")
		}
		w.releaseAll()
	})
}
