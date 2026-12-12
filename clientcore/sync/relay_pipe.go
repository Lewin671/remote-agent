package sync

import (
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/security"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"slices"
)

type tokenResult struct {
	OpID           uint64
	Token          string
	ExpiresMs      int64
	Removed        bool
	UnresolvedHost bool
	ErrorCode      string
	Error          string
}

type listsFetchedResult struct {
	OpID           uint64
	WireMachines   []*v1.Machine
	WireSessions   []*v1.RemoteSession
	Next           *v1.SessionCursor
	WireDevices    []*v1.Device
	Error          string
	UnresolvedHost bool
	TimedOut       bool
}

type sessionsPageResult struct {
	OpID           uint64
	WireSessions   []*v1.RemoteSession
	Next           *v1.SessionCursor
	Error          string
	UnresolvedHost bool
	TimedOut       bool
}

type sessionByIDResult struct {
	OpID           uint64
	WireSession    *v1.RemoteSession
	Error          string
	UnresolvedHost bool
	TimedOut       bool
}

type devicesFetchedResult struct {
	OpID           uint64
	WireDevices    []*v1.Device
	Error          string
	UnresolvedHost bool
	TimedOut       bool
}

type eventsPageResult struct {
	OpID         uint64
	SessionID    string
	WireEvents   []*v1.StoredEvent
	WireSnapshot *v1.Envelope
	More         bool
	HasEarlier   bool
	Error        string
}

type accountPrefsResult struct {
	OpID      uint64
	WirePrefs *v1.AccountPrefsObject
	Error     string
}

type accountPrefsPutResult struct {
	OpID         uint64
	Applied      bool
	WireCurrent  *v1.AccountPrefsObject
	Error        string
	SealConflict bool
}

const (
	// syncRelayOpBase separates sync-owned RelayRpcEffect op_ids from security.Engine op_ids
	// while remaining strictly within JS safe integer (2^53-1) and positive signed int64 ranges.
	syncRelayOpBase uint64 = 1 << 48

	relayRpcDefaultTimeoutMs int64 = 15_000
	relayRpcForwardTimeoutMs int64 = 45_000

	notForwardedTypeName = "remoteagent.v1.NotForwarded"
)

type relayRpcKind uint8

const (
	relayRpcRefreshMachines relayRpcKind = iota + 1
	relayRpcRefreshSessions
	relayRpcRefreshDevices
	relayRpcSessionsPage
	relayRpcSessionByID
	relayRpcDevices
	relayRpcEvents
	relayRpcEventsEarlier
	relayRpcPrefsGet
	relayRpcPrefsPut
	relayRpcHealthz
	relayRpcConnCheckHealthz
	relayRpcForward
	relayRpcPushKey
	relayRpcPushSub
	relayRpcPushTarget
	relayRpcExitPushUnregister
	relayRpcGetImage
)

type pendingRelayRpc struct {
	kind          relayRpcKind
	opID          uint64 // sync-internal logical opID (e.g. refreshOpID, pageOpID, push op_id, image op_id)
	method        corev1.RelayRpcMethod
	timeoutMs     int64
	attemptHeader string
	reqBytes      []byte
	usedToken     string
	retriedAuth   bool
	sid           string
	machineID     string
	imageID       string
	requestID     string
	attemptID     string
	epoch         string
	startedMonoMs int64
	bundle        *pendingRefreshBundle
	push          *pendingPushRpc
}

type pendingAuthRetry struct {
	op     *pendingRelayRpc
	origEv *security.NormalizedRelayRpcResult
}

type pendingRefreshBundle struct {
	refreshOpID  uint64
	refreshRun   uint64
	machinesOpID uint64
	sessionsOpID uint64
	devicesOpID  uint64
	gotMachines  bool
	gotSessions  bool
	gotDevices   bool
	machines     []*v1.Machine
	sessions     []*v1.RemoteSession
	next         *v1.SessionCursor
	devices      []*v1.Device
}

type pendingForwardLeg struct {
	requestID string
	attemptID string
	machineID string
	envelope  *v1.Envelope
}

type pendingPushRpc struct {
	opID             uint64
	getKey           bool
	setWebSub        bool
	setTarget        bool
	subscriptionJSON string
	pushType         v1.PushType
	target           string
	kinds            []v1.NotifyKind
}

func (e *Engine) allocRelayOpID() uint64 {
	e.nextRelayOpSeq++
	return syncRelayOpBase + e.nextRelayOpSeq
}

func (e *Engine) relayServer() string {
	if e.secEngine != nil {
		if s := e.secEngine.Server(); s != "" {
			return s
		}
	}
	return ""
}

func (e *Engine) emitRelayRpc(
	ctx *StepContext,
	method corev1.RelayRpcMethod,
	token string,
	timeoutMs int64,
	attemptHeader string,
	reqBytes []byte,
	meta *pendingRelayRpc,
) uint64 {
	opID := e.allocRelayOpID()
	meta.method = method
	meta.timeoutMs = timeoutMs
	meta.attemptHeader = attemptHeader
	meta.reqBytes = reqBytes
	meta.usedToken = token
	if e.relayRpcOps == nil {
		e.relayRpcOps = make(map[uint64]*pendingRelayRpc)
	}
	e.relayRpcOps[opID] = meta
	if timeoutMs <= 0 {
		timeoutMs = relayRpcDefaultTimeoutMs
	}
	ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_RelayRpc{
		RelayRpc: &corev1.RelayRpcEffect{
			OpId:          opID,
			Method:        method,
			Path:          security.RelayRpcPath(method),
			Server:        e.relayServer(),
			AuthToken:     token,
			TimeoutMs:     timeoutMs,
			AttemptHeader: attemptHeader,
			RequestBytes:  reqBytes,
		},
	}}),
	)
	return opID
}

// StartExitPushUnregister issues a best-effort relay push unregistration RPC
// during account exit, targeting an explicit server URL (works even without a
// live sync connection, e.g. Rejoin / SetupReset).
func (e *Engine) StartExitPushUnregister(
	ctx *StepContext,
	server, token string,
	method corev1.RelayRpcMethod,
	reqBytes []byte,
	timeoutMs int64,
) uint64 {
	if server == "" || token == "" {
		return 0
	}
	opID := e.allocRelayOpID()
	if timeoutMs <= 0 {
		timeoutMs = relayRpcDefaultTimeoutMs
	}
	if e.relayRpcOps == nil {
		e.relayRpcOps = make(map[uint64]*pendingRelayRpc)
	}
	e.relayRpcOps[opID] = &pendingRelayRpc{
		kind:      relayRpcExitPushUnregister,
		method:    method,
		timeoutMs: timeoutMs,
		reqBytes:  reqBytes,
		usedToken: token,
	}
	ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_RelayRpc{
		RelayRpc: &corev1.RelayRpcEffect{
			OpId:         opID,
			Method:       method,
			Path:         security.RelayRpcPath(method),
			Server:       server,
			AuthToken:    token,
			TimeoutMs:    timeoutMs,
			RequestBytes: reqBytes,
		},
	}}))
	return opID
}

// CancelExitPushUnregister cancels an in-flight exit push unregistration RPC.
func (e *Engine) CancelExitPushUnregister(ctx *StepContext, opID uint64) {
	e.cancelRelayRpc(ctx, opID)
}

func (e *Engine) cancelRelayRpc(ctx *StepContext, opID uint64) {
	if opID == 0 {
		return
	}
	if _, ok := e.relayRpcOps[opID]; !ok {
		return
	}
	delete(e.relayRpcOps, opID)
	ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_RelayRpcCancel{
		RelayRpcCancel: &corev1.RelayRpcCancelEffect{OpId: opID},
	}}),
	)
}

