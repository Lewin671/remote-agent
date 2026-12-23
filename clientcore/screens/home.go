package screens

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	"google.golang.org/protobuf/proto"
)

// BuildHome constructs the HomeViewModel using an optional ended-list data window (endedLimit).
// endedLimit == 0 defaults to lists.EndedPage (30); endedLimit < 0 returns all held ended items.
func BuildHome(st *State, endedLimit int) *corev1.HomeViewModel {
	if st == nil {
		st = NewState(nil)
	}
	dw := displayWorld(st)
	projRes, homeData := lists.BuildProjectsAndHome(&dw, st.RememberedScope, st.RememberedScopeToken, nil, st.Scope, st.ProjectSearch, st.HomeFilterQuery, st.Cal, lists.HomeShown{
		AllAttention:      true,
		AllRunning:        true,
		Ended:             endedLimit,
		SkipAttentionCard: true,
	})

	scope := homeData.ResolvedScope
	var scopeTitle *corev1.Text
	if scope.AllProjects {
		scopeTitle = text.Msg(text.KeyHomeAllProjects)
	} else if scope.Name != "" {
		scopeTitle = text.Plain(scope.Name)
	} else {
		scopeTitle = text.Msg(text.KeyProjectsUnknown)
	}

	canStart := false
	for _, m := range dw.Machines {
		if lists.MachineReachable(m) {
			canStart = true
			break
		}
	}

	sessionListErr := ReasonText(st.SessionListError)
	headline := buildHomeHeadlineView(homeData.Headline, st.World.LiveLoaded, sessionListErr)
	subtitle, subDetails, subConnecting := buildHomeStatusSubtitle(homeData.Headline, st.World.LiveLoaded, sessionListErr)
	var banners []*corev1.BannerView
	if s := clockSkewNoticeText(st.World.AccountClockSkewed); !text.IsEmpty(s) {
		b := bannerView(bannerClockSkew, true, false, false, s, nil, corev1.BannerAction_BANNER_ACTION_UNSPECIFIED)
		b.ShowInSidebar, b.ClockIcon = true, true
		banners = append(banners, b)
	}
	if isMgr := isAccountManager(st, nil); isMgr {
		if msg := recoveryBannerNotice(isMgr, st.RecoveryPending, st.RecoveryStatusStale, st.RecoveryReadyMs); !text.IsEmpty(msg) {
			var act *corev1.Text
			actKind := corev1.BannerAction_BANNER_ACTION_UNSPECIFIED
			if st.RecoveryPending {
				act = text.Msg(text.KeyDockHandle)
				actKind = corev1.BannerAction_BANNER_ACTION_OPEN_SECURITY
			}
			b := bannerView(bannerRecovery, true, false, false, msg, act, actKind)
			b.ShowInSidebar = true
			banners = append(banners, b)
		}
	}
	if msg := leaseBannerNotice(st); !text.IsEmpty(msg) {
		b := bannerView(bannerLease, true, false, false, msg, nil, corev1.BannerAction_BANNER_ACTION_UNSPECIFIED)
		b.ShowInSidebar = true
		banners = append(banners, b)
	}
	if !text.IsEmpty(sessionListErr) {
		b := bannerView(bannerListError, false, true, false, sessionListErr, text.Msg(text.KeyCommonRetry), corev1.BannerAction_BANNER_ACTION_RETRY_LOAD)
		b.ShowInSidebar, b.ShowInEmpty, b.BlocksLoadingSkeleton = true, true, true
		banners = append(banners, b)
	}
	banners = append(banners, unreadContentBanners(dw.Machines)...)
	if st.World.PrefsSyncing {
		b := bannerView(bannerPrefsSyncing, false, false, true, text.Msg(text.KeyProjectsSyncing), nil, corev1.BannerAction_BANNER_ACTION_UNSPECIFIED)
		b.ShowInSidebar, b.ShowInEmpty = true, true
		banners = append(banners, b)
	} else if (st.World.PrefsLoadFailed || st.PrefsBroken) && st.World.Prefs == nil {
		b := bannerView(bannerPrefsLoadFailed, false, true, false, text.Msg(text.KeyProjectsLoadFailed), text.Msg(text.KeyCommonRetry), corev1.BannerAction_BANNER_ACTION_RETRY_LOAD)
		b.ShowInEmpty = true
		banners = append(banners, b)
	}
	effectiveEnded := endedLimit
	if effectiveEnded == 0 {
		effectiveEnded = lists.EndedPage
	}
	emptyView := buildHomeEmptyView(homeData.Empty, st)
	sessDot := corev1.TabDotKind_TAB_DOT_KIND_NONE
	if homeData.WaitingTotal > 0 {
		sessDot = corev1.TabDotKind_TAB_DOT_KIND_WAIT
	}
	vm := &corev1.HomeViewModel{
		ScopeSelectable:       len(projRes.Listed) > 1,
		ScopeKey:              scope.Key,
		ScopeTitle:            scopeTitle,
		ScopeShortPath:        scope.ShortPath,
		Connection:            buildConnectionStatus(st),
		Headline:              headline,
		Empty:                 emptyView,
		CanFilter:             homeData.ShowFilter,
		FilterQuery:           st.HomeFilterQuery,
		WaitingTotal:          homeData.WaitingTotal,
		LiveTotal:             homeData.RunningTotal,
		EndedTotal:            homeData.EndedTotal,
		TimelineTotal:         homeData.TimelineTotal,
		CanStart:              canStart,
		SelectedSessionId:     st.HomeSelectedSessionID,
		EndedLimit:            int32(effectiveEnded),
		Banners:               banners,
		Subtitle:              subtitle,
		SubtitleDetailsAction: subDetails,
		SubtitleIsConnecting:  subConnecting,
		SessionsTabDot:        sessDot,
		SchedulesTabDot:       schedulesTabDot(st),
	}

	heldResolved := st.HomeFocus != nil &&
		(st.HomeFocus.Phase == corev1.HomeFocusPhase_HOME_FOCUS_PHASE_RESOLVED_THIS_CLIENT ||
			st.HomeFocus.Phase == corev1.HomeFocusPhase_HOME_FOCUS_PHASE_RESOLVED_ELSEWHERE)
	if heldResolved && st.HomeFilterQuery == "" {
		switch st.HomeFocus.Kind {
		case HomeFocusApproval:
			if st.HomeFocus.HeldApproval != nil {
				cardCopy := proto.CloneOf(st.HomeFocus.HeldApproval)
				cardCopy.Phase = st.HomeFocus.Phase
				cardCopy.ResolutionText = st.HomeFocus.ResolutionText
				cardCopy.Actions = nil
				vm.TopAttentionSessionId = st.HomeFocus.SessionID
				vm.TopAttentionActionable = true
				vm.TopAttentionCard = cardCopy
			}
		case HomeFocusQuestion:
			if st.HomeFocus.HeldQuestion != nil {
				qCopy := proto.CloneOf(st.HomeFocus.HeldQuestion)
				qCopy.Phase = st.HomeFocus.Phase
				qCopy.ResolutionText = st.HomeFocus.ResolutionText
				qCopy.PickedOptionNum = st.HomeFocus.PickedOptionNum
				vm.TopAttentionSessionId = st.HomeFocus.SessionID
				vm.TopAttentionActionable = true
				vm.TopAttentionQuestion = qCopy
			}
		}
	}

	filtering := st.HomeFilterQuery != ""
	var curGroup *corev1.EndedGroupView
	var endedShown int
	for _, row := range homeData.Items {
		switch row.Kind {
		case lists.HomeRowAttention:
			if !filtering && vm.TopAttentionSessionId == "" && row.Item != nil {
				vm.TopAttentionSessionId = row.Item.ID
				switch row.Item.RawStatus {
				case lists.StatusApproval:
					vm.TopAttentionActionable = true
					vm.TopAttentionCard = buildAttentionCardView(row.Item, st)
				case lists.StatusQuestion:
					if qCard := buildHomeQuestionCardView(row.Item, st); qCard != nil {
						vm.TopAttentionActionable = true
						vm.TopAttentionQuestion = qCard
					}
				}
			}
			attRow := buildAttentionRowView(row.Item, homeData.Meta, st.Cal, st.HomeSelectedSessionID == row.Item.ID)
			if !filtering && attRow != nil && (vm.TopAttentionCard != nil || vm.TopAttentionQuestion != nil) && attRow.SessionId == vm.TopAttentionSessionId {
				attRow.PromotedToTop = true
			}
			vm.Attention = append(vm.Attention, attRow)
			if tile := buildHomeTileView(row.Item, st.HomeSelectedSessionID == row.Item.ID); tile != nil {
				vm.Tiles = append(vm.Tiles, tile)
			}
		case lists.HomeRowRunning:
			vm.Running = append(vm.Running, buildSessionRow(row.Item, homeData.Meta, st.Cal, st.HomeSelectedSessionID == row.Item.ID))
			if tile := buildHomeTileView(row.Item, st.HomeSelectedSessionID == row.Item.ID); tile != nil {
				vm.Tiles = append(vm.Tiles, tile)
			}
		case lists.HomeRowSectionLabel:
			if row.EndedGroup != nil {
				curGroup = &corev1.EndedGroupView{
					GroupKey: row.EndedGroup.Key,
					Label:    endedGroupLabel(row.EndedGroup, st.Cal),
				}
				vm.EndedGroups = append(vm.EndedGroups, curGroup)
			}
		case lists.HomeRowEnded:
			if curGroup != nil {
				curGroup.Items = append(curGroup.Items, buildEndedRow(row.Item, homeData.Meta, st.Cal, st.HomeSelectedSessionID == row.Item.ID))
				endedShown++
			}
		case lists.HomeRowTail:
			if row.Tail != nil {
				var summary *corev1.Text
				if filtering && homeData.WantAll && homeData.MatchedSize > 0 {
					summary = text.Msg(text.KeyHomeMatchesLoading, text.Int("count", int64(homeData.MatchedSize)), text.Str("query", st.HomeFilterQuery))
				}
				canMore := homeData.HasMoreEnded && (row.Tail.Kind == lists.TailTotalLoadEarlier || row.Tail.Kind == lists.TailTotal || row.Tail.Kind == lists.TailFilterMatches)
				// Filter mode drains all server pages via RequestAllSessions; once settled, TailFilterMatches
				// stays clickable via canMore rather than auto-expanding and mutating homeEndedLimit.
				heldMore := int(homeData.EndedHeld) > endedShown
				canAutoServer := st.World.Connection == lists.ConnConnected && (homeData.WantPage || (st.World.HasMoreSessions && (canMore || endedShown < effectiveEnded)))
				autoTok := ""
				if !filtering && !st.World.LoadingMoreSessions && st.World.SessionListError == "" && (heldMore || canAutoServer) {
					autoTok = endedAutoLoadToken(effectiveEnded, endedShown, st)
				}
				vm.EndedTail = buildTailRow(row.Tail, sessionListErr, canMore, autoTok, summary)
			}
		}
	}
	if len(vm.Attention) > 0 {
		vm.WaitingSectionTitle = text.Msg(text.KeyHomeStatusWaiting, text.Int("count", int64(len(vm.Attention))))
	}
	vm.NewTaskPrimary = canStart && len(vm.Tiles) == 0 && !emptyView.GetCanAddDevice() && !emptyView.GetCanRetry()
	if !filtering {
		vm.AttentionFoldLimit = lists.AttentionMax
		runLimit := lists.RunningMax
		for i, r := range vm.Running {
			if r.Selected && i >= runLimit {
				runLimit = i + 1
			}
		}
		vm.RunningFoldLimit = int32(runLimit)
	}

	vm.ScopeMenu = make([]*corev1.ScopeRowView, 0, len(projRes.ScopeRows))
	for _, sr := range projRes.ScopeRows {
		if sr.Scope.AllProjects {
			vm.ScopeMenu = append(vm.ScopeMenu, &corev1.ScopeRowView{
				Key:          "",
				Name:         text.Msg(text.KeyHomeAllProjects),
				Subtitle:     text.Msg(text.KeyProjectsCount, text.Int("count", int64(sr.ProjectCount))),
				WaitingCount: sr.WaitingCount,
				LiveCount:    sr.LiveCount,
				Checked:      sr.Current,
				AllProjects:  true,
			})
			continue
		}
		var nameText *corev1.Text
		if sr.Scope.Name != "" {
			nameText = text.Plain(sr.Scope.Name)
		} else {
			nameText = text.Msg(text.KeyProjectsUnknown)
		}
		allOffline := false
		if sr.Project != nil {
			allOffline = sr.Project.AllOffline
		}
		vm.ScopeMenu = append(vm.ScopeMenu, &corev1.ScopeRowView{
			Key:          sr.Scope.Key,
			Name:         nameText,
			ShortPath:    sr.Scope.ShortPath,
			Subtitle:     projectSubtitleText(sr.Project, st.Cal, true),
			WaitingCount: sr.WaitingCount,
			LiveCount:    sr.LiveCount,
			AllOffline:   allOffline,
			Checked:      sr.Current,
			AllProjects:  false,
		})
	}

	vm.SidebarProjects = buildProjectListing(projRes, st, true)
	return vm
}

