package app

import (
	"slices"
	"strconv"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/images"
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/outcome"
)

func (c *Core) dispatchSessionUI(ctx *sync.StepContext, ev *corev1.SessionEvent) []*corev1.Effect {
	if ev == nil {
		return nil
	}
	store := c.m.ensureSessionStore()
	switch k := ev.GetEvent().(type) {
	case *corev1.SessionEvent_SessionOpen:
		if k.SessionOpen == nil || k.SessionOpen.SessionId == "" {
			return nil
		}
		sid := k.SessionOpen.SessionId
		store.opened[sid] = true
		store.deadlineWatchDirty = true
		store.openingWatchDirty = true
		delete(store.evictWhenUnbuffered, sid)
		if store.uiBySession[sid] != nil {
			store.touchUI(sid)
		}
		var effects []*corev1.Effect
		c.m.sync.LookupSessionIfMissing(ctx, sid)
		if sess := c.m.sync.SessionEntry(sid); sess != nil && sess.MachineID != "" {
			// A list that cannot be read again now is still the one to show.
			if k.SessionOpen.RefreshModels && c.m.canAsk(sess.MachineID) {
				delete(c.m.state.MachineModels, screens.MachineAgentKey{MachineID: sess.MachineID, Agent: lists.EffectiveAgent(sess.Info.GetAgent())})
				c.m.stateDirty |= domMachineModels
			}
			c.maybeHydrateUsageCache(sess.MachineID, &effects)
		}
		c.readForPage(ctx, openedPage{pageSession, sid})
		store.pendingDirty = true
		return effects

	case *corev1.SessionEvent_SessionRetryLoad:
		if k.SessionRetryLoad == nil || k.SessionRetryLoad.SessionId == "" {
			return nil
		}
		sid := k.SessionRetryLoad.SessionId
		store.opened[sid] = true
		store.openingWatchDirty = true
		delete(store.evictWhenUnbuffered, sid)
		if ui := store.uiBySession[sid]; ui != nil {
			store.touchUI(sid)
			if ui.OpeningWaiting || ui.OpeningStage != corev1.SessionOpeningStage_SESSION_OPENING_STAGE_UNSPECIFIED {
				ui.OpeningWaiting = false
				ui.OpeningStage = corev1.SessionOpeningStage_SESSION_OPENING_STAGE_UNSPECIFIED
				c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, sessionOpeningTimerPrefix+sid)
			}
		}
		if sess := c.m.sync.SessionEntry(sid); sess == nil {
			c.m.sync.LookupSessionIfMissing(ctx, sid)
		} else {
			c.m.sync.RetrySessionHistory(ctx, sid)
		}
		c.readForPage(ctx, openedPage{pageSession, sid})
		store.pendingDirty = true
		return nil

	case *corev1.SessionEvent_SessionImageViewerOpen:
		if k.SessionImageViewerOpen == nil || k.SessionImageViewerOpen.SessionId == "" {
			return nil
		}
		act := k.SessionImageViewerOpen
		ui := store.ensureUI(act.SessionId)
		ui.ViewerOpen = true
		if act.Seq > 0 {
			ui.ViewerUseSeq = true
			ui.ViewerSeq = act.Seq
			ui.ViewerEventIndex = act.ImageIndex
			ui.ViewerIndex = 0
		} else {
			ui.ViewerUseSeq = false
			ui.ViewerSeq = 0
			ui.ViewerEventIndex = 0
			ui.ViewerIndex = act.ViewerIndex
		}
		store.pendingDirty = true
		return nil

	case *corev1.SessionEvent_SessionImageViewerNavigate:
		if k.SessionImageViewerNavigate == nil || k.SessionImageViewerNavigate.SessionId == "" {
			return nil
		}
		act := k.SessionImageViewerNavigate
		ui := store.ensureUI(act.SessionId)
		anchors := screens.CollectSessionViewerAnchors(c.m.sync.SessionSnapshot(act.SessionId))
		total := int32(len(anchors))
		if total == 0 {
			return nil
		}
		var curIdx int32
		if ui.ViewerUseSeq {
			curIdx = 0
			for i, a := range anchors {
				if a.Seq == ui.ViewerSeq {
					curIdx = images.ClampViewerIndex(int32(i)+ui.ViewerEventIndex, total)
					break
				}
			}
		} else {
			curIdx = images.ClampViewerIndex(ui.ViewerIndex, total)
		}
		var nextIdx int32
		if act.SetIndex {
			nextIdx = images.ClampViewerIndex(act.Index, total)
		} else {
			nextIdx = images.StepViewerIndex(curIdx, act.Delta, total)
		}
		target := anchors[nextIdx]
		ui.ViewerOpen = true
		ui.ViewerUseSeq = true
		ui.ViewerSeq = target.Seq
		ui.ViewerEventIndex = target.EventImageIndex
		ui.ViewerIndex = nextIdx
		store.pendingDirty = true
		return nil

	case *corev1.SessionEvent_SessionImageViewerClose:
		if k.SessionImageViewerClose == nil || k.SessionImageViewerClose.SessionId == "" {
			return nil
		}
		ui := store.ensureUI(k.SessionImageViewerClose.SessionId)
		if ui.ViewerOpen {
			ui.ViewerOpen = false
			ui.ViewerUseSeq = false
			ui.ViewerSeq = 0
			ui.ViewerEventIndex = 0
			ui.ViewerIndex = 0
			store.pendingDirty = true
		}
		return nil

	case *corev1.SessionEvent_SessionAbandonCommand:
		if k.SessionAbandonCommand == nil || k.SessionAbandonCommand.SlotKey == "" {
			return nil
		}
		act := k.SessionAbandonCommand
		for reqID, pf := range store.pendingPlanPreflights {
			if pf != nil && pf.slotKey == act.SlotKey {
				delete(store.pendingPlanPreflights, reqID)
			}
		}
		c.m.sync.AbandonAttempt(ctx, act.SlotKey)
		if ui := store.uiBySession[act.SessionId]; ui != nil {
			delete(ui.Commands, act.SlotKey)
		}
		if meta, ok := store.slotMeta[act.SlotKey]; ok {
			if meta.kind == slotKindSend && meta.outgoingReqID != "" {
				var abortEff []*corev1.Effect
				c.abortResendJob(ctx, meta.outgoingReqID, false, &abortEff)
				if ui := store.uiBySession[meta.sessionID]; ui != nil {
					for _, og := range ui.Outgoing {
						if og != nil && og.RequestID == meta.outgoingReqID {
							og.Frozen = false
							og.Expired = true
							og.Resending = false
							og.State = screens.OutgoingFailed
						}
					}
				}
				store.deleteSlotMeta(act.SlotKey)
				store.pendingDirty = true
				return abortEff
			}
			store.deleteSlotMeta(act.SlotKey)
		} else {
			store.deleteSlotMeta(act.SlotKey)
		}
		if isListMenuSlot(act.SlotKey) {
			ctx.Dirty.Add(true, true, false)
		}
		store.pendingDirty = true
		return nil

	case *corev1.SessionEvent_SessionCancelTrayItem:
		if k.SessionCancelTrayItem == nil || k.SessionCancelTrayItem.SessionId == "" || k.SessionCancelTrayItem.RequestId == "" {
			return nil
		}
		return c.handleCancelTrayItem(ctx, store, k.SessionCancelTrayItem.SessionId, k.SessionCancelTrayItem.RequestId)

	case *corev1.SessionEvent_SessionIgnoreTrayItem:
		if k.SessionIgnoreTrayItem == nil || k.SessionIgnoreTrayItem.SessionId == "" || k.SessionIgnoreTrayItem.RequestId == "" {
			return nil
		}
		return c.handleIgnoreTrayItem(ctx, store, k.SessionIgnoreTrayItem.SessionId, k.SessionIgnoreTrayItem.RequestId)

	case *corev1.SessionEvent_SessionPromoteTrayItem:
		if k.SessionPromoteTrayItem == nil || k.SessionPromoteTrayItem.SessionId == "" || k.SessionPromoteTrayItem.RequestId == "" {
			return nil
		}
		return c.handlePromoteTrayItem(ctx, store, k.SessionPromoteTrayItem.SessionId, k.SessionPromoteTrayItem.RequestId)

	case *corev1.SessionEvent_SessionRestoreTrayItem:
		if k.SessionRestoreTrayItem == nil || k.SessionRestoreTrayItem.SessionId == "" || k.SessionRestoreTrayItem.RequestId == "" {
			return nil
		}
		return c.handleRestoreTrayItem(ctx, store, k.SessionRestoreTrayItem.SessionId, k.SessionRestoreTrayItem.RequestId, k.SessionRestoreTrayItem.ReplaceDraft)

	case *corev1.SessionEvent_SessionRetryTrayItem:
		if k.SessionRetryTrayItem == nil || k.SessionRetryTrayItem.SessionId == "" || k.SessionRetryTrayItem.RequestId == "" {
			return nil
		}
		return c.handleRetryTrayItem(ctx, store, k.SessionRetryTrayItem.SessionId, k.SessionRetryTrayItem.RequestId)

	case *corev1.SessionEvent_SessionResumeTrayItem:
		if k.SessionResumeTrayItem == nil || k.SessionResumeTrayItem.SessionId == "" || k.SessionResumeTrayItem.RequestId == "" {
			return nil
		}
		return c.handleResumeTrayItem(ctx, store, k.SessionResumeTrayItem.SessionId, k.SessionResumeTrayItem.RequestId)

	case *corev1.SessionEvent_SessionCancelAllPaused:
		if k.SessionCancelAllPaused == nil || k.SessionCancelAllPaused.SessionId == "" {
			return nil
		}
		return c.handleCancelAllPaused(ctx, store, k.SessionCancelAllPaused.SessionId)

	case *corev1.SessionEvent_SessionSetQuestionIndex:
		if k.SessionSetQuestionIndex == nil || k.SessionSetQuestionIndex.SessionId == "" || k.SessionSetQuestionIndex.QuestionId == "" {
			return nil
		}
		act := k.SessionSetQuestionIndex
		ui := store.ensureUI(act.SessionId)
		if ui.QuestionCompleted[act.QuestionId] {
			return nil
		}
		if hasInFlightQuestionSlot(ui, act.SessionId, act.QuestionId) {
			return nil
		}
		snap := c.m.sync.SessionSnapshot(act.SessionId)
		_, total, _ := findPendingQuestionMeta(snap, act.QuestionId, act.QuestionIndex)
		if total <= 0 || act.QuestionIndex < 0 || act.QuestionIndex >= total {
			return nil
		}
		if ui.QuestionIndexByID[act.QuestionId] == act.QuestionIndex {
			return nil
		}
		ui.QuestionIndexByID[act.QuestionId] = act.QuestionIndex
		store.pendingDirty = true
		return nil

	case *corev1.SessionEvent_SessionLoadEarlier:
		c.handleSessionLoadEarlier(ctx, store, k.SessionLoadEarlier)
		return nil

	case *corev1.SessionEvent_SessionApprovalUi:
		c.handleSessionApprovalUi(ctx, store, k.SessionApprovalUi)
		return nil

	case *corev1.SessionEvent_SessionResolveApproval:
		eff, _ := c.handleSessionResolveApproval(ctx, store, k.SessionResolveApproval)
		return eff

	case *corev1.SessionEvent_SessionToggleQuestionOption:
		c.handleSessionToggleQuestionOption(store, k.SessionToggleQuestionOption)
		return nil

	case *corev1.SessionEvent_SessionAnswerQuestion:
		eff, _ := c.handleSessionAnswerQuestion(ctx, store, k.SessionAnswerQuestion, 0)
		return eff

	case *corev1.SessionEvent_SessionAnswerPlan:
		return c.handleSessionAnswerPlan(ctx, store, k.SessionAnswerPlan)

	case *corev1.SessionEvent_SessionSimpleCommand:
		return c.handleSessionSimpleCommand(ctx, store, k.SessionSimpleCommand)

	case *corev1.SessionEvent_SessionRename:
		return c.handleSessionRename(ctx, store, k.SessionRename)

	case *corev1.SessionEvent_SessionSetApprovalMode:
		return c.handleSessionSetApprovalMode(ctx, store, k.SessionSetApprovalMode)

	case *corev1.SessionEvent_SessionSetModel:
		return c.handleSessionSetModel(ctx, store, k.SessionSetModel)

	case *corev1.SessionEvent_SessionRetryCommand:
		eff, _ := c.handleSessionRetryCommand(ctx, store, k.SessionRetryCommand)
		return eff

	case *corev1.SessionEvent_SetVisibleSession:
		if k.SetVisibleSession == nil {
			return nil
		}
		return c.setVisibleSession(
			k.SetVisibleSession.OwnerId,
			k.SetVisibleSession.SessionId,
			k.SetVisibleSession.SessionId != "",
		)

	case *corev1.SessionEvent_SessionSetDockFold:
		act := k.SessionSetDockFold
		if act == nil || act.SessionId == "" || act.FoldKey == "" {
			return nil
		}
		ui := store.ensureUI(act.SessionId)
		if ui.DockFolded == nil {
			ui.DockFolded = make(map[string]bool)
		}
		if prev, ok := ui.DockFolded[act.FoldKey]; !ok || prev != act.Folded {
			ui.DockFolded[act.FoldKey] = act.Folded
			if act.Folded {
				if aid, ok := strings.CutPrefix(act.FoldKey, act.SessionId+"|approval|"); ok && aid != "" {
					prefix := aid + "\x00"
					for k, gate := range ui.ApprovalGate {
						if strings.HasPrefix(k, prefix) && gate != nil {
							gate.Dock = screens.ApprovalSurfaceMeasurement{LastSeq: gate.Dock.LastSeq}
						}
					}
				}
			}
			store.pendingDirty = true
		}
		return nil

	case *corev1.SessionEvent_SessionSetSwarm:
		act := k.SessionSetSwarm
		if act == nil || act.SessionId == "" {
			return nil
		}
		ui := store.ensureUI(act.SessionId)
		supported := false
		if snap := c.m.sync.SessionSnapshot(act.SessionId); snap.Found && snap.Session != nil && snap.Session.Info != nil {
			if lists.SessionAgent(snap.Session) == v1.Agent_AGENT_ANTIGRAVITY && !lists.Exited(snap.Session) {
				supported = screens.MachineSupportsAgySwarm(c.m.findMachine(snap.Session.MachineID))
			}
		}
		next := act.Enabled && supported
		if ui.Swarm != next {
			ui.Swarm = next
			store.pendingDirty = true
		}
		return nil

	}
	return nil
}

