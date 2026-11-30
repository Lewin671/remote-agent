package e2e

import (
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// MachineReplacementOrigins authenticates a contiguous archive lineage against
// an already verified chain. Expiry is checked at the candidate's first signed
// membership, not at historical-read time. This never authorizes live control.
func MachineReplacementOrigins(account, target string, states []devicesec.State, proofs []*pb.MachineReplacementProof) (map[string]bool, error) {
	return devicesec.MachineReplacementOrigins(account, target, states, proofs)
}
