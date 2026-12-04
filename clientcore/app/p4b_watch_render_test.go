package app

import (
	"bytes"
	"slices"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/text"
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

func TestSetVisibleSessionIgnoresEmptyOwnerAndUnwatchClearsStack(t *testing.T) {
	c := New()
	// Empty owner_id is ignored both when stack is empty and when an owner is active.
	c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: "s-ignored", OwnerId: ""},
		}}},
	})
	if c.m.visibleSessionID != "" {
		t.Fatalf("empty owner_id set visibleSessionID = %q, want empty", c.m.visibleSessionID)
	}
	c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: "s-active", OwnerId: "o1"},
		}}},
	})
	c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: "", OwnerId: ""},
		}}},
	})
	if c.m.visibleSessionID != "s-active" {
		t.Fatalf("empty owner_id clobbered active owner: visibleSessionID = %q, want s-active", c.m.visibleSessionID)
	}
	// SessionWatch(false) clears matching entries on the stack even before sharedFiles is initialized.
	c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-active", Watched: false},
		}}},
	})
	if c.m.visibleSessionID != "" {
		t.Fatalf("SessionWatch(false) did not clear visibleSessionID: got %q", c.m.visibleSessionID)
	}
}

func TestSessionWatchDoesNotMarkScheduleRunReadWithoutSetVisibleSession(t *testing.T) {
	c := New()
	defer c.Close()
	c.m.schedActive = true
	ss := ensureSchedState(c.m.state)
	snap := ensureSchedMachine(ss, "m-1")
	snap.Tasks = []*schedule.Task{
		{
			ID: "task-1",
			Runs: []schedule.Run{
				{
					ID:        "run-1",
					SessionID: "s-1",
					Notified:  true,
				},
			},
		},
	}
	ss.Seen.LoadSeen("m-1", nil, true)
	ss.Seen.Observe("m-1", snap.Tasks, true)

	// SessionWatch(true) alone (e.g. notification quick-approve or background sheet) must NOT mark schedule runs read.
	bWatch := c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{
			SessionWatch: &corev1.SessionWatchEvent{SessionId: "s-1", Watched: true},
		}}},
	})
	for _, ef := range bWatch.GetEffects() {
		if ef.GetStorage().GetScheduleSaveSeen() != nil {
			t.Fatalf("SessionWatch(true) unexpectedly emitted ScheduleSaveSeenEffect without SetVisibleSession")
		}
	}
	if !ss.Seen.HasNewResult("m-1", snap.Tasks[0]) {
		t.Fatalf("SessionWatch(true) unexpectedly cleared HasNewResult without SetVisibleSession")
	}

	// Explicit SetVisibleSession marks the notified run read.
	bVis := c.Dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{SessionId: "s-1", OwnerId: "o1"},
		}}},
	})
	var savedSeen bool
	for _, ef := range bVis.GetEffects() {
		if sv := ef.GetStorage().GetScheduleSaveSeen(); sv != nil && sv.MachineId == "m-1" {
			savedSeen = true
		}
	}
	if !savedSeen || ss.Seen.HasNewResult("m-1", snap.Tasks[0]) {
		t.Fatalf("expected explicit SetVisibleSession to mark schedule run read (savedSeen=%v, hasNew=%v)", savedSeen, ss.Seen.HasNewResult("m-1", snap.Tasks[0]))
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

func TestMachineStatusWatchIgnoresEmptyWatcherID(t *testing.T) {
	c := setupOnlineStatusMachines(t, "m-1")
	b := dispatchWatch(c, 2_000, "", "m-1", true, corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE)
	starts, cancels := countMachineStatusPolls(b, "m-1")
	if starts != 0 || cancels != 0 {
		t.Fatalf("empty watcher_id must be ignored, got starts=%d cancels=%d", starts, cancels)
	}
	if feed := c.m.settings.PollFeeds["m-1"]; feed != nil && feed.Visible {
		t.Fatalf("empty watcher_id mutated feed state: %+v", feed)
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

	// 6. Direct preference toggle (Direct only): DIRECT_DIAGNOSTICS, SETTINGS, MACHINE_SETTINGS, DEVICES, SESSION;
	// must NOT dirty HOME, QUOTA, USAGE, CLIENT_DETAIL.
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
			corev1.ScreenTarget_SCREEN_TARGET_DEVICES,
			corev1.ScreenTarget_SCREEN_TARGET_SESSION,
		},
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_HOME,
			corev1.ScreenTarget_SCREEN_TARGET_QUOTA,
			corev1.ScreenTarget_SCREEN_TARGET_USAGE,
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
	// must emit CONNECTION, SESSION, HOME, PROJECT, NEW_SESSION, SCHEDULES, ATTACHMENT_DRAFT,
	// and all 8 settings/usage/diagnostics targets (all read Connection / AccountControlLost).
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
			corev1.ScreenTarget_SCREEN_TARGET_HOME,
			corev1.ScreenTarget_SCREEN_TARGET_PROJECT,
			corev1.ScreenTarget_SCREEN_TARGET_NEW_SESSION,
			corev1.ScreenTarget_SCREEN_TARGET_CONNECTION,
			corev1.ScreenTarget_SCREEN_TARGET_SESSION,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
			corev1.ScreenTarget_SCREEN_TARGET_ATTACHMENT_DRAFT,
		}, allSettingsTargets...),
		nil,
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
			corev1.ScreenTarget_SCREEN_TARGET_CONNECTION,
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

	// 12. R-3: Prefs-only mutation (ProjectToggleHide) dirties MACHINE_SETTINGS & SCHEDULES;
	//     and R-9: HomeSelectSession dirties both HOME and PROJECT.
	bHide := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + int64(devicesec.Lease) + 1_040,
		MonoMs: 2_040,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_ProjectToggleHide{
			ProjectToggleHide: &corev1.ProjectKeyAction{ProjectKey: "/repo"},
		}}},
	})
	assertRenderTargets(t, "ProjectToggleHide(Prefs)", bHide,
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_HOME,
			corev1.ScreenTarget_SCREEN_TARGET_PROJECT,
			corev1.ScreenTarget_SCREEN_TARGET_MACHINE_SETTINGS,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
		},
		nil,
	)
	bSel := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + int64(devicesec.Lease) + 1_050,
		MonoMs: 2_050,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeSelectSession{
			HomeSelectSession: &corev1.HomeSelectSessionAction{SessionId: "s1"},
		}}},
	})
	assertRenderTargets(t, "HomeSelectSession", bSel,
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_HOME,
			corev1.ScreenTarget_SCREEN_TARGET_PROJECT,
		},
		[]corev1.ScreenTarget{corev1.ScreenTarget_SCREEN_TARGET_CONNECTION},
	)

	// 13. R-3: Sessions-only directory page (dirKindSessionsPage -> MarkSessions only) marks
	//     MACHINE_STATUS, MACHINE_SETTINGS, ATTACHMENT_DRAFT, SCHEDULES; must NOT dirty DEVICES or QUOTA.
	cPage := New()
	defer cPage.Close()
	fxPage := testrelay.New(t, nowMs)
	fxPage.Bootstrap(func(ev *corev1.Event) []*corev1.Effect { return cPage.Dispatch(ev).GetEffects() }, nowMs)
	cPage.m.sync.SecurityEngine().SetAuthToken("tok-page", nowMs+7*86_400_000)
	bPageStart := cPage.Dispatch(&corev1.Event{
		NowMs:  nowMs + 10,
		MonoMs: 1_010,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	pageLeg := testrelay.FindOpenStreamLeg(bPageStart.Effects)
	bPageReady := cPage.Dispatch(&corev1.Event{
		NowMs:  nowMs + 20,
		MonoMs: 1_020,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: pageLeg, ServerTimeMs: nowMs + 20},
		}}},
	})
	pageOps := testrelay.MustFindRefreshOps(t, bPageReady.Effects)
	deliverAppRefresh(cPage, nowMs+30, pageOps,
		[]*v1.Machine{fxPage.MachineWire(fxPage.M1, true, 0, &v1.MachineMeta{Hostname: "Mac1", ProtocolVersion: 18})},
		[]*v1.RemoteSession{fxPage.SessionWire("s1", fxPage.M1, 1, 0, 0, &v1.Session{Id: "s1", Cwd: "/repo", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_RUNNING}, nil)},
		nil,
		&v1.SessionCursor{EndedMs: nowMs, SessionId: "s1"},
	)
	bLoadMore := cPage.Dispatch(&corev1.Event{
		NowMs:  nowMs + 40,
		MonoMs: 1_040,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_HomeLoadMoreEnded{
			HomeLoadMoreEnded: &corev1.HomeLoadMoreEndedAction{},
		}}},
	})
	var sessPageOpID uint64
	for _, eff := range bLoadMore.GetEffects() {
		if rpc := eff.GetTransport().GetRelayRpc(); rpc != nil && rpc.Method == corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_REMOTE_SESSIONS {
			sessPageOpID = rpc.OpId
		}
	}
	if sessPageOpID == 0 {
		t.Fatal("expected LIST_REMOTE_SESSIONS RelayRpc from HomeLoadMoreEnded")
	}
	bSessOnly := cPage.Dispatch(&corev1.Event{
		NowMs:  nowMs + 50,
		MonoMs: 1_050,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_RelayRpcResult{
			RelayRpcResult: &corev1.RelayRpcResultEvent{
				OpId: sessPageOpID,
				ResponseBytes: testrelay.MarshalListSessionsResp([]*v1.RemoteSession{
					fxPage.SessionWire("s2", fxPage.M1, 1, 0, 0, &v1.Session{Id: "s2", Cwd: "/repo", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_EXITED}, nil),
				}, nil),
			},
		}}},
	})
	assertRenderTargets(t, "SessionsOnly(dirKindSessionsPage)", bSessOnly,
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_HOME,
			corev1.ScreenTarget_SCREEN_TARGET_PROJECT,
			corev1.ScreenTarget_SCREEN_TARGET_NEW_SESSION,
			corev1.ScreenTarget_SCREEN_TARGET_SESSION,
			corev1.ScreenTarget_SCREEN_TARGET_MACHINE_STATUS,
			corev1.ScreenTarget_SCREEN_TARGET_MACHINE_SETTINGS,
			corev1.ScreenTarget_SCREEN_TARGET_ATTACHMENT_DRAFT,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
		},
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_DEVICES,
			corev1.ScreenTarget_SCREEN_TARGET_QUOTA,
		},
	)

	// 14. R-8: NewSessionSelectMachine with zero draft items still renders ATTACHMENT_DRAFT.
	c.Dispatch(&corev1.Event{
		NowMs:  nowMs + int64(devicesec.Lease) + 1_065,
		MonoMs: 2_065,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionOpen{
			NewSessionOpen: &corev1.NewSessionOpenAction{ProjectKey: "/repo"},
		}}},
	})
	bRetarget := c.Dispatch(&corev1.Event{
		NowMs:  nowMs + int64(devicesec.Lease) + 1_070,
		MonoMs: 2_070,
		Domain: &corev1.Event_Navigation{Navigation: &corev1.NavigationEvent{Event: &corev1.NavigationEvent_NewSessionSelectMachine{
			NewSessionSelectMachine: &corev1.NewSessionSelectMachineAction{MachineId: fx.M1},
		}}},
	})
	assertRenderTargets(t, "NewSessionSelectMachine(empty draft)", bRetarget,
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_NEW_SESSION,
			corev1.ScreenTarget_SCREEN_TARGET_ATTACHMENT_DRAFT,
		},
		nil,
	)

	// 15. R-7: Security screens in READY stage:
	//     - ClockUpdated renders ADD_DEVICE (when AddOpen) and updates candidate LastActiveText live,
	//       and must NOT render HANDOFF.
	//     - Machines change renders ADD_DEVICE, ACCOUNT_SECURITY, and HANDOFF.
	sc := c.m.ensureSec()
	sc.ui.Initialized = true
	sc.ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_READY
	sc.ui.AddOpen = true
	sc.ui.AddStep = corev1.AddDeviceStep_ADD_DEVICE_STEP_COMPARE_SAS
	sc.ui.AddCandidates = []*corev1.SecurityPairingReplacementCandidate{
		{
			DeviceId:       "old-1",
			DisplayName:    "OldMac",
			LastSeenMs:     nowMs,
			LastActiveText: text.Msg(text.KeyTimeJustNow),
		},
	}
	sc.dirty = securityDirtyFlags{}
	laterMs := nowMs + 5*60_000
	bSecCal := c.Dispatch(&corev1.Event{
		NowMs:  laterMs,
		MonoMs: 3_000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
			ClockUpdated: &corev1.LocalCalendar{NowMs: laterMs},
		}}},
	})
	assertRenderTargets(t, "ClockUpdated(AddDeviceOpen)", bSecCal,
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_ADD_DEVICE,
			corev1.ScreenTarget_SCREEN_TARGET_ATTACHMENT_DRAFT,
		},
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_HANDOFF,
			corev1.ScreenTarget_SCREEN_TARGET_ACCOUNT_SECURITY,
		},
	)
	addVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_AddDevice{AddDevice: &corev1.AddDeviceScreenRequest{}}})
	if err != nil {
		t.Fatalf("View(AddDevice): %v", err)
	}
	if cands := addVM.GetAddDevice().GetReplacementCandidates(); len(cands) != 1 || cands[0].GetSubtitle().GetKey() != "time.minutes_ago" {
		t.Fatalf("R-7: AddDevice candidate subtitle should recompute live relative time (minutes_ago), got %+v", cands)
	}

	bSecMach := c.Dispatch(&corev1.Event{
		NowMs:  laterMs + 10,
		MonoMs: 3_010,
		Domain: testrelay.MachineUpdatedFrame(legID,
			fx.MachineWire(fx.M1, false, 0, &v1.MachineMeta{Hostname: "Mac1-Renamed", ProtocolVersion: 18}),
		),
	})
	assertRenderTargets(t, "MachineUpdated(SecurityScreens)", bSecMach,
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_ADD_DEVICE,
			corev1.ScreenTarget_SCREEN_TARGET_ACCOUNT_SECURITY,
			corev1.ScreenTarget_SCREEN_TARGET_HANDOFF,
		},
		nil,
	)

	// 16. R-7⑤: Demo SeedDemoWorld without prior ClientInit must emit SCREEN_TARGET_APP_ROOT.
	cDemo := New()
	defer cDemo.Close()
	bDemo := cDemo.Dispatch(&corev1.Event{
		NowMs:  nowMs,
		MonoMs: 1_000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "dev-1",
					AuthorityDeviceId: "dev-1",
					LeaseEndMs:        99_999_999,
				},
			},
		}}},
	})
	assertRenderTargets(t, "SeedDemoWorld(no ClientInit)", bDemo,
		[]corev1.ScreenTarget{corev1.ScreenTarget_SCREEN_TARGET_APP_ROOT},
		nil,
	)

	// 17. R-2: Zero-machine account directory refresh must still render SCHEDULES (leaving Loading: true -> false).
	cZero := New()
	defer cZero.Close()
	fxZero := testrelay.New(t, nowMs)
	fxZero.Bootstrap(func(ev *corev1.Event) []*corev1.Effect { return cZero.Dispatch(ev).GetEffects() }, nowMs)
	cZero.m.sync.SecurityEngine().SetAuthToken("tok-zero", nowMs+7*86_400_000)
	bZeroStart := cZero.Dispatch(&corev1.Event{
		NowMs:  nowMs + 10,
		MonoMs: 1_010,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	zeroLeg := testrelay.FindOpenStreamLeg(bZeroStart.Effects)
	bZeroReady := cZero.Dispatch(&corev1.Event{
		NowMs:  nowMs + 20,
		MonoMs: 1_020,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: zeroLeg, ServerTimeMs: nowMs + 20},
		}}},
	})
	zeroOps := testrelay.MustFindRefreshOps(t, bZeroReady.Effects)
	vmBefore, err := cZero.View(&corev1.Screen{Screen: &corev1.Screen_Schedules{Schedules: &corev1.SchedulesScreenRequest{}}})
	if err != nil || !vmBefore.GetSchedules().GetLoading() {
		t.Fatalf("R-2: expected Schedules Loading=true before empty machine list, got vm=%+v err=%v", vmBefore, err)
	}
	bZeroDir := deliverAppRefresh(cZero, nowMs+30, zeroOps, nil, nil, nil, nil)
	assertRenderTargets(t, "ZeroMachineDirectoryRefresh(R-2)", bZeroDir,
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
		},
		nil,
	)
	vmAfter, err := cZero.View(&corev1.Screen{Screen: &corev1.Screen_Schedules{Schedules: &corev1.SchedulesScreenRequest{}}})
	if err != nil || vmAfter.GetSchedules().GetLoading() {
		t.Fatalf("R-2: expected Schedules Loading=false after empty machine list, got vm=%+v err=%v", vmAfter, err)
	}
}

