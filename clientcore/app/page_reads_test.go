package app

import (
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

// pageReadsMachine is a computer with one CLI, online or away.
func pageReadsMachine(online bool) *corev1.DemoMachine {
	return testrelay.DemoMachine("m-1", online, 0, &v1.MachineMeta{
		Hostname:        "MacBook",
		ProtocolVersion: 19,
		Capabilities:    &v1.MachineCapabilities{MachineStatus: true, UsageStats: true},
		Agents:          []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CLAUDE, Version: "2.1.0", Verified: true}},
	})
}

// pageReadsCore is a started app that holds one computer and one session and
// has no connection yet.
func pageReadsCore(t *testing.T) *Core {
	t.Helper()
	c := New()
	t.Cleanup(c.Close)
	ids := make([]string, 40)
	for i := range ids {
		ids[i] = "id-" + string(rune('A'+i))
	}
	c.Dispatch(&corev1.Event{NowMs: 1000, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
		EntropyProvided: &corev1.EntropyProvided{RandomIds: ids, UnitFloats: []float64{0.5, 0.5, 0.5, 0.5}},
	}}}})
	c.Dispatch(&corev1.Event{NowMs: 1000, Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
		SeedDemoWorld: &corev1.SeedDemoWorldEvent{
			HoldConnecting: proto.Bool(true),
			Security: &corev1.DemoSecurity{
				IsMember:          true,
				SelfDeviceId:      "dev-1",
				AuthorityDeviceId: "dev-1",
				LeaseEndMs:        99_999_999,
				TrustedMachineIds: []string{"m-1"},
			},
			Machines: []*corev1.DemoMachine{pageReadsMachine(true)},
			Sessions: []*corev1.DemoSession{testrelay.DemoSession("s-1", "m-1", 0, 900, 0,
				&v1.Session{Id: "s-1", Cwd: "/p", Agent: v1.Agent_AGENT_CLAUDE, Model: "claude-sonnet-4-6"}, nil)},
		},
	}}}})
	c.Dispatch(&corev1.Event{NowMs: 1000, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
		SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
	}}}})
	return c
}

func connectPageReads(c *Core, nowMs int64) *corev1.EffectBatch {
	return c.Dispatch(&corev1.Event{NowMs: nowMs, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
		StreamReady: &corev1.StreamReadyEvent{ServerTimeMs: nowMs},
	}}}})
}

// askedOf lists what a step asks the computer, without repeats.
func askedOf(t *testing.T, batch *corev1.EffectBatch) []string {
	t.Helper()
	var asked []string
	for _, eff := range batch.Effects {
		dc := eff.GetTransport().GetDispatchCommand()
		if dc == nil {
			continue
		}
		var cmd v1.Command
		if err := proto.Unmarshal(dc.CommandBytes, &cmd); err != nil {
			t.Fatalf("unmarshal command: %v", err)
		}
		switch {
		case cmd.GetListModels() != nil:
			asked = append(asked, "models")
		case cmd.GetGetSettings() != nil:
			asked = append(asked, "settings")
		case cmd.GetGetUsageStats() != nil:
			asked = append(asked, "usage")
		case cmd.GetGetMachineStatus() != nil:
			asked = append(asked, "status")
		default:
			asked = append(asked, "other")
		}
	}
	slices.Sort(asked)
	return slices.Compact(asked)
}

func settingsEventAt(nowMs int64, ev *corev1.SettingsEvent) *corev1.Event {
	return &corev1.Event{NowMs: nowMs, Domain: &corev1.Event_Settings{Settings: ev}}
}

func sessionEventAt(nowMs int64, ev *corev1.SessionEvent) *corev1.Event {
	return &corev1.Event{NowMs: nowMs, Domain: &corev1.Event_Session{Session: ev}}
}

func machineWatchAt(nowMs int64, visible bool) *corev1.Event {
	return settingsEventAt(nowMs, &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
		MachineStatusWatch: &corev1.MachineStatusWatchEvent{
			WatcherId: "w-1", MachineId: "m-1", Visible: visible, Mode: corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE,
		},
	}})
}

