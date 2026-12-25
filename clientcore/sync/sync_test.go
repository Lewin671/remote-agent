package sync

import (
	"bytes"
	"crypto/ed25519"
	"crypto/mlkem"
	"crypto/sha256"
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/security"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func seedEntropy(n int) ([]string, []float64) {
	ids := make([]string, n)
	fs := make([]float64, n)
	for i := 0; i < n; i++ {
		ids[i] = "id-" + string(rune('a'+i%26)) + "-" + string(rune('0'+i/26))
		fs[i] = 0.5
	}
	return ids, fs
}

func dispatchEngine(e *Engine) func(*corev1.Event) []*corev1.Effect {
	return func(ev *corev1.Event) []*corev1.Effect {
		_, res := e.HandleEvent(ev)
		return res.Effects
	}
}

func deliverRefreshRelay(
	e *Engine,
	nowMs int64,
	ops testrelay.RefreshOps,
	machines []*v1.Machine,
	sessions []*v1.RemoteSession,
	devices []*v1.Device,
	next *v1.SessionCursor,
) StepResult {
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          ops.Machines,
			ResponseBytes: testrelay.MarshalListMachinesResp(machines),
		}}}},
	})
	e.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          ops.Sessions,
			ResponseBytes: testrelay.MarshalListSessionsResp(sessions, next),
		}}}},
	})
	_, res := e.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          ops.Devices,
			ResponseBytes: testrelay.MarshalListDevicesResp(devices),
		}}}},
	})
	return res
}

func deliverEventsPageRelay(e *Engine, nowMs int64, opID uint64, events []*v1.StoredEvent, more bool) StepResult {
	_, res := e.HandleEvent(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
			OpId:          opID,
			ResponseBytes: testrelay.MarshalGetEventsResp(events, more),
		}}}},
	})
	return res
}

func startAndConnectWithFixture(t *testing.T, e *Engine, fx *testrelay.Fixture, nowMs int64) (legID uint64, ops testrelay.RefreshOps) {
	t.Helper()
	ids, fs := seedEntropy(20)
	if !e.secEngine.Locked() {
		fx.Bootstrap(dispatchEngine(e), nowMs)
	}
	e.secEngine.SetAuthToken("tok-1", nowMs+7*86_400_000)
	respondSyncRpc := func(effs []*corev1.Effect) {
		for _, eff := range effs {
			if sr := eff.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
				emptyStatesRaw, _ := proto.Marshal(&v1.GetSecurityStatesResponse{HeadEpoch: e.security.HeadEpoch})
				e.HandleEvent(&corev1.Event{
					NowMs: nowMs + 25,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
						RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: sr.OpId, ResponseBytes: emptyStatesRaw},
					}}},
				})
			}
		}
	}
	_, res := e.HandleEvent(&corev1.Event{
		NowMs:      nowMs,
		MonoMs:     1_000,
		RandomIds:  ids,
		UnitFloats: fs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{
				Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START,
			},
		}}},
	})
	respondSyncRpc(res.Effects)
	for _, eff := range res.Effects {
		if os := eff.GetTransport().GetOpenStream(); os != nil {
			legID = os.LegId
		}
	}
	if legID == 0 {
		t.Fatalf("expected OpenStreamEffect on Start")
	}
	_, readyRes := e.HandleEvent(&corev1.Event{
		NowMs: nowMs + 30,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: nowMs + 30},
		}}},
	})
	respondSyncRpc(readyRes.Effects)
	ops = testrelay.MustFindRefreshOps(t, readyRes.Effects)
	return legID, ops
}

func startAndConnect(t *testing.T, e *Engine, nowMs int64) (*testrelay.Fixture, uint64, testrelay.RefreshOps) {
	t.Helper()
	fx := testrelay.New(t, nowMs)
	legID, ops := startAndConnectWithFixture(t, e, fx, nowMs)
	return fx, legID, ops
}

func directActorFrom(t *testing.T, a testrelay.Actor) *directTestActor {
	t.Helper()
	dk, err := mlkem.NewDecapsulationKey768(a.MLKemSeed)
	if err != nil {
		t.Fatal(err)
	}
	d := &directTestActor{
		t:            t,
		id:           a.ID,
		signPriv:     a.Ed,
		xPriv:        a.X,
		xPub:         a.XPub,
		mlkem:        dk,
		mlkemPub:     a.MLKemPub,
		mlkemPubHash: a.MLKemPubHash,
		mldsaSeed:    a.MLDSASeed,
		mldsaPub:     a.MLDSAPub,
		mldsaPubHash: a.MLDSAPubHash,
	}
	copy(d.signPub[:], a.EdPub)
	return d
}

func TestConnectionLifecycleRecoveryAndLiveness(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	_, legID, _ := startAndConnect(t, e, now)

	if e.Connection() != lists.ConnConnected {
		t.Fatalf("expected ConnConnected, got %v", e.Connection())
	}

	// Stale leg close is ignored.
	_, stale := e.HandleEvent(&corev1.Event{
		NowMs: now + 50,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
			StreamClosed: &corev1.StreamClosedEvent{LegId: legID + 99, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_POLICY_VIOLATION, WsCloseCode: 1008},
		}}},
	})
	if e.Connection() != lists.ConnConnected || len(stale.Effects) != 0 {
		t.Fatalf("stale StreamClosed should be ignored, got conn=%v effects=%v", e.Connection(), stale.Effects)
	}

	// Heartbeat calibrates LegLiveness: 1s cadence uses the 15s floor (tolerating
	// transient high-RTT/lossy stalls without closing the client stream).
	hbFrame := &v1.ServerFrame{Kind: &v1.ServerFrame_Heartbeat{Heartbeat: &v1.Heartbeat{}}}
	e.HandleEvent(&corev1.Event{
		NowMs:  now + 1000,
		MonoMs: 2_000,
		Domain: testrelay.RawFrame(legID, hbFrame),
	})
	e.HandleEvent(&corev1.Event{
		NowMs:  now + 2000,
		MonoMs: 3_000,
		Domain: testrelay.RawFrame(legID, hbFrame),
	})
	if got := e.liveness.ThresholdMs(); got != 15_000 {
		t.Fatalf("expected liveness threshold 15000ms, got %d", got)
	}

	// A 10s transient silence must NOT close the stream (old 3s threshold would have closed it).
	lt := e.timers[timerKey{kind: corev1.TimerKind_TIMER_KIND_LIVENESS}]
	_, transientRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 12_000,
		MonoMs: 13_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: lt.id, Kind: lt.kind},
		}}},
	})
	for _, eff := range transientRes.Effects {
		if eff.GetTransport().GetCloseStream() != nil {
			t.Fatalf("client stream closed prematurely after 10s silence")
		}
	}

	// Advance past 15000ms silence -> triggers CloseStreamEffect.
	lt = e.timers[timerKey{kind: corev1.TimerKind_TIMER_KIND_LIVENESS}]
	_, livenessRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 18_500,
		MonoMs: 18_500,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: lt.id, Kind: lt.kind},
		}}},
	})
	var closedLeg, graceTimerID uint64
	for _, eff := range livenessRes.Effects {
		if cs := eff.GetTransport().GetCloseStream(); cs != nil {
			closedLeg = cs.LegId
		}
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_LINK_GRACE && st.Key == "" {
			graceTimerID = st.TimerId
		}
	}
	if closedLeg != legID {
		t.Fatalf("expected CloseStreamEffect for leg %d, got %d", legID, closedLeg)
	}
	if e.Connection() != lists.ConnReconnecting {
		t.Fatalf("expected ConnReconnecting during grace period, got %v", e.Connection())
	}
	if graceTimerID == 0 {
		t.Fatalf("expected LINK_GRACE timer scheduled")
	}

	// Grace timer firing moves ConnReconnecting -> ConnOffline.
	e.HandleEvent(&corev1.Event{
		NowMs:  now + 21_000,
		MonoMs: 21_500,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: graceTimerID, Kind: corev1.TimerKind_TIMER_KIND_LINK_GRACE},
		}}},
	})
	if e.Connection() != lists.ConnOffline {
		t.Fatalf("expected ConnOffline after LinkGrace, got %v", e.Connection())
	}

	// Clock skew on Ready detection (> 300s).
	e2 := NewEngine()
	fx2 := testrelay.New(t, now+500_000)
	fx2.Bootstrap(dispatchEngine(e2), now+500_000)
	e2.secEngine.SetAuthToken("tok-2", now+7*86_400_000)
	ids, fs := seedEntropy(10)
	_, res := e2.HandleEvent(&corev1.Event{
		NowMs:      now + 500_000,
		MonoMs:     1_000,
		RandomIds:  ids,
		UnitFloats: fs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	var leg2 uint64
	for _, eff := range res.Effects {
		if os := eff.GetTransport().GetOpenStream(); os != nil {
			leg2 = os.LegId
		}
	}
	e2.HandleEvent(&corev1.Event{
		NowMs: now + 500_000,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: leg2, ServerTimeMs: now},
		}}},
	})
	if !e2.accountClockSkewed() {
		t.Fatalf("expected ServerTimeMs lag > 300s to set accountClockSkewed")
	}

	// Any non-Ready frame during ConnConnecting promotes to ConnConnected.
	e3 := NewEngine()
	fx3 := testrelay.New(t, now)
	fx3.Bootstrap(dispatchEngine(e3), now)
	e3.running = true
	e3.legID = 7
	e3.w.World.Connection = lists.ConnConnecting
	l3 := linkcore.NewLiveness(1_000)
	e3.liveness = &l3
	e3.HandleEvent(&corev1.Event{
		NowMs:  now,
		MonoMs: 1_500,
		Domain: testrelay.RawFrame(7, &v1.ServerFrame{
			Kind: &v1.ServerFrame_MachineUpdated{
				MachineUpdated: &v1.MachineUpdated{Machine: fx3.MachineWire(fx3.M1, true, 0, nil)},
			},
		}),
	})
	if e3.Connection() != lists.ConnConnected {
		t.Fatalf("expected non-Ready StreamRawFrame during ConnConnecting to promote to ConnConnected, got %v", e3.Connection())
	}

	// PolicyViolation close clears cached auth token via SecurityTokenUpdatedEffect{Cleared: true}.
	e4 := NewEngine()
	e4.running = true
	e4.legID = 8
	e4.cachedToken = "secret-tok"
	e4.secEngine.SetAuthToken("secret-tok", now+3*86_400_000)
	_, pRes := e4.HandleEvent(&corev1.Event{
		NowMs: now + 100,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
			StreamClosed: &corev1.StreamClosedEvent{LegId: 8, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_POLICY_VIOLATION, WsCloseCode: 1008},
		}}},
	})
	var cleared bool
	for _, eff := range pRes.Effects {
		if tu := eff.GetSecurity().GetSecurityTokenUpdated(); tu != nil && tu.Cleared {
			cleared = true
		}
	}
	if !cleared || e4.cachedToken != "" {
		t.Fatalf("expected SecurityTokenUpdatedEffect{Cleared:true} on PolicyViolation stream close, cleared=%v tok=%q", cleared, e4.cachedToken)
	}
}

func TestStreamClosedReasonClassification(t *testing.T) {
	cases := []struct {
		name           string
		ev             *corev1.StreamClosedEvent
		wantReason     world.Reason
		wantForceLogin bool
	}{
		{
			name:           "unspecified_defaults_to_disconnected",
			ev:             &corev1.StreamClosedEvent{LegId: 1},
			wantReason:     world.Reason{Kind: world.ReasonDisconnectedFromServer},
			wantForceLogin: false,
		},
		{
			name:           "disconnected_normal_close",
			ev:             &corev1.StreamClosedEvent{LegId: 1, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_DISCONNECTED, WsCloseCode: 1000},
			wantReason:     world.Reason{Kind: world.ReasonDisconnectedFromServer},
			wantForceLogin: false,
		},
		{
			name:           "policy_violation_enum_forces_relogin",
			ev:             &corev1.StreamClosedEvent{LegId: 1, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_POLICY_VIOLATION},
			wantReason:     world.Reason{Kind: world.ReasonDeviceUnrecognized},
			wantForceLogin: true,
		},
		{
			name:           "ws_close_1008_without_enum_forces_relogin",
			ev:             &corev1.StreamClosedEvent{LegId: 1, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_DISCONNECTED, WsCloseCode: 1008},
			wantReason:     world.Reason{Kind: world.ReasonDeviceUnrecognized},
			wantForceLogin: true,
		},
		{
			name:           "timeout",
			ev:             &corev1.StreamClosedEvent{LegId: 1, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_TIMEOUT},
			wantReason:     world.Reason{Kind: world.ReasonConnectionTimedOutReconnecting},
			wantForceLogin: false,
		},
		{
			name:           "unresolved_host",
			ev:             &corev1.StreamClosedEvent{LegId: 1, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_UNRESOLVED_HOST},
			wantReason:     world.Reason{Kind: world.ReasonNoServer},
			wantForceLogin: false,
		},
		{
			name:           "backlog_overflow",
			ev:             &corev1.StreamClosedEvent{LegId: 1, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_BACKLOG_OVERFLOW},
			wantReason:     world.Reason{Kind: world.ReasonPushBacklogReconnecting},
			wantForceLogin: false,
		},
		{
			name:           "transport_error_hides_diagnostic_detail",
			ev:             &corev1.StreamClosedEvent{LegId: 1, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_TRANSPORT_ERROR},
			wantReason:     world.Reason{Kind: world.ReasonDisconnectedFromServer},
			wantForceLogin: false,
		},
	}

	now := int64(1_700_000_000_000)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := NewEngine()
			e.running = true
			e.networkAvailable = true
			e.legID = 1
			e.cachedToken = "tok-active"
			e.secEngine.SetAuthToken("tok-active", now+3*86_400_000)

			_, res := e.HandleEvent(&corev1.Event{
				NowMs:  now + 100,
				MonoMs: 1_100,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
					StreamClosed: tc.ev,
				}}},
			})
			if e.w.ConnectionReason != tc.wantReason {
				t.Fatalf("ConnectionReason = %+v, want %+v", e.w.ConnectionReason, tc.wantReason)
			}
			if e.forceLogin != tc.wantForceLogin {
				t.Fatalf("forceLogin = %v, want %v", e.forceLogin, tc.wantForceLogin)
			}
			var cleared bool
			for _, eff := range res.Effects {
				if tu := eff.GetSecurity().GetSecurityTokenUpdated(); tu != nil && tu.Cleared {
					cleared = true
				}
			}
			if cleared != tc.wantForceLogin {
				t.Fatalf("token cleared = %v, want %v", cleared, tc.wantForceLogin)
			}
		})
	}
}

func TestForceLoginSemantics(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	actor := newSyncTestActor(t, 41)
	e.HandleEvent(&corev1.Event{
		NowMs: now,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{Account: actor.id, DeviceId: actor.id, Server: "https://relay.example.com"},
		}}},
	})
	ids, fs := seedEntropy(10)
	_, startRes := e.HandleEvent(&corev1.Event{
		NowMs:      now,
		MonoMs:     1_000,
		RandomIds:  ids,
		UnitFloats: fs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	var bootOp uint64
	for _, eff := range startRes.Effects {
		if st := eff.GetSecurity().GetSecurityStorage(); st != nil && st.Op == corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP {
			bootOp = st.OpId
		}
	}
	if bootOp == 0 {
		t.Fatalf("expected cold START to read warm token via READ_BOOTSTRAP (forceLogin=false)")
	}

	_, tokRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 10,
		MonoMs: 1_010,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
			SecurityStorageResult: &corev1.SecurityStorageResultEvent{
				OpId:                bootOp,
				LoginToken:          "tok-stale",
				LoginTokenExpiresMs: now + 3*86_400_000,
			},
		}}},
	})
	var legID uint64
	for _, eff := range tokRes.Effects {
		if os := eff.GetTransport().GetOpenStream(); os != nil {
			legID = os.LegId
		}
	}
	if legID == 0 {
		t.Fatalf("expected OpenStreamEffect")
	}

	_, pvRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 20,
		MonoMs: 1_020,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
			StreamClosed: &corev1.StreamClosedEvent{LegId: legID, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_POLICY_VIOLATION, WsCloseCode: 1008},
		}}},
	})
	var chalOp uint64
	var reconnectTimer uint64
	var reconnectDelay int64
	for _, eff := range pvRes.Effects {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE {
			chalOp = r.OpId
		}
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_RECONNECT {
			reconnectTimer = st.TimerId
			reconnectDelay = st.DelayMs
		}
	}
	if chalOp == 0 && reconnectTimer != 0 {
		_, timerRes := e.HandleEvent(&corev1.Event{
			NowMs:  now + 20 + reconnectDelay,
			MonoMs: 1_020 + reconnectDelay,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{
					TimerId: reconnectTimer,
					Kind:    corev1.TimerKind_TIMER_KIND_RECONNECT,
				},
			}}},
		})
		for _, eff := range timerRes.Effects {
			if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE {
				chalOp = r.OpId
			}
		}
	}
	if chalOp == 0 || !e.forceLogin {
		t.Fatalf("expected PolicyViolation reconnect to force fresh login (GET_CHALLENGE), got chalOp=%d forceLogin=%v", chalOp, e.forceLogin)
	}

	_, chalRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 30,
		MonoMs: 1_030,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          chalOp,
				ResponseBytes: testrelay.MarshalStd(&v1.GetChallengeResponse{Challenge: bytes.Repeat([]byte{0x21}, 32)}),
			},
		}}},
	})
	var signEff *corev1.SecurityKeySignEffect
	for _, eff := range chalRes.Effects {
		if ks := eff.GetSecurity().GetSecurityKeySign(); ks != nil {
			signEff = ks
		}
	}
	if signEff == nil {
		t.Fatalf("expected SecurityKeySignEffect after GET_CHALLENGE")
	}
	_, signRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 31,
		MonoMs: 1_031,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{
			SecurityKeySigned: &corev1.SecurityKeySignedEvent{OpId: signEff.OpId, Signature: ed25519.Sign(actor.ed, signEff.Message)},
		}}},
	})
	loginRpc := testrelay.FindRelayRpc(signRes.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN)
	if loginRpc == nil {
		t.Fatalf("expected LOGIN RelayRpc after sign")
	}
	_, retryTokRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 32,
		MonoMs: 1_032,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          loginRpc.OpId,
				ResponseBytes: testrelay.MarshalStd(&v1.LoginResponse{Token: "tok-fresh", ExpiresMs: now + 7*86_400_000}),
			},
		}}},
	})
	var leg2 uint64
	for _, eff := range retryTokRes.Effects {
		if os := eff.GetTransport().GetOpenStream(); os != nil {
			leg2 = os.LegId
		}
	}
	if leg2 == 0 {
		t.Fatalf("expected OpenStreamEffect after forced login")
	}
	if e.forceLogin {
		t.Fatalf("expected forceLogin cleared after login succeeded")
	}
}

