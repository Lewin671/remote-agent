package daemon

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// Every operation uses real temporary files. Fail before each I/O boundary,
// or panic immediately after it to simulate losing the caller/undo on a crash.
// Restart/GC then uses a fresh uploads instance, with no in-memory intent.
// Build each pre-operation state once per artifact kind; each operation and
// fault cell gets its own copy, retaining real I/O and fsync at every boundary.
func TestUploadTransitionFaultMatrix(t *testing.T) {
	t.Parallel()
	move := []string{"move-intent", "move-directory", "move-rename", "move-destination", "move-source"}
	returning := append(append([]string{}, move...), "move-clear")
	deletion := []string{"delete-intent", "delete-bytes", "delete-directory", "delete-part", "delete-source", "delete-record", "delete-index"}
	cases := []struct {
		name  string
		steps []string
	}{
		{"begin", []string{"begin-directory", "begin-create", "begin-bytes", "begin-record"}},
		{"chunk", []string{"chunk-write", "chunk-bytes", "chunk-record"}},
		{"complete", []string{"complete-directory", "complete-bytes", "complete-destination", "complete-record", "complete-unlink", "complete-source"}},
		{"take", append(append([]string{}, move...), "claim-reference")},
		{"untake", returning}, {"release", returning}, {"returning", returning}, {"reconcile", move},
		{"abort", deletion}, {"expiry", deletion}, {"exit", deletion},
		{"cancel", deletion}, {"lru", deletion},
	}
	for _, image := range []bool{false, true} {
		kind := "file"
		if image {
			kind = "image"
		}
		data := []byte("exact original file bytes")
		if image {
			data = testPNG(t, 3, 2, color.RGBA{1, 2, 3, 255})
		}
		sum := sha256.Sum256(data)
		req := &pb.BeginBlobWriteRequest{TransferId: tid, TotalBytes: int64(len(data)), Sha256: sum[:]}
		chunkKind := pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE
		if image {
			req.Target = imageTarget(pb.ImageFormat_IMAGE_FORMAT_PNG)
			chunkKind = pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE
		} else {
			req.Target = fileTarget("matrix.bin")
		}
		begin := func(t *testing.T, u *uploads) {
			if _, err := u.Begin(req, "phone"); err != nil {
				t.Fatal(err)
			}
		}
		chunk := func(t *testing.T, u *uploads) {
			if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: chunkKind, Data: padBlobChunk(data)}, "phone"); err != nil {
				t.Fatal(err)
			}
		}
		u := newUploads(t.TempDir())
		roots := map[string]string{"begin": t.TempDir()}
		begin(t, u)
		roots["chunk"] = copyUploadState(t, u.Root())
		chunk(t, u)
		roots["complete"] = copyUploadState(t, u.Root())
		st, err := u.Commit(tid, "phone")
		if err != nil {
			t.Fatal(err)
		}
		var ims, files []string
		if image {
			ims = []string{st.GetImageId()}
		} else {
			files = []string{st.GetFileId()}
		}
		roots["pending"] = copyUploadState(t, u.Root())
		taken, err := u.TakeUploads(ims, files, "phone", "s", "r")
		if err != nil {
			t.Fatal(err)
		}
		roots["claimed"] = u.Root()
		for _, tc := range cases {
			if !image && (tc.name == "cancel" || tc.name == "lru") {
				continue
			}
			claimed := tc.name == "untake" || tc.name == "release" || tc.name == "returning" || tc.name == "exit" || tc.name == "cancel" || tc.name == "lru"
			source := roots[tc.name]
			if source == "" {
				source = roots["pending"]
			}
			if claimed {
				source = roots["claimed"]
			}
			root := copyUploadState(t, source)
			u := newUploads(root)
			if claimed || tc.name == "take" || tc.name == "reconcile" {
				dir := filepath.Join(u.Root(), "sessions", "s")
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				m := meta{ID: "s", Exited: tc.name == "exit", Starting: tc.name == "release"}
				if err := m.save(dir); err != nil {
					t.Fatal(err)
				}
				tr, _ := loadTransferRecord(u, tid)
				// Preserve image bytes independently of queue restoration in the move
				// matrix; cancellation/GC of unexposed images is exercised below.
				tr.Exposed = true
				if tc.name == "lru" {
					tr.Refs = nil
					tr.Embedded = true
					tr.AccessMs = time.Now().Add(-time.Hour).UnixMilli()
				}
				if tc.name == "untake" || tc.name == "cancel" {
					tr.Exposed = false
				}
				if tc.name == "returning" {
					tr.Returning = true
					tr.Refs = nil
				}
				if tc.name == "reconcile" {
					tr.Session = "s"
				}
				if err := saveTransferRecord(u, tr); err != nil {
					t.Fatal(err)
				}
			}
			for _, stage := range tc.steps {
				for _, crash := range []bool{false, true} {
					for _, gc := range []bool{false, true} {
						mode := "io"
						if crash {
							mode = "crash"
						}
						recovery := "restart"
						if gc {
							recovery = "gc"
						}
						t.Run(strings.Join([]string{kind, tc.name, stage, mode, recovery}, "/"), func(t *testing.T) {
							parallelStorageTest(t)
							u := newUploads(copyUploadState(t, root))
							hit := false
							injected := errors.New("injected upload I/O error")
							crashToken := new(int)
							u.BeforeUploadStep = func(s string) error {
								if s == stage && !crash {
									hit = true
									return injected
								}
								return nil
							}
							dstSynced, srcSynced, recordSynced := false, false, false
							u.AfterUploadStep = func(s string) {
								switch s {
								case "move-intent":
									dstSynced, srcSynced = false, false
								case "move-rename":
									tr, err := loadTransferRecord(u, tid)
									if err != nil || tr.Session != "s" {
										t.Fatal("rename before durable owner", err)
									}
								case "move-destination":
									dstSynced = true
								case "move-source":
									srcSynced = true
								case "move-clear":
									if !dstSynced || !srcSynced {
										t.Fatal("owner cleared before both directory syncs")
									}
								case "complete-record":
									recordSynced = true
								case "complete-unlink":
									if !recordSynced {
										t.Fatal("original removed before completion committed")
									}
								}
								if s == stage && crash {
									hit = true
									panic(crashToken)
								}
							}
							func() {
								defer func() {
									if p := recover(); p != nil && p != crashToken {
										panic(p)
									}
								}()
								switch tc.name {
								case "begin":
									_, _ = u.Begin(req, "phone")
								case "chunk":
									_, _ = u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: chunkKind, Data: padBlobChunk(data)}, "phone")
								case "complete":
									_, _ = u.Commit(tid, "phone")
								case "take":
									_, _ = u.TakeUploads(ims, files, "phone", "s", "r")
								case "untake":
									if image {
										u.Untake(taken.Images, "s", "r")
									} else {
										u.UntakeFiles(taken.Files, "s", "r")
									}
								case "release":
									_ = u.Release("s")
								case "returning", "reconcile":
									u.Reconcile()
								case "abort":
									_ = u.Abort(tid, "phone")
								case "expiry":
									u.GC(time.Now().Add(unusedTTL + time.Second))
								case "cancel":
									u.ReleaseRefs(taken.Images, "s", "r")
								case "lru":
									_, _ = u.Usage(true, map[string]bool{})
								case "exit":
									u.DropSession("s")
								}
							}()
							if !hit {
								t.Fatal("transition never reached fault boundary")
							}
							// No rejected operation can have lost both copies of non-deleted bytes.
							if tc.name != "abort" && tc.name != "expiry" && tc.name != "exit" && tc.name != "cancel" && tc.name != "lru" && tc.name != "begin" {
								tr, err := loadTransferRecord(u, tid)
								if err != nil {
									t.Fatal(err)
								}
								if tr.ArtifactID() == "" {
									got, err := os.ReadFile(u.PartialPath(tid) + ".part")
									if err != nil || int64(len(got)) < tr.Persisted || !bytes.Equal(got, data[:len(got)]) {
										t.Fatal("receiving durable prefix lost", err)
									}
								} else {
									a, ea := os.ReadFile(u.PendingPath(tr.RelativeName()))
									b, eb := os.ReadFile(tr.SessionPath(u))
									if ea != nil && eb != nil {
										t.Fatal("both completed copies lost", ea, eb)
									}
									if !image && !bytes.Equal(a, data) && !bytes.Equal(b, data) {
										t.Fatal("original file changed")
									}
									if tr.Returning && tr.Session == "" {
										t.Fatal("return intent lost owner")
									}
								}
							}
							// Replace the entire uploads object; a failed pre-intent write is retried
							// by its caller (Starting metadata for release, or the client's request).
							u = newUploads(u.Root())
							if gc {
								u.GC(time.Now())
							} else {
								u.Reconcile()
							}
							switch tc.name {
							case "begin":
								begin(t, u)
								chunk(t, u)
							case "chunk":
								chunk(t, u)
							case "complete":
								if _, err := u.Commit(tid, "phone"); err != nil {
									t.Fatal("completion retry", err)
								}
							case "untake", "release", "returning":
								if err := u.Release("s"); err != nil {
									t.Fatal(err)
								}
							case "abort":
								if err := u.Abort(tid, "phone"); err != nil {
									t.Fatal(err)
								}
							case "expiry":
								u.GC(time.Now().Add(unusedTTL + time.Second))
							case "cancel":
								u.ReleaseRefs(taken.Images, "s", "r")
							case "lru":
								_, _ = u.Usage(true, map[string]bool{})
							case "exit":
								u.DropSession("s")
							}
							deleted := tc.name == "abort" || tc.name == "expiry" || tc.name == "exit" || tc.name == "cancel" || tc.name == "lru"
							if deleted {
								if _, err := os.Stat(u.PartialPath(tid) + ".json"); !os.IsNotExist(err) {
									t.Fatal("delete did not finish", err)
								}
							} else {
								tr, err := loadTransferRecord(u, tid)
								if err != nil {
									t.Fatal(err)
								}
								if tr.Returning || tr.Deleting {
									t.Fatal("recovery left an intent", tr)
								}
								path := u.PartialPath(tid) + ".part"
								if tr.ArtifactID() != "" {
									path = u.PendingPath(tr.RelativeName())
									if tr.Session != "" {
										path = tr.SessionPath(u)
									}
								}
								got, err := os.ReadFile(path)
								if err != nil || len(got) == 0 || (!image && !bytes.Equal(got, data)) {
									t.Fatal("recovery changed/lost bytes", err)
								}
								if tc.name == "untake" || tc.name == "release" || tc.name == "returning" {
									if tr.Session != "" {
										t.Fatal("rejected upload remains claimed")
									}
									if err := u.CheckUploads(ims, files, "phone"); err != nil {
										t.Fatal("returned bytes unavailable", err)
									}
								}
							}
						})
					}
				}
			}
		}
	}
}

