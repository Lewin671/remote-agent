package attachments

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image/color"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

const tid = "0123456789abcdef0123456789abcdef"

func imageTarget(format pb.ImageFormat) *pb.BlobWriteTarget {
	return &pb.BlobWriteTarget{Target: &pb.BlobWriteTarget_AttachmentImage{AttachmentImage: &pb.AttachmentImageTarget{Format: format}}}
}

func fileTarget(name string) *pb.BlobWriteTarget {
	return &pb.BlobWriteTarget{Target: &pb.BlobWriteTarget_AttachmentFile{AttachmentFile: &pb.AttachmentFileTarget{FileName: name}}}
}

func padBlobChunk(b []byte) []byte {
	out := make([]byte, BlobChunkBytes)
	copy(out, b)
	return out
}

func beginUpload(t *testing.T, u *Uploads, data []byte, device string) *pb.BlobWriteStatus {
	t.Helper()
	sum := sha256.Sum256(data)
	st, err := u.Begin(&pb.BeginBlobWriteRequest{TransferId: tid, Target: imageTarget(pb.ImageFormat_IMAGE_FORMAT_PNG), TotalBytes: int64(len(data)), Sha256: sum[:]}, device)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestUploads(t *testing.T) {
	root := t.TempDir()
	u := newTestUploads(root)
	data := testPNG(t, 300, 200, color.RGBA{0, 200, 0, 255})
	st := beginUpload(t, u, data, "phone")
	if st.State != pb.BlobWriteState_BLOB_WRITE_STATE_RECEIVING || st.BlobChunkBytes != BlobChunkBytes || st.Kind != pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE {
		t.Fatalf("begin %v", st)
	}
	// Beginning again is a no-op; another device cannot touch it.
	beginUpload(t, u, data, "phone")
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(data)}, "laptop"); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("other device: %v", err)
	}
	// Mismatched kind, unaligned size, or non-zero padding past total_bytes are rejected.
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE, Data: padBlobChunk(data)}, "phone"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("wrong kind: %v", err)
	}
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: data}, "phone"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("unpadded chunk: %v", err)
	}
	dirtyPad := padBlobChunk(data)
	dirtyPad[len(data)] = 1
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: dirtyPad}, "phone"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("non-zero padding: %v", err)
	}
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Offset: 1, Data: padBlobChunk(data[1:])}, "phone"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("misaligned offset: %v", err)
	}
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Offset: -BlobChunkBytes, Data: padBlobChunk(data)}, "phone"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("negative offset: %v", err)
	}
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Offset: BlobChunkBytes, Data: make([]byte, BlobChunkBytes)}, "phone"); connect.CodeOf(err) != connect.CodeOutOfRange {
		t.Fatalf("gap: %v", err)
	}
	if _, err := u.Commit(tid, "phone"); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("early commit: %v", err)
	}
	if st, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(data)}, "phone"); err != nil || st.PersistedBytes != int64(len(data)) {
		t.Fatalf("chunk 1: %v %v", st, err)
	}
	// A retried chunk is fine, a different one at the same place is not.
	if st, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(data)}, "phone"); err != nil || st.PersistedBytes != int64(len(data)) {
		t.Fatalf("retry: %v %v", st, err)
	}
	bad := bytes.Clone(data)
	bad[0] ^= 1
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(bad)}, "phone"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("changed chunk: %v", err)
	}
	st, err := u.Commit(tid, "phone")
	if err != nil || st.State != pb.BlobWriteState_BLOB_WRITE_STATE_COMPLETE || st.GetImageId() == "" || st.Width != 300 {
		t.Fatalf("commit %v %v", st, err)
	}
	if again, _ := u.Commit(tid, "phone"); again.GetImageId() != st.GetImageId() {
		t.Fatal("committing again gave another image")
	}
	if err := u.Check([]string{st.GetImageId()}, "laptop"); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("other device's image: %v", err)
	}
	imgs, err := u.Take([]string{st.GetImageId()}, "phone", "sess1", "r1")
	if err != nil || len(imgs) != 1 || filepath.Dir(imgs[0].Path) != filepath.Join(u.dir, "sess1") || filepath.Ext(imgs[0].Path) != ".png" {
		t.Fatalf("take %v %v", imgs, err)
	}
	if fi, err := os.Stat(imgs[0].Path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file %v", err)
	}
	// A resend in the same session may name it again; another may not.
	if _, err := u.Take([]string{st.GetImageId()}, "phone", "sess1", "r1"); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Take([]string{st.GetImageId()}, "phone", "sess2", "r1"); err == nil {
		t.Fatal("image taken by a second session")
	}
	u.DropSession("sess1")
	if _, err := os.Stat(imgs[0].Path); !os.IsNotExist(err) {
		t.Fatal("session images kept")
	}
}

