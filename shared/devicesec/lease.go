package devicesec

import (
	"bytes"
	"crypto/ed25519"
)

// Lease is an independent certificate for one membership head. Renewal never
// changes the membership chain, grants, or a prepared recovery's parent.
type LeaseCertificate struct {
	Version     uint32 // 0 or StateVersionV3 (3) = classic; StateVersionPQ (4) = dual-signed PQ
	Domain      Hash
	Head        Hash
	IssuedAt    uint64
	NotAfter    uint64
	Signature   []byte
	PQSignature []byte // PQ only (3309 B)
}

func (l LeaseCertificate) EffectiveVersion() uint32 {
	switch l.Version {
	case 0, StateVersionV3:
		return StateVersionV3
	case StateVersionPQ:
		return StateVersionPQ
	default:
		return 0
	}
}

func (l LeaseCertificate) IsPQ() bool { return l.EffectiveVersion() == StateVersionPQ }

// SigningBytes is what the head's authority signs into Signature (and PQSignature for PQ).
func (l LeaseCertificate) SigningBytes() ([]byte, error) {
	ver := l.EffectiveVersion()
	if ver == 0 || l.Domain == (Hash{}) || l.Head == (Hash{}) || l.IssuedAt == 0 || l.NotAfter <= l.IssuedAt || l.NotAfter-l.IssuedAt > MaxLease {
		return nil, ErrInvalid
	}
	prefix := "ra3/lease\x00"
	if ver == StateVersionPQ {
		prefix = "ra-pq/lease\x00"
	}
	e := Encoder{B: []byte(prefix)}
	e.Raw(l.Domain[:])
	e.Raw(l.Head[:])
	e.U64(l.IssuedAt)
	e.U64(l.NotAfter)
	return e.B, nil
}
func (l LeaseCertificate) MarshalBinary() ([]byte, error) {
	b, err := l.SigningBytes()
	if err != nil || len(l.Signature) != 64 {
		return nil, ErrInvalid
	}
	e := Encoder{}
	e.LP(b)
	e.LP(l.Signature)
	if l.IsPQ() {
		if len(l.PQSignature) != MLDSA65SignatureSize {
			return nil, ErrInvalid
		}
		e.LP(l.PQSignature)
		if len(e.B) > 4096 {
			return nil, ErrInvalid
		}
		return e.B, nil
	}
	if len(l.PQSignature) != 0 {
		return nil, ErrInvalid
	}
	return e.B, nil
}
func ParseLease(b []byte) (l LeaseCertificate, err error) {
	if len(b) > 4096 {
		return l, ErrInvalid
	}
	d := decoder{b: b}
	body := d.lp(160)
	l.Signature = bytes.Clone(d.lp(64))
	switch {
	case bytes.HasPrefix(body, []byte("ra3/lease\x00")):
		if len(b) > 256 || len(body) > 128 {
			return l, ErrInvalid
		}
		l.Version = StateVersionV3
		if d.done() != nil {
			return l, ErrInvalid
		}
		body = body[len("ra3/lease\x00"):]
	case bytes.HasPrefix(body, []byte("ra-pq/lease\x00")):
		l.Version = StateVersionPQ
		l.PQSignature = bytes.Clone(d.lp(MLDSA65SignatureSize))
		if d.done() != nil || len(l.PQSignature) != MLDSA65SignatureSize {
			return l, ErrInvalid
		}
		body = body[len("ra-pq/lease\x00"):]
	default:
		return l, ErrInvalid
	}
	r := decoder{b: body}
	l.Domain = r.hash()
	l.Head = r.hash()
	l.IssuedAt = r.u64()
	l.NotAfter = r.u64()
	if r.done() != nil {
		return l, ErrInvalid
	}
	canonical, err := l.MarshalBinary()
	if err != nil || !bytes.Equal(b, canonical) {
		return l, ErrInvalid
	}
	return l, nil
}

// NewLease builds the unsigned lease for head starting at now (never before
// the head was issued); head's authority signs SigningBytes.
func NewLease(head State, now uint64) (LeaseCertificate, error) {
	if _, ok := head.Core.Member(head.Core.AuthorityID); !ok {
		return LeaseCertificate{}, ErrUntrusted
	}
	h, err := head.Hash()
	if err != nil {
		return LeaseCertificate{}, err
	}
	now = max(now, head.Core.IssuedAt)
	l := LeaseCertificate{
		Version:  head.Core.EffectiveVersion(),
		Domain:   head.Core.Domain,
		Head:     h,
		IssuedAt: now,
		NotAfter: addLease(now),
	}
	if _, err := l.SigningBytes(); err != nil {
		return l, err
	}
	return l, nil
}

// VerifyPQ checks l against head using authorityPQPub when head is PQ.
// Classic v3 leases are strictly rejected for PQ heads.
func (l LeaseCertificate) VerifyPQ(head State, authorityPQPub []byte) error {
	h, err := head.Hash()
	if err != nil || h != l.Head || l.Domain != head.Core.Domain || l.IssuedAt < head.Core.IssuedAt {
		return ErrUntrusted
	}
	if l.EffectiveVersion() != head.Core.EffectiveVersion() {
		return ErrUntrusted
	}
	m, ok := head.Core.Member(head.Core.AuthorityID)
	b, err := l.SigningBytes()
	if !ok || err != nil || !ed25519.Verify(m.EdPublic[:], b, l.Signature) {
		return ErrUntrusted
	}
	if head.Core.IsPQ() {
		if len(authorityPQPub) != MLDSA65PublicKeySize || validateOptionalPQPub(authorityPQPub, head.Core.AuthorityPQHash) != nil {
			return ErrUntrusted
		}
		if !VerifyMLDSA65(authorityPQPub, b, PQLeaseContext, l.PQSignature) {
			return ErrUntrusted
		}
	}
	return nil
}

func (l LeaseCertificate) Verify(head State) error {
	return l.VerifyPQ(head, head.AuthorityPQPub)
}

func (l LeaseCertificate) ValidPQ(head State, authorityPQPub []byte, now uint64) error {
	if err := l.VerifyPQ(head, authorityPQPub); err != nil {
		return err
	}
	if l.IssuedAt > now+MaxClockSkew {
		return ErrClock
	}
	if now >= l.NotAfter {
		return ErrStale
	}
	return nil
}

func (l LeaseCertificate) Valid(head State, now uint64) error {
	return l.ValidPQ(head, head.AuthorityPQPub, now)
}
