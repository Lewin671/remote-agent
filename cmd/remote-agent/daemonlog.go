package main

import (
	"log"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/unix"
)

const daemonLogMaxBytes int64 = 10 << 20 // 10 MiB active + 1 backup (.1) <= 20 MiB

// rotatingLog writes to path and rotates path -> path+".1" once writes would
// exceed maxBytes. When dupFDs are set (e.g. stderr/stdout under launchd or
// systemd), each rotation atomically dup2s the new file onto those descriptors
// so runtime panic stack traces and stray stderr output never go to an unlinked
// inode.
type rotatingLog struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	dupFDs   []int
	file     *os.File
	size     int64
}

func openRotatingLog(path string, maxBytes int64, dupFDs []int) (*rotatingLog, error) {
	if maxBytes <= 0 {
		maxBytes = daemonLogMaxBytes
	}
	w := &rotatingLog{
		path:     path,
		maxBytes: maxBytes,
		dupFDs:   append([]int(nil), dupFDs...),
	}
	if err := w.openInitial(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *rotatingLog) openInitial() error {
	if info, err := os.Stat(w.path); err == nil && info.Size() >= w.maxBytes {
		_ = os.Rename(w.path, w.path+".1")
	}
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	for _, fd := range w.dupFDs {
		if err := unix.Dup2(int(f.Fd()), fd); err != nil {
			_ = f.Close()
			return err
		}
	}
	w.file = f
	w.size = info.Size()
	return nil
}

func (w *rotatingLog) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return 0, os.ErrClosed
	}
	if w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		w.rotateLocked()
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *rotatingLog) rotateLocked() {
	if err := os.Rename(w.path, w.path+".1"); err != nil && !os.IsNotExist(err) {
		return
	}
	next, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	for _, fd := range w.dupFDs {
		if err := unix.Dup2(int(next.Fd()), fd); err != nil {
			_ = next.Close()
			return
		}
	}
	_ = w.file.Close()
	w.file = next
	w.size = 0
}

func (w *rotatingLog) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

// setupDaemonLog enables size-bounded rotation for stateDir/daemon.log when
// stderr is already redirected to that file (launchd StandardErrorPath or
// systemd StandardError=append:...). Foreground/terminal runs and tests that
// redirect stderr elsewhere are left untouched.
func setupDaemonLog(stateDir string) func() {
	logPath := filepath.Join(stateDir, "daemon.log")
	logInfo, err := os.Stat(logPath)
	if err != nil {
		return func() {}
	}
	stderrInfo, err := os.Stderr.Stat()
	if err != nil || !os.SameFile(stderrInfo, logInfo) {
		return func() {}
	}
	dupFDs := []int{int(os.Stderr.Fd())}
	if stdoutInfo, err := os.Stdout.Stat(); err == nil && os.SameFile(stdoutInfo, logInfo) {
		dupFDs = append(dupFDs, int(os.Stdout.Fd()))
	}
	w, err := openRotatingLog(logPath, daemonLogMaxBytes, dupFDs)
	if err != nil {
		return func() {}
	}
	prev := log.Writer()
	log.SetOutput(w)
	return func() {
		log.SetOutput(prev)
		_ = w.Close()
	}
}
