package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/agent"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/internal/i18n"
	"github.com/Lewin671/remote-agent/internal/transport"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/peerwire"
	"google.golang.org/protobuf/proto"
)

// Terminal is a live view of a session's terminal; see daemon.TermStream.
type Terminal interface {
	Snapshot() (*pb.TerminalSnapshot, error)
	History(*pb.TerminalHistoryRequest) (*pb.TerminalHistoryPage, error)
	Output() <-chan []byte
	SizeChanged() <-chan struct{}
	Done() <-chan struct{}
	Reason() string
	Input(b []byte) error
	Resize(cols, rows int, fit bool) error
	Close() error
}

const (
	// termBatch bounds how much output goes into one frame.
	termBatch = 64 << 10
	// termInputChunk bounds each tmux injection slice so partial failures report exact byte bounds.
	termInputChunk = 256
	// termMaxSnapshots bounds frozen InputStatus query snapshots retained for pagination.
	termMaxSnapshots = 64
	// termSnapshotTTLMs bounds how long a frozen InputStatus query snapshot is retained.
	termSnapshotTTLMs = 30_000
	// termMaxActiveStreams / termMaxRetiredStreams match docs/transport.md §5.
	termMaxActiveStreams  = 16
	termMaxRetiredStreams = 16
	// termZeroLegTimeout bounds how long a terminal stream with zero attached legs
	// (both relay and direct closed) waits for AttachPath before automatic GC (M2).
	termZeroLegTimeout = 30 * time.Second
	// termPendingDirectTTL / termMaxPendingDirect bound early direct AttachPath
	// arrivals before openTerminal finishes creating the stream (H-B).
	termPendingDirectTTL = 5 * time.Second
	termMaxPendingDirect = 16
	// termCloseReasonReplayOverflow signals explicit failure when output replay
	// exceeds the 1 MiB / 128-frame buffer instead of silently truncating (N8).
	termCloseReasonReplayOverflow uint32 = 2
)

type frozenStatusCache struct {
	stream    string
	peer      string
	snapshot  linkcore.TermStatusSnapshot
	expiresAt uint64
}

type pendingDirectAttach struct {
	peer      *directPeer
	peerID    string
	sessionID string
	legID     string
	gen       uint64
	expiresAt time.Time
}

type pendingRelayAttach struct {
	gen            uint64
	streamID       string
	clientRendered uint64
}

type terminalHub struct {
	mu                       sync.Mutex
	registry                 *linkcore.TerminalRegistry
	dedup                    *linkcore.CipherDedup
	live                     map[string]*liveTerminal
	pendingDirect            map[string]pendingDirectAttach
	snapshots                map[string]frozenStatusCache
	instance                 string
	nowFn                    func() time.Time
	zeroLegTTL               time.Duration
	beforeRecordOutputReplay atomic.Pointer[func(streamID string, seq uint64)]
	beforeRelayAttachDial    atomic.Pointer[func(ctx context.Context, streamID string, gen uint64)]
}

func (h *terminalHub) now() time.Time {
	if h != nil && h.nowFn != nil {
		return h.nowFn()
	}
	return time.Now()
}

func (h *terminalHub) zeroLegTimeout() time.Duration {
	if h != nil && h.zeroLegTTL > 0 {
		return h.zeroLegTTL
	}
	return termZeroLegTimeout
}

func (c *endpoint) terminalHubOwner() *terminalHub {
	c.termHubOnce.Do(func() {
		inst := c.acct.DeviceID
		if dm := c.direct.Load(); dm != nil && dm.self != nil && len(dm.self.Instance) > 0 {
			inst = hex.EncodeToString(dm.self.Instance)
		}
		c.termHub = &terminalHub{
			registry:      linkcore.NewTerminalRegistry(termMaxActiveStreams, termMaxRetiredStreams),
			dedup:         linkcore.NewCipherDedup(),
			live:          map[string]*liveTerminal{},
			pendingDirect: map[string]pendingDirectAttach{},
			snapshots:     map[string]frozenStatusCache{},
			instance:      inst,
			nowFn:         c.r.termClock,
			zeroLegTTL:    c.r.termZeroLegTTL,
		}
		c.r.termHubRef.Store(c.termHub)
	})
	return c.termHub
}

