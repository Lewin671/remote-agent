package app

import (
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

func TestNewSessionProjectAddAndLatePrefsReloadModels(t *testing.T) {
	c := New()
	defer c.Close()

	seedOneMachine(t, c)

	// Adding a project via directory picker for New Task must resolve a concrete non-unspecified agent.
	c.Dispatch(&corev1.Event{
		NowMs: 1050,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectOpenDirPicker{
			ProjectOpenDirPicker: &corev1.DirPickerOpenAction{PickerKey: "new-task", MachineId: "m-1", Path: "/Users/alice", ForNewTask: true},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1060,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectAdd{
			ProjectAdd: &corev1.ProjectAddAction{Path: "/Users/alice", PickerKey: "new-task"},
		}}},
	})
	vm, err := c.View(&corev1.Screen{
		Screen: &corev1.Screen_NewSession{NewSession: &corev1.NewSessionScreenRequest{ProjectKey: "/Users/alice"}},
	})
	if err != nil {
		t.Fatalf("view after projectAdd: %v", err)
	}
	ns := vm.GetNewSession()
	if ns.GetConfig().GetAgent() != v1.Agent_AGENT_CODEX {
		t.Fatalf("expected AGENT_CODEX after ProjectAdd, got %v", ns.GetConfig().GetAgent())
	}
	if len(ns.GetAvailableAgents()) != 3 {
		t.Fatalf("expected 3 available agents, got %d", len(ns.GetAvailableAgents()))
	}

	// Late AccountPrefsFetched for a clean opened project must apply saved agent + model and fetch its models.
	c.Dispatch(&corev1.Event{
		NowMs: 1070,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{
			NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: "/Users/alice"},
		}}},
	})
	effs := c.Dispatch(&corev1.Event{
		NowMs: 1080,
		Domain: testrelay.DemoPrefsEvent(2, &v1.ProjectPrefs{
			Schema: 1,
			Settings: []*v1.ProjectSettings{
				{
					Path:      "/Users/alice",
					MachineId: "m-1",
					Agent:     v1.Agent_AGENT_CLAUDE,
					Agents: []*v1.AgentSettings{
						{Agent: v1.Agent_AGENT_CLAUDE, Model: "claude-sonnet-5-5"},
					},
				},
			},
		}),
	})
	var fetchedClaudeModels bool
	for _, eff := range effs.GetEffects() {
		dc := eff.GetTransport().GetDispatchCommand()
		if dc == nil {
			continue
		}
		var cmd v1.Command
		if err := proto.Unmarshal(dc.CommandBytes, &cmd); err != nil {
			t.Fatalf("unmarshal command: %v", err)
		}
		if lm := cmd.GetListModels(); lm != nil && lm.Agent == v1.Agent_AGENT_CLAUDE {
			fetchedClaudeModels = true
		}
	}
	if !fetchedClaudeModels {
		t.Fatalf("expected ListModels(AGENT_CLAUDE) dispatch after late AccountPrefsFetched")
	}

	// PlanStartSettings must normalize AGENT_UNSPECIFIED to DefaultAgent.
	op := lists.PlanStartSettings(
		lists.StartConfig{MachineID: "m-1", Cwd: "/Users/alice", Agent: v1.Agent_AGENT_UNSPECIFIED, Model: "gpt-6-luna"},
		nil,
		nil,
	)
	if op == nil || op.SetSettings == nil || *op.SetSettings.Agent != v1.Agent_AGENT_CODEX {
		t.Fatalf("expected PlanStartSettings to normalize agent to CODEX, got %+v", op)
	}
	if len(op.SetSettings.Sets) != 1 || op.SetSettings.Sets[0].Agent != v1.Agent_AGENT_CODEX {
		t.Fatalf("expected PlanStartSettings Agents entry to use CODEX, got %+v", op.SetSettings.Sets)
	}
}

func seedOneMachine(t *testing.T, c *Core) uint64 {
	t.Helper()
	// Seed entropy, demo security, lifecycle, stream, and one multi-agent machine.
	c.Dispatch(&corev1.Event{
		NowMs: 1000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{
				RandomIds:  []string{"id-1", "id-2", "id-3", "id-4", "id-5", "id-6", "id-7", "id-8", "id-9", "id-10"},
				UnitFloats: []float64{0.5, 0.5, 0.5, 0.5},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "dev-1",
					AuthorityDeviceId: "dev-1",
					LeaseEndMs:        99999999,
					TrustedMachineIds: []string{"m-1"},
				},
				Machines: []*corev1.DemoMachine{
					testrelay.DemoMachine("m-1", true, 0, &v1.MachineMeta{
						Hostname:        "Workstation",
						ProtocolVersion: 19,
						Agents: []*v1.AgentInfo{
							{Agent: v1.Agent_AGENT_CODEX, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK},
							{Agent: v1.Agent_AGENT_CLAUDE, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK},
							{Agent: v1.Agent_AGENT_ANTIGRAVITY, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK},
						},
					}),
				},
			},
		}}},
	})
	startBatch := c.Dispatch(&corev1.Event{
		NowMs: 1000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	legID := testrelay.FindOpenStreamLeg(startBatch.Effects)
	c.Dispatch(&corev1.Event{
		NowMs: 1030,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: 1030},
		}}},
	})
	return 0
}

func TestStandaloneNewTaskTakesCLIAndModelPicks(t *testing.T) {
	c := New()
	defer c.Close()
	seedOneMachine(t, c)
	// A saved project lists it; nothing has opened a new task on it by key.
	c.Dispatch(&corev1.Event{NowMs: 1050, Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{SeedDemoWorld: &corev1.SeedDemoWorldEvent{
		RawPrefs:      testrelay.MustRaw(&v1.ProjectPrefs{Schema: 1, Settings: []*v1.ProjectSettings{{Path: "/Users/alice", MachineId: "m-1", Agent: v1.Agent_AGENT_CODEX}}}),
		PrefsRevision: 1,
	}}}}})
	c.Dispatch(&corev1.Event{NowMs: 1060, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{NewSessionOpen: &corev1.NewSessionOpenAction{}}}}})
	view := func() *corev1.NewSessionViewModel {
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_NewSession{NewSession: &corev1.NewSessionScreenRequest{}}})
		if err != nil {
			t.Fatal(err)
		}
		return vm.GetNewSession()
	}
	if got := view().GetProjectKey(); got != "/Users/alice" {
		t.Fatalf("standalone new task shows project %q", got)
	}
	c.Dispatch(&corev1.Event{NowMs: 1070, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSelectAgent{NewSessionSelectAgent: &corev1.NewSessionSelectAgentAction{Agent: v1.Agent_AGENT_CLAUDE}}}}})
	if got := view().GetConfig().GetAgent(); got != v1.Agent_AGENT_CLAUDE {
		t.Fatalf("CLI pick did not show: %v", got)
	}
	c.Dispatch(&corev1.Event{NowMs: 1080, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSelectModel{NewSessionSelectModel: &corev1.NewSessionSelectModelAction{Model: proto.String("claude-sonnet-5-5")}}}}})
	if got := view().GetConfig().GetModel(); got != "claude-sonnet-5-5" {
		t.Fatalf("model pick did not show: %q", got)
	}
}

func TestDirPickerStartsWhenAComputerComesOnline(t *testing.T) {
	c := New()
	defer c.Close()
	c.Dispatch(&corev1.Event{
		NowMs: 900,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectOpenDirPicker{
			ProjectOpenDirPicker: &corev1.DirPickerOpenAction{PickerKey: "new-task", ForNewTask: true},
		}}},
	})
	picker := func() *corev1.DirPickerView {
		vm, err := c.View(&corev1.Screen{
			Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{PickerKey: "new-task"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return vm.GetProject().GetManage().GetDirPicker()
	}
	if got := picker(); got.GetMachineId() != "" || got.GetStatusNote().GetKey() != text.KeyProjectsNoOnlineComputers {
		t.Fatalf("before a computer is online: %+v", got)
	}
	seedOneMachine(t, c)
	if got := picker(); got.GetMachineId() != "m-1" || got.GetStatusNote().GetKey() != text.KeyProjectsReadingDirectory {
		t.Fatalf("after one came online: %+v", got)
	}
}

func TestDirPickerKeyedIsolation(t *testing.T) {
	c := New()
	defer c.Close()
	seedOneMachine(t, c)

	c.Dispatch(&corev1.Event{
		NowMs: 1100,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectOpenDirPicker{
			ProjectOpenDirPicker: &corev1.DirPickerOpenAction{
				PickerKey:  "manage",
				MachineId:  "m-1",
				Path:       "/Users/alice/manage",
				ForNewTask: false,
			},
		}}},
	})
	schedBatch := c.Dispatch(&corev1.Event{
		NowMs: 1110,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectOpenDirPicker{
			ProjectOpenDirPicker: &corev1.DirPickerOpenAction{
				PickerKey:  "schedule",
				MachineId:  "m-1",
				Path:       "/Users/alice/schedule",
				ForNewTask: true,
			},
		}}},
	})
	var schedDC *corev1.DispatchCommandEffect
	for _, eff := range schedBatch.Effects {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil {
			schedDC = dc
		}
	}
	if schedDC == nil {
		t.Fatalf("expected DispatchCommand for schedule ListDirectories")
	}

	viewPicker := func(key string) *corev1.DirPickerView {
		vm, err := c.View(&corev1.Screen{
			Screen: &corev1.Screen_Project{
				Project: &corev1.ProjectScreenRequest{PickerKey: key},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return vm.GetProject().GetManage().GetDirPicker()
	}

	pManage := viewPicker("manage")
	pSched := viewPicker("schedule")
	pDefault := viewPicker("")
	if !pManage.GetOpen() || pManage.GetCurrentPath() != "/Users/alice/manage" || pManage.GetForNewTask() || pManage.GetPickerKey() != "manage" {
		t.Fatalf("unexpected manage picker: %+v", pManage)
	}
	if !pSched.GetOpen() || pSched.GetCurrentPath() != "/Users/alice/schedule" || !pSched.GetForNewTask() || pSched.GetPickerKey() != "schedule" {
		t.Fatalf("unexpected schedule picker: %+v", pSched)
	}
	if pDefault.GetOpen() {
		t.Fatalf("default picker slot must remain closed while keyed pickers are open")
	}

	// Closing "schedule" must not close or clear "manage".
	c.Dispatch(&corev1.Event{
		NowMs: 1120,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectCloseDirPicker{
			ProjectCloseDirPicker: &corev1.DirPickerCloseAction{PickerKey: "schedule"},
		}}},
	})
	if viewPicker("schedule").GetOpen() {
		t.Fatalf("expected schedule picker closed")
	}
	if got := viewPicker("manage"); !got.GetOpen() || got.GetCurrentPath() != "/Users/alice/manage" {
		t.Fatalf("closing schedule picker affected manage picker: %+v", got)
	}

	// A late ListDirectories response for the closed "schedule" picker must be dropped without recreating it.
	c.Dispatch(&corev1.Event{
		NowMs: 1130,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:         schedDC.RequestId,
				AttemptId:         schedDC.AttemptId,
				Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
				AttemptBound:      true,
				Signed:            true,
				HashesMatch:       true,
				OuterMatchesInner: true,
				OuterOutcome:      "executed",
				OuterReason:       "ok",
				RawResult: testrelay.MustRaw(&v1.CommandResult{
					Outcome:         "executed",
					Reason:          "ok",
					ResultAvailable: true,
					Kind: &v1.CommandResult_ListDirectories{
						ListDirectories: &v1.ListDirectoriesResponse{
							Path:   "/Users/alice/schedule",
							Parent: "/Users/alice",
							Dirs:   []string{"late-dir"},
						},
					},
				}),
			},
		}}},
	})
	if _, stillPending := c.m.pendingCmdMeta[schedDC.RequestId]; stillPending {
		t.Fatalf("expected late ListDirectories command outcome to settle and consume pendingCmdMeta")
	}
	if c.m.state.DirPickers["schedule"] != nil {
		t.Fatalf("late ListDirectories response recreated closed picker: %+v", c.m.state.DirPickers["schedule"])
	}
	if p := viewPicker("schedule"); p.GetOpen() || len(p.GetDirs()) != 0 {
		t.Fatalf("closed schedule picker should stay empty after late ListDirectories, got %+v", p)
	}

	// Empty picker_key actions must be ignored and never allocate an implicit "" slot.
	emptyOpen := c.Dispatch(&corev1.Event{
		NowMs: 1140,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectOpenDirPicker{
			ProjectOpenDirPicker: &corev1.DirPickerOpenAction{MachineId: "m-1", Path: "/Users/alice/bad", ForNewTask: true},
		}}},
	})
	for _, eff := range emptyOpen.GetEffects() {
		if eff.GetTransport().GetDispatchCommand() != nil {
			t.Fatalf("empty picker_key open must not dispatch ListDirectories: %+v", eff)
		}
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1145,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectDirNavigate{
			ProjectDirNavigate: &corev1.DirNavigateAction{MachineId: "m-1", Path: "/Users/alice/bad2"},
		}}},
	})
	if c.m.state.DirPickers[""] != nil {
		t.Fatalf("empty picker_key allocated an implicit default slot: %+v", c.m.state.DirPickers[""])
	}
	if p := viewPicker(""); p.GetOpen() || p.GetCurrentPath() != "" {
		t.Fatalf("empty picker_key view must stay closed/empty, got %+v", p)
	}
}

