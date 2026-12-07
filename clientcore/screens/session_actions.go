package screens

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/usage"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func buildSessionActions(
	in world.SessionSnapshot,
	st *State,
	ls *lists.Session,
	lm *lists.Machine,
	header *corev1.SessionHeaderView,
	caps lists.AgentCapabilities,
	modelsResp *v1.ListModelsResponse,
	hasModels, modelsLoading bool,
	modelsErrText *corev1.Text,
	modelsErr string,
	ui *SessionUIState,
) *corev1.SessionActionsView {
	sid := ""
	if ls != nil {
		sid = ls.ID
	}
	out := &corev1.SessionActionsView{
		Interrupt:           commandSlotState(ui, "interrupt:"+sid, nil, nil),
		End:                 commandSlotState(ui, "stop:"+sid, nil, nil),
		Rename:              commandSlotState(ui, "rename:"+sid, nil, nil),
		Fork:                commandSlotState(ui, "fork:"+sid, text.Msg(text.KeySessionForkExpired), text.Msg(text.KeySessionForkUnknown)),
		Compact:             commandSlotState(ui, "compact:"+sid, nil, nil),
		SetModel:            commandSlotState(ui, "set_model:"+sid, nil, nil),
		SetMode:             commandSlotState(ui, "set_mode:"+sid, nil, nil),
		RenameMaxCodePoints: lists.TitleMaxCodePoints,
	}
	if !in.Found {
		return out
	}

	if hasReason(modelsErrText, modelsErr) {
		out.ModelsError = text.Msg(text.KeySessionModelsFailed, reasonArg("reason", modelsErrText, modelsErr))
	}

	onlineReady := machineOnlineReady(in.Conn, st.DisplayGrace, header.ComputerOnline, header.ComputerUnlinked, header.ProtocolMismatch, in.AccountControlLost, in.Removed)
	runningTurn := in.Projection != nil && in.Projection.Running
	hasPendingInputs := in.Projection != nil && len(in.Projection.PendingInputs) > 0
	exited := header.Exited

	slotBlocked := func(s *corev1.SessionCommandState) bool {
		return s != nil && (s.Expired || (s.Frozen && !s.CanAbandon))
	}
	slotBlockedReason := func(s *corev1.SessionCommandState) *corev1.Text {
		if s == nil {
			return nil
		}
		if s.StatusText != nil {
			return s.StatusText
		}
		return s.ErrorText
	}

	out.CanInterrupt = onlineReady && !exited && runningTurn && !slotBlocked(out.Interrupt)
	out.CanEnd = onlineReady && !exited && !slotBlocked(out.End)
	machineDisplay := lists.MachineName(lm, "")
	if machineDisplay != "" {
		out.EndConfirmNote = text.Msg(text.KeySessionEndNote, text.Str("agent", caps.Name), text.Str("name", machineDisplay))
	}
	out.CanRename = onlineReady && !slotBlocked(out.Rename)
	if reason := commandFailedReason(out.Rename); reason != nil {
		out.RenameErrorText = text.Msg(text.KeyCommonSaveFailed, text.ArgText("reason", reason))
	}

	// Fork rules: Claude/Codex only, idle, no pending inputs, online.
	out.CanFork = caps.Forks && onlineReady && !runningTurn && !hasPendingInputs
	if caps.Forks {
		switch {
		case !onlineReady:
			out.ForkBlockedReason = text.Msg(text.KeySessionAndroidForkConnected)
		case runningTurn:
			out.ForkBlockedReason = text.Msg(text.KeySessionForkAfterTurn)
		case hasPendingInputs:
			out.ForkBlockedReason = text.Msg(text.KeySessionForkAfterPending)
		}
	}
	out.ForkAction = buildSessionForkAction(caps.Forks, header.ComputerOnline, header.ComputerUnlinked, out.CanFork, out.ForkBlockedReason, out.Fork)

	compactBusy := isCommandBusy(out.Compact)
	out.CanCompact = header.Capabilities.SupportsCompact && onlineReady && !exited && !runningTurn && !slotBlocked(out.Compact) && !compactBusy
	if header.Capabilities.SupportsCompact && slotBlocked(out.Compact) {
		out.CompactNoteText = slotBlockedReason(out.Compact)
	} else if reason := commandFailedReason(out.Compact); reason != nil {
		out.CompactErrorText = text.Msg(text.KeySessionCompactFailed, text.ArgText("reason", reason))
	}

	modelBusy := isCommandBusy(out.SetModel)
	out.CanSwitchModel = caps.SwitchesModelInSession && onlineReady && !exited && !runningTurn && !slotBlocked(out.SetModel) && !modelBusy

	var modelSlice []*v1.ModelInfo
	if modelsResp != nil {
		modelSlice = modelsResp.Models
	}
	picked := lists.FindModel(modelSlice, header.Model)
	var efforts []string
	var activeEffort string
	if picked != nil {
		efforts, activeEffort = lists.EffortChoices(lists.StartConfig{
			Agent:  caps.Agent,
			Model:  picked.Slug,
			Effort: header.Effort,
		}, modelsResp, nil)
	}

	if !caps.SwitchesModelInSession {
		out.ModelSheetState = corev1.SessionModelSheetState_SESSION_MODEL_SHEET_STATE_LOCKED
		switch {
		case picked != nil && picked.DisplayName != "":
			out.LockedModelLabel = text.Plain(picked.DisplayName)
		case header.ModelLabel != "":
			out.LockedModelLabel = text.Plain(header.ModelLabel)
		case header.Model != "":
			out.LockedModelLabel = text.Plain(header.Model)
		default:
			out.LockedModelLabel = text.Msg(text.KeyNewSessionDefaultModel)
		}
		switch {
		case activeEffort != "":
			out.LockedEffortLabel = effortLabelText(activeEffort)
		case header.EffortLabel != nil:
			out.LockedEffortLabel = header.EffortLabel
		case header.Effort != "":
			out.LockedEffortLabel = effortLabelText(header.Effort)
		case picked != nil && picked.DefaultEffort != "":
			out.LockedEffortLabel = effortLabelText(picked.DefaultEffort)
		default:
			out.LockedEffortLabel = text.Msg(text.KeyModelsDefault)
		}
	} else {
		shown := lists.ShownModels(modelSlice, picked, true)
		out.ModelChoices = make([]*corev1.SessionModelChoiceView, 0, len(shown))
		choiceBySlug := make(map[string]*corev1.SessionModelChoiceView, len(shown))
		for _, m := range shown {
			if m == nil {
				continue
			}
			displayName := m.DisplayName
			if displayName == "" {
				displayName = m.Slug
			}
			var note *corev1.Text
			if len(m.Efforts) == 0 {
				note = text.Msg(text.KeySessionNoEffort)
			} else if caps.ShowMaxEffort {
				if last := m.Efforts[len(m.Efforts)-1]; last != "max" && last != "ultra" {
					note = text.Msg(text.KeySessionMaxEffort, text.Str("effort", last))
				}
			}
			mc := &corev1.SessionModelChoiceView{
				Slug:        m.Slug,
				DisplayName: displayName,
				Selected:    lists.ModelIs(header.Model, m.Slug),
				Note:        note,
			}
			out.ModelChoices = append(out.ModelChoices, mc)
			choiceBySlug[m.Slug] = mc
		}
		folded := lists.ShownModels(modelSlice, picked, false)
		out.FoldedModelChoices = make([]*corev1.SessionModelChoiceView, 0, len(folded))
		for _, m := range folded {
			if m == nil {
				continue
			}
			if mc := choiceBySlug[m.Slug]; mc != nil {
				out.FoldedModelChoices = append(out.FoldedModelChoices, mc)
			}
		}
		out.HasMoreModels = len(out.FoldedModelChoices) < len(out.ModelChoices)
		if len(efforts) > 1 {
			for _, eff := range efforts {
				out.EffortChoices = append(out.EffortChoices, &corev1.SessionEffortChoiceView{
					Id:       eff,
					Label:    effortLabelText(eff),
					Selected: eff == activeEffort,
				})
			}
		} else if picked != nil {
			if len(efforts) == 1 {
				out.EffortNote = text.Msg(text.KeyModelsFixedEffort, text.Str("effort", efforts[0]))
			} else {
				name := picked.DisplayName
				if name == "" {
					name = picked.Slug
				}
				out.EffortNote = text.Msg(text.KeySessionNoEffortAdjustment, text.Str("model", name))
			}
		}
		switch {
		case out.ModelsError != nil && len(out.ModelChoices) == 0:
			out.ModelSheetState = corev1.SessionModelSheetState_SESSION_MODEL_SHEET_STATE_ERROR
		case modelsLoading && len(out.ModelChoices) == 0:
			out.ModelSheetState = corev1.SessionModelSheetState_SESSION_MODEL_SHEET_STATE_LOADING
		default:
			out.ModelSheetState = corev1.SessionModelSheetState_SESSION_MODEL_SHEET_STATE_READY
		}
		switch {
		case !onlineReady:
			out.ModelFooterText = text.Msg(text.KeySessionSwitchConnected)
		case runningTurn:
			out.ModelFooterText = text.Msg(text.KeySessionSwitchAfterTurn)
		case slotBlocked(out.SetModel):
			out.ModelFooterText = slotBlockedReason(out.SetModel)
		default:
			out.ModelFooterText = text.Msg(text.KeySessionSwitchIdle)
		}
		targetName := out.SetModel.GetSubmittedSummary()
		if targetName == nil && header.ModelLabel != "" {
			targetName = text.Plain(header.ModelLabel)
		}
		if modelBusy {
			if targetName != nil {
				out.ModelSwitchingText = text.Msg(text.KeySessionSwitchingModel, text.ArgText("model", targetName))
			} else {
				out.ModelSwitchingText = text.Msg(text.KeyModesSwitching)
			}
		}
		if reason := commandFailedReason(out.SetModel); reason != nil {
			if targetName != nil {
				out.ModelErrorText = text.Msg(text.KeySessionModelSwitchFailed, text.ArgText("model", targetName), text.ArgText("reason", reason))
			} else {
				out.ModelErrorText = text.Msg(text.KeyModesSwitchFailed, text.ArgText("reason", reason))
			}
		}
	}

	// Approval mode choices.
	modeBusy := isCommandBusy(out.SetMode)
	canSwitchMode := onlineReady && !exited && !slotBlocked(out.SetMode)
	modeLocked := false
	fullAccessUnavailable := false
	if ls != nil && ls.Info != nil {
		modeLocked = ls.Info.ModeLocked
		fullAccessUnavailable = ls.Info.FullAccessUnavailable
	}
	if _, rawMode := lists.SessionMode(ls); header.ApprovalMode == v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED && rawMode != "" {
		out.ModeTerminalNotice = text.Msg(text.KeyModesCurrentTerminal, text.Str("mode", rawMode))
	}
	if caps.Agent == v1.Agent_AGENT_CLAUDE {
		out.ModePermissionNotice = text.Msg(text.KeyModesPermissionNotice)
	}
	switch {
	case modeBusy:
		out.ModeFooterText = text.Msg(text.KeyModesSwitching)
	case modeLocked:
		out.ModeFooterText = text.Msg(text.KeyModesLockedNote)
	default:
		out.ModeFooterText = text.Msg(text.KeySessionOnlyCurrent)
	}
	if reason := commandFailedReason(out.SetMode); reason != nil {
		out.ModeErrorText = text.Msg(text.KeyModesSwitchFailed, text.ArgText("reason", reason))
	}
	for _, m := range []v1.ApprovalMode{
		v1.ApprovalMode_APPROVAL_MODE_ASK,
		v1.ApprovalMode_APPROVAL_MODE_AUTO,
		v1.ApprovalMode_APPROVAL_MODE_PLAN,
		v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS,
	} {
		reason := lists.SessionModeUnavailableReason(m, modeLocked, fullAccessUnavailable, header.Model, modelSlice, hasModels)
		enabled := reason == lists.ModeAvailable && canSwitchMode && !modeBusy
		selected := header.ApprovalMode == m
		note := modeUnavailableText(reason, caps.Name)
		if note == nil {
			note = modeNoteText(caps, m)
		}
		out.ModeChoices = append(out.ModeChoices, &corev1.SessionModeChoiceView{
			Mode:            m,
			Label:           modeNameText(m),
			Note:            note,
			Selected:        selected,
			Enabled:         enabled,
			Danger:          m == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS && enabled,
			ConfirmRequired: m == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS && !selected,
		})
	}

	out.UsageEntry = buildSessionUsageEntry(st, lm, caps, header.Model)
	out.MenuItems = buildSessionMenuItems(in.Found, header, out, canSwitchMode)
	return out
}

