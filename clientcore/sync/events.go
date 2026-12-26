package sync

import (
	"cmp"
	"math"
	"slices"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

type eventFetchPhase uint8

const (
	eventFetchNone eventFetchPhase = iota
	eventFetchNewer
	eventFetchTail
	eventFetchPrefix

	EarlierEventsPageLimit = 200
)

type cacheReadTruncateMode uint8

const (
	cacheReadTruncateNewest cacheReadTruncateMode = iota
	cacheReadTruncateAfter
	cacheReadTruncateBefore
)

// truncateCachedWireEvents enforces unsigned 64-bit ascending order, deduplication,
// range bounds, and contiguous gap truncation on cached wire events before decryption.
//   - cacheReadTruncateNewest: contiguous suffix of length <= limit ending at max seq.
//   - cacheReadTruncateAfter:  contiguous prefix of length <= limit starting at boundSeq+1.
//   - cacheReadTruncateBefore: contiguous suffix of length <= limit ending at boundSeq-1.
func truncateCachedWireEvents(events []*v1.StoredEvent, mode cacheReadTruncateMode, boundSeq uint64, limit int) []*v1.StoredEvent {
	if len(events) == 0 || limit <= 0 {
		return nil
	}
	ordered := true
	var prev uint64
	for i, se := range events {
		if se == nil || se.Seq == 0 {
			ordered = false
			break
		}
		if i > 0 && se.Seq <= prev {
			ordered = false
			break
		}
		prev = se.Seq
	}
	if !ordered {
		clean := make([]*v1.StoredEvent, 0, len(events))
		for _, se := range events {
			if se != nil && se.Seq > 0 {
				clean = append(clean, se)
			}
		}
		if len(clean) == 0 {
			return nil
		}
		slices.SortStableFunc(clean, func(a, b *v1.StoredEvent) int {
			return cmp.Compare(a.Seq, b.Seq)
		})
		dedup := clean[:0]
		for _, se := range clean {
			if n := len(dedup); n > 0 && dedup[n-1].Seq == se.Seq {
				dedup[n-1] = se
			} else {
				dedup = append(dedup, se)
			}
		}
		events = dedup
	}

	switch mode {
	case cacheReadTruncateNewest:
		end := len(events) - 1
		start := end
		want := events[end].Seq
		count := 1
		for start > 0 && count < limit && want > 1 {
			if events[start-1].Seq != want-1 {
				break
			}
			start--
			want--
			count++
		}
		return events[start:]

	case cacheReadTruncateAfter:
		if boundSeq == math.MaxUint64 {
			return nil
		}
		want := boundSeq + 1
		start, found := slices.BinarySearchFunc(events, want, func(se *v1.StoredEvent, target uint64) int {
			return cmp.Compare(se.Seq, target)
		})
		if !found {
			return nil
		}
		count := 1
		for start+count < len(events) && count < limit && want < math.MaxUint64 {
			if events[start+count].Seq != want+1 {
				break
			}
			want++
			count++
		}
		return events[start : start+count]

	case cacheReadTruncateBefore:
		if boundSeq <= 1 {
			return nil
		}
		want := boundSeq - 1
		end, found := slices.BinarySearchFunc(events, want, func(se *v1.StoredEvent, target uint64) int {
			return cmp.Compare(se.Seq, target)
		})
		if !found {
			return nil
		}
		start := end
		count := 1
		for start > 0 && count < limit && want > 1 {
			if events[start-1].Seq != want-1 {
				break
			}
			start--
			want--
			count++
		}
		return events[start : end+1]
	}
	return nil
}

// EventBuffer holds the contiguous verified window [windowStartSeq .. windowEndSeq]
// (anchored either at seq=1 when anchorSeq==0, or at a SessionHistorySnapshot with
// ThroughSeq == anchorSeq), out-of-order pending events, and incremental reducer state.
type EventBuffer struct {
	SessionID        string
	windowStartSeq   uint64
	events           []*v1.Event
	anchorSeq        uint64
	anchorSnap       *v1.SessionHistorySnapshot
	pendingSnap      *v1.SessionHistorySnapshot
	cachedRawSnapSeq uint64

	pending          map[uint64]*v1.Event
	verifiedSeqs     map[uint64]bool
	unavailableSeqs  map[uint64]bool
	approxBytesBySeq map[uint64]int64
	approxBytes      int64
	usedAtMs         int64

	errorReason              world.Reason
	fetchErrorReason         world.Reason
	lastFetchErrorWasEarlier bool
	retired                  bool
	tailRequested            bool
	awaitingCache            bool
	backfilling              bool
	fetching                 bool
	refetch                  bool
	loaded                   bool
	retryingCorruptCache     bool

	loadingEarlier         bool
	noEarlierOnServer      bool
	activeEarlierCacheOpID uint64
	activeEarlierFetchOpID uint64
	earlierFetchGen        uint64

	activeCacheOpID    uint64
	activeFetchOpID    uint64
	cacheFirstSeq      uint64
	cacheAfterSeq      uint64
	fetchGen           uint64
	fetchPhase         eventFetchPhase
	fetchCursor        uint64
	endSeq             *uint64
	retryBackoffMs     int64
	silentProbe        bool
	liveAheadSeq       uint64
	liveAheadPolls     int
	liveAheadProbedSeq uint64
	liveAheadProbedEnd uint64

	reducer                 *projection.Reducer
	rev                     uint64
	cachedSnap              *projection.State
	cachedOverlay           *projection.State
	cachedOverlayRev        uint64
	cachedOverlayCheckpoint *v1.LiveSnapshot
}

func newEventBuffer(sid string, agent v1.Agent, monoMs int64) *EventBuffer {
	return &EventBuffer{
		SessionID:        sid,
		pending:          make(map[uint64]*v1.Event),
		verifiedSeqs:     make(map[uint64]bool),
		unavailableSeqs:  make(map[uint64]bool),
		approxBytesBySeq: make(map[uint64]int64),
		usedAtMs:         monoMs,
		reducer:          projection.NewReducer(agent),
	}
}

func (b *EventBuffer) resetContent(agent v1.Agent) {
	b.windowStartSeq = 0
	b.events = nil
	b.anchorSeq = 0
	b.anchorSnap = nil
	b.pendingSnap = nil
	b.cachedRawSnapSeq = 0
	clear(b.pending)
	clear(b.verifiedSeqs)
	clear(b.unavailableSeqs)
	clear(b.approxBytesBySeq)
	b.approxBytes = 0
	b.tailRequested = false
	b.loadingEarlier = false
	b.noEarlierOnServer = false
	b.activeEarlierCacheOpID = 0
	b.activeEarlierFetchOpID = 0
	b.errorReason = world.Reason{}
	b.fetchErrorReason = world.Reason{}
	b.lastFetchErrorWasEarlier = false
	b.loaded = false
	b.retryBackoffMs = 0
	b.silentProbe = false
	b.resetLiveAhead()
	b.reducer = projection.NewReducer(agent)
	b.cachedSnap = nil
	b.cachedOverlay = nil
	b.cachedOverlayCheckpoint = nil
}

func (b *EventBuffer) resetLiveAhead() {
	b.liveAheadSeq = 0
	b.liveAheadPolls = 0
	b.liveAheadProbedSeq = 0
	b.liveAheadProbedEnd = 0
}

func (b *EventBuffer) rebuildReducer(agent v1.Agent) {
	if b.anchorSnap != nil && b.anchorSeq > 0 {
		b.reducer = projection.FromSnapshot(agent, b.anchorSnap)
		for _, ev := range b.events {
			if ev != nil && ev.Seq > b.anchorSeq {
				b.reducer.AppendOne(ev)
			}
		}
	} else {
		b.reducer = projection.NewReducer(agent)
		if len(b.events) > 0 {
			b.reducer.Append(b.events)
		}
	}
	b.cachedSnap = nil
	b.cachedOverlay = nil
	b.cachedOverlayCheckpoint = nil
}

func (b *EventBuffer) hasProjectedHistory() bool {
	if b == nil {
		return false
	}
	return len(b.events) > 0 || (b.anchorSnap != nil && !b.tailRequested)
}

func (b *EventBuffer) windowEndSeq() uint64 {
	if b == nil || len(b.events) == 0 {
		return 0
	}
	return b.windowStartSeq + uint64(len(b.events)-1)
}

func (b *EventBuffer) effectiveEndSeq() uint64 {
	if b == nil {
		return 0
	}
	if len(b.events) > 0 {
		return b.windowEndSeq()
	}
	if b.anchorSnap != nil && !b.tailRequested {
		return b.anchorSeq
	}
	return 0
}

func (b *EventBuffer) expectedNextSeq() uint64 {
	if b == nil {
		return 1
	}
	if len(b.events) > 0 {
		return b.windowEndSeq() + 1
	}
	if b.anchorSnap != nil && b.anchorSeq > 0 {
		return b.anchorSeq + 1
	}
	return 1
}

func (b *EventBuffer) hasSeq(seq uint64) bool {
	if b == nil || seq == 0 {
		return false
	}
	if len(b.events) > 0 && seq >= b.windowStartSeq && seq <= b.windowEndSeq() {
		return true
	}
	_, ok := b.pending[seq]
	return ok
}

func (b *EventBuffer) highestHeldSeq() uint64 {
	best := b.effectiveEndSeq()
	for seq := range b.pending {
		if seq > best {
			best = seq
		}
	}
	return best
}

func (b *EventBuffer) hasServerGap(serverLastSeq uint64) bool {
	if b == nil {
		return false
	}
	end := b.effectiveEndSeq()
	if end < serverLastSeq {
		return true
	}
	for seq := range b.pending {
		if seq <= serverLastSeq && seq > end {
			return true
		}
	}
	return false
}

// PrefixLen returns the highest contiguous anchored sequence number held for session.
func (b *EventBuffer) PrefixLen() uint64 {
	return b.effectiveEndSeq()
}

// WindowStartSeq returns the first sequence number in the contiguous window (0 when empty).
func (b *EventBuffer) WindowStartSeq() uint64 {
	if b == nil || len(b.events) == 0 {
		return 0
	}
	return b.windowStartSeq
}

// WindowEndSeq returns the last sequence number in the contiguous window (0 when empty).
func (b *EventBuffer) WindowEndSeq() uint64 {
	return b.windowEndSeq()
}

// AnchorSeq returns the snapshot through_seq anchoring this buffer (0 for un-snapshotted sessions).
func (b *EventBuffer) AnchorSeq() uint64 {
	if b == nil {
		return 0
	}
	return b.anchorSeq
}

// CanPaginateEarlier reports whether upward pagination before WindowStartSeq can proceed.
func (b *EventBuffer) CanPaginateEarlier() bool {
	return b != nil && b.WindowStartSeq() > 1 && !b.noEarlierOnServer && !b.retired && b.errorReason.IsZero()
}

// PendingCount returns the number of buffered out-of-order events beyond the contiguous window.
func (b *EventBuffer) PendingCount() int {
	if b == nil {
		return 0
	}
	return len(b.pending)
}

// IsLoaded reports whether the buffer has an anchored contiguous window up to server last_seq with no errors.
func (b *EventBuffer) IsLoaded() bool {
	return b != nil && b.loaded
}

// IsRetired reports whether records were retired across recovery.
func (b *EventBuffer) IsRetired() bool {
	return b != nil && b.retired
}

// ShownEvents returns the events currently displayable for this session.
func (b *EventBuffer) ShownEvents() []*v1.Event {
	if b == nil {
		return nil
	}
	if !b.tailRequested || len(b.pending) == 0 {
		return b.events
	}
	tailStart, tailEnd := b.pendingContiguousTail()
	if tailEnd == 0 {
		return b.events
	}
	out := make([]*v1.Event, 0, int(tailEnd-tailStart+1))
	for seq := tailStart; seq <= tailEnd; seq++ {
		if ev := b.pending[seq]; ev != nil {
			out = append(out, ev)
		}
	}
	return out
}

func (b *EventBuffer) pendingContiguousTail() (uint64, uint64) {
	var maxSeq uint64
	for seq := range b.pending {
		if seq > maxSeq {
			maxSeq = seq
		}
	}
	if maxSeq == 0 {
		return 0, 0
	}
	start := maxSeq
	for start > 1 {
		if _, ok := b.pending[start-1]; !ok {
			break
		}
		start--
	}
	return start, maxSeq
}

func (b *EventBuffer) dropApproxRange(evs []*v1.Event) {
	for _, ev := range evs {
		if ev == nil {
			continue
		}
		if prev, ok := b.approxBytesBySeq[ev.Seq]; ok {
			b.approxBytes -= prev
			delete(b.approxBytesBySeq, ev.Seq)
		}
		delete(b.verifiedSeqs, ev.Seq)
		delete(b.unavailableSeqs, ev.Seq)
	}
}

// applyVerifiedSnapshot anchors b at snap.ThroughSeq when pending/held events allow,
// returning true if b's projected window or reducer changed.
func (b *EventBuffer) applyVerifiedSnapshot(snap *v1.SessionHistorySnapshot, agent v1.Agent) bool {
	if b == nil || snap == nil || snap.ThroughSeq == 0 {
		return false
	}
	k := snap.ThroughSeq

	// Already anchored with a contiguous window: never discard b.events or jump over a gap.
	if len(b.events) > 0 && !b.tailRequested {
		if b.windowEndSeq() >= k && (k == math.MaxUint64 || b.windowStartSeq <= k+1) {
			if b.anchorSnap == nil && b.windowStartSeq == 1 {
				// Full [1..N] prefix already held; keep anchorSeq = 0 without truncating events.
				return false
			}
			if k > b.anchorSeq {
				b.anchorSeq = k
				b.anchorSnap = snap
				b.pendingSnap = nil
				b.rebuildReducer(agent)
				return true
			}
			return false
		}
		if k > b.windowEndSeq() && b.anchorSnap != nil && (b.pendingSnap == nil || k >= b.pendingSnap.ThroughSeq) {
			b.pendingSnap = snap
		}
		return false
	}

	tailStart, tailEnd := b.pendingContiguousTail()
	if tailEnd > 0 {
		switch {
		case (k == math.MaxUint64 || tailStart <= k+1) && k <= tailEnd:
			// Pending contiguous tail covers (k .. tailEnd]: promote directly into b.events!
			if len(b.events) > 0 {
				b.dropApproxRange(b.events)
			}
			promoted := make([]*v1.Event, int(tailEnd-tailStart+1))
			for seq := tailStart; seq <= tailEnd; seq++ {
				promoted[seq-tailStart] = b.pending[seq]
				delete(b.pending, seq)
			}
			for seq := range b.pending {
				if seq < tailStart {
					if prev, ok := b.approxBytesBySeq[seq]; ok {
						b.approxBytes -= prev
						delete(b.approxBytesBySeq, seq)
					}
					delete(b.verifiedSeqs, seq)
					delete(b.unavailableSeqs, seq)
					delete(b.pending, seq)
				}
			}
			b.windowStartSeq = tailStart
			b.events = promoted
			b.anchorSeq = k
			b.anchorSnap = snap
			b.pendingSnap = nil
			if len(b.pending) == 0 {
				b.tailRequested = false
			}
			b.rebuildReducer(agent)
			return true

		case k > tailEnd:
			// Snapshot is ahead of the partial tail received so far; promote once newer tail pages arrive.
			if b.pendingSnap == nil || k >= b.pendingSnap.ThroughSeq {
				b.pendingSnap = snap
			}
			return false

		case tailStart > 1 && k < tailStart-1:
			// Gap (k .. tailStart-1] remains; anchor at k so backfill starts at after_seq = k instead of 0!
			if k > b.anchorSeq {
				if len(b.events) > 0 && b.windowEndSeq() < k {
					b.dropApproxRange(b.events)
					b.events = nil
					b.windowStartSeq = 0
				}
				b.anchorSeq = k
				b.anchorSnap = snap
				b.pendingSnap = nil
				b.rebuildReducer(agent)
				return true
			}
			return false
		}
	}

	// No pending events (e.g. after_seq == k == ServerLastSeq).
	if len(b.events) == 0 && k > b.anchorSeq {
		b.anchorSeq = k
		b.anchorSnap = snap
		b.pendingSnap = nil
		b.tailRequested = false
		b.rebuildReducer(agent)
		return true
	}
	return false
}

func (b *EventBuffer) tryPromotePendingSnapshot(agent v1.Agent) bool {
	if b == nil || b.pendingSnap == nil {
		return false
	}
	return b.applyVerifiedSnapshot(b.pendingSnap, agent)
}

// Buffer returns the active EventBuffer for sid, if cached in memory.
func (e *Engine) Buffer(sid string) *EventBuffer {
	return e.buffers[sid]
}

func (e *Engine) emitSetSessionOpen(ctx *StepContext, sid string, open bool) {
	if e.demoMode || sid == "" {
		return
	}
	if open {
		if e.cacheOpenSessions[sid] {
			return
		}
		e.cacheOpenSessions[sid] = true
	} else {
		delete(e.cacheOpenSessions, sid)
	}
	ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_CacheWrite{
		CacheWrite: &corev1.CacheWriteEffect{
			Kind: &corev1.CacheWriteEffect_SetSessionOpen{
				SetSessionOpen: &corev1.CacheSessionOpen{SessionId: sid, Open: open},
			},
		},
	}}),
	)
}

