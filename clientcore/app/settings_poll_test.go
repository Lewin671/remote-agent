package app

import (
	"fmt"
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/machine"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

func TestMachineStatusWatchStartsPollOnceMachineBecomesOnline(t *testing.T) {
	c := New()
	defer c.Close()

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
				HoldConnecting: proto.Bool(true),
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "dev-1",
					AuthorityDeviceId: "dev-1",
					LeaseEndMs:        99999999,
					TrustedMachineIds: []string{"m-1"},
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

	// Register an active watch before StreamReady / lists populate the machine.
	initial := c.Dispatch(&corev1.Event{
		NowMs: 1005,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: "w-test",
				MachineId: "m-1",
				Visible:   true,
				Mode:      corev1.MachinePollMode_MACHINE_POLL_MODE_OVERVIEW,
			},
		}}},
	})
	for _, eff := range initial.Effects {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil {
			t.Fatalf("expected no command dispatched while machine missing, got %v", dc)
		}
	}

	c.Dispatch(&corev1.Event{
		NowMs: 1030,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: 1030},
		}}},
	})

	batch := c.Dispatch(&corev1.Event{
		NowMs: 1040,
		Domain: testrelay.DemoMachineEvent(
			testrelay.DemoMachine("m-1", true, 0, &v1.MachineMeta{
				Hostname:        "MacBook",
				ProtocolVersion: 19,
				Capabilities:    &v1.MachineCapabilities{MachineStatus: true},
			}),
		),
	})

	var dispatched bool
	for _, eff := range batch.Effects {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.MachineId == "m-1" {
			var cmd v1.Command
			if err := proto.Unmarshal(dc.CommandBytes, &cmd); err == nil && cmd.GetGetMachineStatus() != nil {
				dispatched = true
			}
		}
	}
	if !dispatched {
		t.Fatal("expected ListsFetched to start GetMachineStatus poll for pre-registered active watch")
	}
}

func TestMachineStatusWatchBeforeConnectedStartsPollOnStreamReady(t *testing.T) {
	c := New()
	defer c.Close()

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
				HoldConnecting: proto.Bool(true),
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "dev-1",
					AuthorityDeviceId: "dev-1",
					LeaseEndMs:        99999999,
					TrustedMachineIds: []string{"m-1"},
				},
				Machines: []*corev1.DemoMachine{
					{
						MachineId: "m-1",
						Online:    true,
						RawMeta: testrelay.MustRaw(&v1.MachineMeta{
							Hostname:        "MacBook",
							ProtocolVersion: 19,
							Capabilities:    &v1.MachineCapabilities{MachineStatus: true},
						}),
					},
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

	netBatch := c.Dispatch(&corev1.Event{
		NowMs: 1001,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
			NetworkChanged: &corev1.NetworkChangedEvent{Signature: "wifi", Available: true},
		}}},
	})
	if nextLeg := testrelay.FindOpenStreamLeg(netBatch.Effects); nextLeg != 0 {
		legID = nextLeg
	}

	// Register active watch while cached machine looks online, before StreamReady connects.
	watchBatch := c.Dispatch(&corev1.Event{
		NowMs: 1005,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: "w-test",
				MachineId: "m-1",
				Visible:   true,
				Mode:      corev1.MachinePollMode_MACHINE_POLL_MODE_OVERVIEW,
			},
		}}},
	})
	for _, eff := range watchBatch.Effects {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil {
			t.Fatalf("expected no poll command while still connecting, got %v", dc)
		}
	}
	if got := viewMachineStatus(t, c).ScreenState; got != corev1.MachineStatusScreenState_MACHINE_STATUS_SCREEN_STATE_LOADING {
		t.Fatalf("a page that has asked nothing yet is loading, got %v", got)
	}

	readyBatch := c.Dispatch(&corev1.Event{
		NowMs: 1030,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: 1030},
		}}},
	})

	var dispatched bool
	for _, eff := range readyBatch.Effects {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.MachineId == "m-1" {
			var cmd v1.Command
			if err := proto.Unmarshal(dc.CommandBytes, &cmd); err == nil && cmd.GetGetMachineStatus() != nil {
				dispatched = true
			}
		}
	}
	if !dispatched {
		t.Fatal("expected StreamReady to start GetMachineStatus poll for pre-registered cached-online watch")
	}
}

func setupLivePollCore(t *testing.T, startNowMs int64) (*Core, uint64) {
	t.Helper()
	c := New()
	t.Cleanup(func() { c.Close() })

	ids := make([]string, 80)
	for i := range ids {
		ids[i] = fmt.Sprintf("poll-id-%d", i+1)
	}
	c.Dispatch(&corev1.Event{
		NowMs: startNowMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{
				RandomIds:  ids,
				UnitFloats: []float64{0.5, 0.5, 0.5, 0.5},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: startNowMs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				HoldConnecting: proto.Bool(true),
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "dev-1",
					AuthorityDeviceId: "dev-1",
					LeaseEndMs:        startNowMs + 99_999_999,
					TrustedMachineIds: []string{"m-1"},
				},
				Machines: []*corev1.DemoMachine{
					{
						MachineId: "m-1",
						Online:    true,
						RawMeta: testrelay.MustRaw(&v1.MachineMeta{
							Hostname:        "MacBook",
							ProtocolVersion: 19,
							Capabilities:    &v1.MachineCapabilities{MachineStatus: true},
						}),
					},
				},
			},
		}}},
	})
	startBatch := c.Dispatch(&corev1.Event{
		NowMs: startNowMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	legID := testrelay.FindOpenStreamLeg(startBatch.Effects)
	c.Dispatch(&corev1.Event{
		NowMs: startNowMs + 1,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: startNowMs + 1},
		}}},
	})
	return c, legID
}

func findMachineStatusCmd(effects []*corev1.Effect) *corev1.DispatchCommandEffect {
	for _, eff := range effects {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.MachineId == "m-1" {
			var cmd v1.Command
			if err := proto.Unmarshal(dc.CommandBytes, &cmd); err == nil && cmd.GetGetMachineStatus() != nil {
				return dc
			}
		}
	}
	return nil
}

func findNextPollSchedule(effects []*corev1.Effect) *corev1.ScheduleMachinePollEffect {
	var found *corev1.ScheduleMachinePollEffect
	for _, eff := range effects {
		if sp := eff.GetTransport().GetScheduleMachinePoll(); sp != nil && sp.MachineId == "m-1" && !sp.Cancel {
			found = sp
		}
	}
	return found
}

func settleMachineStatus(c *Core, dc *corev1.DispatchCommandEffect, recvMs int64, st *v1.MachineStatus) *corev1.EffectBatch {
	return c.Dispatch(&corev1.Event{
		NowMs: recvMs,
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
				OuterReason:       "ok",
				RawResult: testrelay.MustRaw(&v1.CommandResult{
					Outcome:         "executed",
					Reason:          "ok",
					ResultAvailable: true,
					Kind:            &v1.CommandResult_MachineStatus{MachineStatus: st},
				}),
			},
		}}},
	})
}

func viewMachineStatus(t *testing.T, c *Core) *corev1.MachineStatusViewModel {
	t.Helper()
	vm, err := c.View(&corev1.Screen{
		Screen: &corev1.Screen_MachineStatus{
			MachineStatus: &corev1.MachineStatusScreenRequest{MachineId: "m-1"},
		},
	})
	if err != nil {
		t.Fatalf("View(MachineStatus): %v", err)
	}
	return vm.GetMachineStatus()
}

