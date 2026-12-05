package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/imageproc"
	"github.com/Lewin671/remote-agent/internal/outcome"
)

// Images sent from clients (architecture §17 "从客户端发图片"). A client
// sends each image to the machine in chunks before the message that uses
// it. Chunks are appended to uploads/partial/<transfer>.part and made
// durable one by one, so a client can ask how far the daemon got and go
// on from there. A complete upload is checked (length, hash, format, that
// it decodes), cleaned of metadata and moved to
// uploads/pending/<image ID>.<ext>; accepting a message that names it
// moves it on to uploads/<session>/, where the CLI reads it. Clients never
// choose a path. What is not used is deleted: unfinished transfers an
// hour after their last chunk, finished images after 24 hours, a
// session's images when it ends.

const (
	maxFileUploadBytes = 100 << 20
	maxMessageFiles    = 6
	maxUploadBytes     = 20 << 20
	blobChunkBytes     = 768 << 10
	maxUploadChunk     = blobChunkBytes
	maxMessageImages   = 6
	partialTTL         = time.Hour
	unusedTTL          = 24 * time.Hour
	maxUploadStorage   = int64(1 << 30)
)

var uploadFormats = []pb.ImageFormat{
	pb.ImageFormat_IMAGE_FORMAT_PNG, pb.ImageFormat_IMAGE_FORMAT_JPEG,
	pb.ImageFormat_IMAGE_FORMAT_WEBP, pb.ImageFormat_IMAGE_FORMAT_GIF,
}

// transfer is uploads/partial/<id>.json.
type transfer struct {
	ID string `json:"id"`
	// A fresh Begin gets a new identity even if its external ID and bytes'
	// inode are reused. Idempotent Begin retries keep the existing value.
	Generation     string         `json:"generation"`
	FileName       string         `json:"file_name,omitempty"`
	SafeName       string         `json:"safe_name,omitempty"`
	FileID         string         `json:"file_id,omitempty"`
	Device         string         `json:"device"`
	Format         pb.ImageFormat `json:"format"`
	Total          int64          `json:"total"`
	SHA256         []byte         `json:"sha256"`
	Persisted      int64          `json:"persisted"`
	EmptyChunkDone bool           `json:"empty_chunk_done,omitempty"`
	UpdatedMs      int64          `json:"updated_ms"`
	// Set once complete.
	ImageID     string `json:"image_id,omitempty"`
	Width       int32  `json:"width,omitempty"`
	Height      int32  `json:"height,omitempty"`
	CompletedMs int64  `json:"completed_ms,omitempty"`
	// Session reserves a claim before acceptance. Accepted records durable
	// acceptance in that session even after its final request reference ends.
	Accepted  bool            `json:"accepted,omitempty"`
	Session   string          `json:"session,omitempty"`
	Deleting  bool            `json:"deleting,omitempty"`
	Returning bool            `json:"returning,omitempty"`
	Exposed   bool            `json:"exposed,omitempty"`
	Embedded  bool            `json:"embedded,omitempty"`
	Refs      map[string]bool `json:"refs,omitempty"`
	AccessMs  int64           `json:"access_ms,omitempty"`
}

func (t *transfer) kind() pb.BlobKind {
	if t.FileName != "" {
		return pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE
	}
	return pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE
}

func (t *transfer) state() pb.BlobWriteState {
	switch {
	case t.Session != "":
		return pb.BlobWriteState_BLOB_WRITE_STATE_USED
	case t.artifactID() != "":
		return pb.BlobWriteState_BLOB_WRITE_STATE_COMPLETE
	}
	return pb.BlobWriteState_BLOB_WRITE_STATE_RECEIVING
}

func (t *transfer) status() *pb.BlobWriteStatus {
	st := &pb.BlobWriteStatus{
		TransferId:     t.ID,
		Kind:           t.kind(),
		State:          t.state(),
		PersistedBytes: t.Persisted,
		TotalBytes:     t.Total,
		BlobChunkBytes: blobChunkBytes,
		Width:          t.Width,
		Height:         t.Height,
	}
	if t.FileID != "" {
		st.Committed = &pb.BlobWriteStatus_FileId{FileId: t.FileID}
	} else if t.ImageID != "" {
		st.Committed = &pb.BlobWriteStatus_ImageId{ImageId: t.ImageID}
	}
	switch t.state() {
	case pb.BlobWriteState_BLOB_WRITE_STATE_RECEIVING:
		st.ExpiresMs = t.UpdatedMs + partialTTL.Milliseconds()
	case pb.BlobWriteState_BLOB_WRITE_STATE_COMPLETE:
		st.ExpiresMs = t.CompletedMs + unusedTTL.Milliseconds()
	}
	return st
}

