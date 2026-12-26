package app

import (
	"slices"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/attachments"
	"github.com/Lewin671/remote-agent/clientcore/domain/images"
	"github.com/Lewin671/remote-agent/clientcore/domain/sharedfiles"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func (c *Core) handleDraftStorageListed(ctx *sync.StepContext, ev *corev1.DraftStorageListedEvent) []*corev1.Effect {
	if ev == nil || c.m.attachments == nil {
		return nil
	}
	mgr := c.m.attachments
	if ev.OpId == 0 || mgr.activeListOpID == 0 || ev.OpId != mgr.activeListOpID {
		return nil
	}
	mgr.activeListOpID = 0
	if ev.ErrorKind != corev1.AttachmentIOErrorKind_ATTACHMENT_IO_ERROR_KIND_UNSPECIFIED {
		return nil
	}

	nowMs := c.m.sync.NowMs()
	var effects []*corev1.Effect
	for _, entry := range ev.Entries {
		if entry == nil || entry.Key == "" {
			continue
		}
		if entry.Corrupt {
			effects = append(effects, makeDraftStorageDeleteEffect(entry.Bucket, entry.Key))
			continue
		}
		switch entry.Bucket {
		case corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_OUTBOX:
			rec, ok := attachments.DecodePersistedOutbox(entry.Data)
			if !ok {
				effects = append(effects, makeDraftStorageDeleteEffect(entry.Bucket, entry.Key))
				continue
			}
			if mgr.forgottenSessions[rec.SessionId] {
				effects = append(effects, makeDraftStorageDeleteEffect(entry.Bucket, entry.Key))
				continue
			}
			c.restoreOutboxRecordFromPersisted(rec, entry.Key)
			c.m.ensureSessionStore().pendingDirty = true
		case corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_DRAFT:
			rec, ok := attachments.DecodePersistedDraft(entry.Data)
			if !ok {
				effects = append(effects, makeDraftStorageDeleteEffect(entry.Bucket, entry.Key))
				continue
			}
			if rec.Scope.Kind == corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION && mgr.forgottenSessions[rec.Scope.Id] {
				effects = append(effects, makeDraftStorageDeleteEffect(entry.Bucket, entry.Key))
				continue
			}
			if nowMs > 0 && rec.UpdatedMs > 0 && nowMs-rec.UpdatedMs >= attachments.DraftIdleExpiryMs {
				// 7-day idle draft expiry (docs/session-images.md).
				effects = append(effects, makeDraftStorageDeleteEffect(entry.Bucket, entry.Key))
				continue
			}
			d := c.ensureDraftState(rec.Scope)
			if d != nil && d.loadState != draftLoadLoaded {
				// Only hydrate on startup scan; do NOT eagerly prepare/upload unopened sessions!
				hadPreConfigEdit := d.hasLocalTextEdit
				shouldWrite := hadPreConfigEdit || d.textRev != d.loadStartTextRev || hasPendingLoadOutboxBarriers(d)
				c.hydrateDraftFromPersisted(ctx, d, rec, d.activated, &effects)
				appended := c.flushPendingDraftAppends(d)
				d.activeLoadOpID = 0
				d.storageError = nil
				d.hasLocalTextEdit = false
				if shouldWrite || appended {
					targetSeq := c.enqueueDraftWrite(d, &effects)
					c.bindPendingLoadOutboxBarriers(d, targetSeq, &effects)
				}
				c.markDraftDirty(ctx, d.scope)
			}
		}
	}
	// Any unloaded drafts with queued appends whose key was not on disk are now known absent;
	// mark loaded, apply queued appends, and persist them.
	if len(mgr.drafts) > 0 {
		keys := make([]string, 0, len(mgr.drafts))
		for k := range mgr.drafts {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			d := mgr.drafts[k]
			if d != nil && d.loadState == draftLoadUnloaded && len(d.pendingAppends) > 0 {
				d.loadState = draftLoadLoaded
				if c.flushPendingDraftAppends(d) && mgr.persistDrafts {
					c.enqueueDraftWrite(d, &effects)
				}
				c.markDraftDirty(ctx, d.scope)
			}
		}
	}
	// Garbage-collect orphaned local files only after a clean storage scan (docs/session-images.md:55).
	if len(ev.LocalRefs) > 0 {
		c.emitUnreferencedLocalReleases(ev.LocalRefs, &effects)
	}
	c.pumpAttachmentQueues(ctx, &effects)
	return effects
}

func (c *Core) startDraftLoad(d *attDraft, effects *[]*corev1.Effect) {
	if d == nil {
		return
	}
	mgr := c.m.ensureAttachments()
	opID := mgr.allocOpID()
	d.loadState = draftLoadLoading
	d.activeLoadOpID = opID
	d.loadStartTextRev = d.textRev
	d.storageError = nil
	*effects = append(*effects, mediaEff(&corev1.MediaEffect{Effect: &corev1.MediaEffect_DraftStorageRead{
		DraftStorageRead: &corev1.DraftStorageReadEffect{
			OpId:   opID,
			Bucket: corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_DRAFT,
			Key:    d.key,
		},
	}}),
	)
}

func (c *Core) handleDraftStorageReadResult(ctx *sync.StepContext, ev *corev1.DraftStorageReadResultEvent) []*corev1.Effect {
	if ev == nil || c.m.attachments == nil || ev.OpId == 0 {
		return nil
	}
	mgr := c.m.attachments
	d := mgr.drafts[ev.Key]
	if d == nil {
		for _, cand := range mgr.drafts {
			if cand != nil && cand.activeLoadOpID == ev.OpId {
				d = cand
				break
			}
		}
	}
	if d == nil || d.activeLoadOpID == 0 || d.activeLoadOpID != ev.OpId || d.loadState == draftLoadLoaded {
		return nil
	}
	d.activeLoadOpID = 0
	var effects []*corev1.Effect

	if ev.ErrorKind != corev1.AttachmentIOErrorKind_ATTACHMENT_IO_ERROR_KIND_UNSPECIFIED {
		if ev.ErrorKind == corev1.AttachmentIOErrorKind_ATTACHMENT_IO_ERROR_KIND_CORRUPT_STORE {
			d.loadState = draftLoadLoaded
			appended := c.flushPendingDraftAppends(d)
			effects = append(effects, makeDraftStorageDeleteEffect(corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_DRAFT, d.key))
			if d.textRev != d.loadStartTextRev || appended || hasPendingLoadOutboxBarriers(d) {
				targetSeq := c.enqueueDraftWrite(d, &effects)
				c.bindPendingLoadOutboxBarriers(d, targetSeq, &effects)
			}
			c.markDraftDirty(ctx, d.scope)
			return effects
		}
		d.loadState = draftLoadFailed
		d.storageError = attachments.ClassifyStorageErrorText(ev.ErrorKind, true)
		c.markDraftDirty(ctx, d.scope)
		return effects
	}

	d.storageError = nil
	nowMs := c.m.sync.NowMs()
	if ev.Found && len(ev.Data) > 0 {
		rec, ok := attachments.DecodePersistedDraft(ev.Data)
		if !ok {
			// Legacy or corrupt payload: discard without migration.
			d.loadState = draftLoadLoaded
			effects = append(effects, makeDraftStorageDeleteEffect(corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_DRAFT, d.key))
		} else if nowMs > 0 && rec.UpdatedMs > 0 && nowMs-rec.UpdatedMs >= attachments.DraftIdleExpiryMs {
			// 7-day idle draft expiry.
			d.loadState = draftLoadLoaded
			effects = append(effects, makeDraftStorageDeleteEffect(corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_DRAFT, d.key))
			var staleRefs []string
			for _, pi := range rec.Items {
				if pi != nil {
					staleRefs = append(staleRefs, pi.SourceRef, pi.PreparedRef, pi.ThumbRef)
				}
			}
			c.emitUnreferencedLocalReleases(staleRefs, &effects)
		} else {
			c.hydrateDraftFromPersisted(ctx, d, rec, d.activated, &effects)
		}
	} else {
		d.loadState = draftLoadLoaded
	}

	if d.loadState == draftLoadLoaded {
		appended := c.flushPendingDraftAppends(d)
		if d.textRev != d.loadStartTextRev || d.hasLocalTextEdit || appended || hasPendingLoadOutboxBarriers(d) {
			d.hasLocalTextEdit = false
			targetSeq := c.enqueueDraftWrite(d, &effects)
			c.bindPendingLoadOutboxBarriers(d, targetSeq, &effects)
		}
	}
	c.pumpAttachmentQueues(ctx, &effects)
	c.markDraftDirty(ctx, d.scope)
	return effects
}

func hasPendingLoadOutboxBarriers(d *attDraft) bool {
	if d == nil {
		return false
	}
	for _, b := range d.pendingOutboxDeletes {
		if b.pendingLoad {
			return true
		}
	}
	return false
}

func (c *Core) bindPendingLoadOutboxBarriers(d *attDraft, targetSeq uint64, effects *[]*corev1.Effect) {
	if d == nil || !hasPendingLoadOutboxBarriers(d) {
		return
	}
	for i := range d.pendingOutboxDeletes {
		if d.pendingOutboxDeletes[i].pendingLoad {
			d.pendingOutboxDeletes[i].pendingLoad = false
			d.pendingOutboxDeletes[i].writeSeq = targetSeq
		}
	}
	if d.activeWriteOpID == 0 {
		// Draft write resolved synchronously (e.g. empty draft delete); flush bound barriers now.
		c.flushDraftWriteBarriers(d, targetSeq, effects)
	}
}

func (c *Core) hydrateDraftFromPersisted(ctx *sync.StepContext, d *attDraft, rec *corev1.PersistedDraftRecord, startUploads bool, effects *[]*corev1.Effect) {
	if d == nil || rec == nil {
		return
	}
	userTypedDuringLoad := d.textRev != d.loadStartTextRev || d.hasLocalTextEdit
	if !userTypedDuringLoad {
		if d.text == "" {
			d.text = rec.Text
		} else if rec.Text != "" {
			d.text = attachments.MergePutBackText(rec.Text, d.text)
		}
		c.syncNewSessionPromptFromDraft(d)
	}
	if len(d.items) == 0 {
		mgr := c.m.ensureAttachments()
		d.original = rec.Original
		for _, pi := range rec.Items {
			if pi == nil || pi.ItemId == "" {
				continue
			}
			it := attItemFromPersisted(pi)
			mgr.observeItemID(it.id)
			// Per docs/session-files.md §历史事件与网页: restored items NEVER trust old remote IDs
			// as immediately ready; clear remote ID/expiry and re-validate/re-upload before sending.
			it.remoteID = ""
			it.uploadedMachineID = ""
			it.expiresMs = 0
			it.state = corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_PREPARING
			it.phase = attPhaseIdle
			it.generation = 1
			if !it.hasLocalCopy() {
				it.remoteOnly = true
				c.markItemMissingLocal(it)
			}
			d.items = append(d.items, it)
		}
	}
	d.loadState = draftLoadLoaded
	c.syncNewSessionAttachmentCount(d)
	if startUploads {
		c.startPendingDraftUploads(ctx, d, effects)
	}
}

func (c *Core) settleDraftDebounce(ctx *sync.StepContext, d *attDraft, flush bool, effects *[]*corev1.Effect) {
	if d == nil || !d.writeDebouncePending {
		return
	}
	d.writeDebouncePending = false
	if ctx != nil {
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, draftWriteDebounceTimerPrefix+d.key)
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, draftWriteMaxWaitTimerPrefix+d.key)
	} else {
		c.runSyncStep(effects, nil, func(sc *sync.StepContext) {
			c.m.sync.CancelAppTimer(sc, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, draftWriteDebounceTimerPrefix+d.key)
			c.m.sync.CancelAppTimer(sc, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, draftWriteMaxWaitTimerPrefix+d.key)
		})
	}
	if flush && c.m.attachments != nil && c.m.attachments.persistDrafts && d.loadState == draftLoadLoaded {
		c.enqueueDraftWrite(d, effects)
	}
}

