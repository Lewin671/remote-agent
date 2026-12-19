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
	codecPQ, err := NewCodec(account, domain, head, 5, 16, psk)
	if err != nil {
		t.Fatal(err)
	}
	codecClassic, err := NewCodec(account, domain, head, 5, 16)
	if err != nil {
		t.Fatal(err)
	}
	wrongPSK := append([]byte(nil), psk...)
	wrongPSK[0] ^= 0xff
	codecWrongPSK, err := NewCodec(account, domain, head, 5, 16, wrongPSK)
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
	// Classic codec (no PSK) MUST reject PQ packet.
	if _, err := codecClassic.Open(raw, from, to, shared, 15_000); err == nil {
		t.Fatal("codecClassic opened PQ PSK packet")
	}
	// Wrong PSK MUST reject PQ packet.
	if _, err := codecWrongPSK.Open(raw, from, to, shared, 15_000); err == nil {
		t.Fatal("codecWrongPSK opened PQ PSK packet")
	}
}