// uploads keeps the transfers. One lock covers them all: chunks are small
// and clients send one image at a time.
type uploads struct {
	root string // state root, including session metadata consulted by recovery
	dir  string

	mu               controlMutex
	drops            map[string]uint64 // per session, see sessionDrops
	quota            int64
	limits           func() int64
	pins             func() map[string]bool
	syncDir          func(string) error
	hashFile         func(io.Writer, io.Reader) (int64, error)
	beforeUploadStep func(string) error
	afterUploadStep  func(string)
	// Tests replace where send_file looks for the system temporary
	// folders and the home directory's deny list.
	tempRoots []string
	home      string
}

func newUploads(root string) *uploads {
	return &uploads{root: root, dir: filepath.Join(root, "uploads"), quota: maxUploadStorage}
}

func (u *uploads) partial(id string) string   { return filepath.Join(u.dir, "partial", id) }
func (u *uploads) pending(name string) string { return filepath.Join(u.dir, "pending", name) }
func (u *uploads) sessionDir(id string) string {
	return filepath.Join(u.dir, id)
}

// usable reports whether image files can live under dir: the CLIs only
// turn a pasted path into an image when it has no spaces.
func (u *uploads) usable() bool {
	return !strings.ContainsFunc(u.dir, unicode.IsSpace)
}

func (u *uploads) load(id string) (*transfer, error) {
	if !validHexID(id) {
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("a transfer ID is 32 hex digits")))
	}
	b, err := os.ReadFile(u.partial(id) + ".json")
	if os.IsNotExist(err) {
		return nil, outcome.FinalError(connect.NewError(connect.CodeNotFound, errors.New("no such transfer; it may have expired")))
	}
	if err != nil {
		return nil, err
	}
	t := &transfer{}
	if err := json.Unmarshal(b, t); err != nil {
		return nil, err
	}
	// Enforce the advertised expiry even between periodic GC passes.
	if t.Session == "" && time.Now().UnixMilli() >= t.expiresMs() {
		u.remove(t.ID)
		return nil, outcome.FinalError(connect.NewError(connect.CodeNotFound, errors.New("the transfer expired; upload it again")))
	}
	return t, nil
}

func (t *transfer) expiresMs() int64 {
	if t.artifactID() == "" {
		return t.UpdatedMs + partialTTL.Milliseconds()
	}
	return t.CompletedMs + unusedTTL.Milliseconds()
}

func (u *uploads) save(t *transfer) error {
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	sync := u.syncDir
	if sync == nil {
		sync = syncDir
	}
	return writeFileSyncDir(u.partial(t.ID)+".json", b, sync)
}

func validHexID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && strings.ToLower(id) == id
}

// imageOwner names who uploads, so that only they can continue and send
// it: the device that signed the command, or this computer. The relay
// rejects unsigned commands before they get here, so any other origin is
// not a device and may not handle images.
func imageOwner(o *pb.Origin) (string, error) {
	switch {
	case o == nil || o.Kind == pb.OriginKind_ORIGIN_KIND_LOCAL:
		return "local", nil
	case o.Kind == pb.OriginKind_ORIGIN_KIND_CLIENT && o.DeviceId != "":
		return o.DeviceId, nil
	}
	return "", outcome.FinalError(connect.NewError(connect.CodePermissionDenied, errors.New("images need commands signed by the device; update the client")))
}

func (u *uploads) owned(t *transfer, device string) error {
	if t.Device != device {
		return outcome.FinalError(connect.NewError(connect.CodePermissionDenied, errors.New("the transfer belongs to another device")))
	}
	return nil
}

func isAllZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func (u *uploads) begin(req *pb.BeginBlobWriteRequest, device string) (*pb.BlobWriteStatus, error) {
	return u.beginContext(context.Background(), req, device)
}

func (u *uploads) beginContext(ctx context.Context, req *pb.BeginBlobWriteRequest, device string) (*pb.BlobWriteStatus, error) {
	if !u.usable() {
		return nil, outcome.FinalError(connect.NewError(connect.CodeFailedPrecondition, errors.New("the remote-agent folder's path has spaces, which the CLIs do not take in image paths")))
	}
	if req == nil || !validHexID(req.TransferId) {
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("a transfer ID is 32 hex digits")))
	}
	if len(req.Sha256) != sha256.Size {
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("sha256 must be 32 bytes")))
	}
	if req.Target == nil {
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("target is required")))
	}
	var (
		fileName string
		format   pb.ImageFormat
		wantKind pb.BlobKind
	)
	switch tk := req.Target.Target.(type) {
	case *pb.BlobWriteTarget_AttachmentImage:
		wantKind = pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE
		format = tk.AttachmentImage.GetFormat()
		if imageproc.Ext(format) == "" {
			return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("the format must be PNG, JPEG, WebP or GIF")))
		}
		if req.TotalBytes <= 0 {
			return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("an image must be 1 to %d bytes", maxUploadBytes)))
		}
		if req.TotalBytes > maxUploadBytes {
			return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("an image must not exceed 20 MiB")))
		}
	case *pb.BlobWriteTarget_AttachmentFile:
		wantKind = pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE
		fileName = tk.AttachmentFile.GetFileName()
		if fileName == "" || !utf8.ValidString(fileName) || len(fileName) > 255 {
			return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("file_name must be 1 to 255 UTF-8 bytes")))
		}
		if req.TotalBytes < 0 || req.TotalBytes > maxFileUploadBytes {
			return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("a file must be 0 to %d bytes", maxFileUploadBytes)))
		}
	default:
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("target is required")))
	}
	pins := u.protectedSessions()
	if err := u.mu.LockContext(ctx); err != nil {
		return nil, err
	}
	defer u.mu.Unlock()
	if t, err := u.load(req.TransferId); err == nil {
		if err := u.owned(t, device); err != nil {
			return nil, err
		}
		if t.Deleting {
			if err := u.deleteUpload(t); err != nil {
				return nil, err
			}
			return nil, outcome.FinalError(connect.NewError(connect.CodeNotFound, errors.New("the transfer was deleted; begin a new transfer")))
		}
		if t.kind() != wantKind || t.FileName != fileName || t.Format != format || t.Total != req.TotalBytes || !bytes.Equal(t.SHA256, req.Sha256) {
			return nil, outcome.FinalError(connect.NewError(connect.CodeAlreadyExists, errors.New("the transfer exists with other parameters")))
		}
		return t.status(), nil
	} else if connect.CodeOf(err) != connect.CodeNotFound {
		return nil, err
	}
	u.gcLocked(time.Now())
	if err := u.makeRoom(req.TotalBytes+1024, pins); err != nil {
		return nil, err
	}
	for _, d := range []string{filepath.Join(u.dir, "partial"), filepath.Join(u.dir, "pending")} {
		if err := u.stepContext(ctx, "begin-directory", func() error { return u.mkdirUploadDir(d) }); err != nil {
			return nil, err
		}
	}
	t := &transfer{Generation: newID(16), FileName: fileName, ID: req.TransferId, Device: device, Format: format, Total: req.TotalBytes, SHA256: req.Sha256, UpdatedMs: time.Now().UnixMilli()}
	if fileName != "" {
		t.SafeName = safeFileName(fileName)
	}
	var f *os.File
	if err := u.stepContext(ctx, "begin-create", func() error {
		var err error
		f, err = os.OpenFile(u.partial(t.ID)+".part", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		return err
	}); err != nil {
		return nil, err
	}
	defer f.Close()
	if err := u.stepContext(ctx, "begin-bytes", f.Sync); err != nil {
		return nil, err
	}
	if err := u.stepContext(ctx, "begin-record", func() error { return u.save(t) }); err != nil {
		return nil, err
	}
	return t.status(), nil
}

