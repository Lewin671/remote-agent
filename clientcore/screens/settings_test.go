package screens

import (
	"slices"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestBuildDevicesAndSettingsExcludeMachinesFromClientRows(t *testing.T) {
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
	st.World.Connection = lists.ConnConnected
	st.World.Machines = []*lists.Machine{
		{ID: "m1", Online: true, Meta: &v1.MachineMeta{Hostname: "BuildBox"}},
	}

	sv := &world.SyncState{
		SelfDeviceID:      "c1",
		AuthorityDeviceID: "c1",
		IsManager:         true,
		Devices: []*world.SyncDevice{
			{
				DeviceID:   "m1",
				Kind:       v1.DeviceKind_DEVICE_KIND_MACHINE,
				Trusted:    true,
				Registered: true,
				Meta:       &v1.DeviceMeta{Name: "BuildBox"},
			},
			{
				DeviceID:   "m-incomplete",
				Kind:       v1.DeviceKind_DEVICE_KIND_MACHINE,
				Trusted:    true,
				Registered: false,
				Meta:       &v1.DeviceMeta{Name: "JoiningMac"},
			},
			{
				DeviceID:   "c1",
				Kind:       v1.DeviceKind_DEVICE_KIND_CLIENT,
				Trusted:    true,
				Registered: true,
				LastSeenMs: 1_700_000_000_000,
				Meta:       &v1.DeviceMeta{Platform: "web", Description: "Chrome on macOS"},
			},
		},
	}

	dvm := BuildDevices(st, sv, nil)
	if len(dvm.Clients) != 1 || dvm.Clients[0].DeviceId != "c1" {
		t.Fatalf("expected only client c1 in Clients, got %+v", dvm.Clients)
	}
	if dvm.GetClientsGroupLabel().GetKey() != text.KeySettingsClientsGroupPaired {
		t.Fatalf("ClientsGroupLabel = %q, want %q", dvm.GetClientsGroupLabel().GetKey(), text.KeySettingsClientsGroupPaired)
	}
	if dvm.GetUnfinishedGroupLabel().GetKey() != text.KeySettingsUnfinishedPairing {
		t.Fatalf("UnfinishedGroupLabel = %q, want %q", dvm.GetUnfinishedGroupLabel().GetKey(), text.KeySettingsUnfinishedPairing)
	}
	if dvm.GetUnfinishedGroupHint().GetKey() != text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode {
		t.Fatalf("UnfinishedGroupHint = %q, want %q", dvm.GetUnfinishedGroupHint().GetKey(), text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode)
	}
	if len(dvm.UnfinishedPairings) != 1 || dvm.UnfinishedPairings[0].DeviceId != "m-incomplete" || !dvm.UnfinishedPairings[0].TrailingWarning {
		t.Fatalf("expected incomplete trusted machine in UnfinishedPairings, got %+v", dvm.UnfinishedPairings)
	}
	detail := BuildClientDetail(st, sv, nil, "m-incomplete")
	if !detail.Found || !detail.Member || !detail.GetManagement().GetCanRemove() {
		t.Fatalf("expected unfinished machine pairing detail to be removable, got %+v", detail)
	}
	if detail.ShowNameRow {
		t.Fatalf("expected unfinished machine pairing detail ShowNameRow=false")
	}
	if detail.GetRoleLabel().GetKey() != text.KeySettingsUnfinishedPairing {
		t.Fatalf("unfinished machine RoleLabel = %q, want %q", detail.GetRoleLabel().GetKey(), text.KeySettingsUnfinishedPairing)
	}
	if detail.GetManagementHint().GetKey() != text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode {
		t.Fatalf("unfinished machine ManagementHint = %q, want %q", detail.GetManagementHint().GetKey(), text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode)
	}

	// A pairing that never finished sent no name: it is left empty in the list and in its details, for shells to call it a
	// new device rather than by its ID.
	sv.Devices = append(sv.Devices, &world.SyncDevice{
		DeviceID:   "4b5cb72cf559ecbf3593590a77aafc04",
		Kind:       v1.DeviceKind_DEVICE_KIND_CLIENT,
		Trusted:    true,
		Registered: false,
	})
	unnamedDetail := BuildClientDetail(st, sv, nil, "4b5cb72cf559ecbf3593590a77aafc04")
	if !unnamedDetail.Found || unnamedDetail.DisplayName != "" || unnamedDetail.ShortId != "…fc04" {
		t.Fatalf("expected an unnamed unfinished pairing to have no DisplayName, got %+v", unnamedDetail)
	}
	rows := BuildDevices(st, sv, nil).UnfinishedPairings
	if i := slices.IndexFunc(rows, func(r *corev1.ClientRowView) bool { return r.DeviceId == unnamedDetail.DeviceId }); i < 0 || rows[i].DisplayName != "" {
		t.Fatalf("expected the unnamed unfinished pairing's row to have no DisplayName, got %+v", rows)
	}
	if unnamedDetail.AddedText != nil {
		t.Fatalf("expected nil AddedText when CreatedMs == 0, got %+v", unnamedDetail.AddedText)
	}

	if len(dvm.Clients) != 1 || dvm.Clients[0].DeviceId != "c1" {
		t.Fatalf("expected only client c1 in Devices.Clients, got %+v", dvm.Clients)
	}
	if dvm.Clients[0].IconKind != corev1.ClientIconKind_CLIENT_ICON_KIND_BROWSER {
		t.Fatalf("expected Chrome on macOS client icon kind BROWSER, got %v", dvm.Clients[0].IconKind)
	}
	if dvm.UnfinishedPairings[0].IconKind != corev1.ClientIconKind_CLIENT_ICON_KIND_DESKTOP {
		t.Fatalf("expected unfinished machine icon kind DESKTOP, got %v", dvm.UnfinishedPairings[0].IconKind)
	}
}

func TestClassifyClientIcon(t *testing.T) {
	cases := []struct {
		name     string
		kind     v1.DeviceKind
		platform string
		desc     string
		want     corev1.ClientIconKind
	}{
		{"machine_always_desktop", v1.DeviceKind_DEVICE_KIND_MACHINE, "", "anything", corev1.ClientIconKind_CLIENT_ICON_KIND_DESKTOP},
		{"safari_on_ios", v1.DeviceKind_DEVICE_KIND_CLIENT, "web", "Safari on iOS", corev1.ClientIconKind_CLIENT_ICON_KIND_BROWSER},
		{"chrome_on_linux", v1.DeviceKind_DEVICE_KIND_CLIENT, "", "Chrome on Linux", corev1.ClientIconKind_CLIENT_ICON_KIND_BROWSER},
		{"chinese_browser", v1.DeviceKind_DEVICE_KIND_CLIENT, "", "浏览器 · macOS", corev1.ClientIconKind_CLIENT_ICON_KIND_BROWSER},
		{"web_platform_empty_desc", v1.DeviceKind_DEVICE_KIND_CLIENT, "web", "", corev1.ClientIconKind_CLIENT_ICON_KIND_BROWSER},
		{"ipad", v1.DeviceKind_DEVICE_KIND_CLIENT, "ios", "iOS 27.0 · iPad", corev1.ClientIconKind_CLIENT_ICON_KIND_TABLET},
		{"android_tablet", v1.DeviceKind_DEVICE_KIND_CLIENT, "android", "Android 16 · Galaxy Tablet", corev1.ClientIconKind_CLIENT_ICON_KIND_TABLET},
		{"iphone", v1.DeviceKind_DEVICE_KIND_CLIENT, "ios", "iOS 27.0 · iPhone", corev1.ClientIconKind_CLIENT_ICON_KIND_PHONE},
		{"pixel", v1.DeviceKind_DEVICE_KIND_CLIENT, "android", "Android 16 · Pixel 9", corev1.ClientIconKind_CLIENT_ICON_KIND_PHONE},
		{"desktop_client", v1.DeviceKind_DEVICE_KIND_CLIENT, "macos", "MacBook Pro", corev1.ClientIconKind_CLIENT_ICON_KIND_DESKTOP},
		{"empty_defaults_to_phone", v1.DeviceKind_DEVICE_KIND_CLIENT, "", "", corev1.ClientIconKind_CLIENT_ICON_KIND_PHONE},
	}
	for _, tc := range cases {
		if got := ClassifyClientIcon(tc.kind, tc.platform, tc.desc); got != tc.want {
			t.Errorf("%s: ClassifyClientIcon(%v, %q, %q) = %v, want %v", tc.name, tc.kind, tc.platform, tc.desc, got, tc.want)
		}
	}
}

func TestMissingOrEmptyMachinesReportLoadingUntilListedOrOffline(t *testing.T) {
	cases := []struct {
		name            string
		conn            lists.ConnectionKind
		listed          bool
		listFailed      bool
		unlinked        bool
		wantLoading     bool
		wantEmptyKey    string
		wantMissingKey  string
		wantQuotaKey    string
		wantPollState   corev1.MachinePollState
		wantStatusTitle string
	}{
		{
			name:            "connecting before machines listed reports loading",
			conn:            lists.ConnConnecting,
			listed:          false,
			wantLoading:     true,
			wantEmptyKey:    text.KeyCommonLoading,
			wantMissingKey:  text.KeyCommonLoading,
			wantQuotaKey:    text.KeyCommonLoading,
			wantPollState:   corev1.MachinePollState_MACHINE_POLL_STATE_LOADING,
			wantStatusTitle: text.KeyCommonLoading,
		},
		{
			name:            "offline before machines listed says why",
			conn:            lists.ConnOffline,
			listed:          false,
			wantLoading:     false,
			wantEmptyKey:    text.KeyConnectionNoServer,
			wantMissingKey:  text.KeyConnectionNoServer,
			wantQuotaKey:    text.KeyConnectionNoServer,
			wantPollState:   corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE,
			wantStatusTitle: text.KeyMachineStatusUnavailable,
		},
		{
			name:            "no network before machines listed says why",
			conn:            lists.ConnNoNetwork,
			listed:          false,
			wantLoading:     false,
			wantEmptyKey:    text.KeyConnectionNoNetwork,
			wantMissingKey:  text.KeyConnectionNoNetwork,
			wantQuotaKey:    text.KeyConnectionNoNetwork,
			wantPollState:   corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE,
			wantStatusTitle: text.KeyMachineStatusUnavailable,
		},
		{
			name:            "connected but the lists could not be read says why",
			conn:            lists.ConnConnected,
			listed:          false,
			listFailed:      true,
			wantLoading:     false,
			wantEmptyKey:    text.KeyErrorsConnectionTimedOut,
			wantMissingKey:  text.KeyErrorsConnectionTimedOut,
			wantQuotaKey:    text.KeyErrorsConnectionTimedOut,
			wantPollState:   corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE,
			wantStatusTitle: text.KeyMachineStatusUnavailable,
		},
		{
			name:            "listed with zero machines shows real empty and not-found",
			conn:            lists.ConnConnected,
			listed:          true,
			wantLoading:     false,
			wantEmptyKey:    text.KeySettingsEmptyComputersTitle,
			wantMissingKey:  text.KeySettingsDeviceNotFound,
			wantQuotaKey:    text.KeySettingsDeviceNotFound,
			wantPollState:   corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE,
			wantStatusTitle: text.KeyMachineStatusUnavailable,
		},
		{
			name:            "unlinked world never stays loading",
			conn:            lists.ConnConnected,
			listed:          false,
			unlinked:        true,
			wantLoading:     false,
			wantEmptyKey:    text.KeySettingsEmptyComputersTitle,
			wantMissingKey:  text.KeySettingsDeviceNotFound,
			wantQuotaKey:    text.KeySettingsDeviceNotFound,
			wantPollState:   corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE,
			wantStatusTitle: text.KeyMachineStatusUnavailable,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.World.Connection = tc.conn
			st.World.MachinesListed, st.World.IsManager = tc.listed, true
			if tc.listFailed {
				st.World.SessionListError, st.SessionListError = "timeout", world.Reason{Kind: world.ReasonConnectionTimedOut}
			}
			unlinkedFlag := tc.unlinked
			st.World.Unlinked = &unlinkedFlag
			sv := &world.SyncState{Unlinked: tc.unlinked}

			svm := BuildSettings(st, sv, nil)
			if svm.MachinesLoading != tc.wantLoading {
				t.Fatalf("Settings MachinesLoading=%v want %v", svm.MachinesLoading, tc.wantLoading)
			}
			if svm.GetEmptyMachinesText().GetKey() != tc.wantEmptyKey {
				t.Fatalf("Settings EmptyMachinesText=%q want %q", svm.GetEmptyMachinesText().GetKey(), tc.wantEmptyKey)
			}
			if want := tc.listed || tc.wantLoading; svm.GetCanAddDevice() != want {
				t.Fatalf("Settings offers to add a computer = %v, want %v", svm.GetCanAddDevice(), want)
			}

			wantDevicesEmpty := tc.wantEmptyKey
			if wantDevicesEmpty == text.KeySettingsEmptyComputersTitle {
				wantDevicesEmpty = text.KeySettingsNoComputersYet
			}
			dvm := BuildDevices(st, sv, nil)
			if dvm.MachinesLoading != tc.wantLoading {
				t.Fatalf("Devices MachinesLoading=%v want %v", dvm.MachinesLoading, tc.wantLoading)
			}
			if dvm.GetEmptyComputersText().GetKey() != wantDevicesEmpty {
				t.Fatalf("Devices EmptyComputersText=%q want %q", dvm.GetEmptyComputersText().GetKey(), wantDevicesEmpty)
			}

			mvm := BuildMachineSettings(st, sv, nil, "m-missing")
			if mvm.Loading != tc.wantLoading || mvm.GetOfflineOrMismatchBanner().GetKey() != tc.wantMissingKey {
				t.Fatalf("MachineSettings loading=%v banner=%q want (%v, %q)", mvm.Loading, mvm.GetOfflineOrMismatchBanner().GetKey(), tc.wantLoading, tc.wantMissingKey)
			}

			qvm := BuildQuota(st, sv, "m-missing", 0)
			if qvm.Loading != tc.wantLoading || qvm.GetEmptyText().GetKey() != tc.wantQuotaKey {
				t.Fatalf("Quota loading=%v empty=%q want (%v, %q)", qvm.Loading, qvm.GetEmptyText().GetKey(), tc.wantLoading, tc.wantQuotaKey)
			}

			msvm := BuildMachineStatus(st, nil, "m-missing")
			if msvm.PollState != tc.wantPollState || msvm.GetUnavailableTitle().GetKey() != tc.wantStatusTitle {
				t.Fatalf("MachineStatus poll=%v title=%q want (%v, %q)", msvm.PollState, msvm.GetUnavailableTitle().GetKey(), tc.wantPollState, tc.wantStatusTitle)
			}
		})
	}
}

// The page's middle says that the status cannot be read; the line under the name says how the computer is.
func TestUnreadableMachineStatusSaysHowTheComputerIs(t *testing.T) {
	for _, tc := range []struct {
		online bool
		badge  string
	}{{true, text.KeyCommonOnline}, {false, text.KeySettingsOffline}} {
		st := NewState(nil)
		st.World.Connection, st.World.MachinesListed = lists.ConnConnected, true
		st.World.Machines = []*lists.Machine{{ID: "m", Online: tc.online, Meta: &v1.MachineMeta{Capabilities: &v1.MachineCapabilities{MachineStatus: true}}}}
		vm := BuildMachineStatus(st, &MachinePollFeed{State: corev1.MachinePollState_MACHINE_POLL_STATE_UNAVAILABLE}, "m")
		if vm.GetUnavailableTitle().GetKey() != text.KeyMachineStatusUnavailable || vm.GetStatusBadge().GetKey() != tc.badge || vm.GetShowRetry() != tc.online {
			t.Fatalf("online=%v: title=%v badge=%v retry=%v", tc.online, vm.GetUnavailableTitle(), vm.GetStatusBadge(), vm.GetShowRetry())
		}
	}
}

