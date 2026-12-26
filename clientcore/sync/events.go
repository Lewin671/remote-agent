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
	"google.golang.org/protobuf/proto"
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

// HasSeq reports whether seq exists in either the contiguous window or pending map.
func (b *EventBuffer) HasSeq(seq uint64) bool {
	return b != nil && b.hasSeq(seq)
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

func (e *Engine) startLoadEvents(ctx *StepContext, sid string) {
	s := e.sessions[sid]
	if s == nil {
		return
	}
	if b := e.buffers[sid]; b != nil {
		return
	}
	var agent v1.Agent
	if s.Info != nil {
		agent = s.Info.Agent
	}
	b := newEventBuffer(sid, agent, e.monoMs)
	e.bumpRev(b)
	if s.RetiredHistory || e.demoSessionRetired[sid] {
		b.retired = true
		b.errorReason = world.Reason{Kind: world.ReasonHistoryKeysUnavailable}
		e.buffers[sid] = b
		ctx.Dirty.MarkSessionData()
		return
	}
	e.buffers[sid] = b
	if e.demoMode {
		b.loaded = true
		b.awaitingCache = false
		if errMsg := e.demoSessionLoadError[sid]; errMsg != "" {
			b.errorReason = world.PlainReason(errMsg)
			b.fetchErrorReason = world.PlainReason(errMsg)
		}
		ctx.Dirty.MarkSessionData()
		return
	}
	b.awaitingCache = true
	b.activeCacheOpID = e.allocOpID()
	ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_CacheRead{
		CacheRead: &corev1.CacheReadEffect{
			Kind: &corev1.CacheReadEffect_Events{
				Events: &corev1.CacheReadEvents{
					OpId:            b.activeCacheOpID,
					SessionId:       sid,
					Newest:          true,
					Limit:           CacheEventPageSize,
					IncludeSnapshot: true,
				},
			},
		},
	}}),
	)
	e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_HISTORY_SWEEP, "", HistorySweepIntervalMs)
	ctx.Dirty.MarkSessionData()
}

func (e *Engine) handleCacheEventsLoaded(ctx *StepContext, ev *corev1.CacheEventsLoadedEvent) {
	if ev == nil || ev.SessionId == "" {
		return
	}
	b := e.buffers[ev.SessionId]
	if b == nil {
		return
	}
	if ev.OpId != 0 && ev.OpId == b.activeEarlierCacheOpID {
		e.handleEarlierCacheLoaded(ctx, ev, b)
		return
	}
	if ev.OpId != b.activeCacheOpID {
		return
	}
	b.activeCacheOpID = 0
	s := e.sessions[ev.SessionId]
	var agent v1.Agent
	if s != nil && s.Info != nil {
		agent = s.Info.Agent
	}

	if ev.Error != "" {
		e.dropCorruptCacheAndRefetch(ctx, ev.SessionId, b, agent)
		return
	}

	wasBackfilling := b.backfilling
	var machineID string
	if s != nil {
		machineID = s.MachineID
	}
	wireEvents := make([]*v1.StoredEvent, 0, len(ev.RawEvents))
	var highestRawSeq uint64
	for _, raw := range ev.RawEvents {
		if len(raw) == 0 {
			continue
		}
		var se v1.StoredEvent
		if err := proto.Unmarshal(raw, &se); err != nil {
			e.dropCorruptCacheAndRefetch(ctx, ev.SessionId, b, agent)
			return
		}
		if se.Seq > highestRawSeq {
			highestRawSeq = se.Seq
		}
		wireEvents = append(wireEvents, &se)
	}
	if !wasBackfilling && s != nil && highestRawSeq > s.LastSeq {
		e.dropCorruptCacheAndRefetch(ctx, ev.SessionId, b, agent)
		return
	}
	if wasBackfilling {
		wireEvents = truncateCachedWireEvents(wireEvents, cacheReadTruncateAfter, b.cacheAfterSeq, int(CacheEventPageSize))
	} else {
		wireEvents = truncateCachedWireEvents(wireEvents, cacheReadTruncateNewest, 0, int(CacheEventPageSize))
	}
	rawLen := len(wireEvents)
	var firstSeq, lastSeq uint64
	if rawLen > 0 && wireEvents[0] != nil {
		firstSeq = wireEvents[0].Seq
	}
	if rawLen > 0 && wireEvents[rawLen-1] != nil {
		lastSeq = wireEvents[rawLen-1].Seq
	}
	var snapEnv *v1.Envelope
	if !wasBackfilling && len(ev.RawSnapshot) > 0 && e.canUseSessionSnapshotCache(machineID) {
		var parsed v1.Envelope
		if err := proto.Unmarshal(ev.RawSnapshot, &parsed); err != nil {
			e.dropCorruptCacheAndRefetch(ctx, ev.SessionId, b, agent)
			return
		}
		snapEnv = &parsed
	}
	e.openWireStoredEventsTag(ctx, ev.SessionId, machineID, wireEvents, true, &pendingSecOp{
		kind: secOpStoredEvents, eventsKind: storedEventsCache, sid: ev.SessionId,
		stored: wireEvents, snapEnv: snapEnv, rawSnapBytes: ev.RawSnapshot,
		lifeGen: e.lifecycleGen, b: b, agent: agent,
		wasBackfilling: wasBackfilling, rawCount: rawLen, firstSeq: firstSeq, lastSeq: lastSeq,
	})
}