func displayWorld(st *State) lists.World {
	if st == nil || (!st.DisplayGrace && !st.ReachabilityUnknown) {
		return st.World
	}
	w := st.World
	unlinked := false
	w.Unlinked = &unlinked
	if st.DisplayGrace {
		w.Connection = lists.ConnConnected
	}
	if len(st.World.Machines) > 0 {
		machines := make([]*lists.Machine, len(st.World.Machines))
		for i, m := range st.World.Machines {
			if m == nil {
				continue
			}
			mc := *m
			mUnlinked := false
			mc.Unlinked = &mUnlinked
			if st.DisplayGrace {
				reachable := mc.Online || (m.Reachable != nil && *m.Reachable)
				mc.Reachable = &reachable
				mc.ReachabilityUnknown = false
			} else if st.ReachabilityUnknown && !lists.MachineReachable(&mc) {
				mc.ReachabilityUnknown = true
			}
			machines[i] = &mc
		}
		w.Machines = machines
	}
	return w
}

func homeRunningSub(run, idle int32) *corev1.Text {
	switch {
	case run > 0 && idle > 0:
		return text.Msg(text.KeyHomeRunningAndIdle, text.Int("count", int64(run)), text.Int("idle", int64(idle)))
	case run > 0:
		return text.Msg(text.KeyHomeRunningCount, text.Int("count", int64(run)))
	case idle > 0:
		return text.Msg(text.KeyHomeOtherIdle, text.Int("count", int64(idle)))
	default:
		return nil
	}
}

