package e2e

import (
	"bytes"
	"testing"

	"github.com/Lewin671/remote-agent/shared/devicesec"
)

func TestPairDomainTrustIsCommittedBeforeReveal(t *testing.T) {
	p := devicesec.Pin{Account: "0123456789abcdef0123456789abcdef"}
	p.Domain[0] = 1
	p.Genesis[0] = 2
	approver := "22222222222222222222222222222222"
	trust, err := devicesec.PairTrustDescriptor(p, approver)
	if err != nil {
		t.Fatal(err)
	}
	initiator := bytes.Repeat([]byte{5}, devicesec.MLKEM768PublicKeySize+32)
	enc := bytes.Repeat([]byte{6}, devicesec.MLKEM768HybridEncSize)
	ed := bytes.Repeat([]byte{7}, 32)
	x := bytes.Repeat([]byte{8}, 32)
	mlkem := bytes.Repeat([]byte{9}, devicesec.MLKEM768PublicKeySize)
	var rI [32]byte
	rI[0] = 0x33
	commit := devicesec.PairPQCommit(initiator, trust, rI)
	transcript := devicesec.PairPQTranscript("synthetic-pair", commit, initiator, trust, enc, 2, ed, x, mlkem)

	other := p
	other.Genesis[0] ^= 1
	changedTrust, err := devicesec.PairTrustDescriptor(other, approver)
	if err != nil {
		t.Fatal(err)
	}
	changedCommit := devicesec.PairPQCommit(initiator, changedTrust, rI)
	if bytes.Equal(commit, changedCommit) || bytes.Equal(transcript, devicesec.PairPQTranscript("synthetic-pair", changedCommit, initiator, changedTrust, enc, 2, ed, x, mlkem)) {
		t.Fatal("genesis substitution did not alter commitment and SAS")
	}
	changedX := bytes.Clone(x)
	changedX[0] ^= 1
	if bytes.Equal(transcript, devicesec.PairPQTranscript("synthetic-pair", commit, initiator, trust, enc, 2, ed, changedX, mlkem)) {
		t.Fatal("recipient X25519 key not bound")
	}
	changedMLKEM := bytes.Clone(mlkem)
	changedMLKEM[0] ^= 1
	if bytes.Equal(transcript, devicesec.PairPQTranscript("synthetic-pair", commit, initiator, trust, enc, 2, ed, x, changedMLKEM)) {
		t.Fatal("recipient ML-KEM key not bound")
	}
}
