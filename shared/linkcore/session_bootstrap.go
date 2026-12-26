package linkcore

import (
	"bytes"
	"errors"
	"io"

	"github.com/Lewin671/remote-agent/shared/peerwire"
)

func (s *Session) canSeal(n int) bool {
	return len(s.signing)+len(s.waitingEntropy)+n <= maxSigning
}

// seal prepares a frame and asks for its signature; job says where the
// signed frame goes. If cfg.Entropy temporarily returns ErrNeedEntropy, the
// seal is queued FIFO and resumed on EntropyReady.
func (s *Session) seal(to peerwire.Public, c peerwire.Context, typ uint64, body []byte, job *sealJob) bool {
	if !s.canSeal(1) {
		return false
	}
	item := &pendingSeal{
		to:   to,
		ctx:  c,
		typ:  typ,
		body: append([]byte(nil), body...),
		job:  job,
	}
	if len(s.waitingEntropy) > 0 {
		s.waitingEntropy = append(s.waitingEntropy, item)
		s.emit(NeedEntropy{Bytes: len(s.waitingEntropy) * peerwire.SealEntropy})
		return true
	}
	ok, needEntropy := s.prepareSeal(item)
	if needEntropy {
		s.waitingEntropy = append(s.waitingEntropy, item)
		s.emit(NeedEntropy{Bytes: len(s.waitingEntropy) * peerwire.SealEntropy})
		return true
	}
	return ok
}

func (s *Session) prepareSeal(item *pendingSeal) (ok bool, needEntropy bool) {
	entropy := make([]byte, peerwire.SealEntropy)
	if _, err := io.ReadFull(s.cfg.Entropy, entropy); err != nil {
		if errors.Is(err, ErrNeedEntropy) {
			return false, true
		}
		return false, false
	}
	u, err := s.cfg.Codec.Prepare(s.cfg.Self, item.to, s.cfg.Shared, item.ctx, item.typ, item.body, entropy)
	if err != nil {
		return false, false
	}
	s.nextOp++
	item.job.unsigned = u
	item.job.meta = &sentMeta{
		frameID:          append([]byte(nil), entropy[:16]...),
		class:            item.ctx.Class,
		typ:              item.typ,
		use:              item.ctx.Use,
		gen:              item.ctx.Generation,
		seq:              item.ctx.Seq,
		issued:           item.ctx.Issued,
		deadline:         item.ctx.Deadline,
		recipientUnknown: item.ctx.RecipientUnknown,
		receiverInstance: append([]byte(nil), item.ctx.ReceiverInstance...),
		receiverBoot:     append([]byte(nil), item.ctx.ReceiverBoot...),
		payload:          item.body,
	}
	s.signing[s.nextOp] = item.job
	s.emit(SignFrame{s.nextOp, u.Message})
	return true, false
}

func (s *Session) drainEntropy() {
	if s.ended {
		s.waitingEntropy = nil
		return
	}
	for len(s.waitingEntropy) > 0 {
		item := s.waitingEntropy[0]
		if s.retired && item.job.kind != jobReceipt {
			s.waitingEntropy[0] = nil
			s.waitingEntropy = s.waitingEntropy[1:]
			continue
		}
		if item.job.kind == jobSignal && s.pcs[item.job.pc].sender != item.job.sender {
			s.waitingEntropy[0] = nil
			s.waitingEntropy = s.waitingEntropy[1:]
			continue
		}
		ok, needEntropy := s.prepareSeal(item)
		if needEntropy {
			s.emit(NeedEntropy{Bytes: len(s.waitingEntropy) * peerwire.SealEntropy})
			return
		}
		s.waitingEntropy[0] = nil
		s.waitingEntropy = s.waitingEntropy[1:]
		if !ok && item.job.kind == jobChallenge {
			s.challengePending = false
		}
	}
	s.waitingEntropy = nil
}

func (s *Session) openSent(raw []byte, now uint64) (peerwire.Opened, error) {
	return s.cfg.Codec.OpenSent(raw, s.cfg.Self, s.pcs[0].signal.Peer, s.cfg.Shared, now)
}

func (s *Session) sentMetaValid(meta *sentMeta, now uint64) bool {
	if meta == nil || now >= meta.deadline || meta.issued > now+300000 {
		return false
	}
	if meta.recipientUnknown == 1 {
		return true
	}
	peer := s.pcs[0].signal.Peer
	return len(peer.Instance) == 16 && len(peer.Boot) == 32 &&
		bytes.Equal(meta.receiverInstance, peer.Instance) &&
		bytes.Equal(meta.receiverBoot, peer.Boot)
}

func (s *Session) recordSentMeta(raw []byte, meta *sentMeta) {
	if meta == nil {
		return
	}
	s.sentMeta[string(peerwire.Hash(raw))] = meta
}

