package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"google.golang.org/protobuf/proto"
)

type inboundTermFrame struct {
	raw        []byte
	fromDirect bool
}

// enqueueInbound applies blocking WS backpressure for relay frames (M1 — never
// silently dropping relay input frames) while keeping direct reads non-blocking
// so a slow terminal cannot stall the shared direct DataChannel read loop.
func (lt *liveTerminal) enqueueInbound(legCtx context.Context, raw []byte, fromDirect bool) bool {
	if lt.closed.Load() {
		return false
	}
	cp := append([]byte(nil), raw...)
	if !fromDirect {
		select {
		case lt.inbound <- inboundTermFrame{raw: cp, fromDirect: false}:
			if r := lt.ep.r; r != nil && r.termOnInboundEnqueue != nil {
				r.termOnInboundEnqueue(lt.streamID, len(lt.inbound))
			}
			return true
		case <-legCtx.Done():
			return false
		case <-lt.ctx.Done():
			return false
		}
	}
	select {
	case lt.inbound <- inboundTermFrame{raw: cp, fromDirect: true}:
		if r := lt.ep.r; r != nil && r.termOnInboundEnqueue != nil {
			r.termOnInboundEnqueue(lt.streamID, len(lt.inbound))
		}
		return true
	case <-lt.ctx.Done():
		return false
	default:
		slog.Warn("relay: direct terminal inbound queue full", "stream", lt.streamID[:min(8, len(lt.streamID))])
		return false
	}
}

func (lt *liveTerminal) inputLoop() {
	for {
		select {
		case <-lt.ctx.Done():
			return
		case item := <-lt.inbound:
			if !lt.processInbound(item.raw, item.fromDirect) {
				lt.cancel()
				return
			}
		}
	}
}

// preparedTermInput carries an already-authenticated capability and decoded
// TerminalFrame from processInbound through linkcore's reorder queue to
// acceptAndApplyAuthenticated so each frame is authenticated and decoded once.
type preparedTermInput struct {
	auth  *deviceauth.Authenticated
	frame *pb.TerminalFrame
}

