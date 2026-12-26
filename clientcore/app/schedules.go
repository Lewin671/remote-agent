package app

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/proto"
)

func isScheduleCmdKind(k cmdKind) bool {
	return k == cmdKindScheduleList ||
		k == cmdKindScheduleCreate ||
		k == cmdKindScheduleOperate ||
		k == cmdKindScheduleUpdate
}

func (m *Model) markScheduleDirty(targets ...corev1.ScreenTarget) {
	for _, t := range targets {
		switch t {
		case corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES:
			m.schedDirty.list = true
		case corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL:
			m.schedDirty.detail = true
		case corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM:
			m.schedDirty.form = true
		case corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP:
			m.schedDirty.strip = true
		}
	}
}

func (m *Model) markAllScheduleScreensDirty() {
	m.schedDirty.list = true
	m.schedDirty.detail = true
	m.schedDirty.form = true
	m.schedDirty.strip = true
}

func (c *Core) viewSchedules(screen *corev1.Screen) (*corev1.ViewModel, bool, error) {
	switch s := screen.Screen.(type) {
	case *corev1.Screen_Schedules:
		var endedLimit int
		if s.Schedules != nil {
			endedLimit = int(s.Schedules.EndedLimit)
		}
		return &corev1.ViewModel{
			View: &corev1.ViewModel_Schedules{
				Schedules: screens.BuildSchedules(c.m.state, endedLimit),
			},
		}, true, nil

	case *corev1.Screen_ScheduleDetail:
		var mid, tid string
		var earlierLimit int
		if s.ScheduleDetail != nil {
			mid = s.ScheduleDetail.MachineId
			tid = s.ScheduleDetail.TaskId
			earlierLimit = int(s.ScheduleDetail.EarlierRunsLimit)
		}
		return &corev1.ViewModel{
			View: &corev1.ViewModel_ScheduleDetail{
				ScheduleDetail: screens.BuildScheduleDetail(c.m.state, mid, tid, earlierLimit),
			},
		}, true, nil

	case *corev1.Screen_ScheduleForm:
		var formKey string
		if s.ScheduleForm != nil {
			formKey = s.ScheduleForm.FormKey
		}
		return &corev1.ViewModel{
			View: &corev1.ViewModel_ScheduleForm{
				ScheduleForm: screens.BuildScheduleForm(c.m.state, formKey),
			},
		}, true, nil

	case *corev1.Screen_ScheduleSessionStrip:
		var sid string
		if s.ScheduleSessionStrip != nil {
			sid = s.ScheduleSessionStrip.SessionId
		}
		return &corev1.ViewModel{
			View: &corev1.ViewModel_ScheduleSessionStrip{
				ScheduleSessionStrip: screens.BuildScheduleSessionStrip(c.m.state, sid),
			},
		}, true, nil

	default:
		return nil, false, nil
	}
}

func ensureSchedState(st *screens.State) *screens.ScheduleState {
	if st.Schedules == nil {
		st.Schedules = screens.NewScheduleState()
	}
	return st.Schedules
}

func ensureSchedMachine(ss *screens.ScheduleState, machineID string) *screens.ScheduleMachineSnapshot {
	snap := ss.Machines[machineID]
	if snap == nil {
		snap = &screens.ScheduleMachineSnapshot{}
		ss.Machines[machineID] = snap
	}
	return snap
}

func ensureSchedMutation(ss *screens.ScheduleState, key string) *screens.ScheduleMutationState {
	mut := ss.Mutations[key]
	if mut == nil {
		mut = &screens.ScheduleMutationState{}
		ss.Mutations[key] = mut
	}
	return mut
}

func clearSchedMutation(mut *screens.ScheduleMutationState) {
	if mut == nil {
		return
	}
	mut.Busy = false
	mut.Frozen = false
	mut.Expired = false
	mut.ErrorText = nil
	mut.NoticeText = nil
}

func findSchedTask(ss *screens.ScheduleState, machineID, taskID string) *schedule.Task {
	if ss == nil {
		return nil
	}
	snap := ss.Machines[machineID]
	if snap == nil {
		return nil
	}
	for _, t := range snap.Tasks {
		if t != nil && t.ID == taskID {
			return t
		}
	}
	return nil
}

func upsertSchedTask(snap *screens.ScheduleMachineSnapshot, task *schedule.Task) {
	if snap == nil || task == nil || task.ID == "" {
		return
	}
	cloned := schedule.CloneTask(task)
	for i, existing := range snap.Tasks {
		if existing != nil && existing.ID == cloned.ID {
			snap.Tasks[i] = cloned
			return
		}
	}
	snap.Tasks = append([]*schedule.Task{cloned}, snap.Tasks...)
}

func seenOutcomeEffects(ss *screens.ScheduleState, out schedule.SeenOutcome) []*corev1.Effect {
	var effects []*corev1.Effect
	for _, mid := range out.SaveMachines {
		toks := ss.Seen.TokensFor(mid)
		protoToks := make([]*corev1.ScheduleSeenToken, 0, len(toks))
		for _, tok := range toks {
			protoToks = append(protoToks, &corev1.ScheduleSeenToken{
				TaskId: tok.TaskID,
				RunId:  tok.RunID,
			})
		}
		effects = append(effects, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_ScheduleSaveSeen{
			ScheduleSaveSeen: &corev1.ScheduleSaveSeenEffect{
				MachineId: mid,
				Tokens:    protoToks,
			},
		}}),
		)
	}
	if len(out.Dismiss) > 0 {
		refs := make([]*corev1.ScheduleNotificationRef, 0, len(out.Dismiss))
		for _, d := range out.Dismiss {
			refs = append(refs, &corev1.ScheduleNotificationRef{
				MachineId:       d.MachineID,
				TaskId:          d.TaskID,
				RunId:           d.RunID,
				SessionId:       d.SessionID,
				NotificationSeq: d.NotificationSeq,
			})
		}
		effects = append(effects, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_ScheduleDismissNotifications{
			ScheduleDismissNotifications: &corev1.ScheduleDismissNotificationsEffect{Runs: refs},
		}}),
		)
	}
	return effects
}

