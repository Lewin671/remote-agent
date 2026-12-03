package app

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/security"
	clientsync "github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func openDaemonEnvelopeWithSeed(
	t *testing.T,
	rawEnv []byte,
	sec, seed []byte,
	expectedSignerEdPub ed25519.PublicKey,
) (devicesec.Header, []byte) {
	t.Helper()
	var env v1.Envelope
	if err := proto.Unmarshal(rawEnv, &env); err != nil {
		t.Fatalf("unmarshal sealed Envelope: %v", err)
	}
	ct, err := security.FromProtoEnvelope(&env)
	if err != nil {
		t.Fatalf("FromProtoEnvelope: %v", err)
	}
	om, err := ct.OriginBytes()
	if err != nil {
		t.Fatalf("OriginBytes: %v", err)
	}
	if !ed25519.Verify(expectedSignerEdPub, om, ct.Origin) {
		t.Fatal("Ed25519 signature verification failed on Core-sealed terminal envelope")
	}
	hdr, key, err := devicesec.DeriveCipherKey(sec, seed, ct)
	if err != nil {
		t.Fatalf("DeriveCipherKey: %v", err)
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("aes.NewCipher: %v", err)
	}
	aead, err := cipher.NewGCM(blk)
	if err != nil {
		t.Fatalf("cipher.NewGCM: %v", err)
	}
	plain, err := aead.Open(nil, ct.Nonce, ct.Cipher, ct.Header)
	if err != nil {
		t.Fatalf("AES-GCM Open failed: %v", err)
	}
	return hdr, plain
}

func openCoreTerminalForTest(
	t *testing.T,
	c *Core,
	phone, trusted appTestActor,
	dom devicesec.Hash,
	st devicesec.State,
	sec, seed []byte,
	sid, tid string,
	nowMs int64,
) (streamID string, legID []byte) {
	t.Helper()
	// Enable relayPipe mode + provide entropy + start sync engine.
	// Start sync and deliver warm token.
	randBytes := make([]byte, 512)
	_, _ = rand.Read(randBytes)
	c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 1,
		MonoMs: 1201,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{
				RandomIds:   []string{"stream-id-00000001", "req-open-term-0001", "att-open-term-0001", "th-req-00000000001"},
				UnitFloats:  []float64{0.2, 0.4, 0.6, 0.8},
				RandomBytes: randBytes,
			},
		}}},
	})
	// Start sync engine (producing e.running == true, matching production) and seed a fresh login token.
	startBatch := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 2,
		MonoMs: 1202,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	for q := append([]*corev1.Effect(nil), startBatch.Effects...); len(q) > 0; {
		eff := q[0]
		q = q[1:]
		switch k := eff.GetSecurity().GetEffect().(type) {
		case *corev1.SecurityEffect_SecurityStorage:
			if k.SecurityStorage.Op == corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP {
				next := c.Dispatch(&corev1.Event{
					NowMs:  nowMs + 3,
					MonoMs: 1203,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
						SecurityStorageResult: &corev1.SecurityStorageResultEvent{
							OpId:                k.SecurityStorage.OpId,
							Found:               true,
							LoginToken:          "term-test-tok",
							LoginTokenExpiresMs: nowMs + 7*24*3600*1000,
						},
					}}},
				})
				q = append(q, next.Effects...)
			}
		}
	}
	// Handle HEALTHZ + FORWARD naturally through RelayRpcEffect.
	openBatch := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 5,
		MonoMs: 1205,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{
			TerminalOpen: &corev1.TerminalOpenAction{
				OpId:       1,
				SessionId:  sid,
				MachineId:  trusted.id,
				TerminalId: tid,
			},
		}}},
	})
	var openSock *corev1.TerminalOpenSocketEffect
	for _, eff := range openBatch.Effects {
		if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
			openSock = os
		}
	}
	if openSock == nil || !openSock.IsInitial || openSock.StreamId == "" {
		t.Fatalf("expected initial TerminalOpenSocketEffect, got %+v", openBatch.Effects)
	}
	var hello v1.TermHello
	if err := proto.Unmarshal(openSock.HelloBytes, &hello); err != nil {
		t.Fatalf("unmarshal TermHello: %v", err)
	}
	if hello.StreamId != openSock.StreamId || hello.MachineId != trusted.id {
		t.Fatalf("unexpected TermHello: %+v", &hello)
	}

	// Simulate WS open -> Core emits KeySign (for OpenTerminal command) -> RelayRpc(FORWARD).
	sockBatch := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 10,
		MonoMs: 1210,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
			TerminalSocket: &corev1.TerminalSocketEvent{
				StreamId: openSock.StreamId,
				LegId:    openSock.LegId,
				Opened:   true,
			},
		}}},
	})

	var fwdRpc *corev1.RelayRpcEffect
	var stateLive *corev1.TerminalStateChangedEffect
	queue := sockBatch.Effects
	for len(queue) > 0 {
		eff := queue[0]
		queue = queue[1:]
		switch _dom := eff.GetDomain().(type) {
		case *corev1.Effect_Security:
			switch k := _dom.Security.GetEffect().(type) {
			case *corev1.SecurityEffect_SecurityStorage:
				next := c.Dispatch(&corev1.Event{
					NowMs:  nowMs + 12,
					MonoMs: 1212,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
						SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: k.SecurityStorage.OpId},
					}}},
				})
				queue = append(queue, next.Effects...)
			case *corev1.SecurityEffect_SecurityKeySign:
				sig := ed25519.Sign(phone.ed, k.SecurityKeySign.Message)
				next := c.Dispatch(&corev1.Event{
					NowMs:  nowMs + 11,
					MonoMs: 1211,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{
						SecurityKeySigned: &corev1.SecurityKeySignedEvent{OpId: k.SecurityKeySign.OpId, Signature: sig},
					}}},
				})
				queue = append(queue, next.Effects...)
			case *corev1.SecurityEffect_SecurityCryptoBatch:
				next := c.Dispatch(&corev1.Event{
					NowMs:  nowMs + 12,
					MonoMs: 1212,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityCryptoBatchDone{
						SecurityCryptoBatchDone: runTestCryptoBatch(t, k.SecurityCryptoBatch),
					}}},
				})
				queue = append(queue, next.Effects...)
			}
		case *corev1.Effect_Transport:
			switch k := _dom.Transport.GetEffect().(type) {
			case *corev1.TransportEffect_RelayRpc:
				if k.RelayRpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE {
					respBytes, _ := proto.Marshal(&v1.GetChallengeResponse{Challenge: []byte("chal-term-1")})
					next := c.Dispatch(&corev1.Event{
						NowMs:  nowMs + 12,
						MonoMs: 1212,
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: k.RelayRpc.OpId, ResponseBytes: respBytes}}}},
					})
					queue = append(queue, next.Effects...)
					continue
				}
				if k.RelayRpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN {
					respBytes, _ := proto.Marshal(&v1.LoginResponse{Token: "tok-term-1", ExpiresMs: nowMs + 86_400_000})
					next := c.Dispatch(&corev1.Event{
						NowMs:  nowMs + 12,
						MonoMs: 1212,
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: k.RelayRpc.OpId, ResponseBytes: respBytes}}}},
					})
					queue = append(queue, next.Effects...)
					continue
				}
				if k.RelayRpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_HEALTHZ {
					next := c.Dispatch(&corev1.Event{
						NowMs:  nowMs + 13,
						MonoMs: 1213,
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
							RelayRpcResult: &corev1.RelayRpcResultEvent{
								OpId:       k.RelayRpc.OpId,
								RelayEpoch: "epoch-1",
							},
						}}},
					})
					queue = append(queue, next.Effects...)
					continue
				}
				if k.RelayRpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD {
					fwdRpc = k.RelayRpc
					var fwdReq v1.ForwardRequest
					if err := proto.Unmarshal(fwdRpc.RequestBytes, &fwdReq); err != nil {
						t.Fatalf("unmarshal ForwardRequest: %v", err)
					}
					// Daemon opens command, computes hashes, and seals executed CommandResult!
					cmdEnvBytes, _ := proto.Marshal(fwdReq.Command)
					cmdHdr, cmdPlain := openDaemonEnvelopeWithSeed(t, cmdEnvBytes, sec, nil, phone.edP)
					var cmd v1.Command
					if err := proto.Unmarshal(cmdPlain, &cmd); err != nil {
						t.Fatalf("unmarshal Command: %v", err)
					}
					if cmd.GetOpenTerminal().GetStreamId() != openSock.StreamId {
						t.Fatalf("OpenTerminal streamId mismatch: got %q want %q", cmd.GetOpenTerminal().GetStreamId(), openSock.StreamId)
					}
					reqKeyHash := devicesec.RequestIdentity(cmdHdr)
					payloadHash, err := devicesec.AuthorizedPayloadHash(cmdHdr, cmdPlain)
					if err != nil {
						t.Fatalf("AuthorizedPayloadHash: %v", err)
					}
					resPlain, _ := proto.Marshal(&v1.CommandResult{
						Outcome:         "executed",
						Reason:          "ok",
						ResultAvailable: true,
						RequestKeyHash:  reqKeyHash[:],
						PayloadHash:     payloadHash[:],
						Kind:            &v1.CommandResult_OpenTerminal{OpenTerminal: &v1.OpenTerminalResponse{}},
					})
					resEnv := sealDaemonWireWithSeed(t, trusted, dom, st, sec, nil, resPlain, devicesec.Result, trusted.id, sid, cmdHdr.Request, 0)
					rawResEnv, _ := proto.Marshal(resEnv)
					var stdResEnv v1.Envelope
					_ = proto.Unmarshal(rawResEnv, &stdResEnv)
					fwdRespBytes, _ := proto.Marshal(&v1.ForwardResponse{
						AttemptId: fwdReq.AttemptId,
						Outcome:   "executed",
						Reason:    "ok",
						Result:    &stdResEnv,
					})
					next := c.Dispatch(&corev1.Event{
						NowMs:  nowMs + 15,
						MonoMs: 1215,
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
							RelayRpcResult: &corev1.RelayRpcResultEvent{
								OpId:          fwdRpc.OpId,
								ResponseBytes: fwdRespBytes,
							},
						}}},
					})
					queue = append(queue, next.Effects...)
				}
			case *corev1.TransportEffect_TerminalStateChanged:
				if k.TerminalStateChanged.OpenSettled {
					stateLive = k.TerminalStateChanged
				}
			}
		}

	}
	if fwdRpc == nil {
		t.Fatal("expected Forward RelayRpcEffect for OpenTerminal")
	}
	if stateLive == nil || !stateLive.OpenOk || stateLive.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_UNSPECIFIED {
		t.Fatalf("expected OpenSettled ok state, got %+v", stateLive)
	}
	return openSock.StreamId, openSock.LegId
}

