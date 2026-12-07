package app

import (
	"testing"

	"github.com/Lewin671/remote-agent/clientcore/internal/test/testrelay"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func bootConnectedScheduleHost(t *testing.T, caps bool, rev uint64, defaultMode v1.ApprovalMode) (*Core, *corev1.EffectBatch) {
	t.Helper()
	c := New()
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600000, // 2026-10-10T12:00:00Z
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{
				RandomIds: []string{
					"id-1", "id-2", "id-3", "id-4", "id-5",
					"id-6", "id-7", "id-8", "id-9", "id-10",
					"id-11", "id-12", "id-13", "id-14", "id-15",
				},
				UnitFloats: []float64{0.5, 0.5, 0.5, 0.5, 0.5, 0.5},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600000,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleLocalContext{
			ScheduleLocalContext: &corev1.ScheduleLocalContextEvent{
				LocalTimezone:           "UTC",
				TomorrowStartMs:         1791676800000,
				DayAfterTomorrowStartMs: 1791763200000,
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "dev-1",
					AuthorityDeviceId: "dev-1",
					LeaseEndMs:        1799999999000,
					TrustedMachineIds: []string{"m-1"},
				},
			},
		}}},
	})
	startBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600000,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	legID := testrelay.FindOpenStreamLeg(startBatch.Effects)
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600030,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_StreamReady{
			StreamReady: &corev1.StreamReadyEvent{LegId: legID, ServerTimeMs: 1791633600030},
		}}},
	})
	batch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600040,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: []*corev1.DemoMachine{
					testrelay.DemoMachine("m-1", true, 0, &v1.MachineMeta{
						Hostname:         "MacStudio",
						ProtocolVersion:  18,
						ScheduleRevision: rev,
						Capabilities:     &v1.MachineCapabilities{ScheduledTasks: caps},
						Agents: []*v1.AgentInfo{
							{Agent: v1.Agent_AGENT_CODEX, DefaultMode: defaultMode, DefaultModeSource: v1.DefaultModeSource_DEFAULT_MODE_SOURCE_DAEMON_SETTINGS},
							{Agent: v1.Agent_AGENT_CLAUDE, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK, DefaultModeSource: v1.DefaultModeSource_DEFAULT_MODE_SOURCE_DAEMON_SETTINGS},
						},
					}),
				},
				Sessions: []*corev1.DemoSession{
					testrelay.DemoSession("s-run-1", "m-1", 3, 1791633500000, 0, &v1.Session{
						Id:     "s-run-1",
						Cwd:    "/Users/me/app",
						Status: v1.SessionStatus_SESSION_STATUS_EXITED,
						Agent:  v1.Agent_AGENT_CODEX,
					}, nil),
					testrelay.DemoSession("s-resume", "m-1", 1, 1791633400000, 0, &v1.Session{
						Id:     "s-resume",
						Cwd:    "/Users/me/app",
						Status: v1.SessionStatus_SESSION_STATUS_IDLE,
						Title:  "Nightly check",
						Agent:  v1.Agent_AGENT_CODEX,
					}, nil),
				},
			},
		}}},
	})
	return c, batch
}

func findScheduleDispatches(batch *corev1.EffectBatch, op string) []*corev1.DispatchCommandEffect {
	var out []*corev1.DispatchCommandEffect
	if batch == nil {
		return nil
	}
	for _, eff := range batch.Effects {
		dc := eff.GetTransport().GetDispatchCommand()
		if dc == nil {
			continue
		}
		var cmd v1.Command
		if err := proto.Unmarshal(dc.CommandBytes, &cmd); err != nil {
			continue
		}
		if s := cmd.GetSchedule(); s != nil && (op == "" || s.Operation == op) {
			out = append(out, dc)
		}
	}
	return out
}

func settleScheduleCommand(t *testing.T, c *Core, dc *corev1.DispatchCommandEffect, nowMs int64, jsonPayload []byte, conflictKind, errCode string) *corev1.EffectBatch {
	t.Helper()
	res := &v1.CommandResult{
		Outcome:         "executed",
		Reason:          "ok",
		ResultAvailable: jsonPayload != nil,
	}
	if jsonPayload != nil {
		res.Kind = &v1.CommandResult_Schedule{
			Schedule: &v1.ScheduleResponse{ResultJson: jsonPayload},
		}
	}
	outerOutcome := "executed"
	outerReason := "ok"
	if conflictKind != "" {
		res.Outcome = "conflict"
		res.ConflictKind = conflictKind
		res.ErrorCode = errCode
		res.Reason = errCode
		outerOutcome = "conflict"
		outerReason = errCode
	}
	return c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:         dc.RequestId,
				AttemptId:         dc.AttemptId,
				Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
				AttemptBound:      true,
				Signed:            true,
				HashesMatch:       true,
				OuterMatchesInner: true,
				OuterOutcome:      outerOutcome,
				OuterReason:       outerReason,
				RawResult:         testrelay.MustRaw(res),
			},
		}}},
	})
}

func settleUnknownCommand(c *Core, dc *corev1.DispatchCommandEffect, nowMs int64) *corev1.EffectBatch {
	return c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:    dc.RequestId,
				AttemptId:    dc.AttemptId,
				Source:       corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
				Signed:       true,
				HashesMatch:  false,
				AttemptBound: true,
			},
		}}},
	})
}

func settleRejectedScheduleCommand(t *testing.T, c *Core, dc *corev1.DispatchCommandEffect, nowMs int64, reason string) *corev1.EffectBatch {
	t.Helper()
	res := &v1.CommandResult{
		Outcome:   "rejected",
		Reason:    reason,
		ErrorCode: reason,
	}
	return c.Dispatch(&corev1.Event{
		NowMs: nowMs,
		Domain: &corev1.Event_Transport{Transport: &corev1.TransportEvent{Event: &corev1.TransportEvent_CommandOutcome{
			CommandOutcome: &corev1.CommandOutcomeEvent{
				RequestId:         dc.RequestId,
				AttemptId:         dc.AttemptId,
				Source:            corev1.OutcomeSource_OUTCOME_SOURCE_DAEMON,
				AttemptBound:      true,
				Signed:            true,
				HashesMatch:       true,
				OuterMatchesInner: true,
				OuterOutcome:      "rejected",
				OuterReason:       reason,
				RawResult:         testrelay.MustRaw(res),
			},
		}}},
	})
}

func viewSchedulesVM(t *testing.T, c *Core) *corev1.SchedulesViewModel {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_Schedules{Schedules: &corev1.SchedulesScreenRequest{}}})
	if err != nil {
		t.Fatalf("View(Schedules): %v", err)
	}
	return vm.GetSchedules()
}

func viewDetailVM(t *testing.T, c *Core, mid, tid string) *corev1.ScheduleDetailViewModel {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_ScheduleDetail{ScheduleDetail: &corev1.ScheduleDetailScreenRequest{MachineId: mid, TaskId: tid}}})
	if err != nil {
		t.Fatalf("View(ScheduleDetail): %v", err)
	}
	return vm.GetScheduleDetail()
}

func viewFormVM(t *testing.T, c *Core, key string) *corev1.ScheduleFormViewModel {
	t.Helper()
	vm, err := c.View(&corev1.Screen{Screen: &corev1.Screen_ScheduleForm{ScheduleForm: &corev1.ScheduleFormScreenRequest{FormKey: key}}})
	if err != nil {
		t.Fatalf("View(ScheduleForm): %v", err)
	}
	return vm.GetScheduleForm()
}

func TestScheduleDiscoveryCacheRevisionAndUnsupportedCleanup(t *testing.T) {
	c, batch := bootConnectedScheduleHost(t, true, 5, v1.ApprovalMode_APPROVAL_MODE_ASK)
	defer c.Close()

	var readOp uint64
	var loadSeenOp uint64
	for _, eff := range batch.Effects {
		if ls := eff.GetStorage().GetScheduleLoadSeen(); ls != nil && ls.MachineId == "m-1" {
			loadSeenOp = ls.OpId
		}
		if rc := eff.GetStorage().GetScheduleReadCache(); rc != nil && rc.MachineId == "m-1" {
			readOp = rc.OpId
		}
	}
	if loadSeenOp == 0 || readOp == 0 {
		t.Fatalf("expected ScheduleLoadSeen(op_id>0) & ScheduleReadCache(op_id>0), got loadSeenOp=%d readOp=%d effects=%d", loadSeenOp, readOp, len(batch.Effects))
	}
	listCmds := findScheduleDispatches(batch, "list")
	if len(listCmds) != 1 {
		t.Fatalf("expected 1 list dispatch, got %d", len(listCmds))
	}

	// Restore cached tasks before live response settles.
	cachedJSON := []byte(`{"tasks":[{"id":"t-cached","revision":2,"status":"active","source":"client","created_at":"2026-10-09T08:00:00Z","updated_at":"2026-10-09T08:00:00Z","spec":{"title":"Cached check","message":"hi","trigger":{"type":"daily","at":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}}}]}`)
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600050,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleCacheLoaded{
			ScheduleCacheLoaded: &corev1.ScheduleCacheLoadedEvent{OpId: readOp, MachineId: "m-1", ResultJson: cachedJSON},
		}}},
	})
	vm := viewSchedulesVM(t, c)
	if len(vm.Others) != 1 || vm.Others[0].Title != "Cached check" {
		t.Fatalf("expected cached task in Others, got fresh=%d others=%d (%+v)", len(vm.Fresh), len(vm.Others), vm.Others)
	}

	// Settle live list at revision 5.
	liveJSON := []byte(`{"tasks":[{"id":"t-live","revision":5,"status":"active","source":"client","created_at":"2026-10-09T08:00:00Z","updated_at":"2026-10-10T08:00:00Z","spec":{"title":"Live check","message":"run","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}}}]}`)
	settleScheduleCommand(t, c, listCmds[0], 1791633600060, liveJSON, "", "")
	vm = viewSchedulesVM(t, c)
	if len(vm.Others) != 1 || vm.Others[0].Title != "Live check" {
		t.Fatalf("expected live task after settle, got %+v", vm.Others)
	}

	// Bump ScheduleRevision via SeedDemoWorld -> triggers second list fetch.
	revBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600070,
		Domain: testrelay.DemoMachineEvent(testrelay.DemoMachine("m-1", true, 0, &v1.MachineMeta{
			Hostname:         "MacStudio",
			ProtocolVersion:  18,
			ScheduleRevision: 6,
			Capabilities:     &v1.MachineCapabilities{ScheduledTasks: true},
		})),
	})
	revList := findScheduleDispatches(revBatch, "list")
	if len(revList) != 1 {
		t.Fatalf("expected re-list on ScheduleRevision bump 5->6, got %d", len(revList))
	}
	// Failing a list for a non-zero ScheduleRevision must not immediately re-dispatch list in a loop.
	failBatch := settleScheduleCommand(t, c, revList[0], 1791633600075, nil, "unavailable", "unavailable")
	if got := findScheduleDispatches(failBatch, "list"); len(got) != 0 {
		t.Fatalf("expected no retry list loop after failed list, got %d", len(got))
	}
	// Explicit ScheduleRefresh still retries the list.
	retryBatch := c.Dispatch(&corev1.Event{
		NowMs:  1791633600078,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleRefresh{ScheduleRefresh: &corev1.ScheduleStringAction{Value: "m-1"}}}},
	})
	retryList := findScheduleDispatches(retryBatch, "list")
	if len(retryList) != 1 {
		t.Fatalf("expected explicit refresh to re-list, got %d", len(retryList))
	}
	settleScheduleCommand(t, c, retryList[0], 1791633600079, liveJSON, "", "")

	// Machine loses scheduled_tasks capability -> emits ScheduleDeleteCacheEffect & forgets tasks.
	unBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600080,
		Domain: testrelay.DemoMachineEvent(testrelay.DemoMachine("m-1", true, 0, &v1.MachineMeta{
			Hostname:        "MacStudio",
			ProtocolVersion: 18,
			Capabilities:    &v1.MachineCapabilities{ScheduledTasks: false},
		})),
	})
	var deleted bool
	for _, eff := range unBatch.Effects {
		if dc := eff.GetStorage().GetScheduleDeleteCache(); dc != nil && dc.MachineId == "m-1" {
			deleted = true
		}
	}
	if !deleted {
		t.Fatalf("expected ScheduleDeleteCacheEffect when machine becomes unsupported")
	}
	vm = viewSchedulesVM(t, c)
	if len(vm.Others) != 0 {
		t.Fatalf("expected tasks cleared after unsupported cleanup")
	}
}

