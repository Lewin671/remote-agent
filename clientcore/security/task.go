package security

import (
	"errors"
	"slices"

	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

type secEventKind uint8

const (
	evStart secEventKind = iota
	evSign
	evAgree
	evBatch
	evKeyGen
	evEncap
	evStorage
	evRPC
	evEntropy
	evUnlocked
	evChildDone
)

type recoveryContextResult struct {
	resp            *v1.GetRecoveryContextResponse
	pin             devicesec.Pin
	acctPub         [32]byte
	rawStates       [][]byte
	rawProofs       [][]byte
	pqKeys          devicesec.ChainPQKeys
	memberMLKemPubs map[string][]byte
}

const (
	keyDevEd      = corev1.SecurityKeyKind_SECURITY_KEY_KIND_DEVICE_ED
	keyDevX       = corev1.SecurityKeyKind_SECURITY_KEY_KIND_DEVICE_X
	keyCandEd     = corev1.SecurityKeyKind_SECURITY_KEY_KIND_CANDIDATE_ED
	keyCandX      = corev1.SecurityKeyKind_SECURITY_KEY_KIND_CANDIDATE_X
	keyEphemX     = corev1.SecurityKeyKind_SECURITY_KEY_KIND_EPHEMERAL_X
	keyDevMLKEM   = corev1.SecurityKeyKind_SECURITY_KEY_KIND_DEVICE_MLKEM
	keyDevMLDSA   = corev1.SecurityKeyKind_SECURITY_KEY_KIND_DEVICE_MLDSA
	keyCandMLKEM  = corev1.SecurityKeyKind_SECURITY_KEY_KIND_CANDIDATE_MLKEM
	keyCandMLDSA  = corev1.SecurityKeyKind_SECURITY_KEY_KIND_CANDIDATE_MLDSA
	keyEphemMLKEM = corev1.SecurityKeyKind_SECURITY_KEY_KIND_EPHEMERAL_MLKEM

	bktRec    = corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_RECORD
	bktOp     = corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_OPERATION
	bktIntent = corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_REGISTRATION_INTENT
	bktCand   = corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_PAIRING_CANDIDATE
	bktProf   = corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_PUBLIC_PROFILE
	bktNotify = corev1.SecurityStoreBucket_SECURITY_STORE_BUCKET_NOTIFY_RECORD
)

type secEvent struct {
	kind    secEventKind
	tag     uint8
	err     error
	bytes   []byte
	rpcErr  *rpcError
	storage *storageReply
	encap   []*corev1.SecurityEncapsulatedPair
	batch   []*corev1.SecurityCryptoBatchResult
	nowMs   int64
	op      *PersistedOperation
	rec     *PersistedRecord
	state   *devicesec.State
	lease   *devicesec.LeaseCertificate
	seal    *SealResult
	opened  []OpenResult
	str     string
	wfRes   *WorkflowResult
	recCtx  *recoveryContextResult
	fgGen   uint64
	target  taskTarget
}

type secTask interface {
	step(e *Engine, ev *secEvent) error
}

type taskFailer interface {
	onError(e *Engine, err error)
}

type taskCanceler interface {
	cancelOnClear(e *Engine, seenActions map[uint64]bool)
}

type taskBase struct {
	_      [0]func() // keep comparable=false so tasks cannot be compared or stored as map keys
	fgGen  uint64
	target taskTarget
	stage  uint8
}

//go:noinline
func (b *taskBase) acceptStart(ev *secEvent) {
	if ev != nil && ev.kind == evStart && ev.target.kind != targetNone {
		b.fgGen, b.target = ev.fgGen, ev.target
	}
}

//go:noinline
func (b *taskBase) onError(e *Engine, err error) {
	e.failTarget(b.target, err)
}

func (b *taskBase) cancelOnClear(e *Engine, seenActions map[uint64]bool) {
	e.cancelTargetForClear(b.target, seenActions)
}

func (e *Engine) cancelTaskForClear(t secTask, seenActions map[uint64]bool) {
	if t == nil {
		return
	}
	if c, ok := t.(taskCanceler); ok {
		c.cancelOnClear(e, seenActions)
	}
}

func (e *Engine) cancelTargetForClear(t taskTarget, seenActions map[uint64]bool) {
	switch t.kind {
	case targetTask:
		e.cancelTaskForClear(t.task, seenActions)
	case targetAction, targetActionStatus, targetSerializedOp:
		if t.actionID != 0 && !seenActions[t.actionID] {
			seenActions[t.actionID] = true
			e.emitActionResult(t.actionID, nil, devicesec.ErrStale)
		}
	}
}

//go:noinline
func (e *Engine) stepTask(t secTask, ev *secEvent) {
	if err := t.step(e, ev); err != nil {
		if f, ok := t.(taskFailer); ok {
			f.onError(e, err)
		}
	}
}

func (e *Engine) finishTaskEv(nowMs int64, opID uint64, errStr string, se secEvent) []*corev1.Effect {
	e.touchNow(nowMs)
	if w, ok := e.takeTask(opID); ok && w.task != nil {
		se.tag = w.tag
		if errStr != "" {
			se.err = errors.New(errStr)
		}
		e.stepTask(w.task, &se)
	}
	return e.DrainEffects()
}

type queuedOp struct {
	actionID  uint64
	requireFG bool
	task      secTask
	poll      *activePoll
	pollDone  secTask
}

type taskWait struct {
	task       secTask
	target     taskTarget
	tag        uint8
	cachePeerX [32]byte
	cachePeer  bool
}

type entropyTaskWait struct {
	need int
	task secTask
	tag  uint8
}

// AuthTokenResult reports the outcome of a Core-managed login/token resolution.
type AuthTokenResult struct {
	Token          string
	ExpiresMs      int64
	Removed        bool
	UnresolvedHost bool
	ErrorCode      string
	Error          string
}

// AsyncSink receives tagged async completions from Engine without per-call closures.
type AsyncSink interface {
	OnOpenBatchDone(tag uint64, results []OpenResult)
	OnSealEnvelopeDone(tag uint64, res SealResult, err error)
	OnSyncStatesDone(tag uint64, err error)
	OnAuthTokenDone(tag uint64, res AuthTokenResult)
	OnKeySignDone(tag uint64, sig []byte, err error)
	OnKeyAgreeDone(tag uint64, shared []byte, err error)
	OnSecurityStateChanged()
}

type taskTargetKind uint8

const (
	targetNone taskTargetKind = iota
	targetTask
	targetAction
	targetActionStatus
	targetSerializedOp
)

type taskTarget struct {
	kind     taskTargetKind
	task     secTask
	tag      uint8
	actionID uint64
}

func parentTarget(task secTask, tag uint8) taskTarget {
	return taskTarget{kind: targetTask, task: task, tag: tag}
}

func serializedTarget(actionID uint64) taskTarget {
	return taskTarget{kind: targetSerializedOp, actionID: actionID}
}

func serializedPollTarget(task secTask) taskTarget {
	return taskTarget{kind: targetSerializedOp, task: task}
}

func actionTarget(actionID uint64, kind taskTargetKind) taskTarget {
	return taskTarget{kind: kind, actionID: actionID}
}

//go:noinline
func (e *Engine) completeTarget(t taskTarget, ev *secEvent) {
	if ev == nil {
		ev = &secEvent{}
	}
	switch t.kind {
	case targetTask:
		if t.task != nil {
			ev.kind, ev.tag = evChildDone, t.tag
			e.stepTask(t.task, ev)
		}
	case targetSerializedOp:
		wf := e.ensureWF()
		wf.opBusy = false
		wf.activeOpActionID = 0
		if t.task != nil {
			ev.kind, ev.tag = evChildDone, t.tag
			e.stepTask(t.task, ev)
		} else {
			e.emitActionResult(t.actionID, ev.wfRes, ev.err)
			e.emitStatusChanged()
		}
		e.pumpNextOp()
	case targetAction:
		e.emitActionResult(t.actionID, ev.wfRes, ev.err)
	case targetActionStatus:
		e.emitActionResult(t.actionID, ev.wfRes, ev.err)
		e.emitStatusChanged()
	}
}

//go:noinline
func (e *Engine) failTarget(t taskTarget, err error) {
	e.completeTarget(t, &secEvent{err: err, rpcErr: asRpcError(err)})
}

//go:noinline
func (e *Engine) okTarget(t taskTarget, res *WorkflowResult) {
	e.completeTarget(t, &secEvent{wfRes: res})
}

//go:noinline
func (e *Engine) discardCandidatePair(edSlot, xSlot string) {
	if edSlot != "" {
		e.reqKeyDiscard(keyCandEd, edSlot)
	}
	if xSlot != "" {
		e.reqKeyDiscard(keyCandX, xSlot)
	}
}

//go:noinline
func (e *Engine) discardCandidatePQ(mlkemSlot, mldsaSlot string) {
	if mlkemSlot != "" {
		e.reqKeyDiscard(keyCandMLKEM, mlkemSlot)
	}
	if mldsaSlot != "" {
		e.reqKeyDiscard(keyCandMLDSA, mldsaSlot)
	}
}

//go:noinline
func (e *Engine) emitTokenUpdated(token string, expiresMs int64, cleared bool) {
	e.out = append(e.out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_SecurityTokenUpdated{
		SecurityTokenUpdated: &corev1.SecurityTokenUpdatedEffect{Token: token, ExpiresMs: expiresMs, Cleared: cleared},
	}}),
	)
}

