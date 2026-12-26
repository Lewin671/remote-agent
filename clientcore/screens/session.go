package screens

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/images"
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/sharedfiles"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

const (
	// DefaultSessionWindowLimit bounds initial tail rendering when callers omit limit.
	DefaultSessionWindowLimit = 80
	highContextThresholdPct   = 80
	turnDurationMinMs         = 1000
	minutesHourSec            = 3600
)

// SessionCommandRecord tracks one command slot's submission and settle lifecycle.
type SessionCommandRecord struct {
	_                   [0]func()
	SlotKey             string
	RequestID           string
	Status              corev1.SessionCommandStatus
	Busy                bool
	Frozen              bool
	Expired             bool
	ErrorCode           string
	ErrorText           *corev1.Text
	Command             *v1.Command
	SubmittedAtMs       int64
	SubmittedSummary    *corev1.Text
	DenySubmit          bool
	SubmittedOptionNums []int32
	SubmittedPlanChoice v1.PlanChoice
}

// SessionOutgoingState is Core's internal pre-projection delivery state for a client send.
type SessionOutgoingState uint8

const (
	OutgoingSending SessionOutgoingState = iota
	OutgoingSent
	OutgoingFailed
	OutgoingUnknown
)

// CancelIntentKind identifies the follow-up action after a CancelInput command settles.
type CancelIntentKind uint8

const (
	CancelIntentCancel CancelIntentKind = iota
	CancelIntentCancelAll
	CancelIntentPromote
	CancelIntentRestore
)

// SessionCancelIntent holds message content across a pending CancelInput command.
type SessionCancelIntent struct {
	Kind           CancelIntentKind
	SourceReqID    string
	Text           string
	ImageIDs       []string
	FileIDs        []string
	Mode           v1.SendMode
	HasAttachments bool
	ReplaceDraft   bool
}

// LocalSentContent retains local text/attachments for retry, promote and restore.
type LocalSentContent struct {
	RequestID        string
	Text             string
	ImageIDs         []string
	FileIDs          []string
	Mode             v1.SendMode
	LocalAttachments []*corev1.OutboxAttachmentSummary
}

// SessionOutgoingRecord tracks one outgoing user message from send until projection/dismissal.
type SessionOutgoingRecord struct {
	RequestID         string
	SlotKey           string
	Text              string
	ImageIDs          []string
	FileIDs           []string
	Mode              v1.SendMode
	State             SessionOutgoingState
	Frozen            bool
	Expired           bool
	ErrorCode         string
	ErrorText         *corev1.Text
	Restored          bool
	RestoredFromCrash bool
	Resending         bool
	LocalAttachments  []*corev1.OutboxAttachmentSummary
	CreatedMs         int64
	VisibleAfterMs    int64
}

// PendingStartPrompt captures the initial prompt passed to CreateSession until recorded in timeline.
type PendingStartPrompt struct {
	RequestID  string
	Text       string
	ImageCount int32
	FileCount  int32
	CreatedMs  int64
}

// SessionReconcileKey tracks the last reconciled snapshot and UI transient state
// so repeated View(Session) calls can skip redundant O(N) event scans.
type SessionReconcileKey struct {
	Valid            bool
	Found            bool
	EventRev         uint64
	EventsLen        int
	Checkpoint       *v1.LiveSnapshot
	HasStartPrompt   bool
	StartPromptReqID string
	OutgoingSig      uint64
	DismissedLen     int
	LocalContentsLen int
	CancelIntentsLen int
	QuestionCompLen  int
	SteerVisibleLen  int
}

// ApprovalSurfaceMeasurement records the latest discrete layout/scroll facts
// reported by one approval surface (Dock or Page).
type ApprovalSurfaceMeasurement struct {
	Measured  bool
	Overflows bool
	AtBottom  bool
	LastSeq   uint64
}

// ApprovalGateState holds Core's safety gate state for one (approval_id, body_version):
// a seen_bottom latch shared across Dock and Page, plus independent live surface measurements.
type ApprovalGateState struct {
	SeenBottom bool
	Dock       ApprovalSurfaceMeasurement
	Page       ApprovalSurfaceMeasurement
}

