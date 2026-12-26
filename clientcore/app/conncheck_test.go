package app

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/latency"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	goldenv1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/golden/v1"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

func viewSettingsVM(t *testing.T, c *Core) *corev1.SettingsViewModel {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
	if err != nil {
		t.Fatalf("View(Settings): %v", err)
	}
	return vm.GetSettings()
}

func findMachineCard(t *testing.T, vm *corev1.SettingsViewModel, id string) *corev1.MachineListCardView {
	t.Helper()
	for _, m := range vm.GetMachines() {
		if m != nil && m.MachineId == id {
			return m
		}
	}
	t.Fatalf("machine %q not found in SettingsViewModel", id)
	return nil
}

func collectDispatchedCommands(batch *corev1.EffectBatch) []*corev1.DispatchCommandEffect {
	var out []*corev1.DispatchCommandEffect
	for _, ef := range batch.GetEffects() {
		if d := ef.GetTransport().GetDispatchCommand(); d != nil {
			out = append(out, d)
		}
	}
	return out
}

func findConnCheckTimer(batch *corev1.EffectBatch, prefix, machineID string) *corev1.ScheduleTimerEffect {
	for _, ef := range batch.GetEffects() {
		st := ef.GetLifecycle().GetScheduleTimer()
		if st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT &&
			strings.HasPrefix(st.Key, prefix) && strings.HasSuffix(st.Key, ":"+machineID) {
			return st
		}
	}
	return nil
}

func fireTimer(c *Core, now int64, st *corev1.ScheduleTimerEffect) *corev1.EffectBatch {
	return c.Dispatch(&corev1.Event{
		NowMs: now,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: st.TimerId,
				Kind:    st.Kind,
				Key:     st.Key,
			},
		}}},
	})
}

func decodeCommand(t *testing.T, raw []byte) *v1.Command {
	t.Helper()
	var cmd v1.Command
	if err := proto.Unmarshal(raw, &cmd); err != nil {
		t.Fatalf("unmarshal command: %v", err)
	}
	return &cmd
}

func probeResultOutcome(dc *corev1.DispatchCommandEffect, direct bool, elapsedMs float64, processUs, queueUs, executeUs int64) *corev1.CommandOutcomeEvent {
	return &corev1.CommandOutcomeEvent{
		RequestId:         dc.RequestId,
		AttemptId:         dc.AttemptId,
		Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
		Signed:            true,
		HashesMatch:       true,
		AttemptBound:      true,
		OuterMatchesInner: true,
		OuterOutcome:      "executed",
		OuterReason:       "completed",
		RouteWasDirect:    direct,
		ElapsedMs:         elapsedMs,
		RawResult: testrelay.MustRaw(&v1.CommandResult{
			Outcome:         "executed",
			Reason:          "completed",
			ResultAvailable: true,
			Kind: &v1.CommandResult_ProbeLatency{
				ProbeLatency: &v1.ProbeLatencyResponse{
					ProcessUs: processUs,
					QueueUs:   queueUs,
					ExecuteUs: executeUs,
				},
			},
		}),
	}
}

// answerWorkProbes answers each of a machine's processing probes with the
// same result, the first at firstNow and each next one stepMs later, so every
// probe after the first takes stepMs. It returns the time of the last answer.
func answerWorkProbes(t *testing.T, c *Core, dc *corev1.DispatchCommandEffect, firstNow, stepMs int64, mk func(*corev1.DispatchCommandEffect) *corev1.CommandOutcomeEvent) int64 {
	t.Helper()
	now := firstNow
	for i := range latency.WorkSamples {
		if i > 0 {
			now += stepMs
		}
		b := c.Dispatch(&corev1.Event{NowMs: now, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{CommandOutcome: mk(dc)}}}})
		var next *corev1.DispatchCommandEffect
		for _, d := range collectDispatchedCommands(b) {
			if d.MachineId == dc.MachineId {
				next = d
			}
		}
		if i == latency.WorkSamples-1 {
			if next != nil {
				t.Fatalf("%s: unexpected probe after the last one: %+v", dc.MachineId, next)
			}
			break
		}
		if next == nil {
			t.Fatalf("%s: expected processing probe #%d", dc.MachineId, i+2)
		}
		if cmd := decodeCommand(t, next.CommandBytes); !cmd.GetProbeLatency().GetWork() || next.ForceRelay != dc.ForceRelay {
			t.Fatalf("%s: probe #%d must be the same work probe, got %+v force=%v", dc.MachineId, i+2, cmd, next.ForceRelay)
		}
		dc = next
	}
	return now
}

func probeInvalidBodyOutcome(dc *corev1.DispatchCommandEffect, direct bool) *corev1.CommandOutcomeEvent {
	return &corev1.CommandOutcomeEvent{
		RequestId:         dc.RequestId,
		AttemptId:         dc.AttemptId,
		Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
		Signed:            true,
		HashesMatch:       true,
		AttemptBound:      true,
		OuterMatchesInner: true,
		OuterOutcome:      "rejected",
		OuterReason:       "invalid_body",
		RouteWasDirect:    direct,
		RawResult: testrelay.MustRaw(&v1.CommandResult{
			ErrorCode: "invalid_argument",
			Outcome:   "rejected",
			Reason:    "invalid_body",
		}),
	}
}

func directPathChangedOutcome(dc *corev1.DispatchCommandEffect) *corev1.CommandOutcomeEvent {
	return &corev1.CommandOutcomeEvent{
		RequestId:      dc.RequestId,
		AttemptId:      dc.AttemptId,
		Source:         corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
		TransportCode:  "path_changed",
		RouteWasDirect: true,
		NotForwarded:   true,
	}
}

func completeHealthzProbes(t *testing.T, c *Core, startBatch *corev1.EffectBatch, now, mono, rttMs int64) *corev1.EffectBatch {
	t.Helper()
	rpcs := findHealthzRpcs(startBatch)
	if len(rpcs) != 1 {
		t.Fatalf("expected 1 initial HEALTHZ RPC, got %+v", rpcs)
	}
	opID := rpcs[0].OpId
	var last *corev1.EffectBatch
	for i := range latency.ServerHealthzSamples {
		now += rttMs
		if mono > 0 {
			mono += rttMs
		}
		last = c.Dispatch(&corev1.Event{
			NowMs:  now,
			MonoMs: mono,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: opID, HttpStatus: 200},
			}}},
		})
		if i < latency.ServerHealthzSamples-1 {
			next := findHealthzRpcs(last)
			if len(next) != 1 {
				t.Fatalf("probe #%d: expected next HEALTHZ RPC, got %+v", i+1, next)
			}
			opID = next[0].OpId
		}
	}
	return last
}

