package screens

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

const (
	defaultSchedulesEndedLimit = 30
	defaultEarlierRunsLimit    = 5
	paramTime                  = "time"
	paramStopped               = "stopped"
	paramRunning               = "running"
)

// ScheduleMachineSnapshot holds cached or authoritative tasks and fetch state for one machine.
type ScheduleMachineSnapshot struct {
	Tasks           []*schedule.Task
	Loading         bool
	Live            bool
	Cached          bool
	Error           string
	ErrorText       *corev1.Text
	FetchedRevision uint64
	HasFetchedOnce  bool
	WasReachable    bool
	InFlightReqID   string
	PendingRefresh  bool
	CacheReading    bool
	CacheRestored   bool
	CacheReadOpID   uint64
	SeenLoading     bool
	SeenLoaded      bool
	SeenLoadOpID    uint64
}

// ScheduleMutationState tracks pending or frozen unknown command status for one action slot.
type ScheduleMutationState struct {
	Busy       bool
	Frozen     bool
	Expired    bool
	ErrorText  *corev1.Text
	NoticeText *corev1.Text
}

// ScheduleDetailState tracks the currently visited detail screen's pinned result and expansion state.
type ScheduleDetailState struct {
	MachineID           string
	TaskID              string
	PinnedResultID      string
	ResultCaptured      bool
	ShowAllRuns         bool
	ExpandedQuietGroups map[string]bool
}

// ScheduleFormState holds a create or edit schedule draft.
type ScheduleFormState struct {
	FormKey           string
	Mode              corev1.ScheduleFormMode
	Open              bool
	MachineID         string
	TaskID            string
	SessionID         string
	ProjectKey        string
	Config            lists.StartConfig
	ConfigInitialized bool
	ConfigChosen      bool
	ModelChosen       bool
	MachineChosen     bool
	AgentOverride     v1.Agent
	Message           string
	Title             string
	NotifyOnFinish    bool
	Trigger           schedule.Trigger
	Timing            schedule.TimingDraft
	TimingBaseline    schedule.TimingDraft
	TimingRevision    uint64
	TimingError       *corev1.Text
	TimingAppliedSeq  uint64
	BaseTask          *schedule.Task
	CreationKey       string
	SubmittedSpecJSON string
	FrozenSpec        *schedule.Spec
	Dirty             bool
}

// ScheduleState holds all schedule-domain state managed by Core across screens.
type ScheduleState struct {
	LocalTimezone           string
	TomorrowStartMs         int64
	DayAfterTomorrowStartMs int64

	Machines          map[string]*ScheduleMachineSnapshot
	Seen              *schedule.SeenTracker
	SelectedMachineID string
	SelectedTaskID    string
	Detail            *ScheduleDetailState
	Mutations         map[string]*ScheduleMutationState
	ActiveFormKey     string
	Forms             map[string]*ScheduleFormState

	// SessionEvents provides settled transcript events for final_answer extraction (wired by app).
	SessionEvents func(sessionID string) (events []*v1.Event, settled bool)
	// MachineUsable reports whether a machine's schedules are fetched and cached
	// at all (wired by app); untrusted or removed machines never get a snapshot.
	MachineUsable func(machineID string) bool
}

// NewScheduleState constructs an initialized ScheduleState.
func NewScheduleState() *ScheduleState {
	return &ScheduleState{
		Machines:  make(map[string]*ScheduleMachineSnapshot),
		Seen:      schedule.NewSeenTracker(),
		Mutations: make(map[string]*ScheduleMutationState),
		Forms:     make(map[string]*ScheduleFormState),
	}
}

func scheduleBounds(st *State) schedule.CalendarBounds {
	var b schedule.CalendarBounds
	if st == nil {
		return b
	}
	b.Cal = st.Cal
	if st.Schedules != nil {
		b.LocalTimezone = st.Schedules.LocalTimezone
		b.TomorrowStartMs = st.Schedules.TomorrowStartMs
		b.DayAfterTomorrowStartMs = st.Schedules.DayAfterTomorrowStartMs
	}
	return b
}

func ensureScheduleState(st *State) *ScheduleState {
	if st.Schedules == nil {
		st.Schedules = NewScheduleState()
	}
	return st.Schedules
}

func findSessionEntry(st *State, sessionID string) *lists.Session {
	if st == nil || sessionID == "" {
		return nil
	}
	return lists.FindSession(st.World.Sessions, sessionID)
}

func sessionDisplayTitle(st *State, sessionID string) *corev1.Text {
	s := findSessionEntry(st, sessionID)
	if s == nil || s.Info == nil {
		return text.Msg(text.KeyScheduleConversation)
	}
	if s.Info.Title != "" {
		return text.Plain(s.Info.Title)
	}
	proj := lists.ProjectName(s.Info.Cwd)
	createdMs := lists.CreatedMs(s)
	if proj != "" && createdMs > 0 {
		return text.JoinLiteral(" · ", text.Plain(proj), text.Time(createdMs, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME))
	}
	if proj != "" {
		return text.Plain(proj)
	}
	if createdMs > 0 {
		return text.Time(createdMs, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME)
	}
	return text.Msg(text.KeyListStateNewSession)
}

func agentByIDString(id string) v1.Agent {
	switch id {
	case "claude":
		return v1.Agent_AGENT_CLAUDE
	case "agy", "antigravity":
		return v1.Agent_AGENT_ANTIGRAVITY
	case "codex":
		return v1.Agent_AGENT_CODEX
	default:
		return lists.DefaultAgent
	}
}

func taskEffectiveCLI(st *State, e schedule.TaskEntry) v1.Agent {
	_, ag, _ := taskCwdAndAgent(st, e)
	return lists.EffectiveAgent(ag)
}

func approvalModeFromString(s string) v1.ApprovalMode {
	switch s {
	case "ask":
		return v1.ApprovalMode_APPROVAL_MODE_ASK
	case "auto":
		return v1.ApprovalMode_APPROVAL_MODE_AUTO
	case "full":
		return v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS
	default:
		return v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED
	}
}

// ApprovalModeToScheduleString serializes an ApprovalMode for ScheduleTarget.mode.
func ApprovalModeToScheduleString(m v1.ApprovalMode) string {
	switch m {
	case v1.ApprovalMode_APPROVAL_MODE_ASK:
		return "ask"
	case v1.ApprovalMode_APPROVAL_MODE_AUTO:
		return "auto"
	case v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS:
		return "full"
	default:
		return ""
	}
}