func TestTerminalPipe_CrossVerifyCryptoPurposesSeqHistoryAndZeroRender(t *testing.T) {
	c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
	seed := bytes.Repeat([]byte{0x9E}, 32)
	seedSessionInCore(t, c, dom, s1, sec, trusted, "s-term", seed, nil, nowMs+50)

	tid := "term-ui-1"
	streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-term", tid, nowMs+100)

	// 1. Outbound TerminalInput (Purpose 8), TerminalResize (Purpose 14), TerminalHistory (Purpose 15)
	//    Verify monotonic seq 1, 2, 3 and cross-decrypt with daemon devicesec!
	inputs := []struct {
		name        string
		act         *corev1.TerminalInputAction
		wantPurpose devicesec.Purpose
		wantSeq     uint64
		check       func(t *testing.T, tf *v1.TerminalFrame)
	}{
		{
			name:        "input",
			act:         &corev1.TerminalInputAction{StreamId: streamID, Kind: &corev1.TerminalInputAction_Input{Input: []byte("ls -la\r")}},
			wantPurpose: devicesec.TerminalInput,
			wantSeq:     1,
			check: func(t *testing.T, tf *v1.TerminalFrame) {
				if !bytes.Equal(tf.GetInput(), []byte("ls -la\r")) {
					t.Fatalf("input mismatch: %q", tf.GetInput())
				}
			},
		},
		{
			name: "resize",
			act: &corev1.TerminalInputAction{
				StreamId: streamID,
				Kind:     &corev1.TerminalInputAction_Resize{Resize: &corev1.TerminalResizeInput{Cols: 132, Rows: 43, Fit: true}},
			},
			wantPurpose: devicesec.TerminalResize,
			wantSeq:     2,
			check: func(t *testing.T, tf *v1.TerminalFrame) {
				r := tf.GetResize()
				if r == nil || r.Cols != 132 || r.Rows != 43 || !r.Fit {
					t.Fatalf("resize mismatch: %+v", r)
				}
			},
		},
		{
			name: "history",
			act: &corev1.TerminalInputAction{
				StreamId: streamID,
				Kind:     &corev1.TerminalInputAction_History{History: &corev1.TerminalHistoryInput{RequestId: "hr-1", Cursor: "c-42"}},
			},
			wantPurpose: devicesec.TerminalHistory,
			wantSeq:     3,
			check: func(t *testing.T, tf *v1.TerminalFrame) {
				h := tf.GetHistoryRequest()
				if h == nil || h.RequestId != "hr-1" || h.Cursor != "c-42" {
					t.Fatalf("history request mismatch: %+v", h)
				}
			},
		},
	}

	for i, tc := range inputs {
		t.Run("outbound/"+tc.name, func(t *testing.T) {
			b := c.Dispatch(&corev1.Event{
				NowMs:  nowMs + 200 + int64(i)*10,
				MonoMs: 2200 + int64(i)*10,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{TerminalInput: tc.act}}},
			})
			var sent *corev1.TerminalDirectSendEffect
			queue := b.Effects
			for len(queue) > 0 {
				eff := queue[0]
				queue = queue[1:]
				if ks := eff.GetSecurity().GetSecurityKeySign(); ks != nil {
					sig := ed25519.Sign(phone.ed, ks.Message)
					next := c.Dispatch(&corev1.Event{
						NowMs:  nowMs + 201 + int64(i)*10,
						MonoMs: 2201 + int64(i)*10,
						Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{OpId: ks.OpId, Signature: sig}}}},
					})
					queue = append(queue, next.Effects...)
				} else if ds := eff.GetTransport().GetTerminalDirectSend(); ds != nil {
					sent = ds
				}
			}
			if sent == nil || !sent.SendRelay || len(sent.SealedEnvelope) == 0 {
				t.Fatalf("expected TerminalDirectSendEffect, got %+v", sent)
			}
			hdr, plain := openDaemonEnvelopeWithSeed(t, sent.SealedEnvelope, sec, seed, phone.edP)
			if hdr.Purpose != tc.wantPurpose || hdr.Seq != tc.wantSeq || hdr.Session != "s-term" || hdr.Request != streamID || hdr.Machine != trusted.id {
				t.Fatalf("header mismatch: purpose=%v(want %v) seq=%d(want %d) sid=%q req=%q", hdr.Purpose, tc.wantPurpose, hdr.Seq, tc.wantSeq, hdr.Session, hdr.Request)
			}
			var tf v1.TerminalFrame
			if err := proto.Unmarshal(plain, &tf); err != nil {
				t.Fatalf("unmarshal TerminalFrame: %v", err)
			}
			tc.check(t, &tf)
		})
	}

	// 2. Inbound TerminalOutput (Purpose 7): Snapshot + Output -> verify ZERO RenderEffect on hot path!
	snapBytes, _ := proto.Marshal(&v1.TerminalFrame{
		Kind: &v1.TerminalFrame_Snapshot{Snapshot: &v1.TerminalSnapshot{Cols: 120, Rows: 40, Data: []byte("hello ")}},
	})
	snapEnv := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, snapBytes, devicesec.TerminalOutput, trusted.id, "s-term", streamID, 1)
	snapRaw, _ := proto.Marshal(snapEnv)
	bSnap := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 300,
		MonoMs: 2300,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{
			TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: streamID, RawEnvelope: snapRaw},
		}}},
	})
	var deliveredSnap *corev1.TerminalDeliverOutputEffect
	for _, eff := range bSnap.Effects {
		if eff.GetLifecycle().GetRender() != nil {
			t.Fatalf("HOT PATH VIOLATION: TerminalInboundBytes emitted RenderEffect %+v", eff.GetLifecycle().GetRender())
		}
		if d := eff.GetTransport().GetTerminalDeliverOutput(); d != nil {
			deliveredSnap = d
		}
	}
	if deliveredSnap == nil || len(deliveredSnap.Frames) != 1 || deliveredSnap.Frames[0].GetSnapshot().GetCols() != 120 || !bytes.Equal(deliveredSnap.Frames[0].GetSnapshot().GetData(), []byte("hello ")) {
		t.Fatalf("unexpected snapshot delivery: %+v", deliveredSnap)
	}

	outBytes, _ := proto.Marshal(&v1.TerminalFrame{
		Kind: &v1.TerminalFrame_Output{Output: []byte("world!")},
	})
	outEnv := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, outBytes, devicesec.TerminalOutput, trusted.id, "s-term", streamID, 2)
	outRaw, _ := proto.Marshal(outEnv)
	bOut := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 301,
		MonoMs: 2301,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{
			TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: streamID, RawEnvelope: outRaw},
		}}},
	})
	var deliveredOut *corev1.TerminalDeliverOutputEffect
	for _, eff := range bOut.Effects {
		if eff.GetLifecycle().GetRender() != nil {
			t.Fatalf("HOT PATH VIOLATION: output frame emitted RenderEffect %+v", eff.GetLifecycle().GetRender())
		}
		if d := eff.GetTransport().GetTerminalDeliverOutput(); d != nil {
			deliveredOut = d
		}
	}
	if deliveredOut == nil || len(deliveredOut.Frames) != 1 || !bytes.Equal(deliveredOut.Frames[0].GetOutput(), []byte("world!")) {
		t.Fatalf("unexpected output delivery: %+v", deliveredOut)
	}

	// 3. Inbound HistoryPage feeds DIRECTLY into Core's termhistory.Machine -> TerminalHistoryUpdatedEffect!
	openHist := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 310,
		MonoMs: 2310,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalHistory{
			TerminalHistory: &corev1.TerminalHistoryEvent{
				TerminalId: tid,
				Kind:       corev1.TerminalHistoryEventKind_TERMINAL_HISTORY_EVENT_KIND_OPEN,
			},
		}}},
	})
	histReq := findTermHistorySendReq(openHist)
	if histReq == nil || histReq.RequestId == "" {
		t.Fatalf("expected TerminalHistorySendRequestEffect")
	}
	hpBytes, _ := proto.Marshal(&v1.TerminalFrame{
		Kind: &v1.TerminalFrame_HistoryPage{
			HistoryPage: &v1.TerminalHistoryPage{
				RequestId:  histReq.RequestId,
				Lines:      []string{"line 1", "line 2"},
				NextCursor: "next-1",
			},
		},
	})
	hpEnv := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, hpBytes, devicesec.TerminalOutput, trusted.id, "s-term", streamID, 3)
	hpRaw, _ := proto.Marshal(hpEnv)
	bHP := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 315,
		MonoMs: 2315,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{
			TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: streamID, RawEnvelope: hpRaw},
		}}},
	})
	upd := findTermHistoryUpdated(bHP)
	if upd == nil || upd.Phase != corev1.TerminalHistoryPhase_TERMINAL_HISTORY_PHASE_OPEN || upd.AddedPage == nil || len(upd.AddedPage.Lines) != 2 {
		t.Fatalf("expected HistoryPage to feed directly into Core termhistory.Machine, got %+v", upd)
	}
	for _, eff := range bHP.Effects {
		if d := eff.GetTransport().GetTerminalDeliverOutput(); d != nil && len(d.Frames) > 0 {
			t.Fatal("HistoryPage must not be redundantly emitted as output frames on TerminalDeliverOutputEffect")
		}
	}
}

func TestTerminalPipe_NegativeCryptoReplayAndLifecycleStates(t *testing.T) {
	c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
	seed := bytes.Repeat([]byte{0x77}, 32)
	wrongSeed := bytes.Repeat([]byte{0x88}, 32)
	seedSessionInCore(t, c, dom, s1, sec, trusted, "s-neg-t", seed, nil, nowMs+50)

	// Case 1: Tampered direct frame is silently dropped without closing stream; tampered relay frame closes stream!
	streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-neg-t", "", nowMs+100)
	outBytes, _ := proto.Marshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Output{Output: []byte("ok")}})
	tamperedEnv := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, outBytes, devicesec.TerminalOutput, trusted.id, "s-neg-t", streamID, 1)
	tamperedEnv.Ciphertext[0] ^= 0xff
	tamperedRaw, _ := proto.Marshal(tamperedEnv)

	bDirectBad := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 120, MonoMs: 1300,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{
			TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: streamID, RawEnvelope: tamperedRaw, FromDirect: true, PcId: 1},
		}}},
	})
	for _, eff := range bDirectBad.Effects {
		if d := eff.GetTransport().GetTerminalDeliverOutput(); d != nil && len(d.Frames) > 0 {
			t.Fatalf("tampered direct frame must not deliver output frames, got %+v", d)
		}
		if eff.GetTransport().GetTerminalStateChanged() != nil {
			t.Fatalf("tampered direct frame must not close stream, got %+v", eff)
		}
	}

	// Wrong Purpose (Event instead of TerminalOutput) on relay -> closes stream!
	wrongPurposeEnv := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, outBytes, devicesec.Event, trusted.id, "s-neg-t", "", 1)
	wrongPurposeRaw, _ := proto.Marshal(wrongPurposeEnv)
	bWrongP := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 125, MonoMs: 1305,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{
			TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: streamID, RawEnvelope: wrongPurposeRaw},
		}}},
	})
	var closedState *corev1.TerminalStateChangedEffect
	for _, eff := range bWrongP.Effects {
		if st := eff.GetTransport().GetTerminalStateChanged(); st != nil {
			closedState = st
		}
	}
	if closedState == nil || closedState.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED {
		t.Fatalf("expected CLOSED on wrong Purpose, got %+v", closedState)
	}

	// Case 2: Wrong sessionSeed -> rejected & closed!
	stream2, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-neg-t", "", nowMs+200)
	wrongSeedEnv := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, wrongSeed, outBytes, devicesec.TerminalOutput, trusted.id, "s-neg-t", stream2, 1)
	wrongSeedRaw, _ := proto.Marshal(wrongSeedEnv)
	bWrongSeed := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 220, MonoMs: 1400,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{
			TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: stream2, RawEnvelope: wrongSeedRaw},
		}}},
	})
	closedState = nil
	for _, eff := range bWrongSeed.Effects {
		if st := eff.GetTransport().GetTerminalStateChanged(); st != nil {
			closedState = st
		}
	}
	if closedState == nil || closedState.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED {
		t.Fatalf("expected CLOSED on wrong sessionSeed, got %+v", closedState)
	}

	// Case 3: Conflicting payload at replayed seq -> CLOSED with reason "conflict" + localized KeyErrorsTerminalFramesAreOutOfOrder!
	stream3, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-neg-t", "", nowMs+300)
	env1 := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, outBytes, devicesec.TerminalOutput, trusted.id, "s-neg-t", stream3, 1)
	raw1, _ := proto.Marshal(env1)
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 320, MonoMs: 1500,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{
			TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: stream3, RawEnvelope: raw1},
		}}},
	})
	conflictBytes, _ := proto.Marshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Output{Output: []byte("DIFFERENT")}})
	envConflict := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, conflictBytes, devicesec.TerminalOutput, trusted.id, "s-neg-t", stream3, 1)
	rawConflict, _ := proto.Marshal(envConflict)
	bConflict := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 325, MonoMs: 1505,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{
			TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: stream3, RawEnvelope: rawConflict},
		}}},
	})
	closedState = nil
	for _, eff := range bConflict.Effects {
		if st := eff.GetTransport().GetTerminalStateChanged(); st != nil {
			closedState = st
		}
	}
	if closedState == nil || closedState.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED ||
		closedState.ReasonCode != "conflict" || closedState.GetReasonText().GetKey() != text.KeyErrorsTerminalFramesAreOutOfOrder {
		t.Fatalf("expected conflict CLOSED with KeyErrorsTerminalFramesAreOutOfOrder, got %+v", closedState)
	}
}

