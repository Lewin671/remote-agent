package daemon

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/codex"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/eventlog"
	"github.com/Lewin671/remote-agent/internal/relay"
	"github.com/Lewin671/remote-agent/internal/remoteclient"
	"github.com/Lewin671/remote-agent/internal/server"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lewin671/remote-agent/internal/tmux"
)

// A real pane, not a canned snapshot: opening and resizing must recover
// output produced before any terminal client connected.
func TestTerminalSnapshotKeepsInitialHistorySmall(t *testing.T) {
	t.Parallel()
	tc := &tmux.Client{Socket: fmt.Sprintf("ra-history-%d-%d", os.Getpid(), time.Now().UnixNano())}
	if _, err := tc.CheckVersion(); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _, _ = tc.Run("kill-server") })
	err := tc.NewSession(tmux.NewSessionOptions{Name: "history", Width: 80, Height: 10,
		Argv: []string{"/bin/sh", "-c", `i=1; while [ "$i" -le 2500 ]; do printf 'history-%03d\n' "$i"; i=$((i+1)); done; printf '\033[31mcolored-tail\033[0m\n'; "$1" -L "$2" wait-for -S history-ready; exec cat`, "sh", tc.Command()[0], tc.Socket}})
	if err != nil {
		t.Fatal(err)
	}
	waitForTmuxSignal(t, tc, "history-ready")
	d := New(t.TempDir(), Config{Tmux: tc})
	d.sessions["history"] = &session{meta: meta{Tmux: "history"}}
	stream, err := d.OpenTerminal("history")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stream.Close() })
	for _, rows := range []int{10, 15} {
		if _, err := tc.Run("resize-window", "-t", "=history:", "-y", fmt.Sprint(rows)); err != nil {
			t.Fatal(err)
		}
		snapshot, err := stream.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"history-2490", "history-2500"} {
			if !strings.Contains(string(snapshot.Data), want) {
				t.Errorf("%d rows: missing %s", rows, want)
			}
		}
		if strings.Contains(string(snapshot.Data), "history-001") {
			t.Error("opening sent old history eagerly")
		}
		if snapshot.Rows != int32(rows) {
			t.Errorf("rows = %d", snapshot.Rows)
		}
	}
	first, err := stream.History(&pb.TerminalHistoryRequest{RequestId: "first"})
	if err != nil || first.Error != "" || first.NextCursor == "" {
		t.Fatalf("capture failed: %v %v", first, err)
	}
	// History keeps colours so clients can draw it like the live screen.
	if !strings.Contains(strings.Join(first.Lines, "\n"), "\x1b[31mcolored-tail") {
		t.Errorf("history lost its SGR colours: %q", first.Lines[len(first.Lines)-3:])
	}
	file := stream.history.file
	if _, err := os.Stat(file.Name()); !os.IsNotExist(err) {
		t.Fatal("history plaintext file is still linked")
	}
	stat, err := file.Stat()
	if err != nil || stat.Mode().Perm() != 0600 {
		t.Fatalf("history file permissions: %v %v", stat, err)
	}
	next, err := stream.History(&pb.TerminalHistoryRequest{RequestId: "new"})
	if err != nil || next.Error != "" {
		t.Fatalf("recapture failed: %v %v", next, err)
	}
	if _, err := file.Stat(); err == nil {
		t.Fatal("recapture leaked the old file")
	}
	stale, _ := stream.History(&pb.TerminalHistoryRequest{RequestId: "stale", Cursor: first.NextCursor})
	if stale.Error == "" || stale.ErrorCode != pb.TerminalHistoryErrorCode_TERMINAL_HISTORY_ERROR_CODE_EXPIRED {
		t.Fatalf("old capture cursor accepted or missing EXPIRED code: code=%v err=%q", stale.ErrorCode, stale.Error)
	}
	file = stream.history.file
	stream.Close()
	if _, err := file.Stat(); err == nil {
		t.Fatal("closing the stream leaked its history file")
	}

}