func classifySessionCommand(cmd *v1.Command, sid string) (kind sessionSlotKind, qID string, qIdx int32, outReqID string) {
	switch k := cmd.Kind.(type) {
	case *v1.Command_Send:
		if k.Send != nil {
			return slotKindSend, "", 0, k.Send.RequestId
		}
	case *v1.Command_ResolveApproval:
		return slotKindResolveApproval, "", 0, ""
	case *v1.Command_AnswerQuestion:
		if k.AnswerQuestion != nil {
			var idx int32
			if k.AnswerQuestion.QuestionIndex != nil {
				idx = *k.AnswerQuestion.QuestionIndex
			}
			return slotKindAnswerQuestion, k.AnswerQuestion.QuestionId, idx, ""
		}
	case *v1.Command_AnswerPlan:
		return slotKindAnswerPlan, "", 0, ""
	case *v1.Command_ForkSession:
		return slotKindFork, "", 0, ""
	case *v1.Command_CancelInput:
		if k.CancelInput != nil {
			return slotKindCancelInput, "", 0, k.CancelInput.RequestId
		}
	case *v1.Command_ResumeInput:
		if k.ResumeInput != nil {
			return slotKindResumeInput, "", 0, k.ResumeInput.RequestId
		}
	}
	return slotKindGeneric, "", 0, ""
}

