package app

import (
	"math"
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/usage"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/proto"
)

const (
	usageStaleMs       int64 = 60_000
	usageRetentionDays int   = 90
	usageDayMs         int64 = 86_400_000
	usageHourMs        int64 = 3_600_000
)

type resolvedUsageWindow struct {
	preset          v1.UsageRangePreset
	customStartMs   int64
	customEndMs     int64
	minDayMs        int64
	maxDayMs        int64
	timezone        string
	tzOffsetMinutes int32
	bucketBoundsMs  []int64
	prevStartMs     int64
}

func hasUsageCalendar(cal lists.Calendar) bool {
	return len(cal.DayStartsMs) > 0 || cal.TodayStartMs > 0 || cal.NowMs > 0
}

func clampUsageCustomOffsets(cal lists.Calendar, todayIdx int, rawStartMs, rawEndMs int64) (startOff, endOff int) {
	minOff := -(usageRetentionDays - 1)
	startOff = -6
	if rawStartMs > 0 {
		startOff = usage.SnapLocalDayOffset(cal, todayIdx, rawStartMs)
	}
	endOff = 0
	if rawEndMs > 0 {
		endOff = usage.SnapLocalDayOffset(cal, todayIdx, rawEndMs)
	}
	if endOff < startOff {
		endOff = startOff
	}
	if startOff < minOff {
		startOff = minOff
	}
	if endOff > 0 {
		endOff = 0
	}
	if endOff < startOff {
		startOff = endOff
	}
	return startOff, endOff
}

func resolveUsageWindow(cal lists.Calendar, preset v1.UsageRangePreset, rawCustomStartMs, rawCustomEndMs int64) resolvedUsageWindow {
	effectivePreset := preset
	if effectivePreset == v1.UsageRangePreset_USAGE_RANGE_PRESET_UNSPECIFIED {
		effectivePreset = v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS
	}
	tz := cal.Timezone
	if tz == "" {
		tz = "UTC"
	}
	out := resolvedUsageWindow{
		preset:          effectivePreset,
		timezone:        tz,
		tzOffsetMinutes: cal.UTCOffsetMinutes,
	}
	if !hasUsageCalendar(cal) {
		if effectivePreset == v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM {
			out.customStartMs = rawCustomStartMs
			out.customEndMs = rawCustomEndMs
		}
		return out
	}

	todayIdx := usage.CalendarTodayIndex(cal)
	out.minDayMs = usage.CalendarDayStart(cal, todayIdx, -(usageRetentionDays - 1))
	out.maxDayMs = usage.CalendarDayStart(cal, todayIdx, 0)

	var startOff, endOff int
	switch effectivePreset {
	case v1.UsageRangePreset_USAGE_RANGE_PRESET_TODAY:
		startOff, endOff = 0, 0
	case v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS:
		startOff, endOff = -29, 0
	case v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM:
		startOff, endOff = clampUsageCustomOffsets(cal, todayIdx, rawCustomStartMs, rawCustomEndMs)
	default:
		startOff, endOff = -6, 0
	}

	numDays := endOff - startOff + 1
	if numDays < 1 {
		numDays = 1
	}
	out.customStartMs = usage.CalendarDayStart(cal, todayIdx, startOff)
	out.customEndMs = usage.CalendarDayStart(cal, todayIdx, endOff)
	endExclMs := usage.CalendarDayStart(cal, todayIdx, endOff+1)

	var bounds []int64
	switch {
	case numDays <= 1:
		for cur := out.customStartMs; cur < endExclMs; cur += usageHourMs {
			bounds = append(bounds, cur)
		}
		bounds = append(bounds, endExclMs)
	case numDays <= 7:
		for d := startOff; d <= endOff; d++ {
			dayMs := usage.CalendarDayStart(cal, todayIdx, d)
			nextMs := usage.CalendarDayStart(cal, todayIdx, d+1)
			span := nextMs - dayMs
			for q := 0; q < 4; q++ {
				bounds = append(bounds, dayMs+int64(math.Round(float64(span*int64(q))/4.0)))
			}
		}
		bounds = append(bounds, endExclMs)
	default:
		for d := startOff; d <= endOff; d++ {
			bounds = append(bounds, usage.CalendarDayStart(cal, todayIdx, d))
		}
		bounds = append(bounds, endExclMs)
	}
	out.bucketBoundsMs = bounds
	out.prevStartMs = usage.CalendarDayStart(cal, todayIdx, startOff-numDays)
	return out
}

