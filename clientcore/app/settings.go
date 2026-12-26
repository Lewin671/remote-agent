package app

import (
	"slices"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/machine"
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

const (
	cmdKindGetMachineStatus cmdKind = 100
	cmdKindUpdateSettings   cmdKind = 101

	pushRetryInitialDelayMs int64 = 30_000
	pushRetryMaxDelayMs     int64 = 300_000
	pushRetryTimerKey             = "push_retry"
)

type settingsDirtyFlags struct {
	Settings        bool
	MachineStatus   bool
	MachineSettings bool
	Quota           bool
	Devices         bool
	ClientDetail    bool
}

func (d *settingsDirtyFlags) markAll() {
	d.Settings, d.MachineStatus, d.MachineSettings = true, true, true
	d.Quota, d.Devices, d.ClientDetail = true, true, true
}

func (m *Model) ensureSettings() *screens.SettingsExtra {
	if m.settings == nil {
		m.settings = screens.NewSettingsExtra()
		if m.seedPushApplyOpID > m.settings.NextPushApplyOpID {
			m.settings.NextPushApplyOpID = m.seedPushApplyOpID
		}
		if m.seedDirectPrefOpID > m.settings.NextDirectPrefOpID {
			m.settings.NextDirectPrefOpID = m.seedDirectPrefOpID
		}
	}
	return m.settings
}

func (c *Core) viewSettings(screen *corev1.Screen) (*corev1.ViewModel, bool, error) {
	st := c.m.state
	extra := c.m.settings
	if extra == nil {
		extra = screens.NewSettingsExtra()
	}
	if c.m.connQuality != nil {
		extra.ConnQuality = c.m.connQuality.store
	}

	switch s := screen.Screen.(type) {
	case *corev1.Screen_Settings:
		sv := c.buildSyncState(sync.SyncStateOpts{IncludeDevices: true, IncludeDirectReady: true})
		return &corev1.ViewModel{
			View: &corev1.ViewModel_Settings{
				Settings: screens.BuildSettings(st, sv, extra),
			},
		}, true, nil

	case *corev1.Screen_MachineStatus:
		var id string
		if s.MachineStatus != nil {
			id = s.MachineStatus.MachineId
		}
		var feed *screens.MachinePollFeed
		if extra.PollFeeds != nil {
			feed = extra.PollFeeds[id]
		}
		return &corev1.ViewModel{
			View: &corev1.ViewModel_MachineStatus{
				MachineStatus: screens.BuildMachineStatus(st, feed, id),
			},
		}, true, nil

	case *corev1.Screen_MachineSettings:
		var id string
		if s.MachineSettings != nil {
			id = s.MachineSettings.MachineId
		}
		sv := c.buildSyncState(sync.SyncStateOpts{IncludeDevices: true})
		return &corev1.ViewModel{
			View: &corev1.ViewModel_MachineSettings{
				MachineSettings: screens.BuildMachineSettings(st, sv, extra, id),
			},
		}, true, nil

	case *corev1.Screen_Quota:
		var id string
		var filter v1.Agent
		if s.Quota != nil {
			id = s.Quota.MachineId
			filter = s.Quota.FilterAgent
		}
		sv := c.buildSyncState(sync.SyncStateOpts{})
		return &corev1.ViewModel{
			View: &corev1.ViewModel_Quota{
				Quota: screens.BuildQuota(st, sv, id, filter),
			},
		}, true, nil

	case *corev1.Screen_Devices:
		sv := c.buildSyncState(sync.SyncStateOpts{IncludeDevices: true, IncludeDirectReady: true})
		return &corev1.ViewModel{
			View: &corev1.ViewModel_Devices{
				Devices: screens.BuildDevices(st, sv, extra),
			},
		}, true, nil

	case *corev1.Screen_ClientDetail:
		var id string
		if s.ClientDetail != nil {
			id = s.ClientDetail.DeviceId
		}
		sv := c.buildSyncState(sync.SyncStateOpts{IncludeDevices: true})
		return &corev1.ViewModel{
			View: &corev1.ViewModel_ClientDetail{
				ClientDetail: screens.BuildClientDetail(st, sv, extra, id),
			},
		}, true, nil

	case *corev1.Screen_DirectDiagnostics:
		id := s.DirectDiagnostics.GetMachineId()
		mac := c.m.findMachine(id)
		online := mac != nil && !mac.Archived && lists.MachineReachable(mac) && !lists.WorldUnlinked(&c.m.state.World)
		localNetworkDenied := mac != nil && mac.Meta != nil && mac.Meta.GetDirectLocalNetworkDenied()
		prefEnabled, daemonDisabled, status, rounds, blockedAt, blocked := c.m.sync.DirectMachineReport(id)
		return &corev1.ViewModel{
			View: &corev1.ViewModel_DirectDiagnostics{
				DirectDiagnostics: screens.BuildDirectDiagnosticsView(
					id, status, prefEnabled, daemonDisabled, localNetworkDenied, rounds, blockedAt, blocked,
					c.m.state.Cal.NowMs, c.m.sync.PlatformAgent(), online, extra.Machines[id],
				),
			},
		}, true, nil

	default:
		return nil, false, nil
	}
}

func (c *Core) onGetSettingsSettled(sc sync.SettledCommand, meta cmdMeta) []*corev1.Effect {
	extra := c.m.ensureSettings()
	if sc.Category == outcome.Executed && sc.Result != nil && sc.Result.GetGetSettings() != nil {
		me := extra.EnsureMachine(meta.machineID)
		me.ImageStorage = proto.CloneOf(sc.Result.GetGetSettings().GetImageStorage())
		if me.SaveUnknown {
			me.SaveUnknown = false
			me.SavePending = false
		}
	}
	c.m.settingsDirty.MachineSettings = true
	return nil
}

func applyMachineSettingsIfFresh(se *screens.SettingsCacheEntry, incoming *v1.DaemonSettings) bool {
	if se == nil {
		return false
	}
	if incoming != nil && incoming.Revision > 0 && se.Settings != nil && se.Settings.Revision > 0 && incoming.Revision < se.Settings.Revision {
		return false
	}
	se.Settings = proto.CloneOf(incoming)
	se.Loaded = true
	se.Error = ""
	se.ErrorText = nil
	return true
}

func (c *Core) onOtherSettingsCmdSettled(sc sync.SettledCommand, meta cmdMeta, dirty *sync.DirtyFlags) []*corev1.Effect {
	extra := c.m.ensureSettings()
	var out []*corev1.Effect

	switch meta.kind {
	case cmdKindGetMachineStatus:
		feed := extra.EnsureFeed(meta.machineID)
		if !feed.Busy || (feed.ActiveReqID != "" && sc.RequestID != feed.ActiveReqID) {
			return nil
		}
		feed.Busy = false
		feed.ActiveReqID = ""
		out = append(out, transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_ScheduleMachinePoll{
			ScheduleMachinePoll: &corev1.ScheduleMachinePollEffect{
				MachineId:  meta.machineID,
				Generation: feed.Generation,
				Cancel:     true,
			},
		}}),
		)
		var phaseAdjMs int64
		if sc.Category == outcome.Executed && sc.Result != nil && sc.Result.GetMachineStatus() != nil {
			val := proto.CloneOf(sc.Result.GetMachineStatus())
			if feed.State == corev1.MachinePollState_MACHINE_POLL_STATE_STALE ||
				feed.State == corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE {
				feed.CurveSinceMs = val.ObservedMs
				feed.Playback.Reset()
			}
			feed.Last = val
			feed.SessionOrder = machine.StableUsageOrder(feed.SessionOrder, val.Sessions, false)
			feed.ProcessOrder = machine.StableUsageOrder(feed.ProcessOrder, val.Processes, true)
			feed.Failures = 0
			feed.State = corev1.MachinePollState_MACHINE_POLL_STATE_LIVE
			if c.m.state.Cal.NowMs > 0 {
				feed.ReceivedAtMs = c.m.state.Cal.NowMs
			} else {
				feed.ReceivedAtMs = val.ObservedMs
			}
			if feed.Mode == corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE {
				if c.m.state.Cal.NowMs > 0 {
					feed.Playback.Observe(feed.StartedMs, c.m.state.Cal.NowMs, val)
				}
				phaseAdjMs = machine.PhaseAdjustmentMs(val.ServedMs, machine.LatestSampleTimeMs(val), machine.PollIntervalLiveMs)
			}
		} else {
			if feed.Failures < machine.MaxFailures {
				feed.Failures++
			}
			if feed.Last == nil {
				feed.State = corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE
			} else if feed.Failures >= machine.MaxFailures {
				feed.State = corev1.MachinePollState_MACHINE_POLL_STATE_STALE
			}
		}
		if eff := c.scheduleNextPollIfActive(meta.machineID, feed, phaseAdjMs); eff != nil {
			out = append(out, eff)
		}
		c.m.settingsDirty.MachineStatus = true
		c.m.settingsDirty.MachineSettings = true

	case cmdKindUpdateSettings:
		me := extra.EnsureMachine(meta.machineID)
		if me.ActiveSaveReqID != "" && sc.RequestID != "" && me.ActiveSaveReqID != sc.RequestID {
			return out
		}
		me.SavePending = false
		me.CleaningImages = false
		switch sc.Category {
		case outcome.Executed:
			me.SaveUnknown = false
			me.SaveError = nil
			if sc.Result != nil && sc.Result.GetUpdateSettings() != nil {
				resp := sc.Result.GetUpdateSettings()
				se := c.m.state.MachineSettings[meta.machineID]
				if se == nil {
					se = &screens.SettingsCacheEntry{}
					c.m.state.MachineSettings[meta.machineID] = se
				}
				if applyMachineSettingsIfFresh(se, resp.GetSettings()) {
					c.m.stateDirty |= domMachineSettings
					me.ImageStorage = proto.CloneOf(resp.GetImageStorage())
				}
			}
		case outcome.Unknown:
			me.SaveUnknown = true
			me.SaveError = nil
			c.runSyncStep(&out, dirty, func(ctx *sync.StepContext) {
				c.submitGetSettings(ctx, meta.machineID)
			})
		default:
			me.SaveUnknown = false
			me.SaveError = text.Msg(text.KeySettingsSaveError, failureReason(sc))
		}
		c.m.settingsDirty.MachineSettings = true
	}

	return out
}

