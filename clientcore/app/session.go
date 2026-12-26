package app

import (
	"bytes"
	"slices"
	"strconv"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/sharedfiles"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/proto"
)

type sessionSlotKind uint8

const (
	slotKindGeneric sessionSlotKind = iota
	slotKindSend
	slotKindResolveApproval
	slotKindAnswerQuestion
	slotKindAnswerPlan
	slotKindFork
	slotKindCancelInput
	slotKindResumeInput
)

type sessionSlotMeta struct {
	_               [0]func()
	requestID       string
	sessionID       string
	machineID       string
	kind            sessionSlotKind
	approvalID      string
	outgoingReqID   string
	questionID      string
	questionIndex   int32
	questionTotal   int32
	submittedMonoMs int64
}

type pendingPlanPreflight struct {
	sessionID string
	machineID string
	slotKey   string
	command   *v1.Command
	shownSeq  uint64
	shownHash []byte
}

type sessionStore struct {
	uiBySession           map[string]*screens.SessionUIState
	uiLastUsedSeq         map[string]uint64
	recentWindow0         string
	recentWindow1         string
	nextUIUseSeq          uint64
	opened                map[string]bool
	watched               map[string]bool
	openingTimers         map[string]bool
	evictWhenUnbuffered   map[string]bool
	slotsByReqID          map[string]string
	slotMeta              map[string]sessionSlotMeta
	pendingPlanPreflights map[string]*pendingPlanPreflight
	pendingCreatePrompts  map[string]*screens.PendingStartPrompt
	pendingDirty          bool
	deadlineWatchDirty    bool
	deadlinePendingClock  bool
	openingWatchDirty     bool
}

const (
	maxIdleSessionUI     = sync.HistoryIdleCount
	maxRecentWindowLimit = 400
)

func (s *sessionStore) dropRecentWindow(sid string, ui *screens.SessionUIState, clearCache bool) {
	if s.recentWindow0 == sid {
		s.recentWindow0, s.recentWindow1 = s.recentWindow1, ""
	} else if s.recentWindow1 == sid {
		s.recentWindow1 = ""
	}
	if ui == nil {
		return
	}
	ui.WindowLimit = 0
	ui.ManagedValid, ui.ManagedHasLocalEarlier, ui.LastAutoValid = false, false, false
	if clearCache {
		ui.ClearTimelineCache()
	}
}

func newSessionStore() *sessionStore {
	return &sessionStore{
		uiBySession:           make(map[string]*screens.SessionUIState),
		uiLastUsedSeq:         make(map[string]uint64),
		opened:                make(map[string]bool),
		watched:               make(map[string]bool),
		openingTimers:         make(map[string]bool),
		evictWhenUnbuffered:   make(map[string]bool),
		slotsByReqID:          make(map[string]string),
		slotMeta:              make(map[string]sessionSlotMeta),
		pendingPlanPreflights: make(map[string]*pendingPlanPreflight),
		pendingCreatePrompts:  make(map[string]*screens.PendingStartPrompt),
	}
}

func (m *Model) ensureSessionStore() *sessionStore {
	if m.sessions == nil {
		m.sessions = newSessionStore()
	}
	return m.sessions
}

func (s *sessionStore) deleteSlotMeta(slotKey string) {
	if s == nil || slotKey == "" {
		return
	}
	if meta, ok := s.slotMeta[slotKey]; ok {
		if meta.requestID != "" {
			delete(s.slotsByReqID, meta.requestID)
		}
		delete(s.slotMeta, slotKey)
	}
	for reqID, sk := range s.slotsByReqID {
		if sk == slotKey {
			delete(s.slotsByReqID, reqID)
		}
	}
}

func (s *sessionStore) touchUI(sid string) {
	if s == nil || sid == "" {
		return
	}
	s.nextUIUseSeq++
	if s.uiLastUsedSeq == nil {
		s.uiLastUsedSeq = make(map[string]uint64)
	}
	s.uiLastUsedSeq[sid] = s.nextUIUseSeq
}

func (s *sessionStore) isActive(sid string) bool {
	return s != nil && sid != "" && (s.opened[sid] || s.watched[sid])
}

func (c *Core) hasSessionListeners() bool {
	if c.m.sessions != nil && (len(c.m.sessions.opened) > 0 || len(c.m.sessions.watched) > 0) {
		return true
	}
	return c.m.sync.HasWatchedSessions()
}

func (s *sessionStore) ensureUIQuiet(sid string) *screens.SessionUIState {
	ui := s.uiBySession[sid]
	if ui == nil {
		ui = screens.NewSessionUIState()
		s.uiBySession[sid] = ui
	}
	return ui
}

func (s *sessionStore) ensureUI(sid string) *screens.SessionUIState {
	ui := s.ensureUIQuiet(sid)
	s.touchUI(sid)
	return ui
}

