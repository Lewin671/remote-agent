package screens

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestBuildHomeStructuredAttentionAndHighlight(t *testing.T) {
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
	st.World.Connection = lists.ConnConnected
	st.World.LiveLoaded = true
	st.World.Machines = []*lists.Machine{
		{
			ID:     "m1",
			Online: true,
			Meta: &v1.MachineMeta{
				Hostname: "dev-box",
				Capabilities: &v1.MachineCapabilities{
					ApprovalAlways: true,
				},
			},
		},
	}
	st.World.MachinesListed = true
	st.World.SessionsListed = true
	st.World.Sessions = []*lists.Session{
		{
			ID:        "s-cmd",
			MachineID: "m1",
			UpdatedMs: 1_700_000_000_000,
			Info: &v1.Session{
				Id:     "s-cmd",
				Cwd:    "/work/app",
				Title:  "Fix tests",
				Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
			},
			Pending: lists.PendingAction{
				HasApproval:     true,
				ApprovalID:      "ap-1",
				ApprovalCommand: "go test ./...",
			},
		},
		{
			ID:        "s-tool",
			MachineID: "m1",
			UpdatedMs: 1_699_999_990_000,
			Info: &v1.Session{
				Id:     "s-tool",
				Cwd:    "/work/app",
				Title:  "Edit config",
				Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
			},
			Pending: lists.PendingAction{
				HasApproval:      true,
				ApprovalID:       "ap-2",
				ApprovalToolName: "Write",
			},
		},
	}

	vm := BuildHome(st, 0)
	if vm.Headline == nil || vm.Headline.HighlightArg != "count" || len(vm.Headline.GetTitle().GetArgs()) == 0 || vm.Headline.GetTitle().GetArgs()[0].GetIntValue() != 2 {
		t.Fatalf("expected headline highlightArg=count with count=2, got %+v", vm.Headline)
	}
	if len(vm.Attention) != 2 || vm.Attention[0].Detail == nil || vm.Attention[0].Detail.GetLiteral() != "go test ./..." {
		t.Fatalf("expected structured Detail literal=\"go test ./...\", got %+v", vm.Attention)
	}

	// Tool approval without command still populates Attention row and Waiting tile cleanly.
	st.World.Sessions = st.World.Sessions[1:]
	vmTool := BuildHome(st, 0)
	if len(vmTool.Tiles) != 1 || vmTool.Tiles[0].GetStatusText().GetKey() != text.KeyListStateRequestPermissionPlain {
		t.Fatalf("expected RequestPermissionPlain tile for tool approval, got %+v", vmTool.Tiles)
	}
}

func TestBuildHomeDisplayGraceHoldsConnectedHeadlineAndHidesUnlinked(t *testing.T) {
	unlinkedFalse := false
	unlinkedTrue := true
	cases := []struct {
		name          string
		conn          lists.ConnectionKind
		worldUnlinked bool
		displayGrace  bool
		wantConnState corev1.ConnState
		wantHeadline  corev1.HeadlineKind
		wantRowStatus corev1.SessionDisplayStatus
	}{
		{
			name:          "offline_during_display_grace_keeps_connected_headline_and_row_status",
			conn:          lists.ConnOffline,
			worldUnlinked: true,
			displayGrace:  true,
			wantConnState: corev1.ConnState_CONN_STATE_OFFLINE,
			wantHeadline:  corev1.HeadlineKind_HEADLINE_KIND_RUNNING,
			wantRowStatus: corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_RUNNING,
		},
		{
			name:          "reconnecting_during_display_grace_keeps_connected_headline",
			conn:          lists.ConnReconnecting,
			worldUnlinked: false,
			displayGrace:  true,
			wantConnState: corev1.ConnState_CONN_STATE_RECONNECTING,
			wantHeadline:  corev1.HeadlineKind_HEADLINE_KIND_RUNNING,
			wantRowStatus: corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_RUNNING,
		},
		{
			name:          "offline_after_grace_expires_shows_error_headline_and_unlinked_row",
			conn:          lists.ConnOffline,
			worldUnlinked: true,
			displayGrace:  false,
			wantConnState: corev1.ConnState_CONN_STATE_OFFLINE,
			wantHeadline:  corev1.HeadlineKind_HEADLINE_KIND_ERROR,
			wantRowStatus: corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_UNLINKED,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
			st.DisplayGrace = tc.displayGrace
			unlinkedPtr := &unlinkedFalse
			if tc.worldUnlinked {
				unlinkedPtr = &unlinkedTrue
			}
			mUnlinked := tc.worldUnlinked
			mReachable := !tc.worldUnlinked && tc.conn == lists.ConnConnected
			st.World = lists.World{
				Connection:     tc.conn,
				Unlinked:       unlinkedPtr,
				LiveLoaded:     true,
				MachinesListed: true,
				SessionsListed: true,
				Machines: []*lists.Machine{
					{
						ID:        "m1",
						Online:    true,
						Reachable: &mReachable,
						Unlinked:  &mUnlinked,
						Meta:      &v1.MachineMeta{Hostname: "dev-box"},
					},
				},
				Sessions: []*lists.Session{
					{
						ID:        "s1",
						MachineID: "m1",
						UpdatedMs: 1_700_000_000_000,
						Info: &v1.Session{
							Id:     "s1",
							Cwd:    "/work/app",
							Title:  "Active run",
							Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
						},
					},
				},
			}

			vm := BuildHome(st, 0)
			if vm.Connection == nil || vm.Connection.State != tc.wantConnState {
				t.Fatalf("expected Connection.State=%v, got %+v", tc.wantConnState, vm.Connection)
			}
			if vm.Headline == nil || vm.Headline.Kind != tc.wantHeadline {
				t.Fatalf("expected Headline.Kind=%v, got %+v", tc.wantHeadline, vm.Headline)
			}
			if len(vm.Running) != 1 || vm.Running[0].Status != tc.wantRowStatus {
				t.Fatalf("expected Running[0].Status=%v, got %+v", tc.wantRowStatus, vm.Running)
			}
		})
	}
}

func TestBuildSessionDisplayGraceHoldsEnabledComposerAndStatus(t *testing.T) {
	unlinkedTrue := true
	cases := []struct {
		name            string
		displayGrace    bool
		wantStatus      corev1.SessionDisplayStatus
		wantEnabled     bool
		wantDisabledKey string
	}{
		{
			name:            "reconnecting_during_display_grace_keeps_enabled_composer_and_status",
			displayGrace:    true,
			wantStatus:      corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_RUNNING,
			wantEnabled:     true,
			wantDisabledKey: "",
		},
		{
			name:            "reconnecting_after_grace_expires_shows_unlinked_and_connect_hint",
			displayGrace:    false,
			wantStatus:      corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_UNLINKED,
			wantEnabled:     false,
			wantDisabledKey: "composer.ios_connect_send",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.DisplayGrace = tc.displayGrace
			st.World = lists.World{Connection: lists.ConnReconnecting, Unlinked: &unlinkedTrue}
			reachableFalse := false
			in := world.SessionSnapshot{
				Found:          true,
				SessionsListed: true,
				LiveLoaded:     true,
				Conn:           lists.ConnReconnecting,
				Unlinked:       true,
				Session: &lists.Session{
					ID:        "s1",
					MachineID: "m1",
					Info: &v1.Session{
						Id:     "s1",
						Title:  "Run",
						Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
					},
				},
				Machine: &lists.Machine{
					ID:        "m1",
					Online:    true,
					Reachable: &reachableFalse,
				},
			}
			vm := BuildSessionView(in, st, nil, nil)
			if vm.Header == nil || vm.Header.Status != tc.wantStatus {
				t.Fatalf("expected Header.Status=%v, got %+v", tc.wantStatus, vm.Header)
			}
			if vm.Composer == nil || vm.Composer.Enabled != tc.wantEnabled {
				t.Fatalf("expected Composer.Enabled=%v, got %+v", tc.wantEnabled, vm.Composer)
			}
			gotKey := ""
			if vm.Composer.DisabledReason != nil {
				gotKey = vm.Composer.DisabledReason.Key
			}
			if gotKey != tc.wantDisabledKey {
				t.Fatalf("expected DisabledReason.Key=%q, got %q", tc.wantDisabledKey, gotKey)
			}
		})
	}
}

func TestBuildHomeAndSessionColdStartReachabilityUnknown(t *testing.T) {
	unlinkedTrue := true
	unlinkedFalse := false
	reachableFalse := false
	cases := []struct {
		name                string
		conn                lists.ConnectionKind
		worldUnlinked       bool
		reachabilityUnknown bool
		wantRowStatus       corev1.SessionDisplayStatus
		wantReachability    corev1.ComputerReachability
		wantUnlinked        bool
		wantEnabled         bool
		wantDisabledKey     string
	}{
		{
			name:                "cold_start_connecting_before_stream_ready_hides_offline_and_unlinked",
			conn:                lists.ConnConnecting,
			worldUnlinked:       true,
			reachabilityUnknown: true,
			wantRowStatus:       corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_RUNNING,
			wantReachability:    corev1.ComputerReachability_COMPUTER_REACHABILITY_UNKNOWN,
			wantUnlinked:        false,
			wantEnabled:         false,
			wantDisabledKey:     "connection.connecting",
		},
		{
			name:                "cold_start_between_stream_ready_and_lists_fetched_stays_connecting",
			conn:                lists.ConnConnected,
			worldUnlinked:       true,
			reachabilityUnknown: true,
			wantRowStatus:       corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_RUNNING,
			wantReachability:    corev1.ComputerReachability_COMPUTER_REACHABILITY_UNKNOWN,
			wantUnlinked:        false,
			wantEnabled:         false,
			wantDisabledKey:     "connection.connecting",
		},
		{
			name:                "cold_start_grace_expired_while_unlinked_exposes_unlinked",
			conn:                lists.ConnConnecting,
			worldUnlinked:       true,
			reachabilityUnknown: false,
			wantRowStatus:       corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_UNLINKED,
			wantReachability:    corev1.ComputerReachability_COMPUTER_REACHABILITY_OFFLINE,
			wantUnlinked:        true,
			wantEnabled:         false,
			wantDisabledKey:     "composer.ios_connect_send",
		},
		{
			name:                "lists_fetched_machine_offline_shows_offline",
			conn:                lists.ConnConnected,
			worldUnlinked:       false,
			reachabilityUnknown: false,
			wantRowStatus:       corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_OFFLINE,
			wantReachability:    corev1.ComputerReachability_COMPUTER_REACHABILITY_OFFLINE,
			wantUnlinked:        false,
			wantEnabled:         false,
			wantDisabledKey:     "composer.connect_computer_send",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
			st.ReachabilityUnknown = tc.reachabilityUnknown
			unlinkedPtr := &unlinkedFalse
			if tc.worldUnlinked {
				unlinkedPtr = &unlinkedTrue
			}
			mUnlinked := tc.worldUnlinked
			m := &lists.Machine{
				ID:                  "m1",
				Online:              false,
				LastSeenMs:          1_699_999_940_000,
				Reachable:           &reachableFalse,
				Unlinked:            &mUnlinked,
				ReachabilityUnknown: tc.reachabilityUnknown,
			}
			s := &lists.Session{
				ID:        "s1",
				MachineID: "m1",
				UpdatedMs: 1_699_999_990_000,
				Info: &v1.Session{
					Id:     "s1",
					Cwd:    "/Users/me/proj",
					Title:  "Run",
					Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
				},
			}
			st.World = lists.World{
				Connection:     tc.conn,
				Unlinked:       unlinkedPtr,
				MachinesListed: !tc.worldUnlinked,
				SessionsListed: true,
				LiveLoaded:     true,
				Machines:       []*lists.Machine{m},
				Sessions:       []*lists.Session{s},
			}

			homeVM := BuildHome(st, 0)
			if len(homeVM.Running) != 1 || homeVM.Running[0].Status != tc.wantRowStatus {
				t.Fatalf("expected Home Running[0].Status=%v, got %+v", tc.wantRowStatus, homeVM.Running)
			}

			in := world.SessionSnapshot{
				Found:               true,
				SessionsListed:      true,
				LiveLoaded:          true,
				Conn:                tc.conn,
				Unlinked:            tc.worldUnlinked,
				ReachabilityUnknown: tc.reachabilityUnknown,
				Session:             s,
				Machine:             m,
			}
			sessVM := BuildSessionView(in, st, nil, nil)
			if sessVM.Header == nil || sessVM.Header.Status != tc.wantRowStatus {
				t.Fatalf("expected Header.Status=%v, got %+v", tc.wantRowStatus, sessVM.Header)
			}
			if sessVM.Header.ComputerReachability != tc.wantReachability {
				t.Fatalf("expected ComputerReachability=%v, got %v", tc.wantReachability, sessVM.Header.ComputerReachability)
			}
			if sessVM.Header.ComputerOnline {
				t.Fatalf("expected ComputerOnline=false, got true")
			}
			if sessVM.Header.ComputerUnlinked != tc.wantUnlinked {
				t.Fatalf("expected ComputerUnlinked=%v, got %v", tc.wantUnlinked, sessVM.Header.ComputerUnlinked)
			}
			if tc.reachabilityUnknown && sessVM.BottomCard.GetVisible() {
				t.Fatalf("expected BottomCard hidden during ReachabilityUnknown, got %+v", sessVM.BottomCard)
			}
			if sessVM.Composer == nil || sessVM.Composer.Enabled != tc.wantEnabled {
				t.Fatalf("expected Composer.Enabled=%v, got %+v", tc.wantEnabled, sessVM.Composer)
			}
			gotKey := ""
			if sessVM.Composer.DisabledReason != nil {
				gotKey = sessVM.Composer.DisabledReason.Key
			}
			if gotKey != tc.wantDisabledKey {
				t.Fatalf("expected DisabledReason.Key=%q, got %q", tc.wantDisabledKey, gotKey)
			}
			if sessVM.Composer.ShowDisabledReason == tc.reachabilityUnknown {
				t.Fatalf("expected ShowDisabledReason=%v, got %v", !tc.reachabilityUnknown, sessVM.Composer.ShowDisabledReason)
			}
		})
	}
}