func TestTerminalPipe_WebCryptoBatchOver16KiB(t *testing.T) {
	c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, false)
	seed := bytes.Repeat([]byte{0x4F}, 32)
	seedSessionInCore(t, c, dom, s1, sec, trusted, "s-big-t", seed, nil, nowMs+50)
	streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-big-t", "", nowMs+100)

	// Outbound >16 KiB input offloads AES-GCM seal via SecurityCryptoBatchEffect!
	bigIn := bytes.Repeat([]byte("A"), 20*1024)
	bIn := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 150, MonoMs: 1500,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
			TerminalInput: &corev1.TerminalInputAction{
				StreamId: streamID,
				Kind:     &corev1.TerminalInputAction_Input{Input: bigIn},
			},
		}}},
	})
	batches := 0
	var sent *corev1.TerminalDirectSendEffect
	queue := bIn.Effects
	for len(queue) > 0 {
		eff := queue[0]
		queue = queue[1:]
		switch _dom := eff.GetDomain().(type) {
		case *corev1.Effect_Security:
			switch k := _dom.Security.GetEffect().(type) {
			case *corev1.SecurityEffect_SecurityCryptoBatch:
				batches++
				next := c.Dispatch(&corev1.Event{
					NowMs: nowMs + 151, MonoMs: 1501,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityCryptoBatchDone{SecurityCryptoBatchDone: runTestCryptoBatch(t, k.SecurityCryptoBatch)}}},
				})
				queue = append(queue, next.Effects...)
			case *corev1.SecurityEffect_SecurityStorage:
				next := c.Dispatch(&corev1.Event{
					NowMs:  nowMs + 12,
					MonoMs: 1212,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
						SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: k.SecurityStorage.OpId},
					}}},
				})
				queue = append(queue, next.Effects...)
			case *corev1.SecurityEffect_SecurityKeySign:
				sig := ed25519.Sign(phone.ed, k.SecurityKeySign.Message)
				next := c.Dispatch(&corev1.Event{
					NowMs: nowMs + 152, MonoMs: 1502,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{OpId: k.SecurityKeySign.OpId, Signature: sig}}}},
				})
				queue = append(queue, next.Effects...)
			}
		case *corev1.Effect_Transport:
			switch k := _dom.Transport.GetEffect().(type) {
			case *corev1.TransportEffect_TerminalDirectSend:
				sent = k.TerminalDirectSend
			}
		}

	}
	if batches != 1 || sent == nil {
		t.Fatalf("expected 1 CryptoBatch + TerminalDirectSendEffect for >16 KiB input, got batches=%d sent=%v", batches, sent != nil)
	}
	hdr, plain := openDaemonEnvelopeWithSeed(t, sent.SealedEnvelope, sec, seed, phone.edP)
	var tf v1.TerminalFrame
	_ = proto.Unmarshal(plain, &tf)
	if hdr.Purpose != devicesec.TerminalInput || !bytes.Equal(tf.GetInput(), bigIn) {
		t.Fatalf("decrypted >16 KiB input mismatch")
	}

	// Inbound >16 KiB output offloads AES-GCM open via SecurityCryptoBatchEffect!
	bigOut := bytes.Repeat([]byte("B"), 24*1024)
	outBytes, _ := proto.Marshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Output{Output: bigOut}})
	outEnv := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, outBytes, devicesec.TerminalOutput, trusted.id, "s-big-t", streamID, 1)
	outRaw, _ := proto.Marshal(outEnv)
	bOut := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 200, MonoMs: 1600,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{
			TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: streamID, RawEnvelope: outRaw},
		}}},
	})
	inBatches := 0
	var delivered *corev1.TerminalDeliverOutputEffect
	queue = bOut.Effects
	for len(queue) > 0 {
		eff := queue[0]
		queue = queue[1:]
		if eff.GetLifecycle().GetRender() != nil {
			t.Fatal("HOT PATH VIOLATION: >16 KiB terminal output emitted RenderEffect")
		}
		if cb := eff.GetSecurity().GetSecurityCryptoBatch(); cb != nil {
			inBatches++
			next := c.Dispatch(&corev1.Event{
				NowMs: nowMs + 201, MonoMs: 1601,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityCryptoBatchDone{SecurityCryptoBatchDone: runTestCryptoBatch(t, cb)}}},
			})
			queue = append(queue, next.Effects...)
		} else if d := eff.GetTransport().GetTerminalDeliverOutput(); d != nil {
			delivered = d
		}
	}
	if inBatches != 1 || delivered == nil || len(delivered.Frames) != 1 || !bytes.Equal(delivered.Frames[0].GetOutput(), bigOut) {
		t.Fatalf("expected 1 CryptoBatch + exact 24 KiB output, got batches=%d delivered=%v", inBatches, delivered != nil)
	}
}

func BenchmarkTerminalHotPath5MB(b *testing.B) {
	t := &testing.T{}
	c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
	seed := bytes.Repeat([]byte{0x5A}, 32)
	seedSessionInCore(t, c, dom, s1, sec, trusted, "s-bench", seed, nil, nowMs+50)
	chunk := bytes.Repeat([]byte("X"), 4096)      // 4 KiB per frame
	const framesPer5MB = (5 * 1024 * 1024) / 4096 // 1280 frames = 5 MiB

	streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-bench", "", nowMs+100)
	frameBytes, _ := proto.Marshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Output{Output: chunk}})
	rawFrames := make([][]byte, framesPer5MB)
	for i := 0; i < framesPer5MB; i++ {
		env := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, frameBytes, devicesec.TerminalOutput, trusted.id, "s-bench", streamID, uint64(i+1))
		rawFrames[i], _ = proto.Marshal(env)
	}
	b.SetBytes(5 * 1024 * 1024)
	b.ResetTimer()
	for iter := 0; iter < b.N; iter++ {
		if iter > 0 {
			// Reset stream for next 5 MB pass cleanly without counting setup time.
			b.StopTimer()
			c.Dispatch(&corev1.Event{
				NowMs: nowMs + 500, MonoMs: 2500,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalClose{TerminalClose: &corev1.TerminalCloseAction{StreamId: streamID}}}},
			})
			streamID, _ = openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-bench", "", nowMs+600)
			for i := 0; i < framesPer5MB; i++ {
				env := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, frameBytes, devicesec.TerminalOutput, trusted.id, "s-bench", streamID, uint64(i+1))
				rawFrames[i], _ = proto.Marshal(env)
			}
			b.StartTimer()
		}
		for i := 0; i < framesPer5MB; i++ {
			res := c.Dispatch(&corev1.Event{
				NowMs:  nowMs + 700,
				MonoMs: 2700,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{
					TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{
						StreamId:    streamID,
						RawEnvelope: rawFrames[i],
					},
				}}},
			})
			gotDeliver := false
			for _, eff := range res.Effects {
				if eff.GetLifecycle().GetRender() != nil {
					b.Fatalf("frame %d emitted unexpected RenderEffect", i)
				}
				if eff.GetTransport().GetTerminalDeliverOutput() != nil {
					gotDeliver = true
				}
			}
			if !gotDeliver {
				b.Fatalf("frame %d missing TerminalDeliverOutputEffect", i)
			}
		}
	}
}

func TestTerminalPipe_BackpressureCapsInboundAndOutbound(t *testing.T) {
	// 1. Inbound 512-frame cap closes with "backlog" + localized KeyErrorsTerminalOutputBacklogReconnectForTheLatestDisplay.
	t.Run("inbound_512_frames", func(t *testing.T) {
		c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, false)
		seed := bytes.Repeat([]byte{0x61}, 32)
		seedSessionInCore(t, c, dom, s1, sec, trusted, "s-bp1", seed, nil, nowMs+50)
		streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-bp1", "", nowMs+100)

		// Frame 1: incompressible >16 KiB payload holds openInFlight in async SecurityCryptoBatchEffect.
		big := make([]byte, 20*1024)
		_, _ = rand.Read(big)
		bigBytes, _ := proto.Marshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Output{Output: big}})
		bigEnv := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, bigBytes, devicesec.TerminalOutput, trusted.id, "s-bp1", streamID, 1)
		bigRaw, _ := proto.Marshal(bigEnv)
		b1 := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 200, MonoMs: 2000,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: streamID, RawEnvelope: bigRaw}}}},
		})
		var sawBatch bool
		for _, eff := range b1.Effects {
			if eff.GetSecurity().GetSecurityCryptoBatch() != nil {
				sawBatch = true
			}
		}
		if !sawBatch {
			t.Fatal("expected async SecurityCryptoBatchEffect for >16 KiB frame")
		}

		// Frames 2..512 fill the 512-frame budget without closing.
		smallBytes, _ := proto.Marshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Output{Output: []byte("x")}})
		smallEnv := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, smallBytes, devicesec.TerminalOutput, trusted.id, "s-bp1", streamID, 2)
		smallRaw, _ := proto.Marshal(smallEnv)
		for i := 0; i < 511; i++ {
			b := c.Dispatch(&corev1.Event{
				NowMs: nowMs + 201, MonoMs: 2001,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: streamID, RawEnvelope: smallRaw}}}},
			})
			for _, eff := range b.Effects {
				if eff.GetTransport().GetTerminalStateChanged() != nil {
					t.Fatalf("unexpected close at frame %d: %+v", i+2, eff)
				}
			}
		}

		// Frame 513 exceeds 512-frame cap -> closes with "backlog".
		bOver := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 202, MonoMs: 2002,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: streamID, RawEnvelope: smallRaw}}}},
		})
		var st *corev1.TerminalStateChangedEffect
		for _, eff := range bOver.Effects {
			if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
				st = s
			}
		}
		if st == nil || st.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED ||
			st.ReasonCode != "backlog" || st.GetReasonText().GetKey() != text.KeyErrorsTerminalOutputBacklogReconnectForTheLatestDisplay {
			t.Fatalf("expected backlog close on 513th frame, got %+v", st)
		}
	})

	// 2. Inbound 2 MiB byte cap (<512 frames) closes with "backlog".
	t.Run("inbound_2MiB_bytes", func(t *testing.T) {
		c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, false)
		seed := bytes.Repeat([]byte{0x62}, 32)
		seedSessionInCore(t, c, dom, s1, sec, trusted, "s-bp2", seed, nil, nowMs+50)
		streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-bp2", "", nowMs+100)

		chunk := make([]byte, 32*1024)
		_, _ = rand.Read(chunk)
		chunkBytes, _ := proto.Marshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Output{Output: chunk}})
		chunkEnv := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, chunkBytes, devicesec.TerminalOutput, trusted.id, "s-bp2", streamID, 1)
		chunkRaw, _ := proto.Marshal(chunkEnv)
		var closed *corev1.TerminalStateChangedEffect
		for i := 0; i < 80 && closed == nil; i++ {
			b := c.Dispatch(&corev1.Event{
				NowMs: nowMs + 200, MonoMs: 2000,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: streamID, RawEnvelope: chunkRaw}}}},
			})
			for _, eff := range b.Effects {
				if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
					closed = s
				}
			}
		}
		if closed == nil || closed.ReasonCode != "backlog" || closed.GetReasonText().GetKey() != text.KeyErrorsTerminalOutputBacklogReconnectForTheLatestDisplay {
			t.Fatalf("expected 2 MiB byte cap backlog close, got %+v", closed)
		}
	})

	// 3. Outbound 64-frame cap closes with "input_backlog" + KeyErrorsTerminalInputBacklogReconnect.
	t.Run("outbound_64_frames", func(t *testing.T) {
		c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, false)
		seed := bytes.Repeat([]byte{0x63}, 32)
		seedSessionInCore(t, c, dom, s1, sec, trusted, "s-bp3", seed, nil, nowMs+50)
		streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-bp3", "", nowMs+100)

		// 1st input >16 KiB stalls sendInFlight in SecurityCryptoBatchEffect.
		bigIn := make([]byte, 20*1024)
		_, _ = rand.Read(bigIn)
		c.Dispatch(&corev1.Event{
			NowMs: nowMs + 200, MonoMs: 2000,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{TerminalInput: &corev1.TerminalInputAction{
				StreamId: streamID, Kind: &corev1.TerminalInputAction_Input{Input: bigIn},
			}}}},
		})
		// Next 63 inputs fill the 64-frame cap without closing.
		for i := 0; i < 63; i++ {
			b := c.Dispatch(&corev1.Event{
				NowMs: nowMs + 201, MonoMs: 2001,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID, Kind: &corev1.TerminalInputAction_Input{Input: []byte("a")},
				}}}},
			})
			for _, eff := range b.Effects {
				if eff.GetTransport().GetTerminalStateChanged() != nil {
					t.Fatalf("unexpected close at outbound input %d: %+v", i+2, eff)
				}
			}
		}
		// 65th input trips the 64-frame cap -> "input_backlog".
		bOver := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 202, MonoMs: 2002,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{TerminalInput: &corev1.TerminalInputAction{
				StreamId: streamID, Kind: &corev1.TerminalInputAction_Input{Input: []byte("a")},
			}}}},
		})
		var st *corev1.TerminalStateChangedEffect
		for _, eff := range bOver.Effects {
			if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
				st = s
			}
		}
		if st == nil || st.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED ||
			st.ReasonCode != "input_backlog" || st.GetReasonText().GetKey() != text.KeyErrorsTerminalInputBacklogReconnect {
			t.Fatalf("expected input_backlog close on 65th outbound frame, got %+v", st)
		}
	})
}

