// Package app hosts the shared Core state machine and Dispatch/View entrypoints
// exposed to Web, Android, and iOS shells.
package app

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/images"
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/usage"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/proto"
)

func mustMarshal(m proto.Message) []byte {
	b, err := proto.Marshal(m)
	if err != nil {
		panic(err)
	}
	return b
}

// Core wraps the unified sync Engine and screen ViewModel builders behind a single Dispatch/View API.
type Core struct {
	m                     *Model
	clientCfg             *clientInitConfig
	nextSyncOpSeq         uint64
	nextRelayOpSeq        uint64
	nextLegSeq            uint64
	nextSecOpID           uint64
	nextTimerSeq          uint64
	nextDirectSendSeq     uint64
	nextPCID              uint64
	nextTransportAgreeOp  uint64
	nextTransportSignOp   uint64
	nextTicketID          uint64
	nextTransportRound    transport.RoundID
	nextScheduleCacheOpID uint64
	nextAttOpID           uint64
	nextSFOpID            uint64
	nextPushApplyOpID     uint64
	nextDirectPrefOpID    uint64
	nextSecActionID       uint64
	nextSecEffectOp       uint64
	nextMachinePollGen    uint64
	nextScheduleSeenOp    uint64
}

func (c *Core) nextPollGeneration() uint64 {
	c.nextMachinePollGen++
	return c.nextMachinePollGen
}

func (c *Core) nextScheduleSeenOpID() uint64 {
	c.nextScheduleSeenOp++
	return c.nextScheduleSeenOp
}

// New constructs a Core instance with fresh sync state and screen caches.
func New() *Core {
	c := &Core{}
	c.initModel()
	return c
}

func (c *Core) initModel() {
	c.m = newModel()
	if c.nextSyncOpSeq > 0 {
		c.m.sync.SetNextOpSeq(c.nextSyncOpSeq)
	}
	if c.nextRelayOpSeq > 0 {
		c.m.sync.SetNextRelayOpSeq(c.nextRelayOpSeq)
	}
	if c.nextLegSeq > 0 {
		c.m.sync.SetNextLegSeq(c.nextLegSeq)
	}
	if c.nextSecOpID > 0 {
		c.m.sync.SecurityEngine().SetNextOpID(c.nextSecOpID)
	}
	if c.nextTimerSeq > 0 {
		c.m.sync.SetNextTimerSeq(c.nextTimerSeq)
	}
	if c.nextDirectSendSeq > 0 {
		c.m.sync.SetNextDirectSendSeq(c.nextDirectSendSeq)
	}
	c.m.sync.SetTransportCounters(transport.CoordinatorCounters{
		NextAgreeOp:  c.nextTransportAgreeOp,
		NextSignOp:   c.nextTransportSignOp,
		NextPCID:     c.nextPCID,
		NextTicketID: c.nextTicketID,
		NextRound:    c.nextTransportRound,
	})
	if c.nextScheduleCacheOpID > c.m.nextScheduleCacheOpID {
		c.m.nextScheduleCacheOpID = c.nextScheduleCacheOpID
	}
	c.m.seedAttOpID = c.nextAttOpID
	c.m.seedSFOpID = c.nextSFOpID
	c.m.seedPushApplyOpID = c.nextPushApplyOpID
	c.m.seedDirectPrefOpID = c.nextDirectPrefOpID
	c.m.state.DraftViewFn = func(scope *corev1.DraftScope) *corev1.AttachmentDraftView {
		return c.buildAttachmentDraftView(scope, false)
	}
	c.m.sync.SetSecurityPollObserver(c)
}

// Close releases references held by Core.
func (c *Core) Close() {}

// View renders the requested screen from the current synchronized state.
func (c *Core) View(screen *corev1.Screen) (*corev1.ViewModel, error) {
	if screen == nil {
		return nil, errors.New("app: nil screen request")
	}
	c.m.decodeScopeIfReady()

	switch s := screen.Screen.(type) {
	case *corev1.Screen_Home:
		endedLimit := c.m.homeEndedLimit
		if s.Home != nil && s.Home.EndedLimit != 0 {
			endedLimit = int(s.Home.EndedLimit)
		}
		return &corev1.ViewModel{
			View: &corev1.ViewModel_Home{
				Home: screens.BuildHome(c.m.state, endedLimit),
			},
		}, nil

	case *corev1.Screen_Project:
		return &corev1.ViewModel{
			View: &corev1.ViewModel_Project{
				Project: screens.BuildProject(c.m.state, s.Project.GetMachineId(), s.Project.GetPickerKey()),
			},
		}, nil

	case *corev1.Screen_NewSession:
		var key string
		if s.NewSession != nil {
			key = s.NewSession.ProjectKey
		}
		if key == "" {
			key = c.m.state.StandaloneProjectKey
		}
		return &corev1.ViewModel{
			View: &corev1.ViewModel_NewSession{
				NewSession: screens.BuildNewSession(c.m.state, key),
			},
		}, nil

	case *corev1.Screen_Connection:
		w := c.m.sync.World()
		needDevices := w.World.ManagerName == "" && w.AuthorityDeviceID != ""
		return &corev1.ViewModel{
			View: &corev1.ViewModel_Connection{
				Connection: screens.BuildConnection(c.m.state, c.buildSyncState(sync.SyncStateOpts{IncludeDevices: needDevices})),
			},
		}, nil

	case *corev1.Screen_Session:
		return c.viewSession(s.Session)

	case *corev1.Screen_Usage:
		return c.viewUsage(s.Usage)

	case *corev1.Screen_AttachmentDraft:
		return c.viewAttachmentDraft(s.AttachmentDraft)

	default:
		if vm, ok, err := c.viewSettings(screen); ok || err != nil {
			return vm, err
		}
		if vm, handled, err := c.viewSchedules(screen); handled {
			return vm, err
		}
		if vm, handled, err := c.viewSecurity(screen); handled {
			return vm, err
		}
		return nil, errors.New("app: unsupported screen")
	}
}

func (c *Core) effectiveServerURL() string {
	if s := c.m.sync.ActiveServerURL(); s != "" {
		return s
	}
	if c.m.sec != nil {
		if c.m.sec.ui.Status != nil && c.m.sec.ui.Status.Server != "" {
			return c.m.sec.ui.Status.Server
		}
		if c.m.sec.ui.EntryDefaultServer != "" {
			return c.m.sec.ui.EntryDefaultServer
		}
	}
	return ""
}

// buildSyncState builds an internal SyncState snapshot on demand with localized
// Text fields populated by screens from structured sync reasons.
func (c *Core) buildSyncState(opts sync.SyncStateOpts) *world.SyncState {
	sv := screens.ApplySyncStateTexts(
		c.m.sync.BuildSyncState(opts),
		c.m.sync.World(),
		c.m.sync.ConnectionStep(),
		c.m.sync.DevicesError(),
	)
	if sv.ServerURL == "" {
		sv.ServerURL = c.effectiveServerURL()
	}
	return sv
}

// Dispatch advances sync and UI state for ev and returns ordered side effects for the shell.
func (c *Core) Dispatch(ev *corev1.Event) *corev1.EffectBatch {
	if ev == nil {
		return &corev1.EffectBatch{}
	}

	prevDemo := c.m.sync.IsDemoMode()
	consumed, stepRes := c.m.sync.HandleEvent(ev)
	c.m.adoptHomeScopeToken()

	var tailEffects []*corev1.Effect
	if consumed {
		c.onSyncEventConsumed(ev, stepRes, &tailEffects, &stepRes.Dirty)
		c.onSessionSyncEvent(ev)
	} else {
		stepPrev, stepCtx := c.m.sync.BeginStep()
		tailEffects = c.dispatchUI(stepCtx, ev)
		uiRes := c.m.sync.EndStep(stepPrev, stepCtx)
		stepRes.Merge(uiRes)
	}

	extra, extraDirty := c.processSyncStep(stepRes, ev.GetMedia() != nil)
	stepRes.Dirty.Merge(extraDirty)

	effects := make([]*corev1.Effect, 0, len(stepRes.Effects)+len(tailEffects)+len(extra)+1)
	effects = append(effects, stepRes.Effects...)
	effects = append(effects, tailEffects...)
	effects = append(effects, extra...)

	nowMs := ev.GetNowMs()
	if nowMs <= 0 {
		nowMs = c.m.sync.NowMs()
	}
	c.decorateEffects(effects, stepRes.SecurityWorkflowMeta, stepRes.SecurityNotifyOutcomes, stepRes.SecurityBootstrapError, nowMs)
	var secRes sync.StepResult
	effects = c.processSecurityEffects(effects, stepRes.SecurityWorkflowMeta, stepRes.SecurityBootstrapError, nowMs, &secRes)
	stepRes.Merge(secRes)
	if len(secRes.Settled) > 0 {
		c.drainSettledCommands(secRes.Settled, &effects, &stepRes.Dirty)
	}
	c.pruneRemovedWatchesAndVisibleSessions(stepRes, &effects)
	if stepRes.Dirty.Connection || stepRes.Dirty.Machines || stepRes.Dirty.Sessions || stepRes.Dirty.Direct || stepRes.Dirty.Security {
		refRes := c.runSyncStep(&effects, &stepRes.Dirty, func(refCtx *sync.StepContext) {
			c.refreshTerminalUIs(refCtx, &effects)
		})
		stepRes.Merge(sync.StepResult{
			RemovedSessions:      refRes.RemovedSessions,
			RemovedMachines:      refRes.RemovedMachines,
			DemoSessionsReplaced: refRes.DemoSessionsReplaced,
			DemoMachinesReplaced: refRes.DemoMachinesReplaced,
		})
	}
	if secRes.Dirty.Machines || secRes.Dirty.Security {
		c.reconcileWatchedMachinePolls(&effects)
		c.evictUntrustedScheduleSnapshots()
		if c.m.schedActive {
			c.runSyncStep(&effects, &stepRes.Dirty, func(syncCtx *sync.StepContext) {
				c.reconcileSchedules(syncCtx, &effects)
			})
		}
	}
	if prevDemo != c.m.sync.IsDemoMode() {
		c.m.stateDirty |= domAppRootDemo
	}
	c.reconcileMachineStaleTicks(&effects)
	c.reconcileSessionTimers(stepRes.Dirty, &effects)
	c.reconcileConnDisconnectTick(&effects)
	c.reconcileConnCheckElapsedTick(&effects)
	c.reconcileUsageSkeletonTimer(&effects)
	if curSrv := c.effectiveServerURL(); curSrv != c.m.lastServerURL {
		c.m.lastServerURL = curSrv
		c.m.settingsDirty.Settings = true
	}
	effects = c.appendRenderEffect(effects, stepRes.Dirty)
	if c.m.sync.IsExitingAccount() {
		effects = filterAccountCacheWritesForExit(effects)
	}
	return &corev1.EffectBatch{Effects: effects}
}

