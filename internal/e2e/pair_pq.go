package e2e

import (
	"crypto/ecdh"
	"crypto/rand"
	"errors"

	"github.com/Lewin671/remote-agent/internal/pqcrypto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// ErrPairKey means the other side's pairing key or ciphertext is unusable.
var ErrPairKey = errors.New("e2e: bad pairing key")

// PairKeyPQ is the initiator's ephemeral MLKEM768-X25519 keypair for PQ pairing.
type PairKeyPQ struct {
	mlkemSeed []byte
	xPriv     *ecdh.PrivateKey
	pub       []byte // 1216 B: mlkemPub[1184] || xPub[32]
}

// NewPairKeyPQ creates a fresh ephemeral MLKEM768-X25519 keypair.
func NewPairKeyPQ() (*PairKeyPQ, error) {
	mlkemSeed, err := pqcrypto.GenerateMLKEM768Seed()
	if err != nil {
		return nil, err
	}
	mlkemPub, err := pqcrypto.MLKEM768PublicKey(mlkemSeed)
	if err != nil {
		return nil, err
	}
	xPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	pub, err := pqcrypto.HybridPublicKey(mlkemPub, xPriv.PublicKey().Bytes())
	if err != nil {
		return nil, err
	}
	return &PairKeyPQ{mlkemSeed: mlkemSeed, xPriv: xPriv, pub: pub}, nil
}

// Public returns the 1216-byte MLKEM768-X25519 public key.
func (k *PairKeyPQ) Public() []byte { return append([]byte(nil), k.pub...) }

// Decapsulate recovers the 32-byte exported pairing shared secret ss from enc[1120].
func (k *PairKeyPQ) Decapsulate(enc, info []byte) ([]byte, error) {
	ss, err := pqcrypto.HPKEExportOpen(k.mlkemSeed, k.xPriv.Bytes(), enc, info, []byte(devicesec.PQPairExportLabel))
	if err != nil {
		return nil, ErrPairKey
	}
	return ss, nil
}

// EncapsulatePairPQ encapsulates to the initiator's 1216-byte hybrid public key pkI,
// returning (enc[1120], ss[32]).
func EncapsulatePairPQ(pkI, info []byte) (enc, ss []byte, err error) {
	enc, ss, err = pqcrypto.HPKEExportSeal(pkI, nil, info, []byte(devicesec.PQPairExportLabel))
	if err != nil {
		return nil, nil, ErrPairKey
	}
	return enc, ss, nil
}