func canonicalSlotKey(cmd *v1.Command, sid string, qIdx int32) string {
	switch k := cmd.Kind.(type) {
	case *v1.Command_Send:
		if k.Send != nil {
			return "send:" + sid + ":" + k.Send.RequestId
		}
	case *v1.Command_ResolveApproval:
		if k.ResolveApproval != nil {
			return "approval:" + sid + ":" + k.ResolveApproval.ApprovalId
		}
	case *v1.Command_AnswerQuestion:
		if k.AnswerQuestion != nil {
			return "question:" + sid + ":" + k.AnswerQuestion.QuestionId + "#" + strconv.Itoa(int(qIdx))
		}
	case *v1.Command_AnswerPlan:
		return "plan:" + sid
	case *v1.Command_ForkSession:
		return "fork:" + sid
	case *v1.Command_Interrupt:
		return "interrupt:" + sid
	case *v1.Command_StopSession:
		return "stop:" + sid
	case *v1.Command_ResumeSession:
		return "resume:" + sid
	case *v1.Command_RenameSession:
		return "rename:" + sid
	case *v1.Command_SetModel:
		return "set_model:" + sid
	case *v1.Command_SetApprovalMode:
		return "set_mode:" + sid
	case *v1.Command_Compact:
		return "compact:" + sid
	case *v1.Command_CancelInput:
		if k.CancelInput != nil {
			return "cancel_input:" + sid + ":" + k.CancelInput.RequestId
		}
	case *v1.Command_ResumeInput:
		if k.ResumeInput != nil {
			return "resume_input:" + sid + ":" + k.ResumeInput.RequestId
		}
	case *v1.Command_OpenTerminal:
		return "open_terminal:" + sid
	}
	return "session:" + sid
}