func buildSessionBottomCard(
	in world.SessionSnapshot,
	st *State,
	lm *lists.Machine,
	header *corev1.SessionHeaderView,
	composer *corev1.SessionComposerView,
	ui *SessionUIState,
	sid string,
) *corev1.SessionBottomCardView {
	if header == nil || !header.Found {
		return nil
	}
	unlinked := header.ComputerUnlinked && header.ComputerReachability != corev1.ComputerReachability_COMPUTER_REACHABILITY_UNKNOWN
	if !header.Exited && !unlinked {
		return nil
	}
	out := &corev1.SessionBottomCardView{Visible: true}
	if !header.Exited {
		out.Title = firstText(composer.GetDisabledReason(), text.Msg(text.KeyNewSessionMachineOffline, text.ArgText("name", header.ComputerName)))
		if lm != nil && !header.ComputerOnline {
			if lm.LastSeenMs > 0 {
				out.Body = text.Msg(text.KeySessionOfflineNote, text.ArgText("lastSeen", formatRelativeTime(lm.LastSeenMs, st.Cal)))
			} else {
				out.Body = text.Msg(text.KeyProjectsComputerOffline)
			}
		}
		return out
	}

	resumeCmd := commandSlotState(ui, "resume:"+sid, nil, nil)
	if isCommandBusy(resumeCmd) {
		out.Running = true
		out.Title = text.Msg(text.KeySessionResuming)
		out.Body = text.Msg(text.KeySessionReopenAgent, text.ArgText("name", header.ComputerName), text.Str("agent", header.AgentName))
		return out
	}

	out.Title = text.Msg(text.KeySessionEnded)
	var endedPart, notePart *corev1.Text
	if header.EndedAtMs > 0 {
		endedPart = text.Msg(text.KeySessionEndedAt, text.ArgTimestamp("time", header.EndedAtMs, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE_TIME))
	}
	machineDisplay := lists.MachineName(lm, "")
	switch {
	case in.AccountControlLost || in.Removed:
		notePart = text.Msg(text.KeyErrorsRemoteControlExpiredControlAndNewUploadsArePaused)
	case header.ProtocolMismatch:
		notePart = header.ProtocolMismatchText
	case unlinked || (in.Conn != lists.ConnConnected && !st.DisplayGrace):
		notePart = text.Msg(text.KeySessionConnectResume)
	case !header.ComputerOnline && header.ComputerReachability != corev1.ComputerReachability_COMPUTER_REACHABILITY_UNKNOWN:
		if machineDisplay != "" {
			notePart = text.Msg(text.KeySessionOfflineResume, text.Str("name", machineDisplay))
		} else {
			notePart = text.Msg(text.KeyProjectsComputerOffline)
		}
	case machineDisplay != "":
		notePart = text.Msg(text.KeySessionResumeNote, text.Str("name", machineDisplay))
	}
	out.Body = text.JoinLiteral(" ", endedPart, notePart)

	onlineReady := machineOnlineReady(in.Conn, st.DisplayGrace, header.ComputerOnline, header.ComputerUnlinked, header.ProtocolMismatch, in.AccountControlLost, in.Removed)
	resumeBlocked := resumeCmd != nil && (resumeCmd.Expired || (resumeCmd.Frozen && !resumeCmd.CanAbandon))
	if reason := commandFailedReason(resumeCmd); reason != nil {
		out.ErrorText = text.Msg(text.KeySessionResumeFailed, text.ArgText("reason", reason))
	}
	if onlineReady && !resumeBlocked {
		out.ShowResumeAction = true
		if out.ErrorText != nil {
			out.ResumeLabel = text.Msg(text.KeySessionTryAgain)
		} else {
			out.ResumeLabel = text.Msg(text.KeySessionResume)
			out.ResumePrimary = true
		}
	}
	return out
}

