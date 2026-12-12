package deviceauth

import (
	"bytes"
	"compress/flate"
	"sync"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
)

const maxPackBufferCapacity = 1 << 20

type packCompressor struct {
	out    bytes.Buffer
	writer *flate.Writer
}

var packPool sync.Pool

func (c *packCompressor) resetBuffer() {
	if c.out.Cap() > maxPackBufferCapacity {
		c.out = bytes.Buffer{}
	} else {
		c.out.Reset()
	}
}

// pack returns raw DEFLATE only when it reduces the payload size.
func pack(plain []byte) []byte {
	c, _ := packPool.Get().(*packCompressor)
	if c == nil {
		c = &packCompressor{}
		var err error
		c.writer, err = flate.NewWriter(&c.out, flate.DefaultCompression)
		if err != nil {
			return nil
		}
	}
	defer func() {
		c.resetBuffer()
		packPool.Put(c)
	}()
	c.writer.Reset(&c.out)
	if _, err := c.writer.Write(plain); err != nil {
		c.writer.Close()
		return nil
	}
	if err := c.writer.Close(); err != nil || c.out.Len() >= len(plain) {
		return nil
	}
	// The caller owns the bytes after this compressor goes back into the pool.
	return bytes.Clone(c.out.Bytes())
}

// Unpack has an independent expansion limit. Authority metadata verification
// uses the smaller mutable cap, not the bulk payload's allowance.
func Unpack(h devicesec.Header, p []byte) ([]byte, error) {
	return devicesec.Unpack(h, p)
}

// ValidateBody binds the decrypted frame direction/type/object to the signed
// purpose. Ownership is checked by Header.Scope, independently of the relay.
func ValidateBody(h devicesec.Header, p []byte) error {
	return devicesec.ValidateBody(h, p)
}

// validateAuthenticatedBody validates an already-unpacked authenticated body
// while still enforcing the wire compression prohibition on raw binary chunks.
func validateAuthenticatedBody(h devicesec.Header, plain []byte, wireCompression uint32) error {
	msg, _, err := devicesec.ValidateAndDecodeBody(h, plain)
	if err != nil {
		return err
	}
	if wireCompression != 0 {
		switch m := msg.(type) {
		case *pb.Command:
			if devicesec.IsRawCommand(m) {
				return devicesec.ErrInvalid
			}
		case *pb.CommandResult:
			if devicesec.IsRawResult(m) {
				return devicesec.ErrInvalid
			}
		}
	}
	return nil
}

// Read-only commands can be retried without an acceptance log or stored results.
// Everything else, including unknown future command types, stays at-most-once.
func ReadOnlyCommand(h devicesec.Header, plain []byte) bool {
	return devicesec.ReadOnlyCommand(h, plain)
}

// IsReadOnlyCommand is the shared acceptance/result classification. Unknown
// command kinds are mutations, so future additions cannot bypass at-most-once.
func IsReadOnlyCommand(cmd *pb.Command) bool {
	return devicesec.IsReadOnlyCommand(cmd)
}