func TestUnstartedKeepsMetadataUntilReturnsFinish(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"move-intent", "move-destination", "move-source", "move-clear"} {
		t.Run(stage, func(t *testing.T) {
			root := t.TempDir()
			u := newUploads(root)
			id := uploadFile(t, u, "return.bin", []byte("keep"))
			if _, err := u.TakeUploads(nil, []string{id}, "phone", "s", "r"); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(u.Root(), "sessions", "s")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			m := &meta{ID: "s", Starting: true}
			if err := m.save(dir); err != nil {
				t.Fatal(err)
			}
			u.BeforeUploadStep = func(s string) error {
				if s == stage {
					return errors.New("return failed")
				}
				return nil
			}
			d := New(root, Config{})
			d.uploads = u
			if !d.unstarted(m, dir, false) {
				t.Fatal("unfinished session restored as accepted")
			}
			if _, err := loadMeta(dir); err != nil {
				t.Fatal("lost retry metadata", err)
			}
			d.uploads = newUploads(root)
			d.uploads.GC(time.Now())
			if !d.unstarted(m, dir, false) {
				t.Fatal("unfinished session not retried")
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("metadata not removed after durable return")
			}
			if err := d.uploads.CheckUploads(nil, []string{id}, "phone"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSessionCleanupDoesNotDeleteUnresolvedReturns(t *testing.T) {
	t.Parallel()
	for _, image := range []bool{false, true} {
		t.Run(map[bool]string{false: "file", true: "image"}[image], func(t *testing.T) {
			root := t.TempDir()
			u := newUploads(root)
			var ims, files []string
			if image {
				ims = []string{storageUpload(t, u)}
			} else {
				files = []string{uploadFile(t, u, "keep.bin", []byte("keep"))}
			}
			if _, err := u.TakeUploads(ims, files, "phone", "s", "r"); err != nil {
				t.Fatal(err)
			}
			tr := findTransferByFile(u, firstID(files))
			if image {
				tr = findTransferByImage(u, ims[0])
			}
			tr.Returning = true
			if err := saveTransferRecord(u, tr); err != nil {
				t.Fatal(err)
			}
			u.BeforeUploadStep = func(stage string) error {
				if stage == "move-rename" {
					return errors.New("rename failed")
				}
				return nil
			}
			u.DropSession("s")
			if _, err := os.Stat(tr.SessionPath(u)); err != nil {
				t.Fatal("cleanup deleted a rejected upload", err)
			}
			u = newUploads(root)
			u.GC(time.Now())
			if err := u.CheckUploads(ims, files, "phone"); err != nil {
				t.Fatal("return not recovered", err)
			}
		})
	}
}
func firstID(ids []string) string {
	if len(ids) > 0 {
		return ids[0]
	}
	return ""
}

func TestImageCompletionRetainsOriginalAfterRecordSyncFailure(t *testing.T) {
	t.Parallel()
	for _, gc := range []bool{false, true} {
		t.Run(map[bool]string{false: "restart", true: "gc"}[gc], func(t *testing.T) {
			root := t.TempDir()
			u := newUploads(root)
			data := testPNG(t, 3, 2, color.RGBA{1, 2, 3, 255})
			beginUpload(t, u, data, "phone")
			if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(data)}, "phone"); err != nil {
				t.Fatal(err)
			}
			u.SyncDir = func(dir string) error {
				if dir == filepath.Dir(u.PartialPath(tid)) {
					return errors.New("image metadata fsync failed")
				}
				return syncDir(dir)
			}
			if _, err := u.Commit(tid, "phone"); !fileReplaced(err) {
				t.Fatal("expected visible but unsynced completion", err)
			}
			tr, err := loadTransferRecord(u, tid)
			if err != nil || tr.ImageID == "" {
				t.Fatal("completion record missing", err)
			}
			for _, path := range []string{u.PartialPath(tid) + ".part", u.PendingPath(tr.RelativeName())} {
				if _, err := os.Stat(path); err != nil {
					t.Fatal("lost recovery copy", err)
				}
			}
			u = newUploads(root)
			if gc {
				u.GC(time.Now())
			} else {
				u.Reconcile()
			}
			if _, err := os.Stat(u.PartialPath(tid) + ".part"); !os.IsNotExist(err) {
				t.Fatal("durable original not released", err)
			}
			if _, err := os.Stat(u.PendingPath(tr.RelativeName())); err != nil {
				t.Fatal("completed image lost", err)
			}
		})
	}
}
