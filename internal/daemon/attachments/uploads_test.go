package attachments

import (
	"bytes"
	"context"
	"crypto/sha256"
	"image/color"
	"os"
	"path/filepath"
	"strings"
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
	tr := u.ByImage(st.GetImageId())
	tr.Session = "s1"
	u.SaveTransfer(tr)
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
	tr, err := u.LoadTransfer(tid)
	if err != nil {
		t.Fatal(err)
	}
	tr.UpdatedMs = time.Now().Add(-PartialTTL).UnixMilli()
	if err := u.SaveTransfer(tr); err != nil {
		t.Fatal(err)
	}
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(data)}, "d"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("expired transfer revived: %v", err)
	}
	st := completeUpload(t, u, "d")
	tr, err = u.LoadTransfer(tid)
	if err != nil {
		t.Fatal(err)
	}
	tr.CompletedMs = time.Now().Add(-UnusedTTL).UnixMilli()
	if err := u.SaveTransfer(tr); err != nil {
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
	tr, err := u.LoadTransfer(tid)
	if err != nil {
		t.Fatal(err)
	}
	tr.UpdatedMs = time.Now().Add(-30 * time.Minute).UnixMilli()
	if err := u.SaveTransfer(tr); err != nil {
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
	u := newTestUploads(root)
	u.Quota = 1 << 20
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
