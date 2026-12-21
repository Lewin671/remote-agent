package daemon

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestFilePasteAlwaysHasTextPrefix(t *testing.T) {
	t.Parallel()
	f := queuedFile{ID: strings.Repeat("a", 32), Name: "x.png", Path: "/uploads/s/files/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/x.png"}
	for _, kind := range []pb.Agent{pb.Agent_AGENT_CODEX, pb.Agent_AGENT_CLAUDE} {
		want := "File: " + f.Path
		if kind == pb.Agent_AGENT_CLAUDE {
			want = `File: @"` + f.Path + `" (file)`
		}
		for _, text := range []string{"", "user text"} {
			got := composeFiles(text, []queuedFile{f}, kind)
			expected := want
			if text != "" {
				expected = text + "\n\n" + want
			}
			if got != expected {
				t.Fatalf("composition %q != %q", got, expected)
			}
			in := input{Text: text, Files: []queuedFile{f}, Composed: got}
			if !in.matches(got) || in.matches("[Image #1]") {
				t.Fatal("file text confirmation changed")
			}
			in.Images = []queuedImage{{ID: "image", Path: "/image.png"}}
			in.Indexes = []int32{2}
			if !in.matches("[Image #2]" + got) {
				t.Fatal("mixed no-text confirmation changed")
			}
			if titleFrom(fileMessageText(&pb.UserMessage{Text: got, Files: sentFiles([]queuedFile{f})})) != titleFrom(text) {
				t.Fatal("file label leaked into title")
			}
		}
	}
}
func TestSafeFileNamePreservesCombiningMarks(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"नमस्ते.txt", "สวัสดี.log", "عَرَبِيّ.csv"} {
		if got := safeFileName(name); got != name {
			t.Errorf("%q became %q", name, got)
		}
	}
}
func TestFailedReuseDoesNotReturnAcceptedFileToPending(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Config{})
	u := h.d.uploads
	id := uploadFile(t, u, "old.txt", []byte("read later"))
	old, err := u.TakeUploads(nil, []string{id}, "phone", h.s.meta.ID, "accepted")
	if err != nil {
		t.Fatal(err)
	}
	u.ReleaseFiles(old.Files, h.s.meta.ID, "accepted")
	if err := os.Mkdir(filepath.Join(h.dir, "queue.json"), 0700); err != nil {
		t.Fatal(err)
	}
	_, err = h.s.enqueueInput("reuse", "rejected", nil, nil, originLocal, pb.SendMode_SEND_MODE_QUEUE, nil, func(request string) (messageUploads, error) {
		return u.TakeUploads(nil, []string{id}, "phone", h.s.meta.ID, request)
	})
	if err == nil {
		t.Fatal("queue save unexpectedly worked")
	}
	tr := findTransferByFile(u, id)
	if tr == nil || tr.Session != h.s.meta.ID || tr.Refs["rejected"] {
		t.Fatalf("accepted file moved/retained ref: %+v", tr)
	}
	if _, err := os.Stat(old.Files[0].Path); err != nil {
		t.Fatal("accepted path gone", err)
	}
	if err := os.MkdirAll(h.d.sessionDir(h.s.meta.ID), 0700); err != nil {
		t.Fatal(err)
	}
	if err := h.s.meta.save(h.d.sessionDir(h.s.meta.ID)); err != nil {
		t.Fatal(err)
	}
	u.GC(time.Now().Add(48 * time.Hour))
	if _, err := os.Stat(old.Files[0].Path); err != nil {
		t.Fatal("GC removed accepted file", err)
	}
}
func TestTakeRollbackRemovesRefsFromPreviouslyOwnedTransfers(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	u := newUploads(root)
	a := uploadFile(t, u, "old.txt", []byte("old"))
	b := uploadFile(t, u, "new.txt", []byte("new"))
	if _, err := u.TakeUploads(nil, []string{a}, "phone", "s", "accepted"); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("destination fsync failure")
	u.SyncDir = func(dir string) error {
		if filepath.Base(dir) == b {
			return failure
		}
		return syncDir(dir)
	}
	if _, err := u.TakeUploads(nil, []string{a, b}, "phone", "s", "rejected"); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if tr := findTransferByFile(u, a); tr.Refs["rejected"] || !tr.Refs["accepted"] || tr.Session != "s" {
		t.Fatalf("old references changed: %+v", tr)
	}
	// The same injected fsync error also blocks the reverse move's pending
	// directory. Keep its owner+direction until both entries can be synced.
	if tr := findTransferByFile(u, b); tr.Session != "s" || !tr.Returning || len(tr.Refs) != 0 {
		t.Fatalf("new claim lost recoverable return: %+v", tr)
	}
	u.SyncDir = nil
	u.Reconcile()
	if tr := findTransferByFile(u, b); tr.Session != "" || tr.Returning || len(tr.Refs) != 0 {
		t.Fatalf("new claim left behind after recovery: %+v", tr)
	}
}
func TestFileCompletionSyncsDirectoryAncestryAndKeepsPartialOnSyncFailure(t *testing.T) {
	t.Parallel()
	for _, failAt := range []string{"", "pending", "uploads"} {
		t.Run(failAt, func(t *testing.T) {
			root := t.TempDir()
			u := newUploads(root)
			data := []byte("durable")
			sum := sha256.Sum256(data)
			_, err := u.Begin(&pb.BeginBlobWriteRequest{TransferId: tid, Target: fileTarget("durable.bin"), TotalBytes: int64(len(data)), Sha256: sum[:]}, "phone")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE, Data: padBlobChunk(data)}, "phone"); err != nil {
				t.Fatal(err)
			}
			var synced []string
			failure := errors.New("fsync failed")
			u.SyncDir = func(dir string) error {
				synced = append(synced, dir)
				if filepath.Base(dir) == failAt {
					return failure
				}
				return syncDir(dir)
			}
			st, err := u.Commit(tid, "phone")
			if failAt != "" {
				if !errors.Is(err, failure) {
					t.Fatal(err)
				}
				if _, err := os.Stat(u.PartialPath(tid) + ".part"); err != nil {
					t.Fatal("original removed before durable completion", err)
				}
				tr, err := loadTransferRecord(u, tid)
				if err != nil || tr.FileID != "" {
					t.Fatalf("completion committed: %v %v", tr, err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				for _, dir := range []string{filepath.Join(u.Dir(), "pending", st.GetFileId()), filepath.Join(u.Dir(), "pending"), u.Dir(), filepath.Dir(u.Dir())} {
					if !slices.Contains(synced, dir) {
						t.Fatal("directory not synced", dir)
					}
				}
			}
		})
	}
}
func TestFileMoveSyncFailureRollsBackBeforeAcceptance(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	u := newUploads(root)
	id := uploadFile(t, u, "a.bin", []byte("a"))
	count := 0
	failure := errors.New("new file entry not durable")
	u.SyncDir = func(dir string) error {
		if filepath.Base(dir) == id && strings.Contains(dir, "/s/files/") {
			count++
			if count == 2 {
				return failure
			}
		}
		return syncDir(dir)
	}
	if _, err := u.TakeUploads(nil, []string{id}, "phone", "s", "r"); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	tr := findTransferByFile(u, id)
	if tr.Session != "" || tr.Refs["r"] {
		t.Fatalf("failed move accepted: %+v", tr)
	}
	if _, err := os.Stat(u.PendingPath(tr.RelativeName())); err != nil {
		t.Fatal("rollback lost bytes", err)
	}
}
func TestFileHashDoesNotHoldUploadsLockAndCannotCompleteReplacedPartial(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	u := newUploads(root)
	data := []byte("same")
	sum := sha256.Sum256(data)
	req := &pb.BeginBlobWriteRequest{TransferId: tid, Target: fileTarget("a.bin"), TotalBytes: 4, Sha256: sum[:]}
	_, err := u.Begin(req, "phone")
	if err != nil {
		t.Fatal(err)
	}
	_, err = u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE, Data: padBlobChunk(data)}, "phone")
	if err != nil {
		t.Fatal(err)
	}
	hashing := make(chan struct{})
	resume := make(chan struct{})
	u.HashFile = func(w io.Writer, r io.Reader) (int64, error) { close(hashing); <-resume; return io.Copy(w, r) }
	done := make(chan error, 1)
	go func() { _, err := u.Commit(tid, "phone"); done <- err }()
	<-hashing
	otherDone := make(chan error, 1)
	go func() {
		if err := u.Abort(tid, "phone"); err != nil {
			otherDone <- err
			return
		}
		_, err := u.Begin(req, "phone")
		otherDone <- err
	}()
	select {
	case err := <-otherDone:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(2 * time.Second):
		close(resume)
		<-done
		t.Fatal("file hashing blocked other upload operations")
	}
	close(resume)
	if err := <-done; connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("stale hash completion: %v", err)
	}
	st, err := u.Status(context.Background(), tid, "phone")
	if err != nil || st.PersistedBytes != 0 || st.GetFileId() != "" {
		t.Fatalf("replacement changed: %v %v", st, err)
	}
}
func TestRemoveAndReleaseCleanNestedEmptyFileDirectories(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	u := newUploads(root)
	id := uploadFile(t, u, "a.bin", []byte("a"))
	tr := findTransferByFile(u, id)
	if err := u.Abort(tr.ID, "phone"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(u.PendingPath(id)); !os.IsNotExist(err) {
		t.Fatal("empty pending ID directory remains")
	}
	id = uploadFile(t, u, "a.bin", []byte("a"))
	if _, err := u.TakeUploads(nil, []string{id}, "phone", "s", "r"); err != nil {
		t.Fatal(err)
	}
	u.Release("s")
	if _, err := os.Stat(u.SessionDir("s")); !os.IsNotExist(err) {
		t.Fatal("empty session directory remains", err)
	}
	if _, err := os.Stat(u.PendingPath(findTransferByFile(u, id).RelativeName())); err != nil {
		t.Fatal("release lost file", err)
	}
}
func TestRestoreHeldRefsMatchesRuntimeForFilesAndImages(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Config{})
	u := h.d.uploads
	imageID := storageUpload(t, u)
	fileID := uploadFile(t, u, "a.bin", []byte("a"))
	all, err := u.TakeUploads([]string{imageID}, []string{fileID}, "phone", h.s.meta.ID, "held")
	if err != nil {
		t.Fatal(err)
	}
	if err := u.Expose(all.Images); err != nil {
		t.Fatal(err)
	}
	in := input{RequestID: "held", Images: all.Images, Files: all.Files}
	h.s.queue.Queue = []input{in}
	h.s.hold(in)
	if tr := findTransferByFile(u, fileID); !tr.Refs["held"] {
		t.Fatal("runtime dropped held file ref")
	}
	records, err := u.ReferenceRecords()
	if err != nil {
		t.Fatal(err)
	}
	restoreUploadRefsOn(h.d.uploads, h.s, records[h.s.meta.ID])
	if tr := findTransferByImage(u, imageID); len(tr.Refs) != 0 {
		t.Fatal("restored held image ref differs from runtime", tr.Refs)
	}
	if tr := findTransferByFile(u, fileID); !tr.Refs["held"] {
		t.Fatal("held file ref lost")
	}
	if !h.s.dropHeld("held", pb.InputStatus_INPUT_STATUS_CANCELED, "", originLocal) {
		t.Fatal("held cancellation failed")
	}
	if tr := findTransferByFile(u, fileID); len(tr.Refs) != 0 {
		t.Fatal("settled held reference remains")
	}
}

