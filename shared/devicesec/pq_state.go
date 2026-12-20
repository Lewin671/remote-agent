package devicesec

import (
	"bytes"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"io"
	"slices"
)

const (
	PQGrantExportLabel = "ra-pq/grant-wrap\x00"
	PQPairExportLabel  = "ra-pq/pair-kem-ss\x00"
	PQStateSigContext  = "ra-pq/state-sig"
	PQLeaseContext     = "ra-pq/lease"
	PQRecoveryContext  = "ra-pq/recovery"
	PQPairApprovalCtx  = "ra-pq/pair-approval"
	PQDeleteAccountCtx = "ra-pq/delete-account"
	PQDeleteMachineCtx = "ra-pq/delete-machine-records"
)

// PQPubHashMLDSA65 computes the canonical 32-byte hash of a 1952-byte ML-DSA-65 public key.
func PQPubHashMLDSA65(pub []byte) (Hash, error) {
	if len(pub) != MLDSA65PublicKeySize {
		return Hash{}, ErrInvalid
	}
	return Digest("ra-pq/pubhash/mldsa65\x00", pub), nil
}

// PQPubHashMLKEM768 computes the canonical 32-byte hash of a 1184-byte ML-KEM-768 public key.
func PQPubHashMLKEM768(pub []byte) (Hash, error) {
	if len(pub) != MLKEM768PublicKeySize {
		return Hash{}, ErrInvalid
	}
	return Digest("ra-pq/pubhash/mlkem768\x00", pub), nil
}

func validateOptionalPQPub(pub []byte, want Hash) error {
	if len(pub) == 0 {
		return nil
	}
	h, err := PQPubHashMLDSA65(pub)
	if err != nil || h != want {
		return ErrInvalid
	}
	return nil
}

// ComputeContentCommit computes HMAC-SHA256(secret, "ra-pq/content-commit\x00" || coreBodyHash[:]).
func ComputeContentCommit(coreBodyHash Hash, secret []byte) (Hash, error) {
	if coreBodyHash == (Hash{}) || len(secret) != 32 {
		return Hash{}, ErrInvalid
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("ra-pq/content-commit\x00"))
	mac.Write(coreBodyHash[:])
	var out Hash
	copy(out[:], mac.Sum(nil))
	return out, nil
}

// ChainPQKeys tracks inherited authority and recovery ML-DSA-65 public keys
// across a verified PQ security chain without mutating wire attachments on States.
type ChainPQKeys struct {
	AuthorityPQPub []byte
	RecoveryPQPub  []byte
}

// Clone returns a deep copy of k.
func (k ChainPQKeys) Clone() ChainPQKeys {
	return ChainPQKeys{
		AuthorityPQPub: bytes.Clone(k.AuthorityPQPub),
		RecoveryPQPub:  bytes.Clone(k.RecoveryPQPub),
	}
}

// Advance updates k from s (updating any attached PQ public keys and asserting
// that the resulting keys match s.Core's PQ hashes when s is PQ).
func (k *ChainPQKeys) Advance(s State) error {
	if !s.Core.IsPQ() {
		return nil
	}
	if len(s.AuthorityPQPub) > 0 {
		if err := validateOptionalPQPub(s.AuthorityPQPub, s.Core.AuthorityPQHash); err != nil {
			return err
		}
		k.AuthorityPQPub = bytes.Clone(s.AuthorityPQPub)
	}
	if len(s.RecoveryPQPub) > 0 {
		if err := validateOptionalPQPub(s.RecoveryPQPub, s.Core.RecoveryPQHash); err != nil {
			return err
		}
		k.RecoveryPQPub = bytes.Clone(s.RecoveryPQPub)
	}
	if len(k.AuthorityPQPub) != MLDSA65PublicKeySize || validateOptionalPQPub(k.AuthorityPQPub, s.Core.AuthorityPQHash) != nil {
		return ErrUntrusted
	}
	if len(k.RecoveryPQPub) != MLDSA65PublicKeySize || validateOptionalPQPub(k.RecoveryPQPub, s.Core.RecoveryPQHash) != nil {
		return ErrUntrusted
	}
	return nil
}

