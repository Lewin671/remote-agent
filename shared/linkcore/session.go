package linkcore

import (
	"errors"
	"io"

	"github.com/Lewin671/remote-agent/shared/peerwire"
)

// ErrSession refuses a session configuration.
var ErrSession = errors.New("direct_session_refused")

// ErrNeedEntropy indicates cfg.Entropy temporarily has fewer bytes than requested;
// Session queues the pending seal and resumes when EntropyReady is delivered.
var ErrNeedEntropy = errors.New("need_entropy")

// SessionConfig fixes one authenticated connection round.
type SessionConfig struct {
	Self       peerwire.Public // this process: member keys, Instance and Boot
	Peer       peerwire.Public // the peer member; Instance/Boot if already known
	Shared     []byte          // X25519 secret between the two members
	Codec      *peerwire.Codec
	Connection []byte
	Deadline   uint64 // establishment deadline, ms
	// Entropy supplies frame IDs and nonces (peerwire.SealEntropy per frame).
	Entropy io.Reader
	// Allow is the owner's lease and process gate; Policy, if set, the
	// direct-connection policy. Both are rechecked at every step.
	Allow, Policy func() bool
}

const (
	maxSigning  = 256 // frames waiting for a signature
	maxControls = 64  // control frames waiting for the owner
)

// Session is the sans-IO state machine of one direct connection round and
// its two PC uses (1 interactive, 2 bulk): Probe/Challenge bootstrap, each
// PC's offer/answer, candidate batches, end of candidates and Confirm, the
// ACK and receipt caches, the control window, peer-scope Restart/Close, PC
// restarts by generation and the round deadline.
//
// It reads no clock, starts nothing and holds no locks: Handle takes the
// time with each event and returns the effects to perform. Signatures are
// asynchronous: a frame is prepared, its SignFrame goes out, and only the
// signed frame enters a sender, a cache or the wire.
type Session struct {
	cfg SessionConfig
	out []Effect

	retired, established, ended bool
	roundDone                   bool
	retainUntil                 uint64
	boot, controlWindow         *peerwire.Sender
	pcs                         [2]sessionPC
	controlSeq                  uint64
	challenge                   []byte
	challengeMeta               *sentMeta
	challengePending            bool
	receipts                    map[string]*cached
	controlSeen                 map[string]cached
	sentMeta                    map[string]*sentMeta
	peerScope                   PeerScope
	nextOp, nextPC              uint64
	signing                     map[uint64]*sealJob
	waitingEntropy              []*pendingSeal
	controls                    map[uint64]peerwire.Opened
}

type pendingSeal struct {
	to   peerwire.Public
	ctx  peerwire.Context
	typ  uint64
	body []byte
	job  *sealJob
}

type sentMeta struct {
	frameID          []byte
	class            uint64
	typ              uint64
	use              uint64
	gen              uint64
	seq              uint64
	issued           uint64
	deadline         uint64
	recipientUnknown uint64
	receiverInstance []byte
	receiverBoot     []byte
	payload          []byte
}

type cached struct {
	bytes []byte // nil while a receipt waits for its signature
	meta  *sentMeta
	until uint64
}

// pcOp is the SDK call a PC is waiting on; one at a time per PC.
type pcOp int

const (
	opNone pcOp = iota
	opDescribeOffer
	opDescribeAnswer
	opRemoteOffer
	opRemoteAnswer
	opCandidates
	opEndCandidates
)

type sessionPC struct {
	generation       uint64 // the generation the PC (and its sender) is bound to
	business         bool
	actions          []peerwire.Action
	restartSent      bool
	restartPending   bool
	signal           *peerwire.Signal
	sender           *peerwire.Sender
	seq              uint64
	pc               uint64 // current PC ID, 0 if none
	pcDone           bool   // the current PC has reported closed
	creating         uint64 // PC ID being created
	retryCreateAt    uint64 // earliest timestamp to retry CreatePC after PCCreated{OK: false}
	retrySetAt       uint64 // timestamp when retryCreateAt was armed (guards frozen virtual clocks)
	retryStallTicks  uint8
	createRetries    uint32
	busy             pcOp
	batch            peerwire.CandidateBatcher
	localUfrag       []byte
	localMid         []byte
	confirmed        bool
	confirming       bool
	announced, ended bool
}

