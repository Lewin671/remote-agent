// Package sync implements the sans-IO client synchronization engine:
// connection lifecycle, backoff recovery, directory reconciliation,
// session event caching/gap-filling, live snapshot polling, prefs CAS,
// and command delivery state machines.
package sync

import (
	"slices"
	"strconv"

	"github.com/Lewin671/remote-agent/clientcore/domain/connquality"
	"github.com/Lewin671/remote-agent/clientcore/domain/entropy"
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/transport"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/outcome"
	"google.golang.org/protobuf/proto"
)

func mustMarshal(m proto.Message) []byte {
	b, err := proto.Marshal(m)
	if err != nil {
		panic(err)
	}
	return b
}

const (
	// RelayVersion must match internal/relayproto.Version (and web/android/ios).
	RelayVersion uint32 = 18
	// PeerVersion must match internal/protocol.PeerVersion (and web/android/ios).
	PeerVersion uint32 = 19

	MaxClockSkewMs             int64  = devicesec.MaxClockSkew
	CommandTTLMs               int64  = 60_000
	ResultRetentionMs          int64  = devicesec.ResultRetentionMs
	LinkGraceMs                int64  = 10_000
	DisplayGraceMs             int64  = 1_500
	displayGraceTimerKey              = "display"
	coldStartGraceTimerKey            = "cold-start"
	StreamOpenTimeoutMs        int64  = 15_000
	TokenFastTimeoutMs         int64  = 3_000
	SecuritySyncBudgetMs       int64  = 5_000
	SessionPageLimit           uint32 = 50
	EventsPageLimit            uint32 = 500
	CacheEventPageSize         int32  = 128
	HistoryIdleMs              int64  = 60_000
	HistoryIdleCount                  = 8
	HistoryIdleBytes           int64  = 16 * 1024 * 1024
	HistorySweepIntervalMs     int64  = 15_000
	LivePollIntervalMs         int64  = 5_000
	LivenessTickMs             int64  = 1_000
	ListRetryInitialMs         int64  = 2_000
	ListRetryMaxMs             int64  = 30_000
	EventsRetryInitialMs       int64  = 2_000
	EventsRetryMaxMs           int64  = 30_000
	PrefsRetryInitialMs        int64  = 2_000
	PrefsRetryMaxMs            int64  = 30_000
	PrefsCASMaxAttempts               = 5
	CommandRetryMaxAttempts           = 3
	CommandUnavailableWindowMs int64  = 3_000
	CommandUnavailableRetryMs  int64  = 250
	CommandBusyRetryMs         int64  = 250
	ProjectPrefsObjectID              = "project-prefs"
	EntropyLowWater                   = 4
	EntropyRefillCount         int32  = 16
)

// DirtyFlags marks which screens and shared data domains may have changed in a step.
type DirtyFlags struct {
	Home        bool
	Project     bool
	NewSession  bool
	SyncState   bool
	Connection  bool
	SessionData bool
	Direct      bool
	Security    bool
	// Cross-screen world data domains (set only when shared domain data changes,
	// never by pure single-screen UI actions such as HomeSetFilter or ProjectSetSearch).
	Machines bool
	Sessions bool
	Prefs    bool
	Devices  bool
	Calendar bool
}

// Add merges additional dirty screen markers (and marks SyncState when any view changes).
func (d *DirtyFlags) Add(home, project, newSession bool) {
	d.Home = d.Home || home
	d.Project = d.Project || project
	d.NewSession = d.NewSession || newSession
	if home || project || newSession {
		d.SyncState = true
	}
}

// MarkSyncState marks the transitional SyncState view dirty.
func (d *DirtyFlags) MarkSyncState() {
	d.SyncState = true
}

// MarkSecurity marks security/device-dependent views (AccountSecurity, Handoff, AddDevice) dirty.
func (d *DirtyFlags) MarkSecurity() {
	d.Security = true
}

// MarkConnection marks connection-derived views (Connection, Session, SyncState) dirty.
func (d *DirtyFlags) MarkConnection() {
	d.Connection = true
	d.SyncState = true
}

// MarkSessionData marks both SessionData and SyncState views dirty.
func (d *DirtyFlags) MarkSessionData() {
	d.SessionData = true
	d.SyncState = true
}

// MarkDirect marks direct route/diagnostic screens dirty (called only when Core transport state changes).
func (d *DirtyFlags) MarkDirect() {
	d.Direct = true
}

// MarkMachines marks machine directory/reachability/capabilities data and dependent list views dirty.
func (d *DirtyFlags) MarkMachines() {
	d.Machines = true
	d.Home = true
	d.Project = true
	d.NewSession = true
	d.SyncState = true
}

// MarkSessions marks session directory data (list/add/remove/meta/status) and dependent list views dirty.
func (d *DirtyFlags) MarkSessions() {
	d.Sessions = true
	d.Home = true
	d.Project = true
	d.NewSession = true
	d.SyncState = true
}

// MarkPrefs marks project preference data (pin/hide/add/settings) and dependent views dirty.
func (d *DirtyFlags) MarkPrefs() {
	d.Prefs = true
	d.Home = true
	d.Project = true
	d.NewSession = true
	d.SyncState = true
}

// MarkDevices marks device directory data (devices/load-error) dirty.
func (d *DirtyFlags) MarkDevices() {
	d.Devices = true
	d.SyncState = true
}

// MarkCalendar marks LocalCalendar time-boundary data dirty.
func (d *DirtyFlags) MarkCalendar() {
	d.Calendar = true
	d.Home = true
	d.Project = true
	d.SyncState = true
}

// MarkAll marks every non-transport screen and shared directory domain dirty.
func (d *DirtyFlags) MarkAll() {
	d.Home = true
	d.Project = true
	d.NewSession = true
	d.SyncState = true
	d.SessionData = true
	d.Machines = true
	d.Sessions = true
	d.Prefs = true
	d.Devices = true
}

