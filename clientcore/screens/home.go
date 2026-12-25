package screens

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

// BuildHome constructs the HomeViewModel using an optional ended-list data window (endedLimit).
// endedLimit == 0 defaults to lists.EndedPage (30); endedLimit < 0 returns all held ended items.
func BuildHome(st *State, endedLimit int) *corev1.HomeViewModel {
	if st == nil {
		st = NewState(nil)
	}
	dw := displayWorld(st)
	projRes, homeData := lists.BuildProjectsAndHome(&dw, st.RememberedScope, st.RememberedScopeToken, nil, st.Scope, st.ProjectSearch, st.HomeFilterQuery, st.Cal, lists.HomeShown{
		Ended: endedLimit,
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
	headline := buildHomeHeadlineView(homeData.Headline, sessionListErr)
	subtitle, subDetails, subConnecting := buildHomeStatusSubtitle(homeData.Headline, sessionListErr)
	// Where nothing was read, the empty page leaves the reason to the banner beside it in a wide window.
	listFailed := homeData.Empty != nil && homeData.Empty.Kind == lists.HomeEmptyListFailed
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
	// One banner says why the lists could not be read and reads them all again, the projects among them.
	if !text.IsEmpty(sessionListErr) {
		b := bannerView(bannerListError, false, true, false, sessionListErr, text.Msg(text.KeyCommonRetry), corev1.BannerAction_BANNER_ACTION_RETRY_LOAD)
		b.ShowInSidebar, b.ShowInEmpty = true, !listFailed
		banners = append(banners, b)
	}
	banners = append(banners, unreadContentBanners(dw.Machines)...)
	if st.World.PrefsSyncing {
		b := bannerView(bannerPrefsSyncing, false, false, true, text.Msg(text.KeyProjectsSyncing), nil, corev1.BannerAction_BANNER_ACTION_UNSPECIFIED)
		b.ShowInSidebar, b.ShowInEmpty = true, true
		banners = append(banners, b)
	} else if (st.World.PrefsLoadFailed || st.PrefsBroken) && st.World.Prefs == nil && text.IsEmpty(sessionListErr) {
		b := bannerView(bannerPrefsLoadFailed, false, true, false, text.Msg(text.KeyProjectsLoadFailed), text.Msg(text.KeyCommonRetry), corev1.BannerAction_BANNER_ACTION_RETRY_LOAD)
		b.ShowInEmpty = true
		banners = append(banners, b)
	}
	effectiveEnded := endedLimit
	if effectiveEnded == 0 {
		effectiveEnded = lists.EndedPage
	}
	emptyView := buildHomeEmptyView(homeData.Empty, headline, canStart, st)
	unreachable := listFailed || homeData.Empty != nil && homeData.Empty.Kind == lists.HomeEmptyUnlinked
	if text.IsEmpty(subtitle) && emptyView.GetKind() == corev1.HomeEmptyKind_HOME_EMPTY_KIND_LOADING {
		subtitle = emptyView.GetMessage()
	}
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

	filtering := st.HomeFilterQuery != ""
	var curGroup *corev1.EndedGroupView
	var endedShown int
	for _, row := range homeData.Items {
		switch row.Kind {
		case lists.HomeRowAttention:
			menus := buildListSessionMenuItems(st, row.Item)
			if row.Item.Tone == lists.ToneWait {
				vm.Attention = append(vm.Attention, buildAttentionRowView(row.Item, homeData.Meta, st.Cal, st.HomeSelectedSessionID == row.Item.ID, menus))
			} else {
				// Out of reach, there is nothing to answer: it stands with the other open sessions.
				vm.Running = append(vm.Running, buildSessionRow(row.Item, homeData.Meta, st.Cal, st.HomeSelectedSessionID == row.Item.ID, menus))
			}
			if tile := buildHomeTileView(row.Item, st.HomeSelectedSessionID == row.Item.ID, menus); tile != nil {
				vm.Tiles = append(vm.Tiles, tile)
			}
		case lists.HomeRowRunning:
			menus := buildListSessionMenuItems(st, row.Item)
			vm.Running = append(vm.Running, buildSessionRow(row.Item, homeData.Meta, st.Cal, st.HomeSelectedSessionID == row.Item.ID, menus))
			if tile := buildHomeTileView(row.Item, st.HomeSelectedSessionID == row.Item.ID, menus); tile != nil {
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
				curGroup.Items = append(curGroup.Items, buildEndedRow(row.Item, st.Cal, st.HomeSelectedSessionID == row.Item.ID))
				endedShown++
			}
		case lists.HomeRowTail:
			if row.Tail != nil && !unreachable {
				var summary *corev1.Text
				if filtering && homeData.WantAll && homeData.MatchedSize > 0 && row.Tail.Kind != lists.TailFilterMatches {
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
	if n := len(vm.Attention); n > 0 {
		vm.WaitingSectionTitle = text.Msg(text.KeyHomeStatusWaiting, text.Int("count", int64(n)))
	}
	// Until the list is read, that no session is open says nothing.
	unread := unreachable || emptyView.GetKind() == corev1.HomeEmptyKind_HOME_EMPTY_KIND_LOADING
	vm.NewTaskPrimary = canStart && homeData.UnfilteredOpenTotal == 0 && !unread && !emptyView.GetCanAddDevice()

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

func buildHomeStatusSubtitle(h *lists.HomeHeadlineInfo, errText *corev1.Text) (sub *corev1.Text, details bool, connecting bool) {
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
		if h.Kept {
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
		if h.Kept {
			return text.Msg(text.KeyHomeSessionsUnavailablePrevious), false, false
		}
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

func buildHomeTileView(item *lists.SessionItem, selected bool, menuItems []*corev1.SessionMenuItemView) *corev1.HomeTileView {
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
		MenuItems:    menuItems,
	}
}

func buildHomeHeadlineView(h *lists.HomeHeadlineInfo, errText *corev1.Text) *corev1.HomeHeadlineView {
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
		if h.Kept {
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

// The message goes under the headline's title, so it does not say the same again.
func buildHomeEmptyView(e *lists.HomeEmptyInfo, headline *corev1.HomeHeadlineView, canStart bool, st *State) *corev1.HomeEmptyView {
	if e == nil {
		return &corev1.HomeEmptyView{Kind: corev1.HomeEmptyKind_HOME_EMPTY_KIND_NONE}
	}
	v := &corev1.HomeEmptyView{}
	switch e.Kind {
	case lists.HomeEmptyListFailed:
		return &corev1.HomeEmptyView{Kind: corev1.HomeEmptyKind_HOME_EMPTY_KIND_LIST_FAILED, SaidAlready: true}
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
			v.Message = text.Msg(text.KeyHomeNoMachinesSetup)
			v.CanAddDevice = true
		}
	case lists.HomeEmptyUnlinked:
		v.Message = headline.GetSub()
		if st.World.Connection == lists.ConnNoNetwork {
			v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_NO_NETWORK
		} else {
			v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_LIST_FAILED
			v.CanRetry = true
		}
	case lists.HomeEmptyNoneOnline:
		v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_NO_ONLINE
		v.Message = text.Msg(text.KeyHomeNoOnlineComputer, text.Str("command", "remote-agent daemon"))
	case lists.HomeEmptyReady:
		v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_READY_TO_START
		v.Message = text.Msg(text.KeyHomeStartFirst)
	case lists.HomeEmptyScope:
		v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_SCOPED_PROJECT
		// Without a connection the title says so, and nothing here helps.
		if canStart {
			v.Message = text.Msg(text.KeyHomeEmptyProjectStart)
		} else if !headline.GetUnlinked() {
			v.Message = text.Msg(text.KeyHomeNoOnlineComputer, text.Str("command", "remote-agent daemon"))
		}
	default:
		v.Kind = corev1.HomeEmptyKind_HOME_EMPTY_KIND_NONE
	}
	v.SaidAlready = headline.GetUnlinked() && e.Kind != lists.HomeEmptyLoading
	switch title := headline.GetTitle(); {
	case v.SaidAlready:
	case !text.IsEmpty(title) && (text.IsEmpty(v.Message) || e.Kind == lists.HomeEmptyReady || !canStart && e.Kind != lists.HomeEmptyLoading):
		v.SidebarNote = title
	default:
		v.SidebarNote = v.Message
	}
	return v
}

func buildAttentionRowView(item *lists.SessionItem, meta lists.RowMeta, cal lists.Calendar, selected bool, menuItems []*corev1.SessionMenuItemView) *corev1.AttentionRowView {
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
			tool := lists.ApprovalTool(p.ApprovalToolName)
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
		MenuItems:    menuItems,
		Status:       mapStatus(item.ShownStatus),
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
		month := text.Str("month", monthCodes[min(max(int(g.Month), 1), len(monthCodes))-1])
		if g.Year != 0 && (cal.NowYear == 0 || g.Year != cal.NowYear) {
			return text.Msg(text.KeyTimeYearMonthGroup, text.Int("year", int64(g.Year)), month)
		}
		return text.Msg(text.KeyTimeMonthGroup, month)
	}
}
