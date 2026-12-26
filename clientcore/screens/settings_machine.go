package screens

import (
	"math"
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

func cliSwitchVisibility(hasCap bool, installedCount, versionCount int) (showSection, showSheetToggle bool) {
	showSection = hasCap && installedCount >= 2
	return showSection, showSection && versionCount >= 2
}

// BuildMachineSettings builds the per-machine details & daemon configuration ViewModel.
func BuildMachineSettings(st *State, syncView *world.SyncState, extra *SettingsExtra, machineID string) *corev1.MachineSettingsViewModel {
	if extra == nil {
		extra = NewSettingsExtra()
	}
	if syncView == nil {
		syncView = &world.SyncState{}
	}
	m := findMachine(st, machineID)
	removed := st.Removed || syncView.Removed
	unlinked := removed || syncView.Unlinked || lists.WorldUnlinked(&st.World)
	isMgr := isAccountManager(st, syncView)
	authID := syncView.AuthorityDeviceID
	onlineWorld := st.World.Connection == lists.ConnConnected

	vm := &corev1.MachineSettingsViewModel{
		MachineId: machineID,
		IsManager: isMgr,
	}
	actionView := buildDeviceActionView(extra.DeviceAction, machineID)
	if m == nil {
		vm.Name = machine.ShortID(machineID)
		vm.ShortId = machine.ShortMachineID(machineID)
		if actionView != nil {
			vm.Management = &corev1.DeviceManagementActionsView{Action: actionView}
		}
		vm.Loading = !unlinked && waitingForMachineList(st)
		vm.OfflineOrMismatchBanner = noMachineText(st, vm.Loading, text.KeySettingsDeviceNotFound)
		return vm
	}

	m, connecting := shownMachine(st, m)
	vm.Found = true
	vm.Name = lists.MachineName(m, machineID)
	vm.ShortId = machine.ShortMachineID(machineID)
	vm.Member = !m.Archived && !removed
	vm.Online = lists.MachineReachable(m)
	if !connecting {
		vm.ProtocolMismatch = lists.ProtocolMismatchDirection(m, st.World.ClientVersion)
	}
	vm.Editable = vm.Member && vm.Online && !connecting && !unlinked && vm.ProtocolMismatch == 0

	if !vm.Member {
		vm.RemovedBanner = text.Msg(text.KeySettingsThisDeviceWasRemovedFromTheAccount)
	} else if !vm.Online {
		vm.OfflineOrMismatchBanner = text.Msg(text.KeySettingsComputerSettingsOffline, text.Str("name", vm.Name))
	} else if vm.ProtocolMismatch < 0 {
		vm.OfflineOrMismatchBanner = text.Msg(text.KeySettingsMachineSubVersionMismatch)
	} else if vm.ProtocolMismatch > 0 {
		vm.OfflineOrMismatchBanner = text.Msg(text.KeySettingsMachineSubVersionMismatchClient)
	}

	// Top bar dot + subtitle
	var statusWord *corev1.Text
	switch {
	case !vm.Member:
		vm.HeaderDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
		statusWord = text.Msg(text.KeySettingsStatusRemoved)
	case vm.ProtocolMismatch != 0:
		vm.HeaderDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_ORANGE_STATIC
		statusWord = text.Msg(text.KeySettingsStatusNeedsUpdate)
	case connecting:
		vm.HeaderDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
		statusWord = text.Msg(text.KeyConnectionConnectingConnCheck)
	case vm.Online:
		vm.HeaderDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GREEN_LIVE
		statusWord = text.Msg(text.KeyCommonOnline)
	default:
		vm.HeaderDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
		statusWord = text.Msg(text.KeySettingsOffline)
	}
	if !vm.Member {
		vm.HeaderSubtitle = text.Msg(
			text.KeySettingsHeaderSubtitlePair,
			text.ArgText("left", statusWord),
			text.ArgText("right", text.Msg(text.KeySettingsMachineSubRemoved)),
		)
	} else {
		var subParts []*corev1.Text
		subParts = append(subParts, statusWord)
		if !vm.Online && m.LastSeenMs > 0 {
			if rel := formatRelativeTime(m.LastSeenMs, st.Cal); rel != nil {
				subParts = append(subParts, rel)
			}
		}
		if m.Meta != nil && m.Meta.DaemonVersion != "" {
			subParts = append(subParts, text.Msg(text.KeySettingsDaemonVersionTag, text.Str("version", m.Meta.DaemonVersion)))
		}
		vm.HeaderSubtitle = text.JoinLiteral(" · ", subParts...)
	}

	// Overview telemetry rings & card header
	if m.Meta != nil && m.Meta.Capabilities != nil && m.Meta.Capabilities.MachineStatus {
		vm.ShowStatusEntry = true
		var feed *MachinePollFeed
		if extra.PollFeeds != nil {
			feed = extra.PollFeeds[machineID]
		}
		var shown *v1.MachineStatus
		if vm.Online && feed != nil {
			shown = feed.Last
		}
		vm.StatusRings = machine.BuildRings(vm.Online && shown != nil, shown)
		diskTight := (shown != nil && shown.Disk != nil &&
			(shown.Disk.Pressure == v1.ResourcePressure_RESOURCE_PRESSURE_WARNING ||
				shown.Disk.Pressure == v1.ResourcePressure_RESOURCE_PRESSURE_CRITICAL)) ||
			(m.Meta.DiskStatus != nil && m.Meta.DiskStatus.AvailableBytes < machine.DiskReminderThresholdBytes)
		switch {
		case !vm.Member:
			vm.StatusCardDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
			vm.StatusCardBadge = text.Msg(text.KeySettingsStatusRemoved)
		case vm.ProtocolMismatch != 0:
			vm.StatusCardDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
			vm.StatusCardBadge = text.Msg(text.KeySettingsStatusCardPaused)
		case connecting:
			vm.StatusCardDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
			vm.StatusCardBadge = text.Msg(text.KeyConnectionConnectingConnCheck)
		case !vm.Online:
			vm.StatusCardDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
			vm.StatusCardBadge = text.Msg(text.KeySettingsOffline)
		case diskTight:
			vm.StatusCardDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_ORANGE_STATIC
			vm.StatusCardBadge = text.Msg(text.KeySettingsStatusCardDiskTight)
			vm.StatusCardWarn = true
		default:
			vm.StatusCardDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GREEN_LIVE
			vm.StatusCardBadge = text.Msg(text.KeyMachineStatusLive)
		}
	}

	// Account quota rows + 7d usage summary row
	vm.QuotaRows = quota.BuildCliSections(m, v1.Agent_AGENT_UNSPECIFIED, st.Cal.NowMs)
	usageCap := m.Meta != nil && m.Meta.Capabilities != nil && m.Meta.Capabilities.UsageStats
	vm.ShowUsageEntry = true
	if !vm.Member || vm.ProtocolMismatch != 0 || !usageCap {
		vm.UsageEmptyText = text.Plain("—")
		vm.UsageSummaryText = vm.UsageEmptyText
	} else {
		snap7, cached7, _, _ := lookupUsageSnapshot(st, machineID, v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS, 0, 0, vm.Online)
		tot := sumEnabledUsageTokens(m.Meta, snap7)
		if tot > 0 {
			vm.UsageTokensText = usage.FormatTokensText(tot, st.UILocale)
			if cached7 {
				vm.UsageSummaryText = text.Msg(text.KeySettingsUsageSummaryCached, text.ArgText("value", vm.UsageTokensText))
			} else {
				vm.UsageSummaryText = text.Msg(text.KeySettingsUsageSummary7D, text.ArgText("value", vm.UsageTokensText))
			}
		} else {
			snap30, cached30, _, _ := lookupUsageSnapshot(st, machineID, v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS, 0, 0, vm.Online)
			if tot30 := sumEnabledUsageTokens(m.Meta, snap30); tot30 > 0 {
				vm.UsageTokensText = usage.FormatTokensText(tot30, st.UILocale)
				if cached30 {
					vm.UsageSummaryText = text.Msg(text.KeySettingsUsageSummaryCached, text.ArgText("value", vm.UsageTokensText))
				} else {
					vm.UsageSummaryText = text.Msg(text.KeySettingsUsageSummary30D, text.ArgText("value", vm.UsageTokensText))
				}
			} else if snap7 != nil || snap30 != nil {
				vm.UsageEmptyText = text.Msg(text.KeySettingsUsageSummaryEmpty)
				vm.UsageSummaryText = vm.UsageEmptyText
			} else {
				vm.UsageEmptyText = text.Plain("—")
				vm.UsageSummaryText = vm.UsageEmptyText
			}
		}
	}

	// Direct connection group
	mExtra := extra.Machines[machineID]
	directPref, directReport := machineDirectInputs(st, extra, machineID)
	vm.Connection = machine.BuildConnectionGroup(vm.Online && vm.Member, directPref, directReport)
	if vm.Connection.Stage == corev1.ConnectionGroupStage_CONNECTION_GROUP_STAGE_UNSUPPORTED && st.PlatformAgentFn != nil && st.PlatformAgentFn() != "" && !isNativeAppPlatform(st) {
		vm.Connection.StatusText = text.Msg(text.KeyTransportStatusUnsupported)
	}
	if (connecting || mExtra != nil && mExtra.DirectTrying) && vm.Connection.ToggleChecked && vm.Connection.Stage == corev1.ConnectionGroupStage_CONNECTION_GROUP_STAGE_RELAY && !vm.Connection.ShowDiagnosticsEntry {
		vm.Connection.Stage, vm.Connection.StatusText, vm.Connection.DetailText = corev1.ConnectionGroupStage_CONNECTION_GROUP_STAGE_CONNECTING, text.Msg(text.KeyTransportStatusConnecting), nil
		vm.Connection.RowDot, vm.Connection.RowSpinning, vm.Connection.RowValueText, vm.Connection.RowSubtitleText = corev1.MachineStatusDot_MACHINE_STATUS_DOT_UNSPECIFIED, true, vm.Connection.StatusText, nil
	}

	// Daemon Settings & Cache (needed before building per-CLI defaults summaries)
	sEntry := st.MachineSettings[machineID]
	// A page that opens before the connection is there asks as soon as it is.
	vm.SettingsLoading = vm.Online && (connecting || !onlineWorld) && (sEntry == nil || !sEntry.Loaded)
	if sEntry != nil {
		vm.SettingsLoading = vm.SettingsLoading || sEntry.Loading
		if sEntry.ErrorText != nil {
			vm.SettingsError = sEntry.ErrorText
		} else if sEntry.Error != "" {
			vm.SettingsError = text.Msg(text.KeySettingsReadError, text.Str("reason", sEntry.Error))
		}
	}
	if mExtra != nil {
		vm.SavePending = mExtra.SavePending
		vm.SaveUnknown = mExtra.SaveUnknown
		vm.SaveError = mExtra.SaveError
		if vm.SaveUnknown && vm.SaveError == nil {
			vm.SaveError = text.Msg(text.KeySettingsIosUnsureWhetherTheComputerSavedThisChangeReloadTo)
		}
	}

	var ds *v1.DaemonSettings
	if sEntry != nil && sEntry.Settings != nil {
		ds = sEntry.Settings
	}

	// CLI versions, switches & per-CLI defaults
	versions := lists.MachineVersions(m.Meta)
	disabledMap := lists.MachineDisabledSet(m.Meta)
	if disabledMap == nil {
		disabledMap = make(map[v1.Agent]bool)
	}
	if mExtra != nil {
		for ag, en := range mExtra.TogglePendingValue {
			if mExtra.ToggleSaving[ag] {
				disabledMap[ag] = !en
			}
		}
	}
	installedAgents := lists.MachineInstalledAgents(m.Meta)
	enabledCount := 0
	for _, a := range installedAgents {
		if !disabledMap[a] {
			enabledCount++
		}
	}
	leaseExpired := syncView.SecurityLoaded && syncView.LeaseEndMs > 0 && st.Cal.NowMs > 0 && st.Cal.NowMs >= syncView.LeaseEndMs
	hasCliSwitchesCap := m.Meta != nil && m.Meta.Capabilities != nil && m.Meta.Capabilities.CliSwitches
	showCliSwitches, showCliToggle := cliSwitchVisibility(hasCliSwitchesCap, len(installedAgents), len(versions))
	cliSwitchesEditable := vm.Editable && !leaseExpired && !vm.SavePending
	for _, info := range versions {
		if info == nil {
			continue
		}
		eff := lists.EffectiveAgent(info.Agent)
		cliName := lists.AgentInfo(info.Agent).Name
		isEnabled := !disabledMap[eff]
		isLocked := enabledCount <= 1 && isEnabled
		isSaving := mExtra != nil && mExtra.ToggleSaving[eff]
		cliDef := buildAgentDefaultsView(st, m, ds, eff)
		defModeLbl, defModeDanger := summarizeDefaultMode(st, m, eff, cliDef)
		vm.CliVersions = append(vm.CliVersions, &corev1.CliVersionView{
			Agent:             info.Agent,
			Name:              cliName,
			Version:           info.Version,
			Verified:          info.Verified,
			Enabled:           isEnabled,
			LockedLastEnabled: isLocked,
			Saving:            isSaving,
			ShowToggle:        showCliToggle,
			CanToggle:         showCliToggle && cliSwitchesEditable && !isLocked && !isSaving,
			DefaultModelLabel: cliDef.SelectedModelLabel,
			DefaultModeLabel:  defModeLbl,
			DefaultModeDanger: defModeDanger,
			DisabledLabel:     text.Msg(text.KeySettingsCliDisabled),
			Defaults:          cliDef,
		})
	}
	if showCliSwitches {
		if !vm.Online && vm.Member {
			vm.CliSwitchesDisabledReason = text.Msg(text.KeySettingsCliSwitchesOfflineReason, text.Str("name", vm.Name))
		}
		if leaseExpired {
			vm.CliSwitchesFooter = text.Msg(text.KeySettingsCliSwitchesLeaseExpiredFooter)
		} else {
			vm.CliSwitchesFooter = text.Msg(text.KeySettingsCliSwitchesFooter)
		}
		if mExtra != nil {
			vm.CliSwitchesBanner, vm.CliSwitchesBannerIsError = mExtra.ToggleBanner, mExtra.ToggleBanner != nil && mExtra.ToggleFailed
		}
	}

	// Until the computer has said what it is set to there is nothing to choose from: its rows show no value.
	var imgQuotaBytes int64
	if ds != nil {
		vm.ApprovalTimeoutChoices = machine.BuildTimeoutChoices(ds.ApprovalTimeoutSeconds)
		vm.IdleCloseChoices = machine.BuildIdleCloseChoices(ds.IdleCloseMinutes)
		imgQuotaBytes = ds.ImageUploadQuotaBytes
	}
	vm.AttachmentStorage = buildAttachmentStorageView(imgQuotaBytes, mExtra, vm.Member && vm.ProtocolMismatch == 0)

	// Projects on machine: align count with ManageProjects(machineId) filter
	allProjRes := lists.BuildProjects(&st.World, "", st.RememberedScope, st.RememberedScopeToken, nil, st.Scope)
	filteredProj := filterProjectsByMachine(allProjRes, machineID)
	vm.ProjectCount = int32(len(filteredProj.Listed))
	if vm.ProjectCount > 0 {
		vm.ProjectCountText = text.Msg(text.KeySettingsProjectCountValue, text.Int("count", int64(vm.ProjectCount)))
	}

	// Machine management availability
	isAuth := m.ID == authID
	inDeviceDir := false
	for _, d := range syncView.Devices {
		if d != nil && d.DeviceID == m.ID {
			inDeviceDir = true
			break
		}
	}
	canManage := isMgr && (onlineWorld || st.DisplayGrace)
	vm.Management = &corev1.DeviceManagementActionsView{
		CanRejoin:        !vm.Member && canManage,
		CanDeleteRecords: !vm.Member && canManage && !inDeviceDir,
		CanRemove:        vm.Member && canManage && !isAuth,
		Action:           actionView,
	}
	if vm.Management.CanRemove {
		vm.Management.RemoveLabel = text.Msg(text.KeySettingsRemoveComputerEllipsis)
		vm.Management.RemoveConfirmTitle = removeConfirmTitle(vm.Name)
		vm.Management.RemoveConfirmText = text.Msg(text.KeySecurityRemovalImmediatelyStopsRemoteAccessFromThisDeviceThe)
		vm.Management.RemoveConfirmOk = text.Msg(text.KeyCommonRemove)
	}
	if vm.Management.CanRejoin {
		vm.Management.RejoinLabel = text.Msg(text.KeySecurityRejoinAndResumeSessions)
	}
	if vm.Management.CanDeleteRecords {
		vm.Management.DeleteRecordsLabel = text.Msg(text.KeySecurityDeleteThisComputerSRecords)
		vm.Management.DeleteRecordsConfirmTitle = text.Msg(text.KeySecurityDeleteThisComputerSRecordsDeviceManagement)
		vm.Management.DeleteRecordsConfirmText = text.Msg(text.KeySecurityThisPermanentlyDeletesSessionsEventsAndImagesOnThe)
		vm.Management.DeleteRecordsConfirmOk = text.Msg(text.KeySecurityDeleteRecords)
	}
	if isAuth {
		vm.Management.ExplanationText = text.Msg(text.KeySecurityThisDeviceManagesTheAccount)
	} else if isMgr && !canManage && !st.ReachabilityUnknown {
		// The remove/rejoin/delete actions are hidden while offline; say why.
		vm.Management.ExplanationText = text.Msg(text.KeyProjectsConnectToEdit)
	} else if !isMgr {
		if authName := authorityName(st, syncView); authName != "" {
			vm.Management.ExplanationText = text.Msg(text.KeySettingsRemoveNonAuthorityFooter, text.Str("name", authName))
		} else if !waitingForDeviceList(st, syncView) {
			vm.Management.ExplanationText = text.Msg(text.KeySettingsRemoveNonAuthorityFooter, text.ArgText("name", text.Msg(text.KeySecurityClient)))
		}
	}
	return vm
}

func buildAgentDefaultsView(st *State, m *lists.Machine, ds *v1.DaemonSettings, agent v1.Agent) *corev1.MachineAgentDefaultsView {
	info := lists.AgentInfo(agent)
	def := lists.DefaultsFor(ds, agent)
	selModel := ""
	selEffort := ""
	selMode := v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED
	if def != nil {
		selModel = def.Model
		selEffort = def.Effort
		selMode = def.Mode
	}

	mEntry := st.MachineModels[MachineAgentKey{MachineID: m.ID, Agent: agent}]
	var models []*v1.ModelInfo
	hasModels := false
	if mEntry != nil && mEntry.Response != nil {
		models = mEntry.Response.Models
		hasModels = true
	}

	pickedModel := lists.FindModel(models, selModel)
	var defOrch *v1.OrchestratorSelection
	if def != nil {
		defOrch = def.Orchestrator
	}
	var orchPanel *corev1.OrchestratorPanelView
	if lists.IsOrchestratorModel(pickedModel) {
		orchPanel = buildOrchestratorPanelView(pickedModel.Orchestrator, defOrch, nil, selModel)
	}

	var selModelLbl *corev1.Text
	if selModel == "" {
		selModelLbl = text.Msg(text.KeyModelsDefault)
	} else {
		selModelLbl = text.Plain(lists.ModelLabel(models, hasModels, selModel, agent))
	}

	modelChoices := []*corev1.ModelChoiceView{
		{
			Id:        "",
			Label:     text.Msg(text.KeyModelsDefault),
			Selected:  selModel == "",
			IsDefault: true,
		},
	}
	for _, mod := range models {
		if mod == nil {
			continue
		}
		modelChoices = append(modelChoices, &corev1.ModelChoiceView{
			Id:       mod.Slug,
			Label:    text.Plain(lists.ModelLabel(models, hasModels, mod.Slug, agent)),
			Selected: selModel == mod.Slug || (lists.IsOrchestratorModel(mod) && lists.IsOrchestratorSlug(selModel)),
		})
	}

	effortChoices := []*corev1.EffortChoiceView{
		{
			Id:        "",
			Label:     text.Msg(text.KeyModelsEffortDefault),
			Selected:  selEffort == "",
			IsDefault: true,
		},
	}
	if pickedModel != nil {
		for _, eff := range pickedModel.Efforts {
			effortChoices = append(effortChoices, &corev1.EffortChoiceView{
				Id:       eff,
				Label:    text.Plain(eff),
				Selected: selEffort == eff,
			})
		}
	}

	// Approval modes in Settings: [UNSPECIFIED (follow CLI), ASK, AUTO, FULL_ACCESS]
	var cliDefaultModeLbl *corev1.Text
	dm := lists.DefaultModeOf(m, agent)
	if dm.Mode == v1.ApprovalMode_APPROVAL_MODE_ASK ||
		dm.Mode == v1.ApprovalMode_APPROVAL_MODE_AUTO ||
		dm.Mode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS {
		cliDefaultModeLbl = modeNameText(dm.Mode)
	}
	var followLbl *corev1.Text
	if cliDefaultModeLbl != nil && !dm.Varies {
		followLbl = text.Msg(text.KeyModesDefaultNamed, text.ArgText("mode", cliDefaultModeLbl))
	} else {
		followLbl = text.Msg(text.KeyNewSessionFollowCli)
	}

	autoUnavail := false
	var autoReason *corev1.Text
	if lists.AutoUnavailable(models, hasModels, selModel) {
		autoUnavail = true
		if lists.AllAutoUnavailable(models) {
			autoReason = text.Msg(text.KeyModesAccountUnsupported)
		} else {
			autoReason = text.Msg(text.KeyModesModelUnsupported)
		}
	}

	modeChoices := []*corev1.ModeChoiceView{
		{
			Mode:     v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED,
			Label:    followLbl,
			Selected: selMode == v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED,
		},
		{
			Mode:     v1.ApprovalMode_APPROVAL_MODE_ASK,
			Label:    text.Msg(text.KeyModesAsk),
			Selected: selMode == v1.ApprovalMode_APPROVAL_MODE_ASK,
		},
		{
			Mode:           v1.ApprovalMode_APPROVAL_MODE_AUTO,
			Label:          text.Msg(text.KeyModesAuto),
			Selected:       selMode == v1.ApprovalMode_APPROVAL_MODE_AUTO,
			Disabled:       autoUnavail,
			DisabledReason: autoReason,
		},
		{
			Mode:     v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS,
			Label:    text.Msg(text.KeyModesFullAccess),
			Selected: selMode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS,
			Danger:   true,
		},
	}

	return &corev1.MachineAgentDefaultsView{
		Agent:              agent,
		AgentName:          info.Name,
		SelectedModel:      selModel,
		SelectedModelLabel: selModelLbl,
		ModelChoices:       modelChoices,
		SelectedEffort:     selEffort,
		EffortChoices:      effortChoices,
		SelectedMode:       selMode,
		ModeChoices:        modeChoices,
		Orchestrator:       orchPanel,
	}
}

func summarizeDefaultMode(_ *State, m *lists.Machine, agent v1.Agent, def *corev1.MachineAgentDefaultsView) (*corev1.Text, bool) {
	if def != nil && def.SelectedMode != v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED {
		return modeNameText(def.SelectedMode), def.SelectedMode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS
	}
	dm := lists.DefaultModeOf(m, agent)
	if dm.Known && dm.Mode != v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED && !dm.Varies {
		return modeNameText(dm.Mode), dm.Mode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS
	}
	return text.Msg(text.KeyNewSessionFollowCli), false
}

func sumEnabledUsageTokens(meta *v1.MachineMeta, snap *v1.UsageStatsResponse) uint64 {
	if snap == nil {
		return 0
	}
	disabled := lists.MachineDisabledSet(meta)
	var total uint64
	for _, s := range snap.Series {
		if s == nil || s.Current == nil || s.Current.UsageRequestCount == 0 {
			continue
		}
		if disabled != nil && disabled[lists.EffectiveAgent(s.Agent)] {
			continue
		}
		total += usage.TotalTokens(s.Current)
	}
	return total
}

func storageRatioPct(b, limitBytes int64) int32 {
	if b <= 0 {
		return 0
	}
	p := int32(math.Round(float64(b) * 100.0 / float64(limitBytes)))
	if p < 2 {
		return 2
	}
	if p > 100 {
		return 100
	}
	return p
}

func storageScaledPct(v int32, scale float64) int32 {
	if v == 0 {
		return 0
	}
	sv := int32(math.Floor(float64(v) * scale))
	if sv < 1 {
		return 1
	}
	return sv
}

func storagePercents(upBytes, preBytes, resBytes, limitBytes int64) (int32, int32, int32) {
	if limitBytes <= 0 {
		return 0, 0, 0
	}
	up, pre, res := storageRatioPct(upBytes, limitBytes), storageRatioPct(preBytes, limitBytes), storageRatioPct(resBytes, limitBytes)
	sum := up + pre + res
	if sum > 100 {
		scale := 100.0 / float64(sum)
		up, pre, res = storageScaledPct(up, scale), storageScaledPct(pre, scale), storageScaledPct(res, scale)
	}
	return up, pre, res
}

func buildAttachmentStorageView(quotaBytes int64, extra *MachineSettingsExtra, activeMember bool) *corev1.AttachmentStorageView {
	effLimit := quotaBytes
	if effLimit <= 0 {
		effLimit = machine.DefaultUploadQuotaBytes
	}
	limitLbl := machine.FormatBinarySize(uint64(effLimit))
	v := &corev1.AttachmentStorageView{
		SelectedQuotaBytes: quotaBytes,
		QuotaChoices:       machine.BuildImageQuotaChoices(quotaBytes),
		LimitLabel:         limitLbl,
		FooterText:         text.Msg(text.KeySettingsStoragePageFooter),
	}
	if !activeMember {
		v.SummaryText = text.Plain("—")
		return v
	}
	if extra == nil || extra.ImageStorage == nil {
		v.SummaryText = text.Plain("—")
		return v
	}
	st := extra.ImageStorage
	v.Loaded = true
	v.Cleaning = extra.CleaningImages
	v.UploadedText = machine.FormatAttachmentSize(st.UploadBytes)
	v.PreviewCacheText = machine.FormatAttachmentSize(st.CacheBytes)

	usedTotal := st.UploadBytes + st.CacheBytes
	usedTxt := machine.FormatAttachmentSize(usedTotal)
	v.UsedTotalText = usedTxt
	v.UploadedPercent, v.PreviewPercent, v.ReservePercent = storagePercents(st.UploadBytes, st.CacheBytes, st.EmergencyReserveBytes, effLimit)

	nearFull := effLimit > 0 && float64(st.UploadBytes+st.EmergencyReserveBytes)/float64(effLimit) >= 0.85
	// Every computer keeps the reserve while its disk is fine, so having one is
	// no warning; the storage page has a row for it.
	v.SummaryWarn = nearFull
	v.SummaryText = text.Msg(text.KeySettingsStorageSummaryPair, text.ArgText("used", usedTxt), text.ArgText("limit", limitLbl))

	reclaim := st.ReclaimableBytes + st.CacheBytes
	v.CanClear = reclaim > 0 && !extra.CleaningImages
	if st.ReservedBytes > 0 {
		v.UploadedDetail = text.Msg(text.KeySettingsUploading, text.ArgText("value", machine.FormatAttachmentSize(st.ReservedBytes)))
	} else if st.ReclaimableBytes > 0 {
		v.UploadedDetail = text.Msg(text.KeySettingsCanClear, text.ArgText("value", machine.FormatAttachmentSize(st.ReclaimableBytes)))
	}
	if st.EmergencyReserveBytes > 0 {
		v.ShowEmergencyReserve = true
		v.EmergencyReserveText = machine.FormatAttachmentSize(st.EmergencyReserveBytes)
	}
	if reclaim > 0 {
		v.ClearButtonLabel = text.Msg(text.KeySettingsCanFree, text.ArgText("value", machine.FormatAttachmentSize(reclaim)))
	} else {
		v.ClearButtonLabel = text.Msg(text.KeySettingsNothingToClear)
	}
	return v
}

// BuildDevices builds the Devices / Clients list screen ViewModel.
func BuildDevices(st *State, syncView *world.SyncState, extra *SettingsExtra) *corev1.DevicesViewModel {
	if extra == nil {
		extra = NewSettingsExtra()
	}
	if syncView == nil {
		syncView = &world.SyncState{}
	}
	isMgr := isAccountManager(st, syncView)
	unlinked := syncView.Unlinked || lists.WorldUnlinked(&st.World)
	online := st.World.Connection == lists.ConnConnected
	authName := authorityName(st, syncView)
	clients, unfinished := buildClientRows(st, syncView)

	deviceComputers, _ := buildMachineListCards(st, syncView, st.World.Machines, extra, false)
	vm := &corev1.DevicesViewModel{
		IsManager:          isMgr,
		Online:             online,
		Unlinked:           unlinked,
		AuthorityDeviceId:  syncView.AuthorityDeviceID,
		AuthorityName:      authName,
		CanAddDevice:       isMgr && !unlinked,
		Computers:          deviceComputers,
		Clients:            clients,
		UnfinishedPairings: unfinished,
		ErrorText:          syncView.DevicesErrorText,
		ClockSkewed:        st.World.AccountClockSkewed || syncView.AccountClockSkewed,
		RecoveryPending:    syncView.RecoveryPending,
		LeaseEndMs:         syncView.LeaseEndMs,
		LoadFailed:         syncView.DevicesLoadFailed,
		ClientsGroupLabel:  text.Msg(text.KeySettingsClientsGroupPaired),
	}
	if len(unfinished) > 0 {
		vm.UnfinishedGroupLabel = text.Msg(text.KeySettingsUnfinishedPairing)
		vm.UnfinishedGroupHint = text.Msg(text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode)
	}
	if syncView.LeaseEndMs > 0 {
		vm.LeaseEndText = text.Time(syncView.LeaseEndMs, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE_TIME)
	}
	if waitingForDeviceList(st, syncView) {
		vm.ClientCountText = text.Msg(text.KeyCommonLoading)
	} else if len(clients) > 0 {
		vm.ClientCountText = text.Msg(text.KeySettingsClientsCount, text.Int("count", int64(len(clients))))
	}
	if text.IsEmpty(vm.ErrorText) && !syncView.DevicesListed && !waitingForDeviceList(st, syncView) {
		vm.ErrorText = text.Msg(text.KeySettingsDeviceListTemporarilyUnavailable)
	}
	if len(vm.Computers) == 0 {
		vm.MachinesLoading = waitingForMachineList(st)
		vm.EmptyComputersText = noMachineText(st, vm.MachinesLoading, text.KeySettingsNoComputersYet)
	}
	if !isMgr && authName != "" {
		vm.AddDeviceHint = text.Msg(text.KeySecurityAddOnAuthority, text.Str("name", authName))
	}
	vm.DeviceAction = buildDevicesActionView(extra.DeviceAction)
	return vm
}

// BuildClientDetail builds the single-client details & rename/remove ViewModel.
func BuildClientDetail(st *State, syncView *world.SyncState, extra *SettingsExtra, deviceID string) *corev1.ClientDetailViewModel {
	if extra == nil {
		extra = NewSettingsExtra()
	}
	if syncView == nil {
		syncView = &world.SyncState{}
	}
	selfID := syncView.SelfDeviceID
	authID := syncView.AuthorityDeviceID
	isMgr := isAccountManager(st, syncView)
	online := st.World.Connection == lists.ConnConnected

	var dev *world.SyncDevice
	for _, d := range syncView.Devices {
		if d != nil && d.DeviceID == deviceID {
			dev = d
			break
		}
	}

	vm := &corev1.ClientDetailViewModel{
		DeviceId:      deviceID,
		IsSelf:        deviceID == selfID,
		IsAuthority:   deviceID == authID,
		MaxNameLength: machine.MaxClientNameLength,
	}
	if extra.RenameDeviceID == "" || extra.RenameDeviceID == deviceID {
		vm.RenameSaving = extra.RenameSaving
		vm.RenameError = extra.RenameError
	}
	if extra.RenameSuccessDeviceID == deviceID {
		vm.RenameSuccessSeq = extra.RenameSuccessSeq
	}
	actionView := buildDeviceActionView(extra.DeviceAction, deviceID)
	if dev == nil {
		vm.DisplayName = machine.ShortID(deviceID)
		vm.ShortId = machine.ShortID(deviceID)
		if actionView != nil {
			vm.Management = &corev1.DeviceManagementActionsView{Action: actionView}
		}
		switch {
		case syncView.DevicesListed:
			vm.EmptyText = text.Msg(text.KeySettingsDeviceNotFound)
		case waitingForDeviceList(st, syncView):
			vm.Loading = true
			vm.EmptyText = text.Msg(text.KeyCommonLoading)
		default:
			vm.EmptyText = text.Msg(text.KeySettingsDeviceListTemporarilyUnavailable)
		}
		return vm
	}

	vm.Found = true
	vm.Member = dev.Trusted || vm.IsSelf || vm.IsAuthority
	incomplete := ((vm.Member && !dev.Registered) || (syncView.SecurityLoaded && !dev.Trusted)) && !vm.IsSelf && !vm.IsAuthority
	vm.ShowNameRow = !incomplete
	vm.DefaultName = machine.DefaultClientName(dev)
	if dev.Meta != nil {
		vm.CustomName = dev.Meta.Name
	}
	vm.ShortId = machine.ShortID(deviceID)
	vm.DisplayName = machine.ClientName(dev)
	if vm.DisplayName == "" && !incomplete {
		vm.DisplayName = vm.ShortId
	}
	vm.Description = vm.DefaultName

	if vm.IsSelf {
		vm.RoleLabel = text.Msg(text.KeySettingsCurrent)
		vm.LastUsedText = text.Msg(text.KeySettingsNow)
		vm.ShowExitAction = true
		vm.ManagementHint = text.Msg(text.KeySettingsNamesSyncEncrypted)
	} else {
		if vm.IsAuthority {
			vm.RoleLabel = text.Msg(text.KeySettingsManagingClient)
		} else if incomplete {
			vm.RoleLabel = text.Msg(text.KeySettingsUnfinishedPairing)
		} else {
			vm.RoleLabel = text.Msg(text.KeySettingsPairedClient)
		}
		if dev.LastSeenMs <= 0 {
			vm.LastUsedText = text.Msg(text.KeySettingsNoRecord)
		} else {
			vm.LastUsedText = formatRelativeTime(dev.LastSeenMs, st.Cal)
		}
		if !isMgr {
			if authName := machine.AuthorityName(syncView, st.World.Machines); authName != "" {
				vm.ManagementHint = text.Msg(text.KeySecurityManageOnAuthority, text.Str("name", authName))
			} else {
				vm.ManagementHint = text.Msg(text.KeySecurityManageOnAuthority, text.ArgText("name", text.Msg(text.KeySecurityClient)))
			}
		} else if vm.IsAuthority {
			vm.ManagementHint = text.Msg(text.KeySecurityTheManagingClientCannotBeRemovedDirectlyTransferManagement)
		} else if incomplete {
			vm.ManagementHint = text.Msg(text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode)
		} else {
			vm.ManagementHint = text.Msg(text.KeySettingsSetTheNameAndNotificationPreferencesOnThatDevice)
		}
	}

	vm.AddedText = formatCalendarDay(dev.CreatedMs, st.Cal)
	vm.CanRename = vm.IsSelf && online && vm.Member
	vm.CanRestoreDefault = vm.CanRename && strings.TrimSpace(vm.CustomName) != ""
	canRemove := isMgr && !vm.IsSelf && !vm.IsAuthority && online && (vm.Member || incomplete)
	vm.Management = &corev1.DeviceManagementActionsView{CanRemove: canRemove, Action: actionView}
	if canRemove {
		vm.Management.RemoveLabel, vm.Management.RemoveConfirmTitle, vm.Management.RemoveConfirmText = clientRemoveTexts(vm.DisplayName, incomplete)
		vm.Management.RemoveConfirmOk = text.Msg(text.KeyCommonRemove)
		if !incomplete {
			vm.Management.ExplanationText = text.Msg(text.KeySecurityRemovalImmediatelyStopsRemoteAccessFromThisDeviceThe)
		}
	}
	return vm
}