func usageCacheKey(machineID string, preset v1.UsageRangePreset, cStart, cEnd int64) screens.UsageCacheKey {
	if preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_UNSPECIFIED {
		preset = v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS
	}
	if preset != v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM {
		cStart, cEnd = 0, 0
	}
	return screens.UsageCacheKey{
		MachineID:     machineID,
		Preset:        preset,
		CustomStartMs: cStart,
		CustomEndMs:   cEnd,
	}
}

func (m *Model) ensureUsageEntry(key screens.UsageCacheKey) *screens.UsageSnapshotEntry {
	if m.state.UsageSnapshots == nil {
		m.state.UsageSnapshots = make(map[screens.UsageCacheKey]*screens.UsageSnapshotEntry)
	}
	entry := m.state.UsageSnapshots[key]
	if entry == nil {
		entry = &screens.UsageSnapshotEntry{}
		m.state.UsageSnapshots[key] = entry
	}
	return entry
}

func (m *Model) ensureUsageUI(machineID string) *screens.UsageUIState {
	if m.state.UsageUI == nil {
		m.state.UsageUI = make(map[string]*screens.UsageUIState)
	}
	ui := m.state.UsageUI[machineID]
	if ui == nil {
		ui = &screens.UsageUIState{
			SortBy: corev1.UsageSortColumn_USAGE_SORT_COLUMN_TOKENS,
		}
		m.state.UsageUI[machineID] = ui
	}
	return ui
}

func (c *Core) viewUsage(req *corev1.UsageScreenRequest) (*corev1.ViewModel, error) {
	effReq := &corev1.UsageScreenRequest{}
	if req != nil {
		effReq = proto.CloneOf(req)
	}
	cal := c.m.sync.Calendar()
	if effReq.Preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_UNSPECIFIED {
		if effReq.MachineId != "" && effReq.MachineId == c.m.activeUsageMachineID && c.m.state.UsageUI != nil {
			if ui := c.m.state.UsageUI[effReq.MachineId]; ui != nil && ui.ActivePreset != v1.UsageRangePreset_USAGE_RANGE_PRESET_UNSPECIFIED {
				effReq.Preset = ui.ActivePreset
				if effReq.Preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM {
					effReq.CustomStartMs = ui.CustomStartMs
					effReq.CustomEndMs = ui.CustomEndMs
				}
			}
		}
		if effReq.Preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_UNSPECIFIED {
			effReq.Preset = v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS
		}
	} else if effReq.Preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM && hasUsageCalendar(cal) {
		win := resolveUsageWindow(cal, effReq.Preset, effReq.CustomStartMs, effReq.CustomEndMs)
		effReq.CustomStartMs = win.customStartMs
		effReq.CustomEndMs = win.customEndMs
	}

	vm := screens.BuildUsageView(c.m.state, effReq)
	key := usageCacheKey(vm.MachineId, vm.Preset, effReq.CustomStartMs, effReq.CustomEndMs)
	vm.ShowSkeleton = c.m.usageSkeletonVisible && c.m.usageSkeletonKey == key && vm.Loading && !vm.HasAnyUsage
	if hasUsageCalendar(cal) {
		win := resolveUsageWindow(cal, vm.Preset, effReq.CustomStartMs, effReq.CustomEndMs)
		vm.MinDayMs = win.minDayMs
		vm.MaxDayMs = win.maxDayMs
		vm.CustomStartMs = win.customStartMs
		vm.CustomEndMs = win.customEndMs
		vm.CustomRangeText = usage.FormatCustomRange(vm.CustomStartMs, vm.CustomEndMs, cal)
	}
	return &corev1.ViewModel{
		View: &corev1.ViewModel_Usage{
			Usage: vm,
		},
	}, nil
}