//go:noinline
func (e *Engine) fireNotifyRecord(rec *PersistedRecord, head devicesec.State, rev string) {
	if ntf := e.buildNotifyRecordBytes(rec, head); len(ntf) > 0 {
		e.fireStorage(&corev1.SecurityStorageEffect{
			Op: corev1.SecurityStorageOp_SECURITY_STORAGE_OP_WRITE_CAS, Bucket: bktNotify, Key: "notify", NextRevision: rev, Data: ntf,
		})
	}
}

//go:noinline
func (e *Engine) installCommittedAccount(server, rev string, rec *PersistedRecord, prof *PersistedPublicProfile, st *storageReply, fallbackEd, fallbackX []byte) {
	wf := e.ensureWF()
	wf.server, wf.record, wf.recordRev = server, rec, rev
	wf.pendingOp, wf.pendingOpRev, wf.regIntent, wf.regIntentRev, wf.cachedToken, wf.tokenExpiresMs = nil, "", nil, "", "", 0
	wf.publicProfiles[PublicProfileStorageKey(server, rec.Pin)] = prof
	wf.legacyRepairNotice, wf.deviceEdPresent, wf.deviceXPresent = false, true, true
	if st != nil && len(st.deviceEdPub) == 32 {
		wf.deviceEdPub = slices.Clone(st.deviceEdPub)
	} else if len(fallbackEd) == 32 {
		wf.deviceEdPub = slices.Clone(fallbackEd)
	}
	if st != nil && len(st.deviceXPub) == 32 {
		wf.deviceXPub = slices.Clone(st.deviceXPub)
	} else if len(fallbackX) == 32 {
		wf.deviceXPub = slices.Clone(fallbackX)
	}
	if st != nil && len(st.deviceMLKemPub) == devicesec.MLKEM768PublicKeySize {
		wf.deviceMLKemPresent, wf.deviceMLKemPub = true, slices.Clone(st.deviceMLKemPub)
	} else if rec != nil && len(rec.DeviceMLKemPub) == devicesec.MLKEM768PublicKeySize {
		wf.deviceMLKemPresent, wf.deviceMLKemPub = true, slices.Clone(rec.DeviceMLKemPub)
	}
	if st != nil && len(st.deviceMLDSAPub) == devicesec.MLDSA65PublicKeySize {
		wf.deviceMLDSAPresent, wf.deviceMLDSAPub = true, slices.Clone(st.deviceMLDSAPub)
	} else if rec != nil && len(rec.AuthorityMLDSAPub) == devicesec.MLDSA65PublicKeySize {
		wf.deviceMLDSAPresent, wf.deviceMLDSAPub = true, slices.Clone(rec.AuthorityMLDSAPub)
	}
}