func TestBuildHomePopupRowLocalizesDiagnosticPreview(t *testing.T) {
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
	st.World.Connection = lists.ConnConnected
	st.World.LiveLoaded = true
	st.World.MachinesListed = true
	st.World.SessionsListed = true
	st.World.Machines = []*lists.Machine{
		{
			ID:     "m1",
			Online: true,
			Meta:   &v1.MachineMeta{Hostname: "dev-box"},
		},
	}
	st.World.Sessions = []*lists.Session{
		{
			ID:        "s-popup",
			MachineID: "m1",
			UpdatedMs: 1_700_000_000_000,
			Info: &v1.Session{
				Id:           "s-popup",
				Cwd:          "/work/app",
				Title:        "Investigate popup",
				Status:       v1.SessionStatus_SESSION_STATUS_BLOCKED,
				StatusDetail: "● Agent(self: Worker) · Generating",
			},
			Pending: lists.PendingAction{
				HasPopup:     true,
				PopupPreview: "● Agent(self: Worker) · Generating",
			},
		},
	}

	vm := BuildHome(st, 0)
	if len(vm.Attention) != 1 {
		t.Fatalf("expected 1 attention row, got %d", len(vm.Attention))
	}
	att := vm.Attention[0]
	if att == nil || att.GetKindText() == nil || att.GetKindText().GetKey() != "list_state.popup" {
		t.Fatalf("expected attention kind key list_state.popup, got %+v", att)
	}

}

func TestBuildHomeEmptyLoadingKind(t *testing.T) {
	st := NewState(nil)
	st.World.Connection = lists.ConnConnected
	loadingVM := BuildHome(st, 0)
	if loadingVM.GetEmpty().GetKind() != corev1.HomeEmptyKind_HOME_EMPTY_KIND_LOADING {
		t.Fatalf("expected HOME_EMPTY_KIND_LOADING while lists are unloaded, got %v", loadingVM.GetEmpty().GetKind())
	}
	if got := loadingVM.GetSubtitle().GetKey(); got != text.KeyCommonLoading {
		t.Fatalf("the title says %q while lists are unloaded, want %q", got, text.KeyCommonLoading)
	}
	st.World.MachinesListed = true
	st.World.Machines = []*lists.Machine{{ID: "m1", Online: true, Meta: &v1.MachineMeta{Hostname: "dev-box"}}}
	if BuildHome(st, 0).GetNewTaskPrimary() {
		t.Fatal("NewTaskPrimary = true before it is known whether a session is open")
	}
	// Once the reading has failed, one banner speaks for the page.
	st.SessionListError, st.World.SessionListError, st.World.PrefsLoadFailed = world.Reason{Kind: world.ReasonConnectionTimedOut}, "timeout", true
	failedVM := BuildHome(st, 0)
	if e := failedVM.GetEmpty(); e.GetKind() != corev1.HomeEmptyKind_HOME_EMPTY_KIND_LIST_FAILED || e.GetMessage() != nil || e.GetSidebarNote() != nil || e.GetCanRetry() || !e.GetSaidAlready() {
		t.Fatalf("empty view after a failed listing = %+v", e)
	}
	if failedVM.GetSubtitle().GetKey() != text.KeyHomeSessionsUnavailable || failedVM.GetEndedTail() != nil || failedVM.GetNewTaskPrimary() || len(failedVM.GetBanners()) != 1 || failedVM.GetBanners()[0].GetShowInEmpty() {
		t.Fatalf("after a failed listing: subtitle = %v, tail = %v, NewTaskPrimary = %v, banners = %v", failedVM.GetSubtitle(), failedVM.GetEndedTail(), failedVM.GetNewTaskPrimary(), failedVM.GetBanners())
	}
	st.SessionListError, st.World.SessionListError, st.World.PrefsLoadFailed = world.Reason{}, "", false
	st.World.SessionsListed = true
	st.World.LiveLoaded = true
	st.World.Sessions = []*lists.Session{{
		ID: "s1", MachineID: "m1", UpdatedMs: 1_700_000_000_000,
		Info: &v1.Session{Id: "s1", Cwd: "/work/app", Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
	}}
	readyVM := BuildHome(st, 0)
	if readyVM.GetEmpty().GetKind() != corev1.HomeEmptyKind_HOME_EMPTY_KIND_NONE {
		t.Fatalf("expected HOME_EMPTY_KIND_NONE with active sessions, got %v", readyVM.GetEmpty().GetKind())
	}
}

func TestBuildNewSessionPromptsMachineChoiceWhenSavedMissingInMultiMachineAccount(t *testing.T) {
	st := NewState(nil)
	st.World.Connection = lists.ConnConnected
	st.World.MachinesListed = true
	st.World.Machines = []*lists.Machine{
		{ID: "m-a", Online: true, Meta: &v1.MachineMeta{Hostname: "Box A"}},
		{ID: "m-b", Online: true, Meta: &v1.MachineMeta{Hostname: "Box B"}},
	}
	st.World.Prefs = &v1.ProjectPrefs{
		Schema: 1,
		Settings: []*v1.ProjectSettings{
			{Path: "/work/app", MachineId: "m-removed"},
		},
	}
	vm := BuildNewSession(st, "/work/app")
	if vm.GetCanStart() {
		t.Fatalf("expected CanStart=false when user must choose machine, got %+v", vm)
	}
	if vm.GetConfig().GetMachineId() != "" {
		t.Fatalf("expected empty MachineId without auto-fallback, got %q", vm.GetConfig().GetMachineId())
	}
	var sawChoiceNotice bool
	for _, n := range vm.GetNotices() {
		if n.GetKind() == corev1.NoticeKind_NOTICE_KIND_CONFIG_FALLBACK &&
			n.GetAction() == corev1.NoticeActionKind_NOTICE_ACTION_KIND_CHANGE_MACHINE &&
			n.GetText().GetKey() == "new_session.saved_machine_unavailable_choose" {
			sawChoiceNotice = true
		}
	}
	if !sawChoiceNotice {
		t.Fatalf("expected NOTICE_KIND_CONFIG_FALLBACK with CHANGE_MACHINE action, got %+v", vm.GetNotices())
	}
}

func TestNewSessionPrefsBlocked(t *testing.T) {
	cases := []struct {
		name        string
		mutate      func(*State)
		wantBlocked bool
		wantKey     string
	}{
		{
			name:        "disconnected",
			mutate:      func(st *State) { st.World.Connection = lists.ConnReconnecting; st.World.PrefsLoaded = true },
			wantBlocked: true,
			wantKey:     "projects.connect_to_edit",
		},
		{
			name:        "offline_unlinked",
			mutate:      func(st *State) { st.World.Connection = lists.ConnOffline; st.World.PrefsLoaded = true },
			wantBlocked: true,
			wantKey:     "projects.connect_to_edit",
		},
		{
			name:        "prefs_unloaded",
			mutate:      func(st *State) { st.World.Connection = lists.ConnConnected; st.World.PrefsLoaded = false },
			wantBlocked: true,
			wantKey:     "common.loading",
		},
		{
			name: "clock_skewed",
			mutate: func(st *State) {
				st.World.Connection = lists.ConnConnected
				st.World.PrefsLoaded = true
				st.World.AccountClockSkewed = true
			},
			wantBlocked: true,
			wantKey:     "errors.this_device_s_clock_is_behind_the_account_state_remote",
		},
		{
			name: "control_lost",
			mutate: func(st *State) {
				st.World.Connection = lists.ConnConnected
				st.World.PrefsLoaded = true
				st.World.AccountControlLost = true
			},
			wantBlocked: true,
			wantKey:     "errors.remote_control_expired_saving_changes_session_control_and_new",
		},
		{
			name:        "ready",
			mutate:      func(st *State) { st.World.Connection = lists.ConnConnected; st.World.PrefsLoaded = true },
			wantBlocked: false,
			wantKey:     "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			tc.mutate(st)
			vm := BuildNewSession(st, "/work/app")
			if vm.GetPrefsBlocked() != tc.wantBlocked {
				t.Fatalf("prefsBlocked=%v, want %v", vm.GetPrefsBlocked(), tc.wantBlocked)
			}
			if gotKey := vm.GetPrefsBlockedReason().GetKey(); gotKey != tc.wantKey {
				t.Fatalf("prefsBlockedReason.key=%q, want %q", gotKey, tc.wantKey)
			}
		})
	}
}