// SurfaceSlot returns the mutable measurement slot for the given approval surface.
func (g *ApprovalGateState) SurfaceSlot(isPage bool) *ApprovalSurfaceMeasurement {
	if isPage {
		return &g.Page
	}
	return &g.Dock
}

// SessionUIState holds per-session client UI state owned by Core (slots, outgoing sends, tray actions, dock steps).
type SessionUIState struct {
	Commands                             map[string]*SessionCommandRecord
	SlotSucceededSeq                     map[string]uint64
	ApprovalDenyOpen                     map[string]bool
	ApprovalGate                         map[string]*ApprovalGateState
	QuestionDraftByKey                   map[string][]int32
	QuestionCompleted                    map[string]bool
	LocalResolvedRequestID               map[string]string
	LocalSucceededItems                  map[string]bool
	ExternalResolution                   *corev1.SessionResolutionNoticeView
	Outgoing                             []*SessionOutgoingRecord
	LocalContents                        map[string]*LocalSentContent
	CancelIntents                        map[string]*SessionCancelIntent
	DismissedInputIDs                    map[string]bool
	SteerVisibleAfterMs                  map[string]int64
	SteerGraceNextTargetMs               int64
	ApprovalDeadlineTargetMs             int64
	ApprovalUrgentTargetMs               int64
	OpeningWaiting                       bool
	OpeningStage                         corev1.SessionOpeningStage
	DockFolded                           map[string]bool
	QuestionIndexByID                    map[string]int32
	PendingStartPrompt                   *PendingStartPrompt
	LastApprovalSeq                      map[string]uint64
	LastQuestionSeq                      map[string]uint64
	LastPlanSeq                          uint64
	LastPlanHash                         []byte
	LookupError                          string
	SharedFiles                          map[string]*sharedfiles.LocalState
	SharedFilesRev                       uint64
	ViewerOpen                           bool
	ViewerUseSeq                         bool
	ViewerSeq                            uint64
	ViewerEventIndex                     int32
	ViewerIndex                          int32
	WindowLimit                          int32
	ManagedValid, ManagedHasLocalEarlier bool
	ManagedEventRev, ManagedFirstSeq     uint64
	ManagedTotalItems                    int32
	LastAutoValid                        bool
	LastAutoEventRev, LastAutoFirstSeq   uint64
	LastAutoTotalItems                   int32
	Reconcile                            SessionReconcileKey
	Swarm                                bool
	timeline                             *timelineCache
}

// ViewerImageAnchor records a viewer image's (seq, event_image_index) identity in session order.
type ViewerImageAnchor struct {
	Seq             uint64
	EventImageIndex int32
}

// ClearTimelineCache releases cached timeline items when the underlying event buffer is evicted.
func (ui *SessionUIState) ClearTimelineCache() {
	if ui != nil {
		ui.timeline = nil
		ui.ManagedValid = false
		ui.ManagedHasLocalEarlier = false
	}
}

// HasTimelineCache reports whether ui currently retains cached timeline items.
func (ui *SessionUIState) HasTimelineCache() bool {
	return ui != nil && ui.timeline != nil
}

// NewSessionUIState allocates an initialized SessionUIState.
func NewSessionUIState() *SessionUIState {
	return &SessionUIState{
		Commands:               make(map[string]*SessionCommandRecord),
		SlotSucceededSeq:       make(map[string]uint64),
		ApprovalDenyOpen:       make(map[string]bool),
		QuestionDraftByKey:     make(map[string][]int32),
		QuestionCompleted:      make(map[string]bool),
		LocalResolvedRequestID: make(map[string]string),
		LocalSucceededItems:    make(map[string]bool),
		LocalContents:          make(map[string]*LocalSentContent),
		CancelIntents:          make(map[string]*SessionCancelIntent),
		DismissedInputIDs:      make(map[string]bool),
		SteerVisibleAfterMs:    make(map[string]int64),
		QuestionIndexByID:      make(map[string]int32),
		LastApprovalSeq:        make(map[string]uint64),
		LastQuestionSeq:        make(map[string]uint64),
		SharedFiles:            make(map[string]*sharedfiles.LocalState),
		DockFolded:             make(map[string]bool),
	}
}