func (c *Core) flushAllDraftDebounces(ctx *sync.StepContext, effects *[]*corev1.Effect) {
	mgr := c.m.attachments
	if mgr == nil {
		return
	}
	var keys []string
	for k, d := range mgr.drafts {
		if d != nil && d.writeDebouncePending {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		c.settleDraftDebounce(ctx, mgr.drafts[k], true, effects)
	}
}

func (c *Core) enqueueDraftWrite(d *attDraft, effects *[]*corev1.Effect) uint64 {
	if d == nil || c.m.attachments == nil || !c.m.attachments.persistDrafts {
		return 0
	}
	c.settleDraftDebounce(nil, d, false, effects)
	d.writeSeq++
	if d.activeWriteOpID != 0 {
		d.dirtyWrite = true
		return d.writeSeq
	}
	c.emitDraftWriteNow(d, effects)
	return d.writeSeq
}

func (c *Core) emitDraftWriteNow(d *attDraft, effects *[]*corev1.Effect) {
	mgr := c.m.ensureAttachments()
	d.dirtyWrite = false
	if d.text == "" && len(d.items) == 0 {
		// Empty draft: delete persisted entry and satisfy any waiting outbox barriers immediately.
		*effects = append(*effects, makeDraftStorageDeleteEffect(corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_DRAFT, d.key))
		c.flushDraftWriteBarriers(d, d.writeSeq, effects)
		return
	}
	rec := &corev1.PersistedDraftRecord{
		SchemaVersion: attachments.PersistedSchemaVersion,
		Scope:         cloneDraftScope(d.scope),
		Text:          d.text,
		Original:      d.original,
		UpdatedMs:     c.m.sync.NowMs(),
	}
	var refs []string
	for _, it := range d.items {
		if it == nil || it.remoteOnly {
			continue
		}
		rec.Items = append(rec.Items, it.toPersisted())
		refs = append(refs, it.localRefs()...)
	}
	raw, err := attachments.EncodePersistedDraft(rec)
	if err != nil {
		return
	}
	opID := mgr.allocOpID()
	d.activeWriteOpID = opID
	mgr.draftWriteOps[opID] = attWriteOpMeta{
		kind:     attWriteKindDraft,
		draftKey: d.key,
		writeSeq: d.writeSeq,
	}
	*effects = append(*effects, mediaEff(&corev1.MediaEffect{Effect: &corev1.MediaEffect_DraftStorageWrite{
		DraftStorageWrite: &corev1.DraftStorageWriteEffect{
			OpId:           opID,
			Bucket:         corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_DRAFT,
			Key:            d.key,
			Data:           raw,
			ReferencedRefs: refs,
		},
	}}),
	)
}

func (c *Core) releaseDraftLocalRefsAfterWrite(d *attDraft, targetSeq uint64, refs []string, effects *[]*corev1.Effect) {
	if len(refs) == 0 {
		return
	}
	if d != nil && targetSeq > 0 && d.activeWriteOpID != 0 {
		d.pendingLocalReleases = append(d.pendingLocalReleases, pendingLocalReleaseBarrier{
			writeSeq: targetSeq,
			refs:     slices.Clone(refs),
		})
		return
	}
	c.emitUnreferencedLocalReleases(refs, effects)
}

func (c *Core) flushDraftWriteBarriers(d *attDraft, settledSeq uint64, effects *[]*corev1.Effect) {
	if d == nil {
		return
	}
	if len(d.pendingOutboxDeletes) > 0 {
		kept := d.pendingOutboxDeletes[:0]
		for _, b := range d.pendingOutboxDeletes {
			if !b.pendingLoad && b.writeSeq <= settledSeq {
				*effects = append(*effects, makeDraftStorageDeleteEffect(corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_OUTBOX, b.outboxKey))
			} else {
				kept = append(kept, b)
			}
		}
		d.pendingOutboxDeletes = kept
	}
	if len(d.pendingLocalReleases) > 0 {
		var releaseCandidates []string
		keptRel := d.pendingLocalReleases[:0]
		for _, r := range d.pendingLocalReleases {
			if r.writeSeq <= settledSeq {
				releaseCandidates = append(releaseCandidates, r.refs...)
			} else {
				keptRel = append(keptRel, r)
			}
		}
		d.pendingLocalReleases = keptRel
		c.emitUnreferencedLocalReleases(releaseCandidates, effects)
	}
}

func (c *Core) handleDraftStorageWriteResult(ctx *sync.StepContext, ev *corev1.DraftStorageWriteResultEvent) []*corev1.Effect {
	if ev == nil || c.m.attachments == nil || ev.OpId == 0 {
		return nil
	}
	mgr := c.m.attachments
	meta, ok := mgr.draftWriteOps[ev.OpId]
	if !ok {
		return nil
	}
	delete(mgr.draftWriteOps, ev.OpId)

	var effects []*corev1.Effect
	switch meta.kind {
	case attWriteKindDraft:
		d := mgr.drafts[meta.draftKey]
		if d == nil || d.activeWriteOpID != ev.OpId {
			return nil
		}
		d.activeWriteOpID = 0
		hadStorageErr := d.storageError != nil
		if !ev.Ok {
			d.storageError = attachments.ClassifyStorageErrorText(ev.ErrorKind, false)
		} else {
			d.storageError = nil
			c.flushDraftWriteBarriers(d, meta.writeSeq, &effects)
		}
		if d.dirtyWrite {
			c.emitDraftWriteNow(d, &effects)
		}
		if !ev.Ok || hadStorageErr {
			c.markDraftDirty(ctx, d.scope)
		}

	case attWriteKindPreSendOutbox:
		c.onPreSendOutboxWriteResult(ctx, meta, ev, &effects)

	case attWriteKindResendOutbox:
		c.onResendOutboxWriteResult(ctx, meta, ev, &effects)

	case attWriteKindFailedResendOutbox:
		c.onFailedResendOutboxWriteResult(meta, ev, &effects)
	}
	return effects
}

func (c *Core) scheduleDraftExpiryTimer(ctx *sync.StepContext, d *attDraft) {
	if d == nil || ctx == nil {
		return
	}
	nowMs := c.m.sync.NowMs()
	machineID := c.resolveDraftMachineID(d)
	if !c.uploadNetworkReady(machineID) || nowMs <= 0 {
		if d.expiryTimerTargetMs != 0 {
			d.expiryTimerTargetMs = 0
			c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_DRAFT_EXPIRY, d.key)
		}
		return
	}
	var earliest int64
	for _, it := range d.items {
		if it != nil && it.isReadyFor(machineID, d.original, nowMs) {
			if earliest == 0 || it.expiresMs < earliest {
				earliest = it.expiresMs
			}
		}
	}
	if earliest == 0 {
		if d.expiryTimerTargetMs != 0 {
			d.expiryTimerTargetMs = 0
			c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_DRAFT_EXPIRY, d.key)
		}
		return
	}
	if d.expiryTimerTargetMs == earliest {
		return
	}
	d.expiryTimerTargetMs = earliest
	delay := earliest - nowMs
	if delay < 1 {
		delay = 1
	}
	c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_DRAFT_EXPIRY, d.key, delay)
}

