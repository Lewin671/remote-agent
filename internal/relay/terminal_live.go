package relay

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/i18n"
	"github.com/Lewin671/remote-agent/internal/transport"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"google.golang.org/protobuf/proto"
)

type liveTerminal struct {
	ep        *endpoint
	hub       *terminalHub
	stream    *linkcore.TerminalStream
	t         Terminal
	key       []byte
	sessionID string
	streamID  string
	ownerPeer string

	ctx    context.Context
	cancel context.CancelFunc

	// Lock ordering invariant (strictly enforced to prevent deadlocks):
	//   hub.mu -> mu
	//   outMu -> relayWriteMu -> mu
	//
	// Rules:
	// - hub.mu is never acquired while holding outMu, relayWriteMu, or mu.
	// - outMu serializes sendOutput from seq assignment through direct/relay write.
	// - relayWriteMu serializes all writes and Finish calls on the active relay leg,
	//   including ControlAttachPath leg install + replay flush and direct-close
	//   fallback replay, so no two goroutines ever call Write concurrently on the
	//   same transport.Path and replay frames always precede newer live output.
	// - mu is always a leaf lock and is never held across network I/O.
	// - Callers of abortReplayOverflow (which calls sendOutput) must hold no locks.
	outMu                 sync.Mutex
	relayWriteMu          sync.Mutex
	mu                    sync.Mutex
	relayPath             transport.Path
	relayLegID            string
	relayGen              uint64
	relayAttachGen        uint64
	relayDialInFlight     int
	relayDialCancel       context.CancelFunc
	pendingRelayAttach    *pendingRelayAttach
	relayCancel           context.CancelFunc
	pendingFallbackReplay []linkcore.TermFrame
	pendingFallbackGen    uint64
	directGen             uint64
	directSession         *directPeer
	hadDirectLeg          bool
	phase3Eligible        bool
	explicitClosed        bool
	shutdown              bool
	zeroLegSince          time.Time
	outSeq                uint64
	relayWrittenSeq       uint64

	workers         sync.WaitGroup
	inbound         chan inboundTermFrame
	historyRequests chan *pb.TerminalHistoryRequest
	historyPages    chan *pb.TerminalHistoryPage
	closed          atomic.Bool
}

// startWorkerLocked launches fn tracked by lt.workers while lt.mu is held.
// Once serve() begins shutting down (lt.shutdown = true under lt.mu), it
// refuses new workers so workers.Add can never race with workers.Wait.
func (lt *liveTerminal) startWorkerLocked(fn func()) bool {
	if lt.shutdown || lt.closed.Load() {
		return false
	}
	lt.workers.Add(1)
	go func() {
		defer lt.workers.Done()
		fn()
	}()
	return true
}

// noteRelayWrittenLocked advances the contiguous relay-written watermark when
// seq immediately follows either relayWrittenSeq or the client's ACK watermark.
// Caller must hold lt.mu.
func (lt *liveTerminal) noteRelayWrittenLocked(seq uint64) {
	floor := lt.relayWrittenSeq
	if ack := lt.stream.ClientOutputAck(); ack > floor {
		floor = ack
	}
	if seq > lt.relayWrittenSeq && seq <= floor+1 {
		lt.relayWrittenSeq = seq
	}
}