func buildHomeStatusSubtitle(h *lists.HomeHeadlineInfo, liveLoaded bool, errText *corev1.Text) (sub *corev1.Text, details bool, connecting bool) {
	if h == nil {
		return nil, false, false
	}
	switch h.Kind {
	case lists.HeadlineNoNetwork:
		if h.Kept {
			return text.Msg(text.KeyConnectionNoNetworkBelow), false, false
		}
		return text.Msg(text.KeyConnectionNoNetwork), false, false
	case lists.HeadlineConnecting:
		if h.Kept {
			return text.Msg(text.KeyConnectionConnectingPrevious), false, true
		}
		return text.Msg(text.KeyConnectionConnecting), false, true
	case lists.HeadlineReconnecting:
		if h.Kept || liveLoaded {
			return text.Msg(text.KeyConnectionReconnectingPrevious), false, true
		}
		return text.Msg(text.KeyConnectionReconnecting), false, true
	case lists.HeadlineNoServer:
		if h.SubError && hasReason(errText, h.RawError) {
			return text.Msg(text.KeyHomeListFailed, reasonArg("reason", errText, h.RawError)), h.Details, false
		}
		if h.Kept {
			return text.Msg(text.KeyConnectionNoServerPrevious), h.Details, false
		}
		return text.Msg(text.KeyConnectionNoServer), h.Details, false
	case lists.HeadlineUnreadable:
		return text.Msg(text.KeyHomeSessionsUnavailable), false, false
	}
	w, r, idle := h.ActiveWaitingCount, h.RunningCount, h.IdleCount
	switch {
	case w > 0 && r > 0:
		return text.Msg(text.KeyHomeStatusWaitingAndRunning, text.Int("count", int64(w)), text.Int("running", int64(r))), false, false
	case w > 0:
		return text.Msg(text.KeyHomeStatusWaiting, text.Int("count", int64(w))), false, false
	case r > 0:
		return text.Msg(text.KeyHomeStatusRunning, text.Int("count", int64(r))), false, false
	case idle > 0:
		return text.Msg(text.KeyHomeStatusIdle, text.Int("count", int64(idle))), false, false
	case h.OnlineMachines > 0:
		return text.Msg(text.KeyHomeStatusComputersOnline, text.Int("count", int64(h.OnlineMachines))), false, false
	case h.TotalMachines > 0:
		return text.Msg(text.KeyHomeStatusNoComputersOnline), false, false
	default:
		return nil, false, false
	}
}

