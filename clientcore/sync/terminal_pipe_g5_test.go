package sync

import (
	"bytes"
	"crypto/ed25519"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/outcome"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/peerwire"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestTerminalPipeG5_RelayAndDirectDcSendMessage(t *testing.T) {
	payload := []byte("sealed-terminal-input-envelope")
	legID := []byte("leg-0001")

	t.Run("dual_send_and_direct_only", func(t *testing.T) {
		e := NewEngine()
		e.HandleEvent(&corev1.Event{
			NowMs:  10_000,
			MonoMs: 1_000,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
				TransportConfig: &corev1.TransportConfigEvent{
					Supported: true,
				},
			}}},
		})

		// Dual-send: emits TerminalRelaySendEffect (with exact leg_id) AND
		// DirectDcSendMessageEffect (send_id=0 fire-and-forget) with identical bytes.
		prev, ctx := e.BeginStep()
		e.emitCoordEffects(ctx, []transport.CoordEffect{
			transport.CoordTerminalSend{
				StreamID:       "stream-1",
				SendRelay:      true,
				RelayLegID:     legID,
				DirectPCID:     42,
				SealedEnvelope: payload,
			},
		})
		res := e.EndStep(prev, ctx)

		var relaySend *corev1.TerminalRelaySendEffect
		var dcSend *corev1.DirectDcSendMessageEffect
		for _, eff := range res.Effects {
			if r := eff.GetTransport().GetTerminalRelaySend(); r != nil {
				relaySend = r
			}
			if d := eff.GetTransport().GetDirectDcSendMessage(); d != nil {
				dcSend = d
			}
		}
		if relaySend == nil || relaySend.StreamId != "stream-1" || !bytes.Equal(relaySend.LegId, legID) || !bytes.Equal(relaySend.SealedEnvelope, payload) {
			t.Fatalf("unexpected TerminalRelaySendEffect: %+v", relaySend)
		}
		if dcSend == nil || dcSend.PcId != 42 || dcSend.SendId != 0 || !bytes.Equal(dcSend.Payload, payload) {
			t.Fatalf("unexpected DirectDcSendMessageEffect: %+v", dcSend)
		}

		// Direct-only (relay leg down): emits ONLY DirectDcSendMessageEffect(send_id=0).
		prev2, ctx2 := e.BeginStep()
		e.emitCoordEffects(ctx2, []transport.CoordEffect{
			transport.CoordTerminalSend{
				StreamID:       "stream-1",
				SendRelay:      false,
				DirectPCID:     42,
				SealedEnvelope: payload,
			},
		})
		res2 := e.EndStep(prev2, ctx2)

		var relaySend2 *corev1.TerminalRelaySendEffect
		var dcSend2 *corev1.DirectDcSendMessageEffect
		for _, eff := range res2.Effects {
			if r := eff.GetTransport().GetTerminalRelaySend(); r != nil {
				relaySend2 = r
			}
			if d := eff.GetTransport().GetDirectDcSendMessage(); d != nil {
				dcSend2 = d
			}
		}
		if relaySend2 != nil {
			t.Fatalf("direct-only send must not emit TerminalRelaySendEffect: %+v", relaySend2)
		}
		if dcSend2 == nil || dcSend2.PcId != 42 || dcSend2.SendId != 0 || !bytes.Equal(dcSend2.Payload, payload) {
			t.Fatalf("unexpected direct-only DirectDcSendMessageEffect: %+v", dcSend2)
		}
	})
}

func TestTerminalPipeG5_LegSwitchExplicitlyClosesOldLegAndTracksNewLeg(t *testing.T) {
	leg1 := []byte("leg-initial-0001")
	leg2 := []byte("leg-replace-0002")
	staleLeg := []byte("leg-stale-999999")

	t.Run("closes_old_leg_and_stale_leg", func(t *testing.T) {
		e := NewEngine()
		e.nowMs = 10_000
		ts := &activeTerminal{
			opID:             1,
			streamID:         "stream-leg",
			sessionID:        "sess-1",
			machineID:        "mac-1",
			initialLegID:     bytes.Clone(leg1),
			requestedLegs:    map[string]bool{string(leg1): true},
			initialLegOpened: true,
			openConfirmed:    true,
			legTokens:        map[string]string{string(leg1): "tok-1"},
		}
		e.activeTerminals = map[string]*activeTerminal{"stream-leg": ts}
		_ = e.ensureTransportCoord().TerminalDirectOpen(e.nowMs, ts.streamID, ts.machineID, ts.sessionID, leg1)
		_ = e.ensureTransportCoord().TerminalDirectLeg(e.nowMs, ts.streamID, leg1, false, true, 0)

		// Core opens replacement leg2 while leg1 is still present in openLegs.
		prev1, ctx1 := e.BeginStep()
		e.emitTerminalAttachSocket(ctx1, ts, leg2, ts.machineID, "tok-1")
		openRes := e.EndStep(prev1, ctx1)
		var openEff *corev1.TerminalOpenSocketEffect
		for _, eff := range openRes.Effects {
			if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
				openEff = os
			}
		}
		if openEff == nil || !bytes.Equal(openEff.LegId, leg2) ||
			openEff.MaxInboundFrames != TerminalMaxInboundQueueFrames ||
			openEff.MaxInboundBytes != TerminalMaxInboundQueueBytes ||
			openEff.MaxInboundFrameBytes != TerminalMaxInboundFrameBytes {
			t.Fatalf("unexpected attach TerminalOpenSocketEffect: %+v", openEff)
		}

		// leg2 opens -> Core must explicitly close leg1 (non-empty LegId == leg1).
		_, resOpen2 := e.HandleEvent(&corev1.Event{
			NowMs:  10_050,
			MonoMs: 1_050,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{
					StreamId: ts.streamID,
					LegId:    leg2,
					Opened:   true,
				},
			}}},
		})
		var closedLeg []byte
		for _, eff := range resOpen2.Effects {
			if cs := eff.GetTransport().GetTerminalCloseSocket(); cs != nil {
				closedLeg = cs.LegId
			}
		}
		if !bytes.Equal(closedLeg, leg1) {
			t.Fatalf("expected explicit TerminalCloseSocketEffect for old leg %q, got %q", leg1, closedLeg)
		}
		if ts.requestedLegs[string(leg1)] || !ts.requestedLegs[string(leg2)] {
			t.Fatalf("requestedLegs = %v, want only %q", ts.requestedLegs, leg2)
		}

		// Sending input after leg switch must target leg2 on TerminalRelaySendEffect.
		prevSend, ctxSend := e.BeginStep()
		e.emitCoordEffects(ctxSend, e.ensureTransportCoord().TerminalDirectInput(
			10_060, ts.streamID, 1, true, 0, []byte("env-on-leg2"), bytes.Repeat([]byte{1}, 32),
		))
		sendRes := e.EndStep(prevSend, ctxSend)
		var relaySend *corev1.TerminalRelaySendEffect
		for _, eff := range sendRes.Effects {
			if r := eff.GetTransport().GetTerminalRelaySend(); r != nil {
				relaySend = r
			}
		}
		if relaySend == nil || !bytes.Equal(relaySend.LegId, leg2) {
			t.Fatalf("expected TerminalRelaySendEffect on new leg %q, got %+v", leg2, relaySend)
		}

		// A stale/unknown leg reporting opened must be closed explicitly without switching activeLegID.
		_, resStale := e.HandleEvent(&corev1.Event{
			NowMs:  10_070,
			MonoMs: 1_070,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{
					StreamId: ts.streamID,
					LegId:    staleLeg,
					Opened:   true,
				},
			}}},
		})
		var closedStale []byte
		for _, eff := range resStale.Effects {
			if cs := eff.GetTransport().GetTerminalCloseSocket(); cs != nil {
				closedStale = cs.LegId
			}
		}
		if !bytes.Equal(closedStale, staleLeg) {
			t.Fatalf("expected stale leg %q to be explicitly closed, got %q", staleLeg, closedStale)
		}
		if !ts.requestedLegs[string(leg2)] || ts.requestedLegs[string(staleLeg)] {
			t.Fatalf("stale leg open must not alter requestedLegs, got %v", ts.requestedLegs)
		}
	})
}