func TestTerminalPipe_PolicyViolation1008ChecksPerLegToken(t *testing.T) {
	c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
	seed := bytes.Repeat([]byte{0x64}, 32)
	seedSessionInCore(t, c, dom, s1, sec, trusted, "s-1008", seed, nil, nowMs+50)
	streamID, leg1 := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-1008", "", nowMs+100)

	// Rotate cached token via real 401 refresh flow on RefreshDevices -> "term-test-tok-newer".
	bRef := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 150, MonoMs: 1500,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RefreshDevices{RefreshDevices: &corev1.RefreshDevicesAction{}}}},
	})
	var listOp uint64
	for _, eff := range bRef.Effects {
		if r := eff.GetTransport().GetRelayRpc(); r != nil && r.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES {
			listOp = r.OpId
		}
	}
	if listOp == 0 {
		t.Fatal("expected LIST_DEVICES RelayRpc")
	}
	b401 := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 160, MonoMs: 1510,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: testrelay.ConnectErrorResult(listOp, security.ConnectCodeUnauthenticated, "expired"),
		}}},
	})
	for q := append([]*corev1.Effect(nil), b401.Effects...); len(q) > 0; {
		eff := q[0]
		q = q[1:]
		if r := eff.GetTransport().GetRelayRpc(); r != nil {
			switch r.Method {
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE:
				rb, _ := proto.Marshal(&v1.GetChallengeResponse{Challenge: bytes.Repeat([]byte{5}, 32)})
				next := c.Dispatch(&corev1.Event{
					NowMs: nowMs + 161, MonoMs: 1511,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: r.OpId, ResponseBytes: rb}}}},
				})
				q = append(q, next.Effects...)
			case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN:
				rb, _ := proto.Marshal(&v1.LoginResponse{Token: "term-test-tok-newer", ExpiresMs: nowMs + 7*24*3600*1000})
				next := c.Dispatch(&corev1.Event{
					NowMs: nowMs + 163, MonoMs: 1513,
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: r.OpId, ResponseBytes: rb}}}},
				})
				q = append(q, next.Effects...)
			}
		} else if ks := eff.GetSecurity().GetSecurityKeySign(); ks != nil {
			next := c.Dispatch(&corev1.Event{
				NowMs: nowMs + 162, MonoMs: 1512,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{
					OpId: ks.OpId, Signature: ed25519.Sign(phone.ed, ks.Message),
				}}}},
			})
			q = append(q, next.Effects...)
		}
	}

	// Old leg1 (opened with "term-test-tok") reports 1008: MUST NOT clear "term-test-tok-newer"!
	bOld := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 200, MonoMs: 2000,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{TerminalSocket: &corev1.TerminalSocketEvent{
			StreamId: streamID, LegId: leg1, Closed: true, PolicyViolation: true,
		}}}},
	})
	for _, eff := range bOld.Effects {
		if tu := eff.GetSecurity().GetSecurityTokenUpdated(); tu != nil && tu.Cleared {
			t.Fatal("1008 on stale-token leg must NOT clear newer cached token")
		}
	}

	// Now open a fresh stream (which uses current "term-test-tok-newer") and deliver 1008 -> MUST clear!
	stream2, leg2 := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-1008", "", nowMs+300)
	bCur := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 350, MonoMs: 2350,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{TerminalSocket: &corev1.TerminalSocketEvent{
			StreamId: stream2, LegId: leg2, Closed: true, PolicyViolation: true,
		}}}},
	})
	var cleared bool
	for _, eff := range bCur.Effects {
		if tu := eff.GetSecurity().GetSecurityTokenUpdated(); tu != nil && tu.Cleared {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("1008 on current-token leg MUST clear cached token")
	}
}

func TestTerminalPipe_InputSealErrNeedEntropyRetriesAfterEntropyProvided(t *testing.T) {
	c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
	seed := bytes.Repeat([]byte{0x65}, 32)
	seedSessionInCore(t, c, dom, s1, sec, trusted, "s-ent", seed, nil, nowMs+50)
	streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-ent", "", nowMs+100)

	// Send inputs without refilling RandomBytes until Core's entropy pool drains and hits ErrNeedEntropy.
	var stalledSeq uint64
	var askedEntropy bool
	for seq := uint64(1); seq <= 64; seq++ {
		b := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 200 + int64(seq), MonoMs: 2000 + int64(seq),
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{TerminalInput: &corev1.TerminalInputAction{
				StreamId: streamID, Kind: &corev1.TerminalInputAction_Input{Input: []byte("entropy-step")},
			}}}},
		})
		var sent bool
		for q := append([]*corev1.Effect(nil), b.Effects...); len(q) > 0; {
			eff := q[0]
			q = q[1:]
			if eff.GetTransport().GetTerminalStateChanged() != nil {
				t.Fatalf("ErrNeedEntropy must NOT close terminal at seq %d, got %+v", seq, eff)
			}
			if eff.GetLifecycle().GetRequestEntropy() != nil {
				askedEntropy = true
			}
			if ks := eff.GetSecurity().GetSecurityKeySign(); ks != nil {
				next := c.Dispatch(&corev1.Event{
					NowMs: nowMs + 200 + int64(seq), MonoMs: 2000 + int64(seq),
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{
						OpId: ks.OpId, Signature: ed25519.Sign(phone.ed, ks.Message),
					}}}},
				})
				q = append(q, next.Effects...)
			} else if eff.GetTransport().GetTerminalDirectSend() != nil {
				sent = true
			}
		}
		if !sent {
			stalledSeq = seq
			break
		}
	}
	if stalledSeq == 0 || !askedEntropy {
		t.Fatalf("expected input seal to stall on ErrNeedEntropy with RequestEntropyEffect, stalledSeq=%d asked=%v", stalledSeq, askedEntropy)
	}

	// Refill OS entropy -> Core retries the stalled input with its exact unwound seq (NOT stalledSeq+1)!
	rb := make([]byte, 256)
	_, _ = rand.Read(rb)
	b2 := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 300, MonoMs: 2300,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{EntropyProvided: &corev1.EntropyProvided{RandomBytes: rb}}}},
	})
	var sent *corev1.TerminalDirectSendEffect
	for q := append([]*corev1.Effect(nil), b2.Effects...); len(q) > 0; {
		eff := q[0]
		q = q[1:]
		if ks := eff.GetSecurity().GetSecurityKeySign(); ks != nil {
			next := c.Dispatch(&corev1.Event{
				NowMs: nowMs + 301, MonoMs: 2301,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{
					OpId: ks.OpId, Signature: ed25519.Sign(phone.ed, ks.Message),
				}}}},
			})
			q = append(q, next.Effects...)
		} else if s := eff.GetTransport().GetTerminalDirectSend(); s != nil {
			sent = s
		}
	}
	if sent == nil {
		t.Fatal("expected TerminalDirectSendEffect after EntropyProvided")
	}
	hdr, plain := openDaemonEnvelopeWithSeed(t, sent.SealedEnvelope, sec, seed, phone.edP)
	if hdr.Seq != stalledSeq {
		t.Fatalf("expected unwound seq=%d after ErrNeedEntropy retry, got %d", stalledSeq, hdr.Seq)
	}
	var tf v1.TerminalFrame
	_ = proto.Unmarshal(plain, &tf)
	if string(tf.GetInput()) != "entropy-step" {
		t.Fatalf("retried plaintext = %q, want entropy-step", string(tf.GetInput()))
	}
}