func (c *Core) pollIntervalForMode(mode corev1.MachinePollMode) int64 {
	if mode == corev1.MachinePollMode_MACHINE_POLL_MODE_OVERVIEW {
		return machine.PollIntervalOverviewMs
	}
	return machine.PollIntervalLiveMs
}

func (c *Core) isPollActive(machineID string, feed *screens.MachinePollFeed) bool {
	if feed == nil || !feed.Visible || feed.Mode == corev1.MachinePollMode_MACHINE_POLL_MODE_OFF ||
		feed.Mode == corev1.MachinePollMode_MACHINE_POLL_MODE_UNSPECIFIED {
		return false
	}
	if !c.m.sync.IsForeground() || c.m.sync.IsStopped() {
		return false
	}
	if c.m.sync.Connection() != lists.ConnConnected {
		return false
	}
	mac := c.m.findMachine(machineID)
	if mac == nil || !lists.MachineReachable(mac) || mac.Meta == nil || mac.Meta.Capabilities == nil {
		return false
	}
	return mac.Meta.Capabilities.MachineStatus
}

func (c *Core) scheduleNextPollIfActive(machineID string, feed *screens.MachinePollFeed, phaseAdjMs int64) *corev1.Effect {
	if !c.isPollActive(machineID, feed) {
		return nil
	}
	interval := c.pollIntervalForMode(feed.Mode)
	delay := machine.NextPollDelayMs(interval, feed.StartedMs, c.m.state.Cal.NowMs, phaseAdjMs)
	return transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_ScheduleMachinePoll{
		ScheduleMachinePoll: &corev1.ScheduleMachinePollEffect{
			MachineId:  machineID,
			DelayMs:    delay,
			Generation: feed.Generation,
		},
	}})

}

func (c *Core) startMachineStatusPoll(ctx *sync.StepContext, machineID string, feed *screens.MachinePollFeed) []*corev1.Effect {
	if !c.isPollActive(machineID, feed) || feed.Busy {
		return nil
	}
	reqID, ok := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
		MachineID: machineID,
		Command: &v1.Command{
			Kind: &v1.Command_GetMachineStatus{
				GetMachineStatus: &v1.GetMachineStatusRequest{},
			},
		},
	})
	if !ok {
		feed.Polling = false
		if feed.Failures < machine.MaxFailures {
			feed.Failures++
		}
		if feed.Last == nil {
			feed.State = corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE
		} else if feed.Failures >= machine.MaxFailures {
			feed.State = corev1.MachinePollState_MACHINE_POLL_STATE_STALE
		}
		c.m.settingsDirty.MachineStatus = true
		c.m.settingsDirty.MachineSettings = true
		return nil
	}
	if reqID != "" {
		c.m.pendingCmdMeta[reqID] = cmdMeta{
			kind:      cmdKindGetMachineStatus,
			machineID: machineID,
		}
	}
	feed.Busy = true
	feed.ActiveReqID = reqID
	feed.StartedMs = c.m.state.Cal.NowMs
	if feed.Last == nil && (feed.State == corev1.MachinePollState_MACHINE_POLL_STATE_UNSPECIFIED ||
		feed.State == corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE) {
		feed.State = corev1.MachinePollState_MACHINE_POLL_STATE_LOADING
	}
	c.m.settingsDirty.MachineStatus = true
	c.m.settingsDirty.MachineSettings = true
	return []*corev1.Effect{
		{
			Domain: &corev1.Effect_Transport{Transport: &corev1.TransportEffect{Effect: &corev1.TransportEffect_ScheduleMachinePoll{
				ScheduleMachinePoll: &corev1.ScheduleMachinePollEffect{
					MachineId:  machineID,
					DelayMs:    machine.RPCTimeoutMs,
					Generation: feed.Generation,
				},
			}}},
		},
	}
}

func (c *Core) submitGetSettings(ctx *sync.StepContext, machineID string) {
	se := c.m.state.MachineSettings[machineID]
	if se == nil {
		se = &screens.SettingsCacheEntry{}
		c.m.state.MachineSettings[machineID] = se
	}
	se.Loading, se.Error, se.ErrorText = true, "", nil
	reqID, ok := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
		MachineID: machineID,
		Command: &v1.Command{
			Kind: &v1.Command_GetSettings{
				GetSettings: &v1.GetSettingsRequest{},
			},
		},
	})
	if reqID != "" {
		se.ActiveReqID = reqID
		c.m.pendingCmdMeta[reqID] = cmdMeta{
			kind:      cmdKindGetSettings,
			machineID: machineID,
		}
	}
	if !ok {
		se.Loading = false
		return
	}
	c.m.stateDirty |= domMachineSettings
}

func (c *Core) cancelActiveMachinePollReq(ctx *sync.StepContext, feed *screens.MachinePollFeed) {
	if feed == nil || feed.ActiveReqID == "" {
		return
	}
	oldReqID := feed.ActiveReqID
	feed.ActiveReqID = ""
	delete(c.m.pendingCmdMeta, oldReqID)
	if ctx != nil {
		c.m.sync.CancelCommand(ctx, oldReqID)
	}
}

func (c *Core) reconcilePollFeed(ctx *sync.StepContext, machineID string, feed *screens.MachinePollFeed, modeChanged bool) []*corev1.Effect {
	if feed == nil {
		return nil
	}
	wasActive := feed.Polling
	nowActive := c.isPollActive(machineID, feed)

	if feed.Visible && !nowActive {
		// With nothing read yet there is nothing that failed: the page is loading, or the computer is offline and it says so.
		if feed.Last != nil {
			feed.State = corev1.MachinePollState_MACHINE_POLL_STATE_STALE
		}
		c.m.settingsDirty.MachineStatus = true
		c.m.settingsDirty.MachineSettings = true
	}

	if nowActive != wasActive || (nowActive && modeChanged) {
		prevGen := feed.Generation
		feed.Polling = nowActive
		feed.Generation = c.nextPollGeneration()
		feed.Busy = false
		c.cancelActiveMachinePollReq(ctx, feed)
		feed.Playback.Reset()
		effects := []*corev1.Effect{
			{
				Domain: &corev1.Effect_Transport{Transport: &corev1.TransportEffect{Effect: &corev1.TransportEffect_ScheduleMachinePoll{
					ScheduleMachinePoll: &corev1.ScheduleMachinePollEffect{
						MachineId:  machineID,
						Generation: prevGen,
						Cancel:     true,
					},
				}}},
			},
		}
		if nowActive {
			effects = append(effects, c.startMachineStatusPoll(ctx, machineID, feed)...)
		} else {
			c.m.settingsDirty.MachineStatus = true
			c.m.settingsDirty.MachineSettings = true
		}
		return effects
	}
	return nil
}

func (c *Core) reconcileWatchedMachinePolls(effects *[]*corev1.Effect) {
	if c.m.settings == nil || len(c.m.settings.PollFeeds) == 0 {
		return
	}
	ids := make([]string, 0, len(c.m.settings.PollFeeds))
	for id, feed := range c.m.settings.PollFeeds {
		if feed != nil && (feed.Visible || feed.Polling) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	slices.Sort(ids)
	c.runSyncStep(effects, nil, func(ctx *sync.StepContext) {
		for _, id := range ids {
			*effects = append(*effects, c.reconcilePollFeed(ctx, id, c.m.settings.PollFeeds[id], false)...)
		}
	})
}

func (c *Core) cancelActiveMachinePolls() []*corev1.Effect {
	if c.m.settings == nil || len(c.m.settings.PollFeeds) == 0 {
		return nil
	}
	ids := make([]string, 0, len(c.m.settings.PollFeeds))
	for id, feed := range c.m.settings.PollFeeds {
		if feed != nil && (feed.Polling || feed.Busy) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	out := make([]*corev1.Effect, 0, len(ids))
	for _, id := range ids {
		feed := c.m.settings.PollFeeds[id]
		prevGen := feed.Generation
		feed.Polling = false
		feed.Busy = false
		if feed.ActiveReqID != "" {
			delete(c.m.pendingCmdMeta, feed.ActiveReqID)
			feed.ActiveReqID = ""
		}
		feed.Generation = c.nextPollGeneration()
		out = append(out, transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_ScheduleMachinePoll{
			ScheduleMachinePoll: &corev1.ScheduleMachinePollEffect{
				MachineId:  id,
				Generation: prevGen,
				Cancel:     true,
			},
		}}))
	}
	return out
}

