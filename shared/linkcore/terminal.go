package linkcore

import (
	"bytes"
	"crypto/sha256"
	"errors"
)

// Terminal continuity budgets and limits (docs/transport.md §3, docs/transport-wire-draft.md).
const (
	TermGapMaxFrames                           = 128
	TermGapMaxBytes                            = 1 << 20 // 1 MiB per direction
	TermGapTimeoutMs                    uint64 = 10_000  // 10 s per gap
	TermAckBatchFrames                         = 64
	TermAckIntervalMs                   uint64 = 250 // 250 ms
	TermMaxWaitingQueries                      = 16
	TermMaxWaitingBarriers                     = 16
	TermOutputReplayMaxFrames                  = 512
	TermOutputReplayMaxBytes                   = 2 << 20 // 2 MiB
	TermOutputReplayMaxMs               uint64 = 30_000  // 30 s
	TermOutputMaxIdentities                    = 512
	TermInputCacheMaxFrames                    = 128
	TermInputCacheMaxBytes                     = 64 << 10 // 64 KiB
	TermInputCacheNonInputReserveFrames        = 16
	TermInputCacheNonInputReserveBytes         = 16 << 10
	TermInputCacheMaxMs                 uint64 = 30_000 // 30 s (3x direct 10s recovery target)
	TermInputDetailMax                         = 128
	TermHotStandbyMaxBytes                     = 4 << 10  // 4 KiB per frame
	TermHotStandbyRateBPS                      = 32 << 10 // 32 KiB/s
	TermHotStandbyBurst                        = 64 << 10 // 64 KiB burst
	TermMaxActiveStreams                       = 16
	TermMaxRetiredStreams                      = 16
	TermRetiredRetainMs                 uint64 = 30_000 // 30 s retired query window
	TermMaxClientStreams                       = 8
	TermBarrierTimeoutMs                uint64 = 5_000 // 5 s barrier wait
	// TermRelayFailStopTag prefixes TerminalFrame.closed when daemon must abort a
	// pure-relay stream after input fail-stop without a direct control channel (C).
	TermRelayFailStopTag = "[input_fail_stop]"
)

var (
	ErrTermStopped         = errors.New("terminal_stream_stopped")
	ErrTermConflict        = errors.New("terminal_payload_conflict")
	ErrTermExpired         = errors.New("terminal_frame_expired")
	ErrTermBudget          = errors.New("terminal_budget_exceeded")
	ErrTermReplayWindow    = errors.New("terminal_output_replay_window")
	ErrTermAttachBinding   = errors.New("terminal_attach_binding")
	ErrTermIdentityUnknown = errors.New("terminal_output_identity_unavailable")
	ErrTermRegistryFull    = errors.New("terminal_registry_full")
	ErrTermNotStopped      = errors.New("terminal_retire_without_barrier")
	ErrTermInvalidControl  = errors.New("terminal_invalid_control")
)

// TermOutcome matches FrameOutcome in proto/remoteagent/v1/transport.proto.
type TermOutcome uint32

const (
	TermOutcomeUnspecified         TermOutcome = 0
	TermOutcomeApplied             TermOutcome = 1
	TermOutcomeNonInputFailed      TermOutcome = 2
	TermOutcomeInputPartialUnknown TermOutcome = 3
	TermOutcomeInputBlocked        TermOutcome = 4
	TermOutcomeNotApplied          TermOutcome = 5
	TermOutcomeExpiredNotApplied   TermOutcome = 6
)

// TermDirection matches Direction in proto/remoteagent/v1/transport.proto.
type TermDirection uint32

const (
	TermDirUnspecified TermDirection = 0
	TermDirToDaemon    TermDirection = 1
	TermDirToClient    TermDirection = 2
)

// TermFrameStatus matches FrameStatus in proto/remoteagent/v1/transport.proto.
type TermFrameStatus struct {
	Seq                uint64
	PayloadHash        [32]byte
	Outcome            TermOutcome
	DefinitelyInjected uint32
	PossiblyInjected   uint32
	InputBytes         uint32
	FailureReason      uint32
}

// TermWatermark matches Watermark in proto/remoteagent/v1/transport.proto.
type TermWatermark struct {
	Processed      uint64
	InputSuccess   uint64
	FailedInputSeq uint64
	Details        []TermFrameStatus
}