func (e *Engine) regTask(w taskWait) uint64 {
	if e.tasks == nil {
		e.tasks = make(map[uint64]taskWait)
	}
	opID := e.allocOp()
	e.tasks[opID] = w
	return opID
}

func (e *Engine) takeTask(opID uint64) (taskWait, bool) {
	if e.tasks == nil {
		return taskWait{}, false
	}
	w, ok := e.tasks[opID]
	if ok {
		delete(e.tasks, opID)
	}
	return w, ok
}

//go:noinline
func (e *Engine) waitSign(kind corev1.SecurityKeyKind, slot string, msg []byte, task secTask, tag uint8) {
	e.out = append(e.out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_SecurityKeySign{
		SecurityKeySign: &corev1.SecurityKeySignEffect{OpId: e.regTask(taskWait{task: task, tag: tag}), KeyKind: kind, Slot: slot, Message: slices.Clone(msg)},
	}}),
	)
}

//go:noinline
func (e *Engine) waitSignPQ(kind corev1.SecurityKeyKind, slot string, msg []byte, ctx string, task secTask, tag uint8) {
	e.out = append(e.out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_SecurityKeySign{
		SecurityKeySign: &corev1.SecurityKeySignEffect{OpId: e.regTask(taskWait{task: task, tag: tag}), KeyKind: kind, Slot: slot, Message: slices.Clone(msg), Context: ctx},
	}}),
	)
}

