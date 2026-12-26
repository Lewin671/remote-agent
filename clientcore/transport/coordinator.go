package transport

import (
	"slices"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/entropy"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/peerwire"
)

const (
	maxPendingSignalsTotal   = 64
	maxPendingSignalsPerPeer = 8
	lateStatsSampleLeadMs    = 1500
	failedStatsTimeoutMs     = 300
	// CoordEntropyRefillBytes is the chunk requested from the shell's OS CSPRNG.
	CoordEntropyRefillBytes = entropy.RefillBytes
	// CoordEntropyLowWater triggers proactive background refill before exhaustion.
	CoordEntropyLowWater = entropy.LowWaterBytes
	coordEntropyMaxBytes = entropy.MaxBytes
	// MemberKindMachine matches DeviceKind.DEVICE_KIND_MACHINE (1) in security heads.
	MemberKindMachine uint32 = 1
	// MemberKindClient matches DeviceKind.DEVICE_KIND_CLIENT (2) in security heads.
	MemberKindClient   uint32 = 2
	defaultTicketTTLMs int64  = 120_000
	ticketPruneGraceMs int64  = 60_000
)

// CoordConfig initializes a transport Coordinator.
type CoordConfig struct {
	Supported       bool
	Account         string
	ProtocolVersion uint64
	ConfiguredStun  string
	Entropy         *entropy.Pool
}

// CoordMember describes one device member in the verified directory.
type CoordMember struct {
	ID    string
	EdPub [32]byte
	XPub  [32]byte
	Self  bool
	Kind  uint32
}

func (m CoordMember) isMachine() bool {
	return !m.Self && m.Kind == MemberKindMachine
}

// CoordSecuritySnapshot is the verified member/lease/codec snapshot supplied by the shell.
type CoordSecuritySnapshot struct {
	Member        bool
	Account       string
	Domain        [32]byte
	Head          string
	HeadHash      [32]byte
	Epoch         uint64
	StartedAt     int64
	LeaseNotAfter int64
	SelfID        string
	SelfEdPub     [32]byte
	SelfXPub      [32]byte
	PeerPSK       []byte
	Members       []CoordMember
}

// CoordEffect is an action emitted by Coordinator for clientcore/sync or the shell.
type CoordEffect interface{ coordEffect() }

type (
	// CoordNeedEntropy asks the shell for fresh OS CSPRNG random bytes.
	CoordNeedEntropy struct{ MinRandomBytes int }
	// CoordKeySign asks the shell to Ed25519-sign Message using its local device key.
	CoordKeySign struct {
		OpID    uint64
		Message []byte
	}
	// CoordKeyAgree asks the shell to compute X25519(self_x, PeerXPub).
	CoordKeyAgree struct {
		OpID     uint64
		PeerID   string
		PeerXPub [32]byte
	}
	// CoordAuthorize asks the shell to perform a security sync.
	CoordAuthorize struct{}
	// CoordPersistEnabled asks the shell to persist a machine direct-path preference.
	CoordPersistEnabled struct {
		MachineID string
		Enabled   bool
	}
	// CoordRetryNowResult answers RetryNow.
	CoordRetryNowResult struct {
		MachineID string
		Started   bool
	}
	// CoordSignalSend sends a sealed DirectedPeerFrame over the main WS stream.
	CoordSignalSend struct {
		ToDevice   []byte
		FrameClass uint32
		FrameID    []byte
		Sealed     []byte
		DeadlineMs int64
		Critical   bool
	}
	// CoordPcCreate asks the shell executor to create a PeerConnection and DataChannels.
	CoordPcCreate struct {
		RoundID    RoundID
		MachineID  string
		PCID       uint64
		Use        Use
		Generation uint64
		STUN       []string
	}
	// CoordPcDescribe asks the shell executor to create & set local SDP offer or answer.
	CoordPcDescribe struct {
		PCID       uint64
		Offer      bool
		ICERestart bool
	}
	// CoordPcSetRemote asks the shell executor to apply remote SDP offer or answer.
	CoordPcSetRemote struct {
		PCID  uint64
		SDP   []byte
		Offer bool
	}
	// CoordPcAddCandidates asks the shell executor to add remote ICE candidates or end-of-candidates.
	CoordPcAddCandidates struct {
		PCID       uint64
		Candidates []peerwire.Candidate
		End        bool
	}
	// CoordPcConfirm marks a PeerConnection verified for business traffic and delivers queued reads.
	CoordPcConfirm struct {
		PCID      uint64
		MachineID string
		Use       Use
	}
	// CoordPcClose asks the shell executor to close a PeerConnection.
	CoordPcClose struct {
		PCID   uint64
		Reason string
	}
	// CoordDcReadStats asks the shell executor to read WebRTC getStats once.
	CoordDcReadStats struct {
		PCID    uint64
		RoundID RoundID
		Use     Use
	}
	// CoordPcSendProbe asks the shell executor to transmit a 17-byte liveness probe on PCID's probe channel.
	CoordPcSendProbe struct {
		PCID uint64
		Raw  []byte
	}
	// CoordChanged notifies sync that direct status or diagnostics changed.
	CoordChanged struct{}
)

func (CoordNeedEntropy) coordEffect() {}

func (CoordKeySign) coordEffect() {}

func (CoordKeyAgree) coordEffect() {}

func (CoordAuthorize) coordEffect() {}

func (CoordPersistEnabled) coordEffect() {}

func (CoordRetryNowResult) coordEffect() {}

func (CoordSignalSend) coordEffect() {}

func (CoordPcCreate) coordEffect() {}

func (CoordPcDescribe) coordEffect() {}

func (CoordPcSetRemote) coordEffect() {}

func (CoordPcAddCandidates) coordEffect() {}

func (CoordPcConfirm) coordEffect() {}

func (CoordPcClose) coordEffect() {}

func (CoordDcReadStats) coordEffect() {}

func (CoordPcSendProbe) coordEffect() {}

func (CoordChanged) coordEffect() {}

// RouteDecision describes how an attempt for a command/transfer should be routed.
type RouteDecision struct {
	UseDirect bool
	PCID      uint64
	TicketID  uint64
	TimeoutMs int64
}

type dhKey struct {
	peerID string
	xPub   [32]byte
}

type agreeOp struct {
	peerID   string
	xPub     [32]byte
	selfXPub [32]byte
}

