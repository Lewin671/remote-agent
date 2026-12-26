package app

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

func seedDualCLIMachine(t *testing.T, c *Core) {
	t.Helper()
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{
				RandomIds:  []string{"id-1", "id-2", "id-3", "id-4", "id-5", "id-6", "id-7", "id-8", "id-9", "id-10", "id-11", "id-12"},
				UnitFloats: []float64{0.5, 0.5, 0.5, 0.5, 0.5, 0.5},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "dev-1",
					AuthorityDeviceId: "dev-1",
					LeaseEndMs:        1_891_633_600_000,
					TrustedMachineIds: []string{"m-1"},
				},
				Machines: []*corev1.DemoMachine{
					testrelay.DemoMachine("m-1", true, 0, &v1.MachineMeta{
						Hostname:        "MacStudio",
						ProtocolVersion: 19,
						Capabilities: &v1.MachineCapabilities{
							MachineStatus:  true,
							ScheduledTasks: true,
							CliSwitches:    true,
							UsageStats:     true,
						},
						Agents: []*v1.AgentInfo{
							{Agent: v1.Agent_AGENT_CODEX, Version: "0.90.0", Verified: true},
							{Agent: v1.Agent_AGENT_CLAUDE, Version: "2.1.0", Verified: true},
							{Agent: v1.Agent_AGENT_ANTIGRAVITY, Version: "1.4.0", Verified: true},
						},
						Quotas: []*v1.AgentQuota{
							{Agent: v1.Agent_AGENT_CODEX, State: v1.QuotaState_QUOTA_STATE_OK},
							{Agent: v1.Agent_AGENT_CLAUDE, State: v1.QuotaState_QUOTA_STATE_OK},
						},
					}),
				},
				Sessions: []*corev1.DemoSession{
					testrelay.DemoSession("s-1", "m-1", 0, 1_791_633_500_000, 0,
						&v1.Session{Id: "s-1", Cwd: "/Users/me/proj", Agent: v1.Agent_AGENT_CLAUDE, Model: "claude-sonnet-4-6"},
						nil,
					),
				},
			},
		}}},
	})
	startBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_010,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	if legID := testrelay.FindOpenStreamLeg(startBatch.Effects); legID != 0 {
		t.Fatalf("demo mode must not emit OpenStreamEffect on start, got leg %d", legID)
	}
}

func settleUpdateSettings(c *Core, dc *corev1.DispatchCommandEffect, nowMs int64, res *v1.CommandResult, errCode string) *corev1.EffectBatch {
	outerOutcome := "executed"
	outerReason := "ok"
	if res != nil && errCode == "" && res.Reason == "" {
		res.Reason = "ok"
	}
	if errCode != "" {
		outerOutcome = "rejected"
		outerReason = errCode
		if res != nil && res.Reason == "" {
			res.Reason = errCode
		}
	}
	return c.Dispatch(&corev1.Event{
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
				OuterOutcome:      outerOutcome,
				OuterReason:       outerReason,
				RawResult:         testrelay.MustRaw(res),
			},
		}}},
	})
}

func TestCliSwitchesToggleConflictAndDraftFallback(t *testing.T) {
	c := New()
	defer c.Close()
	seedDualCLIMachine(t, c)

	// Open NewSession with Claude selected and user typing a prompt.
	c.Dispatch(&corev1.Event{
		NowMs:  1_791_633_600_050,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: "/Users/me/proj"}}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_055,
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{
			Scope: &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION, Id: "/Users/me/proj"},
			Text:  "unsent draft text",
		}}}},
	})

	// Open MachineSettings and verify CliSwitches visible with 3 CLIs enabled.
	c.Dispatch(&corev1.Event{
		NowMs:  1_791_633_600_060,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineSettingsOpen{MachineSettingsOpen: &corev1.MachineSettingsOpenEvent{MachineId: "m-1"}}}},
	})
	msVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_MachineSettings{MachineSettings: &corev1.MachineSettingsScreenRequest{MachineId: "m-1"}}})
	if err != nil {
		t.Fatalf("view machine settings: %v", err)
	}
	ms := msVM.GetMachineSettings()
	if len(ms.GetCliVersions()) != 3 || !ms.GetCliVersions()[0].GetCanToggle() {
		t.Fatalf("expected 3 toggleable versions, got %+v", ms.GetCliVersions())
	}

	// Toggle Claude OFF -> optimistic saving -> settled.
	tBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_070,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ToggleMachineAgent{
			ToggleMachineAgent: &corev1.ToggleMachineAgentEvent{
				MachineId: "m-1",
				Agent:     v1.Agent_AGENT_CLAUDE,
				Enabled:   false,
			},
		}}},
	})
	var dc *corev1.DispatchCommandEffect
	var toggleReq *v1.UpdateSettingsRequest
	for _, eff := range tBatch.Effects {
		if eff.GetTransport().GetDispatchCommand() != nil {
			var cmd v1.Command
			if err := proto.Unmarshal(eff.GetTransport().GetDispatchCommand().CommandBytes, &cmd); err == nil && cmd.GetUpdateSettings() != nil {
				dc = eff.GetTransport().GetDispatchCommand()
				toggleReq = cmd.GetUpdateSettings()
			}
		}
	}
	if dc == nil || toggleReq == nil {
		t.Fatal("expected UpdateSettings DispatchCommand for ToggleMachineAgent")
	}
	if toggleReq.Settings != nil || toggleReq.ToggleAgent == nil || toggleReq.ToggleEnabled == nil || *toggleReq.ToggleAgent != v1.Agent_AGENT_CLAUDE || *toggleReq.ToggleEnabled {
		t.Fatalf("expected atomic ToggleMachineAgent request with nil Settings, got %+v", toggleReq)
	}
	settleUpdateSettings(c, dc, 1_791_633_600_080, &v1.CommandResult{
		Outcome:         "executed",
		ResultAvailable: true,
		Kind: &v1.CommandResult_UpdateSettings{
			UpdateSettings: &v1.UpdateSettingsResponse{
				Settings: &v1.DaemonSettings{
					Revision:       2,
					DisabledAgents: []v1.Agent{v1.Agent_AGENT_CLAUDE},
				},
			},
		},
	}, "")

	// Stale MachineUpdated snapshot with lower SettingsRevision must not revert disabled Claude.
	staleM := testrelay.DemoMachine("m-1", true, 0, &v1.MachineMeta{
		Hostname:         "MacStudio",
		ProtocolVersion:  19,
		SettingsRevision: 1,
		Capabilities:     &v1.MachineCapabilities{CliSwitches: true, UsageStats: true},
		Agents: []*v1.AgentInfo{
			{Agent: v1.Agent_AGENT_CODEX, Version: "0.90.0", Verified: true},
			{Agent: v1.Agent_AGENT_CLAUDE, Version: "2.1.0", Verified: true},
			{Agent: v1.Agent_AGENT_ANTIGRAVITY, Version: "1.4.0", Verified: true},
		},
	})
	c.Dispatch(&corev1.Event{
		NowMs:  1_791_633_600_085,
		Domain: testrelay.DemoMachineEvent(staleM),
	})

	// Mid-draft NewSession preserves prompt text and surfaces NOTICE_KIND_AGENT_DISABLED_FALLBACK.
	nsVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_NewSession{NewSession: &corev1.NewSessionScreenRequest{ProjectKey: "/Users/me/proj"}}})
	if err != nil {
		t.Fatalf("view new session: %v", err)
	}
	ns := nsVM.GetNewSession()
	if ns.GetPrompt() != "unsent draft text" {
		t.Fatalf("expected preserved draft prompt, got %q", ns.GetPrompt())
	}
	if ns.GetConfig().GetAgent() == v1.Agent_AGENT_CLAUDE {
		t.Fatal("expected disabled Claude excluded from NewSession active config")
	}
	var hasDisabledNotice bool
	for _, n := range ns.GetNotices() {
		if n.Kind == corev1.NoticeKind_NOTICE_KIND_AGENT_DISABLED_FALLBACK &&
			n.Action == corev1.NoticeActionKind_NOTICE_ACTION_KIND_ENABLE_AGENT &&
			n.TargetAgent == v1.Agent_AGENT_CLAUDE {
			hasDisabledNotice = true
		}
	}
	if !hasDisabledNotice {
		t.Fatalf("expected NOTICE_KIND_AGENT_DISABLED_FALLBACK with TargetAgent=AGENT_CLAUDE in notices, got %+v", ns.GetNotices())
	}

	// Quota screen excludes disabled Claude.
	qVM, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Quota{Quota: &corev1.QuotaScreenRequest{MachineId: "m-1"}}})
	for _, sec := range qVM.GetQuota().GetSections() {
		if sec.Agent == v1.Agent_AGENT_CLAUDE {
			t.Fatal("expected disabled Claude excluded from Quota sections")
		}
	}

	// Simulate concurrent toggle conflict on Antigravity -> shows conflict banner & requests GetSettings.
	cBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_090,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ToggleMachineAgent{
			ToggleMachineAgent: &corev1.ToggleMachineAgentEvent{
				MachineId: "m-1",
				Agent:     v1.Agent_AGENT_ANTIGRAVITY,
				Enabled:   false,
			},
		}}},
	})
	var dc2 *corev1.DispatchCommandEffect
	for _, eff := range cBatch.Effects {
		if eff.GetTransport().GetDispatchCommand() != nil {
			var cmd v1.Command
			if err := proto.Unmarshal(eff.GetTransport().GetDispatchCommand().CommandBytes, &cmd); err == nil && cmd.GetUpdateSettings() != nil {
				dc2 = eff.GetTransport().GetDispatchCommand()
			}
		}
	}
	if dc2 == nil {
		t.Fatal("expected second UpdateSettings dispatch")
	}
	rBatch := settleUpdateSettings(c, dc2, 1_791_633_600_100, &v1.CommandResult{
		Outcome:   "rejected",
		ErrorCode: "failed_precondition",
		Reason:    "cannot_disable_last_agent",
	}, "cannot_disable_last_agent")
	var gotRefresh bool
	for _, eff := range rBatch.Effects {
		if eff.GetTransport().GetDispatchCommand() != nil {
			var cmd v1.Command
			if err := proto.Unmarshal(eff.GetTransport().GetDispatchCommand().CommandBytes, &cmd); err == nil && cmd.GetGetSettings() != nil {
				gotRefresh = true
			}
		}
	}
	if !gotRefresh {
		t.Fatal("expected GetSettings resync dispatch on toggle conflict")
	}
	msVM2, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_MachineSettings{MachineSettings: &corev1.MachineSettingsScreenRequest{MachineId: "m-1"}}})
	if ms := msVM2.GetMachineSettings(); ms.GetCliSwitchesBanner().GetKey() != text.KeySettingsCliSwitchesConflict || ms.GetCliSwitchesBannerIsError() {
		t.Fatalf("expected the conflict, and not as an error, on MachineSettings, got %v", ms.GetCliSwitchesBanner())
	}

	// Simulate daemon reporting only Codex left enabled (Claude + Antigravity disabled):
	// Codex row must report LockedLastEnabled=true, and trying to toggle it OFF locally must be ignored.
	onlyCodexM := testrelay.DemoMachine("m-1", true, 0, &v1.MachineMeta{
		Hostname:         "MacStudio",
		ProtocolVersion:  19,
		SettingsRevision: 5,
		DisabledAgents:   []v1.Agent{v1.Agent_AGENT_CLAUDE, v1.Agent_AGENT_ANTIGRAVITY},
		Capabilities: &v1.MachineCapabilities{
			MachineStatus:  true,
			ScheduledTasks: true,
			CliSwitches:    true,
			UsageStats:     true,
		},
		Agents: []*v1.AgentInfo{
			{Agent: v1.Agent_AGENT_CODEX, Version: "0.90.0", Verified: true},
			{Agent: v1.Agent_AGENT_CLAUDE, Version: "2.1.0", Verified: true},
			{Agent: v1.Agent_AGENT_ANTIGRAVITY, Version: "1.4.0", Verified: true},
		},
	})
	c.Dispatch(&corev1.Event{
		NowMs:  1_791_633_600_110,
		Domain: testrelay.DemoMachineEvent(onlyCodexM),
	})
	msVM3, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_MachineSettings{MachineSettings: &corev1.MachineSettingsScreenRequest{MachineId: "m-1"}}})
	var codexLocked bool
	for _, cv := range msVM3.GetMachineSettings().GetCliVersions() {
		if cv.Agent == v1.Agent_AGENT_CODEX && cv.LockedLastEnabled && cv.Enabled {
			codexLocked = true
		}
	}
	if !codexLocked {
		t.Fatalf("expected Codex LockedLastEnabled=true when other CLIs disabled, got %+v", msVM3.GetMachineSettings().GetCliVersions())
	}
	lastBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_120,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ToggleMachineAgent{
			ToggleMachineAgent: &corev1.ToggleMachineAgentEvent{
				MachineId: "m-1",
				Agent:     v1.Agent_AGENT_CODEX,
				Enabled:   false,
			},
		}}},
	})
	for _, eff := range lastBatch.Effects {
		if eff.GetTransport().GetDispatchCommand() != nil {
			t.Fatal("expected last-CLI guard to prevent UpdateSettings dispatch when only 1 enabled CLI remains")
		}
	}
}

