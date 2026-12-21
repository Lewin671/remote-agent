package devicesec

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
)

func init() {
	RegisterPQVerifier(func(publicKey, message []byte, context string, signature []byte) bool {
		if len(publicKey) != mldsa65.PublicKeySize || len(signature) != mldsa65.SignatureSize || len(context) > MLDSA65MaxContextSize {
			return false
		}
		var pk mldsa65.PublicKey
		if err := pk.UnmarshalBinary(publicKey); err != nil {
			return false
		}
		return mldsa65.Verify(&pk, message, []byte(context), signature)
	})
}

func testMLDSAKey(t *testing.T) (pub []byte, sign func(msg []byte, ctx string) []byte) {
	t.Helper()
	var seed [mldsa65.SeedSize]byte
	if _, err := rand.Read(seed[:]); err != nil {
		t.Fatal(err)
	}
	pk, sk := mldsa65.NewKeyFromSeed(&seed)
	return pk.Bytes(), func(msg []byte, ctx string) []byte {
		sig := make([]byte, mldsa65.SignatureSize)
		if err := mldsa65.SignTo(sk, msg, []byte(ctx), false, sig); err != nil {
			t.Fatal(err)
		}
		return sig
	}
}

func testBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func testHash(t *testing.T) Hash {
	var h Hash
	copy(h[:], testBytes(t, 32))
	return h
}

func signPQState(t *testing.T, s *State, edPriv ed25519.PrivateKey, pqSign func([]byte, string) []byte) {
	t.Helper()
	sb, err := s.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	sh, err := s.Hash()
	if err != nil {
		t.Fatal(err)
	}
	s.Signature = ed25519.Sign(edPriv, sb)
	s.PQSignature = pqSign(sh[:], PQStateSigContext)
}