type signOp struct {
	roundID RoundID
	sessOp  uint64
}

type pendingRoundStart struct {
	round      RoundID
	machine    string
	deadlineAt int64
	xPub       [32]byte
}

type pendingInboundSignal struct {
	source   string
	xPub     [32]byte
	raw      []byte
	deadline int64
}

type pcBinding struct {
	roundID          RoundID
	localID          uint64
	use              Use
	confirmed        bool
	closedNotified   bool
	statsInFlight    bool
	closingOnFailure bool
	failCloseAt      int64
	lastConnState    string
	lastIceState     string
	probe            linkcore.ProbeTracker
	probeSamples     []ProbeSample
	dcRxFrames       int64
	dcRxBytes        int64
	hasLastRx        bool
	lastRxAt         int64
}

func (b *pcBinding) probeStats(now int64) ProbeStats {
	st := b.probe.Stats()
	var lastEchoAgo int64
	if st.HasLastEcho {
		lastEchoAgo = max(0, now-st.LastEchoAt)
	}
	return ProbeStats{
		Sent:          st.Sent,
		Echoed:        st.Echoed,
		EchoMaxMs:     st.EchoMaxMs,
		Late:          st.Late,
		LateMaxMs:     st.LateMaxMs,
		Unmatched:     st.Unmatched,
		Lost:          st.Lost,
		Missed:        st.Missed,
		HasLastEcho:   st.HasLastEcho,
		LastEchoAgoMs: lastEchoAgo,
	}
}

func (b *pcBinding) rxStats(now int64) DCRxStats {
	var lastRxAgo int64
	if b.hasLastRx {
		lastRxAgo = max(0, now-b.lastRxAt)
	}
	return DCRxStats{
		Frames:      b.dcRxFrames,
		Bytes:       b.dcRxBytes,
		HasLastRx:   b.hasLastRx,
		LastRxAgoMs: lastRxAgo,
	}
}

func (b *pcBinding) inferCloseCause(reason string, fallback CloseCause) CloseCause {
	if cause := ParseCloseCause(reason); cause != CloseNone {
		return cause
	}
	if b.lastConnState == "failed" || b.lastIceState == "failed" {
		return ClosePCFailed
	}
	if b.lastConnState == "disconnected" || b.lastIceState == "disconnected" {
		return ClosePCDisconnected
	}
	return fallback
}

func (b *pcBinding) recordProbeSample(now int64, rttMs float64) {
	if rttMs < 0 {
		rttMs = 0
	}
	kept := b.probeSamples[:0]
	for _, s := range b.probeSamples {
		if now-s.AtMs <= DirectProbeWindowMs {
			kept = append(kept, s)
		}
	}
	kept = append(kept, ProbeSample{AtMs: now, RttMs: rttMs})
	if len(kept) > DirectProbeKeepSamples {
		kept = append([]ProbeSample(nil), kept[len(kept)-DirectProbeKeepSamples:]...)
	}
	b.probeSamples = kept
}

type coordRound struct {
	id             RoundID
	machine        string
	head           string
	conn           []byte
	peer           peerwire.Public
	shared         []byte
	curNow         int64
	session        *linkcore.Session
	sentFrames     map[string]struct{}
	sentFrameRing  []string
	sentFrameHead  int
	prevMarks      [2][5]bool
	localToGlobal  map[uint64]uint64
	globalPC       [3]uint64 // indexed by UseRead (1), UseBulk (2)
	dcOpen         [3]bool
	confirmed      [3]bool
	srflxSeen      bool
	anyPC          bool
	sampledLate    [3]bool
	everReady      bool
	roundUnsupp    bool
	useUnsupp      [3]bool
	attemptedUse   [3]bool
	wantClientCaps bool
	clientCapsSent bool
	bootNotified   bool
	deadlineTicked bool
	ended          bool
}

func (r *coordRound) recordSentFrame(id string) {
	if _, exists := r.sentFrames[id]; exists {
		return
	}
	const maxSentFrames = 256
	if len(r.sentFrameRing) < maxSentFrames {
		r.sentFrameRing = append(r.sentFrameRing, id)
	} else {
		delete(r.sentFrames, r.sentFrameRing[r.sentFrameHead])
		r.sentFrameRing[r.sentFrameHead] = id
		r.sentFrameHead = (r.sentFrameHead + 1) % maxSentFrames
	}
	r.sentFrames[id] = struct{}{}
}

type trackedTicket struct {
	ticket     Ticket
	useDirect  bool
	pcID       uint64
	deadlineMs int64
}

// coordEntropyReader adapts the shared *entropy.Pool to linkcore.Session's io.Reader,
// mapping entropy.ErrNeedEntropy to linkcore.ErrNeedEntropy.
type coordEntropyReader struct {
	pool *entropy.Pool
}

func (r coordEntropyReader) Read(dst []byte) (int, error) {
	n, err := r.pool.Read(dst)
	if err != nil {
		return n, linkcore.ErrNeedEntropy
	}
	return n, nil
}

// Coordinator bridges the client transport Engine with shared/linkcore.Session,
// shared/peerwire.Codec, OS CSPRNG entropy pool, control messages, and terminal
// stream reopen budgets.
type Coordinator struct {
	cfg         CoordConfig
	stunServers []string
	relayStun   []string
	engine      *Engine
	randPool    *entropy.Pool

	pendingEngineUnits int
	entropyAsked       bool
	hasInstance        bool
	instance           []byte // 16 bytes
	boot               []byte // 32 bytes
	mainOnline         bool
	foreground         bool
	snap               CoordSecuritySnapshot
	hasSnap            bool
	members            map[string]CoordMember
	codec              *peerwire.Codec
	selfPub            peerwire.Public

	dhCache       map[dhKey][]byte
	agreeInFlight map[dhKey]uint64
	agreeOps      map[uint64]agreeOp
	nextAgreeOp   uint64

	signOps        map[uint64]signOp
	nextSignOp     uint64
	nextPCID       uint64
	pcs            map[uint64]*pcBinding
	rounds         map[RoundID]*coordRound
	roundsByConn   map[string]RoundID
	pendingStarts  map[RoundID]*pendingRoundStart
	pendingSignals []*pendingInboundSignal

	hasEngineTick bool
	engineTickAt  int64

	tickets      map[uint64]trackedTicket
	nextTicketID uint64

	termStreams      map[string]*clientTermStream
	earlyOutputs     map[string][]earlyTermOutput
	earlyOutputBytes int

	out []CoordEffect
}