func TestUsageScreenFetchCacheWriteAndSessionEntry(t *testing.T) {
	c := New()
	defer c.Close()
	seedDualCLIMachine(t, c)

	// Open Usage screen -> submits GetUsageStats.
	uBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_050,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{
				MachineId: "m-1",
				Preset:    v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
			},
		}}},
	})
	var dc *corev1.DispatchCommandEffect
	for _, eff := range uBatch.Effects {
		if eff.GetTransport().GetDispatchCommand() != nil {
			var cmd v1.Command
			if err := proto.Unmarshal(eff.GetTransport().GetDispatchCommand().CommandBytes, &cmd); err == nil && cmd.GetGetUsageStats() != nil {
				dc = eff.GetTransport().GetDispatchCommand()
			}
		}
	}
	if dc == nil {
		t.Fatal("expected GetUsageStats DispatchCommand")
	}

	sBatch := settleUpdateSettings(c, dc, 1_791_633_600_060, &v1.CommandResult{
		Outcome:         "executed",
		ResultAvailable: true,
		Kind: &v1.CommandResult_UsageStats{
			UsageStats: &v1.UsageStatsResponse{
				Preset:        v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
				Granularity:   v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_DAY,
				GeneratedAtMs: 1_791_633_600_055,
				Sources: []*v1.UsageAgentSource{
					{Agent: v1.Agent_AGENT_CLAUDE, State: v1.UsageSourceState_USAGE_SOURCE_STATE_OK},
					{Agent: v1.Agent_AGENT_ANTIGRAVITY, State: v1.UsageSourceState_USAGE_SOURCE_STATE_UNAVAILABLE},
				},
				Series: []*v1.UsageSeries{
					{
						Agent:               v1.Agent_AGENT_CLAUDE,
						Model:               "claude-sonnet-4-6",
						CacheWriteSupported: true,
						Current: &v1.UsagePeriodSummary{
							UncachedInputTokens: 100_000,
							CacheReadTokens:     900_000,
							CacheWriteTokens:    200_000,
							OutputTokens:        80_000,
							UsageRequestCount:   10,
							SpeedRequestCount:   2,
							HasCacheHitRate:     true,
							CacheHitRate:        0.75,
							HasSpeed:            true,
							SpeedP50:            92,
							Recent10SpeedCount:  2,
							Recent10SpeedP50:    92,
						},
					},
				},
			},
		},
	}, "")

	var hasCacheWrite bool
	for _, eff := range sBatch.Effects {
		if eff.GetStorage().GetUsageCacheWrite() != nil && eff.GetStorage().GetUsageCacheWrite().MachineId == "m-1" {
			hasCacheWrite = true
		}
	}
	if !hasCacheWrite {
		t.Fatal("expected UsageCacheWriteEffect on 7d GetUsageStats settle")
	}

	uVM, err := c.View(&corev1.Screen{
		Screen: &corev1.Screen_Usage{
			Usage: &corev1.UsageScreenRequest{
				MachineId:  "m-1",
				Preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
				FocusAgent: v1.Agent_AGENT_CLAUDE,
				FocusModel: "claude-sonnet-4-6",
			},
		},
	})
	if err != nil {
		t.Fatalf("View(Usage): %v", err)
	}
	u := uVM.GetUsage()
	if !u.GetHasAnyUsage() || len(u.GetRows()) != 1 || !u.GetHero().GetHasSelectedModel() || u.GetUnsupportedFootnote() == nil {
		t.Fatalf("unexpected UsageViewModel: hasUsage=%v rows=%d sel=%v footnote=%v", u.GetHasAnyUsage(), len(u.GetRows()), u.GetHero().GetHasSelectedModel(), u.GetUnsupportedFootnote())
	}

	// Verify Session Settings UsageEntry picks up cached summary.
	sessVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-1"}}})
	if err != nil {
		t.Fatalf("View(Session): %v", err)
	}
	ue := sessVM.GetSession().GetActions().GetUsageEntry()
	if ue == nil || !ue.GetVisible() || !ue.GetSupported() || ue.GetValueText().GetLiteral() != "128万" || ue.GetSubtitle().GetKey() != "usage.entry_few_samples" {
		t.Fatalf("unexpected Session UsageEntry: %+v", ue)
	}
}