// Merge combines all dirty flags from other into d.
func (d *DirtyFlags) Merge(other DirtyFlags) {
	d.Home = d.Home || other.Home
	d.Project = d.Project || other.Project
	d.NewSession = d.NewSession || other.NewSession
	d.SyncState = d.SyncState || other.SyncState
	d.Connection = d.Connection || other.Connection
	d.SessionData = d.SessionData || other.SessionData
	d.Direct = d.Direct || other.Direct
	d.Security = d.Security || other.Security
	d.Machines = d.Machines || other.Machines
	d.Sessions = d.Sessions || other.Sessions
	d.Prefs = d.Prefs || other.Prefs
	d.Devices = d.Devices || other.Devices
	d.Calendar = d.Calendar || other.Calendar
}

// Any reports whether at least one screen or shared data domain is dirty.
func (d DirtyFlags) Any() bool {
	return d.Home || d.Project || d.NewSession || d.SyncState || d.Connection || d.SessionData || d.Direct || d.Security || d.Machines || d.Sessions || d.Prefs || d.Devices || d.Calendar
}

// ScreenTargets returns ordered corev1.ScreenTarget entries for RenderEffect.
func (d DirtyFlags) ScreenTargets() []corev1.ScreenTarget {
	var out []corev1.ScreenTarget
	if d.Home {
		out = append(out, corev1.ScreenTarget_SCREEN_TARGET_HOME)
	}
	if d.Project {
		out = append(out, corev1.ScreenTarget_SCREEN_TARGET_PROJECT)
	}
	if d.NewSession {
		out = append(out, corev1.ScreenTarget_SCREEN_TARGET_NEW_SESSION)
	}
	if d.Connection {
		out = append(out, corev1.ScreenTarget_SCREEN_TARGET_CONNECTION)
	}
	if d.Direct {
		out = append(out, corev1.ScreenTarget_SCREEN_TARGET_DIRECT_DIAGNOSTICS)
	}
	return out
}

// MachineEntry holds plaintext machine state verified by the shell security gate.
// The embedded lists.Machine is the copy the world's machine list points at;
// its reachability fields are derived and refreshed by refreshWorld.
type MachineEntry struct {
	lists.Machine
	MetaRev    uint64
	MetaBroken bool

	reachable bool
	unlinked  bool
}

// SessionEntry holds plaintext session state and derived checkpoint/reducer actions.
// The embedded lists.Session is the copy the world's session list points at.
type SessionEntry struct {
	lists.Session
	LastSeq           uint64
	ServerLastSeq     uint64
	MetaRev           uint64
	Checkpoint        *v1.LiveSnapshot
	CheckpointInvalid bool
	RetiredHistory    bool
	OpenFailed        bool
}

// setInfo replaces the session metadata and the list preview derived from it.
func (s *SessionEntry) setInfo(info *v1.Session) {
	s.Info = info
	s.Preview = info.GetPreview()
	s.PreviewKind = info.GetPreviewKind()
}

// DeviceEntry holds plaintext device state.
type DeviceEntry struct {
	ID         string
	Kind       v1.DeviceKind
	CreatedMs  int64
	LastSeenMs int64
	Meta       *v1.DeviceMeta
	MetaRev    uint64
	MetaBroken bool
	Registered bool
}

// PrefsState holds the decrypted project preferences and CAS revision.
type PrefsState struct {
	Loaded     bool
	Revision   uint64
	Prefs      *v1.ProjectPrefs
	Broken     bool
	LoadFailed bool
}

// SecurityState mirrors the shell security gate snapshot relevant to sync and world state.
type SecurityState struct {
	Loaded                 bool
	IsMember               bool
	SelfDeviceID           string
	AuthorityDeviceID      string
	TrustedMachines        map[string]bool
	TrustedClients         map[string]bool
	ArchiveMachines        map[string]bool
	HeadEpoch              uint64
	LeaseEndMs             int64
	ClockSkewed            bool
	RecoveryPending        bool
	RecoveryReadyMs        int64
	RecoveryStatusStale    bool
	RecoveryObjectsPending bool
	HasHandoffOffer        bool
	NetworkGen             uint64
	VerifiedNetGen         uint64
}

// SettledCommand notifies upper layers (e.g. app) when a dispatched command finishes.
type SettledCommand struct {
	_              [0]func()
	RequestID      string
	SlotKey        string
	MachineID      string
	SessionID      string
	Category       outcome.Category
	Result         *v1.CommandResult
	ErrorCode      string
	ErrorReason    world.Reason
	FromDaemon     bool
	Expired        bool
	Frozen         bool
	RouteWasDirect bool
	TriedDirect    bool
	WireElapsedMs  float64
	AttemptCount   int

	SealedResult *v1.Envelope
}

// OpenedScheduleCache delivers the verified plaintext result of a persisted schedule cache blob.
type OpenedScheduleCache struct {
	OpID       uint64
	MachineID  string
	ResultJSON []byte
	Err        error
}

// HealthzProbeResult carries the outcome of a Core-initiated /healthz probe RPC
// (used by ConnCheck to measure server reachability and RTT via mono_ms).
type HealthzProbeResult struct {
	OpID        uint64
	OK          bool
	RTTMs       int64
	HTTPStatus  int32
	TimedOut    bool
	Canceled    bool
	ErrorDetail string
}

// StepContext accumulates side effects, dirty flags, and settled command notifications for one Step call.
type StepContext struct {
	Raw                       []*corev1.Effect
	Dirty                     DirtyFlags
	Settled                   []SettledCommand
	HealthzProbeResults       []HealthzProbeResult
	ExitPushUnregisterDone    []uint64
	OpenedScheduleCaches      []OpenedScheduleCache
	DeliveredTermHistoryPages []DeliveredTermHistoryPage
	RemovedSessions           []string
	RemovedMachines           []string
	DemoSessionsReplaced      bool
	DemoMachinesReplaced      bool
	NetworkChanged            bool
	SecurityWorkflowMeta      map[uint64]security.WorkflowMeta
	SecurityNotifyOutcomes    map[uint64]security.NotifyOutcome
	SecurityBootstrapError    security.BootstrapErrorMeta
	QualityRecords            []connquality.Event
}