// BuildSessionPendingTray builds only the composer pending-input tray without
// running timeline, Markdown, image-viewer, or managed-window side effects.
func BuildSessionPendingTray(
	in world.SessionSnapshot,
	st *State,
	sid string,
	ui *SessionUIState,
) *corev1.SessionPendingTrayView {
	if !in.Found {
		return nil
	}
	if ui == nil {
		ui = NewSessionUIState()
	}
	ls := findListSession(st, sid, in.Session)
	lm := findListMachine(st, ls, in.Machine)
	agent := sessionEffectiveAgent(ls, in.Session)
	caps := lists.AgentInfo(agent)
	header := buildSessionHeader(in, st, ls, lm, caps, nil, false)
	waitingAnswer := false
	if p := in.Projection; p != nil {
		for _, pa := range p.Approvals {
			if pa != nil && !ui.LocalSucceededItems["approval:"+pa.ApprovalId] {
				waitingAnswer = true
				break
			}
		}
		if !waitingAnswer && len(p.Questions) > 0 {
			waitingAnswer = true
		}
	}
	starting := ls != nil && ls.Info != nil && ls.Info.Status == v1.SessionStatus_SESSION_STATUS_STARTING
	inputWait := ""
	if ls != nil && ls.Info != nil {
		inputWait = ls.Info.InputWait
	}
	nowMs := int64(0)
	if st != nil {
		nowMs = st.Cal.NowMs
	}
	return buildSessionPendingTray(trayBuildParams{
		sid:           ls.ID,
		in:            in,
		st:            st,
		lm:            lm,
		caps:          caps,
		ui:            ui,
		onlineReady:   header.Capabilities.CanSend,
		exited:        header.Exited,
		starting:      starting,
		runningTurn:   in.Projection != nil && in.Projection.Running,
		waitingAnswer: waitingAnswer,
		inputWait:     inputWait,
		nowMs:         nowMs,
	})
}

// BuildSessionView constructs the full SessionViewModel from sync state, world state, and UI state.
func BuildSessionView(
	in world.SessionSnapshot,
	st *State,
	req *corev1.SessionScreenRequest,
	ui *SessionUIState,
) *corev1.SessionViewModel {
	if ui == nil {
		ui = NewSessionUIState()
	}
	var sid string
	var win *corev1.SessionWindowRequest
	if req != nil {
		sid = req.SessionId
		win = req.Window
	}

	ls := findListSession(st, sid, in.Session)
	lm := findListMachine(st, ls, in.Machine)
	agent := sessionEffectiveAgent(ls, in.Session)
	caps := lists.AgentInfo(agent)

	var modelsResp *v1.ListModelsResponse
	var hasModels, modelsLoading bool
	var modelsErr string
	var modelsErrText *corev1.Text
	if ls != nil && ls.MachineID != "" {
		if entry := st.MachineModels[MachineAgentKey{MachineID: ls.MachineID, Agent: agent}]; entry != nil {
			modelsLoading = entry.Loading
			modelsResp = entry.Response
			hasModels = entry.Loaded && entry.Response != nil
			modelsErr = entry.Error
			modelsErrText = entry.ErrorText
		}
	}

	header := buildSessionHeader(in, st, ls, lm, caps, modelsResp, hasModels)
	actions := buildSessionActions(in, st, ls, lm, header, caps, modelsResp, hasModels, modelsLoading, modelsErrText, modelsErr, ui)
	dock := buildSessionDock(in, st, ls, lm, header, caps, ui)
	composer := buildSessionComposer(in, st, ls, lm, header, actions, caps, dock, ui)
	bottomCard := buildSessionBottomCard(in, st, lm, header, composer, ui, sid)
	timeline, refsBySeq := buildSessionTimeline(in, st, ls, lm, header, caps, win, ui)
	if stage := effectiveOpeningStage(in, ui); stage != corev1.SessionOpeningStage_SESSION_OPENING_STAGE_UNSPECIFIED {
		timeline.OpeningStage = stage
		if stage == corev1.SessionOpeningStage_SESSION_OPENING_STAGE_SLOW {
			timeline.OpeningSlowText = text.Msg(text.KeySessionOpeningSlow)
		}
		if !header.Found && header.AbsentStage != corev1.SessionOpeningStage_SESSION_OPENING_STAGE_MISSING &&
			header.AbsentStage != corev1.SessionOpeningStage_SESSION_OPENING_STAGE_LOOKUP_FAILED {
			header.AbsentStage = stage
			switch stage {
			case corev1.SessionOpeningStage_SESSION_OPENING_STAGE_SLOW:
				header.AbsentBody = timeline.OpeningSlowText
				header.AbsentCanRetry = true
			case corev1.SessionOpeningStage_SESSION_OPENING_STAGE_PLACEHOLDER:
				if in.Conn == lists.ConnConnected {
					header.AbsentBody = text.Msg(text.KeyCommonLoading)
				} else {
					header.AbsentBody = text.Msg(text.KeySessionIosConnectRead)
				}
			}
		}
	}
	imageViewer := images.BuildViewerView(
		ui.ViewerOpen,
		ui.ViewerUseSeq,
		ui.ViewerSeq,
		ui.ViewerEventIndex,
		ui.ViewerIndex,
		timeline.ViewerImages,
		refsBySeq,
		header,
		timeline.Loaded,
	)

	return &corev1.SessionViewModel{
		SessionId:   sid,
		Header:      header,
		Actions:     actions,
		Dock:        dock,
		Composer:    composer,
		Timeline:    timeline,
		ImageViewer: imageViewer,
		BottomCard:  bottomCard,
	}
}

