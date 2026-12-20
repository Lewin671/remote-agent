package devicesec

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

// TestPQ44TransitionsRequireBothSignaturesAndKeyRotation pins the 4 -> 4 rules
// that live in VerifyTransitionWithPQ: the authority's Ed25519 and ML-DSA-65
// signatures must both verify, a recovery-key rotation must change both
// recovery keys, and a handoff must replace the authority's ML-DSA key.
func TestPQ44TransitionsRequireBothSignaturesAndKeyRotation(t *testing.T) {
	acct := ID(testBytes(t, 32))
	domain := testHash(t)
	authEdPub, authEdPriv, _ := ed25519.GenerateKey(rand.Reader)
	authPQPub, authPQSign := testMLDSAKey(t)
	authPQHash, _ := PQPubHashMLDSA65(authPQPub)
	recEdPub, _, _ := ed25519.GenerateKey(rand.Reader)
	var recEd [32]byte
	copy(recEd[:], recEdPub)
	recPQPub, _ := testMLDSAKey(t)
	recPQHash, _ := PQPubHashMLDSA65(recPQPub)
	author, err := NewMemberPQ(authEdPub, testBytes(t, 32), testBytes(t, MLKEM768PublicKeySize), Client)
	if err != nil {
		t.Fatal(err)
	}
	succEdPub, _, _ := ed25519.GenerateKey(rand.Reader)
	succ, err := NewMemberPQ(succEdPub, testBytes(t, 32), testBytes(t, MLKEM768PublicKeySize), Client)
	if err != nil {
		t.Fatal(err)
	}
	secret0 := testBytes(t, 32)
	genesisCore, _, err := PreparePQCore(Core{
		Account: acct, Domain: domain, Epoch: 1, ContentEpoch: 1, IssuedAt: 1000,
		AuthorityID: author.ID, AuthorityPQHash: authPQHash, RecoveryEd: recEd, RecoveryPQHash: recPQHash,
		Members: []Member{author},
	}, secret0)
	if err != nil {
		t.Fatal(err)
	}
	wraps := func(c Core) map[string]PQWrapKeyOutput {
		out := map[string]PQWrapKeyOutput{}
		for _, m := range c.Members {
			out[m.ID] = PQWrapKeyOutput{Enc: testBytes(t, MLKEM768HybridEncSize), WrapKey: testBytes(t, 32)}
		}
		return out
	}
	genesis, err := NewStateForCorePQ(genesisCore, secret0, nil, wraps(genesisCore), authPQPub, recPQPub)
	if err != nil {
		t.Fatal(err)
	}
	signPQState(t, &genesis, authEdPriv, authPQSign)
	genesisHash, _ := genesis.Hash()
	// The parent under test is epoch 2: the authority plus a successor client.
	secret1 := testBytes(t, 32)
	prev1, _ := SealPrevSecret(secret1, secret0, rand.Reader)
	core1, _, err := PreparePQCore(Core{
		Account: acct, Domain: domain, Epoch: 2, Parent: genesisHash, ContentEpoch: 2, IssuedAt: 1500,
		AuthorityID: author.ID, AuthorityPQHash: authPQHash, RecoveryEd: recEd, RecoveryPQHash: recPQHash,
		Members: []Member{author, succ},
	}, secret1)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := NewStateForCorePQ(core1, secret1, prev1, wraps(core1), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	signPQState(t, &parent, authEdPriv, authPQSign)
	parentHash, _ := parent.Hash()
	var base ChainPQKeys
	if err := base.Advance(genesis); err != nil {
		t.Fatal(err)
	}
	if err := base.Advance(parent); err != nil {
		t.Fatal(err)
	}
	newRecovery := func() (ed [32]byte, hash Hash, pub []byte) {
		edPub, _, _ := ed25519.GenerateKey(rand.Reader)
		copy(ed[:], edPub)
		pub, _ = testMLDSAKey(t)
		hash, _ = PQPubHashMLDSA65(pub)
		return
	}

	// build makes a signed 4 -> 4 successor of parent. mutate adjusts the core
	// before sealing; sign adjusts how the authority signs it.
	build := func(contentEpoch uint64, authority string, mutate func(*Core), attach func(*State), sign func(*State)) State {
		t.Helper()
		c := parent.Core
		c.Epoch, c.Parent, c.ContentEpoch, c.IssuedAt = 3, parentHash, contentEpoch, 2000
		c.AuthorityID = authority
		mutate(&c)
		secret := secret1
		var prev []byte
		if contentEpoch != parent.Core.ContentEpoch {
			secret = testBytes(t, 32)
			prev, _ = SealPrevSecret(secret, secret1, rand.Reader)
		}
		c, _, err := PreparePQCore(c, secret)
		if err != nil {
			t.Fatal(err)
		}
		s, err := NewStateForCorePQ(c, secret, prev, wraps(c), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		attach(&s)
		sign(&s)
		return s
	}
	signWith := func(edPriv ed25519.PrivateKey, pqSign func([]byte, string) []byte) func(*State) {
		return func(s *State) { signPQState(t, s, edPriv, pqSign) }
	}
	verify := func(next State) error {
		keys := base
		keys.AuthorityPQPub, keys.RecoveryPQPub = append([]byte(nil), base.AuthorityPQPub...), append([]byte(nil), base.RecoveryPQPub...)
		return VerifyTransitionWithPQ(parent, next, nil, &keys)
	}

	rotateBoth := func(c *Core) (pub []byte) {
		ed, hash, pub := newRecovery()
		c.RecoveryEd, c.RecoveryPQHash = ed, hash
		return pub
	}
	t.Run("recovery rotation", func(t *testing.T) {
		var recPub []byte
		rot := func(c *Core) { recPub = rotateBoth(c) }
		attach := func(s *State) { s.RecoveryPQPub = recPub }
		ok := build(2, author.ID, rot, attach, signWith(authEdPriv, authPQSign))
		if err := verify(ok); err != nil {
			t.Fatalf("valid rotation rejected: %v", err)
		}
		_, strangerPQSign := testMLDSAKey(t)
		for name, sign := range map[string]func(*State){
			"missing ML-DSA signature": func(s *State) {
				signPQState(t, s, authEdPriv, authPQSign)
				s.PQSignature = nil
			},
			"ML-DSA signature by another key": signWith(authEdPriv, strangerPQSign),
			"missing Ed25519 signature": func(s *State) {
				signPQState(t, s, authEdPriv, authPQSign)
				s.Signature = nil
			},
		} {
			if err := verify(build(2, author.ID, rot, attach, sign)); err == nil {
				t.Errorf("%s accepted", name)
			}
		}
		// Rotating only one of the two recovery keys is not a rotation.
		edOnly := func(c *Core) { c.RecoveryEd = [32]byte{9} }
		if err := verify(build(2, author.ID, edOnly, func(*State) {}, signWith(authEdPriv, authPQSign))); err == nil {
			t.Error("rotation changing only RecoveryEd accepted")
		}
		pqOnly := func(c *Core) { _, c.RecoveryPQHash, recPub = newRecovery() }
		if err := verify(build(2, author.ID, pqOnly, attach, signWith(authEdPriv, authPQSign))); err == nil {
			t.Error("rotation changing only RecoveryPQHash accepted")
		}
	})

	t.Run("authority handoff", func(t *testing.T) {
		succPQPub, _ := testMLDSAKey(t)
		succPQHash, _ := PQPubHashMLDSA65(succPQPub)
		var recPub []byte
		handoff := func(authHash Hash) func(*Core) {
			return func(c *Core) {
				recPub = rotateBoth(c)
				c.AuthorityPQHash = authHash
				c.Members = []Member{succ}
				c.Removed = []string{author.ID}
			}
		}
		attach := func(authPub []byte) func(*State) {
			return func(s *State) { s.RecoveryPQPub, s.AuthorityPQPub = recPub, authPub }
		}
		ok := build(3, succ.ID, handoff(succPQHash), attach(succPQPub), signWith(authEdPriv, authPQSign))
		if err := verify(ok); err != nil {
			t.Fatalf("valid handoff rejected: %v", err)
		}
		// The successor must come with its own ML-DSA key: keeping the retired
		// authority's hash would leave its key signing for the new authority.
		kept := build(3, succ.ID, handoff(authPQHash), attach(nil), signWith(authEdPriv, authPQSign))
		if err := verify(kept); err == nil {
			t.Error("handoff keeping the old AuthorityPQHash accepted")
		}
	})
}
