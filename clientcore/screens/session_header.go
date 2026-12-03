package screens

import (
	"strconv"

	"github.com/Lewin671/remote-agent/clientcore/domain/attachments"
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func buildSessionHeader(
	in world.SessionSnapshot,
	st *State,
	ls *lists.Session,
	lm *lists.Machine,
	caps lists.AgentCapabilities,
	modelsResp *v1.ListModelsResponse,
	hasModels bool,
) *corev1.SessionHeaderView {
	out := &corev1.SessionHeaderView{
		Found:                 in.Found,
		SessionsListed:        in.SessionsListed,
		LiveLoaded:            in.LiveLoaded,
		ConnState:             mapSessionConnState(in.Conn),
		Agent:                 caps.Agent,
		AgentName:             caps.Name,
		ClientProtocolVersion: in.ProtocolVersion,
		TerminalReady:         in.TerminalReady,
		TerminalWaiting:       in.TerminalWaiting,
	}
	if !in.Found && in.DisconnectedAtMs > 0 {
		out.FrozenAtMs = in.DisconnectedAtMs
	}

	if !in.Found {
		out.LookupFailed = in.LookupFailed && !in.LookingUp
		lookupErrTxt := ReasonText(in.LookupError)
		if out.LookupFailed {
			out.LookupErrorText = lookupErrTxt
		}
		if out.LookupFailed && lookupErrTxt != nil {
			out.Missing = false
			out.StatusText = lookupErrTxt
		} else {
			out.Missing = (in.SessionsListed && !in.LookingUp) || out.LookupFailed
			if out.Missing {
				out.MissingText = text.Msg(text.KeyCommonCannotFindThisSession)
			} else {
				out.StatusText = text.Msg(text.KeyCommonLoading)
			}
		}
		out.Title = text.Msg(text.KeySessionTitle)
		out.Capabilities = &corev1.SessionCapabilitiesView{}
		return out
	}

	var meta *v1.Session
	if ls != nil && ls.Info != nil {
		meta = ls.Info
	} else if in.Session != nil {
		meta = in.Session.Info
	}

	var cwd string
	var machineID string
	var createdMs int64
	if meta != nil {
		cwd = meta.Cwd
	}
	if ls != nil {
		machineID = ls.MachineID
		createdMs = lists.CreatedMs(ls)
	}

	// Title via shared lists helpers so Home/Project/Session match 100%.
	projKey := lists.ProjectKey(ls)
	projName := ""
	if projKey != "" {
		projName = lists.ProjectName(projKey)
	}
	plainTitle, hasCustom, _ := lists.ResolveTitle(ls, st.Cal)
	titleItem := &lists.SessionItem{
		Session:        ls,
		Agent:          caps.Agent,
		Title:          plainTitle,
		HasCustomTitle: hasCustom,
		ProjectKey:     projKey,
		ProjectName:    projName,
		CreatedMs:      createdMs,
	}
	out.Title = sessionTitleText(titleItem)

	if cwd != "" {
		out.Cwd = cwd
		out.ProjectKey = projKey
		out.ShortPath = lists.ShortPath(cwd)
		out.ProjectName = text.Plain(out.ShortPath)
		if out.ProjectName == nil {
			out.ProjectName = text.Plain(cwd)
		}
	} else {
		out.ProjectName = text.Msg(text.KeyProjectsUnknown)
	}
	if st != nil {
		out.MultipleMachines = len(st.World.Machines) > 1
	}

	reachabilityUnknown := (in.ReachabilityUnknown || st.ReachabilityUnknown || (lm != nil && lm.ReachabilityUnknown)) && !in.Removed && !in.AccountControlLost
	displayLm := lm
	if st.DisplayGrace && lm != nil && lm.Online && !lists.MachineReachable(lm) {
		mc := *lm
		reachable := true
		mc.Reachable = &reachable
		displayLm = &mc
	} else if !st.DisplayGrace && reachabilityUnknown && lm != nil && !lists.MachineReachable(lm) && !lm.ReachabilityUnknown {
		mc := *lm
		mc.ReachabilityUnknown = true
		displayLm = &mc
	}
	unlinked := !st.DisplayGrace && !reachabilityUnknown && (in.Unlinked || lists.MachineUnlinked(displayLm, &st.World))
	displayStatus := lists.ShownStatus(ls, displayLm, unlinked)
	out.Status = mapStatus(displayStatus)
	out.Tone = mapTone(lists.ToneOf(displayStatus))
	out.StatusText = statusText(displayStatus)

	mode, rawMode := lists.SessionMode(ls)
	out.ApprovalMode = mode
	out.ApprovalModeRaw = rawMode
	out.ApprovalModeLabel = knownSessionModeText(mode, rawMode)
	if in.Projection != nil && len(in.Projection.TerminalChanges) > 0 {
		out.TerminalModeOverride = rawMode != ""
	}

	var model, effort string
	var stdCtx bool
	if meta != nil {
		model = meta.Model
		effort = meta.Effort
		stdCtx = meta.ContextWindow > 0 && meta.ContextWindow <= lists.StandardContextWindow
	}
	out.Model = model
	out.Effort = effort
	out.StandardContext = stdCtx
	out.ModelUnknown = model == ""
	var modelSlice []*v1.ModelInfo
	if modelsResp != nil {
		modelSlice = modelsResp.Models
	}
	if model != "" {
		out.ModelLabel = lists.ModelLabel(modelSlice, hasModels, model, caps.Agent)
	}
	if effort != "" {
		out.EffortLabel = effortLabelText(effort)
	}

	if in.Projection != nil && in.Projection.Usage != nil {
		u := in.Projection.Usage
		if pct := lists.ContextPercent(ls); pct != nil {
			out.HasContext = true
			out.ContextPercent = *pct
		} else if u.ContextWindow > 0 {
			p := int32((u.LastTotalTokens * 100) / u.ContextWindow)
			if p > 100 {
				p = 100
			}
			out.HasContext = true
			out.ContextPercent = p
		}
		out.ContextTokens = u.LastTotalTokens
		out.ContextWindow = u.ContextWindow
		out.HighContextWarning = out.HasContext && out.ContextPercent >= highContextThresholdPct
		if out.HasContext {
			if out.ContextWindow > 0 {
				out.ContextText = text.Msg(text.KeySessionContextTokens,
					text.Str("used", formatCompactTokenCount(out.ContextTokens)),
					text.Str("total", formatCompactTokenCount(out.ContextWindow)),
				)
			} else {
				out.ContextText = text.Msg(text.KeySessionContextUsed, text.Int("percent", int64(out.ContextPercent)))
			}
		}
	}

	out.MachineId = machineID
	if lm != nil {
		out.ComputerName = text.Plain(lists.MachineName(lm, machineID))
		out.ComputerOnline = lists.MachineReachable(lm) || (st.DisplayGrace && lm.Online)
		if !out.ComputerOnline && !reachabilityUnknown {
			out.OfflineSinceMs = lm.LastSeenMs
		}
		out.DaemonProtocolVersion = lists.MachineProtocolVersion(lm)
	} else {
		out.ComputerName = text.Msg(text.KeyCommonUnknownComputer)
	}
	switch {
	case out.ComputerOnline:
		out.ComputerReachability = corev1.ComputerReachability_COMPUTER_REACHABILITY_ONLINE
	case reachabilityUnknown:
		out.ComputerReachability = corev1.ComputerReachability_COMPUTER_REACHABILITY_UNKNOWN
	default:
		out.ComputerReachability = corev1.ComputerReachability_COMPUTER_REACHABILITY_OFFLINE
	}
	out.ComputerUnlinked = unlinked
	if !out.ComputerOnline {
		if out.OfflineSinceMs > 0 {
			out.FrozenAtMs = out.OfflineSinceMs
		} else if in.DisconnectedAtMs > 0 {
			out.FrozenAtMs = in.DisconnectedAtMs
		} else if st != nil && st.DisconnectedAtMs > 0 {
			out.FrozenAtMs = st.DisconnectedAtMs
		}
	}
	if lm != nil && !out.ComputerOnline && !reachabilityUnknown {
		if lm.LastSeenMs > 0 {
			out.OfflineText = text.Msg(text.KeySessionOfflineNote,
				text.ArgText("lastSeen", formatRelativeTime(lm.LastSeenMs, st.Cal)),
			)
		} else {
			out.OfflineText = text.Msg(text.KeyProjectsComputerOffline)
		}
	}

	mismatch := lists.ProtocolMismatchDirection(lm, in.ProtocolVersion)
	out.ProtocolMismatch = mismatch != 0
	if mismatch < 0 {
		out.ProtocolMismatchText = text.Msg(text.KeySessionUpdateComputer)
	} else if mismatch > 0 {
		out.ProtocolMismatchText = text.Msg(text.KeyCommonAndroidThisAppVersionIsOldUpdateAndRetry)
	}

	out.Exited = lists.Exited(ls)
	out.EndedAtMs = lists.EndedMs(ls)
	if meta != nil {
		out.ForkedFromId = meta.ForkedFrom
		out.ScheduledTaskId = meta.ScheduledTaskId
		out.IsScheduled = meta.ScheduledTaskId != ""
		out.TaskOwned = meta.TaskOwned
	}
	if out.ForkedFromId != "" {
		for _, ev := range in.Events {
			if ev != nil && ev.GetSessionForked() != nil && ev.GetSessionForked().SourceSessionId == out.ForkedFromId {
				out.ForkedFromTitle = text.Plain(ev.GetSessionForked().SourceTitle)
				break
			}
		}
		if out.ForkedFromTitle == nil && in.Projection != nil {
			if title := in.Projection.ForkSourceTitles[out.ForkedFromId]; title != "" {
				out.ForkedFromTitle = text.Plain(title)
			}
		}
	}
	if ls != nil {
		out.ScheduledTitle = ls.ScheduleName
	}
	if in.Projection != nil {
		out.IdleClosed = in.Projection.IdleClosed
		out.ScheduledClosed = in.Projection.ScheduledClosed
	}
	if out.Exited {
		if out.EndedAtMs > 0 {
			out.EndedText = text.Msg(text.KeySessionEndedAt, text.ArgTimestamp("time", out.EndedAtMs, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE_TIME))
		} else {
			out.EndedText = text.Msg(text.KeySessionEnded)
		}
	}

	// Static + live capabilities on this computer and session.
	var mc *v1.MachineCapabilities
	if lm != nil && lm.Meta != nil {
		mc = lm.Meta.Capabilities
	}
	onlineReady := machineOnlineReady(in.Conn, st.DisplayGrace, out.ComputerOnline, unlinked, out.ProtocolMismatch, in.AccountControlLost, in.Removed)
	attCaps := attachments.ResolveCaps(lm, machineID, out.ComputerOnline, onlineReady)
	out.Capabilities = &corev1.SessionCapabilitiesView{
		CanSend:                  onlineReady && !out.Exited,
		SupportsImages:           attCaps.SupportsImages,
		SupportsFiles:            attCaps.SupportsFiles,
		SupportsSendModes:        caps.SteersDuringTurn,
		SupportsSharedFiles:      mc != nil && mc.SharedFiles,
		SupportsAlwaysAllow:      mc != nil && mc.ApprovalAlways,
		SupportsSteer:            caps.SteersDuringTurn,
		SupportsCompact:          caps.Agent != v1.Agent_AGENT_ANTIGRAVITY,
		SupportsFork:             caps.Forks,
		SupportsModelSwitch:      caps.SwitchesModelInSession,
		SupportsModeSwitch:       true,
		SupportsSchedule:         mc != nil && mc.ScheduledTasks,
		TerminalAvailable:        meta != nil && meta.Status != v1.SessionStatus_SESSION_STATUS_EXITED,
		MaxImages:                attCaps.MaxImages,
		MaxFiles:                 attCaps.MaxFiles,
		MaxFileBytes:             attCaps.MaxFileBytes,
		CapabilitiesLoaded:       attCaps.CapabilitiesLoaded,
		ImageUploadBlockedReason: attCaps.ImageUploadBlockedReason,
		FileUploadBlockedReason:  attCaps.FileUploadBlockedReason,
		GalleryAllowsVideo:       attCaps.SupportsFiles,
		GalleryAcceptMime:        attachments.GalleryAcceptMime(attCaps.SupportsFiles),
		MaxFileNameBytes:         attachments.MaxFileNameUTF8Bytes,
		MaxFileSizeText:          attCaps.MaxFileSizeText,
		OriginalImageMaxBytes:    attachments.OriginalImageMaxBytes,
		OriginalImageHint:        text.Msg(text.KeyImageOriginalHint),
		FileMetadataNotice:       text.Msg(text.KeyAttachmentMetadata),
	}
	if st != nil && st.DirectReportFn != nil && machineID != "" {
		if _, report, ok := st.DirectReportFn(machineID); ok {
			out.DirectChip = BuildSessionDirectChip(report, out.ComputerName, out.ComputerOnline, out.ComputerUnlinked, out.Exited)
		}
	}

	return out
}

func knownSessionModeText(mode v1.ApprovalMode, raw string) *corev1.Text {
	if t := modeNameText(mode); t != nil {
		return t
	}
	if raw != "" {
		return text.Plain(raw)
	}
	return nil
}

func sessionApprovalModeText(mode v1.ApprovalMode, raw, agentName string) *corev1.Text {
	if t := knownSessionModeText(mode, raw); t != nil {
		return t
	}
	return text.Msg(text.KeyModesAgentOwn, text.Str("agent", agentName))
}

func effortLabelText(effort string) *corev1.Text {
	if effort == "" {
		return nil
	}
	return text.Plain(effort)
}

func formatCompactTokenCount(n int64) string {
	switch {
	case n >= 1_000_000:
		if n%1_000_000 == 0 {
			return strconv.FormatInt(n/1_000_000, 10) + "M"
		}
		return strconv.FormatFloat(float64(n)/1_000_000, 'f', 1, 64) + "M"
	case n >= 1000:
		return strconv.FormatInt(n/1000, 10) + "K"
	default:
		return strconv.FormatInt(n, 10)
	}
}
