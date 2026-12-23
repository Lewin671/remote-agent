package app

import (
	"bytes"
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/pqverify"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

type connectedCoreFixture struct {
	core        *Core
	relay       *testrelay.Fixture
	legID       uint64
	streamBatch *corev1.EffectBatch
	listsBatch  *corev1.EffectBatch
}

func deliverAppRefresh(
	c *Core,
	nowMs int64,
	ops testrelay.RefreshOps,
	machines []*v1.Machine,
	sessions []*v1.RemoteSession,
	devices []*v1.Device,
	next *v1.SessionCursor,
) *corev1.EffectBatch {
	c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          ops.Machines,
			ResponseBytes: testrelay.MarshalListMachinesResp(machines),
		}}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          ops.Sessions,
			ResponseBytes: testrelay.MarshalListSessionsResp(sessions, next),
		}}}},
	})
	return c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          ops.Devices,
			ResponseBytes: testrelay.MarshalListDevicesResp(devices),
		}}}},
	})
}

func bootConnectedCore(
	t *testing.T,
	baseMs int64,
	build func(*testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor),
) connectedCoreFixture {
	t.Helper()
	c := New()
	t.Cleanup(c.Close)
	fx := testrelay.New(t, baseMs)
	fx.Bootstrap(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, baseMs)
	c.m.sync.SecurityEngine().SetAuthToken("tok-p24", baseMs+7*86_400_000)

	b := c.Dispatch(&corev1.Event{
		NowMs:  baseMs,
		MonoMs: baseMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	legID := testrelay.FindOpenStreamLeg(b.Effects)
	streamBatch := c.Dispatch(&corev1.Event{
		NowMs:  baseMs + 20,
		MonoMs: baseMs + 20,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: baseMs + 20}}}},
	})
	ops := testrelay.FindRefreshOps(streamBatch.Effects)
	var listsBatch *corev1.EffectBatch
	if build != nil {
		machines, sessions, next := build(fx)
		if machines != nil || sessions != nil || next != nil {
			listsBatch = deliverAppRefresh(c, baseMs+30, ops, machines, sessions, nil, next)
		}
	}
	return connectedCoreFixture{
		core:        c,
		relay:       fx,
		legID:       legID,
		streamBatch: streamBatch,
		listsBatch:  listsBatch,
	}
}

func countRenderTargets(b *corev1.EffectBatch, target corev1.ScreenTarget) int {
	n := 0
	if b == nil {
		return 0
	}
	for _, eff := range b.Effects {
		if r := eff.GetLifecycle().GetRender(); r != nil {
			for _, st := range r.Screens {
				if st == target {
					n++
				}
			}
		}
	}
	return n
}

func TestSyncPushAndUsageHydration(t *testing.T) {
	fx := bootConnectedCore(t, 1_000, nil)
	c := fx.core
	r := fx.relay

	// Connecting emits SyncPushSubscriptionEffect once.
	sawPush := false
	for _, eff := range fx.streamBatch.Effects {
		if eff.GetStorage().GetSyncPushSubscription() != nil {
			sawPush = true
		}
	}
	ops := testrelay.MustFindRefreshOps(t, fx.streamBatch.Effects)
	if !sawPush {
		t.Fatal("expected SyncPushSubscriptionEffect on StreamReady")
	}

	// Deliver initial machine and session list via refresh.
	deliverAppRefresh(c, 1_040, ops,
		[]*v1.Machine{
			r.MachineWire(r.M1, true, 0, &v1.MachineMeta{
				Hostname: "Mac",
				Projects: []*v1.ProjectSummary{
					{Path: "/repo/new", Ended: 2},
				},
			}),
		},
		[]*v1.RemoteSession{
			r.SessionWire("s1", r.M1, 5, 0, 0, &v1.Session{Id: "s1", Cwd: "/repo"}, nil),
		},
		nil,
		nil,
	)

	// SessionOpen hydrates usage cache for m1 once.
	b := c.Dispatch(&corev1.Event{
		NowMs:  1_050,
		MonoMs: 1_050,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionOpen{SessionOpen: &corev1.SessionOpenAction{SessionId: "s1"}}}},
	})
	hydrateCount := 0
	for _, eff := range b.Effects {
		if u := eff.GetStorage().GetUsageCacheRequest(); u != nil && !u.DeleteCache && u.MachineId == r.M1 {
			hydrateCount++
		}
	}
	if hydrateCount != 1 {
		t.Fatalf("expected 1 UsageCacheRequestEffect(read) for %s, got %d", r.M1, hydrateCount)
	}

	// Opening again does not duplicate read request.
	b = c.Dispatch(&corev1.Event{
		NowMs:  1_060,
		MonoMs: 1_060,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionOpen{SessionOpen: &corev1.SessionOpenAction{SessionId: "s1"}}}},
	})
	for _, eff := range b.Effects {
		if u := eff.GetStorage().GetUsageCacheRequest(); u != nil && !u.DeleteCache {
			t.Fatalf("unexpected duplicate UsageCacheRequestEffect: %+v", u)
		}
	}

	// ConnectionViewModel reports connected and no banner.
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Connection{Connection: &corev1.ConnectionScreenRequest{}}})
	if err != nil {
		t.Fatalf("View(Connection): %v", err)
	}
	connVM := vm.GetConnection()
	if connVM == nil || !connVM.Connected || connVM.Banner != nil {
		t.Fatalf("unexpected ConnectionViewModel: %+v", connVM)
	}
}

func TestNewSessionAutoPaginatesWhenUnsettled(t *testing.T) {
	fx := bootConnectedCore(t, 2_000, func(r *testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor) {
		return []*v1.Machine{
			r.MachineWire(r.M1, true, 0, &v1.MachineMeta{
				Hostname: "Mac",
				Projects: []*v1.ProjectSummary{
					{Path: "/repo/a", Ended: 2},
					{Path: "/repo/b", Ended: 2},
				},
			}),
		}, nil, &v1.SessionCursor{EndedMs: 100, SessionId: "s-prev"}
	})
	c := fx.core
	r := fx.relay

	// Open A -> requests page 1.
	b := c.Dispatch(&corev1.Event{
		NowMs:  2_040,
		MonoMs: 2_040,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: "/repo/a"}}}},
	})
	var pageOp1 uint64
	if rpc := testrelay.FindRelayRpc(b.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS); rpc != nil {
		pageOp1 = rpc.OpId
	}
	if pageOp1 == 0 {
		t.Fatal("expected NewSessionOpen(/repo/a) to request next sessions page when unsettled")
	}

	// Navigate A -> B where A's onDispose fires AFTER B's open: closing A must NOT cancel B's paging.
	c.Dispatch(&corev1.Event{
		NowMs:  2_042,
		MonoMs: 2_042,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: "/repo/b"}}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs:  2_044,
		MonoMs: 2_044,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionClose{NewSessionClose: &corev1.NewSessionCloseAction{ProjectKey: "/repo/a"}}}},
	})

	// Receiving page 1 (still unsettled for B, HasMoreSessions=true) continuously requests page 2.
	b = c.Dispatch(&corev1.Event{
		NowMs:  2_050,
		MonoMs: 2_050,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: pageOp1,
				ResponseBytes: testrelay.MarshalListSessionsResp(
					[]*v1.RemoteSession{r.SessionWire("s-other", r.M1, 0, 0, 0, &v1.Session{Id: "s-other", Cwd: "/repo/other"}, nil)},
					&v1.SessionCursor{EndedMs: 50, SessionId: "s-other"},
				),
			},
		}}},
	})
	var pageOp2 uint64
	if rpc := testrelay.FindRelayRpc(b.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS); rpc != nil {
		pageOp2 = rpc.OpId
	}
	if pageOp2 == 0 {
		t.Fatal("expected continuous paging for /repo/b after stale close of /repo/a")
	}

	// Closing /repo/b stops further auto-paging on subsequent page arrivals.
	c.Dispatch(&corev1.Event{
		NowMs:  2_060,
		MonoMs: 2_060,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionClose{NewSessionClose: &corev1.NewSessionCloseAction{ProjectKey: "/repo/b"}}}},
	})
	b = c.Dispatch(&corev1.Event{
		NowMs:  2_070,
		MonoMs: 2_070,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: pageOp2,
				ResponseBytes: testrelay.MarshalListSessionsResp(
					[]*v1.RemoteSession{r.SessionWire("s-other-2", r.M1, 0, 0, 0, &v1.Session{Id: "s-other-2", Cwd: "/repo/other"}, nil)},
					&v1.SessionCursor{EndedMs: 20, SessionId: "s-other-2"},
				),
			},
		}}},
	})
	if rpc := testrelay.FindRelayRpc(b.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS); rpc != nil {
		t.Fatalf("expected no LIST_REMOTE_SESSIONS after matching NewSessionClose(/repo/b), got op %d", rpc.OpId)
	}
}