func TestScheduleInboxDetailPinnedResultAndFinalAnswer(t *testing.T) {
	c, batch := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_ASK)
	defer c.Close()

	listCmds := findScheduleDispatches(batch, "list")
	if len(listCmds) != 1 {
		t.Fatalf("expected list dispatch")
	}
	listJSON := []byte(`{"tasks":[
		{"id":"t1","revision":1,"status":"active","source":"client","created_at":"2026-10-09T08:00:00Z","updated_at":"2026-10-10T08:00:00Z","spec":{"title":"Daily summary","message":"summarize","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},"target":{"type":"resume_session","session":"s-resume"}},"runs":[
			{"id":"r1","session_id":"s-run-1","start_seq":0,"after_seq":0,"status":"completed","notified":true,"final_summary":"short fallback","ended_at":"2026-10-10T08:01:00Z","notification_session_id":"s-run-1","notification_seq":3,"notification_source":"daemon"}
		]},
		{"id":"t-att","revision":2,"status":"failed","reason":"execution_failed","source":"client","created_at":"2026-10-09T08:00:00Z","updated_at":"2026-10-10T09:00:00Z","spec":{"title":"Broken one-shot","message":"go","trigger":{"type":"at","at":"2026-10-10T09:00:00Z"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}}},
		{"id":"t-end","revision":1,"status":"completed","source":"client","created_at":"2026-10-09T08:00:00Z","updated_at":"2026-10-09T10:00:00Z","spec":{"title":"Finished","message":"done","trigger":{"type":"at","at":"2026-10-09T10:00:00Z"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}}}
	]}`)
	var seenOp uint64
	for _, eff := range batch.Effects {
		if ls := eff.GetStorage().GetScheduleLoadSeen(); ls != nil && ls.MachineId == "m-1" {
			seenOp = ls.OpId
		}
	}
	if seenOp == 0 {
		t.Fatalf("expected ScheduleLoadSeen with op_id > 0")
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600045,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleSeenLoaded{
			ScheduleSeenLoaded: &corev1.ScheduleSeenLoadedEvent{OpId: seenOp, MachineId: "m-1", Found: true},
		}}},
	})
	settleScheduleCommand(t, c, listCmds[0], 1791633600050, listJSON, "", "")

	vm := viewSchedulesVM(t, c)
	if len(vm.Attention) != 1 || len(vm.Fresh) != 1 || len(vm.Ended) != 1 {
		t.Fatalf("inbox groups = attention:%d fresh:%d ended:%d", len(vm.Attention), len(vm.Fresh), len(vm.Ended))
	}
	att := vm.Attention[0]
	dict := map[string]string{
		text.KeyScheduleCouldNotRun:     "没能运行",
		text.KeyScheduleExecutionFailed: "执行失败",
	}
	gotLead := renderTextZh(dict, att.AttentionLead)
	gotReason := renderTextZh(dict, att.AttentionReason)
	gotPreview := renderTextZh(dict, att.Preview)
	if gotLead != "没能运行 · " || gotReason != "执行失败" || gotLead+gotReason != gotPreview {
		t.Fatalf("attention rendered texts = lead:%q reason:%q preview:%q, want lead with trailing separator and verbatim reason", gotLead, gotReason, gotPreview)
	}

	// SessionStrip for s-resume shows t1!
	stripVM, err := c.View(&corev1.Screen{Screen: &corev1.Screen_ScheduleSessionStrip{ScheduleSessionStrip: &corev1.ScheduleSessionStripScreenRequest{SessionId: "s-resume"}}})
	if err != nil {
		t.Fatalf("View(Strip): %v", err)
	}
	if !stripVM.GetScheduleSessionStrip().Visible || stripVM.GetScheduleSessionStrip().Count != 1 {
		t.Fatalf("unexpected SessionStrip: %+v", stripVM.GetScheduleSessionStrip())
	}

	// Opening Detail emits SaveSeen, DismissNotifications, and CacheReadEvents for s-run-1!
	openBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600060,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleDetailOpen{
			ScheduleDetailOpen: &corev1.ScheduleTaskRef{MachineId: "m-1", TaskId: "t1"},
		}}},
	})
	var sawDismiss bool
	for _, eff := range openBatch.Effects {
		if eff.GetStorage().GetScheduleDismissNotifications() != nil {
			sawDismiss = true
		}
	}
	if !sawDismiss {
		t.Fatalf("expected DismissNotifications on DetailOpen")
	}

	// Feed session events with final_answer.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600070,
		Domain: testrelay.DemoEventsEvent("s-run-1",
			&v1.Event{Seq: 1, SessionId: "s-run-1", Time: &timestamppb.Timestamp{Seconds: 1791619200}, Origin: &v1.Origin{ScheduledTaskId: "t1", ScheduledRunId: "r1"}, Kind: &v1.Event_UserMessage{UserMessage: &v1.UserMessage{Text: "summarize"}}},
			&v1.Event{Seq: 2, SessionId: "s-run-1", Time: &timestamppb.Timestamp{Seconds: 1791619210}, Kind: &v1.Event_AgentMessage{AgentMessage: &v1.AgentMessage{Phase: "final_answer", Text: "Detailed report markdown"}}},
			&v1.Event{Seq: 3, SessionId: "s-run-1", Time: &timestamppb.Timestamp{Seconds: 1791619220}, Kind: &v1.Event_TurnEnded{TurnEnded: &v1.TurnEnded{ScheduledTaskId: "t1", ScheduledRunId: "r1", ScheduledNotified: true, Outcome: v1.TurnOutcome_TURN_OUTCOME_COMPLETED}}},
		),
	})
	dvm := viewDetailVM(t, c, "m-1", "t1")
	if dvm.ResultCard.MarkdownBody != "Detailed report markdown" {
		t.Fatalf("ResultCard.MarkdownBody = %q, want Detailed report markdown", dvm.ResultCard.MarkdownBody)
	}
}

func TestScheduleCreateFormPlanBlockAndUnknownRetryAbandon(t *testing.T) {
	c, _ := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_PLAN)
	defer c.Close()

	c.Dispatch(&corev1.Event{
		NowMs: 1791633600050,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:       corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW,
				MachineId:  "m-1",
				ProjectKey: "/Users/me/app",
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600055,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSetMessage{
			ScheduleFormSetMessage: &corev1.ScheduleFormStringAction{Value: "Check CI status."},
		}}},
	})

	fvm := viewFormVM(t, c, "")
	if fvm.CanSubmit || fvm.SubmitDisabledReason.GetKey() != text.KeySchedulePlanModeCannotCreateExecutionTasksChooseOtherPermissions {
		t.Fatalf("expected Plan mode block, got canSubmit=%v reason=%v", fvm.CanSubmit, fvm.SubmitDisabledReason)
	}

	// Switch permission to AUTO -> unlocks submit.
	auto := v1.ApprovalMode_APPROVAL_MODE_AUTO
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600060,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSelectModel{
			ScheduleFormSelectModel: &corev1.ScheduleFormSelectModelAction{Mode: &auto},
		}}},
	})
	fvm = viewFormVM(t, c, "")
	if !fvm.CanSubmit {
		t.Fatalf("expected CanSubmit after switching to AUTO, disabled=%v", fvm.SubmitDisabledReason)
	}

	submitBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600070,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSubmit{
			ScheduleFormSubmit: &corev1.ScheduleFormBoolAction{},
		}}},
	})
	dcs := findScheduleDispatches(submitBatch, "create")
	if len(dcs) != 1 {
		t.Fatalf("expected create dispatch, got %d", len(dcs))
	}

	// Unknown outcome freezes the attempt with original request ID and spec.
	settleUnknownCommand(c, dcs[0], 1791633600080)
	fvm = viewFormVM(t, c, "")
	if !fvm.Mutation.Frozen {
		t.Fatalf("expected frozen mutation after unknown")
	}

	// Retry resends with identical RequestId.
	retryBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600090,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleRetryMutation{
			ScheduleRetryMutation: &corev1.ScheduleMutationRef{FormKey: fvm.FormKey},
		}}},
	})
	retryDCs := findScheduleDispatches(retryBatch, "create")
	if len(retryDCs) != 1 || retryDCs[0].RequestId != dcs[0].RequestId || !retryDCs[0].RetryOfUnknown {
		t.Fatalf("expected retry with same RequestID=%q and RetryOfUnknown=true, got %+v", dcs[0].RequestId, retryDCs)
	}

	// Settle create Executed -> closes form & emits DETAIL navigation.
	createdJSON := []byte(`{"id":"t-new","revision":1,"status":"active","source":"client","created_at":"2026-10-10T12:00:00Z","updated_at":"2026-10-10T12:00:00Z","spec":{"title":"Check CI status","message":"Check CI status.","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"auto"}}}`)
	execBatch := settleScheduleCommand(t, c, retryDCs[0], 1791633600100, createdJSON, "", "")
	var navDetail bool
	for _, eff := range execBatch.Effects {
		if nav := eff.GetStorage().GetScheduleNavigate(); nav != nil && nav.Route == corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_DETAIL && nav.TaskId == "t-new" {
			navDetail = true
		}
	}
	if !navDetail {
		t.Fatalf("expected DETAIL navigate effect for t-new")
	}
	if viewFormVM(t, c, fvm.FormKey).Open {
		t.Fatalf("expected form closed after creation")
	}
}

func TestScheduleBusinessConflictAndOperate(t *testing.T) {
	c, batch := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_ASK)
	defer c.Close()

	listDC := findScheduleDispatches(batch, "list")[0]
	listJSON := []byte(`{"tasks":[{"id":"t1","revision":3,"status":"active","source":"client","created_at":"2026-10-09T08:00:00Z","updated_at":"2026-10-10T08:00:00Z","spec":{"title":"Daily","message":"msg","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}}}]}`)
	settleScheduleCommand(t, c, listDC, 1791633600050, listJSON, "", "")

	// Open timing edit form and submit -> Conflict(business) closes sub-form, sets updated-to-latest error, and refreshes!
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600060,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:      corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TIMING,
				MachineId: "m-1",
				TaskId:    "t1",
			},
		}}},
	})
	fvm := viewFormVM(t, c, "")
	if !fvm.Open {
		t.Fatalf("expected edit timing form open")
	}
	upBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600070,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSubmit{
			ScheduleFormSubmit: &corev1.ScheduleFormBoolAction{FormKey: fvm.FormKey},
		}}},
	})
	upDC := findScheduleDispatches(upBatch, "update")[0]
	confBatch := settleScheduleCommand(t, c, upDC, 1791633600080, nil, "business", "conflict")

	var closedForm bool
	for _, eff := range confBatch.Effects {
		if nav := eff.GetStorage().GetScheduleNavigate(); nav != nil && nav.Route == corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_CLOSE_FORM {
			closedForm = true
		}
	}
	if !closedForm || len(findScheduleDispatches(confBatch, "list")) != 1 {
		t.Fatalf("expected CLOSE_FORM + refresh list on business conflict (closed=%v)", closedForm)
	}
	dvm := viewDetailVM(t, c, "m-1", "t1")
	if dvm.Mutation.Error.GetKey() != text.KeyErrorsTheTaskWasJustChangedUpdatedToTheLatest {
		t.Fatalf("expected conflict error text, got %v", dvm.Mutation.Error)
	}

	// Run now -> sets RequestedARunNow notice; Cancel -> emits LIST navigation.
	runBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600090,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleOperate{
			ScheduleOperate: &corev1.ScheduleOperateAction{
				MachineId: "m-1",
				TaskId:    "t1",
				Operation: corev1.ScheduleOperationKind_SCHEDULE_OPERATION_KIND_RUN,
			},
		}}},
	})
	runDC := findScheduleDispatches(runBatch, "run")[0]
	settleScheduleCommand(t, c, runDC, 1791633600100, []byte(`{"id":"t1","revision":4,"status":"active","source":"client","created_at":"2026-10-09T08:00:00Z","updated_at":"2026-10-10T08:00:00Z","spec":{"title":"Daily","message":"msg","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}}}`), "", "")
	dvm = viewDetailVM(t, c, "m-1", "t1")
	if dvm.Mutation.Notice.GetKey() != text.KeyScheduleRequestedARunNowTheAutomaticScheduleIsUnchanged {
		t.Fatalf("expected run notice, got %v", dvm.Mutation.Notice)
	}

	cancelBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600110,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleOperate{
			ScheduleOperate: &corev1.ScheduleOperateAction{
				MachineId: "m-1",
				TaskId:    "t1",
				Operation: corev1.ScheduleOperationKind_SCHEDULE_OPERATION_KIND_CANCEL,
			},
		}}},
	})
	cancelDC := findScheduleDispatches(cancelBatch, "cancel")[0]
	navBatch := settleScheduleCommand(t, c, cancelDC, 1791633600120, nil, "", "")
	var navList bool
	for _, eff := range navBatch.Effects {
		if nav := eff.GetStorage().GetScheduleNavigate(); nav != nil && nav.Route == corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_LIST {
			navList = true
		}
	}
	if !navList {
		t.Fatalf("expected LIST navigate on cancel")
	}
}