func TestScreenRenderDepsCompleteness(t *testing.T) {
	seen := make(map[corev1.ScreenTarget]int, len(screenRenderDeps))
	for _, dep := range screenRenderDeps {
		if dep.target == corev1.ScreenTarget_SCREEN_TARGET_UNSPECIFIED {
			t.Fatal("screenRenderDeps must not contain SCREEN_TARGET_UNSPECIFIED")
		}
		seen[dep.target]++
		if seen[dep.target] > 1 {
			t.Fatalf("duplicate screenRenderDeps entry for %v", dep.target)
		}
	}
	for num, name := range corev1.ScreenTarget_name {
		target := corev1.ScreenTarget(num)
		if target == corev1.ScreenTarget_SCREEN_TARGET_UNSPECIFIED {
			continue
		}
		if seen[target] == 0 {
			t.Fatalf("corev1.ScreenTarget %s (%d) is missing from screenRenderDeps", name, num)
		}
	}
}

func TestDeviceRemovedPostSecurityEvictsSchedulesAndRendersSameStep(t *testing.T) {
	h := newP4ASecHarness(t, true)
	h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
		switch eff.Method {
		case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:
			return h.getStatesResp(eff)
		case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_SECURITY_STATE:
			var req v1.PutSecurityStateRequest
			if err := proto.Unmarshal(eff.RequestBytes, &req); err != nil {
				t.Fatal(err)
			}
			for _, s := range req.States {
				h.states = append(h.states, s)
			}
			if len(req.Lease) > 0 {
				h.leaseRaw = req.Lease
			}
			headBytes := h.states[len(h.states)-1].State
			headState, err := devicesec.ParseState(headBytes)
			if err != nil {
				t.Fatal(err)
			}
			return okRPC(eff.OpId, &v1.PutSecurityStateResponse{
				HeadEpoch: headState.Core.Epoch,
				Head:      headBytes,
			})
		default:
			return nil
		}
	}

	// Populate a schedule snapshot for h.machineID before removing the device.
	h.core.m.schedActive = true
	ss := ensureSchedState(h.core.m.state)
	ensureSchedMachine(ss, h.machineID)
	if _, ok := ss.Machines[h.machineID]; !ok {
		t.Fatal("expected schedule snapshot for machine")
	}

	effs := h.pump(h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_RemoveDevice{
			RemoveDevice: &corev1.RemoveDeviceAction{DeviceId: h.machineID},
		}}},
	}))
	if _, stillPresent := h.core.m.state.Schedules.Machines[h.machineID]; stillPresent {
		t.Fatal("R-1: expected untrusted schedule snapshot for removed machine to be evicted immediately on RemoveDevice completion")
	}
	assertRenderTargets(t, "R-1(RemoveDevice post-security schedules render)", &corev1.EffectBatch{Effects: effs},
		[]corev1.ScreenTarget{
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULES,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_DETAIL,
			corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_SESSION_STRIP,
		},
		nil,
	)
}

