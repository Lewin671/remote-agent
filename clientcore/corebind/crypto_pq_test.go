package corebind

import (
	"bytes"
	"crypto/ecdh"
	"crypto/mlkem"
	"crypto/rand"
	"testing"

	"github.com/Lewin671/remote-agent/shared/devicesec"
)

func TestPQCryptoGateways(t *testing.T) {
	mldsaSeed := make([]byte, devicesec.MLDSA65SeedSize)
	if _, err := rand.Read(mldsaSeed); err != nil {
		t.Fatal(err)
	}
	mldsaPub, err := MLDSA65PublicKey(mldsaSeed)
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("pq-gateway-test-msg")
	sig, err := MLDSA65Sign(mldsaSeed, msg, "ra-pq/state-sig")
	if err != nil {
		t.Fatal(err)
	}
	if !devicesec.VerifyMLDSA65(mldsaPub, msg, "ra-pq/state-sig", sig) {
		t.Fatal("VerifyMLDSA65 failed for corebind MLDSA65Sign output")
	}
	if devicesec.VerifyMLDSA65(mldsaPub, msg, "ra-pq/lease", sig) {
		t.Fatal("VerifyMLDSA65 accepted wrong context")
	}

	mlkemSeed := make([]byte, mlkem.SeedSize)
	if _, err := rand.Read(mlkemSeed); err != nil {
		t.Fatal(err)
	}
	mlkemPub, err := MLKEM768PublicKey(mlkemSeed)
	if err != nil {
		t.Fatal(err)
	}
	xPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hybridPub, err := HPKEHybridPublicKey(mlkemPub, xPriv.PublicKey().Bytes())
	if err != nil {
		t.Fatal(err)
	}
	info := []byte("ra-pq/grant-hpke\x00corebind")
	label := []byte("ra-pq/grant-wrap\x00")
	sealed, err := HPKEHybridExportSeal(hybridPub, nil, info, label)
	if err != nil {
		t.Fatal(err)
	}
	if len(sealed) != devicesec.MLKEM768HybridEncSize+32 {
		t.Fatalf("sealed len = %d", len(sealed))
	}
	enc, keySeal := sealed[:devicesec.MLKEM768HybridEncSize], sealed[devicesec.MLKEM768HybridEncSize:]

	keyOpen, err := HPKEHybridExportOpen(mlkemSeed, xPriv.Bytes(), enc, info, label)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(keySeal, keyOpen) {
		t.Fatal("HPKEHybridExportOpen mismatch")
	}

	// Verify Web path: precomputed X25519 DH over enc[1088:1120] plugged into hpke.NewHybridPrivateKey.
	ctX := enc[devicesec.MLKEM768CiphertextSize:]
	peerX, err := ecdh.X25519().NewPublicKey(ctX)
	if err != nil {
		t.Fatal(err)
	}
	ssT, err := xPriv.ECDH(peerX)
	if err != nil {
		t.Fatal(err)
	}
	keyOpenDH, err := HPKEHybridExportOpenWithDH(mlkemSeed, xPriv.PublicKey().Bytes(), ctX, ssT, enc, info, label)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(keySeal, keyOpenDH) {
		t.Fatal("HPKEHybridExportOpenWithDH mismatch")
	}
}