func TestImageAndFileOnlyQueueSeparatesFileLinesFromPlaceholder(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Config{})
	files := []queuedFile{{ID: strings.Repeat("f", 32), Name: "x.png", Path: "/uploads/s/files/ffffffffffffffffffffffffffffffff/x.png"}}
	images := []queuedImage{{ID: "image", Path: "/image.png"}}
	if _, err := h.s.enqueueInput("", "r", images, files, originLocal, pb.SendMode_SEND_MODE_STEER, nil, nil); err != nil {
		t.Fatal(err)
	}
	in := h.s.queue.Queue[0]
	if in.Composed != "\n\nFile: "+files[0].Path {
		t.Fatalf("no image/file separator: %q", in.Composed)
	}
	in.Indexes = []int32{1}
	recorded := "[Image #1]" + in.Composed
	if !in.matches(recorded) {
		t.Fatal("separated mixed message not confirmed")
	}
	u := newUploads("/")
	if got := u.RecognizeFiles("s", recorded); len(got) != 1 || got[0].FileId != files[0].ID {
		t.Fatal("file not recognized after image", got)
	}
}
func TestUntakeReusedUnexposedImageKeepsAcceptedPath(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	u := newUploads(root)
	id := storageUpload(t, u)
	first, err := u.Take([]string{id}, "phone", "s", "first")
	if err != nil {
		t.Fatal(err)
	}
	tr := findTransferByImage(u, id)
	tr.Refs = nil
	saveTransferRecord(u, tr)
	second, err := u.Take([]string{id}, "phone", "s", "second")
	if err != nil {
		t.Fatal(err)
	}
	u.Untake(second, "s", "second")
	if _, err := os.Stat(first[0].Path); err != nil {
		t.Fatal("failed reuse moved an accepted image", err)
	}
	if tr := findTransferByImage(u, id); tr.Session != "s" || tr.Refs["second"] {
		t.Fatal("image acceptance changed", tr)
	}
}

