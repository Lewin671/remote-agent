package transport

import (
	"github.com/Lewin671/remote-agent/shared/linkcore"
)

func (c *Coordinator) requestPcStats(pcID uint64, b *pcBinding, r *coordRound) {
	if b == nil || r == nil || b.statsInFlight {
		return
	}
	b.statsInFlight = true
	c.emit(CoordDcReadStats{PCID: pcID, RoundID: r.id, Use: b.use})
}

func (c *Coordinator) stepFailedPcClosers(now int64) {
	if len(c.pcs) == 0 {
		return
	}
	pcIDs := make([]uint64, 0, len(c.pcs))
	for id, b := range c.pcs {
		if b != nil && b.closingOnFailure && b.failCloseAt > 0 && now >= b.failCloseAt {
			pcIDs = append(pcIDs, id)
		}
	}
	for i := 1; i < len(pcIDs); i++ {
		for j := i; j > 0 && pcIDs[j] < pcIDs[j-1]; j-- {
			pcIDs[j], pcIDs[j-1] = pcIDs[j-1], pcIDs[j]
		}
	}
	for _, pcID := range pcIDs {
		b, r := c.lookupPC(pcID)
		if b == nil || !b.closingOnFailure || b.failCloseAt <= 0 || now < b.failCloseAt {
			continue
		}
		c.finishFailedPcClose(now, r, b, pcID)
	}
}

func (c *Coordinator) finishFailedPcClose(now int64, r *coordRound, b *pcBinding, pcID uint64) {
	b.closingOnFailure = false
	b.failCloseAt = 0
	b.statsInFlight = false
	c.handleEngine(now, DiagPathEnd{
		Round:  r.id,
		Use:    b.use,
		Cause:  ClosePCFailed,
		Probes: b.probeStats(now),
		Rx:     b.rxStats(now),
	})
	b.probe.Reset()
	b.probeSamples = nil
	r.dcOpen[b.use] = false
	delete(r.localToGlobal, b.localID)
	if r.globalPC[b.use] == pcID {
		r.globalPC[b.use] = 0
	}
	c.markPCClosed(now, r, b, pcID)
	delete(c.pcs, pcID)
	c.emit(CoordPcClose{PCID: pcID, Reason: "pc_failed"})
	if !r.ended {
		_ = c.stepSession(now, r, linkcore.PCClosed{ID: b.localID})
		if !b.confirmed {
			_ = c.stepSession(now, r, linkcore.PCStateChanged{
				ID:    b.localID,
				State: linkcore.PCFailed,
				Valid: !r.ended && c.engine.SignalAuthorized(now, r.id),
			})
		}
		if r.deadlineTicked && r.globalPC[UseRead] == 0 && r.globalPC[UseBulk] == 0 {
			_ = c.stepSession(now, r, linkcore.Tick{})
		}
	}
}

func (c *Coordinator) stepProbeTrackers(now int64) {
	if len(c.pcs) == 0 {
		return
	}
	pcIDs := make([]uint64, 0, len(c.pcs))
	for id := range c.pcs {
		pcIDs = append(pcIDs, id)
	}
	for i := 1; i < len(pcIDs); i++ {
		for j := i; j > 0 && pcIDs[j] < pcIDs[j-1]; j-- {
			pcIDs[j], pcIDs[j-1] = pcIDs[j-1], pcIDs[j]
		}
	}
	for _, pcID := range pcIDs {
		b, r := c.lookupPC(pcID)
		if b == nil || !b.confirmed || r.ended {
			continue
		}
		ready := r.dcOpen[b.use]
		needEntropy := false
		raw, timedOut := b.probe.Tick(now, ready, func() ([16]byte, bool) {
			var nonce [16]byte
			if _, err := c.randPool.Read(nonce[:]); err != nil {
				needEntropy = true
				return nonce, false
			}
			return nonce, true
		})
		if needEntropy {
			c.maybeNeedEntropy(CoordEntropyRefillBytes)
		}
		if len(raw) == linkcore.ProbeFrameBytes {
			c.emit(CoordPcSendProbe{PCID: pcID, Raw: raw})
			c.maybeLowWater()
		}
		if timedOut {
			c.sayBye(now, r, b, pcID, linkcore.ByeProbeTimeout)
			c.handleEngine(now, DiagPathEnd{
				Round:  r.id,
				Use:    b.use,
				Cause:  CloseProbeTimeout,
				Probes: b.probeStats(now),
				Rx:     b.rxStats(now),
			})
			b.probeSamples = nil
			delete(r.localToGlobal, b.localID)
			if r.globalPC[b.use] == pcID {
				r.globalPC[b.use] = 0
			}
			c.markPCClosed(now, r, b, pcID)
			delete(c.pcs, pcID)
			_ = c.stepSession(now, r, linkcore.PCClosed{ID: b.localID})
			c.emit(CoordPcClose{PCID: pcID, Reason: "probe_timeout"})
		}
	}
}