func TestExitResetCancelsMachinePollsAndMonotonicGeneration(t *testing.T) {
	c := setupOnlineStatusMachines(t, "m-1")
	c.m.ensureSec().ui.Initialized = true
	c.m.ensureSec().ui.Stage = corev1.AppRootStage_APP_ROOT_STAGE_READY

	bWatch := dispatchWatch(c, 1_100, "w-live", "m-1", true, corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE)
	var gen1 uint64
	for _, eff := range bWatch.GetEffects() {
		if sp := eff.GetTransport().GetScheduleMachinePoll(); sp != nil && sp.MachineId == "m-1" && !sp.Cancel {
			gen1 = sp.Generation
		}
	}
	if gen1 == 0 {
		t.Fatalf("expected active machine poll schedule with generation > 0, got %+v", bWatch.GetEffects())
	}

	// ExternalLogout triggers executeInPlaceExitReset: must cancel active poll for m-1.
	bLogout := c.Dispatch(&corev1.Event{
		NowMs: 1_200,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExternalLogout{
			ExternalLogout: &corev1.ExternalLogoutEvent{},
		}}},
	})
	sawCancel := false
	for _, eff := range bLogout.GetEffects() {
		if sp := eff.GetTransport().GetScheduleMachinePoll(); sp != nil && sp.MachineId == "m-1" && sp.Cancel && sp.Generation == gen1 {
			sawCancel = true
		}
	}
	if !sawCancel {
		t.Fatalf("W-1: expected ScheduleMachinePollEffect{Cancel:true, Generation:%d} on exit reset, got %+v", gen1, bLogout.GetEffects())
	}

	// Re-login / re-seed same machine and start a new poll: generation must strictly advance (no collision with gen1).
	c.Dispatch(&corev1.Event{
		NowMs: 1_250,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{RandomIds: []string{"r21", "r22", "r23"}, UnitFloats: []float64{0.5}},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1_250,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: []*corev1.DemoMachine{testrelay.DemoMachine("m-1", true, 0, &v1.MachineMeta{
					Hostname: "Host-m-1", ProtocolVersion: 18, Capabilities: &v1.MachineCapabilities{MachineStatus: true},
				})},
				Security: &corev1.DemoSecurity{
					IsMember: true, SelfDeviceId: "dev-1", AuthorityDeviceId: "dev-1",
					LeaseEndMs: 99_999_999, TrustedMachineIds: []string{"m-1"},
				},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1_260,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	bWatch2 := dispatchWatch(c, 1_300, "w-live-2", "m-1", true, corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE)
	var gen2 uint64
	for _, eff := range bWatch2.GetEffects() {
		if sp := eff.GetTransport().GetScheduleMachinePoll(); sp != nil && sp.MachineId == "m-1" && !sp.Cancel {
			gen2 = sp.Generation
		}
	}
	if gen2 <= gen1 {
		t.Fatalf("W-1: expected post-reset poll generation > %d, got %d", gen1, gen2)
	}

	// Stale tick from old account's gen1 must be ignored.
	bStale := c.Dispatch(&corev1.Event{
		NowMs: 1_400,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_MachineStatusPollTick{
			MachineStatusPollTick: &corev1.MachineStatusPollTickEvent{MachineId: "m-1", Generation: gen1},
		}}},
	})
	for _, eff := range bStale.GetEffects() {
		if eff.GetTransport().GetScheduleMachinePoll() != nil {
			t.Fatalf("W-1: stale gen1 tick must be ignored, got %+v", eff)
		}
	}
}

