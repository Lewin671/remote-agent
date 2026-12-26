// Package app hosts the shared Core state machine and Dispatch/View entrypoints
// exposed to Web, Android, and iOS shells.
package app

import (
	"errors"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/usage"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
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
	c.m.state.DraftSnapshotFn = func(scope *corev1.DraftScope) *screens.AttachmentDraftSnapshot {
		return c.attachmentDraftSnapshot(scope, false)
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
		return c.handleTimerFired(ctx, k.TimerFired)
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
