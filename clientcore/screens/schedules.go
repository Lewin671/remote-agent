package screens

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/markdown"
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
	EndedExpanded     bool
	Detail            *ScheduleDetailState
	Mutations         map[string]*ScheduleMutationState
	ActiveFormKey     string
	Forms             map[string]*ScheduleFormState
	Markdown          *markdown.Cache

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
		Markdown:  markdown.NewCache(),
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

func agentIDString(a v1.Agent) string {
	return lists.AgentInfo(a).ID
}

func taskEffectiveCLI(st *State, e schedule.TaskEntry) v1.Agent {
	_, ag, _ := taskCwdAndAgent(st, e)
	return lists.EffectiveAgent(ag)
}

func findMachineInWorld(w *lists.World, machineID string) *lists.Machine {
	if w == nil || machineID == "" {
		return nil
	}
	for _, m := range w.Machines {
		if m != nil && m.ID == machineID {
			return m
		}
	}
	return nil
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
		var toggleNote *corev1.Text
		if !acc.CanToggle {
			toggleNote = baseDisabled
		}
		menu = append(menu, &corev1.ScheduleMenuItemView{
			Kind:     kind,
			Group:    0,
			Label:    lbl,
			NoteText: toggleNote,
			Enabled:  acc.CanToggle,
		})
	}
	var delNote *corev1.Text
	if !acc.CanDelete {
		delNote = baseDisabled
	}
	menu = append(menu, &corev1.ScheduleMenuItemView{
		Kind:     corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_DELETE,
		Group:    1,
		Label:    text.Msg(text.KeyScheduleDeleteTask),
		NoteText: delNote,
		Enabled:  acc.CanDelete,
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
func activeRunView(r *schedule.Run) *corev1.ScheduleActiveRunView {
	if r == nil {
		return &corev1.ScheduleActiveRunView{}
	}
	return &corev1.ScheduleActiveRunView{
		HasActive: true,
		RunId:     r.ID,
		SessionId: r.SessionID,
		FirstSeq:  r.FirstSeq(),
		Status:    mapRunStatus(r.Status),
		StatusText: text.Msg(text.KeyScheduleRunningSince,
			text.ArgTimestamp(paramTime, schedule.RunTimeMs(r), corev1.TimestampStyle_TIMESTAMP_STYLE_TIME),
		),
		CanOpenSession: r.SessionID != "",
	}
}

// runActivityText is what a run is doing now, as the session list would say it.
func runActivityText(st *State, r *schedule.Run) *corev1.Text {
	running := mapRunStatus(r.Status) == corev1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_RUNNING
	if item := lists.ItemOf(&st.World, findSessionEntry(st, r.SessionID), st.Cal); item != nil {
		row := buildSessionRow(item, lists.RowMeta{}, st.Cal, false)
		if item.NeedsAttention {
			return row.SecondLine
		}
		if running && item.PlainPreview != "" {
			return row.Preview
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
			return buildSessionRow(item, lists.RowMeta{}, st.Cal, false).SecondLine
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
	dwMac := findMachineInWorld(dw, e.MachineID)
	disconnected := !lists.MachineReachable(dwMac) || !schedule.Writable(dw, e.MachineID)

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
		Disconnected: disconnected,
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
		tile.Kind = corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_RUNNING
		tile.StatusText = runTileStatusText(st, run)
		tile.TimeText = schedule.StartedRowText(run, bounds)
		tile.ActiveRun = activeRunView(run)
	case schedule.InboxFresh:
		ln := schedule.LatestNotification(t)
		tile.Span = corev1.ScheduleTileSpan_SCHEDULE_TILE_SPAN_FULL
		tile.Kind = corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_NEW_RESULT
		tile.ShowUnreadDot = true
		tile.StatusText = text.Msg(text.KeyScheduleHasNewResult)
		tile.TimeText = schedule.RowTimeText(schedule.NotificationTimeMs(ln), bounds)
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
	a11yStatus := text.JoinLiteral(" · ", a11yParts...)
	titleTxt := text.Plain(t.Spec.Title)
	if tile.Kind == corev1.ScheduleTileKind_SCHEDULE_TILE_KIND_STOPPED {
		tile.A11YLabel = text.Msg(text.KeyHomeTileA11YWaiting, text.ArgText("title", titleTxt), text.ArgText("status", a11yStatus))
	} else {
		tile.A11YLabel = text.Msg(text.KeyHomeTileA11Y, text.ArgText("title", titleTxt), text.ArgText("status", a11yStatus))
	}
	return tile
}

func formatScheduleEndedGroupTime(ms int64, g *lists.EndedGroup, cal lists.Calendar) *corev1.Text {
	if ms <= 0 {
		return nil
	}
	if g != nil {
		switch g.Kind {
		case lists.GroupToday, lists.GroupYesterday, lists.GroupWeek:
			return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_TIME)
		}
	}
	year, _, ok := lists.MonthFor(ms, cal)
	if ok && (cal.NowYear == 0 || year == cal.NowYear) {
		return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_MONTH_DAY)
	}
	return text.Time(ms, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE)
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
			TimeText:     formatScheduleEndedGroupTime(ms, &g, st.Cal),
			Selected:     ss.SelectedMachineID == e.MachineID && ss.SelectedTaskID == t.ID,
			Repeats:      !schedule.OneShot(t),
			Actions:      buildTaskActions(st, e.MachineID, t, hasUnread, ss.Mutations["op:"+e.MachineID+"/"+t.ID], true),
			MenuSubtitle: taskMenuSubtitle(st, e, bounds),
		})
	}
	return groups
}

