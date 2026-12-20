package security

import (
	"crypto/sha256"
	"slices"
	"strings"

	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

type renewLeaseTask struct {
	taskBase
	force              bool
	pending            *PersistedOperation
	leaseRaw, reqBytes []byte
}

const (
	renewLeasePre uint8 = iota
	renewLeaseSync
	renewLeasePendingSign
	renewLeasePendingSave
	renewLeasePendingPut
	renewLeasePendingInstall
	renewLeasePendingClearRetry
	renewLeaseClaim
	renewLeaseResuming
)

func (t *renewLeaseTask) uploadPendingLease(e *Engine, curPending *PersistedOperation, leaseBytes, reqBytes []byte) {
	t.pending, t.leaseRaw, t.reqBytes, t.stage = curPending, leaseBytes, reqBytes, renewLeasePendingPut
	e.callAuthedRpc(corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_SECURITY_STATE, curPending.Server, "", true, t.fgGen, reqBytes, parentTarget(t, 0))
}

func (t *renewLeaseTask) runAfterPre(e *Engine) {
	if p := e.ensureWF().pendingOp; p != nil && p.Kind != PendingOpKindOffer && p.Kind != PendingOpKindDeleteRecords {
		e.okTarget(t.target, nil)
		return
	}
	t.stage = renewLeaseSync
	e.syncStates(false, "", parentTarget(t, 0))
}

func (t *renewLeaseTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil {
		return ev.err
	}
	wf := e.ensureWF()
	switch t.stage {
	case renewLeasePre:
		if ev.kind == evStart {
			if err := e.checkFG(t.fgGen); err != nil {
				return err
			}
			if wf.pendingOp != nil && wf.pendingOp.Kind != PendingOpKindDeleteRecords {
				e.startResumePendingOp(t.fgGen, parentTarget(t, 0))
				return nil
			}
		}
		t.runAfterPre(e)
	case renewLeaseSync:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if !e.isAuthority() {
			e.okTarget(t.target, nil)
			return nil
		}
		pending := wf.pendingOp
		var currentLease *devicesec.LeaseCertificate
		if e.hasLease && e.lease.Head == e.headHash {
			l := e.lease
			currentLease = &l
		}
		if !t.force && (pending == nil || len(pending.Retry) == 0) && !needsLeaseRenewal(currentLease, e.effectiveNow(e.lastNowMs)) {
			e.okTarget(t.target, nil)
			return nil
		}
		if pending != nil {
			if pending.Server != e.effectiveServer() || pending.MemberID != e.selfDeviceID {
				return devicesec.ErrStale
			}
			var existingCert *devicesec.LeaseCertificate
			if len(pending.Retry) > 0 {
				var retryReq v1.PutSecurityStateRequest
				if proto.Unmarshal(pending.Retry, &retryReq) == nil && len(retryReq.Lease) > 0 {
					if lc, err := devicesec.ParseLease(retryReq.Lease); err == nil && lc.Head == e.headHash && lc.VerifyPQ(e.head, e.chainPQKeys.AuthorityPQPub) == nil {
						existingCert = &lc
					}
				}
			}
			effNow := e.effectiveNow(e.lastNowMs)
			if existingCert == nil || effNow >= existingCert.NotAfter || (currentLease != nil && currentLease.IssuedAt > existingCert.IssuedAt) {
				t.pending, t.stage = pending, renewLeasePendingSign
				e.buildAndSignLease(e.head, keyDevEd, "", e.currentSigningTime(e.lastNowMs), parentTarget(t, 0))
				return nil
			}
			lb, _ := existingCert.MarshalBinary()
			t.uploadPendingLease(e, pending, lb, pending.Retry)
			return nil
		}
		hh := e.headHash
		t.stage = renewLeaseClaim
		e.claimOperationCAS(e.newPreparedOp(e.effectiveServer(), e.selfDeviceID, PendingOpKindLease, "", hh), &hh, e.selfDeviceID, parentTarget(t, 0))
	case renewLeasePendingSign:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		lb, _ := ev.lease.MarshalBinary()
		reqBytes := mustMarshal((&v1.PutSecurityStateRequest{Lease: lb}))
		nextP := *t.pending
		nextP.Retry, t.leaseRaw, t.reqBytes, t.stage = reqBytes, lb, reqBytes, renewLeasePendingSave
		e.saveOperationCAS(t.pending, &nextP, parentTarget(t, 0))
	case renewLeasePendingSave:
		t.uploadPendingLease(e, ev.op, t.leaseRaw, t.reqBytes)
	case renewLeasePendingPut:
		t.stage = renewLeasePendingInstall
		e.installRecordCAS(nil, nil, nil, t.leaseRaw, e.lastNowMs, nil, parentTarget(t, 0))
	case renewLeasePendingInstall:
		clearedRetry := *t.pending
		clearedRetry.Retry, t.stage = nil, renewLeasePendingClearRetry
		e.saveOperationCAS(t.pending, &clearedRetry, parentTarget(t, 0))
	case renewLeasePendingClearRetry:
		e.completeTarget(t.target, &secEvent{err: ev.err})
	case renewLeaseClaim:
		t.stage = renewLeaseResuming
		e.startResumeLeaseOp(ev.op, t.fgGen, t.target)
	}
	return nil
}

type prepareCreationTask struct {
	taskBase
	rawServer, server, edSlot, xSlot, mlkemSlot, mldsaSlot, memberID, recoveryCode string
	storagePersisted, cleanEd, cleanX, cleanMLKem, cleanMLDSA                      bool
	edPub, xPub, mlkemPub, mldsaPub, acctPub, regReqBytes                          []byte
	recSeed                                                                        [32]byte
}

func (t *prepareCreationTask) cleanAbort(e *Engine, hasEd, hasX bool, err error, bufs ...[]byte) {
	for _, b := range bufs {
		zeroBytes(b)
	}
	t.cleanEd, t.cleanX = hasEd, hasX
	t.onError(e, err)
}

func (t *prepareCreationTask) onError(e *Engine, err error) {
	zeroBytes(t.recSeed[:])
	ed, x, mlkem, mldsa := "", "", "", ""
	if t.cleanEd {
		ed = t.edSlot
	}
	if t.cleanX {
		x = t.xSlot
	}
	if t.cleanMLKem {
		mlkem = t.mlkemSlot
	}
	if t.cleanMLDSA {
		mldsa = t.mldsaSlot
	}
	e.discardCandidatePair(ed, x)
	e.discardCandidatePQ(mlkem, mldsa)
	e.failTarget(t.target, err)
}

const (
	prepCreateStart uint8 = iota
	prepCreateEntropy
	prepCreateKeyEd
	prepCreateKeyX
	prepCreateKeyMLKEM
	prepCreateKeyMLDSA
	prepCreateKEM
	prepCreateClaim
)

func (t *prepareCreationTask) buildDraft(e *Engine) error {
	if err := e.checkFG(t.fgGen); err != nil {
		return err
	}
	var rootRaw, domain, recoverySeed, secret [32]byte
	defer zeroBytes(rootRaw[:])
	defer zeroBytes(recoverySeed[:])
	defer zeroBytes(secret[:])
	if !e.readRandom(rootRaw[:]) || !e.readRandom(domain[:]) || !e.readRandom(recoverySeed[:]) || !e.readRandom(secret[:]) {
		return ErrNeedEntropy
	}
	acctSeed, err := deriveAccountSignSeed(rootRaw[:])
	zeroBytes(rootRaw[:])
	if err != nil {
		return err
	}
	defer zeroBytes(acctSeed)
	acctPub, err := devicesec.Ed25519PublicFromSeed(acctSeed)
	if err != nil {
		return err
	}
	recEd, recMLDSAPub, recPQHash, err := DerivePQRecoveryPublicKeys(recoverySeed[:])
	if err != nil {
		return err
	}
	mlkemHash, err := devicesec.PQPubHashMLKEM768(t.mlkemPub)
	if err != nil {
		return err
	}
	authPQHash, err := devicesec.PQPubHashMLDSA65(t.mldsaPub)
	if err != nil {
		return err
	}
	member, err := devicesec.NewMember(t.edPub, t.xPub, devicesec.Client)
	if err != nil {
		return err
	}
	member.MLKemPubHash = mlkemHash
	now := max(1, uint64(max(1, e.lastNowMs)))
	regBody, err := proto.Marshal((&v1.DeviceRegistration{
		AccountPublicKey: slices.Clone(acctPub), DevicePublicKey: slices.Clone(member.EdPublic[:]),
		Kind: v1.DeviceKind_DEVICE_KIND_CLIENT, CreatedMs: int64(now),
	}))
	if err != nil {
		return err
	}
	regSig, err := devicesec.Ed25519SignSeed(acctSeed, append(append([]byte{}, registerContext...), regBody...))
	if err != nil {
		return err
	}
	regReqBytes, err := proto.Marshal((&v1.RegisterDeviceRequest{
		Registration:         regBody,
		Signature:            regSig,
		ProtocolVersion:      e.relayVersion,
		DeviceMlkemPublicKey: slices.Clone(t.mlkemPub),
	}))
	if err != nil {
		return err
	}
	t.acctPub, t.memberID, t.regReqBytes, t.recSeed, t.stage = acctPub, member.ID, regReqBytes, recoverySeed, prepCreateKEM
	params := kemBuildParams{
		kind:             kemBuildGenesis,
		isPQ:             true,
		pqKeyKind:        keyCandMLDSA,
		pqSlot:           t.mldsaSlot,
		accountID:        devicesec.ID(acctPub),
		domain:           domain,
		member:           member,
		newSecret:        secret,
		recoveryEd:       recEd,
		recoveryPQHash:   recPQHash,
		recoveryPQPub:    recMLDSAPub,
		authorityPQHash:  authPQHash,
		authorityPQPub:   slices.Clone(t.mldsaPub),
		mlkemPubByMember: map[string][]byte{member.ID: slices.Clone(t.mlkemPub)},
		now:              now,
	}
	e.buildAndSignStateWithKEM(keyCandEd, t.edSlot, true, t.fgGen, params, []devicesec.Member{member}, parentTarget(t, 0))
	return nil
}

func (t *prepareCreationTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil {
		return ev.err
	}
	wf := e.ensureWF()
	switch t.stage {
	case prepCreateStart:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		server, err := CheckServerURL(t.rawServer)
		if err != nil {
			return err
		}
		if op := wf.pendingOp; op != nil {
			if op.Kind != PendingOpKindCreate || op.Server != server {
				return newWfError("conflict", WorkflowReasonFinishOriginalOpFirst)
			}
			persisted := t.storagePersisted
			if op.Create != nil {
				persisted = op.Create.StoragePersisted
			}
			e.okTarget(t.target, &WorkflowResult{ResumedDraft: true, CodeSaved: op.CodeSaved, Flag: persisted})
			return nil
		}
		if wf.record != nil || wf.regIntent != nil || wf.bootstrapInvalid {
			return devicesec.ErrStale
		}
		t.server, t.stage = server, prepCreateEntropy
		e.waitEntropy(160, t, 0)
	case prepCreateEntropy:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		slotTok := e.nextWorkflowToken()
		t.edSlot, t.xSlot = "create-ed-"+slotTok, "create-x-"+slotTok
		t.mlkemSlot, t.mldsaSlot = "create-mlkem-"+slotTok, "create-mldsa-"+slotTok
		t.stage = prepCreateKeyEd
		e.waitKeyGen(keyCandEd, t.edSlot, true, t, 0)
	case prepCreateKeyEd:
		if err := e.checkFG(t.fgGen); err != nil {
			t.cleanEd = true
			return err
		}
		t.edPub, t.cleanEd, t.stage = ev.bytes, true, prepCreateKeyX
		e.waitKeyGen(keyCandX, t.xSlot, true, t, 0)
	case prepCreateKeyX:
		t.xPub, t.cleanX, t.stage = slices.Clone(ev.bytes), true, prepCreateKeyMLKEM
		e.waitKeyGen(keyCandMLKEM, t.mlkemSlot, true, t, 0)
	case prepCreateKeyMLKEM:
		if len(ev.bytes) != devicesec.MLKEM768PublicKeySize {
			return devicesec.ErrInvalid
		}
		t.mlkemPub, t.cleanMLKem, t.stage = slices.Clone(ev.bytes), true, prepCreateKeyMLDSA
		e.waitKeyGen(keyCandMLDSA, t.mldsaSlot, true, t, 0)
	case prepCreateKeyMLDSA:
		if len(ev.bytes) != devicesec.MLDSA65PublicKeySize {
			return devicesec.ErrInvalid
		}
		t.mldsaPub, t.cleanMLDSA = slices.Clone(ev.bytes), true
		return t.buildDraft(e)
	case prepCreateKEM:
		genHash, err := ev.state.Hash()
		if err != nil {
			return err
		}
		t.recoveryCode = EncodeRecoveryCodePQ(t.recSeed, genHash)
		zeroBytes(t.recSeed[:])
		genBytes, err := ev.state.MarshalBinary()
		if err != nil {
			return err
		}
		t.stage = prepCreateClaim
		op := e.newPreparedOp(t.server, t.memberID, PendingOpKindCreate, "", devicesec.Hash{})
		op.Signed, op.StoragePersisted = t.regReqBytes, t.storagePersisted
		op.Create = &PersistedCreateDraft{
			AccountPublicKey: t.acctPub, EdSlot: t.edSlot, XSlot: t.xSlot,
			MLKemSlot: t.mlkemSlot, MLDSASlot: t.mldsaSlot,
			MLKemPub: slices.Clone(t.mlkemPub), MLDSAPub: slices.Clone(t.mldsaPub),
			StoragePersisted: t.storagePersisted, States: [][]byte{genBytes},
		}
		e.claimOperationCAS(op, nil, t.memberID, parentTarget(t, 0))
	case prepCreateClaim:
		wf.server = t.server
		e.okTarget(t.target, &WorkflowResult{RecoveryCode: t.recoveryCode, Flag: t.storagePersisted})
	}
	return nil
}

type continueCreationTask struct {
	taskBase
	setupToken, edSlot, tok string
	op                      *PersistedOperation
	baseReq                 *v1.RegisterDeviceRequest
	isPowRetry              bool
	regReq, leaseBytes      []byte
	genesis                 devicesec.State
}

const (
	contCreateInitLogin uint8 = iota
	contCreateSaveRetry
	contCreateRegRPC
	contCreatePowChal
	contCreatePostRegLogin
	contCreatePin
	contCreateLease
	contCreateSaveLease
	contCreatePutLease
	contCreateSavePub
)

func (t *continueCreationTask) startRegisterAttempt(e *Engine, curOp *PersistedOperation, proof *v1.SignupProof, isPow bool) {
	req := proto.CloneOf(t.baseReq)
	req.SetupToken, req.SignupProof = t.setupToken, proof
	reqBytes, _ := proto.Marshal(req)
	next := *curOp
	next.Retry, t.isPowRetry, t.regReq, t.stage = reqBytes, isPow, reqBytes, contCreateSaveRetry
	e.saveOperationCAS(curOp, &next, parentTarget(t, 0))
}

func (t *continueCreationTask) finishWithToken(e *Engine, tok string) error {
	genesisBytes := t.op.Create.States[0]
	genesis, err := devicesec.ParseState(genesisBytes)
	if err != nil {
		return err
	}
	t.tok, t.genesis, t.stage = tok, genesis, contCreatePin
	e.waitProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_PIN_SECURITY_DOMAIN, t.op.Server, tok, &v1.PinSecurityDomainRequest{GenesisState: genesisBytes}, t)
	return nil
}