func TestUsageOfflineCacheAndMachineStatus30dFallback(t *testing.T) {
	c := New()
	defer c.Close()
	seedDualCLIMachine(t, c)

	// Mark machine offline and inject 7d empty + 30d non-empty cache via UsageCacheLoadedEvent.
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_050,
		Domain: testrelay.DemoMachineEvent(testrelay.DemoMachine("m-1", false, 0, &v1.MachineMeta{
			Hostname:        "MacStudio",
			ProtocolVersion: 19,
			Capabilities: &v1.MachineCapabilities{
				MachineStatus: true,
				CliSwitches:   true,
				UsageStats:    true,
			},
			Agents: []*v1.AgentInfo{
				{Agent: v1.Agent_AGENT_CODEX, Version: "0.90.0", Verified: true},
				{Agent: v1.Agent_AGENT_CLAUDE, Version: "2.1.0", Verified: true},
			},
		})),
	})

	raw7d := mustMarshal((&v1.UsageStatsResponse{
		Preset:        v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
		GeneratedAtMs: 1_791_633_000_000,
	}))
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_060,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageCacheLoaded{
			UsageCacheLoaded: &corev1.UsageCacheLoadedEvent{
				MachineId:   "m-1",
				Preset:      v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
				RawSnapshot: raw7d,
			},
		}}},
	})
	raw30d := mustMarshal((&v1.UsageStatsResponse{
		Preset:        v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS,
		GeneratedAtMs: 1_791_633_100_000,
		Series: []*v1.UsageSeries{
			{
				Agent: v1.Agent_AGENT_CODEX,
				Model: "gpt-5.4",
				Current: &v1.UsagePeriodSummary{
					UncachedInputTokens: 200_000,
					OutputTokens:        50_000,
					UsageRequestCount:   5,
					SpeedRequestCount:   4,
					HasCacheHitRate:     true,
					CacheHitRate:        0.5,
					HasSpeed:            true,
					SpeedP50:            70,
				},
			},
		},
	}))
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_070,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageCacheLoaded{
			UsageCacheLoaded: &corev1.UsageCacheLoadedEvent{
				MachineId:   "m-1",
				Preset:      v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS,
				RawSnapshot: raw30d,
			},
		}}},
	})

	msVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_MachineStatus{MachineStatus: &corev1.MachineStatusScreenRequest{MachineId: "m-1"}}})
	if err != nil {
		t.Fatalf("View(MachineStatus): %v", err)
	}
	mu := msVM.GetMachineStatus().GetModelUsage()
	if mu == nil || !mu.GetSupported() || mu.GetWindowLabel().GetKey() != text.KeyUsageEntryLast30D || !mu.GetCachedOffline() || !mu.GetHasData() || len(mu.GetRows()) != 1 {
		t.Fatalf("unexpected MachineStatus ModelUsage preview: %+v", mu)
	}

	uVM, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1", Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS}}})
	u := uVM.GetUsage()
	if !u.GetCachedOffline() || len(u.GetBanners()) == 0 || u.GetBanners()[0].GetKind() != corev1.UsageBannerKind_USAGE_BANNER_KIND_OFFLINE_CACHED || len(u.GetRows()) != 1 {
		t.Fatalf("unexpected offline UsageViewModel: offline=%v banners=%+v rows=%d", u.GetCachedOffline(), u.GetBanners(), len(u.GetRows()))
	}
}

func TestAntigravityUsageWithoutSpeedInUsageMachineAndSession(t *testing.T) {
	c := New()
	defer c.Close()
	seedDualCLIMachine(t, c)

	// Switch session s-1 to Antigravity gemini-4-hydrogen (matching normalized transcript model).
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_045,
		Domain: testrelay.DemoSessionEvent(testrelay.DemoSession("s-1", "m-1", 0, 1_791_633_500_100, 0,
			&v1.Session{Id: "s-1", Cwd: "/Users/me/proj", Agent: v1.Agent_AGENT_ANTIGRAVITY, Model: "gemini-4-hydrogen"},
			nil,
		)),
	})

	// Before any snapshot arrives, Usage view must not hardcode Antigravity as unavailable.
	preVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1"}}})
	if err != nil {
		t.Fatalf("View(Usage before snapshot): %v", err)
	}
	if preVM.GetUsage().GetUnsupportedFootnote() != nil {
		t.Fatalf("expected no hardcoded unsupported footnote before snapshot, got %+v", preVM.GetUsage().GetUnsupportedFootnote())
	}

	uBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_050,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{
				MachineId: "m-1",
				Preset:    v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
			},
		}}},
	})
	var dc *corev1.DispatchCommandEffect
	for _, eff := range uBatch.Effects {
		if eff.GetTransport().GetDispatchCommand() != nil {
			var cmd v1.Command
			if err := proto.Unmarshal(eff.GetTransport().GetDispatchCommand().CommandBytes, &cmd); err == nil && cmd.GetGetUsageStats() != nil {
				dc = eff.GetTransport().GetDispatchCommand()
			}
		}
	}
	if dc == nil {
		t.Fatal("expected GetUsageStats DispatchCommand")
	}

	settleUpdateSettings(c, dc, 1_791_633_600_060, &v1.CommandResult{
		Outcome:         "executed",
		ResultAvailable: true,
		Kind: &v1.CommandResult_UsageStats{
			UsageStats: &v1.UsageStatsResponse{
				Preset:        v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
				Granularity:   v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_DAY,
				GeneratedAtMs: 1_791_633_600_055,
				Sources: []*v1.UsageAgentSource{
					{Agent: v1.Agent_AGENT_ANTIGRAVITY, State: v1.UsageSourceState_USAGE_SOURCE_STATE_OK},
				},
				Series: []*v1.UsageSeries{
					{
						Agent:               v1.Agent_AGENT_ANTIGRAVITY,
						Model:               "gemini-4-hydrogen",
						CacheWriteSupported: false,
						Current: &v1.UsagePeriodSummary{
							UncachedInputTokens: 30_000,
							CacheReadTokens:     70_000,
							CacheWriteTokens:    0,
							OutputTokens:        10_000,
							UsageRequestCount:   5,
							SpeedRequestCount:   0,
							HasCacheHitRate:     true,
							CacheHitRate:        0.7,
							HasSpeed:            false,
							HasTtft:             false,
						},
					},
				},
			},
		},
	}, "")

	uVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1", Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS}}})
	if err != nil {
		t.Fatalf("View(Usage): %v", err)
	}
	u := uVM.GetUsage()
	if !u.GetHasAnyUsage() || u.GetOutputSpeedStrip().GetHasValue() || u.GetRows()[0].GetHasSpeed() || u.GetUnsupportedFootnote() != nil || len(u.GetRows()) != 1 {
		t.Fatalf("unexpected Antigravity UsageViewModel: hasUsage=%v stripHasSpeed=%v rowHasSpeed=%v unavail=%+v len=%d", u.GetHasAnyUsage(), u.GetOutputSpeedStrip().GetHasValue(), u.GetRows()[0].GetHasSpeed(), u.GetUnsupportedFootnote(), len(u.GetRows()))
	}
	if u.GetEmptyKind() != corev1.UsageEmptyKind_USAGE_EMPTY_KIND_NONE || u.GetHero().GetTotalTokensText().GetLiteral() != "11万" {
		t.Fatalf("unexpected formatted UsageViewModel hero/empty: empty=%v tok=%+v", u.GetEmptyKind(), u.GetHero().GetTotalTokensText())
	}
	if u.GetHero().GetSublineText() == nil || u.GetChartsA11YLabel().GetKey() != "usage.charts_a11y" || u.GetRows()[0].GetCacheHitText().GetLiteral() == "" {
		t.Fatalf("expected formatted subline/a11y/row cache hit on UsageViewModel")
	}

	msVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_MachineStatus{MachineStatus: &corev1.MachineStatusScreenRequest{MachineId: "m-1"}}})
	if err != nil {
		t.Fatalf("View(MachineStatus): %v", err)
	}
	mu := msVM.GetMachineStatus().GetModelUsage()
	if mu == nil || !mu.GetHasData() || mu.GetUnsupportedFootnote() != nil || len(mu.GetRows()) != 1 || mu.GetRows()[0].GetHasSpeed() {
		t.Fatalf("unexpected Antigravity MachineStatus preview: %+v", mu)
	}
	if mu.GetRows()[0].GetTotalTokensText().GetLiteral() != "11万" {
		t.Fatalf("expected zh-CN MachineStatus row tokens 11万, got %+v", mu.GetRows()[0].GetTotalTokensText())
	}

	msetVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_MachineSettings{MachineSettings: &corev1.MachineSettingsScreenRequest{MachineId: "m-1"}}})
	if err != nil {
		t.Fatalf("View(MachineSettings): %v", err)
	}
	if msetVM.GetMachineSettings().GetUsageTokensText().GetLiteral() != "11万" {
		t.Fatalf("expected zh-CN MachineSettings usage tokens 11万, got %+v", msetVM.GetMachineSettings().GetUsageTokensText())
	}

	sessVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-1"}}})
	if err != nil {
		t.Fatalf("View(Session): %v", err)
	}
	ue := sessVM.GetSession().GetActions().GetUsageEntry()
	if ue == nil || !ue.GetVisible() || !ue.GetSupported() || ue.GetValueText().GetLiteral() != "11万" || ue.GetSubtitle().GetKey() != "usage.entry_no_speed" {
		t.Fatalf("unexpected formatted Session UsageEntry: %+v", ue)
	}

	// Sending the default locale "zh-CN" on startup is a no-op (no redundant RenderEffect).
	noopBatch := c.Dispatch(&corev1.Event{
		NowMs:  1_791_633_600_070,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_LocaleChanged{LocaleChanged: &corev1.LocaleChangedEvent{UiLocale: "zh-CN"}}}},
	})
	for _, eff := range noopBatch.Effects {
		if eff.GetLifecycle().GetRender() != nil {
			t.Fatalf("expected no RenderEffect when locale stays zh-CN, got %+v", eff.GetLifecycle().GetRender())
		}
	}

	// Switching between language families refreshes Usage/MachineStatus/MachineSettings/Session,
	// while equivalent region/script variants (e.g. "en" -> "en-US", "zh-CN" -> "zh-Hans") are no-ops.
	enSteps := []struct {
		locale     string
		wantRender bool
		wantTokens string
	}{
		{"zh-Hans", false, "11万"},
		{"en", true, "110k"},
		{"en", false, "110k"},
		{"en-US", false, "110k"},
		{"zh-CN", true, "11万"},
		{"en-US", true, "110k"},
		{"", true, "11万"},
	}
	for i, tc := range enSteps {
		batch := c.Dispatch(&corev1.Event{
			NowMs:  1_791_633_600_080 + int64(i)*10,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_LocaleChanged{LocaleChanged: &corev1.LocaleChangedEvent{UiLocale: tc.locale}}}},
		})
		var rendered []corev1.ScreenTarget
		for _, eff := range batch.Effects {
			if r := eff.GetLifecycle().GetRender(); r != nil {
				rendered = append(rendered, r.Screens...)
			}
		}
		if tc.wantRender {
			for _, wantTarget := range []corev1.ScreenTarget{
				corev1.ScreenTarget_SCREEN_TARGET_USAGE,
				corev1.ScreenTarget_SCREEN_TARGET_MACHINE_STATUS,
				corev1.ScreenTarget_SCREEN_TARGET_MACHINE_SETTINGS,
				corev1.ScreenTarget_SCREEN_TARGET_SESSION,
			} {
				found := false
				for _, got := range rendered {
					if got == wantTarget {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("step %d (locale=%q): missing render target %v in %v", i, tc.locale, wantTarget, rendered)
				}
			}
		} else if len(rendered) != 0 {
			t.Fatalf("step %d (locale=%q): expected no render targets, got %v", i, tc.locale, rendered)
		}

		u2, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1", Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS}}})
		if got := u2.GetUsage().GetHero().GetTotalTokensText().GetLiteral(); got != tc.wantTokens {
			t.Fatalf("step %d (locale=%q): Usage hero tokens = %q, want %q", i, tc.locale, got, tc.wantTokens)
		}
		ms2, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_MachineStatus{MachineStatus: &corev1.MachineStatusScreenRequest{MachineId: "m-1"}}})
		if got := ms2.GetMachineStatus().GetModelUsage().GetRows()[0].GetTotalTokensText().GetLiteral(); got != tc.wantTokens {
			t.Fatalf("step %d (locale=%q): MachineStatus row tokens = %q, want %q", i, tc.locale, got, tc.wantTokens)
		}
		mset2, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_MachineSettings{MachineSettings: &corev1.MachineSettingsScreenRequest{MachineId: "m-1"}}})
		if got := mset2.GetMachineSettings().GetUsageTokensText().GetLiteral(); got != tc.wantTokens {
			t.Fatalf("step %d (locale=%q): MachineSettings usage tokens = %q, want %q", i, tc.locale, got, tc.wantTokens)
		}
		sess2, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: "s-1"}}})
		if got := sess2.GetSession().GetActions().GetUsageEntry().GetValueText().GetLiteral(); got != tc.wantTokens {
			t.Fatalf("step %d (locale=%q): Session usage entry tokens = %q, want %q", i, tc.locale, got, tc.wantTokens)
		}
	}
}

