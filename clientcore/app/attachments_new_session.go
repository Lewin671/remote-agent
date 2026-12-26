package app

import (
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	"github.com/Lewin671/remote-agent/shared/outcome"
)

// prepareNewSessionAttachments checks and captures Core-managed draft state for NewSessionSubmit.
// Returns (imageIDs, fileIDs, blocked). Text-only submits are also recorded in
// newSessionStarts so settlement clears only the submitted text revision and preserves edits made
// while CreateSession is in flight.
func (c *Core) prepareNewSessionAttachments(ctx *sync.StepContext, projectKey, machineID, reqID string, effects *[]*corev1.Effect) ([]string, []string, bool) {
	if projectKey == "" {
		return nil, nil, false
	}
	mgr := c.m.ensureAttachments()
	d := mgr.drafts["new:"+projectKey]
	if d == nil {
		prompt := ""
		if nd := c.m.state.NewSessions[projectKey]; nd != nil {
			prompt = nd.Prompt
		}
		mgr.newSessionStarts[projectKey] = &attNewSessionStart{
			projectKey: projectKey,
			requestID:  reqID,
			machineID:  machineID,
			prompt:     prompt,
			promptRev:  0,
		}
		return nil, nil, false
	}
	if d.loadState == draftLoadLoading {
		return nil, nil, true
	}
	if rImg, rFile := d.reservedCounts(); rImg > 0 || rFile > 0 {
		return nil, nil, true
	}
	if len(d.items) == 0 {
		mgr.newSessionStarts[projectKey] = &attNewSessionStart{
			projectKey: projectKey,
			requestID:  reqID,
			machineID:  machineID,
			prompt:     d.text,
			promptRev:  d.textRev,
		}
		return nil, nil, false
	}
	if c.refreshDraftExpiredItems(ctx, d, effects) {
		c.pumpAttachmentQueues(ctx, effects)
		c.markDraftDirty(ctx, d.scope)
		return nil, nil, true
	}
	caps, onlineReady := c.resolveAttachmentCaps(machineID, false)
	if !onlineReady {
		return nil, nil, true
	}
	nowMs := c.m.sync.NowMs()
	var imageIDs, fileIDs, itemIDs []string
	var transfers []attTransferRef
	for _, it := range d.items {
		if it == nil {
			continue
		}
		if !it.isReadyFor(machineID, d.original, nowMs) {
			return nil, nil, true
		}
		itemIDs = append(itemIDs, it.id)
		if it.transferID != "" {
			transfers = append(transfers, attTransferRef{machineID: machineID, transferID: it.transferID})
		}
		if it.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE {
			imageIDs = append(imageIDs, it.remoteID)
		} else {
			fileIDs = append(fileIDs, it.remoteID)
		}
	}
	if len(fileIDs) > 0 && !caps.SupportsFiles {
		c.setDraftNotice(ctx, d, text.Msg(text.KeyAttachmentUpdateRequired))
		c.markDraftDirty(ctx, d.scope)
		return nil, nil, true
	}
	if len(imageIDs) > 0 && !caps.SupportsImages {
		c.setDraftNotice(ctx, d, caps.ImageUploadBlockedReason)
		c.markDraftDirty(ctx, d.scope)
		return nil, nil, true
	}
	if len(imageIDs) > int(caps.MaxImages) {
		c.setDraftNotice(ctx, d, text.Msg(text.KeyAttachmentMaxImages, text.Int("count", int64(caps.MaxImages))))
		c.markDraftDirty(ctx, d.scope)
		return nil, nil, true
	}
	if len(fileIDs) > int(caps.MaxFiles) {
		c.setDraftNotice(ctx, d, text.Msg(text.KeyAttachmentMaxFiles, text.Int("count", int64(caps.MaxFiles))))
		c.markDraftDirty(ctx, d.scope)
		return nil, nil, true
	}
	ownerTag := "start:" + projectKey
	for _, tr := range transfers {
		c.protectTransfer(tr.machineID, tr.transferID, ownerTag)
	}
	c.m.attachments.newSessionStarts[projectKey] = &attNewSessionStart{
		projectKey: projectKey,
		requestID:  reqID,
		machineID:  machineID,
		prompt:     d.text,
		promptRev:  d.textRev,
		itemIDs:    itemIDs,
		transfers:  transfers,
	}
	return imageIDs, fileIDs, false
}

