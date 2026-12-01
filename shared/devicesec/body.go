package devicesec

import (
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

// ValidateAndDecodeBody unpacks p per h.Compression, decodes the authenticated
// protobuf body (allowing forward-compatible additive fields on E2EE payloads),
// checks purpose-specific structural invariants and header bindings, and returns
// the decoded v1 protobuf message (or raw 32-byte seed for SessionKey).
//
//go:noinline
func ValidateAndDecodeBody(h Header, p []byte) (any, []byte, error) {
	plain, err := Unpack(h, p)
	if err != nil {
		return nil, nil, err
	}
	switch h.Purpose {
	case Event:
		var m v1.Event
		if proto.Unmarshal(plain, &m) != nil || m.SessionId != h.Session || m.Seq != h.Seq || m.Kind == nil {
			return nil, nil, ErrInvalid
		}
		return &m, plain, nil
	case SessionMeta:
		var m v1.Session
		if proto.Unmarshal(plain, &m) != nil || m.Id != h.Session {
			return nil, nil, ErrInvalid
		}
		return &m, plain, nil
	case SessionKey:
		if len(plain) != 32 {
			return nil, nil, ErrInvalid
		}
		return plain, plain, nil
	case MachineMeta:
		var m v1.MachineMeta
		if proto.Unmarshal(plain, &m) != nil {
			return nil, nil, ErrInvalid
		}
		return &m, plain, nil
	case Command:
		var m v1.Command
		if proto.Unmarshal(plain, &m) != nil {
			return nil, nil, ErrInvalid
		}
		if m.Kind == nil && (h.Request == "" || m.ProtocolVersion == 0 || len(m.ProtoReflect().GetUnknown()) == 0) {
			return nil, nil, ErrInvalid
		}
		if IsRawCommand(&m) && h.Compression != 0 {
			return nil, nil, ErrInvalid
		}
		return &m, plain, nil
	case Result:
		var m v1.CommandResult
		if proto.Unmarshal(plain, &m) != nil {
			return nil, nil, ErrInvalid
		}
		if IsRawResult(&m) && h.Compression != 0 {
			return nil, nil, ErrInvalid
		}
		return &m, plain, nil
	case TerminalInput, TerminalResize, TerminalHistory, TerminalOutput:
		var m v1.TerminalFrame
		if proto.Unmarshal(plain, &m) != nil {
			return nil, nil, ErrInvalid
		}
		switch h.Purpose {
		case TerminalInput:
			if _, ok := m.Kind.(*v1.TerminalFrame_Input); !ok {
				return nil, nil, ErrInvalid
			}
		case TerminalResize:
			if _, ok := m.Kind.(*v1.TerminalFrame_Resize); !ok {
				return nil, nil, ErrInvalid
			}
		case TerminalHistory:
			if _, ok := m.Kind.(*v1.TerminalFrame_HistoryRequest); !ok {
				return nil, nil, ErrInvalid
			}
		case TerminalOutput:
			switch m.Kind.(type) {
			case *v1.TerminalFrame_Snapshot, *v1.TerminalFrame_Output, *v1.TerminalFrame_HistoryPage, *v1.TerminalFrame_Closed:
			default:
				return nil, nil, ErrInvalid
			}
		}
		return &m, plain, nil
	case Notify:
		var m v1.NotifyContent
		if proto.Unmarshal(plain, &m) != nil {
			return nil, nil, ErrInvalid
		}
		if m.MachineId != h.Machine || m.SessionId != h.Session ||
			(m.Kind != v1.NotifyKind_NOTIFY_KIND_ATTENTION &&
				m.Kind != v1.NotifyKind_NOTIFY_KIND_TURN_ENDED &&
				m.Kind != v1.NotifyKind_NOTIFY_KIND_SCHEDULED &&
				m.Kind != v1.NotifyKind_NOTIFY_KIND_MACHINE_DISK) {
			return nil, nil, ErrInvalid
		}
		if m.Kind == v1.NotifyKind_NOTIFY_KIND_MACHINE_DISK {
			if h.Session != "" || m.DiskStatus == nil || m.MachineName == "" || m.Title != "" || m.Text != "" || m.Approval != nil {
				return nil, nil, ErrInvalid
			}
		} else if h.Session == "" {
			return nil, nil, ErrInvalid
		}
		return &m, plain, nil
	case Image:
		var m v1.ImagePayload
		if proto.Unmarshal(plain, &m) != nil {
			return nil, nil, ErrInvalid
		}
		return &m, plain, nil
	case Prefs:
		var m v1.ProjectPrefs
		if proto.Unmarshal(plain, &m) != nil || m.Schema != 1 {
			return nil, nil, ErrInvalid
		}
		return &m, plain, nil
	case DeviceMeta:
		var m v1.DeviceMeta
		if proto.Unmarshal(plain, &m) != nil {
			return nil, nil, ErrInvalid
		}
		return &m, plain, nil
	case SessionSnapshot:
		var m v1.SessionHistorySnapshot
		if proto.Unmarshal(plain, &m) != nil || m.ThroughSeq != h.Seq || h.Seq == 0 || h.Session == "" || h.Machine == "" {
			return nil, nil, ErrInvalid
		}
		return &m, plain, nil
	default:
		return nil, nil, ErrInvalid
	}
}

// ValidateBody binds the decrypted frame direction/type/object to the signed
// purpose. Ownership is checked by Header.Scope, independently of the relay.
func ValidateBody(h Header, p []byte) error {
	_, _, err := ValidateAndDecodeBody(h, p)
	return err
}

// ReadOnlyCommand reports whether packed plaintext carries a read-only command
// that can be retried without an acceptance log or stored results.
func ReadOnlyCommand(h Header, plain []byte) bool {
	p, err := Unpack(h, plain)
	if err != nil {
		return false
	}
	cmd := &v1.Command{}
	if proto.Unmarshal(p, cmd) != nil {
		return false
	}
	return IsReadOnlyCommand(cmd)
}

// IsReadOnlyCommand is the shared acceptance/result classification. Unknown
// command kinds are mutations, so future additions cannot bypass at-most-once.
func IsReadOnlyCommand(cmd *v1.Command) bool {
	if cmd == nil {
		return false
	}
	switch k := cmd.Kind.(type) {
	case *v1.Command_GetMachineStatus,
		*v1.Command_GetUsageStats,
		*v1.Command_GetSettings,
		*v1.Command_ListModels,
		*v1.Command_ListDirectories,
		*v1.Command_GetLiveSnapshot,
		*v1.Command_GetBlobWriteStatus,
		*v1.Command_ReadBlobChunk,
		*v1.Command_ProbeLatency:
		return true
	case *v1.Command_Schedule:
		return k.Schedule.GetOperation() == "list" || k.Schedule.GetOperation() == "get"
	}
	return false
}

// IsRawCommand reports whether a command carries constant-size zero-padded
// binary chunks and must be sealed uncompressed (Compression == 0).
func IsRawCommand(cmd *v1.Command) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd.Kind.(*v1.Command_WriteBlobChunk)
	return ok
}

// IsRawResult reports whether a command result carries constant-size
// zero-padded binary chunks and must be sealed uncompressed (Compression == 0).
func IsRawResult(res *v1.CommandResult) bool {
	if res == nil {
		return false
	}
	_, ok := res.Kind.(*v1.CommandResult_ReadBlobChunk)
	return ok
}
