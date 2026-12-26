package screens

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/connquality"
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/machine"
	"github.com/Lewin671/remote-agent/clientcore/domain/quota"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

// MachineSettingsExtra holds per-machine transient and UI-owned settings state in Core.
type MachineSettingsExtra struct {
	ImageStorage                                                           *v1.ImageStorageUsage
	SavePending, SaveUnknown, CleaningImages, ToggleFailed                 bool
	ActiveSaveReqID                                                        string
	SaveError, ToggleBanner, DirectPrefErr                                 *corev1.Text
	ToggleSaving, TogglePendingValue                                       map[v1.Agent]bool
	ActiveToggleReqID                                                      map[v1.Agent]string
	ToggleBaseRevision, DirectPrefOp                                       uint64
	DirectOpen, DirectTrying, DirectCooldown, DirectWasDiag, DirectPrevTry bool
	DirectPoll, DirectPrefCommitted                                        bool
}

// PushPrefTriplet records the committed/target notification category toggles.
type PushPrefTriplet struct {
	Attention bool
	TurnEnded bool
	Scheduled bool
}

// NotificationPrefs holds client-local notification preferences and push registration state.
type NotificationPrefs struct {
	Supported       bool
	Permission      corev1.NotificationPermissionState
	PushState       corev1.PushRegistrationState
	NotifyAttention bool
	NotifyTurnEnded bool
	NotifyScheduled bool
	ShowContent     bool
	ErrorDetail     string
	SystemFix       bool
	NoAction        bool
}

// ConnCheckState holds Core-owned relay connectivity check telemetry.
type ConnCheckState struct {
	ServerState       corev1.ConnProbeState
	LatencyMs         int32
	ServerFailureText *corev1.Text
}

// MachineLatencySnapshot holds the Core-owned connection-check state and measurements for one machine.
type MachineLatencySnapshot struct {
	State            corev1.MachineLatencyState
	StartedDirect    bool
	Rerouted         bool
	HasNetwork       bool
	NetworkMs        int64
	NetworkIsDirect  bool
	NetworkTimedOut  bool
	HasComputer      bool
	ComputerMs       int64
	QueueMs          int64
	ExecuteMs        int64
	ComputerTimedOut bool
	HasWaitDirect    bool
	WaitDirectMs     int64
	HasLocal         bool
	LocalMs          int64
	HasTotal         bool
	TotalMs          int64
	// Totals across this round's processing probes; the shown parts come
	// from one of them (see latency.PickSample).
	SampleCount int
	MinTotalMs  int64
	MaxTotalMs  int64
	ErrorText   *corev1.Text
}

// UpdateState holds shell-reported client release check/download state.
type UpdateState struct {
	CurrentVersion           string
	ProtocolVersion          uint32
	Checking                 bool
	AvailableVersion         string
	AvailableVersionCode     int64
	AvailableProtocolVersion uint32
	DownloadedVersion        string
	DownloadedBytes          int64
	TotalBytes               int64
	Downloading              bool
	Latest                   bool
	DownloadError            string
	ErrorMessage             string
	CheckUpToDate            bool
}

// MachineStatusWatcher records one UI surface's requested machine status poll level.
type MachineStatusWatcher struct {
	MachineID string
	Mode      corev1.MachinePollMode
}

type DeviceActionKind uint8

type DeviceActionStatus uint8

const (
	DeviceActionKindRemoveDevice DeviceActionKind = iota + 1
	DeviceActionKindDeleteMachineRecords
)

const (
	DeviceActionStatusBusy DeviceActionStatus = iota + 1
	DeviceActionStatusSucceeded
	DeviceActionStatusFailed
)

type DeviceActionState struct {
	Kind      DeviceActionKind
	DeviceID  string
	Status    DeviceActionStatus
	ErrorText *corev1.Text
	Seq       uint64
}

func (a *DeviceActionState) IsBusy() bool { return a != nil && a.Status == DeviceActionStatusBusy }

func deviceActionOutcome(a *DeviceActionState) (errTxt, doneTxt *corev1.Text, seq uint64) {
	switch a.Status {
	case DeviceActionStatusFailed:
		return a.ErrorText, nil, 0
	case DeviceActionStatusSucceeded:
		if a.Kind == DeviceActionKindDeleteMachineRecords {
			return nil, text.Msg(text.KeySecurityComputerRecordsDeleted), a.Seq
		}
		return nil, text.Msg(text.KeySecurityDeviceRemoved), a.Seq
	}
	return nil, nil, 0
}

func buildDeviceActionView(a *DeviceActionState, targetID string) *corev1.DeviceManagementActionView {
	if a == nil {
		return nil
	}
	out := &corev1.DeviceManagementActionView{Busy: a.IsBusy()}
	if a.DeviceID != "" && targetID != "" && a.DeviceID == targetID {
		out.ErrorText, out.SucceededText, out.SucceededSeq = deviceActionOutcome(a)
	}
	if !out.Busy && out.ErrorText == nil && out.SucceededSeq == 0 {
		return nil
	}
	return out
}

func buildDevicesActionView(a *DeviceActionState) *corev1.DevicesActionView {
	if a == nil {
		return nil
	}
	out := &corev1.DevicesActionView{Busy: a.IsBusy()}
	if a.DeviceID != "" {
		out.ErrorText, out.SucceededText, _ = deviceActionOutcome(a)
	}
	if !out.Busy && out.ErrorText == nil && out.SucceededText == nil {
		return nil
	}
	return out
}

// LocalStorageState holds shell-reported device-local cache byte counts and clearing state.
type LocalStorageState struct {
	Loaded            bool
	PendingBytes      int64
	PendingLimitBytes int64
	CacheBytes        int64
	CacheLimitBytes   int64
	ReceivedBytes     int64
	Clearing          bool
	ErrorDetail       string
}

// SettingsExtra holds all screen & controller state owned by the Settings / Machine / Devices domain.
type SettingsExtra struct {
	Active                  bool
	Machines                map[string]*MachineSettingsExtra
	PollFeeds               map[string]*MachinePollFeed
	MachineWatchers         map[string]MachineStatusWatcher
	PendingCleanupMachineID string
	RenameDeviceID          string
	RenameSaving            bool
	RenameError             *corev1.Text
	RenameSuccessDeviceID   string
	RenameSuccessSeq        uint64
	DeviceAction            *DeviceActionState
	NextDeviceActionSeq     uint64
	Notifications           NotificationPrefs
	PushPrefsHydrated       bool
	PushPrefsCommitted      PushPrefTriplet
	NextPushApplyOpID       uint64
	PendingPushApplyOpID    uint64
	InFlightPushPrefs       map[uint64]PushPrefTriplet
	PushRetryBackoffMs      int64
	PushRetryScheduled      bool
	Theme                   corev1.ThemePreference
	Palette                 corev1.PalettePreference
	RunningSendMode         corev1.RunningSendPreference
	ConnCheck               ConnCheckState
	ConnQuality             *connquality.Store
	MachineLatency          map[string]*MachineLatencySnapshot
	Update                  UpdateState
	LocalStorage            LocalStorageState
	NextDirectPrefOpID      uint64
}

