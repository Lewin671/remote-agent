package security

import (
	"encoding/hex"
	"errors"
	"slices"
	"strconv"

	"github.com/Lewin671/remote-agent/clientcore/domain/entropy"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

const (
	loginContext       = devicesec.LoginContext
	registerContext    = devicesec.RegisterContext
	recoveryCtxPrefix  = "ra3/recovery-context\x00"
	recoveryDonePrefix = "ra3/recovery-complete\x00"

	dayMs                          int64 = 24 * 60 * 60 * 1000
	leaseRenewAfterMs              int64 = 6 * 60 * 60 * 1000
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
	kind             PendingOpKind   // PendingOpKindState (recovery rotation) or PendingOpKindOffer
	action           PendingOpAction // PendingOpActionRecovery or PendingOpActionNone
	parent           [32]byte
	recoveryEd       []byte
	recoveryPQHash   [32]byte
	recoveryPQPub    []byte
	storagePersisted bool
}

type initiatorPairingSession struct {
	pairingID             string
	code                  string
	url                   string
	server                string
	expiresMs             int64
	ephemSlot             string
	ephemMLKemSlot        string
	ephemPub              []byte // 1216 B hybrid ML-KEM-768 || X25519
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
	server         string
	code           string
	commitHint     []byte
	commit         []byte
	existingRepair bool
	replace        bool
	platform       string
	description    string
	initPub        []byte // pre-committed pk_I (1216 B)
	initTrustRaw   []byte // pre-committed trust bytes
	joinerKemEnc   []byte // enc (1120 B)
	joinerKemSS    []byte // exported 32 B ss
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

	pqBindInFlight bool
	pqBindWaiters  []pqBindWaiter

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
	syncStartedAtMs         int64
	syncGen                 uint64
	syncWaiters             []syncWaiter

	asyncSink    AsyncSink
	pollObserver PollObserver
	devicesSnap  []DeviceOfferInfo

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

// SetAsyncSink registers a closure-free sink for async Engine callbacks.
func (e *Engine) SetAsyncSink(s AsyncSink) { e.ensureWF().asyncSink = s }

func (e *Engine) notifyStateChanged() {
	wf := e.ensureWF()
	if wf.asyncSink != nil {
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
	case WorkflowRenewLease, WorkflowRemoveDevice, WorkflowDeleteMachineRecords,
		WorkflowPrepareRecoveryRotation, WorkflowConfirmRecoveryRotation,
		WorkflowPrepareHandoffCode, WorkflowPublishHandoffOffer, WorkflowHandoffAuthority,
		WorkflowStartPairing, WorkflowApprovePairing, WorkflowUpdateDeviceMeta:
		if !e.HeadIsPQ() {
			e.emitActionResult(aid, nil, devicesec.ErrUntrusted)
			return e.DrainEffects()
		}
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
	default:
		e.emitActionResult(aid, nil, devicesec.ErrInvalid)
	}
	return e.DrainEffects()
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

const wfErrUntrusted = "untrusted"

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
