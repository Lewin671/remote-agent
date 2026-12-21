package deviceauth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	"github.com/Lewin671/remote-agent/shared/devicesec"
)

func testMember(t *testing.T, seed byte, kind devicesec.Kind) (devicesec.Member, ed25519.PrivateKey, []byte) {
	t.Helper()
	ed := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, 32))
	x, xpub, err := NewXKey()
	if err != nil {
		t.Fatal(err)
	}
	_, mlkemPub := testMLKemForEdSeed(ed.Seed())
	testMLDSAForEd(ed)
	m, err := devicesec.NewMemberPQ(ed.Public().(ed25519.PublicKey), xpub, mlkemPub, kind)
	if err != nil {
		t.Fatal(err)
	}
	return m, ed, x
}

func testGenesis(t *testing.T) (devicesec.State, devicesec.Pin, ed25519.PrivateKey, []byte, ed25519.PrivateKey) {
	t.Helper()
	phone, phoneEd, phoneX := testMember(t, 0x11, devicesec.Client)
	recovery := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x22}, 32))
	var recoveryPub [32]byte
	copy(recoveryPub[:], recovery.Public().(ed25519.PublicKey))
	secret := bytes.Repeat([]byte{0x33}, 32)
	domain := devicesec.Digest("test/domain", []byte("one"))
	g, err := testBuildGenesis("0123456789abcdef0123456789abcdef", domain, phone, recoveryPub, secret, phoneEd, 1_700_000_000_000)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := g.Pin()
	if err != nil || pin.VerifyGenesis(g) != nil {
		t.Fatalf("genesis: %v", err)
	}
	return g, pin, phoneEd, phoneX, recovery
}

func TestGenesisRenewalAddAndRemove(t *testing.T) {
	g, pin, phoneEd, phoneX, recovery := testGenesis(t)
	secret := bytes.Repeat([]byte{0x33}, 32)
	phone, _ := g.Core.Member(g.Core.AuthorityID)

	lease, err := testBuildLease(g, phoneEd, 1_700_000_100_000)
	if err != nil || testVerifyLease(lease, g) != nil {
		t.Fatalf("lease: %v", err)
	}
	renewed := g

	machine, machineEd, machineX := testMember(t, 0x44, devicesec.Machine)
	added, err := testBuildStateWithRawPrev(renewed, []devicesec.Member{phone, machine}, nil, bytes.Repeat([]byte{0x55}, 32), mustPrev(t, bytes.Repeat([]byte{0x55}, 32), secret), phoneEd, 1_700_000_200_000)
	if err != nil || testVerifyTransition(renewed, added, nil) != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := testOpenGrant(pin, added, machine.ID, machineX); err != nil {
		t.Fatalf("machine grant: %v", err)
	}
	if _, err := testOpenGrant(pin, added, phone.ID, phoneX); err != nil {
		t.Fatalf("phone grant: %v", err)
	}
	_ = machineEd

	removed, err := testBuildStateWithRawPrev(added, []devicesec.Member{phone}, []string{machine.ID}, bytes.Repeat([]byte{0x66}, 32), mustPrev(t, bytes.Repeat([]byte{0x66}, 32), bytes.Repeat([]byte{0x55}, 32)), phoneEd, 1_700_000_300_000)
	if err != nil || testVerifyTransition(added, removed, nil) != nil {
		t.Fatalf("remove: %v", err)
	}

	// Recovery must remove the old authority.
	newPhone, newPhoneEd, _ := testMember(t, 0x77, devicesec.Client)
	var newRecoveryPub [32]byte
	newRecoveryPub[0] = 0x88

	rec, st, err := testBuildRecovery(removed, newPhone, []devicesec.Member{newPhone}, bytes.Repeat([]byte{0x99}, 32), newPhoneEd, recovery, newRecoveryPub, 1_700_000_400_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(removed, rec, &st); err != nil {
		t.Fatalf("recovery transition: %v", err)
	}
	if len(rec.PrevSecret) != 0 {
		t.Fatal("recovery must not carry PrevSecret")
	}
}

func mustPrev(t *testing.T, newSecret, oldSecret []byte) []byte {
	t.Helper()
	p, err := devicesec.SealPrevSecret(newSecret, oldSecret, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPrevSecretIsSigned(t *testing.T) {
	g, _, phoneEd, _, _ := testGenesis(t)
	secret := bytes.Repeat([]byte{0x33}, 32)
	nextSecret := bytes.Repeat([]byte{0xaa}, 32)
	machine, _, _ := testMember(t, 0x44, devicesec.Machine)
	phone, _ := g.Core.Member(g.Core.AuthorityID)
	prev := mustPrev(t, nextSecret, secret)
	s, err := testBuildStateWithRawPrev(g, []devicesec.Member{machine, phone}, nil, nextSecret, prev, phoneEd, 1_700_000_100_000)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := s.Hash()
	s.PrevSecret[20] ^= 1
	after, _ := s.Hash()
	if before == after {
		t.Fatal("PrevSecret is not covered by the state hash")
	}
	if testVerifyTransition(g, s, nil) == nil {
		t.Fatal("a state with a modified PrevSecret verified")
	}
}

func TestBuildPairState(t *testing.T) {
	g, pin, phoneEd, phoneX, _ := testGenesis(t)
	secret := bytes.Repeat([]byte{0x33}, 32)
	phone, _ := g.Core.Member(g.Core.AuthorityID)
	if _, err := testOpenGrant(pin, g, phone.ID, phoneX); err != nil {
		t.Fatal(err)
	}
	candidate, _, _ := testMember(t, 0x44, devicesec.Machine)
	next, err := testBuildPairState(g, candidate, candidate.XPublic[:], secret, bytes.Repeat([]byte{0x55}, 32), phoneEd, 1_700_000_100_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(g, next, nil); err != nil {
		t.Fatal(err)
	}
	_ = phone
}

// A member added after an earlier removal keeps the cumulative Removed list and is accepted.
func TestAddAfterRemoveKeepsTheRemovedSet(t *testing.T) {
	g, _, phoneEd, _, _ := testGenesis(t)
	phone, _ := g.Core.Member(g.Core.AuthorityID)
	first, firstEd, _ := testMember(t, 0x51, devicesec.Machine)
	added, err := testBuildPairState(g, first, first.XPublic[:], bytes.Repeat([]byte{0x33}, 32), bytes.Repeat([]byte{0x55}, 32), phoneEd, 1_700_000_100_000)
	if err != nil {
		t.Fatal(err)
	}
	removed, err := testBuildStateWithRawPrev(added, []devicesec.Member{phone}, []string{first.ID}, bytes.Repeat([]byte{0x66}, 32), mustPrev(t, bytes.Repeat([]byte{0x66}, 32), bytes.Repeat([]byte{0x55}, 32)), phoneEd, 1_700_000_200_000)
	if err != nil {
		t.Fatal(err)
	}
	second, _, _ := testMember(t, 0x52, devicesec.Machine)
	_ = firstEd
	readded, err := testBuildPairState(removed, second, second.XPublic[:], bytes.Repeat([]byte{0x66}, 32), bytes.Repeat([]byte{0x77}, 32), phoneEd, 1_700_000_300_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := testVerifyTransition(removed, readded, nil); err != nil {
		t.Fatalf("add after remove: %v", err)
	}
	if got := readded.Core.Removed; len(got) != 1 || got[0] != first.ID {
		t.Fatalf("removed set %v", got)
	}
}