func TestUploadChecks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	u := newTestUploads(root)
	// Not what the hash says.
	data := []byte("\x89PNG\r\n\x1a\nnot really")
	beginUpload(t, u, data, "d")
	u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(append([]byte("x"), data[1:]...))}, "d")
	if _, err := u.Commit(tid, "d"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("hash: %v", err)
	}
	// Right hash, but it does not decode.
	beginUpload(t, u, data, "d")
	u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(data)}, "d")
	if _, err := u.Commit(tid, "d"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("decode: %v", err)
	}
	if _, err := u.Status(context.Background(), tid, "d"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal("failed transfer kept")
	}
	if _, err := u.Begin(&pb.BeginBlobWriteRequest{TransferId: tid, Target: imageTarget(pb.ImageFormat_IMAGE_FORMAT_PNG), TotalBytes: MaxUploadBytes + 1, Sha256: make([]byte, 32)}, "d"); connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "20 MiB") {
		t.Fatalf("expected InvalidArgument mentioning 20 MiB for >MaxUploadBytes image, got %v", err)
	}
	// Valid PNG whose pixel count (8000x8000 = 64 MP > 60 MP DefaultLimits.MaxPixels) triggers ErrTooLarge -> dimensions diagnostic.
	hugeDimPNG := testPNG(t, 8000, 8000, color.RGBA{9, 9, 9, 255})
	beginUpload(t, u, hugeDimPNG, "d")
	u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(hugeDimPNG)}, "d")
	if _, err := u.Commit(tid, "d"); connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "dimensions") {
		t.Fatalf("expected InvalidArgument mentioning dimensions for >60 MP image, got %v", err)
	}
	for _, req := range []*pb.BeginBlobWriteRequest{
		{TransferId: "short", Target: imageTarget(pb.ImageFormat_IMAGE_FORMAT_PNG), TotalBytes: 1, Sha256: make([]byte, 32)},
		{TransferId: tid, Target: imageTarget(pb.ImageFormat_IMAGE_FORMAT_UNSPECIFIED), TotalBytes: 1, Sha256: make([]byte, 32)},
		{TransferId: tid, Target: imageTarget(pb.ImageFormat_IMAGE_FORMAT_PNG), TotalBytes: MaxUploadBytes + 1, Sha256: make([]byte, 32)},
		{TransferId: tid, TotalBytes: 1, Sha256: make([]byte, 32)},
	} {
		if _, err := u.Begin(req, "d"); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("begin %v: %v", req, err)
		}
	}
	// Unfinished transfers go after an hour, unused images after a day.
	good := testPNG(t, 10, 10, color.RGBA{1, 2, 3, 255})
	beginUpload(t, u, good, "d")
	u.GC(time.Now().Add(2 * time.Hour))
	if _, err := u.Status(context.Background(), tid, "d"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal("stale transfer kept")
	}
	beginUpload(t, u, good, "d")
	u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(good)}, "d")
	st, _ := u.Commit(tid, "d")
	u.GC(time.Now().Add(23 * time.Hour))
	if err := u.Check([]string{st.GetImageId()}, "d"); err != nil {
		t.Fatalf("image dropped early: %v", err)
	}
	u.GC(time.Now().Add(25 * time.Hour))
	if err := u.Check([]string{st.GetImageId()}, "d"); err == nil {
		t.Fatal("unused image kept")
	}
	if entries, _ := os.ReadDir(filepath.Join(u.dir, "pending")); len(entries) != 0 {
		t.Fatalf("%d files left", len(entries))
	}
}

// completeUpload uploads a small PNG for device and returns its status.
func completeUpload(t *testing.T, u *Uploads, device string) *pb.BlobWriteStatus {
	t.Helper()
	data := testPNG(t, 20, 10, color.RGBA{9, 9, 9, 255})
	beginUpload(t, u, data, device)
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(data)}, device); err != nil {
		t.Fatal(err)
	}
	st, err := u.Commit(tid, device)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// G10: which session an image moved to is on disk before the move, and a
