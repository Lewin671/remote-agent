package deviceauth

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lewin671/remote-agent/internal/pqcrypto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

type vectors struct {
	CompressedEnvelopes []compressedVector `json:"compressed_envelopes"`
	HandoffParent       vectorState        `json:"handoff_parent"`
	Handoff             vectorState        `json:"handoff"`
	HandoffLease        string             `json:"handoff_lease"`
	HandoffX            string             `json:"handoff_x"`

	Lease             string      `json:"lease"`
	RenewedLease      string      `json:"renewed_lease"`
	Account           string      `json:"account"`
	Domain            string      `json:"domain"`
	PhoneSeed         string      `json:"phone_seed"`
	PhoneX            string      `json:"phone_x"`
	MachineSeed       string      `json:"machine_seed"`
	MachineX          string      `json:"machine_x"`
	RecoverySeed      string      `json:"recovery_seed"`
	ContentSecret1    string      `json:"content_secret_1"`
	ContentSecret2    string      `json:"content_secret_2"`
	ContentSecret3    string      `json:"content_secret_3"`
	Genesis           vectorState `json:"genesis"`
	Added             vectorState `json:"added"`
	Renewal           vectorState `json:"renewal"`
	Recovery          vectorState `json:"recovery"`
	RecoveryStatement string      `json:"recovery_statement"`
}
type vectorState struct {
	State string `json:"state"`
	Hash  string `json:"hash"`
}

func buildVectors(t *testing.T) vectors {
	t.Helper()
	g, pin, phoneEd, phoneX, recovery := testGenesis(t)
	secret1 := bytes.Repeat([]byte{0x33}, 32)
	phone, _ := g.Core.Member(g.Core.AuthorityID)
	machine, machineEd, machineX := testMember(t, 0x44, devicesec.Machine)
	secret2 := bytes.Repeat([]byte{0x55}, 32)
	added, err := testBuildStateWithRawPrev(g, []devicesec.Member{phone, machine}, nil, secret2, mustPrev(t, secret2, secret1), phoneEd, 1_700_000_100_000)
	if err != nil {
		t.Fatal(err)
	}
	rotationKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0xa1}, 32))
	var rotationPub [32]byte
	copy(rotationPub[:], rotationKey.Public().(ed25519.PublicKey))
	renewed, err := testBuildRecoveryKeyRotation(added, secret2, rotationPub, phoneEd, 1_700_000_200_000)
	if err != nil {
		t.Fatal(err)
	}
	newPhone, newPhoneEd, newPhoneX := testMember(t, 0x77, devicesec.Client)
	var newRecoveryPub [32]byte
	newRecoveryPub[0] = 0x88
	rec, stmt, err := testBuildRecovery(renewed, newPhone, []devicesec.Member{machine, newPhone}, bytes.Repeat([]byte{0x99}, 32), newPhoneEd, rotationKey, newRecoveryPub, 1_700_000_300_000)
	if err != nil {
		t.Fatal(err)
	}
	_ = pin
	_ = machineEd
	_ = newPhoneX
	b := func(s devicesec.State) vectorState {
		raw, err := s.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		h, _ := s.Hash()
		return vectorState{State: base64.StdEncoding.EncodeToString(raw), Hash: hex.EncodeToString(h[:])}
	}
	stmtRaw, err := stmt.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	l, _ := testBuildLease(added, phoneEd, added.Core.IssuedAt)
	lr, _ := l.MarshalBinary()
	l2, _ := testBuildLease(added, phoneEd, added.Core.IssuedAt+devicesec.Lease/2)
	l2r, _ := l2.MarshalBinary()
	handoffParent, err := testBuildPairState(added, newPhone, newPhone.XPublic[:], secret2, bytes.Repeat([]byte{0xaa}, 32), phoneEd, 1_700_000_250_000)
	if err != nil {
		t.Fatal(err)
	}
	handoff, err := testBuildHandoff(handoffParent, newPhone.ID, newRecoveryPub, bytes.Repeat([]byte{0xaa}, 32), bytes.Repeat([]byte{0xbb}, 32), phoneEd, 1_700_000_260_000)
	if err != nil {
		t.Fatal(err)
	}
	hl, _ := testBuildLease(handoff, newPhoneEd, handoff.Core.IssuedAt)
	hlr, _ := hl.MarshalBinary()
	return vectors{CompressedEnvelopes: buildCompressedVectors(t, pin, g, added, machineEd, machineX), HandoffParent: b(handoffParent), Handoff: b(handoff), HandoffLease: base64.StdEncoding.EncodeToString(hlr), HandoffX: hex.EncodeToString(newPhoneX), Lease: base64.StdEncoding.EncodeToString(lr), RenewedLease: base64.StdEncoding.EncodeToString(l2r),
		Account: g.Core.Account, Domain: hex.EncodeToString(g.Core.Domain[:]),
		PhoneSeed: hex.EncodeToString(phoneEd.Seed()), PhoneX: hex.EncodeToString(phoneX),
		MachineSeed: hex.EncodeToString(machineEd.Seed()), MachineX: hex.EncodeToString(machineX),
		RecoverySeed:   hex.EncodeToString(recovery.Seed()),
		ContentSecret1: hex.EncodeToString(secret1), ContentSecret2: hex.EncodeToString(secret2), ContentSecret3: hex.EncodeToString(bytes.Repeat([]byte{0x99}, 32)),
		Genesis: b(g), Added: b(added), Renewal: b(renewed), Recovery: b(rec),
		RecoveryStatement: base64.StdEncoding.EncodeToString(stmtRaw),
	}
}