func TestTerminalPipeG5_StructuredRecoveringAndReconciledStates(t *testing.T) {
	e := NewEngine()
	e.nowMs = 10_000
	ts := &activeTerminal{
		opID:             9,
		streamID:         "stream-rec",
		sessionID:        "sess-1",
		machineID:        "mac-1",
		initialLegID:     []byte("leg-rec-1"),
		initialLegOpened: true,
		openConfirmed:    true,
	}
	e.activeTerminals = map[string]*activeTerminal{"stream-rec": ts}

	// Reconnecting -> structured RECOVERING state + reason.
	prev1, ctx1 := e.BeginStep()
	e.handleTerminalCoordState(ctx1, transport.CoordTerminalState{
		StreamID: ts.streamID,
		State:    transport.TermStateReconnecting,
		Reason:   "relay_closed",
	})
	res1 := e.EndStep(prev1, ctx1)
	var st1 *corev1.TerminalStateChangedEffect
	for _, eff := range res1.Effects {
		if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
			st1 = s
		}
	}
	if st1 == nil ||
		st1.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_RECOVERING ||
		st1.Reason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_RECOVERING {
		t.Fatalf("expected structured RECOVERING state/reason, got %+v", st1)
	}

	// Duplicate reconnecting while already recovering is suppressed.
	prevDup, ctxDup := e.BeginStep()
	e.handleTerminalCoordState(ctxDup, transport.CoordTerminalState{
		StreamID: ts.streamID,
		State:    transport.TermStateReconnecting,
		Reason:   "no_leg",
	})
	if resDup := e.EndStep(prevDup, ctxDup); len(resDup.Effects) != 0 {
		t.Fatalf("duplicate reconnecting must not re-emit state effect, got %+v", resDup.Effects)
	}

	// Live after recovering -> structured RECONCILED state + reason.
	prev2, ctx2 := e.BeginStep()
	e.handleTerminalCoordState(ctx2, transport.CoordTerminalState{
		StreamID: ts.streamID,
		State:    transport.TermStateLive,
		Reason:   "reconciled",
	})
	res2 := e.EndStep(prev2, ctx2)
	var st2 *corev1.TerminalStateChangedEffect
	for _, eff := range res2.Effects {
		if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
			st2 = s
		}
	}
	if st2 == nil ||
		st2.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_RECONCILED ||
		st2.Reason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_RECONCILED {
		t.Fatalf("expected structured RECONCILED state/reason, got %+v", st2)
	}
}

func TestTerminalPipeG5_ClosedSupersededLegDoesNotPolluteLastSocketErr(t *testing.T) {
	leg1 := []byte("leg-old-00000001")
	leg2 := []byte("leg-new-00000002")

	e := NewEngine()
	e.nowMs = 10_000
	ts := &activeTerminal{
		opID:             10,
		streamID:         "stream-stale-err",
		sessionID:        "sess-1",
		machineID:        "mac-1",
		initialLegID:     bytes.Clone(leg1),
		requestedLegs:    map[string]bool{string(leg1): true},
		initialLegOpened: true,
		openConfirmed:    true,
		legTokens:        map[string]string{string(leg1): "tok-1"},
	}
	e.activeTerminals = map[string]*activeTerminal{"stream-stale-err": ts}
	_ = e.ensureTransportCoord().TerminalDirectOpen(e.nowMs, ts.streamID, ts.machineID, ts.sessionID, leg1)
	_ = e.ensureTransportCoord().TerminalDirectLeg(e.nowMs, ts.streamID, leg1, false, true, 0)

	// Core requests replacement leg2, then leg2 opens -> Core actively closes leg1.
	prev, ctx := e.BeginStep()
	e.emitTerminalAttachSocket(ctx, ts, leg2, ts.machineID, "tok-1")
	_ = e.EndStep(prev, ctx)
	_, _ = e.HandleEvent(&corev1.Event{
		NowMs:  10_020,
		MonoMs: 1_020,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
			TerminalSocket: &corev1.TerminalSocketEvent{StreamId: ts.streamID, LegId: leg2, Opened: true},
		}}},
	})

	// Superseded leg1 later reports Closed + Error -> must NOT pollute lastSocketErr!
	_, _ = e.HandleEvent(&corev1.Event{
		NowMs:  10_030,
		MonoMs: 1_030,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
			TerminalSocket: &corev1.TerminalSocketEvent{
				StreamId: ts.streamID,
				LegId:    leg1,
				Closed:   true,
				Error:    "stale-old-leg-error",
			},
		}}},
	})

	// Active leg2 closes cleanly without error -> final state must NOT carry stale-old-leg-error.
	_, resClose := e.HandleEvent(&corev1.Event{
		NowMs:  10_040,
		MonoMs: 1_040,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
			TerminalSocket: &corev1.TerminalSocketEvent{
				StreamId: ts.streamID,
				LegId:    leg2,
				Closed:   true,
			},
		}}},
	})
	var finalState *corev1.TerminalStateChangedEffect
	for _, eff := range resClose.Effects {
		if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
			finalState = s
		}
	}
	if finalState == nil || finalState.State != corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED {
		t.Fatalf("expected CLOSED state when active leg2 closes, got %+v", finalState)
	}
	if finalState.Reason == corev1.TerminalStateReason_TERMINAL_STATE_REASON_SOCKET_ERROR ||
		finalState.GetReasonText().GetLiteral() == "stale-old-leg-error" {
		t.Fatalf("superseded leg error polluted final terminal state: %+v", finalState)
	}
}

func TestTerminalPipeG5_LargeInputDirectAndRelayBackpressure(t *testing.T) {
	t.Run("input_cache_full_reason_mapping", func(t *testing.T) {
		if got := TerminalReasonFromCode("input_cache_full"); got != corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_BACKLOG {
			t.Fatalf("TerminalReasonFromCode(input_cache_full) = %v, want INPUT_BACKLOG", got)
		}
	})

	makePayload := func(n int) []byte {
		out := make([]byte, n)
		for i := range out {
			out[i] = byte((i*31 + i/257) & 0xff)
		}
		return out
	}

	sendDaemonControlAck := func(h *directSyncHarness, streamID string, ackedSeq uint64) []*corev1.Effect {
		t.Helper()
		body := linkcore.EncodeTermAck(linkcore.TermAckMsg{
			Stream:    streamID,
			Direction: linkcore.TermDirToDaemon,
			State: linkcore.TermWatermark{
				Processed:    ackedSeq,
				InputSuccess: ackedSeq,
			},
		})
		var daemonRaw [][]byte
		var handleDaemon func([]linkcore.Effect)
		handleDaemon = func(effs []linkcore.Effect) {
			for _, eff := range effs {
				switch eff := eff.(type) {
				case linkcore.SignFrame:
					sig := ed25519.Sign(h.daemon.signPriv, eff.Message)
					handleDaemon(h.daemonSec.Handle(linkcore.FrameSigned{Op: eff.Op, Signature: sig}, uint64(h.now)))
				case linkcore.TransmitFrame:
					daemonRaw = append(daemonRaw, eff.Raw)
				}
			}
		}
		handleDaemon(h.daemonSec.Handle(linkcore.QueueControl{Type: linkcore.ControlAck, Body: body}, uint64(h.now)))
		if len(daemonRaw) == 0 {
			t.Fatal("daemon failed to emit ControlAck frame")
		}
		var out []*corev1.Effect
		for _, raw := range daemonRaw {
			rawFrame := protowire.AppendBytes(protowire.AppendTag(nil, 11, protowire.BytesType), raw)
			res := h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
					StreamRawFrame: &corev1.StreamRawFrameEvent{
						LegId:          h.eng.legID,
						RawServerFrame: rawFrame,
					},
				}}},
			})
			out = append(out, h.drainCryptoEffects(res.Effects)...)
		}
		return out
	}

	for _, mode := range []string{"direct", "relay"} {
		for _, size := range []int{200 * 1024, 1024 * 1024} {
			name := mode + "_" + func() string {
				if size == 200*1024 {
					return "200KiB"
				}
				return "1MiB"
			}()
			t.Run(name, func(t *testing.T) {
				h := newDirectSyncHarness(t)
				h.connectMainAndList("s-large")
				var seed []byte
				if mode == "direct" {
					h.driveDirectHandshake()
					seed = h.ensureSessionSeed("s-large")
				} else {
					h.step(&corev1.Event{
						Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TransportConfig{
							TransportConfig: &corev1.TransportConfigEvent{Supported: false, Account: h.account, ProtocolVersion: PeerVersion},
						}}},
					})
					h.eng.cachedToken = "tok-relay"
					h.step(&corev1.Event{
						Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
							EntropyProvided: &corev1.EntropyProvided{RandomBytes: testSyncRandomBytes(transport.CoordEntropyRefillBytes)},
						}}},
					})
					recEffs := h.eng.secEngine.ApplyRecord(h.now, security.RecordUpdate{
						Direct:            true,
						PushSeq:           1,
						NetworkGeneration: 1,
						Account:           h.account,
						Domain:            h.domain[:],
						Genesis:           h.genHash[:],
						States:            h.statesRaw,
						Lease:             h.leaseRaw,
					})
					_ = h.drainCryptoEffects(recEffs)
					_ = h.drainCryptoEffects(h.eng.Run(func(ctx *StepContext) {
						h.eng.syncSecurityStateFromEngine(ctx, true)
					}).Effects)
					seed = h.ensureSessionSeed("s-large")
				}
				sec := bytes.Repeat([]byte{0x22}, 32)

				openRes := h.step(&corev1.Event{
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{
						TerminalOpen: &corev1.TerminalOpenAction{OpId: 1, SessionId: "s-large", MachineId: h.daemon.id},
					}}},
				})
				var openSock *corev1.TerminalOpenSocketEffect
				for _, eff := range openRes.Effects {
					if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
						openSock = os
					}
				}
				if openSock == nil {
					t.Fatal("expected TerminalOpenSocketEffect")
				}
				streamID := openSock.StreamId

				sockRes := h.step(&corev1.Event{
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
						TerminalSocket: &corev1.TerminalSocketEvent{StreamId: streamID, LegId: openSock.LegId, Opened: true},
					}}},
				})
				_ = h.drainCryptoEffects(sockRes.Effects)
				// Confirm OpenTerminal so direct leg attaches in direct mode.
				ts := h.eng.activeTerminals[streamID]
				if ts == nil || ts.openReqID == "" {
					t.Fatalf("expected active terminal with openReqID, got %+v", ts)
				}
				confirmRes := h.eng.Run(func(ctx *StepContext) {
					h.eng.onTerminalOpenCmdSettled(ctx, ts.openReqID, outcome.Executed, "", world.Reason{})
				})
				_ = h.drainCryptoEffects(confirmRes.Effects)

				payload := makePayload(size)
				inRes := h.step(&corev1.Event{
					Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
						TerminalInput: &corev1.TerminalInputAction{
							StreamId: streamID,
							Kind:     &corev1.TerminalInputAction_Input{Input: payload},
						},
					}}},
				})

				var received [][]byte
				var lastSeq uint64
				var directFrameCount int
				var ackRounds int
				queue := append([]*corev1.Effect(nil), inRes.Effects...)
				for round := 0; round < 2000; round++ {
					for len(queue) > 0 {
						eff := queue[0]
						queue = queue[1:]
						if st := eff.GetTransport().GetTerminalStateChanged(); st != nil {
							t.Fatalf("%s paste must NOT close/change terminal state (lastSeq=%d canSeal=%v), got %+v", name, lastSeq, h.eng.secEngine.CanSeal(h.now), st)
						}
						if ks := eff.GetSecurity().GetSecurityKeySign(); ks != nil {
							sig := ed25519.Sign(h.client.signPriv, ks.Message)
							next := h.step(&corev1.Event{
								Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{
									SecurityKeySigned: &corev1.SecurityKeySignedEvent{OpId: ks.OpId, Signature: sig},
								}}},
							})
							queue = append(queue, next.Effects...)
						} else if re := eff.GetLifecycle().GetRequestEntropy(); re != nil {
							next := h.step(&corev1.Event{
								Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
									EntropyProvided: &corev1.EntropyProvided{RandomBytes: testSyncRandomBytes(int(max(re.MinRandomBytes, 256)))},
								}}},
							})
							queue = append(queue, next.Effects...)
						} else if dc := eff.GetTransport().GetDirectDcSendMessage(); dc != nil {
							directFrameCount++
						} else if rs := eff.GetTransport().GetTerminalRelaySend(); rs != nil {
							var env v1.Envelope
							if err := proto.Unmarshal(rs.SealedEnvelope, &env); err != nil {
								t.Fatalf("unmarshal envelope: %v", err)
							}
							ct, err := security.FromProtoEnvelope(&env)
							if err != nil {
								t.Fatalf("FromProtoEnvelope: %v", err)
							}
							om, err := ct.OriginBytes()
							if err != nil {
								t.Fatalf("OriginBytes: %v", err)
							}
							if !ed25519.Verify(h.client.signPub[:], om, ct.Origin) {
								t.Fatal("Ed25519 signature verification failed")
							}
							hdr, plain, err := devicesec.OpenCipher(sec, seed, ct)
							if err != nil {
								t.Fatalf("open cipher seq=%d: %v", lastSeq+1, err)
							}
							if hdr.Purpose != devicesec.TerminalInput || hdr.Seq != lastSeq+1 {
								t.Fatalf("out-of-order/purpose mismatch: purpose=%v seq=%d want=%d", hdr.Purpose, hdr.Seq, lastSeq+1)
							}
							lastSeq = hdr.Seq
							var tf v1.TerminalFrame
							if err := proto.Unmarshal(plain, &tf); err != nil {
								t.Fatalf("unmarshal TerminalFrame: %v", err)
							}
							received = append(received, tf.GetInput())
						}
					}

					var totalGot int
					for _, b := range received {
						totalGot += len(b)
					}
					if totalGot >= len(payload) {
						break
					}
					if mode == "direct" && lastSeq > 0 {
						ackRounds++
						ackEffs := sendDaemonControlAck(h, streamID, lastSeq)
						queue = append(queue, ackEffs...)
						continue
					}
					t.Fatalf("%s stalled at %d/%d bytes (lastSeq=%d)", name, totalGot, len(payload), lastSeq)
				}

				got := bytes.Join(received, nil)
				if !bytes.Equal(got, payload) {
					t.Fatalf("%s reassembled mismatch: got %d bytes want %d bytes", name, len(got), len(payload))
				}
				if mode == "direct" {
					if directFrameCount != len(received) {
						t.Fatalf("direct mode expected %d direct DC frames, got %d", len(received), directFrameCount)
					}
					if ackRounds == 0 {
						t.Fatalf("expected backpressure ACK rounds for %s direct paste, got 0", name)
					}
				}
			})
		}
	}
}

