package devicesec

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"io"
	"slices"
)

type Kind uint32

const (
	Machine Kind = 1
	Client  Kind = 2

	// prevSecretBytes is the exact wire size of SealPrevSecret output:
	// 12-byte AES-GCM nonce + 32-byte secret + 16-byte GCM tag.
	prevSecretBytes = 60
)

func validPrevSecret(b []byte) bool {
	return len(b) == 0 || len(b) == prevSecretBytes
}

type Member struct {
	ID           string
	EdPublic     [32]byte
	XPublic      [32]byte
	Kind         Kind
	MLKemPubHash Hash // zero for v3; required non-zero for StateVersionPQ
}

func NewMember(ed ed25519.PublicKey, x []byte, kind Kind) (m Member, err error) {
	if len(ed) != 32 || len(x) != 32 {
		return m, ErrInvalid
	}
	m.ID = ID(ed)
	copy(m.EdPublic[:], ed)
	copy(m.XPublic[:], x)
	m.Kind = kind
	return m, m.validate()
}

// NewMemberPQ constructs a PQ state member bound to an ML-KEM-768 public key hash.
func NewMemberPQ(ed ed25519.PublicKey, x []byte, mlkemPub []byte, kind Kind) (m Member, err error) {
	m, err = NewMember(ed, x, kind)
	if err != nil {
		return Member{}, err
	}
	h, err := PQPubHashMLKEM768(mlkemPub)
	if err != nil {
		return Member{}, err
	}
	m.MLKemPubHash = h
	return m, nil
}

func ID(ed []byte) string { h := Digest("", ed); return h.String()[:32] }
func (m Member) validate() error {
	if !deviceID(m.ID) || m.ID != ID(m.EdPublic[:]) || (m.Kind != Machine && m.Kind != Client) || m.XPublic == [32]byte{} {
		return ErrInvalid
	}
	return nil
}

func (m Member) validateVersion(ver uint32) error {
	if err := m.validate(); err != nil {
		return err
	}
	if ver == StateVersionPQ {
		if m.MLKemPubHash == (Hash{}) {
			return ErrInvalid
		}
	} else if m.MLKemPubHash != (Hash{}) {
		return ErrInvalid
	}
	return nil
}

type Core struct {
	Version         uint32 // 0 or StateVersionV3 (3) = classic; StateVersionPQ (4) = post-quantum
	Account         string
	Domain          Hash
	AuthorityID     string
	AuthorityPQHash Hash // PQ only
	RecoveryEd      [32]byte
	RecoveryPQHash  Hash // PQ only
	Parent          Hash
	Epoch           uint64
	ContentEpoch    uint64
	IssuedAt        uint64
	ContentCommit   Hash // PQ only: HMAC-SHA256(secret, "ra-pq/content-commit\x00" || coreBodyHash)

	Members []Member
	Removed []string
}

// EffectiveVersion returns the canonical state version (StateVersionV3 when unset/3,
// StateVersionPQ when 4, or 0 if invalid).
func (c Core) EffectiveVersion() uint32 {
	switch c.Version {
	case 0, StateVersionV3:
		return StateVersionV3
	case StateVersionPQ:
		return StateVersionPQ
	default:
		return 0
	}
}

// IsPQ reports whether this core uses the post-quantum state format.
func (c Core) IsPQ() bool { return c.EffectiveVersion() == StateVersionPQ }

func (c Core) Member(id string) (Member, bool) {
	i, ok := slices.BinarySearchFunc(c.Members, id, func(m Member, id string) int {
		if m.ID < id {
			return -1
		}
		if m.ID > id {
			return 1
		}
		return 0
	})
	if !ok {
		return Member{}, false
	}
	return c.Members[i], true
}
func (c Core) validate() error {
	ver := c.EffectiveVersion()
	if ver == 0 {
		return ErrInvalid
	}
	if !deviceID(c.Account) || c.Domain == (Hash{}) || !deviceID(c.AuthorityID) || c.RecoveryEd == [32]byte{} || c.Epoch == 0 || c.ContentEpoch == 0 || c.ContentEpoch > c.Epoch || c.IssuedAt == 0 || len(c.Members) == 0 || len(c.Members) > MaxMembers || len(c.Removed) > MaxMembers {
		return ErrInvalid
	}
	if ver == StateVersionPQ {
		if c.AuthorityPQHash == (Hash{}) || c.RecoveryPQHash == (Hash{}) || c.ContentCommit == (Hash{}) {
			return ErrInvalid
		}
	} else {
		if c.AuthorityPQHash != (Hash{}) || c.RecoveryPQHash != (Hash{}) || c.ContentCommit != (Hash{}) {
			return ErrInvalid
		}
	}
	for i, m := range c.Members {
		if m.validateVersion(ver) != nil || i > 0 && c.Members[i-1].ID >= m.ID {
			return ErrInvalid
		}
	}
	a, ok := c.Member(c.AuthorityID)
	if !ok || a.Kind != Client {
		return ErrInvalid
	}
	for i, id := range c.Removed {
		if !deviceID(id) || i > 0 && c.Removed[i-1] >= id {
			return ErrInvalid
		}
		if _, ok := c.Member(id); ok {
			return ErrInvalid
		}
		if id == c.AuthorityID {
			return ErrInvalid
		}
	}
	if c.Epoch == 1 && (c.Parent != (Hash{}) || len(c.Members) != 1 || len(c.Removed) != 0 || c.ContentEpoch != 1) || c.Epoch > 1 && c.Parent == (Hash{}) {
		return ErrInvalid
	}
	return nil
}