// While this client is itself only just connecting, no page of a computer says that it is offline, and none that it is online.
func TestComputerPagesWhileThisClientConnects(t *testing.T) {
	now := int64(1_791_633_600_000)
	for _, tc := range []struct {
		name                   string
		conn                   lists.ConnectionKind
		online, grace, unknown bool
		word                   string
		wantOffline            bool
	}{
		{"cold start", lists.ConnConnecting, false, false, true, text.KeyConnectionConnectingConnCheck, false},
		{"cold start, connected but the lists are not here", lists.ConnConnected, false, false, true, text.KeyConnectionConnectingConnCheck, false},
		{"just returned to the app", lists.ConnReconnecting, true, true, false, text.KeyCommonOnline, false},
		{"offline", lists.ConnConnected, false, false, false, text.KeySettingsOffline, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reachable, unlinked := false, tc.grace
			st := NewState(nil)
			st.Cal = lists.Calendar{NowMs: now}
			st.DisplayGrace, st.ReachabilityUnknown = tc.grace, tc.unknown
			st.World.Connection, st.World.ClientVersion, st.World.Unlinked = tc.conn, 18, &unlinked
			st.World.Machines = []*lists.Machine{{
				ID: "m", Online: tc.online, Reachable: &reachable, Unlinked: &unlinked, ReachabilityUnknown: tc.unknown,
				Meta: &v1.MachineMeta{
					Hostname: "Studio", ProtocolVersion: 18, Capabilities: &v1.MachineCapabilities{MachineStatus: true, UsageStats: true},
					Agents: []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CODEX, Version: "0.90.0"}},
					Quotas: []*v1.AgentQuota{{
						Agent: v1.Agent_AGENT_CODEX, State: v1.QuotaState_QUOTA_STATE_OK, ObservedMs: now,
						Windows: []*v1.QuotaWindow{{Name: "primary", UsedPercent: ptrF64(20), ResetsAtMs: now + 3_600_000}},
					}},
				},
			}}
			says := func(what string, txt *corev1.Text, key string) {
				t.Helper()
				if !strings.Contains(txt.String(), key) {
					t.Errorf("%s = %v, want %s", what, txt, key)
				}
			}
			same := func(what string, got, want any) {
				t.Helper()
				if got != want {
					t.Errorf("%s = %v, want %v", what, got, want)
				}
			}

			sv := &world.SyncState{AuthorityDeviceID: "authority", DevicesListed: !tc.unknown}
			settings := BuildSettings(st, sv, nil)
			same("settings names the manager by its ID", !text.IsEmpty(settings.Security.SummaryText), !tc.unknown)
			card := settings.Machines[0]
			says("card", card.StatusText, tc.word)
			same("card online", card.Online, tc.online)
			same("card dimmed", card.Dimmed, tc.wantOffline)
			same("card keeps its quotas", len(card.QuotaItems) > 0, !tc.wantOffline)

			page := BuildMachineSettings(st, sv, nil, "m")
			same("page says where it is managed", !text.IsEmpty(page.Management.ExplanationText), !tc.unknown)
			says("page", page.HeaderSubtitle, tc.word)
			same("page offline banner", !text.IsEmpty(page.OfflineOrMismatchBanner), tc.wantOffline)
			same("page loading", page.SettingsLoading, !tc.wantOffline)
			same("page editable", page.Editable, false)

			status := BuildMachineStatus(st, nil, "m")
			same("status unavailable", status.ScreenState == corev1.MachineStatusScreenState_MACHINE_STATUS_SCREEN_STATE_UNAVAILABLE, tc.wantOffline)

			use := BuildUsageView(st, &corev1.UsageScreenRequest{MachineId: "m"})
			same("usage says offline", use.GetSubtitle().GetKey() == text.KeyUsageSubtitleOffline, tc.wantOffline)
			same("usage loading", use.EmptyKind == corev1.UsageEmptyKind_USAGE_EMPTY_KIND_LOADING, !tc.wantOffline)

			quotas := BuildQuota(st, nil, "m", 0)
			says("quota", quotas.Subtitle, tc.word)
			same("quota offline notice", !text.IsEmpty(quotas.OfflineNotice), tc.wantOffline)
		})
	}
}

func ptrF64(v float64) *float64 { return &v }

func TestSettingsRedesignProjections(t *testing.T) {
	now := int64(1_791_633_600_000)
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: now, TodayStartMs: now - 10_800_000}
	st.World.Connection = lists.ConnConnected
	st.World.ClientVersion = 18
	st.World.MachinesListed = true
	st.World.Machines = []*lists.Machine{
		{
			ID:     "m-online",
			Online: true,
			Meta: &v1.MachineMeta{
				Hostname:        "BuildBox",
				ProtocolVersion: 18,
				Capabilities:    &v1.MachineCapabilities{MachineStatus: true, CliSwitches: true, UsageStats: true},
				DiskStatus:      &v1.DiskStatus{AvailableBytes: 3_100_000_000, TotalBytes: 500_000_000_000},
				Agents: []*v1.AgentInfo{
					{Agent: v1.Agent_AGENT_CODEX, Version: "0.90.0", Verified: true},
					{Agent: v1.Agent_AGENT_CLAUDE, Version: "2.1.0", Verified: true},
					{Agent: v1.Agent_AGENT_ANTIGRAVITY, Version: "1.4.0", Verified: true},
				},
				DisabledAgents: []v1.Agent{v1.Agent_AGENT_ANTIGRAVITY},
				Quotas: []*v1.AgentQuota{
					{
						Agent: v1.Agent_AGENT_CODEX, State: v1.QuotaState_QUOTA_STATE_OK, ObservedMs: now - 60_000,
						Windows: []*v1.QuotaWindow{{Name: "primary", UsedPercent: ptrF64(82), ResetsAtMs: now + 3_600_000}},
					},
					{
						Agent: v1.Agent_AGENT_CLAUDE, State: v1.QuotaState_QUOTA_STATE_OK, ObservedMs: now - 60_000,
						Windows: []*v1.QuotaWindow{{Name: "seven_day", UsedPercent: ptrF64(46), ResetsAtMs: now + 3_600_000}},
					},
					{
						Agent: v1.Agent_AGENT_ANTIGRAVITY, State: v1.QuotaState_QUOTA_STATE_OK, ObservedMs: now - 60_000,
						Windows: []*v1.QuotaWindow{{Name: "gemini-5h", UsedPercent: ptrF64(90), ResetsAtMs: now + 3_600_000}},
					},
				},
			},
		},
		{
			ID:     "m-mismatch",
			Online: true,
			Meta: &v1.MachineMeta{
				Hostname:        "OldLab",
				ProtocolVersion: 15,
			},
		},
		{
			ID:         "m-offline",
			Online:     false,
			LastSeenMs: now - 7_200_000,
			Meta: &v1.MachineMeta{
				Hostname:        "SleepBox",
				ProtocolVersion: 18,
				Quotas: []*v1.AgentQuota{
					{
						Agent: v1.Agent_AGENT_CODEX, State: v1.QuotaState_QUOTA_STATE_OK, ObservedMs: now - 60_000,
						Windows: []*v1.QuotaWindow{{Name: "primary", UsedPercent: ptrF64(95), ResetsAtMs: now + 3_600_000}},
					},
				},
			},
		},
	}

	st.World.Machines = append(st.World.Machines, &lists.Machine{
		ID:       "m-removed",
		Archived: true,
		Meta:     &v1.MachineMeta{Hostname: "ArchivedMac", ProtocolVersion: 16},
	})

	sv := &world.SyncState{
		SelfDeviceID:      "c-self",
		AuthorityDeviceID: "c-auth",
		IsManager:         false,
		RecoveryPending:   true,
		Devices: []*world.SyncDevice{
			{DeviceID: "c-self", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, Trusted: true, Registered: true},
			{DeviceID: "c-auth", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, Trusted: true, Registered: true, Meta: &v1.DeviceMeta{Name: "Pixel 9"}},
			{DeviceID: "c-pending", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, Trusted: true, Registered: false},
		},
	}

	extra := NewSettingsExtra()
	extra.Notifications.Permission = corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_DENIED

	vm := BuildSettings(st, sv, extra)
	if vm.GetMachineCountText().GetKey() != text.KeySettingsMachineCount {
		t.Fatalf("expected machine_count_text when >2 machines, got %+v", vm.GetMachineCountText())
	}
	if !vm.ClientsSummaryWarn || vm.GetClientsSummaryText().GetKey() != text.KeySettingsClientsSummaryPending {
		t.Fatalf("unexpected client summary: warn=%v text=%+v", vm.ClientsSummaryWarn, vm.GetClientsSummaryText())
	}
	if !vm.Notifications.SummaryWarn || vm.Notifications.GetSummaryText().GetKey() != text.KeySettingsNotificationsSummaryUnreachable {
		t.Fatalf("unexpected notifications summary: warn=%v text=%+v", vm.Notifications.SummaryWarn, vm.Notifications.GetSummaryText())
	}
	if vm.GetRecoveryBannerText().GetKey() != text.KeySettingsRecoveryWaitingBanner {
		t.Fatalf("expected non-manager recovery banner, got %+v", vm.GetRecoveryBannerText())
	}
	if vm.Security.GetSummaryText().GetKey() != text.KeySettingsSecuritySummaryNonAuthority {
		t.Fatalf("expected concise non-authority summary, got %+v", vm.Security.GetSummaryText())
	}

	byID := map[string]*corev1.MachineListCardView{}
	for _, mc := range vm.Machines {
		byID[mc.MachineId] = mc
	}

	on := byID["m-online"]
	if on.StatusDot != corev1.MachineStatusDot_MACHINE_STATUS_DOT_GREEN_LIVE || on.Dimmed || len(on.Alerts) != 1 || len(on.QuotaItems) != 2 {
		t.Fatalf("unexpected online card: dot=%v dimmed=%v alerts=%+v quotas=%+v", on.StatusDot, on.Dimmed, on.Alerts, on.QuotaItems)
	}
	if on.Alerts[0].Kind != corev1.MachineAlertKind_MACHINE_ALERT_KIND_DISK_LOW || on.Alerts[0].GetText().GetKey() != text.KeySettingsMachineSubDiskAlert || !on.Alerts[0].Warn {
		t.Fatalf("expected disk warn alert first, got %+v", on.Alerts[0])
	}
	if !on.QuotaItems[0].Warn || on.QuotaItems[0].RemainingPercent != 18 || on.QuotaItems[1].Warn || on.QuotaItems[1].RemainingPercent != 54 {
		t.Fatalf("expected Codex 18%% warn=true and Claude 54%% warn=false, got %+v", on.QuotaItems)
	}

	mm := byID["m-mismatch"]
	if mm.Dimmed || mm.StatusDot != corev1.MachineStatusDot_MACHINE_STATUS_DOT_ORANGE_STATIC || mm.GetStatusText().GetKey() != text.KeySettingsStatusNeedsUpdate {
		t.Fatalf("unexpected mismatch card: %+v", mm)
	}
	if len(mm.Alerts) != 1 || mm.Alerts[0].Kind != corev1.MachineAlertKind_MACHINE_ALERT_KIND_PROTOCOL_MISMATCH || mm.Alerts[0].GetText().GetKey() != text.KeySettingsMachineSubVersionMismatch {
		t.Fatalf("expected daemon mismatch alert, got %+v", mm.Alerts)
	}

	off := byID["m-offline"]
	if !off.Dimmed || off.StatusDot != corev1.MachineStatusDot_MACHINE_STATUS_DOT_GRAY_STATIC || len(off.Alerts) != 0 || len(off.QuotaItems) != 0 || off.GetStatusText().GetKey() != text.KeyTimeHoursAgo {
		t.Fatalf("unexpected offline card (must be dimmed & omit stale quotas): %+v", off)
	}

	rem := byID["m-removed"]
	if !rem.Dimmed || rem.StatusDot != corev1.MachineStatusDot_MACHINE_STATUS_DOT_UNSPECIFIED || rem.GetStatusText().GetKey() != text.KeySettingsStatusRemoved || rem.GetSecondaryNote().GetKey() != text.KeySettingsMachineSubRemoved {
		t.Fatalf("unexpected removed card: %+v", rem)
	}

	// Notification summary table-driven check
	notifCases := []struct {
		name     string
		prefs    NotificationPrefs
		wantKey  string
		wantWarn bool
	}{
		{"ios_unsupported_calm", NotificationPrefs{Supported: false, NotifyAttention: true}, text.KeySettingsNotificationsSummaryOff, false},
		{"all_off", NotificationPrefs{Supported: true}, text.KeySettingsNotificationsSummaryOff, false},
		{"pending_only", NotificationPrefs{Supported: true, NotifyAttention: true}, text.KeySettingsNotificationsSummaryPendingOnly, false},
		{"all_on", NotificationPrefs{Supported: true, NotifyAttention: true, NotifyTurnEnded: true}, text.KeySettingsNotificationsSummaryOn, false},
		{"push_failed", NotificationPrefs{Supported: true, NotifyAttention: true, PushState: corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED}, text.KeySettingsNotificationsSummaryUnreachable, true},
	}
	for _, tc := range notifCases {
		nv := buildNotificationsView(tc.prefs, false)
		if nv.GetSummaryText().GetKey() != tc.wantKey || nv.SummaryWarn != tc.wantWarn {
			t.Fatalf("notif %s: got (%q, %v), want (%q, %v)", tc.name, nv.GetSummaryText().GetKey(), nv.SummaryWarn, tc.wantKey, tc.wantWarn)
		}
	}
}

