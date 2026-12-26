package attachments

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// Step gives fault tests the same boundaries used by every caller. A crash
// after a successful operation must be recoverable without the caller's undo.
func (u *Uploads) Step(name string, work func() error) error {
	if u.BeforeUploadStep != nil {
		if err := u.BeforeUploadStep(name); err != nil {
			return err
		}
	}
	if err := work(); err != nil {
		return err
	}
	if u.AfterUploadStep != nil {
		u.AfterUploadStep(name)
	}
	return nil
}

// All completed artifacts keep .part until the destination ancestry and the
// completion record are durable. Images use cleaned bytes, files a hard link.
func (u *Uploads) commitUpload(t *Transfer, write func(string) error, syncFn func(string) error) (*pb.BlobWriteStatus, error) {
	dst := u.pending(t.relativeName())
	if err := u.Step("complete-directory", func() error { return u.mkdirUploadDir(filepath.Dir(dst), syncFn) }); err != nil {
		return nil, err
	}
	if err := u.Step("complete-bytes", func() error { return write(dst) }); err != nil {
		return nil, err
	}
	if err := u.Step("complete-destination", func() error { return u.syncUploadDirs(filepath.Dir(dst), syncFn) }); err != nil {
		u.removeCompletion(dst, t.FileID != "")
		return nil, err
	}
	if err := u.Step("complete-record", func() error { return u.save(t, syncFn) }); err != nil {
		if !fileReplaced(err) {
			u.removeCompletion(dst, t.FileID != "")
		}
		return nil, err
	}
	return u.finishCompletion(t, syncFn)
}

func (u *Uploads) removeCompletion(dst string, file bool) {
	if file {
		_ = os.RemoveAll(filepath.Dir(dst))
	} else {
		_ = os.Remove(dst)
	}
}

func (u *Uploads) finishCompletion(t *Transfer, syncFn func(string) error) (*pb.BlobWriteStatus, error) {
	if err := u.Step("complete-unlink", func() error {
		err := os.Remove(u.partial(t.ID) + ".part")
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}); err != nil {
		return nil, err
	}
	if err := u.Step("complete-source", func() error { return u.syncUploadDirs(filepath.Dir(u.partial(t.ID)), syncFn) }); err != nil {
		return nil, err
	}
	return t.status(), nil
}

// The completion record may be visible after its last fsync failed. Re-sync
// both bytes' directory and record before discarding the retained original.
func (u *Uploads) durableFileStatus(t *Transfer, syncFn func(string) error) (*pb.BlobWriteStatus, error) {
	if err := u.Step("complete-destination", func() error {
		path := u.pending(t.relativeName())
		if t.Session != "" {
			path = t.sessionPath(u)
		}
		return u.syncUploadDirs(filepath.Dir(path), syncFn)
	}); err != nil {
		return nil, err
	}
	if err := u.Step("complete-record", func() error { return u.save(t, syncFn) }); err != nil {
		return nil, err
	}
	return u.finishCompletion(t, syncFn)
}

// Session is the forward intent; Session+Returning is the reverse intent.
// The owner is never cleared until BOTH sides of rename have been synced.
// A retry handles bytes on either side, including a rename with failed fsync.
func (u *Uploads) moveUpload(t *Transfer, syncFn func(string) error) error {
	if err := u.Step("move-intent", func() error { return u.save(t, syncFn) }); err != nil {
		return err
	}
	src, dst := u.pending(t.relativeName()), t.sessionPath(u)
	if t.Returning {
		src, dst = dst, src
	}
	if _, err := os.Stat(src); err == nil {
		if err := u.Step("move-directory", func() error { return u.mkdirUploadDir(filepath.Dir(dst), syncFn) }); err != nil {
			return err
		}
		if err := u.Step("move-rename", func() error { return os.Rename(src, dst) }); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		if err := u.Step("move-destination", func() error { return u.syncUploadDirs(filepath.Dir(dst), syncFn) }); err != nil {
			return err
		}
		if err := u.Step("move-source", func() error { return u.syncExistingUploadDir(filepath.Dir(src), syncFn) }); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) || !t.Returning {
		return err
	}
	// Both missing on return means there are no bytes left to recover; let the
	// unowned record expire instead of pinning it to a vanished session forever.
	if t.Returning {
		owner, refs, accepted := t.Session, t.Refs, t.Accepted
		t.Session, t.Returning, t.Refs, t.Accepted = "", false, nil, false
		if err := u.Step("move-clear", func() error { return u.save(t, syncFn) }); err != nil {
			t.Session, t.Returning, t.Refs, t.Accepted = owner, true, refs, accepted
			return err
		}
	}
	if t.FileID != "" {
		_ = os.Remove(filepath.Dir(src))
	} // empty only; not part of ownership
	return nil
}

func (u *Uploads) startReturn(t *Transfer, syncFn func(string) error) error {
	t.Returning = true
	t.Refs = nil
	return u.returnPending(t, syncFn)
}