// move cut short by a crash is finished on start; if the ownership cannot
// be saved, nothing moves and the call fails.
func TestImageMovesAreRecoverable(t *testing.T) {
	root := t.TempDir()
	u := newTestUploads(root)
	st := completeUpload(t, u, "d")
	name := st.GetImageId() + ".png"

	os.Chmod(filepath.Join(u.dir, "partial"), 0o500)
	_, err := u.Take([]string{st.GetImageId()}, "d", "s1", "r1")
	os.Chmod(filepath.Join(u.dir, "partial"), 0o700)
	if err == nil {
		t.Skip("directory writable despite chmod")
	}
	if _, err := os.Stat(u.pending(name)); err != nil {
		t.Fatal("image moved although its owner was not saved")
	}

	// A crash after the ownership was saved, before the file moved.
	tr := u.findByImage(st.GetImageId())
	tr.Session = "s1"
	u.saveTransfer(tr)
	u.Reconcile()
	if _, err := os.Stat(filepath.Join(u.SessionDir("s1"), name)); err != nil {
		t.Fatalf("move not finished: %v", err)
	}
	if imgs, err := u.Take([]string{st.GetImageId()}, "d", "s1", "r1"); err != nil || len(imgs) != 1 {
		t.Fatalf("take after recovery: %v", err)
	}
}

func TestUploadExpiryWithoutGC(t *testing.T) {
	root := t.TempDir()
	u := newTestUploads(root)
	data := testPNG(t, 10, 10, color.RGBA{1, 2, 3, 255})
	beginUpload(t, u, data, "d")
	tr, err := u.loadTransfer(tid)
	if err != nil {
		t.Fatal(err)
	}
	tr.UpdatedMs = time.Now().Add(-PartialTTL).UnixMilli()
	if err := u.saveTransfer(tr); err != nil {
		t.Fatal(err)
	}
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(data)}, "d"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("expired transfer revived: %v", err)
	}
	st := completeUpload(t, u, "d")
	tr, err = u.loadTransfer(tid)
	if err != nil {
		t.Fatal(err)
	}
	tr.CompletedMs = time.Now().Add(-UnusedTTL).UnixMilli()
	if err := u.saveTransfer(tr); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Take([]string{st.GetImageId()}, "d", "s1", "r1"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("expired image accepted: %v", err)
	}
	if _, err := os.Stat(u.pending(st.GetImageId() + ".png")); !os.IsNotExist(err) {
		t.Fatalf("expired image bytes remain: %v", err)
	}
}

func TestUsedUploadsSurviveGCAndExitedCleanupRetries(t *testing.T) {
	root := t.TempDir()
	u := newTestUploads(root)
	st := completeUpload(t, u, "d")
	imgs, err := u.Take([]string{st.GetImageId()}, "d", "s1", "r1")
	if err != nil {
		t.Fatal(err)
	}
	dir := u.sessionStateDir("s1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	m := &exitedMeta{ID: "s1"}
	if err := m.save(dir); err != nil {
		t.Fatal(err)
	}
	u.GC(time.Now().Add(48 * time.Hour))
	if _, err := u.Take([]string{st.GetImageId()}, "d", "s1", "r1"); err != nil {
		t.Fatalf("used image ownership expired: %v", err)
	}
	if _, err := u.Take([]string{st.GetImageId()}, "other", "s1", "r1"); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("used ownership lost: %v", err)
	}
	// Simulate a crash after saving Exited, before deleting uploads.
	m.Exited = true
	if err := m.save(dir); err != nil {
		t.Fatal(err)
	}
	u = newTestUploads(root)
	u.GC(time.Now())
	for _, path := range []string{imgs[0].Path, u.partial(tid) + ".json"} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("exited upload remains: %s: %v", path, err)
		}
	}
}

