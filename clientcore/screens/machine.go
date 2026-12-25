package screens

import (
	"slices"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/machine"
	"github.com/Lewin671/remote-agent/clientcore/domain/quota"
	"github.com/Lewin671/remote-agent/clientcore/domain/usage"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// MachinePollFeed holds the runtime polling state machine for one computer's MachineStatus telemetry.
type MachinePollFeed struct {
	State        corev1.MachinePollState
	Mode         corev1.MachinePollMode
	Visible      bool
	Polling      bool
	Busy         bool
	Generation   uint64
	ActiveReqID  string
	StartedMs    int64
	Failures     int
	Last         *v1.MachineStatus
	ReceivedAtMs int64
	CurveSinceMs int64
	Playback     machine.PlaybackBuffer

	Tab          corev1.MachineUsageTab
	MainMetric   corev1.MachineChartKind
	SessionOrder []string
	ProcessOrder []string
	HasScrubCPU  bool
	ScrubCPU     int32
	HasScrubMem  bool
	ScrubMem     int32
}

func findMachineByID(st *State, machineID string) *lists.Machine {
	if st == nil || machineID == "" {
		return nil
	}
	for _, m := range st.World.Machines {
		if m != nil && m.ID == machineID {
			return m
		}
	}
	return nil
}

// EffectiveMachinePollState computes the displayed MachinePollState for m and feed.
func EffectiveMachinePollState(m *lists.Machine, feed *MachinePollFeed) corev1.MachinePollState {
	if m == nil {
		return corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE
	}
	pollState := corev1.MachinePollState_MACHINE_POLL_STATE_LOADING
	var last *v1.MachineStatus
	if feed != nil {
		last = feed.Last
		if feed.State != corev1.MachinePollState_MACHINE_POLL_STATE_UNSPECIFIED {
			pollState = feed.State
		}
	}
	supported := m.Meta != nil && m.Meta.Capabilities != nil && m.Meta.Capabilities.MachineStatus
	online := lists.MachineReachable(m)
	if !online || !supported {
		if last != nil {
			return corev1.MachinePollState_MACHINE_POLL_STATE_STALE
		}
		return corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE
	}
	return pollState
}

// BuildMachineStatus renders the MachineStatus screen ViewModel.
func BuildMachineStatus(st *State, feed *MachinePollFeed, machineID string) *corev1.MachineStatusViewModel {
	m := findMachineByID(st, machineID)
	mainMetric := corev1.MachineChartKind_MACHINE_CHART_KIND_CPU
	if feed != nil && feed.MainMetric == corev1.MachineChartKind_MACHINE_CHART_KIND_MEMORY {
		mainMetric = corev1.MachineChartKind_MACHINE_CHART_KIND_MEMORY
	}
	vm := &corev1.MachineStatusViewModel{
		MachineId:  machineID,
		MainMetric: mainMetric,
	}
	if m == nil {
		vm.MachineName = machine.ShortID(machineID)
		if waitingForMachineList(st) {
			vm.PollState = corev1.MachinePollState_MACHINE_POLL_STATE_LOADING
			vm.ScreenState = corev1.MachineStatusScreenState_MACHINE_STATUS_SCREEN_STATE_LOADING
			vm.StatusDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
			vm.StatusBadge = text.Msg(text.KeyMachineStatusLoading)
			vm.UnavailableTitle = text.Msg(text.KeyCommonLoading)
		} else {
			vm.PollState = corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE
			vm.ScreenState = corev1.MachineStatusScreenState_MACHINE_STATUS_SCREEN_STATE_UNAVAILABLE
			vm.StatusDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
			vm.StatusBadge = text.Msg(text.KeySettingsOffline)
			vm.UnavailableTitle = text.Msg(text.KeyMachineStatusUnavailable)
		}
		vm.Rings = machine.BuildRings(false, nil)
		vm.Cpu = machine.BuildCpuSection(nil, machine.BuildChart(nil, false, 0, false, 0, false))
		vm.Memory = machine.BuildMemorySection(nil, machine.BuildChart(nil, false, 0, true, 0, false))
		vm.Disk = machine.BuildDiskSection(nil)
		vm.TopUsage = &corev1.MachineTopUsageSection{SelectedTab: corev1.MachineUsageTab_MACHINE_USAGE_TAB_SESSIONS}
		return vm
	}

	m, _ = shownMachine(st, m)
	vm.Found = true
	vm.MachineName = lists.MachineName(m, machineID)
	supported := m.Meta != nil && m.Meta.Capabilities != nil && m.Meta.Capabilities.MachineStatus
	online := lists.MachineReachable(m)

	var last *v1.MachineStatus
	var receivedAt, curveSince int64
	tab := corev1.MachineUsageTab_MACHINE_USAGE_TAB_SESSIONS
	var scrubCPUIdx, scrubMemIdx int32
	var hasScrubCPU, hasScrubMem bool
	var prevOrder []string
	if feed != nil {
		last = feed.Last
		receivedAt = feed.ReceivedAtMs
		curveSince = feed.CurveSinceMs
		if feed.Tab != corev1.MachineUsageTab_MACHINE_USAGE_TAB_UNSPECIFIED {
			tab = feed.Tab
		}
		scrubCPUIdx = feed.ScrubCPU
		hasScrubCPU = feed.HasScrubCPU
		scrubMemIdx = feed.ScrubMem
		hasScrubMem = feed.HasScrubMem
		if tab == corev1.MachineUsageTab_MACHINE_USAGE_TAB_PROCESSES {
			prevOrder = feed.ProcessOrder
		} else {
			prevOrder = feed.SessionOrder
		}
	}

	pollState := EffectiveMachinePollState(m, feed)
	vm.PollState = pollState

	switch pollState {
	case corev1.MachinePollState_MACHINE_POLL_STATE_LIVE:
		vm.StatusDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GREEN_LIVE
		vm.StatusBadge = text.Msg(text.KeyMachineStatusLive)
	case corev1.MachinePollState_MACHINE_POLL_STATE_STALE:
		vm.Dim = true
		vm.StatusDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_ORANGE_STATIC
		vm.StatusBadge = machine.StaleAge(receivedAt, st.Cal.NowMs)
	case corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE:
		// The middle of the page says that the status cannot be read; the line under the name says how the computer is.
		vm.StatusDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
		vm.StatusBadge = text.Msg(text.KeySettingsOffline)
		if online {
			vm.StatusDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GREEN_LIVE
			vm.StatusBadge = text.Msg(text.KeyCommonOnline)
		}
		vm.UnavailableTitle = text.Msg(text.KeyMachineStatusUnavailable)
		vm.ShowRetry = online && supported
	default:
		vm.StatusDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
		vm.StatusBadge = text.Msg(text.KeyMachineStatusLoading)
	}

	chartVisible := pollState == corev1.MachinePollState_MACHINE_POLL_STATE_LIVE && last != nil
	hasDisplayData := (pollState == corev1.MachinePollState_MACHINE_POLL_STATE_LIVE || pollState == corev1.MachinePollState_MACHINE_POLL_STATE_STALE) && last != nil

	var shown *v1.MachineStatus
	if hasDisplayData {
		shown = last
	}

	cpuChart := machine.BuildChart(shown, chartVisible, curveSince, false, scrubCPUIdx, hasScrubCPU)
	memChart := machine.BuildChart(shown, chartVisible, curveSince, true, scrubMemIdx, hasScrubMem)
	if feed != nil {
		if offsetMs, ok := feed.Playback.Offset(); ok {
			if cpuChart.Visible {
				cpuChart.PlaybackOffsetMs = offsetMs
				cpuChart.HasPlaybackOffset = true
			}
			if memChart.Visible {
				memChart.PlaybackOffsetMs = offsetMs
				memChart.HasPlaybackOffset = true
			}
		}
	}

	vm.Rings = machine.BuildRings(hasDisplayData, shown)
	vm.Cpu = machine.BuildCpuSection(shown, cpuChart)
	vm.Memory = machine.BuildMemorySection(shown, memChart)
	vm.Disk = machine.BuildDiskSection(shown)
	vm.UptimeText, vm.BatteryText = machine.BuildFooterParts(shown)

	switch {
	case vm.Cpu.HasValue || vm.Memory.HasValue || vm.Disk.HasValue:
		vm.ScreenState = corev1.MachineStatusScreenState_MACHINE_STATUS_SCREEN_STATE_READY
	case !supported || pollState == corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE:
		vm.ScreenState = corev1.MachineStatusScreenState_MACHINE_STATUS_SCREEN_STATE_UNAVAILABLE
	default:
		vm.ScreenState = corev1.MachineStatusScreenState_MACHINE_STATUS_SCREEN_STATE_LOADING
	}
	activeChart := cpuChart
	if mainMetric == corev1.MachineChartKind_MACHINE_CHART_KIND_MEMORY {
		activeChart = memChart
	}
	if activeChart.HasScrub && activeChart.ScrubAge != nil {
		vm.StatusBadge = activeChart.ScrubAge
	}

	top := &corev1.MachineTopUsageSection{SelectedTab: tab}
	if hasDisplayData {
		sessByID := make(map[string]*lists.Session, len(st.World.Sessions))
		for _, s := range st.World.Sessions {
			if s != nil {
				sessByID[s.ID] = s
			}
		}
		var raw []*v1.ResourceUsage
		sessionsTab := tab != corev1.MachineUsageTab_MACHINE_USAGE_TAB_PROCESSES
		if sessionsTab {
			raw = shown.Sessions
		} else {
			raw = shown.Processes
		}
		rows, nextOrder := machine.BuildUsageRows(prevOrder, raw, sessionsTab, mainMetric, sessByID, st.Cal)
		top.Rows = rows
		if feed != nil {
			if sessionsTab {
				feed.SessionOrder = nextOrder
			} else {
				feed.ProcessOrder = nextOrder
			}
		}
		if len(rows) == 0 {
			top.EmptyText = text.Msg(text.KeyMachineStatusNoRunningSessions)
		}
	}
	vm.TopUsage = top
	vm.ModelUsage = buildMachineModelUsagePreview(st, m)
	return vm
}

func buildMachineModelUsagePreview(st *State, m *lists.Machine) *corev1.MachineModelUsagePreview {
	if st == nil || m == nil || m.Meta == nil || m.Meta.Capabilities == nil || !m.Meta.Capabilities.UsageStats {
		return nil
	}
	online := lists.MachineReachable(m)
	preview := &corev1.MachineModelUsagePreview{
		Supported: true,
	}

	snap7, cachedOffline7, cachedAt7, loading7 := lookupUsageSnapshot(st, m.ID, v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS, 0, 0, online)
	active7 := filterDisabledSeries(m.Meta, usage.ActiveSeries(snap7))
	selected := active7
	usedSnap := snap7
	cachedOffline := cachedOffline7
	cachedAt := cachedAt7
	loading := loading7

	if len(selected) == 0 {
		snap30, cachedOffline30, cachedAt30, loading30 := lookupUsageSnapshot(st, m.ID, v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS, 0, 0, online)
		active30 := filterDisabledSeries(m.Meta, usage.ActiveSeries(snap30))
		if len(active30) > 0 {
			selected = active30
			usedSnap = snap30
			preview.FallbackThirtyDays = true
			cachedOffline = cachedOffline30
			cachedAt = cachedAt30
		}
		loading = loading || loading30
	}

	var availCount int
	var unavailNames []string
	if usedSnap != nil {
		disabled := lists.MachineDisabledSet(m.Meta)
		for _, src := range usedSnap.Sources {
			if src == nil || (disabled != nil && disabled[lists.EffectiveAgent(src.Agent)]) {
				continue
			}
			if src.State == v1.UsageSourceState_USAGE_SOURCE_STATE_UNAVAILABLE {
				unavailNames = append(unavailNames, lists.AgentInfo(src.Agent).Name)
			} else {
				availCount++
			}
		}
	}

	preview.Loading = loading && len(selected) == 0
	preview.CachedOffline = cachedOffline
	preview.CachedAtMs = cachedAt
	if usedSnap != nil {
		preview.Backfilling = usedSnap.Backfilling
	}

	if availCount == 0 && len(unavailNames) > 0 && len(selected) == 0 {
		preview.EmptyText = text.Msg(text.KeyMachineStatusModelUsageOnlyUnavailable)
		return preview
	}

	if preview.FallbackThirtyDays {
		preview.WindowLabel = text.Msg(text.KeyUsageEntryLast30D)
	} else {
		preview.WindowLabel = text.Msg(text.KeyUsageEntryLast7D)
	}

	if len(selected) == 0 {
		if !preview.Loading {
			preview.EmptyText = text.Msg(text.KeyMachineStatusModelUsageEmpty)
		}
	} else {
		preview.HasData = true
		limit := len(selected)
		if limit > 4 {
			limit = 4
		}
		for _, s := range selected[:limit] {
			eff := lists.EffectiveAgent(s.Agent)
			agentName := lists.AgentInfo(eff).Name
			tot := usage.TotalTokens(s.Current)
			fewSpeed := s.Current.SpeedRequestCount > 0 && s.Current.SpeedRequestCount < usage.MinTrendRequests
			var hitPart *corev1.Text
			if s.Current.HasCacheHitRate {
				hitPart = text.Msg(text.KeyUsageEntryCachePct, text.Str("pct", usage.FormatCacheHit(s.Current.CacheHitRate)))
			}
			var metaText *corev1.Text
			if s.Current.HasSpeed {
				speedPart := text.JoinLiteral(" ", text.Plain(usage.FormatSpeedValue(s.Current.SpeedP50)), text.Msg(text.KeyUsageKpiUnitToks))
				reqsPart := text.Msg(text.KeyUsageEntryReqs, text.Int("count", int64(s.Current.UsageRequestCount)))
				metaText = text.JoinLiteral(" · ", hitPart, speedPart, reqsPart, preview.WindowLabel)
			} else if fewSpeed {
				detail := hitPart
				if detail == nil {
					detail = preview.WindowLabel
				}
				metaText = text.Msg(text.KeyUsageEntryFewSamples, text.ArgText("detail", detail), text.Int("count", int64(s.Current.SpeedRequestCount)))
			} else {
				detail := hitPart
				if detail == nil {
					detail = preview.WindowLabel
				}
				metaText = text.Msg(text.KeyUsageEntryNoSpeed, text.ArgText("detail", detail))
			}
			preview.Rows = append(preview.Rows, &corev1.MachineModelUsageRow{
				Agent:             eff,
				AgentName:         agentName,
				Model:             s.Model,
				TotalTokens:       tot,
				HasCacheHit:       s.Current.HasCacheHitRate,
				CacheHitRate:      s.Current.CacheHitRate,
				HasSpeed:          s.Current.HasSpeed,
				SpeedP50:          s.Current.SpeedP50,
				UsageRequestCount: s.Current.UsageRequestCount,
				SpeedRequestCount: s.Current.SpeedRequestCount,
				FewSpeedSamples:   fewSpeed,
				TitleText:         text.Plain(agentName + " · " + s.Model),
				TotalTokensText:   usage.FormatTokensText(tot, st.UILocale),
				MetaText:          metaText,
			})
		}
	}

	if len(unavailNames) > 0 && availCount > 0 {
		preview.UnsupportedFootnote = text.Msg(text.KeyMachineStatusModelUsageMixedUnavailable, text.Str("agents", strings.Join(unavailNames, ", ")))
	}
	return preview
}

func filterDisabledSeries(meta *v1.MachineMeta, in []*v1.UsageSeries) []*v1.UsageSeries {
	if meta == nil || len(meta.DisabledAgents) == 0 {
		return in
	}
	disabled := lists.MachineDisabledSet(meta)
	if len(disabled) == 0 {
		return in
	}
	out := make([]*v1.UsageSeries, 0, len(in))
	for _, s := range in {
		if s != nil && !disabled[lists.EffectiveAgent(s.Agent)] {
			out = append(out, s)
		}
	}
	return out
}

func lookupUsageSnapshot(st *State, machineID string, preset v1.UsageRangePreset, cStart, cEnd int64, online bool) (snap *v1.UsageStatsResponse, cachedOffline bool, cachedAtMs int64, loading bool) {
	if st == nil || st.UsageSnapshots == nil || machineID == "" {
		return nil, false, 0, false
	}
	if preset != v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM {
		cStart, cEnd = 0, 0
	}
	entry := st.UsageSnapshots[UsageCacheKey{
		MachineID:     machineID,
		Preset:        preset,
		CustomStartMs: cStart,
		CustomEndMs:   cEnd,
	}]
	// A page that opens before the connection is there asks as soon as it is.
	connecting := online && (st.World.Connection != lists.ConnConnected || st.ReachabilityUnknown)
	if entry == nil {
		return nil, false, 0, connecting
	}
	loading = entry.Loading || connecting && entry.Live == nil
	if online {
		if entry.Live != nil {
			return entry.Live, false, entry.LiveAtMs, loading
		}
		if entry.Cached != nil {
			return entry.Cached, false, entry.CachedAtMs, loading
		}
		return nil, false, 0, loading
	}
	if entry.Live != nil {
		ts := entry.LiveAtMs
		if ts == 0 {
			ts = entry.Live.GeneratedAtMs
		}
		return entry.Live, true, ts, false
	}
	if entry.Cached != nil {
		ts := entry.CachedAtMs
		if ts == 0 {
			ts = entry.Cached.GeneratedAtMs
		}
		return entry.Cached, true, ts, false
	}
	return nil, false, 0, false
}

// Keep slices import used for future preview filters.
var _ = slices.Contains[[]v1.Agent]

// BuildQuota renders the per-machine Account Quota screen ViewModel.
func BuildQuota(st *State, syncView *world.SyncState, machineID string, filterAgent v1.Agent) *corev1.QuotaViewModel {
	if syncView == nil {
		syncView = &world.SyncState{}
	}
	m := findMachineByID(st, machineID)
	removed := st.Removed || syncView.Removed
	unlinked := removed || syncView.Unlinked || lists.WorldUnlinked(&st.World)
	vm := &corev1.QuotaViewModel{
		MachineId:  machineID,
		FooterNote: text.Msg(text.KeySettingsTimesAreShownInBeijingTimeQuotasBelongTo),
	}
	if m == nil {
		vm.MachineName = machine.ShortID(machineID)
		switch {
		case removed:
			vm.EmptyText = text.Msg(text.KeySettingsThisDeviceWasRemovedFromTheAccount)
		case !unlinked && waitingForMachineList(st):
			vm.Loading = true
			vm.EmptyText = text.Msg(text.KeyCommonLoading)
		default:
			vm.EmptyText = text.Msg(text.KeySettingsDeviceNotFound)
		}
		return vm
	}

	m, connecting := shownMachine(st, m)
	vm.Found = true
	vm.MachineName = lists.MachineName(m, machineID)
	reachable := lists.MachineReachable(m)
	connText := text.Msg(text.KeySettingsOffline)
	if connecting {
		connText = text.Msg(text.KeyConnectionConnectingConnCheck)
	} else if reachable {
		connText = text.Msg(text.KeyCommonOnline)
	}
	vm.Subtitle = text.JoinLiteral(" · ", text.Plain(vm.MachineName), connText)

	if !reachable {
		vm.OfflineNotice = text.Msg(text.KeySettingsComputerOfflineShowingTheLastReading)
	}
	if m.Meta == nil || (len(m.Meta.Agents) == 0 && len(m.Meta.Quotas) == 0) {
		vm.EmptyText = text.Msg(text.KeyQuotaQuotaNotAvailableYet)
		return vm
	}

	vm.Sections = quota.BuildCliSections(m, filterAgent, st.Cal.NowMs)
	vm.Banner = quota.Banner([]*lists.Machine{m}, st.Cal.NowMs)
	return vm
}
