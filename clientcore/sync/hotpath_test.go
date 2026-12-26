package sync

import (
	"bytes"
	"runtime"
	"strings"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/security"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

func TestIngestDecodedEventsDirtyingAndNoSnapshotOnStreaming(t *testing.T) {
	e := NewEngine()
	sid := "sess-stream-1"
	s := &SessionEntry{
		Session: lists.Session{
			ID:        sid,
			MachineID: "m1",
			Info:      &v1.Session{Id: sid, Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
		},
	}
	e.storeSession(s)
	b := newEventBuffer(sid, v1.Agent_AGENT_CODEX, 1000)
	e.buffers[sid] = b

	ingest := func(ev *v1.Event) DirtyFlags {
		prev, ctx := e.BeginStep()
		e.ingestDecodedEvents(ctx, sid, b, []decodedEventItem{{
			Seq:         ev.Seq,
			Event:       ev,
			Verified:    true,
			ApproxBytes: 128,
		}}, true, false, false, true)
		return e.EndStep(prev, ctx).Dirty
	}

	// 1. Streaming non-pending events must NOT build cachedSnap and must NOT dirty Home/Project.
	d1 := ingest(&v1.Event{Seq: 1, SessionId: sid, Kind: &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}})
	d2 := ingest(&v1.Event{Seq: 2, SessionId: sid, Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "hello"}}})
	d3 := ingest(&v1.Event{Seq: 3, SessionId: sid, Kind: &v1.Event_ToolStarted{ToolStarted: &v1.ToolStarted{CallId: "c1", Title: "rg"}}})
	for i, d := range []DirtyFlags{d1, d2, d3} {
		if d.Home || d.Project {
			t.Fatalf("event %d: expected Home/Project not dirty on non-pending streaming event, got %+v", i+1, d)
		}
		if !d.SessionData {
			t.Fatalf("event %d: expected SessionData dirty, got %+v", i+1, d)
		}
	}
	if b.cachedSnap != nil {
		t.Fatal("expected streaming ingest not to materialize full Reducer.Snapshot()")
	}

	// 2. ApprovalRequested changes s.Pending -> MUST dirty Home & Project (still without full Snapshot).
	d4 := ingest(&v1.Event{Seq: 4, SessionId: sid, Kind: &v1.Event_ApprovalRequested{
		ApprovalRequested: &v1.ApprovalRequested{ApprovalId: "ap-1", ToolName: "bash", Command: "ls"},
	}})
	if !d4.Home || !d4.Project || !d4.SessionData {
		t.Fatalf("expected Home+Project+SessionData dirty when pending approval appears, got %+v", d4)
	}
	if !s.Pending.HasApproval || s.Pending.ApprovalID != "ap-1" {
		t.Fatalf("expected s.Pending approval ap-1, got %+v", s.Pending)
	}
	if b.cachedSnap != nil {
		t.Fatal("expected PendingSummary path not to materialize full Reducer.Snapshot()")
	}

	// 3. Another non-pending event while approval stays unchanged -> Home/Project NOT dirty.
	d5 := ingest(&v1.Event{Seq: 5, SessionId: sid, Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "still waiting"}}})
	if d5.Home || d5.Project || !d5.SessionData {
		t.Fatalf("expected only SessionData dirty when pending approval is unchanged, got %+v", d5)
	}

	// 4. ApprovalResolved clears s.Pending -> MUST dirty Home & Project.
	d6 := ingest(&v1.Event{Seq: 6, SessionId: sid, Kind: &v1.Event_ApprovalResolved{
		ApprovalResolved: &v1.ApprovalResolved{ApprovalId: "ap-1", Decision: v1.ApprovalDecision_APPROVAL_DECISION_ALLOW},
	}})
	if !d6.Home || !d6.Project || !d6.SessionData {
		t.Fatalf("expected Home+Project+SessionData dirty when pending approval resolves, got %+v", d6)
	}
	if s.Pending.HasApproval {
		t.Fatalf("expected s.Pending approval cleared, got %+v", s.Pending)
	}
}