func (u *uploads) writeChunk(req *pb.WriteBlobChunkRequest, device string) (*pb.BlobWriteStatus, error) {
	return u.writeChunkContext(context.Background(), req, device)
}

func (u *uploads) writeChunkContext(ctx context.Context, req *pb.WriteBlobChunkRequest, device string) (*pb.BlobWriteStatus, error) {
	if req == nil {
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("request is required")))
	}
	if req.Kind != pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE && req.Kind != pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE {
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("blob kind is required")))
	}
	if len(req.Data) != blobChunkBytes {
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("a chunk must be exactly %d bytes", blobChunkBytes)))
	}
	if err := u.mu.LockContext(ctx); err != nil {
		return nil, err
	}
	defer u.mu.Unlock()
	t, err := u.load(req.TransferId)
	if err != nil {
		return nil, err
	}
	if err := u.owned(t, device); err != nil {
		return nil, err
	}
	if t.Deleting {
		return nil, outcome.FinalError(connect.NewError(connect.CodeNotFound, errors.New("the transfer is being deleted")))
	}
	if req.Kind != t.kind() {
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("chunk kind does not match the transfer target")))
	}
	if req.Offset < 0 || req.Offset%blobChunkBytes != 0 {
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("chunk offset must be a multiple of %d bytes", blobChunkBytes)))
	}
	validOffset := (t.Total == 0 && req.Offset == 0) || (t.Total > 0 && req.Offset < t.Total)
	if t.state() != pb.BlobWriteState_BLOB_WRITE_STATE_RECEIVING {
		if validOffset {
			realLen := min(int64(blobChunkBytes), t.Total-req.Offset)
			if isAllZero(req.Data[realLen:]) {
				return t.status(), nil // a late retry of a chunk of a finished upload
			}
		}
		return nil, outcome.FinalError(connect.NewError(connect.CodeFailedPrecondition, errors.New("the transfer is complete")))
	}
	if !validOffset || req.Offset > t.Persisted {
		return nil, outcome.FinalError(connect.NewError(connect.CodeOutOfRange, fmt.Errorf("the next chunk starts at %d", t.Persisted)))
	}
	realLen := min(int64(blobChunkBytes), t.Total-req.Offset)
	if !isAllZero(req.Data[realLen:]) {
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("chunk padding past remaining bytes must be zero")))
	}
	f, err := os.OpenFile(u.partial(t.ID)+".part", os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// Bytes the daemon has already must be the same: a retried chunk.
	if overlap := min(req.Offset+realLen, t.Persisted) - req.Offset; overlap > 0 {
		have := make([]byte, overlap)
		if _, err := f.ReadAt(have, req.Offset); err != nil {
			return nil, err
		}
		if !bytes.Equal(have, req.Data[:overlap]) {
			return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("the chunk differs from the bytes already received there")))
		}
	}
	if t.Total == 0 {
		t.EmptyChunkDone = true
		t.UpdatedMs = time.Now().UnixMilli()
	} else if req.Offset+realLen > t.Persisted {
		payload := req.Data[t.Persisted-req.Offset : realLen]
		if err := u.stepContext(ctx, "chunk-write", func() error { _, err := f.WriteAt(payload, t.Persisted); return err }); err != nil {
			return nil, err
		}
		if err := u.stepContext(ctx, "chunk-bytes", f.Sync); err != nil {
			return nil, err
		}
		t.Persisted = req.Offset + realLen
		t.UpdatedMs = time.Now().UnixMilli()
	}
	if err := u.stepContext(ctx, "chunk-record", func() error { return u.save(t) }); err != nil {
		return nil, err
	}
	return t.status(), nil
}

func (u *uploads) commit(id, device string) (*pb.BlobWriteStatus, error) {
	return u.commitContext(context.Background(), id, device)
}