func (c Core) marshalPQBody() ([]byte, error) {
	if c.EffectiveVersion() != StateVersionPQ {
		return nil, ErrInvalid
	}
	if !deviceID(c.Account) || c.Domain == (Hash{}) || !deviceID(c.AuthorityID) || c.AuthorityPQHash == (Hash{}) || c.RecoveryEd == [32]byte{} || c.RecoveryPQHash == (Hash{}) || c.Epoch == 0 || c.ContentEpoch == 0 || c.ContentEpoch > c.Epoch || c.IssuedAt == 0 || len(c.Members) == 0 || len(c.Members) > MaxMembers || len(c.Removed) > MaxMembers {
		return nil, ErrInvalid
	}
	for i, m := range c.Members {
		if m.validateVersion(StateVersionPQ) != nil || i > 0 && c.Members[i-1].ID >= m.ID {
			return nil, ErrInvalid
		}
	}
	a, ok := c.Member(c.AuthorityID)
	if !ok || a.Kind != Client {
		return nil, ErrInvalid
	}
	for i, id := range c.Removed {
		if !deviceID(id) || i > 0 && c.Removed[i-1] >= id {
			return nil, ErrInvalid
		}
		if _, ok := c.Member(id); ok || id == c.AuthorityID {
			return nil, ErrInvalid
		}
	}
	if c.Epoch == 1 && (c.Parent != (Hash{}) || len(c.Members) != 1 || len(c.Removed) != 0 || c.ContentEpoch != 1) || c.Epoch > 1 && c.Parent == (Hash{}) {
		return nil, ErrInvalid
	}
	e := Encoder{}
	e.U32(StateVersionPQ)
	e.Str(c.Account)
	e.Raw(c.Domain[:])
	e.U64(c.Epoch)
	e.Raw(c.Parent[:])
	e.U64(c.ContentEpoch)
	e.U64(c.IssuedAt)
	e.Str(c.AuthorityID)
	e.Raw(c.AuthorityPQHash[:])
	e.Raw(c.RecoveryEd[:])
	e.Raw(c.RecoveryPQHash[:])
	e.U32(uint32(len(c.Members)))
	for _, m := range c.Members {
		e.Str(m.ID)
		e.U32(uint32(m.Kind))
		e.Raw(m.EdPublic[:])
		e.Raw(m.XPublic[:])
		e.Raw(m.MLKemPubHash[:])
	}
	e.U32(uint32(len(c.Removed)))
	for _, id := range c.Removed {
		e.Str(id)
	}
	return e.B, nil
}

// BodyHash returns the PQ core body hash ("ra-pq/core-body\x00" || CoreBodyBytes),
// used as input to ComputeContentCommit before ContentCommit is populated.
func (c Core) BodyHash() (Hash, error) {
	b, err := c.marshalPQBody()
	if err != nil {
		return Hash{}, err
	}
	return Digest("ra-pq/core-body\x00", b), nil
}

func (c Core) MarshalBinary() ([]byte, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	if c.IsPQ() {
		body, err := c.marshalPQBody()
		if err != nil {
			return nil, err
		}
		out := make([]byte, len(body)+32)
		copy(out, body)
		copy(out[len(body):], c.ContentCommit[:])
		return out, nil
	}
	e := Encoder{}
	e.U32(StateVersionV3)
	e.Str(c.Account)
	e.Raw(c.Domain[:])
	e.Str(c.AuthorityID)
	e.Raw(c.RecoveryEd[:])
	e.Raw(c.Parent[:])
	e.U64(c.Epoch)
	e.U64(c.ContentEpoch)
	e.U64(c.IssuedAt)

	e.U32(uint32(len(c.Members)))
	for _, m := range c.Members {
		e.Str(m.ID)
		e.Raw(m.EdPublic[:])
		e.Raw(m.XPublic[:])
		e.U32(uint32(m.Kind))
	}
	e.U32(uint32(len(c.Removed)))
	for _, id := range c.Removed {
		e.Str(id)
	}
	return e.B, nil
}
func ParseCore(b []byte) (c Core, err error) {
	if len(b) > MaxStateBytes {
		return c, ErrInvalid
	}
	d := decoder{b: b}
	ver := d.u32()
	switch ver {
	case StateVersionV3:
		c.Version = StateVersionV3
		c.Account = d.str()
		c.Domain = d.hash()
		c.AuthorityID = d.str()
		copy(c.RecoveryEd[:], d.raw(32))
		c.Parent = d.hash()
		c.Epoch = d.u64()
		c.ContentEpoch = d.u64()
		c.IssuedAt = d.u64()

		n := d.u32()
		if n > MaxMembers {
			return c, ErrInvalid
		}
		for range n {
			m := Member{ID: d.str()}
			copy(m.EdPublic[:], d.raw(32))
			copy(m.XPublic[:], d.raw(32))
			m.Kind = Kind(d.u32())
			c.Members = append(c.Members, m)
		}
		n = d.u32()
		if n > MaxMembers {
			return c, ErrInvalid
		}
		for range n {
			c.Removed = append(c.Removed, d.str())
		}
		if d.done() != nil {
			return c, ErrInvalid
		}
		return c, c.validate()
	case StateVersionPQ:
		c.Version = StateVersionPQ
		c.Account = d.str()
		c.Domain = d.hash()
		c.Epoch = d.u64()
		c.Parent = d.hash()
		c.ContentEpoch = d.u64()
		c.IssuedAt = d.u64()
		c.AuthorityID = d.str()
		c.AuthorityPQHash = d.hash()
		copy(c.RecoveryEd[:], d.raw(32))
		c.RecoveryPQHash = d.hash()
		n := d.u32()
		if n > MaxMembers {
			return c, ErrInvalid
		}
		for range n {
			m := Member{ID: d.str()}
			m.Kind = Kind(d.u32())
			copy(m.EdPublic[:], d.raw(32))
			copy(m.XPublic[:], d.raw(32))
			m.MLKemPubHash = d.hash()
			c.Members = append(c.Members, m)
		}
		n = d.u32()
		if n > MaxMembers {
			return c, ErrInvalid
		}
		for range n {
			c.Removed = append(c.Removed, d.str())
		}
		c.ContentCommit = d.hash()
		if d.done() != nil {
			return c, ErrInvalid
		}
		return c, c.validate()
	default:
		return c, ErrInvalid
	}
}