func TestResolveNotificationTapRoutesAndTimeout(t *testing.T) {
	fx := bootConnectedCore(t, 3_000, func(r *testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor) {
		return []*v1.Machine{
				r.MachineWire(r.M1, true, 0, &v1.MachineMeta{
					Hostname:        "Mac",
					ProtocolVersion: sync.PeerVersion,
					Capabilities:    &v1.MachineCapabilities{ScheduledTasks: true},
				}),
			},
			[]*v1.RemoteSession{
				r.SessionWire("s-task", r.M1, 0, 0, 0, &v1.Session{Id: "s-task", TaskOwned: true, ScheduledTaskId: "task-1"}, nil),
				r.SessionWire("s-chat", r.M1, 0, 0, 0, &v1.Session{Id: "s-chat", TaskOwned: false}, nil),
			}, nil
	})
	c := fx.core
	r := fx.relay

	// 1. Non-task-owned session resolved BEFORE schedActive=true -> navigates to SESSION
	//    AND still triggers schedule.list refresh for m1.
	b := c.Dispatch(&corev1.Event{
		NowMs:  3_040,
		MonoMs: 3_040,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ResolveNotificationTap{
			ResolveNotificationTap: &corev1.ResolveNotificationTapAction{SessionId: "s-chat", ScheduleSeq: 42},
		}}},
	})
	pumped := r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, 3_042, b.Effects)
	var nav *corev1.ScheduleNavigateEffect
	sawRefreshCmd := false
	for _, eff := range pumped {
		if sn := eff.GetStorage().GetScheduleNavigate(); sn != nil {
			nav = sn
		}
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			var fwd v1.ForwardRequest
			if proto.Unmarshal(rpc.RequestBytes, &fwd) == nil && fwd.MachineId == r.M1 {
				var cmd v1.Command
				if proto.Unmarshal(r.OpenEnvelope(fwd.Command), &cmd) == nil && cmd.GetSchedule().GetOperation() == "list" {
					sawRefreshCmd = true
				}
			}
		}
	}
	if nav == nil || nav.Route != corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_SESSION || nav.SessionId != "s-chat" || nav.FirstSeq != 42 {
		t.Fatalf("expected SESSION(s-chat, 42), got %+v", nav)
	}
	if !sawRefreshCmd {
		t.Fatal("expected timely schedule.list refresh on notification tap even when schedActive=false")
	}

	// 2. Task-owned session -> ScheduleNavigate(DETAIL).
	b = c.Dispatch(&corev1.Event{
		NowMs:  3_050,
		MonoMs: 3_050,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ResolveNotificationTap{
			ResolveNotificationTap: &corev1.ResolveNotificationTapAction{SessionId: "s-task"},
		}}},
	})
	nav = nil
	for _, eff := range b.Effects {
		if sn := eff.GetStorage().GetScheduleNavigate(); sn != nil {
			nav = sn
		}
	}
	if nav == nil || nav.Route != corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_DETAIL || nav.MachineId != r.M1 || nav.TaskId != "task-1" {
		t.Fatalf("expected DETAIL(%s, task-1), got %+v", r.M1, nav)
	}

	// 3. Cold miss -> immediately followed by ScheduleListOpen(true) (Android cold-start LaunchedEffect(route))
	//    -> LIST_REMOTE_SESSIONS(session_id) arrives -> MUST still resolve and navigate to DETAIL!
	b = c.Dispatch(&corev1.Event{
		NowMs:  3_055,
		MonoMs: 3_055,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ResolveNotificationTap{
			ResolveNotificationTap: &corev1.ResolveNotificationTapAction{SessionId: "s-lookup"},
		}}},
	})
	var lookupOp uint64
	if rpc := testrelay.FindRelayRpc(b.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS); rpc != nil {
		var req v1.ListRemoteSessionsRequest
		if proto.Unmarshal(rpc.RequestBytes, &req) == nil && len(req.SessionIds) == 1 && req.SessionIds[0] == "s-lookup" {
			lookupOp = rpc.OpId
		}
	}
	if lookupOp == 0 {
		t.Fatal("expected LIST_REMOTE_SESSIONS(s-lookup) RPC for s-lookup")
	}
	openTrue := true
	c.Dispatch(&corev1.Event{
		NowMs:  3_056,
		MonoMs: 3_056,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleListOpen{ScheduleListOpen: &corev1.ScheduleBoolAction{Value: &openTrue}}}},
	})
	b = c.Dispatch(&corev1.Event{
		NowMs:  3_058,
		MonoMs: 3_058,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: lookupOp,
				ResponseBytes: testrelay.MarshalListSessionsResp(
					[]*v1.RemoteSession{r.SessionWire("s-lookup", r.M1, 0, 0, 0, &v1.Session{Id: "s-lookup", TaskOwned: true, ScheduledTaskId: "task-9"}, nil)},
					nil,
				),
			},
		}}},
	})
	nav = nil
	for _, eff := range b.Effects {
		if sn := eff.GetStorage().GetScheduleNavigate(); sn != nil {
			nav = sn
		}
	}
	if nav == nil || nav.Route != corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_DETAIL || nav.MachineId != r.M1 || nav.TaskId != "task-9" {
		t.Fatalf("expected lookup resolution to DETAIL(%s, task-9) despite ScheduleListOpen, got %+v", r.M1, nav)
	}

	// 4. Cold miss -> followed by ScheduleListOpen(true) & SessionWatch(other) -> timeout STILL falls back to LIST.
	b = c.Dispatch(&corev1.Event{
		NowMs:  7_000,
		MonoMs: 7_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ResolveNotificationTap{
			ResolveNotificationTap: &corev1.ResolveNotificationTapAction{SessionId: "s-missing"},
		}}},
	})
	var timerID uint64
	sawLookup := false
	for _, eff := range b.Effects {
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT && st.Key == notifTapTimerKey {
			timerID = st.TimerId
		}
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS {
			var req v1.ListRemoteSessionsRequest
			if proto.Unmarshal(rpc.RequestBytes, &req) == nil && len(req.SessionIds) == 1 && req.SessionIds[0] == "s-missing" {
				sawLookup = true
			}
		}
	}
	if !sawLookup || timerID == 0 {
		t.Fatalf("expected lookup=%v and timerID=%d", sawLookup, timerID)
	}
	c.Dispatch(&corev1.Event{
		NowMs:  7_005,
		MonoMs: 7_005,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleListOpen{ScheduleListOpen: &corev1.ScheduleBoolAction{Value: &openTrue}}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs:  7_006,
		MonoMs: 7_006,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-chat", Watched: true}}}},
	})
	b = c.Dispatch(&corev1.Event{
		NowMs:  10_000,
		MonoMs: 10_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: timerID, Kind: corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, Key: notifTapTimerKey},
		}}},
	})
	nav = nil
	for _, eff := range b.Effects {
		if sn := eff.GetStorage().GetScheduleNavigate(); sn != nil {
			nav = sn
		}
	}
	if nav == nil || nav.Route != corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_LIST {
		t.Fatalf("expected fallback LIST on timeout despite ScheduleListOpen/SessionWatch, got %+v", nav)
	}

	// 5. Cold miss -> STOP cancels pending tap so timeout does NOT navigate.
	b = c.Dispatch(&corev1.Event{
		NowMs:  11_000,
		MonoMs: 11_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ResolveNotificationTap{
			ResolveNotificationTap: &corev1.ResolveNotificationTapAction{SessionId: "s-stop"},
		}}},
	})
	var stopTimer uint64
	for _, eff := range b.Effects {
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT && st.Key == notifTapTimerKey {
			stopTimer = st.TimerId
		}
	}
	c.Dispatch(&corev1.Event{
		NowMs:  11_010,
		MonoMs: 11_010,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
		}}},
	})
	b = c.Dispatch(&corev1.Event{
		NowMs:  14_010,
		MonoMs: 14_010,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: stopTimer, Kind: corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, Key: notifTapTimerKey},
		}}},
	})
	for _, eff := range b.Effects {
		if sn := eff.GetStorage().GetScheduleNavigate(); sn != nil {
			t.Fatalf("expected no fallback navigation after STOP, got %+v", sn)
		}
	}
}

func TestCacheEventsNewestExceedingKnownLastSeqDropsCache(t *testing.T) {
	c := New()
	defer c.Close()

	b := c.Dispatch(&corev1.Event{
		NowMs:  4_000,
		MonoMs: 4_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	var bootOp uint64
	for _, eff := range b.Effects {
		if cr := eff.GetStorage().GetCacheRead(); cr != nil && cr.GetBootstrap() != nil {
			bootOp = cr.GetBootstrap().OpId
		}
	}
	c.Dispatch(&corev1.Event{
		NowMs:  4_010,
		MonoMs: 4_010,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheBootstrapLoaded{
			CacheBootstrapLoaded: &corev1.CacheBootstrapLoadedEvent{
				OpId: bootOp,
				RawSessions: testrelay.MustRawSlice([]*v1.RemoteSession{
					{SessionId: "s1", MachineId: "m1", LastSeq: 2},
				}),
			},
		}}},
	})
	b = c.Dispatch(&corev1.Event{
		NowMs:  4_020,
		MonoMs: 4_020,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true}}}},
	})
	var evOp uint64
	for _, eff := range b.Effects {
		if cr := eff.GetStorage().GetCacheRead(); cr != nil && cr.GetEvents() != nil {
			evOp = cr.GetEvents().OpId
		}
	}
	if evOp == 0 {
		t.Fatal("expected CacheReadEvents effect")
	}
	b = c.Dispatch(&corev1.Event{
		NowMs:  4_030,
		MonoMs: 4_030,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{
				OpId:      evOp,
				SessionId: "s1",
				RawEvents: testrelay.MustRawSlice([]*v1.StoredEvent{
					{Seq: 5},
				}),
			},
		}}},
	})
	dropped := false
	for _, eff := range b.Effects {
		if cd := eff.GetStorage().GetCacheDelete(); cd != nil && cd.GetDropEventsSessionId() == "s1" {
			dropped = true
		}
	}
	if !dropped {
		t.Fatal("expected CacheDelete(drop_events_session_id=s1) when cached seq > known lastSeq")
	}
}

func TestCacheEventsNewestExceedingZeroLastSeqDropsCache(t *testing.T) {
	c := New()
	defer c.Close()

	b := c.Dispatch(&corev1.Event{
		NowMs:  4_500,
		MonoMs: 4_500,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	var bootOp uint64
	for _, eff := range b.Effects {
		if cr := eff.GetStorage().GetCacheRead(); cr != nil && cr.GetBootstrap() != nil {
			bootOp = cr.GetBootstrap().OpId
		}
	}
	c.Dispatch(&corev1.Event{
		NowMs:  4_510,
		MonoMs: 4_510,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheBootstrapLoaded{
			CacheBootstrapLoaded: &corev1.CacheBootstrapLoadedEvent{
				OpId: bootOp,
				RawSessions: testrelay.MustRawSlice([]*v1.RemoteSession{
					{SessionId: "s0", MachineId: "m1", LastSeq: 0},
				}),
			},
		}}},
	})
	b = c.Dispatch(&corev1.Event{
		NowMs:  4_520,
		MonoMs: 4_520,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s0", Watched: true}}}},
	})
	var evOp uint64
	for _, eff := range b.Effects {
		if cr := eff.GetStorage().GetCacheRead(); cr != nil && cr.GetEvents() != nil {
			evOp = cr.GetEvents().OpId
		}
	}
	b = c.Dispatch(&corev1.Event{
		NowMs:  4_530,
		MonoMs: 4_530,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{
				OpId:      evOp,
				SessionId: "s0",
				RawEvents: testrelay.MustRawSlice([]*v1.StoredEvent{
					{Seq: 1},
				}),
			},
		}}},
	})
	dropped := false
	for _, eff := range b.Effects {
		if cd := eff.GetStorage().GetCacheDelete(); cd != nil && cd.GetDropEventsSessionId() == "s0" {
			dropped = true
		}
	}
	if !dropped {
		t.Fatal("expected CacheDelete(drop_events_session_id=s0) when cached seq > known lastSeq=0")
	}
}

