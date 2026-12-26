package transport

import (
	"bytes"
	"slices"

	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/peerwire"
)

// ProvideRandomBytes adds raw OS CSPRNG bytes to Coordinator's entropy pool and
// resumes any queued handshake starts, frame seals, or Engine jitter requests.
func (c *Coordinator) ProvideRandomBytes(now int64, raw []byte) []CoordEffect {
	return c.ProvideRandomBytesWithShared(now, raw, true)
}

// DrainRandomWaiters appends raw (if appendBytes is true) and resumes any
// queued Coordinator operations using the shared entropy pool.
func (c *Coordinator) ProvideRandomBytesWithShared(now int64, raw []byte, appendBytes bool) []CoordEffect {
	wasHasInstance := c.hasInstance
	c.entropyAsked = false
	if appendBytes && len(raw) > 0 {
		c.randPool.Append(raw)
	}
	if !c.hasInstance && c.randPool.Avail() >= 48 {
		c.instance = make([]byte, 16)
		c.boot = make([]byte, 32)
		_, _ = c.randPool.Read(c.instance)
		_, _ = c.randPool.Read(c.boot)
		c.hasInstance = true
		if len(c.selfPub.ID) > 0 {
			c.selfPub.Instance = c.instance
			c.selfPub.Boot = c.boot
		}
	}
	if c.pendingEngineUnits > 0 && c.randPool.Avail() >= c.pendingEngineUnits*8 {
		n := c.pendingEngineUnits
		c.pendingEngineUnits = 0
		units := make([]float64, n)
		for i := range units {
			u, _ := c.randPool.TakeUnitFloat()
			units[i] = u
		}
		more := c.engine.Handle(now, Entropy{Units: units})
		c.applyEngineEffects(now, more, nil)
	}
	for _, id := range c.sortedRoundIDs() {
		r := c.rounds[id]
		if r == nil || r.ended || !r.session.NeedsEntropy() {
			continue
		}
		_ = c.stepSession(now, r, linkcore.EntropyReady{})
	}
	if c.hasInstance {
		c.drainPendingStarts(now)
		c.drainPendingSignalsReady(now)
	}
	c.retryPendingClientControls(now)
	if !wasHasInstance && c.hasInstance && c.hasSnap && c.mainOnline && c.foreground && len(c.rounds) == 0 && len(c.pendingStarts) == 0 {
		c.handleEngine(now, DiscoverNow{})
	}
	c.maybeNeedPendingEntropy()
	return c.take()
}

// OnSecuritySnapshot installs a verified directory/lease/codec snapshot.
func (c *Coordinator) OnSecuritySnapshot(now int64, snap CoordSecuritySnapshot) []CoordEffect {
	prevSelfX := c.snap.SelfXPub
	prevCodecReady := c.codec != nil
	c.snap = snap
	c.hasSnap = true
	if prevSelfX != snap.SelfXPub {
		clear(c.dhCache)
		clear(c.agreeInFlight)
	}
	clear(c.members)
	var machines []string
	for _, m := range snap.Members {
		c.members[m.ID] = m
		if m.isMachine() {
			machines = append(machines, m.ID)
		}
	}
	if snap.SelfID != "" {
		c.selfPub = peerwire.Public{
			ID:       []byte(snap.SelfID),
			Role:     1,
			Instance: c.instance,
			Boot:     c.boot,
			Sign:     append([]byte(nil), snap.SelfEdPub[:]...),
			Box:      append([]byte(nil), snap.SelfXPub[:]...),
		}
	}
	c.rebuildCodec()

	c.handleEngine(now, SecuritySynced{
		Member:        snap.Member,
		Account:       snap.Account,
		Head:          snap.Head,
		StartedAt:     snap.StartedAt,
		LeaseNotAfter: snap.LeaseNotAfter,
		Machines:      machines,
	})
	c.handleEngine(now, AuthorizeDone{OK: snap.Member})

	if snap.Member {
		for _, m := range snap.Members {
			if !m.isMachine() {
				continue
			}
			c.ensureAgree(m.ID, m.XPub)
		}
	}
	if c.codec != nil {
		c.drainPendingStarts(now)
		if !prevCodecReady {
			c.handleEngine(now, DiscoverNow{})
		}
	}
	return c.take()
}

