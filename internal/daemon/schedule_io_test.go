package daemon

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestScheduleLoopSkipsFsyncOnCursorOnlyUpdatesAndFlushesLazily(t *testing.T) {
	t.Parallel()
	h := scheduleHarness(t)
	defer h.s.log.Close()

	task := startScheduledTurn(t, h)
	baseNow := time.Now().UTC()
	h.d.tickSchedules(baseNow)

	var dirSyncs atomic.Int64
	h.d.syncStateDir = func(dir string) error {
		dirSyncs.Add(1)
		return syncDir(dir)
	}
	h.d.schedulesMgr().SetCursorFlushInterval(20 * time.Second)

	before := readTask(t, h.d, task.ID)
	beforeRev := h.d.schedulesMgr().Revision()

	// Emit several non-semantic commentary events and tick repeatedly inside the flush window.
	for i := range 5 {
		if err := h.s.emit(&pb.Event{
			TurnId: "timed",
			Kind:   &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Phase: "commentary", Text: "still working"}},
		}); err != nil {
			t.Fatal(err)
		}
		h.d.tickSchedules(baseNow.Add(time.Duration(i+1) * time.Second))
	}

	if got := dirSyncs.Load(); got != 0 {
		t.Fatalf("cursor-only ticks caused %d fsyncs, want 0", got)
	}
	mid := readTask(t, h.d, task.ID)
	if mid.Active.AfterSeq <= before.Active.AfterSeq {
		t.Fatalf("expected in-memory cursor to advance: before=%d after=%d", before.Active.AfterSeq, mid.Active.AfterSeq)
	}
	if !h.d.schedulesMgr().CursorDirty() {
		t.Fatal("expected scheduleCursorDirty=true after cursor-only advances")
	}

	// Once the cursor flush interval elapses, a single flush persists schedules.json without bumping revision.
	h.d.tickSchedules(baseNow.Add(22 * time.Second))
	if got := dirSyncs.Load(); got != 1 {
		t.Fatalf("expected 1 lazy cursor flush fsync after interval, got %d", got)
	}
	if h.d.schedulesMgr().CursorDirty() {
		t.Fatal("expected scheduleCursorDirty=false after flush")
	}
	if h.d.schedulesMgr().Revision() != beforeRev {
		t.Fatalf("cursor flush bumped scheduleRevision: got %d want %d", h.d.schedulesMgr().Revision(), beforeRev)
	}
	if err := h.d.loadSchedules(); err != nil {
		t.Fatal(err)
	}
	reloaded := readTask(t, h.d, task.ID)
	if reloaded.Active.AfterSeq != mid.Active.AfterSeq {
		t.Fatalf("cursor not durable after lazy flush: got %d want %d", reloaded.Active.AfterSeq, mid.Active.AfterSeq)
	}

	// Emit another cursor-only event and verify scheduleLoop shutdown flushes it.
	dirSyncs.Store(0)
	if err := h.s.emit(&pb.Event{
		TurnId: "timed",
		Kind:   &pb.Event_AgentMessage{AgentMessage: &pb.AgentMessage{Phase: "commentary", Text: "before shutdown"}},
	}); err != nil {
		t.Fatal(err)
	}
	h.d.tickSchedules(baseNow.Add(23 * time.Second))
	if got := dirSyncs.Load(); got != 0 {
		t.Fatalf("expected no immediate fsync before shutdown, got %d", got)
	}
	wantSeq := readTask(t, h.d, task.ID).Active.AfterSeq

	stop := h.d.startScheduleLoop(context.Background())
	stop()

	if got := dirSyncs.Load(); got != 1 {
		t.Fatalf("expected shutdown to flush dirty cursor once, got syncs=%d", got)
	}
	if err := h.d.loadSchedules(); err != nil {
		t.Fatal(err)
	}
	if gotSeq := readTask(t, h.d, task.ID).Active.AfterSeq; gotSeq != wantSeq {
		t.Fatalf("cursor not durable after shutdown flush: got %d want %d", gotSeq, wantSeq)
	}

	// Semantic update (notification) must persist immediately.
	dirSyncs.Store(0)
	if err := notifyTest(t, h, "milestone reached"); err != nil {
		t.Fatal(err)
	}
	h.d.tickSchedules(baseNow.Add(24 * time.Second))
	if got := dirSyncs.Load(); got != 1 {
		t.Fatalf("expected immediate fsync on semantic update, got syncs=%d", got)
	}
	if h.d.schedulesMgr().Revision() <= beforeRev {
		t.Fatal("expected semantic update to advance scheduleRevision")
	}
}

func TestScheduleLoopBatchesMultipleTaskSavesPerTick(t *testing.T) {
	t.Parallel()
	h := scheduleHarness(t)
	defer h.s.log.Close()

	now := time.Now().UTC()
	past := now.Add(-time.Second).Format(time.RFC3339)
	for i := range 3 {
		raw := `{"title":"batch-` + string(rune('a'+i)) + `","message":"run","trigger":{"type":"at","at":"` + past + `"},"target":{"type":"resume_session","session":"` + h.s.meta.ID + `"}}`
		if _, err := h.d.scheduleCommand(&pb.ScheduleRequest{Operation: "create", SessionId: h.s.meta.ID, SpecJson: []byte(raw)}, originLocal); err != nil {
			t.Fatal(err)
		}
	}

	var dirSyncs atomic.Int64
	h.d.syncStateDir = func(dir string) error {
		dirSyncs.Add(1)
		return syncDir(dir)
	}

	dispatches := h.d.prepareScheduledDispatches(now)
	if len(dispatches) != 3 {
		t.Fatalf("expected 3 dispatches, got %d", len(dispatches))
	}
	if got := dirSyncs.Load(); got != 1 {
		t.Fatalf("expected 1 batched fsync for 3 task dispatches in one tick, got %d", got)
	}
	if _, err := os.Stat(filepath.Join(h.d.dir, "schedules.json")); err != nil {
		t.Fatalf("schedules.json missing: %v", err)
	}
}