func TestSessionRenderTargetOnConnectionChangeVsSingleSessionEvent(t *testing.T) {
	fx := bootConnectedCore(t, 5_000, func(r *testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor) {
		return []*v1.Machine{
				r.MachineWire(r.M1, true, 0, &v1.MachineMeta{Hostname: "Mac"}),
			},
			[]*v1.RemoteSession{
				r.SessionWire("s1", r.M1, 1, 0, 0, &v1.Session{Id: "s1", Cwd: "/repo"}, nil),
			}, nil
	})
	c := fx.core
	r := fx.relay

	c.Dispatch(&corev1.Event{
		NowMs:  5_040,
		MonoMs: 5_040,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true}}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs:  5_045,
		MonoMs: 5_045,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionOpen{SessionOpen: &corev1.SessionOpenAction{SessionId: "s1"}}}},
	})

	// 1. Single streaming session event -> emits SESSION exactly once, and does NOT emit CONNECTION.
	b := c.Dispatch(&corev1.Event{
		NowMs:  5_050,
		MonoMs: 5_050,
		Domain: testrelay.EventsAppendedFrame(fx.legID, "s1",
			r.StoredEventWire("s1", 1, &v1.Event{Seq: 1, Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "hi"}}}),
		),
	})
	if got := countRenderTargets(b, corev1.ScreenTarget_SCREEN_TARGET_SESSION); got != 1 {
		t.Fatalf("expected SCREEN_TARGET_SESSION once on single session event, got %d", got)
	}
	if got := countRenderTargets(b, corev1.ScreenTarget_SCREEN_TARGET_CONNECTION); got != 0 {
		t.Fatalf("expected no SCREEN_TARGET_CONNECTION on single session event, got %d", got)
	}

	// 2. Non-MarkAll connection change (liveness timer tick crossing LeaseEndMs):
	//    detectConnectionChange sets dirty.Connection -> emits CONNECTION, SESSION, and
	//    HOME/PROJECT/NEW_SESSION (which read AccountControlLost / Connection).
	var livenessTimer uint64
	for _, eff := range fx.streamBatch.Effects {
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_LIVENESS {
			livenessTimer = st.TimerId
		}
	}
	if livenessTimer == 0 {
		t.Fatal("expected liveness timer from StreamReady")
	}
	expiredNow := int64(5_010) + int64(devicesec.Lease) + 100
	b = c.Dispatch(&corev1.Event{
		NowMs:  expiredNow,
		MonoMs: 5_500,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: livenessTimer, Kind: corev1.TimerKind_TIMER_KIND_LIVENESS},
		}}},
	})
	if got := countRenderTargets(b, corev1.ScreenTarget_SCREEN_TARGET_HOME); got != 1 {
		t.Fatalf("expected SCREEN_TARGET_HOME=1 on lease expiry connection change, got %d", got)
	}
	if got := countRenderTargets(b, corev1.ScreenTarget_SCREEN_TARGET_PROJECT); got != 1 {
		t.Fatalf("expected SCREEN_TARGET_PROJECT=1 on lease expiry connection change, got %d", got)
	}
	if got := countRenderTargets(b, corev1.ScreenTarget_SCREEN_TARGET_NEW_SESSION); got != 1 {
		t.Fatalf("expected SCREEN_TARGET_NEW_SESSION=1 on lease expiry connection change, got %d", got)
	}
	if got := countRenderTargets(b, corev1.ScreenTarget_SCREEN_TARGET_CONNECTION); got != 1 {
		t.Fatalf("expected SCREEN_TARGET_CONNECTION=1 on non-MarkAll lease expiry, got %d", got)
	}
	if got := countRenderTargets(b, corev1.ScreenTarget_SCREEN_TARGET_SESSION); got != 1 {
		t.Fatalf("expected SCREEN_TARGET_SESSION=1 on non-MarkAll connection change, got %d", got)
	}

	// 3. NetworkChanged(false) -> MarkAll no longer sets Connection, yet detectConnectionChange
	//    still refreshes CONNECTION and SESSION.
	b = c.Dispatch(&corev1.Event{
		NowMs:  6_200,
		MonoMs: 6_200,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
			NetworkChanged: &corev1.NetworkChangedEvent{Available: false},
		}}},
	})
	if got := countRenderTargets(b, corev1.ScreenTarget_SCREEN_TARGET_CONNECTION); got != 1 {
		t.Fatalf("expected SCREEN_TARGET_CONNECTION=1 on NetworkChanged(false), got %d", got)
	}
	if got := countRenderTargets(b, corev1.ScreenTarget_SCREEN_TARGET_SESSION); got != 1 {
		t.Fatalf("expected SCREEN_TARGET_SESSION=1 on NetworkChanged(false), got %d", got)
	}
}

// --- Real cryptographic helpers for sealed-result Core verification tests ---

type appTestActor struct {
	id           string
	ed           ed25519.PrivateKey
	edP          ed25519.PublicKey
	x            *ecdh.PrivateKey
	xPub         [32]byte
	mlkem        *mlkem.DecapsulationKey768
	mlkemPub     []byte
	mlkemPubHash devicesec.Hash
	mldsaSeed    []byte
	mldsaPub     []byte
	mldsaPubHash devicesec.Hash
}

func newAppTestActor(t *testing.T, tag byte) appTestActor {
	t.Helper()
	edPriv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{tag}, ed25519.SeedSize))
	edPub := edPriv.Public().(ed25519.PublicKey)
	xPriv, err := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{tag + 0x50}, 32))
	if err != nil {
		t.Fatal(err)
	}
	var xp [32]byte
	copy(xp[:], xPriv.PublicKey().Bytes())
	mlkemSeed := bytes.Repeat([]byte{tag + 0x70}, mlkem.SeedSize)
	dk, err := mlkem.NewDecapsulationKey768(mlkemSeed)
	if err != nil {
		t.Fatal(err)
	}
	mlkemPub := dk.EncapsulationKey().Bytes()
	mlkemHash, err := devicesec.PQPubHashMLKEM768(mlkemPub)
	if err != nil {
		t.Fatal(err)
	}
	mldsaSeed := bytes.Repeat([]byte{tag + 0x90}, 32)
	mldsaPub, err := pqverify.PublicKeyFromSeed(mldsaSeed)
	if err != nil {
		t.Fatal(err)
	}
	mldsaHash, err := devicesec.PQPubHashMLDSA65(mldsaPub)
	if err != nil {
		t.Fatal(err)
	}
	return appTestActor{
		id:           devicesec.ID(edPub),
		ed:           edPriv,
		edP:          edPub,
		x:            xPriv,
		xPub:         xp,
		mlkem:        dk,
		mlkemPub:     mlkemPub,
		mlkemPubHash: mlkemHash,
		mldsaSeed:    mldsaSeed,
		mldsaPub:     mldsaPub,
		mldsaPubHash: mldsaHash,
	}
}

func (a appTestActor) member(k devicesec.Kind) devicesec.Member {
	return devicesec.Member{ID: a.id, EdPublic: [32]byte(a.edP), XPublic: a.xPub, Kind: k, MLKemPubHash: a.mlkemPubHash}
}

func (a appTestActor) agreeEffect(t *testing.T, ka *corev1.SecurityKeyAgreeEffect) []byte {
	t.Helper()
	if ka.MlkemKeyKind != corev1.SecurityKeyKind_SECURITY_KEY_KIND_UNSPECIFIED {
		priv, err := hpke.NewHybridPrivateKey(a.mlkem, a.x)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := hpke.NewRecipient(ka.PeerPublic, priv, hpke.HKDFSHA256(), hpke.ExportOnly(), ka.Info)
		if err != nil {
			t.Fatal(err)
		}
		shared, err := rec.Export(string(ka.ExportLabel), 32)
		if err != nil {
			t.Fatal(err)
		}
		return shared
	}
	peer, err := ecdh.X25519().NewPublicKey(ka.PeerPublic)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := a.x.ECDH(peer)
	if err != nil {
		t.Fatal(err)
	}
	return shared
}

