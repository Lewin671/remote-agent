// Package pqverify is the single controlled clientcore gateway for
// github.com/cloudflare/circl/sign/mldsa/mldsa65 (FIPS 204).
// It never generates randomness or calls mldsa65.GenerateKey; key seeds are
// supplied by the host shell.
package pqverify

import (
	"errors"

	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
)

var errBadInput = errors.New("pqverify: invalid ML-DSA-65 input")

func init() {
	devicesec.RegisterPQVerifier(Verify)
}

// Verify checks a FIPS 204 ML-DSA-65 signature with explicit context.
func Verify(publicKey, message []byte, context string, signature []byte) bool {
	if len(publicKey) != mldsa65.PublicKeySize || len(signature) != mldsa65.SignatureSize || len(context) > devicesec.MLDSA65MaxContextSize {
		return false
	}
	var pk mldsa65.PublicKey
	if err := pk.UnmarshalBinary(publicKey); err != nil {
		return false
	}
	return mldsa65.Verify(&pk, message, []byte(context), signature)
}

// PublicKeyFromSeed derives the 1952-byte ML-DSA-65 public key from a 32-byte seed.
func PublicKeyFromSeed(seed []byte) ([]byte, error) {
	if len(seed) != mldsa65.SeedSize {
		return nil, errBadInput
	}
	var s [mldsa65.SeedSize]byte
	copy(s[:], seed)
	pk, _ := mldsa65.NewKeyFromSeed(&s)
	clear(s[:])
	return pk.Bytes(), nil
}

// SignWithSeed produces a deterministic 3309-byte FIPS 204 ML-DSA-65 signature.
func SignWithSeed(seed, message []byte, context string) ([]byte, error) {
	if len(seed) != mldsa65.SeedSize || len(context) > devicesec.MLDSA65MaxContextSize {
		return nil, errBadInput
	}
	var s [mldsa65.SeedSize]byte
	copy(s[:], seed)
	_, sk := mldsa65.NewKeyFromSeed(&s)
	clear(s[:])
	sig := make([]byte, mldsa65.SignatureSize)
	if err := mldsa65.SignTo(sk, message, []byte(context), false, sig); err != nil {
		return nil, err
	}
	return sig, nil
}