func TestVectors(t *testing.T) {
	path := filepath.Join("testdata", "domain-v3.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	decodeState := func(s vectorState) devicesec.State {
		b, err := base64.StdEncoding.DecodeString(s.State)
		if err != nil {
			t.Fatal(err)
		}
		st, err := devicesec.ParseState(b)
		if err != nil {
			t.Fatal(err)
		}
		h, _ := st.Hash()
		if hex.EncodeToString(h[:]) != s.Hash {
			t.Fatalf("state hash mismatch at epoch %d", st.Core.Epoch)
		}
		return st
	}
	g := decodeState(v.Genesis)
	added := decodeState(v.Added)
	renewed := decodeState(v.Renewal)
	rec := decodeState(v.Recovery)
	if err := devicesec.VerifyTransition(g, added, nil); err != nil {
		t.Fatalf("added: %v", err)
	}
	if err := devicesec.VerifyTransition(added, renewed, nil); err != nil {
		t.Fatalf("renewal: %v", err)
	}
	stmtRaw, _ := base64.StdEncoding.DecodeString(v.RecoveryStatement)
	stmt, err := devicesec.ParseRecoveryStatement(stmtRaw)
	if err != nil {
		t.Fatal(err)
	}
	if err := devicesec.VerifyTransition(renewed, rec, &stmt); err != nil {
		t.Fatalf("recovery: %v", err)
	}
	if len(rec.PrevSecret) != 0 {
		t.Fatal("recovery vector carries PrevSecret")
	}
	pin, err := g.Pin()
	if err != nil || pin.VerifyGenesis(g) != nil {
		t.Fatalf("historical v3 genesis: %v", err)
	}
	// Historical v3 PrevSecret backward derivation still works across v3 states.
	if prev, err := devicesec.OpenPrevSecret(mustHex(t, v.ContentSecret2), added.PrevSecret); err != nil || !bytes.Equal(prev, mustHex(t, v.ContentSecret1)) {
		t.Fatalf("historical v3 PrevSecret: %v", err)
	}
	if _, ok := rec.Core.Member(g.Core.AuthorityID); ok {
		t.Fatal("removed authority still present in recovery state")
	}
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestGenerateVectors(t *testing.T) {
	if os.Getenv("GEN_VECTORS") == "" {
		t.Skip("set GEN_VECTORS=1 to regenerate")
	}
	v := buildVectors(t)
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("testdata", "domain-v3.json"), append(b, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}

type envelopeVector struct {
	Account string `json:"account"`
	Domain  string `json:"domain"`
	State   string `json:"state"`
	Secret  string `json:"content_secret"`
	Header  string `json:"header"`
	Nonce   string `json:"nonce"`
	Cipher  string `json:"cipher"`
	Origin  string `json:"origin"`
	Plain   string `json:"plain"`
}

func TestGenerateEnvelopeVector(t *testing.T) {
	if os.Getenv("GEN_VECTORS") == "" {
		t.Skip("set GEN_VECTORS=1 to regenerate")
	}
	g, _, phoneEd, _, _ := testGenesis(t)
	secret1 := bytes.Repeat([]byte{0x33}, 32)
	phone, _ := g.Core.Member(g.Core.AuthorityID)
	machine, _, _ := testMember(t, 0x44, devicesec.Machine)
	secret2 := bytes.Repeat([]byte{0x55}, 32)
	added, err := testBuildStateWithRawPrev(g, []devicesec.Member{phone, machine}, nil, secret2, mustPrev(t, secret2, secret1), phoneEd, 1_700_000_100_000)
	if err != nil {
		t.Fatal(err)
	}
	h := devicesec.Header{Account: added.Core.Account, Domain: added.Core.Domain, Epoch: added.Core.Epoch, State: mustHash(t, added), ContentEpoch: added.Core.ContentEpoch, Sender: phone.ID, Kind: 5, Purpose: devicesec.Command, Machine: machine.ID, Request: "0123456789abcdef", Deadline: 1_700_000_200_000}
	plain := []byte("protocol-10 vector")
	w, err := Seal(secret2, nil, h, plain, phoneEd)
	if err != nil {
		t.Fatal(err)
	}
	v := envelopeVector{Account: added.Core.Account, Domain: hex.EncodeToString(added.Core.Domain[:]), State: base64.StdEncoding.EncodeToString(mustRawState(t, added)), Secret: hex.EncodeToString(secret2), Header: base64.StdEncoding.EncodeToString(w.Header), Nonce: base64.StdEncoding.EncodeToString(w.Nonce), Cipher: base64.StdEncoding.EncodeToString(w.Cipher), Origin: base64.StdEncoding.EncodeToString(w.Origin), Plain: base64.StdEncoding.EncodeToString(plain)}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("..", "e2e", "testdata", "v3-vectors.json"), append(b, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}
func mustRawState(t *testing.T, s devicesec.State) []byte {
	t.Helper()
	b, err := s.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type vectorsV4 struct {
	Account         string      `json:"account"`
	Domain          string      `json:"domain"`
	PhoneSeed       string      `json:"phone_seed"`
	PhoneX          string      `json:"phone_x"`
	PhoneMLKem      string      `json:"phone_mlkem"`
	PhoneMLKemPub   string      `json:"phone_mlkem_pub"`
	PhoneMLDSA      string      `json:"phone_mldsa"`
	PhoneMLDSAPub   string      `json:"phone_mldsa_pub"`
	MachineSeed     string      `json:"machine_seed"`
	MachineX        string      `json:"machine_x"`
	MachineMLKem    string      `json:"machine_mlkem"`
	MachineMLKemPub string      `json:"machine_mlkem_pub"`
	ContentSecret1  string      `json:"content_secret_1"`
	ContentSecret2  string      `json:"content_secret_2"`
	Genesis         vectorState `json:"genesis"`
	Added           vectorState `json:"added"`
	Lease           string      `json:"lease"`
}

func buildVectorsV4(t *testing.T) vectorsV4 {
	t.Helper()
	account := "0123456789abcdef0123456789abcdef"
	var domain devicesec.Hash
	copy(domain[:], mustHex(t, "0502f489b4cebe52e25e238aabf226f4c573cf68b01b33af4dfa0d8329873bec"))

	phoneSeed := bytes.Repeat([]byte{0x11}, 32)
	phoneEd := ed25519.NewKeyFromSeed(phoneSeed)
	phoneX := mustHex(t, "7268259908c56878cd0168407c6940971ddc77b6905e89bb2be57325683ecadd")
	phoneXPriv, err := ecdh.X25519().NewPrivateKey(phoneX)
	if err != nil {
		t.Fatal(err)
	}
	phoneMLKem := bytes.Repeat([]byte{0x12}, 64)
	phoneMLKemPub, err := pqcrypto.MLKEM768PublicKey(phoneMLKem)
	if err != nil {
		t.Fatal(err)
	}
	phoneMLDSA := bytes.Repeat([]byte{0x13}, 32)
	phoneMLDSAPub, err := pqcrypto.MLDSA65PublicKey(phoneMLDSA)
	if err != nil {
		t.Fatal(err)
	}
	phone, err := devicesec.NewMemberPQ(phoneEd.Public().(ed25519.PublicKey), phoneXPriv.PublicKey().Bytes(), phoneMLKemPub, devicesec.Client)
	if err != nil {
		t.Fatal(err)
	}

	machineSeed := bytes.Repeat([]byte{0x44}, 32)
	machineEd := ed25519.NewKeyFromSeed(machineSeed)
	machineX := mustHex(t, "34a87223bf3bf9f552f31eb240d7fc975b31d10450ae56aa465587d5e16ce196")
	machineXPriv, err := ecdh.X25519().NewPrivateKey(machineX)
	if err != nil {
		t.Fatal(err)
	}
	machineMLKem := bytes.Repeat([]byte{0x45}, 64)
	machineMLKemPub, err := pqcrypto.MLKEM768PublicKey(machineMLKem)
	if err != nil {
		t.Fatal(err)
	}
	machine, err := devicesec.NewMemberPQ(machineEd.Public().(ed25519.PublicKey), machineXPriv.PublicKey().Bytes(), machineMLKemPub, devicesec.Machine)
	if err != nil {
		t.Fatal(err)
	}

	recEd := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x22}, 32))
	var recEdPub [32]byte
	copy(recEdPub[:], recEd.Public().(ed25519.PublicKey))
	recPQ := bytes.Repeat([]byte{0x23}, 32)
	recPQPub, err := pqcrypto.MLDSA65PublicKey(recPQ)
	if err != nil {
		t.Fatal(err)
	}

	secret1 := bytes.Repeat([]byte{0x33}, 32)
	secret2 := bytes.Repeat([]byte{0x55}, 32)

	g, err := BuildGenesisPQ(account, domain, phone, phoneMLKemPub, recEdPub, recPQPub, secret1, phoneEd, phoneMLDSA, phoneMLDSAPub, 1_700_000_000_000)
	if err != nil {
		t.Fatal(err)
	}
	added, err := BuildPairStatePQ(g, machine, map[string][]byte{
		phone.ID:   phoneMLKemPub,
		machine.ID: machineMLKemPub,
	}, secret1, secret2, phoneEd, phoneMLDSA, 1_700_000_100_000)
	if err != nil {
		t.Fatal(err)
	}
	l, err := BuildLeasePQ(added, phoneEd, phoneMLDSA, added.Core.IssuedAt)
	if err != nil {
		t.Fatal(err)
	}
	lr, err := l.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	encodeState := func(s devicesec.State) vectorState {
		raw, err := s.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		h, err := s.Hash()
		if err != nil {
			t.Fatal(err)
		}
		return vectorState{State: base64.StdEncoding.EncodeToString(raw), Hash: hex.EncodeToString(h[:])}
	}
	return vectorsV4{
		Account:         account,
		Domain:          hex.EncodeToString(domain[:]),
		PhoneSeed:       hex.EncodeToString(phoneSeed),
		PhoneX:          hex.EncodeToString(phoneX),
		PhoneMLKem:      hex.EncodeToString(phoneMLKem),
		PhoneMLKemPub:   hex.EncodeToString(phoneMLKemPub),
		PhoneMLDSA:      hex.EncodeToString(phoneMLDSA),
		PhoneMLDSAPub:   hex.EncodeToString(phoneMLDSAPub),
		MachineSeed:     hex.EncodeToString(machineSeed),
		MachineX:        hex.EncodeToString(machineX),
		MachineMLKem:    hex.EncodeToString(machineMLKem),
		MachineMLKemPub: hex.EncodeToString(machineMLKemPub),
		ContentSecret1:  hex.EncodeToString(secret1),
		ContentSecret2:  hex.EncodeToString(secret2),
		Genesis:         encodeState(g),
		Added:           encodeState(added),
		Lease:           base64.StdEncoding.EncodeToString(lr),
	}
}

func TestGenerateVectorsV4(t *testing.T) {
	if os.Getenv("GEN_VECTORS") == "" {
		t.Skip("set GEN_VECTORS=1 to regenerate")
	}
	v := buildVectorsV4(t)
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("testdata", "domain-v4.json"), append(b, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestVectorsV4(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "domain-v4.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v vectorsV4
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	decodeState := func(s vectorState) devicesec.State {
		b, err := base64.StdEncoding.DecodeString(s.State)
		if err != nil {
			t.Fatal(err)
		}
		st, err := devicesec.ParseState(b)
		if err != nil {
			t.Fatal(err)
		}
		h, err := st.Hash()
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(h[:]) != s.Hash {
			t.Fatalf("v4 state hash mismatch at epoch %d", st.Core.Epoch)
		}
		return st
	}
	g := decodeState(v.Genesis)
	added := decodeState(v.Added)
	pin, err := g.Pin()
	if err != nil || pin.VerifyGenesis(g) != nil {
		t.Fatalf("v4 genesis: %v", err)
	}
	if err := devicesec.VerifyTransitionWithPQ(g, added, nil, &devicesec.ChainPQKeys{AuthorityPQPub: g.AuthorityPQPub, RecoveryPQPub: g.RecoveryPQPub}); err != nil {
		t.Fatalf("v4 transition: %v", err)
	}
	leaseRaw, err := base64.StdEncoding.DecodeString(v.Lease)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := devicesec.ParseLease(leaseRaw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := InitEndpointPQ("", pin, []devicesec.State{g, added}, []*devicesec.RecoveryStatement{nil, nil}, g.Core.AuthorityID, mustHex(t, v.PhoneSeed), mustHex(t, v.PhoneX), mustHex(t, v.PhoneMLKem), lease); err != nil {
		t.Fatalf("v4 InitEndpointPQ phone: %v", err)
	}
	machineID := devicesec.ID(ed25519.NewKeyFromSeed(mustHex(t, v.MachineSeed)).Public().(ed25519.PublicKey))
	if _, err := InitEndpointPQ("", pin, []devicesec.State{g, added}, []*devicesec.RecoveryStatement{nil, nil}, machineID, mustHex(t, v.MachineSeed), mustHex(t, v.MachineX), mustHex(t, v.MachineMLKem), lease); err != nil {
		t.Fatalf("v4 InitEndpointPQ machine: %v", err)
	}
}