func buildHomeTileView(item *lists.SessionItem, selected bool) *corev1.HomeTileView {
	if item == nil {
		return nil
	}
	title := sessionTitleText(item)
	p := lists.PendingAction{}
	if item.Session != nil {
		p = item.Session.Pending
	}
	var state corev1.HomeTileState
	var statusTxt *corev1.Text
	switch item.ShownStatus {
	case lists.StatusApproval:
		state = corev1.HomeTileState_HOME_TILE_STATE_WAITING
		if p.ApprovalCommand != "" {
			statusTxt = text.Msg(text.KeyListStateRequestCommandPlain)
		} else {
			statusTxt = text.Msg(text.KeyListStateRequestPermissionPlain)
		}
	case lists.StatusQuestion:
		state = corev1.HomeTileState_HOME_TILE_STATE_WAITING
		statusTxt = text.Msg(text.KeyListStateAskingShort)
	case lists.StatusPlan:
		state = corev1.HomeTileState_HOME_TILE_STATE_WAITING
		statusTxt = text.Msg(text.KeyListStatePlan)
	case lists.StatusPopup:
		state = corev1.HomeTileState_HOME_TILE_STATE_WAITING
		statusTxt = text.Msg(text.KeyListStatePopupShort)
	case lists.StatusStarting:
		state = corev1.HomeTileState_HOME_TILE_STATE_RUNNING
		statusTxt = text.Msg(text.KeyListStateStartingShort)
	case lists.StatusRunning:
		state = corev1.HomeTileState_HOME_TILE_STATE_RUNNING
		if item.PlainPreview != "" {
			statusTxt = text.Plain(item.PlainPreview)
		} else {
			statusTxt = text.Msg(text.KeyListStateRunning)
		}
	case lists.StatusIdle:
		state = corev1.HomeTileState_HOME_TILE_STATE_IDLE
		statusTxt = text.Msg(text.KeyListStateIdle)
	case lists.StatusOffline, lists.StatusUnlinked:
		state = corev1.HomeTileState_HOME_TILE_STATE_DISCONNECTED
		statusTxt = text.Msg(text.KeyListStateUnlinked)
	default:
		state = corev1.HomeTileState_HOME_TILE_STATE_IDLE
		statusTxt = statusText(item.ShownStatus)
	}
	if state == corev1.HomeTileState_HOME_TILE_STATE_WAITING && item.OutsideScope && item.ProjectName != "" {
		statusTxt = text.JoinLiteral(" · ", text.Plain(item.ProjectName), statusTxt)
	}
	var a11y *corev1.Text
	if state == corev1.HomeTileState_HOME_TILE_STATE_WAITING {
		a11y = text.Msg(text.KeyHomeTileA11YWaiting, text.ArgText("title", title), text.ArgText("status", statusTxt))
	} else {
		a11y = text.Msg(text.KeyHomeTileA11Y, text.ArgText("title", title), text.ArgText("status", statusTxt))
	}
	return &corev1.HomeTileView{
		SessionId:    item.ID,
		MachineId:    item.MachineID,
		Title:        title,
		StatusText:   statusTxt,
		Cli:          item.Agent,
		State:        state,
		Status:       mapStatus(item.ShownStatus),
		OutsideScope: item.OutsideScope,
		Selected:     selected,
		A11YLabel:    a11y,
	}
}

