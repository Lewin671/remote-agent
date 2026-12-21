package e2e

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

type replacementVector struct {
	Account         string                        `json:"account"`
	Old             string                        `json:"old"`
	Target          string                        `json:"target"`
	X               []byte                        `json:"x"`
	States          [][]byte                      `json:"states"`
	Proofs          []*pb.MachineReplacementProof `json:"proofs"`
	ClockSkewProofs []*pb.MachineReplacementProof `json:"clock_skew_proofs"`
	ExpiredProofs   []*pb.MachineReplacementProof `json:"expired_proofs"`
}

func TestMachineReplacementProofVectors(t *testing.T) {
	const path = "testdata/machine-replacement-vectors.json"
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v replacementVector
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	states := []devicesec.State{}
	for _, raw := range v.States {
		s, e := devicesec.ParseState(raw)
		if e != nil {
			t.Fatal(e)
		}
		states = append(states, s)
	}
	pin, _ := states[0].Pin()
	if err := pin.VerifyGenesis(states[0]); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(states); i++ {
		if err := devicesec.VerifyTransition(states[i-1], states[i], nil); err != nil {
			t.Fatal(err)
		}
	}
	origins, err := MachineReplacementOrigins(v.Account, v.Target, states, v.Proofs)
	if err != nil || len(origins) != 2 || !origins[v.Old] {
		t.Fatalf("valid replacement lineage: %v %v", origins, err)
	}
	skewOrigins, err := MachineReplacementOrigins(v.Account, v.Target, states, v.ClockSkewProofs)
	if err != nil || !skewOrigins[v.Old] {
		t.Fatalf("protocol clock skew rejected: %v", err)
	}
	if _, err := MachineReplacementOrigins(v.Account, v.Target, states, v.ExpiredProofs); err == nil {
		t.Fatal("expired admission at membership time accepted")
	}
	bad := append([]*pb.MachineReplacementProof{}, v.Proofs...)
	bad[0] = &pb.MachineReplacementProof{Approval: bytes.Clone(v.Proofs[0].Approval), Signature: bytes.Clone(v.Proofs[0].Signature)}
	bad[0].Signature[0] ^= 1
	if _, err := MachineReplacementOrigins(v.Account, v.Target, states, bad); err == nil {
		t.Fatal("forged proof accepted")
	}
	if _, err := MachineReplacementOrigins(v.Account, v.Old, states, v.Proofs); err == nil {
		t.Fatal("wrong target accepted")
	}
	origins, err = MachineReplacementOrigins(v.Account, v.Target, states, nil)
	if err != nil || origins[v.Old] {
		t.Fatal("missing proof authorized replacement")
	}
}
