package screens

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestBuildConnectionBannerAndDetails(t *testing.T) {
	tests := []struct {
		name             string
		sv               *world.SyncState
		clockSkewed      bool
		wantConnected    bool
		wantBannerKind   corev1.ConnBannerKind
		wantVisible      bool
		wantErrorTone    bool
		wantShowDetails  bool
		wantTextKey      string
		wantDetailKey    string
		wantDisconnKey   string
		wantDisconnCount int64
	}{
		{
			name: "connected hides banner",
			sv: &world.SyncState{
				Connection:       corev1.ConnState_CONN_STATE_CONNECTED,
				NetworkAvailable: true,
				MachinesListed:   true,
				SessionsListed:   true,
			},
			wantConnected: true,
			wantVisible:   false,
		},
		{
			name: "connected with clock skew shows global clock skew banner",
			sv: &world.SyncState{
				Connection:       corev1.ConnState_CONN_STATE_CONNECTED,
				NetworkAvailable: true,
				MachinesListed:   true,
				SessionsListed:   true,
			},
			clockSkewed:    true,
			wantConnected:  true,
			wantBannerKind: corev1.ConnBannerKind_CONN_BANNER_KIND_CLOCK_SKEW,
			wantVisible:    true,
			wantTextKey:    text.KeyErrorsThisDeviceSClockIsBehindTheAccountState,
		},
		{
			name: "display grace hides banner while reconnecting",
			sv: &world.SyncState{
				Connection:       corev1.ConnState_CONN_STATE_RECONNECTING,
				NetworkAvailable: true,
				DisplayGrace:     true,
				LiveLoaded:       true,
			},
			wantConnected: false,
			wantVisible:   false,
		},
		{
			name: "no network empty takes priority over clock skew",
			sv: &world.SyncState{
				Connection:       corev1.ConnState_CONN_STATE_NO_NETWORK,
				NetworkAvailable: false,
			},
			clockSkewed:    true,
			wantBannerKind: corev1.ConnBannerKind_CONN_BANNER_KIND_NO_NETWORK,
			wantVisible:    true,
			wantTextKey:    text.KeyConnectionNoNetworkEmpty,
		},
		{
			name: "no network with kept data",
			sv: &world.SyncState{
				Connection:       corev1.ConnState_CONN_STATE_NO_NETWORK,
				NetworkAvailable: false,
				MachinesListed:   true,
				SessionsListed:   true,
			},
			wantBannerKind: corev1.ConnBannerKind_CONN_BANNER_KIND_NO_NETWORK,
			wantVisible:    true,
			wantTextKey:    text.KeyConnectionNoNetworkPrevious,
		},
		{
			name: "no network without listed sessions is still empty per buildSyncConnBanner",
			sv: &world.SyncState{
				Connection:       corev1.ConnState_CONN_STATE_NO_NETWORK,
				NetworkAvailable: false,
			},
			wantBannerKind: corev1.ConnBannerKind_CONN_BANNER_KIND_NO_NETWORK,
			wantVisible:    true,
			wantTextKey:    text.KeyConnectionNoNetworkEmpty,
		},
		{
			name: "no server cold failure puts failed text directly into Banner.Text",
			sv: &world.SyncState{
				Connection:       corev1.ConnState_CONN_STATE_OFFLINE,
				NetworkAvailable: true,
				ConnectionReason: text.Msg(text.KeyErrorsConnectionTimedOut),
			},
			wantBannerKind:  corev1.ConnBannerKind_CONN_BANNER_KIND_NO_SERVER,
			wantVisible:     true,
			wantErrorTone:   true,
			wantShowDetails: true,
			wantTextKey:     text.KeyConnectionServerFailed,
			wantDetailKey:   text.KeyConnectionServerDetails,
		},
		{
			name: "no server cold failure without reason falls back to retrying text",
			sv: &world.SyncState{
				Connection:       corev1.ConnState_CONN_STATE_OFFLINE,
				NetworkAvailable: true,
			},
			wantBannerKind:  corev1.ConnBannerKind_CONN_BANNER_KIND_NO_SERVER,
			wantVisible:     true,
			wantErrorTone:   true,
			wantShowDetails: true,
			wantTextKey:     text.KeyConnectionServerRetrying,
			wantDetailKey:   text.KeyConnectionServerDetails,
		},
		{
			name: "no server with kept data omits error tone and formats disconnected duration",
			sv: &world.SyncState{
				Connection:       corev1.ConnState_CONN_STATE_OFFLINE,
				NetworkAvailable: true,
				MachinesListed:   true,
				SessionsListed:   true,
				SecurityLoaded:   true,
				DisconnectedAtMs: 1_700_000_000_000,
				ConnectionReason: text.Msg(text.KeyConnectionNoServer),
			},
			wantBannerKind:   corev1.ConnBannerKind_CONN_BANNER_KIND_NO_SERVER,
			wantVisible:      true,
			wantErrorTone:    false,
			wantShowDetails:  true,
			wantTextKey:      text.KeyConnectionServerRetrying,
			wantDetailKey:    text.KeyConnectionServerDetails,
			wantDisconnKey:   text.KeyTimeMinutesAgo,
			wantDisconnCount: 1,
		},
		{
			name: "connecting cold start",
			sv: &world.SyncState{
				Connection:       corev1.ConnState_CONN_STATE_CONNECTING,
				NetworkAvailable: true,
			},
			wantBannerKind: corev1.ConnBannerKind_CONN_BANNER_KIND_WAITING,
			wantVisible:    true,
			wantTextKey:    text.KeyConnectionConnecting,
		},
		{
			name: "reconnecting before live loaded still says connecting per buildSyncConnBanner",
			sv: &world.SyncState{
				Connection:       corev1.ConnState_CONN_STATE_RECONNECTING,
				NetworkAvailable: true,
				SecurityLoaded:   true,
			},
			wantBannerKind: corev1.ConnBannerKind_CONN_BANNER_KIND_WAITING,
			wantVisible:    true,
			wantTextKey:    text.KeyConnectionConnecting,
		},
		{
			name: "reconnecting after live loaded",
			sv: &world.SyncState{
				Connection:       corev1.ConnState_CONN_STATE_RECONNECTING,
				NetworkAvailable: true,
				LiveLoaded:       true,
			},
			wantBannerKind: corev1.ConnBannerKind_CONN_BANNER_KIND_WAITING,
			wantVisible:    true,
			wantTextKey:    text.KeyConnectionReconnecting,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.Cal.NowMs = 1_700_000_060_000
			st.World.AccountClockSkewed = tc.clockSkewed
			vm := BuildConnection(st, tc.sv)
			if vm.Connected != tc.wantConnected {
				t.Fatalf("Connected = %v, want %v", vm.Connected, tc.wantConnected)
			}
			if !tc.wantVisible {
				if vm.Banner != nil && vm.Banner.Visible {
					t.Fatalf("expected hidden banner, got %+v", vm.Banner)
				}
				return
			}
			if vm.Banner == nil || !vm.Banner.Visible {
				t.Fatalf("expected visible banner")
			}
			if vm.Banner.Kind != tc.wantBannerKind {
				t.Fatalf("Banner.Kind = %v, want %v", vm.Banner.Kind, tc.wantBannerKind)
			}
			if vm.Banner.ErrorTone != tc.wantErrorTone {
				t.Fatalf("Banner.ErrorTone = %v, want %v", vm.Banner.ErrorTone, tc.wantErrorTone)
			}
			if vm.Banner.ShowDetails != tc.wantShowDetails {
				t.Fatalf("Banner.ShowDetails = %v, want %v", vm.Banner.ShowDetails, tc.wantShowDetails)
			}
			if got := vm.Banner.Text.GetKey(); got != tc.wantTextKey {
				t.Fatalf("Banner.Text.Key = %q, want %q", got, tc.wantTextKey)
			}
			if got := vm.Banner.DetailText.GetKey(); got != tc.wantDetailKey {
				t.Fatalf("Banner.DetailText.Key = %q, want %q", got, tc.wantDetailKey)
			}
			if got := vm.ServerDetails.GetDisconnectedDurationText().GetKey(); got != tc.wantDisconnKey {
				t.Fatalf("ServerDetails.DisconnectedDurationText.Key = %q, want %q", got, tc.wantDisconnKey)
			}
			if tc.wantDisconnCount > 0 {
				args := vm.ServerDetails.GetDisconnectedDurationText().GetArgs()
				if len(args) == 0 || args[0].GetIntValue() != tc.wantDisconnCount {
					t.Fatalf("ServerDetails.DisconnectedDurationText args = %+v, want count=%d", args, tc.wantDisconnCount)
				}
			}
		})
	}
}