func (e *Engine) releaseAllCacheOpenSessions(ctx *StepContext) {
	if len(e.cacheOpenSessions) == 0 {
		return
	}
	sids := make([]string, 0, len(e.cacheOpenSessions))
	for sid := range e.cacheOpenSessions {
		sids = append(sids, sid)
	}
	slices.Sort(sids)
	clear(e.cacheOpenSessions)
	if e.demoMode {
		return
	}
	for _, sid := range sids {
		ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_CacheWrite{
			CacheWrite: &corev1.CacheWriteEffect{
				Kind: &corev1.CacheWriteEffect_SetSessionOpen{
					SetSessionOpen: &corev1.CacheSessionOpen{SessionId: sid, Open: false},
				},
			},
		}}),
		)
	}
}

func (e *Engine) assertWatchedCacheOpenSessions(ctx *StepContext) {
	if e.demoMode || len(e.watchedSessions) == 0 {
		return
	}
	sids := make([]string, 0, len(e.watchedSessions))
	for sid := range e.watchedSessions {
		if !e.cacheOpenSessions[sid] {
			sids = append(sids, sid)
		}
	}
	slices.Sort(sids)
	for _, sid := range sids {
		e.emitSetSessionOpen(ctx, sid, true)
	}
}

func (e *Engine) handleSessionWatch(ctx *StepContext, ev *corev1.SessionWatchEvent) {
	if ev == nil || ev.SessionId == "" {
		return
	}
	sid := ev.SessionId
	if ev.Watched {
		e.watchedSessions[sid] = true
		e.emitSetSessionOpen(ctx, sid, true)
		if b := e.buffers[sid]; b != nil {
			b.usedAtMs = e.monoMs
			if !b.fetching && !b.awaitingCache && e.running && e.w.World.Connection == lists.ConnConnected {
				e.startFetchEvents(ctx, sid)
			}
		} else if e.sessions[sid] != nil {
			e.startLoadEvents(ctx, sid)
		}
	} else {
		delete(e.watchedSessions, sid)
		if e.cacheOpenSessions[sid] {
			e.emitSetSessionOpen(ctx, sid, false)
		}
		if b := e.buffers[sid]; b != nil {
			b.usedAtMs = e.monoMs
			e.clearEventsRetry(ctx, sid, b)
			b.resetLiveAhead()
		} else {
			e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_EVENTS_RETRY, sid)
		}
		e.trimHistory(ctx)
	}
	e.updateLivePollers(ctx)
	e.syncDirectWatched(ctx)
	if ev.Watched {
		ctx.Dirty.MarkSessionData()
	}
}

