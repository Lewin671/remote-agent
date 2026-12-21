package daemon

import (
	"bytes"
	"crypto/sha256"
	"image"
	"image/color"
	"image/png"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/daemon/attachments"
)

type uploads = attachments.Uploads

const (
	tid              = "0123456789abcdef0123456789abcdef"
	imagePending     = attachments.ImagePending
	imageSynced      = attachments.ImageSynced
	imageFailed      = attachments.ImageFailed
	sharedDataName   = attachments.SharedDataName
	sharedRecordName = attachments.SharedRecordName
	sharedStagingTTL = partialTTL
)

var validHexID = attachments.ValidHexID

func newUploads(root string) *uploads { return attachments.New(root, nil) }

func openImageStore(sessionDir string) *imageStore { return attachments.OpenImageStore(sessionDir) }

func testPNG(t *testing.T, w, h int, c color.Color) []byte {
	t.Helper()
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

func imageTarget(format pb.ImageFormat) *pb.BlobWriteTarget {
	return &pb.BlobWriteTarget{Target: &pb.BlobWriteTarget_AttachmentImage{AttachmentImage: &pb.AttachmentImageTarget{Format: format}}}
}

func fileTarget(name string) *pb.BlobWriteTarget {
	return &pb.BlobWriteTarget{Target: &pb.BlobWriteTarget_AttachmentFile{AttachmentFile: &pb.AttachmentFileTarget{FileName: name}}}
}

func padBlobChunk(b []byte) []byte {
	out := make([]byte, blobChunkBytes)
	copy(out, b)
	return out
}

func beginUpload(t *testing.T, u *uploads, data []byte, device string) *pb.BlobWriteStatus {
	t.Helper()
	sum := sha256.Sum256(data)
	st, err := u.Begin(&pb.BeginBlobWriteRequest{TransferId: tid, Target: imageTarget(pb.ImageFormat_IMAGE_FORMAT_PNG), TotalBytes: int64(len(data)), Sha256: sum[:]}, device)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func completeUpload(t *testing.T, u *uploads, device string) *pb.BlobWriteStatus {
	t.Helper()
	data := testPNG(t, 200, 100, color.RGBA{0, 0, 255, 255})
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