func isAccountCacheWriteEffect(eff *corev1.Effect) bool {
	if eff == nil {
		return false
	}
	if st := eff.GetStorage(); st != nil {
		switch st.GetEffect().(type) {
		case *corev1.StorageEffect_CacheWrite,
			*corev1.StorageEffect_SaveHomeScope,
			*corev1.StorageEffect_PersistClientPrefs,
			*corev1.StorageEffect_UsageCacheWrite,
			*corev1.StorageEffect_ScheduleWriteCache,
			*corev1.StorageEffect_ScheduleSaveSeen:
			return true
		case *corev1.StorageEffect_ConnectionQualityStore:
			if cq := st.GetConnectionQualityStore(); cq != nil && cq.Op != connQualityOpDelete {
				return true
			}
		}
	}
	if md := eff.GetMedia(); md != nil {
		switch md.GetEffect().(type) {
		case *corev1.MediaEffect_SharedFileWriteChunk,
			*corev1.MediaEffect_SharedFileVerifyAndCommit,
			*corev1.MediaEffect_DraftStorageWrite:
			return true
		}
	}
	return false
}

func filterAccountCacheWritesForExit(effects []*corev1.Effect) []*corev1.Effect {
	dst := effects[:0]
	for _, eff := range effects {
		if isAccountCacheWriteEffect(eff) {
			continue
		}
		dst = append(dst, eff)
	}
	return dst
}

func (c *Core) decorateEffects(
	effects []*corev1.Effect,
	workflowMeta map[uint64]security.WorkflowMeta,
	notifyOutcomes map[uint64]security.NotifyOutcome,
	bootErr security.BootstrapErrorMeta,
	nowMs int64,
) {
	if len(effects) == 0 {
		return
	}
	screens.DecorateSecurityEffects(effects, workflowMeta, notifyOutcomes, bootErr, nowMs)
	decorateSessionImageEffects(effects, c.m.state.World.Connection == lists.ConnConnected)
	decorateTerminalStateEffects(effects)
}

func decorateSessionImageEffects(effects []*corev1.Effect, connected bool) {
	for _, eff := range effects {
		img := eff.GetMedia().GetSessionImageLoaded()
		if img == nil {
			continue
		}
		if img.Status == corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_OK {
			if img.MimeType == "" {
				img.MimeType = images.FormatMime(img.Format)
			}
			continue
		}
		switch img.Status {
		case corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_EXPIRED:
			img.NoteText = text.Msg(text.KeyImageOriginalExpired)
			img.CanRetry = false
		case corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_MISSING:
			img.NoteText = text.Msg(text.KeyImageOriginalNotUploaded)
			img.CanRetry = false
		case corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_BAD:
			if img.ErrorText == nil {
				switch {
				case img.RetiredHistory || img.ErrorCode == "retired_history":
					img.ErrorText = text.Msg(text.KeyErrorsThisHistoryUsesAnOldEncryptionFormatAndCan)
				case img.ErrorCode == "format_mismatch":
					img.ErrorText = text.Msg(text.KeyErrorsImageContentDoesNotMatchItsFormat)
				case img.ErrorCode == "lease":
					img.ErrorText = text.Msg(text.KeyErrorsRemoteControlExpiredSavingChangesSessionControlAndNew)
				case img.ErrorCode == "unavailable":
					img.ErrorText = text.Msg(text.KeyErrorsWaitingForTheOwningComputerToUpdateTheCurrentRemote)
				default:
					img.ErrorText = text.Msg(text.KeyErrorsInvalidCiphertextSignatureKeyOrContentVerificationFailed)
				}
			}
			if img.RetiredHistory || img.ErrorCode == "retired_history" {
				img.NoteText = img.ErrorText
			} else {
				img.NoteText = text.Msg(text.KeyImageVerifyFailedReason, text.ArgText("reason", img.ErrorText))
			}
			img.CanRetry = false
		default:
			if img.ErrorText == nil {
				switch img.ErrorCode {
				case "not_found":
					img.ErrorText = text.Msg(text.KeyCommonCannotFindThisSession)
				case "deadline_exceeded", "timeout":
					img.ErrorText = text.Msg(text.KeyErrorsConnectionTimedOut)
				case "network", "unavailable", "unresolved_host":
					img.ErrorText = text.Msg(text.KeyConnectionNoServer)
				case "unauthenticated", "permission_denied":
					img.ErrorText = text.Msg(text.KeyErrorsTheServerDoesNotRecognizeThisDeviceItMay)
				default:
					img.ErrorText = text.Msg(text.KeyErrorsCommandFailed)
				}
			}
			if !connected || img.ErrorCode == "offline" {
				img.NoteText = text.Msg(text.KeyImageLoadConnected)
				img.CanRetry = false
			} else {
				img.NoteText = text.Msg(text.KeyImageDownloadFailedReason, text.ArgText("reason", img.ErrorText))
				img.CanRetry = true
			}
		}
	}
}

func decorateTerminalStateEffects(effects []*corev1.Effect) {
	for _, eff := range effects {
		st := eff.GetTransport().GetTerminalStateChanged()
		if st == nil {
			continue
		}
		reason := st.Reason
		if st.ReasonText == nil {
			switch st.State {
			case corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_REBUILD:
				st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionClosed)
			case corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED:
				switch reason {
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_CONFLICT:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalFramesAreOutOfOrder)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_REPLAY_OVERFLOW:
					st.ReasonText = text.Msg(text.KeyTerminalReplayOverflow)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_OUTPUT_BACKLOG:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalOutputBacklogReconnectForTheLatestDisplay)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_BACKLOG:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalInputBacklogReconnect)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_NOT_FOUND:
					st.ReasonText = text.Msg(text.KeyCommonCannotFindThisSession)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_CANCELED:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionCanceled)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_CLOSED:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionClosed)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_SOCKET_ERROR:
					if st.OpenSettled && !st.OpenOk {
						st.ReasonText = text.Msg(text.KeyErrorsCannotConnectToTerminal)
					} else {
						st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionDropped)
					}
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_TIMEOUT:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionTimedOutReconnect)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_LEASE_EXPIRED:
					st.ReasonText = text.Msg(text.KeyErrorsRemoteControlExpiredSavingChangesSessionControlAndNew)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNAVAILABLE:
					st.ReasonText = text.Msg(text.KeyErrorsWaitingForTheOwningComputerToUpdateTheCurrentRemote)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_INVALID:
					st.ReasonText = text.Msg(text.KeyErrorsInvalidCiphertextSignatureKeyOrContentVerificationFailed)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_PROTOCOL_MISMATCH:
					st.ReasonText = text.Msg(text.KeyTerminalProtocolMismatch)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_SESSION_EXITED:
					st.ReasonText = text.Msg(text.KeyTerminalSessionEnded)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_TERMINAL_CLOSED:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionClosed)
				default:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionDropped)
				}
			}
		} else if st.State == corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED &&
			reason == corev1.TerminalStateReason_TERMINAL_STATE_REASON_SOCKET_ERROR && st.ReasonText.Key == "" && st.ReasonText.Literal != "" {
			rawLiteral := st.ReasonText.Literal
			st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionDroppedReason, text.Str("reason", rawLiteral))
			if st.OpenError != nil && st.OpenError.Key == "" && st.OpenError.Literal == rawLiteral {
				st.OpenError = st.ReasonText
			}
		}
		if st.OpenSettled && !st.OpenOk && st.OpenError == nil {
			st.OpenError = st.ReasonText
		}
	}
}