// NewSettingsExtra initializes default SettingsExtra state matching shell defaults.
func NewSettingsExtra() *SettingsExtra {
	return &SettingsExtra{
		Machines:        make(map[string]*MachineSettingsExtra),
		PollFeeds:       make(map[string]*MachinePollFeed),
		MachineWatchers: make(map[string]MachineStatusWatcher),
		MachineLatency:  make(map[string]*MachineLatencySnapshot),
		Notifications: NotificationPrefs{
			Supported:       true,
			Permission:      corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_UNSPECIFIED,
			PushState:       corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_UNSPECIFIED,
			NotifyAttention: true,
			NotifyTurnEnded: true,
			NotifyScheduled: true,
			ShowContent:     true,
		},
		Theme:           corev1.ThemePreference_THEME_PREFERENCE_AUTO,
		RunningSendMode: corev1.RunningSendPreference_RUNNING_SEND_PREFERENCE_STEER,
		ConnCheck: ConnCheckState{
			ServerState: corev1.ConnProbeState_CONN_PROBE_STATE_NOT_CHECKED,
		},
	}
}

func (s *SettingsExtra) EnsureMachine(id string) *MachineSettingsExtra {
	if s.Machines == nil {
		s.Machines = make(map[string]*MachineSettingsExtra)
	}
	e := s.Machines[id]
	if e == nil {
		e = &MachineSettingsExtra{}
		s.Machines[id] = e
	}
	return e
}

func (s *SettingsExtra) EnsureFeed(id string) *MachinePollFeed {
	if s.PollFeeds == nil {
		s.PollFeeds = make(map[string]*MachinePollFeed)
	}
	f := s.PollFeeds[id]
	if f == nil {
		f = &MachinePollFeed{
			Tab: corev1.MachineUsageTab_MACHINE_USAGE_TAB_SESSIONS,
		}
		s.PollFeeds[id] = f
	}
	return f
}

func machineDirectInputs(st *State, _ *SettingsExtra, machineID string) (bool, *corev1.DirectRouteReport) {
	if st != nil && st.DirectReportFn != nil {
		if enabled, report, ok := st.DirectReportFn(machineID); ok {
			return enabled, report
		}
	}
	return true, nil
}

func settingsMachineRank(m *lists.Machine, removed bool) int {
	if m.Archived || removed {
		return 2
	}
	if lists.MachineReachable(m) {
		return 0
	}
	return 1
}

func compareSettingsMachines(removed bool, a, b *lists.Machine) int {
	if c := cmp.Compare(settingsMachineRank(a, removed), settingsMachineRank(b, removed)); c != 0 {
		return c
	}
	na := strings.ToLower(lists.MachineName(a, a.ID))
	nb := strings.ToLower(lists.MachineName(b, b.ID))
	if c := cmp.Compare(na, nb); c != 0 {
		return c
	}
	return cmp.Compare(a.ID, b.ID)
}

func isReadDirectActive(online, unlinked, archived bool, mismatch int32, report *corev1.DirectRouteReport) bool {
	return online && !unlinked && !archived && mismatch == 0 &&
		report != nil &&
		report.State == corev1.DirectRouteState_DIRECT_ROUTE_STATE_CONNECTED &&
		report.ReadRoute == corev1.DirectPathChoice_DIRECT_PATH_CHOICE_DIRECT
}

func isNativeAppPlatform(st *State) bool {
	if st == nil || st.PlatformAgentFn == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(st.PlatformAgentFn())) {
	case "android", "ios":
		return true
	default:
		return false
	}
}