//go:noinline
func (e *Engine) waitAgreeHybrid(xKind corev1.SecurityKeyKind, xSlot string, mlkemKind corev1.SecurityKeyKind, mlkemSlot string, enc, info, exportLabel []byte, task secTask, tag uint8) {
	opID := e.regTask(taskWait{task: task, tag: tag})
	e.out = append(e.out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_SecurityKeyAgree{
		SecurityKeyAgree: &corev1.SecurityKeyAgreeEffect{
			OpId:         opID,
			KeyKind:      xKind,
			Slot:         xSlot,
			PeerPublic:   slices.Clone(enc),
			MlkemKeyKind: mlkemKind,
			MlkemSlot:    mlkemSlot,
			Info:         slices.Clone(info),
			ExportLabel:  slices.Clone(exportLabel),
		},
	}}),
	)
}

//go:noinline
func (e *Engine) waitAgree(kind corev1.SecurityKeyKind, slot string, peerX [32]byte, cachePeer bool, task secTask, tag uint8) {
	if cachePeer && kind == keyDevX && slot == "" {
		if sec, ok := e.peerShared[peerX]; ok {
			e.stepTask(task, &secEvent{kind: evAgree, tag: tag, bytes: slices.Clone(sec[:])})
			return
		}
	}
	opID := e.regTask(taskWait{task: task, tag: tag, cachePeerX: peerX, cachePeer: cachePeer && kind == keyDevX && slot == ""})
	e.out = append(e.out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_SecurityKeyAgree{
		SecurityKeyAgree: &corev1.SecurityKeyAgreeEffect{OpId: opID, KeyKind: kind, Slot: slot, PeerPublic: slices.Clone(peerX[:])},
	}}),
	)
}

//go:noinline
func (e *Engine) waitBatch(items []*corev1.SecurityCryptoBatchItem, task secTask, tag uint8) {
	e.out = append(e.out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_SecurityCryptoBatch{SecurityCryptoBatch: &corev1.SecurityCryptoBatchEffect{OpId: e.regTask(taskWait{task: task, tag: tag}), Items: items}}}))
}

//go:noinline
func (e *Engine) waitKeyGen(kind corev1.SecurityKeyKind, slot string, persist bool, task secTask, tag uint8) {
	e.out = append(e.out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_SecurityKeyGenerate{
		SecurityKeyGenerate: &corev1.SecurityKeyGenerateEffect{OpId: e.regTask(taskWait{task: task, tag: tag}), KeyKind: kind, Slot: slot, Persist: persist},
	}}),
	)
}