func (c *StepContext) noteRemovedSession(sid string) {
	if c == nil || sid == "" || slices.Contains(c.RemovedSessions, sid) {
		return
	}
	c.RemovedSessions = append(c.RemovedSessions, sid)
}

func (c *StepContext) noteRemovedMachine(mid string) {
	if c == nil || mid == "" || slices.Contains(c.RemovedMachines, mid) {
		return
	}
	c.RemovedMachines = append(c.RemovedMachines, mid)
}

// StepResult summarizes the outputs of Engine.Step or direct Engine calls.
type StepResult struct {
	Effects                   []*corev1.Effect
	Dirty                     DirtyFlags
	Settled                   []SettledCommand
	HealthzProbeResults       []HealthzProbeResult
	ExitPushUnregisterDone    []uint64
	OpenedScheduleCaches      []OpenedScheduleCache
	DeliveredTermHistoryPages []DeliveredTermHistoryPage
	RemovedSessions           []string
	RemovedMachines           []string
	DemoSessionsReplaced      bool
	DemoMachinesReplaced      bool
	NetworkChanged            bool
	SecurityWorkflowMeta      map[uint64]security.WorkflowMeta
	SecurityNotifyOutcomes    map[uint64]security.NotifyOutcome
	SecurityBootstrapError    security.BootstrapErrorMeta
	QualityRecords            []connquality.Event
}

// Merge appends effects, settled commands, deliveries, dirty flags, and security metadata from other into r.
func (r *StepResult) Merge(other StepResult) {
	if len(other.Effects) > 0 {
		r.Effects = append(r.Effects, other.Effects...)
	}
	r.Dirty.Merge(other.Dirty)
	if len(other.Settled) > 0 {
		r.Settled = append(r.Settled, other.Settled...)
	}
	if len(other.HealthzProbeResults) > 0 {
		r.HealthzProbeResults = append(r.HealthzProbeResults, other.HealthzProbeResults...)
	}
	if len(other.ExitPushUnregisterDone) > 0 {
		r.ExitPushUnregisterDone = append(r.ExitPushUnregisterDone, other.ExitPushUnregisterDone...)
	}
	if len(other.OpenedScheduleCaches) > 0 {
		r.OpenedScheduleCaches = append(r.OpenedScheduleCaches, other.OpenedScheduleCaches...)
	}
	if len(other.DeliveredTermHistoryPages) > 0 {
		r.DeliveredTermHistoryPages = append(r.DeliveredTermHistoryPages, other.DeliveredTermHistoryPages...)
	}
	for _, sid := range other.RemovedSessions {
		if sid != "" && !slices.Contains(r.RemovedSessions, sid) {
			r.RemovedSessions = append(r.RemovedSessions, sid)
		}
	}
	for _, mid := range other.RemovedMachines {
		if mid != "" && !slices.Contains(r.RemovedMachines, mid) {
			r.RemovedMachines = append(r.RemovedMachines, mid)
		}
	}
	r.DemoSessionsReplaced = r.DemoSessionsReplaced || other.DemoSessionsReplaced
	r.DemoMachinesReplaced = r.DemoMachinesReplaced || other.DemoMachinesReplaced
	r.NetworkChanged = r.NetworkChanged || other.NetworkChanged
	if len(other.SecurityWorkflowMeta) > 0 {
		if r.SecurityWorkflowMeta == nil {
			r.SecurityWorkflowMeta = make(map[uint64]security.WorkflowMeta, len(other.SecurityWorkflowMeta))
		}
		for k, v := range other.SecurityWorkflowMeta {
			r.SecurityWorkflowMeta[k] = v
		}
	}
	if len(other.SecurityNotifyOutcomes) > 0 {
		if r.SecurityNotifyOutcomes == nil {
			r.SecurityNotifyOutcomes = make(map[uint64]security.NotifyOutcome, len(other.SecurityNotifyOutcomes))
		}
		for k, v := range other.SecurityNotifyOutcomes {
			r.SecurityNotifyOutcomes[k] = v
		}
	}
	if other.SecurityBootstrapError.Reason != security.WorkflowReasonNone || other.SecurityBootstrapError.Raw != "" {
		r.SecurityBootstrapError = other.SecurityBootstrapError
	}
	if len(other.QualityRecords) > 0 {
		r.QualityRecords = append(r.QualityRecords, other.QualityRecords...)
	}
}

// StepContext intentionally omits generic reflection; helper keeps Emit concise.
func newStepContext() *StepContext {
	return &StepContext{}
}

func (c *StepContext) emit(e *corev1.Effect) {
	if e != nil {
		c.Raw = append(c.Raw, e)
	}
}

type timerKey struct {
	kind corev1.TimerKind
	key  string
}

type timerEntry struct {
	id       uint64
	kind     corev1.TimerKind
	key      string
	appOwned bool
}

type entropyPool struct {
	randomIDs     []string
	unitFloats    []float64
	fallbackSeq   uint64
	needRequested bool
}

func (p *entropyPool) push(ids []string, floats []float64) {
	for _, id := range ids {
		if id != "" {
			p.randomIDs = append(p.randomIDs, id)
		}
	}
	for _, f := range floats {
		if f < 0 {
			f = 0
		} else if f >= 1 {
			f = 0.999999999
		}
		p.unitFloats = append(p.unitFloats, f)
	}
}

