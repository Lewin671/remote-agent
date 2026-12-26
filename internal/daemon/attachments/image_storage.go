package attachments

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/imageproc"
	"github.com/Lewin671/remote-agent/shared/outcome"
)

const DefaultImageCacheQuota = int64(150 << 20)

func (u *Uploads) protectedSessions() map[string]bool {
	if u.sessions != nil {
		return u.sessions.ProtectedSessions()
	}
	return nil
}

// OpenImageStore opens (or returns) a session's ImageStore wired to u's
// disk-pause / write-error hooks and registered for cache trimming.
func (u *Uploads) OpenImageStore(sessionDir string) *ImageStore {
	st := OpenImageStore(sessionDir)
	if u.sessions != nil {
		st.Paused = u.sessions.StoragePaused
		st.WriteFailed = u.sessions.NoteWriteError
	}
	st.OnCacheBytes = u.addApproxCacheBytes
	key := filepath.Clean(sessionDir)
	u.storesMu.Lock()
	if u.stores == nil {
		u.stores = map[string]*ImageStore{}
	}
	u.stores[key] = st
	u.storesMu.Unlock()
	return st
}

// ForgetImageStore removes a pruned session's ImageStore from the cache-trim registry.
func (u *Uploads) ForgetImageStore(sessionDir string) {
	key := filepath.Clean(sessionDir)
	u.storesMu.Lock()
	delete(u.stores, key)
	u.storesMu.Unlock()
	u.cacheBytesKnown.Store(false)
}

func (u *Uploads) Expose(imgs []QueuedImage) error {
	syncFn := u.resolveSyncDir()
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, im := range imgs {
		t := u.byImage(im.ID, syncFn)
		if t == nil {
			// No record to mark; the CLI's own image check still applies.
			continue
		}
		t.Exposed = true
		t.AccessMs = time.Now().UnixMilli()
		if err := u.save(t, syncFn); err != nil {
			return err
		}
	}
	return nil
}

func (u *Uploads) Embedded(id string) {
	syncFn := u.resolveSyncDir()
	u.mu.Lock()
	defer u.mu.Unlock()
	if t := u.byImage(id, syncFn); t != nil {
		t.Embedded = true
		t.AccessMs = time.Now().UnixMilli()
		_ = u.save(t, syncFn)
	}
}

// ReleaseRefs drops a message's reference only after its queue change is durable.
// Images never passed to a CLI are removed once the final reference is gone.
func (u *Uploads) ReleaseRefs(imgs []QueuedImage, sessionID, request string) {
	syncFn := u.resolveSyncDir()
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, im := range imgs {
		t := u.byImage(im.ID, syncFn)
		if t == nil || t.Returning || t.Deleting || t.Session != sessionID {
			continue
		}
		delete(t.Refs, request)
		if err := u.save(t, syncFn); err != nil {
			continue
		}
		if len(t.Refs) == 0 && !t.Exposed {
			if err := u.removeOriginal(t, syncFn); err != nil {
				slog.Error("remove cancelled image", "err", errClass(err))
			}
		}
	}
}

func (u *Uploads) removeOriginal(t *Transfer, syncFn func(string) error) error {
	return u.deleteUpload(t, syncFn)
}

// A minute also covers the gap between user-message and turn-start records.
func reclaimable(t *Transfer, pins map[string]bool) bool {
	return !t.Returning && !t.Deleting && t.FileID == "" && t.Session != "" && len(t.Refs) == 0 && t.Embedded && !pins[t.Session] && time.Since(time.UnixMilli(t.AccessMs)) >= time.Minute
}

func (u *Uploads) records(syncFn func(string) error) ([]*Transfer, error) {
	if err := u.ensureIndexLocked(); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(u.byID))
	for k := range u.byID {
		if validHexID(k) {
			keys = append(keys, k)
		}
	}
	out := make([]*Transfer, 0, len(keys))
	for _, id := range keys {
		t, err := u.load(id, syncFn)
		if err == nil {
			out = append(out, t)
		}
	}
	return out, nil
}

func (u *Uploads) transferDiskBytes(t *Transfer) int64 {
	var total int64
	if fi, err := os.Stat(u.partial(t.ID) + ".json"); err == nil {
		total += fi.Size()
	}
	if fi, err := os.Stat(u.partial(t.ID) + ".part"); err == nil {
		total += fi.Size()
	}
	if t.artifactID() != "" {
		path := u.pending(t.relativeName())
		if t.Session != "" {
			path = t.sessionPath(u)
		}
		if fi, err := os.Stat(path); err == nil {
			total += fi.Size()
		}
	}
	return total
}

