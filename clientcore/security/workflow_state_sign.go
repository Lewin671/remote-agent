package security

import (
	"slices"

	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

type kemBuildKind uint8

const (
	kemBuildGenesis kemBuildKind = iota
	kemBuildMembership
	kemBuildRecoveryRot
	kemBuildHandoff
	kemBuildPair
	kemBuildRecovery
)

type kemBuildParams struct {
	kind             kemBuildKind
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
	now              uint64
}

type kemStateTask struct {
	taskBase
	keyKind  corev1.SecurityKeyKind
	slot     string
	fgCheck  bool
	params   kemBuildParams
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

func (p *kemBuildParams) buildPQCore() (devicesec.Core, devicesec.Hash, [32]byte, error) {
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
		return core, ch, secret, err
	case kemBuildMembership:
		secret = p.newSecret
		ph, err := p.parent.Hash()
		if err != nil {
			return devicesec.Core{}, devicesec.Hash{}, secret, err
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
		return core, ch, secret, err
	case kemBuildRecoveryRot:
		secret = p.oldSecret
		ph, err := p.parent.Hash()
		if err != nil {
			return devicesec.Core{}, devicesec.Hash{}, secret, err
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
		return core, ch, secret, err
	case kemBuildHandoff:
		secret = p.newSecret
		ph, err := p.parent.Hash()
		if err != nil {
			return devicesec.Core{}, devicesec.Hash{}, secret, err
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
		return core, ch, secret, err
	case kemBuildPair:
		secret = p.newSecret
		ph, err := p.parent.Hash()
		if err != nil {
			return devicesec.Core{}, devicesec.Hash{}, secret, err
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
		return core, ch, secret, err
	case kemBuildRecovery:
		secret = p.newSecret
		ph, err := p.parent.Hash()
		if err != nil {
			return devicesec.Core{}, devicesec.Hash{}, secret, err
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
		return core, ch, secret, err
	default:
		return devicesec.Core{}, devicesec.Hash{}, secret, devicesec.ErrInvalid
	}
}

//go:noinline
func (e *Engine) buildAndSignStateWithKEM(
	keyKind corev1.SecurityKeyKind, slot string, fgCheck bool, capturedGen uint64,
	params kemBuildParams, target taskTarget,
) {
	core, ch, sec, err := params.buildPQCore()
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
		params: params, pqCore: core, pqSecret: sec,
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
		if t.params.kind == kemBuildMembership || t.params.kind == kemBuildHandoff || t.params.kind == kemBuildPair {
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
	case kemStageSign:
		if len(ev.bytes) != devicesec.Ed25519SignatureSize {
			return devicesec.ErrUntrusted
		}
		t.unsigned.Signature = slices.Clone(ev.bytes)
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
	var pqPub []byte
	if len(head.AuthorityPQPub) == devicesec.MLDSA65PublicKeySize {
		pqPub = head.AuthorityPQPub
	} else if len(e.chainPQKeys.AuthorityPQPub) == devicesec.MLDSA65PublicKeySize {
		pqPub = e.chainPQKeys.AuthorityPQPub
	} else if e.wf != nil && len(e.wf.deviceMLDSAPub) == devicesec.MLDSA65PublicKeySize {
		pqPub = e.wf.deviceMLDSAPub
	}
	e.buildAndSignLeasePQ(head, keyKind, slot, keyDevMLDSA, "", pqPub, nowMs, target)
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
		t.stage = leaseStageSignPQ
		e.waitSignPQ(t.pqKeyKind, t.pqSlot, t.signingBytes, devicesec.PQLeaseContext, t, 0)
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

// needsLeaseRenewal matches docs/architecture.md: the authority renews on any
// foreground sync once the lease is leaseRenewAfterMs old, so every time the
// owner opens the app the machines get close to a full lease again.
func needsLeaseRenewal(lease *devicesec.LeaseCertificate, nowMs uint64) bool {
	if lease == nil {
		return true
	}
	if nowMs < lease.IssuedAt {
		return false
	}
	return int64(nowMs-lease.IssuedAt) >= leaseRenewAfterMs
}