type Grant struct {
	Recipient string
	Enc       [32]byte // v3 X25519 enc
	PQEnc     []byte   // PQ 1120-byte MLKEM768-X25519 enc
	Cipher    []byte
}
type State struct {
	Core           Core
	Grants         []Grant
	PrevSecret     []byte
	Signature      []byte
	PQSignature    []byte // PQ only (3309 B)
	AuthorityPQPub []byte // PQ optional wire attachment (0 or 1952 B)
	RecoveryPQPub  []byte // PQ optional wire attachment (0 or 1952 B)
}

func (s State) coreHash() (Hash, error) {
	return s.Core.Hash()
}
func (s State) grantBytes() ([]byte, error) {
	if s.Core.IsPQ() {
		if len(s.Grants) > len(s.Core.Members) {
			return nil, ErrInvalid
		}
		e := Encoder{}
		e.U32(uint32(len(s.Grants)))
		for i, g := range s.Grants {
			if i > 0 && s.Grants[i-1].Recipient >= g.Recipient {
				return nil, ErrInvalid
			}
			if _, ok := s.Core.Member(g.Recipient); !ok || g.Enc != [32]byte{} || len(g.PQEnc) != MLKEM768HybridEncSize || len(g.Cipher) != 48 {
				return nil, ErrInvalid
			}
			e.Str(g.Recipient)
			e.U8(GrantAlgMLKEM768X25519)
			e.LP(g.PQEnc)
			e.LP(g.Cipher)
		}
		return e.B, nil
	}
	if len(s.Grants) != len(s.Core.Members) {
		return nil, ErrInvalid
	}
	e := Encoder{}
	e.U32(uint32(len(s.Grants)))
	for i, g := range s.Grants {
		if g.Recipient != s.Core.Members[i].ID || len(g.Cipher) != 48 || g.Enc == [32]byte{} || len(g.PQEnc) != 0 {
			return nil, ErrInvalid
		}
		e.Str(g.Recipient)
		e.LP(g.Enc[:])
		e.LP(g.Cipher)
	}
	return e.B, nil
}
func (s State) Hash() (Hash, error) {
	ch, err := s.coreHash()
	if err != nil {
		return Hash{}, err
	}
	if !validPrevSecret(s.PrevSecret) {
		return Hash{}, ErrInvalid
	}
	p := Encoder{}
	p.LP(s.PrevSecret)
	if s.Core.IsPQ() {
		return Digest("ra-pq/state\x00", ch[:], p.B), nil
	}
	g, err := s.grantBytes()
	if err != nil {
		return Hash{}, err
	}
	return Digest("ra3/state\x00", ch[:], g, p.B), nil
}

