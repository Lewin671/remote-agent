package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/protocol"
	"github.com/Lewin671/remote-agent/internal/transport"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/peerwire"
	"google.golang.org/protobuf/proto"
)

func mkControlOpened(typ uint64, seq uint64, payload []byte, nowMs uint64) peerwire.Opened {
	h := sha256.Sum256(payload)
	return peerwire.Opened{
		Context: peerwire.Context{
			Class:      2,
			Seq:        seq,
			Generation: 1,
			Issued:     nowMs,
			Deadline:   nowMs + 10_000,
		},
		Type:    typ,
		Payload: payload,
		Hash:    h[:],
	}
}

// TestDaemonMultiPageInputStatusPaginationBySnapshotToken verifies P0-1:
// multi-page (>32 details) InputStatus queries where page 2+ uses a fresh QueryID
// hit hub.snapshots keyed by stream/SnapshotToken and echo the current QueryID.
func TestDaemonMultiPageInputStatusPaginationBySnapshotToken(t *testing.T) {
	fx := newTermRaceFixture(t, "e1000000000000000000000000000001")
	now := fx.nowMs.Load()

	// Populate 70 completed input details (> 2 pages of 32).
	fx.lt.mu.Lock()
	for seq := uint64(1); seq <= 70; seq++ {
		pl := []byte(fmt.Sprintf("k%d", seq))
		h := sha256.Sum256(pl)
		act, _, err := fx.lt.stream.ReceiveInput(now+seq, linkcore.TermFrame{
			Seq:         seq,
			PayloadHash: h,
			DeadlineMs:  now + 60_000,
			RawBytes:    len(pl) + 32,
			IsInput:     true,
			InputBytes:  uint32(len(pl)),
		})
		if err != nil || act != linkcore.TermInputRun {
			fx.lt.mu.Unlock()
			t.Fatalf("seed input seq=%d: act=%d err=%v", seq, act, err)
		}
		_, _, _, _, _ = fx.lt.stream.CompleteInput(now+seq, seq, linkcore.TermOutcomeApplied, uint32(len(pl)), uint32(len(pl)), 0)
	}
	fx.lt.mu.Unlock()

	var allDetails []linkcore.TermFrameStatus
	var token []byte
	fromSeq := uint64(1)
	for pageIdx := 0; pageIdx < 5; pageIdx++ {
		qid := bytes.Repeat([]byte{byte(0x10 + pageIdx)}, 16) // fresh QueryID per page
		req := linkcore.EncodeInputStatus(linkcore.InputStatusMsg{
			Stream:        fx.streamID,
			QueryID:       qid,
			FromSeq:       fromSeq,
			Limit:         128,
			SnapshotToken: token,
		})
		repType, repBody := fx.d.endpoint.handleDirectTerminalControl(fx.m, fx.peer, mkControlOpened(linkcore.ControlInputStatus, uint64(pageIdx+1), req, now+100), now+100)
		if repType != linkcore.ControlInputStatusReply {
			t.Fatalf("page %d: got reply type %d, want ControlInputStatusReply", pageIdx, repType)
		}
		rep, err := linkcore.DecodeInputStatusReply(repBody)
		if err != nil {
			t.Fatalf("page %d decode: %v", pageIdx, err)
		}
		if !rep.Available {
			t.Fatalf("page %d: Available=false (cache miss on token lookup!)", pageIdx)
		}
		if !bytes.Equal(rep.QueryID, qid) {
			t.Fatalf("page %d: QueryID not echoed: got %x want %x", pageIdx, rep.QueryID, qid)
		}
		if len(token) == 0 {
			token = append([]byte(nil), rep.SnapshotToken...)
		} else if !bytes.Equal(token, rep.SnapshotToken) {
			t.Fatalf("page %d: snapshot token drifted", pageIdx)
		}
		allDetails = append(allDetails, rep.State.ToDaemon.Details...)
		if rep.Complete {
			break
		}
		if rep.NextSeq <= fromSeq {
			t.Fatalf("page %d: NextSeq=%d did not advance past %d", pageIdx, rep.NextSeq, fromSeq)
		}
		fromSeq = rep.NextSeq
	}
	if len(allDetails) != 70 {
		t.Fatalf("collected %d details across pages, want 70", len(allDetails))
	}
	for i, d := range allDetails {
		if d.Seq != uint64(i+1) {
			t.Fatalf("detail[%d].Seq = %d, want %d", i, d.Seq, i+1)
		}
	}

	// Deferred path: queue an InputStatus while seq 71 is inflight, settle via CompleteInput,
	// and verify page 2 with a fresh QueryID hits hub.snapshots keyed by SnapshotToken.
	fx.lt.mu.Lock()
	h71 := sha256.Sum256([]byte("k71"))
	act, _, err := fx.lt.stream.ReceiveInput(now+200, linkcore.TermFrame{
		Seq: 71, PayloadHash: h71, DeadlineMs: now + 60_000, RawBytes: 40, IsInput: true, InputBytes: 3,
	})
	fx.lt.mu.Unlock()
	if err != nil || act != linkcore.TermInputRun {
		t.Fatalf("seed inflight seq 71: act=%d err=%v", act, err)
	}
	qDefID := bytes.Repeat([]byte{0xaa}, 16)
	defReq := linkcore.EncodeInputStatus(linkcore.InputStatusMsg{
		Stream: fx.streamID, QueryID: qDefID, FromSeq: 1, Limit: 32,
	})
	repType, _ := fx.d.endpoint.handleDirectTerminalControl(fx.m, fx.peer, mkControlOpened(linkcore.ControlInputStatus, 20, defReq, now+201), now+201)
	if repType != linkcore.ControlAck {
		t.Fatalf("expected deferred receipt ACK while inflight, got %d", repType)
	}
	fx.lt.mu.Lock()
	_, _, _, resolvedQ, _ := fx.lt.stream.CompleteInput(now+205, 71, linkcore.TermOutcomeApplied, 3, 3, 0)
	fx.lt.mu.Unlock()
	if len(resolvedQ) != 1 {
		t.Fatalf("expected 1 deferred query resolved, got %d", len(resolvedQ))
	}
	fx.lt.hub.storeSnapshot(snapshotCacheKey(fx.streamID, resolvedQ[0].Snapshot.Token[:]), fx.streamID, fx.peerID, resolvedQ[0].Snapshot, now+205)
	page2QID := bytes.Repeat([]byte{0xbb}, 16)
	page2Req := linkcore.EncodeInputStatus(linkcore.InputStatusMsg{
		Stream: fx.streamID, QueryID: page2QID, FromSeq: 33, Limit: 32, SnapshotToken: resolvedQ[0].Snapshot.Token[:],
	})
	repType, repBody := fx.d.endpoint.handleDirectTerminalControl(fx.m, fx.peer, mkControlOpened(linkcore.ControlInputStatus, 21, page2Req, now+210), now+210)
	if repType != linkcore.ControlInputStatusReply {
		t.Fatalf("deferred page 2 reply type=%d", repType)
	}
	p2, err := linkcore.DecodeInputStatusReply(repBody)
	if err != nil || !p2.Available || !bytes.Equal(p2.QueryID, page2QID) || len(p2.State.ToDaemon.Details) != 32 || p2.State.ToDaemon.Details[0].Seq != 33 {
		t.Fatalf("deferred page 2 mismatch: err=%v rep=%+v", err, p2)
	}
}