func TestDirPickerErrorPreservesParentPathForEscape(t *testing.T) {
	c := New()
	defer c.Close()
	seedOneMachine(t, c)

	firstDC := func(b *corev1.EffectBatch) *corev1.DispatchCommandEffect {
		for _, eff := range b.GetEffects() {
			if dc := eff.GetTransport().GetDispatchCommand(); dc != nil {
				return dc
			}
		}
		return nil
	}

	bOpen := c.Dispatch(&corev1.Event{
		NowMs: 1100,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectOpenDirPicker{
			ProjectOpenDirPicker: &corev1.DirPickerOpenAction{PickerKey: "manage", MachineId: "m-1", Path: "/Users/alice"},
		}}},
	})
	openDC := firstDC(bOpen)
	if openDC == nil {
		t.Fatal("expected ListDirectories dispatch")
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1110,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:         openDC.RequestId,
				AttemptId:         openDC.AttemptId,
				Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
				AttemptBound:      true,
				Signed:            true,
				HashesMatch:       true,
				OuterMatchesInner: true,
				OuterOutcome:      "executed",
				OuterReason:       "ok",
				RawResult: testrelay.MustRaw(&v1.CommandResult{
					Outcome:         "executed",
					Reason:          "ok",
					ResultAvailable: true,
					Kind: &v1.CommandResult_ListDirectories{
						ListDirectories: &v1.ListDirectoriesResponse{
							Path:   "/Users/alice",
							Parent: "/Users",
							Dirs:   []string{"secret", "open"},
						},
					},
				}),
			},
		}}},
	})

	// Navigate into /Users/alice/secret and fail with permission denied.
	bNav := c.Dispatch(&corev1.Event{
		NowMs: 1120,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectDirNavigate{
			ProjectDirNavigate: &corev1.DirNavigateAction{PickerKey: "manage", MachineId: "m-1", Path: "/Users/alice/secret"},
		}}},
	})
	navDC := firstDC(bNav)
	if navDC == nil {
		t.Fatal("expected ListDirectories dispatch for subdir")
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1130,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:         navDC.RequestId,
				AttemptId:         navDC.AttemptId,
				Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
				AttemptBound:      true,
				Signed:            true,
				HashesMatch:       true,
				OuterMatchesInner: true,
				OuterOutcome:      "rejected",
				OuterReason:       "permission denied",
				RawResult: testrelay.MustRaw(&v1.CommandResult{
					Outcome: "rejected",
					Reason:  "permission denied",
				}),
			},
		}}},
	})

	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{PickerKey: "manage"}}})
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	p := vm.GetProject().GetManage().GetDirPicker()
	if !p.GetShowBrowser() || p.GetError() == nil {
		t.Fatalf("expected ShowBrowser=true with Error set, got %+v", p)
	}
	if p.GetParentPath() != "/Users/alice" {
		t.Fatalf("ParentPath = %q, want /Users/alice so user can navigate up", p.GetParentPath())
	}
	if len(p.GetDirs()) != 0 {
		t.Fatalf("expected stale parent dirs cleared on error, got %+v", p.GetDirs())
	}
}

func TestProjectRetrySaveRetriesExactFailedOperation(t *testing.T) {
	c := New()
	defer c.Close()
	c.Dispatch(&corev1.Event{
		NowMs: 1000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: []*corev1.DemoMachine{
					testrelay.DemoMachine("m-1", true, 0, &v1.MachineMeta{Hostname: "Mac"}),
				},
				Sessions: []*corev1.DemoSession{
					testrelay.DemoSession("s-1", "m-1", 1, 0, 1000, &v1.Session{Id: "s-1", Cwd: "/work/alpha", Status: v1.SessionStatus_SESSION_STATUS_EXITED}, nil),
					testrelay.DemoSession("s-2", "m-1", 1, 0, 900, &v1.Session{Id: "s-2", Cwd: "/work/beta", Status: v1.SessionStatus_SESSION_STATUS_EXITED}, nil),
				},
				Security: &corev1.DemoSecurity{
					IsMember: true, SelfDeviceId: "dev-1", AuthorityDeviceId: "dev-1",
					LeaseEndMs: 99_999_999, TrustedMachineIds: []string{"m-1"},
				},
				PrefsError: "server busy",
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1005,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})

	// Fail a PIN on unpinned /work/alpha, then recover and retry via ProjectRetrySave.
	c.Dispatch(&corev1.Event{
		NowMs: 1010,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectTogglePin{
			ProjectTogglePin: &corev1.ProjectKeyAction{ProjectKey: "/work/alpha"},
		}}},
	})
	vmFail, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{}}})
	var alphaRow *corev1.ProjectRowView
	for _, r := range vmFail.GetProject().GetManage().GetListing().GetOthers() {
		if r.GetKey() == "/work/alpha" {
			alphaRow = r
		}
	}
	if alphaRow == nil || !alphaRow.GetCanRetrySave() {
		t.Fatalf("expected alphaRow CanRetrySave=true, got %+v", alphaRow)
	}

	c.Dispatch(&corev1.Event{
		NowMs: 1015,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{ClearPrefsError: true},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1020,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeRetryLoad{
			HomeRetryLoad: &corev1.HomeRetryLoadAction{RetrySave: true, ProjectKey: "/work/alpha"},
		}}},
	})
	vmAfterPin, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{}}})
	if len(vmAfterPin.GetProject().GetManage().GetListing().GetPinned()) != 1 || vmAfterPin.GetProject().GetManage().GetListing().GetPinned()[0].GetKey() != "/work/alpha" {
		t.Fatalf("retrying failed pin must pin /work/alpha (not hide it), got %+v", vmAfterPin.GetProject().GetManage().GetListing())
	}

	// Fail a HIDE on /work/beta, then recover and retry via ProjectRetrySave("").
	c.Dispatch(&corev1.Event{
		NowMs: 1025,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{PrefsError: "server busy"},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1030,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectToggleHide{
			ProjectToggleHide: &corev1.ProjectKeyAction{ProjectKey: "/work/beta"},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1035,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{ClearPrefsError: true},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1040,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeRetryLoad{
			HomeRetryLoad: &corev1.HomeRetryLoadAction{RetrySave: true},
		}}},
	})
	vmAfterHide, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{}}})
	if len(vmAfterHide.GetProject().GetManage().GetListing().GetOthers()) != 0 || len(vmAfterHide.GetProject().GetManage().GetListing().GetPinned()) != 1 {
		t.Fatalf("retrying failed hide must hide /work/beta (not pin it), got %+v", vmAfterHide.GetProject().GetManage().GetListing())
	}
}

func TestHomeLoadMoreEndedShortPageAndInFlightGuard(t *testing.T) {
	nowMs := int64(1_790_000_000_000)
	c := New()
	defer c.Close()
	g := newRenderCompletenessGuard(c)
	fx := testrelay.New(t, nowMs)
	fx.Bootstrap(func(ev *corev1.Event) []*corev1.Effect { return g.Dispatch(t, "short:bootstrap", ev).GetEffects() }, nowMs)
	c.m.sync.SecurityEngine().SetAuthToken("tok-short", nowMs+7*86_400_000)
	bStart := g.Dispatch(t, "short:start", &corev1.Event{
		NowMs: nowMs + 10, MonoMs: 1_010,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	leg := testrelay.FindOpenStreamLeg(bStart.Effects)
	bReady := g.Dispatch(t, "short:ready", &corev1.Event{
		NowMs: nowMs + 20, MonoMs: 1_020,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: leg, ServerTimeMs: nowMs + 20},
		}}},
	})
	ops := testrelay.MustFindRefreshOps(t, bReady.Effects)
	// First page has only 2 ended sessions out of 50 reported on the machine summary.
	deliverAppRefreshGuarded(t, g, nowMs+30, ops,
		[]*v1.Machine{fx.MachineWire(fx.M1, true, 0, &v1.MachineMeta{
			Hostname: "Mac1", ProtocolVersion: 19,
			Projects: []*v1.ProjectSummary{{Path: "/repo", Ended: 50}},
		})},
		[]*v1.RemoteSession{
			fx.SessionWire("e1", fx.M1, 1, 0, 0, &v1.Session{Id: "e1", Cwd: "/repo", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_EXITED}, nil),
			fx.SessionWire("e2", fx.M1, 1, 0, 0, &v1.Session{Id: "e2", Cwd: "/repo", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_EXITED}, nil),
		},
		nil,
		&v1.SessionCursor{EndedMs: nowMs - 10_000, SessionId: "e2"},
	)

	viewHome := func() *corev1.HomeViewModel {
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
		if err != nil {
			t.Fatal(err)
		}
		return vm.GetHome()
	}
	h1 := viewHome()
	tok1 := h1.GetEndedTail().GetAutoLoadToken()
	if tok1 == "" || h1.GetEndedLimit() != 30 {
		t.Fatalf("page1 expected non-empty AutoLoadToken and endedLimit=30, got tok=%q limit=%d", tok1, h1.GetEndedLimit())
	}

	// Trigger page 2: starts RPC, keeps endedLimit=30, clears AutoLoadToken while in-flight.
	bMore1 := g.Dispatch(t, "short:more1", &corev1.Event{
		NowMs: nowMs + 40, MonoMs: 1_040,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeLoadMoreEnded{
			HomeLoadMoreEnded: &corev1.HomeLoadMoreEndedAction{},
		}}},
	})
	var rpcOp1 uint64
	for _, eff := range bMore1.GetEffects() {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS {
			rpcOp1 = rpc.OpId
		}
	}
	if rpcOp1 == 0 {
		t.Fatal("expected LIST_REMOTE_SESSIONS RPC on first HomeLoadMoreEnded")
	}
	hFlight := viewHome()
	if hFlight.GetEndedTail().GetAutoLoadToken() != "" || hFlight.GetEndedLimit() != 30 {
		t.Fatalf("in-flight expected empty AutoLoadToken and endedLimit=30, got tok=%q limit=%d", hFlight.GetEndedTail().GetAutoLoadToken(), hFlight.GetEndedLimit())
	}

	// Duplicate HomeLoadMoreEnded while in-flight must neither emit another RPC nor inflate endedLimit.
	bDup := g.Dispatch(t, "short:dup", &corev1.Event{
		NowMs: nowMs + 45, MonoMs: 1_045,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeLoadMoreEnded{
			HomeLoadMoreEnded: &corev1.HomeLoadMoreEndedAction{},
		}}},
	})
	for _, eff := range bDup.GetEffects() {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS {
			t.Fatalf("unexpected duplicate RPC while in-flight: %+v", rpc)
		}
	}
	if got := viewHome().GetEndedLimit(); got != 30 {
		t.Fatalf("duplicate HomeLoadMoreEnded while in-flight inflated endedLimit to %d", got)
	}

	// Page 2 arrives with 2 more ended sessions (still < 30) and a new cursor -> emits distinct AutoLoadToken.
	g.Dispatch(t, "short:page2", &corev1.Event{
		NowMs: nowMs + 50, MonoMs: 1_050,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: rpcOp1,
				ResponseBytes: testrelay.MarshalListSessionsResp([]*v1.RemoteSession{
					fx.SessionWire("e3", fx.M1, 1, 0, 0, &v1.Session{Id: "e3", Cwd: "/repo", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_EXITED}, nil),
					fx.SessionWire("e4", fx.M1, 1, 0, 0, &v1.Session{Id: "e4", Cwd: "/repo", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_EXITED}, nil),
				}, &v1.SessionCursor{EndedMs: nowMs - 20_000, SessionId: "e4"}),
			},
		}}},
	})
	h2 := viewHome()
	tok2 := h2.GetEndedTail().GetAutoLoadToken()
	if tok2 == "" || tok2 == tok1 {
		t.Fatalf("after short page 2 expected fresh distinct AutoLoadToken, tok1=%q tok2=%q", tok1, tok2)
	}
}

func TestManageProjectsDismissChangedElsewhere(t *testing.T) {
	c := New()
	defer c.Close()
	c.m.state.ProjectChangedElsewhere = true
	vmBefore, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{}}})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, b := range vmBefore.GetProject().GetManage().GetBanners() {
		if b.GetDismissible() && b.GetAction() == corev1.BannerAction_BANNER_ACTION_DISMISS {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected dismissible changed_elsewhere banner before dismiss, got %+v", vmBefore.GetProject().GetManage().GetBanners())
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1050,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeRetryLoad{
			HomeRetryLoad: &corev1.HomeRetryLoadAction{DismissChangedElsewhere: true},
		}}},
	})
	vmAfter, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range vmAfter.GetProject().GetManage().GetBanners() {
		if b.GetDismissible() {
			t.Fatalf("expected changed_elsewhere banner dismissed, still got %+v", b)
		}
	}
}