// SigningBytes is what the authority signs into Signature: the parent's
// authority for a normal transition, the sole member for genesis, and the new
// authority for a recovery.
func (s State) SigningBytes() ([]byte, error) {
	h, err := s.Hash()
	if err != nil {
		return nil, err
	}
	if s.Core.IsPQ() {
		e := Encoder{B: []byte("ra-pq/state-sig\x00")}
		e.Raw(h[:])
		return e.B, nil
	}
	e := Encoder{B: []byte("ra3/state-sig\x00")}
	e.Str(s.Core.Account)
	e.Raw(s.Core.Domain[:])
	e.Raw(s.Core.Parent[:])
	e.U64(s.Core.Epoch)
	e.U64(s.Core.ContentEpoch)
	e.U64(s.Core.IssuedAt)

	e.Str(s.Core.AuthorityID)
	e.Raw(s.Core.RecoveryEd[:])
	e.Raw(h[:])
	return e.B, nil
}
func (s State) MarshalBinary() ([]byte, error) {
	c, err := s.Core.MarshalBinary()
	if err != nil {
		return nil, err
	}
	g, err := s.grantBytes()
	if err != nil || !validPrevSecret(s.PrevSecret) || len(s.Signature) != 64 {
		return nil, ErrInvalid
	}
	if s.Core.IsPQ() {
		if len(s.PQSignature) != MLDSA65SignatureSize {
			return nil, ErrInvalid
		}
		if err := validateOptionalPQPub(s.AuthorityPQPub, s.Core.AuthorityPQHash); err != nil {
			return nil, err
		}
		if err := validateOptionalPQPub(s.RecoveryPQPub, s.Core.RecoveryPQHash); err != nil {
			return nil, err
		}
		e := Encoder{}
		e.LP(c)
		e.LP(s.PrevSecret)
		e.Raw(g)
		e.LP(s.Signature)
		e.LP(s.PQSignature)
		e.LP(s.AuthorityPQPub)
		e.LP(s.RecoveryPQPub)
		if len(e.B) > MaxStateBytes {
			return nil, ErrCapacity
		}
		return e.B, nil
	}
	if len(s.PQSignature) != 0 || len(s.AuthorityPQPub) != 0 || len(s.RecoveryPQPub) != 0 {
		return nil, ErrInvalid
	}
	e := Encoder{}
	e.LP(c)
	e.Raw(g)
	e.LP(s.PrevSecret)
	e.LP(s.Signature)
	if len(e.B) > MaxStateBytes {
		return nil, ErrCapacity
	}
	return e.B, nil
}
func ParseState(b []byte) (s State, err error) {
	if len(b) > MaxStateBytes {
		return s, ErrInvalid
	}
	d := decoder{b: b}
	s.Core, err = ParseCore(d.lp(MaxStateBytes))
	if err != nil {
		return s, err
	}
	if s.Core.IsPQ() {
		s.PrevSecret = bytes.Clone(d.lp(prevSecretBytes))
		n := d.u32()
		if n > MaxMembers {
			return s, ErrInvalid
		}
		for range n {
			g := Grant{Recipient: d.str()}
			alg := d.u8()
			if alg != GrantAlgMLKEM768X25519 {
				return s, ErrInvalid
			}
			enc := d.lp(MLKEM768HybridEncSize)
			if len(enc) != MLKEM768HybridEncSize {
				return s, ErrInvalid
			}
			g.PQEnc = bytes.Clone(enc)
			g.Cipher = bytes.Clone(d.lp(48))
			s.Grants = append(s.Grants, g)
		}
		s.Signature = bytes.Clone(d.lp(64))
		s.PQSignature = bytes.Clone(d.lp(MLDSA65SignatureSize))
		s.AuthorityPQPub = bytes.Clone(d.lp(MLDSA65PublicKeySize))
		s.RecoveryPQPub = bytes.Clone(d.lp(MLDSA65PublicKeySize))
		if d.done() != nil || !validPrevSecret(s.PrevSecret) || len(s.Signature) != 64 || len(s.PQSignature) != MLDSA65SignatureSize {
			return s, ErrInvalid
		}
		if err := validateOptionalPQPub(s.AuthorityPQPub, s.Core.AuthorityPQHash); err != nil {
			return s, err
		}
		if err := validateOptionalPQPub(s.RecoveryPQPub, s.Core.RecoveryPQHash); err != nil {
			return s, err
		}
	} else {
		n := d.u32()
		if n > MaxMembers {
			return s, ErrInvalid
		}
		for range n {
			g := Grant{Recipient: d.str()}
			enc := d.lp(32)
			if len(enc) != 32 {
				return s, ErrInvalid
			}
			copy(g.Enc[:], enc)
			g.Cipher = bytes.Clone(d.lp(48))
			s.Grants = append(s.Grants, g)
		}
		s.PrevSecret = bytes.Clone(d.lp(prevSecretBytes))
		s.Signature = bytes.Clone(d.lp(64))
		if d.done() != nil || !validPrevSecret(s.PrevSecret) || len(s.Signature) != 64 {
			return s, ErrInvalid
		}
	}
	if _, err = s.Hash(); err != nil {
		return s, err
	}
	canonical, err := s.MarshalBinary()
	if err != nil || !bytes.Equal(canonical, b) {
		return s, ErrInvalid
	}
	return s, nil
}

type Pin struct {
	Account string
	Domain  Hash
	Genesis Hash
}

func (s State) Pin() (Pin, error) {
	if s.Core.Epoch != 1 {
		return Pin{}, ErrInvalid
	}
	h, err := s.Hash()
	if err != nil {
		return Pin{}, err
	}
	return Pin{s.Core.Account, s.Core.Domain, h}, nil
}
func (p Pin) Verify(s State) error {
	if s.Core.Account != p.Account || s.Core.Domain != p.Domain || p.Genesis == (Hash{}) {
		return ErrUntrusted
	}
	if s.Core.Epoch == 1 {
		h, _ := s.Hash()
		if h != p.Genesis {
			return ErrUntrusted
		}
	}
	return nil
}
func (p Pin) VerifyGenesis(s State) error {
	if p.Verify(s) != nil || s.Core.Epoch != 1 {
		return ErrUntrusted
	}
	m, ok := s.Core.Member(s.Core.AuthorityID)
	if !ok || m.Kind != Client || len(s.Core.Members) != 1 || s.Core.Members[0].ID != m.ID {
		return ErrUntrusted
	}
	b, err := s.SigningBytes()
	if err != nil || !ed25519.Verify(m.EdPublic[:], b, s.Signature) {
		return ErrUntrusted
	}
	if s.Core.IsPQ() {
		if len(s.AuthorityPQPub) != MLDSA65PublicKeySize || len(s.RecoveryPQPub) != MLDSA65PublicKeySize {
			return ErrUntrusted
		}
		if validateOptionalPQPub(s.AuthorityPQPub, s.Core.AuthorityPQHash) != nil ||
			validateOptionalPQPub(s.RecoveryPQPub, s.Core.RecoveryPQHash) != nil {
			return ErrUntrusted
		}
		sh, err := s.Hash()
		if err != nil || !VerifyMLDSA65(s.AuthorityPQPub, sh[:], "ra-pq/state-sig", s.PQSignature) {
			return ErrUntrusted
		}
	}
	return nil
}

// VerifyTransition checks the signed transition from parent to next. A recovery
// transition also needs a RecoveryStatement signed by the parent's recovery key.
// For PQ transitions where parent does not carry inline PQ public-key attachments,
// callers should use VerifyTransitionWithPQ with ChainPQKeys tracked from genesis.
func VerifyTransition(parent, next State, recovery *RecoveryStatement) error {
	var keys ChainPQKeys
	if parent.Core.IsPQ() {
		if err := keys.Advance(parent); err != nil {
			return ErrUntrusted
		}
	}
	return VerifyTransitionWithPQ(parent, next, recovery, &keys)
}