func (h *terminalHub) storePendingDirect(streamID string, pd pendingDirectAttach, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, v := range h.pendingDirect {
		if !now.Before(v.expiresAt) {
			delete(h.pendingDirect, k)
		}
	}
	if _, exists := h.pendingDirect[streamID]; !exists && len(h.pendingDirect) >= termMaxPendingDirect {
		return false
	}
	h.pendingDirect[streamID] = pd
	return true
}

func (h *terminalHub) takePendingDirectLocked(streamID, peerID, sessionID string, now time.Time) (pendingDirectAttach, bool) {
	pd, ok := h.pendingDirect[streamID]
	if !ok {
		return pendingDirectAttach{}, false
	}
	if !now.Before(pd.expiresAt) {
		delete(h.pendingDirect, streamID)
		return pendingDirectAttach{}, false
	}
	if pd.peerID != peerID || pd.sessionID != sessionID {
		return pendingDirectAttach{}, false
	}
	delete(h.pendingDirect, streamID)
	return pd, true
}

func (h *terminalHub) getLive(streamID string) *liveTerminal {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.live[streamID]
}

func (h *terminalHub) getQueryable(streamID string, now uint64) (*liveTerminal, *linkcore.TerminalStream) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.registry.Prune(now)
	return h.live[streamID], h.registry.GetQueryable(streamID)
}

// evictOldestZeroLegLocked reclaims the oldest zero-leg idle stream belonging to peerID
// when the active stream cap is reached (N-M), preventing rapid offline close/reopen from failing.
func (h *terminalHub) evictOldestZeroLegLocked(peerID string, nowMs uint64) *liveTerminal {
	var oldest *liveTerminal
	var oldestAt time.Time
	for _, lt := range h.live {
		if lt.ownerPeer != peerID {
			continue
		}
		lt.mu.Lock()
		zl := lt.zeroLegSince
		lt.mu.Unlock()
		if zl.IsZero() {
			continue
		}
		if oldest == nil || zl.Before(oldestAt) {
			oldest = lt
			oldestAt = zl
		}
	}
	if oldest == nil {
		return nil
	}
	oldest.mu.Lock()
	oldest.explicitClosed = true
	delete(h.live, oldest.streamID)
	h.registry.ForceRetire(oldest.streamID, nowMs)
	oldest.mu.Unlock()
	return oldest
}

func snapshotCacheKey(stream string, token []byte) string {
	return stream + "/" + hex.EncodeToString(token)
}

func buildInputStatusReplyPage(stream string, queryID []byte, snap linkcore.TermStatusSnapshot, fromSeq uint64, limit int) linkcore.InputStatusReplyMsg {
	filtered := snap
	if fromSeq > 0 {
		var kept []linkcore.TermFrameStatus
		for _, d := range snap.State.ToDaemon.Details {
			if d.Seq >= fromSeq {
				kept = append(kept, d)
			}
		}
		filtered.State.ToDaemon.Details = kept
	}
	if limit <= 0 || limit > linkcore.TermInputDetailMax {
		limit = linkcore.TermInputDetailMax
	}
	pages := linkcore.PaginateInputStatusReply(stream, queryID, filtered, limit)
	if len(pages) == 0 {
		return linkcore.InputStatusReplyMsg{
			Stream:        stream,
			QueryID:       append([]byte(nil), queryID...),
			Available:     true,
			SnapshotToken: append([]byte(nil), snap.Token[:]...),
			State:         filtered.State,
			Complete:      true,
		}
	}
	page := pages[0]
	// Preserve the canonical frozen snapshot token across all pages.
	page.SnapshotToken = append([]byte(nil), snap.Token[:]...)
	return page
}