func TestMachineStatusPhaseLockAndPlaybackOffset(t *testing.T) {
	const daemonEpoch = int64(100_000)

	daemonSnapshot := func(arriveAtDaemon int64, includeServed bool) *v1.MachineStatus {
		// Daemon samples every 2000ms starting at daemonEpoch.
		idx := (arriveAtDaemon - daemonEpoch) / machine.PollIntervalLiveMs
		if idx < 0 {
			idx = 0
		}
		sampleMs := daemonEpoch + idx*machine.PollIntervalLiveMs
		samples := make([]*v1.MachineSample, 0, 5)
		for k := max(int64(0), idx-4); k <= idx; k++ {
			ts := daemonEpoch + k*machine.PollIntervalLiveMs
			samples = append(samples, &v1.MachineSample{TimeMs: ts, CpuPercent: 30, MemoryUsedBytes: 8 << 30})
		}
		st := &v1.MachineStatus{
			ObservedMs:       sampleMs,
			CpuPercent:       30,
			Cores:            8,
			MemoryUsedBytes:  8 << 30,
			MemoryTotalBytes: 16 << 30,
			Samples:          samples,
		}
		if includeServed {
			st.ServedMs = arriveAtDaemon
		}
		return st
	}

	type scenario struct {
		name           string
		initialWatchMs int64
		polls          int
		includeServed  bool
		upDownForPoll  func(i int) (upMs, downMs int64)
		assertFinal    func(t *testing.T, phases []int64, delays []int64, vm *corev1.MachineStatusViewModel)
	}

	cases := []scenario{
		{
			name:           "fixed_jitter_locks_phase_and_sets_offset",
			initialWatchMs: daemonEpoch + 1100, // arrives at daemon at +1200 (phi=1200)
			polls:          10,
			includeServed:  true,
			upDownForPoll:  func(int) (int64, int64) { return 100, 150 },
			assertFinal: func(t *testing.T, phases []int64, _ []int64, vm *corev1.MachineStatusViewModel) {
				lastPhi := phases[len(phases)-1]
				if lastPhi < 260 || lastPhi > 340 {
					t.Fatalf("expected locked phase in [260, 340], got %v", phases)
				}
				cpuChart := vm.GetCpu().GetChart()
				memChart := vm.GetMemory().GetChart()
				if !cpuChart.GetHasPlaybackOffset() || !memChart.GetHasPlaybackOffset() {
					t.Fatalf("expected HasPlaybackOffset on both charts")
				}
				if cpuChart.GetPlaybackOffsetMs() != memChart.GetPlaybackOffsetMs() {
					t.Fatalf("CPU/Memory offset mismatch: %d vs %d", cpuChart.GetPlaybackOffsetMs(), memChart.GetPlaybackOffsetMs())
				}
				// Expect offset ≈ p90(phi + down) + 2000 + 300, well within [2000, 5000].
				off := cpuChart.GetPlaybackOffsetMs()
				if off < 2500 || off > 3800 {
					t.Fatalf("unexpected playback_offset_ms = %d", off)
				}
			},
		},
		{
			name:           "occasional_3s_delay_spike_bounded_and_non_overlapping",
			initialWatchMs: daemonEpoch + 200, // arrives at +300 (already locked)
			polls:          30,
			includeServed:  true,
			upDownForPoll: func(i int) (int64, int64) {
				if i == 5 {
					return 100, 3_000 // single 3s downlink spike
				}
				return 100, 100
			},
			assertFinal: func(t *testing.T, phases []int64, _ []int64, vm *corev1.MachineStatusViewModel) {
				off := vm.GetCpu().GetChart().GetPlaybackOffsetMs()
				if off > machine.PollIntervalLiveMs+machine.PlaybackMaxExtraMs {
					t.Fatalf("offset %d exceeded cap", off)
				}
				// Once the spike and its post-spike phase recovery age out of the 20-sample window,
				// offset relaxes back to steady state (~2700ms).
				if off < 2600 || off > 2800 {
					t.Fatalf("expected steady offset in [2600, 2800] after spike ages out, got %d", off)
				}
				lastPhi := phases[len(phases)-1]
				if lastPhi < 260 || lastPhi > 340 {
					t.Fatalf("expected phase to recover into [260, 340] after 3s spike, got %v", phases)
				}
			},
		},
		{
			name:           "no_served_ms_keeps_fixed_2s_cadence",
			initialWatchMs: daemonEpoch + 1100,
			polls:          6,
			includeServed:  false,
			upDownForPoll:  func(int) (int64, int64) { return 100, 150 },
			assertFinal: func(t *testing.T, _ []int64, delays []int64, vm *corev1.MachineStatusViewModel) {
				for i, d := range delays {
					// Fixed 2000ms start-to-start minus 250ms RTT = 1750ms every time.
					if d != 1750 {
						t.Fatalf("poll %d delay = %d, want fixed 1750 without served_ms", i, d)
					}
				}
				if !vm.GetCpu().GetChart().GetHasPlaybackOffset() {
					t.Fatal("expected playback_offset_ms even when daemon omits served_ms")
				}
				if off := vm.GetCpu().GetChart().GetPlaybackOffsetMs(); off < 2000 || off > 5000 {
					t.Fatalf("offset %d out of [2000, 5000]", off)
				}
			},
		},
		{
			name:           "phase_wraparound_near_0_2000_converges_smoothly",
			initialWatchMs: daemonEpoch + 1850, // arrives at daemon at +1950 (phi=1950, 50ms before tick)
			polls:          8,
			includeServed:  true,
			upDownForPoll:  func(int) (int64, int64) { return 100, 100 },
			assertFinal: func(t *testing.T, phases []int64, delays []int64, _ *corev1.MachineStatusViewModel) {
				// First step from phi=1950: err=+350 -> adj=+175 -> start-to-start 2175 -> delay 1975.
				if delays[0] != 1975 {
					t.Fatalf("first wrap delay = %d, want 1975 (smoothly delaying across 0/2000 boundary)", delays[0])
				}
				lastPhi := phases[len(phases)-1]
				if lastPhi < 260 || lastPhi > 340 {
					t.Fatalf("expected wraparound convergence into [260, 340], got phases %v", phases)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := setupLivePollCore(t, tc.initialWatchMs-100)
			now := tc.initialWatchMs
			batch := c.Dispatch(&corev1.Event{
				NowMs: now,
				Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
					MachineStatusWatch: &corev1.MachineStatusWatchEvent{
						WatcherId: "w-test",
						MachineId: "m-1",
						Visible:   true,
						Mode:      corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE,
					},
				}}},
			})

			var phases []int64
			var delays []int64
			for i := 0; i < tc.polls; i++ {
				dc := findMachineStatusCmd(batch.Effects)
				if dc == nil {
					t.Fatalf("poll %d: expected GetMachineStatus dispatch", i)
				}
				// Verify RPC timeout schedule is always 15s while busy.
				timeoutSched := findNextPollSchedule(batch.Effects)
				if timeoutSched == nil || timeoutSched.DelayMs != machine.RPCTimeoutMs {
					t.Fatalf("poll %d: expected 15s timeout schedule while busy, got %+v", i, timeoutSched)
				}

				upMs, downMs := tc.upDownForPoll(i)
				arriveAtDaemon := now + upMs
				recvMs := arriveAtDaemon + downMs
				st := daemonSnapshot(arriveAtDaemon, tc.includeServed)
				phases = append(phases, (arriveAtDaemon-st.ObservedMs)%machine.PollIntervalLiveMs)

				settled := settleMachineStatus(c, dc, recvMs, st)
				sched := findNextPollSchedule(settled.Effects)
				if sched == nil {
					t.Fatalf("poll %d: expected next ScheduleMachinePoll effect", i)
				}
				delays = append(delays, sched.DelayMs)

				now = recvMs + sched.DelayMs
				batch = c.Dispatch(&corev1.Event{
					NowMs: now,
					Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusPollTick{
						MachineStatusPollTick: &corev1.MachineStatusPollTickEvent{
							MachineId:  "m-1",
							Generation: sched.Generation,
						},
					}}},
				})
			}

			tc.assertFinal(t, phases, delays, viewMachineStatus(t, c))
		})
	}
}

func TestMachineStatusVisibilityToggleResetsPlaybackBuffer(t *testing.T) {
	const daemonEpoch = int64(200_000)
	c, _ := setupLivePollCore(t, daemonEpoch-100)

	// Start visible with high downlink delay (2500ms) so offset builds up near cap.
	now := daemonEpoch + 200
	batch := c.Dispatch(&corev1.Event{
		NowMs: now,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: "w-test",
				MachineId: "m-1",
				Visible:   true,
				Mode:      corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE,
			},
		}}},
	})
	dc := findMachineStatusCmd(batch.Effects)
	if dc == nil {
		t.Fatal("expected initial poll")
	}
	settleMachineStatus(c, dc, daemonEpoch+2800, &v1.MachineStatus{
		ObservedMs: daemonEpoch,
		ServedMs:   daemonEpoch + 300,
		CpuPercent: 20,
		Cores:      8,
		Samples:    []*v1.MachineSample{{TimeMs: daemonEpoch, CpuPercent: 20}},
	})
	highOffset := viewMachineStatus(t, c).GetCpu().GetChart().GetPlaybackOffsetMs()
	if highOffset < 4500 {
		t.Fatalf("expected high pre-hide offset >= 4500, got %d", highOffset)
	}

	// Hide page: playback buffer must reset and pending poll must be cancelled.
	hideBatch := c.Dispatch(&corev1.Event{
		NowMs: daemonEpoch + 3000,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: "w-test",
				MachineId: "m-1",
				Visible:   false,
				Mode:      corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE,
			},
		}}},
	})
	var cancelled bool
	for _, eff := range hideBatch.Effects {
		if sp := eff.GetTransport().GetScheduleMachinePoll(); sp != nil && sp.MachineId == "m-1" && sp.Cancel {
			cancelled = true
		}
	}
	if !cancelled {
		t.Fatal("expected hiding MachineStatus to cancel scheduled poll")
	}
	if viewMachineStatus(t, c).GetCpu().GetChart().GetHasPlaybackOffset() {
		t.Fatal("expected HasPlaybackOffset=false immediately after visibility hide reset")
	}

	// Become visible again with low latency (100ms down): offset must reflect only fresh sample.
	resumeAt := daemonEpoch + 10_200
	resumeBatch := c.Dispatch(&corev1.Event{
		NowMs: resumeAt,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: "w-test",
				MachineId: "m-1",
				Visible:   true,
				Mode:      corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE,
			},
		}}},
	})
	dc2 := findMachineStatusCmd(resumeBatch.Effects)
	if dc2 == nil {
		t.Fatal("expected immediate poll on visibility resume")
	}
	settleMachineStatus(c, dc2, daemonEpoch+10_400, &v1.MachineStatus{
		ObservedMs: daemonEpoch + 10_000,
		ServedMs:   daemonEpoch + 10_300,
		CpuPercent: 25,
		Cores:      8,
		Samples:    []*v1.MachineSample{{TimeMs: daemonEpoch + 10_000, CpuPercent: 25}},
	})
	freshOffset := viewMachineStatus(t, c).GetCpu().GetChart().GetPlaybackOffsetMs()
	if freshOffset != 2700 {
		t.Fatalf("expected fresh post-resume offset = 2700 (not tainted by pre-hide 4500+), got %d", freshOffset)
	}
}