// openTerminal joins the stream a client asked for and serves it in the
// background until either side leaves.
func (c *endpoint) openTerminal(ctx context.Context, sessionID, streamID string) error {
	if len(streamID) < minRequestID {
		return errInvalidStreamID
	}
	lifetime := c.lifetime
	if lifetime == nil {
		lifetime = ctx
	}
	peer := agent.OriginFrom(ctx).GetDeviceId()
	streamCtx, streamCancel, err := c.security.streamContext(lifetime, peer)
	if err != nil {
		return err
	}
	established := false
	defer func() {
		if !established {
			streamCancel()
		}
	}()
	opening, cancelOpening := context.WithCancel(ctx)
	defer cancelOpening()
	stopOpening := context.AfterFunc(streamCtx, cancelOpening)
	defer stopOpening()
	ctx = opening
	key, err := c.sessionKey(sessionID, true)
	if err != nil {
		return err
	}
	t, err := c.r.backend.OpenTerminal(sessionID)
	if err != nil {
		return err
	}
	if err := c.security.confirmStream(streamCtx); err != nil {
		t.Close()
		return err
	}
	path, err := c.link.Router.OpenStream(ctx, transport.StreamRoute{ID: streamID})
	if err != nil {
		t.Close()
		return err
	}
	if err := c.security.confirmStream(streamCtx); err != nil {
		t.Close()
		path.Close()
		return err
	}

	hub := c.terminalHubOwner()
	nowMs := uint64(hub.now().UnixMilli())
	ts := linkcore.NewTerminalStream(streamID, sessionID, peer, hub.instance, nowMs)
	_ = ts.AttachLeg("relay", streamID, hub.instance, 1)

	ltCtx, ltCancel := context.WithCancel(streamCtx)
	lt := &liveTerminal{
		ep:              c,
		hub:             hub,
		stream:          ts,
		t:               t,
		key:             key,
		sessionID:       sessionID,
		streamID:        streamID,
		ownerPeer:       peer,
		ctx:             ltCtx,
		cancel:          ltCancel,
		relayPath:       path,
		relayLegID:      streamID,
		relayGen:        1,
		relayAttachGen:  1,
		inbound:         make(chan inboundTermFrame, 2*linkcore.TermGapMaxFrames),
		historyRequests: make(chan *pb.TerminalHistoryRequest, 1),
		historyPages:    make(chan *pb.TerminalHistoryPage, 1),
	}

	hub.mu.Lock()
	hub.registry.Prune(nowMs)
	if err := hub.registry.Add(ts); errors.Is(err, linkcore.ErrTermRegistryFull) {
		if evicted := hub.evictOldestZeroLegLocked(peer, nowMs); evicted != nil {
			evicted.cancel()
			err = hub.registry.Add(ts)
		}
		if err != nil {
			hub.mu.Unlock()
			ltCancel()
			t.Close()
			path.Close()
			return err
		}
	} else if err != nil {
		hub.mu.Unlock()
		ltCancel()
		t.Close()
		path.Close()
		return err
	}
	hub.live[streamID] = lt
	if pd, ok := hub.takePendingDirectLocked(streamID, peer, sessionID, hub.now()); ok {
		if err := lt.stream.AttachLeg("direct", pd.legID, hub.instance, pd.gen); err == nil {
			lt.directGen = pd.gen
			lt.directSession = pd.peer
			lt.hadDirectLeg = true
			lt.phase3Eligible = true
			lt.noteLegStateLocked(hub.now())
		}
	}
	hub.mu.Unlock()

	if !c.link.ServeStream(func() {
		defer streamCancel()
		lt.serve()
	}) {
		hub.mu.Lock()
		delete(hub.live, streamID)
		hub.registry.ForceRetire(streamID, uint64(hub.now().UnixMilli()))
		hub.mu.Unlock()
		ltCancel()
		t.Close()
		path.Close()
		return context.Canceled
	}
	established = true
	return nil
}

