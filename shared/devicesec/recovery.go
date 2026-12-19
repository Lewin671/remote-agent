package devicesec

import (
	"bytes"
	"crypto/ed25519"
	"io"
	"slices"
)

// RecoveryStatement is signed by the old phone's recovery key. It authorizes
// exactly one state that moves AuthorityID to a new phone member.
type RecoveryStatement struct {
	Version            uint32 // 0 or StateVersionV3 (3) = classic; StateVersionPQ (4) = dual-signed PQ
	Account            string
	Domain             Hash
	Parent             Hash
	NewAuthorityID     string
	NewAuthorityPQHash Hash // PQ only
	NewRecoveryEd      [32]byte
	NewRecoveryPQHash  Hash // PQ only
	NewMember          Member
	IssuedAt           uint64

	StateHash   Hash
	Nonce       Hash
	Signature   []byte
	PQSignature []byte // PQ only (3309 B)
}

func (r RecoveryStatement) EffectiveVersion() uint32 {
	switch r.Version {
	case 0, StateVersionV3:
		return StateVersionV3
	case StateVersionPQ:
		return StateVersionPQ
	default:
		return 0
	}
}

func (r RecoveryStatement) IsPQ() bool { return r.EffectiveVersion() == StateVersionPQ }

// SigningBytes is what the parent's recovery key signs into Signature (and PQSignature for PQ).
func (r RecoveryStatement) SigningBytes() ([]byte, error) {
	ver := r.EffectiveVersion()
	if ver == 0 || !deviceID(r.Account) || r.Domain == (Hash{}) || r.Parent == (Hash{}) || !deviceID(r.NewAuthorityID) || r.NewAuthorityID != r.NewMember.ID || r.NewMember.Kind != Client || r.NewMember.validateVersion(ver) != nil || r.NewRecoveryEd == [32]byte{} || r.IssuedAt == 0 || r.StateHash == (Hash{}) || r.Nonce == (Hash{}) {
		return nil, ErrInvalid
	}
	if ver == StateVersionPQ {
		if r.NewAuthorityPQHash == (Hash{}) || r.NewRecoveryPQHash == (Hash{}) {
			return nil, ErrInvalid
		}
		e := Encoder{B: []byte("ra-pq/recovery\x00")}
		e.Str(r.Account)
		e.Raw(r.Domain[:])
		e.Raw(r.Parent[:])
		e.Str(r.NewAuthorityID)
		e.Raw(r.NewAuthorityPQHash[:])
		e.Raw(r.NewRecoveryEd[:])
		e.Raw(r.NewRecoveryPQHash[:])
		e.Str(r.NewMember.ID)
		e.Raw(r.NewMember.EdPublic[:])
		e.Raw(r.NewMember.XPublic[:])
		e.Raw(r.NewMember.MLKemPubHash[:])
		e.U32(uint32(r.NewMember.Kind))
		e.U64(r.IssuedAt)
		e.Raw(r.StateHash[:])
		e.Raw(r.Nonce[:])
		return e.B, nil
	}
	if r.NewAuthorityPQHash != (Hash{}) || r.NewRecoveryPQHash != (Hash{}) {
		return nil, ErrInvalid
	}
	e := Encoder{B: []byte("ra3/recovery\x00")}
	e.Str(r.Account)
	e.Raw(r.Domain[:])
	e.Raw(r.Parent[:])
	e.Str(r.NewAuthorityID)
	e.Raw(r.NewRecoveryEd[:])
	e.Str(r.NewMember.ID)
	e.Raw(r.NewMember.EdPublic[:])
	e.Raw(r.NewMember.XPublic[:])
	e.U32(uint32(r.NewMember.Kind))
	e.U64(r.IssuedAt)

	e.Raw(r.StateHash[:])
	e.Raw(r.Nonce[:])
	return e.B, nil
}
func (r RecoveryStatement) MarshalBinary() ([]byte, error) {
	b, err := r.SigningBytes()
	if err != nil || len(r.Signature) != ed25519.SignatureSize {
		return nil, ErrInvalid
	}
	e := Encoder{}
	e.LP(b)
	e.LP(r.Signature)
	if r.IsPQ() {
		if len(r.PQSignature) != MLDSA65SignatureSize {
			return nil, ErrInvalid
		}
		e.LP(r.PQSignature)
	} else if len(r.PQSignature) != 0 {
		return nil, ErrInvalid
	}
	if len(e.B) > MaxStateBytes {
		return nil, ErrCapacity
	}
	return e.B, nil
}

