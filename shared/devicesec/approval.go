package devicesec

import (
	"bytes"
	"crypto/hkdf"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"

	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

// Domain-separated Ed25519 signing contexts shared across relay, daemon, and clients.
const (
	RegisterContext            = "remote-agent/v1/register\x00"
	LoginContext               = "remote-agent/v1/login\x00"
	PairApprovalContext        = "remote-agent/v1/pair-approval\x00"
	DeleteAccountPrefix        = "remote-agent/v1/delete-account\x00"
	DeleteMachineRecordsPrefix = "remote-agent/v1/delete-machine-records\x00"
	RelayErrorDetailTypeName   = "remoteagent.v1.RelayErrorDetail"
)

// ConnectRPC status codes shared across sans-IO client security and error classifiers.
const (
	ConnectCodeCanceled           int32 = 1
	ConnectCodeUnknown            int32 = 2
	ConnectCodeInvalidArgument    int32 = 3
	ConnectCodeDeadlineExceeded   int32 = 4
	ConnectCodeNotFound           int32 = 5
	ConnectCodeAlreadyExists      int32 = 6
	ConnectCodePermissionDenied   int32 = 7
	ConnectCodeResourceExhausted  int32 = 8
	ConnectCodeFailedPrecondition int32 = 9
	ConnectCodeAborted            int32 = 10
	ConnectCodeOutOfRange         int32 = 11
	ConnectCodeUnimplemented      int32 = 12
	ConnectCodeInternal           int32 = 13
	ConnectCodeUnavailable        int32 = 14
	ConnectCodeDataLoss           int32 = 15
	ConnectCodeUnauthenticated    int32 = 16
)

var ErrPairApproval = errors.New("security: invalid pair approval")

// DeriveAccountSignSeed derives the 32-byte account Ed25519 seed from a 32-byte root key.
func DeriveAccountSignSeed(root []byte) ([]byte, error) {
	if len(root) != 32 {
		return nil, ErrInvalid
	}
	return hkdf.Key(sha256.New, root, nil, "remote-agent/v1/account-sign", 32)
}

// AccountDeletionMessage binds an irreversible account deletion to the current
// membership head and a server-issued, single-use, one-minute challenge.
func AccountDeletionMessage(account string, head, challenge []byte) []byte {
	b := make([]byte, 0, len(DeleteAccountPrefix)+len(account)+1+len(head)+len(challenge))
	b = append(b, DeleteAccountPrefix...)
	b = append(b, account...)
	b = append(b, 0)
	b = append(b, head...)
	return append(b, challenge...)
}

// MachineRecordsDeletionMessage binds an irreversible machine archive deletion
// to the current membership head and a server-issued challenge.
func MachineRecordsDeletionMessage(account, machineID string, head, challenge []byte) []byte {
	b := make([]byte, 0, len(DeleteMachineRecordsPrefix)+len(account)+1+len(machineID)+1+len(head)+len(challenge))
	b = append(b, DeleteMachineRecordsPrefix...)
	b = append(b, account...)
	b = append(b, 0)
	b = append(b, machineID...)
	b = append(b, 0)
	b = append(b, head...)
	return append(b, challenge...)
}

// PQBindSigningBytes builds the self-signed device Ed25519 binding message for
// PutDevicePQKeys (monotonic pqBindSeq prevents replay by an untrusted relay).
func PQBindSigningBytes(account, deviceID string, xPub [32]byte, seq uint64, mlkemPub, mldsaPub []byte) []byte {
	e := Encoder{B: []byte("ra-pq/pq-bind\x00")}
	e.Raw([]byte(account))
	e.U8(0)
	e.Raw([]byte(deviceID))
	e.U8(0)
	e.Raw(xPub[:])
	e.U64(seq)
	e.LP(mlkemPub)
	e.LP(mldsaPub)
	return e.B
}

// VerifyPairApprovalPQ verifies both the Ed25519 signature and the ML-DSA-65
// signature (ctx="ra-pq/pair-approval") over a v1.PairApproval payload.
func VerifyPairApprovalPQ(raw, edSig, pqSig, authorityPQPub []byte) (*v1.PairApproval, error) {
	a, err := VerifyPairApproval(raw, edSig)
	if err != nil {
		return nil, err
	}
	if !VerifyMLDSA65(authorityPQPub, raw, PQPairApprovalCtx, pqSig) {
		return nil, ErrPairApproval
	}
	return a, nil
}

// VerifyPairApproval parses and verifies a signed v1.PairApproval payload using
// strict unknown-field checks and Ed25519 signature verification.
func VerifyPairApproval(raw, signature []byte) (*v1.PairApproval, error) {
	if len(raw) == 0 || len(raw) > 1024 || len(signature) != Ed25519SignatureSize {
		return nil, ErrPairApproval
	}
	var a v1.PairApproval
	if UnmarshalKnown(raw, &a) != nil {
		return nil, ErrPairApproval
	}
	if !IsDeviceID(a.AccountId) || !IsDeviceID(a.PairingId) || !IsDeviceID(a.ApproverDeviceId) {
		return nil, ErrPairApproval
	}
	if len(a.ApproverPublicKey) != Ed25519PublicKeySize || len(a.CandidateDevicePublicKey) != Ed25519PublicKeySize || len(a.Nonce) != 16 || a.ExpiresMs <= 0 {
		return nil, ErrPairApproval
	}
	if a.CandidateKind != v1.DeviceKind_DEVICE_KIND_CLIENT && a.CandidateKind != v1.DeviceKind_DEVICE_KIND_MACHINE {
		return nil, ErrPairApproval
	}
	candID := ID(a.CandidateDevicePublicKey)
	if a.ReplacesDeviceId != "" && (!IsDeviceID(a.ReplacesDeviceId) || a.CandidateKind != v1.DeviceKind_DEVICE_KIND_MACHINE || a.ReplacesDeviceId == candID) {
		return nil, ErrPairApproval
	}
	if ID(a.ApproverPublicKey) != a.ApproverDeviceId || a.ApproverDeviceId == candID {
		return nil, ErrPairApproval
	}
	msg := make([]byte, 0, len(PairApprovalContext)+len(raw))
	msg = append(msg, PairApprovalContext...)
	msg = append(msg, raw...)
	if !VerifyEd25519(a.ApproverPublicKey, msg, signature) {
		return nil, ErrPairApproval
	}
	return &a, nil
}

// MachineReplacementOrigins verifies authority-signed replacement lineage proofs
// (oldest first) for target on account against the verified membership chain states.
func MachineReplacementOrigins(account, target string, states []State, proofs []*v1.MachineReplacementProof) (map[string]bool, error) {
	origins := map[string]bool{}
	if len(proofs) == 0 {
		return origins, nil
	}
	if len(proofs) > MaxPairStates || !IsDeviceID(account) || !IsDeviceID(target) {
		return nil, ErrPairApproval
	}
	cur := target
	for i := len(proofs) - 1; i >= 0; i-- {
		p := proofs[i]
		if p == nil || HasUnknownFields(p) {
			return nil, ErrPairApproval
		}
		a, err := VerifyPairApproval(p.Approval, p.Signature)
		if err != nil {
			return nil, err
		}
		if a.AccountId != account || a.ReplacesDeviceId == "" || a.CandidateKind != v1.DeviceKind_DEVICE_KIND_MACHINE || ID(a.CandidateDevicePublicKey) != cur {
			return nil, ErrPairApproval
		}
		var first *State
		var firstPQKeys ChainPQKeys
		var keys ChainPQKeys
		oldMachine := false
		for j := range states {
			s := &states[j]
			if err := keys.Advance(*s); err != nil {
				return nil, ErrPairApproval
			}
			if m, ok := s.Core.Member(cur); ok {
				if m.Kind != Machine || !bytes.Equal(m.EdPublic[:], a.CandidateDevicePublicKey) {
					return nil, ErrPairApproval
				}
				first = s
				firstPQKeys = keys.Clone()
				break
			}
			if m, ok := s.Core.Member(a.ReplacesDeviceId); ok && m.Kind == Machine {
				oldMachine = true
			}
		}
		if first == nil || !oldMachine || first.Core.AuthorityID != a.ApproverDeviceId ||
			!slices.Contains(first.Core.Removed, a.ReplacesDeviceId) ||
			uint64(a.ExpiresMs)+MaxClockSkew < first.Core.IssuedAt {
			return nil, ErrPairApproval
		}
		signer, ok := first.Core.Member(a.ApproverDeviceId)
		if !ok || !bytes.Equal(signer.EdPublic[:], a.ApproverPublicKey) {
			return nil, ErrPairApproval
		}
		if first.Core.IsPQ() {
			if !VerifyMLDSA65(firstPQKeys.AuthorityPQPub, p.Approval, PQPairApprovalCtx, p.PqSignature) {
				return nil, ErrPairApproval
			}
		}
		if origins[a.ReplacesDeviceId] {
			return nil, ErrPairApproval
		}
		origins[a.ReplacesDeviceId] = true
		cur = a.ReplacesDeviceId
	}
	return origins, nil
}

// ConnectCodeName maps a numeric ConnectRPC status code to its canonical snake_case name.
func ConnectCodeName(code int32) string {
	switch code {
	case ConnectCodeCanceled:
		return "canceled"
	case ConnectCodeUnknown:
		return "unknown"
	case ConnectCodeInvalidArgument:
		return "invalid_argument"
	case ConnectCodeDeadlineExceeded:
		return "deadline_exceeded"
	case ConnectCodeNotFound:
		return "not_found"
	case ConnectCodeAlreadyExists:
		return "already_exists"
	case ConnectCodePermissionDenied:
		return "permission_denied"
	case ConnectCodeResourceExhausted:
		return "resource_exhausted"
	case ConnectCodeFailedPrecondition:
		return "failed_precondition"
	case ConnectCodeAborted:
		return "aborted"
	case ConnectCodeOutOfRange:
		return "out_of_range"
	case ConnectCodeUnimplemented:
		return "unimplemented"
	case ConnectCodeInternal:
		return "internal"
	case ConnectCodeUnavailable:
		return "unavailable"
	case ConnectCodeDataLoss:
		return "data_loss"
	case ConnectCodeUnauthenticated:
		return "unauthenticated"
	default:
		return "unknown"
	}
}

// UnmarshalRelayErrorDetail decodes a non-unspecified RelayErrorDetail when
// typeName matches RelayErrorDetailTypeName, returning nil otherwise.
func UnmarshalRelayErrorDetail(typeName string, value []byte) *v1.RelayErrorDetail {
	if len(value) == 0 || strings.TrimPrefix(typeName, "type.googleapis.com/") != RelayErrorDetailTypeName {
		return nil
	}
	var detail v1.RelayErrorDetail
	if proto.Unmarshal(value, &detail) != nil || detail.Reason == v1.RelayErrorReason_RELAY_ERROR_REASON_UNSPECIFIED {
		return nil
	}
	return &detail
}

// IsKnownRelayErrorReason reports whether r is a non-zero RelayErrorReason
// defined in this schema. Unrecognized future enum values return false so
// callers fall back to Connect status code semantics just like UNSPECIFIED.
func IsKnownRelayErrorReason(r v1.RelayErrorReason) bool {
	switch r {
	case v1.RelayErrorReason_RELAY_ERROR_REASON_LOGIN_FAILED,
		v1.RelayErrorReason_RELAY_ERROR_REASON_PROTOCOL_MISMATCH,
		v1.RelayErrorReason_RELAY_ERROR_REASON_TOKEN_INVALID,
		v1.RelayErrorReason_RELAY_ERROR_REASON_ACCOUNT_SUSPENDED,
		v1.RelayErrorReason_RELAY_ERROR_REASON_DEVICE_NOT_MEMBER,
		v1.RelayErrorReason_RELAY_ERROR_REASON_NO_SECURITY_DOMAIN,
		v1.RelayErrorReason_RELAY_ERROR_REASON_NOT_AUTHORITY,
		v1.RelayErrorReason_RELAY_ERROR_REASON_CLOCK_AHEAD,
		v1.RelayErrorReason_RELAY_ERROR_REASON_SECURITY_CHAIN_FULL,
		v1.RelayErrorReason_RELAY_ERROR_REASON_SETUP_TOKEN_REQUIRED,
		v1.RelayErrorReason_RELAY_ERROR_REASON_SIGNUP_POW_REQUIRED,
		v1.RelayErrorReason_RELAY_ERROR_REASON_SIGNUP_POW_INVALID,
		v1.RelayErrorReason_RELAY_ERROR_REASON_SIGNUP_TOKEN_ONLY,
		v1.RelayErrorReason_RELAY_ERROR_REASON_RATE_LIMITED,
		v1.RelayErrorReason_RELAY_ERROR_REASON_RELAY_DISK_LOW,
		v1.RelayErrorReason_RELAY_ERROR_REASON_RELAY_ACCOUNTS_FULL,
		v1.RelayErrorReason_RELAY_ERROR_REASON_QUOTA_DEVICES,
		v1.RelayErrorReason_RELAY_ERROR_REASON_QUOTA_MACHINES,
		v1.RelayErrorReason_RELAY_ERROR_REASON_QUOTA_SESSIONS,
		v1.RelayErrorReason_RELAY_ERROR_REASON_QUOTA_STORAGE,
		v1.RelayErrorReason_RELAY_ERROR_REASON_PAIRING_INVALID_OR_EXPIRED,
		v1.RelayErrorReason_RELAY_ERROR_REASON_PAIRING_ALREADY_JOINED,
		v1.RelayErrorReason_RELAY_ERROR_REASON_RECOVERY_INVALID,
		v1.RelayErrorReason_RELAY_ERROR_REASON_RECOVERY_NOT_READY,
		v1.RelayErrorReason_RELAY_ERROR_REASON_RECOVERY_REJECTED:
		return true
	default:
		return false
	}
}