func (c *Core) pruneRemovedMachineWatchers(removedIDs []string, demoReplaced bool, effects *[]*corev1.Effect) {
	removedSet := make(map[string]bool, len(removedIDs))
	for _, mid := range removedIDs {
		if mid != "" {
			removedSet[mid] = true
		}
	}
	for page := range c.m.waitingPages {
		if page.kind == pageSession {
			continue
		}
		if removedSet[page.id] || (demoReplaced && c.m.findMachine(page.id) == nil) {
			delete(c.m.waitingPages, page)
		}
	}
	if removedSet[c.m.activeMachineSettingsID] || (demoReplaced && c.m.activeMachineSettingsID != "" && c.m.findMachine(c.m.activeMachineSettingsID) == nil) {
		c.m.activeMachineSettingsID = ""
	}
	extra := c.m.settings
	if extra == nil || (len(extra.MachineWatchers) == 0 && len(extra.PollFeeds) == 0) {
		return
	}
	affectedSet := make(map[string]bool)
	for wid, entry := range extra.MachineWatchers {
		if entry.MachineID == "" {
			continue
		}
		if removedSet[entry.MachineID] || (demoReplaced && c.m.findMachine(entry.MachineID) == nil) {
			delete(extra.MachineWatchers, wid)
			affectedSet[entry.MachineID] = true
		}
	}
	for mid, feed := range extra.PollFeeds {
		if feed == nil || (!feed.Visible && !feed.Polling) {
			continue
		}
		if removedSet[mid] || (demoReplaced && c.m.findMachine(mid) == nil) {
			affectedSet[mid] = true
		}
	}
	if len(affectedSet) == 0 {
		return
	}
	affected := make([]string, 0, len(affectedSet))
	for mid := range affectedSet {
		affected = append(affected, mid)
	}
	slices.Sort(affected)
	c.runSyncStep(effects, nil, func(ctx *sync.StepContext) {
		for _, mid := range affected {
			nextVisible, nextMode := mergedMachineWatchMode(extra, mid)
			*effects = append(*effects, c.applyMachineStatusWatch(ctx, extra, mid, nextVisible, nextMode)...)
		}
	})
}

func mergedMachineWatchMode(extra *screens.SettingsExtra, machineID string) (bool, corev1.MachinePollMode) {
	if extra == nil || machineID == "" || len(extra.MachineWatchers) == 0 {
		return false, corev1.MachinePollMode_MACHINE_POLL_MODE_OFF
	}
	merged := corev1.MachinePollMode_MACHINE_POLL_MODE_OFF
	for _, entry := range extra.MachineWatchers {
		if entry.MachineID != machineID {
			continue
		}
		switch entry.Mode {
		case corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE:
			return true, corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE
		case corev1.MachinePollMode_MACHINE_POLL_MODE_OVERVIEW:
			merged = corev1.MachinePollMode_MACHINE_POLL_MODE_OVERVIEW
		}
	}
	return merged != corev1.MachinePollMode_MACHINE_POLL_MODE_OFF, merged
}

func (c *Core) applyMachineStatusWatch(
	ctx *sync.StepContext,
	extra *screens.SettingsExtra,
	machineID string,
	visible bool,
	mode corev1.MachinePollMode,
) []*corev1.Effect {
	feed := extra.EnsureFeed(machineID)
	prevVisible := feed.Visible
	prevMode := feed.Mode
	feed.Visible = visible
	feed.Mode = mode
	if !visible || prevVisible != visible || prevMode != mode {
		feed.Playback.Reset()
	}
	if prevMode == corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE && (!visible || mode != corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE) {
		if feed.MainMetric != corev1.MachineChartKind_MACHINE_CHART_KIND_CPU || feed.HasScrubCPU || feed.HasScrubMem {
			feed.MainMetric = corev1.MachineChartKind_MACHINE_CHART_KIND_CPU
			feed.HasScrubCPU = false
			feed.HasScrubMem = false
			c.m.settingsDirty.MachineStatus = true
		}
	}
	effects := c.reconcilePollFeed(ctx, machineID, feed, prevMode != mode)
	if visible {
		c.maybeHydrateUsageCache(machineID, &effects)
		c.readForPage(ctx, openedPage{pageMachineStatus, machineID})
	} else {
		delete(c.m.waitingPages, openedPage{pageMachineStatus, machineID})
	}
	return effects
}

func (c *Core) handleMachineStatusWatch(
	ctx *sync.StepContext,
	extra *screens.SettingsExtra,
	w *corev1.MachineStatusWatchEvent,
) []*corev1.Effect {
	if w.WatcherId == "" {
		return nil
	}
	if extra.MachineWatchers == nil {
		extra.MachineWatchers = make(map[string]screens.MachineStatusWatcher)
	}
	prevEntry, hadPrev := extra.MachineWatchers[w.WatcherId]
	activeReq := w.Visible && w.MachineId != "" &&
		w.Mode != corev1.MachinePollMode_MACHINE_POLL_MODE_OFF &&
		w.Mode != corev1.MachinePollMode_MACHINE_POLL_MODE_UNSPECIFIED
	if activeReq {
		extra.MachineWatchers[w.WatcherId] = screens.MachineStatusWatcher{
			MachineID: w.MachineId,
			Mode:      w.Mode,
		}
	} else {
		delete(extra.MachineWatchers, w.WatcherId)
	}

	var affected []string
	if hadPrev && prevEntry.MachineID != "" {
		affected = append(affected, prevEntry.MachineID)
	}
	if w.MachineId != "" && (!hadPrev || w.MachineId != prevEntry.MachineID) {
		affected = append(affected, w.MachineId)
	}
	slices.Sort(affected)

	var effects []*corev1.Effect
	for _, mid := range affected {
		nextVisible, nextMode := mergedMachineWatchMode(extra, mid)
		var curVisible bool
		curMode := corev1.MachinePollMode_MACHINE_POLL_MODE_OFF
		if feed := extra.PollFeeds[mid]; feed != nil && feed.Visible {
			curVisible = true
			curMode = feed.Mode
		}
		if curVisible == nextVisible && curMode == nextMode {
			continue
		}
		effects = append(effects, c.applyMachineStatusWatch(ctx, extra, mid, nextVisible, nextMode)...)
	}
	return effects
}