// VerifyTransitionWithPQ checks the signed transition from parent to next using
// inherited PQ public keys from keys, and advances keys on success.
func VerifyTransitionWithPQ(parent, next State, recovery *RecoveryStatement, keys *ChainPQKeys) error {
	ph, _ := parent.Hash()
	if next.Core.Parent != ph || next.Core.Epoch != parent.Core.Epoch+1 || next.Core.Account != parent.Core.Account || next.Core.Domain != parent.Core.Domain {
		return ErrStale
	}
	if next.Core.IssuedAt < parent.Core.IssuedAt {
		return ErrInvalid
	}
	pVer := parent.Core.EffectiveVersion()
	nVer := next.Core.EffectiveVersion()
	if pVer == 0 || nVer == 0 || nVer < pVer {
		// Monotonic ratchet: 4 -> 3 downgrade is strictly forbidden.
		return ErrInvalid
	}
	authority, ok := next.Core.Member(next.Core.AuthorityID)
	if !ok || authority.Kind != Client {
		return ErrInvalid
	}

	// Dedicated 3 -> 4 PQ upgrade transition branch.
	if pVer == StateVersionV3 && nVer == StateVersionPQ {
		if recovery != nil {
			return ErrInvalid
		}
		if next.Core.AuthorityID != parent.Core.AuthorityID || !slices.Equal(next.Core.Removed, parent.Core.Removed) {
			return ErrInvalid
		}
		if next.Core.ContentEpoch != parent.Core.ContentEpoch+1 || len(next.PrevSecret) != prevSecretBytes {
			return ErrInvalid
		}
		if next.Core.RecoveryEd == parent.Core.RecoveryEd {
			return ErrInvalid
		}
		if len(next.Core.Members) != len(parent.Core.Members) {
			return ErrInvalid
		}
		for i, pm := range parent.Core.Members {
			nm := next.Core.Members[i]
			if nm.ID != pm.ID || nm.Kind != pm.Kind || nm.EdPublic != pm.EdPublic || nm.XPublic != pm.XPublic || nm.MLKemPubHash == (Hash{}) {
				return ErrInvalid
			}
		}
		if len(next.AuthorityPQPub) != MLDSA65PublicKeySize || len(next.RecoveryPQPub) != MLDSA65PublicKeySize {
			return ErrInvalid
		}
		if validateOptionalPQPub(next.AuthorityPQPub, next.Core.AuthorityPQHash) != nil ||
			validateOptionalPQPub(next.RecoveryPQPub, next.Core.RecoveryPQHash) != nil {
			return ErrInvalid
		}
		oldAuthority, ok := parent.Core.Member(parent.Core.AuthorityID)
		sigBytes, err := next.SigningBytes()
		nh, herr := next.Hash()
		if !ok || err != nil || herr != nil || !ed25519.Verify(oldAuthority.EdPublic[:], sigBytes, next.Signature) {
			return ErrUntrusted
		}
		if !VerifyMLDSA65(next.AuthorityPQPub, nh[:], "ra-pq/state-sig", next.PQSignature) {
			return ErrUntrusted
		}
		if keys != nil {
			return keys.Advance(next)
		}
		return nil
	}

	// 4 -> 4 PQ transition checks.
	if pVer == StateVersionPQ && nVer == StateVersionPQ {
		if keys == nil || len(keys.AuthorityPQPub) != MLDSA65PublicKeySize || len(keys.RecoveryPQPub) != MLDSA65PublicKeySize {
			return ErrUntrusted
		}
		if validateOptionalPQPub(keys.AuthorityPQPub, parent.Core.AuthorityPQHash) != nil ||
			validateOptionalPQPub(keys.RecoveryPQPub, parent.Core.RecoveryPQHash) != nil {
			return ErrUntrusted
		}
		// Any change in AuthorityPQHash or RecoveryPQHash MUST attach the new 1952 B PQ pubkey.
		if next.Core.AuthorityPQHash != parent.Core.AuthorityPQHash && len(next.AuthorityPQPub) != MLDSA65PublicKeySize {
			return ErrInvalid
		}
		if next.Core.RecoveryPQHash != parent.Core.RecoveryPQHash && len(next.RecoveryPQPub) != MLDSA65PublicKeySize {
			return ErrInvalid
		}
		if recovery != nil {
			if err := recovery.VerifyPQ(parent, next, keys.RecoveryPQPub); err != nil {
				return err
			}
			if next.Core.ContentEpoch != parent.Core.ContentEpoch+1 || len(next.PrevSecret) != 0 {
				return ErrInvalid
			}
			if _, removed := next.Core.Member(parent.Core.AuthorityID); removed {
				return ErrInvalid
			}
			if !slices.Contains(next.Core.Removed, parent.Core.AuthorityID) {
				return ErrInvalid
			}
			if len(next.AuthorityPQPub) != MLDSA65PublicKeySize {
				return ErrInvalid
			}
			b, err := next.SigningBytes()
			nh, herr := next.Hash()
			if err != nil || herr != nil || !ed25519.Verify(authority.EdPublic[:], b, next.Signature) {
				return ErrUntrusted
			}
			if !VerifyMLDSA65(next.AuthorityPQPub, nh[:], "ra-pq/state-sig", next.PQSignature) {
				return ErrUntrusted
			}
			if err := recoveryDelta(parent, next); err != nil {
				return err
			}
			return keys.Advance(next)
		}
		if next.Core.AuthorityID != parent.Core.AuthorityID {
			// A handoff replaces the authority's ML-DSA key as well as the recovery keys.
			if next.Core.ContentEpoch != parent.Core.ContentEpoch+1 || len(next.PrevSecret) != prevSecretBytes || next.Core.RecoveryEd == parent.Core.RecoveryEd || next.Core.RecoveryPQHash == parent.Core.RecoveryPQHash || next.Core.AuthorityPQHash == parent.Core.AuthorityPQHash {
				return ErrInvalid
			}
			if _, retained := next.Core.Member(parent.Core.AuthorityID); retained {
				return ErrInvalid
			}
			if err := handoffDelta(parent, next); err != nil {
				return err
			}
		}
		oldAuthority, ok := parent.Core.Member(parent.Core.AuthorityID)
		sigBytes, err := next.SigningBytes()
		nh, herr := next.Hash()
		if !ok || err != nil || herr != nil || !ed25519.Verify(oldAuthority.EdPublic[:], sigBytes, next.Signature) {
			return ErrUntrusted
		}
		if !VerifyMLDSA65(keys.AuthorityPQPub, nh[:], "ra-pq/state-sig", next.PQSignature) {
			return ErrUntrusted
		}
		switch {
		case next.Core.ContentEpoch == parent.Core.ContentEpoch:
			if next.Core.RecoveryEd == parent.Core.RecoveryEd || next.Core.RecoveryPQHash == parent.Core.RecoveryPQHash || !slices.Equal(next.Core.Removed, parent.Core.Removed) || !sameMembers(next.Core.Members, parent.Core.Members) || len(next.PrevSecret) != 0 {
				return ErrInvalid
			}
		case next.Core.ContentEpoch == parent.Core.ContentEpoch+1:
			if len(next.PrevSecret) != prevSecretBytes {
				return ErrInvalid
			}
			if err := membershipDelta(parent, next); err != nil && next.Core.AuthorityID == parent.Core.AuthorityID {
				return err
			}
		default:
			return ErrInvalid
		}
		return keys.Advance(next)
	}

	// Classic 3 -> 3 transition.
	if recovery != nil {
		if err := recovery.Verify(parent, next); err != nil {
			return err
		}
		if next.Core.ContentEpoch != parent.Core.ContentEpoch+1 || len(next.PrevSecret) != 0 {
			return ErrInvalid
		}
		if _, removed := next.Core.Member(parent.Core.AuthorityID); removed {
			return ErrInvalid
		}
		if !slices.Contains(next.Core.Removed, parent.Core.AuthorityID) {
			return ErrInvalid
		}
	} else {
		if next.Core.AuthorityID != parent.Core.AuthorityID {
			if next.Core.ContentEpoch != parent.Core.ContentEpoch+1 || len(next.PrevSecret) != prevSecretBytes || next.Core.RecoveryEd == parent.Core.RecoveryEd {
				return ErrInvalid
			}
			if _, retained := next.Core.Member(parent.Core.AuthorityID); retained {
				return ErrInvalid
			}
			if err := handoffDelta(parent, next); err != nil {
				return err
			}
		}
		oldAuthority, ok := parent.Core.Member(parent.Core.AuthorityID)
		sigBytes, err := next.SigningBytes()
		if !ok || err != nil || !ed25519.Verify(oldAuthority.EdPublic[:], sigBytes, next.Signature) {
			return ErrUntrusted
		}
		switch {
		case next.Core.ContentEpoch == parent.Core.ContentEpoch:
			if next.Core.RecoveryEd == parent.Core.RecoveryEd || !slices.Equal(next.Core.Removed, parent.Core.Removed) || !sameMembers(next.Core.Members, parent.Core.Members) || len(next.PrevSecret) != 0 {
				return ErrInvalid
			}
		case next.Core.ContentEpoch == parent.Core.ContentEpoch+1:
			if len(next.PrevSecret) != prevSecretBytes {
				return ErrInvalid
			}
			if err := membershipDelta(parent, next); err != nil && next.Core.AuthorityID == parent.Core.AuthorityID {
				return err
			}
		default:
			return ErrInvalid
		}
		return nil
	}
	b, err := next.SigningBytes()
	if err != nil || !ed25519.Verify(authority.EdPublic[:], b, next.Signature) {
		return ErrUntrusted
	}
	if !slices.Contains(next.Core.Removed, parent.Core.AuthorityID) {
		return ErrInvalid
	}
	return recoveryDelta(parent, next)
}
func sameMembers(a, b []Member) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
func recoveryDelta(parent, next State) error {
	removed := slices.Clone(parent.Core.Removed)
	removed = append(removed, parent.Core.AuthorityID)
	sortStrings(removed)
	if !slices.Equal(removed, next.Core.Removed) {
		return ErrInvalid
	}
	for _, m := range parent.Core.Members {
		if m.ID == parent.Core.AuthorityID {
			continue
		}
		nm, ok := next.Core.Member(m.ID)
		if !ok || nm != m {
			return ErrInvalid
		}
	}
	for _, m := range next.Core.Members {
		if m.ID == next.Core.AuthorityID {
			continue
		}
		if _, ok := parent.Core.Member(m.ID); !ok {
			return ErrInvalid
		}
	}
	return nil
}

