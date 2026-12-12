package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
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
	"github.com/Lewin671/remote-agent/internal/protocol"
	"golang.org/x/text/unicode/norm"
)

// safeFileName never exposes a client-chosen path or whitespace to the CLI.
func safeFileName(name string) string {
	name = norm.NFC.String(filepath.Base(name))
	var b strings.Builder
	underscore := false
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) && !strings.ContainsRune("._-+=,", r) {
			r = '_'
		}
		if r == '_' && underscore {
			continue
		}
		b.WriteRune(r)
		underscore = r == '_'
	}
	name = strings.TrimLeft(b.String(), ".-")
	if name == "" {
		return "file"
	}
	if len(name) <= 100 {
		return name
	}
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	_, firstBytes := utf8.DecodeRuneInString(stem)
	ext := utf8Prefix(filepath.Ext(name), 100-firstBytes)
	return utf8Prefix(stem, 100-len(ext)) + ext
}

func utf8Prefix(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func (t *transfer) artifactID() string {
	if t.FileID != "" {
		return t.FileID
	}
	return t.ImageID
}
func (t *transfer) relativeName() string {
	if t.FileID != "" {
		return filepath.Join(t.FileID, t.SafeName)
	}
	return t.ImageID + "." + imageproc.Ext(t.Format)
}
func (t *transfer) sessionPath(u *uploads) string {
	if t.FileID != "" {
		return filepath.Join(u.sessionDir(t.Session), "files", t.relativeName())
	}
	return filepath.Join(u.sessionDir(t.Session), t.relativeName())
}

// syncUploadDirs makes every new directory entry durable, including the
// parent entry that names uploads itself. Tests can fail a specific fsync.
func (u *uploads) syncUploadDirs(dir string) error {
	sync := u.syncDir
	if sync == nil {
		sync = syncDir
	}
	for {
		if err := sync(dir); err != nil {
			return err
		}
		if dir == filepath.Dir(u.dir) {
			return nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return errors.New("upload directory is outside the state root")
		}
		dir = parent
	}
}
func (u *uploads) mkdirUploadDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return u.syncUploadDirs(dir)
}

type boundedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	if b.overflow {
		return origLen, nil
	}
	if b.buf.Len()+len(p) > b.limit {
		keep := b.limit - b.buf.Len()
		if keep > 0 {
			_, _ = b.buf.Write(p[:keep])
		}
		b.overflow = true
		return origLen, nil
	}
	_, _ = b.buf.Write(p)
	return origLen, nil
}