func (c *Core) handleSessionLoadEarlier(ctx *sync.StepContext, store *sessionStore, act *corev1.SessionLoadEarlierAction) {
	if act == nil || act.SessionId == "" {
		return
	}
	sid := act.SessionId
	snap := c.m.sync.SessionSnapshot(sid)
	if snap.Retired || !snap.Error.IsZero() || screens.IsTimelineLoadingEarlier(snap) {
		return
	}
	if act.Auto && (!snap.FetchError.IsZero() || (len(snap.Events) == 0 && snap.Loading)) {
		return
	}
	ui := store.ensureUI(sid)
	curLimit := ui.WindowLimit
	if curLimit <= 0 {
		curLimit = screens.DefaultSessionWindowLimit
	}
	freshManaged := ui.ManagedValid && ui.ManagedEventRev == snap.EventRev
	firstSeq := act.WindowFirstSeq
	if firstSeq == 0 && ui.ManagedValid {
		firstSeq = ui.ManagedFirstSeq
	} else if firstSeq == 0 {
		firstSeq = snap.WindowStartSeq
	}
	totalItems := int32(len(snap.Events))
	if freshManaged {
		totalItems = ui.ManagedTotalItems
	}
	if act.Auto && ui.LastAutoValid && ui.LastAutoEventRev == snap.EventRev && ui.LastAutoFirstSeq == firstSeq && ui.LastAutoTotalItems == totalItems {
		return
	}
	if freshManaged && ui.ManagedHasLocalEarlier {
		ui.WindowLimit = curLimit + screens.DefaultSessionWindowLimit
		ui.LastAutoValid = act.Auto
		ui.LastAutoEventRev, ui.LastAutoFirstSeq, ui.LastAutoTotalItems = snap.EventRev, firstSeq, totalItems
		store.pendingDirty = true
		return
	}
	if snap.WindowStartSeq > 1 && !snap.NoEarlierOnServer {
		if act.Auto && snap.Fetching {
			return
		}
		if c.m.sync.LoadEarlierSessionHistory(ctx, sid) {
			ui.WindowLimit = max(curLimit, totalItems) + int32(sync.EarlierEventsPageLimit)
			ui.LastAutoValid = false
			store.pendingDirty = true
		}
		return
	}
	if snap.HasGap && snap.WindowStartSeq == 0 && !snap.Backfilling && !snap.Fetching {
		ui.LastAutoValid = false
		c.m.sync.RetrySessionHistory(ctx, sid)
		store.pendingDirty = true
	}
}

