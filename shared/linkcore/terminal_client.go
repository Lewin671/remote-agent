package linkcore

// termRenderedIdentityWindow is how many rendered output identities the client
// keeps for duplicate/conflict checks. Together with at most TermGapMaxFrames
// pending frames it stays within TermOutputMaxIdentities, so a long stream never
// exhausts the identity budget.
const termRenderedIdentityWindow = TermOutputMaxIdentities - TermGapMaxFrames

// ClearInputCache releases cached client inputs and clears non-fail-stop pause
// (e.g., when a stream operates in pure-relay mode without direct ACK feedback).
func (s *TerminalStream) ClearInputCache() {
	clear(s.inputCache)
	s.inputCacheBytes = 0
	if !s.NeedsUserConfirm && s.failedInputSeq == 0 {
		s.Paused = false
	}
}

// HasUnconfirmedInputs reports whether any client inputs remain cached awaiting confirmation.
func (s *TerminalStream) HasUnconfirmedInputs() bool { return len(s.inputCache) > 0 }

// ReceiveOutput validates, deduplicates, and reorders a daemon->client output frame.
func (s *TerminalStream) ReceiveOutput(now uint64, f TermFrame) (TermOutputAction, *TermFrame, error) {
	s.pruneOutputIdentities(now)
	if f.Seq == 0 || (f.DeadlineMs > 0 && now >= f.DeadlineMs) {
		return TermOutputReject, nil, ErrTermExpired
	}
	if f.Seq <= s.rendered {
		old, ok := s.renderedIDs[f.Seq]
		if !ok && f.Seq+termRenderedIdentityWindow <= s.rendered {
			// Rendered long ago and evicted from the sliding identity window:
			// it cannot be rendered again, so acknowledge it as a duplicate.
			s.dirtyACK++
			return TermOutputDuplicateACK, nil, nil
		}
		if !ok {
			return TermOutputReject, nil, ErrTermIdentityUnknown
		}
		if old.hash != f.PayloadHash {
			return TermOutputReject, nil, ErrTermConflict
		}
		s.dirtyACK++
		return TermOutputDuplicateACK, nil, nil
	}
	if old, ok := s.outputPending[f.Seq]; ok {
		if old.frame.PayloadHash != f.PayloadHash {
			return TermOutputReject, nil, ErrTermConflict
		}
		return TermOutputBuffered, nil, nil
	}
	if f.Seq == s.rendered+1 {
		// Head-of-line fast path: always accept the missing contiguous frame even
		// when outputPending is full so renderReady unblocks instead of deadlocking.
		s.outputPending[f.Seq] = termQueued{frame: f, firstSeen: now}
		s.outputPendBytes += f.RawBytes
		s.refreshOutputGap()
		if s.renderReady == nil {
			cp := f
			s.renderReady = &cp
			return TermOutputReady, &cp, nil
		}
		return TermOutputBuffered, nil, nil
	}
	var protectSeq uint64
	if s.renderReady != nil {
		protectSeq = s.renderReady.Seq
	}
	if !s.makeRoomForPending(s.outputPending, &s.outputPendBytes, f.Seq, f.RawBytes, protectSeq, TermGapMaxFrames, TermGapMaxBytes, len(s.renderedIDs), TermOutputMaxIdentities) {
		return TermOutputReject, nil, ErrTermBudget
	}
	s.outputPending[f.Seq] = termQueued{frame: f, firstSeen: now}
	s.outputPendBytes += f.RawBytes
	s.refreshOutputGap()
	if s.renderReady == nil {
		if next, ok := s.outputPending[s.rendered+1]; ok {
			cp := next.frame
			s.renderReady = &cp
			return TermOutputReady, &cp, nil
		}
	}
	return TermOutputBuffered, nil, nil
}

