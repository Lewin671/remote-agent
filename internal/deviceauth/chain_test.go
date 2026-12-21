package deviceauth

import (
	"bytes"
	"crypto/ed25519"
	"path/filepath"
	"testing"
	"time"

	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// build signs an arbitrary PQ core, for tests that forge transitions.
func build(c devicesec.Core, secret, prevSecret []byte, signer ed25519.PrivateKey) (devicesec.State, error) {
	return testSealPQCoreRawPrev(c, secret, prevSecret, signer, nil, nil)
}

// cloneState copies every slice so a test can tamper with one field without
// disturbing the original.
func cloneState(s devicesec.State) devicesec.State {
	out := s
	out.Core.Members = append([]devicesec.Member(nil), s.Core.Members...)
	out.Core.Removed = append([]string(nil), s.Core.Removed...)
	out.Grants = make([]devicesec.Grant, len(s.Grants))
	for i, g := range s.Grants {
		out.Grants[i] = devicesec.Grant{Recipient: g.Recipient, Enc: g.Enc, PQEnc: append([]byte(nil), g.PQEnc...), Cipher: append([]byte(nil), g.Cipher...)}
	}
	out.PrevSecret = append([]byte(nil), s.PrevSecret...)
	out.Signature = append([]byte(nil), s.Signature...)
	out.PQSignature = append([]byte(nil), s.PQSignature...)
	out.AuthorityPQPub = append([]byte(nil), s.AuthorityPQPub...)
	out.RecoveryPQPub = append([]byte(nil), s.RecoveryPQPub...)
	return out
}

func TestRecoveryCannotKeepOrReAddOldAuthority(t *testing.T) {
	g, _, phoneEd, _, recovery := testGenesis(t)
	secret := bytes.Repeat([]byte{0x33}, 32)
	phone, _ := g.Core.Member(g.Core.AuthorityID)
	machine, _, _ := testMember(t, 0x44, devicesec.Machine)
	added, err := testBuildStateWithRawPrev(g, []devicesec.Member{phone, machine}, nil, bytes.Repeat([]byte{0x55}, 32), mustPrev(t, bytes.Repeat([]byte{0x55}, 32), secret), phoneEd, 1_700_000_100_000)
	if err != nil {
		t.Fatal(err)
	}
	newPhone, newPhoneEd, _ := testMember(t, 0x77, devicesec.Client)
	var newRecovery [32]byte
	newRecovery[0] = 0x88

	// BuildRecoveryPQ itself refuses to keep the old authority in the list.
	if _, _, err := testBuildRecovery(added, newPhone, []devicesec.Member{phone, machine, newPhone}, bytes.Repeat([]byte{0x99}, 32), newPhoneEd, recovery, newRecovery, 1_700_000_200_000); err == nil {
		t.Fatal("recovery kept the old authority")
	}
	// Nor does it seal the grant to another X key than the one the statement names.
	otherX := newPhone
	otherX.XPublic[0] ^= 1
	if _, _, err := testBuildRecovery(added, newPhone, []devicesec.Member{machine, otherX}, bytes.Repeat([]byte{0x99}, 32), newPhoneEd, recovery, newRecovery, 1_700_000_200_000); err == nil {
		t.Fatal("recovery accepted a new authority whose X key differs from the named member")
	}

	// A hand-built recovery state that re-adds the old authority must fail
	// transition verification even with a valid recovery statement.
	rec, stmt, err := testBuildRecovery(added, newPhone, []devicesec.Member{machine, newPhone}, bytes.Repeat([]byte{0x99}, 32), newPhoneEd, recovery, newRecovery, 1_700_000_200_000)
	if err != nil {
		t.Fatal(err)
	}
	core := rec.Core
	core.Members = append([]devicesec.Member(nil), core.Members...)
	core.Members = append(core.Members, phone)
	core.Removed = nil
	for _, id := range rec.Core.Removed {
		if id != phone.ID {
			core.Removed = append(core.Removed, id)
		}
	}
	// Re-sort the members as a state requires.
	for i := 1; i < len(core.Members); i++ {
		for j := i; j > 0 && core.Members[j].ID < core.Members[j-1].ID; j-- {
			core.Members[j], core.Members[j-1] = core.Members[j-1], core.Members[j]
		}
	}
	readded, err := testSealPQCoreRawPrev(core, bytes.Repeat([]byte{0x99}, 32), nil, newPhoneEd, rec.AuthorityPQPub, rec.RecoveryPQPub)
	if err != nil {
		t.Fatal(err)
	}
	stmt.StateHash, _ = readded.Hash()
	if err := testSignRecoveryStatement(&stmt, recovery); err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(added, readded, &stmt); err == nil {
		t.Fatal("a recovery state that re-added the old authority verified")
	}
}

func TestRecoverySignedByWrongKeyRejected(t *testing.T) {
	g, _, _, _, recovery := testGenesis(t)
	secret := bytes.Repeat([]byte{0x33}, 32)
	phone, _ := g.Core.Member(g.Core.AuthorityID)
	newPhone, newPhoneEd, _ := testMember(t, 0x77, devicesec.Client)
	var newRecovery [32]byte
	newRecovery[0] = 0x88
	rec, stmt, err := testBuildRecovery(g, newPhone, []devicesec.Member{newPhone}, bytes.Repeat([]byte{0x99}, 32), newPhoneEd, recovery, newRecovery, 1_700_000_200_000)
	if err != nil {
		t.Fatal(err)
	}
	_ = secret
	_ = phone
	wrong := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0xAB}, 32))
	if err := testSignRecoveryStatement(&stmt, wrong); err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(g, rec, &stmt); err == nil {
		t.Fatal("recovery statement signed by the wrong key verified")
	}
}

