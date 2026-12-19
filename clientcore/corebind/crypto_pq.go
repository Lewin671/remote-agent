package corebind

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/mlkem"
	"errors"

	"github.com/Lewin671/remote-agent/clientcore/pqverify"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

var errBadPQInput = errors.New("corebind: invalid post-quantum crypto input")

// MLKEM768PublicKey derives the 1184-byte ML-KEM-768 encapsulation key from a 64-byte seed.
func MLKEM768PublicKey(seed []byte) ([]byte, error) {
	s := bytes.Clone(seed)
	if len(s) != mlkem.SeedSize {
		return nil, errBadPQInput
	}
	dk, err := mlkem.NewDecapsulationKey768(s)
	clear(s)
	if err != nil {
		return nil, err
	}
	return dk.EncapsulationKey().Bytes(), nil
}

// MLDSA65PublicKey derives the 1952-byte ML-DSA-65 public key from a 32-byte seed.
func MLDSA65PublicKey(seed []byte) ([]byte, error) {
	s := bytes.Clone(seed)
	defer clear(s)
	return pqverify.PublicKeyFromSeed(s)
}

// MLDSA65Sign signs message under FIPS 204 ML-DSA-65 with explicit context using a 32-byte seed.
func MLDSA65Sign(seed, message []byte, context string) ([]byte, error) {
	s := bytes.Clone(seed)
	defer clear(s)
	return pqverify.SignWithSeed(s, bytes.Clone(message), context)
}

// HPKEHybridPublicKey validates and builds the 1216-byte MLKEM768-X25519 public key
// (mlkemPub[1184] || xPub[32]) matching Go stdlib crypto/hpke.MLKEM768X25519().
func HPKEHybridPublicKey(mlkemPub, xPub []byte) ([]byte, error) {
	if len(mlkemPub) != mlkem.EncapsulationKeySize768 || len(xPub) != 32 {
		return nil, errBadPQInput
	}
	ek, err := mlkem.NewEncapsulationKey768(bytes.Clone(mlkemPub))
	if err != nil {
		return nil, err
	}
	xp, err := ecdh.X25519().NewPublicKey(bytes.Clone(xPub))
	if err != nil {
		return nil, err
	}
	pub, err := hpke.NewHybridPublicKey(ek, xp)
	if err != nil {
		return nil, err
	}
	return pub.Bytes(), nil
}

// HPKEHybridExportSeal performs MLKEM768-X25519 / HKDF-SHA256 / ExportOnly encapsulation
// and returns 1152 bytes: enc[1120] || exportedKey[32].
// Accepts either a 1216-byte hybrid public key (with xPub empty) or separate (mlkemPub[1184], xPub[32]).
func HPKEHybridExportSeal(mlkemOrHybridPub, xPub, info, exportLabel []byte) ([]byte, error) {
	var (
		pub hpke.PublicKey
		err error
	)
	switch {
	case len(mlkemOrHybridPub) == devicesec.MLKEM768HybridPublicSize && len(xPub) == 0:
		pub, err = hpke.MLKEM768X25519().NewPublicKey(bytes.Clone(mlkemOrHybridPub))
	case len(mlkemOrHybridPub) == mlkem.EncapsulationKeySize768 && len(xPub) == 32:
		var ek *mlkem.EncapsulationKey768
		ek, err = mlkem.NewEncapsulationKey768(bytes.Clone(mlkemOrHybridPub))
		if err != nil {
			return nil, err
		}
		var xp *ecdh.PublicKey
		xp, err = ecdh.X25519().NewPublicKey(bytes.Clone(xPub))
		if err != nil {
			return nil, err
		}
		pub, err = hpke.NewHybridPublicKey(ek, xp)
	default:
		return nil, errBadPQInput
	}
	if err != nil {
		return nil, err
	}
	enc, sender, err := hpke.NewSender(pub, hpke.HKDFSHA256(), hpke.ExportOnly(), bytes.Clone(info))
	if err != nil {
		return nil, err
	}
	key, err := sender.Export(string(exportLabel), 32)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(enc)+len(key))
	copy(out, enc)
	copy(out[len(enc):], key)
	return out, nil
}

