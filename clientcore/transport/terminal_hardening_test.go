package transport

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/peerwire"
)

func enablePhase3Caps(t *testing.T, coord *Coordinator, rid RoundID, now int64) {
	t.Helper()
	r := coord.rounds[rid]
	if r == nil {
		t.Fatalf("missing round %d", rid)
	}
	var capID [16]byte
	capID[0] = 0x77
	capBody := peerwire.CapabilitiesBody(capID, uint64(now+55_000))
	_, _ = coord.decodeControl(now, r, linkcore.HandleControl{
		Frame: peerwire.Opened{
			Context: peerwire.Context{Class: 2, Seq: 10, Issued: uint64(now), Deadline: uint64(now + 55_000)},
			Type:    1,
			Payload: capBody,
			Hash:    bytes.Repeat([]byte{0xaa}, 32),
		},
	})
	_ = coord.take()
	if st := coord.Status(now, r.machine); st.Terminal != Direct {
		t.Fatalf("enablePhase3Caps failed: Status.Terminal=%v want Direct", st.Terminal)
	}
}

// signAndOpenControls signs any CoordKeySign effects emitted by coord, feeds the
// signatures back via OnKeySigned, and opens every resulting Class=2 control
// frame using the daemon's perspective.
func signAndOpenControls(t *testing.T, coord *Coordinator, client, daemon *coordActor, rid RoundID, now int64, effs []CoordEffect) []peerwire.Opened {
	t.Helper()
	r := coord.rounds[rid]
	if r == nil {
		t.Fatalf("missing round %d", rid)
	}
	daemonPub := r.session.Peer()
	queue := append([]CoordEffect(nil), effs...)
	var opened []peerwire.Opened
	for len(queue) > 0 {
		e := queue[0]
		queue = queue[1:]
		switch v := e.(type) {
		case CoordKeySign:
			sig := ed25519.Sign(client.signPriv, v.Message)
			more := coord.OnKeySigned(now, v.OpID, sig, true)
			queue = append(queue, more...)
		case CoordSignalSend:
			raw := peerwire.PB(
				peerwire.B(1, []byte(client.id)),
				peerwire.B(2, v.ToDevice),
				peerwire.U(3, uint64(v.FrameClass)),
				peerwire.B(4, v.FrameID),
				peerwire.B(5, v.Sealed),
			)
			o, err := coord.codec.Open(raw, coord.selfPub, daemonPub, r.shared, uint64(now))
			if err != nil {
				t.Fatalf("daemon failed to open client signal/control frame: %v", err)
			}
			if o.Context.Class == 2 {
				opened = append(opened, o)
			}
		}
	}
	return opened
}