func buildMachineListCards(st *State, syncView *world.SyncState, machines []*lists.Machine, extra *SettingsExtra, includeSummary bool) ([]*corev1.MachineListCardView, bool) {
	if syncView == nil {
		syncView = &world.SyncState{}
	}
	sorted := make([]*lists.Machine, 0, len(machines))
	connectingTo := make(map[string]bool)
	for _, m := range machines {
		if m != nil {
			shown, connecting := shownMachine(st, m)
			connectingTo[m.ID] = connecting
			sorted = append(sorted, shown)
		}
	}
	clientVer := st.World.ClientVersion
	removed := st.Removed || syncView.Removed
	slices.SortFunc(sorted, func(a, b *lists.Machine) int {
		return compareSettingsMachines(removed, a, b)
	})

	var inDir map[string]bool
	if len(syncView.Devices) > 0 {
		inDir = make(map[string]bool, len(syncView.Devices))
		for _, d := range syncView.Devices {
			if d != nil && d.DeviceID != "" {
				inDir[d.DeviceID] = true
			}
		}
	}
	directReady := syncView.DirectReadyMachines

	identities := make([]machine.MachineIdentity, 0, len(sorted))
	for _, m := range sorted {
		identities = append(identities, machine.MachineIdentity{
			ID:   m.ID,
			Name: lists.MachineName(m, m.ID),
		})
	}
	disambiguators := machine.BuildDisambiguators(identities)

	out := make([]*corev1.MachineListCardView, 0, len(sorted))
	var hasUnsupportedDirect bool
	for _, m := range sorted {
		online := lists.MachineReachable(m)
		unlinked := lists.MachineUnlinked(m, &st.World)
		archived := m.Archived || removed
		connecting := connectingTo[m.ID] && !archived
		var mismatch int32
		if !connecting {
			mismatch = lists.ProtocolMismatchDirection(m, clientVer)
		}
		dimmed := archived || !online

		appearance := corev1.MachineCardAppearance_MACHINE_CARD_APPEARANCE_NORMAL
		if archived {
			appearance = corev1.MachineCardAppearance_MACHINE_CARD_APPEARANCE_REMOVED
		} else if !online {
			appearance = corev1.MachineCardAppearance_MACHINE_CARD_APPEARANCE_OFFLINE
		}

		var statusTxt *corev1.Text
		var statusDot corev1.MachineStatusDot
		var alerts []*corev1.MachineCardAlert
		var quotaItems []*corev1.MachineCardQuotaItem
		var secondaryNote *corev1.Text

		if archived {
			statusDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_UNSPECIFIED
			statusTxt = text.Msg(text.KeySettingsStatusRemoved)
			secondaryNote = text.Msg(text.KeySettingsMachineSubRemoved)
		} else if online && mismatch != 0 {
			statusDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_ORANGE_STATIC
			statusTxt = text.Msg(text.KeySettingsStatusNeedsUpdate)
			alertKey := text.KeySettingsMachineSubVersionMismatch
			if mismatch > 0 {
				alertKey = text.KeySettingsMachineSubVersionMismatchClient
			}
			alerts = append(alerts, &corev1.MachineCardAlert{
				Kind: corev1.MachineAlertKind_MACHINE_ALERT_KIND_PROTOCOL_MISMATCH,
				Text: text.Msg(alertKey),
				Warn: true,
			})
		} else if online {
			statusDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GREEN_LIVE
			statusTxt = text.Msg(text.KeyCommonOnline)
			if connecting {
				statusDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
				statusTxt = text.Msg(text.KeyConnectionConnectingConnCheck)
			}
			if m.Meta != nil && m.Meta.Capabilities != nil && m.Meta.Capabilities.MachineStatus &&
				m.Meta.DiskStatus != nil && m.Meta.DiskStatus.AvailableBytes < machine.DiskReminderThresholdBytes {
				alerts = append(alerts, &corev1.MachineCardAlert{
					Kind: corev1.MachineAlertKind_MACHINE_ALERT_KIND_DISK_LOW,
					Text: text.Msg(text.KeySettingsMachineSubDiskAlert, text.ArgText("size", machine.FormatDecimalSize(m.Meta.DiskStatus.AvailableBytes))),
					Warn: true,
				})
			}
			if includeSummary {
				quotaItems = quota.MachineCardItems(m, st.Cal.NowMs)
			}
		} else {
			statusDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
			if m.LastSeenMs > 0 {
				statusTxt = formatRelativeTime(m.LastSeenMs, st.Cal)
			}
			if statusTxt == nil {
				statusTxt = text.Msg(text.KeySettingsOffline)
			}
		}

		name := lists.MachineName(m, m.ID)
		disambiguator := disambiguators[m.ID]
		var disambiguatorA11y *corev1.Text
		if disambiguator != "" {
			disambiguatorA11y = text.Msg(text.KeySettingsMachineDisambiguatorA11Y, text.Str("value", disambiguator))
		}
		card := &corev1.MachineListCardView{
			MachineId:         m.ID,
			Name:              name,
			Online:            online && !connecting,
			Member:            !archived,
			ProtocolMismatch:  mismatch,
			StatusText:        statusTxt,
			StatusDot:         statusDot,
			LastSeenMs:        m.LastSeenMs,
			InDeviceDirectory: inDir[m.ID],
			DirectReady:       directReady[m.ID],
			Disambiguator:     disambiguator,
			Dimmed:            dimmed,
			Alerts:            alerts,
			QuotaItems:        quotaItems,
			SecondaryNote:     secondaryNote,
			Appearance:        appearance,
			MetaSeparator:     "·",
			DisambiguatorA11Y: disambiguatorA11y,
		}
		if includeSummary {
			directPref, directReport := machineDirectInputs(st, extra, m.ID)
			directRow := machine.BuildConnCheckDirectRow(online && !unlinked && !archived, directPref, directReport)
			if online && !archived && directRow != nil && directRow.Stage == corev1.ConnectionGroupStage_CONNECTION_GROUP_STAGE_UNSUPPORTED {
				hasUnsupportedDirect = true
			}
			readDirect := isReadDirectActive(online, unlinked, archived, mismatch, directReport)
			card.DirectActive = readDirect
			if online && !unlinked && !archived && mismatch == 0 {
				var snap *MachineLatencySnapshot
				if extra != nil && extra.MachineLatency != nil {
					snap = extra.MachineLatency[m.ID]
				}
				card.Latency = BuildMachineLatencyView(name, directRow, snap)
			} else if !online {
				card.Latency = &corev1.MachineLatencyView{
					State:     corev1.MachineLatencyState_MACHINE_LATENCY_STATE_DONE,
					Slow:      true,
					ValueText: text.Msg(text.KeySettingsOffline),
				}
			}
		}
		var metaSegments []*corev1.MachineCardMetaSegment
		if !text.IsEmpty(statusTxt) {
			metaSegments = append(metaSegments, &corev1.MachineCardMetaSegment{Text: statusTxt})
		}
		if card.DirectActive {
			metaSegments = append(metaSegments, &corev1.MachineCardMetaSegment{
				Text: text.Msg(text.KeyTransportDirect),
				Icon: corev1.MachineCardMetaIcon_MACHINE_CARD_META_ICON_DIRECT,
			})
		} else if includeSummary && online && !connecting && !unlinked && !archived && mismatch == 0 {
			// Online but reads go through the relay (direct off, still
			// connecting, or fell back): name the route so it is never ambiguous.
			metaSegments = append(metaSegments, &corev1.MachineCardMetaSegment{
				Text: text.Msg(text.KeyTransportCardRelay),
			})
		}
		if !text.IsEmpty(secondaryNote) {
			metaSegments = append(metaSegments, &corev1.MachineCardMetaSegment{Text: secondaryNote})
		}
		card.MetaSegments = metaSegments
		out = append(out, card)
	}
	return out, hasUnsupportedDirect
}

// ClassifyClientIcon maps a device's kind, platform, and hardware/browser description
// to the canonical ClientIconKind rendered across Web, Android, and iOS shells.
func ClassifyClientIcon(kind v1.DeviceKind, platform, description string) corev1.ClientIconKind {
	if kind == v1.DeviceKind_DEVICE_KIND_MACHINE {
		return corev1.ClientIconKind_CLIENT_ICON_KIND_DESKTOP
	}
	plat := strings.ToLower(strings.TrimSpace(platform))
	lower := strings.ToLower(description)
	if plat == "web" ||
		strings.Contains(lower, "web") ||
		strings.Contains(lower, "chrome") ||
		strings.Contains(lower, "firefox") ||
		strings.Contains(lower, "safari") ||
		strings.Contains(lower, "edge") ||
		strings.Contains(lower, "browser") ||
		strings.Contains(lower, "浏览器") ||
		strings.Contains(description, " · macOS") ||
		strings.Contains(description, " · Windows") ||
		strings.Contains(description, " · Linux") {
		return corev1.ClientIconKind_CLIENT_ICON_KIND_BROWSER
	}
	if strings.Contains(lower, "ipad") || strings.Contains(lower, "tablet") {
		return corev1.ClientIconKind_CLIENT_ICON_KIND_TABLET
	}
	if plat == "desktop" || plat == "macos" || plat == "windows" || plat == "linux" ||
		strings.Contains(lower, "macos") ||
		strings.Contains(lower, "mac os") ||
		strings.Contains(lower, "windows") ||
		strings.Contains(lower, "linux") ||
		strings.Contains(lower, "desktop") {
		return corev1.ClientIconKind_CLIENT_ICON_KIND_DESKTOP
	}
	return corev1.ClientIconKind_CLIENT_ICON_KIND_PHONE
}

