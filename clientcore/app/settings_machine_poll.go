package app

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/machine"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/proto"
)

const (
	cmdKindGetMachineStatus cmdKind = 100

	machineStaleTickPrefix       = "ms:stale:"
	machineStaleTickMs     int64 = 1_000
)

func (c *Core) onMachineStatusCmdSettled(extra *screens.SettingsExtra, sc sync.SettledCommand, meta cmdMeta) []*corev1.Effect {
	feed := extra.EnsureFeed(meta.machineID)
	if !feed.Busy || (feed.ActiveReqID != "" && sc.RequestID != feed.ActiveReqID) {
		return nil
	}
	feed.Busy = false
	feed.ActiveReqID = ""
	out := []*corev1.Effect{
		transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_ScheduleMachinePoll{
			ScheduleMachinePoll: &corev1.ScheduleMachinePollEffect{
				MachineId:  meta.machineID,
				Generation: feed.Generation,
				Cancel:     true,
			},
		}}),
	}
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

func (c *Core) dispatchMachineStatusUI(ctx *sync.StepContext, extra *screens.SettingsExtra, ev *corev1.SettingsEvent) ([]*corev1.Effect, bool) {
	var effects []*corev1.Effect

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

	default:
		return nil, false
	}

	extra.Active = true
	return effects, true
}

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