func (c *Core) dispatchSettingsUI(ctx *sync.StepContext, ev *corev1.SettingsEvent) ([]*corev1.Effect, bool) {
	extra := c.m.ensureSettings()
	var effects []*corev1.Effect
	handled := true

	switch a := ev.GetEvent().(type) {
	case *corev1.SettingsEvent_MachineStatusWatch:
		if a.MachineStatusWatch == nil {
			return nil, true
		}
		effects = append(effects, c.handleMachineStatusWatch(ctx, extra, a.MachineStatusWatch)...)

	case *corev1.SettingsEvent_MachineStatusRetry:
		if a.MachineStatusRetry == nil {
			return nil, true
		}
		id := a.MachineStatusRetry.MachineId
		feed := extra.EnsureFeed(id)
		prevGen := feed.Generation
		feed.Generation = c.nextPollGeneration()
		feed.Busy = false
		c.cancelActiveMachinePollReq(ctx, feed)
		feed.Failures = 0
		feed.Playback.Reset()
		effects = append(effects, transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_ScheduleMachinePoll{
			ScheduleMachinePoll: &corev1.ScheduleMachinePollEffect{
				MachineId:  id,
				Generation: prevGen,
				Cancel:     true,
			},
		}}),
		)
		effects = append(effects, c.startMachineStatusPoll(ctx, id, feed)...)

	case *corev1.SettingsEvent_MachineStatusPollTick:
		if a.MachineStatusPollTick == nil {
			return nil, true
		}
		t := a.MachineStatusPollTick
		feed := extra.EnsureFeed(t.MachineId)
		if t.Generation == 0 || t.Generation != feed.Generation {
			return nil, true
		}
		if feed.Busy {
			// Timeout deadline elapsed before RPC settled.
			feed.Busy = false
			c.cancelActiveMachinePollReq(ctx, feed)
			if feed.Failures < machine.MaxFailures {
				feed.Failures++
			}
			if feed.Last == nil {
				feed.State = corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE
			} else if feed.Failures >= machine.MaxFailures {
				feed.State = corev1.MachinePollState_MACHINE_POLL_STATE_STALE
			}
			c.m.settingsDirty.MachineStatus = true
			c.m.settingsDirty.MachineSettings = true
			if eff := c.scheduleNextPollIfActive(t.MachineId, feed, 0); eff != nil {
				effects = append(effects, eff)
			}
			return effects, true
		}
		effects = append(effects, c.startMachineStatusPoll(ctx, t.MachineId, feed)...)

	case *corev1.SettingsEvent_MachineStatusTab:
		if a.MachineStatusTab == nil {
			return nil, true
		}
		feed := extra.EnsureFeed(a.MachineStatusTab.MachineId)
		if feed.Tab != a.MachineStatusTab.Tab {
			feed.Tab = a.MachineStatusTab.Tab
			c.m.settingsDirty.MachineStatus = true
		}

	case *corev1.SettingsEvent_MachineStatusMainMetric:
		if a.MachineStatusMainMetric == nil {
			return nil, true
		}
		metric := corev1.MachineChartKind_MACHINE_CHART_KIND_CPU
		if a.MachineStatusMainMetric.Metric == corev1.MachineChartKind_MACHINE_CHART_KIND_MEMORY {
			metric = corev1.MachineChartKind_MACHINE_CHART_KIND_MEMORY
		}
		feed := extra.EnsureFeed(a.MachineStatusMainMetric.MachineId)
		if feed.MainMetric != metric {
			feed.MainMetric, feed.HasScrubCPU, feed.HasScrubMem = metric, false, false
			c.m.settingsDirty.MachineStatus = true
		}

	case *corev1.SettingsEvent_MachineStatusScrub:
		if a.MachineStatusScrub == nil {
			return nil, true
		}
		s := a.MachineStatusScrub
		feed := extra.EnsureFeed(s.MachineId)
		hasPtr, idxPtr := &feed.HasScrubCPU, &feed.ScrubCPU
		if s.Kind == corev1.MachineChartKind_MACHINE_CHART_KIND_MEMORY {
			hasPtr, idxPtr = &feed.HasScrubMem, &feed.ScrubMem
		} else if s.Kind != corev1.MachineChartKind_MACHINE_CHART_KIND_CPU {
			return nil, true
		}
		if s.StepDelta != 0 {
			*hasPtr, *idxPtr = machine.StepScrub(*hasPtr, *idxPtr, machine.ChartPointCount(feed.Last, feed.CurveSinceMs), s.StepDelta)
		} else {
			*hasPtr, *idxPtr = !s.Clear, s.PointIndex
		}
		c.m.settingsDirty.MachineStatus = true

	case *corev1.SettingsEvent_MachineStatusCleanup:
		if a.MachineStatusCleanup == nil {
			return nil, true
		}
		id := a.MachineStatusCleanup.MachineId
		mac := c.m.findMachine(id)
		var meta *v1.MachineMeta
		if mac != nil {
			meta = mac.Meta
		}
		cwd := machine.RecentProjectPath(meta)
		cleanupPrompt := text.Msg(text.KeyMachineStatusCleanupPrompt)
		if cwd != "" {
			key := lists.ProjectKey(&lists.Session{MachineID: id, Info: &v1.Session{Cwd: cwd}})
			d := c.m.ensureDraft(key)
			if d != nil {
				d.Config.MachineID = id
				d.Config.Cwd = cwd
				c.m.stateDirty |= domNewSession
			}
			effects = append(effects, transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_PrepareCleanupSession{
				PrepareCleanupSession: &corev1.PrepareCleanupSessionEffect{
					MachineId:            id,
					ProjectKey:           key,
					Cwd:                  cwd,
					PromptText:           cleanupPrompt,
					NeedsDirectoryPicker: false,
				},
			}}),
			)
		} else {
			extra.PendingCleanupMachineID = id
			effects = append(effects, transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_PrepareCleanupSession{
				PrepareCleanupSession: &corev1.PrepareCleanupSessionEffect{
					MachineId:            id,
					PromptText:           cleanupPrompt,
					NeedsDirectoryPicker: true,
				},
			}}),
			)
		}

	case *corev1.SettingsEvent_MachineSettingsOpen:
		if a.MachineSettingsOpen == nil {
			return nil, true
		}
		id := a.MachineSettingsOpen.MachineId
		for page := range c.m.waitingPages {
			if page.kind == pageMachineSettings && page.id != id {
				delete(c.m.waitingPages, page)
			}
		}
		c.m.activeMachineSettingsID = id
		me := extra.EnsureMachine(id)
		me.ToggleBanner = nil
		if extra.DeviceAction != nil && !extra.DeviceAction.IsBusy() {
			extra.DeviceAction = nil
			c.m.settingsDirty.Devices = true
			c.m.settingsDirty.ClientDetail = true
		}
		c.maybeHydrateUsageCache(id, &effects)
		c.readForPage(ctx, openedPage{pageMachineSettings, id})
		c.m.settingsDirty.MachineSettings = true

	case *corev1.SettingsEvent_MachineSettingsSelectAgent:
		if a.MachineSettingsSelectAgent == nil {
			return nil, true
		}
		s := a.MachineSettingsSelectAgent
		c.m.maybeFetchMachineConfig(ctx, s.MachineId, s.Agent)
		c.m.settingsDirty.MachineSettings = true

	case *corev1.SettingsEvent_UpdateMachineAgentDefaults:
		if a.UpdateMachineAgentDefaults == nil {
			return nil, true
		}
		u := a.UpdateMachineAgentDefaults
		se := c.m.state.MachineSettings[u.MachineId]
		var cur *v1.DaemonSettings
		if se != nil && se.Settings != nil {
			cur = proto.CloneOf(se.Settings)
		} else {
			cur = &v1.DaemonSettings{}
		}
		hasOrchPatch := u.OrchestratorPlannerModel != nil || u.OrchestratorPlannerEffort != nil ||
			u.OrchestratorExecutorModel != nil || u.OrchestratorExecutorEffort != nil
		effort := u.Effort
		if (u.Model != nil || hasOrchPatch) && effort == nil {
			empty := ""
			effort = &empty
		}
		model := u.Model
		orchModel, _ := c.m.orchestratorModelFor(u.MachineId, u.Agent)
		if hasOrchPatch && model == nil {
			curModel := lists.DefaultsFor(cur, u.Agent).Model
			if (curModel == "" || !lists.IsOrchestratorSlug(curModel)) && orchModel != nil && orchModel.Slug != "" {
				slug := orchModel.Slug
				model = &slug
			}
		}
		next := lists.WithDefaults(cur, u.Agent, model, effort, u.Mode)
		if u.Model != nil && !hasOrchPatch {
			if *u.Model == "" || !lists.IsOrchestratorSlug(*u.Model) {
				next = lists.WithOrchestratorDefault(next, u.Agent, nil)
			} else if orchModel != nil && orchModel.Orchestrator != nil && orchModel.Orchestrator.Mode != v1.OrchestratorMode_ORCHESTRATOR_MODE_DUAL_ROLE {
				next = lists.WithOrchestratorDefault(next, u.Agent, nil)
			}
		}
		if hasOrchPatch {
			var orchInfo *v1.OrchestratorInfo
			if orchModel != nil {
				orchInfo = orchModel.Orchestrator
			}
			curOrch := lists.DefaultsFor(cur, u.Agent).Orchestrator
			patched := lists.ApplyOrchestratorPatch(
				orchInfo,
				curOrch,
				nil,
				u.OrchestratorPlannerModel,
				u.OrchestratorPlannerEffort,
				u.OrchestratorExecutorModel,
				u.OrchestratorExecutorEffort,
			)
			next = lists.WithOrchestratorDefault(next, u.Agent, patched)
		}
		c.dispatchUpdateSettings(ctx, u.MachineId, next, false)

	case *corev1.SettingsEvent_UpdateMachineDaemonSettings:
		if a.UpdateMachineDaemonSettings == nil {
			return nil, true
		}
		u := a.UpdateMachineDaemonSettings
		se := c.m.state.MachineSettings[u.MachineId]
		var next *v1.DaemonSettings
		if se != nil && se.Settings != nil {
			next = proto.CloneOf(se.Settings)
		} else {
			next = &v1.DaemonSettings{}
		}
		if u.ApprovalTimeoutSeconds != nil {
			next.ApprovalTimeoutSeconds = *u.ApprovalTimeoutSeconds
		}
		if u.IdleCloseMinutes != nil {
			next.IdleCloseMinutes = *u.IdleCloseMinutes
		}
		if u.ImageUploadQuotaBytes != nil {
			next.ImageUploadQuotaBytes = *u.ImageUploadQuotaBytes
		}
		c.dispatchUpdateSettings(ctx, u.MachineId, next, u.CleanImages)

	case *corev1.SettingsEvent_ToggleMachineAgent:
		if a.ToggleMachineAgent == nil {
			return nil, true
		}
		t := a.ToggleMachineAgent
		id := t.MachineId
		mac := c.m.findMachine(id)
		if mac == nil || mac.Meta == nil || mac.Meta.Capabilities == nil || !mac.Meta.Capabilities.CliSwitches {
			return nil, true
		}
		if !lists.MachineReachable(mac) || lists.WorldUnlinked(&c.m.state.World) || c.m.sync.LeaseExpired() {
			return nil, true
		}
		agent := lists.EffectiveAgent(t.Agent)
		me := extra.EnsureMachine(id)
		if me.ToggleSaving[agent] {
			return nil, true
		}
		disabled := lists.MachineDisabledSet(mac.Meta)
		if disabled == nil {
			disabled = make(map[v1.Agent]bool)
		}
		for ag, en := range me.TogglePendingValue {
			if me.ToggleSaving[ag] {
				disabled[ag] = !en
			}
		}
		if !t.Enabled {
			enabledAfter := 0
			for _, inst := range lists.MachineInstalledAgents(mac.Meta) {
				isDisabled := disabled[inst]
				if inst == agent {
					isDisabled = true
				}
				if !isDisabled {
					enabledAfter++
				}
			}
			if enabledAfter == 0 {
				return nil, true
			}
		}
		if me.ToggleSaving == nil {
			me.ToggleSaving = make(map[v1.Agent]bool)
		}
		if me.TogglePendingValue == nil {
			me.TogglePendingValue = make(map[v1.Agent]bool)
		}
		me.ToggleSaving[agent] = true
		me.TogglePendingValue[agent] = t.Enabled
		me.ToggleBanner = nil

		enabledVal := t.Enabled
		reqID, ok := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
			MachineID: id,
			Command: &v1.Command{
				Kind: &v1.Command_UpdateSettings{
					UpdateSettings: &v1.UpdateSettingsRequest{
						ToggleAgent:   &agent,
						ToggleEnabled: &enabledVal,
					},
				},
			},
		})
		if !ok {
			delete(me.ToggleSaving, agent)
			delete(me.TogglePendingValue, agent)
			me.ToggleBanner, me.ToggleFailed = text.Msg(text.KeySettingsCliSwitchesUpdateError, failureReason(sync.SettledCommand{})), true
		} else if reqID != "" {
			if me.ActiveToggleReqID == nil {
				me.ActiveToggleReqID = make(map[v1.Agent]string)
			}
			me.ActiveToggleReqID[agent] = reqID
			c.m.pendingCmdMeta[reqID] = cmdMeta{
				kind:          cmdKindToggleMachineAgent,
				machineID:     id,
				agent:         agent,
				toggleEnabled: enabledVal,
			}
		}
		c.m.settingsDirty.MachineSettings = true

	case *corev1.SettingsEvent_UpdateDirectPreference:
		if u := a.UpdateDirectPreference; u != nil && u.MachineId != "" {
			if u.PersistOpId != 0 {
				if me := extra.Machines[u.MachineId]; me != nil {
					if u.PersistOk {
						me.DirectPrefCommitted = u.Enabled
					}
					if me.DirectPrefOp == u.PersistOpId {
						me.DirectPrefOp, me.DirectPrefErr = 0, nil
						if !u.PersistOk {
							c.setDirectTimer(ctx, &me.DirectTrying, false, directTryingPrefix, u.MachineId, 0)
							me.DirectPrefErr = text.Msg(text.KeyTransportPrefSaveFailed)
							if u.PersistError != "" {
								me.DirectPrefErr = text.Msg(text.KeyCommonSaveFailed, text.Str("reason", u.PersistError))
							}
							c.m.sync.SetDirectEnabled(ctx, u.MachineId, me.DirectPrefCommitted, 0)
						}
						c.m.stateDirty |= domDirectSheet
					}
				}
			} else {
				me := extra.EnsureMachine(u.MachineId)
				if me.DirectPrefOp == 0 {
					me.DirectPrefCommitted, _, _, _, _, _ = c.m.sync.DirectMachineReport(u.MachineId)
				}
				extra.NextDirectPrefOpID++
				me.DirectPrefOp, me.DirectPrefErr = extra.NextDirectPrefOpID, nil
				c.setDirectTimer(ctx, &me.DirectTrying, u.Enabled, directTryingPrefix, u.MachineId, 10_000)
				c.m.sync.SetDirectEnabled(ctx, u.MachineId, u.Enabled, me.DirectPrefOp)
				c.m.stateDirty |= domDirectSheet
			}
		}

	case *corev1.SettingsEvent_UpdateClientName:
		if a.UpdateClientName == nil {
			return nil, true
		}
		u := a.UpdateClientName
		if u.ClearError {
			if !extra.RenameSaving && (u.DeviceId == "" || extra.RenameDeviceID == u.DeviceId) && extra.RenameError != nil {
				extra.RenameError = nil
				c.m.settingsDirty.ClientDetail = true
			}
			break
		}
		name := strings.TrimSpace(u.Name)
		if u.RestoreDefault {
			name = ""
		}
		if runes := []rune(name); len(runes) > int(machine.MaxClientNameLength) {
			name = string(runes[:machine.MaxClientNameLength])
		}
		if extra.RenameSaving || c.isExitOrDeleteInProgress() {
			break
		}
		targetID := u.DeviceId
		if targetID == "" {
			targetID = c.m.sync.SecuritySnapshot().SelfDeviceID
			if targetID == "" && c.m.sec != nil && c.m.sec.ui.Status != nil {
				targetID = c.m.sec.ui.Status.DeviceId
			}
		}
		extra.RenameDeviceID = targetID
		extra.RenameError = nil
		if c.m.sync.IsDemoMode() {
			snap := c.m.sync.SecuritySnapshot()
			if targetID != "" && snap.SelfDeviceID != "" && targetID != snap.SelfDeviceID {
				extra.RenameSaving = false
				extra.RenameError = text.Msg(text.KeyErrorsNamesCanOnlyBeChangedOnThatDevice)
				c.m.settingsDirty.ClientDetail = true
				break
			}
			c.m.sync.DemoRenameDevice(ctx, targetID, name)
			extra.RenameDeviceID = targetID
			extra.RenameSaving = false
			extra.RenameSuccessDeviceID = targetID
			extra.RenameSuccessSeq++
			c.m.settingsDirty.ClientDetail = true
			c.m.settingsDirty.Devices = true
			c.m.settingsDirty.Settings = true
			break
		}
		extra.RenameSaving = true
		c.m.settingsDirty.ClientDetail = true
		c.runSecOp(ctx, security.WorkflowRequest{
			Kind:     security.WorkflowUpdateDeviceMeta,
			DeviceID: targetID,
			Name:     name,
		}, func(cbCtx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
			extra.RenameSaving = false
			c.m.settingsDirty.ClientDetail = true
			c.m.settingsDirty.Devices = true
			c.m.settingsDirty.Settings = true
			if !res.Ok {
				extra.RenameError = errTxt
				return nil
			}
			extra.RenameError = nil
			extra.RenameSuccessDeviceID = targetID
			extra.RenameSuccessSeq++
			c.m.sync.ForceRefreshDevices(cbCtx)
			return nil
		})

	case *corev1.SettingsEvent_RemoveDevice:
		if a.RemoveDevice == nil || a.RemoveDevice.DeviceId == "" {
			return nil, true
		}
		c.startDeviceManagementAction(ctx, extra, screens.DeviceActionKindRemoveDevice, a.RemoveDevice.DeviceId)

	case *corev1.SettingsEvent_DeleteMachineRecords:
		if a.DeleteMachineRecords == nil || a.DeleteMachineRecords.MachineId == "" {
			return nil, true
		}
		c.startDeviceManagementAction(ctx, extra, screens.DeviceActionKindDeleteMachineRecords, a.DeleteMachineRecords.MachineId)

	case *corev1.SettingsEvent_ClearDeviceAction:
		if a.ClearDeviceAction == nil {
			return nil, true
		}
		id := a.ClearDeviceAction.DeviceId
		if extra.DeviceAction != nil && !extra.DeviceAction.IsBusy() &&
			(id == "" || extra.DeviceAction.DeviceID == id) {
			extra.DeviceAction = nil
			c.m.settingsDirty.Devices = true
			c.m.settingsDirty.ClientDetail = true
			c.m.settingsDirty.MachineSettings = true
		}

	case *corev1.SettingsEvent_SetNotificationPref:
		if a.SetNotificationPref == nil {
			return nil, true
		}
		p := a.SetNotificationPref
		prevTriplet := screens.PushPrefTriplet{
			Attention: extra.Notifications.NotifyAttention,
			TurnEnded: extra.Notifications.NotifyTurnEnded,
			Scheduled: extra.Notifications.NotifyScheduled,
		}
		preserveInFlight := p.Hydrate && extra.PendingPushApplyOpID != 0
		preservePushFailure := p.Hydrate &&
			extra.PushPrefsHydrated &&
			extra.Notifications.PushState == corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED &&
			p.Permission != nil && *p.Permission == corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED &&
			p.PushState != nil && *p.PushState == corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE &&
			(p.ErrorDetail == nil || *p.ErrorDetail == "")
		if p.Supported != nil {
			extra.Notifications.Supported = *p.Supported
		}
		if p.Permission != nil {
			extra.Notifications.Permission = *p.Permission
		}
		if p.ShowContent != nil {
			extra.Notifications.ShowContent = *p.ShowContent
		}
		if !preserveInFlight {
			if p.PushState != nil && !preservePushFailure {
				extra.Notifications.PushState = *p.PushState
			}
			if p.NotifyAttention != nil {
				extra.Notifications.NotifyAttention = *p.NotifyAttention
			}
			if p.NotifyTurnEnded != nil {
				extra.Notifications.NotifyTurnEnded = *p.NotifyTurnEnded
			}
			if p.NotifyScheduled != nil {
				extra.Notifications.NotifyScheduled = *p.NotifyScheduled
			}
			if p.ErrorDetail != nil && !preservePushFailure {
				extra.Notifications.ErrorDetail = *p.ErrorDetail
			}
			if !preservePushFailure && (p.Hydrate || p.PushState != nil || p.ErrorDetail != nil || p.SystemFix) {
				extra.Notifications.SystemFix = p.SystemFix
				extra.Notifications.NoAction = false
			}
		}
		nextTriplet := screens.PushPrefTriplet{
			Attention: extra.Notifications.NotifyAttention,
			TurnEnded: extra.Notifications.NotifyTurnEnded,
			Scheduled: extra.Notifications.NotifyScheduled,
		}
		c.m.settingsDirty.Settings = true
		if p.Hydrate {
			wasHydrated := extra.PushPrefsHydrated
			extra.PushPrefsHydrated = true
			if !preserveInFlight {
				extra.PushPrefsCommitted = nextTriplet
			} else if !wasHydrated {
				if p.NotifyAttention != nil {
					extra.PushPrefsCommitted.Attention = *p.NotifyAttention
				}
				if p.NotifyTurnEnded != nil {
					extra.PushPrefsCommitted.TurnEnded = *p.NotifyTurnEnded
				}
				if p.NotifyScheduled != nil {
					extra.PushPrefsCommitted.Scheduled = *p.NotifyScheduled
				}
			}
			break
		}
		var pushApplyOpID uint64
		if p.ApplyPush {
			extra.Notifications.PushState = corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_REGISTERING
			extra.Notifications.ErrorDetail = ""
			extra.Notifications.SystemFix = false
			extra.Notifications.NoAction = false
			pushApplyOpID = allocPushApplyOp(extra, nextTriplet)
		} else if extra.PushPrefsHydrated && nextTriplet != prevTriplet {
			pushApplyOpID = allocPushApplyOp(extra, nextTriplet)
		}
		if pushApplyOpID != 0 {
			c.clearPushRetry(ctx, extra)
		}
		effects = append(effects, c.emitPersistPrefs(pushApplyOpID))

	case *corev1.SettingsEvent_PushPrefsApplied:
		if a.PushPrefsApplied == nil {
			return nil, true
		}
		ev := a.PushPrefsApplied
		if ev.OpId == 0 {
			if extra.PendingPushApplyOpID != 0 {
				break
			}
			extra.Notifications.Supported = ev.Supported
			extra.Notifications.Permission = ev.Permission
			c.m.settingsDirty.Settings = true
			if ev.Ok {
				extra.PushPrefsCommitted = screens.PushPrefTriplet{
					Attention: extra.Notifications.NotifyAttention,
					TurnEnded: extra.Notifications.NotifyTurnEnded,
					Scheduled: extra.Notifications.NotifyScheduled,
				}
				extra.Notifications.PushState = ev.PushState
				extra.Notifications.ErrorDetail = ""
				extra.Notifications.SystemFix = false
				extra.Notifications.NoAction = false
				c.clearPushRetry(ctx, extra)
			} else {
				pushState := ev.PushState
				if pushState == corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_UNSPECIFIED {
					pushState = corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED
				}
				extra.Notifications.PushState = pushState
				extra.Notifications.ErrorDetail = ev.ErrorDetail
				extra.Notifications.SystemFix = ev.SystemFix
				extra.Notifications.NoAction = ev.NoAction
				if ev.Retryable {
					c.schedulePushRetry(ctx, extra)
				} else {
					c.clearPushRetry(ctx, extra)
				}
			}
			break
		}
		target, known := extra.InFlightPushPrefs[ev.OpId]
		if ev.Ok {
			for id := range extra.InFlightPushPrefs {
				if id <= ev.OpId {
					delete(extra.InFlightPushPrefs, id)
				}
			}
		} else {
			delete(extra.InFlightPushPrefs, ev.OpId)
		}
		// Because shell push writes are serialized FIFO, an earlier op that succeeded
		// actually committed its prefs on the server while a newer op is still in flight.
		if ev.Ok && known && extra.PendingPushApplyOpID != 0 {
			extra.PushPrefsCommitted = target
		}
		if ev.OpId != extra.PendingPushApplyOpID {
			break
		}
		clear(extra.InFlightPushPrefs)
		extra.PendingPushApplyOpID = 0
		extra.Notifications.Supported = ev.Supported
		extra.Notifications.Permission = ev.Permission
		c.m.settingsDirty.Settings = true
		if ev.Ok {
			extra.Notifications.PushState = ev.PushState
			extra.Notifications.ErrorDetail = ""
			extra.Notifications.SystemFix = false
			extra.Notifications.NoAction = false
			c.clearPushRetry(ctx, extra)
		} else {
			pushState := ev.PushState
			if pushState == corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_UNSPECIFIED {
				pushState = corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED
			}
			extra.Notifications.PushState = pushState
			extra.Notifications.ErrorDetail = ev.ErrorDetail
			extra.Notifications.SystemFix = ev.SystemFix
			extra.Notifications.NoAction = ev.NoAction
			if ev.Retryable {
				// Preserve the user's locally persisted choice while retrying;
				// PushPrefsCommitted stays on the last server-confirmed baseline until sync succeeds.
				c.schedulePushRetry(ctx, extra)
			} else {
				extra.Notifications.NotifyAttention = extra.PushPrefsCommitted.Attention
				extra.Notifications.NotifyTurnEnded = extra.PushPrefsCommitted.TurnEnded
				extra.Notifications.NotifyScheduled = extra.PushPrefsCommitted.Scheduled
				effects = append(effects, c.emitPersistPrefs(0))
				c.clearPushRetry(ctx, extra)
			}
		}

	case *corev1.SettingsEvent_SetAppearancePref:
		if a.SetAppearancePref == nil {
			return nil, true
		}
		if extra.Theme != a.SetAppearancePref.Theme {
			extra.Theme = a.SetAppearancePref.Theme
			c.m.settingsDirty.Settings = true
		}
		if !a.SetAppearancePref.Hydrate {
			c.m.settingsDirty.Settings = true
			effects = append(effects, c.emitPersistPrefs(0))
		}

	case *corev1.SettingsEvent_SetPalettePref:
		if a.SetPalettePref == nil {
			return nil, true
		}
		pal := a.SetPalettePref.Palette
		if !a.SetPalettePref.Hydrate || pal != corev1.PalettePreference_PALETTE_PREFERENCE_UNSPECIFIED {
			resolved := screens.NormalizePalettePreference(pal)
			if extra.Palette != resolved {
				extra.Palette = resolved
				c.m.settingsDirty.Settings = true
			}
		}
		if !a.SetPalettePref.Hydrate {
			c.m.settingsDirty.Settings = true
			effects = append(effects, c.emitPersistPrefs(0))
		}

	case *corev1.SettingsEvent_SetRunningSendPref:
		if a.SetRunningSendPref == nil {
			return nil, true
		}
		mode := a.SetRunningSendPref.Mode
		if mode == corev1.RunningSendPreference_RUNNING_SEND_PREFERENCE_UNSPECIFIED {
			mode = corev1.RunningSendPreference_RUNNING_SEND_PREFERENCE_STEER
		}
		if extra.RunningSendMode != mode || c.m.state.RunningSendMode != mode {
			extra.RunningSendMode = mode
			c.m.state.RunningSendMode = mode
			c.m.settingsDirty.Settings = true
			c.m.ensureSessionStore().pendingDirty = true
		}
		if !a.SetRunningSendPref.Hydrate {
			effects = append(effects, c.emitPersistPrefs(0))
		}

	case *corev1.SettingsEvent_ConnCheckStart:
		c.onConnCheckStart(ctx)

	case *corev1.SettingsEvent_ConnCheckStop:
		c.stopConnCheck(ctx, true)

	case *corev1.SettingsEvent_ConnectionQualityLoaded:
		effects = append(effects, c.handleConnQuality(connQualityOpLoad, a.ConnectionQualityLoaded.GetPayload())...)

	case *corev1.SettingsEvent_ConnectionQualityReset:
		effects = append(effects, c.handleConnQuality(connQualityOpDelete, nil)...)

	case *corev1.SettingsEvent_ClientUpdateState:
		if a.ClientUpdateState == nil {
			return nil, true
		}
		u := a.ClientUpdateState
		extra.Update.CurrentVersion = u.CurrentVersion
		extra.Update.ProtocolVersion = u.ProtocolVersion
		extra.Update.Checking = u.Checking
		extra.Update.AvailableVersion = u.AvailableVersion
		extra.Update.AvailableVersionCode = u.AvailableVersionCode
		extra.Update.AvailableProtocolVersion = u.AvailableProtocolVersion
		extra.Update.DownloadedVersion = u.DownloadedVersion
		extra.Update.DownloadedBytes = u.DownloadedBytes
		extra.Update.TotalBytes = u.TotalBytes
		extra.Update.Downloading = u.Downloading
		extra.Update.Latest = u.Latest
		extra.Update.DownloadError = u.DownloadError
		extra.Update.ErrorMessage = u.ErrorMessage
		extra.Update.CheckUpToDate = u.CheckUpToDate
		c.m.settingsDirty.Settings = true

	case *corev1.SettingsEvent_CheckForUpdates:
		extra.Update.Checking = true
		extra.Update.ErrorMessage = ""
		c.m.settingsDirty.Settings = true
		effects = append(effects, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_CheckUpdates{
			CheckUpdates: &corev1.CheckUpdatesEffect{},
		}}),
		)

	case *corev1.SettingsEvent_ReportLocalStorage:
		if a.ReportLocalStorage == nil {
			return nil, true
		}
		ls := a.ReportLocalStorage
		extra.LocalStorage = screens.LocalStorageState{
			Loaded:            ls.Loaded,
			PendingBytes:      ls.PendingBytes,
			PendingLimitBytes: ls.PendingLimitBytes,
			CacheBytes:        ls.CacheBytes,
			CacheLimitBytes:   ls.CacheLimitBytes,
			ReceivedBytes:     ls.ReceivedBytes,
			Clearing:          ls.Clearing,
			ErrorDetail:       ls.ErrorDetail,
		}
		c.m.settingsDirty.Settings = true
	default:
		handled = false
	}

	if handled {
		extra.Active = true
	}
	return effects, handled
}

