package security

import (
	"bytes"
	"slices"

	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

// PQReadinessInfo captures the latest verified PQ upgrade readiness snapshot
// from ListDevices(include_pq_keys: true).
type PQReadinessInfo struct {
	Known            bool
	RelaySupported   bool
	ReadyCount       int
	TotalCount       int
	ReadyDeviceIDs   []string
	UnreadyDeviceIDs []string
	MemberMLKemPubs  map[string][]byte
}

// PQReadiness returns a copy of the latest PQ readiness snapshot, if fetched.
func (e *Engine) PQReadiness() PQReadinessInfo {
	if e == nil || e.wf == nil || e.wf.pqReadiness == nil {
		return PQReadinessInfo{}
	}
	r := e.wf.pqReadiness
	out := PQReadinessInfo{
		Known:            r.Known,
		RelaySupported:   r.RelaySupported,
		ReadyCount:       r.ReadyCount,
		TotalCount:       r.TotalCount,
		ReadyDeviceIDs:   slices.Clone(r.ReadyDeviceIDs),
		UnreadyDeviceIDs: slices.Clone(r.UnreadyDeviceIDs),
	}
	return out
}

// isUnimplementedRPC reports whether the relay does not serve the RPC at all:
// either Unimplemented, or a bare NotFound without relay error details (an
// older relay answers an unregistered method with the generated handler's
// http.NotFound, which maps to NotFound). A NotFound carrying relay details is
// an ordinary application error and says nothing about PQ support.
func isUnimplementedRPC(err error) bool {
	re := asRpcError(err)
	if re == nil {
		return false
	}
	return re.code == ConnectCodeUnimplemented || (re.code == connectCodeNotFound && re.detail == nil)
}

// reprobeRelayPQ forgets a remembered "relay has no PQ support" verdict so the
// next sync asks again; called when the network generation changes.
func (e *Engine) reprobeRelayPQ() {
	if e.wf != nil {
		e.wf.relayPQUnsupported = false
	}
}

// verifyDevicePQBinding checks a device's PQ public keys from ListDevices against
// the verified security head so an untrusted relay cannot substitute PQ keys.
func verifyDevicePQBinding(account string, member devicesec.Member, dev *v1.Device, headIsPQ bool) (mlkemPub []byte, ok bool) {
	if dev == nil || len(dev.MlkemPublicKey) != devicesec.MLKEM768PublicKeySize {
		return nil, false
	}
	if len(dev.MldsaPublicKey) != 0 && len(dev.MldsaPublicKey) != devicesec.MLDSA65PublicKeySize {
		return nil, false
	}
	if headIsPQ {
		h, err := devicesec.PQPubHashMLKEM768(dev.MlkemPublicKey)
		if err != nil || h != member.MLKemPubHash {
			return nil, false
		}
		if len(dev.MldsaPublicKey) != devicesec.MLDSA65PublicKeySize {
			return slices.Clone(dev.MlkemPublicKey), true
		}
	}
	// A self-binding signature from member.EdPublic is required on a v3 head
	// and whenever the device also publishes an ML-DSA key.
	if dev.PqBindSeq == 0 || len(dev.PqBindSignature) != devicesec.Ed25519SignatureSize {
		return nil, false
	}
	msg := devicesec.PQBindSigningBytes(account, member.ID, member.XPublic, dev.PqBindSeq, dev.MlkemPublicKey, dev.MldsaPublicKey)
	if !devicesec.VerifyEd25519(member.EdPublic[:], msg, dev.PqBindSignature) {
		return nil, false
	}
	return slices.Clone(dev.MlkemPublicKey), true
}

func (e *Engine) evaluatePQReadinessFromList(resp *v1.ListDevicesResponse) *PQReadinessInfo {
	wf := e.ensureWF()
	info := &PQReadinessInfo{
		Known:           true,
		RelaySupported:  resp != nil && resp.PqStateSupported && !wf.relayPQUnsupported,
		TotalCount:      len(e.head.Core.Members),
		MemberMLKemPubs: make(map[string][]byte, len(e.head.Core.Members)),
	}
	byID := make(map[string]*v1.Device)
	if resp != nil {
		for _, d := range resp.Devices {
			if d != nil && d.Id != "" {
				byID[d.Id] = d
			}
		}
	}
	headIsPQ := e.head.Core.IsPQ()
	for _, m := range e.head.Core.Members {
		if mlkem, ok := verifyDevicePQBinding(e.pin.Account, m, byID[m.ID], headIsPQ); ok {
			info.MemberMLKemPubs[m.ID] = mlkem
			info.ReadyCount++
			info.ReadyDeviceIDs = append(info.ReadyDeviceIDs, m.ID)
			continue
		}
		// Self device may have generated its local PQ key before PutDevicePQKeys completes.
		if m.ID == e.selfDeviceID && len(wf.deviceMLKemPub) == devicesec.MLKEM768PublicKeySize {
			selfOK := !headIsPQ
			if headIsPQ {
				if h, err := devicesec.PQPubHashMLKEM768(wf.deviceMLKemPub); err == nil && h == m.MLKemPubHash {
					selfOK = true
				}
			}
			if selfOK {
				info.MemberMLKemPubs[m.ID] = slices.Clone(wf.deviceMLKemPub)
				info.ReadyCount++
				info.ReadyDeviceIDs = append(info.ReadyDeviceIDs, m.ID)
				continue
			}
		}
		info.UnreadyDeviceIDs = append(info.UnreadyDeviceIDs, m.ID)
	}
	wf.pqReadiness = info
	return info
}

type fetchPQReadinessTask struct {
	taskBase
}

func (e *Engine) startRefreshPQReadiness(target taskTarget) {
	if !e.loaded || !e.hasHead || !e.isMember {
		e.failTarget(target, ErrNotInitialized)
		return
	}
	e.callAuthedProtoRPC(
		corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES,
		e.effectiveServer(),
		0,
		&v1.ListDevicesRequest{IncludePqKeys: true},
		parentTarget(&fetchPQReadinessTask{taskBase: taskBase{target: target}}, 0),
	)
}

func (t *fetchPQReadinessTask) step(e *Engine, ev *secEvent) error {
	if ev != nil && ev.err != nil {
		return ev.err
	}
	var resp v1.ListDevicesResponse
	if proto.Unmarshal(ev.bytes, &resp) != nil {
		return devicesec.ErrInvalid
	}
	e.evaluatePQReadinessFromList(&resp)
	e.notifyStateChanged()
	e.okTarget(t.target, nil)
	return nil
}

// ---- Background PQ key generation & PutDevicePQKeys self-binding ----

const (
	pqBindGenMLKEM uint8 = iota
	pqBindGenMLDSA
	pqBindSaveLocal
	pqBindSign
	pqBindUpload
	pqBindSaveUploaded
)

type pqBindWaiter struct {
	requireMLDSA bool
	target       taskTarget
}

type ensurePQKeysTask struct {
	accountGen   uint64
	mlkemPub     []byte
	mldsaPub     []byte
	seq          uint64
	stage        uint8
	requireMLDSA bool
	target       taskTarget
}

func (e *Engine) needsLocalMLDSA() bool {
	if e.isAuthority() {
		return true
	}
	if e.wf != nil {
		if e.wf.pendingOp != nil && e.wf.pendingOp.Kind == PendingOpKindOffer {
			return true
		}
		for _, d := range e.wf.devicesSnap {
			if d.ID == e.selfDeviceID && d.Meta != nil && len(d.Meta.HandoffRecoveryEd) == 32 {
				return true
			}
		}
	}
	return false
}

// ensurePQKeysForTarget generates/uploads the device's ML-KEM (and optionally ML-DSA)
// self-binding synchronously before completing target (used by PQ handoff offer).
func (e *Engine) ensurePQKeysForTarget(requireMLDSA bool, target taskTarget) {
	wf := e.ensureWF()
	if wf.record == nil || !e.hasHead || !e.isMember {
		e.failTarget(target, ErrNotInitialized)
		return
	}
	if wf.pqBindInFlight {
		wf.pqBindWaiters = append(wf.pqBindWaiters, pqBindWaiter{requireMLDSA: requireMLDSA, target: target})
		return
	}
	wf.pqBindInFlight = true
	t := &ensurePQKeysTask{
		accountGen:   wf.accountGen,
		mlkemPub:     slices.Clone(wf.deviceMLKemPub),
		mldsaPub:     slices.Clone(wf.deviceMLDSAPub),
		requireMLDSA: requireMLDSA,
		target:       target,
	}
	t.advance(e)
}

func (e *Engine) maybeEnsurePQKeysPublished() {
	wf := e.ensureWF()
	if wf.pqBindInFlight || wf.relayPQUnsupported || wf.record == nil || !e.hasHead || !e.isMember {
		return
	}
	needMLKEM := !wf.deviceMLKemPresent || len(wf.deviceMLKemPub) != devicesec.MLKEM768PublicKeySize
	needMLDSA := e.needsLocalMLDSA() && (!wf.deviceMLDSAPresent || len(wf.deviceMLDSAPub) != devicesec.MLDSA65PublicKeySize)
	rec := wf.record
	changed := !needMLKEM && (!bytes.Equal(rec.DeviceMLKemPub, wf.deviceMLKemPub) ||
		(len(wf.deviceMLDSAPub) == devicesec.MLDSA65PublicKeySize && !bytes.Equal(rec.AuthorityMLDSAPub, wf.deviceMLDSAPub)))
	needUpload := rec.PQBindSeq == 0 || rec.PQBindUploadedSeq < rec.PQBindSeq || changed
	if !needMLKEM && !needMLDSA && !needUpload {
		return
	}
	wf.pqBindInFlight = true
	t := &ensurePQKeysTask{
		accountGen: wf.accountGen,
		mlkemPub:   slices.Clone(wf.deviceMLKemPub),
		mldsaPub:   slices.Clone(wf.deviceMLDSAPub),
	}
	t.advance(e)
}

func (e *Engine) drainPQBindWaiters(err error) {
	wf := e.ensureWF()
	if len(wf.pqBindWaiters) == 0 {
		return
	}
	waiters := wf.pqBindWaiters
	wf.pqBindWaiters = nil
	for i, w := range waiters {
		if err != nil {
			e.failTarget(w.target, err)
			continue
		}
		if w.requireMLDSA && (wf.record == nil || len(wf.record.AuthorityMLDSAPub) != devicesec.MLDSA65PublicKeySize || wf.record.PQBindUploadedSeq < wf.record.PQBindSeq) {
			wf.pqBindWaiters = append(waiters[i+1:], wf.pqBindWaiters...)
			e.ensurePQKeysForTarget(true, w.target)
			return
		}
		e.okTarget(w.target, nil)
	}
}

func (t *ensurePQKeysTask) finish(e *Engine) {
	if e.wf != nil {
		e.wf.pqBindInFlight = false
	}
	if t.target.kind != targetNone {
		e.okTarget(t.target, nil)
	}
	e.drainPQBindWaiters(nil)
}

func (t *ensurePQKeysTask) onError(e *Engine, err error) {
	if isUnimplementedRPC(err) && e.wf != nil {
		e.wf.relayPQUnsupported = true
	}
	if e.wf != nil {
		e.wf.pqBindInFlight = false
	}
	if t.target.kind != targetNone {
		e.failTarget(t.target, err)
	}
	e.drainPQBindWaiters(err)
}

func (t *ensurePQKeysTask) advance(e *Engine) {
	wf := e.ensureWF()
	if wf.accountGen != t.accountGen || wf.record == nil || !e.hasHead || !e.isMember {
		if t.target.kind != targetNone {
			e.failTarget(t.target, devicesec.ErrStale)
		} else {
			t.finish(e)
		}
		return
	}
	if len(t.mlkemPub) != devicesec.MLKEM768PublicKeySize {
		t.stage = pqBindGenMLKEM
		e.waitKeyGen(keyDevMLKEM, "", true, t, 0)
		return
	}
	if (t.requireMLDSA || e.needsLocalMLDSA()) && len(t.mldsaPub) != devicesec.MLDSA65PublicKeySize {
		t.stage = pqBindGenMLDSA
		e.waitKeyGen(keyDevMLDSA, "", true, t, 0)
		return
	}
	rec := wf.record
	seq := rec.PQBindSeq
	needSave := false
	if seq == 0 || !bytes.Equal(rec.DeviceMLKemPub, t.mlkemPub) ||
		(len(t.mldsaPub) == devicesec.MLDSA65PublicKeySize && !bytes.Equal(rec.AuthorityMLDSAPub, t.mldsaPub)) {
		seq++
		needSave = true
	}
	t.seq = seq
	if needSave {
		t.stage = pqBindSaveLocal
		e.installRecordCASOpts(nil, nil, nil, nil, 0, &recordFlagPatch{
			deviceMLKemPub:    t.mlkemPub,
			authorityMLDSAPub: t.mldsaPub,
			pqBindSeq:         seq,
		}, true, false, parentTarget(t, 0))
		return
	}
	if rec.PQBindUploadedSeq >= seq {
		t.finish(e)
		return
	}
	t.startSign(e)
}

func (t *ensurePQKeysTask) startSign(e *Engine) {
	m, ok := e.head.Core.Member(e.selfDeviceID)
	if !ok {
		t.finish(e)
		return
	}
	msg := devicesec.PQBindSigningBytes(e.pin.Account, e.selfDeviceID, m.XPublic, t.seq, t.mlkemPub, t.mldsaPub)
	t.stage = pqBindSign
	e.waitSign(keyDevEd, "", msg, t, 0)
}

func (t *ensurePQKeysTask) step(e *Engine, ev *secEvent) error {
	wf := e.ensureWF()
	if wf.accountGen != t.accountGen {
		t.finish(e)
		return nil
	}
	if ev != nil && ev.err != nil {
		return ev.err
	}
	switch t.stage {
	case pqBindGenMLKEM:
		if len(ev.bytes) != devicesec.MLKEM768PublicKeySize {
			return devicesec.ErrInvalid
		}
		wf.deviceMLKemPresent, wf.deviceMLKemPub = true, slices.Clone(ev.bytes)
		t.mlkemPub = slices.Clone(ev.bytes)
		t.advance(e)
	case pqBindGenMLDSA:
		if len(ev.bytes) != devicesec.MLDSA65PublicKeySize {
			return devicesec.ErrInvalid
		}
		wf.deviceMLDSAPresent, wf.deviceMLDSAPub = true, slices.Clone(ev.bytes)
		t.mldsaPub = slices.Clone(ev.bytes)
		t.advance(e)
	case pqBindSaveLocal:
		t.startSign(e)
	case pqBindSign:
		if len(ev.bytes) != devicesec.Ed25519SignatureSize {
			return devicesec.ErrUntrusted
		}
		t.stage = pqBindUpload
		e.callAuthedProtoRPC(
			corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_DEVICE_PQ_KEYS,
			e.effectiveServer(),
			0,
			&v1.PutDevicePQKeysRequest{
				MlkemPublicKey: t.mlkemPub,
				MldsaPublicKey: t.mldsaPub,
				PqBindSeq:      t.seq,
				BindSignature:  ev.bytes,
			},
			parentTarget(t, 0),
		)
	case pqBindUpload:
		t.stage = pqBindSaveUploaded
		e.installRecordCASOpts(nil, nil, nil, nil, 0, &recordFlagPatch{
			deviceMLKemPub:    t.mlkemPub,
			authorityMLDSAPub: t.mldsaPub,
			pqBindSeq:         t.seq,
			pqBindUploadedSeq: t.seq,
		}, true, false, parentTarget(t, 0))
	case pqBindSaveUploaded:
		t.finish(e)
	}
	return nil
}

// ---- Authority 3 -> 4 PQ Upgrade Workflow ----

const (
	prepPQSync uint8 = iota
	prepPQGenMLKEM
	prepPQGenMLDSA
	prepPQListDevices
	prepPQEntropy
)

// hasOutstandingHandoffOffer reports whether another member has published a
// management handoff offer in the latest device snapshot. Such an offer carries
// no PQ keys, so the account cannot upgrade over it until the handoff finishes
// or that device is removed.
func (e *Engine) hasOutstandingHandoffOffer() bool {
	for _, d := range e.ensureWF().devicesSnap {
		if _, member := e.head.Core.Member(d.ID); member && d.ID != e.selfDeviceID && d.Meta != nil && len(d.Meta.HandoffRecoveryEd) == 32 {
			return true
		}
	}
	return false
}

type preparePQUpgradeTask struct {
	taskBase
}

func (t *preparePQUpgradeTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil {
		return ev.err
	}
	wf := e.ensureWF()
	switch t.stage {
	case prepPQSync:
		if ev.kind == evStart {
			if err := e.checkFG(t.fgGen); err != nil {
				return err
			}
			if wf.pendingOp != nil {
				return newWfError("pending", WorkflowReasonUnfinishedOpContinueFirst)
			}
			e.syncStates(false, "", parentTarget(t, 0))
			return nil
		}
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		if !e.isAuthority() {
			return devicesec.ErrUntrusted
		}
		if e.head.Core.IsPQ() {
			return devicesec.ErrStale
		}
		if wf.pendingOp != nil {
			return newWfError("pending", WorkflowReasonUnfinishedOpContinueFirst)
		}
		if e.hasOutstandingHandoffOffer() {
			return devicesec.ErrStale
		}
		if !wf.deviceMLKemPresent || len(wf.deviceMLKemPub) != devicesec.MLKEM768PublicKeySize {
			t.stage = prepPQGenMLKEM
			e.waitKeyGen(keyDevMLKEM, "", true, t, 0)
			return nil
		}
		if !wf.deviceMLDSAPresent || len(wf.deviceMLDSAPub) != devicesec.MLDSA65PublicKeySize {
			t.stage = prepPQGenMLDSA
			e.waitKeyGen(keyDevMLDSA, "", true, t, 0)
			return nil
		}
		t.stage = prepPQListDevices
		e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES, e.effectiveServer(), t.fgGen, &v1.ListDevicesRequest{IncludePqKeys: true}, parentTarget(t, 0))
	case prepPQGenMLKEM:
		if len(ev.bytes) != devicesec.MLKEM768PublicKeySize {
			return devicesec.ErrInvalid
		}
		wf.deviceMLKemPresent, wf.deviceMLKemPub = true, slices.Clone(ev.bytes)
		if !wf.deviceMLDSAPresent || len(wf.deviceMLDSAPub) != devicesec.MLDSA65PublicKeySize {
			t.stage = prepPQGenMLDSA
			e.waitKeyGen(keyDevMLDSA, "", true, t, 0)
			return nil
		}
		t.stage = prepPQListDevices
		e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES, e.effectiveServer(), t.fgGen, &v1.ListDevicesRequest{IncludePqKeys: true}, parentTarget(t, 0))
	case prepPQGenMLDSA:
		if len(ev.bytes) != devicesec.MLDSA65PublicKeySize {
			return devicesec.ErrInvalid
		}
		wf.deviceMLDSAPresent, wf.deviceMLDSAPub = true, slices.Clone(ev.bytes)
		t.stage = prepPQListDevices
		e.callAuthedProtoRPC(corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES, e.effectiveServer(), t.fgGen, &v1.ListDevicesRequest{IncludePqKeys: true}, parentTarget(t, 0))
	case prepPQListDevices:
		var resp v1.ListDevicesResponse
		if proto.Unmarshal(ev.bytes, &resp) != nil {
			return devicesec.ErrInvalid
		}
		info := e.evaluatePQReadinessFromList(&resp)
		if !info.RelaySupported || len(info.UnreadyDeviceIDs) > 0 {
			return devicesec.ErrStale
		}
		t.stage = prepPQEntropy
		e.waitEntropy(64, t, 0)
	case prepPQEntropy:
		if err := e.checkFG(t.fgGen); err != nil {
			return err
		}
		var seed [32]byte
		defer zeroBytes(seed[:])
		if !e.readRandom(seed[:]) {
			return ErrNeedEntropy
		}
		recEd, recMLDSAPub, recPQHash, err := DerivePQRecoveryPublicKeys(seed[:])
		if err != nil {
			return err
		}
		code := EncodeRecoveryCodePQ(seed, e.pin.Genesis)
		wf.codeDraft = &codeDraft{
			kind:           PendingOpKindState,
			action:         PendingOpActionUpgradePQ,
			parent:         e.headHash,
			recoveryEd:     slices.Clone(recEd[:]),
			recoveryPQHash: recPQHash,
			recoveryPQPub:  recMLDSAPub,
		}
		e.okTarget(t.target, &WorkflowResult{RecoveryCode: code})
	}
	return nil
}