func schedBounds(st *screens.State) schedule.CalendarBounds {
	var b schedule.CalendarBounds
	if st == nil {
		return b
	}
	b.Cal = st.Cal
	if st.Schedules != nil {
		b.LocalTimezone = st.Schedules.LocalTimezone
		b.TomorrowStartMs = st.Schedules.TomorrowStartMs
		b.DayAfterTomorrowStartMs = st.Schedules.DayAfterTomorrowStartMs
	}
	return b
}

func schedAgentByIDString(id string) v1.Agent {
	switch id {
	case "claude":
		return v1.Agent_AGENT_CLAUDE
	case "agy", "antigravity":
		return v1.Agent_AGENT_ANTIGRAVITY
	case "codex":
		return v1.Agent_AGENT_CODEX
	default:
		return lists.DefaultAgent
	}
}

func schedApprovalFromString(s string) v1.ApprovalMode {
	switch s {
	case "ask":
		return v1.ApprovalMode_APPROVAL_MODE_ASK
	case "auto":
		return v1.ApprovalMode_APPROVAL_MODE_AUTO
	case "full":
		return v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS
	default:
		return v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED
	}
}

func schedAgentIDString(a v1.Agent) string {
	return lists.AgentInfo(lists.EffectiveAgent(a)).ID
}

func timingKindFromProto(k corev1.ScheduleTimingKind) schedule.TimingKind {
	switch k {
	case corev1.ScheduleTimingKind_SCHEDULE_TIMING_KIND_ONCE:
		return schedule.TimingOnce
	case corev1.ScheduleTimingKind_SCHEDULE_TIMING_KIND_DAILY:
		return schedule.TimingDaily
	case corev1.ScheduleTimingKind_SCHEDULE_TIMING_KIND_WEEKLY:
		return schedule.TimingWeekly
	case corev1.ScheduleTimingKind_SCHEDULE_TIMING_KIND_INTERVAL:
		return schedule.TimingInterval
	default:
		return 0
	}
}

func intervalUnitFromProto(u corev1.ScheduleIntervalUnit) schedule.IntervalUnit {
	switch u {
	case corev1.ScheduleIntervalUnit_SCHEDULE_INTERVAL_UNIT_MINUTES:
		return schedule.UnitMinutes
	case corev1.ScheduleIntervalUnit_SCHEDULE_INTERVAL_UNIT_HOURS:
		return schedule.UnitHours
	case corev1.ScheduleIntervalUnit_SCHEDULE_INTERVAL_UNIT_DAYS:
		return schedule.UnitDays
	case corev1.ScheduleIntervalUnit_SCHEDULE_INTERVAL_UNIT_SECONDS:
		return schedule.UnitSeconds
	default:
		return 0
	}
}

func timingEndFromProto(e corev1.ScheduleTimingEnd) schedule.TimingEnd {
	switch e {
	case corev1.ScheduleTimingEnd_SCHEDULE_TIMING_END_NEVER:
		return schedule.EndNever
	case corev1.ScheduleTimingEnd_SCHEDULE_TIMING_END_COUNT:
		return schedule.EndCount
	case corev1.ScheduleTimingEnd_SCHEDULE_TIMING_END_DATE:
		return schedule.EndDate
	default:
		return 0
	}
}

func navEffect(route corev1.ScheduleNavigateRoute, machineID, taskID, sessionID, runID string, firstSeq uint64, formKey string) *corev1.Effect {
	return storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_ScheduleNavigate{
		ScheduleNavigate: &corev1.ScheduleNavigateEffect{
			Route:     route,
			MachineId: machineID,
			TaskId:    taskID,
			SessionId: sessionID,
			RunId:     runID,
			FirstSeq:  firstSeq,
			FormKey:   formKey,
		},
	}})

}

func (c *Core) submitScheduleList(ctx *sync.StepContext, machineID string, rev uint64) {
	ss := ensureSchedState(c.m.state)
	snap := ensureSchedMachine(ss, machineID)
	reqID, dispatched := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
		MachineID: machineID,
		Command: &v1.Command{
			Kind: &v1.Command_Schedule{
				Schedule: &v1.ScheduleRequest{Operation: "list"},
			},
		},
	})
	if reqID != "" {
		c.m.pendingCmdMeta[reqID] = cmdMeta{
			kind:      cmdKindScheduleList,
			machineID: machineID,
			revision:  rev,
		}
	}
	if dispatched {
		snap.Loading = true
		snap.InFlightReqID = reqID
		snap.PendingRefresh = false
		c.m.markScheduleDirty(
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
		)
	}
}

func (c *Core) submitSchedTaskMutation(ctx *sync.StepContext, slotKey, mutKey, machineID, taskID, formKey, opName string, kind cmdKind, cmd *v1.Command) {
	ss := ensureSchedState(c.m.state)
	mut := ensureSchedMutation(ss, mutKey)
	if mut.Busy || mut.Frozen {
		return
	}
	meta := cmdMeta{
		kind:      kind,
		machineID: machineID,
		taskID:    taskID,
		formKey:   formKey,
		opName:    opName,
	}
	c.m.frozenSchedOps[slotKey] = frozenSchedOp{
		machineID: machineID,
		cmd:       cmd,
		meta:      meta,
	}
	reqID, dispatched := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
		SlotKey:   slotKey,
		MachineID: machineID,
		Command:   cmd,
	})
	if reqID != "" {
		c.m.pendingCmdMeta[reqID] = meta
	}
	if dispatched {
		mut.Busy = true
		mut.ErrorText = nil
		mut.NoticeText = nil
	} else {
		// Frozen/active slot already blocked another dispatch or settled synchronously inside SubmitCommand.
		mut.Busy = false
	}
	c.m.markAllScheduleScreensDirty()
}