func mapTaskStatus(s string) corev1.ScheduleTaskStatus {
	switch s {
	case "active":
		return corev1.ScheduleTaskStatus_SCHEDULE_TASK_STATUS_ACTIVE
	case "paused":
		return corev1.ScheduleTaskStatus_SCHEDULE_TASK_STATUS_PAUSED
	case "failed":
		return corev1.ScheduleTaskStatus_SCHEDULE_TASK_STATUS_FAILED
	case "uncertain":
		return corev1.ScheduleTaskStatus_SCHEDULE_TASK_STATUS_UNCERTAIN
	case "completed":
		return corev1.ScheduleTaskStatus_SCHEDULE_TASK_STATUS_COMPLETED
	case "cancelled":
		return corev1.ScheduleTaskStatus_SCHEDULE_TASK_STATUS_CANCELLED
	default:
		return corev1.ScheduleTaskStatus_SCHEDULE_TASK_STATUS_UNSPECIFIED
	}
}

func mapRunStatus(s string) corev1.ScheduleRunStatus {
	switch s {
	case "dispatching":
		return corev1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_DISPATCHING
	case "queued":
		return corev1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_QUEUED
	case "running":
		return corev1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_RUNNING
	case "completed":
		return corev1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_COMPLETED
	case "failed":
		return corev1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_FAILED
	case "uncertain":
		return corev1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_UNCERTAIN
	case "interrupted":
		return corev1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_INTERRUPTED
	case "skipped":
		return corev1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_SKIPPED
	case "cancelled":
		return corev1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_CANCELLED
	default:
		return corev1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_UNSPECIFIED
	}
}

func mapTakeoverView(t *schedule.Task) *corev1.ScheduleTakeoverView {
	if t == nil || t.Source != "agent" || t.Takeover == nil {
		return nil
	}
	return &corev1.ScheduleTakeoverView{
		HasTakeover: true,
		SessionId:   t.Takeover.Session,
		Label:       schedule.TakeoverText(t),
	}
}

func mapTimingKindProto(k schedule.TimingKind) corev1.ScheduleTimingKind {
	switch k {
	case schedule.TimingOnce:
		return corev1.ScheduleTimingKind_SCHEDULE_TIMING_KIND_ONCE
	case schedule.TimingDaily:
		return corev1.ScheduleTimingKind_SCHEDULE_TIMING_KIND_DAILY
	case schedule.TimingWeekly:
		return corev1.ScheduleTimingKind_SCHEDULE_TIMING_KIND_WEEKLY
	case schedule.TimingInterval:
		return corev1.ScheduleTimingKind_SCHEDULE_TIMING_KIND_INTERVAL
	default:
		return corev1.ScheduleTimingKind_SCHEDULE_TIMING_KIND_UNSPECIFIED
	}
}

func mapIntervalUnitProto(u schedule.IntervalUnit) corev1.ScheduleIntervalUnit {
	switch u {
	case schedule.UnitMinutes:
		return corev1.ScheduleIntervalUnit_SCHEDULE_INTERVAL_UNIT_MINUTES
	case schedule.UnitHours:
		return corev1.ScheduleIntervalUnit_SCHEDULE_INTERVAL_UNIT_HOURS
	case schedule.UnitDays:
		return corev1.ScheduleIntervalUnit_SCHEDULE_INTERVAL_UNIT_DAYS
	case schedule.UnitSeconds:
		return corev1.ScheduleIntervalUnit_SCHEDULE_INTERVAL_UNIT_SECONDS
	default:
		return corev1.ScheduleIntervalUnit_SCHEDULE_INTERVAL_UNIT_UNSPECIFIED
	}
}

func mapTimingEndProto(e schedule.TimingEnd) corev1.ScheduleTimingEnd {
	switch e {
	case schedule.EndNever:
		return corev1.ScheduleTimingEnd_SCHEDULE_TIMING_END_NEVER
	case schedule.EndCount:
		return corev1.ScheduleTimingEnd_SCHEDULE_TIMING_END_COUNT
	case schedule.EndDate:
		return corev1.ScheduleTimingEnd_SCHEDULE_TIMING_END_DATE
	default:
		return corev1.ScheduleTimingEnd_SCHEDULE_TIMING_END_UNSPECIFIED
	}
}

func offlineOrUnsupportedReason(st *State, machineID string) *corev1.Text {
	mac := findMachine(st, machineID)
	name := lists.MachineName(mac, machineID)
	if !schedule.Supported(mac, st.World.ClientVersion) {
		return text.Msg(text.KeyScheduleAndroidUpdateRemoteAgentOnThisComputerToManageScheduledTasks)
	}
	if name != "" {
		return text.Msg(text.KeyScheduleAndroidConnectValue1ToEditRunOrDelete, text.Str("value1", name))
	}
	return text.Msg(text.KeyScheduleAndroidComputerOfflineTasksCannotBeEdited)
}

func mutationView(mut *ScheduleMutationState, isCreate bool) *corev1.ScheduleMutationView {
	if mut == nil {
		return &corev1.ScheduleMutationView{}
	}
	var frozenHint, retryLabel, abandonLabel *corev1.Text
	if mut.Frozen {
		if isCreate {
			frozenHint = text.Msg(text.KeyScheduleThePreviousCreationResultIsUnconfirmedRetryingUsesThe)
		} else {
			frozenHint = text.Msg(text.KeyScheduleThePreviousOperationSResultIsUnconfirmedVerifyThe)
		}
	}
	canRetry := mut.Frozen && !mut.Expired && !mut.Busy
	canAbandon := mut.Frozen && !mut.Busy
	if canRetry {
		retryLabel = text.Msg(text.KeyScheduleRetrySameRequest)
	}
	if canAbandon {
		abandonLabel = text.Msg(text.KeyNewSessionAndroidAbandon)
	}
	return &corev1.ScheduleMutationView{
		Busy:         mut.Busy,
		Frozen:       mut.Frozen,
		Expired:      mut.Expired,
		Error:        mut.ErrorText,
		Notice:       mut.NoticeText,
		CanRetry:     canRetry,
		CanAbandon:   canAbandon,
		FrozenHint:   frozenHint,
		RetryLabel:   retryLabel,
		AbandonLabel: abandonLabel,
	}
}