// TermFlowState matches FlowState in proto/remoteagent/v1/transport.proto.
type TermFlowState struct {
	ToDaemon TermWatermark
	ToClient TermWatermark
}

// TermFrame represents an authenticated logical terminal frame bound to one stream.
type TermFrame struct {
	Seq         uint64
	PayloadHash [32]byte // RequestIdentity original authorized payload SHA-256
	DeadlineMs  uint64
	RawBytes    int // complete retained encoded envelope bytes
	IsInput     bool
	InputBytes  uint32
	PlainBytes  []byte // original business plaintext (preserved for re-encryption/re-auth)
	RawEnvelope []byte // frozen sealed envelope bytes for dual-send/replay
	Auth        any    // optional caller-owned pre-authenticated handle carried through reordering
}

// TermStatusSnapshot is an immutable bidirectional FlowState frozen at a serialized query or barrier point.
type TermStatusSnapshot struct {
	Available bool
	Final     bool
	Token     [32]byte
	State     TermFlowState
	FrozenAt  uint64
}

// TermInputAction is the daemon-side decision after ReceiveInput.
type TermInputAction uint8

const (
	TermInputReject TermInputAction = iota
	TermInputRun
	TermInputBuffered
	TermInputDuplicateACK
)

// TermOutputAction is the client-side decision after ReceiveOutput.
type TermOutputAction uint8

const (
	TermOutputReject TermOutputAction = iota
	TermOutputReady
	TermOutputBuffered
	TermOutputDuplicateACK
)

type termLeg struct {
	legID string
	gen   uint64
}

type termQueued struct {
	frame     TermFrame
	firstSeen uint64
}

type termOutputIdentity struct {
	hash     [32]byte
	deadline uint64
}

type termReplayItem struct {
	frame      TermFrame
	recordedAt uint64
}

type termInputCacheItem struct {
	frame    TermFrame
	cachedAt uint64
	charge   int
}

// TermResolvedQuery is a serialized InputStatus query settled by CompleteInput.
type TermResolvedQuery struct {
	QueryID  string
	FromSeq  uint64
	Limit    uint32
	Snapshot TermStatusSnapshot
}

// TermResolvedBarrier is a serialized Barrier settled by CompleteInput.
type TermResolvedBarrier struct {
	BarrierID     string
	StopAdmission bool
	Snapshot      TermStatusSnapshot
}

type termWaitingQuery struct {
	queryID  string
	fromSeq  uint64
	limit    uint32
	deadline uint64
}

type termWaitingBarrier struct {
	barrierID     string
	stopAdmission bool
}

// TerminalStream is the shared sans-IO logical terminal continuity state machine
// used by both daemon and client (docs/transport.md §3, docs/transport-wire-draft.md).
//
// Daemon-side methods live in terminal_daemon.go and client-side methods live in
// terminal_client.go.
type TerminalStream struct {
	StreamID  string
	SessionID string
	PeerID    string
	Instance  string // daemon process instance ID

	legs map[string]termLeg // keyed by path name ("relay", "direct")

	// Input direction (client -> daemon):
	processed      uint64
	inputSuccess   uint64
	failedInputSeq uint64
	details        map[uint64]TermFrameStatus
	inflight       *TermFrame
	inputPending   map[uint64]termQueued
	inputPendBytes int
	inputGapDue    uint64

	// Output direction (daemon -> client):
	rendered        uint64
	outputPending   map[uint64]termQueued
	outputPendBytes int
	outputGapDue    uint64
	renderedIDs     map[uint64]termOutputIdentity
	renderReady     *TermFrame
	clientAckOutput uint64 // daemon's view of client's rendered output watermark

	// Daemon output replay & hot-standby rate limiter:
	replay       []termReplayItem
	replayBytes  int
	mirrorBucket float64
	mirrorLastMs int64
	mirrorInited bool

	// Client input cache & recovery state:
	inputCache      map[uint64]termInputCacheItem
	inputCacheBytes int

	// ACK batching:
	dirtyACK int
	lastACK  uint64

	// Serialized queries and barriers:
	waitingQueries  []termWaitingQuery
	waitingBarriers []termWaitingBarrier

	// Lifecycle & recovery flags:
	Stopped          bool
	RetiredAt        uint64
	NetworkRecovery  bool
	Paused           bool
	NeedsUserConfirm bool
	FailStopDetail   *TermFrameStatus
}