func (lt *liveTerminal) serve() {
	defer func() {
		lt.closed.Store(true)
		lt.cancel()
		lt.mu.Lock()
		lt.shutdown = true
		rp := lt.relayPath
		rc := lt.relayCancel
		lt.relayPath = nil
		lt.relayCancel = nil
		lt.pendingFallbackReplay = nil
		lt.pendingFallbackGen = 0
		lt.mu.Unlock()
		if rc != nil {
			rc()
		}
		if rp != nil {
			rp.Close()
		}
		lt.workers.Wait()
		lt.t.Close()
		nowMs := uint64(lt.hub.now().UnixMilli())
		lt.hub.mu.Lock()
		if lt.hub.live[lt.streamID] == lt {
			delete(lt.hub.live, lt.streamID)
		}
		lt.mu.Lock()
		lt.hub.registry.ForceRetire(lt.streamID, nowMs)
		lt.mu.Unlock()
		active := lt.hub.registry.ActiveCount()
		lt.hub.mu.Unlock()
		if r := lt.ep.r; r != nil && r.termOnRegistryChange != nil {
			r.termOnRegistryChange(active)
		}
	}()

	snap, err := lt.t.Snapshot()
	if err != nil {
		_ = lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Closed{Closed: "cannot read the screen"}})
		return
	}
	if err := lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Snapshot{Snapshot: snap}}); err != nil {
		return
	}

	lt.mu.Lock()
	lt.startWorkerLocked(func() {
		for {
			select {
			case <-lt.ctx.Done():
				return
			case req := <-lt.historyRequests:
				page, err := lt.t.History(req)
				if err != nil {
					page = &pb.TerminalHistoryPage{RequestId: req.RequestId, Error: "cannot read terminal history"}
				}
				select {
				case lt.historyPages <- page:
				case <-lt.ctx.Done():
					return
				}
			}
		}
	})

	lt.startWorkerLocked(func() {
		lt.inputLoop()
	})

	// Start reading the initial relay leg unless AttachPath already replaced it.
	if lt.relayPath != nil && lt.relayGen == 1 && lt.relayCancel == nil {
		initialPath := lt.relayPath
		initialGen := lt.relayGen
		legCtx, legCancel := context.WithCancel(lt.ctx)
		lt.relayCancel = legCancel
		lt.startWorkerLocked(func() {
			lt.readRelayLeg(legCtx, initialPath, initialGen)
		})
	}
	lt.mu.Unlock()

	tickInterval := min(time.Duration(linkcore.TermAckIntervalMs)*time.Millisecond, max(10*time.Millisecond, lt.hub.zeroLegTimeout()))
	ackTicker := time.NewTicker(tickInterval)
	defer ackTicker.Stop()

	for {
		select {
		case <-lt.ctx.Done():
			return
		case <-ackTicker.C:
			nowT := lt.hub.now()
			lt.mu.Lock()
			emitACK := lt.stream.Advance(uint64(nowT.UnixMilli()))
			var wm linkcore.TermWatermark
			if emitACK {
				wm = lt.stream.CurrentInputWatermark()
			}
			zeroLegExpired := !lt.zeroLegSince.IsZero() && nowT.Sub(lt.zeroLegSince) >= lt.hub.zeroLegTimeout()
			lt.mu.Unlock()
			if emitACK {
				lt.sendControlAck(wm)
			}
			if zeroLegExpired {
				return
			}
		case <-lt.t.Done():
			_ = lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Closed{Closed: lt.t.Reason()}})
			lt.finishRelayPath(nil)
			return
		case page := <-lt.historyPages:
			if err := lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_HistoryPage{HistoryPage: page}}); err != nil {
				return
			}
		case <-lt.t.SizeChanged():
			snap, err := lt.t.Snapshot()
			if err != nil {
				return
			}
			if err := lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Snapshot{Snapshot: snap}}); err != nil {
				return
			}
		case b := <-lt.t.Output():
			// Send what has piled up as one frame.
			for more := true; more && len(b) < termBatch; {
				select {
				case next := <-lt.t.Output():
					b = append(b, next...)
				default:
					more = false
				}
			}
			if err := lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Output{Output: b}}); err != nil {
				return
			}
		}
	}
}