func TestConnectionSidebarBadgeText(t *testing.T) {
	cases := []struct {
		name         string
		conn         lists.ConnectionKind
		displayGrace bool
		wantKey      string
	}{
		{"connected_hidden", lists.ConnConnected, false, ""},
		{"connecting_no_grace", lists.ConnConnecting, false, "connection.connecting_conn_check"},
		{"connecting_grace", lists.ConnConnecting, true, ""},
		{"reconnecting_no_grace", lists.ConnReconnecting, false, "connection.reconnecting_conn_check"},
		{"reconnecting_grace", lists.ConnReconnecting, true, ""},
		{"offline", lists.ConnOffline, false, "connection.no_server"},
		{"no_network", lists.ConnNoNetwork, false, "connection.no_network"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.World.Connection = tc.conn
			st.DisplayGrace = tc.displayGrace
			vm := BuildHome(st, 0)
			if got := vm.GetConnection().GetSidebarBadgeText().GetKey(); got != tc.wantKey {
				t.Fatalf("sidebarBadgeText.key=%q, want %q", got, tc.wantKey)
			}
		})
	}
}

func TestBuildHomeEmptyMessages(t *testing.T) {
	inProject := func(conn lists.ConnectionKind, online bool) func(*State) {
		return func(st *State) {
			st.World.Connection = conn
			st.World.Machines = []*lists.Machine{{ID: "m1", Online: online, Meta: &v1.MachineMeta{Hostname: "MacBook"}}}
			st.World.Prefs = &v1.ProjectPrefs{Schema: 1, Settings: []*v1.ProjectSettings{{Path: "/work/foo", MachineId: "m1"}}}
			st.Scope = &lists.Scope{Key: "/work/foo", Name: "foo"}
		}
	}
	member := func(name string) func(*State) { return func(st *State) { st.World.ManagerName = name } }
	cases := []struct {
		name       string
		set        func(*State)
		wantKind   corev1.HomeEmptyKind
		wantCanAdd bool
		// In a wide window the message is beside the list, so the list says only what is so unless there is something to press.
		// It says nothing where the state of the connection does already.
		wantMsgKey, wantSidebarKey string
	}{
		{"manager", func(st *State) { st.World.IsManager = true }, corev1.HomeEmptyKind_HOME_EMPTY_KIND_NO_MACHINES, true, "home.no_machines_setup", "home.no_sessions"},
		{"member_named", member("Pixel 9"), corev1.HomeEmptyKind_HOME_EMPTY_KIND_NO_MACHINES_MEMBER, false, "home.add_via_manager", "home.no_sessions"},
		{"member_unnamed", member(""), corev1.HomeEmptyKind_HOME_EMPTY_KIND_NO_MACHINES_MEMBER, false, "home.add_via_manager", "home.no_sessions"},
		{"no_network", func(st *State) {
			st.World.Connection = lists.ConnNoNetwork
			st.World.Machines = []*lists.Machine{{ID: "m1", Meta: &v1.MachineMeta{Hostname: "MacBook"}}}
		}, corev1.HomeEmptyKind_HOME_EMPTY_KIND_NO_NETWORK, false, "connection.network_required", ""},
		{"never_read_no_server", func(st *State) {
			st.World.Connection = lists.ConnOffline
			st.World.MachinesListed, st.World.SessionsListed, st.World.LiveLoaded = false, false, false
		}, corev1.HomeEmptyKind_HOME_EMPTY_KIND_LIST_FAILED, false, "", ""},
		{"project", inProject(lists.ConnConnected, true), corev1.HomeEmptyKind_HOME_EMPTY_KIND_SCOPED_PROJECT, false, "home.empty_project_start", "home.empty_project_start"},
		{"project_none_online", inProject(lists.ConnConnected, false), corev1.HomeEmptyKind_HOME_EMPTY_KIND_SCOPED_PROJECT, false, "home.no_online_computer", "home.project_no_sessions"},
		{"project_no_network", inProject(lists.ConnNoNetwork, false), corev1.HomeEmptyKind_HOME_EMPTY_KIND_SCOPED_PROJECT, false, "", ""},
		{"nothing_to_list", func(st *State) {
			inProject(lists.ConnConnected, true)(st)
			st.Scope = &lists.Scope{AllProjects: true}
			// The only project was taken off the list, and a schedule's own run is listed with its task.
			st.World.Prefs.Hidden = []*v1.ProjectPref{{Path: "/work/foo"}}
			st.World.Sessions = []*lists.Session{{ID: "s1", MachineID: "m1", Info: &v1.Session{Id: "s1", Cwd: "/work/foo", TaskOwned: true, ScheduledTaskId: "t1"}}}
		}, corev1.HomeEmptyKind_HOME_EMPTY_KIND_READY_TO_START, false, "home.start_first", "home.no_sessions"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.World.Connection = lists.ConnConnected
			st.World.MachinesListed = true
			st.World.SessionsListed = true
			st.World.LiveLoaded = true
			tc.set(st)
			vm := BuildHome(st, 0)
			empty := vm.GetEmpty()
			if empty.GetKind() != tc.wantKind || empty.GetCanAddDevice() != tc.wantCanAdd || empty.GetMessage().GetKey() != tc.wantMsgKey || empty.GetSidebarNote().GetKey() != tc.wantSidebarKey || empty.GetSaidAlready() != (tc.wantSidebarKey == "") {
				t.Fatalf("empty=%+v, want %+v", empty, tc)
			}
			if title := vm.GetHeadline().GetTitle().GetKey(); title == text.KeyHomeNothingWaiting {
				t.Fatalf("an empty home is titled %q, as if sessions were there", title)
			}
		})
	}
}

func TestBuildHomeLeaseBanner(t *testing.T) {
	const now, hour = int64(1_800_000_000_000), int64(60 * 60 * 1000)
	for _, tc := range []struct {
		name    string
		isMgr   bool
		leaseMs int64
		mgrName string
		wantKey string
	}{
		{"unknown", false, 0, "Example Phone", ""},
		{"plenty_left", false, now + 24*hour, "Example Phone", ""},
		{"under_a_day", false, now + 24*hour - 1, "Example Phone", text.KeyHomeLeaseEnding},
		{"unnamed_manager", false, now + hour, "", text.KeyHomeLeaseEnding},
		{"ended", false, now, "Example Phone", text.KeyHomeLeaseEnded},
		{"managing_client_renews_itself", true, now + hour, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.World.Connection = lists.ConnConnected
			st.World.IsManager, st.World.ManagerName = tc.isMgr, tc.mgrName
			st.LeaseEndMs, st.Cal.NowMs = tc.leaseMs, now
			var got *corev1.BannerView
			for _, b := range BuildHome(st, 0).GetBanners() {
				if b.GetKind() == bannerLease {
					got = b
				}
			}
			if got.GetText().GetKey() != tc.wantKey {
				t.Fatalf("banner = %+v, want key %q", got, tc.wantKey)
			}
			if tc.wantKey != "" && (!got.GetWarnTone() || !got.GetShowInSidebar() || len(got.GetText().GetArgs()) == 0) {
				t.Fatalf("banner = %+v, want a named warning also shown in the sidebar", got)
			}
		})
	}
}

func TestBuildHomeTailAndFilterSummary(t *testing.T) {
	makeEnded := func(n int, moreOnServer bool, query string, endedLimit int) *corev1.HomeViewModel {
		st := NewState(nil)
		now := int64(1_700_000_000_000)
		st.Cal = lists.Calendar{NowMs: now, TodayStartMs: now - 3_600_000}
		st.World.Connection = lists.ConnConnected
		st.World.MachinesListed = true
		st.World.SessionsListed = true
		st.World.LiveLoaded = true
		st.World.HasMoreSessions = moreOnServer
		st.World.Machines = []*lists.Machine{{ID: "m1", Online: true, Meta: &v1.MachineMeta{Hostname: "Mac"}}}
		st.HomeFilterQuery = query
		for i := 0; i < n; i++ {
			id := "e" + string(rune('a'+i/26)) + string(rune('a'+i%26))
			st.World.Sessions = append(st.World.Sessions, &lists.Session{
				ID: id, MachineID: "m1", UpdatedMs: now - int64(i+1)*1000,
				Info: &v1.Session{Id: id, Cwd: "/work/p", Title: "match " + id, Status: v1.SessionStatus_SESSION_STATUS_EXITED},
			})
		}
		return BuildHome(st, endedLimit)
	}

	cases := []struct {
		name            string
		count           int
		moreOnServer    bool
		query           string
		limit           int
		wantKind        corev1.TailKind
		wantTextKey     string
		wantSummaryKey  string
		wantCanLoadMore bool
		wantAutoLoad    bool
	}{
		{
			name:            "local_over_30_ended_can_load_more",
			count:           40,
			limit:           30,
			wantKind:        corev1.TailKind_TAIL_KIND_MORE_ON_SERVER,
			wantTextKey:     text.KeyHomeTotalLoadEarlier,
			wantCanLoadMore: true,
			wantAutoLoad:    true,
		},
		{
			name:            "local_over_30_all_shown_cannot_load_more",
			count:           40,
			limit:           60,
			wantKind:        corev1.TailKind_TAIL_KIND_MORE_ENDED,
			wantTextKey:     text.KeyHomeTotal,
			wantCanLoadMore: false,
		},
		{
			name:            "filtering_over_30_ended_matches_can_load_more_without_duplicate_summary",
			count:           40,
			query:           "match",
			limit:           30,
			wantKind:        corev1.TailKind_TAIL_KIND_MORE_ENDED,
			wantTextKey:     text.KeyHomeMatches,
			wantSummaryKey:  "",
			wantCanLoadMore: true,
		},
		{
			name:            "filtering_done_few_matches_not_duplicated",
			count:           5,
			query:           "match",
			limit:           30,
			wantKind:        corev1.TailKind_TAIL_KIND_MORE_ENDED,
			wantTextKey:     text.KeyHomeMatches,
			wantSummaryKey:  "",
			wantCanLoadMore: false,
		},
		{
			name:            "filtering_no_matches_not_duplicated",
			count:           5,
			query:           "nope",
			limit:           30,
			wantKind:        corev1.TailKind_TAIL_KIND_MORE_ENDED,
			wantTextKey:     text.KeyHomeNoMatches,
			wantSummaryKey:  "",
			wantCanLoadMore: false,
		},
		{
			name:            "filtering_while_loading_more_from_server_shows_summary_and_loading_tail",
			count:           5,
			moreOnServer:    true,
			query:           "match",
			limit:           30,
			wantKind:        corev1.TailKind_TAIL_KIND_LOADING,
			wantTextKey:     text.KeyHomeLoadingEarlier,
			wantSummaryKey:  text.KeyHomeMatchesLoading,
			wantCanLoadMore: false,
		},
		{
			name:            "unfiltered_short_page_with_more_on_server_sets_auto_load",
			count:           35,
			moreOnServer:    true,
			limit:           60,
			wantKind:        corev1.TailKind_TAIL_KIND_MORE_ENDED,
			wantTextKey:     text.KeyHomeTotal,
			wantCanLoadMore: false,
			wantAutoLoad:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vm := makeEnded(tc.count, tc.moreOnServer, tc.query, tc.limit)
			tail := vm.GetEndedTail()
			if tail == nil {
				t.Fatalf("expected EndedTail, got nil")
			}
			gotAuto := tail.GetAutoLoadToken() != ""
			if tail.GetKind() != tc.wantKind || tail.GetText().GetKey() != tc.wantTextKey ||
				tail.GetSummaryText().GetKey() != tc.wantSummaryKey ||
				tail.GetCanLoadMore() != tc.wantCanLoadMore || gotAuto != tc.wantAutoLoad {
				t.Fatalf("tail=%+v, want kind=%v text=%q summary=%q canLoadMore=%v autoLoad=%v",
					tail, tc.wantKind, tc.wantTextKey, tc.wantSummaryKey, tc.wantCanLoadMore, tc.wantAutoLoad)
			}
		})
	}
}