func buildAppPQState(
	t *testing.T,
	core devicesec.Core,
	secret, prevSecret []byte,
	actors map[string]appTestActor,
	auth appTestActor,
	authPQPub, recPQPub []byte,
) (devicesec.State, []byte) {
	t.Helper()
	core.Version = devicesec.StateVersionPQ
	slices.SortFunc(core.Members, func(a, b devicesec.Member) int { return cmp.Compare(a.ID, b.ID) })
	prepared, ch, err := devicesec.PreparePQCore(core, secret)
	if err != nil {
		t.Fatalf("PreparePQCore: %v", err)
	}
	wraps := make(map[string]devicesec.PQWrapKeyOutput, len(prepared.Members))
	for _, m := range prepared.Members {
		a, ok := actors[m.ID]
		if !ok {
			t.Fatalf("missing app test actor %s", m.ID)
		}
		info := devicesec.GrantHPKEInfo(prepared, ch, m.ID)
		ek, err := mlkem.NewEncapsulationKey768(a.mlkemPub)
		if err != nil {
			t.Fatal(err)
		}
		xp, err := ecdh.X25519().NewPublicKey(m.XPublic[:])
		if err != nil {
			t.Fatal(err)
		}
		hpk, err := hpke.NewHybridPublicKey(ek, xp)
		if err != nil {
			t.Fatal(err)
		}
		enc, sender, err := hpke.NewSender(hpk, hpke.HKDFSHA256(), hpke.ExportOnly(), info)
		if err != nil {
			t.Fatal(err)
		}
		wk, err := sender.Export(devicesec.PQGrantExportLabel, 32)
		if err != nil {
			t.Fatal(err)
		}
		wraps[m.ID] = devicesec.PQWrapKeyOutput{Enc: enc, WrapKey: wk}
	}
	var prevSealed []byte
	if len(prevSecret) == 32 {
		prevSealed, err = devicesec.SealPQPrevSecret(secret, prevSecret, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
	}
	u, err := devicesec.NewStateForCorePQ(prepared, secret, prevSealed, wraps, authPQPub, recPQPub)
	if err != nil {
		t.Fatalf("NewStateForCorePQ: %v", err)
	}
	sb, err := u.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	u.Signature = ed25519.Sign(auth.ed, sb)
	h, err := u.Hash()
	if err != nil {
		t.Fatal(err)
	}
	u.PQSignature, err = pqverify.SignWithSeed(auth.mldsaSeed, h[:], devicesec.PQStateSigContext)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := u.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	st, err := devicesec.ParseState(raw)
	if err != nil {
		t.Fatal(err)
	}
	return st, raw
}

func buildAppPQGenesis(t *testing.T, account string, dom devicesec.Hash, auth, rec appTestActor, secret []byte, nowMs uint64) (devicesec.State, []byte) {
	t.Helper()
	return buildAppPQState(t, devicesec.Core{
		Account:         account,
		Domain:          dom,
		Epoch:           1,
		ContentEpoch:    1,
		IssuedAt:        nowMs,
		AuthorityID:     auth.id,
		AuthorityPQHash: auth.mldsaPubHash,
		RecoveryEd:      [32]byte(rec.edP),
		RecoveryPQHash:  rec.mldsaPubHash,
		Members:         []devicesec.Member{auth.member(devicesec.Client)},
	}, secret, nil, map[string]appTestActor{auth.id: auth}, auth, auth.mldsaPub, rec.mldsaPub)
}

func buildAppPQNextState(t *testing.T, parent devicesec.State, auth appTestActor, members []devicesec.Member, removed []string, prevSecret, secret []byte, nowMs uint64, actors map[string]appTestActor) (devicesec.State, []byte) {
	t.Helper()
	ph, _ := parent.Hash()
	c := parent.Core
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = ph
	c.ContentEpoch = parent.Core.ContentEpoch + 1
	c.IssuedAt = nowMs
	c.Members = members
	c.Removed = append(slices.Clone(parent.Core.Removed), removed...)
	slices.Sort(c.Removed)
	return buildAppPQState(t, c, secret, prevSecret, actors, auth, nil, nil)
}

func buildAppPQLease(t *testing.T, head devicesec.State, auth appTestActor, nowMs uint64) []byte {
	t.Helper()
	l, err := devicesec.NewLease(head, nowMs)
	if err != nil {
		t.Fatal(err)
	}
	lb, err := l.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	l.Signature = ed25519.Sign(auth.ed, lb)
	l.PQSignature, err = pqverify.SignWithSeed(auth.mldsaSeed, lb, devicesec.PQLeaseContext)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := l.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func sealAppWireObj(
	t *testing.T,
	signer appTestActor,
	dom devicesec.Hash,
	st devicesec.State,
	sec, plain []byte,
	purpose devicesec.Purpose,
	machineID, sessionID, reqID string,
	seq uint64,
) *v1.Envelope {
	t.Helper()
	sh, _ := st.Hash()
	hdr := devicesec.Header{
		Account:      st.Core.Account,
		Domain:       dom,
		Epoch:        st.Core.Epoch,
		State:        sh,
		ContentEpoch: st.Core.ContentEpoch,
		Sender:       signer.id,
		Kind:         purpose.Kind(),
		Purpose:      purpose,
		Machine:      machineID,
		Session:      sessionID,
		Request:      reqID,
		Seq:          seq,
	}
	hb, key, nonce, err := devicesec.PrepareCiphertext(sec, nil, hdr, len(plain), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(blk)
	ct, om, err := devicesec.AssembleCiphertext(hb, nonce, aead.Seal(nil, nonce, plain, hb))
	if err != nil {
		t.Fatal(err)
	}
	ct.Origin = ed25519.Sign(signer.ed, om)
	env, err := security.ToProtoEnvelope(ct)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

type appTestSecStore struct {
	blob []byte
	rev  string
}

func pumpCoreSecurityEffects(t *testing.T, c *Core, actor appTestActor, store *appTestSecStore, nowMs int64, initBatch *corev1.EffectBatch) []*corev1.Effect {
	t.Helper()
	var all []*corev1.Effect
	if initBatch != nil {
		all = append(all, initBatch.Effects...)
	}
	for i := 0; i < len(all); i++ {
		eff := all[i]
		switch k := eff.GetSecurity().GetEffect().(type) {
		case *corev1.SecurityEffect_SecurityStorage:
			if store == nil {
				continue
			}
			st := k.SecurityStorage
			var rep *corev1.SecurityStorageResultEvent
			switch st.Op {
			case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ:
				rep = &corev1.SecurityStorageResultEvent{
					OpId:     st.OpId,
					Found:    st.Bucket == corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD && len(store.blob) > 0,
					Revision: store.rev,
					Data:     store.blob,
				}
			case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_WRITE_CAS:
				if st.Bucket == corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD {
					store.blob = append([]byte(nil), st.Data...)
					store.rev = st.NextRevision
				}
				rep = &corev1.SecurityStorageResultEvent{OpId: st.OpId, Revision: st.NextRevision}
			case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_BATCH_COMMIT:
				for _, w := range st.Batch {
					if w.Bucket == corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD && !w.Remove {
						store.blob = append([]byte(nil), w.Data...)
						store.rev = w.NextRevision
					}
				}
				rep = &corev1.SecurityStorageResultEvent{OpId: st.OpId}
			}
			if rep != nil {
				b := c.Dispatch(&corev1.Event{
					NowMs:  nowMs,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: rep}}},
				})
				all = append(all, b.Effects...)
			}
		case *corev1.SecurityEffect_SecurityKeySign:
			var sig []byte
			if k.SecurityKeySign.KeyKind == corev1.SecurityKeyKind_SECURITY_KEY_KIND_DEVICE_MLDSA {
				var err error
				sig, err = pqverify.SignWithSeed(actor.mldsaSeed, k.SecurityKeySign.Message, k.SecurityKeySign.Context)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				sig = ed25519.Sign(actor.ed, k.SecurityKeySign.Message)
			}
			b := c.Dispatch(&corev1.Event{
				NowMs: nowMs,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{
					SecurityKeySigned: &corev1.SecurityKeySignedEvent{OpId: k.SecurityKeySign.OpId, Signature: sig},
				}}},
			})
			all = append(all, b.Effects...)
		case *corev1.SecurityEffect_SecurityKeyAgree:
			shared := actor.agreeEffect(t, k.SecurityKeyAgree)
			b := c.Dispatch(&corev1.Event{
				NowMs: nowMs,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeyAgreed{
					SecurityKeyAgreed: &corev1.SecurityKeyAgreedEvent{OpId: k.SecurityKeyAgree.OpId, Shared: shared},
				}}},
			})
			all = append(all, b.Effects...)
		case *corev1.SecurityEffect_SecurityCryptoBatch:
			results := make([]*corev1.SecurityCryptoBatchResult, len(k.SecurityCryptoBatch.Items))
			for j, it := range k.SecurityCryptoBatch.Items {
				switch v := it.Kind.(type) {
				case *corev1.SecurityCryptoBatchItem_Verify:
					ok := len(v.Verify.PublicKey) == ed25519.PublicKeySize && ed25519.Verify(v.Verify.PublicKey, v.Verify.Message, v.Verify.Signature)
					results[j] = &corev1.SecurityCryptoBatchResult{Ok: ok}
				case *corev1.SecurityCryptoBatchItem_AeadOpen:
					blk, _ := aes.NewCipher(v.AeadOpen.Key)
					aead, _ := cipher.NewGCM(blk)
					pt, err := aead.Open(nil, v.AeadOpen.Nonce, v.AeadOpen.Ciphertext, v.AeadOpen.Aad)
					if err != nil {
						results[j] = &corev1.SecurityCryptoBatchResult{Ok: false, Error: err.Error()}
					} else {
						results[j] = &corev1.SecurityCryptoBatchResult{Ok: true, Data: pt}
					}
				case *corev1.SecurityCryptoBatchItem_AeadSeal:
					blk, _ := aes.NewCipher(v.AeadSeal.Key)
					aead, _ := cipher.NewGCM(blk)
					ct := aead.Seal(nil, v.AeadSeal.Nonce, v.AeadSeal.Plaintext, v.AeadSeal.Aad)
					results[j] = &corev1.SecurityCryptoBatchResult{Ok: true, Data: ct}
				}
			}
			b := c.Dispatch(&corev1.Event{
				NowMs: nowMs,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityCryptoBatchDone{
					SecurityCryptoBatchDone: &corev1.SecurityCryptoBatchDoneEvent{OpId: k.SecurityCryptoBatch.OpId, Results: results},
				}}},
			})
			all = append(all, b.Effects...)
		}
	}
	return all
}

