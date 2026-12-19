package security

import (
	"bytes"
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/pqverify"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	errInvalidServer       = fatalWfError("invalid", WorkflowReasonServerMustUseHTTPS, "")
	errInvalidRecoveryCode = newWfError("invalid", WorkflowReasonInvalidRecoveryCode)
)

// EncodeRecoveryCode encodes 10 bytes of genesis prefix + 32-byte Ed25519 seed in Crockford Base32.
func EncodeRecoveryCode(seed, genesis [32]byte) string {
	return encodeRecoveryCodeWithPad(seed, genesis, 0)
}

// EncodeRecoveryCodePQ encodes 10 bytes of genesis prefix + 32-byte master seed
// with low padding bit 0b0001 marking a post-quantum (Ed25519 + ML-DSA-65) recovery code.
// Legacy decoders enforce zero padding bits and therefore reject PQ codes cleanly.
func EncodeRecoveryCodePQ(seed, genesis [32]byte) string {
	return encodeRecoveryCodeWithPad(seed, genesis, 1)
}

func encodeRecoveryCodeWithPad(seed, genesis [32]byte, padBits uint32) string {
	var payload [42]byte
	copy(payload[:10], genesis[:10])
	copy(payload[10:], seed[:])

	var raw [68]byte
	rawLen := 0
	var bits, value uint32
	for _, b := range payload {
		value = (value << 8) | uint32(b)
		bits += 8
		for bits >= 5 {
			bits -= 5
			raw[rawLen] = crockfordAlphabet[(value>>bits)&31]
			rawLen++
		}
	}
	if bits > 0 {
		raw[rawLen] = crockfordAlphabet[((value<<(5-bits))|(padBits&((1<<(5-bits))-1)))&31]
		rawLen++
	}
	var out strings.Builder
	out.Grow(rawLen + rawLen/4)
	for i := range rawLen {
		if i > 0 && i%4 == 0 {
			out.WriteByte('-')
		}
		out.WriteByte(raw[i])
	}
	return out.String()
}

// DecodeRecoveryCode parses a classic (padding == 0) Crockford Base32 recovery code.
func DecodeRecoveryCode(text string) (seed [32]byte, genesisPrefix [10]byte, ok bool) {
	s, gp, isPQ, ok := DecodeRecoveryCodeVersioned(text)
	if !ok || isPQ {
		return [32]byte{}, [10]byte{}, false
	}
	return s, gp, true
}

// DecodeRecoveryCodeVersioned parses Crockford Base32 into a 32-byte seed, 10-byte
// genesis prefix, and version flag (pad==0 classic, pad==1 PQ; pad 2..15 rejected).
func DecodeRecoveryCodeVersioned(text string) (seed [32]byte, genesisPrefix [10]byte, isPQ bool, ok bool) {
	var out []byte
	var bits, value uint32
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c == ' ' || c == '-' || c == '\n' || c == '\r' || c == '\t' {
			continue
		}
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		switch c {
		case 'O':
			c = '0'
		case 'I', 'L':
			c = '1'
		}
		idx := strings.IndexByte(crockfordAlphabet, c)
		if idx < 0 {
			return seed, genesisPrefix, false, false
		}
		value = (value << 5) | uint32(idx)
		bits += 5
		if bits >= 8 {
			bits -= 8
			out = append(out, byte((value>>bits)&0xff))
			if len(out) > 42 {
				return seed, genesisPrefix, false, false
			}
		}
	}
	if bits != 4 || len(out) != 42 {
		return seed, genesisPrefix, false, false
	}
	pad := value & 0x0f
	if pad != 0 && pad != 1 {
		return seed, genesisPrefix, false, false
	}
	copy(genesisPrefix[:], out[:10])
	copy(seed[:], out[10:42])
	return seed, genesisPrefix, pad == 1, true
}

