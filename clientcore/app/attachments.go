package app

import (
	"slices"
	"strconv"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/attachments"
	"github.com/Lewin671/remote-agent/clientcore/domain/blobtransfer"
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/sharedfiles"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

type attUploadPhase uint8

const (
	attPhaseIdle attUploadPhase = iota
	attPhaseQueuedPrepare
	attPhasePreparing
	attPhaseQueuedUpload
	attPhaseBegin
	attPhaseStatusProbe
	attPhaseReadingChunk
	attPhasePuttingChunk
	attPhaseCompleting
	attPhasePollDelay
	attPhaseWaitingReconnect
	attPhaseWaitingOnline
)

const (
	attOwnerDraft                 uint8 = 0
	attOwnerResend                uint8 = 1
	draftNoticeTimerPrefix              = "draft_notice:"
	draftNoticeHoldMs                   = 4000
	draftWriteDebounceTimerPrefix       = "draft_write:"
	draftWriteDebounceMs                = 300
	draftWriteMaxWaitTimerPrefix        = "draft_write_max:"
	draftWriteMaxWaitMs                 = 2000
)

type attPrepareRef struct {
	ownerKind  uint8
	ownerKey   string
	itemID     string
	generation uint64
}

type attActiveUploadMeta struct {
	ownerKind  uint8
	ownerKey   string
	itemID     string
	generation uint64
	step       attUploadPhase
	machineID  string
	transferID string
}

type attTransferRef struct {
	machineID  string
	transferID string
}

type attWriteOpKind uint8

const (
	attWriteKindDraft attWriteOpKind = iota + 1
	attWriteKindPreSendOutbox
	attWriteKindResendOutbox
	attWriteKindFailedResendOutbox
)

type attWriteOpMeta struct {
	kind      attWriteOpKind
	draftKey  string
	sessionID string
	requestID string
	outboxKey string
	writeSeq  uint64
}

type attSlotReservation struct {
	images int32
	files  int32
}

type draftLoadState uint8

const (
	draftLoadUnloaded draftLoadState = iota
	draftLoadLoading
	draftLoadLoaded
	draftLoadFailed
)

type pendingDraftWriteBarrier struct {
	pendingLoad bool
	writeSeq    uint64
	outboxKey   string
	sessionID   string
	requestID   string
}

type pendingLocalReleaseBarrier struct {
	writeSeq uint64
	refs     []string
}

type attPendingSend struct {
	sessionID  string
	machineID  string
	requestID  string
	text       string
	draftText  string
	clearSwarm bool
	mode       v1.SendMode
	original   bool
	itemIDs    []string
	imageIDs   []string
	fileIDs    []string
	items      []*attItem
	writeOpID  uint64
	outboxKey  string
}

type attItem struct {
	id          string
	kind        corev1.AttachmentItemKind
	isVideo     bool
	fileName    string
	displayName string
	mimeType    string
	sizeBytes   int64
	sha256      []byte

	imageFormat       v1.ImageFormat
	width             int32
	height            int32
	preparedOriginal  bool
	hasOriginalSource bool
	hasPrepared       bool

	hasDuration bool
	durationMs  int64

	sourceRef   string
	preparedRef string
	thumbRef    string

	state             corev1.AttachmentItemState
	phase             attUploadPhase
	generation        uint64
	transferID        string
	targetMachineID   string
	uploadedMachineID string
	remoteID          string
	expiresMs         int64

	chunkBytes             int32
	persistedBytes         int64
	progress               float64
	progressPct            int32
	beginDone              bool
	stepRetries            int
	completePolls          int
	restartedOnce          bool
	retriedReconnect       bool
	reconnect              blobtransfer.ReconnectWindow
	emptyChunkSent         bool
	pendingChunkOff        int64
	pendingChunkLen        int64
	statusProbeForComplete bool
	pausedByStop           bool

	activeOpID  uint64
	activeReqID string

	remoteOnly bool
	problem    *corev1.ImageProblemView
	fileError  *corev1.Text
}

type attDraft struct {
	scope           *corev1.DraftScope
	key             string
	targetMachineID string
	text            string
	textRev         uint64
	original        bool
	items           []*attItem
	reservations    map[string]attSlotReservation
	notice          *corev1.Text
	storageError    *corev1.Text

	loadState            draftLoadState
	activated            bool
	hasLocalTextEdit     bool
	pendingAppends       []string
	activeLoadOpID       uint64
	loadStartTextRev     uint64
	activeWriteOpID      uint64
	writeSeq             uint64
	dirtyWrite           bool
	writeDebouncePending bool
	pendingOutboxDeletes []pendingDraftWriteBarrier
	pendingLocalReleases []pendingLocalReleaseBarrier

	sending     bool
	pendingSend *attPendingSend

	viewerOpen          bool
	viewerIndex         int32
	expiryTimerTargetMs int64
}

type attOutboxRecord struct {
	sessionID         string
	requestID         string
	machineID         string
	text              string
	mode              v1.SendMode
	original          bool
	imageIDs          []string
	fileIDs           []string
	items             []*attItem
	createdMs         int64
	restoredFromCrash bool
	storageKey        string
	persisted         bool
}

type attResendJob struct {
	sessionID       string
	machineID       string
	sourceRequestID string
	newRequestID    string
	text            string
	mode            v1.SendMode
	original        bool
	items           []*attItem
	writeOpID       uint64
	outboxKey       string
	aborted         bool
}

type attNewSessionStart struct {
	projectKey string
	requestID  string
	machineID  string
	prompt     string
	promptRev  uint64
	itemIDs    []string
	transfers  []attTransferRef
}

type attManager struct {
	configured               bool
	syncStopped              bool
	persistDrafts            bool
	persistOutbox            bool
	hasPersistedPreparedImgs bool
	storageLockedByOther     bool

	nextOpID       uint64
	nextItemSeq    uint64
	activeListOpID uint64

	drafts            map[string]*attDraft
	forgottenSessions map[string]bool

	outbox           map[string]*attOutboxRecord
	outboxBySession  map[string][]string
	resendJobs       map[string]*attResendJob
	newSessionStarts map[string]*attNewSessionStart

	activePrepareOpID uint64
	activePrepareRef  attPrepareRef
	prepareQueue      []attPrepareRef

	activeFileUpload *attPrepareRef
	fileUploadQueue  []attPrepareRef

	inFlightReqs    blobInFlightTracker[attActiveUploadMeta]
	readOpToMeta    map[uint64]attPrepareRef
	prepareOpToMeta map[uint64]attPrepareRef
	draftWriteOps   map[uint64]attWriteOpMeta

	protectedTransfers map[attTransferRef]map[string]bool

	dirtyDraftScreen bool
}

func newAttManager() *attManager {
	return &attManager{
		drafts:             make(map[string]*attDraft),
		forgottenSessions:  make(map[string]bool),
		outbox:             make(map[string]*attOutboxRecord),
		outboxBySession:    make(map[string][]string),
		resendJobs:         make(map[string]*attResendJob),
		newSessionStarts:   make(map[string]*attNewSessionStart),
		inFlightReqs:       newBlobInFlightTracker[attActiveUploadMeta](),
		readOpToMeta:       make(map[uint64]attPrepareRef),
		prepareOpToMeta:    make(map[uint64]attPrepareRef),
		draftWriteOps:      make(map[uint64]attWriteOpMeta),
		protectedTransfers: make(map[attTransferRef]map[string]bool),
	}
}

func (m *Model) ensureAttachments() *attManager {
	if m.attachments == nil {
		m.attachments = newAttManager()
		if m.seedAttOpID > m.attachments.nextOpID {
			m.attachments.nextOpID = m.seedAttOpID
		}
	}
	return m.attachments
}

func (mgr *attManager) allocOpID() uint64 {
	mgr.nextOpID++
	return mgr.nextOpID
}

func (mgr *attManager) allocItemID() string {
	mgr.nextItemSeq++
	return "att-" + strconv.FormatUint(mgr.nextItemSeq, 10)
}

func (mgr *attManager) observeItemID(id string) {
	if !strings.HasPrefix(id, "att-") {
		return
	}
	if n, err := strconv.ParseUint(strings.TrimPrefix(id, "att-"), 10, 64); err == nil && n > mgr.nextItemSeq {
		mgr.nextItemSeq = n
	}
}

func cloneDraftScope(s *corev1.DraftScope) *corev1.DraftScope {
	if s == nil {
		return nil
	}
	return &corev1.DraftScope{Kind: s.Kind, Id: s.Id}
}

func (c *Core) ensureDraftState(scope *corev1.DraftScope) *attDraft {
	key := attachments.ScopeStorageKey(scope)
	if key == "" {
		return nil
	}
	mgr := c.m.ensureAttachments()
	if d := mgr.drafts[key]; d != nil {
		return d
	}
	loadSt := draftLoadUnloaded
	if mgr.configured && !mgr.persistDrafts {
		loadSt = draftLoadLoaded
	}
	d := &attDraft{
		scope:        cloneDraftScope(scope),
		key:          key,
		reservations: make(map[string]attSlotReservation),
		loadState:    loadSt,
	}
	if scope.Kind == corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION {
		if se := c.m.sync.SessionEntry(scope.Id); se != nil && se.MachineID != "" {
			d.targetMachineID = se.MachineID
		}
	} else if scope.Kind == corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION {
		if nd := c.m.state.NewSessions[scope.Id]; nd != nil {
			d.targetMachineID = nd.Config.MachineID
			if nd.Prompt != "" {
				d.text = nd.Prompt
			}
		}
	}
	mgr.drafts[key] = d
	return d
}

func (c *Core) resolveDraftMachineID(d *attDraft) string {
	if d == nil || d.scope == nil {
		return ""
	}
	if d.scope.Kind == corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION {
		if se := c.m.sync.SessionEntry(d.scope.Id); se != nil && se.MachineID != "" {
			d.targetMachineID = se.MachineID
			return se.MachineID
		}
		return d.targetMachineID
	}
	if d.scope.Kind == corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION {
		if nd := c.m.state.NewSessions[d.scope.Id]; nd != nil && nd.Config.MachineID != "" {
			return nd.Config.MachineID
		}
	}
	return d.targetMachineID
}

func (c *Core) setDraftNotice(ctx *sync.StepContext, d *attDraft, notice *corev1.Text) {
	if d == nil {
		return
	}
	d.notice = notice
	if ctx == nil || d.key == "" {
		return
	}
	key := draftNoticeTimerPrefix + d.key
	if notice != nil {
		c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, key, draftNoticeHoldMs)
	} else {
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, key)
	}
}