func TestBuildHomeEndedAutoLoadTokenProgressionAndProjectTail(t *testing.T) {
	now := int64(1_700_000_000_000)
	makeState := func(endedCount int, totalEnded int32, cursor *lists.SessionPlace, loading bool) *State {
		st := NewState(nil)
		st.Cal = lists.Calendar{NowMs: now, TodayStartMs: now - 3_600_000}
		st.World.Connection = lists.ConnConnected
		st.World.MachinesListed = true
		st.World.SessionsListed = true
		st.World.LiveLoaded = true
		st.World.HasMoreSessions = cursor != nil
		st.World.SessionsNext = cursor
		st.World.LoadingMoreSessions = loading
		st.World.Machines = []*lists.Machine{{
			ID: "m1", Online: true,
			Meta: &v1.MachineMeta{
				Hostname: "Mac",
				Projects: []*v1.ProjectSummary{{Path: "/work/p", Ended: uint32(totalEnded)}},
			},
		}}
		for i := 0; i < endedCount; i++ {
			id := "e" + string(rune('a'+i/26)) + string(rune('a'+i%26))
			st.World.Sessions = append(st.World.Sessions, &lists.Session{
				ID: id, MachineID: "m1", UpdatedMs: now - int64(i+1)*1000,
				Info: &v1.Session{Id: id, Cwd: "/work/p", Title: "done " + id, Status: v1.SessionStatus_SESSION_STATUS_EXITED},
			})
		}
		return st
	}

	// Page 1: <30 ended on first page, more on server -> non-empty auto_load_token.
	st1 := makeState(10, 50, &lists.SessionPlace{EndedMs: now - 10_000, SessionID: "eaj"}, false)
	tok1 := BuildHome(st1, 30).GetEndedTail().GetAutoLoadToken()
	if tok1 == "" {
		t.Fatal("expected non-empty auto_load_token on short first page")
	}

	// In-flight: LoadingMoreSessions=true -> no new trigger.
	stFlight := makeState(10, 50, &lists.SessionPlace{EndedMs: now - 10_000, SessionID: "eaj"}, true)
	if tok := BuildHome(stFlight, 30).GetEndedTail().GetAutoLoadToken(); tok != "" {
		t.Fatalf("expected empty auto_load_token while in-flight, got %q", tok)
	}

	// Page 2 returned, still <30 ended -> must emit a fresh, distinct auto_load_token.
	st2 := makeState(18, 50, &lists.SessionPlace{EndedMs: now - 20_000, SessionID: "ear"}, false)
	tok2 := BuildHome(st2, 30).GetEndedTail().GetAutoLoadToken()
	if tok2 == "" || tok2 == tok1 {
		t.Fatalf("expected distinct non-empty auto_load_token after page 2, tok1=%q tok2=%q", tok1, tok2)
	}

	// Page 2b returned 0 new ended sessions for this scope, cursor advanced -> still distinct token.
	st2b := makeState(18, 50, &lists.SessionPlace{EndedMs: now - 30_000, SessionID: "eaz"}, false)
	tok2b := BuildHome(st2b, 30).GetEndedTail().GetAutoLoadToken()
	if tok2b == "" || tok2b == tok2 {
		t.Fatalf("expected distinct auto_load_token when cursor advances without adding scoped rows, tok2=%q tok2b=%q", tok2, tok2b)
	}

	// Kept from last time and not read since: a banner above the list says so and reads it again. A filter still tells
	// what it finds, and only the end of a long list, far from the banner, offers the reading once more.
	for _, tc := range []struct {
		held, shown     int
		query, wantText string
	}{
		{10, 30, "", ""},
		{10, 30, "done", text.KeyHomeMatches},
		{10, 30, "nope", text.KeyHomeNoMatches},
		{40, 60, "", text.KeyHomeEarlierFailedRetry},
	} {
		st := makeState(tc.held, 50, nil, false)
		st.World.SessionsListed, st.World.SessionListError = false, "timeout"
		st.SessionListError, st.HomeFilterQuery = world.Reason{Kind: world.ReasonConnectionTimedOut}, tc.query
		if tail := BuildHome(st, tc.shown).GetEndedTail(); tail.GetText().GetKey() != tc.wantText || tail.GetSummaryText() != nil || tail.GetAutoLoadToken() != "" {
			t.Errorf("%d held, %d shown, filter %q: tail = %+v, want %q alone", tc.held, tc.shown, tc.query, tail, tc.wantText)
		}
	}
}

func TestManageProjectsBlockedReasonBannersAndSearch(t *testing.T) {
	findBanner := func(vm *corev1.ManageProjectsView, kind string) *corev1.BannerView {
		for _, b := range vm.GetBanners() {
			if b.GetKind() == kind {
				return b
			}
		}
		return nil
	}

	blockedCases := []struct {
		name     string
		mutate   func(*State)
		wantEdit bool
		wantKey  string
		wantKind string
	}{
		{
			name:     "disconnected",
			mutate:   func(st *State) { st.World.Connection = lists.ConnOffline },
			wantEdit: false,
			wantKey:  text.KeyProjectsConnectToEdit,
			wantKind: "blocked",
		},
		{
			name: "only just connecting",
			mutate: func(st *State) {
				st.World.Connection = lists.ConnConnecting
				st.ReachabilityUnknown = true
			},
			wantEdit: false,
			wantKey:  text.KeyProjectsConnectToEdit,
		},
		{
			name: "clock_skewed_while_connected",
			mutate: func(st *State) {
				st.World.Connection = lists.ConnConnected
				st.World.AccountClockSkewed = true
			},
			wantEdit: false,
			wantKey:  text.KeyErrorsThisDeviceSClockIsBehindTheAccountStateRemote,
			wantKind: "clock_skew",
		},
		{
			name: "control_lost_while_connected",
			mutate: func(st *State) {
				st.World.Connection = lists.ConnConnected
				st.World.AccountControlLost = true
			},
			wantEdit: false,
			wantKey:  text.KeyErrorsRemoteControlExpiredSavingChangesSessionControlAndNew,
			wantKind: "blocked",
		},
		{
			name:     "connected_and_ready",
			mutate:   func(st *State) { st.World.Connection = lists.ConnConnected },
			wantEdit: true,
		},
	}

	for _, tc := range blockedCases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			tc.mutate(st)
			vm := BuildProject(st, "", "").GetManage()
			if vm.GetCanEdit() != tc.wantEdit || vm.GetBlockedReason().GetKey() != tc.wantKey {
				t.Fatalf("canEdit=%v blocked=%+v, want canEdit=%v key=%q", vm.GetCanEdit(), vm.GetBlockedReason(), tc.wantEdit, tc.wantKey)
			}
			if tc.wantKind != "" {
				b := findBanner(vm, tc.wantKind)
				if b == nil || b.GetText().GetKey() != tc.wantKey {
					t.Fatalf("expected %q banner with key %q, got %+v (all=%+v)", tc.wantKind, tc.wantKey, b, vm.GetBanners())
				}
				if tc.wantKind == "clock_skew" && (!b.GetWarnTone() || findBanner(vm, "blocked") != nil) {
					t.Fatalf("expected clock_skew warn banner without blocked duplicate, got %+v", vm.GetBanners())
				}
			} else if findBanner(vm, "blocked") != nil || findBanner(vm, "clock_skew") != nil {
				t.Fatalf("expected no blocked/clock_skew banner, got %+v", vm.GetBanners())
			}
		})
	}

	// Banners, CanSearch while searching small list, and per-row CanRetrySave.
	st := NewState(nil)
	st.World.Connection = lists.ConnConnected
	st.World.PrefsLoaded = true
	st.World.PrefsSyncing = true
	st.World.PrefsLoadFailed = true
	st.ProjectChangedElsewhere = true
	st.ProjectSearch = "app"
	st.PrefsGlobalError = world.Reason{Kind: world.ReasonConnectionTimedOut}
	st.PrefsSaveErrorByPath["/work/app"] = world.Reason{Kind: world.ReasonConnectionTimedOut}
	st.PrefsFailedOps = []lists.FullPrefsOp{{Kind: lists.PrefsOpPin, Path: "/work/app"}}
	st.World.Machines = []*lists.Machine{{ID: "m1", Online: true, Meta: &v1.MachineMeta{Hostname: "Mac"}}}
	st.World.Sessions = []*lists.Session{{
		ID: "s1", MachineID: "m1", UpdatedMs: 1_700_000_000_000,
		Info: &v1.Session{Id: "s1", Cwd: "/work/app", Status: v1.SessionStatus_SESSION_STATUS_EXITED},
	}}

	vm := BuildProject(st, "", "").GetManage()
	if !vm.GetListing().GetCanSearch() {
		t.Fatal("expected CanSearch=true while searching even when project count <= FilterOver")
	}
	if b := findBanner(vm, "save_error"); b == nil || !b.GetErrorTone() || b.GetAction() != corev1.BannerAction_BANNER_ACTION_RETRY_SAVE || b.GetActionLabel().GetKey() != text.KeyCommonRetry {
		t.Fatalf("SAVE_ERROR banner = %+v", b)
	}
	if b := findBanner(vm, "prefs_syncing"); b == nil || !b.GetSyncing() || b.GetAction() != corev1.BannerAction_BANNER_ACTION_UNSPECIFIED {
		t.Fatalf("PREFS_SYNCING banner = %+v", b)
	}
	if b := findBanner(vm, "prefs_load_failed"); b == nil || !b.GetErrorTone() || b.GetAction() != corev1.BannerAction_BANNER_ACTION_RETRY_LOAD || b.GetActionLabel().GetKey() != text.KeyCommonRetry {
		t.Fatalf("PREFS_LOAD_FAILED banner = %+v", b)
	}
	if b := findBanner(vm, "changed_elsewhere"); b == nil || !b.GetDismissible() || b.GetAction() != corev1.BannerAction_BANNER_ACTION_DISMISS || b.GetActionLabel().GetKey() != text.KeyCommonGotIt {
		t.Fatalf("expected dismissible CHANGED_ELSEWHERE banner, got %+v", b)
	}
	if len(vm.GetListing().GetOthers()) != 1 || !vm.GetListing().GetOthers()[0].GetCanRetrySave() {
		t.Fatalf("expected row CanRetrySave=true, got %+v", vm.GetListing().GetOthers())
	}
}