// signed completes a prepared frame and puts it where it was meant to go.
func (s *Session) signed(e FrameSigned, now uint64) {
	job := s.signing[e.Op]
	if job == nil {
		return
	}
	delete(s.signing, e.Op)
	raw, err := job.unsigned.Finish(e.Signature)
	if err == nil && !job.unsigned.Verify(s.cfg.Self.Sign, e.Signature) {
		err = peerwire.ErrPacket
	}
	switch job.kind {
	case jobProbe:
		if err == nil {
			var sent peerwire.Opened
			if sent, err = s.cfg.Codec.OpenSent(raw, s.cfg.Self, s.cfg.Peer, s.cfg.Shared, now); err == nil {
				for i := range s.pcs {
					if err = s.pcs[i].signal.RememberProbe(sent); err != nil {
						break
					}
				}
			}
		}
		if err != nil || !s.boot.Enqueue(raw, now, s.cfg.Deadline, 1) {
			s.end("probe_failed")
			return
		}
		s.recordSentMeta(raw, job.meta)
		s.send(s.boot, now)
	case jobChallenge:
		s.challengePending = false
		if err != nil {
			return
		}
		sent, err := s.openSent(raw, now)
		if err != nil {
			return
		}
		for i := range s.pcs {
			if err = s.pcs[i].signal.RememberChallenge(sent); err != nil {
				return
			}
		}
		s.challenge = raw
		s.challengeMeta = job.meta
		s.recordSentMeta(raw, job.meta)
		s.boot.Enqueue(raw, now, job.expiry, 1)
		s.send(s.boot, now)
	case jobSignal:
		p := &s.pcs[job.pc]
		if p.sender != job.sender {
			return // prepared for a generation since reset
		}
		ok := err == nil && p.sender.Enqueue(raw, now, job.expiry, 1)
		switch job.typ {
		case 7:
			p.confirming = false
			p.confirmed = ok
		case 8:
			p.restartPending = false
			p.restartSent = ok
		}
		if !ok {
			return
		}
		s.recordSentMeta(raw, job.meta)
		if job.typ == 7 {
			s.maybeReady(job.pc, now)
		}
		s.send(p.sender, now)
	case jobReceipt:
		if job.entry != nil {
			if s.receipts[job.key] == job.entry {
				if err != nil {
					delete(s.receipts, job.key)
				} else {
					job.entry.bytes = raw
					job.entry.meta = job.meta
				}
			}
		} else if err == nil {
			s.receipts[job.key] = &cached{bytes: raw, meta: job.meta, until: job.until}
		}
		if err == nil && s.cfg.Allow() && now < job.deadline {
			s.transmitWithMeta(raw, job.meta, now)
		}
	case jobOneShot:
		if err == nil && s.active() && s.cfg.Allow() && now < job.deadline {
			s.transmitWithMeta(raw, job.meta, now)
		}
	case jobControl:
		if err != nil || !s.active() {
			return
		}
		if s.controlWindow != nil {
			for k, p := range s.controlWindow.Pending {
				if now >= p.Expiry {
					delete(s.controlWindow.Pending, k)
					delete(s.sentMeta, k)
				}
			}
		}
		if s.controlWindow == nil || s.controlWindow.TimedOut || len(s.controlWindow.Pending) == 0 || now >= s.controlWindow.Deadline {
			s.controlWindow = peerwire.NewSender(max(now+10000, job.expiry))
		} else {
			s.controlWindow.Deadline = max(s.controlWindow.Deadline, job.expiry)
			s.controlWindow.LeaseUntil = max(s.controlWindow.LeaseUntil, job.expiry)
		}
		s.recordSentMeta(raw, job.meta)
		s.controlWindow.Enqueue(raw, now, job.expiry, 1)
		for _, raw := range s.controlWindow.Tick(now) {
			s.transmit(raw, now)
		}
	}
}

func (s *Session) sendSignal(i int, typ uint64, body []byte, now uint64) bool {
	p := &s.pcs[i]
	p.seq++
	c := peerwire.NewContext(s.cfg.Self, p.signal.Peer, s.cfg.Connection, uint64(i+1), p.signal.Generation, p.seq, now, 1, false)
	c.Deadline = s.cfg.Deadline
	return s.seal(p.signal.Peer, c, typ, body, &sealJob{kind: jobSignal, pc: i, sender: p.sender, typ: typ, expiry: c.Deadline})
}

