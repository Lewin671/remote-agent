// Package e2e implements the end-to-end encryption shared by the daemon and
// the clients: key derivation from the account root key, sealing and
// opening envelopes, and device signatures.
//
// Only standard primitives are used: HKDF-SHA256, AES-256-GCM and Ed25519.
// The web client implements the same scheme with WebCrypto; the test
// vectors in testdata keep the two in step.
package e2e

import (
	"bytes"
	"compress/flate"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	_ "github.com/Lewin671/remote-agent/internal/pqcrypto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

// Version is the classic pairing envelope format; VersionPQ is the PQ pairing
// envelope format (DEFLATE-compressed PairingPayload carrying approval_pq_signature).
const (
	Version   = 1
	VersionPQ = 2
)

// Signature contexts. Each signed message starts with its context so that a
// signature for one purpose never verifies for another.
const (
	RegisterContext = devicesec.RegisterContext
	LoginContext    = devicesec.LoginContext
)

// KeySize is the size of the root key and of every derived key.
const KeySize = 32

// Keys contains the account signing key pair. Content keys belong to deviceauth.
type Keys struct{ Account ed25519.PrivateKey }

// Derive computes the keys of the account with root key root.
func Derive(root []byte) (*Keys, error) {
	if len(root) != KeySize {
		return nil, fmt.Errorf("root key must be %d bytes", KeySize)
	}
	seed, err := devicesec.DeriveAccountSignSeed(root)
	if err != nil {
		return nil, err
	}
	return &Keys{Account: ed25519.NewKeyFromSeed(seed)}, nil
}

// AccountPublicKey returns the public half of the account key.
func (k *Keys) AccountPublicKey() ed25519.PublicKey {
	return k.Account.Public().(ed25519.PublicKey)
}

// NewKey returns a random key, used for root and session keys.
func NewKey() []byte {
	b := make([]byte, KeySize)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// DeviceID identifies a device by its Ed25519 public key.
func DeviceID(pub ed25519.PublicKey) string { return devicesec.ID(pub) }

// AccountID identifies an account by its account public key, in the same
// way: a relay derives it, no client names it.
func AccountID(pub ed25519.PublicKey) string { return DeviceID(pub) }

// MaxUnpacked bounds compressed pairing payloads accepted by Open.
const MaxUnpacked = 64 << 20

// unpack inflates a raw DEFLATE payload up to MaxUnpacked bytes.
func unpack(packed []byte) ([]byte, error) {
	r := flate.NewReader(bytes.NewReader(packed))
	defer r.Close()
	out, err := io.ReadAll(io.LimitReader(r, MaxUnpacked+1))
	if err != nil || len(out) > MaxUnpacked {
		return nil, ErrOpen
	}
	return out, nil
}

func packDeflate(plain []byte) ([]byte, error) {
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(plain); err != nil {
		_ = w.Close()
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Seal encrypts plaintext under key, authenticating h as additional data.
// Only pairing uses this envelope; current content uses deviceauth.
func Seal(key []byte, h *pb.Header, plaintext []byte) (*pb.Envelope, error) {
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return sealWithNonce(key, h, plaintext, nonce)
}

// SealPQ encrypts plaintext under key with VersionPQ (2) and DEFLATE compression.
func SealPQ(key []byte, h *pb.Header, plaintext []byte) (*pb.Envelope, error) {
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	hCopy := proto.CloneOf(h)
	hCopy.Version = VersionPQ
	return sealWithNonce(key, hCopy, plaintext, nonce)
}

func sealWithNonce(key []byte, h *pb.Header, plaintext, nonce []byte) (*pb.Envelope, error) {
	if h.Kind != pb.PayloadKind_PAYLOAD_KIND_PAIRING {
		return nil, ErrVersion
	}
	h = proto.CloneOf(h)
	if h.Version == 0 {
		h.Version = Version
	}
	body := plaintext
	if h.Version == VersionPQ {
		packed, err := packDeflate(plaintext)
		if err != nil {
			return nil, err
		}
		body = packed
		h.Compression = pb.Compression_COMPRESSION_DEFLATE
	} else {
		h.Compression = pb.Compression_COMPRESSION_NONE
	}

	header, err := proto.MarshalOptions{Deterministic: true}.Marshal(h)
	if err != nil {
		return nil, err
	}
	aead, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	return &pb.Envelope{Header: header, Nonce: nonce, Ciphertext: aead.Seal(nil, nonce, body, header)}, nil
}

// SealMessage marshals m and seals it.
func SealMessage(key []byte, h *pb.Header, m proto.Message) (*pb.Envelope, error) {
	b, err := proto.Marshal(m)
	if err != nil {
		return nil, err
	}
	return Seal(key, h, b)
}

// SealMessagePQ marshals m and seals it with VersionPQ (2) and DEFLATE compression.
func SealMessagePQ(key []byte, h *pb.Header, m proto.Message) (*pb.Envelope, error) {
	b, err := proto.Marshal(m)
	if err != nil {
		return nil, err
	}
	return SealPQ(key, h, b)
}

// Errors from Open. They never include content.
var (
	ErrOpen    = errors.New("e2e: envelope does not open")
	ErrVersion = errors.New("e2e: unsupported envelope version")
	ErrPlace   = errors.New("e2e: envelope header does not match where it was found")
)

// Open authenticates and decrypts env, and unpacks a packed payload. It
// returns the header exactly as sealed; the caller must check it with
// Expect.
func Open(key []byte, env *pb.Envelope) (*pb.Header, []byte, error) {
	if env == nil || len(env.Nonce) != 12 {
		return nil, nil, ErrOpen
	}
	aead, err := newGCM(key)
	if err != nil {
		return nil, nil, err
	}
	plaintext, err := aead.Open(nil, env.Nonce, env.Ciphertext, env.Header)
	if err != nil {
		return nil, nil, ErrOpen
	}
	h := &pb.Header{}
	if err := proto.Unmarshal(env.Header, h); err != nil {
		return nil, nil, ErrOpen
	}
	if (h.Version != Version && h.Version != VersionPQ) || h.Kind != pb.PayloadKind_PAYLOAD_KIND_PAIRING {
		return nil, nil, ErrVersion
	}
	switch h.Compression {
	case pb.Compression_COMPRESSION_NONE:
	case pb.Compression_COMPRESSION_DEFLATE:
		if plaintext, err = unpack(plaintext); err != nil {
			return nil, nil, err
		}
	default:
		return nil, nil, ErrOpen
	}
	return h, plaintext, nil
}

// OpenExpectedVersion opens env and strictly requires h.Version == wantVersion.
func OpenExpectedVersion(key []byte, env *pb.Envelope, wantVersion uint32) (*pb.Header, []byte, error) {
	h, b, err := Open(key, env)
	if err != nil {
		return nil, nil, err
	}
	if h.Version != wantVersion {
		return nil, nil, ErrVersion
	}
	return h, b, nil
}

// OpenMessage opens env into m and checks its header against want.
func OpenMessage(key []byte, env *pb.Envelope, want *pb.Header, m proto.Message) (*pb.Header, error) {
	h, b, err := Open(key, env)
	if err != nil {
		return nil, err
	}
	if err := Expect(h, want); err != nil {
		return nil, err
	}
	if err := proto.Unmarshal(b, m); err != nil {
		return nil, ErrOpen
	}
	return h, nil
}

// OpenMessageExpectedVersion opens env into m and strictly requires h.Version == wantVersion.
func OpenMessageExpectedVersion(key []byte, env *pb.Envelope, want *pb.Header, wantVersion uint32, m proto.Message) (*pb.Header, error) {
	h, b, err := OpenExpectedVersion(key, env, wantVersion)
	if err != nil {
		return nil, err
	}
	if err := Expect(h, want); err != nil {
		return nil, err
	}
	if err := proto.Unmarshal(b, m); err != nil {
		return nil, ErrOpen
	}
	return h, nil
}

// Expect checks that h has every field set in want. Zero fields in want
// are not checked, except kind, which must always match.
func Expect(h, want *pb.Header) error {
	switch {
	case h.Kind != want.Kind,
		want.MachineId != "" && h.MachineId != want.MachineId,
		want.SessionId != "" && h.SessionId != want.SessionId,
		want.Seq != 0 && h.Seq != want.Seq,
		want.RequestId != "" && h.RequestId != want.RequestId,
		want.Sender != "" && h.Sender != want.Sender:
		return ErrPlace
	}
	return nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("key must be %d bytes", KeySize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Secret is what a new device needs to join the account: the root key and
// the server. Its text form is "ra1.<root key>.<server URL>", both parts
// base64url without padding. It grants full access and must be handled
// like a password.
type Secret struct {
	Root   []byte
	Server string
}

const secretPrefix = "ra1."

func (s Secret) String() string {
	enc := base64.RawURLEncoding
	return secretPrefix + enc.EncodeToString(s.Root) + "." + enc.EncodeToString([]byte(s.Server))
}

// ParseSecret parses the text form of a Secret.
func ParseSecret(text string) (Secret, error) {
	bad := errors.New("not a remote-agent account secret")
	rest, ok := strings.CutPrefix(strings.TrimSpace(text), secretPrefix)
	if !ok {
		return Secret{}, bad
	}
	a, b, ok := strings.Cut(rest, ".")
	if !ok {
		return Secret{}, bad
	}
	enc := base64.RawURLEncoding
	root, err1 := enc.DecodeString(a)
	server, err2 := enc.DecodeString(b)
	if err1 != nil || err2 != nil || len(root) != KeySize || len(server) == 0 {
		return Secret{}, bad
	}
	return Secret{Root: root, Server: string(server)}, nil
}

// SignRegistration signs a serialized DeviceRegistration with the account key.
func (k *Keys) SignRegistration(registration []byte) []byte {
	return ed25519.Sign(k.Account, append([]byte(RegisterContext), registration...))
}

// VerifyRegistration checks an account signature over a registration.
func VerifyRegistration(account ed25519.PublicKey, registration, sig []byte) bool {
	return len(account) == ed25519.PublicKeySize &&
		ed25519.Verify(account, append([]byte(RegisterContext), registration...), sig)
}

// SignLogin signs a login challenge with a device key.
func SignLogin(device ed25519.PrivateKey, challenge []byte) []byte {
	return ed25519.Sign(device, append([]byte(LoginContext), challenge...))
}

// VerifyLogin checks a device signature over a login challenge.
func VerifyLogin(device ed25519.PublicKey, challenge, sig []byte) bool {
	return len(device) == ed25519.PublicKeySize &&
		ed25519.Verify(device, append([]byte(LoginContext), challenge...), sig)
}