func TestPaginationAndPushRemovalRaces(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	fx, legID, listsOps := startAndConnect(t, e, now)

	// Initial seed: m1, m2, plus s_live, s_page2, s_gone.
	deliverRefreshRelay(e, now+40, listsOps,
		[]*v1.Machine{
			fx.MachineWire(fx.M1, true, 0, nil),
			fx.MachineWire(fx.M2, true, 0, nil),
		},
		[]*v1.RemoteSession{
			fx.SessionWire("s_live", fx.M1, 0, now, 0, nil, nil),
			fx.SessionWire("s_page2", fx.M1, 0, 500, 500, nil, nil),
			fx.SessionWire("s_gone", fx.M1, 0, 900, 900, nil, nil),
		},
		[]*v1.Device{
			fx.DeviceWire(fx.Client.ID, v1.DeviceKind_DEVICE_KIND_CLIENT, 0, 0, 1, &v1.DeviceMeta{Name: "initial-name"}),
			fx.DeviceWire("d_removed", v1.DeviceKind_DEVICE_KIND_CLIENT, 0, 0, 1, nil),
		},
		&v1.SessionCursor{EndedMs: 400, SessionId: "c"},
	)

	// Request page 2, then trigger a newer Refresh BEFORE page 2 responds.
	pageRes := e.Run(func(ctx *StepContext) {
		e.RequestMoreSessions(ctx)
	})
	pageRpc := testrelay.FindRelayRpc(pageRes.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS)
	if pageRpc == nil {
		t.Fatalf("expected LIST_REMOTE_SESSIONS RelayRpc for page 2")
	}

	refreshRes := e.Run(func(ctx *StepContext) {
		e.startRefresh(ctx)
	})
	refreshOps := testrelay.MustFindRefreshOps(t, refreshRes.Effects)

	// While refresh is in flight:
	// 1. m2 is pushed online=false, then restored online=true.
	// 2. s_pushed arrives on stream.
	// 3. m3 is added and then immediately removed (removedPushes).
	e.HandleEvent(&corev1.Event{
		NowMs: now + 60,
		Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
			Kind: &v1.ServerFrame_MachineUpdated{MachineUpdated: &v1.MachineUpdated{Machine: fx.MachineWire(fx.M2, false, 0, nil)}},
		}),
	})
	e.HandleEvent(&corev1.Event{
		NowMs: now + 65,
		Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
			Kind: &v1.ServerFrame_SessionUpdated{SessionUpdated: &v1.SessionUpdated{Session: fx.SessionWire("s_pushed", fx.M1, 0, now+65, 0, nil, nil)}},
		}),
	})
	e.HandleEvent(&corev1.Event{
		NowMs: now + 70,
		Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
			Kind: &v1.ServerFrame_MachineRemoved{MachineRemoved: &v1.MachineRemoved{MachineId: fx.M3}},
		}),
	})
	e.HandleEvent(&corev1.Event{
		NowMs: now + 72,
		Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
			Kind: &v1.ServerFrame_DeviceUpdated{DeviceUpdated: &v1.DeviceUpdated{Device: fx.DeviceWire("d_pushed", v1.DeviceKind_DEVICE_KIND_MACHINE, 0, 0, 1, nil)}},
		}),
	})
	e.HandleEvent(&corev1.Event{
		NowMs: now + 74,
		Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
			Kind: &v1.ServerFrame_DeviceUpdated{DeviceUpdated: &v1.DeviceUpdated{Device: fx.DeviceWire(fx.Client.ID, v1.DeviceKind_DEVICE_KIND_CLIENT, 0, 0, 2, &v1.DeviceMeta{Name: "live-name"})}},
		}),
	})
	e.HandleEvent(&corev1.Event{
		NowMs: now + 76,
		Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
			Kind: &v1.ServerFrame_DeviceRemoved{DeviceRemoved: &v1.DeviceRemoved{DeviceId: "d_removed"}},
		}),
	})

	// Server's stale snapshot returns: contains m1, m3(stale!), omits m2, s_pushed, and d_pushed, next=EndedMs:700.
	// So s_page2 (500 < 700) is past cursor (kept in memory, unlisted), s_gone (900 > 700) was deleted (unlisted/removed).
	dListed := fx.Machines[3].ID
	listsRes := deliverRefreshRelay(e, now+80, refreshOps,
		[]*v1.Machine{
			fx.MachineWire(fx.M1, true, 0, nil),
			fx.MachineWire(fx.M3, true, 0, nil), // pushed removed! must NOT resurrect
		},
		[]*v1.RemoteSession{
			fx.SessionWire("s_live", fx.M1, 0, now, 0, nil, nil),
		},
		[]*v1.Device{
			fx.DeviceWire(fx.Client.ID, v1.DeviceKind_DEVICE_KIND_CLIENT, 0, 0, 1, &v1.DeviceMeta{Name: "stale-name"}),
			fx.DeviceWire("d_removed", v1.DeviceKind_DEVICE_KIND_CLIENT, 0, 0, 1, nil), // pushed removed! must NOT resurrect
			fx.DeviceWire(dListed, v1.DeviceKind_DEVICE_KIND_MACHINE, 0, 0, 1, nil),
		},
		&v1.SessionCursor{EndedMs: 700, SessionId: "z"},
	)

	if e.MachineEntry(fx.M2) == nil {
		t.Fatalf("pushed machine m2 should survive ListsFetched omission")
	}
	if e.MachineEntry(fx.M3) != nil {
		t.Fatalf("removed machine m3 must not be resurrected by stale ListsFetched")
	}
	if e.devices["d_pushed"] == nil {
		t.Fatalf("pushed device d_pushed should survive ListsFetched omission")
	}
	if got := e.devices[fx.Client.ID]; got == nil || got.MetaRev != 2 || got.Meta.GetName() != "live-name" {
		t.Fatalf("live-pushed device d_keep metadata should beat stale ListsFetched, got %+v", got)
	}
	if e.devices["d_removed"] != nil {
		t.Fatalf("removed device d_removed must not be resurrected by stale ListsFetched")
	}
	if e.devices[dListed] == nil {
		t.Fatalf("expected d_listed from ListsFetched")
	}
	if e.SessionEntry("s_pushed") == nil {
		t.Fatalf("pushed session s_pushed should survive ListsFetched omission")
	}
	if e.SessionEntry("s_page2") == nil {
		t.Fatalf("past-cursor session s_page2 should stay held")
	}
	var unlistedGone bool
	for _, eff := range listsRes.Effects {
		if cd := eff.GetStorage().GetCacheDelete(); cd != nil && cd.GetUnlistSessionId() == "s_gone" {
			unlistedGone = true
		}
	}
	if !unlistedGone {
		t.Fatalf("expected s_gone (ended before cursor) to emit UnlistSessionId")
	}

	// DeviceUpdated arriving while FetchDevices (opId != 0) is in flight must also survive.
	devRes := e.Run(func(ctx *StepContext) {
		e.startRefreshDevices(ctx, true)
	})
	devRpc := testrelay.FindRelayRpc(devRes.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES)
	if devRpc == nil {
		t.Fatalf("expected LIST_DEVICES RelayRpc")
	}
	e.HandleEvent(&corev1.Event{
		NowMs: now + 82,
		Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
			Kind: &v1.ServerFrame_DeviceUpdated{DeviceUpdated: &v1.DeviceUpdated{Device: fx.DeviceWire("d_dev_pushed", v1.DeviceKind_DEVICE_KIND_MACHINE, 0, 0, 1, nil)}},
		}),
	})
	e.HandleEvent(&corev1.Event{
		NowMs: now + 84,
		Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
			Kind: &v1.ServerFrame_DeviceUpdated{DeviceUpdated: &v1.DeviceUpdated{Device: fx.DeviceWire("d_dev_bounce", v1.DeviceKind_DEVICE_KIND_CLIENT, 0, 0, 1, nil)}},
		}),
	})
	e.HandleEvent(&corev1.Event{
		NowMs: now + 86,
		Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
			Kind: &v1.ServerFrame_DeviceRemoved{DeviceRemoved: &v1.DeviceRemoved{DeviceId: "d_dev_bounce"}},
		}),
	})
	e.HandleEvent(&corev1.Event{
		NowMs: now + 88,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: devRpc.OpId,
				ResponseBytes: testrelay.MarshalListDevicesResp([]*v1.Device{
					fx.DeviceWire(fx.M2, v1.DeviceKind_DEVICE_KIND_MACHINE, 0, 0, 1, nil),
					fx.DeviceWire("d_dev_bounce", v1.DeviceKind_DEVICE_KIND_CLIENT, 0, 0, 1, nil),
				}),
			},
		}}},
	})
	if e.devices["d_dev_pushed"] == nil {
		t.Fatalf("pushed device d_dev_pushed should survive in-flight FetchDevices response")
	}
	if e.devices[fx.M2] == nil {
		t.Fatalf("expected d_dev_listed from DevicesFetched")
	}
	if e.devices["d_dev_bounce"] != nil {
		t.Fatalf("updated-then-removed device d_dev_bounce must stay removed after DevicesFetched")
	}

	// Old page 2 arrives AFTER refresh bumped listingGen -> must be ignored.
	e.HandleEvent(&corev1.Event{
		NowMs: now + 90,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: pageRpc.OpId,
				ResponseBytes: testrelay.MarshalListSessionsResp([]*v1.RemoteSession{
					fx.SessionWire("s_stale_page2", fx.M1, 0, 0, 100, nil, nil),
				}, nil),
			},
		}}},
	})
	if e.SessionEntry("s_stale_page2") != nil {
		t.Fatalf("stale SessionsPageFetched from prior listingGen must be discarded")
	}
}

func TestEventsTailFirstGapFillBrokenCacheAndLRU(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	fx, legID, listsOps := startAndConnect(t, e, now)

	// Session with 1200 events (exceeds EventsPageLimit = 500).
	deliverRefreshRelay(e, now+40, listsOps,
		[]*v1.Machine{fx.MachineWire(fx.M1, true, 0, nil)},
		[]*v1.RemoteSession{fx.SessionWire("s1", fx.M1, 1200, 0, 0, &v1.Session{Id: "s1", Status: v1.SessionStatus_SESSION_STATUS_RUNNING}, nil)},
		nil, nil,
	)

	// Watch s1 -> triggers CacheReadEvents(newest=true).
	_, wRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 50,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true}}}},
	})
	var cacheOp uint64
	for _, eff := range wRes.Effects {
		if cr := eff.GetStorage().GetCacheRead(); cr != nil && cr.GetEvents() != nil {
			cacheOp = cr.GetEvents().OpId
		}
	}
	if cacheOp == 0 {
		t.Fatalf("expected CacheReadEvents on SessionWatch(true)")
	}

	// Corrupt cache -> atomic DropEventsSessionId + starts tail-first fetch (afterSeq = 1200 - 500 = 700).
	_, cRes := e.HandleEvent(&corev1.Event{
		NowMs: now + 60,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{
				OpId:      cacheOp,
				SessionId: "s1",
				Error:     "corrupt cache",
			},
		}}},
	})
	var dropped bool
	for _, eff := range cRes.Effects {
		if cd := eff.GetStorage().GetCacheDelete(); cd != nil && cd.GetDropEventsSessionId() == "s1" {
			dropped = true
		}
	}
	fetchOp, fetchAfter := testrelay.FindGetEventsOp(cRes.Effects, "")
	if !dropped {
		t.Fatalf("expected DropEventsSessionId on broken cache")
	}
	if fetchOp == 0 || fetchAfter != 700 {
		t.Fatalf("expected tail-first GetEvents afterSeq=700, got op=%d after=%d", fetchOp, fetchAfter)
	}

	// Tail page arrives (701..1200). Must be buffered in pending and next RPC drains prefix from 0!
	tailEvents := make([]*v1.StoredEvent, 0, 500)
	for seq := uint64(701); seq <= 1199; seq++ {
		tailEvents = append(tailEvents, fx.StoredEventWire("s1", seq, nil))
	}
	tailEvents = append(tailEvents, fx.StoredEventWire("s1", 1200, &v1.Event{
		Seq:       1200,
		SessionId: "s1",
		Kind: &v1.Event_ApprovalRequested{
			ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "ap-tail", ToolName: "bash"},
		},
	}))
	tailRes := deliverEventsPageRelay(e, now+70, fetchOp, tailEvents, false)
	buf := e.Buffer("s1")
	if buf.PrefixLen() != 0 || buf.PendingCount() != 500 {
		t.Fatalf("expected tail buffered in pending (prefix=0, pending=500), got prefix=%d pending=%d", buf.PrefixLen(), buf.PendingCount())
	}

	// Prefix page 1 (1..500) then 2 (501..700) drains gaps seamlessly into contiguous 1200!
	prefixOp, prefixAfter := testrelay.FindGetEventsOp(tailRes.Effects, "")
	if prefixOp == 0 || prefixAfter != 0 {
		t.Fatalf("expected prefix drain GetEvents(afterSeq=0), got op=%d after=%d", prefixOp, prefixAfter)
	}
	p1 := make([]*v1.StoredEvent, 0, 500)
	for seq := uint64(1); seq <= 500; seq++ {
		p1 = append(p1, fx.StoredEventWire("s1", seq, nil))
	}
	p1Res := deliverEventsPageRelay(e, now+80, prefixOp, p1, true)
	p2Op, p2After := testrelay.FindGetEventsOp(p1Res.Effects, "")
	if p2Op == 0 || p2After != 500 {
		t.Fatalf("expected second prefix drain GetEvents(afterSeq=500), got op=%d after=%d", p2Op, p2After)
	}
	p2 := make([]*v1.StoredEvent, 0, 200)
	for seq := uint64(501); seq <= 700; seq++ {
		p2 = append(p2, fx.StoredEventWire("s1", seq, nil))
	}
	deliverEventsPageRelay(e, now+90, p2Op, p2, false)
	if buf.PrefixLen() != 1200 || buf.PendingCount() != 0 || !buf.IsLoaded() {
		t.Fatalf("expected contiguous 1200 loaded events, got prefix=%d pending=%d loaded=%v", buf.PrefixLen(), buf.PendingCount(), buf.IsLoaded())
	}
	if !e.SessionEntry("s1").Pending.HasApproval || e.SessionEntry("s1").Pending.ApprovalID != "ap-tail" {
		t.Fatalf("expected approval projection ap-tail after draining, got %+v", e.SessionEntry("s1").Pending)
	}
	// Once drained, an out-of-order live event (1202 before 1201) must not
	// switch the display back to a one-event tail.
	buf.pending[1202] = &v1.Event{Seq: 1202}
	if shown := buf.ShownEvents(); len(shown) != 1200 {
		t.Fatalf("display collapsed to %d events after an out-of-order live event", len(shown))
	}
	delete(buf.pending, 1202)

	// Verify LRU protection while watched vs eviction when unwatched past 60s idle.
	e.Run(func(ctx *StepContext) {
		e.advanceClocks(now+70_100, 75_000, nil)
		e.trimHistory(ctx)
	})
	if e.Buffer("s1") == nil {
		t.Fatalf("watched session buffer must survive idle trim")
	}
	e.HandleEvent(&corev1.Event{
		NowMs:  now + 70_200,
		MonoMs: 75_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: false}}}},
	})
	if e.Buffer("s1") == nil {
		t.Fatalf("freshly unwatched session buffer must remain within 60s window")
	}
	e.Run(func(ctx *StepContext) {
		e.advanceClocks(now+131_000, 136_000, nil)
		e.trimHistory(ctx)
	})
	if e.Buffer("s1") != nil {
		t.Fatalf("unwatched idle session buffer past 60s should be evicted")
	}
	_ = legID
}

func startDemoConnected(e *Engine, nowMs, monoMs int64) {
	_, res := e.HandleEvent(&corev1.Event{
		NowMs:  nowMs,
		MonoMs: monoMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START}}}},
	})
	if legID := testrelay.FindOpenStreamLeg(res.Effects); legID != 0 {
		e.HandleEvent(&corev1.Event{
			NowMs:  nowMs + 5,
			MonoMs: monoMs + 5,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: nowMs + 5}}}},
		})
	}
}

func TestLivePollingLifecycle(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	ids, fs := seedEntropy(20)
	e.HandleEvent(&corev1.Event{
		NowMs:      now,
		MonoMs:     1_000,
		RandomIds:  ids,
		UnitFloats: fs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "c1",
					AuthorityDeviceId: "c1",
					LeaseEndMs:        now + 86_400_000,
					TrustedMachineIds: []string{"m1"},
				},
				Machines: []*corev1.DemoMachine{{MachineId: "m1", Online: true}},
				Sessions: []*corev1.DemoSession{{
					SessionId: "s1",
					MachineId: "m1",
					RawMeta:   testrelay.MustRaw(&v1.Session{Id: "s1", Status: v1.SessionStatus_SESSION_STATUS_RUNNING}),
				}},
			},
		}}},
	})
	startDemoConnected(e, now+10, 1_010)

	_, watchRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 50,
		MonoMs: 1_100,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true}}}},
	})
	var pollReq, pollAtt string
	for _, eff := range watchRes.Effects {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.SessionId == "s1" {
			pollReq = dc.RequestId
			pollAtt = dc.AttemptId
			if dc.RouteHint != corev1.CommandRouteHint_COMMAND_ROUTE_HINT_READ {
				t.Fatalf("expected READ route hint for GetLiveSnapshot, got %v", dc.RouteHint)
			}
		}
	}
	if pollReq == "" {
		t.Fatalf("expected immediate GetLiveSnapshot dispatch on Watch(true)")
	}

	// Poll outcome updates checkpoint + schedules 5s timer.
	_, outRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 60,
		MonoMs: 1_200,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:         pollReq,
				AttemptId:         pollAtt,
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
					Kind: &v1.CommandResult_LiveSnapshot{
						LiveSnapshot: &v1.LiveSnapshot{
							Running: true,
							Actions: []*v1.Event{
								{Seq: 5, Kind: &v1.Event_QuestionAsked{QuestionAsked: &v1.QuestionAsked{QuestionId: "q1"}}},
							},
						},
					},
				}),
			},
		}}},
	})
	if !e.SessionEntry("s1").Pending.HasQuestion || !e.World().World.Sessions[0].Pending.HasQuestion {
		t.Fatalf("expected Question pending from live snapshot in the world")
	}
	var hasLiveTimer bool
	for _, eff := range outRes.Effects {
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_LIVE_POLL && st.DelayMs == LivePollIntervalMs {
			hasLiveTimer = true
		}
	}
	if !hasLiveTimer {
		t.Fatalf("expected 5s LIVE_POLL timer scheduled after poll")
	}

	// Machine going offline cancels LIVE_POLL timer.
	_, offRes := e.HandleEvent(&corev1.Event{
		NowMs: now + 70,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: []*corev1.DemoMachine{{MachineId: "m1", Online: false}},
			},
		}}},
	})
	var canceled bool
	for _, eff := range offRes.Effects {
		if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Kind == corev1.TimerKind_TIMER_KIND_LIVE_POLL && ct.Key == "s1" {
			canceled = true
		}
	}
	if !canceled {
		t.Fatalf("expected CancelTimer(LIVE_POLL) when machine goes offline")
	}
}

func TestPrefsCASLoopConflictIdempotencyAndMaxAttempts(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	fx, _, listsOps := startAndConnect(t, e, now)
	deliverRefreshRelay(e, now+40, listsOps, nil, nil, nil, nil)

	// Enqueue Pin -> GET_ACCOUNT_PREFS.
	res := e.Run(func(ctx *StepContext) {
		e.EnqueuePrefsOp(ctx, &lists.FullPrefsOp{Kind: lists.PrefsOpPin, Path: "/work/a"}, false, "")
	})
	getRpc := testrelay.FindRelayRpc(res.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS)
	if getRpc == nil {
		t.Fatalf("expected GET_ACCOUNT_PREFS RelayRpc")
	}
	getOp := getRpc.OpId

	// Simulate CAS conflict 4 times, then idempotent recent_ops hit on 5th GET!
	var recordedOpID string
	for attempt := 0; attempt < 4; attempt++ {
		_, getRes := e.HandleEvent(&corev1.Event{
			NowMs: now + int64(50+attempt*10),
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{
					OpId:          getOp,
					ResponseBytes: testrelay.MarshalGetPrefsResp(fx.PrefsWire(uint64(attempt+1), &v1.ProjectPrefs{Schema: 1})),
				},
			}}},
		})
		pumped := fx.Pump(dispatchEngine(e), now+int64(52+attempt*10), getRes.Effects)
		putRpc := testrelay.FindRelayRpc(pumped, corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_ACCOUNT_PREFS)
		if putRpc == nil {
			t.Fatalf("expected PUT_ACCOUNT_PREFS RelayRpc on attempt %d", attempt)
		}
		var putReq v1.PutAccountPrefsRequest
		_ = proto.Unmarshal(putRpc.RequestBytes, &putReq)
		if putReq.Envelope != nil {
			var nextPrefs v1.ProjectPrefs
			_ = proto.Unmarshal(fx.OpenEnvelope(putReq.Envelope), &nextPrefs)
			if len(nextPrefs.RecentOps) > 0 {
				recordedOpID = nextPrefs.RecentOps[len(nextPrefs.RecentOps)-1]
			}
		}
		_, putRes := e.HandleEvent(&corev1.Event{
			NowMs: now + int64(55+attempt*10),
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{
					OpId:          putRpc.OpId,
					ResponseBytes: testrelay.MarshalPutPrefsResp(false, nil),
				},
			}}},
		})
		nextGet := testrelay.FindRelayRpc(putRes.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS)
		if nextGet == nil {
			t.Fatalf("expected CAS retry GET_ACCOUNT_PREFS on attempt %d", attempt)
		}
		getOp = nextGet.OpId
	}

	// 5th GET finds our opID already in RecentOps -> idempotent completion!
	e.HandleEvent(&corev1.Event{
		NowMs: now + 100,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: getOp,
				ResponseBytes: testrelay.MarshalGetPrefsResp(fx.PrefsWire(5, &v1.ProjectPrefs{
					Schema:    1,
					Pinned:    []*v1.ProjectPref{{Path: "/work/a"}},
					RecentOps: []string{recordedOpID},
				})),
			},
		}}},
	})
	if len(e.prefsQueue) != 0 || e.prefs.Revision != 5 || !e.w.ProjectChangedElsewhere {
		t.Fatalf("expected idempotent CAS completion with changedElsewhere=true, queue=%d rev=%d", len(e.prefsQueue), e.prefs.Revision)
	}
}

func TestCommandLifecycleFrozenRetryAndObservedActions(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	ids, fs := seedEntropy(20)
	e.HandleEvent(&corev1.Event{
		NowMs:      now,
		MonoMs:     1_000,
		RandomIds:  ids,
		UnitFloats: fs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "c1",
					AuthorityDeviceId: "c1",
					LeaseEndMs:        now + 86_400_000,
					TrustedMachineIds: []string{"m1"},
				},
				Machines: []*corev1.DemoMachine{{
					MachineId: "m1",
					Online:    true,
					RawMeta: testrelay.MustRaw(&v1.MachineMeta{
						Hostname:        "Dev",
						ProtocolVersion: PeerVersion,
						Capabilities:    &v1.MachineCapabilities{FileUpload: true},
					}),
				}},
				Sessions: []*corev1.DemoSession{{
					SessionId: "s1",
					MachineId: "m1",
					LastSeq:   10,
					RawCheckpoint: testrelay.MustRaw(&v1.LiveSnapshot{
						Actions: []*v1.Event{
							{Seq: 10, SessionId: "s1", Kind: &v1.Event_ApprovalRequested{ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "ap-10"}}},
						},
					}),
				}},
			},
		}}},
	})
	startDemoConnected(e, now+10, 1_010)

	// Stale observed action rejected preflight.
	staleRes := e.Run(func(ctx *StepContext) {
		e.SubmitCommand(ctx, SubmitCommandParams{
			MachineID: "m1",
			SessionID: "s1",
			Command: &v1.Command{
				Kind: &v1.Command_ResolveApproval{
					ResolveApproval: &v1.ResolveApprovalRequest{ApprovalId: "wrong-id", ObservedEventSeq: 10},
				},
			},
		})
	})
	if len(staleRes.Settled) != 1 || staleRes.Settled[0].Category != outcome.NotSent {
		t.Fatalf("expected NotSent preflight rejection on stale approval action, got %+v", staleRes.Settled)
	}

	// Submit CreateSession on SlotKey -> transport failure leaves it Unknown & frozen.
	subRes := e.Run(func(ctx *StepContext) {
		e.SubmitCommand(ctx, SubmitCommandParams{
			SlotKey:   "create_session:/proj",
			MachineID: "m1",
			Command: &v1.Command{
				Kind: &v1.Command_CreateSession{
					CreateSession: &v1.CreateSessionRequest{
						Cwd:  "/proj",
						Mode: v1.ApprovalMode_APPROVAL_MODE_AUTO,
					},
				},
			},
		})
	})
	dc1 := subRes.Effects[0].GetTransport().GetDispatchCommand()
	if dc1 == nil || dc1.RetryOfUnknown {
		t.Fatalf("expected initial DispatchCommandEffect")
	}
	var decoded v1.Command
	if err := proto.Unmarshal(dc1.CommandBytes, &decoded); err != nil || decoded.GetCreateSession().GetMode() != v1.ApprovalMode_APPROVAL_MODE_AUTO {
		t.Fatalf("expected ApprovalMode AUTO serialized inside command bytes, got %+v", &decoded)
	}

	// Transport fails after 4 attempts exhaustion (non-retryable code "permission_denied" or exhausted deadline).
	_, outUnknown := e.HandleEvent(&corev1.Event{
		NowMs: now + 100,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:    dc1.RequestId,
				AttemptId:    dc1.AttemptId,
				Source:       corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
				Signed:       true,
				HashesMatch:  false, // failed integrity binding -> must stay Unknown!
				AttemptBound: true,
			},
		}}},
	})
	if len(outUnknown.Settled) != 1 || outUnknown.Settled[0].Category != outcome.Unknown || !outUnknown.Settled[0].Frozen {
		t.Fatalf("expected Unknown + Frozen when daemon hashes do not match, got %+v", outUnknown.Settled)
	}

	// Retry same slot MUST preserve exact RequestId, DeadlineMs, CommandBytes and set RetryOfUnknown=true!
	retryRes := e.Run(func(ctx *StepContext) {
		e.advanceClocks(now+5_000, 0, nil)
		e.SubmitCommand(ctx, SubmitCommandParams{
			SlotKey:   "create_session:/proj",
			MachineID: "m1",
			Command:   &v1.Command{Kind: &v1.Command_CreateSession{CreateSession: &v1.CreateSessionRequest{Cwd: "/different"}}},
		})
	})
	dc2 := retryRes.Effects[0].GetTransport().GetDispatchCommand()
	if dc2 == nil || dc2.RequestId != dc1.RequestId || dc2.DeadlineMs != dc1.DeadlineMs || !dc2.RetryOfUnknown {
		t.Fatalf("retry of frozen command must preserve RequestId/DeadlineMs/bytes and set RetryOfUnknown, got %+v vs %+v", dc2, dc1)
	}

	// Valid executed outcome unfreezes slot!
	_, outOk := e.HandleEvent(&corev1.Event{
		NowMs: now + 5_100,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:         dc2.RequestId,
				AttemptId:         dc2.AttemptId,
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
					Kind: &v1.CommandResult_CreateSession{
						CreateSession: &v1.CreateSessionResponse{Session: &v1.Session{Id: "new-s1"}},
					},
				}),
			},
		}}},
	})
	if len(outOk.Settled) != 1 || outOk.Settled[0].Category != outcome.Executed || outOk.Settled[0].Frozen {
		t.Fatalf("expected Executed settled and unfrozen, got %+v", outOk.Settled)
	}
}