func (e *Engine) retryEvents(ctx *StepContext, sid string) {
	if sid == "" || e.sessions[sid] == nil {
		return
	}
	b := e.buffers[sid]
	if b == nil {
		e.startLoadEvents(ctx, sid)
		return
	}
	b.fetchErrorReason = world.Reason{}
	b.lastFetchErrorWasEarlier = false
	if !b.retired {
		b.errorReason = world.Reason{}
	}
	e.clearEventsRetry(ctx, sid, b)
	b.resetLiveAhead()
	e.startFetchEvents(ctx, sid)
	ctx.Dirty.MarkSessionData()
}

func (e *Engine) bumpRev(b *EventBuffer) {
	e.nextEventRev++
	if b != nil {
		b.rev = e.nextEventRev
	}
}

func (e *Engine) markSessionRetired(sid string) {
	b := e.buffers[sid]
	if b == nil {
		return
	}
	b.retired = true
	b.loadingEarlier = false
	b.errorReason = world.Reason{Kind: world.ReasonHistoryKeysUnavailable}
	e.bumpRev(b)
}

func (e *Engine) canUseSessionSnapshotCache(machineID string) bool {
	if e.removed {
		return false
	}
	if machineID == "" || !e.security.Loaded {
		return true
	}
	if !e.security.IsMember {
		return false
	}
	return e.security.TrustedMachines[machineID] || e.security.ArchiveMachines[machineID]
}

