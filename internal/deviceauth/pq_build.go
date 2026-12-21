package deviceauth

import (
	"crypto/ed25519"
	"crypto/rand"
	"slices"

	"github.com/Lewin671/remote-agent/internal/pqcrypto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// NewMLKEM768Key generates a fresh 64-byte ML-KEM-768 seed and 1184-byte public key.
func NewMLKEM768Key() (seed, pub []byte, err error) {
	seed, err = pqcrypto.GenerateMLKEM768Seed()
	if err != nil {
		return nil, nil, err
	}
	pub, err = pqcrypto.MLKEM768PublicKey(seed)
	if err != nil {
		return nil, nil, err
	}
	return seed, pub, nil
}

// NewMLDSA65Key generates a fresh 32-byte ML-DSA-65 seed and 1952-byte public key.
func NewMLDSA65Key() (seed, pub []byte, err error) {
	seed, err = pqcrypto.GenerateMLDSA65Seed()
	if err != nil {
		return nil, nil, err
	}
	pub, err = pqcrypto.MLDSA65PublicKey(seed)
	if err != nil {
		return nil, nil, err
	}
	return seed, pub, nil
}

func sealAndSignPQState(
	core devicesec.Core,
	secret, oldSecret []byte,
	mlkemPubs map[string][]byte,
	edSigner ed25519.PrivateKey,
	mldsaSeed []byte,
	authorityPQPub, recoveryPQPub []byte,
) (devicesec.State, error) {
	core.Version = devicesec.StateVersionPQ
	prepared, ch, err := devicesec.PreparePQCore(core, secret)
	if err != nil {
		return devicesec.State{}, err
	}
	wraps := make(map[string]devicesec.PQWrapKeyOutput, len(prepared.Members))
	for _, m := range prepared.Members {
		pub := mlkemPubs[m.ID]
		if len(pub) != devicesec.MLKEM768PublicKeySize {
			return devicesec.State{}, devicesec.ErrInvalid
		}
		info := devicesec.GrantHPKEInfo(prepared, ch, m.ID)
		enc, wk, err := pqcrypto.HPKEExportSeal(pub, m.XPublic[:], info, []byte(devicesec.PQGrantExportLabel))
		if err != nil {
			return devicesec.State{}, err
		}
		wraps[m.ID] = devicesec.PQWrapKeyOutput{Enc: enc, WrapKey: wk}
	}
	var prevSealed []byte
	if len(oldSecret) == 32 {
		prevSealed, err = devicesec.SealPQPrevSecret(secret, oldSecret, rand.Reader)
		if err != nil {
			return devicesec.State{}, err
		}
	}
	u, err := devicesec.NewStateForCorePQ(prepared, secret, prevSealed, wraps, authorityPQPub, recoveryPQPub)
	if err != nil {
		return devicesec.State{}, err
	}
	sb, err := u.SigningBytes()
	if err != nil {
		return devicesec.State{}, err
	}
	u.Signature = ed25519.Sign(edSigner, sb)
	h, err := u.Hash()
	if err != nil {
		return devicesec.State{}, err
	}
	u.PQSignature, err = pqcrypto.MLDSA65Sign(mldsaSeed, h[:], devicesec.PQStateSigContext)
	if err != nil {
		return devicesec.State{}, err
	}
	raw, err := u.MarshalBinary()
	if err != nil {
		return devicesec.State{}, err
	}
	return devicesec.ParseState(raw)
}

// BuildGenesisPQ builds and dual-signs a PQ v4 genesis state (epoch 1).
func BuildGenesisPQ(
	account string,
	domain devicesec.Hash,
	authority devicesec.Member,
	authorityMLKemPub []byte,
	recoveryEd [32]byte,
	recoveryPQPub []byte,
	secret []byte,
	edSigner ed25519.PrivateKey,
	mldsaSeed, mldsaPub []byte,
	now uint64,
) (devicesec.State, error) {
	authPQHash, err := devicesec.PQPubHashMLDSA65(mldsaPub)
	if err != nil {
		return devicesec.State{}, err
	}
	recPQHash, err := devicesec.PQPubHashMLDSA65(recoveryPQPub)
	if err != nil {
		return devicesec.State{}, err
	}
	c := devicesec.Core{
		Version:         devicesec.StateVersionPQ,
		Account:         account,
		Domain:          domain,
		Epoch:           1,
		ContentEpoch:    1,
		IssuedAt:        now,
		AuthorityID:     authority.ID,
		AuthorityPQHash: authPQHash,
		RecoveryEd:      recoveryEd,
		RecoveryPQHash:  recPQHash,
		Members:         []devicesec.Member{authority},
	}
	return sealAndSignPQState(c, secret, nil, map[string][]byte{authority.ID: authorityMLKemPub}, edSigner, mldsaSeed, mldsaPub, recoveryPQPub)
}

// BuildPairStatePQ adds candidate to parent's PQ state and dual-signs the next state.
func BuildPairStatePQ(
	parent devicesec.State,
	candidate devicesec.Member,
	mlkemPubs map[string][]byte,
	oldSecret, newSecret []byte,
	edSigner ed25519.PrivateKey,
	mldsaSeed []byte,
	now uint64,
) (devicesec.State, error) {
	ph, err := parent.Hash()
	if err != nil {
		return devicesec.State{}, err
	}
	members := append(slices.Clone(parent.Core.Members), candidate)
	c := parent.Core
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = ph
	c.ContentEpoch = parent.Core.ContentEpoch + 1
	c.IssuedAt = max(now, parent.Core.IssuedAt)
	c.Members = members
	c.Removed = slices.Clone(parent.Core.Removed)
	return sealAndSignPQState(c, newSecret, oldSecret, mlkemPubs, edSigner, mldsaSeed, nil, nil)
}

// BuildMembershipStatePQ builds and dual-signs a PQ membership change state.
func BuildMembershipStatePQ(
	parent devicesec.State,
	members []devicesec.Member,
	removed []string,
	mlkemPubs map[string][]byte,
	oldSecret, newSecret []byte,
	edSigner ed25519.PrivateKey,
	mldsaSeed []byte,
	now uint64,
) (devicesec.State, error) {
	ph, err := parent.Hash()
	if err != nil {
		return devicesec.State{}, err
	}
	c := parent.Core
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = ph
	c.ContentEpoch = parent.Core.ContentEpoch + 1
	c.IssuedAt = max(now, parent.Core.IssuedAt)
	c.Members = slices.Clone(members)
	c.Removed = slices.Clone(removed)
	return sealAndSignPQState(c, newSecret, oldSecret, mlkemPubs, edSigner, mldsaSeed, nil, nil)
}

// BuildRecoveryPQ builds and dual-signs a PQ emergency recovery state and its RecoveryStatement.
func BuildRecoveryPQ(
	parent devicesec.State,
	newAuthority devicesec.Member,
	members []devicesec.Member,
	mlkemPubs map[string][]byte,
	newSecret []byte,
	newEd ed25519.PrivateKey,
	newMLDSASeed, newMLDSAPub []byte,
	oldRecEd ed25519.PrivateKey,
	oldRecMLDSASeed []byte,
	nextRecEd [32]byte,
	nextRecPQPub []byte,
	now uint64,
) (devicesec.State, devicesec.RecoveryStatement, error) {
	ph, err := parent.Hash()
	if err != nil {
		return devicesec.State{}, devicesec.RecoveryStatement{}, err
	}
	authPQHash, err := devicesec.PQPubHashMLDSA65(newMLDSAPub)
	if err != nil {
		return devicesec.State{}, devicesec.RecoveryStatement{}, err
	}
	recPQHash, err := devicesec.PQPubHashMLDSA65(nextRecPQPub)
	if err != nil {
		return devicesec.State{}, devicesec.RecoveryStatement{}, err
	}
	var hasNewAuth bool
	for _, m := range members {
		if m.ID == parent.Core.AuthorityID {
			return devicesec.State{}, devicesec.RecoveryStatement{}, devicesec.ErrInvalid
		}
		if m.ID == newAuthority.ID {
			if m != newAuthority {
				return devicesec.State{}, devicesec.RecoveryStatement{}, devicesec.ErrInvalid
			}
			hasNewAuth = true
		}
	}
	if !hasNewAuth {
		return devicesec.State{}, devicesec.RecoveryStatement{}, devicesec.ErrInvalid
	}
	kept := slices.Clone(members)
	removed := append(slices.Clone(parent.Core.Removed), parent.Core.AuthorityID)
	c := parent.Core
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = ph
	c.ContentEpoch = parent.Core.ContentEpoch + 1
	c.IssuedAt = max(now, parent.Core.IssuedAt)
	c.AuthorityID = newAuthority.ID
	c.AuthorityPQHash = authPQHash
	c.RecoveryEd = nextRecEd
	c.RecoveryPQHash = recPQHash
	c.Members = kept
	c.Removed = removed
	st, err := sealAndSignPQState(c, newSecret, nil, mlkemPubs, newEd, newMLDSASeed, newMLDSAPub, nextRecPQPub)
	if err != nil {
		return devicesec.State{}, devicesec.RecoveryStatement{}, err
	}
	stmt, err := devicesec.NewRecoveryStatement(parent, st, rand.Reader)
	if err != nil {
		return devicesec.State{}, devicesec.RecoveryStatement{}, err
	}
	sb, err := stmt.SigningBytes()
	if err != nil {
		return devicesec.State{}, devicesec.RecoveryStatement{}, err
	}
	stmt.Signature = ed25519.Sign(oldRecEd, sb)
	stmt.PQSignature, err = pqcrypto.MLDSA65Sign(oldRecMLDSASeed, sb, devicesec.PQRecoveryContext)
	if err != nil {
		return devicesec.State{}, devicesec.RecoveryStatement{}, err
	}
	return st, stmt, nil
}

// BuildRecoveryKeyRotationPQ builds and dual-signs a PQ state that rotates both
// recovery keys (Ed25519 + ML-DSA-65) without changing members or ContentEpoch.
func BuildRecoveryKeyRotationPQ(
	parent devicesec.State,
	mlkemPubs map[string][]byte,
	secret []byte,
	nextRecEd [32]byte,
	nextRecPQPub []byte,
	edSigner ed25519.PrivateKey,
	mldsaSeed []byte,
	now uint64,
) (devicesec.State, error) {
	ph, err := parent.Hash()
	if err != nil {
		return devicesec.State{}, err
	}
	nextRecPQHash, err := devicesec.PQPubHashMLDSA65(nextRecPQPub)
	if err != nil {
		return devicesec.State{}, err
	}
	c := parent.Core
	c.Version = devicesec.StateVersionPQ
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = ph
	c.IssuedAt = max(now, parent.Core.IssuedAt)
	c.RecoveryEd = nextRecEd
	c.RecoveryPQHash = nextRecPQHash
	c.Members = slices.Clone(parent.Core.Members)
	c.Removed = slices.Clone(parent.Core.Removed)
	return sealAndSignPQState(c, secret, nil, mlkemPubs, edSigner, mldsaSeed, nil, nextRecPQPub)
}

// BuildHandoffPQ builds and dual-signs a PQ authority handoff state transferring
// authority from parent.Core.AuthorityID to successorID, removing the retiring
// authority and rotating both authority and recovery ML-DSA-65 keys.
func BuildHandoffPQ(
	parent devicesec.State,
	successorID string,
	successorPQPub []byte,
	nextRecEd [32]byte,
	nextRecPQPub []byte,
	mlkemPubs map[string][]byte,
	oldSecret, newSecret []byte,
	oldAuthEd ed25519.PrivateKey,
	oldAuthMLDSASeed []byte,
	now uint64,
) (devicesec.State, error) {
	ph, err := parent.Hash()
	if err != nil {
		return devicesec.State{}, err
	}
	succPQHash, err := devicesec.PQPubHashMLDSA65(successorPQPub)
	if err != nil {
		return devicesec.State{}, err
	}
	nextRecPQHash, err := devicesec.PQPubHashMLDSA65(nextRecPQPub)
	if err != nil {
		return devicesec.State{}, err
	}
	var kept []devicesec.Member
	for _, m := range parent.Core.Members {
		if m.ID != parent.Core.AuthorityID {
			kept = append(kept, m)
		}
	}
	removed := append(slices.Clone(parent.Core.Removed), parent.Core.AuthorityID)
	c := parent.Core
	c.Version = devicesec.StateVersionPQ
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = ph
	c.ContentEpoch = parent.Core.ContentEpoch + 1
	c.IssuedAt = max(now, parent.Core.IssuedAt)
	c.AuthorityID = successorID
	c.AuthorityPQHash = succPQHash
	c.RecoveryEd = nextRecEd
	c.RecoveryPQHash = nextRecPQHash
	c.Members = kept
	c.Removed = removed
	return sealAndSignPQState(c, newSecret, oldSecret, mlkemPubs, oldAuthEd, oldAuthMLDSASeed, successorPQPub, nextRecPQPub)
}