// makeRoom evicts only embedded originals whose current turn has ended.
// Unsent uploads expire by TTL; they are drafts, not disposable cache entries.
func (u *Uploads) makeRoom(add int64, pins map[string]bool, quota int64, syncFn func(string) error) error {
	used, err := u.usedBytes()
	if err != nil {
		return err
	}
	if used+add <= quota {
		return nil
	}
	records, err := u.records(syncFn)
	if err != nil {
		return err
	}
	sort.Slice(records, func(i, j int) bool { return records[i].AccessMs < records[j].AccessMs })
	evicted := false
	for _, t := range records {
		if !reclaimable(t, pins) {
			continue
		}
		freed := u.transferDiskBytes(t)
		if err := u.removeOriginal(t, syncFn); err != nil {
			return err
		}
		evicted = true
		used -= freed
		if used+add <= quota {
			if err := u.room(add, quota); err == nil || connect.CodeOf(err) != connect.CodeResourceExhausted {
				return err
			}
			if refreshed, rerr := u.usedBytes(); rerr == nil {
				used = refreshed
			}
		}
	}
	if evicted {
		if err := u.room(add, quota); err == nil || connect.CodeOf(err) != connect.CodeResourceExhausted {
			return err
		}
	}
	return outcome.FinalError(connect.NewError(connect.CodeResourceExhausted, errors.New("附件空间不足：可回收内容已清理；请在设备的附件存储中查看占用、结束不用的会话或提高限额")))
}

func (u *Uploads) Usage(clean bool, pins map[string]bool) (*pb.ImageStorageUsage, error) {
	if pins == nil {
		pins = u.protectedSessions()
	}
	quota := u.quotaBytes()
	syncFn := u.resolveSyncDir()
	u.mu.Lock()
	defer u.mu.Unlock()
	u.gcLocked(time.Now(), syncFn)
	if !clean {
		_ = u.makeRoom(0, pins, quota, syncFn)
	} // a lowered limit reclaims eligible originals now
	records, err := u.records(syncFn)
	if err != nil {
		return nil, err
	}
	usage := &pb.ImageStorageUsage{}
	sessions := map[string]*pb.ImageSessionStorage{}
	known := map[string]bool{}
	for _, t := range records {
		if clean && reclaimable(t, pins) {
			if err := u.removeOriginal(t, syncFn); err != nil {
				return nil, err
			}
		}
		if t.artifactID() == "" {
			usage.ReservedBytes += max(int64(0), t.Total-t.Persisted)
			continue
		}
		path := u.pending(t.relativeName())
		if t.Session != "" {
			path = t.sessionPath(u)
		}
		fi, err := os.Stat(path)
		if err != nil {
			continue
		}
		known[path] = true
		if t.Session != "" {
			row := sessions[t.Session]
			if row == nil {
				row = &pb.ImageSessionStorage{SessionId: t.Session}
				sessions[t.Session] = row
			}
			row.Bytes += fi.Size()
			if reclaimable(t, pins) {
				usage.ReclaimableBytes += fi.Size()
			} else {
				usage.ProtectedBytes += fi.Size()
				row.ProtectedBytes += fi.Size()
			}
		} else {
			usage.ProtectedBytes += fi.Size()
		}
	}
	// Actual disk bytes include orphan files and all receiving chunks.
	err = filepath.WalkDir(u.dir, func(path string, e fs.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if e.Type().IsRegular() {
			fi, err := e.Info()
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			usage.UploadBytes += fi.Size()
			// Files without a record (a crash between the two writes) count
			// as protected, rather than disappearing from the breakdown.
			ext := filepath.Ext(path)
			if !known[path] && uploadDataPath(u.dir, path, ext) {
				usage.ProtectedBytes += fi.Size()
				rel, _ := filepath.Rel(u.dir, path)
				owner := strings.Split(rel, string(filepath.Separator))[0]
				if owner != "partial" && owner != "pending" {
					row := sessions[owner]
					if row == nil {
						row = &pb.ImageSessionStorage{SessionId: owner}
						sessions[owner] = row
					}
					row.Bytes += fi.Size()
					row.ProtectedBytes += fi.Size()
				}
			}
		}
		return nil
	})
	for _, row := range sessions {
		usage.Sessions = append(usage.Sessions, row)
	}
	sort.Slice(usage.Sessions, func(i, j int) bool { return usage.Sessions[i].Bytes > usage.Sessions[j].Bytes })
	return usage, err
}

type imageCacheFile struct {
	path    string
	size    int64
	at      time.Time
	store   *ImageStore
	id      string
	display bool
}