func TestConnCheckStartResetsServerStateAndWaitsForFreshVerdict(t *testing.T) {
	c := bootstrapReadyApp(t, []*corev1.DemoMachine{
		testrelay.DemoMachine("m-relay", true, 0, &v1.MachineMeta{Hostname: "VPS-dev", ProtocolVersion: sync.PeerVersion}),
	}, nil)
	now := int64(1_791_078_061_000)
	mono := int64(1_000)

	// Previous round ended with ServerState=WORKING.
	r1Start := c.Dispatch(&corev1.Event{
		NowMs:  now,
		MonoMs: mono,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
	})
	completeHealthzProbes(t, c, r1Start, now, mono, 86)
	now += 3 * 86
	mono += 3 * 86

	// New round starts: must reset ServerState to CHECKING and hold relay machines
	// until THIS round's 3x /healthz probes finish.
	startBatch := c.Dispatch(&corev1.Event{
		NowMs:  now + 10,
		MonoMs: mono + 10,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
	})
	if dcs := collectDispatchedCommands(startBatch); len(dcs) != 0 {
		t.Fatalf("expected relay machine to wait for fresh server verdict after ConnCheckStart, got %+v", dcs)
	}
	vm := viewSettingsVM(t, c)
	if vm.GetConnCheck().GetServerState() != corev1.ConnProbeState_CONN_PROBE_STATE_CHECKING || !vm.GetConnCheck().GetBusy() {
		t.Fatalf("expected ConnCheckStart to reset ServerState=CHECKING and Busy=true, got %+v", vm.GetConnCheck())
	}
	if got := findMachineCard(t, vm, "m-relay").GetLatency().GetState(); got != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_MEASURING {
		t.Fatalf("expected MEASURING while waiting for server verdict, got %v", got)
	}

	// First two /healthz probes complete -> still waits, no echo yet.
	opID := findHealthzRpcs(startBatch)[0].OpId
	curNow, curMono := now+10, mono+10
	for i := range 2 {
		curNow += 62
		curMono += 62
		b := c.Dispatch(&corev1.Event{
			NowMs:  curNow,
			MonoMs: curMono,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: opID, HttpStatus: 200},
			}}},
		})
		if dcs := collectDispatchedCommands(b); len(dcs) != 0 {
			t.Fatalf("probe #%d: expected relay machine to keep waiting, got %+v", i+1, dcs)
		}
		opID = findHealthzRpcs(b)[0].OpId
	}

	// Third /healthz probe completes -> WORKING verdict, echo now dispatches.
	workingBatch := c.Dispatch(&corev1.Event{
		NowMs:  curNow + 62,
		MonoMs: curMono + 62,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: opID, HttpStatus: 200},
		}}},
	})
	dcs := collectDispatchedCommands(workingBatch)
	if len(dcs) != 1 || dcs[0].MachineId != "m-relay" || !dcs[0].ForceRelay {
		t.Fatalf("expected 1 force-relay echo after fresh WORKING verdict, got %+v", dcs)
	}
	if cmd := decodeCommand(t, dcs[0].CommandBytes); cmd.GetProbeLatency() == nil || cmd.GetProbeLatency().GetWork() {
		t.Fatalf("expected probe_latency(work=false), got %+v", cmd)
	}
}

func TestConnCheckRelayThreeEchoesMedianAndWork(t *testing.T) {
	c := bootstrapReadyApp(t, []*corev1.DemoMachine{
		testrelay.DemoMachine("m-relay", true, 0, &v1.MachineMeta{Hostname: "VPS-dev", ProtocolVersion: sync.PeerVersion}),
		testrelay.DemoMachine("m-off", false, 0, &v1.MachineMeta{Hostname: "Mac mini", ProtocolVersion: sync.PeerVersion}),
	}, nil)
	now := int64(1_791_078_061_000)

	startBatch := c.Dispatch(&corev1.Event{
		NowMs:  now + 10,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
	})
	statusBatch := completeHealthzProbes(t, c, startBatch, now+10, 0, 86)
	vm := viewSettingsVM(t, c)
	if !vm.GetConnCheck().GetBusy() {
		t.Fatalf("expected busy=true while measuring")
	}
	offLat := findMachineCard(t, vm, "m-off").GetLatency()
	if offLat == nil || offLat.State != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_DONE || !offLat.Slow || offLat.GetValueText().GetKey() != text.KeySettingsOffline {
		t.Fatalf("expected offline machine latency row with settings.offline, got %+v", offLat)
	}
	card := findMachineCard(t, vm, "m-relay")
	if card.GetLatency().GetState() != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_MEASURING {
		t.Fatalf("expected MEASURING state, got %+v", card.GetLatency())
	}

	// Drive 3 sequential echoes: wire-daemon = 310-10=300, 290-8=282, 350-5=345 -> median 300ms.
	dcs := collectDispatchedCommands(statusBatch)
	if len(dcs) != 1 || !dcs[0].ForceRelay {
		t.Fatalf("expected 1 force-relay echo dispatch, got %+v", dcs)
	}
	echoInputs := []struct {
		elapsedMs float64
		procUs    int64
	}{
		{310, 10_000}, // 300ms
		{290, 8_000},  // 282ms
		{350, 5_000},  // 345ms
	}
	var workDC *corev1.DispatchCommandEffect
	curNow := now + 10 + 3*86
	for i, ei := range echoInputs {
		cmd := decodeCommand(t, dcs[0].CommandBytes)
		if cmd.GetProbeLatency() == nil || cmd.GetProbeLatency().GetWork() {
			t.Fatalf("echo #%d expected probe_latency(work=false), got %+v", i, cmd)
		}
		curNow += int64(ei.elapsedMs)
		b := c.Dispatch(&corev1.Event{
			NowMs: curNow,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
				CommandOutcome: probeResultOutcome(dcs[0], false, ei.elapsedMs, ei.procUs, 1_000, 0),
			}}},
		})
		dcs = collectDispatchedCommands(b)
		if i < 2 {
			if len(dcs) != 1 {
				t.Fatalf("after echo #%d expected next echo dispatch, got %d", i, len(dcs))
			}
		} else {
			if len(dcs) != 1 {
				t.Fatalf("after 3rd echo expected work dispatch, got %d", len(dcs))
			}
			workDC = dcs[0]
		}
	}

	// Verify intermediate MEASURING state now has network = 300 ms and computer = —.
	vm = viewSettingsVM(t, c)
	card = findMachineCard(t, vm, "m-relay")
	if card.GetLatency().GetState() != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_MEASURING ||
		card.GetLatency().GetSegments()[0].GetValueText().GetArgs()[0].GetStrValue() != "300" ||
		card.GetLatency().GetSegments()[1].GetValueText().GetKey() != text.KeyConnectionLatencyPending {
		t.Fatalf("unexpected intermediate measuring view: %+v", card.GetLatency())
	}

	workCmd := decodeCommand(t, workDC.CommandBytes)
	if workCmd.GetProbeLatency() == nil || !workCmd.GetProbeLatency().GetWork() || !workDC.ForceRelay {
		t.Fatalf("expected force-relay probe_latency(work=true), got %+v force=%v", workCmd, workDC.ForceRelay)
	}

	// Each work probe finishes in 2140ms: wire 2090ms, computer 1790ms
	// (execute 1770ms > queue 10ms) -> network 300ms, this device 50ms.
	answerWorkProbes(t, c, workDC, curNow+2140, 2140, func(dc *corev1.DispatchCommandEffect) *corev1.CommandOutcomeEvent {
		return probeResultOutcome(dc, false, 2090, 1_790_000, 10_000, 1_770_000)
	})
	vm = viewSettingsVM(t, c)
	if vm.GetConnCheck().GetBusy() {
		t.Fatalf("expected busy=false after completion")
	}
	lat := findMachineCard(t, vm, "m-relay").GetLatency()
	if lat.State != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_DONE ||
		!lat.Slow ||
		lat.GetValueText().GetKey() != text.KeyConnectionLatencyMsSlow ||
		lat.GetValueText().GetArgs()[0].GetStrValue() != "2,140" ||
		len(lat.Segments) != 3 ||
		lat.Segments[0].Slow ||
		lat.Segments[0].GetValueText().GetArgs()[0].GetStrValue() != "300" ||
		lat.Segments[2].GetLabelText().GetKey() != text.KeyConnectionLatencyLocal ||
		lat.Segments[2].GetValueText().GetArgs()[0].GetStrValue() != "50" ||
		lat.GetNoteText().GetKey() != text.KeyConnectionLatencyRunsRange ||
		!lat.Segments[1].Slow ||
		lat.Segments[1].GetValueText().GetArgs()[0].GetStrValue() != "1,790" ||
		lat.Segments[1].GetDetailText().GetKey() != text.KeyConnectionLatencyMostlyRunning ||
		lat.Segments[1].GetDetailText().GetArgs()[0].GetStrValue() != "1,770" {
		t.Fatalf("unexpected DONE relay view: %+v", lat)
	}
}

