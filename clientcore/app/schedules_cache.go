package app

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/encoding/protowire"
)

func (c *Core) evictUntrustedScheduleSnapshots() {
	ss := c.m.state.Schedules
	if ss == nil || len(ss.Machines) == 0 {
		return
	}
	evicted := false
	for mid := range ss.Machines {
		if c.m.sync.CanUseMachineCache(mid) {
			continue
		}
		delete(ss.Machines, mid)
		ss.Seen.Forget(mid)
		if ss.Detail != nil && ss.Detail.MachineID == mid {
			ss.Detail = nil
		}
		if ss.SelectedMachineID == mid {
			ss.SelectedMachineID = ""
			ss.SelectedTaskID = ""
		}
		evicted = true
	}
	if evicted {
		c.m.markScheduleDirty(
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
		)
	}
}

// encodeScheduleCacheBlob encodes ScheduleCacheBlob (1: request_id, 2: sealed_result) on wire.
func encodeScheduleCacheBlob(requestID string, sealedResult []byte) []byte {
	var b []byte
	if requestID != "" {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendString(b, requestID)
	}
	if len(sealedResult) > 0 {
		b = protowire.AppendTag(b, 2, protowire.BytesType)
		b = protowire.AppendBytes(b, sealedResult)
	}
	return b
}

// decodeScheduleCacheBlob decodes ScheduleCacheBlob (1: request_id, 2: sealed_result) from wire.
func decodeScheduleCacheBlob(raw []byte) (requestID string, sealedResult []byte, ok bool) {
	b := raw
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return "", nil, false
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			v, m := protowire.ConsumeString(b)
			if m < 0 {
				return "", nil, false
			}
			requestID = v
			b = b[m:]
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return "", nil, false
			}
			sealedResult = append([]byte(nil), v...)
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return "", nil, false
			}
			b = b[m:]
		}
	}
	return requestID, sealedResult, requestID != "" && len(sealedResult) > 0
}

func (c *Core) applyOpenedScheduleCache(ctx *sync.StepContext, ss *screens.ScheduleState, opened sync.OpenedScheduleCache, effects *[]*corev1.Effect) {
	if opened.MachineID == "" {
		return
	}
	snap := ensureSchedMachine(ss, opened.MachineID)
	if snap.CacheReadOpID != 0 && opened.OpID != 0 && snap.CacheReadOpID != opened.OpID {
		return
	}
	snap.CacheReading = false
	snap.CacheRestored = true
	// Re-check trust AFTER async decrypt: if machine was removed while CryptoBatch was in flight, discard plaintext and delete cache.
	if !c.m.sync.CanUseMachineCache(opened.MachineID) {
		*effects = append(*effects, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_ScheduleDeleteCache{
			ScheduleDeleteCache: &corev1.ScheduleDeleteCacheEffect{MachineId: opened.MachineID},
		}}),
		)
		c.m.markScheduleDirty(
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
		)
		return
	}
	if opened.Err == nil && len(opened.ResultJSON) > 0 && !snap.Live {
		if tasks, err := schedule.DecodeTaskList(opened.ResultJSON); err == nil {
			snap.Tasks = tasks
			snap.Cached = true
			out := ss.Seen.Observe(opened.MachineID, tasks, false)
			*effects = append(*effects, seenOutcomeEffects(ss, out)...)
			if ss.Detail != nil && ss.Detail.MachineID == opened.MachineID {
				c.captureDetailResultIfNeeded(opened.MachineID, ss.Detail.TaskID)
			}
		}
	}
	c.reconcileSchedules(ctx, effects)
	c.m.markScheduleDirty(
		corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
		corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
		corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
	)
}

