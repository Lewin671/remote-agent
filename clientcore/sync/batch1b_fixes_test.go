package sync

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func TestDirtyFlagsAndStepResultMergeAllFields(t *testing.T) {
	allCases := []struct {
		name  string
		flag  DirtyFlags
		check func(DirtyFlags) bool
	}{
		{"Home", DirtyFlags{Home: true}, func(d DirtyFlags) bool { return d.Home }},
		{"Project", DirtyFlags{Project: true}, func(d DirtyFlags) bool { return d.Project }},
		{"NewSession", DirtyFlags{NewSession: true}, func(d DirtyFlags) bool { return d.NewSession }},
		{"SyncState", DirtyFlags{SyncState: true}, func(d DirtyFlags) bool { return d.SyncState }},
		{"Connection", DirtyFlags{Connection: true}, func(d DirtyFlags) bool { return d.Connection }},
		{"SessionData", DirtyFlags{SessionData: true}, func(d DirtyFlags) bool { return d.SessionData }},
		{"Direct", DirtyFlags{Direct: true}, func(d DirtyFlags) bool { return d.Direct }},
		{"Security", DirtyFlags{Security: true}, func(d DirtyFlags) bool { return d.Security }},
	}
	for _, tc := range allCases {
		var dst DirtyFlags
		dst.Merge(tc.flag)
		if !tc.check(dst) {
			t.Fatalf("DirtyFlags.Merge dropped field %s", tc.name)
		}
	}

	a := StepResult{
		Effects: []*corev1.Effect{lifecycleEff(&corev1.LifecycleEffect{})},
		Dirty:   DirtyFlags{Home: true, Connection: true},
		Settled: []SettledCommand{{RequestID: "r1"}},
	}
	b := StepResult{
		Effects:                   []*corev1.Effect{transportEff(&corev1.TransportEffect{})},
		Dirty:                     DirtyFlags{Direct: true, Security: true, SessionData: true},
		Settled:                   []SettledCommand{{RequestID: "r2"}},
		OpenedScheduleCaches:      []OpenedScheduleCache{{OpID: 9}},
		DeliveredTermHistoryPages: []DeliveredTermHistoryPage{{TerminalID: "t1"}},
		SecurityWorkflowMeta:      map[uint64]security.WorkflowMeta{7: {ErrRaw: "boom"}},
		SecurityNotifyOutcomes:    map[uint64]security.NotifyOutcome{8: {Valid: true}},
		SecurityBootstrapError:    security.BootstrapErrorMeta{Raw: "boot-err"},
	}
	a.Merge(b)
	if len(a.Effects) != 2 || len(a.Settled) != 2 || len(a.OpenedScheduleCaches) != 1 || len(a.DeliveredTermHistoryPages) != 1 {
		t.Fatalf("StepResult.Merge dropped slice entries: %+v", a)
	}
	if !a.Dirty.Home || !a.Dirty.Connection || !a.Dirty.Direct || !a.Dirty.Security || !a.Dirty.SessionData {
		t.Fatalf("StepResult.Merge dropped dirty flags: %+v", a.Dirty)
	}
	if a.SecurityWorkflowMeta[7].ErrRaw != "boom" || !a.SecurityNotifyOutcomes[8].Valid || a.SecurityBootstrapError.Raw != "boot-err" {
		t.Fatalf("StepResult.Merge dropped security metadata: %+v", a)
	}
}

