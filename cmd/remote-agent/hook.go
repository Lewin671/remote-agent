package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/daemon"
)

// runHook is the hook entry point of Codex and Claude Code, which send the
// same payload fields. It forwards the payload to the daemon and prints
// the daemon's answer. It never fails the hook: when the daemon cannot be
// reached it prints nothing, which leaves the decision to the CLI's own
// prompt in the terminal.
func runHook(args []string) int {
	if len(args) < 1 {
		printHookUsage()
		return 2
	}
	if _, ok := daemon.FindAgent(args[0]); !ok {
		printHookUsage()
		return 2
	}
	sessionID := os.Getenv("RA_SESSION")
	payload, err := io.ReadAll(io.LimitReader(os.Stdin, 16<<20))
	if err != nil || sessionID == "" {
		return 0
	}
	if len(args) > 2 {
		return 2
	}
	if len(args) == 2 {
		payload, _ = json.Marshal(agent.HookEnvelope{Event: args[1], Payload: payload})
	}
	event, native := agent.UnwrapHook(payload)
	var head struct {
		Event string `json:"hook_event_name"`
	}
	_ = json.Unmarshal(native, &head)
	if event == "" {
		event = head.Event
	}
	wait := 25 * time.Second
	retryFor := time.Duration(0)
	if event == "PermissionRequest" {
		wait = time.Duration(agent.HookTimeoutSeconds-30) * time.Second
		// Ride out a daemon restart.
		retryFor = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	c := dial()
	out, err := forwardHook(ctx, retryFor, time.Second, func(ctx context.Context) ([]byte, error) {
		resp, err := c.Hook(ctx, connect.NewRequest(&pb.HookRequest{SessionId: sessionID, Payload: payload}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.Output, nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "remote-agent hook:", explain(err))
		return 0
	}
	os.Stdout.Write(out)
	return 0
}

// forwardHook makes the hook call, again every pause for up to retryFor
// while the daemon cannot be reached. The time runs from when the daemon
// was lost, not from the first call: an approval may have waited for
// minutes before the daemon restarted under it. A call that outlasted the
// pause was being served, so its failure starts the time anew.
func forwardHook(ctx context.Context, retryFor, pause time.Duration, call func(context.Context) ([]byte, error)) ([]byte, error) {
	var lost time.Time
	for {
		called := time.Now()
		out, err := call(ctx)
		if err == nil {
			return out, nil
		}
		if lost.IsZero() || time.Since(called) > pause {
			lost = time.Now()
		}
		if connect.CodeOf(err) != connect.CodeUnavailable || time.Since(lost) >= retryFor || ctx.Err() != nil {
			return nil, err
		}
		time.Sleep(pause)
	}
}
