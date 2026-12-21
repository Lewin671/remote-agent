package attachments

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/protocol"
	"google.golang.org/protobuf/proto"
)

func pngWithTextMetadata(t *testing.T, w, h int, c color.RGBA, marker string) []byte {
	t.Helper()
	raw := testPNG(t, w, h, c)
	if len(raw) < 12 {
		t.Fatal("invalid PNG")
	}
	payload := append([]byte("Comment\x00"), []byte(marker)...)
	var chunk bytes.Buffer
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(payload)))
	chunk.Write(lenBuf[:])
	chunk.WriteString("tEXt")
	chunk.Write(payload)
	crc := crc32.NewIEEE()
	crc.Write([]byte("tEXt"))
	crc.Write(payload)
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc.Sum32())
	chunk.Write(crcBuf[:])

	var out bytes.Buffer
	out.Write(raw[:len(raw)-12])
	out.Write(chunk.Bytes())
	out.Write(raw[len(raw)-12:])
	return out.Bytes()
}

func TestFileHashCannotCompleteAnotherBeginGeneration(t *testing.T) {
	t.Parallel()
	for _, completed := range []bool{false, true} {
		name := "receiving-with-identical-inode"
		if completed {
			name = "already-complete"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			u := newTestUploads(root)
			original, replacement := []byte("old!"), []byte("new!")
			sum := sha256.Sum256(original)
			req := &pb.BeginBlobWriteRequest{TransferId: tid, Target: fileTarget("race.bin"), TotalBytes: int64(len(original)), Sha256: sum[:]}
			if _, err := u.Begin(req, "phone"); err != nil {
				t.Fatal(err)
			}
			if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE, Data: padBlobChunk(original)}, "phone"); err != nil {
				t.Fatal(err)
			}
			part := u.partial(tid) + ".part"
			before, err := os.Stat(part)
			if err != nil {
				t.Fatal(err)
			}
			// Deterministically give the replacement the exact original identity,
			// rather than relying on this filesystem actually recycling an inode.
			alias := filepath.Join(t.TempDir(), "original-inode")
			if !completed {
				if err := os.Link(part, alias); err != nil {
					t.Fatal(err)
				}
			}
			hashed, resume := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			u.HashFile = func(w io.Writer, r io.Reader) (int64, error) {
				n, err := io.Copy(w, r)
				if calls.Add(1) == 1 {
					close(hashed)
					<-resume
				}
				return n, err
			}
			type result struct {
				status *pb.BlobWriteStatus
				err    error
			}
			done := make(chan result, 1)
			go func() { st, err := u.Commit(tid, "phone"); done <- result{st, err} }()
			<-hashed
			joined := false
			defer func() {
				if !joined {
					close(resume)
					<-done
				}
			}()
			if err := u.Abort(tid, "phone"); err != nil {
				t.Fatal(err)
			}
			next := proto.Clone(req).(*pb.BeginBlobWriteRequest)
			if completed {
				nextSum := sha256.Sum256(replacement)
				next.Sha256 = nextSum[:]
			}
			if _, err := u.Begin(next, "phone"); err != nil {
				t.Fatal(err)
			}
			if !completed {
				if err := os.Remove(part); err != nil {
					t.Fatal(err)
				}
				if err := os.Link(alias, part); err != nil {
					t.Fatal(err)
				}
				now, err := os.Stat(part)
				if err != nil || !os.SameFile(before, now) {
					t.Fatal("fixture did not preserve original inode identity", err)
				}
			}
			if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE, Data: padBlobChunk(replacement)}, "phone"); err != nil {
				t.Fatal(err)
			}
			var newStatus *pb.BlobWriteStatus
			if completed {
				newStatus, err = u.Commit(tid, "phone")
				if err != nil {
					t.Fatal(err)
				}
			}
			close(resume)
			got := <-done
			joined = true
			var conflict *protocol.GenerationConflictError
			if got.status != nil || !errors.As(got.err, &conflict) || connect.CodeOf(got.err) != connect.CodeFailedPrecondition {
				t.Fatalf("old hash completed replacement generation: status=%v err=%v", got.status, got.err)
			}
			current, err := u.LoadTransfer(tid)
			if err != nil {
				t.Fatal(err)
			}
			path := part
			if completed {
				if current.FileID != newStatus.GetFileId() {
					t.Fatal("stale completion changed the new generation's file ID")
				}
				path = u.pending(current.relativeName())
			} else if current.FileID != "" {
				t.Fatal("unverified replacement gained a completed file ID")
			}
			data, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(data, replacement) {
				t.Fatal("replacement bytes changed", err)
			}
			if !completed {
				u.HashFile = nil
				if _, err := u.Commit(tid, "phone"); connect.CodeOf(err) != connect.CodeInvalidArgument {
					t.Fatal("replacement was not checked against its own hash", err)
				}
			}
		})
	}
}