func TestRenewalCannotChangeMembersOrPrevSecret(t *testing.T) {
	g, _, phoneEd, _, _ := testGenesis(t)
	secret := bytes.Repeat([]byte{0x33}, 32)
	base, err := rotateForTest(g, secret, phoneEd, 1_700_000_100_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(g, base, nil); err != nil {
		t.Fatalf("base renewal: %v", err)
	}

	// Same content epoch, one more member: must be rejected.
	machine, _, _ := testMember(t, 0x44, devicesec.Machine)
	cc := base.Core
	cc.Members = append(append([]devicesec.Member(nil), cc.Members...), machine)
	for i := 1; i < len(cc.Members); i++ {
		for j := i; j > 0 && cc.Members[j].ID < cc.Members[j-1].ID; j-- {
			cc.Members[j], cc.Members[j-1] = cc.Members[j-1], cc.Members[j]
		}
	}
	changed, err := testSealPQCoreRawPrev(cc, secret, nil, phoneEd, nil, base.RecoveryPQPub)
	if err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(g, changed, nil); err == nil {
		t.Fatal("a lease renewal changed the member list")
	}

	// Same content epoch with a PrevSecret: must be rejected.
	withPrev, err := testSealPQCoreRawPrev(base.Core, secret, mustPrev(t, secret, bytes.Repeat([]byte{0xEE}, 32)), phoneEd, nil, base.RecoveryPQPub)
	if err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(g, withPrev, nil); err == nil {
		t.Fatal("a lease renewal carried a PrevSecret")
	}

	// A renewal may not move IssuedAt backwards.
	bc := base.Core
	bc.IssuedAt = g.Core.IssuedAt - 1

	back, err := testSealPQCoreRawPrev(bc, secret, nil, phoneEd, nil, base.RecoveryPQPub)
	if err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(g, back, nil); err == nil {
		t.Fatal("a renewal moved IssuedAt backwards")
	}
}

func TestExpiredLeaseRejectedAfterClockRollback(t *testing.T) {
	g, pin, phoneEd, phoneX, _ := testGenesis(t)
	secret1 := bytes.Repeat([]byte{0x33}, 32)
	secret2 := bytes.Repeat([]byte{0x55}, 32)
	phone, _ := g.Core.Member(g.Core.AuthorityID)
	machine, _, _ := testMember(t, 0x44, devicesec.Machine)
	added, err := testBuildStateWithRawPrev(g, []devicesec.Member{phone, machine}, nil, secret2, mustPrev(t, secret2, secret1), phoneEd, 1_700_000_100_000)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "security.db")
	ep, err := initTestEndpoint(path, pin, []devicesec.State{g}, []*devicesec.RecoveryStatement{nil}, phone.ID, phoneEd.Seed(), phoneX)
	if err != nil {
		t.Fatal(err)
	}
	if err := ep.Install([]devicesec.State{added}, []*devicesec.RecoveryStatement{nil}); err != nil {
		t.Fatal(err)
	}
	expired := (added.Core.IssuedAt + devicesec.Lease) + 1000
	if err := ep.Touch(expired); err != nil {
		t.Fatal(err)
	}
	if err := ep.Close(); err != nil {
		t.Fatal(err)
	}
	ep, err = OpenEndpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ep.Close()

	// A fresh control envelope, sealed with the current key. Its deadline is
	// valid against the persisted floor; only the lease is expired.
	h := devicesec.Header{Account: g.Core.Account, Domain: g.Core.Domain, Epoch: added.Core.Epoch, State: mustHash(t, added), ContentEpoch: added.Core.ContentEpoch, Purpose: devicesec.Command, Kind: 5, Sender: phone.ID, Machine: machine.ID, Request: "0123456789abcdef", Deadline: expired + 5*60*1000}
	w, err := Seal(secret2, nil, h, commandBody(t), phoneEd)
	if err != nil {
		t.Fatal(err)
	}
	// The wall clock is below the persisted floor, which must not save it.
	if _, err := ep.Accept(w, nil, (added.Core.IssuedAt+devicesec.Lease)-1000, func(devicesec.Header, []byte) (Completion, error) {
		t.Fatal("an expired control envelope was executed")
		return Final(nil), nil
	}); err != devicesec.ErrStale {
		t.Fatalf("expired control envelope = %v, want ErrStale", err)
	}
	if ep.data.Floor < expired {
		t.Fatalf("floor rolled back to %d", ep.data.Floor)
	}
}