func fillObservedPreconditions(cmd *v1.Command, snap world.SessionSnapshot, ui *screens.SessionUIState) {
	switch k := cmd.Kind.(type) {
	case *v1.Command_ResolveApproval:
		if r := k.ResolveApproval; r != nil && r.ObservedEventSeq == 0 {
			if snap.Checkpoint != nil {
				for _, a := range snap.Checkpoint.Actions {
					if a != nil && a.GetApprovalRequested() != nil && a.GetApprovalRequested().ApprovalId == r.ApprovalId {
						r.ObservedEventSeq = a.Seq
						return
					}
				}
			}
			for i := len(snap.Events) - 1; i >= 0; i-- {
				if e := snap.Events[i]; e != nil && e.GetApprovalRequested() != nil && e.GetApprovalRequested().ApprovalId == r.ApprovalId {
					r.ObservedEventSeq = e.Seq
					return
				}
			}
			if seq := ui.LastApprovalSeq[r.ApprovalId]; seq > 0 {
				r.ObservedEventSeq = seq
			}
		}
	case *v1.Command_AnswerQuestion:
		if q := k.AnswerQuestion; q != nil && q.ObservedEventSeq == 0 {
			if snap.Checkpoint != nil {
				for _, a := range snap.Checkpoint.Actions {
					if a != nil && a.GetQuestionAsked() != nil && a.GetQuestionAsked().QuestionId == q.QuestionId {
						q.ObservedEventSeq = a.Seq
						return
					}
				}
			}
			for i := len(snap.Events) - 1; i >= 0; i-- {
				if e := snap.Events[i]; e != nil && e.GetQuestionAsked() != nil && e.GetQuestionAsked().QuestionId == q.QuestionId {
					q.ObservedEventSeq = e.Seq
					return
				}
			}
			if snap.Session != nil && snap.Session.Pending.Question != nil &&
				snap.Session.Pending.Question.QuestionID == q.QuestionId &&
				snap.Session.Pending.Question.ObservedEventSeq > 0 {
				q.ObservedEventSeq = snap.Session.Pending.Question.ObservedEventSeq
				return
			}
			if seq := ui.LastQuestionSeq[q.QuestionId]; seq > 0 {
				q.ObservedEventSeq = seq
			}
		}
	case *v1.Command_AnswerPlan:
		if p := k.AnswerPlan; p != nil {
			if p.ObservedEventSeq == 0 {
				if snap.Checkpoint != nil && snap.Checkpoint.PlanEventSeq > 0 {
					p.ObservedEventSeq = snap.Checkpoint.PlanEventSeq
				} else if ui.LastPlanSeq > 0 {
					p.ObservedEventSeq = ui.LastPlanSeq
				}
			}
			if len(p.ObservedScreenHash) == 0 {
				if snap.Checkpoint != nil && len(snap.Checkpoint.PlanScreenHash) > 0 {
					p.ObservedScreenHash = slices.Clone(snap.Checkpoint.PlanScreenHash)
				} else if len(ui.LastPlanHash) > 0 {
					p.ObservedScreenHash = slices.Clone(ui.LastPlanHash)
				}
			}
		}
	}
}

func findOrAppendOutgoing(
	ui *screens.SessionUIState,
	reqID, slotKey string,
	sr *v1.SendRequest,
	nowMs int64,
) *screens.SessionOutgoingRecord {
	for _, og := range ui.Outgoing {
		if og != nil && og.RequestID == reqID {
			og.Restored = false
			og.SlotKey = slotKey
			return og
		}
	}
	og := &screens.SessionOutgoingRecord{
		RequestID: reqID,
		SlotKey:   slotKey,
		Text:      sr.Text,
		ImageIDs:  append([]string(nil), sr.ImageIds...),
		FileIDs:   append([]string(nil), sr.FileIds...),
		Mode:      sr.Mode,
		State:     screens.OutgoingSending,
		CreatedMs: nowMs,
	}
	ui.Outgoing = append(ui.Outgoing, og)
	return og
}

func (c *Core) sessionMachineID(sid string, snap world.SessionSnapshot) string {
	if snap.Session != nil && snap.Session.MachineID != "" {
		return snap.Session.MachineID
	}
	if se := c.m.sync.SessionEntry(sid); se != nil && se.MachineID != "" {
		return se.MachineID
	}
	return ""
}

func (c *Core) findTrayViewAndItem(store *sessionStore, sid, reqID string) (*screens.SessionUIState, world.SessionSnapshot, *corev1.SessionPendingTrayView, *corev1.SessionTrayItemView) {
	ui := store.ensureUI(sid)
	snap := c.m.sync.SessionSnapshot(sid)
	reconcileSessionSnapshot(snap, ui)
	tray := screens.BuildSessionPendingTray(snap, c.m.state, sid, ui)
	var found *corev1.SessionTrayItemView
	if tray != nil && reqID != "" {
		for _, it := range tray.GetOrderedItems() {
			if it != nil && it.RequestId == reqID {
				found = it
				break
			}
		}
	}
	return ui, snap, tray, found
}

func (c *Core) submitCancelInput(ctx *sync.StepContext, store *sessionStore, ui *screens.SessionUIState, snap world.SessionSnapshot, sid, reqID string) {
	cmd := &v1.Command{
		ProtocolVersion: sync.PeerVersion,
		Kind: &v1.Command_CancelInput{
			CancelInput: &v1.CancelInputRequest{
				SessionId: sid,
				RequestId: reqID,
			},
		},
	}
	fillObservedPreconditions(cmd, snap, ui)
	slotKey := canonicalSlotKey(cmd, sid, 0)
	c.submitSessionCommandDirect(ctx, store, ui, sid, c.sessionMachineID(sid, snap), slotKey, slotKindCancelInput, "", 0, reqID, cmd)
}