func (c *Core) dispatchUsageUI(ctx *sync.StepContext, ev *corev1.SettingsEvent) []*corev1.Effect {
	switch k := ev.GetEvent().(type) {
	case *corev1.SettingsEvent_UsageScreenOpen:
		if k.UsageScreenOpen == nil || k.UsageScreenOpen.MachineId == "" {
			return nil
		}
		src := k.UsageScreenOpen
		switched := c.m.activeUsageMachineID != "" && c.m.activeUsageMachineID != src.MachineId
		for page := range c.m.waitingPages {
			if page.kind == pageUsage && page.id != src.MachineId {
				delete(c.m.waitingPages, page)
			}
		}
		if switched && c.m.state.UsageUI != nil {
			if prevUI := c.m.state.UsageUI[c.m.activeUsageMachineID]; prevUI != nil {
				prevUI.ActivePreset = v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS
				prevUI.CustomStartMs = 0
				prevUI.CustomEndMs = 0
			}
		}
		preset := src.Preset
		if preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_UNSPECIFIED {
			preset = v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS
		}
		cal := c.m.sync.Calendar()
		win := resolveUsageWindow(cal, preset, src.CustomStartMs, src.CustomEndMs)

		u := &corev1.UsageScreenOpenEvent{
			MachineId:  src.MachineId,
			Preset:     win.preset,
			ApplyFocus: src.ApplyFocus,
			FocusAgent: src.FocusAgent,
			FocusModel: src.FocusModel,
		}
		if win.preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM {
			u.CustomStartMs = win.customStartMs
			u.CustomEndMs = win.customEndMs
		}
		if c.m.lastUsageParams == nil {
			c.m.lastUsageParams = make(map[string]*corev1.UsageScreenOpenEvent)
		}
		c.m.lastUsageParams[u.MachineId] = u
		c.m.activeUsageMachineID = u.MachineId
		ui := c.m.ensureUsageUI(u.MachineId)
		ui.ActivePreset = u.Preset
		ui.CustomStartMs = u.CustomStartMs
		ui.CustomEndMs = u.CustomEndMs
		ui.HasScrub = false
		if u.ApplyFocus {
			ui.SortBy = corev1.UsageSortColumn_USAGE_SORT_COLUMN_TOKENS
			if u.FocusAgent != v1.Agent_AGENT_UNSPECIFIED && u.FocusModel != "" {
				ui.SelectedSeriesKey = usage.SeriesKey(u.FocusAgent, u.FocusModel)
				ui.HasSelectionOverride = true
			} else if u.FocusAgent == v1.Agent_AGENT_UNSPECIFIED && u.FocusModel == "" {
				ui.SelectedSeriesKey = ""
				ui.HasSelectionOverride = true
			} else {
				ui.SelectedSeriesKey = ""
				ui.HasSelectionOverride = false
			}
		}
		c.m.usageActive = true
		var effects []*corev1.Effect
		c.maybeHydrateUsageCache(u.MachineId, &effects)
		c.readForPage(ctx, openedPage{pageUsage, u.MachineId})
		c.m.usageDirty = true
		return effects

	case *corev1.SettingsEvent_UsageScreenClose:
		mid := ""
		if k.UsageScreenClose != nil {
			mid = k.UsageScreenClose.MachineId
		}
		if mid != "" {
			delete(c.m.waitingPages, openedPage{pageUsage, mid})
		}
		if mid == "" || mid == c.m.activeUsageMachineID {
			c.m.usageActive = false
			c.m.usageSkeletonVisible = false
			c.m.usageSkeletonKey = screens.UsageCacheKey{}
			delete(c.m.waitingPages, openedPage{pageUsage, c.m.activeUsageMachineID})
		}

	case *corev1.SettingsEvent_UsageScreenRetry:
		if k.UsageScreenRetry == nil || k.UsageScreenRetry.MachineId == "" {
			return nil
		}
		id := k.UsageScreenRetry.MachineId
		c.m.usageActive = true
		params := c.m.lastUsageParams[id]
		if cal := c.m.sync.Calendar(); hasUsageCalendar(cal) && params.GetPreset() == v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM {
			win := resolveUsageWindow(cal, params.Preset, params.CustomStartMs, params.CustomEndMs)
			refreshed := proto.CloneOf(params)
			refreshed.CustomStartMs = win.customStartMs
			refreshed.CustomEndMs = win.customEndMs
			c.m.lastUsageParams[id] = refreshed
		}
		c.readForPage(ctx, openedPage{pageUsage, id})
		c.m.usageDirty = true

	case *corev1.SettingsEvent_UsageScreenSelectSort:
		if k.UsageScreenSelectSort == nil || k.UsageScreenSelectSort.MachineId == "" {
			return nil
		}
		ui := c.m.ensureUsageUI(k.UsageScreenSelectSort.MachineId)
		sortBy := k.UsageScreenSelectSort.SortBy
		if sortBy == corev1.UsageSortColumn_USAGE_SORT_COLUMN_UNSPECIFIED {
			sortBy = corev1.UsageSortColumn_USAGE_SORT_COLUMN_TOKENS
		}
		ui.SortBy = sortBy
		c.m.usageActive = true
		c.m.usageDirty = true

	case *corev1.SettingsEvent_UsageScreenSelectSeries:
		if k.UsageScreenSelectSeries == nil || k.UsageScreenSelectSeries.MachineId == "" {
			return nil
		}
		sel := k.UsageScreenSelectSeries
		ui := c.m.ensureUsageUI(sel.MachineId)
		ui.HasSelectionOverride = true
		ui.HasScrub = false
		if sel.Toggle && ui.SelectedSeriesKey == sel.SeriesKey {
			ui.SelectedSeriesKey = ""
		} else {
			ui.SelectedSeriesKey = sel.SeriesKey
		}
		c.m.usageActive = true
		c.m.usageDirty = true

	case *corev1.SettingsEvent_UsageScreenScrub:
		if k.UsageScreenScrub == nil || k.UsageScreenScrub.MachineId == "" {
			return nil
		}
		sc := k.UsageScreenScrub
		ui := c.m.ensureUsageUI(sc.MachineId)
		if sc.Clear {
			ui.HasScrub = false
		} else {
			ui.HasScrub = true
			ui.ScrubBucketIndex = sc.BucketIndex
		}
		c.m.usageActive = true
		c.m.usageDirty = true

	case *corev1.SettingsEvent_UsageCacheLoaded:
		if k.UsageCacheLoaded == nil || k.UsageCacheLoaded.MachineId == "" {
			return nil
		}
		if !c.m.sync.CanUseMachineCache(k.UsageCacheLoaded.MachineId) {
			return []*corev1.Effect{{
				Domain: &corev1.Effect_Storage{Storage: &corev1.StorageEffect{Effect: &corev1.StorageEffect_UsageCacheRequest{
					UsageCacheRequest: &corev1.UsageCacheRequestEffect{
						MachineId:   k.UsageCacheLoaded.MachineId,
						DeleteCache: true,
					},
				}}},
			}}
		}
		if len(k.UsageCacheLoaded.RawSnapshot) == 0 {
			return nil
		}
		var parsed v1.UsageStatsResponse
		if proto.Unmarshal(k.UsageCacheLoaded.RawSnapshot, &parsed) != nil {
			return nil
		}
		snap := &parsed
		preset := snap.Preset
		if preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_UNSPECIFIED {
			preset = k.UsageCacheLoaded.Preset
		}
		key := usageCacheKey(k.UsageCacheLoaded.MachineId, preset, 0, 0)
		entry := c.m.ensureUsageEntry(key)
		entry.Cached = proto.CloneOf(snap)
		entry.CachedAtMs = snap.GeneratedAtMs
		c.m.stateDirty |= domUsageSnapshots

	case *corev1.SettingsEvent_UsageCacheWritten:
		if k.UsageCacheWritten == nil || k.UsageCacheWritten.MachineId == "" {
			return nil
		}
		mid := k.UsageCacheWritten.MachineId
		if !c.m.sync.CanUseMachineCache(mid) {
			c.forgetUsageMachine(mid)
			return []*corev1.Effect{{
				Domain: &corev1.Effect_Storage{Storage: &corev1.StorageEffect{Effect: &corev1.StorageEffect_UsageCacheRequest{
					UsageCacheRequest: &corev1.UsageCacheRequestEffect{
						MachineId:   mid,
						DeleteCache: true,
					},
				}}},
			}}
		}
	}
	return nil
}