func TestSyncStateAndSessionDataTransitionViews(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	fx, preRecEvent := testrelay.NewWithRecovery(t, now)
	_, listsOps := startAndConnectWithFixture(t, e, fx, now)

	listsRes := deliverRefreshRelay(e, now+40, listsOps,
		[]*v1.Machine{
			fx.MachineWire(fx.M1, true, now+35, &v1.MachineMeta{
				Hostname:        "MacStudio",
				ProtocolVersion: PeerVersion - 1,
			}),
		},
		[]*v1.RemoteSession{
			fx.SessionWire("s1", fx.M1, 3, now+30, 0, &v1.Session{
				Id:        "s1",
				Cwd:       "/work/app",
				Agent:     v1.Agent_AGENT_CODEX,
				Status:    v1.SessionStatus_SESSION_STATUS_RUNNING,
				Title:     "Transition check",
				CreatedAt: &timestamppb.Timestamp{Seconds: now / 1000},
			}, &v1.LiveSnapshot{
				Running: true,
				Actions: []*v1.Event{
					{Seq: 3, SessionId: "s1", Kind: &v1.Event_QuestionAsked{QuestionAsked: &v1.QuestionAsked{QuestionId: "q-live"}}},
				},
			}),
		},
		[]*v1.Device{
			fx.DeviceWire(fx.Client.ID, v1.DeviceKind_DEVICE_KIND_CLIENT, now-100_000, 0, 1, &v1.DeviceMeta{Name: "MainPhone", Platform: "Android"}),
			fx.DeviceWire(fx.M1, v1.DeviceKind_DEVICE_KIND_MACHINE, now-200_000, 0, 1, &v1.DeviceMeta{Name: "MacStudio"}),
		},
		&v1.SessionCursor{EndedMs: now - 10_000, SessionId: "s0"},
	)
	targets := listsRes.Dirty.ScreenTargets()
	if !slices.Contains(targets, corev1.ScreenTarget_SCREEN_TARGET_HOME) || !slices.Contains(targets, corev1.ScreenTarget_SCREEN_TARGET_CONNECTION) {
		t.Fatalf("expected Home and Connection render targets on ListsFetched, got %v", targets)
	}

	sv := e.BuildSyncState(SyncStateOpts{IncludeDevices: true})
	if sv.Connection != corev1.ConnState_CONN_STATE_CONNECTED || !sv.LivePushConnected || !sv.IsManager || !e.World().World.HasMoreSessions {
		t.Fatalf("unexpected SyncState header: conn=%v live=%v mgr=%v more=%v", sv.Connection, sv.LivePushConnected, sv.IsManager, e.World().World.HasMoreSessions)
	}
	if len(e.World().World.Machines) != 1 || !e.machines[fx.M1].DaemonOutOfDate || !e.machines[fx.M1].reachable || e.World().World.Machines[0].Meta.GetHostname() != "MacStudio" {
		t.Fatalf("unexpected machines: %+v", e.World().World.Machines)
	}
	snap1 := e.SessionSnapshot("s1")
	if !snap1.Found || !e.listed["s1"] || snap1.Session == nil || !snap1.Session.Pending.HasQuestion {
		t.Fatalf("unexpected session snapshot: %+v", snap1)
	}
	var foundM1Trusted bool
	for _, d := range sv.Devices {
		if d.DeviceID == fx.M1 && d.Trusted {
			foundM1Trusted = true
		}
	}
	if len(sv.Devices) < 2 || !foundM1Trusted {
		t.Fatalf("unexpected SyncState devices: %+v", sv.Devices)
	}

	if e.Buffer("missing") != nil || e.sessions["missing"] != nil {
		t.Fatalf("expected missing session to have no session entry or buffer")
	}

	// Watch s1 -> awaiting cache -> broken cache -> retrying_corrupt_cache -> fetched with unavailable + approval.
	_, wRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 50,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true}}}},
	})
	if !wRes.Dirty.SessionData {
		t.Fatalf("expected Dirty.SessionData on SessionWatch")
	}
	var cacheOp uint64
	for _, eff := range wRes.Effects {
		if cr := eff.GetStorage().GetCacheRead(); cr != nil && cr.GetEvents() != nil {
			cacheOp = cr.GetEvents().OpId
		}
	}
	loadingBuf := e.Buffer("s1")
	if loadingBuf == nil || !loadingBuf.awaitingCache || loadingBuf.loaded {
		t.Fatalf("expected awaitingCache=true loaded=false before CacheEventsLoaded, got %+v", loadingBuf)
	}

	_, brokenRes := e.HandleEvent(&corev1.Event{
		NowMs: now + 60,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cacheOp, SessionId: "s1", Error: "corrupt cache"},
		}}},
	})
	if !loadingBuf.retryingCorruptCache || !loadingBuf.fetching {
		t.Fatalf("expected retryingCorruptCache+fetching after broken cache drop, got retry=%v fetch=%v", loadingBuf.retryingCorruptCache, loadingBuf.fetching)
	}
	getEventsOp, _ := testrelay.FindGetEventsOp(brokenRes.Effects, "")
	evRes := deliverEventsPageRelay(e, now+70, getEventsOp, []*v1.StoredEvent{
		preRecEvent("s1", fx.M1, 1),
		fx.StoredEventWire("s1", 2, &v1.Event{Seq: 2, SessionId: "s1", Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "hi"}}}),
		fx.StoredEventWire("s1", 3, &v1.Event{Seq: 3, SessionId: "s1", Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "hello"}}}),
	}, false)
	if !evRes.Dirty.SessionData {
		t.Fatalf("expected Dirty.SessionData on EventsPageFetched")
	}
	s1 := e.sessions["s1"]
	if !loadingBuf.loaded || loadingBuf.awaitingCache || loadingBuf.fetching || loadingBuf.hasServerGap(s1.ServerLastSeq) || loadingBuf.retryingCorruptCache {
		t.Fatalf("unexpected EventBuffer load state: loaded=%v awaiting=%v fetching=%v gap=%v corrupt=%v",
			loadingBuf.loaded, loadingBuf.awaitingCache, loadingBuf.fetching, loadingBuf.hasServerGap(s1.ServerLastSeq), loadingBuf.retryingCorruptCache)
	}
	if len(loadingBuf.unavailableSeqs) != 1 || !loadingBuf.unavailableSeqs[1] {
		t.Fatalf("expected unavailableSeqs={1}, got %v", loadingBuf.unavailableSeqs)
	}
	if s1.Checkpoint == nil || !s1.Pending.HasQuestion || len(loadingBuf.ShownEvents()) != 3 {
		t.Fatalf("expected live checkpoint, pending question, and 3 shown events; got cp=%v pending=%+v events=%d",
			s1.Checkpoint != nil, s1.Pending, len(loadingBuf.ShownEvents()))
	}
}

func TestSecurityAndDevicesGenerationChecks(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	client := newDirectTestActor(t, 71, 1)
	m1 := newDirectTestActor(t, 72, 2)
	m2 := newDirectTestActor(t, 74, 2)
	rec := newDirectTestActor(t, 73, 1)
	ca, m1a, m2a, reca := client.syncActor(), m1.syncActor(), m2.syncActor(), rec.syncActor()
	actors := map[string]syncTestActor{ca.id: ca, m1a.id: m1a, m2a.id: m2a}
	dom := sha256.Sum256([]byte("sync-gen-check"))
	sec1 := bytes.Repeat([]byte{0x11}, 32)
	sec2 := bytes.Repeat([]byte{0x22}, 32)
	sec3 := bytes.Repeat([]byte{0x33}, 32)
	s0, s0Raw := buildSyncPQGenesis(t, client.id, dom, ca, reca, sec1, uint64(now))
	genHash, _ := s0.Hash()
	s1, s1Raw := buildSyncPQNextState(t, s0, ca, []devicesec.Member{ca.member(devicesec.Client), m2a.member(devicesec.Machine)}, nil, sec1, sec2, uint64(now+1), actors)
	_, s2Raw := buildSyncPQNextState(t, s1, ca, []devicesec.Member{ca.member(devicesec.Client), m1a.member(devicesec.Machine), m2a.member(devicesec.Machine)}, nil, sec2, sec3, uint64(now+2), actors)

	e.HandleEvent(&corev1.Event{
		NowMs: now,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
			SecurityConfig: &corev1.SecurityConfigEvent{Account: client.id, DeviceId: client.id, InlineCrypto: true},
		}}},
	})

	// 1. Push with PushSeq=2 applies epoch=2; PushSeq=0 or stale PushSeq=1 afterwards is ignored.
	applyTestSecurityRecord(e, now+10, security.RecordUpdate{
		PushSeq:      2,
		Account:      client.id,
		Domain:       dom[:],
		Genesis:      genHash[:],
		States:       [][]byte{s0Raw, s1Raw},
		SelfMLKemPub: client.mlkemPub,
	})
	if !e.security.Loaded || e.security.HeadEpoch != 2 {
		t.Fatalf("expected pushSeq=2 RecordUpdate to apply, got loaded=%v epoch=%d", e.security.Loaded, e.security.HeadEpoch)
	}
	applyTestSecurityRecord(e, now+15, security.RecordUpdate{
		Account:      client.id,
		Domain:       dom[:],
		Genesis:      genHash[:],
		States:       [][]byte{s0Raw},
		SelfMLKemPub: client.mlkemPub,
	})
	if !e.security.Loaded || e.security.HeadEpoch != 2 || !e.security.IsMember {
		t.Fatalf("expected pushSeq=0 RecordUpdate after pushSeq=2 to be dropped, got member=%v epoch=%d", e.security.IsMember, e.security.HeadEpoch)
	}
	applyTestSecurityRecord(e, now+20, security.RecordUpdate{
		PushSeq: 1,
		Removed: true,
	})
	if !e.security.Loaded || e.security.HeadEpoch != 2 || !e.security.IsMember {
		t.Fatalf("expected stale pushSeq=1 RecordUpdate to be dropped, got member=%v epoch=%d", e.security.IsMember, e.security.HeadEpoch)
	}

	// 2. MachineRemovedId stream frame emits SecurityRpc(GET_SECURITY_STATES); wrong opId is rejected; matching opId updates epoch=3.
	actor := ca
	secRec := &security.PersistedRecord{
		Pin:               devicesec.Pin{Account: client.id, Domain: dom, Genesis: genHash},
		MemberID:          client.id,
		Member:            true,
		Server:            "https://relay.example.com",
		States:            [][]byte{s0Raw, s1Raw},
		FloorMs:           now + 100_000,
		DeviceMLKemPub:    client.mlkemPub,
		AuthorityMLDSAPub: client.mldsaPub,
	}
	recRaw, err := secRec.Encode()
	if err != nil {
		t.Fatal(err)
	}
	bootstrapTestSecurityRecord(t, e, actor, now+25, secRec, "tok-1")
	e.running = true
	e.legID = 42
	_, mrRes := e.HandleEvent(&corev1.Event{
		NowMs: now + 30,
		Domain: testrelay.RawFrame(42, &v1.ServerFrame{
			Kind: &v1.ServerFrame_MachineRemoved{MachineRemoved: &v1.MachineRemoved{MachineId: "m1"}},
		}),
	})
	var secOp uint64
	for _, eff := range mrRes.Effects {
		if sr := eff.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
			secOp = sr.OpId
		}
	}
	if secOp == 0 {
		t.Fatalf("expected MachineRemoved stream frame to emit GET_SECURITY_STATES RelayRpcEffect with non-zero OpId")
	}
	statesRespRaw, err := proto.Marshal(&v1.GetSecurityStatesResponse{
		HeadEpoch: 3,
		States:    []*v1.SecurityState{{State: s2Raw}},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.HandleEvent(&corev1.Event{
		NowMs: now + 35,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          secOp + 99,
				ResponseBytes: statesRespRaw,
			},
		}}},
	})
	if e.security.HeadEpoch != 2 {
		t.Fatalf("expected wrong opId RelayRpcResult to be ignored, got epoch=%d", e.security.HeadEpoch)
	}
	_, rpcDone := e.HandleEvent(&corev1.Event{
		NowMs: now + 40,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          secOp,
				ResponseBytes: statesRespRaw,
			},
		}}},
	})
	// Pump CAS storage effects emitted by SyncStates so epoch=3 persists into secEngine.
	storeBlob := recRaw
	storeRev := "rev-1"
	q := append([]*corev1.Effect(nil), rpcDone.Effects...)
	for len(q) > 0 {
		eff := q[0]
		q = q[1:]
		if st := eff.GetSecurity().GetSecurityStorage(); st != nil {
			var rep *corev1.SecurityStorageResultEvent
			switch st.Op {
			case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ:
				rep = &corev1.SecurityStorageResultEvent{
					OpId:     st.OpId,
					Found:    st.Bucket == corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD,
					Revision: storeRev,
					Data:     storeBlob,
				}
			case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_WRITE_CAS:
				if st.Bucket == corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD {
					storeBlob = st.Data
					storeRev = st.NextRevision
				}
				rep = &corev1.SecurityStorageResultEvent{OpId: st.OpId, Revision: st.NextRevision}
			case corev1.SecurityStorageOp_SECURITY_STORAGE_OP_BATCH_COMMIT:
				for _, w := range st.Batch {
					if w.Bucket == corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD && !w.Remove {
						storeBlob = w.Data
						storeRev = w.NextRevision
					}
				}
				rep = &corev1.SecurityStorageResultEvent{OpId: st.OpId}
			}
			if rep != nil {
				_, nextRes := e.HandleEvent(&corev1.Event{
					NowMs:  now + 41,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: rep}}},
				})
				q = append(q, nextRes.Effects...)
			}
		} else if sr := eff.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
			emptyStates3Raw, _ := proto.Marshal(&v1.GetSecurityStatesResponse{HeadEpoch: 3})
			_, nextRes := e.HandleEvent(&corev1.Event{
				NowMs: now + 42,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
					RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: sr.OpId, ResponseBytes: emptyStates3Raw},
				}}},
			})
			q = append(q, nextRes.Effects...)
		} else if ka := eff.GetSecurity().GetSecurityKeyAgree(); ka != nil {
			shared := actor.agreeEffect(t, ka)
			_, nextRes := e.HandleEvent(&corev1.Event{
				NowMs:  now + 43,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeyAgreed{SecurityKeyAgreed: &corev1.SecurityKeyAgreedEvent{OpId: ka.OpId, Shared: shared}}}},
			})
			q = append(q, nextRes.Effects...)
		}
	}
	if e.security.HeadEpoch != 3 {
		t.Fatalf("expected matching opId RelayRpcResult to apply epoch=3, got %d", e.security.HeadEpoch)
	}

	// 4. Stale LIST_DEVICES RelayRpcResult (unmatched OpId) is rejected; matching OpId populates devices.
	devStep := e.Run(func(ctx *StepContext) {
		e.startRefreshDevices(ctx, true)
	})
	devRpc := testrelay.FindRelayRpc(devStep.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES)
	if devRpc == nil {
		t.Fatalf("expected LIST_DEVICES RelayRpc")
	}
	e.HandleEvent(&corev1.Event{
		NowMs: now + 50,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          devRpc.OpId + 99,
				ResponseBytes: testrelay.MarshalListDevicesResp([]*v1.Device{{Id: "d-bad"}}),
			},
		}}},
	})
	if _, ok := e.devices["d-bad"]; ok {
		t.Fatalf("expected unmatched LIST_DEVICES RelayRpcResult to be dropped")
	}
	e.HandleEvent(&corev1.Event{
		NowMs: now + 55,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          devRpc.OpId,
				ResponseBytes: testrelay.MarshalListDevicesResp([]*v1.Device{{Id: m1.id, Kind: v1.DeviceKind_DEVICE_KIND_MACHINE}}),
			},
		}}},
	})
	if _, ok := e.devices[m1.id]; !ok {
		t.Fatalf("expected matching LIST_DEVICES RelayRpcResult to populate trusted device %s", m1.id)
	}

	// 5. DeviceRemoved stream frame also emits RelayRpc(GET_SECURITY_STATES) directly from core.
	_, drRes := e.HandleEvent(&corev1.Event{
		NowMs: now + 70,
		Domain: testrelay.RawFrame(42, &v1.ServerFrame{
			Kind: &v1.ServerFrame_DeviceRemoved{DeviceRemoved: &v1.DeviceRemoved{DeviceId: m1.id}},
		}),
	})
	var gotSecSync bool
	for _, eff := range drRes.Effects {
		if sr := eff.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES && sr.OpId != 0 {
			gotSecSync = true
		}
	}
	if !gotSecSync {
		t.Fatalf("expected DeviceRemoved stream frame to emit GET_SECURITY_STATES RelayRpcEffect")
	}
}

func TestBackgroundAndStopClearDirectReady(t *testing.T) {
	e := NewEngine()
	startAndConnect(t, e, 1_000)
	m := &MachineEntry{Machine: lists.Machine{ID: "m-1", Online: false}}
	e.machines["m-1"] = m
	e.directReady["m-1"] = true
	if !e.directReady["m-1"] || !e.machineReachable(m) {
		t.Fatalf("expected m-1 directReady and reachable before background/stop")
	}

	e.HandleEvent(&corev1.Event{
		NowMs: 1_200,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{
				Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND,
			},
		}}},
	})
	if e.directReady["m-1"] || e.machineReachable(m) {
		t.Fatalf("expected BACKGROUND to clear directReady for offline machine, got directReady=%v reachable=%v", e.directReady["m-1"], e.machineReachable(m))
	}

	e.directReady["m-1"] = true
	e.HandleEvent(&corev1.Event{
		NowMs: 1_400,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{
				Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP,
			},
		}}},
	})
	if e.directReady["m-1"] || e.machineReachable(m) {
		t.Fatalf("expected STOP to clear directReady for offline machine, got directReady=%v reachable=%v", e.directReady["m-1"], e.machineReachable(m))
	}
}

func TestResumeAfterStopAndBackgroundEmitsSyncStatesRpc(t *testing.T) {
	now := int64(1_700_000_000_000)
	phone := newSyncTestActor(t, 1)
	rec := newSyncTestActor(t, 2)
	dom := devicesec.Digest("resume-sync-dom", []byte{1})
	sec := bytes.Repeat([]byte{0x42}, 32)
	s0, s0Raw := buildSyncPQGenesis(t, phone.id, dom, phone, rec, sec, uint64(now))
	gen, _ := s0.Hash()
	leaseRaw := buildSyncPQLease(t, s0, phone, uint64(now))

	e := NewEngine()
	bootstrapTestSecurityRecord(t, e, phone, now, &security.PersistedRecord{
		Pin:      devicesec.Pin{Account: phone.id, Domain: dom, Genesis: gen},
		MemberID: phone.id,
		Member:   true,
		Server:   "https://relay.example.com",
		States:   [][]byte{s0Raw},
		Lease:    leaseRaw,
		FloorMs:  now + 100_000,
	}, "tok-1")
	startAndConnect(t, e, now+100)
	if !e.security.Loaded {
		t.Fatalf("expected loaded security before STOP/START")
	}

	// 1. STOP -> START on unchanged network must advance networkGen and emit GET_SECURITY_STATES SecurityRpcEffect.
	e.HandleEvent(&corev1.Event{
		NowMs: 2_000 + now,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
		}}},
	})
	_, res := e.HandleEvent(&corev1.Event{
		NowMs: 2_100 + now,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	var startRpcOp uint64
	for _, eff := range res.Effects {
		if sr := eff.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
			startRpcOp = sr.OpId
		}
	}
	if startRpcOp == 0 || e.networkGen == 0 {
		t.Fatalf("expected START after STOP to emit GET_SECURITY_STATES RelayRpcEffect and advance networkGen, got op=%d gen=%d", startRpcOp, e.networkGen)
	}
	emptyStatesRaw, _ := proto.Marshal(&v1.GetSecurityStatesResponse{HeadEpoch: 1})
	e.HandleEvent(&corev1.Event{
		NowMs: 2_110 + now,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: startRpcOp, ResponseBytes: emptyStatesRaw},
		}}},
	})

	// 2. BACKGROUND -> FOREGROUND while running/stream open must also emit GET_SECURITY_STATES RelayRpcEffect.
	prevGen := e.networkGen
	e.w.LivePushConnected = true
	e.HandleEvent(&corev1.Event{
		NowMs: 2_200 + now,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND},
		}}},
	})
	_, fgRes := e.HandleEvent(&corev1.Event{
		NowMs: 2_300 + now,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND},
		}}},
	})
	var fgRpcOp uint64
	for _, eff := range fgRes.Effects {
		if sr := eff.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
			fgRpcOp = sr.OpId
		}
	}
	if fgRpcOp == 0 || e.networkGen <= prevGen {
		t.Fatalf("expected FOREGROUND after BACKGROUND to emit GET_SECURITY_STATES RelayRpcEffect with networkGen>%d, got op=%d gen=%d", prevGen, fgRpcOp, e.networkGen)
	}
}