// NewTerminalStream initializes a logical terminal stream bound to daemon instance.
func NewTerminalStream(streamID, sessionID, peerID, instance string, now uint64) *TerminalStream {
	return &TerminalStream{
		StreamID:      streamID,
		SessionID:     sessionID,
		PeerID:        peerID,
		Instance:      instance,
		legs:          map[string]termLeg{},
		details:       map[uint64]TermFrameStatus{},
		inputPending:  map[uint64]termQueued{},
		outputPending: map[uint64]termQueued{},
		renderedIDs:   map[uint64]termOutputIdentity{},
		inputCache:    map[uint64]termInputCacheItem{},
		lastACK:       now,
	}
}

// AttachLeg binds or replaces a physical leg (e.g. "relay" or "direct") with strictly increasing generation.
func (s *TerminalStream) AttachLeg(path, legID, instance string, gen uint64) error {
	if s.Stopped || instance != s.Instance || path == "" || gen == 0 {
		return ErrTermAttachBinding
	}
	if cur, ok := s.legs[path]; ok && gen <= cur.gen {
		return ErrTermAttachBinding
	}
	s.legs[path] = termLeg{legID: legID, gen: gen}
	return nil
}

// CloseLeg detaches path only if its generation matches; stale callbacks from replaced legs are ignored.
// Returns true if no legs remain and the stream enters network recovery.
func (s *TerminalStream) CloseLeg(path string, gen uint64) bool {
	cur, ok := s.legs[path]
	if !ok || cur.gen != gen {
		return false
	}
	delete(s.legs, path)
	if len(s.legs) == 0 && !s.Stopped {
		s.NetworkRecovery = true
		return true
	}
	return false
}

// HasLeg reports whether path currently has an attached leg.
func (s *TerminalStream) HasLeg(path string) bool {
	_, ok := s.legs[path]
	return ok
}

// ActiveLegCount returns how many physical legs are currently attached.
func (s *TerminalStream) ActiveLegCount() int { return len(s.legs) }

// ClientOutputAck returns the highest output sequence confirmed by the client.
func (s *TerminalStream) ClientOutputAck() uint64 { return s.clientAckOutput }

// Stop marks the stream as stopped for retirement on normal close or timeout
// and releases output replay and pending frame buffers that are never needed
// by retired InputStatus/Barrier queries.
func (s *TerminalStream) Stop(now uint64) {
	s.Stopped = true
	if s.RetiredAt == 0 {
		s.RetiredAt = now
	}
	clear(s.replay)
	s.replay = nil
	s.replayBytes = 0
	clear(s.inputPending)
	s.inputPendBytes = 0
	clear(s.outputPending)
	s.outputPendBytes = 0
	s.renderReady = nil
	s.inflight = nil
	s.waitingQueries = nil
	s.waitingBarriers = nil
}

// LegGen returns the active generation for path, or 0 if detached.
func (s *TerminalStream) LegGen(path string) uint64 {
	return s.legs[path].gen
}

// LegID returns the active leg ID for path, or "" if detached.
func (s *TerminalStream) LegID(path string) string {
	return s.legs[path].legID
}

// Processed returns the highest contiguous processed input sequence number.
func (s *TerminalStream) Processed() uint64 { return s.processed }

// InputSuccess returns the highest contiguous successfully injected Input sequence number.
func (s *TerminalStream) InputSuccess() uint64 { return s.inputSuccess }

// FailedInputSeq returns the fail-stop input sequence number, or 0 if no Input fail-stop occurred.
func (s *TerminalStream) FailedInputSeq() uint64 { return s.failedInputSeq }

// Rendered returns the highest contiguous rendered output sequence number (client side).
func (s *TerminalStream) Rendered() uint64 { return s.rendered }

// InflightSeq returns the currently executing input sequence number, or 0 if none.
func (s *TerminalStream) InflightSeq() uint64 {
	if s.inflight == nil {
		return 0
	}
	return s.inflight.Seq
}

// InputCacheLen returns the number of unacknowledged cached client inputs.
func (s *TerminalStream) InputCacheLen() int { return len(s.inputCache) }

// HasCachedInput reports whether seq is currently retained in the client input cache.
func (s *TerminalStream) HasCachedInput(seq uint64) bool {
	_, ok := s.inputCache[seq]
	return ok
}

// InputCacheBytes returns the retained client input cache bytes.
func (s *TerminalStream) InputCacheBytes() int { return s.inputCacheBytes }

