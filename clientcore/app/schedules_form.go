package app

import (
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func scheduleFormEditable(ss *screens.ScheduleState, f *screens.ScheduleFormState) bool {
	if ss == nil || f == nil {
		return false
	}
	var mut *screens.ScheduleMutationState
	if f.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW ||
		f.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION {
		mut = ss.Mutations["form:"+f.FormKey]
	} else if f.MachineID != "" && f.TaskID != "" {
		mut = ss.Mutations["op:"+f.MachineID+"/"+f.TaskID]
	}
	return mut == nil || (!mut.Busy && !mut.Frozen)
}

func defaultTimingAndTrigger(nowMs int64, zone string, bounds schedule.CalendarBounds) (schedule.TimingDraft, schedule.Trigger) {
	td := schedule.NewTimingDraft(nowMs, zone, bounds)
	tr, _ := td.BuildTrigger(schedule.TimingBuildInput{NowMs: nowMs})
	if tr.Type == "" {
		tr = schedule.Trigger{Type: "daily", At: "08:00", Timezone: td.Zone}
	}
	return td, tr
}

func (c *Core) openEditFormForTask(ctx *sync.StepContext, mode corev1.ScheduleFormMode, machineID, taskID, localZone string) string {
	st := c.m.state
	ss := ensureSchedState(st)
	task := findSchedTask(ss, machineID, taskID)
	if task == nil {
		return ""
	}
	if localZone == "" {
		localZone = ss.LocalTimezone
	}
	formKey := "edit:" + machineID + "/" + taskID
	bounds := schedBounds(st)
	nowMs := c.m.sync.NowMs()
	td := schedule.TimingDraftFromTrigger(task.Spec.Trigger, nowMs, localZone, bounds)

	form := &screens.ScheduleFormState{
		FormKey:        formKey,
		Mode:           mode,
		Open:           true,
		MachineID:      machineID,
		TaskID:         taskID,
		Message:        task.Spec.Message,
		Title:          task.Spec.Title,
		NotifyOnFinish: task.Spec.NotifyOnFinish(),
		Trigger:        task.Spec.Trigger,
		Timing:         td,
		TimingBaseline: td.Clone(),
		TimingRevision: 1,
		BaseTask:       schedule.CloneTask(task),
	}
	if task.Spec.Target.Type == "resume_session" {
		form.SessionID = task.Spec.Target.Session
	} else {
		form.ProjectKey = task.Spec.Target.Cwd
		form.Config = lists.StartConfig{
			MachineID:    machineID,
			Cwd:          task.Spec.Target.Cwd,
			Agent:        schedAgentByIDString(task.Spec.Target.Agent),
			Model:        task.Spec.Target.Model,
			Effort:       task.Spec.Target.Effort,
			Mode:         schedApprovalFromString(task.Spec.Target.Mode),
			Orchestrator: schedOrchToProto(task.Spec.Target.Orchestrator),
		}
		form.ConfigInitialized = true
		c.m.maybeFetchMachineConfig(ctx, machineID, form.Config.Agent)
	}
	if mut := ss.Mutations["op:"+machineID+"/"+taskID]; mut != nil && !mut.Busy && !mut.Frozen {
		mut.ErrorText = nil
	}
	ss.Forms[formKey] = form
	ss.ActiveFormKey = formKey
	c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
	return formKey
}

func (c *Core) handleScheduleFormOpen(ctx *sync.StepContext, act *corev1.ScheduleFormOpenAction, effects *[]*corev1.Effect) {
	st := c.m.state
	ss := ensureSchedState(st)
	if act.LocalTimezone != "" {
		ss.LocalTimezone = act.LocalTimezone
	}
	localZone := act.LocalTimezone
	if localZone == "" {
		localZone = ss.LocalTimezone
	}
	bounds := schedBounds(st)

	switch act.Mode {
	case corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW:
		formKey := "create:new"
		if existing := ss.Forms[formKey]; existing != nil && existing.Open {
			mut := ss.Mutations["form:"+formKey]
			if existing.Dirty || (mut != nil && (mut.Busy || mut.Frozen)) {
				ss.ActiveFormKey = formKey
				c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
				return
			}
		}
		projKey := act.ProjectKey
		if projKey == "" && st.Scope != nil && !st.Scope.AllProjects && st.Scope.Key != "" {
			projKey = st.Scope.Key
		}
		if projKey == "" {
			projKey = st.StandaloneProjectKey
		}
		if projKey == "" {
			projRes := lists.BuildProjects(&st.World, "", st.RememberedScope, st.RememberedScopeToken, nil, st.Scope)
			for _, p := range projRes.Listed {
				if p != nil && !p.Hidden && p.Key != "" {
					projKey = p.Key
					break
				}
			}
		}
		nowMs := c.m.sync.NowMs()
		td, tr := defaultTimingAndTrigger(nowMs, localZone, bounds)
		form := &screens.ScheduleFormState{
			FormKey:        formKey,
			Mode:           corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW,
			Open:           true,
			MachineID:      act.MachineId,
			ProjectKey:     projKey,
			Trigger:        tr,
			Timing:         td,
			TimingBaseline: td.Clone(),
			TimingRevision: 1,
			CreationKey:    formKey,
		}
		if projKey != "" {
			psr := lists.ResolveProjectStart(&st.World, projKey, act.MachineId, 0, nil, false)
			if psr.Found {
				form.Config = psr.Config
				form.Config.Agent = lists.EffectiveAgent(form.Config.Agent)
				form.MachineID = form.Config.MachineID
				form.ConfigInitialized = true
				form.MachineChosen = act.MachineId != ""
			} else if act.MachineId != "" {
				form.Config = lists.StartConfig{
					MachineID: act.MachineId,
					Cwd:       projKey,
					Agent:     lists.DefaultAgent,
				}
				form.MachineChosen = true
			}
		}
		ss.Forms[formKey] = form
		ss.ActiveFormKey = formKey
		c.reconcileScheduleForm(ctx, form)
		c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)

	case corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION:
		formKey := "create:session:" + act.SessionId
		if existing := ss.Forms[formKey]; existing != nil && existing.Open {
			mut := ss.Mutations["form:"+formKey]
			if existing.Dirty || (mut != nil && (mut.Busy || mut.Frozen)) {
				ss.ActiveFormKey = formKey
				c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
				return
			}
		}
		mid := act.MachineId
		if mid == "" {
			if s := c.m.sync.SessionEntry(act.SessionId); s != nil {
				mid = s.MachineID
			}
		}
		nowMs := c.m.sync.NowMs()
		td, tr := defaultTimingAndTrigger(nowMs, localZone, bounds)
		form := &screens.ScheduleFormState{
			FormKey:        formKey,
			Mode:           corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION,
			Open:           true,
			MachineID:      mid,
			SessionID:      act.SessionId,
			Trigger:        tr,
			Timing:         td,
			TimingBaseline: td.Clone(),
			TimingRevision: 1,
			CreationKey:    formKey,
		}
		ss.Forms[formKey] = form
		ss.ActiveFormKey = formKey
		c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)

	case corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TIMING,
		corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TARGET,
		corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_MODE,
		corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_MESSAGE,
		corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_RENAME:
		c.openEditFormForTask(ctx, act.Mode, act.MachineId, act.TaskId, localZone)
	}
	_ = effects
}