func (c *Core) maybeHydrateUsageCache(machineID string, effects *[]*corev1.Effect) {
	if machineID == "" || effects == nil || !c.m.sync.CanUseMachineCache(machineID) {
		return
	}
	if c.m.usageCacheRequested == nil {
		c.m.usageCacheRequested = make(map[string]bool)
	}
	if c.m.usageCacheRequested[machineID] {
		return
	}
	c.m.usageCacheRequested[machineID] = true
	*effects = append(*effects, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_UsageCacheRequest{
		UsageCacheRequest: &corev1.UsageCacheRequestEffect{
			MachineId:   machineID,
			DeleteCache: false,
		},
	}}),
	)
}

func (c *Core) forgetUsageMachine(machineID string) {
	if machineID == "" {
		return
	}
	delete(c.m.usageCacheRequested, machineID)
	removed := false
	for k := range c.m.state.UsageSnapshots {
		if k.MachineID == machineID {
			delete(c.m.state.UsageSnapshots, k)
			removed = true
		}
	}
	if removed {
		c.m.stateDirty |= domUsageSnapshots
	}
	for k := range c.m.lastUsageFetchedMs {
		if k.MachineID == machineID {
			delete(c.m.lastUsageFetchedMs, k)
		}
	}
}

func (c *Core) maybeFetchUsage(ctx *sync.StepContext, machineID string, preset v1.UsageRangePreset) {
	if machineID == "" || preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM {
		return
	}
	if preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_UNSPECIFIED {
		preset = v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS
	}
	mac := c.m.findMachine(machineID)
	if !lists.MachineReachable(mac) || mac.Meta == nil || mac.Meta.Capabilities == nil || !mac.Meta.Capabilities.UsageStats {
		return
	}
	key := usageCacheKey(machineID, preset, 0, 0)
	entry := c.m.ensureUsageEntry(key)
	if entry.Loading {
		return
	}
	nowMs := c.m.sync.NowMs()
	if last := c.m.lastUsageFetchedMs[key]; last > 0 && nowMs > 0 && nowMs-last < usageStaleMs {
		return
	}
	c.fetchUsage(ctx, machineID, preset, 0, 0)
}