func TestTerminalPipeG5_RecoveryClearsStaleSocketError(t *testing.T) {
	t.Run("replacement_leg_opened_clears_last_socket_err", func(t *testing.T) {
		leg1 := []byte("leg-init-0000001")
		leg2 := []byte("leg-recov-000002")

		e := NewEngine()
		e.nowMs = 10_000
		ts := &activeTerminal{
			opID:             20,
			streamID:         "stream-recov-err",
			sessionID:        "sess-1",
			machineID:        "mac-1",
			initialLegID:     bytes.Clone(leg1),
			requestedLegs:    map[string]bool{string(leg1): true},
			initialLegOpened: true,
			openConfirmed:    true,
			legTokens:        map[string]string{string(leg1): "tok-1"},
		}
		e.activeTerminals = map[string]*activeTerminal{ts.streamID: ts}
		_ = e.ensureTransportCoord().TerminalDirectOpen(e.nowMs, ts.streamID, ts.machineID, ts.sessionID, leg1)
		_ = e.ensureTransportCoord().TerminalDirectLeg(e.nowMs, ts.streamID, leg1, false, true, 0)
		// Mark direct attached so relay drop does not close the stream.
		_ = e.ensureTransportCoord().TerminalDirectLeg(e.nowMs, ts.streamID, nil, true, true, 99)

		// Active leg1 drops with a socket error -> sets lastSocketErr.
		_, _ = e.HandleEvent(&corev1.Event{
			NowMs: 10_010, MonoMs: 1_010,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{
					StreamId:       ts.streamID,
					LegId:          leg1,
					Closed:         true,
					Error:          "transient-reset",
					TransportError: true,
				},
			}}},
		})
		if ts.lastSocketErr != "transient-reset" {
			t.Fatalf("expected lastSocketErr set on active leg error, got %q", ts.lastSocketErr)
		}

		// Recovery leg2 is requested and opens -> must clear stale error.
		prev, ctx := e.BeginStep()
		e.emitTerminalAttachSocket(ctx, ts, leg2, ts.machineID, "tok-1")
		_ = e.EndStep(prev, ctx)
		_, _ = e.HandleEvent(&corev1.Event{
			NowMs: 10_020, MonoMs: 1_020,
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{StreamId: ts.streamID, LegId: leg2, Opened: true},
			}}},
		})

		// Later, stream closes cleanly (e.g. reconnect_timeout after direct+relay drop) without a new socket error.
		prevClose, ctxClose := e.BeginStep()
		e.handleTerminalCoordState(ctxClose, transport.CoordTerminalState{
			StreamID: ts.streamID,
			State:    transport.TermStateClosed,
			Reason:   "reconnect_timeout",
		})
		resClose := e.EndStep(prevClose, ctxClose)
		var finalState *corev1.TerminalStateChangedEffect
		for _, eff := range resClose.Effects {
			if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
				finalState = s
			}
		}
		if finalState == nil || finalState.Reason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED {
			t.Fatalf("expected clean DROPPED close after recovery, got %+v", finalState)
		}
		if finalState.GetReasonText().GetLiteral() == "transient-reset" {
			t.Fatalf("stale socket error leaked into close after leg recovery: %+v", finalState)
		}
	})

	t.Run("reconciled_live_clears_last_socket_transport_err", func(t *testing.T) {
		leg1 := []byte("leg-rec-00000001")
		e := NewEngine()
		e.nowMs = 20_000
		ts := &activeTerminal{
			opID:                   21,
			streamID:               "stream-rec-live",
			sessionID:              "sess-1",
			machineID:              "mac-1",
			initialLegID:           bytes.Clone(leg1),
			requestedLegs:          map[string]bool{string(leg1): true},
			initialLegOpened:       true,
			openConfirmed:          true,
			reconnecting:           true,
			lastSocketErr:          "old-eof",
			lastSocketTransportErr: true,
			legTokens:              map[string]string{string(leg1): "tok-1"},
		}
		e.activeTerminals = map[string]*activeTerminal{ts.streamID: ts}

		// Reconciled back to TermStateLive -> must clear both lastSocketErr and lastSocketTransportErr.
		prevLive, ctxLive := e.BeginStep()
		e.handleTerminalCoordState(ctxLive, transport.CoordTerminalState{
			StreamID: ts.streamID,
			State:    transport.TermStateLive,
			Reason:   "reconciled",
		})
		_ = e.EndStep(prevLive, ctxLive)

		prevClose, ctxClose := e.BeginStep()
		e.handleTerminalCoordState(ctxClose, transport.CoordTerminalState{
			StreamID: ts.streamID,
			State:    transport.TermStateClosed,
			Reason:   "relay_closed",
		})
		resClose := e.EndStep(prevClose, ctxClose)
		var finalState *corev1.TerminalStateChangedEffect
		for _, eff := range resClose.Effects {
			if s := eff.GetTransport().GetTerminalStateChanged(); s != nil {
				finalState = s
			}
		}
		if finalState == nil || finalState.Reason != corev1.TerminalStateReason_TERMINAL_STATE_REASON_DROPPED {
			t.Fatalf("expected DROPPED after RECONCILED cleared stale socket errors, got %+v", finalState)
		}
	})
}