func TestTamperingAnySignedStateFieldRejected(t *testing.T) {
	g, pin, phoneEd, phoneX, _ := testGenesis(t)
	secret1 := bytes.Repeat([]byte{0x33}, 32)
	secret2 := bytes.Repeat([]byte{0x55}, 32)
	phone, _ := g.Core.Member(g.Core.AuthorityID)
	machine, _, _ := testMember(t, 0x44, devicesec.Machine)
	added, err := testBuildStateWithRawPrev(g, []devicesec.Member{phone, machine}, nil, secret2, mustPrev(t, secret2, secret1), phoneEd, 1_700_000_100_000)
	if err != nil {
		t.Fatal(err)
	}
	other := "fedcba9876543210fedcba9876543210"
	mutations := map[string]func(s *devicesec.State){
		"account":           func(s *devicesec.State) { s.Core.Account = other },
		"domain":            func(s *devicesec.State) { s.Core.Domain[0] ^= 1 },
		"authority":         func(s *devicesec.State) { s.Core.AuthorityID = other },
		"authority pq hash": func(s *devicesec.State) { s.Core.AuthorityPQHash[0] ^= 1 },
		"recovery key":      func(s *devicesec.State) { s.Core.RecoveryEd[0] ^= 1 },
		"recovery pq hash":  func(s *devicesec.State) { s.Core.RecoveryPQHash[0] ^= 1 },
		"content commit":    func(s *devicesec.State) { s.Core.ContentCommit[0] ^= 1 },
		"parent":            func(s *devicesec.State) { s.Core.Parent[0] ^= 1 },
		"epoch":             func(s *devicesec.State) { s.Core.Epoch++ },
		"content epoch":     func(s *devicesec.State) { s.Core.ContentEpoch++ },
		"issued at":         func(s *devicesec.State) { s.Core.IssuedAt-- },
		"member key":        func(s *devicesec.State) { s.Core.Members[0].XPublic[0] ^= 1 },
		"member mlkem hash": func(s *devicesec.State) { s.Core.Members[0].MLKemPubHash[0] ^= 1 },
		"member kind":       func(s *devicesec.State) { s.Core.Members[0].Kind = devicesec.Machine },
		"removed":           func(s *devicesec.State) { s.Core.Removed = []string{machine.ID} },
		"prev secret":       func(s *devicesec.State) { s.PrevSecret[0] ^= 1 },
	}
	base, err := added.Hash()
	if err != nil {
		t.Fatal(err)
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			s := cloneState(added)
			mutate(&s)
			h, err := s.Hash()
			if err != nil {
				return // already malformed: rejected
			}
			if h == base {
				t.Fatal("field is not covered by the state hash")
			}
			if err := testVerifyTransition(g, s, nil); err == nil {
				t.Fatal("a state with a tampered signed field verified")
			}
		})
	}
	// PQ Grants are authenticated by ContentCommit + HPKE AAD rather than State.Hash.
	for name, mutate := range map[string]func(s *devicesec.State){
		"grant pq enc": func(s *devicesec.State) { s.Grants[0].PQEnc[0] ^= 1 },
		"grant cipher": func(s *devicesec.State) { s.Grants[0].Cipher[0] ^= 1 },
	} {
		t.Run(name, func(t *testing.T) {
			s := cloneState(added)
			for i := range s.Grants {
				if s.Grants[i].Recipient == phone.ID {
					s.Grants = []devicesec.Grant{s.Grants[i]}
					break
				}
			}
			mutate(&s)
			if _, err := testOpenGrant(pin, s, phone.ID, phoneX); err == nil {
				t.Fatal("tampered PQ grant opened")
			}
		})
	}
}