// processInbound verifies and reorders inbound terminal frames before invoking
// Accept, replacing legacy seq <= last close-on-duplicate with duplicate ACK.
func (lt *liveTerminal) processInbound(raw []byte, fromDirect bool) bool {
	env := &pb.Envelope{}
	if proto.Unmarshal(raw, env) != nil {
		return fromDirect
	}
	wire, err := deviceauth.FromEnvelope(env)
	if err != nil {
		return fromDirect
	}
	h, err := devicesec.ParseHeader(wire.Header)
	if err != nil || h.Machine != lt.ep.acct.DeviceID || h.Session != lt.sessionID || h.Request != lt.streamID || !h.Purpose.Control() || h.Purpose == devicesec.Command {
		return fromDirect
	}
	if lt.ownerPeer != "" && h.Sender != lt.ownerPeer {
		return fromDirect
	}
	nowMs := uint64(lt.hub.now().UnixMilli())
	cipherHash := wireCipherHash(wire)
	lt.hub.mu.Lock()
	seenBefore := lt.hub.dedup.Seen(lt.ownerPeer, cipherHash, int64(nowMs))
	lt.hub.mu.Unlock()
	if seenBefore {
		// Verified byte-identical duplicate: ACK current watermark without closing or re-executing.
		lt.mu.Lock()
		wm := lt.stream.CurrentInputWatermark()
		lt.mu.Unlock()
		lt.sendControlAck(wm)
		return true
	}

	// Authenticate (Ed25519 + AES-GCM + Unpack) BEFORE reordering and BEFORE Accept.
	auth, err := lt.ep.security.endpoint.Authenticate(wire, lt.key, nowMs)
	if errors.Is(err, deviceauth.ErrUnknown) {
		if rerr := lt.ep.security.refreshWithin(lt.ctx, 5*time.Second); rerr == nil {
			auth, err = lt.ep.security.endpoint.Authenticate(wire, lt.key, uint64(lt.hub.now().UnixMilli()))
		}
	}
	if err != nil {
		// Unauthenticated/forged frames are never cached.
		slog.Warn("relay: terminal input auth", "stream", lt.streamID[:min(8, len(lt.streamID))], "err", err)
		return fromDirect
	}

	plain := auth.Body()
	f := &pb.TerminalFrame{}
	if proto.Unmarshal(plain, f) != nil {
		return fromDirect
	}
	isInput := f.GetInput() != nil
	var inputBytes uint32
	if isInput {
		inputBytes = uint32(len(f.GetInput()))
	}
	payloadHash := sha256.Sum256(plain)

	lt.mu.Lock()
	action, readyFrame, rerr := lt.stream.ReceiveInput(nowMs, linkcore.TermFrame{
		Seq:         h.Seq,
		PayloadHash: payloadHash,
		RawBytes:    len(raw),
		IsInput:     isInput,
		InputBytes:  inputBytes,
		DeadlineMs:  h.Deadline,
		Auth:        &preparedTermInput{auth: auth, frame: f},
	})
	var dupWM linkcore.TermWatermark
	if action == linkcore.TermInputDuplicateACK {
		dupWM = lt.stream.CurrentInputWatermark()
	}
	lt.mu.Unlock()

	// Record verified ciphertext hash ONLY AFTER ReceiveInput accepts the frame (M8),
	// so budget-rejected frames are never swallowed for 10s on client retry.
	if action == linkcore.TermInputRun || action == linkcore.TermInputBuffered || action == linkcore.TermInputDuplicateACK {
		lt.hub.mu.Lock()
		lt.hub.dedup.RecordVerified(lt.ownerPeer, cipherHash, int64(nowMs))
		lt.hub.mu.Unlock()
	}

	switch action {
	case linkcore.TermInputDuplicateACK:
		// Do NOT close stream on duplicate; ACK current watermark so sender frees its input cache.
		lt.sendControlAck(dupWM)
		return true
	case linkcore.TermInputReject:
		if r := lt.ep.r; r != nil && r.termOnInputReject != nil {
			r.termOnInputReject(lt.streamID, h.Seq, rerr)
		}
		if errors.Is(rerr, linkcore.ErrTermConflict) {
			slog.Warn("relay: terminal conflicting seq", "stream", lt.streamID[:min(8, len(lt.streamID))], "seq", h.Seq)
			return false
		}
		if rerr != nil {
			slog.Warn("relay: terminal input reject", "stream", lt.streamID[:min(8, len(lt.streamID))], "err", rerr)
		}
		return true
	case linkcore.TermInputBuffered:
		return true
	case linkcore.TermInputRun:
		for cur := readyFrame; cur != nil; {
			next := lt.executeContiguousInput(cur)
			cur = next
		}
		return true
	default:
		return true
	}
}