func ParseRecoveryStatement(b []byte) (r RecoveryStatement, err error) {
	if len(b) > MaxStateBytes {
		return r, ErrInvalid
	}
	d := decoder{b: b}
	body := d.lp(MaxStateBytes)
	sig := bytes.Clone(d.lp(ed25519.SignatureSize))
	if len(sig) != ed25519.SignatureSize {
		return r, ErrInvalid
	}
	v3Label := []byte("ra3/recovery\x00")
	pqLabel := []byte("ra-pq/recovery\x00")
	switch {
	case bytes.HasPrefix(body, v3Label):
		if d.done() != nil {
			return r, ErrInvalid
		}
		r.Version = StateVersionV3
		s := decoder{b: body[len(v3Label):]}
		r.Account = s.str()
		r.Domain = s.hash()
		r.Parent = s.hash()
		r.NewAuthorityID = s.str()
		copy(r.NewRecoveryEd[:], s.raw(32))
		r.NewMember.ID = s.str()
		copy(r.NewMember.EdPublic[:], s.raw(32))
		copy(r.NewMember.XPublic[:], s.raw(32))
		r.NewMember.Kind = Kind(s.u32())
		r.IssuedAt = s.u64()
		r.StateHash = s.hash()
		r.Nonce = s.hash()
		if s.done() != nil {
			return r, ErrInvalid
		}
	case bytes.HasPrefix(body, pqLabel):
		pqSig := bytes.Clone(d.lp(MLDSA65SignatureSize))
		if d.done() != nil || len(pqSig) != MLDSA65SignatureSize {
			return r, ErrInvalid
		}
		r.Version = StateVersionPQ
		r.PQSignature = pqSig
		s := decoder{b: body[len(pqLabel):]}
		r.Account = s.str()
		r.Domain = s.hash()
		r.Parent = s.hash()
		r.NewAuthorityID = s.str()
		r.NewAuthorityPQHash = s.hash()
		copy(r.NewRecoveryEd[:], s.raw(32))
		r.NewRecoveryPQHash = s.hash()
		r.NewMember.ID = s.str()
		copy(r.NewMember.EdPublic[:], s.raw(32))
		copy(r.NewMember.XPublic[:], s.raw(32))
		r.NewMember.MLKemPubHash = s.hash()
		r.NewMember.Kind = Kind(s.u32())
		r.IssuedAt = s.u64()
		r.StateHash = s.hash()
		r.Nonce = s.hash()
		if s.done() != nil {
			return r, ErrInvalid
		}
	default:
		return r, ErrInvalid
	}
	r.Signature = sig
	// Re-encoding must reproduce the transmitted bytes exactly; anything
	// else would let a signature cover different content than the fields.
	again, err := r.SigningBytes()
	if err != nil || !bytes.Equal(again, body) {
		return RecoveryStatement{}, ErrInvalid
	}
	return r, nil
}