func TestFileCompletionRecordSyncFailureKeepsBothDurableCopies(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	u := newUploads(root)
	data := []byte("durable")
	sum := sha256.Sum256(data)
	_, err := u.Begin(&pb.BeginBlobWriteRequest{TransferId: tid, Target: fileTarget("a.bin"), TotalBytes: int64(len(data)), Sha256: sum[:]}, "phone")
	if err != nil {
		t.Fatal(err)
	}
	_, err = u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE, Data: padBlobChunk(data)}, "phone")
	if err != nil {
		t.Fatal(err)
	}
	u.SyncDir = func(dir string) error {
		if filepath.Base(dir) == "partial" {
			return errors.New("metadata fsync failure")
		}
		return syncDir(dir)
	}
	if _, err = u.Commit(tid, "phone"); !fileReplaced(err) {
		t.Fatalf("completion did not report uncertain metadata durability: %v", err)
	}
	tr, err := loadTransferRecord(u, tid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(u.PendingPath(tr.RelativeName())); err != nil {
		t.Fatal("committed record lost destination", err)
	}
	if _, err := os.Stat(u.PartialPath(tid) + ".part"); err != nil {
		t.Fatal("partial removed before metadata sync", err)
	}
	u.SyncDir = nil
	st, err := u.Commit(tid, "phone")
	if err != nil || st.GetFileId() != tr.FileID {
		t.Fatalf("durable completion retry: %v %v", st, err)
	}
	if _, err := os.Stat(u.PartialPath(tid) + ".part"); !os.IsNotExist(err) {
		t.Fatal("successful retry left partial")
	}
}