func TestManageProjectsTopBannerRetryReplaysAllFailedOps(t *testing.T) {
	c := New()
	defer c.Close()
	c.Dispatch(&corev1.Event{
		NowMs: 1000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: []*corev1.DemoMachine{{MachineId: "m-1", Online: true, RawMeta: testrelay.MustRaw(&v1.MachineMeta{Hostname: "Mac1", Home: "/Users/alice"})}},
				Sessions: []*corev1.DemoSession{
					testrelay.DemoSession("s-1", "m-1", 1, 0, 1000, &v1.Session{Id: "s-1", Cwd: "/work/alpha", Status: v1.SessionStatus_SESSION_STATUS_EXITED}, nil),
					testrelay.DemoSession("s-2", "m-1", 1, 0, 900, &v1.Session{Id: "s-2", Cwd: "/work/beta", Status: v1.SessionStatus_SESSION_STATUS_EXITED}, nil),
					testrelay.DemoSession("s-3", "m-1", 1, 0, 800, &v1.Session{Id: "s-3", Cwd: "/work/gamma", Status: v1.SessionStatus_SESSION_STATUS_EXITED}, nil),
				},
				Security: &corev1.DemoSecurity{
					IsMember: true, SelfDeviceId: "dev-1", AuthorityDeviceId: "dev-1",
					LeaseEndMs: 99_999_999, TrustedMachineIds: []string{"m-1"},
				},
				PrefsError: "server busy",
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1005,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})

	// Fail Pin(/work/alpha) and Hide(/work/beta).
	c.Dispatch(&corev1.Event{
		NowMs: 1010,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectTogglePin{
			ProjectTogglePin: &corev1.ProjectKeyAction{ProjectKey: "/work/alpha"},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1015,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectToggleHide{
			ProjectToggleHide: &corev1.ProjectKeyAction{ProjectKey: "/work/beta"},
		}}},
	})

	// Recover and retry ONLY /work/alpha: /work/beta is still failed so top save_error banner must remain!
	c.Dispatch(&corev1.Event{
		NowMs: 1020,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{ClearPrefsError: true},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1025,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeRetryLoad{
			HomeRetryLoad: &corev1.HomeRetryLoadAction{RetrySave: true, ProjectKey: "/work/alpha"},
		}}},
	})
	vmPartial, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{}}})
	hasSaveBanner := false
	for _, b := range vmPartial.GetProject().GetManage().GetBanners() {
		if b.GetAction() == corev1.BannerAction_BANNER_ACTION_RETRY_SAVE {
			hasSaveBanner = true
		}
	}
	if !hasSaveBanner {
		t.Fatalf("expected top save_error banner to remain while /work/beta is still failed, got banners=%+v", vmPartial.GetProject().GetManage().GetBanners())
	}

	// Now fail /work/gamma too so two ops (/work/beta hide + /work/gamma pin) are failed, then click top banner Retry (project_key="").
	c.Dispatch(&corev1.Event{
		NowMs: 1030,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{PrefsError: "server busy"},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1035,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectTogglePin{
			ProjectTogglePin: &corev1.ProjectKeyAction{ProjectKey: "/work/gamma"},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1040,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{ClearPrefsError: true},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1045,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeRetryLoad{
			HomeRetryLoad: &corev1.HomeRetryLoadAction{RetrySave: true},
		}}},
	})
	vmAll, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{}}})
	listing := vmAll.GetProject().GetManage().GetListing()
	if len(listing.GetPinned()) != 2 || len(listing.GetOthers()) != 0 {
		t.Fatalf("top banner retry must replay ALL failed ops (hide beta + pin gamma), got pinned=%d others=%d", len(listing.GetPinned()), len(listing.GetOthers()))
	}
	for _, b := range vmAll.GetProject().GetManage().GetBanners() {
		if b.GetAction() == corev1.BannerAction_BANNER_ACTION_RETRY_SAVE {
			t.Fatalf("expected save_error banner cleared after all retries succeeded, got %+v", b)
		}
	}
}

func TestFailedProjectPrefsReconciledOnRemoteUpdate(t *testing.T) {
	nowMs := int64(1_790_000_000_000)
	c := New()
	defer c.Close()
	fx := testrelay.New(t, nowMs)
	fx.Bootstrap(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, nowMs)
	c.m.sync.SecurityEngine().SetAuthToken("tok-rec", nowMs+7*86_400_000)
	bStart := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 10, MonoMs: 1_010,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	leg := testrelay.FindOpenStreamLeg(bStart.Effects)
	bReady := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 20, MonoMs: 1_020,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: leg, ServerTimeMs: nowMs + 20},
		}}},
	})
	g := newRenderCompletenessGuard(c)
	ops := testrelay.MustFindRefreshOps(t, bReady.Effects)
	deliverAppRefreshGuarded(t, g, nowMs+30, ops,
		[]*v1.Machine{fx.MachineWire(fx.M1, true, 0, &v1.MachineMeta{Hostname: "Mac1", ProtocolVersion: 19})},
		[]*v1.RemoteSession{
			fx.SessionWire("s1", fx.M1, 1, 0, 0, &v1.Session{Id: "s1", Cwd: "/work/alpha", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_EXITED}, nil),
			fx.SessionWire("s2", fx.M1, 1, 0, 0, &v1.Session{Id: "s2", Cwd: "/work/beta", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_EXITED}, nil),
			fx.SessionWire("s3", fx.M1, 1, 0, 0, &v1.Session{Id: "s3", Cwd: "/work/gamma", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_EXITED}, nil),
		},
		nil,
		nil,
	)
	if ops.Prefs != 0 {
		b := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 32, MonoMs: 1_032,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{
					OpId:          ops.Prefs,
					ResponseBytes: testrelay.MarshalGetPrefsResp(fx.PrefsWire(1, &v1.ProjectPrefs{Schema: 1})),
				},
			}}},
		})
		fx.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, nowMs+32, b.GetEffects())
	}

	failOp := func(ts int64, ev *corev1.NavigationEvent) {
		b := c.Dispatch(&corev1.Event{NowMs: ts, MonoMs: ts - nowMs + 1000, Domain: &corev1.Event_Navigation{Navigation: ev}})
		var opID uint64
		for _, eff := range b.GetEffects() {
			if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS {
				opID = rpc.OpId
			}
		}
		if opID == 0 {
			t.Fatalf("expected GET_ACCOUNT_PREFS RPC for %+v", ev)
		}
		c.Dispatch(&corev1.Event{
			NowMs: ts + 5, MonoMs: ts - nowMs + 1005,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: opID, TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_TIMEOUT, DiagnosticMessage: "network timeout"},
			}}},
		})
	}

	// Fail Pin(/work/alpha), Hide(/work/beta), and Pin(/work/gamma).
	failOp(nowMs+40, &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectTogglePin{ProjectTogglePin: &corev1.ProjectKeyAction{ProjectKey: "/work/alpha"}}})
	failOp(nowMs+50, &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectToggleHide{ProjectToggleHide: &corev1.ProjectKeyAction{ProjectKey: "/work/beta"}}})
	failOp(nowMs+60, &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectTogglePin{ProjectTogglePin: &corev1.ProjectKeyAction{ProjectKey: "/work/gamma"}}})

	// Another device pushes rev 2: pins /work/alpha (same as failed Pin) and pins /work/beta (opposite to failed Hide); /work/gamma untouched.
	pushWire := fx.PrefsWire(2, &v1.ProjectPrefs{
		Schema: 1,
		Pinned: []*v1.ProjectPref{{Path: "/work/alpha", SinceMs: nowMs + 70}, {Path: "/work/beta", SinceMs: nowMs + 70}},
	})
	bPush := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 70, MonoMs: 1_070,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
			StreamRawFrame: &corev1.StreamRawFrameEvent{
				LegId: leg,
				RawServerFrame: testrelay.MarshalStd(&v1.ServerFrame{
					Kind: &v1.ServerFrame_AccountPrefsUpdated{AccountPrefsUpdated: &v1.AccountPrefsUpdated{Object: pushWire}},
				}),
			},
		}}},
	})
	fx.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, nowMs+70, bPush.GetEffects())

	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Project{Project: &corev1.ProjectScreenRequest{}}})
	if err != nil {
		t.Fatal(err)
	}
	manage := vm.GetProject().GetManage()
	findRow := func(key string) *corev1.ProjectRowView {
		for _, r := range append(append([]*corev1.ProjectRowView{}, manage.GetListing().GetPinned()...), manage.GetListing().GetOthers()...) {
			if r.GetKey() == key {
				return r
			}
		}
		return nil
	}

	// /work/alpha: remote state matches failed Pin -> error auto-cleared.
	if alpha := findRow("/work/alpha"); alpha == nil || !alpha.GetPinned() || alpha.GetSaveError() != nil || alpha.GetCanRetrySave() {
		t.Fatalf("/work/alpha should be pinned with saveError auto-cleared, got %+v", alpha)
	}
	// /work/beta: remote state is opposite (pinned vs failed Hide) -> error retained with changed_elsewhere text and still retryable.
	beta := findRow("/work/beta")
	if beta == nil || !beta.GetPinned() || beta.GetSaveError() == nil || !beta.GetCanRetrySave() {
		t.Fatalf("/work/beta should keep retryable saveError on opposite remote state, got %+v", beta)
	}
	var betaReasonKey string
	for _, a := range beta.GetSaveError().GetArgs() {
		if a.GetName() == "reason" {
			betaReasonKey = a.GetTextValue().GetKey()
		}
	}
	if betaReasonKey != text.KeyProjectsChangedElsewhere {
		t.Fatalf("/work/beta saveError reason key = %q, want %q", betaReasonKey, text.KeyProjectsChangedElsewhere)
	}
	// /work/gamma: untouched remotely -> keeps original error, NOT replaced with changed_elsewhere.
	gamma := findRow("/work/gamma")
	if gamma == nil || gamma.GetSaveError() == nil || !gamma.GetCanRetrySave() {
		t.Fatalf("/work/gamma should retain original saveError, got %+v", gamma)
	}
	for _, a := range gamma.GetSaveError().GetArgs() {
		if a.GetName() == "reason" && a.GetTextValue().GetKey() == text.KeyProjectsChangedElsewhere {
			t.Fatalf("/work/gamma was untouched remotely and must not be marked changed_elsewhere: %+v", gamma.GetSaveError())
		}
	}
	// Top banner should include dismissible changed_elsewhere banner.
	hasChangedBanner := false
	for _, b := range manage.GetBanners() {
		if b.GetDismissible() && b.GetAction() == corev1.BannerAction_BANNER_ACTION_DISMISS {
			hasChangedBanner = true
		}
	}
	if !hasChangedBanner {
		t.Fatalf("expected changed_elsewhere banner on opposite remote update, got %+v", manage.GetBanners())
	}
}

