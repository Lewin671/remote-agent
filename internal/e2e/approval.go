package e2e

import (
	"crypto/ed25519"
	"crypto/rand"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/pqcrypto"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

const PairApprovalContext = devicesec.PairApprovalContext

var ErrPairApproval = devicesec.ErrPairApproval

// NewPairApproval is called only after the user confirms the SAS. The
// independent device key authorizes the candidate, never the shared root.
func NewPairApproval(accountID, pairingID string, signer ed25519.PrivateKey, candidate []byte, kind pb.DeviceKind, expires int64) ([]byte, []byte, error) {
	return NewPairApprovalReplacing(accountID, pairingID, signer, candidate, kind, expires, "")
}

// NewPairApprovalPQ builds a dual-signed (Ed25519 + ML-DSA-65) pairing approval.
func NewPairApprovalPQ(accountID, pairingID string, signer ed25519.PrivateKey, mldsaSeed []byte, candidate []byte, kind pb.DeviceKind, expires int64) ([]byte, []byte, []byte, error) {
	return NewPairApprovalReplacingPQ(accountID, pairingID, signer, mldsaSeed, candidate, kind, expires, "")
}

// NewPairApprovalReplacingPQ builds a dual-signed (Ed25519 + ML-DSA-65) pairing
// approval that optionally binds a replacement archive.
func NewPairApprovalReplacingPQ(accountID, pairingID string, signer ed25519.PrivateKey, mldsaSeed []byte, candidate []byte, kind pb.DeviceKind, expires int64, replaces string) ([]byte, []byte, []byte, error) {
	raw, sig, err := NewPairApprovalReplacing(accountID, pairingID, signer, candidate, kind, expires, replaces)
	if err != nil {
		return nil, nil, nil, err
	}
	pqSig, err := pqcrypto.MLDSA65Sign(mldsaSeed, raw, devicesec.PQPairApprovalCtx)
	if err != nil {
		return nil, nil, nil, err
	}
	return raw, sig, pqSig, nil
}

// NewPairApprovalReplacing binds a fresh machine identity to an explicitly
// selected revoked machine's archive. Only the authority signs this decision.
func NewPairApprovalReplacing(accountID, pairingID string, signer ed25519.PrivateKey, candidate []byte, kind pb.DeviceKind, expires int64, replaces string) ([]byte, []byte, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	pub := signer.Public().(ed25519.PublicKey)
	a := &pb.PairApproval{AccountId: accountID, PairingId: pairingID, ApproverDeviceId: DeviceID(pub), ApproverPublicKey: pub, CandidateDevicePublicKey: candidate, CandidateKind: kind, ExpiresMs: expires, Nonce: nonce, ReplacesDeviceId: replaces}
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(a)
	if err != nil {
		return nil, nil, err
	}
	sig := ed25519.Sign(signer, append([]byte(PairApprovalContext), raw...))
	if _, err := VerifyPairApproval(raw, sig); err != nil {
		return nil, nil, err
	}
	return raw, sig, nil
}

// VerifyPairApproval checks the signed bytes and identity bindings.
func VerifyPairApproval(raw, sig []byte) (*pb.PairApproval, error) {
	return devicesec.VerifyPairApproval(raw, sig)
}