func isCommandBusy(cmd *corev1.SessionCommandState) bool {
	return cmd != nil && (cmd.Busy || cmd.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_PENDING)
}

func commandFailedReason(cmd *corev1.SessionCommandState) *corev1.Text {
	if cmd == nil || isCommandBusy(cmd) {
		return nil
	}
	if cmd.Status != corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED &&
		cmd.Status != corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN {
		return nil
	}
	if cmd.ErrorText != nil {
		return cmd.ErrorText
	}
	if cmd.StatusText != nil {
		return cmd.StatusText
	}
	if cmd.ErrorCode != "" {
		return text.Msg(text.KeyErrorsCommandFailed)
	}
	return nil
}

// SessionSimpleCommandAllowed reports whether a semantic simple session command
// (compact, interrupt, stop) satisfies the same capability/state preconditions
// used to derive SessionActionsView.CanCompact / CanInterrupt / CanEnd.
func SessionSimpleCommandAllowed(
	in world.SessionSnapshot,
	st *State,
	ui *SessionUIState,
	kind corev1.SessionSimpleCommandKind,
) bool {
	if !in.Found || st == nil || in.Session == nil {
		return false
	}
	ls := findListSession(st, in.Session.ID, in.Session)
	lm := findListMachine(st, ls, in.Machine)
	caps := lists.AgentInfo(sessionEffectiveAgent(ls, in.Session))
	header := buildSessionHeader(in, st, ls, lm, caps, nil, false)
	onlineReady := machineOnlineReady(in.Conn, st.DisplayGrace, header.ComputerOnline, header.ComputerUnlinked, header.ProtocolMismatch, in.AccountControlLost, in.Removed)
	runningTurn := in.Projection != nil && in.Projection.Running
	exited := header.Exited
	slotBlocked := func(slotKey string) bool {
		s := commandSlotState(ui, slotKey, nil, nil)
		return s != nil && (s.Expired || (s.Frozen && !s.CanAbandon))
	}
	switch kind {
	case corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_INTERRUPT:
		return onlineReady && !exited && runningTurn && !slotBlocked("interrupt:"+ls.ID)
	case corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_STOP:
		return onlineReady && !exited && !slotBlocked("stop:"+ls.ID)
	case corev1.SessionSimpleCommandKind_SESSION_SIMPLE_COMMAND_KIND_COMPACT:
		return header.Capabilities != nil && header.Capabilities.SupportsCompact &&
			onlineReady && !exited && !runningTurn && !slotBlocked("compact:"+ls.ID)
	default:
		return true
	}
}