func TestMachineSettingsRedesignProjections(t *testing.T) {
	now := int64(1_791_633_600_000)
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: now}
	st.World.Connection = lists.ConnConnected
	st.World.ClientVersion = 18
	st.World.Machines = []*lists.Machine{
		{
			ID:     "1234567890abcdef",
			Online: true,
			Meta: &v1.MachineMeta{
				Hostname:        "Studio",
				ProtocolVersion: 18,
				Capabilities:    &v1.MachineCapabilities{MachineStatus: true, CliSwitches: true, UsageStats: true},
				DiskStatus:      &v1.DiskStatus{AvailableBytes: 3_000_000_000, TotalBytes: 100_000_000_000},
				Agents: []*v1.AgentInfo{
					{Agent: v1.Agent_AGENT_CODEX, Version: "0.90.0", Verified: true},
					{Agent: v1.Agent_AGENT_CLAUDE, Version: "2.1.0", Verified: false},
				},
				DisabledAgents: []v1.Agent{v1.Agent_AGENT_CLAUDE},
				Quotas: []*v1.AgentQuota{
					{
						Agent: v1.Agent_AGENT_CODEX, State: v1.QuotaState_QUOTA_STATE_OK, ObservedMs: now - 10_000,
						Windows: []*v1.QuotaWindow{{Name: "primary", UsedPercent: ptrF64(100), ResetsAtMs: now + 3_000_000}},
					},
				},
				Projects: []*v1.ProjectSummary{
					{Path: "/code/app", LatestCreatedMs: now - 1000},
					{Path: "/code/hidden", LatestCreatedMs: now - 2000},
				},
			},
		},
	}
	st.World.Prefs = &v1.ProjectPrefs{
		Hidden: []*v1.ProjectPref{{Path: "/code/hidden"}},
	}
	st.MachineSettings["1234567890abcdef"] = &SettingsCacheEntry{
		Loaded: true,
		Settings: &v1.DaemonSettings{
			DefaultModel:          "gpt-6-astra",
			DefaultMode:           v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS,
			ImageUploadQuotaBytes: 500 * 1024 * 1024,
		},
	}
	st.UsageSnapshots[UsageCacheKey{MachineID: "1234567890abcdef", Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS}] = &UsageSnapshotEntry{
		Live: &v1.UsageStatsResponse{
			Series: []*v1.UsageSeries{
				{Agent: v1.Agent_AGENT_CODEX, Model: "m1", Current: &v1.UsagePeriodSummary{UsageRequestCount: 2, OutputTokens: 1_500_000}},
				{Agent: v1.Agent_AGENT_CLAUDE, Model: "c1", Current: &v1.UsagePeriodSummary{UsageRequestCount: 3, OutputTokens: 9_000_000}}, // disabled -> excluded
			},
		},
	}

	extra := NewSettingsExtra()
	mExtra := extra.EnsureMachine("1234567890abcdef")
	mExtra.ImageStorage = &v1.ImageStorageUsage{
		UploadBytes:           400 * 1024 * 1024,
		CacheBytes:            50 * 1024 * 1024,
		EmergencyReserveBytes: 32 * 1024 * 1024,
		ReclaimableBytes:      100 * 1024 * 1024,
	}
	st.DirectReportFn = func(machineID string) (bool, *corev1.DirectRouteReport, bool) {
		if machineID != "1234567890abcdef" {
			return false, nil, false
		}
		return true, &corev1.DirectRouteReport{
			Enabled:        true,
			Capable:        true,
			State:          corev1.DirectRouteState_DIRECT_ROUTE_STATE_CONNECTED,
			Reason:         corev1.DirectRouteReason_DIRECT_ROUTE_REASON_NO_TRAVERSAL,
			HasRelayReadMs: true,
			RelayReadMs:    184,
		}, true
	}

	sv := &world.SyncState{
		SelfDeviceID:      "c-self",
		AuthorityDeviceID: "c-auth",
		IsManager:         false,
		Devices: []*world.SyncDevice{
			{DeviceID: "c-auth", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, Trusted: true, Registered: true, Meta: &v1.DeviceMeta{Name: "Pixel 9"}},
		},
	}

	vm := BuildMachineSettings(st, sv, extra, "1234567890abcdef")
	if vm.ShortId != "…90abcdef" {
		t.Fatalf("expected 8-char ShortId, got %q", vm.ShortId)
	}
	if !vm.StatusCardWarn || vm.GetStatusCardBadge().GetKey() != text.KeySettingsStatusCardDiskTight {
		t.Fatalf("expected disk tight badge, got warn=%v badge=%+v", vm.StatusCardWarn, vm.GetStatusCardBadge())
	}
	if vm.GetUsageTokensText().GetLiteral() != "150万" {
		t.Fatalf("expected UsageTokensText=150万 (excluding disabled Claude), got %+v", vm.GetUsageTokensText())
	}
	if len(vm.QuotaRows) != 1 || !vm.QuotaRows[0].SummaryPrimaryWarn {
		t.Fatalf("expected 1 exhausted Codex quota row with warn=true, got %+v", vm.QuotaRows)
	}
	if len(vm.CliVersions) != 2 {
		t.Fatalf("expected 2 CliVersions, got %d", len(vm.CliVersions))
	}
	codexCli := vm.CliVersions[0]
	if !codexCli.DefaultModeDanger || codexCli.GetDefaultModeLabel().GetKey() != text.KeyModesFullAccess {
		t.Fatalf("expected Codex DefaultModeDanger=true full_access, got %+v", codexCli)
	}
	var hasFullChoice bool
	for _, mc := range codexCli.GetDefaults().GetModeChoices() {
		if mc.Mode == v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS && mc.Danger {
			hasFullChoice = true
		}
	}
	if !hasFullChoice {
		t.Fatalf("expected FULL_ACCESS danger option in Codex defaults")
	}
	if vm.Connection.GetRowValueText().GetKey() != text.KeyTransportRowRelayMs {
		t.Fatalf("expected direct row relay_ms, got %+v", vm.Connection.GetRowValueText())
	}
	if !vm.AttachmentStorage.SummaryWarn || vm.AttachmentStorage.ReservePercent == 0 || vm.AttachmentStorage.GetSummaryText().GetKey() != text.KeySettingsStorageSummaryPair {
		t.Fatalf("expected a nearly full store to warn, got %+v", vm.AttachmentStorage)
	}
	mExtra.ImageStorage = &v1.ImageStorageUsage{UploadBytes: 10 * 1024 * 1024, EmergencyReserveBytes: 32 * 1024 * 1024}
	if got := buildAttachmentStorageView(500*1024*1024, mExtra, true); got.SummaryWarn || !got.ShowEmergencyReserve {
		t.Fatalf("a kept reserve is the healthy state, not a warning: %+v", got)
	}
	if vm.ProjectCount != 1 {
		t.Fatalf("expected ProjectCount=1 excluding hidden, got %d", vm.ProjectCount)
	}
	if vm.Management.GetExplanationText().GetKey() != text.KeySettingsRemoveNonAuthorityFooter {
		t.Fatalf("expected non-authority explanation footer, got %+v", vm.Management.GetExplanationText())
	}

	projVM := BuildProject(st, "1234567890abcdef", "")
	if projVM.GetManage().GetProjectCount() != 1 || projVM.GetManage().GetFilterMachineId() != "1234567890abcdef" {
		t.Fatalf("expected filtered ManageProjects count=1, got %+v", projVM.GetManage())
	}

	// Verify loading placeholders ("—") when usage snapshots and image storage stats haven't arrived yet.
	clear(st.UsageSnapshots)
	loadingVM := BuildMachineSettings(st, sv, nil, "1234567890abcdef")
	if loadingVM.GetUsageEmptyText().GetLiteral() != "—" {
		t.Fatalf("expected UsageEmptyText='—' while snapshots missing, got %+v", loadingVM.GetUsageEmptyText())
	}
	if loadingVM.GetAttachmentStorage().GetSummaryText().GetLiteral() != "—" {
		t.Fatalf("expected AttachmentStorage.SummaryText='—' while storage missing, got %+v", loadingVM.GetAttachmentStorage().GetSummaryText())
	}

	// Verify SaveUnknown fills SaveError with the reload guidance copy when no explicit SaveError is set.
	unknownExtra := NewSettingsExtra()
	unknownExtra.EnsureMachine("1234567890abcdef").SaveUnknown = true
	unknownVM := BuildMachineSettings(st, sv, unknownExtra, "1234567890abcdef")
	if !unknownVM.SaveUnknown || unknownVM.GetSaveError().GetKey() != text.KeySettingsIosUnsureWhetherTheComputerSavedThisChangeReloadTo {
		t.Fatalf("expected SaveUnknown default banner text, got unknown=%v err=%+v", unknownVM.SaveUnknown, unknownVM.GetSaveError())
	}

	// Verify Step 2 core fields on Settings / Devices / ConnCheck / MachineSettings.
	sv.DevicesLoadFailed = true
	sv.DevicesErrorText = text.Plain("devices rpc failed")
	sv.HasHandoffOffer = true
	sv.RecoveryStatusStale = true
	sv.LeaseEndMs = now + 600_000
	sv.NetworkAvailable = true
	sv.EverOnline = true
	sv.ConnectFailures = 2
	sv.ConnectionStartedAtMs = now - 5_000
	sv.ConnectionStep = text.Plain("step")
	sv.ServerURL = "https://relay.example.com:8443/v1/"
	sv.DirectReadyMachines = map[string]bool{"1234567890abcdef": true}
	sv.Devices = append(sv.Devices, &world.SyncDevice{DeviceID: "1234567890abcdef", Kind: v1.DeviceKind_DEVICE_KIND_MACHINE, Trusted: true, Registered: true})
	setVM := BuildSettings(st, sv, nil)
	if setVM.Security.LeaseEndMs != now+600_000 {
		t.Fatalf("unexpected SecuritySummaryView fields: %+v", setVM.Security)
	}
	if setVM.ConnCheck.ServerHost != "relay.example.com:8443" ||
		setVM.ConnCheck.GetLocalNetworkText().GetKey() != text.KeyConnectionWorking ||
		setVM.ConnCheck.LocalNetworkDot != corev1.MachineStatusDot_MACHINE_STATUS_DOT_GREEN_LIVE {
		t.Fatalf("unexpected ConnCheckSummaryView fields: %+v", setVM.ConnCheck)
	}
	// Disconnected + active connection step populates live sec_elapsed in DisconnectedHintText.
	stDisc := *st
	stDisc.World.Connection = lists.ConnReconnecting
	discVM := BuildSettings(&stDisc, sv, nil)
	if !discVM.ConnCheck.IsConnecting || discVM.ConnCheck.GetDisconnectedHintText().GetKey() != text.KeyConnectionSecElapsed {
		t.Fatalf("expected live sec_elapsed when connecting, got %+v", discVM.ConnCheck)
	}
	if got := discVM.ConnCheck.GetDisconnectedHintText().GetArgs()[2].GetIntValue(); got != 5 {
		t.Fatalf("expected elapsed=5s, got %d (%+v)", got, discVM.ConnCheck.GetDisconnectedHintText())
	}
	if len(setVM.Machines) == 0 || !setVM.Machines[0].InDeviceDirectory || !setVM.Machines[0].DirectReady || setVM.Machines[0].Disambiguator != "" {
		t.Fatalf("expected InDeviceDirectory, DirectReady, and no Disambiguator on a uniquely named machine card, got %+v", setVM.Machines)
	}
	devVM := BuildDevices(st, sv, nil)
	if !devVM.LoadFailed || devVM.GetErrorText().GetLiteral() != "devices rpc failed" || devVM.LeaseEndMs != now+600_000 {
		t.Fatalf("unexpected DevicesViewModel fields: %+v", devVM)
	}
}

func TestOfflineNetworkDoesNotShowRemovedBannerOrRemovedMachines(t *testing.T) {
	now := int64(1_700_000_000_000)
	unlinkedTrue := true
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: now}
	st.World.Connection = lists.ConnNoNetwork
	st.World.MachinesListed = true
	st.World.Unlinked = &unlinkedTrue
	st.Removed = false
	st.World.Machines = []*lists.Machine{
		{
			ID:         "m-active",
			Online:     false,
			Unlinked:   &unlinkedTrue,
			Archived:   false,
			LastSeenMs: now - 60_000,
			Meta:       &v1.MachineMeta{Hostname: "WorkMac", ProtocolVersion: 18},
		},
		{
			ID:       "m-archived",
			Online:   false,
			Unlinked: &unlinkedTrue,
			Archived: true,
			Meta:     &v1.MachineMeta{Hostname: "OldMac", ProtocolVersion: 18},
		},
	}
	sv := &world.SyncState{
		SelfDeviceID: "c1",
		Unlinked:     true,
		Removed:      false,
	}

	svm := BuildSettings(st, sv, nil)
	if !svm.Unlinked {
		t.Fatalf("expected Settings.Unlinked=true while network is down")
	}
	if svm.GetUnlinkedBannerText() != nil {
		t.Fatalf("offline network must not show removed-from-account banner, got %+v", svm.GetUnlinkedBannerText())
	}
	byID := map[string]*corev1.MachineListCardView{}
	for _, mc := range svm.Machines {
		byID[mc.MachineId] = mc
	}
	if !byID["m-active"].Member || byID["m-active"].GetStatusText().GetKey() == text.KeySettingsStatusRemoved {
		t.Fatalf("active machine must not be marked removed while phone is offline: %+v", byID["m-active"])
	}
	if byID["m-archived"].Member || byID["m-archived"].GetStatusText().GetKey() != text.KeySettingsStatusRemoved {
		t.Fatalf("archived machine must still be marked removed: %+v", byID["m-archived"])
	}

	mvm := BuildMachineSettings(st, sv, nil, "m-active")
	if !mvm.Member || mvm.GetRemovedBanner() != nil {
		t.Fatalf("active machine detail must not show removed banner while phone is offline: %+v", mvm)
	}

	// Contrast: when the device is actually removed from the account, the banner IS shown.
	st.Removed = true
	sv.Removed = true
	svmRemoved := BuildSettings(st, sv, nil)
	if svmRemoved.GetUnlinkedBannerText().GetKey() != text.KeySettingsThisDeviceWasRemovedFromTheAccount {
		t.Fatalf("removed account must show removed-from-account banner, got %+v", svmRemoved.GetUnlinkedBannerText())
	}
}

// Disambiguator (last 4 chars without ellipsis) appears only when two computers share a name.
func TestMachineCardDisambiguatorOnlyForDuplicateNames(t *testing.T) {
	now := int64(1_791_633_600_000)
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: now, TodayStartMs: now - 10_800_000}
	st.World.Connection = lists.ConnConnected
	st.World.ClientVersion = 18
	st.World.MachinesListed = true
	mk := func(id, host string) *lists.Machine {
		return &lists.Machine{ID: id, Online: true, Meta: &v1.MachineMeta{
			Hostname: host, ProtocolVersion: 18,
			Quotas: []*v1.AgentQuota{{
				Agent: v1.Agent_AGENT_CLAUDE, State: v1.QuotaState_QUOTA_STATE_OK, ObservedMs: now - 60_000,
				Windows: []*v1.QuotaWindow{{Name: "seven_day", UsedPercent: ptrF64(30), ResetsAtMs: now + 3_600_000}},
			}},
		}}
	}
	st.World.Machines = []*lists.Machine{
		mk("aaaaaaaa111174c7", "Mac"),
		mk("bbbbbbbb2222a91e", "Mac"),
		mk("cccccccc33333333", "Studio"),
	}
	vm := BuildSettings(st, &world.SyncState{}, nil)
	if len(vm.Machines) != 3 {
		t.Fatalf("want 3 machine cards, got %d", len(vm.Machines))
	}
	wantDisambig := map[string]string{
		"aaaaaaaa111174c7": "74c7",
		"bbbbbbbb2222a91e": "a91e",
		"cccccccc33333333": "",
	}
	for _, c := range vm.Machines {
		if c.Disambiguator != wantDisambig[c.MachineId] {
			t.Fatalf("%s (%s): disambiguator=%q want %q", c.MachineId, c.Name, c.Disambiguator, wantDisambig[c.MachineId])
		}
		if len(c.QuotaItems) != 1 || c.QuotaItems[0].RemainingPercent != 70 || c.QuotaItems[0].GetValueText().GetKey() != text.KeyQuotaLeft {
			t.Fatalf("%s: unexpected quota items: %+v", c.MachineId, c.QuotaItems)
		}
	}

	// NewSession machine choices use the exact same duplicate-name disambiguator rule.
	ns := BuildNewSession(st, "")
	if got := ns.GetProjectName().GetKey(); got != text.KeyProjectsChoose {
		t.Fatalf("with no project yet, its place offers to choose one: got %q", got)
	}
	for _, ch := range ns.GetModelPanel().GetMachineChoices() {
		if ch.Disambiguator != wantDisambig[ch.MachineId] {
			t.Fatalf("new_session choice %s: disambiguator=%q want %q", ch.MachineId, ch.Disambiguator, wantDisambig[ch.MachineId])
		}
	}

	t.Run("case-insensitive trimmed names and last-4 suffix collision extension", func(t *testing.T) {
		st2 := NewState(nil)
		st2.Cal = lists.Calendar{NowMs: now}
		st2.World.Connection = lists.ConnConnected
		st2.World.ClientVersion = 18
		st2.World.Machines = []*lists.Machine{
			{ID: "aaaa1234", Online: true, Meta: &v1.MachineMeta{Hostname: "MacBook", ProtocolVersion: 18}},
			{ID: "bbbb1234", Online: true, Meta: &v1.MachineMeta{Hostname: "  macbook  ", ProtocolVersion: 18}},
			{ID: "xxab9999", Online: true, Meta: &v1.MachineMeta{Hostname: "Studio", ProtocolVersion: 18}},
			{ID: "yyab9999", Online: true, Meta: &v1.MachineMeta{Hostname: "STUDIO", ProtocolVersion: 18}},
			{ID: "unique01", Online: true, Meta: &v1.MachineMeta{Hostname: "UniqueBox", ProtocolVersion: 18}},
		}
		want := map[string]string{
			"aaaa1234": "a1234",
			"bbbb1234": "b1234",
			"xxab9999": "xab9999",
			"yyab9999": "yab9999",
			"unique01": "",
		}
		vm2 := BuildSettings(st2, &world.SyncState{}, nil)
		for _, c := range vm2.Machines {
			if c.Disambiguator != want[c.MachineId] {
				t.Fatalf("settings %s: disambiguator=%q want %q", c.MachineId, c.Disambiguator, want[c.MachineId])
			}
			if want[c.MachineId] != "" && c.GetDisambiguatorA11Y().GetKey() != text.KeySettingsMachineDisambiguatorA11Y {
				t.Fatalf("settings %s: expected disambiguator_a11y key, got %+v", c.MachineId, c.DisambiguatorA11Y)
			}
			if want[c.MachineId] == "" && c.DisambiguatorA11Y != nil {
				t.Fatalf("settings %s: expected nil disambiguator_a11y, got %+v", c.MachineId, c.DisambiguatorA11Y)
			}
		}
		ns2 := BuildNewSession(st2, "")
		for _, ch := range ns2.GetModelPanel().GetMachineChoices() {
			if ch.Disambiguator != want[ch.MachineId] {
				t.Fatalf("new_session %s: disambiguator=%q want %q", ch.MachineId, ch.Disambiguator, want[ch.MachineId])
			}
		}
	})
}

