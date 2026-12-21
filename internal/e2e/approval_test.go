package e2e

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/pqcrypto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func TestApprovalRejectsSignatureAndIdentitySubstitution(t *testing.T) {
	signer := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, 32))
	mldsaSeed, err := pqcrypto.GenerateMLDSA65Seed()
	if err != nil {
		t.Fatal(err)
	}
	mldsaPub, err := pqcrypto.MLDSA65PublicKey(mldsaSeed)
	if err != nil {
		t.Fatal(err)
	}
	candidate := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{2}, 32)).Public().(ed25519.PublicKey)
	raw, sig, pqSig, err := NewPairApprovalPQ("11111111111111111111111111111111", "22222222222222222222222222222222", signer, mldsaSeed, candidate, pb.DeviceKind_DEVICE_KIND_CLIENT, 4102444800000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPairApproval(raw, sig); err != nil {
		t.Fatal(err)
	}
	if !devicesec.VerifyMLDSA65(mldsaPub, raw, devicesec.PQPairApprovalCtx, pqSig) {
		t.Fatal("PQ approval signature failed to verify")
	}
	for _, change := range []func(*pb.PairApproval){
		func(a *pb.PairApproval) { a.CandidateDevicePublicKey[0] ^= 1 },
		func(a *pb.PairApproval) { a.CandidateKind = pb.DeviceKind_DEVICE_KIND_MACHINE },
		func(a *pb.PairApproval) { a.PairingId = "33333333333333333333333333333333" },
		func(a *pb.PairApproval) { a.AccountId = "33333333333333333333333333333333" },
		func(a *pb.PairApproval) { a.ExpiresMs++ },
	} {
		a, _ := VerifyPairApproval(raw, sig)
		change(a)
		changed, _ := proto.Marshal(a)
		if _, err := VerifyPairApproval(changed, sig); err == nil {
			t.Fatal("substituted approval verified")
		}
		if devicesec.VerifyMLDSA65(mldsaPub, changed, devicesec.PQPairApprovalCtx, pqSig) {
			t.Fatal("substituted approval verified under PQ signature")
		}
	}
	initKey, err := NewPairKeyPQ()
	if err != nil {
		t.Fatal(err)
	}
	trust := bytes.Repeat([]byte{0x42}, 96)
	var rI [32]byte
	_, _ = rand.Read(rI[:])
	commit := devicesec.PairPQCommit(initKey.Public(), trust, rI)
	devX := bytes.Repeat([]byte{0x07}, 32)
	devMLKEM := bytes.Repeat([]byte{0x09}, devicesec.MLKEM768PublicKeySize)
	enc := bytes.Repeat([]byte{0x0b}, devicesec.MLKEM768HybridEncSize)
	first := devicesec.PairPQTranscript("pair", commit, initKey.Public(), trust, enc, 2, candidate, devX, devMLKEM)
	candidate[0] ^= 1
	second := devicesec.PairPQTranscript("pair", commit, initKey.Public(), trust, enc, 2, candidate, devX, devMLKEM)
	if bytes.Equal(first, second) {
		t.Fatal("PQ SAS transcript is not bound to the permanent signing identity")
	}
}

// Fixed synthetic identities, never deployment keys. Other client languages
// independently verify these signed approval bytes.
func TestPairApprovalVectors(t *testing.T) {
	const path = "testdata/pair-approval-vectors.json"
	stored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]string
	if err := json.Unmarshal(stored, &values); err != nil {
		t.Fatal(err)
	}
	signerSeed, candidateSeed, root := bytes.Repeat([]byte{0x11}, 32), bytes.Repeat([]byte{0x22}, 32), bytes.Repeat([]byte{0x33}, 32)
	signer := ed25519.NewKeyFromSeed(signerSeed)
	candidate := ed25519.NewKeyFromSeed(candidateSeed)
	keys, _ := Derive(root)
	a := &pb.PairApproval{AccountId: AccountID(keys.AccountPublicKey()), PairingId: "0123456789abcdef0123456789abcdef", ApproverDeviceId: DeviceID(signer.Public().(ed25519.PublicKey)), ApproverPublicKey: signer.Public().(ed25519.PublicKey), CandidateDevicePublicKey: candidate.Public().(ed25519.PublicKey), CandidateKind: pb.DeviceKind_DEVICE_KIND_CLIENT, ExpiresMs: 4102444800000, Nonce: bytes.Repeat([]byte{0x44}, 16)}
	raw, _ := proto.MarshalOptions{Deterministic: true}.Marshal(a)
	sig := ed25519.Sign(signer, append([]byte(PairApprovalContext), raw...))
	if hex.EncodeToString(raw) != values["approval"] {
		t.Fatalf("approval bytes mismatch")
	}
	if hex.EncodeToString(sig) != values["signature"] {
		t.Fatalf("approval signature mismatch")
	}
	if _, err := VerifyPairApproval(raw, sig); err != nil {
		t.Fatalf("VerifyPairApproval failed: %v", err)
	}
}
