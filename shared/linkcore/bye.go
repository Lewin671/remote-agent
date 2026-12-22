package linkcore

import "encoding/binary"

// ByeReason is why a client closes a direct path, sent to the computer in a
// bye frame. The numbers are on the wire: add at the end, never reuse.
type ByeReason uint8

const (
	ByeOther ByeReason = iota
	ByeBackground
	ByeNetworkChanged
	ByeDisabled
	ByeProofLapsed    // the security proof ran out before a sync renewed it
	ByeRejected       // a security sync ended this device's membership
	ByeHeadChanged    // the member list changed
	ByePeerRestarted  // the computer's process changed
	ByeProbeTimeout   // consecutive liveness probes went unanswered
	ByeRetired        // the round was replaced or had lost its other path
	ByeUnused         // a path that became ready after its round was replaced
	byeReasonsDefined // keep last
)

var byeWords = [byeReasonsDefined]string{
	"other", "background", "network_changed", "disabled", "proof_lapsed", "rejected",
	"head_changed", "peer_restarted", "probe_timeout", "retired", "unused",
}

// String is the fixed word for the log.
func (r ByeReason) String() string {
	if r < byeReasonsDefined {
		return byeWords[r]
	}
	return "unknown"
}

const byeKind = 2

// Bye is the last frame a client sends on the probe channel before it closes a
// path. It is best effort and for the computer's log only: nothing may be
// decided from it. The counters are the client's probe counters for the path,
// capped at 65535; LastEchoMs is 65535 if no echo ever came.
type Bye struct {
	Reason     ByeReason
	Echoed     uint16
	Late       uint16
	EchoMaxMs  uint16
	LastEchoMs uint16
}

// NewBye fills a Bye from a path's probe counters.
func NewBye(reason ByeReason, st ProbeStats, now int64) Bye {
	clip := func(v int64) uint16 { return uint16(max(0, min(v, 65535))) }
	b := Bye{Reason: reason, Echoed: clip(int64(st.Echoed)), Late: clip(int64(st.Late)), EchoMaxMs: clip(max(st.EchoMaxMs, st.LateMaxMs)), LastEchoMs: 65535}
	if st.HasLastEcho {
		b.LastEchoMs = clip(now - st.LastEchoAt)
	}
	return b
}

// Encode returns the probe-sized frame [2, reason, four big-endian uint16, zeros].
func (b Bye) Encode() []byte {
	raw := make([]byte, ProbeFrameBytes)
	raw[0], raw[1] = byeKind, byte(b.Reason)
	for i, v := range [4]uint16{b.Echoed, b.Late, b.EchoMaxMs, b.LastEchoMs} {
		binary.BigEndian.PutUint16(raw[2+2*i:], v)
	}
	return raw
}

// ParseBye reads a frame made by Encode.
func ParseBye(raw []byte) (Bye, bool) {
	if len(raw) != ProbeFrameBytes || raw[0] != byeKind {
		return Bye{}, false
	}
	n := func(i int) uint16 { return binary.BigEndian.Uint16(raw[2+2*i:]) }
	return Bye{ByeReason(raw[1]), n(0), n(1), n(2), n(3)}, true
}