func (c *Core) onSessionSyncEvent(ev *corev1.Event) {
	if ev == nil {
		return
	}
	if sw := ev.GetSession().GetSessionWatch(); sw != nil && sw.SessionId != "" {
		sid := sw.SessionId
		if sw.Watched {
			store := c.m.ensureSessionStore()
			store.watched[sid] = true
			store.deadlineWatchDirty = true
			store.openingWatchDirty = true
			delete(store.evictWhenUnbuffered, sid)
			store.dropRecentWindow(sid, nil, false)
			if store.uiBySession[sid] != nil {
				store.touchUI(sid)
			} else if c.m.sharedFiles != nil && c.m.sharedFiles.hasEntriesForSession(sid) {
				c.hydrateSessionSharedFilesUI(sid, store.ensureUI(sid))
			}
		} else if store := c.m.sessions; store != nil {
			delete(store.watched, sid)
			delete(store.opened, sid)
			delete(c.m.waitingPages, openedPage{pageSession, sid})
			store.deadlineWatchDirty = true
			store.openingWatchDirty = true
			if ui := store.uiBySession[sid]; ui != nil {
				if ui.ViewerOpen {
					ui.ViewerOpen = false
					ui.ViewerUseSeq = false
					ui.ViewerSeq = 0
					ui.ViewerEventIndex = 0
					ui.ViewerIndex = 0
				}
				if ui.WindowLimit > 0 {
					if ui.WindowLimit > maxRecentWindowLimit {
						ui.WindowLimit = maxRecentWindowLimit
						ui.ManagedValid, ui.ManagedHasLocalEarlier, ui.LastAutoValid = false, false, false
						ui.ClearTimelineCache()
					}
					if store.recentWindow0 != sid {
						evict := ""
						if store.recentWindow1 != sid {
							evict = store.recentWindow1
						}
						store.recentWindow1 = store.recentWindow0
						store.recentWindow0 = sid
						if evict != "" && !store.isActive(evict) {
							store.dropRecentWindow(evict, store.uiBySession[evict], true)
						}
					}
				} else {
					store.dropRecentWindow(sid, ui, false)
				}
				store.evictWhenUnbuffered[sid] = true
			}
		}
	}
}

func hasActiveSharedFileTransfer(files map[string]*sharedfiles.LocalState) bool {
	for _, st := range files {
		if st != nil && (st.Status == sharedfiles.TransferStatusDownloading || st.Status == sharedfiles.TransferStatusPaused) {
			return true
		}
	}
	return false
}

func (c *Core) hasActiveSessionWork(sid string) bool {
	if store := c.m.sessions; store != nil {
		if ui := store.uiBySession[sid]; ui != nil && len(ui.Commands) > 0 {
			return true
		}
		for _, meta := range store.slotMeta {
			if meta.sessionID == sid {
				return true
			}
		}
		for _, pf := range store.pendingPlanPreflights {
			if pf != nil && pf.sessionID == sid {
				return true
			}
		}
	}
	if att := c.m.attachments; att != nil {
		if len(att.outboxBySession[sid]) > 0 {
			return true
		}
		for _, job := range att.resendJobs {
			if job != nil && !job.aborted && job.sessionID == sid {
				return true
			}
		}
	}
	return false
}

func (c *Core) hasRetainedSessionUIState(sid string, ui *screens.SessionUIState) bool {
	if ui == nil {
		return false
	}
	if len(ui.Commands) > 0 ||
		len(ui.Outgoing) > 0 ||
		len(ui.LocalContents) > 0 ||
		len(ui.CancelIntents) > 0 ||
		ui.PendingStartPrompt != nil ||
		len(ui.ApprovalDenyOpen) > 0 ||
		len(ui.ApprovalGate) > 0 ||
		len(ui.QuestionDraftByKey) > 0 ||
		len(ui.QuestionCompleted) > 0 ||
		len(ui.QuestionIndexByID) > 0 ||
		len(ui.LocalResolvedRequestID) > 0 ||
		len(ui.LocalSucceededItems) > 0 ||
		ui.ExternalResolution != nil ||
		(len(ui.DismissedInputIDs) > 0 && c.m.sync.Buffer(sid) != nil) ||
		len(ui.SteerVisibleAfterMs) > 0 ||
		hasActiveSharedFileTransfer(ui.SharedFiles) ||
		ui.ViewerOpen {
		return true
	}
	if store := c.m.sessions; store != nil {
		for _, meta := range store.slotMeta {
			if meta.sessionID == sid {
				return true
			}
		}
		for _, pf := range store.pendingPlanPreflights {
			if pf != nil && pf.sessionID == sid {
				return true
			}
		}
	}
	if att := c.m.attachments; att != nil {
		if d := att.drafts["session:"+sid]; d != nil && (d.text != "" || len(d.items) > 0 || d.sending || d.pendingSend != nil) {
			return true
		}
		if len(att.outboxBySession[sid]) > 0 {
			return true
		}
		for _, job := range att.resendJobs {
			if job != nil && !job.aborted && job.sessionID == sid {
				return true
			}
		}
	}
	return false
}