func setupTerminalPipeFixture(t *testing.T, inlineCrypto bool) (*Engine, *testrelay.Fixture, *activeTerminal, int64) {
	t.Helper()
	nowMs := int64(10_000)
	e := NewEngine()
	fx := testrelay.New(t, nowMs)
	fx.Bootstrap(dispatchEngine(e), nowMs)
	if !inlineCrypto {
		e.secEngine.Configure(&corev1.SecurityConfigEvent{
			Account:      fx.Account,
			DeviceId:     fx.Client.ID,
			Server:       "https://relay.example.com",
			InlineCrypto: false,
			Foreground:   true,
		})
	}
	e.running = true
	e.nowMs = nowMs
	e.secEngine.SeedSessionKey("sess-term-1", fx.SessionSeed("sess-term-1"))

	ts := &activeTerminal{
		opID:             91,
		streamID:         "stream-term-000001",
		sessionID:        "sess-term-1",
		machineID:        fx.M1,
		initialLegID:     []byte("stream-term-000001"),
		initialLegOpened: true,
		openConfirmed:    true,
		legTokens:        make(map[string]string),
	}
	e.activeTerminals = map[string]*activeTerminal{ts.streamID: ts}
	// Register stream in transport Coordinator so TerminalDirectOutput delivers frames.
	prev, ctx := e.BeginStep()
	e.emitCoordEffects(ctx, e.ensureTransportCoord().TerminalDirectOpen(nowMs, ts.streamID, ts.machineID, ts.sessionID, ts.initialLegID))
	e.emitCoordEffects(ctx, e.ensureTransportCoord().TerminalDirectLeg(nowMs, ts.streamID, ts.initialLegID, false, true, 0))
	_ = e.EndStep(prev, ctx)
	return e, fx, ts, nowMs
}

func makeSealedTerminalOutput(t *testing.T, fx *testrelay.Fixture, streamID, sessionID string, seq uint64, text string) (*v1.Envelope, int) {
	t.Helper()
	plain := mustMarshal(&v1.TerminalFrame{
		Kind: &v1.TerminalFrame_Output{Output: []byte(text)},
	})
	env := fx.Seal(fx.Machines[0], fx.SessionSeed(sessionID), plain, devicesec.TerminalOutput, fx.M1, sessionID, streamID, seq)
	raw := mustMarshal(env)
	return env, len(raw)
}