func (e *Engine) cancelAllSyncRelayRpcs(ctx *StepContext, forLogout bool) {
	if e.refreshBundle != nil {
		e.cancelRefreshBundle(ctx, e.refreshBundle)
		e.refreshBundle = nil
	}
	keepHealthz := !forLogout && len(e.healthzWaiters) > 0
	var canceled []*pendingRelayRpc
	opIDs := make([]uint64, 0, len(e.relayRpcOps))
	for opID := range e.relayRpcOps {
		opIDs = append(opIDs, opID)
	}
	// Map order is random; cancel in op order so the emitted effects are deterministic.
	slices.Sort(opIDs)
	for _, opID := range opIDs {
		op := e.relayRpcOps[opID]
		if op == nil {
			delete(e.relayRpcOps, opID)
			continue
		}
		// On normal STOP, never cancel in-flight Forward or prefs PUT: let them finish naturally and
		// deliver their results to Core (matching main). Keep healthz alive if a Forward waits on it.
		// On logout, cancel everything unconditionally so no outgoing-account RPC outlives reset.
		if !forLogout && (op.kind == relayRpcForward || op.kind == relayRpcPrefsPut || op.kind == relayRpcExitPushUnregister || (op.kind == relayRpcHealthz && keepHealthz)) {
			continue
		}
		delete(e.relayRpcOps, opID)
		canceled = append(canceled, op)
		ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_RelayRpcCancel{
			RelayRpcCancel: &corev1.RelayRpcCancelEffect{OpId: opID},
		}}),
		)
	}
	if forLogout {
		clear(e.forwardRelayOpByAttempt)
	}
	canceledEv := &security.NormalizedRelayRpcResult{
		ConnectCode:       security.ConnectCodeCanceled,
		DiagnosticMessage: "canceled",
	}
	for _, op := range canceled {
		switch op.kind {
		case relayRpcGetImage:
			e.emitSessionImageLoaded(ctx, &corev1.SessionImageLoadedEffect{
				OpId:      op.opID,
				SessionId: op.sid,
				ImageId:   op.imageID,
				Status:    corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_ERROR,
				ErrorCode: "canceled",
			})
		case relayRpcPushKey, relayRpcPushSub, relayRpcPushTarget:
			if op.push != nil {
				e.emitPushRpcResult(ctx, &corev1.PushRpcResultEffect{
					OpId:      op.push.opID,
					Ok:        false,
					Retryable: true,
					Error:     "canceled",
				})
			}
		case relayRpcPrefsGet:
			if len(e.prefsQueue) > 0 && e.prefsQueue[0].Phase == prefsPhaseGet && op.opID == e.prefsQueue[0].ActiveOpID {
				e.prefsQueue[0].ActiveOpID = 0
				e.prefsQueue[0].Phase = prefsPhaseIdle
			}
		default:
			e.dispatchRelayRpcResult(ctx, op, canceledEv)
		}
	}
	if !keepHealthz {
		e.healthzInFlight = false
		e.healthzOpID = 0
		e.healthzWaiters = nil
	}
	queue := e.authRetryQueue
	e.authRetryInFlight = false
	e.activeAuthRetryTag = 0
	e.authRetryQueue = nil
	for _, item := range queue {
		if item == nil || item.op == nil {
			continue
		}
		ev := item.origEv
		if forLogout || ev == nil {
			ev = canceledEv
		}
		e.dispatchRelayRpcResult(ctx, item.op, ev)
	}
}

func (e *Engine) cancelRefreshBundle(ctx *StepContext, b *pendingRefreshBundle) {
	if b == nil {
		return
	}
	if !b.gotMachines {
		e.cancelRelayRpc(ctx, b.machinesOpID)
	}
	if !b.gotSessions {
		e.cancelRelayRpc(ctx, b.sessionsOpID)
	}
	if !b.gotDevices {
		e.cancelRelayRpc(ctx, b.devicesOpID)
	}
}

func (e *Engine) startRefreshViaRelayPipe(ctx *StepContext) {
	if e.refreshBundle != nil {
		e.cancelRefreshBundle(ctx, e.refreshBundle)
	}
	b := &pendingRefreshBundle{
		refreshOpID: e.refreshOpID,
		refreshRun:  e.refreshRun,
	}
	e.refreshBundle = b
	tok := e.cachedToken
	b.machinesOpID = e.emitRelayRpc(
		ctx,
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_MACHINES,
		tok,
		relayRpcDefaultTimeoutMs,
		"",
		mustMarshal((&v1.ListMachinesRequest{})),
		&pendingRelayRpc{kind: relayRpcRefreshMachines, opID: b.refreshOpID, bundle: b},
	)
	b.sessionsOpID = e.emitRelayRpc(
		ctx,
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS,
		tok,
		relayRpcDefaultTimeoutMs,
		"",
		mustMarshal((&v1.ListRemoteSessionsRequest{Limit: SessionPageLimit})),
		&pendingRelayRpc{kind: relayRpcRefreshSessions, opID: b.refreshOpID, bundle: b},
	)
	b.devicesOpID = e.emitRelayRpc(
		ctx,
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES,
		tok,
		relayRpcDefaultTimeoutMs,
		"",
		mustMarshal((&v1.ListDevicesRequest{})),
		&pendingRelayRpc{kind: relayRpcRefreshDevices, opID: b.refreshOpID, bundle: b},
	)
}

func (e *Engine) emitCommandRelayLegViaPipe(ctx *StepContext, prep *PreparedCommand, attemptID string) {
	if prep.SealedEnvelope == nil {
		e.handleCommandOutcomeInternal(ctx, &cmdOutcome{
			CommandOutcomeEvent: &corev1.CommandOutcomeEvent{
				RequestId:       prep.RequestID,
				AttemptId:       attemptID,
				Source:          corev1.OutcomeSource_OUTCOME_SOURCE_LOCAL,
				NotForwarded:    true,
				TransportCode:   errCodeFailedPrecond,
				TransportDetail: "missing sealed command",
			},
		})
		return
	}
	leg := &pendingForwardLeg{
		requestID: prep.RequestID,
		attemptID: attemptID,
		machineID: prep.MachineID,
		envelope:  prep.SealedEnvelope,
	}
	if e.cachedToken == "" && e.secEngine != nil {
		tag := e.allocSecOp(&pendingSecOp{kind: secOpForwardAuth, fwdLeg: leg})
		effs := e.secEngine.EnsureAuthTokenTag(e.nowMs, false, relayRpcDefaultTimeoutMs, tag)
		e.emitSecurityEffects(ctx, effs)
		e.maybeRequestEntropy(ctx)
		return
	}
	e.proceedForwardLeg(ctx, leg)
}

// StartHealthzProbe emits an unauthenticated /healthz RelayRpcEffect for ConnCheck
// and tracks its start mono_ms for RTT measurement.
func (e *Engine) StartHealthzProbe(ctx *StepContext, timeoutMs int64) uint64 {
	if timeoutMs <= 0 {
		timeoutMs = relayRpcDefaultTimeoutMs
	}
	return e.emitRelayRpc(
		ctx,
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_HEALTHZ,
		"",
		timeoutMs,
		"",
		nil,
		&pendingRelayRpc{kind: relayRpcConnCheckHealthz, startedMonoMs: e.monoMs},
	)
}

// CancelHealthzProbe cancels an in-flight ConnCheck /healthz probe RPC if still active.
func (e *Engine) CancelHealthzProbe(ctx *StepContext, opID uint64) {
	if opID == 0 {
		return
	}
	op, ok := e.relayRpcOps[opID]
	if !ok || op == nil || op.kind != relayRpcConnCheckHealthz {
		return
	}
	e.cancelRelayRpc(ctx, opID)
}

func (e *Engine) proceedForwardLeg(ctx *StepContext, leg *pendingForwardLeg) {
	if e.relayEpoch != "" {
		e.sendForwardLegWithEpoch(ctx, leg, e.relayEpoch)
		return
	}
	e.healthzWaiters = append(e.healthzWaiters, leg)
	if !e.healthzInFlight {
		e.healthzInFlight = true
		e.healthzOpID = e.emitRelayRpc(
			ctx,
			corev1.RelayRpcMethod_RELAY_RPC_METHOD_HEALTHZ,
			"",
			relayRpcDefaultTimeoutMs,
			"",
			nil,
			&pendingRelayRpc{kind: relayRpcHealthz},
		)
	}
}