// InboundDCContext returns routing metadata for an arriving DataChannel message on pcID.
func (c *Coordinator) InboundDCContext(now int64, pcID uint64) (roundID RoundID, machineID string, use Use, ok bool) {
	b, r := c.lookupPC(pcID)
	if b == nil || !b.confirmed || r.ended || !c.engine.SignalAuthorized(now, r.id) {
		return 0, "", UseBoth, false
	}
	return r.id, r.machine, b.use, true
}

// PushedEventAllowed checks whether a DataChannel pushed Event envelope is authorized.
func (c *Coordinator) PushedEventAllowed(now int64, id RoundID, use Use, machine, sender string) bool {
	return c.engine.PushedEventAllowed(now, id, use, machine, sender)
}

// PrepareAttempt chooses Direct vs Relay for a read or bulk command/transfer and returns a tracked ticket.
func (c *Coordinator) PrepareAttempt(now int64, machineID string, h Hint, deadlineMs int64, forceRelay bool) RouteDecision {
	ticketDeadline := deadlineMs
	if ticketDeadline <= 0 {
		ticketDeadline = now + defaultTicketTTLMs
	}
	if !forceRelay {
		if ticket, ok := c.engine.Attempt(now, machineID, h); ok {
			if r := c.rounds[ticket.Round]; r != nil {
				u := useOf(h)
				if pcID := r.globalPC[u]; pcID != 0 {
					if b := c.pcs[pcID]; b != nil && !b.closingOnFailure {
						c.nextTicketID++
						tid := c.nextTicketID
						c.tickets[tid] = trackedTicket{ticket: ticket, useDirect: true, pcID: pcID, deadlineMs: ticketDeadline}
						timeoutMs := AttemptTimeoutMs(deadlineMs, now)
						if h.SlowCompute {
							timeoutMs = HeavyAttemptTimeoutMs(deadlineMs, now)
						}
						return RouteDecision{
							UseDirect: true,
							PCID:      pcID,
							TicketID:  tid,
							TimeoutMs: timeoutMs,
						}
					}
				}
			}
		}
	}
	t := c.engine.Track(machineID, h)
	c.nextTicketID++
	tid := c.nextTicketID
	c.tickets[tid] = trackedTicket{ticket: t, useDirect: false, deadlineMs: ticketDeadline}
	return RouteDecision{UseDirect: false, TicketID: tid}
}

// PrepareInteractive returns a direct AttemptInteractive ticket if the read path is ready.
func (c *Coordinator) PrepareInteractive(now int64, machineID string, deadlineMs int64) (RouteDecision, bool) {
	ticket, ok := c.engine.AttemptInteractive(now, machineID)
	if !ok {
		return RouteDecision{}, false
	}
	r := c.rounds[ticket.Round]
	if r == nil {
		return RouteDecision{}, false
	}
	pcID := r.globalPC[UseRead]
	if pcID == 0 {
		return RouteDecision{}, false
	}
	if b := c.pcs[pcID]; b == nil || b.closingOnFailure {
		return RouteDecision{}, false
	}
	ticketDeadline := deadlineMs
	if ticketDeadline <= 0 {
		ticketDeadline = now + defaultTicketTTLMs
	}
	c.nextTicketID++
	tid := c.nextTicketID
	c.tickets[tid] = trackedTicket{ticket: ticket, useDirect: true, pcID: pcID, deadlineMs: ticketDeadline}
	return RouteDecision{
		UseDirect: true,
		PCID:      pcID,
		TicketID:  tid,
		TimeoutMs: AttemptTimeoutMs(deadlineMs, now),
	}, true
}