func TestConnCheckDirectSlowQueueReroutedAndSingleRelayFallback(t *testing.T) {
	c := bootstrapReadyApp(t, []*corev1.DemoMachine{
		testrelay.DemoMachine("m-direct", true, 0, &v1.MachineMeta{Hostname: "MacBook", ProtocolVersion: sync.PeerVersion}),
		testrelay.DemoMachine("m-reroute", true, 0, &v1.MachineMeta{Hostname: "Studio", ProtocolVersion: sync.PeerVersion}),
		testrelay.DemoMachine("m-single-relay", true, 0, &v1.MachineMeta{Hostname: "Mini", ProtocolVersion: sync.PeerVersion}),
	}, nil)
	now := int64(1_791_078_061_000)

	// Seed direct reports (even with ActiveRttMs set, ConnCheck must NOT fall back to
	// ICE ActiveRttMs; without direct probe samples it waits for the 3s sample timer).
	c.Dispatch(&corev1.Event{
		NowMs: now,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				DirectReports: []*corev1.DemoDirectReport{
					{
						MachineId: "m-direct",
						Enabled:   true,
						Report: &corev1.DirectRouteReport{
							Enabled:        true,
							Capable:        true,
							State:          corev1.DirectRouteState_DIRECT_ROUTE_STATE_CONNECTED,
							ReadRoute:      corev1.DirectPathChoice_DIRECT_PATH_CHOICE_DIRECT,
							HasActiveRttMs: true,
							ActiveRttMs:    8,
						},
					},
					{
						MachineId: "m-reroute",
						Enabled:   true,
						Report: &corev1.DirectRouteReport{
							Enabled:   true,
							Capable:   true,
							State:     corev1.DirectRouteState_DIRECT_ROUTE_STATE_CONNECTED,
							ReadRoute: corev1.DirectPathChoice_DIRECT_PATH_CHOICE_DIRECT,
						},
					},
					{
						MachineId: "m-single-relay",
						Enabled:   true,
						Report: &corev1.DirectRouteReport{
							Enabled:   true,
							Capable:   true,
							State:     corev1.DirectRouteState_DIRECT_ROUTE_STATE_CONNECTED,
							ReadRoute: corev1.DirectPathChoice_DIRECT_PATH_CHOICE_DIRECT,
						},
					},
				},
			},
		}}},
	})

	startBatch := c.Dispatch(&corev1.Event{
		NowMs:  now + 10,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
	})
	if dcs := collectDispatchedCommands(startBatch); len(dcs) != 0 {
		t.Fatalf("expected direct machines with 0 probe samples to wait 3s instead of reading ICE RTT, got %+v", dcs)
	}

	// Fire 3s sample wait timers for all three direct machines -> dispatches work probes.
	workStart := now + 10 + latency.DirectSampleWaitMs
	byMachine := map[string]*corev1.DispatchCommandEffect{}
	for _, mid := range []string{"m-direct", "m-reroute", "m-single-relay"} {
		st := findConnCheckTimer(startBatch, connCheckSampleTimerPrefix, mid)
		if st == nil || st.DelayMs != latency.DirectSampleWaitMs {
			t.Fatalf("expected 3s sample timer for %s, got %+v", mid, st)
		}
		fired := fireTimer(c, workStart, st)
		dcs := collectDispatchedCommands(fired)
		if len(dcs) != 1 || dcs[0].ForceRelay {
			t.Fatalf("expected 1 non-forced work probe for %s, got %+v", mid, dcs)
		}
		cmd := decodeCommand(t, dcs[0].CommandBytes)
		if cmd.GetProbeLatency() == nil || !cmd.GetProbeLatency().GetWork() {
			t.Fatalf("direct machine %s must send work probe, got %+v", mid, cmd)
		}
		byMachine[mid] = dcs[0]
	}

	// 1. m-reroute: Attempt 1 fails on direct (path_changed) at +3000ms -> sync retries Attempt 2 over relay
	//    (AttemptCount == 2 && TriedDirect == true) -> shows Rerouted + 3 segments including WaitDirect,
	//    and stops probing: more probes would each wait for direct again.
	retryBatch := c.Dispatch(&corev1.Event{
		NowMs: workStart + 3000,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: directPathChangedOutcome(byMachine["m-reroute"]),
		}}},
	})
	retryDCs := collectDispatchedCommands(retryBatch)
	if len(retryDCs) != 1 || !retryDCs[0].ForceRelay || retryDCs[0].RequestId != byMachine["m-reroute"].RequestId {
		t.Fatalf("expected relay retry attempt for m-reroute, got %+v", retryDCs)
	}
	rerouteDone := c.Dispatch(&corev1.Event{
		NowMs: workStart + 3420,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: probeResultOutcome(retryDCs[0], false, 374, 64_000, 10_000, 50_000),
		}}},
	})
	if dcs := collectDispatchedCommands(rerouteDone); len(dcs) != 0 {
		t.Fatalf("expected no more probes after a reroute, got %+v", dcs)
	}

	// 2. m-single-relay: Single attempts complete over relay (AttemptCount == 1 && !TriedDirect), 720ms each.
	//    Network RTT is recalculated on relay (700 - 50 = 650ms, NOT slow because relay threshold is 800ms),
	//    no WaitDirect segment, and no SummaryOverrideText. The first probe also waited for m-reroute, so
	//    it is the slowest and the shown one is a 720ms probe.
	last := answerWorkProbes(t, c, byMachine["m-single-relay"], workStart+3420+720, 720, func(dc *corev1.DispatchCommandEffect) *corev1.CommandOutcomeEvent {
		return probeResultOutcome(dc, false, 700, 50_000, 5_000, 40_000)
	})

	// 3. m-direct completes over direct in 1250ms: wire 1198ms - computer 1190ms = 8ms network, queued 1150ms.
	answerWorkProbes(t, c, byMachine["m-direct"], last+1250, 1250, func(dc *corev1.DispatchCommandEffect) *corev1.CommandOutcomeEvent {
		return probeResultOutcome(dc, true, 1198, 1_190_000, 1_150_000, 25_000)
	})

	vm := viewSettingsVM(t, c)
	latDirect := findMachineCard(t, vm, "m-direct").GetLatency()
	if !latDirect.Slow ||
		latDirect.Segments[0].Slow ||
		latDirect.Segments[0].GetValueText().GetArgs()[0].GetStrValue() != "8" ||
		!latDirect.Segments[1].Slow ||
		latDirect.Segments[1].GetDetailText().GetKey() != text.KeyConnectionLatencyMostlyQueued ||
		latDirect.Segments[1].GetDetailText().GetArgs()[0].GetStrValue() != "1,150" ||
		latDirect.Segments[2].GetValueText().GetArgs()[0].GetStrValue() != "52" {
		t.Fatalf("unexpected direct slow-queued view: %+v", latDirect)
	}

	latReroute := findMachineCard(t, vm, "m-reroute").GetLatency()
	if !latReroute.Slow ||
		latReroute.GetRouteSummaryText().GetKey() != text.KeyConnectionLatencyRerouted ||
		len(latReroute.Segments) != 3 ||
		latReroute.Segments[0].Slow ||
		latReroute.Segments[0].GetValueText().GetArgs()[0].GetStrValue() != "310" ||
		latReroute.Segments[1].Slow ||
		latReroute.Segments[1].GetValueText().GetArgs()[0].GetStrValue() != "64" ||
		!latReroute.Segments[2].Slow ||
		latReroute.Segments[2].GetLabelText().GetKey() != text.KeyConnectionLatencyWaitDirect ||
		latReroute.Segments[2].GetValueText().GetArgs()[0].GetStrValue() != "3,046" ||
		latReroute.GetNoteText() != nil {
		t.Fatalf("unexpected rerouted view: %+v", latReroute)
	}

	latSingle := findMachineCard(t, vm, "m-single-relay").GetLatency()
	if latSingle.Slow ||
		latSingle.GetRouteSummaryText().GetKey() == text.KeyConnectionLatencyRerouted ||
		latSingle.GetValueText().GetArgs()[0].GetStrValue() != "720" ||
		len(latSingle.Segments) != 3 ||
		latSingle.Segments[0].Slow ||
		latSingle.Segments[0].GetValueText().GetArgs()[0].GetStrValue() != "650" ||
		latSingle.Segments[1].Slow ||
		latSingle.Segments[1].GetValueText().GetArgs()[0].GetStrValue() != "50" ||
		latSingle.Segments[2].GetValueText().GetArgs()[0].GetStrValue() != "20" ||
		latSingle.GetNoteText().GetArgs()[1].GetStrValue() != "720" ||
		latSingle.GetNoteText().GetArgs()[2].GetStrValue() != "4,140" {
		t.Fatalf("unexpected single-attempt relay fallback view: %+v", latSingle)
	}
}

