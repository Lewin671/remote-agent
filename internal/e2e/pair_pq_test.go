package e2e

import (
	"bytes"
	"crypto/rand"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

func TestPQPairingEnvelopeDeflateAndDowngradeRejection(t *testing.T) {
	key := NewKey()
	payload := &pb.PairingPayload{
		Server:              "https://relay.example.com",
		Approval:            bytes.Repeat([]byte("A"), 256),
		ApprovalSignature:   bytes.Repeat([]byte("S"), 64),
		ApprovalPqSignature: bytes.Repeat([]byte("Q"), devicesec.MLDSA65SignatureSize),
		AccountPublicKey:    bytes.Repeat([]byte("K"), 32),
		SecurityStates: []*pb.SecurityState{
			{State: bytes.Repeat([]byte("X"), 4096)},
			{State: bytes.Repeat([]byte("X"), 4096)},
		},
	}
	hdr := &pb.Header{Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, RequestId: "pair-pq-1"}
	envPQ, err := SealMessage(key, hdr, payload)
	if err != nil {
		t.Fatal(err)
	}
	var got pb.PairingPayload
	gotH, err := OpenMessage(key, envPQ, hdr, &got)
	if err != nil {
		t.Fatalf("OpenMessage v2 failed: %v", err)
	}
	if gotH.Version != Version || gotH.Compression != pb.Compression_COMPRESSION_DEFLATE {
		t.Fatalf("unexpected header version=%d compression=%v", gotH.Version, gotH.Compression)
	}
	if !bytes.Equal(got.ApprovalPqSignature, payload.ApprovalPqSignature) {
		t.Fatal("ApprovalPqSignature mismatch after DEFLATE round-trip")
	}
	// Negative: classic v1 envelope must be rejected with ErrVersion.
	rawPayload, err := proto.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	v1Hdr, err := proto.MarshalOptions{Deterministic: true}.Marshal(&pb.Header{Version: 1, Kind: pb.PayloadKind_PAYLOAD_KIND_PAIRING, RequestId: "pair-pq-1"})
	if err != nil {
		t.Fatal(err)
	}
	aead, err := newGCM(key)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 12)
	envV1 := &pb.Envelope{Header: v1Hdr, Nonce: nonce, Ciphertext: aead.Seal(nil, nonce, rawPayload, v1Hdr)}
	if _, err := OpenMessage(key, envV1, hdr, &got); err != ErrVersion {
		t.Fatalf("expected ErrVersion on v1 downgrade, got %v", err)
	}
}

func TestPairKeyPQExchangeAndMITMEncTamper(t *testing.T) {
	initKey, err := NewPairKeyPQ()
	if err != nil {
		t.Fatal(err)
	}
	trust := bytes.Repeat([]byte{0x42}, 96)
	var rI, rJ [32]byte
	_, _ = rand.Read(rI[:])
	_, _ = rand.Read(rJ[:])
	commit := devicesec.PairPQCommit(initKey.Public(), trust, rI)

	devEd := make([]byte, 32)
	devX := make([]byte, 32)
	devMLKEM := make([]byte, devicesec.MLKEM768PublicKeySize)
	_, _ = rand.Read(devEd)
	_, _ = rand.Read(devX)
	_, _ = rand.Read(devMLKEM)

	info := devicesec.PairPQHPKEInfo("pair-42", commit, initKey.Public(), trust, int32(pb.DeviceKind_DEVICE_KIND_MACHINE), devEd, devX, devMLKEM)
	encJ, ssJ, err := EncapsulatePairPQ(initKey.Public(), info)
	if err != nil {
		t.Fatal(err)
	}
	ssI, err := initKey.Decapsulate(encJ, info)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ssI, ssJ) {
		t.Fatal("PQ pairing exported shared secret mismatch")
	}

	tr := devicesec.PairPQTranscript("pair-42", commit, initKey.Public(), trust, encJ, int32(pb.DeviceKind_DEVICE_KIND_MACHINE), devEd, devX, devMLKEM)
	secI, err := devicesec.DerivePQPairSecrets(ssI, tr, rI, rJ)
	if err != nil {
		t.Fatal(err)
	}
	secJ, err := devicesec.DerivePQPairSecrets(ssJ, tr, rI, rJ)
	if err != nil {
		t.Fatal(err)
	}
	if secI.SAS != secJ.SAS || !bytes.Equal(secI.Key, secJ.Key) {
		t.Fatal("honest PQ pairing SAS/key mismatch")
	}

	// Negative: MITM replaces enc after r_I and r_J are known -> SAS MUST differ.
	encM, ssM, err := EncapsulatePairPQ(initKey.Public(), info)
	if err != nil {
		t.Fatal(err)
	}
	trM := devicesec.PairPQTranscript("pair-42", commit, initKey.Public(), trust, encM, int32(pb.DeviceKind_DEVICE_KIND_MACHINE), devEd, devX, devMLKEM)
	secM, err := devicesec.DerivePQPairSecrets(ssM, trM, rI, rJ)
	if err != nil {
		t.Fatal(err)
	}
	if secM.SAS == secJ.SAS {
		t.Fatal("MITM altered enc after r_I/r_J produced identical SAS")
	}
}