// driveEstablishedPair establishes a full Coordinator <-> linkcore.Session pair
// and returns the live established daemon linkcore.Session alongside coord.
func driveEstablishedPair(t *testing.T) (*Coordinator, *coordActor, *coordActor, *linkcore.Session, int64, RoundID, uint64) {
	t.Helper()
	client := newCoordActor(t, 31, 1)
	daemon := newCoordActor(t, 32, 2)
	domain := sha256.Sum256([]byte("d-pair"))
	headHash := sha256.Sum256([]byte("h-pair"))
	acct := "00000000000000000000000000000001"
	psk := bytes.Repeat([]byte{0x42}, 32)
	codec, err := peerwire.NewCodec(acct, domain, headHash, 1, 19, psk)
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1_700_000_000_000)
	coord := NewCoordinator(CoordConfig{
		Supported:       true,
		Account:         acct,
		ProtocolVersion: 19,
	})
	coord.ProvideRandomBytes(now, testOSRandom(CoordEntropyRefillBytes))
	coord.SetMainLeg(now, true)
	effs := coord.OnSecuritySnapshot(now, CoordSecuritySnapshot{
		Member: true, Account: acct, Domain: domain,
		Head: "head-pair", HeadHash: headHash, Epoch: 1, StartedAt: now, LeaseNotAfter: now + 600_000,
		SelfID: client.id, SelfEdPub: client.signPub, SelfXPub: client.xPub, PeerPSK: psk,
		Members: []CoordMember{
			{ID: client.id, EdPub: client.signPub, XPub: client.xPub, Self: true, Kind: MemberKindClient},
			{ID: daemon.id, EdPub: daemon.signPub, XPub: daemon.xPub, Kind: MemberKindMachine},
		},
	})
	for _, e := range effs {
		if a, ok := e.(CoordKeyAgree); ok {
			effs = coord.OnKeyAgreed(now, a.OpID, client.agree(daemon.xPub), true)
		}
	}

	daemonPub := peerwire.Public{
		ID:       []byte(daemon.id),
		Role:     2,
		Instance: bytes.Repeat([]byte{0x44}, 16),
		Boot:     bytes.Repeat([]byte{0x55}, 32),
		Sign:     daemon.signPub[:],
		Box:      daemon.xPub[:],
	}
	clientMember := peerwire.Public{ID: []byte(client.id), Role: 1, Sign: client.signPub[:], Box: client.xPub[:]}
	type pcState struct {
		use       uint64
		sdp       []byte
		remote    []byte
		connected bool
	}
	clientPCs := map[uint64]*pcState{}
	daemonPCs := map[uint64]*pcState{}
	var daemonSess *linkcore.Session
	var toDaemon, toClient [][]byte
	var readPC uint64
	var signQ []CoordKeySign

	var handleD func([]linkcore.Effect)
	handleD = func(list []linkcore.Effect) {
		for _, e := range list {
			switch e := e.(type) {
			case linkcore.SignFrame:
				sig := ed25519.Sign(daemon.signPriv, e.Message)
				handleD(daemonSess.Handle(linkcore.FrameSigned{Op: e.Op, Signature: sig}, uint64(now)))
			case linkcore.TransmitFrame:
				toClient = append(toClient, e.Raw)
			case linkcore.CreatePC:
				daemonPCs[e.ID] = &pcState{use: e.Use}
				handleD(daemonSess.Handle(linkcore.PCCreated{ID: e.ID, OK: true}, uint64(now)))
			case linkcore.DescribePC:
				p := daemonPCs[e.ID]
				p.sdp = fakeCoordSDP(int(e.ID + 300))
				handleD(daemonSess.Handle(linkcore.PCDescribed{ID: e.ID, OK: true, SDP: p.sdp}, uint64(now)))
			case linkcore.SetRemotePC:
				daemonPCs[e.ID].remote = e.SDP
				handleD(daemonSess.Handle(linkcore.PCRemoteSet{ID: e.ID, OK: true}, uint64(now)))
			case linkcore.AddCandidatesPC:
				handleD(daemonSess.Handle(linkcore.PCCandidatesAdded{ID: e.ID, OK: true}, uint64(now)))
			}
		}
	}
	var handleC func([]CoordEffect)
	handleC = func(list []CoordEffect) {
		for _, e := range list {
			switch e := e.(type) {
			case CoordKeySign:
				signQ = append(signQ, e)
			case CoordSignalSend:
				toDaemon = append(toDaemon, peerwire.PB(
					peerwire.B(1, []byte(client.id)),
					peerwire.B(2, e.ToDevice),
					peerwire.U(3, uint64(e.FrameClass)),
					peerwire.B(4, e.FrameID),
					peerwire.B(5, e.Sealed),
				))
				coord.OnSignalDelivery(now, e.FrameID, 1, 0)
			case CoordPcCreate:
				if e.Use == UseRead {
					readPC = e.PCID
				}
				clientPCs[e.PCID] = &pcState{use: uint64(e.Use)}
				handleC(coord.OnPcCreated(now, e.PCID, true))
			case CoordPcDescribe:
				p := clientPCs[e.PCID]
				p.sdp = fakeCoordSDP(int(e.PCID + 100))
				handleC(coord.OnPcDescription(now, e.PCID, p.sdp, true))
			case CoordPcSetRemote:
				clientPCs[e.PCID].remote = e.SDP
				handleC(coord.OnPcRemoteSet(now, e.PCID, true, ""))
			case CoordPcAddCandidates:
				handleC(coord.OnPcCandidatesAdded(now, e.PCID, true, ""))
			}
		}
	}
	handleC(effs)
	for step := 0; step < 30 && !coord.Ready(now, daemon.id, Hint{Use: UseRead}); step++ {
		for len(signQ) > 0 {
			s := signQ[0]
			signQ = signQ[1:]
			handleC(coord.OnKeySigned(now, s.OpID, ed25519.Sign(client.signPriv, s.Message), true))
		}
		for len(toDaemon) > 0 {
			raw := toDaemon[0]
			toDaemon = toDaemon[1:]
			if daemonSess == nil {
				opened, err := codec.Open(raw, clientMember, daemonPub, daemon.agree(client.xPub), uint64(now))
				if err != nil {
					t.Fatalf("daemon open initial frame: %v", err)
				}
				sess, initEffs, err := linkcore.NewSession(linkcore.SessionConfig{
					Self: daemonPub,
					Peer: peerwire.Public{
						ID:       []byte(client.id),
						Role:     1,
						Instance: opened.Context.SenderInstance,
						Boot:     opened.Context.SenderBoot,
						Sign:     client.signPub[:],
						Box:      client.xPub[:],
					},
					Shared:     daemon.agree(client.xPub),
					Codec:      codec,
					Connection: opened.Context.Connection,
					Deadline:   opened.Context.Deadline,
					Entropy:    bytes.NewReader(testOSRandom(64 << 10)),
					Allow:      func() bool { return true },
				}, false, uint64(now))
				if err != nil {
					t.Fatalf("NewSession(daemon): %v", err)
				}
				daemonSess = sess
				handleD(initEffs)
			}
			handleD(daemonSess.Handle(linkcore.FrameReceived{Raw: raw}, uint64(now)))
		}
		for len(toClient) > 0 {
			raw := toClient[0]
			toClient = toClient[1:]
			handleC(coord.OnSignalReceived(now, raw))
		}
		for pcID, cpc := range clientPCs {
			for dID, dpc := range daemonPCs {
				if !cpc.connected && !dpc.connected && cpc.sdp != nil && string(dpc.remote) == string(cpc.sdp) && dpc.sdp != nil && string(cpc.remote) == string(dpc.sdp) {
					cpc.connected, dpc.connected = true, true
					handleC(coord.OnPcState(now, pcID, StateConn, "connected"))
					handleC(coord.OnDcState(now, pcID, true))
					handleD(daemonSess.Handle(linkcore.PCStateChanged{ID: dID, State: linkcore.PCConnected, Valid: true}, uint64(now)))
				}
			}
		}
		now += 25
		handleC(coord.OnSessionTimer(now))
		if daemonSess != nil {
			handleD(daemonSess.Handle(linkcore.Tick{}, uint64(now)))
		}
	}
	if !coord.Ready(now, daemon.id, Hint{Use: UseRead}) || daemonSess == nil || !daemonSess.View().Established {
		t.Fatalf("pair failed to establish: ready=%v daemonSess=%v", coord.Ready(now, daemon.id, Hint{Use: UseRead}), daemonSess != nil)
	}
	var rid RoundID
	for id, r := range coord.rounds {
		if r != nil && !r.ended {
			rid = id
		}
	}
	return coord, client, daemon, daemonSess, now, rid, readPC
}

func drainRandPool(c *Coordinator) {
	buf := make([]byte, c.randPool.Avail())
	if len(buf) > 0 {
		_, _ = c.randPool.Read(buf)
	}
}

