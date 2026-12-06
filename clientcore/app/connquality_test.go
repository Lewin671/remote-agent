package app

import (
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/connquality"
	"github.com/Lewin671/remote-agent/clientcore/domain/outcome"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

func cqFindStoreEffs(b *corev1.EffectBatch) (out []*corev1.ConnectionQualityStoreEffect) {
	for _, e := range b.GetEffects() {
		if cq := e.GetStorage().GetConnectionQualityStore(); cq != nil {
			out = append(out, cq)
		}
	}
	return out
}

func cqFindFlushTimer(b *corev1.EffectBatch) *corev1.ScheduleTimerEffect {
	for _, e := range b.GetEffects() {
		if st := e.GetLifecycle().GetScheduleTimer(); st != nil && st.Key == connQualityFlushTimerKey {
			return st
		}
	}
	return nil
}

func cqOpenLeg(b *corev1.EffectBatch) uint64 {
	for _, e := range b.GetEffects() {
		if os := e.GetTransport().GetOpenStream(); os != nil {
			return os.LegId
		}
	}
	return 0
}

func cqDriveLeg(t *testing.T, c *Core, b *corev1.EffectBatch, now, mono int64) (uint64, int64, int64) {
	t.Helper()
	for range 4 {
		if id := cqOpenLeg(b); id != 0 {
			return id, now, mono
		}
		var next *corev1.ScheduleTimerEffect
		for _, e := range b.GetEffects() {
			if st := e.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_RECONNECT {
				next = st
				break
			}
		}
		if next == nil {
			break
		}
		now, mono = now+next.DelayMs+1, mono+next.DelayMs+1
		b = c.Dispatch(&corev1.Event{NowMs: now, MonoMs: mono, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{
			Event: &corev1.LifecycleEvent_TimerFired{TimerFired: &corev1.TimerFiredEvent{TimerId: next.TimerId, Kind: next.Kind, Key: next.Key}},
		}}})
	}
	t.Fatalf("failed to open next leg; effects=%+v", b.GetEffects())
	return 0, now, mono
}

func cqLC(now, mono int64, k corev1.SyncLifecycleKind) *corev1.Event {
	return &corev1.Event{NowMs: now, MonoMs: mono, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{
		Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: k}},
	}}}
}

func cqStartCore(t *testing.T, now, mono int64) (*Core, uint64, *corev1.EffectBatch) {
	t.Helper()
	c := New()
	t.Cleanup(c.Close)
	bootstrapCoreToReady(t, c, "https://relay.example.com", "zh-CN", now-100)
	c.Dispatch(&corev1.Event{NowMs: now, MonoMs: mono, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{
		Event: &corev1.LifecycleEvent_NetworkChanged{NetworkChanged: &corev1.NetworkChangedEvent{Available: true, Signature: "wifi:1"}},
	}}})
	c.m.sync.SecurityEngine().SetAuthToken("tok-1", now+7*connquality.MsPerDay)
	bStart := c.Dispatch(cqLC(now, mono, corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START))
	leg := cqOpenLeg(bStart)
	c.Dispatch(&corev1.Event{NowMs: now + 50, MonoMs: mono + 50, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{
		Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: leg, ServerTimeMs: now + 50}},
	}}})
	return c, leg, bStart
}

