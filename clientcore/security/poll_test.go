package security

import (
	"testing"

	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

type recordingPollObserver struct {
	updates        []PollUpdate
	devicesRefresh int
}

func (r *recordingPollObserver) OnSecurityPollUpdate(u PollUpdate) { r.updates = append(r.updates, u) }
func (r *recordingPollObserver) OnSecurityDevicesMayHaveChanged()  { r.devicesRefresh++ }

func findPollTimerDelay(effs []*corev1.Effect) (int64, bool) {
	for _, eff := range effs {
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_SECURITY_POLL {
			return st.DelayMs, true
		}
	}
	return 0, false
}

func hasPollTimerCancel(effs []*corev1.Effect) bool {
	for _, eff := range effs {
		if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Kind == corev1.TimerKind_TIMER_KIND_SECURITY_POLL {
			return true
		}
	}
	return false
}

func activePollKindForTest(e *Engine) ActivePollKind {
	if e == nil || e.wf == nil || e.wf.activePoll == nil {
		return PollNone
	}
	return e.wf.activePoll.kind
}

func TestManagedInitiatorJoinAndMetaPollCap(t *testing.T) {
	e := NewEngine(nil, 17)
	obs := &recordingPollObserver{}
	e.SetPollObserver(obs)
	wf := e.ensureWF()
	wf.server = "https://relay.example.com"
	wf.cachedToken = "tok-1"
	wf.tokenExpiresMs = 999_999_999
	e.loaded, e.hasHead, e.isMember, e.selfDeviceID = true, true, true, "dev-auth"
	e.head.Core.AuthorityID = "dev-auth"

	// 1. PollInitiatorJoined expires cleanly when nowMs >= expiresMs.
	wf.initPairings["p-exp"] = &initiatorPairingSession{
		pairingID: "p-exp",
		server:    "https://relay.example.com",
		expiresMs: 5_000,
		ephemSlot: "ephem-exp",
	}
	effs := e.StartInitiatorJoinedPoll(1_000, "p-exp")
	if delay, ok := findPollTimerDelay(effs); !ok || delay != pairInitJoinedPollIntervalMs {
		t.Fatalf("StartInitiatorJoinedPoll delay = (%d, %v), want (%d, true)", delay, ok, pairInitJoinedPollIntervalMs)
	}
	effs = e.HandleSecurityPollTick(5_000)
	if !hasPollTimerCancel(effs) {
		t.Fatal("expected poll timer cancel on expiry")
	}
	if activePollKindForTest(e) != PollNone {
		t.Fatalf("ActivePollKind = %v, want PollNone", activePollKindForTest(e))
	}
	if len(obs.updates) != 1 || obs.updates[0].Err == nil || obs.updates[0].Meta.ErrReason != WorkflowReasonPairingExpiredOrCanceled {
		t.Fatalf("expiry update = %+v, want PairingExpiredOrCanceled", obs.updates)
	}

	// 2. PollInitiatorJoinerMeta stops silently after 15 polls while keeping pairing approvable.
	obs.updates = nil
	wf.initPairings["p-meta"] = &initiatorPairingSession{
		pairingID:          "p-meta",
		server:             "https://relay.example.com",
		joined:             true,
		joinerMetaReceived: false,
		candidateKind:      v1.DeviceKind_DEVICE_KIND_CLIENT,
		sasEmoji:           []string{"🦊", "🐳", "🌿", "⭐"},
		pairKey:            make([]byte, 32),
	}
	wf.activePoll = &activePoll{kind: PollInitiatorJoinerMeta, pairingID: "p-meta"}

	revealedBytes, _ := proto.Marshal(&v1.GetPairingResponse{State: v1.PairingState_PAIRING_STATE_REVEALED})
	for i := 1; i <= pairInitMetaMaxPolls; i++ {
		tickEffs := e.HandleSecurityPollTick(int64(10_000 + i*1_000))
		rpcEff := findRPCEffect(tickEffs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_PAIRING)
		if rpcEff == nil {
			t.Fatalf("poll %d: expected GET_PAIRING RPC", i)
		}
		resEffs := e.HandleRelayRpcResult(int64(10_000+i*1_000), &corev1.RelayRpcResultEvent{
			OpId:          rpcEff.OpId,
			ResponseBytes: revealedBytes,
		})
		if i < pairInitMetaMaxPolls {
			if delay, ok := findPollTimerDelay(resEffs); !ok || delay != pairInitMetaPollIntervalMs {
				t.Fatalf("poll %d: delay = (%d, %v), want (%d, true)", i, delay, ok, pairInitMetaPollIntervalMs)
			}
			if activePollKindForTest(e) != PollInitiatorJoinerMeta {
				t.Fatalf("poll %d: ActivePollKind = %v, want PollInitiatorJoinerMeta", i, activePollKindForTest(e))
			}
		} else {
			if !hasPollTimerCancel(resEffs) {
				t.Fatal("expected poll timer cancel on 15th poll")
			}
			if activePollKindForTest(e) != PollNone {
				t.Fatalf("after 15th poll: ActivePollKind = %v, want PollNone", activePollKindForTest(e))
			}
			if len(obs.updates) != 1 || !obs.updates[0].MetaDone || obs.updates[0].Err != nil {
				t.Fatalf("after 15th poll: updates = %+v, want MetaDone with nil err", obs.updates)
			}
			if wf.initPairings["p-meta"] == nil {
				t.Fatal("pairing session must remain approvable after 15 metadata polls")
			}
		}
	}
}

func TestManagedRecoveryWindowPollAdaptiveIntervalsAndForeground(t *testing.T) {
	e := NewEngine(nil, 17)
	obs := &recordingPollObserver{}
	e.SetPollObserver(obs)
	wf := e.ensureWF()
	wf.pendingOp = &PersistedOperation{
		Kind:   PendingOpKindRecovery,
		Server: "https://relay.example.com",
		Recovery: &PersistedRecoveryDraft{
			RecoveryID: "rec-1",
			ReadyMs:    100_000,
			EdSlot:     "rec-ed-1",
		},
	}

	// Far from ready (>10s): 30s interval.
	effs := e.StartRecoveryWindowPoll(50_000, 100_000)
	if delay, ok := findPollTimerDelay(effs); !ok || delay != recoveryPollSlowIntervalMs {
		t.Fatalf("slow recovery delay = (%d, %v), want (%d, true)", delay, ok, recoveryPollSlowIntervalMs)
	}
	if activePollKindForTest(e) != PollRecoveryWindow {
		t.Fatalf("ActivePollKind = %v, want PollRecoveryWindow", activePollKindForTest(e))
	}

	// Background cancels timer but keeps activePoll for resume.
	bgEffs := e.HandleForeground(55_000, false)
	if !hasPollTimerCancel(bgEffs) {
		t.Fatal("background must cancel TIMER_KIND_SECURITY_POLL")
	}
	if activePollKindForTest(e) != PollRecoveryWindow {
		t.Fatalf("background must preserve activePoll kind, got %v", activePollKindForTest(e))
	}

	// Near ready (<=10s): foreground triggers immediate tick, and response schedules 2s interval.
	fgEffs := e.HandleForeground(92_000, true)
	chalRPC := findRPCEffect(fgEffs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_RECOVERY_CHALLENGE)
	if chalRPC == nil {
		t.Fatal("foreground resume must fire immediate recovery poll")
	}
	chalBytes, _ := proto.Marshal(&v1.GetRecoveryChallengeResponse{Challenge: []byte("0123456789abcdef0123456789abcdef")})
	signEffs := e.HandleRelayRpcResult(92_000, &corev1.RelayRpcResultEvent{OpId: chalRPC.OpId, ResponseBytes: chalBytes})
	var signOpID uint64
	for _, eff := range signEffs {
		if s := eff.GetSecurity().GetSecurityKeySign(); s != nil {
			signOpID = s.OpId
		}
	}
	if signOpID == 0 {
		t.Fatal("expected SecurityKeySignEffect")
	}
	ctxEffs := e.HandleKeySigned(92_000, &corev1.SecurityKeySignedEvent{OpId: signOpID, Signature: make([]byte, 64)})
	ctxRPC := findRPCEffect(ctxEffs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_RECOVERY_CONTEXT)
	if ctxRPC == nil {
		t.Fatal("expected GET_RECOVERY_CONTEXT RPC")
	}
	pendingBytes, _ := proto.Marshal(&v1.GetRecoveryContextResponse{
		RecoveryId: "rec-1",
		Phase:      v1.GetRecoveryContextResponse_PHASE_PENDING,
		ReadyMs:    100_000,
	})
	nextEffs := e.HandleRelayRpcResult(92_000, &corev1.RelayRpcResultEvent{OpId: ctxRPC.OpId, ResponseBytes: pendingBytes})
	if delay, ok := findPollTimerDelay(nextEffs); !ok || delay != recoveryPollFastIntervalMs {
		t.Fatalf("near-ready recovery delay = (%d, %v), want (%d, true)", delay, ok, recoveryPollFastIntervalMs)
	}

	// Next tick returns READY -> stops polling and notifies observer.
	tickEffs := e.HandleSecurityPollTick(100_000)
	chalRPC2 := findRPCEffect(tickEffs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_RECOVERY_CHALLENGE)
	signEffs2 := e.HandleRelayRpcResult(100_000, &corev1.RelayRpcResultEvent{OpId: chalRPC2.OpId, ResponseBytes: chalBytes})
	signOpID = 0
	for _, eff := range signEffs2 {
		if s := eff.GetSecurity().GetSecurityKeySign(); s != nil {
			signOpID = s.OpId
		}
	}
	ctxEffs2 := e.HandleKeySigned(100_000, &corev1.SecurityKeySignedEvent{OpId: signOpID, Signature: make([]byte, 64)})
	ctxRPC2 := findRPCEffect(ctxEffs2, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_RECOVERY_CONTEXT)
	readyBytes, _ := proto.Marshal(&v1.GetRecoveryContextResponse{
		RecoveryId: "rec-1",
		Phase:      v1.GetRecoveryContextResponse_PHASE_READY,
		ReadyMs:    100_000,
	})
	doneEffs := e.HandleRelayRpcResult(100_000, &corev1.RelayRpcResultEvent{OpId: ctxRPC2.OpId, ResponseBytes: readyBytes})
	if !hasPollTimerCancel(doneEffs) {
		t.Fatal("READY phase must cancel poll timer")
	}
	if activePollKindForTest(e) != PollNone {
		t.Fatalf("READY phase must clear activePoll, got %v", activePollKindForTest(e))
	}
	last := obs.updates[len(obs.updates)-1]
	if last.Recovery == nil || last.Recovery.RecoveryPhase != corev1.SecurityRecoveryPhase_SECURITY_RECOVERY_PHASE_READY_TO_COMPLETE {
		t.Fatalf("last update = %+v, want SECURITY_RECOVERY_PHASE_READY_TO_COMPLETE", last)
	}
}

func TestManagedDeliveryPollAutoResumesOnForeground(t *testing.T) {
	e := NewEngine(nil, 17)
	obs := &recordingPollObserver{}
	e.SetPollObserver(obs)
	wf := e.ensureWF()
	wf.foreground = false
	wf.pendingOp = &PersistedOperation{
		Kind:     PendingOpKindState,
		Action:   PendingOpActionPair,
		Server:   "https://relay.example.com",
		Delivery: []byte{1, 2, 3},
		Pair:     &PersistedOpPair{PairingID: "pair-del-1"},
	}

	effs := e.HandleForeground(1_000, true)
	if activePollKindForTest(e) != PollInitiatorDelivery {
		t.Fatalf("ActivePollKind = %v, want PollInitiatorDelivery", activePollKindForTest(e))
	}
	if delay, ok := findPollTimerDelay(effs); !ok || delay != pairInitDeliveryPollIntervalMs {
		t.Fatalf("delivery poll delay = (%d, %v), want (%d, true)", delay, ok, pairInitDeliveryPollIntervalMs)
	}

	// Clearing pendingOp completes delivery on next tick.
	wf.pendingOp = nil
	doneEffs := e.HandleSecurityPollTick(2_200)
	if !hasPollTimerCancel(doneEffs) || activePollKindForTest(e) != PollNone {
		t.Fatalf("expected delivery poll completion and cancel, kind=%v", activePollKindForTest(e))
	}
	if len(obs.updates) != 1 || !obs.updates[0].Delivered {
		t.Fatalf("updates = %+v, want Delivered=true", obs.updates)
	}
}

func TestInitialForegroundSessionEnforcesFGGen(t *testing.T) {
	// 1. callAuthedProtoRPC + loginTokenTask enforce fgGen during first foreground session (before any background switch).
	t.Run("authed_rpc_and_login", func(t *testing.T) {
		e := NewEngine(nil, 17)
		e.selfDeviceID = "dev-1"
		wf := e.ensureWF()
		if wf.fgGen != 1 {
			t.Fatalf("initial fgGen = %d, want 1", wf.fgGen)
		}
		const actionID uint64 = 501
		e.callAuthedProtoRPC(
			corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES,
			"https://relay.example.com",
			wf.fgGen,
			&v1.ListDevicesRequest{},
			actionTarget(actionID, targetAction),
		)
		chalRPC := findRPCEffect(e.DrainEffects(), corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE)
		if chalRPC == nil {
			t.Fatal("expected GET_CHALLENGE RPC")
		}
		// Background before challenge returns.
		e.HandleForeground(1_000, false)
		chalBytes, _ := proto.Marshal(&v1.GetChallengeResponse{Challenge: []byte("chal-1")})
		effs := e.HandleRelayRpcResult(1_000, &corev1.RelayRpcResultEvent{OpId: chalRPC.OpId, ResponseBytes: chalBytes})
		for _, eff := range effs {
			if eff.GetSecurity().GetSecurityKeySign() != nil || eff.GetTransport().GetRelayRpc() != nil {
				t.Fatalf("unexpected follow-up effect after backgrounding: %+v", eff)
			}
		}
		res := findWorkflowResult(e, actionID)
		if res == nil || res.Ok || res.ErrorCode != corev1.SecurityErrorCode_SECURITY_ERROR_CODE_FOREGROUND {
			t.Fatalf("result = %+v, want SECURITY_ERROR_CODE_FOREGROUND", res)
		}
	})

	// 2. fetchRecoveryCtxTask enforces fgGen during first foreground session.
	t.Run("fetch_recovery_ctx", func(t *testing.T) {
		e := NewEngine(nil, 17)
		wf := e.ensureWF()
		const actionID uint64 = 502
		e.startFetchRecoveryCtxWithCandSlot("https://relay.example.com", "rec-1", "cand-ed-1", wf.fgGen, actionTarget(actionID, targetAction))
		chalRPC := findRPCEffect(e.DrainEffects(), corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_RECOVERY_CHALLENGE)
		if chalRPC == nil {
			t.Fatal("expected GET_RECOVERY_CHALLENGE RPC")
		}
		e.HandleForeground(1_000, false)
		chalBytes, _ := proto.Marshal(&v1.GetRecoveryChallengeResponse{Challenge: []byte("rec-chal")})
		effs := e.HandleRelayRpcResult(1_000, &corev1.RelayRpcResultEvent{OpId: chalRPC.OpId, ResponseBytes: chalBytes})
		for _, eff := range effs {
			if eff.GetSecurity().GetSecurityKeySign() != nil {
				t.Fatalf("unexpected sign effect after backgrounding")
			}
		}
		res := findWorkflowResult(e, actionID)
		if res == nil || res.Ok || res.ErrorCode != corev1.SecurityErrorCode_SECURITY_ERROR_CODE_FOREGROUND {
			t.Fatalf("result = %+v, want SECURITY_ERROR_CODE_FOREGROUND", res)
		}
	})

	// 3. resumeRegistrationTask enforces fgGen during first foreground session.
	t.Run("resume_registration", func(t *testing.T) {
		e := NewEngine(nil, 17)
		wf := e.ensureWF()
		wf.regIntent = &PersistedRegistrationIntent{
			Server:          "https://relay.example.com",
			DeviceID:        "dev-new",
			RegisterRequest: []byte{1, 2, 3},
			Record:          &PersistedRecord{Server: "https://relay.example.com", MemberID: "dev-new", Member: true},
		}
		const actionID uint64 = 503
		e.startResumeRegistration(wf.fgGen, actionTarget(actionID, targetAction))
		regRPC := findRPCEffect(e.DrainEffects(), corev1.RelayRpcMethod_RELAY_RPC_METHOD_REGISTER_DEVICE)
		if regRPC == nil {
			t.Fatal("expected REGISTER_DEVICE RPC")
		}
		e.HandleForeground(1_000, false)
		regRespBytes, _ := proto.Marshal(&v1.RegisterDeviceResponse{DeviceId: "dev-new"})
		effs := e.HandleRelayRpcResult(1_000, &corev1.RelayRpcResultEvent{OpId: regRPC.OpId, ResponseBytes: regRespBytes})
		for _, eff := range effs {
			if eff.GetSecurity().GetSecurityStorage() != nil {
				t.Fatalf("unexpected storage commit after backgrounding")
			}
		}
		res := findWorkflowResult(e, actionID)
		if res == nil || res.Ok || res.ErrorCode != corev1.SecurityErrorCode_SECURITY_ERROR_CODE_FOREGROUND {
			t.Fatalf("result = %+v, want SECURITY_ERROR_CODE_FOREGROUND", res)
		}
	})
}

func TestManagedPollsSerializedAndForegroundPaused(t *testing.T) {
	// 1. PollRecoveryWindow serializes behind wf.opBusy and starts once current op completes.
	t.Run("recovery_poll_serialized", func(t *testing.T) {
		e := NewEngine(nil, 17)
		wf := e.ensureWF()
		wf.pendingOp = &PersistedOperation{
			Kind:     PendingOpKindRecovery,
			Server:   "https://relay.example.com",
			Recovery: &PersistedRecoveryDraft{RecoveryID: "rec-1", EdSlot: "ed-1", ReadyMs: 500_000},
		}
		e.StartRecoveryWindowPoll(1_000, 500_000)
		wf.opBusy = true
		wf.activeOpActionID = 77

		tickEffs := e.HandleSecurityPollTick(2_000)
		if findRPCEffect(tickEffs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_RECOVERY_CHALLENGE) != nil {
			t.Fatal("recovery poll must wait while opBusy is true")
		}
		if len(wf.opQueue) != 1 || !wf.activePoll.inFlight {
			t.Fatalf("expected queued recovery poll with inFlight=true, queue=%d inFlight=%v", len(wf.opQueue), wf.activePoll.inFlight)
		}

		// Finish active serialized op -> queued recovery poll starts and acquires opBusy.
		e.completeTarget(serializedTarget(77), &secEvent{})
		startEffs := e.DrainEffects()
		if findRPCEffect(startEffs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_RECOVERY_CHALLENGE) == nil {
			t.Fatal("expected queued recovery poll to start after active op completed")
		}
		if !wf.opBusy {
			t.Fatal("expected opBusy=true while recovery poll task is executing")
		}
	})

	// 2. PollInitiatorJoined pauses on SECURITY_ERROR_CODE_FOREGROUND instead of failing fatally.
	t.Run("initiator_joined_pauses_on_background", func(t *testing.T) {
		e := NewEngine(nil, 17)
		obs := &recordingPollObserver{}
		e.SetPollObserver(obs)
		wf := e.ensureWF()
		wf.server = "https://relay.example.com"
		e.loaded, e.hasHead, e.isMember, e.selfDeviceID = true, true, true, "dev-auth"
		e.head.Core.AuthorityID = "dev-auth"
		wf.initPairings["p-fg"] = &initiatorPairingSession{
			pairingID: "p-fg",
			server:    "https://relay.example.com",
			expiresMs: 100_000,
		}
		e.StartInitiatorJoinedPoll(1_000, "p-fg")
		tickEffs := e.HandleSecurityPollTick(2_000)
		chalRPC := findRPCEffect(tickEffs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE)
		if chalRPC == nil {
			t.Fatal("expected GET_CHALLENGE for uncached login during PollInitiatorJoined")
		}
		// Background while login is in flight -> poll fails internally with FOREGROUND.
		e.HandleForeground(2_500, false)
		chalBytes, _ := proto.Marshal(&v1.GetChallengeResponse{Challenge: []byte("chal-fg")})
		e.HandleRelayRpcResult(2_500, &corev1.RelayRpcResultEvent{OpId: chalRPC.OpId, ResponseBytes: chalBytes})
		if activePollKindForTest(e) != PollInitiatorJoined {
			t.Fatalf("expected PollInitiatorJoined preserved across background, got %v", activePollKindForTest(e))
		}
		if wf.activePoll.inFlight {
			t.Fatal("expected inFlight reset to false after background pause")
		}
		if len(obs.updates) != 0 {
			t.Fatalf("expected no fatal poll error on foreground pause, got %+v", obs.updates)
		}
		// Returning to foreground resumes polling immediately.
		resumeEffs := e.HandleForeground(3_000, true)
		if findRPCEffect(resumeEffs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE) == nil {
			t.Fatal("expected PollInitiatorJoined to resume on foreground")
		}
	})

	// 3. pollJoinState tracks inFlight across foreground bounce and guards handleApproved when registering.
	t.Run("join_poll_inflight_and_registering_guard", func(t *testing.T) {
		e := NewEngine(nil, 17)
		wf := e.ensureWF()
		sess := &joinerPairingSession{
			pairingID:      "p-join",
			server:         "https://relay.example.com",
			candidateToken: "tok-c",
		}
		wf.joinPairings["p-join"] = sess
		wf.activePoll = &activePoll{kind: PollJoinApproved, pairingID: "p-join", actionID: 99}
		e.pollJoinState("p-join", v1.PairingState_PAIRING_STATE_APPROVED)
		firstRPC := findRPCEffect(e.DrainEffects(), corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_PAIRING)
		if firstRPC == nil || !wf.activePoll.inFlight {
			t.Fatal("expected GET_PAIRING RPC and activePoll.inFlight=true")
		}

		// Background + foreground while RPC is still in flight must NOT fire a duplicate poll.
		e.HandleForeground(1_000, false)
		fgEffs := e.HandleForeground(1_100, true)
		if findRPCEffect(fgEffs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_PAIRING) != nil {
			t.Fatal("foreground bounce must not fire duplicate GET_PAIRING while inFlight")
		}

		// Non-approved response clears inFlight and schedules timer.
		revBytes, _ := proto.Marshal(&v1.GetPairingResponse{State: v1.PairingState_PAIRING_STATE_REVEALED})
		nextEffs := e.HandleRelayRpcResult(1_200, &corev1.RelayRpcResultEvent{OpId: firstRPC.OpId, ResponseBytes: revBytes})
		if wf.activePoll.inFlight {
			t.Fatal("expected inFlight=false after non-terminal response")
		}
		if _, ok := findPollTimerDelay(nextEffs); !ok {
			t.Fatal("expected poll timer rescheduled after non-terminal response")
		}

		// handleApproved guard when sess.registering is already true.
		sess.registering = true
		pt := &pollJoinTask{pairingID: "p-join", sess: sess, poll: wf.activePoll}
		if err := pt.handleApproved(e, &v1.GetPairingResponse{}); err != nil {
			t.Fatalf("handleApproved while registering returned err=%v, want nil", err)
		}
	})

	// 4. cancelJoinPairingAction cancels in-flight startJoinPairingTask via joinStartGen.
	t.Run("cancel_in_flight_start_join_pairing", func(t *testing.T) {
		e := NewEngine(nil, 17)
		e.entropy.Append(make([]byte, 256))
		const startID uint64 = 601
		const cancelID uint64 = 602
		effs := e.RunWorkflow(1_000, WorkflowRequest{
			ID:     startID,
			Kind:   WorkflowStartJoinPairing,
			Server: "https://relay.example.com",
			Code:   "123456",
		}, nil)
		// Drive keygens until PEEK_PAIRING is in flight.
		var peekOpID uint64
		for step := 0; step < 6; step++ {
			if rpc := findRPCEffect(effs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_PEEK_PAIRING); rpc != nil {
				peekOpID = rpc.OpId
				break
			}
			var kg *corev1.SecurityKeyGenerateEffect
			for _, eff := range effs {
				if g := eff.GetSecurity().GetSecurityKeyGenerate(); g != nil {
					kg = g
				}
			}
			if kg == nil {
				t.Fatalf("step %d: expected keygen or peek, got %+v", step, effs)
			}
			pubLen := 32
			switch kg.KeyKind {
			case corev1.SecurityKeyKind_SECURITY_KEY_KIND_DEVICE_MLKEM,
				corev1.SecurityKeyKind_SECURITY_KEY_KIND_CANDIDATE_MLKEM,
				corev1.SecurityKeyKind_SECURITY_KEY_KIND_EPHEMERAL_MLKEM:
				pubLen = devicesec.MLKEM768PublicKeySize
			case corev1.SecurityKeyKind_SECURITY_KEY_KIND_DEVICE_MLDSA,
				corev1.SecurityKeyKind_SECURITY_KEY_KIND_CANDIDATE_MLDSA:
				pubLen = devicesec.MLDSA65PublicKeySize
			}
			effs = e.HandleKeyGenerated(1_000, &corev1.SecurityKeyGeneratedEvent{OpId: kg.OpId, PublicKey: make([]byte, pubLen)})
		}
		if peekOpID == 0 {
			t.Fatal("did not reach PEEK_PAIRING")
		}

		// Cancel before wf.joinPairings is populated (empty pairingID).
		e.RunWorkflow(1_100, WorkflowRequest{ID: cancelID, Kind: WorkflowCancelJoinPairing}, nil)
		peekBytes, _ := proto.Marshal(&v1.PeekPairingResponse{PairingId: "p-late", Commit: make([]byte, 32)})
		cancelEffs := e.HandleRelayRpcResult(1_200, &corev1.RelayRpcResultEvent{OpId: peekOpID, ResponseBytes: peekBytes})
		if len(e.ensureWF().joinPairings) != 0 || activePollKindForTest(e) != PollNone {
			t.Fatalf("canceled startJoinPairingTask must not populate joinPairings/activePoll")
		}
		var discards int
		for _, eff := range cancelEffs {
			if eff.GetSecurity().GetSecurityKeyDiscard() != nil {
				discards++
			}
		}
		if discards < 3 {
			t.Fatalf("expected ed/x/ephem candidate keys discarded, got %d discards", discards)
		}
		res := findWorkflowResult(e, startID)
		if res == nil || res.Ok || res.ErrorCode != corev1.SecurityErrorCode_SECURITY_ERROR_CODE_CANCELED {
			t.Fatalf("startJoinPairing result = %+v, want CANCELED", res)
		}
	})
}

func TestSyncStatesVerifiedNetGenFreshnessRace(t *testing.T) {
	_, _, _, phone, _, _, _, _, statesRaw, _, states := makeGenesisAndTwoStateRecord(t, 1_000)
	e := NewEngine(nil, 17)
	wf := e.ensureWF()
	wf.server = "https://relay.example.com"
	wf.cachedToken = "tok-1"
	wf.tokenExpiresMs = 999_999_999
	e.loaded, e.hasHead, e.isMember, e.selfDeviceID = true, true, true, phone.id
	wf.record = &PersistedRecord{
		Server:   "https://relay.example.com",
		MemberID: phone.id,
		Member:   true,
		States:   statesRaw[:1],
	}

	e.SetNetworkGeneration(2)
	effs := e.SyncStatesTag(1_000, false, "", 42)
	syncRPC := findRPCEffect(effs, corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES)
	if syncRPC == nil {
		t.Fatal("expected GET_SECURITY_STATES RPC")
	}

	// Network switches to generation 3 while gen-2 sync is in flight.
	e.SetNetworkGeneration(3)
	respBytes, _ := proto.Marshal(&v1.GetSecurityStatesResponse{HeadEpoch: states[0].Core.Epoch})
	e.HandleRelayRpcResult(1_500, &corev1.RelayRpcResultEvent{OpId: syncRPC.OpId, ResponseBytes: respBytes})

	if e.verifiedNetGen != 2 {
		t.Fatalf("verifiedNetGen = %d, want 2 (must not advance to newer netGen 3)", e.verifiedNetGen)
	}
}
