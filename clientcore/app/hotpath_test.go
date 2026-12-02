package app

import (
	"fmt"
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
)

func TestReconcileSessionSnapshotSkipsUnchangedRev(t *testing.T) {
	events := make([]*v1.Event, 500)
	for i := range events {
		events[i] = &v1.Event{
			Seq:       uint64(i + 1),
			SessionId: "s1",
			Kind:      &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: fmt.Sprintf("msg-%d", i)}},
		}
	}
	events[0] = &v1.Event{
		Seq:       1,
		SessionId: "s1",
		Kind:      &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "start", RequestId: "req-1"}},
	}
	proj := projection.Derive(events, v1.Agent_AGENT_CODEX)
	snap := world.SessionSnapshot{
		Found:      true,
		EventRev:   7,
		Events:     events,
		Projection: proj,
	}

	ui := screens.NewSessionUIState()
	ui.PendingStartPrompt = &screens.PendingStartPrompt{RequestID: "req-1", Text: "start"}
	ui.Outgoing = []*screens.SessionOutgoingRecord{
		{RequestID: "req-1", State: screens.OutgoingSent, Text: "start"},
		{RequestID: "req-2", State: screens.OutgoingSending, Text: "pending"},
	}
	ui.SteerVisibleAfterMs["req-1"] = 1000
	ui.LocalContents["req-1"] = &screens.LocalSentContent{RequestID: "req-1", Text: "start"}
	ui.LocalContents["req-2"] = &screens.LocalSentContent{RequestID: "req-2", Text: "pending"}

	reconcileSessionSnapshot(snap, ui)

	if ui.PendingStartPrompt != nil {
		t.Fatal("expected PendingStartPrompt cleared by recorded UserMessage")
	}
	if len(ui.Outgoing) != 1 || ui.Outgoing[0].RequestID != "req-2" {
		t.Fatalf("expected only req-2 outgoing, got %+v", ui.Outgoing)
	}
	if _, exists := ui.SteerVisibleAfterMs["req-1"]; exists {
		t.Fatal("expected SteerVisibleAfterMs cleared for req-1")
	}
	if _, exists := ui.LocalContents["req-1"]; exists {
		t.Fatal("expected LocalContents pruned for req-1")
	}
	if _, exists := ui.LocalContents["req-2"]; !exists {
		t.Fatal("expected LocalContents retained for active outgoing req-2")
	}

	// Repeated calls with unchanged EventRev must skip scanning and allocate 0 bytes.
	allocs := testing.AllocsPerRun(50, func() {
		reconcileSessionSnapshot(snap, ui)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs on unchanged EventRev reconcile, got %.1f", allocs)
	}

	// Advancing EventRev with new matching UserMessage must reconcile req-2 out of Outgoing.
	snap2 := snap
	snap2.EventRev = 8
	snap2.Events = append(events, &v1.Event{
		Seq:       501,
		SessionId: "s1",
		Kind:      &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "pending", RequestId: "req-2"}},
	})
	reconcileSessionSnapshot(snap2, ui)
	if len(ui.Outgoing) != 0 {
		t.Fatalf("expected req-2 reconciled on rev 8, got %+v", ui.Outgoing)
	}
	if len(ui.LocalContents) != 0 {
		t.Fatalf("expected LocalContents pruned on rev 8, got %+v", ui.LocalContents)
	}

	// Even when EventRev advances further, if ui has no transient sends/prompts, zero map allocs occur.
	rev := uint64(9)
	allocsNoTransient := testing.AllocsPerRun(20, func() {
		rev++
		s := snap2
		s.EventRev = rev
		reconcileSessionSnapshot(s, ui)
	})
	if allocsNoTransient != 0 {
		t.Fatalf("expected 0 allocs when EventRev advances with empty transient UI state, got %.1f", allocsNoTransient)
	}
}

func TestAttachmentQueueHeadZeroing(t *testing.T) {
	c := New()
	mgr := c.m.ensureAttachments()

	backingPrep := make([]attPrepareRef, 2)
	backingPrep[0] = attPrepareRef{ownerKind: attOwnerDraft, ownerKey: "draft-1", itemID: "item-1", generation: 99}
	backingPrep[1] = attPrepareRef{ownerKind: attOwnerDraft, ownerKey: "draft-2", itemID: "item-2", generation: 99}
	mgr.prepareQueue = backingPrep

	backingFile := make([]attPrepareRef, 2)
	backingFile[0] = attPrepareRef{ownerKind: attOwnerDraft, ownerKey: "draft-1", itemID: "file-1", generation: 99}
	backingFile[1] = attPrepareRef{ownerKind: attOwnerDraft, ownerKey: "draft-2", itemID: "file-2", generation: 99}
	mgr.fileUploadQueue = backingFile

	prev, ctx := c.m.sync.BeginStep()
	var effects []*corev1.Effect
	c.pumpAttachmentQueues(ctx, &effects)
	_ = c.m.sync.EndStep(prev, ctx)

	if mgr.prepareQueue != nil {
		t.Fatalf("expected drained prepareQueue to reset to nil, got len=%d", len(mgr.prepareQueue))
	}
	if mgr.fileUploadQueue != nil {
		t.Fatalf("expected drained fileUploadQueue to reset to nil, got len=%d", len(mgr.fileUploadQueue))
	}
	for i, slot := range backingPrep {
		if slot != (attPrepareRef{}) {
			t.Fatalf("prepareQueue backing slot %d not zeroed: %+v", i, slot)
		}
	}
	for i, slot := range backingFile {
		if slot != (attPrepareRef{}) {
			t.Fatalf("fileUploadQueue backing slot %d not zeroed: %+v", i, slot)
		}
	}
}

func BenchmarkReconcileSessionSnapshotUnchanged(b *testing.B) {
	events := make([]*v1.Event, 500)
	for i := range events {
		events[i] = &v1.Event{
			Seq:       uint64(i + 1),
			SessionId: "s1",
			Kind:      &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Text: "streaming chunk"}},
		}
	}
	snap := world.SessionSnapshot{
		Found:      true,
		EventRev:   42,
		Events:     events,
		Projection: projection.Derive(events, v1.Agent_AGENT_CODEX),
	}
	ui := screens.NewSessionUIState()
	ui.Outgoing = []*screens.SessionOutgoingRecord{{RequestID: "req-still-sending", State: screens.OutgoingSending}}
	reconcileSessionSnapshot(snap, ui)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reconcileSessionSnapshot(snap, ui)
	}
}