func TestBuildDirPickerStateAndConfirmLabel(t *testing.T) {
	cases := []struct {
		name           string
		dp             *DirPickerState
		wantBrowser    bool
		wantStatusKey  string
		wantConfirmKey string
		wantName       string
		wantCanConfirm bool
	}{
		{
			name:           "no_online_machine",
			dp:             &DirPickerState{Open: true},
			wantBrowser:    false,
			wantStatusKey:  text.KeyProjectsNoOnlineComputers,
			wantConfirmKey: text.KeyProjectsUseDirectory,
			wantCanConfirm: false,
		},
		{
			name:           "initial_loading_before_path",
			dp:             &DirPickerState{Open: true, MachineID: "m1", Loading: true},
			wantBrowser:    false,
			wantStatusKey:  text.KeyProjectsReadingDirectory,
			wantConfirmKey: text.KeyProjectsUseDirectory,
			wantCanConfirm: false,
		},
		{
			name:           "loading_subdir_shows_reading_not_no_subdirs",
			dp:             &DirPickerState{Open: true, MachineID: "m1", CurrentPath: "/Users/me/sub", ParentPath: "/Users/me", Loading: true},
			wantBrowser:    true,
			wantStatusKey:  text.KeyProjectsReadingDirectory,
			wantConfirmKey: text.KeyProjectsUseDirectory,
			wantCanConfirm: false,
		},
		{
			name:           "empty_subdir_loaded_shows_no_subdirs",
			dp:             &DirPickerState{Open: true, MachineID: "m1", CurrentPath: "/Users/me/empty", ParentPath: "/Users/me"},
			wantBrowser:    true,
			wantStatusKey:  text.KeyProjectsNoSubdirectories,
			wantConfirmKey: text.KeyProjectsUseDirectory,
			wantCanConfirm: true,
		},
		{
			name:           "error_keeps_browser_open_with_parent_for_escape",
			dp:             &DirPickerState{Open: true, MachineID: "m1", CurrentPath: "/Users/me/secret", ParentPath: "/Users/me", Error: "permission denied"},
			wantBrowser:    true,
			wantStatusKey:  "",
			wantConfirmKey: text.KeyProjectsUseDirectory,
			wantCanConfirm: false,
		},
		{
			name:           "name_that_fits_the_button_stays_whole",
			dp:             &DirPickerState{Open: true, MachineID: "m1", CurrentPath: "/Users/me/twenty-columns-of-it", Dirs: []*corev1.DirEntryView{{Name: "a"}}},
			wantBrowser:    true,
			wantConfirmKey: text.KeyProjectsUseDirectory,
			wantName:       "twenty-columns-of-it",
			wantCanConfirm: true,
		},
		{
			name:           "long_name_gives_way_in_the_middle",
			dp:             &DirPickerState{Open: true, MachineID: "m1", CurrentPath: "/Users/me/a-shop-with-a-rather-long-name", Dirs: []*corev1.DirEntryView{{Name: "a"}}},
			wantBrowser:    true,
			wantConfirmKey: text.KeyProjectsUseDirectory,
			wantName:       "a-shop-with…ong-name",
			wantCanConfirm: true,
		},
		{
			name:           "chinese_characters_take_two_columns",
			dp:             &DirPickerState{Open: true, MachineID: "m1", CurrentPath: "/Users/me/一二三四五六七八九十一二", Dirs: []*corev1.DirEntryView{{Name: "a"}}},
			wantBrowser:    true,
			wantConfirmKey: text.KeyProjectsUseDirectory,
			wantName:       "一二三四五…九十一二",
			wantCanConfirm: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.DirPickers["manage"] = tc.dp
			p := BuildProject(st, "", "manage").GetManage().GetDirPicker()
			if name := p.GetConfirmLabel().GetArgs()[0].GetStrValue(); tc.wantName != "" && name != tc.wantName {
				t.Fatalf("name on the button = %q, want %q", name, tc.wantName)
			}
			if p.GetShowBrowser() != tc.wantBrowser || p.GetStatusNote().GetKey() != tc.wantStatusKey ||
				p.GetConfirmLabel().GetKey() != tc.wantConfirmKey || p.GetCanConfirm() != tc.wantCanConfirm {
				t.Fatalf("picker=%+v, want browser=%v status=%q confirm=%q canConfirm=%v",
					p, tc.wantBrowser, tc.wantStatusKey, tc.wantConfirmKey, tc.wantCanConfirm)
			}
		})
	}
}

// The daemon says a CLI's content could not be read; Home warns once per
// reachable machine and enabled CLI. The shells key banners by kind.
func TestBuildHomeUnreadContentBanners(t *testing.T) {
	up := true
	down := false
	claude := &v1.AgentInfo{Agent: v1.Agent_AGENT_CLAUDE, UnreadContent: true}
	codex := &v1.AgentInfo{Agent: v1.Agent_AGENT_CODEX, UnreadContent: true}
	for _, c := range []struct {
		name     string
		machines []*lists.Machine
		want     []string
	}{
		{"reachable machine", []*lists.Machine{{ID: "m1", Reachable: &up, Meta: &v1.MachineMeta{Hostname: "dev-box", Agents: []*v1.AgentInfo{claude}}}}, []string{"unread_content:m1:claude"}},
		{"offline machine", []*lists.Machine{{ID: "m1", Reachable: &down, Meta: &v1.MachineMeta{Agents: []*v1.AgentInfo{claude}}}}, nil},
		{"disabled CLI", []*lists.Machine{{ID: "m1", Reachable: &up, Meta: &v1.MachineMeta{Agents: []*v1.AgentInfo{claude, codex}, DisabledAgents: []v1.Agent{v1.Agent_AGENT_CLAUDE}}}}, []string{"unread_content:m1:codex"}},
		{"nothing unread", []*lists.Machine{{ID: "m1", Reachable: &up, Meta: &v1.MachineMeta{Agents: []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CLAUDE}}}}}, nil},
		{"each machine and CLI once", []*lists.Machine{
			{ID: "m1", Reachable: &up, Meta: &v1.MachineMeta{Agents: []*v1.AgentInfo{claude, codex, claude}}},
			{ID: "m2", Reachable: &up, Meta: &v1.MachineMeta{Agents: []*v1.AgentInfo{claude}}},
		}, []string{"unread_content:m1:codex", "unread_content:m1:claude", "unread_content:m2:claude"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := NewState(nil)
			st.World.Connection = lists.ConnConnected
			st.World.Machines = c.machines
			var got []string
			for _, b := range BuildHome(st, 30).GetBanners() {
				if strings.HasPrefix(b.GetKind(), "unread_content") {
					got = append(got, b.GetKind())
					if !b.GetWarnTone() || b.GetErrorTone() || !b.GetShowInSidebar() || b.GetText().GetKey() != text.KeyHomeUnreadContentBanner {
						t.Fatalf("banner = %+v", b)
					}
				}
			}
			if !slices.Equal(got, c.want) {
				t.Fatalf("banners = %v, want %v", got, c.want)
			}
		})
	}
}

func TestSessionPreviewKindLocalizesListRowsAndPreservesLegacy(t *testing.T) {
	cases := []struct {
		name        string
		preview     string
		kind        v1.SessionPreviewKind
		wantKey     string
		wantTitle   string
		wantLiteral string
	}{
		{
			name:      "tool_running",
			preview:   "go test ./...",
			kind:      v1.SessionPreviewKind_SESSION_PREVIEW_KIND_TOOL_RUNNING,
			wantKey:   text.KeyListStateToolRunning,
			wantTitle: "go test ./...",
		},
		{
			name:      "tool_done",
			preview:   "go test ./...",
			kind:      v1.SessionPreviewKind_SESSION_PREVIEW_KIND_TOOL_DONE,
			wantKey:   text.KeyListStateToolDone,
			wantTitle: "go test ./...",
		},
		{
			name:        "agent_message",
			preview:     "All checks passed",
			kind:        v1.SessionPreviewKind_SESSION_PREVIEW_KIND_MESSAGE,
			wantLiteral: "All checks passed",
		},
		{
			name:        "legacy_daemon_unspecified",
			preview:     "正在执行 legacy cmd",
			kind:        v1.SessionPreviewKind_SESSION_PREVIEW_KIND_UNSPECIFIED,
			wantLiteral: "正在执行 legacy cmd",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
			st.World.Connection = lists.ConnConnected
			st.World.LiveLoaded = true
			st.World.MachinesListed = true
			st.World.SessionsListed = true
			st.World.Machines = []*lists.Machine{
				{ID: "m1", Online: true, Meta: &v1.MachineMeta{Hostname: "MacBook"}},
			}
			st.World.Sessions = []*lists.Session{
				{
					ID:          "s1",
					MachineID:   "m1",
					Preview:     tc.preview,
					PreviewKind: tc.kind,
					Info: &v1.Session{
						Id:          "s1",
						Cwd:         "/work/foo",
						Title:       "Refactor API",
						Status:      v1.SessionStatus_SESSION_STATUS_RUNNING,
						Preview:     tc.preview,
						PreviewKind: tc.kind,
					},
				},
			}

			vm := BuildHome(st, 0)
			if len(vm.Running) != 1 {
				t.Fatalf("expected 1 running row, got %d", len(vm.Running))
			}
			got := vm.Running[0].GetPreview()
			if tc.wantKey != "" {
				if got.GetKey() != tc.wantKey || len(got.GetArgs()) != 1 || got.GetArgs()[0].GetName() != "title" || got.GetArgs()[0].GetStrValue() != tc.wantTitle {
					t.Fatalf("expected key=%q title=%q, got %+v", tc.wantKey, tc.wantTitle, got)
				}
			} else if got.GetLiteral() != tc.wantLiteral {
				t.Fatalf("expected literal=%q, got %+v", tc.wantLiteral, got)
			}
		})
	}
}