// ConfirmRendered marks the head contiguous output frame rendered, advancing output ACK watermark.
func (s *TerminalStream) ConfirmRendered(now uint64, seq uint64) (nextReady *TermFrame, emitACK bool, err error) {
	if s.renderReady == nil || s.renderReady.Seq != seq {
		return nil, false, nil
	}
	cur := *s.renderReady
	if cur.DeadlineMs > 0 && now >= cur.DeadlineMs {
		s.outputPendBytes -= cur.RawBytes
		delete(s.outputPending, cur.Seq)
		s.renderReady = nil
		s.refreshOutputGap()
		s.NetworkRecovery = true
		return nil, false, ErrTermExpired
	}
	s.rendered = cur.Seq
	s.renderedIDs[cur.Seq] = termOutputIdentity{hash: cur.PayloadHash, deadline: cur.DeadlineMs}
	if cur.Seq > termRenderedIdentityWindow {
		delete(s.renderedIDs, cur.Seq-termRenderedIdentityWindow)
	}
	s.outputPendBytes -= cur.RawBytes
	delete(s.outputPending, cur.Seq)
	s.renderReady = nil
	s.refreshOutputGap()

	s.dirtyACK++
	if s.dirtyACK >= TermAckBatchFrames {
		emitACK = true
		s.dirtyACK = 0
		s.lastACK = now
	}
	if next, ok := s.outputPending[s.rendered+1]; ok {
		cp := next.frame
		s.renderReady = &cp
		nextReady = &cp
	}
	return nextReady, emitACK, nil
}

// CanCacheInput reports whether CacheInput would accept a frame with the given
// charge (len(RawEnvelope) + len(PlainBytes) + 128) right now without hitting
// ErrTermBudget.
func (s *TerminalStream) CanCacheInput(charge int, isInput bool) bool {
	if s.NeedsUserConfirm {
		return false
	}
	if !isInput {
		return s.inputCacheBytes+charge <= TermInputCacheMaxBytes+TermInputCacheNonInputReserveBytes &&
			len(s.inputCache) < TermInputCacheMaxFrames+TermInputCacheNonInputReserveFrames
	}
	return !s.Paused &&
		s.inputCacheBytes+charge <= TermInputCacheMaxBytes &&
		len(s.inputCache) < TermInputCacheMaxFrames
}

// CacheInput records a client->daemon frame (Input, Resize, HistoryRequest) in
// the bounded client cache so full-disconnect reconciliation resends every frame
// with seq > Processed in order without leaving seq holes on the daemon (H-A).
// Non-input frames (Resize/History) never trigger the 30s pause rule (H2) and
// receive a small dedicated reserve above the 128-frame / 64 KiB Input budget.
func (s *TerminalStream) CacheInput(now uint64, f TermFrame) error {
	if f.DeadlineMs > 0 && now >= f.DeadlineMs {
		return ErrTermExpired
	}
	if s.NeedsUserConfirm {
		s.Paused = true
		return ErrTermBudget
	}
	charge := len(f.RawEnvelope) + len(f.PlainBytes) + 128
	if !f.IsInput {
		if s.inputCacheBytes+charge > TermInputCacheMaxBytes+TermInputCacheNonInputReserveBytes || len(s.inputCache) >= TermInputCacheMaxFrames+TermInputCacheNonInputReserveFrames {
			return ErrTermBudget
		}
		s.inputCache[f.Seq] = termInputCacheItem{frame: f, cachedAt: now, charge: charge}
		s.inputCacheBytes += charge
		return nil
	}
	if s.Paused || s.inputCacheBytes+charge > TermInputCacheMaxBytes || len(s.inputCache) >= TermInputCacheMaxFrames {
		s.Paused = true
		return ErrTermBudget
	}
	s.inputCache[f.Seq] = termInputCacheItem{frame: f, cachedAt: now, charge: charge}
	s.inputCacheBytes += charge
	return nil
}

// ApplyInputAck evicts confirmed inputs up to inputSuccess (and non-input frames up to Processed,
// plus settled Details) from the client input cache. If failedInputSeq != 0, activates fail-stop
// confirmation gating immediately.
func (s *TerminalStream) ApplyInputAck(wm TermWatermark) (failStopTriggered bool) {
	if wm.FailedInputSeq != 0 {
		s.failedInputSeq = wm.FailedInputSeq
		s.Paused = true
		s.NeedsUserConfirm = true
		failStopTriggered = true
	}
	for seq, item := range s.inputCache {
		if seq <= wm.InputSuccess || (!item.frame.IsInput && seq <= wm.Processed) {
			s.inputCacheBytes -= item.charge
			delete(s.inputCache, seq)
		}
	}
	for _, d := range wm.Details {
		if item, ok := s.inputCache[d.Seq]; ok && item.frame.PayloadHash == d.PayloadHash {
			switch d.Outcome {
			case TermOutcomeApplied, TermOutcomeNonInputFailed:
				s.inputCacheBytes -= item.charge
				delete(s.inputCache, d.Seq)
			case TermOutcomeInputPartialUnknown, TermOutcomeExpiredNotApplied, TermOutcomeNotApplied:
				if !item.frame.IsInput {
					s.inputCacheBytes -= item.charge
					delete(s.inputCache, d.Seq)
					continue
				}
				s.failedInputSeq = d.Seq
				dCopy := d
				s.FailStopDetail = &dCopy
				s.Paused = true
				s.NeedsUserConfirm = true
				failStopTriggered = true
			}
		}
	}
	if len(s.inputCache) == 0 && !s.NeedsUserConfirm && s.failedInputSeq == 0 {
		s.Paused = false
	}
	return failStopTriggered
}

