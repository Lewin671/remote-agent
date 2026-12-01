package app

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/blobtransfer"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// blobInFlightTracker tracks in-flight blob RPC request IDs and cancels untracked
// read/chunk commands cleanly when an upload item or shared-file entry is paused,
// invalidated, or failed.
type blobInFlightTracker[M any] struct {
	byReq map[string]M
}

func newBlobInFlightTracker[M any]() blobInFlightTracker[M] {
	return blobInFlightTracker[M]{byReq: make(map[string]M)}
}

func (t *blobInFlightTracker[M]) track(activeReqID *string, reqID string, meta M) {
	if reqID == "" {
		return
	}
	if activeReqID != nil {
		*activeReqID = reqID
	}
	t.byReq[reqID] = meta
}

func (t *blobInFlightTracker[M]) take(reqID string) (M, bool) {
	var zero M
	if reqID == "" {
		return zero, false
	}
	meta, ok := t.byReq[reqID]
	if ok {
		delete(t.byReq, reqID)
	}
	return meta, ok
}

func (t *blobInFlightTracker[M]) cancel(ctx *sync.StepContext, syncEng *sync.Engine, activeReqID *string) {
	if activeReqID == nil || *activeReqID == "" {
		return
	}
	reqID := *activeReqID
	*activeReqID = ""
	delete(t.byReq, reqID)
	if ctx != nil && syncEng != nil {
		syncEng.CancelCommand(ctx, reqID)
	}
}

func (t *blobInFlightTracker[M]) clear() {
	clear(t.byReq)
}

func enterBlobReconnectWait(
	ctx *sync.StepContext,
	syncEng *sync.Engine,
	win *blobtransfer.ReconnectWindow,
	online bool,
	timerKind corev1.TimerKind,
	timerKey string,
) {
	delay := win.Enter(syncEng.MonoMs(), online)
	if ctx != nil {
		syncEng.ScheduleAppTimer(ctx, timerKind, timerKey, delay)
	}
}

func clearBlobReconnectWait(
	ctx *sync.StepContext,
	syncEng *sync.Engine,
	win *blobtransfer.ReconnectWindow,
	timerKind corev1.TimerKind,
	timerKey string,
) {
	wasWaiting := win.Waiting
	win.Clear()
	if wasWaiting && ctx != nil && syncEng != nil && timerKey != "" {
		syncEng.CancelAppTimer(ctx, timerKind, timerKey)
	}
}

func rescheduleOrExpireBlobReconnect(
	ctx *sync.StepContext,
	syncEng *sync.Engine,
	win *blobtransfer.ReconnectWindow,
	timerKind corev1.TimerKind,
	timerKey string,
) bool {
	if rem, ok := win.RemainingDelay(syncEng.MonoMs()); ok {
		if ctx != nil {
			syncEng.ScheduleAppTimer(ctx, timerKind, timerKey, rem)
		}
		return true
	}
	return false
}

func blobKindForAttachment(kind corev1.AttachmentItemKind) v1.BlobKind {
	if kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_FILE {
		return v1.BlobKind_BLOB_KIND_ATTACHMENT_FILE
	}
	return v1.BlobKind_BLOB_KIND_ATTACHMENT_IMAGE
}

func (c *Core) machineBlobChunkBytes(machineID string) uint32 {
	if machineID == "" {
		return 0
	}
	mac := c.m.findMachine(machineID)
	if mac == nil || mac.Meta == nil || mac.Meta.Capabilities == nil {
		return 0
	}
	return mac.Meta.Capabilities.BlobChunkBytes
}