const (
	confirmPQClaim uint8 = iota
	confirmPQResume
)

type confirmPQUpgradeTask struct {
	taskBase
}

func (t *confirmPQUpgradeTask) step(e *Engine, ev *secEvent) error {
	t.acceptStart(ev)
	if ev != nil && ev.err != nil {
		return ev.err
	}
	wf := e.ensureWF()
	switch t.stage {
	case confirmPQClaim:
		if ev.kind == evStart {
			if err := e.checkFG(t.fgGen); err != nil {
				return err
			}
			d := wf.codeDraft
			if d == nil || d.action != PendingOpActionUpgradePQ || !e.isAuthority() || e.head.Core.IsPQ() || d.parent != e.headHash ||
				len(wf.deviceMLDSAPub) != devicesec.MLDSA65PublicKeySize || len(d.recoveryPQPub) != devicesec.MLDSA65PublicKeySize {
				return devicesec.ErrStale
			}
			if e.hasOutstandingHandoffOffer() {
				return devicesec.ErrStale
			}
			op := e.newPreparedOp(e.effectiveServer(), e.selfDeviceID, PendingOpKindState, PendingOpActionUpgradePQ, d.parent)
			op.CodeSaved = true
			op.RecoveryEd = slices.Clone(d.recoveryEd)
			op.RecoveryPQHash = d.recoveryPQHash
			op.RecoveryPQPub = slices.Clone(d.recoveryPQPub)
			op.AuthorityPQPub = slices.Clone(wf.deviceMLDSAPub)
			hh := devicesec.Hash(d.parent)
			e.claimOperationCAS(op, &hh, e.selfDeviceID, parentTarget(t, 0))
			return nil
		}
		wf.codeDraft = nil
		t.stage = confirmPQResume
		e.startResumeStateOp(ev.op, t.fgGen, t.target)
	}
	return nil
}
