package e2e

import (
	"bytes"
	"compress/flate"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"strings"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

var update = flag.Bool("update", false, "rewrite testdata/vectors.json")

func TestSealOpen(t *testing.T) {
	key := NewKey()
	h := &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, MachineId: "m", SessionId: "s", Seq: 7, Sender: "m"}
	env, err := Seal(key, h, []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	got, plain, err := Open(key, env)
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != "hello" || got.Seq != 7 || got.Version != Version {
		t.Fatalf("got %v %q", got, plain)
	}
	if err := Expect(got, &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, SessionId: "s", Seq: 7}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []*pb.Header{
		{Kind: pb.PayloadKind_PAYLOAD_KIND_COMMAND},
		{Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, SessionId: "other"},
		{Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, Seq: 8},
		{Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, MachineId: "x"},
	} {
		if Expect(got, want) == nil {
			t.Errorf("Expect(%v) passed", want)
		}
	}
}

func TestOpenRejectsTampering(t *testing.T) {
	key := NewKey()
	h := &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, SessionId: "s", Seq: 1}
	env, err := Seal(key, h, []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	moved, _ := proto.Marshal(&pb.Header{Version: Version, Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, SessionId: "s", Seq: 2})
	cases := map[string]*pb.Envelope{
		"header":     {Header: moved, Nonce: env.Nonce, Ciphertext: env.Ciphertext},
		"ciphertext": {Header: env.Header, Nonce: env.Nonce, Ciphertext: flip(env.Ciphertext)},
		"nonce":      {Header: env.Header, Nonce: flip(env.Nonce), Ciphertext: env.Ciphertext},
		"short":      {Header: env.Header, Nonce: env.Nonce[:8], Ciphertext: env.Ciphertext},
	}
	for name, e := range cases {
		if _, _, err := Open(key, e); !errors.Is(err, ErrOpen) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, _, err := Open(NewKey(), env); !errors.Is(err, ErrOpen) {
		t.Errorf("wrong key: err = %v", err)
	}
}

func TestOpenRejectsOtherVersion(t *testing.T) {
	key := NewKey()
	// Seal rejects both retired v1 and future versions.
	for _, ver := range []uint32{1, Version + 1} {
		if _, err := Seal(key, &pb.Header{Version: ver, Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING}, []byte("hello")); !errors.Is(err, ErrVersion) {
			t.Fatalf("Seal version %d: err = %v, want ErrVersion", ver, err)
		}
	}
	// Open rejects forged/legacy v1 and future-version envelopes even with a valid GCM tag.
	aead, err := newGCM(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, ver := range []uint32{1, Version + 1} {
		header, _ := proto.MarshalOptions{Deterministic: true}.Marshal(&pb.Header{Version: ver, Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING})
		nonce := make([]byte, 12)
		env := &pb.Envelope{Header: header, Nonce: nonce, Ciphertext: aead.Seal(nil, nonce, []byte("hello"), header)}
		if _, _, err := Open(key, env); !errors.Is(err, ErrVersion) {
			t.Fatalf("Open version %d: err = %v, want ErrVersion", ver, err)
		}
	}
}

func TestDeriveRejectsInvalidRoot(t *testing.T) {
	if _, err := Derive([]byte("short")); err == nil {
		t.Fatal("short root key accepted")
	}
}

func TestSignatures(t *testing.T) {
	k, _ := Derive(NewKey())
	reg := []byte("registration")
	sig := k.SignRegistration(reg)
	if !VerifyRegistration(k.AccountPublicKey(), reg, sig) {
		t.Fatal("registration signature does not verify")
	}
	if VerifyRegistration(k.AccountPublicKey(), []byte("other"), sig) {
		t.Fatal("signature verifies for other data")
	}
	// A registration signature is not a login signature.
	if VerifyLogin(k.AccountPublicKey(), reg, sig) {
		t.Fatal("signature crosses contexts")
	}
	_, dev, _ := ed25519.GenerateKey(nil)
	ch := []byte("challenge")
	if !VerifyLogin(dev.Public().(ed25519.PublicKey), ch, SignLogin(dev, ch)) {
		t.Fatal("login signature does not verify")
	}
}

func TestSecret(t *testing.T) {
	s := Secret{Root: NewKey(), Server: "https://ra.example.com"}
	got, err := ParseSecret(" " + s.String() + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Root, s.Root) || got.Server != s.Server {
		t.Fatalf("got %+v", got)
	}
	for _, bad := range []string{"", "ra1.", "ra2.AAAA.AAAA", "ra1.AAAA.aHR0cHM", "ra1." + s.String()[4:40]} {
		if _, err := ParseSecret(bad); err == nil {
			t.Errorf("ParseSecret(%q) succeeded", bad)
		}
	}
}

func flip(b []byte) []byte {
	c := bytes.Clone(b)
	c[0] ^= 1
	return c
}

// vectors pins the scheme so that the web client, which has its own
// implementation, can be checked against this one.
type vectors struct {
	Root              string `json:"root"`
	AccountPublicKey  string `json:"account_public_key"`
	DeviceID          string `json:"device_id"`
	Secret            string `json:"secret"`
	RegisterSignature struct {
		Message   string `json:"message"`
		Signature string `json:"signature"`
	} `json:"register_signature"`
	Pairing struct {
		InitiatorPrivate string   `json:"initiator_private"`
		JoinerPrivate    string   `json:"joiner_private"`
		InitiatorPublic  string   `json:"initiator_public"`
		JoinerPublic     string   `json:"joiner_public"`
		PairingID        string   `json:"pairing_id"`
		JoinerKind       int32    `json:"joiner_kind"`
		Transcript       string   `json:"transcript"`
		SAS              string   `json:"sas"`
		Key              string   `json:"key"`
		Emoji            []string `json:"emoji"`
	} `json:"pairing"`
}

func TestVectors(t *testing.T) {
	const path = "testdata/vectors.json"
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var want vectors
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	root := bytes.Repeat([]byte{0x42}, KeySize)
	k, err := Derive(root)
	if err != nil {
		t.Fatal(err)
	}
	secret := Secret{Root: root, Server: "https://ra.example.com"}.String()
	if hex.EncodeToString(root) != want.Root ||
		hex.EncodeToString(k.AccountPublicKey()) != want.AccountPublicKey ||
		DeviceID(k.AccountPublicKey()) != want.DeviceID ||
		secret != want.Secret {
		t.Fatal("root/account/secret vector mismatch")
	}
	reg := []byte("registration")
	if hex.EncodeToString(reg) != want.RegisterSignature.Message ||
		hex.EncodeToString(k.SignRegistration(reg)) != want.RegisterSignature.Signature {
		t.Fatal("register signature vector mismatch")
	}
	if len(want.Pairing.Emoji) != len(devicesec.SASEmoji) {
		t.Fatalf("emoji table len = %d", len(want.Pairing.Emoji))
	}
	for i, e := range devicesec.SASEmoji {
		if want.Pairing.Emoji[i] != e {
			t.Fatalf("emoji[%d] = %q, want %q", i, e, want.Pairing.Emoji[i])
		}
	}
}

func TestPairing(t *testing.T) {
	initKey, err := NewPairKeyPQ()
	if err != nil {
		t.Fatal(err)
	}
	trust := bytes.Repeat([]byte{0x11}, 96)
	var rI, rJ [32]byte
	rI[0], rJ[0] = 0xaa, 0xbb
	commit := devicesec.PairPQCommit(initKey.Public(), trust, rI)
	devEd, devX, devMLKEM := bytes.Repeat([]byte{0x01}, 32), bytes.Repeat([]byte{0x02}, 32), bytes.Repeat([]byte{0x03}, devicesec.MLKEM768PublicKeySize)
	info := devicesec.PairPQHPKEInfo("pid", commit, initKey.Public(), trust, 2, devEd, devX, devMLKEM)
	enc, ssJ, err := EncapsulatePairPQ(initKey.Public(), info)
	if err != nil {
		t.Fatal(err)
	}
	ssI, err := initKey.Decapsulate(enc, info)
	if err != nil {
		t.Fatal(err)
	}
	tr := devicesec.PairPQTranscript("pid", commit, initKey.Public(), trust, enc, 2, devEd, devX, devMLKEM)
	a, err := devicesec.DerivePQPairSecrets(ssI, tr, rI, rJ)
	if err != nil {
		t.Fatal(err)
	}
	b, err := devicesec.DerivePQPairSecrets(ssJ, tr, rI, rJ)
	if err != nil {
		t.Fatal(err)
	}
	if a.SAS != b.SAS || !bytes.Equal(a.Key, b.Key) {
		t.Fatal("sides disagree")
	}
	// A swapped key gives other emoji (with overwhelming probability).
	mitm, err := NewPairKeyPQ()
	if err != nil {
		t.Fatal(err)
	}
	commitM := devicesec.PairPQCommit(mitm.Public(), trust, rI)
	infoM := devicesec.PairPQHPKEInfo("pid", commitM, mitm.Public(), trust, 2, devEd, devX, devMLKEM)
	encM, ssM, err := EncapsulatePairPQ(mitm.Public(), infoM)
	if err != nil {
		t.Fatal(err)
	}
	trM := devicesec.PairPQTranscript("pid", commitM, mitm.Public(), trust, encM, 2, devEd, devX, devMLKEM)
	c, err := devicesec.DerivePQPairSecrets(ssM, trM, rI, rJ)
	if err != nil {
		t.Fatal(err)
	}
	if c.SAS == a.SAS {
		t.Fatal("swapped key gave the same SAS")
	}
	if _, _, err := EncapsulatePairPQ(make([]byte, 32), info); err == nil {
		t.Fatal("accepted an invalid public key")
	}
	seen := map[string]bool{}
	for _, e := range devicesec.SASEmoji {
		if e == "" || seen[e] {
			t.Fatalf("emoji table has %q twice or empty", e)
		}
		seen[e] = true
	}
}

func TestUnpackLimit(t *testing.T) {
	// A few kilobytes that unpack to more than the limit are refused
	// without being held in full.
	var b bytes.Buffer
	w, _ := flate.NewWriter(&b, flate.BestSpeed)
	zeros := make([]byte, 1<<20)
	for i := 0; i < MaxUnpacked>>20+1; i++ {
		w.Write(zeros)
	}
	w.Close()
	if _, err := unpack(b.Bytes()); err != ErrOpen {
		t.Fatalf("oversized payload: %v", err)
	}
}

// What a browser's CompressionStream("deflate-raw") writes, which is how
// the web client packs, unpacks here.
func TestUnpackBrowserDeflate(t *testing.T) {
	packed, _ := hex.DecodeString("4b2aca2f2f4e2d5228484cce4e4d51783467b242d2a8d0a810612100")
	got, err := unpack(packed)
	if err != nil || string(got) != strings.Repeat("browser packed ✓ ", 30) {
		t.Fatalf("browser deflate: %q, %v", got, err)
	}
}

func TestPairingCompressionRejection(t *testing.T) {
	key := NewKey()
	big := []byte("payload")
	raw := func(c pb.Compression, plain []byte) *pb.Envelope {
		header, _ := proto.MarshalOptions{Deterministic: true}.Marshal(&pb.Header{Version: Version, Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, Compression: c})
		aead, _ := newGCM(key)
		nonce := make([]byte, 12)
		return &pb.Envelope{Header: header, Nonce: nonce, Ciphertext: aead.Seal(nil, nonce, plain, header)}
	}
	if _, _, err := Open(key, raw(pb.Compression(9), big)); err != ErrOpen {
		t.Fatalf("unknown compression: %v", err)
	}
	if _, _, err := Open(key, raw(pb.Compression_COMPRESSION_DEFLATE, []byte("not deflate at all, surely"))); err != ErrOpen {
		t.Fatalf("payload that is not deflate: %v", err)
	}
}

func TestRejectRetiredHistory(t *testing.T) {
	key := NewKey()
	for _, kind := range []pb.PayloadKind{pb.PayloadKind_PAYLOAD_KIND_SESSION_KEY, pb.PayloadKind_PAYLOAD_KIND_SESSION_META, pb.PayloadKind_PAYLOAD_KIND_EVENT, pb.PayloadKind_PAYLOAD_KIND_IMAGE} {
		if _, err := Seal(key, &pb.Header{Kind: kind}, []byte("retired")); err != ErrVersion {
			t.Fatalf("sealed old %v: %v", kind, err)
		}
		header, _ := proto.Marshal(&pb.Header{Version: 1, Kind: kind})
		aead, _ := newGCM(key)
		nonce := make([]byte, 12)
		env := &pb.Envelope{Header: header, Nonce: nonce, Ciphertext: aead.Seal(nil, nonce, []byte("retired"), header)}
		if _, _, err := Open(key, env); err != ErrVersion {
			t.Fatalf("opened old %v: %v", kind, err)
		}
	}
}