func TestScheduleCacheGateAndRevocationDuringWrite(t *testing.T) {
	nowMs := int64(1_791_000_000_000)
	phone := newAppTestActor(t, 0x11)
	trusted := newAppTestActor(t, 0x22)
	untrusted := newAppTestActor(t, 0x33)
	recActor := newAppTestActor(t, 0x44)
	dom := devicesec.Digest("sync-domain", []byte{1})
	sec := bytes.Repeat([]byte{0x44}, 32)
	actors := map[string]appTestActor{phone.id: phone, trusted.id: trusted}
	s0, s0Raw := buildAppPQGenesis(t, phone.id, dom, phone, recActor, sec, uint64(nowMs))
	gen, _ := s0.Hash()
	s1, s1Raw := buildAppPQNextState(t, s0, phone, []devicesec.Member{phone.member(devicesec.Client), trusted.member(devicesec.Machine)}, nil, sec, sec, uint64(nowMs+10), actors)
	lease1Raw := buildAppPQLease(t, s1, phone, uint64(nowMs+10))

	// Epoch 3 revokes trusted machine.
	sec2 := bytes.Repeat([]byte{0x55}, 32)
	s2, s2Raw := buildAppPQNextState(t, s1, phone, []devicesec.Member{phone.member(devicesec.Client)}, []string{trusted.id}, sec, sec2, uint64(nowMs+20), actors)
	lease2Raw := buildAppPQLease(t, s2, phone, uint64(nowMs+20))

	c := New()
	defer c.Close()

	detEntropy := make([]byte, 4096)
	for off := 0; off < len(detEntropy); off += sha256.Size {
		var ctr [8]byte
		binary.LittleEndian.PutUint64(ctr[:], uint64(off/sha256.Size+1))
		sum := sha256.Sum256(ctr[:])
		copy(detEntropy[off:], sum[:])
	}
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 50,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{
				RandomIds:   []string{"r1", "r2", "r3", "r4", "r5", "r6", "r7", "r8"},
				UnitFloats:  []float64{0.5, 0.5, 0.5, 0.5},
				RandomBytes: detEntropy,
			},
		}}},
	})
	rec := &security.PersistedRecord{
		Pin:               devicesec.Pin{Account: phone.id, Domain: dom, Genesis: gen},
		MemberID:          phone.id,
		Member:            true,
		Server:            "https://relay.example.com",
		States:            [][]byte{s0Raw, s1Raw},
		Lease:             lease1Raw,
		DeviceMLKemPub:    slices.Clone(phone.mlkemPub),
		AuthorityMLDSAPub: slices.Clone(phone.mldsaPub),
	}
	recRaw, err := rec.Encode()
	if err != nil {
		t.Fatal(err)
	}
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 50,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{
				Account:      phone.id,
				DeviceId:     phone.id,
				Server:       "https://relay.example.com",
				InlineCrypto: true,
				Foreground:   true,
			},
		}}},
	})
	bootBatch := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 50,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityAction{
			SecurityAction: &corev1.SecurityWorkflowActionEvent{
				ActionId: 1,
				Action:   &corev1.SecurityWorkflowActionEvent_Bootstrap{Bootstrap: &corev1.SecurityActionEmpty{}},
			},
		}}},
	})
	var storOp uint64
	for _, eff := range bootBatch.Effects {
		if st := eff.GetSecurity().GetSecurityStorage(); st != nil {
			storOp = st.OpId
		}
	}
	secStore := &appTestSecStore{blob: recRaw, rev: "rev-1"}
	storBatch := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 50,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId:           storOp,
				HasDeviceEd:    true,
				DeviceEdPub:    slices.Clone(phone.edP),
				HasDeviceX:     true,
				DeviceXPub:     slices.Clone(phone.xPub[:]),
				HasDeviceMlkem: true,
				DeviceMlkemPub: slices.Clone(phone.mlkemPub),
				HasDeviceMldsa: true,
				DeviceMldsaPub: slices.Clone(phone.mldsaPub),
				Entries: []*corev1.SecurityStorageEntry{{
					Bucket:   corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD,
					Key:      "record",
					Revision: secStore.rev,
					Data:     secStore.blob,
				}},
			},
		}}},
	})
	pumpCoreSecurityEffects(t, c, phone, secStore, nowMs+50, storBatch)

	// Connect sync engine and feed wire machine list with trusted + untrusted machines.
	c.m.sync.SecurityEngine().SetAuthToken("tok-1", nowMs+7*86_400_000)
	bStart := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 60,
		MonoMs: nowMs + 60,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	startEffs := pumpCoreSecurityEffects(t, c, phone, secStore, nowMs+65, bStart)
	var legID uint64
	for _, eff := range startEffs {
		if os := eff.GetTransport().GetOpenStream(); os != nil {
			legID = os.LegId
		}
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
			emptyResp, _ := proto.Marshal(&v1.GetSecurityStatesResponse{HeadEpoch: 1})
			pumpCoreSecurityEffects(t, c, phone, secStore, nowMs+66, c.Dispatch(&corev1.Event{
				NowMs: nowMs + 66,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
					RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: rpc.OpId, ResponseBytes: emptyResp},
				}}},
			}))
		}
	}
	bReady := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 70,
		MonoMs: nowMs + 70,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: nowMs + 70}}}},
	})
	ops := testrelay.MustFindRefreshOps(t, bReady.Effects)
	mmRaw, _ := proto.Marshal((&v1.MachineMeta{
		Hostname:        "TrustedMac",
		ProtocolVersion: sync.PeerVersion,
		Capabilities:    &v1.MachineCapabilities{ScheduledTasks: true},
	}))
	trustedMetaEnv := sealAppWireObj(t, trusted, dom, s1, sec, mmRaw, devicesec.MachineMeta, trusted.id, "", "", 1)
	untrustedMetaEnv := sealAppWireObj(t, untrusted, dom, s1, sec, mmRaw, devicesec.MachineMeta, untrusted.id, "", "", 1)
	bLists := deliverAppRefresh(c, nowMs+80, ops,
		[]*v1.Machine{
			{Id: trusted.id, Online: true, Meta: trustedMetaEnv},
			{Id: untrusted.id, Online: true, Meta: untrustedMetaEnv},
		},
		nil, nil, nil,
	)
	pumpCoreSecurityEffects(t, c, phone, secStore, nowMs+80, bLists)

	// Opening schedule list reads cache ONLY for trusted, NEVER for untrusted, and seals schedule.list command via RelayPipe.
	listCmdBytes, err := proto.Marshal((&v1.Command{
		ProtocolVersion: sync.PeerVersion,
		Kind:            &v1.Command_Schedule{Schedule: &v1.ScheduleRequest{Operation: "list"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	openTrue := true
	bOpen := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 90,
		MonoMs: nowMs + 90,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleListOpen{ScheduleListOpen: &corev1.ScheduleBoolAction{Value: &openTrue}}}},
	})
	openEffs := pumpCoreSecurityEffects(t, c, phone, secStore, nowMs+90, bOpen)
	var readMachines []string
	var hzOpID uint64
	for _, eff := range openEffs {
		if rc := eff.GetStorage().GetScheduleReadCache(); rc != nil {
			readMachines = append(readMachines, rc.MachineId)
		}
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_HEALTHZ {
			hzOpID = rpc.OpId
		}
	}
	if len(readMachines) != 1 || readMachines[0] != trusted.id {
		t.Fatalf("expected ScheduleReadCache only for trusted (%s), got %v", trusted.id, readMachines)
	}
	if hzOpID == 0 {
		t.Fatal("expected HEALTHZ RelayRpcEffect before sealed schedule.list FORWARD")
	}
	bFwd1 := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 91,
		MonoMs: nowMs + 91,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: hzOpID, RelayEpoch: "ep-1"},
		}}},
	})
	fwd1 := testrelay.FindRelayRpc(bFwd1.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD)
	if fwd1 == nil {
		t.Fatal("expected sealed schedule.list FORWARD RelayRpcEffect for trusted machine")
	}
	var fwdReq1 v1.ForwardRequest
	if err := proto.Unmarshal(fwd1.RequestBytes, &fwdReq1); err != nil {
		t.Fatal(err)
	}
	if fwdReq1.MachineId != trusted.id || fwdReq1.Command == nil {
		t.Fatalf("unexpected ForwardRequest: machine=%q cmd=%v", fwdReq1.MachineId, fwdReq1.Command != nil)
	}
	hdr, err := devicesec.ParseHeader(fwdReq1.Command.SecurityHeader)
	if err != nil {
		t.Fatal(err)
	}
	keyHash := devicesec.RequestIdentity(hdr)
	payloadHash, err := devicesec.AuthorizedPayloadHash(hdr, listCmdBytes)
	if err != nil {
		t.Fatal(err)
	}
	resRaw, err := proto.Marshal((&v1.CommandResult{
		Outcome:         "executed",
		Reason:          "ok",
		RequestKeyHash:  keyHash[:],
		PayloadHash:     payloadHash[:],
		ResultAvailable: true,
		Kind: &v1.CommandResult_Schedule{
			Schedule: &v1.ScheduleResponse{ResultJson: []byte(`{"tasks":[]}`)},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	sealedRes := sealAppWireObj(t, trusted, dom, s1, sec, resRaw, devicesec.Result, trusted.id, "", hdr.Request, 0)

	// Negative check: a tampered SealedResult MUST NOT be accepted or trigger ScheduleWriteCacheEffect.
	tamperedRes := &v1.Envelope{
		Header:     append([]byte(nil), sealedRes.Header...),
		Ciphertext: append([]byte(nil), sealedRes.Ciphertext...),
		Signature:  append([]byte(nil), sealedRes.Signature...),
	}
	tamperedRes.Signature[0] ^= 0xff
	bTampered := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 95,
		MonoMs: nowMs + 95,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: fwd1.OpId,
				ResponseBytes: testrelay.MarshalStd(&v1.ForwardResponse{
					AttemptId: fwdReq1.AttemptId,
					Outcome:   "executed",
					Reason:    "ok",
					Result:    testrelay.ToStdEnv(tamperedRes),
				}),
			},
		}}},
	})
	tamperedEffs := pumpCoreSecurityEffects(t, c, phone, secStore, nowMs+95, bTampered)
	for _, eff := range tamperedEffs {
		if eff.GetStorage().GetScheduleWriteCache() != nil {
			t.Fatal("tampered SealedResult must NEVER emit ScheduleWriteCacheEffect")
		}
	}

	// Trigger a fresh schedule.list command now that the tampered attempt settled,
	// then deliver a valid signed & bound SealedResult -> Core verifies and emits ScheduleWriteCacheEffect.
	bRefresh := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 98,
		MonoMs: nowMs + 98,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleRefresh{ScheduleRefresh: &corev1.ScheduleStringAction{Value: trusted.id}}}},
	})
	refreshEffs := pumpCoreSecurityEffects(t, c, phone, secStore, nowMs+98, bRefresh)
	var fwd2 *corev1.RelayRpcEffect
	for _, eff := range refreshEffs {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			fwd2 = rpc
		}
	}
	if fwd2 == nil {
		t.Fatal("expected second sealed schedule.list FORWARD RelayRpcEffect after refresh")
	}
	var fwdReq2 v1.ForwardRequest
	if err := proto.Unmarshal(fwd2.RequestBytes, &fwdReq2); err != nil {
		t.Fatal(err)
	}
	hdr2, err := devicesec.ParseHeader(fwdReq2.Command.SecurityHeader)
	if err != nil {
		t.Fatal(err)
	}
	keyHash2 := devicesec.RequestIdentity(hdr2)
	payloadHash2, err := devicesec.AuthorizedPayloadHash(hdr2, listCmdBytes)
	if err != nil {
		t.Fatal(err)
	}
	resRaw2, err := proto.Marshal((&v1.CommandResult{
		Outcome:         "executed",
		Reason:          "ok",
		RequestKeyHash:  keyHash2[:],
		PayloadHash:     payloadHash2[:],
		ResultAvailable: true,
		Kind: &v1.CommandResult_Schedule{
			Schedule: &v1.ScheduleResponse{ResultJson: []byte(`{"tasks":[]}`)},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	sealedRes2 := sealAppWireObj(t, trusted, dom, s1, sec, resRaw2, devicesec.Result, trusted.id, "", hdr2.Request, 0)

	bOut := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 100,
		MonoMs: nowMs + 100,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: fwd2.OpId,
				ResponseBytes: testrelay.MarshalStd(&v1.ForwardResponse{
					AttemptId: fwdReq2.AttemptId,
					Outcome:   "executed",
					Reason:    "ok",
					Result:    testrelay.ToStdEnv(sealedRes2),
				}),
			},
		}}},
	})
	outEffs := pumpCoreSecurityEffects(t, c, phone, secStore, nowMs+100, bOut)
	wroteCache := false
	for _, eff := range outEffs {
		if wc := eff.GetStorage().GetScheduleWriteCache(); wc != nil && wc.MachineId == trusted.id && len(wc.Blob) > 0 {
			wroteCache = true
		}
	}
	if !wroteCache {
		t.Fatal("expected ScheduleWriteCacheEffect after real Core verification of SealedResult")
	}

	// Revoke trusted machine via signed epoch-2 SecurityStates while the cache write is in flight.
	bSync := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 110,
		MonoMs: nowMs + 110,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityAction{
			SecurityAction: &corev1.SecurityWorkflowActionEvent{
				ActionId: 2,
				Action:   &corev1.SecurityWorkflowActionEvent_SyncNow{SyncNow: &corev1.SecuritySyncNowAction{Touch: false, AuthToken: "tok-1"}},
			},
		}}},
	})
	syncEffs := pumpCoreSecurityEffects(t, c, phone, secStore, nowMs+110, bSync)
	var rpcOp uint64
	for _, eff := range syncEffs {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
			rpcOp = rpc.OpId
		}
	}
	if rpcOp == 0 {
		t.Fatal("expected GET_SECURITY_STATES RPC on security sync")
	}
	respBytes, err := proto.Marshal(&v1.GetSecurityStatesResponse{
		HeadEpoch: 2,
		States:    []*v1.SecurityState{{State: s2Raw}},
		Lease:     lease2Raw,
	})
	if err != nil {
		t.Fatal(err)
	}
	bRevoke := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 120,
		MonoMs: nowMs + 120,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          rpcOp,
				ResponseBytes: respBytes,
			},
		}}},
	})
	revokeEffs := pumpCoreSecurityEffects(t, c, phone, secStore, nowMs+120, bRevoke)
	pruneDeleted := false
	for _, eff := range revokeEffs {
		if dc := eff.GetStorage().GetScheduleDeleteCache(); dc != nil && dc.MachineId == trusted.id {
			pruneDeleted = true
		}
	}
	if !pruneDeleted {
		t.Fatal("expected initial ScheduleDeleteCacheEffect upon epoch-2 revocation")
	}

	// Now the in-flight cache write finishes after revocation -> Core MUST emit a second delete.
	bWritten := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 130,
		MonoMs: nowMs + 130,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleCacheWritten{
			ScheduleCacheWritten: &corev1.ScheduleCacheWrittenEvent{
				MachineId: trusted.id,
			},
		}}},
	})
	postWriteDeleted := false
	for _, eff := range bWritten.Effects {
		if dc := eff.GetStorage().GetScheduleDeleteCache(); dc != nil && dc.MachineId == trusted.id {
			postWriteDeleted = true
		}
	}
	if !postWriteDeleted {
		t.Fatal("expected second ScheduleDeleteCacheEffect when write finishes after revocation")
	}
}