func (c *Core) gcSessionUIs() {
	store := c.m.sessions
	if store == nil || len(store.uiBySession) == 0 {
		return
	}
	idleCount := 0
	for sid, ui := range store.uiBySession {
		buf := c.m.sync.Buffer(sid)
		if buf == nil && ui != nil {
			store.dropRecentWindow(sid, ui, true)
		}
		if store.isActive(sid) || c.hasRetainedSessionUIState(sid, ui) {
			continue
		}
		if buf == nil && store.evictWhenUnbuffered[sid] {
			delete(store.uiBySession, sid)
			delete(store.uiLastUsedSeq, sid)
			delete(store.evictWhenUnbuffered, sid)
			continue
		}
		idleCount++
	}
	if idleCount <= maxIdleSessionUI {
		return
	}
	type idleCandidate struct {
		sid string
		seq uint64
	}
	idle := make([]idleCandidate, 0, idleCount)
	for sid, ui := range store.uiBySession {
		if store.isActive(sid) || c.hasRetainedSessionUIState(sid, ui) {
			continue
		}
		idle = append(idle, idleCandidate{sid: sid, seq: store.uiLastUsedSeq[sid]})
	}
	slices.SortFunc(idle, func(a, b idleCandidate) int {
		if a.seq != b.seq {
			if a.seq < b.seq {
				return -1
			}
			return 1
		}
		return strings.Compare(a.sid, b.sid)
	})
	excess := len(idle) - maxIdleSessionUI
	for i := 0; i < excess; i++ {
		sid := idle[i].sid
		if ui := store.uiBySession[sid]; ui != nil {
			ui.ClearTimelineCache()
		}
		store.dropRecentWindow(sid, nil, false)
		delete(store.uiBySession, sid)
		delete(store.uiLastUsedSeq, sid)
		delete(store.evictWhenUnbuffered, sid)
	}
}

func (c *Core) viewSession(req *corev1.SessionScreenRequest) (*corev1.ViewModel, error) {
	var sid string
	if req != nil {
		sid = req.SessionId
	}
	snap := c.m.sync.SessionSnapshot(sid)
	var ui *screens.SessionUIState
	if store := c.m.sessions; store != nil {
		ui = store.uiBySession[sid]
		if ui != nil {
			store.touchUI(sid)
		} else if store.isActive(sid) || c.m.sync.Buffer(sid) != nil {
			ui = store.ensureUI(sid)
		}
	} else if c.m.sync.Buffer(sid) != nil {
		ui = c.m.ensureSessionStore().ensureUI(sid)
	}
	if ui == nil {
		ui = screens.NewSessionUIState()
	}
	if len(ui.SharedFiles) == 0 && c.m.sharedFiles != nil && c.m.sharedFiles.hasEntriesForSession(sid) {
		c.hydrateSessionSharedFilesUI(sid, ui)
	}
	reconcileSessionSnapshot(snap, ui)
	vm := screens.BuildSessionView(snap, c.m.state, req, ui)
	return &corev1.ViewModel{
		View: &corev1.ViewModel_Session{
			Session: vm,
		},
	}, nil
}

func computeSessionReconcileKey(snap world.SessionSnapshot, ui *screens.SessionUIState) screens.SessionReconcileKey {
	var startReqID string
	hasStart := ui.PendingStartPrompt != nil
	if hasStart {
		startReqID = ui.PendingStartPrompt.RequestID
	}
	var outSig uint64 = 14695981039346656037 ^ uint64(len(ui.Outgoing))
	for _, og := range ui.Outgoing {
		if og == nil {
			continue
		}
		outSig = (outSig ^ uint64(og.State)) * 1099511628211
		if og.Restored {
			outSig = (outSig ^ 1) * 1099511628211
		}
		for i := 0; i < len(og.RequestID); i++ {
			outSig = (outSig ^ uint64(og.RequestID[i])) * 1099511628211
		}
	}
	return screens.SessionReconcileKey{
		Valid:            true,
		Found:            snap.Found,
		EventRev:         snap.EventRev,
		EventsLen:        len(snap.Events),
		Checkpoint:       snap.Checkpoint,
		HasStartPrompt:   hasStart,
		StartPromptReqID: startReqID,
		OutgoingSig:      outSig,
		DismissedLen:     len(ui.DismissedInputIDs),
		LocalContentsLen: len(ui.LocalContents),
		CancelIntentsLen: len(ui.CancelIntents),
		QuestionCompLen:  len(ui.QuestionCompleted),
		SteerVisibleLen:  len(ui.SteerVisibleAfterMs),
	}
}

