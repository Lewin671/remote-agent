package app

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/domain/projection"
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/sync"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
)

func bootstrapTrayApp(t *testing.T, agent v1.Agent, status v1.SessionStatus, running bool) (*Core, string) {
	t.Helper()
	const (
		machID = "m-on"
		sessID = "s-tray"
	)
	machines := []*corev1.DemoMachine{
		testrelay.DemoMachine(machID, true, 0, &v1.MachineMeta{
			Hostname:        "MacStudio",
			ProtocolVersion: sync.PeerVersion,
			Capabilities: &v1.MachineCapabilities{
				ImageUpload:         true,
				MaxImagesPerMessage: 6,
				FileUpload:          true,
			},
			Agents: []*v1.AgentInfo{
				{Agent: agent, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK},
			},
		}),
	}
	sessions := []*corev1.DemoSession{
		testrelay.DemoSession(sessID, machID, 1, 0, 0, &v1.Session{
			Id:     sessID,
			Cwd:    "/Users/me/proj",
			Agent:  agent,
			Status: status,
			Title:  "Tray Test",
		}, &v1.LiveSnapshot{
			Running: running,
		}),
	}
	c := bootstrapReadyApp(t, machines, sessions)
	c.Dispatch(&corev1.Event{
		NowMs:  1_791_078_060_050,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionOpen{SessionOpen: &corev1.SessionOpenAction{SessionId: sessID}}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs:  1_791_078_060_060,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionWatch{SessionWatch: &corev1.SessionWatchEvent{SessionId: sessID, Watched: true}}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_060_070,
		Domain: testrelay.DemoEventsEvent(sessID, &v1.Event{
			Seq:       1,
			SessionId: sessID,
			Kind:      &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "initial task"}},
		}),
	})
	return c, sessID
}

type dispatchedCmd struct {
	reqID string
	attID string
	cmd   *v1.Command
}

func extractCommands(batch *corev1.EffectBatch) []dispatchedCmd {
	var out []dispatchedCmd
	for _, eff := range batch.GetEffects() {
		if dc := eff.GetTransport().GetDispatchCommand(); dc != nil {
			var cmd v1.Command
			if err := proto.Unmarshal(dc.CommandBytes, &cmd); err == nil {
				out = append(out, dispatchedCmd{reqID: dc.RequestId, attID: dc.AttemptId, cmd: &cmd})
			}
		}
	}
	return out
}

func extractSendCommands(batch *corev1.EffectBatch) []dispatchedCmd {
	var out []dispatchedCmd
	for _, dc := range extractCommands(batch) {
		if dc.cmd.GetSend() != nil {
			out = append(out, dc)
		}
	}
	return out
}

func extractCancelCommands(batch *corev1.EffectBatch) []dispatchedCmd {
	var out []dispatchedCmd
	for _, dc := range extractCommands(batch) {
		if dc.cmd.GetCancelInput() != nil {
			out = append(out, dc)
		}
	}
	return out
}

func findScheduleTimer(batch *corev1.EffectBatch, kind corev1.TimerKind) *corev1.ScheduleTimerEffect {
	for _, eff := range batch.GetEffects() {
		if st := eff.GetLifecycle().GetScheduleTimer(); st != nil && st.Kind == kind {
			return st
		}
	}
	return nil
}

func hasCancelTimer(batch *corev1.EffectBatch, kind corev1.TimerKind) bool {
	for _, eff := range batch.GetEffects() {
		if ct := eff.GetLifecycle().GetCancelTimer(); ct != nil && ct.Kind == kind {
			return true
		}
	}
	return false
}

func dispatchExecutedOutcome(c *Core, nowMs int64, dc dispatchedCmd, errCode string) *corev1.EffectBatch {
	res := &v1.CommandResult{Outcome: "executed", Reason: "ok", ResultAvailable: true}
	if errCode != "" {
		res.ErrorCode = errCode
		res.ErrorMessage = errCode
	}
	return c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:         dc.reqID,
				AttemptId:         dc.attID,
				Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
				Signed:            true,
				HashesMatch:       true,
				AttemptBound:      true,
				OuterMatchesInner: true,
				OuterOutcome:      res.Outcome,
				OuterReason:       res.Reason,
				RawResult:         testrelay.MustRaw(res),
			},
		}}},
	})
}

func appendStreamEvents(c *Core, sessID string, nowMs int64, events []*v1.Event) {
	c.Dispatch(&corev1.Event{
		NowMs:  nowMs,
		Domain: testrelay.DemoEventsEvent(sessID, events...),
	})
}

func viewSession(t *testing.T, c *Core, sessID string) *corev1.SessionViewModel {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Session{Session: &corev1.SessionScreenRequest{SessionId: sessID}}})
	if err != nil {
		t.Fatalf("View(%s): %v", sessID, err)
	}
	return vm.GetSession()
}

