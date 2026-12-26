package linkcore

import (
	"bytes"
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
