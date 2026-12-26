package fsutil

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type fileReplacedError struct{ error }

func (e *fileReplacedError) Unwrap() error      { return e.error }
func (e *fileReplacedError) FileReplaced() bool { return true }

// FileReplaced reports whether the target file was atomically replaced even
// though syncing its parent directory failed.
func FileReplaced(err error) bool {
	var replaced interface{ FileReplaced() bool }
	return errors.As(err, &replaced) && replaced.FileReplaced()
}

// WriteFileSync atomically replaces an owner-only file and syncs its parent
// directory.
func WriteFileSync(path string, data []byte) error {
	return WriteFileSyncDir(path, data, SyncDir)
}

// WriteFileSyncMode atomically replaces path with permissions mode and syncs
// its parent directory.
func WriteFileSyncMode(path string, data []byte, mode os.FileMode) error {
	return writeFileSyncDirMode(path, data, mode, SyncDir)
}

// WriteFileSyncDir atomically replaces path and calls sync on its parent
// directory (defaulting to SyncDir when nil).
func WriteFileSyncDir(path string, data []byte, sync func(string) error) error {
	return writeFileSyncDirMode(path, data, 0, sync)
}

func writeFileSyncDirMode(path string, data []byte, mode os.FileMode, sync func(string) error) error {
	if sync == nil {
		sync = SyncDir
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if mode != 0 {
		if err := f.Chmod(mode); err != nil {
			f.Close()
			return err
		}
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if err := sync(filepath.Dir(path)); err != nil {
		return &fileReplacedError{fmt.Errorf("sync directory after replacing file: %w", err)}
	}
	return nil
}

// SyncDir makes a rename or new file in dir durable.
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// ErrClass describes an OS error for logs without leaking file paths.
func ErrClass(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Op + ": " + pe.Err.Error()
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Op + ": " + le.Err.Error()
	}
	return err.Error()
}

// NewID returns n random bytes encoded as lowercase hex.
func NewID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
