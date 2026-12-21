package daemon

import (
	"crypto/sha256"
	"encoding/base64"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/eventlog"
)

func storageUpload(t *testing.T, u *uploads) string {
	t.Helper()
	b := testPNG(t, 20, 10, color.RGBA{1, 2, 3, 255})
	sum := sha256.Sum256(b)
	id := newID(16)
	if _, err := u.Begin(&pb.BeginBlobWriteRequest{TransferId: id, Target: imageTarget(pb.ImageFormat_IMAGE_FORMAT_PNG), TotalBytes: int64(len(b)), Sha256: sum[:]}, "phone"); err != nil {
		t.Fatal(err)
	}
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: id, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(b)}, "phone"); err != nil {
		t.Fatal(err)
	}
	st, err := u.Commit(id, "phone")
	if err != nil {
		t.Fatal(err)
	}
	return st.GetImageId()
}

func TestCancelReleasesOnlyTheLastImageReference(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	u := newUploads(root)
	id := storageUpload(t, u)
	first, err := u.Take([]string{id}, "phone", "s", "first")
	if err != nil {
		t.Fatal(err)
	}
	second, err := u.Take([]string{id}, "phone", "s", "second")
	if err != nil {
		t.Fatal(err)
	}
	u.ReleaseRefs(first, "s", "first")
	if _, err := os.Stat(first[0].Path); err != nil {
		t.Fatal("cancelling one message removed another's image", err)
	}
	u.ReleaseRefs(second, "s", "second")
	if _, err := os.Stat(first[0].Path); !os.IsNotExist(err) {
		t.Fatal("cancelled image remains", err)
	}
}