func TestBackgroundAndStopPauseVisibleSessionAndMachinePolls(t *testing.T) {
	// Part A: VisibleSession paused on BACKGROUND/STOP (autoOpen cleared, unread schedule run not marked read),
	// and restored on FOREGROUND (immediately marking unread run read).
	h := newSFHarness(t, 64, &v1.SharedFile{
		FileId:    "f-bg",
		Name:      "report.pdf",
		SizeBytes: 64,
		Sha256:    sfTestHash(0xb1),
	})
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{OwnerId: "o-bg", SessionId: h.sessionID},
		}}},
	})
	if h.core.m.visibleSessionID != h.sessionID {
		t.Fatalf("expected visibleSessionID=%q, got %q", h.sessionID, h.core.m.visibleSessionID)
	}
	// Start a shared-file download with AutoOpenIfStaying=true, then move to BACKGROUND.
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_SharedFileStartDownload{
			SharedFileStartDownload: &corev1.SharedFileStartDownloadAction{
				SessionId:         h.sessionID,
				FileId:            "f-bg",
				AutoOpenIfStaying: true,
			},
		}}},
	})
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND},
		}}},
	})
	if h.core.m.visibleSessionID != "" {
		t.Fatalf("W-3: expected visibleSessionID empty in BACKGROUND, got %q", h.core.m.visibleSessionID)
	}
	if entry := h.core.m.sharedFiles.entries[sfKey{sessionID: h.sessionID, fileID: "f-bg"}]; entry != nil && entry.autoOpen {
		t.Fatal("W-3: expected shared-file autoOpen cleared on BACKGROUND")
	}

	// Observe an unread notified schedule run while backgrounded: must NOT be marked read yet.
	ss := ensureSchedState(h.core.m.state)
	snap := ensureSchedMachine(ss, h.machineID)
	snap.Tasks = []*schedule.Task{{
		ID: "t-bg",
		Runs: []schedule.Run{{
			ID: "r-bg", Notified: true, SessionID: h.sessionID,
		}},
	}}
	ss.Seen.LoadSeen(h.machineID, nil, true)
	ss.Seen.Observe(h.machineID, snap.Tasks, true)
	if !ss.Seen.HasNewResult(h.machineID, snap.Tasks[0]) {
		t.Fatal("W-3: unread schedule run must remain unread while app is in BACKGROUND")
	}

	// Returning to FOREGROUND restores visibleSessionID and marks the unread run read immediately.
	bFg := h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND},
		}}},
	})
	if h.core.m.visibleSessionID != h.sessionID {
		t.Fatalf("W-3: expected visibleSessionID restored to %q on FOREGROUND, got %q", h.sessionID, h.core.m.visibleSessionID)
	}
	if ss.Seen.HasNewResult(h.machineID, snap.Tasks[0]) {
		t.Fatal("W-3: expected FOREGROUND restore to mark visible session schedule run read")
	}
	sawSaveSeen := false
	for _, eff := range bFg.GetEffects() {
		if eff.GetStorage().GetScheduleSaveSeen() != nil {
			sawSaveSeen = true
		}
	}
	if !sawSaveSeen {
		t.Fatal("W-3: expected ScheduleSaveSeenEffect on FOREGROUND restore")
	}

	// STOP also treats visible session as invisible.
	h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
		}}},
	})
	if h.core.m.visibleSessionID != "" {
		t.Fatalf("W-3: expected visibleSessionID empty in STOP, got %q", h.core.m.visibleSessionID)
	}

	// Part B: OVERVIEW and LIVE machine polls pause on BACKGROUND and resume on FOREGROUND while still connected.
	c := setupOnlineStatusMachines(t, "m-ov", "m-lv")
	dispatchWatch(c, 3_000, "w-ov", "m-ov", true, corev1.MachinePollMode_MACHINE_POLL_MODE_OVERVIEW)
	dispatchWatch(c, 3_010, "w-lv", "m-lv", true, corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE)

	bBgPoll := c.Dispatch(&corev1.Event{
		NowMs: 3_020,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND},
		}}},
	})
	cancelled := map[string]bool{}
	for _, eff := range bBgPoll.GetEffects() {
		if sp := eff.GetTransport().GetScheduleMachinePoll(); sp != nil && sp.Cancel {
			cancelled[sp.MachineId] = true
		}
	}
	if !cancelled["m-ov"] || !cancelled["m-lv"] {
		t.Fatalf("W-3: expected BACKGROUND to cancel both OVERVIEW and LIVE polls, cancelled=%v", cancelled)
	}

	bFgPoll := c.Dispatch(&corev1.Event{
		NowMs: 3_030,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND},
		}}},
	})
	resumed := map[string]bool{}
	for _, eff := range bFgPoll.GetEffects() {
		if sp := eff.GetTransport().GetScheduleMachinePoll(); sp != nil && !sp.Cancel {
			resumed[sp.MachineId] = true
		}
	}
	if !resumed["m-ov"] || !resumed["m-lv"] {
		t.Fatalf("W-3: expected FOREGROUND to resume both OVERVIEW and LIVE polls, resumed=%v", resumed)
	}
}

