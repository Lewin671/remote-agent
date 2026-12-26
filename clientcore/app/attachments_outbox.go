package app

import (
	"slices"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/attachments"
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func (c *Core) protectTransfer(machineID, transferID, owner string) {
	if machineID == "" || transferID == "" || owner == "" || c.m.attachments == nil {
		return
	}
	ref := attTransferRef{machineID: machineID, transferID: transferID}
	owners := c.m.attachments.protectedTransfers[ref]
	if owners == nil {
		owners = make(map[string]bool)
		c.m.attachments.protectedTransfers[ref] = owners
	}
	owners[owner] = true
}

func (c *Core) releaseTransferProtection(machineID, transferID, owner string) {
	if machineID == "" || transferID == "" || owner == "" || c.m.attachments == nil {
		return
	}
	ref := attTransferRef{machineID: machineID, transferID: transferID}
	owners := c.m.attachments.protectedTransfers[ref]
	if owners == nil {
		return
	}
	delete(owners, owner)
	if len(owners) == 0 {
		delete(c.m.attachments.protectedTransfers, ref)
	}
}

func (c *Core) isTransferProtected(machineID, transferID string) bool {
	if machineID == "" || transferID == "" || c.m.attachments == nil {
		return false
	}
	return len(c.m.attachments.protectedTransfers[attTransferRef{machineID: machineID, transferID: transferID}]) > 0
}

func (c *Core) handleDraftSendSession(ctx *sync.StepContext, act *corev1.DraftSendSessionAction) []*corev1.Effect {
	if act == nil || act.SessionId == "" {
		return nil
	}
	sid := act.SessionId
	mgr := c.m.ensureAttachments()
	if mgr.forgottenSessions[sid] {
		return nil
	}
	scope := &corev1.DraftScope{
		Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION,
		Id:   sid,
	}
	d := c.ensureDraftState(scope)
	if d.sending || d.loadState == draftLoadLoading {
		return nil
	}
	if rImg, rFile := d.reservedCounts(); rImg > 0 || rFile > 0 {
		return nil
	}

	var effects []*corev1.Effect
	machineID := c.resolveDraftMachineID(d)
	caps, onlineReady := c.resolveAttachmentCaps(machineID, false)
	if !onlineReady || machineID == "" || c.draftSessionExited(d) {
		return nil
	}

	// Refresh any expired attachments right before sending (blocks send and re-uploads).
	if c.refreshDraftExpiredItems(ctx, d, &effects) {
		c.pumpAttachmentQueues(ctx, &effects)
		c.markDraftDirty(ctx, d.scope)
		return effects
	}

	trimmed := strings.TrimSpace(d.text)
	if trimmed == "" && len(d.items) == 0 {
		return nil
	}

	nowMs := c.m.sync.NowMs()
	var (
		imageIDs []string
		fileIDs  []string
		itemIDs  []string
		snaps    []*attItem
	)
	for _, it := range d.items {
		if it == nil {
			continue
		}
		if !it.isReadyFor(machineID, d.original, nowMs) {
			// Still preparing/uploading/paused/failed -> refuse send.
			c.markDraftDirty(ctx, d.scope)
			return effects
		}
		itemIDs = append(itemIDs, it.id)
		snaps = append(snaps, it.cloneForSnapshot())
		if it.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE {
			imageIDs = append(imageIDs, it.remoteID)
		} else {
			fileIDs = append(fileIDs, it.remoteID)
		}
	}

	// Per docs/session-files.md: MUST verify file_upload capability before sending file_ids!
	if len(fileIDs) > 0 && !caps.SupportsFiles {
		n := caps.FileUploadBlockedReason
		if n == nil {
			n = text.Msg(text.KeyAttachmentUpdateRequired)
		}
		c.setDraftNotice(ctx, d, n)
		c.markDraftDirty(ctx, d.scope)
		return effects
	}
	if len(imageIDs) > 0 && !caps.SupportsImages {
		c.setDraftNotice(ctx, d, caps.ImageUploadBlockedReason)
		c.markDraftDirty(ctx, d.scope)
		return effects
	}
	if len(imageIDs) > int(caps.MaxImages) {
		c.setDraftNotice(ctx, d, text.Msg(text.KeyAttachmentMaxImages, text.Int("count", int64(caps.MaxImages))))
		c.markDraftDirty(ctx, d.scope)
		return effects
	}
	if len(fileIDs) > int(caps.MaxFiles) {
		c.setDraftNotice(ctx, d, text.Msg(text.KeyAttachmentMaxFiles, text.Int("count", int64(caps.MaxFiles))))
		c.markDraftDirty(ctx, d.scope)
		return effects
	}

	mode := act.Mode
	if mode == v1.SendMode_SEND_MODE_UNSPECIFIED {
		mode = v1.SendMode_SEND_MODE_STEER
		if c.m.state.RunningSendMode == corev1.RunningSendPreference_RUNNING_SEND_PREFERENCE_QUEUE {
			mode = v1.SendMode_SEND_MODE_QUEUE
		}
	}
	if len(imageIDs) > 0 {
		snap := c.m.sync.SessionSnapshot(sid)
		if snap.Projection != nil && snap.Projection.Running {
			var agent v1.Agent
			if snap.Session != nil && snap.Session.Info != nil {
				agent = snap.Session.Info.Agent
			}
			if lists.AgentInfo(agent).ImagesNeedIdle {
				mode = v1.SendMode_SEND_MODE_QUEUE
			}
		}
	}
	reqID := c.m.sync.NextID(ctx)
	draftText := d.text
	sentText := draftText
	clearSwarm := false
	if c.m.state.SessionUIForFn != nil {
		if ui := c.m.state.SessionUIForFn(sid); ui != nil && ui.Swarm {
			clearSwarm = true
			snap := c.m.sync.SessionSnapshot(sid)
			if snap.Found && snap.Session != nil && lists.SessionAgent(snap.Session) == v1.Agent_AGENT_ANTIGRAVITY && !lists.Exited(snap.Session) && screens.MachineSupportsAgySwarm(c.m.findMachine(snap.Session.MachineID)) {
				sentText = screens.FormatSwarmPrompt(sentText)
			}
		}
	}

	// Text-only send: submit immediately and clear draft text.
	if len(snaps) == 0 {
		c.submitSessionSendFromDraft(ctx, sid, machineID, reqID, sentText, mode, nil, nil, nil)
		if clearSwarm && c.m.state.SessionUIForFn != nil {
			if ui := c.m.state.SessionUIForFn(sid); ui != nil && ui.Swarm {
				ui.Swarm = false
				if c.m.sessions != nil {
					c.m.sessions.pendingDirty = true
				}
			}
		}
		if strings.TrimSpace(d.text) == trimmed {
			d.text = ""
			d.textRev++
		}
		if d.loadState == draftLoadLoaded {
			c.enqueueDraftWrite(d, &effects)
		}
		c.markDraftDirty(ctx, d.scope)
		return effects
	}

	pending := &attPendingSend{
		sessionID:  sid,
		machineID:  machineID,
		requestID:  reqID,
		text:       sentText,
		draftText:  draftText,
		clearSwarm: clearSwarm,
		mode:       mode,
		original:   d.original,
		itemIDs:    itemIDs,
		imageIDs:   imageIDs,
		fileIDs:    fileIDs,
		items:      snaps,
		outboxKey:  attachments.OutboxStorageKey(sid, reqID),
	}

	// Persist Outbox before detaching draft and submitting SendRequest when persist_outbox is enabled.
	if mgr.persistOutbox {
		d.sending = true
		d.pendingSend = pending
		c.emitOutboxWrite(pending.sessionID, pending.machineID, pending.requestID, pending.text, pending.mode, pending.original, pending.imageIDs, pending.fileIDs, pending.items, attWriteKindPreSendOutbox, d.key, &pending.writeOpID, &effects)
		c.markDraftDirty(ctx, d.scope)
		return effects
	}

	// In-memory outbox (persist_outbox == false): commit immediately.
	c.commitSessionSend(ctx, d, pending, false, &effects)
	c.markDraftDirty(ctx, d.scope)
	return effects
}

func (c *Core) emitOutboxWrite(
	sid, machineID, reqID, msgText string,
	mode v1.SendMode,
	original bool,
	imageIDs, fileIDs []string,
	items []*attItem,
	kind attWriteOpKind,
	draftKey string,
	opIDOut *uint64,
	effects *[]*corev1.Effect,
) {
	mgr := c.m.ensureAttachments()
	rec := &corev1.PersistedOutboxRecord{
		SchemaVersion: attachments.PersistedSchemaVersion,
		SessionId:     sid,
		RequestId:     reqID,
		MachineId:     machineID,
		Text:          msgText,
		Mode:          mode,
		Original:      original,
		ImageIds:      slices.Clone(imageIDs),
		FileIds:       slices.Clone(fileIDs),
		CreatedMs:     c.m.sync.NowMs(),
	}
	var refs []string
	for _, it := range items {
		if it == nil {
			continue
		}
		rec.Items = append(rec.Items, it.toPersisted())
		refs = append(refs, it.localRefs()...)
	}
	raw, err := attachments.EncodePersistedOutbox(rec)
	if err != nil {
		return
	}
	outboxKey := attachments.OutboxStorageKey(sid, reqID)
	opID := mgr.allocOpID()
	*opIDOut = opID
	mgr.draftWriteOps[opID] = attWriteOpMeta{
		kind:      kind,
		draftKey:  draftKey,
		sessionID: sid,
		requestID: reqID,
		outboxKey: outboxKey,
	}
	*effects = append(*effects, mediaEff(&corev1.MediaEffect{Effect: &corev1.MediaEffect_DraftStorageWrite{
		DraftStorageWrite: &corev1.DraftStorageWriteEffect{
			OpId:           opID,
			Bucket:         corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_OUTBOX,
			Key:            outboxKey,
			Data:           raw,
			ReferencedRefs: refs,
		},
	}}),
	)
}

func (c *Core) onPreSendOutboxWriteResult(
	ctx *sync.StepContext,
	meta attWriteOpMeta,
	ev *corev1.DraftStorageWriteResultEvent,
	effects *[]*corev1.Effect,
) {
	mgr := c.m.attachments
	d := mgr.drafts[meta.draftKey]
	if d == nil || d.pendingSend == nil || d.pendingSend.writeOpID != ev.OpId || mgr.forgottenSessions[meta.sessionID] {
		// Stale outbox write completed after session forgotten / cleared: delete orphan disk record!
		if ev.Ok {
			*effects = append(*effects, makeDraftStorageDeleteEffect(corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_OUTBOX, meta.outboxKey))
		}
		return
	}
	pending := d.pendingSend
	d.sending = false
	d.pendingSend = nil
	collectPendingRefs := func() []string {
		var refs []string
		for _, snap := range pending.items {
			if snap != nil {
				refs = append(refs, snap.localRefs()...)
			}
		}
		return refs
	}

	if !ev.Ok {
		d.storageError = attachments.ClassifyStorageErrorText(ev.ErrorKind, false)
		c.emitUnreferencedLocalReleases(collectPendingRefs(), effects)
		c.markDraftDirty(ctx, d.scope)
		return
	}

	// Re-check capability, online state, target machine, and exact remoteID/generation/transferID AFTER async outbox write!
	curMachineID := c.resolveDraftMachineID(d)
	caps, onlineReady := c.resolveAttachmentCaps(pending.machineID, false)
	nowMs := c.m.sync.NowMs()
	recheckOK := onlineReady &&
		!c.draftSessionExited(d) &&
		curMachineID == pending.machineID &&
		d.original == pending.original &&
		(len(pending.fileIDs) == 0 || (caps.SupportsFiles && len(pending.fileIDs) <= int(caps.MaxFiles))) &&
		(len(pending.imageIDs) == 0 || (caps.SupportsImages && len(pending.imageIDs) <= int(caps.MaxImages)))
	if recheckOK {
		for _, snap := range pending.items {
			if snap == nil {
				continue
			}
			it := d.findItem(snap.id)
			if it == nil ||
				it.generation != snap.generation ||
				it.remoteID != snap.remoteID ||
				it.transferID != snap.transferID ||
				!it.isReadyFor(pending.machineID, pending.original, nowMs) {
				recheckOK = false
				break
			}
		}
	}
	if !recheckOK {
		// Abort send, delete persisted outbox record, release orphaned pendingSend local refs, refresh expired items if needed.
		*effects = append(*effects, makeDraftStorageDeleteEffect(corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_OUTBOX, pending.outboxKey))
		c.emitUnreferencedLocalReleases(collectPendingRefs(), effects)
		if len(pending.fileIDs) > 0 && !caps.SupportsFiles {
			c.setDraftNotice(ctx, d, text.Msg(text.KeyAttachmentUpdateRequired))
		} else if len(pending.imageIDs) > int(caps.MaxImages) {
			c.setDraftNotice(ctx, d, text.Msg(text.KeyAttachmentMaxImages, text.Int("count", int64(caps.MaxImages))))
		} else if len(pending.fileIDs) > int(caps.MaxFiles) {
			c.setDraftNotice(ctx, d, text.Msg(text.KeyAttachmentMaxFiles, text.Int("count", int64(caps.MaxFiles))))
		}
		c.refreshDraftExpiredItems(ctx, d, effects)
		c.pumpAttachmentQueues(ctx, effects)
		c.markDraftDirty(ctx, d.scope)
		return
	}

	c.commitSessionSend(ctx, d, pending, true, effects)
	c.markDraftDirty(ctx, d.scope)
}

func (c *Core) commitSessionSend(
	ctx *sync.StepContext,
	d *attDraft,
	pending *attPendingSend,
	persisted bool,
	effects *[]*corev1.Effect,
) {
	mgr := c.m.attachments
	// 1. Register Outbox record & protect daemon transfers so draft detach NEVER aborts them.
	outRec := &attOutboxRecord{
		sessionID:  pending.sessionID,
		requestID:  pending.requestID,
		machineID:  pending.machineID,
		text:       pending.text,
		mode:       pending.mode,
		original:   pending.original,
		imageIDs:   slices.Clone(pending.imageIDs),
		fileIDs:    slices.Clone(pending.fileIDs),
		items:      pending.items,
		createdMs:  c.m.sync.NowMs(),
		storageKey: pending.outboxKey,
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

	// 2. Detach ONLY the snapshotted items from draft (preserving anything added while persisting!),
	// WITHOUT aborting transfers.
	takenSet := make(map[string]bool, len(pending.itemIDs))
	for _, id := range pending.itemIDs {
		takenSet[id] = true
	}
	keptItems := d.items[:0]
	for _, it := range d.items {
		if it == nil {
			continue
		}
		if takenSet[it.id] {
			// Invalidate generation so any stray callbacks drop, without aborting daemon transfer!
			c.invalidateItem(ctx, attOwnerDraft, d.key, it, false, effects)
			continue
		}
		keptItems = append(keptItems, it)
	}
	d.items = keptItems
	if imgs, _ := d.itemCounts(); imgs == 0 {
		d.original = false
		d.viewerOpen = false
		d.viewerIndex = 0
	}
	// Race-safe text clear: only clear if user didn't already type a new message while persisting.
	if strings.TrimSpace(d.text) == strings.TrimSpace(pending.draftText) {
		d.text = ""
		d.textRev++
	}
	if pending.clearSwarm && c.m.state.SessionUIForFn != nil {
		if ui := c.m.state.SessionUIForFn(pending.sessionID); ui != nil && ui.Swarm {
			ui.Swarm = false
			if c.m.sessions != nil {
				c.m.sessions.pendingDirty = true
			}
		}
	}
	c.scheduleDraftExpiryTimer(ctx, d)
	if d.loadState == draftLoadLoaded {
		c.enqueueDraftWrite(d, effects)
	}

	// 3. Submit SendRequest via unified Session store & Outgoing!
	summaries := makeOutboxSummaries(outRec.items)
	c.submitSessionSendFromDraft(ctx, outRec.sessionID, outRec.machineID, outRec.requestID, outRec.text, outRec.mode, outRec.imageIDs, outRec.fileIDs, summaries)
}

func makeOutboxSummaries(items []*attItem) []*corev1.OutboxAttachmentSummary {
	if len(items) == 0 {
		return nil
	}
	out := make([]*corev1.OutboxAttachmentSummary, 0, len(items))
	for _, it := range items {
		if it != nil {
			out = append(out, it.toOutboxSummary())
		}
	}
	return out
}

func (c *Core) submitSessionSendFromDraft(
	ctx *sync.StepContext,
	sid, machineID, reqID, msgText string,
	mode v1.SendMode,
	imageIDs, fileIDs []string,
	summaries []*corev1.OutboxAttachmentSummary,
) {
	store := c.m.ensureSessionStore()
	ui := store.ensureUI(sid)
	snap := c.m.sync.SessionSnapshot(sid)
	reconcileSessionSnapshot(snap, ui)
	cmd := &v1.Command{
		ProtocolVersion: sync.PeerVersion,
		Kind: &v1.Command_Send{
			Send: &v1.SendRequest{
				SessionId: sid,
				RequestId: reqID,
				Text:      msgText,
				Mode:      mode,
				ImageIds:  slices.Clone(imageIDs),
				FileIds:   slices.Clone(fileIDs),
			},
		},
	}
	fillObservedPreconditions(cmd, snap, ui)
	slotKey := canonicalSlotKey(cmd, sid, 0)
	c.submitSessionCommandDirect(ctx, store, ui, sid, machineID, slotKey, slotKindSend, "", 0, reqID, cmd)
	if len(summaries) > 0 {
		if lc := ui.LocalContents[reqID]; lc != nil {
			lc.LocalAttachments = summaries
		}
		for _, og := range ui.Outgoing {
			if og != nil && og.RequestID == reqID {
				og.LocalAttachments = summaries
				og.Resending = false
				break
			}
		}
	}
}

func (c *Core) restoreOutboxRecordFromPersisted(rec *corev1.PersistedOutboxRecord, storageKey string) {
	mgr := c.m.ensureAttachments()
	if _, exists := mgr.outbox[rec.RequestId]; exists {
		return
	}
	items := make([]*attItem, 0, len(rec.Items))
	for _, pi := range rec.Items {
		if pi != nil {
			it := attItemFromPersisted(pi)
			mgr.observeItemID(it.id)
			items = append(items, it)
		}
	}
	outRec := &attOutboxRecord{
		sessionID:         rec.SessionId,
		requestID:         rec.RequestId,
		machineID:         rec.MachineId,
		text:              rec.Text,
		mode:              rec.Mode,
		original:          rec.Original,
		imageIDs:          slices.Clone(rec.ImageIds),
		fileIDs:           slices.Clone(rec.FileIds),
		items:             items,
		createdMs:         rec.CreatedMs,
		restoredFromCrash: true,
		storageKey:        storageKey,
		persisted:         true,
	}
	mgr.outbox[outRec.requestID] = outRec
	mgr.outboxBySession[outRec.sessionID] = append(mgr.outboxBySession[outRec.sessionID], outRec.requestID)
	ownerTag := "outbox:" + outRec.requestID
	for _, it := range outRec.items {
		if it != nil {
			c.protectTransfer(outRec.machineID, it.transferID, ownerTag)
		}
	}

	// Unify directly with SessionUIState.Outgoing & LocalContents!
	store := c.m.ensureSessionStore()
	ui := store.ensureUI(outRec.sessionID)
	summaries := makeOutboxSummaries(outRec.items)
	ui.LocalContents[outRec.requestID] = &screens.LocalSentContent{
		RequestID:        outRec.requestID,
		Text:             outRec.text,
		ImageIDs:         slices.Clone(outRec.imageIDs),
		FileIDs:          slices.Clone(outRec.fileIDs),
		Mode:             outRec.mode,
		LocalAttachments: summaries,
	}
	if !hasOutgoingReq(ui, outRec.requestID) {
		ui.Outgoing = append(ui.Outgoing, &screens.SessionOutgoingRecord{
			RequestID:         outRec.requestID,
			SlotKey:           "send:" + outRec.sessionID + ":" + outRec.requestID,
			Text:              outRec.text,
			ImageIDs:          slices.Clone(outRec.imageIDs),
			FileIDs:           slices.Clone(outRec.fileIDs),
			Mode:              outRec.mode,
			State:             screens.OutgoingUnknown,
			ErrorText:         attachments.OutboxRestartedReason(),
			RestoredFromCrash: true,
			LocalAttachments:  summaries,
			CreatedMs:         outRec.createdMs,
		})
	}
}