func TestFailedReplayAfterDedupWindowKeepsAcceptedFile(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Config{})
	u := h.d.uploads
	id := uploadFile(t, u, "accepted.txt", []byte("keep"))
	first, err := u.TakeUploads(nil, []string{id}, "phone", h.s.meta.ID, "replayed")
	if err != nil {
		t.Fatal(err)
	}
	u.ReleaseFiles(first.Files, h.s.meta.ID, "replayed")
	// The old ID fell out of the bounded queue dedup history. Even an identical
	// request ID cannot turn a reused file into this call's new claim.
	h.s.queue.Seen = nil
	if err := os.Mkdir(filepath.Join(h.dir, "queue.json"), 0700); err != nil {
		t.Fatal(err)
	}
	_, err = h.s.enqueueInput("retry", "replayed", nil, nil, originLocal, pb.SendMode_SEND_MODE_QUEUE, nil, func(request string) (messageUploads, error) {
		return u.TakeUploads(nil, []string{id}, "phone", h.s.meta.ID, request)
	})
	if err == nil {
		t.Fatal("queue failure not injected")
	}
	if tr := findTransferByFile(u, id); tr.Session != h.s.meta.ID {
		t.Fatal("same-ID reuse detached accepted file")
	}
	if _, err := os.Stat(first.Files[0].Path); err != nil {
		t.Fatal("same-ID reuse lost file", err)
	}
}