func sessionWatchAt(nowMs int64, watched bool) *corev1.Event {
	return sessionEventAt(nowMs, &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
		SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-1", Watched: watched},
	}})
}

func TestPageAsksOnceItsComputerCanBeReached(t *testing.T) {
	settingsOpen := settingsEventAt(1010, &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineSettingsOpen{
		MachineSettingsOpen: &corev1.MachineSettingsOpenEvent{MachineId: "m-1"},
	}})
	pages := []struct {
		name        string
		open, leave *corev1.Event
		asks        []string
	}{
		{name: "computer", open: settingsOpen, asks: []string{"models", "settings", "usage"}},
		{
			name:  "computer status",
			open:  machineWatchAt(1010, true),
			leave: machineWatchAt(1020, false),
			asks:  []string{"status", "usage"},
		},
		{
			name: "usage",
			open: settingsEventAt(1010, &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
				UsageScreenOpen: &corev1.UsageScreenOpenEvent{MachineId: "m-1"},
			}}),
			leave: settingsEventAt(1020, &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenClose{
				UsageScreenClose: &corev1.UsageScreenCloseEvent{MachineId: "m-1"},
			}}),
			asks: []string{"usage"},
		},
		{
			name: "session",
			open: sessionEventAt(1010, &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionOpen{
				SessionOpen: &corev1.SessionOpenAction{SessionId: "s-1", RefreshModels: true},
			}}),
			leave: sessionWatchAt(1020, false),
			asks:  []string{"models", "settings", "usage"},
		},
	}
	for _, page := range pages {
		t.Run(page.name+"/before the connection", func(t *testing.T) {
			c := pageReadsCore(t)
			if got := askedOf(t, c.Dispatch(page.open)); len(got) > 0 {
				t.Fatalf("asked %v with no connection", got)
			}
			if got := askedOf(t, connectPageReads(c, 1030)); !slices.Equal(got, page.asks) {
				t.Fatalf("once connected asked %v, want %v", got, page.asks)
			}
			if len(c.m.waitingPages) > 0 {
				t.Fatalf("still waiting: %v", c.m.waitingPages)
			}
		})
		t.Run(page.name+"/computer away", func(t *testing.T) {
			c := pageReadsCore(t)
			connectPageReads(c, 1005)
			c.Dispatch(&corev1.Event{NowMs: 1006, Domain: testrelay.DemoMachineEvent(pageReadsMachine(false))})
			if got := askedOf(t, c.Dispatch(page.open)); len(got) > 0 {
				t.Fatalf("asked %v of a computer that is away", got)
			}
			back := c.Dispatch(&corev1.Event{NowMs: 1030, Domain: testrelay.DemoMachineEvent(pageReadsMachine(true))})
			if got := askedOf(t, back); !slices.Equal(got, page.asks) {
				t.Fatalf("once back asked %v, want %v", got, page.asks)
			}
		})
		if page.leave == nil {
			continue
		}
		t.Run(page.name+"/left before the connection", func(t *testing.T) {
			c := pageReadsCore(t)
			c.Dispatch(page.open)
			c.Dispatch(page.leave)
			if got := askedOf(t, connectPageReads(c, 1030)); len(got) > 0 {
				t.Fatalf("asked %v for a page that was left", got)
			}
		})
	}
}

// What a page shows before the connection is there is on its way: not failed,
// and not empty either.
func TestPageOpenedBeforeTheConnectionIsLoading(t *testing.T) {
	c := pageReadsCore(t)
	c.Dispatch(settingsEventAt(1010, &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineSettingsOpen{
		MachineSettingsOpen: &corev1.MachineSettingsOpenEvent{MachineId: "m-1"},
	}}))
	settings, usage := viewPageReads(t, c)
	if !settings.SettingsLoading || settings.SettingsError != nil {
		t.Fatalf("settings: loading %v, error %v", settings.SettingsLoading, settings.SettingsError)
	}
	if usage.EmptyKind != corev1.UsageEmptyKind_USAGE_EMPTY_KIND_LOADING {
		t.Fatalf("usage: %v", usage.EmptyKind)
	}
}