func (p *entropyPool) nextID(ctx *StepContext) string {
	var out string
	if len(p.randomIDs) > 0 {
		out = p.randomIDs[0]
		p.randomIDs = p.randomIDs[1:]
	} else {
		p.fallbackSeq++
		out = "core-" + strconv.FormatUint(p.fallbackSeq, 10)
	}
	p.maybeRequest(ctx)
	return out
}

func (p *entropyPool) nextFloat(ctx *StepContext) float64 {
	var out float64
	if len(p.unitFloats) > 0 {
		out = p.unitFloats[0]
		p.unitFloats = p.unitFloats[1:]
	} else {
		// Golden ratio fractional progression avoids degenerate zero jitter without Go rand.
		p.fallbackSeq++
		f := float64((p.fallbackSeq*618033988749895)%1_000_000) / 1_000_000.0
		out = f
	}
	p.maybeRequest(ctx)
	return out
}

func (p *entropyPool) maybeRequest(ctx *StepContext) {
	if ctx == nil || p.needRequested {
		return
	}
	var needIDs, needFloats int32
	if len(p.randomIDs) < EntropyLowWater {
		needIDs = EntropyRefillCount
	}
	if len(p.unitFloats) < EntropyLowWater {
		needFloats = EntropyRefillCount
	}
	if needIDs > 0 || needFloats > 0 {
		p.needRequested = true
		ctx.emit(lifecycleEff(&corev1.LifecycleEffect{Effect: &corev1.LifecycleEffect_RequestEntropy{
			RequestEntropy: &corev1.RequestEntropyEffect{
				MinIds:    needIDs,
				MinFloats: needFloats,
			},
		}}),
		)
	}
}

type deferredSyncStatesDone struct {
	opID uint64
	err  error
}

// Engine holds the full sans-IO sync state machine for a single client account.
type Engine struct {
	// w is the core's single synchronized world. The engine is its only
	// writer; screens read it in place through World.
	w world.State
	// unlinkedFlag backs w.World.Unlinked; the order flags mark the world's
	// machine and session lists for re-sorting after inserts and removals.
	unlinkedFlag      bool
	machineOrderStale bool
	sessionOrderStale bool

	nowMs                int64
	monoMs               int64
	seenExplicitMono     bool
	entropy              *entropy.Pool
	entropyNeedRequested bool
	activeStepCtx        *StepContext

	running          bool
	stopped          bool
	foreground       bool
	networkAvailable bool
	networkSignature string
	networkGen       uint64
	removed          bool
	bootstrapped     bool

	lifecycleGen uint64
	connectGen   uint64
	nextOpSeq    uint64
	nextLegSeq   uint64
	nextTimerSeq uint64
	nextPushSeq  uint64
	nextEventRev uint64

	snapshotCalls int

	budget                linkcore.Budget
	recovery              linkcore.Recovery
	liveness              *linkcore.Liveness
	timers                map[timerKey]timerEntry
	everReady             bool
	displayGraceUntilMs   int64
	coldStartGraceUntilMs int64
	coldStartGraceExpired bool
	coldStartFailed       bool
	connecting            bool
	wantedConn            bool

	activeTokenOpID   uint64
	activeSecOpID     uint64
	pendingSyncDone   []deferredSyncStatesDone
	lastSecPushSeq    uint64
	activeCacheBootID uint64
	cachedToken       string
	tokenExpiresMs    int64
	forceLogin        bool
	legID             uint64
	connStartedAtMs   int64
	connStep          world.ConnectStep
	serverAhead       bool
	listBackoffMs     int64
	prefsBackoffMs    int64

	machines          map[string]*MachineEntry
	sessions          map[string]*SessionEntry
	devices           map[string]*DeviceEntry
	cachedDeviceNames map[string]string
	deviceNamesValid  bool
	listed            map[string]bool
	wantAllSessions   bool

	listingGen         uint64
	refreshRun         uint64
	refreshOpID        uint64
	refreshFailed      bool
	refreshSnapshotM   map[string]uint64
	refreshSnapshotS   map[string]uint64
	refreshSnapshotR   map[string]uint64
	refreshSnapshotD   map[string]uint64
	pageOpID           uint64
	pageListingGen     uint64
	devicesOpID        uint64
	devicesApplyGen    uint64
	lastDevicesPushSeq uint64
	devicesSnapshotR   map[string]uint64
	devicesSnapshotD   map[string]uint64
	devicesListed      bool
	devicesLoadFailed  bool
	devicesError       world.Reason
	sessionByIDOps     map[uint64]string
	sessionByIDFailed  map[string]bool
	sessionByIDErrors  map[string]world.Reason
	machinePushes      map[string]uint64
	sessionPushes      map[string]uint64
	removedPushes      map[string]uint64
	devicePushes       map[string]uint64
	directReady        map[string]bool

	buffers             map[string]*EventBuffer
	sessionReplacements map[string][]*v1.MachineReplacementProof
	machineReplacements map[string]string
	watchedSessions     map[string]bool
	cacheOpenSessions   map[string]bool
	livePollInFlight    map[string]string // session_id -> active request_id
	livePollReqToSid    map[string]string // request_id -> session_id

	prefs         PrefsState
	prefsLoadOpID uint64
	prefsQueue    []prefsQueueItem

	secEngine      *security.Engine
	nextSecOpTag   uint64
	secOps         map[uint64]*pendingSecOp
	security       SecurityState
	homeScopeToken string
	scopeHMACKey   []byte

	inFlightCmds       map[string]*PreparedCommand
	reqIDByAttempt     map[string]string
	attemptTrackers    map[string]*AttemptTracker
	retryReqByTimer    map[string]string // timer key -> request_id
	lateDirectTickets  map[string]uint64 // attempt_id -> orphaned direct ticket_id after settle
	lateDirectDeadline map[string]int64  // attempt_id -> expiry deadline ms

	transportCoord           *transport.Coordinator
	platformAgent            string
	transportServerHost      string
	nextDirectSendSeq        uint64
	directPendingRpc         map[directRpcKey]*pendingDirectRpc
	directPendingBySendID    map[uint64]*pendingDirectRpc
	directPendingByAttempt   map[string]*pendingDirectRpc
	directEventInFlightCount map[string]int
	directEventInFlightBytes int
	directEventGateGen       uint64
	directPrefs              map[string]bool
	directPersistOpID        uint64
	demoDirectReports        map[string]*corev1.DemoDirectReport
	directEngineAt           int64
	directEngineScheduled    bool
	directSessionAt          int64
	directSessionScheduled   bool

	selfPlatform               string
	selfDescription            string
	selfDescribeActionID       uint64
	selfDescribeAttemptedRev   uint64
	selfDescribeAttemptedLease int64
	selfDescribeAttempted      bool
	wasConnectedForPush        bool
	prunedUntrustedMachines    map[string]bool
	connSnap                   connStateSnap
	connSnapInit               bool

	demoMode                bool
	demoHoldConnecting      bool
	demoListError           string
	demoPrefsError          string
	demoSessionRetired      map[string]bool
	demoSessionLoadError    map[string]string
	demoRenamedDevices      map[string]string
	demoRemovedDevices      map[string]bool
	demoDeletedMachines     map[string]bool
	exitingAccount          bool
	deviceMetaUpdatesPaused bool
	relayEpoch              string
	nextRelayOpSeq          uint64
	relayRpcOps             map[uint64]*pendingRelayRpc
	healthzInFlight         bool
	healthzOpID             uint64
	healthzWaiters          []*pendingForwardLeg
	refreshBundle           *pendingRefreshBundle
	forwardRelayOpByAttempt map[string]uint64
	authRetryInFlight       bool
	activeAuthRetryTag      uint64
	authRetryQueue          []*pendingAuthRetry
	activeTerminals         map[string]*activeTerminal
	terminalOpenByReqID     map[string]string

	pendingRecovery pendingRecoveryState
	wasBackgrounded bool
	fgResumeMonoMs  int64
}

