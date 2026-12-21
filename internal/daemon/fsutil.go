package daemon

import "github.com/Lewin671/remote-agent/internal/fsutil"

type controlMutex = fsutil.ControlMutex

var (
	fileReplaced     = fsutil.FileReplaced
	writeFileSync    = fsutil.WriteFileSync
	writeFileSyncDir = fsutil.WriteFileSyncDir
	syncDir          = fsutil.SyncDir
	errClass         = fsutil.ErrClass
	newID            = fsutil.NewID
)

func (d *Daemon) writeStateFile(path string, data []byte) error {
	return fsutil.WriteFileSyncDir(path, data, d.syncStateDir)
}
