package attachments

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/imageproc"
	"github.com/Lewin671/remote-agent/internal/machinestatus"
	"github.com/Lewin671/remote-agent/internal/tail"
	"google.golang.org/protobuf/proto"
)

// Images in a session (architecture §17). When a parser finds an image,
// the daemon makes its preview, which goes into the event, and its display
// copy, which the relay uploads before the event. What each image ID
// stands for is kept in images/index.json in the session directory, so
// that a restart neither uploads twice nor loses what an event refers to.
//
// The same picture appearing again in the session (Codex stores an image
// once per look) reuses its ID and display copy. Pictures are recognized
// by an HMAC under a key of the session's own; the HMAC never leaves the
// computer, and image IDs are random, so the server cannot tell two
// images are the same.

// maxImageData bounds the recorded (base64) size of an image the daemon
// looks at.
const maxImageData = 64 << 20

// maxImageEnvelope keeps a sealed display copy under the server's 1 MiB
// envelope limit, with room for the header.
const maxImageEnvelope = 1<<20 - 2048

// Upload states of a display copy.
const (
	ImagePending = "pending" // made, not yet on the server
	ImageSynced  = "synced"
	ImageFailed  = "failed" // gave up; events show the preview only
	imagePending = ImagePending
	imageSynced  = ImageSynced
	imageFailed  = ImageFailed
)

type storedImage struct {
	ID    string         `json:"id"`
	HMAC  string         `json:"hmac"`
	State string         `json:"state"`
	Ref   *storedRefInfo `json:"ref"`
	// ExpiresMs is when the server deletes the display copy.
	ExpiresMs int64 `json:"expires_ms,omitempty"`
}

// storedRefInfo is what a ref of this image gets filled in with.
type storedRefInfo struct {
	Format        pb.ImageFormat `json:"format"`
	Width         int32          `json:"width"`
	Height        int32          `json:"height"`
	Bytes         int64          `json:"bytes"`
	DisplayWidth  int32          `json:"display_width"`
	DisplayHeight int32          `json:"display_height"`
	DisplayFormat pb.ImageFormat `json:"display_format"`
	PreviewFormat pb.ImageFormat `json:"preview_format"`
	PreviewWidth  int32          `json:"preview_width"`
	PreviewHeight int32          `json:"preview_height"`
}

// ImageStore is a session's images.
type ImageStore struct {
	Paused       func() bool
	WriteFailed  func(error)
	OnCacheBytes func(delta int64)
	dir          string // <session>/images

	mu    sync.Mutex
	key   []byte
	byID  map[string]*storedImage
	byMAC map[string]*storedImage
}

func OpenImageStore(sessionDir string) *ImageStore {
	st := &ImageStore{dir: filepath.Join(sessionDir, "images"), byID: map[string]*storedImage{}, byMAC: map[string]*storedImage{}}
	if b, err := os.ReadFile(filepath.Join(st.dir, "index.json")); err == nil {
		var list []*storedImage
		if json.Unmarshal(b, &list) == nil {
			for _, im := range list {
				if im == nil || im.Ref == nil || !validHexID(im.ID) {
					continue
				}
				st.byID[im.ID] = im
				st.byMAC[im.HMAC] = im
			}
		}
	}
	return st
}

func (st *ImageStore) Dir() string { return st.dir }

func (st *ImageStore) ensure(paused bool, writeErr *error) error {
	if st.key != nil {
		return nil
	}
	if err := os.MkdirAll(st.dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(st.dir, "key")
	if b, err := os.ReadFile(path); err == nil && len(b) == 32 {
		st.key = b
		return nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	if err := st.write(path, key, paused, writeErr); err != nil {
		return err
	}
	st.key = key
	return nil
}

// saveLocked writes the index.
func (st *ImageStore) saveLocked(paused bool, writeErr *error) error {
	return st.saveIndexLocked(func(path string, b []byte) error {
		return st.write(path, b, paused, writeErr)
	})
}

func (st *ImageStore) saveIndexLocked(write func(string, []byte) error) error {
	list := make([]*storedImage, 0, len(st.byID))
	for _, im := range st.byID {
		list = append(list, im)
	}
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return write(filepath.Join(st.dir, "index.json"), b)
}

func (st *ImageStore) DisplayPath(id string) string { return st.displayPath(id) }
func (st *ImageStore) PreviewPath(id string) string { return st.previewPath(id) }

func (st *ImageStore) ImageState(id string) (string, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	im := st.byID[id]
	if im == nil {
		return "", false
	}
	return im.State, true
}

func (st *ImageStore) displayPath(id string) string { return filepath.Join(st.dir, id+".display") }
func (st *ImageStore) previewPath(id string) string { return filepath.Join(st.dir, id+".preview") }

// decodeImageData turns what a transcript records into bytes: base64,
// possibly as a data: URL, possibly left in the file as a blob marker.
func decodeImageData(data, transcript string) ([]byte, error) {
	if tail.IsBlob(data) {
		s, err := tail.ReadBlob(transcript, data, maxImageData)
		if err != nil {
			return nil, err
		}
		data = s
	}
	if len(data) > maxImageData {
		return nil, imageproc.ErrTooLarge
	}
	if strings.HasPrefix(data, "data:") {
		_, rest, ok := strings.Cut(data, ",")
		if !ok {
			return nil, errors.New("malformed data URL")
		}
		data = rest
	}
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		b, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(data, "="))
	}
	return b, err
}

