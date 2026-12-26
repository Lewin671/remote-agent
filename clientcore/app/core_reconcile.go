package app

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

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