func (t *continueCreationTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	wf := e.ensureWF()
	if ev.kind == evStart {
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		op := wf.pendingOp
		if op == nil || op.Kind != PendingOpKindCreate || op.Create == nil || len(op.Create.States) == 0 || len(op.Signed) == 0 {
			return devicesec.ErrStale
		}
		if op.Phase == PendingOpPhasePublished {
			if op.CodeSaved {
				e.startAdoptCreationOp(op, t.target)
				return nil
			}
			e.okTarget(t.target, &WorkflowResult{NeedsRecoveryRotation: true})
			return nil
		}
		t.baseReq = &v1.RegisterDeviceRequest{}
		if proto.Unmarshal(op.Signed, t.baseReq) != nil {
			return devicesec.ErrInvalid
		}
		if t.setupToken == "" && len(op.Retry) > 0 {
			var prevRetry v1.RegisterDeviceRequest
			if proto.Unmarshal(op.Retry, &prevRetry) == nil {
				t.setupToken = prevRetry.SetupToken
			}
		}
		t.op, t.edSlot, t.stage = op, op.Create.EdSlot, contCreateInitLogin
		e.forceLoginToken(op.Server, keyCandEd, t.edSlot, op.MemberID, true, t.fgGen, false, parentTarget(t, 0))
		return nil
	}
	if ev != nil && ev.err != nil && t.stage != contCreateInitLogin && t.stage != contCreateRegRPC {
		return ev.err
	}
	switch t.stage {
	case contCreateInitLogin:
		if ev.err == nil {
			return t.finishWithToken(e, ev.str)
		}
		re := asRpcError(ev.err)
		if !re.isCreateInitLoginMissing() {
			return ev.err
		}
		t.startRegisterAttempt(e, t.op, nil, false)
	case contCreateSaveRetry:
		t.op, t.stage = ev.op, contCreateRegRPC
		e.waitRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_REGISTER_DEVICE, ev.op.Server, "", t.regReq, t, 0)
	case contCreateRegRPC:
		if ev.rpcErr == nil {
			if ev.err != nil {
				return ev.err
			}
			var resp v1.RegisterDeviceResponse
			if proto.Unmarshal(ev.bytes, &resp) != nil || resp.DeviceId != t.op.MemberID {
				return devicesec.ErrUntrusted
			}
			t.stage = contCreatePostRegLogin
			e.forceLoginToken(t.op.Server, keyCandEd, t.edSlot, t.op.MemberID, true, t.fgGen, false, parentTarget(t, 0))
			return nil
		}
		if t.isPowRetry || !ev.rpcErr.isSignupPowRequired() {
			return ev.rpcErr
		}
		t.stage = contCreatePowChal
		e.waitProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SIGNUP_CHALLENGE, t.op.Server, "", &v1.GetSignupChallengeRequest{}, t)
	case contCreatePowChal:
		var sc v1.GetSignupChallengeResponse
		if proto.Unmarshal(ev.bytes, &sc) != nil || len(sc.Challenge) == 0 || sc.DifficultyBits > 24 || (e.lastNowMs > 0 && sc.ExpiresMs <= e.lastNowMs) {
			return newWfError("failed_precondition", WorkflowReasonRegPowInvalidOrExpired)
		}
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		nonce, ok := solveSignupPoW(sc.Challenge, sc.DifficultyBits)
		if !ok {
			return newWfError("failed_precondition", WorkflowReasonRegPowExpiredRetryDraft)
		}
		t.startRegisterAttempt(e, wf.pendingOp, &v1.SignupProof{Challenge: sc.Challenge, Nonce: nonce}, true)
	case contCreatePostRegLogin:
		return t.finishWithToken(e, ev.str)
	case contCreatePin:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		t.stage = contCreateLease
		if t.genesis.Core.IsPQ() {
			e.buildAndSignLeasePQ(t.genesis, keyCandEd, t.edSlot, keyCandMLDSA, t.op.Create.MLDSASlot, t.op.Create.MLDSAPub, max(uint64(max(1, e.lastNowMs)), t.genesis.Core.IssuedAt), parentTarget(t, 0))
		} else {
			e.buildAndSignLease(t.genesis, keyCandEd, t.edSlot, max(uint64(max(1, e.lastNowMs)), t.genesis.Core.IssuedAt), parentTarget(t, 0))
		}
	case contCreateLease:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		lb, _ := ev.lease.MarshalBinary()
		curPending := wf.pendingOp
		nextDraft := *curPending.Create
		nextDraft.Lease = lb
		nextOp := *curPending
		nextOp.Create, t.leaseBytes, t.stage = &nextDraft, lb, contCreateSaveLease
		e.saveOperationCAS(curPending, &nextOp, parentTarget(t, 0))
	case contCreateSaveLease:
		t.op, t.stage = ev.op, contCreatePutLease
		e.waitProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_SECURITY_STATE, ev.op.Server, t.tok, &v1.PutSecurityStateRequest{Lease: t.leaseBytes}, t)
	case contCreatePutLease:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		pubOp := *t.op
		pubOp.Phase, t.stage = PendingOpPhasePublished, contCreateSavePub
		e.saveOperationCAS(t.op, &pubOp, parentTarget(t, 0))
	case contCreateSavePub:
		pubSaved := ev.op
		wf.cachedToken = t.tok
		e.emitTokenUpdated(t.tok, 0, false)
		if pubSaved.CodeSaved {
			e.startAdoptCreationOp(pubSaved, t.target)
			return nil
		}
		e.okTarget(t.target, &WorkflowResult{NeedsRecoveryRotation: true})
	}
	return nil
}