func (lt *liveTerminal) executeContiguousInput(tf *linkcore.TermFrame) *linkcore.TermFrame {
	nowMs := uint64(lt.hub.now().UnixMilli())
	lt.mu.Lock()
	blocked := lt.stream.IsInputBlocked(*tf)
	lt.mu.Unlock()

	var (
		outcome            linkcore.TermOutcome
		definitelyInjected uint32
		possiblyInjected   uint32
		failureReason      uint32
	)
	if blocked {
		// Fail-stop is non-bypassable: subsequent Input frames are never injected into tmux.
		outcome = linkcore.TermOutcomeInputBlocked
		failureReason = 1
	} else if prep, ok := tf.Auth.(*preparedTermInput); ok && prep != nil && prep.auth != nil && prep.frame != nil {
		outcome, definitelyInjected, possiblyInjected, failureReason = lt.acceptAndApplyAuthenticated(prep.auth, prep.frame, tf, nowMs)
	} else {
		env := &pb.Envelope{}
		if proto.Unmarshal(tf.RawEnvelope, env) != nil {
			outcome = linkcore.TermOutcomeNonInputFailed
		} else if wire, err := deviceauth.FromEnvelope(env); err != nil {
			outcome = linkcore.TermOutcomeNonInputFailed
		} else {
			outcome, definitelyInjected, possiblyInjected, failureReason = lt.acceptAndApplyFrame(wire, tf, nowMs)
		}
	}

	completeNowMs := uint64(lt.hub.now().UnixMilli())
	lt.mu.Lock()
	next, emitACK, failStop, resolvedQueries, resolvedBarriers := lt.stream.CompleteInput(
		completeNowMs,
		tf.Seq,
		outcome,
		definitelyInjected,
		possiblyInjected,
		failureReason,
	)
	var wm linkcore.TermWatermark
	var fs linkcore.TermFlowState
	if emitACK || failStop != nil {
		wm = lt.stream.CurrentInputWatermark()
		fs = linkcore.TermFlowState{
			ToDaemon: wm,
			ToClient: lt.stream.CurrentOutputWatermark(),
		}
	}
	lt.mu.Unlock()

	if failStop != nil {
		if !lt.sendControlStreamFailed(*failStop, fs) {
			// C: Pure-relay (or non-direct) stream has no direct control channel for
			// StreamFailed -> notify via TerminalFrame_Closed and cancel stream so
			// typing never silently freezes.
			lt.abortRelayFailStop(*failStop)
			return nil
		}
	}
	if emitACK {
		lt.sendControlAck(wm)
	}
	for _, q := range resolvedQueries {
		if qid, err := hex.DecodeString(q.QueryID); err == nil {
			lt.hub.storeSnapshot(snapshotCacheKey(lt.streamID, q.Snapshot.Token[:]), lt.streamID, lt.ownerPeer, q.Snapshot, completeNowMs)
			page := buildInputStatusReplyPage(lt.streamID, qid, q.Snapshot, q.FromSeq, int(q.Limit))
			lt.sendDirectControl(linkcore.ControlInputStatusReply, linkcore.EncodeInputStatusReply(page))
		}
	}
	stopStream := false
	for _, b := range resolvedBarriers {
		if bid, err := hex.DecodeString(b.BarrierID); err == nil {
			lt.sendDirectControl(linkcore.ControlBarrierReply, linkcore.EncodeBarrierReply(linkcore.BarrierReplyMsg{
				Stream:    lt.streamID,
				BarrierID: bid,
				State:     b.Snapshot.State,
				Final:     b.Snapshot.Final,
				Accepted:  true,
			}))
		}
		if b.StopAdmission {
			stopStream = true
		}
	}
	if r := lt.ep.r; r != nil && r.termOnInputComplete != nil {
		r.termOnInputComplete(lt.streamID, tf.Seq, outcome)
	}
	if stopStream {
		lt.mu.Lock()
		lt.explicitClosed = true
		lt.mu.Unlock()
		lt.cancel()
		return nil
	}
	return next
}

func (lt *liveTerminal) acceptAndApplyAuthenticated(auth *deviceauth.Authenticated, f *pb.TerminalFrame, tf *linkcore.TermFrame, nowMs uint64) (linkcore.TermOutcome, uint32, uint32, uint32) {
	return lt.applyAccepted(tf, nowMs, f, func(apply func(devicesec.Header, []byte) (deviceauth.Completion, error)) ([]byte, error) {
		return lt.ep.security.acceptAuthenticated(lt.ctx, auth, nowMs, apply)
	})
}

func (lt *liveTerminal) acceptAndApplyFrame(wire devicesec.Wire, tf *linkcore.TermFrame, nowMs uint64) (linkcore.TermOutcome, uint32, uint32, uint32) {
	return lt.applyAccepted(tf, nowMs, nil, func(apply func(devicesec.Header, []byte) (deviceauth.Completion, error)) ([]byte, error) {
		return lt.ep.security.accept(lt.ctx, wire, lt.key, nowMs, apply)
	})
}