func TestConnCheckUnsupportedOutdatedDirectAndRelay(t *testing.T) {
	c := bootstrapReadyApp(t, []*corev1.DemoMachine{
		testrelay.DemoMachine("m-direct", true, 0, &v1.MachineMeta{Hostname: "MacBook", ProtocolVersion: sync.PeerVersion}),
		testrelay.DemoMachine("m-relay", true, 0, &v1.MachineMeta{Hostname: "Lab", ProtocolVersion: sync.PeerVersion}),
	}, nil)
	now := int64(1_791_078_061_000)

	c.Dispatch(&corev1.Event{
		NowMs: now,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				DirectReports: []*corev1.DemoDirectReport{
					{
						MachineId: "m-direct",
						Enabled:   true,
						Report: &corev1.DirectRouteReport{
							Enabled:   true,
							Capable:   true,
							State:     corev1.DirectRouteState_DIRECT_ROUTE_STATE_CONNECTED,
							ReadRoute: corev1.DirectPathChoice_DIRECT_PATH_CHOICE_DIRECT,
						},
					},
				},
			},
		}}},
	})
	startBatch := c.Dispatch(&corev1.Event{
		NowMs:  now + 10,
		MonoMs: 1_000,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
	})
	statusBatch := completeHealthzProbes(t, c, startBatch, now+10, 1_000, 50)
	relayDCs := collectDispatchedCommands(statusBatch)
	if len(relayDCs) != 1 || relayDCs[0].MachineId != "m-relay" {
		t.Fatalf("expected 1 relay echo probe, got %+v", relayDCs)
	}
	sampleTimer := findConnCheckTimer(startBatch, connCheckSampleTimerPrefix, "m-direct")
	if sampleTimer == nil {
		t.Fatalf("expected sample wait timer for m-direct")
	}
	directFired := fireTimer(c, now+10+latency.DirectSampleWaitMs, sampleTimer)
	directDCs := collectDispatchedCommands(directFired)
	if len(directDCs) != 1 || directDCs[0].MachineId != "m-direct" {
		t.Fatalf("expected 1 direct work probe, got %+v", directDCs)
	}

	for _, dc := range []*corev1.DispatchCommandEffect{directDCs[0], relayDCs[0]} {
		b := c.Dispatch(&corev1.Event{
			NowMs: now + 10 + latency.DirectSampleWaitMs + 40,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
				CommandOutcome: probeInvalidBodyOutcome(dc, dc.MachineId == "m-direct"),
			}}},
		})
		if followUps := collectDispatchedCommands(b); len(followUps) != 0 {
			t.Fatalf("unsupported machine %s must not dispatch follow-up probes, got %+v", dc.MachineId, followUps)
		}
	}

	vm := viewSettingsVM(t, c)
	latDirect := findMachineCard(t, vm, "m-direct").GetLatency()
	if latDirect.State != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_UNSUPPORTED ||
		latDirect.GetValueText().GetKey() != text.KeyConnectionLatencyOutdated ||
		len(latDirect.Segments) != 0 ||
		latDirect.GetNoteText().GetKey() != text.KeyConnectionLatencyOutdatedAll {
		t.Fatalf("unexpected direct UNSUPPORTED view: %+v", latDirect)
	}
	latRelay := findMachineCard(t, vm, "m-relay").GetLatency()
	if latRelay.State != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_UNSUPPORTED ||
		latRelay.GetValueText().GetKey() != text.KeyConnectionLatencyOutdated ||
		len(latRelay.Segments) != 0 ||
		latRelay.GetNoteText().GetKey() != text.KeyConnectionLatencyOutdatedAll {
		t.Fatalf("unexpected relay UNSUPPORTED view: %+v", latRelay)
	}
}

