package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/daemon"
)

// Only doctor's own exit status says that the CLI does not work.
func TestRunCheckTellsFailedFromNotChecked(t *testing.T) {
	for _, c := range []struct {
		script     string
		ok, failed bool
		says       string
	}{
		{"exit 0", true, false, ""},
		{"echo '  one   ✓ 1s'; echo '  two   ✗ timed out'; exit 3", false, true, "two ✗ timed out"},
		{"echo no tmux >&2; exit 1", false, false, "no tmux"},
		{"kill -9 $$", false, false, ""},
	} {
		ctx := context.Background()
		err := runCheck(ctx, exec.CommandContext(ctx, "/bin/sh", "-c", c.script))
		if (err == nil) != c.ok || errors.Is(err, daemon.ErrChecksFailed) != c.failed || err != nil && !strings.Contains(err.Error(), c.says) || strings.Contains(fmt.Sprint(err), "one") {
			t.Errorf("%s: %v", c.script, err)
		}
	}
}

// The daemon may know the required CLI by a flag only, and a session may run
// another copy of the one to check than the daemon found.
func TestCheckArgsNamesEveryCLI(t *testing.T) {
	agents := map[pb.Agent]daemon.AgentConfig{pb.Agent_AGENT_CODEX: {Bin: "/x/codex"}, pb.Agent_AGENT_CLAUDE: {Bin: "/x/claude"}}
	got := checkArgs(agents, "claude", "/y/claude")
	slices.Sort(got[2:])
	if want := []string{"doctor", "claude", "--claude=/y/claude", "--codex=/x/codex"}; !slices.Equal(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
}