func TestImageStreamingCommitStripsMetadataWithoutLockAndRejectsGenerationConflict(t *testing.T) {
	t.Parallel()
	const marker = "gps-secret-coordinates-37.7749,-122.4194"

	// 1. Metadata strip + lock-free streaming verification: another upload can
	//    begin while image commit streams .part outside u.mu.
	root := t.TempDir()
	u := newTestUploads(root)
	imgWithMeta := pngWithTextMetadata(t, 16, 12, color.RGBA{R: 12, G: 34, B: 56, A: 255}, marker)
	if !bytes.Contains(imgWithMeta, []byte(marker)) {
		t.Fatal("fixture missing metadata marker")
	}
	sum := sha256.Sum256(imgWithMeta)
	req := &pb.BeginBlobWriteRequest{TransferId: tid, Target: imageTarget(pb.ImageFormat_IMAGE_FORMAT_PNG), TotalBytes: int64(len(imgWithMeta)), Sha256: sum[:]}
	if _, err := u.Begin(req, "phone"); err != nil {
		t.Fatal(err)
	}
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(imgWithMeta)}, "phone"); err != nil {
		t.Fatal(err)
	}
	streaming, release := make(chan struct{}), make(chan struct{})
	u.HashFile = func(w io.Writer, r io.Reader) (int64, error) {
		n, err := io.Copy(w, r)
		close(streaming)
		<-release
		return n, err
	}
	type commitRes struct {
		st  *pb.BlobWriteStatus
		err error
	}
	done := make(chan commitRes, 1)
	go func() { st, err := u.Commit(tid, "phone"); done <- commitRes{st, err} }()
	<-streaming

	// Prove u.mu is NOT held while streaming/decoding: a concurrent Begin succeeds immediately.
	concurrentDone := make(chan error, 1)
	otherID := strings.Repeat("b", 32)
	go func() {
		_, err := u.Begin(&pb.BeginBlobWriteRequest{TransferId: otherID, Target: fileTarget("concurrent.txt"), TotalBytes: 0, Sha256: make([]byte, 32)}, "phone")
		concurrentDone <- err
	}()
	select {
	case err := <-concurrentDone:
		if err != nil {
			close(release)
			<-done
			t.Fatalf("concurrent Begin failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		close(release)
		<-done
		t.Fatal("image CommitBlobWrite held u.mu during streaming")
	}
	close(release)
	got := <-done
	if got.err != nil || got.st.GetImageId() == "" || got.st.Width != 16 || got.st.Height != 12 {
		t.Fatalf("image commit failed: %v %v", got.st, got.err)
	}
	tr, err := u.LoadTransfer(tid)
	if err != nil {
		t.Fatal(err)
	}
	cleaned, err := os.ReadFile(u.pending(tr.relativeName()))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(cleaned, []byte(marker)) {
		t.Fatal("committed image retained PNG text metadata")
	}

	// 2. Concurrent Abort + Begin race during image streaming/decode/StripMetadata
	//    returns GenerationConflictError and cleans up temporary staged bytes.
	raceRoot := t.TempDir()
	ru := newTestUploads(raceRoot)
	img1 := pngWithTextMetadata(t, 12, 8, color.RGBA{R: 100, A: 255}, marker)
	img2 := testPNG(t, 6, 4, color.RGBA{G: 200, A: 255})
	sum1 := sha256.Sum256(img1)
	sum2 := sha256.Sum256(img2)
	req1 := &pb.BeginBlobWriteRequest{TransferId: tid, Target: imageTarget(pb.ImageFormat_IMAGE_FORMAT_PNG), TotalBytes: int64(len(img1)), Sha256: sum1[:]}
	req2 := &pb.BeginBlobWriteRequest{TransferId: tid, Target: imageTarget(pb.ImageFormat_IMAGE_FORMAT_PNG), TotalBytes: int64(len(img2)), Sha256: sum2[:]}
	if _, err := ru.Begin(req1, "phone"); err != nil {
		t.Fatal(err)
	}
	if _, err := ru.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(img1)}, "phone"); err != nil {
		t.Fatal(err)
	}
	imgHashed, imgResume := make(chan struct{}), make(chan struct{})
	var hashCount atomic.Int32
	ru.HashFile = func(w io.Writer, r io.Reader) (int64, error) {
		n, err := io.Copy(w, r)
		if hashCount.Add(1) == 1 {
			close(imgHashed)
			<-imgResume
		}
		return n, err
	}
	raceDone := make(chan commitRes, 1)
	go func() { st, err := ru.Commit(tid, "phone"); raceDone <- commitRes{st, err} }()
	<-imgHashed
	if err := ru.Abort(tid, "phone"); err != nil {
		close(imgResume)
		<-raceDone
		t.Fatal(err)
	}
	if _, err := ru.Begin(req2, "phone"); err != nil {
		close(imgResume)
		<-raceDone
		t.Fatal(err)
	}
	if _, err := ru.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE, Data: padBlobChunk(img2)}, "phone"); err != nil {
		close(imgResume)
		<-raceDone
		t.Fatal(err)
	}
	close(imgResume)
	raceGot := <-raceDone
	var conflict *protocol.GenerationConflictError
	if raceGot.st != nil || !errors.As(raceGot.err, &conflict) || connect.CodeOf(raceGot.err) != connect.CodeFailedPrecondition {
		t.Fatalf("stale image commit did not return generation_conflict: st=%v err=%v", raceGot.st, raceGot.err)
	}
	// Verify no .upload-clean-*.tmp staging files leaked in raceRoot.
	rootEntries, err := os.ReadDir(raceRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range rootEntries {
		if strings.HasPrefix(e.Name(), ".upload-clean-") {
			t.Fatalf("leaked staging temp file: %s", e.Name())
		}
	}
	// And the replacement image commits cleanly with its 6x4 dimensions!
	st2, err := ru.Commit(tid, "phone")
	if err != nil || st2.Width != 6 || st2.Height != 4 {
		t.Fatalf("replacement image commit failed: %v %v", st2, err)
	}
}