func removeConfirmTitle(name string) *corev1.Text {
	if strings.TrimSpace(name) != "" {
		return text.Msg(text.KeyProjectsRemoveTitle, text.Str("name", name))
	}
	return text.Msg(text.KeySecurityRemoveDeviceDeviceManagement)
}

func clientRemoveTexts(name string, incomplete bool) (label, confirmTitle, confirmText *corev1.Text) {
	if incomplete {
		return text.Msg(text.KeySecurityRemoveUnfinishedPairing),
			text.Msg(text.KeySecurityRemoveDeviceDeviceManagement),
			text.Msg(text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode)
	}
	return text.Msg(text.KeySecurityRemoveDevice),
		removeConfirmTitle(name),
		text.Msg(text.KeySecurityRemovalImmediatelyStopsRemoteAccessFromThisDeviceThe)
}

func buildClientRows(st *State, syncView *world.SyncState) (rows []*corev1.ClientRowView, unfinished []*corev1.ClientRowView) {
	if syncView == nil {
		syncView = &world.SyncState{}
	}
	selfID := syncView.SelfDeviceID
	authID := syncView.AuthorityDeviceID
	isMgr := isAccountManager(st, syncView)
	online := st.World.Connection == lists.ConnConnected
	sorted := machine.SortClients(syncView.Devices, selfID)

	for _, d := range sorted {
		isSelf := d.DeviceID == selfID
		isAuth := d.DeviceID == authID
		member := d.Trusted || isSelf || isAuth
		incomplete := ((member && !d.Registered) || (syncView.SecurityLoaded && !d.Trusted)) && !isSelf && !isAuth
		// A pairing that never finished sent no name: shells call it a new device.
		name := machine.ClientName(d)
		if name == "" && !incomplete {
			name = d.DeviceID
		}

		desc := machine.DefaultClientName(d)
		shortID := machine.ShortID(d.DeviceID)
		var subParts []*corev1.Text
		var trailing *corev1.Text
		if incomplete {
			subParts = append(subParts, text.Msg(text.KeySettingsClientsPairingIncompleteDesc))
			trailing = text.Msg(text.KeySettingsClientsPairingIncompleteBadge)
		} else {
			if desc != "" && desc != name {
				subParts = append(subParts, text.Plain(desc))
			}
			switch {
			case isSelf:
				trailing = text.Msg(text.KeySettingsCurrent)
			case isAuth:
				trailing = text.Msg(text.KeySettingsManagingClient)
			case d.LastSeenMs <= 0:
				trailing = text.Msg(text.KeySettingsNoRecord)
			default:
				trailing = formatRelativeTime(d.LastSeenMs, st.Cal)
			}
		}
		if shortID != "" {
			subParts = append(subParts, text.Plain(shortID))
		}
		plat := ""
		if d.Meta != nil {
			plat = d.Meta.Platform
		}
		canRemove := isMgr && !isSelf && !isAuth && online && (member || incomplete)
		var remTitle, remText *corev1.Text
		if canRemove {
			_, remTitle, remText = clientRemoveTexts(name, incomplete)
		}
		row := &corev1.ClientRowView{
			DeviceId:           d.DeviceID,
			DisplayName:        name,
			Description:        desc,
			IsSelf:             isSelf,
			Kind:               d.Kind,
			IconKind:           ClassifyClientIcon(d.Kind, plat, desc),
			CanRemove:          canRemove,
			RemoveConfirmTitle: remTitle,
			RemoveConfirmText:  remText,
			SubtitleText:       text.JoinLiteral(" · ", subParts...),
			TrailingText:       trailing,
			TrailingWarning:    incomplete,
		}
		if incomplete {
			unfinished = append(unfinished, row)
		} else if d.Kind != v1.DeviceKind_DEVICE_KIND_MACHINE {
			rows = append(rows, row)
		}
	}
	return rows, unfinished
}

func formatCalendarDay(ms int64, cal lists.Calendar) *corev1.Text {
	if ms <= 0 {
		return nil
	}
	y, m, d := cal.LocalDayKey(ms)
	if cal.NowMs > 0 {
		cy, _, _ := cal.LocalDayKey(cal.NowMs)
		if cy == y {
			return text.Msg(text.KeyTimeMonthDay, text.Int("month", int64(m)), text.Int("day", int64(d)))
		}
	}
	return text.Msg(text.KeyTimeCalendarDateYear, text.Int("year", int64(y)), text.Int("month", int64(m)), text.Int("day", int64(d)))
}