func TestMachineStatusMainMetricSwapAndStepScrub(t *testing.T) {
	daemonEpoch := int64(1_760_000_000_000)
	c, _ := setupLivePollCore(t, daemonEpoch-100)

	// Initially loading (no data yet).
	if got := viewMachineStatus(t, c).GetScreenState(); got != corev1.MachineStatusScreenState_MACHINE_STATUS_SCREEN_STATE_LOADING {
		t.Fatalf("initial screen_state = %v, want LOADING", got)
	}

	batch := c.Dispatch(&corev1.Event{
		NowMs: daemonEpoch + 10_000,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: "w-swap",
				MachineId: "m-1",
				Visible:   true,
				Mode:      corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE,
			},
		}}},
	})
	dc := findMachineStatusCmd(batch.Effects)
	if dc == nil {
		t.Fatal("expected initial poll command")
	}
	settleMachineStatus(c, dc, daemonEpoch+10_200, &v1.MachineStatus{
		ObservedMs:       daemonEpoch + 10_000,
		CpuPercent:       40,
		Cores:            8,
		MemoryUsedBytes:  8 * 1024 * 1024 * 1024,
		MemoryTotalBytes: 16 * 1024 * 1024 * 1024,
		Samples: []*v1.MachineSample{
			{TimeMs: daemonEpoch + 4_000, CpuPercent: 10, MemoryUsedBytes: 4 * 1024 * 1024 * 1024},
			{TimeMs: daemonEpoch + 6_000, CpuPercent: 20, MemoryUsedBytes: 5 * 1024 * 1024 * 1024},
			{TimeMs: daemonEpoch + 8_000, CpuPercent: 30, MemoryUsedBytes: 6 * 1024 * 1024 * 1024},
			{TimeMs: daemonEpoch + 10_000, CpuPercent: 40, MemoryUsedBytes: 8 * 1024 * 1024 * 1024},
		},
		Sessions: []*v1.ResourceUsage{
			{Id: "u1", Executable: "codex", CpuPercent: 80, MemoryBytes: 1 * 1024 * 1024 * 1024},
			{Id: "u2", Executable: "claude", CpuPercent: 20, MemoryBytes: 4 * 1024 * 1024 * 1024},
		},
	})

	vm := viewMachineStatus(t, c)
	if vm.ScreenState != corev1.MachineStatusScreenState_MACHINE_STATUS_SCREEN_STATE_READY {
		t.Fatalf("expected READY, got %v", vm.ScreenState)
	}
	if vm.MainMetric != corev1.MachineChartKind_MACHINE_CHART_KIND_CPU {
		t.Fatalf("expected default CPU main_metric, got %v", vm.MainMetric)
	}
	if vm.TopUsage.Rows[0].BarFraction != 1.0 || vm.TopUsage.Rows[0].GetValueText().GetLiteral() != "80%" {
		t.Fatalf("expected CPU bar/value on row 0, got %+v", vm.TopUsage.Rows[0])
	}

	// Step left on CPU enters scrub at index 2 (n-2), updates StatusBadge to scrub age, enables canStepNext.
	c.Dispatch(&corev1.Event{
		NowMs: daemonEpoch + 10_210,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusScrub{
			MachineStatusScrub: &corev1.MachineStatusScrubEvent{
				MachineId: "m-1",
				Kind:      corev1.MachineChartKind_MACHINE_CHART_KIND_CPU,
				StepDelta: -1,
			},
		}}},
	})
	vm = viewMachineStatus(t, c)
	if !vm.Cpu.Chart.HasScrub || vm.Cpu.Chart.ScrubIndex != 2 || !vm.Cpu.Chart.CanStepNext {
		t.Fatalf("expected CPU scrub at index 2 with canStepNext, got %+v", vm.Cpu.Chart)
	}
	if vm.GetStatusBadge().GetKey() != "machine_status.seconds_ago" {
		t.Fatalf("expected StatusBadge to show scrub age, got %+v", vm.StatusBadge)
	}

	// Switching main metric to MEMORY clears active scrub and flips top usage rows to memory bars/values.
	swapBatch := c.Dispatch(&corev1.Event{
		NowMs: daemonEpoch + 10_220,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusMainMetric{
			MachineStatusMainMetric: &corev1.MachineStatusMainMetricEvent{
				MachineId: "m-1",
				Metric:    corev1.MachineChartKind_MACHINE_CHART_KIND_MEMORY,
			},
		}}},
	})
	if len(swapBatch.Effects) == 0 {
		t.Fatal("expected render effect when switching main metric")
	}
	vm = viewMachineStatus(t, c)
	if vm.MainMetric != corev1.MachineChartKind_MACHINE_CHART_KIND_MEMORY {
		t.Fatalf("expected MEMORY main_metric, got %v", vm.MainMetric)
	}
	if vm.Cpu.Chart.HasScrub || vm.Memory.Chart.HasScrub {
		t.Fatalf("switching main metric must clear active scrub, got cpu=%v mem=%v", vm.Cpu.Chart.HasScrub, vm.Memory.Chart.HasScrub)
	}
	if vm.GetStatusBadge().GetKey() != "machine_status.live" {
		t.Fatalf("expected StatusBadge restored to live after scrub cleared, got %+v", vm.StatusBadge)
	}
	if vm.TopUsage.Rows[0].BarFraction != 0.25 || vm.TopUsage.Rows[1].BarFraction != 1.0 || vm.TopUsage.Rows[1].GetValueText().GetKey() != "machine_status.size_gb" {
		t.Fatalf("expected MEMORY bar fractions/value_text, got r0=%+v r1=%+v", vm.TopUsage.Rows[0], vm.TopUsage.Rows[1])
	}

	// Step left then step right at n-2 exits scrub back to live.
	c.Dispatch(&corev1.Event{
		NowMs: daemonEpoch + 10_230,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusScrub{
			MachineStatusScrub: &corev1.MachineStatusScrubEvent{
				MachineId: "m-1",
				Kind:      corev1.MachineChartKind_MACHINE_CHART_KIND_MEMORY,
				StepDelta: -1,
			},
		}}},
	})
	if !viewMachineStatus(t, c).Memory.Chart.HasScrub {
		t.Fatal("expected memory scrub active after step -1")
	}
	c.Dispatch(&corev1.Event{
		NowMs: daemonEpoch + 10_240,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusScrub{
			MachineStatusScrub: &corev1.MachineStatusScrubEvent{
				MachineId: "m-1",
				Kind:      corev1.MachineChartKind_MACHINE_CHART_KIND_MEMORY,
				StepDelta: 1,
			},
		}}},
	})
	if viewMachineStatus(t, c).Memory.Chart.HasScrub {
		t.Fatal("expected memory scrub cleared after stepping right at n-2")
	}

	// Leaving the machine status page (ending LIVE watch, even while an OVERVIEW watch remains)
	// must reset MainMetric back to CPU and clear any active scrub for the next entry.
	c.Dispatch(&corev1.Event{
		NowMs: daemonEpoch + 10_245,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: "w-overview",
				MachineId: "m-1",
				Visible:   true,
				Mode:      corev1.MachinePollMode_MACHINE_POLL_MODE_OVERVIEW,
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: daemonEpoch + 10_250,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusScrub{
			MachineStatusScrub: &corev1.MachineStatusScrubEvent{
				MachineId: "m-1",
				Kind:      corev1.MachineChartKind_MACHINE_CHART_KIND_MEMORY,
				StepDelta: -1,
			},
		}}},
	})
	if !viewMachineStatus(t, c).Memory.Chart.HasScrub {
		t.Fatal("expected memory scrub active before leaving")
	}
	c.Dispatch(&corev1.Event{
		NowMs: daemonEpoch + 10_260,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: "w-swap",
				MachineId: "m-1",
				Visible:   false,
				Mode:      corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE,
			},
		}}},
	})
	// Re-enter LIVE watch: must start at CPU with scrub cleared.
	c.Dispatch(&corev1.Event{
		NowMs: daemonEpoch + 10_270,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: "w-swap-reenter",
				MachineId: "m-1",
				Visible:   true,
				Mode:      corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE,
			},
		}}},
	})
	vm = viewMachineStatus(t, c)
	if vm.MainMetric != corev1.MachineChartKind_MACHINE_CHART_KIND_CPU {
		t.Fatalf("re-entering machine status must reset main_metric to CPU, got %v", vm.MainMetric)
	}
	if vm.Cpu.Chart.HasScrub || vm.Memory.Chart.HasScrub {
		t.Fatalf("re-entering machine status must clear active scrub, got cpu=%v mem=%v", vm.Cpu.Chart.HasScrub, vm.Memory.Chart.HasScrub)
	}
}

func TestPushPrefsOptimisticWriteRollbackAndStaleOp(t *testing.T) {
	c := New()
	findPersist := func(b *corev1.EffectBatch) *corev1.PersistClientPrefsEffect {
		for _, eff := range b.Effects {
			if p := eff.GetStorage().GetPersistClientPrefs(); p != nil {
				return p
			}
		}
		return nil
	}
	viewNotif := func() *corev1.NotificationsView {
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
		if err != nil {
			t.Fatalf("View Settings: %v", err)
		}
		return vm.GetSettings().GetNotifications()
	}

	boolPtr := func(b bool) *bool { return &b }
	permPtr := func(p corev1.NotificationPermissionState) *corev1.NotificationPermissionState { return &p }
	statePtr := func(s corev1.PushRegistrationState) *corev1.PushRegistrationState { return &s }

	// 1. Hydrate sets baseline without emitting PersistClientPrefsEffect.
	bHydrate := c.Dispatch(&corev1.Event{
		NowMs: 1_000,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
			SetNotificationPref: &corev1.SetNotificationPrefEvent{
				Hydrate:         true,
				Supported:       boolPtr(true),
				Permission:      permPtr(corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED),
				PushState:       statePtr(corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE),
				NotifyAttention: boolPtr(true),
				NotifyTurnEnded: boolPtr(false),
				NotifyScheduled: boolPtr(true),
			},
		}}},
	})
	if p := findPersist(bHydrate); p != nil {
		t.Fatalf("hydrate must not emit PersistClientPrefsEffect, got %+v", p)
	}

	// 2. Toggle emits optimistic PersistClientPrefsEffect with non-zero push_apply_op_id.
	bToggle1 := c.Dispatch(&corev1.Event{
		NowMs: 1_100,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
			SetNotificationPref: &corev1.SetNotificationPrefEvent{NotifyTurnEnded: boolPtr(true)},
		}}},
	})
	p1 := findPersist(bToggle1)
	if p1 == nil || p1.PushApplyOpId == 0 || !p1.NotifyAttention || !p1.NotifyTurnEnded || !p1.NotifyScheduled {
		t.Fatalf("expected optimistic persist with push_apply_op_id > 0, got %+v", p1)
	}

	// 2b. Re-hydrating (e.g. Settings re-mount reading optimistically written localStorage)
	// while op1 is in flight MUST NOT overwrite the committed rollback baseline.
	bRehydrate := c.Dispatch(&corev1.Event{
		NowMs: 1_150,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
			SetNotificationPref: &corev1.SetNotificationPrefEvent{
				Hydrate:         true,
				Supported:       boolPtr(true),
				Permission:      permPtr(corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED),
				PushState:       statePtr(corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE),
				NotifyAttention: boolPtr(true),
				NotifyTurnEnded: boolPtr(true), // optimistic value from localStorage
				NotifyScheduled: boolPtr(true),
			},
		}}},
	})
	if p := findPersist(bRehydrate); p != nil {
		t.Fatalf("re-hydrate must not emit persist, got %+v", p)
	}

	// 3. Failure rolls back to committed baseline and emits revert PersistClientPrefsEffect with push_apply_op_id=0.
	bFail1 := c.Dispatch(&corev1.Event{
		NowMs: 1_200,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
			PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
				OpId:        p1.PushApplyOpId,
				Ok:          false,
				Supported:   true,
				Permission:  corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
				PushState:   corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
				ErrorDetail: "push denied",
			},
		}}},
	})
	pRev := findPersist(bFail1)
	if pRev == nil || pRev.PushApplyOpId != 0 || !pRev.NotifyAttention || pRev.NotifyTurnEnded || !pRev.NotifyScheduled {
		t.Fatalf("expected rollback persist with push_apply_op_id=0 and committed prefs, got %+v", pRev)
	}
	if n := viewNotif(); n.NotifyTurnEnded || n.PushState != corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED || len(n.Banners) != 1 || !n.Banners[0].ErrorTone {
		t.Fatalf("unexpected rolled-back view: %+v", n)
	}

	// 4. Rapid double-toggle: op2 succeeds, op3 fails -> rolls back to op2's committed prefs (not initial!).
	p2 := findPersist(c.Dispatch(&corev1.Event{
		NowMs: 1_300,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
			SetNotificationPref: &corev1.SetNotificationPrefEvent{NotifyTurnEnded: boolPtr(true)},
		}}},
	}))
	p3 := findPersist(c.Dispatch(&corev1.Event{
		NowMs: 1_310,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
			SetNotificationPref: &corev1.SetNotificationPrefEvent{NotifyScheduled: boolPtr(false)},
		}}},
	}))
	if p2 == nil || p3 == nil || p3.PushApplyOpId <= p2.PushApplyOpId {
		t.Fatalf("expected strictly increasing push_apply_op_id: p2=%+v p3=%+v", p2, p3)
	}
	// op2 succeeds (stale relative to op3, so no UI clobber, but advances committed baseline).
	bOk2 := c.Dispatch(&corev1.Event{
		NowMs: 1_320,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
			PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
				OpId:       p2.PushApplyOpId,
				Ok:         true,
				Supported:  true,
				Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
				PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE,
			},
		}}},
	})
	if findPersist(bOk2) != nil {
		t.Fatalf("stale op2 completion must not emit persist")
	}
	// op3 fails -> rolls back to op2's committed state {attention:true, turns:true, scheduled:true}.
	bFail3 := c.Dispatch(&corev1.Event{
		NowMs: 1_330,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
			PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
				OpId:        p3.PushApplyOpId,
				Ok:          false,
				Supported:   true,
				Permission:  corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
				PushState:   corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
				ErrorDetail: "timeout",
			},
		}}},
	})
	pRev3 := findPersist(bFail3)
	if pRev3 == nil || pRev3.PushApplyOpId != 0 || !pRev3.NotifyAttention || !pRev3.NotifyTurnEnded || !pRev3.NotifyScheduled {
		t.Fatalf("expected rollback to op2 committed prefs, got %+v", pRev3)
	}

	// 5. Explicit apply_push transitions PushState -> REGISTERING and allocates a new op_id.
	bRetry := c.Dispatch(&corev1.Event{
		NowMs: 1_400,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
			SetNotificationPref: &corev1.SetNotificationPrefEvent{ApplyPush: true},
		}}},
	})
	pRetry := findPersist(bRetry)
	if pRetry == nil || pRetry.PushApplyOpId <= p3.PushApplyOpId {
		t.Fatalf("expected apply_push to emit new push_apply_op_id, got %+v", pRetry)
	}
	if n := viewNotif(); n.PushState != corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_REGISTERING || len(n.Banners) != 0 {
		t.Fatalf("expected REGISTERING with cleared error, got %+v", n)
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1_410,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
			PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
				OpId:       pRetry.PushApplyOpId,
				Ok:         true,
				Supported:  true,
				Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
				PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE,
			},
		}}},
	})
	if n := viewNotif(); n.PushState != corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE || len(n.Banners) != 0 {
		t.Fatalf("expected ACTIVE after retry commit, got %+v", n)
	}
}