func (e *Engine) finishCacheEventsLoaded(
	ctx *StepContext,
	sid string,
	b *EventBuffer,
	s *SessionEntry,
	agent v1.Agent,
	wasBackfilling bool,
	rawCount int,
	firstSeq, lastSeq uint64,
	items []decodedEventItem,
	decodedSnap *v1.SessionHistorySnapshot,
	snapBroken, snapRetired bool,
) {
	if snapRetired {
		b.retired = true
		b.awaitingCache = false
		b.backfilling = false
		b.errorReason = world.Reason{Kind: world.ReasonHistoryKeysUnavailable}
		if s != nil {
			s.RetiredHistory = true
		}
		e.bumpRev(b)
		ctx.Dirty.MarkSessionData()
		return
	}
	if snapBroken {
		e.dropCorruptCacheAndRefetch(ctx, sid, b, agent)
		return
	}

	ok := e.ingestDecodedEvents(ctx, sid, b, items, false, false, true, !wasBackfilling)
	if b.retired {
		b.awaitingCache = false
		b.backfilling = false
		e.bumpRev(b)
		ctx.Dirty.MarkSessionData()
		return
	}
	if !ok {
		e.dropCorruptCacheAndRefetch(ctx, sid, b, agent)
		return
	}

	if decodedSnap != nil && decodedSnap.ThroughSeq > 0 {
		var mid string
		if s != nil {
			mid = s.MachineID
		}
		if e.canUseSessionSnapshotCache(mid) {
			b.cachedRawSnapSeq = max(b.cachedRawSnapSeq, decodedSnap.ThroughSeq)
			if b.applyVerifiedSnapshot(decodedSnap, agent) {
				e.bumpRev(b)
				if s != nil {
					if e.refreshSessionPending(s) {
						ctx.Dirty.Add(true, true, false)
					}
					ctx.Dirty.MarkSessionData()
				}
			}
		}
	}

	if !wasBackfilling {
		b.awaitingCache = false
		if b.anchorSnap != nil {
			if len(b.events) == 0 && b.anchorSeq < math.MaxUint64 && firstSeq > b.anchorSeq+1 {
				b.tailRequested = true
				b.backfilling = true
				b.cacheFirstSeq = firstSeq
				b.cacheAfterSeq = b.anchorSeq
				e.requestNextCacheBackfill(ctx, sid, b)
				e.reconcileCatchUp(ctx, sid)
				ctx.Dirty.MarkSessionData()
				return
			}
			if s != nil && !b.hasServerGap(s.ServerLastSeq) && b.errorReason.IsZero() {
				b.loaded = true
			}
			if e.running && e.w.World.Connection == lists.ConnConnected {
				e.startFetchEvents(ctx, sid)
			}
			e.trimHistory(ctx)
			ctx.Dirty.MarkSessionData()
			return
		}
		if rawCount >= int(CacheEventPageSize) && firstSeq > 1 {
			b.tailRequested = true
			b.backfilling = true
			b.cacheFirstSeq = firstSeq
			b.cacheAfterSeq = 0
			e.requestNextCacheBackfill(ctx, sid, b)
			e.reconcileCatchUp(ctx, sid)
			ctx.Dirty.MarkSessionData()
			return
		}
		if s != nil && len(b.events) > 0 && !b.hasServerGap(s.ServerLastSeq) && b.errorReason.IsZero() {
			b.loaded = true
		}
		if e.running && e.w.World.Connection == lists.ConnConnected {
			e.startFetchEvents(ctx, sid)
		}
		e.trimHistory(ctx)
		ctx.Dirty.MarkSessionData()
		return
	}

	if rawCount < int(CacheEventPageSize) || lastSeq <= b.cacheAfterSeq || lastSeq == math.MaxUint64 || lastSeq+1 >= b.cacheFirstSeq {
		b.backfilling = false
		b.awaitingCache = false
		if s != nil && !b.hasServerGap(s.ServerLastSeq) && b.errorReason.IsZero() {
			b.loaded = true
		}
		e.reconcileCatchUp(ctx, sid)
		e.trimHistory(ctx)
		if s != nil && e.refreshSessionPending(s) {
			ctx.Dirty.Add(true, true, false)
		}
		ctx.Dirty.MarkSessionData()
		return
	}
	b.cacheAfterSeq = lastSeq
	e.requestNextCacheBackfill(ctx, sid, b)
	// Keep intermediate backfill pages silent while tailRequested keeps tail visible.
	if !b.tailRequested {
		if s != nil && e.refreshSessionPending(s) {
			ctx.Dirty.Add(true, true, false)
		}
		ctx.Dirty.MarkSessionData()
	}
}

func (e *Engine) requestNextCacheBackfill(ctx *StepContext, sid string, b *EventBuffer) {
	b.awaitingCache = true
	b.activeCacheOpID = e.allocOpID()
	ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_CacheRead{
		CacheRead: &corev1.CacheReadEffect{
			Kind: &corev1.CacheReadEffect_Events{
				Events: &corev1.CacheReadEvents{
					OpId:      b.activeCacheOpID,
					SessionId: sid,
					Newest:    false,
					AfterSeq:  b.cacheAfterSeq,
					Limit:     CacheEventPageSize,
				},
			},
		},
	}}),
	)
}

func (e *Engine) dropCorruptCacheAndRefetch(ctx *StepContext, sid string, b *EventBuffer, agent v1.Agent) {
	ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_CacheDelete{
		CacheDelete: &corev1.CacheDeleteEffect{
			Kind: &corev1.CacheDeleteEffect_DropEventsSessionId{DropEventsSessionId: sid},
		},
	}}),
	)
	b.resetContent(agent)
	e.bumpRev(b)
	b.retryingCorruptCache = true
	b.awaitingCache = false
	b.backfilling = false
	if e.running && e.w.World.Connection == lists.ConnConnected {
		e.startFetchEvents(ctx, sid)
	}
	ctx.Dirty.MarkSessionData()
}