func (c *Core) startDeviceManagementAction(
	ctx *sync.StepContext,
	extra *screens.SettingsExtra,
	kind screens.DeviceActionKind,
	deviceID string,
) {
	if deviceID == "" || c.isExitOrDeleteInProgress() || extra.DeviceAction.IsBusy() {
		return
	}
	extra.NextDeviceActionSeq++
	seq := extra.NextDeviceActionSeq
	extra.DeviceAction = &screens.DeviceActionState{
		Kind:     kind,
		DeviceID: deviceID,
		Status:   screens.DeviceActionStatusBusy,
		Seq:      seq,
	}
	c.m.settingsDirty.Devices = true
	c.m.settingsDirty.ClientDetail = true
	c.m.settingsDirty.MachineSettings = true
	c.m.settingsDirty.Settings = true

	if c.m.sync.IsDemoMode() {
		snap := c.m.sync.SecuritySnapshot()
		if !snap.IsManager {
			extra.DeviceAction.Status = screens.DeviceActionStatusFailed
			extra.DeviceAction.ErrorText = text.Msg(text.KeyErrorsThisDeviceSSecurityStateCouldNotBeVerified)
			return
		}
		switch kind {
		case screens.DeviceActionKindRemoveDevice:
			if deviceID == snap.SelfDeviceID {
				extra.DeviceAction.Status = screens.DeviceActionStatusFailed
				extra.DeviceAction.ErrorText = text.Msg(text.KeySecurityTheManagingClientCannotBeRemovedDirectlyTransferManagement)
				return
			}
			c.m.sync.DemoRemoveDevice(ctx, deviceID)
		case screens.DeviceActionKindDeleteMachineRecords:
			var liveInDir bool
			for _, d := range snap.Devices {
				if d != nil && d.DeviceID == deviceID {
					liveInDir = true
					break
				}
			}
			if liveInDir {
				extra.DeviceAction.Status = screens.DeviceActionStatusFailed
				extra.DeviceAction.ErrorText = text.Msg(text.KeyErrorsThisDeviceSSecurityStateCouldNotBeVerified)
				return
			}
			c.m.sync.DemoDeleteMachineRecords(ctx, deviceID)
		}
		extra.DeviceAction.Status = screens.DeviceActionStatusSucceeded
		return
	}

	wfKind := security.WorkflowRemoveDevice
	if kind == screens.DeviceActionKindDeleteMachineRecords {
		wfKind = security.WorkflowDeleteMachineRecords
	}
	c.runSecOp(ctx, security.WorkflowRequest{
		Kind:     wfKind,
		DeviceID: deviceID,
	}, func(cbCtx *sync.StepContext, res *security.WorkflowResult, errTxt *corev1.Text) []*corev1.Effect {
		if extra.DeviceAction == nil || extra.DeviceAction.Seq != seq {
			return nil
		}
		c.m.settingsDirty.Devices = true
		c.m.settingsDirty.ClientDetail = true
		c.m.settingsDirty.MachineSettings = true
		c.m.settingsDirty.Settings = true
		if !res.Ok {
			extra.DeviceAction.Status = screens.DeviceActionStatusFailed
			extra.DeviceAction.ErrorText = errTxt
			return nil
		}
		extra.DeviceAction.Status = screens.DeviceActionStatusSucceeded
		extra.DeviceAction.ErrorText = nil
		if kind == screens.DeviceActionKindDeleteMachineRecords {
			c.m.sync.OnMachineRecordsDeleted(cbCtx, deviceID)
		} else {
			c.m.sync.OnDeviceRemoved(cbCtx, deviceID)
		}
		c.m.sync.ForceRefreshDevices(cbCtx)
		c.m.sync.RefreshDirectory(cbCtx)
		return nil
	})
}