func solveSignupPoW(challenge []byte, difficultyBits uint32) ([]byte, bool) {
	if len(challenge) == 0 || difficultyBits > 24 {
		return nil, false
	}
	var nonce [8]byte
	buf := make([]byte, len(challenge)+8)
	copy(buf, challenge)
	for n := uint64(0); n < 1<<28; n++ {
		for i := range 8 {
			nonce[i] = byte(n >> (56 - 8*i))
		}
		copy(buf[len(challenge):], nonce[:])
		sum := sha256.Sum256(buf)
		ok := true
		for bit := range difficultyBits {
			if (sum[bit>>3] & (128 >> (bit & 7))) != 0 {
				ok = false
				break
			}
		}
		if ok {
			return nonce[:], true
		}
	}
	return nil, false
}

type adoptCreationWithoutCodeTask struct{ taskBase }

func (t *adoptCreationWithoutCodeTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil {
		return ev.err
	}
	if err := e.checkFG(t.fgGen); err != nil {
		return err
	}
	op := e.ensureWF().pendingOp
	if op == nil || op.Kind != PendingOpKindCreate || op.Phase != PendingOpPhasePublished {
		return devicesec.ErrStale
	}
	e.startAdoptCreationOp(op, t.target)
	return nil
}

const (
	adoptCommit uint8 = iota
	adoptApply
)

type adoptCreationTask struct {
	taskBase
	op      *PersistedOperation
	genesis devicesec.State
	pin     devicesec.Pin
	prof    *PersistedPublicProfile
	rec     *PersistedRecord
	rev     string
}

func (e *Engine) startAdoptCreationOp(op *PersistedOperation, target taskTarget) {
	wf := e.ensureWF()
	draft := op.Create
	if draft == nil || len(draft.States) == 0 || len(draft.AccountPublicKey) != 32 {
		e.failTarget(target, devicesec.ErrInvalid)
		return
	}
	genesis, err := devicesec.ParseState(draft.States[0])
	if err != nil {
		e.failTarget(target, err)
		return
	}
	pin, err := genesis.Pin()
	if err != nil {
		e.failTarget(target, err)
		return
	}
	var acctPub [32]byte
	copy(acctPub[:], draft.AccountPublicKey)
	prof := &PersistedPublicProfile{Server: op.Server, Pin: pin, AccountPublicKey: acctPub}
	profBytes, err := prof.Encode()
	if err != nil {
		e.failTarget(target, err)
		return
	}
	rec := &PersistedRecord{
		Pin: pin, MemberID: op.MemberID, Member: true, Server: op.Server, AccountPublicKey: slices.Clone(acctPub[:]),
		States: draft.States, RecoveryProofs: make([][]byte, len(draft.States)), Lease: draft.Lease, FloorMs: e.lastNowMs, NeedsRecoveryRotation: !op.CodeSaved,
		DeviceMLKemPub: slices.Clone(draft.MLKemPub), AuthorityMLDSAPub: slices.Clone(draft.MLDSAPub),
	}
	recBytes, err := rec.Encode()
	if err != nil {
		e.failTarget(target, err)
		return
	}
	rev, opRev := e.nextWorkflowToken(), u64Str(op.Revision)
	if wf.pendingOpRev != "" {
		opRev = wf.pendingOpRev
	}
	writes := buildAccountCommitWrites(op.Server, pin, profBytes, recBytes, true, "", rev, opRev, true, "", "")
	discard := []string{draft.EdSlot, draft.XSlot}
	if draft.MLKemSlot != "" {
		discard = append(discard, draft.MLKemSlot)
	}
	if draft.MLDSASlot != "" {
		discard = append(discard, draft.MLDSASlot)
	}
	e.batchCommitStoragePQ(draft.EdSlot, draft.XSlot, draft.MLKemSlot, draft.MLDSASlot, discard, false, writes, &adoptCreationTask{
		taskBase: taskBase{target: target}, op: op, genesis: genesis, pin: pin, prof: prof, rec: rec, rev: rev,
	})
}