func TestTerminalPipe_NegativeRelayTamperReplaySeqJumpMismatchAndMissingSeed(t *testing.T) {
	c, phone, trusted, other, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
	seed := bytes.Repeat([]byte{0x66}, 32)
	seedSessionInCore(t, c, dom, s1, sec, trusted, "s-neg2", seed, nil, nowMs+50)
	outBytes, _ := proto.Marshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Output{Output: []byte("ok")}})

	assertRelayCloses := func(t *testing.T, label string, makeRaw func(t *testing.T, streamID string) []byte) {
		t.Helper()
		t.Run(label, func(t *testing.T) {
			streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-neg2", "", nowMs+100)
			b := c.Dispatch(&corev1.Event{
				NowMs: nowMs + 150, MonoMs: 1500,
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{
					StreamId: streamID, RawEnvelope: makeRaw(t, streamID),
				}}}},
			})
			var closed bool
			for _, eff := range b.Effects {
				if st := eff.GetTransport().GetTerminalStateChanged(); st != nil && st.State == corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED {
					closed = true
				}
			}
			if !closed {
				t.Fatalf("%s: expected relay frame to close terminal", label)
			}
		})
	}

	assertRelayCloses(t, "tampered_relay_frame", func(t *testing.T, sid string) []byte {
		env := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, outBytes, devicesec.TerminalOutput, trusted.id, "s-neg2", sid, 1)
		env.Ciphertext[0] ^= 0xaa
		raw, _ := proto.Marshal(env)
		return raw
	})
	assertRelayCloses(t, "mismatched_request_id", func(t *testing.T, _ string) []byte {
		env := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, outBytes, devicesec.TerminalOutput, trusted.id, "s-neg2", "wrong-stream-id-0001", 1)
		raw, _ := proto.Marshal(env)
		return raw
	})
	assertRelayCloses(t, "mismatched_session_id", func(t *testing.T, sid string) []byte {
		env := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, outBytes, devicesec.TerminalOutput, trusted.id, "other-session", sid, 1)
		raw, _ := proto.Marshal(env)
		return raw
	})
	assertRelayCloses(t, "mismatched_machine_id", func(t *testing.T, sid string) []byte {
		env := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, outBytes, devicesec.TerminalOutput, other.id, "s-neg2", sid, 1)
		raw, _ := proto.Marshal(env)
		return raw
	})
	assertRelayCloses(t, "non_member_signer", func(t *testing.T, sid string) []byte {
		env := sealDaemonWireWithSeed(t, other, dom, s1, sec, seed, outBytes, devicesec.TerminalOutput, trusted.id, "s-neg2", sid, 1)
		raw, _ := proto.Marshal(env)
		return raw
	})

	// Exact identical replay (same seq + same plaintext) is dropped cleanly without closing or duplicate delivery;
	// subsequent seq jump (seq=1 -> seq=3) closes with conflict.
	t.Run("identical_replay_and_seq_jump", func(t *testing.T) {
		streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-neg2", "", nowMs+200)
		env1 := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, outBytes, devicesec.TerminalOutput, trusted.id, "s-neg2", streamID, 1)
		raw1, _ := proto.Marshal(env1)
		bFirst := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 210, MonoMs: 2100,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: streamID, RawEnvelope: raw1}}}},
		})
		var firstFrames int
		for _, eff := range bFirst.Effects {
			if d := eff.GetTransport().GetTerminalDeliverOutput(); d != nil {
				firstFrames += len(d.Frames)
			}
		}
		if firstFrames != 1 {
			t.Fatalf("expected 1 delivered frame on seq=1, got %d", firstFrames)
		}

		bReplay := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 211, MonoMs: 2101,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: streamID, RawEnvelope: raw1}}}},
		})
		var acked uint32
		for _, eff := range bReplay.Effects {
			if eff.GetTransport().GetTerminalStateChanged() != nil {
				t.Fatalf("identical replay must NOT close terminal, got %+v", eff)
			}
			if d := eff.GetTransport().GetTerminalDeliverOutput(); d != nil {
				if len(d.Frames) != 0 {
					t.Fatalf("identical replay must NOT re-deliver frames, got %d", len(d.Frames))
				}
				acked += d.ConsumedFrames
			}
		}
		if acked != 1 {
			t.Fatalf("identical replay must ack ConsumedFrames=1 for backpressure release, got %d", acked)
		}

		// Seq jump (seq=3 skipping seq=2) must NOT deliver out-of-order and triggers replay/gap handling or closes on overflow.
		envJump := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, outBytes, devicesec.TerminalOutput, trusted.id, "s-neg2", streamID, 3)
		rawJump, _ := proto.Marshal(envJump)
		bJump := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 212, MonoMs: 2102,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{StreamId: streamID, RawEnvelope: rawJump}}}},
		})
		for _, eff := range bJump.Effects {
			if d := eff.GetTransport().GetTerminalDeliverOutput(); d != nil && len(d.Frames) > 0 {
				t.Fatal("seq jump (seq=3 before seq=2) must NOT deliver frame 3 out of order")
			}
		}
	})

	// Missing sessionSeed: TerminalOpen refuses to open (not_found), and if seeds are cleared mid-stream,
	// outbound TerminalInput fails and closes the terminal without emitting TerminalDirectSendEffect.
	t.Run("outbound_missing_seed", func(t *testing.T) {
		c2, phone2, trusted2, _, _, dom2, s12, sec2, _, _, now2 := setupOpaqueCacheTestCore(t, true)
		// 1. Session with valid Meta but NO SessionKey cannot open a terminal.
		metaBytes, _ := proto.Marshal(&v1.Session{Id: "s-noseed"})
		metaEnv := sealDaemonWireWithSeed(t, trusted2, dom2, s12, sec2, nil, metaBytes, devicesec.SessionMeta, trusted2.id, "s-noseed", "", 1)
		c2.Dispatch(&corev1.Event{
			NowMs: now2 + 40, MonoMs: 1040,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheBootstrapLoaded{CacheBootstrapLoaded: &corev1.CacheBootstrapLoadedEvent{
				OpId: 1,
				RawSessions: testrelay.MustRawSlice([]*v1.RemoteSession{{
					SessionId: "s-noseed", MachineId: trusted2.id, Meta: metaEnv,
				}}),
			}}}},
		})
		bOpen := c2.Dispatch(&corev1.Event{
			NowMs: now2 + 50, MonoMs: 1050,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{TerminalOpen: &corev1.TerminalOpenAction{
				OpId: 505, SessionId: "s-noseed", MachineId: trusted2.id,
			}}}},
		})
		var openFailed bool
		for _, eff := range bOpen.Effects {
			if eff.GetTransport().GetTerminalOpenSocket() != nil {
				t.Fatal("TerminalOpen must NOT open socket when sessionSeed is missing")
			}
			if st := eff.GetTransport().GetTerminalStateChanged(); st != nil && st.OpenSettled && !st.OpenOk && st.ReasonCode == "not_found" {
				openFailed = true
			}
		}
		if !openFailed {
			t.Fatalf("expected TerminalOpen not_found failure when sessionSeed missing, got %+v", bOpen.Effects)
		}

		// 2. If security state clears mid-stream (dropping sessionSeeds), outbound TerminalInput closes cleanly without sending.
		seed2 := bytes.Repeat([]byte{0x67}, 32)
		seedSessionInCore(t, c2, dom2, s12, sec2, trusted2, "s-dropseed", seed2, nil, now2+60)
		streamID, _ := openCoreTerminalForTest(t, c2, phone2, trusted2, dom2, s12, sec2, seed2, "s-dropseed", "", now2+100)
		bClr := c2.Dispatch(&corev1.Event{
			NowMs: now2 + 120, MonoMs: 1220,
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityAction{SecurityAction: &corev1.SecurityWorkflowActionEvent{
				ActionId: 99,
				Action:   &corev1.SecurityWorkflowActionEvent_ClearSecurity{ClearSecurity: &corev1.SecurityActionEmpty{}},
			}}}},
		})
		for _, eff := range bClr.Effects {
			if st := eff.GetSecurity().GetSecurityStorage(); st != nil {
				c2.Dispatch(&corev1.Event{
					NowMs: now2 + 121, MonoMs: 1221,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: st.OpId}}}},
				})
			}
		}
		b := c2.Dispatch(&corev1.Event{
			NowMs: now2 + 150, MonoMs: 1500,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{TerminalInput: &corev1.TerminalInputAction{
				StreamId: streamID, Kind: &corev1.TerminalInputAction_Input{Input: []byte("ls")},
			}}}},
		})
		var closed bool
		for _, eff := range b.Effects {
			if eff.GetTransport().GetTerminalDirectSend() != nil {
				t.Fatal("outbound input with missing sessionSeed must NOT emit TerminalDirectSendEffect")
			}
			if st := eff.GetTransport().GetTerminalStateChanged(); st != nil && st.State == corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED {
				closed = true
			}
		}
		if !closed {
			t.Fatal("outbound input with missing sessionSeed must fail and close terminal")
		}
	})
}

func TestTerminalPipe_DaemonWireRoundTrip(t *testing.T) {
	c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
	seed := bytes.Repeat([]byte{0x68}, 32)
	seedSessionInCore(t, c, dom, s1, sec, trusted, "s-compat", seed, nil, nowMs+50)
	streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-compat", "", nowMs+100)

	// Direction 1: TerminalInputAction -> sealed envelope -> verified via daemon-side openDaemonEnvelopeWithSeed.
	bIn := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 200, MonoMs: 2000,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{TerminalInput: &corev1.TerminalInputAction{
			StreamId: streamID, Kind: &corev1.TerminalInputAction_Input{Input: []byte("compat-in")},
		}}}},
	})
	var sealedIn []byte
	for q := append([]*corev1.Effect(nil), bIn.Effects...); len(q) > 0; {
		eff := q[0]
		q = q[1:]
		if ks := eff.GetSecurity().GetSecurityKeySign(); ks != nil {
			next := c.Dispatch(&corev1.Event{
				NowMs: nowMs + 201, MonoMs: 2001,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{SecurityKeySigned: &corev1.SecurityKeySignedEvent{
					OpId: ks.OpId, Signature: ed25519.Sign(phone.ed, ks.Message),
				}}}},
			})
			q = append(q, next.Effects...)
		} else if s := eff.GetTransport().GetTerminalDirectSend(); s != nil {
			sealedIn = s.SealedEnvelope
		}
	}
	if len(sealedIn) == 0 {
		t.Fatal("expected sealed envelope from TerminalInputAction")
	}
	hdrIn, plainIn := openDaemonEnvelopeWithSeed(t, sealedIn, sec, seed, phone.edP)
	var tfIn v1.TerminalFrame
	_ = proto.Unmarshal(plainIn, &tfIn)
	if hdrIn.Purpose != devicesec.TerminalInput || hdrIn.Seq != 1 || string(tfIn.GetInput()) != "compat-in" {
		t.Fatalf("daemon-opened input mismatch: hdr=%+v input=%q", hdrIn, string(tfIn.GetInput()))
	}

	// Direction 2: Daemon-sealed TerminalOutput envelope opens cleanly via TerminalInboundBytesEvent.
	outPlain, _ := proto.Marshal(&v1.TerminalFrame{Kind: &v1.TerminalFrame_Output{Output: []byte("compat-out")}})
	outEnv := sealDaemonWireWithSeed(t, trusted, dom, s1, sec, seed, outPlain, devicesec.TerminalOutput, trusted.id, "s-compat", streamID, 1)
	rawOut, _ := proto.Marshal(outEnv)
	bDel := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 220, MonoMs: 2020,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{
			StreamId: streamID, RawEnvelope: rawOut,
		}}}},
	})
	var delivered *corev1.TerminalDeliverOutputEffect
	for _, eff := range bDel.Effects {
		if d := eff.GetTransport().GetTerminalDeliverOutput(); d != nil && len(d.Frames) > 0 {
			delivered = d
		}
	}
	if delivered == nil || string(delivered.Frames[0].GetOutput()) != "compat-out" {
		t.Fatalf("terminal output mismatch: delivered=%+v", delivered)
	}
}