func (e *Engine) reconcileCatchUp(ctx *StepContext, sid string) {
	if sid == "" || e.demoMode {
		return
	}
	b := e.buffers[sid]
	s := e.sessions[sid]
	if b == nil || s == nil || b.retired || !b.errorReason.IsZero() {
		return
	}
	if !e.running || e.w.World.Connection != lists.ConnConnected {
		return
	}
	if !e.watchedSessions[sid] && b.loaded {
		return
	}
	needsCatchUp := false
	if b.backfilling {
		needsCatchUp = s.ServerLastSeq > b.highestHeldSeq()
	} else {
		needsCatchUp = b.hasServerGap(s.ServerLastSeq) || !b.loaded
	}
	if !needsCatchUp {
		b.refetch = false
		e.clearEventsRetry(ctx, sid, b)
		return
	}
	if b.fetching || (b.awaitingCache && !b.backfilling) {
		b.refetch = true
		return
	}
	e.startFetchEvents(ctx, sid)
}

func (e *Engine) clearEventsRetry(ctx *StepContext, sid string, b *EventBuffer) {
	if b != nil {
		b.retryBackoffMs = 0
	}
	e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_EVENTS_RETRY, sid)
}

func (e *Engine) cancelAllEventsRetries(ctx *StepContext) {
	var keys []string
	for tk := range e.timers {
		if tk.kind == corev1.TimerKind_TIMER_KIND_EVENTS_RETRY {
			keys = append(keys, tk.key)
		}
	}
	slices.Sort(keys)
	for _, sid := range keys {
		e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_EVENTS_RETRY, sid)
	}
	for _, b := range e.buffers {
		if b != nil {
			b.retryBackoffMs = 0
		}
	}
}

func (e *Engine) scheduleEventsRetry(ctx *StepContext, sid string, b *EventBuffer, s *SessionEntry) {
	if b == nil || s == nil || b.retired || !b.errorReason.IsZero() {
		return
	}
	if !e.running || !e.foreground || e.w.World.Connection != lists.ConnConnected || !e.watchedSessions[sid] {
		return
	}
	if !b.hasServerGap(s.ServerLastSeq) && b.loaded {
		return
	}
	wait := b.retryBackoffMs
	if wait <= 0 {
		wait = EventsRetryInitialMs
	}
	b.retryBackoffMs = min(wait*2, EventsRetryMaxMs)
	e.scheduleTimer(ctx, corev1.TimerKind_TIMER_KIND_EVENTS_RETRY, sid, wait)
}

func (e *Engine) onEventsRetryTimer(ctx *StepContext, sid string) {
	if !e.running || !e.foreground || e.w.World.Connection != lists.ConnConnected {
		return
	}
	if !e.watchedSessions[sid] {
		return
	}
	e.reconcileCatchUp(ctx, sid)
}

func (e *Engine) startSilentProbeEvents(ctx *StepContext, sid string) {
	b := e.buffers[sid]
	s := e.sessions[sid]
	if b == nil || s == nil || !e.running || e.demoMode || e.w.World.Connection != lists.ConnConnected {
		return
	}
	if b.retired || !b.errorReason.IsZero() || b.fetching || b.awaitingCache || b.backfilling {
		return
	}
	b.fetching = true
	b.refetch = false
	b.silentProbe = true
	b.fetchGen = e.lifecycleGen
	b.endSeq = nil
	b.fetchPhase = eventFetchPrefix
	cursorBase := b.expectedNextSeq() - 1
	b.fetchCursor = cursorBase
	e.emitGetEvents(ctx, sid, b, cursorBase, false)
}

func (e *Engine) startFetchEvents(ctx *StepContext, sid string) {
	b := e.buffers[sid]
	s := e.sessions[sid]
	if b == nil || s == nil || !e.running || e.w.World.Connection != lists.ConnConnected {
		return
	}
	if b.retired {
		return
	}
	if e.demoMode {
		b.loaded = true
		b.awaitingCache = false
		b.fetching = false
		if errMsg := e.demoSessionLoadError[sid]; errMsg != "" {
			b.errorReason = world.PlainReason(errMsg)
			b.fetchErrorReason = world.PlainReason(errMsg)
		}
		ctx.Dirty.MarkSessionData()
		return
	}
	if b.fetching || (b.awaitingCache && !b.backfilling) {
		b.refetch = true
		return
	}
	e.cancelTimer(ctx, corev1.TimerKind_TIMER_KIND_EVENTS_RETRY, sid)
	b.fetching = true
	b.refetch = false
	b.silentProbe = false
	b.fetchGen = e.lifecycleGen
	b.endSeq = nil
	b.fetchErrorReason = world.Reason{}
	b.lastFetchErrorWasEarlier = false

	if b.backfilling {
		latest := s.ServerLastSeq
		held := b.highestHeldSeq()
		if latest <= held {
			b.fetching = false
			b.fetchPhase = eventFetchNone
			b.silentProbe = false
			e.reconcileCatchUp(ctx, sid)
			return
		}
		cursor := held
		includeSnap := false
		if len(b.events) == 0 && latest > uint64(EventsPageLimit) && latest-uint64(EventsPageLimit) > held {
			cursor = latest - uint64(EventsPageLimit)
			b.tailRequested = true
			includeSnap = b.anchorSnap == nil && b.pendingSnap == nil
		}
		b.fetchPhase = eventFetchNewer
		b.fetchCursor = cursor
		e.emitGetEvents(ctx, sid, b, cursor, includeSnap)
		return
	}

	latest := s.ServerLastSeq
	cursorBase := b.expectedNextSeq() - 1
	if len(b.events) == 0 && latest > uint64(EventsPageLimit) && latest-uint64(EventsPageLimit) > cursorBase && b.errorReason.IsZero() {
		after := latest - uint64(EventsPageLimit)
		if !allTailHeld(b, after, uint64(EventsPageLimit)) {
			b.tailRequested = true
			b.fetchPhase = eventFetchTail
			b.fetchCursor = after
			e.emitGetEvents(ctx, sid, b, after, true)
			return
		}
	}

	b.fetchPhase = eventFetchPrefix
	b.fetchCursor = cursorBase
	includeSnap := latest >= 200 && latest-200 >= b.cachedRawSnapSeq
	e.emitGetEvents(ctx, sid, b, cursorBase, includeSnap)
}

