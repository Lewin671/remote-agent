package ptyhost

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConnPoisonedAfterProtocolErrorNeverReadsMisalignedReply(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()

	conn := &Conn{
		c:   clientConn,
		r:   bufio.NewReaderSize(clientConn, 64*1024),
		enc: json.NewEncoder(clientConn),
	}
	defer conn.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		sr := bufio.NewReader(serverConn)
		// Read first request, reply with invalid JSON, then enqueue a second
		// valid JSON line that a non-poisoned client would erroneously consume.
		_, _ = sr.ReadBytes('\n')
		_, _ = serverConn.Write([]byte("not-json\n{\"ok\":true,\"pid\":42}\n"))
	}()

	if _, err := conn.Status(); err == nil {
		t.Fatal("expected first call to fail on invalid JSON")
	}
	<-done

	// Subsequent call must fail immediately with the stored brokenErr instead
	// of reading the misaligned second response.
	if resp, err := conn.Status(); err == nil {
		t.Fatalf("second call succeeded on poisoned conn: %+v", resp)
	}
}

func TestRunDrainsChildOutputBeforeClosingPTY(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ra-pty-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "p.sock")
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdinR.Close()
	defer stdinW.Close()

	var out bytes.Buffer
	const marker = "FINAL_LINE_BEFORE_EXIT_1234567890"
	code, err := run(sock, []string{"/bin/sh", "-c", "printf '%s\\n' " + marker}, stdinR, &out, runOptions{
		childSignalGrace: time.Second,
		groupTermGrace:   time.Second,
		exitDrainGrace:   500 * time.Millisecond,
	})
	if err != nil || code != 0 {
		t.Fatalf("run() = (%d, %v), want (0, nil)", code, err)
	}
	if !strings.Contains(out.String(), marker) {
		t.Fatalf("output missed final child line: %q", out.String())
	}
}

func TestLoadLaunchSpecReadsAndDeletesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launch.start.json")
	raw, err := json.Marshal(LaunchSpec{
		Argv:     []string{"/bin/echo", ";", "hello"},
		Env:      map[string]string{"SECRET": "value"},
		CleanEnv: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	spec, err := LoadLaunchSpec(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("launch file was not deleted: %v", statErr)
	}
	if len(spec.Argv) != 3 || spec.Argv[1] != ";" || !spec.CleanEnv || spec.Env["SECRET"] != "value" {
		t.Fatalf("unexpected spec: %+v", spec)
	}
}