func (c *Core) clearOutgoingAndSlot(ctx *sync.StepContext, store *sessionStore, ui *screens.SessionUIState, reqID, slotKey string, restored bool) {
	if restored {
		if og := popOutgoing(ui, reqID); og != nil && slotKey == "" {
			slotKey = og.SlotKey
		}
	} else {
		if removed := removeOutgoing(ui, reqID); removed != "" && slotKey == "" {
			slotKey = removed
		}
	}
	if slotKey != "" && ctx != nil {
		c.m.sync.AbandonAttempt(ctx, slotKey)
		delete(ui.Commands, slotKey)
		store.deleteSlotMeta(slotKey)
	}
}

func (c *Core) resendTrayContent(
	ctx *sync.StepContext,
	store *sessionStore,
	ui *screens.SessionUIState,
	sid, machineID, sourceReqID, textStr string,
	mode v1.SendMode,
	imgIDs, fileIDs []string,
) []*corev1.Effect {
	newReqID := c.m.sync.NextID(ctx)
	if len(imgIDs) > 0 || len(fileIDs) > 0 {
		var resendEff []*corev1.Effect
		c.startOutboxResend(ctx, sid, machineID, sourceReqID, newReqID, textStr, mode, &resendEff)
		return resendEff
	}
	cmd := &v1.Command{
		ProtocolVersion: sync.PeerVersion,
		Kind: &v1.Command_Send{
			Send: &v1.SendRequest{
				SessionId: sid,
				RequestId: newReqID,
				Text:      textStr,
				Mode:      mode,
			},
		},
	}
	snap := c.m.sync.SessionSnapshot(sid)
	fillObservedPreconditions(cmd, snap, ui)
	slotKey := canonicalSlotKey(cmd, sid, 0)
	c.submitSessionCommandDirect(ctx, store, ui, sid, machineID, slotKey, slotKindSend, "", 0, newReqID, cmd)
	return nil
}

func (c *Core) handleCancelTrayItem(ctx *sync.StepContext, store *sessionStore, sid, reqID string) []*corev1.Effect {
	ui, snap, _, item := c.findTrayViewAndItem(store, sid, reqID)
	if item == nil || !item.CanCancel {
		return nil
	}
	if !item.ServerBacked {
		var effects []*corev1.Effect
		c.abortResendJob(ctx, reqID, false, &effects)
		c.clearOutgoingAndSlot(ctx, store, ui, reqID, item.SlotKey, false)
		ui.DismissedInputIDs[reqID] = true
		pruneSessionLocalContents(ui, map[string]bool{}, activeInputSetFromSnap(snap, ui))
		store.pendingDirty = true
		return effects
	}
	if item.NetworkActionsDisabled {
		return nil
	}
	ui.CancelIntents[reqID] = &screens.SessionCancelIntent{
		Kind:           screens.CancelIntentCancel,
		SourceReqID:    reqID,
		Text:           item.Text,
		ImageIDs:       append([]string(nil), item.ImageIds...),
		FileIDs:        append([]string(nil), item.FileIds...),
		Mode:           item.Mode,
		HasAttachments: len(item.ImageIds) > 0 || len(item.FileIds) > 0,
	}
	c.submitCancelInput(ctx, store, ui, snap, sid, reqID)
	return nil
}

func (c *Core) handleIgnoreTrayItem(ctx *sync.StepContext, store *sessionStore, sid, reqID string) []*corev1.Effect {
	ui, snap, _, item := c.findTrayViewAndItem(store, sid, reqID)
	if item == nil || !item.CanIgnore {
		return nil
	}
	var effects []*corev1.Effect
	c.abortResendJob(ctx, reqID, false, &effects)
	c.clearOutgoingAndSlot(ctx, store, ui, reqID, item.SlotKey, false)
	ui.DismissedInputIDs[reqID] = true
	pruneSessionLocalContents(ui, map[string]bool{}, activeInputSetFromSnap(snap, ui))
	store.pendingDirty = true
	return effects
}

func (c *Core) handlePromoteTrayItem(ctx *sync.StepContext, store *sessionStore, sid, reqID string) []*corev1.Effect {
	ui, snap, _, item := c.findTrayViewAndItem(store, sid, reqID)
	if item == nil || !item.CanPromote || !item.ServerBacked || item.NetworkActionsDisabled {
		return nil
	}
	ui.CancelIntents[reqID] = &screens.SessionCancelIntent{
		Kind:           screens.CancelIntentPromote,
		SourceReqID:    reqID,
		Text:           item.Text,
		ImageIDs:       append([]string(nil), item.ImageIds...),
		FileIDs:        append([]string(nil), item.FileIds...),
		Mode:           v1.SendMode_SEND_MODE_STEER,
		HasAttachments: len(item.ImageIds) > 0 || len(item.FileIds) > 0,
	}
	c.submitCancelInput(ctx, store, ui, snap, sid, reqID)
	return nil
}