func buildSchedulesStatusSubtitle(
	dw *lists.World,
	liveLoaded, loading bool,
	stoppedCount, runningCount, freshCount, pausedCount, visibleTotal int,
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
		return text.Msg(text.KeyScheduleNoScheduledTasksYet), false, false
	}
	switch {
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
	e schedule.TaskEntry,
	inbox schedule.InboxGroup,
	manyMachines bool,
	bounds schedule.CalendarBounds,
) *corev1.ScheduleTaskItemView {
	ss := st.Schedules
	t := e.Task
	hasUnread := ss.Seen.HasNewResult(e.MachineID, t)
	machineName := lists.MachineName(findMachine(st, e.MachineID), e.MachineID)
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
		view.Preview = runActivityText(st, run)
		view.ActiveRun = activeRunView(run)
	case schedule.InboxFresh:
		view.Group = corev1.ScheduleDisplayGroup_SCHEDULE_DISPLAY_GROUP_FRESH
		ln := schedule.LatestNotification(t)
		view.TimeText = schedule.RowTimeText(schedule.NotificationTimeMs(ln), bounds)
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
	case schedule.InboxEnded:
		view.Group = corev1.ScheduleDisplayGroup_SCHEDULE_DISPLAY_GROUP_ENDED
		view.TimeText = schedule.RowTimeText(schedule.LastActivityMs(t), bounds)
	}

	if inbox != schedule.InboxEnded {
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
	}
	return view
}

func sessionsTabDot(st *State) corev1.TabDotKind {
	if st == nil {
		return corev1.TabDotKind_TAB_DOT_KIND_NONE
	}
	dw := displayWorld(st)
	for _, s := range dw.Sessions {
		if lists.NeedsAttention(s) {
			return corev1.TabDotKind_TAB_DOT_KIND_WAIT
		}
	}
	return corev1.TabDotKind_TAB_DOT_KIND_NONE
}

