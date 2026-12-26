package peerwire

import (
	"bytes"
	"errors"
)

// Signal is a transport-independent receiver. SDK methods are invoked by its
// adapter only for returned actions; authentication and sequence decisions
// happen here first. All callbacks must retain the returned generation token.
type Action struct {
	Class, Type uint64
	Payload     []byte
	Generation  uint64
	Original    []byte // Frozen authenticated frame, revalidated at SDK dispatch.
}
type Signal struct {
	Current func() bool // Optional process owner gate, rechecked at every admission/dispatch/reply.

	Codec *Codec

	LeaseUntil, AuthorizationRevision                                                  uint64
	MembersAuthorized                                                                  bool
	Self, Peer                                                                         Public
	Shared                                                                             []byte // X25519 secret between Self and Peer members.
	Connection                                                                         []byte
	Use, Generation, Next                                                              uint64
	BootReady, LocalSDP, RemoteSDP, DTLS, Confirmed, Closed, Retired, Ended            bool
	Challenge, Probe, ReceivedProbe                                                    *Opened
	Clock, RoundDeadline                                                               uint64
	Allowed, Dispatched                                                                map[string][]byte
	Dispatches                                                                         int
	LocalHash, RemoteHash, RemoteUfrag, RemoteMid, LocalFingerprint, RemoteFingerprint []byte
	Candidates, Batches                                                                int
	Seen                                                                               map[string][]byte
	Pending                                                                            map[uint64]Opened
	PendingAt                                                                          map[uint64]uint64
	GapDeadline                                                                        uint64
	CacheUntil                                                                         map[string]uint64
	nextCacheExpiry                                                                    uint64
	SDKCalls, Duplicates, Conflicts, Rejected, Unsupported, StaleChallenges            int
}

var ErrSignal = errors.New("invalid signal transition")

func NewSignal(codec *Codec, self, peer Public, shared, connection []byte, use uint64, now uint64) *Signal {
	return &Signal{Codec: codec, Shared: shared, LeaseUntil: now + 10000, AuthorizationRevision: 1, MembersAuthorized: true, Self: self, Peer: peer.Member(), Clock: now, RoundDeadline: now + 10000, Allowed: map[string][]byte{}, Dispatched: map[string][]byte{}, Connection: connection, Use: use, Generation: 1, Next: 1, Seen: map[string][]byte{}, Pending: map[uint64]Opened{}, PendingAt: map[uint64]uint64{}, CacheUntil: map[string]uint64{}}
}
func (s *Signal) Offerer() bool { return bytes.Compare(s.Self.ID, s.Peer.ID) < 0 }
func (s *Signal) Ready() bool   { return !s.Closed && s.LocalSDP && s.RemoteSDP && s.DTLS && s.Confirmed }
func (s *Signal) SetLocal(raw []byte, offer bool, generation uint64) error {
	if !s.authorized() || s.Clock >= s.RoundDeadline || generation != s.Generation || s.Closed || !s.BootReady || offer != s.Offerer() || (offer && s.LocalSDP) || (!offer && !s.RemoteSDP) {
		return ErrSignal
	}
	info, e := InspectSDP(raw)
	if e != nil {
		return e
	}
	s.LocalSDP = true
	s.LocalHash = Hash(raw)
	s.LocalFingerprint = info.Fingerprint
	return nil
}
func (s *Signal) NextGeneration(gen uint64) error {
	if s.Clock >= s.RoundDeadline || s.Closed && !s.Retired || gen != s.Generation+1 || gen == 0 {
		return ErrSignal
	}
	s.Generation = gen
	s.Next = 1
	s.Closed = false
	s.Retired = false
	s.LocalSDP = false
	s.RemoteSDP = false
	s.DTLS = false
	s.Confirmed = false
	s.Pending = map[uint64]Opened{}
	s.Allowed = map[string][]byte{}
	s.Dispatched = map[string][]byte{}
	s.PendingAt = map[uint64]uint64{}
	s.GapDeadline = 0
	s.Candidates = 0
	s.Batches = 0
	s.Ended = false
	return nil
}
func (s *Signal) recordCache(key string, hash []byte, until uint64) {
	s.Seen[key] = hash
	s.CacheUntil[key] = until
	if s.nextCacheExpiry == 0 || until < s.nextCacheExpiry {
		s.nextCacheExpiry = until
	}
}