func TestNewSessionCreateSessionDiskFullLifecycle(t *testing.T) {
	c := New()
	defer c.Close()
	seedOneMachine(t, c)

	const projKey = "/Users/alice"
	c.Dispatch(&corev1.Event{
		NowMs: 1050,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				RawPrefs: testrelay.MustRaw(&v1.ProjectPrefs{
					Schema:   1,
					Settings: []*v1.ProjectSettings{{Path: projKey, MachineId: "m-1", Agent: v1.Agent_AGENT_CODEX}},
				}),
				PrefsRevision: 1,
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs:  1060,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: projKey}}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1070,
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{
			Scope: &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION, Id: projKey},
			Text:  "hello",
		}}}},
	})

	viewNS := func() *corev1.NewSessionViewModel {
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_NewSession{NewSession: &corev1.NewSessionScreenRequest{ProjectKey: projKey}}})
		if err != nil {
			t.Fatal(err)
		}
		return vm.GetNewSession()
	}

	submitAndFindCmd := func(nowMs int64) *corev1.DispatchCommandEffect {
		batch := c.Dispatch(&corev1.Event{
			NowMs:  nowMs,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSubmit{NewSessionSubmit: &corev1.NewSessionSubmitAction{ProjectKey: projKey}}}},
		})
		for _, eff := range batch.GetEffects() {
			if dc := eff.GetTransport().GetDispatchCommand(); dc != nil {
				return dc
			}
		}
		t.Fatalf("expected DispatchCommandEffect on NewSessionSubmit")
		return nil
	}

	settleErr := func(nowMs int64, dc *corev1.DispatchCommandEffect, code, msg string) {
		c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
				CommandOutcome: &corev1.CommandOutcomeEvent{
					RequestId:         dc.RequestId,
					AttemptId:         dc.AttemptId,
					Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
					AttemptBound:      true,
					Signed:            true,
					HashesMatch:       true,
					OuterMatchesInner: true,
					OuterOutcome:      "executed",
					OuterReason:       code,
					RawResult: testrelay.MustRaw(&v1.CommandResult{
						Outcome:         "executed",
						Reason:          code,
						ResultAvailable: true,
						ErrorCode:       code,
						ErrorMessage:    msg,
					}),
				},
			}}},
		})
	}

	// 1. Failing createSession with errorCode=="disk_full" sets DiskFull and emits NOTICE_KIND_DISK_FULL.
	dc1 := submitAndFindCmd(1080)
	settleErr(1090, dc1, "disk_full", "no space left on device")

	ns := viewNS()
	// A failed start is retryable once space is freed: it raises a retry notice
	// but does not block starting (only critical disk pressure does).
	if !ns.GetDiskFull() || !ns.GetCanStart() {
		t.Fatalf("expected DiskFull=true and CanStart=true after disk_full failure, got diskFull=%v canStart=%v", ns.GetDiskFull(), ns.GetCanStart())
	}
	var hasDiskFullNotice bool
	for _, n := range ns.GetNotices() {
		if n.GetKind() == corev1.NoticeKind_NOTICE_KIND_DISK_FULL && n.GetTargetMachineId() == "m-1" && n.GetAction() == corev1.NoticeActionKind_NOTICE_ACTION_KIND_RETRY_START {
			hasDiskFullNotice = true
		}
	}
	if !hasDiskFullNotice {
		t.Fatalf("expected NOTICE_KIND_DISK_FULL targeting m-1, got notices=%+v", ns.GetNotices())
	}

	// 2. Retrying clears DiskFull while in flight; a non-disk_full failure stays DiskFull=false (ordinary FAILED notice).
	dc2 := submitAndFindCmd(1100)
	if viewNS().GetDiskFull() {
		t.Fatalf("expected DiskFull cleared on retry submit")
	}
	settleErr(1110, dc2, "storage_exhausted", "quota exceeded")
	ns2 := viewNS()
	if ns2.GetDiskFull() {
		t.Fatalf("expected DiskFull=false after storage_exhausted failure")
	}
	for _, n := range ns2.GetNotices() {
		if n.GetKind() == corev1.NoticeKind_NOTICE_KIND_DISK_FULL {
			t.Fatalf("unexpected NOTICE_KIND_DISK_FULL on storage_exhausted: %+v", n)
		}
	}

	// 3. Re-trigger disk_full and verify switching machine or abandoning clears DiskFull.
	dc3 := submitAndFindCmd(1120)
	settleErr(1130, dc3, "disk_full", "no space left on device")
	if !viewNS().GetDiskFull() {
		t.Fatalf("expected DiskFull=true after second disk_full failure")
	}
	c.Dispatch(&corev1.Event{
		NowMs:  1140,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionAbandonStart{NewSessionAbandonStart: &corev1.NewSessionProjectAction{ProjectKey: projKey}}}},
	})
	if viewNS().GetDiskFull() {
		t.Fatalf("expected DiskFull cleared on NewSessionAbandonStart")
	}

	dc4 := submitAndFindCmd(1150)
	settleErr(1160, dc4, "disk_full", "no space left on device")
	if !viewNS().GetDiskFull() {
		t.Fatalf("expected DiskFull=true after third disk_full failure")
	}
	c.Dispatch(&corev1.Event{
		NowMs:  1170,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSelectMachine{NewSessionSelectMachine: &corev1.NewSessionSelectMachineAction{MachineId: "m-1"}}}},
	})
	if viewNS().GetDiskFull() {
		t.Fatalf("expected DiskFull cleared on NewSessionSelectMachine")
	}
}

func TestProjectAddUnhidesHiddenProjectWithoutPriorSettings(t *testing.T) {
	c := New()
	defer c.Close()

	seedOneMachine(t, c)
	c.Dispatch(&corev1.Event{
		NowMs: 1050,
		Domain: testrelay.DemoPrefsEvent(1, &v1.ProjectPrefs{
			Schema: 1,
			Hidden: []*v1.ProjectPref{{Path: "/Users/alice/shop"}},
		}),
	})
	if !lists.IsHidden(c.m.state.World.Prefs, "/Users/alice/shop") {
		t.Fatalf("precondition: expected /Users/alice/shop hidden")
	}

	c.Dispatch(&corev1.Event{
		NowMs: 1060,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectOpenDirPicker{
			ProjectOpenDirPicker: &corev1.DirPickerOpenAction{PickerKey: "manage", MachineId: "m-1", Path: "/Users/alice/shop"},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1070,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectAdd{
			ProjectAdd: &corev1.ProjectAddAction{Path: "/Users/alice/shop", PickerKey: "manage"},
		}}},
	})
	// In demo mode, ProjectAdd applies the enqueued prefs mutations (unhide + set-settings) in memory.
	_ = c.m.state.World.Prefs
	if lists.IsHidden(c.m.state.World.Prefs, "/Users/alice/shop") {
		t.Fatalf("expected ProjectAdd to unhide hidden project even when no prior ProjectSettings existed")
	}
	if saved := lists.SavedSettings(c.m.state.World.Prefs, "/Users/alice/shop"); saved == nil || saved.MachineId != "m-1" {
		t.Fatalf("expected ProjectAdd to also save settings for m-1, got %+v", saved)
	}
}

func TestProjectSearchClearsOnNavigationAndScheduleEvents(t *testing.T) {
	cases := []struct {
		name string
		ev   *corev1.Event
	}{
		{"HomeSetScope", &corev1.Event{Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeSetScope{HomeSetScope: &corev1.HomeSetScopeAction{ScopeKey: ""}}}}}},
		{"ProjectAdd", &corev1.Event{Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectAdd{ProjectAdd: &corev1.ProjectAddAction{Path: "/repo"}}}}}},
		{"NewSessionOpen", &corev1.Event{Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: "/repo"}}}}}},
		{"NewSessionClose", &corev1.Event{Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionClose{NewSessionClose: &corev1.NewSessionCloseAction{ProjectKey: "/repo"}}}}}},
		{"NewSessionSelectProject", &corev1.Event{Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSelectProject{NewSessionSelectProject: &corev1.NewSessionSelectProjectAction{ProjectKey: "/repo"}}}}}},
		{"ScheduleFormOpen", &corev1.Event{Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{ScheduleFormOpen: &corev1.ScheduleFormOpenAction{Mode: corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW}}}}}},
		{"ScheduleFormClose", &corev1.Event{Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormClose{ScheduleFormClose: &corev1.ScheduleFormBoolAction{FormKey: "f1", Value: true}}}}}},
		{"ScheduleFormSelectProject", &corev1.Event{Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSelectProject{ScheduleFormSelectProject: &corev1.ScheduleFormSelectProjectAction{FormKey: "f1", ProjectKey: "/repo"}}}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := New()
			c.Dispatch(&corev1.Event{
				Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectSetSearch{ProjectSetSearch: &corev1.ProjectSetSearchAction{Query: "needle"}}}},
			})
			if c.m.state.ProjectSearch != "needle" {
				t.Fatalf("precondition failed: ProjectSearch=%q", c.m.state.ProjectSearch)
			}
			c.Dispatch(tc.ev)
			if c.m.state.ProjectSearch != "" {
				t.Fatalf("after %s: ProjectSearch=%q, want empty", tc.name, c.m.state.ProjectSearch)
			}
		})
	}
}