func (c *Core) draftSessionExited(d *attDraft) bool {
	if d == nil || d.scope == nil || d.scope.Kind != corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION {
		return false
	}
	if se := c.m.sync.SessionEntry(d.scope.Id); se != nil && se.Info != nil {
		return se.Info.Status == v1.SessionStatus_SESSION_STATUS_EXITED
	}
	return false
}

func (c *Core) resolveAttachmentCaps(machineID string, putBack bool) (attachments.ResolvedCaps, bool) {
	lm := c.m.findMachine(machineID)
	st := c.m.state
	computerOnline, onlineReady := lists.MachineWorldOnlineReady(&st.World, lm, st.DisplayGrace, st.Removed)
	if putBack {
		return attachments.ResolveCaps(lm, machineID, true, true), onlineReady
	}
	return attachments.ResolveCaps(lm, machineID, computerOnline, onlineReady), onlineReady
}

func (c *Core) markDraftDirty(ctx *sync.StepContext, scope *corev1.DraftScope) {
	mgr := c.m.ensureAttachments()
	mgr.dirtyDraftScreen = true
	if scope == nil {
		c.m.ensureSessionStore().pendingDirty = true
		if ctx != nil {
			ctx.Dirty.Add(false, false, true)
		}
		return
	}
	switch scope.Kind {
	case corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION:
		c.m.ensureSessionStore().pendingDirty = true
	case corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION:
		if ctx != nil {
			ctx.Dirty.Add(false, false, true)
		}
	}
}

