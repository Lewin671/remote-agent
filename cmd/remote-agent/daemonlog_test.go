package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestRotatingLogCapsTotalSizeAndRotatesOnStartup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "daemon.log")

	// Pre-seed an oversized log file to verify immediate rotation on startup.
	initial := strings.Repeat("a", 150)
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := openRotatingLog(path, 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	gotBackup, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatalf("expected startup rotation to create .1: %v", err)
	}
	if string(gotBackup) != initial {
		t.Fatalf("startup backup mismatch: got %d bytes, want %d", len(gotBackup), len(initial))
	}

	// Write three chunks of 60 bytes each with maxBytes=100:
	// chunk1 -> active(60)
	// chunk2 -> rotate (active->.1=chunk1), active(60=chunk2)
	// chunk3 -> rotate (active->.1=chunk2, replacing chunk1), active(60=chunk3)
	c1 := strings.Repeat("1", 60)
	c2 := strings.Repeat("2", 60)
	c3 := strings.Repeat("3", 60)
	for _, c := range []string{c1, c2, c3} {
		if _, err := w.Write([]byte(c)); err != nil {
			t.Fatal(err)
		}
	}

	active, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if string(active) != c3 {
		t.Fatalf("active log = %q, want %q", string(active), c3)
	}
	if string(backup) != c2 {
		t.Fatalf("backup log = %q, want %q", string(backup), c2)
	}
	if _, err := os.Stat(path + ".2"); !os.IsNotExist(err) {
		t.Fatalf("only one backup (.1) should exist, stat .2 err=%v", err)
	}
}

func TestRotatingLogDup2FollowsRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "daemon.log")

	// Allocate a scratch fd to act like stderr so we never disturb test stderr.
	scratch, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer scratch.Close()
	targetFD := int(scratch.Fd())

	w, err := openRotatingLog(path, 50, []int{targetFD})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	if _, err := w.Write([]byte(strings.Repeat("x", 40))); err != nil {
		t.Fatal(err)
	}
	// Trigger rotation (40 + 40 > 50).
	if _, err := w.Write([]byte(strings.Repeat("y", 40))); err != nil {
		t.Fatal(err)
	}
	// Direct write to targetFD (simulating Go runtime panic output to fd 2)
	// must land in the new active daemon.log, not the rotated .1 file.
	if _, err := unix.Write(targetFD, []byte("PANIC_TRACE\n")); err != nil {
		t.Fatalf("direct write to dup2 target failed: %v", err)
	}

	active, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(active), "PANIC_TRACE") {
		t.Fatalf("panic write did not reach active log: %q", string(active))
	}
	if strings.Contains(string(backup), "PANIC_TRACE") {
		t.Fatalf("panic write went to rotated backup: %q", string(backup))
	}
}