func allTailHeld(b *EventBuffer, after, pageSize uint64) bool {
	end := b.effectiveEndSeq()
	start := b.WindowStartSeq()
	for n := uint64(1); n <= pageSize; n++ {
		seq := after + n
		if start > 0 && seq >= start && seq <= end {
			continue
		}
		if _, ok := b.pending[seq]; !ok {
			return false
		}
	}
	return true
}

func (e *Engine) emitGetEvents(ctx *StepContext, sid string, b *EventBuffer, after uint64, includeSnapshot bool) {
	b.activeFetchOpID = e.allocOpID()
	e.emitRelayRpc(
		ctx,
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_EVENTS,
		e.cachedToken,
		relayRpcDefaultTimeoutMs,
		"",
		mustMarshal((&v1.GetEventsRequest{
			SessionId:       sid,
			AfterSeq:        after,
			Limit:           EventsPageLimit,
			IncludeSnapshot: includeSnapshot,
		})),
		&pendingRelayRpc{kind: relayRpcEvents, opID: b.activeFetchOpID, sid: sid},
	)
}

func (e *Engine) handleEventsPageFetched(ctx *StepContext, ev eventsPageResult) {
	if ev.SessionID == "" {
		return
	}
	b := e.buffers[ev.SessionID]
	s := e.sessions[ev.SessionID]
	if b == nil || !b.fetching || ev.OpID != b.activeFetchOpID {
		return
	}
	b.activeFetchOpID = 0
	if !e.running || b.fetchGen != e.lifecycleGen || s == nil {
		b.fetching = false
		b.fetchPhase = eventFetchNone
		b.silentProbe = false
		if e.running && s != nil {
			e.reconcileCatchUp(ctx, ev.SessionID)
		}
		return
	}
	if ev.Error != "" {
		wasSilent := b.silentProbe
		wasRefetch := b.refetch
		b.fetching = false
		b.fetchPhase = eventFetchNone
		b.silentProbe = false
		b.refetch = false
		b.retryingCorruptCache = false
		if wasSilent {
			e.reconcileCatchUp(ctx, ev.SessionID)
			return
		}
		b.fetchErrorReason = world.Reason{Kind: world.ReasonHistoryLoadFailed}
		b.lastFetchErrorWasEarlier = false
		if b.hasServerGap(s.ServerLastSeq) {
			b.loaded = false
		}
		if wasRefetch {
			e.reconcileCatchUp(ctx, ev.SessionID)
		} else {
			e.scheduleEventsRetry(ctx, ev.SessionID, b, s)
		}
		ctx.Dirty.MarkSessionData()
		return
	}

	var lastSeq uint64
	if len(ev.WireEvents) > 0 && ev.WireEvents[len(ev.WireEvents)-1] != nil {
		lastSeq = ev.WireEvents[len(ev.WireEvents)-1].Seq
	}
	var rawSnapBytes []byte
	if ev.WireSnapshot != nil {
		rawSnapBytes, _ = proto.Marshal(ev.WireSnapshot)
	}
	e.openWireStoredEventsTag(ctx, ev.SessionID, s.MachineID, ev.WireEvents, true, &pendingSecOp{
		kind: secOpStoredEvents, eventsKind: storedEventsPage, sid: ev.SessionID,
		stored: ev.WireEvents, snapEnv: ev.WireSnapshot, rawSnapBytes: rawSnapBytes,
		lifeGen: e.lifecycleGen, b: b, more: ev.More, hasEarlier: ev.HasEarlier, lastSeq: lastSeq,
	})
}

