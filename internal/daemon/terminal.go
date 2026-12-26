package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Lewin671/remote-agent/internal/ptyhost"
	"github.com/Lewin671/remote-agent/internal/tmux"
)

// terminal is the session's view of its tmux pane and PTY host. Tests
// replace it with a fake.
type terminal interface {
	// Capture returns the screen with SGR sequences kept.
	Capture() (string, error)
	CaptureContext(context.Context) (string, error)
	// Poll returns the visible screen and liveness in one bounded operation.
	Poll(context.Context) (string, bool, error)
	// Alive reports whether the tmux session still exists.
	Alive() bool
	// HostAlive reports whether the PTY-host control socket still accepts connections.
	HostAlive(context.Context) (bool, error)
	// Kill ends the session.
	Kill() error
	// Control opens a connection to the PTY host.
	Control() (control, error)
}

// control is a connection to the PTY host.
type control interface {
	Hold(d time.Duration) error
	Release() error
	Write(b []byte) error
	Close() error
}

type tmuxTerminal struct {
	tmux    *tmux.Client
	name    string
	socket  string
	mu      sync.Mutex
	panePID int
}

func (t *tmuxTerminal) PanePID() (int, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.panePID > 0 {
		return t.panePID, true
	}
	if t.tmux == nil {
		return 0, false
	}
	out, err := t.tmux.Display(t.name, "#{pane_pid}")
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || pid <= 0 {
		return 0, false
	}
	t.panePID = pid
	return pid, true
}

// ResetPanePID clears the cached tmux pane PID so the next lookup queries tmux
// for the new pane after a session exits or resumes.
func (t *tmuxTerminal) ResetPanePID() {
	t.mu.Lock()
	t.panePID = 0
	t.mu.Unlock()
}

func (t *tmuxTerminal) Capture() (string, error) { return t.tmux.Capture(t.name, true) }
func (t *tmuxTerminal) CaptureContext(ctx context.Context) (string, error) {
	return t.tmux.RunContext(ctx, "capture-pane", "-p", "-e", "-t", "="+t.name+":")
}
func (t *tmuxTerminal) Poll(ctx context.Context) (string, bool, error) {
	return t.tmux.Poll(ctx, t.name)
}
func (t *tmuxTerminal) Alive() bool { return t.tmux.HasSession(t.name) }
func (t *tmuxTerminal) Kill() error { return t.tmux.KillSession(t.name) }
func (t *tmuxTerminal) ClientActivity(ctx context.Context) (time.Time, error) {
	return t.tmux.ClientActivity(ctx, t.name)
}

func (t *tmuxTerminal) HostAlive(ctx context.Context) (bool, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", t.socket)
	if err == nil {
		_ = c.Close()
		return true, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOTSOCK) ||
		errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENAMETOOLONG) {
		return false, nil
	}
	return false, err
}

func (t *tmuxTerminal) Control() (control, error) {
	c, err := ptyhost.Dial(t.socket)
	if err != nil {
		return nil, err
	}
	return ptyControl{c}, nil
}

type ptyControl struct{ c *ptyhost.Conn }

func (p ptyControl) Hold(d time.Duration) error { _, err := p.c.Hold(d); return err }
func (p ptyControl) Release() error             { return p.c.Release() }
func (p ptyControl) Write(b []byte) error       { return p.c.Write(b) }
func (p ptyControl) Close() error               { return p.c.Close() }

// RefreshView is a reversible viewport pulse. It sends no terminal input and
// restores the prior sizing policy. If another client resized meanwhile, its
// dimensions win rather than being overwritten by our restoration.
func (t *tmuxTerminal) RefreshView(ctx context.Context) error {
	target := "=" + t.name + ":"
	out, err := t.tmux.RunContext(ctx, "display-message", "-p", "-t", target, "#{window_width} #{window_height}")
	if err != nil {
		return err
	}
	dims := strings.Fields(out)
	if len(dims) != 2 {
		return fmt.Errorf("unreadable terminal dimensions")
	}
	width, e := strconv.Atoi(dims[0])
	if e != nil || width < 3 {
		return fmt.Errorf("unreadable terminal width")
	}
	height, e := strconv.Atoi(dims[1])
	if e != nil || height < 1 {
		return fmt.Errorf("unreadable terminal height")
	}
	policy, err := t.tmux.RunContext(ctx, "show-window-options", "-v", "-t", target, "window-size")
	if err != nil {
		return err
	}
	smaller := strconv.Itoa(width - 1)
	if _, err = t.tmux.RunContext(ctx, "resize-window", "-t", target, "-x", smaller, "-y", dims[1]); err != nil {
		return err
	}
	defer func() {
		restore, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		current, e := t.tmux.RunContext(restore, "display-message", "-p", "-t", target, "#{window_width} #{window_height}")
		if e != nil || strings.TrimSpace(current) != smaller+" "+dims[1] {
			return
		}
		_, _ = t.tmux.RunContext(restore, "resize-window", "-t", target, "-x", dims[0], "-y", dims[1])
		if strings.TrimSpace(policy) == "" {
			_, _ = t.tmux.RunContext(restore, "set-window-option", "-u", "-t", target, "window-size")
		} else {
			_, _ = t.tmux.RunContext(restore, "set-window-option", "-t", target, "window-size", strings.TrimSpace(policy))
		}
	}()
	timer := time.NewTimer(300 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