func (u *uploads) commitContext(ctx context.Context, id, device string) (*pb.BlobWriteStatus, error) {
	pins := u.protectedSessions()
	if err := u.mu.LockContext(ctx); err != nil {
		return nil, err
	}
	locked := true
	unlock := func() {
		if locked {
			locked = false
			u.mu.Unlock()
		}
	}
	defer unlock()

	t, err := u.load(id)
	if err != nil {
		return nil, err
	}
	if err := u.owned(t, device); err != nil {
		return nil, err
	}
	if t.Deleting {
		return nil, outcome.FinalError(connect.NewError(connect.CodeNotFound, errors.New("the transfer is being deleted")))
	}
	if t.state() != pb.BlobWriteState_BLOB_WRITE_STATE_RECEIVING {
		if t.artifactID() != "" {
			return u.durableFileStatus(t)
		}
		return t.status(), nil
	}
	if t.Persisted != t.Total || (t.Total == 0 && !t.EmptyChunkDone) {
		return nil, outcome.FinalError(connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("only %d of %d bytes arrived", t.Persisted, t.Total)))
	}
	return u.commitStreamingLocked(ctx, t, pins, &locked)
}

func (u *uploads) abort(id, device string) error {
	return u.abortContext(context.Background(), id, device)
}

func (u *uploads) abortContext(ctx context.Context, id, device string) error {
	if err := u.mu.LockContext(ctx); err != nil {
		return err
	}
	defer u.mu.Unlock()
	t, err := u.load(id)
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	if err := u.owned(t, device); err != nil {
		return err
	}
	if t.Session != "" {
		return outcome.FinalError(connect.NewError(connect.CodeFailedPrecondition, errors.New("a message already uses the image")))
	}
	return u.deleteUpload(t)
}

// remove deletes a transfer and its files. Callers hold u.mu.
func (u *uploads) remove(id string) {
	b, err := os.ReadFile(u.partial(id) + ".json")
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		return
	}
	t := &transfer{}
	if json.Unmarshal(b, t) != nil {
		// A corrupt record has no trustworthy byte path; its orphans are swept.
		t = &transfer{ID: id}
	}
	if err := u.deleteUpload(t); err != nil {
		slog.Error("remove upload", "err", errClass(err))
	}
}

// byImage finds the transfer that produced an image. Callers hold u.mu.
func (u *uploads) byImage(imageID string) *transfer {
	entries, _ := os.ReadDir(filepath.Join(u.dir, "partial"))
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		t, err := u.load(strings.TrimSuffix(e.Name(), ".json"))
		if err == nil && t.ImageID == imageID {
			return t
		}
	}
	return nil
}

// queuedImage is an image of a queued message: its upload ID and file.
type queuedImage struct {
	// Only this take call may undo a new claim. Never persisted in queue.json.
	NewClaim bool   `json:"-"`
	ID       string `json:"id"`
	Path     string `json:"path"`
}

// take moves the images of a message being accepted into the session's
// folder and returns them in order. They must be complete uploads of the
// same device; an image this session already used (a message resent after
// it failed) may be named again. Nothing moves unless all can.
func (u *uploads) take(ids []string, device, sessionID, request string) ([]queuedImage, error) {
	all, err := u.takeUploads(ids, nil, device, sessionID, request)
	return all.Images, err
}

func (u *uploads) check(ids []string, device string) error {
	return u.checkUploads(ids, nil, device)
}

// reconcile finishes moves a crash cut short: an image recorded as a
// session's but still in pending moves into the session's folder. It runs
// when the daemon starts.
func (u *uploads) reconcile() {
	u.mu.Lock()
	defer u.mu.Unlock()
	entries, _ := os.ReadDir(filepath.Join(u.dir, "partial"))
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		t, err := u.load(strings.TrimSuffix(e.Name(), ".json"))
		if err == nil {
			if err := u.recoverUpload(t); err != nil {
				slog.Error("recover upload", "err", errClass(err))
			}
		}
	}
}

