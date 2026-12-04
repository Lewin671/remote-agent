package app

import (
	"bytes"
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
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
	// Leave schedActive=false so we verify the owner-based SetVisibleSession path activates it.
	ss := ensureSchedState(h.core.m.state)
	if h.core.m.schedActive {
		t.Fatal("expected schedActive=false before SetVisibleSession")
	}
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
	// must activate schedules, mark schedule run read, AND arm shared-file auto-open eligibility.
	effEnter1 := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: h.sessionID, OwnerId: "o1"},
		}}},
	})
	if !h.core.m.schedActive {
		t.Fatal("expected owner-path SetVisibleSession with non-empty session_id to activate schedActive")
	}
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
	// Legacy ScheduleSetVisibleSession uses its own internal owner on the stack.
	c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleSetVisibleSession{
			ScheduleSetVisibleSession: &corev1.ScheduleStringAction{Value: "s-sched"},
		}}},
	})
	if c.m.visibleSessionID != "s-sched" {
		t.Fatalf("legacy ScheduleSetVisibleSession: visibleSessionID = %q, want s-sched", c.m.visibleSessionID)
	}
	// Legacy SharedFileSetVisibleSession uses a distinct internal owner on the stack.
	c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_SharedFileSetVisibleSession{
			SharedFileSetVisibleSession: &corev1.SharedFileSetVisibleSessionAction{SessionId: "s-sf"},
		}}},
	})
	if c.m.visibleSessionID != "s-sf" {
		t.Fatalf("legacy SharedFileSetVisibleSession: visibleSessionID = %q, want s-sf", c.m.visibleSessionID)
	}
	// Out-of-order legacy ScheduleSetVisibleSession("") must NOT clobber legacy:shared-file.
	c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleSetVisibleSession{
			ScheduleSetVisibleSession: &corev1.ScheduleStringAction{Value: ""},
		}}},
	})
	if c.m.visibleSessionID != "s-sf" {
		t.Fatalf("legacy ScheduleSetVisibleSession(\"\") clobbered shared-file visible session: got %q, want s-sf", c.m.visibleSessionID)
	}
	// SessionWatch(false) clears matching entries on the stack even before sharedFiles is initialized.
	c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-sf", Watched: false},
		}}},
	})
	if c.m.visibleSessionID != "" {
		t.Fatalf("SessionWatch(false) did not clear visibleSessionID: got %q", c.m.visibleSessionID)
	}
}