func buildSessionMenuItems(found bool, header *corev1.SessionHeaderView, actions *corev1.SessionActionsView, canSwitchMode bool) []*corev1.SessionMenuItemView {
	if header == nil || actions == nil {
		return nil
	}
	forking := actions.Fork != nil && actions.Fork.Busy
	exited := header.Exited
	reachabilityUnknown := header.ComputerReachability == corev1.ComputerReachability_COMPUTER_REACHABILITY_UNKNOWN
	unlinked := header.ComputerUnlinked && !reachabilityUnknown
	inactive := exited || unlinked || (found && !header.ComputerOnline && !reachabilityUnknown)
	items := make([]*corev1.SessionMenuItemView, 0, 10)

	// Group 0: Mode, Model/Settings, Context.
	if !exited && (len(actions.ModeChoices) > 0 || canSwitchMode) {
		items = append(items, &corev1.SessionMenuItemView{
			Kind:      corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_MODE,
			Group:     0,
			Label:     text.Msg(text.KeyModesTitle),
			ValueText: header.ApprovalModeLabel,
			Enabled:   !forking && canSwitchMode,
			Danger:    header.ApprovalMode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS,
		})
	}
	if !exited {
		modelLabel := header.ModelLabel
		if modelLabel == "" {
			modelLabel = header.Model
		}
		label := text.Msg(text.KeySessionSettings)
		if modelLabel != "" {
			label = text.Msg(text.KeyModelsTitle)
		}
		var valParts []*corev1.Text
		if modelLabel != "" {
			valParts = append(valParts, text.Plain(modelLabel))
		}
		if header.EffortLabel != nil {
			valParts = append(valParts, header.EffortLabel)
		} else if header.Effort != "" {
			valParts = append(valParts, text.Plain(header.Effort))
		}
		items = append(items, &corev1.SessionMenuItemView{
			Kind:      corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_MODEL,
			Group:     0,
			Label:     label,
			ValueText: text.JoinLiteral(" · ", valParts...),
			Enabled:   !forking,
		})
	}
	if !exited && header.HasContext {
		items = append(items, &corev1.SessionMenuItemView{
			Kind:      corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_CONTEXT,
			Group:     0,
			Label:     text.Msg(text.KeySessionContext),
			ValueText: text.Msg(text.KeySessionContextUsed, text.Int("percent", int64(header.ContextPercent))),
			Enabled:   !forking,
			Warn:      header.HighContextWarning,
		})
	}

	// Group 1: Project settings, Rename, Fork / Abandon fork, Schedule, Interrupt.
	if header.ProjectKey != "" {
		items = append(items, &corev1.SessionMenuItemView{
			Kind:    corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_PROJECT_SETTINGS,
			Group:   1,
			Label:   text.Msg(text.KeyProjectsAndroidSettings),
			Enabled: !forking,
		})
	}
	if actions.CanRename {
		items = append(items, &corev1.SessionMenuItemView{
			Kind:    corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_RENAME,
			Group:   1,
			Label:   text.Msg(text.KeySessionRename),
			Enabled: !forking,
		})
	}
	if fa := actions.ForkAction; fa != nil && fa.Visible {
		switch {
		case fa.Busy:
			items = append(items, &corev1.SessionMenuItemView{
				Kind:         corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_FORK,
				Group:        1,
				Label:        fa.Label,
				Enabled:      false,
				Busy:         true,
				KeepMenuOpen: true,
			})
		case fa.Abandons:
			items = append(items, &corev1.SessionMenuItemView{
				Kind:         corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_ABANDON_FORK,
				Group:        1,
				Label:        fa.Label,
				NoteText:     fa.Note,
				NoteError:    fa.NoteError,
				Enabled:      fa.Enabled && !forking,
				KeepMenuOpen: true,
			})
		default:
			items = append(items, &corev1.SessionMenuItemView{
				Kind:         corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_FORK,
				Group:        1,
				Label:        fa.Label,
				NoteText:     fa.Note,
				NoteError:    fa.NoteError,
				Enabled:      fa.Enabled && !forking,
				KeepMenuOpen: fa.Enabled,
			})
			if fa.CanAbandon {
				items = append(items, &corev1.SessionMenuItemView{
					Kind:         corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_ABANDON_FORK,
					Group:        1,
					Label:        text.Msg(text.KeySessionAbandonFork),
					Enabled:      !forking,
					KeepMenuOpen: true,
				})
			}
		}
	}
	if header.Capabilities != nil {
		supportsSched := header.Capabilities.SupportsSchedule
		var schedNote *corev1.Text
		if !supportsSched {
			schedNote = text.Msg(text.KeySessionUpdateComputer)
		}
		items = append(items, &corev1.SessionMenuItemView{
			Kind:     corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_SCHEDULE,
			Group:    1,
			Label:    text.Msg(text.KeySessionScheduleSend),
			NoteText: schedNote,
			Enabled:  !forking && supportsSched && header.ComputerOnline && !header.ComputerUnlinked,
		})
	}
	if !inactive {
		if actions.CanInterrupt {
			items = append(items, &corev1.SessionMenuItemView{
				Kind:    corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_INTERRUPT,
				Group:   1,
				Label:   text.Msg(text.KeySessionInterruptTurn),
				Enabled: !forking,
				Danger:  true,
			})
		} else {
			items = append(items, &corev1.SessionMenuItemView{
				Kind:     corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_INTERRUPT,
				Group:    1,
				Label:    text.Msg(text.KeySessionInterruptTurn),
				NoteText: text.Msg(text.KeySessionNotRunning),
				Enabled:  false,
			})
		}
	}

	// Group 2: End session.
	if actions.CanEnd {
		items = append(items, &corev1.SessionMenuItemView{
			Kind:    corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_END_SESSION,
			Group:   2,
			Label:   text.Msg(text.KeySessionEndAction),
			Enabled: !forking,
			Danger:  true,
		})
	}
	return items
}