func TestUsageCacheRevocationDuringWrite(t *testing.T) {
	c := New()
	t.Cleanup(c.Close)
	c.Dispatch(&corev1.Event{
		NowMs: 8_035,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{
				RandomIds:  []string{"u1", "u2", "u3", "u4"},
				UnitFloats: []float64{0.5, 0.5},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs:  8_040,
		MonoMs: 8_040,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					SelfDeviceId:      "self-1",
					IsMember:          true,
					TrustedMachineIds: []string{"m-usage"},
				},
				Machines: []*corev1.DemoMachine{
					{
						MachineId: "m-usage",
						Online:    true,
						RawMeta: testrelay.MustRaw(&v1.MachineMeta{
							Hostname:        "UsageMac",
							ProtocolVersion: sync.PeerVersion,
							Capabilities:    &v1.MachineCapabilities{UsageStats: true},
						}),
					},
				},
			},
		}}},
	})
	startB := c.Dispatch(&corev1.Event{
		NowMs:  8_042,
		MonoMs: 8_042,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	legID := testrelay.FindOpenStreamLeg(startB.Effects)
	c.Dispatch(&corev1.Event{
		NowMs:  8_045,
		MonoMs: 8_045,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: 8_045}}}},
	})

	b := c.Dispatch(&corev1.Event{
		NowMs:  8_050,
		MonoMs: 8_050,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageScreenOpen{
			UsageScreenOpen: &corev1.UsageScreenOpenEvent{
				MachineId: "m-usage",
				Preset:    v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
			},
		}}},
	})
	var dc *corev1.DispatchCommandEffect
	for _, eff := range b.Effects {
		if got := eff.GetTransport().GetDispatchCommand(); got != nil && got.MachineId == "m-usage" {
			dc = got
		}
	}
	if dc == nil {
		t.Fatal("expected GetUsageStats DispatchCommand for m-usage")
	}

	b = c.Dispatch(&corev1.Event{
		NowMs:  8_060,
		MonoMs: 8_060,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:         dc.RequestId,
				AttemptId:         dc.AttemptId,
				Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
				Signed:            true,
				HashesMatch:       true,
				AttemptBound:      true,
				OuterMatchesInner: true,
				OuterOutcome:      "executed",
				OuterReason:       "ok",
				RawResult: testrelay.MustRaw(&v1.CommandResult{
					Outcome:         "executed",
					Reason:          "ok",
					ResultAvailable: true,
					Kind: &v1.CommandResult_UsageStats{
						UsageStats: &v1.UsageStatsResponse{
							Preset:        v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
							GeneratedAtMs: 8_060,
						},
					},
				}),
			},
		}}},
	})
	wroteCache := false
	for _, eff := range b.Effects {
		if wc := eff.GetStorage().GetUsageCacheWrite(); wc != nil && wc.MachineId == "m-usage" {
			wroteCache = true
		}
	}
	if !wroteCache {
		t.Fatal("expected UsageCacheWriteEffect")
	}

	// Revoke m-usage while write is in flight.
	b = c.Dispatch(&corev1.Event{
		NowMs:  8_070,
		MonoMs: 8_070,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					SelfDeviceId:      "self-1",
					IsMember:          true,
					TrustedMachineIds: []string{},
				},
				Machines: []*corev1.DemoMachine{{MachineId: "m-usage", Online: true}},
			},
		}}},
	})
	pruneDeleted := false
	for _, eff := range b.Effects {
		if u := eff.GetStorage().GetUsageCacheRequest(); u != nil && u.DeleteCache && u.MachineId == "m-usage" {
			pruneDeleted = true
		}
	}
	if !pruneDeleted {
		t.Fatal("expected initial UsageCacheRequestEffect(delete) on revocation")
	}

	// In-flight usage write finishes after revocation -> Core MUST emit a second delete.
	b = c.Dispatch(&corev1.Event{
		NowMs:  8_080,
		MonoMs: 8_080,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageCacheWritten{
			UsageCacheWritten: &corev1.UsageCacheWrittenEvent{
				MachineId: "m-usage",
			},
		}}},
	})
	postWriteDeleted := false
	for _, eff := range b.Effects {
		if u := eff.GetStorage().GetUsageCacheRequest(); u != nil && u.DeleteCache && u.MachineId == "m-usage" {
			postWriteDeleted = true
		}
	}
	if !postWriteDeleted {
		t.Fatal("expected second UsageCacheRequestEffect(delete) when usage write finishes after revocation")
	}
}