func (t *adoptCreationTask) step(e *Engine, ev *secEvent) error {
	if ev != nil && ev.err != nil {
		return ev.err
	}
	switch t.stage {
	case adoptCommit:
		var fallbackEd, fallbackX []byte
		if m, ok := t.genesis.Core.Member(t.op.MemberID); ok {
			fallbackEd, fallbackX = m.EdPublic[:], m.XPublic[:]
		}
		e.installCommittedAccount(t.op.Server, t.rev, t.rec, t.prof, ev.storage, fallbackEd, fallbackX)
		t.stage = adoptApply
		e.applyPersistedRecordToEngine(t.rec, parentTarget(t, 0))
	case adoptApply:
		e.fireNotifyRecord(t.rec, t.genesis, t.rev)
		e.okTarget(t.target, &WorkflowResult{
			CodeSaved: t.op.CodeSaved, NeedsRecoveryRotation: !t.op.CodeSaved,
			AccountAdopted: &AccountAdopted{Server: t.op.Server, DeviceId: t.op.MemberID, AccountId: t.pin.Account, NeedsRecoveryRotation: !t.op.CodeSaved},
		})
	}
	return nil
}

const (
	removeDevPre uint8 = iota
	removeDevSyncOp
	removeDevClearOp
	removeDevSync
	removeDevClaim
)

type removeDeviceTask struct {
	taskBase
	id string
}

func (t *removeDeviceTask) proceedAfterPre(e *Engine) error {
	if e.ensureWF().pendingOp != nil {
		return newWfError("pending", WorkflowReasonFinishCurrentOpFirst)
	}
	t.stage = removeDevSync
	e.syncStates(false, "", parentTarget(t, 0))
	return nil
}

func (t *removeDeviceTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil {
		return ev.err
	}
	wf := e.ensureWF()
	switch t.stage {
	case removeDevPre:
		if ev.kind == evStart {
			if err := e.checkFG(t.fgGen); err != nil {
				return err
			}
			if pending := wf.pendingOp; pending != nil && pending.Pair != nil && pending.Pair.CandidateID == t.id {
				t.stage = removeDevSyncOp
				e.syncStates(false, "", parentTarget(t, 0))
				return nil
			}
			e.startResumePendingOp(t.fgGen, parentTarget(t, 0))
			return nil
		}
		return t.proceedAfterPre(e)
	case removeDevSyncOp:
		pending := wf.pendingOp
		if pending == nil {
			return t.proceedAfterPre(e)
		}
		var orig v1.PutSecurityStateRequest
		if proto.Unmarshal(pending.Signed, &orig) != nil || len(orig.States) == 0 {
			return devicesec.ErrStale
		}
		ts, err := devicesec.ParseState(orig.States[len(orig.States)-1].State)
		if err != nil {
			return err
		}
		th, _ := ts.Hash()
		if _, ok := e.byHash[th]; !ok {
			return devicesec.ErrStale
		}
		t.stage = removeDevClearOp
		e.clearOperationCAS(pending, parentTarget(t, 0))
	case removeDevClearOp:
		return t.proceedAfterPre(e)
	case removeDevSync:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if !e.isAuthority() {
			return devicesec.ErrUntrusted
		}
		if t.id == e.selfDeviceID {
			return newWfError("invalid", WorkflowReasonManagerCannotBeRemovedDirectly)
		}
		if _, ok := e.head.Core.Member(t.id); !ok {
			e.okTarget(t.target, nil)
			return nil
		}
		hh := e.headHash
		t.stage = removeDevClaim
		op := e.newPreparedOp(e.effectiveServer(), e.selfDeviceID, PendingOpKindState, PendingOpActionRemove, hh)
		op.TargetDeviceID = t.id
		e.claimOperationCAS(op, &hh, e.selfDeviceID, parentTarget(t, 0))
	case removeDevClaim:
		e.startResumePendingOp(t.fgGen, t.target)
	}
	return nil
}

const (
	delMachPre uint8 = iota
	delMachSync
	delMachClaim
)

type deleteMachineRecordsTask struct {
	taskBase
	machineID string
}

func (t *deleteMachineRecordsTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil {
		return ev.err
	}
	wf := e.ensureWF()
	switch t.stage {
	case delMachPre:
		if ev.kind == evStart {
			e.startResumePendingOp(t.fgGen, parentTarget(t, 0))
			return nil
		}
		t.stage = delMachSync
		e.syncStates(false, "", parentTarget(t, 0))
	case delMachSync:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if !e.isAuthority() {
			return devicesec.ErrUntrusted
		}
		if _, live := e.head.Core.Member(t.machineID); live {
			return devicesec.ErrUntrusted
		}
		var wasMachine bool
		for _, s := range e.states {
			if m, ok := s.Core.Member(t.machineID); ok && m.Kind == devicesec.Machine {
				wasMachine = true
				break
			}
		}
		if !wasMachine {
			return devicesec.ErrUntrusted
		}
		if wf.pendingOp != nil {
			return newWfError("pending", WorkflowReasonFinishCurrentOpFirst)
		}
		hh := e.headHash
		t.stage = delMachClaim
		op := e.newPreparedOp(e.effectiveServer(), e.selfDeviceID, PendingOpKindDeleteRecords, "", hh)
		op.TargetDeviceID = t.machineID
		op.Signed = mustMarshal((&v1.DeleteMachineRecordsRequest{MachineId: t.machineID}))
		e.claimOperationCAS(op, &hh, e.selfDeviceID, parentTarget(t, 0))
	case delMachClaim:
		e.startResumePendingOp(t.fgGen, t.target)
	}
	return nil
}

const (
	delAcctSync uint8 = iota
	delAcctChallenge
	delAcctSign
	delAcctSignPQ
	delAcctClear
)

type deleteAccountTask struct {
	taskBase
	server    string
	head      devicesec.Hash
	challenge []byte
	msg       []byte
	edSig     []byte
}

func (t *deleteAccountTask) onError(e *Engine, err error) {
	e.ensureWF().deletingAccount = false
	t.taskBase.onError(e, err)
}