// F7: Out-of-order / dropped PushPrefsApplied receipts must not permanently wedge
// preserveInFlight or desync PushPrefsCommitted from UI, and pre-hydrate ApplyPush
// must still capture the first Hydrate's persisted baseline for failure rollback.
func TestPushPrefsOutOfOrderAndPreHydrateApply(t *testing.T) {
	boolPtr := func(v bool) *bool { return &v }
	statePtr := func(v corev1.PushRegistrationState) *corev1.PushRegistrationState { return &v }
	findPersist := func(b *corev1.EffectBatch) *corev1.PersistClientPrefsEffect {
		for _, eff := range b.Effects {
			if p := eff.GetStorage().GetPersistClientPrefs(); p != nil {
				return p
			}
		}
		return nil
	}

	t.Run("out_of_order_or_dropped_op1_does_not_wedge_hydrate_or_desync_committed", func(t *testing.T) {
		c := New()
		viewNotif := func() *corev1.NotificationsView {
			vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
			if err != nil {
				t.Fatalf("view settings: %v", err)
			}
			return vm.GetSettings().GetNotifications()
		}
		// Hydrate baseline {false, false, false}.
		c.Dispatch(&corev1.Event{
			NowMs: 1_000,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{
					Hydrate:         true,
					Supported:       boolPtr(true),
					PushState:       statePtr(corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE),
					NotifyAttention: boolPtr(false),
					NotifyTurnEnded: boolPtr(false),
					NotifyScheduled: boolPtr(false),
				},
			}}},
		})
		// Emit op1 (attention=true) and op2 (turnEnded=true).
		p1 := findPersist(c.Dispatch(&corev1.Event{
			NowMs: 1_100,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{NotifyAttention: boolPtr(true)},
			}}},
		}))
		p2 := findPersist(c.Dispatch(&corev1.Event{
			NowMs: 1_110,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{NotifyTurnEnded: boolPtr(true)},
			}}},
		}))
		if p1 == nil || p2 == nil || p2.PushApplyOpId <= p1.PushApplyOpId {
			t.Fatalf("expected op1 < op2, got p1=%+v p2=%+v", p1, p2)
		}

		// op2 completes FIRST with Ok=false (e.g., op1 dropped or reordered by shell).
		c.Dispatch(&corev1.Event{
			NowMs: 1_200,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:      p2.PushApplyOpId,
					Ok:        false,
					Supported: true,
					PushState: corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
				},
			}}},
		})
		if n := viewNotif(); n.NotifyAttention || n.NotifyTurnEnded || n.NotifyScheduled {
			t.Fatalf("expected rollback to {false,false,false}, got %+v", n)
		}

		// Late op1(Ok=true) arriving after op2 settled must NOT corrupt PushPrefsCommitted.
		c.Dispatch(&corev1.Event{
			NowMs: 1_210,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:      p1.PushApplyOpId,
					Ok:        true,
					Supported: true,
					PushState: corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE,
				},
			}}},
		})
		if c.m.ensureSettings().PushPrefsCommitted.Attention {
			t.Fatalf("F7: late op1(Ok=true) after op2 failure must not desync PushPrefsCommitted from UI: %+v", c.m.ensureSettings().PushPrefsCommitted)
		}

		// Subsequent Hydrate=true must NOT be swallowed by stale InFlightPushPrefs!
		c.Dispatch(&corev1.Event{
			NowMs: 1_300,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{
					Hydrate:         true,
					NotifyScheduled: boolPtr(true),
					PushState:       statePtr(corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE),
				},
			}}},
		})
		if n := viewNotif(); !n.NotifyScheduled || n.PushState != corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE {
			t.Fatalf("F7: Hydrate=true after op2 settled was swallowed, got %+v", n)
		}
	})

	t.Run("pre_hydrate_apply_push_captures_initial_hydrate_baseline_for_rollback", func(t *testing.T) {
		c := New()
		viewNotif := func() *corev1.NotificationsView {
			vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
			if err != nil {
				t.Fatalf("view settings: %v", err)
			}
			return vm.GetSettings().GetNotifications()
		}
		// User triggers ApplyPush=true BEFORE first Hydrate arrives.
		p1 := findPersist(c.Dispatch(&corev1.Event{
			NowMs: 2_000,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{
					ApplyPush:       true,
					NotifyAttention: boolPtr(true),
					NotifyTurnEnded: boolPtr(false),
					NotifyScheduled: boolPtr(false),
				},
			}}},
		}))
		if p1 == nil || p1.PushApplyOpId == 0 {
			t.Fatalf("expected ApplyPush to emit op_id, got %+v", p1)
		}
		// Initial Hydrate arrives from persisted storage with {false, true, false}.
		c.Dispatch(&corev1.Event{
			NowMs: 2_050,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{
					Hydrate:         true,
					NotifyAttention: boolPtr(false),
					NotifyTurnEnded: boolPtr(true),
					NotifyScheduled: boolPtr(false),
				},
			}}},
		})
		// While op1 is in-flight, UI preserves user's optimistic toggle {true, false, false}.
		if n := viewNotif(); !n.NotifyAttention || n.NotifyTurnEnded {
			t.Fatalf("expected in-flight UI preserved during initial Hydrate, got %+v", n)
		}
		// op1 fails -> must roll back to the persisted baseline {false, true, false}, NOT {false, false, false}!
		c.Dispatch(&corev1.Event{
			NowMs: 2_100,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:      p1.PushApplyOpId,
					Ok:        false,
					Supported: true,
					PushState: corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
				},
			}}},
		})
		if n := viewNotif(); n.NotifyAttention || !n.NotifyTurnEnded || n.NotifyScheduled {
			t.Fatalf("F7: expected rollback to hydrated baseline {false,true,false}, got %+v", n)
		}
	})

	t.Run("out_of_order_failure_ack_preserves_earlier_in_flight_op", func(t *testing.T) {
		c := New()
		defer c.Close()
		viewNotif := func() *corev1.NotificationsView {
			vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
			if err != nil {
				t.Fatalf("view settings: %v", err)
			}
			return vm.GetSettings().GetNotifications()
		}
		// Hydrate baseline {false, false, true}.
		c.Dispatch(&corev1.Event{
			NowMs: 3_000,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{
					Hydrate:         true,
					Supported:       boolPtr(true),
					PushState:       statePtr(corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE),
					NotifyAttention: boolPtr(false),
					NotifyTurnEnded: boolPtr(false),
					NotifyScheduled: boolPtr(true),
				},
			}}},
		})
		// Emit op1 (attention=true), op2 (turnEnded=true), op3 (scheduled=false).
		p1 := findPersist(c.Dispatch(&corev1.Event{
			NowMs: 3_100,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{NotifyAttention: boolPtr(true)},
			}}},
		}))
		p2 := findPersist(c.Dispatch(&corev1.Event{
			NowMs: 3_110,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{NotifyTurnEnded: boolPtr(true)},
			}}},
		}))
		p3 := findPersist(c.Dispatch(&corev1.Event{
			NowMs: 3_120,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{NotifyScheduled: boolPtr(false)},
			}}},
		}))
		if p1 == nil || p2 == nil || p3 == nil || !(p1.PushApplyOpId < p2.PushApplyOpId && p2.PushApplyOpId < p3.PushApplyOpId) {
			t.Fatalf("expected op1 < op2 < op3, got p1=%+v p2=%+v p3=%+v", p1, p2, p3)
		}

		// op2 fails out of order BEFORE op1 returns: must NOT delete op1 from InFlightPushPrefs.
		c.Dispatch(&corev1.Event{
			NowMs: 3_200,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:      p2.PushApplyOpId,
					Ok:        false,
					Supported: true,
					PushState: corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
				},
			}}},
		})
		// op1 then succeeds -> must advance PushPrefsCommitted to {true, false, true}.
		c.Dispatch(&corev1.Event{
			NowMs: 3_210,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:      p1.PushApplyOpId,
					Ok:        true,
					Supported: true,
					PushState: corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE,
				},
			}}},
		})
		// op3 fails -> must roll back to op1's committed {true, false, true}, NOT {false, false, true}.
		bFail3 := c.Dispatch(&corev1.Event{
			NowMs: 3_220,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:      p3.PushApplyOpId,
					Ok:        false,
					Supported: true,
					PushState: corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
				},
			}}},
		})
		pRev := findPersist(bFail3)
		if pRev == nil || pRev.PushApplyOpId != 0 || !pRev.NotifyAttention || pRev.NotifyTurnEnded || !pRev.NotifyScheduled {
			t.Fatalf("expected rollback persist to op1 committed {true,false,true}, got %+v", pRev)
		}
		if n := viewNotif(); !n.NotifyAttention || n.NotifyTurnEnded || !n.NotifyScheduled {
			t.Fatalf("expected view rolled back to op1 committed {true,false,true}, got %+v", n)
		}
	})
}

