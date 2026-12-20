package security

import (
	"bytes"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"

	"github.com/Lewin671/remote-agent/clientcore/domain/entropy"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

const (
	loginContext       = devicesec.LoginContext
	registerContext    = devicesec.RegisterContext
	recoveryCtxPrefix  = "ra3/recovery-context\x00"
	recoveryDonePrefix = "ra3/recovery-complete\x00"

	dayMs                          int64 = 24 * 60 * 60 * 1000
	halfDayMs                      int64 = 12 * 60 * 60 * 1000
	maxPairWindowMs                int64 = 5 * 60 * 1000
	maxPairWindowSlack             int64 = 5 * 1000
	pairPollIntervalMs             int64 = 1000
	pairJoinApprovedPollIntervalMs int64 = 1200
	pairInitJoinedPollIntervalMs   int64 = 1200
	pairInitMetaPollIntervalMs     int64 = 1000
	pairInitMetaMaxPolls                 = 15
	pairInitDeliveryPollIntervalMs int64 = 1200
	recoveryPollSlowIntervalMs     int64 = 30_000
	recoveryPollFastIntervalMs     int64 = 2_000
	recoveryPollFastThresholdMs    int64 = 10_000
)

// DeviceOfferInfo carries verified client device metadata from sync directory.
type DeviceOfferInfo struct {
	ID         string
	Kind       v1.DeviceKind
	RecoveryEd []byte
	Meta       *v1.DeviceMeta
	MetaRev    uint64
	LastSeenMs int64
}

type wfError struct {
	reason    WorkflowReason
	raw       string
	code      string
	retryable bool
	uncertain bool
	action    string
}

func (e *wfError) Error() string {
	if e == nil {
		return ""
	}
	if e.raw != "" {
		return e.raw
	}
	if e.code != "" {
		return "security: " + e.code
	}
	return "security error"
}

//go:noinline
func newWfError(code string, reason WorkflowReason) *wfError {
	return &wfError{code: code, reason: reason, retryable: true}
}

//go:noinline
func newRawWfError(code, raw string) *wfError {
	return &wfError{code: code, raw: raw, retryable: true}
}

//go:noinline
func fatalWfError(code string, reason WorkflowReason, action string) *wfError {
	return &wfError{code: code, reason: reason, retryable: false, action: action}
}

type rpcError struct {
	code           int32
	msg            string
	network        bool
	unresolvedHost bool
	detail         *v1.RelayErrorDetail
}

func (e *rpcError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	return "rpc failed"
}

func (e *rpcError) relayReason() v1.RelayErrorReason {
	if e == nil || e.detail == nil || !isKnownRelayErrorReason(e.detail.Reason) {
		return v1.RelayErrorReason_RELAY_ERROR_REASON_UNSPECIFIED
	}
	return e.detail.Reason
}

func (e *rpcError) isTokenInvalid() bool {
	if e == nil {
		return false
	}
	if r := e.relayReason(); r != v1.RelayErrorReason_RELAY_ERROR_REASON_UNSPECIFIED {
		return r == v1.RelayErrorReason_RELAY_ERROR_REASON_TOKEN_INVALID
	}
	return e.code == connectCodeUnauthenticated
}

func (e *rpcError) isSignupPowRequired() bool {
	if e == nil {
		return false
	}
	if r := e.relayReason(); r != v1.RelayErrorReason_RELAY_ERROR_REASON_UNSPECIFIED {
		return r == v1.RelayErrorReason_RELAY_ERROR_REASON_SIGNUP_POW_REQUIRED
	}
	return e.code == connectCodeFailedPrecondition
}

func (e *rpcError) isCreateInitLoginMissing() bool {
	if e == nil {
		return false
	}
	if r := e.relayReason(); r != v1.RelayErrorReason_RELAY_ERROR_REASON_UNSPECIFIED {
		return r == v1.RelayErrorReason_RELAY_ERROR_REASON_LOGIN_FAILED
	}
	return e.code == connectCodePermissionDenied || e.code == connectCodeNotFound || e.code == connectCodeUnauthenticated
}

func (e *rpcError) isRetainedLoginDenied() bool {
	if e == nil {
		return false
	}
	if r := e.relayReason(); r != v1.RelayErrorReason_RELAY_ERROR_REASON_UNSPECIFIED {
		return r == v1.RelayErrorReason_RELAY_ERROR_REASON_LOGIN_FAILED ||
			r == v1.RelayErrorReason_RELAY_ERROR_REASON_DEVICE_NOT_MEMBER ||
			r == v1.RelayErrorReason_RELAY_ERROR_REASON_ACCOUNT_SUSPENDED
	}
	return e.code == connectCodePermissionDenied
}

func (e *rpcError) isPairingGone() bool {
	if e == nil {
		return false
	}
	if r := e.relayReason(); r != v1.RelayErrorReason_RELAY_ERROR_REASON_UNSPECIFIED {
		return r == v1.RelayErrorReason_RELAY_ERROR_REASON_PAIRING_INVALID_OR_EXPIRED
	}
	return e.code == connectCodeNotFound
}

func (e *rpcError) isJoinPairingGone() bool {
	if e == nil {
		return false
	}
	if r := e.relayReason(); r != v1.RelayErrorReason_RELAY_ERROR_REASON_UNSPECIFIED {
		return r == v1.RelayErrorReason_RELAY_ERROR_REASON_PAIRING_INVALID_OR_EXPIRED ||
			r == v1.RelayErrorReason_RELAY_ERROR_REASON_DEVICE_NOT_MEMBER ||
			r == v1.RelayErrorReason_RELAY_ERROR_REASON_ACCOUNT_SUSPENDED
	}
	return e.code == connectCodeNotFound || e.code == connectCodePermissionDenied
}

func (e *rpcError) isDeliveryFallback() bool {
	if e == nil {
		return false
	}
	if r := e.relayReason(); r != v1.RelayErrorReason_RELAY_ERROR_REASON_UNSPECIFIED {
		return r == v1.RelayErrorReason_RELAY_ERROR_REASON_PAIRING_INVALID_OR_EXPIRED
	}
	return e.code == connectCodeNotFound || e.code == connectCodeFailedPrecondition || e.code == connectCodeCanceled
}

func (e *rpcError) isResumeRegFallbackLogin() bool {
	if e == nil {
		return false
	}
	if r := e.relayReason(); r != v1.RelayErrorReason_RELAY_ERROR_REASON_UNSPECIFIED {
		// Definite non-duplicate rejections should surface directly rather than
		// falling back to a login probe.
		return false
	}
	return e.code == connectCodeAlreadyExists || e.code == connectCodePermissionDenied
}

type codeDraft struct {
	kind             PendingOpKind   // PendingOpKindState (recovery rotation / PQ upgrade) or PendingOpKindOffer
	action           PendingOpAction // PendingOpActionRecovery, PendingOpActionUpgradePQ, or PendingOpActionNone
	parent           [32]byte
	recoveryEd       []byte
	recoveryPQHash   [32]byte
	recoveryPQPub    []byte
	storagePersisted bool
}

type initiatorPairingSession struct {
	pairingID             string
	pairingVersion        uint32 // 1 = classic X25519; 2 = PQ hybrid KEM
	code                  string
	url                   string
	server                string
	expiresMs             int64
	ephemSlot             string
	ephemMLKemSlot        string
	ephemPub              []byte // 32 B X25519 (v1) or 1216 B hybrid (v2)
	initNonce             [32]byte
	commit                []byte
	trust                 []byte
	replacesDeviceID      string
	joined                bool
	approved              bool
	delivered             bool
	candidateID           string
	candidateEd           []byte
	candidateX            []byte
	candidateMLKEM        []byte
	joinerKemEnc          []byte
	joinerNonce           []byte
	candidateKind         v1.DeviceKind
	sasEmoji              []string
	pairKey               []byte
	joinerMetaReceived    bool
	joinerMeta            *v1.DeviceMeta
	replacementCandidates []*corev1.SecurityPairingReplacementCandidate
	removeDeviceIDs       []string
}

type joinerPairingSession struct {
	pairingID      string
	pairingVersion uint32 // 1 = classic X25519; 2 = PQ hybrid KEM
	server         string
	code           string
	commitHint     []byte
	commit         []byte
	existingRepair bool
	replace        bool
	platform       string
	description    string
	ephemSlot      string
	ephemPub       []byte
	initPub        []byte // v2 pre-committed pk_I (1216 B)
	initTrustRaw   []byte // v2 pre-committed trust bytes
	joinerKemEnc   []byte // v2 enc (1120 B)
	joinerKemSS    []byte // v2 exported 32 B ss
	joinerNonce    [32]byte
	edSlot         string
	xSlot          string
	mlkemSlot      string
	edPublic       []byte
	xPublic        []byte
	mlkemPublic    []byte
	reusesDeviceEd bool
	candidateToken string
	trust          devicesec.Pin
	approver       string
	sasEmoji       []string
	sasConfirmed   bool
	pairKey        []byte
	registering    bool
}

type storageReply struct {
	found               bool
	revision            string
	data                []byte
	conflict            bool
	entries             []*corev1.SecurityStorageEntry
	hasDeviceEd         bool
	deviceEdPub         []byte
	hasDeviceX          bool
	deviceXPub          []byte
	hasDeviceMLKem      bool
	deviceMLKemPub      []byte
	hasDeviceMLDSA      bool
	deviceMLDSAPub      []byte
	legacyCleared       bool
	loginToken          string
	loginTokenExpiresMs int64
}

// ActivePollKind identifies which security poll currently owns TIMER_KIND_SECURITY_POLL.
type ActivePollKind int

const (
	PollNone ActivePollKind = iota
	PollJoinRevealed
	PollJoinApproved
	PollInitiatorJoined
	PollInitiatorJoinerMeta
	PollInitiatorDelivery
	PollRecoveryWindow
)

type syncWaiter struct {
	target  taskTarget
	hasSink bool
	sinkTag uint64
}

type activePoll struct {
	kind          ActivePollKind
	pairingID     string
	actionID      uint64
	metaPollCount int
	inFlight      bool
	readyMs       int64
}

// PollUpdate delivers structured progress from managed TIMER_KIND_SECURITY_POLL ticks to upper layers.
type PollUpdate struct {
	Kind      ActivePollKind
	PairingID string
	Pairing   *corev1.SecurityPairingInfo
	Recovery  *RecoveryInfo
	Delivered bool
	MetaDone  bool
	Err       error
	Meta      WorkflowMeta
	ErrCode   corev1.SecurityErrorCode
	Retryable bool
	Uncertain bool
}

// PollObserver receives progress updates from managed security polls.
type PollObserver interface {
	OnSecurityPollUpdate(u PollUpdate)
	OnSecurityDevicesMayHaveChanged()
}

type workflowState struct {
	server             string
	foreground         bool
	fgGen              uint64
	bootstrapped       bool
	bootstrapInvalid   bool
	bootstrapErrReason WorkflowReason
	bootstrapError     string
	legacyRepairNotice bool

	cachedToken        string
	tokenExpiresMs     int64
	tokenWarmAttempted bool
	warmTokenInFlight  bool
	inFlightLogin      *loginTokenTask
	loginWaiters       []authTokenWaiter
	accountGen         uint64

	record             *PersistedRecord
	recordRev          string
	pendingOp          *PersistedOperation
	pendingOpRev       string
	regIntent          *PersistedRegistrationIntent
	regIntentRev       string
	publicProfiles     map[string]*PersistedPublicProfile // by PublicProfileStorageKey
	deviceEdPresent    bool
	deviceEdPub        []byte
	deviceXPresent     bool
	deviceXPub         []byte
	deviceMLKemPresent bool
	deviceMLKemPub     []byte
	deviceMLDSAPresent bool
	deviceMLDSAPub     []byte

	pqBindInFlight     bool
	pqBindWaiters      []pqBindWaiter
	relayPQUnsupported bool
	pqReadiness        *PQReadinessInfo

	codeDraft          *codeDraft
	opBusy             bool
	activeOpActionID   uint64
	pumpingOps         bool
	removingOldDevices bool
	clearing           bool
	deletingAccount    bool
	opQueue            []queuedOp

	lastLeaseRenewAttemptMs int64
	recoveryStatusStale     bool
	syncInFlight            bool
	syncWaiters             []syncWaiter

	onStateChanged func()
	asyncSink      AsyncSink
	pollObserver   PollObserver
	devicesSnap    []DeviceOfferInfo

	initPairings map[string]*initiatorPairingSession
	joinPairings map[string]*joinerPairingSession
	joinStartGen uint64
	activePoll   *activePoll

	emitEffect  map[uint64]int
	completed   []WorkflowResult
	entropyWait []entropyTaskWait
	seqCounter  uint64
}

//go:noinline
func (e *Engine) ensureWF() *workflowState {
	if e.wf == nil {
		e.wf = &workflowState{
			foreground:     true,
			fgGen:          1,
			publicProfiles: make(map[string]*PersistedPublicProfile),
			initPairings:   make(map[string]*initiatorPairingSession),
			joinPairings:   make(map[string]*joinerPairingSession),
			emitEffect:     make(map[uint64]int),
		}
	}
	return e.wf
}

func (e *Engine) nextWorkflowToken() string {
	wf := e.ensureWF()
	wf.seqCounter++
	var b [16]byte
	if _, err := e.entropy.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	if id, ok := e.entropy.TakeID(); ok {
		return id
	}
	return "wf-" + u64Str(wf.seqCounter)
}

func u64Str(v uint64) string { return strconv.FormatUint(v, 10) }

// SetNetworkGeneration records the latest network generation from sync lifecycle/network transitions.
func (e *Engine) SetNetworkGeneration(gen uint64) {
	if gen > e.netGen {
		e.netGen = gen
		e.reprobeRelayPQ()
		if e.wf != nil && e.wf.inFlightLogin != nil {
			e.wf.inFlightLogin.resetForNetworkChange(e)
		}
	}
}

// InvalidateAccountAuth advances the account auth generation, clears any cached login token,
// cancels in-flight shared login/warm-token work, and fails queued waiters without emitting
// SecurityTokenUpdatedEffect so late RPCs from an outgoing account cannot write stale tokens.
func (e *Engine) InvalidateAccountAuth() []*corev1.Effect {
	e.invalidateAccountAuthLocked()
	return e.DrainEffects()
}

func (e *Engine) invalidateAccountAuthLocked() {
	wf := e.ensureWF()
	wf.accountGen++
	wf.cachedToken, wf.tokenExpiresMs = "", 0
	wf.tokenWarmAttempted = false
	wf.warmTokenInFlight = false
	if wf.inFlightLogin != nil {
		t := wf.inFlightLogin
		wf.inFlightLogin = nil
		t.canceled = true
		e.cancelRPC(t.currentRpcOpID)
		t.currentRpcOpID = 0
	}
	if len(wf.loginWaiters) > 0 {
		waiters := wf.loginWaiters
		wf.loginWaiters = nil
		for _, w := range waiters {
			if w.hasSink {
				if wf.asyncSink != nil {
					wf.asyncSink.OnAuthTokenDone(w.sinkTag, AuthTokenResult{ErrorCode: "canceled", Error: "stopped"})
				}
			} else if w.target.kind != targetNone {
				e.failTarget(w.target, devicesec.ErrStale)
			}
		}
	}
}

// SetPollObserver registers an observer for managed security poll progress.
func (e *Engine) SetPollObserver(obs PollObserver) { e.ensureWF().pollObserver = obs }

// SetForeground updates foreground visibility and invalidates captured foreground checks when hidden.
func (e *Engine) SetForeground(fg bool) {
	wf := e.ensureWF()
	if wf.foreground == fg {
		return
	}
	wf.foreground = fg
	if !fg {
		wf.fgGen++
		if wf.activePoll != nil {
			e.cancelSecurityPollTimer()
		}
		return
	}
	if wf.activePoll != nil {
		if !wf.activePoll.inFlight {
			e.runActivePollTick()
		}
		return
	}
	if wf.pendingOp != nil && len(wf.pendingOp.Delivery) > 0 {
		pid := ""
		if wf.pendingOp.Pair != nil {
			pid = wf.pendingOp.Pair.PairingID
		}
		e.startInitiatorDeliveryPoll(pid)
	}
}

// HandleForeground updates foreground visibility and returns any timer/poll effects.
func (e *Engine) HandleForeground(nowMs int64, fg bool) []*corev1.Effect {
	e.touchNow(nowMs)
	e.SetForeground(fg)
	return e.DrainEffects()
}

// SetStateChangedCallback registers a hook invoked whenever verified security state installs or clears.
func (e *Engine) SetStateChangedCallback(fn func()) { e.ensureWF().onStateChanged = fn }

// SetAsyncSink registers a closure-free sink for async Engine callbacks.
func (e *Engine) SetAsyncSink(s AsyncSink) { e.ensureWF().asyncSink = s }

func (e *Engine) notifyStateChanged() {
	wf := e.ensureWF()
	if wf.onStateChanged != nil {
		wf.onStateChanged()
	} else if wf.asyncSink != nil {
		wf.asyncSink.OnSecurityStateChanged()
	}
}

// SetDeviceDirectory updates the verified client device directory known from sync.
func (e *Engine) SetDeviceDirectory(devices []DeviceOfferInfo) {
	e.ensureWF().devicesSnap = slices.Clone(devices)
}

// HasWorkflowBootstrapped reports whether the core-driven v4 workflow storage bootstrap has completed.
func (e *Engine) HasWorkflowBootstrapped() bool { return e.wf != nil && e.wf.bootstrapped }

// SetAuthToken seeds an externally obtained bearer token into the workflow state.
func (e *Engine) SetAuthToken(token string, expiresMs int64) {
	wf := e.ensureWF()
	wf.cachedToken, wf.tokenExpiresMs = token, expiresMs
	if token != "" {
		wf.tokenWarmAttempted = true
	}
}

// ClearAuthToken discards any cached login token and notifies shells via SecurityTokenUpdatedEffect.
func (e *Engine) ClearAuthToken() []*corev1.Effect {
	wf := e.ensureWF()
	if wf.cachedToken != "" || wf.tokenExpiresMs != 0 {
		wf.cachedToken = ""
		wf.tokenExpiresMs = 0
		e.emitTokenUpdated("", 0, true)
	}
	return e.DrainEffects()
}

// CancelAuthToken cancels any in-flight shared login RPC and drops pending sink waiters.
func (e *Engine) CancelAuthToken() []*corev1.Effect {
	wf := e.ensureWF()
	if wf.inFlightLogin != nil {
		t := wf.inFlightLogin
		wf.inFlightLogin = nil
		t.canceled = true
		e.cancelRPC(t.currentRpcOpID)
		t.currentRpcOpID = 0
	}
	wf.warmTokenInFlight = false
	if len(wf.loginWaiters) > 0 {
		waiters := wf.loginWaiters
		wf.loginWaiters = nil
		for _, w := range waiters {
			if w.hasSink {
				if wf.asyncSink != nil {
					wf.asyncSink.OnAuthTokenDone(w.sinkTag, AuthTokenResult{ErrorCode: "canceled", Error: "stopped"})
				}
			} else if w.target.kind != targetNone {
				e.failTarget(w.target, &rpcError{code: connectCodeCanceled, msg: "stopped"})
			}
		}
	}
	return e.DrainEffects()
}

// EnsureAuthTokenTag resolves a valid login token (reusing cached/persisted token outside the
// 24h refresh margin, or coalescing a single-flight GetChallenge -> Sign -> Login round).
func (e *Engine) EnsureAuthTokenTag(nowMs int64, forceLogin bool, timeoutMs int64, tag uint64) []*corev1.Effect {
	e.touchNow(nowMs)
	e.ensureAuthToken(forceLogin, timeoutMs, authTokenWaiter{hasSink: true, sinkTag: tag})
	return e.DrainEffects()
}

// FlushEntropy delivers buffered OS entropy to any pending workflow entropy waiters.
func (e *Engine) FlushEntropy() []*corev1.Effect {
	wf := e.wf
	if wf == nil || len(wf.entropyWait) == 0 {
		return nil
	}
	var remaining []entropyTaskWait
	ready := wf.entropyWait
	wf.entropyWait = nil
	for i, w := range ready {
		if e.entropy.Avail() >= w.need {
			if w.task != nil {
				e.stepTask(w.task, &secEvent{kind: evEntropy, tag: w.tag})
			}
		} else {
			remaining = append(remaining, ready[i:]...)
			e.emitEntropyNeed(w.need)
			break
		}
	}
	if len(remaining) > 0 {
		wf.entropyWait = append(remaining, wf.entropyWait...)
	}
	return e.DrainEffects()
}

func (e *Engine) emitEntropyNeed(minBytes int) {
	e.out = append(e.out, lifecycleEff(&corev1.LifecycleEffect{Effect: &corev1.LifecycleEffect_RequestEntropy{RequestEntropy: &corev1.RequestEntropyEffect{MinRandomBytes: int32(max(minBytes, entropy.RefillBytes))}}}))
}

func (e *Engine) readRandom(dst []byte) bool {
	_, err := e.entropy.Read(dst)
	return err == nil
}

//go:noinline
func (e *Engine) reqKeyDiscard(kind corev1.SecurityKeyKind, slot string) {
	e.out = append(e.out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_SecurityKeyDiscard{SecurityKeyDiscard: &corev1.SecurityKeyDiscardEffect{KeyKind: kind, Slot: slot}}}))
}