// Guards against duplicate CreateSession creation under weak networks, cross-project frozen-slot bleed,
// silent renewal of expired unknown starts, and losing chosen machine/model/attachments on retry.
func TestNewSessionFrozenAndUnknownStartBoundaries(t *testing.T) {
	openProject := func(h *attHarness, projectKey, machineID string) *corev1.DraftScope {
		t.Helper()
		scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION, Id: projectKey}
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{
				NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: projectKey},
			}}},
		})
		if machineID != "" {
			h.dispatch(&corev1.Event{
				Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSelectMachine{
					NewSessionSelectMachine: &corev1.NewSessionSelectMachineAction{MachineId: machineID},
				}}},
			})
		}
		openEff := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftOpen{
				DraftOpen: &corev1.DraftOpenAction{Scope: scope, MachineId: machineID},
			}}},
		})
		for _, rd := range findDraftReadEffects(openEff) {
			h.dispatch(&corev1.Event{
				Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftStorageReadResult{
					DraftStorageReadResult: &corev1.DraftStorageReadResultEvent{OpId: rd.OpId, Found: false},
				}}},
			})
		}
		return scope
	}

	viewNS := func(h *attHarness, projectKey string) *corev1.NewSessionViewModel {
		t.Helper()
		vm, err := h.core.View(&corev1.Screen{
			Screen: &corev1.Screen_NewSession{NewSession: &corev1.NewSessionScreenRequest{ProjectKey: projectKey}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return vm.GetNewSession()
	}

	setPrompt := func(h *attHarness, scope *corev1.DraftScope, textVal string) {
		t.Helper()
		b := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{
				DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: textVal},
			}}},
		})
		for _, dw := range findDraftWriteEffects(b) {
			h.dispatch(&corev1.Event{
				Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftStorageWriteResult{
					DraftStorageWriteResult: &corev1.DraftStorageWriteResultEvent{OpId: dw.OpId, Ok: true},
				}}},
			})
		}
	}

	submitCreate := func(h *attHarness, projectKey string) []attDispatchedCmd {
		t.Helper()
		b := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSubmit{
				NewSessionSubmit: &corev1.NewSessionSubmitAction{ProjectKey: projectKey},
			}}},
		})
		var out []attDispatchedCmd
		for _, sc := range findDispatchedCmds(b) {
			if sc.cmd.GetCreateSession() != nil {
				out = append(out, sc)
			}
		}
		return out
	}

	abandonStart := func(h *attHarness, projectKey string) {
		t.Helper()
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionAbandonStart{
				NewSessionAbandonStart: &corev1.NewSessionProjectAction{ProjectKey: projectKey},
			}}},
		})
	}

	// Guards against leaking one project's frozen/unknown start into another project's box.
	t.Run("CrossProjectIsolation", func(t *testing.T) {
		h := newAttHarness(t, true, true)
		projA, projB := "/Users/me/proj", "/Users/me/shop"
		scopeA := openProject(h, projA, h.machineA)
		setPrompt(h, scopeA, "work in foo")
		cA1 := submitCreate(h, projA)
		if len(cA1) != 1 {
			t.Fatalf("expected 1 CreateSession for projA, got %d", len(cA1))
		}
		h.settleCmdTransportDrop(cA1[0].dc, "timeout")
		if !viewNS(h, projA).GetFrozen() {
			t.Fatal("expected projA frozen after unknown start")
		}

		// Opening projB must NOT be frozen and must dispatch under its own cwd and a distinct request ID.
		scopeB := openProject(h, projB, h.machineA)
		if viewNS(h, projB).GetFrozen() {
			t.Fatal("projB must not inherit projA frozen state")
		}
		setPrompt(h, scopeB, "work in shop")
		cB1 := submitCreate(h, projB)
		if len(cB1) != 1 {
			t.Fatalf("expected 1 CreateSession for projB, got %d", len(cB1))
		}
		if cB1[0].cmd.GetCreateSession().GetCwd() != projB || cB1[0].cmd.GetCreateSession().GetPrompt() != "work in shop" {
			t.Fatalf("unexpected projB command: %+v", cB1[0].cmd.GetCreateSession())
		}
		if cB1[0].dc.RequestId == cA1[0].dc.RequestId {
			t.Fatalf("projB reused projA requestId %q", cA1[0].dc.RequestId)
		}

		// Returning to projA still retries projA's frozen start with the exact original request ID.
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{
				NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: projA},
			}}},
		})
		cA2 := submitCreate(h, projA)
		if len(cA2) != 1 || cA2[0].dc.RequestId != cA1[0].dc.RequestId ||
			cA2[0].cmd.GetCreateSession().GetCwd() != projA ||
			cA2[0].cmd.GetCreateSession().GetPrompt() != "work in foo" {
			t.Fatalf("projA retry mismatch: got %+v, want reqID=%q", cA2, cA1[0].dc.RequestId)
		}
	})

	// Guards against allowing retry to start an empty session once the prompt is cleared after failure.
	t.Run("ClearedPromptDisablesStartAfterFailure", func(t *testing.T) {
		h := newAttHarness(t, true, true)
		scope := openProject(h, h.project, h.machineA)
		setPrompt(h, scope, "add rate limit")
		c1 := submitCreate(h, h.project)
		if len(c1) != 1 {
			t.Fatalf("expected 1 CreateSession, got %d", len(c1))
		}
		h.settleCmdDaemonErr(c1[0].dc, "unavailable")
		if !viewNS(h, h.project).GetCanStart() {
			t.Fatal("expected CanStart=true while non-empty prompt remains after definite failure")
		}
		setPrompt(h, scope, "")
		ns := viewNS(h, h.project)
		if ns.GetDrafting() || ns.GetCanStart() || ns.GetDisabledReason().GetKey() != text.KeyNewSessionFirstMessage {
			t.Fatalf("cleared prompt must disable start: drafting=%v canStart=%v reason=%+v", ns.GetDrafting(), ns.GetCanStart(), ns.GetDisabledReason())
		}
	})

	// Guards against renewing an expired unknown start without an explicit NewSessionAbandonStart.
	t.Run("ExpiredUnknownStartBlocksRenewalUntilExplicitAbandon", func(t *testing.T) {
		h := newAttHarness(t, true, true)
		scope := openProject(h, h.project, h.machineA)
		setPrompt(h, scope, "add rate limit")
		c1 := submitCreate(h, h.project)
		if len(c1) != 1 {
			t.Fatalf("expected 1 CreateSession, got %d", len(c1))
		}
		h.settleCmdTransportDrop(c1[0].dc, "timeout")
		nsFrozen := viewNS(h, h.project)
		if !nsFrozen.GetFrozen() || !nsFrozen.GetCanStart() {
			t.Fatalf("expected frozen retryable start, got frozen=%v canStart=%v", nsFrozen.GetFrozen(), nsFrozen.GetCanStart())
		}

		// Retry before deadline uses the exact same request ID.
		c2 := submitCreate(h, h.project)
		if len(c2) != 1 || c2[0].dc.RequestId != c1[0].dc.RequestId {
			t.Fatalf("retry before expiry must reuse reqID=%q, got %+v", c1[0].dc.RequestId, c2)
		}
		// Advance injected clock past the 10-minute recovery deadline and drop the retry.
		h.advance(700_000)
		h.settleCmdTransportDrop(c2[0].dc, "timeout")
		// Trigger expiry check via retry past recovery deadline -> settles expired with 0 dispatched commands.
		if cExpired := submitCreate(h, h.project); len(cExpired) != 0 {
			t.Fatalf("expired unknown start must not dispatch a new command, got %+v", cExpired)
		}
		nsExp := viewNS(h, h.project)
		if !nsExp.GetFrozen() || nsExp.GetCanStart() {
			t.Fatalf("expired unknown start must block CanStart: frozen=%v canStart=%v", nsExp.GetFrozen(), nsExp.GetCanStart())
		}
		var sawExpiredNotice bool
		for _, n := range nsExp.GetNotices() {
			if n.GetKind() == corev1.NoticeKind_NOTICE_KIND_UNKNOWN_START &&
				n.GetAction() == corev1.NoticeActionKind_NOTICE_ACTION_KIND_ABANDON_START &&
				n.GetText().GetKey() == text.KeyNewSessionExpiredStartPrompt {
				sawExpiredNotice = true
			}
		}
		if !sawExpiredNotice {
			t.Fatalf("expected NOTICE_KIND_UNKNOWN_START with KeyNewSessionExpiredStartPrompt + ABANDON_START, got %+v", nsExp.GetNotices())
		}
		// Another submit while expired still dispatches 0 commands.
		if cStillBlocked := submitCreate(h, h.project); len(cStillBlocked) != 0 {
			t.Fatalf("repeated submit while expired must remain blocked, got %+v", cStillBlocked)
		}
		// Only explicit abandon unlocks a fresh start under a new request ID.
		abandonStart(h, h.project)
		if nsAfter := viewNS(h, h.project); nsAfter.GetFrozen() || !nsAfter.GetCanStart() {
			t.Fatalf("after abandon expected frozen=false canStart=true, got frozen=%v canStart=%v", nsAfter.GetFrozen(), nsAfter.GetCanStart())
		}
		c3 := submitCreate(h, h.project)
		if len(c3) != 1 || c3[0].dc.RequestId == c1[0].dc.RequestId {
			t.Fatalf("post-abandon submit must allocate a new requestId != %q, got %+v", c1[0].dc.RequestId, c3)
		}
	})

	// Guards against reusing an abandoned unexpired frozen start's request ID.
	t.Run("AbandonUnexpiredFrozenStartGetsNewRequestID", func(t *testing.T) {
		h := newAttHarness(t, true, true)
		scope := openProject(h, h.project, h.machineA)
		setPrompt(h, scope, "add rate limit")
		c1 := submitCreate(h, h.project)
		h.settleCmdTransportDrop(c1[0].dc, "timeout")
		if ns := viewNS(h, h.project); !ns.GetFrozen() || !ns.GetCanStart() {
			t.Fatalf("expected frozen unexpired start, got frozen=%v canStart=%v", ns.GetFrozen(), ns.GetCanStart())
		}
		abandonStart(h, h.project)
		c2 := submitCreate(h, h.project)
		if len(c2) != 1 || c2[0].dc.RequestId == c1[0].dc.RequestId {
			t.Fatalf("expected new requestId after abandoning unexpired start, prev=%q got=%+v", c1[0].dc.RequestId, c2)
		}
	})

	// Guards against whitespace edits or in-flight typing dropping the frozen idempotent request ID.
	t.Run("WhitespaceEditAndInFlightTypingPreserveFrozenRequestID", func(t *testing.T) {
		h := newAttHarness(t, true, true)
		scopeA := openProject(h, h.project, h.machineA)
		setPrompt(h, scopeA, "add rate limit")
		c1 := submitCreate(h, h.project)
		h.settleCmdTransportDrop(c1[0].dc, "timeout")
		setPrompt(h, scopeA, "add rate limit ")
		c2 := submitCreate(h, h.project)
		if len(c2) != 1 || c2[0].dc.RequestId != c1[0].dc.RequestId || c2[0].cmd.GetCreateSession().GetPrompt() != "add rate limit" {
			t.Fatalf("whitespace edit must retry frozen request unchanged: got %+v, want reqID=%q", c2, c1[0].dc.RequestId)
		}

		// Typing while CreateSession is in flight must not abandon the in-flight request.
		projB := "/Users/me/proj-b"
		scopeB := openProject(h, projB, h.machineA)
		setPrompt(h, scopeB, "fix race")
		b1 := submitCreate(h, projB)
		setPrompt(h, scopeB, "fix race\n")
		h.settleCmdTransportDrop(b1[0].dc, "timeout")
		b2 := submitCreate(h, projB)
		if len(b2) != 1 || b2[0].dc.RequestId != b1[0].dc.RequestId {
			t.Fatalf("in-flight typing must preserve requestId=%q on retry, got %+v", b1[0].dc.RequestId, b2)
		}
	})

	// Guards against a newer session with another CLI mutating an already-frozen CreateSession retry.
	t.Run("OtherSessionBecomingLatestDoesNotMutateFrozenStart", func(t *testing.T) {
		h := newAttHarness(t, true, true)
		scope := openProject(h, h.project, h.machineA)
		setPrompt(h, scope, "add rate limit")
		c1 := submitCreate(h, h.project)
		if c1[0].cmd.GetCreateSession().GetAgent() != v1.Agent_AGENT_CODEX {
			t.Fatalf("expected initial agent CODEX, got %v", c1[0].cmd.GetCreateSession().GetAgent())
		}
		h.settleCmdTransportDrop(c1[0].dc, "timeout")

		// Another session (Claude Code) becomes the project's latest while the start is frozen.
		h.dispatch(&corev1.Event{
			Domain: testrelay.DemoSessionEvent(testrelay.DemoSession(
				"s-claude-latest", h.machineA, 1, h.nowMs+60_000, 0,
				&v1.Session{Id: "s-claude-latest", Cwd: h.project, Agent: v1.Agent_AGENT_CLAUDE, Status: v1.SessionStatus_SESSION_STATUS_IDLE},
				nil,
			)),
		})
		c2 := submitCreate(h, h.project)
		if len(c2) != 1 || c2[0].dc.RequestId != c1[0].dc.RequestId ||
			c2[0].cmd.GetCreateSession().GetAgent() != v1.Agent_AGENT_CODEX ||
			c2[0].cmd.GetCreateSession().GetPrompt() != "add rate limit" {
			t.Fatalf("frozen retry mutated after newer Claude session: got %+v, want reqID=%q CODEX", c2, c1[0].dc.RequestId)
		}
	})

	// Guards against losing the alternate machine or uploaded image when closing/reopening a frozen unknown start.
	t.Run("LeaveAndReopenRetainsAlternateMachineAndUploadedImage", func(t *testing.T) {
		h := newAttHarness(t, true, true)
		h.pushMachineA(false, 2) // primary machine goes offline
		scope := openProject(h, h.project, h.machineB)
		addEff := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftAddItems{
				DraftAddItems: &corev1.DraftAddItemsAction{
					Scope: scope,
					Items: []*corev1.DraftPickedItem{pickedImage("a.png", 10, "src-a", true)},
				},
			}}},
		})
		for _, dw := range findDraftWriteEffects(addEff) {
			h.dispatch(&corev1.Event{
				Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftStorageWriteResult{
					DraftStorageWriteResult: &corev1.DraftStorageWriteResultEvent{OpId: dw.OpId, Ok: true},
				}}},
			})
		}
		h.driveImageUploadReady(addEff, "prep-a", "thumb-a", 8, attTestHash(0x21), "img-b-1", h.nowMs+3_600_000)
		setPrompt(h, scope, "look at this image")

		c1 := submitCreate(h, h.project)
		if len(c1) != 1 || c1[0].dc.MachineId != h.machineB || len(c1[0].cmd.GetCreateSession().GetImageIds()) != 1 || c1[0].cmd.GetCreateSession().GetImageIds()[0] != "img-b-1" {
			t.Fatalf("unexpected initial submit on alternate machine: %+v", c1)
		}
		h.settleCmdTransportDrop(c1[0].dc, "timeout")

		// Leave the page, bring primary machine back online, then reopen.
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionClose{
				NewSessionClose: &corev1.NewSessionCloseAction{ProjectKey: h.project},
			}}},
		})
		h.pushMachineA(true, 3)
		reopenEff := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{
				NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: h.project},
			}}},
		})
		for _, dc := range findDispatchedCmds(reopenEff) {
			if dc.cmd.GetBeginBlobWrite() != nil {
				t.Fatalf("reopening frozen start must not re-upload already uploaded image: %+v", dc)
			}
		}
		ns := viewNS(h, h.project)
		if !ns.GetFrozen() || ns.GetPrompt() != "look at this image" || ns.GetConfig().GetMachineId() != h.machineB {
			t.Fatalf("reopened frozen start lost state: frozen=%v prompt=%q machine=%q", ns.GetFrozen(), ns.GetPrompt(), ns.GetConfig().GetMachineId())
		}
		if dv := h.draftView(scope); len(dv.GetItems()) != 1 || !dv.GetCanSend() {
			t.Fatalf("reopened draft lost ready image: %+v", dv)
		}
		c2 := submitCreate(h, h.project)
		if len(c2) != 1 || c2[0].dc.RequestId != c1[0].dc.RequestId || c2[0].dc.MachineId != h.machineB ||
			len(c2[0].cmd.GetCreateSession().GetImageIds()) != 1 || c2[0].cmd.GetCreateSession().GetImageIds()[0] != "img-b-1" {
			t.Fatalf("retry after reopen changed request/machine/images: got %+v, want %+v", c2, c1)
		}
	})

	// Guards against starting a duplicate session while in flight across close/reopen,
	// and against overwriting the machine chosen for the next message when the first start succeeds.
	t.Run("InFlightBlocksDuplicateAcrossReopenAndPreservesNextMachineChoice", func(t *testing.T) {
		h := newAttHarness(t, true, true)
		scope := openProject(h, h.project, h.machineA)
		setPrompt(h, scope, "first task")
		c1 := submitCreate(h, h.project)
		if len(c1) != 1 || c1[0].dc.MachineId != h.machineA {
			t.Fatalf("unexpected first submit: %+v", c1)
		}

		// Close, drop machineA offline, reopen while c1 is still in flight.
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionClose{
				NewSessionClose: &corev1.NewSessionCloseAction{ProjectKey: h.project},
			}}},
		})
		h.pushMachineA(false, 2)
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{
				NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: h.project},
			}}},
		})
		nsBusy := viewNS(h, h.project)
		if !nsBusy.GetBusy() || nsBusy.GetCanStart() || nsBusy.GetPrompt() != "first task" {
			t.Fatalf("reopened in-flight start must stay busy and block CanStart: busy=%v canStart=%v prompt=%q", nsBusy.GetBusy(), nsBusy.GetCanStart(), nsBusy.GetPrompt())
		}

		// User edits the draft for the next task and picks machineB while c1 is still in flight.
		// Core keeps Busy=true and CanStart=false across the edit and machine change until c1 settles.
		setPrompt(h, scope, "next task on beta")
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSelectMachine{
				NewSessionSelectMachine: &corev1.NewSessionSelectMachineAction{MachineId: h.machineB},
			}}},
		})
		if nsStillBusy := viewNS(h, h.project); !nsStillBusy.GetBusy() || nsStillBusy.GetCanStart() {
			t.Fatalf("must stay Busy=true and CanStart=false while c1 is in flight, got busy=%v canStart=%v", nsStillBusy.GetBusy(), nsStillBusy.GetCanStart())
		}

		// machineA comes back online and c1 succeeds -> next draft prompt & machineB choice are preserved.
		h.pushMachineA(true, 3)
		h.settleCmdOK(c1[0].dc, &v1.CommandResult{
			Kind: &v1.CommandResult_CreateSession{
				CreateSession: &v1.CreateSessionResponse{
					Session: &v1.Session{Id: "s-first", Cwd: h.project, Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
				},
			},
		})
		nsAfter := viewNS(h, h.project)
		if nsAfter.GetBusy() || !nsAfter.GetCanStart() || nsAfter.GetPrompt() != "next task on beta" || nsAfter.GetConfig().GetMachineId() != h.machineB {
			t.Fatalf("expected next draft preserved on machineB after c1 settled, got busy=%v canStart=%v prompt=%q machine=%q",
				nsAfter.GetBusy(), nsAfter.GetCanStart(), nsAfter.GetPrompt(), nsAfter.GetConfig().GetMachineId())
		}
		c2 := submitCreate(h, h.project)
		if len(c2) != 1 || c2[0].dc.MachineId != h.machineB || c2[0].cmd.GetCreateSession().GetPrompt() != "next task on beta" {
			t.Fatalf("second submit did not preserve machineB / next prompt: %+v", c2)
		}
	})

	// Guards against dropping a model/effort launch override when retrying an unknown CreateSession.
	t.Run("LaunchOverrideModelRetriedWithSameRequestID", func(t *testing.T) {
		h := newAttHarness(t, true, true)
		scope := openProject(h, h.project, h.machineA)
		h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSelectModel{
				NewSessionSelectModel: &corev1.NewSessionSelectModelAction{Model: proto.String("gpt-6-sol"), Effort: proto.String("high")},
			}}},
		})
		setPrompt(h, scope, "add rate limit")
		c1 := submitCreate(h, h.project)
		if len(c1) != 1 || c1[0].cmd.GetCreateSession().GetModel() != "gpt-6-sol" || c1[0].cmd.GetCreateSession().GetEffort() != "high" {
			t.Fatalf("initial CreateSession missing model/effort override: %+v", c1)
		}
		h.settleCmdTransportDrop(c1[0].dc, "timeout")
		c2 := submitCreate(h, h.project)
		if len(c2) != 1 || c2[0].dc.RequestId != c1[0].dc.RequestId ||
			c2[0].cmd.GetCreateSession().GetModel() != "gpt-6-sol" ||
			c2[0].cmd.GetCreateSession().GetEffort() != "high" {
			t.Fatalf("retry lost model/effort override or requestId: got %+v, want %+v", c2, c1)
		}
	})

	// Guards against dropping file IDs on a files-only (empty prompt) CreateSession when retrying an unknown outcome.
	t.Run("FilesOnlyCreateSessionRetainsFileIDsAcrossUnknownRetry", func(t *testing.T) {
		h := newAttHarness(t, true, true)
		scope := openProject(h, h.project, h.machineA)
		expiresMs := h.nowMs + 3_600_000

		addEff := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftAddItems{
				DraftAddItems: &corev1.DraftAddItemsAction{
					Scope: scope,
					Items: []*corev1.DraftPickedItem{pickedFile("a.csv", "text/csv", 4, "src-csv")},
				},
			}}},
		})
		for _, dw := range findDraftWriteEffects(addEff) {
			h.dispatch(&corev1.Event{
				Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftStorageWriteResult{
					DraftStorageWriteResult: &corev1.DraftStorageWriteResultEvent{OpId: dw.OpId, Ok: true},
				}}},
			})
		}
		hashes := findHashEffects(addEff)
		if len(hashes) != 1 {
			t.Fatalf("expected 1 hash effect for a.csv, got %d", len(hashes))
		}
		hashEff := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_AttachmentHashFileResult{
				AttachmentHashFileResult: &corev1.AttachmentHashFileResultEvent{
					OpId: hashes[0].OpId, Ok: true, SizeBytes: 4, Sha256: attTestHash(0x33),
				},
			}}},
		})
		begin := findDispatchedCmds(hashEff)[0]
		tid := begin.cmd.GetBeginBlobWrite().TransferId
		afterBegin := h.settleCmdOK(begin.dc, beginOK(tid, 0, 4, expiresMs))
		reads := findReadChunkEffects(afterBegin)
		afterRead := h.dispatch(&corev1.Event{
			Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_AttachmentReadChunkResult{
				AttachmentReadChunkResult: &corev1.AttachmentReadChunkResultEvent{
					OpId: reads[0].OpId, Ok: true, Offset: 0, Data: []byte("a,b\n"),
				},
			}}},
		})
		putCmd := findDispatchedCmds(afterRead)[0]
		afterPut := h.settleCmdOK(putCmd.dc, putOK(tid, 4))
		compCmd := findDispatchedCmds(afterPut)[0]
		h.settleCmdOK(compCmd.dc, completeStatusOK(tid, v1.BlobWriteState_BLOB_WRITE_STATE_COMPLETE, "", "file-remote-1", 4, expiresMs))

		if ns := viewNS(h, h.project); !ns.GetCanStart() || ns.GetPrompt() != "" {
			t.Fatalf("files-only draft must enable CanStart with empty prompt: canStart=%v prompt=%q", ns.GetCanStart(), ns.GetPrompt())
		}
		c1 := submitCreate(h, h.project)
		if len(c1) != 1 || c1[0].cmd.GetCreateSession().GetPrompt() != "" ||
			len(c1[0].cmd.GetCreateSession().GetFileIds()) != 1 || c1[0].cmd.GetCreateSession().GetFileIds()[0] != "file-remote-1" {
			t.Fatalf("unexpected files-only CreateSession #1: %+v", c1)
		}
		h.settleCmdTransportDrop(c1[0].dc, "timeout")
		c2 := submitCreate(h, h.project)
		if len(c2) != 1 || c2[0].dc.RequestId != c1[0].dc.RequestId ||
			c2[0].cmd.GetCreateSession().GetPrompt() != "" ||
			len(c2[0].cmd.GetCreateSession().GetFileIds()) != 1 || c2[0].cmd.GetCreateSession().GetFileIds()[0] != "file-remote-1" {
			t.Fatalf("files-only retry lost requestId or fileIds: got %+v, want %+v", c2, c1)
		}
	})
}