func TestColdStartUnreachableTransitionsToOfflineAfterGrace(t *testing.T) {
	findColdStartTimer := func(res StepResult) uint64 {
		for _, eff := range res.Effects {
			if st := eff.GetLifecycle().GetScheduleTimer(); st != nil &&
				st.Kind == corev1.TimerKind_TIMER_KIND_LINK_GRACE &&
				st.Key == coldStartGraceTimerKey {
				return st.TimerId
			}
		}
		return 0
	}
	findOpenLeg := func(res StepResult) uint64 {
		for _, eff := range res.Effects {
			if osEff := eff.GetTransport().GetOpenStream(); osEff != nil {
				return osEff.LegId
			}
		}
		return 0
	}
	findReconnectTimer := func(res StepResult) uint64 {
		for _, eff := range res.Effects {
			if st := eff.GetLifecycle().GetScheduleTimer(); st != nil &&
				st.Kind == corev1.TimerKind_TIMER_KIND_RECONNECT {
				return st.TimerId
			}
		}
		return 0
	}

	t.Run("fast_failure_holds_connecting_during_grace_then_offline_on_expiry", func(t *testing.T) {
		e := NewEngine()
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
		coldTimerID := findColdStartTimer(startRes)
		leg1 := findOpenLeg(startRes)
		if coldTimerID == 0 || leg1 == 0 {
			t.Fatalf("expected cold-start timer (%d) and open stream leg (%d)", coldTimerID, leg1)
		}

		// Connect fails quickly while cold-start grace is active -> stays ConnConnecting.
		_, failRes := e.HandleEvent(&corev1.Event{
			NowMs:  1_200,
			MonoMs: 1_200,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
				StreamClosed: &corev1.StreamClosedEvent{LegId: leg1, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_UNRESOLVED_HOST},
			}}},
		})
		if e.Connection() != lists.ConnConnecting {
			t.Fatalf("expected ConnConnecting during cold-start grace, got %v", e.Connection())
		}
		if e.World().DisconnectedAtMs != 0 {
			t.Fatalf("expected DisconnectedAtMs=0 during cold-start grace, got %d", e.World().DisconnectedAtMs)
		}

		// Cold-start grace timer fires -> must transition to ConnOffline and record DisconnectedAtMs.
		_, expRes := e.HandleEvent(&corev1.Event{
			NowMs:  2_500,
			MonoMs: 2_500,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{
					TimerId: coldTimerID,
					Kind:    corev1.TimerKind_TIMER_KIND_LINK_GRACE,
					Key:     coldStartGraceTimerKey,
				},
			}}},
		})
		if e.Connection() != lists.ConnOffline {
			t.Fatalf("expected ConnOffline after cold-start grace expiry, got %v", e.Connection())
		}
		if e.World().DisconnectedAtMs != 2_500 {
			t.Fatalf("expected DisconnectedAtMs=2500, got %d", e.World().DisconnectedAtMs)
		}
		if !expRes.Dirty.Connection || !expRes.Dirty.Home || !expRes.Dirty.SessionData {
			t.Fatalf("expected cold-start grace expiry to mark Connection+Home+SessionData dirty, got %+v", expRes.Dirty)
		}

		// Subsequent reconnect attempts while still unreachable must stay ConnOffline (not flicker back to ConnConnecting).
		if rt := findReconnectTimer(failRes); rt != 0 {
			_, retryRes := e.HandleEvent(&corev1.Event{
				NowMs:  5_000,
				MonoMs: 5_000,
				Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
					TimerFired: &corev1.TimerFiredEvent{
						TimerId: rt,
						Kind:    corev1.TimerKind_TIMER_KIND_RECONNECT,
					},
				}}},
			})
			if e.Connection() != lists.ConnOffline {
				t.Fatalf("expected reconnect retry during cold-start offline to stay ConnOffline, got %v", e.Connection())
			}
			if leg2 := findOpenLeg(retryRes); leg2 != 0 {
				e.HandleEvent(&corev1.Event{
					NowMs:  5_100,
					MonoMs: 5_100,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
						StreamReady: &corev1.StreamReadyEvent{LegId: leg2, ServerTimeMs: 5_100},
					}}},
				})
				if e.Connection() != lists.ConnConnected || e.World().DisconnectedAtMs != 0 {
					t.Fatalf("expected ConnConnected after StreamReady, got conn=%v disc=%d", e.Connection(), e.World().DisconnectedAtMs)
				}
			}
		}
	})

	t.Run("failure_after_grace_expired_transitions_immediately_to_offline", func(t *testing.T) {
		e := NewEngine()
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
		coldTimerID := findColdStartTimer(startRes)
		leg1 := findOpenLeg(startRes)

		// Grace expires before first attempt fails -> still ConnConnecting (slow network).
		e.HandleEvent(&corev1.Event{
			NowMs:  2_500,
			MonoMs: 2_500,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{
					TimerId: coldTimerID,
					Kind:    corev1.TimerKind_TIMER_KIND_LINK_GRACE,
					Key:     coldStartGraceTimerKey,
				},
			}}},
		})
		if e.Connection() != lists.ConnConnecting {
			t.Fatalf("expected ConnConnecting while initial open still in flight, got %v", e.Connection())
		}

		// Now the initial attempt fails -> immediately ConnOffline.
		e.HandleEvent(&corev1.Event{
			NowMs:  4_000,
			MonoMs: 4_000,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamClosed{
				StreamClosed: &corev1.StreamClosedEvent{LegId: leg1, Reason: corev1.StreamCloseReason_STREAM_CLOSE_REASON_TIMEOUT, DiagnosticDetail: "dial tcp: i/o timeout"},
			}}},
		})
		if e.Connection() != lists.ConnOffline {
			t.Fatalf("expected ConnOffline immediately when failure arrives after grace expiry, got %v", e.Connection())
		}
		if e.World().DisconnectedAtMs != 4_000 {
			t.Fatalf("expected DisconnectedAtMs=4000, got %d", e.World().DisconnectedAtMs)
		}
	})
}

func TestLinkGraceTimerMarksAllAndConnectionDirty(t *testing.T) {
	e := NewEngine()
	e.running = true
	e.everReady = true
	e.networkAvailable = true
	e.nowMs = 10_000
	e.monoMs = 10_000
	e.w.World.Connection = lists.ConnReconnecting
	prev, ctx := e.BeginStep()
	timerID := e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_LINK_GRACE, "", LinkGraceMs)
	_ = e.EndStep(prev, ctx)

	_, res := e.HandleEvent(&corev1.Event{
		NowMs:  20_000,
		MonoMs: 20_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: timerID,
				Kind:    corev1.TimerKind_TIMER_KIND_LINK_GRACE,
			},
		}}},
	})
	if e.Connection() != lists.ConnOffline {
		t.Fatalf("expected ConnOffline, got %v", e.Connection())
	}
	if !res.Dirty.Home || !res.Dirty.Project || !res.Dirty.NewSession || !res.Dirty.SessionData || !res.Dirty.Connection || !res.Dirty.SyncState {
		t.Fatalf("expected LINK_GRACE to mark All + Connection dirty, got %+v", res.Dirty)
	}
}

