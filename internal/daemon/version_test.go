package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/antigravity"
)

func TestWarnUncheckedVersionsOncePerVersion(t *testing.T) {
	dir := t.TempDir()
	binDir := t.TempDir()
	verFile := filepath.Join(binDir, "ver")
	if err := os.WriteFile(verFile, []byte("9.9.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(binDir, "agy")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat "+verFile+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	makeDaemon := func() *Daemon {
		d := New(dir, Config{})
		d.agents = map[pb.Agent]agent.Adapter{
			pb.Agent_AGENT_ANTIGRAVITY: antigravity.New(script, t.TempDir()),
		}
		return d
	}

	// First startup with unverified 9.9.1 warns once.
	logs := captureWarnLogs(t)
	makeDaemon().warnUncheckedVersions()
	if strings.Count(logs.String(), "this CLI version has not been checked") != 1 || !strings.Contains(logs.String(), "version=9.9.1") {
		t.Fatalf("first startup should warn once for 9.9.1, got: %q", logs.String())
	}

	// Second startup with the same version stays silent.
	logs.Reset()
	makeDaemon().warnUncheckedVersions()
	if logs.Len() != 0 {
		t.Fatalf("second startup repeated warning for same version: %q", logs.String())
	}

	// Upgrading to a new unverified version 9.9.2 warns once again.
	if err := os.WriteFile(verFile, []byte("9.9.2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	makeDaemon().warnUncheckedVersions()
	if strings.Count(logs.String(), "this CLI version has not been checked") != 1 || !strings.Contains(logs.String(), "version=9.9.2") {
		t.Fatalf("upgrade to 9.9.2 should warn once, got: %q", logs.String())
	}

	// A version verified via doctor does not warn even if newly installed.
	if err := os.WriteFile(verFile, []byte("9.9.3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := MarkVerified(dir, pb.Agent_AGENT_ANTIGRAVITY, "9.9.3"); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	makeDaemon().warnUncheckedVersions()
	if logs.Len() != 0 {
		t.Fatalf("verified version should not warn: %q", logs.String())
	}
}