// runSyncStep runs fn inside a nested sync.StepContext, merges its Effects and Dirty flags
// into the caller's accumulators, and drains any Settled commands through the unified handler.
func (c *Core) runSyncStep(effects *[]*corev1.Effect, dirty *sync.DirtyFlags, fn func(ctx *sync.StepContext)) sync.StepResult {
	prev, ctx := c.m.sync.BeginStep()
	fn(ctx)
	res := c.m.sync.EndStep(prev, ctx)
	if effects != nil && len(res.Effects) > 0 {
		*effects = append(*effects, res.Effects...)
	}
	if dirty != nil {
		dirty.Merge(res.Dirty)
	}
	if len(res.Settled) > 0 {
		c.drainSettledCommands(res.Settled, effects, dirty)
	}
	return res
}

func (c *Core) drainSettledCommands(settled []sync.SettledCommand, effects *[]*corev1.Effect, dirty *sync.DirtyFlags) {
	if len(settled) == 0 {
		return
	}
	c.m.pendingSettled = append(c.m.pendingSettled, settled...)
	if c.m.drainingSettled {
		return
	}
	c.m.drainingSettled = true
	defer func() {
		c.m.drainingSettled = false
		c.m.pendingSettled = c.m.pendingSettled[:0]
	}()
	var localEff []*corev1.Effect
	if effects == nil {
		effects = &localEff
	}
	var localDirty sync.DirtyFlags
	if dirty == nil {
		dirty = &localDirty
	}
	for len(c.m.pendingSettled) > 0 {
		batch := append([]sync.SettledCommand(nil), c.m.pendingSettled...)
		c.m.pendingSettled = c.m.pendingSettled[:0]
		c.handleSettledBatch(batch, effects, dirty)
	}
}

func (c *Core) handleSettledBatch(batch []sync.SettledCommand, effects *[]*corev1.Effect, dirty *sync.DirtyFlags) {
	for _, sc := range batch {
		if sc.Result != nil && (sc.Result.GetListModels() != nil || sc.Result.GetGetSettings() != nil) {
			c.m.schedConfigUpdated = true
		}
		if c.settlePlanPreflight(sc, effects, dirty) {
			continue
		}
		if c.settleSharedFileChunk(sc, effects, dirty) {
			continue
		}
		if c.settleAttachmentUpload(sc, effects, dirty) {
			continue
		}
		c.processSessionSettled(sc, effects, dirty)
		meta, hasMeta := c.m.pendingCmdMeta[sc.RequestID]
		if hasMeta {
			delete(c.m.pendingCmdMeta, sc.RequestID)
			if isScheduleCmdKind(meta.kind) {
				c.settleScheduleCommand(sc, meta, effects, dirty)
				continue
			}
		} else if sc.SlotKey == "" {
			continue
		}

		kind := meta.kind
		if !hasMeta && len(sc.SlotKey) > len("create_session:") && sc.SlotKey[:len("create_session:")] == "create_session:" {
			kind = cmdKindCreateSession
			meta.projectKey = sc.SlotKey[len("create_session:"):]
		}

		switch kind {
		case cmdKindListModels:
			k := screens.MachineAgentKey{MachineID: meta.machineID, Agent: meta.agent}
			me := c.m.state.MachineModels[k]
			if me != nil && me.ActiveReqID != "" && sc.RequestID != "" && me.ActiveReqID != sc.RequestID {
				continue
			}
			if me == nil {
				me = &screens.ModelsCacheEntry{}
				c.m.state.MachineModels[k] = me
			}
			me.Loading = false
			if sc.Category == outcome.Executed && sc.Result != nil && sc.Result.GetListModels() != nil {
				me.Response = proto.CloneOf(sc.Result.GetListModels())
				me.Loaded = true
				me.Error = ""
				me.ErrorText = nil
			} else {
				me.ErrorText = screens.ReasonText(sc.ErrorReason)
				me.Error = sc.ErrorCode
				if me.Error == "" && me.ErrorText == nil {
					me.Error = "failed"
				}
			}
			c.m.stateDirty |= domMachineModels

		case cmdKindGetSettings:
			se := c.m.state.MachineSettings[meta.machineID]
			if se != nil && se.ActiveReqID != "" && sc.RequestID != "" && se.ActiveReqID != sc.RequestID {
				continue
			}
			if se == nil {
				se = &screens.SettingsCacheEntry{}
				c.m.state.MachineSettings[meta.machineID] = se
			}
			se.Loading = false
			if sc.Category == outcome.Executed && sc.Result != nil && sc.Result.GetGetSettings() != nil {
				if applyMachineSettingsIfFresh(se, sc.Result.GetGetSettings().GetSettings()) {
					if c.m.sync.ApplyMachineSettingsSnapshot(meta.machineID, se.Settings) {
						dirty.MarkMachines()
						c.m.markAllScheduleScreensDirty()
						c.m.usageDirty = true
						c.m.settingsDirty.markAll()
					}
					*effects = append(*effects, c.onGetSettingsSettled(sc, meta)...)
				}
			} else if !c.m.canAsk(meta.machineID) {
				// Not an answer: it is asked again once the computer can be reached.
				if c.m.activeMachineSettingsID == meta.machineID {
					c.m.waitingPages[openedPage{pageMachineSettings, meta.machineID}] = true
				}
			} else {
				se.ErrorText = screens.ReasonText(sc.ErrorReason)
				se.Error = sc.ErrorCode
				if se.Error == "" && se.ErrorText == nil {
					se.Error = "failed"
				}
				*effects = append(*effects, c.onGetSettingsSettled(sc, meta)...)
			}
			c.m.stateDirty |= domMachineSettings

		case cmdKindToggleMachineAgent:
			*effects = append(*effects, c.onToggleMachineAgentSettled(sc, meta, dirty)...)

		case cmdKindGetUsageStats:
			*effects = append(*effects, c.onUsageStatsSettled(sc, meta, dirty)...)

		case cmdKindConnCheckEcho, cmdKindConnCheckWork:
			*effects = append(*effects, c.onConnCheckCommandSettled(sc, meta, dirty)...)

		case cmdKindListDirs:
			if meta.pickerKey == "" {
				continue
			}
			var dp *screens.DirPickerState
			if c.m.state.DirPickers != nil {
				dp = c.m.state.DirPickers[meta.pickerKey]
			}
			if dp == nil || !dp.Open {
				continue
			}
			if dp.ActiveRequestID != "" && sc.RequestID != "" && dp.ActiveRequestID != sc.RequestID {
				continue
			}
			dp.Loading = false
			dp.ActiveRequestID = ""
			if sc.Category == outcome.Executed && sc.Result != nil && sc.Result.GetListDirectories() != nil {
				lr := sc.Result.GetListDirectories()
				if lr.Path != "" {
					dp.CurrentPath = lr.Path
				}
				dp.ParentPath = lr.Parent
				dp.Dirs = dirEntriesFromNames(lr.Dirs, dp.CurrentPath)
				dp.Error = ""
				dp.ErrorText = nil
			} else {
				dp.Dirs = nil
				if dp.ParentPath == "" && dp.CurrentPath != "" {
					dp.ParentPath = dirParentPath(dp.CurrentPath)
				}
				dp.ErrorText = screens.ReasonText(sc.ErrorReason)
				dp.Error = sc.ErrorCode
				if dp.Error == "" && dp.ErrorText == nil {
					dp.Error = "failed"
				}
			}
			dirty.Add(false, true, false)

		case cmdKindCreateSession:
			d := c.m.ensureDraft(meta.projectKey)
			if d == nil {
				continue
			}
			if sc.RequestID != "" && d.ActiveStartRequestID != sc.RequestID {
				continue
			}
			d.Busy = false
			if sc.Category == outcome.Executed && sc.ErrorCode == "" && sc.Result != nil && sc.Result.GetCreateSession() != nil {
				sess := sc.Result.GetCreateSession().GetSession()
				sessionID := ""
				if sess != nil {
					sessionID = sess.Id
				}
				d.Frozen = false
				d.Expired = false
				d.UnknownStart = false
				d.StartError = ""
				d.StartErrorText = nil
				d.DiskFull = false
				d.ActiveStartRequestID = ""
				d.SubmittedSig = ""
				d.Swarm = false
				hasCoreStart := c.m.attachments != nil && c.m.attachments.newSessionStarts[meta.projectKey] != nil
				if !hasCoreStart {
					d.Prompt = ""
					d.AttachmentCount = 0
					d.AttachmentsMoved = false
				}
				d.ResetOnNextOpen = true

				c.runSyncStep(effects, dirty, func(saveCtx *sync.StepContext) {
					if sess != nil && sess.Id != "" {
						c.m.sync.SeedSession(saveCtx, sc.MachineID, sess)
					}
					cfg := d.Config
					if cfg.Cwd == "" {
						cfg.Cwd = meta.projectKey
					}
					saved := lists.SavedSettings(c.m.state.World.Prefs, cfg.Cwd)
					op := lists.PlanStartSettings(cfg, &cfg, saved)
					if c.m.state.World.MachinesListed && saved != nil && saved.MachineId != "" && saved.MachineId != cfg.MachineID {
						savedMac := c.m.findMachine(saved.MachineId)
						if savedMac == nil || savedMac.Archived {
							if op == nil {
								agent := lists.EffectiveAgent(cfg.Agent)
								op = &lists.FullPrefsOp{
									Kind: lists.PrefsOpSetSettings,
									Path: cfg.Cwd,
									SetSettings: &lists.PrefsSetSettingsOp{
										Path:          cfg.Cwd,
										MachineID:     cfg.MachineID,
										UpdateMachine: true,
										Agent:         &agent,
										KeepExisting:  true,
									},
								}
							} else if op.SetSettings != nil {
								op.SetSettings.MachineID = cfg.MachineID
								op.SetSettings.UpdateMachine = true
							}
						}
					}
					if op != nil {
						c.m.sync.EnqueuePrefsOp(saveCtx, op, true, meta.projectKey)
					}
				})
				if sessionID != "" {
					*effects = append(*effects, lifecycleEff(&corev1.LifecycleEffect{Effect: &corev1.LifecycleEffect_Navigate{
						Navigate: &corev1.NavigateEffect{
							Route:      corev1.NavigateRoute_NAVIGATE_ROUTE_SESSION,
							ProjectKey: meta.projectKey,
							SessionId:  sessionID,
							MachineId:  sc.MachineID,
						},
					}}),
					)
				}
			} else if sc.Category == outcome.Unknown {
				d.Frozen = true
				d.Expired = sc.Expired
				d.UnknownStart = true
				d.DiskFull = false
				d.StartErrorText = screens.ReasonText(sc.ErrorReason)
				d.StartError = sc.ErrorCode
			} else {
				d.Frozen = false
				d.Expired = false
				d.UnknownStart = false
				d.ActiveStartRequestID = ""
				d.SubmittedSig = ""
				d.DiskFull = sc.ErrorCode == "disk_full"
				d.StartErrorText = screens.ReasonText(sc.ErrorReason)
				d.StartError = sc.ErrorCode
				if d.StartError == "" && d.StartErrorText == nil {
					d.StartError = "failed"
				}
			}
			c.onNewSessionCreateSettled(meta.projectKey, sc, effects, dirty)
			if sc.Category == outcome.Executed && c.m.activeNewSessionPagingKey == meta.projectKey {
				c.m.activeNewSessionPagingKey = ""
			}
			dirty.Add(true, true, true)
		default:
			*effects = append(*effects, c.onOtherSettingsCmdSettled(sc, meta, dirty)...)
		}
	}
}