func schedulesTabDot(st *State) corev1.TabDotKind {
	if st == nil || st.Schedules == nil {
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
		if snap == nil || snap.Loading || (snap.CacheReading && !snap.HasFetchedOnce && !snap.Live && len(snap.Tasks) == 0) {
			loading = true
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
			if !lists.MachineReachable(mac) {
				seenAway[e.MachineID] = true
				awayNames = append(awayNames, text.Plain(lists.MachineName(mac, e.MachineID)))
			}
		}
		if len(awayNames) > 0 {
			joined := text.Join(text.KeyCommonListSeparator, awayNames...)
			offlineNotice = text.Msg(text.KeyScheduleOfflineMachinesNotice, text.ArgText("machines", joined))
		}
	}

	visibleTotal := len(stopped) + len(running) + len(fresh) + len(upcoming) + len(endedAll)
	headline := &corev1.ScheduleHeadlineView{}
	switch {
	case visibleTotal == 0:
		headline.Kind = corev1.ScheduleHeadlineKind_SCHEDULE_HEADLINE_KIND_EMPTY
		if loading {
			headline.Title = text.Msg(text.KeyScheduleReadingTasks)
		} else {
			headline.Title = text.Msg(text.KeyScheduleNoScheduledTasksYet)
		}
	case len(stopped) > 0:
		headline.Kind = corev1.ScheduleHeadlineKind_SCHEDULE_HEADLINE_KIND_STOPPED
		headline.HighlightCount = int32(len(stopped))
		headline.Title = text.Msg(text.KeyScheduleStoppedCount,
			text.Int("count", int64(len(stopped))),
			text.Str("total", strconv.Itoa(len(stopped))),
		)
		if len(fresh) > 0 {
			headline.Sub = text.Msg(text.KeyScheduleMoreNewResults, text.Int("count", int64(len(fresh))))
		}
	case len(fresh) > 0:
		headline.Kind = corev1.ScheduleHeadlineKind_SCHEDULE_HEADLINE_KIND_NEW_RESULTS
		headline.Title = text.Msg(text.KeyScheduleNewResults, text.Int("count", int64(len(fresh))))
	default:
		headline.Kind = corev1.ScheduleHeadlineKind_SCHEDULE_HEADLINE_KIND_NO_NEW_RESULTS
		headline.Title = text.Msg(text.KeyScheduleNoNewResults)
	}
	if visibleTotal > 0 && len(stopped) == 0 && nextMs > 0 {
		headline.Sub = text.Msg(text.KeyScheduleNextOneAt, text.ArgText("time", schedule.NextTimeText(nextMs, bounds)))
	}

	views := func(group schedule.InboxGroup, list []schedule.TaskEntry) []*corev1.ScheduleTaskItemView {
		out := make([]*corev1.ScheduleTaskItemView, 0, len(list))
		for _, e := range list {
			out = append(out, buildTaskItemView(st, e, group, len(entryMachines) > 1, bounds))
		}
		return out
	}

	var emptyHint *corev1.Text
	showEmptyHint := visibleTotal == 0 && !loading
	if showEmptyHint {
		emptyHint = text.Msg(text.KeyScheduleTellTheAgentInAConversationCheckForMe)
	}

	var endedLabel *corev1.Text
	if len(endedAll) > 0 {
		endedLabel = text.Msg(text.KeyScheduleEndedCount, text.Int("count", int64(len(endedAll))))
	}

	schedDot := corev1.TabDotKind_TAB_DOT_KIND_NONE
	if len(stopped) > 0 {
		schedDot = corev1.TabDotKind_TAB_DOT_KIND_WAIT
	} else if hasAnyNew {
		schedDot = corev1.TabDotKind_TAB_DOT_KIND_LINK
	}

	dw := displayWorld(st)
	tiles := make([]*corev1.ScheduleTileView, 0, len(stopped)+len(running)+len(fresh)+len(upcoming))
	for _, e := range stopped {
		tiles = append(tiles, buildScheduleTileView(st, &dw, e, schedule.InboxAttention, bounds))
	}
	for _, e := range running {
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
		Headline:              headline,
		AnyMachineSupported:   anySupported,
		UnsupportedNotice:     unsupportedNotice,
		OfflineNotice:         offlineNotice,
		MachineErrors:         machineErrors,
		Loading:               loading,
		ShowEmptyHint:         showEmptyHint,
		EmptyHint:             emptyHint,
		Attention:             views(schedule.InboxAttention, stopped),
		Running:               views(schedule.InboxRunning, running),
		Fresh:                 views(schedule.InboxFresh, fresh),
		Upcoming:              views(schedule.InboxUpcoming, upcoming),
		Ended:                 views(schedule.InboxEnded, endedShown),
		TotalEnded:            int32(len(endedAll)),
		EndedExpanded:         ss.EndedExpanded,
		EndedLabel:            endedLabel,
		CanMarkAllRead:        len(fresh) > 1,
		InitialLoaded:         st.World.MachinesListed || st.World.SessionsListed || st.World.PrefsLoaded,
		SessionsTabDot:        sessionsTabDot(st),
		SchedulesTabDot:       schedDot,
		Tiles:                 tiles,
		Subtitle:              subtitle,
		SubtitleDetailsAction: subDetails,
		SubtitleIsConnecting:  subConnecting,
		NewSchedulePrimary:    newSchedulePrimary,
		EndedGroups:           buildScheduleEndedGroups(st, endedShown, bounds),
	}
}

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
		stillLoading := (mac == nil && waitingForMachineList(st)) ||
			(mac != nil && supported && snap == nil) ||
			(snap != nil && (snap.Loading || (snap.CacheReading && !snap.HasFetchedOnce && !snap.Live)))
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
	if !writable {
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
	activeView := activeRunView(active)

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
		Mutation:             mutationView(mut, false),
		Attention:            attView,
		ActiveRun:            activeView,
		ResultCard:           resultCard,
		EarlierGroups:        groupViews,
		TotalEarlierRuns:     int32(len(earlier)),
		HasMoreEarlierRuns:   hasMoreEarlier,
		ShowAllRuns:          showAllRuns,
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
		RunOnceFooter:        text.Msg(text.KeyScheduleAndroidRunOnceNowDoesNotCountTowardAutomaticRunsOr),
		Takeover:             mapTakeoverView(task),
		Actions:              actions,
		MenuSubtitle:         taskMenuSubtitle(st, entry, bounds),
		InitialLoaded:        st.World.MachinesListed || st.World.SessionsListed || st.World.PrefsLoaded,
		Repeats:              !schedule.OneShot(task),
		Stopped:              isStopped,
		StoppedLead:          stoppedLead,
		DetailSubtitleRest:   detailSubtitleRest,
		Cli:                  taskEffectiveCLI(st, entry),
	}
}

