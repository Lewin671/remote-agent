package linkcore

import "github.com/Lewin671/remote-agent/shared/peerwire"

// drainActions runs accepted PC messages in order, one SDK call at a time;
// the call's result event resumes it. Readiness is judged only when no SDK
// call is outstanding: an action still queued behind it, such as a Restart,
// may yet replace the PC.
func (s *Session) drainActions(i int, now uint64) {
	s.runActions(i, now)
	if s.pcs[i].busy == opNone {
		s.maybeReady(i, now)
	}
}

func (s *Session) runActions(i int, now uint64) {
	p := &s.pcs[i]
	for len(p.actions) > 0 && s.active() && p.busy == opNone {
		a := p.actions[0]
		if a.Generation != p.signal.Generation {
			p.actions[0] = peerwire.Action{}
			p.actions = p.actions[1:]
			if len(p.actions) == 0 {
				p.actions = nil
			}
			continue
		}
		if a.Type == 3 {
			s.emit(BeforeOffer{})
		}
		if a.Type >= 3 && a.Type <= 6 && !s.makePC(i, now) {
			return
		}
		p.actions[0] = peerwire.Action{}
		p.actions = p.actions[1:]
		if len(p.actions) == 0 {
			p.actions = nil
		}
		switch a.Type {
		case 3, 4:
			if !p.signal.Dispatch(a.Original, now) {
				return
			}
			p.busy = opRemoteAnswer
			if a.Type == 3 {
				p.busy = opRemoteOffer
			}
			s.emit(SetRemotePC{p.pc, a.Payload, a.Type == 3})
			return
		case 5:
			if p.pc == 0 || !p.signal.Dispatch(a.Original, now) {
				return
			}
			cs, _, err := peerwire.ReadCandidates(a.Payload)
			if err != nil {
				return
			}
			p.busy = opCandidates
			s.emit(AddCandidatesPC{ID: p.pc, Candidates: cs})
			return
		case 6:
			if p.pc == 0 || !p.signal.Dispatch(a.Original, now) {
				return
			}
			p.busy = opEndCandidates
			s.emit(AddCandidatesPC{ID: p.pc, End: true})
			return
		case 8:
			s.restartPC(i, now)
		case 9:
			p.signal.Closed = true
			if p.pc != 0 {
				s.emit(ClosePC{p.pc, "signal_close_action"})
				p.pc = 0
			}
		}
	}
}

// makePC reports whether the PC of the current generation exists, asking
// for it if it may be created.
func (s *Session) makePC(i int, now uint64) bool {
	p := &s.pcs[i]
	if p.generation != p.signal.Generation {
		s.resetPC(i)
	}
	if p.pc != 0 {
		return true
	}
	if p.creating != 0 || s.retired || now >= s.cfg.Deadline || !s.cfg.Allow() || s.cfg.Policy != nil && !s.cfg.Policy() {
		return false
	}
	if p.retryCreateAt != 0 {
		if now < p.retryCreateAt {
			return false
		}
		p.retryCreateAt = 0
		p.retrySetAt = 0
		p.retryStallTicks = 0
	}
	s.nextPC++
	p.creating = s.nextPC
	s.emit(CreatePC{s.nextPC, uint64(i + 1), p.signal.Generation})
	return false
}

func (s *Session) pcCreated(e PCCreated, now uint64) {
	for i := range s.pcs {
		p := &s.pcs[i]
		if p.pc != 0 && p.pc == e.ID {
			return
		}
		if p.creating == 0 || p.creating != e.ID {
			continue
		}
		p.creating = 0
		if !e.OK {
			if !s.retired && !p.signal.Closed && now < s.cfg.Deadline {
				delay := peerwire.BackoffDelay(50, 500, p.createRetries)
				p.createRetries++
				if next := now + delay; next < s.cfg.Deadline {
					p.retryCreateAt = next
					p.retrySetAt = now
					p.retryStallTicks = 0
				}
			}
			return
		}
		if s.retired || p.signal.Closed || now >= s.cfg.Deadline {
			reason := "peer_closed_round"
			if !s.retired && now >= s.cfg.Deadline {
				reason = "round_deadline"
			} else if !s.retired && p.signal.Closed {
				reason = "signal_closed"
			}
			s.emit(ClosePC{e.ID, reason})
			return
		}
		p.pc, p.pcDone = e.ID, false
		p.retryCreateAt, p.retrySetAt, p.retryStallTicks, p.createRetries = 0, 0, 0, 0
		s.emit(PCChosen{})
		s.maybeOffer(i, now)
		s.drainActions(i, now)
		return
	}
	if e.OK {
		s.emit(ClosePC{e.ID, "generation_reset"}) // created for a generation since reset
	}
}

// current returns the PC whose result this is, if it is still waiting on op.
func (s *Session) current(id uint64, ops ...pcOp) (int, *sessionPC) {
	for i := range s.pcs {
		p := &s.pcs[i]
		if p.pc != 0 && p.pc == id {
			for _, op := range ops {
				if p.busy == op {
					return i, p
				}
			}
		}
	}
	return -1, nil
}