func TestTerminalPipeG5_DirectOpenCapacityDoesNotSubmitOpenTerminal(t *testing.T) {
	h := newDirectSyncHarness(t)
	h.connectMainAndList("s-cap")
	h.driveDirectHandshake()
	h.ensureSessionSeed("s-cap")

	// Fill Coordinator to TermMaxClientStreams (8) streams.
	coord := h.eng.ensureTransportCoord()
	for i := 0; i < linkcore.TermMaxClientStreams; i++ {
		sid := "existing-stream-" + string(rune('a'+i))
		_ = coord.TerminalDirectOpen(h.now, sid, h.daemon.id, "s-cap", []byte("leg-"+sid))
	}

	// Open the 9th terminal.
	openRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{
			TerminalOpen: &corev1.TerminalOpenAction{OpId: 99, SessionId: "s-cap", MachineId: h.daemon.id},
		}}},
	})
	var openSock *corev1.TerminalOpenSocketEffect
	for _, eff := range openRes.Effects {
		if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
			openSock = os
		}
	}
	if openSock == nil {
		t.Fatal("expected TerminalOpenSocketEffect for 9th terminal")
	}

	// Initial leg opens -> TerminalDirectOpen rejects with capacity -> must NOT submit OpenTerminal RPC!
	sockRes := h.step(&corev1.Event{
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
			TerminalSocket: &corev1.TerminalSocketEvent{
				StreamId: openSock.StreamId,
				LegId:    openSock.LegId,
				Opened:   true,
			},
		}}},
	})
	var sawClosed bool
	for _, eff := range sockRes.Effects {
		if st := eff.GetTransport().GetTerminalStateChanged(); st != nil &&
			st.State == corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED &&
			st.OpenSettled && !st.OpenOk {
			sawClosed = true
		}
		if eff.GetSecurity().GetSecurityKeySign() != nil || eff.GetTransport().GetRelayRpc() != nil || eff.GetTransport().GetDirectDcSendMessage() != nil {
			t.Fatalf("capacity-rejected terminal must NOT submit OpenTerminal RPC, got %+v", eff)
		}
	}
	if !sawClosed {
		t.Fatalf("expected CLOSED OpenSettled(ok=false) effect on capacity rejection, got %+v", sockRes.Effects)
	}
	if len(h.eng.terminalOpenByReqID) != 0 {
		t.Fatalf("expected 0 leaked terminalOpenByReqID entries, got %+v", h.eng.terminalOpenByReqID)
	}
	if _, exists := h.eng.activeTerminals[openSock.StreamId]; exists {
		t.Fatalf("expected 9th terminal cleaned up from activeTerminals")
	}
}