func TestUploadGCSweepsOrphans(t *testing.T) {
	root := t.TempDir()
	u := newTestUploads(root)
	st := completeUpload(t, u, "d")
	stale := time.Now().Add(-25 * time.Hour)
	orphans := []string{u.pending("orphan.png"), u.pending("orphan.png.tmp"), u.partial("orphan.part"), u.partial("orphan.json.tmp"), u.partial("broken.json")}
	for _, path := range orphans {
		if err := os.WriteFile(path, []byte("broken"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, stale, stale); err != nil {
			t.Fatal(err)
		}
	}
	fresh := u.pending("fresh.png")
	if err := os.WriteFile(fresh, []byte("fresh"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A crash after saving complete can leave the original partial copy.
	if err := os.WriteFile(u.partial(tid)+".part", []byte("redundant"), 0o600); err != nil {
		t.Fatal(err)
	}
	u.GC(time.Now())
	for _, path := range append(orphans, u.partial(tid)+".part") {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("orphan remains: %s: %v", path, err)
		}
	}
	for _, path := range []string{fresh, u.pending(st.GetImageId() + ".png")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("fresh or referenced file removed: %v", err)
		}
	}
}

func TestCompleteSaveFailureLeavesNoOrphan(t *testing.T) {
	root := t.TempDir()
	u := newTestUploads(root)
	data := testPNG(t, 10, 10, color.RGBA{1, 2, 3, 255})
	beginUpload(t, u, data, "d")
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(data)}, "d"); err != nil {
		t.Fatal(err)
	}
	// Force the atomic record write to fail after the image write succeeds.
	partialDir := filepath.Join(u.dir, "partial")
	if err := os.Chmod(partialDir, 0o500); err != nil {
		t.Fatal(err)
	}
	_, err := u.Commit(tid, "d")
	if chmodErr := os.Chmod(partialDir, 0o700); chmodErr != nil {
		t.Fatal(chmodErr)
	}
	if err == nil {
		t.Skip("directory writable despite chmod")
	}
	entries, err := os.ReadDir(filepath.Join(u.dir, "pending"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("untracked image left: %v %v", entries, err)
	}
	if _, err := u.Commit(tid, "d"); err != nil {
		t.Fatalf("cannot retry complete: %v", err)
	}
}

func TestUploadCreatesMissingFoldersAndRetriesDoNotExtendExpiry(t *testing.T) {
	home := filepath.Join(t.TempDir(), "missing", "home")
	root := home
	u := newTestUploads(root)
	u.Reconcile()
	u.GC(time.Now()) // first run: none of the folders exists yet
	data := testPNG(t, 10, 10, color.RGBA{1, 2, 3, 255})
	beginUpload(t, u, data, "d")
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(data)}, "d"); err != nil {
		t.Fatal(err)
	}
	tr, err := u.loadTransfer(tid)
	if err != nil {
		t.Fatal(err)
	}
	tr.UpdatedMs = time.Now().Add(-30 * time.Minute).UnixMilli()
	if err := u.saveTransfer(tr); err != nil {
		t.Fatal(err)
	}
	st, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(data)}, "d")
	if err != nil || st.ExpiresMs != tr.expiresMs() {
		t.Fatalf("duplicate extended expiry: %v %v", st, err)
	}
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE}, "d"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("empty chunk accepted: %v", err)
	}
	st, err = u.Commit(tid, "d")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Take([]string{st.GetImageId()}, "d", "s1", "r1"); err != nil {
		t.Fatal(err)
	}
}

func TestUploadQuotaReservesIncomingBytesAndRecovers(t *testing.T) {
	root := t.TempDir()
	u := New(root, &fakeSessions{quota: 1 << 20})
	req := &pb.BeginBlobWriteRequest{TransferId: tid, Target: imageTarget(pb.ImageFormat_IMAGE_FORMAT_PNG), TotalBytes: 768 << 10, Sha256: make([]byte, 32)}
	if _, err := u.Begin(req, "d"); err != nil {
		t.Fatal(err)
	}
	// Nothing has arrived yet, but its declared bytes are reserved.
	req.TransferId = "1123456789abcdef0123456789abcdef"
	if _, err := u.Begin(req, "d"); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("unbounded reservation: %v", err)
	}
	if err := u.Abort(tid, "d"); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Begin(req, "d"); err != nil {
		t.Fatalf("abort did not free quota: %v", err)
	}
	if err := u.Abort(req.TransferId, "d"); err != nil {
		t.Fatal(err)
	}
	// Session originals without a transfer record still count.
	sdir := u.SessionDir("orphan")
	if err := os.MkdirAll(sdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sdir, "image.png"), make([]byte, 768<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Begin(req, "d"); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("orphan original ignored: %v", err)
	}
	u.DropSession("orphan")
	if _, err := u.Begin(req, "d"); err != nil {
		t.Fatalf("session cleanup did not free quota: %v", err)
	}
}