func buildTaskActions(st *State, machineID string, t *schedule.Task, hasUnread bool, mut *ScheduleMutationState, listContext bool) *corev1.ScheduleTaskActionsView {
	writable := schedule.Writable(&st.World, machineID)
	var busy, frozen bool
	if mut != nil {
		busy = mut.Busy
		frozen = mut.Frozen
	}
	acc := schedule.EditAccess(t, writable, busy, frozen)

	var baseDisabled *corev1.Text
	switch {
	case !writable:
		baseDisabled = offlineOrUnsupportedReason(st, machineID)
	case busy:
		baseDisabled = text.Msg(text.KeyScheduleReadOnlyBusy)
	case frozen:
		baseDisabled = text.Msg(text.KeyScheduleReadOnlyUnconfirmed)
	}

	runDisabled := baseDisabled
	if runDisabled == nil && t != nil {
		switch {
		case t.Active != nil || t.ManualRequest != nil:
			runDisabled = text.Msg(text.KeyScheduleRunInProgressCannotRun)
		case schedule.GroupOf(t) == schedule.GroupEnded:
			runDisabled = text.Msg(text.KeyScheduleEndedCannotRun)
		case schedule.GroupOf(t) == schedule.GroupAttention && !acc.FailedOnce:
			runDisabled = text.Msg(text.KeyScheduleStoppedCannotRun)
		}
	}

	ln := schedule.LatestNotification(t)
	canMarkRead := ln != nil && hasUnread
	canMarkUnread := ln != nil && !hasUnread && schedule.GroupOf(t) != schedule.GroupAttention

	menu := make([]*corev1.ScheduleMenuItemView, 0, 4)
	var readItem *corev1.ScheduleMenuItemView
	if canMarkRead {
		readItem = &corev1.ScheduleMenuItemView{
			Kind:    corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_MARK_READ,
			Group:   0,
			Label:   text.Msg(text.KeyScheduleMarkAsRead),
			Enabled: !busy,
		}
	} else if canMarkUnread {
		readItem = &corev1.ScheduleMenuItemView{
			Kind:    corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_MARK_UNREAD,
			Group:   0,
			Label:   text.Msg(text.KeyScheduleMarkAsUnread),
			Enabled: !busy,
		}
	}
	if listContext && readItem != nil {
		menu = append(menu, readItem)
	}
	// What holds back every line here is said once, under the first of them.
	var runNote *corev1.Text
	if !acc.CanRunNow {
		runNote = runDisabled
	}
	menu = append(menu, &corev1.ScheduleMenuItemView{
		Kind:     corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_RUN_NOW,
		Group:    0,
		Label:    text.Msg(text.KeyScheduleRunOnceNow),
		NoteText: runNote,
		Enabled:  acc.CanRunNow,
	})
	if !listContext && readItem != nil {
		menu = append(menu, readItem)
	}
	if acc.ShowToggleAction {
		kind := corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_PAUSE
		lbl := text.Msg(text.KeySchedulePause)
		if acc.IsResumeAction {
			kind = corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_RESUME
			lbl = text.Msg(text.KeyScheduleResume)
		}
		menu = append(menu, &corev1.ScheduleMenuItemView{
			Kind:    kind,
			Group:   0,
			Label:   lbl,
			Enabled: acc.CanToggle,
		})
	}
	menu = append(menu, &corev1.ScheduleMenuItemView{
		Kind:    corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_DELETE,
		Group:   1,
		Label:   text.Msg(text.KeyScheduleDeleteTask),
		Enabled: acc.CanDelete,
	})

	return &corev1.ScheduleTaskActionsView{
		CanMarkRead:       canMarkRead,
		CanMarkUnread:     canMarkUnread,
		CanRename:         acc.CanRename,
		CanEditDefinition: acc.CanEditDefinition,
		CanToggleNotify:   acc.CanToggleNotify,
		MenuItems:         menu,
	}
}

func visibleScheduleEntries(st *State) []schedule.TaskEntry {
	ss := st.Schedules
	if ss == nil {
		return nil
	}
	var out []schedule.TaskEntry
	for _, m := range st.World.Machines {
		if m == nil || !schedule.Supported(m, st.World.ClientVersion) {
			continue
		}
		snap := ss.Machines[m.ID]
		if snap == nil {
			continue
		}
		for _, t := range snap.Tasks {
			if schedule.Visible(t) {
				out = append(out, schedule.TaskEntry{MachineID: m.ID, Task: t})
			}
		}
	}
	return out
}

func taskCwdAndAgent(st *State, e schedule.TaskEntry) (cwd string, agent v1.Agent, agentName string) {
	t := e.Task
	if t == nil {
		return "", v1.Agent_AGENT_UNSPECIFIED, ""
	}
	if t.Spec.Target.Type == "resume_session" {
		if s := findSessionEntry(st, t.Spec.Target.Session); s != nil && s.Info != nil {
			a := lists.SessionAgent(s)
			return s.Info.Cwd, a, lists.AgentInfo(a).Name
		}
		return "", v1.Agent_AGENT_UNSPECIFIED, ""
	}
	a := agentByIDString(t.Spec.Target.Agent)
	return t.Spec.Target.Cwd, a, lists.AgentInfo(a).Name
}

func taskLocationText(st *State, e schedule.TaskEntry) *corev1.Text {
	t := e.Task
	var parts []*corev1.Text
	if t.Spec.Target.Type == "resume_session" {
		if s := findSessionEntry(st, t.Spec.Target.Session); s != nil && s.Info != nil {
			loc := text.Msg(text.KeyScheduleIn, text.ArgText("value", sessionDisplayTitle(st, s.ID)))
			parts = append(parts, loc)
			if s.Info.Agent != v1.Agent_AGENT_UNSPECIFIED {
				parts = append(parts, text.Plain(lists.AgentInfo(s.Info.Agent).Name))
			}
		} else {
			parts = append(parts, text.Msg(text.KeyScheduleInConversation))
		}
	} else {
		pn := lists.ProjectName(t.Spec.Target.Cwd)
		if pn == "" {
			pn = t.Spec.Target.Cwd
		}
		if pn != "" {
			parts = append(parts, text.Plain(pn))
		}
		_, _, aName := taskCwdAndAgent(st, e)
		if aName != "" {
			parts = append(parts, text.Plain(aName))
		}
	}
	if len(st.World.Machines) > 1 {
		if mac := findMachine(st, e.MachineID); mac != nil {
			parts = append(parts, text.Plain(lists.MachineName(mac, e.MachineID)))
		}
	}
	return text.JoinLiteral(" · ", parts...)
}

func taskMenuSubtitle(st *State, e schedule.TaskEntry, bounds schedule.CalendarBounds) *corev1.Text {
	var parts []*corev1.Text
	cwd, _, aName := taskCwdAndAgent(st, e)
	if cwd != "" {
		if pn := lists.ProjectName(cwd); pn != "" {
			parts = append(parts, text.Plain(pn))
		}
	}
	if aName != "" {
		parts = append(parts, text.Plain(aName))
	}
	if e.Task != nil {
		if e.Task.Source == "agent" {
			parts = append(parts, text.Msg(text.KeyScheduleCreatedByTheAgentInAConversation))
		} else {
			parts = append(parts, text.Msg(text.KeyScheduleCreatedByYou))
		}
		if ms := schedule.ParseRFC3339Ms(e.Task.CreatedAt); ms > 0 {
			parts = append(parts, schedule.DayText(ms, bounds))
		}
	}
	return text.JoinLiteral(" · ", parts...)
}

