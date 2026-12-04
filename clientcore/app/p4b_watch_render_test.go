package app

import (
	"bytes"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

func TestUnifiedVisibleSessionStackAndConsumers(t *testing.T) {
	block := bytes.Repeat([]byte{0x42}, 64)
	h := newSFHarness(t, 64, &v1.SharedFile{
		FileId:    "f-uni",
		Name:      "report.pdf",
		SizeBytes: 64,
		Sha256:    sfTestHash(0xa1),
	})

	// Seed schedule state with an unread notified run belonging to h.sessionID.
	ss := ensureSchedState(h.core.m.state)
	h.core.m.schedActive = true
	snap := ensureSchedMachine(ss, h.machineID)
	snap.Tasks = []*schedule.Task{
		{
			ID: "task-1",
			Runs: []schedule.Run{
				{
					ID:        "run-1",
					SessionID: h.sessionID,
					Notified:  true,
				},
			},
		},
	}
	ss.Seen.LoadSeen(h.machineID, nil, true)
	ss.Seen.Observe(h.machineID, snap.Tasks, true)

	// Enter h.sessionID via unified SessionEvent.SetVisibleSession with owner o1:
	// must mark schedule run read AND arm shared-file auto-open eligibility.
	effEnter1 := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: h.sessionID, OwnerId: "o1"},
		}}},
	})
	if h.core.m.visibleSessionID != h.sessionID {
		t.Fatalf("visibleSessionID = %q, want %q", h.core.m.visibleSessionID, h.sessionID)
	}
	var savedSeen bool
	for _, ef := range effEnter1.GetEffects() {
		if sv := ef.GetStorage().GetScheduleSaveSeen(); sv != nil && sv.MachineId == h.machineID {
			savedSeen = true
		}
	}
	if !savedSeen {
		t.Fatalf("expected unified SetVisibleSession to mark schedule run read and emit ScheduleSaveSeenEffect")
	}

	// Start download with auto_open_if_staying=true while o1 holds h.sessionID.
	effStart := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_SharedFileStartDownload{
			SharedFileStartDownload: &corev1.SharedFileStartDownloadAction{
				SessionId:         h.sessionID,
				FileId:            "f-uni",
				AutoOpenIfStaying: true,
			},
		}}},
	})
	insp := findInspectDisk(effStart)
	if insp == nil {
		t.Fatalf("expected SharedFileInspectDiskEffect")
	}
	effInsp := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_SharedFileDiskInspected{
			SharedFileDiskInspected: &corev1.SharedFileDiskInspectedEvent{
				OpId:      insp.GetOpId(),
				SessionId: h.sessionID,
				FileId:    "f-uni",
				Known:     false,
			},
		}}},
	})
	dc, _ := findDispatchChunk(effInsp)
	if dc == nil {
		t.Fatalf("expected chunk dispatch")
	}

	// Push owner o2 for another session s-other -> visibleSession switches to s-other and revokes autoOpen on h.sessionID.
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: "s-other", OwnerId: "o2"},
		}}},
	})
	if h.core.m.visibleSessionID != "s-other" {
		t.Fatalf("visibleSessionID after o2 enter = %q, want s-other", h.core.m.visibleSessionID)
	}

	// Out-of-order leave(o1) must NOT clear s-other held by o2.
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: "", OwnerId: "o1"},
		}}},
	})
	if h.core.m.visibleSessionID != "s-other" {
		t.Fatalf("out-of-order leave(o1) clobbered o2: visibleSessionID = %q, want s-other", h.core.m.visibleSessionID)
	}

	// Idempotent second leave(o1) is a no-op.
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: "", OwnerId: "o1"},
		}}},
	})
	if h.core.m.visibleSessionID != "s-other" {
		t.Fatalf("idempotent leave(o1) changed visibleSessionID to %q", h.core.m.visibleSessionID)
	}

	// Returning o1 to h.sessionID and then leaving o1 restores stack top s-other.
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: h.sessionID, OwnerId: "o3"},
		}}},
	})
	if h.core.m.visibleSessionID != h.sessionID {
		t.Fatalf("expected o3 to push %q, got %q", h.sessionID, h.core.m.visibleSessionID)
	}
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: "", OwnerId: "o3"},
		}}},
	})
	if h.core.m.visibleSessionID != "s-other" {
		t.Fatalf("expected leaving o3 to restore s-other, got %q", h.core.m.visibleSessionID)
	}

	// Leaving o2 empties visibleSessionID.
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: "", OwnerId: "o2"},
		}}},
	})
	if h.core.m.visibleSessionID != "" {
		t.Fatalf("expected empty visibleSessionID after all owners left, got %q", h.core.m.visibleSessionID)
	}

	// Finish download: auto_open must be false because leaving revoked the ticket.
	effChunk := h.deliverChunkOK(dc, block, 64)
	wc := findWriteChunk(effChunk)
	effWrite := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_SharedFileWriteChunkResult{
			SharedFileWriteChunkResult: &corev1.SharedFileWriteChunkResultEvent{OpId: wc.GetOpId(), SessionId: h.sessionID, FileId: "f-uni", Ok: true},
		}}},
	})
	vc := findVerifyCommit(effWrite)
	effDone := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_SharedFileVerifyAndCommitResult{
			SharedFileVerifyAndCommitResult: &corev1.SharedFileVerifyAndCommitResultEvent{OpId: vc.GetOpId(), SessionId: h.sessionID, FileId: "f-uni", Ok: true},
		}}},
	})
	comp := findCompleted(effDone)
	if comp == nil || comp.AutoOpen {
		t.Fatalf("expected completed with auto_open=false after leaving session, got %+v", comp)
	}
}