type jobKind int

const (
	jobProbe jobKind = iota
	jobChallenge
	jobSignal  // a PC message for that PC's sender
	jobReceipt // an ACK, Unsupported or control reply: cached and sent once
	jobControl // a frame for the control window
	jobOneShot // a one-way control frame (terminal Ack / deferred reply) not tracked in controlWindow
)

// sealJob is a prepared frame waiting for its signature.
type sealJob struct {
	kind     jobKind
	unsigned peerwire.Unsigned
	meta     *sentMeta
	pc       int
	sender   *peerwire.Sender // jobSignal: the sender of the generation that prepared it
	typ      uint64
	expiry   uint64
	key      string  // jobReceipt: the frame hash it answers
	entry    *cached // jobReceipt: the cache slot reserved for it, nil to overwrite
	until    uint64  // jobReceipt: cache lifetime
	deadline uint64  // jobReceipt: last moment worth transmitting
}

// NewSession starts a round. initiate sends the Probe; the returned effects
// begin with its SignFrame.
func NewSession(cfg SessionConfig, initiate bool, now uint64) (*Session, []Effect, error) {
	if cfg.Codec == nil || cfg.Allow == nil || cfg.Entropy == nil || !cfg.Allow() || len(cfg.Shared) != 32 || len(cfg.Connection) != 16 || len(cfg.Self.Instance) != 16 || len(cfg.Self.Boot) != 32 {
		return nil, nil, ErrSession
	}
	if cfg.Deadline <= now || cfg.Deadline > now+10000 {
		return nil, nil, ErrSession
	}
	s := &Session{cfg: cfg, retainUntil: cfg.Deadline + 300000, boot: peerwire.NewSender(cfg.Deadline), receipts: map[string]*cached{}, controlSeen: map[string]cached{}, sentMeta: map[string]*sentMeta{}, signing: map[uint64]*sealJob{}, controls: map[uint64]peerwire.Opened{}}
	for i := range s.pcs {
		g := peerwire.NewSignal(cfg.Codec, cfg.Self, cfg.Peer, cfg.Shared, cfg.Connection, uint64(i+1), now)
		g.RoundDeadline = cfg.Deadline
		g.Current = cfg.Allow
		g.LeaseUntil = ^uint64(0)
		s.pcs[i] = sessionPC{generation: 1, signal: g, sender: peerwire.NewSender(cfg.Deadline), batch: peerwire.CandidateBatcher{Generation: 1, Deadline: cfg.Deadline, Binding: 1}}
	}
	if initiate {
		c := peerwire.NewProbeContext(cfg.Self, cfg.Peer, cfg.Connection, 1, now)
		c.Deadline = cfg.Deadline
		body := peerwire.PB(peerwire.B(1, cfg.Connection), peerwire.B(2, cfg.Self.Instance), peerwire.B(3, cfg.Self.Boot))
		if !s.seal(cfg.Peer, c, 1, body, &sealJob{kind: jobProbe}) {
			return nil, nil, ErrSession
		}
	}
	return s, s.take(), nil
}

// View returns the state an executor mirrors for its other goroutines.
func (s *Session) View() View {
	v := View{Retired: s.retired, Established: s.established, RetainUntil: s.retainUntil}
	for i := range s.pcs {
		p := &s.pcs[i]
		v.Generation[i] = p.generation
		v.Business[i] = p.business
		v.PC[i] = p.pc
		if v.PC[i] == 0 {
			v.PC[i] = p.creating
		}
	}
	return v
}

