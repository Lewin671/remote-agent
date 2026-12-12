package peerwire

// CapabilityExpiry applies to authenticated capability bodies only. Their
// lifetime is bounded by the signed issue time, not the receiver's clock skew.
func CapabilityExpiry(o Opened, now uint64) (uint64, error) {
	name, field := "Capabilities", uint64(4)
	if o.Type == 14 {
		name, field = "CapabilitySnapshot", 3
	} else if o.Type != 1 {
		return 0, ErrPacket
	}
	if o.Context.Class != 2 {
		return 0, ErrPacket
	}
	if _, err := KnownPayload(2, o.Type, o.Payload); err != nil {
		return 0, err
	}
	f, err := ParseMessage(o.Payload, name)
	if err != nil {
		return 0, err
	}
	expires := f[field].U
	if expires <= now || expires <= o.Context.Issued || expires-o.Context.Issued > 60000 {
		return 0, ErrPacket
	}
	return expires, nil
}

// ParsedCapabilities summarizes negotiated Phase 2/3 feature flags decoded from
// a Control 1 Capabilities payload.
type ParsedCapabilities struct {
	FileDownload   bool
	EventPush      bool
	Phase2Commands bool
	TerminalDirect bool
}

const phase3TerminalControlMask uint32 = (1 << 2) | (1 << 3) | (1 << 5) | (1 << 6) | (1 << 7) | (1 << 8) | (1 << 11) | (1 << 12)

// CapabilitiesBody encodes the standard Control 1 Capabilities advertisement
// declaring Phase 2/3 continuity controls, event push, and direct file transfer.
func CapabilitiesBody(capID [16]byte, expiresAtMs uint64) []byte {
	return PB(
		B(1, capID[:]),
		U(2, 1), U(2, 2), U(2, 3), U(2, 4), U(2, 5),
		U(2, 6), U(2, 7), U(2, 8), U(2, 9), U(2, 10),
		U(2, 11), U(2, 12), U(2, 13), U(2, 14), U(2, 15),
		U(3, 1), U(3, 2), U(3, 3), U(3, 4), U(3, 5),
		U(3, 6), U(3, 7), U(3, 8), U(3, 9),
		U(4, expiresAtMs),
		U(5, 1),
		U(6, 1<<20),
	)
}

// ParseCapabilities extracts field 5 (file_download) and whether field 2
// (control_types, packed or unpacked) contains 15 (event push) and Phase 2/3
// continuity controls (2, 3, 5, 6, 7, 8, 11, 12).
func ParseCapabilities(raw []byte) (ParsedCapabilities, bool) {
	var out ParsedCapabilities
	var termMask uint32
	noteControl := func(v uint64) {
		switch v {
		case 15:
			out.EventPush = true
		case 2, 3, 5, 6, 7, 8, 11, 12:
			termMask |= 1 << v
		}
	}
	pos := 0
	for pos < len(raw) {
		tag, n := uvarint(raw[pos:])
		if n <= 0 {
			return ParsedCapabilities{}, false
		}
		pos += n
		fieldNum := tag >> 3
		wire := tag & 7
		switch wire {
		case 0:
			v, m := uvarint(raw[pos:])
			if m <= 0 {
				return ParsedCapabilities{}, false
			}
			pos += m
			switch fieldNum {
			case 2:
				noteControl(v)
			case 5:
				out.FileDownload = v != 0
			}
		case 1:
			if len(raw)-pos < 8 {
				return ParsedCapabilities{}, false
			}
			pos += 8
		case 2:
			size, m := uvarint(raw[pos:])
			if m <= 0 || size > uint64(len(raw)-pos-m) {
				return ParsedCapabilities{}, false
			}
			pos += m
			sub := raw[pos : pos+int(size)]
			pos += int(size)
			if fieldNum == 2 {
				for sp := 0; sp < len(sub); {
					v, k := uvarint(sub[sp:])
					if k <= 0 {
						return ParsedCapabilities{}, false
					}
					sp += k
					noteControl(v)
				}
			}
		case 5:
			if len(raw)-pos < 4 {
				return ParsedCapabilities{}, false
			}
			pos += 4
		default:
			return ParsedCapabilities{}, false
		}
	}
	hasTerm := (termMask & phase3TerminalControlMask) == phase3TerminalControlMask
	out.Phase2Commands = hasTerm
	out.TerminalDirect = hasTerm
	return out, true
}