// HandleKeyGenerated dispatches key generation completion.
func (e *Engine) HandleKeyGenerated(nowMs int64, ev *corev1.SecurityKeyGeneratedEvent) []*corev1.Effect {
	if ev == nil {
		return e.finishTaskEv(nowMs, 0, "", secEvent{})
	}
	return e.finishTaskEv(nowMs, ev.OpId, ev.Error, secEvent{kind: evKeyGen, bytes: ev.PublicKey})
}

// HandleKeyEncapsulated dispatches KEM encapsulation completion.
func (e *Engine) HandleKeyEncapsulated(nowMs int64, ev *corev1.SecurityKeyEncapsulatedEvent) []*corev1.Effect {
	if ev == nil {
		return e.finishTaskEv(nowMs, 0, "", secEvent{})
	}
	return e.finishTaskEv(nowMs, ev.OpId, ev.Error, secEvent{kind: evEncap, encap: ev.Pairs})
}

// HandleStorageResult dispatches v4 persistence completion.
func (e *Engine) HandleStorageResult(nowMs int64, ev *corev1.SecurityStorageResultEvent) []*corev1.Effect {
	e.touchNow(nowMs)
	if ev == nil {
		return nil
	}
	if w, ok := e.takeTask(ev.OpId); ok && w.task != nil {
		var err error
		if ev.Error != "" {
			err = newRawWfError("storage", ev.Error)
		} else if ev.Conflict {
			err = devicesec.ErrStale
		}
		e.stepTask(w.task, &secEvent{
			kind: evStorage, tag: w.tag, err: err,
			storage: &storageReply{
				found: ev.Found, revision: ev.Revision, data: ev.Data, conflict: ev.Conflict, entries: ev.Entries,
				hasDeviceEd: ev.HasDeviceEd, deviceEdPub: ev.DeviceEdPub, hasDeviceX: ev.HasDeviceX, deviceXPub: ev.DeviceXPub,
				hasDeviceMLKem: ev.HasDeviceMlkem, deviceMLKemPub: ev.DeviceMlkemPub, hasDeviceMLDSA: ev.HasDeviceMldsa, deviceMLDSAPub: ev.DeviceMldsaPub,
				legacyCleared: ev.LegacyCleared,
				loginToken:    ev.LoginToken, loginTokenExpiresMs: ev.LoginTokenExpiresMs,
			},
		})
	}
	return e.DrainEffects()
}

