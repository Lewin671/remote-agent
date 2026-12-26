package linkcore

// NoteClientOutputAck updates the daemon's record of the client's rendered output watermark.
func (s *TerminalStream) NoteClientOutputAck(rendered uint64) {
	if rendered > s.clientAckOutput {
		s.clientAckOutput = rendered
	}
}

// PruneConfirmedDetails reclaims completed, non-failed details up to confirmedSeq once
// the client has confirmed receipt (e.g. via ACK or InputStatus), keeping unconfirmed
// and failed details intact so conservative backpressure still holds when unacknowledged.
func (s *TerminalStream) PruneConfirmedDetails(confirmedSeq uint64) {
	if s.failedInputSeq != 0 || confirmedSeq == 0 {
		return
	}
	for seq, d := range s.details {
		if seq <= confirmedSeq && (d.Outcome == TermOutcomeApplied || d.Outcome == TermOutcomeNonInputFailed) {
			delete(s.details, seq)
		}
	}
}

// ReceiveInput validates, deduplicates, and reorders an authenticated client->daemon frame BEFORE Accept/tmux.
func (s *TerminalStream) ReceiveInput(now uint64, f TermFrame) (TermInputAction, *TermFrame, error) {
	if s.Stopped {
		return TermInputReject, nil, ErrTermStopped
	}
	if f.Seq == 0 {
		return TermInputReject, nil, ErrTermExpired
	}
	if old, ok := s.details[f.Seq]; ok {
		if old.PayloadHash != f.PayloadHash {
			return TermInputReject, nil, ErrTermConflict
		}
		return TermInputDuplicateACK, nil, nil
	}
	// Stale duplicate for an already-processed seq whose detail was pruned (M8):
	// never buffer in inputPending and never re-execute.
	if f.Seq <= s.processed {
		return TermInputDuplicateACK, nil, nil
	}
	if s.inflight != nil && s.inflight.Seq == f.Seq {
		if s.inflight.PayloadHash != f.PayloadHash {
			return TermInputReject, nil, ErrTermConflict
		}
		return TermInputBuffered, nil, nil
	}
	if p, ok := s.inputPending[f.Seq]; ok {
		if p.frame.PayloadHash != f.PayloadHash {
			return TermInputReject, nil, ErrTermConflict
		}
		delta := f.RawBytes - p.frame.RawBytes
		if s.inputPendBytes+delta > TermGapMaxBytes {
			return TermInputReject, nil, ErrTermBudget
		}
		s.inputPendBytes += delta
		p.frame = f
		s.inputPending[f.Seq] = p
		s.refreshInputGap()
		return TermInputBuffered, nil, nil
	}
	nextExpected := s.processed + 1
	if s.inflight != nil && s.inflight.Seq == nextExpected {
		nextExpected++
	}
	if f.Seq != s.processed+1 || s.inflight != nil {
		if f.Seq != nextExpected {
			if !s.makeRoomForPending(s.inputPending, &s.inputPendBytes, f.Seq, f.RawBytes, 0, TermGapMaxFrames, TermGapMaxBytes, 0, 0) {
				return TermInputReject, nil, ErrTermBudget
			}
		}
		s.inputPending[f.Seq] = termQueued{frame: f, firstSeen: now}
		s.inputPendBytes += f.RawBytes
		s.refreshInputGap()
		return TermInputBuffered, nil, nil
	}
	s.evictOldestDetailIfFull()
	if len(s.details) >= TermInputDetailMax {
		return TermInputReject, nil, ErrTermBudget
	}
	cp := f
	s.inflight = &cp
	return TermInputRun, &cp, nil
}

// evictOldestDetailIfFull keeps the daemon's sliding detail window bounded at
// TermInputDetailMax during pure-relay or long-lived sessions without fail-stop.
func (s *TerminalStream) evictOldestDetailIfFull() {
	if s.failedInputSeq != 0 || len(s.details) < TermInputDetailMax {
		return
	}
	var oldestSeq uint64
	found := false
	for seq, d := range s.details {
		if d.Outcome == TermOutcomeInputPartialUnknown {
			continue
		}
		if !found || seq < oldestSeq {
			oldestSeq = seq
			found = true
		}
	}
	if found {
		delete(s.details, oldestSeq)
	}
}