func (c *Core) dispatchAttachmentEvent(ctx *sync.StepContext, ev *corev1.MediaEvent) ([]*corev1.Effect, bool) {
	switch k := ev.GetEvent().(type) {
	case *corev1.MediaEvent_AttachmentConfig:
		return c.handleAttachmentConfig(ctx, k.AttachmentConfig), true
	case *corev1.MediaEvent_DraftStorageListed:
		return c.handleDraftStorageListed(ctx, k.DraftStorageListed), true
	case *corev1.MediaEvent_DraftStorageReadResult:
		return c.handleDraftStorageReadResult(ctx, k.DraftStorageReadResult), true
	case *corev1.MediaEvent_DraftStorageWriteResult:
		return c.handleDraftStorageWriteResult(ctx, k.DraftStorageWriteResult), true
	case *corev1.MediaEvent_DraftOpen:
		return c.handleDraftOpen(ctx, k.DraftOpen), true
	case *corev1.MediaEvent_DraftSetText:
		return c.handleDraftSetText(ctx, k.DraftSetText), true
	case *corev1.MediaEvent_DraftAppendText:
		return c.handleDraftAppendText(ctx, k.DraftAppendText), true
	case *corev1.MediaEvent_DraftReserveSlots:
		return c.handleDraftReserveSlots(ctx, k.DraftReserveSlots), true
	case *corev1.MediaEvent_DraftReleaseSlots:
		return c.handleDraftReleaseSlots(ctx, k.DraftReleaseSlots), true
	case *corev1.MediaEvent_DraftAddItems:
		return c.handleDraftAddItems(ctx, k.DraftAddItems), true
	case *corev1.MediaEvent_DraftRemoveItem:
		return c.handleDraftRemoveItem(ctx, k.DraftRemoveItem), true
	case *corev1.MediaEvent_DraftRetryItem:
		return c.handleDraftRetryItem(ctx, k.DraftRetryItem), true
	case *corev1.MediaEvent_DraftSetOriginal:
		return c.handleDraftSetOriginal(ctx, k.DraftSetOriginal), true
	case *corev1.MediaEvent_DraftForgetSession:
		return c.handleDraftForgetSession(ctx, k.DraftForgetSession), true
	case *corev1.MediaEvent_DraftClearAll:
		return c.handleDraftClearAll(ctx), true
	case *corev1.MediaEvent_DraftShowNotice:
		return c.handleDraftShowNotice(ctx, k.DraftShowNotice), true
	case *corev1.MediaEvent_AttachmentPauseUpload:
		return c.handleAttachmentPauseUpload(ctx, k.AttachmentPauseUpload), true
	case *corev1.MediaEvent_AttachmentResumeUpload:
		return c.handleAttachmentResumeUpload(ctx, k.AttachmentResumeUpload), true
	case *corev1.MediaEvent_AttachmentPrepareImageResult:
		return c.handleAttachmentPrepareImageResult(ctx, k.AttachmentPrepareImageResult), true
	case *corev1.MediaEvent_AttachmentHashFileResult:
		return c.handleAttachmentHashFileResult(ctx, k.AttachmentHashFileResult), true
	case *corev1.MediaEvent_AttachmentReadChunkResult:
		return c.handleAttachmentReadChunkResult(ctx, k.AttachmentReadChunkResult), true
	case *corev1.MediaEvent_DraftSendSession:
		return c.handleDraftSendSession(ctx, k.DraftSendSession), true
	case *corev1.MediaEvent_DraftPutBackInput:
		return c.handleDraftPutBackInput(ctx, k.DraftPutBackInput), true
	case *corev1.MediaEvent_DraftImageViewerOpen:
		return c.handleDraftImageViewerOpen(ctx, k.DraftImageViewerOpen), true
	case *corev1.MediaEvent_DraftImageViewerNavigate:
		return c.handleDraftImageViewerNavigate(ctx, k.DraftImageViewerNavigate), true
	case *corev1.MediaEvent_DraftImageViewerClose:
		return c.handleDraftImageViewerClose(ctx, k.DraftImageViewerClose), true
	}
	return nil, false
}