// maxLazyImageBytes caps a local image file read lazily under imageproc.Permit.
const maxLazyImageBytes = 20 << 20

// readImageFile loads a local image file bounded by limit.
func readImageFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if st.Size() > limit {
		return nil, imageproc.ErrTooLarge
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, imageproc.ErrTooLarge
	}
	return b, nil
}

// Process fills in the ref of a found image: its ID, sizes and preview,
// making and keeping its display copy for the relay. Whatever fails, the
// ref says what is left (a preview, or only its name).
func (st *ImageStore) Process(f agent.FoundImage, transcript string) {
	paused := st.Paused != nil && st.Paused()
	if paused {
		f.Ref.Sync = pb.ImageSync_IMAGE_SYNC_NAME_ONLY
		return
	}
	permit := imageproc.Acquire()
	defer permit.Release()
	ref := f.Ref
	var (
		raw []byte
		err error
	)
	if f.Data == "" && f.Path != "" {
		raw, err = readImageFile(f.Path, maxLazyImageBytes)
	} else {
		raw, err = decodeImageData(f.Data, transcript)
	}
	if err != nil {
		ref.Sync = pb.ImageSync_IMAGE_SYNC_NAME_ONLY
		slog.Warn("image in transcript not readable", "err", errClass(err))
		return
	}
	ref.Bytes = int64(len(raw))
	ref.Format = imageproc.Sniff(raw)

	var writeErr error
	st.processLocked(raw, ref, permit, paused, &writeErr)
	if writeErr != nil && st.WriteFailed != nil {
		st.WriteFailed(writeErr)
	}
}

func (st *ImageStore) processLocked(raw []byte, ref *pb.ImageRef, permit *imageproc.Permit, paused bool, writeErr *error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := st.ensure(paused, writeErr); err != nil {
		ref.Sync = pb.ImageSync_IMAGE_SYNC_NAME_ONLY
		st.logCacheError("image store", err)
		return
	}
	mac := hmac.New(sha256.New, st.key)
	mac.Write(raw)
	sum := hex.EncodeToString(mac.Sum(nil))
	if im := st.byMAC[sum]; im != nil && st.reusable(im) && st.hasPreview(im) {
		st.fill(ref, im)
		return
	}

	pr, err := permit.Process(raw, imageproc.DefaultLimits, func(e imageproc.Encoded) bool {
		return proto.Size(&pb.ImagePayload{Format: e.Format, Width: int32(e.Width), Height: int32(e.Height), Data: e.Data}) <= maxImageEnvelope
	})
	if err != nil {
		ref.Sync = pb.ImageSync_IMAGE_SYNC_NAME_ONLY
		slog.Warn("image in transcript not decodable", "bytes", len(raw), "err", errClass(err))
		return
	}
	im := &storedImage{ID: newID(16), HMAC: sum, Ref: &storedRefInfo{
		Format: ref.Format, Width: int32(pr.Width), Height: int32(pr.Height), Bytes: int64(len(raw)),
	}}
	var addedBytes int64
	if p := pr.Preview; pr.PreviewErr == nil && st.write(st.previewPath(im.ID), p.Data, paused, writeErr) == nil {
		im.Ref.PreviewFormat, im.Ref.PreviewWidth, im.Ref.PreviewHeight = p.Format, int32(p.Width), int32(p.Height)
		addedBytes += int64(len(p.Data))
	}
	im.State = imageFailed
	d, err := pr.Display, pr.DisplayErr
	if err == nil {
		payload, _ := proto.Marshal(&pb.ImagePayload{Format: d.Format, Width: int32(d.Width), Height: int32(d.Height), Data: d.Data})
		if err = st.write(st.displayPath(im.ID), payload, paused, writeErr); err == nil {
			im.State = imagePending
			im.Ref.DisplayWidth, im.Ref.DisplayHeight, im.Ref.DisplayFormat = int32(d.Width), int32(d.Height), d.Format
			addedBytes += int64(len(payload))
		}
	}
	if addedBytes > 0 && st.OnCacheBytes != nil {
		st.OnCacheBytes(addedBytes)
	}
	if err != nil {
		st.logCacheError("no display copy for image", err)
	}
	st.byID[im.ID] = im
	st.byMAC[sum] = im
	if err := st.saveLocked(paused, writeErr); err != nil {
		st.logCacheError("save image index", err)
	}
	st.fill(ref, im)
}