func (lt *liveTerminal) applyAccepted(tf *linkcore.TermFrame, nowMs uint64, preParsed *pb.TerminalFrame, runAccept func(func(devicesec.Header, []byte) (deviceauth.Completion, error)) ([]byte, error)) (linkcore.TermOutcome, uint32, uint32, uint32) {
	outcome := linkcore.TermOutcomeApplied
	var definitelyInjected, possiblyInjected, failureReason uint32
	callbackEntered := false

	_, err := runAccept(func(h devicesec.Header, plain []byte) (deviceauth.Completion, error) {
		callbackEntered = true
		f := preParsed
		if f == nil {
			var err error
			plain, err = deviceauth.Unpack(h, plain)
			if err != nil {
				outcome = linkcore.TermOutcomeNonInputFailed
				return deviceauth.Undetermined(), err
			}
			f = &pb.TerminalFrame{}
			if proto.Unmarshal(plain, f) != nil {
				outcome = linkcore.TermOutcomeNonInputFailed
				return deviceauth.Undetermined(), devicesec.ErrInvalid
			}
		}
		switch k := f.Kind.(type) {
		case *pb.TerminalFrame_Input:
			data := k.Input
			total := uint32(len(data))
			for off := 0; off < len(data); off += termInputChunk {
				end := min(off+termInputChunk, len(data))
				if err := lt.t.Input(data[off:end]); err != nil {
					definitelyInjected = uint32(off)
					possiblyInjected = uint32(end)
					outcome = linkcore.TermOutcomeInputPartialUnknown
					failureReason = 2
					return deviceauth.Undetermined(), err
				}
			}
			definitelyInjected = total
			possiblyInjected = total
			outcome = linkcore.TermOutcomeApplied
			return deviceauth.Final(nil), nil
		case *pb.TerminalFrame_Resize:
			if err := lt.t.Resize(int(k.Resize.Cols), int(k.Resize.Rows), k.Resize.Fit); err != nil {
				// Resize failure MUST NOT trigger Input fail-stop; advances processed as NON_INPUT_FAILED.
				outcome = linkcore.TermOutcomeNonInputFailed
				failureReason = 3
				return deviceauth.Final(nil), nil
			}
			outcome = linkcore.TermOutcomeApplied
			return deviceauth.Final(nil), nil
		case *pb.TerminalFrame_HistoryRequest:
			if k.HistoryRequest == nil || len(k.HistoryRequest.RequestId) == 0 || len(k.HistoryRequest.RequestId) > 128 || len(k.HistoryRequest.Cursor) > 128 {
				outcome = linkcore.TermOutcomeNonInputFailed
				failureReason = 4
				return deviceauth.Final(nil), nil
			}
			select {
			case lt.historyRequests <- k.HistoryRequest:
				outcome = linkcore.TermOutcomeApplied
				return deviceauth.Final(nil), nil
			default:
				outcome = linkcore.TermOutcomeNonInputFailed
				failureReason = 5
				return deviceauth.Final(nil), nil
			}
		default:
			outcome = linkcore.TermOutcomeNonInputFailed
			return deviceauth.Undetermined(), devicesec.ErrInvalid
		}
	})
	if err != nil {
		slog.Warn("relay: terminal input", "stream", lt.streamID[:min(8, len(lt.streamID))], "err", err)
		if !callbackEntered {
			// L1 + N6: accept failed BEFORE callback ever ran (expired, lease/member/capacity);
			// never injected into tmux -> report exact 0/0 bounds as ExpiredNotApplied/NotApplied
			// (which enters user confirmation per N6 instead of silently skipping), and mark
			// non-input Resize/History as NonInputFailed without blocking subsequent Inputs.
			if tf.IsInput {
				if errors.Is(err, deviceauth.ErrExpired) || (tf.DeadlineMs > 0 && nowMs >= tf.DeadlineMs) {
					outcome = linkcore.TermOutcomeExpiredNotApplied
				} else {
					outcome = linkcore.TermOutcomeNotApplied
				}
				definitelyInjected = 0
				possiblyInjected = 0
				failureReason = 6
			} else {
				outcome = linkcore.TermOutcomeNonInputFailed
				failureReason = 6
			}
		} else if tf.IsInput && outcome == linkcore.TermOutcomeApplied {
			outcome = linkcore.TermOutcomeInputPartialUnknown
			possiblyInjected = tf.InputBytes
			failureReason = 2
		}
	}
	return outcome, definitelyInjected, possiblyInjected, failureReason
}