func TestDecorateTerminalStateEffectsReasonTexts(t *testing.T) {
	cases := []struct {
		name       string
		reasonCode string
		literal    string
		wantKey    string
		wantArg    string
	}{
		{name: "conflict", reasonCode: "conflict", wantKey: text.KeyErrorsTerminalFramesAreOutOfOrder},
		{name: "replay_overflow", reasonCode: "replay_overflow", wantKey: text.KeyTerminalReplayOverflow},
		{name: "input_backlog", reasonCode: "input_backlog", wantKey: text.KeyErrorsTerminalInputBacklogReconnect},
		{name: "backlog", reasonCode: "backlog", wantKey: text.KeyErrorsTerminalOutputBacklogReconnectForTheLatestDisplay},
		{name: "socket_error", reasonCode: "socket_error", literal: "eof", wantKey: text.KeyErrorsTerminalConnectionDroppedReason, wantArg: "eof"},
		{name: "unknown_default", reasonCode: "mystery", wantKey: text.KeyErrorsTerminalConnectionDropped},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := &corev1.TerminalStateChangedEffect{
				State:      corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED,
				ReasonCode: tc.reasonCode,
			}
			if tc.literal != "" {
				st.ReasonText = &corev1.Text{Literal: tc.literal}
			}
			effs := []*corev1.Effect{{Domain: &corev1.Effect_Transport{Transport: &corev1.TransportEffect{Effect: &corev1.TransportEffect_TerminalStateChanged{TerminalStateChanged: st}}}}}
			decorateTerminalStateEffects(effs)
			if st.ReasonText == nil || st.ReasonText.Key != tc.wantKey {
				t.Fatalf("ReasonCode=%q -> ReasonText=%+v, want key %q", tc.reasonCode, st.ReasonText, tc.wantKey)
			}
			if tc.wantArg != "" {
				if len(st.ReasonText.Args) != 1 || st.ReasonText.Args[0].GetStrValue() != tc.wantArg {
					t.Fatalf("ReasonCode=%q -> args=%+v, want %q", tc.reasonCode, st.ReasonText.Args, tc.wantArg)
				}
			}
		})
	}
}

func TestTerminalPipe_OpenTimeout20sAndTransportError(t *testing.T) {
	setupReady := func(t *testing.T, sid string) (*Core, appTestActor, int64) {
		t.Helper()
		c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
		c.Dispatch(&corev1.Event{
			NowMs: nowMs + 10, MonoMs: 1210,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
				TransportConfig: &corev1.TransportConfigEvent{Supported: true, TerminalLegPipe: true},
			}}},
		})
		seed := bytes.Repeat([]byte{0x71}, 32)
		seedSessionInCore(t, c, dom, s1, sec, trusted, sid, seed, nil, nowMs+50)
		randBytes := make([]byte, 512)
		_, _ = rand.Read(randBytes)
		c.Dispatch(&corev1.Event{
			NowMs: nowMs + 60, MonoMs: 1260,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
				EntropyProvided: &corev1.EntropyProvided{
					RandomIds:   []string{"stream-to-00000001", "req-open-to-000001", "att-open-to-000001"},
					UnitFloats:  []float64{0.2, 0.5, 0.8},
					RandomBytes: randBytes,
				},
			}}},
		})
		startBatch := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 61, MonoMs: 1261,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		for q := append([]*corev1.Effect(nil), startBatch.Effects...); len(q) > 0; {
			eff := q[0]
			q = q[1:]
			if st := eff.GetSecurity().GetSecurityStorage(); st != nil && st.Op == corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP {
				next := c.Dispatch(&corev1.Event{
					NowMs: nowMs + 62, MonoMs: 1262,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
						SecurityStorageResult: &corev1.SecurityStorageResultEvent{
							OpId:                st.OpId,
							Found:               true,
							LoginToken:          "term-to-tok",
							LoginTokenExpiresMs: nowMs + 7*24*3600*1000,
						},
					}}},
				})
				q = append(q, next.Effects...)
			}
		}
		return c, phone, nowMs + 100
	}

	t.Run("socket_dial_timeout", func(t *testing.T) {
		c, _, nowMs := setupReady(t, "s-to-dial")
		bOpen := c.Dispatch(&corev1.Event{
			NowMs: nowMs, MonoMs: 2000,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{
				TerminalOpen: &corev1.TerminalOpenAction{OpId: 11, SessionId: "s-to-dial"},
			}}},
		})
		var openTimer *corev1.ScheduleTimerEffect
		var openSock *corev1.TerminalOpenSocketEffect
		for _, eff := range bOpen.Effects {
			if tm := eff.GetLifecycle().GetScheduleTimer(); tm != nil && tm.Kind == corev1.TimerKind_TIMER_KIND_TERMINAL_OPEN {
				openTimer = tm
			}
			if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
				openSock = os
			}
		}
		if openSock == nil {
			t.Fatal("expected TerminalOpenSocketEffect")
		}
		if openSock.MaxInboundFrames != 512 || openSock.MaxInboundBytes != 2<<20 || openSock.MaxInboundFrameBytes != 1<<20 {
			t.Fatalf("unexpected unified inbound limits on TerminalOpenSocketEffect: %+v", openSock)
		}
		if openTimer == nil || openTimer.DelayMs != 20_000 || openTimer.Key != openSock.StreamId {
			t.Fatalf("expected 20s TIMER_KIND_TERMINAL_OPEN for stream %q, got %+v", openSock.StreamId, openTimer)
		}

		// Fire the 20s open timer before socket opens -> closes socket and settles with TIMEOUT.
		bFired := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 20_000, MonoMs: 22_000,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{
					TimerId: openTimer.TimerId,
					Kind:    corev1.TimerKind_TIMER_KIND_TERMINAL_OPEN,
					Key:     openTimer.Key,
				},
			}}},
		})
		var closeSock *corev1.TerminalCloseSocketEffect
		var st *corev1.TerminalStateChangedEffect
		for _, eff := range bFired.Effects {
			if cs := eff.GetTransport().GetTerminalCloseSocket(); cs != nil {
				closeSock = cs
			}
			if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
				st = s
			}
		}
		if closeSock == nil || closeSock.StreamId != openSock.StreamId || len(closeSock.LegId) != 0 {
			t.Fatalf("expected close-all TerminalCloseSocketEffect, got %+v", closeSock)
		}
		if st == nil || !st.OpenSettled || st.OpenOk ||
			st.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED ||
			st.Reason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_TIMEOUT ||
			st.GetOpenError().GetKey() != text.KeyErrorsTerminalConnectionTimedOutReconnect {
			t.Fatalf("expected settled TIMEOUT state with localized error, got %+v", st)
		}
	})

	t.Run("open_rpc_timeout_cancels_inflight_forward", func(t *testing.T) {
		c, phone, nowMs := setupReady(t, "s-to-rpc")
		bOpen := c.Dispatch(&corev1.Event{
			NowMs: nowMs, MonoMs: 2000,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{
				TerminalOpen: &corev1.TerminalOpenAction{OpId: 12, SessionId: "s-to-rpc"},
			}}},
		})
		var openTimer *corev1.ScheduleTimerEffect
		var openSock *corev1.TerminalOpenSocketEffect
		for _, eff := range bOpen.Effects {
			if tm := eff.GetLifecycle().GetScheduleTimer(); tm != nil && tm.Kind == corev1.TimerKind_TIMER_KIND_TERMINAL_OPEN {
				openTimer = tm
			}
			if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
				openSock = os
			}
		}
		if openTimer == nil || openSock == nil {
			t.Fatalf("missing open timer or socket: timer=%v sock=%v", openTimer, openSock)
		}

		// Socket opens -> Core signs and submits OpenTerminal FORWARD RPC, leaving it in-flight.
		bSock := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 50, MonoMs: 2050,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{StreamId: openSock.StreamId, LegId: openSock.LegId, Opened: true},
			}}},
		})
		var fwdOpID uint64
		for q := append([]*corev1.Effect(nil), bSock.Effects...); len(q) > 0; {
			eff := q[0]
			q = q[1:]
			if ks := eff.GetSecurity().GetSecurityKeySign(); ks != nil {
				next := c.Dispatch(&corev1.Event{
					NowMs: nowMs + 51, MonoMs: 2051,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{
						SecurityKeySigned: &corev1.SecurityKeySignedEvent{OpId: ks.OpId, Signature: ed25519.Sign(phone.ed, ks.Message)},
					}}},
				})
				q = append(q, next.Effects...)
			} else if r := eff.GetTransport().GetRelayRpc(); r != nil {
				switch r.Method {
				case corev1.RelayRpcMethod_RELAY_RPC_METHOD_HEALTHZ:
					next := c.Dispatch(&corev1.Event{
						NowMs: nowMs + 52, MonoMs: 2052,
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
							RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: r.OpId, RelayEpoch: "epoch-1"},
						}}},
					})
					q = append(q, next.Effects...)
				case corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD:
					fwdOpID = r.OpId
				}
			}
		}
		if fwdOpID == 0 {
			t.Fatal("expected in-flight OpenTerminal FORWARD RelayRpcEffect")
		}

		// Fire 20s open timer while OpenTerminal RPC is still pending -> cancels RPC and settles TIMEOUT.
		bFired := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 20_000, MonoMs: 22_000,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{
					TimerId: openTimer.TimerId,
					Kind:    corev1.TimerKind_TIMER_KIND_TERMINAL_OPEN,
					Key:     openTimer.Key,
				},
			}}},
		})
		var canceledRPC bool
		var st *corev1.TerminalStateChangedEffect
		for _, eff := range bFired.Effects {
			if rc := eff.GetTransport().GetRelayRpcCancel(); rc != nil && rc.OpId == fwdOpID {
				canceledRPC = true
			}
			if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
				st = s
			}
		}
		if !canceledRPC {
			t.Fatalf("expected RelayRpcCancelEffect for op %d on open timeout", fwdOpID)
		}
		if st == nil || !st.OpenSettled || st.OpenOk || st.Reason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_TIMEOUT {
			t.Fatalf("expected settled TIMEOUT state, got %+v", st)
		}
	})

	t.Run("initial_socket_transport_error_localized_in_core", func(t *testing.T) {
		c, _, nowMs := setupReady(t, "s-to-err")
		bOpen := c.Dispatch(&corev1.Event{
			NowMs: nowMs, MonoMs: 2000,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{
				TerminalOpen: &corev1.TerminalOpenAction{OpId: 13, SessionId: "s-to-err"},
			}}},
		})
		var openSock *corev1.TerminalOpenSocketEffect
		for _, eff := range bOpen.Effects {
			if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
				openSock = os
			}
		}
		bErr := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 100, MonoMs: 2100,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{
					StreamId:       openSock.StreamId,
					LegId:          openSock.LegId,
					Closed:         true,
					TransportError: true,
				},
			}}},
		})
		var st *corev1.TerminalStateChangedEffect
		var canceledTimer bool
		for _, eff := range bErr.Effects {
			if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
				st = s
			}
			if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Kind == corev1.TimerKind_TIMER_KIND_TERMINAL_OPEN && ct.Key == openSock.StreamId {
				canceledTimer = true
			}
		}
		if !canceledTimer {
			t.Fatal("expected TIMER_KIND_TERMINAL_OPEN to be canceled on initial socket error")
		}
		if st == nil || !st.OpenSettled || st.OpenOk ||
			st.Reason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_SOCKET_ERROR ||
			st.GetOpenError().GetKey() != text.KeyErrorsCannotConnectToTerminal {
			t.Fatalf("expected SOCKET_ERROR with KeyErrorsCannotConnectToTerminal, got %+v", st)
		}
	})
}