func TestConnCheckTimeoutsServerUnavailableAndStopCancel(t *testing.T) {
	t.Run("echo_5s_timeout_and_work_15s_timeout", func(t *testing.T) {
		c := bootstrapReadyApp(t, []*corev1.DemoMachine{
			testrelay.DemoMachine("m-echo-to", true, 0, &v1.MachineMeta{Hostname: "Studio", ProtocolVersion: sync.PeerVersion}),
			testrelay.DemoMachine("m-work-to", true, 0, &v1.MachineMeta{Hostname: "VPS-dev", ProtocolVersion: sync.PeerVersion}),
		}, nil)
		now := int64(1_791_078_061_000)

		startBatch := c.Dispatch(&corev1.Event{
			NowMs:  now + 10,
			MonoMs: 1_000,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
		})
		statusBatch := completeHealthzProbes(t, c, startBatch, now+10, 1_000, 40)
		echoTimer := findConnCheckTimer(statusBatch, connCheckEchoTimerPrefix, "m-echo-to")
		if echoTimer == nil || echoTimer.DelayMs != latency.EchoTimeoutMs {
			t.Fatalf("expected 5s echo timer for m-echo-to, got %+v", echoTimer)
		}

		// Drive m-work-to through 3 slow relay echoes (median 900ms >= 800ms slow) into work phase.
		var workToDC *corev1.DispatchCommandEffect
		for _, dc := range collectDispatchedCommands(statusBatch) {
			if dc.MachineId == "m-work-to" {
				workToDC = dc
			}
		}
		if workToDC == nil {
			t.Fatalf("expected echo dispatch for m-work-to")
		}
		curNow := now + 20
		var workTimer *corev1.ScheduleTimerEffect
		for i := range 3 {
			curNow += 910
			b := c.Dispatch(&corev1.Event{
				NowMs: curNow,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
					CommandOutcome: probeResultOutcome(workToDC, false, 910, 10_000, 1_000, 0),
				}}},
			})
			dcs := collectDispatchedCommands(b)
			if len(dcs) != 1 {
				t.Fatalf("after echo #%d expected next probe for m-work-to, got %+v", i, dcs)
			}
			workToDC = dcs[0]
			if i == 2 {
				workTimer = findConnCheckTimer(b, connCheckWorkTimerPrefix, "m-work-to")
			}
		}
		if workTimer == nil || workTimer.DelayMs != latency.WorkTimeoutMs {
			t.Fatalf("expected 15s work timer for m-work-to, got %+v", workTimer)
		}

		// Fire echo 5s timeout -> cancels echo in Core, marks FAILED with Over 5 s stuck.
		fireTimer(c, now+20+latency.EchoTimeoutMs, echoTimer)

		// Fire work 15s timeout -> cancels work in Core, marks FAILED with slow network + Over 15 s stuck.
		fireTimer(c, curNow+latency.WorkTimeoutMs, workTimer)

		vm := viewSettingsVM(t, c)
		latEcho := findMachineCard(t, vm, "m-echo-to").GetLatency()
		if latEcho.State != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_FAILED ||
			latEcho.GetValueText().GetKey() != text.KeyConnectionLatencyNoReply ||
			!latEcho.Segments[0].Stuck || latEcho.Segments[0].Slow ||
			latEcho.Segments[0].GetValueText().GetArgs()[0].GetIntValue() != 5 ||
			latEcho.Segments[1].GetValueText().GetKey() != text.KeyConnectionNotChecked {
			t.Fatalf("unexpected echo timeout view: %+v", latEcho)
		}

		latWork := findMachineCard(t, vm, "m-work-to").GetLatency()
		if latWork.State != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_FAILED ||
			latWork.GetValueText().GetKey() != text.KeyConnectionLatencyComputerNoReply ||
			!latWork.Segments[0].Slow ||
			!latWork.Segments[1].Stuck || latWork.Segments[1].Slow ||
			latWork.Segments[1].GetValueText().GetArgs()[0].GetIntValue() != 15 {
			t.Fatalf("unexpected work timeout view: %+v", latWork)
		}
	})

	t.Run("server_unavailable_skips_relay_keeps_direct", func(t *testing.T) {
		c := bootstrapReadyApp(t, []*corev1.DemoMachine{
			testrelay.DemoMachine("m-direct", true, 0, &v1.MachineMeta{Hostname: "MacBook", ProtocolVersion: sync.PeerVersion}),
			testrelay.DemoMachine("m-relay", true, 0, &v1.MachineMeta{Hostname: "VPS-dev", ProtocolVersion: sync.PeerVersion}),
		}, nil)
		now := int64(1_791_078_061_000)

		c.Dispatch(&corev1.Event{
			NowMs: now,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
				SeedDemoWorld: &corev1.SeedDemoWorldEvent{
					DirectReports: []*corev1.DemoDirectReport{
						{
							MachineId: "m-direct",
							Enabled:   true,
							Report: &corev1.DirectRouteReport{
								Enabled:   true,
								Capable:   true,
								State:     corev1.DirectRouteState_DIRECT_ROUTE_STATE_CONNECTED,
								ReadRoute: corev1.DirectPathChoice_DIRECT_PATH_CHOICE_DIRECT,
							},
						},
					},
				},
			}}},
		})
		startBatch := c.Dispatch(&corev1.Event{
			NowMs:  now + 10,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
		})
		if findConnCheckTimer(startBatch, connCheckSampleTimerPrefix, "m-direct") == nil {
			t.Fatalf("expected direct machine sample timer on ConnCheckStart")
		}

		// Server /healthz fails -> UNAVAILABLE -> relay machine transitions to NOT_CHECKED, direct unaffected.
		healthzOpID := findHealthzRpcs(startBatch)[0].OpId
		c.Dispatch(&corev1.Event{
			NowMs:  now + 100,
			MonoMs: 1_100,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: healthzOpID, TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK, DiagnosticMessage: "unreachable"},
			}}},
		})
		vm := viewSettingsVM(t, c)
		if got := findMachineCard(t, vm, "m-relay").GetLatency().GetState(); got != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_NOT_CHECKED {
			t.Fatalf("expected relay machine NOT_CHECKED when server unavailable, got %v", got)
		}
		if got := findMachineCard(t, vm, "m-direct").GetLatency().GetState(); got != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_MEASURING {
			t.Fatalf("expected direct machine still MEASURING when server unavailable, got %v", got)
		}
	})

	t.Run("stop_and_logout_cancel_inflight_and_ignore_late_outcomes", func(t *testing.T) {
		c := bootstrapReadyApp(t, []*corev1.DemoMachine{
			testrelay.DemoMachine("m-relay", true, 0, &v1.MachineMeta{Hostname: "VPS-dev", ProtocolVersion: sync.PeerVersion}),
		}, nil)
		now := int64(1_791_078_061_000)

		startBatch := c.Dispatch(&corev1.Event{
			NowMs:  now + 10,
			MonoMs: 1_000,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
		})
		statusBatch := completeHealthzProbes(t, c, startBatch, now+10, 1_000, 50)
		dcs := collectDispatchedCommands(statusBatch)
		if len(dcs) != 1 {
			t.Fatalf("expected 1 echo command, got %d", len(dcs))
		}

		c.Dispatch(&corev1.Event{
			NowMs:  now + 20,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStop{ConnCheckStop: &corev1.ConnCheckStopEvent{}}}},
		})

		// Late outcome after stop must not dispatch follow-up or flip state to DONE.
		lateBatch := c.Dispatch(&corev1.Event{
			NowMs: now + 50,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
				CommandOutcome: probeResultOutcome(dcs[0], false, 30, 5_000, 1_000, 0),
			}}},
		})
		if len(collectDispatchedCommands(lateBatch)) != 0 {
			t.Fatalf("late outcome after ConnCheckStop must not dispatch follow-up")
		}
		vm := viewSettingsVM(t, c)
		if vm.GetConnCheck().GetBusy() {
			t.Fatalf("expected busy=false after ConnCheckStop")
		}
		if got := findMachineCard(t, vm, "m-relay").GetLatency().GetState(); got != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_NOT_CHECKED {
			t.Fatalf("expected NOT_CHECKED after stop, got %v", got)
		}

		// Restart -> waits for fresh server /healthz -> WORKING dispatches -> ExternalLogout cancels cleanly.
		startBatch2 := c.Dispatch(&corev1.Event{
			NowMs:  now + 200,
			MonoMs: 2_000,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
		})
		statusBatch2 := completeHealthzProbes(t, c, startBatch2, now+200, 2_000, 50)
		dcs2 := collectDispatchedCommands(statusBatch2)
		if len(dcs2) != 1 {
			t.Fatalf("expected 1 echo command on restart after WORKING, got %d", len(dcs2))
		}
		c.Dispatch(&corev1.Event{
			NowMs:  now + 70,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExternalLogout{ExternalLogout: &corev1.ExternalLogoutEvent{}}}},
		})
		// Late outcome after ExternalLogout must not dispatch follow-up or flip state.
		lateLogoutBatch := c.Dispatch(&corev1.Event{
			NowMs: now + 90,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
				CommandOutcome: probeResultOutcome(dcs2[0], false, 30, 5_000, 1_000, 0),
			}}},
		})
		if len(collectDispatchedCommands(lateLogoutBatch)) != 0 {
			t.Fatalf("late outcome after ExternalLogout must not dispatch follow-up")
		}
	})

	t.Run("direct_zero_samples_waits_up_to_3s_then_runs_work", func(t *testing.T) {
		c := bootstrapReadyApp(t, []*corev1.DemoMachine{
			testrelay.DemoMachine("m-direct-nosamp", true, 0, &v1.MachineMeta{Hostname: "MacBook", ProtocolVersion: sync.PeerVersion}),
		}, nil)
		now := int64(1_791_078_061_000)

		c.Dispatch(&corev1.Event{
			NowMs: now,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
				SeedDemoWorld: &corev1.SeedDemoWorldEvent{
					DirectReports: []*corev1.DemoDirectReport{
						{
							MachineId: "m-direct-nosamp",
							Enabled:   true,
							Report: &corev1.DirectRouteReport{
								Enabled:   true,
								Capable:   true,
								State:     corev1.DirectRouteState_DIRECT_ROUTE_STATE_CONNECTED,
								ReadRoute: corev1.DirectPathChoice_DIRECT_PATH_CHOICE_DIRECT,
							},
						},
					},
				},
			}}},
		})
		startBatch := c.Dispatch(&corev1.Event{
			NowMs:  now + 10,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
		})
		if len(collectDispatchedCommands(startBatch)) != 0 {
			t.Fatalf("expected wait for direct probe sample before dispatching work")
		}
		sampleTimer := findConnCheckTimer(startBatch, connCheckSampleTimerPrefix, "m-direct-nosamp")
		if sampleTimer == nil || sampleTimer.DelayMs != latency.DirectSampleWaitMs {
			t.Fatalf("expected 3s sample wait timer, got %+v", sampleTimer)
		}
		// Fire 3s timer -> dispatches work probe even without probe sample.
		fired := fireTimer(c, now+10+latency.DirectSampleWaitMs, sampleTimer)
		dcs := collectDispatchedCommands(fired)
		if len(dcs) != 1 {
			t.Fatalf("expected work probe dispatched after 3s sample wait, got %d", len(dcs))
		}
		answerWorkProbes(t, c, dcs[0], now+10+latency.DirectSampleWaitMs+42, 42, func(dc *corev1.DispatchCommandEffect) *corev1.CommandOutcomeEvent {
			return probeResultOutcome(dc, true, 30, 12_000, 1_000, 10_000)
		})
		vm := viewSettingsVM(t, c)
		lat := findMachineCard(t, vm, "m-direct-nosamp").GetLatency()
		if lat.State != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_DONE || lat.Slow || len(lat.Segments) != 3 {
			t.Fatalf("unexpected direct no-sample fallback view: %+v", lat)
		}
	})
}