func buildNotificationsView(n NotificationPrefs, nativeApp bool) *corev1.NotificationsView {
	v := &corev1.NotificationsView{
		PushState:       n.PushState,
		NotifyAttention: n.NotifyAttention,
		NotifyTurnEnded: n.NotifyTurnEnded,
		NotifyScheduled: n.NotifyScheduled,
		ShowContent:     n.ShowContent,
	}
	hasIssue := n.Supported && (n.Permission == corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_NEEDS_HOME_SCREEN ||
		n.Permission == corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_DENIED ||
		n.PushState == corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED)
	switch {
	case hasIssue:
		v.SummaryWarn = true
		v.SummaryText = text.Msg(text.KeySettingsNotificationsSummaryUnreachable)
	case !n.Supported || n.PushState == corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_DISABLED ||
		(!n.NotifyAttention && !n.NotifyTurnEnded && !n.NotifyScheduled):
		v.SummaryText = text.Msg(text.KeySettingsNotificationsSummaryOff)
	case n.NotifyAttention && !n.NotifyTurnEnded && !n.NotifyScheduled:
		v.SummaryText = text.Msg(text.KeySettingsNotificationsSummaryPendingOnly)
	default:
		v.SummaryText = text.Msg(text.KeySettingsNotificationsSummaryOn)
	}

	busy := n.PushState == corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_REGISTERING
	if nativeApp {
		v.SwitchesEnabled = true
		var problem *corev1.Text
		var action corev1.BannerAction
		var actionLabel *corev1.Text
		switch {
		case !n.Supported:
			if n.ErrorDetail != "" {
				problem = text.Plain(n.ErrorDetail)
			} else {
				problem = text.Msg(text.KeyNotificationsAndroidBackgroundPushIsDisabledInThisBuild)
			}
		case n.PushState == corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED && n.ErrorDetail != "":
			problem = text.Plain(n.ErrorDetail)
			if !n.NoAction {
				action = corev1.BannerAction_BANNER_ACTION_RETRY_PUSH
				if n.SystemFix {
					actionLabel = text.Msg(text.KeyNotificationsAndroidFix)
				} else {
					actionLabel = text.Msg(text.KeyCommonRetry)
				}
			}
		case n.Permission == corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_DENIED:
			problem = text.Msg(text.KeyNotificationsAndroidSystemNotificationPermissionIsDisabled)
			action = corev1.BannerAction_BANNER_ACTION_RETRY_PUSH
			actionLabel = text.Msg(text.KeySettingsEnable)
		}
		if problem != nil {
			v.Banners = append(v.Banners, &corev1.BannerView{
				Text:           text.Msg(text.KeySettingsNotificationsBackgroundOnlyNotice, text.ArgText("problem", problem)),
				ActionLabel:    actionLabel,
				Action:         action,
				ActionDisabled: action == corev1.BannerAction_BANNER_ACTION_UNSPECIFIED || busy,
			})
		}
		return v
	}

	usable := n.Supported && (n.Permission == corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED ||
		n.Permission == corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_UNSPECIFIED)
	v.SwitchesEnabled = usable && !busy
	addWebBanner := func(warn bool, textKey, helpKey, actionKey string, action corev1.BannerAction, disabled bool) {
		b := &corev1.BannerView{WarnTone: warn, Text: text.Msg(textKey), Action: action, ActionDisabled: disabled}
		if helpKey != "" {
			b.HelpText = text.Msg(helpKey)
		}
		if actionKey != "" {
			b.ActionLabel = text.Msg(actionKey)
		}
		v.Banners = append(v.Banners, b)
	}
	switch {
	case n.Permission == corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_NEEDS_HOME_SCREEN:
		addWebBanner(true, text.KeySettingsOnIphoneAddToHomeScreenAndOpenFrom, text.KeySettingsIphonePushHelp, text.KeySettingsDetails, corev1.BannerAction_BANNER_ACTION_SHOW_HELP, false)
	case !n.Supported || n.Permission == corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_UNSUPPORTED:
		addWebBanner(true, text.KeySettingsThisBrowserDoesNotSupportPushNotifications, "", "", corev1.BannerAction_BANNER_ACTION_UNSPECIFIED, false)
	case n.Permission == corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_DENIED:
		addWebBanner(true, text.KeySettingsTheBrowserDeniedNotificationPermission, text.KeySettingsNotificationPermissionHelp, text.KeySettingsHowToEnable, corev1.BannerAction_BANNER_ACTION_SHOW_HELP, false)
	case !n.NotifyAttention && !n.NotifyTurnEnded && !n.NotifyScheduled:
		addWebBanner(true, text.KeySettingsSessionAlertsAreOffYouWillNotBeNotified, "", text.KeySettingsEnable, corev1.BannerAction_BANNER_ACTION_ENABLE_ATTENTION, busy)
	case usable && n.Permission == corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_UNSPECIFIED:
		addWebBanner(false, text.KeySettingsSecurityNotifications, "", text.KeySettingsEnableSecurityNotifications, corev1.BannerAction_BANNER_ACTION_RETRY_PUSH, busy)
	}
	if n.ErrorDetail != "" {
		v.Banners = append(v.Banners, &corev1.BannerView{
			ErrorTone:      true,
			Text:           text.Msg(text.KeySettingsSubscriptionError, text.Str("reason", n.ErrorDetail)),
			ActionLabel:    text.Msg(text.KeyCommonRetry),
			Action:         corev1.BannerAction_BANNER_ACTION_RETRY_PUSH,
			ActionDisabled: busy,
		})
	}
	return v
}

const (
	defaultLocalDraftLimitBytes int64 = 256 << 20
	defaultLocalCacheLimitBytes int64 = 150 << 20
)