func TestRepeatedBeginKeepsActiveHashAndDescriptorThroughCompletion(t *testing.T) {
	root := t.TempDir()
	u := newTestUploads(root)
	data := []byte("same")
	sum := sha256.Sum256(data)
	req := &pb.BeginBlobWriteRequest{TransferId: tid, Target: fileTarget("retry.bin"), TotalBytes: int64(len(data)), Sha256: sum[:]}
	if _, err := u.Begin(req, "phone"); err != nil {
		t.Fatal(err)
	}
	if _, err := u.WriteChunk(&pb.WriteBlobChunkRequest{TransferId: tid, Kind: pb.BlobKind_BLOB_KIND_ATTACHMENT_FILE, Data: padBlobChunk(data)}, "phone"); err != nil {
		t.Fatal(err)
	}
	hashed, resume := make(chan struct{}), make(chan struct{})
	var descriptor *os.File
	u.HashFile = func(w io.Writer, r io.Reader) (int64, error) {
		// Cancellation wraps reads; the pinned descriptor must still outlive commit.
		descriptor = r.(*uploadReader).reader.(*os.File)
		n, err := io.Copy(w, r)
		close(hashed)
		<-resume
		return n, err
	}
	checked := false
	u.BeforeUploadStep = func(stage string) error {
		if stage == "complete-record" {
			checked = true
			_, err := descriptor.Stat()
			return err
		}
		return nil
	}
	done := make(chan error, 1)
	go func() { _, err := u.Commit(tid, "phone"); done <- err }()
	<-hashed
	_, beginErr := u.Begin(proto.Clone(req).(*pb.BeginBlobWriteRequest), "phone")
	close(resume)
	if err := <-done; err != nil {
		t.Fatal("idempotent Begin invalidated active completion or descriptor closed early", err)
	}
	if beginErr != nil {
		t.Fatal(beginErr)
	}
	if !checked {
		t.Fatal("completion did not reach record commit")
	}
	if _, err := descriptor.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Fatal("descriptor leaked after completion")
	}
}