func buildHomeHeadlineView(h *lists.HomeHeadlineInfo, liveLoaded bool, errText *corev1.Text) *corev1.HomeHeadlineView {
	if h == nil {
		return &corev1.HomeHeadlineView{
			Kind: corev1.HeadlineKind_HEADLINE_KIND_EMPTY,
		}
	}
	v := &corev1.HomeHeadlineView{
		SubError:      h.SubError,
		SubPath:       h.SubPath,
		DetailsAction: h.Details,
		Unlinked:      h.Unlinked,
	}
	switch h.Kind {
	case lists.HeadlineNoNetwork:
		v.Kind = corev1.HeadlineKind_HEADLINE_KIND_ERROR
		v.Title = text.Msg(text.KeyConnectionNoNetwork)
		if h.Kept {
			v.Sub = text.Msg(text.KeyConnectionPreviousBelow)
		} else {
			v.Sub = text.Msg(text.KeyConnectionNetworkRequired)
		}
	case lists.HeadlineConnecting:
		v.Kind = corev1.HeadlineKind_HEADLINE_KIND_ERROR
		v.IsConnecting = true
		v.Title = text.Msg(text.KeyConnectionConnecting)
		if h.Kept {
			v.Sub = text.Msg(text.KeyConnectionPreviousBelow)
		}
	case lists.HeadlineReconnecting:
		v.Kind = corev1.HeadlineKind_HEADLINE_KIND_ERROR
		v.IsConnecting = true
		v.Title = text.Msg(text.KeyConnectionReconnecting)
		if h.Kept || liveLoaded {
			v.Sub = text.Msg(text.KeyConnectionPreviousBelow)
		}
	case lists.HeadlineNoServer:
		v.Kind = corev1.HeadlineKind_HEADLINE_KIND_ERROR
		v.Title = text.Msg(text.KeyConnectionNoServer)
		if h.SubError && hasReason(errText, h.RawError) {
			v.Sub = text.Msg(text.KeyHomeListFailed, reasonArg("reason", errText, h.RawError))
		} else if h.Kept {
			v.Sub = text.Msg(text.KeyConnectionPreviousBelow)
		}
	case lists.HeadlineWaiting:
		v.Kind = corev1.HeadlineKind_HEADLINE_KIND_WAITING
		v.HighlightCount = h.WaitingCount
		v.HighlightArg = "count"
		v.Title = text.Msg(text.KeyHomeWaitingCount, text.Int("count", int64(h.WaitingCount)))
		v.Sub = homeRunningSub(h.RunningCount, h.IdleCount)
	case lists.HeadlineRunning:
		v.Kind = corev1.HeadlineKind_HEADLINE_KIND_RUNNING
		v.Title = text.Msg(text.KeyHomeRunningCount, text.Int("count", int64(h.RunningCount)))
		if h.IdleCount > 0 {
			v.Sub = text.Msg(text.KeyHomeOtherIdle, text.Int("count", int64(h.IdleCount)))
		}
	case lists.HeadlineEmptyProject:
		v.Kind = corev1.HeadlineKind_HEADLINE_KIND_EMPTY
		v.Title = text.Msg(text.KeyHomeProjectNoSessions)
		v.Sub = text.Plain(h.ProjectShortPath)
	case lists.HeadlineUnreadable:
		v.Kind = corev1.HeadlineKind_HEADLINE_KIND_ERROR
		v.Title = text.Msg(text.KeyHomeSessionsUnavailable)
		if hasReason(errText, h.RawError) {
			v.Sub = text.Msg(text.KeyHomeListFailed, reasonArg("reason", errText, h.RawError))
		}
	case lists.HeadlineNoSessions:
		v.Kind = corev1.HeadlineKind_HEADLINE_KIND_EMPTY
		v.Title = text.Msg(text.KeyHomeNoSessions)
	case lists.HeadlineNothingWaits:
		v.Kind = corev1.HeadlineKind_HEADLINE_KIND_EMPTY
		v.Title = text.Msg(text.KeyHomeNothingWaiting)
		if h.IdleCount > 0 {
			v.Sub = text.Msg(text.KeyHomeIdleCount, text.Int("count", int64(h.IdleCount)))
		}
	}
	return v
}