// ResolveChainPQKeys walks a contiguous chain of states and returns the active
// PQ keys at the head without verifying signatures (for trusted/already-verified chains).
func ResolveChainPQKeys(states []State) (ChainPQKeys, error) {
	var keys ChainPQKeys
	for _, s := range states {
		if err := keys.Advance(s); err != nil {
			return ChainPQKeys{}, err
		}
	}
	return keys, nil
}

// HasFullGrants reports whether s carries one valid Grant for every member in Core.Members.
func (s State) HasFullGrants() bool {
	if len(s.Grants) != len(s.Core.Members) {
		return false
	}
	for i, g := range s.Grants {
		if g.Recipient != s.Core.Members[i].ID {
			return false
		}
	}
	return true
}

// TrimGrants returns a copy of s keeping only keepDeviceID's Grant (or zero Grants
// when keepDeviceID is empty) for PQ states. For v3 states (whose Hash covers Grants),
// TrimGrants returns s unchanged.
func (s State) TrimGrants(keepDeviceID string) State {
	if !s.Core.IsPQ() {
		return s
	}
	out := s
	out.Grants = nil
	if keepDeviceID != "" {
		for _, g := range s.Grants {
			if g.Recipient == keepDeviceID {
				out.Grants = []Grant{{
					Recipient: g.Recipient,
					PQEnc:     bytes.Clone(g.PQEnc),
					Cipher:    bytes.Clone(g.Cipher),
				}}
				break
			}
		}
	}
	return out
}

// GrantHPKEInfo builds the deterministic HPKE info bytes for sealing or opening
// a PQ content grant for memberID.
func GrantHPKEInfo(c Core, coreHash Hash, memberID string) []byte {
	e := Encoder{B: []byte("ra-pq/grant-hpke\x00")}
	e.Raw([]byte(c.Account))
	e.U8(0)
	e.Raw(c.Domain[:])
	e.U64(c.Epoch)
	e.U64(c.ContentEpoch)
	e.Raw([]byte(memberID))
	e.U8(0)
	e.Raw(coreHash[:])
	return e.B
}

func pqGrantAAD(coreHash Hash, memberID string) []byte {
	b := make([]byte, 0, len("ra-pq/grant-aad\x00")+32+len(memberID))
	b = append(b, "ra-pq/grant-aad\x00"...)
	b = append(b, coreHash[:]...)
	return append(b, memberID...)
}

func pqGrantNonce(wrapKey []byte) ([]byte, error) {
	if len(wrapKey) != 32 {
		return nil, ErrInvalid
	}
	return hkdf.Key(sha256.New, wrapKey, nil, "ra-pq/grant-nonce\x00", 12)
}

// BuildGrantWithWrapKey seals a 32-byte content secret inside Go core using a
// 32-byte one-time wrapKey exported from MLKEM768-X25519 HPKE ExportOnly.
func BuildGrantWithWrapKey(c Core, coreHash Hash, memberID string, enc, wrapKey, secret []byte) (Grant, error) {
	if !c.IsPQ() || len(enc) != MLKEM768HybridEncSize || len(wrapKey) != 32 || len(secret) != 32 {
		return Grant{}, ErrInvalid
	}
	if _, ok := c.Member(memberID); !ok {
		return Grant{}, ErrInvalid
	}
	a, err := gcm(wrapKey)
	if err != nil {
		return Grant{}, err
	}
	nonce, err := pqGrantNonce(wrapKey)
	if err != nil {
		return Grant{}, err
	}
	ct := a.Seal(nil, nonce, secret, pqGrantAAD(coreHash, memberID))
	return Grant{
		Recipient: memberID,
		PQEnc:     bytes.Clone(enc),
		Cipher:    ct,
	}, nil
}

// checkSelfMLKemPub is the fail-closed MLKemPubHash self-check: the caller must
// hold its own 1184-byte ML-KEM-768 public key and it must hash to the member
// record. A missing key is never a reason to skip the check.
func checkSelfMLKemPub(m Member, selfMLKemPub []byte) error {
	if len(selfMLKemPub) != MLKEM768PublicKeySize {
		return ErrUntrusted
	}
	if h, err := PQPubHashMLKEM768(selfMLKemPub); err != nil || h != m.MLKemPubHash {
		return ErrUntrusted
	}
	return nil
}