func (c *Core) handleAttachmentConfig(ctx *sync.StepContext, ev *corev1.AttachmentConfigEvent) []*corev1.Effect {
	if ev == nil {
		return nil
	}
	mgr := c.m.ensureAttachments()
	wasConfigured := mgr.configured
	mgr.configured = true
	mgr.storageLockedByOther = ev.StorageLockedByOther
	if ev.StorageLockedByOther {
		mgr.persistDrafts = false
		mgr.persistOutbox = false
		mgr.hasPersistedPreparedImgs = false
	} else {
		mgr.persistDrafts = ev.PersistDrafts
		mgr.persistOutbox = ev.PersistOutbox
		mgr.hasPersistedPreparedImgs = ev.HasPersistedPreparedImages
	}
	var effects []*corev1.Effect
	// Reconcile any drafts touched before AttachmentConfigEvent arrived (or on runtime config update).
	if len(mgr.drafts) > 0 {
		keys := make([]string, 0, len(mgr.drafts))
		for k := range mgr.drafts {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			d := mgr.drafts[k]
			if d == nil {
				continue
			}
			if d.loadState == draftLoadUnloaded {
				if !mgr.persistDrafts {
					d.loadState = draftLoadLoaded
					d.hasLocalTextEdit = false
					c.flushPendingDraftAppends(d)
					if d.activated {
						c.startPendingDraftUploads(ctx, d, &effects)
					}
				} else if d.activated && !ev.ScanStorage {
					c.startDraftLoad(d, &effects)
				}
			}
			c.markDraftDirty(ctx, d.scope)
		}
	}
	if ev.StorageLockedByOther || wasConfigured {
		c.markDraftDirty(ctx, nil)
	}
	if ev.ScanStorage && !ev.StorageLockedByOther {
		opID := mgr.allocOpID()
		mgr.activeListOpID = opID
		effects = append(effects, mediaEff(&corev1.MediaEffect{Effect: &corev1.MediaEffect_DraftStorageList{
			DraftStorageList: &corev1.DraftStorageListEffect{OpId: opID},
		}}),
		)
	}
	c.pumpAttachmentQueues(ctx, &effects)
	return effects
}

func (c *Core) handleDraftOpen(ctx *sync.StepContext, act *corev1.DraftOpenAction) []*corev1.Effect {
	if act == nil || attachments.ScopeStorageKey(act.Scope) == "" {
		return nil
	}
	mgr := c.m.ensureAttachments()
	if act.Scope.Kind == corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION && mgr.forgottenSessions[act.Scope.Id] {
		return nil
	}
	d := c.ensureDraftState(act.Scope)
	d.activated = true
	var effects []*corev1.Effect
	if act.MachineId != "" {
		c.retargetDraftLocked(ctx, d, act.MachineId, &effects)
	}
	if mgr.persistDrafts && (d.loadState == draftLoadUnloaded || d.loadState == draftLoadFailed) {
		c.startDraftLoad(d, &effects)
	} else if d.loadState == draftLoadLoaded {
		c.refreshDraftExpiredItems(ctx, d, &effects)
		c.startPendingDraftUploads(ctx, d, &effects)
	}
	c.pumpAttachmentQueues(ctx, &effects)
	c.markDraftDirty(ctx, d.scope)
	return effects
}

func (c *Core) handleDraftSetText(ctx *sync.StepContext, act *corev1.DraftSetTextAction) []*corev1.Effect {
	if act == nil {
		return nil
	}
	if act.FlushOnly {
		if c.m.attachments == nil {
			return nil
		}
		var effects []*corev1.Effect
		if act.Scope == nil {
			c.flushAllDraftDebounces(ctx, &effects)
			return effects
		}
		if key := attachments.ScopeStorageKey(act.Scope); key != "" {
			c.settleDraftDebounce(ctx, c.m.attachments.drafts[key], true, &effects)
		}
		return effects
	}
	if attachments.ScopeStorageKey(act.Scope) == "" {
		return nil
	}
	mgr := c.m.ensureAttachments()
	if act.Scope.Kind == corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION && mgr.forgottenSessions[act.Scope.Id] {
		return nil
	}
	d := c.ensureDraftState(act.Scope)
	d.activated = true
	var effects []*corev1.Effect
	if d.text == act.Text {
		if mgr.persistDrafts && d.loadState == draftLoadFailed {
			c.startDraftLoad(d, &effects)
		}
		return effects
	}
	prevText := d.text
	prevHasText := strings.TrimSpace(prevText) != ""
	prevLoadState := d.loadState
	prevHasStorageErr := d.storageError != nil
	d.text = act.Text
	d.textRev++
	c.syncNewSessionPromptFromDraft(d)
	if !mgr.configured {
		// Hold edit in memory until AttachmentConfigEvent arrives; never assume loaded or overwrite disk!
		d.hasLocalTextEdit = true
	} else if mgr.persistDrafts {
		switch d.loadState {
		case draftLoadUnloaded, draftLoadFailed:
			// Never overwrite an unloaded disk draft; start load and keep user edit via hasLocalTextEdit/textRev.
			d.hasLocalTextEdit = true
			c.startDraftLoad(d, &effects)
		case draftLoadLoading:
			d.hasLocalTextEdit = true
			// In-flight load will see textRev != loadStartTextRev and flush merged draft.
		case draftLoadLoaded:
			wasPending := d.writeDebouncePending
			d.writeDebouncePending = true
			if ctx != nil {
				c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, draftWriteDebounceTimerPrefix+d.key, draftWriteDebounceMs)
				if !wasPending {
					c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, draftWriteMaxWaitTimerPrefix+d.key, draftWriteMaxWaitMs)
				}
			}
		}
	}
	nextHasText := strings.TrimSpace(d.text) != ""
	slashWarnChanged := d.scope.Kind == corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION && len(d.items) == 0 &&
		c.sessionSlashWarningChanged(d.scope.Id, prevText, d.text)
	sessionStateChanged := prevHasText != nextHasText || slashWarnChanged || d.loadState != prevLoadState || (d.storageError != nil) != prevHasStorageErr
	if sessionStateChanged || d.scope.Kind != corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION {
		c.markDraftDirty(ctx, d.scope)
	} else {
		mgr.dirtyDraftScreen = true
	}
	return effects
}