// reusable reports whether a stored image can stand for a new appearance:
// its display copy must not be about to expire on the server (a new
// reference does not extend it).
func (st *ImageStore) reusable(im *storedImage) bool {
	return im.State != imageSynced || im.ExpiresMs == 0 || time.Until(time.UnixMilli(im.ExpiresMs)) > 24*time.Hour
}

// fill sets ref from a stored image. Callers hold st.mu.
func (st *ImageStore) fill(ref *pb.ImageRef, im *storedImage) {
	r := im.Ref
	ref.ImageId = im.ID
	ref.Format, ref.Width, ref.Height, ref.Bytes = r.Format, r.Width, r.Height, r.Bytes
	if r.PreviewFormat != pb.ImageFormat_IMAGE_FORMAT_UNSPECIFIED {
		if b, err := os.ReadFile(st.previewPath(im.ID)); err == nil {
			_ = os.Chtimes(st.previewPath(im.ID), time.Now(), time.Now())
			ref.Preview, ref.PreviewFormat, ref.PreviewWidth, ref.PreviewHeight = b, r.PreviewFormat, r.PreviewWidth, r.PreviewHeight
		}
	}
	switch {
	case im.State != imageFailed:
		// Synced, or pending: the relay uploads it before the event and
		// downgrades the event's copy if it cannot.
		ref.Sync = pb.ImageSync_IMAGE_SYNC_SYNCED
		ref.DisplayWidth, ref.DisplayHeight = r.DisplayWidth, r.DisplayHeight
	case ref.Preview != nil:
		ref.Sync = pb.ImageSync_IMAGE_SYNC_PREVIEW_ONLY
	default:
		ref.Sync = pb.ImageSync_IMAGE_SYNC_NAME_ONLY
	}
}

// ImageToUpload is a display copy the relay must upload.
type ImageToUpload struct {
	Payload []byte // a serialized ImagePayload
	// Done: already on the server, nothing to do.
	Done bool
	// Failed: given up on; events show the preview only.
	Failed bool
}

// Upload returns what the relay needs for image id.
func (st *ImageStore) Upload(id string) ImageToUpload {
	st.mu.Lock()
	defer st.mu.Unlock()
	im := st.byID[id]
	switch {
	case im == nil || im.State == imageFailed:
		return ImageToUpload{Failed: true}
	case im.State == imageSynced:
		return ImageToUpload{Done: true}
	}
	b, err := os.ReadFile(st.displayPath(id))
	if err != nil {
		return ImageToUpload{Failed: true}
	}
	_ = os.Chtimes(st.displayPath(id), time.Now(), time.Now())
	return ImageToUpload{Payload: b}
}

// Uploaded records the outcome of an upload. The display copy is deleted
// either way: the server has it, or it is given up on.
func (st *ImageStore) Uploaded(id string, ok bool, expiresMs int64) {
	var writeErr error
	st.mu.Lock()
	im := st.byID[id]
	if im == nil {
		st.mu.Unlock()
		return
	}
	if ok {
		im.State, im.ExpiresMs = imageSynced, expiresMs
	} else {
		im.State = imageFailed
	}
	var removedBytes int64
	if fi, err := os.Stat(st.displayPath(id)); err == nil {
		removedBytes = fi.Size()
	}
	if err := os.Remove(st.displayPath(id)); err == nil && removedBytes > 0 && st.OnCacheBytes != nil {
		st.OnCacheBytes(-removedBytes)
	}
	if err := st.saveIndexLocked(writeFileSync); err != nil {
		if machinestatus.NoSpace(err) {
			writeErr = err
		}
		st.logCacheError("save image index", err)
	}
	st.mu.Unlock()
	if writeErr != nil && st.WriteFailed != nil {
		st.WriteFailed(writeErr)
	}
}

func (st *ImageStore) hasPreview(im *storedImage) bool {
	if im.Ref.PreviewFormat == pb.ImageFormat_IMAGE_FORMAT_UNSPECIFIED {
		return true
	}
	_, err := os.Stat(st.previewPath(im.ID))
	return err == nil
}

func (st *ImageStore) HasPending() bool {
	if st == nil {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, im := range st.byID {
		if im != nil && im.State == imagePending {
			return true
		}
	}
	return false
}

var errDeferredImageWrite = errors.New("deferred image cache write")

func (st *ImageStore) write(path string, b []byte, paused bool, writeErr *error) error {
	if paused {
		return errDeferredImageWrite
	}
	err := writeFileSync(path, b)
	if machinestatus.NoSpace(err) && writeErr != nil {
		*writeErr = err
	}
	return err
}

// Space failures are already reported through the daemon's rate-limited raw
// diagnostic callback. Deferred cache work is not a product error.
func (st *ImageStore) logCacheError(message string, err error) {
	if machinestatus.NoSpace(err) || errors.Is(err, errDeferredImageWrite) {
		return
	}
	slog.Error(message, "err", errClass(err))
}
