package security

import (
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// ValidateAndDecodeBody unpacks p per h.Compression, validates purpose-specific
// header and structural bindings (allowing forward-compatible unknown fields on
// application bodies), and returns the decoded v1 protobuf message (or raw
// 32-byte seed for SessionKey).
func ValidateAndDecodeBody(h devicesec.Header, p []byte) (any, []byte, error) {
	return devicesec.ValidateAndDecodeBody(h, p)
}

// ValidateBody checks that packed plaintext p matches h's signed purpose and bindings.
func ValidateBody(h devicesec.Header, p []byte) error {
	return devicesec.ValidateBody(h, p)
}

// IsReadOnlyCommand reports whether cmd is classified as read-only.
func IsReadOnlyCommand(cmd *v1.Command) bool {
	return devicesec.IsReadOnlyCommand(cmd)
}