func TestPendingTrayAllSevenGroupsOrderingHeadersAndNumbering(t *testing.T) {
	baseSession := func(status v1.SessionStatus) *lists.Session {
		return &lists.Session{
			ID:        "s1",
			MachineID: "m1",
			Info:      &v1.Session{Id: "s1", Agent: v1.Agent_AGENT_CODEX, Status: status},
		}
	}
	ui := screens.NewSessionUIState()
	ui.PendingStartPrompt = &screens.PendingStartPrompt{
		RequestID: "start-req",
		Text:      "bootstrapping task",
		CreatedMs: 1000,
	}
	// Tag unrelated terminal inputs with another request ID so FindStartPromptInput doesn't mistake them for PendingStartPrompt.
	otherOrigin := &v1.Origin{Kind: v1.OriginKind_ORIGIN_KIND_CLIENT, DeviceId: "dev-self", RequestId: "other-req"}
	in := world.SessionSnapshot{
		Found:        true,
		Session:      baseSession(v1.SessionStatus_SESSION_STATUS_RUNNING),
		ThisDeviceID: "dev-self",
		DeviceNames:  map[string]string{"dev-ipad": "iPad"},
		Conn:         lists.ConnConnected,
		Machine: &lists.Machine{
			ID:     "m1",
			Online: true,
			Meta: &v1.MachineMeta{
				Hostname:        "Mac",
				ProtocolVersion: sync.PeerVersion,
			},
		},
		Projection: &projection.State{
			Running: true,
			PendingInputs: []*projection.PendingInput{
				{RequestId: "p1", Text: "paused one", Mode: v1.SendMode_SEND_MODE_QUEUE, Paused: true},
				{RequestId: "p2", Text: "paused two", Mode: v1.SendMode_SEND_MODE_QUEUE, Paused: true},
				{RequestId: "q1", Text: "queued one", Mode: v1.SendMode_SEND_MODE_QUEUE},
				{RequestId: "q2", Text: "queued two", Mode: v1.SendMode_SEND_MODE_QUEUE},
				{RequestId: "s1", Text: "steer one", Mode: v1.SendMode_SEND_MODE_STEER},
			},
			Inputs: []*projection.InputProjection{
				{
					RequestId: "f1",
					Status:    v1.InputStatus_INPUT_STATUS_FAILED,
					Accepted:  &projection.AcceptedInput{Origin: otherOrigin},
					Detail:    &v1.InputState{RequestId: "f1", Status: v1.InputStatus_INPUT_STATUS_FAILED, Reason: "image_not_recognized", Text: "bad img"},
				},
				{
					RequestId: "u1",
					Status:    v1.InputStatus_INPUT_STATUS_UNCONFIRMED,
					Accepted:  &projection.AcceptedInput{Origin: otherOrigin},
					Detail:    &v1.InputState{RequestId: "u1", Status: v1.InputStatus_INPUT_STATUS_UNCONFIRMED, Text: "maybe sent"},
				},
			},
		},
	}

	st := screens.NewState(nil)
	st.Cal.NowMs = 1_791_078_060_000
	in.Machine.LastSeenMs = st.Cal.NowMs

	vm := screens.BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, ui)
	tray := vm.GetComposer().GetPendingTray()
	// Groups expected here: FAILED, UNSURE, WAIT_READY, STEER, QUEUE, PAUSED (WAIT_ANSWER below).
	wantOrder := []corev1.SessionTrayGroupKind{
		corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_FAILED,
		corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_UNSURE,
		corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_WAIT_READY,
		corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_STEER,
		corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_QUEUE,
		corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_PAUSED,
	}
	if len(tray.GetGroups()) != len(wantOrder) {
		t.Fatalf("expected %d groups, got %d: %+v", len(wantOrder), len(tray.GetGroups()), tray.GetGroups())
	}
	for i, kind := range wantOrder {
		if tray.GetGroups()[i].GetKind() != kind {
			t.Fatalf("group[%d] expected %v, got %v", i, kind, tray.GetGroups()[i].GetKind())
		}
	}
	// Check tones, counts, single vs plural headers, cancel_all, and action flags.
	gFailed := tray.GetGroups()[0]
	if gFailed.GetTone() != corev1.SessionTrayTone_SESSION_TRAY_TONE_RED || gFailed.GetHeaderText().GetKey() != text.KeyQueueGroupFailed {
		t.Fatalf("unexpected failed group: %+v", gFailed)
	}
	if fItem := gFailed.GetItems()[0]; fItem.GetReasonText().GetKey() != text.KeyComposerImagesUnrecognized || !fItem.GetCanRetry() || !fItem.GetCanCancel() || !fItem.GetCanRestore() {
		t.Fatalf("unexpected failed item: %+v", fItem)
	}
	gUnsure := tray.GetGroups()[1]
	if gUnsure.GetTone() != corev1.SessionTrayTone_SESSION_TRAY_TONE_ORANGE || gUnsure.GetItems()[0].GetCanCancel() || !gUnsure.GetItems()[0].GetCanOpenTerminal() || !gUnsure.GetItems()[0].GetCanIgnore() {
		t.Fatalf("unexpected unsure item: %+v", gUnsure)
	}
	gSteer := tray.GetGroups()[3]
	if !gSteer.GetItems()[0].GetShowSpinner() || gSteer.GetItems()[0].GetCanPromote() || !gSteer.GetItems()[0].GetCanRestore() {
		t.Fatalf("unexpected steer item: %+v", gSteer.GetItems()[0])
	}
	gQueue := tray.GetGroups()[4]
	if gQueue.GetHeaderText().GetKey() != text.KeyQueueGroupCount || gQueue.GetCanCancelAll() {
		t.Fatalf("unexpected queue header: %+v", gQueue)
	}
	if gQueue.GetItems()[0].GetQueueNumber() != 1 || gQueue.GetItems()[1].GetQueueNumber() != 2 || !gQueue.GetItems()[0].GetCanPromote() {
		t.Fatalf("unexpected queue items: %+v", gQueue.GetItems())
	}
	gPaused := tray.GetGroups()[5]
	if !gPaused.GetCanCancelAll() || !gPaused.GetItems()[0].GetCanResume() || !gPaused.GetItems()[0].GetCanCancel() {
		t.Fatalf("unexpected paused group: %+v", gPaused)
	}
	if tray.GetTotalCount() != 8 || tray.GetFailedCount() != 2 {
		t.Fatalf("expected total=8 failed=2, got total=%d failed=%d", tray.GetTotalCount(), tray.GetFailedCount())
	}

	// WAIT_ANSWER + composer placeholder check when approval is active.
	ui.PendingStartPrompt = nil
	in.Projection.Approvals = []*projection.PendingApproval{{ApprovalId: "ap-1", Request: &v1.ApprovalRequested{ApprovalId: "ap-1", ToolName: "Bash", Command: "rm -rf"}}}
	vmAsk := screens.BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, ui)
	if vmAsk.GetComposer().GetPlaceholder().GetKey() != text.KeyComposerAnswerFirstPlaceholder {
		t.Fatalf("expected answer_first_placeholder, got %+v", vmAsk.GetComposer().GetPlaceholder())
	}
	var foundWaitAnswer bool
	for _, g := range vmAsk.GetComposer().GetPendingTray().GetGroups() {
		if g.GetKind() == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_WAIT_ANSWER {
			foundWaitAnswer = true
			if g.GetItems()[0].GetRequestId() != "s1" {
				t.Fatalf("expected steer item in WAIT_ANSWER, got %+v", g.GetItems())
			}
		}
	}
	if !foundWaitAnswer {
		t.Fatalf("expected WAIT_ANSWER group when approval is pending")
	}

	in.Projection.Inputs[0].Status = v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL
	vmUnsure := screens.BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s1"}, ui)
	var foundNeedsTerm bool
	for _, it := range vmUnsure.GetComposer().GetPendingTray().GetOrderedItems() {
		if it.GetRequestId() == "f1" {
			foundNeedsTerm = true
			if it.GetGroup() != corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_UNSURE ||
				it.GetTone() != corev1.SessionTrayTone_SESSION_TRAY_TONE_ORANGE ||
				!it.GetCanOpenTerminal() || !it.GetCanIgnore() || it.GetCanCancel() || it.GetCanRetry() {
				t.Fatalf("expected NEEDS_TERMINAL in UNSURE orange without cancel/retry, got %+v", it)
			}
		}
	}
	if !foundNeedsTerm {
		t.Fatalf("expected NEEDS_TERMINAL item f1 in pending tray")
	}
}

func sendDraftMsg(t *testing.T, c *Core, now int64, sessID, msgText string, mode v1.SendMode) *corev1.EffectBatch {
	t.Helper()
	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: sessID}
	c.Dispatch(&corev1.Event{
		NowMs:  now,
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftOpen{DraftOpen: &corev1.DraftOpenAction{Scope: scope}}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs:  now,
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: msgText}}}},
	})
	return c.Dispatch(&corev1.Event{
		NowMs: now,
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSendSession{
			DraftSendSession: &corev1.DraftSendSessionAction{SessionId: sessID, Mode: mode},
		}}},
	})
}