func (e *Engine) finishForwardAuth(ctx *StepContext, leg *pendingForwardLeg, res security.AuthTokenResult) {
	if leg == nil || e.inFlightCmds[leg.requestID] == nil {
		return
	}
	if e.exitingAccount || res.Error != "" || res.Token == "" {
		code := res.ErrorCode
		if code == "" {
			code = errCodeUnauthenticated
		}
		e.handleCommandOutcomeInternal(ctx, &cmdOutcome{
			CommandOutcomeEvent: &corev1.CommandOutcomeEvent{
				RequestId:       leg.requestID,
				AttemptId:       leg.attemptID,
				Source:          corev1.OutcomeSource_OUTCOME_SOURCE_LOCAL,
				NotForwarded:    true,
				TransportCode:   code,
				TransportDetail: res.Error,
			},
			HandedOff: false,
		})
		return
	}
	e.cachedToken = res.Token
	e.tokenExpiresMs = res.ExpiresMs
	e.proceedForwardLeg(ctx, leg)
}

func (e *Engine) sendForwardLegWithEpoch(ctx *StepContext, leg *pendingForwardLeg, epoch string) {
	req := &v1.ForwardRequest{
		MachineId:  leg.machineID,
		Command:    leg.envelope,
		AttemptId:  leg.attemptID,
		RelayEpoch: epoch,
	}
	opID := e.emitRelayRpc(
		ctx,
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_FORWARD,
		e.cachedToken,
		relayRpcForwardTimeoutMs,
		leg.attemptID,
		mustMarshal(req),
		&pendingRelayRpc{
			kind:          relayRpcForward,
			requestID:     leg.requestID,
			attemptID:     leg.attemptID,
			epoch:         epoch,
			startedMonoMs: e.monoMs,
		},
	)
	if e.forwardRelayOpByAttempt == nil {
		e.forwardRelayOpByAttempt = make(map[string]uint64)
	}
	e.forwardRelayOpByAttempt[leg.attemptID] = opID
}

func (e *Engine) cancelRelayForwardAttempt(ctx *StepContext, attemptID string) {
	if attemptID == "" {
		return
	}
	if opID, ok := e.forwardRelayOpByAttempt[attemptID]; ok {
		delete(e.forwardRelayOpByAttempt, attemptID)
		e.cancelRelayRpc(ctx, opID)
	}
	if len(e.healthzWaiters) > 0 {
		out := e.healthzWaiters[:0]
		for _, w := range e.healthzWaiters {
			if w != nil && w.attemptID != attemptID {
				out = append(out, w)
			}
		}
		e.healthzWaiters = out
	}
}

func (e *Engine) handlePushRpcAction(ctx *StepContext, act *corev1.PushRpcAction) {
	if act == nil || act.OpId == 0 {
		return
	}
	if e.removed {
		e.emitPushRpcResult(ctx, &corev1.PushRpcResultEffect{
			OpId:      act.OpId,
			Ok:        false,
			Retryable: false,
			Error:     "removed",
		})
		return
	}
	p := &pendingPushRpc{
		opID:             act.OpId,
		getKey:           act.GetKey,
		setWebSub:        act.SetWebSubscription,
		setTarget:        act.SetTarget,
		subscriptionJSON: act.SubscriptionJson,
		pushType:         v1.PushType(act.PushType),
		target:           act.Target,
		kinds:            append([]v1.NotifyKind(nil), act.Kinds...),
	}
	if !p.getKey && !p.setWebSub && !p.setTarget {
		e.emitPushRpcResult(ctx, &corev1.PushRpcResultEffect{
			OpId:  act.OpId,
			Ok:    false,
			Error: "empty push rpc action",
		})
		return
	}
	if e.demoMode {
		e.emitPushRpcResult(ctx, &corev1.PushRpcResultEffect{
			OpId:      p.opID,
			Ok:        true,
			PublicKey: "AAAA",
			Enabled:   true,
		})
		return
	}
	if e.secEngine != nil {
		tag := e.allocSecOp(&pendingSecOp{kind: secOpPushAuth, push: p})
		effs := e.secEngine.EnsureAuthTokenTag(e.nowMs, false, relayRpcDefaultTimeoutMs, tag)
		e.emitSecurityEffects(ctx, effs)
		e.maybeRequestEntropy(ctx)
		return
	}
	e.startPushRpcWithToken(ctx, p, e.cachedToken)
}

func (e *Engine) finishPushAuth(ctx *StepContext, p *pendingPushRpc, res security.AuthTokenResult) {
	if p == nil {
		return
	}
	if e.exitingAccount || res.Error != "" || res.Token == "" || res.Removed {
		errText := res.Error
		if errText == "" {
			errText = errCodeUnauthenticated
		}
		e.emitPushRpcResult(ctx, &corev1.PushRpcResultEffect{
			OpId:      p.opID,
			Ok:        false,
			Retryable: !res.Removed,
			Error:     errText,
		})
		return
	}
	e.cachedToken = res.Token
	e.tokenExpiresMs = res.ExpiresMs
	e.startPushRpcWithToken(ctx, p, res.Token)
}

func (e *Engine) startPushRpcWithToken(ctx *StepContext, p *pendingPushRpc, token string) {
	if e.demoMode {
		e.emitPushRpcResult(ctx, &corev1.PushRpcResultEffect{
			OpId:      p.opID,
			PublicKey: "AAAA",
			Enabled:   true,
		})
		return
	}
	if p.getKey {
		e.emitRelayRpc(
			ctx,
			corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_PUSH_KEY,
			token,
			relayRpcDefaultTimeoutMs,
			"",
			mustMarshal((&v1.GetPushKeyRequest{})),
			&pendingRelayRpc{kind: relayRpcPushKey, opID: p.opID, push: p},
		)
		return
	}
	if p.setWebSub {
		if p.subscriptionJSON == "" {
			e.emitRelayRpc(
				ctx,
				corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_SUBSCRIPTION,
				token,
				relayRpcDefaultTimeoutMs,
				"",
				mustMarshal((&v1.SetPushSubscriptionRequest{})),
				&pendingRelayRpc{kind: relayRpcPushSub, opID: p.opID, push: p},
			)
			return
		}
		e.emitRelayRpc(
			ctx,
			corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_PUSH_KEY,
			token,
			relayRpcDefaultTimeoutMs,
			"",
			mustMarshal((&v1.GetPushKeyRequest{})),
			&pendingRelayRpc{kind: relayRpcPushKey, opID: p.opID, push: p},
		)
		return
	}
	if p.setTarget {
		if p.target == "" {
			e.emitRelayRpc(
				ctx,
				corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_TARGET,
				token,
				relayRpcDefaultTimeoutMs,
				"",
				mustMarshal((&v1.SetPushTargetRequest{Type: p.pushType})),
				&pendingRelayRpc{kind: relayRpcPushTarget, opID: p.opID, push: p},
			)
			return
		}
		e.emitRelayRpc(
			ctx,
			corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_PUSH_KEY,
			token,
			relayRpcDefaultTimeoutMs,
			"",
			mustMarshal((&v1.GetPushKeyRequest{})),
			&pendingRelayRpc{kind: relayRpcPushKey, opID: p.opID, push: p},
		)
	}
}

func (e *Engine) emitPushRpcResult(ctx *StepContext, res *corev1.PushRpcResultEffect) {
	ctx.emit(transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_PushRpcResult{
		PushRpcResult: res,
	}}),
	)
}

func (e *Engine) emitSessionImageLoaded(ctx *StepContext, res *corev1.SessionImageLoadedEffect) {
	ctx.emit(mediaEff(&corev1.MediaEffect{Effect: &corev1.MediaEffect_SessionImageLoaded{
		SessionImageLoaded: res,
	}}),
	)
}

