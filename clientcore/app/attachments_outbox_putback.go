package app

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/attachments"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// canPutBackRequest evaluates put-back preconditions (not restoring, capabilities with put_back=true, per-message limits)
// BEFORE modifying the draft or canceling a server-backed message (docs/session-files.md:9).
func (c *Core) canPutBackRequest(sid, reqID string, imgIDs, fileIDs []string, replaceDraft bool) (*corev1.Text, bool) {
	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: sid}
	d := c.ensureDraftState(scope)
	if d.loadState == draftLoadLoading || d.sending {
		return attachments.RestoreWaitReason(), false
	}

	var outRec *attOutboxRecord
	if c.m.attachments != nil {
		outRec = c.m.attachments.outbox[reqID]
	}

	var cands []*corev1.AttachmentCandidateInput
	if outRec != nil && len(outRec.items) > 0 {
		for _, it := range outRec.items {
			if it == nil {
				continue
			}
			if it.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE {
				cands = append(cands, &corev1.AttachmentCandidateInput{
					Name:      "image.jpg",
					MimeType:  "image/jpeg",
					SizeBytes: it.sizeBytes,
				})
			} else {
				name := it.fileName
				if name == "" {
					name = "file"
				}
				cands = append(cands, &corev1.AttachmentCandidateInput{
					Name:      name,
					MimeType:  it.mimeType,
					SizeBytes: it.sizeBytes,
					ForceFile: true,
				})
			}
		}
	} else {
		for range imgIDs {
			cands = append(cands, &corev1.AttachmentCandidateInput{
				Name:      "image.jpg",
				MimeType:  "image/jpeg",
				SizeBytes: 1,
			})
		}
		for range fileIDs {
			cands = append(cands, &corev1.AttachmentCandidateInput{
				Name:      "file",
				SizeBytes: 0,
				ForceFile: true,
			})
		}
	}
	if len(cands) == 0 {
		return nil, true
	}

	machineID := c.resolveDraftMachineID(d)
	caps, _ := c.resolveAttachmentCaps(machineID, true)
	curImgs, curFiles := d.itemCounts()
	resImgs, resFiles := d.reservedCounts()
	if replaceDraft {
		curImgs, curFiles = 0, 0
	}
	decisions, notice := attachments.EvaluateCandidates(caps, curImgs+resImgs, curFiles+resFiles, cands)
	for _, dec := range decisions {
		if dec != nil && !dec.Accepted {
			reason := notice
			if reason == nil {
				reason = dec.RejectReason
			}
			return reason, false
		}
	}
	return nil, true
}