// taskDestinationText says where a task that has not run yet will send its message.
func taskDestinationText(st *State, t *schedule.Task) *corev1.Text {
	if !t.Spec.Target.Resumes() {
		return text.Msg(text.KeyScheduleOpensNewConversation)
	}
	if s := findSessionEntry(st, t.Spec.Target.Session); s != nil && s.Info != nil {
		return text.Msg(text.KeyScheduleSendsToConversation, text.ArgText("title", sessionDisplayTitle(st, s.ID)))
	}
	return text.Msg(text.KeyScheduleSendsToAConversation)
}

// activeRunView is the view of a run still in progress; its zero form for nil.
func activeRunView(st *State, dw *lists.World, machineID string, r *schedule.Run, bounds schedule.CalendarBounds) *corev1.ScheduleActiveRunView {
	if r == nil {
		return &corev1.ScheduleActiveRunView{}
	}
	view := &corev1.ScheduleActiveRunView{
		HasActive: true,
		RunId:     r.ID,
		SessionId: r.SessionID,
		FirstSeq:  r.FirstSeq(),
		Status:    mapRunStatus(r.Status),
		StatusText: text.Msg(text.KeyScheduleRunningSince,
			text.ArgTimestamp(paramTime, schedule.RunTimeMs(r), corev1.TimestampStyle_TIMESTAMP_STYLE_TIME),
		),
		CanOpenSession: r.SessionID != "",
		Waiting:        runWaitsForUser(st, dw, machineID, r),
	}
	if view.Waiting {
		view.StatusText = text.JoinLiteral(" · ", runActivityText(st, r), schedule.StartedRowText(r, bounds))
	}
	return view
}

// runWaitsForUser reports whether the conversation of a run waits for the user, as the session list would say it.
func runWaitsForUser(st *State, dw *lists.World, machineID string, r *schedule.Run) bool {
	if r == nil || scheduleMachineDisconnected(dw, machineID) {
		return false
	}
	item := lists.ItemOf(&st.World, findSessionEntry(st, r.SessionID), st.Cal)
	return item != nil && item.NeedsAttention
}

// runActivityText is what a run is doing now, as the session list would say it.
func runActivityText(st *State, r *schedule.Run) *corev1.Text {
	running := mapRunStatus(r.Status) == corev1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_RUNNING
	if item := lists.ItemOf(&st.World, findSessionEntry(st, r.SessionID), st.Cal); item != nil {
		row := buildSessionRow(item, lists.RowMeta{}, st.Cal, false, nil)
		if item.NeedsAttention {
			return row.SecondLine
		}
		if running && item.PlainPreview != "" {
			return text.Plain(item.PlainPreview)
		}
	}
	// A new conversation has no turn to wait for, it is still starting.
	if !running && r.TargetType != "new_session" {
		return schedule.RunResultText(r)
	}
	return text.Msg(text.KeyScheduleRunning)
}

// runTileStatusText formats a running schedule tile's first-row status without
// prepending "Running " to tool previews.
func runTileStatusText(st *State, r *schedule.Run) *corev1.Text {
	if r == nil {
		return text.Msg(text.KeyListStateRunning)
	}
	running := mapRunStatus(r.Status) == corev1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_RUNNING
	if item := lists.ItemOf(&st.World, findSessionEntry(st, r.SessionID), st.Cal); item != nil {
		if item.NeedsAttention {
			return buildSessionRow(item, lists.RowMeta{}, st.Cal, false, nil).SecondLine
		}
		if item.ShownStatus == lists.StatusStarting {
			return text.Msg(text.KeyListStateStartingShort)
		}
		if running && item.PlainPreview != "" {
			return text.Plain(item.PlainPreview)
		}
	}
	if !running && r.TargetType != "new_session" {
		return schedule.RunResultText(r)
	}
	if mapRunStatus(r.Status) == corev1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_DISPATCHING {
		return text.Msg(text.KeyListStateStartingShort)
	}
	return text.Msg(text.KeyListStateRunning)
}

func scheduleMachineDisconnected(dw *lists.World, machineID string) bool {
	var dwMac *lists.Machine
	if dw != nil {
		dwMac = lists.FindMachine(dw.Machines, machineID)
	}
	if dwMac != nil && dwMac.ReachabilityUnknown {
		return false
	}
	return !lists.MachineReachable(dwMac) || lists.MachineUnlinked(dwMac, dw) || !schedule.Writable(dw, machineID)
}