// SessionOpeningWaiting reports whether a session is still waiting for its initial metadata or timeline rows.
func SessionOpeningWaiting(in world.SessionSnapshot, ui *SessionUIState) bool {
	if !in.Found {
		return !((in.SessionsListed && !in.LookingUp) || (in.LookupFailed && !in.LookingUp))
	}
	if in.Loaded || !in.Error.IsZero() || in.Retired {
		return false
	}
	if ui != nil && (ui.PendingStartPrompt != nil || len(ui.Outgoing) > 0) {
		return false
	}
	return in.RetryingCorruptCache || len(in.Events) == 0 || (in.AwaitingCache && !in.Backfilling)
}

func effectiveOpeningStage(in world.SessionSnapshot, ui *SessionUIState) corev1.SessionOpeningStage {
	if !SessionOpeningWaiting(in, ui) {
		return corev1.SessionOpeningStage_SESSION_OPENING_STAGE_UNSPECIFIED
	}
	stage := corev1.SessionOpeningStage_SESSION_OPENING_STAGE_HIDDEN
	if ui != nil && ui.OpeningStage != corev1.SessionOpeningStage_SESSION_OPENING_STAGE_UNSPECIFIED {
		stage = ui.OpeningStage
	}
	if stage == corev1.SessionOpeningStage_SESSION_OPENING_STAGE_SLOW && in.Conn != lists.ConnConnected {
		return corev1.SessionOpeningStage_SESSION_OPENING_STAGE_PLACEHOLDER
	}
	return stage
}

func findListSession(st *State, sid string, raw *lists.Session) *lists.Session {
	if st != nil && sid != "" {
		if s := lists.FindSession(st.World.Sessions, sid); s != nil {
			return s
		}
	}
	return raw
}

func mapSessionConnState(c lists.ConnectionKind) corev1.ConnState {
	switch c {
	case lists.ConnConnected:
		return corev1.ConnState_CONN_STATE_CONNECTED
	case lists.ConnReconnecting:
		return corev1.ConnState_CONN_STATE_RECONNECTING
	case lists.ConnOffline:
		return corev1.ConnState_CONN_STATE_OFFLINE
	case lists.ConnNoNetwork:
		return corev1.ConnState_CONN_STATE_NO_NETWORK
	default:
		return corev1.ConnState_CONN_STATE_CONNECTING
	}
}

func findListMachine(st *State, ls *lists.Session, raw *lists.Machine) *lists.Machine {
	if st != nil && ls != nil && ls.MachineID != "" {
		if m := findMachine(st, ls.MachineID); m != nil {
			return m
		}
	}
	return raw
}