// IsInputBlocked reports whether a newly admitted frame must be immediately rejected as INPUT_BLOCKED
// because a prior TerminalInput failed (fail-stop cannot be bypassed by any leg).
func (s *TerminalStream) IsInputBlocked(f TermFrame) bool {
	return f.IsInput && s.failedInputSeq != 0
}

// CompleteInput settles the currently executing input frame, updates watermarks and fail-stop state,
// resolves any serialized InputStatus queries or Barriers, and pops the next contiguous ready frame if any.
func (s *TerminalStream) CompleteInput(
	now uint64,
	seq uint64,
	outcome TermOutcome,
	definitelyInjected, possiblyInjected, failureReason uint32,
) (
	nextReady *TermFrame,
	emitACK bool,
	failStop *TermFrameStatus,
	resolvedQueries []TermResolvedQuery,
	resolvedBarriers []TermResolvedBarrier,
) {
	if s.inflight == nil || s.inflight.Seq != seq {
		return nil, false, nil, nil, nil
	}
	cur := *s.inflight
	s.inflight = nil

	if cur.IsInput && s.failedInputSeq != 0 {
		outcome = TermOutcomeInputBlocked
		definitelyInjected = 0
		possiblyInjected = 0
	}
	detail := TermFrameStatus{
		Seq:                cur.Seq,
		PayloadHash:        cur.PayloadHash,
		Outcome:            outcome,
		DefinitelyInjected: definitelyInjected,
		PossiblyInjected:   possiblyInjected,
		InputBytes:         cur.InputBytes,
		FailureReason:      failureReason,
	}
	if cur.IsInput && outcome == TermOutcomeApplied {
		if detail.DefinitelyInjected == 0 && cur.InputBytes > 0 {
			detail.DefinitelyInjected = cur.InputBytes
		}
		if detail.PossiblyInjected == 0 && cur.InputBytes > 0 {
			detail.PossiblyInjected = cur.InputBytes
		}
		s.inputSuccess = cur.Seq
	}
	if cur.IsInput && (outcome == TermOutcomeInputPartialUnknown || outcome == TermOutcomeExpiredNotApplied || outcome == TermOutcomeNotApplied) {
		// N6: expired or pre-callback unapplied Input must NEVER be silently skipped;
		// record exact 0/0 injection bounds, pause/block subsequent Inputs, and emit
		// StreamFailed so the client enters explicit user confirmation.
		if s.failedInputSeq == 0 {
			s.failedInputSeq = cur.Seq
		}
		s.NeedsUserConfirm = true
		s.Paused = true
		dCopy := detail
		s.FailStopDetail = &dCopy
		failStop = &dCopy
		emitACK = true
	}

	s.processed = cur.Seq
	s.details[cur.Seq] = detail
	s.dirtyACK++
	if s.dirtyACK >= TermAckBatchFrames || emitACK {
		emitACK = true
		s.dirtyACK = 0
		s.lastACK = now
	}

	if len(s.waitingQueries) > 0 {
		for _, q := range s.waitingQueries {
			if q.deadline > 0 && now >= q.deadline {
				continue
			}
			snap := s.FreezeSnapshot(now, s.Stopped)
			resolvedQueries = append(resolvedQueries, TermResolvedQuery{
				QueryID:  q.queryID,
				FromSeq:  q.fromSeq,
				Limit:    q.limit,
				Snapshot: snap,
			})
		}
		s.waitingQueries = nil
	}

	if len(s.waitingBarriers) > 0 {
		barriers := s.waitingBarriers
		s.waitingBarriers = nil
		anyStop := false
		for _, b := range barriers {
			if b.stopAdmission {
				anyStop = true
				s.Stopped = true
				if s.RetiredAt == 0 {
					s.RetiredAt = now
				}
			}
			snap := s.FreezeSnapshot(now, b.stopAdmission || s.Stopped)
			resolvedBarriers = append(resolvedBarriers, TermResolvedBarrier{
				BarrierID:     b.barrierID,
				StopAdmission: b.stopAdmission,
				Snapshot:      snap,
			})
		}
		if anyStop {
			return nil, emitACK, failStop, resolvedQueries, resolvedBarriers
		}
	}

	for {
		next, ok := s.inputPending[s.processed+1]
		if !ok {
			s.refreshInputGap()
			break
		}
		if next.frame.DeadlineMs > 0 && now >= next.frame.DeadlineMs {
			delete(s.inputPending, s.processed+1)
			s.inputPendBytes -= next.frame.RawBytes
			s.refreshInputGap()
			s.evictOldestDetailIfFull()
			if next.frame.IsInput {
				// N6: settle expired queued Input explicitly rather than silently dropping it.
				detail := TermFrameStatus{
					Seq:         next.frame.Seq,
					PayloadHash: next.frame.PayloadHash,
					Outcome:     TermOutcomeExpiredNotApplied,
					InputBytes:  next.frame.InputBytes,
				}
				if s.failedInputSeq != 0 {
					detail.Outcome = TermOutcomeInputBlocked
				} else {
					s.failedInputSeq = next.frame.Seq
					s.NeedsUserConfirm = true
					s.Paused = true
					dCopy := detail
					s.FailStopDetail = &dCopy
					if failStop == nil {
						failStop = &dCopy
					}
				}
				s.processed = next.frame.Seq
				if len(s.details) < TermInputDetailMax {
					s.details[next.frame.Seq] = detail
				}
				emitACK = true
				continue
			}
			s.processed = next.frame.Seq
			if len(s.details) < TermInputDetailMax {
				s.details[next.frame.Seq] = TermFrameStatus{
					Seq:         next.frame.Seq,
					PayloadHash: next.frame.PayloadHash,
					Outcome:     TermOutcomeNonInputFailed,
				}
			}
			s.NetworkRecovery = true
			continue
		}
		s.evictOldestDetailIfFull()
		if len(s.details) >= TermInputDetailMax {
			s.refreshInputGap()
			break
		}
		delete(s.inputPending, s.processed+1)
		s.inputPendBytes -= next.frame.RawBytes
		s.refreshInputGap()
		cp := next.frame
		s.inflight = &cp
		nextReady = &cp
		break
	}
	return nextReady, emitACK, failStop, resolvedQueries, resolvedBarriers
}