func buildHomeEmptyView(e *lists.HomeEmptyInfo, st *State) *corev1.HomeEmptyView {
	if e == nil {
		return &corev1.HomeEmptyView{Kind: corev1.HomeEmptyKind_HOME_EMPTY_KIND_NONE}
	}
	v := &corev1.HomeEmptyView{}
	switch e.Kind {
	case lists.HomeEmptyLoading:
		v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_LOADING
		v.Message = text.Msg(text.KeyCommonLoading)
	case lists.HomeEmptyNoMachines:
		if !st.World.IsManager {
			v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_NO_MACHINES_MEMBER
			mgrName := ManagerNameText(st.State)
			if hasReason(mgrName, st.World.ManagerName) {
				v.Message = text.Msg(text.KeyHomeAddViaManager, reasonArg("name", mgrName, st.World.ManagerName))
			} else {
				v.Message = text.Msg(text.KeyHomeAddViaManager, text.ArgText("name", text.Msg(text.KeySecurityClient)))
			}
		} else {
			v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_NO_MACHINES
			v.Command = "remote-agent account join"
			v.Message = text.Msg(text.KeyHomeNoMachinesSetup, text.Str("command", v.Command))
			v.CanAddDevice = true
		}
	case lists.HomeEmptyUnlinked:
		if st.World.Connection == lists.ConnNoNetwork {
			v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_NO_NETWORK
			v.Message = text.Msg(text.KeyConnectionNoNetworkEmpty)
		} else {
			v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_LIST_FAILED
			v.Message = text.Msg(text.KeyHomeSessionsUnavailable)
			v.CanRetry = true
		}
	case lists.HomeEmptyNoneOnline:
		v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_NO_ONLINE
		v.Command = "remote-agent daemon"
		v.Message = text.Msg(text.KeyHomeNoOnlineComputer, text.Str("command", v.Command))
	case lists.HomeEmptyReady:
		v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_READY_TO_START
		v.ReadyMachineId = e.ReadyMachineID
		v.ReadyMachineName = e.ReadyMachineName
		v.Message = text.Msg(text.KeyHomeOnlineStart, text.Str("name", e.ReadyMachineName))
		v.CanStartFirst = true
	case lists.HomeEmptyScope:
		v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_SCOPED_PROJECT
		v.Message = text.Msg(text.KeyHomeEmptyProjectStart)
	default:
		v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_NONE
	}
	return v
}

func sessionUIFor(st *State, sid string) *SessionUIState {
	if st == nil || st.SessionUIForFn == nil || sid == "" {
		return nil
	}
	return st.SessionUIForFn(sid)
}

func homeFocusPhaseForCommand(cmd *corev1.SessionCommandState) corev1.HomeFocusPhase {
	if cmd == nil {
		return corev1.HomeFocusPhase_HOME_FOCUS_PHASE_IDLE
	}
	if cmd.Busy || cmd.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_PENDING {
		return corev1.HomeFocusPhase_HOME_FOCUS_PHASE_SUBMITTING
	}
	if cmd.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED ||
		cmd.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN ||
		cmd.Frozen || cmd.Expired {
		return corev1.HomeFocusPhase_HOME_FOCUS_PHASE_FAILED
	}
	return corev1.HomeFocusPhase_HOME_FOCUS_PHASE_IDLE
}

// CurrentHomeTopAttention returns the live top actionable attention card on Home (ignoring held resolved focus).
func CurrentHomeTopAttention(st *State) (kind HomeFocusKind, sessionID, itemID string, approval *corev1.AttentionCardView, question *corev1.HomeQuestionCardView) {
	if st == nil {
		return HomeFocusNone, "", "", nil, nil
	}
	dw := displayWorld(st)
	_, homeData := lists.BuildProjectsAndHome(&dw, st.RememberedScope, st.RememberedScopeToken, nil, st.Scope, st.ProjectSearch, "", st.Cal, lists.HomeShown{
		AllAttention:      true,
		AllRunning:        false,
		Ended:             1,
		SkipAttentionCard: true,
	})
	for _, row := range homeData.Items {
		if row.Kind != lists.HomeRowAttention || row.Item == nil {
			continue
		}
		switch row.Item.RawStatus {
		case lists.StatusApproval:
			card := buildAttentionCardView(row.Item, st)
			if card != nil && card.ApprovalId != "" {
				return HomeFocusApproval, card.SessionId, card.ApprovalId, card, nil
			}
		case lists.StatusQuestion:
			qCard := buildHomeQuestionCardView(row.Item, st)
			if qCard != nil && qCard.QuestionId != "" {
				return HomeFocusQuestion, qCard.SessionId, qCard.QuestionId, nil, qCard
			}
		}
		return HomeFocusNone, row.Item.ID, "", nil, nil
	}
	return HomeFocusNone, "", "", nil, nil
}