func TestScheduleOfflineDetailResultNotStuckLoading(t *testing.T) {
	c, batch := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_ASK)
	defer c.Close()

	listDC := findScheduleDispatches(batch, "list")[0]
	listJSON := []byte(`{"tasks":[{"id":"t1","revision":1,"status":"active","source":"client","created_at":"2026-10-09T08:00:00Z","updated_at":"2026-10-10T08:00:00Z","spec":{"title":"Daily","message":"msg","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}},"runs":[{"id":"r1","session_id":"s-run-1","status":"completed","notified":true,"final_summary":"offline summary","ended_at":"2026-10-10T08:01:00Z"}]}]}`)
	settleScheduleCommand(t, c, listDC, 1791633600050, listJSON, "", "")

	// Go offline before opening detail.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600060,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_STOP},
		}}},
	})
	openBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600070,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleDetailOpen{
			ScheduleDetailOpen: &corev1.ScheduleTaskRef{MachineId: "m-1", TaskId: "t1"},
		}}},
	})
	var cacheOp uint64
	for _, eff := range openBatch.Effects {
		if cr := eff.GetStorage().GetCacheRead(); cr != nil && cr.GetEvents() != nil && cr.GetEvents().SessionId == "s-run-1" {
			cacheOp = cr.GetEvents().OpId
		}
	}
	if cacheOp != 0 {
		c.Dispatch(&corev1.Event{
			NowMs: 1791633600075,
			Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_CacheEventsLoaded{
				CacheEventsLoaded: &corev1.CacheEventsLoadedEvent{OpId: cacheOp, SessionId: "s-run-1"},
			}}},
		})
	}
	dvm := viewDetailVM(t, c, "m-1", "t1")
	if dvm.ResultCard == nil || dvm.ResultCard.ResultLoading {
		t.Fatalf("expected offline detail not stuck loading, got %+v", dvm.ResultCard)
	}
	if dvm.ResultCard.MarkdownBody != "offline summary" {
		t.Fatalf("expected fallback final_summary offline, got %q", dvm.ResultCard.MarkdownBody)
	}
}

func TestScheduleFormResetDraftPreservesCommittedTrigger(t *testing.T) {
	c, _ := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_ASK)
	defer c.Close()

	c.Dispatch(&corev1.Event{
		NowMs: 1791633600020,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:      corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW,
				MachineId: "m-1",
			},
		}}},
	})
	fvm := viewFormVM(t, c, "")
	if !fvm.Timing.ShowJitter || len(fvm.Timing.JitterOptions) != 4 || !fvm.Timing.JitterOptions[0].Selected || fvm.Timing.JitterOptions[0].Minutes != 0 {
		t.Fatalf("expected default daily jitter options [0*,15,30,60], got show=%v opts=%+v", fvm.Timing.ShowJitter, fvm.Timing.JitterOptions)
	}
	jitter50 := int64(50)
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600025,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey:       fvm.FormKey,
				JitterMinutes: &jitter50,
			},
		}}},
	})
	with50 := viewFormVM(t, c, fvm.FormKey)
	if len(with50.Timing.JitterOptions) != 5 || with50.Timing.JitterOptions[3].Minutes != 50 || !with50.Timing.JitterOptions[3].Selected {
		t.Fatalf("expected 50 inserted and selected, got %+v", with50.Timing.JitterOptions)
	}
	everyKind := corev1.ScheduleTimingKind_SCHEDULE_TIMING_KIND_INTERVAL
	everyUnit := corev1.ScheduleIntervalUnit_SCHEDULE_INTERVAL_UNIT_HOURS
	everyVal := "3"
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600030,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey:  fvm.FormKey,
				Kind:     &everyKind,
				Interval: &everyVal,
				Unit:     &everyUnit,
				Apply:    true,
			},
		}}},
	})
	if iv := viewFormVM(t, c, fvm.FormKey); iv.Timing.ShowJitter || len(iv.Timing.JitterOptions) != 0 {
		t.Fatalf("expected interval timing to hide jitter, got show=%v opts=%+v", iv.Timing.ShowJitter, iv.Timing.JitterOptions)
	}
	// Now start editing another value, then ResetDraft -> must revert back to every 3 hours and keep TimingApplied=true.
	badVal := "99"
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600040,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey:  fvm.FormKey,
				Interval: &badVal,
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600050,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey:    fvm.FormKey,
				ResetDraft: true,
			},
		}}},
	})
	after := viewFormVM(t, c, fvm.FormKey)
	if after.Timing.Kind != everyKind || after.Timing.Interval != "3" {
		t.Fatalf("expected ResetDraft to restore committed every 3h timing, got kind=%v val=%q", after.Timing.Kind, after.Timing.Interval)
	}
}

func TestScheduleEditTargetSelectProjectKeepsLockedMachine(t *testing.T) {
	c, batch := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_ASK)
	defer c.Close()

	listDC := findScheduleDispatches(batch, "list")[0]
	listJSON := []byte(`{"tasks":[{"id":"t1","revision":2,"status":"active","source":"client","created_at":"2026-10-09T08:00:00Z","updated_at":"2026-10-10T08:00:00Z","spec":{"title":"Daily","message":"msg","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}}}]}`)
	settleScheduleCommand(t, c, listDC, 1791633600050, listJSON, "", "")

	// Add a second machine with a project at /Users/me/other.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600055,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "dev-1",
					AuthorityDeviceId: "dev-1",
					LeaseEndMs:        1799999999000,
					TrustedMachineIds: []string{"m-1", "m-2"},
				},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600060,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: []*corev1.DemoMachine{
					{
						MachineId: "m-1",
						Online:    true,
						RawMeta: testrelay.MustRaw(&v1.MachineMeta{
							Hostname:         "Mac-1",
							ProtocolVersion:  18,
							ScheduleRevision: 1,
							Capabilities:     &v1.MachineCapabilities{ScheduledTasks: true},
							Agents:           []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CODEX, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK}},
						}),
					},
					{
						MachineId: "m-2",
						Online:    true,
						RawMeta: testrelay.MustRaw(&v1.MachineMeta{
							Hostname:         "Mac-2",
							ProtocolVersion:  18,
							ScheduleRevision: 1,
							Capabilities:     &v1.MachineCapabilities{ScheduledTasks: true},
							Agents:           []*v1.AgentInfo{{Agent: v1.Agent_AGENT_CODEX, DefaultMode: v1.ApprovalMode_APPROVAL_MODE_ASK}},
						}),
					},
				},
				Sessions: []*corev1.DemoSession{
					{
						SessionId: "s-other",
						MachineId: "m-2",
						UpdatedMs: 1791633600055,
						RawMeta:   testrelay.MustRaw(&v1.Session{Id: "s-other", Cwd: "/Users/me/other", Agent: v1.Agent_AGENT_CODEX}),
					},
				},
			},
		}}},
	})

	c.Dispatch(&corev1.Event{
		NowMs: 1791633600070,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:      corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TARGET,
				MachineId: "m-1",
				TaskId:    "t1",
			},
		}}},
	})
	fvm := viewFormVM(t, c, "")
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600080,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSelectProject{
			ScheduleFormSelectProject: &corev1.ScheduleFormSelectProjectAction{
				FormKey:    fvm.FormKey,
				ProjectKey: "/Users/me/other",
				MachineId:  "m-2",
			},
		}}},
	})
	updated := viewFormVM(t, c, fvm.FormKey)
	if updated.MachineId != "m-1" || updated.ProjectKey != "/Users/me/other" {
		t.Fatalf("expected locked machine m-1 and project /Users/me/other, got machine=%q project=%q", updated.MachineId, updated.ProjectKey)
	}
}

func TestScheduleInitialLoadingBeforeListsAndCache(t *testing.T) {
	c := New()
	defer c.Close()

	// Before MachinesListed arrives, Schedules and ScheduleDetail must report loading rather than empty/not-found.
	svm := viewSchedulesVM(t, c)
	if !svm.Loading || svm.ShowEmptyHint {
		t.Fatalf("expected initial schedules Loading=true ShowEmptyHint=false before MachinesListed, got loading=%v showEmptyHint=%v", svm.Loading, svm.ShowEmptyHint)
	}
	if svm.Headline == nil || svm.Headline.Title == nil || svm.Headline.Title.Key != text.KeyScheduleReadingTasks {
		t.Fatalf("expected reading_tasks headline before MachinesListed, got %+v", svm.Headline)
	}
	dvm := viewDetailVM(t, c, "m-1", "t1")
	if !dvm.Loading || dvm.Found || dvm.NotFoundText == nil || dvm.NotFoundText.Key != text.KeyScheduleReadingTasks {
		t.Fatalf("expected initial detail Loading=true with reading_tasks before MachinesListed, got %+v", dvm)
	}

	// Even after SeedDemoWorld adds a supported machine, before ScheduleListOpen creates a snapshot it must stay Loading=true.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600000,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: []*corev1.DemoMachine{
					{
						MachineId: "m-1",
						Online:    false,
						RawMeta: testrelay.MustRaw(&v1.MachineMeta{
							Hostname:        "Mac-1",
							ProtocolVersion: 18,
							Capabilities:    &v1.MachineCapabilities{ScheduledTasks: true},
						}),
					},
				},
			},
		}}},
	})
	svm = viewSchedulesVM(t, c)
	if !svm.Loading || svm.ShowEmptyHint {
		t.Fatalf("expected Loading=true ShowEmptyHint=false before ScheduleListOpen initializes machine snapshot, got loading=%v showEmptyHint=%v", svm.Loading, svm.ShowEmptyHint)
	}
	dvm = viewDetailVM(t, c, "m-1", "t1")
	if !dvm.Loading || dvm.NotFoundText == nil || dvm.NotFoundText.Key != text.KeyScheduleReadingTasks {
		t.Fatalf("expected detail Loading=true before ScheduleDetailOpen/snapshot init, got %+v", dvm)
	}
}

func findScheduleLoadSeenOp(batch *corev1.EffectBatch, machineID string) uint64 {
	for _, eff := range batch.GetEffects() {
		if ls := eff.GetStorage().GetScheduleLoadSeen(); ls != nil && ls.MachineId == machineID {
			return ls.OpId
		}
	}
	return 0
}