func (lt *liveTerminal) sendOutput(f *pb.TerminalFrame) error {
	if err := lt.ep.security.confirmStream(lt.ctx); err != nil {
		return err
	}
	nowTime := lt.hub.now()
	nowMs := uint64(nowTime.UnixMilli())

	lt.outMu.Lock()
	defer lt.outMu.Unlock()

	lt.mu.Lock()
	seq := lt.outSeq + 1
	lt.mu.Unlock()

	env, err := lt.ep.security.sealMessage(&pb.Header{
		Kind:      pb.PayloadKind_PAYLOAD_KIND_TERMINAL_OUTPUT,
		MachineId: lt.ep.acct.DeviceID,
		SessionId: lt.sessionID,
		RequestId: lt.streamID,
		Seq:       seq,
		Sender:    lt.ep.acct.DeviceID,
	}, devicesec.TerminalOutput, lt.key, f)
	if err != nil {
		return err
	}
	raw, err := proto.Marshal(env)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)

	if fn := lt.hub.beforeRecordOutputReplay.Load(); fn != nil && *fn != nil {
		(*fn)(lt.streamID, seq)
	}

	lt.mu.Lock()
	lt.stream.RecordOutputReplay(nowMs, linkcore.TermFrame{
		Seq:         seq,
		PayloadHash: sum,
		RawBytes:    len(raw),
		RawEnvelope: raw,
	})
	lt.outSeq = seq
	hasDirectLeg := lt.stream.HasLeg("direct")
	mirror := lt.stream.ShouldMirrorOutput(int64(nowMs), len(raw))
	lt.mu.Unlock()

	var dp *directPeer
	if dm := lt.ep.direct.Load(); dm != nil && hasDirectLeg {
		if activePeer, ok := dm.activePeerFor(lt.ownerPeer); ok && activePeer.peerTerminalDirect.Load() {
			dp = activePeer
		}
	}

	sentDirect := false
	if dp != nil {
		sentDirect = dp.enqueueTerm(raw, lt.hub.now().Add(10*time.Second))
	}
	if sentDirect && !mirror {
		return nil
	}

	werr, hasRelay := lt.writeRelayOutput(seq, raw)
	if hasRelay {
		if werr == nil {
			return nil
		}
		if sentDirect {
			// Direct leg delivered; relay leg failed — let readRelayLeg/AttachPath handle relay recovery.
			return nil
		}
		// A: Phase 3 streams in the zero-leg window keep output buffered in RecordOutputReplay
		// for reconnect replay instead of closing the stream on transient relay write failure.
		lt.mu.Lock()
		keepInZeroLeg := lt.phase3Eligible && !lt.explicitClosed
		lt.mu.Unlock()
		if keepInZeroLeg {
			return nil
		}
		return werr
	}
	if sentDirect {
		return nil
	}
	// A: Phase 3 streams in the zero-leg window (neither leg currently attached) keep output
	// buffered in RecordOutputReplay for reconnect replay; zeroLegTTL ticker reclaims idle streams.
	lt.mu.Lock()
	keepInZeroLeg := lt.phase3Eligible && !lt.explicitClosed
	lt.mu.Unlock()
	if keepInZeroLeg {
		return nil
	}
	return errTerminalOutputPathUnavailable
}

// writeRelayOutput serializes a live output write onto the active relay leg
// under relayWriteMu. It first drains any pending direct-close fallback replay
// frames on the same leg and skips writing if replay already covered seq.
// Caller may hold lt.outMu, and must not hold lt.relayWriteMu or lt.mu.
func (lt *liveTerminal) writeRelayOutput(seq uint64, raw []byte) (error, bool) {
	lt.relayWriteMu.Lock()
	defer lt.relayWriteMu.Unlock()

	lt.mu.Lock()
	rp := lt.relayPath
	relayGen := lt.relayGen
	lt.mu.Unlock()
	if rp == nil {
		return nil, false
	}

	if err := lt.drainPendingFallbackReplayLocked(rp, relayGen); err != nil {
		return err, true
	}

	lt.mu.Lock()
	if lt.relayPath != rp || lt.relayGen != relayGen {
		lt.mu.Unlock()
		return nil, false
	}
	alreadyWritten := seq <= lt.relayWrittenSeq
	lt.mu.Unlock()
	if alreadyWritten {
		return nil, true
	}

	wctx, wcancel := context.WithTimeout(lt.ctx, 10*time.Second)
	werr := rp.Write(wctx, raw)
	wcancel()
	if werr == nil {
		lt.mu.Lock()
		if lt.relayPath == rp && lt.relayGen == relayGen {
			lt.noteRelayWrittenLocked(seq)
		}
		lt.mu.Unlock()
	}
	return werr, true
}

// finishRelayPath serializes a graceful Finish() call with relay leg writes.
// Caller must not hold lt.relayWriteMu or lt.mu.
func (lt *liveTerminal) finishRelayPath(fallback transport.Path) {
	lt.relayWriteMu.Lock()
	defer lt.relayWriteMu.Unlock()
	lt.mu.Lock()
	rp := lt.relayPath
	if rp == nil {
		rp = fallback
	}
	lt.mu.Unlock()
	if rp != nil {
		rp.Finish()
	}
}