func membershipDelta(parent, next State) error {
	newlyRemoved := []string{}
	added := 0
	rotated := 0
	for _, m := range parent.Core.Members {
		nm, ok := next.Core.Member(m.ID)
		if !ok {
			newlyRemoved = append(newlyRemoved, m.ID)
		} else if nm.EdPublic != m.EdPublic || nm.Kind != m.Kind {
			return ErrInvalid
		} else if nm.XPublic != m.XPublic || nm.MLKemPubHash != m.MLKemPubHash {
			rotated++
		}
	}
	for _, m := range next.Core.Members {
		if _, ok := parent.Core.Member(m.ID); !ok {
			if slices.Contains(parent.Core.Removed, m.ID) {
				return ErrInvalid // a removed ID can never be re-added
			}
			added++
		}
	}
	// Removed is the accumulated, sorted tombstone set, not just this
	// transition's removals.
	wantRemoved := append(slices.Clone(parent.Core.Removed), newlyRemoved...)
	sortStrings(wantRemoved)
	if !slices.Equal(wantRemoved, next.Core.Removed) {
		return ErrInvalid
	}
	if added > 1 || rotated > 1 || added > 0 && len(newlyRemoved) > 0 || rotated > 0 && (added > 0 || len(newlyRemoved) > 0) || added == 0 && len(newlyRemoved) == 0 && rotated == 0 {
		return ErrInvalid
	}
	return nil
}