// controlUntil prepares a control-class frame expiring by deadline.
func (s *Session) controlUntil(typ uint64, body []byte, now, deadline uint64, job *sealJob) bool {
	s.controlSeq++
	peer := s.pcs[0].signal.Peer
	c := peerwire.NewContext(s.cfg.Self, peer, s.cfg.Connection, 0, 1, s.controlSeq, now, 2, false)
	c.Deadline = min(c.Deadline, deadline)
	job.deadline = c.Deadline
	return s.seal(peer, c, typ, body, job)
}

// reply prepares a receipt for the frame with hash, replacing any cached one.
func (s *Session) reply(typ uint64, body []byte, hash []byte, frameDeadline, now uint64) {
	s.controlUntil(typ, body, now, frameDeadline, &sealJob{kind: jobReceipt, key: string(hash), until: frameDeadline})
}

func (s *Session) acknowledge(o peerwire.Opened, now uint64) {
	if o.Context.Class == 1 && o.Type == 1 {
		return
	} // Challenge proves Probe receipt.
	if o.Context.Class == 2 && (o.Type == 4 || o.Type == 10 || o.Type == 11 || o.Type == 12 || o.Type == 13) {
		return
	}
	key := string(o.Hash)
	entry, ok := s.receipts[key]
	if !ok {
		if len(s.receipts) >= 2048 {
			s.pruneControl(now)
		}
		if len(s.receipts) >= 2048 {
			return
		}
		entry = &cached{until: o.Context.Deadline}
		body := peerwire.AckPayload(o)
		if s.controlUntil(4, body, now, o.Context.Deadline, &sealJob{kind: jobReceipt, key: key, entry: entry}) {
			s.receipts[key] = entry
		}
		return // sent once signed
	}
	if entry.bytes != nil && s.cfg.Allow() && now < o.Context.Deadline {
		s.transmitWithMeta(entry.bytes, entry.meta, now)
	}
}

// resend transmits the cached receipt for hash, if it is signed and current.
func (s *Session) resend(hash []byte, deadline, now uint64) {
	if r, ok := s.receipts[string(hash)]; ok && r.bytes != nil && now < deadline && s.cfg.Allow() {
		s.transmitWithMeta(r.bytes, r.meta, now)
	}
}

func (s *Session) transmit(raw []byte, now uint64) {
	if !s.cfg.Allow() {
		return
	}
	if meta := s.sentMeta[string(peerwire.Hash(raw))]; meta != nil {
		s.transmitWithMeta(raw, meta, now)
		return
	}
	original, err := s.openSent(raw, now)
	if err != nil {
		return
	}
	c := original.Context
	s.emit(TransmitFrame{Raw: raw, Deadline: c.Deadline, Critical: c.Class == 2 || original.Type != 5 && original.Type != 6, Class: c.Class, Type: original.Type, Use: c.Use, Generation: c.Generation})
}

func (s *Session) transmitWithMeta(raw []byte, meta *sentMeta, now uint64) {
	if !s.cfg.Allow() || !s.sentMetaValid(meta, now) {
		return
	}
	s.emit(TransmitFrame{Raw: raw, Deadline: meta.deadline, Critical: meta.class == 2 || meta.typ != 5 && meta.typ != 6, Class: meta.class, Type: meta.typ, Use: meta.use, Generation: meta.gen})
}

func (s *Session) senders() []*peerwire.Sender {
	out := []*peerwire.Sender{s.boot, s.pcs[0].sender, s.pcs[1].sender}
	if s.controlWindow != nil {
		out = append(out, s.controlWindow)
	}
	return out
}

func (s *Session) delivered(r DeliveryResult, now uint64) {
	for _, sender := range s.senders() {
		for k, pending := range sender.Pending {
			meta := s.sentMeta[k]
			if meta != nil {
				if !bytes.Equal(meta.frameID, r.ID) {
					continue
				}
			} else {
				fields, err := peerwire.Parse(pending.Raw, 5)
				if err != nil || !bytes.Equal(fields[4].B, r.ID) {
					continue
				}
			}
			if r.Status == 3 {
				sender.Limited(pending.Hash, now, r.Retry)
			}
			if r.Status == 2 {
				sender.Offline()
			}
		}
	}
}

