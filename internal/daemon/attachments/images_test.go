package attachments

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"google.golang.org/protobuf/proto"
)

func testPNG(t *testing.T, w, h int, c color.Color) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestImageStore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st := OpenImageStore(dir)
	red := testPNG(t, 800, 400, color.RGBA{255, 0, 0, 255})
	ref := &pb.ImageRef{Source: pb.ImageSource_IMAGE_SOURCE_USER, CliIndex: 1}
	st.Process(agent.FoundImage{Ref: ref, Data: "data:image/png;base64," + base64.StdEncoding.EncodeToString(red)}, "")
	if ref.ImageId == "" || ref.Sync != pb.ImageSync_IMAGE_SYNC_SYNCED || ref.Width != 800 || ref.Height != 400 ||
		ref.Format != pb.ImageFormat_IMAGE_FORMAT_PNG || ref.Bytes != int64(len(red)) || ref.PreviewWidth != 320 || len(ref.Preview) == 0 ||
		ref.DisplayWidth != 800 || ref.CliIndex != 1 {
		t.Fatalf("ref %v", ref)
	}
	// The same picture again reuses the ID; a restart keeps it.
	st = OpenImageStore(dir)
	again := &pb.ImageRef{}
	st.Process(agent.FoundImage{Ref: again, Data: base64.StdEncoding.EncodeToString(red)}, "")
	if again.ImageId != ref.ImageId || !bytes.Equal(again.Preview, ref.Preview) {
		t.Fatalf("not deduplicated: %v", again)
	}
	u := st.Upload(ref.ImageId)
	payload := &pb.ImagePayload{}
	if u.Done || u.Failed || proto.Unmarshal(u.Payload, payload) != nil || payload.Width != 800 || payload.Format != pb.ImageFormat_IMAGE_FORMAT_JPEG {
		t.Fatalf("upload %+v %v", u, payload)
	}
	st.Uploaded(ref.ImageId, true, time.Now().Add(30*24*time.Hour).UnixMilli())
	if !st.Upload(ref.ImageId).Done {
		t.Fatal("not done")
	}
	if _, err := os.Stat(st.displayPath(ref.ImageId)); !os.IsNotExist(err) {
		t.Fatal("display copy kept after upload")
	}
	// Near its expiry an image is not reused: it gets a new ID.
	st.mu.Lock()
	st.byID[ref.ImageId].ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
	st.mu.Unlock()
	late := &pb.ImageRef{}
	st.Process(agent.FoundImage{Ref: late, Data: base64.StdEncoding.EncodeToString(red)}, "")
	if late.ImageId == "" || late.ImageId == ref.ImageId {
		t.Fatalf("expiring image reused: %v", late.ImageId)
	}

	// What does not decode keeps only what is known.
	bad := &pb.ImageRef{Path: "/x.png"}
	st.Process(agent.FoundImage{Ref: bad, Data: base64.StdEncoding.EncodeToString([]byte("not an image"))}, "")
	if bad.Sync != pb.ImageSync_IMAGE_SYNC_NAME_ONLY || bad.ImageId != "" || bad.Path != "/x.png" {
		t.Fatalf("bad %v", bad)
	}
	// A failed upload leaves the preview.
	blue := &pb.ImageRef{}
	st.Process(agent.FoundImage{Ref: blue, Data: base64.StdEncoding.EncodeToString(testPNG(t, 10, 10, color.RGBA{0, 0, 255, 255}))}, "")
	st.Uploaded(blue.ImageId, false, 0)
	blue2 := &pb.ImageRef{}
	st.Process(agent.FoundImage{Ref: blue2, Data: base64.StdEncoding.EncodeToString(testPNG(t, 10, 10, color.RGBA{0, 0, 255, 255}))}, "")
	if blue2.Sync != pb.ImageSync_IMAGE_SYNC_PREVIEW_ONLY || len(blue2.Preview) == 0 {
		t.Fatalf("failed image ref %v", blue2)
	}
	if fi, err := os.Stat(filepath.Join(dir, "images", "key")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v", err)
	}
}

func TestTrimImageCacheDoesNotCacheStaleTotalAfterConcurrentWrite(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	u := New(root, nil)
	sdir := filepath.Join(root, "sessions", "s1")
	if err := os.MkdirAll(filepath.Join(sdir, "images"), 0o700); err != nil {
		t.Fatal(err)
	}
	st := u.OpenImageStore(sdir)
	if err := os.WriteFile(filepath.Join(sdir, "images", "a.display"), make([]byte, 128), 0o600); err != nil {
		t.Fatal(err)
	}
	// Hold st.mu during the scan and bump cacheBytesSeq via addApproxCacheBytes before releasing
	// so trimImageCacheLocked sees a concurrent cache write while scanning.
	st.mu.Lock()
	done := make(chan struct{})
	var gotTotal int64
	var gotErr error
	go func() {
		defer close(done)
		gotTotal, gotErr = u.TrimImageCache(1 << 20)
	}()
	// Wait until trimImageCacheLocked acquires cacheMu (and blocks on st.mu).
	for u.cacheMu.TryLock() {
		u.cacheMu.Unlock()
		runtime.Gosched()
	}
	u.addApproxCacheBytes(512)
	st.mu.Unlock()
	<-done
	if gotErr != nil || gotTotal != 128 {
		t.Fatalf("TrimImageCache = (%d, %v), want (128, nil)", gotTotal, gotErr)
	}
	if u.cacheBytesKnown.Load() {
		t.Fatal("cacheBytesKnown must remain false when a concurrent write occurred during scan")
	}
}