// PQGrantChallenge returns the 1120-byte enc, HPKE info, and member record needed
// to compute wrapKey externally via MLKEM768-X25519 ExportOnly decapsulation.
// selfMLKemPub must be the device's 1184-byte public key and must match the
// member's MLKemPubHash, otherwise ErrUntrusted.
func (p Pin) PQGrantChallenge(s State, memberID string, selfMLKemPub []byte) (enc, info []byte, m Member, err error) {
	if err := p.Verify(s); err != nil || !s.Core.IsPQ() {
		return nil, nil, m, ErrUntrusted
	}
	m, ok := s.Core.Member(memberID)
	if !ok {
		return nil, nil, m, ErrUntrusted
	}
	if err := checkSelfMLKemPub(m, selfMLKemPub); err != nil {
		return nil, nil, m, err
	}
	ch, err := s.coreHash()
	if err != nil {
		return nil, nil, m, ErrInvalid
	}
	for _, g := range s.Grants {
		if g.Recipient == memberID {
			if len(g.PQEnc) != MLKEM768HybridEncSize {
				return nil, nil, m, ErrInvalid
			}
			return bytes.Clone(g.PQEnc), GrantHPKEInfo(s.Core, ch, memberID), m, nil
		}
	}
	return nil, nil, m, ErrInvalid
}

// OpenGrantWithWrapKey opens memberID's PQ grant using wrapKey exported by the
// shell's MLKEM768-X25519 ExportOnly decapsulation, verifies the fail-closed
// MLKemPubHash self-check (selfMLKemPub must be 1184 bytes), and verifies Core.ContentCommit.
func (p Pin) OpenGrantWithWrapKey(s State, memberID string, selfMLKemPub, wrapKey []byte) ([]byte, error) {
	if err := p.Verify(s); err != nil || !s.Core.IsPQ() || len(wrapKey) != 32 {
		return nil, ErrUntrusted
	}
	m, ok := s.Core.Member(memberID)
	if !ok {
		return nil, ErrUntrusted
	}
	if err := checkSelfMLKemPub(m, selfMLKemPub); err != nil {
		return nil, err
	}
	ch, err := s.coreHash()
	if err != nil {
		return nil, ErrInvalid
	}
	bodyHash, err := s.Core.BodyHash()
	if err != nil {
		return nil, ErrInvalid
	}
	for _, g := range s.Grants {
		if g.Recipient == memberID {
			a, err := gcm(wrapKey)
			if err != nil {
				return nil, ErrUntrusted
			}
			nonce, err := pqGrantNonce(wrapKey)
			if err != nil {
				return nil, ErrUntrusted
			}
			plain, err := a.Open(nil, nonce, g.Cipher, pqGrantAAD(ch, memberID))
			if err != nil || len(plain) != 32 {
				return nil, ErrUntrusted
			}
			wantCommit, err := ComputeContentCommit(bodyHash, plain)
			if err != nil || !hmac.Equal(wantCommit[:], s.Core.ContentCommit[:]) {
				return nil, ErrUntrusted
			}
			return plain, nil
		}
	}
	return nil, ErrInvalid
}

// PQWrapKeyOutput holds the externalized MLKEM768-X25519 ExportOnly result for one member.
type PQWrapKeyOutput struct {
	Enc     []byte // 1120 B
	WrapKey []byte // 32 B
}

// PreparePQCore populates Core.Version = StateVersionPQ and Core.ContentCommit
// from secret, returning the finalized Core and its Core.Hash().
func PreparePQCore(c Core, secret []byte) (Core, Hash, error) {
	c.Version = StateVersionPQ
	sortMembers(c.Members)
	c.Removed = slices.Clone(c.Removed)
	sortStrings(c.Removed)
	bodyHash, err := c.BodyHash()
	if err != nil {
		return Core{}, Hash{}, err
	}
	commit, err := ComputeContentCommit(bodyHash, secret)
	if err != nil {
		return Core{}, Hash{}, err
	}
	c.ContentCommit = commit
	ch, err := c.Hash()
	if err != nil {
		return Core{}, Hash{}, err
	}
	return c, ch, nil
}