// DerivePQRecoverySeeds derives independent Ed25519 and ML-DSA-65 32-byte seeds
// from a 32-byte PQ recovery master seed via HKDF-SHA256.
func DerivePQRecoverySeeds(masterSeed []byte) (edSeed, mldsaSeed [32]byte, err error) {
	if len(masterSeed) != 32 {
		return edSeed, mldsaSeed, devicesec.ErrInvalid
	}
	ed, err := hkdf.Key(sha256.New, masterSeed, nil, "ra-pq/recovery-ed\x00", 32)
	if err != nil {
		return edSeed, mldsaSeed, err
	}
	mldsa, err := hkdf.Key(sha256.New, masterSeed, nil, "ra-pq/recovery-mldsa\x00", 32)
	if err != nil {
		zeroBytes(ed)
		return edSeed, mldsaSeed, err
	}
	copy(edSeed[:], ed)
	copy(mldsaSeed[:], mldsa)
	zeroBytes(ed)
	zeroBytes(mldsa)
	return edSeed, mldsaSeed, nil
}

// DerivePQRecoveryPublicKeys derives the Ed25519 public key, ML-DSA-65 public key,
// and ML-DSA-65 public key hash from a 32-byte PQ recovery master seed.
func DerivePQRecoveryPublicKeys(masterSeed []byte) (edPub [32]byte, mldsaPub []byte, mldsaHash devicesec.Hash, err error) {
	edSeed, mldsaSeed, err := DerivePQRecoverySeeds(masterSeed)
	if err != nil {
		return edPub, nil, mldsaHash, err
	}
	defer zeroBytes(edSeed[:])
	defer zeroBytes(mldsaSeed[:])
	edBytes, err := devicesec.Ed25519PublicFromSeed(edSeed[:])
	if err != nil {
		return edPub, nil, mldsaHash, err
	}
	copy(edPub[:], edBytes)
	mldsaPub, err = pqverify.PublicKeyFromSeed(mldsaSeed[:])
	if err != nil {
		return edPub, nil, mldsaHash, err
	}
	mldsaHash, err = devicesec.PQPubHashMLDSA65(mldsaPub)
	if err != nil {
		return edPub, nil, mldsaHash, err
	}
	return edPub, mldsaPub, mldsaHash, nil
}

// CheckServerURL validates and normalizes a server origin matching Web/Android/iOS policy.
func CheckServerURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errInvalidServer
	}
	schemeEnd := strings.Index(s, "://")
	if schemeEnd <= 0 {
		return "", errInvalidServer
	}
	scheme := strings.ToLower(s[:schemeEnd])
	if scheme != "https" && scheme != "http" {
		return "", errInvalidServer
	}
	rest := s[schemeEnd+3:]
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	if rest == "" || strings.Contains(rest, "@") {
		return "", errInvalidServer
	}
	host := rest
	if strings.HasPrefix(host, "[") {
		end := strings.IndexByte(host, ']')
		if end < 0 {
			return "", errInvalidServer
		}
		host = host[:end+1]
	} else if colon := strings.LastIndexByte(host, ':'); colon >= 0 {
		host = host[:colon]
	}
	hostLower := strings.ToLower(host)
	isLocal := hostLower == "localhost" || hostLower == "127.0.0.1" || hostLower == "[::1]"
	if scheme != "https" && !isLocal {
		return "", errInvalidServer
	}
	return scheme + "://" + rest, nil
}

func b64urlEncode(src []byte) string {
	return base64.RawURLEncoding.EncodeToString(src)
}

func b64urlDecode(s string) ([]byte, bool) {
	if strings.ContainsAny(s, "\r\n") {
		return nil, false
	}
	out, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	return out, err == nil
}

func urlQueryEscape(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	var enc [2]byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			hex.Encode(enc[:], []byte{c})
			b.WriteByte('%')
			b.WriteString(strings.ToUpper(string(enc[:])))
		}
	}
	return b.String()
}

func urlQueryUnescape(s string) (string, bool) {
	var b strings.Builder
	b.Grow(len(s))
	var dec [1]byte
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '+':
			b.WriteByte(' ')
		case '%':
			if i+2 >= len(s) {
				return "", false
			}
			if _, err := hex.Decode(dec[:], []byte{s[i+1], s[i+2]}); err != nil {
				return "", false
			}
			b.WriteByte(dec[0])
			i += 2
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String(), true
}

