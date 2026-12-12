package tmux

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEscapeArgPreventsSemicolonInjection(t *testing.T) {
	var seen [][]string
	c := &Client{
		Socket: "test",
		Exec: func(_ context.Context, args []string) (string, error) {
			seen = append(seen, append([]string(nil), args...))
			return "", nil
		},
	}

	if err := c.NewSession(NewSessionOptions{
		Name: "sess;",
		Dir:  "/tmp/dir;",
		Env:  map[string]string{"K": "val;"},
		Argv: []string{"/bin/echo", ";", "run-shell;", `keep\;`, "a;b"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSessionOption("sess;", "@k;", "-v;"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Display("sess;", "-fmt;"); err != nil {
		t.Fatal(err)
	}

	newArgs := seen[0]
	// The two intentional command separators remain unescaped.
	if newArgs[1] != ";" || newArgs[6] != ";" {
		t.Fatalf("unexpected separator positions: %q", newArgs)
	}
	// All data args after new-session have trailing semicolons escaped.
	for _, want := range []string{`sess\;`, `/tmp/dir\;`, `K=val\;`, `\;`, `run-shell\;`, `keep\\;`, `a;b`} {
		if !slices.Contains(newArgs, want) {
			t.Fatalf("missing escaped arg %q in %q", want, newArgs)
		}
	}

	setArgs := seen[1]
	wantSet := []string{"set-option", "-t", "=sess;:", "--", `@k\;`, `-v\;`}
	if !slices.Equal(setArgs, wantSet) {
		t.Fatalf("SetSessionOption args = %q, want %q", setArgs, wantSet)
	}

	dispArgs := seen[2]
	wantDisp := []string{"display-message", "-p", "-t", "=sess;:", "--", `-fmt\;`}
	if !slices.Equal(dispArgs, wantDisp) {
		t.Fatalf("Display args = %q, want %q", dispArgs, wantDisp)
	}
}

func TestNewSessionSemicolonArgsInRealTmux(t *testing.T) {
	t.Parallel()
	c := &Client{Socket: "ra-semi-" + randSuffix()}
	if _, err := c.CheckVersion(); err != nil {
		t.Skip(err)
	}
	defer c.run("kill-server")

	outFile := filepath.Join(t.TempDir(), "args.txt")
	err := c.NewSession(NewSessionOptions{
		Name: "ra-semi",
		Dir:  t.TempDir(),
		Env:  map[string]string{"RA_SEMI": "v;"},
		Argv: []string{"/bin/sh", "-c", `printf '%s|%s|%s|%s|%s\n' "$1" "$2" "$3" "$4" "$RA_SEMI" > "$0"; sleep 5`, outFile, ";", "foo;", `bar\;`, "a;b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(outFile); err == nil && len(b) > 0 {
			got = strings.TrimSpace(string(b))
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	const want = `;|foo;|bar\;|a;b|v;`
	if got != want {
		t.Fatalf("child received %q, want %q", got, want)
	}
}

func TestIsNoServerDoesNotSwallowPermissionOrConnectionErrors(t *testing.T) {
	cases := []struct {
		msg  string
		want bool
	}{
		{"tmux list-sessions: no server running on /tmp/tmux-501/ra", true},
		{"tmux list-sessions: error connecting to /tmp/tmux-501/ra (No such file or directory)", true},
		{"tmux list-sessions: error connecting to /tmp/tmux-501/ra (Permission denied)", false},
		{"tmux list-sessions: error connecting to /tmp/tmux-501/ra (Connection refused)", false},
		{"tmux list-sessions: No such file or directory", false},
	}
	for _, tc := range cases {
		if got := isNoServer(errors.New(tc.msg)); got != tc.want {
			t.Errorf("isNoServer(%q) = %v, want %v", tc.msg, got, tc.want)
		}
	}
}

func TestCheckVersionHonorsTimeout(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "slow-tmux")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nsleep 10\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := &Client{Bin: bin, Socket: "test", Timeout: 100 * time.Millisecond}
	start := time.Now()
	_, err := c.CheckVersion()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CheckVersion err = %v, want DeadlineExceeded", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("CheckVersion took %s, expected prompt timeout", time.Since(start))
	}
}
