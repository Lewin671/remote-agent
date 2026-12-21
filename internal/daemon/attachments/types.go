package attachments

import (
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/fsutil"
)

// Sessions is the narrow interface the attachments module uses to query daemon
// state. Uploads and ImageStore never hold their own mutexes when calling
// methods on Sessions (except ImageStore.Process calling leaf diskGuard hooks
// Paused/WriteFailed).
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

type controlMutex = fsutil.ControlMutex

var (
	fileReplaced     = fsutil.FileReplaced
	writeFileSync    = fsutil.WriteFileSync
	writeFileSyncDir = fsutil.WriteFileSyncDir
	syncDir          = fsutil.SyncDir
	errClass         = fsutil.ErrClass
	newID            = fsutil.NewID
)