type connStateSnap struct {
	conn                  lists.ConnectionKind
	connStep              world.ConnectStep
	displayGrace          bool
	reachabilityUnknown   bool
	unlinked              bool
	removed               bool
	networkAvailable      bool
	liveLoaded            bool
	livePushConnected     bool
	everOnline            bool
	connectFailures       int
	connectionStartedAtMs int64
	securityLoaded        bool
	isMember              bool
	machinesListed        bool
	sessionsListed        bool
	hasSessions           bool
	accountControlLost    bool
	accountClockSkewed    bool
	disconnectedAtMs      int64
	connectionReason      world.Reason
	managerName           string
	authorityDeviceID     string
	isManager             bool
}

// NewEngine constructs a fresh sans-IO sync Engine.
func NewEngine() *Engine {
	pool := &entropy.Pool{}
	e := &Engine{
		foreground:          true,
		networkAvailable:    true,
		entropy:             pool,
		secEngine:           security.NewEngine(pool, RelayVersion),
		timers:              make(map[timerKey]timerEntry),
		listBackoffMs:       ListRetryInitialMs,
		prefsBackoffMs:      PrefsRetryInitialMs,
		machines:            make(map[string]*MachineEntry),
		sessions:            make(map[string]*SessionEntry),
		devices:             make(map[string]*DeviceEntry),
		listed:              make(map[string]bool),
		sessionByIDOps:      make(map[uint64]string),
		sessionByIDFailed:   make(map[string]bool),
		sessionByIDErrors:   make(map[string]world.Reason),
		machinePushes:       make(map[string]uint64),
		sessionPushes:       make(map[string]uint64),
		removedPushes:       make(map[string]uint64),
		devicePushes:        make(map[string]uint64),
		directReady:         make(map[string]bool),
		directPrefs:         make(map[string]bool),
		secOps:              make(map[uint64]*pendingSecOp),
		buffers:             make(map[string]*EventBuffer),
		sessionReplacements: make(map[string][]*v1.MachineReplacementProof),
		machineReplacements: make(map[string]string),
		watchedSessions:     make(map[string]bool),
		cacheOpenSessions:   make(map[string]bool),
		livePollInFlight:    make(map[string]string),
		livePollReqToSid:    make(map[string]string),
		inFlightCmds:        make(map[string]*PreparedCommand),
		reqIDByAttempt:      make(map[string]string),
		attemptTrackers:     make(map[string]*AttemptTracker),
		retryReqByTimer:     make(map[string]string),
		lateDirectTickets:   make(map[string]uint64),
		lateDirectDeadline:  make(map[string]int64),

		prunedUntrustedMachines: make(map[string]bool),
		transportCoord: transport.NewCoordinator(transport.CoordConfig{
			ProtocolVersion: uint64(PeerVersion),
			Entropy:         pool,
		}),
	}
	e.w.Init()
	e.w.World.ClientVersion = PeerVersion
	e.w.World.Unlinked = &e.unlinkedFlag
	e.secEngine.SetAsyncSink(e)
	e.refreshWorld()
	return e
}

func (e *Engine) allocOpID() uint64 {
	e.nextOpSeq++
	return e.nextOpSeq
}

// NextOpSeq returns the monotonic op sequence high-water mark for in-place reset preservation.
func (e *Engine) NextOpSeq() uint64 {
	if e == nil {
		return 0
	}
	return e.nextOpSeq
}

// SetNextOpSeq seeds the op sequence counter above an exited account's high-water mark.
func (e *Engine) SetNextOpSeq(v uint64) {
	if e != nil && v > e.nextOpSeq {
		e.nextOpSeq = v
	}
}

// NextRelayOpSeq returns the monotonic relay-pipe op sequence high-water mark for in-place reset preservation.
func (e *Engine) NextRelayOpSeq() uint64 {
	if e == nil {
		return 0
	}
	return e.nextRelayOpSeq
}