// NextTimer returns the earliest time at which a Tick has timed work other
// than the round deadline and the replay window: a retransmission, a
// candidate batch or a reorder gap. ok is false when there is none.
func (s *Session) NextTimer() (due uint64, ok bool) {
	if s.ended || s.retired {
		return 0, false
	}
	at := func(t uint64) {
		if !ok || t < due {
			due, ok = t, true
		}
	}
	for _, sender := range s.senders() {
		if sender.Paused || sender.TimedOut {
			continue
		}
		for _, p := range sender.Pending {
			if p.Attempts < 3 {
				at(max(p.First+[]uint64{0, 500, 1500}[p.Attempts], p.NotBefore)) // as peerwire.Sender.Tick
			}
		}
	}
	for i := range s.pcs {
		p := &s.pcs[i]
		if !p.signal.Closed && p.pc == 0 && p.creating == 0 && p.retryCreateAt != 0 && p.retryCreateAt < s.cfg.Deadline {
			at(p.retryCreateAt)
		}
		if !p.signal.Closed && p.signal.LocalSDP && p.pc != 0 && len(p.batch.Pending) > 0 && p.batch.Due != 0 {
			at(p.batch.Due)
		}
		if !p.announced && !p.signal.Closed && p.signal.GapDeadline != 0 {
			at(p.signal.GapDeadline)
		}
	}
	if gap, found := s.peerScope.nextGap(); found {
		at(gap)
	}
	return due, ok
}

// Booted reports whether bootstrap completed on either peer-connection use.
func (s *Session) Booted() bool { return s.pcs[0].signal.BootReady || s.pcs[1].signal.BootReady }

// NeedsEntropy reports whether any pending frame is waiting for an EntropyReady refill.
func (s *Session) NeedsEntropy() bool { return len(s.waitingEntropy) > 0 }

// Peer returns the peer's public identity, including Instance/Boot learned during bootstrap.
func (s *Session) Peer() peerwire.Public { return s.pcs[0].signal.Peer }

// Deadline returns the session's establishment deadline (ms).
func (s *Session) Deadline() uint64 { return s.cfg.Deadline }

// RetainUntil returns how long retired replay protection remains active (ms).
func (s *Session) RetainUntil() uint64 { return s.retainUntil }

// Marks reports diagnostic milestone flags per use:
// [boot, local SDP, remote SDP, peer confirm, ready/announced].
func (s *Session) Marks() [2][5]bool {
	var out [2][5]bool
	for i := range s.pcs {
		p := &s.pcs[i]
		out[i] = [5]bool{p.signal.BootReady, p.signal.LocalSDP, p.signal.RemoteSDP, p.signal.Confirmed, p.announced}
	}
	return out
}

// Steps names how far each use got: boot, local SDP, remote SDP, DTLS,
// confirm sent, announced; one letter each when reached, a dash when not.
func (s *Session) Steps() [2]string {
	var out [2]string
	for i := range s.pcs {
		p := &s.pcs[i]
		out[i] = steps(p.signal.BootReady, p.signal.LocalSDP, p.signal.RemoteSDP, p.signal.DTLS, p.confirmed, p.announced)
	}
	return out
}

func steps(flags ...bool) string {
	out := make([]byte, len(flags))
	for i, ok := range flags {
		out[i] = '-'
		if ok {
			out[i] = "blrdca"[i]
		}
	}
	return string(out)
}