func TestUnifiedVisibleSessionTransitionalCompatibility(t *testing.T) {
	c := New()
	// Legacy ScheduleSetVisibleSession updates unified visibleSessionID.
	c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleSetVisibleSession{
			ScheduleSetVisibleSession: &corev1.ScheduleStringAction{Value: "s-sched"},
		}}},
	})
	if c.m.visibleSessionID != "s-sched" {
		t.Fatalf("legacy ScheduleSetVisibleSession: visibleSessionID = %q, want s-sched", c.m.visibleSessionID)
	}
	// Legacy SharedFileSetVisibleSession updates the same unified visibleSessionID.
	c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_SharedFileSetVisibleSession{
			SharedFileSetVisibleSession: &corev1.SharedFileSetVisibleSessionAction{SessionId: "s-sf"},
		}}},
	})
	if c.m.visibleSessionID != "s-sf" {
		t.Fatalf("legacy SharedFileSetVisibleSession: visibleSessionID = %q, want s-sf", c.m.visibleSessionID)
	}
	// SessionWatch(false) clears unified visibleSessionID even before sharedFiles is initialized.
	c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-sf", Watched: false},
		}}},
	})
	if c.m.visibleSessionID != "" {
		t.Fatalf("SessionWatch(false) did not clear visibleSessionID: got %q", c.m.visibleSessionID)
	}
}

func countMachineStatusPolls(batch *corev1.EffectBatch, machineID string) (starts int, cancels int) {
	for _, eff := range batch.GetEffects() {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil && dc.MachineId == machineID {
			var cmd v1.Command
			if err := proto.Unmarshal(dc.CommandBytes, &cmd); err == nil && cmd.GetGetMachineStatus() != nil {
				starts++
			}
		}
		if sp := eff.GetTransport().GetScheduleMachinePoll(); sp != nil && sp.MachineId == machineID && sp.Cancel {
			cancels++
		}
	}
	return starts, cancels
}