// QueryStatus serializes an InputStatus request behind any in-flight input.
// Returns (snap, true) immediately if idle, or (zero, false) if queued until CompleteInput.
func (s *TerminalStream) QueryStatus(now uint64, queryID string, deadline uint64) (TermStatusSnapshot, bool) {
	return s.QueryStatusPaged(now, queryID, 0, 0, deadline)
}

// QueryStatusPaged serializes an InputStatus request behind any in-flight input,
// preserving original fromSeq and limit in a bounded deduplicated waiting queue.
func (s *TerminalStream) QueryStatusPaged(now uint64, queryID string, fromSeq uint64, limit uint32, deadline uint64) (TermStatusSnapshot, bool) {
	if s.inflight != nil {
		// Prune expired waiting queries before checking capacity.
		kept := s.waitingQueries[:0]
		for _, q := range s.waitingQueries {
			if q.deadline == 0 || now < q.deadline {
				kept = append(kept, q)
			}
		}
		s.waitingQueries = kept
		for i := range s.waitingQueries {
			if s.waitingQueries[i].queryID == queryID {
				if deadline > s.waitingQueries[i].deadline {
					s.waitingQueries[i].deadline = deadline
				}
				return TermStatusSnapshot{}, false
			}
		}
		if len(s.waitingQueries) >= TermMaxWaitingQueries {
			return TermStatusSnapshot{}, false
		}
		s.waitingQueries = append(s.waitingQueries, termWaitingQuery{
			queryID:  queryID,
			fromSeq:  fromSeq,
			limit:    limit,
			deadline: deadline,
		})
		return TermStatusSnapshot{}, false
	}
	return s.FreezeSnapshot(now, s.Stopped), true
}

