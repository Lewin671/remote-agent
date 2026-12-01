package blobtransfer

import (
	"math"
	"strings"
)

const (
	// DefaultChunkBytes is the symmetric 768 KiB (786,432 B) constant block size
	// shared by WriteBlobChunk and ReadBlobChunk.
	DefaultChunkBytes int32 = 768 << 10
	// ReconnectWindowMs is the 30-second automatic reconnect wait window shared by
	// blob uploads and shared-file downloads.
	ReconnectWindowMs int64 = 30_000
	// ReconnectOnlineRetryDelayMs is the 1-second buffer before auto-retrying when
	// the peer computer already appears online.
	ReconnectOnlineRetryDelayMs int64 = 1_000
)

// EffectiveChunkBytes returns the negotiated blob_chunk_bytes or DefaultChunkBytes when unset.
func EffectiveChunkBytes(capChunkBytes uint32) int32 {
	if capChunkBytes > 0 && uint64(capChunkBytes) <= math.MaxInt32 {
		return int32(capChunkBytes)
	}
	return DefaultChunkBytes
}

// PadChunk allocates a constant-size chunkBytes slice containing realData followed
// by zero padding (including a full zero-filled block when len(realData) == 0).
func PadChunk(realData []byte, chunkBytes int32) ([]byte, bool) {
	if chunkBytes <= 0 || len(realData) > int(chunkBytes) {
		return nil, false
	}
	out := make([]byte, chunkBytes)
	copy(out, realData)
	return out, true
}

// UnpadAndValidateChunk verifies a constant-size zero-padded ReadBlobChunk payload:
//   - totalBytes must be present and equal expectedSize;
//   - len(padded) must strictly equal chunkBytes;
//   - offset must be aligned to chunkBytes and within range (0 for a 0-byte blob);
//   - trailing bytes past min(chunkBytes, expectedSize - offset) must all be zero.
//
// On success it returns the unpadded valid slice for this block and the new committed offset.
func UnpadAndValidateChunk(
	padded []byte,
	totalBytes *uint64,
	expectedSize int64,
	chunkBytes int32,
	offset int64,
) (validData []byte, committedOffset int64, ok bool) {
	if totalBytes == nil || expectedSize < 0 || chunkBytes <= 0 || offset < 0 {
		return nil, 0, false
	}
	if *totalBytes != uint64(expectedSize) {
		return nil, 0, false
	}
	if len(padded) != int(chunkBytes) {
		return nil, 0, false
	}
	step := int64(chunkBytes)
	if offset%step != 0 {
		return nil, 0, false
	}
	var validLen int64
	if expectedSize == 0 {
		if offset != 0 {
			return nil, 0, false
		}
		validLen = 0
	} else {
		if offset >= expectedSize {
			return nil, 0, false
		}
		validLen = expectedSize - offset
		if validLen > step {
			validLen = step
		}
	}
	for _, b := range padded[validLen:] {
		if b != 0 {
			return nil, 0, false
		}
	}
	return padded[:validLen], offset + validLen, true
}

// IsTransientDisconnectCode reports whether a non-daemon transport/sync error code
// represents a transient disconnect or timeout eligible for step retry or the 30s
// reconnect wait window.
func IsTransientDisconnectCode(code string) bool {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "unavailable",
		"network",
		"unknown",
		"unknown_outcome",
		"expired",
		"deadline_exceeded",
		"canceled",
		"unresolved_host":
		return true
	default:
		return false
	}
}

// ReconnectWindow manages the 30-second automatic reconnect wait window and 1-second
// online retry buffer shared by client blob uploads and shared-file downloads.
type ReconnectWindow struct {
	Waiting        bool
	DeadlineMonoMs int64
	NotBeforeMs    int64
}

// Enter starts a 30s reconnect window from nowMonoMs and returns the initial timer delay in ms.
func (w *ReconnectWindow) Enter(nowMonoMs int64, online bool) int64 {
	w.Waiting = true
	w.DeadlineMonoMs = nowMonoMs + ReconnectWindowMs
	if online {
		w.NotBeforeMs = nowMonoMs + ReconnectOnlineRetryDelayMs
		return ReconnectOnlineRetryDelayMs
	}
	w.NotBeforeMs = nowMonoMs
	return ReconnectWindowMs
}

// EnterOffline starts a 30s reconnect window when initially waiting for an offline machine.
func (w *ReconnectWindow) EnterOffline(nowMonoMs int64) int64 {
	return w.Enter(nowMonoMs, false)
}

// Clear resets the reconnect window state.
func (w *ReconnectWindow) Clear() {
	*w = ReconnectWindow{}
}

// CanWakeOnOnline reports whether an online peer can wake this waiting transfer at nowMonoMs.
func (w ReconnectWindow) CanWakeOnOnline(nowMonoMs int64) bool {
	return w.Waiting && nowMonoMs >= w.NotBeforeMs && nowMonoMs <= w.DeadlineMonoMs
}

// RemainingDelay returns (remainingMs, true) while the 30s window has not yet expired,
// or (0, false) once DeadlineMonoMs is reached.
func (w ReconnectWindow) RemainingDelay(nowMonoMs int64) (int64, bool) {
	if !w.Waiting || nowMonoMs >= w.DeadlineMonoMs {
		return 0, false
	}
	return w.DeadlineMonoMs - nowMonoMs, true
}