func TestTerminalPipe_BackpressuredSendQueueUnsentDrafts(t *testing.T) {
	makePayload := func(n int, seed byte) []byte {
		out := make([]byte, n)
		for i := range out {
			out[i] = byte((int(seed)*17 + i*31 + i/257) & 0xff)
		}
		return out
	}
	sendDaemonControl := func(h *directSyncHarness, ctrlType uint64, body []byte) []*corev1.Effect {
		t.Helper()
		var daemonRaw [][]byte
		var handleDaemon func([]linkcore.Effect)
		handleDaemon = func(effs []linkcore.Effect) {
			for _, eff := range effs {
				switch eff := eff.(type) {
				case linkcore.SignFrame:
					sig := ed25519.Sign(h.daemon.signPriv, eff.Message)
					handleDaemon(h.daemonSec.Handle(linkcore.FrameSigned{Op: eff.Op, Signature: sig}, uint64(h.now)))
				case linkcore.TransmitFrame:
					daemonRaw = append(daemonRaw, eff.Raw)
				}
			}
		}
		handleDaemon(h.daemonSec.Handle(linkcore.QueueControl{Type: ctrlType, Body: body}, uint64(h.now)))
		if len(daemonRaw) == 0 {
			t.Fatalf("daemon failed to emit control type %d", ctrlType)
		}
		var out []*corev1.Effect
		for _, raw := range daemonRaw {
			rawFrame := protowire.AppendBytes(protowire.AppendTag(nil, 11, protowire.BytesType), raw)
			res := h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
					StreamRawFrame: &corev1.StreamRawFrameEvent{
						LegId:          h.eng.legID,
						RawServerFrame: rawFrame,
					},
				}}},
			})
			out = append(out, h.drainCryptoEffects(res.Effects)...)
		}
		return out
	}
	openDirectTerm := func(t *testing.T, sid string) (*directSyncHarness, string, []byte) {
		t.Helper()
		h := newDirectSyncHarness(t)
		h.connectMainAndList(sid)
		h.driveDirectHandshake()
		h.ensureSessionSeed(sid)
		openRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{
				TerminalOpen: &corev1.TerminalOpenAction{OpId: 1, SessionId: sid, MachineId: h.daemon.id},
			}}},
		})
		var openSock *corev1.TerminalOpenSocketEffect
		for _, eff := range openRes.Effects {
			if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
				openSock = os
			}
		}
		if openSock == nil {
			t.Fatal("expected TerminalOpenSocketEffect")
		}
		streamID := openSock.StreamId
		sockRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{StreamId: streamID, LegId: openSock.LegId, Opened: true},
			}}},
		})
		_ = h.drainCryptoEffects(sockRes.Effects)
		ts := h.eng.activeTerminals[streamID]
		confirmRes := h.eng.Run(func(ctx *StepContext) {
			h.eng.onTerminalOpenCmdSettled(ctx, ts.openReqID, outcome.Executed, "", world.Reason{})
		})
		_ = h.drainCryptoEffects(confirmRes.Effects)
		return h, streamID, openSock.LegId
	}
	findTermState := func(effects []*corev1.Effect, want corev1.TerminalLifecycleState) *corev1.TerminalStateChangedEffect {
		for _, eff := range effects {
			if st := eff.GetTransport().GetTerminalStateChanged(); st != nil && st.State == want {
				return st
			}
		}
		return nil
	}

	t.Run("fail_stop_confirm_rebuild_includes_not_applied_and_queued_inputs", func(t *testing.T) {
		h, streamID, _ := openDirectTerm(t, "s-unsent-failstop")
		paste := makePayload(80*1024, 1) // 10 x 8 KiB chunks: 7 fill inputCache, 3 wait in sendQueue
		tail := []byte("tail-command\n")

		res1 := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
				TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID,
					Kind:     &corev1.TerminalInputAction_Input{Input: paste},
				},
			}}},
		})
		_ = h.drainCryptoEffects(res1.Effects)
		res2 := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
				TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID,
					Kind:     &corev1.TerminalInputAction_Input{Input: tail},
				},
			}}},
		})
		_ = h.drainCryptoEffects(res2.Effects)

		ts := h.eng.activeTerminals[streamID]
		if ts == nil || !ts.waitingInputCache || len(ts.sendQueue) != 2 {
			t.Fatalf("expected backpressured sendQueue len=2, got ts=%+v", ts)
		}
		sentChunks := int(ts.nextOutSeq)
		if sentChunks < 2 || sentChunks >= 10 {
			t.Fatalf("expected partial chunks cached before backpressure, got sentChunks=%d", sentChunks)
		}

		// Daemon sends ControlStreamFailed: seqs 1..sentChunks-2 applied, seq sentChunks-1 failed, seq sentChunks NotApplied.
		failSeq := uint64(sentChunks - 1)
		notAppliedSeq := uint64(sentChunks)
		sfBody := linkcore.EncodeStreamFailed(linkcore.StreamFailedMsg{
			Stream: streamID,
			InputFailure: linkcore.TermFrameStatus{
				Seq:     failSeq,
				Outcome: linkcore.TermOutcomeInputPartialUnknown,
			},
			State: linkcore.TermFlowState{
				ToDaemon: linkcore.TermWatermark{
					Processed:      failSeq,
					InputSuccess:   failSeq - 1,
					FailedInputSeq: failSeq,
					Details: []linkcore.TermFrameStatus{
						{Seq: failSeq, Outcome: linkcore.TermOutcomeInputPartialUnknown},
						{Seq: notAppliedSeq, Outcome: linkcore.TermOutcomeNotApplied},
					},
				},
			},
		})
		failEffs := sendDaemonControl(h, linkcore.ControlStreamFailed, sfBody)
		if st := findTermState(failEffs, corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CONFIRM_INPUT); st == nil {
			t.Fatalf("expected CONFIRM_INPUT on ControlStreamFailed, got %+v", failEffs)
		}

		rebuildRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalConfirmRebuild{
				TerminalConfirmRebuild: &corev1.TerminalConfirmRebuildAction{StreamId: streamID},
			}}},
		})
		st := findTermState(rebuildRes.Effects, corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_REBUILD)
		if st == nil {
			t.Fatalf("expected REBUILD effect on TerminalConfirmRebuild, got %+v", rebuildRes.Effects)
		}
		got := bytes.Join(st.UnsentInputDrafts, nil)
		// Expected: notAppliedSeq chunk + unsealed paste tail + tail command.
		want := append(bytes.Clone(paste[(sentChunks-1)*TerminalMaxOutboundInputChunkBytes:]), tail...)
		if !bytes.Equal(got, want) {
			t.Fatalf("fail-stop UnsentInputDrafts mismatch: got %d bytes, want %d bytes (draft slices=%d)", len(got), len(want), len(st.UnsentInputDrafts))
		}
	})

	t.Run("barrier_final_confirm_rebuild_includes_unapplied_and_queued_inputs", func(t *testing.T) {
		h, streamID, legID := openDirectTerm(t, "s-unsent-barrier")
		paste := makePayload(80*1024, 2)
		tail := []byte("after-barrier\n")

		res1 := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
				TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID,
					Kind:     &corev1.TerminalInputAction_Input{Input: paste},
				},
			}}},
		})
		_ = h.drainCryptoEffects(res1.Effects)
		res2 := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
				TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID,
					Kind:     &corev1.TerminalInputAction_Input{Input: tail},
				},
			}}},
		})
		_ = h.drainCryptoEffects(res2.Effects)

		ts := h.eng.activeTerminals[streamID]
		sentChunks := int(ts.nextOutSeq)
		if ts == nil || !ts.waitingInputCache || sentChunks < 2 {
			t.Fatalf("expected backpressured sendQueue, got ts=%+v", ts)
		}

		// Drop relay leg while direct is up (keeps sendQueue backpressured without degrading to pure relay).
		_ = h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{StreamId: streamID, LegId: legID, Closed: true},
			}}},
		})
		// Advance past frame deadline (60s), then drop direct PC -> enters 15s full-disconnect recovery.
		h.now += CommandTTLMs + 1_000
		_ = h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcClosed{
				DirectPcClosed: &corev1.DirectPcClosedEvent{PcId: h.readPCID, Reason: "net-drop"},
			}}},
		})
		// Advance 2s (within 15s reconnect_timeout) and establish a fresh direct round.
		h.now += 2_000
		h.daemonSec = nil
		h.step(&corev1.Event{
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
				NetworkChanged: &corev1.NetworkChangedEvent{Signature: "wifi-barrier", Available: true},
			}}},
		})
		h.driveDirectHandshake()

		var queryMsg linkcore.InputStatusMsg
		var barrierMsg linkcore.BarrierMsg
		extractDaemonControls := func(effs []*corev1.Effect) {
			for _, eff := range h.drainCryptoEffects(effs) {
				sig := eff.GetTransport().GetDirectSignalSend()
				if sig == nil {
					continue
				}
				var pf v1.PeerFrame
				if err := proto.Unmarshal(sig.RawPeerFrame, &pf); err != nil {
					t.Fatalf("unmarshal RawPeerFrame: %v", err)
				}
				dpf := pf.GetDirectedPeerFrame()
				if dpf == nil {
					continue
				}
				raw := peerwire.PB(
					peerwire.B(1, []byte(h.client.id)),
					peerwire.B(2, dpf.ToDevice),
					peerwire.U(3, uint64(dpf.FrameClass)),
					peerwire.B(4, dpf.FrameId),
					peerwire.B(5, dpf.Sealed),
				)
				for _, de := range h.daemonSec.Handle(linkcore.FrameReceived{Raw: raw}, uint64(h.now)) {
					if hc, ok := de.(linkcore.HandleControl); ok {
						switch hc.Frame.Type {
						case linkcore.ControlInputStatus:
							if q, err := linkcore.DecodeInputStatus(hc.Frame.Payload); err == nil {
								queryMsg = q
							}
						case linkcore.ControlBarrier:
							if b, err := linkcore.DecodeBarrier(hc.Frame.Payload); err == nil {
								barrierMsg = b
							}
						}
					}
				}
			}
		}

		// Advance 3.5s so query retry emits a fresh ControlInputStatus we capture directly.
		h.now += 3_500
		qRes := h.eng.Run(func(ctx *StepContext) {
			h.eng.emitCoordEffects(ctx, h.eng.ensureTransportCoord().OnSessionTimer(h.now))
		})
		extractDaemonControls(qRes.Effects)
		if len(queryMsg.QueryID) == 0 {
			t.Fatalf("expected Coordinator to emit ControlInputStatus, got effects=%+v", qRes.Effects)
		}

		appliedSeq := uint64(sentChunks - 1)
		statusRep := linkcore.EncodeInputStatusReply(linkcore.InputStatusReplyMsg{
			Stream:        streamID,
			QueryID:       queryMsg.QueryID,
			Available:     true,
			SnapshotToken: bytes.Repeat([]byte{0x55}, 32),
			Complete:      true,
			State: linkcore.TermFlowState{
				ToDaemon: linkcore.TermWatermark{
					Processed:    appliedSeq,
					InputSuccess: appliedSeq,
				},
			},
		})
		barEffs := sendDaemonControl(h, linkcore.ControlInputStatusReply, statusRep)
		extractDaemonControls(barEffs)
		if len(barrierMsg.BarrierID) == 0 {
			t.Fatalf("expected Coordinator to emit ControlBarrier on expired unconfirmed input, got effects=%+v", barEffs)
		}

		// Daemon replies ControlBarrierReply(Final=true) -> emits CONFIRM_RESTART (barrier_final).
		barRep := linkcore.EncodeBarrierReply(linkcore.BarrierReplyMsg{
			Stream:    streamID,
			BarrierID: barrierMsg.BarrierID,
			Final:     true,
			Accepted:  true,
			State: linkcore.TermFlowState{
				ToDaemon: linkcore.TermWatermark{
					Processed:    appliedSeq,
					InputSuccess: appliedSeq,
				},
			},
		})
		finalEffs := sendDaemonControl(h, linkcore.ControlBarrierReply, barRep)
		if st := findTermState(finalEffs, corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CONFIRM_RESTART); st == nil {
			t.Fatalf("expected CONFIRM_RESTART on barrier_final, got %+v", finalEffs)
		}

		rebuildRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalConfirmRebuild{
				TerminalConfirmRebuild: &corev1.TerminalConfirmRebuildAction{StreamId: streamID},
			}}},
		})
		st := findTermState(rebuildRes.Effects, corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_REBUILD)
		if st == nil {
			t.Fatalf("expected REBUILD effect on TerminalConfirmRebuild, got %+v", rebuildRes.Effects)
		}
		got := bytes.Join(st.UnsentInputDrafts, nil)
		want := append(bytes.Clone(paste[(sentChunks-1)*TerminalMaxOutboundInputChunkBytes:]), tail...)
		if !bytes.Equal(got, want) {
			t.Fatalf("barrier_final UnsentInputDrafts mismatch: got %d bytes, want %d bytes (draft slices=%d)", len(got), len(want), len(st.UnsentInputDrafts))
		}
	})

	t.Run("reconnect_timeout_includes_queued_sendqueue_inputs", func(t *testing.T) {
		h, streamID, legID := openDirectTerm(t, "s-unsent-timeout")
		paste := makePayload(80*1024, 3)
		tail := []byte("queued-before-timeout\n")

		res1 := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
				TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID,
					Kind:     &corev1.TerminalInputAction_Input{Input: paste},
				},
			}}},
		})
		_ = h.drainCryptoEffects(res1.Effects)
		res2 := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
				TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID,
					Kind:     &corev1.TerminalInputAction_Input{Input: tail},
				},
			}}},
		})
		_ = h.drainCryptoEffects(res2.Effects)

		ts := h.eng.activeTerminals[streamID]
		sentChunks := int(ts.nextOutSeq)
		if ts == nil || !ts.waitingInputCache || sentChunks < 2 {
			t.Fatalf("expected backpressured sendQueue, got ts=%+v", ts)
		}

		// Drop direct PC first, then drop relay leg -> stream enters full-disconnect recovery window (15s).
		_ = h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcClosed{
				DirectPcClosed: &corev1.DirectPcClosedEvent{PcId: h.readPCID, Reason: "net-lost"},
			}}},
		})
		dropRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{StreamId: streamID, LegId: legID, Closed: true},
			}}},
		})
		if st := findTermState(dropRes.Effects, corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_RECOVERING); st == nil {
			t.Fatalf("expected RECOVERING on full disconnect, got %+v", dropRes.Effects)
		}

		// Advance clock past 15s termDisconnectTimeoutMs and fire TIMER_KIND_DIRECT_SESSION.
		h.now += 16_000
		var closeEff *corev1.TerminalStateChangedEffect
		for tk, entry := range h.eng.timers {
			if tk.kind == corev1.TimerKind_TIMER_KIND_DIRECT_SESSION {
				tRes := h.step(&corev1.Event{
					Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
						TimerFired: &corev1.TimerFiredEvent{TimerId: entry.id, Kind: entry.kind, Key: entry.key},
					}}},
				})
				if st := findTermState(tRes.Effects, corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED); st != nil {
					closeEff = st
				}
				break
			}
		}
		if closeEff == nil {
			t.Fatal("expected CLOSED(reconnect_timeout) effect")
		}
		got := bytes.Join(closeEff.UnsentInputDrafts, nil)
		// Unsealed sendQueue tail ONLY (in-flight inputCache chunks are unknown on reconnect_timeout).
		want := append(bytes.Clone(paste[sentChunks*TerminalMaxOutboundInputChunkBytes:]), tail...)
		if !bytes.Equal(got, want) {
			t.Fatalf("reconnect_timeout UnsentInputDrafts mismatch: got %d bytes, want %d bytes (draft slices=%d)", len(got), len(want), len(closeEff.UnsentInputDrafts))
		}
	})

	t.Run("in_flight_seal_unwound_into_unsent_drafts_when_fail_stop_arrives_mid_seal", func(t *testing.T) {
		h, streamID, _ := openDirectTerm(t, "s-unsent-inflight")
		// Switch to async crypto (like Web >16KiB / async seal) so SealEnvelope stays in flight.
		h.step(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
				SecurityConfig: &corev1.SecurityConfigEvent{
					Account:      h.account,
					DeviceId:     h.client.id,
					InlineCrypto: false,
				},
			}}},
		})
		// Queue a 12 KiB input: chunk 1 (8 KiB) starts sealing asynchronously; chunk 2 (4 KiB) waits in sendQueue.
		payload := makePayload(12*1024, 9)
		res := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
				TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID,
					Kind:     &corev1.TerminalInputAction_Input{Input: payload},
				},
			}}},
		})
		ts := h.eng.activeTerminals[streamID]
		if ts == nil || !ts.sendInFlight || ts.inFlightSendOp == nil {
			t.Fatalf("expected in-flight async seal op, got ts=%+v", ts)
		}
		// Before CryptoBatchResult arrives, fail-stop hits the stream (e.g. daemon reports pure-relay fail-stop).
		confirmEffs := h.eng.Run(func(ctx *StepContext) {
			h.eng.handleTerminalCoordState(ctx, transport.CoordTerminalState{
				StreamID:          streamID,
				State:             transport.TermStateFailStop,
				Reason:            "input_fail_stop",
				NeedsConfirmation: true,
			})
		})
		if st := findTermState(confirmEffs.Effects, corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CONFIRM_INPUT); st == nil {
			t.Fatalf("expected CONFIRM_INPUT, got %+v", confirmEffs.Effects)
		}
		// Now let the pending async CryptoBatch finish while needsConfirm=true -> must requeue, NOT drop!
		_ = h.drainCryptoEffects(res.Effects)

		rebuildRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalConfirmRebuild{
				TerminalConfirmRebuild: &corev1.TerminalConfirmRebuildAction{StreamId: streamID},
			}}},
		})
		st := findTermState(rebuildRes.Effects, corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_REBUILD)
		if st == nil {
			t.Fatalf("expected REBUILD effect, got %+v", rebuildRes.Effects)
		}
		got := bytes.Join(st.UnsentInputDrafts, nil)
		if !bytes.Equal(got, payload) {
			t.Fatalf("in-flight mid-seal UnsentInputDrafts mismatch: got %d bytes, want full %d bytes", len(got), len(payload))
		}
	})
}

