// Test-only deterministic encryption and signing helpers shared by both fixture profiles.
// RFC 9180 sections 4, 5.1 and 5.2 supply fixed sender inputs without changing
// production randomness. Every grant is opened by production Pin.OpenGrant.
package main

import (
	"bytes"
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"slices"

	da "github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
func check(err error) {
	if err != nil {
		panic(err)
	}
}
func fill(n, b int) []byte         { return bytes.Repeat([]byte{byte(b)}, n) }
func key(b int) ed25519.PrivateKey { return ed25519.NewKeyFromSeed(fill(32, b)) }
func public(b int) [32]byte        { return [32]byte(key(b).Public().(ed25519.PublicKey)) }
func member(b, x int, kind devicesec.Kind) devicesec.Member {
	return must(devicesec.NewMember(key(b).Public().(ed25519.PublicKey), must(da.XPublic(fill(32, x))), kind))
}
func u16(n int) []byte            { return binary.BigEndian.AppendUint16(nil, uint16(n)) }
func u64(n uint64) []byte         { return binary.BigEndian.AppendUint64(nil, n) }
func lp(b []byte) []byte          { return append(binary.BigEndian.AppendUint32(nil, uint32(len(b))), b...) }
func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
func hash(parts ...[]byte) []byte { sum := sha256.Sum256(join(parts...)); return sum[:] }
func extract(suite, salt []byte, label string, ikm []byte) []byte {
	return must(hkdf.Extract(sha256.New, join([]byte("HPKE-v1"), suite, []byte(label), ikm), salt))
}
func expand(suite, prk []byte, label string, info []byte, n int) []byte {
	return must(hkdf.Expand(sha256.New, prk, string(join(u16(n), []byte("HPKE-v1"), suite, []byte(label), info)), n))
}
func gcm(secret []byte) cipher.AEAD { return must(cipher.NewGCM(must(aes.NewCipher(secret)))) }
func previousSecret(newSecret, oldSecret, nonce []byte) []byte {
	return append(nonce, gcm(newSecret).Seal(nil, nonce, oldSecret, []byte("ra3/prev-secret\x00"))...)
}

func grant(c devicesec.Core, ch []byte, m devicesec.Member, secret, ephemeral []byte) devicesec.Grant {
	priv := must(ecdh.X25519().NewPrivateKey(ephemeral))
	enc := priv.PublicKey().Bytes()
	dh := must(priv.ECDH(must(ecdh.X25519().NewPublicKey(m.XPublic[:]))))
	kemSuite := join([]byte("KEM"), u16(0x20))
	shared := expand(kemSuite, extract(kemSuite, nil, "eae_prk", dh), "shared_secret", join(enc, m.XPublic[:]), 32)
	suite := join([]byte("HPKE"), u16(0x20), u16(1), u16(2))
	ctx := join(lp([]byte(c.Account)), c.Domain[:], u64(c.ContentEpoch), ch, lp([]byte(m.ID)))
	info := join([]byte("ra3/grant-info\x00"), ctx)
	ks := join([]byte{0}, extract(suite, nil, "psk_id_hash", nil), extract(suite, nil, "info_hash", info))
	root := extract(suite, shared, "secret", nil)
	k := expand(suite, root, "key", ks, 32)
	nonce := expand(suite, root, "base_nonce", ks, 12)
	return devicesec.Grant{Recipient: m.ID, Enc: [32]byte(enc), Cipher: gcm(k).Seal(nil, nonce, secret, join([]byte("ra3/grant-aad\x00"), ctx))}
}
func fixedState(s devicesec.State, secret, previous []byte, signer ed25519.PrivateKey, ephemeral []byte) devicesec.State {
	s.Core.Version = devicesec.StateVersionV3
	s.Core.Members = slices.Clone(s.Core.Members)
	slices.SortFunc(s.Core.Members, func(a, b devicesec.Member) int { return cmp.Compare(a.ID, b.ID) })
	s.Core.Removed = slices.Clone(s.Core.Removed)
	slices.Sort(s.Core.Removed)
	s.PrevSecret = previous
	ch := hash([]byte("ra3/core\x00"), must(s.Core.MarshalBinary()))
	s.Grants = nil
	for _, m := range s.Core.Members {
		s.Grants = append(s.Grants, grant(s.Core, ch, m, secret, ephemeral))
	}
	h := must(s.Hash())
	c := s.Core
	signed := join([]byte("ra3/state-sig\x00"), lp([]byte(c.Account)), c.Domain[:], c.Parent[:], u64(c.Epoch), u64(c.ContentEpoch), u64(c.IssuedAt), lp([]byte(c.AuthorityID)), c.RecoveryEd[:], h[:])
	s.Signature = ed25519.Sign(signer, signed)
	return s
}

func v3Genesis(account string, domain devicesec.Hash, authority devicesec.Member, recoveryEd [32]byte, now uint64) devicesec.State {
	return devicesec.State{Core: devicesec.Core{
		Version:      devicesec.StateVersionV3,
		Account:      account,
		Domain:       domain,
		Epoch:        1,
		ContentEpoch: 1,
		IssuedAt:     now,
		AuthorityID:  authority.ID,
		RecoveryEd:   recoveryEd,
		Members:      []devicesec.Member{authority},
	}}
}

func v3PairState(parent devicesec.State, candidate devicesec.Member, xpub []byte, now uint64) devicesec.State {
	copy(candidate.XPublic[:], xpub)
	return v3MembershipState(parent, append(slices.Clone(parent.Core.Members), candidate), parent.Core.Removed, now)
}

func v3MembershipState(parent devicesec.State, members []devicesec.Member, removed []string, now uint64) devicesec.State {
	c := parent.Core
	c.Version = devicesec.StateVersionV3
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = must(parent.Hash())
	c.ContentEpoch = parent.Core.ContentEpoch + 1
	c.IssuedAt = max(now, parent.Core.IssuedAt)
	c.Members = slices.Clone(members)
	c.Removed = slices.Clone(removed)
	return devicesec.State{Core: c}
}

func v3RecoveryKeyRotation(parent devicesec.State, nextRecoveryEd [32]byte, now uint64) devicesec.State {
	c := parent.Core
	c.Version = devicesec.StateVersionV3
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = must(parent.Hash())
	c.IssuedAt = max(now, parent.Core.IssuedAt)
	c.RecoveryEd = nextRecoveryEd
	return devicesec.State{Core: c}
}

func v3Handoff(parent devicesec.State, newAuthorityID string, nextRecoveryEd [32]byte, now uint64) devicesec.State {
	c := parent.Core
	c.Version = devicesec.StateVersionV3
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = must(parent.Hash())
	c.ContentEpoch = parent.Core.ContentEpoch + 1
	c.IssuedAt = max(now, parent.Core.IssuedAt)
	c.AuthorityID = newAuthorityID
	c.RecoveryEd = nextRecoveryEd
	c.Members = slices.DeleteFunc(slices.Clone(parent.Core.Members), func(m devicesec.Member) bool { return m.ID == parent.Core.AuthorityID })
	c.Removed = append(slices.Clone(parent.Core.Removed), parent.Core.AuthorityID)
	return devicesec.State{Core: c}
}

func v3Recovery(parent devicesec.State, newAuthority devicesec.Member, members []devicesec.Member, nextRecoveryEd [32]byte, now uint64) (devicesec.State, devicesec.RecoveryStatement) {
	ph := must(parent.Hash())
	removed := append(slices.Clone(parent.Core.Removed), parent.Core.AuthorityID)
	issuedAt := max(now, parent.Core.IssuedAt)
	c := parent.Core
	c.Version = devicesec.StateVersionV3
	c.Epoch = parent.Core.Epoch + 1
	c.Parent = ph
	c.ContentEpoch = parent.Core.ContentEpoch + 1
	c.IssuedAt = issuedAt
	c.AuthorityID = newAuthority.ID
	c.RecoveryEd = nextRecoveryEd
	c.Members = slices.Clone(members)
	c.Removed = removed
	stmt := devicesec.RecoveryStatement{
		Version:        devicesec.StateVersionV3,
		Account:        c.Account,
		Domain:         c.Domain,
		Parent:         ph,
		NewAuthorityID: newAuthority.ID,
		NewMember:      newAuthority,
		NewRecoveryEd:  nextRecoveryEd,
		IssuedAt:       issuedAt,
	}
	return devicesec.State{Core: c}, stmt
}

func signV3RecoveryStatement(stmt *devicesec.RecoveryStatement, signer ed25519.PrivateKey) {
	sb := must(stmt.SigningBytes())
	stmt.Signature = ed25519.Sign(signer, sb)
}

func v3Lease(head devicesec.State, signer ed25519.PrivateKey, now uint64) []byte {
	h := must(head.Hash())
	issued := max(now, head.Core.IssuedAt)
	notAfter := issued + uint64(devicesec.MaxLease)
	body := join([]byte("ra3/lease\x00"), head.Core.Domain[:], h[:], u64(issued), u64(notAfter))
	sig := ed25519.Sign(signer, body)
	return join(lp(body), lp(sig))
}

func parseAndVerifyV3Lease(raw []byte, head devicesec.State) ([]byte, []byte) {
	readLP := func(b []byte) ([]byte, []byte) {
		if len(b) < 4 {
			panic("short v3 lease")
		}
		n := binary.BigEndian.Uint32(b[:4])
		b = b[4:]
		if uint64(len(b)) < uint64(n) {
			panic("truncated v3 lease")
		}
		return b[:n], b[n:]
	}
	body, rest := readLP(raw)
	sig, rest := readLP(rest)
	if len(rest) != 0 || len(sig) != ed25519.SignatureSize {
		panic("trailing bytes or bad v3 lease sig len")
	}
	const prefix = "ra3/lease\x00"
	if !bytes.HasPrefix(body, []byte(prefix)) || len(body) != len(prefix)+32+32+8+8 {
		panic("bad v3 lease body")
	}
	p := body[len(prefix):]
	var dom, hh devicesec.Hash
	copy(dom[:], p[:32])
	copy(hh[:], p[32:64])
	issued := binary.BigEndian.Uint64(p[64:72])
	notAfter := binary.BigEndian.Uint64(p[72:80])
	if dom != head.Core.Domain || hh != must(head.Hash()) || issued < head.Core.IssuedAt || notAfter <= issued || notAfter-issued > devicesec.MaxLease {
		panic("v3 lease fields mismatch")
	}
	auth, ok := head.Core.Member(head.Core.AuthorityID)
	if !ok || !ed25519.Verify(auth.EdPublic[:], body, sig) {
		panic("v3 lease signature invalid")
	}
	return body, sig
}

func openV3Grant(pin devicesec.Pin, s devicesec.State, memberID string, xpriv []byte) ([]byte, error) {
	if s.Core.Domain != pin.Domain || s.Core.Account != pin.Account {
		return nil, errors.New("pin mismatch")
	}
	ch, err := s.Core.Hash()
	if err != nil {
		return nil, err
	}
	priv, err := hpke.DHKEM(ecdh.X25519()).NewPrivateKey(xpriv)
	if err != nil {
		return nil, err
	}
	for _, g := range s.Grants {
		if g.Recipient != memberID {
			continue
		}
		ctx := join(lp([]byte(s.Core.Account)), s.Core.Domain[:], u64(s.Core.ContentEpoch), ch[:], lp([]byte(memberID)))
		info := join([]byte("ra3/grant-info\x00"), ctx)
		aad := join([]byte("ra3/grant-aad\x00"), ctx)
		rec, err := hpke.NewRecipient(g.Enc[:], priv, hpke.HKDFSHA256(), hpke.AES256GCM(), info)
		if err != nil {
			return nil, err
		}
		return rec.Open(aad, g.Cipher)
	}
	return nil, errors.New("grant not found")
}

func code(seed, genesis []byte) string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	payload := join(genesis[:10], seed)
	out := ""
	bits := 0
	value := uint32(0)
	for _, b := range payload {
		value = value<<8 | uint32(b)
		bits += 8
		for bits >= 5 {
			bits -= 5
			out += string(alphabet[value>>bits&31])
		}
	}
	if bits > 0 {
		out += string(alphabet[value<<(5-bits)&31])
	}
	groups := []string{}
	for len(out) > 4 {
		groups = append(groups, out[:4])
		out = out[4:]
	}
	groups = append(groups, out)
	return string(bytes.Join(func() [][]byte {
		a := [][]byte{}
		for _, g := range groups {
			a = append(a, []byte(g))
		}
		return a
	}(), []byte("-")))
}