func TestTerminalOpenBatchingOrderingAndPartialErrors(t *testing.T) {
	t.Run("batches_up_to_64_into_single_OpenBatchTag_and_splits_on_mode", func(t *testing.T) {
		e, fx, ts, _ := setupTerminalPipeFixture(t, false) // async WebCrypto mode

		// Queue 74 relay frames followed by 10 direct frames (so batch 2 has 10 > BatchVerifyThreshold relay frames).
		backing := make([]*pendingTermOpen, 0, 84)
		for i := 1; i <= 74; i++ {
			env, sz := makeSealedTerminalOutput(t, fx, ts.streamID, ts.sessionID, uint64(i), "r")
			backing = append(backing, &pendingTermOpen{env: env, rawBytes: sz, fromDirect: false})
		}
		for i := 75; i <= 84; i++ {
			env, sz := makeSealedTerminalOutput(t, fx, ts.streamID, ts.sessionID, uint64(i), "d")
			backing = append(backing, &pendingTermOpen{env: env, rawBytes: sz, fromDirect: true, pcID: 7})
		}
		ts.openQueue = backing
		ts.openPendingFrames = len(backing)
		for _, item := range backing {
			ts.openPendingBytes += item.rawBytes
		}

		// First pump must pop exactly 64 frames into a single CryptoBatch verify effect (> BatchVerifyThreshold).
		prev, ctx := e.BeginStep()
		e.pumpTerminalOpenQueue(ctx, ts)
		res := e.EndStep(prev, ctx)

		if !ts.openInFlight {
			t.Fatal("expected openInFlight=true waiting for async CryptoBatch")
		}
		if len(ts.openQueue) != 20 {
			t.Fatalf("expected 20 remaining queued frames after 64-frame batch, got %d", len(ts.openQueue))
		}
		// Verify all 64 popped backing-array slots were zeroed.
		for i := 0; i < 64; i++ {
			if backing[i] != nil {
				t.Fatalf("popped openQueue backing slot %d not zeroed", i)
			}
		}
		var verifyBatchLen int
		for _, eff := range res.Effects {
			if cb := eff.GetSecurity().GetSecurityCryptoBatch(); cb != nil {
				verifyBatchLen = len(cb.Items)
			}
		}
		if verifyBatchLen != maxTerminalOpenBatchFrames {
			t.Fatalf("expected single SecurityCryptoBatch with %d items, got %d", maxTerminalOpenBatchFrames, verifyBatchLen)
		}

		// Verify next batch after completing batch 1 splits at the relay/direct boundary (6 relay frames).
		var tag1 uint64
		for tag, op := range e.secOps {
			if op.kind == secOpTerminalOpen {
				tag1 = tag
			}
		}
		op1 := e.secOps[tag1]
		if len(op1.termOpenBatch) != 64 {
			t.Fatalf("expected op1 batch len=64, got %d", len(op1.termOpenBatch))
		}
		// Complete batch 1 manually via OnOpenBatchDone with stub results to inspect batch 2 grouping.
		results1 := make([]security.OpenResult, 64)
		for i := range results1 {
			results1[i] = security.OpenResult{
				Header: devicesec.Header{Seq: uint64(i + 1)},
				Plain:  mustMarshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Output{Output: []byte("ok")}}),
			}
		}
		prev2, ctx2 := e.BeginStep()
		e.OnOpenBatchDone(tag1, results1)
		_ = e.EndStep(prev2, ctx2)

		var op2 *pendingSecOp
		for _, op := range e.secOps {
			if op.kind == secOpTerminalOpen {
				op2 = op
			}
		}
		if op2 == nil {
			t.Fatal("expected second batch in flight")
		}
		if len(op2.termOpenBatch) != 10 {
			t.Fatalf("expected batch 2 to stop at relay/direct boundary with 10 relay frames, got %d", len(op2.termOpenBatch))
		}
		if len(ts.openQueue) != 10 {
			t.Fatalf("expected 10 direct frames left in queue, got %d", len(ts.openQueue))
		}
	})

	t.Run("direct_partial_error_continues_batch_and_relay_error_halts_immediately", func(t *testing.T) {
		// Direct mode: frame 1 (seq 1) ok, corrupt spoofed direct frame skipped, frame 3 (seq 2) ok -> [one two] delivered, terminal stays open.
		eDirect, fxDirect, tsDirect, _ := setupTerminalPipeFixture(t, true)
		env1, sz1 := makeSealedTerminalOutput(t, fxDirect, tsDirect.streamID, tsDirect.sessionID, 1, "one")
		envBad, szBad := makeSealedTerminalOutput(t, fxDirect, tsDirect.streamID, tsDirect.sessionID, 2, "bad")
		envBad.Ciphertext = append([]byte(nil), envBad.Ciphertext...)
		envBad.Ciphertext[0] ^= 0xff // corrupt ciphertext
		env2, sz2 := makeSealedTerminalOutput(t, fxDirect, tsDirect.streamID, tsDirect.sessionID, 2, "two")

		tsDirect.openQueue = []*pendingTermOpen{
			{env: env1, rawBytes: sz1, fromDirect: true, pcID: 5},
			{env: envBad, rawBytes: szBad, fromDirect: true, pcID: 5},
			{env: env2, rawBytes: sz2, fromDirect: true, pcID: 5},
		}
		tsDirect.openPendingFrames = 3
		tsDirect.openPendingBytes = sz1 + szBad + sz2

		prev, ctx := eDirect.BeginStep()
		eDirect.pumpTerminalOpenQueue(ctx, tsDirect)
		res := eDirect.EndStep(prev, ctx)

		if tsDirect.closed {
			t.Fatal("expected direct partial error NOT to close terminal")
		}
		var delivered []string
		for _, eff := range res.Effects {
			if d := eff.GetTransport().GetTerminalDeliverOutput(); d != nil {
				for _, f := range d.Frames {
					if out := f.GetOutput(); len(out) > 0 {
						delivered = append(delivered, string(out))
					}
				}
			}
		}
		if len(delivered) != 2 || delivered[0] != "one" || delivered[1] != "two" {
			t.Fatalf("expected direct delivered [one two], got %v", delivered)
		}

		// Relay mode: frame 1 ok, frame 2 corrupt, frame 3 ok -> frame 1 delivered, frame 2 closes terminal, frame 3 NOT delivered.
		eRelay, fxRelay, tsRelay, _ := setupTerminalPipeFixture(t, true)
		rEnv1, rSz1 := makeSealedTerminalOutput(t, fxRelay, tsRelay.streamID, tsRelay.sessionID, 1, "first")
		rEnvBad, rSzBad := makeSealedTerminalOutput(t, fxRelay, tsRelay.streamID, tsRelay.sessionID, 2, "corrupt")
		rEnvBad.Ciphertext = append([]byte(nil), rEnvBad.Ciphertext...)
		rEnvBad.Ciphertext[0] ^= 0xff
		rEnv3, rSz3 := makeSealedTerminalOutput(t, fxRelay, tsRelay.streamID, tsRelay.sessionID, 3, "must-not-deliver")

		tsRelay.openQueue = []*pendingTermOpen{
			{env: rEnv1, rawBytes: rSz1, fromDirect: false},
			{env: rEnvBad, rawBytes: rSzBad, fromDirect: false},
			{env: rEnv3, rawBytes: rSz3, fromDirect: false},
		}
		tsRelay.openPendingFrames = 3
		tsRelay.openPendingBytes = rSz1 + rSzBad + rSz3

		prev2, ctx2 := eRelay.BeginStep()
		eRelay.pumpTerminalOpenQueue(ctx2, tsRelay)
		res2 := eRelay.EndStep(prev2, ctx2)

		if !tsRelay.closed {
			t.Fatal("expected relay error to close terminal")
		}
		var relayDelivered []string
		for _, eff := range res2.Effects {
			if d := eff.GetTransport().GetTerminalDeliverOutput(); d != nil {
				for _, f := range d.Frames {
					if out := f.GetOutput(); len(out) > 0 {
						relayDelivered = append(relayDelivered, string(out))
					}
				}
			}
		}
		if len(relayDelivered) != 1 || relayDelivered[0] != "first" {
			t.Fatalf("expected relay to deliver only [first] before closing on frame 2, got %v", relayDelivered)
		}
	})
}