//go:noinline
func (e *Engine) waitEncap(recipients []*corev1.SecurityEncapsulateRecipient, task secTask, tag uint8) {
	e.out = append(e.out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_SecurityKeyEncapsulate{
		SecurityKeyEncapsulate: &corev1.SecurityKeyEncapsulateEffect{OpId: e.regTask(taskWait{task: task, tag: tag}), Recipients: recipients},
	}}),
	)
}

//go:noinline
func (e *Engine) waitStorage(eff *corev1.SecurityStorageEffect, task secTask, tag uint8) {
	if task != nil {
		eff.OpId = e.regTask(taskWait{task: task, tag: tag})
	} else {
		eff.OpId = e.allocOp()
	}
	e.out = append(e.out, securityEff(&corev1.SecurityEffect{Effect: &corev1.SecurityEffect_SecurityStorage{SecurityStorage: eff}}))
}

func (e *Engine) fireStorage(eff *corev1.SecurityStorageEffect) { e.waitStorage(eff, nil, 0) }

//go:noinline
func (e *Engine) waitRPC(method corev1.RelayRpcMethod, server, token string, reqBytes []byte, task secTask, tag uint8) {
	e.waitRPCTimeout(method, server, token, reqBytes, 0, task, tag)
}

//go:noinline
func (e *Engine) waitRPCTimeout(method corev1.RelayRpcMethod, server, token string, reqBytes []byte, timeoutMs int64, task secTask, tag uint8) uint64 {
	var opID uint64
	if task != nil {
		opID = e.regTask(taskWait{task: task, tag: tag})
	} else {
		opID = e.allocOp()
	}
	if timeoutMs <= 0 {
		timeoutMs = 15_000
		if method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES {
			timeoutMs = 5_000
		}
	}
	e.out = append(e.out, transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_RelayRpc{
		RelayRpc: &corev1.RelayRpcEffect{
			OpId:         opID,
			Method:       method,
			Path:         RelayRpcPath(method),
			Server:       server,
			AuthToken:    token,
			TimeoutMs:    timeoutMs,
			RequestBytes: reqBytes,
		},
	}}),
	)
	return opID
}

//go:noinline
func (e *Engine) cancelRPC(opID uint64) {
	if opID == 0 {
		return
	}
	delete(e.tasks, opID)
	e.out = append(e.out, transportEff(&corev1.TransportEffect{Effect: &corev1.TransportEffect_RelayRpcCancel{
		RelayRpcCancel: &corev1.RelayRpcCancelEffect{OpId: opID},
	}}),
	)
}

func (e *Engine) fireRPC(method corev1.RelayRpcMethod, server, token string, reqBytes []byte) {
	e.waitRPC(method, server, token, reqBytes, nil, 0)
}

func mustMarshal(m proto.Message) []byte {
	b, err := proto.Marshal(m)
	if err != nil {
		panic(err)
	}
	return b
}

//go:noinline
func (e *Engine) waitProtoRPC(method corev1.RelayRpcMethod, server, token string, msg proto.Message, task secTask) {
	e.waitRPC(method, server, token, mustMarshal(msg), task, 0)
}

//go:noinline
func (e *Engine) waitProtoRPCTimeout(method corev1.RelayRpcMethod, server, token string, msg proto.Message, timeoutMs int64, task secTask) uint64 {
	return e.waitRPCTimeout(method, server, token, mustMarshal(msg), timeoutMs, task, 0)
}

//go:noinline
func (e *Engine) fireProtoRPC(method corev1.RelayRpcMethod, server, token string, msg proto.Message) {
	e.fireRPC(method, server, token, mustMarshal(msg))
}

//go:noinline
func (e *Engine) callAuthedProtoRPC(method corev1.RelayRpcMethod, server string, fgGen uint64, msg proto.Message, target taskTarget) {
	e.callAuthedRpc(method, server, "", fgGen != 0, fgGen, mustMarshal(msg), target)
}

//go:noinline
func (e *Engine) readBootstrapStorage(task secTask) {
	e.waitStorage(&corev1.SecurityStorageEffect{Op: corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP}, task, 0)
}