func reconcileSessionSnapshot(snap world.SessionSnapshot, ui *screens.SessionUIState) {
	if ui == nil {
		return
	}
	canSkip := snap.EventRev > 0 || (len(snap.Events) == 0 && (snap.Checkpoint != nil || snap.Projection == nil))
	if canSkip && ui.Reconcile.Valid && computeSessionReconcileKey(snap, ui) == ui.Reconcile {
		return
	}
	if snap.Checkpoint != nil && (!ui.Reconcile.Valid || ui.Reconcile.Checkpoint != snap.Checkpoint) {
		for _, a := range snap.Checkpoint.Actions {
			if a == nil {
				continue
			}
			if ap := a.GetApprovalRequested(); ap != nil && ap.ApprovalId != "" {
				ui.LastApprovalSeq[ap.ApprovalId] = a.Seq
			}
			if q := a.GetQuestionAsked(); q != nil && q.QuestionId != "" {
				ui.LastQuestionSeq[q.QuestionId] = a.Seq
			}
		}
		if snap.Checkpoint.PlanEventSeq > 0 {
			ui.LastPlanSeq = snap.Checkpoint.PlanEventSeq
		}
		if len(snap.Checkpoint.PlanScreenHash) > 0 {
			ui.LastPlanHash = slices.Clone(snap.Checkpoint.PlanScreenHash)
		}
	}

	// Reconcile pendingCreatePrompt and outgoing sends against recorded events and projection inputs.
	needStart := ui.PendingStartPrompt != nil
	needOutgoing := len(ui.Outgoing) > 0
	needSteer := len(ui.SteerVisibleAfterMs) > 0
	needLocal := len(ui.LocalContents) > 0
	if needStart || needOutgoing || needSteer || needLocal {
		var userMsgReqs map[string]bool
		var recordedReqs map[string]bool
		var activeInputReqs map[string]bool
		if needSteer || needLocal {
			userMsgReqs = make(map[string]bool)
		}
		if needOutgoing {
			recordedReqs = make(map[string]bool)
		}
		if needLocal {
			activeInputReqs = make(map[string]bool)
		}
		hasUserMsg := false
		for _, ev := range snap.Events {
			if ev == nil {
				continue
			}
			if um := ev.GetUserMessage(); um != nil {
				hasUserMsg = true
				if um.RequestId != "" {
					if recordedReqs != nil {
						recordedReqs[um.RequestId] = true
					}
					if userMsgReqs != nil {
						userMsgReqs[um.RequestId] = true
					}
				}
			}
			if recordedReqs != nil {
				if is := ev.GetInputState(); is != nil && is.RequestId != "" {
					recordedReqs[is.RequestId] = true
				}
			}
		}
		if snap.Projection != nil && (recordedReqs != nil || activeInputReqs != nil) {
			var latestUserSeq uint64
			if activeInputReqs != nil {
				latestUserSeq = screens.LatestUserInputSeq(snap)
				for _, pi := range snap.Projection.PendingInputs {
					if pi != nil && pi.RequestId != "" {
						activeInputReqs[pi.RequestId] = true
					}
				}
			}
			for _, ip := range snap.Projection.Inputs {
				if ip == nil || ip.RequestId == "" {
					continue
				}
				if recordedReqs != nil {
					recordedReqs[ip.RequestId] = true
				}
				if activeInputReqs != nil && !ui.DismissedInputIDs[ip.RequestId] && !screens.IsStaleTerminalInput(ip, latestUserSeq) {
					switch ip.Status {
					case v1.InputStatus_INPUT_STATUS_FAILED,
						v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL,
						v1.InputStatus_INPUT_STATUS_UNCONFIRMED:
						activeInputReqs[ip.RequestId] = true
					}
				}
			}
		}
		if ui.PendingStartPrompt != nil {
			if hasUserMsg {
				ui.PendingStartPrompt = nil
			} else if startInput := screens.FindStartPromptInput(snap.Projection, ui); startInput != nil {
				switch startInput.Status {
				case v1.InputStatus_INPUT_STATUS_CANCELED,
					v1.InputStatus_INPUT_STATUS_FAILED,
					v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL,
					v1.InputStatus_INPUT_STATUS_UNCONFIRMED:
					ui.PendingStartPrompt = nil
				}
			}
		}
		if len(ui.Outgoing) > 0 && len(recordedReqs) > 0 {
			kept := ui.Outgoing[:0]
			for _, og := range ui.Outgoing {
				if og == nil {
					continue
				}
				if og.State == screens.OutgoingSending || og.State == screens.OutgoingSent {
					if recordedReqs[og.RequestID] {
						continue
					}
				} else if recordedReqs[og.RequestID] && og.State == screens.OutgoingUnknown {
					// Once observed in events or InputProjection, clear unknown local duplicate.
					continue
				}
				kept = append(kept, og)
			}
			clear(ui.Outgoing[len(kept):])
			ui.Outgoing = kept
		}
		for reqID := range userMsgReqs {
			delete(ui.SteerVisibleAfterMs, reqID)
		}
		if needLocal {
			pruneSessionLocalContents(ui, userMsgReqs, activeInputReqs)
		}
	}
	if snap.Projection != nil && len(ui.DismissedInputIDs) > 0 {
		exited := snap.Session != nil && snap.Session.Info.GetStatus() == v1.SessionStatus_SESSION_STATUS_EXITED
		keepDismissed := make(map[string]bool, len(snap.Projection.PendingInputs))
		for _, pi := range snap.Projection.PendingInputs {
			if pi != nil && pi.RequestId != "" {
				keepDismissed[pi.RequestId] = true
			}
		}
		if !exited {
			latestUserSeq := screens.LatestUserInputSeq(snap)
			for _, ip := range snap.Projection.Inputs {
				if ip == nil || ip.RequestId == "" || screens.IsStaleTerminalInput(ip, latestUserSeq) {
					continue
				}
				switch ip.Status {
				case v1.InputStatus_INPUT_STATUS_FAILED,
					v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL,
					v1.InputStatus_INPUT_STATUS_UNCONFIRMED:
					keepDismissed[ip.RequestId] = true
				}
			}
		}
		for reqID := range ui.DismissedInputIDs {
			if !keepDismissed[reqID] {
				delete(ui.DismissedInputIDs, reqID)
			}
		}
	}
	if snap.Projection != nil && len(ui.QuestionCompleted) > 0 {
		pendingQ := make(map[string]bool, len(snap.Projection.Questions))
		for _, pq := range snap.Projection.Questions {
			if pq != nil && pq.QuestionId != "" {
				pendingQ[pq.QuestionId] = true
			}
		}
		for qID := range ui.QuestionCompleted {
			if !pendingQ[qID] {
				delete(ui.QuestionCompleted, qID)
				delete(ui.QuestionIndexByID, qID)
			}
		}
	}
	if canSkip {
		ui.Reconcile = computeSessionReconcileKey(snap, ui)
	} else {
		ui.Reconcile = screens.SessionReconcileKey{}
	}
}

