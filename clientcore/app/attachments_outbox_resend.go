package app

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/attachments"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// startOutboxResend handles Retry / Promote of a message with local attachments directly in Core.
func (c *Core) startOutboxResend(
	ctx *sync.StepContext,
	sid, machineID, sourceReqID, newReqID, msgText string,
	mode v1.SendMode,
	effects *[]*corev1.Effect,
) {
	mgr := c.m.ensureAttachments()
	src := mgr.outbox[sourceReqID]
	store := c.m.ensureSessionStore()
	ui := store.ensureUI(sid)

	if src == nil || len(src.items) == 0 {
		// No local outbox copy available: fail explicitly in the pending tray.
		ui.Outgoing = append(ui.Outgoing, &screens.SessionOutgoingRecord{
			RequestID: newReqID,
			SlotKey:   "send:" + sid + ":" + newReqID,
			Text:      msgText,
			Mode:      mode,
			State:     screens.OutgoingFailed,
			ErrorCode: "failed_precondition",
			ErrorText: text.Msg(text.KeyAttachmentFileMissing),
			CreatedMs: c.m.sync.NowMs(),
		})
		ui.LocalContents[newReqID] = &screens.LocalSentContent{
			RequestID: newReqID,
			Text:      msgText,
			Mode:      mode,
		}
		store.pendingDirty = true
		return
	}
	if machineID == "" {
		machineID = src.machineID
	}

	clones := make([]*attItem, 0, len(src.items))
	hasFiles := false
	hasLocal := false
	for _, it := range src.items {
		if it == nil {
			continue
		}
		if it.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_FILE {
			hasFiles = true
		}
		if !it.remoteOnly && it.hasLocalCopy() {
			hasLocal = true
		}
		cp := it.cloneForSnapshot()
		cp.id = mgr.allocItemID()
		cp.remoteID = ""
		cp.uploadedMachineID = ""
		cp.transferID = ""
		cp.expiresMs = 0
		cp.beginDone = false
		cp.persistedBytes = 0
		cp.progress = 0
		cp.progressPct = 0
		cp.generation = 1
		cp.state = corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_PREPARING
		cp.phase = attPhaseIdle
		clones = append(clones, cp)
	}
	summaries := makeOutboxSummaries(clones)

	recordImmediateFailure := func(errCode string, errText *corev1.Text) {
		c.registerFailedOutboxRecord(sid, machineID, newReqID, msgText, mode, src.original, src.imageIDs, src.fileIDs, clones, effects)
		ui.Outgoing = append(ui.Outgoing, &screens.SessionOutgoingRecord{
			RequestID:        newReqID,
			SlotKey:          "send:" + sid + ":" + newReqID,
			Text:             msgText,
			ImageIDs:         slices.Clone(src.imageIDs),
			FileIDs:          slices.Clone(src.fileIDs),
			Mode:             mode,
			State:            screens.OutgoingFailed,
			ErrorCode:        errCode,
			ErrorText:        errText,
			LocalAttachments: summaries,
			CreatedMs:        c.m.sync.NowMs(),
		})
		ui.LocalContents[newReqID] = &screens.LocalSentContent{
			RequestID:        newReqID,
			Text:             msgText,
			ImageIDs:         slices.Clone(src.imageIDs),
			FileIDs:          slices.Clone(src.fileIDs),
			Mode:             mode,
			LocalAttachments: summaries,
		}
		store.pendingDirty = true
	}

	if !hasLocal {
		recordImmediateFailure("failed_precondition", text.Msg(text.KeyAttachmentFileMissing))
		return
	}
	caps, onlineReady := c.resolveAttachmentCaps(machineID, false)
	if !onlineReady || machineID == "" {
		recordImmediateFailure("unavailable", text.Msg(text.KeyAttachmentDisconnected))
		return
	}
	if hasFiles && !caps.SupportsFiles {
		// Per docs/session-files.md: reject whole resend if computer lacks file_upload.
		recordImmediateFailure("failed_precondition", text.Msg(text.KeyAttachmentUpdateRequired))
		return
	}

	job := &attResendJob{
		sessionID:       sid,
		machineID:       machineID,
		sourceRequestID: sourceReqID,
		newRequestID:    newReqID,
		text:            msgText,
		mode:            mode,
		original:        src.original,
		items:           clones,
		outboxKey:       attachments.OutboxStorageKey(sid, newReqID),
	}
	mgr.resendJobs[newReqID] = job

	// Show in-progress OutgoingSending row in the pending tray while re-uploading!
	ui.Outgoing = append(ui.Outgoing, &screens.SessionOutgoingRecord{
		RequestID:        newReqID,
		SlotKey:          "send:" + sid + ":" + newReqID,
		Text:             msgText,
		ImageIDs:         slices.Clone(src.imageIDs),
		FileIDs:          slices.Clone(src.fileIDs),
		Mode:             mode,
		State:            screens.OutgoingSending,
		LocalAttachments: summaries,
		Resending:        true,
		CreatedMs:        c.m.sync.NowMs(),
	})
	ui.LocalContents[newReqID] = &screens.LocalSentContent{
		RequestID:        newReqID,
		Text:             msgText,
		ImageIDs:         slices.Clone(src.imageIDs),
		FileIDs:          slices.Clone(src.fileIDs),
		Mode:             mode,
		LocalAttachments: summaries,
	}
	store.pendingDirty = true

	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: sid}
	for _, it := range job.items {
		if job.aborted {
			break
		}
		c.startItemPipeline(ctx, attOwnerResend, job.newRequestID, scope, machineID, job.original, it, effects)
	}
	c.pumpAttachmentQueues(ctx, effects)
}

