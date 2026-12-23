package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
)

// An unverified version is checked until it failed twice, an hour apart,
// whatever restarts in between; only the second failure is shown. A new CLI version or
// build starts over, and a pass ends it.
func TestCheckVersions(t *testing.T) {
	dir := t.TempDir()
	adapter, setVersion := fakeCLI(t, "9.0.0")
	runs := 0
	var result error
	newDaemon := func(build string) *Daemon {
		d := New(dir, Config{CheckVersion: func(_ context.Context, cliID, bin string) error {
			runs++
			if cliID != "agy" || bin == "" {
				t.Errorf("checked %q at %q", cliID, bin)
			}
			return result
		}})
		d.agents = map[pb.Agent]agent.Adapter{pb.Agent_AGENT_ANTIGRAVITY: adapter()}
		d.checks.build = build
		return d
	}
	now := time.Now()
	check := func(d *Daemon, wantRuns int, wantFailed bool) {
		t.Helper()
		d.checkVersions(context.Background(), func() time.Time { return now })
		if runs != wantRuns {
			t.Fatalf("runs = %d, want %d", runs, wantRuns)
		}
		if got := d.installed()[0].CheckFailed; got != wantFailed {
			t.Fatalf("check_failed = %v, want %v", got, wantFailed)
		}
	}

	result = ErrChecksFailed
	check(newDaemon("b1"), 1, false)
	check(newDaemon("b1"), 1, false) // too soon
	now = now.Add(versionCheckRetry)
	check(newDaemon("b1"), 2, true)
	now = now.Add(24 * time.Hour)
	d := newDaemon("b1")
	check(d, 2, true) // no third try

	// Passing doctor by hand clears it.
	if err := MarkVerified(dir, pb.Agent_AGENT_ANTIGRAVITY, "9.0.0"); err != nil {
		t.Fatal(err)
	}
	check(d, 2, false)

	setVersion("9.1.0")
	result = errors.New("not logged in")
	check(newDaemon("b1"), 3, false)
	now = now.Add(versionCheckRetry)
	result = ErrChecksFailed
	check(newDaemon("b1"), 4, false) // not checked is not failed
	now = now.Add(versionCheckRetry)
	result = errors.New("offline")
	check(newDaemon("b1"), 5, false)
	now = now.Add(versionCheckRetry)
	check(newDaemon("b1"), 6, false)
	now = now.Add(versionCheckRetry)
	check(newDaemon("b1"), 6, false) // enough tries
	check(newDaemon("b2"), 7, false) // a new build may do better

	// Stopping the daemon is not a try.
	setVersion("9.2.0")
	ctx, cancel := context.WithCancel(context.Background())
	d = newDaemon("b2")
	d.cfg.CheckVersion = func(context.Context, string, string) error { cancel(); return ErrChecksFailed }
	d.checkVersions(ctx, time.Now)
	if e := d.checks.get("agy", "9.2.0"); e.Tries != 0 {
		t.Fatalf("a cancelled check counted: %+v", e)
	}
}

func TestCheckVersionsSkipsDisabledCLI(t *testing.T) {
	adapter, _ := fakeCLI(t, "9.0.0")
	d := New(t.TempDir(), Config{CheckVersion: func(context.Context, string, string) error {
		t.Error("checked a disabled CLI")
		return nil
	}})
	d.agents = map[pb.Agent]agent.Adapter{pb.Agent_AGENT_ANTIGRAVITY: adapter()}
	writeTestSettings(t, d, &pb.DaemonSettings{DisabledAgents: []pb.Agent{pb.Agent_AGENT_ANTIGRAVITY}})
	d.checkVersions(context.Background(), time.Now)
}