func (e *Engine) handleSessionFetchImage(ctx *StepContext, act *corev1.SessionFetchImageAction) {
	if act == nil || act.OpId == 0 {
		return
	}
	if act.ShellStatus != corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_UNSPECIFIED &&
		act.ShellStatus != corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_OK {
		var errText *corev1.Text
		if act.ShellErrorReason != "" {
			errText = &corev1.Text{Literal: act.ShellErrorReason}
		}
		e.emitSessionImageLoaded(ctx, &corev1.SessionImageLoadedEffect{
			OpId:      act.OpId,
			SessionId: act.SessionId,
			ImageId:   act.ImageId,
			Status:    act.ShellStatus,
			ErrorCode: act.ShellErrorCode,
			ErrorText: errText,
		})
		return
	}
	machineID := ""
	if sess := e.sessions[act.SessionId]; sess != nil && sess.MachineID != "" {
		machineID = sess.MachineID
	} else {
		machineID = act.MachineId
	}
	if act.SessionId == "" || act.ImageId == "" || machineID == "" || e.secEngine == nil {
		e.emitSessionImageLoaded(ctx, &corev1.SessionImageLoadedEffect{
			OpId:      act.OpId,
			SessionId: act.SessionId,
			ImageId:   act.ImageId,
			Status:    corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_ERROR,
			ErrorCode: "not_found",
		})
		return
	}
	_, hasSeed := e.secEngine.SessionSeed(act.SessionId)
	if hasSeed && len(act.CachedEnvelope) > 0 && (!e.security.Loaded || e.CanUseMachineCache(machineID)) {
		var env v1.Envelope
		if err := proto.Unmarshal(act.CachedEnvelope, &env); err == nil && !devicesec.HasUnknownFields(&env) {
			e.openSessionImageEnvelope(ctx, act.OpId, act.SessionId, act.ImageId, machineID, &env, nil, true)
			return
		}
	}
	if e.w.World.Connection == lists.ConnOffline ||
		e.w.World.Connection == lists.ConnNoNetwork ||
		e.w.World.Connection == lists.ConnReconnecting {
		e.emitSessionImageLoaded(ctx, &corev1.SessionImageLoadedEffect{
			OpId:      act.OpId,
			SessionId: act.SessionId,
			ImageId:   act.ImageId,
			Status:    corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_ERROR,
			ErrorCode: "offline",
		})
		return
	}
	if e.demoMode {
		e.emitSessionImageLoaded(ctx, &corev1.SessionImageLoadedEffect{
			OpId:      act.OpId,
			SessionId: act.SessionId,
			ImageId:   act.ImageId,
			Status:    corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_MISSING,
		})
		return
	}
	if !hasSeed {
		e.emitSessionImageLoaded(ctx, &corev1.SessionImageLoadedEffect{
			OpId:      act.OpId,
			SessionId: act.SessionId,
			ImageId:   act.ImageId,
			Status:    corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_ERROR,
			ErrorCode: "not_found",
		})
		return
	}
	reqBytes := mustMarshal((&v1.GetImageRequest{
		SessionId: act.SessionId,
		ImageId:   act.ImageId,
	}))
	e.emitRelayRpc(
		ctx,
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_IMAGE,
		e.cachedToken,
		relayRpcDefaultTimeoutMs,
		"",
		reqBytes,
		&pendingRelayRpc{
			kind:      relayRpcGetImage,
			opID:      act.OpId,
			sid:       act.SessionId,
			machineID: machineID,
			imageID:   act.ImageId,
		},
	)
}

func (e *Engine) handleGetImageRelayResult(ctx *StepContext, op *pendingRelayRpc, ev *security.NormalizedRelayRpcResult) {
	if ev.ConnectCode == security.ConnectCodeNotFound {
		e.emitSessionImageLoaded(ctx, &corev1.SessionImageLoadedEffect{
			OpId:      op.opID,
			SessionId: op.sid,
			ImageId:   op.imageID,
			Status:    corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_MISSING,
		})
		return
	}
	if isRelayRpcError(ev) {
		var errText *corev1.Text
		if ev.DiagnosticMessage != "" {
			errText = &corev1.Text{Literal: ev.DiagnosticMessage}
		}
		e.emitSessionImageLoaded(ctx, &corev1.SessionImageLoadedEffect{
			OpId:      op.opID,
			SessionId: op.sid,
			ImageId:   op.imageID,
			Status:    corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_ERROR,
			ErrorCode: relayRpcTransportCode(ev),
			ErrorText: errText,
		})
		return
	}
	var resp v1.GetImageResponse
	if err := proto.Unmarshal(ev.ResponseBytes, &resp); err != nil {
		e.emitSessionImageLoaded(ctx, &corev1.SessionImageLoadedEffect{
			OpId:      op.opID,
			SessionId: op.sid,
			ImageId:   op.imageID,
			Status:    corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_ERROR,
			ErrorCode: errCodeUnknown,
			ErrorText: &corev1.Text{Literal: err.Error()},
		})
		return
	}
	if resp.Expired || resp.Image == nil {
		e.emitSessionImageLoaded(ctx, &corev1.SessionImageLoadedEffect{
			OpId:      op.opID,
			SessionId: op.sid,
			ImageId:   op.imageID,
			Status:    corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_EXPIRED,
		})
		return
	}
	rawEnv := mustMarshal(resp.Image)
	e.openSessionImageEnvelope(ctx, op.opID, op.sid, op.imageID, op.machineID, resp.Image, rawEnv, false)
}

func machineNotificationKinds(kinds []v1.NotifyKind, advertised bool) []v1.NotifyKind {
	out := make([]v1.NotifyKind, 0, len(kinds)+1)
	for _, k := range kinds {
		if k != v1.NotifyKind_NOTIFY_KIND_MACHINE_DISK {
			out = append(out, k)
		}
	}
	if advertised {
		out = append(out, v1.NotifyKind_NOTIFY_KIND_MACHINE_DISK)
	}
	return out
}

func (e *Engine) startConnectAuthToken(ctx *StepContext, tokenOpID uint64, forceLogin bool, timeoutMs int64) {
	tag := e.allocSecOp(&pendingSecOp{kind: secOpAuthToken, opID: tokenOpID})
	effs := e.secEngine.EnsureAuthTokenTag(e.nowMs, forceLogin, timeoutMs, tag)
	e.emitSecurityEffects(ctx, effs)
	e.maybeRequestEntropy(ctx)
}

func (e *Engine) clearAuthTokenViaPipe(ctx *StepContext) {
	e.cachedToken = ""
	e.tokenExpiresMs = 0
	if e.secEngine != nil {
		effs := e.secEngine.ClearAuthToken()
		e.emitSecurityEffects(ctx, effs)
	}
}

func (e *Engine) handleRelayRpcResult(ctx *StepContext, rawEv *corev1.RelayRpcResultEvent) {
	if rawEv == nil {
		return
	}
	if rawEv.RelayEpoch != "" {
		e.relayEpoch = rawEv.RelayEpoch
	}
	if rawEv.OpId < syncRelayOpBase {
		if e.secEngine != nil {
			effs := e.secEngine.HandleRelayRpcResult(e.nowMs, rawEv)
			e.emitSecurityEffects(ctx, effs)
			e.maybeRequestEntropy(ctx)
		}
		return
	}
	ev := security.NormalizeRelayRpcResult(rawEv)
	op, ok := e.relayRpcOps[ev.OpID]
	if !ok {
		return
	}
	delete(e.relayRpcOps, ev.OpID)

	// Automatically refresh token once and retry non-Forward unary RPCs on 401 UNAUTHENTICATED.
	// Forward MUST NOT blindly retry without a verified NotForwarded proof (handled in handleForwardRelayResult).
	isPushOp := op.kind == relayRpcPushKey || op.kind == relayRpcPushSub || op.kind == relayRpcPushTarget
	if ev.ConnectCode == security.ConnectCodeUnauthenticated &&
		!op.retriedAuth &&
		op.kind != relayRpcForward &&
		op.kind != relayRpcHealthz &&
		op.kind != relayRpcConnCheckHealthz &&
		op.kind != relayRpcExitPushUnregister &&
		e.secEngine != nil &&
		(e.running || isPushOp || op.kind == relayRpcPrefsPut) &&
		!e.removed &&
		!e.exitingAccount {
		// If another call already refreshed the token since this RPC was sent, retry immediately
		// with the new cached token instead of invalidating it and triggering another login.
		if e.cachedToken != "" && e.cachedToken != op.usedToken {
			e.reemitRelayRpcWithToken(ctx, op, e.cachedToken)
			return
		}
		if op.usedToken != "" && op.usedToken == e.cachedToken {
			e.invalidateCachedToken(ctx, op.usedToken)
		}
		e.authRetryQueue = append(e.authRetryQueue, &pendingAuthRetry{op: op, origEv: ev})
		if !e.authRetryInFlight {
			e.authRetryInFlight = true
			tag := e.allocSecOp(&pendingSecOp{kind: secOpAuthRetry})
			e.activeAuthRetryTag = tag
			effs := e.secEngine.EnsureAuthTokenTag(e.nowMs, true, relayRpcDefaultTimeoutMs, tag)
			e.emitSecurityEffects(ctx, effs)
			e.maybeRequestEntropy(ctx)
		}
		return
	}
	if ev.ConnectCode == security.ConnectCodeUnauthenticated && op.usedToken != "" && op.usedToken == e.cachedToken {
		e.invalidateCachedToken(ctx, op.usedToken)
	}

	e.dispatchRelayRpcResult(ctx, op, ev)
}