func TestDisplayGraceHoldsConnectedViewDuringBackgroundResumeAndDisconnect(t *testing.T) {
	findDisplayTimer := func(res StepResult) uint64 {
		for _, eff := range res.Effects {
			if st := eff.GetLifecycle().GetScheduleTimer(); st != nil &&
				st.Kind == corev1.TimerKind_TIMER_KIND_LINK_GRACE &&
				st.Key == displayGraceTimerKey &&
				st.DelayMs == DisplayGraceMs {
				return st.TimerId
			}
		}
		return 0
	}

	cases := []struct {
		name string
		run  func(t *testing.T)
	}{
		{
			name: "cold_start_before_ever_ready_never_enables_display_grace",
			run: func(t *testing.T) {
				e := NewEngine()
				ids, fs := seedEntropy(8)
				e.HandleEvent(&corev1.Event{
					NowMs:      1_000,
					MonoMs:     1_000,
					RandomIds:  ids,
					UnitFloats: fs,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
						SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
					}}},
				})
				v := e.BuildSyncState(SyncStateOpts{})
				if v.Connection != corev1.ConnState_CONN_STATE_CONNECTING || v.DisplayGrace {
					t.Fatalf("expected connecting without display grace before ready, got conn=%v grace=%v", v.Connection, v.DisplayGrace)
				}
			},
		},
		{
			name: "stop_and_start_preserve_real_conn_while_holding_display_grace_until_clock_expires",
			run: func(t *testing.T) {
				e := NewEngine()
				startAndConnect(t, e, 1_000)

				// STOP keeps real connection OFFLINE, holds DisplayGrace without unlinked.
				e.HandleEvent(&corev1.Event{
					NowMs:  2_000,
					MonoMs: 2_000,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
						SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
					}}},
				})
				stopped := e.BuildSyncState(SyncStateOpts{})
				if e.Connection() != lists.ConnOffline || stopped.Connection != corev1.ConnState_CONN_STATE_OFFLINE {
					t.Fatalf("expected real OFFLINE on STOP, got engine=%v proto=%v", e.Connection(), stopped.Connection)
				}
				if !stopped.DisplayGrace || !stopped.Unlinked {
					t.Fatalf("expected STOP after ready to hold DisplayGrace while keeping real Unlinked, got grace=%v unlinked=%v", stopped.DisplayGrace, stopped.Unlinked)
				}

				// START schedules 1500ms display timer and holds grace before deadline.
				_, startRes := e.HandleEvent(&corev1.Event{
					NowMs:  5_000,
					MonoMs: 5_000,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
						SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
					}}},
				})
				if findDisplayTimer(startRes) == 0 {
					t.Fatalf("expected START after STOP to schedule display grace timer")
				}
				e.HandleEvent(&corev1.Event{
					NowMs:  6_400,
					MonoMs: 6_400,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
						ClockUpdated: &corev1.LocalCalendar{NowMs: 6_400},
					}}},
				})
				inside := e.BuildSyncState(SyncStateOpts{})
				if inside.Connection != corev1.ConnState_CONN_STATE_RECONNECTING || !inside.DisplayGrace || !inside.Unlinked {
					t.Fatalf("expected RECONNECTING + grace active + real unlinked at +1400ms, got conn=%v grace=%v unlinked=%v", inside.Connection, inside.DisplayGrace, inside.Unlinked)
				}

				// Injected clock advancing to +1500ms ends grace and exposes unlinked state.
				e.HandleEvent(&corev1.Event{
					NowMs:  6_500,
					MonoMs: 6_500,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
						ClockUpdated: &corev1.LocalCalendar{NowMs: 6_500},
					}}},
				})
				expired := e.BuildSyncState(SyncStateOpts{})
				if expired.DisplayGrace || !expired.Unlinked {
					t.Fatalf("expected grace expired at +1500ms, got grace=%v unlinked=%v", expired.DisplayGrace, expired.Unlinked)
				}
			},
		},
		{
			name: "stream_drop_starts_display_grace_and_timer_fired_ends_it",
			run: func(t *testing.T) {
				e := NewEngine()
				startAndConnect(t, e, 1_000)

				_, dropRes := e.HandleEvent(&corev1.Event{
					NowMs:  3_000,
					MonoMs: 3_000,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
						StreamClosed: &corev1.StreamClosedEvent{LegId: e.legID, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_DISCONNECTED},
					}}},
				})
				timerID := findDisplayTimer(dropRes)
				if timerID == 0 {
					t.Fatalf("expected StreamClosed from connected state to schedule display grace timer")
				}
				inside := e.BuildSyncState(SyncStateOpts{})
				if inside.Connection != corev1.ConnState_CONN_STATE_RECONNECTING || !inside.DisplayGrace {
					t.Fatalf("expected RECONNECTING + DisplayGrace inside window, got conn=%v grace=%v", inside.Connection, inside.DisplayGrace)
				}

				// Timer firing ends grace without needing another connection change.
				e.HandleEvent(&corev1.Event{
					NowMs:  4_500,
					MonoMs: 4_500,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
						TimerFired: &corev1.TimerFiredEvent{
							TimerId: timerID,
							Kind:    corev1.TimerKind_TIMER_KIND_LINK_GRACE,
							Key:     displayGraceTimerKey,
						},
					}}},
				})
				after := e.BuildSyncState(SyncStateOpts{})
				if after.DisplayGrace {
					t.Fatalf("expected DisplayGrace=false after TimerFired")
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, tc.run)
	}
}

func TestColdStartHoldsUnknownReachabilityUntilListsOrFailure(t *testing.T) {
	findColdStartTimer := func(res StepResult) uint64 {
		for _, eff := range res.Effects {
			if st := eff.GetLifecycle().GetScheduleTimer(); st != nil &&
				st.Kind == corev1.TimerKind_TIMER_KIND_LINK_GRACE &&
				st.Key == coldStartGraceTimerKey &&
				st.DelayMs == DisplayGraceMs {
				return st.TimerId
			}
		}
		return 0
	}

	// slowFirstConnection starts with a computer from the cache and lets the grace pass before the first connection is there.
	slowFirstConnection := func(t *testing.T) (e *Engine, legID uint64) {
		e = NewEngine()
		fx := testrelay.New(t, 1_000)
		fx.Bootstrap(dispatchEngine(e), 1_000)
		e.secEngine.SetAuthToken("tok-1", 1_000+7*86_400_000)
		ids, fs := seedEntropy(8)
		_, startRes := e.HandleEvent(&corev1.Event{
			NowMs:      1_000,
			MonoMs:     1_000,
			RandomIds:  ids,
			UnitFloats: fs,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		var bootOp uint64
		for _, eff := range startRes.Effects {
			if cr := eff.GetStorage().GetCacheRead(); cr != nil && cr.GetBootstrap() != nil {
				bootOp = cr.GetBootstrap().OpId
			}
			if open := eff.GetTransport().GetOpenStream(); open != nil {
				legID = open.LegId
			}
		}
		e.HandleEvent(&corev1.Event{
			NowMs:  1_020,
			MonoMs: 1_020,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheBootstrapLoaded{
				CacheBootstrapLoaded: &corev1.CacheBootstrapLoadedEvent{
					OpId:        bootOp,
					RawMachines: testrelay.MustRawSlice([]*v1.Machine{fx.MachineWire(fx.M1, false, 0, nil)}),
				},
			}}},
		})
		e.HandleEvent(&corev1.Event{
			NowMs:  2_500,
			MonoMs: 2_500,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{
					TimerId: findColdStartTimer(startRes),
					Kind:    corev1.TimerKind_TIMER_KIND_LINK_GRACE,
					Key:     coldStartGraceTimerKey,
				},
			}}},
		})
		e.security.RecoveryStatusStale = true
		ms, sv := e.World().World.Machines, e.BuildSyncState(SyncStateOpts{})
		if !sv.ReachabilityUnknown || len(ms) != 1 || !ms[0].ReachabilityUnknown || !e.SessionSnapshot("").ReachabilityUnknown {
			t.Fatalf("expected ReachabilityUnknown=true while the first connection is still being made, got %+v", ms)
		}
		if sv.RecoveryStatusStale {
			t.Fatal("expected no warning about the account's state while the first connection is still being made")
		}
		return e, legID
	}
	// Nothing was heard of the computer: it is out of reach, but not known to be away.
	requireComputerUnheard := func(t *testing.T, e *Engine) {
		t.Helper()
		ms, sv := e.World().World.Machines, e.BuildSyncState(SyncStateOpts{})
		if sv.ReachabilityUnknown || len(ms) != 1 || ms[0].ReachabilityUnknown || *ms[0].Reachable || !*ms[0].Unlinked || e.SessionSnapshot("").ReachabilityUnknown || !sv.RecoveryStatusStale {
			t.Fatalf("expected a computer out of reach, and a warning about the account's state, got %+v stale=%v", ms, sv.RecoveryStatusStale)
		}
	}

	cases := []struct {
		name string
		run  func(t *testing.T)
	}{
		{
			name: "cold_start_connecting_keeps_reachability_unknown_until_lists_fetched",
			run: func(t *testing.T) {
				e := NewEngine()
				fx := testrelay.New(t, 1_000)
				fx.Bootstrap(dispatchEngine(e), 1_000)
				e.secEngine.SetAuthToken("tok-1", 1_000+7*86_400_000)
				ids, fs := seedEntropy(8)
				if !e.BuildSyncState(SyncStateOpts{}).ReachabilityUnknown {
					t.Fatalf("expected ReachabilityUnknown=true before START, when a client shows the lists it kept")
				}
				_, startRes := e.HandleEvent(&corev1.Event{
					NowMs:      1_000,
					MonoMs:     1_000,
					RandomIds:  ids,
					UnitFloats: fs,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
						SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
					}}},
				})
				if findColdStartTimer(startRes) == 0 {
					t.Fatalf("expected START to schedule cold-start link grace timer")
				}
				v0 := e.BuildSyncState(SyncStateOpts{})
				if v0.Connection != corev1.ConnState_CONN_STATE_CONNECTING || v0.DisplayGrace || !v0.ReachabilityUnknown {
					t.Fatalf("expected CONNECTING + ReachabilityUnknown without DisplayGrace on cold start, got conn=%v grace=%v unknown=%v",
						v0.Connection, v0.DisplayGrace, v0.ReachabilityUnknown)
				}

				// Cached offline machine + running session retain ReachabilityUnknown during grace.
				var bootOp uint64
				var legID uint64
				for _, eff := range startRes.Effects {
					if cr := eff.GetStorage().GetCacheRead(); cr != nil && cr.GetBootstrap() != nil {
						bootOp = cr.GetBootstrap().OpId
					}
					if osEff := eff.GetTransport().GetOpenStream(); osEff != nil {
						legID = osEff.LegId
					}
				}
				e.HandleEvent(&corev1.Event{
					NowMs:  1_020,
					MonoMs: 1_020,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheBootstrapLoaded{
						CacheBootstrapLoaded: &corev1.CacheBootstrapLoadedEvent{
							OpId:        bootOp,
							RawMachines: testrelay.MustRawSlice([]*v1.Machine{fx.MachineWire(fx.M1, false, 0, nil)}),
							RawSessions: testrelay.MustRawSlice([]*v1.RemoteSession{fx.SessionWire("s1", fx.M1, 0, 0, 0, &v1.Session{Id: "s1", Status: v1.SessionStatus_SESSION_STATUS_RUNNING}, nil)}),
						},
					}}},
				})
				if len(e.World().World.Machines) != 1 || !e.World().World.Machines[0].ReachabilityUnknown {
					t.Fatalf("expected cached machine m1 to carry ReachabilityUnknown=true, got %+v", e.World().World.Machines)
				}
				snapBoot := e.SessionSnapshot("s1")
				if !snapBoot.ReachabilityUnknown || snapBoot.Machine == nil || !snapBoot.Machine.ReachabilityUnknown {
					t.Fatalf("expected SessionSnapshot to carry ReachabilityUnknown=true, got snap=%+v", snapBoot)
				}

				// StreamReady before lists finish: connection is CONNECTED, reachability still UNKNOWN.
				_, readyRes := e.HandleEvent(&corev1.Event{
					NowMs:  1_100,
					MonoMs: 1_100,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
						StreamReady: &corev1.StreamReadyEvent{LegId: legID},
					}}},
				})
				listsOps := testrelay.MustFindRefreshOps(t, readyRes.Effects)
				vStream := e.BuildSyncState(SyncStateOpts{})
				if vStream.Connection != corev1.ConnState_CONN_STATE_CONNECTED || !vStream.ReachabilityUnknown {
					t.Fatalf("expected CONNECTED + ReachabilityUnknown=true between StreamReady and ListsFetched, got conn=%v unknown=%v",
						vStream.Connection, vStream.ReachabilityUnknown)
				}

				// Lists arrive with authoritative machine status and clear cold-start grace.
				deliverRefreshRelay(e, 1_150, listsOps,
					[]*v1.Machine{fx.MachineWire(fx.M1, true, 0, nil)},
					[]*v1.RemoteSession{fx.SessionWire("s1", fx.M1, 0, 0, 0, &v1.Session{Id: "s1", Status: v1.SessionStatus_SESSION_STATUS_RUNNING}, nil)},
					nil, nil,
				)
				vDone := e.BuildSyncState(SyncStateOpts{})
				if vDone.ReachabilityUnknown || vDone.Unlinked {
					t.Fatalf("expected ListsFetched to clear ReachabilityUnknown and Unlinked, got unknown=%v unlinked=%v",
						vDone.ReachabilityUnknown, vDone.Unlinked)
				}
				if len(e.World().World.Machines) != 1 || e.World().World.Machines[0].ReachabilityUnknown || !e.World().World.Machines[0].Online {
					t.Fatalf("expected machine m1 Online=true and ReachabilityUnknown=false after ListsFetched, got %+v", e.World().World.Machines)
				}
			},
		},
		{
			name: "slow_first_connection_stays_unknown_until_it_fails",
			run: func(t *testing.T) {
				e, legID := slowFirstConnection(t)
				e.HandleEvent(&corev1.Event{
					NowMs:  4_000,
					MonoMs: 4_000,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
						StreamClosed: &corev1.StreamClosedEvent{LegId: legID, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_UNRESOLVED_HOST},
					}}},
				})
				requireComputerUnheard(t, e)
			},
		},
		{
			name: "slow_first_lists_stay_unknown_until_they_fail",
			run: func(t *testing.T) {
				e, legID := slowFirstConnection(t)
				_, readyRes := e.HandleEvent(&corev1.Event{
					NowMs:  4_000,
					MonoMs: 4_000,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
						StreamReady: &corev1.StreamReadyEvent{LegId: legID},
					}}},
				})
				if !e.BuildSyncState(SyncStateOpts{}).ReachabilityUnknown {
					t.Fatal("expected ReachabilityUnknown=true while the first lists are on their way")
				}
				e.HandleEvent(&corev1.Event{
					NowMs:  5_000,
					MonoMs: 5_000,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
						RelayRpcResult: &corev1.RelayRpcResultEvent{
							OpId:               testrelay.MustFindRefreshOps(t, readyRes.Effects).Machines,
							TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_TIMEOUT,
						},
					}}},
				})
				requireComputerUnheard(t, e)
			},
		},
		{
			name: "account_removed_clears_cold_start_grace_immediately",
			run: func(t *testing.T) {
				e := NewEngine()
				actor := newSyncTestActor(t, 47)
				e.HandleEvent(&corev1.Event{
					NowMs: 1_000,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
						SecurityConfig: &corev1.SecurityConfigEvent{Account: actor.id, DeviceId: actor.id, Server: "https://relay.example.com"},
					}}},
				})
				ids, fs := seedEntropy(8)
				_, startRes := e.HandleEvent(&corev1.Event{
					NowMs:      1_000,
					MonoMs:     1_000,
					RandomIds:  ids,
					UnitFloats: fs,
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
						SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
					}}},
				})
				var bootOp uint64
				for _, eff := range startRes.Effects {
					if st := eff.GetSecurity().GetSecurityStorage(); st != nil && st.Op == corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP {
						bootOp = st.OpId
					}
				}
				if !e.BuildSyncState(SyncStateOpts{}).ReachabilityUnknown {
					t.Fatalf("expected ReachabilityUnknown=true on start")
				}
				// Drive two PermissionDenied logins so secEngine reports Removed=true.
				_, stepRes := e.HandleEvent(&corev1.Event{
					NowMs:  1_010,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: bootOp}}}},
				})
				for attempt := 0; attempt < 2; attempt++ {
					chal := testrelay.FindRelayRpc(stepRes.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE)
					_, cr := e.HandleEvent(&corev1.Event{
						NowMs: 1_020 + int64(attempt*10),
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{
							OpId:          chal.OpId,
							ResponseBytes: testrelay.MarshalStd(&v1.GetChallengeResponse{Challenge: bytes.Repeat([]byte{0x12}, 32)}),
						}}}},
					})
					var ks *corev1.SecurityKeySignEffect
					for _, eff := range cr.Effects {
						if s := eff.GetSecurity().GetSecurityKeySign(); s != nil {
							ks = s
						}
					}
					_, sr := e.HandleEvent(&corev1.Event{
						NowMs:  1_025 + int64(attempt*10),
						Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{OpId: ks.OpId, Signature: ed25519.Sign(actor.ed, ks.Message)}}}},
					})
					login := testrelay.FindRelayRpc(sr.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN)
					_, stepRes = e.HandleEvent(&corev1.Event{
						NowMs: 1_028 + int64(attempt*10),
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
							RelayRpcResult: testrelay.ConnectErrorResult(login.OpId, security.ConnectCodePermissionDenied, "device removed"),
						}}},
					})
				}
				after := e.BuildSyncState(SyncStateOpts{})
				if after.ReachabilityUnknown || !after.Removed {
					t.Fatalf("expected Removed=true and ReachabilityUnknown=false on account removal, got unknown=%v removed=%v",
						after.ReachabilityUnknown, after.Removed)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, tc.run)
	}
}

func TestDirectEventsDedupAndCacheWriteOnRelay(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	fx, legID, listsOps := startAndConnect(t, e, now)
	client := directActorFrom(t, fx.Client)
	m1Actor := directActorFrom(t, fx.Machines[0])
	m1, m2 := fx.M1, fx.M2

	deliverRefreshRelay(e, now+40, listsOps,
		[]*v1.Machine{fx.MachineWire(m1, true, 0, nil), fx.MachineWire(m2, true, 0, nil)},
		[]*v1.RemoteSession{fx.SessionWire("s1", m1, 2, now, 0, nil, nil)},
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
		t.Fatalf("expected CacheReadEvents on SessionWatch")
	}
	_, loadedRes := e.HandleEvent(&corev1.Event{
		NowMs: now + 60,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cacheOp, SessionId: "s1"},
		}}},
	})
	fetchOp, _ := testrelay.FindGetEventsOp(loadedRes.Effects, "")
	deliverEventsPageRelay(e, now+70, fetchOp, []*v1.StoredEvent{
		fx.StoredEventWire("s1", 1, nil),
		fx.StoredEventWire("s1", 2, nil),
	}, false)
	readPCID, hsNow, sealer := connectDirectForExistingEngine(t, e, now+75, client, m1Actor)
	now = hsNow

	// 1. Direct event seq=3 arrives before relay: updates display prefix and LastSeq,
	// does NOT advance ServerLastSeq, and emits NO CacheWriteEffect.
	env3 := sealer.sealDirectEvent("s1", 3, m1Actor)
	_, directRes := e.HandleEvent(&corev1.Event{
		NowMs: now + 10,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        readPCID,
				RawEnvelope: mustMarshal(env3),
			},
		}}},
	})
	if !directRes.Dirty.SessionData {
		t.Fatalf("expected Dirty.SessionData on DirectDcMessageReceived")
	}
	for _, eff := range directRes.Effects {
		if cw := eff.GetStorage().GetCacheWrite(); cw != nil {
			t.Fatalf("direct event must not emit CacheWriteEffect")
		}
	}
	if buf := e.Buffer("s1"); buf.PrefixLen() != 3 {
		t.Fatalf("expected prefix=3 after direct seq=3, got %d", buf.PrefixLen())
	}
	if s := e.sessions["s1"]; s.LastSeq != 3 || s.ServerLastSeq != 2 {
		t.Fatalf("expected LastSeq=3 ServerLastSeq=2, got LastSeq=%d ServerLastSeq=%d", s.LastSeq, s.ServerLastSeq)
	}

	// 2. Relay EventsAppended arrives with seq=3 later: deduplicates and advances ServerLastSeq.
	e.HandleEvent(&corev1.Event{
		NowMs: now + 20,
		Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
			Kind: &v1.ServerFrame_EventsAppended{
				EventsAppended: &v1.EventsAppended{
					SessionId: "s1",
					Events:    []*v1.StoredEvent{{Seq: 3, Envelope: env3}},
				},
			},
		}),
	})
	if buf := e.Buffer("s1"); buf.PrefixLen() != 3 {
		t.Fatalf("expected deduplicated prefix=3, got %d", buf.PrefixLen())
	}
	if s := e.sessions["s1"]; s.ServerLastSeq != 3 {
		t.Fatalf("expected ServerLastSeq=3 after relay EventsAppended, got %d", s.ServerLastSeq)
	}

	// 3. Cross-machine spoofing, untrusted machine, and corrupted direct items are ignored.
	spoofEnv := proto.CloneOf(sealer.sealDirectEvent("s1", 4, m1Actor))
	var spoofHdr v1.Header
	_ = proto.Unmarshal(spoofEnv.Header, &spoofHdr)
	spoofHdr.MachineId = m2 // wrong owner for s1
	spoofEnv.Header = mustMarshal(&spoofHdr)
	_, spoofRes := e.HandleEvent(&corev1.Event{
		NowMs: now + 25,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        readPCID,
				RawEnvelope: mustMarshal(spoofEnv),
			},
		}}},
	})
	if e.Buffer("s1").PrefixLen() != 3 || spoofRes.Dirty.SessionData {
		t.Fatalf("cross-machine direct event must be rejected")
	}
	badEnv4 := sealer.sealDirectEvent("s1", 4, m1Actor)
	badEnv4.Ciphertext[0] ^= 0xff
	e.HandleEvent(&corev1.Event{
		NowMs: now + 26,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        readPCID,
				RawEnvelope: mustMarshal(badEnv4),
			},
		}}},
	})
	if buf := e.Buffer("s1"); buf.PrefixLen() != 3 || !buf.errorReason.IsZero() || buf.IsRetired() {
		t.Fatalf("broken/retired direct items must be discarded without tainting buffer")
	}
}

