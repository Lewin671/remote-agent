package app

import (
	"maps"
	"slices"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func (c *Core) dispatchNavigationUI(ctx *sync.StepContext, ev *corev1.NavigationEvent) []*corev1.Effect {
	if ev == nil {
		return nil
	}
	var effects []*corev1.Effect
	st := c.m.state

	switch k := ev.GetEvent().(type) {
	case *corev1.NavigationEvent_HomeSetScope:
		if k.HomeSetScope == nil {
			return nil
		}
		projects := lists.BuildProjects(&st.World, "", nil, "", nil, nil)
		target := lists.ResolveScope(&lists.Scope{
			AllProjects: k.HomeSetScope.ScopeKey == "",
			Key:         k.HomeSetScope.ScopeKey,
		}, projects.Listed)
		st.Scope = &target
		st.RememberedScope = &target
		// A new scope starts from the first page of ended sessions.
		c.m.homeEndedLimit = 0
		c.clearProjectSearch(ctx)
		tok := lists.EncodeScope(target, c.m.sync.ScopeHMACKey())
		if tok != "" {
			st.RememberedScopeToken = tok
			effects = append(effects, storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_SaveHomeScope{
				SaveHomeScope: &corev1.SaveHomeScopeEffect{
					ScopeKey:   target.Key,
					ScopeToken: tok,
				},
			}}),
			)
		}
		ctx.Dirty.Add(true, false, false)

	case *corev1.NavigationEvent_HomeSetFilter:
		if k.HomeSetFilter == nil {
			return nil
		}
		st.HomeFilterQuery = k.HomeSetFilter.Query
		if st.HomeFilterQuery != "" {
			c.m.sync.RequestAllSessions(ctx)
		} else {
			c.m.sync.ClearWantAllSessions()
		}
		ctx.Dirty.Add(true, false, false)

	case *corev1.NavigationEvent_HomeLoadMoreEnded:
		if st.World.LoadingMoreSessions {
			return nil
		}
		scopeKey := ""
		if st.Scope != nil && !st.Scope.AllProjects {
			scopeKey = st.Scope.Key
		}
		c.m.homeEndedLimit = c.bumpEndedLimit(ctx, c.m.homeEndedLimit, scopeKey)
		ctx.Dirty.Add(true, false, false)

	case *corev1.NavigationEvent_HomeRetryLoad:
		if k.HomeRetryLoad.GetDismissChangedElsewhere() {
			c.m.sync.DismissProjectChangedElsewhere(ctx)
		} else if k.HomeRetryLoad.GetRetrySave() {
			if c.m.sync.RetryPrefs(ctx, k.HomeRetryLoad.GetProjectKey(), true) {
				ctx.Dirty.Add(true, true, false)
			}
		} else {
			c.m.sync.RequestMoreSessions(ctx)
			c.m.sync.RetryPrefs(ctx, "", false)
			c.m.sync.RetrySecuritySyncIfStale(ctx)
		}

	case *corev1.NavigationEvent_HomeSelectSession:
		if k.HomeSelectSession != nil {
			st.HomeSelectedSessionID = k.HomeSelectSession.SessionId
			ctx.Dirty.Add(true, true, false)
		}

	case *corev1.NavigationEvent_ProjectSetSearch:
		if k.ProjectSetSearch != nil && st.ProjectSearch != k.ProjectSetSearch.Query {
			st.ProjectSearch = k.ProjectSetSearch.Query
			c.m.stateDirty |= domProjectSearch
		}

	case *corev1.NavigationEvent_ProjectTogglePin:
		if k.ProjectTogglePin != nil && k.ProjectTogglePin.ProjectKey != "" {
			key := k.ProjectTogglePin.ProjectKey
			kind := lists.PrefsOpPin
			if lists.IsPinned(st.World.Prefs, key) {
				kind = lists.PrefsOpUnpin
			}
			c.m.sync.EnqueuePrefsOp(ctx, &lists.FullPrefsOp{Kind: kind, Path: key}, false, "")
			ctx.Dirty.Add(true, true, false)
		}

	case *corev1.NavigationEvent_ProjectToggleHide:
		if k.ProjectToggleHide != nil && k.ProjectToggleHide.ProjectKey != "" {
			key := k.ProjectToggleHide.ProjectKey
			kind := lists.PrefsOpHide
			if lists.IsHidden(st.World.Prefs, key) {
				kind = lists.PrefsOpUnhide
			}
			c.m.sync.EnqueuePrefsOp(ctx, &lists.FullPrefsOp{Kind: kind, Path: key}, false, "")
			ctx.Dirty.Add(true, true, false)
		}

	case *corev1.NavigationEvent_ProjectAdd:
		if k.ProjectAdd != nil && k.ProjectAdd.Path != "" {
			var machID string
			var forNewTask bool
			if pickerKey := k.ProjectAdd.PickerKey; pickerKey != "" && st.DirPickers != nil {
				if dp := st.DirPickers[pickerKey]; dp != nil {
					machID = dp.MachineID
					forNewTask = dp.ForNewTask
					dp.Open = false
					dp.ForNewTask = false
					dp.Loading = false
					dp.Error = ""
					dp.ErrorText = nil
					dp.ActiveRequestID = ""
				}
			}
			if lists.IsHidden(st.World.Prefs, k.ProjectAdd.Path) {
				c.m.sync.EnqueuePrefsOp(ctx, &lists.FullPrefsOp{Kind: lists.PrefsOpUnhide, Path: k.ProjectAdd.Path}, false, "")
			}
			c.clearProjectSearch(ctx)
			if op := lists.PlanAddProject(&st.World, machID, k.ProjectAdd.Path); op != nil && op.Kind != lists.PrefsOpUnhide {
				c.m.sync.EnqueuePrefsOp(ctx, op, false, "")
			}
			if forNewTask {
				d := c.m.ensureDraft(k.ProjectAdd.Path)
				d.MachineChosen = machID != ""
				d.ConfigChosen = false
				d.ModelChosen = false
				d.ResetOnNextOpen = false
				d.DiskFull = false
				d.AgentOverride = v1.Agent_AGENT_UNSPECIFIED
				res := lists.ResolveProjectStart(&st.World, k.ProjectAdd.Path, machID, 0, nil, false)
				if res.Found {
					d.Config = res.Config
					d.Config.Agent = lists.EffectiveAgent(d.Config.Agent)
					d.ConfigInitialized = true
				} else {
					d.Config = lists.StartConfig{
						MachineID: machID,
						Cwd:       k.ProjectAdd.Path,
						Agent:     lists.EffectiveAgent(0),
					}
					d.ConfigInitialized = machID != ""
				}
				c.m.syncDraftAutoSupport(k.ProjectAdd.Path, res)
				if d.Config.MachineID != "" {
					c.m.maybeFetchMachineConfig(ctx, d.Config.MachineID, d.Config.Agent)
				}
				effects = append(effects, lifecycleEff(&corev1.LifecycleEffect{Effect: &corev1.LifecycleEffect_Navigate{
					Navigate: &corev1.NavigateEffect{
						Route:      corev1.NavigateRoute_NAVIGATE_ROUTE_PROJECT,
						ProjectKey: k.ProjectAdd.Path,
						MachineId:  machID,
					},
				}}),
				)
			}
			ctx.Dirty.Add(true, true, true)
		}

	case *corev1.NavigationEvent_ProjectOpenDirPicker:
		if a := k.ProjectOpenDirPicker; a != nil && a.PickerKey != "" {
			dp := st.EnsureDirPicker(a.PickerKey)
			dp.Open, dp.ForNewTask, dp.MachineID, dp.CurrentPath = true, a.ForNewTask, a.MachineId, a.Path
			dp.ParentPath, dp.Dirs, dp.Error, dp.ErrorText = dirParentPath(a.Path), nil, "", nil
			dp.Loading, dp.ActiveRequestID = false, ""
			if a.MachineId != "" {
				dp.Loading = true
				c.submitListDirs(ctx, a.PickerKey, a.MachineId, a.Path)
			}
			ctx.Dirty.Add(false, true, false)
		}

	case *corev1.NavigationEvent_ProjectDirNavigate:
		if a := k.ProjectDirNavigate; a != nil && a.PickerKey != "" {
			dp := st.EnsureDirPicker(a.PickerKey)
			machID := a.MachineId
			if machID == "" {
				machID = dp.MachineID
			}
			if machID != dp.MachineID {
				dp.Dirs = nil
			}
			if machID != dp.MachineID || a.Path != dp.CurrentPath {
				dp.ParentPath = dirParentPath(a.Path)
			}
			dp.MachineID, dp.CurrentPath, dp.Error, dp.ErrorText, dp.Loading = machID, a.Path, "", nil, true
			c.submitListDirs(ctx, a.PickerKey, machID, a.Path)
			ctx.Dirty.Add(false, true, false)
		}

	case *corev1.NavigationEvent_ProjectCloseDirPicker:
		if k.ProjectCloseDirPicker != nil && k.ProjectCloseDirPicker.PickerKey != "" {
			if st.DirPickers != nil {
				delete(st.DirPickers, k.ProjectCloseDirPicker.PickerKey)
			}
			ctx.Dirty.Add(false, true, false)
		}

	default:
		return c.dispatchNewSessionUI(ctx, ev)
	}

	return effects
}