func (c *Core) registerFailedOutboxRecord(
	sid, machineID, reqID, msgText string,
	mode v1.SendMode,
	original bool,
	imageIDs, fileIDs []string,
	items []*attItem,
	effects *[]*corev1.Effect,
) {
	mgr := c.m.ensureAttachments()
	if _, exists := mgr.outbox[reqID]; exists {
		return
	}
	snaps := make([]*attItem, 0, len(items))
	for _, it := range items {
		if it != nil {
			cp := it.cloneForSnapshot()
			cp.remoteID = ""
			cp.uploadedMachineID = ""
			cp.transferID = ""
			cp.expiresMs = 0
			snaps = append(snaps, cp)
		}
	}
	outboxKey := attachments.OutboxStorageKey(sid, reqID)
	outRec := &attOutboxRecord{
		sessionID:  sid,
		requestID:  reqID,
		machineID:  machineID,
		text:       msgText,
		mode:       mode,
		original:   original,
		imageIDs:   slices.Clone(imageIDs),
		fileIDs:    slices.Clone(fileIDs),
		items:      snaps,
		createdMs:  c.m.sync.NowMs(),
		storageKey: outboxKey,
		persisted:  false,
	}
	mgr.outbox[reqID] = outRec
	mgr.outboxBySession[sid] = append(mgr.outboxBySession[sid], reqID)
	if mgr.persistOutbox {
		var opID uint64
		c.emitOutboxWrite(sid, machineID, reqID, msgText, mode, original, imageIDs, fileIDs, snaps, attWriteKindFailedResendOutbox, "", &opID, effects)
	}
}

func (c *Core) onFailedResendOutboxWriteResult(meta attWriteOpMeta, ev *corev1.DraftStorageWriteResultEvent, effects *[]*corev1.Effect) {
	mgr := c.m.attachments
	if mgr == nil {
		return
	}
	rec := mgr.outbox[meta.requestID]
	if rec == nil || mgr.forgottenSessions[meta.sessionID] {
		if ev.Ok {
			*effects = append(*effects, makeDraftStorageDeleteEffect(corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_OUTBOX, meta.outboxKey))
		}
		return
	}
	if ev.Ok {
		rec.persisted = true
	}
}