func buildAttentionCardView(item *lists.SessionItem, st *State) *corev1.AttentionCardView {
	if item == nil {
		return nil
	}
	p := lists.PendingAction{}
	if item.Session != nil {
		p = item.Session.Pending
	}
	isCmd := p.ApprovalCommand != ""
	var kindText *corev1.Text
	if isCmd {
		kindText = text.Msg(text.KeyListStateRequestCommandPlain)
	} else {
		kindText = text.Msg(text.KeyListStateRequestPermissionPlain)
	}
	var body string
	if isCmd {
		body = lists.ApprovalDisplay(p.ApprovalCommand)
	} else if p.ApprovalToolInput != "" {
		body = lists.ApprovalDisplay(p.ApprovalToolInput)
	}
	var whereParts []*corev1.Text
	if item.ProjectName != "" {
		whereParts = append(whereParts, text.Plain(item.ProjectName))
	}
	if item.MachineName != "" {
		whereParts = append(whereParts, text.Plain(item.MachineName))
	}
	var timeText *corev1.Text
	if item.MinutesLeft > 0 {
		rem := text.Msg(text.KeyHomeIosApprovalRemaining, text.Int("count", item.MinutesLeft))
		timeText = text.Msg(text.KeyApprovalTimeoutNote, text.ArgText("remaining", rem))
	}
	var alwaysLabel *corev1.Text
	if st != nil {
		for _, m := range st.World.Machines {
			if m.ID == item.MachineID && m.Meta != nil && m.Meta.GetCapabilities().GetApprovalAlways() {
				alwaysLabel = text.Msg(text.KeyApprovalAlwaysAllow)
				break
			}
		}
	}
	locked := false
	if st != nil {
		dw := displayWorld(st)
		var mac *lists.Machine
		for _, m := range dw.Machines {
			if m != nil && m.ID == item.MachineID {
				mac = m
				break
			}
		}
		locked = dw.AccountControlLost || dw.AccountClockSkewed || lists.WorldUnlinked(&dw) || !lists.MachineReachable(mac)
	}
	ui := sessionUIFor(st, item.ID)
	slotKey := "approval:" + item.ID + ":" + p.ApprovalID
	rec := commandRec(ui, slotKey)
	cmd := buildApprovalCommandState(ui, slotKey, rec)
	deadlineExpired := p.ApprovalDeadlineMs > 0 && st != nil && st.Cal.NowMs > 0 && st.Cal.NowMs >= p.ApprovalDeadlineMs
	baseLocked := locked || p.ApprovalSkeleton || deadlineExpired
	denyingOpen := ui != nil && ui.ApprovalDenyOpen[p.ApprovalID]
	holdOpenCard := denyingOpen && rec != nil && rec.DenySubmit &&
		(rec.Busy || rec.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_FAILED || rec.Status == corev1.SessionCommandStatus_SESSION_COMMAND_STATUS_UNKNOWN)
	phase := homeFocusPhaseForCommand(cmd)
	var cwd, home string
	if item.Session != nil && item.Session.Info != nil {
		cwd = item.Session.Info.Cwd
	}
	if st != nil {
		for _, m := range st.World.Machines {
			if m != nil && m.ID == item.MachineID && m.Meta != nil {
				home = m.Meta.Home
				break
			}
		}
	}
	desc := lists.ShortenPaths(lists.ApprovalDisplay(p.ApprovalDescription), cwd, home)
	ver := ApprovalBodyVersion(body, desc, p.ApprovalSkeleton)
	var gate *ApprovalGateState
	if ui != nil {
		gate = ui.ApprovalGate[p.ApprovalID+"\x00"+ver]
	}
	cardLocked := baseLocked || commandLocked(cmd)
	actions := buildApprovalActionsView(
		approvalSurfaceHome, ver, body, p.ApprovalSkeleton, p.ApprovalTruncated,
		baseLocked, cardLocked, alwaysLabel != nil, denyingOpen, holdOpenCard, cmd, gate,
	)
	return &corev1.AttentionCardView{
		SessionId:             item.ID,
		ApprovalId:            p.ApprovalID,
		Title:                 sessionTitleText(item),
		KindText:              kindText,
		Where:                 text.JoinLiteral(" · ", whereParts...),
		Time:                  timeText,
		Hot:                   item.MinutesLeft == 1, // under a minute, as in the session
		Body:                  body,
		ToolName:              lists.ApprovalDisplay(p.ApprovalToolName),
		Truncated:             p.ApprovalTruncated,
		AlwaysLabel:           alwaysLabel,
		Locked:                cardLocked,
		Command:               cmd,
		Phase:                 phase,
		DenyReasonPlaceholder: text.Msg(text.KeyApprovalReasonPlaceholder),
		Description:           desc,
		IsSkeleton:            p.ApprovalSkeleton,
		Actions:               actions,
	}
}