func isListMenuSlot(slotKey string) bool {
	return strings.HasPrefix(slotKey, "rename:") ||
		strings.HasPrefix(slotKey, "fork:") ||
		strings.HasPrefix(slotKey, "stop:") ||
		strings.HasPrefix(slotKey, "interrupt:")
}

func tracksSlotSucceededSeq(slotKey string) bool {
	return strings.HasPrefix(slotKey, "rename:") ||
		strings.HasPrefix(slotKey, "set_mode:") ||
		strings.HasPrefix(slotKey, "set_model:") ||
		strings.HasPrefix(slotKey, "compact:") ||
		strings.HasPrefix(slotKey, "fork:") ||
		strings.HasPrefix(slotKey, "stop:") ||
		strings.HasPrefix(slotKey, "resume:") ||
		strings.HasPrefix(slotKey, "interrupt:") ||
		strings.HasPrefix(slotKey, "plan:") ||
		strings.HasPrefix(slotKey, "question:")
}

func isApprovalPendingInSnapshot(snap world.SessionSnapshot, aid string) bool {
	if snap.Projection != nil {
		for _, pa := range snap.Projection.Approvals {
			if pa != nil && pa.ApprovalId == aid {
				return true
			}
		}
		return false
	}
	return snap.Session != nil && snap.Session.Pending.HasApproval && snap.Session.Pending.ApprovalID == aid
}

func isQuestionPendingInSnapshot(snap world.SessionSnapshot, qID string) bool {
	if snap.Projection != nil {
		for _, pq := range snap.Projection.Questions {
			if pq != nil && pq.QuestionId == qID {
				return true
			}
		}
		return false
	}
	return snap.Session != nil && snap.Session.Pending.HasQuestion &&
		snap.Session.Pending.Question != nil && snap.Session.Pending.Question.QuestionID == qID
}

func pruneSessionResolvedTracking(sid string, snap world.SessionSnapshot, ui *screens.SessionUIState) {
	if ui == nil || !snap.Found {
		return
	}
	for k := range ui.ApprovalGate {
		aid, _, _ := strings.Cut(k, "\x00")
		if !isApprovalPendingInSnapshot(snap, aid) {
			delete(ui.ApprovalGate, k)
		}
	}
	shouldKeepItem := func(itemKey string) bool {
		if aid, ok := strings.CutPrefix(itemKey, "approval:"); ok {
			return isApprovalPendingInSnapshot(snap, aid) || ui.ApprovalDenyOpen[aid] || ui.Commands["approval:"+sid+":"+aid] != nil
		}
		if qID, ok := strings.CutPrefix(itemKey, "question:"); ok {
			if isQuestionPendingInSnapshot(snap, qID) {
				return true
			}
			prefix := qID + "#"
			for qKey := range ui.QuestionDraftByKey {
				if strings.HasPrefix(qKey, prefix) {
					return true
				}
			}
			cmdPrefix := "question:" + sid + ":" + prefix
			for slotKey := range ui.Commands {
				if strings.HasPrefix(slotKey, cmdPrefix) {
					return true
				}
			}
			return false
		}
		return false
	}
	for k := range ui.LocalResolvedRequestID {
		if !shouldKeepItem(k) {
			delete(ui.LocalResolvedRequestID, k)
		}
	}
	for k := range ui.LocalSucceededItems {
		if !shouldKeepItem(k) {
			delete(ui.LocalSucceededItems, k)
		}
	}
	if len(ui.QuestionCompleted) > 0 || len(ui.QuestionIndexByID) > 0 {
		for qID := range ui.QuestionCompleted {
			if !isQuestionPendingInSnapshot(snap, qID) {
				delete(ui.QuestionCompleted, qID)
				delete(ui.QuestionIndexByID, qID)
			}
		}
		for qID := range ui.QuestionIndexByID {
			if !isQuestionPendingInSnapshot(snap, qID) {
				delete(ui.QuestionIndexByID, qID)
			}
		}
	}
	if len(ui.SlotSucceededSeq) > 0 {
		qSlotPrefix := "question:" + sid + ":"
		for slotKey := range ui.SlotSucceededSeq {
			if rest, ok := strings.CutPrefix(slotKey, qSlotPrefix); ok {
				qID, _, _ := strings.Cut(rest, "#")
				if qID != "" && !isQuestionPendingInSnapshot(snap, qID) {
					delete(ui.SlotSucceededSeq, slotKey)
				}
			}
		}
	}
	if len(ui.DockFolded) > 0 {
		for fk := range ui.DockFolded {
			if aid, ok := strings.CutPrefix(fk, sid+"|approval|"); ok {
				if !isApprovalPendingInSnapshot(snap, aid) {
					delete(ui.DockFolded, fk)
				}
			} else if qID, ok := strings.CutPrefix(fk, sid+"|question|"); ok {
				if !isQuestionPendingInSnapshot(snap, qID) {
					delete(ui.DockFolded, fk)
				}
			} else if strings.HasPrefix(fk, sid+"|plan|") {
				if snap.Projection == nil || snap.Projection.Plan == nil {
					delete(ui.DockFolded, fk)
				}
			}
		}
	}
}

