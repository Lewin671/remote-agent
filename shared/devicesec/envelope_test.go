package devicesec

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

func referenceCommitment(c Ciphertext) (Hash, error) {
	if len(c.Header) > MaxHeaderBytes || len(c.Nonce) != 12 || len(c.Cipher) < 16 || len(c.Cipher) > MaxCipherBytes {
		return Hash{}, ErrInvalid
	}
	if _, err := ParseHeader(c.Header); err != nil {
		return Hash{}, err
	}
	e := Encoder{}
	e.LP(c.Header)
	e.LP(c.Nonce)
	e.LP(c.Cipher)
	return Digest("ra3/ciphertext\x00", e.B), nil
}

func testEnvelopeHeader(t *testing.T) (Header, []byte) {
	t.Helper()
	h := Header{
		Account:      "0123456789abcdef0123456789abcdef",
		Domain:       Digest("test/domain", []byte("commit")),
		Epoch:        1,
		State:        Digest("test/state", []byte("s1")),
		ContentEpoch: 1,
		Sender:       "fedcba9876543210fedcba9876543210",
		Kind:         uint32(TerminalOutput.Kind()),
		Purpose:      TerminalOutput,
		Machine:      "fedcba9876543210fedcba9876543210",
		Session:      "sess-1",
		Request:      "stream-0123456789abcdef",
		Seq:          42,
		Deadline:     0,
		Compression:  0,
	}
	hb, err := h.MarshalBinary()
	if err != nil {
		t.Fatalf("MarshalBinary: %v", err)
	}
	return h, hb
}

func TestCommitmentStreamingParity(t *testing.T) {
	_, hb := testEnvelopeHeader(t)
	nonce := bytes.Repeat([]byte{0x5a}, 12)

	for _, size := range []int{16, 17, 1024, 65536, 1 << 20} {
		cipher := make([]byte, size)
		for i := range cipher {
			cipher[i] = byte(i*31 + size)
		}
		c := Ciphertext{Header: hb, Nonce: nonce, Cipher: cipher}
		want, err := referenceCommitment(c)
		if err != nil {
			t.Fatalf("size=%d referenceCommitment: %v", size, err)
		}
		got, err := c.Commitment()
		if err != nil {
			t.Fatalf("size=%d Commitment: %v", size, err)
		}
		if got != want {
			t.Fatalf("size=%d commitment mismatch: got=%x want=%x", size, got, want)
		}
	}

	// Error parity checks
	badCases := []Ciphertext{
		{Header: hb, Nonce: nonce[:11], Cipher: make([]byte, 32)},
		{Header: hb, Nonce: nonce, Cipher: make([]byte, 15)},
		{Header: hb, Nonce: nonce, Cipher: make([]byte, MaxCipherBytes+1)},
		{Header: []byte("bad-header"), Nonce: nonce, Cipher: make([]byte, 32)},
		{Header: make([]byte, MaxHeaderBytes+1), Nonce: nonce, Cipher: make([]byte, 32)},
	}
	for i, tc := range badCases {
		_, refErr := referenceCommitment(tc)
		_, gotErr := tc.Commitment()
		if refErr == nil || gotErr != refErr {
			t.Fatalf("bad case %d: gotErr=%v want=%v", i, gotErr, refErr)
		}
	}
}

func TestCommitmentStreamingZeroLargeAlloc(t *testing.T) {
	_, hb := testEnvelopeHeader(t)
	c := Ciphertext{
		Header: hb,
		Nonce:  bytes.Repeat([]byte{0x11}, 12),
		Cipher: make([]byte, 1<<20),
	}
	res := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := c.Commitment(); err != nil {
				b.Fatal(err)
			}
		}
	})
	if got := res.AllocedBytesPerOp(); got > 4096 {
		t.Fatalf("Commitment allocated %d B/op for 1 MiB ciphertext; expected streaming zero-copy", got)
	}
}