func (s *Signal) Receive(packet []byte, now uint64) ([]Action, error) {
	s.Tick(now)
	opened, e := s.Codec.Open(packet, s.Peer, s.Self, s.Shared, s.Clock)
	if e != nil {
		s.Rejected++
		return nil, e
	}
	return s.acceptOpened(opened, now, true)
}
func (s *Signal) Accept(o Opened, now uint64) ([]Action, error) {
	s.Tick(now)
	return s.acceptOpened(o, now, false)
}
func (s *Signal) acceptOpened(o Opened, now uint64, alreadyOpened bool) ([]Action, error) {
	var e error
	if !alreadyOpened {
		o, e = s.Codec.Open(o.Raw, s.Peer, s.Self, s.Shared, s.Clock)
		if e != nil {
			return nil, e
		}
	}
	c := o.Context
	if !s.authorized() {
		return nil, ErrSignal
	}
	if !bytes.Equal(c.Connection, s.Connection) || !bytes.Equal(c.From, s.Peer.ID) {
		s.Rejected++
		return nil, ErrSignal
	}
	o.Payload, e = KnownPayload(c.Class, o.Type, o.Payload)
	if e != nil {
		return nil, e
	}
	key := Key(c)
	if old, ok := s.Seen[key]; ok {
		if !bytes.Equal(old, o.Hash) {
			s.Conflicts++
			return nil, ErrSignal
		}
		s.Duplicates++
		return nil, nil
	}
	if e := s.preflight(&o); e != nil {
		return nil, e
	}
	if s.Clock >= s.RoundDeadline || s.Closed && !s.Retired {
		return nil, ErrSignal
	}
	if len(s.Seen) >= 2048 {
		s.Rejected++
		return nil, ErrSignal
	}
	if c.Class == 2 {
		if o.Type == 4 {
			if e := s.acceptACK(o); e != nil {
				return nil, e
			}
		}

		// ACK/Unsupported are idempotent controls, never ACKed back.
		if o.Type != 4 && o.Type != 10 {
			s.Unsupported++
			s.recordCache(key, o.Hash, c.Deadline+300000)
			return []Action{{2, 10, UnsupportedPayload(o), c.Generation, o.Raw}}, nil
		}
		s.recordCache(key, o.Hash, c.Deadline+300000)
		return []Action{{2, o.Type, o.Payload, c.Generation, o.Raw}}, nil
	}
	if o.Type == 1 || o.Type == 2 {
		if string(c.Domain) != "bootstrap" || c.Generation != 0 || c.Use != 0 {
			s.Rejected++
			return nil, ErrSignal
		}
		f, e := ParseMessage(o.Payload, signalSchemas[o.Type])
		if e != nil {
			return nil, e
		}
		if o.Type == 1 {
			if need(f, "bbb") != nil || !bytes.Equal(f[1].B, c.Connection) || !bytes.Equal(f[2].B, c.SenderInstance) || !bytes.Equal(f[3].B, c.SenderBoot) {
				return nil, ErrSignal
			}
		} else {
			if s.Probe != nil {
				if _, err := s.Codec.OpenSent(s.Probe.Raw, s.Self, s.Peer, s.Shared, s.Clock); err != nil {
					return nil, err
				}
			}
			if need(f, "bbbbub") != nil || f[5].U > 1 || len(f[6].B) != 32 || s.Probe == nil || s.Clock >= s.Probe.Context.Deadline || !bytes.Equal(f[6].B, s.Probe.Hash) || !bytes.Equal(f[1].B, c.Connection) || !bytes.Equal(f[2].B, c.SenderInstance) || !bytes.Equal(f[3].B, c.SenderBoot) || !bytes.Equal(f[4].B, s.Self.Boot) {
				return nil, ErrSignal
			}
		}
		if len(s.Peer.Boot) > 0 && (!bytes.Equal(s.Peer.Boot, c.SenderBoot) || !bytes.Equal(s.Peer.Instance, c.SenderInstance)) {
			s.retire(false)
			return nil, ErrSignal
		}
		if o.Type == 1 {
			s.ReceivedProbe = &o
		}
		s.Peer.Instance = append([]byte(nil), c.SenderInstance...)
		s.Peer.Boot = append([]byte(nil), c.SenderBoot...)
		s.recordCache(key, o.Hash, c.Deadline+300000)
		if o.Type == 2 {
			s.BootReady = true
			if f[5].U == 1 {
				s.StaleChallenges++
			}
		}

		return []Action{{1, o.Type, o.Payload, 0, o.Raw}}, nil
	}
	// Receive has authenticated both current instances/nonces before Accept.
	// An Offer can overtake Control: its nonce proof is bootstrap admission,
	// not a substitute for a hash-bound transport sequence ACK.
	if !s.BootReady && !s.Closed && !s.Offerer() && o.Type == 3 && c.Class == 1 && string(c.Domain) == "signal" && c.Use == s.Use && c.Generation == s.Generation && c.Seq == 1 && bytes.Equal(c.ReceiverBoot, s.Self.Boot) && bytes.Equal(c.SenderBoot, s.Peer.Boot) && bytes.Equal(c.ReceiverInstance, s.Self.Instance) && bytes.Equal(c.SenderInstance, s.Peer.Instance) {
		if _, _, e := ReadSDPBody(o.Payload); e != nil {
			return nil, e
		}
		s.BootReady = true
	}
	if (s.Closed && !(s.Retired && c.Generation == s.Generation+1)) || !s.BootReady || c.Use != s.Use || c.Generation < s.Generation || c.Generation > s.Generation+1 {
		s.Rejected++
		return nil, ErrSignal
	}
	if c.Generation == s.Generation+1 {
		if s.Offerer() {
			s.Rejected++
			return nil, ErrSignal
		}
		if e := s.NextGeneration(c.Generation); e != nil {
			return nil, e
		}
	}
	if c.Seq < s.Next {
		s.Rejected++
		return nil, ErrSignal
	}
	if c.Seq > s.Next {
		if old, ok := s.Pending[c.Seq]; ok {
			if !bytes.Equal(old.Hash, o.Hash) {
				s.Conflicts++
				return nil, ErrSignal
			}
			s.Duplicates++
			return nil, nil
		}
		if len(s.Pending) >= 32 {
			s.Rejected++
			return nil, ErrSignal
		}
		s.Pending[c.Seq] = o
		s.PendingAt[c.Seq] = now
		s.refreshGap()
		return nil, nil
	}
	var actions []Action
	first := true
	for {
		if first {
			first = false
			if o.Context.Generation != s.Generation || o.Context.Use != s.Use || !bytes.Equal(o.Context.Connection, s.Connection) {
				s.retire(true)
				return nil, ErrSignal
			}
		} else {
			live, e := s.Codec.Open(o.Raw, s.Peer, s.Self, s.Shared, s.Clock)
			if e != nil || live.Context.Generation != s.Generation || live.Context.Use != s.Use || !bytes.Equal(live.Context.Connection, s.Connection) {
				s.retire(true)
				return nil, ErrSignal
			}
			o = live
		}
		key = Key(o.Context)
		if e := s.preflight(&o); e != nil {
			s.refreshGap()
			return actions, e
		}
		action, e := s.apply(o)
		if e != nil {
			s.Rejected++
			s.refreshGap()
			return actions, e
		}
		key = Key(o.Context)
		s.recordCache(key, o.Hash, o.Context.Deadline+300000)
		s.Next++
		if action.Type != 0 {
			actions = append(actions, action)
			if action.Class == 1 && action.Type >= 3 && action.Type <= 6 {
				s.Allowed[key] = append([]byte(nil), o.Hash...)
			}
		}
		next, ok := s.Pending[s.Next]
		if !ok {
			break
		}
		delete(s.Pending, s.Next)
		delete(s.PendingAt, s.Next)
		o = next
	}
	s.refreshGap()
	return actions, nil
}
func (s *Signal) apply(o Opened) (Action, error) {
	action := Action{1, o.Type, o.Payload, o.Context.Generation, o.Raw}
	switch o.Type {
	case 3: // Offer: only the smaller device may originate it.
		if s.Offerer() || s.RemoteSDP {
			return Action{}, ErrSignal
		}
		raw, info, e := ReadSDPBody(o.Payload)
		if e != nil {
			return Action{}, e
		}
		s.RemoteSDP = true
		s.RemoteHash = Hash(raw)
		s.RemoteFingerprint = info.Fingerprint
		s.RemoteUfrag = info.Ufrag
		s.RemoteMid = info.Mid
		s.SDKCalls++
		action.Payload = raw
	case 4:
		if !s.Offerer() || !s.LocalSDP || s.RemoteSDP {
			return Action{}, ErrSignal
		}
		raw, info, e := ReadSDPBody(o.Payload)
		if e != nil {
			return Action{}, e
		}
		s.RemoteSDP = true
		s.RemoteHash = Hash(raw)
		s.RemoteFingerprint = info.Fingerprint
		s.RemoteUfrag = info.Ufrag
		s.RemoteMid = info.Mid
		s.SDKCalls++
		action.Payload = raw
	case 5:
		if !s.RemoteSDP || s.Ended {
			return Action{}, ErrSignal
		}
		candidates, index, e := ReadCandidates(o.Payload)
		if e != nil || index != uint64(s.Batches) || len(candidates) == 0 || len(candidates) > 16 || s.Batches == 4 || s.Candidates+len(candidates) > 64 {
			return Action{}, ErrSignal
		}
		for _, candidate := range candidates {
			if candidate.Generation != s.Generation || !bytes.Equal(candidate.Ufrag, s.RemoteUfrag) || !bytes.Equal(candidate.Mid, s.RemoteMid) || candidate.Index != 0 {
				return Action{}, ErrSignal
			}
		}
		s.Candidates += len(candidates)
		s.Batches++
		s.SDKCalls += len(candidates)
	case 6:
		if !s.RemoteSDP || s.Ended {
			return Action{}, ErrSignal
		}
		f, e := ParseMessage(o.Payload, "EndCandidates")
		if e != nil || need(f, "buu") != nil || !bytes.Equal(f[1].B, s.RemoteUfrag) || f[2].U != uint64(s.Candidates) || f[3].U != uint64(s.Batches) {
			return Action{}, ErrSignal
		}
		s.SDKCalls++
		s.Ended = true
	case 7:
		if !s.LocalSDP || !s.RemoteSDP {
			return Action{}, ErrSignal
		}
		expected := s.ConfirmBody()
		if !bytes.Equal(o.Payload, expected) {
			return Action{}, ErrSignal
		}
		s.Confirmed = true
	case 8:
		if !s.Offerer() {
			return Action{}, ErrSignal
		}
	case 9:
		s.Closed = true
		s.Pending = map[uint64]Opened{}
		s.Allowed = map[string][]byte{}
		s.Dispatched = map[string][]byte{}
		s.PendingAt = map[uint64]uint64{}
		s.GapDeadline = 0
	default:
		s.Unsupported++
		action = Action{2, 10, UnsupportedPayload(o), o.Context.Generation, o.Raw}
	}
	return action, nil
}
func (s *Signal) Tick(now uint64) bool {
	s.Clock = max(s.Clock, now)
	now = s.Clock
	if now >= s.RoundDeadline {
		s.retire(false)
		return true
	}
	if len(s.CacheUntil) > 0 && (s.nextCacheExpiry == 0 || now > s.nextCacheExpiry) {
		var next uint64
		for key, until := range s.CacheUntil {
			if now > until {
				delete(s.Seen, key)
				delete(s.CacheUntil, key)
			} else if next == 0 || until < next {
				next = until
			}
		}
		s.nextCacheExpiry = next
	}
	if s.GapDeadline != 0 && now >= s.GapDeadline {
		s.Closed = true
		s.Retired = true
		s.Pending = map[uint64]Opened{}
		s.Allowed = map[string][]byte{}
		s.Dispatched = map[string][]byte{}
		s.PendingAt = map[uint64]uint64{}
		s.GapDeadline = 0
		return true
	}
	return false
}
func (s *Signal) ConfirmBody() []byte {
	oh, ah, of, af := s.LocalHash, s.RemoteHash, s.LocalFingerprint, s.RemoteFingerprint
	if !s.Offerer() {
		oh, ah, of, af = ah, oh, af, of
	}
	return PB(B(1, oh), B(2, ah), B(3, of), B(4, af))
}

