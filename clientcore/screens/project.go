package screens

import (
	"cmp"
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/termhistory"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

// BuildProject constructs 项目管理: every project, or those on the computer machineID, with the folder picker pickerKey.
func BuildProject(st *State, machineID, pickerKey string) *corev1.ProjectViewModel {
	if st == nil {
		st = NewState(nil)
	}
	return &corev1.ProjectViewModel{Manage: buildManageProjectsView(st, machineID, pickerKey)}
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
	warnTone, connecting := false, false
	switch {
	case st.World.AccountClockSkewed:
		blocked = text.Msg(text.KeyErrorsThisDeviceSClockIsBehindTheAccountStateRemote)
		bannerKind = bannerClockSkew
		warnTone = true
	case st.World.AccountControlLost:
		blocked = text.Msg(text.KeyErrorsRemoteControlExpiredSavingChangesSessionControlAndNew)
	case st.World.Connection != lists.ConnConnected:
		blocked = text.Msg(text.KeyProjectsConnectToEdit)
		// While this client is only just connecting, that needs no saying.
		connecting = st.DisplayGrace || st.ReachabilityUnknown
	}
	var banners []*corev1.BannerView
	if !canEdit && !connecting && !text.IsEmpty(blocked) {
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
	case !dp.Open:
		// Not asked for a folder yet, so there is nothing to say about the computers.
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
		ConfirmLabel: text.Msg(text.KeyProjectsUseDirectory, text.Str("name", shortDirName(dirName))),
		CanConfirm:   canConfirm,
		PickerKey:    pickerKey,
		StatusNote:   statusNote,
		ShowBrowser:  showBrowser,
	}
}

// shortDirName leaves the middle out of a long directory name, so that the button that names it stays on one line of
// a phone. The whole path stands over the list. A Chinese character counts as two columns.
func shortDirName(name string) string {
	const head, tail = 11, 8
	width := 0
	for _, r := range name {
		width += termhistory.RuneWidth(r)
	}
	if width <= head+tail+1 {
		return name
	}
	runes := []rune(name)
	from, to := 0, len(runes)
	for left := head; ; from++ {
		if left -= termhistory.RuneWidth(runes[from]); left < 0 {
			break
		}
	}
	for left := tail; ; to-- {
		if left -= termhistory.RuneWidth(runes[to-1]); left < 0 {
			break
		}
	}
	return string(runes[:from]) + "…" + string(runes[to:])
}