func TestSettingsOverviewGoldenConnCheckBreakdown(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "screens", "settings_overview.golden.pb"))
	if err != nil {
		t.Fatalf("read settings_overview.golden.pb: %v", err)
	}
	var bundle goldenv1.ScreenGoldenFile
	if err := proto.Unmarshal(raw, &bundle); err != nil {
		t.Fatalf("unmarshal golden bundle: %v", err)
	}
	var breakdown *corev1.SettingsViewModel
	for _, step := range bundle.Steps {
		for _, v := range step.Views {
			if v.Name == "connCheckBreakdown" {
				breakdown = v.GetViewModel().GetSettings()
				break
			}
		}
	}
	if breakdown == nil {
		t.Fatal("connCheckBreakdown snapshot missing from settings_overview.golden.pb")
	}
	if breakdown.GetConnCheck().GetBusy() {
		t.Fatalf("expected connCheckBreakdown busy=false, got true")
	}
	byID := map[string]*corev1.MachineListCardView{}
	for _, m := range breakdown.GetMachines() {
		byID[m.MachineId] = m
	}
	if lat := byID["m-cc-1-ok"].GetLatency(); lat.GetState() != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_DONE || lat.GetSlow() {
		t.Fatalf("m-cc-1-ok expected normal DONE, got %+v", lat)
	}
	if lat := byID["m-cc-2-slow"].GetLatency(); lat.GetState() != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_DONE || !lat.GetSlow() || len(lat.GetSegments()) != 3 || lat.GetSegments()[1].GetDetailText().GetKey() != text.KeyConnectionLatencyMostlyQueued {
		t.Fatalf("m-cc-2-slow expected slow computer queued, got %+v", lat)
	}
	if lat := byID["m-cc-3-reroute"].GetLatency(); lat.GetState() != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_DONE || !lat.GetSlow() || len(lat.GetSegments()) != 3 || lat.GetRouteSummaryText().GetKey() != text.KeyConnectionLatencyRerouted {
		t.Fatalf("m-cc-3-reroute expected rerouted with 3 segments, got %+v", lat)
	}
	if lat := byID["m-cc-4-outdated"].GetLatency(); lat.GetState() != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_UNSUPPORTED || lat.GetNoteText().GetKey() != text.KeyConnectionLatencyOutdatedAll {
		t.Fatalf("m-cc-4-outdated expected UNSUPPORTED, got %+v", lat)
	}
	if lat := byID["m-cc-5-timeout"].GetLatency(); lat.GetState() != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_FAILED || len(lat.GetSegments()) != 2 || !lat.GetSegments()[1].GetStuck() {
		t.Fatalf("m-cc-5-timeout expected FAILED computer timeout, got %+v", lat)
	}
}

func batchHasRenderEffect(batch *corev1.EffectBatch) bool {
	for _, ef := range batch.GetEffects() {
		if r := ef.GetLifecycle().GetRender(); r != nil && len(r.Screens) > 0 {
			return true
		}
	}
	return false
}

func batchRendersTarget(batch *corev1.EffectBatch, target corev1.ScreenTarget) bool {
	for _, ef := range batch.GetEffects() {
		if r := ef.GetLifecycle().GetRender(); r != nil {
			for _, s := range r.Screens {
				if s == target {
					return true
				}
			}
		}
	}
	return false
}

func TestConnCheckIntermediateSamplesSkipRenderEffects(t *testing.T) {
	c := bootstrapReadyApp(t, []*corev1.DemoMachine{
		testrelay.DemoMachine("m-relay", true, 0, &v1.MachineMeta{Hostname: "VPS-dev", ProtocolVersion: sync.PeerVersion}),
	}, nil)
	now := int64(1_791_078_061_000)

	startBatch := c.Dispatch(&corev1.Event{
		NowMs:  now + 10,
		MonoMs: 1_000,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
	})
	workingBatch := completeHealthzProbes(t, c, startBatch, now+10, 1_000, 40)
	dc := collectDispatchedCommands(workingBatch)[0]

	// Intermediate relay echo samples (1 and 2 of 3) must not emit any RenderEffect.
	for i := 0; i < latency.RelayEchoSamples; i++ {
		now += 20
		b := c.Dispatch(&corev1.Event{
			NowMs: now,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
				CommandOutcome: probeResultOutcome(dc, false, 30, 1_000, 0, 0),
			}}},
		})
		if i < latency.RelayEchoSamples-1 {
			if batchHasRenderEffect(b) {
				t.Fatalf("echo sample #%d unexpectedly emitted RenderEffect: %+v", i+1, b.Effects)
			}
		} else if !batchRendersTarget(b, corev1.ScreenTarget_SCREEN_TARGET_SETTINGS) {
			t.Fatalf("final echo sample should render SETTINGS once network latency is known")
		}
		dc = collectDispatchedCommands(b)[0]
	}

	// Intermediate work samples (1..4 of 5) must not emit any RenderEffect; the last one renders SETTINGS.
	for i := 0; i < latency.WorkSamples; i++ {
		now += 20
		b := c.Dispatch(&corev1.Event{
			NowMs: now,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
				CommandOutcome: probeResultOutcome(dc, false, 10, 3_000, 1_000, 2_000),
			}}},
		})
		if i < latency.WorkSamples-1 {
			if batchHasRenderEffect(b) {
				t.Fatalf("work sample #%d unexpectedly emitted RenderEffect: %+v", i+1, b.Effects)
			}
			dc = collectDispatchedCommands(b)[0]
		} else if !batchRendersTarget(b, corev1.ScreenTarget_SCREEN_TARGET_SETTINGS) {
			t.Fatalf("final work sample should render SETTINGS with completed breakdown")
		}
	}
}

func findHealthzRpcs(batch *corev1.EffectBatch) []*corev1.RelayRpcEffect {
	var out []*corev1.RelayRpcEffect
	for _, ef := range batch.GetEffects() {
		if rpc := ef.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_HEALTHZ {
			out = append(out, rpc)
		}
	}
	return out
}

func findRelayRpcCancels(batch *corev1.EffectBatch) []uint64 {
	var out []uint64
	for _, ef := range batch.GetEffects() {
		if cxl := ef.GetTransport().GetRelayRpcCancel(); cxl != nil {
			out = append(out, cxl.OpId)
		}
	}
	return out
}

