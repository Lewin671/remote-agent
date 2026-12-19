package pqcrypto

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"testing"

	"github.com/Lewin671/remote-agent/shared/devicesec"
)

func TestMLDSA65RoundTripAndNegative(t *testing.T) {
	seed, err := GenerateMLDSA65Seed()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := MLDSA65PublicKey(seed)
	if err != nil {
		t.Fatal(err)
	}
	if len(pub) != devicesec.MLDSA65PublicKeySize {
		t.Fatalf("pub len = %d, want %d", len(pub), devicesec.MLDSA65PublicKeySize)
	}
	msg := []byte("state-hash-bytes-32-length-check")
	ctx := "ra-pq/state-sig"
	sig, err := MLDSA65Sign(seed, msg, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sig) != devicesec.MLDSA65SignatureSize {
		t.Fatalf("sig len = %d, want %d", len(sig), devicesec.MLDSA65SignatureSize)
	}
	if !devicesec.VerifyMLDSA65(pub, msg, ctx, sig) {
		t.Fatal("devicesec.VerifyMLDSA65 rejected valid signature")
	}
	if devicesec.VerifyMLDSA65(pub, msg, "ra-pq/lease", sig) {
		t.Fatal("accepted signature under wrong FIPS 204 context")
	}
	badSig := bytes.Clone(sig)
	badSig[0] ^= 0xff
	if devicesec.VerifyMLDSA65(pub, msg, ctx, badSig) {
		t.Fatal("accepted tampered signature")
	}
}

func TestHPKEHybridExportRoundTrip(t *testing.T) {
	mlkemSeed, err := GenerateMLKEM768Seed()
	if err != nil {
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
	info := []byte("ra-pq/grant-hpke\x00test")
	label := []byte("ra-pq/grant-wrap\x00")
	enc, key1, err := HPKEExportSeal(mlkemPub, xPriv.PublicKey().Bytes(), info, label)
	if err != nil {
		t.Fatal(err)
	}
	if len(enc) != devicesec.MLKEM768HybridEncSize || len(key1) != 32 {
		t.Fatalf("unexpected enc/key sizes: %d / %d", len(enc), len(key1))
	}
	key2, err := HPKEExportOpen(mlkemSeed, xPriv.Bytes(), enc, info, label)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(key1, key2) {
		t.Fatal("exported keys mismatch")
	}
	keyWrongInfo, err := HPKEExportOpen(mlkemSeed, xPriv.Bytes(), enc, []byte("wrong-info"), label)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(key1, keyWrongInfo) {
		t.Fatal("wrong info yielded identical exported key")
	}
}