// applyPutBackToDraft puts a message's text and attachments back into the session draft,
// invalidating all historical remote IDs, starting re-uploads for local copies, marking
// remote-only items failed, and applying the persist-draft-before-delete-outbox (whenKept) barrier.
// When alreadyCanceled is true (server CancelInput already settled) and attachment pre-check fails,
// text is still merged into the draft while the outbox record and a restorable failed tray row are kept
// so the user never loses attachments.
func (c *Core) applyPutBackToDraft(
	ctx *sync.StepContext,
	sid, reqID, restoredText string,
	imgIDs, fileIDs []string,
	alreadyCanceled bool,
	replaceDraft bool,
	effects *[]*corev1.Effect,
) {
	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: sid}
	d := c.ensureDraftState(scope)
	d.activated = true
	mgr := c.m.ensureAttachments()

	if reason, ok := c.canPutBackRequest(sid, reqID, imgIDs, fileIDs, replaceDraft); !ok {
		c.setDraftNotice(ctx, d, reason)
		if alreadyCanceled {
			// Server already canceled the message: never drop content!
			// 1. Merge text into composer right away.
			if restoredText != "" {
				d.text = attachments.MergePutBackText(d.text, restoredText)
				d.textRev++
				if mgr.persistDrafts {
					if d.loadState == draftLoadLoaded {
						c.enqueueDraftWrite(d, effects)
					} else if d.loadState == draftLoadUnloaded || d.loadState == draftLoadFailed {
						c.startDraftLoad(d, effects)
					}
				}
			}
			// 2. Keep outbox record and surface a restorable failed tray row so user can put back attachments later.
			outRec := mgr.outbox[reqID]
			if outRec != nil {
				outRec.text = ""
			}
			if len(imgIDs) > 0 || len(fileIDs) > 0 || (outRec != nil && len(outRec.items) > 0) {
				store := c.m.ensureSessionStore()
				ui := store.ensureUI(sid)
				delete(ui.DismissedInputIDs, reqID)
				var summaries []*corev1.OutboxAttachmentSummary
				var mode v1.SendMode
				if outRec != nil {
					summaries = makeOutboxSummaries(outRec.items)
					mode = outRec.mode
					if len(imgIDs) == 0 {
						imgIDs = outRec.imageIDs
					}
					if len(fileIDs) == 0 {
						fileIDs = outRec.fileIDs
					}
				}
				ui.LocalContents[reqID] = &screens.LocalSentContent{
					RequestID:        reqID,
					Text:             "",
					ImageIDs:         slices.Clone(imgIDs),
					FileIDs:          slices.Clone(fileIDs),
					Mode:             mode,
					LocalAttachments: summaries,
				}
				if !hasOutgoingReq(ui, reqID) {
					ui.Outgoing = append(ui.Outgoing, &screens.SessionOutgoingRecord{
						RequestID:        reqID,
						SlotKey:          "send:" + sid + ":" + reqID,
						Text:             "",
						ImageIDs:         slices.Clone(imgIDs),
						FileIDs:          slices.Clone(fileIDs),
						Mode:             mode,
						State:            screens.OutgoingFailed,
						ErrorCode:        "put_back_deferred",
						ErrorText:        reason,
						LocalAttachments: summaries,
						CreatedMs:        c.m.sync.NowMs(),
					})
				}
				store.pendingDirty = true
			}
		}
		c.markDraftDirty(ctx, d.scope)
		return
	}

	var oldRefs []string
	if replaceDraft {
		// Clear existing draft text & attachments before restoring the pending message.
		for _, oldIt := range d.items {
			if oldIt == nil {
				continue
			}
			c.invalidateItem(ctx, attOwnerDraft, d.key, oldIt, true, effects)
			oldRefs = append(oldRefs, oldIt.localRefs()...)
		}
		d.items = nil
		d.original = false
		d.viewerOpen = false
		d.viewerIndex = 0
		c.setDraftNotice(ctx, d, nil)
		d.text = restoredText
		d.textRev++
	} else if restoredText != "" {
		// 1. Merge text preserving what user already typed.
		d.text = attachments.MergePutBackText(d.text, restoredText)
		d.textRev++
	}

	// 2. Attach items (invalidating all historical remote IDs!).
	outRec := mgr.outbox[reqID]
	machineID := c.resolveDraftMachineID(d)
	existingImgs, _ := d.itemCounts()
	if outRec != nil && len(outRec.items) > 0 {
		if existingImgs == 0 {
			d.original = outRec.original
		}
		for _, srcIt := range outRec.items {
			if srcIt == nil {
				continue
			}
			cp := srcIt.cloneForSnapshot()
			cp.id = mgr.allocItemID()
			// Synchronously invalidate old remote IDs & expiry: MUST re-upload before sending!
			cp.remoteID = ""
			cp.uploadedMachineID = ""
			cp.transferID = ""
			cp.expiresMs = 0
			cp.beginDone = false
			cp.persistedBytes = 0
			cp.progress = 0
			cp.progressPct = 0
			cp.generation = 1
			cp.targetMachineID = machineID
			cp.state = corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_PREPARING
			cp.phase = attPhaseIdle
			if !cp.hasLocalCopy() {
				cp.remoteOnly = true
				c.markItemMissingLocal(cp)
			} else if cp.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE && cp.preparedOriginal != d.original && !cp.hasOriginalSource {
				// Cannot re-prepare into different mode without original source.
				cp.remoteOnly = true
				c.markItemMissingLocal(cp)
			}
			d.items = append(d.items, cp)
		}
	} else {
		// No local outbox copy (e.g., page refresh without persisted outbox or foreign message):
		// add remote-only failed items blocking send until removed/re-selected (docs/session-files.md:66).
		for range imgIDs {
			it := &attItem{
				id:         mgr.allocItemID(),
				kind:       corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE,
				remoteOnly: true,
				generation: 1,
			}
			c.markItemMissingLocal(it)
			d.items = append(d.items, it)
		}
		for range fileIDs {
			it := &attItem{
				id:          mgr.allocItemID(),
				kind:        corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_FILE,
				displayName: "file",
				fileName:    "file",
				remoteOnly:  true,
				generation:  1,
			}
			c.markItemMissingLocal(it)
			d.items = append(d.items, it)
		}
	}

	// 3. Persist updated draft FIRST; only after draft write succeeds do we delete the old Outbox record (whenKept barrier)!
	var targetSeq uint64
	waitingLoad := false
	if mgr.persistDrafts {
		if d.loadState == draftLoadLoaded {
			targetSeq = c.enqueueDraftWrite(d, effects)
		} else {
			waitingLoad = true
			if d.loadState == draftLoadUnloaded || d.loadState == draftLoadFailed {
				c.startDraftLoad(d, effects)
			}
		}
	}
	if len(oldRefs) > 0 {
		c.releaseDraftLocalRefsAfterWrite(d, targetSeq, oldRefs, effects)
	}
	if outRec != nil {
		// Drop from in-memory outbox & release transfer protection; defer disk deletion until draft load+write lands!
		c.removeOutboxFromMemory(outRec)
		if outRec.persisted {
			if waitingLoad {
				d.pendingOutboxDeletes = append(d.pendingOutboxDeletes, pendingDraftWriteBarrier{
					pendingLoad: true,
					outboxKey:   outRec.storageKey,
					sessionID:   outRec.sessionID,
					requestID:   outRec.requestID,
				})
			} else if targetSeq > 0 && d.activeWriteOpID != 0 {
				d.pendingOutboxDeletes = append(d.pendingOutboxDeletes, pendingDraftWriteBarrier{
					writeSeq:  targetSeq,
					outboxKey: outRec.storageKey,
					sessionID: outRec.sessionID,
					requestID: outRec.requestID,
				})
			} else {
				*effects = append(*effects, makeDraftStorageDeleteEffect(corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_OUTBOX, outRec.storageKey))
			}
		}
	}

	// 4. Kick off re-upload for items that have local copies.
	c.startPendingDraftUploads(ctx, d, effects)
	c.pumpAttachmentQueues(ctx, effects)
	c.markDraftDirty(ctx, d.scope)
}