func TestConnCheckCoreHealthzProbes(t *testing.T) {
	t.Run("three_probes_median_working_and_slow", func(t *testing.T) {
		cases := []struct {
			name      string
			rtts      [3]int64
			wantState corev1.ConnProbeState
			wantMs    int32
		}{
			{"working_median", [3]int64{420, 80, 140}, corev1.ConnProbeState_CONN_PROBE_STATE_WORKING, 140},
			{"slow_boundary_500ms", [3]int64{120, 620, 500}, corev1.ConnProbeState_CONN_PROBE_STATE_SLOW, 500},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c := bootstrapReadyApp(t, []*corev1.DemoMachine{
					testrelay.DemoMachine("m-relay", true, 0, &v1.MachineMeta{Hostname: "VPS", ProtocolVersion: sync.PeerVersion}),
				}, nil)
				now := int64(1_791_078_061_000)
				mono := int64(10_000)

				startBatch := c.Dispatch(&corev1.Event{
					NowMs:  now,
					MonoMs: mono,
					Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
				})
				rpcs := findHealthzRpcs(startBatch)
				if len(rpcs) != 1 || rpcs[0].TimeoutMs != latency.ServerHealthzTimeoutMs {
					t.Fatalf("expected 1 HEALTHZ RPC with 8s timeout on start, got %+v", rpcs)
				}
				if dcs := collectDispatchedCommands(startBatch); len(dcs) != 0 {
					t.Fatalf("expected relay machine to wait until /healthz completes, got %+v", dcs)
				}

				opID := rpcs[0].OpId
				var lastBatch *corev1.EffectBatch
				for i, rtt := range tc.rtts {
					now += rtt
					mono += rtt
					lastBatch = c.Dispatch(&corev1.Event{
						NowMs:  now,
						MonoMs: mono,
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
							RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: opID, HttpStatus: 200},
						}}},
					})
					nextRpcs := findHealthzRpcs(lastBatch)
					if i < 2 {
						if len(nextRpcs) != 1 || nextRpcs[0].TimeoutMs != latency.ServerHealthzTimeoutMs {
							t.Fatalf("probe #%d: expected next HEALTHZ RPC, got %+v", i+1, nextRpcs)
						}
						if dcs := collectDispatchedCommands(lastBatch); len(dcs) != 0 {
							t.Fatalf("probe #%d: relay echo must not start before 3rd probe", i+1)
						}
						opID = nextRpcs[0].OpId
					} else if len(nextRpcs) != 0 {
						t.Fatalf("unexpected 4th HEALTHZ RPC: %+v", nextRpcs)
					}
				}

				vm := viewSettingsVM(t, c)
				cc := vm.GetConnCheck()
				wantMsText := strconv.Itoa(int(tc.wantMs))
				if cc.GetServerState() != tc.wantState || len(cc.GetServerValueText().GetArgs()) == 0 || cc.GetServerValueText().GetArgs()[0].GetStrValue() != wantMsText {
					t.Fatalf("server verdict = (%v, %+v), want (%v, %s)", cc.GetServerState(), cc.GetServerValueText(), tc.wantState, wantMsText)
				}
				dcs := collectDispatchedCommands(lastBatch)
				if len(dcs) != 1 || dcs[0].MachineId != "m-relay" || !dcs[0].ForceRelay {
					t.Fatalf("expected relay machine echo to start after 3rd /healthz, got %+v", dcs)
				}
			})
		}
	})

	t.Run("failure_stops_probing_and_sets_localized_error", func(t *testing.T) {
		cases := []struct {
			name      string
			result    *corev1.RelayRpcResultEvent
			wantKey   string
			wantPlain string
		}{
			{
				name:    "http_503",
				result:  &corev1.RelayRpcResultEvent{HttpStatus: 503},
				wantKey: text.KeyErrorsServerReturned,
			},
			{
				name:    "timeout",
				result:  &corev1.RelayRpcResultEvent{TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_TIMEOUT, DiagnosticMessage: "connection timed out"},
				wantKey: text.KeyConnectionNoResponse,
			},
			{
				name:      "network_error",
				result:    &corev1.RelayRpcResultEvent{TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK, DiagnosticMessage: "Failed to fetch"},
				wantPlain: "Failed to fetch",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c := bootstrapReadyApp(t, []*corev1.DemoMachine{
					testrelay.DemoMachine("m-relay", true, 0, &v1.MachineMeta{Hostname: "VPS", ProtocolVersion: sync.PeerVersion}),
				}, nil)
				now := int64(1_791_078_061_000)
				mono := int64(10_000)
				startBatch := c.Dispatch(&corev1.Event{
					NowMs:  now,
					MonoMs: mono,
					Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
				})
				opID := findHealthzRpcs(startBatch)[0].OpId
				resEv := proto.CloneOf(tc.result)
				resEv.OpId = opID
				failBatch := c.Dispatch(&corev1.Event{
					NowMs:  now + 200,
					MonoMs: mono + 200,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
						RelayRpcResult: resEv,
					}}},
				})
				if next := findHealthzRpcs(failBatch); len(next) != 0 {
					t.Fatalf("failure must not launch additional /healthz probes, got %+v", next)
				}
				vm := viewSettingsVM(t, c)
				cc := vm.GetConnCheck()
				if cc.GetServerState() != corev1.ConnProbeState_CONN_PROBE_STATE_UNAVAILABLE {
					t.Fatalf("expected UNAVAILABLE, got %v", cc.GetServerState())
				}
				if tc.wantKey != "" && cc.GetServerValueText().GetKey() != tc.wantKey {
					t.Fatalf("server failure key = %q, want %q (%+v)", cc.GetServerValueText().GetKey(), tc.wantKey, cc.GetServerValueText())
				}
				if tc.wantPlain != "" && cc.GetServerValueText().GetLiteral() != tc.wantPlain {
					t.Fatalf("server failure literal = %q, want %q", cc.GetServerValueText().GetLiteral(), tc.wantPlain)
				}
				if got := findMachineCard(t, vm, "m-relay").GetLatency().GetState(); got != corev1.MachineLatencyState_MACHINE_LATENCY_STATE_NOT_CHECKED {
					t.Fatalf("relay machine should become NOT_CHECKED when server is unavailable, got %v", got)
				}
			})
		}
	})

	t.Run("stop_cancels_inflight_healthz_and_ignores_late_result", func(t *testing.T) {
		c := bootstrapReadyApp(t, []*corev1.DemoMachine{
			testrelay.DemoMachine("m-relay", true, 0, &v1.MachineMeta{Hostname: "VPS", ProtocolVersion: sync.PeerVersion}),
		}, nil)
		now := int64(1_791_078_061_000)
		mono := int64(10_000)
		startBatch := c.Dispatch(&corev1.Event{
			NowMs:  now,
			MonoMs: mono,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
		})
		opID := findHealthzRpcs(startBatch)[0].OpId

		stopBatch := c.Dispatch(&corev1.Event{
			NowMs:  now + 50,
			MonoMs: mono + 50,
			Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStop{ConnCheckStop: &corev1.ConnCheckStopEvent{}}}},
		})
		cancels := findRelayRpcCancels(stopBatch)
		if len(cancels) != 1 || cancels[0] != opID {
			t.Fatalf("expected RelayRpcCancelEffect for op %d, got %v", opID, cancels)
		}
		if got := viewSettingsVM(t, c).GetConnCheck().GetServerState(); got != corev1.ConnProbeState_CONN_PROBE_STATE_NOT_CHECKED {
			t.Fatalf("expected NOT_CHECKED after stopping mid-probe, got %v", got)
		}
		// Late result for canceled op must be ignored.
		lateBatch := c.Dispatch(&corev1.Event{
			NowMs:  now + 100,
			MonoMs: mono + 100,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: opID, HttpStatus: 200},
			}}},
		})
		if len(findHealthzRpcs(lateBatch)) != 0 {
			t.Fatalf("late result after stop must not emit another /healthz probe")
		}
	})
}

