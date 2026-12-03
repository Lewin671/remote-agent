package linkcore

import (
	"runtime"
	"testing"
)

func liveHeapBytes() uint64 {
	runtime.GC()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ms.HeapAlloc
}

// TestTerminalReplayMemoryConverges verifies that sustained high-frequency output
// through RecordOutputReplay does not retain evicted RawEnvelope slices in the
// replay backing array, and that stopping/retiring streams releases replay buffers.
func TestTerminalReplayMemoryConverges(t *testing.T) {
	const (
		frameSize   = 32 << 10 // 32 KiB
		warmupCount = 200
		soakCount   = 4000 // ~128 MiB total output
	)
	base := uint64(1_700_000_000_000)

	s := NewTerminalStream("stream-mem-0000000000000001", "sess-mem", "peer-1", "inst-a", base)
	push := func(seq uint64) {
		raw := make([]byte, frameSize)
		raw[0] = byte(seq)
		raw[len(raw)-1] = byte(seq >> 8)
		s.RecordOutputReplay(base+seq*10, TermFrame{
			Seq:         seq,
			RawBytes:    len(raw),
			RawEnvelope: raw,
		})
	}

	for seq := uint64(1); seq <= warmupCount; seq++ {
		push(seq)
	}
	afterWarmup := liveHeapBytes()

	for seq := uint64(warmupCount + 1); seq <= warmupCount+soakCount; seq++ {
		push(seq)
	}
	afterSoak := liveHeapBytes()

	// Replay budget is 2 MiB; retained heap must stay bounded near that window
	// rather than retaining evicted backing-array slots across reslices.
	const maxReplayOverhead = (TermOutputReplayMaxBytes) + (2 << 20)
	var growth uint64
	if afterSoak > afterWarmup {
		growth = afterSoak - afterWarmup
	}
	t.Logf("single-stream replay: warmup=%d KiB soak=%d KiB growth=%d KiB replayLen=%d replayBytes=%d replayCap=%d",
		afterWarmup>>10, afterSoak>>10, growth>>10, s.ReplayLen(), s.ReplayBytes(), cap(s.replay))
	if cap(s.replay) > TermOutputReplayMaxFrames*2 {
		t.Fatalf("replay backing capacity grew unbounded: cap=%d len=%d", cap(s.replay), len(s.replay))
	}
	if growth > maxReplayOverhead {
		t.Fatalf("single-stream replay heap grew by %d KiB (warmup=%d KiB soak=%d KiB)", growth>>10, afterWarmup>>10, afterSoak>>10)
	}

	// Stopping and retiring 16 full streams must release their replay buffers
	// immediately instead of retaining 16 * 2 MiB = 32 MiB for 30s.
	reg := NewTerminalRegistry(TermMaxActiveStreams, TermMaxRetiredStreams)
	beforeRetire := liveHeapBytes()
	for i := range TermMaxRetiredStreams {
		id := "stream-retire-" + string(rune('a'+i))
		st := NewTerminalStream(id, "sess-mem", "peer-1", "inst-a", base)
		if err := reg.Add(st); err != nil {
			t.Fatal(err)
		}
		for seq := uint64(1); seq <= 64; seq++ {
			raw := make([]byte, frameSize)
			raw[0] = byte(seq)
			st.RecordOutputReplay(base+seq, TermFrame{
				Seq:         seq,
				RawBytes:    len(raw),
				RawEnvelope: raw,
			})
		}
		reg.ForceRetire(id, base+1000)
	}
	afterRetire := liveHeapBytes()
	var retireGrowth uint64
	if afterRetire > beforeRetire {
		retireGrowth = afterRetire - beforeRetire
	}
	t.Logf("retired-16-streams: before=%d KiB after=%d KiB growth=%d KiB retired=%d",
		beforeRetire>>10, afterRetire>>10, retireGrowth>>10, reg.RetiredCount())
	runtime.KeepAlive(reg)
	runtime.KeepAlive(s)
	if retireGrowth > 4<<20 {
		t.Fatalf("16 retired streams retained %d KiB (expected replay buffers to be cleared on Stop)", retireGrowth>>10)
	}
}