func (c *Core) onResendItemFinished(ctx *sync.StepContext, newReqID string, effects *[]*corev1.Effect) {
	mgr := c.m.attachments
	job := mgr.resendJobs[newReqID]
	if job == nil || job.aborted {
		return
	}
	nowMs := c.m.sync.NowMs()
	var imageIDs, fileIDs []string
	restarted := false
	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: job.sessionID}
	for _, it := range job.items {
		if it == nil {
			return
		}
		if !it.isReadyFor(job.machineID, job.original, nowMs) {
			// A sibling that previously finished READY may have exceeded its staging TTL while
			// another sibling was uploading; reset and restart its pipeline instead of hanging.
			if it.state == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_READY && it.phase == attPhaseIdle {
				c.invalidateItem(ctx, attOwnerResend, job.newRequestID, it, false, effects)
				c.startItemPipeline(ctx, attOwnerResend, job.newRequestID, scope, job.machineID, job.original, it, effects)
				if job.aborted {
					return
				}
				restarted = true
				continue
			}
			if restarted {
				c.pumpAttachmentQueues(ctx, effects)
			}
			return
		}
		if it.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE {
			imageIDs = append(imageIDs, it.remoteID)
		} else {
			fileIDs = append(fileIDs, it.remoteID)
		}
	}
	if restarted {
		c.pumpAttachmentQueues(ctx, effects)
		return
	}
	if mgr.persistOutbox {
		c.emitOutboxWrite(job.sessionID, job.machineID, job.newRequestID, job.text, job.mode, job.original, imageIDs, fileIDs, job.items, attWriteKindResendOutbox, "", &job.writeOpID, effects)
		return
	}
	c.finalizeResendJob(ctx, job, imageIDs, fileIDs, false, effects)
}

func (c *Core) onResendOutboxWriteResult(ctx *sync.StepContext, meta attWriteOpMeta, ev *corev1.DraftStorageWriteResultEvent, effects *[]*corev1.Effect) {
	mgr := c.m.attachments
	job := mgr.resendJobs[meta.requestID]
	if job == nil || job.aborted || job.writeOpID != ev.OpId || mgr.forgottenSessions[meta.sessionID] {
		if ev.Ok {
			*effects = append(*effects, makeDraftStorageDeleteEffect(corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_OUTBOX, meta.outboxKey))
		}
		return
	}
	if !ev.Ok {
		c.onResendItemFailed(ctx, job.newRequestID, nil, attachments.ClassifyStorageErrorText(ev.ErrorKind, false), effects)
		return
	}
	var imageIDs, fileIDs []string
	for _, it := range job.items {
		if it == nil {
			continue
		}
		if it.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE {
			imageIDs = append(imageIDs, it.remoteID)
		} else {
			fileIDs = append(fileIDs, it.remoteID)
		}
	}
	c.finalizeResendJob(ctx, job, imageIDs, fileIDs, true, effects)
}

func (c *Core) finalizeResendJob(ctx *sync.StepContext, job *attResendJob, imageIDs, fileIDs []string, persisted bool, effects *[]*corev1.Effect) {
	mgr := c.m.attachments
	delete(mgr.resendJobs, job.newRequestID)

	// Re-check file_upload capability right before submitting SendRequest.
	caps, _ := c.resolveAttachmentCaps(job.machineID, false)
	if len(fileIDs) > 0 && !caps.SupportsFiles {
		// Preserve outbox record under job.newRequestID so failed row can still be retried or put back!
		outRec := &attOutboxRecord{
			sessionID:  job.sessionID,
			requestID:  job.newRequestID,
			machineID:  job.machineID,
			text:       job.text,
			mode:       job.mode,
			original:   job.original,
			imageIDs:   slices.Clone(imageIDs),
			fileIDs:    slices.Clone(fileIDs),
			items:      job.items,
			createdMs:  c.m.sync.NowMs(),
			storageKey: job.outboxKey,
			persisted:  persisted,
		}
		mgr.outbox[outRec.requestID] = outRec
		mgr.outboxBySession[outRec.sessionID] = append(mgr.outboxBySession[outRec.sessionID], outRec.requestID)
		c.markOutgoingFailed(job.sessionID, job.newRequestID, "failed_precondition", text.Msg(text.KeyAttachmentUpdateRequired))
		return
	}

	outRec := &attOutboxRecord{
		sessionID:  job.sessionID,
		requestID:  job.newRequestID,
		machineID:  job.machineID,
		text:       job.text,
		mode:       job.mode,
		original:   job.original,
		imageIDs:   slices.Clone(imageIDs),
		fileIDs:    slices.Clone(fileIDs),
		items:      job.items,
		createdMs:  c.m.sync.NowMs(),
		storageKey: job.outboxKey,
		persisted:  persisted,
	}
	mgr.outbox[outRec.requestID] = outRec
	mgr.outboxBySession[outRec.sessionID] = append(mgr.outboxBySession[outRec.sessionID], outRec.requestID)
	ownerTag := "outbox:" + outRec.requestID
	for _, it := range outRec.items {
		if it != nil {
			c.protectTransfer(outRec.machineID, it.transferID, ownerTag)
		}
	}
	c.submitSessionSendFromDraft(ctx, outRec.sessionID, outRec.machineID, outRec.requestID, outRec.text, outRec.mode, outRec.imageIDs, outRec.fileIDs, makeOutboxSummaries(outRec.items))
}