func (c *Core) handleDraftExpiryTimer(ctx *sync.StepContext, draftKey string) []*corev1.Effect {
	if c.m.attachments == nil || draftKey == "" {
		return nil
	}
	d := c.m.attachments.drafts[draftKey]
	if d == nil {
		return nil
	}
	d.expiryTimerTargetMs = 0
	var effects []*corev1.Effect
	if c.refreshDraftExpiredItems(ctx, d, &effects) {
		c.pumpAttachmentQueues(ctx, &effects)
		c.markDraftDirty(ctx, d.scope)
	}
	c.scheduleDraftExpiryTimer(ctx, d)
	return effects
}

func (c *Core) refreshDraftExpiredItems(ctx *sync.StepContext, d *attDraft, effects *[]*corev1.Effect) bool {
	if d == nil {
		return false
	}
	nowMs := c.m.sync.NowMs()
	if nowMs <= 0 {
		return false
	}
	machineID := c.resolveDraftMachineID(d)
	any := false
	for _, it := range d.items {
		if it == nil || it.state != corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_READY {
			continue
		}
		if it.expiresMs > 0 && it.expiresMs <= nowMs {
			any = true
			c.invalidateItem(ctx, attOwnerDraft, d.key, it, true, effects)
			c.startItemPipeline(ctx, attOwnerDraft, d.key, d.scope, machineID, d.original, it, effects)
		}
	}
	if any {
		c.scheduleDraftExpiryTimer(ctx, d)
	}
	return any
}