// ReconcileStatus compares client's cached inputs against an authenticated daemon InputStatusReply.
// Returns inputs to resend in ascending seq order on the old stream, whether a stop-admission Barrier
// is required before opening a new stream, and whether user confirmation is required (fail-stop / unavailable).
func (s *TerminalStream) ReconcileStatus(now uint64, snap TermStatusSnapshot) (toResend []TermFrame, needBarrier bool, needUserConfirm bool) {
	if !snap.Available {
		s.Paused = true
		s.NeedsUserConfirm = true
		return nil, false, true
	}
	if snap.State.ToDaemon.FailedInputSeq != 0 {
		s.failedInputSeq = snap.State.ToDaemon.FailedInputSeq
		s.Paused = true
		s.NeedsUserConfirm = true
		needUserConfirm = true
	}
	bySeq := make(map[uint64]TermFrameStatus, len(snap.State.ToDaemon.Details))
	for _, d := range snap.State.ToDaemon.Details {
		bySeq[d.Seq] = d
	}

	seqs := make([]uint64, 0, len(s.inputCache))
	for seq := range s.inputCache {
		seqs = append(seqs, seq)
	}
	for i := 1; i < len(seqs); i++ {
		for j := i; j > 0 && seqs[j] < seqs[j-1]; j-- {
			seqs[j], seqs[j-1] = seqs[j-1], seqs[j]
		}
	}

	for _, seq := range seqs {
		item := s.inputCache[seq]
		if d, ok := bySeq[seq]; ok {
			if d.PayloadHash != item.frame.PayloadHash {
				s.Paused = true
				s.NeedsUserConfirm = true
				return nil, false, true
			}
			switch d.Outcome {
			case TermOutcomeApplied, TermOutcomeNonInputFailed:
				s.inputCacheBytes -= item.charge
				delete(s.inputCache, seq)
			case TermOutcomeInputPartialUnknown:
				s.failedInputSeq = d.Seq
				dCopy := d
				s.FailStopDetail = &dCopy
				s.Paused = true
				s.NeedsUserConfirm = true
				needUserConfirm = true
			case TermOutcomeInputBlocked:
				s.Paused = true
				s.NeedsUserConfirm = true
				needUserConfirm = true
			case TermOutcomeExpiredNotApplied:
				s.failedInputSeq = d.Seq
				dCopy := d
				s.FailStopDetail = &dCopy
				s.Paused = true
				s.NeedsUserConfirm = true
				needUserConfirm = true
			case TermOutcomeNotApplied:
				if item.frame.DeadlineMs > 0 && now >= item.frame.DeadlineMs {
					s.failedInputSeq = d.Seq
					dCopy := d
					s.FailStopDetail = &dCopy
					s.Paused = true
					s.NeedsUserConfirm = true
					needUserConfirm = true
				} else if !needUserConfirm && !needBarrier {
					toResend = append(toResend, item.frame)
				}
			}
			continue
		}
		if seq <= snap.State.ToDaemon.Processed {
			if !item.frame.IsInput || (snap.State.ToDaemon.FailedInputSeq == 0 && seq <= snap.State.ToDaemon.InputSuccess) {
				// Already applied input (detail evicted from 128-entry window) or processed non-input frame.
				s.inputCacheBytes -= item.charge
				delete(s.inputCache, seq)
				continue
			}
			// Processed Input without detail -> conservative: require user confirmation rather than guessing.
			s.Paused = true
			s.NeedsUserConfirm = true
			needUserConfirm = true
			continue
		}
		if item.frame.DeadlineMs > 0 && now >= item.frame.DeadlineMs {
			needBarrier = true
			continue
		}
		if !needUserConfirm && !needBarrier {
			toResend = append(toResend, item.frame)
		}
	}
	if needUserConfirm {
		return nil, false, true
	}
	if len(toResend) > 0 && !needBarrier {
		// H-A gap detection: if any uncached seq gap exists above daemon's Processed
		// watermark, resending higher seqs would leave them permanently stuck in Buffered.
		expected := snap.State.ToDaemon.Processed + 1
		for _, f := range toResend {
			if f.Seq <= snap.State.ToDaemon.Processed {
				continue
			}
			if f.Seq > expected {
				s.Paused = true
				s.NeedsUserConfirm = true
				return nil, false, true
			}
			expected = f.Seq + 1
		}
	}
	if !needBarrier && len(s.inputCache) == 0 && !s.NeedsUserConfirm && s.failedInputSeq == 0 {
		s.Paused = false
	}
	return toResend, needBarrier, false
}