func (c *Core) onNewSessionCreateSettled(projectKey string, sc sync.SettledCommand, effects *[]*corev1.Effect, dirty *sync.DirtyFlags) {
	if c.m.attachments == nil || projectKey == "" {
		return
	}
	mgr := c.m.attachments
	st := mgr.newSessionStarts[projectKey]
	if st == nil {
		return
	}
	if st.requestID != "" && sc.RequestID != "" && st.requestID != sc.RequestID {
		return
	}
	if sc.Category == outcome.Unknown && !sc.Expired {
		// Keep transfers protected while frozen unknown start may be retried!
		return
	}
	delete(mgr.newSessionStarts, projectKey)
	ownerTag := "start:" + projectKey
	for _, tr := range st.transfers {
		c.releaseTransferProtection(tr.machineID, tr.transferID, ownerTag)
	}
	consumed := sc.Category == outcome.Executed && sc.ErrorCode == "" && sc.Result != nil && sc.Result.GetCreateSession() != nil
	if !consumed {
		return
	}

	d := mgr.drafts["new:"+projectKey]
	if d == nil {
		if nd := c.m.state.NewSessions[projectKey]; nd != nil {
			if nd.Prompt == st.prompt {
				nd.Prompt = ""
			}
			nd.AttachmentCount = 0
			nd.AttachmentsMoved = false
		}
		return
	}
	var localEffects []*corev1.Effect
	c.runSyncStep(effects, dirty, func(ctx *sync.StepContext) {
		takenSet := make(map[string]bool, len(st.itemIDs))
		for _, id := range st.itemIDs {
			takenSet[id] = true
		}
		var releaseRefs []string
		draftChanged := false
		kept := d.items[:0]
		for _, it := range d.items {
			if it == nil {
				continue
			}
			if takenSet[it.id] {
				draftChanged = true
				c.invalidateItem(ctx, attOwnerDraft, d.key, it, false, &localEffects)
				releaseRefs = append(releaseRefs, it.localRefs()...)
				continue
			}
			kept = append(kept, it)
		}
		d.items = kept
		if imgs, _ := d.itemCounts(); imgs == 0 {
			d.original = false
			d.viewerOpen = false
			d.viewerIndex = 0
		}
		if d.textRev == st.promptRev && d.text != "" {
			d.text = ""
			d.textRev++
			draftChanged = true
		}
		c.syncNewSessionPromptFromDraft(d)
		c.syncNewSessionAttachmentCount(d)
		c.scheduleDraftExpiryTimer(ctx, d)
		var targetSeq uint64
		if draftChanged && d.loadState == draftLoadLoaded {
			targetSeq = c.enqueueDraftWrite(d, &localEffects)
		}
		c.releaseDraftLocalRefsAfterWrite(d, targetSeq, releaseRefs, &localEffects)
		c.markDraftDirty(ctx, d.scope)
	})
	*effects = append(*effects, localEffects...)
}

func (c *Core) releaseNewSessionStartProtection(projectKey string) {
	if c.m.attachments == nil || projectKey == "" {
		return
	}
	st := c.m.attachments.newSessionStarts[projectKey]
	if st == nil {
		return
	}
	delete(c.m.attachments.newSessionStarts, projectKey)
	ownerTag := "start:" + projectKey
	for _, tr := range st.transfers {
		c.releaseTransferProtection(tr.machineID, tr.transferID, ownerTag)
	}
}