// HPKEHybridExportOpen decapsulates a 1120-byte MLKEM768-X25519 enc using a 64-byte
// ML-KEM-768 seed and 32-byte X25519 private key, returning the 32-byte exported key.
func HPKEHybridExportOpen(mlkemSeed, xPrivate, enc, info, exportLabel []byte) ([]byte, error) {
	ms := bytes.Clone(mlkemSeed)
	defer clear(ms)
	xp := bytes.Clone(xPrivate)
	defer clear(xp)
	if len(ms) != mlkem.SeedSize || len(xp) != 32 || len(enc) != devicesec.MLKEM768HybridEncSize {
		return nil, errBadPQInput
	}
	dk, err := mlkem.NewDecapsulationKey768(ms)
	if err != nil {
		return nil, err
	}
	xk, err := ecdh.X25519().NewPrivateKey(xp)
	if err != nil {
		return nil, err
	}
	priv, err := hpke.NewHybridPrivateKey(dk, xk)
	if err != nil {
		return nil, err
	}
	rec, err := hpke.NewRecipient(bytes.Clone(enc), priv, hpke.HKDFSHA256(), hpke.ExportOnly(), bytes.Clone(info))
	if err != nil {
		return nil, err
	}
	return rec.Export(string(exportLabel), 32)
}

// precomputedX25519Exchanger plugs a host-computed X25519 shared secret
// (such as a non-extractable WebCrypto deriveBits result) into stdlib
// hpke.NewHybridPrivateKey without writing a custom KEM combiner.
type precomputedX25519Exchanger struct {
	pub      *ecdh.PublicKey
	wantPeer []byte
	shared   []byte
}

func (e *precomputedX25519Exchanger) PublicKey() *ecdh.PublicKey { return e.pub }
func (e *precomputedX25519Exchanger) Curve() ecdh.Curve          { return ecdh.X25519() }
func (e *precomputedX25519Exchanger) ECDH(peer *ecdh.PublicKey) ([]byte, error) {
	if peer == nil || !bytes.Equal(peer.Bytes(), e.wantPeer) || len(e.shared) != 32 {
		return nil, errBadPQInput
	}
	return bytes.Clone(e.shared), nil
}

// HPKEHybridExportOpenWithDH decapsulates a 1120-byte MLKEM768-X25519 enc using
// a 64-byte ML-KEM-768 seed and a host-computed X25519 shared secret over enc[1088:1120].
func HPKEHybridExportOpenWithDH(mlkemSeed, xPublic, expectedPeerX, precomputedDH, enc, info, exportLabel []byte) ([]byte, error) {
	ms := bytes.Clone(mlkemSeed)
	defer clear(ms)
	dh := bytes.Clone(precomputedDH)
	defer clear(dh)
	if len(ms) != mlkem.SeedSize || len(xPublic) != 32 || len(expectedPeerX) != 32 || len(dh) != 32 || len(enc) != devicesec.MLKEM768HybridEncSize {
		return nil, errBadPQInput
	}
	dk, err := mlkem.NewDecapsulationKey768(ms)
	if err != nil {
		return nil, err
	}
	pub, err := ecdh.X25519().NewPublicKey(bytes.Clone(xPublic))
	if err != nil {
		return nil, err
	}
	priv, err := hpke.NewHybridPrivateKey(dk, &precomputedX25519Exchanger{
		pub:      pub,
		wantPeer: bytes.Clone(expectedPeerX),
		shared:   dh,
	})
	if err != nil {
		return nil, err
	}
	rec, err := hpke.NewRecipient(bytes.Clone(enc), priv, hpke.HKDFSHA256(), hpke.ExportOnly(), bytes.Clone(info))
	if err != nil {
		return nil, err
	}
	return rec.Export(string(exportLabel), 32)
}