func (e *Engine) finishEventsPageFetched(
	ctx *StepContext,
	sid string,
	b *EventBuffer,
	s *SessionEntry,
	more bool,
	lastSeq uint64,
	items []decodedEventItem,
	decodedSnap *v1.SessionHistorySnapshot,
	snapBroken, snapRetired bool,
	rawSnapBytes []byte,
) {
	if snapRetired {
		b.retired = true
		s.RetiredHistory = true
		b.errorReason = world.Reason{Kind: world.ReasonHistoryKeysUnavailable}
		b.fetching = false
		b.fetchPhase = eventFetchNone
		b.silentProbe = false
		b.retryingCorruptCache = false
		e.clearEventsRetry(ctx, sid, b)
		e.bumpRev(b)
		ctx.Dirty.MarkSessionData()
		return
	}
	if snapBroken {
		b.errorReason = world.Reason{Kind: world.ReasonInvalidCiphertext}
		b.fetching = false
		b.fetchPhase = eventFetchNone
		b.silentProbe = false
		b.retryingCorruptCache = false
		e.clearEventsRetry(ctx, sid, b)
		e.bumpRev(b)
		ctx.Dirty.MarkSessionData()
		return
	}

	wasTailPrefix := b.fetchPhase == eventFetchPrefix && b.tailRequested
	prevEnd := b.expectedNextSeq() - 1
	e.ingestDecodedEvents(ctx, sid, b, items, false, true, true, !wasTailPrefix)

	var agent v1.Agent
	if s.Info != nil {
		agent = s.Info.Agent
	}
	if b.errorReason.IsZero() {
		anchored := false
		if decodedSnap != nil && decodedSnap.ThroughSeq > 0 {
			if b.applyVerifiedSnapshot(decodedSnap, agent) {
				anchored = true
			}
			if len(rawSnapBytes) > 0 && decodedSnap.ThroughSeq > b.cachedRawSnapSeq && e.canUseSessionSnapshotCache(s.MachineID) {
				b.cachedRawSnapSeq = decodedSnap.ThroughSeq
				ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_CacheWrite{
					CacheWrite: &corev1.CacheWriteEffect{
						Kind: &corev1.CacheWriteEffect_WriteStoredEvents{
							WriteStoredEvents: &corev1.CacheWriteStoredEvents{
								SessionId:   sid,
								RawSnapshot: rawSnapBytes,
							},
						},
					},
				}}),
				)
			}
		} else if b.tryPromotePendingSnapshot(agent) {
			anchored = true
		}
		if anchored {
			e.bumpRev(b)
			if e.refreshSessionPending(s) {
				ctx.Dirty.Add(true, true, false)
			}
			ctx.Dirty.MarkSessionData()
		}
	}

	if !wasTailPrefix || !b.tailRequested || !b.errorReason.IsZero() {
		if wasTailPrefix && e.refreshSessionPending(s) {
			ctx.Dirty.Add(true, true, false)
		}
		ctx.Dirty.MarkSessionData()
	}
	if !more {
		end := lastSeq
		if end == 0 {
			end = b.fetchCursor
		}
		b.endSeq = &end
	}

	switch b.fetchPhase {
	case eventFetchNewer:
		if more && b.errorReason.IsZero() && lastSeq > b.fetchCursor {
			b.fetchCursor = lastSeq
			e.emitGetEvents(ctx, sid, b, lastSeq, false)
			return
		}
		wasRefetch := b.refetch
		b.fetching = false
		b.fetchPhase = eventFetchNone
		b.silentProbe = false
		b.refetch = false
		if !b.backfilling || wasRefetch {
			e.reconcileCatchUp(ctx, sid)
		} else if s.ServerLastSeq <= b.highestHeldSeq() {
			e.clearEventsRetry(ctx, sid, b)
		}
		return

	case eventFetchTail:
		if more && b.errorReason.IsZero() && lastSeq > b.fetchCursor {
			b.fetchCursor = lastSeq
			e.emitGetEvents(ctx, sid, b, lastSeq, false)
			return
		}
		// Tail reached end; if pendingSnap was impossibly beyond endSeq, discard it.
		if b.pendingSnap != nil {
			b.pendingSnap = nil
		}
		b.fetchPhase = eventFetchPrefix
		before := b.expectedNextSeq() - 1
		if !b.errorReason.IsZero() || (b.endSeq != nil && before >= *b.endSeq && len(b.pending) == 0) {
			e.finishFetchCycle(ctx, sid, b, s)
			return
		}
		b.fetchCursor = before
		e.emitGetEvents(ctx, sid, b, before, false)
		return

	case eventFetchPrefix:
		before := b.expectedNextSeq() - 1
		grew := before > prevEnd
		doneEnd := b.endSeq != nil && before >= *b.endSeq && len(b.pending) == 0
		if !more || !grew || doneEnd || !b.errorReason.IsZero() {
			e.finishFetchCycle(ctx, sid, b, s)
			return
		}
		b.fetchCursor = before
		e.emitGetEvents(ctx, sid, b, before, false)
	}
}

func (e *Engine) finishFetchCycle(ctx *StepContext, sid string, b *EventBuffer, s *SessionEntry) {
	wasSilent := b.silentProbe
	wasRefetch := b.refetch
	b.fetching = false
	b.fetchPhase = eventFetchNone
	b.silentProbe = false
	b.refetch = false
	b.retryingCorruptCache = false
	missing := b.hasServerGap(s.ServerLastSeq)
	b.loaded = !missing && b.errorReason.IsZero()
	if missing && b.errorReason.IsZero() {
		if !wasSilent {
			b.fetchErrorReason = world.Reason{Kind: world.ReasonHistoryGap}
			b.lastFetchErrorWasEarlier = false
		}
	} else if !missing {
		if !b.lastFetchErrorWasEarlier {
			b.fetchErrorReason = world.Reason{}
		}
		e.clearEventsRetry(ctx, sid, b)
	}
	ctx.Dirty.MarkSessionData()
	if wasRefetch || (wasSilent && missing) {
		e.reconcileCatchUp(ctx, sid)
	}
}

// ---- On-Demand Upward Pagination (session_load_earlier) ----

func (e *Engine) startLoadEarlierEvents(ctx *StepContext, sid string) bool {
	b := e.buffers[sid]
	s := e.sessions[sid]
	if !e.running || b == nil || s == nil || !b.CanPaginateEarlier() || b.loadingEarlier || b.awaitingCache {
		return false
	}
	if e.demoMode {
		return false
	}
	b.loadingEarlier = true
	b.fetchErrorReason = world.Reason{}
	b.lastFetchErrorWasEarlier = false
	b.earlierFetchGen = e.lifecycleGen
	b.activeEarlierCacheOpID = e.allocOpID()
	ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_CacheRead{
		CacheRead: &corev1.CacheReadEffect{
			Kind: &corev1.CacheReadEffect_Events{
				Events: &corev1.CacheReadEvents{
					OpId:      b.activeEarlierCacheOpID,
					SessionId: sid,
					BeforeSeq: b.WindowStartSeq(),
					Limit:     EarlierEventsPageLimit,
				},
			},
		},
	}}),
	)
	ctx.Dirty.MarkSessionData()
	return true
}

