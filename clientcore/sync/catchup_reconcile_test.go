package sync

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func setupWatchedSessionAtSeq(t *testing.T, now int64, initSeq uint64) (*Engine, *testrelay.Fixture, uint64) {
	t.Helper()
	e := NewEngine()
	fx, legID, listsOps := startAndConnect(t, e, now)
	m1 := fx.M1

	deliverRefreshRelay(e, now+40, listsOps,
		[]*v1.Machine{fx.MachineWire(m1, true, 0, nil)},
		[]*v1.RemoteSession{fx.SessionWire("s1", m1, initSeq, now, 0, &v1.Session{
			Id:      "s1",
			Status:  v1.SessionStatus_SESSION_STATUS_IDLE,
			LastSeq: initSeq,
		}, nil)},
		nil, nil,
	)

	_, watchRes := e.HandleEvent(&corev1.Event{
		NowMs: now + 50,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true},
		}}},
	})
	var cacheOp uint64
	for _, eff := range watchRes.Effects {
		if cr := eff.GetStorage().GetCacheRead().GetEvents(); cr != nil {
			cacheOp = cr.OpId
		}
	}
	if cacheOp == 0 {
		t.Fatalf("expected CacheReadEvents on initial SessionWatch")
	}
	_, loadedRes := e.HandleEvent(&corev1.Event{
		NowMs: now + 60,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cacheOp, SessionId: "s1"},
		}}},
	})
	fetchOp, _ := testrelay.FindGetEventsOp(loadedRes.Effects, "")
	if fetchOp == 0 {
		t.Fatalf("expected GetEvents after initial cache miss")
	}
	deliverEventsPageRelay(e, now+70, fetchOp, buildWireEvents(fx, "s1", 1, initSeq), false)
	if buf := e.Buffer("s1"); buf == nil || buf.PrefixLen() != initSeq || !buf.IsLoaded() {
		t.Fatalf("setup failed: buf=%+v", buf)
	}
	return e, fx, legID
}

func buildWireEvents(fx *testrelay.Fixture, sid string, from, to uint64) []*v1.StoredEvent {
	out := make([]*v1.StoredEvent, 0, to-from+1)
	for seq := from; seq <= to; seq++ {
		out = append(out, fx.StoredEventWire(sid, seq, nil))
	}
	return out
}

func findTimerEffect(effects []*corev1.Effect, kind corev1.TimerKind, key string) *corev1.ScheduleTimerEffect {
	for _, eff := range effects {
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == kind && st.Key == key {
			return st
		}
	}
	return nil
}

func hasCancelTimerEffect(effects []*corev1.Effect, kind corev1.TimerKind, key string) bool {
	for _, eff := range effects {
		if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Kind == kind && ct.Key == key {
			return true
		}
	}
	return false
}

func failGetEventsOp(e *Engine, nowMs, monoMs int64, opID uint64) StepResult {
	_, res := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs,
		MonoMs: monoMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:               opID,
				TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
				DiagnosticMessage:  "transient network error",
			},
		}}},
	})
	return res
}