func TestPQStateLifecycleTrimGrantsContentCommitAndTransitions(t *testing.T) {
	acct := ID(testBytes(t, 32))
	domain := testHash(t)

	// Authority key material.
	authEdPub, authEdPriv, _ := ed25519.GenerateKey(rand.Reader)
	authX := testBytes(t, 32)
	authMLKEM := testBytes(t, MLKEM768PublicKeySize)
	authPQPub, authPQSign := testMLDSAKey(t)
	authPQHash, err := PQPubHashMLDSA65(authPQPub)
	if err != nil {
		t.Fatal(err)
	}

	// Recovery key material.
	recEdPub, recEdPriv, _ := ed25519.GenerateKey(rand.Reader)
	recPQPub, recPQSign := testMLDSAKey(t)
	recPQHash, err := PQPubHashMLDSA65(recPQPub)
	if err != nil {
		t.Fatal(err)
	}

	authMember, err := NewMemberPQ(authEdPub, authX, authMLKEM, Client)
	if err != nil {
		t.Fatal(err)
	}
	secret1 := testBytes(t, 32)
	var recEd32 [32]byte
	copy(recEd32[:], recEdPub)

	// 1. PQ Genesis.
	core1, _, err := PreparePQCore(Core{
		Account:         acct,
		Domain:          domain,
		Epoch:           1,
		ContentEpoch:    1,
		IssuedAt:        1000,
		AuthorityID:     authMember.ID,
		AuthorityPQHash: authPQHash,
		RecoveryEd:      recEd32,
		RecoveryPQHash:  recPQHash,
		Members:         []Member{authMember},
	}, secret1)
	if err != nil {
		t.Fatal(err)
	}
	wrap1 := testBytes(t, 32)
	enc1 := testBytes(t, MLKEM768HybridEncSize)
	s1, err := NewStateForCorePQ(core1, secret1, nil, map[string]PQWrapKeyOutput{
		authMember.ID: {Enc: enc1, WrapKey: wrap1},
	}, authPQPub, recPQPub)
	if err != nil {
		t.Fatal(err)
	}
	signPQState(t, &s1, authEdPriv, authPQSign)

	raw1, err := s1.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	parsed1, err := ParseState(raw1)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := parsed1.Pin()
	if err != nil {
		t.Fatal(err)
	}
	if err := pin.VerifyGenesis(parsed1); err != nil {
		t.Fatalf("VerifyGenesis PQ failed: %v", err)
	}

	// TrimGrants must keep State.Hash() and signature verification identical.
	stripped1 := parsed1.TrimGrants("")
	hFull, _ := parsed1.Hash()
	hStrip, _ := stripped1.Hash()
	if hFull != hStrip {
		t.Fatal("TrimGrants changed PQ State.Hash()")
	}
	if err := pin.VerifyGenesis(stripped1); err != nil {
		t.Fatalf("VerifyGenesis failed on grant-stripped PQ state: %v", err)
	}

	// OpenGrantWithWrapKey valid + fail-closed self-check + relay-substituted Grant (ContentCommit mismatch).
	opened, err := pin.OpenGrantWithWrapKey(parsed1, authMember.ID, authMLKEM, wrap1)
	if err != nil || !bytes.Equal(opened, secret1) {
		t.Fatalf("OpenGrantWithWrapKey failed: %v", err)
	}
	wrongMLKEM := testBytes(t, MLKEM768PublicKeySize)
	if _, err := pin.OpenGrantWithWrapKey(parsed1, authMember.ID, wrongMLKEM, wrap1); err == nil {
		t.Fatal("OpenGrantWithWrapKey accepted mismatched self MLKemPubHash")
	}
	// The self-check cannot be skipped by omitting (or truncating) the key.
	for _, missing := range [][]byte{nil, authMLKEM[:MLKEM768PublicKeySize-1]} {
		if _, err := pin.OpenGrantWithWrapKey(parsed1, authMember.ID, missing, wrap1); !errors.Is(err, ErrUntrusted) {
			t.Fatalf("OpenGrantWithWrapKey with %d-byte self key = %v, want ErrUntrusted", len(missing), err)
		}
		if _, _, _, err := pin.PQGrantChallenge(parsed1, authMember.ID, missing); !errors.Is(err, ErrUntrusted) {
			t.Fatalf("PQGrantChallenge with %d-byte self key = %v, want ErrUntrusted", len(missing), err)
		}
	}
	// Simulate relay replacing Grant with a fresh encryption of a fake secret under member's real wrapKey.
	ch1, _ := parsed1.Core.Hash()
	fakeSecret := testBytes(t, 32)
	badGrant, err := BuildGrantWithWrapKey(parsed1.Core, ch1, authMember.ID, enc1, wrap1, fakeSecret)
	if err != nil {
		t.Fatal(err)
	}
	tamperedGrantState := parsed1
	tamperedGrantState.Grants = []Grant{badGrant}
	if _, err := pin.OpenGrantWithWrapKey(tamperedGrantState, authMember.ID, authMLKEM, wrap1); err == nil {
		t.Fatal("OpenGrantWithWrapKey accepted relay-substituted Grant with mismatched ContentCommit")
	}

	// 2. PQ LeaseCertificate round-trip & v3 downgrade rejection.
	lease, err := NewLease(parsed1, 2000)
	if err != nil {
		t.Fatal(err)
	}
	lb, err := lease.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	lease.Signature = ed25519.Sign(authEdPriv, lb)
	lease.PQSignature = authPQSign(lb, PQLeaseContext)
	rawLease, err := lease.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	parsedLease, err := ParseLease(rawLease)
	if err != nil {
		t.Fatal(err)
	}
	if err := parsedLease.ValidPQ(parsed1, authPQPub, 2500); err != nil {
		t.Fatalf("ValidPQ failed: %v", err)
	}
	// Classic v3 lease must be rejected on PQ head.
	v3Lease := LeaseCertificate{Version: StateVersionV3, Domain: domain, Head: hFull, IssuedAt: 2000, NotAfter: 2000 + Lease}
	v3lb, _ := v3Lease.SigningBytes()
	v3Lease.Signature = ed25519.Sign(authEdPriv, v3lb)
	if err := v3Lease.VerifyPQ(parsed1, authPQPub); err == nil {
		t.Fatal("accepted v3 lease on PQ head")
	}

	// 3. 4 -> 4 transition: add a machine member (without re-attaching unchanged PQ pubkeys), then existingRepair rotating both X & MLKemPubHash.
	var keys ChainPQKeys
	if err := keys.Advance(parsed1); err != nil {
		t.Fatal(err)
	}
	mEdPub, _, _ := ed25519.GenerateKey(rand.Reader)
	mX1 := testBytes(t, 32)
	mMLKEM1 := testBytes(t, MLKEM768PublicKeySize)
	mach1, err := NewMemberPQ(mEdPub, mX1, mMLKEM1, Machine)
	if err != nil {
		t.Fatal(err)
	}
	secret2 := testBytes(t, 32)
	prev2, err := SealPrevSecret(secret2, secret1, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	core2, _, err := PreparePQCore(Core{
		Account:         acct,
		Domain:          domain,
		Epoch:           2,
		Parent:          hFull,
		ContentEpoch:    2,
		IssuedAt:        3000,
		AuthorityID:     authMember.ID,
		AuthorityPQHash: authPQHash,
		RecoveryEd:      recEd32,
		RecoveryPQHash:  recPQHash,
		Members:         []Member{authMember, mach1},
	}, secret2)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := NewStateForCorePQ(core2, secret2, prev2, map[string]PQWrapKeyOutput{
		authMember.ID: {Enc: testBytes(t, MLKEM768HybridEncSize), WrapKey: testBytes(t, 32)},
		mach1.ID:      {Enc: testBytes(t, MLKEM768HybridEncSize), WrapKey: testBytes(t, 32)},
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	signPQState(t, &s2, authEdPriv, authPQSign)
	if err := VerifyTransitionWithPQ(parsed1, s2, nil, &keys); err != nil {
		t.Fatalf("4->4 add member failed: %v", err)
	}

	// existingRepair: rotate BOTH XPublic and MLKemPubHash on mach1 in a single transition.
	h2, _ := s2.Hash()
	mach1Repaired, err := NewMemberPQ(mEdPub, testBytes(t, 32), testBytes(t, MLKEM768PublicKeySize), Machine)
	if err != nil {
		t.Fatal(err)
	}
	secret3 := testBytes(t, 32)
	prev3, _ := SealPrevSecret(secret3, secret2, rand.Reader)
	core3, _, err := PreparePQCore(Core{
		Account:         acct,
		Domain:          domain,
		Epoch:           3,
		Parent:          h2,
		ContentEpoch:    3,
		IssuedAt:        4000,
		AuthorityID:     authMember.ID,
		AuthorityPQHash: authPQHash,
		RecoveryEd:      recEd32,
		RecoveryPQHash:  recPQHash,
		Members:         []Member{authMember, mach1Repaired},
	}, secret3)
	if err != nil {
		t.Fatal(err)
	}
	s3, err := NewStateForCorePQ(core3, secret3, prev3, map[string]PQWrapKeyOutput{
		authMember.ID:    {Enc: testBytes(t, MLKEM768HybridEncSize), WrapKey: testBytes(t, 32)},
		mach1Repaired.ID: {Enc: testBytes(t, MLKEM768HybridEncSize), WrapKey: testBytes(t, 32)},
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	signPQState(t, &s3, authEdPriv, authPQSign)
	if err := VerifyTransitionWithPQ(s2, s3, nil, &keys); err != nil {
		t.Fatalf("4->4 existingRepair dual-key rotation failed: %v", err)
	}

	// 4. 4 -> 4 PQ RecoveryStatement transition.
	h3, _ := s3.Hash()
	newAuthEdPub, newAuthEdPriv, _ := ed25519.GenerateKey(rand.Reader)
	newAuthPQPub, newAuthPQSign := testMLDSAKey(t)
	newAuthPQHash, _ := PQPubHashMLDSA65(newAuthPQPub)
	newRecEdPub, _, _ := ed25519.GenerateKey(rand.Reader)
	var newRecEd32 [32]byte
	copy(newRecEd32[:], newRecEdPub)
	newRecPQPub, _ := testMLDSAKey(t)
	newRecPQHash, _ := PQPubHashMLDSA65(newRecPQPub)
	newAuthMember, _ := NewMemberPQ(newAuthEdPub, testBytes(t, 32), testBytes(t, MLKEM768PublicKeySize), Client)
	secret4 := testBytes(t, 32)
	core4, _, err := PreparePQCore(Core{
		Account:         acct,
		Domain:          domain,
		Epoch:           4,
		Parent:          h3,
		ContentEpoch:    4,
		IssuedAt:        5000,
		AuthorityID:     newAuthMember.ID,
		AuthorityPQHash: newAuthPQHash,
		RecoveryEd:      newRecEd32,
		RecoveryPQHash:  newRecPQHash,
		Members:         []Member{newAuthMember, mach1Repaired},
		Removed:         []string{authMember.ID},
	}, secret4)
	if err != nil {
		t.Fatal(err)
	}
	s4, err := NewStateForCorePQ(core4, secret4, nil, map[string]PQWrapKeyOutput{
		newAuthMember.ID: {Enc: testBytes(t, MLKEM768HybridEncSize), WrapKey: testBytes(t, 32)},
		mach1Repaired.ID: {Enc: testBytes(t, MLKEM768HybridEncSize), WrapKey: testBytes(t, 32)},
	}, newAuthPQPub, newRecPQPub)
	if err != nil {
		t.Fatal(err)
	}
	signPQState(t, &s4, newAuthEdPriv, newAuthPQSign)
	stmt, err := NewRecoveryStatement(s3, s4, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	stmtBody, err := stmt.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	stmt.Signature = ed25519.Sign(recEdPriv, stmtBody)
	stmt.PQSignature = recPQSign(stmtBody, PQRecoveryContext)
	rawStmt, err := stmt.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	parsedStmt, err := ParseRecoveryStatement(rawStmt)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyTransitionWithPQ(s3, s4, &parsedStmt, &keys); err != nil {
		t.Fatalf("4->4 PQ recovery failed: %v", err)
	}
}

func testBuildV3State(t *testing.T, c Core, prevSecret []byte, edPriv ed25519.PrivateKey) State {
	t.Helper()
	c.Version = StateVersionV3
	sortMembers(c.Members)
	sortStrings(c.Removed)
	grants := make([]Grant, len(c.Members))
	for i, m := range c.Members {
		var enc [32]byte
		copy(enc[:], testBytes(t, 32))
		grants[i] = Grant{
			Recipient: m.ID,
			Enc:       enc,
			Cipher:    testBytes(t, 48),
		}
	}
	s := State{Core: c, Grants: grants, PrevSecret: bytes.Clone(prevSecret)}
	sb, err := s.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	s.Signature = ed25519.Sign(edPriv, sb)
	raw, err := s.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseState(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestV3ToPQUpgradeAndDowngradeRejection(t *testing.T) {
	acct := ID(testBytes(t, 32))
	domain := testHash(t)
	authEdPub, authEdPriv, _ := ed25519.GenerateKey(rand.Reader)
	authX := testBytes(t, 32)
	recEd1Pub, _, _ := ed25519.GenerateKey(rand.Reader)
	var recEd1 [32]byte
	copy(recEd1[:], recEd1Pub)
	authM3, _ := NewMember(authEdPub, authX, Client)

	secret1 := testBytes(t, 32)
	v3Genesis := testBuildV3State(t, Core{
		Version:      StateVersionV3,
		Account:      acct,
		Domain:       domain,
		Epoch:        1,
		ContentEpoch: 1,
		IssuedAt:     1000,
		AuthorityID:  authM3.ID,
		RecoveryEd:   recEd1,
		Members:      []Member{authM3},
	}, nil, authEdPriv)

	// Build historical 3 -> 4 upgrade state.
	authPQPub, authPQSign := testMLDSAKey(t)
	authPQHash, _ := PQPubHashMLDSA65(authPQPub)
	recPQPub, _ := testMLDSAKey(t)
	recPQHash, _ := PQPubHashMLDSA65(recPQPub)
	recEd2Pub, _, _ := ed25519.GenerateKey(rand.Reader)
	var recEd2 [32]byte
	copy(recEd2[:], recEd2Pub)
	authMLKEM := testBytes(t, MLKEM768PublicKeySize)
	authMLKEMHash, _ := PQPubHashMLKEM768(authMLKEM)
	secret2 := testBytes(t, 32)
	prev2, _ := SealPrevSecret(secret2, secret1, rand.Reader)
	v3Hash, _ := v3Genesis.Hash()
	authM4 := authM3
	authM4.MLKemPubHash = authMLKEMHash

	upCore, _, err := PreparePQCore(Core{
		Account:         acct,
		Domain:          domain,
		Epoch:           2,
		Parent:          v3Hash,
		ContentEpoch:    2,
		IssuedAt:        2000,
		AuthorityID:     authM3.ID,
		AuthorityPQHash: authPQHash,
		RecoveryEd:      recEd2,
		RecoveryPQHash:  recPQHash,
		Members:         []Member{authM4},
	}, secret2)
	if err != nil {
		t.Fatal(err)
	}
	upState, err := NewStateForCorePQ(upCore, secret2, prev2, map[string]PQWrapKeyOutput{
		authM3.ID: {Enc: testBytes(t, MLKEM768HybridEncSize), WrapKey: testBytes(t, 32)},
	}, authPQPub, recPQPub)
	if err != nil {
		t.Fatal(err)
	}
	signPQState(t, &upState, authEdPriv, authPQSign)

	var keys ChainPQKeys
	if err := VerifyTransitionWithPQ(v3Genesis, upState, nil, &keys); err != nil {
		t.Fatalf("3->4 upgrade failed: %v", err)
	}
	// Verify historical v3 content secret can be derived backward via PrevSecret.
	gotPrev, err := OpenPrevSecret(secret2, upState.PrevSecret)
	if err != nil || !bytes.Equal(gotPrev, secret1) {
		t.Fatalf("OpenPrevSecret across 3->4 boundary failed: %v", err)
	}
	// Verify subsequent 4 -> 4 transition continues cleanly from upgraded head.
	hUp, _ := upState.Hash()
	m2EdPub, _, _ := ed25519.GenerateKey(rand.Reader)
	m2, _ := NewMemberPQ(m2EdPub, testBytes(t, 32), testBytes(t, MLKEM768PublicKeySize), Machine)
	secret3 := testBytes(t, 32)
	prev3, _ := SealPrevSecret(secret3, secret2, rand.Reader)
	core3, _, err := PreparePQCore(Core{
		Account:         acct,
		Domain:          domain,
		Epoch:           3,
		Parent:          hUp,
		ContentEpoch:    3,
		IssuedAt:        2500,
		AuthorityID:     authM3.ID,
		AuthorityPQHash: authPQHash,
		RecoveryEd:      recEd2,
		RecoveryPQHash:  recPQHash,
		Members:         []Member{authM4, m2},
	}, secret3)
	if err != nil {
		t.Fatal(err)
	}
	s3, err := NewStateForCorePQ(core3, secret3, prev3, map[string]PQWrapKeyOutput{
		authM4.ID: {Enc: testBytes(t, MLKEM768HybridEncSize), WrapKey: testBytes(t, 32)},
		m2.ID:     {Enc: testBytes(t, MLKEM768HybridEncSize), WrapKey: testBytes(t, 32)},
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	signPQState(t, &s3, authEdPriv, authPQSign)
	if err := VerifyTransitionWithPQ(upState, s3, nil, &keys); err != nil {
		t.Fatalf("4->4 transition after 3->4 upgrade failed: %v", err)
	}

	// Negative: 3 -> 4 missing PrevSecret rejected.
	badNoPrev := upState
	badNoPrev.PrevSecret = nil
	signPQState(t, &badNoPrev, authEdPriv, authPQSign)
	var kTmp ChainPQKeys
	if err := VerifyTransitionWithPQ(v3Genesis, badNoPrev, nil, &kTmp); err == nil {
		t.Fatal("accepted 3->4 upgrade without PrevSecret")
	}

	// Negative: 4 -> 3 downgrade strictly rejected.
	downV3 := testBuildV3State(t, Core{
		Version:      StateVersionV3,
		Account:      acct,
		Domain:       domain,
		Epoch:        3,
		Parent:       hUp,
		ContentEpoch: 3,
		IssuedAt:     3000,
		AuthorityID:  authM3.ID,
		RecoveryEd:   recEd2,
		Members:      []Member{authM3},
	}, prev2, authEdPriv)
	if err := VerifyTransitionWithPQ(upState, downV3, nil, &keys); err == nil {
		t.Fatal("accepted 4->3 downgrade transition")
	}
}