func (u *Uploads) returnPending(t *Transfer, syncFn func(string) error) error {
	if !t.Returning || t.Session == "" {
		return errors.New("upload has no return intent")
	}
	return u.moveUpload(t, syncFn)
}

func (u *Uploads) syncExistingUploadDir(dir string, syncFn func(string) error) error {
	for {
		if _, err := os.Stat(dir); err == nil {
			return u.syncUploadDirs(dir, syncFn)
		} else if !os.IsNotExist(err) {
			return err
		}
		if dir == u.dir {
			return errors.New("missing upload root")
		}
		dir = filepath.Dir(dir)
	}
}

// Record deletion is last. A durable tombstone makes abort, expiry, image LRU
// and session exit the same retryable operation, even after bytes disappeared.
func (u *Uploads) deleteUpload(t *Transfer, syncFn func(string) error) error {
	t.Deleting = true
	if err := u.Step("delete-intent", func() error { return u.save(t, syncFn) }); err != nil {
		return err
	}
	if t.artifactID() != "" {
		path := u.pending(t.relativeName())
		if t.Session != "" {
			path = t.sessionPath(u)
		}
		if t.FileID != "" {
			path = filepath.Dir(path)
		}
		if err := u.Step("delete-bytes", func() error { return os.RemoveAll(path) }); err != nil {
			return err
		}
		if err := u.Step("delete-directory", func() error { return u.syncExistingUploadDir(filepath.Dir(path), syncFn) }); err != nil {
			return err
		}
	}
	if err := u.Step("delete-part", func() error {
		err := os.Remove(u.partial(t.ID) + ".part")
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}); err != nil {
		return err
	}
	if err := u.Step("delete-source", func() error { return u.syncUploadDirs(filepath.Dir(u.partial(t.ID)), syncFn) }); err != nil {
		return err
	}
	if err := u.Step("delete-record", func() error {
		err := os.Remove(u.partial(t.ID) + ".json")
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}); err != nil {
		return err
	}
	if u.indexed {
		u.indexDeleteLocked(t.ID)
	}
	return u.Step("delete-index", func() error { return u.syncUploadDirs(filepath.Dir(u.partial(t.ID)), syncFn) })
}

// Startup and periodic GC use the same direction/priority. In particular a
// Returning upload cannot be moved forward or deleted as an exited session's.
// This also runs BEFORE session liveness restoration: only persisted transfer
// intents authorize deletion here. Exit-based cleanup belongs to later GC.
func (u *Uploads) recoverUpload(t *Transfer, syncFn func(string) error) error {
	if t.Deleting {
		return u.deleteUpload(t, syncFn)
	}
	if t.Returning {
		return u.returnPending(t, syncFn)
	}
	if t.Session != "" {
		if err := u.moveUpload(t, syncFn); err != nil {
			return err
		}
	}
	if t.artifactID() != "" {
		if _, err := os.Stat(u.partial(t.ID) + ".part"); err == nil {
			_, err = u.durableFileStatus(t, syncFn)
			return err
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// ConfirmAcceptance is called only after queue.json, including these witnesses,
// is durable. Keep failed markers in the queue's bridge until a later write can
// acknowledge them. A new claim cannot mark itself accepted just by saving ownership.
func (u *Uploads) ConfirmAcceptance(session string, ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	syncFn := u.resolveSyncDir()
	u.mu.Lock()
	defer u.mu.Unlock()
	// The quota index may skip unreadable records, but acceptance cannot:
	// failing to find an artifact is not proof that its witness can retire.
	entries, err := os.ReadDir(filepath.Join(u.dir, "partial"))
	if err != nil {
		slog.Error("read upload acceptance", "err", errClass(err))
		return ids
	}
	byID := map[string]*Transfer{}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		t, err := u.loadFromDisk(strings.TrimSuffix(entry.Name(), ".json"), syncFn)
		if connect.CodeOf(err) == connect.CodeNotFound {
			if _, statErr := os.Stat(u.partial(strings.TrimSuffix(entry.Name(), ".json")) + ".json"); os.IsNotExist(statErr) {
				continue
			}
			// An unreadable/incomplete record can look expired to load().
			// Its continued presence is not evidence of a completed deletion.
			return ids
		}
		if err != nil {
			slog.Error("read upload acceptance", "err", errClass(err))
			return ids
		}
		byID[t.artifactID()] = t
	}
	var pending []string
	for _, id := range ids {
		t := byID[id]
		if t == nil || t.Session != session || t.Returning || t.Deleting {
			continue
		}
		t.Accepted = true
		// Re-save even a visible true value: a previous record fsync may
		// have failed. Visibility alone must not retire the queue witness.
		if err := u.Step("acceptance-record", func() error { return u.save(t, syncFn) }); err != nil {
			pending = append(pending, id)
			slog.Error("save upload acceptance", "err", errClass(err))
		}
	}
	return pending
}

// Check between bounded disk steps. A blocked syscall itself remains owned by
// the transport execution; cancellation never pretends it has exited.
func (u *Uploads) stepContext(ctx context.Context, name string, work func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return u.Step(name, work)
}