func TestPushRegistrationRetryBackoff(t *testing.T) {
	boolPtr := func(v bool) *bool { return &v }
	statePtr := func(v corev1.PushRegistrationState) *corev1.PushRegistrationState { return &v }
	findSchedule := func(b *corev1.EffectBatch) *corev1.ScheduleTimerEffect {
		for _, eff := range b.Effects {
			if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_PUSH_RETRY {
				return st
			}
		}
		return nil
	}
	findCancel := func(b *corev1.EffectBatch) *corev1.CancelTimerEffect {
		for _, eff := range b.Effects {
			if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Kind == corev1.TimerKind_TIMER_KIND_PUSH_RETRY {
				return ct
			}
		}
		return nil
	}
	hasSyncPush := func(b *corev1.EffectBatch) bool {
		for _, eff := range b.Effects {
			if eff.GetStorage().GetSyncPushSubscription() != nil {
				return true
			}
		}
		return false
	}
	findPersist := func(b *corev1.EffectBatch) *corev1.PersistClientPrefsEffect {
		for _, eff := range b.Effects {
			if p := eff.GetStorage().GetPersistClientPrefs(); p != nil {
				return p
			}
		}
		return nil
	}

	t.Run("backoff_curve_30s_to_300s_and_reset_on_success", func(t *testing.T) {
		c := New()
		defer c.Close()

		c.Dispatch(&corev1.Event{
			NowMs: 1_000,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{
					Hydrate:         true,
					Supported:       boolPtr(true),
					PushState:       statePtr(corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE),
					NotifyAttention: boolPtr(true),
					NotifyTurnEnded: boolPtr(false),
					NotifyScheduled: boolPtr(true),
				},
			}}},
		})

		wantDelays := []int64{30_000, 60_000, 120_000, 240_000, 300_000, 300_000}
		now := int64(2_000)
		var lastTimer *corev1.ScheduleTimerEffect
		for i, want := range wantDelays {
			bFail := c.Dispatch(&corev1.Event{
				NowMs: now,
				Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
					PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
						OpId:       0,
						Ok:         false,
						Supported:  true,
						Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
						PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
						Retryable:  true,
					},
				}}},
			})
			if findPersist(bFail) != nil {
				t.Fatalf("step %d: op_id=0 sync failure must not emit PersistClientPrefsEffect", i)
			}
			st := findSchedule(bFail)
			if st == nil || st.DelayMs != want {
				t.Fatalf("step %d: expected TIMER_KIND_PUSH_RETRY delay=%d, got %+v", i, want, st)
			}
			lastTimer = st

			now += want
			bFire := c.Dispatch(&corev1.Event{
				NowMs: now,
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
					TimerFired: &corev1.TimerFiredEvent{TimerId: st.TimerId, Kind: st.Kind, Key: st.Key},
				}}},
			})
			if !hasSyncPush(bFire) {
				t.Fatalf("step %d: expected SyncPushSubscriptionEffect on timer fire", i)
			}
			if findPersist(bFire) != nil {
				t.Fatalf("step %d: retry timer fire must not emit PersistClientPrefsEffect", i)
			}
		}

		// Success clears FAILED state and resets backoff to 30s.
		bOk := c.Dispatch(&corev1.Event{
			NowMs: now + 100,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:       0,
					Ok:         true,
					Supported:  true,
					Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
					PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE,
				},
			}}},
		})
		if findSchedule(bOk) != nil {
			t.Fatalf("expected no retry timer on success")
		}
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
		if err != nil {
			t.Fatalf("view settings: %v", err)
		}
		if vm.GetSettings().GetNotifications().GetPushState() != corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE {
			t.Fatalf("expected ACTIVE after recovery, got %+v", vm.GetSettings().GetNotifications())
		}
		// Stale timer firing does nothing.
		if bStale := c.Dispatch(&corev1.Event{
			NowMs: now + 200,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{TimerId: lastTimer.TimerId, Kind: lastTimer.Kind, Key: lastTimer.Key},
			}}},
		}); hasSyncPush(bStale) {
			t.Fatalf("stale timer must not emit SyncPushSubscriptionEffect")
		}
		// Next retryable failure starts fresh at 30s.
		bFresh := c.Dispatch(&corev1.Event{
			NowMs: now + 300,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:       0,
					Ok:         false,
					Supported:  true,
					Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
					PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
					Retryable:  true,
				},
			}}},
		})
		if st := findSchedule(bFresh); st == nil || st.DelayMs != 30_000 {
			t.Fatalf("expected reset backoff to 30_000, got %+v", st)
		}
		// Non-retryable failure cancels pending retry timer.
		bPerm := c.Dispatch(&corev1.Event{
			NowMs: now + 400,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:       0,
					Ok:         false,
					Supported:  true,
					Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
					PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
					Retryable:  false,
				},
			}}},
		})
		if findCancel(bPerm) == nil || findSchedule(bPerm) != nil {
			t.Fatalf("non-retryable failure must cancel prior retry and not schedule another")
		}
	})

	t.Run("user_pref_change_supersedes_retry_and_op_retryable_failure_preserves_prefs_and_retries", func(t *testing.T) {
		c := New()
		defer c.Close()

		c.Dispatch(&corev1.Event{
			NowMs: 1_000,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{
					Hydrate:         true,
					Supported:       boolPtr(true),
					PushState:       statePtr(corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE),
					NotifyAttention: boolPtr(true),
					NotifyTurnEnded: boolPtr(false),
					NotifyScheduled: boolPtr(true),
				},
			}}},
		})
		// Schedule retry timer (30s) via sync failure.
		bSyncFail := c.Dispatch(&corev1.Event{
			NowMs: 1_100,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:       0,
					Ok:         false,
					Supported:  true,
					Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
					PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
					Retryable:  true,
				},
			}}},
		})
		if findSchedule(bSyncFail) == nil {
			t.Fatal("expected initial push retry timer")
		}

		// User toggles turnEnded=true -> cancels pending retry timer and emits PersistClientPrefsEffect(op_id > 0).
		bToggle := c.Dispatch(&corev1.Event{
			NowMs: 1_200,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{NotifyTurnEnded: boolPtr(true)},
			}}},
		})
		if findCancel(bToggle) == nil {
			t.Fatal("expected user pref change to cancel pending push retry timer")
		}
		p := findPersist(bToggle)
		if p == nil || p.PushApplyOpId == 0 {
			t.Fatalf("expected PersistClientPrefsEffect with push_apply_op_id > 0, got %+v", p)
		}

		// Stale op_id=0 receipt arriving while op is in flight must be ignored.
		bStaleSync := c.Dispatch(&corev1.Event{
			NowMs: 1_210,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:       0,
					Ok:         false,
					Supported:  true,
					Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
					PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
					Retryable:  true,
				},
			}}},
		})
		if findSchedule(bStaleSync) != nil {
			t.Fatal("op_id=0 receipt while push_apply_op_id is in flight must be ignored")
		}

		// op fails with retryable=true -> keeps user choice {true,true,true} (NO rollback persist!)
		// AND schedules fresh 30s retry in foreground.
		bFail := c.Dispatch(&corev1.Event{
			NowMs: 1_300,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:       p.PushApplyOpId,
					Ok:         false,
					Supported:  true,
					Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
					PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
					Retryable:  true,
				},
			}}},
		})
		if pRev := findPersist(bFail); pRev != nil {
			t.Fatalf("retryable op failure must NOT emit rollback PersistClientPrefsEffect, got %+v", pRev)
		}
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
		if err != nil {
			t.Fatalf("view settings: %v", err)
		}
		if n := vm.GetSettings().GetNotifications(); !n.NotifyAttention || !n.NotifyTurnEnded || !n.NotifyScheduled || n.PushState != corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED {
			t.Fatalf("expected user choice {true,true,true} preserved with FAILED state, got %+v", n)
		}
		st := findSchedule(bFail)
		if st == nil || st.DelayMs != 30_000 {
			t.Fatalf("expected fresh 30_000 retry timer after retryable op failure, got %+v", st)
		}

		// Retry timer fires -> emits SyncPushSubscriptionEffect; op_id=0 ok=true commits {true,true,true}.
		bFire := c.Dispatch(&corev1.Event{
			NowMs: 31_300,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{TimerId: st.TimerId, Kind: st.Kind, Key: st.Key},
			}}},
		})
		if !hasSyncPush(bFire) {
			t.Fatal("expected SyncPushSubscriptionEffect on retry timer fire")
		}
		c.Dispatch(&corev1.Event{
			NowMs: 31_400,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:       0,
					Ok:         true,
					Supported:  true,
					Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
					PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE,
				},
			}}},
		})
		// Now a subsequent permanent failure on scheduled=false must roll back to newly committed {true,true,true}.
		p2 := findPersist(c.Dispatch(&corev1.Event{
			NowMs: 31_500,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{NotifyScheduled: boolPtr(false)},
			}}},
		}))
		if p2 == nil || p2.PushApplyOpId == 0 {
			t.Fatalf("expected second toggle op, got %+v", p2)
		}
		bPermFail := c.Dispatch(&corev1.Event{
			NowMs: 31_600,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:       p2.PushApplyOpId,
					Ok:         false,
					Supported:  true,
					Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
					PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
					Retryable:  false,
				},
			}}},
		})
		pRev2 := findPersist(bPermFail)
		if pRev2 == nil || pRev2.PushApplyOpId != 0 || !pRev2.NotifyAttention || !pRev2.NotifyTurnEnded || !pRev2.NotifyScheduled {
			t.Fatalf("permanent failure must roll back to committed {true,true,true}, got %+v", pRev2)
		}
	})

	t.Run("retryable_op_failure_in_background_keeps_prefs_no_timer_and_syncs_on_next_start", func(t *testing.T) {
		c, _ := setupLivePollCore(t, 20_000)

		c.Dispatch(&corev1.Event{
			NowMs: 20_100,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{
					Hydrate:         true,
					Supported:       boolPtr(true),
					PushState:       statePtr(corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_ACTIVE),
					NotifyAttention: boolPtr(true),
					NotifyTurnEnded: boolPtr(false),
					NotifyScheduled: boolPtr(true),
				},
			}}},
		})

		// User toggles turnEnded=true.
		p := findPersist(c.Dispatch(&corev1.Event{
			NowMs: 20_200,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
				SetNotificationPref: &corev1.SetNotificationPrefEvent{NotifyTurnEnded: boolPtr(true)},
			}}},
		}))
		if p == nil || p.PushApplyOpId == 0 {
			t.Fatalf("expected push_apply_op_id > 0, got %+v", p)
		}

		// App transitions to background & stops while op is in flight (Android onStop).
		c.Dispatch(&corev1.Event{
			NowMs: 20_250,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND},
			}}},
		})
		c.Dispatch(&corev1.Event{
			NowMs: 20_260,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
			}}},
		})

		// Shell reports interrupted op with ok=false, retryable=true.
		bInterrupted := c.Dispatch(&corev1.Event{
			NowMs: 20_270,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:       p.PushApplyOpId,
					Ok:         false,
					Supported:  true,
					Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
					PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
					Retryable:  true,
				},
			}}},
		})
		if pRev := findPersist(bInterrupted); pRev != nil {
			t.Fatalf("background interrupted op must NOT roll back prefs, got %+v", pRev)
		}
		if st := findSchedule(bInterrupted); st != nil {
			t.Fatalf("background interrupted op must NOT schedule retry timer, got %+v", st)
		}
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
		if err != nil {
			t.Fatalf("view settings: %v", err)
		}
		if n := vm.GetSettings().GetNotifications(); !n.NotifyTurnEnded || n.PushState != corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED {
			t.Fatalf("expected turnEnded=true preserved with FAILED state, got %+v", n)
		}

		// Next foreground START -> StreamReady emits SyncPushSubscriptionEffect to sync preserved toggle.
		bStart := c.Dispatch(&corev1.Event{
			NowMs:  30_000,
			MonoMs: 30_000,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		legID := testrelay.FindOpenStreamLeg(bStart.Effects)
		bReady := c.Dispatch(&corev1.Event{
			NowMs:  30_100,
			MonoMs: 30_100,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
				StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: 30_100},
			}}},
		})
		if !hasSyncPush(bReady) {
			t.Fatalf("expected SyncPushSubscriptionEffect on next START -> StreamReady, got %+v", bReady.Effects)
		}
	})

	t.Run("background_suppresses_retry_and_network_available_triggers_immediate_sync", func(t *testing.T) {
		c, _ := setupLivePollCore(t, 10_000)
		// Record initial network signature ("wifi-1") before push failure.
		c.Dispatch(&corev1.Event{
			NowMs: 10_050,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
				NetworkChanged: &corev1.NetworkChangedEvent{Signature: "wifi-1", Available: true},
			}}},
		})

		// Fail in foreground -> schedules 30s timer.
		bFail := c.Dispatch(&corev1.Event{
			NowMs: 10_100,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:       0,
					Ok:         false,
					Supported:  true,
					Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
					PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
					Retryable:  true,
				},
			}}},
		})
		if findSchedule(bFail) == nil {
			t.Fatal("expected push retry timer in foreground")
		}

		// C-1: Duplicate NetworkChanged with identical (sig="wifi-1", available=true) must be an
		// idempotent no-op: must NOT cancel push retry, must NOT emit SyncPushSubscription, must NOT render.
		bDupOnline := c.Dispatch(&corev1.Event{
			NowMs: 10_150,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
				NetworkChanged: &corev1.NetworkChangedEvent{Signature: "wifi-1", Available: true},
			}}},
		})
		if findCancel(bDupOnline) != nil || hasSyncPush(bDupOnline) {
			t.Fatalf("C-1: duplicate NetworkChanged(wifi-1, true) must not cancel retry or resync push, got %+v", bDupOnline.Effects)
		}
		if len(collectRenderTargets(bDupOnline)) != 0 {
			t.Fatalf("C-1: duplicate NetworkChanged(wifi-1, true) must not MarkAll/render, got %v", collectRenderTargets(bDupOnline))
		}
		if c.m.settings.PushRetryBackoffMs == 0 || !c.m.settings.PushRetryScheduled {
			t.Fatalf("C-1: duplicate NetworkChanged cleared push retry state: %+v", c.m.settings)
		}

		// Genuine network signature change ("wifi-1" -> "wifi-2") cancels retry timer and emits SyncPushSubscriptionEffect.
		bNet := c.Dispatch(&corev1.Event{
			NowMs: 10_200,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
				NetworkChanged: &corev1.NetworkChangedEvent{Signature: "wifi-2", Available: true},
			}}},
		})
		if findCancel(bNet) == nil || !hasSyncPush(bNet) {
			t.Fatalf("expected NetworkChanged(wifi-2, true) to cancel retry timer and emit SyncPushSubscriptionEffect")
		}
		// Signature switch closes the old leg and reconnects; complete reconnect so c stays connected below.
		nowCursor := int64(10_250)
		for _, eff := range bNet.Effects {
			if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_RECONNECT {
				nowCursor += st.DelayMs + 10
				c.Dispatch(&corev1.Event{
					NowMs:  nowCursor,
					MonoMs: nowCursor,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
						TimerFired: &corev1.TimerFiredEvent{TimerId: st.TimerId, Kind: st.Kind},
					}}},
				})
			}
		}
		nowCursor += 10
		c.Dispatch(&corev1.Event{
			NowMs:  nowCursor,
			MonoMs: nowCursor,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
				StreamReady: &corev1.StreamReadyEvent{LegId: 0, ServerTimeMs: nowCursor},
			}}},
		})

		// Fail again -> schedules 30s timer.
		nowCursor += 50
		if findSchedule(c.Dispatch(&corev1.Event{
			NowMs:  nowCursor,
			MonoMs: nowCursor,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:       0,
					Ok:         false,
					Supported:  true,
					Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
					PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
					Retryable:  true,
				},
			}}},
		})) == nil {
			t.Fatal("expected push retry timer")
		}

		// BACKGROUND cancels pending retry timer.
		nowCursor += 50
		bBg := c.Dispatch(&corev1.Event{
			NowMs:  nowCursor,
			MonoMs: nowCursor,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND},
			}}},
		})
		if findCancel(bBg) == nil {
			t.Fatal("expected BACKGROUND to cancel pending push retry timer")
		}

		// Background token registration failure must NOT schedule retries.
		nowCursor += 50
		bBgFail := c.Dispatch(&corev1.Event{
			NowMs:  nowCursor,
			MonoMs: nowCursor,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
				PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
					OpId:       0,
					Ok:         false,
					Supported:  true,
					Permission: corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
					PushState:  corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
					Retryable:  true,
				},
			}}},
		})
		if findSchedule(bBgFail) != nil {
			t.Fatal("expected no retry timer scheduled while backgrounded")
		}

		// Returning to FOREGROUND while connected and PushState=FAILED triggers immediate SyncPushSubscriptionEffect.
		nowCursor += 50
		bFg := c.Dispatch(&corev1.Event{
			NowMs:  nowCursor,
			MonoMs: nowCursor,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND},
			}}},
		})
		if !hasSyncPush(bFg) {
			t.Fatal("expected FOREGROUND while connected with FAILED push state to emit SyncPushSubscriptionEffect")
		}
	})

	t.Run("partial_pref_update_preserves_system_fix_and_no_action", func(t *testing.T) {
		permGranted := corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED
		errMsg := "push failed"
		for _, tc := range []struct {
			name      string
			systemFix bool
			noAction  bool
			wantAct   corev1.BannerAction
			wantLabel string
		}{
			{
				name:      "system_fix_preserved",
				systemFix: true,
				wantAct:   corev1.BannerAction_BANNER_ACTION_RETRY_PUSH,
				wantLabel: "notifications.android_fix",
			},
			{
				name:      "no_action_preserved",
				noAction:  true,
				wantAct:   corev1.BannerAction_BANNER_ACTION_UNSPECIFIED,
				wantLabel: "",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c, _ := setupLivePollCore(t, 20_000)
				c.Dispatch(&corev1.Event{
					NowMs: 20_010,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
						TransportConfig: &corev1.TransportConfigEvent{PlatformAgent: "android"},
					}}},
				})
				c.Dispatch(&corev1.Event{
					NowMs: 20_050,
					Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
						SetNotificationPref: &corev1.SetNotificationPrefEvent{
							Hydrate:         true,
							Supported:       boolPtr(true),
							Permission:      &permGranted,
							PushState:       statePtr(corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED),
							NotifyAttention: boolPtr(true),
							ShowContent:     boolPtr(true),
							ErrorDetail:     &errMsg,
							SystemFix:       tc.systemFix,
						},
					}}},
				})
				if tc.noAction {
					c.Dispatch(&corev1.Event{
						NowMs: 20_060,
						Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_PushPrefsApplied{
							PushPrefsApplied: &corev1.PushPrefsAppliedEvent{
								OpId:        0,
								Ok:          false,
								Supported:   true,
								Permission:  corev1.NotificationPermissionState_NOTIFICATION_PERMISSION_STATE_GRANTED,
								PushState:   corev1.PushRegistrationState_PUSH_REGISTRATION_STATE_FAILED,
								ErrorDetail: "server fcm unconfigured",
								NoAction:    true,
							},
						}}},
					})
				}

				// Partial toggle (only ShowContent) must not clobber SystemFix / NoAction.
				c.Dispatch(&corev1.Event{
					NowMs: 20_100,
					Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetNotificationPref{
						SetNotificationPref: &corev1.SetNotificationPrefEvent{ShowContent: boolPtr(false)},
					}}},
				})

				vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
				if err != nil {
					t.Fatalf("view settings: %v", err)
				}
				banners := vm.GetSettings().GetNotifications().GetBanners()
				if len(banners) != 1 {
					t.Fatalf("expected 1 push failure banner, got %d: %+v", len(banners), banners)
				}
				if banners[0].Action != tc.wantAct || banners[0].ActionLabel.GetKey() != tc.wantLabel {
					t.Fatalf("banner action = (%v, %q), want (%v, %q)", banners[0].Action, banners[0].ActionLabel.GetKey(), tc.wantAct, tc.wantLabel)
				}
			})
		}
	})

	t.Run("network_changed_duplicate_offline_and_recovery_idempotent", func(t *testing.T) {
		c, _ := setupLivePollCore(t, 20_000)
		c.Dispatch(&corev1.Event{
			NowMs: 20_010,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
				NetworkChanged: &corev1.NetworkChangedEvent{Signature: "wifi-1", Available: true},
			}}},
		})
		bOff1 := c.Dispatch(&corev1.Event{
			NowMs: 20_020,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
				NetworkChanged: &corev1.NetworkChangedEvent{Available: false},
			}}},
		})
		if len(collectRenderTargets(bOff1)) == 0 {
			t.Fatal("expected first NetworkChanged(false) to mark dirty and render")
		}
		bOff2 := c.Dispatch(&corev1.Event{
			NowMs: 20_030,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
				NetworkChanged: &corev1.NetworkChangedEvent{Available: false},
			}}},
		})
		if len(bOff2.Effects) != 0 {
			t.Fatalf("C-1: duplicate NetworkChanged(false) must emit zero effects (no connectGen++ / no MarkAll), got %+v", bOff2.Effects)
		}
		bRecov := c.Dispatch(&corev1.Event{
			NowMs: 20_040,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
				NetworkChanged: &corev1.NetworkChangedEvent{Signature: "wifi-1", Available: true},
			}}},
		})
		if len(collectRenderTargets(bRecov)) == 0 {
			t.Fatal("C-1: expected offline->online recovery with same signature to be treated as real change")
		}
	})
}