// HandleRelayRpcResult dispatches unified RelayRpcResultEvent completions belonging to security tasks.
func (e *Engine) HandleRelayRpcResult(nowMs int64, rawEv *corev1.RelayRpcResultEvent) []*corev1.Effect {
	e.touchNow(nowMs)
	ev := NormalizeRelayRpcResult(rawEv)
	if ev == nil {
		return nil
	}
	if w, ok := e.takeTask(ev.OpID); ok && w.task != nil {
		se := &secEvent{kind: evRPC, tag: w.tag, bytes: ev.ResponseBytes}
		if ev.DiagnosticMessage != "" || ev.ConnectCode != 0 || ev.NetworkError || ev.UnresolvedHost || len(ev.ErrorDetails) > 0 {
			rErr := &rpcError{
				code:           ev.ConnectCode,
				msg:            ev.DiagnosticMessage,
				network:        ev.NetworkError,
				unresolvedHost: ev.UnresolvedHost,
				detail:         ParseRelayErrorDetail(ev.ErrorDetails),
			}
			se.rpcErr, se.err = rErr, rErr
		}
		e.stepTask(w.task, se)
	}
	return e.DrainEffects()
}

//go:noinline
func (e *Engine) checkFG(capturedGen uint64) error {
	wf := e.ensureWF()
	if !wf.foreground || wf.fgGen != capturedGen {
		return fatalWfError("foreground", WorkflowReasonPagePaused, "")
	}
	return nil
}

//go:noinline
func unpackProtoStates(list []*v1.SecurityState) ([][]byte, [][]byte, error) {
	rawStates, rawProofs := make([][]byte, 0, len(list)), make([][]byte, 0, len(list))
	for _, ss := range list {
		if ss == nil || len(ss.State) == 0 {
			return nil, nil, devicesec.ErrInvalid
		}
		rawStates, rawProofs = append(rawStates, ss.State), append(rawProofs, ss.Recovery)
	}
	return rawStates, rawProofs, nil
}

//go:noinline
func (e *Engine) emitActionResult(actionID uint64, res *WorkflowResult, err error) {
	if actionID == 0 {
		return
	}
	if res == nil {
		res = &WorkflowResult{}
	}
	res.ID, res.Status, res.Ok = actionID, e.BuildWorkflowStatus(), err == nil
	var meta WorkflowMeta
	if res.ExitAdvice != nil {
		switch {
		case res.ExitAdvice.Unresolved:
			meta.ExitReason = ExitAdviceUnresolvedOp
		case res.ExitAdvice.Authority:
			meta.ExitReason = ExitAdviceOnlyManagingClient
		default:
			meta.ExitReason = ExitAdviceDefault
		}
	}
	if err != nil {
		meta, res.ErrorCode, res.Retryable, res.Uncertain, res.ErrorAction = classifyWorkflowError(err, meta)
	}
	res.Meta = meta
	wf := e.ensureWF()
	if n := wf.emitEffect[actionID]; n > 0 {
		if n == 1 {
			delete(wf.emitEffect, actionID)
		} else {
			wf.emitEffect[actionID] = n - 1
		}
		e.recordWorkflowMeta(actionID, meta)
		e.out = append(e.out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_SecurityWorkflowResult{SecurityWorkflowResult: res.ToProtoEffect()}}))
		return
	}
	wf.completed = append(wf.completed, *res)
}

//go:noinline
func (e *Engine) emitStatusChanged() {
	e.out = append(e.out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_SecurityStatusChanged{SecurityStatusChanged: &corev1.SecurityStatusChangedEffect{Status: e.BuildWorkflowStatus()}}}))
}

// BuildWorkflowStatus returns the unified security workflow & identity status for shell UIs.
// BootstrapError returns the structured error metadata from the latest security bootstrap.
func (e *Engine) BootstrapError() BootstrapErrorMeta {
	if e == nil || e.wf == nil {
		return BootstrapErrorMeta{}
	}
	return BootstrapErrorMeta{Reason: e.wf.bootstrapErrReason, Raw: e.wf.bootstrapError}
}

func (e *Engine) BuildWorkflowStatus() *corev1.SecurityWorkflowStatus {
	wf := e.ensureWF()
	st := &corev1.SecurityWorkflowStatus{
		LegacyRepairNotice: wf.legacyRepairNotice, Server: wf.server, DeviceId: e.selfDeviceID, AccountId: e.account,
	}
	switch {
	case !wf.bootstrapped:
		st.Bootstrap = corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_UNSPECIFIED
	case wf.pendingOp != nil && wf.pendingOp.Kind == PendingOpKindCreate:
		st.Bootstrap = corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_PENDING_CREATE
	case wf.pendingOp != nil && wf.pendingOp.Kind == PendingOpKindRecovery:
		st.Bootstrap = corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_PENDING_RECOVERY
	case wf.regIntent != nil:
		st.Bootstrap = corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_PENDING_REGISTRATION
	case wf.bootstrapInvalid:
		st.Bootstrap = corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_INVALID
	case e.isClockSkewed(e.lastNowMs):
		st.Bootstrap = corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_CLOCK_SKEWED
	case e.loaded && e.hasHead && !e.isMember:
		st.Bootstrap = corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_REMOVED
	case e.loaded && e.hasHead:
		st.Bootstrap = corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_READY
	default:
		st.Bootstrap = corev1.SecurityBootstrapKind_SECURITY_BOOTSTRAP_KIND_EMPTY
	}

	if wf.record != nil && e.hasHead {
		st.IsMember, st.IsAuthority, st.Removed, st.AccountId = e.isMember, e.isAuthority(), !e.isMember, e.pin.Account
		if wf.record.Server != "" {
			st.Server = wf.record.Server
		}
		st.HeadEpoch = e.head.Core.Epoch
		st.PqEnabled = e.head.Core.IsPQ()
		if e.hasLease && e.lease.Head == e.headHash {
			st.LeaseEndMs, st.LeaseValid = int64(e.lease.NotAfter), e.checkLiveLease(e.lastNowMs) == nil
		}
		st.ClockSkewed, st.RecoveryPending, st.RecoveryReadyMs = e.isClockSkewed(e.lastNowMs), e.recoveryPending, e.recoveryReadyMs
		st.RecoveryStatusStale, st.RecoveryObjectsPending = wf.recoveryStatusStale, wf.record.RecoveryObjectsPending
		st.NeedsRecoveryCodeRotation = wf.record.NeedsRecoveryRotation
		st.HasAccountPublicProfile = len(wf.record.AccountPublicKey) == 32 || wf.publicProfiles[PublicProfileStorageKey(st.Server, e.pin)] != nil
	}

	for _, d := range wf.devicesSnap {
		if d.ID == e.selfDeviceID && d.Meta != nil && len(d.Meta.HandoffRecoveryEd) == 32 {
			st.HasHandoffOffer = true
			if st.IsAuthority && st.LeaseEndMs == 0 {
				st.TakingOver = true
			}
		}
	}

	if op := wf.pendingOp; op != nil {
		sum := &corev1.SecurityPendingOpSummary{
			Kind: string(op.Kind), Phase: string(op.Phase), Action: string(op.Action), CodeSaved: op.CodeSaved,
			Signed: len(op.Signed) > 0, HasDelivery: len(op.Delivery) > 0, Rejected: op.OfferRejected,
			TargetDeviceId: op.TargetDeviceID, Server: op.Server,
		}
		if op.Pair != nil {
			sum.DeliveryPairingId, sum.DeliveryCandidateId = op.Pair.PairingID, op.Pair.CandidateID
		}
		if op.Recovery != nil {
			sum.RecoveryId, sum.RecoveryReadyMs = op.Recovery.RecoveryID, op.Recovery.ReadyMs
		}
		st.PendingOp = sum
	}
	if pendingRem := e.pendingRemoveDeviceIDs(); len(pendingRem) > 0 {
		st.PendingRemoveDeviceIds = pendingRem
	}
	return st
}

