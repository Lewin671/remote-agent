package peerwire

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

func TestPeerwirePSKOverlayAndIsolation(t *testing.T) {
	account := "0123456789abcdef0123456789abcdef"
	var domain, head [32]byte
	_, _ = rand.Read(domain[:])
	_, _ = rand.Read(head[:])
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)

	psk, err := DerivePeerPSK(secret, domain, head)
	if err != nil || len(psk) != 32 {
		t.Fatalf("DerivePeerPSK: %v (len %d)", err, len(psk))
	}
	codecPQ, err := NewCodec(account, domain, head, 5, 19, psk)
	if err != nil {
		t.Fatal(err)
	}
	// Construct a zero-PSK codec directly to verify PSK is actually mixed into IKM.
	codecNoPSK := &Codec{
		account:       []byte(account),
		accountDomain: append([]byte(nil), domain[:]...),
		head:          append([]byte(nil), head[:]...),
		memberEpoch:   5,
		protocol:      19,
	}
	wrongPSK := append([]byte(nil), psk...)
	wrongPSK[0] ^= 0xff
	codecWrongPSK, err := NewCodec(account, domain, head, 5, 19, wrongPSK)
	if err != nil {
		t.Fatal(err)
	}

	cPub, cPriv, _ := ed25519.GenerateKey(rand.Reader)
	mPub, _, _ := ed25519.GenerateKey(rand.Reader)
	from := Public{ID: []byte("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"), Sign: cPub, Role: 1, Instance: make([]byte, 16), Boot: make([]byte, 32)}
	to := Public{ID: []byte("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"), Sign: mPub, Role: 2, Instance: make([]byte, 16), Boot: make([]byte, 32)}
	_, _ = rand.Read(from.Instance)
	_, _ = rand.Read(from.Boot)
	_, _ = rand.Read(to.Instance)
	_, _ = rand.Read(to.Boot)

	shared := make([]byte, 32)
	entropy := make([]byte, SealEntropy)
	conn := make([]byte, 16)
	_, _ = rand.Read(shared)
	_, _ = rand.Read(entropy)
	_, _ = rand.Read(conn)

	ctx := Context{
		From:             from.ID,
		To:               to.ID,
		Machine:          to.ID,
		Class:            1,
		FromRole:         1,
		ToRole:           2,
		Connection:       conn,
		Seq:              1,
		Issued:           10_000,
		Deadline:         30_000,
		Domain:           []byte("bootstrap"),
		SenderInstance:   from.Instance,
		SenderBoot:       from.Boot,
		RecipientUnknown: 1,
	}
	u, err := codecPQ.Prepare(from, to, shared, ctx, 1, []byte("probe"), entropy)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := u.Finish(ed25519.Sign(cPriv, u.Message))
	if err != nil {
		t.Fatal(err)
	}

	// Same PQ codec opens cleanly.
	opened, err := codecPQ.Open(raw, from, to, shared, 15_000)
	if err != nil || string(opened.Payload) != "probe" {
		t.Fatalf("codecPQ.Open failed: %v", err)
	}
	// Zero-PSK codec MUST reject PQ packet.
	if _, err := codecNoPSK.Open(raw, from, to, shared, 15_000); err == nil {
		t.Fatal("codecNoPSK opened PQ PSK packet")
	}
	// Wrong PSK MUST reject PQ packet.
	if _, err := codecWrongPSK.Open(raw, from, to, shared, 15_000); err == nil {
		t.Fatal("codecWrongPSK opened PQ PSK packet")
	}
}

// NewCodec always requires a 32-byte PQ PSK (no classic fallback).
func TestNewCodecRequires32BytePSK(t *testing.T) {
	account := "0123456789abcdef0123456789abcdef"
	domain, head := [32]byte{1}, [32]byte{2}
	for _, tc := range []struct {
		name string
		psk  []byte
		ok   bool
	}{
		{"valid 32-byte psk", make([]byte, 32), true},
		{"nil psk", nil, false},
		{"empty psk", []byte{}, false},
		{"short psk", make([]byte, 16), false},
		{"long psk", make([]byte, 33), false},
	} {
		if _, err := NewCodec(account, domain, head, 5, 19, tc.psk); (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}
