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

func TestEndpointV3PrefixUpgradeContinuityAndFailClosed(t *testing.T) {
	now := uint64(time.Now().UnixMilli())
	acct := devicesec.ID(randBytes(t, 32))
	var domain devicesec.Hash
	copy(domain[:], randBytes(t, 32))

	phonePub, phonePriv, _ := ed25519.GenerateKey(rand.Reader)
	_, phoneXPub, _ := NewXKey()
	phoneM3, _ := devicesec.NewMember(phonePub, phoneXPub, devicesec.Client)

	machPub, machPriv, _ := ed25519.GenerateKey(rand.Reader)
	machXPriv, machXPub, _ := NewXKey()
	machM3, _ := devicesec.NewMember(machPub, machXPub, devicesec.Machine)

	rec1Pub, _, _ := ed25519.GenerateKey(rand.Reader)
	var rec1 [32]byte
	copy(rec1[:], rec1Pub)

	// Historical v3 genesis (epoch 1) -> v3 add machine (epoch 2).
	secret1 := randBytes(t, 32)
	g := testBuildHistoricalV3State(t, devicesec.Core{
		Version:      devicesec.StateVersionV3,
		Account:      acct,
		Domain:       domain,
		Epoch:        1,
		ContentEpoch: 1,
		IssuedAt:     now - 1000,
		AuthorityID:  phoneM3.ID,
		RecoveryEd:   rec1,
		Members:      []devicesec.Member{phoneM3},
	}, nil, phonePriv)
	pin, err := g.Pin()
	if err != nil {
		t.Fatal(err)
	}
	gh, _ := g.Hash()
	secret2 := randBytes(t, 32)
	prev2, err := devicesec.SealPrevSecret(secret2, secret1, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s2 := testBuildHistoricalV3State(t, devicesec.Core{
		Version:      devicesec.StateVersionV3,
		Account:      acct,
		Domain:       domain,
		Epoch:        2,
		Parent:       gh,
		ContentEpoch: 2,
		IssuedAt:     now - 500,
		AuthorityID:  phoneM3.ID,
		RecoveryEd:   rec1,
		Members:      []devicesec.Member{phoneM3, machM3},
	}, prev2, phonePriv)
	s2h, _ := s2.Hash()

	// Negative: InitEndpointPQ must reject a v3-only chain (head not PQ).
	machMLKEMSeed, _ := pqcrypto.GenerateMLKEM768Seed()
	machMLKEMPub, _ := pqcrypto.MLKEM768PublicKey(machMLKEMSeed)
	if ep, err := InitEndpointPQ("", pin, []devicesec.State{g, s2}, []*devicesec.RecoveryStatement{nil, nil}, machM3.ID, machPriv.Seed(), machXPriv, machMLKEMSeed); err == nil {
		ep.Close()
		t.Fatal("InitEndpointPQ accepted a v3-only head")
	}

	// Build historical 3 -> 4 upgrade state (epoch 3) with real hybrid HPKE grants.
	phoneMLKEMSeed, _ := pqcrypto.GenerateMLKEM768Seed()
	phoneMLKEMPub, _ := pqcrypto.MLKEM768PublicKey(phoneMLKEMSeed)
	phonePQSeed, _ := pqcrypto.GenerateMLDSA65Seed()
	phonePQPub, _ := pqcrypto.MLDSA65PublicKey(phonePQSeed)
	phonePQHash, _ := devicesec.PQPubHashMLDSA65(phonePQPub)
	rec2PQSeed, _ := pqcrypto.GenerateMLDSA65Seed()
	rec2PQPub, _ := pqcrypto.MLDSA65PublicKey(rec2PQSeed)
	rec2PQHash, _ := devicesec.PQPubHashMLDSA65(rec2PQPub)
	rec2EdPub, _, _ := ed25519.GenerateKey(rand.Reader)
	var rec2Ed [32]byte
	copy(rec2Ed[:], rec2EdPub)

	phoneH, _ := devicesec.PQPubHashMLKEM768(phoneMLKEMPub)
	machH, _ := devicesec.PQPubHashMLKEM768(machMLKEMPub)
	phoneM4 := phoneM3
	phoneM4.MLKemPubHash = phoneH
	machM4 := machM3
	machM4.MLKemPubHash = machH

	secret3 := randBytes(t, 32)
	prev3, err := devicesec.SealPrevSecret(secret3, secret2, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	upCore, ch, err := devicesec.PreparePQCore(devicesec.Core{
		Version:         devicesec.StateVersionPQ,
		Account:         acct,
		Domain:          domain,
		Epoch:           3,
		Parent:          s2h,
		ContentEpoch:    3,
		IssuedAt:        now - 100,
		AuthorityID:     phoneM4.ID,
		AuthorityPQHash: phonePQHash,
		RecoveryEd:      rec2Ed,
		RecoveryPQHash:  rec2PQHash,
		Members:         []devicesec.Member{phoneM4, machM4},
	}, secret3)
	if err != nil {
		t.Fatal(err)
	}
	encP, wrapP, err := pqcrypto.HPKEExportSeal(phoneMLKEMPub, phoneXPub, devicesec.GrantHPKEInfo(upCore, ch, phoneM4.ID), []byte(devicesec.PQGrantExportLabel))
	if err != nil {
		t.Fatal(err)
	}
	encM, wrapM, err := pqcrypto.HPKEExportSeal(machMLKEMPub, machXPub, devicesec.GrantHPKEInfo(upCore, ch, machM4.ID), []byte(devicesec.PQGrantExportLabel))
	if err != nil {
		t.Fatal(err)
	}
	upState, err := devicesec.NewStateForCorePQ(upCore, secret3, prev3, map[string]devicesec.PQWrapKeyOutput{
		phoneM4.ID: {Enc: encP, WrapKey: wrapP},
		machM4.ID:  {Enc: encM, WrapKey: wrapM},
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
	upLease, err := BuildLeasePQ(upState, phonePriv, phonePQSeed, now)
	if err != nil {
		t.Fatal(err)
	}

	// Positive: InitEndpointPQ loads already-upgraded v3 -> v3 -> v4 chain with trimmed PQ grant + PQ lease.
	dbPath := filepath.Join(t.TempDir(), "security-v4.db")
	trimmed := upState.TrimGrants(machM4.ID)
	ep, err := InitEndpointPQ(dbPath, pin, []devicesec.State{g, s2, trimmed}, []*devicesec.RecoveryStatement{nil, nil, nil}, machM4.ID, machPriv.Seed(), machXPriv, machMLKEMSeed, upLease)
	if err != nil {
		t.Fatalf("InitEndpointPQ on v3->v3->v4 chain failed: %v", err)
	}
	defer ep.Close()

	// Verify PeerPSK is 32 B and BOTH pre-upgrade v3 content secrets (epochs 2 and 1) are derivable via PrevSecret.
	psk, err := ep.PeerPSK()
	if err != nil || len(psk) != 32 {
		t.Fatalf("PQ PeerPSK = (%d B, %v)", len(psk), err)
	}
	gotS2, err := ep.ContentSecret(2)
	if err != nil || !bytes.Equal(gotS2, secret2) {
		t.Fatalf("historical ContentSecret(2) after PQ upgrade failed: %v", err)
	}
	gotS1, err := ep.ContentSecret(1)
	if err != nil || !bytes.Equal(gotS1, secret1) {
		t.Fatalf("historical ContentSecret(1) after PQ upgrade failed: %v", err)
	}

	// Verify PQBindPayload still produces valid signature.
	gotPub, seq, bindSig, err := ep.PQBindPayload()
	if err != nil || seq != 1 || !bytes.Equal(gotPub, machMLKEMPub) {
		t.Fatalf("PQBindPayload failed: seq=%d err=%v", seq, err)
	}
	var machXPub32 [32]byte
	copy(machXPub32[:], machXPub)
	if !ed25519.Verify(machPub, devicesec.PQBindSigningBytes(acct, machM4.ID, machXPub32, seq, gotPub, nil), bindSig) {
		t.Fatal("pq-bind signature failed verification")
	}

	// Re-open security-v4.db from disk and verify persisted PQ state & lease survive reload.
	ep.Close()
	reopened, err := OpenEndpoint(dbPath)
	if err != nil {
		t.Fatalf("OpenEndpoint after v3->v4 load failed: %v", err)
	}
	defer reopened.Close()
	if err := reopened.CheckLease(now + 10); err != nil {
		t.Fatalf("CheckLease after reload failed: %v", err)
	}
	if _, head, _ := reopened.Snapshot(); !head.Core.IsPQ() {
		t.Fatal("reloaded head is not PQ")
	}

	// Negative: if authority writes wrong MLKemPubHash for machine, Install fails closed.
	wrongMLKEMSeed, _ := pqcrypto.GenerateMLKEM768Seed()
	wrongMLKEMPub, _ := pqcrypto.MLKEM768PublicKey(wrongMLKEMSeed)
	wrongH, _ := devicesec.PQPubHashMLKEM768(wrongMLKEMPub)
	badMach := machM4
	badMach.MLKemPubHash = wrongH
	secretBad := randBytes(t, 32)
	prevBad, _ := devicesec.SealPrevSecret(secretBad, secret3, rand.Reader)
	badCore, badCH, err := devicesec.PreparePQCore(devicesec.Core{
		Version:         devicesec.StateVersionPQ,
		Account:         acct,
		Domain:          domain,
		Epoch:           4,
		Parent:          upH,
		ContentEpoch:    4,
		IssuedAt:        now + 20,
		AuthorityID:     phoneM4.ID,
		AuthorityPQHash: upCore.AuthorityPQHash,
		RecoveryEd:      rec2Ed,
		RecoveryPQHash:  upCore.RecoveryPQHash,
		Members:         []devicesec.Member{phoneM4, badMach},
	}, secretBad)
	if err != nil {
		t.Fatal(err)
	}
	encP4, wrapP4, _ := pqcrypto.HPKEExportSeal(phoneMLKEMPub, phoneXPub, devicesec.GrantHPKEInfo(badCore, badCH, phoneM4.ID), []byte(devicesec.PQGrantExportLabel))
	encM4, wrapM4, _ := pqcrypto.HPKEExportSeal(wrongMLKEMPub, machXPub, devicesec.GrantHPKEInfo(badCore, badCH, machM4.ID), []byte(devicesec.PQGrantExportLabel))
	badState, err := devicesec.NewStateForCorePQ(badCore, secretBad, prevBad, map[string]devicesec.PQWrapKeyOutput{
		phoneM4.ID: {Enc: encP4, WrapKey: wrapP4},
		machM4.ID:  {Enc: encM4, WrapKey: wrapM4},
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

	// Positive: a valid subsequent 4 -> 4 transition installs cleanly on the upgraded endpoint without wiping.
	extraEdPub, _, _ := ed25519.GenerateKey(rand.Reader)
	_, extraXPub, _ := NewXKey()
	_, extraMLKEMPub, _ := NewMLKEM768Key()
	extraM, err := devicesec.NewMemberPQ(extraEdPub, extraXPub, extraMLKEMPub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}
	secret4 := randBytes(t, 32)
	s4, err := BuildPairStatePQ(upState, extraM, map[string][]byte{
		phoneM4.ID: phoneMLKEMPub,
		machM4.ID:  machMLKEMPub,
		extraM.ID:  extraMLKEMPub,
	}, secret3, secret4, phonePriv, phonePQSeed, now+30)
	if err != nil {
		t.Fatal(err)
	}
	l4, err := BuildLeasePQ(s4, phonePriv, phonePQSeed, now+30)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.InstallWithLease([]devicesec.State{s4.TrimGrants(machM4.ID)}, []*devicesec.RecoveryStatement{nil}, &l4, now+40); err != nil {
		t.Fatalf("subsequent 4->4 InstallWithLease failed: %v", err)
	}
	if got, err := reopened.ContentSecret(4); err != nil || !bytes.Equal(got, secret4) {
		t.Fatalf("ContentSecret(4) after 4->4 transition failed: %v", err)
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