// NewStateForCorePQ builds an unsigned PQ State from a finalized Core (with ContentCommit set),
// externalized MLKEM768-X25519 ExportOnly outputs, optional PrevSecret, and optional PQ pubkey attachments.
func NewStateForCorePQ(c Core, secret, prevSecret []byte, wrapByMember map[string]PQWrapKeyOutput, authorityPQPub, recoveryPQPub []byte) (State, error) {
	if !c.IsPQ() || len(secret) != 32 || !validPrevSecret(prevSecret) {
		return State{}, ErrInvalid
	}
	if err := c.validate(); err != nil {
		return State{}, err
	}
	bodyHash, err := c.BodyHash()
	if err != nil {
		return State{}, err
	}
	wantCommit, err := ComputeContentCommit(bodyHash, secret)
	if err != nil || !hmac.Equal(wantCommit[:], c.ContentCommit[:]) {
		return State{}, ErrInvalid
	}
	if err := validateOptionalPQPub(authorityPQPub, c.AuthorityPQHash); err != nil {
		return State{}, err
	}
	if err := validateOptionalPQPub(recoveryPQPub, c.RecoveryPQHash); err != nil {
		return State{}, err
	}
	ch, err := c.Hash()
	if err != nil {
		return State{}, err
	}
	s := State{
		Core:           c,
		PrevSecret:     bytes.Clone(prevSecret),
		AuthorityPQPub: bytes.Clone(authorityPQPub),
		RecoveryPQPub:  bytes.Clone(recoveryPQPub),
	}
	for _, m := range c.Members {
		w, ok := wrapByMember[m.ID]
		if !ok {
			return State{}, ErrInvalid
		}
		g, err := BuildGrantWithWrapKey(c, ch, m.ID, w.Enc, w.WrapKey, secret)
		if err != nil {
			return State{}, err
		}
		s.Grants = append(s.Grants, g)
	}
	if _, err := s.SigningBytes(); err != nil {
		return State{}, err
	}
	return s, nil
}

// NewPQUpgradeCore builds the Core for a 3 -> 4 PQ upgrade transition (before signing).
// mlkemHashByMember must provide a non-zero MLKemPubHash for every current member.
func NewPQUpgradeCore(parent State, mlkemHashByMember map[string]Hash, authorityPQPub, recoveryPQPub []byte, newRecoveryEd [32]byte, secret []byte, now uint64) (Core, Hash, error) {
	if parent.Core.EffectiveVersion() != StateVersionV3 || newRecoveryEd == [32]byte{} || newRecoveryEd == parent.Core.RecoveryEd || len(secret) != 32 {
		return Core{}, Hash{}, ErrInvalid
	}
	authPQHash, err := PQPubHashMLDSA65(authorityPQPub)
	if err != nil {
		return Core{}, Hash{}, err
	}
	recPQHash, err := PQPubHashMLDSA65(recoveryPQPub)
	if err != nil {
		return Core{}, Hash{}, err
	}
	ph, err := parent.Hash()
	if err != nil {
		return Core{}, Hash{}, err
	}
	members := make([]Member, len(parent.Core.Members))
	for i, pm := range parent.Core.Members {
		h, ok := mlkemHashByMember[pm.ID]
		if !ok || h == (Hash{}) {
			return Core{}, Hash{}, ErrInvalid
		}
		pm.MLKemPubHash = h
		members[i] = pm
	}
	c := Core{
		Version:         StateVersionPQ,
		Account:         parent.Core.Account,
		Domain:          parent.Core.Domain,
		Epoch:           parent.Core.Epoch + 1,
		Parent:          ph,
		ContentEpoch:    parent.Core.ContentEpoch + 1,
		IssuedAt:        max(now, parent.Core.IssuedAt),
		AuthorityID:     parent.Core.AuthorityID,
		AuthorityPQHash: authPQHash,
		RecoveryEd:      newRecoveryEd,
		RecoveryPQHash:  recPQHash,
		Members:         members,
		Removed:         slices.Clone(parent.Core.Removed),
	}
	return PreparePQCore(c, secret)
}

// SealPQPrevSecret is an alias for SealPrevSecret used on 3 -> 4 and 4 -> 4 content rotations.
func SealPQPrevSecret(newSecret, oldSecret []byte, random io.Reader) ([]byte, error) {
	return SealPrevSecret(newSecret, oldSecret, random)
}