// release gives the images a session was sent back to pending, for a
// session whose creation did not finish.
func (u *uploads) release(sessionID string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	entries, err := os.ReadDir(filepath.Join(u.dir, "partial"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var result error
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		t, err := u.load(strings.TrimSuffix(e.Name(), ".json"))
		if err != nil {
			if connect.CodeOf(err) != connect.CodeNotFound {
				result = errors.Join(result, err)
			}
			continue
		}
		if t.Session != sessionID || t.artifactID() == "" {
			continue
		}
		if err := u.startReturn(t); err != nil {
			result = errors.Join(result, err)
		}
	}
	if result == nil {
		_ = os.Remove(filepath.Join(u.sessionDir(sessionID), "files"))
		_ = os.Remove(u.sessionDir(sessionID))
	}
	return result
}

// untake returns images of a message that was not accepted after all to
// the pending folder.
func (u *uploads) untake(imgs []queuedImage, sessionID, request string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, im := range imgs {
		t := u.byImage(im.ID)
		u.untakeClaim(t, im.NewClaim, sessionID, request)
	}
}

// dropSession deletes files and ownership records together. Failed deletes
// retain the records, and periodic GC retries using the exited session's meta.
func (u *uploads) dropSession(sessionID string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.dropSessionLocked(sessionID)
}

func (u *uploads) dropSessionLocked(sessionID string) {
	if sessionID == "" || sessionID == "partial" || sessionID == "pending" || strings.ContainsAny(sessionID, "/.\\") {
		return
	}
	if u.drops == nil {
		u.drops = map[string]uint64{}
	}
	u.drops[sessionID]++
	entries, err := os.ReadDir(filepath.Join(u.dir, "partial"))
	if err != nil && !os.IsNotExist(err) {
		return
	}
	failed := false
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		t, err := u.load(strings.TrimSuffix(e.Name(), ".json"))
		if err != nil {
			if connect.CodeOf(err) != connect.CodeNotFound {
				failed = true
			}
			continue
		}
		if t.Session != sessionID {
			continue
		}
		if t.Returning {
			err = u.returnPending(t)
		} else {
			err = u.deleteUpload(t)
		}
		if err != nil {
			failed = true
			slog.Error("clean session upload", "err", errClass(err))
		}
	}
	// An unresolved return owns bytes here even if session metadata vanished.
	if !failed {
		if err := os.RemoveAll(u.sessionDir(sessionID)); err == nil {
			_ = u.syncUploadDirs(u.dir)
		}
	}
}