func TestDirectAheadGapDoesNotFalseErrorAndTriggersServerGapFill(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	fx, legID, listsOps := startAndConnect(t, e, now)
	client := directActorFrom(t, fx.Client)
	m1Actor := directActorFrom(t, fx.Machines[0])
	m1 := fx.M1

	deliverRefreshRelay(e, now+40, listsOps,
		[]*v1.Machine{fx.MachineWire(m1, true, 0, nil)},
		[]*v1.RemoteSession{fx.SessionWire("s1", m1, 40, now, 0, nil, nil)},
		nil, nil,
	)
	_, watchRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 50,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true}}}},
	})
	var cacheOp uint64
	for _, eff := range watchRes.Effects {
		if cr := eff.GetStorage().GetCacheRead().GetEvents(); cr != nil {
			cacheOp = cr.OpId
		}
	}
	_, loadedRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 60,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cacheOp, SessionId: "s1"}}}},
	})
	fetchOp, _ := testrelay.FindGetEventsOp(loadedRes.Effects, "")
	initEvents := make([]*v1.StoredEvent, 40)
	for i := 0; i < 40; i++ {
		initEvents[i] = fx.StoredEventWire("s1", uint64(i+1), nil)
	}
	deliverEventsPageRelay(e, now+70, fetchOp, initEvents, false)
	readPCID, hsNow, sealer := connectDirectForExistingEngine(t, e, now+75, client, m1Actor)
	now = hsNow

	// Direct delivers seq=42 while seq=41 (>16KiB) is still uploading to server.
	// Direct gap event must be dropped rather than entering EventBuffer.pending,
	// without emitting a premature GetEvents RPC or marking a gap error.
	_, directRes := e.HandleEvent(&corev1.Event{
		NowMs: now + 10,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        readPCID,
				RawEnvelope: mustMarshal(sealer.sealDirectEvent("s1", 42, m1Actor)),
			},
		}}},
	})
	if op, _ := testrelay.FindGetEventsOp(directRes.Effects, ""); op != 0 {
		t.Fatalf("direct gap must not emit premature GetEvents")
	}
	if buf := e.Buffer("s1"); buf.PrefixLen() != 40 || buf.PendingCount() != 0 {
		t.Fatalf("gapped direct seq=42 must be dropped (prefix=40 pending=0), got prefix=%d pending=%d", buf.PrefixLen(), buf.PendingCount())
	}
	if buf := e.Buffer("s1"); buf.hasServerGap(e.sessions["s1"].ServerLastSeq) || !buf.loaded || !buf.fetchErrorReason.IsZero() {
		t.Fatalf("dropped direct gap event must not report hasServerGap/fetchErrorReason: loaded=%v err=%+v", buf.loaded, buf.fetchErrorReason)
	}
	// ApplyLiveSnapshot (over direct) still advances LastSeq to 42 without touching ServerLastSeq.
	e.Run(func(ctx *StepContext) {
		e.ApplyLiveSnapshot(ctx, "s1", &v1.LiveSnapshot{Session: &v1.Session{Id: "s1", LastSeq: 42}})
	})
	if e.sessions["s1"].ServerLastSeq != 40 {
		t.Fatalf("ApplyLiveSnapshot must not advance ServerLastSeq, got %d", e.sessions["s1"].ServerLastSeq)
	}

	// If a GetEvents cycle finishes while ServerLastSeq==40, it must not report false gap error.
	_, reWatchRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 85,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true}}}},
	})
	midOp, midAfter := testrelay.FindGetEventsOp(reWatchRes.Effects, "")
	if midOp == 0 || midAfter != 40 {
		t.Fatalf("expected SessionWatch to trigger GetEvents cursor=40 (ServerLastSeq), got op=%d after=%d", midOp, midAfter)
	}
	deliverEventsPageRelay(e, now+90, midOp, nil, false)
	if buf := e.Buffer("s1"); !buf.fetchErrorReason.IsZero() || buf.hasServerGap(e.sessions["s1"].ServerLastSeq) || !buf.loaded {
		t.Fatalf("finishFetchCycle with empty server gap must not set fetchErrorReason/hasServerGap: loaded=%v err=%+v", buf.loaded, buf.fetchErrorReason)
	}

	// Now server commits 41..42 and broadcasts SessionUpdated(LastSeq=42) (suppose EventsAppended was dropped).
	_, updRes := e.HandleEvent(&corev1.Event{
		NowMs: now + 100,
		Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
			Kind: &v1.ServerFrame_SessionUpdated{
				SessionUpdated: &v1.SessionUpdated{Session: sealer.sealSessionMeta("s1", 42, now+100)},
			},
		}),
	})
	gapOp, gapAfter := testrelay.FindGetEventsOp(updRes.Effects, "")
	if gapOp == 0 || gapAfter != 40 {
		t.Fatalf("SessionUpdated(42) must trigger gap-fill GetEvents after 40, got op=%d after=%d", gapOp, gapAfter)
	}
	deliverEventsPageRelay(e, now+110, gapOp, []*v1.StoredEvent{
		{Seq: 41, Envelope: sealer.sealDirectEvent("s1", 41, m1Actor)},
		{Seq: 42, Envelope: sealer.sealDirectEvent("s1", 42, m1Actor)},
	}, false)
	if buf := e.Buffer("s1"); buf.PrefixLen() != 42 || buf.PendingCount() != 0 || !buf.IsLoaded() {
		t.Fatalf("expected contiguous prefix=42 pending=0 loaded=true, got prefix=%d pending=%d loaded=%v", buf.PrefixLen(), buf.PendingCount(), buf.IsLoaded())
	}
}

func TestDirectEventsWhileRelayDisconnectedDoNotMarkRelayConnected(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	fx, legID, listsOps := startAndConnect(t, e, now)
	client := directActorFrom(t, fx.Client)
	m1Actor := directActorFrom(t, fx.Machines[0])
	m1 := fx.M1

	deliverRefreshRelay(e, now+40, listsOps,
		[]*v1.Machine{fx.MachineWire(m1, true, 0, nil)},
		[]*v1.RemoteSession{fx.SessionWire("s1", m1, 1, now, 0, nil, nil)},
		nil, nil,
	)
	_, watchRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 50,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true}}}},
	})
	var cacheOp uint64
	for _, eff := range watchRes.Effects {
		if cr := eff.GetStorage().GetCacheRead().GetEvents(); cr != nil {
			cacheOp = cr.OpId
		}
	}
	_, loadedRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 60,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cacheOp, SessionId: "s1"}}}},
	})
	fetchOp, _ := testrelay.FindGetEventsOp(loadedRes.Effects, "")
	deliverEventsPageRelay(e, now+70, fetchOp, []*v1.StoredEvent{fx.StoredEventWire("s1", 1, nil)}, false)
	readPCID, hsNow, sealer := connectDirectForExistingEngine(t, e, now+75, client, m1Actor)
	now = hsNow

	// Drop relay stream so e.w.World.Connection leaves ConnConnected.
	e.HandleEvent(&corev1.Event{
		NowMs: now + 10,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
			StreamClosed: &corev1.StreamClosedEvent{LegId: legID, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_DISCONNECTED},
		}}},
	})
	if e.Connection() == lists.ConnConnected {
		t.Fatalf("expected relay disconnected after StreamClosed")
	}

	// Direct events arrive while relay is disconnected: buffer updates, e.w.World.Connection does NOT become ConnConnected.
	e.HandleEvent(&corev1.Event{
		NowMs: now + 20,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        readPCID,
				RawEnvelope: mustMarshal(sealer.sealDirectEvent("s1", 2, m1Actor)),
			},
		}}},
	})
	if e.Buffer("s1").PrefixLen() != 2 {
		t.Fatalf("expected direct seq=2 ingested while relay disconnected")
	}
	if e.Connection() == lists.ConnConnected {
		t.Fatalf("direct events must not mark relay ConnConnected")
	}
}

func TestDirectAheadDuringTailFirstPreservesTailAndClearsTailRequested(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	fx, _, listsOps := startAndConnect(t, e, now)
	client := directActorFrom(t, fx.Client)
	m1Actor := directActorFrom(t, fx.Machines[0])
	m1 := fx.M1
	deliverRefreshRelay(e, now+40, listsOps,
		[]*v1.Machine{fx.MachineWire(m1, true, 0, nil)},
		[]*v1.RemoteSession{fx.SessionWire("s1", m1, 1200, now, 0, nil, nil)},
		nil, nil,
	)
	_, watchRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 50,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true}}}},
	})
	var cacheOp uint64
	for _, eff := range watchRes.Effects {
		if cr := eff.GetStorage().GetCacheRead().GetEvents(); cr != nil {
			cacheOp = cr.OpId
		}
	}
	_, cacheRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 60,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cacheOp, SessionId: "s1"}}}},
	})
	tailOp, _ := testrelay.FindGetEventsOp(cacheRes.Effects, "")
	// Receive tail 701..1200.
	tail := make([]*v1.StoredEvent, 0, 500)
	for seq := uint64(701); seq <= 1200; seq++ {
		tail = append(tail, fx.StoredEventWire("s1", seq, nil))
	}
	tailRes := deliverEventsPageRelay(e, now+70, tailOp, tail, false)
	prefixOp1, _ := testrelay.FindGetEventsOp(tailRes.Effects, "")
	readPCID, hsNow, sealer := connectDirectForExistingEngine(t, e, now+72, client, m1Actor)
	now = hsNow

	// Two ahead-of-tail direct events [1202, 1203] arrive while tailRequested is active:
	// must be dropped and never enter pending or blank ShownEvents [701..1200].
	for _, seq := range []uint64{1202, 1203} {
		e.HandleEvent(&corev1.Event{
			NowMs: now + 5,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
				DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
					PcId:        readPCID,
					RawEnvelope: mustMarshal(sealer.sealDirectEvent("s1", seq, m1Actor)),
				},
			}}},
		})
	}
	if buf := e.Buffer("s1"); buf.PendingCount() != 500 {
		t.Fatalf("expected pending=500 (direct ahead-of-tail dropped), got %d", buf.PendingCount())
	}
	if shown := e.Buffer("s1").ShownEvents(); len(shown) != 500 || shown[0].Seq != 701 || shown[len(shown)-1].Seq != 1200 {
		t.Fatalf("expected ShownEvents [701..1200], got len=%d", len(shown))
	}

	// Backfill 1..700: drains 701..1200 into prefix and clears tailRequested cleanly.
	p1 := make([]*v1.StoredEvent, 0, 500)
	for seq := uint64(1); seq <= 500; seq++ {
		p1 = append(p1, &v1.StoredEvent{Seq: seq, Envelope: sealer.sealDirectEvent("s1", seq, m1Actor)})
	}
	p1Res := deliverEventsPageRelay(e, now+10, prefixOp1, p1, true)
	prefixOp2, _ := testrelay.FindGetEventsOp(p1Res.Effects, "")
	p2 := make([]*v1.StoredEvent, 0, 200)
	for seq := uint64(501); seq <= 700; seq++ {
		p2 = append(p2, &v1.StoredEvent{Seq: seq, Envelope: sealer.sealDirectEvent("s1", seq, m1Actor)})
	}
	deliverEventsPageRelay(e, now+20, prefixOp2, p2, false)
	buf := e.Buffer("s1")
	if buf.tailRequested || buf.PendingCount() != 0 {
		t.Fatalf("expected tailRequested=false and pending=0, got tailRequested=%v pending=%d", buf.tailRequested, buf.PendingCount())
	}
	if shown := buf.ShownEvents(); len(shown) != 1200 {
		t.Fatalf("expected ShownEvents [1..1200], got len=%d", len(shown))
	}
	// Now live contiguous direct event 1201 matches prefixLen+1 and is appended immediately.
	e.HandleEvent(&corev1.Event{
		NowMs: now + 25,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        readPCID,
				RawEnvelope: mustMarshal(sealer.sealDirectEvent("s1", 1201, m1Actor)),
			},
		}}},
	})
	if shown := buf.ShownEvents(); len(shown) != 1201 {
		t.Fatalf("expected ShownEvents [1..1201] after next contiguous direct event, got len=%d", len(shown))
	}
}

func TestDirectStrictNextAndServerGapErrorClear(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	fx, legID, listsOps := startAndConnect(t, e, now)
	client := directActorFrom(t, fx.Client)
	m1Actor := directActorFrom(t, fx.Machines[0])
	m1 := fx.M1
	deliverRefreshRelay(e, now+40, listsOps,
		[]*v1.Machine{fx.MachineWire(m1, true, 0, nil)},
		[]*v1.RemoteSession{fx.SessionWire("s1", m1, 1, now, 0, nil, nil)},
		nil, nil,
	)
	_, watchRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 50,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true}}}},
	})
	var cacheOp uint64
	for _, eff := range watchRes.Effects {
		if cr := eff.GetStorage().GetCacheRead().GetEvents(); cr != nil {
			cacheOp = cr.OpId
		}
	}
	_, loadedRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 60,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cacheOp, SessionId: "s1"}}}},
	})
	fetchOp, _ := testrelay.FindGetEventsOp(loadedRes.Effects, "")
	deliverEventsPageRelay(e, now+70, fetchOp, []*v1.StoredEvent{fx.StoredEventWire("s1", 1, nil)}, false)
	readPCID, hsNow, sealer := connectDirectForExistingEngine(t, e, now+75, client, m1Actor)
	now = hsNow

	// Direct frames [1, 2, 4] when prefix=1 accept only contiguous 2 and drop gapped 4;
	// direct [1] (already in prefix) is also ignored.
	env2 := sealer.sealDirectEvent("s1", 2, m1Actor)
	for _, ev := range []*v1.Envelope{
		sealer.sealDirectEvent("s1", 1, m1Actor),
		env2,
		sealer.sealDirectEvent("s1", 4, m1Actor),
	} {
		e.HandleEvent(&corev1.Event{
			NowMs: now + 10,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
				DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
					PcId:        readPCID,
					RawEnvelope: mustMarshal(ev),
				},
			}}},
		})
	}
	buf := e.Buffer("s1")
	if buf.PrefixLen() != 2 || buf.PendingCount() != 0 {
		t.Fatalf("expected prefix=2 pending=0, got prefix=%d pending=%d", buf.PrefixLen(), buf.PendingCount())
	}

	// Relay EventsAppended([2]) clears fetchErrorReason when ServerLastSeq=2 and !hasServerGap(2).
	buf.fetchErrorReason = world.PlainReason("fetch error")
	_, appRes := e.HandleEvent(&corev1.Event{
		NowMs: now + 90,
		Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
			Kind: &v1.ServerFrame_EventsAppended{
				EventsAppended: &v1.EventsAppended{
					SessionId: "s1",
					Events:    []*v1.StoredEvent{{Seq: 2, Envelope: env2}},
				},
			},
		}),
	})
	if !buf.fetchErrorReason.IsZero() {
		t.Fatalf("expected fetchErrorReason cleared when !hasServerGap")
	}
	if op, _ := testrelay.FindGetEventsOp(appRes.Effects, ""); op != 0 {
		t.Fatalf("must not fire premature GetEvents when ServerLastSeq=2")
	}
}

func TestStreamFrameDeviceAndMachineSecuritySync(t *testing.T) {
	now := int64(1700000000000)
	cSelf := newSyncTestActor(t, 51)
	cKnown := newSyncTestActor(t, 52)
	mKnown := newSyncTestActor(t, 53)
	mArchive := newSyncTestActor(t, 54)
	recActor := newSyncTestActor(t, 55)
	actors := map[string]syncTestActor{cSelf.id: cSelf, cKnown.id: cKnown, mKnown.id: mKnown, mArchive.id: mArchive}
	dom := devicesec.Digest("stream-sync-dom", []byte{1})
	sec1 := bytes.Repeat([]byte{0x11}, 32)
	sec2 := bytes.Repeat([]byte{0x22}, 32)
	sec3 := bytes.Repeat([]byte{0x33}, 32)
	sec4 := bytes.Repeat([]byte{0x44}, 32)
	sec5 := bytes.Repeat([]byte{0x55}, 32)
	s0, s0Raw := buildSyncPQGenesis(t, cSelf.id, dom, cSelf, recActor, sec1, uint64(now))
	gen, _ := s0.Hash()
	s1, s1Raw := buildSyncPQNextState(t, s0, cSelf, []devicesec.Member{
		cSelf.member(devicesec.Client),
		cKnown.member(devicesec.Client),
	}, nil, sec1, sec2, uint64(now+1), actors)
	s2, s2Raw := buildSyncPQNextState(t, s1, cSelf, []devicesec.Member{
		cSelf.member(devicesec.Client),
		cKnown.member(devicesec.Client),
		mKnown.member(devicesec.Machine),
	}, nil, sec2, sec3, uint64(now+2), actors)
	s3, s3Raw := buildSyncPQNextState(t, s2, cSelf, []devicesec.Member{
		cSelf.member(devicesec.Client),
		cKnown.member(devicesec.Client),
		mKnown.member(devicesec.Machine),
		mArchive.member(devicesec.Machine),
	}, nil, sec3, sec4, uint64(now+3), actors)
	_, s4Raw := buildSyncPQNextState(t, s3, cSelf, []devicesec.Member{
		cSelf.member(devicesec.Client),
		cKnown.member(devicesec.Client),
		mKnown.member(devicesec.Machine),
	}, []string{mArchive.id}, sec4, sec5, uint64(now+4), actors)

	setup := func() (*Engine, uint64) {
		e := NewEngine()
		bootstrapTestSecurityRecord(t, e, cSelf, now, &security.PersistedRecord{
			Pin:      devicesec.Pin{Account: cSelf.id, Domain: dom, Genesis: gen},
			MemberID: cSelf.id,
			Member:   true,
			Server:   "https://relay.example.com",
			States:   [][]byte{s0Raw, s1Raw, s2Raw, s3Raw, s4Raw},
			FloorMs:  now + 100_000,
		}, "tok-stream")
		e.running = true
		e.legID = 7
		return e, 7
	}

	cases := []struct {
		name     string
		frame    *v1.ServerFrame
		wantSync bool
	}{
		{
			name: "new_machine_device_updated",
			frame: &v1.ServerFrame{
				Kind: &v1.ServerFrame_DeviceUpdated{
					DeviceUpdated: &v1.DeviceUpdated{Device: &v1.Device{Id: "m-new", Kind: v1.DeviceKind_DEVICE_KIND_MACHINE}},
				},
			},
			wantSync: true,
		},
		{
			name: "trusted_machine_device_updated",
			frame: &v1.ServerFrame{
				Kind: &v1.ServerFrame_DeviceUpdated{
					DeviceUpdated: &v1.DeviceUpdated{Device: &v1.Device{Id: mKnown.id, Kind: v1.DeviceKind_DEVICE_KIND_MACHINE}},
				},
			},
			wantSync: false,
		},
		{
			name: "new_client_device_updated",
			frame: &v1.ServerFrame{
				Kind: &v1.ServerFrame_DeviceUpdated{
					DeviceUpdated: &v1.DeviceUpdated{Device: &v1.Device{Id: "c-new", Kind: v1.DeviceKind_DEVICE_KIND_CLIENT}},
				},
			},
			wantSync: true,
		},
		{
			name: "trusted_client_device_updated",
			frame: &v1.ServerFrame{
				Kind: &v1.ServerFrame_DeviceUpdated{
					DeviceUpdated: &v1.DeviceUpdated{Device: &v1.Device{Id: cKnown.id, Kind: v1.DeviceKind_DEVICE_KIND_CLIENT}},
				},
			},
			wantSync: false,
		},
		{
			name: "untrusted_online_machine_updated",
			frame: &v1.ServerFrame{
				Kind: &v1.ServerFrame_MachineUpdated{
					MachineUpdated: &v1.MachineUpdated{Machine: &v1.Machine{Id: "m-new", Online: true}},
				},
			},
			wantSync: true,
		},
		{
			name: "untrusted_offline_machine_updated",
			frame: &v1.ServerFrame{
				Kind: &v1.ServerFrame_MachineUpdated{
					MachineUpdated: &v1.MachineUpdated{Machine: &v1.Machine{Id: "m-off", Online: false}},
				},
			},
			wantSync: false,
		},
		{
			name: "trusted_online_machine_updated",
			frame: &v1.ServerFrame{
				Kind: &v1.ServerFrame_MachineUpdated{
					MachineUpdated: &v1.MachineUpdated{Machine: &v1.Machine{Id: mKnown.id, Online: true}},
				},
			},
			wantSync: false,
		},
		{
			name: "archive_online_machine_updated",
			frame: &v1.ServerFrame{
				Kind: &v1.ServerFrame_MachineUpdated{
					MachineUpdated: &v1.MachineUpdated{Machine: &v1.Machine{Id: mArchive.id, Online: true}},
				},
			},
			wantSync: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, legID := setup()
			_, res := e.HandleEvent(&corev1.Event{
				NowMs:  now + 10,
				Domain: testrelay.RawFrame(legID, tc.frame),
			})
			var syncOp uint64
			for _, eff := range res.Effects {
				if sr := eff.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
					syncOp = sr.OpId
				}
			}
			if tc.wantSync && syncOp == 0 {
				t.Fatalf("expected GET_SECURITY_STATES RelayRpcEffect for %s", tc.name)
			}
			if !tc.wantSync && syncOp != 0 {
				t.Fatalf("unexpected GET_SECURITY_STATES RelayRpcEffect op=%d for %s", syncOp, tc.name)
			}
		})
	}

	// Verify end-to-end core flow: untrusted direct events are dropped before sync refresh,
	// and accepted with a valid confirmed direct PC after security refresh adds the newly paired machine.
	e, legID := setup()
	client := newDirectTestActor(t, 61, 1)
	mNewActor := newDirectTestActor(t, 62, 2)
	mNew := mNewActor.id
	e.w.LivePushConnected = true
	e.HandleEvent(&corev1.Event{
		NowMs: now + 5,
		Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
			Kind: &v1.ServerFrame_SessionUpdated{
				SessionUpdated: &v1.SessionUpdated{Session: &v1.RemoteSession{SessionId: "s-new", MachineId: mNew, UpdatedMs: now}},
			},
		}),
	})
	_, watchRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 6,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-new", Watched: true}}}},
	})
	var cacheOp uint64
	for _, eff := range watchRes.Effects {
		if cr := eff.GetStorage().GetCacheRead().GetEvents(); cr != nil {
			cacheOp = cr.OpId
		}
	}
	e.HandleEvent(&corev1.Event{
		NowMs:  now + 7,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cacheOp, SessionId: "s-new"}}}},
	})
	e.HandleEvent(&corev1.Event{
		NowMs: now + 8,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        0,
				RawEnvelope: mustMarshal(&v1.Envelope{Ciphertext: mustMarshal((&v1.Event{Seq: 1, SessionId: "s-new"}))}),
			},
		}}},
	})
	buf := e.Buffer("s-new")
	if buf.PrefixLen() != 0 {
		t.Fatalf("expected untrusted %s direct event to be dropped before security refresh, got prefix=%d", mNew, buf.PrefixLen())
	}
	_, devRes := e.HandleEvent(&corev1.Event{
		NowMs: now + 8,
		Domain: testrelay.RawFrame(legID, &v1.ServerFrame{
			Kind: &v1.ServerFrame_DeviceUpdated{
				DeviceUpdated: &v1.DeviceUpdated{Device: &v1.Device{Id: mNew, Kind: v1.DeviceKind_DEVICE_KIND_MACHINE}},
			},
		}),
	})
	var secOp uint64
	for _, eff := range devRes.Effects {
		if sr := eff.GetTransport().GetRelayRpc(); sr != nil && sr.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
			secOp = sr.OpId
		}
	}
	if secOp == 0 {
		t.Fatalf("expected GET_SECURITY_STATES RelayRpcEffect on DeviceUpdated")
	}
	readPCID, hsNow, sealer := connectDirectForExistingEngine(t, e, now+10, client, mNewActor)
	e.HandleEvent(&corev1.Event{
		NowMs: hsNow + 5,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectDcMessageReceived{
			DirectDcMessageReceived: &corev1.DirectDcMessageReceivedEvent{
				PcId:        readPCID,
				RawEnvelope: mustMarshal(sealer.sealDirectEvent("s-new", 1, mNewActor)),
			},
		}}},
	})
	if buf.PrefixLen() != 1 {
		t.Fatalf("expected direct event from %s to be ingested after SecuritySnapshot refresh, got prefix=%d", mNew, buf.PrefixLen())
	}
}