func (e *Engine) handleEarlierCacheLoaded(ctx *StepContext, ev *corev1.CacheEventsLoadedEvent, b *EventBuffer) {
	b.activeEarlierCacheOpID = 0
	sid := ev.SessionId
	s := e.sessions[sid]
	if !e.running || b.earlierFetchGen != e.lifecycleGen || s == nil || b.WindowStartSeq() <= 1 {
		b.loadingEarlier = false
		ctx.Dirty.MarkSessionData()
		return
	}
	var agent v1.Agent
	if s.Info != nil {
		agent = s.Info.Agent
	}
	if ev.Error != "" || len(ev.RawEvents) == 0 {
		e.requestEarlierFromRelayOrFinish(ctx, sid, b, EarlierEventsPageLimit, false)
		return
	}
	wireEvents := make([]*v1.StoredEvent, 0, len(ev.RawEvents))
	for _, raw := range ev.RawEvents {
		if len(raw) == 0 {
			continue
		}
		var se v1.StoredEvent
		if err := proto.Unmarshal(raw, &se); err != nil {
			e.requestEarlierFromRelayOrFinish(ctx, sid, b, EarlierEventsPageLimit, false)
			return
		}
		wireEvents = append(wireEvents, &se)
	}
	wireEvents = truncateCachedWireEvents(wireEvents, cacheReadTruncateBefore, b.WindowStartSeq(), EarlierEventsPageLimit)
	if len(wireEvents) == 0 {
		e.requestEarlierFromRelayOrFinish(ctx, sid, b, EarlierEventsPageLimit, false)
		return
	}
	e.openWireStoredEventsTag(ctx, sid, s.MachineID, wireEvents, true, &pendingSecOp{
		kind: secOpStoredEvents, eventsKind: storedEventsEarlierCache, sid: sid,
		stored: wireEvents, lifeGen: e.lifecycleGen, b: b, agent: agent,
	})
}

func (e *Engine) finishEarlierCacheLoaded(
	ctx *StepContext,
	sid string,
	b *EventBuffer,
	s *SessionEntry,
	agent v1.Agent,
	items []decodedEventItem,
) {
	if !e.running || s == nil || b.WindowStartSeq() <= 1 {
		b.loadingEarlier = false
		ctx.Dirty.MarkSessionData()
		return
	}
	// Take the contiguous valid suffix ending strictly at WindowStartSeq - 1.
	wantSeq := b.WindowStartSeq() - 1
	var suffix []decodedEventItem
	for i := len(items) - 1; i >= 0; i-- {
		pe := items[i]
		if pe.Broken || pe.Retired || pe.Seq != wantSeq {
			break
		}
		suffix = append(suffix, pe)
		if wantSeq == 1 {
			break
		}
		wantSeq--
	}
	slices.Reverse(suffix)

	prepended := 0
	if len(suffix) > 0 {
		e.prependDecodedSlice(b, suffix)
		prepended = len(suffix)
	}

	if b.WindowStartSeq() <= 1 || prepended >= EarlierEventsPageLimit {
		b.loadingEarlier = false
		ctx.Dirty.MarkSessionData()
		return
	}
	rem := uint32(EarlierEventsPageLimit - prepended)
	e.requestEarlierFromRelayOrFinish(ctx, sid, b, rem, prepended > 0)
}

func (e *Engine) requestEarlierFromRelayOrFinish(ctx *StepContext, sid string, b *EventBuffer, limit uint32, hadPartial bool) {
	if !e.running {
		b.loadingEarlier = false
		ctx.Dirty.MarkSessionData()
		return
	}
	if b.WindowStartSeq() <= 1 || e.w.World.Connection != lists.ConnConnected {
		b.loadingEarlier = false
		if !hadPartial && b.WindowStartSeq() > 1 {
			b.fetchErrorReason = world.Reason{Kind: world.ReasonHistoryLoadFailed}
			b.lastFetchErrorWasEarlier = true
		}
		ctx.Dirty.MarkSessionData()
		return
	}
	b.activeEarlierFetchOpID = e.allocOpID()
	e.emitRelayRpc(
		ctx,
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_EVENTS,
		e.cachedToken,
		relayRpcDefaultTimeoutMs,
		"",
		mustMarshal((&v1.GetEventsRequest{
			SessionId: sid,
			BeforeSeq: int64(b.WindowStartSeq()),
			Limit:     limit,
		})),
		&pendingRelayRpc{kind: relayRpcEventsEarlier, opID: b.activeEarlierFetchOpID, sid: sid},
	)
}

func (e *Engine) handleEarlierEventsPageFetched(ctx *StepContext, ev eventsPageResult) {
	if ev.SessionID == "" {
		return
	}
	b := e.buffers[ev.SessionID]
	s := e.sessions[ev.SessionID]
	if b == nil || !b.loadingEarlier || ev.OpID != b.activeEarlierFetchOpID {
		return
	}
	b.activeEarlierFetchOpID = 0
	if !e.running || b.earlierFetchGen != e.lifecycleGen || s == nil {
		b.loadingEarlier = false
		ctx.Dirty.MarkSessionData()
		return
	}
	if ev.Error != "" {
		b.loadingEarlier = false
		b.fetchErrorReason = world.Reason{Kind: world.ReasonHistoryLoadFailed}
		b.lastFetchErrorWasEarlier = true
		ctx.Dirty.MarkSessionData()
		return
	}
	e.openWireStoredEventsTag(ctx, ev.SessionID, s.MachineID, ev.WireEvents, true, &pendingSecOp{
		kind: secOpStoredEvents, eventsKind: storedEventsEarlierPage, sid: ev.SessionID,
		stored: ev.WireEvents, lifeGen: e.lifecycleGen, b: b, hasEarlier: ev.HasEarlier,
	})
}