func buildScheduleTileView(
	st *State,
	dw *lists.World,
	e schedule.TaskEntry,
	inbox schedule.InboxGroup,
	bounds schedule.CalendarBounds,
) *corev1.ScheduleTileView {
	ss := st.Schedules
	t := e.Task
	hasUnread := ss.Seen.HasNewResult(e.MachineID, t)
	machineName := lists.MachineName(findMachine(st, e.MachineID), e.MachineID)
	disconnected := scheduleMachineDisconnected(dw, e.MachineID)

	var disabledNote *corev1.Text
	if name := disabledNewSessionAgentName(st, e); name != "" {
		disabledNote = text.Msg(text.KeyScheduleAgentDisabledListNote, text.Str("machine", machineName), text.Str("agent", name))
	}

	tile := &corev1.ScheduleTileView{
		MachineId:    e.MachineID,
		TaskId:       t.ID,
		Title:        t.Spec.Title,
		Cli:          taskEffectiveCLI(st, e),
		Repeats:      !schedule.OneShot(t),
		Selected:     ss.SelectedMachineID == e.MachineID && ss.SelectedTaskID == t.ID,
		Actions:      buildTaskActions(st, e.MachineID, t, hasUnread, ss.Mutations["op:"+e.MachineID+"/"+t.ID], true),
		MenuSubtitle: taskMenuSubtitle(st, e, bounds),
	}

	switch inbox {
	case schedule.InboxAttention:
		tile.Span = corev1.ScheduleTileSpan_SCHEDULE_TILE_SPAN_FULL
		tile.Kind = corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_STOPPED
		tile.StatusText = schedule.AttentionLeadText(t)
		tile.TimeText = schedule.RowTimeText(schedule.LastActivityMs(t), bounds)
		if disabledNote != nil && strings.HasPrefix(t.Reason, "agent_disabled:") {
			tile.BodyText = disabledNote
		} else {
			tile.BodyText = schedule.ReasonText(t.Reason, true)
		}
	case schedule.InboxRunning:
		run := schedule.ActiveRun(t)
		tile.Span = corev1.ScheduleTileSpan_SCHEDULE_TILE_SPAN_FULL
		if disconnected {
			tile.Kind = corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_DISCONNECTED
			tile.StatusText = text.Msg(text.KeyListStateUnlinked)
		} else {
			tile.Kind = corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_RUNNING
			tile.StatusText = runTileStatusText(st, run)
		}
		tile.TimeText = schedule.StartedRowText(run, bounds)
		tile.ActiveRun = activeRunView(st, dw, e.MachineID, run, bounds)
		if tile.ActiveRun.Waiting {
			tile.Kind = corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_STOPPED
		}
	case schedule.InboxFresh:
		ln := schedule.LatestNotification(t)
		tile.Span = corev1.ScheduleTileSpan_SCHEDULE_TILE_SPAN_FULL
		tile.Kind = corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_NEW_RESULT
		tile.ShowUnreadDot = true
		tile.StatusText = text.Msg(text.KeyScheduleHasNewResult)
		if schedule.ActiveRun(t) != nil {
			tile.TimeText = text.Msg(text.KeyScheduleRunning)
		} else {
			tile.TimeText = schedule.RowTimeText(schedule.NotificationTimeMs(ln), bounds)
		}
		tile.BodyText = schedule.RunHistoryRowText(ln)
	case schedule.InboxUpcoming:
		tile.Paused = mapTaskStatus(t.Status) == corev1.ScheduleTaskStatus_SCHEDULE_TASK_STATUS_PAUSED
		tile.StatusText = schedule.NextRowText(t, bounds)
		lead, preview := schedule.LastResultText(t, bounds)
		switch {
		case disabledNote != nil:
			tile.Span = corev1.ScheduleTileSpan_SCHEDULE_TILE_SPAN_FULL
			tile.Kind = corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_LAST_UNFINISHED
			tile.TimeText = lead
			tile.BodyText = disabledNote
		case !text.IsEmpty(lead):
			tile.Span = corev1.ScheduleTileSpan_SCHEDULE_TILE_SPAN_FULL
			tile.Kind = corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_LAST_UNFINISHED
			tile.TimeText = lead
			tile.BodyText = preview
		default:
			tile.Span = corev1.ScheduleTileSpan_SCHEDULE_TILE_SPAN_HALF
			tile.Kind = corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_UPCOMING
		}
	}

	var a11yParts []*corev1.Text
	if !text.IsEmpty(tile.StatusText) {
		a11yParts = append(a11yParts, tile.StatusText)
	}
	if !text.IsEmpty(tile.TimeText) {
		a11yParts = append(a11yParts, tile.TimeText)
	}
	if !text.IsEmpty(tile.BodyText) {
		a11yParts = append(a11yParts, tile.BodyText)
	}
	if tile.Repeats {
		a11yParts = append(a11yParts, text.Msg(text.KeyScheduleRepeats))
	}
	a11yStatus := text.JoinLiteral(" · ", a11yParts...)
	titleTxt := text.Plain(t.Spec.Title)
	if tile.Kind == corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_STOPPED {
		tile.A11YLabel = text.Msg(text.KeyHomeTileA11YWaiting, text.ArgText("title", titleTxt), text.ArgText("status", a11yStatus))
	} else {
		tile.A11YLabel = text.Msg(text.KeyHomeTileA11Y, text.ArgText("title", titleTxt), text.ArgText("status", a11yStatus))
	}
	return tile
}

func buildScheduleEndedGroups(st *State, endedShown []schedule.TaskEntry, bounds schedule.CalendarBounds) []*corev1.ScheduleEndedGroupView {
	if len(endedShown) == 0 {
		return nil
	}
	ss := st.Schedules
	var groups []*corev1.ScheduleEndedGroupView
	byKey := make(map[string]*corev1.ScheduleEndedGroupView)
	for _, e := range endedShown {
		t := e.Task
		ms := schedule.LastActivityMs(t)
		g := lists.EndedGroupFor(ms, st.Cal)
		grp := byKey[g.Key]
		if grp == nil {
			grp = &corev1.ScheduleEndedGroupView{
				GroupKey: g.Key,
				Label:    endedGroupLabel(&g, st.Cal),
			}
			byKey[g.Key] = grp
			groups = append(groups, grp)
		}
		hasUnread := ss.Seen.HasNewResult(e.MachineID, t)
		grp.Items = append(grp.Items, &corev1.ScheduleEndedRowView{
			MachineId:    e.MachineID,
			TaskId:       t.ID,
			Title:        t.Spec.Title,
			TimeText:     formatEndedGroupTime(ms, &g, st.Cal),
			Selected:     ss.SelectedMachineID == e.MachineID && ss.SelectedTaskID == t.ID,
			Repeats:      !schedule.OneShot(t),
			Actions:      buildTaskActions(st, e.MachineID, t, hasUnread, ss.Mutations["op:"+e.MachineID+"/"+t.ID], true),
			MenuSubtitle: taskMenuSubtitle(st, e, bounds),
		})
	}
	return groups
}

// scheduleListKnown reports that there is a list of tasks to go by: read in this run of the app or kept from an earlier one.
func scheduleListKnown(snap *ScheduleMachineSnapshot) bool {
	return snap != nil && (snap.Live || snap.Cached)
}

// scheduleListToCome reports that m has not said which tasks it has and is still going to: the list is being read, or
// will be as soon as this client is connected. Until then that a task is not there says nothing.
func scheduleListToCome(st *State, m *lists.Machine, snap *ScheduleMachineSnapshot) bool {
	if snap == nil || snap.Loading {
		return true
	}
	return !snap.HasFetchedOnce && (snap.CacheReading || lists.MachineReachable(m) || linkSettling(st, m))
}