func buildSessionForkAction(
	supportsFork, computerOnline, computerUnlinked, canFork bool,
	blockedReason *corev1.Text,
	cmd *corev1.SessionCommandState,
) *corev1.SessionForkActionView {
	visible := supportsFork && computerOnline && !computerUnlinked
	out := &corev1.SessionForkActionView{
		Visible: visible,
	}
	if !supportsFork {
		return out
	}
	switch {
	case cmd != nil && cmd.Busy:
		out.Busy = true
		out.Label = text.Msg(text.KeySessionForking)
	case !canFork && blockedReason != nil:
		out.Label = text.Msg(text.KeySessionFork)
		out.Note = blockedReason
	case cmd != nil && cmd.Expired:
		out.Enabled = true
		out.Abandons = true
		out.NoteError = true
		out.Label = text.Msg(text.KeySessionAbandonFork)
		out.Note = text.Msg(text.KeySessionForkExpired)
	case cmd != nil && (cmd.Frozen || cmd.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN):
		out.Enabled = canFork
		out.CanAbandon = cmd.CanAbandon
		out.NoteError = true
		out.Label = text.Msg(text.KeySessionFork)
		out.Note = text.Msg(text.KeySessionForkUnknown)
	default:
		out.Enabled = canFork
		out.Label = text.Msg(text.KeySessionFork)
		if cmd != nil && cmd.ErrorText != nil {
			out.NoteError = true
			out.Note = text.Msg(text.KeySessionForkFailed, text.ArgText("reason", cmd.ErrorText))
		}
	}
	return out
}