func TestConnQualityLoadMergeFlushAndReset(t *testing.T) {
	now, mono := int64(20010)*connquality.MsPerDay, int64(20010)*connquality.MsPerDay
	c, leg, bStart := cqStartCore(t, now, mono)
	if effs := cqFindStoreEffs(bStart); len(effs) != 1 || effs[0].Op != connQualityOpLoad {
		t.Fatalf("START want LOAD effect, got %+v", effs)
	}

	// Pre-load event (drop + recovery) buffers in memory, then merges on LOADED.
	bClose := c.Dispatch(&corev1.Event{NowMs: now + 200, MonoMs: mono + 200, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{
		Event: &corev1.TransportEvent_StreamClosed{StreamClosed: &corev1.StreamClosedEvent{LegId: leg, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_TIMEOUT}},
	}}})
	leg2, now, mono := cqDriveLeg(t, c, bClose, now+200, mono+200)
	c.Dispatch(&corev1.Event{NowMs: now + 800, MonoMs: mono + 800, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{
		Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: leg2, ServerTimeMs: now + 800}},
	}}})

	seed := &connquality.Store{V: connquality.SchemaVersion}
	seed.Record(now, connquality.Event{C: [3]connquality.Counter{connquality.CntRelayDrop}})
	raw, _ := seed.Encode()
	bLoaded := c.Dispatch(&corev1.Event{NowMs: now + 900, MonoMs: mono + 900, Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{
		Event: &corev1.SettingsEvent_ConnectionQualityLoaded{ConnectionQualityLoaded: &corev1.ConnectionQualityLoadedEvent{Payload: raw}},
	}}})
	ft := cqFindFlushTimer(bLoaded)
	if ft == nil || ft.DelayMs != connQualityFlushDelayMs {
		t.Fatalf("expected 30s flush timer after merge, got %+v", ft)
	}

	// Fire flush timer -> SAVE with merged drop count = 2.
	bFlush := c.Dispatch(&corev1.Event{NowMs: now + 31_000, MonoMs: mono + 31_000, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{
		Event: &corev1.LifecycleEvent_TimerFired{TimerFired: &corev1.TimerFiredEvent{TimerId: ft.TimerId, Kind: ft.Kind, Key: ft.Key}},
	}}})
	effs := cqFindStoreEffs(bFlush)
	if len(effs) != 1 || effs[0].Op != connQualityOpSave {
		t.Fatalf("timer flush want SAVE, got %+v", effs)
	}
	saved, ok := connquality.Decode(effs[0].Payload, now)
	if !ok || saved.Days[0].C[connquality.CntRelayDrop-1] != 2 {
		t.Fatalf("merged drops want 2, got %+v", saved)
	}

	// Corrupt LOADED on empty store triggers DELETE.
	c2, _, _ := cqStartCore(t, now, mono)
	bBad := c2.Dispatch(&corev1.Event{NowMs: now + 100, MonoMs: mono + 100, Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{
		Event: &corev1.SettingsEvent_ConnectionQualityLoaded{ConnectionQualityLoaded: &corev1.ConnectionQualityLoadedEvent{Payload: []byte("{corrupt")}},
	}}})
	if badEffs := cqFindStoreEffs(bBad); len(badEffs) != 1 || badEffs[0].Op != connQualityOpDelete {
		t.Fatalf("corrupt payload want DELETE, got %+v", badEffs)
	}

	// Reset clears store and emits DELETE.
	bReset := c.Dispatch(&corev1.Event{NowMs: now + 32_000, MonoMs: mono + 32_000, Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{
		Event: &corev1.SettingsEvent_ConnectionQualityReset{ConnectionQualityReset: &corev1.ConnectionQualityResetAction{}},
	}}})
	if rEffs := cqFindStoreEffs(bReset); len(rEffs) != 1 || rEffs[0].Op != connQualityOpDelete || len(c.m.connQuality.store.Days) != 0 {
		t.Fatalf("reset failed: effs=%+v days=%d", rEffs, len(c.m.connQuality.store.Days))
	}
}