func (d *attDraft) findItem(itemID string) *attItem {
	for _, it := range d.items {
		if it != nil && it.id == itemID {
			return it
		}
	}
	return nil
}

func (d *attDraft) canToggleOriginal() bool {
	hasImg := false
	for _, it := range d.items {
		if it != nil && it.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE {
			hasImg = true
			if it.remoteOnly || !it.hasOriginalSource || it.sourceRef == "" {
				return false
			}
		}
	}
	return hasImg
}

func (it *attItem) hasLocalCopy() bool {
	if it == nil {
		return false
	}
	if it.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE {
		return it.sourceRef != "" || (it.hasPrepared && it.preparedRef != "")
	}
	return it.sourceRef != ""
}

func (it *attItem) preparedValid(original bool) bool {
	if it == nil || it.kind != corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE {
		return false
	}
	return it.hasPrepared && it.preparedRef != "" && it.preparedOriginal == original && len(it.sha256) == 32
}

func (it *attItem) isReadyFor(machineID string, draftOriginal bool, nowMs int64) bool {
	if it == nil || it.state != corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_READY {
		return false
	}
	if machineID == "" || it.uploadedMachineID != machineID || it.remoteID == "" {
		return false
	}
	if nowMs > 0 && it.expiresMs > 0 && it.expiresMs <= nowMs {
		return false
	}
	if it.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE && it.preparedOriginal != draftOriginal {
		return false
	}
	return true
}