func (c *Core) sessionSlashWarningChanged(sid, prevText, nextText string) bool {
	prevSlash := strings.HasPrefix(strings.TrimSpace(prevText), "/")
	nextSlash := strings.HasPrefix(strings.TrimSpace(nextText), "/")
	if !prevSlash && !nextSlash {
		return false
	}
	var allowed []string
	if se := c.m.sync.SessionEntry(sid); se != nil {
		ls := &se.Session
		agent := lists.SessionAgent(ls)
		var lm *lists.Machine
		if me := c.m.sync.MachineEntry(ls.MachineID); me != nil {
			lm = &me.Machine
		}
		supportsSwarm := agent == v1.Agent_AGENT_ANTIGRAVITY && !lists.Exited(ls) && screens.MachineSupportsAgySwarm(lm)
		allowed = screens.PromptSlashCommandsFor(agent, supportsSwarm)
	}
	return (prevSlash && screens.NeedsSlashWarning(prevText, allowed)) != (nextSlash && screens.NeedsSlashWarning(nextText, allowed))
}

func (c *Core) handleDraftAppendText(ctx *sync.StepContext, act *corev1.DraftAppendTextAction) []*corev1.Effect {
	if act == nil || attachments.ScopeStorageKey(act.Scope) == "" || strings.TrimSpace(act.Text) == "" {
		return nil
	}
	mgr := c.m.ensureAttachments()
	if act.Scope.Kind == corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION && mgr.forgottenSessions[act.Scope.Id] {
		return nil
	}
	d := c.ensureDraftState(act.Scope)
	d.activated = true
	var effects []*corev1.Effect
	if act.MachineId != "" {
		c.retargetDraftLocked(ctx, d, act.MachineId, &effects)
	}
	if !mgr.configured || (mgr.persistDrafts && d.loadState != draftLoadLoaded) {
		if !slices.Contains(d.pendingAppends, act.Text) {
			d.pendingAppends = append(d.pendingAppends, act.Text)
		}
		if mgr.configured && mgr.persistDrafts && (d.loadState == draftLoadUnloaded || d.loadState == draftLoadFailed) {
			c.startDraftLoad(d, &effects)
		}
		c.pumpAttachmentQueues(ctx, &effects)
		c.markDraftDirty(ctx, d.scope)
		return effects
	}
	merged := attachments.AppendDraftText(d.text, act.Text)
	if merged != d.text {
		d.text = merged
		d.textRev++
		c.syncNewSessionPromptFromDraft(d)
		if mgr.persistDrafts {
			c.enqueueDraftWrite(d, &effects)
		}
		c.markDraftDirty(ctx, d.scope)
	}
	c.pumpAttachmentQueues(ctx, &effects)
	return effects
}

func (c *Core) flushPendingDraftAppends(d *attDraft) bool {
	if d == nil || len(d.pendingAppends) == 0 {
		return false
	}
	pending := d.pendingAppends
	d.pendingAppends = nil
	changed := false
	for _, addition := range pending {
		merged := attachments.AppendDraftText(d.text, addition)
		if merged != d.text {
			d.text = merged
			changed = true
		}
	}
	if changed {
		d.textRev++
		c.syncNewSessionPromptFromDraft(d)
	}
	return changed
}

func (c *Core) syncNewSessionPromptFromDraft(d *attDraft) {
	if d == nil || d.scope == nil || d.scope.Kind != corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION {
		return
	}
	if nd := c.m.ensureDraft(d.scope.Id); nd != nil {
		nd.Prompt = d.text
	}
}

func (c *Core) syncNewSessionAttachmentCount(d *attDraft) {
	if d == nil || d.scope == nil || d.scope.Kind != corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION {
		return
	}
	if nd := c.m.ensureDraft(d.scope.Id); nd != nil {
		nd.AttachmentCount = int32(len(d.items))
		if len(d.items) == 0 {
			nd.AttachmentsMoved = false
		}
	}
}

func (c *Core) retargetDraftLocked(ctx *sync.StepContext, d *attDraft, machineID string, effects *[]*corev1.Effect) bool {
	if d == nil || machineID == "" {
		return false
	}
	prevMachineID := d.targetMachineID
	changed := prevMachineID != "" && prevMachineID != machineID
	d.targetMachineID = machineID
	if prevMachineID != machineID {
		c.markDraftDirty(ctx, d.scope)
	}
	if len(d.items) == 0 {
		return false
	}
	anyInvalidated := false
	for _, it := range d.items {
		if it == nil {
			continue
		}
		itemChanged := (it.uploadedMachineID != "" && it.uploadedMachineID != machineID) ||
			(it.targetMachineID != "" && it.targetMachineID != machineID) ||
			(changed && (it.state == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_READY ||
				it.state == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_UPLOADING ||
				it.state == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_PAUSED ||
				it.state == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_WAITING_RECONNECT ||
				it.state == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_PREPARING))
		if itemChanged {
			anyInvalidated = true
			c.invalidateItem(ctx, attOwnerDraft, d.key, it, true, effects)
		}
	}
	if anyInvalidated {
		if d.scope != nil && d.scope.Kind == corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION {
			if nd := c.m.ensureDraft(d.scope.Id); nd != nil && len(d.items) > 0 {
				nd.AttachmentsMoved = true
			}
		}
		c.scheduleDraftExpiryTimer(ctx, d)
		if d.loadState == draftLoadLoaded {
			c.enqueueDraftWrite(d, effects)
		}
	}
	c.startPendingDraftUploads(ctx, d, effects)
	return anyInvalidated
}

func (c *Core) handleDraftReserveSlots(ctx *sync.StepContext, act *corev1.DraftReserveSlotsAction) []*corev1.Effect {
	if act == nil || act.ReservationId == "" || attachments.ScopeStorageKey(act.Scope) == "" {
		return nil
	}
	d := c.ensureDraftState(act.Scope)
	if d.loadState == draftLoadLoading {
		return nil
	}
	imgs := act.ImageSlots
	if imgs < 0 {
		imgs = 0
	}
	files := act.FileSlots
	if files < 0 {
		files = 0
	}
	if imgs == 0 && files == 0 {
		delete(d.reservations, act.ReservationId)
	} else {
		d.reservations[act.ReservationId] = attSlotReservation{images: imgs, files: files}
	}
	c.markDraftDirty(ctx, d.scope)
	return nil
}