func buildSchedulesStatusSubtitle(
	dw *lists.World,
	liveLoaded, loading bool,
	stoppedCount, waitingCount, runningCount, freshCount, pausedCount, visibleTotal int,
	nextMs int64,
	bounds schedule.CalendarBounds,
) (sub *corev1.Text, details bool, connecting bool) {
	kept := visibleTotal > 0
	switch dw.Connection {
	case lists.ConnNoNetwork:
		if kept {
			return text.Msg(text.KeyConnectionNoNetworkBelow), false, false
		}
		return text.Msg(text.KeyConnectionNoNetwork), false, false
	case lists.ConnConnecting:
		if kept {
			return text.Msg(text.KeyConnectionConnectingPrevious), false, true
		}
		return text.Msg(text.KeyConnectionConnecting), false, true
	case lists.ConnReconnecting:
		if kept {
			return text.Msg(text.KeyConnectionReconnectingPrevious), false, true
		}
		if liveLoaded {
			return text.Msg(text.KeyConnectionReconnecting), false, true
		}
		return text.Msg(text.KeyConnectionConnecting), false, true
	case lists.ConnOffline:
		if kept {
			return text.Msg(text.KeyConnectionNoServerPrevious), true, false
		}
		return text.Msg(text.KeyConnectionNoServer), true, false
	}
	if visibleTotal == 0 {
		if loading {
			return text.Msg(text.KeyScheduleReadingTasks), false, false
		}
		return nil, false, false
	}
	switch {
	case waitingCount > 0 && runningCount > 0:
		return text.Msg(text.KeyHomeStatusWaitingAndRunning,
			text.Int("count", int64(stoppedCount+waitingCount)),
			text.Int(paramRunning, int64(runningCount)),
		), false, false
	case waitingCount > 0:
		return text.Msg(text.KeyHomeStatusWaiting, text.Int("count", int64(stoppedCount+waitingCount))), false, false
	case stoppedCount > 0 && freshCount > 0:
		return text.Msg(text.KeyScheduleStatusStoppedAndNew,
			text.Int(paramStopped, int64(stoppedCount)),
			text.Int("count", int64(freshCount)),
		), false, false
	case stoppedCount > 0 && runningCount > 0:
		return text.Msg(text.KeyScheduleStatusStoppedAndRunning,
			text.Int("count", int64(stoppedCount)),
			text.Int(paramRunning, int64(runningCount)),
		), false, false
	case stoppedCount > 0:
		return text.Msg(text.KeyScheduleStatusStopped, text.Int("count", int64(stoppedCount))), false, false
	case runningCount > 0 && freshCount > 0:
		return text.Msg(text.KeyScheduleStatusRunningAndNew,
			text.Int(paramRunning, int64(runningCount)),
			text.Int("count", int64(freshCount)),
		), false, false
	case freshCount > 0:
		return text.Msg(text.KeyScheduleStatusNewResults, text.Int("count", int64(freshCount))), false, false
	case runningCount > 0:
		return text.Msg(text.KeyHomeStatusRunning, text.Int("count", int64(runningCount))), false, false
	case nextMs > 0:
		return text.Msg(text.KeyScheduleStatusNextAt, text.ArgText("time", schedule.NextTimeText(nextMs, bounds))), false, false
	case pausedCount > 0:
		return text.Msg(text.KeyScheduleStatusPaused, text.Int("count", int64(pausedCount))), false, false
	default:
		return text.Msg(text.KeyScheduleNoNewResults), false, false
	}
}

func buildTaskItemView(
	st *State,
	dw *lists.World,
	e schedule.TaskEntry,
	inbox schedule.InboxGroup,
	manyMachines bool,
	bounds schedule.CalendarBounds,
) *corev1.ScheduleTaskItemView {
	ss := st.Schedules
	t := e.Task
	hasUnread := ss.Seen.HasNewResult(e.MachineID, t)
	machineName := lists.MachineName(findMachine(st, e.MachineID), e.MachineID)
	disconnected := scheduleMachineDisconnected(dw, e.MachineID)
	run := schedule.ActiveRun(t)
	view := &corev1.ScheduleTaskItemView{
		MachineId:    e.MachineID,
		TaskId:       t.ID,
		Title:        t.Spec.Title,
		HasUnread:    hasUnread,
		Repeats:      !schedule.OneShot(t),
		Cli:          taskEffectiveCLI(st, e),
		Selected:     ss.SelectedMachineID == e.MachineID && ss.SelectedTaskID == t.ID,
		Actions:      buildTaskActions(st, e.MachineID, t, hasUnread, ss.Mutations["op:"+e.MachineID+"/"+t.ID], true),
		MenuSubtitle: taskMenuSubtitle(st, e, bounds),
	}

	var disabledNote *corev1.Text
	if name := disabledNewSessionAgentName(st, e); name != "" {
		disabledNote = text.Msg(text.KeyScheduleAgentDisabledListNote, text.Str("machine", machineName), text.Str("agent", name))
	}
	switch inbox {
	case schedule.InboxAttention:
		view.Group = corev1.ScheduleDisplayGroup_SCHEDULE_DISPLAY_GROUP_ATTENTION
		view.TimeText = schedule.RowTimeText(schedule.LastActivityMs(t), bounds)
		view.Lead = schedule.AttentionLeadText(t)
		if disabledNote != nil && strings.HasPrefix(t.Reason, "agent_disabled:") {
			view.Preview = disabledNote
		} else {
			view.Preview = schedule.ReasonText(t.Reason, true)
		}
	case schedule.InboxRunning:
		view.Group = corev1.ScheduleDisplayGroup_SCHEDULE_DISPLAY_GROUP_RUNNING
		view.TimeText = schedule.StartedRowText(run, bounds)
		if disconnected {
			view.Disconnected = true
			view.Preview = text.Msg(text.KeyListStateUnlinked)
		} else {
			view.Preview = runActivityText(st, run)
		}
		view.ActiveRun = activeRunView(st, dw, e.MachineID, run, bounds)
		if view.ActiveRun.Waiting {
			view.Group = corev1.ScheduleDisplayGroup_SCHEDULE_DISPLAY_GROUP_ATTENTION
		}
	case schedule.InboxFresh:
		view.Group = corev1.ScheduleDisplayGroup_SCHEDULE_DISPLAY_GROUP_FRESH
		ln := schedule.LatestNotification(t)
		if run != nil {
			view.TimeText = text.Msg(text.KeyScheduleRunning)
		} else {
			view.TimeText = schedule.RowTimeText(schedule.NotificationTimeMs(ln), bounds)
		}
		if ln != nil && schedule.IsStoppedRun(ln.Status) {
			view.Lead, view.Preview = schedule.StoppedRunText(ln)
		} else {
			view.Preview = schedule.RunHistoryRowText(ln)
		}
	case schedule.InboxUpcoming:
		view.Group = corev1.ScheduleDisplayGroup_SCHEDULE_DISPLAY_GROUP_UPCOMING
		view.Paused = t.Status == "paused"
		view.TimeText = schedule.NextRowText(t, bounds)
		if disabledNote != nil {
			view.Preview = disabledNote
		} else if view.Lead, view.Preview = schedule.LastResultText(t, bounds); text.IsEmpty(view.Preview) {
			view.Preview = taskDestinationText(st, t)
		}
	}

	var meta []*corev1.Text
	if run != nil && inbox != schedule.InboxRunning {
		meta = append(meta, text.Msg(text.KeyScheduleRunning))
	}
	if manyMachines {
		meta = append(meta, text.Plain(machineName))
		if !schedule.Writable(&st.World, e.MachineID) {
			meta = append(meta, text.Msg(text.KeyListStateUnlinked))
		}
	}
	view.Metadata = text.JoinLiteral(" · ", meta...)
	return view
}

func schedulesTabDot(st *State) corev1.TabDotKind {
	if st.Schedules == nil {
		return corev1.TabDotKind_TAB_DOT_KIND_NONE
	}
	entries := visibleScheduleEntries(st)
	if len(entries) == 0 {
		return corev1.TabDotKind_TAB_DOT_KIND_NONE
	}
	seen := st.Schedules.Seen
	if len(schedule.SortInbox(entries, schedule.InboxAttention, seen)) > 0 {
		return corev1.TabDotKind_TAB_DOT_KIND_WAIT
	}
	for _, e := range entries {
		if seen.HasNewResult(e.MachineID, e.Task) {
			return corev1.TabDotKind_TAB_DOT_KIND_LINK
		}
	}
	return corev1.TabDotKind_TAB_DOT_KIND_NONE
}