func TestBuildHomeTilesOrderingShortStatusAndSidebarRows(t *testing.T) {
	ts := func(sec int64) *timestamppb.Timestamp { return &timestamppb.Timestamp{Seconds: sec} }
	st := NewState(nil)
	st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
	st.World.Connection = lists.ConnConnected
	st.World.LiveLoaded = true
	st.World.MachinesListed = true
	st.World.SessionsListed = true
	st.World.Machines = []*lists.Machine{
		{ID: "m1", Online: true, Meta: &v1.MachineMeta{Hostname: "MacBook"}},
		{ID: "m-off", Online: false, Meta: &v1.MachineMeta{Hostname: "VPS-dev"}},
	}
	scopeFoo := lists.Scope{Key: "/work/foo", Name: "foo", ShortPath: "~/work/foo"}
	st.RememberedScope = &scopeFoo
	st.Scope = &scopeFoo

	st.World.Sessions = []*lists.Session{
		// Non-waiting open sessions in /work/foo: sorted by CreatedAt newest-first (never folded even > 5).
		{
			ID: "s-idle-old", MachineID: "m1",
			Info: &v1.Session{Id: "s-idle-old", Cwd: "/work/foo", Title: "Old idle", Status: v1.SessionStatus_SESSION_STATUS_IDLE, Agent: v1.Agent_AGENT_ANTIGRAVITY, CreatedAt: ts(100), Preview: "done"},
		},
		{
			ID: "s-run-cmd", MachineID: "m1", Preview: "go test ./...", PreviewKind: v1.SessionPreviewKind_SESSION_PREVIEW_KIND_TOOL_RUNNING,
			Info: &v1.Session{Id: "s-run-cmd", Cwd: "/work/foo", Title: "Run tests", Status: v1.SessionStatus_SESSION_STATUS_RUNNING, Agent: v1.Agent_AGENT_CLAUDE, CreatedAt: ts(500), Preview: "go test ./...", PreviewKind: v1.SessionPreviewKind_SESSION_PREVIEW_KIND_TOOL_RUNNING},
		},
		{
			ID: "s-run-empty", MachineID: "m1",
			Info: &v1.Session{Id: "s-run-empty", Cwd: "/work/foo", Title: "Run empty", Status: v1.SessionStatus_SESSION_STATUS_RUNNING, Agent: v1.Agent_AGENT_CODEX, CreatedAt: ts(450)},
		},
		{
			ID: "s-starting", MachineID: "m1",
			Info: &v1.Session{Id: "s-starting", Cwd: "/work/foo", Title: "Booting", Status: v1.SessionStatus_SESSION_STATUS_STARTING, Agent: v1.Agent_AGENT_CODEX, CreatedAt: ts(400)},
		},
		{
			ID: "s-off", MachineID: "m-off",
			Info: &v1.Session{Id: "s-off", Cwd: "/work/foo", Title: "Offline box", Status: v1.SessionStatus_SESSION_STATUS_IDLE, Agent: v1.Agent_AGENT_CLAUDE, CreatedAt: ts(350)},
		},
		{
			ID: "s-idle-2", MachineID: "m1",
			Info: &v1.Session{Id: "s-idle-2", Cwd: "/work/foo", Title: "Idle two", Status: v1.SessionStatus_SESSION_STATUS_IDLE, Agent: v1.Agent_AGENT_CODEX, CreatedAt: ts(300)},
		},
		{
			ID: "s-idle-3", MachineID: "m1",
			Info: &v1.Session{Id: "s-idle-3", Cwd: "/work/foo", Title: "Idle three", Status: v1.SessionStatus_SESSION_STATUS_IDLE, Agent: v1.Agent_AGENT_CODEX, CreatedAt: ts(200)},
		},
		// Waiting sessions (including outside scope /work/bar): all 5 waiting variants, never folded.
		{
			ID: "w-popup", MachineID: "m1",
			Info:    &v1.Session{Id: "w-popup", Cwd: "/work/foo", Title: "Popup", Status: v1.SessionStatus_SESSION_STATUS_BLOCKED, Agent: v1.Agent_AGENT_CODEX, CreatedAt: ts(600), AttentionSince: ts(50)},
			Pending: lists.PendingAction{HasPopup: true},
		},
		{
			ID: "w-plan", MachineID: "m1",
			Info:    &v1.Session{Id: "w-plan", Cwd: "/work/foo", Title: "Plan", Status: v1.SessionStatus_SESSION_STATUS_IDLE, PlanOpen: true, Agent: v1.Agent_AGENT_ANTIGRAVITY, CreatedAt: ts(50), AttentionSince: ts(40)},
			Pending: lists.PendingAction{HasPlan: true},
		},
		{
			ID: "w-question", MachineID: "m1",
			Info:    &v1.Session{Id: "w-question", Cwd: "/work/foo", Title: "Question", Status: v1.SessionStatus_SESSION_STATUS_RUNNING, PendingQuestions: 1, Agent: v1.Agent_AGENT_CODEX, CreatedAt: ts(40), AttentionSince: ts(30)},
			Pending: lists.PendingAction{HasQuestion: true},
		},
		{
			ID: "w-perm", MachineID: "m1",
			Info:    &v1.Session{Id: "w-perm", Cwd: "/work/foo", Title: "Perm", Status: v1.SessionStatus_SESSION_STATUS_RUNNING, PendingApprovals: 1, Agent: v1.Agent_AGENT_CLAUDE, CreatedAt: ts(30), AttentionSince: ts(20)},
			Pending: lists.PendingAction{HasApproval: true, ApprovalID: "a2", ApprovalToolName: "Write"},
		},
		{
			ID: "w-cmd-out", MachineID: "m1",
			Info:    &v1.Session{Id: "w-cmd-out", Cwd: "/work/bar", Title: "Outside cmd", Status: v1.SessionStatus_SESSION_STATUS_RUNNING, PendingApprovals: 1, Agent: v1.Agent_AGENT_CLAUDE, CreatedAt: ts(20), AttentionSince: ts(10)},
			Pending: lists.PendingAction{HasApproval: true, ApprovalID: "a1", ApprovalCommand: "rm -rf gen"},
		},
	}

	vm := BuildHome(st, 0)
	// All 12 open tiles are emitted without folding (5 waiting + 7 open).
	wantOrder := []string{
		"w-cmd-out", "w-perm", "w-question", "w-plan", "w-popup",
		"s-run-cmd", "s-run-empty", "s-starting", "s-off", "s-idle-2", "s-idle-3", "s-idle-old",
	}
	var gotOrder []string
	for _, tl := range vm.GetTiles() {
		gotOrder = append(gotOrder, tl.GetSessionId())
	}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("tiles order = %v, want %v", gotOrder, wantOrder)
	}
	if vm.GetNewTaskPrimary() {
		t.Fatal("NewTaskPrimary must be false when open tiles exist")
	}
	if vm.GetSessionsTabDot() != corev1.TabDotKind_TAB_DOT_KIND_WAIT {
		t.Fatalf("expected SessionsTabDot=WAIT, got %v", vm.GetSessionsTabDot())
	}

	tilesByID := make(map[string]*corev1.HomeTileView, len(vm.GetTiles()))
	for _, tl := range vm.GetTiles() {
		tilesByID[tl.GetSessionId()] = tl
	}

	// Outside-scope waiting tile prefixes "bar · 请求执行".
	outTile := tilesByID["w-cmd-out"]
	if outTile.GetState() != corev1.HomeTileState_HOME_TILE_STATE_WAITING ||
		outTile.GetCli() != v1.Agent_AGENT_CLAUDE ||
		len(outTile.GetStatusText().GetJoin()) != 2 ||
		outTile.GetStatusText().GetJoin()[0].GetLiteral() != "bar" ||
		outTile.GetStatusText().GetJoin()[1].GetKey() != text.KeyListStateRequestCommandPlain ||
		outTile.GetA11YLabel().GetKey() != text.KeyHomeTileA11YWaiting {
		t.Fatalf("unexpected outside-scope waiting tile: %+v", outTile)
	}
	if tilesByID["w-perm"].GetStatusText().GetKey() != text.KeyListStateRequestPermissionPlain {
		t.Fatalf("perm tile status = %+v", tilesByID["w-perm"].GetStatusText())
	}
	if tilesByID["w-question"].GetStatusText().GetKey() != text.KeyListStateAskingShort {
		t.Fatalf("question tile status = %+v", tilesByID["w-question"].GetStatusText())
	}
	if tilesByID["w-plan"].GetStatusText().GetKey() != text.KeyListStatePlan || tilesByID["w-plan"].GetCli() != v1.Agent_AGENT_ANTIGRAVITY {
		t.Fatalf("plan tile = %+v", tilesByID["w-plan"])
	}
	if tilesByID["w-popup"].GetStatusText().GetKey() != text.KeyListStatePopupShort {
		t.Fatalf("popup tile status = %+v", tilesByID["w-popup"].GetStatusText())
	}

	// Running tile AND wide sidebar SessionRowView.SecondLine display pure command text without "正在执行 " prefix,
	// while SessionRowView.Preview preserves localized KeyListStateToolRunning.
	if tilesByID["s-run-cmd"].GetState() != corev1.HomeTileState_HOME_TILE_STATE_RUNNING ||
		tilesByID["s-run-cmd"].GetStatusText().GetLiteral() != "go test ./..." ||
		tilesByID["s-run-cmd"].GetA11YLabel().GetKey() != text.KeyHomeTileA11Y {
		t.Fatalf("running command tile = %+v", tilesByID["s-run-cmd"])
	}
	if tilesByID["s-run-empty"].GetStatusText().GetKey() != text.KeyListStateRunning {
		t.Fatalf("empty running tile = %+v", tilesByID["s-run-empty"])
	}
	if tilesByID["s-starting"].GetState() != corev1.HomeTileState_HOME_TILE_STATE_RUNNING ||
		tilesByID["s-starting"].GetStatusText().GetKey() != text.KeyListStateStartingShort {
		t.Fatalf("starting tile = %+v", tilesByID["s-starting"])
	}
	if tilesByID["s-off"].GetState() != corev1.HomeTileState_HOME_TILE_STATE_DISCONNECTED ||
		tilesByID["s-off"].GetStatusText().GetKey() != text.KeyListStateUnlinked {
		t.Fatalf("offline tile = %+v", tilesByID["s-off"])
	}
	if tilesByID["s-idle-old"].GetState() != corev1.HomeTileState_HOME_TILE_STATE_IDLE ||
		tilesByID["s-idle-old"].GetStatusText().GetKey() != text.KeyListStateIdle {
		t.Fatalf("idle tile = %+v", tilesByID["s-idle-old"])
	}

	// Wide sidebar checks: AttentionRowView carries Cli, running SecondLine has no "Running " prefix,
	// single-project scope omits redundant project name on idle/disconnected rows, and AllProjects appends " · foo".
	if vm.GetAttention()[0].GetCli() != v1.Agent_AGENT_CLAUDE || vm.GetAttention()[3].GetCli() != v1.Agent_AGENT_ANTIGRAVITY {
		t.Fatalf("attention row CLIs missing: %+v", vm.GetAttention())
	}
	if vm.GetRunning()[0].GetSecondLine().GetLiteral() != "go test ./..." ||
		vm.GetRunning()[0].GetPreview().GetKey() != text.KeyListStateToolRunning {
		t.Fatalf("running sidebar second_line=%+v preview=%+v", vm.GetRunning()[0].GetSecondLine(), vm.GetRunning()[0].GetPreview())
	}
	idleRow := vm.GetRunning()[len(vm.GetRunning())-1]
	if idleRow.GetSecondLine().GetKey() != text.KeyListStateIdle || len(idleRow.GetSecondLine().GetJoin()) != 0 {
		t.Fatalf("expected single-project idle sidebar second_line 'Idle', got %+v", idleRow.GetSecondLine())
	}
	allScope := lists.Scope{AllProjects: true}
	st.RememberedScope = &allScope
	st.Scope = &allScope
	vmAll := BuildHome(st, 0)
	idleAll := vmAll.GetRunning()[len(vmAll.GetRunning())-1]
	if len(idleAll.GetSecondLine().GetJoin()) != 2 ||
		idleAll.GetSecondLine().GetJoin()[0].GetKey() != text.KeyListStateIdle ||
		idleAll.GetSecondLine().GetJoin()[1].GetLiteral() != "foo" {
		t.Fatalf("expected multi-project idle sidebar second_line 'Idle · foo', got %+v", idleAll.GetSecondLine())
	}
	st.RememberedScope = &scopeFoo
	st.Scope = &scopeFoo

	// Changing s-run-cmd from RUNNING to IDLE updates tile state in-place without changing tile order.
	st.World.Sessions[1].Info.Status = v1.SessionStatus_SESSION_STATUS_IDLE
	vmAfter := BuildHome(st, 0)
	var afterOrder []string
	for _, tl := range vmAfter.GetTiles() {
		afterOrder = append(afterOrder, tl.GetSessionId())
	}
	if !slices.Equal(afterOrder, wantOrder) {
		t.Fatalf("in-place status change reordered tiles: %v vs %v", afterOrder, wantOrder)
	}
	if vmAfter.GetTiles()[5].GetState() != corev1.HomeTileState_HOME_TILE_STATE_IDLE {
		t.Fatalf("expected s-run-cmd tile to turn IDLE in place, got %+v", vmAfter.GetTiles()[5])
	}
}