// TrimImageCache enforces the display/preview blob budget across all session
// image stores. Cache blobs are replaceable; events already retain their
// previews and the CLI transcript retains the source. Pending displays evicted
// while offline explicitly become preview-only instead of pretending a large copy exists.
func (u *Uploads) TrimImageCache(limit int64) (int64, error) {
	return u.trimImageCache(limit, false)
}

func (u *Uploads) trimImageCache(limit int64, forceScan bool) (int64, error) {
	var writeErrs []error
	total, err := u.trimImageCacheLocked(limit, &writeErrs, forceScan)
	if u.sessions != nil {
		for _, werr := range writeErrs {
			u.sessions.NoteWriteError(werr)
		}
	}
	return total, err
}

func (u *Uploads) trimImageCacheLocked(limit int64, writeErrs *[]error, forceScan bool) (int64, error) {
	u.cacheMu.Lock()
	defer u.cacheMu.Unlock()
	if !forceScan && limit > 0 && u.cacheBytesKnown.Load() {
		if approx := u.approxCacheBytes.Load(); approx <= limit {
			if approx < 0 {
				approx = 0
			}
			return approx, nil
		}
	}
	seqBefore := u.cacheBytesSeq.Load()
	publishApprox := func(v int64) {
		if u.cacheBytesSeq.Load() == seqBefore {
			u.approxCacheBytes.Store(v)
			u.cacheBytesKnown.Store(true)
		} else {
			u.cacheBytesKnown.Store(false)
		}
	}
	u.storesMu.Lock()
	stores := make(map[string]*ImageStore, len(u.stores))
	for k, st := range u.stores {
		stores[k] = st
	}
	u.storesMu.Unlock()
	sessionsDir := filepath.Join(u.root, "sessions")
	var files []imageCacheFile
	var total int64
	entries, err := os.ReadDir(sessionsDir)
	if os.IsNotExist(err) {
		publishApprox(0)
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sdir := filepath.Clean(filepath.Join(sessionsDir, e.Name()))
		st := stores[sdir]
		if st == nil {
			st = OpenImageStore(sdir)
		}
		st.mu.Lock()
		es, err := os.ReadDir(st.dir)
		if err != nil && !os.IsNotExist(err) {
			st.mu.Unlock()
			return 0, err
		}
		for _, f := range es {
			display := strings.HasSuffix(f.Name(), ".display")
			if !display && !strings.HasSuffix(f.Name(), ".preview") {
				continue
			}
			fi, err := f.Info()
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				st.mu.Unlock()
				return 0, err
			}
			ext := ".preview"
			if display {
				ext = ".display"
			}
			files = append(files, imageCacheFile{filepath.Join(st.dir, f.Name()), fi.Size(), fi.ModTime(), st, strings.TrimSuffix(f.Name(), ext), display})
			total += fi.Size()
		}
		st.mu.Unlock()
	}
	if total <= limit {
		publishApprox(total)
		return total, nil
	}
	sort.Slice(files, func(i, j int) bool { return files[i].at.Before(files[j].at) })
	for _, f := range files {
		if total <= limit {
			break
		}
		f.store.mu.Lock()
		if fi, err := os.Stat(f.path); err == nil && !fi.ModTime().Equal(f.at) {
			f.store.mu.Unlock()
			continue // touched after this LRU snapshot; reconsider next pass
		}
		err := os.Remove(f.path)
		if err != nil && !os.IsNotExist(err) {
			f.store.mu.Unlock()
			publishApprox(total)
			return total, err
		}
		total -= f.size
		if f.display {
			if im := f.store.byID[f.id]; im != nil && im.State == imagePending {
				im.State = imageFailed
				// The blob has been reclaimed; a failed index refresh must not undo
				// successful cleanup. A later pass safely recognizes a missing blob.
				if err := f.store.saveIndexLocked(writeFileSync); err != nil {
					*writeErrs = append(*writeErrs, err)
				}
			}
		}
		f.store.mu.Unlock()
	}
	publishApprox(total)
	return total, nil
}

// Storage runs GC / optional reclamation and cache trimming, returning full usage.
func (u *Uploads) Storage(clean bool) (*pb.ImageStorageUsage, error) {
	pins := u.protectedSessions()
	usage, err := u.Usage(clean, pins)
	if err != nil {
		return nil, err
	}
	limit := DefaultImageCacheQuota
	if clean {
		limit = 0
	}
	if u.sessions != nil {
		usage.EmergencyReserveBytes = u.sessions.ReserveBytes()
	}
	usage.CacheBytes, err = u.trimImageCache(limit, true)
	return usage, err
}

func (u *Uploads) GCLoop(stop <-chan struct{}) {
	timer := time.NewTicker(10 * time.Minute)
	defer timer.Stop()
	for {
		if _, err := u.Storage(false); err != nil {
			slog.Error("clean image storage", "err", errClass(err))
		}
		select {
		case <-stop:
			return
		case <-timer.C:
		}
	}
}