func (c *Core) handleScheduleFormClose(act *corev1.ScheduleFormBoolAction) {
	ss := ensureSchedState(c.m.state)
	formKey := act.FormKey
	if formKey == "" {
		formKey = ss.ActiveFormKey
	}
	form := ss.Forms[formKey]
	if form == nil {
		return
	}
	if act.Value {
		delete(ss.Forms, formKey)
	} else {
		form.Open = false
	}
	if ss.ActiveFormKey == formKey {
		ss.ActiveFormKey = ""
	}
	c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
}

func (c *Core) handleScheduleFormSelectProject(ctx *sync.StepContext, act *corev1.ScheduleFormSelectProjectAction) {
	st := c.m.state
	ss := ensureSchedState(st)
	form := c.resolveFormByKey(act.FormKey)
	if form == nil || !scheduleFormEditable(ss, form) {
		return
	}
	locked := form.Mode != corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW
	form.ProjectKey = act.ProjectKey
	form.Config.Cwd = act.ProjectKey
	if !locked && act.MachineId != "" {
		form.MachineID = act.MachineId
		form.Config.MachineID = act.MachineId
		form.MachineChosen = true
	}
	var pickMac string
	if locked {
		pickMac = form.MachineID
	} else if form.MachineChosen || form.ConfigChosen {
		pickMac = form.Config.MachineID
	}
	var pickAgent v1.Agent
	if form.ConfigChosen {
		pickAgent = form.AgentOverride
		if pickAgent == v1.Agent_AGENT_UNSPECIFIED {
			pickAgent = form.Config.Agent
		}
	}
	psr := lists.ResolveProjectStart(&st.World, act.ProjectKey, pickMac, pickAgent, nil, false)
	if psr.Found && !form.ConfigChosen {
		form.Config = psr.Config
		form.Config.Agent = lists.EffectiveAgent(form.Config.Agent)
		if locked {
			form.Config.MachineID = form.MachineID
		} else {
			form.MachineID = form.Config.MachineID
		}
		form.ConfigInitialized = true
	} else if locked {
		form.Config.MachineID = form.MachineID
	} else if act.MachineId != "" {
		form.Config.MachineID = act.MachineId
	}
	form.Dirty = true
	c.reconcileScheduleForm(ctx, form)
	c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
}