func grantContext(c Core, ch Hash, id string) []byte {
	e := Encoder{}
	e.Str(c.Account)
	e.Raw(c.Domain[:])
	e.U64(c.ContentEpoch)
	e.Raw(ch[:])
	e.Str(id)
	return e.B
}

// HPKESender seals a content grant to a member's X25519 key with RFC 9180
// base mode, suite DHKEM(X25519, HKDF-SHA256), HKDF-SHA256, AES-256-GCM. The
// caller provides it; this package carries no KEM or HPKE implementation.
type HPKESender interface {
	// Seal returns the 32-byte encapsulated key and the ciphertext.
	Seal(recipient, info, aad, plaintext []byte) (enc, ciphertext []byte, err error)
}

// HPKERecipient opens grants with the X25519 private key whose public key is
// Public, in the same suite as HPKESender.
type HPKERecipient interface {
	Public() []byte
	Open(enc, info, aad, ciphertext []byte) ([]byte, error)
}

// NewGenesis builds the unsigned first state; member signs SigningBytes.
func NewGenesis(account string, domain Hash, member Member, recoveryEd [32]byte, secret []byte, now uint64, hpke HPKESender) (State, error) {
	if member.validate() != nil || member.Kind != Client || len(secret) != 32 || recoveryEd == [32]byte{} {
		return State{}, ErrInvalid
	}
	c := Core{Account: account, Domain: domain, AuthorityID: member.ID, RecoveryEd: recoveryEd, Epoch: 1, ContentEpoch: 1, IssuedAt: now, Members: []Member{member}}
	return NewStateForCore(c, secret, nil, hpke)
}

// NewState builds the unsigned next state with a new content epoch;
// prevSecret is SealPrevSecret's output or empty.
func NewState(parent State, members []Member, removed []string, secret, prevSecret []byte, now uint64, hpke HPKESender) (State, error) {
	if len(secret) != 32 {
		return State{}, ErrInvalid
	}
	ph, _ := parent.Hash()
	c := parent.Core
	c.Parent = ph
	c.Epoch++
	c.ContentEpoch++
	c.IssuedAt = max(now, c.IssuedAt)

	c.Members = slices.Clone(members)
	sortMembers(c.Members)
	c.Removed = removed
	if !validPrevSecret(prevSecret) {
		return State{}, ErrInvalid
	}
	return NewStateForCore(c, secret, prevSecret, hpke)
}

// NewRecoveryKeyRotation builds the unsigned state that changes only the
// emergency authority credential.
func NewRecoveryKeyRotation(parent State, secret []byte, recoveryEd [32]byte, now uint64, hpke HPKESender) (State, error) {
	if len(secret) != 32 || recoveryEd == [32]byte{} || recoveryEd == parent.Core.RecoveryEd {
		return State{}, ErrInvalid
	}
	ph, _ := parent.Hash()
	c := parent.Core
	c.Parent = ph
	c.Epoch++
	c.IssuedAt = max(now, c.IssuedAt)
	c.RecoveryEd = recoveryEd
	return NewStateForCore(c, secret, nil, hpke)
}

func grantInfoAAD(c Core, ch Hash, id string) (info, aad []byte) {
	ctx := grantContext(c, ch, id)
	info = append([]byte("ra3/grant-info\x00"), ctx...)
	aad = append([]byte("ra3/grant-aad\x00"), ctx...)
	return info, aad
}

// CoreHash returns the canonical hash of c.
func (c Core) Hash() (Hash, error) {
	b, err := c.MarshalBinary()
	if err != nil {
		return Hash{}, err
	}
	if c.IsPQ() {
		return Digest("ra-pq/core\x00", b), nil
	}
	return Digest("ra3/core\x00", b), nil
}

// BuildGrantWithDH seals secret to member using an externalized KEM output (enc, dh).
func BuildGrantWithDH(c Core, ch Hash, m Member, enc [32]byte, dh, secret []byte) (Grant, error) {
	if len(secret) != 32 || m.validate() != nil {
		return Grant{}, ErrInvalid
	}
	info, aad := grantInfoAAD(c, ch, m.ID)
	ct, err := HPKESealWithDH(m.XPublic[:], enc[:], dh, info, aad, secret)
	if err != nil {
		return Grant{}, err
	}
	return Grant{Recipient: m.ID, Enc: enc, Cipher: ct}, nil
}