func TestMachineCardPlanBStatesAndConnCheckFooter(t *testing.T) {
	now := int64(1_791_633_600_000)

	t.Run("protocol mismatch distinguishes daemon-older vs client-older", func(t *testing.T) {
		cases := []struct {
			name        string
			machineVer  uint32
			wantAlert   string
			wantDirSign int32
		}{
			{"daemon older", 15, text.KeySettingsMachineSubVersionMismatch, -1},
			{"client older", 19, text.KeySettingsMachineSubVersionMismatchClient, 1},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st := NewState(nil)
				st.Cal = lists.Calendar{NowMs: now}
				st.World.Connection = lists.ConnConnected
				st.World.ClientVersion = 18
				st.World.Machines = []*lists.Machine{{
					ID: "m1", Online: true,
					Meta: &v1.MachineMeta{Hostname: "Lab", ProtocolVersion: tc.machineVer},
				}}
				vm := BuildSettings(st, &world.SyncState{}, nil)
				c := vm.Machines[0]
				if c.ProtocolMismatch != tc.wantDirSign || c.Dimmed {
					t.Fatalf("mismatch=%d dimmed=%v want (%d, false)", c.ProtocolMismatch, c.Dimmed, tc.wantDirSign)
				}
				if len(c.Alerts) != 1 || c.Alerts[0].Kind != corev1.MachineAlertKind_MACHINE_ALERT_KIND_PROTOCOL_MISMATCH || c.Alerts[0].GetText().GetKey() != tc.wantAlert {
					t.Fatalf("unexpected alerts: %+v", c.Alerts)
				}
				if len(c.QuotaItems) != 0 || c.DirectActive {
					t.Fatalf("mismatched machine must not show quotas or direct_active: %+v", c)
				}

				mvm := BuildMachineSettings(st, &world.SyncState{}, nil, "m1")
				if mvm.GetOfflineOrMismatchBanner().GetKey() != tc.wantAlert {
					t.Fatalf("MachineSettings banner=%q want %q", mvm.GetOfflineOrMismatchBanner().GetKey(), tc.wantAlert)
				}
			})
		}
	})

	t.Run("quota exhausted sets 0 percent, exhausted=true, warn=true, and exhausted value_text", func(t *testing.T) {
		st := NewState(nil)
		st.Cal = lists.Calendar{NowMs: now}
		st.World.Connection = lists.ConnConnected
		st.World.ClientVersion = 18
		st.World.Machines = []*lists.Machine{{
			ID: "m-ex", Online: true,
			Meta: &v1.MachineMeta{
				Hostname: "Work", ProtocolVersion: 18,
				Quotas: []*v1.AgentQuota{
					{
						Agent: v1.Agent_AGENT_CODEX, State: v1.QuotaState_QUOTA_STATE_OK, ObservedMs: now - 30_000,
						Windows: []*v1.QuotaWindow{{Name: "primary", UsedPercent: ptrF64(88), ResetsAtMs: now + 3_600_000}},
					},
					{
						Agent: v1.Agent_AGENT_CLAUDE, State: v1.QuotaState_QUOTA_STATE_OK, ObservedMs: now - 30_000,
						Windows: []*v1.QuotaWindow{{Name: "seven_day", UsedPercent: ptrF64(100), ResetsAtMs: now + 3_600_000}},
					},
				},
			},
		}}
		vm := BuildSettings(st, &world.SyncState{}, nil)
		qs := vm.Machines[0].QuotaItems
		if len(qs) != 2 {
			t.Fatalf("want 2 quota items, got %+v", qs)
		}
		if qs[0].Agent != v1.Agent_AGENT_CODEX || qs[0].RemainingPercent != 12 || !qs[0].Warn || qs[0].Exhausted || qs[0].GetValueText().GetKey() != text.KeyQuotaLeft {
			t.Fatalf("unexpected codex quota item: %+v", qs[0])
		}
		if qs[1].Agent != v1.Agent_AGENT_CLAUDE || qs[1].RemainingPercent != 0 || !qs[1].Warn || !qs[1].Exhausted || qs[1].GetValueText().GetKey() != text.KeyQuotaExhaustedQuota {
			t.Fatalf("unexpected claude exhausted quota item: %+v", qs[1])
		}
	})

	t.Run("direct_active and connCheck footer reflect active routes", func(t *testing.T) {
		directReport := &corev1.DirectRouteReport{
			Enabled:   true,
			Capable:   true,
			State:     corev1.DirectRouteState_DIRECT_ROUTE_STATE_CONNECTED,
			ReadRoute: corev1.DirectPathChoice_DIRECT_PATH_CHOICE_DIRECT,
			FileRoute: corev1.DirectPathChoice_DIRECT_PATH_CHOICE_DIRECT,
		}
		relayReport := &corev1.DirectRouteReport{
			Enabled:   true,
			Capable:   true,
			State:     corev1.DirectRouteState_DIRECT_ROUTE_STATE_NONE,
			Reason:    corev1.DirectRouteReason_DIRECT_ROUTE_REASON_NO_TRAVERSAL,
			ReadRoute: corev1.DirectPathChoice_DIRECT_PATH_CHOICE_RELAY,
			FileRoute: corev1.DirectPathChoice_DIRECT_PATH_CHOICE_RELAY,
		}
		backoffReport := &corev1.DirectRouteReport{
			Enabled:   true,
			Capable:   true,
			State:     corev1.DirectRouteState_DIRECT_ROUTE_STATE_CONNECTED,
			ReadRoute: corev1.DirectPathChoice_DIRECT_PATH_CHOICE_RELAY,
			FileRoute: corev1.DirectPathChoice_DIRECT_PATH_CHOICE_RELAY,
			ReadSlow:  true,
		}
		fileOnlyReport := &corev1.DirectRouteReport{
			Enabled:   true,
			Capable:   true,
			State:     corev1.DirectRouteState_DIRECT_ROUTE_STATE_CONNECTED,
			ReadRoute: corev1.DirectPathChoice_DIRECT_PATH_CHOICE_RELAY,
			FileRoute: corev1.DirectPathChoice_DIRECT_PATH_CHOICE_DIRECT,
		}

		cases := []struct {
			name          string
			reports       map[string]*corev1.DirectRouteReport
			directReady   bool
			m1ProtoVer    uint32
			wantDirect    map[string]bool
			wantFooterKey string
		}{
			{
				name:          "all online direct",
				reports:       map[string]*corev1.DirectRouteReport{"m1": directReport, "m2": directReport},
				wantDirect:    map[string]bool{"m1": true, "m2": true, "m3": false},
				wantFooterKey: text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures,
			},
			{
				name:          "mixed direct and relay",
				reports:       map[string]*corev1.DirectRouteReport{"m1": directReport, "m2": relayReport},
				wantDirect:    map[string]bool{"m1": true, "m2": false, "m3": false},
				wantFooterKey: text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures,
			},
			{
				name:          "all relay",
				reports:       map[string]*corev1.DirectRouteReport{"m1": relayReport, "m2": relayReport},
				wantDirect:    map[string]bool{"m1": false, "m2": false, "m3": false},
				wantFooterKey: text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures,
			},
			{
				name:          "direct ready channel in read backoff uses relay",
				reports:       map[string]*corev1.DirectRouteReport{"m1": backoffReport, "m2": backoffReport},
				directReady:   true,
				wantDirect:    map[string]bool{"m1": false, "m2": false, "m3": false},
				wantFooterKey: text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures,
			},
			{
				name:          "direct ready without route report stays relay",
				reports:       map[string]*corev1.DirectRouteReport{},
				directReady:   true,
				wantDirect:    map[string]bool{"m1": false, "m2": false, "m3": false},
				wantFooterKey: text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures,
			},
			{
				name:          "file-only direct does not enable direct_active or direct footer",
				reports:       map[string]*corev1.DirectRouteReport{"m1": fileOnlyReport, "m2": fileOnlyReport},
				wantDirect:    map[string]bool{"m1": false, "m2": false, "m3": false},
				wantFooterKey: text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures,
			},
			{
				name:          "protocol mismatch excludes machine from direct_active and direct footer",
				reports:       map[string]*corev1.DirectRouteReport{"m1": directReport, "m2": relayReport},
				m1ProtoVer:    15,
				wantDirect:    map[string]bool{"m1": false, "m2": false, "m3": false},
				wantFooterKey: text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st := NewState(nil)
				st.Cal = lists.Calendar{NowMs: now}
				st.World.Connection = lists.ConnConnected
				st.World.ClientVersion = 18
				m1Ver := tc.m1ProtoVer
				if m1Ver == 0 {
					m1Ver = 18
				}
				st.World.Machines = []*lists.Machine{
					{ID: "m1", Online: true, Meta: &v1.MachineMeta{Hostname: "Alpha", ProtocolVersion: m1Ver}},
					{ID: "m2", Online: true, Meta: &v1.MachineMeta{Hostname: "Beta", ProtocolVersion: 18}},
					{ID: "m3", Online: false, Meta: &v1.MachineMeta{Hostname: "Gamma", ProtocolVersion: 18}},
				}
				st.DirectReportFn = func(id string) (bool, *corev1.DirectRouteReport, bool) {
					r, ok := tc.reports[id]
					return true, r, ok
				}
				syncView := &world.SyncState{}
				if tc.directReady {
					syncView.DirectReadyMachines = map[string]bool{
						"m1": true,
						"m2": true,
					}
				}
				vm := BuildSettings(st, syncView, nil)
				if vm.GetConnCheck().GetFooterText().GetKey() != tc.wantFooterKey {
					t.Fatalf("footer=%q want %q", vm.GetConnCheck().GetFooterText().GetKey(), tc.wantFooterKey)
				}
				for _, m := range vm.Machines {
					if m.DirectActive != tc.wantDirect[m.MachineId] {
						t.Fatalf("%s: DirectActive=%v want %v", m.MachineId, m.DirectActive, tc.wantDirect[m.MachineId])
					}
					if m.DirectActive {
						if len(m.MetaSegments) != 2 || m.MetaSegments[1].Icon != corev1.MachineCardMetaIcon_MACHINE_CARD_META_ICON_DIRECT || m.MetaSegments[1].GetText().GetKey() != text.KeyTransportDirect {
							t.Fatalf("%s: expected direct meta segment, got %+v", m.MachineId, m.MetaSegments)
						}
					}
					hasRelay := false
					for _, seg := range m.MetaSegments {
						if seg.GetText().GetKey() == text.KeyTransportCardRelay {
							hasRelay = true
						}
					}
					wantRelay := m.MachineId != "m3" && !m.DirectActive && !(m.MachineId == "m1" && tc.m1ProtoVer != 0)
					if hasRelay != wantRelay {
						t.Fatalf("%s: relay meta segment=%v want %v (%+v)", m.MachineId, hasRelay, wantRelay, m.MetaSegments)
					}
				}
			})
		}
	})

	t.Run("appearance, meta segments, and unsupported connCheck footer come from Core", func(t *testing.T) {
		unsupportedReport := &corev1.DirectRouteReport{
			Enabled: false,
			Capable: false,
			State:   corev1.DirectRouteState_DIRECT_ROUTE_STATE_UNSUPPORTED,
		}
		for _, tc := range []struct {
			platform string
			wantKey  string
		}{
			{"ios", text.KeyTransportConnFooterUnsupportedApp},
			{"android", text.KeyTransportConnFooterUnsupportedApp},
			{"Mozilla/5.0", text.KeyTransportConnFooterUnsupportedBrowser},
		} {
			st := NewState(nil)
			st.Cal = lists.Calendar{NowMs: now}
			st.World.Connection = lists.ConnConnected
			st.World.ClientVersion = 18
			st.World.Machines = []*lists.Machine{
				{ID: "m-on", Online: true, Meta: &v1.MachineMeta{Hostname: "On", ProtocolVersion: 18}},
				{ID: "m-off", Online: false, LastSeenMs: now - 3_600_000, Meta: &v1.MachineMeta{Hostname: "Off", ProtocolVersion: 18}},
				{ID: "m-rem", Online: false, Archived: true, Meta: &v1.MachineMeta{Hostname: "Rem", ProtocolVersion: 18}},
			}
			st.PlatformAgentFn = func() string { return tc.platform }
			st.DirectReportFn = func(id string) (bool, *corev1.DirectRouteReport, bool) {
				if id == "m-on" {
					return false, unsupportedReport, true
				}
				return false, nil, false
			}
			vm := BuildSettings(st, &world.SyncState{}, nil)
			if got := vm.GetConnCheck().GetFooterText(); got.GetKey() != text.KeyCommonSentenceJoin || len(got.Args) != 2 || got.Args[1].GetTextValue().GetKey() != tc.wantKey {
				t.Fatalf("platform=%s: unexpected unsupported footer %+v", tc.platform, got)
			}
			byID := make(map[string]*corev1.MachineListCardView, len(vm.Machines))
			for _, m := range vm.Machines {
				byID[m.MachineId] = m
			}
			if byID["m-on"].Appearance != corev1.MachineCardAppearance_MACHINE_CARD_APPEARANCE_NORMAL {
				t.Fatalf("m-on appearance=%v", byID["m-on"].Appearance)
			}
			if byID["m-off"].Appearance != corev1.MachineCardAppearance_MACHINE_CARD_APPEARANCE_OFFLINE {
				t.Fatalf("m-off appearance=%v", byID["m-off"].Appearance)
			}
			if byID["m-rem"].Appearance != corev1.MachineCardAppearance_MACHINE_CARD_APPEARANCE_REMOVED || len(byID["m-rem"].MetaSegments) != 2 || byID["m-rem"].MetaSeparator != "·" {
				t.Fatalf("m-rem appearance/meta=%+v", byID["m-rem"])
			}
		}
	})

	t.Run("connCheck footer appends breakdown sentence only when an online member machine is not NOT_CHECKED", func(t *testing.T) {
		mkState := func() *State {
			st := NewState(nil)
			st.Cal = lists.Calendar{NowMs: now}
			st.World.Connection = lists.ConnConnected
			st.World.ClientVersion = 18
			st.World.Machines = []*lists.Machine{
				{ID: "m1", Online: true, Meta: &v1.MachineMeta{Hostname: "Alpha", ProtocolVersion: 18}},
				{ID: "m2", Online: true, Meta: &v1.MachineMeta{Hostname: "Beta", ProtocolVersion: 18}},
				{ID: "m-off", Online: false, Meta: &v1.MachineMeta{Hostname: "Off", ProtocolVersion: 18}},
			}
			return st
		}

		// All NOT_CHECKED (e.g. unmigrated shell that never sends ConnCheckStart) -> only first sentence.
		extraNotChecked := NewSettingsExtra()
		extraNotChecked.MachineLatency["m1"] = &MachineLatencySnapshot{State: corev1.MachineLatencyState_MACHINE_LATENCY_STATE_NOT_CHECKED}
		extraNotChecked.MachineLatency["m2"] = &MachineLatencySnapshot{State: corev1.MachineLatencyState_MACHINE_LATENCY_STATE_NOT_CHECKED}
		vm := BuildSettings(mkState(), &world.SyncState{}, extraNotChecked)
		if got := vm.GetConnCheck().GetFooterText(); got.GetKey() != text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures {
			t.Fatalf("all NOT_CHECKED footer=%+v want single sentence key %q", got, text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures)
		}

		// Nil extra (no snapshots at all) -> only first sentence.
		vmNil := BuildSettings(mkState(), &world.SyncState{}, nil)
		if got := vmNil.GetConnCheck().GetFooterText(); got.GetKey() != text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures {
			t.Fatalf("nil extra footer=%+v want single sentence key %q", got, text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures)
		}

		// An outdated computer over the relay shows no breakdown rows, so the
		// second sentence would describe nothing -> only first sentence.
		extraOutdated := NewSettingsExtra()
		extraOutdated.MachineLatency["m1"] = &MachineLatencySnapshot{State: corev1.MachineLatencyState_MACHINE_LATENCY_STATE_UNSUPPORTED}
		vmOutdated := BuildSettings(mkState(), &world.SyncState{}, extraOutdated)
		if got := vmOutdated.GetConnCheck().GetFooterText(); got.GetKey() != text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures {
			t.Fatalf("outdated-only footer=%+v want single sentence key %q", got, text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures)
		}

		// At least one online member machine showing breakdown rows -> joins second sentence.
		for _, activeState := range []corev1.MachineLatencyState{
			corev1.MachineLatencyState_MACHINE_LATENCY_STATE_MEASURING,
			corev1.MachineLatencyState_MACHINE_LATENCY_STATE_DONE,
			corev1.MachineLatencyState_MACHINE_LATENCY_STATE_FAILED,
		} {
			extraActive := NewSettingsExtra()
			extraActive.MachineLatency["m1"] = &MachineLatencySnapshot{State: activeState}
			extraActive.MachineLatency["m2"] = &MachineLatencySnapshot{State: corev1.MachineLatencyState_MACHINE_LATENCY_STATE_NOT_CHECKED}
			vmActive := BuildSettings(mkState(), &world.SyncState{}, extraActive)
			got := vmActive.GetConnCheck().GetFooterText()
			if got.GetKey() != text.KeyCommonSentenceJoin || len(got.Args) != 2 ||
				got.Args[0].GetTextValue().GetKey() != text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures ||
				got.Args[1].GetTextValue().GetKey() != text.KeyConnectionLatencyFooterBreakdown {
				t.Fatalf("state=%v: unexpected joined footer %+v", activeState, got)
			}
		}

		// Active latency + unsupported direct -> joins sentence 1 + sentence 2 + unsupported sentence.
		stUnsup := mkState()
		stUnsup.PlatformAgentFn = func() string { return "android" }
		stUnsup.DirectReportFn = func(id string) (bool, *corev1.DirectRouteReport, bool) {
			if id == "m1" {
				return false, &corev1.DirectRouteReport{State: corev1.DirectRouteState_DIRECT_ROUTE_STATE_UNSUPPORTED}, true
			}
			return false, nil, false
		}
		extraBoth := NewSettingsExtra()
		extraBoth.MachineLatency["m1"] = &MachineLatencySnapshot{State: corev1.MachineLatencyState_MACHINE_LATENCY_STATE_DONE}
		vmBoth := BuildSettings(stUnsup, &world.SyncState{}, extraBoth)
		gotBoth := vmBoth.GetConnCheck().GetFooterText()
		if gotBoth.GetKey() != text.KeyCommonSentenceJoin || len(gotBoth.Args) != 2 ||
			gotBoth.Args[1].GetTextValue().GetKey() != text.KeyTransportConnFooterUnsupportedApp ||
			gotBoth.Args[0].GetTextValue().GetKey() != text.KeyCommonSentenceJoin ||
			gotBoth.Args[0].GetTextValue().Args[0].GetTextValue().GetKey() != text.KeyConnectionLatencyIsOneRoundTripTheServerRowMeasures ||
			gotBoth.Args[0].GetTextValue().Args[1].GetTextValue().GetKey() != text.KeyConnectionLatencyFooterBreakdown {
			t.Fatalf("active+unsupported footer=%+v", gotBoth)
		}
	})
}