func TestTerminalPipe_ResizeAndHistoryCoalescedDuringBackpressure(t *testing.T) {
	openDirectTerm := func(t *testing.T, sid string) (*directSyncHarness, string, []byte) {
		t.Helper()
		h := newDirectSyncHarness(t)
		h.connectMainAndList(sid)
		h.driveDirectHandshake()
		seed := h.ensureSessionSeed(sid)
		openRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{
				TerminalOpen: &corev1.TerminalOpenAction{OpId: 1, SessionId: sid, MachineId: h.daemon.id},
			}}},
		})
		var openSock *corev1.TerminalOpenSocketEffect
		for _, eff := range openRes.Effects {
			if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
				openSock = os
			}
		}
		if openSock == nil {
			t.Fatal("expected TerminalOpenSocketEffect")
		}
		streamID := openSock.StreamId
		sockRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{StreamId: streamID, LegId: openSock.LegId, Opened: true},
			}}},
		})
		_ = h.drainCryptoEffects(sockRes.Effects)
		ts := h.eng.activeTerminals[streamID]
		confirmRes := h.eng.Run(func(ctx *StepContext) {
			h.eng.onTerminalOpenCmdSettled(ctx, ts.openReqID, outcome.Executed, "", world.Reason{})
		})
		_ = h.drainCryptoEffects(confirmRes.Effects)
		return h, streamID, seed
	}

	decodeSentFrames := func(t *testing.T, h *directSyncHarness, seed []byte, effs []*corev1.Effect) []*v1.TerminalFrame {
		t.Helper()
		sec := bytes.Repeat([]byte{0x22}, 32)
		var out []*v1.TerminalFrame
		for _, eff := range effs {
			relay := eff.GetTransport().GetTerminalRelaySend()
			if relay == nil {
				continue
			}
			var env v1.Envelope
			if err := proto.Unmarshal(relay.SealedEnvelope, &env); err != nil {
				t.Fatalf("unmarshal envelope: %v", err)
			}
			ct, err := security.FromProtoEnvelope(&env)
			if err != nil {
				t.Fatalf("FromProtoEnvelope: %v", err)
			}
			_, plain, err := devicesec.OpenCipher(sec, seed, ct)
			if err != nil {
				t.Fatalf("OpenCipher: %v", err)
			}
			var tf v1.TerminalFrame
			if err := proto.Unmarshal(plain, &tf); err != nil {
				t.Fatalf("unmarshal TerminalFrame: %v", err)
			}
			out = append(out, &tf)
		}
		return out
	}

	t.Run("resize_coalesces_under_backpressure_and_exempt_from_64_action_cap", func(t *testing.T) {
		h, streamID, seed := openDirectTerm(t, "s-resize-coalesce")
		// Switch to async crypto so the first input seal stays in flight while resizes & inputs pile up.
		h.step(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
				SecurityConfig: &corev1.SecurityConfigEvent{
					Account:      h.account,
					DeviceId:     h.client.id,
					InlineCrypto: false,
				},
			}}},
		})

		// Queue 64 Input actions (exact TerminalMaxOutboundQueueFrames cap); first stays sealing asynchronously.
		var pendingCrypto []*corev1.Effect
		for i := 0; i < TerminalMaxOutboundQueueFrames; i++ {
			r := h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
					TerminalInput: &corev1.TerminalInputAction{
						StreamId: streamID,
						Kind:     &corev1.TerminalInputAction_Input{Input: []byte{byte('a' + (i % 26))}},
					},
				}}},
			})
			pendingCrypto = append(pendingCrypto, r.Effects...)
		}

		// Now fire 80 rapid Resize actions while sendQueue already has 64 Input actions!
		// Must NOT fail with INPUT_BACKLOG and must coalesce to the latest Resize (Cols=159, Rows=103).
		for i := 0; i < 80; i++ {
			r := h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
					TerminalInput: &corev1.TerminalInputAction{
						StreamId: streamID,
						Kind: &corev1.TerminalInputAction_Resize{Resize: &corev1.TerminalResizeInput{
							Cols: int32(80 + i),
							Rows: int32(24 + i),
							Fit:  i%2 == 1,
						}},
					},
				}}},
			})
			for _, eff := range r.Effects {
				if st := eff.GetTransport().GetTerminalStateChanged(); st != nil && st.State == corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED {
					t.Fatalf("resize #%d falsely closed terminal: %+v", i, st)
				}
			}
		}

		// Drain all queued crypto seals.
		allEffs := h.drainCryptoEffects(pendingCrypto)
		frames := decodeSentFrames(t, h, seed, allEffs)
		var inputCount int
		var resizes []*v1.TerminalResize
		for _, tf := range frames {
			switch k := tf.Kind.(type) {
			case *v1.TerminalFrame_Input:
				inputCount++
			case *v1.TerminalFrame_Resize:
				resizes = append(resizes, k.Resize)
			}
		}
		if inputCount != TerminalMaxOutboundQueueFrames {
			t.Fatalf("expected %d input frames delivered, got %d", TerminalMaxOutboundQueueFrames, inputCount)
		}
		if len(resizes) != 1 {
			t.Fatalf("expected 80 rapid resizes to coalesce to 1 latest frame, got %d (%+v)", len(resizes), resizes)
		}
		if resizes[0].Cols != 159 || resizes[0].Rows != 103 || !resizes[0].Fit {
			t.Fatalf("expected latest resize {159, 103, true}, got %+v", resizes[0])
		}
	})

	t.Run("history_coalesces_to_latest_and_exempt_from_64_action_cap", func(t *testing.T) {
		h, streamID, seed := openDirectTerm(t, "s-history-coalesce")
		h.step(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
				SecurityConfig: &corev1.SecurityConfigEvent{
					Account:      h.account,
					DeviceId:     h.client.id,
					InlineCrypto: false,
				},
			}}},
		})

		var pendingCrypto []*corev1.Effect
		for i := 0; i < TerminalMaxOutboundQueueFrames; i++ {
			r := h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
					TerminalInput: &corev1.TerminalInputAction{
						StreamId: streamID,
						Kind:     &corev1.TerminalInputAction_Input{Input: []byte("x")},
					},
				}}},
			})
			pendingCrypto = append(pendingCrypto, r.Effects...)
		}

		// Queue 10 HistoryRequests (e.g. timeouts/retries) while sendQueue already holds 64 Inputs.
		for i := 0; i < 10; i++ {
			id := string(rune('a' + i))
			r := h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
					TerminalInput: &corev1.TerminalInputAction{
						StreamId: streamID,
						Kind: &corev1.TerminalInputAction_History{History: &corev1.TerminalHistoryInput{
							RequestId: "hr-" + id,
							Cursor:    "cur-" + id,
						}},
					},
				}}},
			})
			for _, eff := range r.Effects {
				if st := eff.GetTransport().GetTerminalStateChanged(); st != nil && st.State == corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED {
					t.Fatalf("history #%d falsely closed terminal: %+v", i, st)
				}
			}
		}

		allEffs := h.drainCryptoEffects(pendingCrypto)
		frames := decodeSentFrames(t, h, seed, allEffs)
		var histories []*v1.TerminalHistoryRequest
		for _, tf := range frames {
			if hr := tf.GetHistoryRequest(); hr != nil {
				histories = append(histories, hr)
			}
		}
		if len(histories) != 1 || histories[0].RequestId != "hr-j" || histories[0].Cursor != "cur-j" {
			t.Fatalf("expected 10 queued history requests to coalesce to latest hr-j/cur-j, got %+v", histories)
		}
	})

	t.Run("resize_and_history_coalesce_when_input_cache_and_non_input_reserve_are_full", func(t *testing.T) {
		h, streamID, seed := openDirectTerm(t, "s-reserve-backpressure")
		// Fill linkcore's 64 KiB inputCache with an 80 KiB paste -> waitingInputCache=true.
		paste := make([]byte, 80*1024)
		for i := range paste {
			paste[i] = byte('A' + (i % 26))
		}
		res := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
				TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID,
					Kind:     &corev1.TerminalInputAction_Input{Input: paste},
				},
			}}},
		})
		_ = h.drainCryptoEffects(res.Effects)
		ts := h.eng.activeTerminals[streamID]
		if ts == nil || !ts.waitingInputCache {
			t.Fatalf("expected inputCache backpressure, got ts=%+v", ts)
		}

		// Fire 80 resizes while inputCache is full: the first ~16 fill linkcore's 16 KiB non-input reserve,
		// and all subsequent resizes must coalesce cleanly in pendingResize without triggering INPUT_BACKLOG.
		var immediateEffs []*corev1.Effect
		for i := 0; i < 80; i++ {
			r := h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
					TerminalInput: &corev1.TerminalInputAction{
						StreamId: streamID,
						Kind: &corev1.TerminalInputAction_Resize{Resize: &corev1.TerminalResizeInput{
							Cols: int32(100 + i),
							Rows: int32(30 + i),
						}},
					},
				}}},
			})
			drained := h.drainCryptoEffects(r.Effects)
			for _, eff := range drained {
				if st := eff.GetTransport().GetTerminalStateChanged(); st != nil && st.State == corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED {
					t.Fatalf("resize #%d under inputCache+reserve backpressure falsely closed terminal: %+v", i, st)
				}
			}
			immediateEffs = append(immediateEffs, drained...)
		}
		if ts.pendingResize == nil {
			t.Fatal("expected latest resize retained in pendingResize once non-input reserve filled")
		}
		// Ack all cached frames from daemon -> releases inputCache + reserve, flushing paste tail and the single coalesced latest resize!
		ackSeq := ts.nextOutSeq
		body := linkcore.EncodeTermAck(linkcore.TermAckMsg{
			Stream:    streamID,
			Direction: linkcore.TermDirToDaemon,
			State:     linkcore.TermWatermark{Processed: ackSeq, InputSuccess: ackSeq},
		})
		var daemonRaw [][]byte
		var handleDaemon func([]linkcore.Effect)
		handleDaemon = func(effs []linkcore.Effect) {
			for _, eff := range effs {
				switch eff := eff.(type) {
				case linkcore.SignFrame:
					sig := ed25519.Sign(h.daemon.signPriv, eff.Message)
					handleDaemon(h.daemonSec.Handle(linkcore.FrameSigned{Op: eff.Op, Signature: sig}, uint64(h.now)))
				case linkcore.TransmitFrame:
					daemonRaw = append(daemonRaw, eff.Raw)
				}
			}
		}
		handleDaemon(h.daemonSec.Handle(linkcore.QueueControl{Type: linkcore.ControlAck, Body: body}, uint64(h.now)))
		var postAckEffs []*corev1.Effect
		for _, raw := range daemonRaw {
			rawFrame := protowire.AppendBytes(protowire.AppendTag(nil, 11, protowire.BytesType), raw)
			ackRes := h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
					StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: h.eng.legID, RawServerFrame: rawFrame},
				}}},
			})
			postAckEffs = append(postAckEffs, h.drainCryptoEffects(ackRes.Effects)...)
		}
		postFrames := decodeSentFrames(t, h, seed, postAckEffs)
		var postResizes []*v1.TerminalResize
		for _, tf := range postFrames {
			if rz := tf.GetResize(); rz != nil {
				postResizes = append(postResizes, rz)
			}
		}
		if len(postResizes) != 1 || postResizes[0].Cols != 179 || postResizes[0].Rows != 109 {
			t.Fatalf("expected exactly 1 coalesced latest resize {179,109} after ACK, got %+v", postResizes)
		}
		_ = immediateEffs
	})
}