// BuildSchedules constructs the layout-agnostic SchedulesViewModel.
func BuildSchedules(st *State, endedLimit int) *corev1.SchedulesViewModel {
	if st == nil {
		st = NewState(nil)
	}
	ss := ensureScheduleState(st)
	bounds := scheduleBounds(st)

	if endedLimit == 0 {
		endedLimit = defaultSchedulesEndedLimit
	}

	entries := visibleScheduleEntries(st)

	stopped := schedule.SortInbox(entries, schedule.InboxAttention, ss.Seen)
	running := schedule.SortInbox(entries, schedule.InboxRunning, ss.Seen)
	fresh := schedule.SortInbox(entries, schedule.InboxFresh, ss.Seen)
	upcoming := schedule.SortInbox(entries, schedule.InboxUpcoming, ss.Seen)
	endedAll := schedule.SortInbox(entries, schedule.InboxEnded, ss.Seen)

	hasAnyNew := false
	entryMachines := make(map[string]bool)
	// The next run of any task, listed under 接下来 or not.
	var nextMs int64
	for _, e := range entries {
		hasAnyNew = hasAnyNew || ss.Seen.HasNewResult(e.MachineID, e.Task)
		entryMachines[e.MachineID] = true
		if ms := schedule.ParseRFC3339Ms(e.Task.NextRunAt); ms > 0 && schedule.GroupOf(e.Task) == schedule.GroupActive && (nextMs == 0 || ms < nextMs) {
			nextMs = ms
		}
	}

	endedShown := endedAll
	if endedLimit > 0 && len(endedAll) > endedLimit {
		endedShown = endedAll[:endedLimit]
	}

	loading := waitingForMachineList(st)
	// Whether some list of tasks is missing because the server's lists are out of reach: that there is no task is not
	// known then. The title says why, or a notice while this client is connected.
	unread := neverReadMachines(st)
	var machineErrors []*corev1.ScheduleMachineErrorView
	var anySupported, anyUsable bool
	var canCreate bool
	unlinked := st.World.Unlinked != nil && *st.World.Unlinked
	for _, m := range st.World.Machines {
		if m == nil || (ss.MachineUsable != nil && !ss.MachineUsable(m.ID)) {
			continue
		}
		anyUsable = true
		if m.Unlinked == nil && !unlinked || (m.Unlinked != nil && !*m.Unlinked) {
			canCreate = true
		}
		if !schedule.Supported(m, st.World.ClientVersion) {
			continue
		}
		anySupported = true
		snap := ss.Machines[m.ID]
		// A list read before, in this run of the app or an earlier one, stands while it is read again.
		if !scheduleListKnown(snap) {
			loading = loading || scheduleListToCome(st, m, snap)
			unread = unread || listsOutOfReach(st)
		}
		if snap != nil {
			if !text.IsEmpty(snap.ErrorText) || snap.Error != "" {
				machineErrors = append(machineErrors, &corev1.ScheduleMachineErrorView{
					MachineId:   m.ID,
					MachineName: lists.MachineName(m, m.ID),
					Error: text.Msg(text.KeyScheduleListFailed,
						text.Str("name", lists.MachineName(m, m.ID)),
						reasonArg("reason", snap.ErrorText, snap.Error),
					),
					CanRetry: schedule.Writable(&st.World, m.ID),
				})
			}
		}
	}

	var unsupportedNotice *corev1.Text
	if st.World.MachinesListed && anyUsable && !anySupported {
		unsupportedNotice = text.Msg(text.KeyScheduleUpdateRemoteAgentOnTheComputerToUseScheduled)
	}

	var offlineNotice *corev1.Text
	if st.World.Connection == lists.ConnConnected {
		seenAway := make(map[string]bool)
		var awayNames []*corev1.Text
		for _, e := range entries {
			if seenAway[e.MachineID] {
				continue
			}
			mac := findMachine(st, e.MachineID)
			if !lists.MachineReachable(mac) && !linkSettling(st, mac) {
				seenAway[e.MachineID] = true
				awayNames = append(awayNames, text.Plain(lists.MachineName(mac, e.MachineID)))
			}
		}
		if len(awayNames) > 0 {
			joined := text.Join(text.KeyCommonListSeparator, awayNames...)
			offlineNotice = text.Msg(text.KeyScheduleOfflineMachinesNotice, text.ArgText("machines", joined))
		} else if listsOutOfReach(st) && (unread || !canCreate) {
			offlineNotice = outOfReachText(st)
		}
	}

	dw := displayWorld(st)
	visibleTotal := len(stopped) + len(running) + len(fresh) + len(upcoming) + len(endedAll)
	// A run that waits for the user looks like a task that stopped, not like one at work, and comes right after those.
	var waiting []schedule.TaskEntry
	running = slices.DeleteFunc(running, func(e schedule.TaskEntry) bool {
		waits := runWaitsForUser(st, &dw, e.MachineID, schedule.ActiveRun(e.Task))
		if waits {
			waiting = append(waiting, e)
		}
		return waits
	})
	views := func(group schedule.InboxGroup, list []schedule.TaskEntry) []*corev1.ScheduleTaskItemView {
		out := make([]*corev1.ScheduleTaskItemView, 0, len(list))
		for _, e := range list {
			out = append(out, buildTaskItemView(st, &dw, e, group, len(entryMachines) > 1, bounds))
		}
		return out
	}

	var emptyHint *corev1.Text
	showEmptyHint := visibleTotal == 0 && !loading && !unread
	if showEmptyHint {
		emptyHint = text.Msg(text.KeyScheduleTellTheAgentInAConversationCheckForMe)
	}

	tiles := make([]*corev1.ScheduleTileView, 0, len(stopped)+len(waiting)+len(running)+len(fresh)+len(upcoming))
	for _, e := range stopped {
		tiles = append(tiles, buildScheduleTileView(st, &dw, e, schedule.InboxAttention, bounds))
	}
	for _, e := range slices.Concat(waiting, running) {
		tiles = append(tiles, buildScheduleTileView(st, &dw, e, schedule.InboxRunning, bounds))
	}
	for _, e := range fresh {
		tiles = append(tiles, buildScheduleTileView(st, &dw, e, schedule.InboxFresh, bounds))
	}
	var upcomingHalf []*corev1.ScheduleTileView
	var pausedCount int
	for _, e := range upcoming {
		if e.Task != nil && mapTaskStatus(e.Task.Status) == corev1.ScheduleTaskStatus_SCHEDULE_TASK_STATUS_PAUSED {
			pausedCount++
		}
		tv := buildScheduleTileView(st, &dw, e, schedule.InboxUpcoming, bounds)
		if tv.Span == corev1.ScheduleTileSpan_SCHEDULE_TILE_SPAN_FULL {
			tiles = append(tiles, tv)
		} else {
			upcomingHalf = append(upcomingHalf, tv)
		}
	}
	tiles = append(tiles, upcomingHalf...)

	subtitle, subDetails, subConnecting := buildSchedulesStatusSubtitle(
		&dw,
		st.World.LiveLoaded,
		loading,
		len(stopped),
		len(waiting),
		len(running),
		len(fresh),
		pausedCount,
		visibleTotal,
		nextMs,
		bounds,
	)
	newSchedulePrimary := dw.Connection == lists.ConnConnected && canCreate && anySupported && !loading && len(tiles) == 0

	return &corev1.SchedulesViewModel{
		AttentionCount:        int32(len(stopped)),
		HasNewResults:         hasAnyNew,
		CanCreate:             canCreate,
		Connection:            buildConnectionStatus(st),
		AnyMachineSupported:   anySupported,
		UnsupportedNotice:     unsupportedNotice,
		OfflineNotice:         offlineNotice,
		MachineErrors:         machineErrors,
		Loading:               loading,
		ShowEmptyHint:         showEmptyHint,
		EmptyHint:             emptyHint,
		Attention:             append(views(schedule.InboxAttention, stopped), views(schedule.InboxRunning, waiting)...),
		Running:               views(schedule.InboxRunning, running),
		Fresh:                 views(schedule.InboxFresh, fresh),
		Upcoming:              views(schedule.InboxUpcoming, upcoming),
		CanMarkAllRead:        len(fresh) > 1,
		Tiles:                 tiles,
		Subtitle:              subtitle,
		SubtitleDetailsAction: subDetails,
		SubtitleIsConnecting:  subConnecting,
		NewSchedulePrimary:    newSchedulePrimary,
		EndedGroups:           buildScheduleEndedGroups(st, endedShown, bounds),
	}
}