func (e *Engine) reemitRelayRpcWithToken(ctx *StepContext, op *pendingRelayRpc, token string) {
	if op.bundle != nil && e.refreshBundle != op.bundle {
		return
	}
	op.retriedAuth = true
	newOpID := e.emitRelayRpc(ctx, op.method, token, op.timeoutMs, op.attemptHeader, op.reqBytes, op)
	if op.bundle != nil {
		switch op.kind {
		case relayRpcRefreshMachines:
			op.bundle.machinesOpID = newOpID
		case relayRpcRefreshSessions:
			op.bundle.sessionsOpID = newOpID
		case relayRpcRefreshDevices:
			op.bundle.devicesOpID = newOpID
		}
	}
}

func (e *Engine) dispatchRelayRpcResult(ctx *StepContext, op *pendingRelayRpc, ev *security.NormalizedRelayRpcResult) {
	switch op.kind {
	case relayRpcRefreshMachines, relayRpcRefreshSessions, relayRpcRefreshDevices:
		e.handleRefreshBundlePart(ctx, op, ev)
	case relayRpcSessionsPage:
		e.handleSessionsPageRelayResult(ctx, op, ev)
	case relayRpcSessionByID:
		e.handleSessionByIDRelayResult(ctx, op, ev)
	case relayRpcDevices:
		e.handleDevicesRelayResult(ctx, op, ev)
	case relayRpcEvents:
		e.handleEventsRelayResult(ctx, op, ev)
	case relayRpcEventsEarlier:
		e.handleEarlierEventsRelayResult(ctx, op, ev)
	case relayRpcPrefsGet:
		e.handlePrefsGetRelayResult(ctx, op, ev)
	case relayRpcPrefsPut:
		e.handlePrefsPutRelayResult(ctx, op, ev)
	case relayRpcHealthz:
		e.handleHealthzRelayResult(ctx, ev)
	case relayRpcConnCheckHealthz:
		e.handleConnCheckHealthzRelayResult(ctx, op, ev)
	case relayRpcForward:
		e.handleForwardRelayResult(ctx, op, ev)
	case relayRpcPushKey, relayRpcPushSub, relayRpcPushTarget:
		e.handlePushRelayResult(ctx, op, ev)
	case relayRpcExitPushUnregister:
		ctx.ExitPushUnregisterDone = append(ctx.ExitPushUnregisterDone, ev.OpID)
	case relayRpcGetImage:
		e.handleGetImageRelayResult(ctx, op, ev)
	}
}

func (e *Engine) finishAuthRetry(ctx *StepContext, tag uint64, res security.AuthTokenResult) {
	if tag == 0 || tag != e.activeAuthRetryTag {
		return
	}
	e.activeAuthRetryTag = 0
	e.authRetryInFlight = false
	queue := e.authRetryQueue
	e.authRetryQueue = nil
	if len(queue) == 0 {
		return
	}
	if e.exitingAccount || res.Error != "" || res.Token == "" || res.Removed {
		if !e.exitingAccount && res.Removed {
			e.activeTokenOpID = e.allocOpID()
			e.handleTokenResult(ctx, tokenResult{
				OpID:      e.activeTokenOpID,
				Removed:   true,
				ErrorCode: res.ErrorCode,
				Error:     res.Error,
			})
		}
		for _, item := range queue {
			e.dispatchRelayRpcResult(ctx, item.op, item.origEv)
		}
		return
	}
	e.cachedToken = res.Token
	e.tokenExpiresMs = res.ExpiresMs
	for _, item := range queue {
		op := item.op
		isPush := op.kind == relayRpcPushKey || op.kind == relayRpcPushSub || op.kind == relayRpcPushTarget
		if !e.running && !isPush && op.kind != relayRpcPrefsPut {
			e.dispatchRelayRpcResult(ctx, op, item.origEv)
			continue
		}
		e.reemitRelayRpcWithToken(ctx, op, res.Token)
	}
}

func (e *Engine) invalidateCachedToken(ctx *StepContext, staleToken string) {
	if staleToken == "" || e.cachedToken != staleToken {
		return
	}
	e.clearAuthTokenViaPipe(ctx)
}

func (e *Engine) handleRefreshBundlePart(ctx *StepContext, op *pendingRelayRpc, ev *security.NormalizedRelayRpcResult) {
	b := op.bundle
	if b == nil || e.refreshBundle != b {
		return
	}
	if isRelayRpcError(ev) {
		e.cancelRefreshBundle(ctx, b)
		e.refreshBundle = nil
		e.handleListsFetched(ctx, listsFetchedResult{
			OpID:           b.refreshOpID,
			Error:          relayRpcErrorText(ev),
			UnresolvedHost: ev.UnresolvedHost,
			TimedOut:       isRelayRpcTimeout(ev),
		})
		return
	}
	switch op.kind {
	case relayRpcRefreshMachines:
		var resp v1.ListMachinesResponse
		if err := proto.Unmarshal(ev.ResponseBytes, &resp); err != nil {
			e.cancelRefreshBundle(ctx, b)
			e.refreshBundle = nil
			e.handleListsFetched(ctx, listsFetchedResult{OpID: b.refreshOpID, Error: err.Error()})
			return
		}
		b.machines = resp.Machines
		b.gotMachines = true
	case relayRpcRefreshSessions:
		var resp v1.ListRemoteSessionsResponse
		if err := proto.Unmarshal(ev.ResponseBytes, &resp); err != nil {
			e.cancelRefreshBundle(ctx, b)
			e.refreshBundle = nil
			e.handleListsFetched(ctx, listsFetchedResult{OpID: b.refreshOpID, Error: err.Error()})
			return
		}
		b.sessions = resp.Sessions
		b.next = resp.Next
		b.gotSessions = true
	case relayRpcRefreshDevices:
		var resp v1.ListDevicesResponse
		if err := proto.Unmarshal(ev.ResponseBytes, &resp); err != nil {
			e.cancelRefreshBundle(ctx, b)
			e.refreshBundle = nil
			e.handleListsFetched(ctx, listsFetchedResult{OpID: b.refreshOpID, Error: err.Error()})
			return
		}
		b.devices = resp.Devices
		b.gotDevices = true
	}
	if b.gotMachines && b.gotSessions && b.gotDevices {
		e.refreshBundle = nil
		e.handleListsFetched(ctx, listsFetchedResult{
			OpID:         b.refreshOpID,
			WireMachines: b.machines,
			WireSessions: b.sessions,
			Next:         b.next,
			WireDevices:  b.devices,
		})
	}
}