func (c *Core) handleRestoreTrayItem(ctx *sync.StepContext, store *sessionStore, sid, reqID string, replaceDraft bool) []*corev1.Effect {
	ui, snap, _, item := c.findTrayViewAndItem(store, sid, reqID)
	if item == nil || !item.CanRestore {
		return nil
	}
	attActive := c.m.attachments != nil && (c.m.attachments.configured || c.m.attachments.outbox[reqID] != nil || c.m.attachments.drafts["session:"+sid] != nil)
	if attActive {
		if reason, ok := c.canPutBackRequest(sid, reqID, item.ImageIds, item.FileIds, replaceDraft); !ok {
			scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: sid}
			d := c.ensureDraftState(scope)
			c.setDraftNotice(ctx, d, reason)
			c.markDraftDirty(ctx, d.scope)
			return nil
		}
	}
	if !item.ServerBacked {
		var effects []*corev1.Effect
		c.abortResendJob(ctx, reqID, true, &effects)
		c.clearOutgoingAndSlot(ctx, store, ui, reqID, item.SlotKey, true)
		ui.DismissedInputIDs[reqID] = true
		c.applyPutBackToDraft(ctx, sid, reqID, item.Text, item.ImageIds, item.FileIds, false, replaceDraft, &effects)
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
	if item.NetworkActionsDisabled {
		return nil
	}
	ui.CancelIntents[reqID] = &screens.SessionCancelIntent{
		Kind:           screens.CancelIntentRestore,
		SourceReqID:    reqID,
		Text:           item.Text,
		ImageIDs:       append([]string(nil), item.ImageIds...),
		FileIDs:        append([]string(nil), item.FileIds...),
		Mode:           item.Mode,
		HasAttachments: len(item.ImageIds) > 0 || len(item.FileIds) > 0,
		ReplaceDraft:   replaceDraft,
	}
	c.submitCancelInput(ctx, store, ui, snap, sid, reqID)
	return nil
}

func (c *Core) handleRetryTrayItem(ctx *sync.StepContext, store *sessionStore, sid, reqID string) []*corev1.Effect {
	ui, snap, _, item := c.findTrayViewAndItem(store, sid, reqID)
	if item == nil || !item.CanRetry || item.NetworkActionsDisabled {
		return nil
	}
	c.clearOutgoingAndSlot(ctx, store, ui, reqID, item.SlotKey, false)
	ui.DismissedInputIDs[reqID] = true
	effs := c.resendTrayContent(ctx, store, ui, sid, c.sessionMachineID(sid, snap), reqID, item.Text, item.Mode, item.ImageIds, item.FileIds)
	pruneSessionLocalContents(ui, map[string]bool{}, activeInputSetFromSnap(snap, ui))
	store.pendingDirty = true
	return effs
}

func (c *Core) handleResumeTrayItem(ctx *sync.StepContext, store *sessionStore, sid, reqID string) []*corev1.Effect {
	ui, snap, _, item := c.findTrayViewAndItem(store, sid, reqID)
	if item == nil || !item.CanResume || item.NetworkActionsDisabled {
		return nil
	}
	cmd := &v1.Command{
		ProtocolVersion: sync.PeerVersion,
		Kind: &v1.Command_ResumeInput{
			ResumeInput: &v1.ResumeInputRequest{
				SessionId: sid,
				RequestId: reqID,
			},
		},
	}
	fillObservedPreconditions(cmd, snap, ui)
	slotKey := canonicalSlotKey(cmd, sid, 0)
	c.submitSessionCommandDirect(ctx, store, ui, sid, c.sessionMachineID(sid, snap), slotKey, slotKindResumeInput, "", 0, reqID, cmd)
	return nil
}

func (c *Core) handleCancelAllPaused(ctx *sync.StepContext, store *sessionStore, sid string) []*corev1.Effect {
	ui, snap, tray, _ := c.findTrayViewAndItem(store, sid, "")
	if tray == nil || tray.Offline {
		return nil
	}
	var pausedItems []*corev1.SessionTrayItemView
	for _, g := range tray.GetGroups() {
		if g != nil && g.Kind == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_PAUSED {
			pausedItems = g.GetItems()
			break
		}
	}
	if len(pausedItems) == 0 {
		return nil
	}
	for _, item := range pausedItems {
		if item == nil || !item.CanCancel || !item.ServerBacked || item.NetworkActionsDisabled {
			continue
		}
		ui.CancelIntents[item.RequestId] = &screens.SessionCancelIntent{
			Kind:           screens.CancelIntentCancelAll,
			SourceReqID:    item.RequestId,
			Text:           item.Text,
			ImageIDs:       append([]string(nil), item.ImageIds...),
			FileIDs:        append([]string(nil), item.FileIds...),
			Mode:           item.Mode,
			HasAttachments: len(item.ImageIds) > 0 || len(item.FileIds) > 0,
		}
		c.submitCancelInput(ctx, store, ui, snap, sid, item.RequestId)
	}
	return nil
}