func TestConnCheckElapsedTimerAndServerHost(t *testing.T) {
	c := New()
	defer c.Close()

	t0 := int64(200_000)
	c.Dispatch(&corev1.Event{
		NowMs: t0,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{
				RandomIds:  []string{"id-1", "id-2", "id-3", "id-4"},
				UnitFloats: []float64{0.5, 0.5, 0.5, 0.5},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: t0,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ClientInit{
			ClientInit: &corev1.ClientInitEvent{
				Platform:         "android",
				Foreground:       true,
				NetworkAvailable: true,
				DefaultServer:    "https://relay.example.com/",
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: t0,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				HoldConnecting: proto.Bool(true),
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "dev-1",
					AuthorityDeviceId: "dev-1",
					LeaseEndMs:        99999999,
				},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs:  t0,
		MonoMs: t0,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})

	findElapsed := func(b *corev1.EffectBatch) *corev1.ScheduleTimerEffect {
		for _, eff := range b.GetEffects() {
			if st := eff.GetLifecycle().GetScheduleTimer(); st != nil &&
				st.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT &&
				st.Key == connCheckElapsedTickKey {
				return st
			}
		}
		return nil
	}
	hasElapsedCancel := func(b *corev1.EffectBatch) bool {
		for _, eff := range b.GetEffects() {
			if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil &&
				ct.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT &&
				ct.Key == connCheckElapsedTickKey {
				return true
			}
		}
		return false
	}

	// Opening ConnCheck right at t0 shows elapsed=0 and initial "连接" label (everOnline=false).
	startAtZero := c.Dispatch(&corev1.Event{
		NowMs:  t0,
		MonoMs: t0,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
	})
	tmr0 := findElapsed(startAtZero)
	if tmr0 == nil || tmr0.DelayMs != 1_000 {
		t.Fatalf("expected 1000ms %s timer while connecting in ConnCheck, got %+v", connCheckElapsedTickKey, tmr0)
	}
	cc0 := viewSettingsVM(t, c).GetConnCheck()
	if cc0.GetServerHost() != "relay.example.com" {
		t.Fatalf("server_host = %q, want relay.example.com", cc0.GetServerHost())
	}
	if !cc0.GetIsConnecting() || cc0.GetDisconnectedHintText().GetKey() != text.KeyConnectionSecElapsed {
		t.Fatalf("expected live sec_elapsed notice, got %+v", cc0)
	}
	if got := cc0.GetDisconnectedHintText().GetArgs()[0].GetTextValue().GetKey(); got != text.KeyConnectionConnectingConnCheckLabel {
		t.Fatalf("initial action label = %q, want %q", got, text.KeyConnectionConnectingConnCheckLabel)
	}
	if got := cc0.GetDisconnectedHintText().GetArgs()[2].GetIntValue(); got != 0 {
		t.Fatalf("elapsed at t0 = %d, want 0", got)
	}

	// Backgrounding cancels the 1s elapsed timer; foregrounding re-arms it.
	bgBatch := c.Dispatch(&corev1.Event{
		NowMs:  t0 + 1_000,
		MonoMs: t0 + 1_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND},
		}}},
	})
	if !hasElapsedCancel(bgBatch) {
		t.Fatal("SYNC_LIFECYCLE_KIND_BACKGROUND must cancel elapsed tick timer")
	}
	fgBatch := c.Dispatch(&corev1.Event{
		NowMs:  t0 + 2_000,
		MonoMs: t0 + 2_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND},
		}}},
	})
	tmr1 := findElapsed(fgBatch)
	if tmr1 == nil || tmr1.DelayMs != 1_000 {
		t.Fatalf("SYNC_LIFECYCLE_KIND_FOREGROUND must re-arm 1000ms %s timer, got %+v", connCheckElapsedTickKey, tmr1)
	}
	if got := viewSettingsVM(t, c).GetConnCheck().GetDisconnectedHintText().GetArgs()[2].GetIntValue(); got != 2 {
		t.Fatalf("elapsed at t0+2s = %d, want 2", got)
	}

	// Firing the 1s timer renders Settings, advances elapsed count, and re-arms.
	tickBatch := c.Dispatch(&corev1.Event{
		NowMs:  t0 + 3_000,
		MonoMs: t0 + 3_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: tmr1.TimerId,
				Kind:    corev1.TimerKind_TIMER_KIND_UI_TRANSIENT,
				Key:     tmr1.Key,
			},
		}}},
	})
	if findElapsed(tickBatch) == nil {
		t.Fatal("expected elapsed tick timer to re-arm")
	}
	if got := viewSettingsVM(t, c).GetConnCheck().GetDisconnectedHintText().GetArgs()[2].GetIntValue(); got != 3 {
		t.Fatalf("elapsed at t0+3s = %d, want 3", got)
	}

	// Closing ConnCheck cancels the 1s elapsed timer.
	stopBatch := c.Dispatch(&corev1.Event{
		NowMs:  t0 + 3_100,
		MonoMs: t0 + 3_100,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStop{ConnCheckStop: &corev1.ConnCheckStopEvent{}}}},
	})
	if !hasElapsedCancel(stopBatch) {
		t.Fatal("ConnCheckStop must cancel elapsed tick timer")
	}

	// Live stream test: connecting (StreamReady) cancels the 1s timer and sets everOnline=true;
	// a subsequent disconnect + reconnect shows "重连" label + previousFailure + step switch.
	c2 := New()
	defer c2.Close()
	fx := testrelay.New(t, t0)
	fx.Bootstrap(func(ev *corev1.Event) []*corev1.Effect { return c2.Dispatch(ev).GetEffects() }, t0)
	c2.m.sync.SecurityEngine().SetAuthToken("tok-conncheck", t0+7*86_400_000)
	start2 := c2.Dispatch(&corev1.Event{
		NowMs:  t0,
		MonoMs: t0,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	legID := testrelay.FindOpenStreamLeg(start2.Effects)
	if legID == 0 {
		t.Fatal("expected OpenStream leg")
	}
	c2.Dispatch(&corev1.Event{
		NowMs:  t0 + 500,
		MonoMs: t0 + 500,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}},
	})
	readyBatch := c2.Dispatch(&corev1.Event{
		NowMs:  t0 + 1_000,
		MonoMs: t0 + 1_000,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: t0 + 1_000},
		}}},
	})
	if !hasElapsedCancel(readyBatch) {
		t.Fatal("connecting (StreamReady) must cancel elapsed tick timer")
	}
	// Disconnect with error detail -> enters reconnecting (everOnline=true) with previousFailure.
	c2.Dispatch(&corev1.Event{
		NowMs:  t0 + 2_000,
		MonoMs: t0 + 2_000,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
			StreamClosed: &corev1.StreamClosedEvent{
				LegId:  legID,
				Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_TIMEOUT,
			},
		}}},
	})
	// Trigger reconnect attempt so ConnectionStep + ConnectionStartedAtMs are populated.
	reconnBatch := c2.Dispatch(&corev1.Event{
		NowMs:  t0 + 2_100,
		MonoMs: t0 + 2_100,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_RECONNECT_NOW},
		}}},
	})
	if findElapsed(reconnBatch) == nil {
		t.Fatal("expected elapsed tick timer to start on reconnect")
	}
	ccReconn := viewSettingsVM(t, c2).GetConnCheck()
	if !ccReconn.GetIsConnecting() || ccReconn.GetDisconnectedHintText().GetKey() != text.KeyConnectionSecElapsed {
		t.Fatalf("expected reconnecting sec_elapsed hint, got %+v", ccReconn)
	}
	args := ccReconn.GetDisconnectedHintText().GetArgs()
	if args[0].GetTextValue().GetKey() != text.KeyConnectionReconnectingConnCheckLabel {
		t.Fatalf("everOnline action label = %q, want %q", args[0].GetTextValue().GetKey(), text.KeyConnectionReconnectingConnCheckLabel)
	}
	if args[3].GetTextValue().GetKey() != text.KeyConnectionLastFailure {
		t.Fatalf("expected previousFailure with key %q, got %+v", text.KeyConnectionLastFailure, args[3])
	}
}
