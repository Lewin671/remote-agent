package devicesec

import (
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"io"
	"strings"
)

// Purpose is separate from the protobuf payload kind.
type Purpose uint32

const (
	Event           Purpose = 1
	SessionMeta     Purpose = 2
	SessionKey      Purpose = 3
	MachineMeta     Purpose = 4
	Command         Purpose = 5
	Result          Purpose = 6
	TerminalOutput  Purpose = 7
	TerminalInput   Purpose = 8
	Notify          Purpose = 10
	Image           Purpose = 11
	Prefs           Purpose = 12
	DeviceMeta      Purpose = 13
	TerminalResize  Purpose = 14
	TerminalHistory Purpose = 15
	SessionSnapshot Purpose = 16

	PurposeSessionSnapshot = SessionSnapshot
)

// Kind is the payload kind a header with this purpose must carry.
func (p Purpose) Kind() uint32 {
	switch p {
	case TerminalResize, TerminalHistory:
		return 8
	case SessionSnapshot:
		return 14
	case Event, SessionMeta, SessionKey, MachineMeta, Command, Result, TerminalOutput, TerminalInput, Notify, Image, Prefs, DeviceMeta:
		return uint32(p)
	}
	return 0
}
func (p Purpose) Mutable() bool {
	return p == SessionMeta || p == MachineMeta || p == DeviceMeta || p == Prefs
}
func (p Purpose) Control() bool {
	return p == Command || p == TerminalInput || p == TerminalResize || p == TerminalHistory
}
func (p Purpose) sessionKey() bool {
	return p == Event || p == Image || p == TerminalOutput || p == TerminalInput || p == TerminalResize || p == TerminalHistory || p == SessionSnapshot
}
func (p Purpose) UsesSessionSeed() bool {
	return p.sessionKey()
}

type Header struct {
	Account      string
	Domain       Hash
	Epoch        uint64
	State        Hash
	ContentEpoch uint64
	Sender       string
	Kind         uint32
	Purpose      Purpose
	Machine      string
	Session      string
	Request      string
	Seq          uint64
	Deadline     uint64
	Compression  uint32
}