func TestTerminalIterativeDrain512FramesNoDeepRecursion(t *testing.T) {
	e, fx, ts, _ := setupTerminalPipeFixture(t, true) // synchronous inlineCrypto

	const totalFrames = 512
	backing := make([]*pendingTermOpen, totalFrames)
	totalBytes := 0
	for i := 0; i < totalFrames; i++ {
		env, sz := makeSealedTerminalOutput(t, fx, ts.streamID, ts.sessionID, uint64(i+1), "x")
		backing[i] = &pendingTermOpen{env: env, rawBytes: sz, fromDirect: false}
		totalBytes += sz
	}
	ts.openQueue = backing
	ts.openPendingFrames = totalFrames
	ts.openPendingBytes = totalBytes

	// Wrap AsyncSink to verify pumpTerminalOpenQueue never stacks recursively during 512-frame drain.
	maxPumpDepth := 0
	openCalls := 0
	origSink := e
	e.secEngine.SetAsyncSink(&depthCheckSink{
		inner: origSink,
		onOpen: func() {
			openCalls++
			var pcs [64]uintptr
			n := runtime.Callers(1, pcs[:])
			frames := runtime.CallersFrames(pcs[:n])
			depth := 0
			for {
				fr, more := frames.Next()
				if strings.Contains(fr.Function, "pumpTerminalOpenQueue") {
					depth++
				}
				if !more {
					break
				}
			}
			if depth > maxPumpDepth {
				maxPumpDepth = depth
			}
		},
	})

	prev, ctx := e.BeginStep()
	e.pumpTerminalOpenQueue(ctx, ts)
	res := e.EndStep(prev, ctx)

	if ts.closed {
		t.Fatal("terminal unexpectedly closed during 512-frame drain")
	}
	if ts.openQueue != nil || ts.openPendingFrames != 0 || ts.openPendingBytes != 0 {
		t.Fatalf("expected drained openQueue, got len=%d pending=%d bytes=%d", len(ts.openQueue), ts.openPendingFrames, ts.openPendingBytes)
	}
	if openCalls != totalFrames/maxTerminalOpenBatchFrames {
		t.Fatalf("expected %d batched OpenBatchTag calls for %d frames, got %d", totalFrames/maxTerminalOpenBatchFrames, totalFrames, openCalls)
	}
	if maxPumpDepth != 1 {
		t.Fatalf("expected iterative drain (pumpTerminalOpenQueue stack depth == 1), got %d", maxPumpDepth)
	}
	for i, slot := range backing {
		if slot != nil {
			t.Fatalf("openQueue backing slot %d was not zeroed", i)
		}
	}
	deliveredCount := 0
	for _, eff := range res.Effects {
		if d := eff.GetTransport().GetTerminalDeliverOutput(); d != nil {
			deliveredCount += len(d.Frames)
		}
	}
	if deliveredCount != totalFrames {
		t.Fatalf("expected %d delivered frames, got %d", totalFrames, deliveredCount)
	}

	// Also verify pumpTerminalSendQueue iterative drain + backing-array zeroing on 64 queued frames.
	sendBacking := make([]*pendingTermSend, TerminalMaxOutboundQueueFrames)
	for i := range sendBacking {
		sendBacking[i] = &pendingTermSend{
			purpose:    devicesec.TerminalInput,
			isInput:    true,
			frameBytes: mustMarshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Input{Input: []byte("a")}}),
		}
	}
	ts.sendQueue = sendBacking
	ts.sendPendingFrames = len(sendBacking)
	e.HandleEvent(&corev1.Event{
		NowMs: 10_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{
				RandomBytes: bytes.Repeat([]byte{0x77}, 4096),
			},
		}}},
	})

	maxSendDepth := 0
	sealCalls := 0
	e.secEngine.SetAsyncSink(&depthCheckSink{
		inner: origSink,
		onSeal: func() {
			sealCalls++
			var pcs [64]uintptr
			n := runtime.Callers(1, pcs[:])
			frames := runtime.CallersFrames(pcs[:n])
			depth := 0
			for {
				fr, more := frames.Next()
				if strings.Contains(fr.Function, "pumpTerminalSendQueue") {
					depth++
				}
				if !more {
					break
				}
			}
			if depth > maxSendDepth {
				maxSendDepth = depth
			}
		},
	})

	prev2, ctx2 := e.BeginStep()
	e.pumpTerminalSendQueue(ctx2, ts)
	sendRes := e.EndStep(prev2, ctx2)

	// Drive async KeySign effects emitted by SealEnvelopeTag until all 64 frames finish sealing.
	for step := 0; step < TerminalMaxOutboundQueueFrames+4 && ts.sendPendingFrames > 0; step++ {
		var signEff *corev1.SecurityKeySignEffect
		for _, eff := range sendRes.Effects {
			if ks := eff.GetSecurity().GetSecurityKeySign(); ks != nil {
				signEff = ks
				break
			}
		}
		if signEff == nil {
			break
		}
		sig := bytes.Repeat([]byte{7}, 64)
		_, sendRes = e.HandleEvent(&corev1.Event{
			NowMs: 10_000,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{
				SecurityKeySigned: &corev1.SecurityKeySignedEvent{
					OpId:      signEff.OpId,
					Signature: sig,
				},
			}}},
		})
	}

	if ts.sendQueue != nil || ts.sendPendingFrames != 0 {
		t.Fatalf("expected drained sendQueue, got len=%d pending=%d", len(ts.sendQueue), ts.sendPendingFrames)
	}
	if sealCalls != TerminalMaxOutboundQueueFrames {
		t.Fatalf("expected %d sealed frames, got %d", TerminalMaxOutboundQueueFrames, sealCalls)
	}
	if maxSendDepth > 1 {
		t.Fatalf("expected non-recursive send drain (pumpTerminalSendQueue stack depth <= 1), got %d", maxSendDepth)
	}
	for i, slot := range sendBacking {
		if slot != nil {
			t.Fatalf("sendQueue backing slot %d was not zeroed", i)
		}
	}
}

