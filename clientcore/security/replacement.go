package security

import (
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// PairApprovalContext is the fixed domain-separation prefix for pair approvals.
const PairApprovalContext = devicesec.PairApprovalContext

// VerifyPairApproval parses and verifies a signed v1.PairApproval payload using
// strict unknown-field checks and Ed25519 signature verification.
func VerifyPairApproval(raw, signature []byte) (*v1.PairApproval, error) {
	return devicesec.VerifyPairApproval(raw, signature)
}

// MachineReplacementOrigins verifies authority-signed replacement lineage proofs
// (oldest first) for target on account against the verified membership chain states.
func MachineReplacementOrigins(account, target string, states []devicesec.State, proofs []*v1.MachineReplacementProof) (map[string]bool, error) {
	return devicesec.MachineReplacementOrigins(account, target, states, proofs)
}