func sessionEffectiveAgent(ls *lists.Session, raw *lists.Session) v1.Agent {
	if ls != nil {
		return lists.SessionAgent(ls)
	}
	if raw != nil {
		return lists.SessionAgent(raw)
	}
	return lists.DefaultAgent
}

func commandSlotState(ui *SessionUIState, slotKey string, expiredText, unknownText *corev1.Text) *corev1.SessionCommandState {
	out := &corev1.SessionCommandState{
		SlotKey: slotKey,
		Status:  corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_IDLE,
	}
	if ui == nil {
		return out
	}
	if ui.SlotSucceededSeq != nil {
		out.SucceededSeq = ui.SlotSucceededSeq[slotKey]
	}
	rec := ui.Commands[slotKey]
	if rec == nil {
		return out
	}
	out.RequestId = rec.RequestID
	out.Status = rec.Status
	out.Busy = rec.Busy || rec.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_PENDING
	out.Frozen = !out.Busy && rec.Frozen
	out.Expired = !out.Busy && rec.Expired
	out.Failed = !out.Busy && (rec.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED ||
		rec.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN ||
		rec.Frozen || rec.Expired)
	out.ErrorCode = rec.ErrorCode
	out.ErrorText = rec.ErrorText
	submittedSummary := commandSubmittedSummary(ui, slotKey)
	switch rec.Status {
	case corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED:
		out.CanRetry = true
		out.StatusText = rec.ErrorText
	case corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN:
		out.CanAbandon = true
		out.CanRetry = !rec.Expired
		if rec.Expired && expiredText != nil {
			out.StatusText = expiredText
		} else if unknownText != nil {
			out.StatusText = unknownText
		} else {
			out.StatusText = rec.ErrorText
		}
	}
	if out.Busy {
		out.ResultText = submittedSummary
	} else if out.Failed {
		out.ResultText = firstText(out.StatusText, out.ErrorText)
		if out.ResultText == nil && out.ErrorCode != "" {
			out.ResultText = text.Plain(out.ErrorCode)
		}
	}
	return out
}

func commandSubmittedSummary(ui *SessionUIState, slotKey string) *corev1.Text {
	rec := commandRec(ui, slotKey)
	if rec == nil {
		return nil
	}
	if rec.SubmittedSummary != nil {
		return rec.SubmittedSummary
	}
	if rec.Command != nil {
		if ra := rec.Command.GetResolveApproval(); ra != nil {
			return ApprovalSummaryText(ra.Allow, ra.Always)
		}
		if sm := rec.Command.GetSetModel(); sm != nil && sm.Model != "" {
			return text.Plain(sm.Model)
		}
	}
	return nil
}

func firstText(ts ...*corev1.Text) *corev1.Text {
	for _, t := range ts {
		if t != nil {
			return t
		}
	}
	return nil
}

func commandRec(ui *SessionUIState, slotKey string) *SessionCommandRecord {
	if ui == nil {
		return nil
	}
	return ui.Commands[slotKey]
}

func commandLocked(cmd *corev1.SessionCommandState) bool {
	return cmd != nil && (cmd.Busy || cmd.Frozen || cmd.Expired || (cmd.Failed && !cmd.CanRetry))
}

func denySubmitDisabled(baseLocked bool, cmd *corev1.SessionCommandState) bool {
	return baseLocked || (cmd != nil && (cmd.Busy || cmd.Expired || (cmd.Failed && !cmd.CanRetry)))
}

func trayFailureReasonText(agentName, rawCode string, errText *corev1.Text) *corev1.Text {
	switch rawCode {
	case "image_not_recognized":
		return text.Msg(text.KeyComposerImagesUnrecognized, text.Str("agent", agentName))
	case "timeout":
		return text.Msg(text.KeyComposerReadyTimeout)
	case "restarted":
		return text.Msg(text.KeyComposerComputerRestarted)
	case "write_failed":
		return text.Msg(text.KeyComposerWriteFailed)
	case "exited":
		return text.Msg(text.KeySessionEnded)
	case "input_changed":
		return text.Msg(text.KeyComposerNotWritten)
	}
	if errText != nil {
		return errText
	}
	if rawCode == "" {
		return text.Msg(text.KeyComposerAndroidUnknownReason)
	}
	return text.Plain(rawCode)
}
