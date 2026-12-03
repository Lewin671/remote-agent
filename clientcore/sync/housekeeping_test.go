package sync

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestPruneUntrustedCaches(t *testing.T) {
	eng := NewEngine()
	eng.machines["m-trusted"] = &MachineEntry{Machine: lists.Machine{ID: "m-trusted", Online: true}}
	eng.machines["m-untrusted"] = &MachineEntry{Machine: lists.Machine{ID: "m-untrusted", Online: true}}
	eng.security.Loaded = true
	eng.security.IsMember = true
	eng.security.TrustedMachines = map[string]bool{"m-trusted": true}

	ctx := &StepContext{}
	eng.pruneUntrustedCaches(ctx)

	var schedDel, usageDel []string
	for _, eff := range ctx.Raw {
		if sd := eff.GetStorage().GetScheduleDeleteCache(); sd != nil {
			schedDel = append(schedDel, sd.MachineId)
		}
		if uc := eff.GetStorage().GetUsageCacheRequest(); uc != nil && uc.DeleteCache {
			usageDel = append(usageDel, uc.MachineId)
		}
	}
	if len(schedDel) != 1 || schedDel[0] != "m-untrusted" {
		t.Fatalf("expected schedule delete for m-untrusted only, got %v", schedDel)
	}
	if len(usageDel) != 1 || usageDel[0] != "m-untrusted" {
		t.Fatalf("expected usage delete for m-untrusted only, got %v", usageDel)
	}

	// Second call is idempotent (no duplicate deletes).
	ctx2 := &StepContext{}
	eng.pruneUntrustedCaches(ctx2)
	if len(ctx2.Raw) != 0 {
		t.Fatalf("expected no duplicate prune effects, got %d", len(ctx2.Raw))
	}

	// Removal prunes remaining trusted machines too.
	eng.removed = true
	ctx3 := &StepContext{}
	eng.pruneUntrustedCaches(ctx3)
	schedDel = nil
	usageDel = nil
	for _, eff := range ctx3.Raw {
		if sd := eff.GetStorage().GetScheduleDeleteCache(); sd != nil {
			schedDel = append(schedDel, sd.MachineId)
		}
		if uc := eff.GetStorage().GetUsageCacheRequest(); uc != nil && uc.DeleteCache {
			usageDel = append(usageDel, uc.MachineId)
		}
	}
	if len(schedDel) != 1 || schedDel[0] != "m-trusted" || len(usageDel) != 1 || usageDel[0] != "m-trusted" {
		t.Fatalf("expected removal to prune m-trusted, got sched=%v usage=%v", schedDel, usageDel)
	}
}

func TestMaybeDescribeSelfGuards(t *testing.T) {
	eng := NewEngine()
	// Complete workflow bootstrap so HasWorkflowBootstrapped() is true.
	eng.HandleEvent(&corev1.Event{
		NowMs: 1_000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				InlineCrypto:      true,
				DeviceId:          "self-1",
				Platform:          "web",
				DeviceDescription: "Safari on macOS",
			},
		}}},
	})
	_, res := eng.HandleEvent(&corev1.Event{
		NowMs: 1_010,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityAction{
			SecurityAction: &corev1.SecurityWorkflowActionEvent{
				ActionId: 1,
				Action:   &corev1.SecurityWorkflowActionEvent_Bootstrap{Bootstrap: &corev1.SecurityActionEmpty{}},
			},
		}}},
	})
	var storageOp uint64
	for _, eff := range res.Effects {
		if st := eff.GetSecurity().GetSecurityStorage(); st != nil {
			storageOp = st.OpId
		}
	}
	eng.HandleEvent(&corev1.Event{
		NowMs: 1_020,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: storageOp},
		}}},
	})

	eng.running = true
	eng.w.World.Connection = lists.ConnConnected
	eng.security.Loaded = true
	eng.security.IsMember = true
	eng.security.SelfDeviceID = "self-1"
	eng.security.LeaseEndMs = 9_999

	// When device already matches platform & has description, no attempt is triggered.
	eng.devices["self-1"] = &DeviceEntry{
		ID:      "self-1",
		MetaRev: 1,
		Meta:    &v1.DeviceMeta{Platform: "web", Description: "Safari on macOS"},
	}
	ctx := &StepContext{}
	eng.maybeDescribeSelf(ctx)
	if eng.selfDescribeActionID != 0 || eng.selfDescribeAttempted {
		t.Fatal("expected no self-describe when meta already matches")
	}

	// When platform/description is missing, attempt is recorded and internal action is dispatched.
	eng.devices["self-1"] = &DeviceEntry{
		ID:      "self-1",
		MetaRev: 1,
		Meta:    &v1.DeviceMeta{},
	}
	ctx2 := &StepContext{}
	eng.maybeDescribeSelf(ctx2)
	if !eng.selfDescribeAttempted {
		t.Fatal("expected self-describe attempt when meta is empty")
	}
	// Internal action result must not leak a SecurityWorkflowResultEffect to the shell.
	for _, eff := range ctx2.Raw {
		if wr := eff.GetSecurity().GetSecurityWorkflowResult(); wr != nil {
			t.Fatalf("internal self-describe must not leak SecurityWorkflowResultEffect: %+v", wr)
		}
	}
	// Re-calling at the same MetaRev/LeaseEndMs does not loop.
	prevAction := eng.selfDescribeActionID
	eng.selfDescribeActionID = 0
	ctx3 := &StepContext{}
	eng.maybeDescribeSelf(ctx3)
	if eng.selfDescribeActionID != 0 {
		t.Fatalf("expected self-describe not to retry at same rev/lease (prev=%d, new=%d)", prevAction, eng.selfDescribeActionID)
	}

	// Reconnecting (StreamReady) resets selfDescribeAttempted so a prior failure retries on reconnect.
	eng.legID = 7
	eng.running = true
	eng.selfDescribeAttemptedRev = 999
	ctx4 := &StepContext{}
	eng.handleStreamReady(ctx4, &corev1.StreamReadyEvent{LegId: 7, ServerTimeMs: 2_000})
	if !eng.selfDescribeAttempted || eng.selfDescribeAttemptedRev != 1 {
		t.Fatalf("expected self-describe to retry on reconnect after prior failure (attempted=%v, rev=%d)", eng.selfDescribeAttempted, eng.selfDescribeAttemptedRev)
	}
}