func (c *Core) fetchUsage(ctx *sync.StepContext, machineID string, preset v1.UsageRangePreset, cStart, cEnd int64) {
	if machineID == "" {
		return
	}
	if preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_UNSPECIFIED {
		preset = v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS
	}
	mac := c.m.findMachine(machineID)
	if !lists.MachineReachable(mac) || mac.Meta == nil || mac.Meta.Capabilities == nil || !mac.Meta.Capabilities.UsageStats {
		return
	}
	key := usageCacheKey(machineID, preset, cStart, cEnd)
	entry := c.m.ensureUsageEntry(key)

	req := &v1.GetUsageStatsRequest{
		Preset:        preset,
		CustomStartMs: key.CustomStartMs,
		CustomEndMs:   key.CustomEndMs,
	}
	if cal := c.m.sync.Calendar(); hasUsageCalendar(cal) {
		win := resolveUsageWindow(cal, preset, key.CustomStartMs, key.CustomEndMs)
		req.Timezone = win.timezone
		req.TzOffsetMinutes = win.tzOffsetMinutes
		if len(win.bucketBoundsMs) > 0 {
			req.BucketBoundsMs = slices.Clone(win.bucketBoundsMs)
		}
		req.PrevStartMs = win.prevStartMs
	}

	reqID, ok := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
		MachineID: machineID,
		Command: &v1.Command{
			Kind: &v1.Command_GetUsageStats{
				GetUsageStats: req,
			},
		},
	})
	if !ok {
		if entry.Loading {
			entry.Loading = false
			c.m.stateDirty |= domUsageSnapshots
		}
		entry.ActiveReqID = ""
		return
	}
	entry.Loading = true
	entry.ActiveReqID = reqID
	entry.Error = ""
	entry.ErrorText = nil
	c.m.stateDirty |= domUsageSnapshots
	if reqID != "" {
		c.m.pendingCmdMeta[reqID] = cmdMeta{
			kind:      cmdKindGetUsageStats,
			machineID: machineID,
			usageKey:  key,
		}
	}
}