func (c *Core) clearProjectSearch(ctx *sync.StepContext) {
	if c.m.state.ProjectSearch != "" {
		c.m.state.ProjectSearch = ""
		c.m.stateDirty |= domProjectSearch
	}
}

// reconcileDirPickers starts a folder picker that names no computer on the first one online: at once when there is one,
// otherwise as soon as one comes online.
func (c *Core) reconcileDirPickers(effects *[]*corev1.Effect, dirty *sync.DirtyFlags) {
	if !c.m.sync.IsConnected() {
		return
	}
	for _, key := range slices.Sorted(maps.Keys(c.m.state.DirPickers)) {
		dp := c.m.state.DirPickers[key]
		if !dp.Open || dp.MachineID != "" {
			continue
		}
		machineID := ""
		for _, m := range c.m.state.World.Machines {
			if m != nil && lists.MachineReachable(m) && (machineID == "" || m.ID < machineID) {
				machineID = m.ID
			}
		}
		if machineID == "" {
			return
		}
		dp.MachineID, dp.Loading = machineID, true
		c.runSyncStep(effects, dirty, func(ctx *sync.StepContext) {
			c.submitListDirs(ctx, key, machineID, dp.CurrentPath)
		})
		dirty.Add(false, true, false)
	}
}

func (c *Core) submitListDirs(ctx *sync.StepContext, pickerKey, machineID, dirPath string) {
	if pickerKey == "" {
		return
	}
	reqID, ok := c.m.sync.SubmitCommand(ctx, sync.SubmitCommandParams{
		MachineID: machineID,
		Command: &v1.Command{
			Kind: &v1.Command_ListDirectories{
				ListDirectories: &v1.ListDirectoriesRequest{Path: dirPath},
			},
		},
	})
	if reqID != "" {
		c.m.pendingCmdMeta[reqID] = cmdMeta{
			kind:      cmdKindListDirs,
			machineID: machineID,
			pickerKey: pickerKey,
		}
	}
	dp := c.m.state.EnsureDirPicker(pickerKey)
	if ok {
		dp.ActiveRequestID = reqID
	} else {
		dp.Loading = false
		dp.ActiveRequestID = ""
	}
}

func (c *Core) bumpEndedLimit(ctx *sync.StepContext, cur int, scopeKey string) int {
	cur = max(cur, lists.EndedPage)
	held := 0
	for _, s := range c.m.state.World.Sessions {
		if s != nil && (s.Info == nil || !s.Info.TaskOwned) && lists.Exited(s) && (scopeKey == "" || lists.ProjectKey(s) == scopeKey) {
			held++
		}
	}
	next := cur
	if held >= cur || !c.m.state.World.HasMoreSessions {
		next = cur + lists.EndedPage
	}
	if held < next {
		c.m.sync.RequestMoreSessions(ctx)
	}
	return next
}

func dirParentPath(p string) string {
	t := strings.TrimRight(p, "/\\")
	i := strings.LastIndexAny(t, "/\\")
	if i < 0 || (len(t) == 2 && t[1] == ':') {
		return ""
	}
	if i == 0 || (i == 2 && t[1] == ':') {
		return t[:i+1]
	}
	return t[:i]
}