// ObserveTicket records a verified Daemon completion on the tracked ticket.
func (c *Coordinator) ObserveTicket(now int64, ticketID uint64, direct bool, bytes int64, ms float64) []CoordEffect {
	t, ok := c.tickets[ticketID]
	if !ok {
		return nil
	}
	delete(c.tickets, ticketID)
	if effs := c.engine.Observe(now, t.ticket, direct, bytes, ms); len(effs) > 0 {
		c.applyEngineEffects(now, effs, nil)
	}
	return c.take()
}

// HasLiveProbeEcho reports whether ticketID's direct PeerConnection has a fresh
// liveness probe echo with no missed probes, indicating the direct transport
// itself is healthy even if a slow daemon command hit its attempt timeout.
func (c *Coordinator) HasLiveProbeEcho(now int64, ticketID uint64) bool {
	t, ok := c.tickets[ticketID]
	if !ok || !t.useDirect || t.pcID == 0 {
		return false
	}
	b := c.pcs[t.pcID]
	if b == nil || !b.confirmed || b.closingOnFailure {
		return false
	}
	st := b.probe.Stats()
	if !st.HasLastEcho || st.Missed > 0 {
		return false
	}
	const liveEchoWindowMs = 2*linkcore.ProbeIntervalMs + 500
	return now-st.LastEchoAt <= liveEchoWindowMs
}

// FailTicket records a transport failure on a tracked direct ticket.
func (c *Coordinator) FailTicket(now int64, ticketID uint64) []CoordEffect {
	t, ok := c.tickets[ticketID]
	if !ok {
		return nil
	}
	delete(c.tickets, ticketID)
	if effs := c.engine.Failed(now, t.ticket); len(effs) > 0 {
		c.applyEngineEffects(now, effs, nil)
	}
	return c.take()
}

// ReleaseTicket drops an uncompleted ticket without reporting a direct failure or observation.
func (c *Coordinator) ReleaseTicket(ticketID uint64) {
	if ticketID != 0 {
		delete(c.tickets, ticketID)
	}
}

// PruneTickets sweeps abandoned tickets whose deadline + grace window has passed.
func (c *Coordinator) PruneTickets(now int64) {
	for id, t := range c.tickets {
		if now >= t.deadlineMs+ticketPruneGraceMs {
			delete(c.tickets, id)
		}
	}
}

// ClearTickets drops all tracked route tickets (e.g., on sync stop).
func (c *Coordinator) ClearTickets() {
	clear(c.tickets)
}

// PendingTicketCount returns the number of currently tracked tickets (for diagnostics/tests).
func (c *Coordinator) PendingTicketCount() int {
	return len(c.tickets)
}

// NextTimers returns the next due wall/mono timestamps for engine tick and direct session tick.
func (c *Coordinator) NextTimers(now int64) (engineAt int64, engineOK bool, sessionAt int64, sessionOK bool) {
	if c.hasEngineTick {
		engineAt, engineOK = c.engineTickAt, true
	}
	addSess := func(at int64) {
		if !sessionOK || at < sessionAt {
			sessionAt, sessionOK = at, true
		}
	}
	for _, r := range c.rounds {
		if r.ended {
			continue
		}
		v := r.session.View()
		if due, ok := r.session.NextTimer(); ok {
			addSess(int64(due))
		}
		if !v.Retired && r.session.Deadline() > lateStatsSampleLeadMs {
			if (!r.sampledLate[UseRead] && !r.confirmed[UseRead]) || (!r.sampledLate[UseBulk] && !r.confirmed[UseBulk]) {
				addSess(int64(r.session.Deadline()) - lateStatsSampleLeadMs)
			}
		}
		if !v.Retired && !r.deadlineTicked {
			addSess(int64(r.session.Deadline()))
		}
		if v.Retired {
			addSess(int64(r.session.RetainUntil()))
		}
	}
	for _, ps := range c.pendingStarts {
		addSess(ps.deadlineAt)
	}
	for _, s := range c.pendingSignals {
		addSess(s.deadline)
	}
	for _, b := range c.pcs {
		if b == nil {
			continue
		}
		if b.closingOnFailure && b.failCloseAt > 0 {
			d := b.failCloseAt
			if d < now {
				d = now
			}
			addSess(d)
		}
		if !b.confirmed {
			continue
		}
		r := c.rounds[b.roundID]
		ready := r != nil && !r.ended && r.dcOpen[b.use]
		if due, ok := b.probe.NextDue(ready); ok {
			if due < now {
				due = now
			}
			addSess(due)
		}
	}
	for _, ct := range c.termStreams {
		if ct == nil {
			continue
		}
		if due, ok := ct.stream.NextDue(); ok {
			d := int64(due)
			if d < now {
				d = now
			}
			addSess(d)
		}
		if ct.disconnectedAll {
			d := ct.disconnectedAt + termDisconnectTimeoutMs
			if d < now {
				d = now
			}
			addSess(d)
		}
		if ct.relayRetryAt > 0 {
			d := ct.relayRetryAt
			if d < now {
				d = now
			}
			addSess(d)
		}
		if ct.queryInFlight && ct.querySentAt > 0 {
			d := ct.querySentAt + termQueryRetryMs
			if d < now {
				d = now
			}
			addSess(d)
		}
		if ct.barrierInFlight && ct.barrierSentAt > 0 {
			d := ct.barrierSentAt + int64(linkcore.TermBarrierTimeoutMs)
			if d < now {
				d = now
			}
			addSess(d)
		}
		if ct.stream.OutputGapDue() > 0 && ct.replayDueAt > 0 {
			d := ct.replayDueAt
			if d < now {
				d = now
			}
			addSess(d)
		}
	}
	return
}