// OnSecurityInstalled invalidates active rounds if the installed record changed heads or ended membership.
func (c *Coordinator) OnSecurityInstalled(now int64, member bool, account, head string) []CoordEffect {
	c.handleEngine(now, SecurityInstalled{
		Member:  member,
		Account: account,
		Head:    head,
	})
	return c.take()
}

// OnAuthorizeDone closes the Engine's authorizing gate after a security sync attempt completes or skips.
func (c *Coordinator) OnAuthorizeDone(now int64, ok bool) []CoordEffect {
	c.handleEngine(now, AuthorizeDone{OK: ok})
	return c.take()
}

// OnSecurityRejected invalidates active rounds after a failed security sync.
func (c *Coordinator) OnSecurityRejected(now int64) []CoordEffect {
	c.handleEngine(now, SecurityRejected{})
	c.handleEngine(now, AuthorizeDone{OK: false})
	return c.take()
}

// CodecReady reports whether peer frames can currently be encoded, i.e. the
// latest security snapshot yielded a codec.
func (c *Coordinator) CodecReady() bool { return c.codec != nil }

func (c *Coordinator) rebuildCodec() {
	if !c.hasSnap || c.snap.Account == "" || c.snap.Epoch == 0 {
		c.codec = nil
		c.engine.SetCodecReady(false)
		return
	}
	codec, err := peerwire.NewCodec(c.snap.Account, c.snap.Domain, c.snap.HeadHash, c.snap.Epoch, c.cfg.ProtocolVersion, c.snap.PeerPSK)
	if err != nil {
		c.codec = nil
		c.engine.SetCodecReady(false)
		return
	}
	c.codec = codec
	c.engine.SetCodecReady(true)
}

func (c *Coordinator) ensureAgree(peerID string, xPub [32]byte) ([]byte, bool) {
	key := dhKey{peerID: peerID, xPub: xPub}
	if sec, ok := c.dhCache[key]; ok {
		return sec, true
	}
	if !c.hasSnap || !c.snap.Member {
		return nil, false
	}
	if _, inflight := c.agreeInFlight[key]; !inflight {
		c.nextAgreeOp++
		opID := c.nextAgreeOp
		c.agreeInFlight[key] = opID
		c.agreeOps[opID] = agreeOp{peerID: peerID, xPub: xPub, selfXPub: c.snap.SelfXPub}
		c.emit(CoordKeyAgree{OpID: opID, PeerID: peerID, PeerXPub: xPub})
	}
	return nil, false
}

// OnKeyAgreed delivers the computed X25519 shared secret for opID.
// When ok is false (or shared is not 32 bytes), any pending signals and
// pending outbound rounds waiting on this key agreement are reclaimed
// immediately instead of hanging until their 10s round deadline.
func (c *Coordinator) OnKeyAgreed(now int64, opID uint64, shared []byte, ok bool) []CoordEffect {
	op, exists := c.agreeOps[opID]
	if !exists {
		return nil
	}
	delete(c.agreeOps, opID)
	key := dhKey{peerID: op.peerID, xPub: op.xPub}
	if c.agreeInFlight[key] == opID {
		delete(c.agreeInFlight, key)
	}
	if op.selfXPub != c.snap.SelfXPub {
		return c.take()
	}
	if !ok || len(shared) != 32 {
		c.dropPendingForPeer(now, op.peerID, op.xPub)
		return c.take()
	}
	c.dhCache[key] = append([]byte(nil), shared...)
	c.flushPendingStarts(now, op.peerID, op.xPub, shared)
	c.flushPendingSignals(now, op.peerID, op.xPub, shared)
	return c.take()
}

// OnKeySigned delivers the Ed25519 signature for SignFrame OpID.
// When ok is false, the signing failure is propagated to linkcore with a nil signature
// so pending rounds abort promptly instead of hanging until timeout.
func (c *Coordinator) OnKeySigned(now int64, opID uint64, sig []byte, ok bool) []CoordEffect {
	so, exists := c.signOps[opID]
	if !exists {
		return nil
	}
	delete(c.signOps, opID)
	r := c.rounds[so.roundID]
	if r == nil || r.ended {
		return nil
	}
	if !ok {
		sig = nil
	}
	_ = c.stepSession(now, r, linkcore.FrameSigned{Op: so.sessOp, Signature: sig})
	return c.take()
}