func TestCodexSteerVisibilityGraceAndNonCodexImmediate(t *testing.T) {
	c, sessID := bootstrapTrayApp(t, v1.Agent_AGENT_CODEX, v1.SessionStatus_SESSION_STATUS_RUNNING, true)

	// Send steer at t=1_791_078_060_100: must stay hidden until t+1000ms.
	sendBatch := sendDraftMsg(t, c, 1_791_078_060_100, sessID, "focus auth", v1.SendMode_SEND_MODE_STEER)
	graceTimer := findScheduleTimer(sendBatch, corev1.TimerKind_TIMER_KIND_SESSION_STEER_GRACE)
	if graceTimer == nil || graceTimer.DelayMs != 1000 {
		t.Fatalf("expected 1000ms steer grace timer, got %+v", graceTimer)
	}
	dcs := extractSendCommands(sendBatch)
	if len(dcs) != 1 {
		t.Fatalf("expected 1 Send command, got %d", len(dcs))
	}
	steerReqID := dcs[0].cmd.GetSend().GetRequestId()
	dispatchExecutedOutcome(c, 1_791_078_060_120, dcs[0], "")
	appendStreamEvents(c, sessID, 1_791_078_060_130, []*v1.Event{
		{
			Seq: 2,
			Kind: &v1.Event_InputState{
				InputState: &v1.InputState{RequestId: steerReqID, Status: v1.InputStatus_INPUT_STATUS_QUEUED, Text: "focus auth", Mode: v1.SendMode_SEND_MODE_STEER},
			},
		},
	})

	// Before 1000ms elapses, Codex steer is hidden from tray to avoid flash.
	vmBefore := viewSession(t, c, sessID)
	if vmBefore.GetComposer().GetPlaceholder().GetKey() != text.KeyComposerRunningPlaceholder {
		t.Fatalf("expected running_placeholder, got %+v", vmBefore.GetComposer().GetPlaceholder())
	}
	if vmBefore.GetComposer().GetPendingTray().GetTotalCount() != 0 {
		t.Fatalf("expected Codex steer hidden during 1s grace window, got %+v", vmBefore.GetComposer().GetPendingTray())
	}

	// Send QUEUE item on Codex: appears immediately without 1s delay.
	qBatch := sendDraftMsg(t, c, 1_791_078_060_200, sessID, "afterwards", v1.SendMode_SEND_MODE_QUEUE)
	if findScheduleTimer(qBatch, corev1.TimerKind_TIMER_KIND_SESSION_STEER_GRACE) != nil {
		t.Fatalf("did not expect steer grace timer for QUEUE mode")
	}
	if viewSession(t, c, sessID).GetComposer().GetPendingTray().GetTotalCount() != 1 {
		t.Fatalf("expected QUEUE item visible immediately")
	}

	// Timer fires at t+1000ms -> Codex steer becomes visible in STEER group.
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_100,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_TimerFired{
			TimerFired: &corev1.TimerFiredEvent{
				TimerId: graceTimer.TimerId,
				Kind:    corev1.TimerKind_TIMER_KIND_SESSION_STEER_GRACE,
				Key:     sessID,
			},
		}}},
	})
	vmAfter := viewSession(t, c, sessID)
	if vmAfter.GetComposer().GetPendingTray().GetTotalCount() != 2 {
		t.Fatalf("expected both STEER and QUEUE visible after grace timer, got %+v", vmAfter.GetComposer().GetPendingTray())
	}
	if vmAfter.GetComposer().GetPendingTray().GetGroups()[0].GetKind() != corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_STEER {
		t.Fatalf("expected STEER group first, got %+v", vmAfter.GetComposer().GetPendingTray().GetGroups())
	}
}

func TestPromoteTrayItemThreeOutcomes(t *testing.T) {
	// Test all 3 promote outcomes: (1) cancel fails, (2) cancel+resend succeed, (3) cancel succeeds + resend fails.
	c, sessID := bootstrapTrayApp(t, v1.Agent_AGENT_CLAUDE, v1.SessionStatus_SESSION_STATUS_RUNNING, true)

	// Submit queued text message (t-id-ab / etc. will come from entropy).
	sBatch := sendDraftMsg(t, c, 1_791_078_060_100, sessID, "promote me", v1.SendMode_SEND_MODE_QUEUE)
	dcs := extractSendCommands(sBatch)
	origReqID := dcs[0].cmd.GetSend().GetRequestId()
	dispatchExecutedOutcome(c, 1_791_078_060_110, dcs[0], "")
	appendStreamEvents(c, sessID, 1_791_078_060_120, []*v1.Event{
		{
			Seq: 2,
			Kind: &v1.Event_InputState{
				InputState: &v1.InputState{RequestId: origReqID, Status: v1.InputStatus_INPUT_STATUS_QUEUED, Text: "promote me", Mode: v1.SendMode_SEND_MODE_QUEUE},
			},
		},
	})

	// 1. Promote -> CancelInput FAILS: item remains in QUEUE with cancel_failed reason, NO Send dispatched.
	p1 := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_060_200,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionPromoteTrayItem{
			SessionPromoteTrayItem: &corev1.SessionTrayItemAction{SessionId: sessID, RequestId: origReqID},
		}}},
	})
	cancelCmds1 := extractCancelCommands(p1)
	if len(cancelCmds1) != 1 {
		t.Fatalf("expected 1 CancelInput command on promote, got %+v", cancelCmds1)
	}
	// While canceling, row activity is CANCELING and actions disabled.
	vmCanceling := viewSession(t, c, sessID)
	rowC := vmCanceling.GetComposer().GetPendingTray().GetOrderedItems()[0]
	if rowC.GetActivityText().GetKey() != text.KeyQueueCanceling || rowC.GetHasExpandActions() || rowC.GetCanPromote() || rowC.GetCanCancel() {
		t.Fatalf("expected CANCELING row with locked actions, got %+v", rowC)
	}
	failCancelBatch := dispatchExecutedOutcome(c, 1_791_078_060_210, cancelCmds1[0], "already_submitted")
	if cmds := extractSendCommands(failCancelBatch); len(cmds) != 0 {
		t.Fatalf("must NOT resend when CancelInput fails, got %+v", cmds)
	}
	rowFail := viewSession(t, c, sessID).GetComposer().GetPendingTray().GetOrderedItems()[0]
	if rowFail.GetGroup() != corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_QUEUE || rowFail.GetReasonText().GetKey() != text.KeyQueueCancelFailed || !rowFail.GetCanPromote() {
		t.Fatalf("expected QUEUE row with cancel_failed and promotable again, got %+v", rowFail)
	}

	// 2 & 3. Promote -> CancelInput SUCCEEDS -> dispatches STEER Send; then test Send failing -> lands in FAILED.
	p2 := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_060_300,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionPromoteTrayItem{
			SessionPromoteTrayItem: &corev1.SessionTrayItemAction{SessionId: sessID, RequestId: origReqID},
		}}},
	})
	cancelCmds2 := extractCancelCommands(p2)
	okCancelBatch := dispatchExecutedOutcome(c, 1_791_078_060_310, cancelCmds2[0], "")
	resendCmds := extractSendCommands(okCancelBatch)
	if len(resendCmds) != 1 {
		t.Fatalf("expected 1 STEER Send after CancelInput succeeds, got %+v", resendCmds)
	}
	sr := resendCmds[0].cmd.GetSend()
	if sr.GetMode() != v1.SendMode_SEND_MODE_STEER || sr.GetText() != "promote me" {
		t.Fatalf("unexpected promoted Send payload: %+v", sr)
	}
	// While resend is in flight, row is in STEER with SENDING activity.
	rowSending := viewSession(t, c, sessID).GetComposer().GetPendingTray().GetOrderedItems()[0]
	if rowSending.GetGroup() != corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_STEER || rowSending.GetActivityText().GetKey() != text.KeyQueueResuming {
		t.Fatalf("expected STEER SENDING row after promote, got %+v", rowSending)
	}

	// Case 3 sub-check: promoted Send fails -> lands in FAILED with retry & restore.
	dispatchExecutedOutcome(c, 1_791_078_060_320, resendCmds[0], "write_failed")
	rowFailed := viewSession(t, c, sessID).GetComposer().GetPendingTray().GetOrderedItems()[0]
	if rowFailed.GetGroup() != corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_FAILED ||
		!rowFailed.GetCanRetry() || !rowFailed.GetCanRestore() ||
		rowFailed.GetReasonText().GetKey() != text.KeyComposerWriteFailed {
		t.Fatalf("expected FAILED retriable row after promoted send fails, got %+v", rowFailed)
	}
}