func (c *Core) settleCancelInput(
	store *sessionStore,
	ui *screens.SessionUIState,
	meta sessionSlotMeta,
	sc sync.SettledCommand,
	effects *[]*corev1.Effect,
	dirty *sync.DirtyFlags,
) {
	reqID := meta.outgoingReqID
	intent := ui.CancelIntents[reqID]
	delete(ui.CancelIntents, reqID)
	if sc.Category != outcome.Executed || sc.ErrorCode != "" {
		return
	}
	ui.DismissedInputIDs[reqID] = true
	if intent == nil {
		return
	}
	snap := c.m.sync.SessionSnapshot(meta.sessionID)
	machineID := meta.machineID
	if machineID == "" {
		machineID = c.sessionMachineID(meta.sessionID, snap)
	}
	c.runSyncStep(effects, dirty, func(ctx *sync.StepContext) {
		switch intent.Kind {
		case screens.CancelIntentPromote:
			if effs := c.resendTrayContent(ctx, store, ui, meta.sessionID, machineID, intent.SourceReqID, intent.Text, v1.SendMode_SEND_MODE_STEER, intent.ImageIDs, intent.FileIDs); len(effs) > 0 {
				*effects = append(*effects, effs...)
			}
		case screens.CancelIntentRestore:
			c.applyPutBackToDraft(ctx, meta.sessionID, intent.SourceReqID, intent.Text, intent.ImageIDs, intent.FileIDs, true, intent.ReplaceDraft, effects)
			*effects = append(*effects, mediaEff(&corev1.MediaEffect{Effect: &corev1.MediaEffect_SessionRestoreComposer{
				SessionRestoreComposer: &corev1.SessionRestoreComposerEffect{
					SessionId: meta.sessionID,
					RequestId: intent.SourceReqID,
				},
			}}),
			)
		case screens.CancelIntentCancel, screens.CancelIntentCancelAll:
			// Deleting takes effect at once; there is nothing to do when it has gone through.
		}
		pruneSessionLocalContents(ui, map[string]bool{}, activeInputSetFromSnap(snap, ui))
	})
}

func (c *Core) maybeStartCodexSteerGrace(ctx *sync.StepContext, ui *screens.SessionUIState, og *screens.SessionOutgoingRecord, sid string) {
	if ui == nil || og == nil || og.Mode == v1.SendMode_SEND_MODE_QUEUE || sid == "" {
		return
	}
	snap := c.m.sync.SessionSnapshot(sid)
	var agent v1.Agent
	var status v1.SessionStatus
	if snap.Session != nil && snap.Session.Info != nil {
		agent = snap.Session.Info.Agent
		status = snap.Session.Info.Status
	} else if se := c.m.sync.SessionEntry(sid); se != nil && se.Info != nil {
		agent = se.Info.Agent
		status = se.Info.Status
	}
	if agent != v1.Agent_AGENT_CODEX || status == v1.SessionStatus_SESSION_STATUS_STARTING {
		return
	}
	running := snap.Projection != nil && snap.Projection.Running
	waitingAnswer := snap.Projection != nil && (len(snap.Projection.Approvals) > 0 || len(snap.Projection.Questions) > 0)
	if !running || waitingAnswer {
		return
	}
	nowMs := c.m.sync.NowMs()
	if nowMs <= 0 {
		return
	}
	expMs := nowMs + 1000
	og.VisibleAfterMs = expMs
	ui.SteerVisibleAfterMs[og.RequestID] = expMs
	if ui.SteerGraceNextTargetMs == 0 || ui.SteerGraceNextTargetMs <= nowMs || expMs < ui.SteerGraceNextTargetMs {
		ui.SteerGraceNextTargetMs = expMs
		c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_SESSION_STEER_GRACE, sid, 1000)
	}
}

func activeInputSetFromSnap(snap world.SessionSnapshot, ui *screens.SessionUIState) map[string]bool {
	out := make(map[string]bool)
	if snap.Projection == nil {
		return out
	}
	latestUserSeq := screens.LatestUserInputSeq(snap)
	for _, pi := range snap.Projection.PendingInputs {
		if pi != nil && pi.RequestId != "" && (ui == nil || !ui.DismissedInputIDs[pi.RequestId]) {
			out[pi.RequestId] = true
		}
	}
	for _, ip := range snap.Projection.Inputs {
		if ip == nil || ip.RequestId == "" || (ui != nil && ui.DismissedInputIDs[ip.RequestId]) || screens.IsStaleTerminalInput(ip, latestUserSeq) {
			continue
		}
		switch ip.Status {
		case v1.InputStatus_INPUT_STATUS_FAILED,
			v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL,
			v1.InputStatus_INPUT_STATUS_UNCONFIRMED:
			out[ip.RequestId] = true
		}
	}
	return out
}

func removeOutgoing(ui *screens.SessionUIState, reqID string) string {
	for i, og := range ui.Outgoing {
		if og != nil && og.RequestID == reqID {
			slotKey := og.SlotKey
			ui.Outgoing = append(ui.Outgoing[:i], ui.Outgoing[i+1:]...)
			return slotKey
		}
	}
	return ""
}

func popOutgoing(ui *screens.SessionUIState, reqID string) *screens.SessionOutgoingRecord {
	for i, og := range ui.Outgoing {
		if og != nil && og.RequestID == reqID {
			ui.Outgoing = append(ui.Outgoing[:i], ui.Outgoing[i+1:]...)
			og.Restored = true
			return og
		}
	}
	return nil
}