func (c *Core) processSchedulesSyncStep(res sync.StepResult, effects *[]*corev1.Effect, dirty *sync.DirtyFlags) {
	c.evictUntrustedScheduleSnapshots()
	for _, sc := range res.Settled {
		if sc.Result != nil && (sc.Result.GetListModels() != nil || sc.Result.GetGetSettings() != nil) {
			c.m.schedConfigUpdated = true
		}
	}
	configUpdated := c.m.schedConfigUpdated
	refreshPending := c.m.schedRefreshPending
	c.m.schedConfigUpdated = false
	c.m.schedRefreshPending = false

	if !c.m.schedActive && !refreshPending && !configUpdated && len(res.OpenedScheduleCaches) == 0 {
		return
	}
	st := c.m.state
	ss := ensureSchedState(st)
	if len(res.OpenedScheduleCaches) > 0 {
		c.runSyncStep(effects, dirty, func(stepCtx *sync.StepContext) {
			for _, opened := range res.OpenedScheduleCaches {
				c.applyOpenedScheduleCache(stepCtx, ss, opened, effects)
			}
		})
	}

	if configUpdated && (ss.ActiveFormKey != "" || len(ss.Forms) > 0) {
		c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
	}

	hasSchedContext := len(ss.Machines) > 0
	if !hasSchedContext {
		for _, mac := range st.World.Machines {
			if schedule.Supported(mac, st.World.ClientVersion) {
				hasSchedContext = true
				break
			}
		}
	}

	needReconcile := hasSchedContext || refreshPending || configUpdated ||
		ss.Detail != nil || ss.ActiveFormKey != ""
	if needReconcile && c.m.schedActive {
		c.runSyncStep(effects, dirty, func(syncCtx *sync.StepContext) {
			c.reconcileSchedules(syncCtx, effects)
		})
	}
}

func (c *Core) reconcileSchedules(ctx *sync.StepContext, effects *[]*corev1.Effect) {
	st := c.m.state
	ss := ensureSchedState(st)

	byID := make(map[string]*lists.Machine, len(st.World.Machines))
	for _, mac := range st.World.Machines {
		if mac != nil {
			byID[mac.ID] = mac
		}
	}

	// Prune removed or unsupported machines and drop their cached/seen data in deterministic order.
	schedMids := make([]string, 0, len(ss.Machines))
	for mid := range ss.Machines {
		schedMids = append(schedMids, mid)
	}
	slices.Sort(schedMids)
	for _, mid := range schedMids {
		mac := byID[mid]
		if mac != nil && (mac.Meta == nil || schedule.Supported(mac, st.World.ClientVersion)) {
			continue
		}
		if mac == nil && st.World.Connection != lists.ConnConnected && len(st.World.Machines) == 0 {
			continue
		}
		delete(ss.Machines, mid)
		ss.Seen.Forget(mid)
		*effects = append(*effects, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_ScheduleDeleteCache{
			ScheduleDeleteCache: &corev1.ScheduleDeleteCacheEffect{MachineId: mid},
		}}),
		)
		if ss.Detail != nil && ss.Detail.MachineID == mid {
			ss.Detail = nil
		}
		if ss.SelectedMachineID == mid {
			ss.SelectedMachineID = ""
			ss.SelectedTaskID = ""
		}
		c.m.markScheduleDirty(
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
		)
	}

	// Ensure cache/seen load and revision-driven list fetches for all supported trusted machines.
	for _, mac := range st.World.Machines {
		if mac == nil || !schedule.Supported(mac, st.World.ClientVersion) || !c.m.sync.CanUseMachineCache(mac.ID) {
			continue
		}
		mid := mac.ID
		snap := ensureSchedMachine(ss, mid)
		if !snap.SeenLoaded && !snap.SeenLoading {
			opID := c.nextScheduleSeenOpID()
			snap.SeenLoading = true
			snap.SeenLoadOpID = opID
			*effects = append(*effects, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_ScheduleLoadSeen{
				ScheduleLoadSeen: &corev1.ScheduleLoadSeenEffect{
					MachineId: mid,
					OpId:      opID,
				},
			}}),
			)
		}
		if !snap.CacheRestored && !snap.CacheReading {
			if c.m.sync.CanUseMachineCache(mid) {
				c.m.nextScheduleCacheOpID++
				opID := c.m.nextScheduleCacheOpID
				snap.CacheReading = true
				snap.CacheReadOpID = opID
				*effects = append(*effects, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_ScheduleReadCache{
					ScheduleReadCache: &corev1.ScheduleReadCacheEffect{
						OpId:      opID,
						MachineId: mid,
					},
				}}),
				)
			} else {
				snap.CacheRestored = true
			}
		}

		writable := st.World.Connection == lists.ConnConnected && schedule.Writable(&st.World, mid)
		if snap.WasReachable && !writable {
			snap.HasFetchedOnce = false
			snap.PendingRefresh = false
		}
		snap.WasReachable = writable

		rev := mac.Meta.GetScheduleRevision()
		if writable && !snap.Loading && (!snap.HasFetchedOnce || snap.FetchedRevision != rev || snap.PendingRefresh) {
			c.submitScheduleList(ctx, mid, rev)
		}
	}

	// Load transcript events if the active Detail result card needs final_answer resolution.
	if ss.Detail != nil {
		if task := findSchedTask(ss, ss.Detail.MachineID, ss.Detail.TaskID); task != nil {
			displayed := schedule.LatestNotification(task)
			if ss.Detail.ResultCaptured {
				displayed = nil
				if ss.Detail.PinnedResultID != "" {
					for _, r := range schedule.AllRuns(task) {
						if r.ID == ss.Detail.PinnedResultID {
							displayed = r
							break
						}
					}
				} else {
					displayed = schedule.LatestNotification(task)
				}
			}
			if displayed != nil && displayed.SessionID != "" && !c.m.sync.SessionEventsSettled(displayed.SessionID) {
				c.m.sync.EnsureSessionEventsLoaded(ctx, displayed.SessionID)
			}
		}
	}

	// Keep active form's project config and models/settings in sync while open.
	if ss.ActiveFormKey != "" {
		if form := ss.Forms[ss.ActiveFormKey]; form != nil && form.Open {
			c.reconcileScheduleForm(ctx, form)
		}
	}
}