// TestDaemonBarrierStopAdmissionRetiresLiveTerminalAndClosesPTY verifies P1-2:
// completing ControlBarrier(StopAdmission=true) marks explicitClosed, cancels lt,
// closes the underlying Terminal (PTY), and retires the stream cleanly.
func TestDaemonBarrierStopAdmissionRetiresLiveTerminalAndClosesPTY(t *testing.T) {
	fx := newTermRaceFixture(t, "e2000000000000000000000000000002")
	now := fx.nowMs.Load()
	bid := bytes.Repeat([]byte{0x55}, 16)
	req := linkcore.EncodeBarrier(linkcore.BarrierMsg{
		Stream:        fx.streamID,
		BarrierID:     bid,
		StopAdmission: true,
	})
	repType, repBody := fx.d.endpoint.handleDirectTerminalControl(fx.m, fx.peer, mkControlOpened(linkcore.ControlBarrier, 1, req, now+10), now+10)
	if repType != linkcore.ControlBarrierReply {
		t.Fatalf("expected ControlBarrierReply, got %d", repType)
	}
	rep, err := linkcore.DecodeBarrierReply(repBody)
	if err != nil || !rep.Final || !rep.Accepted || !bytes.Equal(rep.BarrierID, bid) {
		t.Fatalf("unexpected barrier reply: err=%v rep=%+v", err, rep)
	}
	// Terminal PTY must close and liveTerminal must be removed/retired promptly.
	select {
	case <-fx.term.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("ControlBarrier(StopAdmission=true) leaked liveTerminal and tmux PTY")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if fx.d.endpoint.terminalHubOwner().getLive(fx.streamID) == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if fx.d.endpoint.terminalHubOwner().getLive(fx.streamID) != nil {
		t.Fatal("liveTerminal remained in hub.live after StopAdmission barrier")
	}
	if _, ts := fx.d.endpoint.terminalHubOwner().getQueryable(fx.streamID, now+20); ts == nil || !ts.Stopped {
		t.Fatalf("expected stopped retired stream to remain queryable for 30s, got %+v", ts)
	}
}

// TestDaemonDirectSessionReplacementAttachAndCloseLegGen verifies P1-3:
//  1. Superseded direct session whose readPath defer was suppressed still allows
//     a new direct session with lower/same PathGeneration and new LegID to attach cleanly.
//  2. ControlClosePath with a stale PathGeneration does NOT zero lt.directGen.
func TestDaemonDirectSessionReplacementAttachAndCloseLegGen(t *testing.T) {
	fx := newTermRaceFixture(t, "e3000000000000000000000000000003")
	now := fx.nowMs.Load()

	// Session 1 attached leg at generation 5.
	fx.attachDirect(t, "d:oldsession0005", 5)

	// Session 2 supersedes session 1 without onDirectPeerPathClosed running.
	peer2 := &directPeer{
		binding:   fx.peer.binding,
		session:   fx.peer.session,
		writeWake: make(chan struct{}, 1),
	}
	peer2.processValid.Store(true)
	peer2.peerTerminalDirect.Store(true)

	// Session 2 attaches a new LegID with generation 1 (< old gen 5!).
	attBody := linkcore.EncodeAttachPath(linkcore.AttachPathMsg{
		Stream:         fx.streamID,
		Session:        fx.session,
		Sender:         fx.peerID,
		LegID:          "d:newsession0001",
		PathGeneration: 1,
	})
	repType, _ := fx.d.endpoint.handleDirectTerminalControl(fx.m, peer2, mkControlOpened(linkcore.ControlAttachPath, 10, attBody, now+20), now+20)
	if repType != linkcore.ControlAck {
		t.Fatalf("session replacement AttachPath rejected: type=%d", repType)
	}
	fx.lt.mu.Lock()
	gotLeg := fx.lt.stream.LegID("direct")
	gotGen := fx.lt.stream.LegGen("direct")
	gotDirectGen := fx.lt.directGen
	fx.lt.mu.Unlock()
	if gotLeg != "d:newsession0001" || gotGen != 1 || gotDirectGen != 1 {
		t.Fatalf("direct leg not replaced cleanly: leg=%q gen=%d directGen=%d", gotLeg, gotGen, gotDirectGen)
	}

	// Advance same session to gen 2, then send stale ClosePath(gen=1) with same LegID:
	// must NOT clear lt.directGen or detach direct!
	attGen2 := linkcore.EncodeAttachPath(linkcore.AttachPathMsg{
		Stream:         fx.streamID,
		Session:        fx.session,
		Sender:         fx.peerID,
		LegID:          "d:newsession0002",
		PathGeneration: 2,
	})
	_, _ = fx.d.endpoint.handleDirectTerminalControl(fx.m, peer2, mkControlOpened(linkcore.ControlAttachPath, 11, attGen2, now+25), now+25)

	staleClose := linkcore.EncodeClosePath(linkcore.ClosePathMsg{
		Stream:         fx.streamID,
		LegID:          "d:newsession0002",
		PathGeneration: 1, // stale gen!
		Reason:         0,
	})
	_, _ = fx.d.endpoint.handleDirectTerminalControl(fx.m, peer2, mkControlOpened(linkcore.ControlClosePath, 12, staleClose, now+30), now+30)
	fx.lt.mu.Lock()
	stillHasDirect := fx.lt.stream.HasLeg("direct")
	stillDirectGen := fx.lt.directGen
	fx.lt.mu.Unlock()
	if !stillHasDirect || stillDirectGen != 2 {
		t.Fatalf("stale ClosePath corrupted direct leg state: hasDirect=%v directGen=%d", stillHasDirect, stillDirectGen)
	}
}

// TestDaemonBarrierAsyncCompleteInputStopAndNonStop verifies P1-2 & P1-4 on the
// deferred CompleteInput path:
//  1. ControlBarrier(StopAdmission=false) queued while an input is inflight
//     settles on CompleteInput without stopping or closing the terminal.
//  2. ControlBarrier(StopAdmission=true) queued while an input is inflight
//     settles on CompleteInput, marks explicitClosed, and cancels/closes the PTY.
func TestDaemonBarrierAsyncCompleteInputStopAndNonStop(t *testing.T) {
	fx := newTermRaceFixture(t, "e2000000000000000000000000000022")
	now := fx.nowMs.Load()

	// Helper to run an inflight input seq while queuing a barrier, then invoke executeContiguousInput-like completion.
	// Here we drive lt.executeContiguousInput directly with an inflight frame whose Apply blocks on a channel,
	// or test both paths: first keep-alive barrier (StopAdmission=false), then stop barrier (StopAdmission=true).
	h1 := sha256.Sum256([]byte("a"))
	fx.lt.mu.Lock()
	act, tf1, err := fx.lt.stream.ReceiveInput(now+1, linkcore.TermFrame{
		Seq: 1, PayloadHash: h1, DeadlineMs: now + 60_000, RawBytes: 32, IsInput: true, InputBytes: 1,
	})
	fx.lt.mu.Unlock()
	if err != nil || act != linkcore.TermInputRun || tf1 == nil {
		t.Fatalf("seed inflight seq 1: act=%d err=%v", act, err)
	}

	// Queue non-stop leg-switch barrier while seq 1 is inflight (schema requires NewLegID + PathGeneration > 0 when StopAdmission=false).
	bidKeep := bytes.Repeat([]byte{0x61}, 16)
	keepReq := linkcore.EncodeBarrier(linkcore.BarrierMsg{
		Stream:         fx.streamID,
		BarrierID:      bidKeep,
		StopAdmission:  false,
		NewLegID:       "d:switchleg00001",
		PathGeneration: 2,
	})
	repType, _ := fx.d.endpoint.handleDirectTerminalControl(fx.m, fx.peer, mkControlOpened(linkcore.ControlBarrier, 1, keepReq, now+2), now+2)
	if repType != linkcore.ControlAck {
		t.Fatalf("expected deferred ACK for inflight non-stop barrier, got %d", repType)
	}

	// Complete seq 1 via executeContiguousInput (with invalid envelope -> NonInputFailed/Applied, settles barrier).
	_ = fx.lt.executeContiguousInput(tf1)

	// Terminal must STILL be alive after StopAdmission=false barrier!
	select {
	case <-fx.term.Done():
		t.Fatal("StopAdmission=false barrier unexpectedly closed terminal PTY")
	default:
	}
	if fx.d.endpoint.terminalHubOwner().getLive(fx.streamID) == nil {
		t.Fatal("liveTerminal unexpectedly removed on StopAdmission=false barrier")
	}

	// Now start seq 2 inflight and queue StopAdmission=true barrier.
	h2 := sha256.Sum256([]byte("b"))
	fx.lt.mu.Lock()
	act, tf2, err := fx.lt.stream.ReceiveInput(now+10, linkcore.TermFrame{
		Seq: 2, PayloadHash: h2, DeadlineMs: now + 60_000, RawBytes: 32, IsInput: true, InputBytes: 1,
	})
	fx.lt.mu.Unlock()
	if err != nil || act != linkcore.TermInputRun || tf2 == nil {
		t.Fatalf("seed inflight seq 2: act=%d err=%v", act, err)
	}

	bidStop := bytes.Repeat([]byte{0x62}, 16)
	stopReq := linkcore.EncodeBarrier(linkcore.BarrierMsg{
		Stream:        fx.streamID,
		BarrierID:     bidStop,
		StopAdmission: true,
	})
	repType, _ = fx.d.endpoint.handleDirectTerminalControl(fx.m, fx.peer, mkControlOpened(linkcore.ControlBarrier, 2, stopReq, now+11), now+11)
	if repType != linkcore.ControlAck {
		t.Fatalf("expected deferred ACK for inflight stop barrier, got %d", repType)
	}

	_ = fx.lt.executeContiguousInput(tf2)

	// Terminal PTY must close and liveTerminal must retire cleanly.
	select {
	case <-fx.term.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("async ControlBarrier(StopAdmission=true) leaked liveTerminal and tmux PTY")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if fx.d.endpoint.terminalHubOwner().getLive(fx.streamID) == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if fx.d.endpoint.terminalHubOwner().getLive(fx.streamID) != nil {
		t.Fatal("liveTerminal remained in hub.live after async StopAdmission barrier")
	}
}

type blockingGetSettingsLocal struct {
	*dualSendLocal
	entered chan struct{}
	release chan struct{}
}

func (l *blockingGetSettingsLocal) GetSettings(ctx context.Context, _ *connect.Request[pb.GetSettingsRequest]) (*connect.Response[pb.GetSettingsResponse], error) {
	l.entered <- struct{}{}
	select {
	case <-l.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return connect.NewResponse(&pb.GetSettingsResponse{}), nil
}

// TestAdmissionWaiterStopDecrementsActiveAndCancelsPC verifies P2 (admission.go):
// when a secondary waiter exits via timer while its waiting context is still live
// (stop() returns true), pc.active is decremented so pc is abandoned and cancelled
// cleanly when the remaining leg exits (in either order) instead of leaking pc.active.
func TestAdmissionWaiterStopDecrementsActiveAndCancelsPC(t *testing.T) {
	t.Setenv("REMOTE_AGENT_HOME", t.TempDir())
	for _, ownerCancelsFirst := range []bool{false, true} {
		name := "waiter_timeout_then_owner_cancel"
		if ownerCancelsFirst {
			name = "owner_cancel_then_waiter_timeout"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
				defer cancel()

				execCount := &atomic.Int32{}
				started := make(chan struct{})
				sendRelease := make(chan struct{})
				close(sendRelease)
				blockEntered := make(chan struct{}, 4)
				blockRelease := make(chan struct{})

				local := &blockingGetSettingsLocal{
					dualSendLocal: &dualSendLocal{started: started, release: sendRelease, calls: execCount},
					entered:       blockEntered,
					release:       blockRelease,
				}
				r := New(dualSendBackendWithLocal{local: local})
				c := &conn{r: r}
				keys := initializeTestSecurityKeys(t, c)
				pin, head, selfID := c.security.endpoint.Snapshot()
				c.acct.Security = &SecurityConfig{XPrivate: keys.x, MLKemSeed: keys.mlkemSeed}
				hash, err := head.Hash()
				if err != nil {
					t.Fatal(err)
				}
				now := c.security.now()
				c.security.directFresh.Store(&directFreshness{
					head:       hash,
					until:      now + 120_000,
					leaseUntil: c.security.endpoint.LeaseExpiration(),
				})

				link := transport.NewLink(ctx)
				defer link.Close()
				ep := &endpoint{r: r, acct: c.acct, security: c.security, lifetime: link.Context(), link: link, sessionKey: c.sessionKey}
				ep.admissionOwner()
				defer ep.admission.close()

				clientID := head.Core.AuthorityID
				lease, err := deviceauth.BuildLeasePQ(head, keys.phone, keys.phoneMLDSASeed, head.Core.IssuedAt)
				if err != nil {
					t.Fatal(err)
				}
				clientEndpoint, err := deviceauth.InitEndpointPQ("", pin, keys.states, make([]*devicesec.RecoveryStatement, len(keys.states)), clientID, keys.phone.Seed(), keys.phoneX, keys.phoneMLKemSeed, lease)
				if err != nil {
					t.Fatal(err)
				}
				defer clientEndpoint.Close()

				sealCmd := func(reqID string, ttl time.Duration, cmd *pb.Command) *pb.Envelope {
					t.Helper()
					plain, err := proto.Marshal(cmd)
					if err != nil {
						t.Fatal(err)
					}
					h := devicesec.Header{
						Kind:     5,
						Purpose:  devicesec.Command,
						Machine:  selfID,
						Request:  reqID,
						Session:  "",
						Deadline: uint64(time.Now().Add(ttl).UnixMilli()),
					}
					sealed, err := clientEndpoint.Prepare(h, nil, plain)
					if err != nil {
						t.Fatal(err)
					}
					env, err := deviceauth.Envelope(sealed)
					if err != nil {
						t.Fatal(err)
					}
					return env
				}

				// Fill all 4 Ordinary scheduler slots so the 5th Ordinary request queues for up to 60s.
				for i := range 4 {
					blockerEnv := sealCmd(fmt.Sprintf("req-blocker-%s-%d", name, i), 55*time.Second, &pb.Command{
						ProtocolVersion: protocol.PeerVersion,
						Kind:            &pb.Command_GetSettings{GetSettings: &pb.GetSettingsRequest{}},
					})
					ep.dispatch(ctx, &pb.ForwardCall{CallId: uint64(10 + i), Command: blockerEnv}, func(*pb.ForwardReply) {})
				}
				for range 4 {
					<-blockEntered
				}

				// Use an Ordinary command (60s scheduler queue wait) with Deadline=45s (> 30s
				// waiter cap), so secondary waiter times out at 30s while pc is still queued
				// behind the blocker and waiterCtx stays live!
				sendEnv := sealCmd("req-waiter-stop-active-"+name, 45*time.Second, &pb.Command{
					ProtocolVersion: protocol.PeerVersion,
					Kind:            &pb.Command_GetSettings{GetSettings: &pb.GetSettingsRequest{}},
				})
				wireSend, err := deviceauth.FromEnvelope(sendEnv)
				if err != nil {
					t.Fatal(err)
				}
				authSend, err := ep.security.endpoint.Authenticate(wireSend, nil, uint64(time.Now().UnixMilli()))
				if err != nil {
					t.Fatal(err)
				}
				sendKey := authSend.Key()

				ownerCtx, cancelOwner := context.WithCancel(ctx)
				defer cancelOwner()
				ep.dispatch(ownerCtx, &pb.ForwardCall{CallId: 2, Command: sendEnv}, func(*pb.ForwardReply) {})
				synctest.Wait()

				waiterCtx, cancelWaiter := context.WithCancel(ctx)
				defer cancelWaiter()
				waiterDone := make(chan struct{})
				ep.dispatch(waiterCtx, &pb.ForwardCall{CallId: 3, Command: sendEnv}, func(*pb.ForwardReply) { close(waiterDone) })
				synctest.Wait()

				ep.admission.mu.Lock()
				pc := ep.admission.inflight[sendKey]
				activeBoth := 0
				if pc != nil {
					activeBoth = pc.active
				}
				ep.admission.mu.Unlock()
				if pc == nil || activeBoth != 2 {
					t.Fatalf("expected pc.active=2 with primary + secondary waiter, got pc=%v active=%d", pc != nil, activeBoth)
				}

				if ownerCancelsFirst {
					// Cancel primary first -> pc.active drops 2 -> 1 (still active via secondary waiter).
					cancelOwner()
					synctest.Wait()
					ep.admission.mu.Lock()
					midActive := pc.active
					midAbandoned := pc.abandoned
					ep.admission.mu.Unlock()
					if midActive != 1 || midAbandoned {
						t.Fatalf("after owner cancel: active=%d abandoned=%v, want 1/false", midActive, midAbandoned)
					}
					// Now secondary waiter hits 30s timer while waiterCtx is STILL live ->
					// cleanupWaiter's stop() returns true, drops pc.active 1 -> 0, abandons & cancels pc!
					time.Sleep(31 * time.Second)
					<-waiterDone
					synctest.Wait()
				} else {
					// Secondary waiter hits 30s timer while waiterCtx stays live ->
					// cleanupWaiter's stop() returns true, drops pc.active 2 -> 1.
					time.Sleep(31 * time.Second)
					<-waiterDone
					synctest.Wait()

					ep.admission.mu.Lock()
					activeAfterWaiter := pc.active
					midAbandoned := pc.abandoned
					ep.admission.mu.Unlock()
					if activeAfterWaiter != 1 || midAbandoned {
						t.Fatalf("expected pc.active=1 abandoned=false after secondary waiter timed out, got %d/%v", activeAfterWaiter, midAbandoned)
					}

					// Now cancel primary -> pc.active drops 1 -> 0 and abandons pc!
					cancelOwner()
					synctest.Wait()
				}

				ep.admission.mu.Lock()
				_, stillInflight := ep.admission.inflight[sendKey]
				abandoned := pc.abandoned
				activeFinal := pc.active
				ep.admission.mu.Unlock()
				if stillInflight || !abandoned || activeFinal != 0 {
					t.Fatalf("pc was not abandoned cleanly: stillInflight=%v abandoned=%v active=%d", stillInflight, abandoned, activeFinal)
				}
				close(blockRelease)
				synctest.Wait()
			})
		})
	}
}