func TestCatchUpReconcile_TriggersAndFills(t *testing.T) {
	tests := []struct {
		name    string
		trigger func(t *testing.T, e *Engine, fx *testrelay.Fixture, legID uint64, now int64) (fetchOp uint64, afterSeq uint64)
	}{
		{
			name: "directory_refresh_advances_server_last_seq",
			trigger: func(t *testing.T, e *Engine, fx *testrelay.Fixture, _ uint64, now int64) (uint64, uint64) {
				refreshStart := e.Run(func(ctx *StepContext) {
					e.RefreshDirectory(ctx)
				})
				refreshOps := testrelay.MustFindRefreshOps(t, refreshStart.Effects)
				refreshRes := deliverRefreshRelay(e, now+500, refreshOps,
					[]*v1.Machine{fx.MachineWire(fx.M1, true, 0, nil)},
					[]*v1.RemoteSession{fx.SessionWire("s1", fx.M1, 50, now+500, 0, &v1.Session{
						Id: "s1", Status: v1.SessionStatus_SESSION_STATUS_IDLE, LastSeq: 50,
					}, nil)},
					nil, nil,
				)
				return testrelay.FindGetEventsOp(refreshRes.Effects, "")
			},
		},
		{
			name: "session_updated_with_same_server_seq_and_existing_gap",
			trigger: func(t *testing.T, e *Engine, fx *testrelay.Fixture, legID uint64, now int64) (uint64, uint64) {
				// First advance ServerLastSeq to 50 and fail that fetch so gap exists at ServerLastSeq=50.
				refreshStart := e.Run(func(ctx *StepContext) {
					e.RefreshDirectory(ctx)
				})
				refreshOps := testrelay.MustFindRefreshOps(t, refreshStart.Effects)
				refreshRes := deliverRefreshRelay(e, now+500, refreshOps,
					[]*v1.Machine{fx.MachineWire(fx.M1, true, 0, nil)},
					[]*v1.RemoteSession{fx.SessionWire("s1", fx.M1, 50, now+500, 0, &v1.Session{
						Id: "s1", Status: v1.SessionStatus_SESSION_STATUS_IDLE, LastSeq: 50,
					}, nil)},
					nil, nil,
				)
				firstOp, _ := testrelay.FindGetEventsOp(refreshRes.Effects, "")
				if firstOp == 0 {
					t.Fatalf("expected initial GetEvents on refresh")
				}
				failGetEventsOp(e, now+550, 1_550, firstOp)

				// Follow-up SessionUpdated with same LastSeq=50 and empty pending still reconciles.
				_, updRes := e.HandleEvent(&corev1.Event{
					NowMs: now + 600,
					Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
						Kind: &v1.ServerFrame_SessionUpdated{
							SessionUpdated: &v1.SessionUpdated{
								Session: fx.SessionWire("s1", fx.M1, 50, now+600, 0, &v1.Session{
									Id: "s1", Status: v1.SessionStatus_SESSION_STATUS_IDLE, LastSeq: 50,
								}, nil),
							},
						},
					}),
				})
				return testrelay.FindGetEventsOp(updRes.Effects, "")
			},
		},
		{
			name: "stale_fetch_gen_reconciles_refetch",
			trigger: func(t *testing.T, e *Engine, fx *testrelay.Fixture, _ uint64, now int64) (uint64, uint64) {
				_, watchRes := e.HandleEvent(&corev1.Event{
					NowMs: now + 100,
					Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
						SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true},
					}}},
				})
				staleOp, _ := testrelay.FindGetEventsOp(watchRes.Effects, "")
				if staleOp == 0 {
					t.Fatalf("expected in-flight GetEvents")
				}
				// Overlapping START increments lifecycleGen without STOP.
				_, startRes := e.HandleEvent(&corev1.Event{
					NowMs: now + 200,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
						SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
					}}},
				})
				newLegID := testrelay.FindOpenStreamLeg(startRes.Effects)
				_, readyRes := e.HandleEvent(&corev1.Event{
					NowMs: now + 250,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
						StreamReady: &corev1.StreamReadyEvent{LegId: newLegID, ServerTimeMs: now + 250},
					}}},
				})
				refreshOps := testrelay.MustFindRefreshOps(t, readyRes.Effects)
				// Directory refresh raises ServerLastSeq to 50 while stale fetch is still marked fetching=true.
				deliverRefreshRelay(e, now+280, refreshOps,
					[]*v1.Machine{fx.MachineWire(fx.M1, true, 0, nil)},
					[]*v1.RemoteSession{fx.SessionWire("s1", fx.M1, 50, now+280, 0, &v1.Session{
						Id: "s1", Status: v1.SessionStatus_SESSION_STATUS_IDLE, LastSeq: 50,
					}, nil)},
					nil, nil,
				)
				// Stale GetEvents from lifecycleGen=1 returns -> clears fetching=false and reconciles immediately.
				staleDone := deliverEventsPageRelay(e, now+300, staleOp, nil, false)
				return testrelay.FindGetEventsOp(staleDone.Effects, "")
			},
		},
		{
			name: "stale_stored_events_decrypt_reconciles_refetch",
			trigger: func(t *testing.T, e *Engine, fx *testrelay.Fixture, _ uint64, now int64) (uint64, uint64) {
				_, watchRes := e.HandleEvent(&corev1.Event{
					NowMs: now + 100,
					Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
						SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true},
					}}},
				})
				staleOpID, _ := testrelay.FindGetEventsOp(watchRes.Effects, "")
				if staleOpID == 0 {
					t.Fatalf("expected in-flight GetEvents")
				}
				staleLifeGen := e.lifecycleGen
				staleBuf := e.Buffer("s1")
				// Simulate RPC response having handed off to async storedEventsPage decrypt before overlapping START.
				staleBuf.activeFetchOpID = 0
				staleSecOp := &pendingSecOp{
					kind:       secOpStoredEvents,
					eventsKind: storedEventsPage,
					sid:        "s1",
					lifeGen:    staleLifeGen,
					b:          staleBuf,
				}
				// Overlapping START bumps lifecycleGen while decrypt is still pending.
				_, startRes := e.HandleEvent(&corev1.Event{
					NowMs: now + 200,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
						SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
					}}},
				})
				newLegID := testrelay.FindOpenStreamLeg(startRes.Effects)
				_, readyRes := e.HandleEvent(&corev1.Event{
					NowMs: now + 250,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
						StreamReady: &corev1.StreamReadyEvent{LegId: newLegID, ServerTimeMs: now + 250},
					}}},
				})
				refreshOps := testrelay.MustFindRefreshOps(t, readyRes.Effects)
				deliverRefreshRelay(e, now+280, refreshOps,
					[]*v1.Machine{fx.MachineWire(fx.M1, true, 0, nil)},
					[]*v1.RemoteSession{fx.SessionWire("s1", fx.M1, 50, now+280, 0, &v1.Session{
						Id: "s1", Status: v1.SessionStatus_SESSION_STATUS_IDLE, LastSeq: 50,
					}, nil)},
					nil, nil,
				)
				// Async decrypt from lifecycleGen=1 now completes -> storedEventsPage stale branch reconciles.
				doneRes := e.Run(func(ctx *StepContext) {
					e.finishStoredEvents(ctx, staleSecOp, nil)
				})
				return testrelay.FindGetEventsOp(doneRes.Effects, "")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			now := int64(1_700_000_000_000)
			e, fx, legID := setupWatchedSessionAtSeq(t, now, 40)

			fetchOp, afterSeq := tc.trigger(t, e, fx, legID, now)
			if fetchOp == 0 || afterSeq != 40 {
				t.Fatalf("expected catch-up GetEvents(after=40), got op=%d after=%d", fetchOp, afterSeq)
			}

			deliverEventsPageRelay(e, now+1_000, fetchOp, buildWireEvents(fx, "s1", 41, 50), false)
			snap := e.SessionSnapshot("s1")
			if snap.PrefixLen != 50 || !snap.Loaded || snap.HasGap || !snap.FetchError.IsZero() {
				t.Fatalf("expected caught-up state at seq 50, got prefix=%d loaded=%v hasGap=%v fetchErr=%+v",
					snap.PrefixLen, snap.Loaded, snap.HasGap, snap.FetchError)
			}
		})
	}
}