// OnInstanceChanged pauses input and requires user confirmation when the daemon restarted.
// This is NOT attributed as Input fail-stop.
func (s *TerminalStream) OnInstanceChanged() {
	s.Paused = true
	s.NeedsUserConfirm = true
}

// HasVerifiedUnappliedDetail reports whether snap contains at least one
// permanently unapplied cached input detail (InputBlocked or ExpiredNotApplied)
// and zero payload hash conflicts against s.inputCache.
func (s *TerminalStream) HasVerifiedUnappliedDetail(snap TermStatusSnapshot) bool {
	if !snap.Available {
		return false
	}
	hasUnapplied := false
	for _, d := range snap.State.ToDaemon.Details {
		item, ok := s.inputCache[d.Seq]
		if !ok {
			continue
		}
		if d.PayloadHash != item.frame.PayloadHash {
			return false
		}
		if d.Outcome == TermOutcomeInputBlocked || d.Outcome == TermOutcomeExpiredNotApplied {
			hasUnapplied = true
		}
	}
	return hasUnapplied
}

// ConfirmRebuild records explicit user confirmation after inspecting screen and ordered input statuses.
// Drops old queue; returns ONLY frames explicitly known to be unsent/not-applied as editable drafts.
func (s *TerminalStream) ConfirmRebuild(finalStatus *TermStatusSnapshot) (unsentDrafts []TermFrame) {
	bySeq := map[uint64]TermFrameStatus{}
	if finalStatus != nil && finalStatus.Available {
		for _, d := range finalStatus.State.ToDaemon.Details {
			bySeq[d.Seq] = d
		}
	}
	seqs := make([]uint64, 0, len(s.inputCache))
	for seq := range s.inputCache {
		seqs = append(seqs, seq)
	}
	for i := 1; i < len(seqs); i++ {
		for j := i; j > 0 && seqs[j] < seqs[j-1]; j-- {
			seqs[j], seqs[j-1] = seqs[j-1], seqs[j]
		}
	}
	if finalStatus != nil && finalStatus.Available {
		var zeroHash [32]byte
		for _, seq := range seqs {
			item := s.inputCache[seq]
			if d, ok := bySeq[seq]; ok {
				if d.PayloadHash != zeroHash && d.PayloadHash != item.frame.PayloadHash {
					continue
				}
				if d.Outcome == TermOutcomeInputBlocked || d.Outcome == TermOutcomeExpiredNotApplied {
					unsentDrafts = append(unsentDrafts, item.frame)
				} else if finalStatus.Final && d.Outcome == TermOutcomeNotApplied {
					unsentDrafts = append(unsentDrafts, item.frame)
				}
			} else if finalStatus.Final && seq > finalStatus.State.ToDaemon.Processed && (s.failedInputSeq == 0 || seq > s.failedInputSeq) {
				unsentDrafts = append(unsentDrafts, item.frame)
			}
		}
	}
	clear(s.inputCache)
	s.inputCacheBytes = 0
	s.Paused = false
	s.NeedsUserConfirm = false
	s.Stopped = true
	return unsentDrafts
}

func (s *TerminalStream) refreshOutputGap() {
	missing := s.rendered + 1
	for {
		if _, ok := s.outputPending[missing]; !ok {
			break
		}
		missing++
	}
	s.outputGapDue = 0
	for seq, q := range s.outputPending {
		if seq > missing {
			due := q.firstSeen + TermGapTimeoutMs
			if q.frame.DeadlineMs > 0 && q.frame.DeadlineMs < due {
				due = q.frame.DeadlineMs
			}
			if s.outputGapDue == 0 || due < s.outputGapDue {
				s.outputGapDue = due
			}
		}
	}
}

func (s *TerminalStream) pruneOutputIdentities(now uint64) {
	for seq, rec := range s.renderedIDs {
		if rec.deadline > 0 && now > rec.deadline {
			delete(s.renderedIDs, seq)
		}
	}
}
