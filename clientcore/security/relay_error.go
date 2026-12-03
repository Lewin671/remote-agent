package security

import (
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// RelayErrorDetailTypeName is the protobuf full name used by Connect error details
// for remoteagent.v1.RelayErrorDetail.
const RelayErrorDetailTypeName = devicesec.RelayErrorDetailTypeName

// ParseRelayErrorDetail decodes the first valid non-unspecified RelayErrorDetail
// from opaque Connect error detail bytes. Returns nil when absent,
// malformed, or UNSPECIFIED so callers fall back to Connect status code semantics.
func ParseRelayErrorDetail(details []RpcErrorDetail) *v1.RelayErrorDetail {
	for _, d := range details {
		if len(d.Value) == 0 {
			continue
		}
		if detail := devicesec.UnmarshalRelayErrorDetail(d.TypeName, d.Value); detail != nil {
			return detail
		}
	}
	return nil
}

func isKnownRelayErrorReason(r v1.RelayErrorReason) bool {
	return devicesec.IsKnownRelayErrorReason(r)
}