// RequestBarrier serializes a barrier behind any in-flight input (both stopAdmission=true and false).
// Returns (snap, true) immediately if idle (stopping admission if stopAdmission), or (zero, false) if queued.
func (s *TerminalStream) RequestBarrier(now uint64, barrierID string, stopAdmission bool) (TermStatusSnapshot, bool) {
	if s.inflight != nil {
		for i := range s.waitingBarriers {
			if s.waitingBarriers[i].barrierID == barrierID {
				if stopAdmission {
					s.waitingBarriers[i].stopAdmission = true
				}
				return TermStatusSnapshot{}, false
			}
		}
		if len(s.waitingBarriers) >= TermMaxWaitingBarriers {
			if stopAdmission {
				for i := range s.waitingBarriers {
					if !s.waitingBarriers[i].stopAdmission {
						s.waitingBarriers[i] = termWaitingBarrier{barrierID: barrierID, stopAdmission: true}
						return TermStatusSnapshot{}, false
					}
				}
			}
			return TermStatusSnapshot{}, false
		}
		s.waitingBarriers = append(s.waitingBarriers, termWaitingBarrier{
			barrierID:     barrierID,
			stopAdmission: stopAdmission,
		})
		return TermStatusSnapshot{}, false
	}
	if !stopAdmission {
		return s.FreezeSnapshot(now, s.Stopped), true
	}
	s.Stopped = true
	if s.RetiredAt == 0 {
		s.RetiredAt = now
	}
	return s.FreezeSnapshot(now, true), true
}

// FreezeSnapshot captures an immutable bidirectional FlowState and binds its SHA-256 snapshot token.
func (s *TerminalStream) FreezeSnapshot(now uint64, final bool) TermStatusSnapshot {
	details := make([]TermFrameStatus, 0, len(s.details))
	for _, d := range s.details {
		details = append(details, d)
	}
	sortFrameStatuses(details)
	outProcessed := s.rendered
	if s.clientAckOutput > outProcessed {
		outProcessed = s.clientAckOutput
	}
	state := TermFlowState{
		ToDaemon: TermWatermark{
			Processed:      s.processed,
			InputSuccess:   s.inputSuccess,
			FailedInputSeq: s.failedInputSeq,
			Details:        details,
		},
		ToClient: TermWatermark{
			Processed: outProcessed,
		},
	}
	token := FlowStateToken(state)
	return TermStatusSnapshot{
		Available: true,
		Final:     final,
		Token:     token,
		State:     state,
		FrozenAt:  now,
	}
}

func sortFrameStatuses(items []TermFrameStatus) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j].Seq < items[j-1].Seq; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

// CurrentInputWatermark returns the current to_daemon watermark (without full details, for Ack frames).
func (s *TerminalStream) CurrentInputWatermark() TermWatermark {
	return TermWatermark{
		Processed:      s.processed,
		InputSuccess:   s.inputSuccess,
		FailedInputSeq: s.failedInputSeq,
	}
}

// CurrentOutputWatermark returns the current to_client watermark (max of local rendered and client-ACKed output).
func (s *TerminalStream) CurrentOutputWatermark() TermWatermark {
	out := s.rendered
	if s.clientAckOutput > out {
		out = s.clientAckOutput
	}
	return TermWatermark{
		Processed: out,
	}
}