func buildTimingDraftView(form *ScheduleFormState, editable, busy bool) *corev1.ScheduleTimingDraftView {
	d := form.Timing
	var intervalHint *corev1.Text
	if d.Kind == schedule.TimingInterval {
		intervalHint = text.Msg(text.KeyScheduleTheFirstRunIsAfterAFullIntervalTo)
	}
	weekdays := make([]int32, 0, len(d.Weekdays))
	for _, wd := range d.Weekdays {
		weekdays = append(weekdays, int32(wd))
	}
	doneEnabled := editable && (d.Kind != schedule.TimingWeekly || len(d.Weekdays) > 0)
	isEditTiming := form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TIMING
	doneLabel := text.Msg(text.KeyCommonDone)
	if isEditTiming && busy {
		doneLabel = text.Msg(text.KeyScheduleAndroidSaving)
	}
	showJitter := d.Kind == schedule.TimingDaily || d.Kind == schedule.TimingWeekly
	var jitterLabel, jitterHint *corev1.Text
	var jitterOptions []*corev1.ScheduleJitterOptionView
	if showJitter {
		jitterLabel = text.Msg(text.KeyScheduleJitterLabel)
		jitterHint = text.Msg(text.KeyScheduleJitterHint)
		selected := d.JitterMinutes
		if selected < 0 {
			selected = 0
		}
		mins := schedule.JitterOptionMinutes(selected)
		jitterOptions = make([]*corev1.ScheduleJitterOptionView, 0, len(mins))
		for _, m := range mins {
			var lbl *corev1.Text
			if m == 0 {
				lbl = text.Msg(text.KeyScheduleJitterNone)
			} else {
				lbl = text.Msg(text.KeyScheduleJitterWithinMinutes, text.Int("count", m))
			}
			jitterOptions = append(jitterOptions, &corev1.ScheduleJitterOptionView{
				Minutes:  m,
				Label:    lbl,
				Selected: m == selected,
			})
		}
	}
	untilDefaultTime, untilDefaultSec := d.DefaultUntilWall()
	return &corev1.ScheduleTimingDraftView{
		Kind:               mapTimingKindProto(d.Kind),
		Date:               d.Date,
		Time:               d.Time,
		Zone:               d.Zone,
		Workdays:           d.Workdays,
		Weekdays:           weekdays,
		Interval:           d.Interval,
		Unit:               mapIntervalUnitProto(d.Unit),
		End:                mapTimingEndProto(d.End),
		Count:              d.Count,
		UntilDate:          d.UntilDate,
		UntilMs:            d.UntilMs,
		ShowIntervalHint:   d.Kind == schedule.TimingInterval,
		IntervalHint:       intervalHint,
		TimingError:        form.TimingError,
		TimingDoneEnabled:  doneEnabled,
		ShowJitter:         showJitter,
		JitterOptions:      jitterOptions,
		JitterLabel:        jitterLabel,
		JitterHint:         jitterHint,
		AtMs:               d.AtMs,
		TimingRevision:     form.TimingRevision,
		ShowTimezone:       d.NeedsZone(),
		Dirty:              !d.EqualDraft(form.TimingBaseline),
		ShowMutation:       isEditTiming,
		DoneLabel:          doneLabel,
		AppliedSeq:         form.TimingAppliedSeq,
		UntilDefaultTime:   untilDefaultTime,
		UntilDefaultSecond: untilDefaultSec,
	}
}