// TestCoordinatorMultiPageInputStatusReconciliation verifies P0-1 end-to-end:
// multi-page (>32 details, 3 pages covering 70 applied details) InputStatus
// reconciliation between Coordinator and daemon-side TerminalStream + token-keyed
// snapshot cache succeeds without falling into daemon_unavailable, resending only
// the 2 unapplied inputs (seq 71..72).
func TestCoordinatorMultiPageInputStatusReconciliation(t *testing.T) {
	coord, client, daemon, now, _, rid, readPC := driveEstablishedCoordRound(t, "127.0.0.1", "")
	enablePhase3Caps(t, coord, rid, now)
	r := coord.rounds[rid]
	coord.engine.freshUntil = now + 600_000

	streamID := "mp00123456789abcdef0123456789abc"
	_ = coord.TerminalDirectOpen(now, streamID, daemon.id, "sess-mp", []byte("relayleg000000mp"))
	attachEffs := coord.TerminalDirectLeg(now+1, streamID, []byte("relayleg000000mp"), false, true, 0)
	_ = signAndOpenControls(t, coord, client, daemon, rid, now+1, attachEffs)

	// Daemon stream applies seq 1..70; client caches seq 1..72 (unacked).
	daemonTS := linkcore.NewTerminalStream(streamID, "sess-mp", client.id, "daemon-inst", uint64(now))
	for seq := uint64(1); seq <= 72; seq++ {
		env := []byte(fmt.Sprintf("sealed-input-%02d", seq))
		h := sha256.Sum256(env)
		_ = coord.TerminalDirectInput(now+int64(seq), streamID, seq, true, uint64(now+120_000), env, h[:])
		if seq <= 70 {
			act, _, err := daemonTS.ReceiveInput(uint64(now+int64(seq)), linkcore.TermFrame{
				Seq:         seq,
				PayloadHash: h,
				DeadlineMs:  uint64(now + 120_000),
				RawBytes:    len(env),
				IsInput:     true,
				InputBytes:  uint32(len(env)),
			})
			if err != nil || act != linkcore.TermInputRun {
				t.Fatalf("daemon ReceiveInput seq=%d: act=%d err=%v", seq, act, err)
			}
			_, _, _, _, _ = daemonTS.CompleteInput(uint64(now+int64(seq)), seq, linkcore.TermOutcomeApplied, uint32(len(env)), uint32(len(env)), 0)
		}
	}

	// Simulate direct leg drop -> reattach trigger initiates InputStatus query (page 1).
	_ = coord.TerminalDirectLeg(now+200, streamID, nil, true, false, readPC)
	coord.attachDirectTerminalsForMachine(now+210, daemon.id)
	effs := coord.take()

	// Emulate daemon's token-keyed hub.snapshots + 32-detail page cap.
	daemonSnapshots := map[string]linkcore.TermStatusSnapshot{}
	pagesServed := 0
	var finalEffs []CoordEffect
	seenQIDs := map[string]struct{}{}

	for step := 0; step < 6; step++ {
		stepNow := now + 220 + int64(step*10)
		ctrls := signAndOpenControls(t, coord, client, daemon, rid, stepNow, effs)
		var req *linkcore.InputStatusMsg
		for _, o := range ctrls {
			if o.Type == linkcore.ControlInputStatus {
				m, err := linkcore.DecodeInputStatus(o.Payload)
				if err != nil {
					t.Fatalf("decode InputStatus: %v", err)
				}
				req = &m
				break
			}
		}
		if req == nil {
			finalEffs = append(finalEffs, effs...)
			break
		}
		qidHex := hex.EncodeToString(req.QueryID)
		if _, dup := seenQIDs[qidHex]; dup {
			t.Fatalf("expected fresh QueryID on each page, repeated %s", qidHex)
		}
		seenQIDs[qidHex] = struct{}{}

		var snap linkcore.TermStatusSnapshot
		if len(req.SnapshotToken) > 0 {
			tokKey := req.Stream + "/" + hex.EncodeToString(req.SnapshotToken)
			cached, ok := daemonSnapshots[tokKey]
			if !ok || !linkcore.VerifySnapshotToken(cached.State, req.SnapshotToken) {
				t.Fatalf("page %d token cache miss for key=%s", pagesServed+1, tokKey)
			}
			snap = cached
		} else {
			var ready bool
			snap, ready = daemonTS.QueryStatusPaged(uint64(stepNow), qidHex, req.FromSeq, req.Limit, uint64(stepNow+10_000))
			if !ready {
				t.Fatalf("expected ready snapshot")
			}
			daemonSnapshots[req.Stream+"/"+hex.EncodeToString(snap.Token[:])] = snap
		}

		// Build 32-detail page exactly like internal/relay/terminal.go:buildInputStatusReplyPage.
		var filtered []linkcore.TermFrameStatus
		for _, d := range snap.State.ToDaemon.Details {
			if d.Seq >= req.FromSeq {
				filtered = append(filtered, d)
			}
		}
		const maxPerPage = 32
		complete := len(filtered) <= maxPerPage
		var nextSeq uint64
		if !complete {
			nextSeq = filtered[maxPerPage].Seq
			filtered = filtered[:maxPerPage]
		}
		pageState := snap.State
		pageState.ToDaemon.Details = filtered
		repBody := linkcore.EncodeInputStatusReply(linkcore.InputStatusReplyMsg{
			Stream:        req.Stream,
			QueryID:       req.QueryID, // echo current page QueryID
			Available:     true,
			Complete:      complete,
			NextSeq:       nextSeq,
			SnapshotToken: snap.Token[:],
			State:         pageState,
		})
		pagesServed++

		_, _ = coord.decodeControl(stepNow+5, r, linkcore.HandleControl{
			Frame: peerwire.Opened{
				Context: peerwire.Context{Class: 2, Seq: uint64(50 + step), Issued: uint64(stepNow), Deadline: uint64(stepNow + 10_000)},
				Type:    linkcore.ControlInputStatusReply,
				Payload: repBody,
				Hash:    bytes.Repeat([]byte{byte(0xc0 + step)}, 32),
			},
		})
		effs = coord.take()
		if complete {
			finalEffs = append(finalEffs, effs...)
			break
		}
	}

	if pagesServed != 3 {
		t.Fatalf("expected 3 paginated replies for 70 details (32+32+6), got %d", pagesServed)
	}
	ct := coord.termStreams[streamID]
	if ct == nil || ct.needsConfirm || !ct.directAttached {
		t.Fatalf("multi-page reconciliation failed to return live+attached: ct=%+v", ct)
	}
	var resent [][]byte
	for _, e := range finalEffs {
		if st, ok := e.(CoordTerminalState); ok && st.Reason == "daemon_unavailable" {
			t.Fatalf("unexpected daemon_unavailable on multi-page InputStatus")
		}
		if se, ok := e.(CoordTerminalSend); ok && se.DirectPCID == readPC {
			resent = append(resent, se.SealedEnvelope)
		}
	}
	if len(resent) != 2 || !bytes.Equal(resent[0], []byte("sealed-input-71")) || !bytes.Equal(resent[1], []byte("sealed-input-72")) {
		t.Fatalf("expected only seq 71..72 resent after 3-page reconciliation, got %q", resent)
	}
}

