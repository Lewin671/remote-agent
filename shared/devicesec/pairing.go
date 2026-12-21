package devicesec

import (
	"crypto/hkdf"
	"crypto/sha256"
)

// Pairing: an existing authority (the initiator) hands account trust to a new
// device (the joiner) over the untrusted server using a pre-committed ephemeral
// MLKEM768-X25519 key exchange and commit-reveal 4-emoji SAS.

// PairKeySize is the size of the derived pairing key.
const PairKeySize = 32

func writeLP(h interface{ Write([]byte) (int, error) }, part []byte) {
	h.Write(appendU32(nil, uint32(len(part))))
	h.Write(part)
}

// PairPQCommit commits the initiator's ephemeral hybrid public key (1216 B),
// trust descriptor, and secret 32-byte nonce r_I before the joiner sends (enc, r_J).
func PairPQCommit(pkI, trustDescriptor []byte, rI [32]byte) []byte {
	h := sha256.New()
	h.Write([]byte("ra-pq/pair-commit\x00"))
	writeLP(h, pkI)
	writeLP(h, trustDescriptor)
	h.Write(rI[:])
	return h.Sum(nil)
}

// PairPQHPKEInfo binds all JoinPairing-time public parameters into the hybrid HPKE context.
func PairPQHPKEInfo(pairingID string, commit, pkI, trustDescriptor []byte, joinerKind int32, devEd, devX, devMLKEM []byte) []byte {
	e := Encoder{B: []byte("ra-pq/pair-hpke\x00")}
	e.Str(pairingID)
	e.Raw(commit)
	e.LP(pkI)
	e.LP(trustDescriptor)
	e.U32(uint32(joinerKind))
	e.LP(devEd)
	e.LP(devX)
	e.LP(devMLKEM)
	return e.B
}

// PairPQTranscript hashes the complete PQ pairing exchange including both
// initiator's pre-committed pk_I/trust and joiner's enc and long-term keys.
func PairPQTranscript(pairingID string, commit, pkI, trustDescriptor, enc []byte, joinerKind int32, devEd, devX, devMLKEM []byte) []byte {
	h := sha256.New()
	h.Write([]byte("ra-pq/pair-transcript\x00"))
	writeLP(h, []byte(pairingID))
	h.Write(commit)
	writeLP(h, pkI)
	writeLP(h, trustDescriptor)
	writeLP(h, enc)
	h.Write(appendU32(nil, uint32(joinerKind)))
	writeLP(h, devEd)
	writeLP(h, devX)
	writeLP(h, devMLKEM)
	return h.Sum(nil)
}

// DerivePQPairSecrets derives the 4-byte SAS (4 emoji, 32 bits) solely from
// (r_I, r_J, transcript) and the 32-byte pairing key from (ss, transcript, r_I, r_J).
func DerivePQPairSecrets(ss, transcript []byte, rI, rJ [32]byte) (*PairSecrets, error) {
	if len(ss) != 32 || len(transcript) != 32 {
		return nil, ErrInvalid
	}
	var nonces [64]byte
	copy(nonces[:32], rI[:])
	copy(nonces[32:], rJ[:])
	sas, err := hkdf.Key(sha256.New, nonces[:], transcript, "ra-pq/pair-sas\x00", 4)
	if err != nil {
		return nil, err
	}
	keyInfo := make([]byte, 0, len("ra-pq/pair-key\x00")+64)
	keyInfo = append(keyInfo, "ra-pq/pair-key\x00"...)
	keyInfo = append(keyInfo, nonces[:]...)
	key, err := hkdf.Key(sha256.New, ss, transcript, string(keyInfo), PairKeySize)
	if err != nil {
		return nil, err
	}
	s := &PairSecrets{Key: key}
	copy(s.SAS[:], sas)
	return s, nil
}

// PairSecrets are what both sides derive from the exchange.
type PairSecrets struct {
	// SAS picks the four emoji, one byte each.
	SAS [4]byte
	// Key seals what the pairing transfers.
	Key []byte
}

// Emoji shows the SAS as four emoji.
func (s *PairSecrets) Emoji() []string {
	out := make([]string, 4)
	for i, b := range s.SAS {
		out[i] = SASEmoji[b]
	}
	return out
}

// SASEmoji maps a byte to an emoji. The web client has the same table;
// internal/e2e/testdata/vectors.json keeps them equal.
var SASEmoji = [256]string{
	"🐶", "🐱", "🐭", "🐹", "🐰", "🦊", "🐻", "🐼", "🐨", "🐯", "🦁", "🐮", "🐷", "🐸", "🐵", "🐔",
	"🐧", "🐦", "🐤", "🦆", "🦅", "🦉", "🦇", "🐺", "🐗", "🐴", "🦄", "🐝", "🐛", "🦋", "🐌", "🐞",
	"🐜", "🦗", "🕷", "🦂", "🐢", "🐍", "🦎", "🦖", "🦕", "🐙", "🦑", "🦐", "🦞", "🦀", "🐡", "🐠",
	"🐟", "🐬", "🐳", "🐋", "🦈", "🐊", "🐅", "🐆", "🦓", "🦍", "🦧", "🐘", "🦛", "🦏", "🐪", "🐫",
	"🦒", "🦘", "🐃", "🐂", "🐄", "🐎", "🐖", "🐏", "🐑", "🦙", "🐐", "🦌", "🐕", "🐩", "🦮", "🐈",
	"🐓", "🦃", "🦚", "🦜", "🦢", "🦩", "🕊", "🐇", "🦝", "🦨", "🦡", "🦦", "🦥", "🐁", "🐀", "🐿",
	"🦔", "🌵", "🎄", "🌲", "🌳", "🌴", "🌱", "🌿", "☘", "🍀", "🎍", "🎋", "🍃", "🍂", "🍁", "🍄",
	"🐚", "🌾", "💐", "🌷", "🌹", "🥀", "🌺", "🌸", "🌼", "🌻", "🌞", "🌝", "🌛", "🌜", "🌚", "🌕",
	"🌖", "🌗", "🌘", "🌑", "🌒", "🌓", "🌔", "🌙", "🌎", "🌍", "🌏", "🪐", "💫", "⭐", "🌟", "✨",
	"⚡", "☄", "💥", "🔥", "🌪", "🌈", "☀", "🌤", "⛅", "🌥", "☁", "🌦", "🌧", "⛈", "🌩", "🌨",
	"❄", "☃", "⛄", "🌬", "💨", "💧", "💦", "☔", "☂", "🌊", "🍏", "🍎", "🍐", "🍊", "🍋", "🍌",
	"🍉", "🍇", "🍓", "🫐", "🍈", "🍒", "🍑", "🥭", "🍍", "🥥", "🥝", "🍅", "🍆", "🥑", "🥦", "🥬",
	"🥒", "🌶", "🫑", "🌽", "🥕", "🧄", "🧅", "🥔", "🍠", "🥐", "🥯", "🍞", "🥖", "🥨", "🧀", "🥚",
	"🍳", "🧈", "🥞", "🧇", "🥓", "🥩", "🍗", "🍖", "🌭", "🍔", "🍟", "🍕", "🥪", "🥙", "🧆", "🌮",
	"🌯", "🥗", "🥘", "🥫", "🍝", "🍜", "🍲", "🍛", "🍣", "🍱", "🥟", "🦪", "🍤", "🍙", "🍚", "🍘",
	"🍥", "🥠", "🥮", "🍢", "🍡", "🍧", "🍨", "🍦", "🥧", "🧁", "🍰", "🎂", "🍮", "🍭", "🍬", "🍫",
}