func TestRestoreCancelAllNoUndoAndReplaceDraft(t *testing.T) {
	c, sessID := bootstrapTrayApp(t, v1.Agent_AGENT_CLAUDE, v1.SessionStatus_SESSION_STATUS_RUNNING, true)

	// Populate one paused message WITH attachments and one text-only paused message via stream events.
	appendStreamEvents(c, sessID, 1_791_078_060_140, []*v1.Event{
		{
			Seq: 2,
			Kind: &v1.Event_InputState{
				InputState: &v1.InputState{RequestId: "att-1", Status: v1.InputStatus_INPUT_STATUS_QUEUED, Text: "check screenshot", Mode: v1.SendMode_SEND_MODE_QUEUE, ImageIds: []string{"img-1"}, Paused: true},
			},
		},
		{
			Seq: 3,
			Kind: &v1.Event_InputState{
				InputState: &v1.InputState{RequestId: "txt-2", Status: v1.InputStatus_INPUT_STATUS_QUEUED, Text: "second paused", Mode: v1.SendMode_SEND_MODE_QUEUE, Paused: true},
			},
		},
	})

	// CancelAllPaused -> cancels both immediately with NO 5s Undo bar or timer.
	cancelAllBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_060_200,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionCancelAllPaused{
			SessionCancelAllPaused: &corev1.SessionTraySessionAction{SessionId: sessID},
		}}},
	})
	cCmds := extractCancelCommands(cancelAllBatch)
	if len(cCmds) != 2 {
		t.Fatalf("expected 2 CancelInput commands for CancelAllPaused, got %d", len(cCmds))
	}
	if u1Batch := dispatchExecutedOutcome(c, 1_791_078_060_210, cCmds[0], ""); findScheduleTimer(u1Batch, corev1.TimerKind_TIMER_KIND_SESSION_UNDO) != nil {
		t.Fatalf("did not expect undo timer scheduled on delete")
	}
	if u2Batch := dispatchExecutedOutcome(c, 1_791_078_060_220, cCmds[1], ""); findScheduleTimer(u2Batch, corev1.TimerKind_TIMER_KIND_SESSION_UNDO) != nil {
		t.Fatalf("did not expect undo timer scheduled on delete")
	}
	appendStreamEvents(c, sessID, 1_791_078_060_230, []*v1.Event{
		{Seq: 4, Kind: &v1.Event_InputState{InputState: &v1.InputState{RequestId: "att-1", Status: v1.InputStatus_INPUT_STATUS_CANCELED}}},
		{Seq: 5, Kind: &v1.Event_InputState{InputState: &v1.InputState{RequestId: "txt-2", Status: v1.InputStatus_INPUT_STATUS_CANCELED}}},
	})

	vmAfter := viewSession(t, c, sessID)
	if len(vmAfter.GetTimeline().GetItems()) != 1 {
		t.Fatalf("non-exited cancellations must NOT add timeline notices, got %+v", vmAfter.GetTimeline().GetItems())
	}
	if vmAfter.GetComposer().GetPendingTray().GetUndo().GetVisible() {
		t.Fatalf("expected no undo bar after delete, got %+v", vmAfter.GetComposer().GetPendingTray().GetUndo())
	}
	if ids := vmAfter.GetComposer().GetRetainedAttachmentRequestIds(); len(ids) != 0 {
		t.Fatalf("expected no retained attachments after delete, got %+v", ids)
	}

	// Simulate a queued item and verify CancelInput failure vs success on SessionRestoreTrayItem (merge & replace).
	appendStreamEvents(c, sessID, 1_791_078_061_120, []*v1.Event{
		{Seq: 6, Kind: &v1.Event_InputState{InputState: &v1.InputState{RequestId: "queued-txt-2", Status: v1.InputStatus_INPUT_STATUS_QUEUED, Text: "restore me", Mode: v1.SendMode_SEND_MODE_QUEUE}}},
		{Seq: 7, Kind: &v1.Event_InputState{InputState: &v1.InputState{RequestId: "queued-txt-3", Status: v1.InputStatus_INPUT_STATUS_QUEUED, Text: "replace me", Mode: v1.SendMode_SEND_MODE_QUEUE}}},
	})
	scope := &corev1.DraftScope{Kind: corev1.DraftScopeKind_DRAFT_SCOPE_KIND_SESSION, Id: sessID}
	c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_130,
		Domain: &corev1.Event_Media{Media: &corev1.MediaEvent{Event: &corev1.MediaEvent_DraftSetText{
			DraftSetText: &corev1.DraftSetTextAction{Scope: scope, Text: "existing draft"},
		}}},
	})
	restoreFailBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_150,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRestoreTrayItem{
			SessionRestoreTrayItem: &corev1.SessionTrayItemAction{SessionId: sessID, RequestId: "queued-txt-2"},
		}}},
	})
	rCmd := extractCancelCommands(restoreFailBatch)[0]
	// Cancel fails -> NO SessionRestoreComposerEffect emitted!
	if effs := dispatchExecutedOutcome(c, 1_791_078_061_160, rCmd, "busy").GetEffects(); hasRestoreEffect(effs) {
		t.Fatalf("must NOT restore composer when CancelInput fails")
	}
	// Restore retry with ReplaceDraft=false merges with existing draft text.
	restoreOkBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_200,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRestoreTrayItem{
			SessionRestoreTrayItem: &corev1.SessionTrayItemAction{SessionId: sessID, RequestId: "queued-txt-2", ReplaceDraft: false},
		}}},
	})
	restoreSettled := dispatchExecutedOutcome(c, 1_791_078_061_210, extractCancelCommands(restoreOkBatch)[0], "")
	if !hasRestoreEffect(restoreSettled.GetEffects()) {
		t.Fatalf("expected SessionRestoreComposerEffect after CancelInput succeeded")
	}
	if got := viewSession(t, c, sessID).GetComposer().GetDraft().GetText(); got != "existing draft\nrestore me" {
		t.Fatalf("expected merged draft text %q, got %q", "existing draft\nrestore me", got)
	}

	// Restore with ReplaceDraft=true replaces existing draft text cleanly.
	replaceBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_250,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionRestoreTrayItem{
			SessionRestoreTrayItem: &corev1.SessionTrayItemAction{SessionId: sessID, RequestId: "queued-txt-3", ReplaceDraft: true},
		}}},
	})
	replaceSettled := dispatchExecutedOutcome(c, 1_791_078_061_260, extractCancelCommands(replaceBatch)[0], "")
	if !hasRestoreEffect(replaceSettled.GetEffects()) {
		t.Fatalf("expected SessionRestoreComposerEffect after ReplaceDraft cancel succeeded")
	}
	if got := viewSession(t, c, sessID).GetComposer().GetDraft().GetText(); got != "replace me" {
		t.Fatalf("expected replaced draft text %q, got %q", "replace me", got)
	}

	// Deleting a local failed item immediately removes it with NO undo bar.
	cFail := sendDraftMsg(t, c, 1_791_078_061_300, sessID, "fail local", v1.SendMode_SEND_MODE_QUEUE)
	failDc := extractSendCommands(cFail)[0]
	failReqID := failDc.cmd.GetSend().GetRequestId()
	dispatchExecutedOutcome(c, 1_791_078_061_310, failDc, "write_failed")
	cancelLocalBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_061_320,
		Domain: &corev1.Event_Session{Session: &corev1.SessionEvent{Event: &corev1.SessionEvent_SessionCancelTrayItem{
			SessionCancelTrayItem: &corev1.SessionTrayItemAction{SessionId: sessID, RequestId: failReqID},
		}}},
	})
	if findScheduleTimer(cancelLocalBatch, corev1.TimerKind_TIMER_KIND_SESSION_UNDO) != nil {
		t.Fatalf("did not expect undo timer on local failed delete")
	}
	vmExp := viewSession(t, c, sessID)
	if vmExp.GetComposer().GetPendingTray().GetUndo().GetVisible() {
		t.Fatalf("expected no undo bar after deleting local failed item")
	}
}