func (t *deleteAccountTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil {
		return ev.err
	}
	wf := e.ensureWF()
	switch t.stage {
	case delAcctSync:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if ev.kind == evStart {
			if wf.pendingOp != nil {
				return newWfError("pending", WorkflowReasonFinishCurrentOpFirst)
			}
			wf.deletingAccount = true
			e.syncStates(false, "", parentTarget(t, 0))
			return nil
		}
		if !e.isAuthority() {
			return devicesec.ErrUntrusted
		}
		t.head, t.server, t.stage = e.headHash, e.effectiveServer(), delAcctChallenge
		e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE, t.server, t.fgGen, &v1.GetChallengeRequest{DeviceId: e.selfDeviceID}, parentTarget(t, 0))
	case delAcctChallenge:
		var chal v1.GetChallengeResponse
		if proto.Unmarshal(ev.bytes, &chal) != nil || len(chal.Challenge) != 32 {
			return devicesec.ErrInvalid
		}
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if !e.isAuthority() || e.headHash != t.head || wf.pendingOp != nil {
			return devicesec.ErrStale
		}
		t.challenge = chal.Challenge
		t.msg = devicesec.AccountDeletionMessage(e.pin.Account, t.head[:], chal.Challenge)
		t.stage = delAcctSign
		e.waitSign(keyDevEd, "", t.msg, t, 0)
	case delAcctSign:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		t.edSig = slices.Clone(ev.bytes)
		if e.head.Core.IsPQ() {
			t.stage = delAcctSignPQ
			e.waitSignPQ(keyDevMLDSA, "", t.msg, devicesec.PQDeleteAccountCtx, t, 0)
			return nil
		}
		t.stage = delAcctClear
		e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_DELETE_ACCOUNT, t.server, t.fgGen, &v1.DeleteAccountRequest{
			StateHash: t.head[:], Challenge: t.challenge, Signature: t.edSig,
		}, parentTarget(t, 0))
	case delAcctSignPQ:
		if len(ev.bytes) != devicesec.MLDSA65SignatureSize {
			return devicesec.ErrUntrusted
		}
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		t.stage = delAcctClear
		e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_DELETE_ACCOUNT, t.server, t.fgGen, &v1.DeleteAccountRequest{
			StateHash: t.head[:], Challenge: t.challenge, Signature: t.edSig, PqSignature: ev.bytes,
		}, parentTarget(t, 0))
	case delAcctClear:
		e.startClearLocalSecurity(t.target, false)
	}
	return nil
}

const (
	prepCodePre uint8 = iota
	prepCodeSync
	prepCodeEntropy
)

type prepareCodeTask struct {
	taskBase
	kind             PendingOpKind
	storagePersisted bool
}

func (t *prepareCodeTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil {
		return ev.err
	}
	wf := e.ensureWF()
	switch t.stage {
	case prepCodePre:
		if ev.kind == evStart {
			if t.kind == PendingOpKindOffer {
				if err := e.checkFG(t.fgGen); err != nil {
					return err
				}
				if wf.pendingOp != nil {
					return newWfError("pending", WorkflowReasonFinishCurrentOpFirst)
				}
				t.stage = prepCodeSync
				e.syncStates(false, "", parentTarget(t, 0))
				return nil
			}
			e.startResumePendingOp(t.fgGen, parentTarget(t, 0))
			return nil
		}
		t.stage = prepCodeSync
		e.syncStates(false, "", parentTarget(t, 0))
	case prepCodeSync:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if t.kind == PendingOpKindState {
			if !e.isAuthority() {
				return devicesec.ErrUntrusted
			}
			if wf.pendingOp != nil {
				return newWfError("pending", WorkflowReasonFinishCurrentOpFirst)
			}
		} else if !e.isMember || e.isAuthority() {
			return devicesec.ErrUntrusted
		}
		t.stage = prepCodeEntropy
		e.waitEntropy(64, t, 0)
	case prepCodeEntropy:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		var seed [32]byte
		if !e.readRandom(seed[:]) {
			return ErrNeedEntropy
		}
		var pub []byte
		var pqHash devicesec.Hash
		var pqPub []byte
		var code string
		if e.head.Core.IsPQ() {
			recEd, recMLDSAPub, recPQHash, err := DerivePQRecoveryPublicKeys(seed[:])
			if err != nil {
				zeroBytes(seed[:])
				return err
			}
			pub, pqHash, pqPub = slices.Clone(recEd[:]), recPQHash, recMLDSAPub
			code = EncodeRecoveryCodePQ(seed, e.pin.Genesis)
		} else {
			var err error
			pub, err = devicesec.Ed25519PublicFromSeed(seed[:])
			if err != nil {
				zeroBytes(seed[:])
				return err
			}
			code = EncodeRecoveryCode(seed, e.pin.Genesis)
		}
		zeroBytes(seed[:])
		action := PendingOpActionNone
		if t.kind == PendingOpKindState {
			action = PendingOpActionRecovery
		}
		wf.codeDraft = &codeDraft{
			kind: t.kind, action: action, parent: e.headHash, recoveryEd: pub,
			recoveryPQHash: pqHash, recoveryPQPub: pqPub, storagePersisted: t.storagePersisted,
		}
		res := &WorkflowResult{RecoveryCode: code}
		if t.kind == PendingOpKindOffer {
			res.Flag = t.storagePersisted
			if e.head.Core.IsPQ() {
				e.maybeEnsurePQKeysPublished()
			}
		}
		e.okTarget(t.target, res)
	}
	return nil
}

const (
	confirmCodeSaveOp uint8 = iota
	confirmCodeSync
	confirmCodeClaim
)

type confirmCodeTask struct {
	taskBase
	kind  PendingOpKind
	draft *codeDraft
}

func (t *confirmCodeTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil {
		return ev.err
	}
	wf := e.ensureWF()
	if ev.kind == evStart {
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if op := wf.pendingOp; op != nil {
			if op.Kind != t.kind || (t.kind == PendingOpKindState && op.Action != PendingOpActionRecovery) || op.Server != e.effectiveServer() || op.MemberID != e.selfDeviceID {
				return devicesec.ErrStale
			}
			if !op.CodeSaved {
				next := *op
				next.CodeSaved, t.stage = true, confirmCodeSaveOp
				e.saveOperationCAS(op, &next, parentTarget(t, 0))
				return nil
			}
			e.startResumePendingOp(t.fgGen, t.target)
			return nil
		}
		draft := wf.codeDraft
		if draft == nil || draft.kind != t.kind {
			return devicesec.ErrStale
		}
		t.draft, t.stage = draft, confirmCodeSync
		e.syncStates(false, "", parentTarget(t, 0))
		return nil
	}
	switch t.stage {
	case confirmCodeSaveOp:
		e.startResumePendingOp(t.fgGen, t.target)
	case confirmCodeSync:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if t.kind == PendingOpKindState {
			if !e.isAuthority() || e.headHash != t.draft.parent {
				return devicesec.ErrStale
			}
		} else if !e.isMember || e.isAuthority() {
			return devicesec.ErrUntrusted
		}
		hh := e.headHash
		op := e.newPreparedOp(e.effectiveServer(), e.selfDeviceID, t.kind, "", hh)
		op.CodeSaved, op.RecoveryEd, op.StoragePersisted = true, slices.Clone(t.draft.recoveryEd), t.draft.storagePersisted
		op.RecoveryPQHash, op.RecoveryPQPub = t.draft.recoveryPQHash, slices.Clone(t.draft.recoveryPQPub)
		if t.kind == PendingOpKindState {
			op.Action = PendingOpActionRecovery
		}
		t.stage = confirmCodeClaim
		e.claimOperationCAS(op, &hh, e.selfDeviceID, parentTarget(t, 0))
	case confirmCodeClaim:
		wf.codeDraft = nil
		e.startResumePendingOp(t.fgGen, t.target)
	}
	return nil
}

func (e *Engine) verifiedHandoffCandidates(devices []DeviceOfferInfo) []*HandoffCandidate {
	if !e.hasHead {
		return nil
	}
	var out []*HandoffCandidate
	for _, d := range devices {
		ed := d.RecoveryEd
		if len(ed) != 32 && d.Meta != nil && len(d.Meta.HandoffRecoveryEd) == 32 {
			ed = d.Meta.HandoffRecoveryEd
		}
		if len(ed) != 32 || d.ID == e.selfDeviceID {
			continue
		}
		if m, ok := e.head.Core.Member(d.ID); ok && m.Kind == devicesec.Client {
			var pqPub, authorityPQPub []byte
			if d.Meta != nil && len(d.Meta.HandoffRecoveryPqPub) == devicesec.MLDSA65PublicKeySize {
				pqPub = slices.Clone(d.Meta.HandoffRecoveryPqPub)
			}
			if d.Meta != nil && len(d.Meta.HandoffAuthorityPqPub) == devicesec.MLDSA65PublicKeySize {
				authorityPQPub = slices.Clone(d.Meta.HandoffAuthorityPqPub)
			}
			out = append(out, &HandoffCandidate{
				DeviceId:       d.ID,
				RecoveryEd:     slices.Clone(ed),
				RecoveryPQPub:  pqPub,
				AuthorityPQPub: authorityPQPub,
				DisplayName:    handoffCandidateDisplayName(d.ID, d.Meta),
			})
		}
	}
	return out
}