// drainPendingFallbackReplayLocked flushes any queued direct-close fallback
// replay frames onto rp before subsequent live writes on that same relay leg.
// Caller must hold lt.relayWriteMu (and not lt.mu).
func (lt *liveTerminal) drainPendingFallbackReplayLocked(rp transport.Path, relayGen uint64) error {
	lt.mu.Lock()
	if lt.closed.Load() || lt.ctx.Err() != nil || lt.relayPath != rp || lt.relayGen != relayGen ||
		len(lt.pendingFallbackReplay) == 0 || lt.pendingFallbackGen != relayGen {
		lt.mu.Unlock()
		return nil
	}
	frames := lt.pendingFallbackReplay
	lt.pendingFallbackReplay = nil
	lt.pendingFallbackGen = 0
	lt.mu.Unlock()

	for i, f := range frames {
		if lt.closed.Load() || lt.ctx.Err() != nil {
			return context.Canceled
		}
		lt.mu.Lock()
		stillCurrent := !lt.closed.Load() && lt.relayPath == rp && lt.relayGen == relayGen
		floor := lt.stream.ClientOutputAck()
		if lt.relayWrittenSeq > floor {
			floor = lt.relayWrittenSeq
		}
		lt.mu.Unlock()
		if !stillCurrent {
			return nil
		}
		if f.Seq <= floor {
			continue
		}
		wctx, wcancel := context.WithTimeout(lt.ctx, 10*time.Second)
		err := rp.Write(wctx, f.RawEnvelope)
		wcancel()
		if err != nil {
			lt.mu.Lock()
			if !lt.closed.Load() && lt.ctx.Err() == nil && lt.relayPath == rp && lt.relayGen == relayGen && len(lt.pendingFallbackReplay) == 0 {
				lt.pendingFallbackReplay = append([]linkcore.TermFrame(nil), frames[i:]...)
				lt.pendingFallbackGen = relayGen
			}
			lt.mu.Unlock()
			return err
		}
		lt.mu.Lock()
		if lt.relayPath == rp && lt.relayGen == relayGen {
			lt.noteRelayWrittenLocked(f.Seq)
		}
		lt.mu.Unlock()
	}
	return nil
}

func (lt *liveTerminal) flushFallbackReplay(rp transport.Path, relayGen uint64) {
	lt.relayWriteMu.Lock()
	defer lt.relayWriteMu.Unlock()
	_ = lt.drainPendingFallbackReplayLocked(rp, relayGen)
}

func (lt *liveTerminal) noteLegStateLocked(now time.Time) {
	if lt.relayPath == nil && !lt.stream.HasLeg("direct") {
		if lt.zeroLegSince.IsZero() {
			lt.zeroLegSince = now
		}
	} else {
		lt.zeroLegSince = time.Time{}
	}
}

func (lt *liveTerminal) readRelayLeg(legCtx context.Context, path transport.Path, gen uint64) {
	defer path.Close()
	for {
		b, err := path.Read(legCtx)
		if err != nil {
			lt.onRelayLegEnded(path, gen)
			return
		}
		if !lt.enqueueInbound(legCtx, b, false) {
			return
		}
	}
}

func (lt *liveTerminal) detachRelayLeg(path transport.Path, gen uint64) (shouldCancel bool) {
	lt.mu.Lock()
	defer lt.mu.Unlock()
	if lt.relayPath != path || lt.relayGen != gen {
		// Stale leg already replaced by AttachPath: never disturb active stream.
		return false
	}
	lt.relayPath = nil
	lt.relayCancel = nil
	lt.pendingFallbackReplay = nil
	lt.pendingFallbackGen = 0
	lt.stream.CloseLeg("relay", gen)
	// N4: Phase 3 streams (not explicitly closed by user) stay alive in the unified
	// 30s zero-leg TTL window even when the direct leg closed BEFORE the relay leg.
	keepAlive := !lt.explicitClosed && (lt.phase3Eligible || (lt.stream.HasLeg("direct") && lt.ep.directPeerActive(lt.ownerPeer)))
	lt.noteLegStateLocked(lt.hub.now())
	return !keepAlive
}

func (lt *liveTerminal) onRelayLegEnded(path transport.Path, gen uint64) {
	if lt.detachRelayLeg(path, gen) {
		lt.cancel()
	}
}