// Caller holds u.mu (*locked == true). Stream .part in 64 KiB chunks, verify
// SHA-256, and (for attachment images) decode, StripMetadata, and stage a
// synced temporary file completely outside u.mu. Then re-acquire u.mu only to
// re-validate !Deleting, Generation, and os.SameFile before atomic rename/link.
func (u *uploads) commitStreamingLocked(ctx context.Context, t *transfer, pins map[string]bool, locked *bool) (*pb.BlobWriteStatus, error) {
	f, err := os.Open(u.partial(t.ID) + ".part")
	if err != nil {
		return nil, err
	}
	// Pin the hashed object through the locked recheck and completion too;
	// the persisted generation remains authoritative even if identities match.
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return nil, err
	}
	snap := *t
	snap.SHA256 = bytes.Clone(t.SHA256)
	hash := u.hashFile
	if hash == nil {
		hash = io.Copy
	}

	*locked = false
	u.mu.Unlock()

	var permit *imageproc.Permit
	if snap.kind() == pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE {
		var perr error
		permit, perr = imageproc.AcquireContext(ctx)
		if perr != nil {
			return nil, perr
		}
		defer permit.Release()
	}

	var tmpPath string
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	var imgBuf boundedBuffer
	var hashDst io.Writer = h
	if snap.kind() == pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE {
		imgBuf.limit = maxUploadBytes
		if snap.Total > 0 && snap.Total <= maxUploadBytes {
			imgBuf.buf.Grow(int(snap.Total))
		}
		hashDst = io.MultiWriter(h, &imgBuf)
	}
	n, hashErr := hash(hashDst, &uploadReader{ctx: ctx, reader: f})

	var (
		badMsg      string
		cleanLen    int
		cleanFormat pb.ImageFormat
		imgW, imgH  int32
	)
	if hashErr == nil {
		if n != snap.Total || imgBuf.overflow || !bytes.Equal(h.Sum(nil), snap.SHA256) {
			badMsg = "the bytes do not match the hash"
		} else if snap.kind() == pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE {
			data := imgBuf.buf.Bytes()
			if imageproc.Sniff(data) != snap.Format {
				badMsg = "the bytes are not the format given"
			} else if img, decodedFmt, err := permit.Decode(data, imageproc.DefaultLimits); err != nil {
				if errors.Is(err, imageproc.ErrTooLarge) {
					badMsg = "the image dimensions are too large"
				} else {
					badMsg = "the image does not decode"
				}
			} else if clean, err := permit.StripDecodedMetadata(data, img, decodedFmt); err != nil {
				if errors.Is(err, imageproc.ErrTooLarge) {
					badMsg = "the image dimensions are too large"
				} else {
					badMsg = "the image's metadata cannot be read"
				}
			} else if len(clean) > maxUploadBytes {
				badMsg = "the cleaned image exceeds 20 MiB"
			} else {
				cleanLen = len(clean)
				cleanFormat = imageproc.Sniff(clean)
				bounds := img.Bounds()
				imgW, imgH = int32(bounds.Dx()), int32(bounds.Dy())
				stageDir := u.root
				if stageDir == "" {
					stageDir = filepath.Dir(u.dir)
				}
				tf, err := os.CreateTemp(stageDir, ".upload-clean-*.tmp")
				if err != nil {
					return nil, err
				}
				tmpPath = tf.Name()
				if _, err := tf.Write(clean); err != nil {
					tf.Close()
					return nil, err
				}
				if err := tf.Sync(); err != nil {
					tf.Close()
					return nil, err
				}
				if err := tf.Close(); err != nil {
					return nil, err
				}
			}
		}
	}

	u.mu.Lock()
	*locked = true

	current, err := u.load(snap.ID)
	if err != nil {
		return nil, err
	}
	if err := u.owned(current, snap.Device); err != nil {
		return nil, err
	}
	// Abort may have committed its intent while hashing, then failed to
	// unlink or sync. Deleting overrides both receiving and completed state.
	if current.Deleting {
		return nil, outcome.FinalError(connect.NewError(connect.CodeNotFound, errors.New("the transfer is being deleted")))
	}
	// Check before the completed fast path: it may belong to a replacement
	// Begin which another Commit already finished while this check ran.
	if current.Generation != snap.Generation {
		return nil, outcome.FinalError(connect.NewError(connect.CodeFailedPrecondition, &protocol.GenerationConflictError{Message: "the transfer changed while its bytes were being checked"}))
	}
	if current.state() != pb.BlobWriteState_BLOB_WRITE_STATE_RECEIVING {
		return u.durableFileStatus(current)
	}
	now, err := os.Stat(u.partial(snap.ID) + ".part")
	if err != nil {
		return nil, err
	}
	if !os.SameFile(before, now) || current.kind() != snap.kind() || current.FileName != snap.FileName || current.Format != snap.Format || current.Total != snap.Total || !bytes.Equal(current.SHA256, snap.SHA256) {
		return nil, outcome.FinalError(connect.NewError(connect.CodeFailedPrecondition, &protocol.GenerationConflictError{Message: "the transfer changed while its bytes were being checked"}))
	}
	if hashErr != nil {
		return nil, hashErr
	}
	if current.Persisted != current.Total || (current.Total == 0 && !current.EmptyChunkDone) {
		badMsg = "the bytes do not match the hash"
	}
	if badMsg != "" {
		u.remove(current.ID)
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New(badMsg)))
	}
	if current.kind() == pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE {
		current.FileID, current.CompletedMs = newID(16), time.Now().UnixMilli()
		return u.commitUpload(current, func(dst string) error {
			return os.Link(u.partial(current.ID)+".part", dst)
		})
	}
	// The original .part goes away after commit; allow only this one
	// bounded extra copy while the cleaned file and its record are saved.
	if err := u.makeRoom(int64(cleanLen)-current.Total+1024, pins); err != nil {
		return nil, err
	}
	current.ImageID, current.Width, current.Height, current.CompletedMs, current.Format = newID(16), imgW, imgH, time.Now().UnixMilli(), cleanFormat
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return u.commitUpload(current, func(dst string) error {
		if err := os.Rename(tmpPath, dst); err != nil {
			return err
		}
		tmpPath = ""
		return nil
	})
}