func TestRecoveryBannerAndLeaseEndText(t *testing.T) {
	const readyMs int64 = 1_700_172_800_000
	cases := []struct {
		name        string
		isMgr       bool
		pending     bool
		readyMs     int64
		stale       bool
		wantKey     string
		wantTsMs    int64
		wantTextKey string
	}{
		{"mgr_pending_ready", true, true, readyMs, false, text.KeySecuritySomeoneIsRequestingManagementTakeoverWithARecoveryCode, readyMs, ""},
		{"mgr_pending_zero", true, true, 0, false, text.KeySecuritySomeoneIsRequestingManagementTakeoverWithARecoveryCode, 0, text.KeySecurityDuration48Hours},
		{"member_pending", false, true, readyMs, false, text.KeySettingsRecoveryWaitingBanner, 0, ""},
		{"mgr_stale", true, false, 0, true, text.KeySecuritySecurityStateMayBeOutOfDateConnectAnd, 0, ""},
		{"member_stale", false, false, 0, true, "", 0, ""},
		{"none", true, false, 0, false, "", 0, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			sv := &world.SyncState{IsManager: tc.isMgr, RecoveryPending: tc.pending, RecoveryReadyMs: tc.readyMs, RecoveryStatusStale: tc.stale, LeaseEndMs: tc.readyMs}
			vm := BuildSettings(st, sv, nil)
			if got := vm.GetRecoveryBannerText().GetKey(); got != tc.wantKey {
				t.Fatalf("RecoveryBannerText.key=%q, want %q", got, tc.wantKey)
			}
			if tc.wantTsMs > 0 {
				ts := vm.GetRecoveryBannerText().GetArgs()[0].GetTimestampValue()
				if ts == nil || ts.UnixMs != tc.wantTsMs || ts.Style != corev1.TimestampStyle_TIMESTAMP_STYLE_DATE_TIME {
					t.Fatalf("expected DATE_TIME timestamp %d, got %+v", tc.wantTsMs, ts)
				}
			}
			if tc.wantTextKey != "" && vm.GetRecoveryBannerText().GetArgs()[0].GetTextValue().GetKey() != tc.wantTextKey {
				t.Fatalf("expected fallback arg key %q, got %+v", tc.wantTextKey, vm.GetRecoveryBannerText())
			}
			dvm := BuildDevices(st, sv, nil)
			if (tc.readyMs > 0) != (dvm.GetLeaseEndText().GetTimestamp().GetUnixMs() == tc.readyMs && tc.readyMs > 0) {
				t.Fatalf("LeaseEndText=%+v for LeaseEndMs=%d", dvm.GetLeaseEndText(), tc.readyMs)
			}
		})
	}
}

func TestDeviceRemovalGatingAndConfirmTexts(t *testing.T) {
	t.Run("client_detail_and_rows", func(t *testing.T) {
		cases := []struct {
			name           string
			isMgr          bool
			online         bool
			targetID       string
			kind           v1.DeviceKind
			trusted        bool
			registered     bool
			wantCanRemove  bool
			wantIncomplete bool
			wantShowName   bool
			wantRoleKey    string
			wantHintKey    string
			wantLabelKey   string
			wantConfirmKey string
		}{
			{"member_online", true, true, "c2", v1.DeviceKind_DEVICE_KIND_CLIENT, true, true, true, false, true, text.KeySettingsPairedClient, text.KeySettingsSetTheNameAndNotificationPreferencesOnThatDevice, text.KeySecurityRemoveDevice, text.KeySecurityRemovalImmediatelyStopsRemoteAccessFromThisDeviceThe},
			{"member_offline", true, false, "c2", v1.DeviceKind_DEVICE_KIND_CLIENT, true, true, false, false, true, text.KeySettingsPairedClient, text.KeySettingsSetTheNameAndNotificationPreferencesOnThatDevice, "", ""},
			{"non_mgr", false, true, "c2", v1.DeviceKind_DEVICE_KIND_CLIENT, true, true, false, false, true, text.KeySettingsPairedClient, text.KeySecurityManageOnAuthority, "", ""},
			{"self", true, true, "c1", v1.DeviceKind_DEVICE_KIND_CLIENT, true, true, false, false, true, text.KeySettingsCurrent, text.KeySettingsNamesSyncEncrypted, "", ""},
			{"unfinished_trusted_online", true, true, "u1", v1.DeviceKind_DEVICE_KIND_CLIENT, true, false, true, true, false, text.KeySettingsUnfinishedPairing, text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode, text.KeySecurityRemoveUnfinishedPairing, text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode},
			{"unfinished_untrusted_online", true, true, "u2", v1.DeviceKind_DEVICE_KIND_CLIENT, false, true, true, true, false, text.KeySettingsUnfinishedPairing, text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode, text.KeySecurityRemoveUnfinishedPairing, text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode},
			{"unfinished_untrusted_offline", true, false, "u2", v1.DeviceKind_DEVICE_KIND_CLIENT, false, true, false, true, false, text.KeySettingsUnfinishedPairing, text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode, "", ""},
			{"unfinished_machine_online", true, true, "m1", v1.DeviceKind_DEVICE_KIND_MACHINE, true, false, true, true, false, text.KeySettingsUnfinishedPairing, text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode, text.KeySecurityRemoveUnfinishedPairing, text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode},
			{"unfinished_machine_non_mgr", false, true, "m1", v1.DeviceKind_DEVICE_KIND_MACHINE, true, false, false, true, false, text.KeySettingsUnfinishedPairing, text.KeySecurityManageOnAuthority, "", ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st := NewState(nil)
				if tc.online {
					st.World.Connection = lists.ConnConnected
				} else {
					st.World.Connection = lists.ConnOffline
				}
				authID := "c1"
				if !tc.isMgr {
					authID = "auth"
				}
				sv := &world.SyncState{
					SelfDeviceID:      "c1",
					AuthorityDeviceID: authID,
					IsManager:         tc.isMgr,
					SecurityLoaded:    true,
					Devices: []*world.SyncDevice{
						{DeviceID: "c1", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, Trusted: true, Registered: true},
						{DeviceID: tc.targetID, Kind: tc.kind, Trusted: tc.trusted, Registered: tc.registered, Meta: &v1.DeviceMeta{Name: "Peer"}},
					},
				}
				if tc.targetID == "c1" {
					sv.Devices = sv.Devices[:1]
				}
				det := BuildClientDetail(st, sv, nil, tc.targetID)
				dm := det.GetManagement()
				if dm.GetCanRemove() != tc.wantCanRemove || det.ShowNameRow != tc.wantShowName {
					t.Fatalf("detail CanRemove=%v ShowNameRow=%v, want %v/%v", dm.GetCanRemove(), det.ShowNameRow, tc.wantCanRemove, tc.wantShowName)
				}
				if got := det.GetRoleLabel().GetKey(); got != tc.wantRoleKey {
					t.Fatalf("detail RoleLabel=%q, want %q", got, tc.wantRoleKey)
				}
				if got := det.GetManagementHint().GetKey(); got != tc.wantHintKey {
					t.Fatalf("detail ManagementHint=%q, want %q", got, tc.wantHintKey)
				}
				if got := dm.GetRemoveLabel().GetKey(); got != tc.wantLabelKey {
					t.Fatalf("detail RemoveLabel=%q, want %q", got, tc.wantLabelKey)
				}
				if got := dm.GetRemoveConfirmText().GetKey(); got != tc.wantConfirmKey {
					t.Fatalf("detail RemoveConfirmText=%q, want %q", got, tc.wantConfirmKey)
				}
				wantOkKey := ""
				if tc.wantCanRemove {
					wantOkKey = text.KeyCommonRemove
				}
				if got := dm.GetRemoveConfirmOk().GetKey(); got != wantOkKey {
					t.Fatalf("detail RemoveConfirmOk=%q, want %q", got, wantOkKey)
				}
				wantExpKey := ""
				if tc.wantCanRemove && !tc.wantIncomplete {
					wantExpKey = text.KeySecurityRemovalImmediatelyStopsRemoteAccessFromThisDeviceThe
				}
				if got := dm.GetExplanationText().GetKey(); got != wantExpKey {
					t.Fatalf("detail Management.ExplanationText=%q, want %q", got, wantExpKey)
				}
				dvm := BuildDevices(st, sv, nil)
				if dvm.GetClientsGroupLabel().GetKey() != text.KeySettingsClientsGroupPaired {
					t.Fatalf("devices ClientsGroupLabel=%q, want %q", dvm.GetClientsGroupLabel().GetKey(), text.KeySettingsClientsGroupPaired)
				}
				if tc.wantIncomplete {
					if dvm.GetUnfinishedGroupLabel().GetKey() != text.KeySettingsUnfinishedPairing ||
						dvm.GetUnfinishedGroupHint().GetKey() != text.KeySecurityAfterRemovingThisUnfinishedPairingGenerateANewCode {
						t.Fatalf("devices unfinished group label/hint = (%q, %q)", dvm.GetUnfinishedGroupLabel().GetKey(), dvm.GetUnfinishedGroupHint().GetKey())
					}
				} else if dvm.UnfinishedGroupLabel != nil || dvm.UnfinishedGroupHint != nil {
					t.Fatalf("expected nil unfinished group label/hint when none, got (%+v, %+v)", dvm.UnfinishedGroupLabel, dvm.UnfinishedGroupHint)
				}
				var row *corev1.ClientRowView
				for _, r := range append(dvm.Clients, dvm.UnfinishedPairings...) {
					if r.DeviceId == tc.targetID {
						row = r
						break
					}
				}
				if row == nil || row.CanRemove != tc.wantCanRemove || row.TrailingWarning != tc.wantIncomplete || row.GetRemoveConfirmText().GetKey() != tc.wantConfirmKey {
					t.Fatalf("row=%+v, want CanRemove=%v warning=%v confirm=%q", row, tc.wantCanRemove, tc.wantIncomplete, tc.wantConfirmKey)
				}
			})
		}
	})

	t.Run("machine_management", func(t *testing.T) {
		cases := []struct {
			name       string
			isMgr      bool
			appOnline  bool
			machOnline bool
			archived   bool
			inDir      bool
			wantRemove bool
			wantRejoin bool
			wantDelete bool
			wantExpKey string
		}{
			{"member_online_app_online", true, true, true, false, true, true, false, false, ""},
			{"member_offline_app_online", true, true, false, false, true, true, false, false, ""},
			{"member_online_app_offline", true, false, true, false, true, false, false, false, text.KeyProjectsConnectToEdit},
			{"non_mgr", false, true, true, false, true, false, false, false, text.KeySettingsRemoveNonAuthorityFooter},
			{"archived_app_online", true, true, false, true, false, false, true, true, ""},
			{"archived_app_offline", true, false, false, true, false, false, false, false, text.KeyProjectsConnectToEdit},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st := NewState(nil)
				if tc.appOnline {
					st.World.Connection = lists.ConnConnected
				} else {
					st.World.Connection = lists.ConnOffline
				}
				st.World.Machines = []*lists.Machine{{ID: "m1", Online: tc.machOnline, Archived: tc.archived, Meta: &v1.MachineMeta{Hostname: "Box"}}}
				sv := &world.SyncState{SelfDeviceID: "c1", AuthorityDeviceID: "auth", IsManager: tc.isMgr, DevicesListed: true}
				if tc.inDir {
					sv.Devices = []*world.SyncDevice{{DeviceID: "m1", Kind: v1.DeviceKind_DEVICE_KIND_MACHINE, Trusted: true, Registered: true}}
				}
				vm := BuildMachineSettings(st, sv, nil, "m1")
				m := vm.GetManagement()
				if m.CanRemove != tc.wantRemove || m.CanRejoin != tc.wantRejoin || m.CanDeleteRecords != tc.wantDelete {
					t.Fatalf("mgmt remove/rejoin/delete=%v/%v/%v, want %v/%v/%v", m.CanRemove, m.CanRejoin, m.CanDeleteRecords, tc.wantRemove, tc.wantRejoin, tc.wantDelete)
				}
				if got := m.GetExplanationText().GetKey(); got != tc.wantExpKey {
					t.Fatalf("ExplanationText=%q, want %q", got, tc.wantExpKey)
				}
				if tc.wantRemove && (m.GetRemoveLabel().GetKey() != text.KeySettingsRemoveComputerEllipsis ||
					m.GetRemoveConfirmTitle().GetKey() != text.KeyProjectsRemoveTitle ||
					m.GetRemoveConfirmText().GetKey() != text.KeySecurityRemovalImmediatelyStopsRemoteAccessFromThisDeviceThe ||
					m.GetRemoveConfirmOk().GetKey() != text.KeyCommonRemove) {
					t.Fatalf("unexpected remove texts: %+v", m)
				}
				if tc.wantRejoin && m.GetRejoinLabel().GetKey() != text.KeySecurityRejoinAndResumeSessions {
					t.Fatalf("unexpected rejoin label: %+v", m.GetRejoinLabel())
				}
				if tc.wantDelete && (m.GetDeleteRecordsLabel().GetKey() != text.KeySecurityDeleteThisComputerSRecords ||
					m.GetDeleteRecordsConfirmTitle().GetKey() != text.KeySecurityDeleteThisComputerSRecordsDeviceManagement ||
					m.GetDeleteRecordsConfirmText().GetKey() != text.KeySecurityThisPermanentlyDeletesSessionsEventsAndImagesOnThe ||
					m.GetDeleteRecordsConfirmOk().GetKey() != text.KeySecurityDeleteRecords) {
					t.Fatalf("unexpected delete texts: %+v", m)
				}
			})
		}
	})
}