func TestRunningSendPrefAntigravityImagesAndInputWait(t *testing.T) {
	st := screens.NewState(nil)
	st.Cal.NowMs = 1_791_078_060_000
	ls := &lists.Session{
		ID:        "s-agy",
		MachineID: "m1",
		Info: &v1.Session{
			Id:        "s-agy",
			Agent:     v1.Agent_AGENT_ANTIGRAVITY,
			Status:    v1.SessionStatus_SESSION_STATUS_RUNNING,
			InputWait: "draft",
		},
	}
	draftWithImage := &corev1.AttachmentDraftView{
		Images: []*corev1.AttachmentDraftItemView{{ItemId: "img-1"}},
	}
	st.DraftViewFn = func(_ *corev1.DraftScope) *corev1.AttachmentDraftView { return draftWithImage }
	in := world.SessionSnapshot{
		Found:        true,
		Loaded:       true,
		Conn:         lists.ConnConnected,
		Machine:      &lists.Machine{ID: "m1", Online: true},
		Session:      ls,
		ThisDeviceID: "dev-self",
		Projection: &projection.State{
			Running: true,
			PendingInputs: []*projection.PendingInput{
				// Held by CLI: must NOT get InputWait("draft").
				{RequestId: "held-1", Text: "already in cli", Mode: v1.SendMode_SEND_MODE_STEER, Held: true},
				// First daemon-queued non-held steer: MUST get InputWait("draft") and ShowSpinner=false.
				{RequestId: "steer-head", Text: "waiting on terminal draft", Mode: v1.SendMode_SEND_MODE_STEER},
				// Second daemon-queued steer: must NOT duplicate InputWait.
				{RequestId: "steer-2", Text: "second steer", Mode: v1.SendMode_SEND_MODE_STEER},
				// Queued image item during running Antigravity turn: ImagesWaitIdle=true, CanPromote=false.
				{RequestId: "q-img", Text: "image queued", Mode: v1.SendMode_SEND_MODE_QUEUE},
			},
			Inputs: []*projection.InputProjection{
				{RequestId: "q-img", Accepted: &projection.AcceptedInput{Text: "image queued", ImageIds: []string{"im-1"}}},
			},
		},
	}
	ui := screens.NewSessionUIState()
	ui.LocalContents["q-img"] = &screens.LocalSentContent{RequestID: "q-img", Text: "image queued", ImageIDs: []string{"im-1"}}

	vm := screens.BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s-agy"}, ui)
	comp := vm.GetComposer()
	if !comp.GetImagesWaitIdle() || comp.GetImagesWaitIdleText().GetKey() != text.KeyComposerImagesWaitIdleNote {
		t.Fatalf("expected ImagesWaitIdle notice for running Antigravity image draft, got %+v", comp)
	}
	if comp.GetDefaultSendMode() != v1.SendMode_SEND_MODE_QUEUE || comp.GetAlternateSendMode() != v1.SendMode_SEND_MODE_UNSPECIFIED {
		t.Fatalf("expected QUEUE default and no alternate mode for Antigravity image draft, got default=%v alt=%v", comp.GetDefaultSendMode(), comp.GetAlternateSendMode())
	}
	if comp.GetPlaceholder().GetKey() != text.KeyComposerRunningQueuePlaceholder {
		t.Fatalf("expected running_queue_placeholder, got %+v", comp.GetPlaceholder())
	}

	byID := map[string]*corev1.SessionTrayItemView{}
	for _, it := range comp.GetPendingTray().GetOrderedItems() {
		byID[it.GetRequestId()] = it
	}
	if !byID["held-1"].GetIsHeld() || byID["held-1"].GetStatusText().GetKey() != text.KeyQueueStatusSteer || !byID["held-1"].GetShowSpinner() {
		t.Fatalf("expected held-1 to be held with normal steer status, got %+v", byID["held-1"])
	}
	if byID["steer-head"].GetIsHeld() || byID["steer-head"].GetStatusText().GetKey() != text.KeyQueueWaitTerminalDraft || byID["steer-head"].GetShowSpinner() {
		t.Fatalf("expected steer-head to show terminal draft wait without spinner, got %+v", byID["steer-head"])
	}
	if byID["steer-2"].GetStatusText().GetKey() != text.KeyQueueStatusSteer || !byID["steer-2"].GetShowSpinner() {
		t.Fatalf("expected steer-2 not to duplicate wait reason, got %+v", byID["steer-2"])
	}
	if !byID["q-img"].GetImagesWaitIdle() || byID["q-img"].GetCanPromote() || byID["q-img"].GetStatusText().GetKey() != text.KeyQueueStatusImageWaitIdle {
		t.Fatalf("expected q-img to report ImagesWaitIdle without CanPromote, got %+v", byID["q-img"])
	}

	// Text-only draft with device preference = QUEUE -> DefaultSendMode=QUEUE, AlternateSendMode=STEER.
	st.DraftViewFn = func(_ *corev1.DraftScope) *corev1.AttachmentDraftView { return &corev1.AttachmentDraftView{} }
	st.RunningSendMode = corev1.RunningSendPreference_RUNNING_SEND_PREFERENCE_QUEUE
	vmQ := screens.BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s-agy"}, ui)
	if vmQ.GetComposer().GetDefaultSendMode() != v1.SendMode_SEND_MODE_QUEUE ||
		vmQ.GetComposer().GetAlternateSendMode() != v1.SendMode_SEND_MODE_STEER ||
		vmQ.GetComposer().GetPlaceholder().GetKey() != text.KeyComposerRunningQueuePlaceholder {
		t.Fatalf("expected QUEUE pref with STEER alternate, got %+v", vmQ.GetComposer())
	}

	// Text-only draft with device preference = STEER -> DefaultSendMode=STEER, AlternateSendMode=QUEUE.
	st.RunningSendMode = corev1.RunningSendPreference_RUNNING_SEND_PREFERENCE_STEER
	vmS := screens.BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s-agy"}, ui)
	if vmS.GetComposer().GetDefaultSendMode() != v1.SendMode_SEND_MODE_STEER ||
		vmS.GetComposer().GetAlternateSendMode() != v1.SendMode_SEND_MODE_QUEUE ||
		vmS.GetComposer().GetPlaceholder().GetKey() != text.KeyComposerRunningPlaceholder {
		t.Fatalf("expected STEER pref with QUEUE alternate, got %+v", vmS.GetComposer())
	}

	// End-to-end SetRunningSendPrefEvent dispatch updates SettingsViewModel, SessionComposerView, and emits PersistClientPrefsEffect.
	c, sessID := bootstrapTrayApp(t, v1.Agent_AGENT_ANTIGRAVITY, v1.SessionStatus_SESSION_STATUS_RUNNING, true)
	prefBatch := c.Dispatch(&corev1.Event{
		NowMs: 1_791_078_060_500,
		Domain: &corev1.Event_Settings{Settings: &corev1.SettingsEvent{Event: &corev1.SettingsEvent_SetRunningSendPref{
			SetRunningSendPref: &corev1.SetRunningSendPrefEvent{Mode: corev1.RunningSendPreference_RUNNING_SEND_PREFERENCE_QUEUE},
		}}},
	})
	var persisted corev1.RunningSendPreference
	var renderedSession bool
	for _, eff := range prefBatch.GetEffects() {
		if p := eff.GetStorage().GetPersistClientPrefs(); p != nil {
			persisted = p.GetRunningSendMode()
		}
		for _, sc := range eff.GetLifecycle().GetRender().GetScreens() {
			if sc == corev1.ScreenTarget_SCREEN_TARGET_SESSION {
				renderedSession = true
			}
		}
	}
	if persisted != corev1.RunningSendPreference_RUNNING_SEND_PREFERENCE_QUEUE || !renderedSession {
		t.Fatalf("expected PersistClientPrefs(QUEUE) and session render, persisted=%v renderedSession=%v", persisted, renderedSession)
	}
	setVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Settings{Settings: &corev1.SettingsScreenRequest{}}})
	if err != nil || setVM.GetSettings().GetRunningSendMode() != corev1.RunningSendPreference_RUNNING_SEND_PREFERENCE_QUEUE {
		t.Fatalf("expected SettingsViewModel.RunningSendMode=QUEUE, got %v (err=%v)", setVM.GetSettings().GetRunningSendMode(), err)
	}
	if vmSess := viewSession(t, c, sessID); vmSess.GetComposer().GetDefaultSendMode() != v1.SendMode_SEND_MODE_QUEUE ||
		vmSess.GetComposer().GetAlternateSendMode() != v1.SendMode_SEND_MODE_STEER {
		t.Fatalf("expected session composer to follow QUEUE pref, got %+v", vmSess.GetComposer())
	}
}