// SetNextRelayOpSeq seeds the relay-pipe op sequence counter above an exited account's high-water mark.
func (e *Engine) SetNextRelayOpSeq(v uint64) {
	if e != nil && v > e.nextRelayOpSeq {
		e.nextRelayOpSeq = v
	}
}

// NextLegSeq returns the monotonic stream leg sequence high-water mark for in-place reset preservation.
func (e *Engine) NextLegSeq() uint64 {
	if e == nil {
		return 0
	}
	return e.nextLegSeq
}

// SetNextLegSeq seeds the stream leg sequence counter above an exited account's high-water mark.
func (e *Engine) SetNextLegSeq(v uint64) {
	if e != nil && v > e.nextLegSeq {
		e.nextLegSeq = v
	}
}

// NextTimerSeq returns the monotonic timer ID high-water mark for in-place reset preservation.
func (e *Engine) NextTimerSeq() uint64 {
	if e == nil {
		return 0
	}
	return e.nextTimerSeq
}

// SetNextTimerSeq seeds the timer ID counter above an exited account's high-water mark.
func (e *Engine) SetNextTimerSeq(v uint64) {
	if e != nil && v > e.nextTimerSeq {
		e.nextTimerSeq = v
	}
}

// NextDirectSendSeq returns the monotonic direct data-channel send ID high-water mark.
func (e *Engine) NextDirectSendSeq() uint64 {
	if e == nil {
		return 0
	}
	return e.nextDirectSendSeq
}

// SetNextDirectSendSeq seeds the direct send ID counter above an exited account's high-water mark.
func (e *Engine) SetNextDirectSendSeq(v uint64) {
	if e != nil && v > e.nextDirectSendSeq {
		e.nextDirectSendSeq = v
	}
}

// TransportCounters returns the transport coordinator's monotonic ID high-water marks.
func (e *Engine) TransportCounters() transport.CoordinatorCounters {
	if e == nil || e.transportCoord == nil {
		return transport.CoordinatorCounters{}
	}
	return e.transportCoord.Counters()
}

// SetTransportCounters seeds the transport coordinator's monotonic ID counters.
func (e *Engine) SetTransportCounters(v transport.CoordinatorCounters) {
	if e != nil && e.transportCoord != nil {
		e.transportCoord.SetCounters(v)
	}
}

// Foreground reports the engine's current foreground visibility state.
func (e *Engine) Foreground() bool {
	if e == nil {
		return true
	}
	return e.foreground
}

// CanSchedulePushRetry reports whether Core may schedule automatic foreground push retries.
func (e *Engine) CanSchedulePushRetry() bool {
	if e == nil {
		return false
	}
	return e.foreground && !e.stopped && !e.removed && !e.exitingAccount
}

// IsConnected reports whether the main relay live-push stream is currently connected.
func (e *Engine) IsConnected() bool {
	if e == nil {
		return false
	}
	return e.running && e.w.LivePushConnected && !e.removed
}

// NetworkState returns the engine's current network availability and signature.
func (e *Engine) NetworkState() (bool, string) {
	if e == nil {
		return true, ""
	}
	return e.networkAvailable, e.networkSignature
}

func (e *Engine) allocLegID() uint64 {
	e.nextLegSeq++
	return e.nextLegSeq
}

func (e *Engine) advanceClocks(nowMs, monoMs int64, cal *corev1.LocalCalendar) {
	prevNow := e.nowMs
	if nowMs > 0 {
		e.nowMs = nowMs
		e.w.Cal.NowMs = nowMs
	}
	if monoMs > 0 {
		if !e.seenExplicitMono {
			e.seenExplicitMono = true
			e.monoMs = monoMs
		} else if monoMs >= e.monoMs {
			e.monoMs = monoMs
		}
	} else if !e.seenExplicitMono && nowMs > 0 && prevNow > 0 && nowMs > prevNow {
		e.monoMs += nowMs - prevNow
	}
	if cal != nil {
		if cal.NowMs > 0 {
			e.nowMs = cal.NowMs
		}
		months := make([]lists.MonthStart, 0, len(cal.Months))
		for _, m := range cal.Months {
			if m != nil {
				months = append(months, lists.MonthStart{
					Year:    m.Year,
					Month:   m.Month,
					StartMs: m.StartMs,
				})
			}
		}
		var dayStarts []int64
		if len(cal.DayStartsMs) > 0 {
			dayStarts = slices.Clone(cal.DayStartsMs)
			slices.Sort(dayStarts)
		}
		nTr := min(len(cal.TzTransitionAtMs), len(cal.TzTransitionOffsetMinutes))
		var tzTransitions []lists.TZTransition
		if nTr > 0 {
			tzTransitions = make([]lists.TZTransition, nTr)
			for i := range nTr {
				tzTransitions[i] = lists.TZTransition{AtMs: cal.TzTransitionAtMs[i], OffsetMinutes: cal.TzTransitionOffsetMinutes[i]}
			}
			for i := 1; i < len(tzTransitions); i++ {
				for j := i; j > 0 && tzTransitions[j].AtMs < tzTransitions[j-1].AtMs; j-- {
					tzTransitions[j], tzTransitions[j-1] = tzTransitions[j-1], tzTransitions[j]
				}
			}
		}
		e.w.Cal = lists.Calendar{
			NowMs:            e.nowMs,
			TodayStartMs:     cal.TodayStartMs,
			YesterdayStartMs: cal.YesterdayStartMs,
			WeekStartMs:      cal.WeekStartMs,
			NowYear:          cal.NowYear,
			Timezone:         cal.Timezone,
			UTCOffsetMinutes: cal.TzOffsetMinutes,
			HasUTCOffset:     cal.HasTzOffset,
			Months:           months,
			DayStartsMs:      dayStarts,
			TZTransitions:    tzTransitions,
		}
	}
}