func TestBuildHomeBannersAndPrefs(t *testing.T) {
	findBanner := func(vm *corev1.HomeViewModel, kind string) *corev1.BannerView {
		for _, b := range vm.GetBanners() {
			if b.GetKind() == kind {
				return b
			}
		}
		return nil
	}

	st := NewState(nil)
	st.World.Connection = lists.ConnConnected
	st.World.AccountClockSkewed = true
	st.World.IsManager = true
	st.RecoveryPending = true
	st.RecoveryReadyMs = 1_791_078_060_000
	st.SessionListError = world.Reason{Kind: world.ReasonConnectionTimedOut}
	st.World.PrefsSyncing = true

	vm := BuildHome(st, 30)
	if b := findBanner(vm, "clock_skew"); b == nil || !b.GetWarnTone() || !b.GetClockIcon() || !b.GetShowInSidebar() || b.GetAction() != corev1.BannerAction_BANNER_ACTION_UNSPECIFIED || b.GetText().GetKey() != text.KeyErrorsThisDeviceSClockIsBehindTheAccountState {
		t.Fatalf("clock skew banner = %+v", b)
	}
	if b := findBanner(vm, "recovery"); b == nil || !b.GetWarnTone() || !b.GetShowInSidebar() || b.GetAction() != corev1.BannerAction_BANNER_ACTION_OPEN_SECURITY || b.GetActionLabel().GetKey() != text.KeyDockHandle {
		t.Fatalf("manager pending recovery banner = %+v", b)
	}
	if b := findBanner(vm, "list_error"); b == nil || !b.GetErrorTone() || !b.GetShowInSidebar() || !b.GetShowInEmpty() || b.GetAction() != corev1.BannerAction_BANNER_ACTION_RETRY_LOAD || b.GetText().GetKey() != text.KeyErrorsConnectionTimedOut || b.GetActionLabel().GetKey() != text.KeyCommonRetry {
		t.Fatalf("list error banner = %+v", b)
	}
	if b := findBanner(vm, "prefs_syncing"); b == nil || !b.GetSyncing() || !b.GetShowInSidebar() || !b.GetShowInEmpty() || b.GetAction() != corev1.BannerAction_BANNER_ACTION_UNSPECIFIED || b.GetText().GetKey() != text.KeyProjectsSyncing {
		t.Fatalf("prefs syncing banner = %+v", b)
	}

	// Non-manager never gets a Home recovery banner.
	st.World.IsManager = false
	vm = BuildHome(st, 30)
	if b := findBanner(vm, "recovery"); b != nil {
		t.Fatalf("expected no recovery banner for non-manager, got %+v", b)
	}

	// Manager with stale recovery status (not pending) gets non-actionable recovery banner.
	st.World.IsManager = true
	st.RecoveryPending = false
	st.RecoveryStatusStale = true
	st.World.PrefsSyncing = false
	st.World.PrefsLoadFailed = true
	vm = BuildHome(st, 30)
	if b := findBanner(vm, "recovery"); b == nil || b.GetAction() != corev1.BannerAction_BANNER_ACTION_UNSPECIFIED || b.GetActionLabel() != nil || b.GetText().GetKey() != text.KeySecuritySecurityStateMayBeOutOfDateConnectAnd {
		t.Fatalf("stale recovery banner = %+v", b)
	}
	// The projects could not be read either: the banner about the lists reads both again.
	if b := findBanner(vm, "prefs_load_failed"); b != nil || findBanner(vm, "list_error") == nil {
		t.Fatalf("lists and projects unread: banners = %+v", vm.GetBanners())
	}
	st.SessionListError = world.Reason{}
	vm = BuildHome(st, 30)
	if b := findBanner(vm, "prefs_load_failed"); b == nil || !b.GetErrorTone() || b.GetShowInSidebar() || !b.GetShowInEmpty() || b.GetAction() != corev1.BannerAction_BANNER_ACTION_RETRY_LOAD || b.GetActionLabel().GetKey() != text.KeyCommonRetry {
		t.Fatalf("prefs load failed banner = %+v", b)
	}

	// Cached prefs suppress PREFS_LOAD_FAILED banner.
	st.World.Prefs = &v1.ProjectPrefs{Schema: 1}
	vm = BuildHome(st, 30)
	if b := findBanner(vm, "prefs_load_failed"); b != nil {
		t.Fatalf("expected nil prefs load failed banner when cached prefs exist, got %+v", b)
	}

	// BuildConnection promotes clock skew into Banner when connected and clears it when healthy.
	connHealthy := BuildConnection(NewState(nil), &world.SyncState{Connection: corev1.ConnState_CONN_STATE_CONNECTED, NetworkAvailable: true})
	if connHealthy.Banner != nil && connHealthy.Banner.Visible {
		t.Fatalf("expected hidden banner when healthy, got %+v", connHealthy.Banner)
	}
	connFromWorld := BuildConnection(st, &world.SyncState{Connection: corev1.ConnState_CONN_STATE_CONNECTED, NetworkAvailable: true})
	if connFromWorld.GetBanner().GetKind() != corev1.ConnBannerKind_CONN_BANNER_KIND_CLOCK_SKEW ||
		connFromWorld.GetBanner().GetText().GetKey() != text.KeyErrorsThisDeviceSClockIsBehindTheAccountState {
		t.Fatalf("clock skew banner from world = %+v", connFromWorld.Banner)
	}
}