func compareStripTasks(a, b schedule.TaskEntry) int {
	xa, xb := schedule.ParseRFC3339Ms(a.Task.NextRunAt), schedule.ParseRFC3339Ms(b.Task.NextRunAt)
	if xa == 0 {
		xa = math.MaxInt64
	}
	if xb == 0 {
		xb = math.MaxInt64
	}
	if c := cmp.Compare(xa, xb); c != 0 {
		return c
	}
	if c := cmp.Compare(a.MachineID, b.MachineID); c != 0 {
		return c
	}
	return cmp.Compare(a.Task.ID, b.Task.ID)
}

// BuildScheduleSessionStrip constructs the ScheduleSessionStripViewModel for one conversation.
func BuildScheduleSessionStrip(st *State, sessionID string) *corev1.ScheduleSessionStripViewModel {
	if st == nil || sessionID == "" {
		return &corev1.ScheduleSessionStripViewModel{SessionId: sessionID}
	}
	ss := ensureScheduleState(st)
	bounds := scheduleBounds(st)

	// A run's own conversation belongs to its task until the user replies.
	ownerTask, ownerMachine := "", ""
	if s := findSessionEntry(st, sessionID); s != nil && s.Info != nil && s.Info.TaskOwned {
		ownerTask, ownerMachine = s.Info.ScheduledTaskId, s.MachineID
	}
	var matching []schedule.TaskEntry
	for _, m := range st.World.Machines {
		if m == nil || !schedule.Supported(m, st.World.ClientVersion) {
			continue
		}
		snap := ss.Machines[m.ID]
		if snap == nil {
			continue
		}
		for _, t := range snap.Tasks {
			if !schedule.Visible(t) || schedule.GroupOf(t) == schedule.GroupEnded {
				continue
			}
			if t.Spec.Target.Resumes() && t.Spec.Target.Session == sessionID || ownerTask != "" && t.ID == ownerTask && m.ID == ownerMachine {
				matching = append(matching, schedule.TaskEntry{MachineID: m.ID, Task: t})
			}
		}
	}
	if len(matching) == 0 {
		return &corev1.ScheduleSessionStripViewModel{SessionId: sessionID, Visible: false}
	}

	slices.SortFunc(matching, compareStripTasks)

	first := matching[0]
	writable := schedule.Writable(&st.World, first.MachineID)
	var stateTxt *corev1.Text
	if !writable && !linkSettling(st, findMachine(st, first.MachineID)) {
		stateTxt = text.Msg(text.KeyScheduleNotConnectedShowingThePreviousState)
	} else {
		stateTxt = schedule.NextText(first.Task, bounds)
	}

	var summaryTxt *corev1.Text
	if len(matching) == 1 {
		summaryTxt = text.Msg(text.KeyScheduleStripSingle,
			text.ArgText("frequency", schedule.FrequencyText(first.Task.Spec.Trigger, bounds)),
			text.ArgText("state", stateTxt),
		)
	} else {
		summaryTxt = text.Msg(text.KeyScheduleStripCount,
			text.Int("count", int64(len(matching))),
			text.ArgText("state", stateTxt),
		)
	}

	taskViews := make([]*corev1.ScheduleSessionStripTaskView, 0, len(matching))
	for _, e := range matching {
		taskViews = append(taskViews, &corev1.ScheduleSessionStripTaskView{
			MachineId:   e.MachineID,
			TaskId:      e.Task.ID,
			Title:       e.Task.Spec.Title,
			TimingText:  schedule.TimingText(e.Task.Spec.Trigger, bounds),
			NextRunText: schedule.NextText(e.Task, bounds),
			HasUnread:   ss.Seen.HasNewResult(e.MachineID, e.Task),
			Status:      mapTaskStatus(e.Task.Status),
		})
	}

	return &corev1.ScheduleSessionStripViewModel{
		SessionId:      sessionID,
		Visible:        true,
		Count:          int32(len(matching)),
		SummaryText:    summaryTxt,
		Tasks:          taskViews,
		MachineOffline: !writable,
	}
}

func disabledNewSessionAgent(st *State, e schedule.TaskEntry) (v1.Agent, string) {
	if st == nil || e.Task == nil || e.Task.Spec.Target.Type != "new_session" {
		return v1.Agent_AGENT_UNSPECIFIED, ""
	}
	if e.Task.Status == "completed" || e.Task.Status == "cancelled" {
		return v1.Agent_AGENT_UNSPECIFIED, ""
	}
	mac := findMachine(st, e.MachineID)
	if mac == nil || mac.Meta == nil {
		return v1.Agent_AGENT_UNSPECIFIED, ""
	}
	ag := agentByIDString(e.Task.Spec.Target.Agent)
	if lists.IsAgentDisabled(mac.Meta, ag) {
		return ag, lists.AgentInfo(ag).Name
	}
	return v1.Agent_AGENT_UNSPECIFIED, ""
}

func disabledNewSessionAgentName(st *State, e schedule.TaskEntry) string {
	_, name := disabledNewSessionAgent(st, e)
	return name
}