func (c *Core) processSyncStep(res sync.StepResult, mediaEvent bool) ([]*corev1.Effect, sync.DirtyFlags) {
	c.m.decodeScopeIfReady()

	var effects []*corev1.Effect
	var dirty sync.DirtyFlags
	if len(res.DeliveredTermHistoryPages) > 0 && c.m.termHistories != nil {
		c.runSyncStep(&effects, &dirty, func(thCtx *sync.StepContext) {
			for _, item := range res.DeliveredTermHistoryPages {
				if item.TerminalID == "" || item.Page == nil {
					continue
				}
				if h := c.m.termHistories[item.TerminalID]; h != nil {
					tr := h.ReceivePage(item.Page)
					effects = append(effects, c.applyTermHistoryTransition(thCtx, item.TerminalID, h, tr)...)
				}
			}
		})
	}
	for _, eff := range res.Effects {
		if req := eff.GetStorage().GetUsageCacheRequest(); req != nil && req.DeleteCache && req.MachineId != "" {
			c.forgetUsageMachine(req.MachineId)
		}
		if eff.GetStorage().GetSyncPushSubscription() != nil && c.m.settings != nil && c.m.settings.PushRetryScheduled {
			c.runSyncStep(&effects, &dirty, func(prCtx *sync.StepContext) {
				c.clearPushRetry(prCtx, c.m.settings)
			})
		}
	}
	if res.Dirty.Home && c.m.sessions != nil && len(c.m.sessions.opened) > 0 {
		openedSids := make([]string, 0, len(c.m.sessions.opened))
		for sid := range c.m.sessions.opened {
			openedSids = append(openedSids, sid)
		}
		slices.Sort(openedSids)
		for _, sid := range openedSids {
			if sess := c.m.sync.SessionEntry(sid); sess != nil && sess.MachineID != "" {
				c.maybeHydrateUsageCache(sess.MachineID, &effects)
			}
		}
	}
	for _, hr := range res.HealthzProbeResults {
		effects = append(effects, c.onConnCheckHealthzResult(hr, &dirty)...)
	}
	c.applySyncQualityRecords(res.QualityRecords, &effects)
	if len(res.ExitPushUnregisterDone) > 0 {
		c.runSyncStep(&effects, &dirty, func(exCtx *sync.StepContext) {
			for _, opID := range res.ExitPushUnregisterDone {
				c.handleExitPushRpcDone(exCtx, opID)
			}
		})
	}
	c.drainSettledCommands(res.Settled, &effects, &dirty)

	if res.Dirty.NewSession || dirty.NewSession || (c.m.activeNewSessionPagingKey != "" && res.Dirty.Home) {
		newSessionKeys := make([]string, 0, len(c.m.state.NewSessions))
		for key := range c.m.state.NewSessions {
			newSessionKeys = append(newSessionKeys, key)
		}
		slices.Sort(newSessionKeys)
		c.runSyncStep(&effects, &dirty, func(extraCtx *sync.StepContext) {
			for _, key := range newSessionKeys {
				d := c.m.state.NewSessions[key]
				if d == nil {
					continue
				}
				if !(res.Dirty.NewSession || dirty.NewSession) && key != c.m.activeNewSessionPagingKey {
					continue
				}
				psr := c.m.resolveDraftConfig(key, d)
				c.m.syncDraftAutoSupport(key, psr)
				if d.Config.MachineID != "" {
					c.m.maybeFetchMachineConfig(extraCtx, d.Config.MachineID, d.Config.Agent)
				}
				if key == c.m.activeNewSessionPagingKey {
					c.maybeAutoPageNewSession(extraCtx, key, psr)
				}
			}
		})
	}

	if res.Dirty.Home || res.Dirty.SyncState {
		c.reconcileWatchedMachinePolls(&effects)
		if !(res.Dirty.NewSession || dirty.NewSession) {
			newSessionKeys := make([]string, 0, len(c.m.state.NewSessions))
			for key := range c.m.state.NewSessions {
				newSessionKeys = append(newSessionKeys, key)
			}
			slices.Sort(newSessionKeys)
			c.runSyncStep(&effects, &dirty, func(extraCtx *sync.StepContext) {
				for _, key := range newSessionKeys {
					d := c.m.state.NewSessions[key]
					if d == nil || !d.ConfigInitialized || d.Busy || d.Frozen || d.Config.MachineID == "" {
						continue
					}
					if mac := c.m.findMachine(d.Config.MachineID); mac != nil && lists.IsAgentDisabled(mac.Meta, d.Config.Agent) {
						psr := c.m.resolveDraftConfig(key, d)
						c.m.syncDraftAutoSupport(key, psr)
						c.m.maybeFetchMachineConfig(extraCtx, d.Config.MachineID, d.Config.Agent)
						dirty.Add(false, false, true)
					}
				}
			})
		}
	}

	c.readForWaitingPages(&effects, &dirty)
	c.reconcileDirPickers(&effects, &dirty)
	c.processSchedulesSyncStep(res, &effects, &dirty)
	c.reconcilePendingNotifTap(&effects, &dirty)
	worldChanged := res.Dirty.Connection || res.Dirty.Machines || res.Dirty.Sessions ||
		res.Dirty.SessionData || res.Dirty.Security || res.Dirty.Home ||
		dirty.Connection || dirty.Machines || dirty.Sessions ||
		dirty.SessionData || dirty.Security || dirty.Home
	if c.m.sharedFiles.needsReconcile() && (worldChanged || mediaEvent) {
		c.reconcileSharedFileDownloads(&effects, &dirty)
	}
	if c.m.attachments.hasReconcileWork() &&
		(worldChanged || res.Dirty.NewSession || dirty.NewSession || mediaEvent ||
			c.m.attachments.dirtyDraftScreen || (c.m.sessions != nil && c.m.sessions.pendingDirty)) {
		c.reconcileAttachments(&effects, &dirty)
	}
	c.reconcileDirectSheets(res.Effects, res.Dirty.Direct || dirty.Direct, &effects, &dirty)
	if res.Dirty.Home || res.Dirty.SessionData || res.Dirty.Sessions || res.Dirty.Calendar ||
		dirty.Home || dirty.SessionData || dirty.Sessions || dirty.Calendar ||
		(c.m.sessions != nil && c.m.sessions.deadlineWatchDirty) {
		sessionDirty := res.Dirty.SessionData || res.Dirty.Sessions || dirty.SessionData || dirty.Sessions
		c.reconcileSessionAndHomeTransient(sessionDirty, &effects, &dirty)
	}
	c.gcSessionUIs()

	return effects, dirty
}