func TestOriginalLRUProtectsExecutionAndUnconfirmedImages(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	u := newUploads(root)
	var images [][]queuedImage
	for _, session := range []string{"oldest", "newer", "running", "unconfirmed", "queued"} {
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
		tr := u.ByImage(id)
		tr.AccessMs = time.Now().Add(-time.Hour).UnixMilli() + int64(len(images))
		if err := u.SaveTransfer(tr); err != nil {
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
	u.Quota = usage.UploadBytes
	err = u.MakeRoom(1, pins)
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
	u.Quota = 1
	err = u.MakeRoom(1, pins)
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatal("protected bytes should refuse upload", err)
	}
	for _, i := range []int{2, 3, 4} {
		if _, err := os.Stat(images[i][0].Path); err != nil {
			t.Fatalf("protected image %d evicted: %v", i, err)
		}
	}
}

func TestRestartReconcilesCancelledAndEmbeddedImageRecords(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	u := newUploads(root)
	id := storageUpload(t, u)
	imgs, err := u.Take([]string{id}, "phone", "s", "cancelled")
	if err != nil {
		t.Fatal(err)
	}
	dir := u.SessionStateDir("s")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	log, err := eventlog.Open(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	// Acceptance was durable before cancellation removed the queue entry.
	if err := log.Append("s", []*pb.Event{{Kind: &pb.Event_InputState{InputState: &pb.InputState{RequestId: "cancelled", Status: pb.InputStatus_INPUT_STATUS_QUEUED, ImageIds: []string{id}}}}}, "", 0); err != nil {
		t.Fatal(err)
	}
	// Queue removal saved, crash before reference removal.
	restoreImageRefs(t, u, &session{meta: meta{ID: "s"}, queue: &queueState{}, log: log})
	if _, err := os.Stat(imgs[0].Path); !os.IsNotExist(err) {
		t.Fatal("cancelled original survived recovery", err)
	}
	if tr := u.ByImage(id); tr != nil {
		t.Fatal("accepted cancelled image returned as an unused draft", tr)
	}
	id = storageUpload(t, u)
	imgs, err = u.Take([]string{id}, "phone", "s", "sent")
	if err != nil {
		t.Fatal(err)
	}
	if err := u.Expose(imgs); err != nil {
		t.Fatal(err)
	}
	ev := &pb.Event{Kind: &pb.Event_UserMessage{UserMessage: &pb.UserMessage{Images: []*pb.ImageRef{{UploadId: id, ImageId: "embedded"}}}}}
	if err := log.Append("s", []*pb.Event{ev}, "", 0); err != nil {
		t.Fatal(err)
	}
	// Event durable, crash before embedded acknowledgement and reference release.
	restoreImageRefs(t, u, &session{meta: meta{ID: "s"}, queue: &queueState{}, log: log})
	tr := u.ByImage(id)
	if tr == nil || !tr.Embedded || len(tr.Refs) != 0 {
		t.Fatalf("lost embedded witness: %v", tr)
	}
}

func TestImageCacheLRUAndPreviewRegeneration(t *testing.T) {
	t.Parallel()
	d := New(t.TempDir(), Config{})
	dir := d.sessionDir("s")
	st := d.uploadsMgr().OpenImageStore(dir)
	d.sessions["s"] = &session{images: st}
	found := imageFound(t, 100, 80)
	st.Process(found, "")
	id := found.Ref.ImageId
	if id == "" {
		t.Fatal("no image")
	}
	// Upload is complete; a cache purge cannot undo its server state.
	st.Uploaded(id, true, time.Now().Add(30*24*time.Hour).UnixMilli())
	if n, err := d.trimImageCache(0); err != nil || n != 0 {
		t.Fatalf("trim: %d %v", n, err)
	}
	if !st.Upload(id).Done {
		t.Fatal("evicting preview forgot the uploaded image")
	}
	next := imageFound(t, 100, 80)
	st.Process(next, "")
	if len(next.Ref.Preview) == 0 {
		t.Fatal("a repeat appearance could not rebuild its preview")
	}
	// Pending display evicted while offline must become preview-only.
	fresh := imageFound(t, 130, 80)
	st.Process(fresh, "")
	if _, err := d.trimImageCache(0); err != nil {
		t.Fatal(err)
	}
	if !st.Upload(fresh.Ref.ImageId).Failed {
		t.Fatal("evicted pending display still advertised as available")
	}
}

func imageFound(t *testing.T, w, h int) agent.FoundImage {
	t.Helper()
	b := testPNG(t, w, h, color.RGBA{3, 4, 5, 255})
	return agent.FoundImage{Ref: &pb.ImageRef{}, Data: base64.StdEncoding.EncodeToString(b)}
}

func TestImageQuotaSurvivesRestart(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Config{})
	chosen := int64(5 << 30)
	if _, err := h.d.updateSettings(&pb.DaemonSettings{ImageUploadQuotaBytes: chosen}); err != nil {
		t.Fatal(err)
	}
	if n := New(h.d.dir, Config{}).settings().ImageUploadQuotaBytes; n != chosen {
		t.Fatalf("restart lost quota: %d", n)
	}
	if _, err := h.d.updateSettings(&pb.DaemonSettings{ImageUploadQuotaBytes: -1}); err == nil {
		t.Fatal("negative quota accepted")
	}
}

func restoreImageRefs(t *testing.T, u *uploads, s *session) {
	t.Helper()
	records, err := u.ReferenceRecords()
	if err != nil {
		t.Fatal(err)
	}
	restoreUploadRefsOn(u, s, records[s.meta.ID])
}

func TestRestoreRefsSkipsHistoryWithoutImageRecords(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	u := newUploads(root)
	// A nil log makes any unnecessary witness scan fail immediately.
	restoreUploadRefsOn(u, &session{meta: meta{ID: "text-only"}}, nil)
	restoreUploadRefsOn(u, &session{meta: meta{ID: "incomplete"}, queue: &queueState{}}, []*transfer{{ID: "partial", Session: "incomplete"}})
}

func TestRestoreRefsIndexesSessionsWithoutRecreatingRemovedRecords(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	u := newUploads(root)
	for _, sessionID := range []string{"first", "second"} {
		id := storageUpload(t, u)
		imgs, err := u.Take([]string{id}, "phone", sessionID, "request")
		if err != nil {
			t.Fatal(err)
		}
		if err := u.Expose(imgs); err != nil {
			t.Fatal(err)
		}
	}
	records, err := u.ReferenceRecords()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("indexed sessions = %d", len(records))
	}
	// The index selects each session without rescanning all transfers, but
	// record contents must be reloaded before writing: removal wins.
	for _, sessionID := range []string{"first", "second"} {
		tr := records[sessionID][0]
		if err := os.Remove(u.PartialPath(tr.ID) + ".json"); err != nil {
			t.Fatal(err)
		}
		log, err := eventlog.Open(filepath.Join(t.TempDir(), "events.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		restoreUploadRefsOn(u, &session{meta: meta{ID: sessionID}, queue: &queueState{}, log: log}, records[sessionID])
		log.Close()
		got, err := u.LoadTransfer(tr.ID)
		if connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("snapshot recreated removed record: %v %v", got, err)
		}
	}
}
