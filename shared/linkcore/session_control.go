package linkcore

import (
	"bytes"

	"github.com/Lewin671/remote-agent/shared/peerwire"
)

func (s *Session) ackAll(hash []byte) {
	s.boot.Ack(hash)
	if s.controlWindow != nil {
		s.controlWindow.Ack(hash)
	}
	for i := range s.pcs {
		s.pcs[i].sender.Ack(hash)
	}
	delete(s.sentMeta, string(hash))
}

func (s *Session) receiveACK(raw []byte, o peerwire.Opened, now uint64) {
	if _, err := peerwire.KnownPayload(2, 4, o.Payload); err != nil {
		return
	}
	f, err := peerwire.ParseMessage(o.Payload, "Ack")
	if err != nil {
		return
	}
	if len(f[1].B) > 0 && len(f[6].B) == 0 {
		s.receiveControl(o, now)
		return
	}
	hash := f[6].B
	hashKey := string(hash)
	matched, bootstrap := false, false
	for _, sender := range s.senders() {
		if pending := sender.Pending[hashKey]; pending != nil {
			meta := s.sentMeta[hashKey]
			if meta != nil {
				if !s.sentMetaValid(meta, now) || meta.seq != f[5].U || meta.class != f[4].U || meta.gen != f[7].U || meta.use != f[8].U {
					continue
				}
				matched = true
				if meta.typ == 2 && meta.class == 1 && meta.gen == 0 {
					bootstrap = true
				}
				continue
			}
			original, err := s.openSent(pending.Raw, now)
			if err != nil || original.Context.Seq != f[5].U || original.Context.Class != f[4].U || original.Context.Generation != f[7].U || original.Context.Use != f[8].U {
				continue
			}
			matched = true
			if original.Type == 2 && original.Context.Class == 1 && original.Context.Generation == 0 {
				bootstrap = true
			}
		}
	}
	if !matched {
		return
	}
	s.retainUntil = max(s.retainUntil, o.Context.Deadline+300000)
	if bootstrap {
		for i := range s.pcs {
			if _, err = s.pcs[i].signal.Receive(raw, now); err != nil {
				return
			}
		}
	}
	s.ackAll(hash)
	for i := range s.pcs {
		s.maybeOffer(i, now)
	}
}

// receiveControl records a control frame once and asks the owner to handle it.
func (s *Session) receiveControl(o peerwire.Opened, now uint64) {
	c := o.Context
	if _, err := peerwire.KnownPayload(c.Class, o.Type, o.Payload); err != nil {
		return
	}
	key := peerwire.Key(c)
	if old, ok := s.controlSeen[key]; ok {
		if bytes.Equal(old.bytes, o.Hash) {
			s.resend(o.Hash, c.Deadline, now)
		}
		return
	}
	if o.Type != 10 && len(s.controls) >= maxControls {
		return // the peer retransmits
	}
	s.controlSeen[key] = cached{bytes: append([]byte(nil), o.Hash...), until: c.Deadline}
	s.retainUntil = max(s.retainUntil, c.Deadline+300000)
	if o.Type == 10 {
		s.receiveUnsupported(o, now)
		return
	}
	if o.Type == 13 {
		return
	}
	if o.Type == ControlInputStatusReply || o.Type == ControlBarrierReply {
		s.ackMatchingControlReply(o.Type, o.Payload, now)
	}
	s.nextOp++
	s.controls[s.nextOp] = o
	s.emit(HandleControl{s.nextOp, o, now})
}

func (s *Session) ackMatchingControlReply(replyType uint64, payload []byte, now uint64) {
	if s.controlWindow == nil || len(s.controlWindow.Pending) == 0 {
		return
	}
	var reqType uint64
	var msgName, reqName string
	switch replyType {
	case ControlInputStatusReply:
		reqType, msgName, reqName = ControlInputStatus, "InputStatusReply", "InputStatus"
	case ControlBarrierReply:
		reqType, msgName, reqName = ControlBarrier, "BarrierReply", "Barrier"
	default:
		return
	}
	rf, err := peerwire.ParseMessage(payload, msgName)
	if err != nil {
		return
	}
	stream, id := rf[1].B, rf[2].B
	var matched [][]byte
	for k, pending := range s.controlWindow.Pending {
		var origPayload []byte
		if meta := s.sentMeta[k]; meta != nil {
			if !s.sentMetaValid(meta, now) || meta.class != 2 || meta.typ != reqType {
				continue
			}
			origPayload = meta.payload
		} else {
			orig, err := s.openSent(pending.Raw, now)
			if err != nil || orig.Context.Class != 2 || orig.Type != reqType {
				continue
			}
			origPayload = orig.Payload
		}
		of, err := peerwire.ParseMessage(origPayload, reqName)
		if err != nil {
			continue
		}
		if bytes.Equal(of[1].B, stream) && bytes.Equal(of[2].B, id) {
			matched = append(matched, pending.Hash)
		}
	}
	for _, h := range matched {
		s.ackAll(h)
	}
}

