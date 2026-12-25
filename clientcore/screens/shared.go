package screens

import (
	"strconv"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/machine"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

var weekdayCodes = [7]string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

var monthCodes = [12]string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}

func reasonArg(name string, txt *corev1.Text, raw string) *corev1.TextArg {
	if !text.IsEmpty(txt) {
		return text.ArgText(name, txt)
	}
	return text.Str(name, raw)
}

func hasReason(txt *corev1.Text, raw string) bool {
	return !text.IsEmpty(txt) || raw != ""
}

// shownMachine is a computer as a page may speak of it while this client's own
// connection is still coming up. When the app has just returned (DisplayGrace)
// the computer stays as it was. On a cold start nothing has been heard of it
// yet: the page is laid out as for a computer that is there, so that nothing
// moves once it turns out to be, and connecting tells it to claim neither that
// the computer is online nor that it is not.
func shownMachine(st *State, m *lists.Machine) (shown *lists.Machine, connecting bool) {
	if m == nil || m.Archived || st.Removed || lists.MachineReachable(m) {
		return m, false
	}
	connecting = !st.DisplayGrace && (st.ReachabilityUnknown || m.ReachabilityUnknown)
	if !connecting && !(st.DisplayGrace && m.Online) {
		return m, false
	}
	mc, reachable, unlinked := *m, true, false
	mc.Reachable, mc.Unlinked = &reachable, &unlinked
	return &mc, connecting
}

// linkSettling reports that m is out of reach only because this client's own
// connection is still coming up, so that nothing is said about it yet.
func linkSettling(st *State, m *lists.Machine) bool {
	shown, _ := shownMachine(st, m)
	return !lists.MachineReachable(m) && lists.MachineReachable(shown)
}

// waitingForMachineList reports whether the machine directory has not yet listed
// while the server can still be expected to deliver it.
func waitingForMachineList(st *State) bool {
	return !st.World.MachinesListed && len(st.World.Machines) == 0 &&
		!(st.World.Unlinked != nil && *st.World.Unlinked) && !listsOutOfReach(st)
}

// neverReadMachines reports that the server's lists are out of reach and that this client holds no list of machines
// from before, so that a machine is not there says nothing.
func neverReadMachines(st *State) bool {
	return !st.World.MachinesListed && len(st.World.Machines) == 0 && listsOutOfReach(st) && !st.Removed
}

// listsOutOfReach reports that this client is cut off from the server, or that it is connected and the lists it has not
// read since the app started could not be.
func listsOutOfReach(st *State) bool {
	w := &st.World
	return lists.CutOff(w) || w.Connection == lists.ConnConnected && !w.MachinesListed && w.SessionListError != ""
}

// noMachineText stands where a machine, or any at all, is looked for in vain; absent is the key of what to say when
// it is known that there is none.
func noMachineText(st *State, reading bool, absent string) *corev1.Text {
	switch {
	case reading:
		return text.Msg(text.KeyCommonLoading)
	case neverReadMachines(st):
		return outOfReachText(st)
	}
	return text.Msg(absent)
}

// outOfReachText says why listsOutOfReach.
func outOfReachText(st *State) *corev1.Text {
	switch st.World.Connection {
	case lists.ConnNoNetwork:
		return text.Msg(text.KeyConnectionNoNetwork)
	case lists.ConnConnected:
		return firstText(ReasonText(st.SessionListError), text.Msg(text.KeyHomeSessionsUnavailable))
	}
	return text.Msg(text.KeyConnectionNoServer)
}

func waitingForDeviceList(st *State, sv *world.SyncState) bool {
	return !sv.DevicesListed && !sv.DevicesLoadFailed &&
		!sv.Unlinked && !sv.Removed && !st.Removed &&
		!(st.World.Unlinked != nil && *st.World.Unlinked) && !lists.CutOff(&st.World)
}