// The same snapshot crosses a local encrypted relay. Input travels back to
// a real shell/cat process, and reconnecting recovers its output as history.
func TestTerminalHistoryThroughRelay(t *testing.T) {
	t.Setenv("REMOTE_AGENT_HOME", t.TempDir())
	tc := &tmux.Client{Socket: fmt.Sprintf("ra-history-relay-%d-%d", os.Getpid(), time.Now().UnixNano())}
	if _, err := tc.CheckVersion(); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _, _ = tc.Run("kill-server") })
	if err := tc.NewSession(tmux.NewSessionOptions{Name: "history", Width: 80, Height: 10,
		Argv: []string{"/bin/sh", "-c", `i=1; while [ "$i" -le 2500 ]; do printf 'history-%03d\n' "$i"; i=$((i+1)); done; "$1" -L "$2" wait-for -S history-ready; exec cat`, "sh", tc.Command()[0], tc.Socket}}); err != nil {
		t.Fatal(err)
	}
	waitForTmuxSignal(t, tc, "history-ready")
	dir := t.TempDir()
	log, err := eventlog.Open(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	d := New(t.TempDir(), Config{Tmux: tc})
	d.sessions["history"] = &session{d: d, ag: codex.New("", "", ""), dir: dir, log: log,
		queue: &queueState{}, status: pb.SessionStatus_SESSION_STATUS_IDLE,
		meta: meta{ID: "history", Tmux: "history", CreatedAt: time.Now()}}
	srv, err := server.New(server.Config{DBPath: filepath.Join(t.TempDir(), "relay.db"), SetupToken: "history-test"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	http := httptest.NewServer(srv.Handler())
	defer http.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	t.Setenv("REMOTE_AGENT_HOME", t.TempDir())
	authority, err := remoteclient.NewAuthority(ctx, http.URL, "history-test")
	if err != nil {
		t.Fatal(err)
	}
	_, med, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	mx, _, err := deviceauth.NewXKey()
	if err != nil {
		t.Fatal(err)
	}
	machine, err := authority.Enroll(ctx, med, mx, devicesec.Machine)
	if err != nil {
		t.Fatal(err)
	}
	account := &relay.Account{Server: authority.Server, Root: authority.Root, DeviceSeed: med.Seed(), DeviceID: machine.ID,
		Security: &relay.SecurityConfig{Pin: authority.Pin, XPrivate: mx, MLKemSeed: machine.MLKemSeed}}
	if err := machine.Endpoint.Save(filepath.Join(os.Getenv("REMOTE_AGENT_HOME"), "security-v4.db")); err != nil {
		t.Fatal(err)
	}
	if err := account.Save(); err != nil {
		t.Fatal(err)
	}
	r := relay.New(historyBackend{d})
	finished := make(chan struct{})
	go func() { defer close(finished); r.Run(ctx) }()
	defer func() { cancel(); <-finished }()
	for !r.Connected() {
		select {
		case <-ctx.Done():
			t.Fatal("authority stream did not become ready")
		case <-time.After(10 * time.Millisecond):
		}
	}
	_, ced, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	cx, _, err := deviceauth.NewXKey()
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := authority.Enroll(ctx, ced, cx, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	client := enrolled.Client(authority)
	t.Cleanup(func() { _ = client.Close() })

	var listed []remoteclient.Session
	for ctx.Err() == nil {
		listed, err = client.Sessions(ctx)
		if err == nil && len(listed) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(listed) != 1 {
		t.Fatalf("session was not synced: %v", err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		func() {
			terminal, err := client.OpenTerminal(ctx, listed[0])
			if err != nil {
				t.Fatal(err)
			}
			defer terminal.Close()
			frame, err := terminal.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			data := string(frame.GetSnapshot().GetData())
			if !strings.Contains(data, "history-2500") || strings.Contains(data, "history-001") {
				t.Fatalf("history missing from encrypted snapshot: %q", data)
			}
			var all []string
			cursor := ""
			for pageNumber := 0; ; pageNumber++ {
				id := fmt.Sprintf("page-%d", pageNumber)
				if err := terminal.Send(ctx, &pb.TerminalFrame{Kind: &pb.TerminalFrame_HistoryRequest{HistoryRequest: &pb.TerminalHistoryRequest{RequestId: id, Cursor: cursor}}}); err != nil {
					t.Fatal(err)
				}
				var page *pb.TerminalHistoryPage
				for page == nil {
					frame, err := terminal.Read(ctx)
					if err != nil {
						t.Fatal(err)
					}
					page = frame.GetHistoryPage()
				}
				if page.RequestId != id || page.Error != "" || len(page.Lines) > historyPageLines {
					t.Fatalf("invalid page: %v", page)
				}
				all = append(append([]string{}, page.Lines...), all...)
				if attempt == 0 && pageNumber == 0 {
					if err := terminal.Send(ctx, &pb.TerminalFrame{Kind: &pb.TerminalFrame_Input{Input: []byte("live-history-check\r")}}); err != nil {
						t.Fatal(err)
					}
					var live strings.Builder
					for !strings.Contains(live.String(), "live-history-check") {
						next, err := terminal.Read(ctx)
						if err != nil {
							t.Fatal(err)
						}
						live.Write(next.GetOutput())
					}
					if err := terminal.Send(ctx, &pb.TerminalFrame{Kind: &pb.TerminalFrame_Resize{Resize: &pb.TerminalResize{Cols: 70, Rows: 12, Fit: true}}}); err != nil {
						t.Fatal(err)
					}
				}
				cursor = page.NextCursor
				if cursor == "" {
					break
				}
			}
			numbered := make([]string, 0)
			for _, line := range all {
				if strings.HasPrefix(line, "history-") {
					numbered = append(numbered, line)
				}
			}
			if len(numbered) != 2500 || numbered[0] != "history-001" || numbered[2499] != "history-2500" {
				t.Fatalf("paged history missing, duplicated, or out of order: %d lines", len(numbered))
			}

			if attempt == 0 {
				err = terminal.Send(ctx, &pb.TerminalFrame{Kind: &pb.TerminalFrame_Input{Input: []byte("live-history-check\r")}})
				if err != nil {
					t.Fatal(err)
				}
				var output strings.Builder
				for !strings.Contains(output.String(), "live-history-check") {
					frame, err = terminal.Read(ctx)
					if err != nil {
						t.Fatal(err)
					}
					output.Write(frame.GetOutput())
				}
			} else if !strings.Contains(data, "live-history-check") {
				t.Fatal("reconnect lost the output sent through the terminal")
			}
		}()
	}
}

type historyBackend struct{ *Daemon }

func (b historyBackend) OpenTerminal(id string) (relay.Terminal, error) {
	terminal, err := b.Daemon.OpenTerminal(id)
	if err != nil {
		return nil, err
	}
	return terminal, nil
}
func (b historyBackend) Image(sessionID, imageID string) relay.ImageUpload {
	return relay.ImageUpload{Failed: true}
}

func TestTermStreamRestoreWindowSizeSkipsGoneWindow(t *testing.T) {
	cases := []struct {
		name      string
		reason    string
		err       error
		wantCalls int
		wantWarn  bool
	}{
		{"session ended skips restore", "the session ended", nil, 0, false},
		{"no such window race does not warn", "closed", errors.New("tmux set-option: no such window: =ra-12345678:"), 1, false},
		{"missing session race does not warn", "closed", errors.New("tmux set-option: can't find session: ra-12345678"), 1, false},
		{"server exited does not warn", "the terminal closed", errors.New("tmux set-option: server exited unexpectedly"), 1, false},
		{"unexpected error still warns", "closed", errors.New("tmux set-option: permission denied"), 1, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureWarnLogs(t)
			ts := &TermStream{name: "ra-12345678", fitted: true}
			calls := 0
			ts.restoreWindowSize(tc.reason, func(...string) error {
				calls++
				return tc.err
			})
			if calls != tc.wantCalls {
				t.Fatalf("calls = %d, want %d", calls, tc.wantCalls)
			}
			gotWarn := strings.Contains(logs.String(), "restore window size")
			if gotWarn != tc.wantWarn {
				t.Fatalf("warn=%v, want %v (logs=%q)", gotWarn, tc.wantWarn, logs.String())
			}
		})
	}
}

func TestTermStreamReadExitsBeforeWaitAndUnblocksOnClose(t *testing.T) {
	t.Parallel()
	stdoutR, stdoutW := io.Pipe()
	stdinR, stdinW := io.Pipe()
	defer stdinR.Close()

	var waitSawReadDone atomic.Bool
	waitCalled := make(chan struct{})

	ctx, cancel := context.WithCancel(context.Background())
	readDone := make(chan struct{})
	ts := &TermStream{
		pane:     "%1",
		stdin:    stdinW,
		out:      make(chan []byte, termQueue),
		resize:   make(chan struct{}, 1),
		done:     make(chan struct{}),
		readDone: readDone,
		ready:    make(chan struct{}),
		results:  make(chan error, 1),
		ctx:      ctx,
		cancel:   cancel,
		waitCmd: func() error {
			select {
			case <-readDone:
				waitSawReadDone.Store(true)
			default:
			}
			close(waitCalled)
			return nil
		},
	}

	go ts.read(stdoutR)

	// Initial attach block marks ready.
	if _, err := io.WriteString(stdoutW, "%begin 1 1 0\n%end 1 1 0\n"); err != nil {
		t.Fatal(err)
	}
	<-ts.ready

	// Feed two command completions without any reader on ts.results: the first fills
	// the buffer of size 1, and the second would deadlock ts.read unless it selects
	// on ts.done / ts.ctx.Done().
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		_, _ = io.WriteString(stdoutW, "%begin 2 2 0\n%end 2 2 0\n%begin 3 3 0\n%end 3 3 0\n")
		_ = stdoutW.Close()
	}()

	if err := ts.Close(); err != nil {
		t.Fatal(err)
	}
	<-ts.Done()
	<-ts.readDone
	<-waitCalled
	if !waitSawReadDone.Load() {
		t.Fatal("waitCmd executed before t.read exited")
	}
	<-writeDone
}