func (s *Session) pcDescribed(e PCDescribed, now uint64) {
	i, p := s.current(e.ID, opDescribeOffer, opDescribeAnswer)
	if p == nil {
		return
	}
	offer := p.busy == opDescribeOffer
	p.busy = opNone
	if !e.OK || p.signal.SetLocal(e.SDP, offer, p.signal.Generation) != nil {
		p.signal.Closed = true
		s.emit(ClosePC{p.pc, "describe_failed"})
		p.pc = 0
		return
	}
	info, _ := peerwire.InspectSDP(e.SDP)
	p.localUfrag, p.localMid = info.Ufrag, info.Mid
	typ := uint64(4)
	if offer {
		typ = 3
	}
	s.sendSignal(i, typ, peerwire.SDPBody(e.SDP), now)
	s.drainActions(i, now)
	s.flush(now)
}

func (s *Session) pcRemoteSet(e PCRemoteSet, now uint64) {
	i, p := s.current(e.ID, opRemoteOffer, opRemoteAnswer)
	if p == nil {
		return
	}
	offer := p.busy == opRemoteOffer
	p.busy = opNone
	if !e.OK {
		p.signal.Closed = true
		s.emit(ClosePC{p.pc, "remote_description_rejected"})
		p.pc = 0
		return
	}
	if offer {
		p.busy = opDescribeAnswer
		s.emit(DescribePC{p.pc, false})
		return
	}
	s.drainActions(i, now)
}

func (s *Session) pcCandidatesAdded(e PCCandidatesAdded, now uint64) {
	i, p := s.current(e.ID, opCandidates, opEndCandidates)
	if p == nil {
		return
	}
	p.busy = opNone
	s.drainActions(i, now)
}

// pcEvent runs f for an SDK callback of the current PC of the current
// generation; valid is the PC's own admission.
func (s *Session) pcEvent(id, now uint64, valid bool, f func(int, *sessionPC)) {
	for i := range s.pcs {
		p := &s.pcs[i]
		if p.pc == 0 || p.pc != id {
			continue
		}
		if !s.active() || p.generation != p.signal.Generation || !valid {
			return
		}
		f(i, p)
		return
	}
}

func (s *Session) maybeOffer(i int, now uint64) {
	p := &s.pcs[i]
	if p.busy != opNone || !p.signal.BootReady || !p.signal.Offerer() || p.signal.LocalSDP || p.signal.Closed || !s.active() || now >= s.cfg.Deadline || !s.cfg.Allow() || (s.cfg.Policy != nil && !s.cfg.Policy()) {
		return
	}
	if p.pc == 0 && p.creating == 0 {
		s.emit(BeforeOffer{})
	}
	if !s.makePC(i, now) {
		return
	}
	p.busy = opDescribeOffer
	s.emit(DescribePC{p.pc, true})
}

func (s *Session) maybeReady(i int, now uint64) {
	p := &s.pcs[i]
	if p.pc == 0 || p.busy != opNone {
		return
	}
	if !p.confirmed && !p.confirming && p.signal.LocalSDP && p.signal.RemoteSDP && p.signal.DTLS {
		p.confirming = s.sendSignal(i, 7, p.signal.ConfirmBody(), now)
	}
	// A connected DTLS transport and the peer's confirmation are the proof that
	// the pair works; a server-reflexive candidate is not required. Requiring
	// one would keep a computer with a public address and no NAT, or any pair
	// whose STUN is unreachable, on the relay although the path is up.
	if p.confirmed && !p.announced && p.signal.Ready() {
		p.announced = true
		p.business = true
		s.established = true
		s.emit(ConfirmPC{p.pc, uint64(i + 1)})
		if s.pcs[0].announced && s.pcs[1].announced {
			s.finishRound()
		}
	}
}

// Replacement SDK objects are reserved only after the old PC actually closes.
// Pending actions are retried; neither a gap nor restart resets the round.
func (s *Session) resetPC(i int) {
	p := &s.pcs[i]
	if p.pc != 0 {
		s.emit(ClosePC{p.pc, "generation_reset"})
	}
	p.pc, p.pcDone, p.creating, p.busy = 0, false, 0, opNone
	p.retryCreateAt, p.createRetries = 0, 0
	p.generation = p.signal.Generation
	p.seq = 0
	if p.sender != nil {
		for k := range p.sender.Pending {
			delete(s.sentMeta, k)
		}
	}
	p.sender = peerwire.NewSender(s.cfg.Deadline)
	p.batch = peerwire.CandidateBatcher{Generation: p.signal.Generation, Deadline: s.cfg.Deadline, Binding: 1}
	p.business = false
	p.confirmed, p.confirming = false, false
	p.announced = false
	p.ended = false
	p.restartSent, p.restartPending = false, false
	p.localUfrag = nil
	p.localMid = nil
}

func (s *Session) restartPC(i int, now uint64) {
	p := &s.pcs[i]
	if now >= s.cfg.Deadline || !s.active() {
		return
	}
	if p.signal.Offerer() {
		if p.signal.NextGeneration(p.signal.Generation+1) != nil {
			return
		}
		s.resetPC(i)
		p.actions = nil
		s.maybeOffer(i, now)
	} else if !p.restartSent && !p.restartPending {
		body := peerwire.PB(peerwire.B(1, peerwire.PB(peerwire.U(1, uint64(i+1)), peerwire.U(2, p.signal.Generation))))
		p.restartPending = s.sendSignal(i, 8, body, now)
	}
}