func TestMachineSettingsOpenPrefetchesAllAgentsAndUsage(t *testing.T) {
	c := New()
	defer c.Close()
	seedDualCLIMachine(t, c)

	batch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_050,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineSettingsOpen{
			MachineSettingsOpen: &corev1.MachineSettingsOpenEvent{MachineId: "m-1"},
		}}},
	})

	listModelsAgents := map[v1.Agent]bool{}
	var gotSettings, gotUsage7d bool
	for _, eff := range batch.Effects {
		dc := eff.GetTransport().GetDispatchCommand()
		if dc == nil {
			continue
		}
		var cmd v1.Command
		if err := proto.Unmarshal(dc.CommandBytes, &cmd); err != nil {
			t.Fatalf("unmarshal command: %v", err)
		}
		if lm := cmd.GetListModels(); lm != nil {
			listModelsAgents[lm.Agent] = true
		}
		if cmd.GetGetSettings() != nil {
			gotSettings = true
		}
		if u := cmd.GetGetUsageStats(); u != nil && u.Preset == v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS {
			gotUsage7d = true
		}
	}
	for _, ag := range []v1.Agent{v1.Agent_AGENT_CODEX, v1.Agent_AGENT_CLAUDE, v1.Agent_AGENT_ANTIGRAVITY} {
		if !listModelsAgents[ag] {
			t.Fatalf("expected MachineSettingsOpen to prefetch ListModels for %v, got %+v", ag, listModelsAgents)
		}
	}
	if !gotSettings || !gotUsage7d {
		t.Fatalf("expected GetSettings (%v) and 7d GetUsageStats (%v)", gotSettings, gotUsage7d)
	}
}

func TestUpdateMachineAgentDefaultsClearsEffortOnModelChangeWithoutEffort(t *testing.T) {
	c := New()
	defer c.Close()
	seedDualCLIMachine(t, c)
	openBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_050,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineSettingsOpen{
			MachineSettingsOpen: &corev1.MachineSettingsOpenEvent{MachineId: "m-1"},
		}}},
	})
	var getDC *corev1.DispatchCommandEffect
	for _, eff := range openBatch.Effects {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil {
			var cmd v1.Command
			if err := proto.Unmarshal(dc.CommandBytes, &cmd); err == nil && cmd.GetGetSettings() != nil {
				getDC = dc
			}
		}
	}
	if getDC == nil {
		t.Fatal("expected GetSettings dispatch")
	}
	settleUpdateSettings(c, getDC, 1_791_633_600_055, &v1.CommandResult{
		Outcome:         "executed",
		ResultAvailable: true,
		Kind: &v1.CommandResult_GetSettings{
			GetSettings: &v1.GetSettingsResponse{
				Settings: &v1.DaemonSettings{
					DefaultModel:  "gpt-5",
					DefaultEffort: "high",
				},
			},
		},
	}, "")

	modelB := "gpt-5-mini"
	batch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_060,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateMachineAgentDefaults{
			UpdateMachineAgentDefaults: &corev1.UpdateMachineAgentDefaultsEvent{
				MachineId: "m-1",
				Agent:     v1.Agent_AGENT_CODEX,
				Model:     &modelB,
			},
		}}},
	})
	var updated *v1.DaemonSettings
	for _, eff := range batch.Effects {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil {
			var cmd v1.Command
			if err := proto.Unmarshal(dc.CommandBytes, &cmd); err == nil && cmd.GetUpdateSettings() != nil {
				updated = cmd.GetUpdateSettings().GetSettings()
			}
		}
	}
	if updated == nil {
		t.Fatalf("expected UpdateSettings command")
	}
	if got := updated.GetDefaultModel(); got != modelB {
		t.Fatalf("expected model %q, got %q", modelB, got)
	}
	if got := updated.GetDefaultEffort(); got != "" {
		t.Fatalf("expected stale effort cleared when model switches without effort, got %q", got)
	}
}