// NewCoordinator constructs a Coordinator wrapped around transport.Engine.
func NewCoordinator(cfg CoordConfig) *Coordinator {
	pool := cfg.Entropy
	if pool == nil {
		pool = &entropy.Pool{}
	}
	return &Coordinator{
		cfg:           cfg,
		randPool:      pool,
		stunServers:   StunServers(nil, cfg.ConfiguredStun),
		engine:        NewEngine(cfg.Supported),
		foreground:    true,
		members:       map[string]CoordMember{},
		dhCache:       map[dhKey][]byte{},
		agreeInFlight: map[dhKey]uint64{},
		agreeOps:      map[uint64]agreeOp{},
		signOps:       map[uint64]signOp{},
		pcs:           map[uint64]*pcBinding{},
		rounds:        map[RoundID]*coordRound{},
		roundsByConn:  map[string]RoundID{},
		pendingStarts: map[RoundID]*pendingRoundStart{},
		tickets:       map[uint64]trackedTicket{},
	}
}

func (c *Coordinator) emit(e CoordEffect) { c.out = append(c.out, e) }

func (c *Coordinator) take() []CoordEffect {
	out := c.out
	c.out = nil
	return out
}

// CoordinatorCounters snapshots monotonic shell-visible ID counters so in-place
// account exit resets preserve high-water marks across account transitions.
type CoordinatorCounters struct {
	NextAgreeOp  uint64
	NextSignOp   uint64
	NextPCID     uint64
	NextTicketID uint64
	NextRound    RoundID
}

// Counters returns the current monotonic high-water marks owned by Coordinator and its Engine.
func (c *Coordinator) Counters() CoordinatorCounters {
	if c == nil {
		return CoordinatorCounters{}
	}
	var nextRound RoundID
	if c.engine != nil {
		nextRound = c.engine.LastRound()
	}
	return CoordinatorCounters{
		NextAgreeOp:  c.nextAgreeOp,
		NextSignOp:   c.nextSignOp,
		NextPCID:     c.nextPCID,
		NextTicketID: c.nextTicketID,
		NextRound:    nextRound,
	}
}

// SetCounters seeds monotonic high-water marks above an exited account's allocated IDs.
func (c *Coordinator) SetCounters(v CoordinatorCounters) {
	if c == nil {
		return
	}
	if v.NextAgreeOp > c.nextAgreeOp {
		c.nextAgreeOp = v.NextAgreeOp
	}
	if v.NextSignOp > c.nextSignOp {
		c.nextSignOp = v.NextSignOp
	}
	if v.NextPCID > c.nextPCID {
		c.nextPCID = v.NextPCID
	}
	if v.NextTicketID > c.nextTicketID {
		c.nextTicketID = v.NextTicketID
	}
	if c.engine != nil {
		c.engine.SetLastRound(v.NextRound)
	}
}

// Engine exposes the underlying Engine for testing and status inspection.
func (c *Coordinator) Engine() *Engine { return c.engine }

// HasInstance reports whether initial instance/boot keys have been drawn from OS entropy.
func (c *Coordinator) HasInstance() bool { return c.hasInstance }

// EntropyAvailable returns the number of buffered OS random bytes currently available.
func (c *Coordinator) EntropyAvailable() int { return c.randPool.Avail() }

// SetRelayStun records the STUN list the relay advertised in Ready; it applies
// to rounds started afterwards unless the shell configured an override.
func (c *Coordinator) SetRelayStun(now int64, urls []string) []CoordEffect {
	c.relayStun = slices.Clone(urls)
	if newStun := StunServers(c.relayStun, c.cfg.ConfiguredStun); !slices.Equal(newStun, c.stunServers) {
		c.stunServers = newStun
		c.emit(CoordChanged{})
	}
	return c.take()
}

// Configure updates static transport config (such as the STUN override or support flag).
func (c *Coordinator) Configure(now int64, cfg CoordConfig) []CoordEffect {
	newStun := StunServers(c.relayStun, cfg.ConfiguredStun)
	changed := cfg.Supported != c.cfg.Supported || cfg.Account != c.cfg.Account || cfg.ProtocolVersion != c.cfg.ProtocolVersion || !slices.Equal(newStun, c.stunServers)
	c.cfg = cfg
	c.stunServers = newStun
	if changed {
		c.handleEngine(now, SetSupported{Supported: cfg.Supported})
		c.rebuildCodec()
		c.emit(CoordChanged{})
	}
	if cfg.Supported {
		c.maybeLowWater()
	}
	return c.take()
}

// SetLifecycle forwards foreground/background state changes.
func (c *Coordinator) SetLifecycle(now int64, foreground bool) []CoordEffect {
	c.foreground = foreground
	c.handleEngine(now, Lifecycle{Foreground: foreground})
	return c.take()
}

// SetMainLeg forwards main WebSocket stream readiness.
func (c *Coordinator) SetMainLeg(now int64, ready bool) []CoordEffect {
	c.mainOnline = ready
	c.handleEngine(now, MainLeg{Ready: ready})
	return c.take()
}

// SetNetworkChanged forwards network transitions.
func (c *Coordinator) SetNetworkChanged(now int64) []CoordEffect {
	c.handleEngine(now, NetworkChanged{})
	return c.take()
}

// LoadPreferences sets stored direct-path per-machine switches.
func (c *Coordinator) LoadPreferences(now int64, prefs map[string]bool) []CoordEffect {
	c.handleEngine(now, PreferencesLoaded{Enabled: prefs})
	return c.take()
}

// SetEnabled sets a computer's direct-path switch.
func (c *Coordinator) SetEnabled(now int64, machineID string, enabled bool) []CoordEffect {
	c.handleEngine(now, SetEnabled{Machine: machineID, Enabled: enabled})
	return c.take()
}

// RetryNow attempts to immediately start a direct round for machineID.
func (c *Coordinator) RetryNow(now int64, machineID string) []CoordEffect {
	c.handleEngine(now, RetryNow{Machine: machineID})
	return c.take()
}

// SetWatched forwards per-machine watched session IDs (Control 15).
func (c *Coordinator) SetWatched(now int64, sessions map[string][]string) []CoordEffect {
	c.handleEngine(now, SetWatched{Sessions: sessions})
	return c.take()
}

