package screens

import (
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func buildSessionComposer(
	in world.SessionSnapshot,
	st *State,
	ls *lists.Session,
	lm *lists.Machine,
	header *corev1.SessionHeaderView,
	actions *corev1.SessionActionsView,
	caps lists.AgentCapabilities,
	dock *corev1.SessionDockView,
	ui *SessionUIState,
) *corev1.SessionComposerView {
	out := &corev1.SessionComposerView{
		DefaultSendMode: v1.SendMode_SEND_MODE_STEER,
	}
	if !in.Found {
		if header.AbsentStage == corev1.SessionOpeningStage_SESSION_OPENING_STAGE_MISSING && header.AbsentTitle != nil {
			out.DisabledReason = header.AbsentTitle
		} else {
			out.DisabledReason = text.Msg(text.KeyCommonLoading)
		}
		out.ShowDisabledReason = out.DisabledReason != nil
		return out
	}

	sid := ls.ID
	onlineReady := header.Capabilities.CanSend
	runningTurn := in.Projection != nil && in.Projection.Running
	hasPlan := dock != nil && dock.Kind == corev1.SessionDockKind_SESSION_DOCK_KIND_PLAN && dock.HasItem
	hasQuestion := dock != nil && dock.Kind == corev1.SessionDockKind_SESSION_DOCK_KIND_QUESTION && dock.HasItem
	hasApproval := dock != nil && dock.Kind == corev1.SessionDockKind_SESSION_DOCK_KIND_APPROVAL && dock.HasItem

	if st != nil && st.DraftViewFn != nil && sid != "" {
		out.Draft = st.DraftViewFn(&corev1.DraftScope{
			Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION,
			Id:   sid,
		})
	}

	out.Enabled = onlineReady
	out.HasActiveTurn = runningTurn
	out.SupportsQueueMode = caps.SteersDuringTurn

	prefMode := v1.SendMode_SEND_MODE_STEER
	if st != nil && st.RunningSendMode == corev1.RunningSendPreference_RUNNING_SEND_PREFERENCE_QUEUE {
		prefMode = v1.SendMode_SEND_MODE_QUEUE
	}
	draftHasImages := out.Draft != nil && len(out.Draft.Images) > 0
	imagesWaitIdle := runningTurn && caps.ImagesNeedIdle && draftHasImages
	out.ImagesWaitIdle = imagesWaitIdle
	if imagesWaitIdle {
		out.ImagesWaitIdleText = text.Msg(text.KeyComposerImagesWaitIdleNote)
	}
	effectiveMode := lists.SendModeFor(caps.Agent, prefMode, runningTurn)
	if imagesWaitIdle {
		effectiveMode = v1.SendMode_SEND_MODE_QUEUE
	}
	out.DefaultSendMode = effectiveMode
	if runningTurn && caps.SteersDuringTurn && !imagesWaitIdle {
		if effectiveMode == v1.SendMode_SEND_MODE_QUEUE {
			out.AlternateSendMode = v1.SendMode_SEND_MODE_STEER
		} else {
			out.AlternateSendMode = v1.SendMode_SEND_MODE_QUEUE
		}
	}

	out.CanAttachImages = onlineReady && header.Capabilities.SupportsImages
	out.CanAttachFiles = onlineReady && header.Capabilities.SupportsFiles
	out.InterruptVisible = runningTurn && !header.Exited && header.ComputerOnline && !header.ComputerUnlinked && (in.Conn == lists.ConnConnected || st.DisplayGrace)
	if actions != nil {
		out.CanInterrupt = actions.CanInterrupt
		if actions.Interrupt != nil && !isCommandBusy(actions.Interrupt) {
			if reason := commandFailedReason(actions.Interrupt); reason != nil {
				out.InterruptError = text.Msg(text.KeySessionInterruptFailed, text.ArgText("reason", reason))
			}
		}
	}
	out.SlashWarningTitle = text.Msg(text.KeyComposerSlashTitle)
	out.SlashWarningText = text.Msg(text.KeyComposerSlashNote)
	supportsSwarm := caps.Agent == v1.Agent_AGENT_ANTIGRAVITY && !header.Exited && MachineSupportsAgySwarm(lm)
	swarmEnabled := supportsSwarm && ui != nil && ui.Swarm
	out.SupportsSwarm = supportsSwarm
	out.SwarmEnabled = swarmEnabled
	if supportsSwarm {
		out.SwarmLabel = text.Msg(text.KeyComposerSwarmLabel)
		out.SwarmA11YLabel = text.Msg(text.KeyComposerSwarmA11Y)
	}
	out.PromptSlashCommands = PromptSlashCommandsFor(caps.Agent, supportsSwarm)
	if out.Draft != nil && len(out.Draft.Items) == 0 {
		out.ShowSlashWarning = NeedsSlashWarning(out.Draft.Text, out.PromptSlashCommands)
	}

	switch {
	case header.Exited:
		out.DisabledReason = text.Msg(text.KeySessionEnded)
	case in.AccountControlLost || in.Removed:
		out.DisabledReason = text.Msg(text.KeyErrorsRemoteControlExpiredControlAndNewUploadsArePaused)
	case header.ProtocolMismatch:
		out.DisabledReason = header.ProtocolMismatchText
	case header.ComputerReachability == corev1.ComputerReachability_COMPUTER_REACHABILITY_UNKNOWN:
		out.DisabledReason = text.Msg(text.KeyConnectionConnecting)
	case in.Conn != lists.ConnConnected && !st.DisplayGrace:
		out.DisabledReason = text.Msg(text.KeyComposerIosConnectSend)
	case header.ComputerUnlinked:
		out.DisabledReason = text.Msg(text.KeyErrorsRemoteControlExpiredControlAndNewUploadsArePaused)
	case !header.ComputerOnline:
		out.DisabledReason = text.Msg(text.KeyErrorsTheComputerIsOfflineTheCommandWasNotSent)
	}

	switch {
	case hasPlan:
		out.Placeholder = text.Msg(text.KeyComposerPlanPlaceholder)
	case hasQuestion || hasApproval:
		out.Placeholder = text.Msg(text.KeyComposerAnswerFirstPlaceholder)
	case runningTurn:
		if effectiveMode == v1.SendMode_SEND_MODE_QUEUE {
			out.Placeholder = text.Msg(text.KeyComposerRunningQueuePlaceholder)
		} else {
			out.Placeholder = text.Msg(text.KeyComposerRunningPlaceholder)
		}
	case swarmEnabled:
		out.Placeholder = text.Msg(text.KeyComposerSwarmPlaceholder)
	default:
		out.IsDefaultPlaceholder = true
		out.Placeholder = text.Msg(text.KeyComposerMessage)
	}

	starting := ls != nil && ls.Info != nil && ls.Info.Status == v1.SessionStatus_SESSION_STATUS_STARTING
	inputWait := ""
	if ls != nil && ls.Info != nil {
		inputWait = ls.Info.InputWait
	}
	nowMs := int64(0)
	if st != nil {
		nowMs = st.Cal.NowMs
	}
	out.PendingTray = buildSessionPendingTray(trayBuildParams{
		sid:           sid,
		in:            in,
		st:            st,
		lm:            lm,
		caps:          caps,
		ui:            ui,
		onlineReady:   onlineReady,
		exited:        header.Exited,
		starting:      starting,
		runningTurn:   runningTurn,
		waitingAnswer: hasApproval || hasQuestion,
		inputWait:     inputWait,
		nowMs:         nowMs,
	})
	out.TrayVisible = out.PendingTray != nil && (out.PendingTray.TotalCount > 0 || (out.PendingTray.Undo != nil && out.PendingTray.Undo.Visible))
	out.ShowDisabledReason = !out.Enabled && out.DisabledReason != nil && !out.TrayVisible
	out.RetainedAttachmentRequestIds = collectRetainedAttachmentIDs(in.Projection, ui)
	out.CanSend = out.Enabled && out.Draft != nil && out.Draft.CanSend && !out.Draft.Sending && !out.Draft.Restoring
	return out
}

func collectRetainedAttachmentIDs(p *projection.State, ui *SessionUIState) []string {
	set := make(map[string]bool)
	if ui != nil {
		for reqID, lc := range ui.LocalContents {
			if lc != nil && reqID != "" && (len(lc.ImageIDs) > 0 || len(lc.FileIDs) > 0) {
				set[reqID] = true
			}
		}
		for _, og := range ui.Outgoing {
			if og != nil && og.RequestID != "" && (len(og.ImageIDs) > 0 || len(og.FileIDs) > 0) {
				set[og.RequestID] = true
			}
		}
		if ui.Undo != nil {
			for _, it := range ui.Undo.Items {
				if it != nil && it.SourceReqID != "" && (len(it.ImageIDs) > 0 || len(it.FileIDs) > 0) {
					set[it.SourceReqID] = true
				}
			}
		}
		for _, intent := range ui.CancelIntents {
			if intent != nil && intent.SourceReqID != "" && intent.HasAttachments {
				set[intent.SourceReqID] = true
			}
		}
	}
	if p != nil {
		for _, pi := range p.PendingInputs {
			if pi == nil || pi.RequestId == "" {
				continue
			}
			if len(pi.Files) > 0 {
				set[pi.RequestId] = true
			}
		}
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}