func (c *Core) handleScheduleFormSelectMachine(ctx *sync.StepContext, act *corev1.ScheduleFormStringAction) {
	ss := ensureSchedState(c.m.state)
	form := c.resolveFormByKey(act.FormKey)
	if form == nil || act.Value == "" || form.Mode != corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW || !scheduleFormEditable(ss, form) {
		return
	}
	mac := c.m.findMachine(act.Value)
	var agents []v1.Agent
	if mac != nil {
		agents = lists.MachineAgents(mac.Meta)
	}
	form.MachineID = act.Value
	form.Config = lists.SwitchMachine(form.Config, act.Value, agents)
	form.Config.Agent = lists.EffectiveAgent(form.Config.Agent)
	form.ConfigInitialized = true
	form.ConfigChosen = true
	form.ModelChosen = false
	form.MachineChosen = true
	form.AgentOverride = form.Config.Agent
	form.Dirty = true
	c.applyScheduleModelDefaults(form)
	c.m.maybeFetchMachineConfig(ctx, act.Value, form.Config.Agent)
	c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
}

func (c *Core) handleScheduleFormSelectAgent(ctx *sync.StepContext, act *corev1.ScheduleFormSelectAgentAction) {
	st := c.m.state
	ss := ensureSchedState(st)
	form := c.resolveFormByKey(act.FormKey)
	if form == nil || !scheduleFormEditable(ss, form) {
		return
	}
	effAgent := lists.EffectiveAgent(act.Agent)
	form.AgentOverride = effAgent
	effMac := form.MachineID
	if effMac == "" {
		effMac = form.Config.MachineID
	}
	psr := lists.ResolveProjectStart(&st.World, form.ProjectKey, effMac, effAgent, nil, false)
	form.Config = lists.SwitchAgent(psr.Config, &form.Config, effAgent)
	form.Config.Agent = lists.EffectiveAgent(form.Config.Agent)
	if effMac != "" {
		form.Config.MachineID = effMac
	}
	if form.ProjectKey != "" {
		form.Config.Cwd = form.ProjectKey
	}
	form.ConfigInitialized = true
	form.ConfigChosen = true
	form.ModelChosen = false
	form.Dirty = true
	c.applyScheduleModelDefaults(form)
	if effMac != "" {
		c.m.maybeFetchMachineConfig(ctx, effMac, form.Config.Agent)
	}
	c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
}

func (c *Core) handleScheduleFormSelectModel(act *corev1.ScheduleFormSelectModelAction) {
	ss := ensureSchedState(c.m.state)
	form := c.resolveFormByKey(act.FormKey)
	if form == nil || !scheduleFormEditable(ss, form) {
		return
	}
	form.Config.Agent = lists.EffectiveAgent(form.Config.Agent)
	effMachineID := form.MachineID
	if effMachineID == "" {
		effMachineID = form.Config.MachineID
	}
	orchModel, machineDefOrch := c.m.orchestratorModelFor(effMachineID, form.Config.Agent)
	applyStartConfigModelPatch(
		&form.Config,
		orchModel,
		machineDefOrch,
		act.Model,
		act.Effort,
		act.OrchestratorPlannerModel,
		act.OrchestratorPlannerEffort,
		act.OrchestratorExecutorModel,
		act.OrchestratorExecutorEffort,
	)
	if act.Mode != nil {
		form.Config.Mode = *act.Mode
	}
	if act.Model != nil || act.Effort != nil ||
		act.OrchestratorPlannerModel != nil || act.OrchestratorPlannerEffort != nil ||
		act.OrchestratorExecutorModel != nil || act.OrchestratorExecutorEffort != nil {
		form.ModelChosen = true
	}
	form.ConfigInitialized = true
	form.ConfigChosen = true
	form.Dirty = true
	c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
}