// ReferenceRecords loads the transfer index once before session restoration.
func (u *Uploads) ReferenceRecords() (map[string][]*Transfer, error) {
	syncFn := u.resolveSyncDir()
	u.mu.Lock()
	defer u.mu.Unlock()
	records, err := u.records(syncFn)
	if err != nil {
		return nil, err
	}
	bySession := map[string][]*Transfer{}
	for _, t := range records {
		if t.Session != "" {
			bySession[t.Session] = append(bySession[t.Session], t)
		}
	}
	return bySession, nil
}

// RestoreRefs reconciles a restored session's durable queue and event log
// against provisional transfer claims. On startup durable queue/history
// acceptance wins over provisional claims.
func (u *Uploads) RestoreRefs(sessionID string, queueLost bool, pendingUploads []string, queued, held []RefInput, eachEvent func(func(*pb.Event)) error, records []*Transfer) {
	if len(records) == 0 || queueLost {
		return
	}
	wanted := map[string]bool{}
	for _, t := range records {
		if t.artifactID() != "" && !t.Returning && !t.Deleting {
			wanted[t.artifactID()] = true
		}
	}
	if len(wanted) == 0 {
		return
	}
	accepted := map[string]bool{}
	refsByID := map[string]map[string]bool{}
	add := func(id, request string, ref bool) {
		if !wanted[id] {
			return
		}
		accepted[id] = true
		if ref {
			if refsByID[id] == nil {
				refsByID[id] = map[string]bool{}
			}
			refsByID[id][request] = true
		}
	}
	for _, id := range pendingUploads {
		add(id, "", false)
	}
	for kind, list := range [][]RefInput{queued, held} {
		for _, in := range list {
			for _, id := range in.FileIDs {
				add(id, in.RequestID, true)
			}
			for _, id := range in.ImageIDs {
				add(id, in.RequestID, kind == 0)
			}
		}
	}
	witness := map[string]bool{}
	// History binds acceptance to artifact IDs, never just a request ID:
	// the dedup window may have expired and that request ID may be reused.
	if err := eachEvent(func(e *pb.Event) {
		if in := e.GetInputState(); in != nil && (in.Status == pb.InputStatus_INPUT_STATUS_QUEUED || in.Status == pb.InputStatus_INPUT_STATUS_HELD_BY_CLI) {
			for _, f := range in.Files {
				add(f.FileId, "", false)
			}
			for _, id := range in.ImageIds {
				add(id, "", false)
			}
		}
		if m := e.GetUserMessage(); m != nil {
			for _, f := range m.Files {
				add(f.FileId, "", false)
			}
			for _, im := range m.Images {
				if im.UploadId != "" && im.ImageId != "" {
					add(im.UploadId, "", false)
					witness[im.UploadId] = true
				}
			}
		}
	}); err != nil {
		slog.Error("restore upload acceptance", "session", sessionID, "err", errClass(err))
		return
	}
	syncFn := u.resolveSyncDir()
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, snapshot := range records {
		t, err := u.loadFromDisk(snapshot.ID, syncFn)
		if err != nil {
			if connect.CodeOf(err) != connect.CodeNotFound {
				slog.Error("reload upload references", "err", errClass(err))
			}
			continue
		}
		if t.Session != sessionID || t.artifactID() != snapshot.artifactID() || t.Returning || t.Deleting {
			continue
		}
		id := t.artifactID()
		if !t.Accepted && !accepted[id] && !t.Exposed && !t.Embedded {
			if err := u.startReturn(t, syncFn); err != nil {
				slog.Error("return unaccepted upload", "err", errClass(err))
			}
			continue
		}
		t.Accepted = true
		t.Refs = refsByID[id]
		if witness[t.ImageID] {
			t.Embedded = true
		}
		if err := u.save(t, syncFn); err != nil {
			continue
		}
		if t.FileID == "" && len(t.Refs) == 0 && !t.Exposed {
			_ = u.removeOriginal(t, syncFn)
		}
	}
}

func (u *Uploads) TouchPath(path string) {
	id := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if !validHexID(id) {
		return
	}
	syncFn := u.resolveSyncDir()
	u.mu.Lock()
	defer u.mu.Unlock()
	if t := u.byImage(id, syncFn); t != nil && t.Session != "" && filepath.Clean(path) == filepath.Join(u.SessionDir(t.Session), t.ImageID+"."+imageproc.Ext(t.Format)) {
		t.AccessMs = time.Now().UnixMilli()
		t.Exposed, t.Embedded = true, true
		_ = u.save(t, syncFn)
	}
}