func (e *Engine) pendingRemoveDeviceIDs() []string {
	wf := e.ensureWF()
	if !e.isAuthority() || wf.record == nil || len(wf.record.PendingRemoveDeviceIDs) == 0 {
		return nil
	}
	out := make([]string, 0, len(wf.record.PendingRemoveDeviceIDs))
	seen := make(map[string]bool, len(wf.record.PendingRemoveDeviceIDs))
	for _, id := range wf.record.PendingRemoveDeviceIDs {
		if id == "" || seen[id] || id == e.selfDeviceID || id == e.head.Core.AuthorityID {
			continue
		}
		if m, live := e.head.Core.Member(id); !live || m.Kind != devicesec.Client {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func (e *Engine) isAuthority() bool {
	return e.loaded && e.hasHead && e.isMember && e.selfDeviceID != "" && e.head.Core.AuthorityID == e.selfDeviceID
}

func (e *Engine) effectiveServer() string {
	wf := e.ensureWF()
	if wf.record != nil && wf.record.Server != "" {
		return wf.record.Server
	}
	return wf.server
}

// HandleSecurityPollTick drives pairing and recovery polling timers scheduled by Core.
func (e *Engine) HandleSecurityPollTick(nowMs int64) []*corev1.Effect {
	e.touchNow(nowMs)
	e.runActivePollTick()
	return e.DrainEffects()
}

// RunWorkflow routes typed Go security workflow requests into Core state machines.
// In-process callers receive completions via DrainWorkflowResults/TakeWorkflowResult;
// external shell bridges set req.EmitEffect=true to emit Effect_SecurityWorkflowResult.
func (e *Engine) RunWorkflow(nowMs int64, req WorkflowRequest, devices []DeviceOfferInfo) []*corev1.Effect {
	e.touchNow(nowMs)
	wf := e.ensureWF()
	if devices != nil {
		wf.devicesSnap = slices.Clone(devices)
	}
	aid := req.ID
	if aid != 0 && req.EmitEffect {
		wf.emitEffect[aid]++
	}
	switch req.Kind {
	case WorkflowBootstrap:
		e.readBootstrapStorage(&bootstrapTask{actionID: aid})
	case WorkflowDismissUpgradeNotice:
		wf.legacyRepairNotice = false
		e.emitActionResult(aid, nil, nil)
		e.emitStatusChanged()
	case WorkflowGetStatus:
		e.emitActionResult(aid, nil, nil)
	case WorkflowSyncNow:
		e.syncStates(req.Touch, req.AuthToken, actionTarget(aid, targetActionStatus))
	case WorkflowRenewLease:
		e.runOpTask(aid, true, &renewLeaseTask{force: req.Force})
	case WorkflowResumePendingOp:
		e.runOpTask(aid, true, &resumePendingTask{includePendingRemovals: true})
	case WorkflowDiscardPendingOp:
		e.runOpTask(aid, true, &discardPendingTask{acknowledgePublished: req.AckPublished})
	case WorkflowPrepareCreation:
		e.runOpTask(aid, true, &prepareCreationTask{rawServer: req.Server, storagePersisted: req.StoragePersisted})
	case WorkflowConfirmCreationCodeSaved:
		e.runOpTask(aid, true, &confirmOpSavedTask{kind: PendingOpKindCreate})
	case WorkflowContinueCreation:
		e.runOpTask(aid, true, &continueCreationTask{setupToken: req.SetupToken})
	case WorkflowAdoptCreationWithoutCode:
		e.runOpTask(aid, true, &adoptCreationWithoutCodeTask{})
	case WorkflowRemoveDevice:
		e.runOpTask(aid, true, &removeDeviceTask{id: req.DeviceID})
	case WorkflowDeleteMachineRecords:
		e.runOpTask(aid, true, &deleteMachineRecordsTask{machineID: req.DeviceID})
	case WorkflowDeleteAccount:
		e.runOpTask(aid, true, &deleteAccountTask{})
	case WorkflowPrepareRecoveryRotation:
		e.runOpTask(aid, true, &prepareCodeTask{kind: PendingOpKindState})
	case WorkflowConfirmRecoveryRotation:
		e.runOpTask(aid, true, &confirmCodeTask{kind: PendingOpKindState})
	case WorkflowPrepareHandoffCode:
		e.runOpTask(aid, true, &prepareCodeTask{kind: PendingOpKindOffer, storagePersisted: req.StoragePersisted})
	case WorkflowPublishHandoffOffer:
		e.runOpTask(aid, true, &confirmCodeTask{kind: PendingOpKindOffer})
	case WorkflowHandoffAuthority:
		e.runOpTask(aid, true, &handoffAuthorityTask{incomingID: req.DeviceID})
	case WorkflowListHandoffCandidates:
		e.listHandoffCandidatesOp(aid)
	case WorkflowCompleteAccountPublicProfile:
		e.runOpTask(aid, true, &completeAccountPublicProfileTask{rawServer: req.Server, code: req.Code})
	case WorkflowStartPairing:
		e.runOpTask(aid, true, &startPairingTask{webOrigin: req.WebOrigin, replacesDeviceID: req.ReplacesDeviceID})
	case WorkflowPollPairing:
		e.runOpTask(aid, true, &pollPairingInitiatorTask{pairingID: req.PairingID})
	case WorkflowApprovePairing:
		e.runOpTask(aid, true, &approvePairingTask{
			pairingID:       req.PairingID,
			sasConfirmed:    req.SASConfirmed,
			removeDeviceIDs: slices.Clone(req.RemoveDeviceIDs),
		})
	case WorkflowFinishPairingDelivery:
		e.runOpTask(aid, true, &finishPairingDeliveryTask{pairingID: req.PairingID})
	case WorkflowCancelPairing:
		e.runOpTask(aid, false, &cancelPairingInitiatorTask{pairingID: req.PairingID})
	case WorkflowStartJoinPairing:
		e.startJoinPairingAction(aid, req)
	case WorkflowConfirmJoinSAS:
		e.confirmJoinSasAction(aid, req.PairingID)
	case WorkflowCancelJoinPairing:
		e.cancelJoinPairingAction(aid, req.PairingID)
	case WorkflowPrepareEmergencyRecovery:
		e.runOpTask(aid, true, &prepareEmergencyRecoveryTask{rawServer: req.Server, code: req.Code})
	case WorkflowContinueRecoverySigning:
		e.runOpTask(aid, true, &continueRecoverySigningTask{oldCode: req.Code})
	case WorkflowConfirmRecoveryCodeSaved:
		e.runOpTask(aid, true, &confirmOpSavedTask{kind: PendingOpKindRecovery})
	case WorkflowResumeRecovery:
		e.runOpTask(aid, true, &resumeRecoveryTask{})
	case WorkflowCompleteRecovery:
		e.runOpTask(aid, true, &completeRecoveryTask{})
	case WorkflowDiscardUnsignedRecovery:
		e.runOpTask(aid, true, &discardUnsignedRecoveryTask{})
	case WorkflowDiscardRejectedRecovery:
		e.runOpTask(aid, true, &discardRejectedRecoveryTask{})
	case WorkflowCheckExitAdvice:
		e.checkExitAdviceOp(aid)
	case WorkflowClearSecurity:
		e.startClearLocalSecurity(actionTarget(aid, targetAction), true)
	case WorkflowUpdateDeviceMeta:
		e.updateDeviceMetaOp(aid, req)
	case WorkflowCheckRetainedDenied:
		e.checkRetainedDeniedOp(aid)
	case WorkflowRepublishRecoveryObjects:
		e.republishRecoveryObjects(actionTarget(aid, targetActionStatus))
	case WorkflowPreparePQUpgrade:
		e.runOpTask(aid, true, &preparePQUpgradeTask{})
	case WorkflowConfirmPQUpgrade:
		e.runOpTask(aid, true, &confirmPQUpgradeTask{})
	case WorkflowRefreshPQReadiness:
		e.startRefreshPQReadiness(actionTarget(aid, targetActionStatus))
	default:
		e.emitActionResult(aid, nil, devicesec.ErrInvalid)
	}
	return e.DrainEffects()
}

type bootstrapTask struct{ actionID uint64 }

func (t *bootstrapTask) cancelOnClear(e *Engine, seenActions map[uint64]bool) {
	if t.actionID != 0 {
		e.cancelTargetForClear(actionTarget(t.actionID, targetAction), seenActions)
	}
}

func isConfirmedBootstrapCorruption(err error) bool {
	if err == nil {
		return false
	}
	if we := asWfError(err); we != nil {
		return we.code == "invalid" || we.code == "untrusted"
	}
	return errors.Is(err, errStoreCorrupt) ||
		errors.Is(err, devicesec.ErrInvalid) ||
		errors.Is(err, devicesec.ErrUntrusted)
}

func (t *bootstrapTask) finish(e *Engine, wf *workflowState, err error) error {
	if err != nil {
		if isConfirmedBootstrapCorruption(err) {
			wf.bootstrapInvalid = true
		} else {
			// Transient storage/keystore/keychain unavailability must not be
			// conflated with confirmed record corruption or trigger reset.
			wf.bootstrapped = false
			wf.bootstrapInvalid = false
		}
		wf.bootstrapError = err.Error()
		if we := asWfError(err); we != nil {
			wf.bootstrapErrReason = we.reason
		} else {
			wf.bootstrapErrReason = WorkflowReasonNone
		}
	}
	e.emitActionResult(t.actionID, nil, err)
	e.emitStatusChanged()
	return nil
}

func (t *bootstrapTask) step(e *Engine, ev *secEvent) error {
	wf := e.ensureWF()
	if ev.kind == evChildDone {
		return t.finish(e, wf, ev.err)
	}
	wf.bootstrapped, wf.bootstrapInvalid, wf.bootstrapErrReason, wf.bootstrapError = true, false, WorkflowReasonNone, ""
	if ev.storage != nil && ev.storage.legacyCleared {
		wf.legacyRepairNotice = true
	}
	if ev.err != nil {
		return t.finish(e, wf, ev.err)
	}
	st := ev.storage
	wf.deviceEdPresent, wf.deviceEdPub = st.hasDeviceEd, slices.Clone(st.deviceEdPub)
	wf.deviceXPresent, wf.deviceXPub = st.hasDeviceX, slices.Clone(st.deviceXPub)
	wf.deviceMLKemPresent, wf.deviceMLKemPub = st.hasDeviceMLKem, slices.Clone(st.deviceMLKemPub)
	wf.deviceMLDSAPresent, wf.deviceMLDSAPub = st.hasDeviceMLDSA, slices.Clone(st.deviceMLDSAPub)
	wf.relayPQUnsupported = false
	wf.pqReadiness = nil
	wf.record, wf.recordRev, wf.pendingOp, wf.pendingOpRev, wf.regIntent, wf.regIntentRev = nil, "", nil, "", nil, ""
	clear(wf.publicProfiles)

	var decodeErr error
	for _, ent := range st.entries {
		if ent == nil || len(ent.Data) == 0 {
			continue
		}
		switch ent.Bucket {
		case bktRec:
			if rec, err := DecodePersistedRecord(ent.Data); err != nil {
				decodeErr = err
			} else {
				wf.record, wf.recordRev = rec, ent.Revision
			}
		case bktOp:
			if op, err := DecodePersistedOperation(ent.Data); err != nil {
				decodeErr = err
			} else {
				wf.pendingOp, wf.pendingOpRev = op, ent.Revision
			}
		case bktIntent:
			if intent, err := DecodePersistedRegistrationIntent(ent.Data); err != nil {
				decodeErr = err
			} else {
				wf.regIntent, wf.regIntentRev = intent, ent.Revision
			}
		case bktProf:
			if prof, err := DecodePersistedPublicProfile(ent.Data); err == nil {
				wf.publicProfiles[PublicProfileStorageKey(prof.Server, prof.Pin)] = prof
			}
		}
	}
	if decodeErr != nil {
		e.securityLocked = true
		return t.finish(e, wf, decodeErr)
	}
	if wf.pendingOp != nil || wf.regIntent != nil || wf.record != nil {
		e.securityLocked = true
	}
	if wf.record != nil {
		if wf.record.Server != "" {
			wf.server = wf.record.Server
		}
		if st.loginToken != "" && wf.cachedToken == "" {
			wf.cachedToken = st.loginToken
			wf.tokenExpiresMs = st.loginTokenExpiresMs
			wf.tokenWarmAttempted = true
		}
		if !wf.deviceEdPresent || !wf.deviceXPresent {
			return t.finish(e, wf, devicesec.ErrInvalid)
		}
		e.applyPersistedRecordToEngine(wf.record, parentTarget(t, 0))
		return nil
	}
	return t.finish(e, wf, nil)
}

type applyPersistedRecordTask struct {
	rec    *PersistedRecord
	notify bool
	target taskTarget
}

func (t *applyPersistedRecordTask) step(e *Engine, ev *secEvent) error {
	err := ev.err
	if errors.Is(err, ErrNotMember) {
		err = nil
	}
	e.syncUnlockedSecretsToRecord(t.rec)
	if t.notify {
		e.notifyStateChanged()
	}
	e.completeTarget(t.target, &secEvent{nowMs: ev.nowMs, err: err})
	return nil
}

//go:noinline
func (e *Engine) applyPersistedRecordToEngine(rec *PersistedRecord, target taskTarget) {
	e.applyPersistedRecordToEngineOpts(rec, false, true, target)
}

//go:noinline
func (e *Engine) applyPersistedRecordToEngineOpts(rec *PersistedRecord, preserveVerifiedAt, notify bool, target taskTarget) {
	if rec == nil {
		e.okTarget(target, nil)
		return
	}
	e.securityLocked, e.configured = true, true
	e.account, e.selfDeviceID = rec.Pin.Account, rec.MemberID
	ev := RecordUpdate{
		Direct: true, Account: rec.Pin.Account, Domain: slices.Clone(rec.Pin.Domain[:]), Genesis: slices.Clone(rec.Pin.Genesis[:]),
		States: rec.States, RecoveryProofs: rec.RecoveryProofs, Lease: slices.Clone(rec.Lease), FloorMs: rec.FloorMs,
		RecoveryPending: e.recoveryPending, RecoveryReadyMs: e.recoveryReadyMs, RecoveryObjectsPending: rec.RecoveryObjectsPending,
		ContentKeys:        make([]ContentKey, 0, len(rec.ContentKeys)),
		PreserveVerifiedAt: preserveVerifiedAt,
		TrustedLocalChain:  true,
		SelfMLKemPub:       slices.Clone(rec.DeviceMLKemPub),
	}
	for _, ck := range rec.ContentKeys {
		ev.ContentKeys = append(ev.ContentKeys, ContentKey{ContentEpoch: ck.Epoch, Secret: slices.Clone(ck.Secret[:])})
	}
	prior := e.out
	e.out = nil
	effs := e.ApplyRecord(e.lastNowMs, ev)
	e.out = append(prior, effs...)
	e.waitUnlocked(e.lastNowMs, false, taskWait{task: &applyPersistedRecordTask{rec: rec, notify: notify, target: target}})
}

//go:noinline
func (e *Engine) startOpenBatchInternal(nowMs int64, items []OpenItem, target taskTarget) {
	e.startOpenBatch(nowMs, &openBatchTask{items: items, target: target})
}

//go:noinline
func (e *Engine) startSealEnvelopeInternal(
	nowMs int64, purpose devicesec.Purpose, machineID, sessionID, requestID string,
	seq, deadlineMs uint64, plain []byte, useSessionSeed bool, overrideSessionSeed []byte, target taskTarget,
) {
	e.startSealEnvelope(nowMs, &sealEnvelopeTask{
		purpose: purpose, machineID: machineID, sessionID: sessionID, requestID: requestID,
		seq: seq, deadlineMs: deadlineMs, plain: plain, useSessionSeed: useSessionSeed,
		overrideSeed: overrideSessionSeed, target: target,
	})
}

func (e *Engine) syncUnlockedSecretsToRecord(rec *PersistedRecord) {
	if rec == nil {
		return
	}
	seen := make(map[uint64]int, len(rec.ContentKeys))
	for i, ck := range rec.ContentKeys {
		seen[ck.Epoch] = i
	}
	for ep, sec := range e.epochSecrets {
		if idx, ok := seen[ep]; ok {
			rec.ContentKeys[idx].Secret = sec
		} else {
			rec.ContentKeys = append(rec.ContentKeys, ContentKeyEntry{Epoch: ep, Secret: sec})
		}
	}
}

func (e *Engine) buildNotifyRecordBytes(rec *PersistedRecord, head devicesec.State) []byte {
	if rec == nil || !rec.Member || len(rec.States) == 0 || head.Core.ContentEpoch == 0 {
		return nil
	}
	var sec [32]byte
	found := false
	if s, ok := e.epochSecrets[head.Core.ContentEpoch]; ok {
		sec = s
		found = true
	} else {
		for _, ck := range rec.ContentKeys {
			if ck.Epoch == head.Core.ContentEpoch {
				sec = ck.Secret
				found = true
				break
			}
		}
	}
	if !found {
		return nil
	}
	pk, err := devicesec.DerivePurposeKeyRaw(sec[:], rec.Pin.Account, rec.Pin.Domain, head.Core.ContentEpoch, devicesec.Notify)
	if err != nil || len(pk) != 32 {
		return nil
	}
	var pkArr [32]byte
	copy(pkArr[:], pk)
	raw, err := (&PersistedNotifyRecord{
		Pin:        rec.Pin,
		HeadState:  rec.States[len(rec.States)-1],
		PurposeKey: pkArr,
	}).Encode()
	if err != nil {
		return nil
	}
	return raw
}

type authTokenWaiter struct {
	target  taskTarget
	hasSink bool
	sinkTag uint64
}

type warmTokenTask struct {
	timeoutMs  int64
	accountGen uint64
}

func (t *warmTokenTask) onError(e *Engine, _ error) {
	wf := e.ensureWF()
	if wf.accountGen != t.accountGen {
		return
	}
	wf.warmTokenInFlight = false
	wf.tokenWarmAttempted = true
	e.startSharedLogin(t.timeoutMs)
}

func isTokenFresh(token string, expiresMs, nowMs int64) bool {
	if token == "" || expiresMs <= 0 {
		return false
	}
	if nowMs > 0 && expiresMs < nowMs+dayMs {
		return false
	}
	return true
}

func (t *warmTokenTask) step(e *Engine, ev *secEvent) error {
	wf := e.ensureWF()
	if wf.accountGen != t.accountGen {
		return nil
	}
	wf.warmTokenInFlight = false
	wf.tokenWarmAttempted = true
	if ev != nil && ev.err == nil && ev.storage != nil && ev.storage.loginToken != "" {
		tok := ev.storage.loginToken
		exp := ev.storage.loginTokenExpiresMs
		if isTokenFresh(tok, exp, e.lastNowMs) {
			wf.cachedToken = tok
			wf.tokenExpiresMs = exp
			e.finishSharedLogin(AuthTokenResult{Token: tok, ExpiresMs: exp}, nil)
			return nil
		}
		// Stored token is expired or within the 24h refresh margin: clear it and log in fresh.
		e.emitTokenUpdated("", 0, true)
	}
	e.startSharedLogin(t.timeoutMs)
	return nil
}

func (e *Engine) ensureAuthToken(forceLogin bool, timeoutMs int64, waiter authTokenWaiter) {
	wf := e.ensureWF()
	if !forceLogin && isTokenFresh(wf.cachedToken, wf.tokenExpiresMs, e.lastNowMs) {
		e.deliverAuthTokenWaiter(waiter, AuthTokenResult{Token: wf.cachedToken, ExpiresMs: wf.tokenExpiresMs}, nil)
		return
	}
	if forceLogin || (wf.cachedToken != "" && !isTokenFresh(wf.cachedToken, wf.tokenExpiresMs, e.lastNowMs)) {
		if wf.cachedToken != "" || wf.tokenExpiresMs != 0 {
			wf.cachedToken = ""
			wf.tokenExpiresMs = 0
			e.emitTokenUpdated("", 0, true)
		}
		if forceLogin {
			wf.tokenWarmAttempted = true
		}
	}
	wf.loginWaiters = append(wf.loginWaiters, waiter)
	if wf.inFlightLogin != nil || wf.warmTokenInFlight {
		return
	}
	if !forceLogin && !wf.tokenWarmAttempted {
		wf.warmTokenInFlight = true
		e.readBootstrapStorage(&warmTokenTask{timeoutMs: timeoutMs, accountGen: wf.accountGen})
		return
	}
	e.startSharedLogin(timeoutMs)
}

func (e *Engine) startSharedLogin(timeoutMs int64) {
	wf := e.ensureWF()
	if len(wf.loginWaiters) == 0 || wf.inFlightLogin != nil {
		return
	}
	server := e.effectiveServer()
	if e.selfDeviceID == "" {
		e.finishSharedLogin(AuthTokenResult{ErrorCode: "untrusted", Error: devicesec.ErrUntrusted.Error()}, devicesec.ErrUntrusted)
		return
	}
	t := &loginTokenTask{
		server:      server,
		keyKind:     keyDevEd,
		deviceID:    e.selfDeviceID,
		cacheResult: true,
		shared:      true,
		timeoutMs:   timeoutMs,
		attempt:     1,
	}
	wf.inFlightLogin = t
	t.currentRpcOpID = e.waitProtoRPCTimeout(
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE,
		server,
		"",
		&v1.GetChallengeRequest{DeviceId: e.selfDeviceID},
		timeoutMs,
		t,
	)
}

func (e *Engine) deliverAuthTokenWaiter(w authTokenWaiter, res AuthTokenResult, err error) {
	if w.hasSink {
		if wf := e.wf; wf != nil && wf.asyncSink != nil {
			wf.asyncSink.OnAuthTokenDone(w.sinkTag, res)
		}
		return
	}
	if w.target.kind == targetNone {
		return
	}
	if err != nil {
		e.failTarget(w.target, err)
	} else {
		e.completeTarget(w.target, &secEvent{str: res.Token})
	}
}

func (e *Engine) finishSharedLogin(res AuthTokenResult, err error) {
	wf := e.ensureWF()
	wf.inFlightLogin = nil
	waiters := wf.loginWaiters
	wf.loginWaiters = nil
	for _, w := range waiters {
		e.deliverAuthTokenWaiter(w, res, err)
	}
}

func authTokenResultFromError(err error) AuthTokenResult {
	if err == nil {
		return AuthTokenResult{}
	}
	res := AuthTokenResult{Error: err.Error()}
	if re := asRpcError(err); re != nil {
		res.Removed = re.isRetainedLoginDenied()
		res.UnresolvedHost = re.unresolvedHost
		switch {
		case re.unresolvedHost:
			res.ErrorCode = "unresolved_host"
		case re.code != 0:
			res.ErrorCode = ConnectCodeName(re.code)
		case re.network:
			res.ErrorCode = "network"
		default:
			res.ErrorCode = "error"
		}
		if re.msg != "" {
			res.Error = re.msg
		}
		return res
	}
	res.ErrorCode = "error"
	return res
}

type loginTokenTask struct {
	taskBase
	server, slot, deviceID string
	keyKind                corev1.SecurityKeyKind
	fgCheck, cacheResult   bool
	shared                 bool
	canceled               bool
	retriedStaleChallenge  bool
	timeoutMs              int64
	attempt                uint64
	currentRpcOpID         uint64
	accountGen             uint64
	challenge              []byte
}

func (t *loginTokenTask) resetForNetworkChange(e *Engine) {
	if t.canceled || !t.shared {
		return
	}
	if t.currentRpcOpID != 0 {
		e.cancelRPC(t.currentRpcOpID)
		t.currentRpcOpID = 0
	}
	t.attempt++
	t.stage = loginStageChallenge
	t.retriedStaleChallenge = false
	t.challenge = nil
	t.currentRpcOpID = e.waitProtoRPCTimeout(
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE,
		t.server,
		"",
		&v1.GetChallengeRequest{DeviceId: t.deviceID},
		t.timeoutMs,
		t,
	)
}

func (t *loginTokenTask) onError(e *Engine, err error) {
	if t.canceled {
		return
	}
	if t.shared {
		wf := e.ensureWF()
		if wf.inFlightLogin != t {
			return
		}
		res := authTokenResultFromError(err)
		if res.Removed {
			wf.cachedToken = ""
			wf.tokenExpiresMs = 0
			e.emitTokenUpdated("", 0, true)
		}
		e.finishSharedLogin(res, err)
		return
	}
	e.failTarget(t.target, err)
}

func (e *Engine) withAuthToken(server, preferred string, fgCheck bool, capturedGen uint64, target taskTarget) {
	if fgCheck {
		if err := e.checkFG(capturedGen); err != nil {
			e.failTarget(target, err)
			return
		}
	}
	if preferred != "" {
		e.completeTarget(target, &secEvent{str: preferred})
		return
	}
	wf := e.ensureWF()
	if isTokenFresh(wf.cachedToken, wf.tokenExpiresMs, e.lastNowMs) {
		e.completeTarget(target, &secEvent{str: wf.cachedToken})
		return
	}
	if !fgCheck && (server == "" || server == e.effectiveServer()) {
		e.ensureAuthToken(false, 0, authTokenWaiter{target: target})
		return
	}
	e.forceLoginToken(server, keyDevEd, "", e.selfDeviceID, fgCheck, capturedGen, true, target)
}

//go:noinline
func (e *Engine) forceLoginToken(server string, keyKind corev1.SecurityKeyKind, slot, deviceID string, fgCheck bool, capturedGen uint64, cacheResult bool, target taskTarget) {
	if deviceID == "" {
		e.failTarget(target, devicesec.ErrUntrusted)
		return
	}
	if cacheResult && !fgCheck && keyKind == keyDevEd && slot == "" && deviceID == e.selfDeviceID && (server == "" || server == e.effectiveServer()) {
		e.ensureAuthToken(true, 0, authTokenWaiter{target: target})
		return
	}
	t := &loginTokenTask{
		taskBase: taskBase{fgGen: capturedGen, target: target},
		server:   server, keyKind: keyKind, slot: slot, deviceID: deviceID, fgCheck: fgCheck, cacheResult: cacheResult,
		attempt:    1,
		accountGen: e.ensureWF().accountGen,
	}
	t.currentRpcOpID = e.waitProtoRPCTimeout(
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE,
		server,
		"",
		&v1.GetChallengeRequest{DeviceId: deviceID},
		0,
		t,
	)
}

const (
	loginStageChallenge uint8 = iota
	loginStageSign
	loginStageLogin
)

type loginSignTask struct {
	parent  *loginTokenTask
	attempt uint64
}

func (s *loginSignTask) onError(e *Engine, err error) {
	if s.parent.canceled || s.parent.attempt != s.attempt {
		return
	}
	s.parent.onError(e, err)
}

func (s *loginSignTask) step(e *Engine, ev *secEvent) error {
	if s.parent.canceled || s.parent.attempt != s.attempt {
		return nil
	}
	return s.parent.step(e, ev)
}

func (t *loginTokenTask) step(e *Engine, ev *secEvent) error {
	if t.canceled {
		return nil
	}
	if !t.shared && e.ensureWF().accountGen != t.accountGen {
		return devicesec.ErrStale
	}
	if ev != nil && ev.kind == evSign && t.stage != loginStageSign {
		return nil
	}
	if ev != nil && ev.kind == evRPC {
		if t.stage == loginStageSign {
			return nil
		}
		t.currentRpcOpID = 0
	}
	if ev != nil && ev.err != nil {
		// Retry once on a single Login denial: a server restart may have forgotten the challenge.
		if t.stage == loginStageLogin && t.shared && !t.retriedStaleChallenge && ev.rpcErr != nil && ev.rpcErr.isRetainedLoginDenied() {
			t.retriedStaleChallenge = true
			t.attempt++
			t.stage = loginStageChallenge
			t.challenge = nil
			t.currentRpcOpID = e.waitProtoRPCTimeout(
				corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE,
				t.server,
				"",
				&v1.GetChallengeRequest{DeviceId: t.deviceID},
				t.timeoutMs,
				t,
			)
			return nil
		}
		return ev.err
	}
	var fg uint64
	if t.fgCheck {
		fg = t.fgGen
	}
	switch t.stage {
	case loginStageChallenge:
		var chal v1.GetChallengeResponse
		if proto.Unmarshal(ev.bytes, &chal) != nil || len(chal.Challenge) == 0 {
			return devicesec.ErrInvalid
		}
		if fg != 0 {
			if err := e.checkFG(fg); err != nil {
				return err
			}
		}
		t.challenge, t.stage = chal.Challenge, loginStageSign
		e.waitSign(t.keyKind, t.slot, append(append([]byte{}, loginContext...), chal.Challenge...), &loginSignTask{parent: t, attempt: t.attempt}, 0)
	case loginStageSign:
		if fg != 0 {
			if err := e.checkFG(fg); err != nil {
				return err
			}
		}
		t.stage = loginStageLogin
		t.currentRpcOpID = e.waitProtoRPCTimeout(
			corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN,
			t.server,
			"",
			&v1.LoginRequest{
				DeviceId: t.deviceID, Challenge: t.challenge, Signature: ev.bytes, ProtocolVersion: e.relayVersion,
			},
			t.timeoutMs,
			t,
		)
	case loginStageLogin:
		var lr v1.LoginResponse
		if proto.Unmarshal(ev.bytes, &lr) != nil || lr.Token == "" {
			return devicesec.ErrInvalid
		}
		if t.cacheResult {
			wf := e.ensureWF()
			wf.cachedToken, wf.tokenExpiresMs = lr.Token, lr.ExpiresMs
			wf.tokenWarmAttempted = true
			e.emitTokenUpdated(lr.Token, lr.ExpiresMs, false)
		}
		if t.shared {
			e.finishSharedLogin(AuthTokenResult{Token: lr.Token, ExpiresMs: lr.ExpiresMs}, nil)
		} else {
			e.completeTarget(t.target, &secEvent{str: lr.Token})
		}
	}
	return nil
}

const (
	authedRPCWaitToken uint8 = iota
	authedRPCCall
	authedRPCRefreshToken
	authedRPCRetryCall
)

type authedRPCTask struct {
	taskBase
	method   corev1.RelayRpcMethod
	server   string
	fgCheck  bool
	reqBytes []byte
}

//go:noinline
func (e *Engine) callAuthedRpc(method corev1.RelayRpcMethod, server, preferred string, fgCheck bool, capturedGen uint64, reqBytes []byte, target taskTarget) {
	t := &authedRPCTask{
		taskBase: taskBase{fgGen: capturedGen, target: target}, method: method, server: server, fgCheck: fgCheck, reqBytes: reqBytes,
	}
	e.withAuthToken(server, preferred, fgCheck, capturedGen, parentTarget(t, 0))
}

func (t *authedRPCTask) failTokenErr(e *Engine, ev *secEvent) {
	re := ev.rpcErr
	if re == nil {
		re = asRpcError(ev.err)
	}
	if re != nil {
		e.completeTarget(t.target, &secEvent{rpcErr: re, err: re})
		return
	}
	e.completeTarget(t.target, &secEvent{err: ev.err})
}

func (t *authedRPCTask) step(e *Engine, ev *secEvent) error {
	switch t.stage {
	case authedRPCWaitToken, authedRPCRefreshToken:
		if ev.err != nil {
			t.failTokenErr(e, ev)
			return nil
		}
		if t.fgCheck {
			if err := e.checkFG(t.fgGen); err != nil {
				e.failTarget(t.target, err)
				return nil
			}
		}
		if t.stage == authedRPCWaitToken {
			t.stage = authedRPCCall
		} else {
			t.stage = authedRPCRetryCall
		}
		e.waitRPC(t.method, t.server, ev.str, t.reqBytes, t, 0)
	case authedRPCCall:
		if ev.rpcErr != nil && ev.rpcErr.isTokenInvalid() {
			e.ensureWF().cachedToken = ""
			t.stage = authedRPCRefreshToken
			e.forceLoginToken(t.server, keyDevEd, "", e.selfDeviceID, t.fgCheck, t.fgGen, true, parentTarget(t, 0))
			return nil
		}
		e.completeTarget(t.target, &secEvent{bytes: ev.bytes, rpcErr: ev.rpcErr, err: ev.err})
	case authedRPCRetryCall:
		e.completeTarget(t.target, &secEvent{bytes: ev.bytes, rpcErr: ev.rpcErr, err: ev.err})
	}
	return nil
}

//go:noinline
func asWfError(err error) *wfError {
	for err != nil {
		if we, ok := err.(*wfError); ok {
			return we
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return nil
		}
		err = u.Unwrap()
	}
	return nil
}

//go:noinline
func asRpcError(err error) *rpcError {
	for err != nil {
		if re, ok := err.(*rpcError); ok {
			return re
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return nil
		}
		err = u.Unwrap()
	}
	return nil
}

func (e *Engine) currentHeadBytes() []byte {
	if wf := e.wf; wf != nil && wf.record != nil && len(wf.record.States) > 0 {
		return wf.record.States[len(wf.record.States)-1]
	}
	if e.hasHead {
		if b, err := e.head.MarshalBinary(); err == nil {
			return b
		}
	}
	return nil
}

func (e *Engine) currentSigningTime(nowMs int64) uint64 {
	var floor, leaseIssued uint64
	if e.floorMs > 0 {
		floor = uint64(e.floorMs)
	}
	if wf := e.wf; wf != nil && wf.record != nil && wf.record.FloorMs > 0 && uint64(wf.record.FloorMs) > floor {
		floor = uint64(wf.record.FloorMs)
	}
	if e.hasLease {
		leaseIssued = e.lease.IssuedAt
	}
	eff := max(max(uint64(max(1, nowMs)), floor), leaseIssued)
	if e.hasHead && e.head.Core.IssuedAt > eff {
		eff = e.head.Core.IssuedAt
	}
	return eff
}

type kemBuildKind uint8

const (
	kemBuildGenesis kemBuildKind = iota
	kemBuildMembership
	kemBuildRecoveryRot
	kemBuildHandoff
	kemBuildPair
	kemBuildRecovery
	kemBuildUpgradePQ
)

type kemBuildParams struct {
	kind             kemBuildKind
	isPQ             bool
	pqKeyKind        corev1.SecurityKeyKind
	pqSlot           string
	accountID        string
	domain           devicesec.Hash
	member           devicesec.Member
	parent           devicesec.State
	members          []devicesec.Member
	removed          []string
	oldSecret        [32]byte
	newSecret        [32]byte
	recoveryEd       [32]byte
	recoveryPQHash   devicesec.Hash
	authorityPQHash  devicesec.Hash
	authorityPQPub   []byte
	recoveryPQPub    []byte
	mlkemPubByMember map[string][]byte
	targetID         string
	candX            []byte
	now              uint64
}

type kemStateTask struct {
	taskBase
	keyKind  corev1.SecurityKeyKind
	slot     string
	fgCheck  bool
	params   kemBuildParams
	members  []devicesec.Member
	pqCore   devicesec.Core
	pqSecret [32]byte
	unsigned devicesec.State
}

func (t *kemStateTask) clearSecrets() {
	zeroBytes(t.params.oldSecret[:])
	zeroBytes(t.params.newSecret[:])
	zeroBytes(t.pqSecret[:])
}

func (t *kemStateTask) onError(e *Engine, err error) { t.clearSecrets(); e.failTarget(t.target, err) }

func (t *kemStateTask) buildUnsigned(e *Engine, hpke devicesec.HPKESender) (devicesec.State, error) {
	p := &t.params
	switch p.kind {
	case kemBuildGenesis:
		return devicesec.NewGenesis(p.accountID, p.domain, p.member, p.recoveryEd, p.newSecret[:], p.now, hpke)
	case kemBuildMembership:
		return devicesec.NewMembershipState(p.parent, p.members, p.removed, p.oldSecret[:], p.newSecret[:], p.now, hpke, e.entropy)
	case kemBuildRecoveryRot:
		return devicesec.NewRecoveryKeyRotation(p.parent, p.oldSecret[:], p.recoveryEd, p.now, hpke)
	case kemBuildHandoff:
		return devicesec.NewHandoff(p.parent, p.targetID, p.recoveryEd, p.oldSecret[:], p.newSecret[:], p.now, hpke, e.entropy)
	case kemBuildPair:
		return devicesec.NewPairState(p.parent, p.member, p.candX, p.oldSecret[:], p.newSecret[:], p.now, hpke, e.entropy)
	case kemBuildRecovery:
		return devicesec.NewRecovery(p.parent, p.member, p.members, p.newSecret[:], p.recoveryEd, p.now, hpke)
	default:
		return devicesec.State{}, devicesec.ErrInvalid
	}
}

func (p *kemBuildParams) buildPQCore() (devicesec.Core, devicesec.Hash, [32]byte, bool, error) {
	var secret [32]byte
	switch p.kind {
	case kemBuildGenesis:
		secret = p.newSecret
		c := devicesec.Core{
			Version:         devicesec.StateVersionPQ,
			Account:         p.accountID,
			Domain:          p.domain,
			Epoch:           1,
			ContentEpoch:    1,
			IssuedAt:        p.now,
			AuthorityID:     p.member.ID,
			AuthorityPQHash: p.authorityPQHash,
			RecoveryEd:      p.recoveryEd,
			RecoveryPQHash:  p.recoveryPQHash,
			Members:         []devicesec.Member{p.member},
		}
		core, ch, err := devicesec.PreparePQCore(c, secret[:])
		return core, ch, secret, false, err
	case kemBuildUpgradePQ:
		secret = p.newSecret
		hashes := make(map[string]devicesec.Hash, len(p.parent.Core.Members))
		for _, m := range p.parent.Core.Members {
			pub := p.mlkemPubByMember[m.ID]
			h, err := devicesec.PQPubHashMLKEM768(pub)
			if err != nil {
				return devicesec.Core{}, devicesec.Hash{}, secret, false, err
			}
			hashes[m.ID] = h
		}
		core, ch, err := devicesec.NewPQUpgradeCore(p.parent, hashes, p.authorityPQPub, p.recoveryPQPub, p.recoveryEd, secret[:], p.now)
		return core, ch, secret, true, err
	case kemBuildMembership:
		secret = p.newSecret
		ph, err := p.parent.Hash()
		if err != nil {
			return devicesec.Core{}, devicesec.Hash{}, secret, false, err
		}
		c := p.parent.Core
		c.Version = devicesec.StateVersionPQ
		c.Epoch = p.parent.Core.Epoch + 1
		c.Parent = ph
		c.ContentEpoch = p.parent.Core.ContentEpoch + 1
		c.IssuedAt = max(p.now, p.parent.Core.IssuedAt)
		c.Members = slices.Clone(p.members)
		c.Removed = slices.Clone(p.removed)
		core, ch, err := devicesec.PreparePQCore(c, secret[:])
		return core, ch, secret, true, err
	case kemBuildRecoveryRot:
		secret = p.oldSecret
		ph, err := p.parent.Hash()
		if err != nil {
			return devicesec.Core{}, devicesec.Hash{}, secret, false, err
		}
		c := p.parent.Core
		c.Version = devicesec.StateVersionPQ
		c.Epoch = p.parent.Core.Epoch + 1
		c.Parent = ph
		c.IssuedAt = max(p.now, p.parent.Core.IssuedAt)
		c.RecoveryEd = p.recoveryEd
		c.RecoveryPQHash = p.recoveryPQHash
		c.Members = slices.Clone(p.parent.Core.Members)
		c.Removed = slices.Clone(p.parent.Core.Removed)
		core, ch, err := devicesec.PreparePQCore(c, secret[:])
		return core, ch, secret, false, err
	case kemBuildHandoff:
		secret = p.newSecret
		ph, err := p.parent.Hash()
		if err != nil {
			return devicesec.Core{}, devicesec.Hash{}, secret, false, err
		}
		var kept []devicesec.Member
		for _, m := range p.parent.Core.Members {
			if m.ID != p.parent.Core.AuthorityID {
				kept = append(kept, m)
			}
		}
		removed := append(slices.Clone(p.parent.Core.Removed), p.parent.Core.AuthorityID)
		c := p.parent.Core
		c.Version = devicesec.StateVersionPQ
		c.Epoch = p.parent.Core.Epoch + 1
		c.Parent = ph
		c.ContentEpoch = p.parent.Core.ContentEpoch + 1
		c.IssuedAt = max(p.now, p.parent.Core.IssuedAt)
		c.AuthorityID = p.targetID
		c.AuthorityPQHash = p.authorityPQHash
		c.RecoveryEd = p.recoveryEd
		c.RecoveryPQHash = p.recoveryPQHash
		c.Members = kept
		c.Removed = removed
		core, ch, err := devicesec.PreparePQCore(c, secret[:])
		return core, ch, secret, true, err
	case kemBuildPair:
		secret = p.newSecret
		ph, err := p.parent.Hash()
		if err != nil {
			return devicesec.Core{}, devicesec.Hash{}, secret, false, err
		}
		members := append(slices.Clone(p.parent.Core.Members), p.member)
		c := p.parent.Core
		c.Version = devicesec.StateVersionPQ
		c.Epoch = p.parent.Core.Epoch + 1
		c.Parent = ph
		c.ContentEpoch = p.parent.Core.ContentEpoch + 1
		c.IssuedAt = max(p.now, p.parent.Core.IssuedAt)
		c.Members = members
		c.Removed = slices.Clone(p.parent.Core.Removed)
		core, ch, err := devicesec.PreparePQCore(c, secret[:])
		return core, ch, secret, true, err
	case kemBuildRecovery:
		secret = p.newSecret
		ph, err := p.parent.Hash()
		if err != nil {
			return devicesec.Core{}, devicesec.Hash{}, secret, false, err
		}
		var kept []devicesec.Member
		for _, m := range p.members {
			if m.ID != p.parent.Core.AuthorityID {
				kept = append(kept, m)
			}
		}
		removed := append(slices.Clone(p.parent.Core.Removed), p.parent.Core.AuthorityID)
		c := p.parent.Core
		c.Version = devicesec.StateVersionPQ
		c.Epoch = p.parent.Core.Epoch + 1
		c.Parent = ph
		c.ContentEpoch = p.parent.Core.ContentEpoch + 1
		c.IssuedAt = max(p.now, p.parent.Core.IssuedAt)
		c.AuthorityID = p.member.ID
		c.AuthorityPQHash = p.authorityPQHash
		c.RecoveryEd = p.recoveryEd
		c.RecoveryPQHash = p.recoveryPQHash
		c.Members = kept
		c.Removed = removed
		core, ch, err := devicesec.PreparePQCore(c, secret[:])
		return core, ch, secret, false, err
	default:
		return devicesec.Core{}, devicesec.Hash{}, secret, false, devicesec.ErrInvalid
	}
}

//go:noinline
func (e *Engine) buildAndSignStateWithKEM(
	keyKind corev1.SecurityKeyKind, slot string, fgCheck bool, capturedGen uint64,
	params kemBuildParams, members []devicesec.Member, target taskTarget,
) {
	if params.isPQ {
		core, ch, sec, _, err := params.buildPQCore()
		if err != nil {
			params.zeroSecrets()
			zeroBytes(sec[:])
			e.failTarget(target, err)
			return
		}
		recips := make([]*corev1.SecurityEncapsulateRecipient, 0, len(core.Members))
		for _, m := range core.Members {
			mlkemPub := params.mlkemPubByMember[m.ID]
			if len(mlkemPub) != devicesec.MLKEM768PublicKeySize {
				params.zeroSecrets()
				zeroBytes(sec[:])
				e.failTarget(target, devicesec.ErrInvalid)
				return
			}
			info := devicesec.GrantHPKEInfo(core, ch, m.ID)
			recips = append(recips, &corev1.SecurityEncapsulateRecipient{
				MemberId:    m.ID,
				XPublic:     slices.Clone(m.XPublic[:]),
				MlkemPublic: slices.Clone(mlkemPub),
				Info:        info,
				ExportLabel: []byte(devicesec.PQGrantExportLabel),
			})
		}
		e.waitEncap(recips, &kemStateTask{
			taskBase: taskBase{fgGen: capturedGen, target: target},
			keyKind:  keyKind, slot: slot, fgCheck: fgCheck,
			params: params, members: core.Members, pqCore: core, pqSecret: sec,
		}, 0)
		return
	}
	uniq := make(map[string]struct{}, len(members))
	recips := make([]*corev1.SecurityEncapsulateRecipient, 0, len(members))
	for _, m := range members {
		if _, exists := uniq[m.ID]; exists {
			continue
		}
		uniq[m.ID] = struct{}{}
		recips = append(recips, &corev1.SecurityEncapsulateRecipient{MemberId: m.ID, XPublic: slices.Clone(m.XPublic[:])})
	}
	e.waitEncap(recips, &kemStateTask{
		taskBase: taskBase{fgGen: capturedGen, target: target}, keyKind: keyKind, slot: slot, fgCheck: fgCheck, params: params, members: members,
	}, 0)
}

const (
	kemStageEncap uint8 = iota
	kemStageSign
	kemStageSignPQ
)

func (t *kemStateTask) step(e *Engine, ev *secEvent) error {
	if ev != nil && ev.err != nil {
		return ev.err
	}
	if t.fgCheck {
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
	}
	switch t.stage {
	case kemStageEncap:
		if t.params.isPQ {
			wraps := make(map[string]devicesec.PQWrapKeyOutput, len(ev.encap))
			for _, p := range ev.encap {
				if p == nil || len(p.Enc) != devicesec.MLKEM768HybridEncSize || len(p.ExportedKey) != 32 {
					return devicesec.ErrInvalid
				}
				wraps[p.MemberId] = devicesec.PQWrapKeyOutput{
					Enc:     slices.Clone(p.Enc),
					WrapKey: slices.Clone(p.ExportedKey),
				}
			}
			var prevSealed []byte
			if t.params.kind == kemBuildUpgradePQ || t.params.kind == kemBuildMembership || t.params.kind == kemBuildHandoff || t.params.kind == kemBuildPair {
				var err error
				prevSealed, err = devicesec.SealPQPrevSecret(t.pqSecret[:], t.params.oldSecret[:], e.entropy)
				if err != nil {
					t.clearSecrets()
					return err
				}
			}
			unsigned, err := devicesec.NewStateForCorePQ(t.pqCore, t.pqSecret[:], prevSealed, wraps, t.params.authorityPQPub, t.params.recoveryPQPub)
			t.clearSecrets()
			if err != nil {
				return err
			}
			sb, err := unsigned.SigningBytes()
			if err != nil {
				return err
			}
			t.unsigned, t.stage = unsigned, kemStageSign
			e.waitSign(t.keyKind, t.slot, sb, t, 0)
			return nil
		}
		byX := make(map[[32]byte]struct{ enc, dh [32]byte }, len(ev.encap))
		for _, p := range ev.encap {
			if p == nil || len(p.Enc) != 32 || len(p.Dh) != 32 {
				return devicesec.ErrInvalid
			}
			var item struct{ enc, dh [32]byte }
			copy(item.enc[:], p.Enc)
			copy(item.dh[:], p.Dh)
			for _, m := range t.members {
				if m.ID == p.MemberId {
					byX[m.XPublic] = item
				}
			}
		}
		unsigned, err := t.buildUnsigned(e, &encapHPKESender{byX: byX})
		t.clearSecrets()
		if err != nil {
			return err
		}
		sb, err := unsigned.SigningBytes()
		if err != nil {
			return err
		}
		t.unsigned, t.stage = unsigned, kemStageSign
		e.waitSign(t.keyKind, t.slot, sb, t, 0)
	case kemStageSign:
		if len(ev.bytes) != devicesec.Ed25519SignatureSize {
			return devicesec.ErrUntrusted
		}
		t.unsigned.Signature = slices.Clone(ev.bytes)
		if t.params.isPQ {
			h, err := t.unsigned.Hash()
			if err != nil {
				return err
			}
			pqKind := t.params.pqKeyKind
			if pqKind == corev1.SecurityKeyKind_SECURITY_KEY_KIND_UNSPECIFIED {
				pqKind = keyDevMLDSA
			}
			t.stage = kemStageSignPQ
			e.waitSignPQ(pqKind, t.params.pqSlot, h[:], devicesec.PQStateSigContext, t, 0)
			return nil
		}
		if _, err := t.unsigned.MarshalBinary(); err != nil {
			return err
		}
		st := t.unsigned
		e.completeTarget(t.target, &secEvent{state: &st})
	case kemStageSignPQ:
		if len(ev.bytes) != devicesec.MLDSA65SignatureSize {
			return devicesec.ErrUntrusted
		}
		t.unsigned.PQSignature = slices.Clone(ev.bytes)
		if _, err := t.unsigned.MarshalBinary(); err != nil {
			return err
		}
		st := t.unsigned
		e.completeTarget(t.target, &secEvent{state: &st})
	}
	return nil
}

type encapHPKESender struct {
	byX map[[32]byte]struct{ enc, dh [32]byte }
}

func (s *encapHPKESender) Seal(recipient, info, aad, plaintext []byte) ([]byte, []byte, error) {
	if len(recipient) != 32 {
		return nil, nil, devicesec.ErrInvalid
	}
	var k [32]byte
	copy(k[:], recipient)
	pair, ok := s.byX[k]
	if !ok {
		return nil, nil, devicesec.ErrInvalid
	}
	ct, err := devicesec.HPKESealWithDH(recipient, pair.enc[:], pair.dh[:], info, aad, plaintext)
	if err != nil {
		return nil, nil, err
	}
	return slices.Clone(pair.enc[:]), ct, nil
}

const (
	leaseStageSignEd uint8 = iota
	leaseStageSignPQ
)

type leaseTask struct {
	taskBase
	head         devicesec.State
	lease        devicesec.LeaseCertificate
	signingBytes []byte
	pqKeyKind    corev1.SecurityKeyKind
	pqSlot       string
	pqPub        []byte
}

//go:noinline
func (e *Engine) buildAndSignLease(head devicesec.State, keyKind corev1.SecurityKeyKind, slot string, nowMs uint64, target taskTarget) {
	pqKind := keyDevMLDSA
	pqSlot := ""
	var pqPub []byte
	if head.Core.IsPQ() {
		if len(head.AuthorityPQPub) == devicesec.MLDSA65PublicKeySize {
			pqPub = head.AuthorityPQPub
		} else if len(e.chainPQKeys.AuthorityPQPub) == devicesec.MLDSA65PublicKeySize {
			pqPub = e.chainPQKeys.AuthorityPQPub
		} else if e.wf != nil && len(e.wf.deviceMLDSAPub) == devicesec.MLDSA65PublicKeySize {
			pqPub = e.wf.deviceMLDSAPub
		}
	}
	e.buildAndSignLeasePQ(head, keyKind, slot, pqKind, pqSlot, pqPub, nowMs, target)
}

//go:noinline
func (e *Engine) buildAndSignLeasePQ(head devicesec.State, keyKind corev1.SecurityKeyKind, slot string, pqKeyKind corev1.SecurityKeyKind, pqSlot string, pqPub []byte, nowMs uint64, target taskTarget) {
	l, err := devicesec.NewLease(head, nowMs)
	if err != nil {
		e.failTarget(target, err)
		return
	}
	sb, err := l.SigningBytes()
	if err != nil {
		e.failTarget(target, err)
		return
	}
	e.waitSign(keyKind, slot, sb, &leaseTask{
		taskBase: taskBase{target: target, stage: leaseStageSignEd},
		head:     head, lease: l, signingBytes: sb,
		pqKeyKind: pqKeyKind, pqSlot: pqSlot, pqPub: slices.Clone(pqPub),
	}, 0)
}

func (t *leaseTask) step(e *Engine, ev *secEvent) error {
	if ev != nil && ev.err != nil {
		return ev.err
	}
	switch t.stage {
	case leaseStageSignEd:
		t.lease.Signature = slices.Clone(ev.bytes)
		if t.head.Core.IsPQ() {
			t.stage = leaseStageSignPQ
			e.waitSignPQ(t.pqKeyKind, t.pqSlot, t.signingBytes, devicesec.PQLeaseContext, t, 0)
			return nil
		}
		if err := t.lease.Verify(t.head); err != nil {
			return err
		}
		l := t.lease
		e.completeTarget(t.target, &secEvent{lease: &l})
	case leaseStageSignPQ:
		if len(ev.bytes) != devicesec.MLDSA65SignatureSize {
			return devicesec.ErrUntrusted
		}
		t.lease.PQSignature = slices.Clone(ev.bytes)
		if err := t.lease.VerifyPQ(t.head, t.pqPub); err != nil {
			return err
		}
		l := t.lease
		e.completeTarget(t.target, &secEvent{lease: &l})
	}
	return nil
}

// needsLeaseRenewal matches docs/architecture.md: renew when remaining < 24h AND elapsed since issue >= 12h.
func needsLeaseRenewal(lease *devicesec.LeaseCertificate, nowMs uint64) bool {
	if lease == nil {
		return true
	}
	if nowMs == 0 {
		nowMs = 1
	}
	if nowMs < lease.IssuedAt {
		return false
	}
	var remaining int64
	if nowMs < lease.NotAfter {
		remaining = int64(lease.NotAfter - nowMs)
	}
	elapsed := int64(nowMs - lease.IssuedAt)
	return remaining < dayMs && elapsed >= halfDayMs
}

func isValidNotifyPrefix(req string) bool {
	return req != "" && !bytes.ContainsRune([]byte(req), 0)
}