// NowMs returns the current host wall-clock timestamp known to the engine.
func (e *Engine) NowMs() int64 { return e.nowMs }

// MonoMs returns the current host monotonic timestamp known to the engine.
func (e *Engine) MonoMs() int64 { return e.monoMs }

// TakeUnitFloat returns a deterministic unit float in [0, 1) from Core's injected entropy pool.
func (e *Engine) TakeUnitFloat() float64 { return e.entropy.TakeUnitFloatOrFallback() }

// TerminalReopenBudget returns the process-wide shared reopen budget across all terminals and streams.
func (e *Engine) TerminalReopenBudget() *linkcore.Budget { return &e.budget }

// Calendar returns the current local calendar boundaries.
func (e *Engine) Calendar() lists.Calendar { return e.w.Cal }

// HandleEvent processes sync-level fields of ev (clocks, entropy, lifecycle, network,
// timers, cache, auth, security, stream, RPC, commands, watch, pin, route/schedule hints).
// It returns whether the event was consumed by sync (ui-screen events return false).
func (e *Engine) HandleEvent(ev *corev1.Event) (consumed bool, res StepResult) {
	return e.handleEvent(ev)
}

func (e *Engine) restoreStepCtx(prev *StepContext) { e.activeStepCtx = prev }

func (e *Engine) handleEvent(ev *corev1.Event) (consumed bool, res StepResult) {
	ctx := newStepContext()
	e.activeStepCtx = ctx
	defer e.restoreStepCtx(nil)
	e.entropyNeedRequested = false
	if ev == nil {
		return false, StepResult{}
	}
	var cal *corev1.LocalCalendar
	if c := ev.GetLifecycle().GetClockUpdated(); c != nil {
		cal = c
	}
	e.advanceClocks(ev.NowMs, ev.MonoMs, cal)
	e.expireDisplayGraceOnClock(ctx)
	e.flushPendingSyncDone(ctx)
	e.entropy.PushLegacy(ev.RandomIds, ev.UnitFloats)
	if ep := ev.GetLifecycle().GetEntropyProvided(); ep != nil {
		e.entropy.PushLegacy(ep.RandomIds, ep.UnitFloats)
		if len(ep.RandomBytes) > 0 {
			e.entropy.Append(ep.RandomBytes)
			e.handleDirectRandomBytes(ctx, ep.RandomBytes)
			e.emitSecurityEffects(ctx, e.secEngine.FlushEntropy())
			e.resumeEntropyWaitingTerminals(ctx)
		}
		e.maybeRequestEntropy(ctx)
		return true, e.finishStep(ctx)
	}
	if cal != nil {
		e.checkLeaseClock(ctx)
		ctx.Dirty.MarkCalendar()
		return true, e.finishStep(ctx)
	}

	consumed = true
	switch d := ev.GetDomain().(type) {
	case *corev1.Event_Lifecycle:
		switch k := d.Lifecycle.GetEvent().(type) {
		case *corev1.LifecycleEvent_SyncLifecycle:
			e.handleLifecycle(ctx, k.SyncLifecycle)
		case *corev1.LifecycleEvent_NetworkChanged:
			e.handleNetworkChanged(ctx, k.NetworkChanged)
		case *corev1.LifecycleEvent_TimerFired:
			if k.TimerFired != nil && isAppTimerKind(k.TimerFired.Kind) {
				consumed = false
			} else {
				e.handleTimerFired(ctx, k.TimerFired)
			}
		case *corev1.LifecycleEvent_CacheBootstrapLoaded:
			e.handleCacheBootstrapLoaded(ctx, k.CacheBootstrapLoaded)
		case *corev1.LifecycleEvent_CacheEventsLoaded:
			e.handleCacheEventsLoaded(ctx, k.CacheEventsLoaded)
		default:
			consumed = false
		}
	case *corev1.Event_Session:
		switch k := d.Session.GetEvent().(type) {
		case *corev1.SessionEvent_SessionWatch:
			e.handleSessionWatch(ctx, k.SessionWatch)
		default:
			consumed = false
		}
	case *corev1.Event_Media:
		switch k := d.Media.GetEvent().(type) {
		case *corev1.MediaEvent_SessionFetchImage:
			e.handleSessionFetchImage(ctx, k.SessionFetchImage)
		default:
			consumed = false
		}
	case *corev1.Event_Transport:
		switch k := d.Transport.GetEvent().(type) {
		case *corev1.TransportEvent_StreamReady:
			e.handleStreamReady(ctx, k.StreamReady)
		case *corev1.TransportEvent_StreamClosed:
			e.handleStreamClosed(ctx, k.StreamClosed)
		case *corev1.TransportEvent_StreamRawFrame:
			e.handleStreamRawFrame(ctx, k.StreamRawFrame)
		case *corev1.TransportEvent_CommandOutcome:
			e.handleCommandOutcome(ctx, k.CommandOutcome)
		case *corev1.TransportEvent_RelayRpcResult:
			e.handleRelayRpcResult(ctx, k.RelayRpcResult)
		case *corev1.TransportEvent_RefreshDevices:
			e.startRefreshDevices(ctx, true)
		case *corev1.TransportEvent_PushRpc:
			e.handlePushRpcAction(ctx, k.PushRpc)
		case *corev1.TransportEvent_TransportConfig:
			e.handleTransportConfig(ctx, k.TransportConfig)
		case *corev1.TransportEvent_DirectPreferencesLoaded:
			e.handleDirectPreferencesLoaded(ctx, k.DirectPreferencesLoaded)
		case *corev1.TransportEvent_DirectPcCreated:
			e.handleDirectPcCreated(ctx, k.DirectPcCreated)
		case *corev1.TransportEvent_DirectPcDescription:
			e.handleDirectPcDescription(ctx, k.DirectPcDescription)
		case *corev1.TransportEvent_DirectPcRemoteSet:
			e.handleDirectPcRemoteSet(ctx, k.DirectPcRemoteSet)
		case *corev1.TransportEvent_DirectPcCandidatesAdded:
			e.handleDirectPcCandidatesAdded(ctx, k.DirectPcCandidatesAdded)
		case *corev1.TransportEvent_DirectPcLocalCandidate:
			e.handleDirectPcLocalCandidate(ctx, k.DirectPcLocalCandidate)
		case *corev1.TransportEvent_DirectPcState:
			e.handleDirectPcState(ctx, k.DirectPcState)
		case *corev1.TransportEvent_DirectPcStunError:
			e.handleDirectPcStunError(ctx, k.DirectPcStunError)
		case *corev1.TransportEvent_DirectPcClosed:
			e.handleDirectPcClosed(ctx, k.DirectPcClosed)
		case *corev1.TransportEvent_DirectPcProbeReceived:
			e.handleDirectPcProbeReceived(ctx, k.DirectPcProbeReceived)
		case *corev1.TransportEvent_DirectDcState:
			e.handleDirectDcState(ctx, k.DirectDcState)
		case *corev1.TransportEvent_DirectDcStats:
			e.handleDirectDcStats(ctx, k.DirectDcStats)
		case *corev1.TransportEvent_DirectRetryNow:
			e.handleDirectRetryNow(ctx, k.DirectRetryNow)
		case *corev1.TransportEvent_TerminalOpen:
			e.handleTerminalOpen(ctx, k.TerminalOpen)
		case *corev1.TransportEvent_TerminalClose:
			e.handleTerminalClose(ctx, k.TerminalClose)
		case *corev1.TransportEvent_TerminalSocket:
			e.handleTerminalSocket(ctx, k.TerminalSocket)
		case *corev1.TransportEvent_TerminalInboundBytes:
			e.handleTerminalInboundBytes(ctx, k.TerminalInboundBytes)
		case *corev1.TransportEvent_TerminalInput:
			e.handleTerminalInput(ctx, k.TerminalInput)
		case *corev1.TransportEvent_TerminalConfirmRebuild:
			e.handleTerminalConfirmRebuild(ctx, k.TerminalConfirmRebuild)
		case *corev1.TransportEvent_DirectDcMessageReceived:
			e.handleDirectDcMessageReceived(ctx, k.DirectDcMessageReceived)
		case *corev1.TransportEvent_DirectDcSendResult:
			e.handleDirectDcSendResult(ctx, k.DirectDcSendResult)
		default:
			consumed = false
		}
	case *corev1.Event_Security:
		switch k := d.Security.GetEvent().(type) {
		case *corev1.SecurityEvent_SecurityConfig:
			e.handleSecurityConfig(ctx, k.SecurityConfig)
		case *corev1.SecurityEvent_SecurityKeySigned:
			e.handleSecurityKeySigned(ctx, k.SecurityKeySigned)
		case *corev1.SecurityEvent_SecurityKeyAgreed:
			e.handleSecurityKeyAgreed(ctx, k.SecurityKeyAgreed)
		case *corev1.SecurityEvent_SecurityCryptoBatchDone:
			e.handleSecurityCryptoBatchDone(ctx, k.SecurityCryptoBatchDone)
		case *corev1.SecurityEvent_SecurityKeyGenerated:
			e.handleSecurityKeyGenerated(ctx, k.SecurityKeyGenerated)
		case *corev1.SecurityEvent_SecurityKeyEncapsulated:
			e.handleSecurityKeyEncapsulated(ctx, k.SecurityKeyEncapsulated)
		case *corev1.SecurityEvent_SecurityStorageResult:
			e.handleSecurityStorageResult(ctx, k.SecurityStorageResult)
		case *corev1.SecurityEvent_SecurityForeground:
			e.handleSecurityForeground(ctx, k.SecurityForeground)
		case *corev1.SecurityEvent_SecurityAction:
			e.handleSecurityWorkflowAction(ctx, k.SecurityAction)
		case *corev1.SecurityEvent_SecurityOpenNotify:
			e.handleSecurityOpenNotify(ctx, k.SecurityOpenNotify)
		case *corev1.SecurityEvent_SeedDemoWorld:
			e.handleSeedDemoWorld(ctx, k.SeedDemoWorld)
		default:
			consumed = false
		}
	default:
		consumed = false
	}
	return consumed, e.finishStep(ctx)
}

