package transport

import (
	"github.com/Lewin671/remote-agent/shared/linkcore"
	"github.com/Lewin671/remote-agent/shared/peerwire"
)

// decodeControl handles an authenticated Class=2 control frame delivered by linkcore.Session.
func (c *Coordinator) decodeControl(now int64, r *coordRound, eff linkcore.HandleControl) (uint64, []byte) {
	o := eff.Frame
	switch o.Type {
	case 1: // Capabilities
		exp, err := peerwire.CapabilityExpiry(o, uint64(now))
		if err != nil {
			return 0, nil
		}
		parsed, ok := peerwire.ParseCapabilities(o.Payload)
		if !ok {
			return 0, nil
		}
		dlUntil := int64(0)
		if parsed.FileDownload {
			dlUntil = int64(exp)
		}
		c.handleEngine(now, Capabilities{
			Round:          r.id,
			Seq:            o.Context.Seq,
			DownloadUntil:  dlUntil,
			EventPush:      parsed.EventPush,
			Phase2Commands: parsed.Phase2Commands,
			Terminal:       parsed.TerminalDirect,
		})
		if parsed.TerminalDirect {
			c.attachDirectTerminalsForMachine(now, r.machine)
		}
		return 4, ackPayload(o)

	case 14: // CapabilitySnapshot
		exp, err := peerwire.CapabilityExpiry(o, uint64(now))
		if err != nil {
			return 0, nil
		}
		caps, ok := parseCapabilitySnapshotPayload(o.Payload)
		if !ok || caps == nil {
			return 0, nil
		}
		c.handleEngine(now, CapabilitySnapshot{
			Round:     r.id,
			Seq:       o.Context.Seq,
			Caps:      caps,
			ExpiresAt: int64(exp),
		})
		return 4, ackPayload(o)

	case linkcore.ControlAck, linkcore.ControlStreamFailed, linkcore.ControlClosePath, linkcore.ControlInputStatusReply, linkcore.ControlBarrierReply:
		return c.handleInboundTerminalControl(now, r, o)

	default:
		return 0, nil
	}
}

func ackPayload(o peerwire.Opened) []byte {
	return peerwire.AckPayload(o)
}

func encodeSubscription(sessionIDs []string) []byte {
	fields := make([]peerwire.Field, 0, len(sessionIDs))
	for _, sid := range sessionIDs {
		fields = append(fields, peerwire.B(1, []byte(sid)))
	}
	return peerwire.PB(fields...)
}

func (c *Coordinator) maybeSendClientCapabilities(now int64, r *coordRound) {
	if r == nil || r.ended || r.clientCapsSent || r.session == nil {
		return
	}
	r.wantClientCaps = true
	var capID [16]byte
	if _, err := c.randPool.Read(capID[:]); err != nil {
		c.maybeNeedEntropy(CoordEntropyRefillBytes)
		return
	}
	c.maybeLowWater()
	r.wantClientCaps = false
	r.clientCapsSent = true
	body := peerwire.CapabilitiesBody(capID, uint64(now+55_000))
	_ = c.stepSession(now, r, linkcore.QueueControl{Type: 1, Body: body})
}

// parseCapabilitySnapshotPayload extracts CapabilitySnapshot.capabilities (field 2).
func parseCapabilitySnapshotPayload(raw []byte) (*Caps, bool) {
	f, err := peerwire.ParseMessage(raw, "CapabilitySnapshot")
	if err != nil {
		return nil, false
	}
	capBytes, hasCap := f[2]
	if !hasCap || !capBytes.Bytes {
		return nil, false
	}
	caps := &Caps{}
	pos := 0
	sub := capBytes.B
	for pos < len(sub) {
		tag, n := readUvarint(sub[pos:])
		if n <= 0 {
			return nil, false
		}
		pos += n
		fieldNum := tag >> 3
		wire := tag & 7
		switch wire {
		case 0:
			v, m := readUvarint(sub[pos:])
			if m <= 0 {
				return nil, false
			}
			pos += m
			switch fieldNum {
			case 2:
				caps.ImageUpload = v != 0
			case 13:
				caps.FileUpload = v != 0
			case 23:
				caps.BlobChunkBytes = int64(uint32(v))
			}
		default:
			nSkip := skipWireField(sub[pos:], wire)
			if nSkip < 0 {
				return nil, false
			}
			pos += nSkip
		}
	}
	return caps, true
}

func readUvarint(b []byte) (uint64, int) {
	var x uint64
	var s uint
	for i := 0; i < len(b) && i < 10; i++ {
		c := b[i]
		if c < 0x80 {
			if i == 9 && c > 1 {
				return 0, 0
			}
			return x | uint64(c)<<s, i + 1
		}
		x |= uint64(c&0x7f) << s
		s += 7
	}
	return 0, 0
}

func skipWireField(b []byte, wire uint64) int {
	switch wire {
	case 0:
		_, n := readUvarint(b)
		if n <= 0 {
			return -1
		}
		return n
	case 1:
		if len(b) < 8 {
			return -1
		}
		return 8
	case 2:
		l, n := readUvarint(b)
		if n <= 0 || l > uint64(len(b)-n) {
			return -1
		}
		return n + int(l)
	case 5:
		if len(b) < 4 {
			return -1
		}
		return 4
	default:
		return -1
	}
}