func TestTerminalPipe_ConfirmStateCapturesInputsOnceAndFailsDroppedHistory(t *testing.T) {
	openDirectTerm := func(t *testing.T, sid, termID string) (*directSyncHarness, string) {
		t.Helper()
		h := newDirectSyncHarness(t)
		h.connectMainAndList(sid)
		h.driveDirectHandshake()
		h.ensureSessionSeed(sid)
		openRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{
				TerminalOpen: &corev1.TerminalOpenAction{OpId: 1, SessionId: sid, MachineId: h.daemon.id, TerminalId: termID},
			}}},
		})
		var openSock *corev1.TerminalOpenSocketEffect
		for _, eff := range openRes.Effects {
			if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
				openSock = os
			}
		}
		if openSock == nil {
			t.Fatal("expected TerminalOpenSocketEffect")
		}
		streamID := openSock.StreamId
		sockRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{StreamId: streamID, LegId: openSock.LegId, Opened: true},
			}}},
		})
		_ = h.drainCryptoEffects(sockRes.Effects)
		ts := h.eng.activeTerminals[streamID]
		confirmRes := h.eng.Run(func(ctx *StepContext) {
			h.eng.onTerminalOpenCmdSettled(ctx, ts.openReqID, outcome.Executed, "", world.Reason{})
		})
		_ = h.drainCryptoEffects(confirmRes.Effects)
		return h, streamID
	}

	t.Run("inputs_during_confirm_captured_in_drafts_without_repeating_state_effect", func(t *testing.T) {
		h, streamID := openDirectTerm(t, "s-confirm-drafts", "tid-confirm-drafts")
		// Enter CONFIRM_INPUT once.
		enterRes := h.eng.Run(func(ctx *StepContext) {
			h.eng.handleTerminalCoordState(ctx, transport.CoordTerminalState{
				StreamID:          streamID,
				State:             transport.TermStateFailStop,
				Reason:            "input_fail_stop",
				NeedsConfirmation: true,
			})
		})
		confirmCount := 0
		for _, eff := range enterRes.Effects {
			if st := eff.GetTransport().GetTerminalStateChanged(); st != nil && st.State == corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CONFIRM_INPUT {
				confirmCount++
			}
		}
		if confirmCount != 1 {
			t.Fatalf("expected exactly 1 CONFIRM_INPUT effect on entry, got %d", confirmCount)
		}

		// Type 5 characters while in confirm state: must NOT re-emit TerminalStateChangedEffect,
		// and all characters must be retained in order as unsent drafts.
		for _, ch := range []string{"h", "e", "l", "l", "o"} {
			r := h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
					TerminalInput: &corev1.TerminalInputAction{
						StreamId: streamID,
						Kind:     &corev1.TerminalInputAction_Input{Input: []byte(ch)},
					},
				}}},
			})
			for _, eff := range r.Effects {
				if st := eff.GetTransport().GetTerminalStateChanged(); st != nil {
					t.Fatalf("unexpected repeated TerminalStateChangedEffect on confirm-state input %q: %+v", ch, st)
				}
			}
		}

		rebuildRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalConfirmRebuild{
				TerminalConfirmRebuild: &corev1.TerminalConfirmRebuildAction{StreamId: streamID},
			}}},
		})
		var rebuildEff *corev1.TerminalStateChangedEffect
		for _, eff := range rebuildRes.Effects {
			if st := eff.GetTransport().GetTerminalStateChanged(); st != nil && st.State == corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_REBUILD {
				rebuildEff = st
			}
		}
		if rebuildEff == nil {
			t.Fatalf("expected REBUILD effect, got %+v", rebuildRes.Effects)
		}
		if got := string(bytes.Join(rebuildEff.UnsentInputDrafts, nil)); got != "hello" {
			t.Fatalf("confirm-state inputs lost from drafts: got %q, want %q", got, "hello")
		}
	})

	t.Run("history_dropped_in_confirm_state_emits_failed_page_immediately", func(t *testing.T) {
		h, streamID := openDirectTerm(t, "s-confirm-history", "tid-confirm-history")
		// Fill input cache + non-input reserve? Simpler: switch to async crypto so a history request sits in pendingHistory.
		h.step(&corev1.Event{
			Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityConfig{
				SecurityConfig: &corev1.SecurityConfigEvent{
					Account:      h.account,
					DeviceId:     h.client.id,
					InlineCrypto: false,
				},
			}}},
		})
		// Start an input seal so sendInFlight=true, then queue a history request in pendingHistory.
		_ = h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
				TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID,
					Kind:     &corev1.TerminalInputAction_Input{Input: []byte("abc")},
				},
			}}},
		})
		_ = h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
				TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID,
					Kind: &corev1.TerminalInputAction_History{History: &corev1.TerminalHistoryInput{
						RequestId: "req-queued",
						Cursor:    "c1",
					}},
				},
			}}},
		})

		// Entering CONFIRM_INPUT must immediately fail the queued pendingHistory request.
		enterRes := h.eng.Run(func(ctx *StepContext) {
			h.eng.handleTerminalCoordState(ctx, transport.CoordTerminalState{
				StreamID:          streamID,
				State:             transport.TermStateFailStop,
				Reason:            "input_fail_stop",
				NeedsConfirmation: true,
			})
		})
		foundQueued := false
		for _, p := range enterRes.DeliveredTermHistoryPages {
			if p.TerminalID == "tid-confirm-history" && p.Page != nil && p.Page.RequestId == "req-queued" && p.Page.ErrorCode == v1.TerminalHistoryErrorCode_TERMINAL_HISTORY_ERROR_CODE_FAILED {
				foundQueued = true
			}
		}
		if !foundQueued {
			t.Fatalf("expected queued history request req-queued to fail immediately on CONFIRM_INPUT, got %+v", enterRes.DeliveredTermHistoryPages)
		}

		// A new history request arriving while already in confirm state must also fail immediately.
		histRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
				TerminalInput: &corev1.TerminalInputAction{
					StreamId: streamID,
					Kind: &corev1.TerminalInputAction_History{History: &corev1.TerminalHistoryInput{
						RequestId: "req-during-confirm",
						Cursor:    "",
					}},
				},
			}}},
		})
		foundDuring := false
		for _, p := range histRes.DeliveredTermHistoryPages {
			if p.TerminalID == "tid-confirm-history" && p.Page != nil && p.Page.RequestId == "req-during-confirm" && p.Page.ErrorCode == v1.TerminalHistoryErrorCode_TERMINAL_HISTORY_ERROR_CODE_FAILED {
				foundDuring = true
			}
		}
		if !foundDuring {
			t.Fatalf("expected confirm-state history request req-during-confirm to fail immediately, got %+v", histRes.DeliveredTermHistoryPages)
		}
	})
}

