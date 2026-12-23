package screens

import (
	"cmp"
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

// BuildProject constructs the ProjectViewModel for project detail (with endedLimit window) or management.
// Optional trailing args are machineID (index 0) and pickerKey (index 1).
func BuildProject(st *State, projectKey string, manage bool, endedLimit int, extra ...string) *corev1.ProjectViewModel {
	if st == nil {
		st = NewState(nil)
	}
	var filterMachineID, pickerKey string
	if len(extra) > 0 {
		filterMachineID = extra[0]
	}
	if len(extra) > 1 {
		pickerKey = extra[1]
	}
	if manage || projectKey == "" || filterMachineID != "" {
		return &corev1.ProjectViewModel{
			Kind:   corev1.ProjectViewKind_PROJECT_VIEW_KIND_MANAGE,
			Manage: buildManageProjectsView(st, filterMachineID, pickerKey),
		}
	}
	return &corev1.ProjectViewModel{
		Kind:   corev1.ProjectViewKind_PROJECT_VIEW_KIND_DETAIL,
		Detail: buildProjectDetailView(st, projectKey, endedLimit),
	}
}

func buildProjectDetailView(st *State, key string, endedLimit int) *corev1.ProjectDetailView {
	page := lists.BuildProjectPage(&st.World, key, endedLimit, st.Cal)

	name := lists.ProjectName(key)
	var nameText *corev1.Text
	if name != "" {
		nameText = text.Plain(name)
	} else {
		nameText = text.Msg(text.KeyProjectsUnknown)
	}

	var subParts []*corev1.Text
	if page.ShortPath != "" {
		subParts = append(subParts, text.Plain(page.ShortPath))
	}
	if len(page.MachineNames) > 0 {
		nameTexts := make([]*corev1.Text, 0, len(page.MachineNames))
		for _, mn := range page.MachineNames {
			nameTexts = append(nameTexts, text.Plain(mn))
		}
		subParts = append(subParts, text.Join(text.KeyCommonListSeparator, nameTexts...))
	}
	subtitle := text.JoinLiteral(" · ", subParts...)

	activeRows := make([]*corev1.SessionRowView, 0, len(page.Active))
	for _, item := range page.Active {
		activeRows = append(activeRows, buildSessionRow(item, page.Meta, st.Cal, st.HomeSelectedSessionID == item.ID, buildListSessionMenuItems(st, item)))
	}

	endedRows := make([]*corev1.EndedRowView, 0, len(page.Ended))
	for _, item := range page.Ended {
		endedRows = append(endedRows, buildEndedRow(item, false, st.Cal, st.HomeSelectedSessionID == item.ID))
	}

	effectiveEnded := endedLimit
	if effectiveEnded == 0 {
		effectiveEnded = lists.EndedPage
	}
	canMore := page.HasMoreEnded || page.WantPage
	autoTok := ""
	if canMore && !st.World.LoadingMoreSessions && st.World.SessionListError == "" &&
		(len(page.Ended) < int(page.EndedTotal) && (st.World.Connection == lists.ConnConnected || !page.WantPage)) {
		autoTok = endedAutoLoadToken(effectiveEnded, len(page.Ended), st)
	}
	var tail *corev1.TailRowView
	if page.Tail != nil {
		tail = buildTailRow(page.Tail, ReasonText(st.SessionListError), canMore, autoTok, nil)
	} else if page.EndedTotal > int32(len(page.Ended)) {
		tail = &corev1.TailRowView{
			Kind:          corev1.TailKind_TAIL_KIND_MORE_ENDED,
			Text:          text.Msg(text.KeyHomeTotal, text.Int("count", int64(page.EndedTotal))),
			CanLoadMore:   canMore,
			AutoLoadToken: autoTok,
		}
	}

	var emptyNote *corev1.Text
	if len(page.Active) == 0 && page.EndedTotal == 0 {
		emptyNote = text.Msg(text.KeyProjectsNoSessions)
	}

	pendingPath := st.PrefsPendingPath[key]
	var noticeErr *corev1.Text
	if errTxt := ReasonText(st.PrefsSaveErrorByPath[key]); !text.IsEmpty(errTxt) {
		noticeErr = text.Msg(text.KeyCommonSaveFailed, text.ArgText("reason", errTxt))
	}
	noticeText := text.Msg(text.KeyProjectsRemoved)
	if page.IsHidden && pendingPath {
		noticeText = text.Msg(text.KeyProjectsAdding)
	}

	var saveStatus *corev1.Text
	if pendingPath && !page.IsHidden {
		saveStatus = text.Msg(text.KeyCommonSaving)
	} else if !text.IsEmpty(noticeErr) {
		saveStatus = noticeErr
	}

	var settingsErr *corev1.Text
	if errTxt := ReasonText(st.PrefsSettingsError[key]); !text.IsEmpty(errTxt) {
		settingsErr = text.Msg(text.KeyProjectsSettingsFailed, text.ArgText("reason", errTxt))
	} else if st.PrefsSavingSettings[key] {
		settingsErr = text.Msg(text.KeyProjectsSavingSettings)
	}

	canEdit := st.World.Connection == lists.ConnConnected && !st.World.AccountControlLost && !st.World.AccountClockSkewed

	return &corev1.ProjectDetailView{
		Key:          key,
		Name:         nameText,
		ShortPath:    page.ShortPath,
		Subtitle:     subtitle,
		MachineIds:   page.MachineIDs,
		MachineNames: page.MachineNames,
		AnyOnline:    page.AnyOnline,
		ActiveCount:  int32(len(page.Active)),
		EndedTotal:   page.EndedTotal,
		Active:       activeRows,
		Ended:        endedRows,
		Tail:         tail,
		EmptyNote:    emptyNote,
		IsHidden:     page.IsHidden,
		IsPinned:     page.IsPinned,
		HiddenNotice: &corev1.HiddenProjectNoticeView{
			Active:        page.IsHidden,
			Text:          noticeText,
			ActionEnabled: canEdit && !pendingPath,
			Busy:          pendingPath,
			Error:         noticeErr,
		},
		SavingSettings: st.PrefsSavingSettings[key],
		SettingsError:  settingsErr,
		CanStart:       page.AnyOnline,
		CanPin:         canEdit && !page.IsHidden && !pendingPath,
		CanRemove:      canEdit && !page.IsHidden && !pendingPath,
		SaveStatus:     saveStatus,
	}
}

func projectHasMachine(p *lists.ProjectSummary, machineID string) bool {
	return p != nil && slices.Contains(p.MachineIDs, machineID)
}

func filterProjectSummariesByMachine(in []*lists.ProjectSummary, machineID string) []*lists.ProjectSummary {
	out := make([]*lists.ProjectSummary, 0, len(in))
	for _, p := range in {
		if projectHasMachine(p, machineID) {
			out = append(out, p)
		}
	}
	return out
}

func filterProjectsByMachine(res *lists.ProjectsViewResult, machineID string) *lists.ProjectsViewResult {
	if res == nil || machineID == "" {
		return res
	}
	copyRes := *res
	copyRes.Listed = filterProjectSummariesByMachine(res.Listed, machineID)
	copyRes.FilteredPin = filterProjectSummariesByMachine(res.FilteredPin, machineID)
	copyRes.FilteredOther = filterProjectSummariesByMachine(res.FilteredOther, machineID)
	var waiting int32
	for _, p := range copyRes.Listed {
		waiting += p.WaitingCount
	}
	copyRes.WaitingTotal = waiting
	return &copyRes
}

func buildManageProjectsView(st *State, filterMachineID, pickerKey string) *corev1.ManageProjectsView {
	res := lists.BuildProjects(&st.World, st.ProjectSearch, st.RememberedScope, st.RememberedScopeToken, nil, st.Scope)
	res = filterProjectsByMachine(res, filterMachineID)
	canEdit := st.World.Connection == lists.ConnConnected && !st.World.AccountControlLost && !st.World.AccountClockSkewed
	var blocked *corev1.Text
	bannerKind := bannerBlocked
	warnTone := false
	switch {
	case st.World.AccountClockSkewed:
		blocked = text.Msg(text.KeyErrorsThisDeviceSClockIsBehindTheAccountStateRemote)
		bannerKind = bannerClockSkew
		warnTone = true
	case st.World.AccountControlLost:
		blocked = text.Msg(text.KeyErrorsRemoteControlExpiredSavingChangesSessionControlAndNew)
	case st.World.Connection != lists.ConnConnected:
		blocked = text.Msg(text.KeyProjectsConnectToEdit)
	}
	var banners []*corev1.BannerView
	if !canEdit && !text.IsEmpty(blocked) {
		banners = append(banners, bannerView(bannerKind, warnTone, false, false, blocked, nil, corev1.BannerAction_BANNER_ACTION_UNSPECIFIED))
	}
	if errTxt := ReasonText(st.PrefsGlobalError); !text.IsEmpty(errTxt) {
		var retry *corev1.Text
		actKind := corev1.BannerAction_BANNER_ACTION_UNSPECIFIED
		if canEdit && len(st.PrefsFailedOps) > 0 {
			retry = text.Msg(text.KeyCommonRetry)
			actKind = corev1.BannerAction_BANNER_ACTION_RETRY_SAVE
		}
		banners = append(banners, bannerView(bannerSaveError, false, true, false, text.Msg(text.KeyProjectsSaveFailedReason, text.ArgText("reason", errTxt)), retry, actKind))
	}
	if st.World.PrefsSyncing {
		banners = append(banners, bannerView(bannerPrefsSyncing, false, false, true, text.Msg(text.KeyProjectsSyncing), nil, corev1.BannerAction_BANNER_ACTION_UNSPECIFIED))
	}
	if st.World.PrefsLoadFailed {
		banners = append(banners, bannerView(bannerPrefsLoadFailed, false, true, false, text.Msg(text.KeyProjectsLoadFailed), text.Msg(text.KeyCommonRetry), corev1.BannerAction_BANNER_ACTION_RETRY_LOAD))
	}
	if st.ProjectChangedElsewhere {
		b := bannerView(bannerChanged, false, false, false, text.Msg(text.KeyProjectsChangedElsewhere), text.Msg(text.KeyCommonGotIt), corev1.BannerAction_BANNER_ACTION_DISMISS)
		b.Dismissible = true
		banners = append(banners, b)
	}
	var filterMachineName string
	if filterMachineID != "" {
		filterMachineName = lists.MachineName(findMachineByID(st, filterMachineID), filterMachineID)
	}
	return &corev1.ManageProjectsView{
		Listing:           buildProjectListing(res, st, true),
		CanEdit:           canEdit,
		BlockedReason:     blocked,
		DirPicker:         buildDirPickerView(st, pickerKey),
		ProjectCount:      int32(len(res.Listed)),
		FilterMachineId:   filterMachineID,
		FilterMachineName: filterMachineName,
		Banners:           banners,
	}
}

func buildDirPickerView(st *State, pickerKey string) *corev1.DirPickerView {
	dp := st.DirPickerFor(pickerKey)
	var sorted []*lists.Machine
	for _, m := range st.World.Machines {
		if m != nil {
			sorted = append(sorted, m)
		}
	}
	slices.SortFunc(sorted, func(a, b *lists.Machine) int {
		oa, ob := lists.MachineReachable(a), lists.MachineReachable(b)
		if oa != ob {
			if oa {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})

	machines := make([]*corev1.DirPickerMachineView, 0, len(sorted))
	for _, m := range sorted {
		online := lists.MachineReachable(m)
		var stText *corev1.Text
		if online {
			stText = text.Msg(text.KeyCommonOnline)
		} else {
			stText = text.Msg(text.KeyCommonOffline)
		}
		var home string
		if m.Meta != nil {
			home = m.Meta.Home
		}
		machines = append(machines, &corev1.DirPickerMachineView{
			MachineId:  m.ID,
			Name:       lists.MachineName(m, m.ID),
			Online:     online,
			StatusText: stText,
			Home:       home,
		})
	}

	rawCrumbs := lists.PathCrumbs(dp.CurrentPath)
	crumbs := make([]*corev1.DirCrumbView, 0, len(rawCrumbs))
	for _, seg := range rawCrumbs {
		crumbs = append(crumbs, &corev1.DirCrumbView{
			Label: text.Plain(seg),
			Path:  seg,
		})
	}

	var errText *corev1.Text
	if hasReason(dp.ErrorText, dp.Error) {
		errText = text.Msg(text.KeyProjectsDirectoryFailed, reasonArg("reason", dp.ErrorText, dp.Error))
	}

	canConfirm := dp.Open && dp.CurrentPath != "" && !dp.Loading && errText == nil
	dirName := lists.ProjectName(dp.CurrentPath)
	if dirName == "" {
		dirName = dp.CurrentPath
	}
	if dirName == "" {
		dirName = "/"
	}
	showBrowser := dp.MachineID != "" && !(dp.Loading && dp.CurrentPath == "" && len(dp.Dirs) == 0 && errText == nil)
	var statusNote *corev1.Text
	switch {
	case dp.MachineID == "":
		statusNote = text.Msg(text.KeyProjectsNoOnlineComputers)
	case len(dp.Dirs) == 0 && errText == nil && dp.Loading:
		statusNote = text.Msg(text.KeyProjectsReadingDirectory)
	case len(dp.Dirs) == 0 && errText == nil:
		statusNote = text.Msg(text.KeyProjectsNoSubdirectories)
	}

	return &corev1.DirPickerView{
		Open:         dp.Open,
		ForNewTask:   dp.ForNewTask,
		Machines:     machines,
		MachineId:    dp.MachineID,
		CurrentPath:  dp.CurrentPath,
		Crumbs:       crumbs,
		ParentPath:   dp.ParentPath,
		Dirs:         dp.Dirs,
		Loading:      dp.Loading,
		Error:        errText,
		ConfirmLabel: text.Msg(text.KeyProjectsUseDirectory, text.Str("name", dirName)),
		CanConfirm:   canConfirm,
		PickerKey:    pickerKey,
		StatusNote:   statusNote,
		ShowBrowser:  showBrowser,
	}
}