// Handle applies one event at now (ms) and returns the effects to perform,
// in order. After SessionEnd it returns nothing.
func (s *Session) Handle(e Event, now uint64) []Effect {
	if s.ended {
		return nil
	}
	if !s.cfg.Allow() {
		s.end("not_allowed")
		return s.take()
	}
	if s.retired && now >= s.retainUntil {
		s.end("retired_replay_window_over")
		return s.take()
	}
	switch e := e.(type) {
	case Tick:
		s.tick(now)
	case FrameReceived:
		s.receive(e.Raw, now)
	case DeliveryResult:
		s.delivered(e, now)
	case PeerDiscovered:
		s.boot.Discovered()
		if s.controlWindow != nil {
			s.controlWindow.Discovered()
		}
		for i := range s.pcs {
			s.pcs[i].sender.Discovered()
		}
		s.flush(now)
	case QueueControl:
		if s.active() && len(s.pcs[0].signal.Peer.Boot) == 32 {
			kind := jobControl
			if e.Type == ControlAck || e.Type == ControlInputStatusReply || e.Type == ControlBarrierReply {
				kind = jobOneShot
			}
			s.controlUntil(e.Type, e.Body, now, now+10000, &sealJob{kind: kind, expiry: now + 10000})
		}
	case RetireRound:
		s.retire()
	case EntropyReady:
		s.drainEntropy()
	case FrameSigned:
		s.signed(e, now)
	case ControlHandled:
		s.controlHandled(e, now)
	case PCCreated:
		s.pcCreated(e, now)
	case PCDescribed:
		s.pcDescribed(e, now)
	case PCRemoteSet:
		s.pcRemoteSet(e, now)
	case PCCandidatesAdded:
		s.pcCandidatesAdded(e, now)
	case PCLocalCandidate:
		s.pcEvent(e.ID, now, e.Valid, func(i int, p *sessionPC) {
			if p.ended || p.batch.Ended {
				return
			}
			if e.End {
				p.ended = true
				if p.signal.LocalSDP {
					s.flush(now)
				}
				return
			}
			prevDropped := p.batch.Dropped
			if !p.batch.Add(e.Candidate, p.signal.Generation, now, 1) {
				p.signal.Closed = true
				s.emit(ClosePC{p.pc, "candidate_budget"})
				p.pc = 0
				return
			}
			if p.batch.Dropped > prevDropped {
				s.emit(SignalRejected{Use: uint64(i + 1), Type: 5, Reason: "batch cap"})
				return
			}
			if p.signal.LocalSDP && len(p.batch.Pending) >= 16 {
				s.flush(now)
			}
		})
	case PCStateChanged:
		switch e.State {
		case PCFailed, PCDisconnected:
			s.pcEvent(e.ID, now, true, func(i int, _ *sessionPC) { s.restartPC(i, now) })
		case PCConnected:
			s.pcEvent(e.ID, now, e.Valid, func(i int, p *sessionPC) {
				p.signal.DTLS = true
				s.maybeReady(i, now)
			})
		}
	case PCClosed:
		for i := range s.pcs {
			if p := &s.pcs[i]; p.pc != 0 && p.pc == e.ID {
				p.pcDone = true
			}
		}
	}
	return s.take()
}

func (s *Session) emit(e Effect) { s.out = append(s.out, e) }
func (s *Session) take() []Effect {
	out := s.out
	s.out = nil
	return out
}
func (s *Session) active() bool { return !s.ended && !s.retired }

func (s *Session) end(reason string) {
	if s.ended {
		return
	}
	s.finishRound()
	s.waitingEntropy = nil
	clear(s.sentMeta)
	s.ended = true
	s.emit(SessionEnd{reason})
}

func (s *Session) finishRound() {
	if !s.roundDone {
		s.roundDone = true
		s.emit(RoundDone{})
	}
}

// retire stops new SDK work for good; replies to the round continue until
// the replay window ends.
func (s *Session) retire() {
	first := !s.retired
	s.retired = true
	s.peerScope = PeerScope{}
	s.finishRound()
	for i := range s.pcs {
		p := &s.pcs[i]
		p.signal.Closed = true
		p.batch.Ended = true
		p.batch.Pending = nil
		p.batch.Due = 0
		p.retryCreateAt, p.retrySetAt, p.retryStallTicks, p.createRetries = 0, 0, 0, 0
		if first && p.pc != 0 {
			s.emit(ClosePC{p.pc, "peer_closed_round"})
			p.pc = 0
		}
	}
}