type queuedFile struct {
	// Ephemeral receipt for acceptance rollback, not session ownership state.
	NewClaim bool   `json:"-"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Path     string `json:"path"`
}
type messageUploads struct {
	Images []queuedImage
	Files  []queuedFile
}

func sentFiles(files []queuedFile) []*pb.SentFile {
	out := make([]*pb.SentFile, 0, len(files))
	for _, f := range files {
		out = append(out, &pb.SentFile{FileId: f.ID, Name: f.Name, SizeBytes: f.Size, Path: f.Path})
	}
	return out
}

func (u *uploads) byFile(id string) *transfer {
	entries, _ := os.ReadDir(filepath.Join(u.dir, "partial"))
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		t, err := u.load(strings.TrimSuffix(e.Name(), ".json"))
		if err == nil && t.FileID == id {
			return t
		}
	}
	return nil
}

// Callers hold u.mu. Validate both lists before claiming or moving anything.
func (u *uploads) selectUploads(imageIDs, fileIDs []string, device, session string) ([]*transfer, error) {
	if len(imageIDs) > maxMessageImages || len(fileIDs) > maxMessageFiles {
		return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, errors.New("a message has at most 6 images and 6 files")))
	}
	var out []*transfer
	seen := map[string]bool{}
	for kind, ids := range [][]string{imageIDs, fileIDs} {
		label := "image"
		if kind == 1 {
			label = "file"
		}
		for _, id := range ids {
			var t *transfer
			if validHexID(id) {
				if kind == 0 {
					t = u.byImage(id)
				} else {
					t = u.byFile(id)
				}
			}
			// A rejected claim may still be returning after an earlier I/O error.
			// Finish that intent before any new acceptance can reuse its session path.
			if t != nil && !t.Deleting && t.Returning && t.Device == device {
				if err := u.returnPending(t); err != nil {
					return nil, err
				}
				var err error
				t, err = u.load(t.ID)
				if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
					return nil, err
				}
			}
			switch {
			case t == nil || t.Deleting || session == "" && t.Session != "":
				return nil, outcome.FinalError(connect.NewError(connect.CodeNotFound, fmt.Errorf("%s %s is not on this machine; upload it again", label, id)))
			case seen[id]:
				return nil, outcome.FinalError(connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("%s %s is named twice", label, id)))
			case t.Device != device:
				return nil, outcome.FinalError(connect.NewError(connect.CodePermissionDenied, fmt.Errorf("%s %s was sent by another device", label, id)))
			case t.Session != "" && t.Session != session:
				return nil, outcome.FinalError(connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("%s %s belongs to another session", label, id)))
			}
			path := u.pending(t.relativeName())
			if t.Session != "" {
				path = t.sessionPath(u)
			}
			if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
				return nil, outcome.FinalError(connect.NewError(connect.CodeNotFound, fmt.Errorf("%s %s is not on this machine; upload it again", label, id)))
			}
			seen[id] = true
			out = append(out, t)
		}
	}
	return out, nil
}
func (u *uploads) checkUploads(images, files []string, device string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	_, err := u.selectUploads(images, files, device, "")
	return err
}
func (u *uploads) takeUploads(images, files []string, device, session, request string) (messageUploads, error) {
	return u.takeUploadsContext(context.Background(), images, files, device, session, request)
}
func (u *uploads) takeUploadsContext(ctx context.Context, images, files []string, device, session, request string) (messageUploads, error) {
	if err := u.mu.LockContext(ctx); err != nil {
		return messageUploads{}, err
	}
	defer u.mu.Unlock()
	out := messageUploads{}
	ts, err := u.selectUploads(images, files, device, session)
	if err != nil {
		return out, err
	}
	// Preserve every pre-call reference, including transfers already owned by
	// this session. A partial failure undoes all refs, not only new claims.
	before := map[*transfer]transfer{}
	for _, t := range ts {
		copy := *t
		copy.Refs = maps.Clone(t.Refs)
		before[t] = copy
	}
	undo := func() {
		for t, old := range before {
			if old.Session == "" && t.Session != "" {
				t.Refs = nil
				// Includes an interrupted claim save or a move not yet renamed.
				// Never overwrite a failed return with the old unowned snapshot.
				if err := u.startReturn(t); err != nil {
					slog.Error("undo upload claim", "err", errClass(err))
				}
			} else {
				*t = old
				_ = u.save(t)
			}
		}
	}
	for _, t := range ts {
		newClaim := t.Session == ""
		if newClaim {
			t.Session = session
			t.Accepted = false
			if err := u.moveUpload(t); err != nil {
				undo()
				return out, err
			}
		}
		if t.Refs == nil {
			t.Refs = map[string]bool{}
		}
		t.Refs[request] = true
		t.AccessMs = time.Now().UnixMilli()
		if err := u.step("claim-reference", func() error { return u.save(t) }); err != nil {
			undo()
			return out, err
		}
		if t.FileID != "" {
			out.Files = append(out.Files, queuedFile{ID: t.FileID, Name: t.SafeName, Size: t.Total, Path: t.sessionPath(u), NewClaim: newClaim})
		} else {
			out.Images = append(out.Images, queuedImage{ID: t.ImageID, Path: t.sessionPath(u), NewClaim: newClaim})
		}
	}
	return out, nil
}

func (u *uploads) untakeFiles(files []queuedFile, session, request string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, f := range files {
		t := u.byFile(f.ID)
		u.untakeClaim(t, f.NewClaim, session, request)
	}
}

// Callers hold u.mu. Only this call's newly claimed, unexposed upload can
// return to pending. Persist that intent before mkdir/rename, so a failure
// leaves recovery able to distinguish rejection from an accepted attachment.
func (u *uploads) untakeClaim(t *transfer, newClaim bool, session, request string) {
	if t == nil || t.Session != session {
		return
	}
	delete(t.Refs, request)
	returning := newClaim && !t.Accepted && len(t.Refs) == 0 && !t.Exposed
	var err error
	if returning {
		err = u.startReturn(t)
	} else {
		err = u.save(t)
	}
	if err != nil {
		slog.Error("return rejected upload", "err", errClass(err))
	}
}

// Recognition is stateless: history, native terminal input and restarted queues
// all use the same exact path rule. Never read arbitrary agent-mentioned files.
func (u *uploads) recognizeFiles(session, text string) []*pb.SentFile {
	root := filepath.Join(u.sessionDir(session), "files") + string(filepath.Separator)
	var out []*pb.SentFile
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		path := fileLinePath(line)
		if !strings.HasPrefix(path, root) || filepath.Clean(path) != path {
			continue
		}
		parts := strings.Split(strings.TrimPrefix(path, root), string(filepath.Separator))
		if len(parts) != 2 || !validHexID(parts[0]) || parts[1] != safeFileName(parts[1]) || seen[path] {
			continue
		}
		size := int64(0)
		if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() {
			size = fi.Size()
		}
		out = append(out, &pb.SentFile{FileId: parts[0], Name: parts[1], SizeBytes: size, Path: path})
		seen[path] = true
	}
	return out
}

func uploadDataPath(root, path, ext string) bool {
	rel, _ := filepath.Rel(root, path)
	parts := strings.Split(rel, string(filepath.Separator))
	return (len(parts) == 4 && (parts[1] == "files" || parts[1] == "shared")) || (len(parts) == 3 && parts[0] == "pending") || ext == ".part" || ext == ".png" || ext == ".jpg" || ext == ".webp" || ext == ".gif"
}
func (in input) messageText() string {
	if len(in.Files) > 0 {
		return in.Composed
	}
	return in.Text
}
func composeFiles(text string, files []queuedFile, kind pb.Agent) string {
	if len(files) == 0 {
		return text
	}
	ag := adapterForKind(kind)
	lines := make([]string, 0, len(files))
	for _, f := range files {
		line := "File: " + f.Path
		if ag != nil {
			line = ag.FileRef(f.Path)
		}
		lines = append(lines, line)
	}
	if text != "" {
		return text + "\n\n" + strings.Join(lines, "\n")
	}
	return strings.Join(lines, "\n")
}
func fileMessageText(m *pb.UserMessage) string {
	lines := strings.Split(m.Text, "\n")
	for _, f := range m.Files {
		for i, line := range lines {
			if fileLinePath(line) == f.Path {
				lines[i] = ""
			}
		}
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}
func (u *uploads) releaseFiles(files []queuedFile, session, request string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, f := range files {
		t := u.byFile(f.ID)
		if t != nil && !t.Returning && !t.Deleting && t.Session == session {
			delete(t.Refs, request)
			t.Accepted = true // Only durable accepted messages release references.
			_ = u.save(t)
		}
	}
}

// Exact forms from native input/history and the current upload composer.
func fileLinePath(line string) string {
	for _, a := range defaultAdapters {
		if path, ok := a.ParseFileRef(line); ok {
			return path
		}
	}
	return strings.TrimPrefix(strings.TrimPrefix(line, "File: "), "@")
}

// Hide File.WriteTo/ReaderFrom optimizations so hashing checks cancellation
// between at most 64 KiB reads, while retaining the pinned file identity.
type uploadReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *uploadReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) > 64<<10 {
		p = p[:64<<10]
	}
	return r.reader.Read(p)
}
