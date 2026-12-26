package app

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/proto"
)

const (
	cmdKindUpdateSettings cmdKind = 101

	directTryingPrefix, directCooldownPrefix, directPollPrefix = "direct:t:", "direct:c:", "direct:p:"
)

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

func (c *Core) onUpdateSettingsCmdSettled(extra *screens.SettingsExtra, sc sync.SettledCommand, meta cmdMeta, dirty *sync.DirtyFlags) []*corev1.Effect {
	var out []*corev1.Effect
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
	return out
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

func (c *Core) dispatchMachineSettingsUI(ctx *sync.StepContext, extra *screens.SettingsExtra, ev *corev1.SettingsEvent) ([]*corev1.Effect, bool) {
	var effects []*corev1.Effect

	switch a := ev.GetEvent().(type) {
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

	default:
		return nil, false
	}

	extra.Active = true
	return effects, true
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