func TestCatchUpReconcile_EventsRetryBackoffAndCancel(t *testing.T) {
	now := int64(1_700_000_000_000)
	mono := int64(2_000)
	e, fx, _ := setupWatchedSessionAtSeq(t, now, 40)

	// Advance ServerLastSeq to 50 -> triggers catch-up GetEvents(after=40).
	refreshStart := e.Run(func(ctx *StepContext) {
		e.RefreshDirectory(ctx)
	})
	refreshOps := testrelay.MustFindRefreshOps(t, refreshStart.Effects)
	refreshRes := deliverRefreshRelay(e, now+100, refreshOps,
		[]*v1.Machine{fx.MachineWire(fx.M1, true, 0, nil)},
		[]*v1.RemoteSession{fx.SessionWire("s1", fx.M1, 50, now+100, 0, &v1.Session{
			Id: "s1", Status: v1.SessionStatus_SESSION_STATUS_IDLE, LastSeq: 50,
		}, nil)},
		nil, nil,
	)
	op, after := testrelay.FindGetEventsOp(refreshRes.Effects, "")
	if op == 0 || after != 40 {
		t.Fatalf("expected GetEvents(after=40), got op=%d after=%d", op, after)
	}

	// Repeated failures schedule TIMER_KIND_EVENTS_RETRY with exponential backoff 2s->4s->8s->16s->30s->30s.
	wantDelays := []int64{2_000, 4_000, 8_000, 16_000, 30_000, 30_000}
	var lastTimer *corev1.ScheduleTimerEffect
	for i, wantDelay := range wantDelays {
		now += 100
		mono += 100
		failRes := failGetEventsOp(e, now, mono, op)
		snap := e.SessionSnapshot("s1")
		if snap.Loaded || !snap.HasGap || snap.FetchError.Kind != world.ReasonHistoryLoadFailed || snap.FetchErrorIsEarlier {
			t.Fatalf("attempt %d: unexpected snapshot after GetEvents error: loaded=%v hasGap=%v fetchErr=%+v isEarlier=%v",
				i, snap.Loaded, snap.HasGap, snap.FetchError, snap.FetchErrorIsEarlier)
		}
		lastTimer = findTimerEffect(failRes.Effects, corev1.TimerKind_TIMER_KIND_EVENTS_RETRY, "s1")
		if lastTimer == nil || lastTimer.DelayMs != wantDelay {
			t.Fatalf("attempt %d: expected TIMER_KIND_EVENTS_RETRY delay=%d, got %+v", i, wantDelay, lastTimer)
		}
		if i < len(wantDelays)-1 {
			now += lastTimer.DelayMs
			mono += lastTimer.DelayMs
			_, fireRes := e.HandleEvent(&corev1.Event{
				NowMs:  now,
				MonoMs: mono,
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
					TimerFired: &corev1.TimerFiredEvent{
						TimerId: lastTimer.TimerId,
						Kind:    lastTimer.Kind,
						Key:     lastTimer.Key,
					},
				}}},
			})
			op, after = testrelay.FindGetEventsOp(fireRes.Effects, "")
			if op == 0 || after != 40 {
				t.Fatalf("attempt %d: expected retry GetEvents(after=40), got op=%d after=%d", i, op, after)
			}
		}
	}

	// Next timer fire succeeds -> catches up, clears FetchError, resets backoff.
	now += lastTimer.DelayMs
	mono += lastTimer.DelayMs
	_, fireRes := e.HandleEvent(&corev1.Event{
		NowMs:  now,
		MonoMs: mono,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: lastTimer.TimerId,
				Kind:    lastTimer.Kind,
				Key:     lastTimer.Key,
			},
		}}},
	})
	op, _ = testrelay.FindGetEventsOp(fireRes.Effects, "")
	if op == 0 {
		t.Fatalf("expected final retry GetEvents")
	}
	deliverEventsPageRelay(e, now+50, op, buildWireEvents(fx, "s1", 41, 50), false)
	snap := e.SessionSnapshot("s1")
	if snap.PrefixLen != 50 || !snap.Loaded || snap.HasGap || !snap.FetchError.IsZero() {
		t.Fatalf("expected recovered state at seq 50, got prefix=%d loaded=%v hasGap=%v fetchErr=%+v",
			snap.PrefixLen, snap.Loaded, snap.HasGap, snap.FetchError)
	}
	if e.isTimerActive(corev1.TimerKind_TIMER_KIND_EVENTS_RETRY, "s1") || e.Buffer("s1").retryBackoffMs != 0 {
		t.Fatalf("expected retry timer cleared and backoff reset, active=%v backoff=%d",
			e.isTimerActive(corev1.TimerKind_TIMER_KIND_EVENTS_RETRY, "s1"), e.Buffer("s1").retryBackoffMs)
	}

	// Verify cancellation on unwatch, background (and resume on foreground), and stop.
	cancelCases := []struct {
		name   string
		action func(e *Engine, now, mono int64) StepResult
		resume func(e *Engine, now, mono int64) StepResult
	}{
		{
			name: "unwatch",
			action: func(e *Engine, now, mono int64) StepResult {
				_, res := e.HandleEvent(&corev1.Event{
					NowMs: now, MonoMs: mono,
					Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
						SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: false},
					}}},
				})
				return res
			},
		},
		{
			name: "background_then_foreground",
			action: func(e *Engine, now, mono int64) StepResult {
				_, res := e.HandleEvent(&corev1.Event{
					NowMs: now, MonoMs: mono,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
						SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND},
					}}},
				})
				return res
			},
			resume: func(e *Engine, now, mono int64) StepResult {
				_, res := e.HandleEvent(&corev1.Event{
					NowMs: now, MonoMs: mono,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
						SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND},
					}}},
				})
				return res
			},
		},
		{
			name: "stop",
			action: func(e *Engine, now, mono int64) StepResult {
				_, res := e.HandleEvent(&corev1.Event{
					NowMs: now, MonoMs: mono,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
						SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
					}}},
				})
				return res
			},
		},
	}

	for _, cc := range cancelCases {
		t.Run(cc.name, func(t *testing.T) {
			cNow := int64(1_700_000_000_000)
			cMono := int64(2_000)
			ce, cfx, cLeg := setupWatchedSessionAtSeq(t, cNow, 40)
			_, updRes := ce.HandleEvent(&corev1.Event{
				NowMs: cNow + 100, MonoMs: cMono + 100,
				Domain: testrelay.RawFrame(cLeg, &v1.ServerFrame{
					Kind: &v1.ServerFrame_SessionUpdated{
						SessionUpdated: &v1.SessionUpdated{
							Session: cfx.SessionWire("s1", cfx.M1, 50, cNow+100, 0, &v1.Session{
								Id: "s1", Status: v1.SessionStatus_SESSION_STATUS_IDLE, LastSeq: 50,
							}, nil),
						},
					},
				}),
			})
			cOp, _ := testrelay.FindGetEventsOp(updRes.Effects, "")
			if cOp == 0 {
				t.Fatalf("expected GetEvents on SessionUpdated")
			}
			failRes := failGetEventsOp(ce, cNow+200, cMono+200, cOp)
			if findTimerEffect(failRes.Effects, corev1.TimerKind_TIMER_KIND_EVENTS_RETRY, "s1") == nil {
				t.Fatalf("expected TIMER_KIND_EVENTS_RETRY scheduled")
			}
			cancelRes := cc.action(ce, cNow+300, cMono+300)
			if !hasCancelTimerEffect(cancelRes.Effects, corev1.TimerKind_TIMER_KIND_EVENTS_RETRY, "s1") {
				t.Fatalf("expected CancelTimerEffect for TIMER_KIND_EVENTS_RETRY on %s", cc.name)
			}
			if ce.isTimerActive(corev1.TimerKind_TIMER_KIND_EVENTS_RETRY, "s1") {
				t.Fatalf("expected TIMER_KIND_EVENTS_RETRY inactive after %s", cc.name)
			}
			if cc.resume != nil {
				resumeRes := cc.resume(ce, cNow+400, cMono+400)
				if rOp, rAfter := testrelay.FindGetEventsOp(resumeRes.Effects, ""); rOp == 0 || rAfter != 40 {
					t.Fatalf("expected catch-up GetEvents(after=40) on foreground resume, got op=%d after=%d", rOp, rAfter)
				}
			}
		})
	}
}