func TestUsageScreenSortSeriesToggleAndScrubEvents(t *testing.T) {
	c := New()
	defer c.Close()
	seedDualCLIMachine(t, c)

	bOpen := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_050,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{
				MachineId:  "m-1",
				Preset:     v1.UsageRangePreset_USAGE_RANGE_PRESET_TODAY,
				ApplyFocus: true,
			},
		}}},
	})
	var dc *corev1.DispatchCommandEffect
	for _, eff := range bOpen.Effects {
		if eff.GetTransport().GetDispatchCommand() != nil {
			var cmd v1.Command
			if err := proto.Unmarshal(eff.GetTransport().GetDispatchCommand().CommandBytes, &cmd); err == nil && cmd.GetGetUsageStats() != nil {
				dc = eff.GetTransport().GetDispatchCommand()
			}
		}
	}
	if dc == nil {
		t.Fatal("expected GetUsageStats dispatch")
	}
	settleUpdateSettings(c, dc, 1_791_633_600_060, &v1.CommandResult{
		Outcome:         "executed",
		ResultAvailable: true,
		Kind: &v1.CommandResult_UsageStats{
			UsageStats: &v1.UsageStatsResponse{
				Preset:      v1.UsageRangePreset_USAGE_RANGE_PRESET_TODAY,
				Granularity: v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_HOUR,
				StartMs:     1_791_590_400_000,
				EndMs:       1_791_676_800_000,
				Series: []*v1.UsageSeries{
					{
						Agent: v1.Agent_AGENT_CLAUDE,
						Model: "claude-opus-4-6",
						Current: &v1.UsagePeriodSummary{
							UncachedInputTokens: 200_000,
							OutputTokens:        50_000,
							UsageRequestCount:   10,
							SpeedRequestCount:   10,
							HasSpeed:            true,
							SpeedP50:            50,
							HasTtft:             true,
							TtftP50Ms:           1200,
						},
						Buckets: []*v1.UsageBucketPoint{
							{StartMs: 1_791_590_400_000, EndMs: 1_791_594_000_000, UncachedInputTokens: 150_000, OutputTokens: 30_000, UsageRequestCount: 6, SpeedRequestCount: 6, SpeedP50: 48, TtftP50Ms: 1300},
							{StartMs: 1_791_594_000_000, EndMs: 1_791_597_600_000, UncachedInputTokens: 50_000, OutputTokens: 20_000, UsageRequestCount: 4, SpeedRequestCount: 4, SpeedP50: 54, TtftP50Ms: 1100},
						},
					},
					{
						Agent: v1.Agent_AGENT_CODEX,
						Model: "gpt-5.4",
						Current: &v1.UsagePeriodSummary{
							UncachedInputTokens: 100_000,
							OutputTokens:        20_000,
							UsageRequestCount:   5,
							SpeedRequestCount:   5,
							HasSpeed:            true,
							SpeedP50:            120,
							HasTtft:             true,
							TtftP50Ms:           400,
						},
						Previous: &v1.UsagePeriodSummary{UncachedInputTokens: 60_000, UsageRequestCount: 5},
						Buckets: []*v1.UsageBucketPoint{
							{StartMs: 1_791_590_400_000, EndMs: 1_791_594_000_000, UncachedInputTokens: 100_000, OutputTokens: 20_000, UsageRequestCount: 5, SpeedRequestCount: 5, SpeedP50: 120, TtftP50Ms: 400},
							{StartMs: 1_791_594_000_000, EndMs: 1_791_597_600_000},
						},
					},
				},
			},
		},
	}, "")

	// Sort by Speed desc -> Codex first.
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_070,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenSelectSort{
			UsageScreenSelectSort: &corev1.UsageScreenSelectSortEvent{
				MachineId: "m-1",
				SortBy:    corev1.UsageSortColumn_USAGE_SORT_COLUMN_SPEED,
			},
		}}},
	})
	vm1, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1", Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_TODAY}}})
	if vm1.GetUsage().GetSortBy() != corev1.UsageSortColumn_USAGE_SORT_COLUMN_SPEED || vm1.GetUsage().GetRows()[0].GetModel() != "gpt-5.4" {
		t.Fatalf("expected speed sort with gpt-5.4 first, got %+v", vm1.GetUsage().GetRows())
	}

	// Select Codex series -> Hero switches to Codex.
	codexKey := vm1.GetUsage().GetRows()[0].GetSeriesKey()
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_080,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenSelectSeries{
			UsageScreenSelectSeries: &corev1.UsageScreenSelectSeriesEvent{
				MachineId: "m-1",
				SeriesKey: codexKey,
				Toggle:    true,
			},
		}}},
	})
	vm2, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1", Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_TODAY}}})
	if !vm2.GetUsage().GetHero().GetHasSelectedModel() || vm2.GetUsage().GetHero().GetSelectedModel() != "gpt-5.4" || vm2.GetUsage().GetHero().GetTotalTokens() != 120_000 {
		t.Fatalf("expected selected gpt-5.4 hero, got %+v", vm2.GetUsage().GetHero())
	}
	// What it took and how that compares are two texts: a narrow screen puts one under the other.
	hero := vm2.GetUsage().GetHero()
	took, compared := hero.GetSublineText().GetJoin(), hero.GetDeltaText().GetJoin()
	if len(took) != 2 || took[0].GetKey() != "usage.hero_reqs" || took[1].GetKey() != "usage.hero_share" {
		t.Fatalf("subline of the selected model = %v", hero.GetSublineText())
	}
	if len(compared) != 2 || compared[0].GetLiteral() != "▲100%" || compared[1].GetKey() != "usage.vs_yesterday" {
		t.Fatalf("delta of the selected model = %v", hero.GetDeltaText())
	}

	// Scrub bucket 0, then clear scrub.
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_090,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenScrub{
			UsageScreenScrub: &corev1.UsageScreenScrubEvent{
				MachineId:   "m-1",
				BucketIndex: 0,
			},
		}}},
	})
	vm3, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1", Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_TODAY}}})
	if !vm3.GetUsage().GetHero().GetScrubbing() || vm3.GetUsage().GetHero().GetTotalTokens() != 120_000 || vm3.GetUsage().GetOutputSpeedStrip().GetCurrentValue() != 120 {
		t.Fatalf("unexpected scrub state: hero=%+v speed=%+v", vm3.GetUsage().GetHero(), vm3.GetUsage().GetOutputSpeedStrip())
	}
	if h := vm3.GetUsage().GetHero(); h.GetSublineText() != nil || h.GetDeltaText() != nil {
		t.Fatalf("under a finger the hero still says %v %v of the period", h.GetSublineText(), h.GetDeltaText())
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_100,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenScrub{
			UsageScreenScrub: &corev1.UsageScreenScrubEvent{
				MachineId: "m-1",
				Clear:     true,
			},
		}}},
	})

	// Toggle same series again -> clears selection back to All.
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_110,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenSelectSeries{
			UsageScreenSelectSeries: &corev1.UsageScreenSelectSeriesEvent{
				MachineId: "m-1",
				SeriesKey: codexKey,
				Toggle:    true,
			},
		}}},
	})
	vm4, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1", Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_TODAY}}})
	if vm4.GetUsage().GetHero().GetHasSelectedModel() || vm4.GetUsage().GetHero().GetTotalTokens() != 370_000 {
		t.Fatalf("expected toggle off back to all models, got %+v", vm4.GetUsage().GetHero())
	}
}

func makeTestDayStarts(todayStartMs int64, dayHistory int, dstAdjust map[int]int64) []int64 {
	// Builds ascending local midnights for offsets [-(dayHistory-1) .. +1]
	// where dstAdjust[offset] adds deltaMs to day `offset`'s length (e.g. -3600_000 for 23h spring-forward).
	starts := make([]int64, dayHistory+1)
	todayIdx := dayHistory - 1
	starts[todayIdx] = todayStartMs
	for off := -1; off >= -(dayHistory - 1); off-- {
		dayLen := usageDayMs + dstAdjust[off]
		starts[todayIdx+off] = starts[todayIdx+off+1] - dayLen
	}
	todayLen := usageDayMs + dstAdjust[0]
	starts[todayIdx+1] = todayStartMs + todayLen
	return starts
}