func TestOnKeySignDoneFailureNotifiesCoordAndActiveStepCtxGuards(t *testing.T) {
	e := NewEngine()
	// Calling async sink callbacks with activeStepCtx == nil must never panic.
	tagSign := e.allocSecOp(&pendingSecOp{kind: secOpCoordSign, opID: 1})
	e.OnKeySignDone(tagSign, nil, errors.New("keystore locked"))

	tagAgree := e.allocSecOp(&pendingSecOp{kind: secOpCoordAgree, opID: 2})
	e.OnKeyAgreeDone(tagAgree, nil, errors.New("agree failed"))

	tagOpen := e.allocSecOp(&pendingSecOp{kind: secOpTerminalOpen, streamID: "missing"})
	e.OnOpenBatchDone(tagOpen, nil)

	tagSeal := e.allocSecOp(&pendingSecOp{kind: secOpTerminalSeal, streamID: "missing"})
	e.OnSealEnvelopeDone(tagSeal, security.SealResult{Err: errors.New("seal failed")}, errors.New("seal failed"))

	// Now verify OnKeySignDone with err != nil notifies transportCoord and aborts the pending probe round.
	now := int64(10_000)
	client := newDirectTestActor(t, 11, 1)
	daemon := newDirectTestActor(t, 12, 2)
	var dom [32]byte
	dom[0] = 0x42
	_, headHash, epoch, _, _ := makeDirectTestChain(t, "00000000000000000000000000000001", dom, client, daemon, now)

	c := e.ensureTransportCoord()
	c.Configure(now, transport.CoordConfig{
		Supported:       true,
		Account:         "00000000000000000000000000000001",
		ProtocolVersion: uint64(PeerVersion),
	})
	c.ProvideRandomBytes(now, bytes.Repeat([]byte{0x5a}, transport.CoordEntropyRefillBytes))
	c.SetLifecycle(now, true)
	c.SetMainLeg(now, true)
	c.SetWatched(now, map[string][]string{daemon.id: {"sess-1"}})
	effs := c.OnSecuritySnapshot(now, transport.CoordSecuritySnapshot{
		Member:        true,
		Account:       "00000000000000000000000000000001",
		Domain:        dom,
		Head:          "head-1",
		HeadHash:      headHash,
		Epoch:         epoch,
		StartedAt:     now,
		LeaseNotAfter: now + 60_000,
		SelfID:        client.id,
		SelfEdPub:     client.signPub,
		SelfXPub:      client.xPub,
		Members: []transport.CoordMember{
			{ID: client.id, EdPub: client.signPub, XPub: client.xPub, Self: true, Kind: transport.MemberKindClient},
			{ID: daemon.id, EdPub: daemon.signPub, XPub: daemon.xPub, Kind: transport.MemberKindMachine},
		},
	})
	var agreeOp uint64
	for _, ef := range effs {
		if ka, ok := ef.(transport.CoordKeyAgree); ok {
			agreeOp = ka.OpID
		}
	}
	if agreeOp == 0 {
		t.Fatal("expected CoordKeyAgree to start direct round")
	}
	effs = c.OnKeyAgreed(now+1, agreeOp, client.agree(daemon.xPub), true)
	var signOp uint64
	for _, ef := range effs {
		if ks, ok := ef.(transport.CoordKeySign); ok {
			signOp = ks.OpID
		}
	}
	if signOp == 0 {
		t.Fatal("expected CoordKeySign for probe frame")
	}

	// Wire through Engine.OnKeySignDone with an error inside an active step.
	e.nowMs = now + 2
	tag := e.allocSecOp(&pendingSecOp{kind: secOpCoordSign, opID: signOp})
	prev, ctx := e.BeginStep()
	e.OnKeySignDone(tag, nil, errors.New("ed25519 sign rejected"))
	_ = e.EndStep(prev, ctx)

	// Re-delivering the same signOp must be a no-op because the signOp and round were aborted.
	if rem := c.OnKeySigned(now+3, signOp, ed25519.Sign(client.signPriv, []byte("late")), true); len(rem) != 0 {
		t.Fatalf("expected pending sign op to be aborted on error, got follow-up effects %+v", rem)
	}
}