func TestPreSecurityScheduleCacheEvictedWhenMachineUntrusted(t *testing.T) {
	c := New()
	defer c.Close()

	// Cold start before security loads: cached machine + cached schedules load offline.
	c.Dispatch(&corev1.Event{
		NowMs:  8_990,
		MonoMs: 8_990,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: []*corev1.DemoMachine{
					testrelay.DemoMachine("m-cold", false, 0, &v1.MachineMeta{
						Hostname:        "ColdMac",
						ProtocolVersion: sync.PeerVersion,
						Capabilities:    &v1.MachineCapabilities{ScheduledTasks: true},
					}),
				},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs:  9_000,
		MonoMs: 9_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	openTrue := true
	b := c.Dispatch(&corev1.Event{
		NowMs:  9_020,
		MonoMs: 9_020,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleListOpen{ScheduleListOpen: &corev1.ScheduleBoolAction{Value: &openTrue}}}},
	})
	var readOp uint64
	for _, eff := range b.Effects {
		if rc := eff.GetStorage().GetScheduleReadCache(); rc != nil && rc.MachineId == "m-cold" {
			readOp = rc.OpId
		}
	}
	if readOp == 0 {
		t.Fatal("expected ScheduleReadCacheEffect before security loads")
	}
	c.Dispatch(&corev1.Event{
		NowMs:  9_030,
		MonoMs: 9_030,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleCacheLoaded{
			ScheduleCacheLoaded: &corev1.ScheduleCacheLoadedEvent{
				OpId:       readOp,
				MachineId:  "m-cold",
				ResultJson: []byte(`{"tasks":[{"id":"t-secret","spec":{"title":"Secret cached task"}}]}`),
			},
		}}},
	})
	vmBefore, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Schedules{Schedules: &corev1.SchedulesScreenRequest{EndedLimit: 10}}})
	if err != nil {
		t.Fatal(err)
	}
	totalTasks := func(vm *corev1.SchedulesViewModel) int {
		if vm == nil {
			return 0
		}
		return len(vm.Attention) + len(vm.Running) + len(vm.Fresh) + len(vm.Upcoming) + len(vm.EndedGroups)
	}
	if totalTasks(vmBefore.GetSchedules()) == 0 {
		t.Fatal("expected pre-security cached schedule task visible in SchedulesViewModel")
	}

	// Security loads and marks m-cold untrusted -> in-memory snapshot MUST be evicted immediately!
	b = c.Dispatch(&corev1.Event{
		NowMs:  9_040,
		MonoMs: 9_040,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					SelfDeviceId:      "self-1",
					IsMember:          true,
					TrustedMachineIds: []string{},
				},
			},
		}}},
	})
	sawDelete := false
	for _, eff := range b.Effects {
		if dc := eff.GetStorage().GetScheduleDeleteCache(); dc != nil && dc.MachineId == "m-cold" {
			sawDelete = true
		}
		if ls := eff.GetStorage().GetScheduleLoadSeen(); ls != nil && ls.MachineId == "m-cold" {
			t.Fatal("reconcileSchedules must not re-load seen state for untrusted m-cold")
		}
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.MachineId == "m-cold" {
			t.Fatal("reconcileSchedules must not dispatch schedule.list for untrusted m-cold")
		}
	}
	if !sawDelete {
		t.Fatal("expected ScheduleDeleteCacheEffect when security marks m-cold untrusted")
	}
	if _, exists := c.m.state.Schedules.Machines["m-cold"]; exists {
		t.Fatal("expected m-cold schedule snapshot absent from memory after eviction")
	}
	vmAfter, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Schedules{Schedules: &corev1.SchedulesScreenRequest{EndedLimit: 10}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := totalTasks(vmAfter.GetSchedules()); got != 0 {
		t.Fatalf("expected pre-security cached tasks evicted from memory when machine untrusted, got %d", got)
	}
	// An untrusted machine never gets a snapshot again, so it must not hold the list in loading.
	if vmAfter.GetSchedules().GetLoading() {
		t.Fatal("schedules list stuck loading on an untrusted machine with no snapshot")
	}
}