func TestBuildSessionHeaderTerminalAndFrozenAt(t *testing.T) {
	st := NewState(nil)
	st.World.Connection = lists.ConnOffline
	st.DisconnectedAtMs = 1_700_000_050_000
	online := false
	mac := &lists.Machine{ID: "m1", Online: false, Reachable: &online, LastSeenMs: 1_700_000_010_000}
	sess := &lists.Session{ID: "s1", MachineID: "m1", Info: &v1.Session{Id: "s1", Cwd: "/repo"}}
	st.World.Machines = []*lists.Machine{mac}
	st.World.Sessions = []*lists.Session{sess}

	snap := world.SessionSnapshot{
		Found:            true,
		Conn:             lists.ConnOffline,
		Session:          sess,
		Machine:          mac,
		TerminalReady:    false,
		TerminalWaiting:  true,
		DisconnectedAtMs: 1_700_000_050_000,
	}
	vm := BuildSessionView(snap, st, &corev1.SessionScreenRequest{SessionId: "s1"}, nil)
	if vm.Header.TerminalReady || !vm.Header.TerminalWaiting {
		t.Fatalf("unexpected terminal flags: ready=%v waiting=%v", vm.Header.TerminalReady, vm.Header.TerminalWaiting)
	}
	if vm.Header.FrozenAtMs != 1_700_000_010_000 {
		t.Fatalf("FrozenAtMs = %d, want offline_since_ms 1700000010000", vm.Header.FrozenAtMs)
	}

	mac.LastSeenMs = 0
	vm2 := BuildSessionView(snap, st, &corev1.SessionScreenRequest{SessionId: "s1"}, nil)
	if vm2.Header.FrozenAtMs != 1_700_000_050_000 {
		t.Fatalf("FrozenAtMs = %d, want disconnected_at_ms 1700000050000", vm2.Header.FrozenAtMs)
	}
}