type depthCheckSink struct {
	inner  security.AsyncSink
	onOpen func()
	onSeal func()
}

func (s *depthCheckSink) OnOpenBatchDone(tag uint64, results []security.OpenResult) {
	if s.onOpen != nil {
		s.onOpen()
	}
	s.inner.OnOpenBatchDone(tag, results)
}
func (s *depthCheckSink) OnSealEnvelopeDone(tag uint64, res security.SealResult, err error) {
	if s.onSeal != nil {
		s.onSeal()
	}
	s.inner.OnSealEnvelopeDone(tag, res, err)
}
func (s *depthCheckSink) OnSyncStatesDone(tag uint64, err error) { s.inner.OnSyncStatesDone(tag, err) }
func (s *depthCheckSink) OnAuthTokenDone(tag uint64, res security.AuthTokenResult) {
	s.inner.OnAuthTokenDone(tag, res)
}
func (s *depthCheckSink) OnKeySignDone(tag uint64, sig []byte, err error) {
	s.inner.OnKeySignDone(tag, sig, err)
}
func (s *depthCheckSink) OnKeyAgreeDone(tag uint64, shared []byte, err error) {
	s.inner.OnKeyAgreeDone(tag, shared, err)
}
func (s *depthCheckSink) OnSecurityStateChanged() { s.inner.OnSecurityStateChanged() }