func TestScheduleSeenLoadedDiscardsStaleAndMismatchedOpID(t *testing.T) {
	c, batch := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_ASK)
	defer c.Close()

	op1 := findScheduleLoadSeenOp(batch, "m-1")
	if op1 == 0 {
		t.Fatalf("expected initial ScheduleLoadSeenEffect with op_id > 0")
	}
	listCmds := findScheduleDispatches(batch, "list")
	if len(listCmds) != 1 {
		t.Fatalf("expected 1 list dispatch, got %d", len(listCmds))
	}
	listJSON := []byte(`{"tasks":[
		{"id":"t1","revision":1,"status":"active","source":"client","created_at":"2026-10-09T08:00:00Z","updated_at":"2026-10-10T08:00:00Z","spec":{"title":"Daily summary","message":"summarize","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}},"runs":[
			{"id":"r1","session_id":"s-run-1","start_seq":0,"after_seq":0,"status":"completed","notified":true,"final_summary":"done","ended_at":"2026-10-10T08:01:00Z","notification_session_id":"s-run-1","notification_seq":3,"notification_source":"daemon"}
		]}
	]}`)
	settleScheduleCommand(t, c, listCmds[0], 1791633600040, listJSON, "", "")

	// 1. Mismatched op_id (wrong non-zero and zero) while op1 is in flight must be discarded.
	for _, badOp := range []uint64{0, op1 + 99} {
		b := c.Dispatch(&corev1.Event{
			NowMs: 1791633600045,
			Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleSeenLoaded{
				ScheduleSeenLoaded: &corev1.ScheduleSeenLoadedEvent{
					OpId:      badOp,
					MachineId: "m-1",
					Found:     true,
					Tokens:    []*corev1.ScheduleSeenToken{{TaskId: "t1", RunId: "r1"}},
				},
			}}},
		})
		if len(b.Effects) != 0 {
			t.Fatalf("mismatched op_id=%d must emit no effects, got %d", badOp, len(b.Effects))
		}
		snap := c.m.state.Schedules.Machines["m-1"]
		if !snap.SeenLoading || snap.SeenLoaded || snap.SeenLoadOpID != op1 {
			t.Fatalf("mismatched op_id=%d mutated pending seen load state: %+v", badOp, snap)
		}
	}

	// 2. Matching op_id is accepted (empty found=true => t1/r1 stays Fresh/unread).
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600050,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleSeenLoaded{
			ScheduleSeenLoaded: &corev1.ScheduleSeenLoadedEvent{
				OpId:      op1,
				MachineId: "m-1",
				Found:     true,
			},
		}}},
	})
	snap := c.m.state.Schedules.Machines["m-1"]
	if snap.SeenLoading || !snap.SeenLoaded || snap.SeenLoadOpID != 0 {
		t.Fatalf("matching op_id=%d did not settle seen state: %+v", op1, snap)
	}
	if vm := viewSchedulesVM(t, c); len(vm.Fresh) != 1 {
		t.Fatalf("expected 1 fresh task after empty seen load, got fresh=%d others=%d", len(vm.Fresh), len(vm.Others))
	}

	// 3. Duplicate reply with the already-completed op1 carrying t1/r1 as seen must be discarded.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600055,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleSeenLoaded{
			ScheduleSeenLoaded: &corev1.ScheduleSeenLoadedEvent{
				OpId:      op1,
				MachineId: "m-1",
				Found:     true,
				Tokens:    []*corev1.ScheduleSeenToken{{TaskId: "t1", RunId: "r1"}},
			},
		}}},
	})
	if vm := viewSchedulesVM(t, c); len(vm.Fresh) != 1 {
		t.Fatalf("duplicate reply for completed op_id=%d overwrote seen state: fresh=%d", op1, len(vm.Fresh))
	}

	// 4. Logout (ExternalLogoutEvent -> in-place reset) while no request is pending:
	// a late ScheduleSeenLoadedEvent from the old account must be discarded without activating schedules or poisoning Seen.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600060,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_ExternalLogout{
			ExternalLogout: &corev1.ExternalLogoutEvent{},
		}}},
	})
	if c.m.schedActive {
		t.Fatalf("expected schedActive=false after in-place logout reset")
	}
	lateAfterLogout := c.Dispatch(&corev1.Event{
		NowMs: 1791633600065,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleSeenLoaded{
			ScheduleSeenLoaded: &corev1.ScheduleSeenLoadedEvent{
				OpId:      op1,
				MachineId: "m-1",
				Found:     true,
				Tokens:    []*corev1.ScheduleSeenToken{{TaskId: "t1", RunId: "r1"}},
			},
		}}},
	})
	if len(lateAfterLogout.Effects) != 0 || c.m.schedActive {
		t.Fatalf("late reply after logout must be discarded, got effects=%d schedActive=%v", len(lateAfterLogout.Effects), c.m.schedActive)
	}
	if c.m.state.Schedules != nil && len(c.m.state.Schedules.Machines) != 0 {
		t.Fatalf("late reply after logout must not create machine snapshot, got %+v", c.m.state.Schedules.Machines)
	}

	// 5. Switch to a new account with the same machine ID "m-1":
	// the new ScheduleLoadSeenEffect must receive a strictly greater op_id (op2 > op1),
	// so a late reply carrying old op1 is rejected while op2 is accepted.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600068,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_EntropyProvided{
			EntropyProvided: &corev1.EntropyProvided{
				RandomIds:  []string{"new-id-1", "new-id-2", "new-id-3", "new-id-4"},
				UnitFloats: []float64{0.5, 0.5},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600069,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Security: &corev1.DemoSecurity{
					IsMember:          true,
					SelfDeviceId:      "dev-2",
					AuthorityDeviceId: "dev-2",
					LeaseEndMs:        1799999999000,
					TrustedMachineIds: []string{"m-1"},
				},
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600070,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_SyncLifecycle{
			SyncLifecycle: &corev1.SyncLifecycleAction{Kind: corev1.SyncLifecycleKind_SYNC_LIFECYCLE_KIND_START},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600071,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: []*corev1.DemoMachine{
					testrelay.DemoMachine("m-1", true, 0, &v1.MachineMeta{
						Hostname:         "MacStudio-New",
						ProtocolVersion:  18,
						ScheduleRevision: 1,
						Capabilities:     &v1.MachineCapabilities{ScheduledTasks: true},
					}),
				},
			},
		}}},
	})
	openTrue := true
	newAcctBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600075,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleListOpen{
			ScheduleListOpen: &corev1.ScheduleBoolAction{Value: &openTrue},
		}}},
	})
	op2 := findScheduleLoadSeenOp(newAcctBatch, "m-1")
	if op2 <= op1 {
		t.Fatalf("expected monotonic op_id across account switch: op2=%d <= op1=%d", op2, op1)
	}
	newListCmds := findScheduleDispatches(newAcctBatch, "list")
	if len(newListCmds) != 1 {
		t.Fatalf("expected 1 list dispatch for new account, got %d", len(newListCmds))
	}
	settleScheduleCommand(t, c, newListCmds[0], 1791633600080, listJSON, "", "")

	// Late old-account reply (op1) claims t1/r1 was already seen -> must be discarded!
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600085,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleSeenLoaded{
			ScheduleSeenLoaded: &corev1.ScheduleSeenLoadedEvent{
				OpId:      op1,
				MachineId: "m-1",
				Found:     true,
				Tokens:    []*corev1.ScheduleSeenToken{{TaskId: "t1", RunId: "r1"}},
			},
		}}},
	})
	newSnap := c.m.state.Schedules.Machines["m-1"]
	if !newSnap.SeenLoading || newSnap.SeenLoaded || newSnap.SeenLoadOpID != op2 {
		t.Fatalf("late old-account op1=%d must not settle new account op2=%d: %+v", op1, op2, newSnap)
	}

	// Current account's reply (op2) with empty seen set -> accepted, t1/r1 shows as Fresh!
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600090,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleSeenLoaded{
			ScheduleSeenLoaded: &corev1.ScheduleSeenLoadedEvent{
				OpId:      op2,
				MachineId: "m-1",
				Found:     true,
			},
		}}},
	})
	if vm := viewSchedulesVM(t, c); len(vm.Fresh) != 1 {
		t.Fatalf("expected new account's unseen task in Fresh after op2=%d, got fresh=%d others=%d", op2, len(vm.Fresh), len(vm.Others))
	}
}