// TestCoordinatorSustainedMirroredOutputDoesNotExhaustReplayCaches verifies P0-2:
// sustained hot-standby mirrored DirectPath terminal output (6,000 frames over 5
// simulated minutes, every frame arriving on BOTH relay and direct = 12,000 calls)
// throttles ControlAck cadence and expires replay caches at c.Deadline so neither
// daemon authReservations (2048) nor linkcore.Session controlSeen (2047) fills up.
func TestCoordinatorSustainedMirroredOutputDoesNotExhaustReplayCaches(t *testing.T) {
	coord, client, daemon, daemonSess, base, rid, readPC := driveEstablishedPair(t)
	enablePhase3Caps(t, coord, rid, base)
	r := coord.rounds[rid]
	daemonPub := r.session.Peer()

	streamID := "p020123456789abcdef0123456789abc"
	_ = coord.TerminalDirectOpen(base, streamID, daemon.id, "sess-p02", []byte("relayleg00000p02"))
	initEffs := coord.TerminalDirectLeg(base+1, streamID, []byte("relayleg00000p02"), false, true, 0)
	_ = signAndOpenControls(t, coord, client, daemon, rid, base+1, initEffs)

	// Simulate 5 full minutes (300s) of 20 fps mirrored output = 6,000 frames (12,000 deliveries).
	authReservations := map[string]uint64{} // mirrors internal/relay/direct_limits.go (until = c.Deadline)
	maxAuthRes := 0
	totalAcks := 0
	acceptedOnDaemon := 0

	feedDaemon := func(now int64, effs []CoordEffect) {
		queue := append([]CoordEffect(nil), effs...)
		for len(queue) > 0 {
			e := queue[0]
			queue = queue[1:]
			switch v := e.(type) {
			case CoordNeedEntropy:
				queue = append(queue, coord.ProvideRandomBytes(now, testOSRandom(CoordEntropyRefillBytes))...)
			case CoordKeySign:
				sig := ed25519.Sign(client.signPriv, v.Message)
				queue = append(queue, coord.OnKeySigned(now, v.OpID, sig, true)...)
			case CoordSignalSend:
				raw := peerwire.PB(
					peerwire.B(1, []byte(client.id)),
					peerwire.B(2, v.ToDevice),
					peerwire.U(3, uint64(v.FrameClass)),
					peerwire.B(4, v.FrameID),
					peerwire.B(5, v.Sealed),
				)
				o, err := coord.codec.Open(raw, coord.selfPub, daemonPub, r.shared, uint64(now))
				if err != nil {
					t.Fatalf("open control at t=%d: %v", now-base, err)
				}
				if o.Context.Class != 2 {
					continue
				}
				if o.Type == linkcore.ControlAck {
					totalAcks++
				}
				// Mirror direct_limits.go: prune expired (wall > entry.until) and reserve with until=c.Deadline.
				nowU := uint64(now)
				for h, until := range authReservations {
					if nowU > until {
						delete(authReservations, h)
					}
				}
				if len(authReservations) >= 2048 {
					t.Fatalf("authReservations exhausted (>=2048) at t=+%dms", now-base)
				}
				authReservations[string(o.Hash)] = o.Context.Deadline
				if len(authReservations) > maxAuthRes {
					maxAuthRes = len(authReservations)
				}

				// Deliver into real daemon linkcore.Session and ensure HandleControl fires (never rejected for full controlSeen!).
				deffs := daemonSess.Handle(linkcore.FrameReceived{Raw: raw}, nowU)
				sawHandled := false
				for _, de := range deffs {
					if hc, ok := de.(linkcore.HandleControl); ok {
						sawHandled = true
						acceptedOnDaemon++
						_ = daemonSess.Handle(linkcore.ControlHandled{Op: hc.Op}, nowU)
					}
				}
				if !sawHandled {
					t.Fatalf("daemon linkcore.Session dropped control frame (seq=%d type=%d) at t=+%dms (controlSeen exhaustion!)", o.Context.Seq, o.Type, now-base)
				}
			}
		}
	}

	const totalFrames = 6000
	const frameStepMs = 50 // 20 fps -> 300,000 ms (5 minutes)
	for seq := uint64(1); seq <= totalFrames; seq++ {
		now := base + int64(seq)*frameStepMs
		coord.engine.freshUntil = now + 60_000
		payload := []byte("chunk")
		h := sha256.Sum256(payload)
		// First copy via direct, mirrored duplicate via relay 2ms later.
		e1 := coord.TerminalDirectOutput(now, streamID, seq, uint64(now+10_000), h[:], payload, true, readPC)
		feedDaemon(now, e1)
		e2 := coord.TerminalDirectOutput(now+2, streamID, seq, uint64(now+10_000), h[:], payload, false, 0)
		feedDaemon(now+2, e2)
		if seq%5 == 0 { // 250ms tick
			coord.stepClientTerminals(now + 3)
			feedDaemon(now+3, coord.take())
			_ = daemonSess.Handle(linkcore.Tick{}, uint64(now+3))
		}
	}

	if totalAcks == 0 {
		t.Fatal("expected periodic/batch ControlAcks during sustained output, got 0")
	}
	if totalAcks > 1500 {
		t.Fatalf("expected throttled ControlAck cadence over 5min (<=1500), got %d", totalAcks)
	}
	if maxAuthRes > 128 {
		t.Fatalf("expected bounded live authReservations (<=128, cap 2048), peaked at %d", maxAuthRes)
	}
	if acceptedOnDaemon != totalAcks {
		t.Fatalf("daemon accepted %d/%d ControlAcks", acceptedOnDaemon, totalAcks)
	}
}

