package deviceauth

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"

	"github.com/Lewin671/remote-agent/internal/pqcrypto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// The daemon holds its private keys in memory, so it completes every step
// shared/devicesec leaves to the caller synchronously: hybrid MLKEM768-X25519
// HPKE via internal/pqcrypto for content grants, crypto/rand for nonces, and
// ed25519.Sign for signatures.

// XPublic derives the public half of an X25519 private key.
func XPublic(private []byte) ([]byte, error) {
	k, err := ecdh.X25519().NewPrivateKey(private)
	if err != nil {
		return nil, devicesec.ErrInvalid
	}
	return k.PublicKey().Bytes(), nil
}

func NewXKey() (private, public []byte, err error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	return k.Bytes(), k.PublicKey().Bytes(), nil
}

// OpenGrantPQ opens a PQ state's content grant using the member's 32-byte X25519
// private key and 64-byte ML-KEM-768 seed, enforcing both MLKemPubHash self-check
// and Core.ContentCommit verification.
func OpenGrantPQ(pin devicesec.Pin, s devicesec.State, id string, xPrivate, mlkemSeed []byte) ([]byte, error) {
	mlkemPub, err := pqcrypto.MLKEM768PublicKey(mlkemSeed)
	if err != nil {
		return nil, devicesec.ErrUntrusted
	}
	enc, info, _, err := pin.PQGrantChallenge(s, id, mlkemPub)
	if err != nil {
		return nil, err
	}
	wrapKey, err := pqcrypto.HPKEExportOpen(mlkemSeed, xPrivate, enc, info, []byte(devicesec.PQGrantExportLabel))
	if err != nil {
		return nil, devicesec.ErrUntrusted
	}
	defer clear(wrapKey)
	return pin.OpenGrantWithWrapKey(s, id, mlkemPub, wrapKey)
}

// BuildLeasePQ issues head's PQ dual-signed lease, signed by head's authority Ed25519 + ML-DSA-65 keys.
func BuildLeasePQ(head devicesec.State, edSigner ed25519.PrivateKey, mldsaSeed []byte, now uint64) (devicesec.LeaseCertificate, error) {
	if !head.Core.IsPQ() {
		return devicesec.LeaseCertificate{}, devicesec.ErrInvalid
	}
	m, ok := head.Core.Member(head.Core.AuthorityID)
	if !ok || !signedBy(edSigner, m.EdPublic[:]) {
		return devicesec.LeaseCertificate{}, devicesec.ErrUntrusted
	}
	l, err := devicesec.NewLease(head, now)
	if err != nil {
		return l, err
	}
	b, err := l.SigningBytes()
	if err != nil {
		return l, err
	}
	l.Signature = ed25519.Sign(edSigner, b)
	pqSig, err := pqcrypto.MLDSA65Sign(mldsaSeed, b, devicesec.PQLeaseContext)
	if err != nil {
		return devicesec.LeaseCertificate{}, err
	}
	l.PQSignature = pqSig
	return l, nil
}

func signedBy(signer ed25519.PrivateKey, public []byte) bool {
	return len(signer) == ed25519.PrivateKeySize && bytes.Equal(signer.Public().(ed25519.PublicKey), public)
}

// Seal encrypts plain for h and signs the origin as h.Sender.
func Seal(secret, sessionSeed []byte, h devicesec.Header, plain []byte, writer ed25519.PrivateKey) (devicesec.Ciphertext, error) {
	if len(writer) != ed25519.PrivateKeySize || devicesec.ID(writer.Public().(ed25519.PublicKey)) != h.Sender {
		return devicesec.Ciphertext{}, devicesec.ErrInvalid
	}
	c, err := devicesec.NewCiphertext(secret, sessionSeed, h, plain, rand.Reader)
	if err != nil {
		return c, err
	}
	b, err := c.OriginBytes()
	if err != nil {
		return c, err
	}
	c.Origin = ed25519.Sign(writer, b)
	return c, nil
}

// OpenEnvelope verifies and decrypts like Ciphertext.Open, then checks the
// plaintext is a well-formed body for the header.
func OpenEnvelope(c devicesec.Ciphertext, secret, sessionSeed []byte, s, head devicesec.State, live bool, now uint64) (devicesec.Header, []byte, error) {
	h, plain, err := c.Open(secret, sessionSeed, s, head, live, now)
	if err != nil {
		return h, nil, err
	}
	if err := ValidateBody(h, plain); err != nil {
		return h, nil, err
	}
	return h, plain, nil
}