// authorityName names the device that manages the account. Where only its ID is
// known, it has no name until the devices have been listed.
func authorityName(st *State, sv *world.SyncState) string {
	name := machine.AuthorityName(sv, st.World.Machines)
	if name == machine.ShortID(sv.AuthorityDeviceID) && waitingForDeviceList(st, sv) {
		return ""
	}
	return name
}

func mapTone(t lists.SessionTone) corev1.SessionTone {
	switch t {
	case lists.ToneWait:
		return corev1.SessionTone_SESSION_TONE_WARN
	case lists.ToneRun:
		return corev1.SessionTone_SESSION_TONE_LIVE
	default:
		return corev1.SessionTone_SESSION_TONE_NEUTRAL
	}
}

func mapStatus(s lists.SessionDisplayStatus) corev1.SessionDisplayStatus {
	switch s {
	case lists.StatusStarting:
		return corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_STARTING
	case lists.StatusRunning:
		return corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_RUNNING
	case lists.StatusIdle:
		return corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_IDLE
	case lists.StatusApproval:
		return corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_APPROVAL
	case lists.StatusQuestion:
		return corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_QUESTION
	case lists.StatusPlan:
		return corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_PLAN
	case lists.StatusPopup:
		return corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_POPUP
	case lists.StatusOffline:
		return corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_OFFLINE
	case lists.StatusEnded:
		return corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_ENDED
	case lists.StatusUnlinked:
		return corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_UNLINKED
	default:
		return corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_UNSPECIFIED
	}
}

func statusText(st lists.SessionDisplayStatus) *corev1.Text {
	switch st {
	case lists.StatusStarting:
		return text.Msg(text.KeyListStateStarting)
	case lists.StatusRunning:
		return text.Msg(text.KeyListStateRunning)
	case lists.StatusIdle:
		return text.Msg(text.KeyListStateIdle)
	case lists.StatusApproval:
		return text.Msg(text.KeyListStateApproval)
	case lists.StatusQuestion:
		return text.Msg(text.KeyListStateQuestion)
	case lists.StatusPlan:
		return text.Msg(text.KeyListStatePlan)
	case lists.StatusPopup:
		return text.Msg(text.KeyListStatePopup)
	case lists.StatusOffline:
		return text.Msg(text.KeyListStateOffline)
	case lists.StatusEnded:
		return text.Msg(text.KeyListStateEnded)
	case lists.StatusUnlinked:
		return text.Msg(text.KeyListStateUnlinked)
	case lists.StatusLoading:
		return text.Msg(text.KeyCommonLoading)
	default:
		return nil
	}
}

func sessionTitleText(item *lists.SessionItem) *corev1.Text {
	if item == nil {
		return text.Msg(text.KeyListStateNewSession)
	}
	if item.HasCustomTitle && item.Title != "" {
		return text.Plain(item.Title)
	}
	if item.ProjectName != "" && item.CreatedMs > 0 {
		return text.JoinLiteral(" · ", text.Plain(item.ProjectName), text.Time(item.CreatedMs, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME))
	}
	if item.ProjectName != "" {
		return text.Plain(item.ProjectName)
	}
	if item.CreatedMs > 0 {
		return text.Time(item.CreatedMs, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME)
	}
	return text.Msg(text.KeyListStateNewSession)
}

func formatEndedTime(ms int64, g *lists.EndedGroup, cal lists.Calendar) *corev1.Text {
	if ms <= 0 {
		return nil
	}
	if g == nil {
		eg := lists.EndedGroupFor(ms, cal)
		g = &eg
	}
	const (
		paramDay   = "day"
		paramClock = "clock"
	)
	switch g.Kind {
	case lists.GroupToday:
		return text.Msg(text.KeyTimeDayClock, text.ArgText(paramDay, text.Msg(text.KeyTimeToday)), text.ArgTimestamp(paramClock, ms, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME))
	case lists.GroupYesterday:
		return text.Msg(text.KeyTimeDayClock, text.ArgText(paramDay, text.Msg(text.KeyTimeYesterday)), text.ArgTimestamp(paramClock, ms, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME))
	case lists.GroupWeek:
		return text.Msg(text.KeyTimeDayClock, text.ArgTimestamp(paramDay, ms, corev1.TimestampStyle_TIMESTAMP_STYLE_WEEKDAY), text.ArgTimestamp(paramClock, ms, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME))
	default:
		year, _, ok := lists.MonthFor(ms, cal)
		if ok && (cal.NowYear == 0 || year == cal.NowYear) {
			return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_MONTH_DAY_TIME)
		}
		return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE)
	}
}