func (c *Core) reconcileScheduleForm(ctx *sync.StepContext, form *screens.ScheduleFormState) {
	if form == nil {
		return
	}
	st := c.m.state
	if form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW && form.ProjectKey != "" {
		var pickMachine string
		if form.MachineChosen || form.ConfigChosen {
			pickMachine = form.Config.MachineID
		}
		var pickAgent v1.Agent
		if form.ConfigChosen {
			pickAgent = form.AgentOverride
			if pickAgent == v1.Agent_AGENT_UNSPECIFIED {
				pickAgent = form.Config.Agent
			}
		}
		res := lists.ResolveProjectStart(&st.World, form.ProjectKey, pickMachine, pickAgent, nil, false)
		if res.Found {
			res.Config.Agent = lists.EffectiveAgent(res.Config.Agent)
			if !form.ConfigInitialized {
				form.Config = res.Config
				form.MachineID = res.Config.MachineID
				form.ConfigInitialized = true
				c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
			}
		}
		form.Config.Agent = lists.EffectiveAgent(form.Config.Agent)
		c.applyScheduleModelDefaults(form)
	}
	effMachineID := form.MachineID
	if effMachineID == "" {
		effMachineID = form.Config.MachineID
	}
	if effMachineID != "" && (form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW ||
		form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TARGET ||
		form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_MODE) {
		c.m.maybeFetchMachineConfig(ctx, effMachineID, form.Config.Agent)
	}
}

func (c *Core) applyScheduleModelDefaults(form *screens.ScheduleFormState) {
	if form == nil || form.Config.MachineID == "" {
		return
	}
	st := c.m.state
	effAgent := lists.EffectiveAgent(form.Config.Agent)
	me := st.MachineModels[screens.MachineAgentKey{MachineID: form.Config.MachineID, Agent: effAgent}]
	se := st.MachineSettings[form.Config.MachineID]
	var models *v1.ListModelsResponse
	if me != nil && me.Loaded {
		models = me.Response
	}
	var settings *v1.DaemonSettings
	if se != nil && se.Loaded {
		settings = se.Settings
	}
	if form.ModelChosen {
		if models != nil {
			if picked := lists.ProjectModel(form.Config, models, settings); picked != nil && picked.AutoUnavailable && form.Config.Mode == v1.ApprovalMode_APPROVAL_MODE_AUTO {
				form.Config.Mode = v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED
			}
		}
		return
	}
	if form.Config.Model == "" && form.Config.Effort == "" && models != nil {
		if picked := lists.ProjectModel(form.Config, models, settings); picked != nil {
			form.Config = lists.PickModel(form.Config, picked)
		}
	}
	if len(models.GetModels()) > 0 || settings != nil {
		_, effort := lists.EffortChoices(form.Config, models, settings)
		if form.Config.Effort == "" && effort != "" {
			form.Config.Effort = effort
		}
	}
}
