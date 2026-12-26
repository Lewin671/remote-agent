package app

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func (c *Core) removeOutboxFromMemory(rec *attOutboxRecord) {
	if rec == nil || c.m.attachments == nil {
		return
	}
	mgr := c.m.attachments
	delete(mgr.outbox, rec.requestID)
	list := mgr.outboxBySession[rec.sessionID]
	for i, id := range list {
		if id == rec.requestID {
			mgr.outboxBySession[rec.sessionID] = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(mgr.outboxBySession[rec.sessionID]) == 0 {
		delete(mgr.outboxBySession, rec.sessionID)
	}
	ownerTag := "outbox:" + rec.requestID
	for _, it := range rec.items {
		if it != nil {
			c.releaseTransferProtection(rec.machineID, it.transferID, ownerTag)
		}
	}
}

func (c *Core) deleteOutboxRecord(rec *attOutboxRecord, effects *[]*corev1.Effect) {
	if rec == nil {
		return
	}
	var refs []string
	for _, it := range rec.items {
		refs = append(refs, it.localRefs()...)
	}
	c.removeOutboxFromMemory(rec)
	if rec.persisted && rec.storageKey != "" {
		*effects = append(*effects, makeDraftStorageDeleteEffect(corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_OUTBOX, rec.storageKey))
	}
	c.emitUnreferencedLocalReleases(refs, effects)
}

func (c *Core) pruneSettledOutboxRecords(ctx *sync.StepContext, effects *[]*corev1.Effect) {
	if c.m.attachments == nil || len(c.m.attachments.outbox) == 0 {
		return
	}
	mgr := c.m.attachments
	store := c.m.ensureSessionStore()

	sids := make([]string, 0, len(mgr.outboxBySession))
	for sid := range mgr.outboxBySession {
		sids = append(sids, sid)
	}
	slices.Sort(sids)

	for _, sid := range sids {
		snap := c.m.sync.SessionSnapshot(sid)
		ui := store.ensureUI(sid)
		reconcileSessionSnapshot(snap, ui)

		// Build set of request IDs that are still active/retriable/put-back-able.
		keep := make(map[string]bool)
		for _, og := range ui.Outgoing {
			if og != nil && !og.Restored && og.RequestID != "" {
				keep[og.RequestID] = true
			}
		}
		for reqID := range ui.LocalContents {
			keep[reqID] = true
		}
		if snap.Projection != nil {
			latestUserSeq := screens.LatestUserInputSeq(snap)
			for _, pi := range snap.Projection.PendingInputs {
				if pi != nil && pi.RequestId != "" && !ui.DismissedInputIDs[pi.RequestId] {
					keep[pi.RequestId] = true
				}
			}
			for _, ip := range snap.Projection.Inputs {
				if ip == nil || ip.RequestId == "" || ui.DismissedInputIDs[ip.RequestId] || screens.IsStaleTerminalInput(ip, latestUserSeq) {
					continue
				}
				switch ip.Status {
				case v1.InputStatus_INPUT_STATUS_FAILED,
					v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL,
					v1.InputStatus_INPUT_STATUS_UNCONFIRMED:
					keep[ip.RequestId] = true
				case v1.InputStatus_INPUT_STATUS_CANCELED:
					// Unsent-on-exit inputs stay put-back-able!
					if ip.Detail != nil && ip.Detail.Reason == "exited" {
						keep[ip.RequestId] = true
					}
				}
			}
		}
		for _, intent := range ui.CancelIntents {
			if intent != nil && intent.SourceReqID != "" {
				keep[intent.SourceReqID] = true
			}
		}
		for _, job := range mgr.resendJobs {
			if job != nil && !job.aborted && job.sourceRequestID != "" {
				keep[job.sourceRequestID] = true
			}
		}

		reqIDs := slices.Clone(mgr.outboxBySession[sid])
		for _, reqID := range reqIDs {
			rec := mgr.outbox[reqID]
			if rec == nil {
				continue
			}
			if !keep[reqID] {
				c.deleteOutboxRecord(rec, effects)
				store.pendingDirty = true
			}
		}
	}
	_ = ctx
}

func (c *Core) handleDraftForgetSession(ctx *sync.StepContext, act *corev1.DraftForgetSessionAction) []*corev1.Effect {
	if act == nil || act.SessionId == "" {
		return nil
	}
	sid := act.SessionId
	mgr := c.m.ensureAttachments()
	mgr.forgottenSessions[sid] = true

	var effects []*corev1.Effect
	var refs []string

	// 1. Drop session draft.
	draftKey := "session:" + sid
	if d := mgr.drafts[draftKey]; d != nil {
		for _, it := range d.items {
			if it != nil {
				c.invalidateItem(ctx, attOwnerDraft, d.key, it, true, &effects)
				refs = append(refs, it.localRefs()...)
			}
		}
		if d.pendingSend != nil {
			for _, snap := range d.pendingSend.items {
				if snap != nil {
					refs = append(refs, snap.localRefs()...)
				}
			}
			d.pendingSend = nil
			d.sending = false
		}
		for _, b := range d.pendingOutboxDeletes {
			effects = append(effects, makeDraftStorageDeleteEffect(corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_OUTBOX, b.outboxKey))
		}
		for _, r := range d.pendingLocalReleases {
			refs = append(refs, r.refs...)
		}
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_DRAFT_EXPIRY, d.key)
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, draftNoticeTimerPrefix+d.key)
		c.settleDraftDebounce(ctx, d, false, &effects)
		delete(mgr.drafts, draftKey)
	}
	if mgr.persistDrafts {
		effects = append(effects, makeDraftStorageDeleteEffect(corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_DRAFT, draftKey))
	}

	// 2. Abort any active resend jobs for this session.
	resendKeys := make([]string, 0, len(mgr.resendJobs))
	for rk := range mgr.resendJobs {
		resendKeys = append(resendKeys, rk)
	}
	slices.Sort(resendKeys)
	for _, rk := range resendKeys {
		job := mgr.resendJobs[rk]
		if job != nil && job.sessionID == sid {
			job.aborted = true
			for _, it := range job.items {
				if it != nil {
					c.invalidateItem(ctx, attOwnerResend, rk, it, true, &effects)
					refs = append(refs, it.localRefs()...)
				}
			}
			delete(mgr.resendJobs, rk)
		}
	}

	// 3. Delete all outbox records for this session.
	for _, reqID := range slices.Clone(mgr.outboxBySession[sid]) {
		if rec := mgr.outbox[reqID]; rec != nil {
			for _, it := range rec.items {
				refs = append(refs, it.localRefs()...)
			}
			c.removeOutboxFromMemory(rec)
			if rec.persisted && rec.storageKey != "" {
				effects = append(effects, makeDraftStorageDeleteEffect(corev1.DraftStorageBucket_DRAFT_STORAGE_BUCKET_OUTBOX, rec.storageKey))
			}
		}
	}

	// 4. Clean SessionUIState.Outgoing / LocalContents for this session.
	if c.m.sessions != nil {
		if ui := c.m.sessions.uiBySession[sid]; ui != nil {
			ui.Outgoing = nil
			clear(ui.LocalContents)
			c.m.sessions.pendingDirty = true
		}
	}

	c.emitUnreferencedLocalReleases(refs, &effects)
	c.pumpAttachmentQueues(ctx, &effects)
	c.markDraftDirty(ctx, &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: sid})
	return effects
}