func formatLocalBytes(n int64) *corev1.Text {
	if n < 0 {
		n = 0
	}
	if n >= 1 && n < 104_858 {
		return text.Msg(text.KeySettingsLessThan01Mib)
	}
	if n == 0 {
		return text.Plain("0 MB")
	}
	if n >= 1<<30 {
		return text.Plain(strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GB")
	}
	return text.Plain(strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MB")
}

func formatWholeBinaryLimit(n int64) *corev1.Text {
	if n >= 1<<30 && n%(1<<30) == 0 {
		return text.Plain(strconv.FormatInt(n>>30, 10) + " GB")
	}
	return text.Plain(strconv.FormatInt(n>>20, 10) + " MB")
}

func buildLocalStorageView(s LocalStorageState) *corev1.LocalStorageView {
	actionLbl := text.Msg(text.KeyImageIosClearViewingCache)
	if s.Clearing {
		actionLbl = text.Msg(text.KeyImageIosClearing)
	}
	v := &corev1.LocalStorageView{
		Clearing:     s.Clearing,
		ActionLabel:  actionLbl,
		ConfirmTitle: text.Msg(text.KeyImageIosClearViewingCache200),
		ConfirmBody:  text.Msg(text.KeyImageIosFullSizeImagesViewedOnWillBeClearedAnd),
	}
	if s.ErrorDetail != "" {
		v.ErrorText = text.Msg(text.KeyImageIosCouldNotFinishClearing, text.Str("value", s.ErrorDetail))
	}
	if !s.Loaded {
		reading := text.Msg(text.KeyProjectsReadingDirectory)
		v.PendingText = reading
		v.CacheText = reading
		v.ReceivedText = reading
		return v
	}
	pendingLimit := s.PendingLimitBytes
	if pendingLimit <= 0 {
		pendingLimit = defaultLocalDraftLimitBytes
	}
	cacheLimit := s.CacheLimitBytes
	if cacheLimit <= 0 {
		cacheLimit = defaultLocalCacheLimitBytes
	}
	pending := max(int64(0), s.PendingBytes)
	cache := max(int64(0), s.CacheBytes)
	received := max(int64(0), s.ReceivedBytes)
	v.SummaryText = formatLocalBytes(pending + cache + received)
	v.PendingText = text.JoinLiteral(" / ", formatLocalBytes(pending), formatWholeBinaryLimit(pendingLimit))
	v.CacheText = text.JoinLiteral(" / ", formatLocalBytes(cache), formatWholeBinaryLimit(cacheLimit))
	v.ReceivedText = formatLocalBytes(received)
	v.CanClear = !s.Clearing && (cache > 0 || received > 0)
	return v
}

var paletteSpecs = [...]struct {
	pref corev1.PalettePreference
	id   string
	key  string
}{
	{corev1.PalettePreference_PALETTE_PREFERENCE_MONO, "mono", text.KeySettingsPaletteMono},
	{corev1.PalettePreference_PALETTE_PREFERENCE_NAVY, "navy", text.KeySettingsPaletteNavy},
	{corev1.PalettePreference_PALETTE_PREFERENCE_TEAL, "teal", text.KeySettingsPaletteTeal},
	{corev1.PalettePreference_PALETTE_PREFERENCE_GREEN, "green", text.KeySettingsPaletteGreen},
	{corev1.PalettePreference_PALETTE_PREFERENCE_WINE, "wine", text.KeySettingsPaletteWine},
}

// NormalizePalettePreference resolves unspecified or unknown values to the default, black and white.
func NormalizePalettePreference(p corev1.PalettePreference) corev1.PalettePreference {
	for _, spec := range paletteSpecs {
		if spec.pref == p {
			return p
		}
	}
	return corev1.PalettePreference_PALETTE_PREFERENCE_MONO
}

func buildAppearanceView(theme corev1.ThemePreference, palette corev1.PalettePreference) *corev1.AppearanceView {
	if theme == corev1.ThemePreference_THEME_PREFERENCE_UNSPECIFIED {
		theme = corev1.ThemePreference_THEME_PREFERENCE_AUTO
	}
	var lbl *corev1.Text
	switch theme {
	case corev1.ThemePreference_THEME_PREFERENCE_LIGHT:
		lbl = text.Msg(text.KeySettingsLight)
	case corev1.ThemePreference_THEME_PREFERENCE_DARK:
		lbl = text.Msg(text.KeySettingsDark)
	default:
		lbl = text.Msg(text.KeySettingsThemeAuto)
	}
	resolvedPalette := NormalizePalettePreference(palette)
	choices := make([]*corev1.PaletteChoiceView, 0, len(paletteSpecs))
	var palLabel *corev1.Text
	for _, spec := range paletteSpecs {
		choiceLbl := text.Msg(spec.key)
		sel := spec.pref == resolvedPalette
		if sel {
			palLabel = choiceLbl
		}
		choices = append(choices, &corev1.PaletteChoiceView{
			Palette:  spec.pref,
			Id:       spec.id,
			Label:    choiceLbl,
			Selected: sel,
		})
	}
	return &corev1.AppearanceView{
		Theme:           theme,
		Label:           lbl,
		Palette:         resolvedPalette,
		PaletteLabel:    palLabel,
		PaletteChoices:  choices,
		PaletteRowLabel: text.Msg(text.KeySettingsPalette),
	}
}

func formatServerHost(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if _, after, ok := strings.Cut(s, "://"); ok {
		s = after
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndexByte(s, '@'); i >= 0 {
		s = s[i+1:]
	}
	return s
}

func buildQualityCopyText(groups []*corev1.DiagGroupView) *corev1.Text {
	if len(groups) == 0 {
		return nil
	}
	var lines []*corev1.Text
	for _, g := range groups {
		if g == nil {
			continue
		}
		if !text.IsEmpty(g.TitleText) {
			lines = append(lines, g.TitleText)
		}
		for _, r := range g.Rows {
			if r == nil {
				continue
			}
			switch {
			case !text.IsEmpty(r.LabelText) && !text.IsEmpty(r.ValueText):
				lines = append(lines, text.JoinLiteral(": ", r.LabelText, r.ValueText))
			case !text.IsEmpty(r.LabelText):
				lines = append(lines, r.LabelText)
			case !text.IsEmpty(r.ValueText):
				lines = append(lines, r.ValueText)
			}
		}
	}
	return text.JoinLiteral("\n", lines...)
}

func buildConnCheckSummary(st *State, syncView *world.SyncState, cc ConnCheckState, cq *connquality.Store, machines []*corev1.MachineListCardView, hasUnsupportedDirect bool) *corev1.ConnCheckSummaryView {
	connState := mapSessionConnState(st.World.Connection)
	networkAvailable := st.World.Connection != lists.ConnNoNetwork
	if syncView != nil {
		networkAvailable = syncView.NetworkAvailable
	} else {
		syncView = &world.SyncState{}
	}
	var hasActiveLatency bool
	var machinesBusy bool
	for _, m := range machines {
		if m != nil && m.Online && m.Member && m.Latency != nil {
			// The second footer sentence describes the breakdown rows, so it
			// appears only when some computer actually shows them (an
			// outdated or failed row may have none).
			if len(m.Latency.Segments) > 0 {
				hasActiveLatency = true
			}
			if m.Latency.State == corev1.MachineLatencyState_MACHINE_LATENCY_STATE_MEASURING {
				machinesBusy = true
			}
		}
	}
	footerTxt := text.Msg(text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures)
	if hasActiveLatency {
		footerTxt = text.Msg(
			text.KeyCommonSentenceJoin,
			text.ArgText("first", footerTxt),
			text.ArgText("second", text.Msg(text.KeyConnectionLatencyFooterBreakdown)),
		)
	}
	if hasUnsupportedDirect {
		unsupportedKey := text.KeyTransportConnFooterUnsupportedBrowser
		if isNativeAppPlatform(st) {
			unsupportedKey = text.KeyTransportConnFooterUnsupportedApp
		}
		footerTxt = text.Msg(
			text.KeyCommonSentenceJoin,
			text.ArgText("first", footerTxt),
			text.ArgText("second", text.Msg(unsupportedKey)),
		)
	}
	connecting := st.World.Connection != lists.ConnConnected && !text.IsEmpty(syncView.ConnectionStep) && syncView.ConnectionStartedAtMs > 0
	qualityGroups := BuildConnectionQualitySummary(cq)
	localNetText := text.Msg(text.KeyConnectionWorking)
	localNetDot := corev1.MachineStatusDot_MACHINE_STATUS_DOT_GREEN_LIVE
	if !networkAvailable {
		localNetText = text.Msg(text.KeyConnectionUnavailable)
		localNetDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
	}
	out := &corev1.ConnCheckSummaryView{
		ServerState:      cc.ServerState,
		ConnState:        connState,
		IsConnecting:     connecting,
		FooterText:       footerTxt,
		QualityGroups:    qualityGroups,
		Busy:             cc.ServerState == corev1.ConnProbeState_CONN_PROBE_STATE_CHECKING || machinesBusy,
		ServerHost:       formatServerHost(syncView.ServerURL),
		LocalNetworkText: localNetText,
		LocalNetworkDot:  localNetDot,
		QualityCopyText:  buildQualityCopyText(qualityGroups),
	}
	var lastFailure *corev1.Text
	if st != nil && !st.ConnectionReason.IsZero() {
		lastFailure = ReasonText(st.ConnectionReason)
	} else if cc.ServerFailureText != nil {
		lastFailure = cc.ServerFailureText
	}

	switch st.World.Connection {
	case lists.ConnConnected:
		out.LivePushText = text.Msg(text.KeyConnectionConnected)
		out.LivePushDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GREEN_LIVE
	case lists.ConnReconnecting:
		out.LivePushText = text.Msg(text.KeyConnectionReconnectingConnCheck)
		out.LivePushDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_ORANGE_STATIC
	case lists.ConnConnecting:
		out.LivePushText = text.Msg(text.KeyConnectionConnectingConnCheck)
		if syncView.EverOnline {
			out.LivePushDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_ORANGE_STATIC
		} else {
			out.LivePushDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
		}
	default:
		if syncView.EverOnline {
			out.LivePushText = text.Msg(text.KeyConnectionReconnectingConnCheck)
			out.LivePushDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_ORANGE_STATIC
		} else {
			out.LivePushText = text.Msg(text.KeyConnectionUnreachable)
			out.LivePushDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
		}
	}

	removed := st.Removed || syncView.Removed
	displayGrace := st.DisplayGrace || syncView.DisplayGrace
	effectivelyOnline := (st.World.Connection == lists.ConnConnected || displayGrace) && !removed
	switch {
	case !effectivelyOnline && !removed && st.ReachabilityUnknown:
		// The first connection is still being made: neither good nor bad yet.
		out.SettingsDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
	case !effectivelyOnline || cc.ServerState == corev1.ConnProbeState_CONN_PROBE_STATE_UNAVAILABLE:
		out.SettingsDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_RED_STATIC
	case cc.ServerState == corev1.ConnProbeState_CONN_PROBE_STATE_SLOW ||
		cc.ServerState == corev1.ConnProbeState_CONN_PROBE_STATE_CHECKING:
		out.SettingsDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_ORANGE_STATIC
	default:
		out.SettingsDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GREEN_LIVE
	}

	switch cc.ServerState {
	case corev1.ConnProbeState_CONN_PROBE_STATE_WORKING:
		out.ServerValueText = formatLatencyMsText(int64(cc.LatencyMs))
		out.ServerDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GREEN_LIVE
	case corev1.ConnProbeState_CONN_PROBE_STATE_SLOW:
		out.ServerValueText = formatSlowLatencyMsText(int64(cc.LatencyMs))
		out.ServerDot = corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC
	case corev1.ConnProbeState_CONN_PROBE_STATE_UNAVAILABLE:
		switch {
		case !text.IsEmpty(cc.ServerFailureText):
			out.ServerValueText = cc.ServerFailureText
		case !text.IsEmpty(lastFailure):
			out.ServerValueText = lastFailure
		default:
			out.ServerValueText = text.Msg(text.KeyConnectionNoResponse)
		}
	case corev1.ConnProbeState_CONN_PROBE_STATE_NOT_CHECKED:
		out.ServerValueText = text.Msg(text.KeyConnectionNotChecked)
	default:
		out.ServerValueText = text.Msg(text.KeyConnectionChecking)
	}

	if connecting {
		elapsed := max(int64(0), (st.Cal.NowMs-syncView.ConnectionStartedAtMs)/1000)
		actionTxt := text.Msg(text.KeyConnectionConnectingConnCheckLabel)
		if syncView.EverOnline {
			actionTxt = text.Msg(text.KeyConnectionReconnectingConnCheckLabel)
		}
		prevFailArg := text.Str("previousFailure", "")
		if !text.IsEmpty(lastFailure) {
			prevFailArg = text.ArgText("previousFailure", text.Msg(text.KeyConnectionLastFailure, text.ArgText("value", lastFailure)))
		}
		out.DisconnectedHintText = text.Msg(
			text.KeyConnectionSecElapsed,
			text.ArgText("value", actionTxt),
			text.ArgText("detail", syncView.ConnectionStep),
			text.Int("count", elapsed),
			prevFailArg,
		)
	} else if st.World.Connection != lists.ConnConnected {
		switch {
		case !text.IsEmpty(lastFailure):
			out.DisconnectedHintText = text.Msg(text.KeyConnectionLivePushIsNotConnectedSessionChangesMayBe, text.ArgText("value", lastFailure))
		case !networkAvailable || st.World.Connection == lists.ConnNoNetwork:
			out.DisconnectedHintText = text.Msg(text.KeyConnectionThisDeviceHasNoNetworkItWillReconnectWhen)
		default:
			out.DisconnectedHintText = text.Msg(text.KeyConnectionLivePushIsNotConnected)
		}
	}
	return out
}

func formatMBText(bytes int64) string {
	if bytes < 0 {
		bytes = 0
	}
	tenths := (bytes*10 + 524288) / 1048576
	return strconv.FormatInt(tenths/10, 10) + "." + strconv.FormatInt(tenths%10, 10) + " MB"
}

func buildClientUpdateView(u UpdateState, clientProto uint32, nativeApp bool) *corev1.ClientUpdateView {
	protoVer := u.ProtocolVersion
	if protoVer == 0 {
		protoVer = clientProto
	}
	v := &corev1.ClientUpdateView{
		CurrentVersion:       u.CurrentVersion,
		Checking:             u.Checking,
		AvailableVersion:     u.AvailableVersion,
		AvailableVersionCode: u.AvailableVersionCode,
		DownloadedVersion:    u.DownloadedVersion,
		Downloading:          u.Downloading,
	}
	if u.AvailableProtocolVersion > 0 && protoVer > 0 && u.AvailableProtocolVersion != protoVer {
		v.ProtocolChanged = true
	}
	v.HasUpdate = v.AvailableVersion != "" || v.DownloadedVersion != ""
	if u.ErrorMessage != "" {
		if nativeApp {
			v.ErrorText = text.Msg(text.KeySettingsAndroidCouldNotCheckForUpdatesValue1, text.Str("value1", u.ErrorMessage))
		} else {
			v.ErrorText = text.Plain(u.ErrorMessage)
		}
	} else if u.CheckUpToDate && v.HasUpdate {
		v.CheckUpToDate = true
	}

	switch {
	case u.Downloading:
		v.PrimaryActionLabel = text.Msg(text.KeySettingsAndroidDownloadingValue1Value2,
			text.Str("value1", formatMBText(u.DownloadedBytes)),
			text.Str("value2", formatMBText(u.TotalBytes)),
		)
	case v.DownloadedVersion != "":
		v.PrimaryActionLabel = text.Msg(text.KeySettingsAndroidInstall)
	case u.DownloadError != "":
		v.PrimaryActionLabel = text.Msg(text.KeySettingsAndroidDownloadAgain)
		v.DownloadErrorText = text.Msg(text.KeySettingsAndroidCouldNotDownloadValue1, text.Str("value1", u.DownloadError))
	case v.HasUpdate:
		v.PrimaryActionLabel = text.Msg(text.KeySettingsAndroidDownloadAndInstallValue1, text.Str("value1", formatMBText(u.TotalBytes)))
	}

	switch {
	case u.Checking:
		v.StatusText = text.Msg(text.KeySettingsChecking)
	case v.HasUpdate:
		ver := v.DownloadedVersion
		if ver == "" {
			ver = v.AvailableVersion
		}
		v.StatusText = text.Plain(ver)
	case u.ErrorMessage == "" && (u.Latest || u.CurrentVersion == ""):
		v.StatusText = text.Msg(text.KeySettingsUpToDate)
	}
	return v
}

func normalizeRunningSendMode(mode corev1.RunningSendPreference) corev1.RunningSendPreference {
	if mode == corev1.RunningSendPreference_RUNNING_SEND_PREFERENCE_QUEUE {
		return corev1.RunningSendPreference_RUNNING_SEND_PREFERENCE_QUEUE
	}
	return corev1.RunningSendPreference_RUNNING_SEND_PREFERENCE_STEER
}

// BuildSettings builds the top-level Settings screen ViewModel.
func BuildSettings(st *State, syncView *world.SyncState, extra *SettingsExtra) *corev1.SettingsViewModel {
	if extra == nil {
		extra = NewSettingsExtra()
	}
	if syncView == nil {
		syncView = &world.SyncState{}
	}
	removed := st.Removed || syncView.Removed
	unlinked := removed || syncView.Unlinked || lists.WorldUnlinked(&st.World)
	isMgr := isAccountManager(st, syncView)
	authName := authorityName(st, syncView)
	online := st.World.Connection == lists.ConnConnected

	allClients, unfinished := buildClientRows(st, syncView)
	machineCards, hasUnsupportedDirect := buildMachineListCards(st, syncView, st.World.Machines, extra, true)

	vm := &corev1.SettingsViewModel{
		Online:          online,
		ClockSkewed:     st.World.AccountClockSkewed || syncView.AccountClockSkewed,
		Unlinked:        unlinked,
		HasAccount:      syncView.SelfDeviceID != "",
		IsManager:       isMgr,
		AuthorityName:   authName,
		RecoveryPending: syncView.RecoveryPending,
		RecoveryReadyMs: syncView.RecoveryReadyMs,
		Machines:        machineCards,
		CanAddDevice:    isMgr && !unlinked,
		Notifications:   buildNotificationsView(extra.Notifications, isNativeAppPlatform(st)),
		Appearance:      buildAppearanceView(extra.Theme, extra.Palette),
		Update:          buildClientUpdateView(extra.Update, st.World.ClientVersion, isNativeAppPlatform(st)),
		ConnCheck:       buildConnCheckSummary(st, syncView, extra.ConnCheck, extra.ConnQuality, machineCards, hasUnsupportedDirect),
		DiskReminders:   machine.BuildDiskReminders(st.World.Machines),
		CanExitAccount:  syncView.SelfDeviceID != "",
		LocalStorage:    buildLocalStorageView(extra.LocalStorage),
		RunningSendMode: normalizeRunningSendMode(extra.RunningSendMode),
	}

	if vm.ClockSkewed {
		vm.ClockSkewBannerText = text.Msg(text.KeyErrorsThisDeviceSClockIsBehindTheAccountStateRemote)
	}
	if removed {
		vm.UnlinkedBannerText = text.Msg(text.KeySettingsThisDeviceWasRemovedFromTheAccount)
	}
	vm.RecoveryBannerText = recoveryBannerNotice(isMgr, vm.RecoveryPending, syncView.RecoveryStatusStale, syncView.RecoveryReadyMs)
	if len(vm.Machines) > 2 {
		vm.MachineCountText = text.Msg(text.KeySettingsMachineCount, text.Int("count", int64(len(vm.Machines))))
	}
	totalClients := int64(len(allClients))
	if len(unfinished) > 0 {
		vm.ClientsSummaryWarn = true
		if totalClients > 0 {
			vm.ClientsSummaryText = text.Msg(
				text.KeySettingsClientsSummaryPending,
				text.Int("count", totalClients),
				text.Int("pending", int64(len(unfinished))),
			)
		} else {
			vm.ClientsSummaryText = text.Msg(text.KeySettingsClientsSummaryPendingOnly, text.Int("pending", int64(len(unfinished))))
		}
	} else if waitingForDeviceList(st, syncView) || totalClients <= 1 && !syncView.DevicesListed {
		// Which clients there are is not known yet.
	} else if totalClients <= 1 {
		vm.ClientsSummaryText = text.Msg(text.KeySettingsClientsSummarySelfOnly)
	} else {
		vm.ClientsSummaryText = text.Msg(text.KeySettingsClientsSummaryWithOthers, text.Int("count", totalClients))
	}

	if !isMgr && authName != "" {
		vm.AddDeviceHint = text.Msg(text.KeySettingsAddDeviceFooterHint, text.Str("name", authName))
	}
	if len(vm.Machines) == 0 {
		vm.MachinesLoading = waitingForMachineList(st)
		vm.EmptyMachinesText = noMachineText(st, vm.MachinesLoading, text.KeySettingsEmptyComputersTitle)
		// Nor is one offered to be added as the first.
		vm.CanAddDevice = vm.CanAddDevice && !neverReadMachines(st)
		if vm.EmptyMachinesText.GetKey() == text.KeySettingsEmptyComputersTitle {
			if isMgr {
				vm.EmptyMachinesBody = text.Msg(text.KeySettingsEmptyComputersAuthorityBody)
			} else if authName != "" {
				vm.EmptyMachinesBody = text.Msg(text.KeySettingsEmptyComputersMemberBody, text.Str("name", authName))
			}
		}
	}

	var secSummary *corev1.Text
	if isMgr {
		secSummary = text.Msg(text.KeySecurityThisDeviceManagesTheAccount)
	} else if authName != "" {
		secSummary = text.Msg(text.KeySettingsSecuritySummaryNonAuthority, text.Str("name", authName))
	}
	vm.Security = &corev1.SecuritySummaryView{
		IsManager:          isMgr,
		Unlinked:           unlinked,
		AuthorityDeviceId:  syncView.AuthorityDeviceID,
		AuthorityName:      authName,
		LeaseRenewalAdvice: syncView.LeaseRenewalAdvice,
		RecoveryPending:    syncView.RecoveryPending,
		RecoveryReadyMs:    syncView.RecoveryReadyMs,
		SummaryText:        secSummary,
		LeaseEndMs:         syncView.LeaseEndMs,
	}
	return vm
}

func buildRecoveryBannerText(isManager bool, readyMs int64) *corev1.Text {
	if !isManager {
		return text.Msg(text.KeySettingsRecoveryWaitingBanner)
	}
	if readyMs > 0 {
		return text.Msg(
			text.KeySecuritySomeoneIsRequestingManagementTakeoverWithARecoveryCode,
			text.ArgTimestamp("value", readyMs, corev1.TimestampStyle_TIMESTAMP_STYLE_DATE_TIME),
		)
	}
	return text.Msg(
		text.KeySecuritySomeoneIsRequestingManagementTakeoverWithARecoveryCode,
		text.ArgText("value", text.Msg(text.KeySecurityDuration48Hours)),
	)
}

func canPrepareHandoff(isManager bool, selfID string, devices []*world.SyncDevice) bool {
	if isManager || selfID == "" {
		return false
	}
	for _, d := range devices {
		if d != nil && d.DeviceID == selfID && d.Kind == v1.DeviceKind_DEVICE_KIND_CLIENT {
			return true
		}
	}
	return false
}