// OnSignalReceived admits and processes a PeerFrameDelivery sealed outer frame from the main WS.
func (c *Coordinator) OnSignalReceived(now int64, raw []byte) []CoordEffect {
	if c.codec == nil || len(raw) == 0 || len(raw) > InboundFrameMax {
		return nil
	}
	f, err := peerwire.Parse(raw, 5)
	if err != nil || len(f) != 5 {
		return nil
	}
	fromB, ok1 := f[1]
	toB, ok2 := f[2]
	clsF, ok3 := f[3]
	idB, ok4 := f[4]
	if !ok1 || !ok2 || !ok3 || !ok4 || !fromB.Bytes || !toB.Bytes || clsF.Bytes || !idB.Bytes {
		return nil
	}
	if len(fromB.B) != 32 || !bytes.Equal(toB.B, c.selfPub.ID) || len(idB.B) != 16 {
		return nil
	}
	source := string(fromB.B)
	cls := int(clsF.U)
	if !c.engine.AdmitSignal(now, source, len(raw), cls) {
		return nil
	}
	member, ok := c.members[source]
	if !ok || !member.isMachine() {
		c.engine.SignalDone(source, len(raw))
		return nil
	}
	frozen := append([]byte(nil), raw...)
	shared, ready := c.ensureAgree(source, member.XPub)
	if !c.hasInstance {
		c.maybeNeedEntropy(CoordEntropyRefillBytes)
	}
	if !ready || !c.hasInstance {
		if len(c.pendingSignals) >= maxPendingSignalsTotal || c.countPendingSignals(source) >= maxPendingSignalsPerPeer {
			c.engine.SignalDone(source, len(frozen))
			return c.take()
		}
		c.pendingSignals = append(c.pendingSignals, &pendingInboundSignal{
			source:   source,
			xPub:     member.XPub,
			raw:      frozen,
			deadline: now + int64(RoundMs),
		})
		return c.take()
	}
	c.processSignalFrame(now, source, member, shared, frozen)
	c.engine.SignalDone(source, len(frozen))
	return c.take()
}

func (c *Coordinator) countPendingSignals(source string) int {
	n := 0
	for _, s := range c.pendingSignals {
		if s.source == source {
			n++
		}
	}
	return n
}

func (c *Coordinator) dropPendingForPeer(now int64, peerID string, xPub [32]byte) {
	kept := c.pendingSignals[:0]
	for _, s := range c.pendingSignals {
		if s.source == peerID && s.xPub == xPub {
			c.engine.SignalDone(s.source, len(s.raw))
			continue
		}
		kept = append(kept, s)
	}
	c.pendingSignals = kept

	var failedStarts []RoundID
	for id, ps := range c.pendingStarts {
		if ps != nil && ps.machine == peerID && ps.xPub == xPub {
			failedStarts = append(failedStarts, id)
		}
	}
	slices.Sort(failedStarts)
	for _, id := range failedStarts {
		delete(c.pendingStarts, id)
		c.handleEngine(now, RoundEnded{Round: id})
	}
}

func (c *Coordinator) prunePendingSignals(now int64) {
	kept := c.pendingSignals[:0]
	for _, s := range c.pendingSignals {
		if now >= s.deadline {
			c.engine.SignalDone(s.source, len(s.raw))
			continue
		}
		kept = append(kept, s)
	}
	c.pendingSignals = kept
}

func (c *Coordinator) flushPendingStarts(now int64, peerID string, xPub [32]byte, shared []byte) {
	if !c.hasInstance {
		return
	}
	c.drainPendingStarts(now)
}