// referencedSessions returns every session ID still referenced by a transfer
// record or session upload directory, without mutating disk state.
func (u *uploads) referencedSessions() (map[string]bool, error) {
	if u == nil {
		return nil, nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	out := map[string]bool{}
	entries, err := os.ReadDir(filepath.Join(u.dir, "partial"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(u.dir, "partial", e.Name()))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var t transfer
		if err := json.Unmarshal(b, &t); err != nil {
			return nil, err
		}
		if t.Session != "" {
			out[t.Session] = true
		}
	}
	folders, err := os.ReadDir(u.dir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, e := range folders {
		if !e.IsDir() || e.Name() == "partial" || e.Name() == "pending" {
			continue
		}
		out[e.Name()] = true
	}
	return out, nil
}

// gc keeps used records while the session runs (including retries after a
// day), expires unused uploads, and sweeps files left by interrupted writes.
func (u *uploads) gc(now time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.gcLocked(now)
}

func (u *uploads) gcLocked(now time.Time) {
	entries, err := os.ReadDir(filepath.Join(u.dir, "partial"))
	if err != nil && !os.IsNotExist(err) {
		slog.Error("scan uploads", "err", errClass(err))
		return
	}
	referenced := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") {
			if strings.HasSuffix(name, ".tmp") {
				if fi, e := e.Info(); e == nil && now.Sub(fi.ModTime()) >= partialTTL {
					_ = os.Remove(u.partial(name))
				}
			} else if strings.HasSuffix(name, ".part") {
				if _, err := os.Stat(u.partial(strings.TrimSuffix(name, ".part")) + ".json"); os.IsNotExist(err) {
					_ = os.Remove(u.partial(name))
				}
			}
			continue
		}
		t, err := u.load(strings.TrimSuffix(name, ".json"))
		if err != nil {
			// Corrupt records cannot protect bytes indefinitely. Leave a
			// day to recover them manually before treating them as orphaned.
			if fi, e := e.Info(); e == nil && now.Sub(fi.ModTime()) >= unusedTTL {
				u.remove(strings.TrimSuffix(name, ".json"))
			}
			continue
		}
		// GC runs after session liveness restoration. Check exit metadata
		// before forward recovery so missing bytes/directories cannot prevent
		// an exited record's cleanup. Explicit returns/deletions take priority.
		if !t.Returning && !t.Deleting && t.Session != "" {
			if m, err := loadMeta(u.sessionStateDir(t.Session)); err == nil && m.Exited {
				u.dropSessionLocked(t.Session)
				continue
			}
		}
		if err := u.recoverUpload(t); err != nil {
			if t.artifactID() != "" {
				referenced[strings.Split(t.relativeName(), string(filepath.Separator))[0]] = true
			}
			continue
		}
		if t.Deleting {
			continue
		}
		if t.FileID == "" && t.Session != "" && len(t.Refs) == 0 && !t.Exposed {
			if err := u.removeOriginal(t); err == nil {
				continue
			}
		}
		if t.Session == "" && now.UnixMilli() >= t.expiresMs() {
			u.remove(t.ID)
			continue
		}
		if t.artifactID() != "" {
			referenced[strings.Split(t.relativeName(), string(filepath.Separator))[0]] = true
		}
	}
	pending, _ := os.ReadDir(filepath.Join(u.dir, "pending"))
	for _, e := range pending {
		if referenced[e.Name()] {
			continue
		}
		fi, err := e.Info()
		if err == nil && ((strings.HasSuffix(e.Name(), ".tmp") && now.Sub(fi.ModTime()) >= partialTTL) || now.Sub(fi.ModTime()) >= unusedTTL) {
			if err := os.RemoveAll(u.pending(e.Name())); err != nil {
				slog.Error("remove orphan image", "err", errClass(err))
			}
		}
	}
	stageDir := u.root
	if stageDir == "" {
		stageDir = filepath.Dir(u.dir)
	}
	rootEntries, _ := os.ReadDir(stageDir)
	for _, e := range rootEntries {
		if !strings.HasPrefix(e.Name(), ".upload-clean-") || !strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) >= partialTTL {
			_ = os.Remove(filepath.Join(stageDir, e.Name()))
		}
	}
	// Covers a crash after Exited was saved but before dropSession.
	folders, _ := os.ReadDir(u.dir)
	for _, e := range folders {
		if !e.IsDir() || e.Name() == "partial" || e.Name() == "pending" {
			continue
		}
		m, err := loadMeta(u.sessionStateDir(e.Name()))
		if err == nil && m.Exited {
			u.dropSessionLocked(e.Name())
			continue
		}
		u.sweepShared(e.Name(), now)
		if os.IsNotExist(err) {
			// A failed session creation may have returned files to pending
			// and removed its meta, leaving an empty/orphan directory.
			if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) >= unusedTTL {
				u.dropSessionLocked(e.Name())
			}
		}
	}
}

// room counts disk bytes plus the yet-to-arrive bytes reserved by partial
// uploads. Never evict a live session's originals: Codex may read them again.
// Callers hold u.mu. Counting reservations prevents concurrent uploads from
// all passing a free-space check before their chunks arrive.
func (u *uploads) room(add int64) error {
	var used int64
	err := filepath.WalkDir(u.dir, func(path string, e fs.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !e.Type().IsRegular() {
			return nil
		}
		fi, err := e.Info()
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		used += fi.Size()
		if filepath.Dir(path) == filepath.Join(u.dir, "partial") && strings.HasSuffix(e.Name(), ".json") {
			b, err := os.ReadFile(path)
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			var t transfer
			if json.Unmarshal(b, &t) == nil && t.artifactID() == "" && validHexID(t.ID) {
				var received int64
				if fi, err := os.Stat(u.partial(t.ID) + ".part"); err == nil {
					received = fi.Size()
				} else if !os.IsNotExist(err) {
					return err
				}
				used += max(int64(0), t.Total-received)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	quota := u.quota
	if u.limits != nil {
		quota = u.limits()
	}
	if used+add > quota {
		return outcome.FinalError(connect.NewError(connect.CodeResourceExhausted, errors.New("这台电脑的附件存储已满；请结束不用的会话、等待未使用附件过期或提高限额")))
	}
	return nil
}

// errClass describes an error for the log without the file paths that
// os errors carry.
func errClass(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Op + ": " + pe.Err.Error()
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Op + ": " + le.Err.Error()
	}
	return err.Error()
}

func (u *uploads) sessionStateDir(id string) string { return filepath.Join(u.root, "sessions", id) }