func TestLegacyScheduleClearPreservesSharedFileVisibleSessionAndAutoOpen(t *testing.T) {
	block := bytes.Repeat([]byte{0x55}, 64)
	h := newSFHarness(t, 64, &v1.SharedFile{
		FileId:    "f-legacy-iso",
		Name:      "notes.pdf",
		SizeBytes: 64,
		Sha256:    sfTestHash(0xb2),
	})

	// Both legacy events report h.sessionID (Android dual-source transitional behavior).
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_SharedFileSetVisibleSession{
			SharedFileSetVisibleSession: &corev1.SharedFileSetVisibleSessionAction{SessionId: h.sessionID},
		}}},
	})
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleSetVisibleSession{
			ScheduleSetVisibleSession: &corev1.ScheduleStringAction{Value: h.sessionID},
		}}},
	})

	effStart := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_SharedFileStartDownload{
			SharedFileStartDownload: &corev1.SharedFileStartDownloadAction{
				SessionId:         h.sessionID,
				FileId:            "f-legacy-iso",
				AutoOpenIfStaying: true,
			},
		}}},
	})
	insp := findInspectDisk(effStart)
	effInsp := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_SharedFileDiskInspected{
			SharedFileDiskInspected: &corev1.SharedFileDiskInspectedEvent{
				OpId:      insp.GetOpId(),
				SessionId: h.sessionID,
				FileId:    "f-legacy-iso",
				Known:     false,
			},
		}}},
	})
	dc, _ := findDispatchChunk(effInsp)

	// Clearing legacy:schedule alone must NOT clear shared-file's visibleSessionID or revoke autoOpen.
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleSetVisibleSession{
			ScheduleSetVisibleSession: &corev1.ScheduleStringAction{Value: ""},
		}}},
	})
	if h.core.m.visibleSessionID != h.sessionID {
		t.Fatalf("clearing legacy schedule cleared visibleSessionID: got %q, want %q", h.core.m.visibleSessionID, h.sessionID)
	}

	effChunk := h.deliverChunkOK(dc, block, 64)
	wc := findWriteChunk(effChunk)
	effWrite := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_SharedFileWriteChunkResult{
			SharedFileWriteChunkResult: &corev1.SharedFileWriteChunkResultEvent{OpId: wc.GetOpId(), SessionId: h.sessionID, FileId: "f-legacy-iso", Ok: true},
		}}},
	})
	vc := findVerifyCommit(effWrite)
	effDone := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_SharedFileVerifyAndCommitResult{
			SharedFileVerifyAndCommitResult: &corev1.SharedFileVerifyAndCommitResultEvent{OpId: vc.GetOpId(), SessionId: h.sessionID, FileId: "f-legacy-iso", Ok: true},
		}}},
	})
	comp := findCompleted(effDone)
	if comp == nil || !comp.AutoOpen {
		t.Fatalf("expected auto_open=true when only legacy schedule cleared while legacy shared-file stayed visible, got %+v", comp)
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

func collectRenderTargets(batch *corev1.EffectBatch) []corev1.ScreenTarget {
	var out []corev1.ScreenTarget
	for _, eff := range batch.GetEffects() {
		if r := eff.GetLifecycle().GetRender(); r != nil {
			out = append(out, r.GetScreens()...)
		}
	}
	return out
}

func assertRenderTargets(t *testing.T, label string, batch *corev1.EffectBatch, want []corev1.ScreenTarget, forbid []corev1.ScreenTarget) {
	t.Helper()
	got := collectRenderTargets(batch)
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("%s: missing expected render target %v (got %v)", label, w, got)
		}
	}
	for _, f := range forbid {
		if slices.Contains(got, f) {
			t.Errorf("%s: unexpected forbidden render target %v (got %v)", label, f, got)
		}
	}
}