func (e *Engine) finishEarlierPageFetched(
	ctx *StepContext,
	sid string,
	b *EventBuffer,
	s *SessionEntry,
	hasEarlier bool,
	items []decodedEventItem,
) {
	b.loadingEarlier = false
	if b.WindowStartSeq() <= 1 {
		ctx.Dirty.MarkSessionData()
		return
	}
	for _, pe := range items {
		if pe.Retired {
			b.retired = true
			s.RetiredHistory = true
			b.errorReason = world.Reason{Kind: world.ReasonHistoryKeysUnavailable}
			e.bumpRev(b)
			ctx.Dirty.MarkSessionData()
			return
		}
		if pe.Broken {
			b.errorReason = world.Reason{Kind: world.ReasonInvalidCiphertext}
			e.bumpRev(b)
			ctx.Dirty.MarkSessionData()
			return
		}
	}
	if len(items) == 0 {
		b.noEarlierOnServer = true
		ctx.Dirty.MarkSessionData()
		return
	}
	// Enforce contiguous ascending seq ending strictly at WindowStartSeq - 1.
	if items[0].Seq == 0 || items[len(items)-1].Seq != b.WindowStartSeq()-1 {
		b.fetchErrorReason = world.Reason{Kind: world.ReasonHistoryGap}
		b.lastFetchErrorWasEarlier = true
		ctx.Dirty.MarkSessionData()
		return
	}
	for i := 1; i < len(items); i++ {
		if items[i-1].Seq == math.MaxUint64 || items[i].Seq != items[i-1].Seq+1 {
			b.fetchErrorReason = world.Reason{Kind: world.ReasonHistoryGap}
			b.lastFetchErrorWasEarlier = true
			ctx.Dirty.MarkSessionData()
			return
		}
	}

	rawStored := e.prependDecodedSlice(b, items)
	if !hasEarlier && b.WindowStartSeq() > 1 {
		b.noEarlierOnServer = true
	}
	if len(rawStored) > 0 && e.canUseSessionSnapshotCache(s.MachineID) {
		e.emitWriteStoredEvents(ctx, sid, rawStored)
	}
	ctx.Dirty.MarkSessionData()
}

func (e *Engine) prependDecodedSlice(b *EventBuffer, items []decodedEventItem) []*v1.StoredEvent {
	if len(items) == 0 {
		return nil
	}
	prepended := make([]*v1.Event, len(items))
	rawStored := make([]*v1.StoredEvent, 0, len(items))
	for i, pe := range items {
		ev := pe.Event
		if ev == nil {
			ev = &v1.Event{Seq: pe.Seq}
		} else if ev.Seq == 0 {
			ev = proto.CloneOf(ev)
			ev.Seq = pe.Seq
		}
		prepended[i] = ev
		if pe.Verified {
			b.verifiedSeqs[pe.Seq] = true
			delete(b.unavailableSeqs, pe.Seq)
		} else if pe.Unavailable {
			b.unavailableSeqs[pe.Seq] = true
		}
		b.addApproxBytes(pe.Seq, pe.ApproxBytes)
		if (pe.Verified || pe.Unavailable) && pe.RawStored != nil {
			rawStored = append(rawStored, pe.RawStored)
		}
	}
	next := make([]*v1.Event, 0, len(prepended)+len(b.events))
	next = append(next, prepended...)
	next = append(next, b.events...)
	b.events = next
	b.windowStartSeq = items[0].Seq
	e.bumpRev(b)
	return rawStored
}

func (e *Engine) emitWriteStoredEvents(ctx *StepContext, sid string, stored []*v1.StoredEvent) {
	if sid == "" || len(stored) == 0 {
		return
	}
	rows := make([]*corev1.CacheStoredEvent, 0, len(stored))
	for _, se := range stored {
		if se == nil || se.Seq == 0 {
			continue
		}
		if raw, err := proto.Marshal(se); err == nil && len(raw) > 0 {
			rows = append(rows, &corev1.CacheStoredEvent{Seq: se.Seq, Raw: raw})
		}
	}
	if len(rows) == 0 {
		return
	}
	ctx.emit(storageEff(&corev1.StorageEffect{Effect: &corev1.StorageEffect_CacheWrite{
		CacheWrite: &corev1.CacheWriteEffect{
			Kind: &corev1.CacheWriteEffect_WriteStoredEvents{
				WriteStoredEvents: &corev1.CacheWriteStoredEvents{
					SessionId: sid,
					Rows:      rows,
				},
			},
		},
	}}),
	)
}

func (e *Engine) handleEventsAppended(ctx *StepContext, sid string, wireEvents []*v1.StoredEvent) {
	b := e.buffers[sid]
	if b == nil || len(wireEvents) == 0 {
		return
	}
	var machineID string
	if s := e.sessions[sid]; s != nil {
		machineID = s.MachineID
	}
	e.openWireStoredEventsTag(ctx, sid, machineID, wireEvents, false, &pendingSecOp{
		kind: secOpStoredEvents, eventsKind: storedEventsStream, sid: sid,
		stored: wireEvents, lifeGen: e.lifecycleGen, b: b,
	})
}