func TestScheduleFormTimingRevisionRejectsStaleApplyAndPreservesCrossDSTOnce(t *testing.T) {
	c, batch := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_ASK)
	defer c.Close()

	// Seed a one-shot task scheduled during summer PDT (2027-07-01T16:00:00Z = 09:00 PDT).
	const summerAt = "2027-07-01T16:00:00Z"
	const summerAtMs int64 = 1814457600000
	listDC := findScheduleDispatches(batch, "list")[0]
	listJSON := []byte(`{"tasks":[{"id":"t-once","revision":1,"status":"active","source":"client","created_at":"2026-12-06T08:00:00Z","updated_at":"2026-12-06T08:00:00Z","spec":{"title":"Summer Once","message":"msg","trigger":{"type":"at","at":"` + summerAt + `"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}}}]}`)
	settleScheduleCommand(t, c, listDC, 1791633600050, listJSON, "", "")

	// Set winter PST local calendar (-480 min) in America/Los_Angeles.
	winterNowMs := int64(1796580000000) // 2026-12-06T18:00:00Z
	c.Dispatch(&corev1.Event{
		NowMs: winterNowMs,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_ClockUpdated{
			ClockUpdated: &corev1.LocalCalendar{
				NowMs:           winterNowMs,
				Timezone:        "America/Los_Angeles",
				TzOffsetMinutes: -480,
				HasTzOffset:     true,
				NowYear:         2026,
			},
		}}},
	})
	c.Dispatch(&corev1.Event{
		NowMs: winterNowMs,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:          corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TIMING,
				MachineId:     "m-1",
				TaskId:        "t-once",
				LocalTimezone: "America/Los_Angeles",
			},
		}}},
	})
	fvm := viewFormVM(t, c, "")
	if fvm.Timing.AtMs != summerAtMs || fvm.Timing.Zone != "America/Los_Angeles" || fvm.Timing.TimingRevision == 0 {
		t.Fatalf("opened timing = (AtMs=%d, Zone=%q, Rev=%d), want (%d, America/Los_Angeles, >0)", fvm.Timing.AtMs, fvm.Timing.Zone, fvm.Timing.TimingRevision, summerAtMs)
	}
	if fvm.Timing.Date != "" || fvm.Timing.Time != "" {
		t.Fatalf("non-UTC opened once draft must defer civil formatting to shell, got Date=%q Time=%q", fvm.Timing.Date, fvm.Timing.Time)
	}

	// Opening and immediately applying preserves original summerAt without shifting by 1 hour
	// and directly submits the update RPC in EDIT_TIMING mode.
	rev1 := fvm.Timing.TimingRevision
	zvTrue := true
	atMsVal := summerAtMs
	sameBatch := c.Dispatch(&corev1.Event{
		NowMs: winterNowMs + 10,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey:          fvm.FormKey,
				ZoneValid:        &zvTrue,
				AtMs:             &atMsVal,
				ExpectedRevision: &rev1,
				Apply:            true,
			},
		}}},
	})
	afterSame := viewFormVM(t, c, fvm.FormKey)
	if afterSame.Timing.TimingError != nil {
		t.Fatalf("untouched apply failed: err=%+v", afterSame.Timing.TimingError)
	}
	form := c.m.state.Schedules.Forms[fvm.FormKey]
	if form.Trigger.At != summerAt {
		t.Fatalf("untouched apply shifted trigger.At = %q, want %q", form.Trigger.At, summerAt)
	}
	sameDCs := findScheduleDispatches(sameBatch, "update")
	if len(sameDCs) != 1 {
		t.Fatalf("expected EDIT_TIMING apply to dispatch 1 update RPC, got %d", len(sameDCs))
	}
	// Settle the first update RPC cleanly, then re-open EDIT_TIMING to test the stale-revision race.
	settleScheduleCommand(t, c, sameDCs[0], winterNowMs+15, []byte(`{"id":"t-once","revision":2,"status":"active","source":"client","created_at":"2026-12-06T08:00:00Z","updated_at":"2026-12-06T08:00:00Z","spec":{"title":"Summer Once","message":"msg","trigger":{"type":"at","at":"`+summerAt+`"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}}}`), "", "")
	c.Dispatch(&corev1.Event{
		NowMs: winterNowMs + 18,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:          corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TIMING,
				MachineId:     "m-1",
				TaskId:        "t-once",
				LocalTimezone: "America/Los_Angeles",
			},
		}}},
	})
	form = c.m.state.Schedules.Forms[fvm.FormKey]
	reopenedVM := viewFormVM(t, c, fvm.FormKey)

	// Simulate race: user changes time to 10:00 (advancing timing_revision), then a stale apply
	// carrying the previous revision and old AtMs arrives -> must be rejected and re-rendered without dispatching.
	staleRev := reopenedVM.Timing.TimingRevision
	newDate, newTime := "2027-07-01", "10:00"
	c.Dispatch(&corev1.Event{
		NowMs: winterNowMs + 20,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey: fvm.FormKey,
				Date:    &newDate,
				Time:    &newTime,
			},
		}}},
	})
	editedVM := viewFormVM(t, c, fvm.FormKey)
	if editedVM.Timing.TimingRevision <= staleRev {
		t.Fatalf("expected timing_revision to advance on edit: got %d <= %d", editedVM.Timing.TimingRevision, staleRev)
	}
	staleBatch := c.Dispatch(&corev1.Event{
		NowMs: winterNowMs + 30,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey:          fvm.FormKey,
				ZoneValid:        &zvTrue,
				AtMs:             &atMsVal,
				ExpectedRevision: &staleRev,
				Apply:            true,
			},
		}}},
	})
	afterStale := viewFormVM(t, c, fvm.FormKey)
	if len(findScheduleDispatches(staleBatch, "update")) != 0 || afterStale.Mutation.Busy {
		t.Fatalf("expected stale apply (expected_revision=%d != %d) to be rejected without dispatch", staleRev, editedVM.Timing.TimingRevision)
	}
	renderedForm := false
	for _, eff := range staleBatch.GetEffects() {
		if r := eff.GetLifecycle().GetRender(); r != nil {
			for _, sc := range r.Screens {
				if sc == corev1.ScreenTarget_SCREEN_TARGET_SCHEDULE_FORM {
					renderedForm = true
				}
			}
		}
	}
	if !renderedForm {
		t.Fatalf("expected stale apply rejection to trigger SCHEDULE_FORM re-render")
	}

	// Applying with the current revision and new AtMs (17:00Z = 10:00 PDT) succeeds and dispatches update.
	freshRev := afterStale.Timing.TimingRevision
	newAtMs := summerAtMs + 3600_000
	freshBatch := c.Dispatch(&corev1.Event{
		NowMs: winterNowMs + 40,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey:          fvm.FormKey,
				ZoneValid:        &zvTrue,
				AtMs:             &newAtMs,
				ExpectedRevision: &freshRev,
				Apply:            true,
			},
		}}},
	})
	afterFresh := viewFormVM(t, c, fvm.FormKey)
	if afterFresh.Timing.TimingError != nil || form.Trigger.At != "2027-07-01T17:00:00Z" || len(findScheduleDispatches(freshBatch, "update")) != 1 {
		t.Fatalf("fresh apply = (err=%v, At=%q, dispatches=%d), want (nil, 2027-07-01T17:00:00Z, 1)", afterFresh.Timing.TimingError, form.Trigger.At, len(findScheduleDispatches(freshBatch, "update")))
	}
}

func TestScheduleMenuItemsPermissionsAndTakeover(t *testing.T) {
	c, listBatch := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_ASK)
	dcs := findScheduleDispatches(listBatch, "list")
	if len(dcs) != 1 {
		t.Fatalf("expected 1 list dispatch, got %d", len(dcs))
	}
	payload := []byte(`{"tasks":[
		{"id":"t-active-read","revision":1,"status":"active","source":"agent","takeover":{"session":"s-run-1","via":"local"},
		 "spec":{"title":"Active read","message":"check","trigger":{"type":"daily","at":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"full"}},
		 "runs":[{"id":"r1","status":"completed","notified":true,"ended_at":"2026-10-10T08:00:00Z"}]},
		{"id":"t-unread","revision":1,"status":"active","source":"client","takeover":{"session":"s-run-1","via":"client"},
		 "spec":{"title":"Unread","message":"check","trigger":{"type":"daily","at":"08:00","timezone":"UTC"},"target":{"type":"resume_session","session":"s-resume"}},
		 "runs":[{"id":"r2","status":"completed","notified":true,"ended_at":"2026-10-10T09:00:00Z"}]},
		{"id":"t-paused","revision":1,"status":"paused","source":"client",
		 "spec":{"title":"Paused","message":"check","trigger":{"type":"daily","at":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}}},
		{"id":"t-ended","revision":1,"status":"completed","source":"client",
		 "spec":{"title":"Ended","message":"check","trigger":{"type":"at","at":"2026-10-09T08:00:00Z"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}}}
	]}`)
	seenOp := findScheduleLoadSeenOp(listBatch, "m-1")
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600045,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleSeenLoaded{
			ScheduleSeenLoaded: &corev1.ScheduleSeenLoadedEvent{OpId: seenOp, MachineId: "m-1", Found: true},
		}}},
	})
	settleScheduleCommand(t, c, dcs[0], 1791633600050, payload, "", "")
	// Mark t-active-read as read so it exposes MARK_UNREAD while t-unread stays unread (MARK_READ).
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600060,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleMarkRead{
			ScheduleMarkRead: &corev1.ScheduleMarkReadAction{
				Tasks: []*corev1.ScheduleTaskRef{{MachineId: "m-1", TaskId: "t-active-read"}},
			},
		}}},
	})

	type itemExpect struct {
		kind    corev1.ScheduleMenuItemKind
		group   int32
		enabled bool
		hasNote bool
	}
	cases := []struct {
		taskID      string
		canEditPerm bool
		permDanger  bool
		hasTakeover bool
		takeoverKey string
		want        []itemExpect
	}{
		{
			taskID: "t-active-read", canEditPerm: true, permDanger: true,
			hasTakeover: true, takeoverKey: text.KeyScheduleTakeoverViaLocal,
			want: []itemExpect{
				{corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_RUN_NOW, 0, true, false},
				{corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_MARK_UNREAD, 0, true, false},
				{corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_PAUSE, 0, true, false},
				{corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_DELETE, 1, true, false},
			},
		},
		{
			taskID: "t-unread", canEditPerm: false, permDanger: false, hasTakeover: false,
			want: []itemExpect{
				{corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_RUN_NOW, 0, true, false},
				{corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_MARK_READ, 0, true, false},
				{corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_PAUSE, 0, true, false},
				{corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_DELETE, 1, true, false},
			},
		},
		{
			taskID: "t-paused", canEditPerm: true, permDanger: false, hasTakeover: false,
			want: []itemExpect{
				{corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_RUN_NOW, 0, true, false},
				{corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_RESUME, 0, true, false},
				{corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_DELETE, 1, true, false},
			},
		},
		{
			taskID: "t-ended", canEditPerm: true, permDanger: false, hasTakeover: false,
			want: []itemExpect{
				{corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_RUN_NOW, 0, false, true},
				{corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_DELETE, 1, true, false},
			},
		},
	}

	for _, tc := range cases {
		d := viewDetailVM(t, c, "m-1", tc.taskID)
		if d.CanEditPermissions != tc.canEditPerm || d.PermissionsIsDanger != tc.permDanger {
			t.Fatalf("%s: perm = (edit=%v, danger=%v), want (%v, %v)", tc.taskID, d.CanEditPermissions, d.PermissionsIsDanger, tc.canEditPerm, tc.permDanger)
		}
		if d.GetTakeover().GetHasTakeover() != tc.hasTakeover {
			t.Fatalf("%s: hasTakeover=%v, want %v", tc.taskID, d.GetTakeover().GetHasTakeover(), tc.hasTakeover)
		}
		if tc.hasTakeover && d.GetTakeover().GetLabel().GetKey() != tc.takeoverKey {
			t.Fatalf("%s: takeover label key = %q, want %q", tc.taskID, d.GetTakeover().GetLabel().GetKey(), tc.takeoverKey)
		}
		got := d.GetActions().GetMenuItems()
		if len(got) != len(tc.want) {
			t.Fatalf("%s: menu items len = %d, want %d (%+v)", tc.taskID, len(got), len(tc.want), got)
		}
		for i, w := range tc.want {
			g := got[i]
			if g.Kind != w.kind || g.Group != w.group || g.Enabled != w.enabled || (g.NoteText != nil) != w.hasNote {
				t.Fatalf("%s[%d]: got (%v, g=%d, en=%v, note=%v), want %+v", tc.taskID, i, g.Kind, g.Group, g.Enabled, g.NoteText != nil, w)
			}
		}
	}

	// List context menu puts read/unread before run-now, while detail puts run-now first.
	listVM := viewSchedulesVM(t, c)
	var listItem *corev1.ScheduleTaskItemView
	for _, it := range append(append([]*corev1.ScheduleTaskItemView{}, listVM.Fresh...), listVM.Others...) {
		if it.TaskId == "t-active-read" {
			listItem = it
			break
		}
	}
	if listItem == nil || len(listItem.Actions.MenuItems) < 2 ||
		listItem.Actions.MenuItems[0].Kind != corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_MARK_UNREAD ||
		listItem.Actions.MenuItems[1].Kind != corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_RUN_NOW {
		t.Fatalf("list menu order mismatch for t-active-read: %+v", listItem.GetActions().GetMenuItems())
	}

	// Offline machine disables mutating menu items with notes while keeping local mark-unread enabled.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600070,
		Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
			SeedDemoWorld: &corev1.SeedDemoWorldEvent{
				Machines: []*corev1.DemoMachine{
					testrelay.DemoMachine("m-1", false, 0, &v1.MachineMeta{
						Hostname:         "MacStudio",
						ProtocolVersion:  18,
						ScheduleRevision: 1,
						Capabilities:     &v1.MachineCapabilities{ScheduledTasks: true},
					}),
				},
			},
		}}},
	})
	off := viewDetailVM(t, c, "m-1", "t-active-read")
	if off.CanEditPermissions {
		t.Fatalf("offline task should not allow editing permissions")
	}
	for _, item := range off.GetActions().GetMenuItems() {
		wantEnabled := item.Kind == corev1.ScheduleMenuItemKind_SCHEDULE_MENU_ITEM_KIND_MARK_UNREAD
		if item.Enabled != wantEnabled || (!wantEnabled && item.NoteText == nil) {
			t.Fatalf("offline menu item %v: enabled=%v note=%v, want enabled=%v", item.Kind, item.Enabled, item.NoteText, wantEnabled)
		}
	}
}