func TestSmallDriftedViewModelFields(t *testing.T) {
	t.Run("security_banner_action_label", func(t *testing.T) {
		cases := []struct {
			act     corev1.SecurityBannerAction
			wantKey string
		}{
			{corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_NONE, ""},
			{corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RETRY, text.KeyCommonRetry},
			{corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_REFILL, text.KeySecurityReEnter},
			{corev1.SecurityBannerAction_SECURITY_BANNER_ACTION_RESTART, text.KeySecurityStartOver},
		}
		for _, tc := range cases {
			b := buildSecurityBanner(SecurityBannerState{Visible: true, Text: text.Plain("msg"), Action: tc.act})
			if got := b.GetActionLabel().GetKey(); got != tc.wantKey {
				t.Fatalf("act=%v ActionLabel.Key=%q, want %q", tc.act, got, tc.wantKey)
			}
		}
	})

	t.Run("usage_summary_text", func(t *testing.T) {
		mkState := func(online, capUsage bool, tok7, tok30 uint64, hasSnap7, cached7, cached30 bool) *corev1.MachineSettingsViewModel {
			st := NewState(nil)
			st.UILocale = "en"
			st.World.Connection = lists.ConnConnected
			st.World.Machines = []*lists.Machine{{
				ID: "m1", Online: online,
				Meta: &v1.MachineMeta{
					Hostname:     "Box",
					Capabilities: &v1.MachineCapabilities{UsageStats: capUsage},
					Agents:       []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CODEX}},
				},
			}}
			mkResp := func(tok uint64) *v1.UsageStatsResponse {
				if tok == 0 {
					return &v1.UsageStatsResponse{}
				}
				return &v1.UsageStatsResponse{
					Series: []*v1.UsageSeries{{Agent: v1.Agent_AGENT_CODEX, Model: "m1", Current: &v1.UsagePeriodSummary{UsageRequestCount: 1, OutputTokens: tok}}},
				}
			}
			if hasSnap7 {
				entry := &UsageSnapshotEntry{}
				if cached7 {
					entry.Cached = mkResp(tok7)
				} else {
					entry.Live = mkResp(tok7)
				}
				st.UsageSnapshots[UsageCacheKey{MachineID: "m1", Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS}] = entry
			}
			if tok30 > 0 {
				entry := &UsageSnapshotEntry{}
				if cached30 {
					entry.Cached = mkResp(tok30)
				} else {
					entry.Live = mkResp(tok30)
				}
				st.UsageSnapshots[UsageCacheKey{MachineID: "m1", Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS}] = entry
			}
			sv := &world.SyncState{Devices: []*world.SyncDevice{{DeviceID: "m1", Kind: v1.DeviceKind_DEVICE_KIND_MACHINE, Trusted: true, Registered: true}}}
			return BuildMachineSettings(st, sv, nil, "m1")
		}
		cases := []struct {
			name    string
			vm      *corev1.MachineSettingsViewModel
			wantKey string
			wantLit string
		}{
			{"no_cap", mkState(true, false, 0, 0, false, false, false), "", "—"},
			{"missing_snaps", mkState(true, true, 0, 0, false, false, false), "", "—"},
			{"empty_snap", mkState(true, true, 0, 0, true, false, false), text.KeySettingsUsageSummaryEmpty, ""},
			{"live_7d", mkState(true, true, 12000, 0, true, false, false), text.KeySettingsUsageSummary7D, ""},
			{"cached_7d", mkState(false, true, 12000, 0, true, true, false), text.KeySettingsUsageSummaryCached, ""},
			{"fallback_30d", mkState(true, true, 0, 24000, true, false, false), text.KeySettingsUsageSummary30D, ""},
			{"cached_30d", mkState(false, true, 0, 24000, false, false, true), text.KeySettingsUsageSummaryCached, ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := tc.vm.GetUsageSummaryText()
				if got.GetKey() != tc.wantKey || got.GetLiteral() != tc.wantLit {
					t.Fatalf("UsageSummaryText = %+v, want key=%q lit=%q", got, tc.wantKey, tc.wantLit)
				}
			})
		}
	})

	t.Run("model_option_hidden_when_folded", func(t *testing.T) {
		models := make([]*v1.ModelInfo, 7)
		opts := make([]*corev1.ModelOptionView, 7)
		for i := range models {
			slug := "m" + string(rune('1'+i))
			models[i] = &v1.ModelInfo{Slug: slug}
			opts[i] = &corev1.ModelOptionView{Slug: slug}
		}
		opts[6].Checked = true
		markFoldedModelOptions(models, opts)
		wantHidden := []bool{false, false, false, true, true, true, false}
		for i, w := range wantHidden {
			if opts[i].HiddenWhenFolded != w {
				t.Fatalf("opts[%d].HiddenWhenFolded = %v, want %v", i, opts[i].HiddenWhenFolded, w)
			}
		}
	})
}

func TestBuildClientRowsSubtitleAndTrailing(t *testing.T) {
	nowMs := int64(1_700_000_600_000)
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: nowMs}
	sv := &world.SyncState{
		SelfDeviceID:      "aaaa1111bbbb2222",
		AuthorityDeviceID: "cccc3333dddd4444",
		SecurityLoaded:    true,
		Devices: []*world.SyncDevice{
			{
				DeviceID:   "aaaa1111bbbb2222",
				Kind:       v1.DeviceKind_DEVICE_KIND_CLIENT,
				Trusted:    true,
				Registered: true,
				LastSeenMs: nowMs - 10_000,
				Meta:       &v1.DeviceMeta{Name: "My iPhone", Platform: "ios", Description: "iPhone 16 Pro"},
			},
			{
				DeviceID:   "cccc3333dddd4444",
				Kind:       v1.DeviceKind_DEVICE_KIND_CLIENT,
				Trusted:    true,
				Registered: true,
				LastSeenMs: nowMs - 60_000,
				Meta:       &v1.DeviceMeta{Platform: "ios", Description: "iPad Pro"},
			},
			{
				DeviceID:   "eeee5555ffff6666",
				Kind:       v1.DeviceKind_DEVICE_KIND_CLIENT,
				Trusted:    true,
				Registered: true,
				LastSeenMs: nowMs - 120_000,
				Meta:       &v1.DeviceMeta{Name: "Desk Browser", Platform: "web", Description: "Chrome on macOS"},
			},
			{
				DeviceID:   "7777888899990000",
				Kind:       v1.DeviceKind_DEVICE_KIND_CLIENT,
				Trusted:    true,
				Registered: true,
				LastSeenMs: 0,
				Meta:       &v1.DeviceMeta{Platform: "android", Description: "Pixel 9"},
			},
			{
				DeviceID:   "1234567890abcdef",
				Kind:       v1.DeviceKind_DEVICE_KIND_CLIENT,
				Trusted:    true,
				Registered: false,
				Meta:       &v1.DeviceMeta{Platform: "ios", Description: "iPhone 15"},
			},
		},
	}

	dvm := BuildDevices(st, sv, nil)
	byID := map[string]*corev1.ClientRowView{}
	for _, r := range append(append([]*corev1.ClientRowView{}, dvm.Clients...), dvm.UnfinishedPairings...) {
		byID[r.DeviceId] = r
	}

	cases := []struct {
		id              string
		wantSubJoinLen  int
		wantSubFirstLit string
		wantSubFirstKey string
		wantSubLastLit  string
		wantTrailKey    string
		wantWarning     bool
	}{
		// Self with custom name != description -> "iPhone 16 Pro · …2222", trailing = current
		{"aaaa1111bbbb2222", 2, "iPhone 16 Pro", "", "…2222", text.KeySettingsCurrent, false},
		// Authority without custom name (displayName == description) -> deduplicated to "…4444", trailing = managing client
		{"cccc3333dddd4444", 0, "…4444", "", "…4444", text.KeySettingsManagingClient, false},
		// Paired client with custom name -> "Chrome on macOS · …6666", trailing = relative time
		{"eeee5555ffff6666", 2, "Chrome on macOS", "", "…6666", text.KeyTimeMinutesAgo, false},
		// Paired client with no LastSeenMs and displayName == description -> deduplicated to "…0000", trailing = no record
		{"7777888899990000", 0, "…0000", "", "…0000", text.KeySettingsNoRecord, false},
		// Unfinished pairing omits description -> "pairing_incomplete_desc · …cdef", trailing = badge + warning
		{"1234567890abcdef", 2, "", text.KeySettingsClientsPairingIncompleteDesc, "…cdef", text.KeySettingsClientsPairingIncompleteBadge, true},
	}

	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			r := byID[tc.id]
			if r == nil {
				t.Fatalf("missing row %s", tc.id)
			}
			if r.TrailingWarning != tc.wantWarning {
				t.Fatalf("TrailingWarning=%v, want %v", r.TrailingWarning, tc.wantWarning)
			}
			if got := r.GetTrailingText().GetKey(); got != tc.wantTrailKey {
				t.Fatalf("TrailingText.Key=%q, want %q", got, tc.wantTrailKey)
			}
			sub := r.GetSubtitleText()
			if tc.wantSubJoinLen == 0 {
				if len(sub.GetJoin()) != 0 || sub.GetLiteral() != tc.wantSubFirstLit {
					t.Fatalf("SubtitleText=%+v, want single literal %q", sub, tc.wantSubFirstLit)
				}
			} else {
				if len(sub.GetJoin()) != tc.wantSubJoinLen {
					t.Fatalf("SubtitleText join len=%d (%+v), want %d", len(sub.GetJoin()), sub, tc.wantSubJoinLen)
				}
				if tc.wantSubFirstLit != "" && sub.GetJoin()[0].GetLiteral() != tc.wantSubFirstLit {
					t.Fatalf("SubtitleText[0].Literal=%q, want %q", sub.GetJoin()[0].GetLiteral(), tc.wantSubFirstLit)
				}
				if tc.wantSubFirstKey != "" && sub.GetJoin()[0].GetKey() != tc.wantSubFirstKey {
					t.Fatalf("SubtitleText[0].Key=%q, want %q", sub.GetJoin()[0].GetKey(), tc.wantSubFirstKey)
				}
				if sub.GetJoin()[len(sub.GetJoin())-1].GetLiteral() != tc.wantSubLastLit {
					t.Fatalf("SubtitleText[last].Literal=%q, want %q", sub.GetJoin()[len(sub.GetJoin())-1].GetLiteral(), tc.wantSubLastLit)
				}
			}
		})
	}
}

func TestBuildQuotaSubtitleAndOfflineNotice(t *testing.T) {
	st := NewState(nil)
	st.World.MachinesListed = true
	online := true
	offline := false
	st.World.Machines = []*lists.Machine{
		{ID: "m-on", Online: true, Reachable: &online, Meta: &v1.MachineMeta{Hostname: "MacStudio"}},
		{ID: "m-off", Online: false, Reachable: &offline, Meta: &v1.MachineMeta{Hostname: "Laptop"}},
	}

	onVM := BuildQuota(st, nil, "m-on", 0)
	if !onVM.Found || onVM.OfflineNotice != nil || onVM.GetEmptyText().GetKey() != text.KeyQuotaQuotaNotAvailableYet {
		t.Fatalf("unexpected online empty quota vm: %+v", onVM)
	}
	if len(onVM.GetSubtitle().GetJoin()) != 2 || onVM.Subtitle.Join[0].GetLiteral() != "MacStudio" || onVM.Subtitle.Join[1].GetKey() != text.KeyCommonOnline {
		t.Fatalf("unexpected online subtitle: %+v", onVM.Subtitle)
	}

	offVM := BuildQuota(st, nil, "m-off", 0)
	if !offVM.Found || offVM.GetOfflineNotice().GetKey() != text.KeySettingsComputerOfflineShowingTheLastReading {
		t.Fatalf("expected offline notice, got %+v", offVM.OfflineNotice)
	}
	if len(offVM.GetSubtitle().GetJoin()) != 2 || offVM.Subtitle.Join[0].GetLiteral() != "Laptop" || offVM.Subtitle.Join[1].GetKey() != text.KeySettingsOffline {
		t.Fatalf("unexpected offline subtitle: %+v", offVM.Subtitle)
	}
}