func buildAttentionRowView(item *lists.SessionItem, meta lists.RowMeta, cal lists.Calendar, selected bool) *corev1.AttentionRowView {
	if item == nil {
		return nil
	}
	title := sessionTitleText(item)
	var kindText *corev1.Text
	var summary *corev1.Text
	var sidebarLead *corev1.Text
	var detailParts []*corev1.Text
	p := lists.PendingAction{}
	hasApprovalCmd := false
	if item.Session != nil {
		p = item.Session.Pending
	}
	switch item.RawStatus {
	case lists.StatusApproval:
		if p.ApprovalCommand != "" {
			hasApprovalCmd = true
			cmd := lists.ApprovalDisplay(p.ApprovalCommand)
			kindText = text.Msg(text.KeyListStateRequestCommandPlain)
			summary = text.Msg(text.KeyListStateRequestCommand, text.Str("command", cmd))
			sidebarLead = summary
			detailParts = append(detailParts, text.Plain(cmd))
		} else if p.ApprovalToolName != "" {
			tool := lists.ApprovalDisplay(p.ApprovalToolName)
			kindText = text.Msg(text.KeyListStateRequestPermissionPlain)
			summary = text.Msg(text.KeyListStateRequestPermission, text.Str("tool", tool))
			sidebarLead = summary
			detailParts = append(detailParts, text.Plain(tool))
		} else {
			kindText = text.Msg(text.KeyListStateApproval)
			summary = kindText
			sidebarLead = text.Msg(text.KeyListStateRequestPermissionPlain)
		}
	case lists.StatusQuestion:
		agentName := lists.AgentInfo(item.Agent).Name
		if agentName != "" {
			kindText = text.Msg(text.KeyListStateAgentAsking, text.Str("agent", agentName))
		} else {
			kindText = text.Msg(text.KeyListStateQuestion)
		}
		summary = kindText
		sidebarLead = text.Msg(text.KeyListStateAskingShort)
	case lists.StatusPlan:
		kindText = text.Msg(text.KeyListStatePlan)
		summary = kindText
		sidebarLead = kindText
	case lists.StatusPopup:
		kindText = text.Msg(text.KeyListStatePopup)
		summary = kindText
		sidebarLead = text.Msg(text.KeyListStatePopupShort)
	default:
		kindText = statusText(item.ShownStatus)
		summary = kindText
		sidebarLead = text.Msg(text.KeyListStateUnlinked)
	}

	showProj := (meta.ShowProject || item.OutsideScope) && item.ProjectName != ""
	var extra []*corev1.Text
	if showProj {
		extra = append(extra, text.Plain(item.ProjectName))
	}
	if meta.ShowMachine && item.MachineName != "" {
		extra = append(extra, text.Plain(item.MachineName))
	}
	if item.MinutesLeft > 0 {
		extra = append(extra, text.Msg(text.KeyHomeIosApprovalRemaining, text.Int("count", item.MinutesLeft)))
	}
	fullSummary := summary
	if len(extra) > 0 {
		fullSummary = text.JoinLiteral(" · ", append([]*corev1.Text{summary}, extra...)...)
		detailParts = append(detailParts, extra...)
	}
	secondLine := sidebarLead
	if !hasApprovalCmd && showProj {
		secondLine = text.JoinLiteral(" · ", sidebarLead, text.Plain(item.ProjectName))
	}
	var timeText *corev1.Text
	if item.AttentionMs > 0 {
		timeText = formatRelativeTime(item.AttentionMs, cal)
	}
	return &corev1.AttentionRowView{
		SessionId:    item.ID,
		MachineId:    item.MachineID,
		Title:        title,
		KindText:     kindText,
		Summary:      fullSummary,
		Detail:       text.JoinLiteral(" · ", detailParts...),
		OutsideScope: item.OutsideScope,
		Cli:          item.Agent,
		Selected:     selected,
		Time:         timeText,
		SecondLine:   secondLine,
	}
}

func endedGroupLabel(g *lists.EndedGroup, cal lists.Calendar) *corev1.Text {
	switch g.Kind {
	case lists.GroupToday:
		return text.Msg(text.KeyTimeToday)
	case lists.GroupYesterday:
		return text.Msg(text.KeyTimeYesterday)
	case lists.GroupWeek:
		if g.RepMs > 0 {
			return text.Time(g.RepMs, corev1.TimestampStyle_TIMESTAMP_STYLE_WEEKDAY)
		}
		idx := int(g.WeekdayIndex)
		if idx < 0 || idx >= len(weekdayCodes) {
			idx = 0
		}
		return text.Msg(text.KeyTimeWeekday, text.Str("day", weekdayCodes[idx]))
	default:
		if g.Year != 0 && (cal.NowYear == 0 || g.Year != cal.NowYear) {
			return text.Msg(text.KeyTimeYearMonthGroup, text.Int("year", int64(g.Year)), text.Int("month", int64(g.Month)))
		}
		return text.Msg(text.KeyTimeMonthGroup, text.Int("month", int64(g.Month)))
	}
}