func TestConnQualityExclusionsApprovalAndPrivacy(t *testing.T) {
	now, mono := int64(20010)*connquality.MsPerDay, int64(20010)*connquality.MsPerDay
	c, leg, _ := cqStartCore(t, now, mono)
	c.Dispatch(&corev1.Event{NowMs: now + 60, MonoMs: mono + 60, Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{
		Event: &corev1.SettingsEvent_ConnectionQualityLoaded{ConnectionQualityLoaded: &corev1.ConnectionQualityLoadedEvent{}},
	}}})

	// Background -> close -> Foreground+START (Web flow): drop excluded, fg resume counted.
	c.Dispatch(cqLC(now+100, mono+100, corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND))
	c.Dispatch(&corev1.Event{NowMs: now + 150, MonoMs: mono + 150, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{
		Event: &corev1.TransportEvent_StreamClosed{StreamClosed: &corev1.StreamClosedEvent{LegId: leg, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_DISCONNECTED}},
	}}})
	c.Dispatch(cqLC(now+200, mono+200, corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP))
	c.Dispatch(cqLC(now+500, mono+500, corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND))
	bRe := c.Dispatch(cqLC(now+550, mono+550, corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START))
	leg2, now, mono := cqDriveLeg(t, c, bRe, now+550, mono+550)
	c.Dispatch(&corev1.Event{NowMs: now + 400, MonoMs: mono + 400, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{
		Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: leg2, ServerTimeMs: now + 400}},
	}}})

	// Offline close excluded; network regain recovery recorded.
	c.Dispatch(&corev1.Event{NowMs: now + 1100, MonoMs: mono + 1100, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{
		Event: &corev1.LifecycleEvent_NetworkChanged{NetworkChanged: &corev1.NetworkChangedEvent{Available: false, Signature: "none"}},
	}}})
	c.Dispatch(&corev1.Event{NowMs: now + 1150, MonoMs: mono + 1150, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{
		Event: &corev1.TransportEvent_StreamClosed{StreamClosed: &corev1.StreamClosedEvent{LegId: leg2, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_TRANSPORT_ERROR}},
	}}})
	bNet := c.Dispatch(&corev1.Event{NowMs: now + 1500, MonoMs: mono + 1500, Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{
		Event: &corev1.LifecycleEvent_NetworkChanged{NetworkChanged: &corev1.NetworkChangedEvent{Available: true, Signature: "cell:5g"}},
	}}})
	leg3, now, mono := cqDriveLeg(t, c, bNet, now+1500, mono+1500)
	c.Dispatch(&corev1.Event{NowMs: now + 400, MonoMs: mono + 400, Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{
		Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: leg3, ServerTimeMs: now + 400}},
	}}})

	// Record approval outcomes + privacy-sensitive pair (5th event triggers threshold flush), then 1 more + BACKGROUND flush.
	var effs []*corev1.Effect
	c.recordApprovalQuality(sync.SettledCommand{Category: outcome.Executed, RouteWasDirect: true}, mono+100, &effs)
	c.recordApprovalQuality(sync.SettledCommand{Category: outcome.Unknown}, mono+100, &effs)
	c.applySyncQualityRecords([]connquality.Event{{Pair: "203.0.113.42->mach-secret-99"}}, &effs)
	if len(cqFindStoreEffs(&corev1.EffectBatch{Effects: effs})) != 1 {
		t.Fatalf("5th event want threshold SAVE, got %+v", effs)
	}
	c.applySyncQualityRecords([]connquality.Event{{C: [3]connquality.Counter{connquality.CntApprFail}}}, &effs)
	bBg := c.Dispatch(cqLC(now+500, mono+500, corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND))
	saveEffs := cqFindStoreEffs(bBg)
	if len(saveEffs) != 1 || saveEffs[0].Op != connQualityOpSave {
		t.Fatalf("BACKGROUND flush want SAVE, got %+v", saveEffs)
	}
	tot, _ := c.m.connQuality.store.Aggregate()
	if tot.C[connquality.CntRelayDrop-1] != 0 || tot.M[connquality.LatFgResume-1] == 0 ||
		tot.M[connquality.LatNetRecovery-1] == 0 || tot.C[connquality.CntApprDirect-1] != 1 || tot.C[connquality.CntApprUnknown-1] != 1 {
		t.Fatalf("unexpected agg: drops=%d fgMax=%d netMax=%d apprD=%d apprU=%d",
			tot.C[connquality.CntRelayDrop-1], tot.M[connquality.LatFgResume-1], tot.M[connquality.LatNetRecovery-1],
			tot.C[connquality.CntApprDirect-1], tot.C[connquality.CntApprUnknown-1])
	}
	payload := string(saveEffs[0].Payload)
	for _, secret := range []string{"203.0.113.42", "mach-secret-99", "relay.example.com", "tok-1"} {
		if strings.Contains(payload, secret) {
			t.Fatalf("privacy leak %q in saved payload: %s", secret, payload)
		}
	}
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
	if err != nil {
		t.Fatalf("View settings error: %v", err)
	}
	groups := vm.GetSettings().GetConnCheck().GetQualityGroups()
	if len(groups) != 1 || len(groups[0].Rows) < 3 {
		t.Fatalf("expected rendered quality groups in SettingsView, got %+v", groups)
	}
}