// BuildScheduleForm constructs the ScheduleFormViewModel for create or edit drafts.
func BuildScheduleForm(st *State, formKey string) *corev1.ScheduleFormViewModel {
	if st == nil {
		st = NewState(nil)
	}
	ss := ensureScheduleState(st)
	bounds := scheduleBounds(st)

	key := formKey
	if key == "" {
		key = ss.ActiveFormKey
	}
	form := ss.Forms[key]
	if form == nil {
		return &corev1.ScheduleFormViewModel{
			FormKey: key,
			Open:    false,
		}
	}

	isCreate := form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW ||
		form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION
	isSessionCreate := form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION
	isNewSessionConfig := form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW ||
		form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TARGET ||
		form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_MODE

	mutKey := "form:" + form.FormKey
	if !isCreate && form.MachineID != "" && form.TaskID != "" {
		mutKey = "op:" + form.MachineID + "/" + form.TaskID
	}
	mut := ss.Mutations[mutKey]
	var busy, frozen bool
	if mut != nil {
		busy = mut.Busy
		frozen = mut.Frozen
	}
	editable := !busy && !frozen

	msgValid := schedule.MessageValid(form.Message)
	msgTooLong := len(form.Message) > schedule.MessageMaxBytes
	var msgErr *corev1.Text
	if msgTooLong {
		msgErr = text.Msg(text.KeyScheduleTooLongMaximum32Kb)
	}
	autoTitle := schedule.ResolveName("", form.Message)
	var titlePH *corev1.Text
	if strings.TrimSpace(form.Message) == "" {
		titlePH = text.Msg(text.KeyScheduleLeaveBlankToUseTheMessageSFirstSentence)
	} else {
		titlePH = text.Msg(text.KeyScheduleIfBlankUses, text.Str("value", autoTitle))
	}

	// Project & Machine & Agent & Model & Mode resolution.
	projRes := lists.BuildProjects(&st.World, "", st.RememberedScope, st.RememberedScopeToken, nil, st.Scope)
	var projChoices []*corev1.ScheduleProjectOptionView
	for _, p := range projRes.Listed {
		if p == nil || p.Hidden {
			continue
		}
		pn := text.Plain(p.Name)
		if p.Name == "" {
			pn = text.Msg(text.KeyProjectsUnknown)
		}
		projChoices = append(projChoices, &corev1.ScheduleProjectOptionView{
			ProjectKey: p.Key,
			Name:       pn,
			ShortPath:  p.ShortPath,
			Selected:   p.Key == form.ProjectKey,
		})
	}

	var projectNameTxt *corev1.Text
	if form.ProjectKey != "" {
		if pn := lists.ProjectName(form.ProjectKey); pn != "" {
			projectNameTxt = text.Plain(pn)
		} else {
			projectNameTxt = text.Plain(form.ProjectKey)
		}
	} else {
		projectNameTxt = text.Msg(text.KeyScheduleAndroidChooseAProject)
	}

	cfg := form.Config
	effMachineID := form.MachineID
	if effMachineID == "" {
		effMachineID = cfg.MachineID
	}
	if isSessionCreate {
		if s := findSessionEntry(st, form.SessionID); s != nil {
			effMachineID = s.MachineID
		}
	}

	var startSettled = true
	if form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW && form.ProjectKey != "" {
		var pickMac string
		if form.MachineChosen || form.ConfigChosen {
			pickMac = cfg.MachineID
		}
		var pickAgent v1.Agent
		if form.AgentOverride != v1.Agent_AGENT_UNSPECIFIED {
			pickAgent = form.AgentOverride
		} else if form.ConfigChosen {
			pickAgent = cfg.Agent
		}
		res := lists.ResolveProjectStart(&st.World, form.ProjectKey, pickMac, pickAgent, nil, false)
		startSettled = res.Settled
		if !form.ConfigInitialized && res.Found {
			cfg = res.Config
			cfg.Agent = lists.EffectiveAgent(cfg.Agent)
			effMachineID = cfg.MachineID
		}
	}
	cfg.Agent = lists.EffectiveAgent(cfg.Agent)

	mac := findMachine(st, effMachineID)
	machineName := lists.MachineName(mac, effMachineID)
	var mMeta *v1.MachineMeta
	if mac != nil {
		mMeta = mac.Meta
	}
	installedAgents := lists.MachineAgents(mMeta)

	// Machine choices.
	lockMachine := !isCreate || isSessionCreate
	machineChoices := make([]*corev1.ScheduleMachineOptionView, 0, len(st.World.Machines))
	for _, m := range st.World.Machines {
		if m == nil {
			continue
		}
		sup := schedule.Supported(m, st.World.ClientVersion)
		onl := lists.MachineReachable(m)
		var note *corev1.Text
		if !sup {
			note = text.Msg(text.KeyScheduleUpdateRemoteAgentOnThisComputerToUseScheduled)
		} else if !onl {
			note = text.Msg(text.KeyScheduleTheComputerIsOfflineConnectToCreateTasks)
		}
		machineChoices = append(machineChoices, &corev1.ScheduleMachineOptionView{
			MachineId: m.ID,
			Name:      lists.MachineName(m, m.ID),
			Online:    onl,
			Supported: sup,
			Selected:  m.ID == effMachineID,
			Note:      note,
		})
	}

	agentOpts := make([]*corev1.AgentOptionView, 0, len(installedAgents))
	for _, a := range installedAgents {
		agentOpts = append(agentOpts, &corev1.AgentOptionView{
			Agent:       a,
			DisplayName: lists.AgentInfo(a).Name,
			Installed:   true,
			Selected:    a == cfg.Agent,
		})
	}

	modelsEntry := st.MachineModels[MachineAgentKey{MachineID: effMachineID, Agent: cfg.Agent}]
	settingsEntry := st.MachineSettings[effMachineID]
	var modelsResp *v1.ListModelsResponse
	var hasModels, modelsLoading bool
	var modelsErrTxt *corev1.Text
	if modelsEntry != nil {
		modelsResp = modelsEntry.Response
		hasModels = modelsEntry.Loaded && modelsResp != nil
		modelsLoading = modelsEntry.Loading
		modelsErrTxt = modelsEntry.ErrorText
		if text.IsEmpty(modelsErrTxt) && modelsEntry.Error != "" {
			modelsErrTxt = text.Plain(modelsEntry.Error)
		}
	}
	var daemonSettings *v1.DaemonSettings
	if settingsEntry != nil && settingsEntry.Loaded {
		daemonSettings = settingsEntry.Settings
	}
	var modelList []*v1.ModelInfo
	if hasModels {
		modelList = modelsResp.Models
	}
	efforts, selectedEffort := lists.EffortChoices(cfg, modelsResp, daemonSettings)
	pickedModel := lists.ProjectModel(cfg, modelsResp, daemonSettings)
	machineDefOrch := lists.DefaultsFor(daemonSettings, cfg.Agent).Orchestrator
	pickedIsOrch := lists.IsOrchestratorModel(pickedModel)
	var orchPanel *corev1.OrchestratorPanelView
	orchestratorSummary := ""
	if pickedIsOrch {
		orchPanel = buildOrchestratorPanelView(pickedModel.Orchestrator, cfg.Orchestrator, machineDefOrch, cfg.Model)
		orchestratorSummary = lists.FormatOrchestratorSummary(pickedModel.Orchestrator, cfg.Orchestrator, machineDefOrch, cfg.Model)
	}

	defaultSlug := lists.DefaultsFor(daemonSettings, cfg.Agent).Model
	if defaultSlug == "" && modelsResp != nil {
		defaultSlug = modelsResp.DefaultModel
	}
	defaultModelName := lists.ModelLabel(modelList, hasModels, defaultSlug, cfg.Agent)
	var defaultModelLabel *corev1.Text
	if defaultModelName != "" {
		defaultModelLabel = text.Msg(text.KeyModelsDefaultNamed, text.Str("model", defaultModelName))
	} else {
		defaultModelLabel = text.Msg(text.KeyModelsDefault)
	}
	var modelLabel *corev1.Text
	if cfg.Model == "" {
		modelLabel = text.Msg(text.KeyModelsDefault)
	} else {
		modelLabel = text.Plain(lists.ModelLabel(modelList, hasModels, cfg.Model, cfg.Agent))
	}
	modelOpts := make([]*corev1.ModelOptionView, 0, len(modelList))
	for _, mi := range modelList {
		if mi == nil || mi.Slug == "" {
			continue
		}
		var fixedNote *corev1.Text
		if len(mi.Efforts) == 1 && mi.Efforts[0] != "" {
			fixedNote = text.Msg(text.KeyModelsFixedEffort, text.Str("effort", mi.Efforts[0]))
		}
		dispName := mi.DisplayName
		if dispName == "" {
			dispName = lists.AgentModelLabel(cfg.Agent, mi.Slug)
		}
		checked := cfg.Model != "" && (mi.Slug == cfg.Model || (lists.IsOrchestratorModel(mi) && lists.IsOrchestratorSlug(cfg.Model)))
		trailingHint := ""
		if lists.IsOrchestratorModel(mi) && !pickedIsOrch {
			trailingHint = lists.FormatOrchestratorSummary(mi.Orchestrator, nil, machineDefOrch, mi.Slug)
		}
		modelOpts = append(modelOpts, &corev1.ModelOptionView{
			Slug:            mi.Slug,
			DisplayName:     dispName,
			FixedEffortNote: fixedNote,
			Checked:         checked,
			TrailingHint:    trailingHint,
		})
	}
	markFoldedModelOptions(modelList, modelOpts)
	hasMoreModels := false
	for _, o := range modelOpts {
		if o != nil && o.HiddenWhenFolded {
			hasMoreModels = true
			break
		}
	}

	panelEnabled := editable && (len(modelList) > 0 || !modelsLoading)
	if modelsLoading {
		modelsErrTxt = nil
	}
	panelState := corev1.NewSessionModelPanelState_NEW_SESSION_MODEL_PANEL_STATE_READY
	var panelLoadingTxt *corev1.Text
	switch {
	case modelsLoading && len(modelOpts) == 0:
		panelState = corev1.NewSessionModelPanelState_NEW_SESSION_MODEL_PANEL_STATE_LOADING
		if machineName != "" {
			panelLoadingTxt = text.Msg(text.KeyModelsReadingMachine, text.Str("name", machineName))
		} else {
			panelLoadingTxt = text.Msg(text.KeyNewSessionReadingSettings)
		}
	case !modelsLoading && !text.IsEmpty(modelsErrTxt) && len(modelOpts) == 0:
		panelState = corev1.NewSessionModelPanelState_NEW_SESSION_MODEL_PANEL_STATE_ERROR
	}
	var panelEfforts []string
	var effortNote *corev1.Text
	if len(efforts) > 1 {
		panelEfforts = efforts
	} else if len(efforts) == 1 {
		effortNote = text.Msg(text.KeyModelsFixedEffort, text.Str("effort", efforts[0]))
	}
	modelPanel := &corev1.ScheduleModelPanelView{
		ModelsError:         modelsErrTxt,
		DefaultModelLabel:   defaultModelLabel,
		DefaultModelChecked: cfg.Model == "",
		Models:              modelOpts,
		EffortChoices:       panelEfforts,
		SelectedEffort:      selectedEffort,
		PanelEnabled:        panelEnabled,
		HasMoreModels:       hasMoreModels,
		PanelState:          panelState,
		LoadingText:         panelLoadingTxt,
		EffortNote:          effortNote,
		Orchestrator:        orchPanel,
	}

	dm := lists.DefaultModeOf(mac, cfg.Agent)
	effectiveMode := cfg.Mode
	if effectiveMode == v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED {
		effectiveMode = dm.Mode
	}
	planBlocked := isNewSessionConfig && effectiveMode == v1.ApprovalMode_APPROVAL_MODE_PLAN
	modeMissing := isNewSessionConfig && effectiveMode == v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED

	var modeLabel *corev1.Text
	if effectiveMode != v1.ApprovalMode_APPROVAL_MODE_UNSPECIFIED {
		modeLabel = modeNameText(effectiveMode)
	}
	if text.IsEmpty(modeLabel) {
		modeLabel = text.Msg(text.KeyScheduleSelectPermissions)
	}
	modeChoices := []*corev1.ScheduleModeOptionView{
		{
			Mode:     v1.ApprovalMode_APPROVAL_MODE_ASK,
			Label:    text.Msg(text.KeyModesAsk),
			Selected: effectiveMode == v1.ApprovalMode_APPROVAL_MODE_ASK,
			Enabled:  true,
		},
		{
			Mode:     v1.ApprovalMode_APPROVAL_MODE_AUTO,
			Label:    text.Msg(text.KeyModesAuto),
			Selected: effectiveMode == v1.ApprovalMode_APPROVAL_MODE_AUTO,
			Enabled:  true,
		},
		{
			Mode:     v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS,
			Label:    text.Msg(text.KeyModesFullAccess),
			IsDanger: true,
			Selected: effectiveMode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS,
			Enabled:  true,
		},
		{
			Mode:           v1.ApprovalMode_APPROVAL_MODE_PLAN,
			Label:          text.Msg(text.KeyModesPlan),
			Selected:       effectiveMode == v1.ApprovalMode_APPROVAL_MODE_PLAN,
			Enabled:        false,
			DisabledReason: text.Msg(text.KeySchedulePlanModeCannotCreateExecutionTasksChooseOtherPermissions),
		},
	}

	// Notices & submit readiness.
	supported := schedule.Supported(mac, st.World.ClientVersion)
	writable := schedule.Writable(&st.World, effMachineID)

	var notices []*corev1.ScheduleFormNoticeView
	if effMachineID != "" && !supported {
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Kind:     corev1.ScheduleFormNoticeKind_SCHEDULE_FORM_NOTICE_KIND_UNSUPPORTED_MACHINE,
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_WARN,
			Text:     text.Msg(text.KeyScheduleUpdateRemoteAgentOnThisComputerToUseScheduled),
		})
	} else if effMachineID != "" && !writable {
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Kind:     corev1.ScheduleFormNoticeKind_SCHEDULE_FORM_NOTICE_KIND_MACHINE_OFFLINE,
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_WARN,
			Text:     text.Msg(text.KeyScheduleTheComputerIsOfflineConnectToCreateTasks),
		})
	}
	if isNewSessionConfig && !startSettled {
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Kind:     corev1.ScheduleFormNoticeKind_SCHEDULE_FORM_NOTICE_KIND_READING_PREVIOUS,
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_INFO,
			Text:     text.Msg(text.KeyNewSessionReadingPrevious),
		})
	}
	if planBlocked {
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Kind:     corev1.ScheduleFormNoticeKind_SCHEDULE_FORM_NOTICE_KIND_PLAN_MODE_BLOCKED,
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_WARN,
			Text:     text.Msg(text.KeySchedulePlanModeCannotCreateExecutionTasksChooseOtherPermissions),
		})
	}
	if modeMissing && form.ProjectKey != "" {
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Kind:     corev1.ScheduleFormNoticeKind_SCHEDULE_FORM_NOTICE_KIND_MODE_REQUIRED,
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_INFO,
			Text:     text.Msg(text.KeyScheduleSelectExplicitPermissionsBeforeCreatingAScheduledTask),
		})
	}
	if isSessionCreate && form.Trigger.Type == "interval" {
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Kind:     corev1.ScheduleFormNoticeKind_SCHEDULE_FORM_NOTICE_KIND_INTERVAL_HINT,
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_INFO,
			Text:     text.Msg(text.KeyScheduleTheFirstRunIsAfterAFullIntervalTo),
		})
	}
	if isCreate {
		hint := text.Msg(text.KeyScheduleEachRunOpensANewConversationGroupedUnderThisSchedules)
		if isSessionCreate {
			hint = text.Msg(text.KeyScheduleMessagesWillGoToTheCurrentConversationAndWait)
		}
		notices = append(notices, &corev1.ScheduleFormNoticeView{
			Kind:     corev1.ScheduleFormNoticeKind_SCHEDULE_FORM_NOTICE_KIND_TARGET_INFO_HINT,
			Severity: corev1.ScheduleFormNoticeSeverity_SCHEDULE_FORM_NOTICE_SEVERITY_INFO,
			Text:     hint,
		})
	}

	canSubmit := true
	var disabledReason *corev1.Text
	switch {
	case busy:
		canSubmit = false
		disabledReason = text.Msg(text.KeyScheduleReadOnlyBusy)
	case mut != nil && mut.Expired:
		canSubmit = false
		disabledReason = text.Msg(text.KeyErrorsThePreviousOperationSOutcomeIsStillUnknownReload)
	case !writable && !frozen:
		canSubmit = false
		disabledReason = offlineOrUnsupportedReason(st, effMachineID)
	case (form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW ||
		form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_FOR_SESSION ||
		form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_MESSAGE) && !msgValid && form.FrozenSpec == nil:
		canSubmit = false
		if msgTooLong {
			disabledReason = msgErr
		} else {
			disabledReason = text.Msg(text.KeyScheduleMessageRequired)
		}
	case isNewSessionConfig && form.ProjectKey == "":
		canSubmit = false
		disabledReason = text.Msg(text.KeyScheduleProjectRequired)
	case isNewSessionConfig && planBlocked:
		canSubmit = false
		disabledReason = text.Msg(text.KeySchedulePlanModeCannotCreateExecutionTasksChooseOtherPermissions)
	case isNewSessionConfig && modeMissing:
		canSubmit = false
		disabledReason = text.Msg(text.KeyScheduleSelectExplicitPermissionsBeforeCreatingAScheduledTask)
	case form.Mode == corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW && !startSettled && !form.ConfigChosen:
		canSubmit = false
		disabledReason = text.Msg(text.KeyNewSessionReadingPrevious)
	case !isCreate && form.BaseTask != nil && form.BaseTask.Active != nil &&
		form.Mode != corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_RENAME:
		canSubmit = false
		disabledReason = text.Msg(text.KeyScheduleReadOnlyActiveRun)
	}

	var submitLabel *corev1.Text
	if isCreate {
		switch {
		case busy:
			submitLabel = text.Msg(text.KeyScheduleCreating)
		case frozen:
			submitLabel = text.Msg(text.KeyScheduleRetryCreation)
		default:
			submitLabel = text.Msg(text.KeyScheduleCreate)
		}
	} else {
		switch {
		case busy:
			submitLabel = text.Msg(text.KeyScheduleAndroidSaving)
		case frozen:
			submitLabel = text.Msg(text.KeyScheduleRetrySameRequest)
		default:
			submitLabel = text.Msg(text.KeyCommonSave)
		}
	}

	var locationTxt *corev1.Text
	if isNewSessionConfig && form.ProjectKey != "" {
		pn := lists.ProjectName(form.ProjectKey)
		aName := lists.AgentInfo(cfg.Agent).Name
		multiMach := len(st.World.Machines) > 1
		multiCLI := len(installedAgents) > 1
		switch {
		case multiMach && multiCLI:
			locationTxt = text.Msg(text.KeyNewSessionLocationMachineCli, text.Str("machine", machineName), text.Str("project", pn), text.Str("cli", aName))
		case multiMach:
			locationTxt = text.Msg(text.KeyNewSessionLocationMachine, text.Str("machine", machineName), text.Str("project", pn))
		case multiCLI:
			locationTxt = text.Msg(text.KeyNewSessionLocationCli, text.Str("project", pn), text.Str("cli", aName))
		default:
			locationTxt = text.Msg(text.KeyNewSessionLocation, text.Str("project", pn))
		}
	}

	requiresFullAccess := isNewSessionConfig && effectiveMode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS && !frozen
	var fullConfirmTitle, fullConfirmBody, fullConfirmAction *corev1.Text
	if requiresFullAccess {
		fullConfirmTitle = text.Msg(text.KeyScheduleRunWithFullAccess)
		if isCreate {
			fullConfirmBody = text.Msg(text.KeyScheduleNoApprovalIsRequiredForAnyOperationWheneverThis)
		} else {
			fullConfirmBody = text.Msg(text.KeyScheduleNoApprovalWillBeRequiredForFutureRunsExisting)
		}
		fullConfirmAction = text.Msg(text.KeyModesFullAccess)
	}

	hasUnsaved := form.Dirty
	switch form.Mode {
	case corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_MESSAGE:
		if form.BaseTask != nil {
			hasUnsaved = form.Message != form.BaseTask.Spec.Message
		}
	case corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_RENAME:
		if form.BaseTask != nil {
			_, hasUnsaved = schedule.RenamedSpec(form.BaseTask, form.Title)
		}
	case corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TIMING:
		hasUnsaved = !form.Timing.EqualDraft(form.TimingBaseline)
	}

	return &corev1.ScheduleFormViewModel{
		FormKey:                   form.FormKey,
		Mode:                      form.Mode,
		Open:                      form.Open,
		MachineId:                 effMachineID,
		TaskId:                    form.TaskID,
		SessionId:                 form.SessionID,
		ProjectKey:                form.ProjectKey,
		LockMachine:               lockMachine,
		Message:                   form.Message,
		MessageTooLong:            msgTooLong,
		MessageError:              msgErr,
		Title:                     form.Title,
		TitlePlaceholder:          titlePH,
		AutoTitle:                 autoTitle,
		NotifyOnFinish:            form.NotifyOnFinish,
		TimingSummary:             schedule.TimingText(form.Trigger, bounds),
		Timing:                    buildTimingDraftView(form, editable, busy),
		ProjectName:               projectNameTxt,
		HasProject:                form.ProjectKey != "",
		ProjectChoices:            projChoices,
		MachineName:               machineName,
		MachineSelectable:         !lockMachine && len(st.World.Machines) > 1,
		MachineChoices:            machineChoices,
		Agent:                     cfg.Agent,
		AgentName:                 lists.AgentInfo(cfg.Agent).Name,
		AvailableAgents:           agentOpts,
		Model:                     cfg.Model,
		Effort:                    selectedEffort,
		ModelLabel:                modelLabel,
		EffortLabel:               selectedEffort,
		OrchestratorSummary:       orchestratorSummary,
		ModelPanel:                modelPanel,
		ApprovalMode:              effectiveMode,
		ApprovalModeLabel:         modeLabel,
		ApprovalModeIsDanger:      effectiveMode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS,
		ModeChoices:               modeChoices,
		RequiresFullAccessConfirm: requiresFullAccess,
		LocationText:              locationTxt,
		Editable:                  editable,
		CanSubmit:                 canSubmit,
		SubmitLabel:               submitLabel,
		SubmitDisabledReason:      disabledReason,
		HasUnsavedChanges:         hasUnsaved,
		Notices:                   notices,
		Mutation:                  mutationView(mut, isCreate),
		FullAccessConfirmTitle:    fullConfirmTitle,
		FullAccessConfirmBody:     fullConfirmBody,
		FullAccessConfirmAction:   fullConfirmAction,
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
	if !writable {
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