func TestExitedUploadRecordCleanedWithoutImageFolder(t *testing.T) {
	root := t.TempDir()
	u := newTestUploads(root)
	st := completeUpload(t, u, "d")
	if _, err := u.Take([]string{st.GetImageId()}, "d", "s1", "r1"); err != nil {
		t.Fatal(err)
	}
	dir := u.sessionStateDir("s1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := (&exitedMeta{ID: "s1", Exited: true}).save(dir); err != nil {
		t.Fatal(err)
	}
	// Crash after the folder is gone but before the transfer record unlink.
	if err := os.RemoveAll(u.SessionDir("s1")); err != nil {
		t.Fatal(err)
	}
	u.GC(time.Now())
	if _, err := u.Status(context.Background(), tid, "d"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("exited record left: %v", err)
	}
}

type inspectedEntry struct {
	os.DirEntry
	inspect func() (fs.FileInfo, error)
}

func (e inspectedEntry) Info() (fs.FileInfo, error) { return e.inspect() }

func TestStorageSnapshotToleratesConcurrentRemoval(t *testing.T) {
	for _, cache := range []bool{false, true} {
		for _, disappears := range []bool{true, false} {
			name := map[bool]string{false: "upload", true: "cache"}[cache] + "/" + map[bool]string{true: "removed", false: "io-error"}[disappears]
			t.Run(name, func(t *testing.T) {
				root := t.TempDir()
				u := newTestUploads(root)
				path := filepath.Join(u.Dir(), "partial", "gone.part")
				if cache {
					path = filepath.Join(root, "sessions", "synthetic", "images", "gone.display")
				}
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("bytes"), 0600); err != nil {
					t.Fatal(err)
				}
				wantErr := errors.New("synthetic metadata I/O error")
				var inspected atomic.Bool
				wrap := func(e os.DirEntry) os.DirEntry {
					return inspectedEntry{e, func() (fs.FileInfo, error) {
						inspected.Store(true)
						if !disappears {
							return nil, wantErr
						}
						if err := os.Remove(path); err != nil {
							return nil, err
						}
						return e.Info()
					}}
				}
				readDir := func(dir string) ([]os.DirEntry, error) {
					es, err := os.ReadDir(dir)
					if cache && dir == filepath.Dir(path) {
						for i, e := range es {
							if e.Name() == filepath.Base(path) {
								es[i] = wrap(e)
							}
						}
					}
					return es, err
				}
				walkDir := func(walkRoot string, visit fs.WalkDirFunc) error {
					return filepath.WalkDir(walkRoot, func(p string, e fs.DirEntry, err error) error {
						if !cache && p == path && err == nil {
							e = wrap(e)
						}
						return visit(p, e, err)
					})
				}
				_, err := u.usageSnapshotUsing(context.Background(), readDir, walkDir)
				if !inspected.Load() {
					t.Fatal("metadata inspection was not exercised")
				}
				if disappears && err != nil {
					t.Fatalf("concurrent removal failed snapshot: %v", err)
				}
				if !disappears && !errors.Is(err, wantErr) {
					t.Fatalf("metadata error lost: %v", err)
				}
			})
		}
	}
}

func TestImageStorageQuotaEvictsOldestUnprotected(t *testing.T) {
	parallelStorageTest(t)
	root := t.TempDir()
	fake := &fakeSessions{quota: MaxUploadStorage}
	u := New(root, fake)
	var images [][]QueuedImage
	for _, session := range []string{"idle-old", "idle-new", "running", "queued", "unconfirmed"} {
		id := storageUpload(t, u)
		imgs, err := u.Take([]string{id}, "phone", session, "r")
		if err != nil {
			t.Fatal(err)
		}
		if err := u.Expose(imgs); err != nil {
			t.Fatal(err)
		}
		if session != "unconfirmed" {
			u.Embedded(id)
		}
		if session != "queued" {
			u.ReleaseRefs(imgs, session, "r")
		}
		tr := u.findByImage(id)
		tr.AccessMs = time.Now().Add(-time.Hour).UnixMilli() + int64(len(images))
		if err := u.saveTransfer(tr); err != nil {
			t.Fatal(err)
		}
		images = append(images, imgs)
	}
	pins := map[string]bool{"running": true}
	usage, err := u.Usage(false, pins)
	if err != nil {
		t.Fatal(err)
	}
	if usage.ReclaimableBytes == 0 || usage.ProtectedBytes == 0 {
		t.Fatalf("wrong classification: %v", usage)
	}
	fake.quota = usage.UploadBytes
	u.mu.Lock()
	err = u.makeRoom(1, pins, fake.quota, u.resolveSyncDir())
	u.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(images[0][0].Path); !os.IsNotExist(err) {
		t.Fatal("oldest was not evicted", err)
	}
	for _, i := range []int{1, 2, 3, 4} {
		if _, err := os.Stat(images[i][0].Path); err != nil {
			t.Fatalf("image %d evicted too soon: %v", i, err)
		}
	}
	fake.quota = 1
	u.mu.Lock()
	err = u.makeRoom(1, pins, fake.quota, u.resolveSyncDir())
	u.mu.Unlock()
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatal("protected bytes should refuse upload", err)
	}
	for _, i := range []int{2, 3, 4} {
		if _, err := os.Stat(images[i][0].Path); err != nil {
			t.Fatalf("protected image %d evicted: %v", i, err)
		}
	}
}