func (c *Core) handleDraftClearAll(ctx *sync.StepContext) []*corev1.Effect {
	mgr := c.m.ensureAttachments()
	var effects []*corev1.Effect

	draftKeys := make([]string, 0, len(mgr.drafts))
	for k := range mgr.drafts {
		draftKeys = append(draftKeys, k)
	}
	slices.Sort(draftKeys)
	for _, k := range draftKeys {
		d := mgr.drafts[k]
		if d == nil {
			continue
		}
		for _, it := range d.items {
			if it != nil {
				c.invalidateItem(ctx, attOwnerDraft, d.key, it, false, &effects)
			}
		}
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_DRAFT_EXPIRY, d.key)
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, draftNoticeTimerPrefix+d.key)
		c.settleDraftDebounce(ctx, d, false, &effects)
	}

	resendKeys := make([]string, 0, len(mgr.resendJobs))
	for rk := range mgr.resendJobs {
		resendKeys = append(resendKeys, rk)
	}
	slices.Sort(resendKeys)
	for _, rk := range resendKeys {
		job := mgr.resendJobs[rk]
		if job != nil {
			job.aborted = true
			for _, it := range job.items {
				if it != nil {
					c.invalidateItem(ctx, attOwnerResend, rk, it, false, &effects)
				}
			}
		}
	}

	mgr.activeListOpID = 0
	mgr.activePrepareOpID = 0
	mgr.prepareQueue = nil
	mgr.activeFileUpload = nil
	mgr.fileUploadQueue = nil
	clear(mgr.drafts)
	clear(mgr.forgottenSessions)
	clear(mgr.outbox)
	clear(mgr.outboxBySession)
	clear(mgr.resendJobs)
	clear(mgr.newSessionStarts)
	mgr.inFlightReqs.clear()
	clear(mgr.readOpToMeta)
	clear(mgr.prepareOpToMeta)
	clear(mgr.draftWriteOps)
	clear(mgr.protectedTransfers)

	if c.m.sessions != nil {
		for _, ui := range c.m.sessions.uiBySession {
			if ui != nil {
				ui.Outgoing = nil
				clear(ui.LocalContents)
			}
		}
		c.m.sessions.pendingDirty = true
	}
	mgr.dirtyDraftScreen = true
	ctx.Dirty.Add(false, false, true)
	effects = append(effects, mediaEff(&corev1.MediaEffect{Effect: &corev1.MediaEffect_DraftStorageClearAll{
		DraftStorageClearAll: &corev1.DraftStorageClearAllEffect{},
	}}),
	)
	return effects
}