// Every buffered frame witnesses each earlier missing sequence. Once the head
// gap drains, only witnesses still beyond the next hole determine its age.
// At most 32 witnesses avoids allocating by an untrusted sequence distance.
func (s *Signal) refreshGap() {
	s.GapDeadline = 0
	for seq, at := range s.PendingAt {
		due := min(at+2500, s.Pending[seq].Context.Deadline, s.RoundDeadline)
		if s.GapDeadline == 0 || due < s.GapDeadline {
			s.GapDeadline = due
		}
	}
}

// RememberChallenge freezes the outgoing record after sealing, before dispatch.
func (s *Signal) RememberChallenge(sent Opened) error {
	if s.Closed || !s.authorized() {
		return ErrSignal
	}
	fresh, e := s.Codec.OpenSent(sent.Raw, s.Self, s.Peer, s.Shared, s.Clock)
	if e != nil {
		return e
	}
	sent = fresh
	if e := s.preflight(&sent); e != nil {
		return e
	}
	c := sent.Context
	if s.Clock >= c.Deadline || s.ReceivedProbe == nil || s.Clock >= s.ReceivedProbe.Context.Deadline {
		return ErrSignal
	}
	f, e := ParseMessage(sent.Payload, "Challenge")
	if e != nil || need(f, "bbbbub") != nil || !bytes.Equal(f[6].B, s.ReceivedProbe.Hash) {
		return ErrSignal
	}
	if c.RecipientUnknown != 0 || sent.Type != 2 || c.Class != 1 || string(c.Domain) != "bootstrap" || c.Generation != 0 || c.Use != 0 || c.Seq == 0 || len(sent.Hash) != 32 || !bytes.Equal(c.From, s.Self.ID) || !bytes.Equal(c.To, s.Peer.ID) || !bytes.Equal(c.Connection, s.Connection) || !bytes.Equal(c.SenderBoot, s.Self.Boot) || !bytes.Equal(c.ReceiverBoot, s.Peer.Boot) || !bytes.Equal(c.SenderInstance, s.Self.Instance) || !bytes.Equal(c.ReceiverInstance, s.Peer.Instance) {
		return ErrSignal
	}
	copyContext, e := s.Codec.parseContext(s.Codec.encode(c))
	if e != nil {
		return e
	}
	s.Challenge = &Opened{Context: copyContext, Type: 2, Hash: append([]byte(nil), sent.Hash...), Raw: append([]byte(nil), sent.Raw...), Payload: append([]byte(nil), sent.Payload...)}
	return nil
}
func (s *Signal) acceptACK(ack Opened) error {
	raw := ack.Payload
	f, e := ParseMessage(raw, "Ack")
	if e != nil || len(f) != 7 || len(f[1].B) != 0 || f[2].U != 0 || f[3].N != 0 {
		return ErrSignal
	}
	for _, n := range []uint64{4, 5, 7, 8} {
		v, ok := f[n]
		if !ok || v.Bytes {
			return ErrSignal
		}
	}
	h, ok := f[6]
	if !ok || !h.Bytes || len(h.B) != 32 || f[4].U < 1 || f[4].U > 2 || f[5].U == 0 || f[8].U > 2 {
		return ErrSignal
	}
	challenge := s.Challenge
	// With no outgoing Challenge, this is a transport ACK (e.g. for Probe).
	// The sender matches its frozen hash; it cannot establish BootReady here.
	if challenge == nil {
		if f[7].U == 0 && (f[4].U != 1 || f[8].U != 0) {
			return ErrSignal
		}
		return nil
	}
	if f[7].U == 0 || (challenge != nil && bytes.Equal(h.B, challenge.Hash)) {
		if challenge == nil {
			return ErrSignal
		}
		if s.Clock >= challenge.Context.Deadline {
			return ErrSignal
		}
		c := challenge.Context
		a := ack.Context
		if !bytes.Equal(a.From, c.To) || !bytes.Equal(a.To, c.From) || !bytes.Equal(a.Connection, c.Connection) || !bytes.Equal(a.SenderBoot, c.ReceiverBoot) || !bytes.Equal(a.ReceiverBoot, c.SenderBoot) || !bytes.Equal(a.SenderInstance, c.ReceiverInstance) || !bytes.Equal(a.ReceiverInstance, c.SenderInstance) {
			return ErrSignal
		}
		if f[4].U != c.Class || f[5].U != c.Seq || !bytes.Equal(h.B, challenge.Hash) || f[7].U != c.Generation || f[8].U != c.Use {
			return ErrSignal
		}
		s.BootReady = true
	} else if !s.BootReady {
		return ErrSignal
	}
	return nil
}