func TestRecoveryStatementRoundTrip(t *testing.T) {
	g, _, phoneEd, _, recovery := testGenesis(t)
	secret := bytes.Repeat([]byte{0x33}, 32)
	newPhone, newPhoneEd, _ := testMember(t, 0x77, devicesec.Client)
	var newRecovery [32]byte
	newRecovery[0] = 0x88
	phone, _ := g.Core.Member(g.Core.AuthorityID)
	_ = phoneEd
	_ = phone
	_, stmt, err := testBuildRecovery(g, newPhone, []devicesec.Member{newPhone}, secret, newPhoneEd, recovery, newRecovery, 1_700_000_200_000)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := stmt.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devicesec.ParseRecoveryStatement(raw); err != nil {
		t.Fatalf("parse: %v", err)
	}
}

func TestAuthorityRotatesRecoveryKeyWithoutRecovery(t *testing.T) {
	g, _, phoneEd, phoneX, oldRecovery := testGenesis(t)
	phone, _ := g.Core.Member(g.Core.AuthorityID)
	_, rotatedRecovery, _ := ed25519.GenerateKey(nil)
	var rotatedPub [32]byte
	copy(rotatedPub[:], rotatedRecovery.Public().(ed25519.PublicKey))
	rotated, err := testBuildRecoveryKeyRotation(g, bytes.Repeat([]byte{0x33}, 32), rotatedPub, phoneEd, 1_700_000_100_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(g, rotated, nil); err != nil {
		t.Fatalf("rotation: %v", err)
	}
	newPhone, newPhoneEd, _ := testMember(t, 0x66, devicesec.Client)
	// The old code cannot sign the next recovery after rotation.
	rec, stmt, err := testBuildRecovery(rotated, newPhone, []devicesec.Member{newPhone}, bytes.Repeat([]byte{0x44}, 32), newPhoneEd, oldRecovery, [32]byte{1}, 1_700_000_200_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(rotated, rec, &stmt); err == nil {
		t.Fatal("old recovery key still authorized a recovery after rotation")
	}
	// The rotated key can, and installs a fresh recovery key of its own.
	var nextRecoveryPub [32]byte
	nextRecoveryPub[0] = 0x22
	rec, stmt, err = testBuildRecovery(rotated, newPhone, []devicesec.Member{newPhone}, bytes.Repeat([]byte{0x44}, 32), newPhoneEd, rotatedRecovery, nextRecoveryPub, 1_700_000_200_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(rotated, rec, &stmt); err != nil {
		t.Fatalf("rotated recovery key: %v", err)
	}
	_ = phone
	_ = phoneX
}

func TestRemovedSetAccumulatesAndCannotBeReadded(t *testing.T) {
	g, _, phoneEd, _, _ := testGenesis(t)
	secret := bytes.Repeat([]byte{0x33}, 32)
	phone, _ := g.Core.Member(g.Core.AuthorityID)
	a, _, _ := testMember(t, 0x44, devicesec.Machine)
	b, _, _ := testMember(t, 0x55, devicesec.Client)
	secret2 := bytes.Repeat([]byte{0x44}, 32)
	added, err := testBuildStateWithRawPrev(g, []devicesec.Member{phone, a, b}, nil, secret2, mustPrev(t, secret2, secret), phoneEd, 1_700_000_100_000)
	if err != nil {
		t.Fatal(err)
	}
	secret3 := bytes.Repeat([]byte{0x55}, 32)
	removedA, err := testBuildStateWithRawPrev(added, []devicesec.Member{phone, b}, []string{a.ID}, secret3, mustPrev(t, secret3, secret2), phoneEd, 1_700_000_200_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(added, removedA, nil); err != nil {
		t.Fatal(err)
	}
	secret4 := bytes.Repeat([]byte{0x66}, 32)
	removedBoth, err := testBuildStateWithRawPrev(removedA, []devicesec.Member{phone}, []string{a.ID, b.ID}, secret4, mustPrev(t, secret4, secret3), phoneEd, 1_700_000_300_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(removedA, removedBoth, nil); err != nil {
		t.Fatalf("accumulated removals: %v", err)
	}
	// Dropping an earlier tombstone is rejected.
	secret5 := bytes.Repeat([]byte{0x77}, 32)
	dropped, err := testBuildStateWithRawPrev(removedA, []devicesec.Member{phone}, []string{b.ID}, secret5, mustPrev(t, secret5, secret3), phoneEd, 1_700_000_300_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(removedA, dropped, nil); err == nil {
		t.Fatal("dropped tombstone accepted")
	}
	// A removed ID cannot return.
	secret6 := bytes.Repeat([]byte{0x88}, 32)
	readd, err := testBuildStateWithRawPrev(removedBoth, []devicesec.Member{phone, a}, []string{a.ID, b.ID}, secret6, mustPrev(t, secret6, secret4), phoneEd, 1_700_000_400_000)
	if err == nil && testVerifyTransition(removedBoth, readd, nil) == nil {
		t.Fatal("removed device re-added")
	}
}

func TestStatesFromTheFutureAreRejected(t *testing.T) {
	now := uint64(time.Now().UnixMilli())
	phone, phoneEd, phoneX := testMember(t, 0x11, devicesec.Client)
	var rec [32]byte
	rec[0] = 1
	secret := bytes.Repeat([]byte{0x22}, 32)
	genesis, err := testBuildGenesis("0123456789abcdef0123456789abcdef", devicesec.Digest("test/domain", []byte("future")), phone, rec, secret, phoneEd, now+10*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	pin, _ := genesis.Pin()
	if _, err := initTestEndpoint("", pin, []devicesec.State{genesis}, []*devicesec.RecoveryStatement{nil}, phone.ID, phoneEd.Seed(), phoneX); err == nil {
		t.Fatal("future genesis accepted")
	}
}
