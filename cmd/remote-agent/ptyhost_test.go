package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/internal/ptyhost"
)

func TestRunPTYHostWithLaunchFile(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ra-pty-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	outFile := filepath.Join(dir, "out.txt")
	specPath := filepath.Join(dir, "launch.start.json")
	sock := filepath.Join(dir, "p.sock")

	raw, err := json.Marshal(ptyhost.LaunchSpec{
		Argv:     []string{"/bin/sh", "-c", `printf '%s|%s\n' "$1" "$RA_LAUNCH_MARK" > "$0"`, outFile, ";literal;"},
		Env:      map[string]string{"RA_LAUNCH_MARK": "ok", "PATH": "/usr/bin:/bin"},
		CleanEnv: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(specPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	if code := runPTYHost([]string{"--socket", sock, "--launch-file", specPath}); code != 0 {
		t.Fatalf("runPTYHost exit code = %d, want 0", code)
	}
	if _, err := os.Stat(specPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("launch file was not deleted: %v", err)
	}
	b, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(b)); got != ";literal;|ok" {
		t.Fatalf("child output = %q, want %q", got, ";literal;|ok")
	}

	// Mixing --launch-file with positional argv or --env-file is rejected.
	if code := runPTYHost([]string{"--socket", sock, "--launch-file", specPath, "--", "/bin/true"}); code != 2 {
		t.Fatalf("mixed --launch-file + argv exit code = %d, want 2", code)
	}
}