func handoffCandidateDisplayName(id string, meta *v1.DeviceMeta) string {
	if meta != nil {
		if n := strings.TrimSpace(meta.Name); n != "" {
			return n
		}
		if d := strings.TrimSpace(meta.Description); d != "" {
			return d
		}
		if p := strings.TrimSpace(meta.Platform); p != "" {
			return p
		}
	}
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

const (
	listHandoffRPC uint8 = iota
	listHandoffOpen
)

type listHandoffCandidatesTask struct {
	actionID uint64
	devIDs   []string
	stage    uint8
}

func (t *listHandoffCandidatesTask) target() taskTarget {
	return actionTarget(t.actionID, targetAction)
}

func (t *listHandoffCandidatesTask) onError(e *Engine, err error) {
	e.failTarget(t.target(), err)
}

func (t *listHandoffCandidatesTask) cancelOnClear(e *Engine, seenActions map[uint64]bool) {
	e.cancelTargetForClear(t.target(), seenActions)
}

func (e *Engine) listHandoffCandidatesOp(actionID uint64) {
	if !e.isAuthority() {
		e.emitActionResult(actionID, nil, devicesec.ErrUntrusted)
		return
	}
	e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES, e.effectiveServer(), 0, &v1.ListDevicesRequest{}, parentTarget(&listHandoffCandidatesTask{actionID: actionID}, 0))
}

func (t *listHandoffCandidatesTask) step(e *Engine, ev *secEvent) error {
	wf := e.ensureWF()
	switch t.stage {
	case listHandoffRPC:
		if ev.err != nil {
			e.okTarget(t.target(), &WorkflowResult{HandoffCandidates: e.verifiedHandoffCandidates(wf.devicesSnap)})
			return nil
		}
		var lr v1.ListDevicesResponse
		if proto.Unmarshal(ev.bytes, &lr) != nil {
			return devicesec.ErrInvalid
		}
		items, devIDs := make([]OpenItem, 0, len(lr.Devices)), make([]string, 0, len(lr.Devices))
		for _, d := range lr.Devices {
			if d != nil && d.Id != "" && d.Meta != nil && len(d.Meta.SecurityHeader) > 0 {
				items, devIDs = append(items, openDeviceMetaItem(d.Id, d.Meta)), append(devIDs, d.Id)
			}
		}
		if len(items) == 0 {
			e.okTarget(t.target(), &WorkflowResult{})
			return nil
		}
		t.devIDs, t.stage = devIDs, listHandoffOpen
		e.startOpenBatchInternal(e.lastNowMs, items, parentTarget(t, 0))
	case listHandoffOpen:
		var infos []DeviceOfferInfo
		for i, r := range ev.opened {
			if r.Err != nil {
				continue
			}
			if dm, ok := r.Body.(*v1.DeviceMeta); ok && dm != nil {
				infos = append(infos, DeviceOfferInfo{ID: t.devIDs[i], RecoveryEd: slices.Clone(dm.HandoffRecoveryEd), Meta: dm})
			}
		}
		wf.devicesSnap = infos
		e.okTarget(t.target(), &WorkflowResult{HandoffCandidates: e.verifiedHandoffCandidates(infos)})
	}
	return nil
}

const (
	handoffPre uint8 = iota
	handoffSync
	handoffList
	handoffOpenMeta
	handoffClaim
)

type handoffAuthorityTask struct {
	taskBase
	incomingID string
}

func (t *handoffAuthorityTask) proceed(e *Engine, list []*HandoffCandidate) error {
	var offer *HandoffCandidate
	for _, c := range list {
		if c.DeviceId == t.incomingID {
			offer = c
			break
		}
	}
	if offer == nil || len(offer.RecoveryEd) != 32 {
		return newWfError("invalid", WorkflowReasonGenerateRecoveryCodeOnSuccessor)
	}
	if e.ensureWF().pendingOp != nil {
		return newWfError("pending", WorkflowReasonFinishCurrentOpFirst)
	}
	hh := e.headHash
	t.stage = handoffClaim
	op := e.newPreparedOp(e.effectiveServer(), e.selfDeviceID, PendingOpKindState, PendingOpActionHandoff, hh)
	op.TargetDeviceID, op.RecoveryEd = t.incomingID, slices.Clone(offer.RecoveryEd)
	if e.head.Core.IsPQ() {
		if len(offer.RecoveryPQPub) != devicesec.MLDSA65PublicKeySize || len(offer.AuthorityPQPub) != devicesec.MLDSA65PublicKeySize {
			return newWfError("invalid", WorkflowReasonGenerateRecoveryCodeOnSuccessor)
		}
		pqHash, err := devicesec.PQPubHashMLDSA65(offer.RecoveryPQPub)
		if err != nil {
			return err
		}
		op.RecoveryPQHash = pqHash
		op.RecoveryPQPub = slices.Clone(offer.RecoveryPQPub)
		op.AuthorityPQPub = slices.Clone(offer.AuthorityPQPub)
	}
	e.claimOperationCAS(op, &hh, e.selfDeviceID, parentTarget(t, 0))
	return nil
}

func (t *handoffAuthorityTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil && t.stage != handoffList {
		return ev.err
	}
	wf := e.ensureWF()
	switch t.stage {
	case handoffPre:
		if ev.kind == evStart {
			e.startResumePendingOp(t.fgGen, parentTarget(t, 0))
			return nil
		}
		t.stage = handoffSync
		e.syncStates(false, "", parentTarget(t, 0))
	case handoffSync:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if !e.isAuthority() {
			return devicesec.ErrUntrusted
		}
		t.stage = handoffList
		e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES, e.effectiveServer(), t.fgGen, &v1.ListDevicesRequest{}, parentTarget(t, 0))
	case handoffList:
		if ev.err != nil {
			return t.proceed(e, e.verifiedHandoffCandidates(wf.devicesSnap))
		}
		var lr v1.ListDevicesResponse
		if proto.Unmarshal(ev.bytes, &lr) != nil {
			return devicesec.ErrInvalid
		}
		d := findDeviceByID(lr.Devices, t.incomingID)
		if d == nil || d.Meta == nil || len(d.Meta.SecurityHeader) == 0 {
			return t.proceed(e, e.verifiedHandoffCandidates(wf.devicesSnap))
		}
		t.stage = handoffOpenMeta
		e.startOpenBatchInternal(e.lastNowMs, []OpenItem{openDeviceMetaItem(d.Id, d.Meta)}, parentTarget(t, 0))
	case handoffOpenMeta:
		if len(ev.opened) > 0 && ev.opened[0].Err == nil {
			if dm, ok := ev.opened[0].Body.(*v1.DeviceMeta); ok && dm != nil {
				return t.proceed(e, e.verifiedHandoffCandidates([]DeviceOfferInfo{{ID: t.incomingID, RecoveryEd: dm.HandoffRecoveryEd, Meta: dm}}))
			}
		}
		return t.proceed(e, nil)
	case handoffClaim:
		e.startResumePendingOp(t.fgGen, t.target)
	}
	return nil
}

const (
	metaUpdateList uint8 = iota
	metaUpdateOpen
	metaUpdateEntropy
	metaUpdateSeal
	metaUpdatePut
)

type updateDeviceMetaTask struct {
	actionID uint64
	req      WorkflowRequest
	server   string
	attempt  int
	rev      uint64
	plain    []byte
	stage    uint8
}

func (t *updateDeviceMetaTask) target() taskTarget { return actionTarget(t.actionID, targetAction) }

func (t *updateDeviceMetaTask) onError(e *Engine, err error) {
	e.failTarget(t.target(), err)
}

func (t *updateDeviceMetaTask) cancelOnClear(e *Engine, seenActions map[uint64]bool) {
	e.cancelTargetForClear(t.target(), seenActions)
}