func formatRelativeTime(ms int64, cal lists.Calendar) *corev1.Text {
	if ms <= 0 || cal.NowMs <= 0 {
		return nil
	}
	diff := cal.NowMs - ms
	if diff < 60_000 {
		return text.Msg(text.KeyTimeJustNow)
	}
	mins := diff / 60_000
	if mins < 60 {
		return text.Msg(text.KeyTimeMinutesAgo, text.Int("count", mins))
	}
	if cal.TodayStartMs > 0 && ms >= cal.TodayStartMs {
		return text.Msg(text.KeyTimeHoursAgo, text.Int("count", mins/60))
	}
	if cal.YesterdayStartMs > 0 && ms >= cal.YesterdayStartMs {
		return text.Msg(text.KeyTimeYesterday)
	}
	if cal.WeekStartMs > 0 && ms >= cal.WeekStartMs {
		return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_WEEKDAY)
	}
	year, _, ok := lists.MonthFor(ms, cal)
	if ok && (cal.NowYear == 0 || year == cal.NowYear) {
		return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_MONTH_DAY)
	}
	return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE)
}

func buildConnectionStatus(st *State) *corev1.ConnectionStatusView {
	view := &corev1.ConnectionStatusView{
		LivePushConnected: st.LivePushConnected,
		DisconnectedAtMs:  st.DisconnectedAtMs,
	}
	connReasonTxt := ReasonText(st.ConnectionReason)
	switch st.World.Connection {
	case lists.ConnConnected:
		view.State = corev1.ConnState_CONN_STATE_CONNECTED
		view.BadgeText = text.Msg(text.KeyConnectionConnected)
		if !st.LivePushConnected {
			if !text.IsEmpty(connReasonTxt) {
				view.DetailText = text.Msg(text.KeyConnectionLivePushIsNotConnectedSessionChangesMayBe, text.ArgText("value", connReasonTxt))
			} else {
				view.DetailText = text.Msg(text.KeyConnectionLivePushIsNotConnected)
			}
		}
	case lists.ConnReconnecting:
		view.State = corev1.ConnState_CONN_STATE_RECONNECTING
		view.BadgeText = text.Msg(text.KeyConnectionReconnectingConnCheck)
		if !st.DisplayGrace {
			view.SidebarBadgeText = text.Msg(text.KeyConnectionReconnectingConnCheck)
		}
		view.DetailText = text.Msg(text.KeyConnectionReconnecting)
	case lists.ConnOffline:
		view.State = corev1.ConnState_CONN_STATE_OFFLINE
		view.BadgeText = text.Msg(text.KeyConnectionUnreachable)
		view.SidebarBadgeText = text.Msg(text.KeyConnectionNoServer)
		if !text.IsEmpty(connReasonTxt) {
			view.DetailText = text.Msg(text.KeyConnectionServerDetails, text.ArgText("reason", connReasonTxt))
		} else {
			view.DetailText = text.Msg(text.KeyConnectionNoResponse)
		}
	case lists.ConnNoNetwork:
		view.State = corev1.ConnState_CONN_STATE_NO_NETWORK
		view.BadgeText = text.Msg(text.KeyConnectionUnavailable)
		view.SidebarBadgeText = text.Msg(text.KeyConnectionNoNetwork)
		view.DetailText = text.Msg(text.KeyConnectionThisDeviceHasNoNetworkItWillReconnectWhen)
	default:
		view.State = corev1.ConnState_CONN_STATE_CONNECTING
		view.BadgeText = text.Msg(text.KeyConnectionConnectingConnCheck)
		if !st.DisplayGrace {
			view.SidebarBadgeText = text.Msg(text.KeyConnectionConnectingConnCheck)
		}
		view.DetailText = text.Msg(text.KeyConnectionConnecting)
	}
	return view
}