// ReplayLen returns the number of frames in the daemon output replay buffer.
func (s *TerminalStream) ReplayLen() int { return len(s.replay) }

// ReplayBytes returns the bytes held in the daemon output replay buffer.
func (s *TerminalStream) ReplayBytes() int { return s.replayBytes }

// OutputGapDue returns the current output gap deadline (0 if no missing output gap).
func (s *TerminalStream) OutputGapDue() uint64 { return s.outputGapDue }

// InputGapDue returns the current input gap deadline (0 if no missing input gap).
func (s *TerminalStream) InputGapDue() uint64 { return s.inputGapDue }

// makeRoomForPending ensures pending can admit a frame with seq and rawBytes
// within frame, byte, and optional identity caps. When full, it atomically evicts
// highest-seq pending frames strictly greater than seq (excluding protectSeq) only
// if doing so frees enough space; otherwise pending is left unchanged.
func (s *TerminalStream) makeRoomForPending(
	pending map[uint64]termQueued,
	pendBytes *int,
	seq uint64,
	rawBytes int,
	protectSeq uint64,
	maxFrames int,
	maxBytes int,
	extraIdentities int,
	maxIdentities int,
) bool {
	fits := func(nFrames, nBytes int) bool {
		if nFrames >= maxFrames {
			return false
		}
		if rawBytes > maxBytes-nBytes {
			return false
		}
		if maxIdentities > 0 && nFrames+extraIdentities >= maxIdentities {
			return false
		}
		return true
	}
	if fits(len(pending), *pendBytes) {
		return true
	}
	if rawBytes > maxBytes {
		return false
	}
	var higher []uint64
	for k := range pending {
		if k > seq && k != protectSeq {
			higher = append(higher, k)
		}
	}
	if len(higher) == 0 {
		return false
	}
	for i := 1; i < len(higher); i++ {
		for j := i; j > 0 && higher[j] > higher[j-1]; j-- {
			higher[j], higher[j-1] = higher[j-1], higher[j]
		}
	}
	simFrames := len(pending)
	simBytes := *pendBytes
	evictCount := 0
	for _, k := range higher {
		simFrames--
		simBytes -= pending[k].frame.RawBytes
		evictCount++
		if fits(simFrames, simBytes) {
			for i := 0; i < evictCount; i++ {
				ek := higher[i]
				*pendBytes -= pending[ek].frame.RawBytes
				delete(pending, ek)
			}
			return true
		}
	}
	return false
}

// Advance ticks gap deadlines, input cache age, ACK batch interval, output replay pruning, and rendered identity expiry.
// Returns emitACK=true if a pending ACK batch is now due.
func (s *TerminalStream) Advance(now uint64) (emitACK bool) {
	for _, q := range s.inputPending {
		if q.frame.DeadlineMs > 0 && now >= q.frame.DeadlineMs {
			s.NetworkRecovery = true
		}
	}
	for _, q := range s.outputPending {
		if q.frame.DeadlineMs > 0 && now >= q.frame.DeadlineMs {
			s.NetworkRecovery = true
		}
	}
	if !s.Stopped && s.inputGapDue != 0 && now >= s.inputGapDue {
		s.NetworkRecovery = true
	}
	if !s.Stopped && s.outputGapDue != 0 && now >= s.outputGapDue {
		s.NetworkRecovery = true
	}
	for _, item := range s.inputCache {
		if !item.frame.IsInput {
			continue
		}
		if (now >= item.cachedAt && now-item.cachedAt >= TermInputCacheMaxMs) || (item.frame.DeadlineMs > 0 && now >= item.frame.DeadlineMs) {
			s.Paused = true
		}
	}
	if s.dirtyACK > 0 && now >= s.lastACK && now-s.lastACK >= TermAckIntervalMs {
		s.dirtyACK = 0
		s.lastACK = now
		emitACK = true
	}
	s.pruneReplay(now)
	s.pruneOutputIdentities(now)
	return emitACK
}

// NextDue returns the earliest timestamp at which Advance has timed work.
func (s *TerminalStream) NextDue() (uint64, bool) {
	var due uint64
	ok := false
	add := func(t uint64) {
		if t == 0 {
			return
		}
		if !ok || t < due {
			due, ok = t, true
		}
	}
	if !s.Stopped {
		add(s.inputGapDue)
		add(s.outputGapDue)
	}
	if s.dirtyACK > 0 {
		add(s.lastACK + TermAckIntervalMs)
	}
	if !s.Paused {
		for _, item := range s.inputCache {
			if !item.frame.IsInput {
				continue
			}
			add(item.cachedAt + TermInputCacheMaxMs)
			add(item.frame.DeadlineMs)
		}
	}
	return due, ok
}

