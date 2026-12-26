package screens

import (
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// BuildScheduleDetail constructs the layout-agnostic ScheduleDetailViewModel.
func BuildScheduleDetail(st *State, machineID, taskID string, earlierLimit int) *corev1.ScheduleDetailViewModel {
	if st == nil {
		st = NewState(nil)
	}
	ss := ensureScheduleState(st)
	bounds := scheduleBounds(st)
	if earlierLimit == 0 {
		earlierLimit = defaultEarlierRunsLimit
	}

	mac := findMachine(st, machineID)
	supported := schedule.Supported(mac, st.World.ClientVersion)
	writable := schedule.Writable(&st.World, machineID)
	snap := ss.Machines[machineID]

	var task *schedule.Task
	if supported && snap != nil {
		for _, t := range snap.Tasks {
			if t != nil && t.ID == taskID {
				task = t
				break
			}
		}
	}

	if task == nil {
		stillLoading := mac == nil && waitingForMachineList(st) || supported && scheduleListToCome(st, mac, snap)
		var notFound *corev1.Text
		switch {
		case snap != nil && (!text.IsEmpty(snap.ErrorText) || snap.Error != ""):
			if !text.IsEmpty(snap.ErrorText) {
				notFound = snap.ErrorText
			} else {
				notFound = text.Plain(snap.Error)
			}
		case stillLoading:
			notFound = text.Msg(text.KeyScheduleReadingTasks)
		case neverReadMachines(st) || supported && listsOutOfReach(st) && !scheduleListKnown(snap):
			notFound = outOfReachText(st)
		default:
			notFound = text.Msg(text.KeyScheduleThisTaskCouldNotBeFoundIfTheComputer)
		}
		return &corev1.ScheduleDetailViewModel{
			Found:         false,
			Loading:       stillLoading && (snap == nil || (text.IsEmpty(snap.ErrorText) && snap.Error == "")),
			NotFoundText:  notFound,
			MachineId:     machineID,
			TaskId:        taskID,
			Connection:    buildConnectionStatus(st),
			MachineOnline: lists.MachineReachable(mac),
			ReadOnly:      true,
			InitialLoaded: st.World.MachinesListed || st.World.SessionsListed || st.World.PrefsLoaded,
		}
	}

	mut := ss.Mutations["op:"+machineID+"/"+taskID]
	var busy, frozen bool
	if mut != nil {
		busy = mut.Busy
		frozen = mut.Frozen
	}
	hasUnread := ss.Seen.HasNewResult(machineID, task)
	actions := buildTaskActions(st, machineID, task, hasUnread, mut, false)

	tg := schedule.GroupOf(task)
	timingTxt := schedule.TimingText(task.Spec.Trigger, bounds)
	var subtitle, stoppedLead, detailSubtitleRest *corev1.Text
	isStopped := tg == schedule.GroupAttention
	if isStopped {
		subtitle = text.Msg(text.KeyScheduleStopped)
		stoppedLead = schedule.AttentionLeadText(task)
		restParts := []*corev1.Text{timingTxt}
		if mName := lists.MachineName(mac, machineID); mName != "" {
			restParts = append(restParts, text.Plain(mName))
		}
		detailSubtitleRest = text.JoinLiteral(" · ", restParts...)
	} else if task.Spec.Target.Type == "resume_session" {
		subtitle = text.Msg(text.KeyScheduleSendTo,
			text.ArgText("detail", sessionDisplayTitle(st, task.Spec.Target.Session)),
			text.ArgText("value", timingTxt),
		)
	} else {
		subtitle = text.JoinLiteral(" · ", timingTxt, schedule.NextText(task, bounds))
	}

	var machineErr *corev1.Text
	if snap != nil {
		if !text.IsEmpty(snap.ErrorText) {
			machineErr = snap.ErrorText
		} else if snap.Error != "" {
			machineErr = text.Plain(snap.Error)
		}
	}

	var readOnlyNotice *corev1.Text
	if !writable && !linkSettling(st, mac) {
		readOnlyNotice = offlineOrUnsupportedReason(st, machineID)
	}

	// Attention banner.
	entry := schedule.TaskEntry{MachineID: machineID, Task: task}
	attView := &corev1.ScheduleAttentionView{}
	disabledAgent, disabledAgentName := disabledNewSessionAgent(st, entry)
	if disabledAgent != v1.Agent_AGENT_UNSPECIFIED {
		attView.ShowEnableCliAction = true
		attView.DisabledAgent = disabledAgent
	}
	if tg == schedule.GroupAttention {
		attView.Show = true
		if disabledAgentName != "" && strings.HasPrefix(task.Reason, "agent_disabled:") {
			attView.Message = text.Msg(text.KeyScheduleAgentDisabledPreRun, text.Str("machine", lists.MachineName(mac, machineID)), text.Str("agent", disabledAgentName))
		} else {
			attView.Message = schedule.AttentionBannerText(task, bounds)
		}
		targetMissing := schedule.TargetMissing(task)
		attView.ShowPrimaryAction = !targetMissing
		if !targetMissing {
			if schedule.FailedOnce(task) && !(task.Status == "cancelled" && schedule.Visible(task)) {
				attView.PrimaryActionLabel = text.Msg(text.KeyScheduleRunOnceNow)
			} else {
				attView.PrimaryActionLabel = text.Msg(text.KeyScheduleResume)
			}
			attView.PrimaryActionEnabled = writable && !busy && !frozen &&
				(task.Active == nil || task.Active.Status == "uncertain") &&
				task.ManualRequest == nil
		}
	} else if disabledAgentName != "" {
		// Pre-run notice when target new_session CLI is already disabled before the next run fires.
		attView.Show = true
		attView.Message = text.Msg(text.KeyScheduleAgentDisabledPreRun, text.Str("machine", lists.MachineName(mac, machineID)), text.Str("agent", disabledAgentName))
	}

	// Active run.
	var active *schedule.Run
	if task.Active != nil && schedule.IsInProgressStatus(task.Active.Status) {
		active = task.Active
	}
	dw := displayWorld(st)
	activeView := activeRunView(st, &dw, machineID, active, bounds)
	mutView := mutationView(mut, false)
	if task.ManualRequest == nil {
		mutView.Notice = nil // The run it announced has started.
	}

	// Result pinning & resolution.
	allRuns := schedule.AllRuns(task)
	latestNotif := schedule.LatestNotification(task)
	var displayedResult *schedule.Run
	var detailCaptured bool
	var entryUnread map[string]bool
	var expandedQuiet map[string]bool
	var showAllRuns bool

	if ss.Detail != nil && ss.Detail.MachineID == machineID && ss.Detail.TaskID == taskID {
		detailCaptured = ss.Detail.ResultCaptured
		showAllRuns = ss.Detail.ShowAllRuns
		expandedQuiet = ss.Detail.ExpandedQuietGroups
		if detailCaptured {
			if ss.Detail.PinnedResultID != "" {
				for _, r := range allRuns {
					if r.ID == ss.Detail.PinnedResultID {
						displayedResult = r
						break
					}
				}
			}
			if displayedResult == nil && ss.Detail.PinnedResultID == "" {
				displayedResult = latestNotif
			}
		} else {
			displayedResult = latestNotif
		}
	} else {
		displayedResult = latestNotif
	}
	if ss.Seen.DetailCaptured(machineID, taskID) {
		entryUnread = ss.Seen.DetailUnread(machineID, taskID)
	}

	resultCard := &corev1.ScheduleResultCardView{}
	if displayedResult != nil {
		resultCard.HasResult = true
		resultCard.RunId = displayedResult.ID
		resultCard.SessionId = displayedResult.SessionID
		resultCard.FirstSeq = displayedResult.FirstSeq()
		resultCard.UnreadOnEntry = entryUnread[displayedResult.ID]
		resultCard.HasNewerResult = latestNotif != nil && latestNotif.ID != displayedResult.ID
		resultCard.TimeText = schedule.WhenText(schedule.NotificationTimeMs(displayedResult), bounds)
		resultCard.ResultTitle = schedule.RunResultTitle(displayedResult)
		resultCard.ShowConversationAction = displayedResult.SessionID != "" &&
			!(task.Spec.Target.Type == "resume_session" && activeView.HasActive)

		var answer string
		if displayedResult.SessionID != "" && ss.SessionEvents != nil {
			events, settled := ss.SessionEvents(displayedResult.SessionID)
			if !settled {
				resultCard.ResultLoading = true
			} else {
				answer = schedule.FinalAnswer(displayedResult.ID, events)
			}
		}
		switch {
		case answer != "":
			resultCard.MarkdownBody = answer
		case strings.TrimSpace(displayedResult.FinalSummary) != "":
			resultCard.MarkdownBody = displayedResult.FinalSummary
		case displayedResult.Reason != "":
			resultCard.FallbackReasonText = schedule.ReasonText(displayedResult.Reason, false)
		}
		if resultCard.MarkdownBody != "" {
			resultCard.MarkdownDocument = parseScreenMarkdown(st, resultCard.MarkdownBody)
		}
	}

	// Earlier runs history.
	var earlier []*schedule.Run
	var displayedMs int64
	if displayedResult != nil {
		displayedMs = schedule.NotificationTimeMs(displayedResult)
	}
	for _, r := range allRuns {
		if displayedResult != nil && r.ID == displayedResult.ID {
			continue
		}
		if task.Active != nil && r.ID == task.Active.ID {
			continue
		}
		if r.Notified && (displayedResult == nil || schedule.NotificationTimeMs(r) > displayedMs) {
			continue
		}
		earlier = append(earlier, r)
	}

	var groups []schedule.RunGroup
	if showAllRuns {
		groups = make([]schedule.RunGroup, 0, len(earlier))
		for _, r := range earlier {
			groups = append(groups, schedule.RunGroup{
				Key:   r.ID,
				Day:   bounds.DayBucketKey(schedule.NotificationTimeMs(r)),
				Runs:  []*schedule.Run{r},
				Quiet: false,
			})
		}
	} else {
		groups = schedule.RunGroups(earlier, bounds)
	}

	shownGroups := groups
	hasMoreEarlier := false
	if !showAllRuns && earlierLimit > 0 && len(groups) > earlierLimit {
		shownGroups = groups[:earlierLimit]
		hasMoreEarlier = true
	}

	groupViews := make([]*corev1.ScheduleHistoryGroupView, 0, len(shownGroups))
	for _, g := range shownGroups {
		gv := &corev1.ScheduleHistoryGroupView{
			GroupKey:    g.Key,
			FoldedQuiet: g.Quiet && len(g.Runs) > 1,
			Expanded:    expandedQuiet[g.Key],
		}
		if gv.FoldedQuiet && len(g.Runs) > 0 {
			latest := g.Runs[0]
			latestMs := schedule.NotificationTimeMs(latest)
			gv.FoldedTitle = text.Msg(text.KeyScheduleQuietRuns,
				text.Int("count", int64(len(g.Runs))),
				text.ArgText("day", schedule.DayText(latestMs, bounds)),
			)
			var foldedSum *corev1.Text
			if strings.TrimSpace(latest.FinalSummary) != "" {
				foldedSum = text.Plain(latest.FinalSummary)
			} else {
				foldedSum = text.Msg(text.KeyScheduleNoNotification)
			}
			gv.FoldedSummary = text.Msg(text.KeyScheduleLatestSummary,
				text.ArgText("summary", foldedSum),
				text.ArgTimestamp(paramTime, latestMs, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME),
			)
		}
		for _, r := range g.Runs {
			gv.Runs = append(gv.Runs, &corev1.ScheduleRunRowView{
				RunId:                  r.ID,
				SessionId:              r.SessionID,
				FirstSeq:               r.FirstSeq(),
				Status:                 mapRunStatus(r.Status),
				UnreadOnEntry:          entryUnread[r.ID],
				Manual:                 r.Manual,
				Notified:               r.Notified,
				NotificationSourceText: schedule.NotificationSourceText(r.NotificationSource),
				TimeText:               schedule.WhenText(schedule.NotificationTimeMs(r), bounds),
				SummaryText:            schedule.RunHistoryRowText(r),
				CanOpenSession:         r.SessionID != "",
			})
		}
		groupViews = append(groupViews, gv)
	}

	earlierTitle := text.Msg(text.KeyScheduleRunHistory)
	if activeView.HasActive || resultCard.HasResult {
		earlierTitle = text.Msg(text.KeyScheduleEarlier)
	}
	var earlierCountTxt, viewAllTxt *corev1.Text
	if len(earlier) > 0 {
		earlierCountTxt = text.Msg(text.KeyScheduleRunsCount, text.Int("count", int64(len(earlier))))
		if hasMoreEarlier {
			viewAllTxt = text.Msg(text.KeyScheduleViewAllRuns, text.Int("count", int64(len(earlier))))
		}
	}

	emptyHistory := !resultCard.HasResult && !activeView.HasActive && len(earlier) == 0
	var emptyHistoryTxt *corev1.Text
	if emptyHistory {
		emptyHistoryTxt = text.Msg(text.KeyScheduleHasNotRunYet)
	}

	limitsTxt := schedule.LimitsText(task.Spec.Trigger, bounds)
	targetType := corev1.ScheduleTargetType_SCHEDULE_TARGET_TYPE_NEW_SESSION
	var targetLbl, targetVal, permTxt *corev1.Text
	var canOpenTarget, permDanger, canEditPerm bool
	if task.Spec.Target.Type == "resume_session" {
		targetType = corev1.ScheduleTargetType_SCHEDULE_TARGET_TYPE_RESUME_SESSION
		targetLbl = text.Msg(text.KeyScheduleSendToSchedules)
		targetVal = sessionDisplayTitle(st, task.Spec.Target.Session)
		canOpenTarget = writable && !schedule.TargetMissing(task) && findSessionEntry(st, task.Spec.Target.Session) != nil
		if s := findSessionEntry(st, task.Spec.Target.Session); s != nil {
			m, _ := lists.SessionMode(s)
			permTxt = modeNameText(m)
			permDanger = m == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS
		}
		if text.IsEmpty(permTxt) {
			permTxt = text.Msg(text.KeyScheduleAndroidFollowConversation)
		}
	} else {
		targetLbl = text.Msg(text.KeyScheduleRunIn)
		targetVal = taskLocationText(st, entry)
		m := approvalModeFromString(task.Spec.Target.Mode)
		permTxt = modeNameText(m)
		if text.IsEmpty(permTxt) {
			permTxt = text.Msg(text.KeyNewSessionFollowCli)
		}
		permDanger = m == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS
		canEditPerm = actions.CanEditDefinition
	}

	return &corev1.ScheduleDetailViewModel{
		Found:                true,
		Loading:              snap != nil && snap.Loading,
		MachineId:            machineID,
		TaskId:               taskID,
		Revision:             task.Revision,
		Title:                task.Spec.Title,
		Subtitle:             subtitle,
		Connection:           buildConnectionStatus(st),
		MachineOnline:        lists.MachineReachable(mac),
		ReadOnly:             !writable,
		ReadOnlyNotice:       readOnlyNotice,
		MachineError:         machineErr,
		CanRetryMachineList:  writable,
		Mutation:             mutView,
		Attention:            attView,
		ActiveRun:            activeView,
		ResultCard:           resultCard,
		EarlierGroups:        groupViews,
		TotalEarlierRuns:     int32(len(earlier)),
		HasMoreEarlierRuns:   hasMoreEarlier,
		ShowAllRuns:          showAllRuns,
		EarlierTitle:         earlierTitle,
		EarlierCountText:     earlierCountTxt,
		ViewAllText:          viewAllTxt,
		EmptyHistory:         emptyHistory,
		EmptyHistoryText:     emptyHistoryTxt,
		Message:              task.Spec.Message,
		TimingText:           timingTxt,
		NotifyOnFinish:       task.Spec.NotifyOnFinish(),
		HasLimits:            !text.IsEmpty(limitsTxt),
		LimitsText:           limitsTxt,
		TargetType:           targetType,
		TargetSessionId:      task.Spec.Target.Session,
		TargetLabel:          targetLbl,
		TargetValue:          targetVal,
		CanOpenTargetSession: canOpenTarget,
		PermissionsText:      permTxt,
		PermissionsIsDanger:  permDanger,
		CanEditPermissions:   canEditPerm,
		TaskName:             task.Spec.Title,
		CreationFooter:       schedule.CreationFooterText(task, bounds),
		Takeover:             mapTakeoverView(task),
		Actions:              actions,
		MenuSubtitle:         taskMenuSubtitle(st, entry, bounds),
		InitialLoaded:        st.World.MachinesListed || st.World.SessionsListed || st.World.PrefsLoaded,
		Repeats:              !schedule.OneShot(task),
		Stopped:              isStopped,
		StoppedLead:          stoppedLead,
		DetailSubtitleRest:   detailSubtitleRest,
		Cli:                  taskEffectiveCLI(st, entry),
		LatestResultTitle:    text.Msg(text.KeyScheduleLatestResult),
	}
}