func formatSessionPreview(plain string, kind v1.SessionPreviewKind) *corev1.Text {
	if plain == "" {
		return nil
	}
	switch kind {
	case v1.SessionPreviewKind_SESSION_PREVIEW_KIND_TOOL_RUNNING:
		return text.Msg(text.KeyListStateToolRunning, text.Str("title", plain))
	case v1.SessionPreviewKind_SESSION_PREVIEW_KIND_TOOL_DONE:
		return text.Msg(text.KeyListStateToolDone, text.Str("title", plain))
	default:
		return text.Plain(plain)
	}
}

func buildSessionRow(item *lists.SessionItem, meta lists.RowMeta, cal lists.Calendar, selected bool, menuItems []*corev1.SessionMenuItemView) *corev1.SessionRowView {
	title := sessionTitleText(item)
	stText := statusText(item.ShownStatus)
	var timeText *corev1.Text
	if item.NeedsAttention && item.CreatedMs > 0 {
		timeText = formatRelativeTime(item.CreatedMs, cal)
	} else if item.CreatedMs > 0 && item.CreatedMs >= cal.TodayStartMs {
		timeText = text.Time(item.CreatedMs, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME)
	} else if item.CreatedMs > 0 {
		// A time without a day would read as today's.
		timeText = formatRelativeTime(item.CreatedMs, cal)
	} else if item.UpdatedMs > 0 {
		timeText = formatRelativeTime(item.UpdatedMs, cal)
	}

	var preview *corev1.Text
	switch item.ShownStatus {
	case lists.StatusPopup:
		preview = text.Msg(text.KeyListStatePopup)
	case lists.StatusApproval:
		if item.Session != nil && item.Session.Pending.HasApproval {
			if item.Session.Pending.ApprovalCommand != "" {
				preview = text.Msg(text.KeyListStateRequestCommand, text.Str("command", lists.ApprovalDisplay(item.Session.Pending.ApprovalCommand)))
			} else if item.Session.Pending.ApprovalToolName != "" {
				preview = text.Msg(text.KeyListStateRequestPermission, text.Str("tool", lists.ApprovalTool(item.Session.Pending.ApprovalToolName)))
			}
		}
	}
	if text.IsEmpty(preview) {
		if item.PlainPreview != "" {
			preview = formatSessionPreview(item.PlainPreview, item.PreviewKind)
		} else {
			preview = text.Msg(text.KeyListStateNoMessage)
		}
	}

	var metaParts []*corev1.Text
	if item.Forked {
		metaParts = append(metaParts, text.Msg(text.KeyHomeForked))
	}
	if meta.ShowProject && item.ProjectName != "" {
		metaParts = append(metaParts, text.Plain(item.ProjectName))
	}
	if meta.ShowMachine && item.MachineName != "" {
		metaParts = append(metaParts, text.Plain(item.MachineName))
	}
	if item.Session != nil && item.Session.ScheduleName != "" {
		metaParts = append(metaParts, text.Msg(text.KeyHomeScheduledFrequency, text.Str("frequency", item.Session.ScheduleName)))
	}
	metaLine := text.JoinLiteral(" · ", metaParts...)

	showProj := (meta.ShowProject || item.OutsideScope) && item.ProjectName != ""
	var secondLine *corev1.Text
	switch item.ShownStatus {
	case lists.StatusRunning:
		if item.PlainPreview != "" {
			secondLine = text.Plain(item.PlainPreview)
		} else {
			secondLine = stText
		}
	case lists.StatusStarting:
		if item.PlainPreview != "" {
			secondLine = text.Plain(item.PlainPreview)
		} else {
			secondLine = text.Msg(text.KeyListStateStartingShort)
		}
	case lists.StatusPopup:
		secondLine = preview
	case lists.StatusIdle:
		if showProj {
			secondLine = text.JoinLiteral(" · ", stText, text.Plain(item.ProjectName))
		} else {
			secondLine = stText
		}
	case lists.StatusOffline, lists.StatusUnlinked:
		disc := text.Msg(text.KeyListStateUnlinked)
		if showProj {
			secondLine = text.JoinLiteral(" · ", disc, text.Plain(item.ProjectName))
		} else {
			secondLine = disc
		}
	default:
		secondLine = text.JoinLiteral(" · ", stText, preview)
	}

	return &corev1.SessionRowView{
		SessionId:      item.ID,
		MachineId:      item.MachineID,
		Title:          title,
		Time:           timeText,
		Status:         mapStatus(item.ShownStatus),
		Tone:           mapTone(item.Tone),
		StatusText:     stText,
		Preview:        preview,
		SecondLine:     secondLine,
		Agent:          item.Agent,
		MultipleAgents: meta.ShowAgent,
		MetaLine:       metaLine,
		Selected:       selected,
		PendingAction:  item.NeedsAttention,
		MenuItems:      menuItems,
	}
}