// failureReason is why a command was not carried out, for a message that says so.
func failureReason(sc sync.SettledCommand) *corev1.TextArg {
	switch t := screens.ReasonText(sc.ErrorReason); {
	case t != nil:
		return text.ArgText("reason", t)
	case sc.ErrorCode != "":
		return text.Str("reason", sc.ErrorCode)
	default:
		return text.ArgText("reason", text.Msg(text.KeyErrorsCommandFailed))
	}
}

func (c *Core) dispatchUpdateSettings(ctx *sync.StepContext, machineID string, next *v1.DaemonSettings, cleanImages bool) {
	extra := c.m.ensureSettings()
	me := extra.EnsureMachine(machineID)
	me.SavePending = true
	me.SaveError = nil
	if cleanImages {
		me.CleaningImages = true
	}
	reqID, ok := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
		MachineID: machineID,
		Command: &v1.Command{
			Kind: &v1.Command_UpdateSettings{
				UpdateSettings: &v1.UpdateSettingsRequest{
					Settings:    next,
					CleanImages: cleanImages,
				},
			},
		},
	})
	if !ok {
		me.SavePending = false
		me.CleaningImages = false
		me.SaveError = text.Msg(text.KeySettingsSaveError, failureReason(sync.SettledCommand{}))
		c.m.settingsDirty.MachineSettings = true
		return
	}
	if reqID != "" {
		me.ActiveSaveReqID = reqID
		c.m.pendingCmdMeta[reqID] = cmdMeta{
			kind:      cmdKindUpdateSettings,
			machineID: machineID,
		}
	}
	c.m.settingsDirty.MachineSettings = true
}