// TerminalRegistry enforces the daemon process-level budget: max 16 active + 16 retired streams (30s retention).
type TerminalRegistry struct {
	maxActive  int
	maxRetired int
	active     map[string]*TerminalStream
	retired    map[string]*TerminalStream
}

// NewTerminalRegistry creates a daemon-sized TerminalRegistry (16 active, 16 retired).
func NewTerminalRegistry(maxActive, maxRetired int) *TerminalRegistry {
	if maxActive <= 0 {
		maxActive = TermMaxActiveStreams
	}
	if maxRetired <= 0 {
		maxRetired = TermMaxRetiredStreams
	}
	return &TerminalRegistry{
		maxActive:  maxActive,
		maxRetired: maxRetired,
		active:     map[string]*TerminalStream{},
		retired:    map[string]*TerminalStream{},
	}
}

// Add registers a new active stream; returns ErrTermRegistryFull if at cap or stream ID already used.
func (r *TerminalRegistry) Add(s *TerminalStream) error {
	if s == nil || s.StreamID == "" {
		return ErrTermAttachBinding
	}
	if _, dupA := r.active[s.StreamID]; dupA {
		return ErrTermAttachBinding
	}
	if _, dupR := r.retired[s.StreamID]; dupR {
		return ErrTermAttachBinding
	}
	if len(r.active) >= r.maxActive {
		return ErrTermRegistryFull
	}
	r.active[s.StreamID] = s
	return nil
}

// GetActive returns an active stream by ID.
func (r *TerminalRegistry) GetActive(id string) *TerminalStream { return r.active[id] }

// GetQueryable returns an active or retired stream by ID (for InputStatus queries).
func (r *TerminalRegistry) GetQueryable(id string) *TerminalStream {
	if s := r.active[id]; s != nil {
		return s
	}
	return r.retired[id]
}

// Retire moves a stopped stream into the 30s retired query table.
// If the retired table is already at maxRetired, the oldest retired stream is evicted
// so active stream slots are always reclaimed on stream exit (H3).
func (r *TerminalRegistry) Retire(id string, now uint64) error {
	r.Prune(now)
	s := r.active[id]
	if s == nil {
		return nil
	}
	if !s.Stopped {
		return ErrTermNotStopped
	}
	if len(r.retired) >= r.maxRetired {
		var oldestID string
		var oldestAt uint64
		first := true
		for rid, rs := range r.retired {
			if first || rs.RetiredAt < oldestAt {
				oldestID = rid
				oldestAt = rs.RetiredAt
				first = false
			}
		}
		if !first {
			delete(r.retired, oldestID)
		}
	}
	if s.RetiredAt == 0 {
		s.RetiredAt = now
	}
	delete(r.active, id)
	r.retired[id] = s
	return nil
}

// ForceRetire stops an active stream (for normal/error exit without Barrier) and moves it to retired.
func (r *TerminalRegistry) ForceRetire(id string, now uint64) {
	s := r.active[id]
	if s == nil {
		return
	}
	s.Stop(now)
	_ = r.Retire(id, now)
}

// Prune removes retired streams whose 30s query retention has elapsed.
func (r *TerminalRegistry) Prune(now uint64) {
	for id, s := range r.retired {
		if now >= s.RetiredAt && now-s.RetiredAt >= TermRetiredRetainMs {
			delete(r.retired, id)
		}
	}
}

// ActiveCount returns the number of active streams.
func (r *TerminalRegistry) ActiveCount() int { return len(r.active) }

// RetiredCount returns the number of retired queryable streams.
func (r *TerminalRegistry) RetiredCount() int { return len(r.retired) }

// FlowStateToken computes the immutable SHA-256 snapshot token over the canonical FlowState encoding.
func FlowStateToken(fs TermFlowState) [32]byte {
	return sha256.Sum256(EncodeFlowState(fs))
}

// VerifySnapshotToken checks that token equals FlowStateToken(fs).
func VerifySnapshotToken(fs TermFlowState, token []byte) bool {
	if len(token) != 32 {
		return false
	}
	want := FlowStateToken(fs)
	return bytes.Equal(want[:], token)
}
