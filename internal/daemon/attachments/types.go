package attachments

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/Lewin671/remote-agent/internal/agent"
)

// Sessions is the narrow interface the attachments module uses to query daemon
// state. Uploads and ImageStore never hold their own mutexes when calling
// methods on Sessions.
type Sessions interface {
	ProtectedSessions() map[string]bool
	QuotaBytes() int64
	ReserveBytes() int64
	StoragePaused() bool
	NoteWriteError(err error)
	Adapters() []agent.Adapter
	HasSession(sessionID string) bool
	SendSessionTurn(sessionID string) (cwd, turnID string, alive bool)
}

// RefInput carries the attachment IDs and request ID of one queued/held input
// so RestoreRefs does not depend on daemon's session or queue types.
type RefInput struct {
	RequestID string
	ImageIDs  []string
	FileIDs   []string
}

type controlMutex struct {
	once sync.Once
	gate chan struct{}
}

func (m *controlMutex) init() {
	m.once.Do(func() { m.gate = make(chan struct{}, 1) })
}

func (m *controlMutex) Lock() {
	m.init()
	m.gate <- struct{}{}
}

func (m *controlMutex) LockContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.init()
	select {
	case m.gate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			m.Unlock()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *controlMutex) TryLock() bool {
	m.init()
	select {
	case m.gate <- struct{}{}:
		return true
	default:
		return false
	}
}

func (m *controlMutex) Unlock() { <-m.gate }

type fileReplacedError struct{ error }

func (e *fileReplacedError) Unwrap() error      { return e.error }
func (e *fileReplacedError) FileReplaced() bool { return true }

func fileReplaced(err error) bool {
	var r interface{ FileReplaced() bool }
	return errors.As(err, &r) && r.FileReplaced()
}

func writeFileSync(path string, data []byte) error {
	return writeFileSyncDir(path, data, syncDir)
}

func writeFileSyncDir(path string, data []byte, syncFn func(string) error) error {
	if syncFn == nil {
		syncFn = syncDir
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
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
	if err := syncFn(filepath.Dir(path)); err != nil {
		return &fileReplacedError{err}
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// errClass describes an error for the log without the file paths that
// os errors carry.
func errClass(err error) string {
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

func newID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