func TestScheduleFullAccessConfirmFrozenBannerAndRenameForm(t *testing.T) {
	c, listBatch := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_FULL_ACCESS)
	dcs := findScheduleDispatches(listBatch, "list")
	payload := []byte(`{"tasks":[
		{"id":"t-1","revision":2,"status":"active","source":"client",
		 "spec":{"title":"Original","message":"Check repo","trigger":{"type":"daily","at":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"full"}}}
	]}`)
	settleScheduleCommand(t, c, dcs[0], 1791633600050, payload, "", "")

	// 1) CREATE_NEW with full access uses the new-task confirmation body.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600060,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:          corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW,
				MachineId:     "m-1",
				ProjectKey:    "/Users/me/app",
				LocalTimezone: "UTC",
			},
		}}},
	})
	createVM := viewFormVM(t, c, "")
	if !createVM.RequiresFullAccessConfirm ||
		createVM.FullAccessConfirmTitle.GetKey() != text.KeyScheduleRunWithFullAccess ||
		createVM.FullAccessConfirmBody.GetKey() != text.KeyScheduleNoApprovalIsRequiredForAnyOperationWheneverThis ||
		createVM.FullAccessConfirmAction.GetKey() != text.KeyModesFullAccess {
		t.Fatalf("create full access confirm = (%v, %q, %q, %q)", createVM.RequiresFullAccessConfirm, createVM.FullAccessConfirmTitle.GetKey(), createVM.FullAccessConfirmBody.GetKey(), createVM.FullAccessConfirmAction.GetKey())
	}

	// Frozen create surfaces create-specific FrozenHint + Retry/Abandon labels with no duplicate frozen notice.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600070,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSetMessage{
			ScheduleFormSetMessage: &corev1.ScheduleFormStringAction{FormKey: createVM.FormKey, Value: "Run daily check"},
		}}},
	})
	subBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600080,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSubmit{
			ScheduleFormSubmit: &corev1.ScheduleFormBoolAction{FormKey: createVM.FormKey, Value: true},
		}}},
	})
	createDC := findScheduleDispatches(subBatch, "create")
	if len(createDC) != 1 {
		t.Fatalf("expected 1 create dispatch, got %d", len(createDC))
	}
	settleUnknownCommand(c, createDC[0], 1791633600090)
	frozenCreate := viewFormVM(t, c, createVM.FormKey)
	if !frozenCreate.Mutation.Frozen || !frozenCreate.Mutation.CanRetry || !frozenCreate.Mutation.CanAbandon ||
		frozenCreate.Mutation.FrozenHint.GetKey() != text.KeyScheduleThePreviousCreationResultIsUnconfirmedRetryingUsesThe ||
		frozenCreate.Mutation.RetryLabel.GetKey() != text.KeyScheduleRetrySameRequest ||
		frozenCreate.Mutation.AbandonLabel.GetKey() != text.KeyNewSessionAndroidAbandon {
		t.Fatalf("frozen create mutation = %+v", frozenCreate.Mutation)
	}
	for _, n := range frozenCreate.Notices {
		if n.Text.GetKey() == text.KeyScheduleThePreviousCreationResultIsUnconfirmedRetryingUsesThe {
			t.Fatalf("unexpected duplicate frozen notice in form notices: %+v", n)
		}
	}

	// 2) EDIT_MODE with full access uses the existing-task confirmation body.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600100,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:      corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_MODE,
				MachineId: "m-1",
				TaskId:    "t-1",
			},
		}}},
	})
	editModeVM := viewFormVM(t, c, "")
	if !editModeVM.RequiresFullAccessConfirm ||
		editModeVM.FullAccessConfirmBody.GetKey() != text.KeyScheduleNoApprovalWillBeRequiredForFutureRunsExisting {
		t.Fatalf("edit mode full access confirm = (%v, %q)", editModeVM.RequiresFullAccessConfirm, editModeVM.FullAccessConfirmBody.GetKey())
	}

	// 3) EDIT_RENAME: unchanged submit closes without sending update; changed submit freezes & retries same RequestId, then closes on success.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600110,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:      corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_RENAME,
				MachineId: "m-1",
				TaskId:    "t-1",
			},
		}}},
	})
	renVM := viewFormVM(t, c, "")
	noopBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600120,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSubmit{
			ScheduleFormSubmit: &corev1.ScheduleFormBoolAction{FormKey: renVM.FormKey, Value: false},
		}}},
	})
	if len(findScheduleDispatches(noopBatch, "update")) != 0 || viewFormVM(t, c, renVM.FormKey).Open {
		t.Fatalf("unchanged rename should close form without dispatching update")
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600130,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:      corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_RENAME,
				MachineId: "m-1",
				TaskId:    "t-1",
			},
		}}},
	})
	renVM = viewFormVM(t, c, "")
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600140,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSetTitle{
			ScheduleFormSetTitle: &corev1.ScheduleFormStringAction{FormKey: renVM.FormKey, Value: "Renamed"},
		}}},
	})
	renBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600150,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSubmit{
			ScheduleFormSubmit: &corev1.ScheduleFormBoolAction{FormKey: renVM.FormKey, Value: false},
		}}},
	})
	renDC := findScheduleDispatches(renBatch, "update")
	if len(renDC) != 1 {
		t.Fatalf("expected 1 rename update dispatch, got %d", len(renDC))
	}
	settleUnknownCommand(c, renDC[0], 1791633600160)
	frozenRen := viewFormVM(t, c, renVM.FormKey)
	if !frozenRen.Open || frozenRen.Editable || !frozenRen.CanSubmit || frozenRen.SubmitLabel.GetKey() != text.KeyScheduleRetrySameRequest {
		t.Fatalf("frozen rename form = (open=%v, editable=%v, canSubmit=%v, label=%q)", frozenRen.Open, frozenRen.Editable, frozenRen.CanSubmit, frozenRen.SubmitLabel.GetKey())
	}
	// Editing title while frozen is ignored by Core.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600170,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSetTitle{
			ScheduleFormSetTitle: &corev1.ScheduleFormStringAction{FormKey: renVM.FormKey, Value: "Tampered"},
		}}},
	})
	if viewFormVM(t, c, renVM.FormKey).Title != "Renamed" {
		t.Fatalf("frozen rename allowed title mutation: %q", viewFormVM(t, c, renVM.FormKey).Title)
	}
	// Submitting again while frozen retries the exact same RequestId, and closes when executed.
	retryRen := c.Dispatch(&corev1.Event{
		NowMs: 1791633600180,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSubmit{
			ScheduleFormSubmit: &corev1.ScheduleFormBoolAction{FormKey: renVM.FormKey, Value: false},
		}}},
	})
	retryDC := findScheduleDispatches(retryRen, "update")
	if len(retryDC) != 1 || retryDC[0].RequestId != renDC[0].RequestId {
		t.Fatalf("frozen rename retry must reuse request id %q, got %+v", renDC[0].RequestId, retryDC)
	}
	afterRen3 := settleScheduleCommand(t, c, retryDC[0], 1791633600190, []byte(`{"id":"t-1","revision":3,"status":"active","source":"client","spec":{"title":"Renamed","message":"Check repo","trigger":{"type":"daily","at":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"full"}}}`), "", "")
	if viewFormVM(t, c, renVM.FormKey).Open {
		t.Fatalf("rename form should close after update executes")
	}

	// 4) EDIT_RENAME uses latest task revision & spec when task advances while dialog is open.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600200,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:      corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_RENAME,
				MachineId: "m-1",
				TaskId:    "t-1",
			},
		}}},
	})
	ren2 := viewFormVM(t, c, "")
	// Settle the in-flight list refresh with an advanced task revision (e.g., a run started/finished) while dialog stays open.
	refDC := findScheduleDispatches(afterRen3, "list")
	if len(refDC) != 1 {
		t.Fatalf("expected 1 post-rename refresh list dispatch, got %d", len(refDC))
	}
	settleScheduleCommand(t, c, refDC[0], 1791633600210, []byte(`{"tasks":[{"id":"t-1","revision":5,"status":"active","source":"client","spec":{"title":"Renamed","message":"Updated body","trigger":{"type":"daily","at":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"full"}}}]}`), "", "")
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600215,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSetTitle{
			ScheduleFormSetTitle: &corev1.ScheduleFormStringAction{FormKey: ren2.FormKey, Value: "After run"},
		}}},
	})
	advBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600220,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSubmit{
			ScheduleFormSubmit: &corev1.ScheduleFormBoolAction{FormKey: ren2.FormKey, Value: false},
		}}},
	})
	advDC := findScheduleDispatches(advBatch, "update")
	if len(advDC) != 1 {
		t.Fatalf("expected 1 rename update after revision advance, got %d", len(advDC))
	}
	var advCmd v1.Command
	if err := proto.Unmarshal(advDC[0].CommandBytes, &advCmd); err != nil {
		t.Fatalf("unmarshal advCmd: %v", err)
	}
	if advCmd.GetSchedule().GetExpectedRevision() != 5 {
		t.Fatalf("rename ExpectedRevision = %d, want latest 5", advCmd.GetSchedule().GetExpectedRevision())
	}
	if gotJSON := string(advCmd.GetSchedule().GetSpecJson()); !containsAll(gotJSON, `"After run"`, `"Updated body"`) {
		t.Fatalf("rename spec lost latest fields or title: %s", gotJSON)
	}
	settleScheduleCommand(t, c, advDC[0], 1791633600225, []byte(`{"id":"t-1","revision":6,"status":"active","source":"client","spec":{"title":"After run","message":"Updated body","trigger":{"type":"daily","at":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"full"}}}`), "", "")
	if viewFormVM(t, c, ren2.FormKey).Open {
		t.Fatalf("rename form should close after update with latest revision executes")
	}

	// 5) Frozen edit mutation without a cached frozenSchedOps entry must not recurse on submit or retry.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600230,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:      corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_RENAME,
				MachineId: "m-1",
				TaskId:    "t-1",
			},
		}}},
	})
	orphaned := viewFormVM(t, c, "")
	ensureSchedMutation(c.m.state.Schedules, "op:m-1/t-1").Frozen = true
	delete(c.m.frozenSchedOps, "schedule_op:m-1/t-1")
	noRecSubmit := c.Dispatch(&corev1.Event{
		NowMs: 1791633600235,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSubmit{
			ScheduleFormSubmit: &corev1.ScheduleFormBoolAction{FormKey: orphaned.FormKey, Value: false},
		}}},
	})
	if len(findScheduleDispatches(noRecSubmit, "")) != 0 {
		t.Fatalf("frozen edit without frozenSchedOps should dispatch nothing on submit")
	}
	noRecRetry := c.Dispatch(&corev1.Event{
		NowMs: 1791633600240,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleRetryMutation{
			ScheduleRetryMutation: &corev1.ScheduleMutationRef{FormKey: orphaned.FormKey, MachineId: "m-1", TaskId: "t-1"},
		}}},
	})
	if len(findScheduleDispatches(noRecRetry, "")) != 0 {
		t.Fatalf("frozen edit without frozenSchedOps should dispatch nothing on retry")
	}
}