func TestEventRevMonotonicAcrossTrimHistoryAndSnapshotCache(t *testing.T) {
	now := int64(1_700_000_000_000)
	e := NewEngine()
	fx, _, listsOps := startAndConnect(t, e, now)
	deliverRefreshRelay(e, now+40, listsOps,
		[]*v1.Machine{fx.MachineWire(fx.M1, true, 0, nil)},
		[]*v1.RemoteSession{fx.SessionWire("s1", fx.M1, 1, now, 0, nil, nil)},
		nil, nil,
	)
	_, watchRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 50,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true}}}},
	})
	var cacheOp uint64
	for _, eff := range watchRes.Effects {
		if cr := eff.GetStorage().GetCacheRead().GetEvents(); cr != nil {
			cacheOp = cr.OpId
		}
	}
	cachedEv := fx.StoredEventWire("s1", 1, &v1.Event{Seq: 1, SessionId: "s1", Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "hi"}}})
	e.HandleEvent(&corev1.Event{
		NowMs: now + 60,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{
				OpId:      cacheOp,
				SessionId: "s1",
				RawEvents: testrelay.MustRawSlice([]*v1.StoredEvent{cachedEv}),
			},
		}}},
	})

	snap1 := e.SessionSnapshot("s1")
	snap2 := e.SessionSnapshot("s1")
	if snap1.EventRev == 0 || snap1.EventRev != snap2.EventRev {
		t.Fatalf("expected positive stable EventRev, got %d vs %d", snap1.EventRev, snap2.EventRev)
	}
	if snap1.Projection == nil || snap1.Projection != snap2.Projection {
		t.Fatalf("expected cached ProjectionState pointer reuse across snapshots")
	}

	// Unwatch and advance monotonic clock past HistoryIdleMs so trimHistory evicts buffer.
	e.HandleEvent(&corev1.Event{
		NowMs:  now + 70,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: false}}}},
	})
	e.HandleEvent(&corev1.Event{
		NowMs:  now + HistoryIdleMs + 1000,
		MonoMs: e.MonoMs() + HistoryIdleMs + 1000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{TimerFired: &corev1.TimerFiredEvent{
			TimerId: e.timers[timerKey{kind: corev1.TimerKind_TIMER_KIND_HISTORY_SWEEP}].id,
			Kind:    corev1.TimerKind_TIMER_KIND_HISTORY_SWEEP,
		}}}},
	})
	if e.Buffer("s1") != nil {
		t.Fatalf("expected trimHistory to evict idle buffer")
	}

	// Re-watch s1: new EventBuffer must receive strictly higher EventRev than snap1.EventRev.
	_, reWatchRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + HistoryIdleMs + 1001,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true}}}},
	})
	var cacheOp2 uint64
	for _, eff := range reWatchRes.Effects {
		if cr := eff.GetStorage().GetCacheRead().GetEvents(); cr != nil {
			cacheOp2 = cr.OpId
		}
	}
	e.HandleEvent(&corev1.Event{
		NowMs: now + HistoryIdleMs + 1002,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
			CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{
				OpId:      cacheOp2,
				SessionId: "s1",
				RawEvents: testrelay.MustRawSlice([]*v1.StoredEvent{cachedEv}),
			},
		}}},
	})
	snap3 := e.SessionSnapshot("s1")
	if snap3.EventRev <= snap1.EventRev {
		t.Fatalf("expected EventRev to remain monotonic across trimHistory eviction (%d <= %d)", snap3.EventRev, snap1.EventRev)
	}
}

func TestTerminalReadyAndWaitingView(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	fx, legID, listsOps := startAndConnect(t, e, now)

	deliverRefreshRelay(e, now+20, listsOps,
		[]*v1.Machine{fx.MachineWire(fx.M1, false, 0, &v1.MachineMeta{Hostname: "MacStudio"})},
		[]*v1.RemoteSession{fx.SessionWire("s1", fx.M1, 1, 0, 0, nil, nil)},
		nil, nil,
	)
	// 1. Relay connected: terminal_ready=true even if machine presence says offline.
	snap1 := e.SessionSnapshot("s1")
	if !e.machineTerminalReady(fx.M1) || !snap1.TerminalReady || snap1.TerminalWaiting {
		t.Fatalf("expected terminal_ready=true when relay connected, got snap=%+v", snap1)
	}
	if lists.MachineName(snap1.Machine, fx.M1) != "MacStudio" {
		t.Fatalf("expected DisplayName=MacStudio, got %q", lists.MachineName(snap1.Machine, fx.M1))
	}

	// 2. Relay drops -> enters displayGrace: terminal_ready=false, terminal_waiting=true.
	e.HandleEvent(&corev1.Event{
		NowMs:  now + 100,
		MonoMs: now + 100,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
			StreamClosed: &corev1.StreamClosedEvent{LegId: legID, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_DISCONNECTED},
		}}},
	})
	snap2 := e.SessionSnapshot("s1")
	if e.machineTerminalReady(fx.M1) || snap2.TerminalReady || !snap2.TerminalWaiting {
		t.Fatalf("expected terminal_ready=false terminal_waiting=true during displayGrace, got snap=%+v", snap2)
	}

	// 3. Direct ready overrides relay disconnect: terminal_ready=true, terminal_waiting=false.
	e.directReady[fx.M1] = true
	snap3 := e.SessionSnapshot("s1")
	if !e.machineTerminalReady(fx.M1) || !snap3.TerminalReady || snap3.TerminalWaiting {
		t.Fatalf("expected terminal_ready=true when directReady, got snap=%+v", snap3)
	}

	// 4. Direct drops and displayGrace expires -> terminal_ready=false, terminal_waiting=false.
	e.directReady[fx.M1] = false
	e.HandleEvent(&corev1.Event{
		NowMs:  now + 100 + DisplayGraceMs + 100,
		MonoMs: now + 100 + DisplayGraceMs + 100,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{ClockUpdated: &corev1.LocalCalendar{NowMs: now + 100 + DisplayGraceMs + 100}}}},
	})
	snap4 := e.SessionSnapshot("s1")
	if e.machineTerminalReady(fx.M1) || snap4.TerminalReady || snap4.TerminalWaiting {
		t.Fatalf("expected terminal_ready=false terminal_waiting=false after grace expires, got snap=%+v", snap4)
	}
}

func TestCommandPriorUnknownRetriesThroughMachineOfflineRefusal(t *testing.T) {
	e := NewEngine()
	now := int64(1_700_000_000_000)
	mono := int64(10_000)
	ids, fs := seedEntropy(20)
	e.HandleEvent(&corev1.Event{
		NowMs:      now,
		MonoMs:     mono,
		RandomIds:  ids,
		UnitFloats: fs,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "c1",
					AuthorityDeviceId: "c1",
					LeaseEndMs:        now + 86_400_000,
					TrustedMachineIds: []string{"m1"},
				},
				Machines: []*corev1.DemoMachine{{
					MachineId: "m1",
					Online:    true,
					RawMeta:   testrelay.MustRaw(&v1.MachineMeta{Hostname: "Mac", ProtocolVersion: PeerVersion}),
				}},
			},
		}}},
	})
	startDemoConnected(e, now+10, mono+10)

	prev, ctx := e.BeginStep()
	reqID, dispatched := e.SubmitCommand(ctx, SubmitCommandParams{
		SlotKey:   "upload-complete:m1:tr-1",
		MachineID: "m1",
		Command: &v1.Command{
			Kind: &v1.Command_CommitBlobWrite{
				CommitBlobWrite: &v1.CommitBlobWriteRequest{TransferId: "tr-1"},
			},
		},
	})
	step := e.EndStep(prev, ctx)
	if !dispatched || reqID == "" {
		t.Fatalf("expected CommitBlobWrite dispatched, got reqID=%q dispatched=%v", reqID, dispatched)
	}
	var att1 string
	for _, ef := range step.Effects {
		if dc := ef.GetTransport().GetDispatchCommand(); dc != nil {
			att1 = dc.AttemptId
		}
	}
	if att1 == "" {
		t.Fatalf("missing initial DispatchCommand")
	}

	// Attempt 1: server returns errUnknown("the machine disconnected") as deadline_exceeded.
	now += 500
	mono += 500
	_, r1 := e.HandleEvent(&corev1.Event{
		NowMs:  now,
		MonoMs: mono,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:     reqID,
				AttemptId:     att1,
				Source:        corev1.OutcomeSource_OUTCOME_SOURCE_SERVER,
				NotForwarded:  false,
				AttemptBound:  false,
				TransportCode: "deadline_exceeded",
			},
		}}},
	})
	var timer1 *corev1.ScheduleTimerEffect
	for _, ef := range r1.Effects {
		if st := ef.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_COMMAND_RETRY {
			timer1 = st
		}
	}
	if timer1 == nil {
		t.Fatalf("expected retry timer after deadline_exceeded")
	}

	// Fire retry timer -> Attempt 2 must reuse the exact same RequestID.
	now += timer1.DelayMs
	mono += timer1.DelayMs
	_, r2 := e.HandleEvent(&corev1.Event{
		NowMs:  now,
		MonoMs: mono,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: timer1.TimerId, Kind: timer1.Kind, Key: timer1.Key},
		}}},
	})
	var dc2 *corev1.DispatchCommandEffect
	for _, ef := range r2.Effects {
		if dc := ef.GetTransport().GetDispatchCommand(); dc != nil {
			dc2 = dc
		}
	}
	if dc2 == nil || dc2.RequestId != reqID || !dc2.RetryOfUnknown {
		t.Fatalf("expected retry with same RequestID %q and RetryOfUnknown=true, got %+v", reqID, dc2)
	}

	// Attempt 2 hits server while daemon is mid-reconnect -> server refuses with machine_offline (NotForwarded && AttemptBound).
	// Must NOT immediately settle Unknown; must schedule another retry within unavailable window!
	now += 200
	mono += 200
	_, r3 := e.HandleEvent(&corev1.Event{
		NowMs:  now,
		MonoMs: mono,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:     reqID,
				AttemptId:     dc2.AttemptId,
				Source:        corev1.OutcomeSource_OUTCOME_SOURCE_SERVER,
				NotForwarded:  true,
				AttemptBound:  true,
				OuterReason:   "machine_offline",
				TransportCode: "unavailable",
			},
		}}},
	})
	if len(r3.Settled) != 0 {
		t.Fatalf("prematurely settled command on machine_offline after prior unknown: %+v", r3.Settled)
	}
	var timer2 *corev1.ScheduleTimerEffect
	for _, ef := range r3.Effects {
		if st := ef.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_COMMAND_RETRY {
			timer2 = st
		}
	}
	if timer2 == nil {
		t.Fatalf("expected retry timer after machine_offline refusal on prior-unknown command")
	}

	// Fire retry timer -> Attempt 3 reuses same RequestID and receives daemon's cached COMPLETE result!
	now += timer2.DelayMs
	mono += timer2.DelayMs
	_, r4 := e.HandleEvent(&corev1.Event{
		NowMs:  now,
		MonoMs: mono,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: timer2.TimerId, Kind: timer2.Kind, Key: timer2.Key},
		}}},
	})
	var dc3 *corev1.DispatchCommandEffect
	for _, ef := range r4.Effects {
		if dc := ef.GetTransport().GetDispatchCommand(); dc != nil {
			dc3 = dc
		}
	}
	if dc3 == nil || dc3.RequestId != reqID || !dc3.RetryOfUnknown {
		t.Fatalf("expected 3rd attempt with same RequestID %q, got %+v", reqID, dc3)
	}
	_, r5 := e.HandleEvent(&corev1.Event{
		NowMs:  now + 100,
		MonoMs: mono + 100,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:         reqID,
				AttemptId:         dc3.AttemptId,
				Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
				Signed:            true,
				HashesMatch:       true,
				AttemptBound:      true,
				OuterMatchesInner: true,
				OuterOutcome:      "executed",
				OuterReason:       "executed",
				RawResult: testrelay.MustRaw(&v1.CommandResult{
					Outcome:         "executed",
					Reason:          "executed",
					ResultAvailable: true,
					Kind: &v1.CommandResult_CommitBlobWrite{
						CommitBlobWrite: &v1.CommitBlobWriteResponse{
							Status: &v1.BlobWriteStatus{
								TransferId: "tr-1",
								State:      v1.BlobWriteState_BLOB_WRITE_STATE_COMPLETE,
								Committed:  &v1.BlobWriteStatus_ImageId{ImageId: "img-1"},
							},
						},
					},
				}),
			},
		}}},
	})
	if len(r5.Settled) != 1 || r5.Settled[0].Category != outcome.Executed || r5.Settled[0].RequestID != reqID {
		t.Fatalf("expected settled Executed for %q, got %+v", reqID, r5.Settled)
	}
}

func TestSubmitCommandFinalFailuresDoNotRetry(t *testing.T) {
	for _, code := range []string{"canceled", "deadline_exceeded", "unknown", "generation_conflict"} {
		t.Run(code, func(t *testing.T) {
			e := NewEngine()
			now := int64(1_791_078_060_000)
			mono := int64(1_000)
			e.HandleEvent(&corev1.Event{
				NowMs:  now,
				MonoMs: mono,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
					SeedDemoWorld: &corev1.SeedDemoWorldEvent{
						Machines: []*corev1.DemoMachine{{
							MachineId: "m1",
							Online:    true,
							RawMeta:   testrelay.MustRaw(&v1.MachineMeta{Hostname: "Mac", ProtocolVersion: PeerVersion}),
						}},
					},
				}}},
			})
			startDemoConnected(e, now+10, mono+10)

			cmd := &v1.Command{Kind: &v1.Command_ListModels{ListModels: &v1.ListModelsRequest{}}}
			if code == "generation_conflict" {
				cmd = &v1.Command{Kind: &v1.Command_CommitBlobWrite{CommitBlobWrite: &v1.CommitBlobWriteRequest{TransferId: "tr-final"}}}
			}
			prev, ctx := e.BeginStep()
			reqID, dispatched := e.SubmitCommand(ctx, SubmitCommandParams{
				MachineID: "m1",
				Command:   cmd,
			})
			step := e.EndStep(prev, ctx)
			if !dispatched || reqID == "" {
				t.Fatalf("expected dispatch for %s", code)
			}
			var dc *corev1.DispatchCommandEffect
			for _, ef := range step.Effects {
				if d := ef.GetTransport().GetDispatchCommand(); d != nil {
					dc = d
				}
			}
			if dc == nil {
				t.Fatalf("missing DispatchCommandEffect for %s", code)
			}

			_, r1 := e.HandleEvent(&corev1.Event{
				NowMs:  now + 200,
				MonoMs: mono + 200,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
					CommandOutcome: &corev1.CommandOutcomeEvent{
						RequestId:         reqID,
						AttemptId:         dc.AttemptId,
						Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
						Signed:            true,
						HashesMatch:       true,
						AttemptBound:      true,
						OuterMatchesInner: true,
						OuterOutcome:      "executed",
						OuterReason:       code,
						RawResult: testrelay.MustRaw(&v1.CommandResult{
							Outcome:         "executed",
							Reason:          code,
							ResultAvailable: true,
							ErrorCode:       code,
							ErrorMessage:    "failure",
						}),
					},
				}}},
			})
			for _, ef := range r1.Effects {
				if st := ef.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_COMMAND_RETRY {
					t.Fatalf("final error %s must not schedule retry: %+v", code, st)
				}
				if ef.GetTransport().GetDispatchCommand() != nil {
					t.Fatalf("final error %s must not re-dispatch immediately", code)
				}
			}
			if len(r1.Settled) != 1 || r1.Settled[0].ErrorCode != code {
				t.Fatalf("expected settled ErrorCode=%q, got %+v", code, r1.Settled)
			}
		})
	}
}

func TestSubmitCommandEnvelopeSessionIDScope(t *testing.T) {
	e := NewEngine()
	now := int64(1_791_078_060_000)
	mono := int64(1_000)
	e.HandleEvent(&corev1.Event{
		NowMs:  now,
		MonoMs: mono,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: []*corev1.DemoMachine{{
					MachineId: "m1",
					Online:    true,
					RawMeta:   testrelay.MustRaw(&v1.MachineMeta{Hostname: "Mac", ProtocolVersion: PeerVersion}),
				}},
			},
		}}},
	})
	startDemoConnected(e, now+10, mono+10)

	prev1, ctx1 := e.BeginStep()
	_, ok1 := e.SubmitCommand(ctx1, SubmitCommandParams{
		MachineID: "m1",
		SessionID: "s1",
		Command:   &v1.Command{Kind: &v1.Command_OpenTerminal{OpenTerminal: &v1.OpenTerminalRequest{SessionId: "s1", StreamId: "stream-1"}}},
	})
	step1 := e.EndStep(prev1, ctx1)

	prev2, ctx2 := e.BeginStep()
	_, ok2 := e.SubmitCommand(ctx2, SubmitCommandParams{
		MachineID: "m1",
		SessionID: "",
		Command:   &v1.Command{Kind: &v1.Command_Schedule{Schedule: &v1.ScheduleRequest{Operation: "list", SessionId: "s1"}}},
	})
	step2 := e.EndStep(prev2, ctx2)

	if !ok1 || !ok2 {
		t.Fatalf("expected both commands dispatched, got ok1=%v ok2=%v", ok1, ok2)
	}
	var got []string
	for _, st := range []StepResult{step1, step2} {
		for _, ef := range st.Effects {
			if dc := ef.GetTransport().GetDispatchCommand(); dc != nil {
				got = append(got, dc.SessionId)
			}
		}
	}
	if len(got) != 2 || got[0] != "s1" || got[1] != "" {
		t.Fatalf("expected dispatch SessionIds [\"s1\", \"\"], got %q", got)
	}
}

