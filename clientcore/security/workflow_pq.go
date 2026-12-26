package security

import (
	"bytes"
	"slices"

	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// verifyDevicePQBinding checks a device's ML-KEM-768 public key from ListDevices
// against the verified PQ security head's MLKemPubHash so an untrusted relay
// cannot substitute PQ keys.
func verifyDevicePQBinding(account string, member devicesec.Member, dev *v1.Device) (mlkemPub []byte, ok bool) {
	if dev == nil || len(dev.MlkemPublicKey) != devicesec.MLKEM768PublicKeySize {
		return nil, false
	}
	if len(dev.MldsaPublicKey) != 0 && len(dev.MldsaPublicKey) != devicesec.MLDSA65PublicKeySize {
		return nil, false
	}
	h, err := devicesec.PQPubHashMLKEM768(dev.MlkemPublicKey)
	if err != nil || h != member.MLKemPubHash {
		return nil, false
	}
	if len(dev.MldsaPublicKey) != devicesec.MLDSA65PublicKeySize {
		return slices.Clone(dev.MlkemPublicKey), true
	}
	if dev.PqBindSeq == 0 || len(dev.PqBindSignature) != devicesec.Ed25519SignatureSize {
		return nil, false
	}
	msg := devicesec.PQBindSigningBytes(account, member.ID, member.XPublic, dev.PqBindSeq, dev.MlkemPublicKey, dev.MldsaPublicKey)
	if !devicesec.VerifyEd25519(member.EdPublic[:], msg, dev.PqBindSignature) {
		return nil, false
	}
	return slices.Clone(dev.MlkemPublicKey), true
}

func (e *Engine) verifiedMemberMLKemPubs(resp *v1.ListDevicesResponse) map[string][]byte {
	wf := e.ensureWF()
	byID := make(map[string]*v1.Device)
	if resp != nil {
		for _, d := range resp.Devices {
			if d != nil && d.Id != "" {
				byID[d.Id] = d
			}
		}
	}
	out := make(map[string][]byte, len(e.head.Core.Members))
	for _, m := range e.head.Core.Members {
		if mlkem, ok := verifyDevicePQBinding(e.pin.Account, m, byID[m.ID]); ok {
			out[m.ID] = mlkem
			continue
		}
		// Self device may have generated its local PQ key before PutDevicePQKeys completes.
		if m.ID == e.selfDeviceID && len(wf.deviceMLKemPub) == devicesec.MLKEM768PublicKeySize {
			if h, err := devicesec.PQPubHashMLKEM768(wf.deviceMLKemPub); err == nil && h == m.MLKemPubHash {
				out[m.ID] = slices.Clone(wf.deviceMLKemPub)
			}
		}
	}
	return out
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
	if wf.pqBindInFlight || wf.record == nil || !e.hasHead || !e.isMember {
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
	if e.wf != nil {
		e.wf.pqBindInFlight = false
	}
	if t.target.kind != targetNone {
		e.failTarget(t.target, err)
	}
	e.drainPQBindWaiters(err)
}

func (t *ensurePQKeysTask) cancelOnClear(e *Engine, seenActions map[uint64]bool) {
	if e.wf != nil {
		e.wf.pqBindInFlight = false
	}
	if t.target.kind != targetNone {
		e.cancelTargetForClear(t.target, seenActions)
	}
}

func (t *ensurePQKeysTask) advance(e *Engine) {
	wf := e.ensureWF()
	if wf.accountGen != t.accountGen || wf.record == nil || !e.hasHead || !e.isMember {
		t.onError(e, devicesec.ErrStale)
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
		t.onError(e, devicesec.ErrStale)
		return
	}
	msg := devicesec.PQBindSigningBytes(e.pin.Account, e.selfDeviceID, m.XPublic, t.seq, t.mlkemPub, t.mldsaPub)
	t.stage = pqBindSign
	e.waitSign(keyDevEd, "", msg, t, 0)
}

func (t *ensurePQKeysTask) step(e *Engine, ev *secEvent) error {
	wf := e.ensureWF()
	if wf.accountGen != t.accountGen {
		t.onError(e, devicesec.ErrStale)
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