//go:noinline
func (e *Engine) writeStorageCAS(bucket corev1.SecurityStoreBucket, key, expectedRev, nextRev string, createOnly bool, data []byte, task secTask) {
	e.waitStorage(&corev1.SecurityStorageEffect{
		Op: corev1.SecurityStorageOp_SECURITY_STORAGE_OP_WRITE_CAS, Bucket: bucket, Key: key,
		ExpectedRevision: expectedRev, NextRevision: nextRev, CreateOnly: createOnly, Data: data,
	}, task, 0)
}

//go:noinline
func (e *Engine) deleteStorageCAS(bucket corev1.SecurityStoreBucket, key, expectedRev string, task secTask) {
	e.waitStorage(&corev1.SecurityStorageEffect{
		Op: corev1.SecurityStorageOp_SECURITY_STORAGE_OP_DELETE_CAS, Bucket: bucket, Key: key, ExpectedRevision: expectedRev,
	}, task, 0)
}

//go:noinline
func (e *Engine) fireDeleteStorage(bucket corev1.SecurityStoreBucket, key string) {
	e.fireStorage(&corev1.SecurityStorageEffect{Op: corev1.SecurityStorageOp_SECURITY_STORAGE_OP_DELETE_CAS, Bucket: bucket, Key: key})
}

//go:noinline
func (e *Engine) batchCommitStorage(promoteEd, promoteX string, discard []string, clearLogin bool, batch []*corev1.SecurityStorageWrite, task secTask) {
	e.batchCommitStoragePQ(promoteEd, promoteX, "", "", discard, clearLogin, batch, task)
}

//go:noinline
func (e *Engine) batchCommitStoragePQ(promoteEd, promoteX, promoteMLKEM, promoteMLDSA string, discard []string, clearLogin bool, batch []*corev1.SecurityStorageWrite, task secTask) {
	e.waitStorage(&corev1.SecurityStorageEffect{
		Op: corev1.SecurityStorageOp_SECURITY_STORAGE_OP_BATCH_COMMIT, PromoteEdSlot: promoteEd, PromoteXSlot: promoteX,
		PromoteMlkemSlot: promoteMLKEM, PromoteMldsaSlot: promoteMLDSA,
		DiscardSlots: discard, ClearLoginToken: clearLogin, Batch: batch,
	}, task, 0)
}

func (e *Engine) newPreparedOp(server, memberID string, kind PendingOpKind, action PendingOpAction, parent devicesec.Hash) *PersistedOperation {
	return &PersistedOperation{ID: e.nextWorkflowToken(), Revision: 1, Server: server, MemberID: memberID, Kind: kind, Parent: parent, Phase: PendingOpPhasePrepared, Action: action}
}

//go:noinline
func buildAccountCommitWrites(
	server string, pin devicesec.Pin, profBytes, recBytes []byte,
	createRec bool, expectedRecRev, nextRev, expectedOpRev string,
	removeOp bool, expectedIntentRev, clearPairingKey string,
) []*corev1.SecurityStorageWrite {
	batch := []*corev1.SecurityStorageWrite{
		{Bucket: bktProf, Key: PublicProfileStorageKey(server, pin), NextRevision: nextRev, Data: profBytes},
		{Bucket: bktRec, Key: "record", CreateOnly: createRec, ExpectedRevision: expectedRecRev, NextRevision: nextRev, Data: recBytes},
	}
	if removeOp {
		batch = append(batch, &corev1.SecurityStorageWrite{Bucket: bktOp, Key: "pending", ExpectedRevision: expectedOpRev, Remove: true})
	}
	if expectedIntentRev != "" {
		batch = append(batch, &corev1.SecurityStorageWrite{Bucket: bktIntent, Key: "intent", ExpectedRevision: expectedIntentRev, Remove: true})
	}
	if clearPairingKey != "" {
		batch = append(batch, &corev1.SecurityStorageWrite{Bucket: bktCand, Key: clearPairingKey, Remove: true})
	}
	return batch
}