func (r RecoveryStatement) VerifyPQ(parent, next State, parentRecoveryPQPub []byte) error {
	b, err := r.SigningBytes()
	if err != nil || len(r.Signature) != 64 {
		return ErrInvalid
	}
	if r.EffectiveVersion() != parent.Core.EffectiveVersion() || r.EffectiveVersion() != next.Core.EffectiveVersion() {
		return ErrUntrusted
	}
	ph, _ := parent.Hash()
	nh, _ := next.Hash()
	if r.Account != parent.Core.Account || r.Domain != parent.Core.Domain || r.Parent != ph || r.NewAuthorityID != next.Core.AuthorityID || r.NewRecoveryEd != next.Core.RecoveryEd || r.NewMember != memberOf(next, next.Core.AuthorityID) || r.IssuedAt != next.Core.IssuedAt || r.StateHash != nh {
		return ErrUntrusted
	}
	if !ed25519.Verify(parent.Core.RecoveryEd[:], b, r.Signature) {
		return ErrUntrusted
	}
	if parent.Core.IsPQ() {
		if r.NewAuthorityPQHash != next.Core.AuthorityPQHash || r.NewRecoveryPQHash != next.Core.RecoveryPQHash {
			return ErrUntrusted
		}
		if len(parentRecoveryPQPub) != MLDSA65PublicKeySize || validateOptionalPQPub(parentRecoveryPQPub, parent.Core.RecoveryPQHash) != nil {
			return ErrUntrusted
		}
		if !VerifyMLDSA65(parentRecoveryPQPub, b, PQRecoveryContext, r.PQSignature) {
			return ErrUntrusted
		}
	}
	return nil
}

func (r RecoveryStatement) Verify(parent, next State) error {
	return r.VerifyPQ(parent, next, parent.RecoveryPQPub)
}
func memberOf(s State, id string) Member {
	m, _ := s.Core.Member(id)
	return m
}

// NewRecovery builds the unsigned recovery state; the new authority signs its
// SigningBytes. The new state removes the old authority client and never
// re-adds it.
func NewRecovery(parent State, newMember Member, members []Member, secret []byte, newRecoveryEd [32]byte, now uint64, hpke HPKESender) (State, error) {
	if newMember.validate() != nil || newMember.Kind != Client || newRecoveryEd == [32]byte{} || len(secret) != 32 {
		return State{}, ErrInvalid
	}
	if slices.ContainsFunc(members, func(m Member) bool { return m.ID == parent.Core.AuthorityID }) {
		return State{}, ErrInvalid
	}
	removed := append(slices.Clone(parent.Core.Removed), parent.Core.AuthorityID)
	sortStrings(removed)
	ph, _ := parent.Hash()
	c := parent.Core
	c.Parent = ph
	c.Epoch++
	c.ContentEpoch++
	c.AuthorityID = newMember.ID
	c.RecoveryEd = newRecoveryEd
	c.IssuedAt = max(now, c.IssuedAt)

	c.Members = slices.Clone(members)
	sortMembers(c.Members)
	c.Removed = removed
	// The statement names newMember; the state must carry exactly that
	// member (same Ed and X keys), or the grant goes to another X key.
	if m, ok := c.Member(newMember.ID); !ok || m != newMember {
		return State{}, ErrInvalid
	}
	s, err := NewStateForCore(c, secret, nil, hpke)
	if err != nil {
		return State{}, err
	}
	if err := recoveryDelta(parent, s); err != nil {
		return State{}, err
	}
	return s, nil
}

// NewRecoveryStatement builds the unsigned statement authorizing exactly next
// (signed) after parent, with a 32-byte nonce read from random. The parent's
// recovery key signs its SigningBytes.
func NewRecoveryStatement(parent, next State, random io.Reader) (RecoveryStatement, error) {
	ph, err := parent.Hash()
	if err != nil {
		return RecoveryStatement{}, err
	}
	h, err := next.Hash()
	if err != nil {
		return RecoveryStatement{}, err
	}
	var nonce Hash
	if _, err := io.ReadFull(random, nonce[:]); err != nil {
		return RecoveryStatement{}, err
	}
	c := next.Core
	r := RecoveryStatement{
		Version:            c.EffectiveVersion(),
		Account:            c.Account,
		Domain:             c.Domain,
		Parent:             ph,
		NewAuthorityID:     c.AuthorityID,
		NewAuthorityPQHash: c.AuthorityPQHash,
		NewRecoveryEd:      c.RecoveryEd,
		NewRecoveryPQHash:  c.RecoveryPQHash,
		NewMember:          memberOf(next, c.AuthorityID),
		IssuedAt:           c.IssuedAt,
		StateHash:          h,
		Nonce:              nonce,
	}
	if _, err := r.SigningBytes(); err != nil {
		return RecoveryStatement{}, err
	}
	return r, nil
}