// Regression guard (#4): prevents sending incompatible wire commands to older/newer daemons
// or swapping DaemonOutOfDate vs ClientOutOfDate directions during command preflight.
func TestCommandProtocolMismatchPreSendGuard(t *testing.T) {
	now := int64(1_791_078_100_000)
	cases := []struct {
		name           string
		protocol       uint32
		wantDispatched bool
		wantDaemonOld  bool
		wantClientOld  bool
		wantReason     world.Reason
	}{
		{
			name:           "daemon_older_blocks_before_wire",
			protocol:       PeerVersion - 1,
			wantDispatched: false,
			wantDaemonOld:  true,
			wantReason:     world.Reason{Kind: world.ReasonDaemonOutOfDate, Param: "fake-mac"},
		},
		{
			name:           "daemon_newer_blocks_before_wire",
			protocol:       PeerVersion + 1,
			wantDispatched: false,
			wantClientOld:  true,
			wantReason:     world.Reason{Kind: world.ReasonClientOutOfDate},
		},
		{
			name:           "matching_protocol_dispatches",
			protocol:       PeerVersion,
			wantDispatched: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := NewEngine()
			fx, _, ops := startAndConnect(t, e, now)
			mWire := fx.MachineWire(fx.M1, true, now+40, &v1.MachineMeta{
				Hostname:        "fake-mac.local",
				Os:              "darwin",
				Home:            "/Users/me",
				ProtocolVersion: tc.protocol,
			})
			sWire := fx.SessionWire("s1", fx.M1, 1, now+40, 0, &v1.Session{
				Id:     "s1",
				Cwd:    "/Users/me/Code/foo",
				Title:  "initial",
				Status: v1.SessionStatus_SESSION_STATUS_IDLE,
			}, nil)
			res := deliverRefreshRelay(e, now+50, ops, []*v1.Machine{mWire}, []*v1.RemoteSession{sWire}, nil, nil)
			fx.Pump(dispatchEngine(e), now+55, res.Effects)

			var gotM *lists.Machine
			for _, m := range e.World().World.Machines {
				if m.ID == fx.M1 {
					gotM = m
				}
			}
			if gotM == nil {
				t.Fatalf("machine %s missing from world state", fx.M1)
			}
			if gotM.DaemonOutOfDate != tc.wantDaemonOld || gotM.ClientOutOfDate != tc.wantClientOld {
				t.Fatalf("protocol=%d flags mismatch: got daemonOld=%v clientOld=%v, want %v/%v",
					tc.protocol, gotM.DaemonOutOfDate, gotM.ClientOutOfDate, tc.wantDaemonOld, tc.wantClientOld)
			}

			prev, ctx := e.BeginStep()
			_, dispatched := e.SubmitCommand(ctx, SubmitCommandParams{
				SlotKey:   "rename:s1",
				MachineID: fx.M1,
				SessionID: "s1",
				Command: &v1.Command{Kind: &v1.Command_RenameSession{
					RenameSession: &v1.RenameSessionRequest{SessionId: "s1", Title: "Updated Title"},
				}},
			})
			step := e.EndStep(prev, ctx)
			pumped := fx.Pump(dispatchEngine(e), now+60, step.Effects)
			allEffs := append(slices.Clone(step.Effects), pumped...)

			if dispatched != tc.wantDispatched {
				t.Fatalf("dispatched=%v, want %v (settled=%+v)", dispatched, tc.wantDispatched, step.Settled)
			}
			fwdRPC := testrelay.FindRelayRpc(allEffs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD)
			if !tc.wantDispatched {
				if fwdRPC != nil {
					t.Fatalf("protocol mismatch must send zero Forward RPCs, got %+v", fwdRPC)
				}
				for _, ef := range allEffs {
					if ef.GetTransport().GetDispatchCommand() != nil || ef.GetTransport().GetDirectDcSendMessage() != nil {
						t.Fatalf("protocol mismatch must emit zero command transport effects, got %+v", ef)
					}
				}
				if len(step.Settled) != 1 {
					t.Fatalf("expected 1 settled command, got %+v", step.Settled)
				}
				got := step.Settled[0]
				if got.Category != outcome.NotSent || got.ErrorCode != errCodeFailedPrecond || got.ErrorReason != tc.wantReason || got.Frozen {
					t.Fatalf("unexpected settled mismatch outcome: %+v (want NotSent/%s/%+v)", got, errCodeFailedPrecond, tc.wantReason)
				}
				return
			}
			if fwdRPC == nil {
				t.Fatalf("matching protocol expected Forward RPC, got effects=%+v", allEffs)
			}
			if len(step.Settled) != 0 {
				t.Fatalf("matching protocol must not settle synchronously, got %+v", step.Settled)
			}
		})
	}

	for _, drift := range []struct {
		name     string
		protocol uint32
	}{
		{name: "prior_unknown_then_daemon_older", protocol: PeerVersion - 1},
		{name: "prior_unknown_then_daemon_newer", protocol: PeerVersion + 1},
	} {
		t.Run(drift.name, func(t *testing.T) {
			e := NewEngine()
			fx, legID, ops := startAndConnect(t, e, now)
			mWire := fx.MachineWire(fx.M1, true, now+40, &v1.MachineMeta{
				Hostname:        "fake-mac.local",
				ProtocolVersion: PeerVersion,
			})
			res := deliverRefreshRelay(e, now+50, ops, []*v1.Machine{mWire}, nil, nil, nil)
			fx.Pump(dispatchEngine(e), now+55, res.Effects)

			// Seed a frozen unknown attempt on slot "rename:s1" by letting an in-flight forward fail without proof.
			prev1, ctx1 := e.BeginStep()
			reqID, ok := e.SubmitCommand(ctx1, SubmitCommandParams{
				SlotKey:   "rename:s1",
				MachineID: fx.M1,
				SessionID: "s1",
				Command: &v1.Command{Kind: &v1.Command_RenameSession{
					RenameSession: &v1.RenameSessionRequest{SessionId: "s1", Title: "Updated Title"},
				}},
			})
			step1 := e.EndStep(prev1, ctx1)
			if !ok || reqID == "" {
				t.Fatalf("expected initial matching command to dispatch")
			}
			pumped1 := fx.Pump(dispatchEngine(e), now+60, step1.Effects)
			fwd := testrelay.FindRelayRpc(pumped1, corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD)
			if fwd == nil {
				t.Fatalf("expected Forward RPC for initial send")
			}
			_, failRes := e.HandleEvent(&corev1.Event{
				NowMs: now + 70,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
					RelayRpcResult: &corev1.RelayRpcResultEvent{
						OpId:               fwd.OpId,
						TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
						DiagnosticMessage:  "transport drop",
					},
				}}},
			})
			if len(failRes.Settled) != 1 || failRes.Settled[0].Category != outcome.Unknown || !failRes.Settled[0].Frozen {
				t.Fatalf("expected initial transport drop to freeze as Unknown, got %+v", failRes.Settled)
			}

			// Machine reports drifted protocol version over stream update.
			driftedWire := fx.MachineWire(fx.M1, true, now+80, &v1.MachineMeta{
				Hostname:        "fake-mac.local",
				ProtocolVersion: drift.protocol,
			})
			_, updRes := e.HandleEvent(&corev1.Event{
				NowMs: now + 80,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
					StreamRawFrame: &corev1.StreamRawFrameEvent{
						LegId: legID,
						RawServerFrame: testrelay.MarshalStd(&v1.ServerFrame{
							Kind: &v1.ServerFrame_MachineUpdated{MachineUpdated: &v1.MachineUpdated{Machine: driftedWire}},
						}),
					},
				}}},
			})
			fx.Pump(dispatchEngine(e), now+85, updRes.Effects)

			prev2, ctx2 := e.BeginStep()
			retryID, dispatched2 := e.SubmitCommand(ctx2, SubmitCommandParams{
				SlotKey:   "rename:s1",
				MachineID: fx.M1,
				SessionID: "s1",
				Command: &v1.Command{Kind: &v1.Command_RenameSession{
					RenameSession: &v1.RenameSessionRequest{SessionId: "s1", Title: "Updated Title"},
				}},
			})
			step2 := e.EndStep(prev2, ctx2)
			pumped2 := fx.Pump(dispatchEngine(e), now+90, step2.Effects)
			allEffs2 := append(slices.Clone(step2.Effects), pumped2...)

			if dispatched2 || retryID != reqID {
				t.Fatalf("expected frozen retry blocked on same reqID %q, got dispatched=%v id=%q", reqID, dispatched2, retryID)
			}
			if testrelay.FindRelayRpc(allEffs2, corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD) != nil {
				t.Fatalf("drifted protocol retry must not emit Forward")
			}
			if len(step2.Settled) != 1 ||
				step2.Settled[0].Category != outcome.Unknown ||
				step2.Settled[0].ErrorCode != errCodeUnknown ||
				step2.Settled[0].ErrorReason.Kind != world.ReasonPreviousOutcomeUnknown ||
				!step2.Settled[0].Frozen {
				t.Fatalf("expected Unknown/ReasonPreviousOutcomeUnknown/Frozen on drifted retry, got %+v", step2.Settled)
			}
		})
	}
}

// Regression guard (#1): prevents a hanging stream handshake from leaving the sync engine stuck
// in connecting=true forever without closing the stalled leg or scheduling backoff, and ensures
// RECONNECT_NOW replaces an active or pending attempt with a fresh leg.
func TestStreamOpenTimeoutClosesHangingLegAndReconnectNowReplaces(t *testing.T) {
	now := int64(1_791_078_200_000)
	mono := int64(1_000)
	e := NewEngine()
	fx := testrelay.New(t, now)
	fx.Bootstrap(dispatchEngine(e), now)
	e.secEngine.SetAuthToken("tok-1", now+7*86_400_000)

	findTimer := func(effs []*corev1.Effect, kind corev1.TimerKind) *corev1.ScheduleTimerEffect {
		for _, ef := range effs {
			if st := ef.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == kind {
				return st
			}
		}
		return nil
	}
	findCancelTimer := func(effs []*corev1.Effect, kind corev1.TimerKind, id uint64) bool {
		for _, ef := range effs {
			if ct := ef.GetLifecycle().GetCancelTimer(); ct != nil && ct.Kind == kind && (id == 0 || ct.TimerId == id) {
				return true
			}
		}
		return false
	}
	findOpenStream := func(effs []*corev1.Effect) *corev1.OpenStreamEffect {
		for _, ef := range effs {
			if os := ef.GetTransport().GetOpenStream(); os != nil {
				return os
			}
		}
		return nil
	}
	findCloseStream := func(effs []*corev1.Effect) *corev1.CloseStreamEffect {
		for _, ef := range effs {
			if cs := ef.GetTransport().GetCloseStream(); cs != nil {
				return cs
			}
		}
		return nil
	}

	ids, fs := seedEntropy(16)
	_, startRes := e.HandleEvent(&corev1.Event{
		NowMs:      now,
		MonoMs:     mono,
		RandomIds:  ids,
		UnitFloats: fs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	open1 := findOpenStream(startRes.Effects)
	openTimer1 := findTimer(startRes.Effects, corev1.TimerKind_TIMER_KIND_STREAM_OPEN)
	if open1 == nil || open1.TimeoutMs != StreamOpenTimeoutMs {
		t.Fatalf("expected OpenStreamEffect with TimeoutMs=%d, got %+v", StreamOpenTimeoutMs, open1)
	}
	if openTimer1 == nil || openTimer1.DelayMs != StreamOpenTimeoutMs {
		t.Fatalf("expected TIMER_KIND_STREAM_OPEN scheduled for %dms, got %+v", StreamOpenTimeoutMs, openTimer1)
	}

	// 13s into the handshake (< 15s timeout): leg1 remains open and connecting.
	_, tick13 := e.HandleEvent(&corev1.Event{
		NowMs:  now + 13_000,
		MonoMs: mono + 13_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
			ClockUpdated: &corev1.LocalCalendar{NowMs: now + 13_000},
		}}},
	})
	if findCloseStream(tick13.Effects) != nil || !e.connecting || e.legID != open1.LegId {
		t.Fatalf("leg1 must remain open before 15s timeout: connecting=%v legID=%d effects=%+v", e.connecting, e.legID, tick13.Effects)
	}

	// At 15s: firing TIMER_KIND_STREAM_OPEN closes leg1, marks offline with timeout reason, and schedules reconnect backoff.
	_, timeoutRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + StreamOpenTimeoutMs,
		MonoMs: mono + StreamOpenTimeoutMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: openTimer1.TimerId, Kind: corev1.TimerKind_TIMER_KIND_STREAM_OPEN},
		}}},
	})
	close1 := findCloseStream(timeoutRes.Effects)
	if close1 == nil || close1.LegId != open1.LegId {
		t.Fatalf("expected CloseStreamEffect for leg %d on stream-open timeout, got %+v", open1.LegId, close1)
	}
	if findOpenStream(timeoutRes.Effects) != nil {
		t.Fatalf("stream-open timeout must back off rather than immediately opening a second stream")
	}
	if e.connecting || e.legID != 0 || e.w.World.Connection != lists.ConnOffline {
		t.Fatalf("expected offline after stream-open timeout, got connecting=%v leg=%d conn=%v", e.connecting, e.legID, e.w.World.Connection)
	}
	if e.w.ConnectionReason.Kind != world.ReasonConnectionTimedOutReconnecting {
		t.Fatalf("expected ReasonConnectionTimedOutReconnecting, got %+v", e.w.ConnectionReason)
	}
	reconnTimer1 := findTimer(timeoutRes.Effects, corev1.TimerKind_TIMER_KIND_RECONNECT)
	if reconnTimer1 == nil || reconnTimer1.DelayMs <= 0 {
		t.Fatalf("expected positive TIMER_KIND_RECONNECT backoff after timeout, got %+v", reconnTimer1)
	}

	// Network drops and returns quickly: backoff is retained (schedules reconnect timer instead of immediate OpenStream).
	_, netOff := e.HandleEvent(&corev1.Event{
		NowMs:  now + 15_100,
		MonoMs: mono + 15_100,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
			NetworkChanged: &corev1.NetworkChangedEvent{Available: false, Signature: "wifi-1"},
		}}},
	})
	if !findCancelTimer(netOff.Effects, corev1.TimerKind_TIMER_KIND_RECONNECT, reconnTimer1.TimerId) {
		t.Fatalf("expected NetworkChanged(false) to cancel pending reconnect timer")
	}
	_, netOn := e.HandleEvent(&corev1.Event{
		NowMs:  now + 15_200,
		MonoMs: mono + 15_200,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
			NetworkChanged: &corev1.NetworkChangedEvent{Available: true, Signature: "wifi-2"},
		}}},
	})
	if findOpenStream(netOn.Effects) != nil {
		t.Fatalf("network return during backoff must retain backoff rather than opening immediately")
	}
	reconnTimer2 := findTimer(netOn.Effects, corev1.TimerKind_TIMER_KIND_RECONNECT)
	if reconnTimer2 == nil || reconnTimer2.DelayMs <= 0 {
		t.Fatalf("expected TIMER_KIND_RECONNECT re-scheduled with remaining backoff, got %+v", reconnTimer2)
	}

	// Explicit RECONNECT_NOW cancels backoff and opens a fresh leg2 with a new 15s open timer.
	_, reconnNow1 := e.HandleEvent(&corev1.Event{
		NowMs:  now + 15_300,
		MonoMs: mono + 15_300,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_RECONNECT_NOW},
		}}},
	})
	if !findCancelTimer(reconnNow1.Effects, corev1.TimerKind_TIMER_KIND_RECONNECT, reconnTimer2.TimerId) {
		t.Fatalf("expected RECONNECT_NOW to cancel pending reconnect timer")
	}
	open2 := findOpenStream(reconnNow1.Effects)
	openTimer2 := findTimer(reconnNow1.Effects, corev1.TimerKind_TIMER_KIND_STREAM_OPEN)
	if open2 == nil || open2.LegId == open1.LegId || openTimer2 == nil || openTimer2.DelayMs != StreamOpenTimeoutMs {
		t.Fatalf("expected fresh leg2 and 15s TIMER_KIND_STREAM_OPEN on RECONNECT_NOW, got open=%+v timer=%+v", open2, openTimer2)
	}

	// RECONNECT_NOW while leg2 is still hanging closes leg2, cancels openTimer2, and opens leg3.
	_, reconnNow2 := e.HandleEvent(&corev1.Event{
		NowMs:  now + 16_000,
		MonoMs: mono + 16_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_RECONNECT_NOW},
		}}},
	})
	close2 := findCloseStream(reconnNow2.Effects)
	open3 := findOpenStream(reconnNow2.Effects)
	openTimer3 := findTimer(reconnNow2.Effects, corev1.TimerKind_TIMER_KIND_STREAM_OPEN)
	if close2 == nil || close2.LegId != open2.LegId {
		t.Fatalf("expected RECONNECT_NOW to close hanging leg2 %d, got %+v", open2.LegId, close2)
	}
	if !findCancelTimer(reconnNow2.Effects, corev1.TimerKind_TIMER_KIND_STREAM_OPEN, openTimer2.TimerId) {
		t.Fatalf("expected RECONNECT_NOW to cancel leg2 stream-open timer")
	}
	if open3 == nil || open3.LegId == open2.LegId || openTimer3 == nil {
		t.Fatalf("expected leg3 and openTimer3 on second RECONNECT_NOW, got open=%+v timer=%+v", open3, openTimer3)
	}

	// Stale openTimer2 firing must be ignored and leave leg3 intact.
	_, staleRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 16_500,
		MonoMs: mono + 16_500,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: openTimer2.TimerId, Kind: corev1.TimerKind_TIMER_KIND_STREAM_OPEN},
		}}},
	})
	if findCloseStream(staleRes.Effects) != nil || e.legID != open3.LegId {
		t.Fatalf("stale TIMER_KIND_STREAM_OPEN must be ignored; legID=%d effects=%+v", e.legID, staleRes.Effects)
	}

	// StreamReady on leg3 cancels openTimer3 and establishes the connection.
	_, readyRes := e.HandleEvent(&corev1.Event{
		NowMs:  now + 17_000,
		MonoMs: mono + 17_000,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: open3.LegId, ServerTimeMs: now + 17_000},
		}}},
	})
	if !findCancelTimer(readyRes.Effects, corev1.TimerKind_TIMER_KIND_STREAM_OPEN, openTimer3.TimerId) {
		t.Fatalf("expected StreamReady to cancel TIMER_KIND_STREAM_OPEN")
	}
	if e.w.World.Connection != lists.ConnConnected || !e.w.LivePushConnected {
		t.Fatalf("expected connected after StreamReady on leg3, got conn=%v live=%v", e.w.World.Connection, e.w.LivePushConnected)
	}
}