// TestCoordinatorInternalClosesAndConfirmRebuildEmitClosePath verifies P1-2 (client):
// output_gap_timeout, conflict, input_cache_full, and TerminalDirectConfirmRebuild
// (even when !ct.directAttached) all emit ControlClosePath(Reason=1) before deleting
// the stream so the daemon cancels liveTerminal and does not leak tmux PTYs.
func TestCoordinatorInternalClosesAndConfirmRebuildEmitClosePath(t *testing.T) {
	assertClosePath := func(t *testing.T, coord *Coordinator, client, daemon *coordActor, rid RoundID, now int64, streamID string, effs []CoordEffect) {
		t.Helper()
		ctrls := signAndOpenControls(t, coord, client, daemon, rid, now, effs)
		for _, o := range ctrls {
			if o.Type != linkcore.ControlClosePath {
				continue
			}
			if _, err := peerwire.KnownPayload(2, o.Type, o.Payload); err != nil {
				t.Fatalf("emitted ClosePath failed wire schema validation: %v", err)
			}
			msg, err := linkcore.DecodeClosePath(o.Payload)
			if err != nil {
				t.Fatalf("decode ClosePath: %v", err)
			}
			if msg.Stream == streamID && msg.Reason == 1 && len(msg.LegID) == 16 && msg.PathGeneration >= 1 {
				return
			}
		}
		t.Fatalf("expected ControlClosePath(Reason=1) for stream %s, got controls=%d", streamID, len(ctrls))
	}

	t.Run("output_gap_timeout", func(t *testing.T) {
		coord, client, daemon, now, _, rid, readPC := driveEstablishedCoordRound(t, "127.0.0.1", "")
		enablePhase3Caps(t, coord, rid, now)
		coord.engine.freshUntil = now + 60_000
		sid := "cp01123456789abcdef0123456789abc"
		_ = coord.TerminalDirectOpen(now, sid, daemon.id, "s1", []byte("relay00000000cp1"))
		_ = signAndOpenControls(t, coord, client, daemon, rid, now+1, coord.TerminalDirectLeg(now+1, sid, []byte("relay00000000cp1"), false, true, 0))
		h2 := sha256.Sum256([]byte("out-2"))
		_ = coord.TerminalDirectOutput(now+10, sid, 2, uint64(now+500), h2[:], []byte("out-2"), true, readPC)
		coord.stepClientTerminals(now + 500)
		effs := coord.take()
		assertClosePath(t, coord, client, daemon, rid, now+500, sid, effs)
		if coord.termStreams[sid] != nil {
			t.Fatal("stream not deleted after output_gap_timeout")
		}
	})

	t.Run("conflict", func(t *testing.T) {
		coord, client, daemon, now, _, rid, readPC := driveEstablishedCoordRound(t, "127.0.0.1", "")
		enablePhase3Caps(t, coord, rid, now)
		sid := "cp02123456789abcdef0123456789abc"
		_ = coord.TerminalDirectOpen(now, sid, daemon.id, "s2", []byte("relay00000000cp2"))
		_ = signAndOpenControls(t, coord, client, daemon, rid, now+1, coord.TerminalDirectLeg(now+1, sid, []byte("relay00000000cp2"), false, true, 0))
		h1 := sha256.Sum256([]byte("out-1"))
		hBad := sha256.Sum256([]byte("out-1-tampered"))
		_ = coord.TerminalDirectOutput(now+10, sid, 1, 0, h1[:], []byte("out-1"), true, readPC)
		effs := coord.TerminalDirectOutput(now+12, sid, 1, 0, hBad[:], []byte("out-1-tampered"), false, 0)
		assertClosePath(t, coord, client, daemon, rid, now+12, sid, effs)
		if coord.termStreams[sid] != nil {
			t.Fatal("stream not deleted after conflict")
		}
	})

	t.Run("input_cache_full", func(t *testing.T) {
		coord, client, daemon, now, _, rid, _ := driveEstablishedCoordRound(t, "127.0.0.1", "")
		enablePhase3Caps(t, coord, rid, now)
		sid := "cp03123456789abcdef0123456789abc"
		_ = coord.TerminalDirectOpen(now, sid, daemon.id, "s3", []byte("relay00000000cp3"))
		_ = signAndOpenControls(t, coord, client, daemon, rid, now+1, coord.TerminalDirectLeg(now+1, sid, []byte("relay00000000cp3"), false, true, 0))
		oversized := bytes.Repeat([]byte("x"), linkcore.TermInputCacheMaxBytes+1024)
		h := sha256.Sum256(oversized)
		effs := coord.TerminalDirectInput(now+10, sid, 1, true, 0, oversized, h[:])
		assertClosePath(t, coord, client, daemon, rid, now+10, sid, effs)
		if coord.termStreams[sid] != nil {
			t.Fatal("stream not deleted after input_cache_full")
		}
	})

	t.Run("confirm_rebuild_when_direct_not_attached", func(t *testing.T) {
		coord, client, daemon, now, _, rid, readPC := driveEstablishedCoordRound(t, "127.0.0.1", "")
		enablePhase3Caps(t, coord, rid, now)
		sid := "cp04123456789abcdef0123456789abc"
		_ = coord.TerminalDirectOpen(now, sid, daemon.id, "s4", []byte("relay00000000cp4"))
		_ = signAndOpenControls(t, coord, client, daemon, rid, now+1, coord.TerminalDirectLeg(now+1, sid, []byte("relay00000000cp4"), false, true, 0))
		// Detach direct leg (so !ct.directAttached) and enter needsConfirm, while activeTerminalRound is still live.
		_ = coord.TerminalDirectLeg(now+10, sid, nil, true, false, readPC)
		ct := coord.termStreams[sid]
		ct.needsConfirm = true
		if ct.directAttached {
			t.Fatal("precondition: directAttached must be false")
		}
		effs := coord.TerminalDirectConfirmRebuild(now+20, sid)
		assertClosePath(t, coord, client, daemon, rid, now+20, sid, effs)
		if coord.termStreams[sid] != nil {
			t.Fatal("stream not deleted after ConfirmRebuild")
		}
	})
}