func (e *Engine) finishStep(ctx *StepContext) StepResult {
	e.drainDirectQuality(ctx)
	e.refreshWorld()
	e.detectConnectionChange(ctx)
	return finalizeResult(ctx)
}

func finalizeResult(ctx *StepContext) StepResult {
	return StepResult{
		Effects:                   ctx.Raw,
		Dirty:                     ctx.Dirty,
		Settled:                   ctx.Settled,
		HealthzProbeResults:       ctx.HealthzProbeResults,
		ExitPushUnregisterDone:    ctx.ExitPushUnregisterDone,
		OpenedScheduleCaches:      ctx.OpenedScheduleCaches,
		DeliveredTermHistoryPages: ctx.DeliveredTermHistoryPages,
		RemovedSessions:           ctx.RemovedSessions,
		RemovedMachines:           ctx.RemovedMachines,
		DemoSessionsReplaced:      ctx.DemoSessionsReplaced,
		DemoMachinesReplaced:      ctx.DemoMachinesReplaced,
		NetworkChanged:            ctx.NetworkChanged,
		SecurityWorkflowMeta:      ctx.SecurityWorkflowMeta,
		SecurityNotifyOutcomes:    ctx.SecurityNotifyOutcomes,
		SecurityBootstrapError:    ctx.SecurityBootstrapError,
		QualityRecords:            ctx.QualityRecords,
	}
}

// NextID allocates the next deterministic ID from the engine entropy pool.
func (e *Engine) NextID(ctx *StepContext) string {
	return e.nextID(ctx)
}