// Regression guard (#2): prevents a removed device from spin-reconnecting against the relay,
// ensures foreground/reconnect/network churn keep it stopped, and verifies explicit RETRY_LOGIN
// recovers once re-enrolled or returns to Removed=true if still rejected.
func TestRemovedDeviceStopsReconnectingAndRetryLoginRecovers(t *testing.T) {
	driveLoginAttempt := func(
		t *testing.T,
		e *Engine,
		actor syncTestActor,
		now int64,
		initEffs []*corev1.Effect,
		accept bool,
	) StepResult {
		t.Helper()
		chal := testrelay.FindRelayRpc(initEffs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE)
		if chal == nil {
			t.Fatalf("expected GET_CHALLENGE RelayRpc, got effects=%+v", initEffs)
		}
		_, cr := e.HandleEvent(&corev1.Event{
			NowMs: now + 10,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{
					OpId:          chal.OpId,
					ResponseBytes: testrelay.MarshalStd(&v1.GetChallengeResponse{Challenge: bytes.Repeat([]byte{0x23}, 32)}),
				},
			}}},
		})
		var ks *corev1.SecurityKeySignEffect
		for _, ef := range cr.Effects {
			if s := ef.GetSecurity().GetSecurityKeySign(); s != nil {
				ks = s
			}
		}
		if ks == nil {
			t.Fatalf("expected SecurityKeySignEffect after challenge, got %+v", cr.Effects)
		}
		_, sr := e.HandleEvent(&corev1.Event{
			NowMs: now + 15,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{
				SecurityKeySigned: &corev1.SecurityKeySignedEvent{
					OpId:      ks.OpId,
					Signature: ed25519.Sign(actor.ed, ks.Message),
				},
			}}},
		})
		login := testrelay.FindRelayRpc(sr.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN)
		if login == nil {
			t.Fatalf("expected LOGIN RelayRpc after signing challenge, got %+v", sr.Effects)
		}
		var resultEv *corev1.RelayRpcResultEvent
		if accept {
			resultEv = &corev1.RelayRpcResultEvent{
				OpId: login.OpId,
				ResponseBytes: testrelay.MarshalStd(&v1.LoginResponse{
					Token:     "tok-restored",
					ExpiresMs: now + 7*86_400_000,
				}),
			}
		} else {
			resultEv = testrelay.ConnectErrorResult(login.OpId, security.ConnectCodePermissionDenied, "device removed")
		}
		_, out := e.HandleEvent(&corev1.Event{
			NowMs: now + 20,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: resultEv,
			}}},
		})
		return out
	}

	bootWithoutToken := func(t *testing.T, seed byte, now int64) (*Engine, syncTestActor, StepResult) {
		t.Helper()
		e := NewEngine()
		actor := newSyncTestActor(t, seed)
		e.HandleEvent(&corev1.Event{
			NowMs: now,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
				SecurityConfig: &corev1.SecurityConfigEvent{Account: actor.id, DeviceId: actor.id, Server: "https://relay.example.com"},
			}}},
		})
		ids, fs := seedEntropy(16)
		_, startRes := e.HandleEvent(&corev1.Event{
			NowMs:      now,
			MonoMs:     1_000,
			RandomIds:  ids,
			UnitFloats: fs,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		var bootOp uint64
		for _, ef := range startRes.Effects {
			if st := ef.GetSecurity().GetSecurityStorage(); st != nil && st.Op == corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP {
				bootOp = st.OpId
			}
		}
		_, bootRes := e.HandleEvent(&corev1.Event{
			NowMs: now + 5,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
				SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: bootOp},
			}}},
		})
		return e, actor, bootRes
	}

	assertNoAuthOrStream := func(t *testing.T, label string, effs []*corev1.Effect) {
		t.Helper()
		for _, ef := range effs {
			if r := ef.GetTransport().GetRelayRpc(); r != nil &&
				(r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE || r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN) {
				t.Fatalf("%s must not issue auth RPC while removed: %+v", label, r)
			}
			if ef.GetTransport().GetOpenStream() != nil {
				t.Fatalf("%s must not open stream while removed", label)
			}
			if st := ef.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_RECONNECT {
				t.Fatalf("%s must not schedule reconnect timer while removed: %+v", label, st)
			}
		}
	}

	t.Run("single_denial_retries_with_fresh_challenge_and_opens_stream", func(t *testing.T) {
		now := int64(1_791_078_300_000)
		e, actor, bootRes := bootWithoutToken(t, 61, now)
		// First PermissionDenied alone is treated as a stale/forgotten challenge: retry once.
		res1 := driveLoginAttempt(t, e, actor, now+10, bootRes.Effects, false)
		if e.BuildSyncState(SyncStateOpts{}).Removed {
			t.Fatal("single PermissionDenied must not mark device removed")
		}
		res2 := driveLoginAttempt(t, e, actor, now+40, res1.Effects, true)
		var opened bool
		for _, ef := range res2.Effects {
			if ef.GetTransport().GetOpenStream() != nil {
				opened = true
			}
		}
		if !opened || e.BuildSyncState(SyncStateOpts{}).Removed {
			t.Fatalf("expected OpenStream and Removed=false after second attempt succeeds, opened=%v removed=%v",
				opened, e.BuildSyncState(SyncStateOpts{}).Removed)
		}
	})

	t.Run("double_denial_stops_reconnecting_and_retry_login_recovers", func(t *testing.T) {
		now := int64(1_791_078_400_000)
		mono := int64(1_000)
		e, actor, bootRes := bootWithoutToken(t, 62, now)

		res1 := driveLoginAttempt(t, e, actor, now+10, bootRes.Effects, false)
		res2 := driveLoginAttempt(t, e, actor, now+40, res1.Effects, false)
		assertNoAuthOrStream(t, "double_denial", res2.Effects)

		st := e.BuildSyncState(SyncStateOpts{})
		if !st.Removed || e.w.World.Connection != lists.ConnOffline || e.w.ConnectionReason.Kind != world.ReasonDeviceUnrecognized {
			t.Fatalf("expected Removed=true, ConnOffline, ReasonDeviceUnrecognized; got removed=%v conn=%v reason=%+v",
				st.Removed, e.w.World.Connection, e.w.ConnectionReason)
		}
		if e.isTimerActive(corev1.TimerKind_TIMER_KIND_RECONNECT, "") || e.isTimerActive(corev1.TimerKind_TIMER_KIND_LINK_GRACE, "") {
			t.Fatal("removed device must not keep reconnect or link-grace timers active")
		}

		// Background -> Foreground must keep Removed=true and emit no login/stream/reconnect.
		_, bgRes := e.HandleEvent(&corev1.Event{
			NowMs:  now + 100,
			MonoMs: mono + 100,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND},
			}}},
		})
		assertNoAuthOrStream(t, "background", bgRes.Effects)
		_, fgRes := e.HandleEvent(&corev1.Event{
			NowMs:  now + 200,
			MonoMs: mono + 200,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND},
			}}},
		})
		assertNoAuthOrStream(t, "foreground", fgRes.Effects)
		if !e.BuildSyncState(SyncStateOpts{}).Removed {
			t.Fatal("FOREGROUND must preserve Removed=true")
		}

		// STOP -> START (what web and Android send when backgrounding) must also keep
		// Removed=true and emit no login/stream/reconnect.
		for i, kind := range []corev1.SyncLifecycleKind{
			corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP,
			corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START,
		} {
			_, r := e.HandleEvent(&corev1.Event{
				NowMs:  now + 210 + int64(i),
				MonoMs: mono + 210 + int64(i),
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
					SyncLifecycle: &corev1.SyncLifecycleAction{Kind: kind},
				}}},
			})
			assertNoAuthOrStream(t, kind.String(), r.Effects)
			if !e.BuildSyncState(SyncStateOpts{}).Removed {
				t.Fatalf("%s must preserve Removed=true", kind)
			}
		}

		// RECONNECT_NOW must also be ignored while Removed=true.
		_, rnRes := e.HandleEvent(&corev1.Event{
			NowMs:  now + 300,
			MonoMs: mono + 300,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_RECONNECT_NOW},
			}}},
		})
		assertNoAuthOrStream(t, "reconnect_now", rnRes.Effects)
		if !e.BuildSyncState(SyncStateOpts{}).Removed {
			t.Fatal("RECONNECT_NOW must preserve Removed=true")
		}

		// Network drop + return must keep Removed=true and emit zero login/stream attempts.
		_, netDown := e.HandleEvent(&corev1.Event{
			NowMs:  now + 400,
			MonoMs: mono + 400,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
				NetworkChanged: &corev1.NetworkChangedEvent{Available: false, Signature: "n1"},
			}}},
		})
		assertNoAuthOrStream(t, "network_down", netDown.Effects)
		_, netUp := e.HandleEvent(&corev1.Event{
			NowMs:  now + 500,
			MonoMs: mono + 500,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
				NetworkChanged: &corev1.NetworkChangedEvent{Available: true, Signature: "n2"},
			}}},
		})
		assertNoAuthOrStream(t, "network_up", netUp.Effects)
		if !e.BuildSyncState(SyncStateOpts{}).Removed {
			t.Fatal("NetworkChanged must preserve Removed=true")
		}

		// Explicit RETRY_LOGIN clears Removed while trying, and returns to Removed=true if still rejected.
		_, retry1 := e.HandleEvent(&corev1.Event{
			NowMs:  now + 2_000,
			MonoMs: mono + 2_000,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_RETRY_LOGIN},
			}}},
		})
		if e.BuildSyncState(SyncStateOpts{}).Removed {
			t.Fatal("RETRY_LOGIN must clear Removed while login attempt is in flight")
		}
		rej1 := driveLoginAttempt(t, e, actor, now+2_010, retry1.Effects, false)
		rej2 := driveLoginAttempt(t, e, actor, now+2_040, rej1.Effects, false)
		assertNoAuthOrStream(t, "retry_login_rejected", rej2.Effects)
		if !e.BuildSyncState(SyncStateOpts{}).Removed || e.w.World.Connection != lists.ConnOffline {
			t.Fatalf("rejected RETRY_LOGIN must return to Removed=true/Offline, got removed=%v conn=%v",
				e.BuildSyncState(SyncStateOpts{}).Removed, e.w.World.Connection)
		}

		// Explicit RETRY_LOGIN after device is restored on server succeeds and opens a stream.
		_, retry2 := e.HandleEvent(&corev1.Event{
			NowMs:  now + 5_000,
			MonoMs: mono + 5_000,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_RETRY_LOGIN},
			}}},
		})
		okRes := driveLoginAttempt(t, e, actor, now+5_010, retry2.Effects, true)
		var opened bool
		for _, ef := range okRes.Effects {
			if ef.GetTransport().GetOpenStream() != nil {
				opened = true
			}
		}
		if !opened || e.BuildSyncState(SyncStateOpts{}).Removed {
			t.Fatalf("accepted RETRY_LOGIN must open stream with Removed=false, opened=%v removed=%v",
				opened, e.BuildSyncState(SyncStateOpts{}).Removed)
		}
	})
}

// Regression guard (#3): prevents a transient initial GetAccountPrefs failure from dropping a
// healthy push stream or stopping retries, and verifies TIMER_KIND_PREFS_RETRY backs off up to
// PrefsRetryMaxMs and resets once prefs load cleanly.
func TestInitialPrefsLoadFailureKeepsStreamUpAndRetriesOnTimer(t *testing.T) {
	findPrefsTimer := func(effs []*corev1.Effect) *corev1.ScheduleTimerEffect {
		for _, ef := range effs {
			if st := ef.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_PREFS_RETRY {
				return st
			}
		}
		return nil
	}
	assertNoCloseStream := func(t *testing.T, label string, effs []*corev1.Effect) {
		t.Helper()
		for _, ef := range effs {
			if cs := ef.GetTransport().GetCloseStream(); cs != nil {
				t.Fatalf("%s must keep the live push stream open, got CloseStreamEffect %+v", label, cs)
			}
		}
	}
	bootToStreamReady := func(t *testing.T, now int64) (*Engine, *testrelay.Fixture, uint64, *corev1.RelayRpcEffect) {
		t.Helper()
		e := NewEngine()
		fx := testrelay.New(t, now)
		fx.Bootstrap(dispatchEngine(e), now)
		e.secEngine.SetAuthToken("tok-1", now+7*86_400_000)
		ids, fs := seedEntropy(16)
		_, startRes := e.HandleEvent(&corev1.Event{
			NowMs:      now,
			MonoMs:     1_000,
			RandomIds:  ids,
			UnitFloats: fs,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		var legID uint64
		for _, ef := range startRes.Effects {
			if os := ef.GetTransport().GetOpenStream(); os != nil {
				legID = os.LegId
			}
		}
		if legID == 0 {
			t.Fatal("expected OpenStreamEffect on START")
		}
		_, readyRes := e.HandleEvent(&corev1.Event{
			NowMs:  now + 20,
			MonoMs: 1_020,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
				StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: now + 20},
			}}},
		})
		getRpc := testrelay.FindRelayRpc(readyRes.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS)
		if getRpc == nil {
			t.Fatalf("expected initial GET_ACCOUNT_PREFS on StreamReady, got %+v", readyRes.Effects)
		}
		return e, fx, legID, getRpc
	}

	t.Run("exponential_backoff_keeps_stream_up_and_recovers_on_retry", func(t *testing.T) {
		now := int64(1_791_078_500_000)
		mono := int64(1_000)
		e, fx, legID, getRpc := bootToStreamReady(t, now)

		wantDelays := []int64{2_000, 4_000, 8_000, 16_000, 30_000, 30_000}
		curOpID := getRpc.OpId
		curNow := now + 50
		curMono := mono + 50

		for i, wantDelay := range wantDelays {
			_, failRes := e.HandleEvent(&corev1.Event{
				NowMs:  curNow,
				MonoMs: curMono,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
					RelayRpcResult: &corev1.RelayRpcResultEvent{
						OpId:               curOpID,
						TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
						DiagnosticMessage:  "connection lost",
					},
				}}},
			})
			assertNoCloseStream(t, "prefs_fail", failRes.Effects)
			if !e.w.LivePushConnected || e.legID != legID || e.w.World.Connection != lists.ConnConnected {
				t.Fatalf("attempt %d: stream must remain connected, got live=%v leg=%d conn=%v",
					i, e.w.LivePushConnected, e.legID, e.w.World.Connection)
			}
			if !e.World().World.PrefsLoadFailed || e.World().World.PrefsLoaded {
				t.Fatalf("attempt %d: expected PrefsLoadFailed=true PrefsLoaded=false, got failed=%v loaded=%v",
					i, e.World().World.PrefsLoadFailed, e.World().World.PrefsLoaded)
			}
			pt := findPrefsTimer(failRes.Effects)
			if pt == nil || pt.DelayMs != wantDelay {
				t.Fatalf("attempt %d: expected TIMER_KIND_PREFS_RETRY delay=%dms, got %+v", i, wantDelay, pt)
			}

			curNow += wantDelay
			curMono += wantDelay
			_, retryRes := e.HandleEvent(&corev1.Event{
				NowMs:  curNow,
				MonoMs: curMono,
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
					TimerFired: &corev1.TimerFiredEvent{TimerId: pt.TimerId, Kind: corev1.TimerKind_TIMER_KIND_PREFS_RETRY},
				}}},
			})
			assertNoCloseStream(t, "prefs_retry_fire", retryRes.Effects)
			nextRpc := testrelay.FindRelayRpc(retryRes.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS)
			if nextRpc == nil || nextRpc.OpId == curOpID {
				t.Fatalf("attempt %d: expected fresh GET_ACCOUNT_PREFS on timer fire, got %+v", i, nextRpc)
			}
			curOpID = nextRpc.OpId
		}

		// Succeeding on the retry clears PrefsLoadFailed, loads prefs, resets backoff, and keeps legID intact.
		prefsObj := fx.PrefsWire(1, &v1.ProjectPrefs{Schema: 1, Pinned: []*v1.ProjectPref{{Path: "/recovered"}}})
		_, okRes := e.HandleEvent(&corev1.Event{
			NowMs:  curNow + 20,
			MonoMs: curMono + 20,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{
					OpId:          curOpID,
					ResponseBytes: testrelay.MarshalGetPrefsResp(prefsObj),
				},
			}}},
		})
		assertNoCloseStream(t, "prefs_ok", okRes.Effects)
		if findPrefsTimer(okRes.Effects) != nil {
			t.Fatal("successful prefs read must not schedule another TIMER_KIND_PREFS_RETRY")
		}
		fx.Pump(dispatchEngine(e), curNow+25, okRes.Effects)
		if e.World().World.PrefsLoadFailed || !e.World().World.PrefsLoaded || e.prefs.Broken {
			t.Fatalf("expected loaded prefs with LoadFailed=false, got failed=%v loaded=%v broken=%v",
				e.World().World.PrefsLoadFailed, e.World().World.PrefsLoaded, e.prefs.Broken)
		}
		if e.prefsBackoffMs != PrefsRetryInitialMs {
			t.Fatalf("expected prefsBackoffMs reset to %d, got %d", PrefsRetryInitialMs, e.prefsBackoffMs)
		}
		if e.legID != legID || !e.w.LivePushConnected {
			t.Fatalf("stream leg changed during prefs retry: got leg=%d live=%v, want leg=%d", e.legID, e.w.LivePushConnected, legID)
		}
		if !slices.ContainsFunc(e.prefs.Prefs.Pinned, func(p *v1.ProjectPref) bool { return p.Path == "/recovered" }) {
			t.Fatalf("expected /recovered pinned after retry succeeded, got %+v", e.prefs.Prefs)
		}
	})

	t.Run("timer_is_noop_after_stream_push_loads_prefs_or_stream_drops", func(t *testing.T) {
		now := int64(1_791_078_600_000)

		// Case A: stream push loads prefs before TIMER_KIND_PREFS_RETRY fires.
		e1, fx1, leg1, get1 := bootToStreamReady(t, now)
		_, fail1 := e1.HandleEvent(&corev1.Event{
			NowMs:  now + 40,
			MonoMs: 1_040,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{
					OpId:               get1.OpId,
					TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
					DiagnosticMessage:  "transient",
				},
			}}},
		})
		pt1 := findPrefsTimer(fail1.Effects)
		if pt1 == nil {
			t.Fatal("expected TIMER_KIND_PREFS_RETRY after failure")
		}
		pushedObj := fx1.PrefsWire(1, &v1.ProjectPrefs{Schema: 1, Pinned: []*v1.ProjectPref{{Path: "/pushed"}}})
		_, pushRes := e1.HandleEvent(&corev1.Event{
			NowMs:  now + 60,
			MonoMs: 1_060,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
				StreamRawFrame: &corev1.StreamRawFrameEvent{
					LegId: leg1,
					RawServerFrame: testrelay.MarshalStd(&v1.ServerFrame{
						Kind: &v1.ServerFrame_AccountPrefsUpdated{AccountPrefsUpdated: &v1.AccountPrefsUpdated{Object: pushedObj}},
					}),
				},
			}}},
		})
		fx1.Pump(dispatchEngine(e1), now+65, pushRes.Effects)
		_, fireAfterPush := e1.HandleEvent(&corev1.Event{
			NowMs:  now + 2_100,
			MonoMs: 3_100,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{TimerId: pt1.TimerId, Kind: corev1.TimerKind_TIMER_KIND_PREFS_RETRY},
			}}},
		})
		if testrelay.FindRelayRpc(fireAfterPush.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS) != nil {
			t.Fatal("TIMER_KIND_PREFS_RETRY must not refetch once prefs are already loaded")
		}

		// Case B: stream closes before TIMER_KIND_PREFS_RETRY fires.
		e2, _, leg2, get2 := bootToStreamReady(t, now)
		_, fail2 := e2.HandleEvent(&corev1.Event{
			NowMs:  now + 40,
			MonoMs: 1_040,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
				RelayRpcResult: &corev1.RelayRpcResultEvent{
					OpId:               get2.OpId,
					TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
					DiagnosticMessage:  "transient",
				},
			}}},
		})
		pt2 := findPrefsTimer(fail2.Effects)
		if pt2 == nil {
			t.Fatal("expected TIMER_KIND_PREFS_RETRY after failure")
		}
		e2.HandleEvent(&corev1.Event{
			NowMs:  now + 50,
			MonoMs: 1_050,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
				StreamClosed: &corev1.StreamClosedEvent{LegId: leg2, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_DISCONNECTED},
			}}},
		})
		_, fireWhileOffline := e2.HandleEvent(&corev1.Event{
			NowMs:  now + 2_100,
			MonoMs: 3_100,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{TimerId: pt2.TimerId, Kind: corev1.TimerKind_TIMER_KIND_PREFS_RETRY},
			}}},
		})
		if testrelay.FindRelayRpc(fireWhileOffline.Effects, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS) != nil {
			t.Fatal("TIMER_KIND_PREFS_RETRY must not issue GET_ACCOUNT_PREFS while stream is disconnected")
		}
	})
}

func TestDevicesListedLifecycleOnBatchRefreshAndReconnect(t *testing.T) {
	e := NewEngine()
	e.running = true
	e.networkAvailable = true

	// Step 1: Initial state before any fetch.
	if sv := e.BuildSyncState(SyncStateOpts{}); sv.DevicesListed || sv.DevicesLoadFailed {
		t.Fatalf("initial SyncState=(listed=%v, failed=%v), want (false, false)", sv.DevicesListed, sv.DevicesLoadFailed)
	}

	// Step 2: Initial batch directory refresh fails -> DevicesLoadFailed must flip true so detail pages leave loading.
	e.refreshOpID = 10
	ctx := &StepContext{}
	e.handleListsFetched(ctx, listsFetchedResult{OpID: 10, Error: "network timeout"})
	if sv := e.BuildSyncState(SyncStateOpts{}); sv.DevicesListed || !sv.DevicesLoadFailed {
		t.Fatalf("after batch refresh failure: SyncState=(listed=%v, failed=%v), want (false, true)", sv.DevicesListed, sv.DevicesLoadFailed)
	}

	// Step 3: RECONNECT_NOW resets DevicesLoadFailed while keeping DevicesListed=false.
	e.HandleEvent(&corev1.Event{
		NowMs:  2_000,
		MonoMs: 2_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_RECONNECT_NOW},
		}}},
	})
	if sv := e.BuildSyncState(SyncStateOpts{}); sv.DevicesListed || sv.DevicesLoadFailed {
		t.Fatalf("after RECONNECT_NOW: SyncState=(listed=%v, failed=%v), want (false, false)", sv.DevicesListed, sv.DevicesLoadFailed)
	}

	// Step 4: Batch directory refresh succeeds with empty devices (e.g. brand-new account / last device removed) -> DevicesListed=true.
	e.devicesLoadFailed = true
	e.applyListsDecoded(&StepContext{}, nil, nil, nil, nil, nil, nil, nil, nil)
	if sv := e.BuildSyncState(SyncStateOpts{}); !sv.DevicesListed || sv.DevicesLoadFailed {
		t.Fatalf("after empty applyListsDecoded: SyncState=(listed=%v, failed=%v), want (true, false)", sv.DevicesListed, sv.DevicesLoadFailed)
	}

	// Step 5: STOP resets transient DevicesLoadFailed while preserving DevicesListed; fresh engine (account switch) resets both.
	e.devicesLoadFailed = true
	e.HandleEvent(&corev1.Event{
		NowMs:  3_000,
		MonoMs: 3_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
		}}},
	})
	if sv := e.BuildSyncState(SyncStateOpts{}); !sv.DevicesListed || sv.DevicesLoadFailed {
		t.Fatalf("after STOP: SyncState=(listed=%v, failed=%v), want (true, false)", sv.DevicesListed, sv.DevicesLoadFailed)
	}
	fresh := NewEngine()
	if sv := fresh.BuildSyncState(SyncStateOpts{}); sv.DevicesListed || sv.DevicesLoadFailed {
		t.Fatalf("fresh engine after account reset: SyncState=(listed=%v, failed=%v), want (false, false)", sv.DevicesListed, sv.DevicesLoadFailed)
	}
}

func TestSessionMenuInputsRunningStatusWithoutCheckpoint(t *testing.T) {
	e := NewEngine()
	startAndConnect(t, e, 1_000)
	e.machines["m-1"] = &MachineEntry{Machine: lists.Machine{ID: "m-1", Online: true}}

	// Missing checkpoint (e.g. oversized checkpoint omitted by relay) while session status is RUNNING must report RunningTurn=true.
	e.sessions["s-run-no-cp"] = &SessionEntry{
		Session: lists.Session{
			ID:        "s-run-no-cp",
			MachineID: "m-1",
			Info:      &v1.Session{Id: "s-run-no-cp", Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
		},
	}
	if mi := e.SessionMenuInputs("s-run-no-cp"); !mi.Found || !mi.RunningTurn {
		t.Fatalf("SessionMenuInputs(s-run-no-cp) = %+v, want Found=true RunningTurn=true", mi)
	}

	// Retained previous idle checkpoint when latest oversized checkpoint was omitted must still report RunningTurn=true when Status is RUNNING.
	e.sessions["s-run-stale-cp"] = &SessionEntry{
		Session: lists.Session{
			ID:        "s-run-stale-cp",
			MachineID: "m-1",
			Info:      &v1.Session{Id: "s-run-stale-cp", Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
		},
		Checkpoint: &v1.LiveSnapshot{Running: false},
	}
	if mi := e.SessionMenuInputs("s-run-stale-cp"); !mi.RunningTurn {
		t.Fatalf("SessionMenuInputs(s-run-stale-cp) = %+v, want RunningTurn=true", mi)
	}

	// Non-running statuses without a running checkpoint report RunningTurn=false.
	for _, st := range []v1.SessionStatus{
		v1.SessionStatus_SESSION_STATUS_IDLE,
		v1.SessionStatus_SESSION_STATUS_STARTING,
	} {
		sid := "s-" + st.String()
		e.sessions[sid] = &SessionEntry{
			Session: lists.Session{
				ID:        sid,
				MachineID: "m-1",
				Info:      &v1.Session{Id: sid, Status: st},
			},
		}
		if mi := e.SessionMenuInputs(sid); mi.RunningTurn {
			t.Fatalf("SessionMenuInputs(%s) = %+v, want RunningTurn=false", sid, mi)
		}
	}
}