func TestTerminalAttachRelayRefreshesEmptyOrExpiredToken(t *testing.T) {
	setupEngine := func(t *testing.T, cachedToken string, expiresMs, nowMs int64) (*Engine, *activeTerminal) {
		t.Helper()
		e := NewEngine()
		fx := testrelay.New(t, nowMs)
		fx.Bootstrap(dispatchEngine(e), nowMs)
		e.running = true
		e.nowMs = nowMs
		e.cachedToken = cachedToken
		e.tokenExpiresMs = expiresMs
		ts := &activeTerminal{
			opID:          77,
			streamID:      "stream-attach-1",
			sessionID:     "sess-1",
			machineID:     fx.M1,
			openConfirmed: true,
			legTokens:     make(map[string]string),
		}
		e.activeTerminals = map[string]*activeTerminal{ts.streamID: ts}
		return e, ts
	}

	for _, tc := range []struct {
		name      string
		tok       string
		expiresMs int64
		nowMs     int64
	}{
		{"empty_token", "", 0, 10_000},
		{"expired_token", "old-expired-tok", 9_000, 10_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, ts := setupEngine(t, tc.tok, tc.expiresMs, tc.nowMs)
			// Provide a fresh token inside secEngine so EnsureAuthTokenTag resolves synchronously
			// (for empty_token) or triggers login (for expired_token with forceLogin=true).
			if tc.tok == "" {
				e.secEngine.SetAuthToken("fresh-tok-1", tc.nowMs+7*86_400_000)
			}

			prev, ctx := e.BeginStep()
			e.handleTerminalCoordAttachRelay(ctx, transport.CoordTerminalAttachRelay{
				StreamID:  ts.streamID,
				MachineID: ts.machineID,
				LegID:     []byte("leg-new-1"),
			})
			res := e.EndStep(prev, ctx)

			if tc.tok == "" {
				// secEngine already had a fresh token -> resolved via OnAuthTokenDone -> emitted socket with fresh token!
				var sock *corev1.TerminalOpenSocketEffect
				for _, eff := range res.Effects {
					if s := eff.GetTransport().GetTerminalOpenSocket(); s != nil {
						sock = s
					}
				}
				if sock == nil {
					t.Fatalf("expected TerminalOpenSocket after sync token refresh, got %+v", res.Effects)
				}
				var hello v1.TermHello
				if err := proto.Unmarshal(sock.HelloBytes, &hello); err != nil {
					t.Fatalf("unmarshal TermHello: %v", err)
				}
				if hello.Token != "fresh-tok-1" {
					t.Fatalf("expected refreshed token in TermHello, got %q", hello.Token)
				}
			} else {
				// Expired token must NOT emit TerminalOpenSocket immediately with the expired token;
				// it must wait for refreshed token from secEngine.
				for _, eff := range res.Effects {
					if s := eff.GetTransport().GetTerminalOpenSocket(); s != nil {
						t.Fatalf("must not open socket with expired token before auth refresh, got %+v", s)
					}
				}
				// Find the pending secOpTerminalAttachAuth and complete it with a fresh token.
				var authTag uint64
				for tag, op := range e.secOps {
					if op.kind == secOpTerminalAttachAuth {
						authTag = tag
					}
				}
				if authTag == 0 {
					t.Fatal("expected secOpTerminalAttachAuth pending for expired token")
				}
				prev2, ctx2 := e.BeginStep()
				e.OnAuthTokenDone(authTag, security.AuthTokenResult{
					Token:     "refreshed-tok-2",
					ExpiresMs: tc.nowMs + 7*86_400_000,
				})
				res2 := e.EndStep(prev2, ctx2)
				var sock *corev1.TerminalOpenSocketEffect
				for _, eff := range res2.Effects {
					if s := eff.GetTransport().GetTerminalOpenSocket(); s != nil {
						sock = s
					}
				}
				if sock == nil {
					t.Fatalf("expected TerminalOpenSocket after OnAuthTokenDone, got %+v", res2.Effects)
				}
				var hello v1.TermHello
				if err := proto.Unmarshal(sock.HelloBytes, &hello); err != nil {
					t.Fatalf("unmarshal TermHello: %v", err)
				}
				if hello.Token != "refreshed-tok-2" {
					t.Fatalf("expected refreshed-tok-2 in TermHello, got %q", hello.Token)
				}
			}
		})
	}
}