func (e *Engine) ingestDecodedEvents(
	ctx *StepContext,
	sid string,
	b *EventBuffer,
	items []decodedEventItem,
	fillGaps bool,
	save bool,
	fromServer bool,
	notifyDirty bool,
) bool {
	s := e.sessions[sid]
	if s == nil {
		return true
	}
	b.usedAtMs = e.monoMs
	var rawStored []*v1.StoredEvent
	canSave := save && e.canUseSessionSnapshotCache(s.MachineID)
	var maxSeq uint64
	advancedPrefix := false
	changedEvents := false
	needRebuildReducer := false
	ok := true

	for _, pe := range items {
		if pe.Seq == 0 {
			continue
		}
		if pe.Retired {
			if pe.Seq > maxSeq {
				maxSeq = pe.Seq
			}
			b.retired = true
			s.RetiredHistory = true
			b.errorReason = world.Reason{Kind: world.ReasonHistoryKeysUnavailable}
			changedEvents = true
			ok = false
			break
		}
		if pe.Broken {
			if pe.Seq > maxSeq {
				maxSeq = pe.Seq
			}
			b.errorReason = world.Reason{Kind: world.ReasonInvalidCiphertext}
			changedEvents = true
			ok = false
			break
		}

		expected := b.expectedNextSeq()
		if pe.Seq > maxSeq {
			maxSeq = pe.Seq
		}

		ev := pe.Event
		if ev == nil {
			ev = &v1.Event{Seq: pe.Seq}
		} else if ev.Seq == 0 {
			ev = proto.CloneOf(ev)
			ev.Seq = pe.Seq
		}

		if pe.Verified {
			b.verifiedSeqs[pe.Seq] = true
			if b.unavailableSeqs[pe.Seq] {
				delete(b.unavailableSeqs, pe.Seq)
				changedEvents = true
			}
		} else if pe.Unavailable {
			if !b.unavailableSeqs[pe.Seq] {
				b.unavailableSeqs[pe.Seq] = true
				changedEvents = true
			}
		}

		b.addApproxBytes(pe.Seq, pe.ApproxBytes)

		switch {
		case pe.Seq == expected:
			if len(b.events) == 0 {
				b.windowStartSeq = pe.Seq
			}
			b.events = append(b.events, ev)
			if !needRebuildReducer && b.reducer != nil && pe.Seq > b.anchorSeq {
				b.reducer.AppendOne(ev)
				b.cachedSnap = nil
				b.cachedOverlay = nil
			}
			advancedPrefix = true
			changedEvents = true
			for {
				next := b.expectedNextSeq()
				nxtEv, found := b.pending[next]
				if !found {
					break
				}
				delete(b.pending, next)
				b.events = append(b.events, nxtEv)
				if !needRebuildReducer && b.reducer != nil && next > b.anchorSeq {
					b.reducer.AppendOne(nxtEv)
					b.cachedSnap = nil
					b.cachedOverlay = nil
				}
			}
			if len(b.pending) == 0 {
				// The window has caught up with the tail it was showing; a later
				// out-of-order live event must not switch the display back to pending.
				b.tailRequested = false
			}
		case pe.Seq > expected:
			if existing, exists := b.pending[pe.Seq]; !exists {
				b.pending[pe.Seq] = ev
				changedEvents = true
			} else if pe.Verified && projection.IsSkeleton(existing) && !projection.IsSkeleton(ev) {
				b.pending[pe.Seq] = ev
				changedEvents = true
			}
		default:
			// seq < expected: if inside [windowStartSeq .. windowEndSeq], replace skeleton/unavailable placeholder if incoming verified.
			if len(b.events) > 0 && pe.Seq >= b.windowStartSeq {
				idx := int(pe.Seq - b.windowStartSeq)
				if pe.Verified && idx < len(b.events) && projection.IsSkeleton(b.events[idx]) && !projection.IsSkeleton(ev) {
					b.events[idx] = ev
					needRebuildReducer = true
					advancedPrefix = true
					changedEvents = true
				}
			}
		}

		if canSave && (pe.Verified || pe.Unavailable) && pe.RawStored != nil && (pe.RawStored.Seq != 0 || pe.RawStored.Envelope != nil) {
			rawStored = append(rawStored, pe.RawStored)
		}
	}

	if needRebuildReducer {
		var agent v1.Agent
		if s.Info != nil {
			agent = s.Info.Agent
		}
		b.rebuildReducer(agent)
	}

	if changedEvents {
		e.bumpRev(b)
	}
	if fromServer && maxSeq > s.ServerLastSeq {
		s.ServerLastSeq = maxSeq
	}
	if maxSeq > s.LastSeq {
		s.LastSeq = maxSeq
	}
	if b.liveAheadSeq > 0 && b.effectiveEndSeq() >= b.liveAheadSeq {
		b.resetLiveAhead()
	}
	if !b.fetching && !b.awaitingCache && !b.backfilling && !b.hasServerGap(s.ServerLastSeq) {
		if !b.fetchErrorReason.IsZero() && !b.lastFetchErrorWasEarlier {
			b.fetchErrorReason = world.Reason{}
			if b.errorReason.IsZero() {
				b.loaded = true
			}
		}
		e.clearEventsRetry(ctx, sid, b)
	}
	if len(rawStored) > 0 {
		e.emitWriteStoredEvents(ctx, sid, rawStored)
	}
	if advancedPrefix && notifyDirty {
		if e.refreshSessionPending(s) {
			ctx.Dirty.Add(true, true, false)
		}
		ctx.Dirty.MarkSessionData()
	}
	if fillGaps {
		e.reconcileCatchUp(ctx, sid)
	}
	return ok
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