func (h Header) validate() error {
	if !deviceID(h.Account) || h.Domain == (Hash{}) || h.Epoch == 0 || h.State == (Hash{}) || h.ContentEpoch == 0 || h.ContentEpoch > h.Epoch || !deviceID(h.Sender) || h.Kind == 0 || h.Kind != h.Purpose.Kind() || h.Compression > 1 || h.Machine != "" && !deviceID(h.Machine) || h.Session != "" && !validID(h.Session) || h.Request != "" && !validID(h.Request) {
		return ErrInvalid
	}
	switch h.Purpose {
	case Prefs:
		if h.Request != "project-prefs" || h.Machine != "" || h.Session != "" || h.Seq == 0 {
			return ErrInvalid
		}
	case DeviceMeta:
		if !deviceID(h.Request) || h.Machine != "" || h.Session != "" || h.Seq == 0 {
			return ErrInvalid
		}
	case MachineMeta:
		if h.Machine == "" || h.Session != "" || h.Request != "" || h.Seq == 0 {
			return ErrInvalid
		}
	case SessionMeta, SessionKey, Event, SessionSnapshot:
		if h.Machine == "" || h.Session == "" || h.Request != "" || h.Seq == 0 {
			return ErrInvalid
		}
	case Command, Result:
		if h.Machine == "" || len(h.Request) < 16 {
			return ErrInvalid
		}
	case TerminalInput, TerminalResize, TerminalHistory, TerminalOutput:
		if h.Machine == "" || h.Session == "" || len(h.Request) < 16 || h.Seq == 0 {
			return ErrInvalid
		}
	case Image:
		if h.Machine == "" || h.Session == "" || h.Request == "" {
			return ErrInvalid
		}
	case Notify:
		if h.Machine == "" || h.Request == "" || h.Session == "" && !strings.HasPrefix(h.Request, "disk:") {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	if h.Purpose.Control() && h.Deadline == 0 {
		return ErrInvalid
	}
	return nil
}
func (h Header) MarshalBinary() ([]byte, error) {
	if err := h.validate(); err != nil {
		return nil, err
	}
	size := 4 + 4 + len(h.Account) + 32 + 8 + 32 + 8 + 4 + len(h.Sender) + 4 + 4 + 4 + len(h.Machine) + 4 + len(h.Session) + 4 + len(h.Request) + 8 + 8 + 4
	e := Encoder{B: make([]byte, 0, size)}
	e.U32(Version)
	e.Str(h.Account)
	e.Raw(h.Domain[:])
	e.U64(h.Epoch)
	e.Raw(h.State[:])
	e.U64(h.ContentEpoch)
	e.Str(h.Sender)
	e.U32(h.Kind)
	e.U32(uint32(h.Purpose))
	e.Str(h.Machine)
	e.Str(h.Session)
	e.Str(h.Request)
	e.U64(h.Seq)
	e.U64(h.Deadline)
	e.U32(h.Compression)
	return e.B, nil
}
func ParseHeader(b []byte) (h Header, err error) {
	if len(b) > MaxHeaderBytes {
		return h, ErrInvalid
	}
	d := decoder{b: b}
	if d.u32() != Version {
		return h, ErrInvalid
	}
	h.Account = d.str()
	h.Domain = d.hash()
	h.Epoch = d.u64()
	h.State = d.hash()
	h.ContentEpoch = d.u64()
	h.Sender = d.str()
	h.Kind = d.u32()
	h.Purpose = Purpose(d.u32())
	h.Machine = d.str()
	h.Session = d.str()
	h.Request = d.str()
	h.Seq = d.u64()
	h.Deadline = d.u64()
	h.Compression = d.u32()
	if d.done() != nil {
		return h, ErrInvalid
	}
	return h, h.validate()
}

// Scope checks ownership from the state the sender claims.
func (h Header) Scope(s State) error {
	sh, err := s.Hash()
	if err != nil {
		return err
	}
	return h.ScopeWithHash(s, sh)
}

// ScopeWithHash checks ownership using a precomputed hash of s.
func (h Header) ScopeWithHash(s State, sh Hash) error {
	if h.Account != s.Core.Account || h.Domain != s.Core.Domain || h.State != sh || h.Epoch != s.Core.Epoch || h.ContentEpoch != s.Core.ContentEpoch {
		return ErrStale
	}
	writer, ok := s.Core.Member(h.Sender)
	if !ok {
		return ErrUntrusted
	}
	if h.Machine != "" {
		m, ok := s.Core.Member(h.Machine)
		if !ok || m.Kind != Machine {
			return ErrUntrusted
		}
	}
	switch h.Purpose {
	case DeviceMeta:
		if h.Sender != h.Request {
			return ErrUntrusted
		}
		m, ok := s.Core.Member(h.Request)
		if !ok || m.Kind != Client {
			return ErrUntrusted
		}
	case Prefs:
		if writer.Kind != Client {
			return ErrUntrusted
		}
	case Command, TerminalInput, TerminalResize, TerminalHistory:
		if writer.Kind != Client {
			return ErrUntrusted
		}
	default:
		if writer.Kind != Machine || writer.ID != h.Machine {
			return ErrUntrusted
		}
	}
	return nil
}

func DeriveKey(secret, sessionSeed []byte, h Header) ([]byte, error) {
	purposeKey, err := DerivePurposeKey(secret, h)
	if err != nil {
		return nil, err
	}
	defer clear(purposeKey)
	return DeriveKeyFromPurposeKey(purposeKey, sessionSeed, h)
}

func DeriveKeyFromPurposeKey(purposeKey, sessionSeed []byte, h Header) ([]byte, error) {
	if len(purposeKey) != 32 || h.validate() != nil {
		return nil, ErrInvalid
	}
	var salt []byte
	if h.Purpose.sessionKey() {
		if len(sessionSeed) != 32 {
			return nil, ErrInvalid
		}
		salt = sessionSeed
	}
	size := len("ra3/content-key\x00") + 4 + len(h.Account) + 32 + 8 + 32 + 8 + 4 + 4 + len(h.Sender) + 4 + len(h.Machine) + 4 + len(h.Session) + 4 + len(h.Request) + 8
	buf := make([]byte, 0, size)
	buf = append(buf, "ra3/content-key\x00"...)
	e := Encoder{B: buf}
	e.Str(h.Account)
	e.Raw(h.Domain[:])
	e.U64(h.Epoch)
	e.Raw(h.State[:])
	e.U64(h.ContentEpoch)
	e.U32(uint32(h.Purpose))
	e.Str(h.Sender)
	e.Str(h.Machine)
	e.Str(h.Session)
	e.Str(h.Request)
	e.U64(h.Seq)
	return hkdf.Key(sha256.New, purposeKey, salt, string(e.B), 32)
}

type Ciphertext struct {
	Header []byte
	Nonce  []byte
	Cipher []byte
	Origin []byte
}

type Wire = Ciphertext

func (c Ciphertext) checkLengths() error {
	if len(c.Header) > MaxHeaderBytes || len(c.Nonce) != 12 || len(c.Cipher) < 16 || len(c.Cipher) > MaxCipherBytes {
		return ErrInvalid
	}
	return nil
}

func (c Ciphertext) validate() error {
	if err := c.checkLengths(); err != nil || len(c.Origin) != 64 {
		return ErrInvalid
	}
	return nil
}

func (c Ciphertext) commitmentHash() Hash {
	h := sha256.New()
	var lenBuf [4]byte
	writeLP := func(b []byte) {
		n := uint32(len(b))
		lenBuf[0] = byte(n >> 24)
		lenBuf[1] = byte(n >> 16)
		lenBuf[2] = byte(n >> 8)
		lenBuf[3] = byte(n)
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write(b)
	}
	_, _ = h.Write([]byte("ra3/ciphertext\x00"))
	writeLP(c.Header)
	writeLP(c.Nonce)
	writeLP(c.Cipher)
	var out Hash
	h.Sum(out[:0])
	return out
}

func (c Ciphertext) Commitment() (Hash, error) {
	if err := c.checkLengths(); err != nil {
		return Hash{}, err
	}
	if _, err := ParseHeader(c.Header); err != nil {
		return Hash{}, err
	}
	return c.commitmentHash(), nil
}
func originBytes(h Header, hh, commit Hash) []byte {
	size := len("ra3/cipher-origin\x00") + 4 + len(h.Account) + 32 + 32 + 4 + len(h.Sender) + 32 + 32
	buf := make([]byte, 0, size)
	buf = append(buf, "ra3/cipher-origin\x00"...)
	e := Encoder{B: buf}
	e.Str(h.Account)
	e.Raw(h.Domain[:])
	e.Raw(h.State[:])
	e.Str(h.Sender)
	e.Raw(hh[:])
	e.Raw(commit[:])
	return e.B
}

func (c Ciphertext) originVerifyInputParsed(s State, stateHash Hash, head State, live bool, now uint64, h Header) ([32]byte, []byte, Hash, error) {
	if err := h.ScopeAtWithHash(s, stateHash, head, live, now); err != nil {
		return [32]byte{}, nil, Hash{}, err
	}
	if err := c.checkLengths(); err != nil {
		return [32]byte{}, nil, Hash{}, err
	}
	commit := c.commitmentHash()
	m, _ := s.Core.Member(h.Sender)
	hh := Hash(sha256.Sum256(c.Header))
	return m.EdPublic, originBytes(h, hh, commit), commit, nil
}

// OriginVerifyInputWithStateHash is OriginVerifyInput using an already-parsed
// header h and precomputed hash stateHash of s (avoiding redundant header
// decoding and state hashing on hot paths).
func (c Ciphertext) OriginVerifyInputWithStateHash(s State, stateHash Hash, head State, live bool, now uint64, h Header) ([32]byte, []byte, error) {
	edPub, msg, _, err := c.originVerifyInputParsed(s, stateHash, head, live, now, h)
	if err != nil {
		return [32]byte{}, nil, err
	}
	return edPub, msg, nil
}

// OriginVerifyInput checks header validity, ScopeAt(s, head, live, now), and
// ciphertext commitment, returning the parsed header, sender Ed25519 public key,
// and exact origin message bytes to verify without running Ed25519 in Go.
func (c Ciphertext) OriginVerifyInput(s State, head State, live bool, now uint64) (Header, [32]byte, []byte, error) {
	h, err := ParseHeader(c.Header)
	if err != nil {
		return h, [32]byte{}, nil, err
	}
	sh, err := s.Hash()
	if err != nil {
		return h, [32]byte{}, nil, err
	}
	edPub, msg, _, err := c.originVerifyInputParsed(s, sh, head, live, now, h)
	if err != nil {
		return h, [32]byte{}, nil, err
	}
	return h, edPub, msg, nil
}

func (c Ciphertext) verifyOriginParsed(s State, stateHash Hash, head State, live bool, now uint64, h Header) (Header, Hash, error) {
	edPub, msg, commit, err := c.originVerifyInputParsed(s, stateHash, head, live, now, h)
	if err != nil {
		return h, Hash{}, err
	}
	if !ed25519.Verify(edPub[:], msg, c.Origin) {
		return h, commit, ErrUntrusted
	}
	return h, commit, nil
}

func (c Ciphertext) verifyOrigin(s State, head State, live bool, now uint64) (Header, Hash, error) {
	h, err := ParseHeader(c.Header)
	if err != nil {
		return h, Hash{}, err
	}
	sh, err := s.Hash()
	if err != nil {
		return h, Hash{}, err
	}
	return c.verifyOriginParsed(s, sh, head, live, now, h)
}

// ScopeAt is the live authority recheck for already authenticated bytes.
func (h Header) ScopeAt(s State, head State, live bool, now uint64) error {
	sh, err := s.Hash()
	if err != nil {
		return err
	}
	return h.ScopeAtWithHash(s, sh, head, live, now)
}

// ScopeAtWithHash is ScopeAt using a precomputed hash of s.
func (h Header) ScopeAtWithHash(s State, sh Hash, head State, live bool, now uint64) error {
	if err := h.ScopeWithHash(s, sh); err != nil {
		return err
	}
	if live {
		if _, ok := head.Core.Member(h.Sender); !ok {
			return ErrUntrusted
		}
		if h.Purpose.Control() {
			if head.Core.IssuedAt > now+MaxClockSkew || head.Core.ContentEpoch != h.ContentEpoch {
				return ErrStale
			}
		}
	}
	return nil
}

// PrepareCiphertextWithPurposeKey is PrepareCiphertext using a pre-derived purpose key.
func PrepareCiphertextWithPurposeKey(purposeKey, sessionSeed []byte, h Header, plainLen int, random io.Reader) (headerBytes, key, nonce []byte, err error) {
	if plainLen < 0 || plainLen > MaxCipherBytes-16 {
		return nil, nil, nil, ErrInvalid
	}
	headerBytes, err = h.MarshalBinary()
	if err != nil {
		return nil, nil, nil, err
	}
	key, err = DeriveKeyFromPurposeKey(purposeKey, sessionSeed, h)
	if err != nil {
		return nil, nil, nil, err
	}
	nonce = make([]byte, 12)
	if _, err = io.ReadFull(random, nonce); err != nil {
		clear(key)
		return nil, nil, nil, err
	}
	return headerBytes, key, nonce, nil
}

// PrepareCiphertext marshals h, derives the 32-byte AES-GCM key, and reads a
// 12-byte nonce from random for callers that seal the AEAD externally (e.g. WebCrypto).
func PrepareCiphertext(secret, sessionSeed []byte, h Header, plainLen int, random io.Reader) (headerBytes, key, nonce []byte, err error) {
	if plainLen < 0 || plainLen > MaxCipherBytes-16 {
		return nil, nil, nil, ErrInvalid
	}
	headerBytes, err = h.MarshalBinary()
	if err != nil {
		return nil, nil, nil, err
	}
	key, err = DeriveKey(secret, sessionSeed, h)
	if err != nil {
		return nil, nil, nil, err
	}
	nonce = make([]byte, 12)
	if _, err = io.ReadFull(random, nonce); err != nil {
		clear(key)
		return nil, nil, nil, err
	}
	return headerBytes, key, nonce, nil
}

// AssembleCiphertext wraps externally sealed AES-GCM ciphertext into a Ciphertext
// and returns the canonical OriginBytes to sign.
func AssembleCiphertext(headerBytes, nonce, cipherBytes []byte) (Ciphertext, []byte, error) {
	c := Ciphertext{Header: headerBytes, Nonce: nonce, Cipher: cipherBytes}
	msg, err := c.OriginBytes()
	if err != nil {
		return Ciphertext{}, nil, err
	}
	return c, msg, nil
}

// NewCiphertext encrypts plain under the key derived for h, with a 12-byte
// nonce read from random. Origin is left empty: the sender named in h signs
// OriginBytes.
func NewCiphertext(secret, sessionSeed []byte, h Header, plain []byte, random io.Reader) (c Ciphertext, err error) {
	headerBytes, key, nonce, err := PrepareCiphertext(secret, sessionSeed, h, len(plain), random)
	if err != nil {
		return c, err
	}
	defer clear(key)
	aead, err := gcm(key)
	if err != nil {
		return c, err
	}
	c.Header = headerBytes
	c.Nonce = nonce
	c.Cipher = aead.Seal(nil, c.Nonce, plain, c.Header)
	return c, nil
}

// NewCiphertextWithPurposeKey encrypts plain under a pre-derived purpose key
// and returns the ciphertext alongside its canonical OriginBytes to sign.
func NewCiphertextWithPurposeKey(purposeKey, sessionSeed []byte, h Header, plain []byte, random io.Reader) (c Ciphertext, originMsg []byte, err error) {
	if len(plain) > MaxCipherBytes-16 {
		return c, nil, ErrInvalid
	}
	headerBytes, err := h.MarshalBinary()
	if err != nil {
		return c, nil, err
	}
	key, err := DeriveKeyFromPurposeKey(purposeKey, sessionSeed, h)
	if err != nil {
		return c, nil, err
	}
	defer clear(key)
	nonce := make([]byte, 12)
	if _, err = io.ReadFull(random, nonce); err != nil {
		return c, nil, err
	}
	aead, err := gcm(key)
	if err != nil {
		return c, nil, err
	}
	c.Header = headerBytes
	c.Nonce = nonce
	c.Cipher = aead.Seal(nil, c.Nonce, plain, c.Header)
	commit := c.commitmentHash()
	return c, originBytes(h, Hash(sha256.Sum256(c.Header)), commit), nil
}

// OriginBytes is what the sender named in the header signs into Origin.
func (c Ciphertext) OriginBytes() ([]byte, error) {
	if err := c.checkLengths(); err != nil {
		return nil, err
	}
	h, err := ParseHeader(c.Header)
	if err != nil {
		return nil, err
	}
	commit := c.commitmentHash()
	return originBytes(h, Hash(sha256.Sum256(c.Header)), commit), nil
}

// DeriveCipherKey validates c's header and commitment and returns the derived
// 32-byte AES-GCM key so external AEAD implementations (e.g. WebCrypto) can open c.
func DeriveCipherKey(secret, sessionSeed []byte, c Ciphertext) (Header, []byte, error) {
	h, err := ParseHeader(c.Header)
	if err != nil {
		return h, nil, err
	}
	if err := c.checkLengths(); err != nil {
		return h, nil, err
	}
	key, err := DeriveKey(secret, sessionSeed, h)
	if err != nil {
		return h, nil, err
	}
	return h, key, nil
}

// OpenCipher decrypts c without re-checking origin (use after VerifyOrigin or external Ed25519 verify).
func OpenCipher(secret, sessionSeed []byte, c Ciphertext) (Header, []byte, error) {
	return openCipher(secret, sessionSeed, c)
}

// DeriveCipherKeyWithPurposeKeyParsed derives the 32-byte AES-GCM key for c using
// a pre-derived purpose key and an already-parsed header h.
func DeriveCipherKeyWithPurposeKeyParsed(purposeKey, sessionSeed []byte, c Ciphertext, h Header) ([]byte, error) {
	if err := c.checkLengths(); err != nil {
		return nil, err
	}
	return DeriveKeyFromPurposeKey(purposeKey, sessionSeed, h)
}

// OpenCipherWithPurposeKeyParsed decrypts c using a pre-derived purpose key and
// an already-parsed header h without re-checking origin.
func OpenCipherWithPurposeKeyParsed(purposeKey, sessionSeed []byte, c Ciphertext, h Header) ([]byte, error) {
	if err := c.checkLengths(); err != nil {
		return nil, err
	}
	_, plain, err := openCipherWithPurposeKeyParsed(purposeKey, sessionSeed, c, h)
	return plain, err
}

// OpenCipherWithPurposeKey decrypts c using a pre-derived purpose key without re-checking origin.
func OpenCipherWithPurposeKey(purposeKey, sessionSeed []byte, c Ciphertext) (Header, []byte, error) {
	h, err := ParseHeader(c.Header)
	if err != nil {
		return h, nil, err
	}
	if err := c.checkLengths(); err != nil {
		return h, nil, err
	}
	return openCipherWithPurposeKeyParsed(purposeKey, sessionSeed, c, h)
}

func openCipherWithPurposeKeyParsed(purposeKey, sessionSeed []byte, c Ciphertext, h Header) (Header, []byte, error) {
	key, err := DeriveKeyFromPurposeKey(purposeKey, sessionSeed, h)
	if err != nil {
		return h, nil, err
	}
	defer clear(key)
	aead, err := gcm(key)
	if err != nil {
		return h, nil, err
	}
	plain, err := aead.Open(nil, c.Nonce, c.Cipher, c.Header)
	if err != nil {
		return h, nil, ErrUntrusted
	}
	return h, plain, nil
}

func openCipherParsed(secret, sessionSeed []byte, c Ciphertext, h Header) (Header, []byte, error) {
	key, err := DeriveKey(secret, sessionSeed, h)
	if err != nil {
		return h, nil, err
	}
	defer clear(key)
	aead, err := gcm(key)
	if err != nil {
		return h, nil, err
	}
	plain, err := aead.Open(nil, c.Nonce, c.Cipher, c.Header)
	if err != nil {
		return h, nil, ErrUntrusted
	}
	return h, plain, nil
}

func openCipher(secret, sessionSeed []byte, c Ciphertext) (Header, []byte, error) {
	h, key, err := DeriveCipherKey(secret, sessionSeed, c)
	if err != nil {
		return h, nil, err
	}
	defer clear(key)
	aead, err := gcm(key)
	if err != nil {
		return h, nil, err
	}
	plain, err := aead.Open(nil, c.Nonce, c.Cipher, c.Header)
	if err != nil {
		return h, nil, ErrUntrusted
	}
	return h, plain, nil
}

// VerifyOrigin checks the sender state and, for live traffic, that the sender is
// still in the current head. History is verified with head = s and live=false.
func (c Ciphertext) VerifyOrigin(s State, head State, live bool, now uint64) (Header, error) {
	h, _, err := c.verifyOrigin(s, head, live, now)
	return h, err
}

// Open only authenticates and decrypts: it verifies the origin like
// VerifyOrigin and opens the AEAD. It does NOT validate the body. The
// plaintext may still be a payload of the wrong type for the header, carry
// unknown fields, or not match the header's routing, so the caller must check
// the body with ValidateBody or ValidateAndDecodeBody before using it.
func (c Ciphertext) Open(secret, sessionSeed []byte, s State, head State, live bool, now uint64) (Header, []byte, error) {
	h, _, err := c.verifyOrigin(s, head, live, now)
	if err != nil {
		return h, nil, err
	}
	return openCipherParsed(secret, sessionSeed, c, h)
}

// OpenParsedWithPurposeKey verifies origin and opens the AEAD using an already
// parsed header, precomputed state hash, and pre-derived purpose key.
func (c Ciphertext) OpenParsedWithPurposeKey(purposeKey, sessionSeed []byte, h Header, s State, stateHash Hash, head State, live bool, now uint64) (Header, []byte, error) {
	if _, _, err := c.verifyOriginParsed(s, stateHash, head, live, now, h); err != nil {
		return h, nil, err
	}
	return openCipherWithPurposeKeyParsed(purposeKey, sessionSeed, c, h)
}

func (c Ciphertext) MarshalBinary() ([]byte, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	if _, err := ParseHeader(c.Header); err != nil {
		return nil, ErrInvalid
	}
	e := Encoder{}
	e.LP(c.Header)
	e.LP(c.Nonce)
	e.LP(c.Cipher)
	e.LP(c.Origin)
	return e.B, nil
}
func ParseWire(b []byte) (w Wire, err error) {
	if len(b) > MaxCipherBytes+4096 {
		return w, ErrInvalid
	}
	d := decoder{b: b}
	w.Header = d.lp(MaxHeaderBytes)
	w.Nonce = d.lp(12)
	w.Cipher = d.lp(MaxCipherBytes)
	w.Origin = d.lp(64)
	if d.done() != nil {
		return w, ErrInvalid
	}
	if err := w.validate(); err != nil {
		return w, err
	}
	if _, err := ParseHeader(w.Header); err != nil {
		return w, ErrInvalid
	}
	return w, nil
}
func DerivePurposeKeyRaw(secret []byte, account string, domain Hash, contentEpoch uint64, purpose Purpose) ([]byte, error) {
	if len(secret) != 32 || !deviceID(account) || domain == (Hash{}) || contentEpoch == 0 || purpose.Kind() == 0 {
		return nil, ErrInvalid
	}
	size := len("ra3/purpose-key\x00") + 4 + len(account) + 32 + 8 + 4
	buf := make([]byte, 0, size)
	buf = append(buf, "ra3/purpose-key\x00"...)
	e := Encoder{B: buf}
	e.Str(account)
	e.Raw(domain[:])
	e.U64(contentEpoch)
	e.U32(uint32(purpose))
	return hkdf.Key(sha256.New, secret, nil, string(e.B), 32)
}

func DerivePurposeKey(secret []byte, h Header) ([]byte, error) {
	if err := h.validate(); err != nil {
		return nil, ErrInvalid
	}
	return DerivePurposeKeyRaw(secret, h.Account, h.Domain, h.ContentEpoch, h.Purpose)
}