func TestPruneUntrustedCachesEmptyTrustedMapPrunesAll(t *testing.T) {
	eng := NewEngine()
	eng.machines["m1"] = &MachineEntry{Machine: lists.Machine{ID: "m1", Online: true}}
	eng.machines["m2"] = &MachineEntry{Machine: lists.Machine{ID: "m2", Online: true}}
	eng.security.Loaded = true
	eng.security.IsMember = true
	eng.security.TrustedMachines = map[string]bool{}

	ctx := &StepContext{}
	eng.pruneUntrustedCaches(ctx)
	var schedDel []string
	for _, eff := range ctx.Raw {
		if sd := eff.GetStorage().GetScheduleDeleteCache(); sd != nil {
			schedDel = append(schedDel, sd.MachineId)
		}
	}
	if len(schedDel) != 2 || schedDel[0] != "m1" || schedDel[1] != "m2" {
		t.Fatalf("expected all machines pruned when TrustedMachines is empty, got %v", schedDel)
	}
}

func TestDeterministicMapOrder_DropMachineLivePollersTrimHistory(t *testing.T) {
	t.Run("dropMachine_emits_session_deletes_sorted", func(t *testing.T) {
		for iter := 0; iter < 20; iter++ {
			eng := NewEngine()
			eng.machines["m1"] = &MachineEntry{Machine: lists.Machine{ID: "m1", Online: true}}
			for _, sid := range []string{"s-d", "s-b", "s-a", "s-c", "s-e"} {
				eng.sessions[sid] = &SessionEntry{Session: lists.Session{ID: sid, MachineID: "m1"}}
			}
			ctx := &StepContext{}
			eng.dropMachine(ctx, "m1")
			var removed []string
			for _, eff := range ctx.Raw {
				if cd := eff.GetStorage().GetCacheDelete(); cd != nil {
					if sid := cd.GetRemoveSessionId(); sid != "" {
						removed = append(removed, sid)
					}
				}
			}
			want := []string{"s-a", "s-b", "s-c", "s-d", "s-e"}
			if len(removed) != len(want) {
				t.Fatalf("iter %d: got %v, want %v", iter, removed, want)
			}
			for i := range want {
				if removed[i] != want[i] {
					t.Fatalf("iter %d: non-deterministic dropMachine order: got %v, want %v", iter, removed, want)
				}
			}
		}
	})

	t.Run("updateLivePollers_cancels_timers_sorted", func(t *testing.T) {
		for iter := 0; iter < 20; iter++ {
			eng := NewEngine()
			idBySid := map[string]uint64{"s-a": 1, "s-b": 2, "s-c": 3, "s-d": 4, "s-e": 5}
			for _, sid := range []string{"s-d", "s-b", "s-a", "s-c", "s-e"} {
				eng.watchedSessions[sid] = true
				eng.timers[timerKey{kind: corev1.TimerKind_TIMER_KIND_LIVE_POLL, key: sid}] = timerEntry{id: idBySid[sid]}
			}
			ctx := &StepContext{}
			eng.updateLivePollers(ctx)
			var canceled []uint64
			for _, eff := range ctx.Raw {
				if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil {
					canceled = append(canceled, ct.TimerId)
				}
			}
			want := []uint64{1, 2, 3, 4, 5}
			if len(canceled) != len(want) {
				t.Fatalf("iter %d: got %v, want %v", iter, canceled, want)
			}
			for i := range want {
				if canceled[i] != want[i] {
					t.Fatalf("iter %d: non-deterministic updateLivePollers cancel order: got %v, want %v", iter, canceled, want)
				}
			}
		}
	})

	t.Run("trimHistory_breaks_equal_timestamp_ties_by_sid", func(t *testing.T) {
		for iter := 0; iter < 20; iter++ {
			eng := NewEngine()
			eng.monoMs = 1_000
			// Add HistoryIdleCount + 3 idle sessions with identical usedAtMs -> lowest 3 lexicographical sids must be evicted.
			sids := make([]string, 0, HistoryIdleCount+3)
			for i := 0; i < HistoryIdleCount+3; i++ {
				sid := "s-" + string(rune('a'+i))
				sids = append(sids, sid)
				eng.sessions[sid] = &SessionEntry{Session: lists.Session{ID: sid, MachineID: "m1"}}
				eng.buffers[sid] = &EventBuffer{usedAtMs: 900, approxBytes: 100}
			}
			ctx := &StepContext{}
			eng.trimHistory(ctx)
			for i := 0; i < 3; i++ {
				if _, ok := eng.buffers[sids[i]]; ok {
					t.Fatalf("iter %d: expected %s evicted deterministically on tie", iter, sids[i])
				}
			}
			for i := 3; i < len(sids); i++ {
				if _, ok := eng.buffers[sids[i]]; !ok {
					t.Fatalf("iter %d: expected %s retained deterministically on tie", iter, sids[i])
				}
			}
		}
	})
}