func TestBuildHomeSuppressesWaitingHeadlineDuringDisplayGrace(t *testing.T) {
	st := NewState(nil)
	st.World.Connection = lists.ConnConnecting
	st.DisplayGrace = true
	vm := BuildHome(st, 30)
	if vm.Headline != nil && (vm.Headline.IsConnecting || vm.Headline.Title != nil) {
		t.Fatalf("expected waiting headline suppressed during DisplayGrace, got %+v", vm.Headline)
	}

	st.DisplayGrace = false
	vm2 := BuildHome(st, 30)
	if vm2.Headline == nil || !vm2.Headline.IsConnecting || vm2.Headline.Title.GetKey() != text.KeyConnectionConnecting {
		t.Fatalf("expected connecting headline once DisplayGrace ends, got %+v", vm2.Headline)
	}
}

func TestSettingsSecuritySummaryAndMachineManagementFlags(t *testing.T) {
	st := NewState(nil)
	st.World.Connection = lists.ConnConnected
	st.World.Machines = []*lists.Machine{
		{ID: "m-in-dir", Online: true},
		{ID: "m-archived", Online: false, Archived: true},
	}

	// Non-manager client in directory -> CanPrepareHandoff=true, AuthorityNameText populated.
	memberSV := &world.SyncState{
		Connection:        corev1.ConnState_CONN_STATE_CONNECTED,
		SecurityLoaded:    true,
		IsManager:         false,
		SelfDeviceID:      "client-2",
		AuthorityDeviceID: "client-1",
		Devices: []*world.SyncDevice{
			{DeviceID: "client-1", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, Meta: &v1.DeviceMeta{Name: "Main Phone"}},
			{DeviceID: "client-2", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT},
			{DeviceID: "m-in-dir", Kind: v1.DeviceKind_DEVICE_KIND_MACHINE},
		},
	}
	ApplySyncStateTexts(memberSV, nil, 0, world.Reason{})
	settingsVM := BuildSettings(st, memberSV, NewSettingsExtra())
	if settingsVM.Security.AuthorityName != "Main Phone" {
		t.Fatalf("unexpected AuthorityName: %q", settingsVM.Security.AuthorityName)
	}
	if settingsVM.Security.LeaseRenewalAdvice.GetKey() != text.KeySecurityOpenToRenew {
		t.Fatalf("unexpected LeaseRenewalAdvice: %+v", settingsVM.Security.LeaseRenewalAdvice)
	}

	// Manager viewing archived machine (not in device directory) vs in-dir machine -> CanDeleteRecords checks !inDeviceDir.
	mgrSV := &world.SyncState{
		Connection:        corev1.ConnState_CONN_STATE_CONNECTED,
		SecurityLoaded:    true,
		IsManager:         true,
		SelfDeviceID:      "client-1",
		AuthorityDeviceID: "client-1",
		Devices: []*world.SyncDevice{
			{DeviceID: "client-1", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT},
			{DeviceID: "m-in-dir", Kind: v1.DeviceKind_DEVICE_KIND_MACHINE},
		},
	}
	ApplySyncStateTexts(mgrSV, nil, 0, world.Reason{})
	inDirVM := BuildMachineSettings(st, mgrSV, NewSettingsExtra(), "m-in-dir")
	if inDirVM.Management.CanDeleteRecords {
		t.Fatal("expected CanDeleteRecords=false when machine is still in device directory")
	}
	archivedVM := BuildMachineSettings(st, mgrSV, NewSettingsExtra(), "m-archived")
	if !archivedVM.Management.CanDeleteRecords {
		t.Fatal("expected CanDeleteRecords=true for archived machine not in device directory")
	}
}

func TestScheduleDetailInitialLoaded(t *testing.T) {
	st := NewState(nil)
	detailVM := BuildScheduleDetail(st, "m1", "t1", 30)
	if detailVM.InitialLoaded {
		t.Fatal("expected ScheduleDetailView.InitialLoaded=false before lists/prefs load")
	}

	st.World.SessionsListed = true
	detailVM2 := BuildScheduleDetail(st, "m1", "t1", 30)
	if !detailVM2.InitialLoaded {
		t.Fatal("expected ScheduleDetailView.InitialLoaded=true once SessionsListed")
	}
}

func TestSchedulesSkipMachinesTheCoreDoesNotUse(t *testing.T) {
	st := NewState(nil)
	st.World.MachinesListed = true
	st.World.SessionsListed = true
	st.World.Machines = []*lists.Machine{{ID: "m-removed", Online: true}}
	st.Schedules.MachineUsable = func(string) bool { return false }
	vm := BuildSchedules(st, 30)
	if vm.Loading {
		t.Fatal("a machine without a snapshot because it is untrusted must not hold the list loading")
	}
	if vm.UnsupportedNotice != nil {
		t.Fatal("an untrusted machine alone must not ask to update remote-agent for schedules")
	}
}