func (c *Core) maybeAutoPageNewSession(ctx *sync.StepContext, key string, psr lists.ProjectStartResult) {
	if key == "" {
		return
	}
	c.m.activeNewSessionPagingKey = key
	if !psr.Settled && c.m.state.World.HasMoreSessions {
		c.m.sync.RequestMoreSessions(ctx)
	}
}

func (c *Core) dispatchUI(ctx *sync.StepContext, ev *corev1.Event) []*corev1.Effect {
	switch d := ev.GetDomain().(type) {
	case *corev1.Event_Lifecycle:
		return c.dispatchLifecycleUI(ctx, d.Lifecycle)
	case *corev1.Event_Navigation:
		return c.dispatchNavigationUI(ctx, d.Navigation)
	case *corev1.Event_Session:
		return c.dispatchSessionUI(ctx, d.Session)
	case *corev1.Event_Media:
		return c.dispatchMediaUI(ctx, d.Media)
	case *corev1.Event_Schedules:
		effs, _ := c.dispatchSchedulesUI(ctx, d.Schedules)
		return effs
	case *corev1.Event_Settings:
		return c.dispatchSettingsDomainUI(ctx, d.Settings)
	case *corev1.Event_Transport:
		return c.dispatchTransportUI(ctx, d.Transport)
	case *corev1.Event_Security:
		effs, _ := c.dispatchSecurityUI(ctx, d.Security)
		return effs
	default:
		return nil
	}
}

func (c *Core) dispatchLifecycleUI(ctx *sync.StepContext, ev *corev1.LifecycleEvent) []*corev1.Effect {
	if ev == nil {
		return nil
	}
	st := c.m.state
	switch k := ev.GetEvent().(type) {
	case *corev1.LifecycleEvent_LocaleChanged:
		if k.LocaleChanged == nil {
			return nil
		}
		prev := usage.NormalizeUILocale(st.UILocale)
		next := usage.NormalizeUILocale(k.LocaleChanged.UiLocale)
		st.UILocale = next
		if next == prev {
			return nil
		}
		c.m.stateDirty |= domLocale
		if c.m.sec != nil {
			c.m.sec.dirty.markAll()
		}
		return nil

	case *corev1.LifecycleEvent_ResolveNotificationTap:
		return c.handleResolveNotificationTap(ctx, k.ResolveNotificationTap)

	case *corev1.LifecycleEvent_TimerFired:
		if k.TimerFired != nil &&
			k.TimerFired.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT &&
			k.TimerFired.Key == exitPushUnregisterTimerKey {
			if c.m.sync.ConsumeAppTimer(k.TimerFired) {
				return c.handleExitPushUnregisterTimeout(ctx)
			}
			return nil
		}
		if k.TimerFired != nil &&
			k.TimerFired.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT &&
			k.TimerFired.Key == connDisconnectTickKey {
			if c.m.sync.ConsumeAppTimer(k.TimerFired) {
				c.m.connTickDirty = true
			}
			return nil
		}
		if k.TimerFired != nil &&
			k.TimerFired.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT &&
			k.TimerFired.Key == connCheckElapsedTickKey {
			if c.m.sync.ConsumeAppTimer(k.TimerFired) {
				c.m.settingsDirty.Settings = true
			}
			return nil
		}
		if k.TimerFired != nil &&
			k.TimerFired.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT &&
			k.TimerFired.Key == usageSkeletonTimerKey {
			if c.m.sync.ConsumeAppTimer(k.TimerFired) {
				c.m.usageSkeletonVisible = true
				c.m.usageDirty = true
			}
			return nil
		}
		if k.TimerFired != nil && k.TimerFired.Kind == corev1.TimerKind_TIMER_KIND_PUSH_RETRY {
			if c.m.sync.ConsumeAppTimer(k.TimerFired) {
				return c.handlePushRetryTimer(ctx)
			}
			return nil
		}
		return c.handleSessionTimerFired(ctx, c.m.ensureSessionStore(), k.TimerFired)
	}
	return nil
}

func (c *Core) dispatchMediaUI(ctx *sync.StepContext, ev *corev1.MediaEvent) []*corev1.Effect {
	if ev == nil {
		return nil
	}
	if eff, ok := c.dispatchAttachmentEvent(ctx, ev); ok {
		return eff
	}
	return c.dispatchSharedFileEvent(ctx, ev)
}

func (c *Core) dispatchSettingsDomainUI(ctx *sync.StepContext, ev *corev1.SettingsEvent) []*corev1.Effect {
	if ev == nil {
		return nil
	}
	if eff, ok := c.dispatchSettingsUI(ctx, ev); ok {
		return eff
	}
	return c.dispatchUsageUI(ctx, ev)
}

func (c *Core) dispatchTransportUI(ctx *sync.StepContext, ev *corev1.TransportEvent) []*corev1.Effect {
	if th := ev.GetTerminalHistory(); th != nil {
		return c.handleTerminalHistoryEvent(ctx, th)
	}
	if ts := ev.GetTerminalStream(); ts != nil {
		return c.handleTerminalStreamUI(ctx, ts)
	}
	if dw := ev.GetDirectDiagnosticsWatch(); dw != nil && dw.MachineId != "" && (dw.Open || (c.m.settings != nil && c.m.settings.Machines[dw.MachineId] != nil)) {
		me := c.m.ensureSettings().EnsureMachine(dw.MachineId)
		if me.DirectOpen = dw.Open; dw.Open {
			c.m.sync.RefreshDirectDiagnostics(ctx, dw.MachineId)
		} else {
			me.DirectPrefErr = nil
		}
		c.reconcileOneDirectSheet(ctx, dw.MachineId, me)
		c.m.stateDirty |= domDirectSheet
	}
	return nil
}