func TestBackgroundAndForegroundPreserveManuallyUnreadScheduleGuard(t *testing.T) {
	c, _ := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_ASK)
	t.Cleanup(c.Close)
	const (
		machineID = "m-1"
		sessionID = "s-run-1"
	)
	nowMs := int64(1791633600100)
	dispatch := func(ev *corev1.Event) *corev1.EffectBatch {
		nowMs += 10
		ev.NowMs = nowMs
		return c.Dispatch(ev)
	}

	ss := ensureSchedState(c.m.state)
	snap := ensureSchedMachine(ss, machineID)
	snap.Tasks = []*schedule.Task{{
		ID:     "t-unread",
		Status: "active",
		Runs: []schedule.Run{{
			ID:                    "r-manual",
			Status:                "completed",
			Notified:              true,
			SessionID:             sessionID,
			NotificationSessionID: sessionID,
			NotificationSeq:       11,
		}},
	}}
	ss.Seen.LoadSeen(machineID, []schedule.SeenToken{{TaskID: "t-unread", RunID: "r-manual"}}, true)
	ss.Seen.Observe(machineID, snap.Tasks, true)

	// Open detail, mark unread (sets manuallyUnread + unreadReturnSession and closes detail), then open session.
	dispatch(&corev1.Event{
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleDetailOpen{
			ScheduleDetailOpen: &corev1.ScheduleTaskRef{MachineId: machineID, TaskId: "t-unread"},
		}}},
	})
	dispatch(&corev1.Event{
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleMarkUnread{
			ScheduleMarkUnread: &corev1.ScheduleTaskBoolAction{MachineId: machineID, TaskId: "t-unread", Value: true},
		}}},
	})
	dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{OwnerId: "o-unread", SessionId: sessionID},
		}}},
	})
	if !ss.Seen.UnreadIDs(machineID, snap.Tasks[0])["r-manual"] {
		t.Fatal("expected manually-unread run to remain unread immediately after opening its session")
	}

	// Move to BACKGROUND, observe an additional unguarded notified run, then return to FOREGROUND.
	dispatch(&corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_BACKGROUND},
		}}},
	})
	if c.m.visibleSessionID != "" {
		t.Fatalf("expected visibleSessionID empty in BACKGROUND, got %q", c.m.visibleSessionID)
	}
	snap.Tasks[0].Runs = append(snap.Tasks[0].Runs, schedule.Run{
		ID:                    "r-new",
		Status:                "completed",
		Notified:              true,
		SessionID:             sessionID,
		NotificationSessionID: sessionID,
		NotificationSeq:       12,
	})
	ss.Seen.Observe(machineID, snap.Tasks, true)
	if !ss.Seen.UnreadIDs(machineID, snap.Tasks[0])["r-new"] {
		t.Fatal("expected newly arrived run to remain unread while in BACKGROUND")
	}

	dispatch(&corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_FOREGROUND},
		}}},
	})
	unread := ss.Seen.UnreadIDs(machineID, snap.Tasks[0])
	if !unread["r-manual"] {
		t.Fatalf("expected manually-unread r-manual to stay unread after BACKGROUND -> FOREGROUND, got unread=%+v", unread)
	}
	if unread["r-new"] {
		t.Fatalf("expected unguarded r-new to be marked read on FOREGROUND, got unread=%+v", unread)
	}

	// STOP -> START also preserves the manually-unread guard.
	dispatch(&corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
		}}},
	})
	dispatch(&corev1.Event{
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	if !ss.Seen.UnreadIDs(machineID, snap.Tasks[0])["r-manual"] {
		t.Fatal("expected manually-unread r-manual to survive STOP -> START")
	}

	// Genuinely leaving the session clears the guard; re-opening it marks r-manual read.
	dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{OwnerId: "o-unread", SessionId: ""},
		}}},
	})
	dispatch(&corev1.Event{
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{OwnerId: "o-unread", SessionId: sessionID},
		}}},
	})
	if ss.Seen.HasNewResult(machineID, snap.Tasks[0]) {
		t.Fatalf("expected r-manual marked read after leaving and re-opening session, got unread=%+v", ss.Seen.UnreadIDs(machineID, snap.Tasks[0]))
	}
}