func (s *Session) receive(raw []byte, now uint64) {
	if !s.cfg.Allow() {
		return
	}
	peer := s.pcs[0].signal.Peer
	o, err := s.cfg.Codec.Open(raw, peer, s.cfg.Self, s.cfg.Shared, now)
	if err != nil {
		s.emit(SignalRejected{Reason: err.Error()})
		return
	}
	if !bytes.Equal(o.Context.Connection, s.cfg.Connection) {
		return
	}
	s.emit(FrameObserved{o.Type, o.Context.Use})
	if len(s.pcs[0].signal.Seen)+len(s.pcs[1].signal.Seen)+len(s.controlSeen) >= 2047 {
		s.pruneControl(now)
		s.pcs[0].signal.Prune(now)
		s.pcs[1].signal.Prune(now)
	}
	if len(s.pcs[0].signal.Seen)+len(s.pcs[1].signal.Seen)+len(s.controlSeen) >= 2047 {
		key := peerwire.Key(o.Context)
		known := bytes.Equal(s.controlSeen[key].bytes, o.Hash)
		for i := range s.pcs {
			known = known || bytes.Equal(s.pcs[i].signal.Seen[key], o.Hash)
		}
		if !known {
			return
		}
	}
	c := o.Context
	if s.retired {
		key := peerwire.Key(c)
		if bytes.Equal(s.controlSeen[key].bytes, o.Hash) {
			s.resend(o.Hash, c.Deadline, now)
			return
		}
		for i := range s.pcs {
			if s.pcs[i].signal.ReplyAllowed(raw, now) {
				if c.Class == 1 && o.Type == 1 {
					if s.challenge != nil {
						s.transmitWithMeta(s.challenge, s.challengeMeta, now)
					}
				} else {
					s.acknowledge(o, now)
				}
				break
			}
		}
		return
	}
	if c.Class == 2 && o.Type == 4 {
		s.receiveACK(raw, o, now)
		return
	}
	if c.Class == 1 && (o.Type == 1 || o.Type == 2) {
		s.receiveBootstrap(raw, o, now)
		return
	}
	if c.Class == 2 {
		s.receiveControl(o, now)
		return
	}
	if c.Class == 1 && c.Use == 0 {
		s.receivePeerScope(o, now)
		return
	}
	if c.Use < 1 || c.Use > 2 {
		return
	}
	i := int(c.Use) - 1
	p := &s.pcs[i]
	actions, err := p.signal.Receive(raw, now)
	if err != nil {
		s.emit(SignalRejected{Use: c.Use, Type: o.Type, Reason: err.Error()})
		if len(actions) == 0 {
			return
		}
	}
	s.retainUntil = max(s.retainUntil, c.Deadline+300000)
	if p.signal.ReplyAllowed(raw, now) {
		s.acknowledge(o, now)
	}
	for _, a := range actions {
		if a.Class == 2 && a.Type == 10 {
			if original, err := s.cfg.Codec.Open(a.Original, p.signal.Peer, s.cfg.Self, s.cfg.Shared, now); err == nil {
				s.reply(10, a.Payload, original.Hash, original.Context.Deadline, now)
			}
		} else if a.Class == 1 {
			if !bytes.Equal(a.Original, raw) && p.signal.ReplyAllowed(a.Original, now) {
				if original, err := s.cfg.Codec.Open(a.Original, p.signal.Peer, s.cfg.Self, s.cfg.Shared, now); err == nil {
					s.acknowledge(original, now)
				}
			}
			if len(p.actions) >= 32 {
				s.retire()
				return
			}
			p.actions = append(p.actions, a)
		}
	}
	s.drainActions(i, now)
}

// receiveBootstrap handles Probe (answered by one Challenge, prepared once)
// and Challenge (which proves this side's Probe and opens offers).
func (s *Session) receiveBootstrap(raw []byte, o peerwire.Opened, now uint64) {
	for i := range s.pcs {
		if _, err := s.pcs[i].signal.Receive(raw, now); err != nil {
			s.emit(SignalRejected{Use: 0, Type: o.Type, Reason: err.Error()})
			return
		}
	}
	s.retainUntil = max(s.retainUntil, o.Context.Deadline+300000)
	if o.Type == 2 {
		if probe := s.pcs[0].signal.Probe; probe != nil {
			s.boot.Ack(probe.Hash)
			delete(s.sentMeta, string(probe.Hash))
		}
		s.acknowledge(o, now)
		for i := range s.pcs {
			s.maybeOffer(i, now)
		}
		return
	}
	if s.challenge == nil && !s.challengePending {
		peer := s.pcs[0].signal.Peer
		c := peerwire.NewContext(s.cfg.Self, peer, s.cfg.Connection, 0, 0, 1, now, 1, true)
		c.Deadline = s.cfg.Deadline
		body := peerwire.PB(peerwire.B(1, s.cfg.Connection), peerwire.B(2, s.cfg.Self.Instance), peerwire.B(3, s.cfg.Self.Boot), peerwire.B(4, peer.Boot), peerwire.B(6, o.Hash))
		s.challengePending = s.seal(peer, c, 2, body, &sealJob{kind: jobChallenge, expiry: c.Deadline})
	} else if s.challenge != nil && s.pcs[0].signal.ReplyAllowed(raw, now) {
		s.transmitWithMeta(s.challenge, s.challengeMeta, now)
	}
}