func TestWireLifecycleHomeScopePinNewSessionCancelAndReconnectCatchUp(t *testing.T) {
	const baseMs = int64(1_791_078_000_100)
	fx := bootConnectedCore(t, baseMs, func(r *testrelay.Fixture) ([]*v1.Machine, []*v1.RemoteSession, *v1.SessionCursor) {
		m := r.MachineWire(r.M1, true, baseMs, &v1.MachineMeta{
			Hostname:        "MacBook-Pro",
			Home:            "/Users/me",
			Os:              "darwin",
			ProtocolVersion: sync.PeerVersion,
			Agents: []*v1.AgentInfo{
				{Agent: v1.Agent_AGENT_CODEX},
				{Agent: v1.Agent_AGENT_CLAUDE},
			},
			Projects: []*v1.ProjectSummary{
				{Path: "/Users/me/Code/foo", LatestEndedMs: baseMs - 60_000},
				{Path: "/Users/me/Code/bar", LatestEndedMs: baseMs - 120_000},
			},
		})
		s1 := r.SessionWire("s1", r.M1, 1, baseMs, 0, &v1.Session{
			Id:     "s1",
			Cwd:    "/Users/me/Code/foo",
			Title:  "Fix parser",
			Agent:  v1.Agent_AGENT_CODEX,
			Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
		}, nil)
		return []*v1.Machine{m}, []*v1.RemoteSession{s1}, nil
	})
	c := fx.core
	r := fx.relay
	pump := func(nowMs int64, init []*corev1.Effect) []*corev1.Effect {
		return r.Pump(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, nowMs, init)
	}
	pump(baseMs+30, fx.listsBatch.GetEffects())

	if prefsOp := testrelay.FindRefreshOps(fx.streamBatch.GetEffects()).Prefs; prefsOp != 0 {
		b := c.Dispatch(&corev1.Event{
			NowMs: baseMs + 35,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          prefsOp,
				ResponseBytes: testrelay.MarshalGetPrefsResp(r.PrefsWire(1, &v1.ProjectPrefs{Schema: 1})),
			}}}},
		})
		pump(baseMs+35, b.GetEffects())
	}

	openSealedCmd := func(fwd *corev1.RelayRpcEffect) (*v1.ForwardRequest, devicesec.Header, *v1.Command, []byte) {
		var req v1.ForwardRequest
		if err := proto.Unmarshal(fwd.RequestBytes, &req); err != nil || req.Command == nil {
			t.Fatalf("invalid ForwardRequest: %v", err)
		}
		ct, err := security.FromProtoEnvelope(req.Command)
		if err != nil {
			t.Fatal(err)
		}
		hdr, pub, msg, err := ct.OriginVerifyInput(r.State, r.State, true, uint64(baseMs))
		if err != nil || !ed25519.Verify(pub[:], msg, ct.Origin) {
			t.Fatalf("command signature verify failed: %v", err)
		}
		_, plain, err := devicesec.OpenCipher(r.Secret, nil, ct)
		if err != nil {
			t.Fatalf("OpenCipher(command): %v", err)
		}
		var cmd v1.Command
		if err := proto.Unmarshal(plain, &cmd); err != nil {
			t.Fatal(err)
		}
		return &req, hdr, &cmd, plain
	}
	settleForwardOK := func(nowMs int64, fwd *corev1.RelayRpcEffect, res *v1.CommandResult) []*corev1.Effect {
		req, hdr, _, plain := openSealedCmd(fwd)
		resCopy := proto.CloneOf(res)
		rk := devicesec.RequestIdentity(hdr)
		ph, err := devicesec.AuthorizedPayloadHash(hdr, plain)
		if err != nil {
			t.Fatal(err)
		}
		resCopy.Outcome = "executed"
		resCopy.Reason = "ok"
		resCopy.ResultAvailable = true
		resCopy.RequestKeyHash = rk[:]
		resCopy.PayloadHash = ph[:]
		sealedRes := r.Seal(r.Machines[0], nil, testrelay.MarshalStd(resCopy), devicesec.Result, hdr.Machine, hdr.Session, hdr.Request, 0)
		b := c.Dispatch(&corev1.Event{
			NowMs: nowMs,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          fwd.OpId,
				ResponseBytes: testrelay.MarshalForwardResp(req.AttemptId, "executed", "ok", sealedRes),
			}}}},
		})
		return pump(nowMs, b.GetEffects())
	}

	homeVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{EndedLimit: 30}}})
	if err != nil {
		t.Fatal(err)
	}
	if !homeVM.GetHome().GetCanStart() || len(homeVM.GetHome().GetRunning()) != 1 || len(homeVM.GetHome().GetScopeMenu()) < 2 {
		t.Fatalf("unexpected initial HomeViewModel: canStart=%v running=%d scopeMenu=%d",
			homeVM.GetHome().GetCanStart(), len(homeVM.GetHome().GetRunning()), len(homeVM.GetHome().GetScopeMenu()))
	}

	// 1. HomeSetScope emits SaveHomeScopeEffect and updates HomeViewModel.ScopeKey.
	scopeBatch := c.Dispatch(&corev1.Event{
		NowMs:  baseMs + 40,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeSetScope{HomeSetScope: &corev1.HomeSetScopeAction{ScopeKey: "/Users/me/Code/foo"}}}},
	})
	var savedScope *corev1.SaveHomeScopeEffect
	for _, eff := range scopeBatch.GetEffects() {
		if s := eff.GetStorage().GetSaveHomeScope(); s != nil {
			savedScope = s
		}
	}
	if savedScope == nil || savedScope.ScopeKey != "/Users/me/Code/foo" || savedScope.ScopeToken == "" {
		t.Fatalf("expected SaveHomeScopeEffect for /Users/me/Code/foo, got %+v", savedScope)
	}
	homeVM, _ = c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{EndedLimit: 30}}})
	if homeVM.GetHome().GetScopeKey() != "/Users/me/Code/foo" {
		t.Fatalf("ScopeKey = %q, want /Users/me/Code/foo", homeVM.GetHome().GetScopeKey())
	}

	// 2. ProjectTogglePin seals and sends PutAccountPrefsRequest over the v4 wire.
	pinBatch := c.Dispatch(&corev1.Event{
		NowMs:  baseMs + 50,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectTogglePin{ProjectTogglePin: &corev1.ProjectKeyAction{ProjectKey: "/Users/me/Code/foo"}}}},
	})
	pinAll := pump(baseMs+50, pinBatch.GetEffects())
	if getPrefs := testrelay.FindRelayRpc(pinAll, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS); getPrefs != nil {
		b := c.Dispatch(&corev1.Event{
			NowMs: baseMs + 51,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          getPrefs.OpId,
				ResponseBytes: testrelay.MarshalGetPrefsResp(r.PrefsWire(1, &v1.ProjectPrefs{Schema: 1})),
			}}}},
		})
		pinAll = append(pinAll, pump(baseMs+51, b.GetEffects())...)
	}
	putPrefs := testrelay.FindRelayRpc(pinAll, corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_ACCOUNT_PREFS)
	if putPrefs == nil {
		t.Fatal("expected PUT_ACCOUNT_PREFS RelayRpcEffect on ProjectTogglePin")
	}
	var putReq v1.PutAccountPrefsRequest
	if err := proto.Unmarshal(putPrefs.RequestBytes, &putReq); err != nil || putReq.Envelope == nil {
		t.Fatalf("invalid PutAccountPrefsRequest: %v", err)
	}
	ct, err := security.FromProtoEnvelope(putReq.Envelope)
	if err != nil {
		t.Fatal(err)
	}
	hdrPrefs, pubPrefs, msgPrefs, err := ct.OriginVerifyInput(r.State, r.State, false, uint64(baseMs))
	if err != nil || !ed25519.Verify(pubPrefs[:], msgPrefs, ct.Origin) || hdrPrefs.Purpose != devicesec.Prefs {
		t.Fatalf("PutAccountPrefs signature/header invalid: err=%v hdr=%+v", err, hdrPrefs)
	}
	_, plainPrefs, err := devicesec.OpenCipher(r.Secret, nil, ct)
	if err != nil {
		t.Fatalf("OpenCipher(PutAccountPrefs): %v", err)
	}
	var savedPrefs v1.ProjectPrefs
	if err := proto.Unmarshal(plainPrefs, &savedPrefs); err != nil {
		t.Fatal(err)
	}
	if len(savedPrefs.Pinned) != 1 || savedPrefs.Pinned[0].GetPath() != "/Users/me/Code/foo" {
		t.Fatalf("expected /Users/me/Code/foo pinned in sealed prefs, got %+v", savedPrefs.Pinned)
	}
	c.Dispatch(&corev1.Event{
		NowMs: baseMs + 55,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId: putPrefs.OpId,
			ResponseBytes: testrelay.MarshalPutPrefsResp(true, &v1.AccountPrefsObject{
				ObjectId: testrelay.ProjectPrefsObjectID,
				Revision: putReq.ExpectedRevision + 1,
				Envelope: putReq.Envelope,
			}),
		}}}},
	})

	// 3. NewSession loads models, enables draft send, forwards CreateSession, and emits NavigateEffect.
	nsOpen := c.Dispatch(&corev1.Event{
		NowMs:  baseMs + 60,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: "/Users/me/Code/foo"}}}},
	})
	var listModelsFwd *corev1.RelayRpcEffect
	for _, eff := range pump(baseMs+60, nsOpen.GetEffects()) {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			_, _, cmd, _ := openSealedCmd(rpc)
			if cmd.GetListModels() != nil {
				listModelsFwd = rpc
			}
		}
	}
	if listModelsFwd == nil {
		t.Fatal("expected ListModels FORWARD RelayRpcEffect on NewSessionOpen")
	}
	settleForwardOK(baseMs+65, listModelsFwd, &v1.CommandResult{
		Kind: &v1.CommandResult_ListModels{ListModels: &v1.ListModelsResponse{
			DefaultModel: "gpt-5",
			Models:       []*v1.ModelInfo{{Slug: "gpt-5", DisplayName: "GPT-5", Efforts: []string{"medium"}}},
		}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: baseMs + 70,
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{
			Scope: &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_NEW_SESSION, Id: "/Users/me/Code/foo"},
			Text:  "Run checks",
		}}}},
	})
	submitBatch := c.Dispatch(&corev1.Event{
		NowMs:  baseMs + 75,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSubmit{NewSessionSubmit: &corev1.NewSessionSubmitAction{ProjectKey: "/Users/me/Code/foo"}}}},
	})
	var createFwd *corev1.RelayRpcEffect
	for _, eff := range pump(baseMs+75, submitBatch.GetEffects()) {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			_, _, cmd, _ := openSealedCmd(rpc)
			if cs := cmd.GetCreateSession(); cs != nil {
				if cs.GetPrompt() != "Run checks" || cs.GetCwd() != "/Users/me/Code/foo" {
					t.Fatalf("unexpected CreateSessionRequest: %+v", cs)
				}
				createFwd = rpc
			}
		}
	}
	if createFwd == nil {
		t.Fatal("expected CreateSession FORWARD RelayRpcEffect")
	}
	navEffs := settleForwardOK(baseMs+80, createFwd, &v1.CommandResult{
		Kind: &v1.CommandResult_CreateSession{CreateSession: &v1.CreateSessionResponse{
			Session: &v1.Session{Id: "sess-created"},
		}},
	})
	sawNav := false
	for _, eff := range navEffs {
		if nav := eff.GetLifecycle().GetNavigate(); nav != nil && nav.Route == corev1.NavigateRoute_NAVIGATE_ROUTE_SESSION && nav.SessionId == "sess-created" {
			sawNav = true
		}
	}
	if !sawNav {
		t.Fatalf("expected NavigateEffect(SESSION, sess-created), got %+v", navEffs)
	}

	// 4. ConnCheckStart + ConnCheckStop emits RelayRpcCancelEffect for the in-flight FORWARD opId.
	ccStart := c.Dispatch(&corev1.Event{NowMs: baseMs + 85, MonoMs: baseMs + 85, Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStart{ConnCheckStart: &corev1.ConnCheckStartEvent{}}}}})
	probeBatch := completeHealthzProbes(t, c, ccStart, baseMs+85, baseMs+85, 1)
	var probeOpID uint64
	for _, eff := range pump(baseMs+88, probeBatch.GetEffects()) {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
			probeOpID = rpc.OpId
		}
	}
	if probeOpID == 0 {
		t.Fatal("expected in-flight probe_latency FORWARD RelayRpcEffect")
	}
	stopBatch := c.Dispatch(&corev1.Event{NowMs: baseMs + 89, MonoMs: baseMs + 89, Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_ConnCheckStop{ConnCheckStop: &corev1.ConnCheckStopEvent{}}}}})
	sawCancel := false
	for _, eff := range stopBatch.GetEffects() {
		if rc := eff.GetTransport().GetRelayRpcCancel(); rc != nil && rc.OpId == probeOpID {
			sawCancel = true
		}
	}
	if !sawCancel {
		t.Fatalf("expected RelayRpcCancelEffect(%d) on ConnCheckStop, got %+v", probeOpID, stopBatch.GetEffects())
	}

	// 5. StreamClosed -> disconnected -> reconnect OpenStream + StreamReady -> catch-up list delivers s3.
	dropBatch := c.Dispatch(&corev1.Event{
		NowMs:  baseMs + 90,
		MonoMs: baseMs + 90,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{StreamClosed: &corev1.StreamClosedEvent{
			LegId:  fx.legID,
			Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_DISCONNECTED,
		}}}},
	})
	connVM, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Connection{Connection: &corev1.ConnectionScreenRequest{}}})
	if connVM.GetConnection().GetConnected() {
		t.Fatal("expected ConnectionViewModel.Connected=false after StreamClosed")
	}
	leg2 := testrelay.FindOpenStreamLeg(pump(baseMs+90, dropBatch.GetEffects()))
	if leg2 == 0 {
		reconnBatch := c.Dispatch(&corev1.Event{
			NowMs:  baseMs + 2_000,
			MonoMs: baseMs + 2_000,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{
				Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_RECONNECT_NOW,
			}}}},
		})
		leg2 = testrelay.FindOpenStreamLeg(pump(baseMs+2_000, reconnBatch.GetEffects()))
	}
	if leg2 == 0 {
		t.Fatal("expected replacement OpenStreamEffect on reconnect")
	}
	ready2 := c.Dispatch(&corev1.Event{
		NowMs:  baseMs + 2_020,
		MonoMs: baseMs + 2_020,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: leg2, ServerTimeMs: baseMs + 2_020}}}},
	})
	ops2 := testrelay.MustFindRefreshOps(t, ready2.GetEffects())
	m := r.MachineWire(r.M1, true, baseMs+2_020, &v1.MachineMeta{
		Hostname:        "MacBook-Pro",
		Home:            "/Users/me",
		Os:              "darwin",
		ProtocolVersion: sync.PeerVersion,
		Agents: []*v1.AgentInfo{
			{Agent: v1.Agent_AGENT_CODEX},
			{Agent: v1.Agent_AGENT_CLAUDE},
		},
	})
	s1 := r.SessionWire("s1", r.M1, 1, baseMs, 0, &v1.Session{
		Id: "s1", Cwd: "/Users/me/Code/foo", Title: "Fix parser", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
	}, nil)
	s3 := r.SessionWire("s3", r.M1, 1, baseMs+2_010, 0, &v1.Session{
		Id: "s3", Cwd: "/Users/me/Code/foo", Title: "Catch-up task", Agent: v1.Agent_AGENT_CLAUDE, Status: v1.SessionStatus_SESSION_STATUS_IDLE,
	}, nil)
	catchupBatch := deliverAppRefresh(c, baseMs+2_030, ops2, []*v1.Machine{m}, []*v1.RemoteSession{s1, s3}, nil, nil)
	pump(baseMs+2_030, catchupBatch.GetEffects())

	homeAfter, _ := c.View(&corev1.Screen{Screen: &corev1.Screen_Home{Home: &corev1.HomeScreenRequest{EndedLimit: 30}}})
	foundS3 := false
	for _, row := range homeAfter.GetHome().GetRunning() {
		if row.GetSessionId() == "s3" {
			foundS3 = true
		}
	}
	if !foundS3 {
		t.Fatalf("expected s3 caught up in HomeViewModel after reconnect, got %+v", homeAfter.GetHome().GetRunning())
	}
}
