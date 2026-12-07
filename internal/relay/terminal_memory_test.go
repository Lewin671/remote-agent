package relay_test

import (
	"bytes"
	"crypto/rand"
	"runtime"
	"testing"
	"time"

	"github.com/Lewin671/remote-agent/internal/relay"
)

func liveHeapAndGoroutines() (heapAlloc uint64, heapInuse uint64, goroutines int) {
	runtime.GC()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ms.HeapAlloc, ms.HeapInuse, runtime.NumGoroutine()
}

// TestTerminalHighFreqOutputMemoryConverges drives sustained high-frequency
// terminal output through a real daemon relay terminal stream and checks that
// live heap and goroutine count converge instead of growing with output volume.
func TestTerminalHighFreqOutputMemoryConverges(t *testing.T) {
	e := setup(t)
	const session = "term-mem-soak"
	e.backend.add(t, session)
	termHandle := newPhase3FakeTerminal()
	backend := &phase3TermBackend{fakeBackend: e.backend, term: termHandle}
	running := e.startRelayBackend(backend)
	e.online(t, true)
	s := e.session(t, session, 0)

	term, err := e.client.OpenTerminal(t.Context(), s)
	if err != nil {
		t.Fatalf("OpenTerminal: %v", err)
	}
	defer term.Close()
	if _, err := term.Read(t.Context()); err != nil {
		t.Fatalf("initial snapshot: %v", err)
	}

	// Incompressible 32 KiB chunks so sealed envelopes stay ~32 KiB even after DEFLATE.
	chunk := make([]byte, 32<<10)
	if _, err := rand.Read(chunk); err != nil {
		t.Fatal(err)
	}

	const (
		batches        = 4
		chunksPerBatch = 128 // 512 chunks total (~16 MiB incompressible output)
	)
	var afterWarmupHeap uint64
	var afterWarmupG int
	var lastHeap uint64
	var lastG int

	for batch := 1; batch <= batches; batch++ {
		doneRead := make(chan error, 1)
		go func() {
			var gotBytes int
			wantBytes := chunksPerBatch * len(chunk)
			for gotBytes < wantBytes {
				f, err := term.Read(t.Context())
				if err != nil {
					doneRead <- err
					return
				}
				if out := f.GetOutput(); len(out) > 0 {
					gotBytes += len(out)
				}
			}
			doneRead <- nil
		}()

		for i := range chunksPerBatch {
			buf := bytes.Clone(chunk)
			buf[0] = byte(batch)
			buf[1] = byte(i)
			select {
			case termHandle.outCh <- buf:
			case <-t.Context().Done():
				t.Fatal(t.Context().Err())
			}
		}

		select {
		case err := <-doneRead:
			if err != nil {
				t.Fatalf("batch %d read: %v", batch, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("batch %d timed out waiting for output", batch)
		}

		alloc, inuse, g := liveHeapAndGoroutines()
		t.Logf("batch %d (%d chunks): heapAlloc=%d KiB heapInuse=%d KiB goroutines=%d",
			batch, batch*chunksPerBatch, alloc>>10, inuse>>10, g)
		if batch == 1 {
			afterWarmupHeap = alloc
			afterWarmupG = g
		}
		lastHeap = alloc
		lastG = g
	}

	// Verify live heap after 4x output does not grow unboundedly beyond warmup.
	var growth uint64
	if lastHeap > afterWarmupHeap {
		growth = lastHeap - afterWarmupHeap
	}
	if growth > 8<<20 {
		t.Fatalf("heap grew by %d KiB from batch 1 (%d KiB) to batch %d (%d KiB)",
			growth>>10, afterWarmupHeap>>10, batches, lastHeap>>10)
	}
	if lastG > afterWarmupG+8 {
		t.Fatalf("goroutines grew from %d to %d", afterWarmupG, lastG)
	}

	// Close the stream and verify active stream slot is reclaimed and heap drops.
	term.Close()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if relay.TerminalRegistryActiveForTest(running) == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := relay.TerminalRegistryActiveForTest(running); got != 0 {
		t.Fatalf("expected 0 active streams after close, got %d", got)
	}
	afterClose, afterCloseInuse, afterCloseG := liveHeapAndGoroutines()
	t.Logf("after close: heapAlloc=%d KiB heapInuse=%d KiB goroutines=%d", afterClose>>10, afterCloseInuse>>10, afterCloseG)

	// Stop the first relay before setup(t) overwrites REMOTE_AGENT_HOME for e2;
	// otherwise e's background reconnect loop reads e2's account.json and hijacks
	// e2's machine connection mid-test.
	e.stopRelay()

	// Open, saturate replay buffer (2 MiB), and close 8 sequential streams.
	// Retired streams must not retain 8 * 2 MiB = 16 MiB of dead replay buffers.
	multiBackend := &multiTermBackend{fakeBackend: e.backend}
	e2 := setup(t)
	e2.backend.add(t, session)
	multiBackend.fakeBackend = e2.backend
	running2 := e2.startRelayBackend(multiBackend)
	e2.online(t, true)
	s2 := e2.session(t, session, 0)

	beforeCycles, _, beforeCyclesG := liveHeapAndGoroutines()
	for i := range 8 {
		trm, err := e2.client.OpenTerminal(t.Context(), s2)
		if err != nil {
			t.Fatalf("cycle %d OpenTerminal: %v", i, err)
		}
		if _, err := trm.Read(t.Context()); err != nil {
			t.Fatalf("cycle %d snapshot: %v", i, err)
		}
		multiBackend.mu.Lock()
		ft := multiBackend.terms[len(multiBackend.terms)-1]
		multiBackend.mu.Unlock()
		const cycleChunks = 96 // ~3 MiB > 2 MiB replay window
		done := make(chan error, 1)
		go func() {
			var got int
			for got < cycleChunks*len(chunk) {
				f, err := trm.Read(t.Context())
				if err != nil {
					done <- err
					return
				}
				got += len(f.GetOutput())
			}
			done <- nil
		}()
		for j := range cycleChunks {
			buf := bytes.Clone(chunk)
			buf[0] = byte(i)
			buf[1] = byte(j)
			ft.outCh <- buf
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("cycle %d read: %v", i, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("cycle %d timed out", i)
		}
		trm.Close()
		dl := time.Now().Add(3 * time.Second)
		for time.Now().Before(dl) {
			if relay.TerminalRegistryActiveForTest(running2) == 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if got := relay.TerminalRegistryActiveForTest(running2); got != 0 {
			t.Fatalf("cycle %d active=%d, want 0", i, got)
		}
	}
	afterCycles, afterCyclesInuse, afterCyclesG := liveHeapAndGoroutines()
	var cycleGrowth uint64
	if afterCycles > beforeCycles {
		cycleGrowth = afterCycles - beforeCycles
	}
	t.Logf("8 open/close cycles: before=%d KiB after=%d KiB inuse=%d KiB growth=%d KiB goroutines=%d->%d",
		beforeCycles>>10, afterCycles>>10, afterCyclesInuse>>10, cycleGrowth>>10, beforeCyclesG, afterCyclesG)
	if cycleGrowth > 6<<20 {
		t.Fatalf("8 closed terminal streams retained %d KiB (before=%d KiB after=%d KiB)",
			cycleGrowth>>10, beforeCycles>>10, afterCycles>>10)
	}
	if afterCyclesG > beforeCyclesG+8 {
		t.Fatalf("goroutines leaked across 8 cycles: %d -> %d", beforeCyclesG, afterCyclesG)
	}
}