func TestForeignScheduledOfflineAndAntigravityConstraints(t *testing.T) {
	st := screens.NewState(nil)
	st.Cal.NowMs = 1_791_078_060_000
	ls := &lists.Session{
		ID:        "s-misc",
		MachineID: "m1",
		Info:      &v1.Session{Id: "s-misc", Agent: v1.Agent_AGENT_ANTIGRAVITY, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
	}
	in := world.SessionSnapshot{
		Found:        true,
		Session:      ls,
		ThisDeviceID: "dev-self",
		Conn:         lists.ConnOffline, // offline!
		Machine:      &lists.Machine{ID: "m1", Online: false, Meta: &v1.MachineMeta{Hostname: "Mac"}},
		Projection: &projection.State{
			Running: true,
			PendingInputs: []*projection.PendingInput{
				{
					RequestId: "foreign-redacted",
					Text:      "",
					Mode:      v1.SendMode_SEND_MODE_QUEUE,
					Origin:    &v1.Origin{Kind: v1.OriginKind_ORIGIN_KIND_CLIENT, DeviceId: "dev-ipad"},
				},
				{
					RequestId: "foreign-att",
					Text:      "see attachment",
					Mode:      v1.SendMode_SEND_MODE_QUEUE,
					Origin:    &v1.Origin{Kind: v1.OriginKind_ORIGIN_KIND_CLIENT, DeviceId: "dev-ipad"},
					Files:     []*v1.SentFile{{FileId: "f1", Name: "a.png"}},
				},
				{
					RequestId: "sched-1",
					Text:      "nightly check",
					Mode:      v1.SendMode_SEND_MODE_QUEUE,
					Origin:    &v1.Origin{Kind: v1.OriginKind_ORIGIN_KIND_SYSTEM, ScheduledTaskId: "task-1"},
				},
			},
			Inputs: []*projection.InputProjection{
				{
					RequestId: "sched-1",
					Status:    v1.InputStatus_INPUT_STATUS_QUEUED,
					Accepted:  &projection.AcceptedInput{Text: "nightly check", TimeMs: 1_791_078_060_000, Origin: &v1.Origin{Kind: v1.OriginKind_ORIGIN_KIND_SYSTEM, ScheduledTaskId: "task-1"}},
				},
			},
		},
	}

	vm := screens.BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s-misc"}, screens.NewSessionUIState())
	comp := vm.GetComposer()
	if !comp.GetSupportsQueueMode() {
		t.Fatalf("expected supports_queue_mode=true for Antigravity")
	}
	tray := comp.GetPendingTray()
	if !tray.GetOffline() || len(tray.GetOrderedItems()) != 3 {
		t.Fatalf("expected offline tray with 3 items, got %+v", tray)
	}
	r0, r1, r2 := tray.GetOrderedItems()[0], tray.GetOrderedItems()[1], tray.GetOrderedItems()[2]
	if !r0.GetForeignDimmed() || r0.GetCanPromote() || r0.GetCanRestore() || !r0.GetNetworkActionsDisabled() {
		t.Fatalf("unexpected redacted foreign row: %+v", r0)
	}
	if r1.GetCanPromote() || r1.GetCanRestore() || !r1.GetNetworkActionsDisabled() {
		t.Fatalf("unexpected foreign attachment row without local record: %+v", r1)
	}
	if r2.GetSourceLabel().GetKey() != text.KeyQueueScheduledTime {
		t.Fatalf("expected scheduled_time source label, got %+v", r2.GetSourceLabel())
	}
	if !r2.GetCanPromote() {
		t.Fatalf("expected Antigravity queued row with readable text to allow CanPromote, got %+v", r2)
	}

	// Agents without SteersDuringTurn (e.g. unknown agent) must keep SupportsQueueMode=false and CanPromote=false.
	unknownSnap := in
	unknownSnap.Session = &lists.Session{
		ID:        "s-misc",
		MachineID: "m1",
		Info:      &v1.Session{Id: "s-misc", Agent: v1.Agent(999), Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
	}
	unknownVM := screens.BuildSessionView(unknownSnap, st, &corev1.SessionScreenRequest{SessionId: "s-misc"}, screens.NewSessionUIState())
	if unknownVM.GetComposer().GetSupportsQueueMode() {
		t.Fatalf("expected supports_queue_mode=false for unknown agent")
	}
	if unknownItems := unknownVM.GetComposer().GetPendingTray().GetOrderedItems(); len(unknownItems) != 3 || unknownItems[2].GetCanPromote() {
		t.Fatalf("expected unknown agent queued row to disable CanPromote, got %+v", unknownItems)
	}
}

func TestPendingTrayBodyCollapseAndActionAvailability(t *testing.T) {
	makeSnap := func(online bool, pending []*projection.PendingInput, inputs []*projection.InputProjection, ui *screens.SessionUIState) *corev1.SessionPendingTrayView {
		st := screens.NewState(nil)
		conn := lists.ConnOffline
		if online {
			conn = lists.ConnConnected
		}
		st.World.Connection = conn
		ls := &lists.Session{
			ID:        "s-rules",
			MachineID: "m1",
			Info:      &v1.Session{Id: "s-rules", Agent: v1.Agent_AGENT_CLAUDE, Status: v1.SessionStatus_SESSION_STATUS_RUNNING},
		}
		in := world.SessionSnapshot{
			Found:        true,
			LiveLoaded:   true,
			ThisDeviceID: "dev-self",
			Conn:         conn,
			Machine:      &lists.Machine{ID: "m1", Online: online, Meta: &v1.MachineMeta{Hostname: "Mac"}},
			Session:      ls,
			Projection:   &projection.State{Running: true, PendingInputs: pending, Inputs: inputs},
		}
		if ui == nil {
			ui = screens.NewSessionUIState()
		}
		return screens.BuildSessionView(in, st, &corev1.SessionScreenRequest{SessionId: "s-rules"}, ui).GetComposer().GetPendingTray()
	}

	t.Run("body_text_and_collapse_threshold", func(t *testing.T) {
		ui := screens.NewSessionUIState()
		ui.Outgoing = []*screens.SessionOutgoingRecord{
			{RequestID: "file-only", SlotKey: "send:s-rules:file-only", State: screens.OutgoingFailed, FileIDs: []string{"f1"}},
			{RequestID: "img-only", SlotKey: "send:s-rules:img-only", State: screens.OutgoingFailed, ImageIDs: []string{"i1", "i2"}},
		}
		pending := []*projection.PendingInput{
			{RequestId: "foreign-empty", Mode: v1.SendMode_SEND_MODE_QUEUE},
			{RequestId: "text-1", Text: "hello world", Mode: v1.SendMode_SEND_MODE_QUEUE},
		}
		tray := makeSnap(true, pending, nil, ui)
		if tray.GetTotalCount() != 4 || tray.GetCollapsedVisibleCount() != 2 {
			t.Fatalf("expected 4 items collapsing to 2, got total=%d collapsed=%d", tray.GetTotalCount(), tray.GetCollapsedVisibleCount())
		}
		byID := map[string]*corev1.SessionTrayItemView{}
		for _, it := range tray.GetOrderedItems() {
			byID[it.GetRequestId()] = it
		}
		// File-only item leaves body_text empty (does not show "other message").
		if byID["file-only"].GetBodyText() != nil {
			t.Fatalf("expected nil BodyText for file-only item, got %+v", byID["file-only"].GetBodyText())
		}
		// Image-only item shows image.count.
		if got := byID["img-only"].GetBodyText(); got.GetKey() != text.KeyImageCount || got.GetArgs()[0].GetIntValue() != 2 {
			t.Fatalf("expected image.count(2), got %+v", got)
		}
		// Foreign empty item shows queue.other_message.
		if got := byID["foreign-empty"].GetBodyText().GetKey(); got != text.KeyQueueOtherMessage {
			t.Fatalf("expected queue.other_message for foreign empty, got %q", got)
		}
		// Plain text item preserves literal text.
		if got := byID["text-1"].GetBodyText().GetLiteral(); got != "hello world" {
			t.Fatalf("expected literal body, got %q", got)
		}

		// 3 items do not collapse.
		tray3 := makeSnap(true, pending[:1], nil, ui)
		if tray3.GetTotalCount() != 3 || tray3.GetCollapsedVisibleCount() != 3 {
			t.Fatalf("expected 3 items not to collapse, got total=%d collapsed=%d", tray3.GetTotalCount(), tray3.GetCollapsedVisibleCount())
		}
	})

	t.Run("offline_and_activity_action_gating", func(t *testing.T) {
		ui := screens.NewSessionUIState()
		ui.Outgoing = []*screens.SessionOutgoingRecord{
			{RequestID: "local-fail", SlotKey: "send:s-rules:local-fail", State: screens.OutgoingFailed, Text: "retry me"},
			{RequestID: "local-unsure", SlotKey: "send:s-rules:local-unsure", State: screens.OutgoingUnknown, Text: "maybe sent"},
			{RequestID: "local-resend", SlotKey: "send:s-rules:local-resend", State: screens.OutgoingSending, Resending: true, Text: "uploading"},
		}
		ui.Commands["cancel_input:s-rules:srv-canceling"] = &screens.SessionCommandRecord{Busy: true}
		pending := []*projection.PendingInput{
			{RequestId: "srv-paused-1", Text: "p1", Paused: true, Mode: v1.SendMode_SEND_MODE_QUEUE},
			{RequestId: "srv-paused-2", Text: "p2", Paused: true, Mode: v1.SendMode_SEND_MODE_QUEUE},
			{RequestId: "srv-canceling", Text: "c1", Mode: v1.SendMode_SEND_MODE_QUEUE},
		}
		tray := makeSnap(false, pending, nil, ui)
		byID := map[string]*corev1.SessionTrayItemView{}
		for _, it := range tray.GetOrderedItems() {
			byID[it.GetRequestId()] = it
		}

		// Unsure offline: open_terminal disabled, ignore stays visible (local dismiss), restore stays enabled (local).
		unsure := byID["local-unsure"]
		if !unsure.GetCanOpenTerminal() || !unsure.GetOpenTerminalDisabled() || !unsure.GetCanIgnore() || !unsure.GetHasExpandActions() || unsure.GetRestoreDisabled() {
			t.Fatalf("unexpected offline unsure flags: %+v", unsure)
		}
		// Local failed offline: retry disabled, cancel & restore remain enabled.
		fail := byID["local-fail"]
		if !fail.GetCanRetry() || !fail.GetRetryDisabled() || !fail.GetCanCancel() || fail.GetCancelDisabled() || !fail.GetCanRestore() || fail.GetRestoreDisabled() {
			t.Fatalf("unexpected offline failed flags: %+v", fail)
		}
		// Local resending: activity_text=queue.resuming, cancel & restore remain available.
		resend := byID["local-resend"]
		if resend.GetActivityText().GetKey() != text.KeyQueueResuming || !resend.GetCanCancel() || resend.GetCancelDisabled() || !resend.GetHasExpandActions() || resend.GetRestoreDisabled() {
			t.Fatalf("unexpected resending flags: %+v", resend)
		}
		// Server canceling: activity_text=queue.canceling, no actions or expand options.
		canceling := byID["srv-canceling"]
		if canceling.GetActivityText().GetKey() != text.KeyQueueCanceling || canceling.GetHasExpandActions() || canceling.GetCanCancel() || canceling.GetCanRestore() {
			t.Fatalf("unexpected canceling flags: %+v", canceling)
		}
		// Server paused offline: cancel, resume, restore, and group cancel_all all disabled.
		paused := byID["srv-paused-1"]
		if !paused.GetCanResume() || !paused.GetResumeDisabled() || !paused.GetCanCancel() || !paused.GetCancelDisabled() || !paused.GetRestoreDisabled() {
			t.Fatalf("unexpected offline server paused flags: %+v", paused)
		}
		var pausedGroup *corev1.SessionTrayGroupView
		for _, g := range tray.GetGroups() {
			if g.GetKind() == corev1.SessionTrayGroupKind_SESSION_TRAY_GROUP_KIND_PAUSED {
				pausedGroup = g
			}
		}
		if pausedGroup == nil || !pausedGroup.GetCanCancelAll() || !pausedGroup.GetCancelAllDisabled() {
			t.Fatalf("expected paused group cancel_all disabled offline, got %+v", pausedGroup)
		}
	})
}

func TestSessionTrayIgnoresStaleFailedInputsBeforeLatestUserMessage(t *testing.T) {
	baseSnap := func(events []*v1.Event, proj *projection.State) world.SessionSnapshot {
		return world.SessionSnapshot{
			Found:       true,
			LiveLoaded:  true,
			Conn:        lists.ConnConnected,
			EventRev:    1,
			Events:      events,
			Session:     &lists.Session{ID: "s1", MachineID: "m1", Info: &v1.Session{Id: "s1", Agent: v1.Agent_AGENT_CODEX, Status: v1.SessionStatus_SESSION_STATUS_IDLE}},
			Machine:     &lists.Machine{ID: "m1", Online: true, LastSeenMs: 1_791_078_060_000, Meta: &v1.MachineMeta{Hostname: "Mac"}},
			Projection:  proj,
		}
	}
	st := screens.NewState(nil)
	st.Cal.NowMs = 1_791_078_060_000

	// 1. Fresh UI (simulating reopen / refresh): failures before latest UserMessage (seq 20)
	// are auto-ignored, while failures after seq 20 remain visible for retry.
	events := []*v1.Event{
		{Seq: 20, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "ok msg"}}},
		// Skeleton UserMessage at a higher seq must not dismiss later failures.
		{Seq: 50, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: projection.SkeletonNote}}},
	}
	proj := &projection.State{
		Inputs: []*projection.InputProjection{
			{RequestId: "old-fail", Status: v1.InputStatus_INPUT_STATUS_FAILED, LastSeq: 10, Detail: &v1.InputState{RequestId: "old-fail", Status: v1.InputStatus_INPUT_STATUS_FAILED, Text: "old fail"}},
			{RequestId: "old-term", Status: v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL, LastSeq: 12, Detail: &v1.InputState{RequestId: "old-term", Status: v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL, Text: "old term"}},
			{RequestId: "old-unconf", Status: v1.InputStatus_INPUT_STATUS_UNCONFIRMED, LastSeq: 15, Detail: &v1.InputState{RequestId: "old-unconf", Status: v1.InputStatus_INPUT_STATUS_UNCONFIRMED, Text: "old unconf"}},
			{RequestId: "new-fail", Status: v1.InputStatus_INPUT_STATUS_FAILED, LastSeq: 25, Detail: &v1.InputState{RequestId: "new-fail", Status: v1.InputStatus_INPUT_STATUS_FAILED, Text: "new fail"}},
			{RequestId: "new-term", Status: v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL, LastSeq: 28, Detail: &v1.InputState{RequestId: "new-term", Status: v1.InputStatus_INPUT_STATUS_NEEDS_TERMINAL, Text: "new term"}},
			{RequestId: "new-unconf", Status: v1.InputStatus_INPUT_STATUS_UNCONFIRMED, LastSeq: 30, Detail: &v1.InputState{RequestId: "new-unconf", Status: v1.InputStatus_INPUT_STATUS_UNCONFIRMED, Text: "new unconf"}},
		},
	}
	snap := baseSnap(events, proj)
	ui := screens.NewSessionUIState()
	ui.LocalContents["old-fail"] = &screens.LocalSentContent{Text: "old fail"}
	ui.LocalContents["new-fail"] = &screens.LocalSentContent{Text: "new fail"}

	reconcileSessionSnapshot(snap, ui)
	if ui.LocalContents["old-fail"] != nil {
		t.Fatalf("stale failed input LocalContents was not pruned")
	}
	if ui.LocalContents["new-fail"] == nil {
		t.Fatalf("post-UserMessage failed input LocalContents was unexpectedly pruned")
	}
	if len(ui.DismissedInputIDs) != 0 {
		t.Fatalf("auto-filtering stale failures should not pollute DismissedInputIDs: %+v", ui.DismissedInputIDs)
	}

	vm := screens.BuildSessionView(snap, st, &corev1.SessionScreenRequest{SessionId: "s1"}, ui)
	got := map[string]bool{}
	for _, it := range vm.GetComposer().GetPendingTray().GetOrderedItems() {
		got[it.GetRequestId()] = true
	}
	for _, stale := range []string{"old-fail", "old-term", "old-unconf"} {
		if got[stale] {
			t.Fatalf("stale historical input %s reappeared in tray: %+v", stale, got)
		}
	}
	for _, fresh := range []string{"new-fail", "new-term", "new-unconf"} {
		if !got[fresh] {
			t.Fatalf("recent post-UserMessage input %s missing from tray: %+v", fresh, got)
		}
	}

	// 2. Snapshot-truncated window (no UserMessage in snap.Events): TypedLocallySeqs
	// and SUBMITTED InputProjection still suppress earlier failures.
	truncProj := &projection.State{
		TypedLocallySeqs: []uint64{40},
		Inputs: []*projection.InputProjection{
			{RequestId: "before-local", Status: v1.InputStatus_INPUT_STATUS_FAILED, LastSeq: 35, Detail: &v1.InputState{RequestId: "before-local", Status: v1.InputStatus_INPUT_STATUS_FAILED, Text: "stale"}},
			{RequestId: "submitted-later", Status: v1.InputStatus_INPUT_STATUS_SUBMITTED, LastSeq: 60},
			{RequestId: "before-submitted", Status: v1.InputStatus_INPUT_STATUS_UNCONFIRMED, LastSeq: 55, Detail: &v1.InputState{RequestId: "before-submitted", Status: v1.InputStatus_INPUT_STATUS_UNCONFIRMED, Text: "stale2"}},
			{RequestId: "after-all", Status: v1.InputStatus_INPUT_STATUS_FAILED, LastSeq: 65, Detail: &v1.InputState{RequestId: "after-all", Status: v1.InputStatus_INPUT_STATUS_FAILED, Text: "keep"}},
		},
	}
	truncSnap := baseSnap(nil, truncProj)
	truncVM := screens.BuildSessionView(truncSnap, st, &corev1.SessionScreenRequest{SessionId: "s1"}, screens.NewSessionUIState())
	truncItems := truncVM.GetComposer().GetPendingTray().GetOrderedItems()
	if len(truncItems) != 1 || truncItems[0].GetRequestId() != "after-all" {
		t.Fatalf("truncated snapshot tray = %+v, want only after-all", truncItems)
	}
	active := activeInputSetFromSnap(truncSnap, nil)
	if active["before-local"] || active["before-submitted"] || !active["after-all"] {
		t.Fatalf("activeInputSetFromSnap = %+v, want only after-all", active)
	}
}

func hasRestoreEffect(effs []*corev1.Effect) bool {
	for _, eff := range effs {
		if eff.GetMedia().GetSessionRestoreComposer() != nil {
			return true
		}
	}
	return false
}