func (it *attItem) localRefs() []string {
	if it == nil {
		return nil
	}
	var out []string
	if it.sourceRef != "" {
		out = append(out, it.sourceRef)
	}
	if it.preparedRef != "" {
		out = append(out, it.preparedRef)
	}
	if it.thumbRef != "" {
		out = append(out, it.thumbRef)
	}
	return out
}

func (it *attItem) toPersisted() *corev1.PersistedAttachmentItem {
	return &corev1.PersistedAttachmentItem{
		ItemId:            it.id,
		Kind:              it.kind,
		IsVideo:           it.isVideo,
		FileName:          it.fileName,
		MimeType:          it.mimeType,
		SizeBytes:         it.sizeBytes,
		Sha256:            slices.Clone(it.sha256),
		ImageFormat:       it.imageFormat,
		Width:             it.width,
		Height:            it.height,
		PreparedOriginal:  it.preparedOriginal,
		HasOriginalSource: it.hasOriginalSource,
		HasPrepared:       it.hasPrepared,
		SourceRef:         it.sourceRef,
		PreparedRef:       it.preparedRef,
		ThumbRef:          it.thumbRef,
		RemoteId:          it.remoteID,
		TransferId:        it.transferID,
		MachineId:         it.uploadedMachineID,
		ExpiresMs:         it.expiresMs,
		HasDuration:       it.hasDuration,
		DurationMs:        it.durationMs,
	}
}