func (c *Core) onUsageStatsSettled(sc sync.SettledCommand, meta cmdMeta, dirty *sync.DirtyFlags) []*corev1.Effect {
	entry := c.m.ensureUsageEntry(meta.usageKey)
	if entry.ActiveReqID != "" && sc.RequestID != "" && entry.ActiveReqID != sc.RequestID {
		return nil
	}
	entry.Loading = false
	entry.ActiveReqID = ""

	var out []*corev1.Effect
	nowMs := c.m.sync.NowMs()

	if sc.Category == outcome.Executed && sc.ErrorCode == "" && sc.Result != nil && sc.Result.GetUsageStats() != nil {
		resp := proto.CloneOf(sc.Result.GetUsageStats())
		entry.Live = resp
		entry.LiveAtMs = nowMs
		entry.Error = ""
		entry.ErrorText = nil
		if c.m.lastUsageFetchedMs == nil {
			c.m.lastUsageFetchedMs = make(map[screens.UsageCacheKey]int64)
		}
		c.m.lastUsageFetchedMs[meta.usageKey] = nowMs

		if meta.usageKey.Preset != v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM && c.m.sync.CanUseMachineCache(meta.machineID) {
			entry.Cached = proto.CloneOf(resp)
			entry.CachedAtMs = resp.GeneratedAtMs
			if entry.CachedAtMs == 0 {
				entry.CachedAtMs = nowMs
			}
			eff := &corev1.UsageCacheWriteEffect{
				MachineId:   meta.machineID,
				Preset:      resp.Preset,
				RawSnapshot: mustMarshal(resp),
			}
			out = append(out, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_UsageCacheWrite{UsageCacheWrite: eff}}))
		}

		if meta.usageKey.Preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS && len(usage.ActiveSeries(resp)) == 0 {
			c.runSyncStep(&out, dirty, func(ctx *sync.StepContext) {
				c.maybeFetchUsage(ctx, meta.machineID, v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS)
			})
		}
	} else if !c.m.canAsk(meta.machineID) {
		// Not an answer: an open page asks again once the computer can be reached.
		if c.m.usageActive && c.m.activeUsageMachineID == meta.machineID {
			c.m.waitingPages[openedPage{pageUsage, meta.machineID}] = true
		}
	} else {
		entry.ErrorText = screens.ReasonText(sc.ErrorReason)
		entry.Error = sc.ErrorCode
		if entry.Error == "" && entry.ErrorText == nil {
			entry.Error = "failed"
		}
	}

	c.m.stateDirty |= domUsageSnapshots
	return out
}