// A read that fails because the computer went away is asked again when it is
// back, and says nothing of it in between.
func TestReadCutOffByTheComputerLeavingIsAskedAgain(t *testing.T) {
	for want, open := range map[string]*corev1.SettingsEvent{
		"settings": {Event: &corev1.SettingsEvent_MachineSettingsOpen{MachineSettingsOpen: &corev1.MachineSettingsOpenEvent{MachineId: "m-1"}}},
		"usage":    {Event: &corev1.SettingsEvent_UsageScreenOpen{UsageScreenOpen: &corev1.UsageScreenOpenEvent{MachineId: "m-1"}}},
	} {
		t.Run(want, func(t *testing.T) {
			c := pageReadsCore(t)
			connectPageReads(c, 1005)
			batch := c.Dispatch(settingsEventAt(1010, open))
			c.Dispatch(&corev1.Event{NowMs: 1015, Domain: testrelay.DemoMachineEvent(pageReadsMachine(false))})
			for _, eff := range batch.Effects {
				if dc := eff.GetTransport().GetDispatchCommand(); dc != nil {
					settleUpdateSettings(c, dc, 1020, &v1.CommandResult{Outcome: "rejected"}, "unavailable")
				}
			}
			back := c.Dispatch(&corev1.Event{NowMs: 1030, Domain: testrelay.DemoMachineEvent(pageReadsMachine(true))})
			if got := askedOf(t, back); !slices.Contains(got, want) {
				t.Fatalf("once back asked %v, want %v", got, want)
			}
			settings, usage := viewPageReads(t, c)
			if settings.SettingsError != nil || usage.ErrorText != nil {
				t.Fatalf("errors: settings %v, usage %v", settings.SettingsError, usage.ErrorText)
			}
		})
	}
}

func viewPageReads(t *testing.T, c *Core) (*corev1.MachineSettingsViewModel, *corev1.UsageViewModel) {
	t.Helper()
	settings, err := c.View(&corev1.Screen{Screen: &corev1.Screen_MachineSettings{MachineSettings: &corev1.MachineSettingsScreenRequest{MachineId: "m-1"}}})
	if err != nil {
		t.Fatal(err)
	}
	usage, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Usage{Usage: &corev1.UsageScreenRequest{MachineId: "m-1"}}})
	if err != nil {
		t.Fatal(err)
	}
	return settings.GetMachineSettings(), usage.GetUsage()
}