func attItemFromPersisted(p *corev1.PersistedAttachmentItem) *attItem {
	disp := sharedfiles.SanitizeFileName(p.FileName)
	if strings.TrimSpace(p.FileName) == "" {
		disp = ""
	}
	return &attItem{
		id:                p.ItemId,
		kind:              p.Kind,
		isVideo:           p.IsVideo,
		fileName:          p.FileName,
		displayName:       disp,
		mimeType:          p.MimeType,
		sizeBytes:         p.SizeBytes,
		sha256:            slices.Clone(p.Sha256),
		imageFormat:       p.ImageFormat,
		width:             p.Width,
		height:            p.Height,
		preparedOriginal:  p.PreparedOriginal,
		hasOriginalSource: p.HasOriginalSource,
		hasPrepared:       p.HasPrepared,
		sourceRef:         p.SourceRef,
		preparedRef:       p.PreparedRef,
		thumbRef:          p.ThumbRef,
		remoteID:          p.RemoteId,
		transferID:        p.TransferId,
		uploadedMachineID: p.MachineId,
		targetMachineID:   p.MachineId,
		expiresMs:         p.ExpiresMs,
		hasDuration:       p.HasDuration,
		durationMs:        p.DurationMs,
	}
}

func (it *attItem) cloneForSnapshot() *attItem {
	if it == nil {
		return nil
	}
	cp := *it
	cp.sha256 = slices.Clone(it.sha256)
	cp.activeOpID = 0
	cp.activeReqID = ""
	cp.phase = attPhaseIdle
	return &cp
}