func TestTerminalCoordStateClosedCleansUpOpenReqAndQueues(t *testing.T) {
	for _, reason := range []string{"relay_closed", "rebuild_confirmed"} {
		t.Run(reason, func(t *testing.T) {
			e := NewEngine()
			ts := &activeTerminal{
				opID:              88,
				streamID:          "stream-close-1",
				sessionID:         "sess-1",
				machineID:         "m1",
				openReqID:         "open-req-1",
				sendQueue:         []*pendingTermSend{{isInput: true, frameBytes: []byte("abc")}},
				sendPendingFrames: 1,
				sendInFlight:      true,
				waitingEntropy:    true,
				openQueue:         []*pendingTermOpen{{rawBytes: 12}},
				openPendingFrames: 1,
				openPendingBytes:  12,
				openInFlight:      true,
			}
			e.activeTerminals = map[string]*activeTerminal{ts.streamID: ts}
			e.terminalOpenByReqID = map[string]string{ts.openReqID: ts.streamID}

			prev, ctx := e.BeginStep()
			e.handleTerminalCoordState(ctx, transport.CoordTerminalState{
				StreamID: ts.streamID,
				State:    transport.TermStateClosed,
				Reason:   reason,
			})
			res := e.EndStep(prev, ctx)
			if !ts.closed {
				t.Fatal("expected ts.closed=true")
			}
			if ts.openReqID != "" || len(e.terminalOpenByReqID) != 0 {
				t.Fatalf("expected openReqID cleared, got openReqID=%q map=%v", ts.openReqID, e.terminalOpenByReqID)
			}
			if len(ts.sendQueue) != 0 || ts.sendPendingFrames != 0 || ts.sendInFlight || ts.waitingEntropy ||
				len(ts.openQueue) != 0 || ts.openPendingFrames != 0 || ts.openPendingBytes != 0 || ts.openInFlight {
				t.Fatalf("expected terminal queues cleared on close, got %+v", ts)
			}
			if _, ok := e.activeTerminals[ts.streamID]; ok {
				t.Fatal("expected stream removed from activeTerminals")
			}
			sawCloseSock := false
			sawStateChanged := false
			for _, eff := range res.Effects {
				if cs := eff.GetTransport().GetTerminalCloseSocket(); cs != nil && cs.StreamId == ts.streamID {
					sawCloseSock = true
				}
				if sc := eff.GetTransport().GetTerminalStateChanged(); sc != nil && sc.StreamId == ts.streamID {
					sawStateChanged = true
				}
			}
			if !sawCloseSock || !sawStateChanged {
				t.Fatalf("expected TerminalCloseSocket and TerminalStateChanged, got close=%v state=%v", sawCloseSock, sawStateChanged)
			}
		})
	}
}

func TestTerminalFinishSealPlumbsDeadlineMsDirectly(t *testing.T) {
	e := NewEngine()
	e.nowMs = 50_000
	streamID := "stream-deadline-1"
	ts := &activeTerminal{
		opID:          99,
		streamID:      streamID,
		sessionID:     "sess-1",
		machineID:     "m1",
		openConfirmed: true,
	}
	e.activeTerminals = map[string]*activeTerminal{streamID: ts}

	c := e.ensureTransportCoord()
	c.TerminalDirectOpen(e.nowMs, streamID, "m1", "sess-1", []byte("relay-1"))
	c.TerminalDirectLeg(e.nowMs+1, streamID, []byte("relay-1"), false, true, 0)

	// Seal result with arbitrary envelope bytes (no protobuf header deadline wire bytes needed)
	// must still carry op.termDeadlineMs cleanly into TerminalDirectInput.
	prev, ctx := e.BeginStep()
	e.finishTerminalSeal(ctx, &pendingSecOp{
		kind:           secOpTerminalSeal,
		streamID:       streamID,
		termSeq:        1,
		termDeadlineMs: uint64(e.nowMs + CommandTTLMs),
		termIsInput:    true,
		termFrameBytes: []byte("plain"),
	}, security.SealResult{
		Envelope: &v1.Envelope{Header: []byte("opaque"), Ciphertext: []byte("ct")},
	})
	res := e.EndStep(prev, ctx)
	sawSend := false
	for _, eff := range res.Effects {
		if tsEff := eff.GetTransport().GetTerminalRelaySend(); tsEff != nil && tsEff.StreamId == streamID {
			sawSend = true
		}
	}
	if !sawSend {
		t.Fatalf("expected TerminalRelaySend emitted from finishTerminalSeal, got %+v", res.Effects)
	}
	_ = devicesec.TerminalInput
}