func pruneSessionLocalContents(ui *screens.SessionUIState, userMsgReqs, activeInputReqs map[string]bool) {
	if ui == nil {
		return
	}
	keep := make(map[string]bool, len(activeInputReqs))
	for reqID := range activeInputReqs {
		keep[reqID] = true
	}
	for _, og := range ui.Outgoing {
		if og != nil && !og.Restored && og.RequestID != "" {
			keep[og.RequestID] = true
		}
	}
	for _, intent := range ui.CancelIntents {
		if intent != nil && intent.SourceReqID != "" {
			keep[intent.SourceReqID] = true
		}
	}
	for reqID := range ui.LocalContents {
		if userMsgReqs[reqID] && !keep[reqID] {
			delete(ui.LocalContents, reqID)
			continue
		}
		if !keep[reqID] {
			delete(ui.LocalContents, reqID)
		}
	}
}

func hasOutgoingReq(ui *screens.SessionUIState, reqID string) bool {
	for _, og := range ui.Outgoing {
		if og != nil && og.RequestID == reqID {
			return true
		}
	}
	return false
}

func (c *Core) noteCreateSessionSubmitted(projectKey string, req *v1.CreateSessionRequest) {
	if req == nil || projectKey == "" {
		return
	}
	store := c.m.ensureSessionStore()
	store.pendingCreatePrompts[projectKey] = &screens.PendingStartPrompt{
		Text:       req.Prompt,
		ImageCount: int32(len(req.ImageIds)),
		FileCount:  int32(len(req.FileIds)),
		CreatedMs:  c.m.sync.NowMs(),
	}
}

func (c *Core) processSessionSettled(
	sc sync.SettledCommand,
	effects *[]*corev1.Effect,
	dirty *sync.DirtyFlags,
) {
	store := c.m.ensureSessionStore()

	// Capture startup prompt onto newly created session.
	if len(sc.SlotKey) > len("create_session:") && sc.SlotKey[:len("create_session:")] == "create_session:" {
		projKey := sc.SlotKey[len("create_session:"):]
		if sc.Category == outcome.Executed && sc.ErrorCode == "" && sc.Result != nil && sc.Result.GetCreateSession() != nil {
			if sess := sc.Result.GetCreateSession().GetSession(); sess != nil && sess.Id != "" {
				if psp := store.pendingCreatePrompts[projKey]; psp != nil && psp.Text != "" {
					ui := store.ensureUI(sess.Id)
					cp := *psp
					cp.RequestID = sc.RequestID
					ui.PendingStartPrompt = &cp
					delete(store.pendingCreatePrompts, projKey)
				}
			}
		}
		return
	}

	slotKey := sc.SlotKey
	if slotKey == "" {
		slotKey = store.slotsByReqID[sc.RequestID]
	}
	delete(store.slotsByReqID, sc.RequestID)
	if slotKey == "" {
		return
	}
	meta, tracked := store.slotMeta[slotKey]
	if !tracked {
		return
	}
	if meta.requestID != "" && sc.RequestID != "" && meta.requestID != sc.RequestID {
		return
	}

	ui := store.ensureUI(meta.sessionID)
	rec := ui.Commands[slotKey]
	if rec != nil && rec.RequestID != "" && sc.RequestID != "" && rec.RequestID != sc.RequestID {
		return
	}
	if rec == nil {
		rec = &screens.SessionCommandRecord{SlotKey: slotKey, RequestID: sc.RequestID}
		ui.Commands[slotKey] = rec
	}
	rec.Busy = false

	switch sc.Category {
	case outcome.Executed:
		if sc.ErrorCode != "" {
			rec.Status = corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED
			rec.Frozen = false
			rec.Expired = false
			rec.ErrorCode = sc.ErrorCode
			rec.ErrorText = screens.ReasonText(sc.ErrorReason)
		} else {
			if tracksSlotSucceededSeq(slotKey) {
				ui.SlotSucceededSeq[slotKey]++
			}
			delete(ui.Commands, slotKey)
			store.deleteSlotMeta(slotKey)
			if meta.kind == slotKindResolveApproval && meta.approvalID != "" {
				ui.LocalSucceededItems["approval:"+meta.approvalID] = true
				delete(ui.ApprovalDenyOpen, meta.approvalID)
				deleteApprovalGates(ui, meta.approvalID)
			}
			if meta.kind == slotKindAnswerQuestion && meta.questionID != "" {
				qKey := meta.questionID + "#" + strconv.Itoa(int(meta.questionIndex))
				delete(ui.QuestionDraftByKey, qKey)
				_, total, _ := findPendingQuestionMeta(c.m.sync.SessionSnapshot(meta.sessionID), meta.questionID, meta.questionIndex)
				if total <= 0 {
					total = meta.questionTotal
				}
				if total > 0 && meta.questionIndex+1 < total {
					ui.QuestionIndexByID[meta.questionID] = meta.questionIndex + 1
				} else {
					ui.QuestionIndexByID[meta.questionID] = meta.questionIndex
					ui.QuestionCompleted[meta.questionID] = true
					ui.LocalSucceededItems["question:"+meta.questionID] = true
				}
			}
			if meta.kind == slotKindFork && sc.Result != nil && sc.Result.GetForkSession() != nil {
				if ns := sc.Result.GetForkSession().GetSession(); ns != nil && ns.Id != "" {
					c.runSyncStep(effects, dirty, func(seedCtx *sync.StepContext) {
						c.m.sync.SeedSession(seedCtx, meta.machineID, ns)
					})
					*effects = append(*effects, lifecycleEff(&corev1.LifecycleEffect{Effect: &corev1.LifecycleEffect_Navigate{
						Navigate: &corev1.NavigateEffect{
							Route:      corev1.NavigateRoute_NAVIGATE_ROUTE_SESSION,
							SessionId:  ns.Id,
							MachineId:  meta.machineID,
							ProjectKey: ns.Cwd,
						},
					}}),
					)
					dirty.Add(true, true, false)
				}
			}
		}
	case outcome.NotSent, outcome.Rejected, outcome.Conflict:
		rec.Status = corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED
		rec.Frozen = false
		rec.Expired = false
		rec.ErrorCode = sc.ErrorCode
		rec.ErrorText = screens.ReasonText(sc.ErrorReason)
	case outcome.Unknown:
		rec.Status = corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN
		rec.Frozen = sc.Frozen
		rec.Expired = sc.Expired
		rec.ErrorCode = sc.ErrorCode
		rec.ErrorText = screens.ReasonText(sc.ErrorReason)
	}

	if meta.kind == slotKindResolveApproval {
		c.recordApprovalQuality(sc, meta.submittedMonoMs, effects)
	}
	if meta.kind == slotKindSend && meta.outgoingReqID != "" {
		store.settleOutgoing(ui, meta.outgoingReqID, sc)
	}
	if meta.kind == slotKindCancelInput && meta.outgoingReqID != "" {
		c.settleCancelInput(store, ui, meta, sc, effects, dirty)
	}
	if isListMenuSlot(slotKey) {
		dirty.Add(true, true, false)
	}
	store.pendingDirty = true
}