func TestDeviceActionOwnershipAndGlobalBusy(t *testing.T) {
	st := NewState(nil)
	st.World.Connection = lists.ConnConnected
	st.World.Machines = []*lists.Machine{
		{ID: "m1", Online: true, Meta: &v1.MachineMeta{Hostname: "Mac1"}},
		{ID: "m2", Online: true, Meta: &v1.MachineMeta{Hostname: "Mac2"}},
	}
	sv := &world.SyncState{
		SelfDeviceID:      "c-self",
		AuthorityDeviceID: "c-self",
		IsManager:         true,
		DevicesListed:     true,
		Devices: []*world.SyncDevice{
			{DeviceID: "c-self", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, Trusted: true, Registered: true},
			{DeviceID: "c1", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, Trusted: true, Registered: true, Meta: &v1.DeviceMeta{Name: "Phone"}},
			{DeviceID: "c2", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, Trusted: true, Registered: true, Meta: &v1.DeviceMeta{Name: "Tablet"}},
		},
	}

	cases := []struct {
		name             string
		act              *DeviceActionState
		queryID          string
		machine          bool
		wantBusy         bool
		wantErrLit       string
		wantSucceededSeq uint64
		wantSucceededKey string
		wantGlobalBusy   bool
		wantGlobalErrLit string
	}{
		{
			name:           "busy_on_other_device_disables_this_client",
			act:            &DeviceActionState{Kind: DeviceActionKindRemoveDevice, DeviceID: "c2", Status: DeviceActionStatusBusy, Seq: 1},
			queryID:        "c1",
			wantBusy:       true,
			wantGlobalBusy: true,
		},
		{
			name:             "failed_on_other_device_does_not_leak_error_to_this_client",
			act:              &DeviceActionState{Kind: DeviceActionKindRemoveDevice, DeviceID: "c2", Status: DeviceActionStatusFailed, ErrorText: text.Plain("c2 failed"), Seq: 2},
			queryID:          "c1",
			wantGlobalErrLit: "c2 failed",
		},
		{
			name:             "failed_on_this_client_shows_error",
			act:              &DeviceActionState{Kind: DeviceActionKindRemoveDevice, DeviceID: "c1", Status: DeviceActionStatusFailed, ErrorText: text.Plain("c1 failed"), Seq: 3},
			queryID:          "c1",
			wantErrLit:       "c1 failed",
			wantGlobalErrLit: "c1 failed",
		},
		{
			name:    "empty_action_device_id_never_matches_any_device",
			act:     &DeviceActionState{Kind: DeviceActionKindRemoveDevice, DeviceID: "", Status: DeviceActionStatusFailed, ErrorText: text.Plain("orphan"), Seq: 4},
			queryID: "c1",
		},
		{
			name:    "empty_action_device_id_never_matches_empty_query",
			act:     &DeviceActionState{Kind: DeviceActionKindRemoveDevice, DeviceID: "", Status: DeviceActionStatusSucceeded, Seq: 5},
			queryID: "",
		},
		{
			name:             "succeeded_remove_on_matching_client",
			act:              &DeviceActionState{Kind: DeviceActionKindRemoveDevice, DeviceID: "c1", Status: DeviceActionStatusSucceeded, Seq: 6},
			queryID:          "c1",
			wantSucceededSeq: 6,
			wantSucceededKey: text.KeySecurityDeviceRemoved,
		},
		{
			name:    "succeeded_remove_on_other_client_does_not_match",
			act:     &DeviceActionState{Kind: DeviceActionKindRemoveDevice, DeviceID: "c2", Status: DeviceActionStatusSucceeded, Seq: 7},
			queryID: "c1",
		},
		{
			name:             "succeeded_delete_records_survives_missing_machine",
			act:              &DeviceActionState{Kind: DeviceActionKindDeleteMachineRecords, DeviceID: "m-deleted", Status: DeviceActionStatusSucceeded, Seq: 8},
			queryID:          "m-deleted",
			machine:          true,
			wantSucceededSeq: 8,
			wantSucceededKey: text.KeySecurityComputerRecordsDeleted,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			extra := NewSettingsExtra()
			extra.DeviceAction = tc.act
			var got *corev1.DeviceManagementActionView
			if tc.machine {
				got = BuildMachineSettings(st, sv, extra, tc.queryID).GetManagement().GetAction()
			} else {
				got = BuildClientDetail(st, sv, extra, tc.queryID).GetManagement().GetAction()
			}
			if got.GetBusy() != tc.wantBusy {
				t.Fatalf("Busy=%v, want %v", got.GetBusy(), tc.wantBusy)
			}
			if got.GetErrorText().GetLiteral() != tc.wantErrLit {
				t.Fatalf("ErrorText=%q, want %q", got.GetErrorText().GetLiteral(), tc.wantErrLit)
			}
			if got.GetSucceededSeq() != tc.wantSucceededSeq {
				t.Fatalf("SucceededSeq=%d, want %d", got.GetSucceededSeq(), tc.wantSucceededSeq)
			}
			if got.GetSucceededText().GetKey() != tc.wantSucceededKey {
				t.Fatalf("SucceededText=%q, want %q", got.GetSucceededText().GetKey(), tc.wantSucceededKey)
			}
			g := BuildDevices(st, sv, extra).GetDeviceAction()
			if g.GetBusy() != tc.wantGlobalBusy || g.GetErrorText().GetLiteral() != tc.wantGlobalErrLit {
				t.Fatalf("DevicesViewModel.DeviceAction=(busy=%v, err=%q), want (%v, %q)", g.GetBusy(), g.GetErrorText().GetLiteral(), tc.wantGlobalBusy, tc.wantGlobalErrLit)
			}
			if tc.wantSucceededKey != "" && g.GetSucceededText().GetKey() != tc.wantSucceededKey {
				t.Fatalf("DevicesViewModel.DeviceAction.SucceededText=%q, want %q", g.GetSucceededText().GetKey(), tc.wantSucceededKey)
			}
		})
	}
}

func TestClientDetailEmptyAndLoadingState(t *testing.T) {
	cases := []struct {
		name          string
		conn          lists.ConnectionKind
		devicesListed bool
		loadFailed    bool
		unlinked      bool
		devices       []*world.SyncDevice
		targetID      string
		wantFound     bool
		wantLoading   bool
		wantEmptyKey  string
	}{
		{"connecting_before_listed_is_loading", lists.ConnConnecting, false, false, false, nil, "c1", false, true, text.KeyCommonLoading},
		{"self_connecting_before_listed_is_loading", lists.ConnConnecting, false, false, false, nil, "c-self", false, true, text.KeyCommonLoading},
		{"other_device_pushed_before_listed_still_loading", lists.ConnConnected, false, false, false, []*world.SyncDevice{{DeviceID: "c-other", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, Trusted: true, Registered: true}}, "c-self", false, true, text.KeyCommonLoading},
		{"offline_before_listed_is_unavailable", lists.ConnOffline, false, false, false, nil, "c1", false, false, text.KeySettingsDeviceListTemporarilyUnavailable},
		{"self_offline_before_listed_is_unavailable", lists.ConnOffline, false, false, false, nil, "c-self", false, false, text.KeySettingsDeviceListTemporarilyUnavailable},
		{"no_network_before_listed_is_unavailable", lists.ConnNoNetwork, false, false, false, nil, "c1", false, false, text.KeySettingsDeviceListTemporarilyUnavailable},
		{"unlinked_before_listed_is_unavailable", lists.ConnConnected, false, false, true, nil, "c1", false, false, text.KeySettingsDeviceListTemporarilyUnavailable},
		{"load_failed_before_listed_is_unavailable", lists.ConnConnected, false, true, false, nil, "c1", false, false, text.KeySettingsDeviceListTemporarilyUnavailable},
		{"listed_empty_not_found", lists.ConnConnected, true, false, false, nil, "c1", false, false, text.KeySettingsDeviceNotFound},
		{"listed_offline_not_found", lists.ConnOffline, true, false, false, nil, "c1", false, false, text.KeySettingsDeviceNotFound},
		{"listed_other_devices_not_found", lists.ConnConnected, true, false, false, []*world.SyncDevice{{DeviceID: "c-self", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, Trusted: true, Registered: true}}, "c-gone", false, false, text.KeySettingsDeviceNotFound},
		{"found_clears_loading_and_empty", lists.ConnConnected, true, false, false, []*world.SyncDevice{{DeviceID: "c1", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, Trusted: true, Registered: true}}, "c1", true, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.World.Connection = tc.conn
			sv := &world.SyncState{
				SelfDeviceID:      "c-self",
				Unlinked:          tc.unlinked,
				DevicesListed:     tc.devicesListed,
				DevicesLoadFailed: tc.loadFailed,
				Devices:           tc.devices,
			}
			vm := BuildClientDetail(st, sv, nil, tc.targetID)
			if vm.Found != tc.wantFound || vm.Loading != tc.wantLoading || vm.GetEmptyText().GetKey() != tc.wantEmptyKey {
				t.Fatalf("got (found=%v, loading=%v, empty=%q), want (%v, %v, %q)", vm.Found, vm.Loading, vm.GetEmptyText().GetKey(), tc.wantFound, tc.wantLoading, tc.wantEmptyKey)
			}
			// The page of all clients says as much, having no rows to show.
			list := BuildDevices(st, sv, nil)
			loading, unavailable := list.GetClientCountText().GetKey() == text.KeyCommonLoading, list.GetErrorText() != nil
			if loading != tc.wantLoading || unavailable != (tc.wantEmptyKey == text.KeySettingsDeviceListTemporarilyUnavailable) {
				t.Fatalf("client list: loading=%v unavailable=%v", loading, unavailable)
			}
		})
	}
}

func TestMachineSettingsCliSwitchesCanToggleAndLeaseExpired(t *testing.T) {
	now := int64(1_791_633_600_000)
	cases := []struct {
		name           string
		online         bool
		capSwitches    bool
		agents         []*v1.AgentInfo
		disabled       []v1.Agent
		savingAgent    v1.Agent
		savePending    bool
		leaseEndMs     int64
		wantShowToggle []bool
		wantCanToggle  []bool
		wantFooterKey  string
		wantOfflineKey string
	}{
		{
			name:           "two_clis_online_valid_lease",
			online:         true,
			capSwitches:    true,
			agents:         []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CODEX}, {Agent: v1.Agent_AGENT_CLAUDE}},
			leaseEndMs:     now + 60_000,
			wantShowToggle: []bool{true, true},
			wantCanToggle:  []bool{true, true},
			wantFooterKey:  text.KeySettingsCliSwitchesFooter,
		},
		{
			name:           "last_enabled_locked_other_toggleable",
			online:         true,
			capSwitches:    true,
			agents:         []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CODEX}, {Agent: v1.Agent_AGENT_CLAUDE}},
			disabled:       []v1.Agent{v1.Agent_AGENT_CLAUDE},
			leaseEndMs:     now + 60_000,
			wantShowToggle: []bool{true, true},
			wantCanToggle:  []bool{false, true},
			wantFooterKey:  text.KeySettingsCliSwitchesFooter,
		},
		{
			name:           "saving_cli_disables_only_saving_row",
			online:         true,
			capSwitches:    true,
			agents:         []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CODEX}, {Agent: v1.Agent_AGENT_CLAUDE}},
			savingAgent:    v1.Agent_AGENT_CODEX,
			leaseEndMs:     now + 60_000,
			wantShowToggle: []bool{true, true},
			wantCanToggle:  []bool{false, true},
			wantFooterKey:  text.KeySettingsCliSwitchesFooter,
		},
		{
			name:           "machine_settings_save_pending_disables_all_toggles",
			online:         true,
			capSwitches:    true,
			agents:         []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CODEX}, {Agent: v1.Agent_AGENT_CLAUDE}},
			savePending:    true,
			leaseEndMs:     now + 60_000,
			wantShowToggle: []bool{true, true},
			wantCanToggle:  []bool{false, false},
			wantFooterKey:  text.KeySettingsCliSwitchesFooter,
		},
		{
			name:           "lease_expired_disables_all_toggles_and_shows_lease_footer",
			online:         true,
			capSwitches:    true,
			agents:         []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CODEX}, {Agent: v1.Agent_AGENT_CLAUDE}},
			leaseEndMs:     now - 1,
			wantShowToggle: []bool{true, true},
			wantCanToggle:  []bool{false, false},
			wantFooterKey:  text.KeySettingsCliSwitchesLeaseExpiredFooter,
		},
		{
			name:           "offline_disables_all_toggles_and_shows_offline_reason",
			online:         false,
			capSwitches:    true,
			agents:         []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CODEX}, {Agent: v1.Agent_AGENT_CLAUDE}},
			leaseEndMs:     now + 60_000,
			wantShowToggle: []bool{true, true},
			wantCanToggle:  []bool{false, false},
			wantFooterKey:  text.KeySettingsCliSwitchesFooter,
			wantOfflineKey: text.KeySettingsCliSwitchesOfflineReason,
		},
		{
			name:           "single_cli_hides_switches_even_when_lease_expired",
			online:         true,
			capSwitches:    true,
			agents:         []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CODEX}},
			leaseEndMs:     now - 1,
			wantShowToggle: []bool{false},
			wantCanToggle:  []bool{false},
			wantFooterKey:  "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.Cal = lists.Calendar{NowMs: now}
			st.World.Connection = lists.ConnConnected
			st.World.Machines = []*lists.Machine{{
				ID:     "m1",
				Online: tc.online,
				Meta: &v1.MachineMeta{
					Hostname:       "Studio",
					Capabilities:   &v1.MachineCapabilities{CliSwitches: tc.capSwitches},
					Agents:         tc.agents,
					DisabledAgents: tc.disabled,
				},
			}}
			sv := &world.SyncState{
				SecurityLoaded: true,
				LeaseEndMs:     tc.leaseEndMs,
			}
			extra := NewSettingsExtra()
			if tc.savingAgent != v1.Agent_AGENT_UNSPECIFIED || tc.savePending {
				me := extra.EnsureMachine("m1")
				me.SavePending = tc.savePending
				if tc.savingAgent != v1.Agent_AGENT_UNSPECIFIED {
					me.ToggleSaving = map[v1.Agent]bool{tc.savingAgent: true}
				}
			}
			vm := BuildMachineSettings(st, sv, extra, "m1")
			if vm.GetCliSwitchesFooter().GetKey() != tc.wantFooterKey {
				t.Fatalf("CliSwitchesFooter=%q, want %q", vm.GetCliSwitchesFooter().GetKey(), tc.wantFooterKey)
			}
			if vm.GetCliSwitchesDisabledReason().GetKey() != tc.wantOfflineKey {
				t.Fatalf("CliSwitchesDisabledReason=%q, want %q", vm.GetCliSwitchesDisabledReason().GetKey(), tc.wantOfflineKey)
			}
			if len(vm.CliVersions) != len(tc.wantCanToggle) {
				t.Fatalf("len(CliVersions)=%d, want %d", len(vm.CliVersions), len(tc.wantCanToggle))
			}
			for i, want := range tc.wantCanToggle {
				if vm.CliVersions[i].ShowToggle != tc.wantShowToggle[i] {
					t.Fatalf("CliVersions[%d].ShowToggle=%v, want %v", i, vm.CliVersions[i].ShowToggle, tc.wantShowToggle[i])
				}
				if vm.CliVersions[i].CanToggle != want {
					t.Fatalf("CliVersions[%d].CanToggle=%v, want %v", i, vm.CliVersions[i].CanToggle, want)
				}
			}
		})
	}

	t.Run("page_hints_decoupled_from_sheet_version_count", func(t *testing.T) {
		visCases := []struct {
			name            string
			hasCap          bool
			installedCount  int
			versionCount    int
			wantPageHints   bool
			wantSheetToggle bool
		}{
			{"two_installed_one_version_keeps_page_hints_hides_sheet_toggle", true, 2, 1, true, false},
			{"two_installed_two_versions_shows_both", true, 2, 2, true, true},
			{"one_installed_two_versions_hides_both", true, 1, 2, false, false},
			{"no_cap_hides_both", false, 2, 2, false, false},
		}
		for _, tc := range visCases {
			t.Run(tc.name, func(t *testing.T) {
				gotPage, gotSheet := cliSwitchVisibility(tc.hasCap, tc.installedCount, tc.versionCount)
				if gotPage != tc.wantPageHints || gotSheet != tc.wantSheetToggle {
					t.Fatalf("cliSwitchVisibility(%v,%d,%d)=(%v,%v), want (%v,%v)", tc.hasCap, tc.installedCount, tc.versionCount, gotPage, gotSheet, tc.wantPageHints, tc.wantSheetToggle)
				}
			})
		}
	})
}