func TestTerminalPipe_Outbound64KiBAndInbound1MiBCaps(t *testing.T) {
	t.Run("outbound_non_input_over_64KiB_rejected_before_sealing", func(t *testing.T) {
		c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
		seed := bytes.Repeat([]byte{0x72}, 32)
		seedSessionInCore(t, c, dom, s1, sec, trusted, "s-cap-out", seed, nil, nowMs+50)
		streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-cap-out", "", nowMs+100)

		// Non-chunkable History request exceeding 64 KiB serialized size is rejected before sealing.
		tooBigCursor := string(bytes.Repeat([]byte("A"), 64*1024))
		b := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 200, MonoMs: 2000,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
				TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID,
					Kind: &corev1.TerminalInputAction_History{
						History: &corev1.TerminalHistoryInput{RequestId: "r-big", Cursor: tooBigCursor},
					},
				},
			}}},
		})
		var st *corev1.TerminalStateChangedEffect
		for _, eff := range b.Effects {
			if eff.GetSecurity().GetSecurityKeySign() != nil || eff.GetSecurity().GetSecurityCryptoBatch() != nil {
				t.Fatalf("oversized >64 KiB non-input frame must be rejected before sealing: %+v", eff)
			}
			if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
				st = s
			}
		}
		if st == nil || st.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED ||
			st.Reason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_BACKLOG ||
			st.GetReasonText().GetKey() != text.KeyErrorsTerminalInputBacklogReconnect {
			t.Fatalf("expected INPUT_BACKLOG close for >64 KiB outbound frame, got %+v", st)
		}
	})

	t.Run("outbound_paste_exceeding_64_chunk_queue_rejected_upfront", func(t *testing.T) {
		c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
		seed := bytes.Repeat([]byte{0x76}, 32)
		seedSessionInCore(t, c, dom, s1, sec, trusted, "s-cap-paste", seed, nil, nowMs+50)
		streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-cap-paste", "", nowMs+100)

		// 64 * TerminalMaxOutboundInputChunkBytes + 1 bytes requires 65 chunks > 64 queue cap -> rejected upfront.
		tooHuge := make([]byte, clientsync.TerminalMaxOutboundQueueFrames*clientsync.TerminalMaxOutboundInputChunkBytes+1)
		b := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 200, MonoMs: 2000,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
				TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID,
					Kind:     &corev1.TerminalInputAction_Input{Input: tooHuge},
				},
			}}},
		})
		var st *corev1.TerminalStateChangedEffect
		for _, eff := range b.Effects {
			if eff.GetSecurity().GetSecurityKeySign() != nil || eff.GetSecurity().GetSecurityCryptoBatch() != nil {
				t.Fatalf("paste exceeding 64-chunk queue must be rejected upfront before sealing: %+v", eff)
			}
			if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
				st = s
			}
		}
		if st == nil || st.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED ||
			st.Reason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_BACKLOG {
			t.Fatalf("expected INPUT_BACKLOG close for >64-chunk paste, got %+v", st)
		}
	})

	t.Run("outbound_within_64KiB_accepted", func(t *testing.T) {
		c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
		seed := bytes.Repeat([]byte{0x73}, 32)
		seedSessionInCore(t, c, dom, s1, sec, trusted, "s-cap-ok", seed, nil, nowMs+50)
		streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-cap-ok", "", nowMs+100)

		// 64 KiB - 16 bytes leaves room for protobuf field tag + length varint <= 64 KiB.
		justRight := bytes.Repeat([]byte("B"), 64*1024-16)
		b := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 200, MonoMs: 2000,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
				TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID,
					Kind:     &corev1.TerminalInputAction_Input{Input: justRight},
				},
			}}},
		})
		var sawSign bool
		for _, eff := range b.Effects {
			if eff.GetTransport().GetTerminalStateChanged() != nil {
				t.Fatalf("<=64 KiB frame must not close stream: %+v", eff)
			}
			if eff.GetSecurity().GetSecurityKeySign() != nil {
				sawSign = true
			}
		}
		if !sawSign {
			t.Fatal("expected <=64 KiB outbound frame to proceed to sealing")
		}
	})

	t.Run("inbound_over_1MiB_rejected", func(t *testing.T) {
		c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
		seed := bytes.Repeat([]byte{0x74}, 32)
		seedSessionInCore(t, c, dom, s1, sec, trusted, "s-cap-in", seed, nil, nowMs+50)
		streamID, _ := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-cap-in", "", nowMs+100)

		oversizedRaw := make([]byte, (1<<20)+1)
		b := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 200, MonoMs: 2000,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInboundBytes{
				TerminalInboundBytes: &corev1.TerminalInboundBytesEvent{
					StreamId:    streamID,
					RawEnvelope: oversizedRaw,
				},
			}}},
		})
		var st *corev1.TerminalStateChangedEffect
		for _, eff := range b.Effects {
			if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
				st = s
			}
		}
		if st == nil || st.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED ||
			st.Reason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_OUTPUT_BACKLOG ||
			st.GetReasonText().GetKey() != text.KeyErrorsTerminalOutputBacklogReconnectForTheLatestDisplay {
			t.Fatalf("expected OUTPUT_BACKLOG close for >1 MiB inbound frame, got %+v", st)
		}
	})
}

func TestTerminalPipe_LegPipeWireRoundTrip(t *testing.T) {
	c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 10, MonoMs: 1010,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
			TransportConfig: &corev1.TransportConfigEvent{
				Supported:       true,
				TerminalLegPipe: true,
			},
		}}},
	})
	seed := bytes.Repeat([]byte{0x75}, 32)
	seedSessionInCore(t, c, dom, s1, sec, trusted, "s-legwire", seed, nil, nowMs+50)
	streamID, initLegID := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-legwire", "", nowMs+100)

	bIn := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 200, MonoMs: 2000,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
			TerminalInput: &corev1.TerminalInputAction{
				StreamId: streamID,
				Kind:     &corev1.TerminalInputAction_Input{Input: []byte("leg-wire-check")},
			},
		}}},
	})
	var relaySend *corev1.TerminalRelaySendEffect
	for q := append([]*corev1.Effect(nil), bIn.Effects...); len(q) > 0; {
		eff := q[0]
		q = q[1:]
		if eff.GetTransport().GetTerminalDirectSend() != nil {
			t.Fatalf("terminal_leg_pipe=true must not emit TerminalDirectSendEffect: %+v", eff)
		}
		if ks := eff.GetSecurity().GetSecurityKeySign(); ks != nil {
			next := c.Dispatch(&corev1.Event{
				NowMs: nowMs + 201, MonoMs: 2001,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{
					SecurityKeySigned: &corev1.SecurityKeySignedEvent{
						OpId:      ks.OpId,
						Signature: ed25519.Sign(phone.ed, ks.Message),
					},
				}}},
			})
			q = append(q, next.Effects...)
		} else if rs := eff.GetTransport().GetTerminalRelaySend(); rs != nil {
			relaySend = rs
		}
	}
	if relaySend == nil || relaySend.StreamId != streamID || !bytes.Equal(relaySend.LegId, initLegID) {
		t.Fatalf("expected TerminalRelaySendEffect on initial leg %q, got %+v", initLegID, relaySend)
	}
	hdr, plain := openDaemonEnvelopeWithSeed(t, relaySend.SealedEnvelope, sec, seed, phone.edP)
	var tf v1.TerminalFrame
	if err := proto.Unmarshal(plain, &tf); err != nil {
		t.Fatalf("unmarshal daemon TerminalFrame: %v", err)
	}
	if hdr.Purpose != devicesec.TerminalInput || hdr.Seq != 1 || string(tf.GetInput()) != "leg-wire-check" {
		t.Fatalf("daemon-verified wire frame mismatch: hdr=%+v input=%q", hdr, string(tf.GetInput()))
	}
}

// TestDecorateTerminalStateEffects_MatchesMainReasonCodeCopy verifies that for
// every reason_code produced on main when ReasonText is empty, the structured
// TerminalReasonFromCode -> decorateTerminalStateEffects pipeline selects the
// exact same localized message key as main's string switch.
// Intentional exception: "deadline_exceeded" maps to the timeout copy instead
// of the generic dropped copy.
func TestDecorateTerminalStateEffects_MatchesMainReasonCodeCopy(t *testing.T) {
	mainKeyForCode := func(code string) string {
		switch code {
		case "conflict":
			return text.KeyErrorsTerminalFramesAreOutOfOrder
		case "replay_overflow":
			return text.KeyTerminalReplayOverflow
		case "backlog":
			return text.KeyErrorsTerminalOutputBacklogReconnectForTheLatestDisplay
		case "input_backlog":
			return text.KeyErrorsTerminalInputBacklogReconnect
		case "not_found":
			return text.KeyCommonCannotFindThisSession
		case "canceled":
			return text.KeyErrorsTerminalConnectionCanceled
		case "closed":
			return text.KeyErrorsTerminalConnectionClosed
		case "connect_error":
			return text.KeyErrorsCannotConnectToTerminal
		case "timeout":
			return text.KeyErrorsTerminalConnectionTimedOutReconnect
		case "lease":
			return text.KeyErrorsRemoteControlExpiredSavingChangesSessionControlAndNew
		case "unavailable":
			return text.KeyErrorsWaitingForTheOwningComputerToUpdateTheCurrentRemote
		case "invalid", "untrusted":
			return text.KeyErrorsInvalidCiphertextSignatureKeyOrContentVerificationFailed
		default:
			return text.KeyErrorsTerminalConnectionDropped
		}
	}

	// All reason_codes that can reach TERMINAL_LIFECYCLE_STATE_CLOSED on main.
	codes := []struct {
		code            string
		intentionalKey  string // non-empty only for approved intentional changes vs main
	}{
		{code: "conflict"},
		{code: "replay_overflow"},
		{code: "backlog"},
		{code: "input_backlog"},
		{code: "not_found"},
		{code: "canceled"},
		{code: "closed"},
		{code: "connect_error"},
		{code: "socket_error"},
		{code: "timeout"},
		{code: "deadline_exceeded", intentionalKey: text.KeyErrorsTerminalConnectionTimedOutReconnect}, // intentional: treat RPC deadline_exceeded as timeout
		{code: "lease"},
		{code: "unavailable"},
		{code: "invalid"},
		{code: "untrusted"},
		{code: "open_failed"},
		{code: "capacity"},
		{code: "network"},
		{code: "unresolved_host"},
		{code: "unauthenticated"},
		{code: "permission_denied"},
		{code: "relay_closed"},
		{code: "no_leg"},
		{code: "reconnect_timeout"},
		{code: "output_gap_timeout"},
		{code: "input_cache_full"},
		{code: "failed"},
		{code: ""},
	}

	for _, tc := range codes {
		name := tc.code
		if name == "" {
			name = "empty"
		}
		t.Run(name, func(t *testing.T) {
			wantKey := mainKeyForCode(tc.code)
			if tc.intentionalKey != "" {
				wantKey = tc.intentionalKey
			}
			st := &corev1.TerminalStateChangedEffect{
				State:      corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED,
				Reason:     clientsync.TerminalReasonFromCode(tc.code),
				ReasonCode: tc.code,
			}
			effs := []*corev1.Effect{{Domain: &corev1.Effect_Transport{Transport: &corev1.TransportEffect{
				Effect: &corev1.TransportEffect_TerminalStateChanged{TerminalStateChanged: st},
			}}}}
			decorateTerminalStateEffects(effs)
			if st.ReasonText == nil || st.ReasonText.Key != wantKey {
				t.Fatalf("reason_code=%q (enum=%v): got key %q, want %q", tc.code, st.Reason, st.GetReasonText().GetKey(), wantKey)
			}
		})
	}
}