func (s *Signal) RememberProbe(sent Opened) error {
	if s.Closed || !s.authorized() {
		return ErrSignal
	}
	fresh, e := s.Codec.OpenSent(sent.Raw, s.Self, s.Peer, s.Shared, s.Clock)
	if e != nil {
		return e
	}
	sent = fresh
	if e := s.preflight(&sent); e != nil {
		return e
	}
	c := sent.Context
	if sent.Type != 1 || c.Class != 1 || string(c.Domain) != "bootstrap" || c.Generation != 0 || c.Use != 0 || s.Clock >= c.Deadline || !bytes.Equal(c.From, s.Self.ID) || !bytes.Equal(c.To, s.Peer.ID) || !bytes.Equal(c.Connection, s.Connection) || !bytes.Equal(c.SenderBoot, s.Self.Boot) || !bytes.Equal(c.SenderInstance, s.Self.Instance) || len(sent.Hash) != 32 {
		return ErrSignal
	}
	copyContext, e := s.Codec.parseContext(s.Codec.encode(c))
	if e != nil {
		return e
	}
	s.Probe = &Opened{Context: copyContext, Type: 1, Hash: append([]byte(nil), sent.Hash...), Raw: append([]byte(nil), sent.Raw...)}
	return nil
}
func (s *Signal) retire(retry bool) {
	s.Closed = true
	s.Retired = retry
	s.Pending = map[uint64]Opened{}
	s.PendingAt = map[uint64]uint64{}
	s.Allowed = map[string][]byte{}
	s.Dispatched = map[string][]byte{}
	s.GapDeadline = 0
}
func (s *Signal) ForgetPeer() { s.Peer = s.Peer.Member(); s.retire(false) }
func (s *Signal) Dispatch(raw []byte, now uint64) bool {
	s.Tick(now)
	if s.Closed || !s.authorized() {
		return false
	}
	o, e := s.Codec.Open(raw, s.Peer, s.Self, s.Shared, s.Clock)
	if e != nil || o.Context.Generation != s.Generation || o.Context.Use != s.Use || !bytes.Equal(o.Context.Connection, s.Connection) {
		return false
	}
	key := Key(o.Context)
	if !bytes.Equal(s.Allowed[key], o.Hash) || s.Dispatched[key] != nil {
		return false
	}
	s.Dispatched[key] = append([]byte(nil), o.Hash...)
	s.Dispatches++
	return true
}