// ShouldMirrorOutput implements the docs/transport.md §3 output hot-standby rule:
// ciphertext <= 4 KiB AND per-stream rate <= 32 KiB/s (burst 64 KiB).
func (s *TerminalStream) ShouldMirrorOutput(nowMs int64, ciphertextBytes int) bool {
	if ciphertextBytes <= 0 || ciphertextBytes > TermHotStandbyMaxBytes {
		return false
	}
	if !s.mirrorInited {
		s.mirrorBucket = float64(TermHotStandbyBurst)
		s.mirrorLastMs = nowMs
		s.mirrorInited = true
	}
	if nowMs > s.mirrorLastMs {
		elapsedSec := float64(nowMs-s.mirrorLastMs) / 1000.0
		s.mirrorBucket += elapsedSec * float64(TermHotStandbyRateBPS)
		if s.mirrorBucket > float64(TermHotStandbyBurst) {
			s.mirrorBucket = float64(TermHotStandbyBurst)
		}
		s.mirrorLastMs = nowMs
	}
	need := float64(ciphertextBytes)
	if s.mirrorBucket < need {
		return false
	}
	s.mirrorBucket -= need
	return true
}

// RecordOutputReplay stores a sealed output frame in the bounded 2 MiB / 512 frames / 30s replay buffer.
func (s *TerminalStream) RecordOutputReplay(now uint64, f TermFrame) {
	s.replay = append(s.replay, termReplayItem{frame: f, recordedAt: now})
	s.replayBytes += len(f.RawEnvelope)
	s.pruneReplay(now)
}

// ReplayOutput returns sealed output frames in [fromSeq, throughSeq] within maxBytes/maxFrames.
// Window overflow returns ErrTermReplayWindow and sets NetworkRecovery (never Input fail-stop).
func (s *TerminalStream) ReplayOutput(now uint64, fromSeq, throughSeq uint64, maxBytes, maxFrames uint32) ([]TermFrame, error) {
	s.pruneReplay(now)
	if s.Stopped || len(s.replay) == 0 || fromSeq == 0 || fromSeq < s.replay[0].frame.Seq {
		s.NetworkRecovery = true
		return nil, ErrTermReplayWindow
	}
	var out []TermFrame
	var totalBytes uint32
	for _, item := range s.replay {
		f := item.frame
		if f.Seq < fromSeq {
			continue
		}
		if throughSeq > 0 && f.Seq > throughSeq {
			break
		}
		if f.DeadlineMs > 0 && now >= f.DeadlineMs {
			s.NetworkRecovery = true
			return nil, ErrTermExpired
		}
		if maxFrames > 0 && uint32(len(out)) >= maxFrames {
			break
		}
		if maxBytes > 0 && totalBytes+uint32(len(f.RawEnvelope)) > maxBytes {
			break
		}
		out = append(out, f)
		totalBytes += uint32(len(f.RawEnvelope))
	}
	return out, nil
}

func (s *TerminalStream) refreshInputGap() {
	missing := s.processed + 1
	if s.inflight != nil && s.inflight.Seq == missing {
		missing++
	}
	for {
		if _, ok := s.inputPending[missing]; !ok {
			break
		}
		missing++
	}
	s.inputGapDue = 0
	for seq, q := range s.inputPending {
		if seq > missing {
			due := q.firstSeen + TermGapTimeoutMs
			if q.frame.DeadlineMs > 0 && q.frame.DeadlineMs < due {
				due = q.frame.DeadlineMs
			}
			if s.inputGapDue == 0 || due < s.inputGapDue {
				s.inputGapDue = due
			}
		}
	}
}

func (s *TerminalStream) pruneReplay(now uint64) {
	drop := 0
	for drop < len(s.replay) && (len(s.replay)-drop > TermOutputReplayMaxFrames || s.replayBytes > TermOutputReplayMaxBytes || (now >= s.replay[drop].recordedAt && now-s.replay[drop].recordedAt >= TermOutputReplayMaxMs)) {
		s.replayBytes -= len(s.replay[drop].frame.RawEnvelope)
		drop++
	}
	if drop == 0 {
		return
	}
	if drop == len(s.replay) {
		clear(s.replay)
		s.replay = nil
		return
	}
	rem := copy(s.replay, s.replay[drop:])
	clear(s.replay[rem:])
	s.replay = s.replay[:rem]
}
