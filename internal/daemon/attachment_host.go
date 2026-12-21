package daemon

import (
	"context"
	"io/fs"
	"os"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/daemon/attachments"
)

type (
	queuedImage    = attachments.QueuedImage
	queuedFile     = attachments.QueuedFile
	messageUploads = attachments.MessageUploads
	ImageToUpload  = attachments.ImageToUpload
	imageStore     = attachments.ImageStore
	transfer       = attachments.Transfer
)

const (
	maxFileUploadBytes     = attachments.MaxFileUploadBytes
	maxMessageFiles        = attachments.MaxMessageFiles
	maxUploadBytes         = attachments.MaxUploadBytes
	blobChunkBytes         = attachments.BlobChunkBytes
	maxUploadChunk         = attachments.MaxUploadChunk
	maxMessageImages       = attachments.MaxMessageImages
	partialTTL             = attachments.PartialTTL
	unusedTTL              = attachments.UnusedTTL
	maxUploadStorage       = attachments.MaxUploadStorage
	defaultImageCacheQuota = attachments.DefaultImageCacheQuota
	maxSharedFileBytes     = attachments.MaxSharedFileBytes
	maxSharedPerTurn       = attachments.MaxSharedPerTurn
	sharedChunkBytes       = attachments.SharedChunkBytes
)

var (
	uploadFormats = attachments.UploadFormats
	imageOwner    = attachments.ImageOwner
	sentFiles     = attachments.SentFiles
	sendFileTool  = attachments.SendFileTool
	sharedFileIDs = attachments.SharedFileIDs
	safeFileName  = attachments.SafeFileName
)

// attachmentSessions adapts Daemon's session core to attachments.Sessions.
type attachmentSessions struct{ d *Daemon }

func (d *Daemon) uploadsMgr() *attachments.Uploads {
	d.uploadsOnce.Do(func() {
		if d.uploads == nil {
			d.uploads = attachments.New(d.dir, attachmentSessions{d})
		}
	})
	return d.uploads
}

func (h attachmentSessions) ProtectedSessions() map[string]bool {
	return h.d.protectedImageSessions()
}

func (h attachmentSessions) QuotaBytes() int64 {
	return h.d.settings().ImageUploadQuotaBytes
}

func (h attachmentSessions) ReserveBytes() int64 {
	return int64(h.d.reserveSize())
}

func (h attachmentSessions) StoragePaused() bool {
	if h.d.diskGuard == nil {
		return false
	}
	return h.d.diskGuard.Paused()
}

func (h attachmentSessions) NoteWriteError(err error) {
	_ = h.d.diskError(err)
}

func (h attachmentSessions) Adapters() []agent.Adapter {
	return defaultAdapters
}

func (h attachmentSessions) HasSession(sessionID string) bool {
	_, err := h.d.exact(sessionID)
	return err == nil
}

func (h attachmentSessions) SendSessionTurn(sessionID string) (string, string, bool) {
	s, err := h.d.exact(sessionID)
	if err != nil {
		return "", "", false
	}
	var cwd, turn string
	var exited bool
	// The turn decides the per-turn limit; read the transcript first so the
	// call counts toward the turn that made it.
	_ = s.withLatestOrCachedContext("send_file", func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		cwd, turn, exited = s.meta.Cwd, s.turnID, s.meta.Exited || s.closing
		return nil
	})
	return cwd, turn, !exited
}

func (d *Daemon) protectedImageSessions() map[string]bool {
	d.mu.Lock()
	ss := make([]*session, 0, len(d.sessions))
	for _, s := range d.sessions {
		ss = append(ss, s)
	}
	d.mu.Unlock()
	pins := map[string]bool{}
	for _, s := range ss {
		s.mu.Lock()
		if s.running || s.meta.Starting || s.driving {
			pins[s.meta.ID] = true
		}
		s.mu.Unlock()
	}
	return pins
}

// capabilities says what this daemon offers that depends on the machine.
func (d *Daemon) capabilities() *pb.MachineCapabilities {
	c := &pb.MachineCapabilities{MachineStatus: true, ScheduledTasks: true, SharedFiles: true, MaxSharedFileBytes: maxSharedFileBytes, BlobChunkBytes: blobChunkBytes, UsageStats: true, CliSwitches: true, SessionSnapshots: true}
	if d.uploadsMgr().Usable() {
		c.ImageUpload = true
		c.FileUpload = true
		c.MaxFileUploadBytes = maxFileUploadBytes
		c.MaxFilesPerMessage = maxMessageFiles
		c.MaxImagesPerMessage = maxMessageImages
		c.MaxUploadBytes = maxUploadBytes
		c.UploadFormats = uploadFormats
	}
	return c
}

func (d *Daemon) imageStorage(clean bool) (*pb.ImageStorageUsage, error) {
	return d.uploadsMgr().Storage(clean)
}

func (d *Daemon) imageStorageSnapshot(ctx context.Context) (*pb.ImageStorageUsage, error) {
	return d.uploadsMgr().UsageSnapshot(ctx)
}

func (d *Daemon) imageStorageSnapshotUsing(ctx context.Context, readDir func(string) ([]os.DirEntry, error), walkDir func(string, fs.WalkDirFunc) error) (*pb.ImageStorageUsage, error) {
	return d.uploadsMgr().UsageSnapshotUsing(ctx, readDir, walkDir)
}

func (d *Daemon) trimImageCache(limit int64) (int64, error) {
	return d.uploadsMgr().TrimImageCache(limit)
}

func (d *Daemon) sendFile(ctx context.Context, sessionID, scope, raw string) (*pb.SharedFile, error) {
	return d.uploadsMgr().SendFile(ctx, sessionID, scope, raw)
}

func (d *Daemon) restoreUploadRefs(s *session, records []*transfer) {
	restoreUploadRefsOn(d.uploadsMgr(), s, records)
}

func restoreUploadRefsOn(u *attachments.Uploads, s *session, records []*transfer) {
	if len(records) == 0 || s.queueLost {
		return
	}
	toRefs := func(list []input) []attachments.RefInput {
		out := make([]attachments.RefInput, 0, len(list))
		for _, in := range list {
			r := attachments.RefInput{RequestID: in.RequestID}
			for _, im := range in.Images {
				r.ImageIDs = append(r.ImageIDs, im.ID)
			}
			for _, f := range in.Files {
				r.FileIDs = append(r.FileIDs, f.ID)
			}
			out = append(out, r)
		}
		return out
	}
	u.RestoreRefs(s.meta.ID, s.queueLost, s.queue.PendingUploads, toRefs(s.queue.Queue), toRefs(s.queue.Held), s.log.Each, records)
}

func composeFiles(text string, files []queuedFile, kind pb.Agent) string {
	return attachments.ComposeFiles(text, files, adapterForKind(kind))
}

func fileMessageText(m *pb.UserMessage) string {
	return attachments.FileMessageText(m, defaultAdapters)
}

func fileLinePath(line string) string {
	return attachments.FileLinePath(line, defaultAdapters)
}