// abortRelayFailStop notifies a pure-relay (or non-direct) client via TerminalFrame_Closed
// and cancels the stream when input fail-stop occurs without a direct control channel (C).
func (lt *liveTerminal) abortRelayFailStop(detail linkcore.TermFrameStatus) {
	slog.Warn("relay: terminal input fail-stop without direct control; closing stream",
		"stream", lt.streamID[:min(8, len(lt.streamID))],
		"seq", detail.Seq, "outcome", detail.Outcome)
	lt.mu.Lock()
	lt.explicitClosed = true
	rp := lt.relayPath
	lt.mu.Unlock()
	msg := linkcore.TermRelayFailStopTag + " " + i18n.TerminalConfirmRebuildInputBody("en")
	_ = lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Closed{Closed: msg}})
	lt.finishRelayPath(rp)
	lt.cancel()
}

// replayPageMissing reports whether a paginated ReplayOutput call genuinely
// missed frames from the replay window (window overflow/expiry) rather than
// stopping cleanly at the caller's page limit (D).
func replayPageMissing(frames []linkcore.TermFrame, fromSeq uint64, err error) bool {
	if err != nil || len(frames) == 0 {
		return true
	}
	return frames[0].Seq > fromSeq
}

// collectReplayFramesLocked paginates ReplayOutput from fromSeq through targetSeq
// across the full 512-frame / 2 MiB replay window, failing only on genuine window loss (D).
func (lt *liveTerminal) collectReplayFramesLocked(nowMs, fromSeq, targetSeq uint64) ([]linkcore.TermFrame, error) {
	if fromSeq == 0 || fromSeq > targetSeq {
		return nil, nil
	}
	var all []linkcore.TermFrame
	var totalBytes uint64
	cursor := fromSeq
	const pageFrames = linkcore.TermGapMaxFrames // 128 frames per page
	const pageBytes = linkcore.TermGapMaxBytes   // 1 MiB per page
	for cursor <= targetSeq {
		page, err := lt.stream.ReplayOutput(nowMs, cursor, targetSeq, pageBytes, pageFrames)
		if replayPageMissing(page, cursor, err) {
			if err != nil {
				return nil, err
			}
			return nil, linkcore.ErrTermReplayWindow
		}
		for _, f := range page {
			totalBytes += uint64(len(f.RawEnvelope))
			if uint64(len(all)+1) > linkcore.TermOutputReplayMaxFrames || totalBytes > linkcore.TermOutputReplayMaxBytes {
				return nil, linkcore.ErrTermReplayWindow
			}
			all = append(all, f)
		}
		lastSeq := page[len(page)-1].Seq
		if lastSeq < cursor {
			return nil, linkcore.ErrTermReplayWindow
		}
		cursor = lastSeq + 1
	}
	return all, nil
}

// abortReplayOverflow explicitly fails and closes the terminal stream when output
// replay exceeds the 2 MiB / 512-frame buffer instead of silently truncating (N8/D).
func (lt *liveTerminal) abortReplayOverflow(rp transport.Path, fromSeq, targetSeq uint64, rerr error) {
	slog.Warn("relay: terminal output replay overflow; closing stream",
		"stream", lt.streamID[:min(8, len(lt.streamID))],
		"from", fromSeq, "to", targetSeq, "err", rerr)
	lt.mu.Lock()
	lt.explicitClosed = true
	legID := lt.stream.LegID("direct")
	directGen := lt.directGen
	if directGen == 0 {
		directGen = 1
	}
	lt.mu.Unlock()
	if len(legID) == 16 {
		lt.sendDirectControl(linkcore.ControlClosePath, linkcore.EncodeClosePath(linkcore.ClosePathMsg{
			Stream:         lt.streamID,
			LegID:          legID,
			PathGeneration: directGen,
			Reason:         termCloseReasonReplayOverflow,
		}))
	}
	_ = lt.sendOutput(&pb.TerminalFrame{Kind: &pb.TerminalFrame_Closed{Closed: i18n.TerminalReplayOverflow("en")}})
	lt.finishRelayPath(rp)
	lt.cancel()
}