func TestRemovedMachineSessionAndDemoReplaceCleanWatchesAndVisibleStack(t *testing.T) {
	// Part A: Removing a watched machine via RemoveDevice immediately cancels its machine poll in the same step.
	h := newP4ASecHarness(t, true)
	h.rpcHandler = func(eff *corev1.RelayRpcEffect) *corev1.RelayRpcResultEvent {
		switch eff.Method {
		case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:
			return h.getStatesResp(eff)
		case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_SECURITY_STATE:
			var req v1.PutSecurityStateRequest
			if err := proto.Unmarshal(eff.RequestBytes, &req); err != nil {
				t.Fatal(err)
			}
			for _, s := range req.States {
				h.states = append(h.states, s)
			}
			if len(req.Lease) > 0 {
				h.leaseRaw = req.Lease
			}
			headBytes := h.states[len(h.states)-1].State
			headState, err := devicesec.ParseState(headBytes)
			if err != nil {
				t.Fatal(err)
			}
			return okRPC(eff.OpId, &v1.PutSecurityStateResponse{
				HeadEpoch: headState.Core.Epoch,
				Head:      headBytes,
			})
		default:
			return nil
		}
	}
	if extra := h.core.m.ensureSettings(); extra != nil {
		feed := extra.EnsureFeed(h.machineID)
		feed.Visible = true
		feed.Mode = corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE
		feed.Polling = true
		feed.Generation = h.core.nextPollGeneration()
	}
	effs := h.pump(h.dispatch(&corev1.Event{
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_RemoveDevice{
			RemoveDevice: &corev1.RemoveDeviceAction{DeviceId: h.machineID},
		}}},
	}))
	sawCancel := false
	for _, eff := range effs {
		if sp := eff.GetTransport().GetScheduleMachinePoll(); sp != nil && sp.MachineId == h.machineID && sp.Cancel {
			sawCancel = true
		}
	}
	if !sawCancel {
		t.Fatal("W-4: expected RemoveDevice to cancel watched machine poll in the same step")
	}

	// Part B: SeedDemoWorld ReplaceMachines + ReplaceSessions prunes MachineWatchers, cancels poll, and clears visibleSessionStack.
	c := setupOnlineStatusMachines(t, "m-old")
	c.Dispatch(&corev1.Event{
		NowMs: 1_010,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Sessions: []*corev1.DemoSession{testrelay.DemoSession("s-old", "m-old", 1, 0, 0, &v1.Session{
					Id: "s-old", Cwd: "/repo", Status: v1.SessionStatus_SESSION_STATUS_RUNNING,
				}, nil)},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1_015,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SetVisibleSession{
			SetVisibleSession: &corev1.SetVisibleSessionAction{OwnerId: "o-1", SessionId: "s-old"},
		}}},
	})
	dispatchWatch(c, 1_020, "w-1", "m-old", true, corev1.MachinePollMode_MACHINE_POLL_MODE_LIVE)

	bReplace := c.Dispatch(&corev1.Event{
		NowMs: 1_030,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				ReplaceMachines: true,
				ReplaceSessions: true,
				Machines: []*corev1.DemoMachine{testrelay.DemoMachine("m-new", true, 0, &v1.MachineMeta{
					Hostname: "New", ProtocolVersion: 18, Capabilities: &v1.MachineCapabilities{MachineStatus: true},
				})},
				Security: &corev1.DemoSecurity{
					IsMember: true, SelfDeviceId: "dev-1", AuthorityDeviceId: "dev-1",
					LeaseEndMs: 99_999_999, TrustedMachineIds: []string{"m-new"},
				},
			},
		}}},
	})
	if c.m.visibleSessionID != "" || len(c.m.visibleSessionStack) != 0 {
		t.Fatalf("W-4: expected SeedDemoWorld ReplaceSessions to clear visibleSessionStack, got id=%q stack=%+v", c.m.visibleSessionID, c.m.visibleSessionStack)
	}
	if len(c.m.settings.MachineWatchers) != 0 {
		t.Fatalf("W-4: expected SeedDemoWorld ReplaceMachines to prune MachineWatchers, got %+v", c.m.settings.MachineWatchers)
	}
	sawDemoCancel := false
	for _, eff := range bReplace.GetEffects() {
		if sp := eff.GetTransport().GetScheduleMachinePoll(); sp != nil && sp.MachineId == "m-old" && sp.Cancel {
			sawDemoCancel = true
		}
	}
	if !sawDemoCancel {
		t.Fatal("W-4: expected SeedDemoWorld ReplaceMachines to cancel m-old poll in the same step")
	}
}