func TestCoreUsageWindowRulesAndShellDefaults(t *testing.T) {
	c := New()
	defer c.Close()

	// Core declares unified calendar and pagination defaults on AppRootViewModel.
	rootVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_AppRoot{AppRoot: &corev1.AppRootScreenRequest{}}})
	if err != nil {
		t.Fatalf("View(AppRoot): %v", err)
	}
	reqs := rootVM.GetAppRoot().GetShellRequirements()
	if reqs.GetCalendarMonthHistory() != 36 || reqs.GetCalendarDayHistory() != 180 {
		t.Fatalf("unexpected shell requirements: %+v", reqs)
	}

	// Home ended_limit defaults to 30 and increments by 30 on HomeLoadMoreEndedAction.
	h0, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
	if h0.GetHome().GetEndedLimit() != 30 {
		t.Fatalf("default HomeViewModel.EndedLimit = %d, want 30", h0.GetHome().GetEndedLimit())
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_000,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeLoadMoreEnded{
			HomeLoadMoreEnded: &corev1.HomeLoadMoreEndedAction{},
		}}},
	})
	h1, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
	if h1.GetHome().GetEndedLimit() != 60 {
		t.Fatalf("HomeViewModel.EndedLimit after HomeLoadMoreEnded = %d, want 60", h1.GetHome().GetEndedLimit())
	}
	// Switching scope starts again from the first page.
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_600_000,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeSetScope{
			HomeSetScope: &corev1.HomeSetScopeAction{},
		}}},
	})
	h2, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{}}})
	if h2.GetHome().GetEndedLimit() != 30 {
		t.Fatalf("HomeViewModel.EndedLimit after scope change = %d, want 30", h2.GetHome().GetEndedLimit())
	}

	// Seed two usage-capable machines and a DST-exact LocalCalendar (today is a 23h spring-forward day,
	// day -3 is a 25h fall-back day).
	seedDualCLIMachine(t, c)
	todayMs := int64(1_791_590_400_000)
	dayStarts := makeTestDayStarts(todayMs, int(reqs.GetCalendarDayHistory()), map[int]int64{
		0:  -usageHourMs, // 23h DST spring-forward today
		-3: +usageHourMs, // 25h DST fall-back 3 days ago
	})
	todayIdx := int(reqs.GetCalendarDayHistory()) - 1
	c.Dispatch(&corev1.Event{
		NowMs: todayMs + 10*usageHourMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
			ClockUpdated: &corev1.LocalCalendar{
				NowMs:           todayMs + 10*usageHourMs,
				TodayStartMs:    todayMs,
				Timezone:        "America/Los_Angeles",
				TzOffsetMinutes: -420,
				HasTzOffset:     true,
				DayStartsMs:     dayStarts,
			},
		}}},
	})

	extractUsageReq := func(t *testing.T, batch *corev1.EffectBatch) *v1.GetUsageStatsRequest {
		t.Helper()
		for _, ef := range batch.GetEffects() {
			if dc := ef.GetTransport().GetDispatchCommand(); dc != nil {
				var cmd v1.Command
				if err := proto.Unmarshal(dc.CommandBytes, &cmd); err == nil && cmd.GetGetUsageStats() != nil {
					return cmd.GetGetUsageStats()
				}
			}
		}
		t.Fatalf("expected GetUsageStats command dispatch, got %+v", batch.GetEffects())
		return nil
	}

	// 1. Default open (preset UNSPECIFIED) -> 7 days, 28 quarter-day buckets (29 bounds), prevStart = today - 13.
	b7 := c.Dispatch(&corev1.Event{
		NowMs: todayMs + 10*usageHourMs + 10,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{MachineId: "m-1"},
		}}},
	})
	req7 := extractUsageReq(t, b7)
	if req7.Preset != v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS ||
		len(req7.BucketBoundsMs) != 29 ||
		req7.PrevStartMs != dayStarts[todayIdx-13] ||
		req7.Timezone != "America/Los_Angeles" ||
		req7.TzOffsetMinutes != -420 {
		t.Fatalf("unexpected default 7d usage req: preset=%v bounds=%d prev=%d tz=%q off=%d",
			req7.Preset, len(req7.BucketBoundsMs), req7.PrevStartMs, req7.Timezone, req7.TzOffsetMinutes)
	}

	// 2. TODAY on 23h DST day -> 23 hourly buckets (24 bounds), prevStart = yesterday.
	b1 := c.Dispatch(&corev1.Event{
		NowMs: todayMs + 10*usageHourMs + 20,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{
				MachineId: "m-1",
				Preset:    v1.UsageRangePreset_USAGE_RANGE_PRESET_TODAY,
			},
		}}},
	})
	req1 := extractUsageReq(t, b1)
	if len(req1.BucketBoundsMs) != 24 || req1.PrevStartMs != dayStarts[todayIdx-1] {
		t.Fatalf("unexpected 23h DST TODAY req: bounds=%d (want 24) prev=%d (want %d)",
			len(req1.BucketBoundsMs), req1.PrevStartMs, dayStarts[todayIdx-1])
	}

	// 3. CUSTOM 1 day on 25h DST day (-3) -> 25 hourly buckets (26 bounds).
	bDst25 := c.Dispatch(&corev1.Event{
		NowMs: todayMs + 10*usageHourMs + 30,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{
				MachineId:     "m-1",
				Preset:        v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM,
				CustomStartMs: dayStarts[todayIdx-3] + 5*usageHourMs,
				CustomEndMs:   dayStarts[todayIdx-3] + 12*usageHourMs,
			},
		}}},
	})
	reqDst25 := extractUsageReq(t, bDst25)
	if len(reqDst25.BucketBoundsMs) != 26 || reqDst25.CustomStartMs != dayStarts[todayIdx-3] || reqDst25.CustomEndMs != dayStarts[todayIdx-3] {
		t.Fatalf("unexpected 25h DST 1d custom req: bounds=%d start=%d end=%d",
			len(reqDst25.BucketBoundsMs), reqDst25.CustomStartMs, reqDst25.CustomEndMs)
	}

	// 4. CUSTOM clamped to 90 days (very old start + future end) -> 90 daily buckets (91 bounds), prevStart = today - 179.
	bClamp := c.Dispatch(&corev1.Event{
		NowMs: todayMs + 10*usageHourMs + 40,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{
				MachineId:     "m-1",
				Preset:        v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM,
				CustomStartMs: todayMs - 300*usageDayMs,
				CustomEndMs:   todayMs + 10*usageDayMs,
			},
		}}},
	})
	reqClamp := extractUsageReq(t, bClamp)
	if reqClamp.CustomStartMs != dayStarts[todayIdx-89] ||
		reqClamp.CustomEndMs != dayStarts[todayIdx] ||
		len(reqClamp.BucketBoundsMs) != 91 ||
		reqClamp.PrevStartMs != dayStarts[todayIdx-179] {
		t.Fatalf("unexpected 90d clamped custom req: start=%d end=%d bounds=%d prev=%d",
			reqClamp.CustomStartMs, reqClamp.CustomEndMs, len(reqClamp.BucketBoundsMs), reqClamp.PrevStartMs)
	}
	uvm, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1"}}})
	if uvm.GetUsage().GetPreset() != v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM ||
		uvm.GetUsage().GetCustomStartMs() != dayStarts[todayIdx-89] ||
		uvm.GetUsage().GetCustomEndMs() != dayStarts[todayIdx] ||
		uvm.GetUsage().GetMinDayMs() != dayStarts[todayIdx-89] ||
		uvm.GetUsage().GetMaxDayMs() != dayStarts[todayIdx] {
		t.Fatalf("unexpected UsageViewModel bounds: %+v", uvm.GetUsage())
	}

	// 5. Switching to another machine resets range to 7 days, and switching back to m-1 also resets to 7 days.
	c.Dispatch(&corev1.Event{
		NowMs: todayMs + 10*usageHourMs + 50,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{MachineId: "m-2"},
		}}},
	})
	uvmM2, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-2"}}})
	if uvmM2.GetUsage().GetPreset() != v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS {
		t.Fatalf("switching to m-2 must reset preset to SEVEN_DAYS, got %v", uvmM2.GetUsage().GetPreset())
	}
	uvmM1AfterSwitch, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1"}}})
	if uvmM1AfterSwitch.GetUsage().GetPreset() != v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS {
		t.Fatalf("switching away from m-1 must reset m-1 preset to SEVEN_DAYS, got %v", uvmM1AfterSwitch.GetUsage().GetPreset())
	}
}

// F12 (usage): When calendar has TodayStartMs > 0 without DayStartsMs, viewUsage
// and UsageScreenRetry must align CUSTOM start/end identically to UsageScreenOpen
// (using hasUsageCalendar(cal) instead of len(cal.DayStartsMs) > 0) so cached
// custom range results hit cleanly.
func TestUsageCustomWindowAlignmentWithoutDayStartsMs(t *testing.T) {
	c := New()
	defer c.Close()
	seedDualCLIMachine(t, c)

	todayMs := int64(1_791_590_400_000) // 2026-10-10 00:00:00 UTC
	c.Dispatch(&corev1.Event{
		NowMs: todayMs + 6*usageHourMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
			ClockUpdated: &corev1.LocalCalendar{
				NowMs:        todayMs + 6*usageHourMs,
				TodayStartMs: todayMs,
			},
		}}},
	})

	unalignedStart := todayMs - 2*usageDayMs + 3*usageHourMs
	unalignedEnd := todayMs + 4*usageHourMs
	expectedStart := todayMs - 2*usageDayMs
	expectedEnd := todayMs

	openBatch := c.Dispatch(&corev1.Event{
		NowMs: todayMs + 6*usageHourMs + 10,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{
				MachineId:     "m-1",
				Preset:        v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM,
				CustomStartMs: unalignedStart,
				CustomEndMs:   unalignedEnd,
			},
		}}},
	})
	var dc *corev1.DispatchCommandEffect
	for _, eff := range openBatch.Effects {
		if d := eff.GetTransport().GetDispatchCommand(); d != nil {
			var cmd v1.Command
			if err := proto.Unmarshal(d.CommandBytes, &cmd); err == nil && cmd.GetGetUsageStats() != nil {
				dc = d
			}
		}
	}
	if dc == nil {
		t.Fatal("expected GetUsageStats dispatch")
	}
	settleUpdateSettings(c, dc, todayMs+6*usageHourMs+20, &v1.CommandResult{
		Outcome:         "executed",
		ResultAvailable: true,
		Kind: &v1.CommandResult_UsageStats{
			UsageStats: &v1.UsageStatsResponse{
				Preset:        v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM,
				Granularity:   v1.UsageBucketGranularity_USAGE_BUCKET_GRANULARITY_DAY,
				GeneratedAtMs: todayMs + 6*usageHourMs + 15,
				Series: []*v1.UsageSeries{{
					Agent: v1.Agent_AGENT_CLAUDE,
					Model: "claude-sonnet-4-6",
					Current: &v1.UsagePeriodSummary{
						UncachedInputTokens: 1234,
						OutputTokens:        567,
						UsageRequestCount:   1,
					},
				}},
			},
		},
	}, "")

	// Querying View with explicit CUSTOM + unaligned bounds must hit the aligned cached range!
	uvm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{
		MachineId:     "m-1",
		Preset:        v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM,
		CustomStartMs: unalignedStart,
		CustomEndMs:   unalignedEnd,
	}}})
	if err != nil {
		t.Fatalf("View(Usage): %v", err)
	}
	u := uvm.GetUsage()
	if u.CustomStartMs != expectedStart || u.CustomEndMs != expectedEnd {
		t.Fatalf("F12: expected aligned custom bounds [%d, %d], got [%d, %d]", expectedStart, expectedEnd, u.CustomStartMs, u.CustomEndMs)
	}
	if !u.GetHasAnyUsage() || len(u.GetRows()) != 1 {
		t.Fatalf("F12: expected cache hit on aligned custom bounds, got hasAnyUsage=%v rows=%d loading=%v", u.GetHasAnyUsage(), len(u.GetRows()), u.Loading)
	}
}