func (e *Engine) updateDeviceMetaOp(actionID uint64, req WorkflowRequest) {
	wf := e.ensureWF()
	if wf.clearing || wf.deletingAccount {
		e.emitActionResult(actionID, nil, devicesec.ErrStale)
		return
	}
	targetID := req.DeviceID
	if targetID == "" {
		targetID = e.selfDeviceID
	}
	if targetID == "" || targetID != e.selfDeviceID {
		e.emitActionResult(actionID, nil, newWfError("invalid", WorkflowReasonNamesOnlyChangedOnThatDevice))
		return
	}
	server := e.effectiveServer()
	if server == "" || !e.loaded || !e.isMember {
		e.emitActionResult(actionID, nil, ErrNotMember)
		return
	}
	if err := (&updateDeviceMetaTask{actionID: actionID, req: req, server: server}).tryCAS(e); err != nil {
		e.emitActionResult(actionID, nil, err)
	}
}

func (t *updateDeviceMetaTask) tryCAS(e *Engine) error {
	if t.attempt >= 5 {
		return devicesec.ErrStale
	}
	t.stage = metaUpdateList
	e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES, t.server, 0, &v1.ListDevicesRequest{}, parentTarget(t, 0))
	return nil
}

func (t *updateDeviceMetaTask) applyUpdate(e *Engine, cur *v1.DeviceMeta) error {
	nextMeta := &v1.DeviceMeta{}
	if cur != nil {
		nextMeta = proto.CloneOf(cur)
	}
	if !t.req.DescribeSelfOnly {
		nextMeta.Name = t.req.Name
	}
	if t.req.Platform != "" && (t.req.DescribeSelfOnly || nextMeta.Platform == "") {
		nextMeta.Platform = t.req.Platform
	}
	if nextMeta.Description == "" && t.req.Description != "" {
		nextMeta.Description = t.req.Description
	}
	plain, err := proto.Marshal(nextMeta)
	if err != nil {
		return err
	}
	t.plain, t.stage = plain, metaUpdateEntropy
	e.waitEntropy(64, t, 0)
	return nil
}

func (t *updateDeviceMetaTask) step(e *Engine, ev *secEvent) error {
	if ev != nil && ev.err != nil {
		return ev.err
	}
	switch t.stage {
	case metaUpdateList:
		var lr v1.ListDevicesResponse
		if proto.Unmarshal(ev.bytes, &lr) != nil {
			return devicesec.ErrInvalid
		}
		own := findDeviceByID(lr.Devices, e.selfDeviceID)
		t.rev = 0
		if own != nil {
			t.rev = own.MetaRevision
			if own.Meta != nil && t.rev > 0 {
				t.stage = metaUpdateOpen
				e.startOpenBatchInternal(e.lastNowMs, []OpenItem{openDeviceMetaItem(e.selfDeviceID, own.Meta)}, parentTarget(t, 0))
				return nil
			}
		}
		return t.applyUpdate(e, nil)
	case metaUpdateOpen:
		if ev.opened[0].Err != nil {
			return ev.opened[0].Err
		}
		dm, _ := ev.opened[0].Body.(*v1.DeviceMeta)
		return t.applyUpdate(e, dm)
	case metaUpdateEntropy:
		t.stage = metaUpdateSeal
		e.startSealEnvelopeInternal(e.lastNowMs, devicesec.DeviceMeta, "", "", e.selfDeviceID, t.rev+1, 0, t.plain, false, nil, parentTarget(t, 0))
	case metaUpdateSeal:
		t.stage = metaUpdatePut
		e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_DEVICE_META, t.server, 0, &v1.PutDeviceMetaRequest{
			DeviceId: e.selfDeviceID, ExpectedRevision: t.rev, Meta: ev.seal.Envelope,
		}, parentTarget(t, 0))
	case metaUpdatePut:
		var pr v1.PutDeviceMetaResponse
		if proto.Unmarshal(ev.bytes, &pr) != nil {
			return devicesec.ErrInvalid
		}
		if pr.Applied {
			e.okTarget(t.target(), nil)
			return nil
		}
		t.attempt++
		return t.tryCAS(e)
	}
	return nil
}

const (
	completeProfFetch uint8 = iota
	completeProfCommit
)

type completeAccountPublicProfileTask struct {
	taskBase
	rawServer, code, server string
	pin                     devicesec.Pin
	prof                    *PersistedPublicProfile
	nextRec                 *PersistedRecord
	nextRev                 string
}

func (t *completeAccountPublicProfileTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil {
		return ev.err
	}
	wf := e.ensureWF()
	switch t.stage {
	case completeProfFetch:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if ev.kind == evStart {
			server := e.effectiveServer()
			if t.rawServer != "" {
				srv, err := CheckServerURL(t.rawServer)
				if err != nil {
					return err
				}
				server = srv
			}
			if !e.loaded || !e.hasHead || wf.record == nil {
				return ErrNotInitialized
			}
			seed, genPrefix, isPQ, ok := DecodeRecoveryCodeVersioned(t.code)
			if !ok {
				return errInvalidRecoveryCode
			}
			if isPQ != e.head.Core.IsPQ() {
				zeroBytes(seed[:])
				return errInvalidRecoveryCode
			}
			var lookupSeed [32]byte
			var recPub []byte
			if isPQ {
				edSeed, mldsaSeed, err := DerivePQRecoverySeeds(seed[:])
				zeroBytes(seed[:])
				zeroBytes(mldsaSeed[:])
				if err != nil {
					return err
				}
				lookupSeed = edSeed
				recPub, err = devicesec.Ed25519PublicFromSeed(edSeed[:])
				if err != nil {
					zeroBytes(lookupSeed[:])
					return err
				}
			} else {
				var err error
				lookupSeed = seed
				recPub, err = devicesec.Ed25519PublicFromSeed(seed[:])
				if err != nil {
					zeroBytes(lookupSeed[:])
					return err
				}
			}
			t.server = server
			e.startFetchRecoveryCtxWithSeed(server, recPub, genPrefix, isPQ, wf.record, t.fgGen, lookupSeed, parentTarget(t, 0))
			zeroBytes(lookupSeed[:])
			return nil
		}
		rc, cur := ev.recCtx, wf.record
		if cur == nil || cur.Pin != rc.pin {
			return devicesec.ErrStale
		}
		prof := &PersistedPublicProfile{Server: t.server, Pin: rc.pin, AccountPublicKey: rc.acctPub}
		profBytes, err := prof.Encode()
		if err != nil {
			return err
		}
		nextRec := cur.Clone()
		nextRec.AccountPublicKey = slices.Clone(rc.acctPub[:])
		recBytes, err := nextRec.Encode()
		if err != nil {
			return err
		}
		nextRev := e.nextWorkflowToken()
		t.pin, t.prof, t.nextRec, t.nextRev, t.stage = rc.pin, prof, nextRec, nextRev, completeProfCommit
		e.batchCommitStorage("", "", nil, false, buildAccountCommitWrites(t.server, rc.pin, profBytes, recBytes, false, wf.recordRev, nextRev, "", false, "", ""), t)
	case completeProfCommit:
		wf.record, wf.recordRev = t.nextRec, t.nextRev
		wf.publicProfiles[PublicProfileStorageKey(t.server, t.pin)] = t.prof
		e.okTarget(t.target, nil)
	}
	return nil
}

type checkRetainedDeniedTask struct {
	actionID uint64
	server   string
	retries  int
}

func (e *Engine) checkRetainedDeniedOp(actionID uint64) {
	server := e.effectiveServer()
	if server == "" || e.selfDeviceID == "" {
		e.emitActionResult(actionID, &WorkflowResult{Flag: false}, nil)
		return
	}
	e.forceLoginToken(server, keyDevEd, "", e.selfDeviceID, false, 0, false, parentTarget(&checkRetainedDeniedTask{actionID: actionID, server: server}, 0))
}

