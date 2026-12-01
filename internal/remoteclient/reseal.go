package remoteclient

import (
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

// Reseal authorizes an existing request with the current content key. The
// original unpacked bytes, scope, ID and deadline are retained verbatim.
// Forward automatically reseals when its verified head has changed. The new
// envelope is not a fresh Seal: Forward conservatively retains unknown prior
// dispatch evidence unless the caller explicitly supplies NeverDispatched.
func (c *Client) Reseal(envelope *pb.Envelope) (*pb.Envelope, error) {
	wire, err := deviceauth.FromEnvelope(envelope)
	if err != nil {
		return nil, err
	}
	header, packed, err := c.endpoint.Open(wire, nil, false, uint64(time.Now().UnixMilli()))
	if err != nil {
		return nil, err
	}
	if header.Sender != c.DeviceID || header.Purpose != devicesec.Command {
		return nil, devicesec.ErrInvalid
	}
	plain, err := deviceauth.Unpack(header, packed)
	if err != nil {
		return nil, err
	}
	var cmd pb.Command
	prepare := c.endpoint.Prepare
	if proto.Unmarshal(plain, &cmd) == nil && devicesec.IsRawCommand(&cmd) {
		prepare = c.endpoint.PrepareUncompressed
	}
	header.Compression = 0
	sealed, err := prepare(header, nil, plain)
	if err != nil {
		return nil, err
	}
	return deviceauth.Envelope(sealed)
}