func (c *Coordinator) drainPendingStarts(now int64) {
	if !c.hasInstance || c.codec == nil || len(c.pendingStarts) == 0 {
		return
	}
	ids := make([]RoundID, 0, len(c.pendingStarts))
	for id := range c.pendingStarts {
		ids = append(ids, id)
	}
	for i := 1; i < len(ids); i++ {
		for j := i; j > 0 && ids[j] < ids[j-1]; j-- {
			ids[j], ids[j-1] = ids[j-1], ids[j]
		}
	}
	for _, id := range ids {
		ps := c.pendingStarts[id]
		if ps == nil {
			continue
		}
		if now >= ps.deadlineAt || c.engine.rounds[id] == nil {
			delete(c.pendingStarts, id)
			if c.engine.rounds[id] != nil {
				c.handleEngine(now, RoundEnded{Round: id, TimedOut: true})
			}
			continue
		}
		m, ok := c.members[ps.machine]
		if !ok || !m.isMachine() || m.XPub != ps.xPub {
			delete(c.pendingStarts, id)
			c.handleEngine(now, RoundEnded{Round: id})
			continue
		}
		shared, ready := c.dhCache[dhKey{peerID: m.ID, xPub: m.XPub}]
		if !ready {
			continue
		}
		if c.randPool.Avail() < 16+peerwire.SealEntropy {
			c.maybeNeedEntropy(CoordEntropyRefillBytes)
			continue
		}
		delete(c.pendingStarts, id)
		c.startOutboundRound(now, id, m, shared, ps.deadlineAt)
	}
}

func (c *Coordinator) flushPendingSignals(now int64, peerID string, xPub [32]byte, shared []byte) {
	if !c.hasInstance {
		return
	}
	c.drainPendingSignalsReady(now)
}

func (c *Coordinator) drainPendingSignalsReady(now int64) {
	if !c.hasInstance || len(c.pendingSignals) == 0 {
		return
	}
	kept := c.pendingSignals[:0]
	var toProcess []*pendingInboundSignal
	for _, s := range c.pendingSignals {
		if now >= s.deadline {
			c.engine.SignalDone(s.source, len(s.raw))
			continue
		}
		if _, ready := c.dhCache[dhKey{peerID: s.source, xPub: s.xPub}]; ready {
			toProcess = append(toProcess, s)
			continue
		}
		kept = append(kept, s)
	}
	c.pendingSignals = kept
	for _, s := range toProcess {
		member, hasMember := c.members[s.source]
		shared := c.dhCache[dhKey{peerID: s.source, xPub: s.xPub}]
		if hasMember && member.isMachine() && member.XPub == s.xPub && len(shared) == 32 && now < s.deadline {
			c.processSignalFrame(now, s.source, member, shared, s.raw)
		}
		c.engine.SignalDone(s.source, len(s.raw))
	}
}

func (c *Coordinator) processSignalFrame(now int64, source string, member CoordMember, shared []byte, raw []byte) {
	if c.codec == nil || !c.hasInstance {
		return
	}
	if c.engine.rounds == nil {
		return
	}
	barePeer := peerwire.Public{
		ID:   []byte(source),
		Role: 2,
		Sign: append([]byte(nil), member.EdPub[:]...),
		Box:  append([]byte(nil), member.XPub[:]...),
	}
	if o, err := c.codec.Open(raw, barePeer, c.selfPub, shared, uint64(now)); err == nil && o.Context.Class == 1 && o.Type == 1 {
		connKey := string(o.Context.Connection)
		if rid, exists := c.roundsByConn[connKey]; exists {
			if r := c.rounds[rid]; r != nil && !r.ended {
				_ = c.stepSession(now, r, linkcore.FrameReceived{Raw: raw})
			}
			return
		}
		// Ask Engine to accept a new incoming offered round.
		offeredEffects := c.engine.Handle(now, RoundOffered{
			Machine:    source,
			Boot:       string(o.Context.SenderBoot),
			DeadlineAt: int64(o.Context.Deadline),
		})
		acceptedID := RoundID(0)
		acceptedDeadline := int64(o.Context.Deadline)
		c.applyEngineEffects(now, offeredEffects, func(eff Effect) {
			if acc, ok := eff.(AcceptRound); ok {
				acceptedID = acc.Round
				acceptedDeadline = acc.DeadlineAt
			}
		})
		if acceptedID == 0 || !c.engine.SignalAuthorized(now, acceptedID) {
			if acceptedID != 0 {
				c.handleEngine(now, RoundEnded{Round: acceptedID})
			}
			return
		}
		peer := peerwire.Public{
			ID:       []byte(source),
			Role:     2,
			Instance: append([]byte(nil), o.Context.SenderInstance...),
			Boot:     append([]byte(nil), o.Context.SenderBoot...),
			Sign:     append([]byte(nil), member.EdPub[:]...),
			Box:      append([]byte(nil), member.XPub[:]...),
		}
		r := c.createRound(now, acceptedID, source, peer, shared, o.Context.Connection, uint64(acceptedDeadline), false)
		if r != nil {
			_ = c.stepSession(now, r, linkcore.FrameReceived{Raw: raw})
		}
		return
	}

	// Route bound signaling/control frame to matching active/retained round.
	var firstMatch *coordRound
	var matchErr bool
	for _, id := range c.sortedRoundIDs() {
		r := c.rounds[id]
		if r == nil || r.ended || r.machine != source || r.head != c.snap.Head {
			continue
		}
		if o, err := c.codec.Open(raw, r.session.Peer(), c.selfPub, r.shared, uint64(now)); err == nil && bytes.Equal(o.Context.Connection, r.conn) {
			firstMatch = r
			break
		} else if err != nil && r.session.Booted() {
			matchErr = true
		}
	}
	if firstMatch != nil {
		if !c.engine.SignalAuthorized(now, firstMatch.id) {
			return
		}
		_ = c.stepSession(now, firstMatch, linkcore.FrameReceived{Raw: raw})
		return
	}
	if matchErr {
		// Frame failed authentication against existing sessions; recorded implicitly at Signal layer when connection matches.
		_ = matchErr
	}
}