func TestMachineStatusStaleTimerTicksAndCancels(t *testing.T) {
	const t0 = int64(200_000)
	c, _ := setupLivePollCore(t, t0)

	findStaleTimer := func(batch *corev1.EffectBatch) *corev1.ScheduleTimerEffect {
		for _, eff := range batch.GetEffects() {
			if st := eff.GetLifecycle().GetScheduleTimer(); st != nil &&
				st.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT &&
				st.Key == "ms:stale:m-1" {
				return st
			}
		}
		return nil
	}
	hasStaleCancel := func(batch *corev1.EffectBatch) bool {
		for _, eff := range batch.GetEffects() {
			if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil &&
				ct.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT &&
				ct.Key == "ms:stale:m-1" {
				return true
			}
		}
		return false
	}

	watchBatch := c.Dispatch(&corev1.Event{
		NowMs: t0 + 100,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: "w-stale",
				MachineId: "m-1",
				Visible:   true,
				Mode:      corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE,
			},
		}}},
	})
	dc := findMachineStatusCmd(watchBatch.Effects)
	if dc == nil {
		t.Fatal("expected initial poll")
	}
	settled := settleMachineStatus(c, dc, t0+200, &v1.MachineStatus{
		ObservedMs: t0 + 150,
		ServedMs:   t0 + 180,
		CpuPercent: 20,
		Cores:      8,
		Samples:    []*v1.MachineSample{{TimeMs: t0 + 150, CpuPercent: 20}},
	})
	if findStaleTimer(settled) != nil {
		t.Fatal("LIVE feed must not schedule stale tick timer")
	}

	// Going offline makes the live watch STALE and schedules the 1s stale tick timer.
	offBatch := c.Dispatch(&corev1.Event{
		NowMs: t0 + 250,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
			NetworkChanged: &corev1.NetworkChangedEvent{Available: false},
		}}},
	})
	tmr1 := findStaleTimer(offBatch)
	if tmr1 == nil || tmr1.DelayMs != 1_000 {
		t.Fatalf("expected 1000ms ms:stale:m-1 timer on STALE transition, got %+v", tmr1)
	}
	if vm := viewMachineStatus(t, c); vm.GetPollState() != corev1.MachinePollState_MACHINE_POLL_STATE_STALE {
		t.Fatalf("expected STALE state, got %v", vm.GetPollState())
	}

	// Firing the timer advances the stale age badge, emits RENDER for MACHINE_STATUS, and re-arms.
	tickBatch := c.Dispatch(&corev1.Event{
		NowMs: t0 + 5_200,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: tmr1.TimerId,
				Kind:    corev1.TimerKind_TIMER_KIND_UI_TRANSIENT,
				Key:     tmr1.Key,
			},
		}}},
	})
	var renderedStatus bool
	for _, target := range collectRenderTargets(tickBatch) {
		if target == corev1.ScreenTarget_SCREEN_TARGET_MACHINE_STATUS {
			renderedStatus = true
		}
	}
	if !renderedStatus {
		t.Fatalf("stale tick must emit RENDER for SCREEN_TARGET_MACHINE_STATUS")
	}
	tmr2 := findStaleTimer(tickBatch)
	if tmr2 == nil || tmr2.DelayMs != 1_000 {
		t.Fatalf("expected stale tick timer to re-arm, got %+v", tmr2)
	}
	badge := viewMachineStatus(t, c).GetStatusBadge()
	if badge.GetKey() != "machine_status.stale_seconds" || len(badge.GetArgs()) != 1 || badge.GetArgs()[0].GetIntValue() != 5 {
		t.Fatalf("expected 5s stale badge after timer tick, got %+v", badge)
	}

	// Hiding the watch cancels the stale tick timer.
	hideBatch := c.Dispatch(&corev1.Event{
		NowMs: t0 + 6_000,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: "w-stale",
				MachineId: "m-1",
				Visible:   false,
				Mode:      corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE,
			},
		}}},
	})
	if !hasStaleCancel(hideBatch) {
		t.Fatal("hiding MachineStatus watch must cancel ms:stale:m-1 timer")
	}

	// Re-showing while still offline re-arms; going background cancels.
	showBatch := c.Dispatch(&corev1.Event{
		NowMs: t0 + 7_000,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: "w-stale",
				MachineId: "m-1",
				Visible:   true,
				Mode:      corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE,
			},
		}}},
	})
	if findStaleTimer(showBatch) == nil {
		t.Fatal("re-showing stale MachineStatus watch must re-schedule ms:stale:m-1 timer")
	}
	bgBatch := c.Dispatch(&corev1.Event{
		NowMs: t0 + 7_500,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND},
		}}},
	})
	if !hasStaleCancel(bgBatch) {
		t.Fatal("backgrounding app must cancel ms:stale:m-1 timer")
	}

	// Returning to foreground re-arms while still stale; deleting the machine cancels it.
	fgBatch := c.Dispatch(&corev1.Event{
		NowMs: t0 + 8_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND},
		}}},
	})
	if findStaleTimer(fgBatch) == nil {
		t.Fatal("foregrounding while stale must re-arm ms:stale:m-1 timer")
	}
	removeBatch := c.Dispatch(&corev1.Event{
		NowMs: t0 + 8_500,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				RemovedMachineIds: []string{"m-1"},
			},
		}}},
	})
	if !hasStaleCancel(removeBatch) {
		t.Fatal("removing machine m-1 must cancel ms:stale:m-1 timer")
	}

	// If relay connection is not connected (e.g. transient StreamClosed within display grace)
	// while m-1 is still reachable and feed.State is LIVE, BuildMachineStatus renders LIVE
	// and wantsStaleTick must stay false (no useless 1s ticks).
	c2, leg2 := setupLivePollCore(t, t0)
	wb2 := c2.Dispatch(&corev1.Event{
		NowMs: t0 + 100,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: "w-logout", MachineId: "m-1", Visible: true, Mode: corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE,
			},
		}}},
	})
	settleMachineStatus(c2, findMachineStatusCmd(wb2.Effects), t0+200, &v1.MachineStatus{
		ObservedMs: t0 + 150, ServedMs: t0 + 180, CpuPercent: 20, Cores: 8,
		Samples: []*v1.MachineSample{{TimeMs: t0 + 150, CpuPercent: 20}},
	})
	close2 := c2.Dispatch(&corev1.Event{
		NowMs: t0 + 220,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
			StreamClosed: &corev1.StreamClosedEvent{LegId: leg2},
		}}},
	})
	if findStaleTimer(close2) == nil {
		t.Fatal("expected ms:stale:m-1 timer once StreamClosed makes feed STALE")
	}
	feed2 := c2.m.settings.PollFeeds["m-1"]
	feed2.State = corev1.MachinePollState_MACHINE_POLL_STATE_LIVE
	if vm := viewMachineStatus(t, c2); vm.GetPollState() != corev1.MachinePollState_MACHINE_POLL_STATE_LIVE {
		t.Fatalf("precondition: expected VM LIVE during display grace, got %v", vm.GetPollState())
	}
	if c2.wantsStaleTick("m-1", feed2) {
		t.Fatal("wantsStaleTick must be false while BuildMachineStatus renders LIVE")
	}
	feed2.State = corev1.MachinePollState_MACHINE_POLL_STATE_STALE
	// Logout (ExternalLogout) must cancel the active ms:stale timer.
	logoutBatch := c2.Dispatch(&corev1.Event{
		NowMs: t0 + 300,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExternalLogout{
			ExternalLogout: &corev1.ExternalLogoutEvent{},
		}}},
	})
	if !hasStaleCancel(logoutBatch) {
		t.Fatal("logout must cancel active ms:stale:m-1 timer")
	}
}