func (t *checkRetainedDeniedTask) step(e *Engine, ev *secEvent) error {
	var denied bool
	if ev.err != nil {
		if re := asRpcError(ev.err); re.isRetainedLoginDenied() {
			if t.retries == 0 {
				t.retries = 1
				e.forceLoginToken(t.server, keyDevEd, "", e.selfDeviceID, false, 0, false, parentTarget(t, 0))
				return nil
			}
			denied = true
		}
	}
	e.okTarget(actionTarget(t.actionID, targetAction), &WorkflowResult{Flag: denied})
	return nil
}

func recordIndicatesAuthority(rec *PersistedRecord) bool {
	if rec == nil || !rec.Member || len(rec.States) == 0 {
		return false
	}
	head, err := devicesec.ParseState(rec.States[len(rec.States)-1])
	if err != nil {
		return false
	}
	return head.Core.AuthorityID == rec.MemberID
}

func (e *Engine) recordIndicatesAuthority() bool {
	return e.isAuthority() || recordIndicatesAuthority(e.ensureWF().record)
}

type checkExitAdviceTask struct {
	actionID uint64
}

func (t *checkExitAdviceTask) cancelOnClear(e *Engine, seenActions map[uint64]bool) {
	e.cancelTargetForClear(actionTarget(t.actionID, targetAction), seenActions)
}

func (e *Engine) checkExitAdviceOp(actionID uint64) {
	e.readBootstrapStorage(&checkExitAdviceTask{actionID: actionID})
}

func (t *checkExitAdviceTask) step(e *Engine, ev *secEvent) error {
	if ev != nil && ev.err != nil {
		e.emitActionResult(t.actionID, nil, ev.err)
		return nil
	}
	if ev != nil && ev.storage != nil {
		var rec *PersistedRecord
		var op *PersistedOperation
		var intent *PersistedRegistrationIntent
		for _, ent := range ev.storage.entries {
			if ent == nil || len(ent.Data) == 0 {
				continue
			}
			switch ent.Bucket {
			case bktRec:
				r, err := DecodePersistedRecord(ent.Data)
				if err != nil {
					e.emitActionResult(t.actionID, nil, err)
					return nil
				}
				rec = r
			case bktOp:
				o, err := DecodePersistedOperation(ent.Data)
				if err != nil {
					e.emitActionResult(t.actionID, nil, err)
					return nil
				}
				op = o
			case bktIntent:
				in, err := DecodePersistedRegistrationIntent(ent.Data)
				if err != nil {
					e.emitActionResult(t.actionID, nil, err)
					return nil
				}
				intent = in
			}
		}
		// Compute advice purely from storage without mutating live Engine/workflowState.
		e.emitActionResult(t.actionID, &WorkflowResult{
			ExitAdvice: &ExitAdvice{
				Authority:  recordIndicatesAuthority(rec),
				Unresolved: op != nil || intent != nil,
			},
		}, nil)
		return nil
	}
	wf := e.ensureWF()
	e.emitActionResult(t.actionID, &WorkflowResult{
		ExitAdvice: &ExitAdvice{
			Authority:  e.recordIndicatesAuthority(),
			Unresolved: wf.pendingOp != nil || wf.regIntent != nil,
		},
	}, nil)
	return nil
}

type clearLocalSecurityTask struct {
	taskBase
	statusOnOK bool
}

func (t *clearLocalSecurityTask) onError(e *Engine, err error) {
	wf := e.ensureWF()
	wf.clearing = false
	wf.deletingAccount = false
	t.taskBase.onError(e, err)
}

func (e *Engine) cancelNonClearTasksForClear(target taskTarget) {
	wf := e.ensureWF()
	wf.removingOldDevices = false
	e.unlocking = false
	e.unlockGen++

	seenActions := make(map[uint64]bool)
	if target.actionID != 0 {
		seenActions[target.actionID] = true
	}

	// Cancel queued serialized ops without pumping the queue.
	if len(wf.opQueue) > 0 {
		queued := wf.opQueue
		wf.opQueue = nil
		for _, item := range queued {
			e.cancelTargetForClear(actionTarget(item.actionID, targetAction), seenActions)
		}
	}
	// If ClearSecurity interrupts a currently running serialized op (not DeleteAccount's own
	// clear step), release opBusy and fail that op so its caller settles cleanly.
	if wf.opBusy && target.kind != targetSerializedOp {
		prevActionID := wf.activeOpActionID
		wf.opBusy = false
		wf.activeOpActionID = 0
		e.cancelTargetForClear(actionTarget(prevActionID, targetAction), seenActions)
	}

	// Snapshot and clear all in-flight waiters before failing them so no stale task can wake
	// up after CLEAR_ALL and no callback/busy flag hangs if CLEAR_ALL fails.
	syncWaiters := wf.syncWaiters
	wf.syncWaiters = nil
	wf.syncInFlight = false

	unlockWaiters := e.onUnlock
	e.onUnlock = nil

	entWaiters := wf.entropyWait
	wf.entropyWait = nil

	tasks := e.tasks
	e.tasks = nil

	for _, w := range syncWaiters {
		if w.hasSink {
			if wf.asyncSink != nil {
				wf.asyncSink.OnSyncStatesDone(w.sinkTag, devicesec.ErrStale)
			}
			continue
		}
		e.cancelTargetForClear(w.target, seenActions)
	}
	for _, w := range unlockWaiters {
		if w.target.kind != targetNone {
			e.cancelTargetForClear(w.target, seenActions)
		}
		if w.task != nil {
			e.cancelTaskForClear(w.task, seenActions)
		}
	}
	for _, ew := range entWaiters {
		e.cancelTaskForClear(ew.task, seenActions)
	}
	if len(tasks) > 0 {
		opIDs := make([]uint64, 0, len(tasks))
		for opID := range tasks {
			opIDs = append(opIDs, opID)
		}
		slices.Sort(opIDs)
		for _, opID := range opIDs {
			w := tasks[opID]
			if w.target.kind != targetNone {
				e.cancelTargetForClear(w.target, seenActions)
			}
			if w.task != nil {
				e.cancelTaskForClear(w.task, seenActions)
			}
		}
	}
}

func (e *Engine) startClearLocalSecurity(target taskTarget, statusOnOK bool) {
	wf := e.ensureWF()
	wf.clearing = true
	e.invalidateAccountAuthLocked()
	e.resetWorkflowPairingSessions()
	e.cancelNonClearTasksForClear(target)
	e.waitStorage(&corev1.SecurityStorageEffect{
		Op: corev1.SecurityStorageOp_SECURITY_STORAGE_OP_CLEAR_ALL, ClearLoginToken: true,
	}, &clearLocalSecurityTask{taskBase: taskBase{target: target}, statusOnOK: statusOnOK}, 0)
}

func (t *clearLocalSecurityTask) step(e *Engine, ev *secEvent) error {
	if ev != nil && ev.err != nil {
		return ev.err
	}
	wf := e.ensureWF()
	wf.clearing = false
	wf.deletingAccount = false
	e.invalidateAccountAuthLocked()
	e.resetChainState()
	e.loaded, e.isMember, e.removed, e.cleared, e.securityLocked = false, false, false, true, false
	wf.bootstrapInvalid, wf.bootstrapError = false, ""
	wf.record, wf.recordRev, wf.pendingOp, wf.pendingOpRev, wf.regIntent, wf.regIntentRev, wf.codeDraft = nil, "", nil, "", nil, "", nil
	wf.cachedToken, wf.tokenExpiresMs = "", 0
	wf.deviceEdPresent, wf.deviceEdPub, wf.deviceXPresent, wf.deviceXPub = false, nil, false, nil
	wf.deviceMLKemPresent, wf.deviceMLKemPub, wf.deviceMLDSAPresent, wf.deviceMLDSAPub = false, nil, false, nil
	wf.relayPQUnsupported, wf.pqBindInFlight, wf.pqBindWaiters, wf.pqReadiness = false, false, nil, nil
	clear(wf.publicProfiles)
	e.emitTokenUpdated("", 0, true)
	e.notifyStateChanged()
	e.okTarget(t.target, nil)
	if t.statusOnOK {
		e.emitStatusChanged()
	}
	return nil
}