func TestUploadsIndexServesUpdateBusyAndTrimCacheFastPath(t *testing.T) {
	parallelStorageTest(t)
	root := t.TempDir()
	u := newTestUploads(root)

	if u.UpdateBusy() {
		t.Fatal("empty uploads reported UpdateBusy=true")
	}
	if !u.indexed {
		t.Fatal("UpdateBusy did not hydrate transfer index")
	}

	// Create and commit an image; UpdateBusy becomes true while unused.
	st := completeUpload(t, u, "d")
	if !u.UpdateBusy() {
		t.Fatal("unused completed upload did not report UpdateBusy=true")
	}
	u.mu.Lock()
	if tr := u.byImage(st.GetImageId(), u.resolveSyncDir()); tr == nil || tr.ImageID != st.GetImageId() {
		u.mu.Unlock()
		t.Fatalf("byImage via index failed: %+v", tr)
	}
	u.mu.Unlock()

	// Taking into a session marks it used; UpdateBusy becomes false.
	if _, err := u.Take([]string{st.GetImageId()}, "d", "s1", "r1"); err != nil {
		t.Fatal(err)
	}
	if u.UpdateBusy() {
		t.Fatal("used upload still reported UpdateBusy=true")
	}

	// Restarting with a fresh Uploads hydrates the index from disk cleanly.
	restarted := newTestUploads(root)
	if restarted.UpdateBusy() {
		t.Fatal("restarted Uploads reported UpdateBusy=true for used image")
	}
	restarted.mu.Lock()
	if tr := restarted.byImage(st.GetImageId(), restarted.resolveSyncDir()); tr == nil || tr.Session != "s1" {
		restarted.mu.Unlock()
		t.Fatalf("restarted byImage failed: %+v", tr)
	}
	restarted.mu.Unlock()

	// TrimImageCache fast path: once hydrated under quota, approxCacheBytes tracks
	// newly written blobs and skips cross-session walks when still under quota.
	if n, err := u.TrimImageCache(DefaultImageCacheQuota); err != nil || n != 0 {
		t.Fatalf("initial TrimImageCache = (%d, %v), want (0, nil)", n, err)
	}
	if !u.cacheBytesKnown.Load() {
		t.Fatal("TrimImageCache did not mark cacheBytesKnown")
	}
	sessionDir := filepath.Join(root, "sessions", "s1")
	imgStore := u.OpenImageStore(sessionDir)
	imgStore.OnCacheBytes(4096)
	if got := u.approxCacheBytes.Load(); got != 4096 {
		t.Fatalf("approxCacheBytes = %d, want 4096", got)
	}
	// Because approxCacheBytes (4096) <= DefaultImageCacheQuota, TrimImageCache
	// hits the O(1) fast path and returns approxCacheBytes without walking sessionsDir.
	if n, err := u.TrimImageCache(DefaultImageCacheQuota); err != nil || n != 4096 {
		t.Fatalf("fast-path TrimImageCache = (%d, %v), want (4096, nil)", n, err)
	}
	// Dropping limit below approx triggers a real scan and resyncs exact bytes (0 on disk).
	if n, err := u.TrimImageCache(1024); err != nil || n != 0 {
		t.Fatalf("over-budget TrimImageCache = (%d, %v), want (0, nil)", n, err)
	}
	if got := u.approxCacheBytes.Load(); got != 0 {
		t.Fatalf("approxCacheBytes after real scan = %d, want 0", got)
	}
}