func (c *Core) handleScheduleFormUpdateTiming(ctx *sync.StepContext, act *corev1.ScheduleFormUpdateTimingAction, effects *[]*corev1.Effect) {
	st := c.m.state
	ss := ensureSchedState(st)
	form := c.resolveFormByKey(act.FormKey)
	if form == nil {
		return
	}
	bounds := schedBounds(st)
	nowMs := c.m.sync.NowMs()
	if nowMs == 0 {
		nowMs = bounds.Cal.NowMs
	}
	if act.ResetDraft {
		if form.Trigger.Type != "" {
			form.Timing = schedule.TimingDraftFromTrigger(form.Trigger, nowMs, ss.LocalTimezone, bounds)
		} else {
			form.Timing = schedule.NewTimingDraft(nowMs, ss.LocalTimezone, bounds)
		}
		form.TimingBaseline = form.Timing.Clone()
		form.TimingRevision++
		form.TimingError = nil
		c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
		return
	}
	if !scheduleFormEditable(ss, form) {
		return
	}
	if act.Apply && act.ExpectedRevision != nil && *act.ExpectedRevision != form.TimingRevision {
		c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
		return
	}

	d := form.Timing
	fieldEdited := false
	if act.Kind != nil {
		if k := timingKindFromProto(*act.Kind); k != 0 {
			if k == schedule.TimingOnce && d.Kind != schedule.TimingOnce && d.Date == "" && d.AtMs == 0 {
				def := schedule.NewTimingDraft(nowMs, d.Zone, bounds)
				d.Date = def.Date
				if d.Time == "" {
					d.Time = def.Time
				}
			}
			d.Kind = k
			fieldEdited = true
		}
	}
	if act.Date != nil {
		d.Date = *act.Date
		d.AtEdited = true
		d.AtMs = 0
		fieldEdited = true
	}
	if act.Time != nil {
		d.Time = *act.Time
		if d.Kind == schedule.TimingOnce {
			d.AtEdited = true
			d.AtMs = 0
		}
		fieldEdited = true
	}
	if act.Zone != nil {
		resUntilDate := ""
		if act.UntilDate != nil {
			resUntilDate = *act.UntilDate
		}
		var resUntilMs int64
		if act.UntilMs != nil {
			resUntilMs = *act.UntilMs
		}
		d = d.InZone(*act.Zone, resUntilDate, resUntilMs, bounds)
		fieldEdited = true
	} else {
		if act.UntilDate != nil {
			d.UntilDate = *act.UntilDate
			d.UntilEdited = true
			fieldEdited = true
		}
		if act.UntilMs != nil {
			d.UntilMs = *act.UntilMs
			fieldEdited = true
		}
	}
	if act.Workdays != nil {
		d.Workdays = *act.Workdays
		fieldEdited = true
	}
	if act.ReplaceWeekdays {
		wds := make([]int, 0, len(act.Weekdays))
		for _, w := range act.Weekdays {
			wds = append(wds, int(w))
		}
		d.Weekdays = wds
		fieldEdited = true
	}
	if act.Interval != nil {
		d.Interval = *act.Interval
		fieldEdited = true
	}
	if act.Unit != nil {
		if u := intervalUnitFromProto(*act.Unit); u != 0 {
			d.Unit = u
			fieldEdited = true
		}
	}
	if act.End != nil {
		if e := timingEndFromProto(*act.End); e != 0 {
			if e == schedule.EndCount && strings.TrimSpace(d.Count) == "" {
				d.Count = "10"
			}
			d.End = e
			fieldEdited = true
		}
	}
	if act.Count != nil {
		d.Count = *act.Count
		fieldEdited = true
	}
	if act.JitterMinutes != nil {
		v := *act.JitterMinutes
		if v < 0 {
			v = 0
		}
		d.JitterMinutes = v
		fieldEdited = true
	}

	if fieldEdited {
		form.TimingRevision++
		if !act.Apply {
			form.TimingError = nil
		}
	}
	form.Timing = d

	if act.Apply {
		tr, errTxt := d.BuildTrigger(schedule.TimingBuildInput{
			NowMs:       nowMs,
			AtMs:        act.AtMs,
			UntilMs:     act.UntilMs,
			ZoneValid:   act.ZoneValid,
			AtDSTGap:    act.GetAtDstGap(),
			UntilDSTGap: act.GetUntilDstGap(),
		})
		if errTxt != nil {
			form.TimingError = errTxt
		} else {
			form.Trigger = tr
			form.TimingError = nil
			form.Dirty = true
			form.TimingRevision++
			if form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TIMING {
				c.handleScheduleFormSubmit(ctx, &corev1.ScheduleFormBoolAction{FormKey: form.FormKey, Value: false}, effects)
				return
			}
			form.TimingBaseline = form.Timing.Clone()
			form.TimingAppliedSeq++
		}
	}
	c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
}