// 2.4-4: Verify 23h (spring-forward) and 25h (fall-back) DST day bucket boundaries
// for TODAY (hourly) and SEVEN_DAYS (quarter-day) presets.
func TestUsageDSTSpringAndFallBucketBoundaries(t *testing.T) {
	base := int64(1_791_590_400_000)
	// Build a 15-day DayStartsMs calendar where today is index 10:
	// - day 10 (today) is 23h (spring forward)
	// - day 8 (within 7d window) is 25h (fall back)
	dayStarts := make([]int64, 16)
	dayStarts[0] = base
	for i := 1; i < len(dayStarts); i++ {
		dur := usageDayMs
		if i-1 == 10 {
			dur = 23 * usageHourMs
		} else if i-1 == 8 {
			dur = 25 * usageHourMs
		}
		dayStarts[i] = dayStarts[i-1] + dur
	}
	cal23 := lists.Calendar{
		TodayStartMs: dayStarts[10],
		NowMs:        dayStarts[10] + 5*usageHourMs,
		DayStartsMs:  dayStarts,
	}
	winToday23 := resolveUsageWindow(cal23, v1.UsageRangePreset_USAGE_RANGE_PRESET_TODAY, 0, 0)
	if len(winToday23.bucketBoundsMs) != 24 {
		t.Fatalf("23h spring-forward TODAY expected 24 bounds (23 hourly buckets), got %d", len(winToday23.bucketBoundsMs))
	}
	if winToday23.bucketBoundsMs[0] != dayStarts[10] || winToday23.bucketBoundsMs[23] != dayStarts[11] {
		t.Fatalf("23h TODAY bounds endpoints mismatch: [%d..%d] want [%d..%d]",
			winToday23.bucketBoundsMs[0], winToday23.bucketBoundsMs[23], dayStarts[10], dayStarts[11])
	}

	win7d := resolveUsageWindow(cal23, v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS, 0, 0)
	if len(win7d.bucketBoundsMs) != 29 {
		t.Fatalf("SEVEN_DAYS across 23h/25h DST days expected 29 bounds (28 quarter-day buckets), got %d", len(win7d.bucketBoundsMs))
	}
	if win7d.bucketBoundsMs[0] != dayStarts[4] || win7d.bucketBoundsMs[28] != dayStarts[11] {
		t.Fatalf("SEVEN_DAYS DST endpoints mismatch: [%d..%d] want [%d..%d]",
			win7d.bucketBoundsMs[0], win7d.bucketBoundsMs[28], dayStarts[4], dayStarts[11])
	}
	for i := 1; i < len(win7d.bucketBoundsMs); i++ {
		if win7d.bucketBoundsMs[i] <= win7d.bucketBoundsMs[i-1] {
			t.Fatalf("non-monotonic SEVEN_DAYS bucket bound at %d: %v", i, win7d.bucketBoundsMs)
		}
	}

	// Make today the 25h fall-back day (index 8).
	cal25 := lists.Calendar{
		TodayStartMs: dayStarts[8],
		NowMs:        dayStarts[8] + 5*usageHourMs,
		DayStartsMs:  dayStarts,
	}
	winToday25 := resolveUsageWindow(cal25, v1.UsageRangePreset_USAGE_RANGE_PRESET_TODAY, 0, 0)
	if len(winToday25.bucketBoundsMs) != 26 {
		t.Fatalf("25h fall-back TODAY expected 26 bounds (25 hourly buckets), got %d", len(winToday25.bucketBoundsMs))
	}
	if winToday25.bucketBoundsMs[0] != dayStarts[8] || winToday25.bucketBoundsMs[25] != dayStarts[9] {
		t.Fatalf("25h TODAY bounds endpoints mismatch: [%d..%d] want [%d..%d]",
			winToday25.bucketBoundsMs[0], winToday25.bucketBoundsMs[25], dayStarts[8], dayStarts[9])
	}
}

func TestUsageViewPopulatesTicksAndCustomRangeText(t *testing.T) {
	c := New()
	defer c.Close()
	seedDualCLIMachine(t, c)

	// Inject a UTC calendar ending on 2026-12-06 so 7-day window crosses 11/30 -> 12/1.
	const dec6StartMs int64 = 1_796_515_200_000 // 2026-12-06T00:00:00Z
	dayStarts := make([]int64, 15)
	for i := range dayStarts {
		dayStarts[i] = dec6StartMs + int64(i-13)*usageDayMs
	}
	c.Dispatch(&corev1.Event{
		NowMs: dec6StartMs + 10*usageHourMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
			ClockUpdated: &corev1.LocalCalendar{
				NowMs:        dec6StartMs + 10*usageHourMs,
				TodayStartMs: dec6StartMs,
				DayStartsMs:  dayStarts,
			},
		}}},
	})

	// Empty-records 7d view still produces cross-month ticks and custom range text.
	vm7, err := c.View(&corev1.Screen{
		Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{
			MachineId: "m-1",
			Preset:    v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
		}},
	})
	if err != nil {
		t.Fatalf("View(Usage 7d): %v", err)
	}
	u7 := vm7.GetUsage()
	if got := len(u7.GetBarChart().GetTicks()); got != 7 {
		t.Fatalf("expected 7 empty-state ticks, got %d", got)
	}
	if first, second := u7.GetBarChart().GetTicks()[0].GetLabel().GetLiteral(), u7.GetBarChart().GetTicks()[1].GetLabel().GetLiteral(); first != "11/30" || second != "12/1" {
		t.Fatalf("expected cross-month ticks 11/30, 12/1; got %q, %q", first, second)
	}
	if u7.GetCustomRangeText().GetKey() != "usage.custom_range_same_year" {
		t.Fatalf("expected same_year custom range key, got %+v", u7.GetCustomRangeText())
	}

	// Custom single-day view sets single_day CustomRangeText.
	vmCustom, err := c.View(&corev1.Screen{
		Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{
			MachineId:     "m-1",
			Preset:        v1.UsageRangePreset_USAGE_RANGE_PRESET_CUSTOM,
			CustomStartMs: dec6StartMs,
			CustomEndMs:   dec6StartMs,
		}},
	})
	if err != nil {
		t.Fatalf("View(Usage custom): %v", err)
	}
	if got := vmCustom.GetUsage().GetCustomRangeText().GetKey(); got != "usage.custom_range_single_day" {
		t.Fatalf("expected single_day custom range key, got %q (%+v)", got, vmCustom.GetUsage().GetCustomRangeText())
	}
}