func (h *terminalHub) storeSnapshot(key, stream, peer string, snap linkcore.TermStatusSnapshot, now uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, v := range h.snapshots {
		if now >= v.expiresAt {
			delete(h.snapshots, k)
		}
	}
	if len(h.snapshots) >= termMaxSnapshots {
		for k := range h.snapshots {
			delete(h.snapshots, k)
			break
		}
	}
	h.snapshots[key] = frozenStatusCache{
		stream:    stream,
		peer:      peer,
		snapshot:  snap,
		expiresAt: now + termSnapshotTTLMs,
	}
}

func (h *terminalHub) loadSnapshot(key, stream, peer string, now uint64) (linkcore.TermStatusSnapshot, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.snapshots[key]
	if !ok || now >= v.expiresAt || v.stream != stream || v.peer != peer {
		if ok && now >= v.expiresAt {
			delete(h.snapshots, key)
		}
		return linkcore.TermStatusSnapshot{}, false
	}
	return v.snapshot, true
}

type inboundTermFrame struct {
	raw        []byte
	fromDirect bool
}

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
		return errors.New("invalid stream ID")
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
	return errors.New("terminal output path unavailable")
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

func (lt *liveTerminal) sendDirectControl(typ uint64, body []byte) bool {
	dm := lt.ep.direct.Load()
	if dm == nil || len(body) == 0 {
		return false
	}
	if dp, ok := dm.activePeerFor(lt.ownerPeer); ok && dp.session != nil && dp.peerTerminalDirect.Load() {
		return dp.session.SendControl(typ, body)
	}
	return false
}

func (lt *liveTerminal) sendControlAck(wm linkcore.TermWatermark) {
	_ = lt.sendDirectControl(linkcore.ControlAck, linkcore.EncodeTermAck(linkcore.TermAckMsg{
		Stream:    lt.streamID,
		Direction: linkcore.TermDirToDaemon,
		State:     wm,
	}))
}