//go:noinline
func (e *Engine) waitEntropy(minBytes int, task secTask, tag uint8) {
	if e.entropy.Avail() >= minBytes {
		e.stepTask(task, &secEvent{kind: evEntropy, tag: tag})
		return
	}
	wf := e.ensureWF()
	wf.entropyWait = append(wf.entropyWait, entropyTaskWait{need: minBytes, task: task, tag: tag})
	e.emitEntropyNeed(minBytes)
}

func (e *Engine) runOpTask(actionID uint64, requireFG bool, task secTask) {
	wf := e.ensureWF()
	if wf.clearing {
		e.emitActionResult(actionID, nil, devicesec.ErrStale)
		return
	}
	item := queuedOp{actionID: actionID, requireFG: requireFG, task: task}
	if wf.opBusy {
		wf.opQueue = append(wf.opQueue, item)
		return
	}
	wf.opBusy = true
	e.startQueuedOp(item)
}

func (e *Engine) runSerializedPollTask(poll *activePoll, task secTask, pollDone secTask) {
	wf := e.ensureWF()
	if wf.clearing {
		return
	}
	poll.inFlight = true
	item := queuedOp{requireFG: true, task: task, poll: poll, pollDone: pollDone}
	if wf.opBusy {
		wf.opQueue = append(wf.opQueue, item)
		return
	}
	wf.opBusy = true
	e.startQueuedOp(item)
}

func (e *Engine) startQueuedOp(item queuedOp) {
	wf := e.ensureWF()
	target := serializedTarget(item.actionID)
	if item.pollDone != nil {
		target = serializedPollTarget(item.pollDone)
	}
	wf.activeOpActionID = item.actionID
	if item.poll != nil {
		if wf.activePoll != item.poll {
			wf.opBusy = false
			wf.activeOpActionID = 0
			e.pumpNextOp()
			return
		}
		if item.poll.kind == PollInitiatorDelivery && (wf.pendingOp == nil || len(wf.pendingOp.Delivery) == 0) {
			e.okTarget(target, nil)
			return
		}
		if item.poll.kind == PollRecoveryWindow && (wf.pendingOp == nil || wf.pendingOp.Kind != PendingOpKindRecovery || wf.pendingOp.Recovery == nil || wf.pendingOp.Recovery.RecoveryID == "") {
			wf.activePoll = nil
			e.cancelSecurityPollTimer()
			wf.opBusy = false
			wf.activeOpActionID = 0
			e.pumpNextOp()
			return
		}
	}
	if item.requireFG && !wf.foreground {
		e.failTarget(target, fatalWfError("foreground", WorkflowReasonPagePaused, ""))
		return
	}
	e.stepTask(item.task, &secEvent{kind: evStart, fgGen: wf.fgGen, target: target})
}

func (e *Engine) pumpNextOp() {
	wf := e.ensureWF()
	if wf.pumpingOps {
		return
	}
	wf.pumpingOps = true
	for !wf.opBusy && len(wf.opQueue) > 0 {
		next := wf.opQueue[0]
		wf.opQueue[0] = queuedOp{}
		wf.opQueue = wf.opQueue[1:]
		if len(wf.opQueue) == 0 {
			wf.opQueue = nil
		}
		wf.opBusy = true
		e.startQueuedOp(next)
	}
	wf.pumpingOps = false
}

type cbKeyTask struct {
	tag   uint64
	agree bool
}

func (t *cbKeyTask) step(e *Engine, ev *secEvent) error {
	if wf := e.wf; wf != nil && wf.asyncSink != nil {
		if t.agree {
			wf.asyncSink.OnKeyAgreeDone(t.tag, ev.bytes, ev.err)
		} else {
			wf.asyncSink.OnKeySignDone(t.tag, ev.bytes, ev.err)
		}
	}
	return nil
}

func (t *cbKeyTask) cancelOnClear(e *Engine, _ map[uint64]bool) {
	if wf := e.wf; wf != nil && wf.asyncSink != nil {
		if t.agree {
			wf.asyncSink.OnKeyAgreeDone(t.tag, nil, devicesec.ErrStale)
		} else {
			wf.asyncSink.OnKeySignDone(t.tag, nil, devicesec.ErrStale)
		}
	}
}