func (s *Session) tick(now uint64) {
	if now >= s.cfg.Deadline {
		complete, live := false, false
		for i := range s.pcs {
			p := &s.pcs[i]
			if p.announced {
				complete = true
				if p.pc != 0 && !p.pcDone {
					live = true
				} else {
					p.pc = 0
				}
			} else if p.pc != 0 {
				s.emit(ClosePC{p.pc, "round_deadline"})
				p.pc = 0
			}
		}
		s.finishRound()
		if !complete {
			s.end("round_deadline")
			return
		}
		if !live && !s.retired {
			s.end("paths_closed")
			return
		}
	}
	for i := range s.pcs {
		p := &s.pcs[i]
		if p.retryCreateAt != 0 && now == p.retrySetAt {
			p.retryStallTicks++
			if p.retryStallTicks >= 2 {
				p.retryCreateAt = 0
				p.retrySetAt = 0
				p.retryStallTicks = 0
			}
		}
	}
	s.flush(now)
}

func (s *Session) pruneControl(now uint64) {
	for key, item := range s.controlSeen {
		if now > item.until {
			delete(s.controlSeen, key)
		}
	}
	for key, item := range s.receipts {
		if now > item.until {
			delete(s.receipts, key)
		}
	}
	for key, meta := range s.sentMeta {
		if now >= meta.deadline {
			delete(s.sentMeta, key)
		}
	}
}

func (s *Session) send(sender *peerwire.Sender, now uint64) {
	for _, raw := range sender.Tick(now) {
		if s.cfg.Allow() {
			s.transmit(raw, now)
		}
	}
}

func (s *Session) flush(now uint64) {
	s.pruneControl(now)
	if s.retired {
		for i := range s.pcs {
			s.pcs[i].signal.Prune(now)
		}
		return
	}
	if s.peerScope.Expired(now) {
		s.retire()
		return
	}
	if s.controlWindow != nil {
		for _, raw := range s.controlWindow.Tick(now) {
			s.transmit(raw, now)
		}
	}
	s.send(s.boot, now)
	for i := range s.pcs {
		p := &s.pcs[i]
		p.signal.Prune(now)
		s.maybeReady(i, now)
		if !p.announced {
			p.signal.Tick(now)
		} else if p.signal.GapDeadline != 0 && now >= p.signal.GapDeadline {
			clear(p.signal.Pending)
			clear(p.signal.PendingAt)
			p.signal.GapDeadline = 0
		}
		if p.pc != 0 && !p.announced && p.signal.Closed {
			s.emit(ClosePC{p.pc, "signal_closed"})
			p.pc = 0
		}
		if !p.announced && p.signal.Retired && now < s.cfg.Deadline {
			s.restartPC(i, now)
		}
		if !p.signal.Closed {
			s.maybeOffer(i, now)
			s.drainActions(i, now)
		}
		if now < s.cfg.Deadline && p.signal.LocalSDP && !p.signal.Closed && p.pc != 0 {
			want := p.batch.PendingBatches(now, p.ended, p.signal.Generation, 1)
			if want == 0 || s.canSeal(want) {
				batchIndex := p.batch.Batches
				allSent := true
				for _, group := range p.batch.Flush(now, p.ended, p.signal.Generation, 1) {
					candidates := make([]peerwire.Candidate, len(group))
					for j, raw := range group {
						candidates[j] = peerwire.Candidate{Original: raw, Ufrag: p.localUfrag, Mid: p.localMid, Generation: p.signal.Generation}
					}
					if !s.sendSignal(i, 5, peerwire.CandidateBody(candidates, uint64(batchIndex)), now) {
						allSent = false
						break
					}
					batchIndex++
				}
				// EndCandidates is sent only after all full/tail candidate batches.
				if allSent && p.ended && p.batch.Ended && len(p.batch.Pending) == 0 && p.pc != 0 && s.canSeal(1) {
					if s.sendSignal(i, 6, peerwire.EndBody(p.localUfrag, uint64(p.batch.Count), uint64(p.batch.Batches)), now) {
						p.ended = false
					}
				}
			}
		}
		s.send(p.sender, now)
	}
}