// RefreshDiagnostics triggers WebRTC stats reads for active rounds of machineID.
func (c *Coordinator) RefreshDiagnostics(now int64, machineID string) []CoordEffect {
	c.handleEngine(now, RefreshDiagnostics{Machine: machineID})
	return c.take()
}

// OnEngineTimer runs when TIMER_KIND_DIRECT_ENGINE fires.
func (c *Coordinator) OnEngineTimer(now int64) []CoordEffect {
	c.hasEngineTick = false
	c.PruneTickets(now)
	c.handleEngine(now, Tick{})
	return c.take()
}

// OnSessionTimer runs when TIMER_KIND_DIRECT_SESSION fires.
func (c *Coordinator) OnSessionTimer(now int64) []CoordEffect {
	c.prunePendingSignals(now)
	c.PruneTickets(now)
	if len(c.pendingStarts) > 0 {
		startIDs := make([]RoundID, 0, len(c.pendingStarts))
		for id := range c.pendingStarts {
			startIDs = append(startIDs, id)
		}
		slices.Sort(startIDs)
		for _, id := range startIDs {
			if ps := c.pendingStarts[id]; now >= ps.deadlineAt {
				delete(c.pendingStarts, id)
				c.handleEngine(now, RoundEnded{Round: id, TimedOut: true})
			}
		}
	}
	ids := c.sortedRoundIDs()
	for _, id := range ids {
		r := c.rounds[id]
		if r == nil {
			continue
		}
		if !r.session.View().Retired && uint64(now)+lateStatsSampleLeadMs >= r.session.Deadline() {
			for _, u := range []Use{UseRead, UseBulk} {
				if !r.sampledLate[u] && !r.confirmed[u] {
					r.sampledLate[u] = true
					if r.globalPC[u] != 0 {
						c.handleEngine(now, DiagSampleWanted{Round: r.id, Use: u})
					}
				}
			}
		}
		if now >= int64(r.session.Deadline()) {
			r.deadlineTicked = true
		}
		if err := c.stepSession(now, r, linkcore.Tick{}); err != nil {
			continue
		}
	}
	c.stepFailedPcClosers(now)
	c.stepProbeTrackers(now)
	c.stepClientTerminals(now)
	return c.take()
}

// OnPcCreated answers CoordPcCreate.
func (c *Coordinator) OnPcCreated(now int64, pcID uint64, ok bool) []CoordEffect {
	b, r := c.lookupPC(pcID)
	if b == nil {
		return nil
	}
	if ok {
		c.handleEngine(now, DiagAttempt{Round: r.id, Use: b.use})
	}
	_ = c.stepSession(now, r, linkcore.PCCreated{ID: b.localID, OK: ok})
	if !ok {
		c.handleEngine(now, DiagBlocked{Round: r.id, Use: b.use})
		delete(r.localToGlobal, b.localID)
		if r.globalPC[b.use] == pcID {
			r.globalPC[b.use] = 0
		}
		delete(c.pcs, pcID)
	}
	return c.take()
}

// OnPcDescription answers CoordPcDescribe.
func (c *Coordinator) OnPcDescription(now int64, pcID uint64, sdp []byte, ok bool) []CoordEffect {
	b, r := c.lookupPC(pcID)
	if b == nil {
		return nil
	}
	if !ok {
		c.handleEngine(now, DiagReject{Round: r.id, Use: b.use, Kind: "browser", Reason: "describe"})
	}
	_ = c.stepSession(now, r, linkcore.PCDescribed{ID: b.localID, SDP: sdp, OK: ok})
	return c.take()
}

// OnPcRemoteSet answers CoordPcSetRemote.
func (c *Coordinator) OnPcRemoteSet(now int64, pcID uint64, ok bool, errReason string) []CoordEffect {
	b, r := c.lookupPC(pcID)
	if b == nil {
		return nil
	}
	if !ok {
		c.handleEngine(now, DiagReject{Round: r.id, Use: b.use, Kind: "browser", Reason: nonEmpty(errReason, "remote_sdp")})
	}
	_ = c.stepSession(now, r, linkcore.PCRemoteSet{ID: b.localID, OK: ok})
	return c.take()
}

// OnPcCandidatesAdded answers CoordPcAddCandidates.
func (c *Coordinator) OnPcCandidatesAdded(now int64, pcID uint64, ok bool, errReason string) []CoordEffect {
	b, r := c.lookupPC(pcID)
	if b == nil {
		return nil
	}
	if !ok {
		c.handleEngine(now, DiagReject{Round: r.id, Use: b.use, Kind: "browser", Reason: nonEmpty(errReason, "candidate")})
	}
	_ = c.stepSession(now, r, linkcore.PCCandidatesAdded{ID: b.localID, OK: ok})
	return c.take()
}

// OnPcLocalCandidate reports a gathered local ICE candidate or gathering end.
func (c *Coordinator) OnPcLocalCandidate(now int64, pcID uint64, candidate string, end bool) []CoordEffect {
	b, r := c.lookupPC(pcID)
	if b == nil {
		return nil
	}
	if !end && candidate != "" {
		if strings.Contains(candidate, " typ srflx") {
			r.srflxSeen = true
		}
		c.handleEngine(now, DiagCandidate{Round: r.id, Use: b.use, Remote: false, Line: candidate})
	}
	_ = c.stepSession(now, r, linkcore.PCLocalCandidate{
		ID:        b.localID,
		Candidate: []byte(candidate),
		End:       end,
		Valid:     !r.ended && c.engine.SignalAuthorized(now, r.id),
	})
	return c.take()
}