func TestConnectionDisconnectTimerDrivesDurationText(t *testing.T) {
	const t0 = int64(200_000)
	c, _ := setupLivePollCore(t, t0)

	findConnTimer := func(batch *corev1.EffectBatch) *corev1.ScheduleTimerEffect {
		for _, eff := range batch.GetEffects() {
			if st := eff.GetLifecycle().GetScheduleTimer(); st != nil &&
				st.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT &&
				st.Key == connDisconnectTickKey {
				return st
			}
		}
		return nil
	}
	hasConnCancel := func(batch *corev1.EffectBatch) bool {
		for _, eff := range batch.GetEffects() {
			if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil &&
				ct.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT &&
				ct.Key == connDisconnectTickKey {
				return true
			}
		}
		return false
	}
	viewConn := func() *corev1.ConnectionViewModel {
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Connection{Connection: &corev1.ConnectionScreenRequest{}}})
		if err != nil {
			t.Fatalf("View Connection: %v", err)
		}
		return vm.GetConnection()
	}

	// Connected: no disconnect duration text.
	if got := viewConn().GetServerDetails().GetDisconnectedDurationText(); got != nil {
		t.Fatalf("connected must not expose disconnected duration text, got %+v", got)
	}

	// Drop network: sync sets DisconnectedAtMs and Core schedules the 30s tick timer.
	offBatch := c.Dispatch(&corev1.Event{
		NowMs: t0 + 1_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
			NetworkChanged: &corev1.NetworkChangedEvent{Available: false},
		}}},
	})
	tmr1 := findConnTimer(offBatch)
	if tmr1 == nil || tmr1.DelayMs != 30_000 {
		t.Fatalf("expected 30000ms %s timer on disconnect, got %+v", connDisconnectTickKey, tmr1)
	}
	if got := viewConn().GetServerDetails().GetDisconnectedDurationText().GetKey(); got != "time.just_now" {
		t.Fatalf("initial disconnected duration = %q, want time.just_now", got)
	}

	// Advancing fake clock by 65s and firing the timer emits SCREEN_TARGET_CONNECTION, updates text, and re-arms.
	tickBatch := c.Dispatch(&corev1.Event{
		NowMs: t0 + 66_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: tmr1.TimerId,
				Kind:    corev1.TimerKind_TIMER_KIND_UI_TRANSIENT,
				Key:     tmr1.Key,
			},
		}}},
	})
	var renderedConn bool
	for _, target := range collectRenderTargets(tickBatch) {
		if target == corev1.ScreenTarget_SCREEN_TARGET_CONNECTION {
			renderedConn = true
		}
	}
	if !renderedConn {
		t.Fatal("disconnect tick must emit RENDER for SCREEN_TARGET_CONNECTION")
	}
	dur := viewConn().GetServerDetails().GetDisconnectedDurationText()
	if dur.GetKey() != "time.minutes_ago" || len(dur.GetArgs()) == 0 || dur.GetArgs()[0].GetIntValue() != 1 {
		t.Fatalf("disconnected duration after 65s = %+v, want time.minutes_ago(1)", dur)
	}
	tmr2 := findConnTimer(tickBatch)
	if tmr2 == nil || tmr2.DelayMs != 30_000 {
		t.Fatalf("expected disconnect tick timer to re-arm, got %+v", tmr2)
	}

	// Backgrounding cancels the timer; returning to foreground while still disconnected re-arms it.
	bgBatch := c.Dispatch(&corev1.Event{
		NowMs: t0 + 70_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND},
		}}},
	})
	if !hasConnCancel(bgBatch) {
		t.Fatal("backgrounding must cancel disconnect tick timer")
	}
	fgBatch := c.Dispatch(&corev1.Event{
		NowMs: t0 + 130_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND},
		}}},
	})
	if findConnTimer(fgBatch) == nil {
		t.Fatal("foregrounding while disconnected must re-arm disconnect tick timer")
	}
}

func TestLocalStorageViewProjection(t *testing.T) {
	c, _ := setupLivePollCore(t, 10_000)
	viewLS := func() *corev1.LocalStorageView {
		t.Helper()
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
		if err != nil {
			t.Fatalf("View(Settings): %v", err)
		}
		return vm.GetSettings().GetLocalStorage()
	}

	// Unloaded initial state: shows reading placeholder, no summary flash, cannot clear.
	initLS := viewLS()
	if initLS == nil || initLS.CanClear {
		t.Fatalf("unexpected unloaded local storage: %+v", initLS)
	}
	if initLS.SummaryText != nil {
		t.Fatalf("unloaded summary must be nil, got %+v", initLS.SummaryText)
	}
	if initLS.PendingText.GetKey() != "projects.reading_directory" ||
		initLS.CacheText.GetKey() != "projects.reading_directory" ||
		initLS.ReceivedText.GetKey() != "projects.reading_directory" {
		t.Fatalf("unloaded rows should show reading_directory, got pending=%+v cache=%+v received=%+v",
			initLS.PendingText, initLS.CacheText, initLS.ReceivedText)
	}
	if initLS.ActionLabel.GetKey() != "image.ios_clear_viewing_cache" ||
		initLS.ConfirmTitle.GetKey() != "image.ios_clear_viewing_cache_200" ||
		initLS.ConfirmBody.GetKey() != "image.ios_full_size_images_viewed_on_will_be_cleared_and" {
		t.Fatalf("unexpected action/confirm copy: action=%+v title=%+v body=%+v",
			initLS.ActionLabel, initLS.ConfirmTitle, initLS.ConfirmBody)
	}

	// Loaded 0 B: cannot clear, formats 0 MB with default 256 MB / 150 MB limits.
	b := c.Dispatch(&corev1.Event{
		NowMs: 10_100,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ReportLocalStorage{
			ReportLocalStorage: &corev1.ReportLocalStorageEvent{Loaded: true},
		}}},
	})
	var renderedSettings bool
	for _, tgt := range collectRenderTargets(b) {
		if tgt == corev1.ScreenTarget_SCREEN_TARGET_SETTINGS {
			renderedSettings = true
		}
	}
	if !renderedSettings {
		t.Fatal("ReportLocalStorage must render SCREEN_TARGET_SETTINGS")
	}
	zeroLS := viewLS()
	if zeroLS.CanClear || zeroLS.SummaryText.GetLiteral() != "0 MB" {
		t.Fatalf("0 B state: %+v", zeroLS)
	}
	if zeroLS.PendingText.GetJoin()[0].GetLiteral() != "0 MB" || zeroLS.PendingText.GetJoin()[1].GetLiteral() != "256 MB" {
		t.Fatalf("0 B pending text: %+v", zeroLS.PendingText)
	}
	if zeroLS.CacheText.GetJoin()[0].GetLiteral() != "0 MB" || zeroLS.CacheText.GetJoin()[1].GetLiteral() != "150 MB" {
		t.Fatalf("0 B cache text: %+v", zeroLS.CacheText)
	}

	// Tiny pending only (< 0.1 MB): still cannot clear viewing cache.
	c.Dispatch(&corev1.Event{
		NowMs: 10_200,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ReportLocalStorage{
			ReportLocalStorage: &corev1.ReportLocalStorageEvent{Loaded: true, PendingBytes: 5_000},
		}}},
	})
	tinyLS := viewLS()
	if tinyLS.CanClear || tinyLS.SummaryText.GetKey() != "settings.less_than_0_1_mib" {
		t.Fatalf("tiny pending state: %+v", tinyLS)
	}

	// Non-zero received & cache with custom limits: can_clear=true, GiB formatting.
	c.Dispatch(&corev1.Event{
		NowMs: 10_300,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ReportLocalStorage{
			ReportLocalStorage: &corev1.ReportLocalStorageEvent{
				Loaded:            true,
				PendingBytes:      3_355_443,
				PendingLimitBytes: 1 << 30,
				CacheBytes:        33_554_432,
				CacheLimitBytes:   150 << 20,
				ReceivedBytes:     25_480_396,
			},
		}}},
	})
	usedLS := viewLS()
	if !usedLS.CanClear || usedLS.SummaryText.GetLiteral() != "59.5 MB" {
		t.Fatalf("populated state: %+v", usedLS)
	}
	if usedLS.PendingText.GetJoin()[0].GetLiteral() != "3.2 MB" || usedLS.PendingText.GetJoin()[1].GetLiteral() != "1 GB" {
		t.Fatalf("populated pending: %+v", usedLS.PendingText)
	}
	if usedLS.CacheText.GetJoin()[0].GetLiteral() != "32.0 MB" || usedLS.CacheText.GetJoin()[1].GetLiteral() != "150 MB" {
		t.Fatalf("populated cache: %+v", usedLS.CacheText)
	}
	if usedLS.ReceivedText.GetLiteral() != "24.3 MB" {
		t.Fatalf("populated received: %+v", usedLS.ReceivedText)
	}

	// Clearing disables clear button and switches label; error formats localized message.
	c.Dispatch(&corev1.Event{
		NowMs: 10_400,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ReportLocalStorage{
			ReportLocalStorage: &corev1.ReportLocalStorageEvent{
				Loaded:     true,
				CacheBytes: 33_554_432,
				Clearing:   true,
			},
		}}},
	})
	clearingLS := viewLS()
	if clearingLS.CanClear || !clearingLS.Clearing || clearingLS.ActionLabel.GetKey() != "image.ios_clearing" {
		t.Fatalf("clearing state: %+v", clearingLS)
	}

	c.Dispatch(&corev1.Event{
		NowMs: 10_500,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ReportLocalStorage{
			ReportLocalStorage: &corev1.ReportLocalStorageEvent{
				Loaded:      true,
				CacheBytes:  33_554_432,
				ErrorDetail: "disk busy",
			},
		}}},
	})
	errLS := viewLS()
	if !errLS.CanClear || errLS.ErrorText.GetKey() != "image.ios_could_not_finish_clearing" {
		t.Fatalf("error state: %+v", errLS)
	}
}