func (s *Session) receiveUnsupported(o peerwire.Opened, now uint64) {
	f, err := peerwire.ParseMessage(o.Payload, "Unsupported")
	if err != nil {
		return
	}
	hash := f[4].B
	hashKey := string(hash)
	var matchedUse uint64
	var matchedStream string
	matched := false
	for _, sender := range s.senders() {
		if pending := sender.Pending[hashKey]; pending != nil {
			var origClass, origType, origUse uint64
			var origPayload []byte
			if meta := s.sentMeta[hashKey]; meta != nil {
				if !s.sentMetaValid(meta, now) || meta.class != f[1].U || meta.typ != f[2].U || meta.seq != f[3].U {
					continue
				}
				origClass, origType, origUse, origPayload = meta.class, meta.typ, meta.use, meta.payload
			} else {
				original, err := s.openSent(pending.Raw, now)
				if err != nil || original.Context.Class != f[1].U || original.Type != f[2].U || original.Context.Seq != f[3].U {
					continue
				}
				origClass, origType, origUse, origPayload = original.Context.Class, original.Type, original.Context.Use, original.Payload
			}
			matched = true
			matchedUse = origUse
			if origClass == 2 {
				switch origType {
				case ControlAttachPath:
					if ap, err := DecodeAttachPath(origPayload); err == nil {
						matchedStream = ap.Stream
					}
				case ControlInputStatus:
					if is, err := DecodeInputStatus(origPayload); err == nil {
						matchedStream = is.Stream
					}
				case ControlBarrier:
					if b, err := DecodeBarrier(origPayload); err == nil {
						matchedStream = b.Stream
					}
				}
			}
			break
		}
	}
	if !matched {
		return
	}
	s.ackAll(hash)
	if matchedUse == 1 || matchedUse == 2 {
		p := &s.pcs[int(matchedUse)-1]
		p.signal.Closed = true
		if p.pc != 0 {
			s.emit(ClosePC{p.pc, "peer_unsupported"})
			p.pc = 0
		}
	}
	s.emit(PeerUnsupported{Class: f[1].U, Type: f[2].U, Use: matchedUse, Stream: matchedStream})
}

func (s *Session) controlHandled(e ControlHandled, now uint64) {
	o, ok := s.controls[e.Op]
	if !ok {
		return
	}
	delete(s.controls, e.Op)
	c := o.Context
	typ, body := e.Type, e.Body
	if typ == 0 {
		if o.Type == ControlAck || o.Type == ControlInputStatusReply || o.Type == ControlBarrierReply {
			return
		}
		typ = 10
		body = peerwire.UnsupportedPayload(o)
	}
	if !s.cfg.Allow() || now >= c.Deadline {
		return
	}
	s.reply(typ, body, o.Hash, c.Deadline, now)
}

// Peer-scope Restart/Close use an independent ordered window. All target
// generations are checked before any SDK object is retired.
func (s *Session) receivePeerScope(o peerwire.Opened, now uint64) {
	if now >= s.cfg.Deadline || o.Context.Use != 0 || o.Context.Class != 1 {
		return
	}
	if _, err := peerwire.KnownPayload(1, o.Type, o.Payload); err != nil {
		return
	}
	key := peerwire.Key(o.Context)
	if old, ok := s.controlSeen[key]; ok {
		if bytes.Equal(old.bytes, o.Hash) {
			s.resend(o.Hash, o.Context.Deadline, now)
		}
		return
	}
	if !s.validPeerScope(o) {
		return
	}
	admit := s.peerScope.Admit(o, now, s.cfg.Deadline)
	if admit == ScopeDrop {
		return
	}
	s.controlSeen[key] = cached{bytes: append([]byte(nil), o.Hash...), until: o.Context.Deadline}
	if admit == ScopeBuffered {
		return
	}
	generation := o.Context.Generation
	for {
		fresh, err := s.cfg.Codec.Open(o.Raw, s.pcs[0].signal.Peer, s.cfg.Self, s.cfg.Shared, now)
		if err != nil || !s.validPeerScope(fresh) {
			s.retire()
			return
		}
		s.acknowledge(fresh, now)
		if fresh.Type == 9 {
			s.retire()
			return
		}
		targets, _ := peerwire.ReadRestart(fresh.Payload)
		for use := range targets {
			s.restartPC(int(use-1), now)
		}
		next, ok := s.peerScope.Advance(generation)
		if !ok {
			break
		}
		o = next
	}
	s.peerScope.Settle(generation, s.cfg.Deadline)
}

func (s *Session) validPeerScope(o peerwire.Opened) bool {
	return ValidPeerScope(o, s.pcs[0].signal.Offerer(), [2]uint64{s.pcs[0].signal.Generation, s.pcs[1].signal.Generation})
}