func formatEndedGroupTime(ms int64, g *lists.EndedGroup, cal lists.Calendar) *corev1.Text {
	if ms <= 0 {
		return nil
	}
	if g == nil {
		eg := lists.EndedGroupFor(ms, cal)
		g = &eg
	}
	switch g.Kind {
	case lists.GroupToday, lists.GroupYesterday, lists.GroupWeek:
		return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME)
	default:
		year, _, ok := lists.MonthFor(ms, cal)
		if ok && (cal.NowYear == 0 || year == cal.NowYear) {
			return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_MONTH_DAY)
		}
		return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE)
	}
}

func buildEndedRow(item *lists.SessionItem, cal lists.Calendar, selected bool) *corev1.EndedRowView {
	return &corev1.EndedRowView{
		SessionId: item.ID,
		MachineId: item.MachineID,
		Title:     sessionTitleText(item),
		Right:     formatEndedGroupTime(item.EndedMs, item.EndedGroup, cal),
		Selected:  selected,
	}
}

func endedAutoLoadToken(effectiveEnded, endedShown int, st *State) string {
	var cursor string
	if st != nil && st.World.SessionsNext != nil {
		cursor = strconv.FormatInt(st.World.SessionsNext.EndedMs, 10) + ":" + st.World.SessionsNext.SessionID
	}
	sessCount := 0
	if st != nil {
		sessCount = len(st.World.Sessions)
	}
	return strconv.Itoa(effectiveEnded) + ":" + strconv.Itoa(endedShown) + ":" + strconv.Itoa(sessCount) + ":" + cursor
}