// preflight has no effects: every known body is decoded before caches, queues,
// generation, bootstrap, or SDK state can change. Unknown IDs remain opaque.
func (s *Signal) preflight(o *Opened) error {
	raw, e := KnownPayload(o.Context.Class, o.Type, o.Payload)
	if e != nil {
		return e
	}
	o.Payload = raw
	if o.Context.Class != 1 {
		return nil
	}
	switch o.Type {
	case 1, 2:
		f, err := ParseMessage(raw, signalSchemas[o.Type])
		if err != nil {
			return err
		}
		c := o.Context
		if !bytes.Equal(f[1].B, c.Connection) || !bytes.Equal(f[2].B, c.SenderInstance) || !bytes.Equal(f[3].B, c.SenderBoot) || (o.Type == 2 && !bytes.Equal(f[4].B, c.ReceiverBoot)) {
			return ErrSignal
		}
	case 3, 4:
		_, _, e = ReadSDPBody(raw)
	case 5:
		var cs []Candidate
		cs, _, e = ReadCandidates(raw)
		if e == nil {
			if len(cs) == 0 {
				return ErrSignal
			}
			for _, c := range cs {
				if c.Generation != o.Context.Generation || len(c.Ufrag) < 4 || len(c.Ufrag) > 256 || len(c.Mid) == 0 || c.Index != 0 {
					return ErrSignal
				}
			}
		}
	case 6:
		f, err := ParseMessage(raw, "EndCandidates")
		if err != nil {
			return err
		}
		if len(f[1].B) < 4 || f[2].U > 64 || f[3].U > 4 {
			return ErrSignal
		}
	case 7:
		f, err := ParseMessage(raw, "Confirm")
		if err != nil {
			return err
		}
		for _, v := range f {
			if len(v.B) != 32 {
				return ErrSignal
			}
		}
	case 8:
		targets, err := ReadRestart(raw)
		if err != nil {
			return err
		}
		if !s.Offerer() || o.Context.Use != s.Use || o.Context.Generation != s.Generation || len(targets) != 1 || targets[s.Use] != s.Generation {
			return ErrSignal
		}
	}
	return e
}