// TestCoordinatorEntropyExhaustionRetriesAllFourControlOps verifies P1-5:
// exhausting randPool before each of the 4 client control operations
// (Capabilities, AttachDirectPath, RelayRecovery, InputStatus including page 2)
// records pending retry state and automatically resumes on ProvideRandomBytes.
func TestCoordinatorEntropyExhaustionRetriesAllFourControlOps(t *testing.T) {
	t.Run("client_capabilities", func(t *testing.T) {
		coord, client, daemon, now, _, rid, _ := driveEstablishedCoordRound(t, "127.0.0.1", "")
		r := coord.rounds[rid]
		r.clientCapsSent = false
		r.wantClientCaps = false
		drainRandPool(coord)

		coord.maybeSendClientCapabilities(now+10, r)
		effs := coord.take()
		if r.clientCapsSent || !r.wantClientCaps {
			t.Fatalf("expected wantClientCaps=true, clientCapsSent=false on empty pool; got %v/%v", r.wantClientCaps, r.clientCapsSent)
		}
		sawNeed := false
		for _, e := range effs {
			if _, ok := e.(CoordNeedEntropy); ok {
				sawNeed = true
			}
		}
		if !sawNeed {
			t.Fatalf("expected CoordNeedEntropy on capabilities exhaustion")
		}

		refillEffs := coord.ProvideRandomBytes(now+15, testOSRandom(CoordEntropyRefillBytes))
		ctrls := signAndOpenControls(t, coord, client, daemon, rid, now+15, refillEffs)
		if !r.clientCapsSent || r.wantClientCaps {
			t.Fatalf("expected capabilities retried on refill: sent=%v want=%v", r.clientCapsSent, r.wantClientCaps)
		}
		foundCap := false
		for _, o := range ctrls {
			if o.Type == 1 {
				foundCap = true
			}
		}
		if !foundCap {
			t.Fatalf("expected Control 1 Capabilities frame after entropy refill")
		}
	})

	t.Run("attach_direct_path", func(t *testing.T) {
		coord, client, daemon, now, _, rid, readPC := driveEstablishedCoordRound(t, "127.0.0.1", "")
		enablePhase3Caps(t, coord, rid, now)
		sid := "en02123456789abcdef0123456789abc"
		_ = coord.TerminalDirectOpen(now, sid, daemon.id, "s-en2", []byte("relay00000000en2"))
		drainRandPool(coord)

		effs := coord.TerminalDirectLeg(now+5, sid, []byte("relay00000000en2"), false, true, 0)
		ct := coord.termStreams[sid]
		if ct.directAttached || !ct.pendingDirectAttach {
			t.Fatalf("expected pendingDirectAttach=true on empty pool, ct=%+v", ct)
		}
		_ = effs

		refillEffs := coord.ProvideRandomBytes(now+10, testOSRandom(CoordEntropyRefillBytes))
		ctrls := signAndOpenControls(t, coord, client, daemon, rid, now+10, refillEffs)
		if !ct.directAttached || ct.directPCID != readPC || ct.pendingDirectAttach {
			t.Fatalf("expected direct attach retried on refill, ct=%+v", ct)
		}
		foundAttach := false
		for _, o := range ctrls {
			if o.Type == linkcore.ControlAttachPath {
				foundAttach = true
			}
		}
		if !foundAttach {
			t.Fatalf("expected ControlAttachPath after entropy refill")
		}
	})

	t.Run("relay_recovery", func(t *testing.T) {
		coord, client, daemon, now, _, rid, _ := driveEstablishedCoordRound(t, "127.0.0.1", "")
		enablePhase3Caps(t, coord, rid, now)
		sid := "en03123456789abcdef0123456789abc"
		_ = coord.TerminalDirectOpen(now, sid, daemon.id, "s-en3", []byte("relay00000000en3"))
		_ = signAndOpenControls(t, coord, client, daemon, rid, now+1, coord.TerminalDirectLeg(now+1, sid, []byte("relay00000000en3"), false, true, 0))
		drainRandPool(coord)

		dropEffs := coord.TerminalDirectLeg(now+10, sid, []byte("relay00000000en3"), false, false, 0)
		ct := coord.termStreams[sid]
		if ct.relayRecoveryInFlight || !ct.needRelayRecoveryRetry {
			t.Fatalf("expected needRelayRecoveryRetry=true on empty pool, ct=%+v effs=%+v", ct, dropEffs)
		}

		refillEffs := coord.ProvideRandomBytes(now+15, testOSRandom(CoordEntropyRefillBytes))
		sawAttachRelay := false
		for _, e := range refillEffs {
			if _, ok := e.(CoordTerminalAttachRelay); ok {
				sawAttachRelay = true
			}
		}
		ctrls := signAndOpenControls(t, coord, client, daemon, rid, now+15, refillEffs)
		if !ct.relayRecoveryInFlight || ct.needRelayRecoveryRetry || !sawAttachRelay {
			t.Fatalf("expected relay recovery retried on refill: inFlight=%v retry=%v sawAttachRelay=%v", ct.relayRecoveryInFlight, ct.needRelayRecoveryRetry, sawAttachRelay)
		}
		foundAttach := false
		for _, o := range ctrls {
			if o.Type == linkcore.ControlAttachPath {
				foundAttach = true
			}
		}
		if !foundAttach {
			t.Fatalf("expected ControlAttachPath for relay recovery after refill")
		}
	})

	t.Run("input_status_query_including_page2_state", func(t *testing.T) {
		coord, client, daemon, now, _, rid, readPC := driveEstablishedCoordRound(t, "127.0.0.1", "")
		enablePhase3Caps(t, coord, rid, now)
		r := coord.rounds[rid]
		sid := "en04123456789abcdef0123456789abc"
		_ = coord.TerminalDirectOpen(now, sid, daemon.id, "s-en4", []byte("relay00000000en4"))
		_ = signAndOpenControls(t, coord, client, daemon, rid, now+1, coord.TerminalDirectLeg(now+1, sid, []byte("relay00000000en4"), false, true, 0))
		h1 := sha256.Sum256([]byte("k1"))
		_ = coord.TerminalDirectInput(now+5, sid, 1, true, 0, []byte("env1"), h1[:])
		_ = coord.TerminalDirectLeg(now+10, sid, nil, true, false, readPC)

		// Exhaust entropy BEFORE page 1 query.
		drainRandPool(coord)
		coord.attachDirectTerminalsForMachine(now+15, daemon.id)
		_ = coord.take()
		ct := coord.termStreams[sid]
		if ct.queryInFlight || !ct.pendingQueryRetry || ct.pendingQueryFromSeq != 1 {
			t.Fatalf("expected pendingQueryRetry(from=1) on empty pool, ct=%+v", ct)
		}

		// Refill entropy -> page 1 query sends automatically.
		refill1 := coord.ProvideRandomBytes(now+20, testOSRandom(CoordEntropyRefillBytes))
		ctrls1 := signAndOpenControls(t, coord, client, daemon, rid, now+20, refill1)
		var q1 *linkcore.InputStatusMsg
		for _, o := range ctrls1 {
			if o.Type == linkcore.ControlInputStatus {
				m, err := linkcore.DecodeInputStatus(o.Payload)
				if err != nil {
					t.Fatal(err)
				}
				q1 = &m
			}
		}
		if q1 == nil || !ct.queryInFlight || ct.pendingQueryRetry {
			t.Fatalf("expected page 1 InputStatus sent on refill, q1=%+v ct=%+v", q1, ct)
		}

		// Now exhaust entropy BEFORE page 1 reply arrives (which triggers page 2!).
		drainRandPool(coord)
		tok := bytes.Repeat([]byte{0x5a}, 32)
		p1Body := linkcore.EncodeInputStatusReply(linkcore.InputStatusReplyMsg{
			Stream:        sid,
			QueryID:       q1.QueryID,
			Available:     true,
			Complete:      false,
			NextSeq:       33,
			SnapshotToken: tok,
			State: linkcore.TermFlowState{
				ToDaemon: linkcore.TermWatermark{
					Processed: 40, InputSuccess: 40,
					Details: []linkcore.TermFrameStatus{{Seq: 1, PayloadHash: h1, Outcome: linkcore.TermOutcomeApplied}},
				},
			},
		})
		_, _ = coord.decodeControl(now+25, r, linkcore.HandleControl{
			Frame: peerwire.Opened{
				Context: peerwire.Context{Class: 2, Seq: 99, Issued: uint64(now + 25), Deadline: uint64(now + 10_000)},
				Type:    linkcore.ControlInputStatusReply,
				Payload: p1Body,
				Hash:    bytes.Repeat([]byte{0xd1}, 32),
			},
		})
		_ = coord.take()
		if !ct.pendingQueryRetry || ct.pendingQueryFromSeq != 33 || !bytes.Equal(ct.pendingQueryToken, tok) || len(ct.pendingDetails) != 1 {
			t.Fatalf("page 2 entropy exhaustion lost pagination state: retry=%v from=%d tok=%x details=%d",
				ct.pendingQueryRetry, ct.pendingQueryFromSeq, ct.pendingQueryToken, len(ct.pendingDetails))
		}

		// Refill entropy -> page 2 resumes at FromSeq=33 with preserved SnapshotToken & pendingDetails!
		refill2 := coord.ProvideRandomBytes(now+30, testOSRandom(CoordEntropyRefillBytes))
		ctrls2 := signAndOpenControls(t, coord, client, daemon, rid, now+30, refill2)
		var q2 *linkcore.InputStatusMsg
		for _, o := range ctrls2 {
			if o.Type == linkcore.ControlInputStatus {
				m, err := linkcore.DecodeInputStatus(o.Payload)
				if err != nil {
					t.Fatal(err)
				}
				q2 = &m
			}
		}
		if q2 == nil || q2.FromSeq != 33 || !bytes.Equal(q2.SnapshotToken, tok) || len(ct.pendingDetails) != 1 {
			t.Fatalf("expected page 2 resume at FromSeq=33 with preserved token+details, got q2=%+v details=%d", q2, len(ct.pendingDetails))
		}
	})
}