func (c *Core) submitSessionCommandDirect(
	ctx *sync.StepContext,
	store *sessionStore,
	ui *screens.SessionUIState,
	sid, machineID, slotKey string,
	kind sessionSlotKind,
	qID string,
	qIdx int32,
	outReqID string,
	cmd *v1.Command,
) {
	reqID, dispatched := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
		SlotKey:   slotKey,
		MachineID: machineID,
		SessionID: sid,
		Command:   cmd,
	})

	var approvalID string
	if ra := cmd.GetResolveApproval(); ra != nil {
		approvalID = ra.ApprovalId
	}
	store.deleteSlotMeta(slotKey)
	store.slotMeta[slotKey] = sessionSlotMeta{
		requestID:       reqID,
		sessionID:       sid,
		machineID:       machineID,
		kind:            kind,
		approvalID:      approvalID,
		outgoingReqID:   outReqID,
		questionID:      qID,
		questionIndex:   qIdx,
		submittedMonoMs: c.m.sync.MonoMs(),
	}
	if reqID != "" {
		store.slotsByReqID[reqID] = slotKey
	}

	rec := ui.Commands[slotKey]
	if rec == nil {
		rec = &screens.SessionCommandRecord{SlotKey: slotKey}
		ui.Commands[slotKey] = rec
	}
	rec.RequestID = reqID
	rec.Command = cmd
	if rec.SubmittedAtMs == 0 {
		rec.SubmittedAtMs = c.m.sync.NowMs()
	}
	if dispatched {
		rec.Status = corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_PENDING
		rec.Busy = true
		rec.ErrorCode = ""
		rec.ErrorText = nil
	}

	if kind == slotKindSend && cmd.GetSend() != nil && outReqID != "" {
		sr := cmd.GetSend()
		ui.LocalContents[outReqID] = &screens.LocalSentContent{
			RequestID: outReqID,
			Text:      sr.Text,
			ImageIDs:  append([]string(nil), sr.ImageIds...),
			FileIDs:   append([]string(nil), sr.FileIds...),
			Mode:      sr.Mode,
		}
		og := findOrAppendOutgoing(ui, outReqID, slotKey, sr, c.m.sync.NowMs())
		if dispatched {
			og.State = screens.OutgoingSending
			og.ErrorCode = ""
			og.ErrorText = nil
		}
		c.maybeStartCodexSteerGrace(ctx, ui, og, sid)
	}
	if isListMenuSlot(slotKey) {
		ctx.Dirty.Add(true, true, false)
	}
	store.pendingDirty = true
}

func setPlanPreflightFailed(rec *screens.SessionCommandRecord, code string, errText *corev1.Text) {
	rec.Busy = false
	rec.Status = corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED
	rec.Frozen = false
	rec.Expired = false
	rec.ErrorCode = code
	rec.ErrorText = errText
}