func TestNewSessionNoticeActionLabelsAndModelPanelRules(t *testing.T) {
	baseState := func() *screens.State {
		st := screens.NewState(nil)
		st.World.Connection = lists.ConnConnected
		st.World.MachinesListed = true
		st.World.PrefsLoaded = true
		st.World.Machines = []*lists.Machine{
			{
				ID:     "m-1",
				Online: true,
				Meta: &v1.MachineMeta{
					Hostname:        "Workstation",
					ProtocolVersion: 19,
					Agents: []*v1.AgentInfo{
						{Agent: v1.Agent_AGENT_CODEX, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK},
						{Agent: v1.Agent_AGENT_CLAUDE, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK},
					},
				},
			},
		}
		st.World.Prefs = &v1.ProjectPrefs{
			Schema:   1,
			Settings: []*v1.ProjectSettings{{Path: "/repo", MachineId: "m-1", Agent: v1.Agent_AGENT_CODEX}},
		}
		st.NewSessions["/repo"] = &screens.NewSessionDraft{
			ProjectKey:        "/repo",
			Config:            lists.StartConfig{MachineID: "m-1", Cwd: "/repo", Agent: v1.Agent_AGENT_CODEX},
			ConfigInitialized: true,
			Prompt:            "hello",
		}
		return st
	}

	t.Run("notice action labels are populated by core", func(t *testing.T) {
		cases := []struct {
			name       string
			mutate     func(*screens.State)
			wantKind   corev1.NoticeKind
			wantAction corev1.NoticeActionKind
			wantLabel  string
			wantText   string
			wantOthers []string
		}{
			{
				name: "a draft whose computer went offline goes on where the project ran before",
				mutate: func(st *screens.State) {
					st.World.Machines[0].Online = false
					st.World.Machines = append(st.World.Machines, &lists.Machine{ID: "m-2", Online: true, Meta: st.World.Machines[0].Meta})
					st.World.Sessions = []*lists.Session{{MachineID: "m-2", Info: &v1.Session{Id: "s-1", Cwd: "/repo"}}}
				},
				wantKind:   corev1.NoticeKind_NOTICE_KIND_MACHINE_OFFLINE,
				wantText:   text.KeyNewSessionOfflineWithDraft,
				wantOthers: []string{"m-2"},
			},
			{
				name:       "with no other computer online it offers to change the computer",
				mutate:     func(st *screens.State) { st.World.Machines[0].Online = false },
				wantKind:   corev1.NoticeKind_NOTICE_KIND_MACHINE_OFFLINE,
				wantAction: corev1.NoticeActionKind_NOTICE_ACTION_KIND_CHANGE_MACHINE,
				wantLabel:  text.KeyNewSessionChangeMachine,
				wantText:   text.KeyNewSessionOfflineWithDraft,
			},
			{
				name: "with this device cut off the link takes the blame, and another computer is no way out",
				mutate: func(st *screens.State) {
					st.World.Machines[0].Online = false
					st.World.Connection = lists.ConnNoNetwork
				},
				wantKind: corev1.NoticeKind_NOTICE_KIND_MACHINE_OFFLINE,
				wantText: text.KeyConnectionNoNetwork,
			},
			{
				name: "so it does while the computers are those of an earlier run",
				mutate: func(st *screens.State) {
					st.World.MachinesListed = false
					st.World.Connection = lists.ConnOffline
				},
				wantKind: corev1.NoticeKind_NOTICE_KIND_MACHINE_OFFLINE,
				wantText: text.KeyConnectionServerRetrying,
			},
			{
				name: "and while connected, when no list could be read since",
				mutate: func(st *screens.State) {
					unlinked := true
					st.World.Machines[0].Online, st.World.Machines[0].Unlinked = false, &unlinked
					st.World.MachinesListed, st.World.SessionListError = false, "timeout"
					st.SessionListError = world.Reason{Kind: world.ReasonConnectionTimedOut}
				},
				wantKind: corev1.NoticeKind_NOTICE_KIND_MACHINE_OFFLINE,
				wantText: text.KeyErrorsConnectionTimedOut,
			},
			{
				name: "with nothing ever listed, being cut off is not reading the last settings",
				mutate: func(st *screens.State) {
					st.World.Machines, st.World.MachinesListed, st.World.Prefs = nil, false, nil
					delete(st.NewSessions, "/repo")
					st.World.Connection = lists.ConnOffline
				},
				wantKind: corev1.NoticeKind_NOTICE_KIND_MACHINE_OFFLINE,
				wantText: text.KeyConnectionServerRetrying,
			},
			{
				name: "nor is being connected without a list to read",
				mutate: func(st *screens.State) {
					st.World.Machines, st.World.MachinesListed, st.World.Prefs = nil, false, nil
					delete(st.NewSessions, "/repo")
					st.World.SessionListError, st.SessionListError = "timeout", world.Reason{Kind: world.ReasonConnectionTimedOut}
				},
				wantKind: corev1.NoticeKind_NOTICE_KIND_MACHINE_OFFLINE,
				wantText: text.KeyErrorsConnectionTimedOut,
			},
			{
				name:       "abandon start uses new_session.abandon_start",
				mutate:     func(st *screens.State) { st.NewSessions["/repo"].Frozen = true },
				wantKind:   corev1.NoticeKind_NOTICE_KIND_UNKNOWN_START,
				wantAction: corev1.NoticeActionKind_NOTICE_ACTION_KIND_ABANDON_START,
				wantLabel:  text.KeyNewSessionAbandonStart,
			},
			{
				name:       "retry save config uses new_session.retry_save",
				mutate:     func(st *screens.State) { st.PrefsSettingsError["/repo"] = world.PlainReason("save failed") },
				wantKind:   corev1.NoticeKind_NOTICE_KIND_CONFIG_SAVE_ERROR,
				wantAction: corev1.NoticeActionKind_NOTICE_ACTION_KIND_RETRY_SAVE_CONFIG,
				wantLabel:  text.KeyNewSessionRetrySave,
			},
			{
				name: "readd project uses projects.add_again",
				mutate: func(st *screens.State) {
					st.World.Prefs.Hidden = []*v1.ProjectPref{{Path: "/repo"}}
				},
				wantKind:   corev1.NoticeKind_NOTICE_KIND_PROJECT_REMOVED,
				wantAction: corev1.NoticeActionKind_NOTICE_ACTION_KIND_READD_PROJECT,
				wantLabel:  text.KeyProjectsAddAgain,
			},
			{
				name: "a project on its way back offers nothing",
				mutate: func(st *screens.State) {
					st.World.Prefs.Hidden = []*v1.ProjectPref{{Path: "/repo"}}
					st.PrefsPendingPath["/repo"] = true
				},
				wantKind: corev1.NoticeKind_NOTICE_KIND_PROJECT_REMOVED,
				wantText: text.KeyProjectsAdding,
			},
			{
				name: "a project that could not be put back says why",
				mutate: func(st *screens.State) {
					st.World.Prefs.Hidden = []*v1.ProjectPref{{Path: "/repo"}}
					st.PrefsSaveErrorByPath["/repo"] = world.PlainReason("disk full")
				},
				wantKind:   corev1.NoticeKind_NOTICE_KIND_PROJECT_REMOVED,
				wantAction: corev1.NoticeActionKind_NOTICE_ACTION_KIND_READD_PROJECT,
				wantLabel:  text.KeyProjectsAddAgain,
				wantText:   text.KeyCommonSaveFailed,
			},
			{
				name:       "failed start uses common.retry",
				mutate:     func(st *screens.State) { st.NewSessions["/repo"].StartError = "boom" },
				wantKind:   corev1.NoticeKind_NOTICE_KIND_FAILED,
				wantAction: corev1.NoticeActionKind_NOTICE_ACTION_KIND_RETRY_START,
				wantLabel:  text.KeyCommonRetry,
			},
			{
				name: "disabled agent fallback uses new_session.enable_agent",
				mutate: func(st *screens.State) {
					st.NewSessions["/repo"].DisabledFromAgent = v1.Agent_AGENT_CLAUDE
				},
				wantKind:   corev1.NoticeKind_NOTICE_KIND_AGENT_DISABLED_FALLBACK,
				wantAction: corev1.NoticeActionKind_NOTICE_ACTION_KIND_ENABLE_AGENT,
				wantLabel:  text.KeyNewSessionEnableAgent,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st := baseState()
				tc.mutate(st)
				vm := screens.BuildNewSession(st, "/repo")
				var found *corev1.NewSessionNoticeView
				for _, n := range vm.GetNotices() {
					if n.GetKind() == tc.wantKind {
						found = n
						break
					}
				}
				if found == nil {
					t.Fatalf("missing notice %v in %+v", tc.wantKind, vm.GetNotices())
				}
				if found.GetAction() != tc.wantAction || found.GetActionLabel().GetKey() != tc.wantLabel {
					t.Fatalf("got action=%v label=%+v, want action=%v label=%q", found.GetAction(), found.GetActionLabel(), tc.wantAction, tc.wantLabel)
				}
				if tc.wantText != "" && found.GetText().GetKey() != tc.wantText {
					t.Fatalf("got text %+v, want %q", found.GetText(), tc.wantText)
				}
				var others []string
				for _, c := range found.GetDraftChoices() {
					others = append(others, c.GetMachineId())
				}
				if !slices.Equal(others, tc.wantOthers) {
					t.Fatalf("got computers %v, want %v", others, tc.wantOthers)
				}
			})
		}
	})

	t.Run("a brief drop of the link does not put the computer down as offline", func(t *testing.T) {
		st := baseState()
		unreachable := false
		st.World.Machines[0].Reachable = &unreachable
		st.World.Connection, st.DisplayGrace = lists.ConnOffline, true
		if got := screens.BuildNewSession(st, "/repo").GetNotices(); len(got) != 0 {
			t.Fatalf("got notices %+v, want none", got)
		}
	})

	t.Run("model panel state separates loading, error, and cached models", func(t *testing.T) {
		cached := &v1.ListModelsResponse{
			DefaultModel: "m-one",
			Models: []*v1.ModelInfo{
				{Slug: "m-one", DisplayName: "Model One", Efforts: []string{"low", "high"}, DefaultEffort: "high"},
			},
		}
		cases := []struct {
			name        string
			unsettled   bool
			entry       *screens.ModelsCacheEntry
			wantState   corev1.NewSessionModelPanelState
			wantLoadKey string
			wantErrKey  string
			wantModels  int
			wantEnabled bool
		}{
			{
				name:        "unsettled shows reading_previous and disables panel",
				unsettled:   true,
				entry:       &screens.ModelsCacheEntry{Loaded: true, Response: cached},
				wantState:   corev1.NewSessionModelPanelState_NEW_SESSION_MODEL_PANEL_STATE_LOADING,
				wantLoadKey: text.KeyNewSessionReadingPrevious,
				wantModels:  1,
				wantEnabled: false,
			},
			{
				name:        "loading without cache never pollutes models_error",
				entry:       &screens.ModelsCacheEntry{Loading: true},
				wantState:   corev1.NewSessionModelPanelState_NEW_SESSION_MODEL_PANEL_STATE_LOADING,
				wantLoadKey: text.KeyModelsReadingMachine,
				wantModels:  0,
				wantEnabled: true,
			},
			{
				name:        "loading with cached models stays ready without error",
				entry:       &screens.ModelsCacheEntry{Loading: true, Loaded: true, Response: cached},
				wantState:   corev1.NewSessionModelPanelState_NEW_SESSION_MODEL_PANEL_STATE_READY,
				wantModels:  1,
				wantEnabled: true,
			},
			{
				name:        "error without cache enters ERROR state",
				entry:       &screens.ModelsCacheEntry{Error: "timeout"},
				wantState:   corev1.NewSessionModelPanelState_NEW_SESSION_MODEL_PANEL_STATE_ERROR,
				wantErrKey:  text.KeyModelsLoadFailedReason,
				wantModels:  0,
				wantEnabled: true,
			},
			{
				name:        "error with cached models stays READY and preserves error banner",
				entry:       &screens.ModelsCacheEntry{Loaded: true, Response: cached, Error: "timeout"},
				wantState:   corev1.NewSessionModelPanelState_NEW_SESSION_MODEL_PANEL_STATE_READY,
				wantErrKey:  text.KeyModelsLoadFailedReason,
				wantModels:  1,
				wantEnabled: true,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st := baseState()
				if tc.unsettled {
					st.World.Prefs = &v1.ProjectPrefs{Schema: 1}
					st.World.HasMoreSessions = true
					st.World.Machines[0].Meta.Projects = []*v1.ProjectSummary{{Path: "/repo", Ended: 2}}
					st.NewSessions["/repo"].ConfigInitialized = false
				}
				if tc.entry != nil {
					st.MachineModels[screens.MachineAgentKey{MachineID: "m-1", Agent: v1.Agent_AGENT_CODEX}] = tc.entry
				}
				panel := screens.BuildNewSession(st, "/repo").GetModelPanel()
				if panel.GetPanelState() != tc.wantState {
					t.Fatalf("panel_state=%v, want %v", panel.GetPanelState(), tc.wantState)
				}
				if panel.GetLoadingText().GetKey() != tc.wantLoadKey {
					t.Fatalf("loading_text=%+v, want key %q", panel.GetLoadingText(), tc.wantLoadKey)
				}
				if panel.GetModelsError().GetKey() != tc.wantErrKey {
					t.Fatalf("models_error=%+v, want key %q", panel.GetModelsError(), tc.wantErrKey)
				}
				if len(panel.GetModels()) != tc.wantModels {
					t.Fatalf("models len=%d, want %d", len(panel.GetModels()), tc.wantModels)
				}
				if panel.GetPanelEnabled() != tc.wantEnabled {
					t.Fatalf("panel_enabled=%v, want %v", panel.GetPanelEnabled(), tc.wantEnabled)
				}
			})
		}
	})

	t.Run("single vs multi effort choices and summary label", func(t *testing.T) {
		cases := []struct {
			name            string
			model           string
			effort          string
			models          *v1.ListModelsResponse
			wantChoices     int
			wantTitleKey    string
			wantNoteKey     string
			wantEffortLabel string
		}{
			{
				name:   "no efforts",
				model:  "m0",
				models: &v1.ListModelsResponse{Models: []*v1.ModelInfo{{Slug: "m0", DisplayName: "M0"}}},
			},
			{
				name:        "single effort explicit model emits effort_note and hides choices and summary",
				model:       "m1",
				models:      &v1.ListModelsResponse{Models: []*v1.ModelInfo{{Slug: "m1", DisplayName: "M1", Efforts: []string{"low"}, DefaultEffort: "low"}}},
				wantNoteKey: text.KeyModelsFixedEffort,
			},
			{
				name:        "single effort default model also emits effort_note",
				model:       "",
				models:      &v1.ListModelsResponse{DefaultModel: "m1", Models: []*v1.ModelInfo{{Slug: "m1", DisplayName: "M1", Efforts: []string{"medium"}, DefaultEffort: "medium"}}},
				wantNoteKey: text.KeyModelsFixedEffort,
			},
			{
				name:            "multi effort with default uses effort_default title",
				model:           "m2",
				models:          &v1.ListModelsResponse{Models: []*v1.ModelInfo{{Slug: "m2", DisplayName: "M2", Efforts: []string{"low", "high"}, DefaultEffort: "high"}}},
				wantChoices:     2,
				wantTitleKey:    text.KeyModelsEffortDefault,
				wantEffortLabel: "high",
			},
			{
				name:            "multi effort with explicit choice uses effort title",
				model:           "m2",
				effort:          "low",
				models:          &v1.ListModelsResponse{Models: []*v1.ModelInfo{{Slug: "m2", DisplayName: "M2", Efforts: []string{"low", "high"}, DefaultEffort: "high"}}},
				wantChoices:     2,
				wantTitleKey:    text.KeyModelsEffort,
				wantEffortLabel: "low",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st := baseState()
				st.NewSessions["/repo"].Config.Model = tc.model
				st.NewSessions["/repo"].Config.Effort = tc.effort
				st.MachineModels[screens.MachineAgentKey{MachineID: "m-1", Agent: v1.Agent_AGENT_CODEX}] = &screens.ModelsCacheEntry{
					Loaded:   true,
					Response: tc.models,
				}
				vm := screens.BuildNewSession(st, "/repo")
				p := vm.GetModelPanel()
				if len(p.GetEffortChoices()) != tc.wantChoices {
					t.Fatalf("effort_choices=%v, want len %d", p.GetEffortChoices(), tc.wantChoices)
				}
				if p.GetEffortTitle().GetKey() != tc.wantTitleKey {
					t.Fatalf("effort_title=%+v, want key %q", p.GetEffortTitle(), tc.wantTitleKey)
				}
				if p.GetEffortNote().GetKey() != tc.wantNoteKey {
					t.Fatalf("effort_note=%+v, want key %q", p.GetEffortNote(), tc.wantNoteKey)
				}
				if vm.GetEffortLabel() != tc.wantEffortLabel {
					t.Fatalf("effort_label=%q, want %q", vm.GetEffortLabel(), tc.wantEffortLabel)
				}
			})
		}
	})
}