// TestCoordinatorInputStatusQueryMaxRetriesExhaustion verifies P2:
// exhausting termQueryMaxRetries transitions cleanly instead of staying stuck unattached.
func TestCoordinatorInputStatusQueryMaxRetriesExhaustion(t *testing.T) {
	t.Run("healthy_relay_no_unconfirmed_degrades_to_relay_fallback", func(t *testing.T) {
		coord, client, daemon, now, _, rid, readPC := driveEstablishedCoordRound(t, "127.0.0.1", "")
		enablePhase3Caps(t, coord, rid, now)
		coord.engine.freshUntil = now + 60_000
		sid := "qt01123456789abcdef0123456789abc"
		_ = coord.TerminalDirectOpen(now, sid, daemon.id, "s-qt1", []byte("relay00000000qt1"))
		_ = signAndOpenControls(t, coord, client, daemon, rid, now+1, coord.TerminalDirectLeg(now+1, sid, []byte("relay00000000qt1"), false, true, 0))
		// Detach direct and mark NetworkRecovery while relay stays open and 0 unconfirmed inputs.
		_ = coord.TerminalDirectLeg(now+10, sid, nil, true, false, readPC)
		ct := coord.termStreams[sid]
		ct.stream.NetworkRecovery = true
		coord.attachDirectTerminalsForMachine(now+15, daemon.id)
		_ = coord.take()

		cur := now + 15
		var finalEffs []CoordEffect
		for attempt := 0; attempt <= termQueryMaxRetries; attempt++ {
			cur += termQueryRetryMs
			coord.stepClientTerminals(cur)
			finalEffs = coord.take()
		}
		var sawFallback, sawReady bool
		for _, e := range finalEffs {
			if st, ok := e.(CoordTerminalState); ok && st.StreamID == sid && st.State == TermStateLive && st.Reason == "relay_fallback" {
				sawFallback = true
			}
			if _, ok := e.(CoordTerminalInputReady); ok {
				sawReady = true
			}
		}
		if !sawFallback || !sawReady || ct.phase3Used || ct.needsConfirm || ct.queryInFlight {
			t.Fatalf("expected clean relay_fallback after query retries exhausted: fallback=%v ready=%v ct=%+v effs=%+v", sawFallback, sawReady, ct, finalEffs)
		}
	})

	t.Run("unconfirmed_inputs_enters_confirmation", func(t *testing.T) {
		coord, client, daemon, now, _, rid, readPC := driveEstablishedCoordRound(t, "127.0.0.1", "")
		enablePhase3Caps(t, coord, rid, now)
		coord.engine.freshUntil = now + 60_000
		sid := "qt02123456789abcdef0123456789abc"
		_ = coord.TerminalDirectOpen(now, sid, daemon.id, "s-qt2", []byte("relay00000000qt2"))
		_ = signAndOpenControls(t, coord, client, daemon, rid, now+1, coord.TerminalDirectLeg(now+1, sid, []byte("relay00000000qt2"), false, true, 0))
		h1 := sha256.Sum256([]byte("cmd"))
		_ = coord.TerminalDirectInput(now+5, sid, 1, true, uint64(now+60_000), []byte("env-unconfirmed"), h1[:])
		_ = coord.TerminalDirectLeg(now+10, sid, nil, true, false, readPC)
		coord.attachDirectTerminalsForMachine(now+15, daemon.id)
		_ = coord.take()

		cur := now + 15
		var finalEffs []CoordEffect
		for attempt := 0; attempt <= termQueryMaxRetries; attempt++ {
			cur += termQueryRetryMs
			coord.stepClientTerminals(cur)
			finalEffs = coord.take()
		}
		ct := coord.termStreams[sid]
		sawConfirm := false
		for _, e := range finalEffs {
			if st, ok := e.(CoordTerminalState); ok && st.StreamID == sid && st.State == TermStateInstanceChange && st.Reason == "query_timeout" && st.NeedsConfirmation {
				sawConfirm = true
			}
		}
		if !sawConfirm || !ct.needsConfirm || ct.queryInFlight {
			t.Fatalf("expected NeedsConfirmation(query_timeout) with unconfirmed inputs: sawConfirm=%v ct=%+v effs=%+v", sawConfirm, ct, finalEffs)
		}
	})
}