func (c *Core) submitPlanPreflight(
	ctx *sync.StepContext,
	store *sessionStore,
	ui *screens.SessionUIState,
	sid, machineID, slotKey string,
	cmd *v1.Command,
) {
	rec := ui.Commands[slotKey]
	if rec == nil {
		rec = &screens.SessionCommandRecord{SlotKey: slotKey}
		ui.Commands[slotKey] = rec
	}
	rec.Command = cmd
	if rec.SubmittedAtMs == 0 {
		rec.SubmittedAtMs = c.m.sync.NowMs()
	}

	ap := cmd.GetAnswerPlan()
	if ap == nil || ap.ObservedEventSeq == 0 || len(ap.ObservedScreenHash) == 0 {
		setPlanPreflightFailed(rec, "failed_precondition", text.Msg(text.KeyErrorsThePlanDisplayChangedReviewItAgain))
		store.pendingDirty = true
		return
	}

	liveCmd := &v1.Command{
		ProtocolVersion: sync.PeerVersion,
		Kind: &v1.Command_GetLiveSnapshot{
			GetLiveSnapshot: &v1.GetLiveSnapshotRequest{SessionId: sid},
		},
	}
	liveReqID, dispatched := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
		SlotKey:   "",
		MachineID: machineID,
		SessionID: sid,
		Command:   liveCmd,
	})
	if !dispatched || liveReqID == "" {
		setPlanPreflightFailed(rec, "failed_precondition", nil)
		store.pendingDirty = true
		return
	}

	for reqID, prev := range store.pendingPlanPreflights {
		if prev != nil && prev.slotKey == slotKey {
			delete(store.pendingPlanPreflights, reqID)
		}
	}
	store.pendingPlanPreflights[liveReqID] = &pendingPlanPreflight{
		sessionID: sid,
		machineID: machineID,
		slotKey:   slotKey,
		command:   proto.CloneOf(cmd),
		shownSeq:  ap.ObservedEventSeq,
		shownHash: slices.Clone(ap.ObservedScreenHash),
	}
	rec.RequestID = liveReqID
	rec.Status = corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_PENDING
	rec.Busy = true
	rec.Frozen = false
	rec.Expired = false
	rec.ErrorCode = ""
	rec.ErrorText = nil
	store.pendingDirty = true
}

func (c *Core) settlePlanPreflight(
	sc sync.SettledCommand,
	effects *[]*corev1.Effect,
	dirty *sync.DirtyFlags,
) bool {
	store := c.m.ensureSessionStore()
	pf, ok := store.pendingPlanPreflights[sc.RequestID]
	if !ok || pf == nil {
		return false
	}
	delete(store.pendingPlanPreflights, sc.RequestID)

	c.runSyncStep(effects, dirty, func(ctx *sync.StepContext) {
		ui := store.ensureUI(pf.sessionID)
		rec := ui.Commands[pf.slotKey]
		if rec == nil {
			rec = &screens.SessionCommandRecord{SlotKey: pf.slotKey}
			ui.Commands[pf.slotKey] = rec
		}

		var fresh *v1.LiveSnapshot
		if sc.Category == outcome.Executed && sc.ErrorCode == "" && sc.Result != nil {
			fresh = sc.Result.GetLiveSnapshot()
		}
		if fresh == nil {
			errTxt := screens.ReasonText(sc.ErrorReason)
			code := sc.ErrorCode
			if code == "" && errTxt == nil {
				code = "failed_precondition"
			}
			setPlanPreflightFailed(rec, code, errTxt)
			store.pendingDirty = true
			ctx.Dirty.Add(true, true, false)
			ctx.Dirty.MarkSessionData()
		} else {
			c.m.sync.ApplyLiveSnapshot(ctx, pf.sessionID, fresh)
			snap := c.m.sync.SessionSnapshot(pf.sessionID)
			reconcileSessionSnapshot(snap, ui)

			planOpen := fresh.GetSession() == nil || fresh.GetSession().GetPlanOpen()
			matches := planOpen &&
				fresh.PlanEventSeq > 0 &&
				fresh.PlanEventSeq == pf.shownSeq &&
				len(fresh.PlanScreenHash) == 32 &&
				bytes.Equal(fresh.PlanScreenHash, pf.shownHash)
			if !matches {
				setPlanPreflightFailed(rec, "failed_precondition", text.Msg(text.KeyErrorsThePlanDisplayChangedReviewItAgain))
				store.pendingDirty = true
			} else {
				cmd := proto.CloneOf(pf.command)
				if ap := cmd.GetAnswerPlan(); ap != nil {
					ap.ObservedEventSeq = fresh.PlanEventSeq
					ap.ObservedScreenHash = slices.Clone(fresh.PlanScreenHash)
				}
				c.submitSessionCommandDirect(ctx, store, ui, pf.sessionID, pf.machineID, pf.slotKey, slotKindAnswerPlan, "", 0, "", cmd)
			}
		}
	})
	return true
}

func (s *sessionStore) settleOutgoing(ui *screens.SessionUIState, reqID string, sc sync.SettledCommand) {
	for _, og := range ui.Outgoing {
		if og == nil || og.RequestID != reqID {
			continue
		}
		switch sc.Category {
		case outcome.Executed:
			if sc.ErrorCode != "" {
				og.State = screens.OutgoingFailed
				og.Frozen = false
				og.Expired = false
				og.ErrorCode = sc.ErrorCode
				og.ErrorText = screens.ReasonText(sc.ErrorReason)
			} else {
				og.State = screens.OutgoingSent
				og.Frozen = false
				og.Expired = false
				og.ErrorCode = ""
				og.ErrorText = nil
			}
		case outcome.NotSent, outcome.Rejected, outcome.Conflict:
			og.State = screens.OutgoingFailed
			og.Frozen = false
			og.Expired = false
			og.ErrorCode = sc.ErrorCode
			og.ErrorText = screens.ReasonText(sc.ErrorReason)
		case outcome.Unknown:
			og.State = screens.OutgoingUnknown
			og.Frozen = sc.Frozen
			og.Expired = sc.Expired
			og.ErrorCode = sc.ErrorCode
			og.ErrorText = screens.ReasonText(sc.ErrorReason)
		}
		return
	}
}