func isAgentSourceUnavailable(snap *v1.UsageStatsResponse, agent v1.Agent) bool {
	if snap == nil {
		return false
	}
	eff := lists.EffectiveAgent(agent)
	for _, src := range snap.Sources {
		if src != nil && lists.EffectiveAgent(src.Agent) == eff && src.State == v1.UsageSourceState_USAGE_SOURCE_STATE_UNAVAILABLE {
			return true
		}
	}
	return false
}

func matchSessionUsageSeries(s *v1.UsageStatsResponse, agent v1.Agent, model string) *v1.UsageSeries {
	if s == nil {
		return nil
	}
	eff := lists.EffectiveAgent(agent)
	for _, item := range s.Series {
		if item == nil || item.Current == nil || item.Current.UsageRequestCount == 0 {
			continue
		}
		if lists.EffectiveAgent(item.Agent) != eff {
			continue
		}
		if model == "" || item.Model == model {
			return item
		}
	}
	return nil
}

func buildSessionUsageEntry(st *State, lm *lists.Machine, caps lists.AgentCapabilities, model string) *corev1.SessionUsageEntryView {
	if lm == nil || lm.Meta == nil || lm.Meta.Capabilities == nil || !lm.Meta.Capabilities.UsageStats {
		return &corev1.SessionUsageEntryView{Visible: false, Supported: false}
	}
	entry := &corev1.SessionUsageEntryView{
		Visible:   true,
		Supported: true,
	}
	if lm.ID == "" {
		return entry
	}
	online := lists.MachineReachable(lm)
	snapKey := UsageCacheKey{MachineID: lm.ID, Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS}
	var rawEntry *UsageSnapshotEntry
	if st != nil && st.UsageSnapshots != nil {
		rawEntry = st.UsageSnapshots[snapKey]
	}
	snap, cachedOffline, cachedAt, loading := lookupUsageSnapshot(st, lm.ID, v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS, 0, 0, online)
	if !online && snap == nil {
		entry.Subtitle = text.Msg(text.KeySessionUsageEntryOfflineNone)
		return entry
	}
	if isAgentSourceUnavailable(snap, caps.Agent) {
		entry.SourceUnavailable = true
		entry.Subtitle = text.Msg(text.KeySessionUsageEntryUnavailable, text.Str("agent", caps.Name))
		return entry
	}
	matched := matchSessionUsageSeries(snap, caps.Agent, model)
	if matched == nil && !loading {
		snap30, cachedOff30, cachedAt30, loading30 := lookupUsageSnapshot(st, lm.ID, v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS, 0, 0, online)
		if isAgentSourceUnavailable(snap30, caps.Agent) {
			entry.SourceUnavailable = true
			entry.Subtitle = text.Msg(text.KeySessionUsageEntryUnavailable, text.Str("agent", caps.Name))
			return entry
		}
		if m30 := matchSessionUsageSeries(snap30, caps.Agent, model); m30 != nil {
			matched = m30
			snap = snap30
			entry.FallbackThirtyDays = true
			cachedOffline = cachedOff30
			cachedAt = cachedAt30
		}
		loading = loading || loading30
	}

	if matched == nil {
		if loading {
			entry.Loading = true
			return entry
		}
		if online && rawEntry != nil && (!text.IsEmpty(rawEntry.ErrorText) || rawEntry.Error != "") {
			entry.Subtitle = text.Msg(text.KeySessionUsageEntryReadFailed)
			if !text.IsEmpty(rawEntry.ErrorText) {
				entry.Footnote = rawEntry.ErrorText
			} else {
				entry.Footnote = text.Plain(rawEntry.Error)
			}
			return entry
		}
		entry.ValueText = text.Msg(text.KeySessionUsageEntryNoData)
		entry.Subtitle = text.Msg(text.KeySessionUsageEntryEmptyHint)
		return entry
	}

	entry.HasData = true
	entry.Backfilling = snap != nil && snap.Backfilling
	entry.TotalTokens = usage.TotalTokens(matched.Current)
	entry.ValueText = usage.FormatTokensText(entry.TotalTokens, st.UILocale)
	entry.HasCacheHit = matched.Current.HasCacheHitRate
	entry.CacheHitRate = matched.Current.CacheHitRate

	if matched.Current.Recent10SpeedCount > 0 {
		entry.HasSpeed = true
		entry.Recent10SpeedP50 = matched.Current.Recent10SpeedP50
		entry.Recent10SpeedCount = matched.Current.Recent10SpeedCount
		entry.FewSpeedSamples = matched.Current.Recent10SpeedCount < usage.MinTrendRequests
	} else if matched.Current.HasSpeed {
		entry.HasSpeed = true
		entry.Recent10SpeedP50 = matched.Current.SpeedP50
		entry.Recent10SpeedCount = matched.Current.SpeedRequestCount
		entry.FewSpeedSamples = matched.Current.SpeedRequestCount < usage.MinTrendRequests
	}

	if cachedOffline && cachedAt > 0 {
		entry.Subtitle = text.Msg(text.KeySessionUsageEntryOfflineCached, text.ArgTimestamp("time", cachedAt, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME))
	} else {
		var winLabel *corev1.Text
		if entry.FallbackThirtyDays {
			winLabel = text.Msg(text.KeyUsageEntryLast30D)
		} else {
			winLabel = text.Msg(text.KeyUsageEntryLast7D)
		}
		var detailParts []*corev1.Text
		detailParts = append(detailParts, winLabel)
		if entry.HasCacheHit {
			detailParts = append(detailParts, text.Msg(text.KeyUsageEntryCachePct, text.Str("pct", usage.FormatCacheHit(entry.CacheHitRate))))
		}
		if entry.HasSpeed {
			speedPart := text.JoinLiteral(" ", text.Plain(usage.FormatSpeedValue(entry.Recent10SpeedP50)), text.Msg(text.KeyUsageKpiUnitToks))
			detailParts = append(detailParts, speedPart)
			joined := text.JoinLiteral(" · ", detailParts...)
			if entry.FewSpeedSamples {
				entry.Subtitle = text.Msg(text.KeyUsageEntryFewSamples, text.ArgText("detail", joined), text.Int("count", int64(entry.Recent10SpeedCount)))
			} else {
				entry.Subtitle = joined
			}
		} else {
			joined := text.JoinLiteral(" · ", detailParts...)
			entry.Subtitle = text.Msg(text.KeyUsageEntryNoSpeed, text.ArgText("detail", joined))
		}
	}
	return entry
}