func TestUsageSkeletonTimerAndSortHeaders(t *testing.T) {
	c := New()
	defer c.Close()
	seedDualCLIMachine(t, c)

	findSkelSchedule := func(effects []*corev1.Effect) *corev1.ScheduleTimerEffect {
		for _, e := range effects {
			if st := e.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT && st.Key == "usage:skeleton" {
				return st
			}
		}
		return nil
	}
	findSkelCancel := func(effects []*corev1.Effect) *corev1.CancelTimerEffect {
		for _, e := range effects {
			if ct := e.GetLifecycle().GetCancelTimer(); ct != nil && ct.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT && ct.Key == "usage:skeleton" {
				return ct
			}
		}
		return nil
	}

	// Opening Usage on an online machine starts loading with no cached data:
	// show_skeleton must start false and schedule a 200ms UI_TRANSIENT timer.
	openBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_601_000,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{MachineId: "m-1"},
		}}},
	})
	tmr := findSkelSchedule(openBatch.Effects)
	if tmr == nil || tmr.DelayMs != 200 {
		t.Fatalf("expected 200ms usage:skeleton timer on open, got %+v", tmr)
	}
	vm0, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1"}}})
	if err != nil {
		t.Fatalf("View(Usage initial): %v", err)
	}
	u0 := vm0.GetUsage()
	if u0.GetPreset() != v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS {
		t.Fatalf("expected default 7D preset, got %v", u0.GetPreset())
	}
	if u0.GetSortBy() != corev1.UsageSortColumn_USAGE_SORT_COLUMN_TOKENS {
		t.Fatalf("expected default TOKENS sort, got %v", u0.GetSortBy())
	}
	if u0.GetShowSkeleton() {
		t.Fatalf("expected show_skeleton=false before 200ms timer fires")
	}
	if len(u0.GetSortHeaderTexts()) != 4 {
		t.Fatalf("expected 4 sort_header_texts, got %d", len(u0.GetSortHeaderTexts()))
	}
	if join := u0.GetSortHeaderTexts()[0].GetJoin(); len(join) != 2 || join[0].GetKey() != "usage.col_tokens" || join[1].GetLiteral() != "↓" {
		t.Fatalf("expected active TOKENS header with ↓, got %+v", u0.GetSortHeaderTexts()[0])
	}
	if u0.GetSortHeaderTexts()[3].GetKey() != "usage.col_ttft" {
		t.Fatalf("expected inactive TTFT header without arrow, got %+v", u0.GetSortHeaderTexts()[3])
	}

	// Switching sort to TTFT puts ↑ on index 3 and removes arrow from index 0.
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_601_050,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenSelectSort{
			UsageScreenSelectSort: &corev1.UsageScreenSelectSortEvent{MachineId: "m-1", SortBy: corev1.UsageSortColumn_USAGE_SORT_COLUMN_TTFT},
		}}},
	})
	vmSort, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1"}}})
	if vmSort.GetUsage().GetSortHeaderTexts()[0].GetKey() != "usage.col_tokens" {
		t.Fatalf("expected inactive TOKENS header, got %+v", vmSort.GetUsage().GetSortHeaderTexts()[0])
	}
	if join := vmSort.GetUsage().GetSortHeaderTexts()[3].GetJoin(); len(join) != 2 || join[0].GetKey() != "usage.col_ttft" || join[1].GetLiteral() != "↑" {
		t.Fatalf("expected active TTFT header with ↑, got %+v", vmSort.GetUsage().GetSortHeaderTexts()[3])
	}

	// After 200ms timer fires while still loading with no data, show_skeleton becomes true
	// and SCREEN_TARGET_USAGE is marked for render.
	fireBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_601_200,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: tmr.TimerId, Kind: corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, Key: "usage:skeleton"},
		}}},
	})
	if findSkelSchedule(fireBatch.Effects) != nil {
		t.Fatalf("usage:skeleton timer must be one-shot, not rescheduled after firing")
	}
	vm1, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1"}}})
	if !vm1.GetUsage().GetShowSkeleton() {
		t.Fatalf("expected show_skeleton=true after 200ms timer fires")
	}

	// Settling the usage command with data clears show_skeleton immediately.
	dcs := collectDispatchedCommands(openBatch)
	if len(dcs) == 0 {
		t.Fatalf("expected GetUsageStats command dispatch")
	}
	settleUpdateSettings(c, dcs[0], 1_791_633_601_300, &v1.CommandResult{
		Outcome:         "executed",
		ResultAvailable: true,
		Kind: &v1.CommandResult_UsageStats{
			UsageStats: &v1.UsageStatsResponse{
				Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
				Series: []*v1.UsageSeries{{
					Agent:   v1.Agent_AGENT_CLAUDE,
					Model:   "claude-sonnet-4-6",
					Current: &v1.UsagePeriodSummary{OutputTokens: 5000, UsageRequestCount: 2},
				}},
			},
		},
	}, "")
	vm2, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1"}}})
	if vm2.GetUsage().GetShowSkeleton() || !vm2.GetUsage().GetHasAnyUsage() {
		t.Fatalf("expected show_skeleton=false and has_any_usage=true after data arrives; skel=%v has=%v", vm2.GetUsage().GetShowSkeleton(), vm2.GetUsage().GetHasAnyUsage())
	}

	// Switching from a preset WITH data (7D) to a preset WITHOUT data (30D) must
	// schedule a fresh 200ms timer, and cancelling when data arrives before 200ms cancels the timer.
	switchBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_602_000,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{MachineId: "m-1", Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS},
		}}},
	})
	tmr2 := findSkelSchedule(switchBatch.Effects)
	if tmr2 == nil || tmr2.DelayMs != 200 {
		t.Fatalf("expected fresh 200ms usage:skeleton timer on switching to uncached 30D preset, got %+v", tmr2)
	}
	dcs2 := collectDispatchedCommands(switchBatch)
	fastSettle := settleUpdateSettings(c, dcs2[0], 1_791_633_602_050, &v1.CommandResult{
		Outcome:         "executed",
		ResultAvailable: true,
		Kind: &v1.CommandResult_UsageStats{
			UsageStats: &v1.UsageStatsResponse{
				Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_THIRTY_DAYS,
				Series: []*v1.UsageSeries{{
					Agent:   v1.Agent_AGENT_CLAUDE,
					Model:   "claude-sonnet-4-6",
					Current: &v1.UsagePeriodSummary{OutputTokens: 9000, UsageRequestCount: 3},
				}},
			},
		},
	}, "")
	if findSkelCancel(fastSettle.Effects) == nil {
		t.Fatalf("expected usage:skeleton timer cancel when data arrives within 200ms")
	}

	// Closing Usage while loading cancels the active 200ms timer, resets usageActive,
	// and clears show_skeleton; a stale close for another machine ID is ignored.
	reopenCustom := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_603_000,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{MachineId: "m-1", Preset: v1.UsageRangePreset_USAGE_RANGE_PRESET_TODAY},
		}}},
	})
	if findSkelSchedule(reopenCustom.Effects) == nil {
		t.Fatalf("expected 200ms usage:skeleton timer on opening uncached TODAY preset")
	}
	staleClose := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_603_010,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenClose{
			UsageScreenClose: &corev1.UsageScreenCloseEvent{MachineId: "other-machine"},
		}}},
	})
	if findSkelCancel(staleClose.Effects) != nil || !c.m.usageActive {
		t.Fatalf("stale UsageScreenClose for other machine must not cancel timer or clear usageActive")
	}
	closeBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_633_603_020,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenClose{
			UsageScreenClose: &corev1.UsageScreenCloseEvent{MachineId: "m-1"},
		}}},
	})
	if findSkelCancel(closeBatch.Effects) == nil {
		t.Fatalf("UsageScreenClose must cancel active usage:skeleton timer")
	}
	if c.m.usageActive || c.m.usageSkeletonVisible {
		t.Fatalf("UsageScreenClose must reset usageActive and usageSkeletonVisible")
	}

	// Non-zero custom picker bounds are always populated by Core whenever LocalCalendar is provided,
	// even while loading before any usage snapshot arrives (using shell-provided local day starts).
	const baseLocalMidnight int64 = 1_796_486_400_000 // non-UTC local midnight anchor
	dayStarts := make([]int64, 100)
	for i := range dayStarts {
		dayStarts[i] = baseLocalMidnight + int64(i-95)*usageDayMs
	}
	c.Dispatch(&corev1.Event{
		NowMs: baseLocalMidnight + 5*usageHourMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
			ClockUpdated: &corev1.LocalCalendar{
				NowMs:        baseLocalMidnight + 5*usageHourMs,
				TodayStartMs: baseLocalMidnight,
				Timezone:     "Asia/Shanghai",
				DayStartsMs:  dayStarts,
			},
		}}},
	})
	boundsVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1"}}})
	if err != nil {
		t.Fatalf("View(Usage bounds): %v", err)
	}
	bu := boundsVM.GetUsage()
	wantMin := baseLocalMidnight - 89*usageDayMs
	if bu.GetMinDayMs() != wantMin || bu.GetMaxDayMs() != baseLocalMidnight {
		t.Fatalf("expected Core bounds [%d, %d], got [%d, %d]", wantMin, baseLocalMidnight, bu.GetMinDayMs(), bu.GetMaxDayMs())
	}
	if bu.GetCustomStartMs() == 0 || bu.GetCustomEndMs() == 0 || bu.GetCustomStartMs() > bu.GetCustomEndMs() {
		t.Fatalf("expected non-zero ordered custom bounds, got [%d, %d]", bu.GetCustomStartMs(), bu.GetCustomEndMs())
	}
}