func TestScheduleDetailAttentionPreRunDisabledCLI(t *testing.T) {
	cases := []struct {
		name              string
		disabledAgents    []v1.Agent
		status            string
		reason            string
		wantShow          bool
		wantPrimaryAction bool
		wantEnableCli     bool
		wantDisabledAgent v1.Agent
		wantMessageKey    string
	}{
		{
			name:              "active task with disabled CLI shows pre-run warning without recovery button",
			disabledAgents:    []v1.Agent{v1.Agent_AGENT_CODEX},
			status:            "active",
			wantShow:          true,
			wantPrimaryAction: false,
			wantEnableCli:     true,
			wantDisabledAgent: v1.Agent_AGENT_CODEX,
			wantMessageKey:    text.KeyScheduleAgentDisabledPreRun,
		},
		{
			name:              "stopped task due to disabled CLI shows warning with recovery and enable CLI",
			disabledAgents:    []v1.Agent{v1.Agent_AGENT_CODEX},
			status:            "paused",
			reason:            "agent_disabled:codex",
			wantShow:          true,
			wantPrimaryAction: true,
			wantEnableCli:     true,
			wantDisabledAgent: v1.Agent_AGENT_CODEX,
			wantMessageKey:    text.KeyScheduleAgentDisabledPreRun,
		},
		{
			name:              "active task with enabled CLI hides attention banner",
			disabledAgents:    nil,
			status:            "active",
			wantShow:          false,
			wantPrimaryAction: false,
			wantEnableCli:     false,
			wantDisabledAgent: v1.Agent_AGENT_UNSPECIFIED,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, batch := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_ASK)
			defer c.Close()
			if len(tc.disabledAgents) > 0 {
				c.Dispatch(&corev1.Event{
					NowMs: 1791633600045,
					Domain: &corev1.Event_Security{Security: &corev1.SecurityEvent{Event: &corev1.SecurityEvent_SeedDemoWorld{
						SeedDemoWorld: &corev1.SeedDemoWorldEvent{
							Machines: []*corev1.DemoMachine{
								testrelay.DemoMachine("m-1", true, 0, &v1.MachineMeta{
									Hostname:         "MacStudio",
									ProtocolVersion:  18,
									ScheduleRevision: 1,
									Capabilities:     &v1.MachineCapabilities{ScheduledTasks: true},
									DisabledAgents:   tc.disabledAgents,
								}),
							},
						},
					}}},
				})
			}
			listCmds := findScheduleDispatches(batch, "list")
			if len(listCmds) != 1 {
				t.Fatalf("expected 1 list dispatch, got %d", len(listCmds))
			}
			listJSON := []byte(`{"tasks":[{"id":"t-1","revision":1,"status":"` + tc.status + `","reason":"` + tc.reason + `","source":"client","created_at":"2026-10-09T08:00:00Z","updated_at":"2026-10-10T08:00:00Z","spec":{"title":"Check","message":"run check","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}}}]}`)
			settleScheduleCommand(t, c, listCmds[0], 1791633600050, listJSON, "", "")
			dvm := viewDetailVM(t, c, "m-1", "t-1")
			att := dvm.GetAttention()
			if att.GetShow() != tc.wantShow {
				t.Fatalf("Show = %v, want %v (att=%+v)", att.GetShow(), tc.wantShow, att)
			}
			if att.GetShowPrimaryAction() != tc.wantPrimaryAction {
				t.Fatalf("ShowPrimaryAction = %v, want %v", att.GetShowPrimaryAction(), tc.wantPrimaryAction)
			}
			if att.GetShowEnableCliAction() != tc.wantEnableCli {
				t.Fatalf("ShowEnableCliAction = %v, want %v", att.GetShowEnableCliAction(), tc.wantEnableCli)
			}
			if att.GetDisabledAgent() != tc.wantDisabledAgent {
				t.Fatalf("DisabledAgent = %v, want %v", att.GetDisabledAgent(), tc.wantDisabledAgent)
			}
			if tc.wantMessageKey != "" && att.GetMessage().GetKey() != tc.wantMessageKey {
				t.Fatalf("Message.Key = %q, want %q", att.GetMessage().GetKey(), tc.wantMessageKey)
			}
		})
	}
}

func TestScheduleFormSelectModelFieldIsolation(t *testing.T) {
	c, _ := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_ASK)
	defer c.Close()

	c.m.state.MachineModels[screens.MachineAgentKey{MachineID: "m-1", Agent: v1.Agent_AGENT_CODEX}] = &screens.ModelsCacheEntry{
		Loaded: true,
		Response: &v1.ListModelsResponse{
			DefaultModel: "gpt-6",
			Models: []*v1.ModelInfo{
				{Slug: "gpt-6", DisplayName: "GPT-6", Efforts: []string{"medium", "high"}, DefaultEffort: "medium"},
				{Slug: "gpt-5", DisplayName: "GPT-5", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "low"},
			},
		},
	}

	c.Dispatch(&corev1.Event{
		NowMs: 1791633600050,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:      corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW,
				MachineId: "m-1",
			},
		}}},
	})
	fk := viewFormVM(t, c, "").FormKey
	formState := func() *screens.ScheduleFormState { return c.m.state.Schedules.Forms[fk] }
	selectModel := func(now int64, act *corev1.ScheduleFormSelectModelAction) *corev1.ScheduleFormViewModel {
		act.FormKey = fk
		c.Dispatch(&corev1.Event{
			NowMs:  now,
			Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSelectModel{ScheduleFormSelectModel: act}}},
		})
		return viewFormVM(t, c, fk)
	}

	vm := selectModel(1791633600060, &corev1.ScheduleFormSelectModelAction{Model: proto.String("gpt-6")})
	vm = selectModel(1791633600070, &corev1.ScheduleFormSelectModelAction{Effort: proto.String("high")})
	if vm.GetModel() != "gpt-6" || formState().Config.Effort != "high" || vm.GetEffort() != "high" {
		t.Fatalf("after model+effort pick: model=%q cfgEffort=%q viewEffort=%q", vm.GetModel(), formState().Config.Effort, vm.GetEffort())
	}

	// Changing mode preserves model and effort.
	auto := v1.ApprovalMode_APPROVAL_MODE_AUTO
	vm = selectModel(1791633600080, &corev1.ScheduleFormSelectModelAction{Mode: &auto})
	if vm.GetModel() != "gpt-6" || formState().Config.Effort != "high" || vm.GetApprovalMode() != auto {
		t.Fatalf("after mode pick: model=%q cfgEffort=%q mode=%v", vm.GetModel(), formState().Config.Effort, vm.GetApprovalMode())
	}

	// Switching to another model clears old effort override (falls back to gpt-5's default "low") and keeps mode.
	vm = selectModel(1791633600090, &corev1.ScheduleFormSelectModelAction{Model: proto.String("gpt-5")})
	if vm.GetModel() != "gpt-5" || formState().Config.Effort != "" || vm.GetEffort() != "low" || vm.GetApprovalMode() != auto {
		t.Fatalf("after switching model: model=%q cfgEffort=%q viewEffort=%q mode=%v", vm.GetModel(), formState().Config.Effort, vm.GetEffort(), vm.GetApprovalMode())
	}

	// Switching back to default model clears explicit effort override (falls back to default model's "medium").
	vm = selectModel(1791633600100, &corev1.ScheduleFormSelectModelAction{Effort: proto.String("high")})
	vm = selectModel(1791633600110, &corev1.ScheduleFormSelectModelAction{Model: proto.String("")})
	if vm.GetModel() != "" || formState().Config.Effort != "" || vm.GetEffort() != "medium" || vm.GetApprovalMode() != auto {
		t.Fatalf("after switching back to default model: model=%q cfgEffort=%q viewEffort=%q mode=%v", vm.GetModel(), formState().Config.Effort, vm.GetEffort(), vm.GetApprovalMode())
	}
}

