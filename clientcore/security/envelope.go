// Package security implements the sans-IO client security gate: membership
// chain verification, grant opening via externalized KEM, envelope opening/sealing,
// strict protobuf body validation, lease checking, and WebCrypto offload routing.
package security

import (
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// Projection builds the unauthenticated routing header projection from h.
func Projection(h devicesec.Header) *v1.Header {
	return devicesec.Projection(h)
}

// ToProtoEnvelope converts a canonical signed devicesec.Ciphertext to a wire v1.Envelope.
func ToProtoEnvelope(w devicesec.Ciphertext) (*v1.Envelope, error) {
	return devicesec.ToProtoEnvelope(w)
}

// FromProtoEnvelope validates unknown fields, header projection consistency, and
// wire constraints before returning a devicesec.Ciphertext.
func FromProtoEnvelope(env *v1.Envelope) (devicesec.Ciphertext, error) {
	return devicesec.FromProtoEnvelope(env)
}
