package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/daemon"
	"github.com/Lewin671/remote-agent/internal/paths"
)

// runStatusLine is Claude Code's status line in a remote-agent session
// (`remote-agent statusline claude`). It passes the status line's input,
// which holds the account's usage limits, to the daemon, and runs the
// user's own status line command with the same input, passing its output
// and exit status through; without one it prints nothing. The daemon is
// told in the background and never delays or changes the status line.
func runStatusLine(args []string) int {
	input, _ := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
	sessionID := os.Getenv("RA_SESSION")
	done := make(chan struct{})
	go func() {
		defer close(done)
		if sessionID == "" || !json.Valid(input) {
			return
		}
		payload, _ := json.Marshal(map[string]any{"hook_event_name": "StatusLine", "status": json.RawMessage(input)})
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		req := connect.NewRequest(&pb.HookRequest{SessionId: sessionID, Payload: payload})
		req.Header().Set(agent.IdentityLaunchHeader, os.Getenv(agent.IdentityLaunchEnv))
		_, _ = dial().Hook(ctx, req)
	}()
	id := "claude"
	if len(args) > 0 {
		id = args[0]
	}
	code := runUserStatusLineFor(sessionID, input, id)
	<-done
	return code
}

// runUserStatusLineFor runs the user's saved status line through the shell,
// in the current folder, with the native CLI's input on stdin.
func runUserStatusLineFor(sessionID string, input []byte, id string) int {
	fallback := func() int {
		if spec, ok := daemon.FindAgent(id); ok {
			if native, ok := spec.New(daemon.AgentConfig{}).(interface{ DefaultStatusLine([]byte) []byte }); ok {
				_, _ = os.Stdout.Write(native.DefaultStatusLine(input))
			}
		}
		return 0
	}
	if sessionID == "" {
		return 0
	}
	b, err := os.ReadFile(filepath.Join(paths.SessionDir(sessionID), agent.StatusLineFile))
	if err != nil {
		return fallback()
	}
	var sl struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(b, &sl) != nil || sl.Command == "" {
		return fallback()
	}
	cmd := exec.Command("/bin/sh", "-c", sl.Command)
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err != nil {
		return 1
	}
	return 0
}
