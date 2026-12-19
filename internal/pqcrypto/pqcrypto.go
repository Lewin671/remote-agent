// Package pqcrypto provides ML-DSA-65 (FIPS 204) and hybrid MLKEM768-X25519
// HPKE ExportOnly helpers for main-module binaries (server, daemon, CLI).
// It registers the ML-DSA-65 verifier with shared/devicesec during init.
package pqcrypto

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/mlkem"
	"crypto/rand"
	"errors"

	"github.com/Lewin671/remote-agent/shared/devicesec"
	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
)

var errInvalidInput = errors.New("pqcrypto: invalid key or parameter size")

func init() {
	devicesec.RegisterPQVerifier(VerifyMLDSA65)
}

// VerifyMLDSA65 verifies a FIPS 204 ML-DSA-65 signature with explicit context.
func VerifyMLDSA65(publicKey, message []byte, context string, signature []byte) bool {
	if len(publicKey) != mldsa65.PublicKeySize || len(signature) != mldsa65.SignatureSize || len(context) > devicesec.MLDSA65MaxContextSize {
		return false
	}
	var pk mldsa65.PublicKey
	if err := pk.UnmarshalBinary(publicKey); err != nil {
		return false
	}
	return mldsa65.Verify(&pk, message, []byte(context), signature)
}

// MLDSA65PublicKey returns the 1952-byte ML-DSA-65 public key derived from a 32-byte seed.
func MLDSA65PublicKey(seed []byte) ([]byte, error) {
	if len(seed) != mldsa65.SeedSize {
		return nil, errInvalidInput
	}
	var s [mldsa65.SeedSize]byte
	copy(s[:], seed)
	pk, _ := mldsa65.NewKeyFromSeed(&s)
	clear(s[:])
	return pk.Bytes(), nil
}

// MLDSA65Sign produces a deterministic 3309-byte FIPS 204 ML-DSA-65 signature.
func MLDSA65Sign(seed, message []byte, context string) ([]byte, error) {
	if len(seed) != mldsa65.SeedSize || len(context) > devicesec.MLDSA65MaxContextSize {
		return nil, errInvalidInput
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

// GenerateMLDSA65Seed draws a fresh 32-byte ML-DSA-65 seed.
func GenerateMLDSA65Seed() ([]byte, error) {
	seed := make([]byte, mldsa65.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	return seed, nil
}

// GenerateMLKEM768Seed draws a fresh 64-byte ML-KEM-768 seed.
func GenerateMLKEM768Seed() ([]byte, error) {
	seed := make([]byte, mlkem.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	return seed, nil
}

// MLKEM768PublicKey returns the 1184-byte ML-KEM-768 encapsulation key for a 64-byte seed.
func MLKEM768PublicKey(seed []byte) ([]byte, error) {
	if len(seed) != mlkem.SeedSize {
		return nil, errInvalidInput
	}
	dk, err := mlkem.NewDecapsulationKey768(seed)
	if err != nil {
		return nil, err
	}
	return dk.EncapsulationKey().Bytes(), nil
}

// HybridPublicKey validates and builds the 1216-byte MLKEM768-X25519 public key
// in Go stdlib crypto/hpke layout (mlkemPub[1184] || xPub[32]).
func HybridPublicKey(mlkemPub, xPub []byte) ([]byte, error) {
	if len(mlkemPub) != mlkem.EncapsulationKeySize768 || len(xPub) != 32 {
		return nil, errInvalidInput
	}
	ek, err := mlkem.NewEncapsulationKey768(mlkemPub)
	if err != nil {
		return nil, err
	}
	xp, err := ecdh.X25519().NewPublicKey(xPub)
	if err != nil {
		return nil, err
	}
	pub, err := hpke.NewHybridPublicKey(ek, xp)
	if err != nil {
		return nil, err
	}
	return pub.Bytes(), nil
}

// HPKEExportSeal runs MLKEM768-X25519 / HKDF-SHA256 / ExportOnly encapsulation
// and returns (enc[1120], exportedKey[32]). Accepts either a 1216-byte hybrid
// public key (with xPub empty) or separate (mlkemPub[1184], xPub[32]).
func HPKEExportSeal(mlkemOrHybridPub, xPub, info, exportLabel []byte) (enc, exportedKey []byte, err error) {
	var pub hpke.PublicKey
	switch {
	case len(mlkemOrHybridPub) == devicesec.MLKEM768HybridPublicSize && len(xPub) == 0:
		pub, err = hpke.MLKEM768X25519().NewPublicKey(mlkemOrHybridPub)
	case len(mlkemOrHybridPub) == mlkem.EncapsulationKeySize768 && len(xPub) == 32:
		var ek *mlkem.EncapsulationKey768
		ek, err = mlkem.NewEncapsulationKey768(mlkemOrHybridPub)
		if err != nil {
			return nil, nil, err
		}
		var xp *ecdh.PublicKey
		xp, err = ecdh.X25519().NewPublicKey(xPub)
		if err != nil {
			return nil, nil, err
		}
		pub, err = hpke.NewHybridPublicKey(ek, xp)
	default:
		return nil, nil, errInvalidInput
	}
	if err != nil {
		return nil, nil, err
	}
	enc, sender, err := hpke.NewSender(pub, hpke.HKDFSHA256(), hpke.ExportOnly(), info)
	if err != nil {
		return nil, nil, err
	}
	key, err := sender.Export(string(exportLabel), 32)
	if err != nil {
		return nil, nil, err
	}
	return bytes.Clone(enc), bytes.Clone(key), nil
}

// HPKEExportOpen runs MLKEM768-X25519 / HKDF-SHA256 / ExportOnly decapsulation
// using the recipient's 64-byte ML-KEM-768 seed and 32-byte X25519 private key.
func HPKEExportOpen(mlkemSeed, xPrivate, enc, info, exportLabel []byte) ([]byte, error) {
	if len(mlkemSeed) != mlkem.SeedSize || len(xPrivate) != 32 || len(enc) != devicesec.MLKEM768HybridEncSize {
		return nil, errInvalidInput
	}
	dk, err := mlkem.NewDecapsulationKey768(mlkemSeed)
	if err != nil {
		return nil, err
	}
	xk, err := ecdh.X25519().NewPrivateKey(xPrivate)
	if err != nil {
		return nil, err
	}
	priv, err := hpke.NewHybridPrivateKey(dk, xk)
	if err != nil {
		return nil, err
	}
	rec, err := hpke.NewRecipient(enc, priv, hpke.HKDFSHA256(), hpke.ExportOnly(), info)
	if err != nil {
		return nil, err
	}
	key, err := rec.Export(string(exportLabel), 32)
	if err != nil {
		return nil, err
	}
	return bytes.Clone(key), nil
}