// abortResendJob aborts an in-flight Core resend job (canceling commands/timers, emitting AbortBlobWrite,
// and preventing SendRequest submission). When preserveOutbox is true (put-back),
// items are preserved in memory under reqID so the put-back can reuse the local copies; once it has
// completed, normal pruning releases unreferenced local refs.
func (c *Core) abortResendJob(ctx *sync.StepContext, reqID string, preserveOutbox bool, effects *[]*corev1.Effect) bool {
	if c.m.attachments == nil || reqID == "" {
		return false
	}
	mgr := c.m.attachments
	job := mgr.resendJobs[reqID]
	if job == nil {
		return false
	}
	job.aborted = true
	delete(mgr.resendJobs, reqID)
	var imgIDs, fileIDs []string
	if src := mgr.outbox[job.sourceRequestID]; src != nil {
		imgIDs = src.imageIDs
		fileIDs = src.fileIDs
	}
	var refs []string
	for _, it := range job.items {
		if it != nil {
			c.invalidateItem(ctx, attOwnerResend, reqID, it, true, effects)
			refs = append(refs, it.localRefs()...)
		}
	}
	if preserveOutbox {
		if _, exists := mgr.outbox[reqID]; !exists {
			snaps := make([]*attItem, 0, len(job.items))
			for _, it := range job.items {
				if it != nil {
					snaps = append(snaps, it.cloneForSnapshot())
				}
			}
			mgr.outbox[reqID] = &attOutboxRecord{
				sessionID:  job.sessionID,
				requestID:  reqID,
				machineID:  job.machineID,
				text:       job.text,
				mode:       job.mode,
				original:   job.original,
				imageIDs:   slices.Clone(imgIDs),
				fileIDs:    slices.Clone(fileIDs),
				items:      snaps,
				createdMs:  c.m.sync.NowMs(),
				storageKey: job.outboxKey,
				persisted:  false,
			}
			mgr.outboxBySession[job.sessionID] = append(mgr.outboxBySession[job.sessionID], reqID)
		}
	} else {
		c.emitUnreferencedLocalReleases(refs, effects)
	}
	c.pumpAttachmentQueues(ctx, effects)
	return true
}

func (c *Core) onResendItemFailed(ctx *sync.StepContext, newReqID string, problem *corev1.ImageProblemView, fileErr *corev1.Text, effects *[]*corev1.Effect) {
	mgr := c.m.attachments
	job := mgr.resendJobs[newReqID]
	if job == nil || job.aborted {
		return
	}
	job.aborted = true
	delete(mgr.resendJobs, newReqID)
	var imgIDs, fileIDs []string
	if src := mgr.outbox[job.sourceRequestID]; src != nil {
		imgIDs = src.imageIDs
		fileIDs = src.fileIDs
	}
	for _, it := range job.items {
		if it != nil {
			c.invalidateItem(ctx, attOwnerResend, newReqID, it, true, effects)
		}
	}
	// Preserve outbox record under newReqID so the failed row retains local refs and can be retried or put back!
	c.registerFailedOutboxRecord(job.sessionID, job.machineID, job.newRequestID, job.text, job.mode, job.original, imgIDs, fileIDs, job.items, effects)
	errText := fileErr
	if errText == nil && problem != nil {
		errText = problem.Message
	}
	if errText == nil {
		errText = text.Msg(text.KeyAttachmentUploadFailed)
	}
	c.markOutgoingFailed(job.sessionID, job.newRequestID, "upload_failed", errText)
}

func (c *Core) markOutgoingFailed(sid, reqID, errCode string, errText *corev1.Text) {
	store := c.m.ensureSessionStore()
	ui := store.ensureUI(sid)
	for _, og := range ui.Outgoing {
		if og != nil && og.RequestID == reqID {
			og.State = screens.OutgoingFailed
			og.ErrorCode = errCode
			og.ErrorText = errText
			store.pendingDirty = true
			return
		}
	}
}