func TestAppearanceAndPalettePrefsIndependentAndHydratable(t *testing.T) {
	c := New()
	g := newRenderCompletenessGuard(c)
	findPersist := func(b *corev1.EffectBatch) *corev1.PersistClientPrefsEffect {
		for _, eff := range b.GetEffects() {
			if p := eff.GetStorage().GetPersistClientPrefs(); p != nil {
				return p
			}
		}
		return nil
	}
	viewAppearance := func() *corev1.AppearanceView {
		vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
		if err != nil {
			t.Fatalf("View Settings: %v", err)
		}
		return vm.GetSettings().GetAppearance()
	}

	// 1. Default appearance resolves unspecified palette to Black & White with 5 ordered choices.
	initApp := viewAppearance()
	if initApp.GetTheme() != corev1.ThemePreference_THEME_PREFERENCE_AUTO ||
		initApp.GetPalette() != corev1.PalettePreference_PALETTE_PREFERENCE_MONO ||
		initApp.GetPaletteRowLabel().GetKey() != "settings.palette" ||
		len(initApp.GetPaletteChoices()) != 5 ||
		initApp.GetPaletteChoices()[0].GetLabel().GetKey() != "settings.palette_mono" {
		t.Fatalf("unexpected default AppearanceView: %+v", initApp)
	}
	wantIDs := []string{"mono", "navy", "teal", "green", "wine"}
	for i, ch := range initApp.GetPaletteChoices() {
		if ch.GetId() != wantIDs[i] || ch.GetSelected() != (i == 0) {
			t.Fatalf("choice[%d] = %+v, want id=%q selected=%v", i, ch, wantIDs[i], i == 0)
		}
	}

	// 2. ClientInit hydrates theme and palette without emitting PersistClientPrefsEffect.
	bInit := g.Dispatch(t, "ClientInit(with theme+palette)", &corev1.Event{
		NowMs: 1_000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ClientInit{
			ClientInit: &corev1.ClientInitEvent{
				Platform:         "web",
				Foreground:       true,
				NetworkAvailable: true,
				Theme:            corev1.ThemePreference_THEME_PREFERENCE_DARK,
				Palette:          corev1.PalettePreference_PALETTE_PREFERENCE_TEAL,
			},
		}}},
	})
	if p := findPersist(bInit); p != nil {
		t.Fatalf("ClientInit must not emit PersistClientPrefsEffect, got %+v", p)
	}
	afterInit := viewAppearance()
	if afterInit.GetTheme() != corev1.ThemePreference_THEME_PREFERENCE_DARK ||
		afterInit.GetPalette() != corev1.PalettePreference_PALETTE_PREFERENCE_TEAL ||
		!afterInit.GetPaletteChoices()[2].GetSelected() ||
		afterInit.GetPaletteChoices()[2].GetLabel().GetKey() != "settings.palette_teal" {
		t.Fatalf("expected hydrated DARK + TEAL, got %+v", afterInit)
	}

	// 3. Changing palette preserves theme and emits PersistClientPrefsEffect with both.
	bPal := g.Dispatch(t, "SetPalettePref(WINE)", &corev1.Event{
		NowMs: 1_100,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetPalettePref{
			SetPalettePref: &corev1.SetPalettePrefEvent{
				Palette: corev1.PalettePreference_PALETTE_PREFERENCE_WINE,
			},
		}}},
	})
	pPal := findPersist(bPal)
	if pPal == nil ||
		pPal.GetTheme() != corev1.ThemePreference_THEME_PREFERENCE_DARK ||
		pPal.GetPalette() != corev1.PalettePreference_PALETTE_PREFERENCE_WINE {
		t.Fatalf("SetPalettePref must preserve DARK theme and persist WINE palette, got %+v", pPal)
	}
	afterPal := viewAppearance()
	if afterPal.GetTheme() != corev1.ThemePreference_THEME_PREFERENCE_DARK ||
		afterPal.GetPalette() != corev1.PalettePreference_PALETTE_PREFERENCE_WINE ||
		!afterPal.GetPaletteChoices()[4].GetSelected() {
		t.Fatalf("expected DARK + WINE selected, got %+v", afterPal)
	}

	// 4. Changing theme preserves palette and emits PersistClientPrefsEffect with both.
	bTheme := g.Dispatch(t, "SetAppearancePref(LIGHT)", &corev1.Event{
		NowMs: 1_200,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetAppearancePref{
			SetAppearancePref: &corev1.SetAppearancePrefEvent{
				Theme: corev1.ThemePreference_THEME_PREFERENCE_LIGHT,
			},
		}}},
	})
	pTheme := findPersist(bTheme)
	if pTheme == nil ||
		pTheme.GetTheme() != corev1.ThemePreference_THEME_PREFERENCE_LIGHT ||
		pTheme.GetPalette() != corev1.PalettePreference_PALETTE_PREFERENCE_WINE {
		t.Fatalf("SetAppearancePref must preserve WINE palette and persist LIGHT theme, got %+v", pTheme)
	}
	afterTheme := viewAppearance()
	if afterTheme.GetTheme() != corev1.ThemePreference_THEME_PREFERENCE_LIGHT ||
		afterTheme.GetPalette() != corev1.PalettePreference_PALETTE_PREFERENCE_WINE {
		t.Fatalf("expected LIGHT + WINE, got %+v", afterTheme)
	}

	// 5. Hydrating palette updates state without emitting PersistClientPrefsEffect.
	bHydratePal := g.Dispatch(t, "SetPalettePref(GREEN, hydrate)", &corev1.Event{
		NowMs: 1_300,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetPalettePref{
			SetPalettePref: &corev1.SetPalettePrefEvent{
				Palette: corev1.PalettePreference_PALETTE_PREFERENCE_GREEN,
				Hydrate: true,
			},
		}}},
	})
	if p := findPersist(bHydratePal); p != nil {
		t.Fatalf("hydrate SetPalettePref must not emit PersistClientPrefsEffect, got %+v", p)
	}
	if got := viewAppearance().GetPalette(); got != corev1.PalettePreference_PALETTE_PREFERENCE_GREEN {
		t.Fatalf("expected hydrated GREEN, got %v", got)
	}
}

func TestViewMachineStatusIsReadOnlyAndIdempotent(t *testing.T) {
	c, _ := setupLivePollCore(t, 10_000)
	const machID = "m-1"
	b := c.Dispatch(&corev1.Event{
		NowMs: 10_010,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: "w-idem",
				MachineId: machID,
				Visible:   true,
				Mode:      corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE,
			},
		}}},
	})
	dc := findMachineStatusCmd(b.Effects)
	if dc == nil {
		t.Fatal("expected initial GetMachineStatus dispatch")
	}
	settleMachineStatus(c, dc, 10_050, &v1.MachineStatus{
		ObservedMs: 10_050,
		ServedMs:   10_050,
		Sessions: []*v1.ResourceUsage{
			{Id: "s-a", SessionId: "s-a", CpuPercent: 30, MemoryBytes: 100 << 20},
			{Id: "s-b", SessionId: "s-b", CpuPercent: 10, MemoryBytes: 50 << 20},
		},
		Processes: []*v1.ResourceUsage{
			{Id: "p-a", Executable: "node", CpuPercent: 5, MemoryBytes: 200 << 20},
			{Id: "p-b", Executable: "go", CpuPercent: 20, MemoryBytes: 400 << 20},
		},
	})

	feed := c.m.ensureSettings().PollFeeds[machID]
	if !slices.Equal(feed.SessionOrder, []string{"s-a", "s-b"}) {
		t.Fatalf("poll ingestion SessionOrder = %v, want [s-a s-b]", feed.SessionOrder)
	}
	if !slices.Equal(feed.ProcessOrder, []string{"p-b", "p-a"}) {
		t.Fatalf("poll ingestion ProcessOrder = %v, want [p-b p-a]", feed.ProcessOrder)
	}

	// Mutating feed.Last directly without a new poll must not mutate feed.SessionOrder or feed.ProcessOrder during View().
	prevSess := slices.Clone(feed.SessionOrder)
	prevProc := slices.Clone(feed.ProcessOrder)
	req := &corev1.Screen{Screen: &corev1.Screen_MachineStatus{MachineStatus: &corev1.MachineStatusScreenRequest{MachineId: machID}}}
	vm1, err := c.View(req)
	if err != nil {
		t.Fatalf("View 1: %v", err)
	}
	vm2, err := c.View(req)
	if err != nil {
		t.Fatalf("View 2: %v", err)
	}
	if !proto.Equal(vm1, vm2) {
		t.Fatal("consecutive View(MachineStatus) calls returned different ViewModels")
	}
	if !slices.Equal(feed.SessionOrder, prevSess) || !slices.Equal(feed.ProcessOrder, prevProc) {
		t.Fatalf("View(MachineStatus) mutated feed order: sess=%v proc=%v", feed.SessionOrder, feed.ProcessOrder)
	}
}