func TestSyncLifecycleStopAndReentrantStartTimerAndCommandCleanup(t *testing.T) {
	t.Run("app_timers_survive_stop_and_start", func(t *testing.T) {
		e := NewEngine()
		var appTimerID uint64
		e.Run(func(ctx *StepContext) {
			e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_RECONNECT, "", 5_000)
			appTimerID = e.ScheduleAppTimer(ctx, corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, "draft:write:p1", 1_000)
		})
		_, stopRes := e.HandleEvent(&corev1.Event{
			NowMs: 1_000, MonoMs: 1_000,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
			}}},
		})
		var canceledSync, canceledApp bool
		for _, eff := range stopRes.Effects {
			if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil {
				if ct.Kind == corev1.TimerKind_TIMER_KIND_RECONNECT {
					canceledSync = true
				}
				if ct.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT && ct.Key == "draft:write:p1" {
					canceledApp = true
				}
			}
		}
		if !canceledSync || canceledApp {
			t.Fatalf("STOP timer cleanup: canceledSync=%v canceledApp=%v, want true/false", canceledSync, canceledApp)
		}
		if !e.IsAppTimerActive(corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, "draft:write:p1") {
			t.Fatal("app-owned timer must stay active after STOP")
		}
		_, startRes := e.HandleEvent(&corev1.Event{
			NowMs: 1_100, MonoMs: 1_100,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		for _, eff := range startRes.Effects {
			if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Kind == corev1.TimerKind_TIMER_KIND_UI_TRANSIENT {
				t.Fatalf("START must not cancel app-owned timer: %+v", ct)
			}
		}
		if !e.ConsumeAppTimer(&corev1.TimerFiredEvent{TimerId: appTimerID, Kind: corev1.TimerKind_TIMER_KIND_UI_TRANSIENT, Key: "draft:write:p1"}) {
			t.Fatal("expected app-owned timer to remain consumable after STOP+START")
		}
	})

	t.Run("stop_settles_retry_and_direct_and_finishSealCmd", func(t *testing.T) {
		e := NewEngine()
		e.running = true
		e.nowMs, e.monoMs = 10_000, 10_000

		// 1. Command waiting on TIMER_KIND_COMMAND_RETRY.
		retryPrep := &PreparedCommand{
			RequestID:       "req-retry",
			MachineID:       "m1",
			SlotKey:         "slot-retry",
			Dispatch:        DispatchState{PriorUnknown: true},
			PendingAttempts: map[string]bool{},
		}
		e.inFlightCmds["req-retry"] = retryPrep
		e.retryReqByTimer["req-retry"] = "req-retry"
		e.Run(func(ctx *StepContext) {
			retryPrep.RetryDeadlineMonoMs = e.monoMs + 1_000
			e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_COMMAND_RETRY, "req-retry", 1_000)
		})

		// 2. Command with active direct RPC.
		directPrep := &PreparedCommand{
			RequestID:       "req-direct",
			MachineID:       "m1",
			PendingAttempts: map[string]bool{"att-d1": true},
			Dispatch:        DispatchState{Active: 1, Possible: 1},
		}
		e.inFlightCmds["req-direct"] = directPrep
		e.directPendingRpc = map[directRpcKey]*pendingDirectRpc{
			{pcID: 7, requestID: "req-direct"}: {
				sendID: 11, pcID: 7, machineID: "m1", requestID: "req-direct", attemptID: "att-d1",
				startedMonoMs: 9_500, deadlineMonoMs: 12_500, timerKey: "rpc:11",
			},
		}
		e.directPendingBySendID = map[uint64]*pendingDirectRpc{11: e.directPendingRpc[directRpcKey{pcID: 7, requestID: "req-direct"}]}
		e.directPendingByAttempt = map[string]*pendingDirectRpc{"att-d1": e.directPendingBySendID[11]}

		// 3. Command sealing while STOP happens.
		sealPrep := &PreparedCommand{
			RequestID:       "req-seal",
			MachineID:       "m1",
			Sealing:         true,
			PendingAttempts: map[string]bool{},
		}
		e.inFlightCmds["req-seal"] = sealPrep

		_, stopRes := e.HandleEvent(&corev1.Event{
			NowMs: 10_100, MonoMs: 10_100,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
			}}},
		})
		if e.inFlightCmds["req-retry"] != nil || len(e.retryReqByTimer) != 0 {
			t.Fatalf("STOP must settle retry command and clear retryReqByTimer")
		}
		if e.inFlightCmds["req-direct"] != nil || len(e.directPendingRpc) != 0 {
			t.Fatalf("STOP must fail and remove pending direct RPC command")
		}
		settledIDs := map[string]bool{}
		for _, sc := range stopRes.Settled {
			settledIDs[sc.RequestID] = true
		}
		if !settledIDs["req-retry"] || !settledIDs["req-direct"] {
			t.Fatalf("expected req-retry and req-direct settled on STOP, got %+v", stopRes.Settled)
		}

		// Sealing finishes after STOP -> finishSealCmd must settle and remove req-seal.
		sealRes := e.Run(func(ctx *StepContext) {
			e.finishSealCmd(ctx, &pendingSecOp{kind: secOpSealCmd, prep: sealPrep}, security.SealResult{
				Envelope: &v1.Envelope{Header: []byte("h"), Ciphertext: []byte("c")},
			})
		})
		if e.inFlightCmds["req-seal"] != nil {
			t.Fatal("finishSealCmd while stopped must remove req-seal from inFlightCmds")
		}
		if len(sealRes.Settled) != 1 || sealRes.Settled[0].RequestID != "req-seal" {
			t.Fatalf("expected req-seal settled by finishSealCmd while stopped, got %+v", sealRes.Settled)
		}
	})

	t.Run("reentrant_start_reschedules_direct_rpc_and_retry_timers", func(t *testing.T) {
		e := NewEngine()
		e.running = true
		e.nowMs, e.monoMs = 20_000, 20_000
		p := &pendingDirectRpc{
			sendID: 21, pcID: 5, machineID: "m1", requestID: "req-d", attemptID: "att-d",
			startedMonoMs: 20_000, deadlineMonoMs: 23_000, timerKey: "rpc:21",
		}
		e.directPendingRpc = map[directRpcKey]*pendingDirectRpc{{pcID: 5, requestID: "req-d"}: p}
		e.directPendingBySendID = map[uint64]*pendingDirectRpc{21: p}
		e.directPendingByAttempt = map[string]*pendingDirectRpc{"att-d": p}
		e.inFlightCmds["req-r"] = &PreparedCommand{RequestID: "req-r", RetryDeadlineMonoMs: 22_000, PendingAttempts: map[string]bool{}}
		e.retryReqByTimer["req-r"] = "req-r"
		e.Run(func(ctx *StepContext) {
			e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_DIRECT_SESSION, "rpc:21", 3_000)
			e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_COMMAND_RETRY, "req-r", 2_000)
		})

		_, startRes := e.HandleEvent(&corev1.Event{
			NowMs: 20_500, MonoMs: 20_500,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		var sawDirectTimer, sawRetryTimer bool
		for _, eff := range startRes.Effects {
			if st := eff.GetLifecycle().GetScheduleTimer(); st != nil {
				if st.Kind == corev1.TimerKind_TIMER_KIND_DIRECT_SESSION && st.Key == "rpc:21" && st.DelayMs == 2_500 {
					sawDirectTimer = true
				}
				if st.Kind == corev1.TimerKind_TIMER_KIND_COMMAND_RETRY && st.Key == "req-r" && st.DelayMs == 1_500 {
					sawRetryTimer = true
				}
			}
		}
		if !sawDirectTimer || !sawRetryTimer {
			t.Fatalf("reentrant START must reschedule direct (%v) and retry (%v) timers", sawDirectTimer, sawRetryTimer)
		}
	})
}