// OnSignalDelivery forwards PeerFrameResult (2 offline, 3 limited) to the round owning frameID.
func (c *Coordinator) OnSignalDelivery(now int64, frameID []byte, status uint32, retryAfterMs uint64) []CoordEffect {
	key := string(frameID)
	for _, id := range c.sortedRoundIDs() {
		r := c.rounds[id]
		if r == nil || r.ended {
			continue
		}
		if _, owned := r.sentFrames[key]; !owned {
			continue
		}
		if status == 2 {
			c.handleEngine(now, DiagSignal{Round: r.id, Note: NoteOffline})
		} else if status == 3 {
			c.handleEngine(now, DiagSignal{Round: r.id, Note: NoteLimited})
		}
		_ = c.stepSession(now, r, linkcore.DeliveryResult{ID: frameID, Status: status, Retry: retryAfterMs})
	}
	return c.take()
}

func (c *Coordinator) maybeNeedEntropy(minBytes int) {
	if minBytes <= 0 {
		minBytes = CoordEntropyRefillBytes
	}
	if !c.entropyAsked {
		c.entropyAsked = true
		c.emit(CoordNeedEntropy{MinRandomBytes: minBytes})
	}
}

func (c *Coordinator) maybeLowWater() {
	if !c.cfg.Supported {
		return
	}
	if !c.hasInstance || c.randPool.Avail() < CoordEntropyLowWater {
		c.maybeNeedEntropy(CoordEntropyRefillBytes)
	}
}

func (c *Coordinator) maybeNeedPendingEntropy() {
	need := 0
	if !c.hasInstance && c.randPool.Avail() < 48 {
		need = CoordEntropyRefillBytes
	}
	if c.pendingEngineUnits > 0 && c.randPool.Avail() < c.pendingEngineUnits*8 {
		need = max(need, max(CoordEntropyRefillBytes, c.pendingEngineUnits*8))
	}
	if len(c.pendingStarts) > 0 && (!c.hasInstance || c.randPool.Avail() < 16+peerwire.SealEntropy) {
		need = max(need, CoordEntropyRefillBytes)
	}
	for _, r := range c.rounds {
		if r != nil && !r.ended && (r.session.NeedsEntropy() || (r.wantClientCaps && !r.clientCapsSent)) {
			need = max(need, CoordEntropyRefillBytes)
			break
		}
	}
	for _, ct := range c.termStreams {
		if ct != nil && (ct.pendingQueryRetry || ct.pendingDirectAttach || ct.needRelayRecoveryRetry) {
			need = max(need, CoordEntropyRefillBytes)
			break
		}
	}
	if c.cfg.Supported && c.randPool.Avail() < CoordEntropyLowWater {
		need = max(need, CoordEntropyRefillBytes)
	}
	if need > 0 {
		c.maybeNeedEntropy(need)
	}
}
