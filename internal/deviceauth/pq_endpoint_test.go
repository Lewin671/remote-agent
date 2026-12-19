package deviceauth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"testing"
	"time"

	"github.com/Lewin671/remote-agent/internal/pqcrypto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

func TestEndpointInPlaceV3ToPQUpgradeAndFailClosed(t *testing.T) {
	now := uint64(time.Now().UnixMilli())
	acct := devicesec.ID(randBytes(t, 32))
	var domain devicesec.Hash
	copy(domain[:], randBytes(t, 32))

	phonePub, phonePriv, _ := ed25519.GenerateKey(rand.Reader)
	_, phoneXPub, _ := NewXKey()
	phoneM, _ := devicesec.NewMember(phonePub, phoneXPub, devicesec.Client)

	machPub, machPriv, _ := ed25519.GenerateKey(rand.Reader)
	machXPriv, machXPub, _ := NewXKey()
	machM, _ := devicesec.NewMember(machPub, machXPub, devicesec.Machine)

	rec1Pub, _, _ := ed25519.GenerateKey(rand.Reader)
	var rec1 [32]byte
	copy(rec1[:], rec1Pub)

	secret1 := randBytes(t, 32)
	g, err := BuildGenesis(acct, domain, phoneM, rec1, secret1, phonePriv, now)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := g.Pin()
	if err != nil {
		t.Fatal(err)
	}
	secret2 := randBytes(t, 32)
	s2, err := BuildPairState(g, machM, machXPub, secret1, secret2, phonePriv, now+10)
	if err != nil {
		t.Fatal(err)
	}
	l2, err := BuildLease(s2, phonePriv, now+20)
	if err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(t.TempDir(), "security-v4.db")
	ep, err := InitEndpoint(dbPath, pin, []devicesec.State{g, s2}, []*devicesec.RecoveryStatement{nil, nil}, machM.ID, machPriv.Seed(), machXPriv, l2)
	if err != nil {
		t.Fatal(err)
	}
	defer ep.Close()

	// On v3 head, PeerPSK must be nil.
	if psk, err := ep.PeerPSK(); err != nil || psk != nil {
		t.Fatalf("v3 PeerPSK = (%v, %v), want (nil, nil)", psk, err)
	}

	// Device auto-generates ML-KEM seed and signs pq-bind.
	machMLKEMPub, seq, bindSig, err := ep.PQBindPayload()
	if err != nil || seq != 1 || len(machMLKEMPub) != devicesec.MLKEM768PublicKeySize {
		t.Fatalf("PQBindPayload failed: seq=%d err=%v", seq, err)
	}
	var machXPub32 [32]byte
	copy(machXPub32[:], machXPub)
	if !ed25519.Verify(machPub, devicesec.PQBindSigningBytes(acct, machM.ID, machXPub32, seq, machMLKEMPub, nil), bindSig) {
		t.Fatal("pq-bind signature failed verification")
	}

	// Build 3 -> 4 upgrade state with real hybrid HPKE grants.
	phoneMLKEMSeed, _ := pqcrypto.GenerateMLKEM768Seed()
	phoneMLKEMPub, _ := pqcrypto.MLKEM768PublicKey(phoneMLKEMSeed)
	phonePQSeed, _ := pqcrypto.GenerateMLDSA65Seed()
	phonePQPub, _ := pqcrypto.MLDSA65PublicKey(phonePQSeed)
	rec2PQSeed, _ := pqcrypto.GenerateMLDSA65Seed()
	rec2PQPub, _ := pqcrypto.MLDSA65PublicKey(rec2PQSeed)
	rec2EdPub, _, _ := ed25519.GenerateKey(rand.Reader)
	var rec2Ed [32]byte
	copy(rec2Ed[:], rec2EdPub)

	phoneH, _ := devicesec.PQPubHashMLKEM768(phoneMLKEMPub)
	machH, _ := devicesec.PQPubHashMLKEM768(machMLKEMPub)
	secret3 := randBytes(t, 32)
	prev3, err := devicesec.SealPrevSecret(secret3, secret2, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	upCore, ch, err := devicesec.NewPQUpgradeCore(s2, map[string]devicesec.Hash{
		phoneM.ID: phoneH,
		machM.ID:  machH,
	}, phonePQPub, rec2PQPub, rec2Ed, secret3, now+30)
	if err != nil {
		t.Fatal(err)
	}
	encP, wrapP, err := pqcrypto.HPKEExportSeal(phoneMLKEMPub, phoneXPub, devicesec.GrantHPKEInfo(upCore, ch, phoneM.ID), []byte(devicesec.PQGrantExportLabel))
	if err != nil {
		t.Fatal(err)
	}
	encM, wrapM, err := pqcrypto.HPKEExportSeal(machMLKEMPub, machXPub, devicesec.GrantHPKEInfo(upCore, ch, machM.ID), []byte(devicesec.PQGrantExportLabel))
	if err != nil {
		t.Fatal(err)
	}
	upState, err := devicesec.NewStateForCorePQ(upCore, secret3, prev3, map[string]devicesec.PQWrapKeyOutput{
		phoneM.ID: {Enc: encP, WrapKey: wrapP},
		machM.ID:  {Enc: encM, WrapKey: wrapM},
	}, phonePQPub, rec2PQPub)
	if err != nil {
		t.Fatal(err)
	}
	upSB, _ := upState.SigningBytes()
	upH, _ := upState.Hash()
	upState.Signature = ed25519.Sign(phonePriv, upSB)
	upState.PQSignature, err = pqcrypto.MLDSA65Sign(phonePQSeed, upH[:], devicesec.PQStateSigContext)
	if err != nil {
		t.Fatal(err)
	}
	upLease, err := BuildLeasePQ(upState, phonePriv, phonePQSeed, now+40)
	if err != nil {
		t.Fatal(err)
	}

	// Install trimmed PQ state (only machine's 1 grant) + PQ lease.
	trimmed := upState.TrimGrants(machM.ID)
	if err := ep.InstallWithLease([]devicesec.State{trimmed}, []*devicesec.RecoveryStatement{nil}, &upLease, now+50); err != nil {
		t.Fatalf("InstallWithLease 3->4 failed: %v", err)
	}

	// Verify PeerPSK is now 32 B and pre-upgrade ContentEpoch 2 secret is still readable.
	psk, err := ep.PeerPSK()
	if err != nil || len(psk) != 32 {
		t.Fatalf("PQ PeerPSK = (%d B, %v)", len(psk), err)
	}
	gotS2, err := ep.ContentSecret(2)
	if err != nil || !bytes.Equal(gotS2, secret2) {
		t.Fatalf("historical ContentSecret(2) after PQ upgrade failed: %v", err)
	}

	// Re-open security-v4.db from disk and verify persisted PQ state & lease survive reload.
	ep.Close()
	reopened, err := OpenEndpoint(dbPath)
	if err != nil {
		t.Fatalf("OpenEndpoint after PQ upgrade failed: %v", err)
	}
	defer reopened.Close()
	if err := reopened.CheckLease(now + 60); err != nil {
		t.Fatalf("CheckLease after reload failed: %v", err)
	}
	if _, head, _ := reopened.Snapshot(); !head.Core.IsPQ() {
		t.Fatal("reloaded head is not PQ")
	}

	// Negative: if authority writes wrong MLKemPubHash for machine, Install fails closed.
	wrongMLKEMSeed, _ := pqcrypto.GenerateMLKEM768Seed()
	wrongMLKEMPub, _ := pqcrypto.MLKEM768PublicKey(wrongMLKEMSeed)
	wrongH, _ := devicesec.PQPubHashMLKEM768(wrongMLKEMPub)
	badMach := machM
	badMach.MLKemPubHash = wrongH
	badPhone := phoneM
	badPhone.MLKemPubHash = phoneH
	secret4 := randBytes(t, 32)
	prev4, _ := devicesec.SealPrevSecret(secret4, secret3, rand.Reader)
	badCore, badCH, err := devicesec.PreparePQCore(devicesec.Core{
		Version:         devicesec.StateVersionPQ,
		Account:         acct,
		Domain:          domain,
		Epoch:           4,
		Parent:          upH,
		ContentEpoch:    4,
		IssuedAt:        now + 70,
		AuthorityID:     phoneM.ID,
		AuthorityPQHash: upCore.AuthorityPQHash,
		RecoveryEd:      rec2Ed,
		RecoveryPQHash:  upCore.RecoveryPQHash,
		Members:         []devicesec.Member{badPhone, badMach},
	}, secret4)
	if err != nil {
		t.Fatal(err)
	}
	encP4, wrapP4, _ := pqcrypto.HPKEExportSeal(phoneMLKEMPub, phoneXPub, devicesec.GrantHPKEInfo(badCore, badCH, phoneM.ID), []byte(devicesec.PQGrantExportLabel))
	encM4, wrapM4, _ := pqcrypto.HPKEExportSeal(wrongMLKEMPub, machXPub, devicesec.GrantHPKEInfo(badCore, badCH, machM.ID), []byte(devicesec.PQGrantExportLabel))
	badState, err := devicesec.NewStateForCorePQ(badCore, secret4, prev4, map[string]devicesec.PQWrapKeyOutput{
		phoneM.ID: {Enc: encP4, WrapKey: wrapP4},
		machM.ID:  {Enc: encM4, WrapKey: wrapM4},
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	bsb, _ := badState.SigningBytes()
	bh, _ := badState.Hash()
	badState.Signature = ed25519.Sign(phonePriv, bsb)
	badState.PQSignature, _ = pqcrypto.MLDSA65Sign(phonePQSeed, bh[:], devicesec.PQStateSigContext)
	if err := reopened.Install([]devicesec.State{badState}, []*devicesec.RecoveryStatement{nil}); err == nil {
		t.Fatal("accepted PQ state with mismatched machine MLKemPubHash")
	}
}

func randBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}