func (c *Core) dispatchNavigationUI(ctx *sync.StepContext, ev *corev1.NavigationEvent) []*corev1.Effect {
	if ev == nil {
		return nil
	}
	var effects []*corev1.Effect
	st := c.m.state

	switch k := ev.GetEvent().(type) {
	case *corev1.NavigationEvent_HomeSetScope:
		if k.HomeSetScope == nil {
			return nil
		}
		projects := lists.BuildProjects(&st.World, "", nil, "", nil, nil)
		target := lists.ResolveScope(&lists.Scope{
			AllProjects: k.HomeSetScope.ScopeKey == "",
			Key:         k.HomeSetScope.ScopeKey,
		}, projects.Listed)
		st.Scope = &target
		st.RememberedScope = &target
		// A new scope starts from the first page of ended sessions.
		c.m.homeEndedLimit = 0
		c.clearProjectSearch(ctx)
		tok := lists.EncodeScope(target, c.m.sync.ScopeHMACKey())
		if tok != "" {
			st.RememberedScopeToken = tok
			effects = append(effects, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_SaveHomeScope{
				SaveHomeScope: &corev1.SaveHomeScopeEffect{
					ScopeKey:   target.Key,
					ScopeToken: tok,
				},
			}}),
			)
		}
		ctx.Dirty.Add(true, false, false)

	case *corev1.NavigationEvent_HomeSetFilter:
		if k.HomeSetFilter == nil {
			return nil
		}
		st.HomeFilterQuery = k.HomeSetFilter.Query
		if st.HomeFilterQuery != "" {
			c.m.sync.RequestAllSessions(ctx)
		} else {
			c.m.sync.ClearWantAllSessions()
		}
		ctx.Dirty.Add(true, false, false)

	case *corev1.NavigationEvent_HomeLoadMoreEnded:
		if st.World.LoadingMoreSessions {
			return nil
		}
		scopeKey := ""
		if st.Scope != nil && !st.Scope.AllProjects {
			scopeKey = st.Scope.Key
		}
		c.m.homeEndedLimit = c.bumpEndedLimit(ctx, c.m.homeEndedLimit, scopeKey)
		ctx.Dirty.Add(true, false, false)

	case *corev1.NavigationEvent_HomeRetryLoad:
		if k.HomeRetryLoad.GetDismissChangedElsewhere() {
			c.m.sync.DismissProjectChangedElsewhere(ctx)
		} else if k.HomeRetryLoad.GetRetrySave() {
			if c.m.sync.RetryPrefs(ctx, k.HomeRetryLoad.GetProjectKey(), true) {
				ctx.Dirty.Add(true, true, false)
			}
		} else {
			c.m.sync.RequestMoreSessions(ctx)
			c.m.sync.RetryPrefs(ctx, "", false)
			c.m.sync.RetrySecuritySyncIfStale(ctx)
		}

	case *corev1.NavigationEvent_HomeSelectSession:
		if k.HomeSelectSession != nil {
			st.HomeSelectedSessionID = k.HomeSelectSession.SessionId
			ctx.Dirty.Add(true, true, false)
		}

	case *corev1.NavigationEvent_ProjectSetSearch:
		if k.ProjectSetSearch != nil && st.ProjectSearch != k.ProjectSetSearch.Query {
			st.ProjectSearch = k.ProjectSetSearch.Query
			c.m.stateDirty |= domProjectSearch
		}

	case *corev1.NavigationEvent_ProjectTogglePin:
		if k.ProjectTogglePin != nil && k.ProjectTogglePin.ProjectKey != "" {
			key := k.ProjectTogglePin.ProjectKey
			kind := lists.PrefsOpPin
			if lists.IsPinned(st.World.Prefs, key) {
				kind = lists.PrefsOpUnpin
			}
			c.m.sync.EnqueuePrefsOp(ctx, &lists.FullPrefsOp{Kind: kind, Path: key}, false, "")
			ctx.Dirty.Add(true, true, false)
		}

	case *corev1.NavigationEvent_ProjectToggleHide:
		if k.ProjectToggleHide != nil && k.ProjectToggleHide.ProjectKey != "" {
			key := k.ProjectToggleHide.ProjectKey
			kind := lists.PrefsOpHide
			if lists.IsHidden(st.World.Prefs, key) {
				kind = lists.PrefsOpUnhide
			}
			c.m.sync.EnqueuePrefsOp(ctx, &lists.FullPrefsOp{Kind: kind, Path: key}, false, "")
			ctx.Dirty.Add(true, true, false)
		}

	case *corev1.NavigationEvent_ProjectAdd:
		if k.ProjectAdd != nil && k.ProjectAdd.Path != "" {
			var machID string
			var forNewTask bool
			if pickerKey := k.ProjectAdd.PickerKey; pickerKey != "" && st.DirPickers != nil {
				if dp := st.DirPickers[pickerKey]; dp != nil {
					machID = dp.MachineID
					forNewTask = dp.ForNewTask
					dp.Open = false
					dp.ForNewTask = false
					dp.Loading = false
					dp.Error = ""
					dp.ErrorText = nil
					dp.ActiveRequestID = ""
				}
			}
			if lists.IsHidden(st.World.Prefs, k.ProjectAdd.Path) {
				c.m.sync.EnqueuePrefsOp(ctx, &lists.FullPrefsOp{Kind: lists.PrefsOpUnhide, Path: k.ProjectAdd.Path}, false, "")
			}
			c.clearProjectSearch(ctx)
			if op := lists.PlanAddProject(&st.World, machID, k.ProjectAdd.Path); op != nil && op.Kind != lists.PrefsOpUnhide {
				c.m.sync.EnqueuePrefsOp(ctx, op, false, "")
			}
			if forNewTask {
				d := c.m.ensureDraft(k.ProjectAdd.Path)
				d.MachineChosen = machID != ""
				d.ConfigChosen = false
				d.ModelChosen = false
				d.ResetOnNextOpen = false
				d.DiskFull = false
				d.AgentOverride = v1.Agent_AGENT_UNSPECIFIED
				res := lists.ResolveProjectStart(&st.World, k.ProjectAdd.Path, machID, 0, nil, false)
				if res.Found {
					d.Config = res.Config
					d.Config.Agent = lists.EffectiveAgent(d.Config.Agent)
					d.ConfigInitialized = true
				} else {
					d.Config = lists.StartConfig{
						MachineID: machID,
						Cwd:       k.ProjectAdd.Path,
						Agent:     lists.EffectiveAgent(0),
					}
					d.ConfigInitialized = machID != ""
				}
				c.m.syncDraftAutoSupport(k.ProjectAdd.Path, res)
				if d.Config.MachineID != "" {
					c.m.maybeFetchMachineConfig(ctx, d.Config.MachineID, d.Config.Agent)
				}
				effects = append(effects, lifecycleEff(&corev1.LifecycleEffect{Effect: &corev1.LifecycleEffect_Navigate{
					Navigate: &corev1.NavigateEffect{
						Route:      corev1.NavigateRoute_NAVIGATE_ROUTE_PROJECT,
						ProjectKey: k.ProjectAdd.Path,
						MachineId:  machID,
					},
				}}),
				)
			}
			ctx.Dirty.Add(true, true, true)
		}

	case *corev1.NavigationEvent_ProjectOpenDirPicker:
		if a := k.ProjectOpenDirPicker; a != nil && a.PickerKey != "" {
			dp := st.EnsureDirPicker(a.PickerKey)
			dp.Open, dp.ForNewTask, dp.MachineID, dp.CurrentPath = true, a.ForNewTask, a.MachineId, a.Path
			dp.ParentPath, dp.Dirs, dp.Error, dp.ErrorText = dirParentPath(a.Path), nil, "", nil
			dp.Loading, dp.ActiveRequestID = false, ""
			if a.MachineId != "" {
				dp.Loading = true
				c.submitListDirs(ctx, a.PickerKey, a.MachineId, a.Path)
			}
			ctx.Dirty.Add(false, true, false)
		}

	case *corev1.NavigationEvent_ProjectDirNavigate:
		if a := k.ProjectDirNavigate; a != nil && a.PickerKey != "" {
			dp := st.EnsureDirPicker(a.PickerKey)
			machID := a.MachineId
			if machID == "" {
				machID = dp.MachineID
			}
			if machID != dp.MachineID {
				dp.Dirs = nil
			}
			if machID != dp.MachineID || a.Path != dp.CurrentPath {
				dp.ParentPath = dirParentPath(a.Path)
			}
			dp.MachineID, dp.CurrentPath, dp.Error, dp.ErrorText, dp.Loading = machID, a.Path, "", nil, true
			c.submitListDirs(ctx, a.PickerKey, machID, a.Path)
			ctx.Dirty.Add(false, true, false)
		}

	case *corev1.NavigationEvent_ProjectCloseDirPicker:
		if k.ProjectCloseDirPicker != nil && k.ProjectCloseDirPicker.PickerKey != "" {
			if st.DirPickers != nil {
				delete(st.DirPickers, k.ProjectCloseDirPicker.PickerKey)
			}
			ctx.Dirty.Add(false, true, false)
		}

	case *corev1.NavigationEvent_NewSessionOpen:
		if k.NewSessionOpen != nil {
			c.clearProjectSearch(ctx)
			if k.NewSessionOpen.ProjectKey != "" {
				st.StandaloneProjectKey = k.NewSessionOpen.ProjectKey
			}
			key := c.m.activeNewSessionKey(k.NewSessionOpen.ProjectKey)
			if key != "" {
				d := c.m.ensureDraft(key)
				if d.ResetOnNextOpen && !d.Busy && !d.Frozen && d.Prompt == "" && d.AttachmentCount == 0 {
					d.ConfigChosen = false
					d.ModelChosen = false
					d.MachineChosen = false
					d.AgentOverride = v1.Agent_AGENT_UNSPECIFIED
					d.DisabledFromAgent = v1.Agent_AGENT_UNSPECIFIED
					d.ConfigInitialized = false
					d.ResetOnNextOpen = false
					d.DiskFull = false
					d.Swarm = false
				}
				psr := c.m.resolveDraftConfig(key, d)
				c.m.syncDraftAutoSupport(key, psr)
				if d.Config.MachineID != "" {
					c.m.maybeFetchMachineConfig(ctx, d.Config.MachineID, d.Config.Agent)
				}
				c.maybeAutoPageNewSession(ctx, key, psr)
			}
			ctx.Dirty.Add(false, false, true)
		}

	case *corev1.NavigationEvent_NewSessionClose:
		c.clearProjectSearch(ctx)
		if k.NewSessionClose != nil && k.NewSessionClose.ProjectKey != "" &&
			k.NewSessionClose.ProjectKey == c.m.activeNewSessionPagingKey {
			c.m.activeNewSessionPagingKey = ""
		}

	case *corev1.NavigationEvent_NewSessionSelectProject:
		if k.NewSessionSelectProject != nil && k.NewSessionSelectProject.ProjectKey != "" {
			c.clearProjectSearch(ctx)
			st.StandaloneProjectKey = k.NewSessionSelectProject.ProjectKey
			d := c.m.ensureDraft(st.StandaloneProjectKey)
			psr := c.m.resolveDraftConfig(st.StandaloneProjectKey, d)
			c.m.syncDraftAutoSupport(st.StandaloneProjectKey, psr)
			if d.Config.MachineID != "" {
				c.m.maybeFetchMachineConfig(ctx, d.Config.MachineID, d.Config.Agent)
			}
			c.maybeAutoPageNewSession(ctx, st.StandaloneProjectKey, psr)
			ctx.Dirty.Add(false, false, true)
		}

	case *corev1.NavigationEvent_NewSessionSelectMachine:
		if k.NewSessionSelectMachine != nil {
			key := c.m.activeNewSessionKey("")
			if d := c.m.ensureDraft(key); d != nil {
				mac := c.m.findMachine(k.NewSessionSelectMachine.MachineId)
				var agents []v1.Agent
				if mac != nil {
					agents = lists.MachineAgents(mac.Meta)
				}
				d.Config = lists.SwitchMachine(d.Config, k.NewSessionSelectMachine.MachineId, agents)
				d.Config.Agent = lists.EffectiveAgent(d.Config.Agent)
				d.ConfigInitialized = true
				d.ConfigChosen = true
				d.ModelChosen = false
				d.MachineChosen = true
				d.ResetOnNextOpen = false
				d.DiskFull = false
				d.DisabledFromAgent = v1.Agent_AGENT_UNSPECIFIED
				d.AgentOverride = d.Config.Agent
				if lists.EffectiveAgent(d.Config.Agent) != v1.Agent_AGENT_ANTIGRAVITY || !screens.MachineSupportsAgySwarm(c.m.findMachine(d.Config.MachineID)) {
					d.Swarm = false
				}
				c.m.maybeFetchMachineConfig(ctx, d.Config.MachineID, d.Config.Agent)
				op := buildFullSettingsOp(d.Config, true)
				c.m.sync.EnqueuePrefsOp(ctx, op, true, key)
				if c.m.attachments != nil {
					if ad := c.m.attachments.drafts["new:"+key]; ad != nil {
						if c.retargetDraftLocked(ctx, ad, d.Config.MachineID, &effects) {
							c.pumpAttachmentQueues(ctx, &effects)
						}
					}
				}
				ctx.Dirty.Add(false, false, true)
			}
		}

	case *corev1.NavigationEvent_NewSessionSelectAgent:
		if k.NewSessionSelectAgent != nil {
			key := c.m.activeNewSessionKey("")
			if d := c.m.ensureDraft(key); d != nil {
				d.AgentOverride = lists.EffectiveAgent(k.NewSessionSelectAgent.Agent)
				psr := lists.ResolveProjectStart(&st.World, key, d.Config.MachineID, d.AgentOverride, nil, false)
				d.Config = lists.SwitchAgent(psr.Config, &d.Config, d.AgentOverride)
				d.Config.Agent = lists.EffectiveAgent(d.Config.Agent)
				d.ConfigInitialized = true
				d.ConfigChosen = true
				d.ModelChosen = false
				d.ResetOnNextOpen = false
				d.DisabledFromAgent = v1.Agent_AGENT_UNSPECIFIED
				if lists.EffectiveAgent(d.Config.Agent) != v1.Agent_AGENT_ANTIGRAVITY || !screens.MachineSupportsAgySwarm(c.m.findMachine(d.Config.MachineID)) {
					d.Swarm = false
				}
				c.m.maybeFetchMachineConfig(ctx, d.Config.MachineID, d.Config.Agent)
				op := buildFullSettingsOp(d.Config, false)
				c.m.sync.EnqueuePrefsOp(ctx, op, true, key)
				c.maybeAutoPageNewSession(ctx, key, psr)
				ctx.Dirty.Add(false, false, true)
			}
		}

	case *corev1.NavigationEvent_NewSessionSelectModel:
		if k.NewSessionSelectModel != nil {
			key := c.m.activeNewSessionKey("")
			if d := c.m.ensureDraft(key); d != nil {
				act := k.NewSessionSelectModel
				d.Config.Agent = lists.EffectiveAgent(d.Config.Agent)
				orchModel, machineDefOrch := c.m.orchestratorModelFor(d.Config.MachineID, d.Config.Agent)
				applyStartConfigModelPatch(
					&d.Config,
					orchModel,
					machineDefOrch,
					act.Model,
					act.Effort,
					act.OrchestratorPlannerModel,
					act.OrchestratorPlannerEffort,
					act.OrchestratorExecutorModel,
					act.OrchestratorExecutorEffort,
				)
				if act.Model != nil && act.StandardContext == nil && c.m.standardContextFixed(d.Config) {
					d.Config.StandardContext = false
				}
				if act.StandardContext != nil {
					d.Config.StandardContext = !c.m.standardContextFixed(d.Config) && *act.StandardContext
				}
				if act.Mode != nil {
					d.Config.Mode = *act.Mode
				}
				if act.Model != nil || act.Effort != nil ||
					act.OrchestratorPlannerModel != nil || act.OrchestratorPlannerEffort != nil ||
					act.OrchestratorExecutorModel != nil || act.OrchestratorExecutorEffort != nil {
					d.ModelChosen = true
				}
				d.ConfigInitialized = true
				d.ConfigChosen = true
				d.ResetOnNextOpen = false
				op := buildFullSettingsOp(d.Config, false)
				c.m.sync.EnqueuePrefsOp(ctx, op, true, key)
				ctx.Dirty.Add(false, false, true)
			}
		}

	case *corev1.NavigationEvent_NewSessionRetryModels:
		key := ""
		if k.NewSessionRetryModels != nil {
			key = k.NewSessionRetryModels.ProjectKey
		}
		key = c.m.activeNewSessionKey(key)
		if d := c.m.ensureDraft(key); d != nil && d.Config.MachineID != "" {
			delete(st.MachineModels, screens.MachineAgentKey{
				MachineID: d.Config.MachineID,
				Agent:     lists.EffectiveAgent(d.Config.Agent),
			})
			delete(st.MachineSettings, d.Config.MachineID)
			c.m.stateDirty |= domMachineModels | domMachineSettings
			c.m.maybeFetchMachineConfig(ctx, d.Config.MachineID, d.Config.Agent)
		}

	case *corev1.NavigationEvent_NewSessionRetrySaveConfig:
		key := ""
		if k.NewSessionRetrySaveConfig != nil {
			key = k.NewSessionRetrySaveConfig.ProjectKey
		}
		key = c.m.activeNewSessionKey(key)
		if d := c.m.ensureDraft(key); d != nil && d.Config.Cwd != "" {
			op := buildFullSettingsOp(d.Config, false)
			c.m.sync.EnqueuePrefsOp(ctx, op, true, key)
			ctx.Dirty.Add(false, false, true)
		}

	case *corev1.NavigationEvent_NewSessionSubmit:
		if k.NewSessionSubmit != nil {
			key := c.m.activeNewSessionKey(k.NewSessionSubmit.ProjectKey)
			if d := c.m.ensureDraft(key); d != nil {
				if d.Busy {
					break
				}
				d.AutoModeSupported = k.NewSessionSubmit.AutoModeSupported
				if !d.ConfigInitialized {
					c.m.resolveDraftConfig(key, d)
				}
				cfg := screens.NewSessionSubmitConfig(d, key)
				var draftView *corev1.AttachmentDraftView
				if st.DraftViewFn != nil && key != "" {
					draftView = st.DraftViewFn(&corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION, Id: key})
				}
				curSig := screens.BuildNewSessionStartSig(d.Prompt, cfg, draftView)
				if d.Frozen && d.SubmittedSig != "" && curSig != d.SubmittedSig {
					c.abandonNewSessionStart(ctx, key)
				}
				replayingFrozen := d.Frozen && c.m.sync.HasFrozenAttempt("create_session:"+key)
				var imgIDs, fileIDs []string
				if !replayingFrozen {
					var blocked bool
					imgIDs, fileIDs, blocked = c.prepareNewSessionAttachments(ctx, key, cfg.MachineID, "", &effects)
					if blocked {
						ctx.Dirty.Add(false, false, true)
						break
					}
				}
				promptToSend := d.Prompt
				if cfg.Swarm && lists.EffectiveAgent(cfg.Agent) == v1.Agent_AGENT_ANTIGRAVITY && screens.MachineSupportsAgySwarm(c.m.findMachine(cfg.MachineID)) {
					promptToSend = screens.FormatSwarmPrompt(promptToSend)
				}
				cmd := &v1.Command{
					Kind: &v1.Command_CreateSession{
						CreateSession: &v1.CreateSessionRequest{
							Cwd:             cfg.Cwd,
							Prompt:          promptToSend,
							Model:           cfg.Model,
							Effort:          cfg.Effort,
							Mode:            cfg.Mode,
							Agent:           lists.EffectiveAgent(cfg.Agent),
							ImageIds:        imgIDs,
							FileIds:         fileIDs,
							StandardContext: cfg.StandardContext,
							Orchestrator:    c.m.effectiveWireOrchestrator(cfg),
						},
					},
				}
				reqID, dispatched := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
					SlotKey:   "create_session:" + key,
					MachineID: cfg.MachineID,
					Command:   cmd,
				})
				if reqID != "" {
					c.m.pendingCmdMeta[reqID] = cmdMeta{
						kind:       cmdKindCreateSession,
						machineID:  cfg.MachineID,
						projectKey: key,
					}
					d.ActiveStartRequestID = reqID
				}
				if dispatched {
					if c.m.attachments != nil {
						if stStart := c.m.attachments.newSessionStarts[key]; stStart != nil {
							stStart.requestID = reqID
						}
					}
					d.Busy = true
					d.DiskFull = false
					d.StartError = ""
					d.StartErrorText = nil
					d.SubmittedSig = curSig
				} else if !replayingFrozen {
					c.releaseNewSessionStartProtection(key)
				}
				if !replayingFrozen {
					c.noteCreateSessionSubmitted(key, cmd.GetCreateSession())
				}
				ctx.Dirty.Add(true, true, true)
			}
		}

	case *corev1.NavigationEvent_NewSessionAbandonStart:
		key := ""
		if k.NewSessionAbandonStart != nil {
			key = k.NewSessionAbandonStart.ProjectKey
		}
		c.abandonNewSessionStart(ctx, c.m.activeNewSessionKey(key))

	case *corev1.NavigationEvent_NewSessionSetSwarm:
		if k.NewSessionSetSwarm != nil {
			key := c.m.activeNewSessionKey(k.NewSessionSetSwarm.ProjectKey)
			if d := c.m.ensureDraft(key); d != nil {
				if !d.ConfigInitialized {
					c.m.resolveDraftConfig(key, d)
				}
				supported := lists.EffectiveAgent(d.Config.Agent) == v1.Agent_AGENT_ANTIGRAVITY && screens.MachineSupportsAgySwarm(c.m.findMachine(d.Config.MachineID))
				next := k.NewSessionSetSwarm.Enabled && supported
				if d.Swarm != next {
					d.Swarm = next
					ctx.Dirty.Add(false, false, true)
				}
			}
		}

	}

	return effects
}