func (e *Engine) handleSessionsPageRelayResult(ctx *StepContext, op *pendingRelayRpc, ev *security.NormalizedRelayRpcResult) {
	if isRelayRpcError(ev) {
		e.handleSessionsPageFetched(ctx, sessionsPageResult{
			OpID:           op.opID,
			Error:          relayRpcErrorText(ev),
			UnresolvedHost: ev.UnresolvedHost,
			TimedOut:       isRelayRpcTimeout(ev),
		})
		return
	}
	var resp v1.ListRemoteSessionsResponse
	if err := proto.Unmarshal(ev.ResponseBytes, &resp); err != nil {
		e.handleSessionsPageFetched(ctx, sessionsPageResult{OpID: op.opID, Error: err.Error()})
		return
	}
	e.handleSessionsPageFetched(ctx, sessionsPageResult{
		OpID:         op.opID,
		WireSessions: resp.Sessions,
		Next:         resp.Next,
	})
}

func (e *Engine) handleSessionByIDRelayResult(ctx *StepContext, op *pendingRelayRpc, ev *security.NormalizedRelayRpcResult) {
	if isRelayRpcError(ev) {
		e.handleSessionByIDFetched(ctx, sessionByIDResult{
			OpID:           op.opID,
			Error:          relayRpcErrorText(ev),
			UnresolvedHost: ev.UnresolvedHost,
			TimedOut:       isRelayRpcTimeout(ev),
		})
		return
	}
	var resp v1.ListRemoteSessionsResponse
	if err := proto.Unmarshal(ev.ResponseBytes, &resp); err != nil {
		e.handleSessionByIDFetched(ctx, sessionByIDResult{OpID: op.opID, Error: err.Error()})
		return
	}
	var found *v1.RemoteSession
	for _, s := range resp.Sessions {
		if s != nil && s.SessionId == op.sid {
			found = s
			break
		}
	}
	e.handleSessionByIDFetched(ctx, sessionByIDResult{
		OpID:        op.opID,
		WireSession: found,
	})
}

func (e *Engine) handleDevicesRelayResult(ctx *StepContext, op *pendingRelayRpc, ev *security.NormalizedRelayRpcResult) {
	if isRelayRpcError(ev) {
		e.handleDevicesFetched(ctx, devicesFetchedResult{
			OpID:           op.opID,
			Error:          relayRpcErrorText(ev),
			UnresolvedHost: ev.UnresolvedHost,
			TimedOut:       isRelayRpcTimeout(ev),
		})
		return
	}
	var resp v1.ListDevicesResponse
	if err := proto.Unmarshal(ev.ResponseBytes, &resp); err != nil {
		e.handleDevicesFetched(ctx, devicesFetchedResult{OpID: op.opID, Error: err.Error()})
		return
	}
	e.handleDevicesFetched(ctx, devicesFetchedResult{
		OpID:        op.opID,
		WireDevices: resp.Devices,
	})
}

func (e *Engine) handleEventsRelayResult(ctx *StepContext, op *pendingRelayRpc, ev *security.NormalizedRelayRpcResult) {
	if isRelayRpcError(ev) {
		e.handleEventsPageFetched(ctx, eventsPageResult{
			OpID:      op.opID,
			SessionID: op.sid,
			Error:     relayRpcErrorText(ev),
		})
		return
	}
	var resp v1.GetEventsResponse
	if err := proto.Unmarshal(ev.ResponseBytes, &resp); err != nil {
		e.handleEventsPageFetched(ctx, eventsPageResult{
			OpID:      op.opID,
			SessionID: op.sid,
			Error:     err.Error(),
		})
		return
	}
	e.handleEventsPageFetched(ctx, eventsPageResult{
		OpID:         op.opID,
		SessionID:    op.sid,
		WireEvents:   resp.Events,
		WireSnapshot: resp.SessionSnapshot,
		More:         resp.More,
		HasEarlier:   resp.HasEarlier,
	})
}

func (e *Engine) handleEarlierEventsRelayResult(ctx *StepContext, op *pendingRelayRpc, ev *security.NormalizedRelayRpcResult) {
	if isRelayRpcError(ev) {
		e.handleEarlierEventsPageFetched(ctx, eventsPageResult{
			OpID:      op.opID,
			SessionID: op.sid,
			Error:     relayRpcErrorText(ev),
		})
		return
	}
	var resp v1.GetEventsResponse
	if err := proto.Unmarshal(ev.ResponseBytes, &resp); err != nil {
		e.handleEarlierEventsPageFetched(ctx, eventsPageResult{
			OpID:      op.opID,
			SessionID: op.sid,
			Error:     err.Error(),
		})
		return
	}
	e.handleEarlierEventsPageFetched(ctx, eventsPageResult{
		OpID:       op.opID,
		SessionID:  op.sid,
		WireEvents: resp.Events,
		More:       resp.More,
		HasEarlier: resp.HasEarlier,
	})
}

func (e *Engine) handlePrefsGetRelayResult(ctx *StepContext, op *pendingRelayRpc, ev *security.NormalizedRelayRpcResult) {
	if isRelayRpcError(ev) {
		e.handleAccountPrefsFetched(ctx, accountPrefsResult{
			OpID:  op.opID,
			Error: relayRpcErrorText(ev),
		})
		return
	}
	var resp v1.GetAccountPrefsResponse
	if err := proto.Unmarshal(ev.ResponseBytes, &resp); err != nil {
		e.handleAccountPrefsFetched(ctx, accountPrefsResult{OpID: op.opID, Error: err.Error()})
		return
	}
	e.handleAccountPrefsFetched(ctx, accountPrefsResult{
		OpID:      op.opID,
		WirePrefs: resp.Object,
	})
}

func (e *Engine) handlePrefsPutRelayResult(ctx *StepContext, op *pendingRelayRpc, ev *security.NormalizedRelayRpcResult) {
	if isRelayRpcError(ev) {
		e.handleAccountPrefsPutResult(ctx, accountPrefsPutResult{
			OpID:  op.opID,
			Error: relayRpcErrorText(ev),
		})
		return
	}
	var resp v1.PutAccountPrefsResponse
	if err := proto.Unmarshal(ev.ResponseBytes, &resp); err != nil {
		e.handleAccountPrefsPutResult(ctx, accountPrefsPutResult{OpID: op.opID, Error: err.Error()})
		return
	}
	e.handleAccountPrefsPutResult(ctx, accountPrefsPutResult{
		OpID:        op.opID,
		Applied:     resp.Applied,
		WireCurrent: resp.Object,
	})
}

func (e *Engine) handleConnCheckHealthzRelayResult(ctx *StepContext, op *pendingRelayRpc, ev *security.NormalizedRelayRpcResult) {
	if op == nil || ev == nil {
		return
	}
	rtt := max(int64(0), e.monoMs-op.startedMonoMs)
	failed := isRelayRpcError(ev)
	detail := ""
	if failed {
		detail = relayRpcErrorText(ev)
	}
	ctx.HealthzProbeResults = append(ctx.HealthzProbeResults, HealthzProbeResult{
		OpID:        ev.OpID,
		OK:          !failed,
		RTTMs:       rtt,
		HTTPStatus:  ev.HTTPStatus,
		TimedOut:    ev.ConnectCode == security.ConnectCodeDeadlineExceeded,
		Canceled:    ev.ConnectCode == security.ConnectCodeCanceled,
		ErrorDetail: detail,
	})
}

