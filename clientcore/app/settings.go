package app

import (
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/machine"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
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

func (c *Core) onOtherSettingsCmdSettled(sc sync.SettledCommand, meta cmdMeta, dirty *sync.DirtyFlags) []*corev1.Effect {
	extra := c.m.ensureSettings()
	switch meta.kind {
	case cmdKindGetMachineStatus:
		return c.onMachineStatusCmdSettled(extra, sc, meta)
	case cmdKindUpdateSettings:
		return c.onUpdateSettingsCmdSettled(extra, sc, meta, dirty)
	default:
		return nil
	}
}

func (c *Core) dispatchSettingsUI(ctx *sync.StepContext, ev *corev1.SettingsEvent) ([]*corev1.Effect, bool) {
	extra := c.m.ensureSettings()
	if eff, ok := c.dispatchMachineStatusUI(ctx, extra, ev); ok {
		return eff, true
	}
	if eff, ok := c.dispatchMachineSettingsUI(ctx, extra, ev); ok {
		return eff, true
	}
	if eff, ok := c.dispatchPushPrefsUI(ctx, extra, ev); ok {
		return eff, true
	}

	var effects []*corev1.Effect
	handled := true

	switch a := ev.GetEvent().(type) {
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
