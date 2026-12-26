package sync

import (
	"maps"
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/entropy"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

type decodedMachine struct {
	MachineID  string
	Online     bool
	LastSeenMs int64
	Meta       *v1.MachineMeta
	MetaRev    uint64
	MetaBroken bool
	Wire       *v1.Machine
}

type decodedSession struct {
	SessionID         string
	MachineID         string
	LastSeq           uint64
	UpdatedMs         int64
	ListedEndedMs     int64
	Meta              *v1.Session
	MetaRev           uint64
	Checkpoint        *v1.LiveSnapshot
	CheckpointInvalid bool
	RetiredHistory    bool
	OpenFailed        bool
	Wire              *v1.RemoteSession
}

type decodedDevice struct {
	DeviceID   string
	Kind       v1.DeviceKind
	CreatedMs  int64
	LastSeenMs int64
	Meta       *v1.DeviceMeta
	MetaRev    uint64
	MetaBroken bool
	Registered bool
}

type decodedPrefs struct {
	Revision uint64
	Prefs    *v1.ProjectPrefs
	Broken   bool
	Wire     *v1.AccountPrefsObject
}

type decodedEventItem struct {
	Seq         uint64
	Event       *v1.Event
	Broken      bool
	Retired     bool
	Unavailable bool
	Verified    bool
	ApproxBytes int64
	RawStored   *v1.StoredEvent
}

func (e *Engine) maybeRequestEntropy(ctx *StepContext) {
	if ctx == nil || e.entropyNeedRequested {
		return
	}
	if e.secEngine != nil && e.secEngine.Locked() {
		if !e.entropy.NeedsRefill() {
			return
		}
		e.entropyNeedRequested = true
		ctx.emit(lifecycleEff(&corev1.LifecycleEffect{Effect: &corev1.LifecycleEffect_RequestEntropy{
			RequestEntropy: &corev1.RequestEntropyEffect{
				MinIds:         EntropyRefillCount,
				MinFloats:      EntropyRefillCount,
				MinRandomBytes: entropy.RefillBytes,
			},
		}}),
		)
		return
	}
	if e.entropy.Avail() > 0 && e.entropy.NeedsRefill() {
		e.entropyNeedRequested = true
		ctx.emit(lifecycleEff(&corev1.LifecycleEffect{Effect: &corev1.LifecycleEffect_RequestEntropy{
			RequestEntropy: &corev1.RequestEntropyEffect{
				MinIds:         EntropyRefillCount,
				MinFloats:      EntropyRefillCount,
				MinRandomBytes: entropy.RefillBytes,
			},
		}}),
		)
		return
	}
	ids, floats := e.entropy.LegacyCounts()
	var needIDs, needFloats int32
	if ids < EntropyLowWater {
		needIDs = EntropyRefillCount
	}
	if floats < EntropyLowWater {
		needFloats = EntropyRefillCount
	}
	if needIDs > 0 || needFloats > 0 {
		e.entropyNeedRequested = true
		ctx.emit(lifecycleEff(&corev1.LifecycleEffect{Effect: &corev1.LifecycleEffect_RequestEntropy{
			RequestEntropy: &corev1.RequestEntropyEffect{
				MinIds:    needIDs,
				MinFloats: needFloats,
			},
		}}),
		)
	}
}

func (e *Engine) nextID(ctx *StepContext) string {
	id := e.entropy.TakeIDOrFallback()
	e.maybeRequestEntropy(ctx)
	return id
}

func (e *Engine) nextFloat(ctx *StepContext) float64 {
	f := e.entropy.TakeUnitFloatOrFallback()
	e.maybeRequestEntropy(ctx)
	return f
}

func (e *Engine) emitRawEffects(ctx *StepContext, effs []*corev1.Effect) {
	e.emitSecurityEffects(ctx, effs)
}

func (e *Engine) emitSecurityEffects(ctx *StepContext, effs []*corev1.Effect) {
	if ctx == nil {
		return
	}
	if e.secEngine != nil {
		if wm := e.secEngine.DrainWorkflowMeta(); len(wm) > 0 {
			if ctx.SecurityWorkflowMeta == nil {
				ctx.SecurityWorkflowMeta = make(map[uint64]security.WorkflowMeta, len(wm))
			}
			maps.Copy(ctx.SecurityWorkflowMeta, wm)
		}
		if nm := e.secEngine.DrainNotifyOutcomes(); len(nm) > 0 {
			if ctx.SecurityNotifyOutcomes == nil {
				ctx.SecurityNotifyOutcomes = make(map[uint64]security.NotifyOutcome, len(nm))
			}
			maps.Copy(ctx.SecurityNotifyOutcomes, nm)
		}
		ctx.SecurityBootstrapError = e.secEngine.BootstrapError()
		if e.selfDescribeActionID != 0 {
			if res, ok := e.secEngine.TakeWorkflowResult(e.selfDescribeActionID); ok {
				e.selfDescribeActionID = 0
				if res.Ok && e.running && !e.removed {
					e.startRefreshDevices(ctx, false)
				}
			}
		}
		e.secEngine.DiscardWorkflowResultsWhere(func(res security.WorkflowResult) bool {
			return res.ID&internalSelfDescribeActionBase != 0 && res.ID != e.selfDescribeActionID
		})
	}
	if len(effs) == 0 {
		return
	}
	for _, eff := range effs {
		if eff == nil {
			continue
		}
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_SECURITY_POLL {
			e.scheduleTimer(ctx, st.Kind, st.Key, st.DelayMs)
			continue
		}
		if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Kind == corev1.TimerKind_TIMER_KIND_SECURITY_POLL {
			e.cancelTimer(ctx, ct.Kind, ct.Key)
			continue
		}
		if tu := eff.GetSecurity().GetSecurityTokenUpdated(); tu != nil {
			if tu.Cleared {
				e.cachedToken = ""
				e.tokenExpiresMs = 0
			} else if tu.Token != "" {
				e.cachedToken = tu.Token
				e.tokenExpiresMs = tu.ExpiresMs
			}
		}
		ctx.emit(eff)
	}
}

func (e *Engine) securityDeviceOffers() []security.DeviceOfferInfo {
	if len(e.devices) == 0 {
		return nil
	}
	out := make([]security.DeviceOfferInfo, 0, len(e.devices))
	for _, d := range e.devices {
		if d == nil {
			continue
		}
		var recEd []byte
		if d.Meta != nil {
			recEd = d.Meta.HandoffRecoveryEd
		}
		out = append(out, security.DeviceOfferInfo{
			ID:         d.ID,
			Kind:       d.Kind,
			RecoveryEd: recEd,
			Meta:       d.Meta,
			MetaRev:    d.MetaRev,
			LastSeenMs: d.LastSeenMs,
		})
	}
	return out
}

func (e *Engine) syncSecurityStateFromEngine(ctx *StepContext, pushToTransport bool) bool {
	if e.secEngine == nil {
		return false
	}
	snap := e.secEngine.Snapshot()
	if snap.Cleared || snap.Loaded || e.secEngine.Locked() {
		e.clearDemoState()
	}
	e.security.Loaded = snap.Loaded
	e.security.IsMember = snap.IsMember
	if snap.SelfDeviceID != "" {
		e.security.SelfDeviceID = snap.SelfDeviceID
	} else if snap.Cleared {
		e.security.SelfDeviceID = ""
	}
	e.security.AuthorityDeviceID = snap.AuthorityDeviceID
	e.security.TrustedMachines = snap.TrustedMachines
	e.security.TrustedClients = snap.TrustedClients
	e.security.ArchiveMachines = snap.ArchiveMachines
	e.security.HeadEpoch = snap.HeadEpoch
	e.security.LeaseEndMs = snap.LeaseEndMs
	e.security.ClockSkewed = snap.ClockSkewed
	e.security.RecoveryPending = snap.RecoveryPending
	e.security.RecoveryReadyMs = snap.RecoveryReadyMs
	e.security.RecoveryStatusStale = snap.RecoveryStatusStale
	e.security.RecoveryObjectsPending = snap.RecoveryObjectsPending
	e.security.HasHandoffOffer = snap.HasHandoffOffer
	e.security.NetworkGen = snap.NetworkGen
	e.security.VerifiedNetGen = snap.VerifiedNetGen

	notifiedTransport := false
	if pushToTransport {
		c := e.ensureTransportCoord()
		if ci, ok := e.secEngine.CoordInfo(); ok {
			members := make([]transport.CoordMember, len(ci.Members))
			for i, m := range ci.Members {
				members[i] = transport.CoordMember{
					ID:    m.ID,
					EdPub: m.EdPub,
					XPub:  m.XPub,
					Self:  m.Self,
					Kind:  m.Kind,
				}
			}
			ts := transport.CoordSecuritySnapshot{
				Member:        ci.Member,
				Account:       ci.Account,
				Domain:        ci.Domain,
				Head:          ci.Head,
				HeadHash:      ci.HeadHash,
				Epoch:         ci.Epoch,
				StartedAt:     ci.StartedAt,
				LeaseNotAfter: ci.LeaseNotAfter,
				SelfID:        ci.SelfID,
				SelfEdPub:     ci.SelfEdPub,
				SelfXPub:      ci.SelfXPub,
				PeerPSK:       ci.PeerPSK,
				Members:       members,
			}
			e.emitCoordEffects(ctx, c.OnSecuritySnapshot(e.nowMs, ts))
			notifiedTransport = true
		} else if snap.Removed || snap.Cleared {
			e.emitCoordEffects(ctx, c.OnSecurityRejected(e.nowMs))
			notifiedTransport = true
		}
	}
	e.recomputeMachineReplacements()
	e.pruneUntrustedCaches(ctx)
	e.maybeDescribeSelf(ctx)
	e.updateLivePollers(ctx)
	ctx.Dirty.MarkAll()
	ctx.Dirty.MarkSecurity()
	return notifiedTransport
}

func (e *Engine) recomputeMachineReplacements() {
	if e.secEngine == nil {
		return
	}
	sids := make([]string, 0, len(e.sessions))
	for sid := range e.sessions {
		sids = append(sids, sid)
	}
	slices.Sort(sids)
	next := make(map[string]string)
	for _, sid := range sids {
		sess := e.sessions[sid]
		if sess == nil || sess.MachineID == "" {
			continue
		}
		repls := e.sessionReplacements[sid]
		if len(repls) == 0 && sess.Info != nil {
			repls = sess.Info.MachineReplacements
		}
		if len(repls) == 0 {
			continue
		}
		origins := e.secEngine.VerifiedMachineReplacementOrigins(sess.MachineID, repls)
		originIDs := make([]string, 0, len(origins))
		for oldID := range origins {
			originIDs = append(originIDs, oldID)
		}
		slices.Sort(originIDs)
		for _, oldID := range originIDs {
			if oldID == "" || oldID == sess.MachineID {
				continue
			}
			cur, exists := next[oldID]
			if !exists {
				next[oldID] = sess.MachineID
				continue
			}
			_, curActive := e.machines[cur]
			_, candActive := e.machines[sess.MachineID]
			if (!curActive && candActive) || (curActive == candActive && sess.MachineID < cur) {
				next[oldID] = sess.MachineID
			}
		}
	}
	e.machineReplacements = next
}

func (e *Engine) handleSecurityConfig(ctx *StepContext, ev *corev1.SecurityConfigEvent) {
	if ev == nil {
		return
	}
	prevSelf := e.security.SelfDeviceID
	e.clearDemoState()
	e.secEngine.Configure(ev)
	if ev.DeviceId != "" {
		e.security.SelfDeviceID = ev.DeviceId
	}
	if ev.Platform != "" {
		e.selfPlatform = ev.Platform
	}
	if ev.DeviceDescription != "" {
		e.selfDescription = ev.DeviceDescription
	}
	if e.security.SelfDeviceID != prevSelf {
		ctx.Dirty.MarkSecurity()
	}
	e.maybeDescribeSelf(ctx)
	e.maybeRequestEntropy(ctx)
}

func (e *Engine) handleSecurityKeySigned(ctx *StepContext, ev *corev1.SecurityKeySignedEvent) {
	effs := e.secEngine.HandleKeySigned(e.nowMs, ev)
	e.emitSecurityEffects(ctx, effs)
	e.maybeRequestEntropy(ctx)
}

func (e *Engine) handleSecurityKeyAgreed(ctx *StepContext, ev *corev1.SecurityKeyAgreedEvent) {
	prevMember := e.security.IsMember
	prevLoaded := e.security.Loaded
	prevPSKReady := e.secEngine.PeerPSKReady()
	effs := e.secEngine.HandleKeyAgreed(e.nowMs, ev)
	e.emitSecurityEffects(ctx, effs)
	snap := e.secEngine.Snapshot()
	if snap.IsMember != prevMember || snap.Loaded != prevLoaded || e.secEngine.PeerPSKReady() != prevPSKReady {
		e.syncSecurityStateFromEngine(ctx, true)
	}
	e.maybeRequestEntropy(ctx)
}

func (e *Engine) handleSecurityCryptoBatchDone(ctx *StepContext, ev *corev1.SecurityCryptoBatchDoneEvent) {
	effs := e.secEngine.HandleCryptoBatchDone(e.nowMs, ev)
	e.emitSecurityEffects(ctx, effs)
}

func (e *Engine) handleSecurityKeyGenerated(ctx *StepContext, ev *corev1.SecurityKeyGeneratedEvent) {
	effs := e.secEngine.HandleKeyGenerated(e.nowMs, ev)
	e.emitSecurityEffects(ctx, effs)
	e.maybeRequestEntropy(ctx)
}

func (e *Engine) handleSecurityKeyEncapsulated(ctx *StepContext, ev *corev1.SecurityKeyEncapsulatedEvent) {
	effs := e.secEngine.HandleKeyEncapsulated(e.nowMs, ev)
	e.emitSecurityEffects(ctx, effs)
	e.maybeRequestEntropy(ctx)
}

func (e *Engine) handleSecurityStorageResult(ctx *StepContext, ev *corev1.SecurityStorageResultEvent) {
	effs := e.secEngine.HandleStorageResult(e.nowMs, ev)
	e.emitSecurityEffects(ctx, effs)
	e.maybeRequestEntropy(ctx)
}

func (e *Engine) handleSecurityForeground(ctx *StepContext, ev *corev1.SecurityForegroundEvent) {
	if ev != nil {
		effs := e.secEngine.HandleForeground(e.nowMs, ev.Foreground)
		e.emitSecurityEffects(ctx, effs)
	}
}

func (e *Engine) handleSecurityWorkflowAction(ctx *StepContext, ev *corev1.SecurityWorkflowActionEvent) {
	if ev == nil {
		return
	}
	effs := e.secEngine.RunWorkflow(e.nowMs, security.WorkflowRequestFromProto(ev), e.securityDeviceOffers())
	e.emitSecurityEffects(ctx, effs)
	e.maybeRequestEntropy(ctx)
}

func (e *Engine) handleSecurityOpenNotify(ctx *StepContext, ev *corev1.SecurityOpenNotifyEvent) {
	effs := e.secEngine.HandleOpenNotify(e.nowMs, ev)
	e.emitSecurityEffects(ctx, effs)
	e.maybeRequestEntropy(ctx)
}

func (e *Engine) handleSecurityPollTimer(ctx *StepContext) {
	effs := e.secEngine.HandleSecurityPollTick(e.nowMs)
	e.emitSecurityEffects(ctx, effs)
	e.maybeRequestEntropy(ctx)
}

type secOpKind uint8

const (
	secOpSyncStates secOpKind = iota + 1
	secOpCoordSign
	secOpCoordAgree
	secOpDirBatch
	secOpStoredEvents
	secOpDirectEvents
	secOpSealCmd
	secOpOpenCmdOutcome
	secOpSealPrefs
	secOpAuthToken
	secOpAuthRetry
	secOpForwardAuth
	secOpPushAuth
	secOpScheduleCache
	secOpSessionImage
	secOpTerminalAuth
	secOpTerminalAttachAuth
	secOpTerminalSeal
	secOpTerminalOpen
)

type dirBatchKind uint8

const (
	dirKindBootstrap dirBatchKind = iota + 1
	dirKindListsFetched
	dirKindSessionsPage
	dirKindSessionByID
	dirKindDevices
	dirKindStreamMachine
	dirKindStreamSession
	dirKindStreamPrefs
	dirKindStreamDevice
	dirKindPrefsLoad
	dirKindPrefsCASGet
	dirKindPrefsCASPut
)

type storedEventsKind uint8

const (
	storedEventsCache storedEventsKind = iota + 1
	storedEventsPage
	storedEventsStream
	storedEventsEarlierCache
	storedEventsEarlierPage
)

type dirSessIdx struct {
	keyIdx  int
	metaIdx int
}

type dirBatchMeta struct {
	kind           dirBatchKind
	refreshRun     uint64
	listingGen     uint64
	devGen         uint64
	legID          uint64
	sid            string
	headOpID       string
	evNext         *v1.SessionCursor
	mp, sp, rp, dp map[string]uint64
	wm             *v1.Machine
	ws             *v1.RemoteSession
	wd             *v1.Device
}

type pendingSecOp struct {
	kind             secOpKind
	opID             uint64
	dir              dirBatchMeta
	machines         []*v1.Machine
	sessions         []*v1.RemoteSession
	devices          []*v1.Device
	prefs            []*v1.AccountPrefsObject
	mIdx             []int
	sIdx             []dirSessIdx
	dIdx             []int
	pIdx             []int
	eventsKind       storedEventsKind
	stored           []*v1.StoredEvent
	lifeGen          uint64
	b                *EventBuffer
	agent            v1.Agent
	wasBackfilling   bool
	rawCount         int
	firstSeq         uint64
	lastSeq          uint64
	more             bool
	hasEarlier       bool
	snapEnv          *v1.Envelope
	rawSnapBytes     []byte
	sid              string
	machineID        string
	imageID          string
	rawEnvBytes      []byte
	fromCache        bool
	fromDirect       bool
	streamID         string
	termAttachLeg    []byte
	termSeq          uint64
	termDeadlineMs   uint64
	termIsInput      bool
	directEventCost  int
	directEventGen   uint64
	termFrameBytes   []byte
	termPlainInput   []byte
	termControlKind  uint8
	termHistoryReqID string
	termItem         *pendingTermSend
	termPrevOff      int
	termItemPopped   bool
	termChunkBytes   int
	termOpenBatch    []*pendingTermOpen
	pcID             uint64
	prep             *PreparedCommand
	cmdEv            *cmdOutcome
	headOpID         string
	baseRev          uint64
	nextPrefs        *v1.ProjectPrefs
	fwdLeg           *pendingForwardLeg
	push             *pendingPushRpc
}

func (e *Engine) allocSecOp(op *pendingSecOp) uint64 {
	e.nextSecOpTag++
	tag := e.nextSecOpTag
	e.secOps[tag] = op
	return tag
}

func (e *Engine) takeSecOp(tag uint64) *pendingSecOp {
	op := e.secOps[tag]
	if op != nil {
		delete(e.secOps, tag)
	}
	return op
}

// OnSecurityStateChanged implements security.AsyncSink.
func (e *Engine) OnSecurityStateChanged() {
	if stepCtx := e.activeStepCtx; stepCtx != nil {
		e.syncSecurityStateFromEngine(stepCtx, true)
	}
}

// OnSyncStatesDone implements security.AsyncSink.
func (e *Engine) OnSyncStatesDone(tag uint64, err error) {
	op := e.takeSecOp(tag)
	if op == nil {
		return
	}
	stepCtx := e.activeStepCtx
	if stepCtx == nil {
		// Defer until the next step enters a StepContext instead of dropping
		// the completion or mutating transport state outside the step model.
		e.pendingSyncDone = append(e.pendingSyncDone, deferredSyncStatesDone{opID: op.opID, err: err})
		return
	}
	e.applySyncStatesDone(stepCtx, op.opID, err)
}

func (e *Engine) applySyncStatesDone(stepCtx *StepContext, opID uint64, err error) {
	isLatest := e.activeSecOpID == 0 || e.activeSecOpID == opID
	if e.activeSecOpID == opID {
		e.activeSecOpID = 0
	}
	if err != nil {
		e.syncSecurityStateFromEngine(stepCtx, false)
		if isLatest {
			e.emitCoordEffects(stepCtx, e.ensureTransportCoord().OnAuthorizeDone(e.nowMs, false))
		}
	} else if !e.syncSecurityStateFromEngine(stepCtx, true) && isLatest {
		e.emitCoordEffects(stepCtx, e.ensureTransportCoord().OnAuthorizeDone(e.nowMs, false))
	}
	e.maybeRequestEntropy(stepCtx)
}

func (e *Engine) flushPendingSyncDone(ctx *StepContext) {
	if ctx == nil || len(e.pendingSyncDone) == 0 {
		return
	}
	pending := e.pendingSyncDone
	e.pendingSyncDone = nil
	for _, item := range pending {
		e.applySyncStatesDone(ctx, item.opID, item.err)
	}
}

// OnAuthTokenDone implements security.AsyncSink.
func (e *Engine) OnAuthTokenDone(tag uint64, res security.AuthTokenResult) {
	op := e.takeSecOp(tag)
	if op == nil {
		return
	}
	stepCtx := e.activeStepCtx
	if stepCtx == nil {
		return
	}
	switch op.kind {
	case secOpAuthToken:
		e.handleTokenResult(stepCtx, tokenResult{
			OpID:           op.opID,
			Token:          res.Token,
			ExpiresMs:      res.ExpiresMs,
			Removed:        res.Removed,
			UnresolvedHost: res.UnresolvedHost,
			ErrorCode:      res.ErrorCode,
			Error:          res.Error,
		})
	case secOpAuthRetry:
		e.finishAuthRetry(stepCtx, tag, res)
	case secOpForwardAuth:
		e.finishForwardAuth(stepCtx, op.fwdLeg, res)
	case secOpPushAuth:
		e.finishPushAuth(stepCtx, op.push, res)
	case secOpTerminalAuth:
		e.finishTerminalAuth(stepCtx, op.streamID, res)
	case secOpTerminalAttachAuth:
		e.finishTerminalAttachAuth(stepCtx, op, res)
	}
	e.maybeRequestEntropy(stepCtx)
}

// OnKeySignDone implements security.AsyncSink.
func (e *Engine) OnKeySignDone(tag uint64, sig []byte, err error) {
	op := e.takeSecOp(tag)
	if op == nil {
		return
	}
	stepCtx := e.activeStepCtx
	if stepCtx == nil {
		return
	}
	e.emitCoordEffects(stepCtx, e.ensureTransportCoord().OnKeySigned(e.nowMs, op.opID, sig, err == nil))
}

// OnKeyAgreeDone implements security.AsyncSink.
func (e *Engine) OnKeyAgreeDone(tag uint64, shared []byte, err error) {
	op := e.takeSecOp(tag)
	if op == nil {
		return
	}
	stepCtx := e.activeStepCtx
	if stepCtx == nil {
		return
	}
	e.emitCoordEffects(stepCtx, e.ensureTransportCoord().OnKeyAgreed(e.nowMs, op.opID, shared, err == nil))
}

// OnOpenBatchDone implements security.AsyncSink.
func (e *Engine) OnOpenBatchDone(tag uint64, results []security.OpenResult) {
	op := e.takeSecOp(tag)
	if op == nil {
		return
	}
	stepCtx := e.activeStepCtx
	if stepCtx == nil {
		return
	}
	switch op.kind {
	case secOpDirBatch:
		e.finishDirectoryBatch(stepCtx, op, results)
	case secOpStoredEvents:
		e.finishStoredEvents(stepCtx, op, results)
	case secOpDirectEvents:
		e.finishDirectEventsOpen(stepCtx, op, results)
	case secOpOpenCmdOutcome:
		e.finishOpenCmdOutcome(stepCtx, op, results)
	case secOpScheduleCache:
		e.finishScheduleCacheOpen(stepCtx, op, results)
	case secOpSessionImage:
		e.finishSessionImageOpen(stepCtx, op, results)
	case secOpTerminalOpen:
		e.finishTerminalOpen(stepCtx, op, results)
	}
}

// OnSealEnvelopeDone implements security.AsyncSink.
func (e *Engine) OnSealEnvelopeDone(tag uint64, sr security.SealResult, _ error) {
	op := e.takeSecOp(tag)
	if op == nil {
		return
	}
	stepCtx := e.activeStepCtx
	if stepCtx == nil {
		return
	}
	switch op.kind {
	case secOpSealCmd:
		e.finishSealCmd(stepCtx, op, sr)
	case secOpSealPrefs:
		e.finishSealPrefs(stepCtx, op, sr)
	case secOpTerminalSeal:
		e.finishTerminalSeal(stepCtx, op, sr)
	}
}

func (e *Engine) cloneRefreshSnapshots() (mp, sp, rp, dp map[string]uint64) {
	return maps.Clone(e.refreshSnapshotM), maps.Clone(e.refreshSnapshotS), maps.Clone(e.refreshSnapshotR), maps.Clone(e.refreshSnapshotD)
}

// SecurityEngine returns the engine's embedded security.Engine.
func (e *Engine) SecurityEngine() *security.Engine {
	return e.secEngine
}

// SetSecurityPollObserver registers an observer for managed TIMER_KIND_SECURITY_POLL updates.
func (e *Engine) SetSecurityPollObserver(obs security.PollObserver) {
	if e != nil && e.secEngine != nil {
		e.secEngine.SetPollObserver(obs)
	}
}

// EmitSecurityEffects routes security effects through sync's timer/token/meta pipeline.
func (e *Engine) EmitSecurityEffects(ctx *StepContext, effs []*corev1.Effect) {
	e.emitSecurityEffects(ctx, effs)
	e.maybeRequestEntropy(ctx)
}

// SecurityDeviceOffers returns verified client device metadata from the sync directory.
func (e *Engine) SecurityDeviceOffers() []security.DeviceOfferInfo {
	return e.securityDeviceOffers()
}

// RefreshDevices triggers a device directory refresh when sync is running.
func (e *Engine) RefreshDevices(ctx *StepContext, force bool) {
	if e != nil && e.running && !e.removed {
		e.startRefreshDevices(ctx, force)
	}
}

// ForceRefreshDevices triggers a device directory refresh whenever the device is not removed
// (even if live sync is not currently running, matching TransportEvent.RefreshDevicesAction).
func (e *Engine) ForceRefreshDevices(ctx *StepContext) {
	if e != nil && !e.removed {
		e.startRefreshDevices(ctx, true)
	}
}

// RefreshDirectory triggers a full machines/sessions/devices directory refresh when sync is running.
func (e *Engine) RefreshDirectory(ctx *StepContext) {
	if e != nil && e.running && !e.removed {
		e.startRefresh(ctx)
	}
}

// OnDeviceRemoved immediately removes a server-confirmed removed device from the local
// device directory and marks any matching machine archived before the async directory refresh completes.
func (e *Engine) OnDeviceRemoved(ctx *StepContext, deviceID string) {
	if e == nil || deviceID == "" {
		return
	}
	wasMachine := e.security.TrustedMachines[deviceID]
	if dev := e.devices[deviceID]; dev != nil && dev.Kind == v1.DeviceKind_DEVICE_KIND_MACHINE {
		wasMachine = true
	}
	delete(e.devices, deviceID)
	e.invalidateDeviceNames()
	delete(e.security.TrustedClients, deviceID)
	delete(e.security.TrustedMachines, deviceID)
	delete(e.directReady, deviceID)
	if wasMachine {
		if e.security.ArchiveMachines == nil {
			e.security.ArchiveMachines = make(map[string]bool)
		}
		e.security.ArchiveMachines[deviceID] = true
		if m := e.machines[deviceID]; m != nil {
			m.Archived = true
			m.Online = false
		}
		e.machineOrderStale = true
	}
	ctx.Dirty.MarkAll()
}

// OnMachineRecordsDeleted immediately drops a machine whose server-side records were
// permanently deleted (along with its sessions and local cache entries) before the async refresh completes.
func (e *Engine) OnMachineRecordsDeleted(ctx *StepContext, machineID string) {
	if e == nil || machineID == "" {
		return
	}
	delete(e.devices, machineID)
	e.invalidateDeviceNames()
	delete(e.security.ArchiveMachines, machineID)
	e.dropMachine(ctx, machineID)
	ctx.Dirty.MarkAll()
}

// SyncRemoved reports whether sync has marked the current device removed.
func (e *Engine) SyncRemoved() bool {
	return e != nil && e.removed
}

// SetPlatformIdentity records the shell's platform and device description metadata.
func (e *Engine) SetPlatformIdentity(platform, description string) {
	if e == nil {
		return
	}
	if platform != "" {
		e.selfPlatform = platform
	}
	if description != "" {
		e.selfDescription = description
	}
}

// SetInitialNetworkState seeds network availability and signature prior to starting sync.
func (e *Engine) SetInitialNetworkState(available bool, signature string) {
	if e == nil {
		return
	}
	e.networkAvailable = available
	if signature != "" {
		e.networkSignature = signature
	}
}

// InvalidateAccountAuthForExit marks the outgoing account as exiting, drops cached tokens and
// pending 401-retry queues, and advances security.Engine's accountGen so late login RPCs on the
// P2-5 relay pipe or legacy security RPC pipe are silently discarded without emitting token updates.
func (e *Engine) InvalidateAccountAuthForExit(ctx *StepContext) {
	if e == nil {
		return
	}
	e.exitingAccount = true
	e.pendingRecovery, e.wasBackgrounded, e.fgResumeMonoMs = pendingRecoveryState{}, false, 0
	e.cachedToken = ""
	e.tokenExpiresMs = 0
	if e.activeTokenOpID != 0 {
		e.activeTokenOpID = 0
		e.connecting = false
	}
	prevCtx := e.activeStepCtx
	e.activeStepCtx = ctx
	defer func() { e.activeStepCtx = prevCtx }()

	queue := e.authRetryQueue
	e.authRetryInFlight = false
	e.authRetryQueue = nil
	canceledEv := &security.NormalizedRelayRpcResult{
		ConnectCode:       security.ConnectCodeCanceled,
		DiagnosticMessage: "canceled",
	}
	for _, item := range queue {
		if item != nil && item.op != nil {
			e.dispatchRelayRpcResult(ctx, item.op, canceledEv)
		}
	}
	if e.secEngine != nil {
		e.emitSecurityEffects(ctx, e.secEngine.InvalidateAccountAuth())
	}
}

// SetDeviceMetaUpdatesPaused pauses or resumes background self-description device meta
// updates (e.g. while DeleteAccount or exit push unregistration is in flight).
func (e *Engine) SetDeviceMetaUpdatesPaused(paused bool) {
	if e == nil {
		return
	}
	e.deviceMetaUpdatesPaused = paused
}

// IsExitingAccount reports whether sync is currently in the exit/account-teardown state.
func (e *Engine) IsExitingAccount() bool {
	return e != nil && e.exitingAccount
}

// ResumeAccountAuthAfterFailedExit clears the exitingAccount guard after ClearSecurity fails
// and the user stays on the current account, allowing subsequent token/auth results to proceed.
func (e *Engine) ResumeAccountAuthAfterFailedExit() {
	if e == nil {
		return
	}
	e.exitingAccount = false
	e.deviceMetaUpdatesPaused = false
}

// StopAllForLogout stops sync, cancels all active timers/streams/direct routes/relay RPCs/terminals,
// settles pending image/push waiters, and discards cached tokens.
func (e *Engine) StopAllForLogout(ctx *StepContext) {
	if e == nil {
		return
	}
	e.exitingAccount = true
	e.pendingRecovery, e.wasBackgrounded, e.fgResumeMonoMs = pendingRecoveryState{}, false, 0
	prevCtx := e.activeStepCtx
	e.activeStepCtx = ctx
	defer func() { e.activeStepCtx = prevCtx }()

	if e.cachedToken != "" {
		e.cachedToken = ""
		e.tokenExpiresMs = 0
	}
	e.handleLifecycle(ctx, &corev1.SyncLifecycleAction{
		Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP,
	})
	// Normal STOP preserves app-owned and security-poll timers; logout discards the entire
	// outgoing Model/Engine and must cancel every shell timer.
	e.cancelAllTimersIncludingApp(ctx)
	clear(e.watchedSessions)
	// Normal STOP preserves Forward/PrefsPut/Healthz; logout must cancel every remaining relay RPC
	// and settle every auth-retry waiter before the outgoing Engine is discarded.
	e.cancelAllSyncRelayRpcs(ctx, true)
	if e.secEngine != nil {
		e.emitSecurityEffects(ctx, e.secEngine.InvalidateAccountAuth())
	}
	if len(e.secOps) > 0 {
		tags := make([]uint64, 0, len(e.secOps))
		for tag := range e.secOps {
			tags = append(tags, tag)
		}
		slices.Sort(tags)
		for _, tag := range tags {
			op := e.secOps[tag]
			if op == nil {
				continue
			}
			switch op.kind {
			case secOpSessionImage:
				e.emitSessionImageLoaded(ctx, &corev1.SessionImageLoadedEffect{
					OpId:      op.opID,
					SessionId: op.sid,
					ImageId:   op.imageID,
					Status:    corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_ERROR,
					ErrorCode: "canceled",
				})
			case secOpPushAuth:
				if op.push != nil {
					e.emitPushRpcResult(ctx, &corev1.PushRpcResultEffect{
						OpId:      op.push.opID,
						Ok:        false,
						Retryable: true,
						Error:     "canceled",
					})
				}
			}
		}
		clear(e.secOps)
	}
	e.pendingSyncDone = nil
}

// MachineDisplayName returns the human-readable name for a synced machine ID, if known.
func (e *Engine) MachineDisplayName(machineID string) string {
	if e == nil || machineID == "" {
		return ""
	}
	m := e.machines[machineID]
	if m == nil || m.Meta == nil {
		return ""
	}
	return m.Meta.Hostname
}