func setupOnlineStatusMachines(t *testing.T, ids ...string) *Core {
	t.Helper()
	c := New()
	t.Cleanup(c.Close)
	var machines []*corev1.DemoMachine
	for _, id := range ids {
		machines = append(machines, testrelay.DemoMachine(id, true, 0, &v1.MachineMeta{
			Hostname:        "Host-" + id,
			ProtocolVersion: 18,
			Capabilities:    &v1.MachineCapabilities{MachineStatus: true},
		}))
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{
				RandomIds:  []string{"r1", "r2", "r3", "r4", "r5", "r6", "r7", "r8", "r9", "r10", "r11", "r12"},
				UnitFloats: []float64{0.5, 0.5, 0.5, 0.5},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1_000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: machines,
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "dev-1",
					AuthorityDeviceId: "dev-1",
					LeaseEndMs:        99_999_999,
					TrustedMachineIds: ids,
				},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1_010,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	return c
}

func dispatchWatch(c *Core, nowMs int64, watcherID, machineID string, visible bool, mode corev1.MachinePollMode) *corev1.EffectBatch {
	return c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusWatch{
			MachineStatusWatch: &corev1.MachineStatusWatchEvent{
				WatcherId: watcherID,
				MachineId: machineID,
				Visible:   visible,
				Mode:      mode,
			},
		}}},
	})
}