func (it *attItem) toOutboxSummary() *corev1.OutboxAttachmentSummary {
	disp := it.displayName
	if disp == "" && it.fileName != "" {
		disp = sharedfiles.SanitizeFileName(it.fileName)
	}
	var sizeText *corev1.Text
	if it.sizeBytes >= 0 && (it.sizeBytes > 0 || it.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_FILE) {
		sizeText = text.Plain(sharedfiles.FormatFileSize(it.sizeBytes))
	}
	return &corev1.OutboxAttachmentSummary{
		ItemId:             it.id,
		Kind:               it.kind,
		DisplayName:        disp,
		SizeText:           sizeText,
		ThumbRef:           it.thumbRef,
		ClampedAspectRatio: images.ClampedAspectRatio(&v1.ImageRef{Width: it.width, Height: it.height}),
	}
}

func makeDraftStorageDeleteEffect(bucket corev1.DraftStorageBucket, key string) *corev1.Effect {
	return mediaEff(&corev1.MediaEffect{Effect: &corev1.MediaEffect_DraftStorageDelete{
		DraftStorageDelete: &corev1.DraftStorageDeleteEffect{
			Bucket: bucket,
			Key:    key,
		},
	}})

}

func (c *Core) emitUnreferencedLocalReleases(candidates []string, effects *[]*corev1.Effect) {
	if len(candidates) == 0 || c.m.attachments == nil {
		return
	}
	inUse := c.collectAllReferencedLocalRefs()
	seen := make(map[string]bool, len(candidates))
	var toRelease []string
	for _, ref := range candidates {
		if ref == "" || seen[ref] || inUse[ref] {
			continue
		}
		seen[ref] = true
		toRelease = append(toRelease, ref)
	}
	if len(toRelease) == 0 {
		return
	}
	slices.Sort(toRelease)
	*effects = append(*effects, mediaEff(&corev1.MediaEffect{Effect: &corev1.MediaEffect_AttachmentReleaseLocal{
		AttachmentReleaseLocal: &corev1.AttachmentReleaseLocalEffect{
			Refs: toRelease,
		},
	}}),
	)
}

func (c *Core) collectAllReferencedLocalRefs() map[string]bool {
	inUse := make(map[string]bool)
	mgr := c.m.attachments
	if mgr == nil {
		return inUse
	}
	addItems := func(items []*attItem) {
		for _, it := range items {
			for _, r := range it.localRefs() {
				inUse[r] = true
			}
		}
	}
	for _, d := range mgr.drafts {
		if d == nil {
			continue
		}
		addItems(d.items)
		if d.pendingSend != nil {
			addItems(d.pendingSend.items)
		}
	}
	for _, rec := range mgr.outbox {
		if rec != nil {
			addItems(rec.items)
		}
	}
	for _, job := range mgr.resendJobs {
		if job != nil && !job.aborted {
			addItems(job.items)
		}
	}
	return inUse
}