func TestPrefsCASQueueReentrancyAndStopStartSafety(t *testing.T) {
	e := NewEngine()
	e.running = true
	e.nowMs = 50_000
	e.prefsQueue = []prefsQueueItem{
		{OpID: "op-1", Path: "/proj/a", Phase: prefsPhaseGet, ActiveOpID: 0, CryptoInFlight: true},
		{OpID: "op-2", Path: "/proj/b", Phase: prefsPhaseIdle},
	}

	// 1. START while CryptoInFlight=true must NOT launch duplicate GET_ACCOUNT_PREFS.
	_, startRes := e.HandleEvent(&corev1.Event{
		NowMs: 50_100, MonoMs: 50_100,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	for _, eff := range startRes.Effects {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS {
			t.Fatal("START must not launch duplicate GET_ACCOUNT_PREFS while CryptoInFlight is true")
		}
	}

	// 2. Stale dirKindPrefsCASPut with mismatched headOpID must not pop prefsQueue[0].
	e.Run(func(ctx *StepContext) {
		e.finishDirectoryBatch(ctx, &pendingSecOp{
			kind: secOpDirBatch,
			dir:  dirBatchMeta{kind: dirKindPrefsCASPut, headOpID: "op-stale"},
		}, nil)
	})
	if len(e.prefsQueue) != 2 || e.prefsQueue[0].OpID != "op-1" {
		t.Fatalf("stale dirKindPrefsCASPut popped wrong queue item: %+v", e.prefsQueue)
	}

	// 3. finishSealPrefs while !e.running resets head for next START instead of emitting PUT_ACCOUNT_PREFS.
	e.running = false
	sealRes := e.Run(func(ctx *StepContext) {
		e.finishSealPrefs(ctx, &pendingSecOp{
			kind:     secOpSealPrefs,
			headOpID: "op-1",
			baseRev:  3,
		}, security.SealResult{
			Envelope: &v1.Envelope{Header: []byte("h"), Ciphertext: []byte("c")},
		})
	})
	for _, eff := range sealRes.Effects {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_ACCOUNT_PREFS {
			t.Fatal("finishSealPrefs must not emit PUT_ACCOUNT_PREFS while stopped")
		}
	}
	if len(e.prefsQueue) != 2 || e.prefsQueue[0].ActiveOpID != 0 || e.prefsQueue[0].CryptoInFlight || e.prefsQueue[0].Phase != prefsPhaseIdle {
		t.Fatalf("finishSealPrefs while stopped must reset head to idle, got %+v", e.prefsQueue[0])
	}
	// Next START launches GET_ACCOUNT_PREFS for op-1 cleanly.
	_, nextStart := e.HandleEvent(&corev1.Event{
		NowMs: 50_200, MonoMs: 50_200,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	var sawGetPrefs bool
	for _, eff := range nextStart.Effects {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS {
			sawGetPrefs = true
		}
	}
	if !sawGetPrefs {
		t.Fatal("expected START after stopped finishSealPrefs to emit GET_ACCOUNT_PREFS")
	}
}

func TestRelayAuthRetryIgnoresStaleCrossGenCallback(t *testing.T) {
	e := NewEngine()
	fx := testrelay.New(t, 10_000)
	fx.Bootstrap(dispatchEngine(e), 10_000)
	e.running = true
	e.nowMs = 10_000
	e.cachedToken = "old-tok"
	e.relayRpcOps = make(map[uint64]*pendingRelayRpc)

	opID1 := syncRelayOpBase + 1
	op1 := &pendingRelayRpc{kind: relayRpcDevices, opID: opID1, method: corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES, usedToken: "old-tok"}
	e.relayRpcOps[opID1] = op1
	e.Run(func(ctx *StepContext) {
		e.handleRelayRpcResult(ctx, testrelay.ConnectErrorResult(opID1, security.ConnectCodeUnauthenticated, "expired"))
	})
	tag1 := e.activeAuthRetryTag
	if tag1 == 0 || !e.authRetryInFlight {
		t.Fatalf("expected gen-1 authRetryInFlight with non-zero tag, got tag=%d inFlight=%v", tag1, e.authRetryInFlight)
	}

	// STOP cancels relay RPCs and clears activeAuthRetryTag.
	e.Run(func(ctx *StepContext) {
		e.cancelAllSyncRelayRpcs(ctx, false)
	})
	if e.activeAuthRetryTag != 0 || e.authRetryInFlight {
		t.Fatalf("expected activeAuthRetryTag cleared on cancel, got tag=%d inFlight=%v", e.activeAuthRetryTag, e.authRetryInFlight)
	}

	// Gen-2 starts a new auth retry.
	e.cachedToken = "tok-gen2-expired"
	opID2 := syncRelayOpBase + 2
	op2 := &pendingRelayRpc{kind: relayRpcDevices, opID: opID2, method: corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES, usedToken: "tok-gen2-expired"}
	e.relayRpcOps[opID2] = op2
	e.Run(func(ctx *StepContext) {
		e.handleRelayRpcResult(ctx, testrelay.ConnectErrorResult(opID2, security.ConnectCodeUnauthenticated, "expired"))
	})
	tag2 := e.activeAuthRetryTag
	if tag2 == 0 || tag2 == tag1 || !e.authRetryInFlight || len(e.authRetryQueue) != 1 {
		t.Fatalf("expected gen-2 auth retry active (tag2=%d, queue=%d)", tag2, len(e.authRetryQueue))
	}

	// Stale callback from tag1 must be ignored and must not hijack gen-2's queue or clear authRetryInFlight.
	staleRes := e.Run(func(ctx *StepContext) {
		e.finishAuthRetry(ctx, tag1, security.AuthTokenResult{Error: "stale_canceled"})
	})
	if !e.authRetryInFlight || e.activeAuthRetryTag != tag2 || len(e.authRetryQueue) != 1 {
		t.Fatalf("stale tag1 hijacked gen-2 authRetry state: inFlight=%v tag=%d queue=%d", e.authRetryInFlight, e.activeAuthRetryTag, len(e.authRetryQueue))
	}
	if len(staleRes.Effects) != 0 {
		t.Fatalf("expected no effects from stale tag1 callback, got %d", len(staleRes.Effects))
	}

	// Valid tag2 callback retries op2 cleanly.
	okRes := e.Run(func(ctx *StepContext) {
		e.finishAuthRetry(ctx, tag2, security.AuthTokenResult{Token: "fresh-tok", ExpiresMs: 99_999})
	})
	if e.authRetryInFlight || e.activeAuthRetryTag != 0 || len(e.authRetryQueue) != 0 {
		t.Fatalf("expected auth retry cleared after tag2 completion")
	}
	var retried bool
	for _, eff := range okRes.Effects {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES && r.AuthToken == "fresh-tok" {
			retried = true
		}
	}
	if !retried {
		t.Fatal("expected op2 re-emitted with fresh-tok on matching tag2")
	}
}

func TestEventBufferPendingSkeletonReplacedByVerifiedEvent(t *testing.T) {
	e := NewEngine()
	e.sessions["s1"] = &SessionEntry{
		Session: lists.Session{
			ID:        "s1",
			MachineID: "m1",
			Info:      &v1.Session{Id: "s1", Agent: v1.Agent_AGENT_CODEX},
		},
	}
	b := newEventBuffer("s1", v1.Agent_AGENT_CODEX, 1_000)
	e.buffers["s1"] = b
	e.Run(func(ctx *StepContext) {
		// Seed seq 1 so expectedNextSeq() is 2 and seq 3 lands in b.pending[3].
		e.ingestDecodedEvents(ctx, "s1", b, []decodedEventItem{{
			Seq:      1,
			Verified: true,
			Event:    &v1.Event{Seq: 1, SessionId: "s1", Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "first"}}},
		}}, false, false, false, false)

		// Put a skeleton at seq 3 in b.pending[3].
		e.ingestDecodedEvents(ctx, "s1", b, []decodedEventItem{{
			Seq:      3,
			Verified: false,
			Event:    &v1.Event{Seq: 3, SessionId: "s1", Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "placeholder" + projection.SkeletonNote}}},
		}}, false, false, false, false)

		// Verified event at seq 3 must replace the skeleton in b.pending[3].
		e.ingestDecodedEvents(ctx, "s1", b, []decodedEventItem{{
			Seq:      3,
			Verified: true,
			Event:    &v1.Event{Seq: 3, SessionId: "s1", Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "verified-reply"}}},
		}}, false, false, false, false)

		// Filling seq 2 drains b.pending[3] into b.events.
		e.ingestDecodedEvents(ctx, "s1", b, []decodedEventItem{{
			Seq:      2,
			Verified: true,
			Event:    &v1.Event{Seq: 2, SessionId: "s1", Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "second"}}},
		}}, false, false, false, false)
	})

	if len(b.events) != 3 {
		t.Fatalf("expected 3 events in buffer, got %+v", b.events)
	}
	if got := b.events[2].GetAgentMessage().GetText(); got != "verified-reply" {
		t.Fatalf("seq 3 text = %q, want verified-reply (skeleton in b.pending must be replaced)", got)
	}
}
