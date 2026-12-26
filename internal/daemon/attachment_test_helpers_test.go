package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/daemon/attachments"
	"github.com/Lewin671/remote-agent/internal/daemon/settings"
	"google.golang.org/protobuf/encoding/protojson"
)

type uploads = attachments.Uploads

const (
	tid                     = "0123456789abcdef0123456789abcdef"
	imagePending            = attachments.ImagePending
	imageSynced             = attachments.ImageSynced
	imageFailed             = attachments.ImageFailed
	sharedDataName          = attachments.SharedDataName
	sharedRecordName        = attachments.SharedRecordName
	partialTTL              = attachments.PartialTTL
	unusedTTL               = attachments.UnusedTTL
	sharedStagingTTL        = attachments.PartialTTL
	sharedChunkBytes        = attachments.SharedChunkBytes
	maxSharedPerTurn        = attachments.MaxSharedPerTurn
	defaultIdleCloseMinutes = settings.DefaultIdleCloseMinutes
)

var (
	validHexID                = attachments.ValidHexID
	safeFileName              = attachments.SafeFileName
	errCannotDisableLastAgent = settings.ErrCannotDisableLastAgent
)

func newUploads(root string) *uploads { return attachments.New(root, nil) }

func openImageStore(sessionDir string) *imageStore { return attachments.OpenImageStore(sessionDir) }

func composeFiles(text string, files []queuedFile, kind pb.Agent) string {
	return attachments.ComposeFiles(text, files, adapterForKind(kind))
}

func fileMessageText(m *pb.UserMessage) string {
	return attachments.FileMessageText(m, defaultAdapters)
}

type fixedQuotaSessions struct {
	attachmentSessions
	quota int64
}

func (s fixedQuotaSessions) QuotaBytes() int64 { return s.quota }

func setTestUploadQuota(d *Daemon, quota int64) {
	old := d.uploads
	u := attachments.New(d.dir, fixedQuotaSessions{attachmentSessions{d}, quota})
	if old != nil {
		u.TempRoots, u.Home = old.TempRoots, old.Home
	}
	d.uploads = u
}

func writeTestSettings(t *testing.T, d *Daemon, st *pb.DaemonSettings) {
	t.Helper()
	b, err := protojson.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(d.settingsStore.Path(), b); err != nil {
		t.Fatal(err)
	}
	d.settingsStore = settings.New(settingsHost{d})
}

func loadTransferRecord(u *uploads, id string) (*transfer, error) {
	b, err := os.ReadFile(u.PartialPath(id) + ".json")
	if os.IsNotExist(err) {
		return nil, connect.NewError(connect.CodeNotFound, err)
	}
	if err != nil {
		return nil, err
	}
	var tr transfer
	if err := json.Unmarshal(b, &tr); err != nil {
		return nil, err
	}
	return &tr, nil
}

func saveTransferRecord(u *uploads, tr *transfer) error {
	if err := os.MkdirAll(filepath.Join(u.Dir(), "partial"), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(tr)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(u.PartialPath(tr.ID)+".json", b); err != nil {
		return err
	}
	u.ResetIndex()
	return nil
}

func findTransferByImage(u *uploads, imageID string) *transfer {
	entries, _ := os.ReadDir(filepath.Join(u.Dir(), "partial"))
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if tr, err := loadTransferRecord(u, strings.TrimSuffix(e.Name(), ".json")); err == nil && tr.ImageID == imageID {
			return tr
		}
	}
	return nil
}

func findTransferByFile(u *uploads, fileID string) *transfer {
	entries, _ := os.ReadDir(filepath.Join(u.Dir(), "partial"))
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if tr, err := loadTransferRecord(u, strings.TrimSuffix(e.Name(), ".json")); err == nil && tr.FileID == fileID {
			return tr
		}
	}
	return nil
}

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