func TestBuildHomeStatusSubtitlesAndTabDots(t *testing.T) {
	mkMachine := func(id string, online bool) *lists.Machine {
		return &lists.Machine{ID: id, Online: online, Meta: &v1.MachineMeta{Hostname: id, Capabilities: &v1.MachineCapabilities{ScheduledTasks: true}}}
	}
	unheard := func(id string) *lists.Machine {
		m, unlinked := mkMachine(id, false), true
		m.Unlinked = &unlinked
		return m
	}
	mkSess := func(id string, st v1.SessionStatus, approval bool) *lists.Session {
		s := &lists.Session{
			ID: id, MachineID: "m1",
			Info: &v1.Session{Id: id, Cwd: "/work/foo", Title: id, Status: st},
		}
		if approval {
			s.Info.PendingApprovals = 1
			s.Pending = lists.PendingAction{HasApproval: true, ApprovalID: "ap-" + id, ApprovalCommand: "ls"}
		}
		return s
	}

	cases := []struct {
		name           string
		conn           lists.ConnectionKind
		machines       []*lists.Machine
		sessions       []*lists.Session
		filterQuery    string
		wantSubKey     string
		wantNewPrimary bool
		wantDetails    bool
	}{
		{
			name:       "waiting_and_running",
			conn:       lists.ConnConnected,
			machines:   []*lists.Machine{mkMachine("m1", true)},
			sessions:   []*lists.Session{mkSess("s1", v1.SessionStatus_SESSION_STATUS_RUNNING, true), mkSess("s2", v1.SessionStatus_SESSION_STATUS_RUNNING, false), mkSess("s3", v1.SessionStatus_SESSION_STATUS_STARTING, false)},
			wantSubKey: text.KeyHomeStatusWaitingAndRunning,
		},
		{
			name:           "filter_zero_matches_keeps_new_task_secondary",
			conn:           lists.ConnConnected,
			machines:       []*lists.Machine{mkMachine("m1", true)},
			sessions:       []*lists.Session{mkSess("s1", v1.SessionStatus_SESSION_STATUS_IDLE, false)},
			filterQuery:    "no-such-session",
			wantSubKey:     text.KeyHomeStatusIdle,
			wantNewPrimary: false,
		},
		{
			name:       "waiting_only",
			conn:       lists.ConnConnected,
			machines:   []*lists.Machine{mkMachine("m1", true)},
			sessions:   []*lists.Session{mkSess("s1", v1.SessionStatus_SESSION_STATUS_RUNNING, true), mkSess("s2", v1.SessionStatus_SESSION_STATUS_IDLE, false)},
			wantSubKey: text.KeyHomeStatusWaiting,
		},
		{
			name:       "running_only",
			conn:       lists.ConnConnected,
			machines:   []*lists.Machine{mkMachine("m1", true)},
			sessions:   []*lists.Session{mkSess("s1", v1.SessionStatus_SESSION_STATUS_RUNNING, false), mkSess("s2", v1.SessionStatus_SESSION_STATUS_IDLE, false)},
			wantSubKey: text.KeyHomeStatusRunning,
		},
		{
			name:       "idle_only",
			conn:       lists.ConnConnected,
			machines:   []*lists.Machine{mkMachine("m1", true)},
			sessions:   []*lists.Session{mkSess("s1", v1.SessionStatus_SESSION_STATUS_IDLE, false)},
			wantSubKey: text.KeyHomeStatusIdle,
		},
		{
			name:           "no_open_sessions_computers_online",
			conn:           lists.ConnConnected,
			machines:       []*lists.Machine{mkMachine("m1", true), mkMachine("m2", true)},
			sessions:       []*lists.Session{mkSess("s-ended", v1.SessionStatus_SESSION_STATUS_EXITED, false)},
			wantSubKey:     text.KeyHomeStatusComputersOnline,
			wantNewPrimary: true,
		},
		{
			name:           "no_open_sessions_all_offline",
			conn:           lists.ConnConnected,
			machines:       []*lists.Machine{mkMachine("m1", false)},
			sessions:       nil,
			wantSubKey:     text.KeyHomeStatusNoComputersOnline,
			wantNewPrimary: false,
		},
		{
			name:       "connected_but_no_computer_heard_of_since_the_start",
			conn:       lists.ConnConnected,
			machines:   []*lists.Machine{unheard("m1"), unheard("m2")},
			sessions:   []*lists.Session{mkSess("s1", v1.SessionStatus_SESSION_STATUS_RUNNING, true)},
			wantSubKey: text.KeyHomeSessionsUnavailablePrevious,
		},
		{
			name:       "one_computer_heard_of",
			conn:       lists.ConnConnected,
			machines:   []*lists.Machine{unheard("m2"), mkMachine("m1", true)},
			sessions:   []*lists.Session{mkSess("s1", v1.SessionStatus_SESSION_STATUS_RUNNING, true)},
			wantSubKey: text.KeyHomeStatusWaiting,
		},
		{
			name:       "reconnecting_with_cached_content",
			conn:       lists.ConnReconnecting,
			machines:   []*lists.Machine{mkMachine("m1", true)},
			sessions:   []*lists.Session{mkSess("s1", v1.SessionStatus_SESSION_STATUS_IDLE, false)},
			wantSubKey: text.KeyConnectionReconnectingPrevious,
		},
		{
			name:        "server_offline_with_details",
			conn:        lists.ConnOffline,
			machines:    []*lists.Machine{mkMachine("m1", false)},
			sessions:    []*lists.Session{mkSess("s1", v1.SessionStatus_SESSION_STATUS_IDLE, false)},
			wantSubKey:  text.KeyConnectionNoServerPrevious,
			wantDetails: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(nil)
			st.Cal = lists.Calendar{NowMs: 1_700_000_000_000}
			st.World.Connection = tc.conn
			st.World.LiveLoaded = true
			st.World.MachinesListed = true
			st.World.SessionsListed = true
			st.World.Machines = tc.machines
			st.World.Sessions = tc.sessions
			st.HomeFilterQuery = tc.filterQuery

			vm := BuildHome(st, 0)
			if vm.GetSubtitle().GetKey() != tc.wantSubKey {
				t.Fatalf("subtitle key = %q, want %q (full=%+v)", vm.GetSubtitle().GetKey(), tc.wantSubKey, vm.GetSubtitle())
			}
			if vm.GetNewTaskPrimary() != tc.wantNewPrimary {
				t.Fatalf("NewTaskPrimary = %v, want %v", vm.GetNewTaskPrimary(), tc.wantNewPrimary)
			}
			if vm.GetSubtitleDetailsAction() != tc.wantDetails {
				t.Fatalf("SubtitleDetailsAction = %v, want %v", vm.GetSubtitleDetailsAction(), tc.wantDetails)
			}
		})
	}

	// Verify SchedulesTabDot transitions: NONE -> LINK (unread result) -> WAIT (stopped task).
	const daily = `"revision":1,"source":"local","created_at":"2026-10-01T00:00:00Z","updated_at":"2026-10-01T00:00:00Z"`
	const spec = `"message":"M","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/w/app","agent":"claude"}`
	stLink := scheduleListState(t, `{"id":"new",`+daily+`,"status":"scheduled","next_run_at":"2026-10-15T08:00:00Z","spec":{"title":"N",`+spec+`},"runs":[{"id":"n1","scheduled_at":"2026-10-14T08:00:00Z","started_at":"2026-10-14T08:00:00Z","status":"completed","notified":true,"ended_at":"2026-10-14T08:05:00Z","final_summary":"ok"}]}`)
	stLink.World.Connection = lists.ConnConnected
	stLink.World.LiveLoaded = true
	if got := BuildHome(stLink, 0).GetSchedulesTabDot(); got != corev1.TabDotKind_TAB_DOT_KIND_LINK {
		t.Fatalf("expected Home SchedulesTabDot=LINK, got %v", got)
	}

	stWait := scheduleListState(t, `{"id":"stopped",`+daily+`,"status":"paused","reason":"execution_failed","spec":{"title":"X",`+spec+`},"runs":[{"id":"x1","scheduled_at":"2026-10-13T08:00:00Z","started_at":"2026-10-13T08:00:00Z","status":"failed","ended_at":"2026-10-13T08:05:00Z"}]}`)
	stWait.World.Connection = lists.ConnConnected
	stWait.World.LiveLoaded = true
	if got := BuildHome(stWait, 0).GetSchedulesTabDot(); got != corev1.TabDotKind_TAB_DOT_KIND_WAIT {
		t.Fatalf("expected Home SchedulesTabDot=WAIT, got %v", got)
	}
}

