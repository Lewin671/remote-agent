package relay

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/e2e"
)

type directIdleBackend struct {
	Backend
	dir       string
	metaCalls atomic.Int64
}

func (b *directIdleBackend) SessionDir(string) string { return b.dir }
func (b *directIdleBackend) MachineMeta() *pb.MachineMeta {
	b.metaCalls.Add(1)
	return &pb.MachineMeta{
		Capabilities: &pb.MachineCapabilities{},
	}
}

func TestDirectManagerIdleMaintenanceAndCapabilityLoop(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		backend := &directIdleBackend{dir: dir}
		r := New(backend)
		ep := &endpoint{r: r}
		d := &dispatcher{endpoint: ep}
		m := &directManager{
			d:         d,
			ctx:       ctx,
			cancel:    cancel,
			sessions:  map[string]*directPeer{},
			active:    map[string]*directPeer{},
			tailers:   map[string]*directTailer{},
			queued:    map[string]*directedUsage{},
			maintWake: make(chan struct{}, 1),
			capWake:   make(chan struct{}, 1),
			keyCache:  map[string]cachedSessionKey{},
		}
		m.workers.Go(m.maintenance)
		m.workers.Go(m.capabilityLoop)
		defer func() {
			cancel()
			m.workers.Wait()
		}()

		// Let the initial 25ms maintenance tick complete and enter idle backoff (1s).
		time.Sleep(directMaintActiveInterval)
		synctest.Wait()
		ticksAfterWarmup := m.maintTicks.Load()
		if ticksAfterWarmup != 1 {
			t.Fatalf("expected 1 warmup maintenance tick, got %d", ticksAfterWarmup)
		}

		// Stay idle for 250ms: at 40Hz this would be 10 ticks; with 1s idle backoff it must be 0.
		time.Sleep(250 * time.Millisecond)
		synctest.Wait()
		if idleDelta := m.maintTicks.Load() - ticksAfterWarmup; idleDelta != 0 {
			t.Fatalf("idle maintenance spun %d times in 250ms (expected 0)", idleDelta)
		}
		if calls := backend.metaCalls.Load(); calls != 0 {
			t.Fatalf("idle capabilityLoop called MachineMeta %d times with 0 peers, want 0", calls)
		}

		// Wake maintenance via maintWake and verify prompt wakeup without waiting 1s.
		beforeWake := m.maintTicks.Load()
		notify(m.maintWake)
		synctest.Wait()
		if m.maintTicks.Load() != beforeWake+1 {
			t.Fatalf("maintenance did not wake promptly on maintWake: got %d, want %d", m.maintTicks.Load(), beforeWake+1)
		}

		// Adding an active peer and signalling capWake must fetch capabilities promptly.
		m.mu.Lock()
		m.active["peer-1"] = &directPeer{}
		m.mu.Unlock()
		notify(m.capWake)
		synctest.Wait()
		if backend.metaCalls.Load() == 0 {
			t.Fatal("capabilityLoop did not refresh capabilities when an active peer connected")
		}
	})
}

func TestDirectManagerReadSessionKeyCachesAndReloadsOnChange(t *testing.T) {
	dir := t.TempDir()
	backend := &directIdleBackend{dir: dir}
	r := New(backend)
	ep := &endpoint{r: r}
	m := &directManager{
		d:        &dispatcher{endpoint: ep},
		keyCache: map[string]cachedSessionKey{},
	}

	keyPath := filepath.Join(dir, "relay.key")
	key1 := bytes.Repeat([]byte{0x11}, e2e.KeySize)
	if err := os.WriteFile(keyPath, key1, 0o600); err != nil {
		t.Fatal(err)
	}

	for range 10 {
		got, ok := m.readSessionKey("sess-1")
		if !ok || !bytes.Equal(got, key1) {
			t.Fatalf("readSessionKey got ok=%v len=%d", ok, len(got))
		}
	}
	if reads := m.keyReads.Load(); reads != 1 {
		t.Fatalf("expected 1 disk read across 10 cached calls, got %d", reads)
	}

	// Atomic replacement with a new key (different inode even within the same mtime tick) must reload.
	key2 := bytes.Repeat([]byte{0x22}, e2e.KeySize)
	tmpPath := keyPath + ".tmp"
	if err := os.WriteFile(tmpPath, key2, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmpPath, keyPath); err != nil {
		t.Fatal(err)
	}

	got, ok := m.readSessionKey("sess-1")
	if !ok || !bytes.Equal(got, key2) {
		t.Fatalf("expected reloaded key2 after atomic replace, ok=%v", ok)
	}
	if reads := m.keyReads.Load(); reads != 2 {
		t.Fatalf("expected 2 total disk reads after replacement, got %d", reads)
	}

	// Removing the key file must invalidate cache and return ok=false.
	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.readSessionKey("sess-1"); ok {
		t.Fatal("expected ok=false after relay.key removal")
	}
}
