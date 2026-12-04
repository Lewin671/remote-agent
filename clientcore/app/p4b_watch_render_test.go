package app

import (
	"bytes"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/schedule"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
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