// NewStateForCoreWithDH builds an unsigned State by sealing secret to each member
// with precomputed (enc, dh) KEM outputs indexed by member.ID or in c.Members order.
func NewStateForCoreWithDH(c Core, secret, prevSecret []byte, kemByMember map[string]struct{ Enc, DH [32]byte }) (State, error) {
	if !validPrevSecret(prevSecret) {
		return State{}, ErrInvalid
	}
	s := State{Core: c, PrevSecret: bytes.Clone(prevSecret)}
	if err := c.validate(); err != nil {
		return State{}, err
	}
	ch, _ := s.coreHash()
	for _, m := range c.Members {
		k, ok := kemByMember[m.ID]
		if !ok {
			return State{}, ErrInvalid
		}
		g, err := BuildGrantWithDH(c, ch, m, k.Enc, k.DH[:], secret)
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

// GrantChallenge returns the encapsulated ephemeral public key (enc) and member
// record needed to compute dh = X25519(device_x, enc) externally for OpenGrantWithDH.
func (p Pin) GrantChallenge(s State, id string) (enc [32]byte, m Member, err error) {
	if s.Core.IsPQ() {
		return enc, m, ErrUntrusted
	}
	if err := p.Verify(s); err != nil {
		return enc, m, err
	}
	m, ok := s.Core.Member(id)
	if !ok {
		return enc, m, ErrUntrusted
	}
	for _, g := range s.Grants {
		if g.Recipient == id {
			return g.Enc, m, nil
		}
	}
	return enc, m, ErrInvalid
}

// OpenGrantWithDH opens id's content grant in s using an externalized KEM shared
// secret dh = X25519(recipient_priv, g.Enc).
func (p Pin) OpenGrantWithDH(s State, id string, dh []byte) ([]byte, error) {
	if s.Core.IsPQ() {
		return nil, ErrUntrusted
	}
	if err := p.Verify(s); err != nil {
		return nil, err
	}
	m, ok := s.Core.Member(id)
	if !ok {
		return nil, ErrUntrusted
	}
	ch, _ := s.coreHash()
	for _, g := range s.Grants {
		if g.Recipient == id {
			info, aad := grantInfoAAD(s.Core, ch, id)
			plain, err := HPKEOpenWithDH(m.XPublic[:], g.Enc[:], dh, info, aad, g.Cipher)
			if err != nil || len(plain) != 32 {
				return nil, ErrUntrusted
			}
			return plain, nil
		}
	}
	return nil, ErrInvalid
}

// NewStateForCore seals secret to every member of c and returns the unsigned
// state. The builders above derive c from a parent; this is the general form.
func NewStateForCore(c Core, secret, prevSecret []byte, hpke HPKESender) (State, error) {
	if !validPrevSecret(prevSecret) {
		return State{}, ErrInvalid
	}
	s := State{Core: c, PrevSecret: bytes.Clone(prevSecret)}
	if err := c.validate(); err != nil {
		return State{}, err
	}
	ch, _ := s.coreHash()
	for _, m := range c.Members {
		info, aad := grantInfoAAD(c, ch, m.ID)
		enc, ct, err := hpke.Seal(m.XPublic[:], info, aad, secret)
		if err != nil {
			return State{}, err
		}
		if len(enc) != 32 {
			return State{}, ErrInvalid
		}
		g := Grant{Recipient: m.ID, Cipher: ct}
		copy(g.Enc[:], enc)
		s.Grants = append(s.Grants, g)
	}
	if _, err := s.SigningBytes(); err != nil {
		return State{}, err
	}
	return s, nil
}

// OpenGrant returns the content secret sealed to member id in s.
func (p Pin) OpenGrant(s State, id string, recipient HPKERecipient) ([]byte, error) {
	if s.Core.IsPQ() {
		return nil, ErrUntrusted
	}
	if err := p.Verify(s); err != nil {
		return nil, err
	}
	m, ok := s.Core.Member(id)
	if !ok {
		return nil, ErrUntrusted
	}
	if !bytes.Equal(recipient.Public(), m.XPublic[:]) {
		return nil, ErrUntrusted
	}
	ch, _ := s.coreHash()
	for _, g := range s.Grants {
		if g.Recipient == id {
			info, aad := grantInfoAAD(s.Core, ch, id)
			plain, err := recipient.Open(g.Enc[:], info, aad, g.Cipher)
			if err != nil || len(plain) != 32 {
				return nil, ErrUntrusted
			}
			return plain, nil
		}
	}
	return nil, ErrInvalid
}

// SealPrevSecret encrypts the previous content secret under the new one,
// with a 12-byte nonce read from random.
func SealPrevSecret(newSecret, oldSecret []byte, random io.Reader) ([]byte, error) {
	if len(newSecret) != 32 || len(oldSecret) != 32 {
		return nil, ErrInvalid
	}
	a, err := gcm(newSecret)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 12)
	if _, err = io.ReadFull(random, nonce); err != nil {
		return nil, err
	}
	return append(nonce, a.Seal(nil, nonce, oldSecret, []byte("ra3/prev-secret\x00"))...), nil
}

// OpenPrevSecret recovers the previous content secret from a PrevSecret.
func OpenPrevSecret(newSecret, blob []byte) ([]byte, error) {
	if len(newSecret) != 32 || len(blob) != prevSecretBytes {
		return nil, ErrInvalid
	}
	a, err := gcm(newSecret)
	if err != nil {
		return nil, err
	}
	out, err := a.Open(nil, blob[:12], blob[12:], []byte("ra3/prev-secret\x00"))
	if err != nil {
		return nil, ErrUntrusted
	}
	if len(out) != 32 {
		return nil, ErrInvalid
	}
	return out, nil
}

func gcm(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, ErrInvalid
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}