func TestMachineStatusWatchRefcountingAndModeMerge(t *testing.T) {
	c := setupOnlineStatusMachines(t, "m-1", "m-2")

	// 1. w1 starts OVERVIEW on m-1 -> starts polling in OVERVIEW.
	b := dispatchWatch(c, 2_000, "w1", "m-1", true, corev1.MachinePollMode_MACHINE_POLL_MODE_OVERVIEW)
	starts, _ := countMachineStatusPolls(b, "m-1")
	if starts != 1 {
		t.Fatalf("step 1: expected 1 poll start for m-1, got %d", starts)
	}
	if feed := c.m.settings.PollFeeds["m-1"]; feed == nil || !feed.Visible || feed.Mode != corev1.MachinePollMode_MACHINE_POLL_MODE_OVERVIEW {
		t.Fatalf("step 1: unexpected feed state %+v", feed)
	}

	// 2. w2 also starts OVERVIEW on m-1 -> effective mode unchanged, must NOT restart/cancel poll.
	b = dispatchWatch(c, 2_010, "w2", "m-1", true, corev1.MachinePollMode_MACHINE_POLL_MODE_OVERVIEW)
	starts, cancels := countMachineStatusPolls(b, "m-1")
	if starts != 0 || cancels != 0 {
		t.Fatalf("step 2: redundant OVERVIEW watcher must be a no-op, got starts=%d cancels=%d", starts, cancels)
	}

	// 3. w3 starts LIVE on m-1 -> upgrades OVERVIEW -> LIVE, restarts poll.
	b = dispatchWatch(c, 2_020, "w3", "m-1", true, corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE)
	starts, cancels = countMachineStatusPolls(b, "m-1")
	if starts != 1 || cancels != 1 {
		t.Fatalf("step 3: upgrade OVERVIEW->LIVE expected starts=1 cancels=1, got starts=%d cancels=%d", starts, cancels)
	}
	if feed := c.m.settings.PollFeeds["m-1"]; feed.Mode != corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE {
		t.Fatalf("step 3: expected LIVE mode, got %v", feed.Mode)
	}

	// 4. w1 stops -> effective mode stays LIVE (w3 still active), no restart.
	b = dispatchWatch(c, 2_030, "w1", "m-1", false, corev1.MachinePollMode_MACHINE_POLL_MODE_OFF)
	starts, cancels = countMachineStatusPolls(b, "m-1")
	if starts != 0 || cancels != 0 {
		t.Fatalf("step 4: dropping OVERVIEW while LIVE active must be a no-op, got starts=%d cancels=%d", starts, cancels)
	}

	// 5. Idempotent second stop for w1 -> no-op.
	b = dispatchWatch(c, 2_035, "w1", "m-1", false, corev1.MachinePollMode_MACHINE_POLL_MODE_OFF)
	starts, cancels = countMachineStatusPolls(b, "m-1")
	if starts != 0 || cancels != 0 {
		t.Fatalf("step 5: idempotent stop must be a no-op, got starts=%d cancels=%d", starts, cancels)
	}

	// 6. w3 (LIVE) stops while w2 (OVERVIEW) stays -> downgrades LIVE -> OVERVIEW.
	b = dispatchWatch(c, 2_040, "w3", "m-1", false, corev1.MachinePollMode_MACHINE_POLL_MODE_OFF)
	starts, cancels = countMachineStatusPolls(b, "m-1")
	if starts != 1 || cancels != 1 {
		t.Fatalf("step 6: downgrade LIVE->OVERVIEW expected starts=1 cancels=1, got starts=%d cancels=%d", starts, cancels)
	}
	if feed := c.m.settings.PollFeeds["m-1"]; !feed.Visible || feed.Mode != corev1.MachinePollMode_MACHINE_POLL_MODE_OVERVIEW {
		t.Fatalf("step 6: expected OVERVIEW after w3 left, got visible=%v mode=%v", feed.Visible, feed.Mode)
	}

	// 7. w2 moves from m-1 to m-2 (LIVE) -> m-1 turns OFF (cancel), m-2 turns LIVE (start).
	b = dispatchWatch(c, 2_050, "w2", "m-2", true, corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE)
	s1, c1 := countMachineStatusPolls(b, "m-1")
	s2, _ := countMachineStatusPolls(b, "m-2")
	if s1 != 0 || c1 != 1 {
		t.Fatalf("step 7: m-1 should stop polling (starts=0, cancels=1), got starts=%d cancels=%d", s1, c1)
	}
	if s2 != 1 {
		t.Fatalf("step 7: m-2 should start polling (starts=1), got starts=%d", s2)
	}
	if f1 := c.m.settings.PollFeeds["m-1"]; f1.Visible || f1.Mode != corev1.MachinePollMode_MACHINE_POLL_MODE_OFF {
		t.Fatalf("step 7: m-1 feed expected OFF, got %+v", f1)
	}
	if f2 := c.m.settings.PollFeeds["m-2"]; !f2.Visible || f2.Mode != corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE {
		t.Fatalf("step 7: m-2 feed expected LIVE, got %+v", f2)
	}

	// 8. Setting w2 mode=OFF removes watcher and stops m-2 polling.
	b = dispatchWatch(c, 2_060, "w2", "m-2", true, corev1.MachinePollMode_MACHINE_POLL_MODE_OFF)
	s2, c2 := countMachineStatusPolls(b, "m-2")
	if s2 != 0 || c2 != 1 {
		t.Fatalf("step 8: m-2 mode=OFF should cancel poll, got starts=%d cancels=%d", s2, c2)
	}
	if f2 := c.m.settings.PollFeeds["m-2"]; f2.Visible || f2.Mode != corev1.MachinePollMode_MACHINE_POLL_MODE_OFF {
		t.Fatalf("step 8: m-2 feed expected OFF, got %+v", f2)
	}
}

func TestMachineStatusWatchLegacyEmptyWatcherID(t *testing.T) {
	c := setupOnlineStatusMachines(t, "m-1")
	b := dispatchWatch(c, 2_000, "", "m-1", true, corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE)
	starts, _ := countMachineStatusPolls(b, "m-1")
	if starts != 1 {
		t.Fatalf("legacy watch expected 1 poll start, got %d", starts)
	}
	b = dispatchWatch(c, 2_010, "", "m-1", false, corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE)
	starts, cancels := countMachineStatusPolls(b, "m-1")
	if starts != 0 || cancels != 1 {
		t.Fatalf("legacy unwatch expected starts=0 cancels=1, got starts=%d cancels=%d", starts, cancels)
	}
}