func (c *Core) abandonNewSessionStart(ctx *sync.StepContext, key string) {
	c.m.sync.AbandonAttempt(ctx, "create_session:"+key)
	c.releaseNewSessionStartProtection(key)
	if d := c.m.state.NewSessions[key]; d != nil {
		if d.ActiveStartRequestID != "" {
			delete(c.m.pendingCmdMeta, d.ActiveStartRequestID)
		}
		d.Busy = false
		d.Frozen = false
		d.Expired = false
		d.UnknownStart = false
		d.DiskFull = false
		d.StartError = ""
		d.StartErrorText = nil
		d.ActiveStartRequestID = ""
		d.SubmittedSig = ""
	}
	ctx.Dirty.Add(false, false, true)
}

func (c *Core) clearProjectSearch(ctx *sync.StepContext) {
	if c.m.state.ProjectSearch != "" {
		c.m.state.ProjectSearch = ""
		c.m.stateDirty |= domProjectSearch
	}
}

// reconcileDirPickers starts a folder picker that names no computer on the first one online: at once when there is one,
// otherwise as soon as one comes online.
func (c *Core) reconcileDirPickers(effects *[]*corev1.Effect, dirty *sync.DirtyFlags) {
	if !c.m.sync.IsConnected() {
		return
	}
	for _, key := range slices.Sorted(maps.Keys(c.m.state.DirPickers)) {
		dp := c.m.state.DirPickers[key]
		if !dp.Open || dp.MachineID != "" {
			continue
		}
		machineID := ""
		for _, m := range c.m.state.World.Machines {
			if m != nil && lists.MachineReachable(m) && (machineID == "" || m.ID < machineID) {
				machineID = m.ID
			}
		}
		if machineID == "" {
			return
		}
		dp.MachineID, dp.Loading = machineID, true
		c.runSyncStep(effects, dirty, func(ctx *sync.StepContext) {
			c.submitListDirs(ctx, key, machineID, dp.CurrentPath)
		})
		dirty.Add(false, true, false)
	}
}