func TestInputStatusPaginationRejectsNonAdvancingAndExcessPages(t *testing.T) {
	t.Run("non_advancing_next_seq_stops_immediately", func(t *testing.T) {
		coord, client, daemon, now, _, rid, readPC := driveEstablishedCoordRound(t, "127.0.0.1", "")
		enablePhase3Caps(t, coord, rid, now)
		coord.engine.freshUntil = now + 60_000
		r := coord.rounds[rid]
		sid := "pg01123456789abcdef0123456789abc"
		_ = coord.TerminalDirectOpen(now, sid, daemon.id, "s-pg1", []byte("relay00000000pg1"))
		_ = signAndOpenControls(t, coord, client, daemon, rid, now+1, coord.TerminalDirectLeg(now+1, sid, []byte("relay00000000pg1"), false, true, 0))
		h1 := sha256.Sum256([]byte("cmd"))
		_ = coord.TerminalDirectInput(now+5, sid, 1, true, uint64(now+60_000), []byte("env-1"), h1[:])
		_ = coord.TerminalDirectLeg(now+10, sid, nil, true, false, readPC)
		coord.attachDirectTerminalsForMachine(now+15, daemon.id)
		_ = coord.take()

		ct := coord.termStreams[sid]
		if ct == nil || !ct.queryInFlight {
			t.Fatalf("expected initial status query in flight, ct=%+v", ct)
		}
		repBody := linkcore.EncodeInputStatusReply(linkcore.InputStatusReplyMsg{
			Stream:        sid,
			QueryID:       ct.queryID,
			Available:     true,
			Complete:      false,
			NextSeq:       1, // same as queryFromSeq=1 -> non-advancing!
			SnapshotToken: bytes.Repeat([]byte{0xaa}, 32),
		})
		_, _ = coord.decodeControl(now+20, r, linkcore.HandleControl{
			Frame: peerwire.Opened{
				Context: peerwire.Context{Class: 2, Seq: 50, Issued: uint64(now + 20), Deadline: uint64(now + 30_000)},
				Type:    linkcore.ControlInputStatusReply,
				Payload: repBody,
				Hash:    bytes.Repeat([]byte{0xd1}, 32),
			},
		})
		effs := coord.take()
		sawRejected := false
		for _, e := range effs {
			if st, ok := e.(CoordTerminalState); ok && st.Reason == "invalid_status_pagination" && st.NeedsConfirmation {
				sawRejected = true
			}
		}
		if !sawRejected || ct.queryInFlight || !ct.needsConfirm {
			t.Fatalf("expected non-advancing pagination rejection: sawRejected=%v ct=%+v effs=%+v", sawRejected, ct, effs)
		}
	})

	t.Run("max_pages_cap_stops_pagination", func(t *testing.T) {
		coord, client, daemon, now, _, rid, readPC := driveEstablishedCoordRound(t, "127.0.0.1", "")
		enablePhase3Caps(t, coord, rid, now)
		coord.engine.freshUntil = now + 60_000
		r := coord.rounds[rid]
		sid := "pg02123456789abcdef0123456789abc"
		_ = coord.TerminalDirectOpen(now, sid, daemon.id, "s-pg2", []byte("relay00000000pg2"))
		_ = signAndOpenControls(t, coord, client, daemon, rid, now+1, coord.TerminalDirectLeg(now+1, sid, []byte("relay00000000pg2"), false, true, 0))
		h1 := sha256.Sum256([]byte("cmd"))
		_ = coord.TerminalDirectInput(now+5, sid, 1, true, uint64(now+60_000), []byte("env-2"), h1[:])
		_ = coord.TerminalDirectLeg(now+10, sid, nil, true, false, readPC)
		coord.attachDirectTerminalsForMachine(now+15, daemon.id)
		_ = coord.take()

		ct := coord.termStreams[sid]
		ct.queryPages = maxInputStatusPages
		repBody := linkcore.EncodeInputStatusReply(linkcore.InputStatusReplyMsg{
			Stream:        sid,
			QueryID:       ct.queryID,
			Available:     true,
			Complete:      false,
			NextSeq:       2, // advancing, but page cap reached
			SnapshotToken: bytes.Repeat([]byte{0xbb}, 32),
		})
		_, _ = coord.decodeControl(now+20, r, linkcore.HandleControl{
			Frame: peerwire.Opened{
				Context: peerwire.Context{Class: 2, Seq: 51, Issued: uint64(now + 20), Deadline: uint64(now + 30_000)},
				Type:    linkcore.ControlInputStatusReply,
				Payload: repBody,
				Hash:    bytes.Repeat([]byte{0xd2}, 32),
			},
		})
		effs := coord.take()
		sawRejected := false
		for _, e := range effs {
			if st, ok := e.(CoordTerminalState); ok && st.Reason == "invalid_status_pagination" && st.NeedsConfirmation {
				sawRejected = true
			}
		}
		if !sawRejected || ct.queryInFlight || !ct.needsConfirm {
			t.Fatalf("expected max-pages pagination rejection: sawRejected=%v ct=%+v effs=%+v", sawRejected, ct, effs)
		}
	})
}