func (e *Engine) handleHealthzRelayResult(ctx *StepContext, ev *security.NormalizedRelayRpcResult) {
	e.healthzInFlight = false
	e.healthzOpID = 0
	waiters := e.healthzWaiters
	e.healthzWaiters = nil
	if len(waiters) == 0 {
		return
	}
	if !isRelayRpcError(ev) && e.relayEpoch != "" {
		for _, leg := range waiters {
			if leg != nil && e.inFlightCmds[leg.requestID] != nil {
				e.sendForwardLegWithEpoch(ctx, leg, e.relayEpoch)
			}
		}
		return
	}
	code := relayRpcTransportCode(ev)
	detail := ev.DiagnosticMessage
	if detail == "" && e.relayEpoch == "" && !isRelayRpcError(ev) {
		code = errCodeUnavailable
		detail = "missing relay epoch"
	}
	source := corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT
	if !ev.NetworkError && !ev.UnresolvedHost && ev.ConnectCode != security.ConnectCodeUnavailable && ev.ConnectCode != security.ConnectCodeDeadlineExceeded {
		source = corev1.OutcomeSource_OUTCOME_SOURCE_LOCAL
	}
	for _, leg := range waiters {
		if leg == nil || e.inFlightCmds[leg.requestID] == nil {
			continue
		}
		e.handleCommandOutcomeInternal(ctx, &cmdOutcome{
			CommandOutcomeEvent: &corev1.CommandOutcomeEvent{
				RequestId:       leg.requestID,
				AttemptId:       leg.attemptID,
				Source:          source,
				NotForwarded:    true,
				TransportCode:   code,
				TransportDetail: detail,
			},
			HandedOff: false,
		})
	}
}

func (e *Engine) handleForwardRelayResult(ctx *StepContext, op *pendingRelayRpc, ev *security.NormalizedRelayRpcResult) {
	delete(e.forwardRelayOpByAttempt, op.attemptID)
	elapsedMs := float64(max(int64(0), e.monoMs-op.startedMonoMs))
	if elapsedMs <= 0 {
		elapsedMs = 0.01
	}

	if isRelayRpcError(ev) {
		if nf, ok := parseNotForwardedDetail(ev.ErrorDetails, op.attemptID, op.epoch); ok {
			detail := ev.DiagnosticMessage
			if nf.Reason == "machine_offline" {
				detail = ""
			}
			e.handleCommandOutcomeInternal(ctx, &cmdOutcome{
				CommandOutcomeEvent: &corev1.CommandOutcomeEvent{
					RequestId:       op.requestID,
					AttemptId:       op.attemptID,
					Source:          corev1.OutcomeSource_OUTCOME_SOURCE_SERVER,
					NotForwarded:    true,
					AttemptBound:    true,
					OuterReason:     nf.Reason,
					TransportCode:   security.ConnectCodeName(ev.ConnectCode),
					TransportDetail: detail,
					ElapsedMs:       elapsedMs,
				},
			})
			return
		}
		e.handleCommandOutcomeInternal(ctx, &cmdOutcome{
			CommandOutcomeEvent: &corev1.CommandOutcomeEvent{
				RequestId:       op.requestID,
				AttemptId:       op.attemptID,
				Source:          corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
				NotForwarded:    false,
				AttemptBound:    false,
				TransportCode:   relayRpcTransportCode(ev),
				TransportDetail: ev.DiagnosticMessage,
				ElapsedMs:       elapsedMs,
			},
			HandedOff: true,
		})
		return
	}

	var resp v1.ForwardResponse
	if err := proto.Unmarshal(ev.ResponseBytes, &resp); err != nil {
		e.handleCommandOutcomeInternal(ctx, &cmdOutcome{
			CommandOutcomeEvent: &corev1.CommandOutcomeEvent{
				RequestId:       op.requestID,
				AttemptId:       op.attemptID,
				Source:          corev1.OutcomeSource_OUTCOME_SOURCE_TRANSPORT,
				NotForwarded:    false,
				TransportCode:   errCodeUnknown,
				TransportDetail: err.Error(),
				ElapsedMs:       elapsedMs,
			},
			HandedOff: true,
		})
		return
	}

	e.handleCommandOutcomeInternal(ctx, &cmdOutcome{
		CommandOutcomeEvent: &corev1.CommandOutcomeEvent{
			RequestId:    op.requestID,
			AttemptId:    op.attemptID,
			Source:       corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
			AttemptBound: resp.AttemptId == op.attemptID,
			OuterOutcome: resp.Outcome,
			OuterReason:  resp.Reason,
			ElapsedMs:    elapsedMs,
		},
		HandedOff:    true,
		SealedResult: resp.Result,
	})
}

func (e *Engine) handlePushRelayResult(ctx *StepContext, op *pendingRelayRpc, ev *security.NormalizedRelayRpcResult) {
	p := op.push
	if p == nil {
		return
	}
	if isRelayRpcError(ev) {
		retryable := ev.NetworkError || ev.UnresolvedHost ||
			ev.ConnectCode == security.ConnectCodeUnknown ||
			ev.ConnectCode == security.ConnectCodeUnavailable ||
			ev.ConnectCode == security.ConnectCodeDeadlineExceeded
		e.emitPushRpcResult(ctx, &corev1.PushRpcResultEffect{
			OpId:      p.opID,
			Ok:        false,
			Retryable: retryable,
			Error:     relayRpcErrorText(ev),
		})
		return
	}
	switch op.kind {
	case relayRpcPushKey:
		var resp v1.GetPushKeyResponse
		if err := proto.Unmarshal(ev.ResponseBytes, &resp); err != nil {
			e.emitPushRpcResult(ctx, &corev1.PushRpcResultEffect{OpId: p.opID, Ok: false, Error: err.Error()})
			return
		}
		if p.getKey {
			e.emitPushRpcResult(ctx, &corev1.PushRpcResultEffect{
				OpId:      p.opID,
				Ok:        true,
				PublicKey: resp.PublicKey,
			})
			return
		}
		kinds := machineNotificationKinds(p.kinds, resp.MachineDiskNotifications)
		if p.setWebSub {
			e.emitRelayRpc(
				ctx,
				corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_SUBSCRIPTION,
				e.cachedToken,
				relayRpcDefaultTimeoutMs,
				"",
				mustMarshal((&v1.SetPushSubscriptionRequest{
					SubscriptionJson: p.subscriptionJSON,
					Kinds:            kinds,
				})),
				&pendingRelayRpc{kind: relayRpcPushSub, opID: p.opID, push: p},
			)
			return
		}
		if p.setTarget {
			e.emitRelayRpc(
				ctx,
				corev1.RelayRpcMethod_RELAY_RPC_METHOD_SET_PUSH_TARGET,
				e.cachedToken,
				relayRpcDefaultTimeoutMs,
				"",
				mustMarshal((&v1.SetPushTargetRequest{
					Type:   p.pushType,
					Target: p.target,
					Kinds:  kinds,
				})),
				&pendingRelayRpc{kind: relayRpcPushTarget, opID: p.opID, push: p},
			)
			return
		}
	case relayRpcPushSub:
		e.emitPushRpcResult(ctx, &corev1.PushRpcResultEffect{OpId: p.opID, Ok: true, Enabled: true})
	case relayRpcPushTarget:
		var resp v1.SetPushTargetResponse
		if err := proto.Unmarshal(ev.ResponseBytes, &resp); err != nil {
			e.emitPushRpcResult(ctx, &corev1.PushRpcResultEffect{OpId: p.opID, Ok: false, Error: err.Error()})
			return
		}
		e.emitPushRpcResult(ctx, &corev1.PushRpcResultEffect{
			OpId:    p.opID,
			Ok:      true,
			Enabled: resp.Enabled,
		})
	}
}

