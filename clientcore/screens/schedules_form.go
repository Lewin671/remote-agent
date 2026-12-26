package screens

import (
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func buildTimingDraftView(form *ScheduleFormState, editable, busy bool) *corev1.ScheduleTimingDraftView {
	d := form.Timing
	var intervalHint *corev1.Text
	if d.Kind == schedule.TimingInterval {
		intervalHint = text.Msg(text.KeyScheduleTheFirstRunIsAfterAFullIntervalTo)
	}
	weekdays := make([]int32, 0, len(d.Weekdays))
	for _, wd := range d.Weekdays {
		weekdays = append(weekdays, int32(wd))
	}
	doneEnabled := editable && (d.Kind != schedule.TimingWeekly || len(d.Weekdays) > 0)
	isEditTiming := form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TIMING
	doneLabel := text.Msg(text.KeyCommonDone)
	if isEditTiming && busy {
		doneLabel = text.Msg(text.KeyScheduleAndroidSaving)
	}
	showJitter := d.Kind == schedule.TimingDaily || d.Kind == schedule.TimingWeekly
	var jitterLabel, jitterHint *corev1.Text
	var jitterOptions []*corev1.ScheduleJitterOptionView
	if showJitter {
		jitterLabel = text.Msg(text.KeyScheduleJitterLabel)
		selected := max(d.JitterMinutes, 0)
		if selected > 0 {
			jitterHint = text.Msg(text.KeyScheduleJitterHint)
		}
		mins := schedule.JitterOptionMinutes(selected)
		jitterOptions = make([]*corev1.ScheduleJitterOptionView, 0, len(mins))
		for _, m := range mins {
			var lbl *corev1.Text
			if m == 0 {
				lbl = text.Msg(text.KeyScheduleJitterNone)
			} else {
				lbl = text.Msg(text.KeyScheduleJitterWithinMinutes, text.Int("count", m))
			}
			jitterOptions = append(jitterOptions, &corev1.ScheduleJitterOptionView{
				Minutes:  m,
				Label:    lbl,
				Selected: m == selected,
			})
		}
	}
	untilDefaultTime, untilDefaultSec := d.DefaultUntilWall()
	return &corev1.ScheduleTimingDraftView{
		Kind:               mapTimingKindProto(d.Kind),
		Date:               d.Date,
		Time:               d.Time,
		Zone:               d.Zone,
		Workdays:           d.Workdays,
		Weekdays:           weekdays,
		Interval:           d.Interval,
		Unit:               mapIntervalUnitProto(d.Unit),
		End:                mapTimingEndProto(d.End),
		Count:              d.Count,
		UntilDate:          d.UntilDate,
		UntilMs:            d.UntilMs,
		ShowIntervalHint:   d.Kind == schedule.TimingInterval,
		IntervalHint:       intervalHint,
		TimingError:        form.TimingError,
		TimingDoneEnabled:  doneEnabled,
		ShowJitter:         showJitter,
		JitterOptions:      jitterOptions,
		JitterLabel:        jitterLabel,
		JitterHint:         jitterHint,
		AtMs:               d.AtMs,
		TimingRevision:     form.TimingRevision,
		ShowTimezone:       d.NeedsZone(),
		Dirty:              !d.EqualDraft(form.TimingBaseline),
		ShowMutation:       isEditTiming,
		DoneLabel:          doneLabel,
		AppliedSeq:         form.TimingAppliedSeq,
		UntilDefaultTime:   untilDefaultTime,
		UntilDefaultSecond: untilDefaultSec,
	}
}

// BuildScheduleForm constructs the ScheduleFormViewModel for create or edit drafts.
func BuildScheduleForm(st *State, formKey string) *corev1.ScheduleFormViewModel {
	if st == nil {
		st = NewState(nil)
	}
	ss := ensureScheduleState(st)
	bounds := scheduleBounds(st)

	key := formKey
	if key == "" {
		key = ss.ActiveFormKey
	}
	form := ss.Forms[key]
	if form == nil {
		return &corev1.ScheduleFormViewModel{
			FormKey: key,
			Open:    false,
		}
	}

	isCreate := form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW ||
		form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION
	isSessionCreate := form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION
	isNewSessionConfig := form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW ||
		form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TARGET ||
		form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_MODE

	mutKey := "form:" + form.FormKey
	if !isCreate && form.MachineID != "" && form.TaskID != "" {
		mutKey = "op:" + form.MachineID + "/" + form.TaskID
	}
	mut := ss.Mutations[mutKey]
	var busy, frozen bool
	if mut != nil {
		busy = mut.Busy
		frozen = mut.Frozen
	}
	editable := !busy && !frozen

	msgValid := schedule.MessageValid(form.Message)
	msgTooLong := len(form.Message) > schedule.MessageMaxBytes
	var msgErr *corev1.Text
	if msgTooLong {
		msgErr = text.Msg(text.KeyScheduleTooLongMaximum32Kb)
	}
	autoTitle := schedule.ResolveName("", form.Message)
	var titlePH *corev1.Text
	if strings.TrimSpace(form.Message) == "" {
		titlePH = text.Msg(text.KeyScheduleLeaveBlankToUseTheMessageSFirstSentence)
	} else {
		titlePH = text.Msg(text.KeyScheduleIfBlankUses, text.Str("value", autoTitle))
	}

	// Project & Machine & Agent & Model & Mode resolution.
	var projectNameTxt *corev1.Text
	if form.ProjectKey != "" {
		if pn := lists.ProjectName(form.ProjectKey); pn != "" {
			projectNameTxt = text.Plain(pn)
		} else {
			projectNameTxt = text.Plain(form.ProjectKey)
		}
	} else {
		projectNameTxt = text.Msg(text.KeyProjectsChoose)
	}

	cfg := form.Config
	effMachineID := form.MachineID
	if effMachineID == "" {
		effMachineID = cfg.MachineID
	}
	if isSessionCreate {
		if s := findSessionEntry(st, form.SessionID); s != nil {
			effMachineID = s.MachineID
		}
	}

	var startSettled = true
	if form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW && form.ProjectKey != "" {
		var pickMac string
		if form.MachineChosen || form.ConfigChosen {
			pickMac = cfg.MachineID
		}
		var pickAgent v1.Agent
		if form.AgentOverride != v1.Agent_AGENT_UNSPECIFIED {
			pickAgent = form.AgentOverride
		} else if form.ConfigChosen {
			pickAgent = cfg.Agent
		}
		res := lists.ResolveProjectStart(&st.World, form.ProjectKey, pickMac, pickAgent, nil, false)
		startSettled = res.Settled
		if !form.ConfigInitialized && res.Found {
			cfg = res.Config
			cfg.Agent = lists.EffectiveAgent(cfg.Agent)
			effMachineID = cfg.MachineID
		}
	}
	cfg.Agent = lists.EffectiveAgent(cfg.Agent)

	mac := findMachine(st, effMachineID)
	machineName := lists.MachineName(mac, effMachineID)
	var mMeta *v1.MachineMeta
	if mac != nil {
		mMeta = mac.Meta
	}
	installedAgents := lists.MachineAgents(mMeta)

	// Machine choices.
	lockMachine := !isCreate || isSessionCreate
	machineChoices := make([]*corev1.ScheduleMachineOptionView, 0, len(st.World.Machines))
	for _, m := range st.World.Machines {
		if m == nil {
			continue
		}
		sup := schedule.Supported(m, st.World.ClientVersion)
		onl := lists.MachineReachable(m)
		var note *corev1.Text
		if !sup {
			note = text.Msg(text.KeyScheduleUpdateRemoteAgentOnThisComputerToUseScheduled)
		} else if !onl {
			note = text.Msg(text.KeyScheduleTheComputerIsOfflineConnectToCreateTasks)
		}
		machineChoices = append(machineChoices, &corev1.ScheduleMachineOptionView{
			MachineId: m.ID,
			Name:      lists.MachineName(m, m.ID),
			Online:    onl,
			Supported: sup,
			Selected:  m.ID == effMachineID,
			Note:      note,
		})
	}

	agentOpts := make([]*corev1.AgentOptionView, 0, len(installedAgents))
	for _, a := range installedAgents {
		agentOpts = append(agentOpts, &corev1.AgentOptionView{
			Agent:       a,
			DisplayName: lists.AgentInfo(a).Name,
			Installed:   true,
			Selected:    a == cfg.Agent,
		})
	}

	modelsEntry := st.MachineModels[MachineAgentKey{MachineID: effMachineID, Agent: cfg.Agent}]
	settingsEntry := st.MachineSettings[effMachineID]
	var modelsResp *v1.ListModelsResponse
	var hasModels, modelsLoading bool
	var modelsErrTxt *corev1.Text
	if modelsEntry != nil {
		modelsResp = modelsEntry.Response
		hasModels = modelsEntry.Loaded && modelsResp != nil
		modelsLoading = modelsEntry.Loading
		modelsErrTxt = modelsEntry.ErrorText
		if text.IsEmpty(modelsErrTxt) && modelsEntry.Error != "" {
			modelsErrTxt = text.Plain(modelsEntry.Error)
		}
	}
	var daemonSettings *v1.DaemonSettings
	if settingsEntry != nil && settingsEntry.Loaded {
		daemonSettings = settingsEntry.Settings
	}
	var modelList []*v1.ModelInfo
	if hasModels {
		modelList = modelsResp.Models
	}
	efforts, selectedEffort := lists.EffortChoices(cfg, modelsResp, daemonSettings)
	pickedModel := lists.ProjectModel(cfg, modelsResp, daemonSettings)
	machineDefOrch := lists.DefaultsFor(daemonSettings, cfg.Agent).Orchestrator
	pickedIsOrch := lists.IsOrchestratorModel(pickedModel)
	var orchPanel *corev1.OrchestratorPanelView
	orchestratorSummary := ""
	if pickedIsOrch {
		orchPanel = buildOrchestratorPanelView(pickedModel.Orchestrator, cfg.Orchestrator, machineDefOrch, cfg.Model)
		orchestratorSummary = lists.FormatOrchestratorSummary(pickedModel.Orchestrator, cfg.Orchestrator, machineDefOrch, cfg.Model)
	}

	defaultSlug := lists.DefaultsFor(daemonSettings, cfg.Agent).Model
	if defaultSlug == "" && modelsResp != nil {
		defaultSlug = modelsResp.DefaultModel
	}
	defaultModelName := lists.ModelLabel(modelList, hasModels, defaultSlug, cfg.Agent)
	var defaultModelLabel *corev1.Text
	if defaultModelName != "" {
		defaultModelLabel = text.Msg(text.KeyModelsDefaultNamed, text.Str("model", defaultModelName))
	} else {
		defaultModelLabel = text.Msg(text.KeyModelsDefault)
	}
	var modelLabel *corev1.Text
	if cfg.Model == "" {
		modelLabel = text.Msg(text.KeyModelsDefault)
	} else {
		modelLabel = text.Plain(lists.ModelLabel(modelList, hasModels, cfg.Model, cfg.Agent))
	}
	modelOpts := make([]*corev1.ModelOptionView, 0, len(modelList))
	for _, mi := range modelList {
		if mi == nil || mi.Slug == "" {
			continue
		}
		dispName := mi.DisplayName
		if dispName == "" {
			dispName = lists.AgentModelLabel(cfg.Agent, mi.Slug)
		}
		checked := cfg.Model != "" && (mi.Slug == cfg.Model || (lists.IsOrchestratorModel(mi) && lists.IsOrchestratorSlug(cfg.Model)))
		trailingHint := ""
		if lists.IsOrchestratorModel(mi) && !pickedIsOrch {
			trailingHint = lists.FormatOrchestratorSummary(mi.Orchestrator, nil, machineDefOrch, mi.Slug)
		}
		modelOpts = append(modelOpts, &corev1.ModelOptionView{
			Slug:         mi.Slug,
			DisplayName:  dispName,
			Checked:      checked,
			TrailingHint: trailingHint,
		})
	}
	markFoldedModelOptions(modelList, modelOpts)

	panelEnabled := editable && (len(modelList) > 0 || !modelsLoading)
	if modelsLoading {
		modelsErrTxt = nil
	}
	panelState := corev1.NewSessionModelPanelState_NEW_SESSION_MODEL_PANEL_STATE_READY
	var panelLoadingTxt *corev1.Text
	switch {
	case modelsLoading && len(modelOpts) == 0:
		panelState = corev1.NewSessionModelPanelState_NEW_SESSION_MODEL_PANEL_STATE_LOADING
		if machineName != "" {
			panelLoadingTxt = text.Msg(text.KeyModelsReadingMachine, text.Str("name", machineName))
		} else {
			panelLoadingTxt = text.Msg(text.KeyNewSessionReadingSettings)
		}
	case !modelsLoading && !text.IsEmpty(modelsErrTxt) && len(modelOpts) == 0:
		panelState = corev1.NewSessionModelPanelState_NEW_SESSION_MODEL_PANEL_STATE_ERROR
	}
	panelEfforts, effortTitle, effortNote := effortControl(efforts, cfg.Effort)
	modelPanel := &corev1.ScheduleModelPanelView{
		ModelsError:         modelsErrTxt,
		DefaultModelLabel:   defaultModelLabel,
		DefaultModelChecked: cfg.Model == "",
		Models:              modelOpts,
		EffortChoices:       panelEfforts,
		SelectedEffort:      selectedEffort,
		PanelEnabled:        panelEnabled,
		PanelState:          panelState,
		LoadingText:         panelLoadingTxt,
		EffortTitle:         effortTitle,
		EffortNote:          effortNote,
		Orchestrator:        orchPanel,
	}

	dm := lists.DefaultModeOf(mac, cfg.Agent)
	effectiveMode := cfg.Mode
	if effectiveMode == v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED {
		effectiveMode = dm.Mode
	}
	planBlocked := isNewSessionConfig && effectiveMode == v1.ApprovalMode_APPROVAL_MODE_PLAN
	modeMissing := isNewSessionConfig && effectiveMode == v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED

	var modeLabel *corev1.Text
	if effectiveMode != v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED {
		modeLabel = modeNameText(effectiveMode)
	}
	if text.IsEmpty(modeLabel) {
		modeLabel = text.Msg(text.KeyScheduleSelectPermissions)
	}
	modeChoices := []*corev1.ScheduleModeOptionView{
		{
			Mode:     v1.ApprovalMode_APPROVAL_MODE_ASK,
			Label:    text.Msg(text.KeyModesAsk),
			Selected: effectiveMode == v1.ApprovalMode_APPROVAL_MODE_ASK,
			Enabled:  true,
		},
		{
			Mode:     v1.ApprovalMode_APPROVAL_MODE_AUTO,
			Label:    text.Msg(text.KeyModesAuto),
			Selected: effectiveMode == v1.ApprovalMode_APPROVAL_MODE_AUTO,
			Enabled:  true,
		},
		{
			Mode:     v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS,
			Label:    text.Msg(text.KeyModesFullAccess),
			IsDanger: true,
			Selected: effectiveMode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS,
			Enabled:  true,
		},
		{
			Mode:           v1.ApprovalMode_APPROVAL_MODE_PLAN,
			Label:          text.Msg(text.KeyModesPlan),
			Selected:       effectiveMode == v1.ApprovalMode_APPROVAL_MODE_PLAN,
			Enabled:        false,
			DisabledReason: text.Msg(text.KeySchedulePlanModeCannotCreateExecutionTasksChooseOtherPermissions),
		},
	}

	// Notices & submit readiness.
	supported := schedule.Supported(mac, st.World.ClientVersion)
	writable := schedule.Writable(&st.World, effMachineID)

	cutOff := linkDown(st, mac)

	var notices []*corev1.ScheduleFormNoticeView
	if effMachineID != "" && !supported {
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_WARN,
			Text:     text.Msg(text.KeyScheduleUpdateRemoteAgentOnThisComputerToUseScheduled),
		})
	} else if cutOff {
		// This device is the one cut off, whatever the computer is.
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_WARN,
			Text:     linkDownText(st),
		})
	} else if effMachineID != "" && !writable && !linkSettling(st, mac) {
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_WARN,
			Text:     text.Msg(text.KeyScheduleTheComputerIsOfflineConnectToCreateTasks),
		})
	}
	if isNewSessionConfig && !startSettled && !cutOff {
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_INFO,
			Text:     text.Msg(text.KeyNewSessionReadingPrevious),
		})
	}
	if planBlocked {
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_WARN,
			Text:     text.Msg(text.KeySchedulePlanModeCannotCreateExecutionTasksChooseOtherPermissions),
		})
	}
	if modeMissing && form.ProjectKey != "" {
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_INFO,
			Text:     text.Msg(text.KeyScheduleSelectExplicitPermissionsBeforeCreatingAScheduledTask),
		})
	}
	if isSessionCreate && form.Trigger.Type == "interval" {
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_INFO,
			Text:     text.Msg(text.KeyScheduleTheFirstRunIsAfterAFullIntervalTo),
		})
	}
	if isCreate {
		hint := text.Msg(text.KeyScheduleEachRunOpensANewConversationGroupedUnderThisSchedules)
		if isSessionCreate {
			hint = text.Msg(text.KeyScheduleMessagesWillGoToTheCurrentConversationAndWait)
		}
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_INFO,
			Text:     hint,
		})
		if !form.NotifyOnFinish {
			notices = append(notices, &corev1.ScheduleFormNoticeView{
				Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_INFO,
				Text:     text.Msg(text.KeyScheduleNotifyOnCompletionByDefaultWhenOffOnlyThe),
			})
		}
	}

	canSubmit := true
	var disabledReason *corev1.Text
	switch {
	case busy:
		canSubmit = false
		disabledReason = text.Msg(text.KeyScheduleReadOnlyBusy)
	case mut != nil && mut.Expired:
		canSubmit = false
		disabledReason = text.Msg(text.KeyErrorsThePreviousOperationSOutcomeIsStillUnknownReload)
	case !writable && !frozen:
		canSubmit = false
		disabledReason = offlineOrUnsupportedReason(st, effMachineID)
	case (form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW ||
		form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION ||
		form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_MESSAGE) && !msgValid && form.FrozenSpec == nil:
		canSubmit = false
		if msgTooLong {
			disabledReason = msgErr
		} else {
			disabledReason = text.Msg(text.KeyScheduleMessageRequired)
		}
	case isNewSessionConfig && form.ProjectKey == "":
		canSubmit = false
		disabledReason = text.Msg(text.KeyScheduleProjectRequired)
	case isNewSessionConfig && planBlocked:
		canSubmit = false
		disabledReason = text.Msg(text.KeySchedulePlanModeCannotCreateExecutionTasksChooseOtherPermissions)
	case isNewSessionConfig && modeMissing:
		canSubmit = false
		disabledReason = text.Msg(text.KeyScheduleSelectExplicitPermissionsBeforeCreatingAScheduledTask)
	case form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW && !startSettled && !form.ConfigChosen:
		canSubmit = false
		disabledReason = text.Msg(text.KeyNewSessionReadingPrevious)
	case !isCreate && form.BaseTask != nil && form.BaseTask.Active != nil &&
		form.Mode != corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_RENAME:
		canSubmit = false
		disabledReason = text.Msg(text.KeyScheduleReadOnlyActiveRun)
	}

	var submitLabel *corev1.Text
	if isCreate {
		switch {
		case busy:
			submitLabel = text.Msg(text.KeyScheduleCreating)
		case frozen:
			submitLabel = text.Msg(text.KeyScheduleRetryCreation)
		default:
			submitLabel = text.Msg(text.KeyScheduleCreate)
		}
	} else {
		switch {
		case busy:
			submitLabel = text.Msg(text.KeyScheduleAndroidSaving)
		case frozen:
			submitLabel = text.Msg(text.KeyScheduleRetrySameRequest)
		default:
			submitLabel = text.Msg(text.KeyCommonSave)
		}
	}

	requiresFullAccess := isNewSessionConfig && effectiveMode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS && !frozen
	var fullConfirmTitle, fullConfirmBody, fullConfirmAction *corev1.Text
	if requiresFullAccess {
		fullConfirmTitle = text.Msg(text.KeyScheduleRunWithFullAccess)
		if isCreate {
			fullConfirmBody = text.Msg(text.KeyScheduleNoApprovalIsRequiredForAnyOperationWheneverThis)
		} else {
			fullConfirmBody = text.Msg(text.KeyScheduleNoApprovalWillBeRequiredForFutureRunsExisting)
		}
		fullConfirmAction = text.Msg(text.KeyModesFullAccess)
	}

	hasUnsaved := form.Dirty
	switch form.Mode {
	case corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_MESSAGE:
		if form.BaseTask != nil {
			hasUnsaved = form.Message != form.BaseTask.Spec.Message
		}
	case corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_RENAME:
		if form.BaseTask != nil {
			_, hasUnsaved = schedule.RenamedSpec(form.BaseTask, form.Title)
		}
	case corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TIMING:
		hasUnsaved = !form.Timing.EqualDraft(form.TimingBaseline)
	}

	return &corev1.ScheduleFormViewModel{
		FormKey:                   form.FormKey,
		Mode:                      form.Mode,
		Open:                      form.Open,
		MachineId:                 effMachineID,
		TaskId:                    form.TaskID,
		SessionId:                 form.SessionID,
		ProjectKey:                form.ProjectKey,
		LockMachine:               lockMachine,
		Message:                   form.Message,
		MessageTooLong:            msgTooLong,
		MessageError:              msgErr,
		Title:                     form.Title,
		TitlePlaceholder:          titlePH,
		AutoTitle:                 autoTitle,
		NotifyOnFinish:            form.NotifyOnFinish,
		TimingSummary:             schedule.TimingText(form.Trigger, bounds),
		Timing:                    buildTimingDraftView(form, editable, busy),
		ProjectName:               projectNameTxt,
		HasProject:                form.ProjectKey != "",
		MachineName:               machineName,
		MachineSelectable:         !lockMachine && len(st.World.Machines) > 1,
		MachineChoices:            machineChoices,
		Agent:                     cfg.Agent,
		AgentName:                 lists.AgentInfo(cfg.Agent).Name,
		AvailableAgents:           agentOpts,
		Model:                     cfg.Model,
		Effort:                    selectedEffort,
		ModelLabel:                modelLabel,
		EffortLabel:               selectedEffort,
		OrchestratorSummary:       orchestratorSummary,
		ModelPanel:                modelPanel,
		ApprovalMode:              effectiveMode,
		ApprovalModeLabel:         modeLabel,
		ApprovalModeIsDanger:      effectiveMode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS,
		ModeChoices:               modeChoices,
		RequiresFullAccessConfirm: requiresFullAccess,
		Editable:                  editable,
		CanSubmit:                 canSubmit,
		SubmitLabel:               submitLabel,
		SubmitDisabledReason:      disabledReason,
		HasUnsavedChanges:         hasUnsaved,
		Notices:                   notices,
		Mutation:                  mutationView(mut, isCreate),
		FullAccessConfirmTitle:    fullConfirmTitle,
		FullAccessConfirmBody:     fullConfirmBody,
		FullAccessConfirmAction:   fullConfirmAction,
	}
}