func TestNewSessionFrozenDraftAutoAbandonsOnEdit(t *testing.T) {
	const projKey = "/Users/alice"
	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION, Id: projKey}

	setupFrozen := func(t *testing.T, expired bool) (*Core, string) {
		t.Helper()
		c := New()
		t.Cleanup(c.Close)
		seedOneMachine(t, c)
		c.Dispatch(&corev1.Event{
			NowMs: 1050,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
				SeedDemoWorld: &corev1.SeedDemoWorldEvent{
					RawPrefs: testrelay.MustRaw(&v1.ProjectPrefs{
						Schema:   1,
						Settings: []*v1.ProjectSettings{{Path: projKey, MachineId: "m-1", Agent: v1.Agent_AGENT_CODEX}},
					}),
					PrefsRevision: 1,
				},
			}}},
		})
		c.Dispatch(&corev1.Event{
			NowMs:  1060,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: projKey}}}},
		})
		c.Dispatch(&corev1.Event{
			NowMs:  1070,
			Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "initial"}}}},
		})
		b := c.Dispatch(&corev1.Event{
			NowMs:  1080,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSubmit{NewSessionSubmit: &corev1.NewSessionSubmitAction{ProjectKey: projKey}}}},
		})
		var dc *corev1.DispatchCommandEffect
		for _, eff := range b.GetEffects() {
			if d := eff.GetTransport().GetDispatchCommand(); d != nil {
				dc = d
			}
		}
		if dc == nil {
			t.Fatal("expected initial CreateSession DispatchCommandEffect")
		}
		nowMs := int64(1090)
		if expired {
			nowMs = 400_000
		}
		c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
				CommandOutcome: &corev1.CommandOutcomeEvent{
					RequestId:   dc.RequestId,
					AttemptId:   dc.AttemptId,
					Source:      corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
					OuterReason: "timeout",
				},
			}}},
		})
		vm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_NewSession{NewSession: &corev1.NewSessionScreenRequest{ProjectKey: projKey}}})
		if !vm.GetNewSession().GetFrozen() {
			t.Fatalf("precondition: expected frozen=true, got %+v", vm.GetNewSession())
		}
		return c, dc.RequestId
	}

	submitReqID := func(t *testing.T, c *Core, nowMs int64) string {
		t.Helper()
		b := c.Dispatch(&corev1.Event{
			NowMs:  nowMs,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSubmit{NewSessionSubmit: &corev1.NewSessionSubmitAction{ProjectKey: projKey}}}},
		})
		for _, eff := range b.GetEffects() {
			if dc := eff.GetTransport().GetDispatchCommand(); dc != nil {
				return dc.RequestId
			}
		}
		t.Fatal("expected DispatchCommandEffect on NewSessionSubmit")
		return ""
	}

	t.Run("unchanged or whitespace-only edit keeps same request ID", func(t *testing.T) {
		c, req1 := setupFrozen(t, false)
		c.Dispatch(&corev1.Event{
			NowMs:  1100,
			Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "initial "}}}},
		})
		if req2 := submitReqID(t, c, 1110); req2 != req1 {
			t.Fatalf("whitespace-only retry got new request ID %q, want %q", req2, req1)
		}
	})

	t.Run("prefs changing agent while frozen is not an edit", func(t *testing.T) {
		c, req1 := setupFrozen(t, false)
		prefs := proto.Clone(c.m.state.World.Prefs).(*v1.ProjectPrefs)
		lists.SavedSettings(prefs, projKey).Agent = v1.Agent_AGENT_CLAUDE
		c.m.state.World.Prefs = prefs
		vm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_NewSession{NewSession: &corev1.NewSessionScreenRequest{ProjectKey: projKey}}})
		if vm.GetNewSession().GetModelPanel().GetPanelEnabled() {
			t.Fatal("frozen draft unlocked its model panel after a prefs change it did not make")
		}
		if req2 := submitReqID(t, c, 1110); req2 != req1 {
			t.Fatalf("retry after prefs change got new request ID %q, want %q", req2, req1)
		}
	})

	t.Run("models arriving while frozen keep same request ID", func(t *testing.T) {
		c, req1 := setupFrozen(t, false)
		c.m.state.MachineModels[screens.MachineAgentKey{MachineID: "m-1", Agent: v1.Agent_AGENT_CODEX}] = &screens.ModelsCacheEntry{
			Loaded:   true,
			Response: &v1.ListModelsResponse{DefaultModel: "m1", Models: []*v1.ModelInfo{{Slug: "m1", DisplayName: "M1", Efforts: []string{"low", "high"}, DefaultEffort: "high"}}},
		}
		c.Dispatch(&corev1.Event{
			NowMs:  1100,
			Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: projKey}}}},
		})
		if req2 := submitReqID(t, c, 1110); req2 != req1 {
			t.Fatalf("retry after models loaded got new request ID %q, want %q", req2, req1)
		}
	})

	cases := []struct {
		name    string
		expired bool
		edit    *corev1.Event
	}{
		{
			name: "editing text abandons frozen start on submit",
			edit: &corev1.Event{
				NowMs:  1100,
				Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "edited"}}}},
			},
		},
		{
			name:    "editing expired frozen draft re-enables start with new ID",
			expired: true,
			edit: &corev1.Event{
				NowMs:  400_100,
				Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "edited after expiry"}}}},
			},
		},
		{
			name: "switching agent abandons frozen start on submit",
			edit: &corev1.Event{
				NowMs:  1100,
				Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSelectAgent{NewSessionSelectAgent: &corev1.NewSessionSelectAgentAction{Agent: v1.Agent_AGENT_CLAUDE}}}},
			},
		},
		{
			name: "switching model abandons frozen start on submit",
			edit: &corev1.Event{
				NowMs:  1100,
				Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSelectModel{NewSessionSelectModel: &corev1.NewSessionSelectModelAction{Model: proto.String("gpt-6")}}}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, req1 := setupFrozen(t, tc.expired)
			c.Dispatch(tc.edit)
			vm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_NewSession{NewSession: &corev1.NewSessionScreenRequest{ProjectKey: projKey}}})
			ns := vm.GetNewSession()
			if !ns.GetCanStart() {
				t.Fatalf("expected can_start=true after edit, disabled_reason=%+v", ns.GetDisabledReason())
			}
			if !ns.GetModelPanel().GetPanelEnabled() {
				t.Fatalf("expected model panel enabled after edit")
			}
			if req2 := submitReqID(t, c, tc.edit.NowMs+10); req2 == req1 {
				t.Fatalf("expected new request ID after edit, still got %q", req1)
			}
			vm2, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_NewSession{NewSession: &corev1.NewSessionScreenRequest{ProjectKey: projKey}}})
			if vm2.GetNewSession().GetFrozen() {
				t.Fatalf("expected frozen=false after re-submitting edited draft")
			}
		})
	}

	t.Run("editing while in flight then settling unknown submits new request", func(t *testing.T) {
		c := New()
		defer c.Close()
		seedOneMachine(t, c)
		c.Dispatch(&corev1.Event{
			NowMs: 1050,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
				SeedDemoWorld: &corev1.SeedDemoWorldEvent{
					RawPrefs:      testrelay.MustRaw(&v1.ProjectPrefs{Schema: 1, Settings: []*v1.ProjectSettings{{Path: projKey, MachineId: "m-1", Agent: v1.Agent_AGENT_CODEX}}}),
					PrefsRevision: 1,
				},
			}}},
		})
		c.Dispatch(&corev1.Event{NowMs: 1060, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: projKey}}}}})
		c.Dispatch(&corev1.Event{NowMs: 1070, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "first"}}}}})
		b1 := c.Dispatch(&corev1.Event{NowMs: 1080, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSubmit{NewSessionSubmit: &corev1.NewSessionSubmitAction{ProjectKey: projKey}}}}})
		var dc1 *corev1.DispatchCommandEffect
		for _, eff := range b1.GetEffects() {
			if d := eff.GetTransport().GetDispatchCommand(); d != nil {
				dc1 = d
			}
		}
		if dc1 == nil {
			t.Fatal("expected initial dispatch")
		}
		// Edit prompt while request 1 is still in flight.
		c.Dispatch(&corev1.Event{NowMs: 1085, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "second"}}}}})
		// Request 1 settles as unknown.
		c.Dispatch(&corev1.Event{
			NowMs: 1090,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
				CommandOutcome: &corev1.CommandOutcomeEvent{RequestId: dc1.RequestId, AttemptId: dc1.AttemptId, Source: corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT, OuterReason: "timeout"},
			}}},
		})
		if req2 := submitReqID(t, c, 1100); req2 == dc1.RequestId {
			t.Fatalf("expected new request ID after in-flight edit + unknown, still got %q", dc1.RequestId)
		}
	})

	t.Run("ignores duplicate submit while busy", func(t *testing.T) {
		busyCases := []struct {
			name        string
			retryFrozen bool
			editText    string
		}{
			{name: "same signature while initial start busy"},
			{name: "changed signature while initial start busy", editText: "changed"},
			{name: "changed signature while frozen retry busy", retryFrozen: true, editText: "changed"},
		}
		for _, tc := range busyCases {
			t.Run(tc.name, func(t *testing.T) {
				var c *Core
				var req1 string
				if tc.retryFrozen {
					c, req1 = setupFrozen(t, false)
					// Start retrying the frozen attempt so both Busy and Frozen are true.
					if retryID := submitReqID(t, c, 1100); retryID != req1 {
						t.Fatalf("precondition: retry got %q, want %q", retryID, req1)
					}
				} else {
					c = New()
					t.Cleanup(c.Close)
					seedOneMachine(t, c)
					c.Dispatch(&corev1.Event{
						NowMs: 1050,
						Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
							SeedDemoWorld: &corev1.SeedDemoWorldEvent{
								RawPrefs:      testrelay.MustRaw(&v1.ProjectPrefs{Schema: 1, Settings: []*v1.ProjectSettings{{Path: projKey, MachineId: "m-1", Agent: v1.Agent_AGENT_CODEX}}}),
								PrefsRevision: 1,
							},
						}}},
					})
					c.Dispatch(&corev1.Event{NowMs: 1060, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: projKey}}}}})
					c.Dispatch(&corev1.Event{NowMs: 1070, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "initial"}}}}})
					req1 = submitReqID(t, c, 1080)
				}
				if tc.editText != "" {
					c.Dispatch(&corev1.Event{NowMs: 1110, Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: tc.editText}}}}})
				}
				draft := c.m.state.NewSessions[projKey]
				if !draft.Busy || draft.ActiveStartRequestID != req1 {
					t.Fatalf("precondition: busy=%v activeReq=%q want true/%q", draft.Busy, draft.ActiveStartRequestID, req1)
				}
				prevSig := draft.SubmittedSig
				prevFrozen := draft.Frozen

				dupBatch := c.Dispatch(&corev1.Event{
					NowMs:  1120,
					Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSubmit{NewSessionSubmit: &corev1.NewSessionSubmitAction{ProjectKey: projKey}}}},
				})
				for _, eff := range dupBatch.GetEffects() {
					if dc := eff.GetTransport().GetDispatchCommand(); dc != nil {
						t.Fatalf("duplicate submit while busy must not dispatch create_session, got reqID=%q", dc.RequestId)
					}
					if r := eff.GetLifecycle().GetRender(); r != nil {
						t.Fatalf("duplicate submit while busy must not mark dirty/render, got %+v", r)
					}
				}
				if !draft.Busy || draft.ActiveStartRequestID != req1 || draft.SubmittedSig != prevSig || draft.Frozen != prevFrozen {
					t.Fatalf("duplicate submit mutated busy draft: busy=%v activeReq=%q sig=%q frozen=%v", draft.Busy, draft.ActiveStartRequestID, draft.SubmittedSig, draft.Frozen)
				}
			})
		}
	})
}