func allocPushApplyOp(extra *screens.SettingsExtra, target screens.PushPrefTriplet) uint64 {
	extra.NextPushApplyOpID++
	opID := extra.NextPushApplyOpID
	extra.PendingPushApplyOpID = opID
	if extra.InFlightPushPrefs == nil {
		extra.InFlightPushPrefs = make(map[uint64]screens.PushPrefTriplet)
	}
	extra.InFlightPushPrefs[opID] = target
	return opID
}

func (c *Core) emitPersistPrefs(pushApplyOpID uint64) *corev1.Effect {
	extra := c.m.ensureSettings()
	return storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_PersistClientPrefs{
		PersistClientPrefs: &corev1.PersistClientPrefsEffect{
			NotifyAttention: extra.Notifications.NotifyAttention,
			NotifyTurnEnded: extra.Notifications.NotifyTurnEnded,
			NotifyScheduled: extra.Notifications.NotifyScheduled,
			ShowContent:     extra.Notifications.ShowContent,
			Theme:           extra.Theme,
			PushApplyOpId:   pushApplyOpID,
			RunningSendMode: extra.RunningSendMode,
			Palette:         extra.Palette,
		},
	}})

}

func emitSyncPushSubscription() *corev1.Effect {
	return storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_SyncPushSubscription{
		SyncPushSubscription: &corev1.SyncPushSubscriptionEffect{},
	}})
}

func (c *Core) schedulePushRetry(ctx *sync.StepContext, extra *screens.SettingsExtra) {
	if extra == nil {
		return
	}
	if !c.m.sync.CanSchedulePushRetry() {
		c.clearPushRetry(ctx, extra)
		return
	}
	delay := extra.PushRetryBackoffMs
	if delay <= 0 {
		delay = pushRetryInitialDelayMs
	}
	next := delay * 2
	if next > pushRetryMaxDelayMs {
		next = pushRetryMaxDelayMs
	}
	extra.PushRetryBackoffMs = next
	extra.PushRetryScheduled = true
	c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_PUSH_RETRY, pushRetryTimerKey, delay)
}

func (c *Core) clearPushRetry(ctx *sync.StepContext, extra *screens.SettingsExtra) {
	if extra == nil {
		return
	}
	if extra.PushRetryScheduled {
		c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_PUSH_RETRY, pushRetryTimerKey)
		extra.PushRetryScheduled = false
	}
	extra.PushRetryBackoffMs = 0
}

func (c *Core) handlePushRetryTimer(ctx *sync.StepContext) []*corev1.Effect {
	extra := c.m.settings
	if extra == nil {
		return nil
	}
	extra.PushRetryScheduled = false
	if !c.m.sync.CanSchedulePushRetry() || extra.PendingPushApplyOpID != 0 {
		extra.PushRetryBackoffMs = 0
		return nil
	}
	return []*corev1.Effect{emitSyncPushSubscription()}
}