func (c *Core) onSchedulesSyncEvent(ev *corev1.Event, effects *[]*corev1.Effect) {
	if !c.m.schedActive {
		return
	}
	ss := ensureSchedState(c.m.state)
	if lc := ev.GetLifecycle().GetSyncLifecycle(); lc != nil {
		switch lc.Kind {
		case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND:
			if ss.Detail != nil {
				ss.Seen.HideTask(ss.Detail.MachineID, ss.Detail.TaskID)
				ss.Detail.ResultCaptured = false
				c.m.markScheduleDirty(
					corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
					corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
				)
			}
		case corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND:
			if ss.Detail != nil && ss.Detail.MachineID != "" && ss.Detail.TaskID != "" {
				out := ss.Seen.OpenTask(ss.Detail.MachineID, ss.Detail.TaskID)
				*effects = append(*effects, seenOutcomeEffects(ss, out)...)
				c.captureDetailResultIfNeeded(ss.Detail.MachineID, ss.Detail.TaskID)
				c.m.markScheduleDirty(
					corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
					corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
					corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
				)
			}
		}
	}
}

func (c *Core) captureDetailResultIfNeeded(machineID, taskID string) {
	ss := ensureSchedState(c.m.state)
	if ss.Detail == nil || ss.Detail.MachineID != machineID || ss.Detail.TaskID != taskID {
		return
	}
	if ss.Detail.ResultCaptured {
		return
	}
	task := findSchedTask(ss, machineID, taskID)
	if task == nil {
		return
	}
	if latest := schedule.LatestNotification(task); latest != nil {
		ss.Detail.PinnedResultID = latest.ID
	}
	ss.Detail.ResultCaptured = true
}