func TestNewCiphertextAndOpenWithPurposeKeyParity(t *testing.T) {
	pubC, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubM, privM, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var edPubC, edPubM, xPubC, xPubM, recPub [32]byte
	copy(edPubC[:], pubC)
	copy(edPubM[:], pubM)
	xPubC[0] = 5
	xPubM[0] = 7
	recPub[0] = 9
	client := Member{ID: ID(pubC), EdPublic: edPubC, XPublic: xPubC, Kind: Client}
	machine := Member{ID: ID(pubM), EdPublic: edPubM, XPublic: xPubM, Kind: Machine}
	members := []Member{client, machine}
	sortMembers(members)
	grants := make([]Grant, len(members))
	for i, m := range members {
		grants[i] = Grant{Recipient: m.ID, Enc: [32]byte{byte(i + 1)}, Cipher: make([]byte, 48)}
	}
	s := State{
		Core: Core{
			Account:      "0123456789abcdef0123456789abcdef",
			Domain:       Digest("test/domain", []byte("pk")),
			AuthorityID:  client.ID,
			RecoveryEd:   recPub,
			Parent:       Digest("test/parent", []byte("p1")),
			Epoch:        2,
			ContentEpoch: 1,
			IssuedAt:     1000,
			Members:      members,
		},
		Grants: grants,
	}
	sh, err := s.Hash()
	if err != nil {
		t.Fatal(err)
	}
	secret := bytes.Repeat([]byte{0x42}, 32)
	seed := bytes.Repeat([]byte{0x24}, 32)
	h := Header{
		Account:      s.Core.Account,
		Domain:       s.Core.Domain,
		Epoch:        2,
		State:        sh,
		ContentEpoch: 1,
		Sender:       machine.ID,
		Kind:         uint32(TerminalOutput.Kind()),
		Purpose:      TerminalOutput,
		Machine:      machine.ID,
		Session:      "sess-1",
		Request:      "stream-0123456789abcdef",
		Seq:          7,
	}
	pk, err := DerivePurposeKey(secret, h)
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("hello streaming zero-copy devicesec")
	c, originMsg, err := NewCiphertextWithPurposeKey(pk, seed, h, plain, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wantOrigin, err := c.OriginBytes()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(originMsg, wantOrigin) {
		t.Fatal("NewCiphertextWithPurposeKey originMsg mismatch")
	}
	c.Origin = ed25519.Sign(privM, originMsg)

	// Open via standard Open()
	h1, p1, err := c.Open(secret, seed, s, s, true, 2000)
	if err != nil || !bytes.Equal(p1, plain) || h1 != h {
		t.Fatalf("Open: h=%+v p=%q err=%v", h1, p1, err)
	}
	// Open via OpenParsedWithPurposeKey()
	h2, p2, err := c.OpenParsedWithPurposeKey(pk, seed, h1, s, sh, s, true, 2000)
	if err != nil || !bytes.Equal(p2, plain) || h2 != h {
		t.Fatalf("OpenParsedWithPurposeKey: h=%+v p=%q err=%v", h2, p2, err)
	}
	// ParseWire round-trip
	wireBytes, err := c.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseWire(wireBytes)
	if err != nil || !bytes.Equal(parsed.Cipher, c.Cipher) || !bytes.Equal(parsed.Origin, c.Origin) {
		t.Fatalf("ParseWire failed: err=%v", err)
	}
}

func BenchmarkCommitment1MiB(b *testing.B) {
	h := Header{
		Account:      "0123456789abcdef0123456789abcdef",
		Domain:       Digest("test/domain", []byte("bench")),
		Epoch:        1,
		State:        Digest("test/state", []byte("s1")),
		ContentEpoch: 1,
		Sender:       "fedcba9876543210fedcba9876543210",
		Kind:         uint32(TerminalOutput.Kind()),
		Purpose:      TerminalOutput,
		Machine:      "fedcba9876543210fedcba9876543210",
		Session:      "sess-1",
		Request:      "stream-0123456789abcdef",
		Seq:          1,
	}
	hb, _ := h.MarshalBinary()
	c := Ciphertext{
		Header: hb,
		Nonce:  bytes.Repeat([]byte{0x11}, 12),
		Cipher: make([]byte, 1<<20),
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := c.Commitment(); err != nil {
			b.Fatal(err)
		}
	}
}