func TestCatchUpReconcile_LiveSnapshotSilentProbe(t *testing.T) {
	now := int64(1_700_000_000_000)
	e, fx, _ := setupWatchedSessionAtSeq(t, now, 40)

	applyLive := func(step int64, liveSeq uint64) StepResult {
		return e.Run(func(ctx *StepContext) {
			e.advanceClocks(now+step*LivePollIntervalMs, now+step*LivePollIntervalMs, nil)
			e.ApplyLiveSnapshot(ctx, "s1", &v1.LiveSnapshot{
				Session: &v1.Session{
					Id:      "s1",
					Status:  v1.SessionStatus_SESSION_STATUS_IDLE,
					LastSeq: liveSeq,
				},
			})
		})
	}

	// Poll #1 (LastSeq=50): ahead for 1 poll only -> no probe yet, ServerLastSeq untouched.
	r1 := applyLive(1, 50)
	if op, _ := testrelay.FindGetEventsOp(r1.Effects, ""); op != 0 {
		t.Fatalf("expected no probe on first ahead poll, got op=%d", op)
	}
	if e.sessions["s1"].ServerLastSeq != 40 {
		t.Fatalf("ApplyLiveSnapshot must not advance ServerLastSeq, got %d", e.sessions["s1"].ServerLastSeq)
	}

	// Poll #2 (LastSeq=50): second consecutive ahead poll -> emits silent probe GetEvents(after=40).
	r2 := applyLive(2, 50)
	probeOp1, after1 := testrelay.FindGetEventsOp(r2.Effects, "")
	if probeOp1 == 0 || after1 != 40 {
		t.Fatalf("expected silent probe GetEvents(after=40) on 2nd ahead poll, got op=%d after=%d", probeOp1, after1)
	}
	if e.sessions["s1"].ServerLastSeq != 40 {
		t.Fatalf("silent probe must not advance ServerLastSeq before events arrive, got %d", e.sessions["s1"].ServerLastSeq)
	}

	// Relay has not persisted 41..50 yet -> empty response leaves no gap and no error.
	deliverEventsPageRelay(e, now+2*LivePollIntervalMs+50, probeOp1, nil, false)
	snap := e.SessionSnapshot("s1")
	if snap.PrefixLen != 40 || !snap.Loaded || snap.HasGap || !snap.FetchError.IsZero() || e.sessions["s1"].ServerLastSeq != 40 {
		t.Fatalf("empty silent probe must stay clean, got prefix=%d loaded=%v hasGap=%v fetchErr=%+v serverSeq=%d",
			snap.PrefixLen, snap.Loaded, snap.HasGap, snap.FetchError, e.sessions["s1"].ServerLastSeq)
	}

	// Poll #3 (same LastSeq=50, same endSeq=40): must NOT re-probe.
	r3 := applyLive(3, 50)
	if op, _ := testrelay.FindGetEventsOp(r3.Effects, ""); op != 0 {
		t.Fatalf("expected no duplicate probe for same (liveSeq=50, endSeq=40), got op=%d", op)
	}

	// Poll #4 (LastSeq=52): the lead moved (a turn still streaming) -> wait.
	if op, _ := testrelay.FindGetEventsOp(applyLive(4, 52).Effects, ""); op != 0 {
		t.Fatalf("expected no probe while the daemon's lead is still moving, got op=%d", op)
	}
	// Poll #5 (still 52): the new lead held for a poll -> probes once more.
	r5 := applyLive(5, 52)
	probeOp2, after2 := testrelay.FindGetEventsOp(r5.Effects, "")
	if probeOp2 == 0 || after2 != 40 {
		t.Fatalf("expected silent probe once liveSeq=52 held, got op=%d after=%d", probeOp2, after2)
	}

	// Transient failure on silent probe must NOT set FetchError or schedule retry when no server gap exists.
	failRes := failGetEventsOp(e, now+5*LivePollIntervalMs+50, now+5*LivePollIntervalMs+50, probeOp2)
	snap = e.SessionSnapshot("s1")
	if !snap.FetchError.IsZero() || !snap.Loaded || findTimerEffect(failRes.Effects, corev1.TimerKind_TIMER_KIND_EVENTS_RETRY, "s1") != nil {
		t.Fatalf("failed silent probe must stay silent, got loaded=%v fetchErr=%+v", snap.Loaded, snap.FetchError)
	}

	// Polls #6-#7 (LastSeq=53): probes after the lead holds; relay now returns 41..53 -> ingests and advances ServerLastSeq.
	applyLive(6, 53)
	r7 := applyLive(7, 53)
	probeOp3, after3 := testrelay.FindGetEventsOp(r7.Effects, "")
	if probeOp3 == 0 || after3 != 40 {
		t.Fatalf("expected silent probe for liveSeq=53, got op=%d after=%d", probeOp3, after3)
	}
	deliverEventsPageRelay(e, now+7*LivePollIntervalMs+50, probeOp3, buildWireEvents(fx, "s1", 41, 53), false)
	snap = e.SessionSnapshot("s1")
	if snap.PrefixLen != 53 || e.sessions["s1"].ServerLastSeq != 53 || !snap.Loaded || snap.HasGap || !snap.FetchError.IsZero() {
		t.Fatalf("expected silent probe to fill 41..53 cleanly, got prefix=%d serverSeq=%d loaded=%v hasGap=%v fetchErr=%+v",
			snap.PrefixLen, e.sessions["s1"].ServerLastSeq, snap.Loaded, snap.HasGap, snap.FetchError)
	}
}