func modeNoteText(caps lists.AgentCapabilities, mode v1.ApprovalMode) *corev1.Text {
	agent := caps.Agent
	switch mode {
	case v1.ApprovalMode_APPROVAL_MODE_ASK:
		if agent == v1.Agent_AGENT_ANTIGRAVITY {
			return text.Msg(text.KeyModesAgyAskDesc)
		}
		return text.Msg(text.KeyModesAskDesc)
	case v1.ApprovalMode_APPROVAL_MODE_AUTO:
		return text.Msg(text.KeyModesAutoDesc, text.Str("agent", caps.Name))
	case v1.ApprovalMode_APPROVAL_MODE_PLAN:
		if agent == v1.Agent_AGENT_ANTIGRAVITY {
			return text.Msg(text.KeyModesAgyPlanDesc)
		}
		return text.Msg(text.KeyModesAskGenericDesc)
	case v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS:
		return text.Msg(text.KeyModesAutoDesc, text.Str("agent", caps.Name))
	default:
		return nil
	}
}

func modeUnavailableText(r lists.ModeUnavailableReason, agentName string) *corev1.Text {
	switch r {
	case lists.ModeAccountNoAuto:
		return text.Msg(text.KeyModesAccountNoAuto)
	case lists.ModeModelNoAuto:
		return text.Msg(text.KeyModesAccountUnsupported)
	case lists.ModeLockedFullAccess, lists.ModeFullAccessRequiresStart:
		return text.Msg(text.KeyModesAgentOwn, text.Str("agent", agentName))
	default:
		return nil
	}
}