func TestBuildHomeEndedRowsShowTimeOnlyWithoutProjectMachineOrDayPrefix(t *testing.T) {
	today := time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC).UnixMilli() // Wednesday
	yesterday := today - 86_400_000
	weekStart := today - 6*86_400_000
	st := NewState(nil)
	st.World.Connection = lists.ConnConnected
	st.World.LiveLoaded = true
	st.World.MachinesListed = true
	st.World.SessionsListed = true
	st.Cal = lists.Calendar{
		NowMs:            today + 15*3600_000,
		TodayStartMs:     today,
		YesterdayStartMs: yesterday,
		WeekStartMs:      weekStart,
		NowYear:          2026,
	}
	reach := true
	st.World.Machines = []*lists.Machine{
		{ID: "m1", Online: true, Reachable: &reach, Meta: &v1.MachineMeta{Hostname: "MacBook"}},
		{ID: "m2", Online: true, Reachable: &reach, Meta: &v1.MachineMeta{Hostname: "Studio"}},
	}
	mkEnded := func(id, mid, cwd string, endedMs int64) *lists.Session {
		return &lists.Session{
			ID:        id,
			MachineID: mid,
			Info: &v1.Session{
				Id:      id,
				Title:   id,
				Cwd:     cwd,
				Status:  v1.SessionStatus_SESSION_STATUS_EXITED,
				EndedAt: timestamppb.New(time.UnixMilli(endedMs)),
			},
		}
	}
	st.World.Sessions = []*lists.Session{
		mkEnded("e-today", "m1", "/work/foo", today+9*3600_000+15*60_000),
		mkEnded("e-yest", "m2", "/work/bar", yesterday+22*3600_000+30*60_000),
		mkEnded("e-mon", "m1", "/work/foo", today-2*86_400_000+18*3600_000),
		mkEnded("e-sun", "m2", "/work/foo", today-3*86_400_000+20*3600_000),
		mkEnded("e-sep", "m2", "/work/bar", time.Date(2026, 9, 18, 10, 0, 0, 0, time.UTC).UnixMilli()),
		mkEnded("e-2025", "m1", "/work/foo", time.Date(2025, 12, 12, 10, 0, 0, 0, time.UTC).UnixMilli()),
	}
	for id, createdMs := range map[string]int64{"r-today": today + 9*3600_000, "r-yest": yesterday + 22*3600_000} {
		st.World.Sessions = append(st.World.Sessions, &lists.Session{ID: id, MachineID: "m1", Info: &v1.Session{
			Id: id, Title: id, Cwd: "/work/foo", Status: v1.SessionStatus_SESSION_STATUS_IDLE, CreatedAt: timestamppb.New(time.UnixMilli(createdMs)),
		}})
	}

	vm := BuildHome(st, 0)
	// Running rows have no day above them: only today's show a bare clock.
	running := map[string]*corev1.Text{}
	for _, r := range vm.Running {
		running[r.GetSessionId()] = r.GetTime()
	}
	if got := running["r-today"].GetTimestamp().GetStyle(); got != corev1.TimestampStyle_TIMESTAMP_STYLE_TIME {
		t.Fatalf("a session running since this morning shows %+v, want a clock", running["r-today"])
	}
	if got := running["r-yest"].GetKey(); got != text.KeyTimeYesterday {
		t.Fatalf("a session running since yesterday shows %+v, want %q", running["r-yest"], text.KeyTimeYesterday)
	}
	if len(vm.EndedGroups) != 6 {
		t.Fatalf("EndedGroups len = %d, want 6 (Monday and Sunday split into distinct day groups): %+v", len(vm.EndedGroups), vm.EndedGroups)
	}
	if vm.EndedGroups[2].GetGroupKey() == vm.EndedGroups[3].GetGroupKey() {
		t.Fatalf("distinct weekdays collided on group_key %q", vm.EndedGroups[2].GetGroupKey())
	}
	wantStyles := []corev1.TimestampStyle{
		corev1.TimestampStyle_TIMESTAMP_STYLE_TIME,
		corev1.TimestampStyle_TIMESTAMP_STYLE_TIME,
		corev1.TimestampStyle_TIMESTAMP_STYLE_TIME,
		corev1.TimestampStyle_TIMESTAMP_STYLE_TIME,
		corev1.TimestampStyle_TIMESTAMP_STYLE_MONTH_DAY,
		corev1.TimestampStyle_TIMESTAMP_STYLE_DATE,
	}
	for i, grp := range vm.EndedGroups {
		if len(grp.Items) != 1 {
			t.Fatalf("group[%d] items = %d, want 1", i, len(grp.Items))
		}
		right := grp.Items[0].GetRight()
		if len(right.GetJoin()) != 0 || right.GetKey() != "" || right.GetTimestamp() == nil {
			t.Fatalf("group[%d] Right must be a bare timestamp without project/machine/day prefix, got %+v", i, right)
		}
		if got := right.GetTimestamp().GetStyle(); got != wantStyles[i] {
			t.Fatalf("group[%d] style = %v, want %v", i, got, wantStyles[i])
		}
	}

}

func TestBuildHomeTileAndSidebarMenuItemsAndDisconnectedWaiting(t *testing.T) {
	ts := func(sec int64) *timestamppb.Timestamp {
		return timestamppb.New(time.Unix(sec, 0))
	}
	st := NewState(nil)
	st.World.Connection = lists.ConnConnected
	st.World.LiveLoaded = true
	st.World.MachinesListed = true
	st.World.SessionsListed = true
	st.World.Machines = []*lists.Machine{
		{ID: "m-on", Online: true, Meta: &v1.MachineMeta{Hostname: "MacBook"}},
		{ID: "m-off", Online: false, Meta: &v1.MachineMeta{Hostname: "Studio"}},
	}
	st.World.Sessions = []*lists.Session{
		{
			ID: "s-run", MachineID: "m-on",
			Info: &v1.Session{Id: "s-run", Cwd: "/work/foo", Title: "Running", Status: v1.SessionStatus_SESSION_STATUS_RUNNING, Agent: v1.Agent_AGENT_CLAUDE, CreatedAt: ts(400)},
		},
		{
			ID: "s-unloaded", MachineID: "m-on",
			Info: &v1.Session{Id: "s-unloaded", Cwd: "/work/foo", Title: "Unloaded projection", Status: v1.SessionStatus_SESSION_STATUS_RUNNING, Agent: v1.Agent_AGENT_CLAUDE, CreatedAt: ts(350)},
		},
		{
			ID: "s-wait", MachineID: "m-on",
			Info:    &v1.Session{Id: "s-wait", Cwd: "/work/foo", Title: "Waiting", Status: v1.SessionStatus_SESSION_STATUS_RUNNING, PendingApprovals: 1, Agent: v1.Agent_AGENT_CLAUDE, CreatedAt: ts(300), AttentionSince: ts(30)},
			Pending: lists.PendingAction{HasApproval: true, ApprovalID: "a1", ApprovalCommand: "git push"},
		},
		{
			ID: "s-wait-off", MachineID: "m-off",
			Info:    &v1.Session{Id: "s-wait-off", Cwd: "/work/foo", Title: "Waiting offline", Status: v1.SessionStatus_SESSION_STATUS_RUNNING, PendingApprovals: 1, Agent: v1.Agent_AGENT_CLAUDE, CreatedAt: ts(250), AttentionSince: ts(20)},
			Pending: lists.PendingAction{HasApproval: true, ApprovalID: "a2", ApprovalCommand: "ls"},
		},
		{
			ID: "s-idle", MachineID: "m-on",
			Info: &v1.Session{Id: "s-idle", Cwd: "/work/foo", Title: "Idle", Status: v1.SessionStatus_SESSION_STATUS_IDLE, Agent: v1.Agent_AGENT_CODEX, CreatedAt: ts(200)},
		},
		{
			ID: "s-off", MachineID: "m-off",
			Info: &v1.Session{Id: "s-off", Cwd: "/work/foo", Title: "Offline", Status: v1.SessionStatus_SESSION_STATUS_IDLE, Agent: v1.Agent_AGENT_CLAUDE, CreatedAt: ts(100)},
		},
	}
	st.SessionMenuInputsFn = func(sid string) world.SessionMenuInputs {
		return world.SessionMenuInputs{
			Found:       true,
			Conn:        st.World.Connection,
			RunningTurn: sid == "s-run" || sid == "s-wait",
		}
	}

	vm := BuildHome(st, 0)

	// Two sessions wait for the user. The one on a computer that is away cannot be answered: it leads the other open
	// sessions, and neither the group of those that wait nor its title counts it.
	if got := vm.GetAttention(); len(got) != 1 || got[0].GetSessionId() != "s-wait" {
		t.Fatalf("attention = %+v, want only s-wait", got)
	}
	if got := vm.GetRunning()[0]; got.GetSessionId() != "s-wait-off" || got.GetStatus() != corev1.SessionDisplayStatus_SESSION_DISPLAY_STATUS_OFFLINE || got.GetSecondLine().GetKey() != text.KeyListStateUnlinked {
		t.Fatalf("first open session = %+v, want s-wait-off, not connected", got)
	}
	if got := vm.GetWaitingSectionTitle().GetArgs(); len(got) != 1 || got[0].GetIntValue() != 1 {
		t.Fatalf("WaitingSectionTitle should count 1, got %+v", vm.GetWaitingSectionTitle())
	}

	summarizeMenu := func(items []*corev1.SessionMenuItemView) []string {
		out := make([]string, 0, len(items))
		for _, it := range items {
			wantDanger := it.GetKind() == corev1.SessionMenuItemKind_SESSION_MENU_ITEM_KIND_END_SESSION
			if it.GetDanger() != wantDanger {
				t.Fatalf("menu item %v danger=%v, want %v", it.GetKind(), it.GetDanger(), wantDanger)
			}
			state := "off"
			if it.GetEnabled() {
				state = "on"
			}
			out = append(out, it.GetKind().String()+":"+state)
		}
		return out
	}

	tileByID := make(map[string]*corev1.HomeTileView)
	for _, tl := range vm.GetTiles() {
		tileByID[tl.GetSessionId()] = tl
	}
	rowMenuByID := make(map[string][]*corev1.SessionMenuItemView)
	for _, r := range vm.GetAttention() {
		rowMenuByID[r.GetSessionId()] = r.GetMenuItems()
	}
	for _, r := range vm.GetRunning() {
		rowMenuByID[r.GetSessionId()] = r.GetMenuItems()
	}

	cases := []struct {
		id   string
		want []string
	}{
		{
			id: "s-run",
			want: []string{
				"SESSION_MENU_ITEM_KIND_GO_TERMINAL:on",
				"SESSION_MENU_ITEM_KIND_RENAME:on",
				"SESSION_MENU_ITEM_KIND_FORK:off",
				"SESSION_MENU_ITEM_KIND_INTERRUPT:on",
				"SESSION_MENU_ITEM_KIND_END_SESSION:on",
			},
		},
		{
			id: "s-unloaded",
			want: []string{
				"SESSION_MENU_ITEM_KIND_GO_TERMINAL:on",
				"SESSION_MENU_ITEM_KIND_RENAME:on",
				"SESSION_MENU_ITEM_KIND_FORK:on",
				"SESSION_MENU_ITEM_KIND_INTERRUPT:off",
				"SESSION_MENU_ITEM_KIND_END_SESSION:on",
			},
		},
		{
			id: "s-wait",
			want: []string{
				"SESSION_MENU_ITEM_KIND_GO_TERMINAL:on",
				"SESSION_MENU_ITEM_KIND_RENAME:on",
				"SESSION_MENU_ITEM_KIND_FORK:off",
				"SESSION_MENU_ITEM_KIND_INTERRUPT:on",
				"SESSION_MENU_ITEM_KIND_END_SESSION:on",
			},
		},
		{
			id: "s-idle",
			want: []string{
				"SESSION_MENU_ITEM_KIND_GO_TERMINAL:on",
				"SESSION_MENU_ITEM_KIND_RENAME:on",
				"SESSION_MENU_ITEM_KIND_FORK:on",
				"SESSION_MENU_ITEM_KIND_END_SESSION:on",
			},
		},
		{
			id:   "s-off",
			want: []string{},
		},
		{
			id:   "s-wait-off",
			want: []string{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			gotTile := summarizeMenu(tileByID[tc.id].GetMenuItems())
			if !slices.Equal(gotTile, tc.want) {
				t.Fatalf("tile[%s] menu = %v, want %v", tc.id, gotTile, tc.want)
			}
			gotRow := summarizeMenu(rowMenuByID[tc.id])
			if !slices.Equal(gotRow, tc.want) {
				t.Fatalf("sidebar row[%s] menu = %v, want %v", tc.id, gotRow, tc.want)
			}
		})
	}

	// Relay unlinked (ConnOffline) also suppresses Go to terminal so disconnected tiles carry empty menus.
	st.World.Connection = lists.ConnOffline
	unlinkedVM := BuildHome(st, 0)
	for _, tl := range unlinkedVM.GetTiles() {
		if len(tl.GetMenuItems()) != 0 {
			t.Fatalf("unlinked tile[%s] menu = %v, want empty", tl.GetSessionId(), summarizeMenu(tl.GetMenuItems()))
		}
	}
}