func (c *Core) submitListDirs(ctx *sync.StepContext, pickerKey, machineID, dirPath string) {
	if pickerKey == "" {
		return
	}
	reqID, ok := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
		MachineID: machineID,
		Command: &v1.Command{
			Kind: &v1.Command_ListDirectories{
				ListDirectories: &v1.ListDirectoriesRequest{Path: dirPath},
			},
		},
	})
	if reqID != "" {
		c.m.pendingCmdMeta[reqID] = cmdMeta{
			kind:      cmdKindListDirs,
			machineID: machineID,
			pickerKey: pickerKey,
		}
	}
	dp := c.m.state.EnsureDirPicker(pickerKey)
	if ok {
		dp.ActiveRequestID = reqID
	} else {
		dp.Loading = false
		dp.ActiveRequestID = ""
	}
}

func (c *Core) bumpEndedLimit(ctx *sync.StepContext, cur int, scopeKey string) int {
	cur = max(cur, lists.EndedPage)
	held := 0
	for _, s := range c.m.state.World.Sessions {
		if s != nil && (s.Info == nil || !s.Info.TaskOwned) && lists.Exited(s) && (scopeKey == "" || lists.ProjectKey(s) == scopeKey) {
			held++
		}
	}
	next := cur
	if held >= cur || !c.m.state.World.HasMoreSessions {
		next = cur + lists.EndedPage
	}
	if held < next {
		c.m.sync.RequestMoreSessions(ctx)
	}
	return next
}

func dirParentPath(p string) string {
	t := strings.TrimRight(p, "/\\")
	i := strings.LastIndexAny(t, "/\\")
	if i < 0 || (len(t) == 2 && t[1] == ':') {
		return ""
	}
	if i == 0 || (i == 2 && t[1] == ':') {
		return t[:i+1]
	}
	return t[:i]
}

const (
	connDisconnectTickKey   = "conn:disconnected"
	connDisconnectTickMs    = int64(30_000)
	connCheckElapsedTickKey = "conncheck:elapsed"
	connCheckElapsedTickMs  = int64(1_000)
	usageSkeletonTimerKey   = "usage:skeleton"
	usageSkeletonDelayMs    = int64(200)
)

func (c *Core) reconcileConnDisconnectTick(effects *[]*corev1.Effect) {
	w := c.m.sync.World()
	want := c.m.sync.IsForeground() && !c.m.sync.IsStopped() && w.DisconnectedAtMs > 0 && c.m.sync.SecurityLoaded()
	active := c.m.sync.IsAppTimerActive(corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connDisconnectTickKey)
	if want == active {
		return
	}
	c.runSyncStep(effects, nil, func(ctx *sync.StepContext) {
		if want {
			c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connDisconnectTickKey, connDisconnectTickMs)
		} else {
			c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connDisconnectTickKey)
		}
	})
}

func (c *Core) reconcileConnCheckElapsedTick(effects *[]*corev1.Effect) {
	cc := c.m.connCheck
	want := cc != nil && cc.active && c.m.sync.IsForeground() && !c.m.sync.IsStopped() && c.m.sync.ConnCheckNeedsElapsedTick()
	active := c.m.sync.IsAppTimerActive(corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connCheckElapsedTickKey)
	if want == active {
		return
	}
	c.runSyncStep(effects, nil, func(ctx *sync.StepContext) {
		if want {
			c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connCheckElapsedTickKey, connCheckElapsedTickMs)
		} else {
			c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, connCheckElapsedTickKey)
		}
	})
}

func (c *Core) reconcileUsageSkeletonTimer(effects *[]*corev1.Effect) {
	active := c.m.sync.IsAppTimerActive(corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, usageSkeletonTimerKey)
	if !c.m.usageActive && !c.m.usageSkeletonVisible && !active {
		return
	}
	var want bool
	var key screens.UsageCacheKey
	if c.m.usageActive && c.m.activeUsageMachineID != "" && c.m.sync.IsForeground() && !c.m.sync.IsStopped() {
		req := &corev1.UsageScreenRequest{MachineId: c.m.activeUsageMachineID}
		if ui := c.m.state.UsageUI[c.m.activeUsageMachineID]; ui != nil && ui.ActivePreset != v1.UsageRangePreset_USAGE_RANGE_PRESET_UNSPECIFIED {
			req.Preset = ui.ActivePreset
			if req.Preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM {
				req.CustomStartMs = ui.CustomStartMs
				req.CustomEndMs = ui.CustomEndMs
			}
		}
		key, want = screens.UsageLoadingAndEmpty(c.m.state, req)
	}
	schedule, cancel := false, false
	if !want {
		if c.m.usageSkeletonVisible {
			c.m.usageSkeletonVisible = false
			c.m.usageDirty = true
		}
		c.m.usageSkeletonKey = screens.UsageCacheKey{}
		cancel = active
	} else if key != c.m.usageSkeletonKey {
		c.m.usageSkeletonKey = key
		if c.m.usageSkeletonVisible {
			c.m.usageSkeletonVisible = false
			c.m.usageDirty = true
		}
		schedule = true
	} else if !c.m.usageSkeletonVisible && !active {
		schedule = true
	}
	if !schedule && !cancel {
		return
	}
	c.runSyncStep(effects, nil, func(ctx *sync.StepContext) {
		if schedule {
			c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, usageSkeletonTimerKey, usageSkeletonDelayMs)
		} else {
			c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, usageSkeletonTimerKey)
		}
	})
}