func TestPrefsQueueHeadZeroing(t *testing.T) {
	e := NewEngine()
	e.running = true
	backing := []prefsQueueItem{
		{OpID: "op-1", Path: "/p1", Op: &lists.FullPrefsOp{Path: "/p1"}},
	}
	e.prefsQueue = backing

	prev, ctx := e.BeginStep()
	e.finishPrefsOp(ctx, world.Reason{})
	_ = e.EndStep(prev, ctx)

	if e.prefsQueue != nil {
		t.Fatalf("expected drained prefsQueue to reset to nil, got len=%d", len(e.prefsQueue))
	}
	if backing[0].OpID != "" || backing[0].Op != nil {
		t.Fatalf("expected popped prefsQueue backing slot zeroed, got %+v", backing[0])
	}
}

func TestIngestDecodedEventsRebuildsReducerOnceForBatchSkeletonReplacement(t *testing.T) {
	e := NewEngine()
	sid := "s-skel-batch"
	e.sessions[sid] = &SessionEntry{
		Session: lists.Session{
			ID:        sid,
			MachineID: "m1",
			Info:      &v1.Session{Id: sid, Agent: v1.Agent_AGENT_CODEX},
		},
	}
	b := &EventBuffer{
		SessionID:       sid,
		windowStartSeq:  1,
		verifiedSeqs:    make(map[uint64]bool),
		unavailableSeqs: make(map[uint64]bool),
		pending:         make(map[uint64]*v1.Event),
	}
	// Seed 200 events where seq 1..100 are skeletons and 101..200 are normal events.
	for seq := uint64(1); seq <= 200; seq++ {
		if seq <= 100 {
			b.events = append(b.events, &v1.Event{
				Seq:  seq,
				Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: projection.SkeletonNote}},
			})
		} else {
			b.events = append(b.events, &v1.Event{
				Seq:  seq,
				Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "ok"}},
			})
		}
	}
	b.rebuildReducer(v1.Agent_AGENT_CODEX)
	e.buffers[sid] = b

	// Replace all 100 skeletons in one batch plus append seq 201.
	items := make([]decodedEventItem, 0, 101)
	for seq := uint64(1); seq <= 100; seq++ {
		items = append(items, decodedEventItem{
			Seq:      seq,
			Verified: true,
			Event:    &v1.Event{Seq: seq, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "real msg"}}},
		})
	}
	items = append(items, decodedEventItem{
		Seq:      201,
		Verified: true,
		Event:    &v1.Event{Seq: 201, Kind: &v1.Event_TurnStarted{TurnStarted: &v1.TurnStarted{}}},
	})

	prev, ctx := e.BeginStep()
	ok := e.ingestDecodedEvents(ctx, sid, b, items, false, false, true, true)
	_ = e.EndStep(prev, ctx)
	if !ok {
		t.Fatal("ingestDecodedEvents returned false")
	}
	if len(b.events) != 201 {
		t.Fatalf("len(b.events) = %d, want 201", len(b.events))
	}
	if got := b.events[0].GetUserMessage().GetText(); got != "real msg" {
		t.Fatalf("replaced skeleton text = %q, want %q", got, "real msg")
	}
	snap := e.SessionSnapshot(sid)
	if snap.Projection == nil || !snap.Projection.Running {
		t.Fatalf("expected rebuilt projection Running=true after batch replacement + seq 201 TurnStarted, got %+v", snap.Projection)
	}
}