func TestWaitingPagesSwitchCleanupAndStatusPollCancellation(t *testing.T) {
	twoMachineCore := func(t *testing.T) *Core {
		t.Helper()
		c := pageReadsCore(t)
		connectPageReads(c, 1005)
		m1Off := testrelay.DemoMachine("m-1", false, 0, &v1.MachineMeta{
			Hostname:        "Mac-1",
			ProtocolVersion: 19,
			Capabilities:    &v1.MachineCapabilities{MachineStatus: true, UsageStats: true},
			Agents:          []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CLAUDE, Version: "2.1.0", Verified: true}},
		})
		m2Off := testrelay.DemoMachine("m-2", false, 0, &v1.MachineMeta{
			Hostname:        "Mac-2",
			ProtocolVersion: 19,
			Capabilities:    &v1.MachineCapabilities{MachineStatus: true, UsageStats: true},
			Agents:          []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CLAUDE, Version: "2.1.0", Verified: true}},
		})
		c.Dispatch(&corev1.Event{NowMs: 1006, Domain: testrelay.DemoMachineEvent(m1Off)})
		c.Dispatch(&corev1.Event{NowMs: 1006, Domain: testrelay.DemoMachineEvent(m2Off)})
		return c
	}

	t.Run("usage_switch_cleans_previous_waiting_machine", func(t *testing.T) {
		c := twoMachineCore(t)
		c.Dispatch(settingsEventAt(1010, &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{MachineId: "m-1"},
		}}))
		c.Dispatch(settingsEventAt(1020, &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{MachineId: "m-2"},
		}}))
		// Bring m-1 back online: must emit zero GetUsageStats for m-1.
		m1On := pageReadsMachine(true)
		back := c.Dispatch(&corev1.Event{NowMs: 1030, Domain: testrelay.DemoMachineEvent(m1On)})
		if got := askedOf(t, back); len(got) > 0 {
			t.Fatalf("bringing switched-away m-1 online emitted unexpected commands: %v", got)
		}
	})

	t.Run("machine_settings_switch_cleans_previous_waiting_machine", func(t *testing.T) {
		c := twoMachineCore(t)
		c.Dispatch(settingsEventAt(1010, &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineSettingsOpen{
			MachineSettingsOpen: &corev1.MachineSettingsOpenEvent{MachineId: "m-1"},
		}}))
		c.Dispatch(settingsEventAt(1020, &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineSettingsOpen{
			MachineSettingsOpen: &corev1.MachineSettingsOpenEvent{MachineId: "m-2"},
		}}))
		m1On := pageReadsMachine(true)
		back := c.Dispatch(&corev1.Event{NowMs: 1030, Domain: testrelay.DemoMachineEvent(m1On)})
		if got := askedOf(t, back); len(got) > 0 {
			t.Fatalf("bringing switched-away settings m-1 online emitted unexpected commands: %v", got)
		}
	})

	t.Run("machine_status_retry_timeout_unwatch_cancel_previous_req", func(t *testing.T) {
		c := pageReadsCore(t)
		connectPageReads(c, 1005)
		c.Dispatch(machineWatchAt(1010, true))
		feed := c.m.ensureSettings().PollFeeds["m-1"]
		if feed == nil || feed.ActiveReqID == "" {
			t.Fatalf("expected active status poll request, feed=%+v", feed)
		}
		req1 := feed.ActiveReqID
		if _, ok := c.m.pendingCmdMeta[req1]; !ok {
			t.Fatalf("expected pendingCmdMeta[%q]", req1)
		}

		// Manual retry must cancel req1 and remove it from pendingCmdMeta.
		c.Dispatch(settingsEventAt(1020, &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusRetry{
			MachineStatusRetry: &corev1.MachineStatusRetryEvent{MachineId: "m-1"},
		}}))
		if _, still := c.m.pendingCmdMeta[req1]; still {
			t.Fatalf("retry leaked pendingCmdMeta[%q]", req1)
		}
		req2 := feed.ActiveReqID
		if req2 == "" || req2 == req1 {
			t.Fatalf("retry should allocate new ActiveReqID, got %q (old %q)", req2, req1)
		}

		// Poll timeout must cancel req2 and clean pendingCmdMeta.
		gen2 := feed.Generation
		c.Dispatch(settingsEventAt(1030, &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusPollTick{
			MachineStatusPollTick: &corev1.MachineStatusPollTickEvent{MachineId: "m-1", Generation: gen2},
		}}))
		if _, still := c.m.pendingCmdMeta[req2]; still {
			t.Fatalf("timeout leaked pendingCmdMeta[%q]", req2)
		}

		// Next poll starts req3; unwatch must cancel req3 and clean pendingCmdMeta.
		c.Dispatch(settingsEventAt(1040, &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusPollTick{
			MachineStatusPollTick: &corev1.MachineStatusPollTickEvent{MachineId: "m-1", Generation: gen2},
		}}))
		req3 := feed.ActiveReqID
		if req3 == "" {
			t.Fatal("expected req3 after next poll tick")
		}
		c.Dispatch(machineWatchAt(1050, false))
		if _, still := c.m.pendingCmdMeta[req3]; still {
			t.Fatalf("unwatch leaked pendingCmdMeta[%q]", req3)
		}
	})
}