func is8Digits(s string) bool {
	if len(s) != 8 {
		return false
	}
	for i := range 8 {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// DefaultWebOrigin maps a relay server URL to its paired web client origin when
// the caller does not provide an explicit browser origin.
func DefaultWebOrigin(server string) string {
	s := strings.TrimSpace(server)
	schemeEnd := strings.Index(s, "://")
	if schemeEnd <= 0 {
		return s
	}
	rest := s[schemeEnd+3:]
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	host := rest
	if strings.HasPrefix(host, "[") {
		if end := strings.IndexByte(host, ']'); end >= 0 {
			host = host[:end+1]
		}
	} else if colon := strings.LastIndexByte(host, ':'); colon >= 0 {
		host = host[:colon]
	}
	hostLower := strings.ToLower(host)
	switch {
	case strings.HasPrefix(hostLower, "ra.") && len(hostLower) > 3:
		return "https://app." + hostLower[3:]
	default:
		return strings.TrimRight(s, "/")
	}
}

// FormatPairLink formats a pairing deep link URL using webOrigin, server, 8-digit code, and 32-byte commit.
func FormatPairLink(webOrigin, server, code string, commit [32]byte) string {
	if strings.TrimSpace(webOrigin) == "" {
		webOrigin = DefaultWebOrigin(server)
	}
	base := strings.TrimRight(webOrigin, "/")
	return base + "/#/pair?code=" + urlQueryEscape(code) + "&c=" + b64urlEncode(commit[:]) + "&s=" + urlQueryEscape(server)
}

// ParsePairLink extracts code, normalized server origin, and optional 32-byte commit from a pairing URL or query.
func ParsePairLink(raw string) (code, server string, commit []byte, ok bool) {
	qStr := raw
	if idx := strings.Index(raw, "#/pair?"); idx >= 0 {
		qStr = raw[idx+len("#/pair?"):]
	} else if idx := strings.IndexByte(raw, '?'); idx >= 0 {
		qStr = raw[idx+1:]
	}
	var rawServer string
	var hasCommit bool
	for _, part := range strings.Split(qStr, "&") {
		k, v, found := strings.Cut(part, "=")
		if !found {
			continue
		}
		dk, ok1 := urlQueryUnescape(k)
		dv, ok2 := urlQueryUnescape(v)
		if !ok1 || !ok2 {
			continue
		}
		switch dk {
		case "code":
			code = dv
		case "s":
			rawServer = dv
		case "c":
			dec, decOK := b64urlDecode(dv)
			if !decOK || len(dec) != 32 {
				return "", "", nil, false
			}
			commit = dec
			hasCommit = true
		}
	}
	if !is8Digits(code) || rawServer == "" {
		return "", "", nil, false
	}
	srv, err := CheckServerURL(rawServer)
	if err != nil {
		return "", "", nil, false
	}
	if !hasCommit {
		commit = nil
	}
	return code, srv, commit, true
}

func deriveAccountSignSeed(root []byte) ([]byte, error) {
	return devicesec.DeriveAccountSignSeed(root)
}

func zeroBytes(b []byte) {
	clear(b)
}

func sealPairingEnvelopeAESGCM(key, nonce, aad, plain []byte) ([]byte, error) {
	if len(key) != 32 || len(nonce) != 12 {
		return nil, devicesec.ErrInvalid
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	return gcm.Seal(nil, nonce, plain, aad), nil
}

func openPairingEnvelopeAESGCM(key, nonce, aad, ct []byte) ([]byte, error) {
	if len(key) != 32 || len(nonce) != 12 || len(ct) < 16 {
		return nil, devicesec.ErrUntrusted
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, devicesec.ErrUntrusted
	}
	return plain, nil
}

func sameBytes(a, b []byte) bool {
	return bytes.Equal(a, b)
}

func sortedMembersCopy(members []devicesec.Member) []devicesec.Member {
	out := slices.Clone(members)
	slices.SortFunc(out, func(a, b devicesec.Member) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}
