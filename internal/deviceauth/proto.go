package deviceauth

import (
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

// Projection is routing metadata only. The canonical Header is the AEAD AAD.
func Projection(h devicesec.Header) *pb.Header {
	return devicesec.Projection(h)
}

func Envelope(w devicesec.Wire) (*pb.Envelope, error) {
	return devicesec.ToProtoEnvelope(w)
}

func FromEnvelope(env *pb.Envelope) (devicesec.Wire, error) {
	return devicesec.FromProtoEnvelope(env)
}