func (c *Core) handleDraftPutBackInput(ctx *sync.StepContext, act *corev1.DraftPutBackInputAction) []*corev1.Effect {
	if act == nil || act.SessionId == "" || act.RequestId == "" {
		return nil
	}
	sid := act.SessionId
	reqID := act.RequestId
	store := c.m.ensureSessionStore()
	ui := store.ensureUI(sid)
	snap := c.m.sync.SessionSnapshot(sid)
	reconcileSessionSnapshot(snap, ui)

	var textStr string
	var imgIDs, fileIDs []string
	if c.m.attachments != nil {
		if outRec := c.m.attachments.outbox[reqID]; outRec != nil {
			textStr = outRec.text
			imgIDs = outRec.imageIDs
			fileIDs = outRec.fileIDs
		}
	}
	if textStr == "" && len(imgIDs) == 0 && len(fileIDs) == 0 {
		if lc := ui.LocalContents[reqID]; lc != nil {
			textStr = lc.Text
			imgIDs = lc.ImageIDs
			fileIDs = lc.FileIDs
		}
	}
	if snap.Projection != nil {
		for _, ip := range snap.Projection.Inputs {
			if ip == nil || ip.RequestId != reqID {
				continue
			}
			if textStr == "" {
				if ip.Accepted != nil && ip.Accepted.Text != "" {
					textStr = ip.Accepted.Text
				} else if ip.Detail != nil {
					textStr = ip.Detail.Text
				}
			}
			if len(imgIDs) == 0 && ip.Accepted != nil {
				imgIDs = ip.Accepted.ImageIds
			}
			if len(fileIDs) == 0 && ip.Accepted != nil {
				for _, f := range ip.Accepted.Files {
					if f != nil && f.FileId != "" {
						fileIDs = append(fileIDs, f.FileId)
					}
				}
			}
		}
	}

	// Pre-check BEFORE removing/dismissing the failed record!
	if reason, ok := c.canPutBackRequest(sid, reqID, imgIDs, fileIDs, false); !ok {
		scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: sid}
		d := c.ensureDraftState(scope)
		c.setDraftNotice(ctx, d, reason)
		c.markDraftDirty(ctx, d.scope)
		return nil
	}

	var effects []*corev1.Effect
	c.clearOutgoingAndSlot(ctx, store, ui, reqID, "", true)
	ui.DismissedInputIDs[reqID] = true
	c.applyPutBackToDraft(ctx, sid, reqID, textStr, imgIDs, fileIDs, false, false, &effects)
	pruneSessionLocalContents(ui, map[string]bool{}, activeInputSetFromSnap(snap, ui))
	store.pendingDirty = true
	effects = append(effects, mediaEff(&corev1.MediaEffect{Effect: &corev1.MediaEffect_SessionRestoreComposer{
		SessionRestoreComposer: &corev1.SessionRestoreComposerEffect{
			SessionId: sid,
			RequestId: reqID,
		},
	}}),
	)
	return effects
}