func buildTailRow(tail *lists.HomeTailInfo, errText *corev1.Text, canLoadMore bool, autoLoadToken string, summaryText *corev1.Text) *corev1.TailRowView {
	if tail == nil {
		return nil
	}
	row := &corev1.TailRowView{
		Retry:         tail.Retry,
		CanLoadMore:   canLoadMore,
		AutoLoadToken: autoLoadToken,
		SummaryText:   summaryText,
	}
	switch tail.Kind {
	case lists.TailEarlierOffline:
		row.Kind = corev1.TailKind_TAIL_KIND_OFFLINE
		row.Text = text.Msg(text.KeyHomeEarlierOffline)
	case lists.TailEarlierFailed:
		row.Kind = corev1.TailKind_TAIL_KIND_FAILED
		row.Text = text.Msg(text.KeyHomeEarlierFailedRetry, reasonArg("reason", errText, tail.RawError))
	case lists.TailLoadingEarlier:
		row.Kind = corev1.TailKind_TAIL_KIND_LOADING
		row.Text = text.Msg(text.KeyHomeLoadingEarlier)
	case lists.TailFilterNoMatches:
		row.Kind = corev1.TailKind_TAIL_KIND_MORE_ENDED
		row.Text = text.Msg(text.KeyHomeNoMatches, text.Str("query", tail.Query))
	case lists.TailFilterMatches:
		row.Kind = corev1.TailKind_TAIL_KIND_MORE_ENDED
		row.Text = text.Msg(text.KeyHomeMatches, text.Int("count", int64(tail.Count)), text.Str("query", tail.Query))
	case lists.TailTotalLoadEarlier:
		row.Kind = corev1.TailKind_TAIL_KIND_MORE_ON_SERVER
		row.Text = text.Msg(text.KeyHomeTotalLoadEarlier, text.Int("count", int64(tail.Count)))
	case lists.TailTotal:
		row.Kind = corev1.TailKind_TAIL_KIND_MORE_ENDED
		row.Text = text.Msg(text.KeyHomeTotal, text.Int("count", int64(tail.Count)))
	}
	return row
}

func projectSubtitleText(p *lists.ProjectSummary, cal lists.Calendar, includeActivity bool) *corev1.Text {
	if p == nil {
		return nil
	}
	var parts []*corev1.Text
	if includeActivity {
		switch {
		case p.WaitingCount > 0 && p.LiveCount > 0:
			parts = append(parts, text.Msg(text.KeyProjectsPendingAndLive, text.Int("count", int64(p.WaitingCount)), text.Int("live", int64(p.LiveCount))))
		case p.WaitingCount > 0:
			parts = append(parts, text.Msg(text.KeyProjectsPendingCount, text.Int("count", int64(p.WaitingCount))))
		case p.LiveCount > 0:
			parts = append(parts, text.Msg(text.KeyProjectsLiveCount, text.Int("count", int64(p.LiveCount))))
		}
	}
	if p.AllOffline {
		parts = append(parts, text.Msg(text.KeyProjectsComputerOffline))
	} else if len(parts) == 0 && p.UpdatedMs > 0 {
		// A project with work going on is obviously in use; the time only says something once it is quiet.
		rel := formatRelativeTime(p.UpdatedMs, cal)
		if !text.IsEmpty(rel) {
			parts = append(parts, text.Msg(text.KeyTimeUsedTime, text.ArgText("time", rel)))
		}
	}
	return text.JoinLiteral(" · ", parts...)
}

const (
	bannerClockSkew, bannerRecovery, bannerListError, bannerPrefsSyncing = "clock_skew", "recovery", "list_error", "prefs_syncing"
	bannerLease                                                          = "lease"
	bannerPrefsLoadFailed, bannerBlocked, bannerSaveError, bannerChanged = "prefs_load_failed", "blocked", "save_error", "changed_elsewhere"
)

func isAccountManager(st *State, syncView *world.SyncState) bool {
	return (syncView != nil && syncView.IsManager) || (st != nil && st.World.IsManager)
}

func recoveryBannerNotice(isManager, pending, stale bool, readyMs int64) *corev1.Text {
	if pending {
		return buildRecoveryBannerText(isManager, readyMs)
	}
	if isManager && stale {
		return text.Msg(text.KeySecuritySecurityStateMayBeOutOfDateConnectAnd)
	}
	return nil
}

// leaseWarnMs is how long before remote control ends the home screen says so.
// The managing client renews whenever it is opened, so a lease this close to
// its end means that client has not been opened for about two days.
const leaseWarnMs = 24 * 60 * 60 * 1000