func (lt *liveTerminal) sendControlStreamFailed(detail linkcore.TermFrameStatus, state linkcore.TermFlowState) bool {
	return lt.sendDirectControl(linkcore.ControlStreamFailed, linkcore.EncodeStreamFailed(linkcore.StreamFailedMsg{
		Stream:       lt.streamID,
		InputFailure: detail,
		State:        state,
	}))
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

func (c *endpoint) directPeerActive(peerID string) bool {
	dm := c.direct.Load()
	if dm == nil {
		return false
	}
	_, ok := dm.activePeerFor(peerID)
	return ok
}

func (c *endpoint) onDirectPeerPathClosed(peerID string) {
	if c.termHub == nil {
		return
	}
	c.termHub.mu.Lock()
	var list []*liveTerminal
	for _, lt := range c.termHub.live {
		if lt.ownerPeer == peerID {
			list = append(list, lt)
		}
	}
	c.termHub.mu.Unlock()
	nowT := c.termHub.now()
	nowMs := uint64(nowT.UnixMilli())
	for _, lt := range list {
		lt.mu.Lock()
		gen := lt.stream.LegGen("direct")
		hadDirect := gen > 0 || lt.hadDirectLeg
		if gen > 0 {
			lt.stream.CloseLeg("direct", gen)
		}
		// N3: reset directGen when direct leg closes so re-attaching after a new direct session
		// (whose generation restarts at 1) is never silently ignored.
		lt.directGen = 0
		lt.directSession = nil
		rp := lt.relayPath
		relayGen := lt.relayGen
		var replayFrames []linkcore.TermFrame
		var replayFrom, replayTo uint64
		var replayErr error
		var replayOverflow bool
		// B: ONLY replay on streams that attached a direct leg with a Phase 3-capable peer,
		// and ONLY for direct-only frames never written to relay (max(ack, relayWrittenSeq)+1..outSeq).
		// Legacy clients (never declared Phase 3) NEVER receive replay or overflow closes.
		if rp != nil && lt.phase3Eligible && hadDirect {
			floor := lt.stream.ClientOutputAck()
			if lt.relayWrittenSeq > floor {
				floor = lt.relayWrittenSeq
			}
			replayFrom = floor + 1
			replayTo = lt.outSeq
			if replayFrom <= replayTo {
				replayFrames, replayErr = lt.collectReplayFramesLocked(nowMs, replayFrom, replayTo)
				replayOverflow = replayErr != nil
			}
		}
		if !replayOverflow && rp != nil && len(replayFrames) > 0 {
			lt.pendingFallbackReplay = replayFrames
			lt.pendingFallbackGen = relayGen
			lt.startWorkerLocked(func() {
				lt.flushFallbackReplay(rp, relayGen)
			})
		}
		lt.noteLegStateLocked(nowT)
		lt.mu.Unlock()
		if replayOverflow {
			lt.abortReplayOverflow(rp, replayFrom, replayTo, replayErr)
			continue
		}
	}
}

func (c *endpoint) handleDirectTerminalInput(peerID, streamID string, raw []byte) {
	hub := c.terminalHubOwner()
	lt := hub.getLive(streamID)
	if lt == nil || lt.ownerPeer != peerID {
		return
	}
	lt.enqueueInbound(lt.ctx, raw, true)
}

func (c *endpoint) handleDirectTerminalControl(m *directManager, p *directPeer, o peerwire.Opened, now uint64) (uint64, []byte) {
	if !m.peerAuthorized(p) {
		return 0, nil
	}
	peerID := p.binding.Peer.ID
	hub := c.terminalHubOwner()
	receipt := func() (uint64, []byte) {
		return 4, peerwire.AckPayload(o)
	}
	unsupported := func() (uint64, []byte) {
		return linkcore.ControlUnsupported, peerwire.UnsupportedPayload(o)
	}

	switch o.Type {
	case linkcore.ControlAttachPath:
		msg, err := linkcore.DecodeAttachPath(o.Payload)
		if err != nil || msg.Sender != peerID {
			return 0, nil
		}
		lt := hub.getLive(msg.Stream)
		if lt == nil {
			if strings.HasPrefix(msg.LegID, "d:") && p.peerTerminalDirect.Load() {
				// H-B: buffer direct AttachPath arriving slightly ahead of openTerminal for up to 5s.
				nowT := hub.now()
				if hub.storePendingDirect(msg.Stream, pendingDirectAttach{
					peer:      p,
					peerID:    peerID,
					sessionID: msg.Session,
					legID:     msg.LegID,
					gen:       msg.PathGeneration,
					expiresAt: nowT.Add(termPendingDirectTTL),
				}, nowT) {
					return receipt()
				}
			}
			// Explicitly reject unknown-stream AttachPath instead of silently dropping (H-B).
			return unsupported()
		}
		if lt.ownerPeer != peerID || lt.sessionID != msg.Session {
			return unsupported()
		}
		if strings.HasPrefix(msg.LegID, "d:") {
			if !p.peerTerminalDirect.Load() {
				return unsupported()
			}
			lt.mu.Lock()
			if lt.shutdown || lt.closed.Load() || lt.stream.Stopped {
				lt.mu.Unlock()
				return unsupported()
			}
			// If a newer direct session superseded the previous one whose readPath
			// defer was suppressed, detach the stale direct leg before re-attaching.
			if lt.directSession != nil && lt.directSession != p && lt.stream.HasLeg("direct") {
				prevRecovery := lt.stream.NetworkRecovery
				if oldGen := lt.stream.LegGen("direct"); oldGen > 0 {
					lt.stream.CloseLeg("direct", oldGen)
				}
				lt.stream.NetworkRecovery = prevRecovery
				lt.directGen = 0
				lt.directSession = nil
			}
			shouldAttach := !lt.stream.HasLeg("direct") ||
				msg.PathGeneration > lt.directGen ||
				(msg.PathGeneration == lt.directGen && msg.LegID != lt.stream.LegID("direct"))
			if shouldAttach {
				if lt.stream.HasLeg("direct") && msg.PathGeneration <= lt.stream.LegGen("direct") {
					prevRecovery := lt.stream.NetworkRecovery
					if oldGen := lt.stream.LegGen("direct"); oldGen > 0 {
						lt.stream.CloseLeg("direct", oldGen)
					}
					lt.stream.NetworkRecovery = prevRecovery
				}
				if err := lt.stream.AttachLeg("direct", msg.LegID, hub.instance, msg.PathGeneration); err != nil {
					lt.mu.Unlock()
					return unsupported()
				}
				lt.directGen = msg.PathGeneration
				lt.directSession = p
				lt.hadDirectLeg = true
				lt.phase3Eligible = true
				lt.noteLegStateLocked(hub.now())
			}
			lt.mu.Unlock()
			return receipt()
		}
		// Relay leg recovery via AttachPath (N7): 16 raw random bytes in AttachPath.leg_id
		// map to a 32-char lowercase hex /v1/term StreamId matching ordinary streams in length
		// and alphabet, with monotonic PathGeneration and per-stream concurrency cap=1 (M7).
		relayStreamID := hex.EncodeToString([]byte(msg.LegID))
		reqGen := msg.PathGeneration
		clientRendered := msg.State.ToClient.Processed
		lt.mu.Lock()
		if reqGen <= lt.relayAttachGen {
			lt.mu.Unlock()
			return receipt()
		}
		if lt.shutdown || lt.closed.Load() {
			lt.mu.Unlock()
			return 0, nil
		}
		if lt.relayDialInFlight >= 1 {
			lt.relayAttachGen = reqGen
			lt.pendingRelayAttach = &pendingRelayAttach{
				gen:            reqGen,
				streamID:       relayStreamID,
				clientRendered: clientRendered,
			}
			cancelDial := lt.relayDialCancel
			lt.mu.Unlock()
			if cancelDial != nil {
				cancelDial()
			}
			return receipt()
		}
		lt.relayAttachGen = reqGen
		lt.relayDialInFlight = 1
		initial := pendingRelayAttach{
			gen:            reqGen,
			streamID:       relayStreamID,
			clientRendered: clientRendered,
		}
		lt.mu.Unlock()

		if !c.link.Run(func(runCtx context.Context) {
			cur := initial
			finished := false
			defer func() {
				if finished {
					return
				}
				lt.mu.Lock()
				lt.relayDialInFlight = 0
				lt.relayDialCancel = nil
				lt.pendingRelayAttach = nil
				if lt.relayAttachGen > lt.relayGen {
					lt.relayAttachGen = lt.relayGen
				}
				lt.mu.Unlock()
			}()

			for {
				if lt.closed.Load() || lt.ctx.Err() != nil {
					return
				}
				dialCtx, dialCancel := context.WithTimeout(lt.ctx, 20*time.Second)
				lt.mu.Lock()
				if lt.pendingRelayAttach != nil && lt.pendingRelayAttach.gen > cur.gen {
					cur = *lt.pendingRelayAttach
					lt.pendingRelayAttach = nil
					lt.mu.Unlock()
					dialCancel()
					continue
				}
				lt.relayDialCancel = dialCancel
				lt.mu.Unlock()

				if fn := hub.beforeRelayAttachDial.Load(); fn != nil && *fn != nil {
					(*fn)(dialCtx, lt.streamID, cur.gen)
				}
				newPath, err := c.link.Router.OpenStream(dialCtx, transport.StreamRoute{ID: cur.streamID})
				dialCancel()

				lt.mu.Lock()
				lt.relayDialCancel = nil
				if err != nil {
					if lt.pendingRelayAttach != nil {
						cur = *lt.pendingRelayAttach
						lt.pendingRelayAttach = nil
						lt.mu.Unlock()
						continue
					}
					// N5: roll back relayAttachGen if dial failed so a retry at the same or higher gen is accepted.
					if lt.relayAttachGen == cur.gen {
						lt.relayAttachGen = lt.relayGen
					}
					lt.relayDialInFlight = 0
					finished = true
					lt.mu.Unlock()
					return
				}
				if lt.pendingRelayAttach != nil && lt.pendingRelayAttach.gen > cur.gen {
					cur = *lt.pendingRelayAttach
					lt.pendingRelayAttach = nil
					lt.mu.Unlock()
					newPath.Close()
					continue
				}
				lt.mu.Unlock()

				if lt.closed.Load() || lt.ctx.Err() != nil {
					newPath.Close()
					return
				}

				// Hold relayWriteMu across leg install and replay flush so no concurrent
				// sendOutput can write newer seqs onto newPath before replayFrames finish,
				// while keeping lt.mu unlocked across all network I/O.
				lt.relayWriteMu.Lock()
				lt.mu.Lock()
				if lt.shutdown || lt.closed.Load() || lt.ctx.Err() != nil || cur.gen < lt.relayAttachGen || lt.stream.AttachLeg("relay", cur.streamID, hub.instance, cur.gen) != nil {
					lt.mu.Unlock()
					lt.relayWriteMu.Unlock()
					newPath.Close()
				} else {
					oldCancel := lt.relayCancel
					oldPath := lt.relayPath
					lt.relayGen = cur.gen
					lt.relayPath = newPath
					lt.relayLegID = cur.streamID
					lt.pendingFallbackReplay = nil
					lt.pendingFallbackGen = 0
					legCtx, legCancel := context.WithCancel(lt.ctx)
					lt.relayCancel = legCancel
					lt.noteLegStateLocked(hub.now())
					var replayFrames []linkcore.TermFrame
					var replayErr error
					var replayOverflow bool
					replayFrom := cur.clientRendered + 1
					replayTo := lt.outSeq
					if cur.clientRendered < lt.outSeq {
						lt.relayWrittenSeq = cur.clientRendered
						replayFrames, replayErr = lt.collectReplayFramesLocked(uint64(hub.now().UnixMilli()), replayFrom, replayTo)
						replayOverflow = replayErr != nil
						if replayOverflow {
							lt.explicitClosed = true
							lt.relayWrittenSeq = lt.outSeq
						}
					} else {
						lt.relayWrittenSeq = lt.outSeq
					}
					lt.mu.Unlock()

					if oldCancel != nil {
						oldCancel()
					}
					if oldPath != nil {
						oldPath.Close()
					}
					if replayOverflow {
						lt.relayWriteMu.Unlock()
						lt.abortReplayOverflow(newPath, replayFrom, replayTo, replayErr)
						return
					}

					var replayWriteErr error
					for _, f := range replayFrames {
						if lt.closed.Load() || legCtx.Err() != nil {
							replayWriteErr = context.Canceled
							break
						}
						wctx, wcancel := context.WithTimeout(legCtx, 10*time.Second)
						werr := newPath.Write(wctx, f.RawEnvelope)
						wcancel()
						if werr != nil {
							replayWriteErr = werr
							break
						}
						lt.mu.Lock()
						if lt.relayPath == newPath && lt.relayGen == cur.gen {
							lt.noteRelayWrittenLocked(f.Seq)
						}
						lt.mu.Unlock()
					}
					if replayWriteErr != nil {
						shouldCancel := lt.detachRelayLeg(newPath, cur.gen)
						lt.relayWriteMu.Unlock()
						legCancel()
						newPath.Close()
						if shouldCancel {
							lt.cancel()
						}
					} else {
						lt.mu.Lock()
						started := false
						if lt.relayPath == newPath && lt.relayGen == cur.gen {
							started = lt.startWorkerLocked(func() {
								lt.readRelayLeg(legCtx, newPath, cur.gen)
							})
						}
						lt.mu.Unlock()
						lt.relayWriteMu.Unlock()
						if !started {
							legCancel()
							newPath.Close()
						}
					}
				}

				lt.mu.Lock()
				if lt.pendingRelayAttach != nil && !lt.shutdown && !lt.closed.Load() && lt.ctx.Err() == nil {
					cur = *lt.pendingRelayAttach
					lt.pendingRelayAttach = nil
					lt.mu.Unlock()
					continue
				}
				if lt.relayAttachGen > lt.relayGen {
					lt.relayAttachGen = lt.relayGen
				}
				lt.pendingRelayAttach = nil
				lt.relayDialInFlight = 0
				finished = true
				lt.mu.Unlock()
				return
			}
		}) {
			lt.mu.Lock()
			lt.relayDialInFlight = 0
			lt.relayDialCancel = nil
			lt.pendingRelayAttach = nil
			if lt.relayAttachGen > lt.relayGen {
				lt.relayAttachGen = lt.relayGen
			}
			lt.mu.Unlock()
			return 0, nil
		}
		return receipt()

	case linkcore.ControlInputStatus:
		msg, err := linkcore.DecodeInputStatus(o.Payload)
		if err != nil {
			return 0, nil
		}
		lt, ts := hub.getQueryable(msg.Stream, now)
		// A: retired/stopped streams are no longer attachable or accepting inputs;
		// report Available=false so the client enters confirmation/rebuild instead of Live.
		if lt == nil || lt.closed.Load() || ts == nil || ts.PeerID != peerID || ts.Stopped {
			return linkcore.ControlInputStatusReply, linkcore.EncodeInputStatusReply(linkcore.InputStatusReplyMsg{
				Stream:    msg.Stream,
				QueryID:   msg.QueryID,
				Available: false,
				Complete:  true,
			})
		}
		var snap linkcore.TermStatusSnapshot
		if len(msg.SnapshotToken) > 0 {
			tokKey := snapshotCacheKey(msg.Stream, msg.SnapshotToken)
			cached, ok := hub.loadSnapshot(tokKey, msg.Stream, peerID, now)
			if !ok || !linkcore.VerifySnapshotToken(cached.State, msg.SnapshotToken) {
				return linkcore.ControlInputStatusReply, linkcore.EncodeInputStatusReply(linkcore.InputStatusReplyMsg{
					Stream:    msg.Stream,
					QueryID:   msg.QueryID,
					Available: false,
					Complete:  true,
				})
			}
			snap = cached
		} else {
			var ready bool
			lt.mu.Lock()
			snap, ready = ts.QueryStatusPaged(now, hex.EncodeToString(msg.QueryID), msg.FromSeq, msg.Limit, o.Context.Deadline)
			lt.mu.Unlock()
			if !ready {
				return receipt()
			}
			hub.storeSnapshot(snapshotCacheKey(msg.Stream, snap.Token[:]), msg.Stream, peerID, snap, now)
		}
		page := buildInputStatusReplyPage(msg.Stream, msg.QueryID, snap, msg.FromSeq, int(msg.Limit))
		return linkcore.ControlInputStatusReply, linkcore.EncodeInputStatusReply(page)

	case linkcore.ControlAck:
		ack, isStreamAck, err := linkcore.DecodeTermAck(o.Payload)
		if err != nil || !isStreamAck {
			return 0, nil
		}
		lt := hub.getLive(ack.Stream)
		if lt == nil || lt.ownerPeer != peerID {
			return 0, nil
		}
		lt.mu.Lock()
		if ack.Direction == linkcore.TermDirToClient {
			lt.stream.NoteClientOutputAck(ack.State.Processed)
		} else {
			lt.stream.PruneConfirmedDetails(ack.State.Processed)
		}
		lt.mu.Unlock()
		return 0, nil

	case linkcore.ControlReplay:
		msg, err := linkcore.DecodeReplay(o.Payload)
		if err != nil || msg.Direction != linkcore.TermDirToClient {
			return 0, nil
		}
		lt := hub.getLive(msg.Stream)
		if lt == nil || lt.ownerPeer != peerID {
			return 0, nil
		}
		lt.mu.Lock()
		if msg.FromSeq > lt.outSeq {
			lt.mu.Unlock()
			return receipt()
		}
		targetSeq := msg.ThroughSeq
		if targetSeq == 0 || targetSeq > lt.outSeq {
			targetSeq = lt.outSeq
		}
		maxBytes := msg.MaxBytes
		if maxBytes == 0 || maxBytes > linkcore.TermOutputReplayMaxBytes {
			maxBytes = linkcore.TermOutputReplayMaxBytes
		}
		maxFrames := msg.MaxFrames
		if maxFrames == 0 || maxFrames > linkcore.TermOutputReplayMaxFrames {
			maxFrames = linkcore.TermOutputReplayMaxFrames
		}
		frames, rerr := lt.stream.ReplayOutput(uint64(hub.now().UnixMilli()), msg.FromSeq, targetSeq, maxBytes, maxFrames)
		rp := lt.relayPath
		lt.mu.Unlock()
		// D: Normal paginated Replay stopping cleanly at maxFrames/maxBytes is NOT overflow;
		// only abort when the replay window genuinely missed msg.FromSeq or errored.
		if replayPageMissing(frames, msg.FromSeq, rerr) {
			lt.abortReplayOverflow(rp, msg.FromSeq, targetSeq, rerr)
			return receipt()
		}
		for _, f := range frames {
			if !m.peerAuthorized(p) {
				break
			}
			_ = p.enqueueTerm(f.RawEnvelope, hub.now().Add(10*time.Second))
		}
		return receipt()

	case linkcore.ControlBarrier:
		msg, err := linkcore.DecodeBarrier(o.Payload)
		if err != nil {
			return 0, nil
		}
		lt, ts := hub.getQueryable(msg.Stream, now)
		if ts == nil || ts.PeerID != peerID {
			return linkcore.ControlBarrierReply, linkcore.EncodeBarrierReply(linkcore.BarrierReplyMsg{
				Stream:    msg.Stream,
				BarrierID: msg.BarrierID,
				Final:     false,
				Accepted:  false,
			})
		}
		var snap linkcore.TermStatusSnapshot
		var ready bool
		if lt != nil {
			lt.mu.Lock()
			snap, ready = ts.RequestBarrier(now, hex.EncodeToString(msg.BarrierID), msg.StopAdmission)
			if ready && msg.StopAdmission {
				lt.explicitClosed = true
			}
			lt.mu.Unlock()
		} else {
			snap = ts.FreezeSnapshot(now, true)
			ready = true
		}
		if !ready {
			return receipt()
		}
		replyBody := linkcore.EncodeBarrierReply(linkcore.BarrierReplyMsg{
			Stream:    msg.Stream,
			BarrierID: msg.BarrierID,
			State:     snap.State,
			Final:     snap.Final,
			Accepted:  true,
		})
		if lt != nil && msg.StopAdmission {
			lt.cancel()
		}
		return linkcore.ControlBarrierReply, replyBody

	case linkcore.ControlClosePath:
		msg, err := linkcore.DecodeClosePath(o.Payload)
		if err != nil {
			return 0, nil
		}
		lt := hub.getLive(msg.Stream)
		if lt == nil || lt.ownerPeer != peerID {
			return receipt()
		}
		nowT := hub.now()
		lt.mu.Lock()
		if strings.HasPrefix(msg.LegID, "d:") {
			if lt.stream.LegID("direct") == msg.LegID && lt.stream.LegGen("direct") == msg.PathGeneration {
				lt.stream.CloseLeg("direct", msg.PathGeneration)
				if !lt.stream.HasLeg("direct") {
					lt.directGen = 0
					lt.directSession = nil
				}
			}
			if msg.Reason == 1 {
				lt.explicitClosed = true
			}
			lt.noteLegStateLocked(nowT)
			cancelNow := msg.Reason == 1
			lt.mu.Unlock()
			if cancelNow {
				lt.cancel()
			}
			return receipt()
		}
		if lt.relayLegID == msg.LegID || lt.relayLegID == hex.EncodeToString([]byte(msg.LegID)) {
			rc := lt.relayCancel
			rp := lt.relayPath
			lt.relayPath = nil
			lt.relayCancel = nil
			lt.pendingFallbackReplay = nil
			lt.pendingFallbackGen = 0
			lt.stream.CloseLeg("relay", lt.relayGen)
			if msg.Reason == 1 {
				lt.explicitClosed = true
			}
			lt.noteLegStateLocked(nowT)
			cancelNow := msg.Reason == 1 || !lt.phase3Eligible
			lt.mu.Unlock()
			if rc != nil {
				rc()
			}
			if rp != nil {
				rp.Close()
			}
			if cancelNow {
				lt.cancel()
			}
			return receipt()
		}
		lt.mu.Unlock()
		return receipt()
	}
	return 0, nil
}
