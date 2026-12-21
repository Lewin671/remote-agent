package attachments

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
)

func newTestUploads(root string) *Uploads {
	return New(root, nil)
}

var storageTestSlots = make(chan struct{}, 4)

func parallelStorageTest(t *testing.T) {
	t.Helper()
	t.Parallel()
	storageTestSlots <- struct{}{}
	t.Cleanup(func() { <-storageTestSlots })
}

func storageUpload(t *testing.T, u *Uploads) string {
	t.Helper()
	data := testPNG(t, 64, 64, color.RGBA{R: 120, G: 180, B: 220, A: 255})
	sum := sha256.Sum256(data)
	id := newID(16)
	if _, err := u.Begin(&pb.BeginBlobWriteRequest{TransferId: id, Target: imageTarget(pb.ImageFormat_IMAGE_FORMAT_PNG), TotalBytes: int64(len(data)), Sha256: sum[:]}, "phone"); err != nil {
		t.Fatal(err)
	}
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: id, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(data)}, "phone"); err != nil {
		t.Fatal(err)
	}
	st, err := u.Commit(id, "phone")
	if err != nil {
		t.Fatal(err)
	}
	return st.GetImageId()
}

type completedUploadFixture struct {
	images, files []string
	record        *Transfer
	bytes         []byte
}

func completedUpload(t *testing.T, image bool, name string, data []byte) func(*testing.T, *Uploads) completedUploadFixture {
	t.Helper()
	u := newTestUploads(t.TempDir())
	var f completedUploadFixture
	if image {
		f.images = []string{storageUpload(t, u)}
		f.record = u.findByImage(f.images[0])
	} else {
		f.files = []string{uploadFile(t, u, name, data)}
		f.record = u.findByFile(f.files[0])
	}
	var err error
	f.bytes, err = os.ReadFile(u.pending(f.record.relativeName()))
	if err != nil {
		t.Fatal(err)
	}
	return func(t *testing.T, target *Uploads) completedUploadFixture {
		t.Helper()
		if err := os.CopyFS(target.dir, os.DirFS(u.dir)); err != nil {
			t.Fatal(err)
		}
		result := f
		record, err := target.loadTransfer(f.record.ID)
		result.record = record
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
}

func uploadFile(t *testing.T, u *Uploads, name string, data []byte) string {
	t.Helper()
	sum := sha256.Sum256(data)
	id := newID(16)
	if _, err := u.Begin(&pb.BeginBlobWriteRequest{TransferId: id, Target: fileTarget(name), TotalBytes: int64(len(data)), Sha256: sum[:]}, "phone"); err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: id, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE, Offset: 0, Data: padBlobChunk(nil)}, "phone"); err != nil {
			t.Fatal(err)
		}
	}
	for off := 0; off < len(data); off += BlobChunkBytes {
		end := min(off+BlobChunkBytes, len(data))
		if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: id, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE, Offset: int64(off), Data: padBlobChunk(data[off:end])}, "phone"); err != nil {
			t.Fatal(err)
		}
	}
	st, err := u.Commit(id, "phone")
	if err != nil {
		t.Fatal(err)
	}
	return st.GetFileId()
}

type exitedMeta struct {
	ID     string `json:"id"`
	Exited bool   `json:"exited"`
}

func (m *exitedMeta) save(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return writeFileSync(filepath.Join(dir, "session.json"), b)
}

func (u *Uploads) loadTransfer(id string) (*Transfer, error) {
	syncFn := u.resolveSyncDir()
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.load(id, syncFn)
}

func (u *Uploads) saveTransfer(tr *Transfer) error {
	syncFn := u.resolveSyncDir()
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.save(tr, syncFn)
}

func (u *Uploads) findByImage(imageID string) *Transfer {
	syncFn := u.resolveSyncDir()
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.byImage(imageID, syncFn)
}

func (u *Uploads) findByFile(fileID string) *Transfer {
	syncFn := u.resolveSyncDir()
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.byFile(fileID, syncFn)
}

type fakeSessions struct {
	u       *Uploads
	locked  bool
	quota   int64
	quotaFn func() int64
}

func (f *fakeSessions) assertUnlocked() {
	if f.u == nil {
		return
	}
	if !f.u.mu.TryLock() {
		f.locked = true
		return
	}
	f.u.mu.Unlock()
}

func (f *fakeSessions) ProtectedSessions() map[string]bool {
	f.assertUnlocked()
	return map[string]bool{}
}
func (f *fakeSessions) QuotaBytes() int64 {
	f.assertUnlocked()
	if f.quotaFn != nil {
		return f.quotaFn()
	}
	return f.quota
}
func (f *fakeSessions) ReserveBytes() int64       { f.assertUnlocked(); return 0 }
func (f *fakeSessions) StoragePaused() bool       { f.assertUnlocked(); return false }
func (f *fakeSessions) NoteWriteError(error)      { f.assertUnlocked() }
func (f *fakeSessions) Adapters() []agent.Adapter { f.assertUnlocked(); return nil }
func (f *fakeSessions) HasSession(string) bool    { f.assertUnlocked(); return true }
func (f *fakeSessions) SendSessionTurn(string) (string, string, bool) {
	f.assertUnlocked()
	return "", "", true
}

func TestUploadsNeverHoldsLockAcrossSessions(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	fake := &fakeSessions{quota: MaxUploadStorage}
	u := New(root, fake)
	fake.u = u

	data := []byte("hello attachment")
	fid := uploadFile(t, u, "hello.txt", data)
	if _, err := u.TakeUploads(nil, []string{fid}, "phone", "sess-1", "req-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Storage(false); err != nil {
		t.Fatal(err)
	}
	if _, err := u.UsageSnapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	u.GC(time.Now())
	if fake.locked {
		t.Fatal("Uploads called Sessions while holding Uploads.mu")
	}
}

func TestDeferredImageWritesPauseImmediately(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st := OpenImageStore(dir)
	st.Paused = func() bool { return true }
	path := filepath.Join(dir, "fixture")
	var writeErr error
	if e := st.write(path, []byte("cache"), true, &writeErr); !errors.Is(e, errDeferredImageWrite) {
		t.Fatal(e)
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("paused cache wrote")
	}
}