func (c *Core) dispatchSchedulesUI(ctx *sync.StepContext, ev *corev1.ScheduleEvent) ([]*corev1.Effect, bool) {
	if ev == nil {
		return nil, false
	}
	st := c.m.state
	ss := ensureSchedState(st)
	var effects []*corev1.Effect

	switch k := ev.GetEvent().(type) {
	case *corev1.ScheduleEvent_ScheduleCacheLoaded:
		c.m.schedActive = true
		if k.ScheduleCacheLoaded == nil {
			return nil, true
		}
		act := k.ScheduleCacheLoaded
		snap := ensureSchedMachine(ss, act.MachineId)
		if snap.CacheReadOpID != 0 && act.OpId != 0 && snap.CacheReadOpID != act.OpId {
			return nil, true
		}
		snap.CacheReading = false
		if !c.m.sync.CanUseMachineCache(act.MachineId) {
			snap.CacheReading = false
			snap.CacheRestored = true
			effects = append(effects, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_ScheduleDeleteCache{
				ScheduleDeleteCache: &corev1.ScheduleDeleteCacheEffect{MachineId: act.MachineId},
			}}),
			)
			c.m.markScheduleDirty(
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
			)
			return effects, true
		}
		// Opaque persisted blob path (Web/Android): decode ScheduleCacheBlob and open signed envelope in Core.
		if act.Error == "" && len(act.RawBlob) > 0 && !snap.Live {
			var env v1.Envelope
			if reqID, sealedResult, ok := decodeScheduleCacheBlob(act.RawBlob); ok && proto.Unmarshal(sealedResult, &env) == nil {
				snap.CacheReading = true
				c.m.sync.OpenScheduleCache(ctx, act.OpId, act.MachineId, reqID, &env)
				if len(ctx.OpenedScheduleCaches) > 0 {
					opened := ctx.OpenedScheduleCaches
					ctx.OpenedScheduleCaches = nil
					for _, item := range opened {
						c.applyOpenedScheduleCache(ctx, ss, item, &effects)
					}
				}
				return effects, true
			}
			// Corrupt opaque blob: fall through as empty cache without crashing.
			snap.CacheReading = false
			snap.CacheRestored = true
			c.reconcileSchedules(ctx, &effects)
			c.m.markScheduleDirty(
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
			)
			return effects, true
		}
		snap.CacheReading = false
		snap.CacheRestored = true
		if act.Error == "" && len(act.ResultJson) > 0 && !snap.Live {
			if tasks, err := schedule.DecodeTaskList(act.ResultJson); err == nil {
				snap.Tasks = tasks
				snap.Cached = true
				out := ss.Seen.Observe(act.MachineId, tasks, false)
				effects = append(effects, seenOutcomeEffects(ss, out)...)
				if ss.Detail != nil && ss.Detail.MachineID == act.MachineId {
					c.captureDetailResultIfNeeded(act.MachineId, ss.Detail.TaskID)
				}
			}
		}
		c.reconcileSchedules(ctx, &effects)
		c.m.markScheduleDirty(
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
		)
		return effects, true

	case *corev1.ScheduleEvent_ScheduleCacheWritten:
		if k.ScheduleCacheWritten != nil && k.ScheduleCacheWritten.MachineId != "" {
			mid := k.ScheduleCacheWritten.MachineId
			if !c.m.sync.CanUseMachineCache(mid) {
				effects = append(effects, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_ScheduleDeleteCache{
					ScheduleDeleteCache: &corev1.ScheduleDeleteCacheEffect{MachineId: mid},
				}}),
				)
			}
		}
		return effects, true

	case *corev1.ScheduleEvent_ScheduleSeenLoaded:
		act := k.ScheduleSeenLoaded
		if act == nil || act.MachineId == "" || act.OpId == 0 {
			return nil, true
		}
		snap := ss.Machines[act.MachineId]
		if snap == nil || !snap.SeenLoading || snap.SeenLoadOpID == 0 || snap.SeenLoadOpID != act.OpId {
			return nil, true
		}
		c.m.schedActive = true
		toks := make([]schedule.SeenToken, 0, len(act.Tokens))
		for _, pt := range act.Tokens {
			if pt != nil {
				toks = append(toks, schedule.SeenToken{TaskID: pt.TaskId, RunID: pt.RunId})
			}
		}
		snap.SeenLoading = false
		snap.SeenLoadOpID = 0
		snap.SeenLoaded = true
		out := ss.Seen.LoadSeen(act.MachineId, toks, act.Found)
		effects = append(effects, seenOutcomeEffects(ss, out)...)
		c.m.markScheduleDirty(
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
		)
		return effects, true

	case *corev1.ScheduleEvent_ScheduleLocalContext:
		wasActive := c.m.schedActive
		c.m.schedActive = true
		if k.ScheduleLocalContext != nil {
			lc := k.ScheduleLocalContext
			if lc.LocalTimezone != "" {
				ss.LocalTimezone = lc.LocalTimezone
			}
			if lc.TomorrowStartMs != 0 {
				ss.TomorrowStartMs = lc.TomorrowStartMs
			}
			if lc.DayAfterTomorrowStartMs != 0 {
				ss.DayAfterTomorrowStartMs = lc.DayAfterTomorrowStartMs
			}
		}
		if !wasActive {
			c.reconcileSchedules(ctx, &effects)
		}
		if len(ss.Machines) > 0 || ss.Detail != nil || ss.ActiveFormKey != "" {
			c.m.markAllScheduleScreensDirty()
		}
		return effects, true

	case *corev1.ScheduleEvent_ScheduleRefresh:
		c.m.schedActive = true
		if k.ScheduleRefresh != nil {
			mid := k.ScheduleRefresh.Value
			if mid != "" {
				if snap := ss.Machines[mid]; snap != nil {
					snap.PendingRefresh = true
					snap.HasFetchedOnce = false
				}
			} else {
				for _, snap := range ss.Machines {
					if snap != nil {
						snap.PendingRefresh = true
						snap.HasFetchedOnce = false
					}
				}
			}
			c.reconcileSchedules(ctx, &effects)
			c.m.markScheduleDirty(
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
			)
		}
		return effects, true

	case *corev1.ScheduleEvent_ScheduleListOpen:
		wasActive := c.m.schedActive
		c.m.schedActive = true
		if k.ScheduleListOpen != nil && k.ScheduleListOpen.GetValue() {
			ss.Seen.ShowList()
			if !wasActive {
				c.reconcileSchedules(ctx, &effects)
			}
			c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES)
		}
		return effects, true

	case *corev1.ScheduleEvent_ScheduleSelectTask:
		if k.ScheduleSelectTask != nil {
			ss.SelectedMachineID = k.ScheduleSelectTask.MachineId
			ss.SelectedTaskID = k.ScheduleSelectTask.TaskId
			c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES)
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleMarkRead:
		if k.ScheduleMarkRead != nil {
			if k.ScheduleMarkRead.AllFresh {
				mids := make([]string, 0, len(ss.Machines))
				for mid := range ss.Machines {
					mids = append(mids, mid)
				}
				slices.Sort(mids)
				for _, mid := range mids {
					snap := ss.Machines[mid]
					if snap == nil {
						continue
					}
					for _, t := range snap.Tasks {
						if !schedule.Visible(t) {
							continue
						}
						if ss.Seen.HasNewResult(mid, t) {
							out := ss.Seen.MarkRead(mid, t)
							effects = append(effects, seenOutcomeEffects(ss, out)...)
						}
					}
				}
			} else {
				for _, ref := range k.ScheduleMarkRead.Tasks {
					if ref == nil {
						continue
					}
					if t := findSchedTask(ss, ref.MachineId, ref.TaskId); t != nil {
						out := ss.Seen.MarkRead(ref.MachineId, t)
						effects = append(effects, seenOutcomeEffects(ss, out)...)
					}
				}
			}
			c.m.markScheduleDirty(
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
			)
		}
		return effects, true

	case *corev1.ScheduleEvent_ScheduleMarkUnread:
		if k.ScheduleMarkUnread != nil {
			mid, tid := k.ScheduleMarkUnread.MachineId, k.ScheduleMarkUnread.TaskId
			if t := findSchedTask(ss, mid, tid); t != nil {
				out := ss.Seen.MarkUnread(mid, t)
				effects = append(effects, seenOutcomeEffects(ss, out)...)
			}
			if k.ScheduleMarkUnread.Value && ss.Detail != nil && ss.Detail.MachineID == mid && ss.Detail.TaskID == tid {
				ss.Seen.CloseTask(mid, tid)
				ss.Detail = nil
				effects = append(effects, navEffect(corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_LIST, "", "", "", "", 0, ""))
			}
			c.m.markScheduleDirty(
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
			)
		}
		return effects, true

	case *corev1.ScheduleEvent_ScheduleDetailOpen:
		c.m.schedActive = true
		if k.ScheduleDetailOpen != nil {
			mid, tid := k.ScheduleDetailOpen.MachineId, k.ScheduleDetailOpen.TaskId
			if ss.Detail == nil || ss.Detail.MachineID != mid || ss.Detail.TaskID != tid {
				ss.Detail = &screens.ScheduleDetailState{
					MachineID:           mid,
					TaskID:              tid,
					ExpandedQuietGroups: make(map[string]bool),
				}
			}
			ss.SelectedMachineID = mid
			ss.SelectedTaskID = tid
			out := ss.Seen.OpenTask(mid, tid)
			effects = append(effects, seenOutcomeEffects(ss, out)...)
			c.captureDetailResultIfNeeded(mid, tid)
			c.reconcileSchedules(ctx, &effects)
			c.m.markScheduleDirty(
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
			)
		}
		return effects, true

	case *corev1.ScheduleEvent_ScheduleDetailHide:
		if k.ScheduleDetailHide != nil {
			mid, tid := k.ScheduleDetailHide.MachineId, k.ScheduleDetailHide.TaskId
			ss.Seen.HideTask(mid, tid)
			if ss.Detail != nil && ss.Detail.MachineID == mid && ss.Detail.TaskID == tid {
				ss.Detail.ResultCaptured = false
			}
			c.m.markScheduleDirty(
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
			)
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleDetailClose:
		if k.ScheduleDetailClose != nil {
			mid, tid := k.ScheduleDetailClose.MachineId, k.ScheduleDetailClose.TaskId
			ss.Seen.CloseTask(mid, tid)
			if ss.Detail != nil && ss.Detail.MachineID == mid && ss.Detail.TaskID == tid {
				ss.Detail = nil
			}
			c.m.markScheduleDirty(
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
				corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
			)
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleDetailShowLatestResult:
		if k.ScheduleDetailShowLatestResult != nil {
			mid, tid := k.ScheduleDetailShowLatestResult.MachineId, k.ScheduleDetailShowLatestResult.TaskId
			if t := findSchedTask(ss, mid, tid); t != nil {
				if latest := schedule.LatestNotification(t); latest != nil {
					if ss.Detail == nil || ss.Detail.MachineID != mid || ss.Detail.TaskID != tid {
						ss.Detail = &screens.ScheduleDetailState{
							MachineID:           mid,
							TaskID:              tid,
							ExpandedQuietGroups: make(map[string]bool),
						}
					}
					ss.Detail.PinnedResultID = latest.ID
					ss.Detail.ResultCaptured = true
					c.reconcileSchedules(ctx, &effects)
					c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL)
				}
			}
		}
		return effects, true

	case *corev1.ScheduleEvent_ScheduleDetailToggleQuietGroup:
		if k.ScheduleDetailToggleQuietGroup != nil {
			act := k.ScheduleDetailToggleQuietGroup
			if ss.Detail == nil || ss.Detail.MachineID != act.MachineId || ss.Detail.TaskID != act.TaskId {
				ss.Detail = &screens.ScheduleDetailState{
					MachineID:           act.MachineId,
					TaskID:              act.TaskId,
					ExpandedQuietGroups: make(map[string]bool),
				}
			}
			if ss.Detail.ExpandedQuietGroups == nil {
				ss.Detail.ExpandedQuietGroups = make(map[string]bool)
			}
			ss.Detail.ExpandedQuietGroups[act.Value] = !ss.Detail.ExpandedQuietGroups[act.Value]
			c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL)
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleDetailShowAllRuns:
		if k.ScheduleDetailShowAllRuns != nil {
			act := k.ScheduleDetailShowAllRuns
			if ss.Detail == nil || ss.Detail.MachineID != act.MachineId || ss.Detail.TaskID != act.TaskId {
				ss.Detail = &screens.ScheduleDetailState{
					MachineID:           act.MachineId,
					TaskID:              act.TaskId,
					ExpandedQuietGroups: make(map[string]bool),
				}
			}
			ss.Detail.ShowAllRuns = act.Value
			c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL)
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleDetailOpenRun:
		if k.ScheduleDetailOpenRun != nil {
			act := k.ScheduleDetailOpenRun
			if t := findSchedTask(ss, act.MachineId, act.TaskId); t != nil {
				for _, r := range schedule.AllRuns(t) {
					if r.ID == act.Value && r.SessionID != "" {
						effects = append(effects, navEffect(
							corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_SESSION,
							act.MachineId, act.TaskId, r.SessionID, r.ID, r.FirstSeq(), "",
						))
						break
					}
				}
			}
		}
		return effects, true

	case *corev1.ScheduleEvent_ScheduleOperate:
		if k.ScheduleOperate != nil {
			c.handleScheduleOperate(ctx, k.ScheduleOperate, &effects)
		}
		return effects, true

	case *corev1.ScheduleEvent_ScheduleSetNotify:
		if k.ScheduleSetNotify != nil {
			c.handleScheduleSetNotify(ctx, k.ScheduleSetNotify)
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleAbandonMutation:
		if k.ScheduleAbandonMutation != nil {
			c.handleScheduleAbandonMutation(ctx, k.ScheduleAbandonMutation)
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleRetryMutation:
		if k.ScheduleRetryMutation != nil {
			c.handleScheduleRetryMutation(ctx, k.ScheduleRetryMutation)
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleFormOpen:
		c.m.schedActive = true
		c.clearProjectSearch(ctx)
		if k.ScheduleFormOpen != nil {
			c.handleScheduleFormOpen(ctx, k.ScheduleFormOpen, &effects)
		}
		return effects, true

	case *corev1.ScheduleEvent_ScheduleFormClose:
		c.clearProjectSearch(ctx)
		if k.ScheduleFormClose != nil {
			c.handleScheduleFormClose(k.ScheduleFormClose)
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleFormSetMessage:
		if k.ScheduleFormSetMessage != nil {
			if f := c.resolveFormByKey(k.ScheduleFormSetMessage.FormKey); f != nil && scheduleFormEditable(ss, f) {
				f.Message = k.ScheduleFormSetMessage.Value
				f.Dirty = true
				c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
			}
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleFormSetTitle:
		if k.ScheduleFormSetTitle != nil {
			if f := c.resolveFormByKey(k.ScheduleFormSetTitle.FormKey); f != nil && scheduleFormEditable(ss, f) {
				f.Title = schedule.NameInput(k.ScheduleFormSetTitle.Value)
				f.Dirty = true
				c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
			}
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleFormSetNotify:
		if k.ScheduleFormSetNotify != nil {
			if f := c.resolveFormByKey(k.ScheduleFormSetNotify.FormKey); f != nil && scheduleFormEditable(ss, f) {
				f.NotifyOnFinish = k.ScheduleFormSetNotify.Value
				f.Dirty = true
				c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
			}
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleFormSelectProject:
		c.clearProjectSearch(ctx)
		if k.ScheduleFormSelectProject != nil {
			c.handleScheduleFormSelectProject(ctx, k.ScheduleFormSelectProject)
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleFormSelectMachine:
		if k.ScheduleFormSelectMachine != nil {
			c.handleScheduleFormSelectMachine(ctx, k.ScheduleFormSelectMachine)
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleFormSelectAgent:
		if k.ScheduleFormSelectAgent != nil {
			c.handleScheduleFormSelectAgent(ctx, k.ScheduleFormSelectAgent)
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleFormSelectModel:
		if k.ScheduleFormSelectModel != nil {
			c.handleScheduleFormSelectModel(k.ScheduleFormSelectModel)
		}
		return nil, true

	case *corev1.ScheduleEvent_ScheduleFormUpdateTiming:
		if k.ScheduleFormUpdateTiming != nil {
			c.handleScheduleFormUpdateTiming(ctx, k.ScheduleFormUpdateTiming, &effects)
		}
		return effects, true

	case *corev1.ScheduleEvent_ScheduleFormSubmit:
		if k.ScheduleFormSubmit != nil {
			c.handleScheduleFormSubmit(ctx, k.ScheduleFormSubmit, &effects)
		}
		return effects, true

	case *corev1.ScheduleEvent_ScheduleFormRetryModels:
		if k.ScheduleFormRetryModels != nil {
			if f := c.resolveFormByKey(k.ScheduleFormRetryModels.FormKey); f != nil {
				effMachine := f.MachineID
				if effMachine == "" {
					effMachine = f.Config.MachineID
				}
				if effMachine != "" {
					delete(st.MachineModels, screens.MachineAgentKey{
						MachineID: effMachine,
						Agent:     lists.EffectiveAgent(f.Config.Agent),
					})
					delete(st.MachineSettings, effMachine)
					c.m.stateDirty |= domMachineModels | domMachineSettings
					c.m.maybeFetchMachineConfig(ctx, effMachine, f.Config.Agent)
				}
			}
		}
		return nil, true
	}

	return nil, false
}

func (c *Core) resolveFormByKey(formKey string) *screens.ScheduleFormState {
	ss := ensureSchedState(c.m.state)
	if formKey == "" {
		formKey = ss.ActiveFormKey
	}
	return ss.Forms[formKey]
}

func (c *Core) handleScheduleOperate(ctx *sync.StepContext, act *corev1.ScheduleOperateAction, effects *[]*corev1.Effect) {
	ss := ensureSchedState(c.m.state)
	t := findSchedTask(ss, act.MachineId, act.TaskId)
	var opName string
	var cmd *v1.Command

	switch act.Operation {
	case corev1.ScheduleOperationKind_SCHEDULE_OPERATION_KIND_PAUSE:
		opName = "pause"
	case corev1.ScheduleOperationKind_SCHEDULE_OPERATION_KIND_RESUME:
		opName = "resume"
	case corev1.ScheduleOperationKind_SCHEDULE_OPERATION_KIND_CANCEL:
		opName = "cancel"
	case corev1.ScheduleOperationKind_SCHEDULE_OPERATION_KIND_RUN:
		opName = "run"
	case corev1.ScheduleOperationKind_SCHEDULE_OPERATION_KIND_RECOVER:
		if t == nil {
			return
		}
		sysCancelled := t.Status == "cancelled" && schedule.Visible(t)
		switch {
		case sysCancelled && schedule.OneShot(t):
			formKey := c.openEditFormForTask(ctx, corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TIMING, act.MachineId, act.TaskId, ss.LocalTimezone)
			if formKey != "" {
				*effects = append(*effects, navEffect(
					corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_FORM_TIMING,
					act.MachineId, act.TaskId, "", "", 0, formKey,
				))
			}
			return
		case sysCancelled:
			opName = "update"
			raw, err := schedule.EncodeSpec(t.Spec)
			if err != nil {
				return
			}
			cmd = &v1.Command{
				Kind: &v1.Command_Schedule{
					Schedule: &v1.ScheduleRequest{
						Operation:        "update",
						TaskId:           act.TaskId,
						SpecJson:         raw,
						ExpectedRevision: t.Revision,
					},
				},
			}
		case schedule.FailedOnce(t):
			opName = "run"
		default:
			opName = "resume"
		}
	default:
		return
	}

	if cmd == nil {
		var expRev uint64
		if t != nil {
			expRev = t.Revision
		}
		cmd = &v1.Command{
			Kind: &v1.Command_Schedule{
				Schedule: &v1.ScheduleRequest{
					Operation:        opName,
					TaskId:           act.TaskId,
					ExpectedRevision: expRev,
				},
			},
		}
	}

	slotKey := "schedule_op:" + act.MachineId + "/" + act.TaskId
	mutKey := "op:" + act.MachineId + "/" + act.TaskId
	c.submitSchedTaskMutation(ctx, slotKey, mutKey, act.MachineId, act.TaskId, "", opName, cmdKindScheduleOperate, cmd)
}

func (c *Core) handleScheduleSetNotify(ctx *sync.StepContext, act *corev1.ScheduleTaskBoolAction) {
	ss := ensureSchedState(c.m.state)
	t := findSchedTask(ss, act.MachineId, act.TaskId)
	if t == nil {
		return
	}
	spec := t.Spec
	if act.Value {
		spec.Notify = ""
	} else {
		spec.Notify = "agent_only"
	}
	c.submitTaskUpdateSpec(ctx, act.MachineId, act.TaskId, "", "notify", t.Revision, spec)
}

func (c *Core) submitTaskUpdateSpec(ctx *sync.StepContext, machineID, taskID, formKey, opName string, revision uint64, spec schedule.Spec) {
	raw, err := schedule.EncodeSpec(spec)
	if err != nil {
		return
	}
	slotKey := "schedule_op:" + machineID + "/" + taskID
	mutKey := "op:" + machineID + "/" + taskID
	cmd := &v1.Command{
		Kind: &v1.Command_Schedule{
			Schedule: &v1.ScheduleRequest{
				Operation:        "update",
				TaskId:           taskID,
				SpecJson:         raw,
				ExpectedRevision: revision,
			},
		},
	}
	c.submitSchedTaskMutation(ctx, slotKey, mutKey, machineID, taskID, formKey, opName, cmdKindScheduleUpdate, cmd)
}

func (c *Core) handleScheduleAbandonMutation(ctx *sync.StepContext, act *corev1.ScheduleMutationRef) {
	ss := ensureSchedState(c.m.state)
	if act.FormKey != "" {
		if form := c.resolveFormByKey(act.FormKey); form != nil {
			isCreate := form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW ||
				form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION
			if isCreate {
				slotKey := "schedule_create:" + form.FormKey
				c.m.sync.AbandonAttempt(ctx, slotKey)
				delete(c.m.frozenSchedOps, slotKey)
				clearSchedMutation(ss.Mutations["form:"+form.FormKey])
				form.FrozenSpec = nil
				form.SubmittedSpecJSON = ""
				c.m.markAllScheduleScreensDirty()
				return
			}
			if form.MachineID != "" && form.TaskID != "" {
				slotKey := "schedule_op:" + form.MachineID + "/" + form.TaskID
				c.m.sync.AbandonAttempt(ctx, slotKey)
				delete(c.m.frozenSchedOps, slotKey)
				clearSchedMutation(ss.Mutations["op:"+form.MachineID+"/"+form.TaskID])
				form.FrozenSpec = nil
				c.m.markAllScheduleScreensDirty()
				return
			}
		}
	}
	if act.MachineId != "" && act.TaskId != "" {
		slotKey := "schedule_op:" + act.MachineId + "/" + act.TaskId
		c.m.sync.AbandonAttempt(ctx, slotKey)
		delete(c.m.frozenSchedOps, slotKey)
		clearSchedMutation(ss.Mutations["op:"+act.MachineId+"/"+act.TaskId])
		c.m.markAllScheduleScreensDirty()
	}
}

func (c *Core) handleScheduleRetryMutation(ctx *sync.StepContext, act *corev1.ScheduleMutationRef) {
	ss := ensureSchedState(c.m.state)
	var slotKey, mutKey string
	if act.FormKey != "" {
		if form := c.resolveFormByKey(act.FormKey); form != nil {
			isCreate := form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW ||
				form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION
			if isCreate {
				slotKey = "schedule_create:" + form.FormKey
				mutKey = "form:" + form.FormKey
			} else if form.MachineID != "" && form.TaskID != "" {
				slotKey = "schedule_op:" + form.MachineID + "/" + form.TaskID
				mutKey = "op:" + form.MachineID + "/" + form.TaskID
			}
		}
	}
	if slotKey == "" && act.MachineId != "" && act.TaskId != "" {
		slotKey = "schedule_op:" + act.MachineId + "/" + act.TaskId
		mutKey = "op:" + act.MachineId + "/" + act.TaskId
	}
	frozen, ok := c.m.frozenSchedOps[slotKey]
	if !ok || frozen.cmd == nil {
		if act.FormKey != "" {
			var ignored []*corev1.Effect
			c.handleScheduleFormSubmit(ctx, &corev1.ScheduleFormBoolAction{
				FormKey: act.FormKey,
				Value:   true,
			}, &ignored)
		}
		return
	}
	mut := ensureSchedMutation(ss, mutKey)
	if mut.Busy {
		return
	}
	reqID, dispatched := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
		SlotKey:   slotKey,
		MachineID: frozen.machineID,
		Command:   frozen.cmd,
	})
	if reqID != "" {
		c.m.pendingCmdMeta[reqID] = frozen.meta
	}
	if dispatched {
		mut.Busy = true
		mut.ErrorText = nil
		mut.NoticeText = nil
	}
	c.m.markAllScheduleScreensDirty()
}

func (c *Core) settleScheduleCommand(sc sync.SettledCommand, meta cmdMeta, effects *[]*corev1.Effect, _ *sync.DirtyFlags) {
	st := c.m.state
	ss := ensureSchedState(st)
	markRefresh := func(mid string) {
		if mid == "" {
			return
		}
		if snap := ss.Machines[mid]; snap != nil {
			snap.PendingRefresh = true
		}
		c.m.schedRefreshPending = true
	}

	switch meta.kind {
	case cmdKindScheduleList:
		snap := ensureSchedMachine(ss, meta.machineID)
		if snap.InFlightReqID != "" && sc.RequestID != "" && snap.InFlightReqID != sc.RequestID {
			return
		}
		snap.InFlightReqID = ""
		snap.Loading = false
		if sc.Category == outcome.Executed && sc.ErrorCode == "" && sc.Result != nil && sc.Result.GetSchedule() != nil {
			tasks, err := schedule.DecodeTaskList(sc.Result.GetSchedule().GetResultJson())
			if err != nil {
				snap.Error = ""
				snap.ErrorText = text.Plain(err.Error())
			} else {
				snap.Tasks = tasks
				snap.Live = true
				snap.Cached = false
				snap.Error = ""
				snap.ErrorText = nil
				snap.HasFetchedOnce = true
				snap.FetchedRevision = meta.revision
				if mac := c.m.findMachine(meta.machineID); mac != nil && mac.Meta != nil && mac.Meta.ScheduleRevision > snap.FetchedRevision {
					// Queue another fetch if a newer ScheduleRevision arrived while list was in flight.
					snap.PendingRefresh = true
					c.m.schedRefreshPending = true
				}
				out := ss.Seen.Observe(meta.machineID, tasks, true)
				*effects = append(*effects, seenOutcomeEffects(ss, out)...)
				if ss.Detail != nil && ss.Detail.MachineID == meta.machineID {
					c.captureDetailResultIfNeeded(meta.machineID, ss.Detail.TaskID)
				}
				if sc.SealedResult != nil && len(sc.Result.GetSchedule().GetResultJson()) > 0 {
					if c.m.sync.CanUseMachineCache(meta.machineID) {
						if sealedBytes, err := proto.Marshal(sc.SealedResult); err == nil && len(sealedBytes) > 0 {
							eff := &corev1.ScheduleWriteCacheEffect{
								MachineId: meta.machineID,
								Blob:      encodeScheduleCacheBlob(sc.RequestID, sealedBytes),
							}
							*effects = append(*effects, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_ScheduleWriteCache{ScheduleWriteCache: eff}}))
						}
					} else {
						*effects = append(*effects, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_ScheduleDeleteCache{
							ScheduleDeleteCache: &corev1.ScheduleDeleteCacheEffect{MachineId: meta.machineID},
						}}),
						)
					}
				}
			}
		} else {
			snap.HasFetchedOnce = true
			snap.FetchedRevision = meta.revision
			snap.Error = sc.ErrorCode
			snap.ErrorText = screens.ReasonText(sc.ErrorReason)
			if snap.Error == "" && text.IsEmpty(snap.ErrorText) {
				snap.Error = "failed"
			}
		}
		c.m.markScheduleDirty(
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
		)

	case cmdKindScheduleCreate:
		slotKey := "schedule_create:" + meta.formKey
		mutKey := "form:" + meta.formKey
		mut := ensureSchedMutation(ss, mutKey)
		mut.Busy = false
		form := ss.Forms[meta.formKey]
		if sc.Category == outcome.Executed && sc.ErrorCode == "" {
			delete(c.m.frozenSchedOps, slotKey)
			clearSchedMutation(mut)
			var task *schedule.Task
			if sc.Result != nil && sc.Result.GetSchedule() != nil {
				task, _ = schedule.DecodeTask(sc.Result.GetSchedule().GetResultJson())
			}
			isSession := form != nil && form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION
			var taskID string
			if task != nil && task.ID != "" {
				taskID = task.ID
				snap := ensureSchedMachine(ss, meta.machineID)
				upsertSchedTask(snap, task)
				out := ss.Seen.Observe(meta.machineID, snap.Tasks, false)
				*effects = append(*effects, seenOutcomeEffects(ss, out)...)
				if !isSession && task.Spec.Target.Type == "resume_session" {
					isSession = true
				}
			}
			if form != nil {
				form.Open = false
				form.Dirty = false
				form.FrozenSpec = nil
				form.SubmittedSpecJSON = ""
			}
			delete(ss.Forms, meta.formKey)
			if ss.ActiveFormKey == meta.formKey {
				ss.ActiveFormKey = ""
			}
			markRefresh(meta.machineID)
			if isSession || taskID == "" {
				*effects = append(*effects, navEffect(corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_CLOSE_FORM, meta.machineID, taskID, "", "", 0, meta.formKey))
			} else {
				*effects = append(*effects, navEffect(corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_DETAIL, meta.machineID, taskID, "", "", 0, meta.formKey))
			}
		} else if sc.Category == outcome.Unknown {
			mut.Frozen = sc.Frozen || !sc.Expired
			mut.Expired = sc.Expired
			mut.ErrorText = screens.ReasonText(sc.ErrorReason)
			if sc.Expired {
				delete(c.m.frozenSchedOps, slotKey)
				if form != nil {
					form.FrozenSpec = nil
				}
			}
		} else {
			delete(c.m.frozenSchedOps, slotKey)
			mut.Frozen = false
			mut.Expired = false
			mut.ErrorText = screens.ReasonText(sc.ErrorReason)
			if text.IsEmpty(mut.ErrorText) && sc.ErrorCode != "" {
				mut.ErrorText = text.Plain(sc.ErrorCode)
			}
			if form != nil {
				form.FrozenSpec = nil
			}
		}
		c.m.markAllScheduleScreensDirty()

	case cmdKindScheduleOperate, cmdKindScheduleUpdate:
		slotKey := "schedule_op:" + meta.machineID + "/" + meta.taskID
		mutKey := "op:" + meta.machineID + "/" + meta.taskID
		mut := ensureSchedMutation(ss, mutKey)
		mut.Busy = false
		if sc.Category == outcome.Executed && sc.ErrorCode == "" {
			delete(c.m.frozenSchedOps, slotKey)
			clearSchedMutation(mut)
			if meta.opName == "run" {
				mut.NoticeText = text.Msg(text.KeyScheduleRequestedARunNowTheAutomaticScheduleIsUnchanged)
			}
			if sc.Result != nil && sc.Result.GetSchedule() != nil {
				if task, err := schedule.DecodeTask(sc.Result.GetSchedule().GetResultJson()); err == nil && task != nil && task.ID != "" {
					snap := ensureSchedMachine(ss, meta.machineID)
					upsertSchedTask(snap, task)
					out := ss.Seen.Observe(meta.machineID, snap.Tasks, false)
					*effects = append(*effects, seenOutcomeEffects(ss, out)...)
					if meta.formKey != "" {
						if f := ss.Forms[meta.formKey]; f != nil {
							f.BaseTask = schedule.CloneTask(task)
						}
					}
				}
			}
			if meta.formKey != "" {
				if f := ss.Forms[meta.formKey]; f != nil {
					f.Open = false
					f.Dirty = false
					f.FrozenSpec = nil
					f.SubmittedSpecJSON = ""
				}
				delete(ss.Forms, meta.formKey)
				if ss.ActiveFormKey == meta.formKey {
					ss.ActiveFormKey = ""
				}
				*effects = append(*effects, navEffect(corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_CLOSE_FORM, meta.machineID, meta.taskID, "", "", 0, meta.formKey))
			}
			if meta.opName == "cancel" {
				if ss.Detail != nil && ss.Detail.MachineID == meta.machineID && ss.Detail.TaskID == meta.taskID {
					ss.Seen.CloseTask(meta.machineID, meta.taskID)
					ss.Detail = nil
				}
				if ss.SelectedMachineID == meta.machineID && ss.SelectedTaskID == meta.taskID {
					ss.SelectedMachineID = ""
					ss.SelectedTaskID = ""
				}
				*effects = append(*effects, navEffect(corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_LIST, "", "", "", "", 0, ""))
			}
			markRefresh(meta.machineID)
		} else if sc.Category == outcome.Conflict && sc.Result != nil && sc.Result.ConflictKind == "business" {
			delete(c.m.frozenSchedOps, slotKey)
			mut.Frozen = false
			mut.Expired = false
			mut.ErrorText = text.Msg(text.KeyErrorsTheTaskWasJustChangedUpdatedToTheLatest)
			if meta.formKey != "" {
				if f := ss.Forms[meta.formKey]; f != nil {
					f.Open = false
					f.Dirty = false
					f.FrozenSpec = nil
				}
				delete(ss.Forms, meta.formKey)
				if ss.ActiveFormKey == meta.formKey {
					ss.ActiveFormKey = ""
				}
				*effects = append(*effects, navEffect(corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_CLOSE_FORM, meta.machineID, meta.taskID, "", "", 0, meta.formKey))
			}
			markRefresh(meta.machineID)
		} else if sc.Category == outcome.Unknown {
			mut.Frozen = sc.Frozen || !sc.Expired
			mut.Expired = sc.Expired
			mut.ErrorText = screens.ReasonText(sc.ErrorReason)
			if sc.Expired {
				delete(c.m.frozenSchedOps, slotKey)
			}
		} else {
			delete(c.m.frozenSchedOps, slotKey)
			mut.Frozen = false
			mut.Expired = false
			mut.ErrorText = screens.ReasonText(sc.ErrorReason)
			if text.IsEmpty(mut.ErrorText) && sc.ErrorCode != "" {
				mut.ErrorText = text.Plain(sc.ErrorCode)
			}
		}
		c.m.markAllScheduleScreensDirty()
	}
}