// OnPcState updates ICE/Gather/Conn/DTLS/SCTP states and transitions linkcore PCState.
func (c *Coordinator) OnPcState(now int64, pcID uint64, kind StateKind, value string) []CoordEffect {
	b, r := c.lookupPC(pcID)
	if b == nil {
		return nil
	}
	if kind == StateConn {
		b.lastConnState = value
	} else if kind == StateICE {
		b.lastIceState = value
	}
	c.handleEngine(now, DiagState{Round: r.id, Use: b.use, Kind: kind, Value: value})
	if kind == StateConn && (value == "connected" || value == "failed" || value == "disconnected") ||
		kind == StateICE && (value == "connected" || value == "completed" || value == "failed") {
		c.handleEngine(now, DiagSampleWanted{Round: r.id, Use: b.use})
	}
	if kind == StateConn {
		switch value {
		case "connected":
			_ = c.stepSession(now, r, linkcore.PCStateChanged{
				ID:    b.localID,
				State: linkcore.PCConnected,
				Valid: !r.ended && c.engine.SignalAuthorized(now, r.id),
			})
		case "disconnected":
			// A confirmed PC is never closed or reset on disconnected: ICE may
			// self-heal. During setup the session keeps its restart policy.
			if !b.confirmed {
				_ = c.stepSession(now, r, linkcore.PCStateChanged{
					ID:    b.localID,
					State: linkcore.PCDisconnected,
					Valid: !r.ended && c.engine.SignalAuthorized(now, r.id),
				})
			}
		case "failed":
			if !b.closingOnFailure {
				b.closingOnFailure = true
				b.failCloseAt = now + failedStatsTimeoutMs
				c.requestPcStats(pcID, b, r)
				if b.confirmed {
					c.emit(CoordChanged{})
				}
			}
		default:
			_ = c.stepSession(now, r, linkcore.PCStateChanged{
				ID:    b.localID,
				State: linkcore.PCOther,
				Valid: !r.ended && c.engine.SignalAuthorized(now, r.id),
			})
		}
	}
	return c.take()
}

// OnPcStunError records an ICE server error without exposing raw IP/credentials outside diag classification.
func (c *Coordinator) OnPcStunError(now int64, pcID uint64, code int, address string) []CoordEffect {
	b, r := c.lookupPC(pcID)
	if b == nil {
		return nil
	}
	c.handleEngine(now, DiagStunError{Round: r.id, Use: b.use, Code: code, Address: address})
	return c.take()
}

// OnDcState reports DataChannel open/closed state for pcID.
func (c *Coordinator) OnDcState(now int64, pcID uint64, open bool) []CoordEffect {
	b, r := c.lookupPC(pcID)
	if b == nil {
		return nil
	}
	val := "closed"
	if open {
		val = "open"
	}
	c.handleEngine(now, DiagState{Round: r.id, Use: b.use, Kind: StateDC, Value: val})
	r.dcOpen[b.use] = open
	if !open {
		c.handleEngine(now, DiagPathEnd{
			Round:  r.id,
			Use:    b.use,
			Cause:  b.inferCloseCause("", CloseDCClosed),
			Probes: b.probeStats(now),
			Rx:     b.rxStats(now),
		})
		b.probe.Reset()
		b.probeSamples = nil
		c.markPCClosed(now, r, b, pcID)
	}
	return c.take()
}

// OnPcProbeReceived processes an inbound 17-byte probe echo reply on pcID.
func (c *Coordinator) OnPcProbeReceived(now int64, pcID uint64, raw []byte) []CoordEffect {
	b, r := c.lookupPC(pcID)
	if b == nil || !b.confirmed || r.ended {
		return nil
	}
	if rttMs, ok := b.probe.OnReply(now, raw); ok && b.use == UseRead {
		b.recordProbeSample(now, rttMs)
	}
	return c.take()
}

// RecordDCRx records confirmed business frames received on dc0 for diagnostics only.
// It emits no effects and never affects routing or close decisions.
func (c *Coordinator) RecordDCRx(now int64, pcID uint64, frames, bytes int64) {
	if pcID == 0 || frames <= 0 {
		return
	}
	b, r := c.lookupPC(pcID)
	if b == nil || !b.confirmed || r.ended {
		return
	}
	b.dcRxFrames += frames
	if bytes > 0 {
		b.dcRxBytes += bytes
	}
	b.hasLastRx = true
	b.lastRxAt = now
}