func (c *Core) handleScheduleFormSubmit(ctx *sync.StepContext, act *corev1.ScheduleFormBoolAction, effects *[]*corev1.Effect) {
	st := c.m.state
	ss := ensureSchedState(st)
	form := c.resolveFormByKey(act.FormKey)
	if form == nil {
		return
	}

	effMachineID := form.MachineID
	if effMachineID == "" {
		effMachineID = form.Config.MachineID
	}
	if form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION && form.SessionID != "" {
		if s := c.m.sync.SessionEntry(form.SessionID); s != nil {
			effMachineID = s.MachineID
		}
	}
	if !schedule.Writable(&st.World, effMachineID) {
		c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
		return
	}

	isCreate := form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW ||
		form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION

	if isCreate {
		slotKey := "schedule_create:" + form.FormKey
		mutKey := "form:" + form.FormKey
		mut := ensureSchedMutation(ss, mutKey)
		if mut.Busy {
			return
		}
		if mut.Frozen {
			if frozen, ok := c.m.frozenSchedOps[slotKey]; !mut.Expired && ok && frozen.cmd != nil {
				c.handleScheduleRetryMutation(ctx, &corev1.ScheduleMutationRef{
					FormKey: form.FormKey,
				})
			}
			return
		}

		var spec schedule.Spec
		if form.FrozenSpec != nil {
			spec = *form.FrozenSpec
		} else {
			name := schedule.ResolveName(form.Title, form.Message)
			notify := form.NotifyOnFinish
			var target schedule.Target
			if form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION {
				if !schedule.MessageValid(form.Message) {
					return
				}
				target = schedule.Target{
					Type:    "resume_session",
					Session: form.SessionID,
				}
			} else {
				if !schedule.MessageValid(form.Message) || form.ProjectKey == "" {
					return
				}
				mac := c.m.findMachine(effMachineID)
				mode := form.Config.Mode
				if mode == v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED {
					mode = lists.DefaultModeOf(mac, form.Config.Agent).Mode
				}
				if mode == v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED || mode == v1.ApprovalMode_APPROVAL_MODE_PLAN {
					return
				}
				if mode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS && !act.Value {
					return
				}
				targetCfg := form.Config
				targetCfg.MachineID = effMachineID
				target = schedule.Target{
					Type:         "new_session",
					Cwd:          form.ProjectKey,
					Agent:        schedAgentIDString(form.Config.Agent),
					Model:        form.Config.Model,
					Effort:       form.Config.Effort,
					Mode:         screens.ApprovalModeToScheduleString(mode),
					Orchestrator: protoOrchToSched(c.m.effectiveWireOrchestrator(targetCfg)),
				}
			}
			notifyStr := ""
			if !notify {
				notifyStr = "agent_only"
			}
			spec = schedule.Spec{
				Title:   name,
				Message: form.Message,
				Notify:  notifyStr,
				Trigger: form.Trigger,
				Target:  target,
			}
			specCopy := spec
			form.FrozenSpec = &specCopy
		}
		rawSpec, err := schedule.EncodeSpec(spec)
		if err != nil {
			mut.ErrorText = text.Plain(err.Error())
			c.m.markScheduleDirty(corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM)
			return
		}
		form.SubmittedSpecJSON = string(rawSpec)

		cmd := &v1.Command{
			Kind: &v1.Command_Schedule{
				Schedule: &v1.ScheduleRequest{
					Operation: "create",
					SpecJson:  rawSpec,
				},
			},
		}
		c.submitSchedTaskMutation(ctx, slotKey, mutKey, effMachineID, "", form.FormKey, "create", cmdKindScheduleCreate, cmd)
		return
	}

	// Edit existing task modes.
	if mut := ss.Mutations["op:"+effMachineID+"/"+form.TaskID]; mut != nil {
		if mut.Busy {
			return
		}
		if mut.Frozen {
			slotKey := "schedule_op:" + effMachineID + "/" + form.TaskID
			if frozen, ok := c.m.frozenSchedOps[slotKey]; !mut.Expired && ok && frozen.cmd != nil {
				c.handleScheduleRetryMutation(ctx, &corev1.ScheduleMutationRef{
					FormKey:   form.FormKey,
					MachineId: effMachineID,
					TaskId:    form.TaskID,
				})
			}
			return
		}
	}
	base := form.BaseTask
	if form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_RENAME {
		if latest := findSchedTask(ss, effMachineID, form.TaskID); latest != nil {
			base = latest
		}
	}
	if base == nil {
		base = findSchedTask(ss, effMachineID, form.TaskID)
	}
	if base == nil {
		return
	}
	spec := base.Spec
	switch form.Mode {
	case corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TIMING:
		spec.Trigger = form.Trigger
	case corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_MESSAGE:
		if !schedule.MessageValid(form.Message) {
			return
		}
		if form.Message == base.Spec.Message {
			c.handleScheduleFormClose(&corev1.ScheduleFormBoolAction{FormKey: form.FormKey, Value: true})
			*effects = append(*effects, navEffect(corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_CLOSE_FORM, effMachineID, form.TaskID, "", "", 0, form.FormKey))
			return
		}
		spec.Message = form.Message
	case corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_RENAME:
		renamed, changed := schedule.RenamedSpec(base, form.Title)
		if !changed {
			c.handleScheduleFormClose(&corev1.ScheduleFormBoolAction{FormKey: form.FormKey, Value: true})
			*effects = append(*effects, navEffect(corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_CLOSE_FORM, effMachineID, form.TaskID, "", "", 0, form.FormKey))
			return
		}
		spec = renamed
	case corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TARGET,
		corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_MODE:
		mac := c.m.findMachine(effMachineID)
		mode := form.Config.Mode
		if mode == v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED {
			mode = lists.DefaultModeOf(mac, form.Config.Agent).Mode
		}
		if mode == v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED || mode == v1.ApprovalMode_APPROVAL_MODE_PLAN {
			return
		}
		if mode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS && !act.Value {
			mut := ss.Mutations["op:"+effMachineID+"/"+form.TaskID]
			if mut == nil || !mut.Frozen {
				return
			}
		}
		targetCfg := form.Config
		targetCfg.MachineID = effMachineID
		spec.Target = schedule.Target{
			Type:         "new_session",
			Cwd:          form.ProjectKey,
			Agent:        schedAgentIDString(form.Config.Agent),
			Model:        form.Config.Model,
			Effort:       form.Config.Effort,
			Mode:         screens.ApprovalModeToScheduleString(mode),
			Orchestrator: protoOrchToSched(c.m.effectiveWireOrchestrator(targetCfg)),
		}
	}
	c.submitTaskUpdateSpec(ctx, effMachineID, form.TaskID, form.FormKey, "update", base.Revision, spec)
}

func schedOrchToProto(o *schedule.OrchestratorSelection) *v1.OrchestratorSelection {
	if o == nil {
		return nil
	}
	return lists.CloneOrchestrator(&v1.OrchestratorSelection{
		PlannerModel:   o.PlannerModel,
		PlannerEffort:  o.PlannerEffort,
		ExecutorModel:  o.ExecutorModel,
		ExecutorEffort: o.ExecutorEffort,
	})
}

func protoOrchToSched(o *v1.OrchestratorSelection) *schedule.OrchestratorSelection {
	o = lists.CloneOrchestrator(o)
	if o == nil {
		return nil
	}
	return &schedule.OrchestratorSelection{
		PlannerModel:   o.PlannerModel,
		PlannerEffort:  o.PlannerEffort,
		ExecutorModel:  o.ExecutorModel,
		ExecutorEffort: o.ExecutorEffort,
	}
}