func (c *Core) handleDraftReleaseSlots(ctx *sync.StepContext, act *corev1.DraftReleaseSlotsAction) []*corev1.Effect {
	if act == nil || act.ReservationId == "" || attachments.ScopeStorageKey(act.Scope) == "" {
		return nil
	}
	if c.m.attachments == nil {
		return nil
	}
	d := c.m.attachments.drafts[attachments.ScopeStorageKey(act.Scope)]
	if d == nil {
		return nil
	}
	if _, ok := d.reservations[act.ReservationId]; ok {
		delete(d.reservations, act.ReservationId)
		c.markDraftDirty(ctx, d.scope)
	}
	return nil
}

func (d *attDraft) reservedCounts() (imgs, files int32) {
	if d == nil {
		return 0, 0
	}
	for _, r := range d.reservations {
		imgs += r.images
		files += r.files
	}
	return imgs, files
}

func (d *attDraft) itemCounts() (imgs, files int32) {
	if d == nil {
		return 0, 0
	}
	for _, it := range d.items {
		if it == nil {
			continue
		}
		if it.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE {
			imgs++
		} else {
			files++
		}
	}
	return imgs, files
}

func (c *Core) handleDraftAddItems(ctx *sync.StepContext, act *corev1.DraftAddItemsAction) []*corev1.Effect {
	if act == nil || attachments.ScopeStorageKey(act.Scope) == "" {
		return nil
	}
	mgr := c.m.ensureAttachments()
	if act.Scope.Kind == corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION && mgr.forgottenSessions[act.Scope.Id] {
		return nil
	}
	d := c.ensureDraftState(act.Scope)
	d.activated = true
	if act.ReservationId != "" {
		delete(d.reservations, act.ReservationId)
	}
	if !mgr.configured || d.loadState == draftLoadLoading {
		var rejectedRefs []string
		for _, picked := range act.Items {
			if picked == nil {
				continue
			}
			if picked.SourceRef != "" {
				rejectedRefs = append(rejectedRefs, picked.SourceRef)
			}
			if picked.ThumbRef != "" {
				rejectedRefs = append(rejectedRefs, picked.ThumbRef)
			}
		}
		var effects []*corev1.Effect
		c.emitUnreferencedLocalReleases(rejectedRefs, &effects)
		c.setDraftNotice(ctx, d, attachments.RestoreWaitReason())
		c.markDraftDirty(ctx, d.scope)
		return effects
	}
	if len(act.Items) == 0 {
		c.markDraftDirty(ctx, d.scope)
		return nil
	}

	machineID := c.resolveDraftMachineID(d)
	caps, _ := c.resolveAttachmentCaps(machineID, false)
	curImgs, curFiles := d.itemCounts()
	resImgs, resFiles := d.reservedCounts()

	cands := make([]*corev1.AttachmentCandidateInput, len(act.Items))
	for i, picked := range act.Items {
		if picked != nil && picked.Candidate != nil {
			cands[i] = picked.Candidate
		} else {
			cands[i] = &corev1.AttachmentCandidateInput{}
		}
	}
	decisions, notice := attachments.EvaluateCandidates(caps, curImgs+resImgs, curFiles+resFiles, cands)
	c.setDraftNotice(ctx, d, notice)

	var effects []*corev1.Effect
	var rejectedRefs []string
	added := false
	for i, dec := range decisions {
		picked := act.Items[i]
		if dec == nil || !dec.Accepted {
			if picked != nil {
				if picked.SourceRef != "" {
					rejectedRefs = append(rejectedRefs, picked.SourceRef)
				}
				if picked.ThumbRef != "" {
					rejectedRefs = append(rejectedRefs, picked.ThumbRef)
				}
			}
			continue
		}
		itemID := mgr.allocItemID()
		var kind corev1.AttachmentItemKind
		if dec.Route == attachments.CandidateRouteImage {
			kind = corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE
		} else {
			kind = corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_FILE
		}
		cand := cands[i]
		dispName := dec.DisplayName
		if dispName == "" && cand.Name != "" {
			dispName = sharedfiles.SanitizeFileName(cand.Name)
		}
		it := &attItem{
			id:                itemID,
			kind:              kind,
			isVideo:           dec.IsVideo,
			fileName:          strings.TrimSpace(cand.Name),
			displayName:       dispName,
			mimeType:          cand.MimeType,
			sizeBytes:         cand.SizeBytes,
			hasOriginalSource: picked.HasOriginalSource,
			hasDuration:       picked.HasDuration,
			durationMs:        picked.DurationMs,
			sourceRef:         picked.SourceRef,
			thumbRef:          picked.ThumbRef,
			state:             corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_PREPARING,
			phase:             attPhaseIdle,
			generation:        1,
			targetMachineID:   machineID,
		}
		if it.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_FILE && it.fileName == "" {
			it.fileName = it.displayName
		}
		if !it.hasLocalCopy() {
			it.remoteOnly = true
			c.markItemMissingLocal(it)
		}
		d.items = append(d.items, it)
		added = true
	}

	if added {
		c.syncNewSessionAttachmentCount(d)
		if d.loadState == draftLoadLoaded {
			c.enqueueDraftWrite(d, &effects)
		}
		c.startPendingDraftUploads(ctx, d, &effects)
		c.pumpAttachmentQueues(ctx, &effects)
	}
	c.emitUnreferencedLocalReleases(rejectedRefs, &effects)
	c.markDraftDirty(ctx, d.scope)
	return effects
}

