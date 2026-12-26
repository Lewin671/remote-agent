package security

import (
	"errors"
	"slices"

	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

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
	if e.loaded && e.hasHead && !e.head.Core.IsPQ() {
		if notify {
			e.notifyStateChanged()
		}
		e.completeTarget(target, &secEvent{nowMs: e.lastNowMs})
		return
	}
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
		e.finishSharedLogin(AuthTokenResult{ErrorCode: wfErrUntrusted, Error: devicesec.ErrUntrusted.Error()}, devicesec.ErrUntrusted)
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