func TestNewSessionSelectModelFieldIsolation(t *testing.T) {
	const projKey = "/Users/alice/app"
	cases := []struct {
		name            string
		steps           []*corev1.NewSessionSelectModelAction
		wantModel       string
		wantEffort      string
		wantStandardCtx bool
	}{
		{
			name: "switching back to default model clears explicit effort",
			steps: []*corev1.NewSessionSelectModelAction{
				{Model: proto.String("claude-opus-4-6")},
				{Effort: proto.String("high")},
				{Model: proto.String("")},
			},
			wantModel:       "",
			wantEffort:      "",
			wantStandardCtx: false,
		},
		{
			name: "switching to another model clears old effort",
			steps: []*corev1.NewSessionSelectModelAction{
				{Model: proto.String("claude-opus-4-6")},
				{Effort: proto.String("max")},
				{Model: proto.String("claude-sonnet-4-6")},
			},
			wantModel:       "claude-sonnet-4-6",
			wantEffort:      "",
			wantStandardCtx: false,
		},
		{
			name: "toggling context window does not lock default effort",
			steps: []*corev1.NewSessionSelectModelAction{
				{Model: proto.String("claude-opus-4-6")},
				{StandardContext: proto.Bool(true)},
			},
			wantModel:       "claude-opus-4-6",
			wantEffort:      "",
			wantStandardCtx: true,
		},
		{
			name: "switching through 200k-only model does not pollute 1M model with standardContext",
			steps: []*corev1.NewSessionSelectModelAction{
				{Model: proto.String("claude-opus-4-6"), StandardContext: proto.Bool(true)},
				{Model: proto.String("claude-haiku-4-5")},
				{Model: proto.String("claude-sonnet-4-6")},
			},
			wantModel:       "claude-sonnet-4-6",
			wantEffort:      "",
			wantStandardCtx: false,
		},
		{
			name: "setting effort on 200k-only model does not set standardContext",
			steps: []*corev1.NewSessionSelectModelAction{
				{Model: proto.String("claude-haiku-4-5")},
				{Effort: proto.String("medium")},
				{Model: proto.String("claude-opus-4-6")},
			},
			wantModel:       "claude-opus-4-6",
			wantEffort:      "",
			wantStandardCtx: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := New()
			defer c.Close()
			seedOneMachine(t, c)
			c.m.state.MachineModels[screens.MachineAgentKey{MachineID: "m-1", Agent: v1.Agent_AGENT_CLAUDE}] = &screens.ModelsCacheEntry{
				Loaded: true,
				Response: &v1.ListModelsResponse{
					DefaultModel: "claude-opus-4-6",
					Models: []*v1.ModelInfo{
						{Slug: "claude-opus-4-6", DisplayName: "Opus 4.6", ContextWindow: 1_000_000, Efforts: []string{"medium", "high", "max"}, DefaultEffort: "high"},
						{Slug: "claude-sonnet-4-6", DisplayName: "Sonnet 4.6", ContextWindow: 1_000_000, Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
						{Slug: "claude-haiku-4-5", DisplayName: "Haiku 4.5", ContextWindow: 200_000, Efforts: []string{"low", "medium"}, DefaultEffort: "medium"},
					},
				},
			}
			c.Dispatch(&corev1.Event{NowMs: 1060, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: projKey}}}}})
			c.Dispatch(&corev1.Event{NowMs: 1065, Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSelectAgent{NewSessionSelectAgent: &corev1.NewSessionSelectAgentAction{Agent: v1.Agent_AGENT_CLAUDE}}}}})
			for i, step := range tc.steps {
				c.Dispatch(&corev1.Event{
					NowMs:  1070 + int64(i)*10,
					Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSelectModel{NewSessionSelectModel: step}}},
				})
			}
			vmResp, err := c.View(&corev1.Screen{Screen: &corev1.Screen_NewSession{NewSession: &corev1.NewSessionScreenRequest{ProjectKey: projKey}}})
			if err != nil {
				t.Fatalf("View: %v", err)
			}
			cfg := vmResp.GetNewSession().GetConfig()
			if cfg.GetModel() != tc.wantModel || cfg.GetEffort() != tc.wantEffort || cfg.GetStandardContext() != tc.wantStandardCtx {
				t.Fatalf("got (model=%q, effort=%q, standardContext=%v), want (%q, %q, %v)",
					cfg.GetModel(), cfg.GetEffort(), cfg.GetStandardContext(), tc.wantModel, tc.wantEffort, tc.wantStandardCtx)
			}
		})
	}
}