func (b *EventBuffer) addApproxBytes(seq uint64, bytes int64) {
	if bytes <= 0 {
		return
	}
	if prev, ok := b.approxBytesBySeq[seq]; ok {
		b.approxBytes -= prev
	}
	b.approxBytesBySeq[seq] = bytes
	b.approxBytes += bytes
}

type idleEntry struct {
	sid string
	buf *EventBuffer
}

func (e *Engine) trimHistory(ctx *StepContext) {
	if e.demoMode {
		for sid := range e.buffers {
			if e.sessions[sid] == nil {
				delete(e.buffers, sid)
			}
		}
		return
	}
	var idle []idleEntry
	var totalBytes int64
	for sid, b := range e.buffers {
		if e.watchedSessions[sid] {
			continue
		}
		idle = append(idle, idleEntry{sid: sid, buf: b})
		totalBytes += b.approxBytes
	}
	slices.SortFunc(idle, func(a, b idleEntry) int {
		return cmp.Or(cmp.Compare(a.buf.usedAtMs, b.buf.usedAtMs), cmp.Compare(a.sid, b.sid))
	})
	count := len(idle)
	for _, it := range idle {
		missingSession := e.sessions[it.sid] == nil
		expired := e.monoMs-it.buf.usedAtMs >= HistoryIdleMs
		if missingSession || count > HistoryIdleCount || totalBytes > HistoryIdleBytes || expired {
			delete(e.buffers, it.sid)
			count--
			totalBytes -= it.buf.approxBytes
		}
	}
	if count > 0 && e.running && !e.isTimerActive(corev1.TimerKind_TIMER_KIND_HISTORY_SWEEP, "") {
		e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_HISTORY_SWEEP, "", HistorySweepIntervalMs)
	}
}