// leaseBannerNotice tells the other clients that remote control is about to
// end, or has ended, and which client renews it. The managing client renews by
// itself while it is open and gets no notice.
func leaseBannerNotice(st *State) *corev1.Text {
	left := st.LeaseEndMs - st.Cal.NowMs
	manager := ManagerNameText(st.State)
	if st.World.IsManager || st.Removed || st.LeaseEndMs <= 0 || st.Cal.NowMs <= 0 || left >= leaseWarnMs {
		return nil
	}
	name := text.ArgText("name", text.Msg(text.KeySecurityClient))
	if hasReason(manager, st.World.ManagerName) {
		name = reasonArg("name", manager, st.World.ManagerName)
	}
	if left <= 0 {
		return text.Msg(text.KeyHomeLeaseEnded, name)
	}
	return text.Msg(text.KeyHomeLeaseEnding, name, text.ArgText("time", text.Time(st.LeaseEndMs, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE_TIME)))
}

func bannerView(kind string, warn, errTone, syncing bool, msg, actionLabel *corev1.Text, action corev1.BannerAction) *corev1.BannerView {
	return &corev1.BannerView{
		Kind:        kind,
		WarnTone:    warn,
		ErrorTone:   errTone,
		Syncing:     syncing,
		Text:        msg,
		ActionLabel: actionLabel,
		Action:      action,
	}
}

func buildProjectRow(p *lists.ProjectSummary, st *State) *corev1.ProjectRowView {
	nameText := text.Plain(p.Name)
	if p.Name == "" {
		nameText = text.Msg(text.KeyProjectsUnknown)
	}
	sub := projectSubtitleText(p, st.Cal, true)
	var saveErr *corev1.Text
	if errTxt := ReasonText(st.PrefsSaveErrorByPath[p.Key]); !text.IsEmpty(errTxt) {
		saveErr = text.Msg(text.KeyCommonSaveFailed, text.ArgText("reason", errTxt))
	}
	syncing := st.PrefsPendingPath[p.Key]
	canRetry := false
	if !syncing && !text.IsEmpty(saveErr) && st.World.Connection == lists.ConnConnected && !st.World.AccountControlLost && !st.World.AccountClockSkewed {
		for _, op := range st.PrefsFailedOps {
			canRetry = canRetry || op.Path == p.Key
		}
	}
	return &corev1.ProjectRowView{
		Key:          p.Key,
		Name:         nameText,
		ShortPath:    p.ShortPath,
		Subtitle:     sub,
		WaitingCount: p.WaitingCount,
		LiveCount:    p.LiveCount,
		AllOffline:   p.AllOffline,
		Pinned:       p.Pinned,
		Hidden:       p.Hidden,
		Syncing:      syncing,
		SaveError:    saveErr,
		CanRetrySave: canRetry,
	}
}

func buildProjectListing(res *lists.ProjectsViewResult, st *State, canSearch bool) *corev1.ProjectListingView {
	pinned := make([]*corev1.ProjectRowView, 0, len(res.FilteredPin))
	for _, p := range res.FilteredPin {
		pinned = append(pinned, buildProjectRow(p, st))
	}
	others := make([]*corev1.ProjectRowView, 0, len(res.FilteredOther))
	for _, p := range res.FilteredOther {
		others = append(others, buildProjectRow(p, st))
	}
	searching := st.ProjectSearch != ""
	var emptyMatch *corev1.Text
	if searching && len(pinned) == 0 && len(others) == 0 {
		emptyMatch = text.Msg(text.KeyProjectsSearchEmpty, text.Str("query", st.ProjectSearch))
	}
	return &corev1.ProjectListingView{
		Pinned:       pinned,
		Others:       others,
		Titled:       len(pinned) > 0 && len(others) > 0,
		CanSearch:    canSearch && (len(res.Listed) > lists.FilterOver || searching),
		Searching:    searching,
		SearchQuery:  st.ProjectSearch,
		EmptyMatch:   emptyMatch,
		WaitingTotal: res.WaitingTotal,
		Loading:      !st.World.PrefsLoaded && len(res.Listed) == 0 && !st.World.PrefsLoadFailed,
	}
}
