package relay

import (
	"context"
	"encoding/hex"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/linkcore"
)

var (
	errInvalidStreamID               = errors.New("invalid stream ID")
	errTerminalOutputPathUnavailable = errors.New("terminal output path unavailable")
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