// OnPcClosed reports that the native WebRTC PeerConnection closed.
func (c *Coordinator) OnPcClosed(now int64, pcID uint64, reason string) []CoordEffect {
	b, r := c.lookupPC(pcID)
	if b == nil {
		return nil
	}
	wasClosingOnFailure := b.closingOnFailure
	b.closingOnFailure = false
	b.failCloseAt = 0
	b.statsInFlight = false
	c.handleEngine(now, DiagPathEnd{
		Round:  r.id,
		Use:    b.use,
		Cause:  b.inferCloseCause(reason, CloseNone),
		Probes: b.probeStats(now),
		Rx:     b.rxStats(now),
	})
	b.probeSamples = nil
	r.dcOpen[b.use] = false
	delete(r.localToGlobal, b.localID)
	if r.globalPC[b.use] == pcID {
		r.globalPC[b.use] = 0
	}
	c.markPCClosed(now, r, b, pcID)
	delete(c.pcs, pcID)
	if !r.ended {
		_ = c.stepSession(now, r, linkcore.PCClosed{ID: b.localID})
		if wasClosingOnFailure && !b.confirmed {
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
	return c.take()
}

func (c *Coordinator) markPCClosed(now int64, r *coordRound, b *pcBinding, pcID uint64) {
	if b.confirmed && !b.closedNotified {
		b.closedNotified = true
		r.confirmed[b.use] = false
		if b.use == UseRead && pcID != 0 {
			c.detachDirectTerminalsForPC(now, pcID)
		}
		c.handleEngine(now, PathClosed{Round: r.id, Use: b.use})
	}
}

// OnDcStats delivers a WebRTC getStats report for pcID.
func (c *Coordinator) OnDcStats(now int64, pcID uint64, report *StatsReport) []CoordEffect {
	b, r := c.lookupPC(pcID)
	if b == nil {
		return nil
	}
	b.statsInFlight = false
	c.handleEngine(now, DiagStats{Round: r.id, Use: b.use, Report: report})
	if b.closingOnFailure {
		c.finishFailedPcClose(now, r, b, pcID)
	}
	return c.take()
}

func (c *Coordinator) handleEngine(now int64, ev Event) {
	if ev == nil {
		return
	}
	effs := c.engine.Handle(now, ev)
	c.applyEngineEffects(now, effs, nil)
}

func (c *Coordinator) applyEngineEffects(now int64, effs []Effect, observe func(Effect)) {
	for _, eff := range effs {
		if observe != nil {
			observe(eff)
		}
		switch eff := eff.(type) {
		case RequestEntropy:
			if eff.Count > 0 && c.randPool.Avail() >= eff.Count*8 {
				units := make([]float64, eff.Count)
				for i := range units {
					u, _ := c.randPool.TakeUnitFloat()
					units[i] = u
				}
				c.maybeLowWater()
				more := c.engine.Handle(now, Entropy{Units: units})
				c.applyEngineEffects(now, more, observe)
			} else if eff.Count > 0 {
				if eff.Count > c.pendingEngineUnits {
					c.pendingEngineUnits = eff.Count
				}
				req := max(CoordEntropyRefillBytes, c.pendingEngineUnits*8)
				c.maybeNeedEntropy(req)
			}
		case Authorize:
			c.emit(CoordAuthorize{})
		case ScheduleTick:
			c.hasEngineTick = true
			c.engineTickAt = now + eff.DelayMs
		case CancelTick:
			c.hasEngineTick = false
		case PersistEnabled:
			c.emit(CoordPersistEnabled{MachineID: eff.Machine, Enabled: eff.Enabled})
		case RetryNowResult:
			c.emit(CoordRetryNowResult{MachineID: eff.Machine, Started: eff.Started})
		case Changed:
			c.emit(CoordChanged{})
		case ReadStats:
			if r := c.rounds[eff.Round]; r != nil && eff.Use != UseBoth {
				if pcID := r.globalPC[eff.Use]; pcID != 0 {
					if b := c.pcs[pcID]; b != nil {
						c.requestPcStats(pcID, b, r)
					} else {
						c.engine.Handle(now, DiagStats{Round: eff.Round, Use: eff.Use, Report: nil})
					}
				} else {
					c.engine.Handle(now, DiagStats{Round: eff.Round, Use: eff.Use, Report: nil})
				}
			} else {
				c.engine.Handle(now, DiagStats{Round: eff.Round, Use: eff.Use, Report: nil})
			}
		case StartRound:
			c.onStartRound(now, eff)
		case AcceptRound:
			// Handled synchronously inside processSignalFrame observer callback.
		case RetireRound:
			if r := c.rounds[eff.Round]; r != nil && !r.ended {
				_ = c.stepSession(now, r, linkcore.RetireRound{})
			}
			delete(c.pendingStarts, eff.Round)
		case CloseRound:
			delete(c.pendingStarts, eff.Round)
			if r := c.rounds[eff.Round]; r != nil {
				c.closeRoundNow(now, r, eff.Why)
			}
		case ClosePath:
			if r := c.rounds[eff.Round]; r != nil && eff.Use != UseBoth {
				if pcID := r.globalPC[eff.Use]; pcID != 0 {
					c.sayBye(now, r, c.pcs[pcID], pcID, linkcore.ByeUnused)
					c.emit(CoordPcClose{PCID: pcID, Reason: "engine_close_path"})
				}
			}
		case ResumeRound:
			if r := c.rounds[eff.Round]; r != nil && !r.ended {
				_ = c.stepSession(now, r, linkcore.PeerDiscovered{})
			}
		case SendSubscription:
			if r := c.rounds[eff.Round]; r != nil && !r.ended {
				_ = c.stepSession(now, r, linkcore.QueueControl{Type: 15, Body: encodeSubscription(eff.SessionIDs)})
			}
		}
	}
}

func (c *Coordinator) onStartRound(now int64, eff StartRound) {
	if c.codec == nil || !c.hasSnap || !c.snap.Member {
		c.handleEngine(now, RoundEnded{Round: eff.Round})
		return
	}
	m, ok := c.members[eff.Machine]
	if !ok || !m.isMachine() {
		c.handleEngine(now, RoundEnded{Round: eff.Round})
		return
	}
	shared, dhOK := c.ensureAgree(eff.Machine, m.XPub)
	if !c.hasInstance || c.randPool.Avail() < 16+peerwire.SealEntropy {
		c.pendingStarts[eff.Round] = &pendingRoundStart{
			round:      eff.Round,
			machine:    eff.Machine,
			deadlineAt: eff.DeadlineAt,
			xPub:       m.XPub,
		}
		c.maybeNeedEntropy(CoordEntropyRefillBytes)
		return
	}
	if dhOK {
		c.startOutboundRound(now, eff.Round, m, shared, eff.DeadlineAt)
	} else {
		c.pendingStarts[eff.Round] = &pendingRoundStart{
			round:      eff.Round,
			machine:    eff.Machine,
			deadlineAt: eff.DeadlineAt,
			xPub:       m.XPub,
		}
	}
}

func (c *Coordinator) startOutboundRound(now int64, id RoundID, member CoordMember, shared []byte, deadlineAt int64) {
	conn := make([]byte, 16)
	if _, err := c.randPool.Read(conn); err != nil {
		c.pendingStarts[id] = &pendingRoundStart{
			round:      id,
			machine:    member.ID,
			deadlineAt: deadlineAt,
			xPub:       member.XPub,
		}
		c.maybeNeedEntropy(CoordEntropyRefillBytes)
		return
	}
	c.maybeLowWater()
	peer := peerwire.Public{
		ID:   []byte(member.ID),
		Role: 2,
		Sign: append([]byte(nil), member.EdPub[:]...),
		Box:  append([]byte(nil), member.XPub[:]...),
	}
	c.createRound(now, id, member.ID, peer, shared, conn, uint64(deadlineAt), true)
}

func (c *Coordinator) createRound(now int64, id RoundID, machine string, peer peerwire.Public, shared, conn []byte, deadline uint64, initiate bool) *coordRound {
	if c.codec == nil || len(shared) != 32 || len(conn) != 16 || !c.hasInstance {
		c.handleEngine(now, RoundEnded{Round: id})
		return nil
	}
	if deadline <= uint64(now) {
		c.handleEngine(now, RoundEnded{Round: id, TimedOut: true})
		return nil
	}
	r := &coordRound{
		id:            id,
		machine:       machine,
		head:          c.snap.Head,
		curNow:        now,
		conn:          append([]byte(nil), conn...),
		peer:          peer,
		shared:        append([]byte(nil), shared...),
		sentFrames:    map[string]struct{}{},
		localToGlobal: map[uint64]uint64{},
	}
	cfg := linkcore.SessionConfig{
		Self:       c.selfPub,
		Peer:       peer,
		Shared:     shared,
		Codec:      c.codec,
		Connection: append([]byte(nil), conn...),
		Deadline:   deadline,
		Entropy:    coordEntropyReader{pool: c.randPool},
		Allow: func() bool {
			return c.engine.SignalAuthorized(r.curNow, id)
		},
		Policy: func() bool {
			return c.engine.SignalAuthorized(r.curNow, id)
		},
	}
	sess, initial, err := linkcore.NewSession(cfg, initiate, uint64(now))
	if err != nil {
		c.handleEngine(now, RoundEnded{Round: id})
		return nil
	}
	r.session = sess
	c.rounds[id] = r
	c.roundsByConn[string(conn)] = id
	c.applySessionEffects(now, r, initial)
	c.syncMarks(now, r)
	c.maybeLowWater()
	return r
}

func (c *Coordinator) stepSession(now int64, r *coordRound, ev linkcore.Event) error {
	if r == nil || r.ended {
		return nil
	}
	r.curNow = now
	effects := r.session.Handle(ev, uint64(now))
	c.applySessionEffects(now, r, effects)
	if !r.ended && !r.bootNotified {
		if boot := r.session.Peer().Boot; len(boot) == 32 {
			r.bootNotified = true
			c.handleEngine(now, RoundBooted{Round: r.id, Boot: string(boot)})
		}
	}
	c.syncMarks(now, r)
	c.maybeLowWater()
	return nil
}

func (c *Coordinator) applySessionEffects(now int64, r *coordRound, effects []linkcore.Effect) {
	for _, eff := range effects {
		switch eff := eff.(type) {
		case linkcore.SignFrame:
			c.nextSignOp++
			opID := c.nextSignOp
			c.signOps[opID] = signOp{roundID: r.id, sessOp: eff.Op}
			c.emit(CoordKeySign{OpID: opID, Message: eff.Message})

		case linkcore.TransmitFrame:
			if !eff.Current(r.session.View()) {
				continue
			}
			if !c.engine.AllowSignal(now, r.id, len(eff.Raw)) {
				continue
			}
			fields, err := peerwire.Parse(eff.Raw, 5)
			if err != nil {
				continue
			}
			r.recordSentFrame(string(fields[4].B))
			c.emit(CoordSignalSend{
				ToDevice:   fields[2].B,
				FrameClass: uint32(fields[3].U),
				FrameID:    fields[4].B,
				Sealed:     fields[5].B,
				DeadlineMs: int64(eff.Deadline),
				Critical:   eff.Critical,
			})

		case linkcore.HandleControl:
			replyType, replyBody := c.decodeControl(now, r, eff)
			_ = c.stepSession(now, r, linkcore.ControlHandled{
				Op:   eff.Op,
				Type: replyType,
				Body: replyBody,
			})

		case linkcore.BeforeOffer, linkcore.PCChosen:
			c.handleEngine(now, RoundChosen{Round: r.id})

		case linkcore.CreatePC:
			u := Use(eff.Use)
			if u != UseRead && u != UseBulk {
				continue
			}
			c.nextPCID++
			pcID := c.nextPCID
			r.localToGlobal[eff.ID] = pcID
			r.globalPC[u] = pcID
			c.pcs[pcID] = &pcBinding{roundID: r.id, localID: eff.ID, use: u}
			r.anyPC = true
			r.attemptedUse[u] = true
			c.emit(CoordPcCreate{
				RoundID:    r.id,
				MachineID:  r.machine,
				PCID:       pcID,
				Use:        u,
				Generation: eff.Generation,
				STUN:       append([]string(nil), c.stunServers...),
			})

		case linkcore.DescribePC:
			pcID := r.localToGlobal[eff.ID]
			if pcID == 0 {
				continue
			}
			b := c.pcs[pcID]
			iceRestart := b != nil && b.use != 0 && r.session.View().Generation[b.use-1] > 1
			c.emit(CoordPcDescribe{PCID: pcID, Offer: eff.Offer, ICERestart: iceRestart})

		case linkcore.SetRemotePC:
			pcID := r.localToGlobal[eff.ID]
			if pcID == 0 {
				continue
			}
			c.emit(CoordPcSetRemote{PCID: pcID, SDP: eff.SDP, Offer: eff.Offer})

		case linkcore.AddCandidatesPC:
			pcID := r.localToGlobal[eff.ID]
			if pcID == 0 {
				continue
			}
			b := c.pcs[pcID]
			if b != nil {
				for _, cand := range eff.Candidates {
					c.handleEngine(now, DiagCandidate{Round: r.id, Use: b.use, Remote: true, Line: string(cand.Original)})
				}
			}
			c.emit(CoordPcAddCandidates{PCID: pcID, Candidates: eff.Candidates, End: eff.End})

		case linkcore.ConfirmPC:
			pcID := r.localToGlobal[eff.ID]
			if pcID == 0 {
				continue
			}
			u := Use(eff.Use)
			b := c.pcs[pcID]
			if b != nil {
				b.confirmed = true
			}
			r.confirmed[u] = true
			r.everReady = true
			c.emit(CoordPcConfirm{PCID: pcID, MachineID: r.machine, Use: u})
			c.handleEngine(now, PathReady{Round: r.id, Use: u, Path: pcID})
			other := UseBulk
			if u == UseBulk {
				other = UseRead
			}
			if !r.confirmed[other] && r.globalPC[other] != 0 {
				c.handleEngine(now, DiagSampleWanted{Round: r.id, Use: other})
			}
			if u == UseRead {
				c.maybeSendClientCapabilities(now, r)
				c.attachDirectTerminalsForMachine(now, r.machine)
			}

		case linkcore.ClosePC:
			pcID := r.localToGlobal[eff.ID]
			if pcID == 0 {
				continue
			}
			delete(r.localToGlobal, eff.ID)
			b := c.pcs[pcID]
			if b != nil {
				why := linkcore.ByeOther
				if eff.Reason == "peer_closed_round" {
					why = linkcore.ByeRetired
				}
				c.sayBye(now, r, b, pcID, why)
				c.handleEngine(now, DiagPathEnd{
					Round:  r.id,
					Use:    b.use,
					Cause:  b.inferCloseCause(eff.Reason, CloseEngine),
					Probes: b.probeStats(now),
					Rx:     b.rxStats(now),
				})
				if r.globalPC[b.use] == pcID {
					r.globalPC[b.use] = 0
				}
				c.markPCClosed(now, r, b, pcID)
				delete(c.pcs, pcID)
			}
			c.emit(CoordPcClose{PCID: pcID, Reason: eff.Reason})

		case linkcore.PeerUnsupported:
			c.handleEngine(now, DiagSignal{Round: r.id, Note: NoteUnsupported})
			// Optional Class=2 control frames may legally receive Unsupported from older peers
			// without tearing down the direct round; only Class=1 signaling Unsupported retires.
			if eff.Class == 1 && eff.Use == 0 {
				r.roundUnsupp = true
				c.retireAndFailUnsupported(now, r)
			} else if eff.Class == 1 && (eff.Use == uint64(UseRead) || eff.Use == uint64(UseBulk)) {
				r.useUnsupp[eff.Use] = true
			} else if eff.Class == 2 && (eff.Type == linkcore.ControlAttachPath || eff.Type == linkcore.ControlInputStatus || eff.Type == linkcore.ControlBarrier) && eff.Stream != "" {
				c.onTerminalAttachUnsupported(now, r, eff.Stream)
			}

		case linkcore.SignalRejected:
			u := Use(eff.Use)
			if u != UseRead && u != UseBulk {
				u = UseRead
			}
			kind := SignalKind(int(eff.Type))
			if kind == "" {
				kind = "signal"
			}
			reason := eff.Reason
			if reason == "" {
				reason = "rejected"
			}
			c.handleEngine(now, DiagReject{Round: r.id, Use: u, Kind: kind, Reason: reason})

		case linkcore.RoundDone:
			// Readiness & retirement notifications are handled individually via ConfirmPC / SessionEnd.

		case linkcore.NeedEntropy:
			c.maybeNeedEntropy(max(CoordEntropyRefillBytes, eff.Bytes))

		case linkcore.SessionEnd:
			c.finishSession(now, r, eff.Reason)
		}
	}
}

func (c *Coordinator) retireAndFailUnsupported(now int64, r *coordRound) {
	if r.ended {
		return
	}
	more := r.session.Handle(linkcore.RetireRound{}, uint64(now))
	c.applySessionEffects(now, r, more)
	if !r.ended {
		c.handleEngine(now, RoundEnded{Round: r.id, Failure: FailurePeerUnsupported})
	}
}

func (c *Coordinator) finishSession(now int64, r *coordRound, reason string) {
	if r.ended {
		return
	}
	var failure Failure
	timedOut := reason == "round_deadline"
	allUsesUnsupp := false
	if !r.roundUnsupp && !r.everReady && (r.useUnsupp[UseRead] || r.useUnsupp[UseBulk]) {
		allAttempted := true
		anyAttempted := false
		for _, u := range []Use{UseRead, UseBulk} {
			if r.attemptedUse[u] {
				anyAttempted = true
				if !r.useUnsupp[u] {
					allAttempted = false
					break
				}
			}
		}
		allUsesUnsupp = allAttempted && (anyAttempted || r.useUnsupp[UseRead] || r.useUnsupp[UseBulk])
	}
	if r.roundUnsupp || allUsesUnsupp {
		failure = FailurePeerUnsupported
	} else if timedOut && !r.everReady {
		if !r.session.Booted() {
			failure = FailureNoResponse
		} else if r.anyPC && !r.srflxSeen {
			failure = FailureNoTraversal
		}
	}
	c.closeRoundNow(now, r, linkcore.ByeOther)
	c.handleEngine(now, RoundEnded{Round: r.id, Failure: failure, TimedOut: timedOut})
}

// sayBye tells the computer, for its log, why a working path is about to be
// closed. It goes out on the probe channel, so the shells need nothing new.
func (c *Coordinator) sayBye(now int64, r *coordRound, b *pcBinding, pcID uint64, why linkcore.ByeReason) {
	if b == nil || !b.confirmed || !r.dcOpen[b.use] {
		return
	}
	c.emit(CoordPcSendProbe{PCID: pcID, Raw: linkcore.NewBye(why, b.probe.Stats(), now).Encode()})
}

func (c *Coordinator) closeRoundNow(now int64, r *coordRound, why linkcore.ByeReason) {
	if r.ended {
		return
	}
	r.ended = true
	delete(c.rounds, r.id)
	if c.roundsByConn[string(r.conn)] == r.id {
		delete(c.roundsByConn, string(r.conn))
	}
	for opID, so := range c.signOps {
		if so.roundID == r.id {
			delete(c.signOps, opID)
		}
	}
	localIDs := make([]uint64, 0, len(r.localToGlobal))
	for localID := range r.localToGlobal {
		localIDs = append(localIDs, localID)
	}
	slices.Sort(localIDs)
	for _, localID := range localIDs {
		pcID := r.localToGlobal[localID]
		delete(r.localToGlobal, localID)
		if b := c.pcs[pcID]; b != nil {
			c.sayBye(now, r, b, pcID, why)
			c.handleEngine(now, DiagPathEnd{
				Round:  r.id,
				Use:    b.use,
				Cause:  b.inferCloseCause("", CloseEngine),
				Probes: b.probeStats(now),
				Rx:     b.rxStats(now),
			})
			c.markPCClosed(now, r, b, pcID)
			delete(c.pcs, pcID)
		}
		c.emit(CoordPcClose{PCID: pcID, Reason: "round_ended"})
	}
	r.globalPC = [3]uint64{}
}

func (c *Coordinator) syncMarks(now int64, r *coordRound) {
	if r.session == nil {
		return
	}
	cur := r.session.Marks()
	markKinds := [5]Mark{MarkBoot, MarkSDPLocal, MarkSDPRemote, MarkPeerConfirm, MarkReady}
	for i := 0; i < 2; i++ {
		u := Use(i + 1)
		for mIdx := 0; mIdx < 5; mIdx++ {
			if cur[i][mIdx] && !r.prevMarks[i][mIdx] {
				r.prevMarks[i][mIdx] = true
				c.handleEngine(now, DiagMark{Round: r.id, Use: u, Mark: markKinds[mIdx]})
			}
		}
	}
}

func (c *Coordinator) lookupPC(pcID uint64) (*pcBinding, *coordRound) {
	b := c.pcs[pcID]
	if b == nil {
		return nil, nil
	}
	r := c.rounds[b.roundID]
	if r == nil {
		return nil, nil
	}
	return b, r
}

func (c *Coordinator) sortedRoundIDs() []RoundID {
	out := make([]RoundID, 0, len(c.rounds))
	for id := range c.rounds {
		out = append(out, id)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func nonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
