package blobtransfer

import (
	"bytes"
	"testing"
)

func TestPadAndUnpadSymmetry(t *testing.T) {
	const chunk = int32(16)

	// 1. 0-byte blob pads to 16 zero bytes and unpads back to 0 bytes.
	zeroPadded, ok := PadChunk(nil, chunk)
	if !ok || len(zeroPadded) != int(chunk) {
		t.Fatalf("PadChunk(nil, 16) = len %d, ok=%v", len(zeroPadded), ok)
	}
	sz0 := uint64(0)
	valid0, commit0, ok := UnpadAndValidateChunk(zeroPadded, &sz0, 0, chunk, 0)
	if !ok || len(valid0) != 0 || commit0 != 0 {
		t.Fatalf("UnpadAndValidateChunk(0-byte) = (len=%d, commit=%d, ok=%v)", len(valid0), commit0, ok)
	}
	zeroPadded[15] = 1
	if _, _, ok := UnpadAndValidateChunk(zeroPadded, &sz0, 0, chunk, 0); ok {
		t.Fatal("expected non-zero tail byte in 0-byte chunk to be rejected")
	}

	// 2. Partial tail pads trailing bytes with zero and rejects non-zero tail bytes.
	payload := []byte("hello")
	padded, ok := PadChunk(payload, chunk)
	if !ok || len(padded) != int(chunk) || !bytes.Equal(padded[:5], payload) {
		t.Fatalf("PadChunk(hello, 16) failed")
	}
	for i := 5; i < int(chunk); i++ {
		if padded[i] != 0 {
			t.Fatalf("expected zero padding at %d, got %d", i, padded[i])
		}
	}
	sz21 := uint64(21)
	validTail, commitTail, ok := UnpadAndValidateChunk(padded, &sz21, 21, chunk, 16)
	if !ok || !bytes.Equal(validTail, payload) || commitTail != 21 {
		t.Fatalf("UnpadAndValidateChunk(tail) = (%q, %d, %v)", validTail, commitTail, ok)
	}
	padded[5] = 0xff
	if _, _, ok := UnpadAndValidateChunk(padded, &sz21, 21, chunk, 16); ok {
		t.Fatal("expected non-zero padding byte at index 5 to be rejected")
	}

	// 3. Oversized realData or invalid chunkBytes rejected.
	if _, ok := PadChunk(make([]byte, 17), chunk); ok {
		t.Fatal("expected oversized realData rejected")
	}
	if _, ok := PadChunk(nil, 0); ok {
		t.Fatal("expected chunkBytes=0 rejected")
	}
}

func TestReconnectWindowLifecycle(t *testing.T) {
	var w ReconnectWindow
	if delay := w.Enter(1000, true); delay != ReconnectOnlineRetryDelayMs {
		t.Fatalf("online Enter delay = %d, want %d", delay, ReconnectOnlineRetryDelayMs)
	}
	if w.CanWakeOnOnline(1500) {
		t.Fatal("must wait for 1s online buffer before waking")
	}
	if !w.CanWakeOnOnline(2000) {
		t.Fatal("expected wake allowed after NotBeforeMs")
	}
	rem, ok := w.RemainingDelay(10_000)
	if !ok || rem != 21_000 {
		t.Fatalf("RemainingDelay(10000) = (%d, %v), want (21000, true)", rem, ok)
	}
	if _, ok := w.RemainingDelay(31_000); ok {
		t.Fatal("expected window expired at DeadlineMonoMs")
	}
	w.Clear()
	if w.Waiting || w.CanWakeOnOnline(2000) {
		t.Fatal("expected Clear to reset window")
	}
}