func TestTerminalPipe_CachedInputPlainPrunedSynchronouslyOnEviction(t *testing.T) {
	openDirectTerm := func(t *testing.T, sid string) (*directSyncHarness, string, []byte) {
		t.Helper()
		h := newDirectSyncHarness(t)
		h.connectMainAndList(sid)
		h.driveDirectHandshake()
		h.ensureSessionSeed(sid)
		openRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalOpen{
				TerminalOpen: &corev1.TerminalOpenAction{OpId: 1, SessionId: sid, MachineId: h.daemon.id},
			}}},
		})
		var openSock *corev1.TerminalOpenSocketEffect
		for _, eff := range openRes.Effects {
			if os := eff.GetTransport().GetTerminalOpenSocket(); os != nil {
				openSock = os
			}
		}
		if openSock == nil {
			t.Fatal("expected TerminalOpenSocketEffect")
		}
		streamID := openSock.StreamId
		sockRes := h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalSocket{
				TerminalSocket: &corev1.TerminalSocketEvent{StreamId: streamID, LegId: openSock.LegId, Opened: true},
			}}},
		})
		_ = h.drainCryptoEffects(sockRes.Effects)
		ts := h.eng.activeTerminals[streamID]
		confirmRes := h.eng.Run(func(ctx *StepContext) {
			h.eng.onTerminalOpenCmdSettled(ctx, ts.openReqID, outcome.Executed, "", world.Reason{})
		})
		_ = h.drainCryptoEffects(confirmRes.Effects)
		return h, streamID, openSock.LegId
	}

	sendDaemonControl := func(h *directSyncHarness, ctrlType uint64, body []byte) {
		var daemonRaw [][]byte
		var handleDaemon func([]linkcore.Effect)
		handleDaemon = func(effs []linkcore.Effect) {
			for _, eff := range effs {
				switch eff := eff.(type) {
				case linkcore.SignFrame:
					sig := ed25519.Sign(h.daemon.signPriv, eff.Message)
					handleDaemon(h.daemonSec.Handle(linkcore.FrameSigned{Op: eff.Op, Signature: sig}, uint64(h.now)))
				case linkcore.TransmitFrame:
					daemonRaw = append(daemonRaw, eff.Raw)
				}
			}
		}
		handleDaemon(h.daemonSec.Handle(linkcore.QueueControl{Type: ctrlType, Body: body}, uint64(h.now)))
		for _, raw := range daemonRaw {
			rawFrame := protowire.AppendBytes(protowire.AppendTag(nil, 11, protowire.BytesType), raw)
			res := h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamRawFrame{
					StreamRawFrame: &corev1.StreamRawFrameEvent{LegId: h.eng.legID, RawServerFrame: rawFrame},
				}}},
			})
			_ = h.drainCryptoEffects(res.Effects)
		}
	}

	sendInputs := func(h *directSyncHarness, streamID string, items ...[]byte) {
		for _, b := range items {
			res := h.step(&corev1.Event{
				Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_TerminalInput{
					TerminalInput: &corev1.TerminalInputAction{
						StreamId: streamID,
						Kind:     &corev1.TerminalInputAction_Input{Input: b},
					},
				}}},
			})
			_ = h.drainCryptoEffects(res.Effects)
		}
	}

	t.Run("fail_stop_ack_prunes_and_zeroes_applied_plaintext_immediately", func(t *testing.T) {
		h, streamID, _ := openDirectTerm(t, "s-prune-failstop-ack")
		sendInputs(h, streamID, []byte("secret-password\n"), []byte("next-cmd\n"))
		ts := h.eng.activeTerminals[streamID]
		seq1Ref := ts.cachedInputPlain[1]
		if len(seq1Ref) == 0 || len(ts.cachedInputPlain) != 2 {
			t.Fatalf("expected 2 cached plaintexts before ack, got %d", len(ts.cachedInputPlain))
		}
		ackBody := linkcore.EncodeTermAck(linkcore.TermAckMsg{
			Stream:    streamID,
			Direction: linkcore.TermDirToDaemon,
			State: linkcore.TermWatermark{
				Processed:      2,
				InputSuccess:   1,
				FailedInputSeq: 2,
				Details: []linkcore.TermFrameStatus{
					{Seq: 2, Outcome: linkcore.TermOutcomeInputPartialUnknown},
				},
			},
		})
		sendDaemonControl(h, linkcore.ControlAck, ackBody)
		if _, still := ts.cachedInputPlain[1]; still {
			t.Fatal("applied seq=1 plaintext must be pruned immediately on fail-stop ControlAck")
		}
		for _, b := range seq1Ref {
			if b != 0 {
				t.Fatalf("expected evicted plaintext buffer to be zeroed, found non-zero byte %x", b)
			}
		}
	})

	t.Run("stream_failed_prunes_applied_plaintext_immediately", func(t *testing.T) {
		h, streamID, _ := openDirectTerm(t, "s-prune-streamfailed")
		sendInputs(h, streamID, []byte("secret-token\n"), []byte("fail-cmd\n"))
		ts := h.eng.activeTerminals[streamID]
		if len(ts.cachedInputPlain) != 2 {
			t.Fatalf("expected 2 cached plaintexts, got %d", len(ts.cachedInputPlain))
		}
		sfBody := linkcore.EncodeStreamFailed(linkcore.StreamFailedMsg{
			Stream: streamID,
			InputFailure: linkcore.TermFrameStatus{
				Seq:     2,
				Outcome: linkcore.TermOutcomeInputPartialUnknown,
			},
			State: linkcore.TermFlowState{
				ToDaemon: linkcore.TermWatermark{
					Processed:      2,
					InputSuccess:   1,
					FailedInputSeq: 2,
				},
			},
		})
		sendDaemonControl(h, linkcore.ControlStreamFailed, sfBody)
		if _, still := ts.cachedInputPlain[1]; still {
			t.Fatal("applied seq=1 plaintext must be pruned immediately on ControlStreamFailed")
		}
	})

	t.Run("pure_relay_fallback_clear_input_cache_prunes_all_plaintexts_immediately", func(t *testing.T) {
		h, streamID, _ := openDirectTerm(t, "s-prune-purerelay")
		// Fill ~56 KiB of 64 KiB cache while direct is up.
		chunk := bytes.Repeat([]byte("P"), 8*1024)
		for i := 0; i < 7; i++ {
			sendInputs(h, streamID, chunk)
		}
		ts := h.eng.activeTerminals[streamID]
		if len(ts.cachedInputPlain) != 7 {
			t.Fatalf("expected 7 cached plaintexts, got %d", len(ts.cachedInputPlain))
		}
		// Drop direct PC while relay stays open; sending one more 8 KiB chunk hits ClearInputCache() -> pure relay!
		_ = h.step(&corev1.Event{
			Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_DirectPcClosed{
				DirectPcClosed: &corev1.DirectPcClosedEvent{PcId: h.readPCID, Reason: "direct-lost"},
			}}},
		})
		sendInputs(h, streamID, chunk)
		if len(ts.cachedInputPlain) != 0 {
			t.Fatalf("expected cachedInputPlain pruned to 0 on pure-relay ClearInputCache, got %d entries", len(ts.cachedInputPlain))
		}
	})
}