func TestScheduleFormTimingZoneDirtyHandshakeAndModelPanel(t *testing.T) {
	c, listBatch := bootConnectedScheduleHost(t, true, 1, v1.ApprovalMode_APPROVAL_MODE_ASK)
	defer c.Close()

	dcs := findScheduleDispatches(listBatch, "list")
	if len(dcs) != 1 {
		t.Fatalf("expected 1 list dispatch, got %d", len(dcs))
	}
	payload := []byte(`{"tasks":[
		{"id":"t-after","revision":2,"status":"active","source":"client",
		 "spec":{"title":"After turn","message":"orig msg","trigger":{"type":"after_turn","delay_seconds":30,"repeat":true},"target":{"type":"resume_session","session":"s-resume"}}},
		{"id":"t-daily","revision":3,"status":"active","source":"client",
		 "spec":{"title":"Daily","message":"daily msg","trigger":{"type":"calendar","time":"08:00","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}}}
	]}`)
	settleScheduleCommand(t, c, dcs[0], 1791633600050, payload, "", "")

	// 1. INTERVAL+DATE must show timezone and validate it; INTERVAL+NEVER hides timezone and ignores invalid zone.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600060,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:          corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_CREATE_NEW,
				MachineId:     "m-1",
				LocalTimezone: "UTC",
			},
		}}},
	})
	fk := viewFormVM(t, c, "").FormKey
	fvm := viewFormVM(t, c, fk)
	if !fvm.Timing.ShowTimezone || fvm.Timing.Dirty || fvm.Timing.ShowMutation || fvm.Timing.DoneLabel.GetKey() != text.KeyCommonDone ||
		fvm.Timing.UntilDefaultTime != "" || fvm.Timing.UntilDefaultSecond != 0 {
		t.Fatalf("initial create timing = (showTZ=%v, dirty=%v, showMut=%v, done=%q, untilDef=%q:%d)",
			fvm.Timing.ShowTimezone, fvm.Timing.Dirty, fvm.Timing.ShowMutation, fvm.Timing.DoneLabel.GetKey(),
			fvm.Timing.UntilDefaultTime, fvm.Timing.UntilDefaultSecond)
	}

	// Switch to INTERVAL+NEVER: ShowTimezone=false, Dirty=true; bad zone does not block apply.
	kindInterval := corev1.ScheduleTimingKind_SCHEDULE_TIMING_KIND_INTERVAL
	badZone := "NotAZone"
	zvFalse := false
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600070,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey: fk,
				Kind:    &kindInterval,
				Zone:    &badZone,
			},
		}}},
	})
	ivVM := viewFormVM(t, c, fk)
	if ivVM.Timing.ShowTimezone {
		t.Fatalf("INTERVAL+NEVER should hide timezone")
	}
	if !ivVM.Timing.Dirty {
		t.Fatalf("INTERVAL edit should mark timing dirty")
	}
	// Apply INTERVAL+NEVER succeeds even with invalid zone & advances AppliedSeq (no RPC).
	bCreateApply := c.Dispatch(&corev1.Event{
		NowMs: 1791633600080,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey:   fk,
				ZoneValid: &zvFalse,
				Apply:     true,
			},
		}}},
	})
	if len(findScheduleDispatches(bCreateApply, "create")) != 0 || len(findScheduleDispatches(bCreateApply, "update")) != 0 {
		t.Fatalf("create timing apply must not submit RPC")
	}
	afterIvApply := viewFormVM(t, c, fk)
	if afterIvApply.Timing.AppliedSeq != 1 || afterIvApply.Timing.TimingError != nil || afterIvApply.Timing.Dirty {
		t.Fatalf("after create apply = (seq=%d, err=%v, dirty=%v), want (1, nil, false)",
			afterIvApply.Timing.AppliedSeq, afterIvApply.Timing.TimingError, afterIvApply.Timing.Dirty)
	}

	// Switch end to DATE on INTERVAL: ShowTimezone must flip true, Dirty=true, and invalid zone must fail apply.
	endDate := corev1.ScheduleTimingEnd_SCHEDULE_TIMING_END_DATE
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600090,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey: fk,
				End:     &endDate,
			},
		}}},
	})
	ivDateVM := viewFormVM(t, c, fk)
	if !ivDateVM.Timing.ShowTimezone || !ivDateVM.Timing.Dirty ||
		ivDateVM.Timing.UntilDefaultTime != "23:59" || ivDateVM.Timing.UntilDefaultSecond != 59 {
		t.Fatalf("INTERVAL+DATE = (showTZ=%v, dirty=%v, untilDef=%q:%d), want (true, true, 23:59:59)",
			ivDateVM.Timing.ShowTimezone, ivDateVM.Timing.Dirty, ivDateVM.Timing.UntilDefaultTime, ivDateVM.Timing.UntilDefaultSecond)
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600100,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey:   fk,
				ZoneValid: &zvFalse,
				Apply:     true,
			},
		}}},
	})
	if errVM := viewFormVM(t, c, fk); errVM.Timing.TimingError.GetKey() != text.KeyScheduleIosChooseAValidIanaTimeZone || errVM.Timing.AppliedSeq != 1 {
		t.Fatalf("INTERVAL+DATE invalid zone = (err=%v, seq=%d)", errVM.Timing.TimingError, errVM.Timing.AppliedSeq)
	}

	// 2. Dirty detection covers weekdays and untilDate (previously missed on Android).
	kindWeekly := corev1.ScheduleTimingKind_SCHEDULE_TIMING_KIND_WEEKLY
	utcZone := "UTC"
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600110,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey:         fk,
				Kind:            &kindWeekly,
				Zone:            &utcZone,
				ReplaceWeekdays: true,
				Weekdays:        []int32{1, 3},
				End:             &endDate,
				UntilDate:       proto.String("2026-12-01"),
				Apply:           true,
			},
		}}},
	})
	if wBase := viewFormVM(t, c, fk); wBase.Timing.Dirty || wBase.Timing.AppliedSeq != 2 {
		t.Fatalf("weekly baseline after apply = (dirty=%v, seq=%d), want (false, 2)", wBase.Timing.Dirty, wBase.Timing.AppliedSeq)
	}
	// Toggle weekday -> dirty=true; toggle back -> dirty=false.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600120,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey:         fk,
				ReplaceWeekdays: true,
				Weekdays:        []int32{1, 3, 5},
			},
		}}},
	})
	if !viewFormVM(t, c, fk).Timing.Dirty {
		t.Fatalf("adding weekday must mark timing dirty")
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600125,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey:         fk,
				ReplaceWeekdays: true,
				Weekdays:        []int32{1, 3},
			},
		}}},
	})
	if viewFormVM(t, c, fk).Timing.Dirty {
		t.Fatalf("reverting weekday must clear timing dirty")
	}
	// Change untilDate -> dirty=true.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600130,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey:   fk,
				UntilDate: proto.String("2026-12-15"),
			},
		}}},
	})
	if !viewFormVM(t, c, fk).Timing.Dirty {
		t.Fatalf("changing untilDate must mark timing dirty")
	}

	// 3. ScheduleModelPanel states: LOADING, ERROR, READY with single-effort effortNote (including default model).
	macKey := screens.MachineAgentKey{MachineID: "m-1", Agent: v1.Agent_AGENT_CODEX}
	c.m.state.MachineModels[macKey] = &screens.ModelsCacheEntry{Loading: true}
	loadingPanel := viewFormVM(t, c, fk).GetModelPanel()
	if loadingPanel.GetPanelState() != corev1.NewSessionModelPanelState_NEW_SESSION_MODEL_PANEL_STATE_LOADING ||
		loadingPanel.GetLoadingText().GetKey() != text.KeyModelsReadingMachine {
		t.Fatalf("loading panel = (state=%v, loadingText=%v)", loadingPanel.GetPanelState(), loadingPanel.GetLoadingText())
	}
	c.m.state.MachineModels[macKey] = &screens.ModelsCacheEntry{Error: "boom"}
	errPanel := viewFormVM(t, c, fk).GetModelPanel()
	if errPanel.GetPanelState() != corev1.NewSessionModelPanelState_NEW_SESSION_MODEL_PANEL_STATE_ERROR ||
		errPanel.GetModelsError().GetLiteral() != "boom" {
		t.Fatalf("error panel = (state=%v, err=%v)", errPanel.GetPanelState(), errPanel.GetModelsError())
	}
	c.m.state.MachineModels[macKey] = &screens.ModelsCacheEntry{
		Loaded: true,
		Response: &v1.ListModelsResponse{
			DefaultModel: "single-effort-model",
			Models: []*v1.ModelInfo{
				{Slug: "single-effort-model", DisplayName: "Single", Efforts: []string{"high"}, DefaultEffort: "high"},
			},
		},
	}
	singlePanel := viewFormVM(t, c, fk).GetModelPanel()
	if singlePanel.GetPanelState() != corev1.NewSessionModelPanelState_NEW_SESSION_MODEL_PANEL_STATE_READY ||
		len(singlePanel.GetEffortChoices()) != 0 ||
		singlePanel.GetEffortNote().GetKey() != text.KeyModelsFixedEffort {
		t.Fatalf("single-effort default model panel = (state=%v, choices=%v, note=%v)",
			singlePanel.GetPanelState(), singlePanel.GetEffortChoices(), singlePanel.GetEffortNote())
	}

	// 4. EDIT_TIMING: afterTurnUnselected apply closes form via CLOSE_FORM without RPC.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600140,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:          corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TIMING,
				MachineId:     "m-1",
				TaskId:        "t-after",
				LocalTimezone: "UTC",
			},
		}}},
	})
	atForm := viewFormVM(t, c, "")
	if !atForm.Timing.AfterTurnUnselected || atForm.Timing.ShowTimezone || !atForm.Timing.ShowMutation {
		t.Fatalf("after_turn edit form = (unselected=%v, showTZ=%v, showMut=%v)",
			atForm.Timing.AfterTurnUnselected, atForm.Timing.ShowTimezone, atForm.Timing.ShowMutation)
	}
	atBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600150,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey: atForm.FormKey,
				Apply:   true,
			},
		}}},
	})
	if len(findScheduleDispatches(atBatch, "update")) != 0 {
		t.Fatalf("afterTurnUnselected apply must not send update RPC")
	}
	closedAT := false
	for _, eff := range atBatch.GetEffects() {
		if nav := eff.GetStorage().GetScheduleNavigate(); nav != nil && nav.Route == corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_CLOSE_FORM {
			closedAT = true
		}
	}
	if !closedAT || viewFormVM(t, c, atForm.FormKey).Open {
		t.Fatalf("afterTurnUnselected apply must emit CLOSE_FORM and close form (closed=%v, open=%v)", closedAT, viewFormVM(t, c, atForm.FormKey).Open)
	}

	// 5. EDIT_TIMING: failed/blocked apply keeps dirty=true so closing still prompts; succeeding apply closes cleanly.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600160,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:          corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TIMING,
				MachineId:     "m-1",
				TaskId:        "t-daily",
				LocalTimezone: "UTC",
			},
		}}},
	})
	editTimingVM := viewFormVM(t, c, "")
	editBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600170,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey: editTimingVM.FormKey,
				Time:    proto.String("09:30"),
				Apply:   true,
			},
		}}},
	})
	editDCs := findScheduleDispatches(editBatch, "update")
	if len(editDCs) != 1 {
		t.Fatalf("EDIT_TIMING apply must directly dispatch 1 update RPC, got %d", len(editDCs))
	}
	busyEditVM := viewFormVM(t, c, editTimingVM.FormKey)
	if !busyEditVM.Mutation.Busy || busyEditVM.Timing.DoneLabel.GetKey() != text.KeyScheduleAndroidSaving || busyEditVM.Timing.TimingDoneEnabled {
		t.Fatalf("busy EDIT_TIMING = (busy=%v, doneLabel=%q, doneEnabled=%v)",
			busyEditVM.Mutation.Busy, busyEditVM.Timing.DoneLabel.GetKey(), busyEditVM.Timing.TimingDoneEnabled)
	}
	// Rejected update RPC keeps form open and preserves dirty/has_unsaved_changes so closing prompts.
	settleRejectedScheduleCommand(t, c, editDCs[0], 1791633600172, "invalid_body")
	rejectedEditVM := viewFormVM(t, c, editTimingVM.FormKey)
	if !rejectedEditVM.Open || !rejectedEditVM.Timing.Dirty || !rejectedEditVM.HasUnsavedChanges {
		t.Fatalf("rejected EDIT_TIMING must stay open and dirty: open=%v timingDirty=%v hasUnsaved=%v",
			rejectedEditVM.Open, rejectedEditVM.Timing.Dirty, rejectedEditVM.HasUnsavedChanges)
	}
	// Re-applying after rejection dispatches again and closes on success.
	retryBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600175,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey: editTimingVM.FormKey,
				Apply:   true,
			},
		}}},
	})
	retryDCs := findScheduleDispatches(retryBatch, "update")
	if len(retryDCs) != 1 {
		t.Fatalf("retry EDIT_TIMING apply must dispatch 1 update RPC, got %d", len(retryDCs))
	}
	settleScheduleCommand(t, c, retryDCs[0], 1791633600180, []byte(`{"task":{"id":"t-daily","revision":4,"status":"active","source":"client","spec":{"title":"Daily","message":"daily msg","trigger":{"type":"calendar","time":"09:30","timezone":"UTC"},"target":{"type":"new_session","cwd":"/Users/me/app","agent":"codex","mode":"ask"}}}}`), "", "")
	if viewFormVM(t, c, editTimingVM.FormKey).Open {
		t.Fatalf("successful EDIT_TIMING retry must close form")
	}

	// 6. EDIT_MESSAGE: unchanged submit closes form without RPC; reverting message clears has_unsaved_changes.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600190,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:      corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_MESSAGE,
				MachineId: "m-1",
				TaskId:    "t-daily",
			},
		}}},
	})
	msgVM := viewFormVM(t, c, "")
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600195,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSetMessage{
			ScheduleFormSetMessage: &corev1.ScheduleFormStringAction{FormKey: msgVM.FormKey, Value: "changed"},
		}}},
	})
	if !viewFormVM(t, c, msgVM.FormKey).HasUnsavedChanges {
		t.Fatalf("editing message must set has_unsaved_changes")
	}
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600200,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSetMessage{
			ScheduleFormSetMessage: &corev1.ScheduleFormStringAction{FormKey: msgVM.FormKey, Value: "daily msg"},
		}}},
	})
	if viewFormVM(t, c, msgVM.FormKey).HasUnsavedChanges {
		t.Fatalf("reverting message to original must clear has_unsaved_changes")
	}
	unchangedBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600205,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormSubmit{
			ScheduleFormSubmit: &corev1.ScheduleFormBoolAction{FormKey: msgVM.FormKey, Value: false},
		}}},
	})
	if len(findScheduleDispatches(unchangedBatch, "update")) != 0 {
		t.Fatalf("unchanged EDIT_MESSAGE submit must not send update RPC")
	}
	closedMsg := false
	for _, eff := range unchangedBatch.GetEffects() {
		if nav := eff.GetStorage().GetScheduleNavigate(); nav != nil && nav.Route == corev1.ScheduleNavigateRoute_SCHEDULE_NAVIGATE_ROUTE_CLOSE_FORM {
			closedMsg = true
		}
	}
	if !closedMsg || viewFormVM(t, c, msgVM.FormKey).Open {
		t.Fatalf("unchanged EDIT_MESSAGE submit must emit CLOSE_FORM and close form (closed=%v, open=%v)", closedMsg, viewFormVM(t, c, msgVM.FormKey).Open)
	}

	// 7. EDIT_TIMING early return when offline (!Writable) must preserve dirty/has_unsaved_changes.
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600210,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormOpen{
			ScheduleFormOpen: &corev1.ScheduleFormOpenAction{
				Mode:          corev1.ScheduleFormMode_SCHEDULE_FORM_MODE_EDIT_TIMING,
				MachineId:     "m-1",
				TaskId:        "t-daily",
				LocalTimezone: "UTC",
			},
		}}},
	})
	offForm := viewFormVM(t, c, "")
	c.Dispatch(&corev1.Event{
		NowMs: 1791633600215,
		Domain: &corev1.Event_Lifecycle{Lifecycle: &corev1.LifecycleEvent{Event: &corev1.LifecycleEvent_NetworkChanged{
			NetworkChanged: &corev1.NetworkChangedEvent{Available: false},
		}}},
	})
	offlineApplyBatch := c.Dispatch(&corev1.Event{
		NowMs: 1791633600220,
		Domain: &corev1.Event_Schedules{Schedules: &corev1.ScheduleEvent{Event: &corev1.ScheduleEvent_ScheduleFormUpdateTiming{
			ScheduleFormUpdateTiming: &corev1.ScheduleFormUpdateTimingAction{
				FormKey: offForm.FormKey,
				Time:    proto.String("10:15"),
				Apply:   true,
			},
		}}},
	})
	if len(findScheduleDispatches(offlineApplyBatch, "update")) != 0 {
		t.Fatalf("offline EDIT_TIMING apply must not dispatch update RPC")
	}
	offlineEditVM := viewFormVM(t, c, offForm.FormKey)
	if !offlineEditVM.Open || !offlineEditVM.Timing.Dirty || !offlineEditVM.HasUnsavedChanges {
		t.Fatalf("offline EDIT_TIMING apply must stay open and dirty: open=%v timingDirty=%v hasUnsaved=%v",
			offlineEditVM.Open, offlineEditVM.Timing.Dirty, offlineEditVM.HasUnsavedChanges)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		found := false
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