func TestCrossScreenRenderPropagationMatrix(t *testing.T) {
	nowMs := int64(1_791_078_060_000)
	fx := testrelay.New(t, nowMs)
	c := New()
	defer c.Close()

	// Do NOT dispatch any SettingsEvent, UsageScreenOpen, or SessionWatch before testing:
	// cross-screen propagation must work even when no settings/usage/session event was sent yet.
	fx.Bootstrap(func(ev *corev1.Event) []*corev1.Effect { return c.Dispatch(ev).GetEffects() }, nowMs)
	c.m.sync.SecurityEngine().SetAuthToken("tok-matrix", nowMs+7*86_400_000)
	startBatch := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 10,
		MonoMs: 1_010,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	legID := testrelay.FindOpenStreamLeg(startBatch.Effects)
	readyBatch := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 20,
		MonoMs: 1_020,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: nowMs + 20},
		}}},
	})
	var livenessTimer uint64
	for _, eff := range readyBatch.Effects {
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == corev1.TimerKind_TIMER_KIND_LIVENESS {
			livenessTimer = st.TimerId
		}
	}
	ops := testrelay.MustFindRefreshOps(t, readyBatch.Effects)

	allSettingsTargets := []corev1.ScreenTarget{
		corev1.ScreenTarget_SCREEN_TARGET_SETTINGS,
		corev1.ScreenTarget_SCREEN_TARGET_MACHINE_STATUS,
		corev1.ScreenTarget_SCREEN_TARGET_MACHINE_SETTINGS,
		corev1.ScreenTarget_SCREEN_TARGET_QUOTA,
		corev1.ScreenTarget_SCREEN_TARGET_DEVICES,
		corev1.ScreenTarget_SCREEN_TARGET_CLIENT_DETAIL,
		corev1.ScreenTarget_SCREEN_TARGET_USAGE,
		corev1.ScreenTarget_SCREEN_TARGET_DIRECT_DIAGNOSTICS,
	}

	// 1. Initial directory refresh (machines + sessions + devices) before any SessionWatch / SettingsEvent:
	// must render HOME, PROJECT, NEW_SESSION, SESSION, and all 8 settings/usage/diagnostics targets.
	dirBatch := deliverAppRefresh(c, nowMs+30, ops,
		[]*v1.Machine{
			fx.MachineWire(fx.M1, true, 0, &v1.MachineMeta{
				Hostname:        "Mac1",
				ProtocolVersion: 18,
				Agents:          []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CODEX}},
			}),
		},
		[]*v1.RemoteSession{
			fx.SessionWire("s1", fx.M1, 1, 0, 0, &v1.Session{Id: "s1", Cwd: "/repo", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING}, nil),
		},
		nil,
		nil,
	)
	assertRenderTargets(t, "DirectoryRefresh(machines+sessions)", dirBatch,
		append([]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_HOME,
			corev1.ScreenTarget_SCREEN_TARGET_PROJECT,
			corev1.ScreenTarget_SCREEN_TARGET_NEW_SESSION,
			corev1.ScreenTarget_SCREEN_TARGET_SESSION,
		}, allSettingsTargets...),
		nil,
	)

	// 2. Pure Home UI (HomeSetFilter): ONLY HOME; must NOT fan out to SESSION, CONNECTION, or any SETTINGS target.
	bHomeFilter := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 40,
		MonoMs: 1_040,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeSetFilter{
			HomeSetFilter: &corev1.HomeSetFilterAction{Query: "fix"},
		}}},
	})
	assertRenderTargets(t, "HomeSetFilter", bHomeFilter,
		[]corev1.ScreenTarget{corev1.ScreenTarget_SCREEN_TARGET_HOME},
		append([]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_PROJECT,
			corev1.ScreenTarget_SCREEN_TARGET_NEW_SESSION,
			corev1.ScreenTarget_SCREEN_TARGET_SESSION,
			corev1.ScreenTarget_SCREEN_TARGET_CONNECTION,
		}, allSettingsTargets...),
	)

	// 3. Pure Project UI (ProjectSetSearch): ONLY PROJECT.
	bProjSearch := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 45,
		MonoMs: 1_045,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectSetSearch{
			ProjectSetSearch: &corev1.ProjectSetSearchAction{Query: "repo"},
		}}},
	})
	assertRenderTargets(t, "ProjectSetSearch", bProjSearch,
		[]corev1.ScreenTarget{corev1.ScreenTarget_SCREEN_TARGET_PROJECT},
		append([]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_HOME,
			corev1.ScreenTarget_SCREEN_TARGET_NEW_SESSION,
			corev1.ScreenTarget_SCREEN_TARGET_SESSION,
			corev1.ScreenTarget_SCREEN_TARGET_CONNECTION,
		}, allSettingsTargets...),
	)

	// 4. Calendar update (ClockUpdated): every time-dependent screen (HOME, PROJECT, SESSION,
	// all 8 settings/usage/diagnostics targets that read Cal/NowMs); must NOT dirty CONNECTION or NEW_SESSION.
	bCal := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 50,
		MonoMs: 1_050,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
			ClockUpdated: &corev1.LocalCalendar{NowMs: nowMs + 50},
		}}},
	})
	assertRenderTargets(t, "ClockUpdated", bCal,
		append([]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_HOME,
			corev1.ScreenTarget_SCREEN_TARGET_PROJECT,
			corev1.ScreenTarget_SCREEN_TARGET_SESSION,
		}, allSettingsTargets...),
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_CONNECTION,
			corev1.ScreenTarget_SCREEN_TARGET_NEW_SESSION,
		},
	)

	// 5. UsageCacheLoaded (before UsageScreenOpen or SettingsEvent): USAGE, MACHINE_STATUS, MACHINE_SETTINGS, SESSION.
	rawUsage, err := proto.Marshal(&v1.UsageStatsResponse{
		Preset:        v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
		GeneratedAtMs: nowMs + 60,
	})
	if err != nil {
		t.Fatalf("marshal usage: %v", err)
	}
	bUsage := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 60,
		MonoMs: 1_060,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UsageCacheLoaded{
			UsageCacheLoaded: &corev1.UsageCacheLoadedEvent{
				MachineId:   fx.M1,
				Preset:      v1.UsageRangePreset_USAGE_RANGE_PRESET_SEVEN_DAYS,
				RawSnapshot: rawUsage,
			},
		}}},
	})
	assertRenderTargets(t, "UsageCacheLoaded", bUsage,
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_USAGE,
			corev1.ScreenTarget_SCREEN_TARGET_MACHINE_STATUS,
			corev1.ScreenTarget_SCREEN_TARGET_MACHINE_SETTINGS,
			corev1.ScreenTarget_SCREEN_TARGET_SESSION,
		},
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_HOME,
			corev1.ScreenTarget_SCREEN_TARGET_CONNECTION,
			corev1.ScreenTarget_SCREEN_TARGET_DEVICES,
			corev1.ScreenTarget_SCREEN_TARGET_QUOTA,
		},
	)

	// 6. Direct preference toggle (Direct only): DIRECT_DIAGNOSTICS, SETTINGS, MACHINE_SETTINGS, SESSION;
	// must NOT dirty HOME, QUOTA, USAGE, DEVICES, CLIENT_DETAIL.
	bDirect := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 70,
		MonoMs: 1_070,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_UpdateDirectPreference{
			UpdateDirectPreference: &corev1.UpdateDirectPreferenceEvent{MachineId: fx.M1, Enabled: false},
		}}},
	})
	assertRenderTargets(t, "UpdateDirectPreference", bDirect,
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_DIRECT_DIAGNOSTICS,
			corev1.ScreenTarget_SCREEN_TARGET_SETTINGS,
			corev1.ScreenTarget_SCREEN_TARGET_MACHINE_SETTINGS,
			corev1.ScreenTarget_SCREEN_TARGET_SESSION,
		},
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_HOME,
			corev1.ScreenTarget_SCREEN_TARGET_QUOTA,
			corev1.ScreenTarget_SCREEN_TARGET_USAGE,
			corev1.ScreenTarget_SCREEN_TARGET_DEVICES,
			corev1.ScreenTarget_SCREEN_TARGET_CLIENT_DETAIL,
		},
	)

	// 7. Single session EventsAppended: ONLY SESSION; must NOT dirty HOME, CONNECTION, or SETTINGS targets.
	c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 75,
		MonoMs: 1_075,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s1", Watched: true},
		}}},
	})
	bEv := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + 80,
		MonoMs: 1_080,
		Domain: testrelay.EventsAppendedFrame(legID, "s1",
			fx.StoredEventWire("s1", 1, &v1.Event{Seq: 1, Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "hello"}}}),
		),
	})
	assertRenderTargets(t, "EventsAppended(single session)", bEv,
		[]corev1.ScreenTarget{corev1.ScreenTarget_SCREEN_TARGET_SESSION},
		append([]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_HOME,
			corev1.ScreenTarget_SCREEN_TARGET_PROJECT,
			corev1.ScreenTarget_SCREEN_TARGET_CONNECTION,
		}, allSettingsTargets...),
	)

	// 8. Pure Connection change without MarkAll (liveness timer crossing LeaseEndMs):
	// must emit CONNECTION, SESSION, and all 8 settings/usage/diagnostics targets, WITHOUT HOME.
	if livenessTimer == 0 {
		t.Fatal("expected liveness timer from StreamReady")
	}
	bConnOnly := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + int64(devicesec.Lease) + 1_000,
		MonoMs: 2_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{TimerId: livenessTimer, Kind: corev1.TimerKind_TIMER_KIND_LIVENESS},
		}}},
	})
	assertRenderTargets(t, "ConnectionOnly(lease expiry)", bConnOnly,
		append([]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_CONNECTION,
			corev1.ScreenTarget_SCREEN_TARGET_SESSION,
		}, allSettingsTargets...),
		[]corev1.ScreenTarget{corev1.ScreenTarget_SCREEN_TARGET_HOME},
	)

	// 9. LocaleChanged (zh-CN -> en): USAGE, MACHINE_STATUS, MACHINE_SETTINGS, SESSION.
	bLocale := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + int64(devicesec.Lease) + 1_010,
		MonoMs: 2_010,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_LocaleChanged{
			LocaleChanged: &corev1.LocaleChangedEvent{UiLocale: "en"},
		}}},
	})
	assertRenderTargets(t, "LocaleChanged", bLocale,
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_USAGE,
			corev1.ScreenTarget_SCREEN_TARGET_MACHINE_STATUS,
			corev1.ScreenTarget_SCREEN_TARGET_MACHINE_SETTINGS,
			corev1.ScreenTarget_SCREEN_TARGET_SESSION,
		},
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_HOME,
			corev1.ScreenTarget_SCREEN_TARGET_CONNECTION,
		},
	)

	// 10. Devices-only error (ListDevices failure): SETTINGS, MACHINE_SETTINGS, DEVICES, CLIENT_DETAIL;
	// must NOT dirty HOME, QUOTA, USAGE, or MACHINE_STATUS.
	devReqBatch := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + int64(devicesec.Lease) + 1_020,
		MonoMs: 2_020,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RefreshDevices{
			RefreshDevices: &corev1.RefreshDevicesAction{},
		}}},
	})
	var devOpID uint64
	for _, eff := range devReqBatch.GetEffects() {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES {
			devOpID = rpc.OpId
		}
	}
	if devOpID == 0 {
		t.Fatal("expected LIST_DEVICES RelayRpc from RefreshDevicesAction")
	}
	bDevErr := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + int64(devicesec.Lease) + 1_030,
		MonoMs: 2_030,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:               devOpID,
				TransportErrorKind: corev1.RelayTransportErrorKind_RELAY_TRANSPORT_ERROR_KIND_NETWORK,
			},
		}}},
	})
	assertRenderTargets(t, "DevicesError", bDevErr,
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_SETTINGS,
			corev1.ScreenTarget_SCREEN_TARGET_MACHINE_SETTINGS,
			corev1.ScreenTarget_SCREEN_TARGET_DEVICES,
			corev1.ScreenTarget_SCREEN_TARGET_CLIENT_DETAIL,
		},
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_HOME,
			corev1.ScreenTarget_SCREEN_TARGET_QUOTA,
			corev1.ScreenTarget_SCREEN_TARGET_USAGE,
			corev1.ScreenTarget_SCREEN_TARGET_MACHINE_STATUS,
		},
	)

	// 11. ConnStep transition (SigningIn -> EstablishingPush while Connection stays ConnConnecting):
	// must trigger Connection dirty and render CONNECTION + SETTINGS.
	cStep := New()
	defer cStep.Close()
	fxStep := testrelay.New(t, nowMs)
	fxStep.Bootstrap(func(ev *corev1.Event) []*corev1.Effect { return cStep.Dispatch(ev).GetEffects() }, nowMs)
	bStart := cStep.Dispatch(&corev1.Event{
		NowMs:  nowMs + 10,
		MonoMs: 1_010,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	var chalOpID uint64
	var cacheBootOp uint64
	for _, eff := range bStart.GetEffects() {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE {
			chalOpID = rpc.OpId
		}
		if cr := eff.GetStorage().GetCacheRead().GetBootstrap(); cr != nil {
			cacheBootOp = cr.OpId
		}
	}
	if chalOpID == 0 && cacheBootOp != 0 {
		bBoot := cStep.Dispatch(&corev1.Event{
			NowMs:  nowMs + 11,
			MonoMs: 1_011,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheBootstrapLoaded{
				CacheBootstrapLoaded: &corev1.CacheBootstrapLoadedEvent{OpId: cacheBootOp},
			}}},
		})
		for _, eff := range bBoot.GetEffects() {
			if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE {
				chalOpID = rpc.OpId
			}
		}
		if chalOpID == 0 {
			if warm := findStorageEffect(bBoot, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP); warm != nil {
				bWarm := cStep.Dispatch(&corev1.Event{
					NowMs:  nowMs + 11,
					MonoMs: 1_011,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
						SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: warm.OpId},
					}}},
				})
				for _, eff := range bWarm.GetEffects() {
					if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE {
						chalOpID = rpc.OpId
					}
				}
			}
		}
	}
	if chalOpID == 0 {
		if warm := findStorageEffect(bStart, corev1.SecurityStorageOp_SECURITY_STORAGE_OP_READ_BOOTSTRAP); warm != nil {
			bWarm := cStep.Dispatch(&corev1.Event{
				NowMs:  nowMs + 11,
				MonoMs: 1_011,
				Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityStorageResult{
					SecurityStorageResult: &corev1.SecurityStorageResultEvent{OpId: warm.OpId},
				}}},
			})
			for _, eff := range bWarm.GetEffects() {
				if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE {
					chalOpID = rpc.OpId
				}
			}
		}
	}
	if chalOpID == 0 {
		t.Fatalf("expected GET_CHALLENGE RelayRpc during SigningIn (start effects=%+v)", bStart.GetEffects())
	}
	chalResp, err := proto.Marshal(&v1.GetChallengeResponse{Challenge: bytes.Repeat([]byte{0x22}, 32)})
	if err != nil {
		t.Fatalf("marshal GetChallengeResponse: %v", err)
	}
	bChal := cStep.Dispatch(&corev1.Event{
		NowMs:  nowMs + 12,
		MonoMs: 1_012,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{OpId: chalOpID, ResponseBytes: chalResp},
		}}},
	})
	var signOpID uint64
	for _, eff := range bChal.GetEffects() {
		if ks := eff.GetSecurity().GetSecurityKeySign(); ks != nil {
			signOpID = ks.OpId
		}
	}
	if signOpID == 0 {
		t.Fatal("expected SecurityKeySignEffect after GET_CHALLENGE")
	}
	bSigned := cStep.Dispatch(&corev1.Event{
		NowMs:  nowMs + 15,
		MonoMs: 1_015,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SecurityKeySigned{
			SecurityKeySigned: &corev1.SecurityKeySignedEvent{OpId: signOpID, Signature: bytes.Repeat([]byte{0x11}, 64)},
		}}},
	})
	var loginOpID uint64
	for _, eff := range bSigned.GetEffects() {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN {
			loginOpID = rpc.OpId
		}
	}
	if loginOpID == 0 {
		t.Fatal("expected LOGIN RelayRpc during SigningIn")
	}
	loginResp, err := proto.Marshal(&v1.LoginResponse{
		Token:     "tok-step",
		ExpiresMs: nowMs + 7*86_400_000,
	})
	if err != nil {
		t.Fatalf("marshal LoginResponse: %v", err)
	}
	bEst := cStep.Dispatch(&corev1.Event{
		NowMs:  nowMs + 20,
		MonoMs: 1_020,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId:          loginOpID,
				ResponseBytes: loginResp,
			},
		}}},
	})
	assertRenderTargets(t, "ConnStep(SigningIn->EstablishingPush)", bEst,
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_CONNECTION,
			corev1.ScreenTarget_SCREEN_TARGET_SETTINGS,
		},
		nil,
	)
}