func (c *Core) onPushLifecycleSyncEvent(ev *corev1.Event, stepRes sync.StepResult, effects *[]*corev1.Effect, dirty *sync.DirtyFlags) {
	extra := c.m.settings
	if extra == nil {
		return
	}
	if lc := ev.GetLifecycle().GetSyncLifecycle(); lc != nil {
		switch lc.Kind {
		case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START,
			corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP:
			// Explicitly cancel app-owned push retry and direct-sheet timers; sync.Engine no
			// longer cancels app-owned timers during START/STOP lifecycle transitions.
			mids := make([]string, 0, len(extra.Machines))
			for id, me := range extra.Machines {
				if me != nil && (me.DirectTrying || me.DirectCooldown || me.DirectPoll || me.DirectPrevTry || me.DirectPrefOp != 0) {
					mids = append(mids, id)
				}
			}
			slices.Sort(mids)
			if extra.PushRetryScheduled || extra.PushRetryBackoffMs != 0 || len(mids) > 0 {
				c.runSyncStep(effects, dirty, func(stepCtx *sync.StepContext) {
					c.clearPushRetry(stepCtx, extra)
					for _, id := range mids {
						me := extra.Machines[id]
						if me == nil {
							continue
						}
						c.setDirectTimer(stepCtx, &me.DirectTrying, false, directTryingPrefix, id, 0)
						c.setDirectTimer(stepCtx, &me.DirectCooldown, false, directCooldownPrefix, id, 0)
						c.setDirectTimer(stepCtx, &me.DirectPoll, false, directPollPrefix, id, 0)
						me.DirectPrevTry = false
						me.DirectPrefOp = 0
						c.m.stateDirty |= domDirectSheet
					}
				})
			}
		case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND:
			c.runSyncStep(effects, dirty, func(stepCtx *sync.StepContext) {
				c.clearPushRetry(stepCtx, extra)
			})
		case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND:
			if c.m.sync.CanSchedulePushRetry() && c.m.sync.IsConnected() && extra.PendingPushApplyOpID == 0 &&
				(extra.PushRetryScheduled ||
					extra.Notifications.PushState == corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED ||
					extra.Notifications.Permission == corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_DENIED) {
				c.runSyncStep(effects, dirty, func(stepCtx *sync.StepContext) {
					c.clearPushRetry(stepCtx, extra)
				})
				*effects = append(*effects, emitSyncPushSubscription())
			}
		}
		return
	}
	if nc := ev.GetLifecycle().GetNetworkChanged(); nc != nil && nc.Available && stepRes.NetworkChanged {
		if extra.PushRetryScheduled && c.m.sync.CanSchedulePushRetry() && extra.PendingPushApplyOpID == 0 {
			c.runSyncStep(effects, dirty, func(stepCtx *sync.StepContext) {
				c.clearPushRetry(stepCtx, extra)
			})
			*effects = append(*effects, emitSyncPushSubscription())
		}
	}
}

func (c *Core) onToggleMachineAgentSettled(sc sync.SettledCommand, meta cmdMeta, dirty *sync.DirtyFlags) []*corev1.Effect {
	extra := c.m.ensureSettings()
	me := extra.EnsureMachine(meta.machineID)
	if active := me.ActiveToggleReqID[meta.agent]; active != "" && sc.RequestID != "" && active != sc.RequestID {
		return nil
	}
	delete(me.ToggleSaving, meta.agent)
	delete(me.TogglePendingValue, meta.agent)

	var out []*corev1.Effect
	if sc.Category == outcome.Executed && sc.ErrorCode == "" && sc.Result != nil && sc.Result.GetUpdateSettings() != nil {
		resp := sc.Result.GetUpdateSettings()
		if st := resp.GetSettings(); st != nil {
			se := c.m.state.MachineSettings[meta.machineID]
			if se == nil {
				se = &screens.SettingsCacheEntry{}
				c.m.state.MachineSettings[meta.machineID] = se
			}
			if applyMachineSettingsIfFresh(se, st) {
				c.m.stateDirty |= domMachineSettings
				me.ImageStorage = proto.CloneOf(resp.GetImageStorage())
				c.m.sync.ApplyMachineSettingsSnapshot(meta.machineID, st)
			}
		}
		me.ToggleBanner = nil

		c.m.settingsDirty.markAll()
		dirty.Add(true, true, true)
		c.m.markAllScheduleScreensDirty()
		c.m.usageDirty = true
		return out
	}

	isConflict := sc.ErrorCode == "cannot_disable_last_agent" ||
		sc.ErrorCode == "failed_precondition" ||
		sc.ErrorCode == "settings_revision_conflict" ||
		sc.Category == outcome.Conflict ||
		sc.Category == outcome.Unknown
	if isConflict {
		me.ToggleBanner, me.ToggleFailed = text.Msg(text.KeySettingsCliSwitchesConflict), false
		c.runSyncStep(&out, dirty, func(ctx *sync.StepContext) {
			c.submitGetSettings(ctx, meta.machineID)
		})
	} else {
		me.ToggleBanner, me.ToggleFailed = text.Msg(text.KeySettingsCliSwitchesUpdateError, failureReason(sc)), true
	}
	c.m.settingsDirty.MachineSettings = true
	return out
}

const (
	directTryingPrefix, directCooldownPrefix, directPollPrefix       = "direct:t:", "direct:c:", "direct:p:"
	machineStaleTickPrefix                                           = "ms:stale:"
	machineStaleTickMs                                         int64 = 1_000
)

func (c *Core) wantsStaleTick(machineID string, feed *screens.MachinePollFeed) bool {
	if feed == nil || !feed.Visible || feed.Mode != corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE {
		return false
	}
	if !c.m.sync.IsForeground() || c.m.sync.IsStopped() {
		return false
	}
	return screens.EffectiveMachinePollState(c.m.findMachine(machineID), feed) == corev1.MachinePollState_MACHINE_POLL_STATE_STALE
}

func (c *Core) reconcileMachineStaleTicks(effects *[]*corev1.Effect) {
	if c.m.settings == nil || len(c.m.settings.PollFeeds) == 0 {
		return
	}
	var changed []string
	for id, feed := range c.m.settings.PollFeeds {
		want := c.wantsStaleTick(id, feed)
		active := c.m.sync.IsAppTimerActive(corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, machineStaleTickPrefix+id)
		if want != active {
			changed = append(changed, id)
		}
	}
	if len(changed) == 0 {
		return
	}
	slices.Sort(changed)
	c.runSyncStep(effects, nil, func(ctx *sync.StepContext) {
		for _, id := range changed {
			key := machineStaleTickPrefix + id
			if c.wantsStaleTick(id, c.m.settings.PollFeeds[id]) {
				c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, key, machineStaleTickMs)
			} else {
				c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, key)
			}
		}
	})
}

func (c *Core) setDirectTimer(ctx *sync.StepContext, flag *bool, want bool, prefix, id string, delayMs int64) {
	if *flag || want {
		if *flag = want; want {
			c.m.sync.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, prefix+id, delayMs)
		} else {
			c.m.sync.CancelAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, prefix+id)
		}
	}
}

func (c *Core) reconcileOneDirectSheet(ctx *sync.StepContext, id string, me *screens.MachineSettingsExtra) {
	prefOn, daemonOff, st, _, _, _ := c.m.sync.DirectMachineReport(id)
	connected, rawTrying := st.State == transport.StateConnected, st.State == transport.StateConnecting
	hasFail := st.Reason >= transport.ReasonPeerUnsupported && st.Reason <= transport.ReasonLost
	if !prefOn || connected || daemonOff || st.State == transport.StateUnsupported || hasFail {
		c.setDirectTimer(ctx, &me.DirectTrying, false, directTryingPrefix, id, 0)
	}
	if me.DirectOpen && me.DirectPrevTry && !rawTrying && !connected && prefOn {
		c.setDirectTimer(ctx, &me.DirectCooldown, true, directCooldownPrefix, id, 2_000)
	} else if connected || !prefOn {
		c.setDirectTimer(ctx, &me.DirectCooldown, false, directCooldownPrefix, id, 0)
	}
	me.DirectPrevTry = me.DirectOpen && rawTrying
	mac := c.m.findMachine(id)
	online := mac != nil && !mac.Archived && lists.MachineReachable(mac) && !lists.WorldUnlinked(&c.m.state.World)
	me.DirectWasDiag = me.DirectOpen && prefOn && !daemonOff && !connected && !me.DirectTrying && ((hasFail && online) || (me.DirectWasDiag && rawTrying))
	if wantPoll := me.DirectOpen && rawTrying; wantPoll != me.DirectPoll {
		c.setDirectTimer(ctx, &me.DirectPoll, wantPoll, directPollPrefix, id, 1_000)
	}
}

func (c *Core) reconcileDirectSheets(syncEffects []*corev1.Effect, directChanged bool, effects *[]*corev1.Effect, dirty *sync.DirtyFlags) {
	var retryCooldownIDs []string
	for _, eff := range syncEffects {
		if res := eff.GetTransport().GetDirectRetryNowResult(); res != nil && !res.Started && res.MachineId != "" {
			retryCooldownIDs = append(retryCooldownIDs, res.MachineId)
		}
	}
	var sheetIDs []string
	if directChanged && c.m.settings != nil {
		for id, me := range c.m.settings.Machines {
			if me != nil && (me.DirectOpen || me.DirectTrying || me.DirectCooldown || me.DirectPoll || me.DirectPrevTry) {
				sheetIDs = append(sheetIDs, id)
			}
		}
		slices.Sort(sheetIDs)
	}
	if len(retryCooldownIDs) == 0 && len(sheetIDs) == 0 {
		return
	}
	c.runSyncStep(effects, dirty, func(ctx *sync.StepContext) {
		for _, id := range retryCooldownIDs {
			c.setDirectTimer(ctx, &c.m.ensureSettings().EnsureMachine(id).DirectCooldown, true, directCooldownPrefix, id, 2_000)
			c.m.stateDirty |= domDirectSheet
		}
		for _, id := range sheetIDs {
			if me := c.m.settings.Machines[id]; me != nil {
				c.reconcileOneDirectSheet(ctx, id, me)
			}
		}
	})
}