// The process owner refreshes this view before every receive, dispatch and
// reply. Revision 1 is the immutable round grant; a head change retires it.
func (s *Signal) SetAuthorization(until uint64, members bool, revision uint64) {
	s.LeaseUntil = until
	s.MembersAuthorized = members
	s.AuthorizationRevision = revision
}
func (s *Signal) authorized() bool {
	return s.Clock < s.LeaseUntil && s.MembersAuthorized && s.AuthorizationRevision == 1 && (s.Current == nil || s.Current())
}

// A receipt ACK uses the frozen accepted hash, not current PC admission.
// Closing/retiring a generation never authorizes another SDK call, but cannot
// prevent a still-authorized sender from settling its original transport ACK.
func (s *Signal) ReplyAllowed(raw []byte, now uint64) bool {
	s.Tick(now)
	if !s.authorized() {
		return false
	}
	o, e := s.Codec.Open(raw, s.Peer, s.Self, s.Shared, s.Clock)
	if e != nil {
		return false
	}
	c := o.Context
	if !bytes.Equal(c.Connection, s.Connection) || !bytes.Equal(s.Seen[Key(c)], o.Hash) || !bytes.Equal(c.SenderInstance, s.Peer.Instance) || !bytes.Equal(c.SenderBoot, s.Peer.Boot) {
		return false
	}
	if _, e = KnownPayload(c.Class, o.Type, o.Payload); e != nil {
		return false
	}
	return !(c.Class == 2 && (o.Type == 4 || o.Type == 10 || o.Type == 11 || o.Type == 12 || o.Type == 13))
}

// Prune releases only expired replay evidence. It is independent of the
// establishment deadline, so a long-lived or retired connection stays bounded.
func (s *Signal) Prune(now uint64) {
	s.Clock = max(s.Clock, now)
	if len(s.CacheUntil) == 0 || (s.nextCacheExpiry != 0 && s.Clock <= s.nextCacheExpiry) {
		return
	}
	var next uint64
	for key, until := range s.CacheUntil {
		if s.Clock > until {
			delete(s.CacheUntil, key)
			delete(s.Seen, key)
			delete(s.Allowed, key)
			delete(s.Dispatched, key)
		} else if next == 0 || until < next {
			next = until
		}
	}
	s.nextCacheExpiry = next
}