func (c *Core) handleDraftRemoveItem(ctx *sync.StepContext, act *corev1.DraftRemoveItemAction) []*corev1.Effect {
	if act == nil || act.ItemId == "" || c.m.attachments == nil {
		return nil
	}
	d := c.m.attachments.drafts[attachments.ScopeStorageKey(act.Scope)]
	if d == nil {
		return nil
	}
	idx := -1
	for i, it := range d.items {
		if it != nil && it.id == act.ItemId {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil
	}
	var effects []*corev1.Effect
	removed := d.items[idx]
	d.items = append(d.items[:idx], d.items[idx+1:]...)
	// Synchronously invalidate & abort unprotected transfer before releasing local refs.
	c.invalidateItem(ctx, attOwnerDraft, d.key, removed, true, &effects)
	c.setDraftNotice(ctx, d, nil)
	if imgs, _ := d.itemCounts(); imgs == 0 {
		d.original = false
		d.viewerOpen = false
		d.viewerIndex = 0
	} else if d.viewerIndex >= imgs {
		d.viewerIndex = imgs - 1
	}
	c.syncNewSessionAttachmentCount(d)
	c.scheduleDraftExpiryTimer(ctx, d)
	var targetSeq uint64
	if d.loadState == draftLoadLoaded {
		targetSeq = c.enqueueDraftWrite(d, &effects)
	}
	c.releaseDraftLocalRefsAfterWrite(d, targetSeq, removed.localRefs(), &effects)
	c.pumpAttachmentQueues(ctx, &effects)
	c.markDraftDirty(ctx, d.scope)
	return effects
}

func (c *Core) handleDraftRetryItem(ctx *sync.StepContext, act *corev1.DraftRetryItemAction) []*corev1.Effect {
	if act == nil || act.ItemId == "" || c.m.attachments == nil {
		return nil
	}
	d := c.m.attachments.drafts[attachments.ScopeStorageKey(act.Scope)]
	if d == nil {
		return nil
	}
	it := d.findItem(act.ItemId)
	if it == nil {
		return nil
	}
	var effects []*corev1.Effect
	if it.remoteOnly || !it.hasLocalCopy() {
		c.markItemMissingLocal(it)
		c.markDraftDirty(ctx, d.scope)
		return nil
	}
	if it.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE && it.problem != nil && !it.problem.Retryable {
		return nil
	}
	d.activated = true
	c.invalidateItem(ctx, attOwnerDraft, d.key, it, true, &effects)
	if it.kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_FILE {
		// Recompute file hash & size on manual retry in case the underlying file changed on disk.
		it.sha256 = nil
		it.sizeBytes = 0
	}
	it.restartedOnce = false
	it.retriedReconnect = false
	c.startItemPipeline(ctx, attOwnerDraft, d.key, d.scope, c.resolveDraftMachineID(d), d.original, it, &effects)
	c.pumpAttachmentQueues(ctx, &effects)
	c.markDraftDirty(ctx, d.scope)
	return effects
}

func (c *Core) handleDraftSetOriginal(ctx *sync.StepContext, act *corev1.DraftSetOriginalAction) []*corev1.Effect {
	if act == nil || c.m.attachments == nil {
		return nil
	}
	d := c.m.attachments.drafts[attachments.ScopeStorageKey(act.Scope)]
	if d == nil || d.loadState == draftLoadLoading || d.sending {
		return nil
	}
	if d.original == act.Original || !d.canToggleOriginal() {
		return nil
	}
	d.original = act.Original
	var effects []*corev1.Effect
	var oldPrepared []string
	for _, it := range d.items {
		if it == nil || it.kind != corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE {
			continue
		}
		if it.preparedRef != "" {
			oldPrepared = append(oldPrepared, it.preparedRef)
		}
		// Synchronously invalidate image (generation++, clear remote ID/expiry/prepared validity, abort unprotected).
		it.hasPrepared = false
		it.preparedRef = ""
		it.sha256 = nil
		c.invalidateItem(ctx, attOwnerDraft, d.key, it, true, &effects)
		c.startItemPipeline(ctx, attOwnerDraft, d.key, d.scope, c.resolveDraftMachineID(d), d.original, it, &effects)
	}
	c.scheduleDraftExpiryTimer(ctx, d)
	var targetSeq uint64
	if d.loadState == draftLoadLoaded {
		targetSeq = c.enqueueDraftWrite(d, &effects)
	}
	c.releaseDraftLocalRefsAfterWrite(d, targetSeq, oldPrepared, &effects)
	c.pumpAttachmentQueues(ctx, &effects)
	c.markDraftDirty(ctx, d.scope)
	return effects
}

func (c *Core) handleDraftShowNotice(ctx *sync.StepContext, act *corev1.DraftShowNoticeAction) []*corev1.Effect {
	if act == nil || attachments.ScopeStorageKey(act.Scope) == "" {
		return nil
	}
	msg := strings.TrimSpace(act.Text)
	if msg == "" {
		return nil
	}
	d := c.ensureDraftState(act.Scope)
	c.setDraftNotice(ctx, d, text.Plain(msg))
	c.markDraftDirty(ctx, d.scope)
	return nil
}

func (c *Core) handleDraftImageViewerOpen(ctx *sync.StepContext, act *corev1.DraftImageViewerOpenAction) []*corev1.Effect {
	if act == nil || attachments.ScopeStorageKey(act.Scope) == "" {
		return nil
	}
	d := c.ensureDraftState(act.Scope)
	imgs, _ := d.itemCounts()
	d.viewerOpen = true
	if imgs <= 0 {
		d.viewerIndex = 0
	} else {
		idx := act.Index
		if idx < 0 {
			idx = 0
		} else if idx >= imgs {
			idx = imgs - 1
		}
		d.viewerIndex = idx
	}
	c.markDraftDirty(ctx, d.scope)
	return nil
}

func (c *Core) handleDraftImageViewerNavigate(ctx *sync.StepContext, act *corev1.DraftImageViewerNavigateAction) []*corev1.Effect {
	if act == nil || c.m.attachments == nil {
		return nil
	}
	d := c.m.attachments.drafts[attachments.ScopeStorageKey(act.Scope)]
	if d == nil {
		return nil
	}
	imgs, _ := d.itemCounts()
	if imgs <= 0 {
		return nil
	}
	var next int32
	if act.SetIndex {
		next = act.Index
	} else {
		next = d.viewerIndex + act.Delta
	}
	if next < 0 {
		next = 0
	} else if next >= imgs {
		next = imgs - 1
	}
	d.viewerOpen = true
	d.viewerIndex = next
	c.markDraftDirty(ctx, d.scope)
	return nil
}

func (c *Core) handleDraftImageViewerClose(ctx *sync.StepContext, act *corev1.DraftImageViewerCloseAction) []*corev1.Effect {
	if act == nil || c.m.attachments == nil {
		return nil
	}
	d := c.m.attachments.drafts[attachments.ScopeStorageKey(act.Scope)]
	if d == nil || !d.viewerOpen {
		return nil
	}
	d.viewerOpen = false
	d.viewerIndex = 0
	c.markDraftDirty(ctx, d.scope)
	return nil
}

func (c *Core) viewAttachmentDraft(req *corev1.AttachmentDraftScreenRequest) (*corev1.ViewModel, error) {
	var scope *corev1.DraftScope
	if req != nil {
		scope = req.Scope
	}
	return &corev1.ViewModel{
		View: &corev1.ViewModel_AttachmentDraft{
			AttachmentDraft: &corev1.AttachmentDraftViewModel{
				Draft: screens.BuildAttachmentDraftView(c.attachmentDraftSnapshot(scope, true)),
			},
		},
	}, nil
}

func (c *Core) attachmentDraftSnapshot(scope *corev1.DraftScope, alwaysBuild bool) *screens.AttachmentDraftSnapshot {
	key := attachments.ScopeStorageKey(scope)
	if key == "" {
		return nil
	}
	var d *attDraft
	if c.m.attachments != nil {
		d = c.m.attachments.drafts[key]
	}
	if d == nil && !alwaysBuild {
		return nil
	}
	if d == nil {
		d = &attDraft{
			scope:        cloneDraftScope(scope),
			key:          key,
			reservations: make(map[string]attSlotReservation),
			loadState:    draftLoadLoaded,
		}
	}

	machineID := c.resolveDraftMachineID(d)
	caps, onlineReady := c.resolveAttachmentCaps(machineID, false)
	nowMs := c.m.sync.NowMs()
	resImgs, resFiles := d.reservedCounts()

	items := make([]screens.AttachmentDraftItemSnapshot, 0, len(d.items))
	for _, it := range d.items {
		if it == nil {
			continue
		}
		items = append(items, screens.AttachmentDraftItemSnapshot{
			ID:           it.id,
			Kind:         it.kind,
			IsVideo:      it.isVideo,
			State:        it.state,
			Progress:     it.progress,
			ProgressPct:  it.progressPct,
			DisplayName:  it.displayName,
			FileName:     it.fileName,
			SizeBytes:    it.sizeBytes,
			HasDuration:  it.hasDuration,
			DurationMs:   it.durationMs,
			SourceRef:    it.sourceRef,
			PreparedRef:  it.preparedRef,
			ThumbRef:     it.thumbRef,
			RemoteOnly:   it.remoteOnly,
			HasLocalCopy: it.hasLocalCopy(),
			ReadyForSend: it.isReadyFor(machineID, d.original, nowMs),
			Problem:      it.problem,
			FileError:    it.fileError,
		})
	}

	storageErr := d.storageError
	if storageErr == nil && c.m.attachments != nil && c.m.attachments.storageLockedByOther {
		storageErr = attachments.OtherTabOwnsStorageText()
	}

	return &screens.AttachmentDraftSnapshot{
		Scope:                 cloneDraftScope(d.scope),
		Text:                  d.text,
		TextRevision:          d.textRev,
		Restoring:             d.loadState == draftLoadLoading,
		Sending:               d.sending,
		Original:              d.original,
		CanToggleOriginal:     d.canToggleOriginal(),
		ReservedImages:        resImgs,
		ReservedFiles:         resFiles,
		SessionExited:         c.draftSessionExited(d),
		OnlineReady:           onlineReady,
		Caps:                  caps,
		Items:                 items,
		ViewerOpen:            d.viewerOpen,
		ViewerIndex:           d.viewerIndex,
		Notice:                d.notice,
		StorageError:          storageErr,
		StorageErrorRetryable: d.storageError != nil,
	}
}

func (c *Core) onAttachmentsSyncEvent(ev *corev1.Event, effects *[]*corev1.Effect, dirty *sync.DirtyFlags) {
	if c.m.attachments == nil {
		return
	}
	if sw := ev.GetSession().GetSessionWatch(); sw != nil && !sw.Watched && sw.SessionId != "" {
		c.settleDraftDebounce(nil, c.m.attachments.drafts["session:"+sw.SessionId], true, effects)
		return
	}
	lc := ev.GetLifecycle().GetSyncLifecycle()
	if lc == nil {
		return
	}
	switch lc.Kind {
	case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND, corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP:
		c.flushAllDraftDebounces(nil, effects)
		if lc.Kind == corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP {
			c.pauseAllActiveUploadsOnStop(effects, dirty)
		}
	case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START:
		c.resumeStoppedUploadsOnStart(effects, dirty)
	case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND:
		c.refreshAllExpiredDraftsOnForeground(effects, dirty)
	}
}