func (e *Engine) handleStreamRawFrame(ctx *StepContext, ev *corev1.StreamRawFrameEvent) {
	if ev == nil || ev.LegId != e.legID || !e.running || len(ev.RawServerFrame) == 0 {
		return
	}
	// Preserve exact signed PeerFrameDelivery bytes (field 11) without re-encoding.
	if rawDelivery, rawResult := extractRawPeerFrameFields(ev.RawServerFrame); len(rawDelivery) > 0 {
		if e.liveness != nil {
			e.liveness.OnFrame(e.monoMs, false)
		}
		e.emitCoordEffects(ctx, e.ensureTransportCoord().OnSignalReceived(e.nowMs, rawDelivery))
		return
	} else if len(rawResult) > 0 {
		if e.liveness != nil {
			e.liveness.OnFrame(e.monoMs, false)
		}
		var res v1.PeerFrameResult
		if proto.Unmarshal(rawResult, &res) == nil && len(res.FrameId) > 0 {
			e.handleDirectSignalDelivery(ctx, &corev1.DirectSignalDeliveryEvent{
				FrameId:      res.FrameId,
				Status:       uint32(res.Status),
				RetryAfterMs: uint64(res.RetryAfterMs),
			})
		}
		return
	}

	var sf v1.ServerFrame
	if proto.Unmarshal(ev.RawServerFrame, &sf) != nil {
		return
	}
	if ready, ok := sf.Kind.(*v1.ServerFrame_Ready); ok {
		var serverTimeMs int64
		if ready.Ready != nil {
			serverTimeMs = ready.Ready.ServerTimeMs
		}
		e.emitCoordEffects(ctx, e.ensureTransportCoord().SetRelayStun(e.nowMs, ready.Ready.GetStunUrls()))
		e.handleStreamReady(ctx, &corev1.StreamReadyEvent{
			LegId:        ev.LegId,
			ServerTimeMs: serverTimeMs,
		})
		return
	}
	_, isHeartbeat := sf.Kind.(*v1.ServerFrame_Heartbeat)
	if e.liveness != nil {
		e.liveness.OnFrame(e.monoMs, isHeartbeat)
	}
	if e.w.World.Connection == lists.ConnConnecting {
		e.w.World.Connection = lists.ConnConnected
		e.w.DisconnectedAtMs = 0
		e.connStep = world.ConnectStepNone
		e.w.ConnectionReason = world.Reason{}
		ctx.Dirty.MarkAll()
	}
	switch k := sf.Kind.(type) {
	case *v1.ServerFrame_Heartbeat:
		return
	case *v1.ServerFrame_MachineUpdated:
		if k.MachineUpdated != nil && k.MachineUpdated.Machine != nil && k.MachineUpdated.Machine.Id != "" {
			wm := k.MachineUpdated.Machine
			e.nextPushSeq++
			e.machinePushes[wm.Id] = e.nextPushSeq
			e.openWireDirectoryBatchTag(ctx, []*v1.Machine{wm}, nil, nil, nil, dirBatchMeta{
				kind: dirKindStreamMachine, legID: ev.LegId, wm: wm,
			})
		}
	case *v1.ServerFrame_MachineRemoved:
		if k.MachineRemoved != nil && k.MachineRemoved.MachineId != "" {
			mid := k.MachineRemoved.MachineId
			e.nextPushSeq++
			e.removedPushes[mid] = e.nextPushSeq
			e.dropMachine(ctx, mid)
			e.requestSyncSecurity(ctx, true)
			e.updateLivePollers(ctx)
			ctx.Dirty.MarkAll()
		}
	case *v1.ServerFrame_SessionUpdated:
		if k.SessionUpdated != nil && k.SessionUpdated.Session != nil && k.SessionUpdated.Session.SessionId != "" {
			ws := k.SessionUpdated.Session
			sid := ws.SessionId
			e.nextPushSeq++
			e.sessionPushes[sid] = e.nextPushSeq
			e.openWireDirectoryBatchTag(ctx, nil, []*v1.RemoteSession{ws}, nil, nil, dirBatchMeta{
				kind: dirKindStreamSession, legID: ev.LegId, sid: sid, ws: ws,
			})
		}
	case *v1.ServerFrame_EventsAppended:
		if k.EventsAppended != nil && k.EventsAppended.SessionId != "" {
			e.handleEventsAppended(ctx, k.EventsAppended.SessionId, k.EventsAppended.Events)
		}
	case *v1.ServerFrame_AccountPrefsUpdated:
		if k.AccountPrefsUpdated != nil && k.AccountPrefsUpdated.Object != nil &&
			k.AccountPrefsUpdated.Object.ObjectId == ProjectPrefsObjectID {
			e.openWireDirectoryBatchTag(ctx, nil, nil, nil, []*v1.AccountPrefsObject{k.AccountPrefsUpdated.Object}, dirBatchMeta{
				kind: dirKindStreamPrefs, legID: ev.LegId,
			})
		}
	case *v1.ServerFrame_DeviceUpdated:
		if k.DeviceUpdated != nil && k.DeviceUpdated.Device != nil && k.DeviceUpdated.Device.Id != "" {
			wd := k.DeviceUpdated.Device
			e.nextPushSeq++
			e.devicePushes[wd.Id] = e.nextPushSeq
			e.openWireDirectoryBatchTag(ctx, nil, nil, []*v1.Device{wd}, nil, dirBatchMeta{
				kind: dirKindStreamDevice, legID: ev.LegId, wd: wd,
			})
		}
	case *v1.ServerFrame_DeviceRemoved:
		if k.DeviceRemoved != nil && k.DeviceRemoved.DeviceId != "" {
			did := k.DeviceRemoved.DeviceId
			e.nextPushSeq++
			e.removedPushes[did] = e.nextPushSeq
			delete(e.devices, did)
			if e.secEngine != nil {
				e.secEngine.SetDeviceDirectory(e.securityDeviceOffers())
			}
			e.requestSyncSecurity(ctx, true)
			ctx.Dirty.Add(true, false, false)
			ctx.Dirty.MarkDevices()
			ctx.Dirty.MarkSecurity()
		}
	}
}

// extractRawPeerFrameFields scans top-level protobuf fields of ServerFrame for
// field 11 (PeerFrameDelivery) and field 12 (PeerFrameResult) without decoding
// or re-encoding the signed peer packet bytes.
func extractRawPeerFrameFields(b []byte) (delivery []byte, result []byte) {
	for len(b) > 0 {
		num, wtyp, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, nil
		}
		b = b[n:]
		if (num == 11 || num == 12) && wtyp == protowire.BytesType {
			val, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, nil
			}
			if num == 11 {
				delivery = val
			} else {
				result = val
			}
			b = b[m:]
			continue
		}
		m := protowire.ConsumeFieldValue(num, wtyp, b)
		if m < 0 {
			return nil, nil
		}
		b = b[m:]
	}
	return delivery, result
}

func isRelayRpcError(ev *security.NormalizedRelayRpcResult) bool {
	return ev.TransportErrorKind != corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NONE ||
		ev.ConnectCode != 0 || ev.NetworkError || ev.UnresolvedHost || ev.DiagnosticMessage != ""
}

func isRelayRpcTimeout(ev *security.NormalizedRelayRpcResult) bool {
	return ev != nil && (ev.TransportErrorKind == corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_TIMEOUT ||
		ev.ConnectCode == security.ConnectCodeDeadlineExceeded)
}

func relayRpcErrorText(ev *security.NormalizedRelayRpcResult) string {
	if ev.DiagnosticMessage != "" {
		return ev.DiagnosticMessage
	}
	if ev.ConnectCode != 0 {
		return security.ConnectCodeName(ev.ConnectCode)
	}
	if ev.UnresolvedHost {
		return errCodeUnresolvedHost
	}
	return "network error"
}

func relayRpcTransportCode(ev *security.NormalizedRelayRpcResult) string {
	if ev.UnresolvedHost {
		return errCodeUnresolvedHost
	}
	if ev.NetworkError {
		if ev.ConnectCode == security.ConnectCodeDeadlineExceeded {
			return "deadline_exceeded"
		}
		return errCodeNetwork
	}
	if ev.ConnectCode != 0 {
		return security.ConnectCodeName(ev.ConnectCode)
	}
	return errCodeUnknown
}

func parseNotForwardedDetail(details []security.RpcErrorDetail, attemptID, epoch string) (*v1.NotForwarded, bool) {
	if attemptID == "" || epoch == "" {
		return nil, false
	}
	for _, d := range details {
		if len(d.Value) == 0 {
			continue
		}
		if strings.TrimPrefix(d.TypeName, "type.googleapis.com/") != notForwardedTypeName {
			continue
		}
		var nf v1.NotForwarded
		if proto.Unmarshal(d.Value, &nf) != nil {
			continue
		}
		if nf.AttemptId == attemptID && nf.RelayEpoch == epoch {
			return &nf, true
		}
	}
	return nil, false
}