func (c *Coordinator) isClosingOnFailure(machineID string, u Use) bool {
	if p := c.engine.peers[machineID]; p != nil {
		if r := c.rounds[p.id]; r != nil {
			if pcID := r.globalPC[u]; pcID != 0 {
				if b := c.pcs[pcID]; b != nil && b.closingOnFailure {
					return true
				}
			}
		}
	}
	return false
}

// Query helpers delegated to Engine:
func (c *Coordinator) Ready(now int64, machineID string, h Hint) bool {
	if !c.engine.Ready(now, machineID, h) {
		return false
	}
	return !c.isClosingOnFailure(machineID, useOf(h))
}

func (c *Coordinator) Status(now int64, machineID string) Status {
	st := c.engine.Status(now, machineID)
	c.fillReadProbeSamples(now, machineID, &st.Measured)
	return st
}

func (c *Coordinator) fillReadProbeSamples(now int64, machineID string, m *Measured) {
	if c == nil || m == nil || machineID == "" {
		return
	}
	p := c.engine.peers[machineID]
	if p == nil {
		return
	}
	r := c.rounds[p.id]
	if r == nil || r.ended || !r.confirmed[UseRead] || !r.dcOpen[UseRead] {
		return
	}
	pcID := r.globalPC[UseRead]
	if pcID == 0 {
		return
	}
	b := c.pcs[pcID]
	if b == nil || !b.confirmed || b.closedNotified || len(b.probeSamples) == 0 {
		return
	}
	n := 0
	for _, s := range b.probeSamples {
		if now-s.AtMs <= DirectProbeWindowMs && n < DirectProbeKeepSamples {
			m.ProbeSamples[n] = s
			n++
		}
	}
	m.ProbeSampleCount = n
}

// ReadProbeSamples returns recent direct liveness probe RTT samples for machineID's active read path.
func (c *Coordinator) ReadProbeSamples(now int64, machineID string) []ProbeSample {
	m := c.Status(now, machineID).Measured
	if m.ProbeSampleCount == 0 {
		return nil
	}
	out := make([]ProbeSample, m.ProbeSampleCount)
	copy(out, m.ProbeSamples[:m.ProbeSampleCount])
	return out
}

func (c *Coordinator) FileRoute(now int64, machineID string) Route {
	return c.engine.FileRoute(now, machineID)
}

func (c *Coordinator) Capabilities(now int64, machineID string) (Caps, bool) {
	return c.engine.Capabilities(now, machineID)
}

func (c *Coordinator) Phase2CommandsReady(now int64, machineID string) bool {
	return c.engine.Phase2CommandsReady(now, machineID)
}

func (c *Coordinator) TerminalReady(now int64, machineID string) bool {
	if !c.engine.TerminalReady(now, machineID) {
		return false
	}
	return !c.isClosingOnFailure(machineID, UseRead)
}

func (c *Coordinator) Enabled(machineID string) bool { return c.engine.enabled(machineID) }

func (c *Coordinator) Diagnostics(machineID string) ([]*RoundData, int64, bool) {
	return c.engine.Diagnostics(machineID)
}