func TestBuildNotificationsViewBanners(t *testing.T) {
	webCases := []struct {
		name            string
		prefs           NotificationPrefs
		wantBanners     int
		wantFirstWarn   bool
		wantFirstKey    string
		wantFirstHelp   string
		wantFirstAction corev1.BannerAction
		wantSwitches    bool
	}{
		{
			name:            "web_needs_home_screen",
			prefs:           NotificationPrefs{Supported: true, Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_NEEDS_HOME_SCREEN},
			wantBanners:     1,
			wantFirstWarn:   true,
			wantFirstKey:    text.KeySettingsOnIphoneAddToHomeScreenAndOpenFrom,
			wantFirstHelp:   text.KeySettingsIphonePushHelp,
			wantFirstAction: corev1.BannerAction_BANNER_ACTION_SHOW_HELP,
			wantSwitches:    false,
		},
		{
			name:            "web_unsupported",
			prefs:           NotificationPrefs{Supported: false, Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_UNSUPPORTED},
			wantBanners:     1,
			wantFirstWarn:   true,
			wantFirstKey:    text.KeySettingsThisBrowserDoesNotSupportPushNotifications,
			wantFirstAction: corev1.BannerAction_BANNER_ACTION_UNSPECIFIED,
			wantSwitches:    false,
		},
		{
			name:            "web_denied",
			prefs:           NotificationPrefs{Supported: true, Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_DENIED},
			wantBanners:     1,
			wantFirstWarn:   true,
			wantFirstKey:    text.KeySettingsTheBrowserDeniedNotificationPermission,
			wantFirstHelp:   text.KeySettingsNotificationPermissionHelp,
			wantFirstAction: corev1.BannerAction_BANNER_ACTION_SHOW_HELP,
			wantSwitches:    false,
		},
		{
			name:            "web_all_alerts_off_plus_error",
			prefs:           NotificationPrefs{Supported: true, Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_UNSPECIFIED, ErrorDetail: "net err"},
			wantBanners:     2,
			wantFirstWarn:   true,
			wantFirstKey:    text.KeySettingsSessionAlertsAreOffYouWillNotBeNotified,
			wantFirstAction: corev1.BannerAction_BANNER_ACTION_ENABLE_ATTENTION,
			wantSwitches:    true,
		},
		{
			name:            "web_only_scheduled_on_prompts_security_not_alerts_off",
			prefs:           NotificationPrefs{Supported: true, Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_UNSPECIFIED, NotifyScheduled: true},
			wantBanners:     1,
			wantFirstWarn:   false,
			wantFirstKey:    text.KeySettingsSecurityNotifications,
			wantFirstAction: corev1.BannerAction_BANNER_ACTION_RETRY_PUSH,
			wantSwitches:    true,
		},
		{
			name:         "web_granted_and_scheduled_only_no_banner",
			prefs:        NotificationPrefs{Supported: true, Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED, PushState: corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE, NotifyScheduled: true},
			wantBanners:  0,
			wantSwitches: true,
		},
	}

	for _, tc := range webCases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.PlatformAgentFn = func() string { return "Chrome/131" }
			extra := NewSettingsExtra()
			extra.Notifications = tc.prefs
			got := BuildSettings(st, nil, extra).GetNotifications()
			if len(got.GetBanners()) != tc.wantBanners {
				t.Fatalf("len(Banners)=%d, want %d (%+v)", len(got.GetBanners()), tc.wantBanners, got.GetBanners())
			}
			if got.GetSwitchesEnabled() != tc.wantSwitches {
				t.Fatalf("SwitchesEnabled=%v, want %v", got.GetSwitchesEnabled(), tc.wantSwitches)
			}
			if tc.wantBanners > 0 {
				b := got.GetBanners()[0]
				if b.GetWarnTone() != tc.wantFirstWarn || b.GetText().GetKey() != tc.wantFirstKey || b.GetHelpText().GetKey() != tc.wantFirstHelp || b.GetAction() != tc.wantFirstAction {
					t.Fatalf("banner[0]=(warn=%v text=%q help=%q action=%v), want (%v %q %q %v)",
						b.GetWarnTone(), b.GetText().GetKey(), b.GetHelpText().GetKey(), b.GetAction(),
						tc.wantFirstWarn, tc.wantFirstKey, tc.wantFirstHelp, tc.wantFirstAction)
				}
			}
		})
	}

	t.Run("android_native_push_banners_and_summary", func(t *testing.T) {
		nativeCases := []struct {
			name            string
			prefs           NotificationPrefs
			wantBanners     int
			wantSummaryKey  string
			wantSummaryWarn bool
			wantAction      corev1.BannerAction
			wantActionKey   string
		}{
			{
				name:            "gms_system_fix",
				prefs:           NotificationPrefs{Supported: true, Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED, PushState: corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED, ErrorDetail: "GMS missing", SystemFix: true, NotifyAttention: true},
				wantBanners:     1,
				wantSummaryKey:  text.KeySettingsNotificationsSummaryUnreachable,
				wantSummaryWarn: true,
				wantAction:      corev1.BannerAction_BANNER_ACTION_RETRY_PUSH,
				wantActionKey:   text.KeyNotificationsAndroidFix,
			},
			{
				name:            "permission_denied",
				prefs:           NotificationPrefs{Supported: true, Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_DENIED, PushState: corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_DISABLED, NotifyAttention: true},
				wantBanners:     1,
				wantSummaryKey:  text.KeySettingsNotificationsSummaryUnreachable,
				wantSummaryWarn: true,
				wantAction:      corev1.BannerAction_BANNER_ACTION_RETRY_PUSH,
				wantActionKey:   text.KeySettingsEnable,
			},
			{
				name:            "server_fcm_unconfigured_no_action",
				prefs:           NotificationPrefs{Supported: true, Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED, PushState: corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED, ErrorDetail: "no fcm", NoAction: true, NotifyAttention: true},
				wantBanners:     1,
				wantSummaryKey:  text.KeySettingsNotificationsSummaryUnreachable,
				wantSummaryWarn: true,
				wantAction:      corev1.BannerAction_BANNER_ACTION_UNSPECIFIED,
			},
			{
				name:            "disabled_in_build_no_action",
				prefs:           NotificationPrefs{Supported: false, Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_UNSUPPORTED, PushState: corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_DISABLED, NotifyAttention: true},
				wantBanners:     1,
				wantSummaryKey:  text.KeySettingsNotificationsSummaryOff,
				wantSummaryWarn: false,
				wantAction:      corev1.BannerAction_BANNER_ACTION_UNSPECIFIED,
			},
		}
		for _, tc := range nativeCases {
			t.Run(tc.name, func(t *testing.T) {
				st := NewState(nil)
				st.PlatformAgentFn = func() string { return "android" }
				extra := NewSettingsExtra()
				extra.Notifications = tc.prefs
				got := BuildSettings(st, nil, extra).GetNotifications()
				if got.GetSummaryText().GetKey() != tc.wantSummaryKey || got.GetSummaryWarn() != tc.wantSummaryWarn {
					t.Fatalf("summary=(%q, warn=%v), want (%q, %v)", got.GetSummaryText().GetKey(), got.GetSummaryWarn(), tc.wantSummaryKey, tc.wantSummaryWarn)
				}
				if len(got.GetBanners()) != tc.wantBanners {
					t.Fatalf("len(Banners)=%d, want %d", len(got.GetBanners()), tc.wantBanners)
				}
				b := got.GetBanners()[0]
				if b.GetText().GetKey() != text.KeySettingsNotificationsBackgroundOnlyNotice ||
					len(b.GetText().GetArgs()) != 1 || b.GetText().GetArgs()[0].GetName() != "problem" {
					t.Fatalf("banner text must use parameterized i18n key without sentence join, got %+v", b.GetText())
				}
				if b.GetAction() != tc.wantAction || b.GetActionLabel().GetKey() != tc.wantActionKey {
					t.Fatalf("action=(%v, %q), want (%v, %q)", b.GetAction(), b.GetActionLabel().GetKey(), tc.wantAction, tc.wantActionKey)
				}
			})
		}
	})
}

func TestBuildClientUpdateView(t *testing.T) {
	cases := []struct {
		name               string
		nativeApp          bool
		state              UpdateState
		wantHasUpdate      bool
		wantProtoChanged   bool
		wantPrimaryKey     string
		wantPrimaryArg1    string
		wantPrimaryArg2    string
		wantErrorKey       string
		wantErrorPlain     string
		wantCheckUpToDate  bool
		wantDownloadErrKey string
		wantStatusKey      string
	}{
		{
			name:             "available_same_protocol",
			nativeApp:        true,
			state:            UpdateState{CurrentVersion: "0.28.0", ProtocolVersion: 18, AvailableVersion: "0.29.0", AvailableVersionCode: 82, AvailableProtocolVersion: 18, TotalBytes: 5_976_883},
			wantHasUpdate:    true,
			wantProtoChanged: false,
			wantPrimaryKey:   text.KeySettingsAndroidDownloadAndInstallValue1,
			wantPrimaryArg1:  "5.7 MB",
		},
		{
			name:             "downloading_computes_mib_and_proto_mismatch",
			nativeApp:        true,
			state:            UpdateState{CurrentVersion: "0.28.0", ProtocolVersion: 18, Downloading: true, AvailableVersion: "0.29.0", AvailableProtocolVersion: 19, DownloadedBytes: 2_097_152, TotalBytes: 5_976_883},
			wantHasUpdate:    true,
			wantProtoChanged: true,
			wantPrimaryKey:   text.KeySettingsAndroidDownloadingValue1Value2,
			wantPrimaryArg1:  "2.0 MB",
			wantPrimaryArg2:  "5.7 MB",
		},
		{
			name:              "ready_with_up_to_date_check",
			nativeApp:         true,
			state:             UpdateState{CurrentVersion: "0.28.0", ProtocolVersion: 18, AvailableVersion: "0.29.0", DownloadedVersion: "0.29.0", CheckUpToDate: true},
			wantHasUpdate:     true,
			wantPrimaryKey:    text.KeySettingsAndroidInstall,
			wantCheckUpToDate: true,
		},
		{
			name:               "download_failed_with_check_error",
			nativeApp:          true,
			state:              UpdateState{CurrentVersion: "0.28.0", ProtocolVersion: 18, AvailableVersion: "0.29.0", DownloadError: "404", ErrorMessage: "timeout", CheckUpToDate: true},
			wantHasUpdate:      true,
			wantPrimaryKey:     text.KeySettingsAndroidDownloadAgain,
			wantErrorKey:       text.KeySettingsAndroidCouldNotCheckForUpdatesValue1,
			wantDownloadErrKey: text.KeySettingsAndroidCouldNotDownloadValue1,
		},
		{
			name:          "latest_no_release",
			nativeApp:     true,
			state:         UpdateState{CurrentVersion: "0.29.0", ProtocolVersion: 18, Latest: true},
			wantStatusKey: text.KeySettingsUpToDate,
		},
		{
			name:           "web_error_uses_plain_error_text",
			nativeApp:      false,
			state:          UpdateState{CurrentVersion: "0.29.0", ErrorMessage: "failed"},
			wantErrorPlain: "failed",
		},
		{
			name:           "checking_while_available",
			nativeApp:      true,
			state:          UpdateState{CurrentVersion: "0.28.0", ProtocolVersion: 18, AvailableVersion: "0.29.0", TotalBytes: 5_976_883, Checking: true},
			wantHasUpdate:  true,
			wantPrimaryKey: text.KeySettingsAndroidDownloadAndInstallValue1,
			wantStatusKey:  text.KeySettingsChecking,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildClientUpdateView(tc.state, 18, tc.nativeApp)
			if got.HasUpdate != tc.wantHasUpdate || got.ProtocolChanged != tc.wantProtoChanged {
				t.Fatalf("update=(has=%v protoChanged=%v), want (%v %v)",
					got.HasUpdate, got.ProtocolChanged,
					tc.wantHasUpdate, tc.wantProtoChanged)
			}
			if got.GetPrimaryActionLabel().GetKey() != tc.wantPrimaryKey {
				t.Fatalf("primary=%q, want %q", got.GetPrimaryActionLabel().GetKey(), tc.wantPrimaryKey)
			}
			if tc.wantPrimaryArg1 != "" && got.GetPrimaryActionLabel().GetArgs()[0].GetStrValue() != tc.wantPrimaryArg1 {
				t.Fatalf("primary arg1=%q, want %q", got.GetPrimaryActionLabel().GetArgs()[0].GetStrValue(), tc.wantPrimaryArg1)
			}
			if tc.wantPrimaryArg2 != "" && got.GetPrimaryActionLabel().GetArgs()[1].GetStrValue() != tc.wantPrimaryArg2 {
				t.Fatalf("primary arg2=%q, want %q", got.GetPrimaryActionLabel().GetArgs()[1].GetStrValue(), tc.wantPrimaryArg2)
			}
			if got.GetErrorText().GetKey() != tc.wantErrorKey || got.GetErrorText().GetLiteral() != tc.wantErrorPlain || got.CheckUpToDate != tc.wantCheckUpToDate {
				t.Fatalf("error=(%q %q upToDate=%v), want (%q %q %v)",
					got.GetErrorText().GetKey(), got.GetErrorText().GetLiteral(), got.CheckUpToDate,
					tc.wantErrorKey, tc.wantErrorPlain, tc.wantCheckUpToDate)
			}
			if got.GetDownloadErrorText().GetKey() != tc.wantDownloadErrKey {
				t.Fatalf("downloadError=%q, want %q", got.GetDownloadErrorText().GetKey(), tc.wantDownloadErrKey)
			}
			if tc.wantStatusKey != "" && got.GetStatusText().GetKey() != tc.wantStatusKey {
				t.Fatalf("status=%q, want %q", got.GetStatusText().GetKey(), tc.wantStatusKey)
			}
		})
	}
}

func TestFormatServerHost(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"relay.example.com", "relay.example.com"},
		{"https://relay.example.com/", "relay.example.com"},
		{"https://relay.example.com:8443/v1/ws?x=1#frag", "relay.example.com:8443"},
		{"https://user:pass@relay.example.com:8443/path", "relay.example.com:8443"},
		{"https://a@b:p@ss@relay.example.com:8443/path", "relay.example.com:8443"},
		{"https://[::1]:8443/ws", "[::1]:8443"},
		{"https://[2001:db8::1]/", "[2001:db8::1]"},
		{"https://u@1:p@2@[2001:db8::1]:9443/x", "[2001:db8::1]:9443"},
	}
	for _, tc := range cases {
		if got := formatServerHost(tc.raw); got != tc.want {
			t.Errorf("formatServerHost(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