func TestTerminalPipe_LegacyContractEmitsNoOpenTimer(t *testing.T) {
	c, _, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
	// Legacy contract (Android/iOS): TransportConfigEvent leaves terminal_leg_pipe=false.
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 10, MonoMs: 1010,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
			TransportConfig: &corev1.TransportConfigEvent{Supported: true, TerminalLegPipe: false},
		}}},
	})
	seed := bytes.Repeat([]byte{0x79}, 32)
	seedSessionInCore(t, c, dom, s1, sec, trusted, "s-legacy-to", seed, nil, nowMs+50)
	randBytes := make([]byte, 512)
	_, _ = rand.Read(randBytes)
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 60, MonoMs: 1060,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{
				RandomIds:   []string{"stream-legacy-0001"},
				UnitFloats:  []float64{0.3},
				RandomBytes: randBytes,
			},
		}}},
	})
	startBatch := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 61, MonoMs: 1061,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	for q := append([]*corev1.Effect(nil), startBatch.Effects...); len(q) > 0; {
		eff := q[0]
		q = q[1:]
		if st := eff.GetSecurity().GetSecurityStorage(); st != nil && st.Op == corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP {
			next := c.Dispatch(&corev1.Event{
				NowMs: nowMs + 62, MonoMs: 1062,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
					SecurityStorageResult: &corev1.SecurityStorageResultEvent{
						OpId:                st.OpId,
						Found:               true,
						LoginToken:          "term-legacy-tok",
						LoginTokenExpiresMs: nowMs + 7*24*3600*1000,
					},
				}}},
			})
			q = append(q, next.Effects...)
		}
	}

	bOpen := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 100, MonoMs: 1100,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{
			TerminalOpen: &corev1.TerminalOpenAction{OpId: 21, SessionId: "s-legacy-to"},
		}}},
	})
	var openSock *corev1.TerminalOpenSocketEffect
	for _, eff := range bOpen.Effects {
		if tm := eff.GetLifecycle().GetScheduleTimer(); tm != nil && tm.Kind == corev1.TimerKind_TIMER_KIND_TERMINAL_OPEN {
			t.Fatalf("legacy contract (terminal_leg_pipe=false) must NOT schedule TIMER_KIND_TERMINAL_OPEN, got %+v", tm)
		}
		if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
			openSock = os
		}
	}
	if openSock == nil {
		t.Fatal("expected TerminalOpenSocketEffect on legacy contract")
	}

	// Closing must also not emit a spurious CancelTimerEffect for TIMER_KIND_TERMINAL_OPEN.
	bClose := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 120, MonoMs: 1120,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalClose{
			TerminalClose: &corev1.TerminalCloseAction{StreamId: openSock.StreamId, OpId: 21},
		}}},
	})
	for _, eff := range bClose.Effects {
		if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Kind == corev1.TimerKind_TIMER_KIND_TERMINAL_OPEN {
			t.Fatalf("legacy contract must NOT emit CancelTimerEffect for TIMER_KIND_TERMINAL_OPEN, got %+v", ct)
		}
	}
}

func TestTerminalPipe_LargeInputChunkedInOrder(t *testing.T) {
	c, phone, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
	c.Dispatch(&corev1.Event{
		NowMs: nowMs + 10, MonoMs: 1010,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
			TransportConfig: &corev1.TransportConfigEvent{Supported: true, TerminalLegPipe: true},
		}}},
	})
	seed := bytes.Repeat([]byte{0x7A}, 32)
	seedSessionInCore(t, c, dom, s1, sec, trusted, "s-chunk-in", seed, nil, nowMs+50)
	streamID, initLegID := openCoreTerminalForTest(t, c, phone, trusted, dom, s1, sec, seed, "s-chunk-in", "", nowMs+100)

	// Build a deterministic 200 KiB payload with distinct byte pattern at every offset.
	const totalLen = 200 * 1024
	payload := make([]byte, totalLen)
	for i := range payload {
		payload[i] = byte((i*31 + i/257) & 0xff)
	}

	b := c.Dispatch(&corev1.Event{
		NowMs: nowMs + 200, MonoMs: 2000,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
			TerminalInput: &corev1.TerminalInputAction{
				StreamId: streamID,
				Kind:     &corev1.TerminalInputAction_Input{Input: payload},
			},
		}}},
	})

	var sentFrames []*corev1.TerminalRelaySendEffect
	queue := append([]*corev1.Effect(nil), b.Effects...)
	step := 0
	for len(queue) > 0 {
		eff := queue[0]
		queue = queue[1:]
		step++
		if st := eff.GetTransport().GetTerminalStateChanged(); st != nil {
			t.Fatalf("200 KiB input must NOT close terminal, got %+v", st)
		}
		if ks := eff.GetSecurity().GetSecurityKeySign(); ks != nil {
			next := c.Dispatch(&corev1.Event{
				NowMs: nowMs + 200 + int64(step), MonoMs: 2000 + int64(step),
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{
					SecurityKeySigned: &corev1.SecurityKeySignedEvent{
						OpId:      ks.OpId,
						Signature: ed25519.Sign(phone.ed, ks.Message),
					},
				}}},
			})
			queue = append(queue, next.Effects...)
		} else if cb := eff.GetSecurity().GetSecurityCryptoBatch(); cb != nil {
			next := c.Dispatch(&corev1.Event{
				NowMs: nowMs + 200 + int64(step), MonoMs: 2000 + int64(step),
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityCryptoBatchDone{
					SecurityCryptoBatchDone: runTestCryptoBatch(t, cb),
				}}},
			})
			queue = append(queue, next.Effects...)
		} else if rs := eff.GetTransport().GetTerminalRelaySend(); rs != nil {
			sentFrames = append(sentFrames, rs)
		}
	}

	if len(sentFrames) < 4 {
		t.Fatalf("expected 200 KiB input to be split into >=4 frames, got %d", len(sentFrames))
	}
	var reassembled []byte
	for i, rs := range sentFrames {
		if rs.StreamId != streamID || !bytes.Equal(rs.LegId, initLegID) {
			t.Fatalf("chunk %d targeted wrong stream/leg: %+v", i, rs)
		}
		hdr, plain := openDaemonEnvelopeWithSeed(t, rs.SealedEnvelope, sec, seed, phone.edP)
		if len(plain) > clientsync.TerminalMaxOutboundFrameBytes {
			t.Fatalf("chunk %d serialized TerminalFrame len=%d exceeds %d", i, len(plain), clientsync.TerminalMaxOutboundFrameBytes)
		}
		if hdr.Purpose != devicesec.TerminalInput || hdr.Seq != uint64(i+1) {
			t.Fatalf("chunk %d header mismatch: purpose=%v seq=%d (want %d)", i, hdr.Purpose, hdr.Seq, i+1)
		}
		var tf v1.TerminalFrame
		if err := proto.Unmarshal(plain, &tf); err != nil {
			t.Fatalf("unmarshal chunk %d TerminalFrame: %v", i, err)
		}
		reassembled = append(reassembled, tf.GetInput()...)
	}
	if !bytes.Equal(reassembled, payload) {
		t.Fatalf("reassembled input mismatch: got len=%d want len=%d", len(reassembled), len(payload))
	}
}

func TestTerminalPipe_StartLifecycleReschedulesOpenTimerWithRemainingMono(t *testing.T) {
	setupOpening := func(t *testing.T, sid string, openMono int64) (*Core, string, int64) {
		t.Helper()
		c, _, trusted, _, _, dom, s1, sec, _, _, nowMs := setupOpaqueCacheTestCore(t, true)
		c.Dispatch(&corev1.Event{
			NowMs: nowMs + 10, MonoMs: openMono - 500,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
				TransportConfig: &corev1.TransportConfigEvent{Supported: true, TerminalLegPipe: true},
			}}},
		})
		seed := bytes.Repeat([]byte{0x7B}, 32)
		seedSessionInCore(t, c, dom, s1, sec, trusted, sid, seed, nil, nowMs+50)
		randBytes := make([]byte, 512)
		_, _ = rand.Read(randBytes)
		c.Dispatch(&corev1.Event{
			NowMs: nowMs + 60, MonoMs: openMono - 200,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
				EntropyProvided: &corev1.EntropyProvided{
					RandomIds:   []string{"stream-start-0001"},
					UnitFloats:  []float64{0.4},
					RandomBytes: randBytes,
				},
			}}},
		})
		startBatch := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 61, MonoMs: openMono - 100,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		for q := append([]*corev1.Effect(nil), startBatch.Effects...); len(q) > 0; {
			eff := q[0]
			q = q[1:]
			if st := eff.GetSecurity().GetSecurityStorage(); st != nil && st.Op == corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP {
				next := c.Dispatch(&corev1.Event{
					NowMs: nowMs + 62, MonoMs: openMono - 90,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
						SecurityStorageResult: &corev1.SecurityStorageResultEvent{
							OpId:                st.OpId,
							Found:               true,
							LoginToken:          "term-start-tok",
							LoginTokenExpiresMs: nowMs + 7*24*3600*1000,
						},
					}}},
				})
				q = append(q, next.Effects...)
			}
		}
		bOpen := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 100, MonoMs: openMono,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{
				TerminalOpen: &corev1.TerminalOpenAction{OpId: 31, SessionId: sid},
			}}},
		})
		var streamID string
		for _, eff := range bOpen.Effects {
			if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
				streamID = os.StreamId
			}
		}
		if streamID == "" {
			t.Fatal("expected TerminalOpenSocketEffect")
		}
		return c, streamID, nowMs + 100
	}

	t.Run("remaining_budget_rescheduled", func(t *testing.T) {
		c, streamID, nowMs := setupOpening(t, "s-start-rem", 2_000)

		// Lifecycle START arrives 6s after TerminalOpen -> must reschedule with remaining 14,000ms.
		bStart := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 6_000, MonoMs: 8_000,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		var rescheduled *corev1.ScheduleTimerEffect
		for _, eff := range bStart.Effects {
			if tm := eff.GetLifecycle().GetScheduleTimer(); tm != nil &&
				tm.Kind == corev1.TimerKind_TIMER_KIND_TERMINAL_OPEN && tm.Key == streamID {
				rescheduled = tm
			}
		}
		if rescheduled == nil || rescheduled.DelayMs != 14_000 {
			t.Fatalf("expected rescheduled TIMER_KIND_TERMINAL_OPEN with delay_ms=14000, got %+v", rescheduled)
		}

		// Firing the rescheduled timer settles with TIMEOUT.
		bFire := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 20_000, MonoMs: 22_000,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
				TimerFired: &corev1.TimerFiredEvent{
					TimerId: rescheduled.TimerId,
					Kind:    corev1.TimerKind_TIMER_KIND_TERMINAL_OPEN,
					Key:     rescheduled.Key,
				},
			}}},
		})
		var st *corev1.TerminalStateChangedEffect
		for _, eff := range bFire.Effects {
			if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
				st = s
			}
		}
		if st == nil || !st.OpenSettled || st.OpenOk || st.Reason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_TIMEOUT {
			t.Fatalf("expected TIMEOUT after rescheduled open timer fired, got %+v", st)
		}
	})

	t.Run("expired_deadline_fails_immediately_on_start", func(t *testing.T) {
		c, streamID, nowMs := setupOpening(t, "s-start-exp", 2_000)

		// Lifecycle START arrives 23s after TerminalOpen (>20s deadline) -> fails immediately with TIMEOUT.
		bStart := c.Dispatch(&corev1.Event{
			NowMs: nowMs + 23_000, MonoMs: 25_000,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
				SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
			}}},
		})
		var st *corev1.TerminalStateChangedEffect
		for _, eff := range bStart.Effects {
			if tm := eff.GetLifecycle().GetScheduleTimer(); tm != nil &&
				tm.Kind == corev1.TimerKind_TIMER_KIND_TERMINAL_OPEN && tm.Key == streamID {
				t.Fatalf("already-expired open must not reschedule timer, got %+v", tm)
			}
			if s := eff.GetTransport().GetTerminalStateChanged(); s != nil && s.StreamId == streamID {
				st = s
			}
		}
		if st == nil || !st.OpenSettled || st.OpenOk || st.Reason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_TIMEOUT {
			t.Fatalf("expected immediate TIMEOUT on START past deadline, got %+v", st)
		}
	})
}
